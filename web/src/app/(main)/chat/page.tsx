"use client";

import * as React from "react";

import Link from "next/link";

import {
  ArrowUpIcon,
  ArrowUpRightIcon,
  BarChart3Icon,
  Bot,
  ChevronDownIcon,
  ChevronRightIcon,
  KeyRoundIcon,
  ListChecksIcon,
  Loader2Icon,
  MessageSquarePlusIcon,
  MoreHorizontalIcon,
  PanelLeftCloseIcon,
  PanelLeftIcon,
  PanelLeftOpenIcon,
  PaperclipIcon,
  PencilIcon,
  PinIcon,
  PinOffIcon,
  PlusIcon,
  RotateCcwIcon,
  ShieldAlertIcon,
  Square,
  SquarePenIcon,
  Trash2Icon,
  XIcon,
  ZapIcon,
} from "lucide-react";
import { toast } from "sonner";

import { ApprovalExecutionFocus, useApprovalFocus, useApprovalHistory } from "@/components/approval-execution-focus";
import { MentionTextarea } from "@/components/mention-textarea";
import { ScrollToBottomButton, useStickyBottomScroll } from "@/components/scroll-to-bottom-button";
import { SideQuestionButton, SideQuestionWorkspace } from "@/components/side-question-workspace";
import { StatusBadge } from "@/components/status-badge";
import { TodoPopover } from "@/components/todo-popover";
import { Transcript } from "@/components/transcript";
import {
  AlertDialog,
  AlertDialogAction,
  AlertDialogCancel,
  AlertDialogContent,
  AlertDialogDescription,
  AlertDialogFooter,
  AlertDialogHeader,
  AlertDialogTitle,
} from "@/components/ui/alert-dialog";
import { Badge } from "@/components/ui/badge";
import { Button } from "@/components/ui/button";
import { Checkbox } from "@/components/ui/checkbox";
import {
  DropdownMenu,
  DropdownMenuContent,
  DropdownMenuGroup,
  DropdownMenuItem,
  DropdownMenuSeparator,
  DropdownMenuTrigger,
} from "@/components/ui/dropdown-menu";
import { Popover, PopoverContent, PopoverTrigger } from "@/components/ui/popover";
import { ScrollArea } from "@/components/ui/scroll-area";
import { Select, SelectContent, SelectGroup, SelectItem, SelectTrigger, SelectValue } from "@/components/ui/select";
import { Sheet, SheetContent, SheetDescription, SheetHeader, SheetTitle } from "@/components/ui/sheet";
import { Skeleton } from "@/components/ui/skeleton";
import { Spinner } from "@/components/ui/spinner";
import { useQueryState } from "@/hooks/use-query-state";
import { useSideQuestions } from "@/hooks/use-side-questions";
import { intlLocale, t } from "@/i18n";
import { api } from "@/lib/api";
import { getToken } from "@/lib/api-fetch";
import { nextSelectedIdForAgentFilter, resolveDraftAgentKey } from "@/lib/chat-agent-filter";
import { shouldSubmitOnKey, useChatSendMode } from "@/lib/chat-send-mode";
import { findingCategoryMeta, priorityTierClass } from "@/lib/finding-taxonomy-meta";
import { formatBytes, formatTokens } from "@/lib/format";
import { getLocalStorageValue, removeLocalStorageValue, setLocalStorageValue } from "@/lib/local-storage.client";
import { lootLivenessBadge, normalizeLootTier } from "@/lib/loot-meta";
import { lootProviderMeta } from "@/lib/loot-providers";
import { updateQuery } from "@/lib/navigation";
import { isBtwCommand } from "@/lib/side-questions";
import type { Activity, Agent, ChatAttachment, Conversation, Finding, LLMProfile, LootFunnelItem } from "@/lib/types";
import { cn } from "@/lib/utils";

import { chatPageReducer, conversationIsPinned, initChatPageState } from "./_state/chat-page.reducer";
import { chatViewReducer, initChatViewState } from "./_state/chat-view.reducer";
import { draftChatReducer, initialDraftChatState } from "./_state/draft-chat.reducer";

// HISTORY_PAGE is how many steps one history page loads: the latest page on open,
// then one more page each time the user scrolls to the top. Kept modest so a long
// thread stays snappy (only ~a page of rows is in the DOM until you scroll up).
const HISTORY_PAGE = 200;

// Which agent groups the user has collapsed in the left rail. Persisted so the
// rail looks the same after a reload; unknown keys are harmless (a deleted agent
// simply never renders a group again).
const COLLAPSED_AGENTS_KEY = "safeguard.chat.collapsed-agents";
// The conversation that was open when the user last left the chat page. The
// sidebar links to a bare /chat, so without this, coming back from another page
// always lands on the empty draft view. A ?c= in the URL takes precedence.
const LAST_CONVERSATION_KEY = "safeguard.chat.last-conversation";
const RAIL_COLLAPSED_KEY = "safeguard.chat.rail-collapsed";
const MAX_CACHED_HISTORIES = 20;

type CachedConvHistory = {
  items: Activity[];
  cursor: number;
  earliest: number;
  hasMore: boolean;
  running: boolean;
};

type ConvHistoryPage = { items: Activity[]; cursor: number; running: boolean; hasMore: boolean };

// Module-level session-scoped SWR cache so returning from other routes or switching
// between recent conversations renders immediately without repeating 3-hop waits.
let chatCacheToken = "";
let cachedCatalog: { agents: Agent[]; profiles: LLMProfile[] } | null = null;
let cachedConversations: Conversation[] | null = null;
const cachedHistoryByConv = new Map<number, CachedConvHistory>();
const inflightHistoryByConv = new Map<number, Promise<ConvHistoryPage>>();

function syncChatCacheToken(): string {
  if (typeof window === "undefined") return "";
  const token = getToken() ?? "";
  if (token !== chatCacheToken) {
    cachedCatalog = null;
    cachedConversations = null;
    cachedHistoryByConv.clear();
    inflightHistoryByConv.clear();
    chatCacheToken = token;
  }
  return token;
}

function getCachedHistory(convId: number): CachedConvHistory | undefined {
  syncChatCacheToken();
  return cachedHistoryByConv.get(convId);
}

function putCachedHistory(convId: number, entry: CachedConvHistory) {
  syncChatCacheToken();
  cachedHistoryByConv.delete(convId);
  cachedHistoryByConv.set(convId, entry);
  if (cachedHistoryByConv.size > MAX_CACHED_HISTORIES) {
    const oldest = cachedHistoryByConv.keys().next().value;
    if (oldest !== undefined) cachedHistoryByConv.delete(oldest);
  }
}

function fetchConversationHistoryDeduped(convId: number): Promise<ConvHistoryPage> {
  const token = syncChatCacheToken();
  const existing = inflightHistoryByConv.get(convId);
  if (existing) return existing;
  const req = api
    .conversationHistory(convId, 0, HISTORY_PAGE)
    .then((r) => {
      if (syncChatCacheToken() === token && !cachedHistoryByConv.has(convId)) {
        putCachedHistory(convId, {
          items: r.items,
          cursor: r.cursor,
          earliest: r.items[0]?.seq ?? 0,
          hasMore: r.hasMore,
          running: r.running,
        });
      }
      return r;
    })
    .finally(() => {
      inflightHistoryByConv.delete(convId);
    });
  inflightHistoryByConv.set(convId, req);
  return req;
}

function ChatTranscriptSkeleton() {
  return (
    <div
      role="status"
      aria-busy="true"
      aria-label={t("Loading the conversation…")}
      className="mx-auto w-full max-w-4xl space-y-4 px-3 py-4 sm:px-5"
    >
      <div className="flex justify-end">
        <Skeleton className="h-10 w-52 max-w-[75%] rounded-2xl rounded-tr-sm" />
      </div>
      <div className="space-y-2">
        <Skeleton className="h-4 w-3/4 max-w-md rounded-md" />
        <Skeleton className="h-20 w-full rounded-xl" />
      </div>
      <div className="flex justify-end">
        <Skeleton className="h-9 w-40 max-w-[65%] rounded-2xl rounded-tr-sm" />
      </div>
      <Skeleton className="h-16 w-11/12 rounded-xl" />
    </div>
  );
}

// AgentGroup is one collapsible section of the left rail: all unpinned
// conversations of a single agent, newest activity first.
interface AgentGroup {
  key: string;
  name: string;
  conversations: Conversation[];
  runningCount: number;
}

// groupByAgent buckets conversations by agent, preserving the incoming order
// both inside a group and across groups. The server already sorts by updated_at
// DESC, so first-appearance order == most-recently-active group first.
function groupByAgent(conversations: Conversation[], agentByKey: Map<string, Agent>): AgentGroup[] {
  const groups = new Map<string, AgentGroup>();
  for (const conversation of conversations) {
    let group = groups.get(conversation.agent_key);
    if (!group) {
      group = {
        key: conversation.agent_key,
        name: agentByKey.get(conversation.agent_key)?.name || conversation.agent_key,
        conversations: [],
        runningCount: 0,
      };
      groups.set(conversation.agent_key, group);
    }
    group.conversations.push(conversation);
    if (conversation.running) group.runningCount++;
  }
  return [...groups.values()];
}

// LiveBadge is the small pulsing "live" chip reused from the task's main-agent
// console — shown while a turn is streaming.
function LiveBadge() {
  return (
    <span className="inline-flex items-center gap-1 rounded bg-blue-500/15 px-1.5 py-0.5 text-[10px] font-medium text-blue-600 dark:text-blue-400">
      <span className="size-1 animate-pulse rounded-full bg-blue-500" />
      {t("Live")}
    </span>
  );
}

function RailToggleButton({
  railCollapsed,
  runningCount,
  onOpenMobileDrawer,
  onToggleDesktopRail,
}: {
  railCollapsed: boolean;
  runningCount: number;
  onOpenMobileDrawer: () => void;
  onToggleDesktopRail: () => void;
}) {
  return (
    <>
      <Button
        type="button"
        variant="ghost"
        size="icon-sm"
        className="relative shrink-0 lg:hidden"
        onClick={onOpenMobileDrawer}
        aria-label={t("Open conversations")}
        title={t("Open conversations")}
      >
        <PanelLeftIcon className="size-4" />
        {runningCount > 0 && (
          <span aria-hidden="true" className="absolute top-1.5 right-1.5 size-1.5 rounded-full bg-blue-500" />
        )}
      </Button>
      <Button
        type="button"
        variant="ghost"
        size="icon-sm"
        className="hidden shrink-0 lg:inline-flex"
        onClick={onToggleDesktopRail}
        aria-label={railCollapsed ? t("Show conversations") : t("Hide conversations")}
        title={railCollapsed ? t("Show conversations") : t("Hide conversations")}
      >
        {railCollapsed ? <PanelLeftOpenIcon className="size-4" /> : <PanelLeftCloseIcon className="size-4" />}
      </Button>
    </>
  );
}

