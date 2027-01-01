"use client";

import * as React from "react";

import {
  AlertCircleIcon,
  ArrowUpIcon,
  CheckIcon,
  ChevronDownIcon,
  EllipsisIcon,
  FileIcon,
  Loader2Icon,
  PanelLeftIcon,
  RotateCcwIcon,
  SearchIcon,
  SlidersHorizontalIcon,
  UserPlusIcon,
  UsersIcon,
  XIcon,
} from "lucide-react";
import { toast } from "sonner";

import { BotDetailSheet } from "@/components/chat/bot-detail-sheet";
import { botAvatarClass, botAvatarEmoji, botModelLabel } from "@/components/chat/bot-meta";
import { ChatSidebarPanel } from "@/components/chat/chat-sidebar";
import { CreateBotDialog } from "@/components/chat/create-bot-dialog";
import { GroupChatDialog } from "@/components/chat/create-group-dialog";
import { ItemDetailDialog } from "@/components/chat/item-detail-dialog";
import { extractItemNumbers, MessageFeed } from "@/components/chat/message-feed";
import { useChatStream } from "@/components/chat/use-chat-stream";
import { LocaleSwitcher, ThemeToggleButton } from "@/components/shell/theme-controls";
import { Alert, AlertDescription } from "@/components/ui/alert";
import { Button } from "@/components/ui/button";
import {
  DropdownMenu,
  DropdownMenuContent,
  DropdownMenuItem,
  DropdownMenuLabel,
  DropdownMenuSeparator,
  DropdownMenuTrigger,
} from "@/components/ui/dropdown-menu";
import { Separator } from "@/components/ui/separator";
import { Sheet, SheetBody, SheetContent, SheetHeader, SheetTitle } from "@/components/ui/sheet";
import { SidebarTrigger } from "@/components/ui/sidebar";
import { Switch } from "@/components/ui/switch";
import { useQueryState } from "@/hooks/use-query-state";
import { useSnapshot } from "@/hooks/use-snapshot";
import { t } from "@/i18n";
import { ApiError, api } from "@/lib/api";
import type { AgentItem, AttachmentRef, BotInfo, GroupChatView, LLMProfile, RunCard } from "@/lib/types";
import { cn } from "@/lib/utils";

interface TaskMentionMatch {
  start: number;
  end: number;
  query: string;
}

function detectTaskMention(text: string, cursorPos: number): TaskMentionMatch | null {
  const before = text.slice(0, cursorPos);
  const match = before.match(/(?:^|\s)@([^\s@]*)$/);
  if (!match) return null;
  const query = match[1] ?? "";
  const atIndex = before.lastIndexOf("@");
  if (atIndex < 0) return null;
  return { start: atIndex, end: cursorPos, query };
}

