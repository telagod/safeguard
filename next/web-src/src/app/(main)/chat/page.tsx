"use client";

import * as React from "react";

import {
  AlertCircleIcon,
  ArrowUpIcon,
  EllipsisIcon,
  Loader2Icon,
  PanelLeftIcon,
  PlusIcon,
  RotateCcwIcon,
  SlidersHorizontalIcon,
  SquarePenIcon,
  Trash2Icon,
} from "lucide-react";
import { toast } from "sonner";

import { BotDetailSheet } from "@/components/chat/bot-detail-sheet";
import { botAvatarClass, botAvatarEmoji, botModelLabel, botRoleIconColorClass } from "@/components/chat/bot-meta";
import { type BotLastActivity, ChatSidebarPanel } from "@/components/chat/chat-sidebar";
import { CreateBotDialog } from "@/components/chat/create-bot-dialog";
import { ItemDetailDialog } from "@/components/chat/item-detail-dialog";
import { MessageFeed } from "@/components/chat/message-feed";
import { useChatStream } from "@/components/chat/use-chat-stream";
import { LocaleSwitcher, ThemeToggleButton } from "@/components/shell/theme-controls";
import { Alert, AlertDescription } from "@/components/ui/alert";
import { Button } from "@/components/ui/button";
import {
  Dialog,
  DialogContent,
  DialogDescription,
  DialogFooter,
  DialogHeader,
  DialogTitle,
} from "@/components/ui/dialog";
import {
  DropdownMenu,
  DropdownMenuContent,
  DropdownMenuItem,
  DropdownMenuSeparator,
  DropdownMenuTrigger,
} from "@/components/ui/dropdown-menu";
import { Input } from "@/components/ui/input";
import { Label } from "@/components/ui/label";
import { Separator } from "@/components/ui/separator";
import { Sheet, SheetContent, SheetHeader, SheetTitle } from "@/components/ui/sheet";
import { SidebarTrigger } from "@/components/ui/sidebar";
import { Switch } from "@/components/ui/switch";
import { useQueryState } from "@/hooks/use-query-state";
import { useSnapshot } from "@/hooks/use-snapshot";
import { t } from "@/i18n";
import { api } from "@/lib/api";
import type { AgentItem, BotInfo, ChatInfo } from "@/lib/types";
import { cn } from "@/lib/utils";

interface MentionMatch {
  start: number;
  end: number;
  query: string;
}

function detectMention(text: string, cursorPos: number): MentionMatch | null {
  const before = text.slice(0, cursorPos);
  const match = before.match(/(?:^|\s)@([a-zA-Z0-9_-]*)$/);
  if (!match) return null;
  const query = match[1] ?? "";
  const atIndex = before.lastIndexOf("@");
  if (atIndex < 0) return null;
  return { start: atIndex, end: cursorPos, query };
}

