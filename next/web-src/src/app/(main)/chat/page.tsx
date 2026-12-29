"use client";

import * as React from "react";

import {
  AlertCircleIcon,
  Loader2Icon,
  MessageSquareIcon,
  PanelLeftIcon,
  PlusIcon,
  RotateCcwIcon,
  SearchIcon,
  SendIcon,
  ShieldCheckIcon,
  SlidersHorizontalIcon,
  TerminalIcon,
} from "lucide-react";
import { toast } from "sonner";

import { ApprovalStrip } from "@/components/chat/approval-cards";
import { BotDetailSheet } from "@/components/chat/bot-detail-sheet";
import { botRoleBadgeClass, botRoleIcon, botRoleIconColorClass, botRoleLabel } from "@/components/chat/bot-meta";
import { ChatSidebarPanel } from "@/components/chat/chat-sidebar";
import { CreateBotDialog } from "@/components/chat/create-bot-dialog";
import { ItemDetailDialog } from "@/components/chat/item-detail-dialog";
import { MessageFeed } from "@/components/chat/message-feed";
import { useChatStream } from "@/components/chat/use-chat-stream";
import { LocaleSwitcher, ThemeToggleButton } from "@/components/shell/theme-controls";
import { useWorkspace } from "@/components/shell/workspace-provider";
import { Alert, AlertDescription } from "@/components/ui/alert";
import { Badge } from "@/components/ui/badge";
import { Button } from "@/components/ui/button";
import {
  Dialog,
  DialogContent,
  DialogDescription,
  DialogFooter,
  DialogHeader,
  DialogTitle,
} from "@/components/ui/dialog";
import { Input } from "@/components/ui/input";
import { Label } from "@/components/ui/label";
import { Separator } from "@/components/ui/separator";
import { Sheet, SheetContent, SheetHeader, SheetTitle } from "@/components/ui/sheet";
import { SidebarTrigger } from "@/components/ui/sidebar";
import { Switch } from "@/components/ui/switch";
import { Textarea } from "@/components/ui/textarea";
import { ToggleGroup, ToggleGroupItem } from "@/components/ui/toggle-group";
import { useQueryState } from "@/hooks/use-query-state";
import { useSnapshot } from "@/hooks/use-snapshot";
import { t } from "@/i18n";
import { api } from "@/lib/api";
import type { AgentItem, BotInfo } from "@/lib/types";
import { cn } from "@/lib/utils";