// Composer is the shared bottom input (textarea grows to a cap, Enter sends,
// Shift+Enter newlines) — the same affordance across DraftChat and ChatView.
function Composer({
  value,
  onChange,
  onSend,
  disabled,
  placeholder,
  leftSlot,
  profileSlot,
  rightSlot,
  running,
  onStop,
  stopDisabled,
  attachments,
  onPickFiles,
  onRemoveAttachment,
  uploading,
  allowBtw,
}: {
  value: string;
  onChange: (v: string) => void;
  onSend: () => void;
  disabled: boolean;
  placeholder: string;
  leftSlot?: React.ReactNode;
  profileSlot?: React.ReactNode;
  rightSlot?: React.ReactNode;
  running?: boolean;
  onStop?: () => void;
  stopDisabled?: boolean;
  // Upload method 1: the paperclip button + attachment chip preview only appear when onPickFiles is provided.
  attachments?: ChatAttachment[];
  onPickFiles?: (files: File[]) => void;
  onRemoveAttachment?: (path: string) => void;
  uploading?: boolean;
  allowBtw?: boolean;
}) {
  const fileInputRef = React.useRef<HTMLInputElement>(null);
  const atts = attachments ?? [];
  // The send key binding comes from system settings (localStorage); Enter sends by default.
  const sendMode = useChatSendMode();
  function onKeyDown(e: React.KeyboardEvent<HTMLTextAreaElement>) {
    if (!shouldSubmitOnKey(e, sendMode)) return;
    e.preventDefault();
    onSend();
  }
  return (
    <div className="bg-background/80 shrink-0 border-t px-2.5 pt-2 pb-[max(0.625rem,env(safe-area-inset-bottom))] backdrop-blur-xs sm:px-4 sm:py-3">
      <div className="mx-auto w-full max-w-4xl">
        <div className="border-input bg-card focus-within:border-ring/60 focus-within:ring-ring/20 rounded-xl border shadow-xs transition-colors focus-within:ring-2">
          {atts.length > 0 && (
            <div className="border-border/60 flex flex-wrap gap-1.5 border-b px-3 py-2">
              {atts.map((a) => (
                <div
                  key={a.path}
                  className="bg-muted/50 flex max-w-full items-center gap-1.5 rounded-md border px-2 py-1 text-xs"
                  title={a.path}
                >
                  <PaperclipIcon className="text-primary size-3 shrink-0" />
                  <span className="max-w-[min(12rem,55vw)] truncate">{a.name}</span>
                  <span className="text-muted-foreground shrink-0">{formatBytes(a.size)}</span>
                  {onRemoveAttachment && (
                    <button
                      type="button"
                      className="text-muted-foreground hover:text-foreground ml-0.5"
                      onClick={() => onRemoveAttachment(a.path)}
                      title={t("Remove")}
                    >
                      <XIcon className="size-3" />
                    </button>
                  )}
                </div>
              ))}
            </div>
          )}
          <MentionTextarea
            className="max-h-36 min-h-[2.75rem] w-full resize-none rounded-none border-0 bg-transparent px-3 pt-2.5 pb-1.5 shadow-none focus-visible:border-transparent focus-visible:ring-0 disabled:bg-transparent sm:max-h-44 dark:bg-transparent dark:disabled:bg-transparent"
            rows={1}
            placeholder={placeholder}
            value={value}
            disabled={disabled && !(running && allowBtw)}
            onValueChange={onChange}
            onKeyDown={onKeyDown}
          />
          <div className="flex flex-wrap items-center justify-between gap-x-2 gap-y-1.5 px-2 pt-1 pb-2">
            <div className="flex min-w-0 flex-1 flex-wrap items-center gap-1">
              {leftSlot}
              {profileSlot}
              {onPickFiles && (
                <>
                  <input
                    ref={fileInputRef}
                    type="file"
                    multiple
                    className="hidden"
                    onChange={(e) => {
                      // A FileList is live-bound to the input element: snapshot it into an array first, then clear value,
                      // otherwise the async onPickFiles (which may need to create a conversation first in draft mode) resumes with an empty list.
                      const picked = Array.from(e.target.files ?? []);
                      e.target.value = ""; // allow re-picking the same file
                      if (picked.length > 0) onPickFiles(picked);
                    }}
                  />
                  <Button
                    size="icon-sm"
                    variant="ghost"
                    className="text-muted-foreground hover:text-foreground size-7"
                    onClick={() => fileInputRef.current?.click()}
                    disabled={disabled || uploading}
                    title={t("Upload files")}
                    aria-label={t("Upload files")}
                  >
                    {uploading ? <Loader2Icon className="size-4 animate-spin" /> : <PaperclipIcon className="size-4" />}
                  </Button>
                </>
              )}
            </div>
            <div className="flex shrink-0 items-center gap-1.5">
              {rightSlot}
              {running && allowBtw && isBtwCommand(value) && (
                <Button
                  size="icon-sm"
                  className="rounded-lg"
                  onClick={onSend}
                  aria-label={t("Send side question")}
                  title={t("Send side question")}
                >
                  <ArrowUpIcon />
                </Button>
              )}
              {running ? (
                // while a run is in flight the send button becomes a stop button —
                // aborts just this session (the trigger queue keeps going).
                <Button
                  size="icon-sm"
                  variant="destructive"
                  className="rounded-lg"
                  onClick={onStop}
                  disabled={stopDisabled}
                  title={t("Stop this run")}
                >
                  <Square className="size-3.5 fill-current" />
                </Button>
              ) : (
                <Button
                  size="icon-sm"
                  className="rounded-lg"
                  onClick={onSend}
                  disabled={disabled || (!value.trim() && atts.length === 0)}
                  title={t("Send message")}
                  aria-label={t("Send message")}
                >
                  <ArrowUpIcon />
                </Button>
              )}
            </div>
          </div>
        </div>
      </div>
    </div>
  );
}

// LLMProfilePicker shows the active LLM config inline in the composer toolbar
// and lets the user switch it via a Popover. `selected` is the profile id or null for default.
function LLMProfilePicker({
  profiles,
  selected,
  onChange,
  disabled,
}: {
  profiles: LLMProfile[];
  selected: number | null;
  onChange: (id: number | null) => void;
  disabled?: boolean;
}) {
  const [open, setOpen] = React.useState(false);
  const activeDefault = profiles.find((p) => p.is_default);
  const current = selected != null ? profiles.find((p) => Number(p.id) === selected) : null;
  let label = t("Default");
  if (current) label = current.name;
  else if (activeDefault) label = t("Default ({name})", { name: activeDefault.name });

  return (
    <Popover open={open} onOpenChange={disabled ? undefined : setOpen}>
      <PopoverTrigger asChild>
        <button
          type="button"
          disabled={disabled}
          title={label}
          className="text-muted-foreground hover:bg-muted hover:text-foreground inline-flex h-7 max-w-[11rem] min-w-0 items-center gap-1 rounded-md px-2 text-xs transition-colors disabled:pointer-events-none disabled:opacity-40 sm:max-w-[15rem]"
        >
          <ZapIcon className="size-3.5 shrink-0" />
          <span className="truncate">{label}</span>
          <ChevronDownIcon className="size-3 shrink-0 opacity-60" />
        </button>
      </PopoverTrigger>
      <PopoverContent side="top" align="start" className="w-[min(17rem,calc(100vw-2rem))] p-1">
        <p className="text-muted-foreground px-2 py-1 text-[11px] font-medium">{t("Select an LLM profile")}</p>
        {/* default option */}
        <button
          type="button"
          onClick={() => {
            onChange(null);
            setOpen(false);
          }}
          className={cn(
            "flex w-full flex-col rounded px-2 py-1.5 text-left hover:bg-accent",
            selected == null && "bg-accent",
          )}
        >
          <span className="text-sm">
            {activeDefault ? t("Default ({name})", { name: activeDefault.name }) : t("Default")}
          </span>
          {activeDefault && (
            <span className="text-muted-foreground text-[11px]">
              {activeDefault.format} · {activeDefault.model}
            </span>
          )}
        </button>
        {profiles.map((p) => (
          <button
            key={p.id}
            type="button"
            onClick={() => {
              onChange(Number(p.id));
              setOpen(false);
            }}
            className={cn(
              "flex w-full flex-col rounded px-2 py-1.5 text-left hover:bg-accent",
              selected === Number(p.id) && "bg-accent",
            )}
          >
            <span className="text-sm">{p.name}</span>
            <span className="text-muted-foreground text-[11px]">
              {p.format} · {p.model}
            </span>
          </button>
        ))}
      </PopoverContent>
    </Popover>
  );
}

function ConversationStatsControl({
  turns,
  input,
  cacheRead,
  output,
  anyTokens,
  agentDescription,
}: {
  turns: number;
  input: number;
  cacheRead: number;
  output: number;
  anyTokens: boolean;
  agentDescription?: string;
}) {
  if (turns === 0 && !anyTokens) return null;
  return (
    <>
      <div className="text-muted-foreground bg-muted/50 hidden items-center gap-2 rounded-md px-2.5 py-1 text-[11px] tabular-nums @3xl/chat:flex">
        {turns > 0 && <span title={t("Agent loop turns (model calls)")}>{t("{count} turns", { count: turns })}</span>}
        {anyTokens && (
          <span title={t("input / cache(read) / output tokens")}>
            {t("input {input} · cache {cache} · output {output}", {
              input: formatTokens(input),
              cache: formatTokens(cacheRead),
              output: formatTokens(output),
            })}
          </span>
        )}
      </div>
      <Popover>
        <PopoverTrigger asChild>
          <Button
            type="button"
            variant="ghost"
            size="sm"
            className="text-muted-foreground h-7 gap-1 px-2 text-xs tabular-nums @3xl/chat:hidden"
            aria-label={t("Token usage")}
            title={t("Token usage")}
          >
            <BarChart3Icon className="size-3.5 shrink-0" />
            {anyTokens && <span className="hidden @md/chat:inline">{formatTokens(input + output)}</span>}
          </Button>
        </PopoverTrigger>
        <PopoverContent align="end" className="w-[min(17rem,calc(100vw-2rem))] space-y-2 p-3 text-xs">
          <div className="flex items-center justify-between gap-2">
            <span className="font-medium">{t("Token usage")}</span>
            {turns > 0 && (
              <Badge variant="secondary" className="px-1.5 py-0 text-[10px] tabular-nums">
                {t("{count} turns", { count: turns })}
              </Badge>
            )}
          </div>
          {anyTokens && (
            <dl className="grid grid-cols-2 gap-x-3 gap-y-1 text-xs">
              <dt className="text-muted-foreground">{t("Input tokens")}</dt>
              <dd className="text-right font-mono tabular-nums">{formatTokens(input)}</dd>
              <dt className="text-muted-foreground">{t("Cache read")}</dt>
              <dd className="text-right font-mono tabular-nums">{formatTokens(cacheRead)}</dd>
              <dt className="text-muted-foreground">{t("Output tokens")}</dt>
              <dd className="text-right font-mono tabular-nums">{formatTokens(output)}</dd>
            </dl>
          )}
          {agentDescription && (
            <p className="text-muted-foreground border-t pt-2 text-[11px] leading-relaxed">{agentDescription}</p>
          )}
        </PopoverContent>
      </Popover>
    </>
  );
}