export default function ChatPage() {
  const [queryBotId, setQueryBotId] = useQueryState("bot", "");
  const [queryChatId, setQueryChatId] = useQueryState("id", "");
  const [draftText, setDraftText] = React.useState("");
  const [sending, setSending] = React.useState(false);

  const [mobileLeftOpen, setMobileLeftOpen] = React.useState(false);
  const [detailSheetOpen, setDetailSheetOpen] = React.useState(false);
  const [detailRefreshNonce, setDetailRefreshNonce] = React.useState(0);
  const [createBotOpen, setCreateBotOpen] = React.useState(false);

  const [newChatOpen, setNewChatOpen] = React.useState(false);
  const [newChatTitle, setNewChatTitle] = React.useState("");
  const [creatingChat, setCreatingChat] = React.useState(false);
  const [resettingChat, setResettingChat] = React.useState(false);
  const [togglingEnabled, setTogglingEnabled] = React.useState(false);
  const [deletingBot, setDeletingBot] = React.useState(false);

  const [itemDialogOpen, setItemDialogOpen] = React.useState(false);
  const [queryItem] = useQueryState("item", "");

  const textareaRef = React.useRef<HTMLTextAreaElement | null>(null);
  const [mention, setMention] = React.useState<MentionMatch | null>(null);
  const [mentionIdx, setMentionIdx] = React.useState(0);

  const botsSnap = useSnapshot("chat:bots", (signal) => api.bots(signal), 10_000);
  const profilesSnap = useSnapshot(
    "chat:profiles",
    async (signal) => {
      const res = await api.llmProfiles(signal).catch(() => ({ profiles: [], items: [] }));
      return res.profiles;
    },
    60_000,
  );
  const itemsSnap = useSnapshot("chat:allItems", (signal) => api.items("", undefined, signal), 15_000);

  const bots = botsSnap.value?.items ?? [];
  const chiefId = botsSnap.value?.chief_id ?? "";
  const selectedBot = React.useMemo(() => {
    if (queryBotId) {
      const byQuery = bots.find((b) => b.id === queryBotId || b.name === queryBotId);
      if (byQuery) return byQuery;
    }
    if (chiefId) {
      const chief = bots.find((b) => b.id === chiefId);
      if (chief) return chief;
    }
    return bots[0] ?? null;
  }, [bots, queryBotId, chiefId]);

  const selectedBotId = selectedBot?.id ?? null;

  // Fetch chats for all bots (usually 2-8 bots) so the sidebar shows real per-bot home/topic threads.
  const [chatsByBot, setChatsByBot] = React.useState<Record<string, ChatInfo[]>>({});
  const [lastActivityByBot, setLastActivityByBot] = React.useState<Record<string, BotLastActivity>>({});
  const [chatRefreshNonce, setChatRefreshNonce] = React.useState(0);

  // biome-ignore lint/correctness/useExhaustiveDependencies: chatRefreshNonce intentionally re-triggers fetch on new messages
  React.useEffect(() => {
    if (bots.length === 0) return;
    let cancelled = false;
    void Promise.all(
      bots.map(async (b) => {
        try {
          const res = await api.botChats(b.id);
          return { botId: b.id, items: res.items, homeId: res.home_chat_id || b.home_chat_id };
        } catch {
          return { botId: b.id, items: [] as ChatInfo[], homeId: b.home_chat_id };
        }
      }),
    ).then((results) => {
      if (cancelled) return;
      const map: Record<string, ChatInfo[]> = {};
      for (const r of results) map[r.botId] = r.items;
      setChatsByBot(map);
    });
    return () => {
      cancelled = true;
    };
  }, [bots, chatRefreshNonce]);

  const botChats = chatsByBot[selectedBotId ?? ""] ?? [];
  const botHomeChatId = selectedBot?.home_chat_id ?? "";
  const activeChatId = React.useMemo(() => {
    if (queryChatId) return queryChatId;
    return botHomeChatId || botChats[0]?.id || null;
  }, [queryChatId, botHomeChatId, botChats]);

  const activeChat = botChats.find((c) => c.id === activeChatId) ?? null;
  const isViewingHome = Boolean(activeChatId && activeChatId === botHomeChatId) || !activeChatId;

  const refreshChats = React.useCallback(async () => {
    if (!selectedBotId) return;
    try {
      const res = await api.botChats(selectedBotId);
      setChatsByBot((prev) => ({ ...prev, [selectedBotId]: res.items }));
    } catch {
      // non-fatal
    }
  }, [selectedBotId]);

  const stream = useChatStream(activeChatId, {
    onItemUpdated: () => {
      void botsSnap.refresh(true);
      void refreshChats();
    },
    onBotHandoff: () => {
      void botsSnap.refresh(true);
      void refreshChats();
    },
    onBotMessage: (msg) => {
      setChatRefreshNonce((n) => n + 1);
      void botsSnap.refresh(true);
      setDetailRefreshNonce((n) => n + 1);
      if (msg.author === "operator" && activeChatId) {
        setLastActivityByBot((prev) => ({
          ...prev,
          ...(selectedBotId
            ? {
                [selectedBotId]: {
                  text: msg.author === "operator" ? t("You: {text}", { text: msg.text }) : msg.text,
                  at: msg.created_at,
                },
              }
            : {}),
        }));
      } else if (msg.bot_id) {
        const bid = msg.bot_id;
        setLastActivityByBot((prev) => ({
          ...prev,
          [bid]: { text: msg.text, at: msg.created_at },
        }));
      }
    },
  });

  // Seed sidebar previews from the latest message of the home chat for each bot.
  const botHomeKey = bots.map((b) => `${b.id}:${b.home_chat_id}`).join(",");
  const botsRef = React.useRef(bots);
  botsRef.current = bots;
  // biome-ignore lint/correctness/useExhaustiveDependencies: bots read via ref; botHomeKey and chatRefreshNonce drive refreshes
  React.useEffect(() => {
    const curBots = botsRef.current;
    if (curBots.length === 0) return;
    let cancelled = false;
    void Promise.all(
      curBots.map(async (b) => {
        const hid = b.home_chat_id;
        if (!hid) return null;
        try {
          const res = await api.chat(hid, 0, 50);
          const last = res.messages[res.messages.length - 1];
          if (!last) return null;
          return {
            botId: b.id,
            text: last.author === "operator" ? t("You: {text}", { text: last.text }) : last.text,
            at: last.created_at,
          };
        } catch {
          return null;
        }
      }),
    ).then((rows) => {
      if (cancelled) return;
      setLastActivityByBot((prev) => {
        const next = { ...prev };
        for (const r of rows) if (r) next[r.botId] = { text: r.text, at: r.at };
        return next;
      });
    });
    return () => {
      cancelled = true;
    };
  }, [botHomeKey, bots, itemsSnap.value]);

  const busyBotIds = React.useMemo(() => {
    const set = new Set<string>();
    for (const d of stream.activeDrafts) {
      if (d.botId) set.add(d.botId);
      else if (selectedBotId) set.add(selectedBotId);
    }
    return set;
  }, [stream.activeDrafts, selectedBotId]);

  const mentionCandidates = React.useMemo(() => {
    if (!mention) return [];
    const q = mention.query.toLowerCase();
    return bots.filter(
      (b) => b.id !== selectedBotId && (b.name.toLowerCase().includes(q) || b.title.toLowerCase().includes(q)),
    );
  }, [mention, bots, selectedBotId]);

  // Open deep-linked item from notification or URL (?item=<id|number>)
  const deepLinkedItem = React.useMemo(() => {
    if (!queryItem) return null;
    return (itemsSnap.value?.items ?? []).find((it) => it.id === queryItem || String(it.number) === queryItem) ?? null;
  }, [queryItem, itemsSnap.value]);
  const [selectedItem, setSelectedItem] = React.useState<AgentItem | null>(null);
  React.useEffect(() => {
    if (deepLinkedItem) {
      setSelectedItem(deepLinkedItem);
      setItemDialogOpen(true);
    }
  }, [deepLinkedItem]);

  const itemsByNumber = React.useMemo(() => {
    const map = new Map<number, AgentItem>();
    for (const it of itemsSnap.value?.items ?? []) map.set(it.number, it);
    return map;
  }, [itemsSnap.value]);

  function selectBot(bot: BotInfo) {
    setQueryBotId(bot.id);
    setQueryChatId("");
    setMobileLeftOpen(false);
    setTimeout(() => textareaRef.current?.focus(), 50);
  }

  function selectChat(bot: BotInfo, chatId: string) {
    setQueryBotId(bot.id);
    setQueryChatId(chatId === bot.home_chat_id ? "" : chatId);
    setMobileLeftOpen(false);
  }

  function insertMention(bot: BotInfo) {
    if (!mention) return;
    const inserted = `@${bot.name} `;
    const nextText = `${draftText.slice(0, mention.start)}${inserted}${draftText.slice(mention.end)}`;
    setDraftText(nextText);
    setMention(null);
    setMentionIdx(0);
    const caret = mention.start + inserted.length;
    requestAnimationFrame(() => {
      textareaRef.current?.focus();
      textareaRef.current?.setSelectionRange(caret, caret);
    });
  }

  function insertAtSymbol() {
    const el = textareaRef.current;
    const pos = el?.selectionStart ?? draftText.length;
    const prefix = pos === 0 || /\s/.test(draftText[pos - 1] ?? "") ? "@" : " @";
    const next = `${draftText.slice(0, pos)}${prefix}${draftText.slice(pos)}`;
    setDraftText(next);
    const caret = pos + prefix.length;
    requestAnimationFrame(() => {
      el?.focus();
      el?.setSelectionRange(caret, caret);
      setMention(detectMention(next, caret));
      setMentionIdx(0);
    });
  }

  async function handleToggleEnabled(checked: boolean) {
    if (!selectedBot || togglingEnabled) return;
    setTogglingEnabled(true);
    try {
      await api.updateBot(selectedBot.id, { enabled: checked });
      await botsSnap.refresh(true);
      setDetailRefreshNonce((n) => n + 1);
    } catch (err) {
      toast.error((err as Error).message);
    } finally {
      setTogglingEnabled(false);
    }
  }

  async function handleCreateChat(e: React.FormEvent) {
    e.preventDefault();
    if (!selectedBot) return;
    const title = newChatTitle.trim() || t("New topic");
    setCreatingChat(true);
    try {
      const created = await api.createChat(title, selectedBot.id);
      setNewChatTitle("");
      setNewChatOpen(false);
      await refreshChats();
      setQueryChatId(created.id);
    } catch (err) {
      toast.error((err as Error).message);
    } finally {
      setCreatingChat(false);
    }
  }

  async function handleResetChat() {
    if (!activeChatId) return;
    setResettingChat(true);
    try {
      const next = await api.resetChat(activeChatId);
      await refreshChats();
      setQueryChatId(next.id === botHomeChatId ? "" : next.id);
      toast.success(t("Started a new conversation segment"));
    } catch (err) {
      toast.error((err as Error).message);
    } finally {
      setResettingChat(false);
    }
  }

  async function handleDeleteBot() {
    if (!selectedBot || selectedBot.is_chief || deletingBot) return;
    setDeletingBot(true);
    try {
      await api.deleteBot(selectedBot.id);
      toast.success(t("Deleted Bot {title}", { title: selectedBot.title }));
      setQueryBotId(chiefId || "");
      setQueryChatId("");
      await botsSnap.refresh(true);
    } catch (err) {
      toast.error((err as Error).message);
    } finally {
      setDeletingBot(false);
    }
  }

  async function handleSend(overrideText?: string) {
    const trimmed = (overrideText ?? draftText).trim();
    if (!trimmed || sending || !selectedBot) return;

    setMention(null);
    setSending(true);
    const clientId = stream.addOptimisticUserMessage(trimmed);
    setDraftText("");

    try {
      const res = await api.sendBotMessage(selectedBot.id, trimmed, activeChatId ?? undefined);
      if (res.chat_id && res.chat_id !== activeChatId) {
        stream.removeOptimistic(clientId);
        let targetBot = bots.find((b) => b.home_chat_id === res.chat_id) ?? null;
        if (!targetBot) {
          const targetChat = await api.chat(res.chat_id, 0, 1).catch(() => null);
          if (targetChat?.chat.bot_id) {
            targetBot = bots.find((b) => b.id === targetChat.chat.bot_id) ?? null;
          }
        }
        if (targetBot && targetBot.id !== selectedBot.id) {
          setQueryBotId(targetBot.id);
          toast.info(t("Routed message to {bot}", { bot: targetBot.title }));
        }
        setQueryChatId(res.chat_id === targetBot?.home_chat_id ? "" : res.chat_id);
        void refreshChats();
        void botsSnap.refresh(true);
      } else {
        stream.bindOptimisticTurn(clientId, res.turn_id);
      }
      setLastActivityByBot((prev) =>
        selectedBotId
          ? { ...prev, [selectedBotId]: { text: t("You: {text}", { text: trimmed }), at: new Date().toISOString() } }
          : prev,
      );
    } catch (err) {
      stream.removeOptimistic(clientId);
      setDraftText(trimmed);
      toast.error((err as Error).message);
    } finally {
      setSending(false);
      requestAnimationFrame(() => textareaRef.current?.focus());
    }
  }

  const selectedRoleTemplate = selectedBot?.role_template ?? "custom";
  const modelLabel = selectedBot ? botModelLabel(selectedBot.model_profile_id, profilesSnap.value ?? []) : "";
  const botThinking = Boolean(selectedBot && (selectedBot.state === "thinking" || busyBotIds.has(selectedBot.id)));

  function renderSidebarPanel() {
    return (
      <ChatSidebarPanel
        bots={bots}
        selectedBotId={selectedBotId}
        activeChatId={activeChatId}
        busyBotIds={busyBotIds}
        lastActivityByBot={lastActivityByBot}
        botChatsById={chatsByBot}
        onSelectBot={selectBot}
        onNewBot={() => setCreateBotOpen(true)}
        onSelectChat={selectChat}
        onNewChat={() => setNewChatOpen(true)}
      />
    );
  }

  return (
    <div
      data-viewport-lock="true"
      className="flex h-[calc(100dvh-3.5rem-env(safe-area-inset-bottom))] min-h-0 min-w-0 flex-col overflow-hidden md:h-dvh"
    >
      {/* Top bar: Orca-style title capsule + minimal actions */}
      <header className="flex h-12 shrink-0 items-center justify-between gap-2 px-2.5 sm:px-3">
        <div className="flex min-w-0 items-center gap-1.5">
          <SidebarTrigger className="-ml-1" />
          <Separator orientation="vertical" className="mx-0.5 hidden data-[orientation=vertical]:h-4 sm:block" />
          <Button
            type="button"
            variant="ghost"
            size="icon-sm"
            className="lg:hidden"
            aria-label={t("Bots")}
            onClick={() => setMobileLeftOpen(true)}
          >
            <PanelLeftIcon className="size-4" />
          </Button>

          <button
            type="button"
            onClick={() => selectedBot && setDetailSheetOpen(true)}
            className="bg-muted/60 hover:bg-muted flex max-w-[68vw] items-center gap-2 rounded-lg px-2.5 py-1 text-left transition-colors sm:max-w-md"
          >
            {selectedBot && (
              <span className="text-sm leading-none" aria-hidden="true">
                {botAvatarEmoji(selectedRoleTemplate)}
              </span>
            )}
            <span className="truncate text-sm font-medium">
              {computeHeaderTitle(isViewingHome, selectedBot, activeChat)}
            </span>
            {selectedBot && (
              <span
                className={cn("size-1.5 shrink-0 rounded-full", statusDotClass(selectedBot, botThinking))}
                title={statusTitleText(selectedBot, botThinking)}
              />
            )}
          </button>
        </div>

        <div className="flex shrink-0 items-center gap-0.5">
          <Button
            type="button"
            variant="ghost"
            size="icon-sm"
            aria-label={t("New conversation")}
            title={t("New conversation")}
            disabled={!selectedBot}
            onClick={() => setNewChatOpen(true)}
          >
            <SquarePenIcon className="size-4" />
          </Button>
          <Button
            type="button"
            variant="ghost"
            size="icon-sm"
            aria-label={t("Details & settings")}
            title={t("Details & settings")}
            disabled={!selectedBot}
            onClick={() => setDetailSheetOpen(true)}
          >
            <SlidersHorizontalIcon className="size-4" />
          </Button>
          {selectedBot && (
            <DropdownMenu>
              <DropdownMenuTrigger asChild>
                <Button type="button" variant="ghost" size="icon-sm" aria-label={t("More options")}>
                  <EllipsisIcon className="size-4" />
                </Button>
              </DropdownMenuTrigger>
              <DropdownMenuContent align="end" className="w-52">
                <div className="flex items-center justify-between px-2 py-1.5 text-xs">
                  <span>{t("Bot enabled")}</span>
                  <Switch
                    checked={selectedBot.enabled}
                    disabled={togglingEnabled}
                    onCheckedChange={(checked) => void handleToggleEnabled(checked)}
                    aria-label={t("Enable or pause Bot")}
                  />
                </div>
                <DropdownMenuItem
                  onSelect={(e) => {
                    e.preventDefault();
                    void handleResetChat();
                  }}
                  disabled={!activeChatId || resettingChat}
                >
                  <RotateCcwIcon className="size-3.5" />
                  {t("New segment")}
                </DropdownMenuItem>
                <DropdownMenuSeparator />
                <DropdownMenuItem
                  onSelect={() => setDetailSheetOpen(true)}
                  className={cn(botRoleIconColorClass(selectedRoleTemplate))}
                >
                  <SlidersHorizontalIcon className="size-3.5" />
                  {t("Bot profile & memory")}
                </DropdownMenuItem>
                {!selectedBot.is_chief && (
                  <>
                    <DropdownMenuSeparator />
                    <DropdownMenuItem
                      variant="destructive"
                      disabled={deletingBot}
                      onSelect={(e) => {
                        e.preventDefault();
                        void handleDeleteBot();
                      }}
                    >
                      <Trash2Icon className="size-3.5" />
                      {deletingBot ? t("Deleting…") : t("Delete Bot")}
                    </DropdownMenuItem>
                  </>
                )}
              </DropdownMenuContent>
            </DropdownMenu>
          )}
          <LocaleSwitcher />
          <ThemeToggleButton />
        </div>
      </header>

      {/* Main 2-column area */}
      <div className="flex min-h-0 min-w-0 flex-1 overflow-hidden">
        <aside className="hidden w-64 shrink-0 border-r lg:flex lg:flex-col">{renderSidebarPanel()}</aside>

        <div className="bg-background relative flex min-h-0 min-w-0 flex-1 flex-col overflow-hidden">
          {stream.streamError && (
            <div className="mx-auto w-full max-w-3xl px-4 pt-2">
              <Alert variant="destructive" className="py-2">
                <AlertCircleIcon />
                <AlertDescription className="flex items-center justify-between gap-2 text-xs">
                  <span className="truncate">{stream.streamError}</span>
                  <Button type="button" size="xs" variant="ghost" onClick={stream.clearError}>
                    {t("Dismiss")}
                  </Button>
                </AlertDescription>
              </Alert>
            </div>
          )}

          <MessageFeed
            messages={stream.messages}
            optimistic={stream.optimistic}
            drafts={stream.activeDrafts}
            loading={stream.loading}
            bots={bots}
            activeBot={selectedBot}
            onPickSuggestion={(text) => void handleSend(text)}
            itemsByNumber={itemsByNumber}
            onOpenItem={(it) => {
              setSelectedItem(it);
              setItemDialogOpen(true);
            }}
          />

          {/* Orca-style rounded composer card */}
          <div className="relative shrink-0 px-3 pt-1 pb-2.5 sm:px-6 sm:pb-3">
            {mention && mentionCandidates.length > 0 && (
              <div
                role="listbox"
                aria-label={t("Mention a Bot")}
                className="bg-popover text-popover-foreground absolute right-3 bottom-full left-3 z-20 mb-2 max-h-56 overflow-y-auto rounded-xl border p-1.5 shadow-lg sm:right-auto sm:left-1/2 sm:w-80 sm:-translate-x-1/2"
              >
                {mentionCandidates.map((b, idx) => (
                  <button
                    key={b.id}
                    type="button"
                    role="option"
                    aria-selected={idx === mentionIdx}
                    onMouseDown={(e) => {
                      e.preventDefault();
                      insertMention(b);
                    }}
                    className={cn(
                      "flex w-full items-center gap-2.5 rounded-lg px-2.5 py-2 text-left text-xs transition-colors",
                      idx === mentionIdx ? "bg-accent text-accent-foreground" : "hover:bg-muted/60",
                    )}
                  >
                    <span
                      className={cn(
                        "flex size-6 shrink-0 items-center justify-center rounded-full text-sm",
                        botAvatarClass(b.role_template),
                      )}
                    >
                      {botAvatarEmoji(b.role_template)}
                    </span>
                    <span className="truncate font-medium">{b.title}</span>
                    <span className="text-muted-foreground ml-auto font-mono text-[11px]">@{b.name}</span>
                  </button>
                ))}
              </div>
            )}

            <div className="mx-auto w-full max-w-3xl">
              <div className="bg-muted/45 focus-within:bg-background focus-within:ring-ring/25 border-border/60 rounded-2xl border transition-all focus-within:ring-2">
                <textarea
                  ref={textareaRef}
                  rows={1}
                  value={draftText}
                  disabled={sending || !selectedBot}
                  onChange={(e) => {
                    const val = e.target.value;
                    setDraftText(val);
                    e.target.style.height = "auto";
                    e.target.style.height = `${Math.min(e.target.scrollHeight, 180)}px`;
                    const cursor = e.target.selectionStart ?? val.length;
                    setMention(detectMention(val, cursor));
                    setMentionIdx(0);
                  }}
                  onKeyDown={(e) => {
                    if (mention && mentionCandidates.length > 0) {
                      if (e.key === "ArrowDown") {
                        e.preventDefault();
                        setMentionIdx((i) => (i + 1) % mentionCandidates.length);
                        return;
                      }
                      if (e.key === "ArrowUp") {
                        e.preventDefault();
                        setMentionIdx((i) => (i - 1 + mentionCandidates.length) % mentionCandidates.length);
                        return;
                      }
                      if ((e.key === "Enter" || e.key === "Tab") && !e.nativeEvent.isComposing) {
                        const target = mentionCandidates[mentionIdx];
                        if (target) {
                          e.preventDefault();
                          insertMention(target);
                          return;
                        }
                      }
                      if (e.key === "Escape") {
                        e.preventDefault();
                        setMention(null);
                        return;
                      }
                    }
                    if (e.key === "Enter" && !e.shiftKey && !e.nativeEvent.isComposing) {
                      e.preventDefault();
                      void handleSend();
                    }
                  }}
                  placeholder={t("Ask anything, or mention a Bot with @")}
                  className="placeholder:text-muted-foreground/70 block max-h-44 min-h-11 w-full resize-none bg-transparent px-4 pt-3 pb-2 text-[14.5px] leading-relaxed outline-none"
                />

                <div className="flex items-center justify-between gap-2 px-3 pt-0.5 pb-2.5">
                  <div className="flex items-center gap-0.5">
                    <Button
                      type="button"
                      variant="ghost"
                      size="icon-xs"
                      aria-label={t("Mention a Bot")}
                      title={t("Mention a Bot")}
                      onClick={insertAtSymbol}
                    >
                      <span className="text-sm font-medium">@</span>
                    </Button>
                    <Button
                      type="button"
                      variant="ghost"
                      size="icon-xs"
                      aria-label={t("New conversation")}
                      title={t("New conversation")}
                      onClick={() => setNewChatOpen(true)}
                    >
                      <PlusIcon className="size-4" />
                    </Button>
                  </div>

                  <div className="flex min-w-0 items-center gap-2.5">
                    {modelLabel && (
                      <span className="text-muted-foreground hidden max-w-48 truncate text-xs sm:inline">
                        {modelLabel}
                      </span>
                    )}
                    <Button
                      type="button"
                      size="icon"
                      disabled={sending || !selectedBot || !draftText.trim()}
                      aria-label={t("Send")}
                      onClick={() => void handleSend()}
                      className="size-7 rounded-full"
                    >
                      {sending ? <Loader2Icon className="size-3.5 animate-spin" /> : <ArrowUpIcon className="size-4" />}
                    </Button>
                  </div>
                </div>
              </div>

              <div className="text-muted-foreground/80 mt-1.5 flex items-center justify-center gap-2.5 text-[11px]">
                <span>{selectedBot ? t("Talking to {bot}", { bot: selectedBot.title }) : t("Select a Bot")}</span>
                {activeBotSandboxLabel(isViewingHome, activeChat)}
              </div>
            </div>
          </div>
        </div>
      </div>

      {/* Mobile sidebar sheet */}
      <Sheet open={mobileLeftOpen} onOpenChange={setMobileLeftOpen}>
        <SheetContent side="left" className="w-76 p-0">
          <SheetHeader className="sr-only">
            <SheetTitle>{t("Bots")}</SheetTitle>
          </SheetHeader>
          {renderSidebarPanel()}
        </SheetContent>
      </Sheet>

      <BotDetailSheet
        open={detailSheetOpen}
        onOpenChange={setDetailSheetOpen}
        bot={selectedBot}
        bots={bots}
        profiles={profilesSnap.value ?? []}
        refreshNonce={detailRefreshNonce}
        onBotUpdated={() => {
          void botsSnap.refresh(true);
        }}
        onBotDeleted={(deletedId) => {
          if (selectedBotId === deletedId) {
            setQueryBotId(chiefId || "");
            setQueryChatId("");
          }
          void botsSnap.refresh(true);
        }}
      />

      <CreateBotDialog
        open={createBotOpen}
        onOpenChange={setCreateBotOpen}
        existingBots={bots}
        profiles={profilesSnap.value ?? []}
        onCreated={(created) => {
          void botsSnap.refresh(true);
          setQueryBotId(created.id);
          setQueryChatId("");
        }}
      />

      <ItemDetailDialog
        item={selectedItem}
        bots={bots}
        open={itemDialogOpen && selectedItem !== null}
        onOpenChange={(open) => {
          setItemDialogOpen(open);
          if (!open) setSelectedItem(null);
        }}
        onItemChanged={() => {
          void itemsSnap.refresh(true);
        }}
      />

      <Dialog open={newChatOpen} onOpenChange={setNewChatOpen}>
        <DialogContent className="sm:max-w-sm">
          <DialogHeader>
            <DialogTitle>{t("New topic")}</DialogTitle>
            <DialogDescription>
              {t("Create a separate conversation thread with {bot}.", { bot: selectedBot?.title ?? t("Bot") })}
            </DialogDescription>
          </DialogHeader>
          <form id="new-chat-topic-form" onSubmit={(e) => void handleCreateChat(e)} className="grid gap-2">
            <Label htmlFor="new-chat-title">{t("Topic title")}</Label>
            <Input
              id="new-chat-title"
              value={newChatTitle}
              disabled={creatingChat}
              placeholder={t("e.g. Staging portal assessment")}
              onChange={(e) => setNewChatTitle(e.target.value)}
            />
          </form>
          <DialogFooter>
            <Button type="button" variant="outline" disabled={creatingChat} onClick={() => setNewChatOpen(false)}>
              {t("Cancel")}
            </Button>
            <Button type="submit" form="new-chat-topic-form" disabled={creatingChat}>
              {creatingChat ? <Loader2Icon className="animate-spin" /> : <PlusIcon className="size-3.5" />}
              {t("Create")}
            </Button>
          </DialogFooter>
        </DialogContent>
      </Dialog>
    </div>
  );
}

function activeBotSandboxLabel(isViewingHome: boolean, chat: ChatInfo | null) {
  if (isViewingHome) return <span>· {t("Home Chat")}</span>;
  if (chat) return <span>· {chat.title}</span>;
  return null;
}

function computeHeaderTitle(isViewingHome: boolean, bot: BotInfo | null, chat: ChatInfo | null): string {
  if (!isViewingHome) return chat?.title ?? t("Chat");
  if (!bot) return t("Chat");
  if (bot.is_chief) return t("Chief Home Chat");
  return t("{title} · Home Chat", { title: bot.title });
}

function statusDotClass(bot: BotInfo, thinking: boolean): string {
  if (!bot.enabled) return "bg-muted-foreground/40";
  return thinking ? "animate-pulse bg-primary" : "bg-emerald-500";
}

function statusTitleText(bot: BotInfo, thinking: boolean): string {
  if (thinking) return t("Bot thinking");
  return bot.enabled ? t("Idle") : t("Paused");
}