type InputMode = "chat" | "instruct";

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
  const { openPalette, openNewRun } = useWorkspace();
  const [queryItems, setQueryItems] = useQueryState("items", "");
  const [queryItem, setQueryItem] = useQueryState("item", "");
  const [queryBotId, setQueryBotId] = useQueryState("bot", "");
  const [queryChatId, setQueryChatId] = useQueryState("id", "");
  const [inputMode, setInputMode] = React.useState<InputMode>("chat");
  const [draftText, setDraftText] = React.useState("");
  const [sending, setSending] = React.useState(false);

  const [itemTab, setItemTab] = React.useState<"bot" | "approvals">("bot");
  const [selectedItemId, setSelectedItemId] = React.useState<string | null>(null);
  const [itemDialogOpen, setItemDialogOpen] = React.useState(false);

  const [mobileLeftOpen, setMobileLeftOpen] = React.useState(false);
  const [detailSheetOpen, setDetailSheetOpen] = React.useState(false);
  const [detailRefreshNonce, setDetailRefreshNonce] = React.useState(0);
  const [createBotOpen, setCreateBotOpen] = React.useState(false);

  const [newChatOpen, setNewChatOpen] = React.useState(false);
  const [newChatTitle, setNewChatTitle] = React.useState("");
  const [creatingChat, setCreatingChat] = React.useState(false);
  const [resettingChat, setResettingChat] = React.useState(false);
  const [togglingEnabled, setTogglingEnabled] = React.useState(false);

  // @mention autocomplete state
  const textareaRef = React.useRef<HTMLTextAreaElement | null>(null);
  const [mention, setMention] = React.useState<MentionMatch | null>(null);
  const [mentionIdx, setMentionIdx] = React.useState(0);

  // Snapshots
  const botsSnap = useSnapshot("chat:bots", (signal) => api.bots(signal), 10_000);
  const profilesSnap = useSnapshot(
    "chat:profiles",
    async (signal) => {
      const res = await api.llmProfiles(signal).catch(() => ({ profiles: [], items: [] }));
      return res.profiles;
    },
    30_000,
  );
  const allApprovalsSnap = useSnapshot(
    "chat:items:needs_you",
    (signal) => api.items("needs_you", undefined, signal),
    10_000,
  );

  // Deep links from global shell / command palette: /chat?items=approvals or /chat?item=<num>
  React.useEffect(() => {
    if (queryItems === "approvals") setItemTab("approvals");
  }, [queryItems]);

  React.useEffect(() => {
    if (!queryItem || !allApprovalsSnap.value) return;
    const target = allApprovalsSnap.value.items.find((it) => String(it.number) === queryItem || it.id === queryItem);
    if (target) {
      setItemTab("approvals");
      setSelectedItemId(target.id);
      setItemDialogOpen(true);
      setQueryItem("");
    }
  }, [queryItem, allApprovalsSnap.value, setQueryItem]);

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

  const botChatsSnap = useSnapshot(
    selectedBotId ? `chat:botChats:${selectedBotId}` : null,
    (signal) => api.botChats(selectedBotId as string, signal),
    15_000,
  );

  const botItemsSnap = useSnapshot(
    selectedBotId ? `chat:botItems:${selectedBotId}` : null,
    (signal) => api.items("open", selectedBotId as string, signal),
    10_000,
  );

  const botChats = botChatsSnap.value?.items ?? [];
  const botHomeChatId = botChatsSnap.value?.home_chat_id || selectedBot?.home_chat_id || "";
  const activeChatId = React.useMemo(() => {
    if (queryChatId && botChats.some((c) => c.id === queryChatId)) return queryChatId;
    if (queryChatId && queryChatId === botHomeChatId) return queryChatId;
    return botHomeChatId || botChats[0]?.id || null;
  }, [queryChatId, botChats, botHomeChatId]);

  const activeChat = botChats.find((c) => c.id === activeChatId) ?? null;

  const botItems = botItemsSnap.value?.items ?? [];
  const allApprovals = allApprovalsSnap.value?.items ?? [];
  const selectedItem = React.useMemo(() => {
    if (!selectedItemId) return null;
    return (
      botItems.find((it) => it.id === selectedItemId) ?? allApprovals.find((it) => it.id === selectedItemId) ?? null
    );
  }, [selectedItemId, botItems, allApprovals]);

  const refreshWorkspace = React.useCallback(() => {
    void botsSnap.refresh(true);
    void botItemsSnap.refresh(true);
    void allApprovalsSnap.refresh(true);
    setDetailRefreshNonce((n) => n + 1);
  }, [botsSnap.refresh, botItemsSnap.refresh, allApprovalsSnap.refresh]);

  const stream = useChatStream(activeChatId, {
    onItemUpdated: () => {
      refreshWorkspace();
    },
    onBotHandoff: () => {
      refreshWorkspace();
    },
    onBotMessage: () => {
      void botsSnap.refresh(true);
      setDetailRefreshNonce((n) => n + 1);
    },
  });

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
    return bots.filter((b) => b.name.toLowerCase().includes(q) || b.title.toLowerCase().includes(q));
  }, [mention, bots]);

  function handleItemTabChange(next: "bot" | "approvals") {
    setItemTab(next);
    if (next !== "approvals" && queryItems === "approvals") setQueryItems("");
  }

  function selectBot(bot: BotInfo) {
    setQueryBotId(bot.id);
    setQueryChatId(bot.home_chat_id ?? "");
    setMobileLeftOpen(false);
  }

  function selectChat(id: string) {
    setQueryChatId(id);
    setMobileLeftOpen(false);
  }

  function selectItem(item: AgentItem) {
    setSelectedItemId(item.id);
    setItemDialogOpen(true);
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

  async function handleToggleEnabled(checked: boolean) {
    if (!selectedBot || togglingEnabled) return;
    setTogglingEnabled(true);
    try {
      const updated = await api.updateBot(selectedBot.id, { enabled: checked });
      toast.success(
        checked
          ? t("Resumed Bot {title}", { title: updated.title })
          : t("Paused Bot {title}", { title: updated.title }),
      );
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
      toast.success(t("Created topic {title}", { title: created.title }));
      setNewChatTitle("");
      setNewChatOpen(false);
      await botChatsSnap.refresh(true);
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
      toast.success(t("Started a new conversation segment"));
      await botChatsSnap.refresh(true);
      setQueryChatId(next.id);
    } catch (err) {
      toast.error((err as Error).message);
    } finally {
      setResettingChat(false);
    }
  }

  async function handleSend() {
    const trimmed = draftText.trim();
    if (!trimmed || sending || !selectedBot) return;

    setMention(null);
    setSending(true);

    if (inputMode === "instruct") {
      try {
        const res = await api.instructBot(selectedBot.id, trimmed);
        setDraftText("");
        toast.success(
          t("Direct instruction queued for {bot} (wakeup #{id})", { bot: selectedBot.title, id: res.wakeup_id }),
        );
        void botsSnap.refresh(true);
      } catch (err) {
        toast.error((err as Error).message);
      } finally {
        setSending(false);
      }
      return;
    }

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
        toast.info(t("Routed message to {bot}", { bot: targetBot ? targetBot.title : t("target Bot") }));
        if (targetBot && targetBot.id !== selectedBot.id) {
          setQueryBotId(targetBot.id);
        }
        setQueryChatId(res.chat_id);
        void botsSnap.refresh(true);
        void botChatsSnap.refresh(true);
      } else {
        stream.bindOptimisticTurn(clientId, res.turn_id);
      }
    } catch (err) {
      stream.removeOptimistic(clientId);
      setDraftText(trimmed);
      toast.error((err as Error).message);
    } finally {
      setSending(false);
    }
  }

  let streamStatusLabel = t("Reconnecting…");
  if (stream.streamState === "live") streamStatusLabel = t("SSE connected");
  else if (stream.streamState === "connecting") streamStatusLabel = t("Connecting…");

  const botThinking = Boolean(
    selectedBot?.enabled && (selectedBot.state === "thinking" || busyBotIds.has(selectedBot.id)),
  );
  const SelectedBotIcon = botRoleIcon(selectedBot?.role_template ?? "custom");

  let headerStatusBadgeClass = "border-emerald-500/30 bg-emerald-500/10 text-emerald-700 dark:text-emerald-300";
  let headerStatusDotClass = "bg-emerald-500";
  let headerStatusLabel = t("Idle");
  if (selectedBot && !selectedBot.enabled) {
    headerStatusBadgeClass = "border-border bg-muted text-muted-foreground";
    headerStatusDotClass = "bg-muted-foreground/50";
    headerStatusLabel = t("Paused");
  } else if (botThinking) {
    headerStatusBadgeClass = "border-blue-500/40 bg-blue-500/10 text-blue-700 dark:text-blue-300";
    headerStatusDotClass = "animate-pulse bg-blue-500";
    headerStatusLabel = t("Bot thinking");
  }

  return (
    <div
      data-viewport-lock="true"
      className="flex h-[calc(100dvh-3.5rem-env(safe-area-inset-bottom))] min-h-0 min-w-0 flex-col overflow-hidden md:h-dvh"
    >
      {/* Top status bar */}
      <header className="bg-background/90 flex h-12 shrink-0 items-center justify-between gap-2 border-b px-2.5 backdrop-blur-md sm:px-4">
        <div className="flex min-w-0 items-center gap-1.5">
          <SidebarTrigger className="-ml-1" />
          <Separator orientation="vertical" className="mx-0.5 data-[orientation=vertical]:h-4" />
          <Button
            type="button"
            variant="ghost"
            size="icon-sm"
            className="lg:hidden"
            aria-label={t("Bots & conversations")}
            onClick={() => setMobileLeftOpen(true)}
          >
            <PanelLeftIcon className="size-4" />
          </Button>
          {selectedBot && (
            <SelectedBotIcon
              className={cn("hidden size-4 shrink-0 sm:inline-block", botRoleIconColorClass(selectedBot.role_template))}
              aria-hidden="true"
            />
          )}
          <span className="truncate text-sm font-semibold">{selectedBot ? selectedBot.title : t("Chat")}</span>
          {selectedBot && (
            <Badge
              variant="outline"
              className={cn("hidden shrink-0 text-[10px] sm:inline-flex", botRoleBadgeClass(selectedBot.role_template))}
            >
              {botRoleLabel(selectedBot.role_template)}
            </Badge>
          )}
          {selectedBot && (
            <Badge
              variant="outline"
              className={cn("hidden shrink-0 items-center gap-1.5 text-[11px] md:inline-flex", headerStatusBadgeClass)}
            >
              <span className={cn("size-1.5 rounded-full", headerStatusDotClass)} />
              <span>{headerStatusLabel}</span>
            </Badge>
          )}
        </div>

        <div className="flex shrink-0 items-center gap-1 sm:gap-1.5">
          {selectedBot && (
            <div className="hidden items-center gap-1.5 pr-1 sm:flex">
              <Switch
                id="header-bot-enabled"
                aria-label={t("Enable or pause Bot")}
                checked={selectedBot.enabled}
                disabled={togglingEnabled}
                onCheckedChange={(checked) => void handleToggleEnabled(checked)}
              />
            </div>
          )}
          <Button
            type="button"
            variant="outline"
            size="xs"
            disabled={!selectedBot}
            onClick={() => setDetailSheetOpen(true)}
          >
            <SlidersHorizontalIcon className="size-3.5" />
            <span className="hidden sm:inline">{t("Details & settings")}</span>
          </Button>
          <Button
            type="button"
            variant="outline"
            size="xs"
            className="hidden md:inline-flex"
            disabled={!activeChatId || resettingChat}
            onClick={() => void handleResetChat()}
          >
            <RotateCcwIcon className={cn("size-3.5", resettingChat && "animate-spin")} />
            <span className="hidden xl:inline">{t("New segment")}</span>
          </Button>
          <Button type="button" variant="ghost" size="icon-sm" aria-label={t("Command Palette")} onClick={openPalette}>
            <SearchIcon className="size-4" />
          </Button>
          {allApprovals.length > 0 && (
            <Button
              type="button"
              variant="outline"
              size="xs"
              onClick={() => {
                setItemTab("approvals");
                setQueryItems("approvals");
              }}
              className="border-amber-500/30 bg-amber-500/10 text-amber-700 dark:text-amber-300"
            >
              <ShieldCheckIcon className="size-3.5 text-amber-500" />
              <span className="hidden sm:inline">{t("Approvals")}</span>
              <span className="font-mono font-semibold">{allApprovals.length}</span>
            </Button>
          )}
          <LocaleSwitcher />
          <ThemeToggleButton />
        </div>
      </header>

      {/* Main 2-column workbench (Left Bots/Chats/Items + Center Message Feed) */}
      <div className="flex min-h-0 min-w-0 flex-1 overflow-hidden">
        {/* Left sidebar (desktop) */}
        <aside className="bg-muted/20 hidden w-68 shrink-0 border-r lg:flex lg:flex-col">
          <ChatSidebarPanel
            bots={bots}
            selectedBotId={selectedBotId}
            busyBotIds={busyBotIds}
            onSelectBot={selectBot}
            onNewBot={() => setCreateBotOpen(true)}
            chats={botChats}
            botHomeChatId={botHomeChatId}
            activeChatId={activeChatId}
            onSelectChat={selectChat}
            onNewChat={() => setNewChatOpen(true)}
            botItems={botItems}
            allApprovals={allApprovals}
            selectedItemId={selectedItemId}
            onSelectItem={selectItem}
            itemTab={itemTab}
            onItemTabChange={handleItemTabChange}
          />
        </aside>

        {/* Center message column */}
        <main className="flex min-h-0 min-w-0 flex-1 flex-col overflow-hidden">
          {stream.streamError && (
            <div className="px-3 pt-2.5 sm:px-4">
              <Alert variant="destructive">
                <AlertCircleIcon />
                <AlertDescription className="flex items-center justify-between gap-2">
                  <span>{stream.streamError}</span>
                  <Button type="button" size="xs" variant="outline" onClick={stream.clearError}>
                    {t("Dismiss")}
                  </Button>
                </AlertDescription>
              </Alert>
            </div>
          )}

          {/* Global Needs-you quick approval strip */}
          <ApprovalStrip
            items={allApprovals}
            onSelectItem={selectItem}
            onAnswered={(updated) => {
              if (selectedItemId === updated.id) setSelectedItemId(null);
              refreshWorkspace();
            }}
            onViewAll={() => {
              setItemTab("approvals");
              if (typeof window !== "undefined" && window.innerWidth < 1024) {
                setMobileLeftOpen(true);
              }
            }}
          />

          {/* Scrollable feed */}
          <div className="flex min-h-0 min-w-0 flex-1 flex-col overflow-y-auto">
            <MessageFeed
              messages={stream.messages}
              optimistic={stream.optimistic}
              drafts={stream.activeDrafts}
              loading={stream.loading}
              bots={bots}
              activeBot={selectedBot}
            />
          </div>

          {/* Bottom fixed composer with @mention autocomplete & Direct Instruction toggle */}
          <div className="bg-background relative shrink-0 border-t px-3 py-2.5 sm:px-4">
            {/* @mention autocomplete dropdown */}
            {mention && mentionCandidates.length > 0 && inputMode === "chat" && (
              <div
                role="listbox"
                aria-label={t("Mention a Bot")}
                className="bg-popover text-popover-foreground absolute right-3 bottom-full left-3 z-20 mb-1.5 max-h-52 overflow-y-auto rounded-lg border p-1 shadow-md sm:right-auto sm:left-4 sm:w-80"
              >
                {mentionCandidates.map((b, idx) => {
                  const Icon = botRoleIcon(b.role_template);
                  const active = idx === mentionIdx;
                  return (
                    <button
                      key={b.id}
                      type="button"
                      role="option"
                      aria-selected={active}
                      onMouseDown={(e) => {
                        e.preventDefault();
                        insertMention(b);
                      }}
                      className={cn(
                        "flex w-full items-center gap-2 rounded-md px-2.5 py-1.5 text-left text-xs transition-colors",
                        active ? "bg-accent text-accent-foreground" : "hover:bg-muted/60",
                      )}
                    >
                      <Icon className={cn("size-3.5 shrink-0", botRoleIconColorClass(b.role_template))} />
                      <span className="truncate font-medium">{b.title}</span>
                      <span className="text-muted-foreground ml-auto font-mono text-[11px]">@{b.name}</span>
                    </button>
                  );
                })}
              </div>
            )}

            <div className="mb-2 flex flex-wrap items-center justify-between gap-2">
              <ToggleGroup
                type="single"
                variant="outline"
                size="sm"
                spacing={0}
                value={inputMode}
                onValueChange={(v) => {
                  if (v === "chat" || v === "instruct") setInputMode(v);
                }}
              >
                <ToggleGroupItem value="chat" className="gap-1.5 text-xs">
                  <MessageSquareIcon className="size-3.5" aria-hidden="true" />
                  {t("Chat")}
                </ToggleGroupItem>
                <ToggleGroupItem value="instruct" className="gap-1.5 text-xs">
                  <TerminalIcon className="size-3.5" aria-hidden="true" />
                  {t("Direct instruction")}
                </ToggleGroupItem>
              </ToggleGroup>

              <div className="flex items-center gap-2">
                {activeChat && activeChat.id !== botHomeChatId && (
                  <Badge variant="secondary" className="hidden max-w-44 truncate text-[10px] sm:inline-flex">
                    {activeChat.title}
                  </Badge>
                )}
                <span className="text-muted-foreground hidden font-mono text-[11px] sm:inline">
                  {streamStatusLabel}
                </span>
              </div>
            </div>

            <form
              onSubmit={(e) => {
                e.preventDefault();
                void handleSend();
              }}
              className="flex items-end gap-2"
            >
              <Textarea
                ref={textareaRef}
                rows={2}
                value={draftText}
                disabled={sending || !selectedBot || Boolean(activeChat?.closed_at && inputMode === "chat")}
                onChange={(e) => {
                  const val = e.target.value;
                  setDraftText(val);
                  if (inputMode === "chat") {
                    const cursor = e.target.selectionStart ?? val.length;
                    const found = detectMention(val, cursor);
                    setMention(found);
                    setMentionIdx(0);
                  } else {
                    setMention(null);
                  }
                }}
                onKeyDown={(e) => {
                  if (mention && mentionCandidates.length > 0 && inputMode === "chat") {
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
                placeholder={
                  inputMode === "instruct"
                    ? t("Send a direct scheduling instruction to {bot}…", { bot: selectedBot?.title ?? t("Bot") })
                    : t("Message {bot}, or use @botname to route to another Bot (Enter to send)", {
                        bot: selectedBot?.title ?? t("Bot"),
                      })
                }
                className="max-h-36 min-h-[44px] min-w-0 flex-1 resize-none text-sm"
              />
              <Button
                type="submit"
                size="icon"
                disabled={
                  sending || !selectedBot || !draftText.trim() || Boolean(activeChat?.closed_at && inputMode === "chat")
                }
                aria-label={t("Send")}
                className="size-10 shrink-0"
              >
                {sending ? <Loader2Icon className="size-4 animate-spin" /> : <SendIcon className="size-4" />}
              </Button>
            </form>
          </div>
        </main>
      </div>

      {/* Mobile Left Sheet (Bots, Conversations & Items) */}
      <Sheet open={mobileLeftOpen} onOpenChange={setMobileLeftOpen}>
        <SheetContent side="left" className="w-76 p-0">
          <SheetHeader className="sr-only">
            <SheetTitle>{t("Bots & conversations")}</SheetTitle>
          </SheetHeader>
          <ChatSidebarPanel
            bots={bots}
            selectedBotId={selectedBotId}
            busyBotIds={busyBotIds}
            onSelectBot={selectBot}
            onNewBot={() => {
              setMobileLeftOpen(false);
              setCreateBotOpen(true);
            }}
            chats={botChats}
            botHomeChatId={botHomeChatId}
            activeChatId={activeChatId}
            onSelectChat={selectChat}
            onNewChat={() => {
              setMobileLeftOpen(false);
              setNewChatOpen(true);
            }}
            botItems={botItems}
            allApprovals={allApprovals}
            selectedItemId={selectedItemId}
            onSelectItem={selectItem}
            itemTab={itemTab}
            onItemTabChange={handleItemTabChange}
          />
        </SheetContent>
      </Sheet>

      {/* Right Bot Detail & Settings Sheet */}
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

      {/* Create Bot Dialog */}
      <CreateBotDialog
        open={createBotOpen}
        onOpenChange={setCreateBotOpen}
        existingBots={bots}
        profiles={profilesSnap.value ?? []}
        onCreated={(created) => {
          void botsSnap.refresh(true);
          setQueryBotId(created.id);
          setQueryChatId(created.home_chat_id ?? "");
        }}
      />

      {/* Item Detail Dialog */}
      <ItemDetailDialog
        item={selectedItem}
        bots={bots}
        open={itemDialogOpen && selectedItem !== null}
        onOpenChange={(o) => {
          setItemDialogOpen(o);
          if (!o) setSelectedItemId(null);
        }}
        onItemChanged={() => {
          refreshWorkspace();
        }}
      />

      {/* New topic Dialog */}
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