// DraftChat is the default right-pane view: a fresh chat (agent picker in the
// header, centered empty state, composer) with NO conversation created yet. The
// conversation is created lazily on the first send (ChatGPT-style), then the
// parent switches to the real ChatView.
function DraftChat({
  agents,
  profiles,
  defaultAgentKey = null,
  headerLeft,
  onStarted,
}: {
  agents: Agent[];
  profiles: LLMProfile[];
  defaultAgentKey?: string | null;
  headerLeft?: React.ReactNode;
  onStarted: (c: Conversation, pending?: { input?: string; attachments?: ChatAttachment[] }) => void;
}) {
  const [state, dispatch] = React.useReducer(draftChatReducer, null, () => ({
    ...initialDraftChatState,
    form: { ...initialDraftChatState.form, agentKey: resolveDraftAgentKey("", agents, defaultAgentKey, true) },
  }));
  const { agentKey, llmProfileId, input } = state.form;
  const sending = state.requests.send.pending;
  const uploading = state.requests.upload.pending;
  const prevDefaultAgentKey = React.useRef<string | null>(defaultAgentKey);

  // Default to the active agent filter (falling back to Auto) on load and
  // whenever the sidebar agent filter changes.
  React.useEffect(() => {
    const filterChanged = prevDefaultAgentKey.current !== defaultAgentKey;
    prevDefaultAgentKey.current = defaultAgentKey;
    dispatch({ type: "agentDefaultsChanged", agents, defaultAgentKey, filterChanged });
  }, [agents, defaultAgentKey]);

  const agent = agents.find((a) => a.key === agentKey);

  async function send() {
    const msg = input.trim();
    if (!msg || !agentKey || sending) return;
    dispatch({ type: "request/started", key: "send" });
    try {
      const c = await api.createConversation(agentKey, "", llmProfileId);
      await api.sendConversationMessage(c.id, msg);
      onStarted(c);
    } catch (e) {
      toast.error(t("Send failed: {error}", { error: (e as Error).message }));
      dispatch({ type: "request/finished", key: "send" });
    }
  }

  // Attachments need a conversation to own the uploads dir (sessions/conv-<id>/),
  // and a draft has none yet — so picking a file CREATES the conversation, uploads
  // into it, then hands off to ChatView carrying the typed text + attachments (the
  // user sends from there). Mirrors the task main-agent console's upload, adapted to
  // the ChatGPT-style lazy-create flow.
  async function pickFiles(files: File[]) {
    if (files.length === 0 || !agentKey || uploading || sending) return;
    dispatch({ type: "request/started", key: "upload" });
    try {
      const c = await api.createConversation(agentKey, "", llmProfileId);
      const r = await api.chatUpload("session", `conv-${c.id}`, files);
      onStarted(c, { input, attachments: r.attachments });
    } catch (e) {
      toast.error(t("Upload failed: {error}", { error: (e as Error).message }));
      dispatch({ type: "request/finished", key: "upload" });
    }
  }

  const agentPicker = (
    <Select value={agentKey} onValueChange={(key) => dispatch({ type: "agentChanged", agentKey: key })}>
      <SelectTrigger
        size="sm"
        className="bg-muted/60 hover:bg-muted h-7 w-auto max-w-[11rem] border-transparent px-2 text-xs shadow-none sm:max-w-[14rem]"
      >
        <SelectValue placeholder={t("Select an agent…")} />
      </SelectTrigger>
      <SelectContent>
        <SelectGroup>
          {agents.map((a) => (
            <SelectItem key={a.key} value={a.key}>
              <span className="flex items-center gap-2">
                <Bot className="size-3.5" />
                {a.name}
                {!a.builtin && (
                  <Badge variant="outline" className="px-1 py-0 text-[9px]">
                    {t("Custom")}
                  </Badge>
                )}
              </span>
            </SelectItem>
          ))}
        </SelectGroup>
      </SelectContent>
    </Select>
  );

  return (
    <>
      <div className="flex h-12 shrink-0 items-center gap-2 border-b px-3 sm:px-4">
        {headerLeft}
        <Bot className="text-muted-foreground size-4 shrink-0" />
        <span className="truncate text-sm font-medium">{t("New conversation")}</span>
      </div>
      {/* empty / landing state fills the panel */}
      <div className="flex min-h-0 flex-1 flex-col items-center justify-center gap-2.5 overflow-y-auto px-4 py-6 text-center">
        <div className="bg-primary/10 flex size-12 items-center justify-center rounded-2xl sm:size-14">
          <Bot className="text-primary size-6" />
        </div>
        <div className="text-base font-semibold">
          {t('Start a conversation with "{name}"', { name: agent?.name ?? t("Agent") })}
        </div>
        {agent?.description && (
          <p className="text-muted-foreground max-w-md text-xs leading-relaxed sm:text-sm">{agent.description}</p>
        )}
      </div>

      <Composer
        value={input}
        onChange={(value) => dispatch({ type: "inputChanged", input: value })}
        onSend={send}
        disabled={sending || uploading || !agentKey}
        placeholder={t("Type a message, @ to reference records, Enter to send")}
        leftSlot={agentPicker}
        profileSlot={
          <LLMProfilePicker
            profiles={profiles}
            selected={llmProfileId}
            onChange={(id) => dispatch({ type: "llmProfileChanged", llmProfileId: id })}
            disabled={sending || uploading}
          />
        }
        onPickFiles={pickFiles}
        uploading={uploading}
      />
    </>
  );
}