export default function ChatPage() {
  const [queryBotId, setQueryBotId] = useQueryState("bot", "");
  const [queryGroupId, setQueryGroupId] = useQueryState("group", "");
  const [queryItem] = useQueryState("item", "");
  const [chatOverrideByBot, setChatOverrideByBot] = React.useState<Record<string, string>>({});
  const [draftText, setDraftText] = React.useState("");
  const [sending, setSending] = React.useState(false);
  const [switchingModel, setSwitchingModel] = React.useState(false);

  const [attachedRuns, setAttachedRuns] = React.useState<RunCard[]>([]);
  const [attachments, setAttachments] = React.useState<AttachmentRef[]>([]);
  const [uploading, setUploading] = React.useState(false);

  const [mobileLeftOpen, setMobileLeftOpen] = React.useState(false);
  const [detailSheetOpen, setDetailSheetOpen] = React.useState(false);
  const [detailRefreshNonce, setDetailRefreshNonce] = React.useState(0);
  const [createBotOpen, setCreateBotOpen] = React.useState(false);
  const [groupDialogOpen, setGroupDialogOpen] = React.useState(false);
  const [groupDialogAddTarget, setGroupDialogAddTarget] = React.useState<string | null>(null);
  const [membersSheetOpen, setMembersSheetOpen] = React.useState(false);
  const [togglingEnabled, setTogglingEnabled] = React.useState(false);

  const [itemDialogOpen, setItemDialogOpen] = React.useState(false);
  const [selectedItem, setSelectedItem] = React.useState<AgentItem | null>(null);

  const textareaRef = React.useRef<HTMLTextAreaElement | null>(null);
  const fileInputRef = React.useRef<HTMLInputElement | null>(null);
  const [mention, setMention] = React.useState<TaskMentionMatch | null>(null);
  const [mentionIdx, setMentionIdx] = React.useState(0);
  const [taskFilter, setTaskFilter] = React.useState("");

  const bootstrapFallbackRef = React.useRef(false);
  const bootstrapSnap = useSnapshot(
    "chat:bootstrap",
    async (signal) => {
      if (!bootstrapFallbackRef.current) {
        try {
          return await api.chatBootstrap(signal);
        } catch (err) {
          if (signal.aborted) throw err;
          if (!(err instanceof ApiError) || err.status !== 404) throw err;
          bootstrapFallbackRef.current = true;
        }
      }
      const [botsRes, groupsRes] = await Promise.all([
        api.bots(signal, { lite: true }),
        api.groups(signal).catch(() => ({ items: [] as GroupChatView[] })),
      ]);
      return {
        bots: botsRes.items ?? [],
        groups: groupsRes.items ?? [],
        chief_id: botsRes.chief_id ?? "",
      };
    },
    30_000,
  );
  // Only fetch runs when the @ mention popup is open; never poll full runs in background.
  const runsSnap = useSnapshot(mention ? "chat:runs" : null, (signal) => api.runs(signal, 200), 0);
  const profilesSnap = useSnapshot(
    "chat:profiles",
    async (signal) => {
      const res = await api.llmProfiles(signal).catch(() => ({ profiles: [] as LLMProfile[], items: [] }));
      return res.profiles;
    },
    0,
  );

  const [itemsCache, setItemsCache] = React.useState<Map<number, AgentItem>>(() => new Map());
  const requestedItemNumsRef = React.useRef<Set<number>>(new Set());

  const bots = bootstrapSnap.value?.bots ?? [];
  const groups = bootstrapSnap.value?.groups ?? [];
  const runs = runsSnap.value?.items ?? [];
  const chiefId = bootstrapSnap.value?.chief_id ?? "";

  const activeKind: "bot" | "group" = queryGroupId ? "group" : "bot";

  const selectedBot = React.useMemo(() => {
    if (activeKind === "group") return null;
    if (queryBotId) {
      const byQ = bots.find((b) => b.id === queryBotId || b.name === queryBotId);
      if (byQ) return byQ;
    }
    return bots.find((b) => b.id === chiefId) ?? bots[0] ?? null;
  }, [activeKind, bots, queryBotId, chiefId]);

  const selectedGroup = React.useMemo(() => {
    if (activeKind !== "group") return null;
    return groups.find((g) => g.id === queryGroupId) ?? null;
  }, [activeKind, groups, queryGroupId]);

  const botHomeChatId = selectedBot?.home_chat_id ?? "";
  const effectiveBotChatId = (selectedBot && chatOverrideByBot[selectedBot.id]) || botHomeChatId;
  const activeChatId = activeKind === "group" ? (selectedGroup?.id ?? null) : effectiveBotChatId || null;

  // Clear local override once bootstrap home_chat_id catches up to it.
  React.useEffect(() => {
    if (!selectedBot) return;
    const override = chatOverrideByBot[selectedBot.id];
    if (override && selectedBot.home_chat_id === override) {
      setChatOverrideByBot((prev) => {
        if (prev[selectedBot.id] !== override) return prev;
        const next = { ...prev };
        delete next[selectedBot.id];
        return next;
      });
    }
  }, [selectedBot, chatOverrideByBot]);

  const stream = useChatStream(activeChatId, {
    onItemUpdated: (updated) => {
      void bootstrapSnap.refresh(true);
      setItemsCache((prev) => {
        const next = new Map(prev);
        next.set(updated.number, updated);
        return next;
      });
      requestedItemNumsRef.current.add(updated.number);
    },
    onBotMessage: () => {
      void bootstrapSnap.refresh(true);
      setDetailRefreshNonce((n) => n + 1);
    },
  });

  // Skip initial SSE open (mount already calls loadHistory); only refresh on reconnect after a drop, debounced 2s.
  const streamWasLiveRef = React.useRef(false);
  const streamDisconnectedRef = React.useRef(false);
  const reconnectChatRef = React.useRef<string | null>(null);
  React.useEffect(() => {
    if (reconnectChatRef.current !== activeChatId) {
      reconnectChatRef.current = activeChatId;
      streamWasLiveRef.current = false;
      streamDisconnectedRef.current = false;
    }
    if (!activeChatId) return;
    if (stream.streamState === "reconnecting") {
      if (streamWasLiveRef.current) streamDisconnectedRef.current = true;
      return;
    }
    if (stream.streamState !== "live") return;
    if (!streamWasLiveRef.current) {
      streamWasLiveRef.current = true;
      return;
    }
    if (!streamDisconnectedRef.current) return;
    streamDisconnectedRef.current = false;
    const tmr = setTimeout(() => void stream.refreshHistory(), 2_000);
    return () => clearTimeout(tmr);
  }, [activeChatId, stream.streamState, stream.refreshHistory]);

  const busyBotIds = React.useMemo(() => {
    const set = new Set<string>();
    for (const d of stream.activeDrafts) {
      if (d.botId) set.add(d.botId);
      else if (selectedBot) set.add(selectedBot.id);
    }
    return set;
  }, [stream.activeDrafts, selectedBot]);

  // Fetch only the single deep-linked item (?item=<n>) instead of loading all items.
  React.useEffect(() => {
    if (!queryItem) return;
    const ac = new AbortController();
    void api
      .item(queryItem, ac.signal)
      .then((res) => {
        if (ac.signal.aborted || !res.item) return;
        setItemsCache((prev) => {
          const next = new Map(prev);
          next.set(res.item.number, res.item);
          return next;
        });
        requestedItemNumsRef.current.add(res.item.number);
        setSelectedItem(res.item);
        setItemDialogOpen(true);
      })
      .catch(() => {
        // Ignore missing or inaccessible deep-linked items.
      });
    return () => ac.abort();
  }, [queryItem]);

  // Batch-fetch only item numbers actually referenced in loaded messages (deduped and cached).
  React.useEffect(() => {
    const missing = new Set<number>();
    for (const msg of stream.messages) {
      if (msg.author === "operator" || msg.role === "user") continue;
      for (const num of extractItemNumbers(msg.text)) {
        if (!requestedItemNumsRef.current.has(num)) {
          missing.add(num);
        }
      }
    }
    if (missing.size === 0) return;
    const ids = [...missing];
    for (const id of ids) requestedItemNumsRef.current.add(id);
    let cancelled = false;
    void api
      .itemsByIds(ids)
      .then((res) => {
        if (cancelled || !res.items?.length) return;
        setItemsCache((prev) => {
          const next = new Map(prev);
          for (const it of res.items) next.set(it.number, it);
          return next;
        });
      })
      .catch(() => {
        // Allow retry on future message changes if the batch request failed.
        for (const id of ids) requestedItemNumsRef.current.delete(id);
      });
    return () => {
      cancelled = true;
    };
  }, [stream.messages]);

  const itemsByNumber = itemsCache;

  const popupRuns = React.useMemo(() => {
    if (!mention) return [];
    const q = (taskFilter || mention.query).trim().toLowerCase();
    const base = q
      ? runs.filter(
          (r) =>
            r.id.toLowerCase().includes(q) ||
            r.target.toLowerCase().includes(q) ||
            String(r.run_seq).includes(q) ||
            (r.objective ?? "").toLowerCase().includes(q) ||
            r.status.toLowerCase().includes(q),
        )
      : runs;
    return base.slice(0, 8);
  }, [mention, taskFilter, runs]);

  function selectBot(bot: BotInfo) {
    setQueryGroupId("");
    setQueryBotId(bot.id);
    setMention(null);
    setMobileLeftOpen(false);
    setTimeout(() => textareaRef.current?.focus(), 50);
  }

  function selectGroup(g: GroupChatView) {
    setQueryBotId("");
    setQueryGroupId(g.id);
    setMention(null);
    setMobileLeftOpen(false);
    setTimeout(() => textareaRef.current?.focus(), 50);
  }

  function insertTaskMention(run: RunCard) {
    if (mention) {
      const next = `${draftText.slice(0, mention.start)}${draftText.slice(mention.end)}`.replace(/^\s+/, "");
      setDraftText(next);
    }
    setMention(null);
    setTaskFilter("");
    setMentionIdx(0);
    setAttachedRuns((prev) => (prev.some((r) => r.id === run.id) ? prev : [...prev, run].slice(0, 10)));
    requestAnimationFrame(() => textareaRef.current?.focus());
  }

  async function handleFilesSelected(files: File[]) {
    if (files.length === 0 || uploading) return;
    setUploading(true);
    try {
      const res = await api.uploadChatFiles(files.slice(0, 8));
      setAttachments((prev) => [...prev, ...res.items].slice(0, 10));
    } catch (err) {
      toast.error((err as Error).message);
    } finally {
      setUploading(false);
    }
  }

  async function handleModelChange(bot: BotInfo, profileId: number) {
    if (switchingModel) return;
    setSwitchingModel(true);
    try {
      await api.updateBot(bot.id, { model_profile_id: profileId });
      await bootstrapSnap.refresh(true);
      toast.success(
        t("模型已切换为 {model}", {
          model: profileId > 0 ? botModelLabel(profileId, profilesSnap.value ?? []) : t("自动选模型"),
        }),
      );
    } catch (err) {
      toast.error((err as Error).message);
    } finally {
      setSwitchingModel(false);
    }
  }

  async function handleToggleEnabled(checked: boolean) {
    if (!selectedBot || togglingEnabled) return;
    setTogglingEnabled(true);
    try {
      await api.updateBot(selectedBot.id, { enabled: checked });
      await bootstrapSnap.refresh(true);
      setDetailRefreshNonce((n) => n + 1);
    } catch (err) {
      toast.error((err as Error).message);
    } finally {
      setTogglingEnabled(false);
    }
  }

  async function handleResetChat() {
    if (!activeChatId || activeKind === "group") return;
    try {
      const nextChat = await api.resetChat(activeChatId);
      if (selectedBot && nextChat?.id) {
        setChatOverrideByBot((prev) => ({ ...prev, [selectedBot.id]: nextChat.id }));
      }
      await bootstrapSnap.refresh(true);
      toast.success(t("已开启新的对话分段"));
    } catch (err) {
      toast.error((err as Error).message);
    }
  }

  async function handleSend() {
    const trimmed = draftText.trim();
    const hasContent = Boolean(trimmed) || attachedRuns.length > 0 || attachments.length > 0;
    if (!hasContent || sending || uploading) return;
    if (activeKind === "bot" && !selectedBot) return;
    if (activeKind === "group" && !selectedGroup) return;

    const runIds = attachedRuns.map((r) => r.id);
    const atts = attachments;
    const prevAttachedRuns = attachedRuns;

    // Display text saved for operator so bot receives clear natural-language mention of the run too.
    const runMentionPrefix =
      runIds.length > 0 && trimmed ? `（关联任务：${attachedRuns.map((r) => `${r.target} ${r.id}`).join("、")}）` : "";
    const serverText = runMentionPrefix ? `${runMentionPrefix}\n${trimmed}` : trimmed;

    setSending(true);
    setMention(null);
    const clientId = stream.addOptimisticUserMessage(
      serverText || atts.map((a) => a.name).join(", "),
      JSON.stringify({ runs: runIds, attachments: atts }),
    );
    setDraftText("");
    setAttachedRuns([]);
    setAttachments([]);

    try {
      if (activeKind === "bot" && selectedBot) {
        const res = await api.sendBotMessage(selectedBot.id, serverText, effectiveBotChatId || undefined, {
          run_ids: runIds,
          attachments: atts,
        });
        if (res.chat_id && res.chat_id !== activeChatId) {
          stream.removeOptimistic(clientId);
          setChatOverrideByBot((prev) => ({ ...prev, [selectedBot.id]: res.chat_id }));
        } else {
          stream.bindOptimisticTurn(clientId, res.turn_id);
        }
      } else if (selectedGroup) {
        await api.sendGroupMessage(selectedGroup.id, serverText, {
          run_ids: runIds,
          attachments: atts,
        });
        setTimeout(() => void bootstrapSnap.refresh(true), 1500);
      }
      void bootstrapSnap.refresh(true);
      // Fallback safety: if SSE did not deliver echo within 8s, pull history from server.
      setTimeout(() => {
        void stream.refreshHistory();
      }, 8000);
    } catch (err) {
      stream.removeOptimistic(clientId);
      setDraftText(trimmed);
      setAttachedRuns(prevAttachedRuns);
      setAttachments(atts);
      toast.error((err as Error).message);
    } finally {
      setSending(false);
      requestAnimationFrame(() => textareaRef.current?.focus());
    }
  }

  function updateDraft(val: string, cursor: number) {
    setDraftText(val);
    const m = detectTaskMention(val, cursor);
    setMention(m);
    setTaskFilter(m ? m.query : "");
    setMentionIdx(0);
  }

  const modelProfiles = profilesSnap.value ?? [];
  const groupMembers = React.useMemo(() => {
    if (!selectedGroup) return [];
    const byId = new Map(bots.map((b) => [b.id, b]));
    return selectedGroup.bot_ids.map((id) => byId.get(id)).filter((b): b is BotInfo => Boolean(b));
  }, [selectedGroup, bots]);

  function renderSidebar() {
    return (
      <ChatSidebarPanel
        bots={bots}
        groups={groups}
        activeKind={activeKind}
        activeBotId={selectedBot?.id ?? null}
        activeGroupId={selectedGroup?.id ?? null}
        busyBotIds={busyBotIds}
        onSelectBot={selectBot}
        onSelectGroup={selectGroup}
        onCreateBot={() => {
          setMobileLeftOpen(false);
          setCreateBotOpen(true);
        }}
        onOpenGroupDialog={() => {
          setGroupDialogAddTarget(null);
          setGroupDialogOpen(true);
        }}
      />
    );
  }

  return (
    <div
      data-viewport-lock="true"
      className="flex h-[calc(100dvh-3.5rem-env(safe-area-inset-bottom))] min-h-0 min-w-0 flex-col overflow-hidden md:h-dvh"
    >
      <input
        ref={fileInputRef}
        type="file"
        multiple
        className="hidden"
        onChange={(e) => {
          const list = Array.from(e.target.files ?? []);
          void handleFilesSelected(list);
          e.target.value = "";
        }}
      />

      <header className="flex h-12 shrink-0 items-center justify-between gap-2 px-2.5 sm:px-3">
        <div className="flex min-w-0 items-center gap-1.5">
          <SidebarTrigger className="-ml-1" />
          <Separator orientation="vertical" className="mx-0.5 hidden data-[orientation=vertical]:h-4 sm:block" />
          <Button
            type="button"
            variant="ghost"
            size="icon-sm"
            className="lg:hidden"
            aria-label={t("对话与群聊")}
            onClick={() => setMobileLeftOpen(true)}
          >
            <PanelLeftIcon className="size-4" />
          </Button>

          <div className="bg-muted/60 flex min-w-0 max-w-[calc(100vw-11rem)] items-center gap-2 rounded-lg px-2.5 py-1 sm:max-w-md">
            {activeKind === "group" ? (
              <>
                <UsersIcon className="text-primary size-4 shrink-0" />
                <button
                  type="button"
                  onClick={() => setMembersSheetOpen(true)}
                  className="truncate text-left text-sm font-medium hover:underline"
                >
                  {selectedGroup?.title ?? t("群聊")}
                </button>
                <span className="text-muted-foreground hidden shrink-0 text-xs sm:inline">
                  {selectedGroup?.bot_ids.length ?? 0} {t("人")}
                </span>
              </>
            ) : (
              <>
                <span className="text-sm leading-none" aria-hidden="true">
                  {selectedBot ? botAvatarEmoji(selectedBot.role_template) : ""}
                </span>
                <button
                  type="button"
                  onClick={() => selectedBot && setDetailSheetOpen(true)}
                  className="truncate text-sm font-medium hover:underline"
                >
                  {selectedBot ? selectedBot.title : t("对话")}
                </button>
                {selectedBot && (
                  <span
                    className={cn(
                      "size-1.5 shrink-0 rounded-full",
                      botHeaderDotClass(selectedBot, busyBotIds.has(selectedBot.id)),
                    )}
                  />
                )}
              </>
            )}
          </div>
        </div>

        <div className="flex shrink-0 items-center gap-0.5">
          {activeKind === "group" && selectedGroup && (
            <>
              <Button
                type="button"
                variant="ghost"
                size="icon-sm"
                title={t("拉 Bot 进群")}
                aria-label={t("拉 Bot 进群")}
                onClick={() => {
                  setGroupDialogAddTarget(selectedGroup.id);
                  setGroupDialogOpen(true);
                }}
              >
                <UserPlusIcon className="size-4" />
              </Button>
              <Button
                type="button"
                variant="ghost"
                size="icon-sm"
                title={t("群成员")}
                aria-label={t("群成员")}
                onClick={() => setMembersSheetOpen(true)}
              >
                <UsersIcon className="size-4" />
              </Button>
            </>
          )}

          {activeKind === "bot" && selectedBot && (
            <>
              <Button
                type="button"
                variant="ghost"
                size="icon-sm"
                aria-label={t("Bot 资料与记忆")}
                title={t("Bot 资料与记忆")}
                onClick={() => setDetailSheetOpen(true)}
              >
                <SlidersHorizontalIcon className="size-4" />
              </Button>
              <DropdownMenu>
                <DropdownMenuTrigger asChild>
                  <Button type="button" variant="ghost" size="icon-sm" aria-label={t("更多选项")}>
                    <EllipsisIcon className="size-4" />
                  </Button>
                </DropdownMenuTrigger>
                <DropdownMenuContent align="end" className="w-52">
                  <div className="flex items-center justify-between px-2 py-1.5 text-xs">
                    <span>{t("启用 Bot")}</span>
                    <Switch
                      checked={selectedBot.enabled}
                      disabled={togglingEnabled}
                      onCheckedChange={(checked) => void handleToggleEnabled(checked)}
                      aria-label={t("启用 Bot")}
                    />
                  </div>
                  <DropdownMenuItem onSelect={() => void handleResetChat()}>
                    <RotateCcwIcon className="size-3.5" />
                    {t("开启新分段（清空上下文）")}
                  </DropdownMenuItem>
                  <DropdownMenuSeparator />
                  <DropdownMenuItem onSelect={() => setDetailSheetOpen(true)}>
                    <SlidersHorizontalIcon className="size-3.5" />
                    {t("Bot 资料与记忆")}
                  </DropdownMenuItem>
                </DropdownMenuContent>
              </DropdownMenu>
            </>
          )}
          <LocaleSwitcher />
          <ThemeToggleButton />
        </div>
      </header>

      <div className="flex min-h-0 min-w-0 flex-1 overflow-hidden">
        <aside className="hidden w-64 shrink-0 border-r lg:flex lg:flex-col">{renderSidebar()}</aside>

        <div className="bg-background relative flex min-h-0 min-w-0 flex-1 flex-col overflow-hidden">
          {stream.streamError && (
            <div className="mx-auto w-full max-w-3xl px-4 pt-2">
              <Alert variant="destructive" className="py-2">
                <AlertCircleIcon />
                <AlertDescription className="flex items-center justify-between gap-2 text-xs">
                  <span className="truncate">{stream.streamError}</span>
                  <Button type="button" size="xs" variant="ghost" onClick={stream.clearError}>
                    {t("关闭")}
                  </Button>
                </AlertDescription>
              </Alert>
            </div>
          )}

          {activeKind === "group" && selectedGroup ? (
            <div className="bg-muted/30 flex items-center gap-2 border-b px-4 py-2 text-xs">
              <UsersIcon className="text-muted-foreground size-3.5 shrink-0" />
              <span className="text-muted-foreground shrink-0">{t("群成员：")}</span>
              <div className="flex min-w-0 flex-wrap items-center gap-1.5">
                {groupMembers.slice(0, 8).map((b) => (
                  <span
                    key={b.id}
                    className="bg-background inline-flex items-center gap-1 rounded-full border px-2 py-0.5 text-[11px]"
                  >
                    <span>{botAvatarEmoji(b.role_template)}</span>
                    <span>{b.title}</span>
                  </span>
                ))}
              </div>
              <button
                type="button"
                onClick={() => setMembersSheetOpen(true)}
                className="text-primary ml-auto shrink-0 text-[11px] hover:underline"
              >
                {t("管理 / 模型")}
              </button>
            </div>
          ) : null}

          <MessageFeed
            key={activeChatId ?? "none"}
            messages={stream.messages}
            optimistic={stream.optimistic}
            drafts={stream.activeDrafts}
            loading={stream.loading}
            hasMore={stream.hasMore}
            loadingEarlier={stream.loadingEarlier}
            onLoadEarlier={() => void stream.loadEarlier()}
            bots={bots}
            activeBot={selectedBot}
            emptyTitle={activeKind === "group" ? (selectedGroup?.title ?? t("群聊")) : undefined}
            onPickSuggestion={(text) => {
              setDraftText(text);
              requestAnimationFrame(() => textareaRef.current?.focus());
            }}
            itemsByNumber={itemsByNumber}
            onOpenItem={(it) => {
              setSelectedItem(it);
              setItemDialogOpen(true);
            }}
          />

          <div className="relative shrink-0 px-3 pt-1 pb-2.5 sm:px-6 sm:pb-3">
            {mention && (
              <div
                role="listbox"
                aria-label={t("引用具体任务")}
                className="bg-popover text-popover-foreground absolute right-3 bottom-full left-3 z-20 mb-2 overflow-hidden rounded-xl border shadow-lg sm:right-auto sm:left-1/2 sm:w-full sm:max-w-[430px] sm:-translate-x-1/2"
              >
                <div className="flex items-center gap-2 border-b px-3 py-2">
                  <SearchIcon className="text-muted-foreground size-3.5 shrink-0" />
                  <input
                    value={taskFilter}
                    onChange={(e) => {
                      setTaskFilter(e.target.value);
                      setMentionIdx(0);
                    }}
                    onKeyDown={(e) => {
                      if (e.key === "Escape") setMention(null);
                      else if (e.key === "ArrowDown") {
                        e.preventDefault();
                        setMentionIdx((i) => (i + 1) % Math.max(1, popupRuns.length));
                      } else if (e.key === "ArrowUp") {
                        e.preventDefault();
                        setMentionIdx((i) => (i - 1 + Math.max(1, popupRuns.length)) % Math.max(1, popupRuns.length));
                      } else if (e.key === "Enter" && popupRuns[mentionIdx]) {
                        e.preventDefault();
                        insertTaskMention(popupRuns[mentionIdx]);
                      }
                    }}
                    placeholder={t("搜索具体任务（目标域名、任务 ID、序号）…")}
                    className="w-full bg-transparent text-xs outline-none"
                  />
                  <button
                    type="button"
                    onClick={() => setMention(null)}
                    className="text-muted-foreground hover:text-foreground"
                  >
                    <XIcon className="size-3.5" />
                  </button>
                </div>
                <div className="max-h-64 overflow-y-auto p-1.5">
                  {popupRuns.length === 0 ? (
                    <p className="text-muted-foreground px-2 py-5 text-center text-xs">
                      {runs.length === 0 ? t("目前还没有任务记录，可以直接给 Bot 下达目标创建") : t("没有匹配的任务")}
                    </p>
                  ) : (
                    popupRuns.map((r, idx) => (
                      <button
                        key={r.id}
                        type="button"
                        role="option"
                        aria-selected={idx === mentionIdx}
                        onMouseDown={(e) => {
                          e.preventDefault();
                          insertTaskMention(r);
                        }}
                        className={cn(
                          "flex w-full items-start gap-2.5 rounded-lg px-2.5 py-2 text-left transition-colors",
                          idx === mentionIdx ? "bg-accent" : "hover:bg-muted/60",
                        )}
                      >
                        <RunStatusDot status={r.status} />
                        <span className="min-w-0 flex-1">
                          <span className="flex items-center justify-between gap-2">
                            <span className="truncate text-xs font-medium">
                              {r.target} · #{r.run_seq}
                            </span>
                            <span className="text-muted-foreground shrink-0 text-[10px]">{r.status}</span>
                          </span>
                          <span className="text-muted-foreground mt-0.5 block truncate font-mono text-[10px]">
                            {r.id} · {t("轮次")} {r.rounds}
                          </span>
                        </span>
                      </button>
                    ))
                  )}
                </div>
              </div>
            )}

            <div className="mx-auto w-full max-w-3xl">
              <div className="bg-muted/45 focus-within:bg-background focus-within:ring-ring/25 border-border/60 rounded-2xl border transition-all focus-within:ring-2">
                {attachedRuns.length > 0 && (
                  <div className="flex flex-wrap gap-1.5 px-3 pt-2.5">
                    {attachedRuns.map((r) => (
                      <span
                        key={r.id}
                        className="bg-background inline-flex max-w-full items-center gap-1.5 rounded-lg border px-2 py-1 text-[11px] sm:max-w-56"
                      >
                        <RunStatusDot status={r.status} />
                        <span className="truncate font-medium">
                          {r.target} #{r.run_seq}
                        </span>
                        <button
                          type="button"
                          onClick={() => setAttachedRuns((prev) => prev.filter((x) => x.id !== r.id))}
                          className="text-muted-foreground hover:text-foreground"
                        >
                          <XIcon className="size-3" />
                        </button>
                      </span>
                    ))}
                  </div>
                )}

                {(attachments.length > 0 || uploading) && (
                  <div className="flex flex-wrap items-center gap-1.5 px-3 pt-2">
                    {attachments.map((a, i) => (
                      <span
                        key={a.url}
                        className="bg-background inline-flex max-w-full items-center gap-1.5 rounded-lg border px-2 py-1 text-[11px] sm:max-w-56"
                      >
                        {a.is_image ? (
                          <span aria-hidden="true">🖼️</span>
                        ) : (
                          <FileIcon className="text-muted-foreground size-3 shrink-0" />
                        )}
                        <span className="truncate">{a.name}</span>
                        <button
                          type="button"
                          onClick={() => setAttachments((prev) => prev.filter((_, idx) => idx !== i))}
                          className="text-muted-foreground hover:text-foreground"
                        >
                          <XIcon className="size-3" />
                        </button>
                      </span>
                    ))}
                    {uploading && (
                      <span className="text-muted-foreground inline-flex items-center gap-1 text-[11px]">
                        <Loader2Icon className="size-3 animate-spin" />
                        {t("上传中…")}
                      </span>
                    )}
                  </div>
                )}

                <textarea
                  ref={textareaRef}
                  rows={1}
                  value={draftText}
                  disabled={sending}
                  onPaste={(e) => {
                    const files = Array.from(e.clipboardData?.files ?? []);
                    if (files.length > 0) {
                      e.preventDefault();
                      void handleFilesSelected(files);
                    }
                  }}
                  onChange={(e) => {
                    updateDraft(e.target.value, e.target.selectionStart ?? e.target.value.length);
                    e.target.style.height = "auto";
                    e.target.style.height = `${Math.min(e.target.scrollHeight, 180)}px`;
                  }}
                  onKeyDown={(e) => {
                    if (mention && !e.nativeEvent.isComposing) {
                      if (e.key === "ArrowDown") {
                        e.preventDefault();
                        setMentionIdx((i) => (i + 1) % Math.max(1, popupRuns.length));
                        return;
                      }
                      if (e.key === "ArrowUp") {
                        e.preventDefault();
                        setMentionIdx((i) => (i - 1 + Math.max(1, popupRuns.length)) % Math.max(1, popupRuns.length));
                        return;
                      }
                      if ((e.key === "Enter" || e.key === "Tab") && popupRuns[mentionIdx]) {
                        e.preventDefault();
                        insertTaskMention(popupRuns[mentionIdx]);
                        return;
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
                  placeholder={composerPlaceholder(activeKind, Boolean(selectedBot))}
                  className="placeholder:text-muted-foreground/70 block max-h-44 min-h-11 w-full resize-none bg-transparent px-4 pt-3 pb-2 text-[14.5px] leading-relaxed outline-none"
                />

                <div className="flex items-center justify-between gap-2 px-3 pt-0.5 pb-2.5">
                  <div className="flex items-center gap-0.5">
                    <Button
                      type="button"
                      variant="ghost"
                      size="icon-xs"
                      disabled={uploading}
                      aria-label={t("上传文件或图片")}
                      title={t("上传文件或图片（也可直接粘贴图片）")}
                      onClick={() => fileInputRef.current?.click()}
                    >
                      {uploading ? <Loader2Icon className="size-4 animate-spin" /> : <PlusIconSvg />}
                    </Button>
                    <Button
                      type="button"
                      variant="ghost"
                      size="icon-xs"
                      aria-label={t("引用具体任务")}
                      title={t("引用具体任务（@）")}
                      onClick={() => {
                        const pos = textareaRef.current?.selectionStart ?? draftText.length;
                        const prefix = pos === 0 || /\s/.test(draftText[pos - 1] ?? "") ? "@" : " @";
                        const next = `${draftText.slice(0, pos)}${prefix}${draftText.slice(pos)}`;
                        setDraftText(next);
                        const caret = pos + prefix.length;
                        requestAnimationFrame(() => {
                          textareaRef.current?.focus();
                          textareaRef.current?.setSelectionRange(caret, caret);
                          updateDraft(next, caret);
                        });
                      }}
                    >
                      <span className="text-sm font-medium">@</span>
                    </Button>
                  </div>

                  <div className="flex min-w-0 items-center gap-2">
                    {renderModelSwitcher(
                      activeKind,
                      selectedBot,
                      groupMembers,
                      modelProfiles,
                      switchingModel,
                      (b, pid) => {
                        void handleModelChange(b, pid);
                      },
                      setMembersSheetOpen,
                    )}

                    <Button
                      type="button"
                      size="icon"
                      disabled={
                        sending ||
                        uploading ||
                        (!draftText.trim() && attachedRuns.length === 0 && attachments.length === 0)
                      }
                      aria-label={t("发送")}
                      onClick={() => void handleSend()}
                      className="size-7 rounded-full"
                    >
                      {sending ? <Loader2Icon className="size-3.5 animate-spin" /> : <ArrowUpIcon className="size-4" />}
                    </Button>
                  </div>
                </div>
              </div>

              <div className="text-muted-foreground/80 mt-1.5 flex items-center justify-center gap-2 text-[11px]">
                {composerFooterHint(activeKind, selectedBot ?? null)}
              </div>
            </div>
          </div>
        </div>
      </div>

      <Sheet open={membersSheetOpen} onOpenChange={setMembersSheetOpen}>
        <SheetContent side="right" size="sm">
          <SheetHeader>
            <SheetTitle>{t("群成员")}</SheetTitle>
          </SheetHeader>
          <SheetBody className="space-y-2 p-3">
            <Button
              type="button"
              size="sm"
              variant="outline"
              className="mb-2 w-full"
              onClick={() => {
                setMembersSheetOpen(false);
                setGroupDialogAddTarget(selectedGroup?.id ?? null);
                setGroupDialogOpen(true);
              }}
            >
              <UserPlusIcon className="size-3.5" />
              {t("拉更多 Bot 进群")}
            </Button>
            {groupMembers.map((m) => (
              <div key={m.id} className="space-y-2 rounded-xl border p-3">
                <div className="flex items-center gap-2.5">
                  <span
                    className={cn(
                      "flex size-8 items-center justify-center rounded-full text-base",
                      botAvatarClass(m.role_template),
                    )}
                  >
                    {botAvatarEmoji(m.role_template)}
                  </span>
                  <div className="min-w-0 flex-1">
                    <div className="truncate text-xs font-semibold">{m.title}</div>
                    <div className="text-muted-foreground text-[10px]">@{m.name}</div>
                  </div>
                  <ModelSelectDropdown
                    profiles={modelProfiles}
                    currentId={m.model_profile_id}
                    compact
                    onSelect={(pid) => void handleModelChange(m, pid)}
                  />
                </div>
                {selectedGroup && groupMembers.length > 1 && (
                  <Button
                    type="button"
                    size="xs"
                    variant="ghost"
                    className="text-muted-foreground w-full"
                    onClick={async () => {
                      try {
                        await api.removeGroupMember(selectedGroup.id, m.id);
                        await bootstrapSnap.refresh(true);
                        toast.success(t("已移出群聊"));
                      } catch (err) {
                        toast.error((err as Error).message);
                      }
                    }}
                  >
                    {t("移出本群")}
                  </Button>
                )}
              </div>
            ))}
          </SheetBody>
        </SheetContent>
      </Sheet>

      <Sheet open={mobileLeftOpen} onOpenChange={setMobileLeftOpen}>
        <SheetContent side="left" size="sm" className="w-[85vw] max-w-80">
          <SheetHeader className="sr-only">
            <SheetTitle>{t("对话与群聊")}</SheetTitle>
          </SheetHeader>
          {renderSidebar()}
        </SheetContent>
      </Sheet>

      <BotDetailSheet
        open={detailSheetOpen}
        onOpenChange={setDetailSheetOpen}
        bot={selectedBot}
        bots={bots}
        profiles={modelProfiles}
        refreshNonce={detailRefreshNonce}
        onBotUpdated={() => {
          void bootstrapSnap.refresh(true);
        }}
        onBotDeleted={(deletedId) => {
          if (selectedBot?.id === deletedId) setQueryBotId(chiefId || "");
          void bootstrapSnap.refresh(true);
        }}
      />

      <CreateBotDialog
        open={createBotOpen}
        onOpenChange={setCreateBotOpen}
        existingBots={bots}
        profiles={modelProfiles}
        onCreated={(created) => {
          void bootstrapSnap.refresh(true);
          setQueryGroupId("");
          setQueryBotId(created.id);
        }}
      />

      <GroupChatDialog
        open={groupDialogOpen}
        onOpenChange={setGroupDialogOpen}
        bots={bots}
        existingGroups={groups}
        initialAddToGroupId={groupDialogAddTarget}
        onDone={async (groupId) => {
          await bootstrapSnap.refresh(true);
          setQueryBotId("");
          setQueryGroupId(groupId);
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
        onItemChanged={(updated) => {
          if (updated) {
            setSelectedItem(updated);
            setItemsCache((prev) => {
              const next = new Map(prev);
              next.set(updated.number, updated);
              return next;
            });
            requestedItemNumsRef.current.add(updated.number);
          } else if (selectedItem) {
            const num = selectedItem.number;
            void api
              .item(String(num))
              .then((res) => {
                setItemsCache((prev) => {
                  const next = new Map(prev);
                  next.set(res.item.number, res.item);
                  return next;
                });
              })
              .catch(() => undefined);
          }
        }}
      />
    </div>
  );
}

function PlusIconSvg() {
  return (
    <svg
      viewBox="0 0 24 24"
      fill="none"
      stroke="currentColor"
      strokeWidth="2"
      strokeLinecap="round"
      className="size-4"
      aria-hidden="true"
    >
      <path d="M12 5v14M5 12h14" />
    </svg>
  );
}

function RunStatusDot({ status }: { status: string }) {
  return <span className={cn("mt-1 inline-block size-2 shrink-0 rounded-full", runStatusDotClass(status))} />;
}

function runStatusDotClass(status: string): string {
  if (status === "running") return "animate-pulse bg-emerald-500";
  if (status === "done") return "bg-emerald-500/70";
  if (status === "error" || status === "failed") return "bg-red-500";
  return "bg-amber-400";
}

function botHeaderDotClass(bot: BotInfo, busy: boolean): string {
  if (!bot.enabled) return "bg-muted-foreground/40";
  if (bot.state === "thinking" || busy) return "bg-primary animate-pulse";
  return "bg-emerald-500";
}

function composerPlaceholder(kind: "bot" | "group", hasBot: boolean): string {
  if (kind === "group") return t("在群里发话：@ 引用任务；点名专家处理，不点名由总管协调");
  void hasBot;
  return t("有问题尽管问，@ 可引用具体任务…");
}

function composerFooterHint(kind: "bot" | "group", bot: BotInfo | null): string {
  if (kind === "group") return t("群聊：点名 Bot 名字/网名优先回答，回复里 @同伴 会自动叫来接话");
  return bot ? t("正在与 {bot} 对话", { bot: bot.title }) : "";
}

function renderModelSwitcher(
  kind: "bot" | "group",
  bot: BotInfo | null,
  groupMembers: BotInfo[],
  profiles: LLMProfile[],
  switching: boolean,
  onChange: (bot: BotInfo, profileId: number) => void,
  openMembers: (open: boolean) => void,
): React.ReactNode {
  if (kind === "bot" && bot) {
    return (
      <ModelSelectDropdown
        profiles={profiles}
        currentId={bot.model_profile_id}
        disabled={switching}
        onSelect={(pid) => {
          void onChange(bot, pid);
        }}
      />
    );
  }
  if (kind !== "group") return null;
  return (
    <DropdownMenu>
      <DropdownMenuTrigger asChild>
        <button
          type="button"
          className="text-muted-foreground hover:text-foreground hover:bg-muted flex max-w-40 items-center gap-1 rounded-md px-2 py-1 text-xs transition-colors"
        >
          <span className="truncate">{t("成员模型")}</span>
          <ChevronDownIcon className="size-3" />
        </button>
      </DropdownMenuTrigger>
      <DropdownMenuContent align="end" className="max-h-80 w-64 overflow-y-auto">
        <DropdownMenuLabel className="text-xs">{t("单独指定群成员模型")}</DropdownMenuLabel>
        {groupMembers.map((m) => (
          <DropdownMenuItem key={m.id} onSelect={() => openMembers(true)} className="justify-between">
            <span className="truncate">
              {botAvatarEmoji(m.role_template)} {m.title}
            </span>
            <span className="text-muted-foreground max-w-24 truncate text-[10px]">
              {botModelLabel(m.model_profile_id, profiles)}
            </span>
          </DropdownMenuItem>
        ))}
      </DropdownMenuContent>
    </DropdownMenu>
  );
}

function ModelSelectDropdown({
  profiles,
  currentId,
  disabled,
  compact,
  onSelect,
}: {
  profiles: LLMProfile[];
  currentId: number;
  disabled?: boolean;
  compact?: boolean;
  onSelect: (profileId: number) => void;
}) {
  const label = botModelLabel(currentId, profiles);
  return (
    <DropdownMenu>
      <DropdownMenuTrigger asChild>
        <button
          type="button"
          disabled={disabled}
          className={cn(
            "text-muted-foreground hover:text-foreground hover:bg-muted flex max-w-32 items-center gap-1 rounded-md text-xs transition-colors sm:max-w-44",
            compact ? "px-1.5 py-0.5" : "px-2 py-1",
          )}
          title={t("切换模型")}
        >
          <span className="truncate">{label}</span>
          <ChevronDownIcon className="size-3 shrink-0" />
        </button>
      </DropdownMenuTrigger>
      <DropdownMenuContent align="end" className="max-h-72 w-60 overflow-y-auto">
        <DropdownMenuItem onSelect={() => onSelect(0)}>
          <span className="flex-1 truncate">{t("自动选模型")}</span>
          {currentId === 0 && <CheckIcon className="size-3.5" />}
        </DropdownMenuItem>
        <DropdownMenuSeparator />
        {profiles.map((p) => (
          <DropdownMenuItem key={p.id} onSelect={() => onSelect(p.id)}>
            <span className="min-w-0 flex-1">
              <span className="block truncate">{p.model || p.name}</span>
              <span className="text-muted-foreground block truncate text-[10px]">{p.name}</span>
            </span>
            {currentId === p.id && <CheckIcon className="size-3.5 shrink-0" />}
          </DropdownMenuItem>
        ))}
      </DropdownMenuContent>
    </DropdownMenu>
  );
}