// ChatView is the right pane for one conversation — mirrors the task detail's
// main-agent console: header with agent + live badge + token/duration meta, a
// scroll-stick transcript (chat mode), and the composer.
function ChatView({
  conv,
  agents,
  profiles,
  initial,
  headerLeft,
  headerQuickNew,
  onTitleMaybeChanged,
  onConvUpdated,
  onConversationStarted,
}: {
  conv: Conversation;
  agents: Agent[];
  profiles: LLMProfile[];
  // pending text + already-uploaded attachments handed off from a draft that
  // created this conversation via the paperclip (consumed once, on mount).
  initial?: { input?: string; attachments?: ChatAttachment[] };
  headerLeft?: React.ReactNode;
  headerQuickNew?: React.ReactNode;
  onTitleMaybeChanged: () => void;
  onConvUpdated: () => void;
  onConversationStarted?: (nextConv: Conversation) => void;
}) {
  const approvalFocus: ReturnType<typeof useApprovalFocus> = useApprovalFocus({ conversationId: conv.id });
  const initialCacheRef = React.useRef<CachedConvHistory | undefined>(undefined);
  if (initialCacheRef.current === undefined) {
    initialCacheRef.current = getCachedHistory(conv.id);
  }
  const cachedSnapshot = initialCacheRef.current;
  // Upload method 1: already-uploaded attachments (stored under sessions/conv-<id>/uploads/) are sent with the next message.
  const [state, dispatch] = React.useReducer(
    chatViewReducer,
    { initial, cached: cachedSnapshot, convRunning: Boolean(conv.running) },
    ({ initial: init, cached, convRunning }) => {
      const base = initChatViewState(init);
      if (!cached) return base;
      return {
        ...base,
        transcript: {
          messages: cached.items,
          hasMore: cached.hasMore,
          running: cached.running || convRunning,
          historyLoaded: true,
        },
      };
    },
  );
  const { messages, running, historyLoaded, hasMore } = state.transcript;
  const { input, attachments } = state.composer;
  const sending = state.requests.send.pending;
  const stopping = state.requests.stop.pending;
  const uploading = state.requests.upload.pending;
  const [turnActionBusy, setTurnActionBusy] = React.useState(false);
  const cursorRef = React.useRef(cachedSnapshot?.cursor ?? 0); // newest loaded id — incremental-tail anchor
  const earliestRef = React.useRef(cachedSnapshot?.earliest ?? 0); // earliest loaded id — reverse-pagination anchor
  const hasMoreRef = React.useRef(cachedSnapshot?.hasMore ?? false); // older history remains above the loaded window
  const loadingMoreRef = React.useRef(false); // guard: one scroll-up load at a time
  const agent = agents.find((a) => a.key === conv.agent_key);
  const currentProfileId = conv.llm_profile_id ?? null;
  const side = useSideQuestions(`/api/conversations/${conv.id}`);
  const [linkedFinding, setLinkedFinding] = React.useState<Finding | null>(null);
  const [linkedFindingFailed, setLinkedFindingFailed] = React.useState(false);
  const [linkedLootItems, setLinkedLootItems] = React.useState<LootFunnelItem[]>([]);
  const [creatingNewThread, setCreatingNewThread] = React.useState(false);

  const loadLinkedFindingContext = React.useCallback(
    (resetOnStart: boolean): (() => void) | undefined => {
      if (!conv.finding_id) {
        setLinkedFinding(null);
        setLinkedFindingFailed(false);
        setLinkedLootItems([]);
        return undefined;
      }
      let active = true;
      if (resetOnStart) {
        setLinkedFinding(null);
        setLinkedFindingFailed(false);
        setLinkedLootItems([]);
      }
      api
        .getFinding(String(conv.finding_id))
        .then((f) => {
          if (active) setLinkedFinding(f);
        })
        .catch(() => {
          if (active) setLinkedFindingFailed(true);
        });
      api
        .lootFunnel({ finding_id: conv.finding_id, stage: "all" })
        .then((res) => {
          if (active) setLinkedLootItems(res.items ?? []);
        })
        .catch(() => {
          if (active) setLinkedLootItems([]);
        });
      return () => {
        active = false;
      };
    },
    [conv.finding_id],
  );

  React.useEffect(() => loadLinkedFindingContext(true), [loadLinkedFindingContext]);

  const focusedLootItem = React.useMemo(() => {
    if (!linkedLootItems.length) return null;
    const key = conv.finding_context_key?.trim();
    if (key) {
      const match = linkedLootItems.find(
        (it) => it.secret_sha16?.toLowerCase() === key.toLowerCase() || it.dedup_key === `sec:${key}`,
      );
      if (match) return match;
    }
    return linkedLootItems[0];
  }, [linkedLootItems, conv.finding_context_key]);

  async function changeProfile(id: number | null) {
    try {
      await api.updateConversationProfile(conv.id, id);
      onConvUpdated();
    } catch (e) {
      toast.error(t("Failed to switch LLM: {error}", { error: (e as Error).message }));
    }
  }

  // conversation-scoped detail fetcher for the reused Transcript renderer.
  const fetchDetail = React.useCallback((seq: number) => api.conversationMsgDetail(conv.id, seq), [conv.id]);

  // seq of the most-recent TodoWrite tool call (for the Todo popover); null if none.
  const latestTodoSeq = React.useMemo(() => {
    for (let i = messages.length - 1; i >= 0; i--) {
      const a = messages[i];
      if (a.kind === "tool_use" && a.tool === "TodoWrite") return a.seq;
    }
    return null;
  }, [messages]);

  // reset + load whenever the selected conversation changes. Load only the LATEST
  // page on open — a long thread's final answer sits at the very end, so the newest
  // page shows it immediately (issue #3: opening/refresh used to load the oldest
  // page, so the completed result was missing until another message advanced the
  // cursor). Older history streams in on scroll-up (loadEarlier below).
  React.useEffect(() => {
    const existing = getCachedHistory(conv.id);
    if (!existing) {
      cursorRef.current = 0;
      earliestRef.current = 0;
      hasMoreRef.current = false;
      dispatch({ type: "conversationReset" });
    } else {
      cursorRef.current = Math.max(cursorRef.current, existing.cursor);
      earliestRef.current = existing.earliest;
      hasMoreRef.current = existing.hasMore;
    }
    let live = true;
    fetchConversationHistoryDeduped(conv.id)
      .then((r) => {
        if (!live) return;
        const keptOlderWindow = Boolean(
          existing && existing.earliest > 0 && r.items.length > 0 && existing.earliest < r.items[0].seq,
        );
        dispatch({ type: "latestHistoryLoaded", items: r.items, hasMore: r.hasMore, running: r.running });
        cursorRef.current = Math.max(cursorRef.current, r.cursor);
        earliestRef.current = keptOlderWindow && existing ? existing.earliest : (r.items[0]?.seq ?? 0);
        hasMoreRef.current = keptOlderWindow && existing ? existing.hasMore : r.hasMore;
      })
      .catch(() => {
        // A source link can retry history through its locator; ordinary chats
        // retain the existing usable empty state on a transient failure.
        if (live) dispatch({ type: "latestHistoryFailed" });
      });
    return () => {
      live = false;
    };
  }, [conv.id]);

  React.useEffect(() => {
    if (!historyLoaded) return;
    putCachedHistory(conv.id, {
      items: messages,
      cursor: Math.max(cursorRef.current, messages.at(-1)?.seq ?? 0),
      earliest: messages[0]?.seq ?? 0,
      hasMore,
      running,
    });
  }, [conv.id, messages, hasMore, running, historyLoaded]);

  const wasRunningRef = React.useRef(running);
  React.useEffect(() => {
    const prev = wasRunningRef.current;
    wasRunningRef.current = running;
    if (prev && !running && conv.finding_id) {
      return loadLinkedFindingContext(false);
    }
  }, [running, conv.finding_id, loadLinkedFindingContext]);

  // A trigger or another tab may start a turn while this conversation is open.
  // A false list snapshot must not stop the tail before its final messages load.
  React.useEffect(() => {
    if (conv.running) dispatch({ type: "transcriptChanged", patch: { running: true } });
  }, [conv.running]);

  // poll while a turn is running: pull new steps after the cursor.
  React.useEffect(() => {
    if (!running) return;
    let live = true;
    let timer: ReturnType<typeof setTimeout>;
    const tick = async () => {
      let keepPolling = true;
      try {
        const r = await api.conversationMessages(conv.id, cursorRef.current);
        if (!live) return;
        dispatch({ type: "messagesPolled", items: r.items, running: r.running });
        cursorRef.current = Math.max(cursorRef.current, r.cursor);
        keepPolling = r.running;
        if (!r.running) onTitleMaybeChanged(); // first-turn auto-title landed
      } catch {
        /* transient — keep polling */
      } finally {
        // Slow responses must not overlap another poll with the same cursor.
        if (live && keepPolling) timer = setTimeout(() => void tick(), 1000);
      }
    };
    void tick();
    return () => {
      live = false;
      clearTimeout(timer);
    };
  }, [running, conv.id, onTitleMaybeChanged]);

  const loadFocusPage = React.useCallback(
    (before: number) => api.conversationHistory(conv.id, before, HISTORY_PAGE),
    [conv.id],
  );
  const mergeFocusPage = React.useCallback((page: { items: Activity[]; hasMore: boolean }) => {
    dispatch({ type: "olderHistoryMerged", items: page.items, hasMore: page.hasMore });
    earliestRef.current = page.items[0]?.seq ?? earliestRef.current;
    hasMoreRef.current = page.hasMore;
  }, []);
  const focusHistory: ReturnType<typeof useApprovalHistory> = useApprovalHistory(
    approvalFocus.state?.source,
    historyLoaded,
    messages,
    loadFocusPage,
    mergeFocusPage,
  );

  // ---- transcript auto-scroll (open → bottom; stick to bottom unless scrolled up) ----
  const contentRef = React.useRef<HTMLDivElement | null>(null);
  const viewport = React.useCallback(
    () => (contentRef.current?.closest('[data-slot="scroll-area-viewport"]') as HTMLElement | null) ?? null,
    [],
  );
  // Scroll-up loads one older page and prepends it, preserving the visual position
  // so the view doesn't jump (record height/offset before, restore the delta after).
  const loadEarlier = React.useCallback(async () => {
    if (loadingMoreRef.current || !hasMoreRef.current) return;
    const vp = viewport();
    if (!vp) return;
    loadingMoreRef.current = true;
    const prevH = vp.scrollHeight;
    const prevTop = vp.scrollTop;
    try {
      const r = await api.conversationHistory(conv.id, earliestRef.current, HISTORY_PAGE);
      dispatch({ type: "olderHistoryMerged", items: r.items, hasMore: r.hasMore });
      if (r.items.length) earliestRef.current = r.items[0].seq;
      hasMoreRef.current = r.hasMore;
      requestAnimationFrame(() => {
        const v = viewport();
        if (v) v.scrollTop = prevTop + (v.scrollHeight - prevH);
      });
    } catch {
      /* transient — a later scroll retries */
    } finally {
      loadingMoreRef.current = false;
    }
  }, [conv.id, viewport]);
  const ignoreTranscriptScroll = React.useCallback(
    () => Boolean(approvalFocus.state && !focusHistory.ready),
    [approvalFocus.state, focusHistory.ready],
  );
  const handleTranscriptScroll = React.useCallback(
    (vp: HTMLElement) => {
      if (approvalFocus.state && !focusHistory.ready) return;
      if (vp.scrollTop <= 80) void loadEarlier(); // near top → pull an older page
    },
    [approvalFocus.state, focusHistory.ready, loadEarlier],
  );
  const { showScrollToBottom, scrollToBottom, resetToBottom, syncBottom } = useStickyBottomScroll({
    getViewport: viewport,
    contentRef,
    rebindKey: conv.id,
    suppressAutoScroll: Boolean(approvalFocus.state),
    ignoreScroll: ignoreTranscriptScroll,
    onScroll: handleTranscriptScroll,
  });
  // open/switch a conversation → jump to the latest (bottom)
  // biome-ignore lint/correctness/useExhaustiveDependencies: changing conversations intentionally retriggers the scroll reset.
  React.useLayoutEffect(() => {
    resetToBottom();
  }, [conv.id, resetToBottom]);
  // new activity → stick to bottom only if the user is already pinned there
  // biome-ignore lint/correctness/useExhaustiveDependencies: message and running changes intentionally retrigger bottom anchoring.
  React.useLayoutEffect(() => {
    syncBottom();
  }, [messages, running, syncBottom]);

  // Per-conversation token total, live — same accounting as the main-agent
  // console: completed runs' `result` sum + the in-progress run's latest `usage`.
  const tokenTotal = React.useMemo(() => {
    let i = 0,
      o = 0,
      cr = 0;
    let li = 0,
      lo = 0,
      lcr = 0;
    let turns = 0; // agent loop turns = model call count (one kind='usage' entry each)
    for (const a of messages) {
      if (a.kind === "result") {
        i += a.input_tokens ?? 0;
        o += a.output_tokens ?? 0;
        cr += a.cache_read_tokens ?? 0;
        li = lo = lcr = 0;
      } else if (a.kind === "usage") {
        turns += 1;
        li = a.input_tokens ?? 0;
        lo = a.output_tokens ?? 0;
        lcr = a.cache_read_tokens ?? 0;
      }
    }
    const I = i + li,
      O = o + lo,
      CR = cr + lcr;
    return { i: I, o: O, cr: CR, turns, any: I + O + CR > 0 };
  }, [messages]);

  // pickFiles uploads into this conversation's session dir (sessions/conv-<id>/
  // uploads/) and queues the returned metadata to send with the next message.
  async function pickFiles(files: File[]) {
    if (files.length === 0) return;
    dispatch({ type: "request/started", key: "upload" });
    try {
      const r = await api.chatUpload("session", `conv-${conv.id}`, files);
      dispatch({ type: "attachmentsUploaded", attachments: r.attachments });
    } catch (e) {
      toast.error(t("Upload failed: {error}", { error: (e as Error).message }));
    } finally {
      dispatch({ type: "request/finished", key: "upload" });
    }
  }

  async function send() {
    const msg = input.trim();
    const atts = attachments;
    if (side.handleCommand(msg, () => dispatch({ type: "composerChanged", patch: { input: "" } }))) return;
    if ((!msg && atts.length === 0) || sending || running) return;
    dispatch({ type: "messageSendStarted" });
    try {
      await api.sendConversationMessage(conv.id, msg, atts.length ? atts : undefined);
      // The live loop pulls the persisted human turn immediately. Sharing that
      // fetch avoids racing a separate post-send request against the poller.
      dispatch({ type: "transcriptChanged", patch: { running: true } });
    } catch (e) {
      toast.error(t("Send failed: {error}", { error: (e as Error).message }));
      // restore so the user doesn't lose their text and attachments
      dispatch({ type: "messageSendFailed", input: msg, attachments: atts });
    } finally {
      dispatch({ type: "request/finished", key: "send" });
    }
  }

  async function sendPromptText(rawMsg: string) {
    const msg = rawMsg.trim();
    if (!msg || sending || running) return;
    dispatch({ type: "messageSendStarted" });
    try {
      await api.sendConversationMessage(conv.id, msg);
      dispatch({ type: "transcriptChanged", patch: { running: true } });
    } catch (e) {
      toast.error(t("Send failed: {error}", { error: (e as Error).message }));
      dispatch({ type: "messageSendFailed", input: msg, attachments: [] });
    } finally {
      dispatch({ type: "request/finished", key: "send" });
    }
  }

  async function startNewFindingThread() {
    if (!conv.finding_id || creatingNewThread) return;
    setCreatingNewThread(true);
    try {
      const res = await api.startFindingChat(conv.finding_id, {
        secret_sha16: conv.finding_context_key ? conv.finding_context_key : undefined,
        force_new: true,
      });
      onConversationStarted?.(res.conversation);
    } catch (e) {
      toast.error((e as Error).message);
    } finally {
      setCreatingNewThread(false);
    }
  }

  // stop aborts the in-flight run for this conversation. running flips to false on
  // the next 1s poll once the backend unwinds the agent; the trigger queue is not
  // affected — the agent's next queued fire still starts.
  async function stop() {
    if (stopping) return;
    dispatch({ type: "request/started", key: "stop" });
    try {
      await api.stopConversation(conv.id);
    } catch (e) {
      toast.error(t("Stop failed: {error}", { error: (e as Error).message }));
    } finally {
      dispatch({ type: "request/finished", key: "stop" });
    }
  }

  async function retryLastTurn() {
    if (running || turnActionBusy) return;
    setTurnActionBusy(true);
    try {
      await api.retryConversation(conv.id);
      cachedHistoryByConv.delete(conv.id);
      const r = await api.conversationHistory(conv.id, 0, HISTORY_PAGE);
      cursorRef.current = r.cursor;
      earliestRef.current = r.items[0]?.seq ?? 0;
      hasMoreRef.current = r.hasMore;
      dispatch({ type: "latestHistoryLoaded", items: r.items, hasMore: r.hasMore, running: true });
      toast.success(t("Retrying last turn"));
    } catch (e) {
      toast.error(t("Retry failed: {error}", { error: (e as Error).message }));
    } finally {
      setTurnActionBusy(false);
    }
  }

  async function rollbackTo(seq: number) {
    if (running || turnActionBusy) return;
    setTurnActionBusy(true);
    try {
      await api.rollbackConversation(conv.id, seq);
      cachedHistoryByConv.delete(conv.id);
      const r = await api.conversationHistory(conv.id, 0, HISTORY_PAGE);
      cursorRef.current = r.cursor;
      earliestRef.current = r.items[0]?.seq ?? 0;
      hasMoreRef.current = r.hasMore;
      dispatch({ type: "latestHistoryLoaded", items: r.items, hasMore: r.hasMore, running: r.running });
      toast.success(t("Rolled back conversation"));
    } catch (e) {
      toast.error(t("Rollback failed: {error}", { error: (e as Error).message }));
    } finally {
      setTurnActionBusy(false);
    }
  }

  return (
    <SideQuestionWorkspace side={side} label={agent?.name ?? conv.agent_key} composerLayout="inline">
      <div className="@container/chat flex min-h-0 min-w-0 flex-1 flex-col">
        {/* header: rail toggle + title/agent + compact token stats & side-question */}
        <div className="flex min-h-13 shrink-0 items-center justify-between gap-2 border-b px-3 py-2 sm:px-4">
          <div className="flex min-w-0 flex-1 items-center gap-2">
            {headerLeft}
            <div className="bg-primary/10 text-primary flex size-7 shrink-0 items-center justify-center rounded-md">
              <Bot className="size-4" />
            </div>
            <div className="min-w-0 flex-1">
              <div className="flex min-w-0 items-center gap-1.5">
                <span className="truncate text-sm font-medium">{conv.title || agent?.name || conv.agent_key}</span>
                {agent && !agent.builtin && (
                  <Badge variant="outline" className="hidden shrink-0 px-1.5 py-0 text-[10px] @md/chat:inline-flex">
                    {t("Custom")}
                  </Badge>
                )}
                {running && <LiveBadge />}
              </div>
              <div className="text-muted-foreground flex min-w-0 items-center gap-1.5 text-[11px]">
                <span className="text-foreground/75 shrink-0 truncate font-medium">
                  {agent?.name ?? conv.agent_key}
                </span>
                {agent?.name && agent.name !== conv.agent_key && (
                  <span className="hidden shrink-0 font-mono opacity-75 @lg/chat:inline">{conv.agent_key}</span>
                )}
                {agent?.description && (
                  <span className="hidden min-w-0 truncate @3xl/chat:inline">· {agent.description}</span>
                )}
              </div>
            </div>
          </div>
          <div className="flex shrink-0 items-center gap-1 sm:gap-1.5">
            <ConversationStatsControl
              turns={tokenTotal.turns}
              input={tokenTotal.i}
              cacheRead={tokenTotal.cr}
              output={tokenTotal.o}
              anyTokens={tokenTotal.any}
              agentDescription={agent?.description}
            />
            {!running && messages.some((m) => m.kind === "user") && (
              <Button
                variant="ghost"
                size="icon-sm"
                onClick={retryLastTurn}
                disabled={turnActionBusy}
                title={t("Retry last turn")}
                aria-label={t("Retry last turn")}
              >
                <RotateCcwIcon className="size-3.5" />
              </Button>
            )}
            <SideQuestionButton side={side} />
            {headerQuickNew}
          </div>
        </div>

        {conv.finding_id ? (
          <div className="bg-muted/40 flex flex-wrap items-center justify-between gap-2 border-b px-3 py-1.5 text-xs sm:px-4">
            <div className="flex min-w-0 flex-wrap items-center gap-1.5">
              <ShieldAlertIcon className="text-primary size-3.5 shrink-0" />
              <span className="font-mono font-semibold text-foreground">#{conv.finding_id}</span>
              {linkedFinding ? (
                <>
                  <span className="max-w-xs truncate font-medium text-foreground">
                    {linkedFinding.name || linkedFinding.vulnclass}
                  </span>
                  <StatusBadge domain="severity" value={linkedFinding.severity} />
                  {linkedFinding.finding_category && (
                    <Badge
                      variant="outline"
                      className={cn("text-[10px]", findingCategoryMeta(linkedFinding.finding_category).badgeClass)}
                    >
                      {findingCategoryMeta(linkedFinding.finding_category).label}
                    </Badge>
                  )}
                </>
              ) : linkedFindingFailed ? (
                <span className="text-muted-foreground">{t("Linked finding is no longer available")}</span>
              ) : null}
              {conv.finding_context_key && (
                <Badge variant="secondary" className="gap-1 font-mono text-[10px]">
                  <KeyRoundIcon className="size-2.5" />
                  {conv.finding_context_key}
                </Badge>
              )}
              {focusedLootItem && (
                <>
                  <Badge
                    variant="outline"
                    className={cn(
                      "text-[10px]",
                      lootProviderMeta(focusedLootItem.provider, focusedLootItem.category).badgeClass,
                    )}
                  >
                    {lootProviderMeta(focusedLootItem.provider, focusedLootItem.category).label}
                  </Badge>
                  <Badge
                    variant="outline"
                    className={cn(
                      "font-mono text-[10px]",
                      priorityTierClass(normalizeLootTier(focusedLootItem.value_tier)),
                    )}
                  >
                    {normalizeLootTier(focusedLootItem.value_tier)}
                  </Badge>
                  <Badge
                    variant="outline"
                    className={cn("text-[10px]", lootLivenessBadge(focusedLootItem.liveness).badgeClass)}
                  >
                    {lootLivenessBadge(focusedLootItem.liveness).label()}
                  </Badge>
                  {(focusedLootItem.billing_tier || focusedLootItem.actual_concurrency) && (
                    <span
                      className="max-w-xs truncate rounded bg-background/70 px-1.5 py-0.5 text-[11px] text-muted-foreground"
                      title={[focusedLootItem.billing_tier, focusedLootItem.actual_concurrency]
                        .filter(Boolean)
                        .join(" · ")}
                    >
                      {[focusedLootItem.billing_tier, focusedLootItem.actual_concurrency].filter(Boolean).join(" · ")}
                    </span>
                  )}
                  {!conv.finding_context_key && linkedLootItems.length > 1 && (
                    <Badge variant="outline" className="font-mono text-[10px]">
                      {t("+{count} keys", { count: linkedLootItems.length - 1 })}
                    </Badge>
                  )}
                </>
              )}
            </div>
            <div className="flex shrink-0 items-center gap-1.5">
              <Button asChild size="sm" variant="ghost" className="h-6 gap-1 px-2 text-[11px]">
                <Link
                  href={`/function/briefings?finding_id=${conv.finding_id}&stage=all${
                    conv.finding_context_key ? `&q=${encodeURIComponent(conv.finding_context_key)}` : ""
                  }`}
                >
                  {t("View loot")}
                  <ArrowUpRightIcon className="size-3" />
                </Link>
              </Button>
              <Button asChild size="sm" variant="ghost" className="h-6 gap-1 px-2 text-[11px]">
                <Link href={`/function/findings/detail?id=${conv.finding_id}`}>
                  {t("View finding")}
                  <ArrowUpRightIcon className="size-3" />
                </Link>
              </Button>
              <Button
                type="button"
                size="sm"
                variant="outline"
                className="h-6 gap-1 px-2 text-[11px]"
                disabled={creatingNewThread}
                onClick={startNewFindingThread}
              >
                {creatingNewThread ? (
                  <Loader2Icon className="size-3 animate-spin" />
                ) : (
                  <MessageSquarePlusIcon className="size-3" />
                )}
                {t("New thread")}
              </Button>
            </div>
          </div>
        ) : null}

        <ApprovalExecutionFocus focus={approvalFocus} history={focusHistory} />

        {/* messages */}
        <div className="relative flex min-h-0 min-w-0 flex-1 flex-col">
          <ScrollArea type="auto" className="min-h-0 min-w-0 flex-1 [&_[data-slot=scroll-area-viewport]>div]:block!">
            <div className="mx-auto w-full min-w-0 max-w-4xl px-3 py-3 sm:px-5 sm:py-4" ref={contentRef}>
              {!historyLoaded && messages.length === 0 ? (
                <ChatTranscriptSkeleton />
              ) : messages.length === 0 && !running ? (
                conv.finding_id ? (
                  <div className="mx-auto flex max-w-2xl flex-col items-center gap-4 py-10 text-center">
                    <div className="space-y-1">
                      <p className="text-sm font-medium text-foreground">
                        {t("Focused finding & briefing context mounted")}
                      </p>
                      <p className="text-xs text-muted-foreground">
                        {t("Ask directly about this item or launch a quick analysis:")}
                      </p>
                    </div>
                    <div className="grid w-full gap-2 sm:grid-cols-2">
                      {[
                        {
                          label: t("Analyze exploitability & impact"),
                          prompt: t(
                            "Analyze the exploitability, preconditions, and realistic impact of this finding based on the mounted evidence.",
                          ),
                        },
                        {
                          label: t("Verify & craft minimal PoC"),
                          prompt: t(
                            "Verify live status/capabilities cleanly and build a minimal, deterministic reproduction command or PoC.",
                          ),
                        },
                        {
                          label: t("Explore lateral pivot surfaces"),
                          prompt: t(
                            "Identify sibling hosts, subdomains, APIs, or services where this finding or credential could apply laterally.",
                          ),
                        },
                        {
                          label: t("Draft remediation & summary"),
                          prompt: t(
                            "Provide a concise remediation plan and technical summary suitable for engineering handoff.",
                          ),
                        },
                        ...(linkedLootItems.length > 0
                          ? [
                              {
                                label: t("Verify loot tier & save to funnel"),
                                prompt: t(
                                  "Inspect the mounted loot keys with list_finding_loot, verify live status, billing tier, and safe concurrency, and persist the verified result via record_loot_verification.",
                                ),
                              },
                            ]
                          : []),
                      ].map((chip) => (
                        <Button
                          key={chip.label}
                          type="button"
                          variant="outline"
                          className="h-auto justify-start px-3 py-2.5 text-left text-xs whitespace-normal"
                          disabled={sending || running}
                          onClick={() => void sendPromptText(chip.prompt)}
                        >
                          {chip.label}
                        </Button>
                      ))}
                    </div>
                  </div>
                ) : (
                  <div className="text-muted-foreground py-10 text-center text-sm">
                    {t('Start a conversation with "{name}"', { name: agent?.name ?? conv.agent_key })}
                  </div>
                )
              ) : (
                <>
                  {hasMore && (
                    <div className="text-muted-foreground/70 pb-2 text-center text-[11px]">
                      {t("Scroll up to load earlier messages…")}
                    </div>
                  )}
                  <Transcript
                    activity={messages}
                    live={running}
                    chat
                    fetchDetail={fetchDetail}
                    focusedSeq={focusHistory.ready ? approvalFocus.state?.source?.seq : undefined}
                    onRollback={!running && !turnActionBusy ? rollbackTo : undefined}
                  />
                </>
              )}
            </div>
          </ScrollArea>
          <ScrollToBottomButton visible={showScrollToBottom} onClick={scrollToBottom} />
        </div>

        <Composer
          value={input}
          onChange={(value) => dispatch({ type: "composerChanged", patch: { input: value } })}
          onSend={send}
          disabled={running || sending}
          allowBtw
          placeholder={
            running
              ? t("Agent is replying; type /btw to ask a side question…")
              : t("Type a message, @ to reference records, Enter to send")
          }
          running={running}
          onStop={stop}
          stopDisabled={stopping}
          attachments={attachments}
          onPickFiles={pickFiles}
          onRemoveAttachment={(path) => dispatch({ type: "attachmentRemoved", path })}
          uploading={uploading}
          profileSlot={
            <LLMProfilePicker
              profiles={profiles}
              selected={currentProfileId}
              onChange={changeProfile}
              disabled={running || sending}
            />
          }
          rightSlot={<TodoPopover seq={latestTodoSeq} fetchDetail={fetchDetail} />}
        />
      </div>
    </SideQuestionWorkspace>
  );
}

// ConversationItem is one row in the left rail: title, agent subtitle, inline
// rename, pin marker, and a compact action menu. Rows nested under an agent
// group drop the agent subtitle (showAgent=false) — the header already says it.
const ConversationItem = React.memo(function ConversationItem({
  conv,
  agent,
  showAgent = true,
  active,
  renaming,
  renameText,
  onSelect,
  onStartRename,
  onRenameText,
  onCommitRename,
  onCancelRename,
  onTogglePinned,
  onDelete,
  selectionMode,
  selectedForDelete,
  onSelectedForDeleteChange,
}: {
  conv: Conversation;
  agent?: Agent;
  showAgent?: boolean;
  active: boolean;
  renaming: boolean;
  renameText: string;
  onSelect: (id: number) => void;
  onStartRename: (conversation: Conversation) => void;
  onRenameText: (v: string) => void;
  onCommitRename: (id: number, title: string) => void;
  onCancelRename: () => void;
  onTogglePinned: (conversation: Conversation) => void;
  onDelete: (id: number) => void;
  selectionMode: boolean;
  selectedForDelete: boolean;
  onSelectedForDeleteChange: (id: number, checked: boolean) => void;
}) {
  const [deleteOpen, setDeleteOpen] = React.useState(false);
  const renameInputRef = React.useRef<HTMLInputElement>(null);
  const cancelRenameRef = React.useRef(false);
  const pinned = conversationIsPinned(conv);

  React.useEffect(() => {
    if (!renaming) return;
    cancelRenameRef.current = false;
    renameInputRef.current?.focus();
    renameInputRef.current?.select();
  }, [renaming]);

  return (
    <div
      className={cn(
        "group flex min-w-0 items-center gap-1 rounded-md pr-1 transition-colors",
        active ? "bg-accent text-accent-foreground" : "hover:bg-accent/50",
      )}
    >
      {selectionMode && (
        <Checkbox
          checked={selectedForDelete}
          onCheckedChange={(checked) => onSelectedForDeleteChange(conv.id, checked === true)}
          aria-label={t('Select conversation "{title}"', { title: conv.title || t("New conversation") })}
          className="ml-1 shrink-0"
        />
      )}
      {renaming ? (
        <input
          ref={renameInputRef}
          value={renameText}
          onChange={(e) => onRenameText(e.target.value)}
          onBlur={() => {
            if (!cancelRenameRef.current) onCommitRename(conv.id, renameText);
          }}
          onKeyDown={(e) => {
            if (e.key === "Enter") onCommitRename(conv.id, renameText);
            if (e.key === "Escape") {
              e.preventDefault();
              cancelRenameRef.current = true;
              onCancelRename();
            }
          }}
          className="border-input bg-background min-w-0 flex-1 rounded-md border px-2 py-1 text-sm"
        />
      ) : (
        <button
          type="button"
          onClick={() => onSelect(conv.id)}
          onDoubleClick={() => onStartRename(conv)}
          title={t("Double-click to rename")}
          className="min-w-0 flex-1 rounded-md px-2 py-2 text-left"
        >
          <div className="flex min-w-0 items-center gap-1.5">
            {pinned && <PinIcon className="text-primary size-3 shrink-0" aria-label={t("Pinned")} />}
            <div className="truncate text-sm">{conv.title || t("New conversation")}</div>
            {conv.running ? (
              <Badge variant="secondary" className="shrink-0 gap-1" title={t("Agent is running")}>
                <Spinner className="size-3" aria-hidden="true" />
                {t("Running")}
              </Badge>
            ) : null}
          </div>
          <div className="text-muted-foreground flex min-w-0 items-center gap-1 text-[11px]">
            {conv.finding_id && (
              <Badge
                variant="outline"
                className="h-4 shrink-0 gap-0.5 px-1 py-0 font-mono text-[9px] text-primary"
                title={t("Linked to finding #{id}", { id: conv.finding_id })}
              >
                <ShieldAlertIcon className="size-2.5" />#{conv.finding_id}
              </Badge>
            )}
            {showAgent && (
              <>
                <Bot className="size-3 shrink-0" />
                <span className="min-w-0 truncate">{agent?.name ?? conv.agent_key}</span>
                <span className="shrink-0">·</span>
              </>
            )}
            <span className="shrink-0">
              {new Date(conv.created_at).toLocaleDateString(intlLocale, {
                month: "numeric",
                day: "numeric",
                hour: "2-digit",
                minute: "2-digit",
              })}
            </span>
            <span className="shrink-0 opacity-60">#{conv.id}</span>
          </div>
        </button>
      )}
      <DropdownMenu>
        <DropdownMenuTrigger asChild>
          <Button
            variant="ghost"
            size="icon-sm"
            className="text-muted-foreground shrink-0"
            aria-label={t('Manage conversation "{title}"', { title: conv.title || t("New conversation") })}
          >
            <MoreHorizontalIcon />
          </Button>
        </DropdownMenuTrigger>
        <DropdownMenuContent align="end">
          <DropdownMenuGroup>
            <DropdownMenuItem onSelect={() => onStartRename(conv)}>
              <PencilIcon />
              {t("Rename")}
            </DropdownMenuItem>
            <DropdownMenuItem onSelect={() => onTogglePinned(conv)}>
              {pinned ? <PinOffIcon /> : <PinIcon />}
              {pinned ? t("Unpin") : t("Pin")}
            </DropdownMenuItem>
          </DropdownMenuGroup>
          <DropdownMenuSeparator />
          <DropdownMenuGroup>
            <DropdownMenuItem variant="destructive" onSelect={() => setDeleteOpen(true)}>
              <Trash2Icon />
              {t("Delete")}
            </DropdownMenuItem>
          </DropdownMenuGroup>
        </DropdownMenuContent>
      </DropdownMenu>
      <AlertDialog open={deleteOpen} onOpenChange={setDeleteOpen}>
        <AlertDialogContent>
          <AlertDialogHeader>
            <AlertDialogTitle>
              {t('Delete conversation "{title}"?', { title: conv.title || t("New conversation") })}
            </AlertDialogTitle>
            <AlertDialogDescription>{t("This action cannot be undone.")}</AlertDialogDescription>
          </AlertDialogHeader>
          <AlertDialogFooter>
            <AlertDialogCancel>{t("Cancel")}</AlertDialogCancel>
            <AlertDialogAction onClick={() => onDelete(conv.id)}>{t("Delete")}</AlertDialogAction>
          </AlertDialogFooter>
        </AlertDialogContent>
      </AlertDialog>
    </div>
  );
});

// AgentGroupHeader is the sticky, clickable divider above one agent's rows:
// collapse chevron, agent name, a running marker, and the row count.
function AgentGroupHeader({
  group,
  collapsed,
  hasActive,
  onToggle,
}: {
  group: AgentGroup;
  collapsed: boolean;
  hasActive: boolean;
  onToggle: (key: string) => void;
}) {
  return (
    <button
      type="button"
      onClick={() => onToggle(group.key)}
      aria-expanded={!collapsed}
      title={collapsed ? t('Expand "{name}"', { name: group.name }) : t('Collapse "{name}"', { name: group.name })}
      className={cn(
        "sticky top-0 z-10 flex min-w-0 items-center gap-1.5 rounded-md bg-card px-1.5 py-1 text-left font-medium text-[11px] transition-colors hover:bg-accent/50",
        collapsed && hasActive ? "text-foreground" : "text-muted-foreground",
      )}
    >
      <ChevronRightIcon className={cn("size-3 shrink-0 transition-transform", !collapsed && "rotate-90")} />
      <Bot className="size-3 shrink-0" />
      <span className="min-w-0 flex-1 truncate">{group.name}</span>
      {collapsed && hasActive && (
        <span
          className="size-1.5 shrink-0 rounded-full bg-primary"
          title={t("The current conversation is in this group")}
        />
      )}
      {group.runningCount > 0 && (
        <Spinner
          className="size-3 shrink-0"
          aria-label={t("{count} conversations running", { count: group.runningCount })}
        />
      )}
      <span className="shrink-0 tabular-nums opacity-60">{group.conversations.length}</span>
    </button>
  );
}

function ConversationRail({
  inDrawer = false,
  onCloseDrawer,
  convsCount,
  agentFilter,
  agentFilterOptions,
  filteredConversations,
  pinnedConversations,
  agentGroups,
  visibleConversationCount,
  agentByKey,
  collapsedAgents,
  selectedId,
  renamingId,
  renameText,
  selectionMode,
  selectedConversationIds,
  selectedConversationCount,
  conversationHeaderChecked,
  conversationCountLabel,
  bulkDeleting,
  onNewConversation,
  onChangeAgentFilter,
  onToggleAllConversations,
  onOpenBulkDelete,
  onEnterSelectionMode,
  onExitSelectionMode,
  onSelectConversation,
  onStartRename,
  onRenameText,
  onCommitRename,
  onCancelRename,
  onTogglePinned,
  onDelete,
  onToggleSelectedForDelete,
  onToggleAgentCollapsed,
  onShowMore,
}: {
  inDrawer?: boolean;
  onCloseDrawer?: () => void;
  convsCount: number;
  agentFilter: string | null;
  agentFilterOptions: { key: string; name: string; count: number }[];
  filteredConversations: Conversation[];
  pinnedConversations: Conversation[];
  agentGroups: AgentGroup[];
  visibleConversationCount: number;
  agentByKey: Map<string, Agent>;
  collapsedAgents: Set<string>;
  selectedId: number | null;
  renamingId: number | null;
  renameText: string;
  selectionMode: boolean;
  selectedConversationIds: Set<number>;
  selectedConversationCount: number;
  conversationHeaderChecked: boolean | "indeterminate";
  conversationCountLabel: string;
  bulkDeleting: boolean;
  onNewConversation: () => void;
  onChangeAgentFilter: (key: string | null) => void;
  onToggleAllConversations: (checked: boolean) => void;
  onOpenBulkDelete: () => void;
  onEnterSelectionMode: () => void;
  onExitSelectionMode: () => void;
  onSelectConversation: (id: number) => void;
  onStartRename: (conversation: Conversation) => void;
  onRenameText: (text: string) => void;
  onCommitRename: (id: number, title: string) => void;
  onCancelRename: () => void;
  onTogglePinned: (conversation: Conversation) => void;
  onDelete: (id: number) => void;
  onToggleSelectedForDelete: (id: number, checked: boolean) => void;
  onToggleAgentCollapsed: (key: string) => void;
  onShowMore: () => void;
}) {
  return (
    <div className="flex min-h-0 min-w-0 flex-1 flex-col overflow-hidden">
      {inDrawer && (
        <div className="flex h-12 shrink-0 items-center justify-between border-b px-3">
          <span className="text-sm font-semibold">{t("Conversations")}</span>
          <Button
            type="button"
            variant="ghost"
            size="icon-sm"
            onClick={onCloseDrawer}
            aria-label={t("Close")}
            title={t("Close")}
          >
            <XIcon className="size-4" />
          </Button>
        </div>
      )}
      <div className="flex shrink-0 flex-col gap-2 border-b p-2.5">
        <Button size="sm" className="w-full" onClick={onNewConversation}>
          <PlusIcon /> {t("New conversation")}
        </Button>
        <Select
          value={agentFilter === null ? "all" : `agent:${agentFilter}`}
          onValueChange={(value) => onChangeAgentFilter(value === "all" ? null : value.slice(6))}
          disabled={bulkDeleting}
        >
          <SelectTrigger size="sm" className="w-full min-w-0" aria-label={t("Filter conversations by agent")}>
            <Bot />
            <SelectValue placeholder={t("All agents")} />
          </SelectTrigger>
          <SelectContent>
            <SelectGroup>
              <SelectItem value="all">{t("All agents")}</SelectItem>
              {agentFilterOptions.map((agent) => (
                <SelectItem key={agent.key} value={`agent:${agent.key}`}>
                  {agent.name} ({agent.count})
                </SelectItem>
              ))}
            </SelectGroup>
          </SelectContent>
        </Select>
        {convsCount > 0 &&
          (selectionMode ? (
            <div className="flex items-center gap-2 px-1">
              <Checkbox
                checked={conversationHeaderChecked}
                onCheckedChange={(checked) => onToggleAllConversations(checked === true)}
                aria-label={t("Select all conversations matching the current filter")}
                disabled={filteredConversations.length === 0 || bulkDeleting}
              />
              <span className="text-muted-foreground min-w-0 flex-1 text-xs tabular-nums">
                {selectedConversationCount > 0
                  ? t("{count} selected", { count: selectedConversationCount })
                  : conversationCountLabel}
              </span>
              {selectedConversationCount > 0 && (
                <Button size="sm" variant="destructive" disabled={bulkDeleting} onClick={onOpenBulkDelete}>
                  <Trash2Icon data-icon="inline-start" />
                  {t("Delete")}
                </Button>
              )}
              <Button size="sm" variant="ghost" onClick={onExitSelectionMode}>
                {t("Done")}
              </Button>
            </div>
          ) : (
            <div className="flex items-center gap-2 px-1">
              <span className="text-muted-foreground min-w-0 flex-1 text-xs tabular-nums">
                {conversationCountLabel}
              </span>
              <Button
                size="sm"
                variant="ghost"
                className="text-muted-foreground"
                onClick={onEnterSelectionMode}
                disabled={filteredConversations.length === 0}
              >
                <ListChecksIcon data-icon="inline-start" />
                {t("Select")}
              </Button>
            </div>
          ))}
      </div>
      <ScrollArea
        key={agentFilter === null ? "all" : `agent:${agentFilter}`}
        type="auto"
        className="min-h-0 min-w-0 flex-1 [&_[data-slot=scroll-area-viewport]>div]:block!"
      >
        <div className="flex min-w-0 flex-col gap-0.5 p-2">
          {filteredConversations.length === 0 && (
            <p className="text-muted-foreground px-2 py-6 text-center text-xs">
              {agentFilter === null ? t("No conversations yet") : t("No conversations for this agent")}
            </p>
          )}
          {pinnedConversations.map((c) => (
            <ConversationItem
              key={c.id}
              conv={c}
              agent={agentByKey.get(c.agent_key)}
              active={selectedId === c.id}
              renaming={renamingId === c.id}
              renameText={renamingId === c.id ? renameText : ""}
              onSelect={onSelectConversation}
              onStartRename={onStartRename}
              onRenameText={onRenameText}
              onCommitRename={onCommitRename}
              onCancelRename={onCancelRename}
              onTogglePinned={onTogglePinned}
              onDelete={onDelete}
              selectionMode={selectionMode}
              selectedForDelete={selectedConversationIds.has(c.id)}
              onSelectedForDeleteChange={onToggleSelectedForDelete}
            />
          ))}
          {agentGroups.map((group) => {
            const collapsed = collapsedAgents.has(group.key);
            return (
              <React.Fragment key={group.key}>
                <AgentGroupHeader
                  group={group}
                  collapsed={collapsed}
                  hasActive={group.conversations.some((c) => c.id === selectedId)}
                  onToggle={onToggleAgentCollapsed}
                />
                {!collapsed &&
                  group.conversations.map((c) => (
                    <ConversationItem
                      key={c.id}
                      conv={c}
                      agent={agentByKey.get(c.agent_key)}
                      showAgent={false}
                      active={selectedId === c.id}
                      renaming={renamingId === c.id}
                      renameText={renamingId === c.id ? renameText : ""}
                      onSelect={onSelectConversation}
                      onStartRename={onStartRename}
                      onRenameText={onRenameText}
                      onCommitRename={onCommitRename}
                      onCancelRename={onCancelRename}
                      onTogglePinned={onTogglePinned}
                      onDelete={onDelete}
                      selectionMode={selectionMode}
                      selectedForDelete={selectedConversationIds.has(c.id)}
                      onSelectedForDeleteChange={onToggleSelectedForDelete}
                    />
                  ))}
              </React.Fragment>
            );
          })}
          {visibleConversationCount < filteredConversations.length && (
            <Button type="button" variant="ghost" size="sm" className="mt-1 w-full" onClick={onShowMore}>
              {t("Load more")}
            </Button>
          )}
        </div>
      </ScrollArea>
    </div>
  );
}

export default function ChatPage() {
  const [state, dispatch] = React.useReducer(chatPageReducer, undefined, initChatPageState);
  const { agents, profiles } = state.catalog;
  const { items: convs, loaded: convsLoaded } = state.list;
  const [conversationID] = useQueryState("c", "");
  const selectedId = /^[1-9]\d*$/.test(conversationID) ? Number(conversationID) : null;
  const setSelectedId = React.useCallback((next: React.SetStateAction<number | null>) => {
    const raw = new URLSearchParams(window.location.search).get("c");
    const current = raw && /^[1-9]\d*$/.test(raw) ? Number(raw) : null;
    const id = typeof next === "function" ? next(current) : next;
    if (id !== current) updateQuery({ c: id === null ? "" : String(id), approval: null });
  }, []);
  const [approvalID] = useQueryState("approval", "");
  const sourceRequested = Boolean(approvalID);
  const { agentFilter, visibleCount: visibleConversationCount, collapsedAgents } = state.sidebar;
  const { id: renamingId, text: renameText } = state.rename;
  // selectionMode gates the multi-select UI: off by default (clean list, no
  // checkboxes); the header "Select" button turns it on, "Done" turns it off and
  // clears the selection.
  const { selectionMode, selection: selectedConversationIds, bulkDeleteOpen, pendingByConv } = state;
  const bulkDeleting = state.requests.bulkDelete.pending;
  const [railCollapsed, setRailCollapsed] = React.useState(false);
  const [mobileDrawerOpen, setMobileDrawerOpen] = React.useState(false);

  React.useEffect(() => {
    if (getLocalStorageValue(RAIL_COLLAPSED_KEY) === "1") setRailCollapsed(true);
  }, []);

  React.useEffect(() => {
    const mql = window.matchMedia("(min-width: 1024px)");
    const onChange = () => {
      if (mql.matches) setMobileDrawerOpen(false);
    };
    onChange();
    mql.addEventListener("change", onChange);
    return () => mql.removeEventListener("change", onChange);
  }, []);

  const toggleDesktopRail = React.useCallback(() => {
    const next = !railCollapsed;
    setRailCollapsed(next);
    setLocalStorageValue(RAIL_COLLAPSED_KEY, next ? "1" : "0");
  }, [railCollapsed]);

  const selectConversation = React.useCallback(
    (id: number | null) => {
      setSelectedId(id);
      setMobileDrawerOpen(false);
    },
    [setSelectedId],
  );

  const conversationListSeq = React.useRef(0);
  const reloadConvs = React.useCallback(async () => {
    const seq = ++conversationListSeq.current;
    try {
      const items = await api.conversations();
      if (seq === conversationListSeq.current) {
        dispatch({ type: "list/loaded", items });
        dispatch({ type: "list/loadFinished" });
      }
    } catch {
      // Preserve the selected transcript and list on a transient poll failure.
    }
  }, []);
  React.useEffect(() => {
    const token = syncChatCacheToken();
    if (cachedCatalog) {
      dispatch({ type: "catalogChanged", patch: cachedCatalog });
    }
    if (cachedConversations) {
      dispatch({ type: "list/loaded", items: cachedConversations });
      dispatch({ type: "list/loadFinished" });
    }
    const params = new URLSearchParams(window.location.search);
    const raw = params.has("c") ? params.get("c") : getLocalStorageValue(LAST_CONVERSATION_KEY);
    const targetId = raw && /^[1-9]\d*$/.test(raw) ? Number(raw) : null;
    if (!params.has("c")) {
      updateQuery({ c: targetId !== null ? String(targetId) : "" }, "replace");
    }
    if (targetId !== null) {
      void fetchConversationHistoryDeduped(targetId).catch(() => undefined);
    }
    api
      .agents()
      .then((items) => {
        if (syncChatCacheToken() === token) {
          cachedCatalog = { agents: items, profiles: cachedCatalog?.profiles ?? [] };
        }
        dispatch({ type: "catalogChanged", patch: { agents: items } });
      })
      .catch(() => {
        /* Agent metadata is optional for rendering an existing conversation. */
      });
    api
      .llmProfiles()
      .then((items) => {
        if (syncChatCacheToken() === token) {
          cachedCatalog = { agents: cachedCatalog?.agents ?? [], profiles: items };
        }
        dispatch({ type: "catalogChanged", patch: { profiles: items } });
      })
      .catch(() => {
        /* The conversation remains usable without profile labels. */
      });
  }, []);

  React.useEffect(() => {
    if (!convsLoaded) return;
    syncChatCacheToken();
    cachedConversations = convs;
  }, [convs, convsLoaded]);

  const runningConversationCount = React.useMemo(() => convs.filter((c) => c.running).length, [convs]);
  const runningCountRef = React.useRef(0);
  runningCountRef.current = runningConversationCount;

  // One list poll supplies runtime state for all sidebar rows, including the
  // unselected ones. Pause when the tab is hidden and slow down when all
  // conversations are idle.
  React.useEffect(() => {
    let disposed = false;
    let timer: ReturnType<typeof setTimeout> | undefined;
    const clear = () => {
      if (timer !== undefined) clearTimeout(timer);
      timer = undefined;
    };
    async function poll() {
      clear();
      if (disposed || (typeof document !== "undefined" && document.visibilityState === "hidden")) return;
      await reloadConvs();
      if (!disposed && (typeof document === "undefined" || document.visibilityState !== "hidden")) {
        const delay = runningCountRef.current > 0 ? 2500 : 10000;
        timer = setTimeout(() => void poll(), delay);
      }
    }
    const onVisibility = () => {
      clear();
      if (typeof document === "undefined" || document.visibilityState !== "hidden") {
        void poll();
      }
    };
    if (typeof document !== "undefined") document.addEventListener("visibilitychange", onVisibility);
    void poll();
    return () => {
      disposed = true;
      conversationListSeq.current++;
      clear();
      if (typeof document !== "undefined") document.removeEventListener("visibilitychange", onVisibility);
    };
  }, [reloadConvs]);

  React.useEffect(() => {
    dispatch({ type: "selection/pruned", keep: convs.map((conversation) => conversation.id) });
  }, [convs]);

  React.useEffect(() => {
    const raw = getLocalStorageValue(COLLAPSED_AGENTS_KEY);
    if (!raw) return;
    try {
      const keys = JSON.parse(raw);
      if (Array.isArray(keys))
        dispatch({
          type: "collapsedAgentsRestored",
          keys: keys.filter((key): key is string => typeof key === "string"),
        });
    } catch {
      // Corrupted entry → start with everything expanded.
    }
  }, []);

  // Persist only after the user toggles a group, so hydration never writes back.
  const collapsedAgentsTouched = React.useRef(false);
  const toggleAgentCollapsed = React.useCallback((key: string) => {
    collapsedAgentsTouched.current = true;
    dispatch({ type: "agentGroupToggled", key });
  }, []);
  React.useEffect(() => {
    if (collapsedAgentsTouched.current) {
      setLocalStorageValue(COLLAPSED_AGENTS_KEY, JSON.stringify([...collapsedAgents]));
    }
  }, [collapsedAgents]);

  React.useEffect(() => {
    if (selectedId !== null) setLocalStorageValue(LAST_CONVERSATION_KEY, String(selectedId));
    else removeLocalStorageValue(LAST_CONVERSATION_KEY);
  }, [selectedId]);

  const selected = React.useMemo(() => convs.find((c) => c.id === selectedId) ?? null, [convs, selectedId]);
  const agentByKey = React.useMemo(() => new Map(agents.map((agent) => [agent.key, agent])), [agents]);
  const filteredConversations = React.useMemo(
    () => (agentFilter === null ? convs : convs.filter((conversation) => conversation.agent_key === agentFilter)),
    [convs, agentFilter],
  );
  const visibleConversations = React.useMemo(
    () => filteredConversations.slice(0, visibleConversationCount),
    [filteredConversations, visibleConversationCount],
  );
  // Pinned rows stay a flat block above the groups (server order = pinned_at DESC);
  // everything else is bucketed per agent, most-recently-active agent first.
  const pinnedConversations = React.useMemo(
    () => visibleConversations.filter(conversationIsPinned),
    [visibleConversations],
  );
  const agentGroups = React.useMemo(
    () =>
      groupByAgent(
        visibleConversations.filter((c) => !conversationIsPinned(c)),
        agentByKey,
      ),
    [visibleConversations, agentByKey],
  );
  // conversation agents: custom agents + conversational built-ins (role=assistant,
  // e.g. Auto / assessment). The orchestration built-ins (goals/planner/mainagent/worker)
  // are task-specific and stay hidden from the chat page.
  const chatAgents = React.useMemo(() => agents.filter((a) => !a.builtin || a.role === "assistant"), [agents]);
  const agentFilterOptions = React.useMemo(() => {
    const counts = new Map<string, number>();
    for (const conversation of convs) {
      counts.set(conversation.agent_key, (counts.get(conversation.agent_key) ?? 0) + 1);
    }
    // Include historical sources even if their Agent has since been disabled or deleted.
    const keys = new Set([...chatAgents.map((agent) => agent.key), ...counts.keys()]);
    if (agentFilter !== null) keys.add(agentFilter);
    return [...keys]
      .map((key) => ({ key, name: agentByKey.get(key)?.name || key, count: counts.get(key) ?? 0 }))
      .sort((a, b) => a.name.localeCompare(b.name, intlLocale));
  }, [convs, chatAgents, agentByKey, agentFilter]);
  const conversationCountLabel =
    agentFilter === null
      ? t("{count} total", { count: convs.length })
      : `${filteredConversations.length} / ${convs.length}`;

  function changeAgentFilter(key: string | null) {
    dispatch({ type: "agentFilterChanged", agentFilter: key });
    if (selectedId !== null && nextSelectedIdForAgentFilter(selectedId, convs, key) === null) {
      selectConversation(null);
    }
  }

  const selectedConversationCount = selectedConversationIds.size;
  const allConversationsSelected =
    filteredConversations.length > 0 && selectedConversationCount === filteredConversations.length;
  const someConversationsSelected = selectedConversationCount > 0 && !allConversationsSelected;
  let conversationHeaderChecked: boolean | "indeterminate" = false;
  if (allConversationsSelected) conversationHeaderChecked = true;
  else if (someConversationsSelected) conversationHeaderChecked = "indeterminate";

  const toggleConversationSelected = React.useCallback((id: number, checked: boolean) => {
    dispatch({ type: "conversationCheckedChanged", id, checked });
  }, []);

  function toggleAllConversations(checked: boolean) {
    if (checked) dispatch({ type: "selection/set", ids: filteredConversations.map((conversation) => conversation.id) });
    else dispatch({ type: "selection/cleared" });
  }

  const del = React.useCallback(
    async (id: number) => {
      try {
        await api.deleteConversation(id);
        cachedHistoryByConv.delete(id);
        setSelectedId((current) => (current === id ? null : current));
        dispatch({ type: "conversationDeleted", id });
        void reloadConvs();
      } catch (e) {
        toast.error(t("Delete failed: {error}", { error: (e as Error).message }));
      }
    },
    [reloadConvs, setSelectedId],
  );

  async function deleteSelectedConversations() {
    const ids = [...selectedConversationIds];
    if (ids.length === 0 || bulkDeleting) return;
    dispatch({ type: "request/started", key: "bulkDelete" });
    const deleted = new Set<number>();
    const failed: { id: number; error: string }[] = [];
    try {
      for (let offset = 0; offset < ids.length; offset += 100) {
        const result = await api.deleteConversations(ids.slice(offset, offset + 100));
        for (const item of result.items) {
          if (item.ok) {
            deleted.add(item.id);
            cachedHistoryByConv.delete(item.id);
          } else {
            failed.push({ id: item.id, error: item.error ?? t("conversation not found") });
          }
        }
      }
      if (deleted.has(selectedId ?? -1)) selectConversation(null);
      if (deleted.size > 0) toast.success(t("Deleted {count} conversations", { count: deleted.size }));
      if (failed.length > 0) {
        const details = failed
          .slice(0, 3)
          .map((item) => `#${item.id} (${item.error})`)
          .join("; ");
        toast.error(
          t("Failed to delete {count} conversations: {details}", {
            count: failed.length,
            details: failed.length > 3 ? t("{items} etc.", { items: details }) : details,
          }),
        );
      }
      // Fully successful → return to the clean list; keep selection mode on if
      // some failed so the user can retry the remaining ones.
      dispatch({ type: "bulkDeleteSettled", deleted: [...deleted], allSucceeded: failed.length === 0 });
      void reloadConvs();
    } catch (error) {
      toast.error(t("Bulk delete failed: {error}", { error: (error as Error).message }));
      void reloadConvs();
    } finally {
      dispatch({ type: "request/finished", key: "bulkDelete" });
    }
  }

  const togglePinned = React.useCallback(
    async (conversation: Conversation) => {
      const pinned = conversationIsPinned(conversation);
      try {
        await api.pinConversation(conversation.id, !pinned);
        void reloadConvs();
      } catch (e) {
        const error = (e as Error).message;
        toast.error(pinned ? t("Failed to unpin: {error}", { error }) : t("Failed to pin: {error}", { error }));
      }
    },
    [reloadConvs],
  );

  const startRename = React.useCallback((c: Conversation) => {
    dispatch({ type: "renameChanged", patch: { id: c.id, text: c.title || "" } });
  }, []);
  const setRenameText = React.useCallback((text: string) => dispatch({ type: "renameChanged", patch: { text } }), []);
  const commitRename = React.useCallback(
    async (id: number, value: string) => {
      const title = value.trim();
      dispatch({ type: "renameChanged", patch: { id: null } });
      if (!title) return;
      try {
        await api.renameConversation(id, title);
        void reloadConvs();
      } catch (e) {
        toast.error(t("Rename failed: {error}", { error: (e as Error).message }));
      }
    },
    [reloadConvs],
  );
  const cancelRename = React.useCallback(() => dispatch({ type: "renameChanged", patch: { id: null } }), []);

  const headerLeft = (
    <RailToggleButton
      railCollapsed={railCollapsed}
      runningCount={runningConversationCount}
      onOpenMobileDrawer={() => setMobileDrawerOpen(true)}
      onToggleDesktopRail={toggleDesktopRail}
    />
  );

  const headerQuickNew = (
    <Button
      type="button"
      variant="ghost"
      size="icon-sm"
      className={cn("shrink-0", railCollapsed ? "inline-flex" : "inline-flex lg:hidden")}
      onClick={() => selectConversation(null)}
      title={t("New conversation")}
      aria-label={t("New conversation")}
    >
      <SquarePenIcon className="size-4" />
    </Button>
  );

  const railProps = {
    convsCount: convs.length,
    agentFilter,
    agentFilterOptions,
    filteredConversations,
    pinnedConversations,
    agentGroups,
    visibleConversationCount,
    agentByKey,
    collapsedAgents,
    selectedId,
    renamingId,
    renameText,
    selectionMode,
    selectedConversationIds,
    selectedConversationCount,
    conversationHeaderChecked,
    conversationCountLabel,
    bulkDeleting,
    onNewConversation: () => selectConversation(null),
    onChangeAgentFilter: changeAgentFilter,
    onToggleAllConversations: toggleAllConversations,
    onOpenBulkDelete: () => dispatch({ type: "bulkDeleteOpenChanged", open: true }),
    onEnterSelectionMode: () => dispatch({ type: "selectionModeEntered" }),
    onExitSelectionMode: () => dispatch({ type: "selectionModeExited" }),
    onSelectConversation: selectConversation,
    onStartRename: startRename,
    onRenameText: setRenameText,
    onCommitRename: commitRename,
    onCancelRename: cancelRename,
    onTogglePinned: togglePinned,
    onDelete: del,
    onToggleSelectedForDelete: toggleConversationSelected,
    onToggleAgentCollapsed: toggleAgentCollapsed,
    onShowMore: () => dispatch({ type: "moreConversationsShown" }),
  };

  return (
    <div
      data-content-padding="false"
      data-viewport-lock="true"
      className="flex min-h-0 min-w-0 flex-1 flex-col overflow-hidden md:p-3 lg:p-4"
    >
      <div className="bg-card flex min-h-0 min-w-0 flex-1 overflow-hidden md:rounded-xl md:border">
        {/* left: collapsible conversation rail on desktop */}
        {!railCollapsed && (
          <aside
            aria-label={t("Conversations")}
            className="hidden min-h-0 w-64 shrink-0 flex-col border-r lg:flex xl:w-72"
          >
            <ConversationRail {...railProps} />
          </aside>
        )}

        {/* right: active chat or draft workspace */}
        <div className="flex min-h-0 min-w-0 flex-1 flex-col overflow-hidden">
          {selected ? (
            <ChatView
              key={selected.id}
              conv={selected}
              agents={agents}
              profiles={profiles}
              initial={pendingByConv[selected.id]}
              headerLeft={headerLeft}
              headerQuickNew={headerQuickNew}
              onTitleMaybeChanged={reloadConvs}
              onConvUpdated={reloadConvs}
              onConversationStarted={(nextConv) => {
                dispatch({ type: "conversationStarted", conversation: nextConv });
                selectConversation(nextConv.id);
              }}
            />
          ) : selectedId !== null && !convsLoaded ? (
            <div className="flex min-h-0 flex-1 flex-col">
              <div className="flex h-12 shrink-0 items-center justify-between gap-2 border-b px-3 sm:px-4">
                <div className="flex items-center gap-2">
                  {headerLeft}
                  <Bot className="text-muted-foreground size-4 shrink-0" />
                  <span className="truncate text-sm font-medium">{t("Conversations")}</span>
                </div>
                {headerQuickNew}
              </div>
              <div className="min-h-0 flex-1 overflow-auto">
                <ChatTranscriptSkeleton />
              </div>
            </div>
          ) : sourceRequested ? (
            <div className="flex min-h-0 flex-1 flex-col">
              <div className="flex h-12 shrink-0 items-center justify-between gap-2 border-b px-3 sm:px-4">
                <div className="flex items-center gap-2">
                  {headerLeft}
                  <Bot className="text-muted-foreground size-4 shrink-0" />
                  <span className="truncate text-sm font-medium">{t("Conversations")}</span>
                </div>
                {headerQuickNew}
              </div>
              <div role="status" className="text-muted-foreground p-6 text-sm">
                {convsLoaded ? t("The conversation has been deleted") : t("Loading the conversation…")}
              </div>
            </div>
          ) : (
            <DraftChat
              agents={chatAgents}
              profiles={profiles}
              defaultAgentKey={agentFilter}
              headerLeft={headerLeft}
              onStarted={(c, pending) => {
                // Insert the new conversation immediately so `selected` resolves to
                // it on this render (switching to ChatView right away, before the
                // async reloadConvs lands); reloadConvs then reconciles titles etc.
                dispatch({ type: "conversationStarted", conversation: c, pending });
                setSelectedId(c.id);
                void reloadConvs();
              }}
            />
          )}
        </div>
      </div>

      {/* mobile & tablet slide-over conversation drawer */}
      <Sheet open={mobileDrawerOpen} onOpenChange={setMobileDrawerOpen}>
        <SheetContent
          side="left"
          showCloseButton={false}
          className="bg-card w-[min(20rem,88vw)] max-w-none gap-0 p-0 sm:max-w-none"
        >
          <SheetHeader className="sr-only">
            <SheetTitle>{t("Conversations")}</SheetTitle>
            <SheetDescription>{t("Open conversations")}</SheetDescription>
          </SheetHeader>
          <ConversationRail {...railProps} inDrawer onCloseDrawer={() => setMobileDrawerOpen(false)} />
        </SheetContent>
      </Sheet>
      <AlertDialog open={bulkDeleteOpen} onOpenChange={(open) => dispatch({ type: "bulkDeleteOpenChanged", open })}>
        <AlertDialogContent>
          <AlertDialogHeader>
            <AlertDialogTitle>
              {t("Delete {count} selected conversations?", { count: selectedConversationCount })}
            </AlertDialogTitle>
            <AlertDialogDescription>
              {t(
                "Conversation messages and execution records will be deleted with them. This action cannot be undone.",
              )}
            </AlertDialogDescription>
          </AlertDialogHeader>
          <AlertDialogFooter>
            <AlertDialogCancel disabled={bulkDeleting}>{t("Cancel")}</AlertDialogCancel>
            <AlertDialogAction
              variant="destructive"
              disabled={bulkDeleting || selectedConversationCount === 0}
              onClick={(event) => {
                event.preventDefault();
                void deleteSelectedConversations();
              }}
            >
              {bulkDeleting && <Loader2Icon data-icon="inline-start" className="animate-spin" />}
              {bulkDeleting ? t("Deleting") : t("Confirm delete")}
            </AlertDialogAction>
          </AlertDialogFooter>
        </AlertDialogContent>
      </AlertDialog>
    </div>
  );
}
