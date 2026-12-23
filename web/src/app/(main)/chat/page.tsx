"use client";

import * as React from "react";

import Link from "next/link";

import {
  ArchiveIcon,
  ArchiveRestoreIcon,
  ArrowUpIcon,
  ArrowUpRightIcon,
  BarChart3Icon,
  Bot,
  ChevronDownIcon,
  ChevronRightIcon,
  ClockIcon,
  DownloadIcon,
  GitBranchIcon,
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
  SearchIcon,
  ShieldAlertIcon,
  SparklesIcon,
  Square,
  SquarePenIcon,
  TagIcon,
  Trash2Icon,
  XIcon,
  ZapIcon,
} from "lucide-react";
import { toast } from "sonner";

import { ApprovalExecutionFocus, useApprovalFocus, useApprovalHistory } from "@/components/approval-execution-focus";
import { AiPlanDialog } from "@/components/batch/ai-plan-dialog";
import {
  BatchPreviewDialog,
  OperationStatusBadge,
  OperationsDrawer,
  showOperationToast,
  useOperationWatcher,
} from "@/components/batch/operation-ui";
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
  DropdownMenuGroup,
  DropdownMenuItem,
  DropdownMenuSeparator,
  DropdownMenuTrigger,
} from "@/components/ui/dropdown-menu";
import { Input } from "@/components/ui/input";
import { Popover, PopoverContent, PopoverTrigger } from "@/components/ui/popover";
import { ScrollArea } from "@/components/ui/scroll-area";
import { Select, SelectContent, SelectGroup, SelectItem, SelectTrigger, SelectValue } from "@/components/ui/select";
import { Sheet, SheetContent, SheetDescription, SheetHeader, SheetTitle } from "@/components/ui/sheet";
import { Skeleton } from "@/components/ui/skeleton";
import { Spinner } from "@/components/ui/spinner";
import { Textarea } from "@/components/ui/textarea";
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
import type {
  Activity,
  Agent,
  ChatAttachment,
  Conversation,
  ConversationCounts,
  ConversationResumeItem,
  ConversationSearchHit,
  ConversationTaskDraft,
  ConversationTriageItem,
  ConversationTriageRun,
  ConversationView,
  Finding,
  LLMProfile,
  LootFunnelItem,
  Operation,
  OperationRequest,
} from "@/lib/types";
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

function formatRelTime(ts?: string | null): string {
  if (!ts) return "—";
  const at = Date.parse(ts);
  if (!Number.isFinite(at)) return "—";
  const seconds = Math.max(0, Math.floor((Date.now() - at) / 1000));
  if (seconds < 60) return t("{n}s ago", { n: seconds });
  if (seconds < 3600) return t("{n}m ago", { n: Math.floor(seconds / 60) });
  if (seconds < 86400) return t("{n}h ago", { n: Math.floor(seconds / 3600) });
  return t("{n}d ago", { n: Math.floor(seconds / 86400) });
}

function formatCostMicros(micros?: number): string {
  if (!micros || micros <= 0) return "";
  const dollars = micros / 1_000_000;
  if (dollars < 0.01) return `$${dollars.toFixed(4)}`;
  return `$${dollars.toFixed(2)}`;
}

const OUTCOME_META: Record<string, { label: string; className: string }> = {
  found_issue: { label: "Found issue", className: "border-emerald-500/40 text-emerald-700 dark:text-emerald-300" },
  needs_followup: { label: "Needs follow-up", className: "border-amber-500/40 text-amber-700 dark:text-amber-300" },
  dead_end: { label: "Dead end", className: "border-muted-foreground/30 text-muted-foreground" },
  info: { label: "Info", className: "border-sky-500/40 text-sky-700 dark:text-sky-300" },
};

function outcomeLabel(outcome?: string): string {
  if (!outcome) return "";
  return OUTCOME_META[outcome]?.label ? t(OUTCOME_META[outcome].label) : outcome;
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
    <span className="inline-flex items-center gap-1 rounded bg-blue-500/15 px-1.5 py-0.5 font-medium text-[10px] text-blue-600 dark:text-blue-400">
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
    <div className="shrink-0 border-t bg-background/80 px-2.5 pt-2 pb-[max(0.625rem,env(safe-area-inset-bottom))] backdrop-blur-xs sm:px-4 sm:py-3">
      <div className="mx-auto w-full max-w-4xl">
        <div className="rounded-xl border border-input bg-card shadow-xs transition-colors focus-within:border-ring/60 focus-within:ring-2 focus-within:ring-ring/20">
          {atts.length > 0 && (
            <div className="flex flex-wrap gap-1.5 border-border/60 border-b px-3 py-2">
              {atts.map((a) => (
                <div
                  key={a.path}
                  className="flex max-w-full items-center gap-1.5 rounded-md border bg-muted/50 px-2 py-1 text-xs"
                  title={a.path}
                >
                  <PaperclipIcon className="size-3 shrink-0 text-primary" />
                  <span className="max-w-[min(12rem,55vw)] truncate">{a.name}</span>
                  <span className="shrink-0 text-muted-foreground">{formatBytes(a.size)}</span>
                  {onRemoveAttachment && (
                    <button
                      type="button"
                      className="ml-0.5 text-muted-foreground hover:text-foreground"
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
                    className="size-7 text-muted-foreground hover:text-foreground"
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
          className="inline-flex h-7 min-w-0 max-w-[11rem] items-center gap-1 rounded-md px-2 text-muted-foreground text-xs transition-colors hover:bg-muted hover:text-foreground disabled:pointer-events-none disabled:opacity-40 sm:max-w-[15rem]"
        >
          <ZapIcon className="size-3.5 shrink-0" />
          <span className="truncate">{label}</span>
          <ChevronDownIcon className="size-3 shrink-0 opacity-60" />
        </button>
      </PopoverTrigger>
      <PopoverContent side="top" align="start" className="w-[min(17rem,calc(100vw-2rem))] p-1">
        <p className="px-2 py-1 font-medium text-[11px] text-muted-foreground">{t("Select an LLM profile")}</p>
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
            <span className="text-[11px] text-muted-foreground">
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
            <span className="text-[11px] text-muted-foreground">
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
      <div className="@3xl/chat:flex hidden items-center gap-2 rounded-md bg-muted/50 px-2.5 py-1 text-[11px] text-muted-foreground tabular-nums">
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
            className="@3xl/chat:hidden h-7 gap-1 px-2 text-muted-foreground text-xs tabular-nums"
            aria-label={t("Token usage")}
            title={t("Token usage")}
          >
            <BarChart3Icon className="size-3.5 shrink-0" />
            {anyTokens && <span className="@md/chat:inline hidden">{formatTokens(input + output)}</span>}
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
            <p className="border-t pt-2 text-[11px] text-muted-foreground leading-relaxed">{agentDescription}</p>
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
        className="h-7 w-auto max-w-[11rem] border-transparent bg-muted/60 px-2 text-xs shadow-none hover:bg-muted sm:max-w-[14rem]"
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
      <div className="flex h-11 shrink-0 items-center gap-2 border-border/80 border-b px-3 sm:px-4">
        {headerLeft}
        <Bot className="size-3.5 shrink-0 text-muted-foreground" />
        <span className="truncate font-medium text-[13px]">{t("New conversation")}</span>
      </div>
      {/* empty / landing state fills the panel */}
      <div className="sg-dot-grid flex min-h-0 flex-1 flex-col items-center justify-center gap-2.5 overflow-y-auto px-4 py-6 text-center">
        <div className="flex size-10 items-center justify-center rounded-xl border border-primary/25 bg-card shadow-xs">
          <Bot className="size-5 text-primary" />
        </div>
        <div className="font-semibold text-[15px] tracking-tight">
          {t('Start a conversation with "{name}"', { name: agent?.name ?? t("Agent") })}
        </div>
        {agent?.description && (
          <p className="max-w-md text-muted-foreground text-xs leading-relaxed">{agent.description}</p>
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
  prefill,
  headerLeft,
  headerQuickNew,
  onTitleMaybeChanged,
  onConvUpdated,
  onConversationStarted,
  onOpenCompare,
  onOpenPromote,
  onPrefillConsumed,
}: {
  conv: Conversation;
  agents: Agent[];
  profiles: LLMProfile[];
  // pending text + already-uploaded attachments handed off from a draft that
  // created this conversation via the paperclip (consumed once, on mount).
  initial?: { input?: string; attachments?: ChatAttachment[] };
  prefill?: string;
  headerLeft?: React.ReactNode;
  headerQuickNew?: React.ReactNode;
  onTitleMaybeChanged: () => void;
  onConvUpdated: () => void;
  onConversationStarted?: (nextConv: Conversation) => void;
  onOpenCompare?: () => void;
  onOpenPromote?: () => void;
  onPrefillConsumed?: () => void;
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
  const readMarkedRef = React.useRef<string>("");
  React.useEffect(() => {
    if (!prefill) return;
    dispatch({ type: "composerChanged", patch: { input: prefill } });
    onPrefillConsumed?.();
  }, [prefill, onPrefillConsumed]);
  React.useEffect(() => {
    if (!historyLoaded) return;
    const last = conv.last_activity_id ?? 0;
    const key = `${conv.id}:${last}`;
    if (last > (conv.last_read_activity_id ?? 0) && readMarkedRef.current !== key) {
      readMarkedRef.current = key;
      void api.markConversationRead(conv.id, last).catch(() => undefined);
    }
  }, [conv.id, conv.last_activity_id, conv.last_read_activity_id, historyLoaded]);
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

  async function branchFrom(seq: number) {
    if (turnActionBusy) return;
    setTurnActionBusy(true);
    try {
      const branch = await api.forkConversation(conv.id, { activity_id: seq });
      toast.success(t("Branched into a new conversation"));
      onConversationStarted?.(branch);
    } catch (e) {
      toast.error(t("Branch failed: {error}", { error: (e as Error).message }));
    } finally {
      setTurnActionBusy(false);
    }
  }

  async function saveMemory() {
    try {
      await api.promoteConversation(conv.id, { kind: "memory" });
      toast.success(t("Saved to memory"));
    } catch (e) {
      toast.error(t("Save failed: {error}", { error: (e as Error).message }));
    }
  }

  const loadingHistory = !historyLoaded && messages.length === 0;
  const emptyHistory = historyLoaded && messages.length === 0 && !running;

  return (
    <SideQuestionWorkspace side={side} label={agent?.name ?? conv.agent_key} composerLayout="inline">
      <div className="@container/chat flex min-h-0 min-w-0 flex-1 flex-col">
        {/* header: rail toggle + title/agent + compact token stats & side-question */}
        <div className="flex min-h-13 shrink-0 items-center justify-between gap-2 border-b px-3 py-2 sm:px-4">
          <div className="flex min-w-0 flex-1 items-center gap-2">
            {headerLeft}
            <div className="flex size-7 shrink-0 items-center justify-center rounded-md bg-primary/10 text-primary">
              <Bot className="size-4" />
            </div>
            <div className="min-w-0 flex-1">
              <div className="flex min-w-0 items-center gap-1.5">
                <span className="truncate font-medium text-sm">{conv.title || agent?.name || conv.agent_key}</span>
                {agent && !agent.builtin && (
                  <Badge variant="outline" className="@md/chat:inline-flex hidden shrink-0 px-1.5 py-0 text-[10px]">
                    {t("Custom")}
                  </Badge>
                )}
                {running && <LiveBadge />}
                {conv.branch_label && (
                  <Badge variant="outline" className="shrink-0 gap-1 px-1.5 py-0 text-[10px]">
                    <GitBranchIcon className="size-2.5" />
                    {conv.branch_label}
                  </Badge>
                )}
                {conv.task_id && (
                  <Badge variant="outline" className="shrink-0 px-1.5 py-0 font-mono text-[10px]">
                    Task #{conv.task_id}
                  </Badge>
                )}
              </div>
              <div className="flex min-w-0 items-center gap-1.5 text-[11px] text-muted-foreground">
                <span className="shrink-0 truncate font-medium text-foreground/75">
                  {agent?.name ?? conv.agent_key}
                </span>
                {agent?.name && agent.name !== conv.agent_key && (
                  <span className="@lg/chat:inline hidden shrink-0 font-mono opacity-75">{conv.agent_key}</span>
                )}
                {agent?.description && (
                  <span className="@3xl/chat:inline hidden min-w-0 truncate">· {agent.description}</span>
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
            <DropdownMenu>
              <DropdownMenuTrigger asChild>
                <Button
                  variant="ghost"
                  size="icon-sm"
                  title={t("Conversation actions")}
                  aria-label={t("Conversation actions")}
                >
                  <MoreHorizontalIcon className="size-4" />
                </Button>
              </DropdownMenuTrigger>
              <DropdownMenuContent align="end">
                <DropdownMenuGroup>
                  <DropdownMenuItem onSelect={() => onOpenPromote?.()}>
                    <SparklesIcon />
                    {t("Create task from chat")}
                  </DropdownMenuItem>
                  <DropdownMenuItem onSelect={() => void saveMemory()}>
                    <Bot />
                    {t("Save to memory")}
                  </DropdownMenuItem>
                  <DropdownMenuItem onSelect={() => onOpenCompare?.()}>
                    <GitBranchIcon />
                    {t("Compare branches")}
                  </DropdownMenuItem>
                </DropdownMenuGroup>
                <DropdownMenuSeparator />
                <DropdownMenuGroup>
                  <DropdownMenuItem
                    onSelect={() => {
                      void api
                        .downloadConversation(conv.id, "md")
                        .catch((e) => toast.error(t("Download failed: {error}", { error: (e as Error).message })));
                    }}
                  >
                    <DownloadIcon />
                    {t("Export Markdown")}
                  </DropdownMenuItem>
                  <DropdownMenuItem
                    onSelect={() => {
                      void api
                        .downloadConversation(conv.id, "json")
                        .catch((e) => toast.error(t("Download failed: {error}", { error: (e as Error).message })));
                    }}
                  >
                    <DownloadIcon />
                    {t("Export JSON")}
                  </DropdownMenuItem>
                </DropdownMenuGroup>
              </DropdownMenuContent>
            </DropdownMenu>
            <SideQuestionButton side={side} />
            {headerQuickNew}
          </div>
        </div>

        {conv.finding_id ? (
          <div className="flex flex-wrap items-center justify-between gap-2 border-b bg-muted/40 px-3 py-1.5 text-xs sm:px-4">
            <div className="flex min-w-0 flex-wrap items-center gap-1.5">
              <ShieldAlertIcon className="size-3.5 shrink-0 text-primary" />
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
              ) : (
                linkedFindingFailed && (
                  <span className="text-muted-foreground">{t("Linked finding is no longer available")}</span>
                )
              )}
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
          <ScrollArea type="auto" className="[&_[data-slot=scroll-area-viewport]>div]:block! min-h-0 min-w-0 flex-1">
            <div className="mx-auto w-full min-w-0 max-w-4xl px-3 py-3 sm:px-5 sm:py-4" ref={contentRef}>
              {loadingHistory && <ChatTranscriptSkeleton />}
              {emptyHistory &&
                (conv.finding_id ? (
                  <div className="mx-auto flex max-w-2xl flex-col items-center gap-4 py-10 text-center">
                    <div className="space-y-1">
                      <p className="font-medium text-foreground text-sm">
                        {t("Focused finding & briefing context mounted")}
                      </p>
                      <p className="text-muted-foreground text-xs">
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
                                  "Inspect the mounted loot keys with list_loot, verify live status, billing tier, and safe concurrency, and persist the verified result via record_loot_verification.",
                                ),
                              },
                            ]
                          : []),
                      ].map((chip) => (
                        <Button
                          key={chip.label}
                          type="button"
                          variant="outline"
                          className="h-auto justify-start whitespace-normal px-3 py-2.5 text-left text-xs"
                          disabled={sending || running}
                          onClick={() => void sendPromptText(chip.prompt)}
                        >
                          {chip.label}
                        </Button>
                      ))}
                    </div>
                  </div>
                ) : (
                  <div className="py-10 text-center text-muted-foreground text-sm">
                    {t('Start a conversation with "{name}"', { name: agent?.name ?? conv.agent_key })}
                  </div>
                ))}
              {!loadingHistory && !emptyHistory && (
                <>
                  {hasMore && (
                    <div className="pb-2 text-center text-[11px] text-muted-foreground/70">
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
                    onBranch={!running && !turnActionBusy ? branchFrom : undefined}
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
  onArchive,
  onTrash,
  onRestore,
  onPurge,
  onSnooze,
  onExport,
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
  onArchive: (conversation: Conversation) => void;
  onTrash: (conversation: Conversation) => void;
  onRestore: (conversation: Conversation) => void;
  onPurge: (conversation: Conversation) => void;
  onSnooze: (conversation: Conversation) => void;
  onExport: (conversation: Conversation) => void;
  onDelete: (id: number) => void;
  selectionMode: boolean;
  selectedForDelete: boolean;
  onSelectedForDeleteChange: (id: number, checked: boolean) => void;
}) {
  const [deleteOpen, setDeleteOpen] = React.useState(false);
  const renameInputRef = React.useRef<HTMLInputElement>(null);
  const cancelRenameRef = React.useRef(false);
  const pinned = conversationIsPinned(conv);
  const trashed = Boolean(conv.deleted_at);
  const archived = Boolean(conv.archived_at);
  const unread = !trashed && !conv.running && (conv.last_read_activity_id ?? 0) < (conv.last_activity_id ?? 0);
  const outcome = OUTCOME_META[conv.outcome ?? ""];
  const cost = formatCostMicros(conv.cost_micros);

  React.useEffect(() => {
    if (!renaming) return;
    cancelRenameRef.current = false;
    renameInputRef.current?.focus();
    renameInputRef.current?.select();
  }, [renaming]);

  return (
    <div
      className={cn(
        "cv-row-sm group relative flex min-w-0 items-center gap-1 rounded-[5px] pr-1 transition-colors",
        active
          ? "bg-accent text-accent-foreground before:absolute before:inset-y-1 before:left-0 before:w-[2px] before:rounded-full before:bg-primary"
          : "hover:bg-accent/50",
        trashed && "opacity-75",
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
          className="min-w-0 flex-1 rounded-md border border-input bg-background px-2 py-1 text-sm"
        />
      ) : (
        <button
          type="button"
          onClick={() => onSelect(conv.id)}
          onDoubleClick={() => onStartRename(conv)}
          title={t("Double-click to rename")}
          className="min-w-0 flex-1 rounded-md px-2 py-1.5 text-left"
        >
          <div className="flex min-w-0 items-center gap-1.5">
            {pinned && <PinIcon className="size-3 shrink-0 text-primary" aria-label={t("Pinned")} />}
            {unread && <span aria-hidden="true" className="size-1.5 shrink-0 rounded-full bg-primary" />}
            <div className={cn("truncate text-sm", unread && "font-semibold")}>
              {conv.title || t("New conversation")}
            </div>
            {conv.running ? (
              <Badge variant="secondary" className="shrink-0 gap-1" title={t("Agent is running")}>
                <Spinner className="size-3" aria-hidden="true" />
                {t("Running")}
              </Badge>
            ) : null}
            {outcome && (
              <Badge variant="outline" className={cn("shrink-0 px-1 py-0 text-[9px]", outcome.className)}>
                {outcomeLabel(conv.outcome)}
              </Badge>
            )}
            {archived && (
              <Badge variant="outline" className="shrink-0 px-1 py-0 text-[9px] text-muted-foreground">
                {t("Archived")}
              </Badge>
            )}
            {trashed && (
              <Badge variant="outline" className="shrink-0 px-1 py-0 text-[9px] text-destructive">
                {t("Trash")}
              </Badge>
            )}
          </div>
          {conv.last_message_preview && (
            <p className="mt-0.5 truncate text-[11px] text-muted-foreground">{conv.last_message_preview}</p>
          )}
          <div className="mt-0.5 flex min-w-0 items-center gap-1 text-[11px] text-muted-foreground">
            {conv.finding_id && (
              <Badge
                variant="outline"
                className="h-4 shrink-0 gap-0.5 px-1 py-0 font-mono text-[9px] text-primary"
                title={t("Linked to finding #{id}", { id: conv.finding_id })}
              >
                <ShieldAlertIcon className="size-2.5" />#{conv.finding_id}
              </Badge>
            )}
            {conv.task_id && (
              <Badge
                variant="outline"
                className="h-4 shrink-0 gap-0.5 px-1 py-0 font-mono text-[9px]"
                title={t("Linked to task #{id}", { id: conv.task_id })}
              >
                #{conv.task_id}
              </Badge>
            )}
            {conv.branch_label && (
              <Badge variant="outline" className="h-4 shrink-0 gap-0.5 px-1 py-0 text-[9px]">
                <GitBranchIcon className="size-2.5" />
                {conv.branch_label}
              </Badge>
            )}
            {showAgent && (
              <>
                <Bot className="size-3 shrink-0" />
                <span className="min-w-0 truncate">{agent?.name ?? conv.agent_key}</span>
                <span className="shrink-0">·</span>
              </>
            )}
            <span className="shrink-0" title={conv.last_activity_at ?? conv.updated_at}>
              {formatRelTime(conv.last_activity_at ?? conv.updated_at)}
            </span>
            {cost && <span className="shrink-0 tabular-nums">{cost}</span>}
            <span className="shrink-0 opacity-60">#{conv.id}</span>
          </div>
          {(conv.outcome_tags?.length ?? 0) > 0 && (
            <div className="mt-1 flex flex-wrap gap-1">
              {conv.outcome_tags!.slice(0, 4).map((tag) => (
                <Badge key={tag} variant="secondary" className="px-1 py-0 text-[9px] font-normal">
                  {tag}
                </Badge>
              ))}
            </div>
          )}
        </button>
      )}
      <DropdownMenu>
        <DropdownMenuTrigger asChild>
          <Button
            variant="ghost"
            size="icon-sm"
            className="shrink-0 text-muted-foreground"
            aria-label={t('Manage conversation "{title}"', { title: conv.title || t("New conversation") })}
          >
            <MoreHorizontalIcon />
          </Button>
        </DropdownMenuTrigger>
        <DropdownMenuContent align="end">
          {trashed ? (
            <>
              <DropdownMenuGroup>
                <DropdownMenuItem onSelect={() => onRestore(conv)}>
                  <ArchiveRestoreIcon />
                  {t("Restore")}
                </DropdownMenuItem>
                <DropdownMenuItem onSelect={() => onExport(conv)}>
                  <DownloadIcon />
                  {t("Export Markdown")}
                </DropdownMenuItem>
              </DropdownMenuGroup>
              <DropdownMenuSeparator />
              <DropdownMenuGroup>
                <DropdownMenuItem variant="destructive" onSelect={() => setDeleteOpen(true)}>
                  <Trash2Icon />
                  {t("Delete forever")}
                </DropdownMenuItem>
              </DropdownMenuGroup>
            </>
          ) : (
            <>
              <DropdownMenuGroup>
                <DropdownMenuItem onSelect={() => onStartRename(conv)}>
                  <PencilIcon />
                  {t("Rename")}
                </DropdownMenuItem>
                <DropdownMenuItem onSelect={() => onTogglePinned(conv)}>
                  {pinned ? <PinOffIcon /> : <PinIcon />}
                  {pinned ? t("Unpin") : t("Pin")}
                </DropdownMenuItem>
                <DropdownMenuItem onSelect={() => onArchive(conv)}>
                  {archived ? <ArchiveRestoreIcon /> : <ArchiveIcon />}
                  {archived ? t("Unarchive") : t("Archive")}
                </DropdownMenuItem>
                <DropdownMenuItem onSelect={() => onSnooze(conv)}>
                  <ClockIcon />
                  {t("Snooze 1 day")}
                </DropdownMenuItem>
                <DropdownMenuItem onSelect={() => onExport(conv)}>
                  <DownloadIcon />
                  {t("Export Markdown")}
                </DropdownMenuItem>
              </DropdownMenuGroup>
              <DropdownMenuSeparator />
              <DropdownMenuGroup>
                <DropdownMenuItem variant="destructive" onSelect={() => setDeleteOpen(true)}>
                  <Trash2Icon />
                  {t("Move to Trash")}
                </DropdownMenuItem>
              </DropdownMenuGroup>
            </>
          )}
        </DropdownMenuContent>
      </DropdownMenu>
      <AlertDialog open={deleteOpen} onOpenChange={setDeleteOpen}>
        <AlertDialogContent>
          <AlertDialogHeader>
            <AlertDialogTitle>
              {trashed
                ? t('Delete conversation "{title}" permanently?', { title: conv.title || t("New conversation") })
                : t('Move conversation "{title}" to Trash?', { title: conv.title || t("New conversation") })}
            </AlertDialogTitle>
            <AlertDialogDescription>
              {trashed
                ? t("This permanently deletes the conversation and its messages. It cannot be undone.")
                : t("You can restore it from Trash for 30 days.")}
            </AlertDialogDescription>
          </AlertDialogHeader>
          <AlertDialogFooter>
            <AlertDialogCancel>{t("Cancel")}</AlertDialogCancel>
            <AlertDialogAction
              onClick={() => {
                if (trashed) onPurge(conv);
                else onTrash(conv);
              }}
            >
              {trashed ? t("Delete forever") : t("Move to Trash")}
            </AlertDialogAction>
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
  view,
  query,
  counts,
  nextCursor,
  selectionFilter,
  deepSearchOpen,
  searchHits,
  searchLoading,
  askResult,
  askLoading,
  resumeItems,
  resumeLoading,
  onNewConversation,
  onChangeAgentFilter,
  onChangeView,
  onChangeQuery,
  onToggleAllConversations,
  onEnterSelectionMode,
  onExitSelectionMode,
  onSelectConversation,
  onStartRename,
  onRenameText,
  onCommitRename,
  onCancelRename,
  onTogglePinned,
  onArchive,
  onTrash,
  onRestore,
  onPurge,
  onSnooze,
  onExport,
  onDelete,
  onToggleSelectedForDelete,
  onToggleAgentCollapsed,
  onShowMore,
  onBulkAction,
  onOpenTriage,
  onOpenOperations,
  onOpenAiPlan,
  onSelectAllMatching,
  onClearSelection,
  onToggleDeepSearch,
  onAskQuestion,
  onResume,
  onRecap,
  onSnoozeResume,
  onArchiveResume,
  savedViews,
  onSaveView,
  onApplySavedView,
  onDeleteSavedView,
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
  view: ConversationView;
  query: string;
  counts: ConversationCounts | null;
  nextCursor: string;
  selectionFilter: { matched: number } | null;
  deepSearchOpen: boolean;
  searchHits: ConversationSearchHit[];
  searchLoading: boolean;
  askResult: {
    answer: string;
    citations: { conversation_id: number; activity_id: number; title: string; snippet: string }[];
  } | null;
  askLoading: boolean;
  resumeItems: ConversationResumeItem[];
  resumeLoading: boolean;
  onNewConversation: () => void;
  onChangeAgentFilter: (key: string | null) => void;
  onChangeView: (view: ConversationView) => void;
  onChangeQuery: (query: string) => void;
  onToggleAllConversations: (checked: boolean) => void;
  onEnterSelectionMode: () => void;
  onExitSelectionMode: () => void;
  onSelectConversation: (id: number) => void;
  onStartRename: (conversation: Conversation) => void;
  onRenameText: (text: string) => void;
  onCommitRename: (id: number, title: string) => void;
  onCancelRename: () => void;
  onTogglePinned: (conversation: Conversation) => void;
  onArchive: (conversation: Conversation) => void;
  onTrash: (conversation: Conversation) => void;
  onRestore: (conversation: Conversation) => void;
  onPurge: (conversation: Conversation) => void;
  onSnooze: (conversation: Conversation) => void;
  onExport: (conversation: Conversation) => void;
  onDelete: (id: number) => void;
  onToggleSelectedForDelete: (id: number, checked: boolean) => void;
  onToggleAgentCollapsed: (key: string) => void;
  onShowMore: () => void;
  onBulkAction: (action: string) => void;
  onOpenTriage: () => void;
  onOpenOperations: () => void;
  onOpenAiPlan: () => void;
  onSelectAllMatching: () => void;
  onClearSelection: () => void;
  onToggleDeepSearch: () => void;
  onAskQuestion: () => void;
  onResume: (item: ConversationResumeItem) => void;
  onRecap: (item: ConversationResumeItem) => void;
  onSnoozeResume: (item: ConversationResumeItem) => void;
  onArchiveResume: (item: ConversationResumeItem) => void;
  savedViews: { name: string; view: ConversationView; agent: string | null; query: string }[];
  onSaveView: () => void;
  onApplySavedView: (view: { name: string; view: ConversationView; agent: string | null; query: string }) => void;
  onDeleteSavedView: (name: string) => void;
}) {
  const matchingTotal = agentFilter ? (counts?.by_agent?.[agentFilter] ?? convsCount) : (counts?.all ?? convsCount);
  const viewChips: { view: ConversationView; label: string; count?: number }[] = [
    { view: "active", label: t("Active"), count: counts?.active },
    { view: "continue", label: t("Continue"), count: counts?.needs_attention },
    { view: "needs_attention", label: t("Needs attention"), count: counts?.needs_attention },
    { view: "unread", label: t("Unread"), count: counts?.unread },
    { view: "archived", label: t("Archived"), count: counts?.archived },
    { view: "trash", label: t("Trash"), count: counts?.trash },
  ];
  return (
    <div className="flex min-h-0 min-w-0 flex-1 flex-col overflow-hidden">
      {inDrawer && (
        <div className="flex h-12 shrink-0 items-center justify-between border-b px-3">
          <span className="font-semibold text-sm">{t("Conversations")}</span>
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
      <div className="flex shrink-0 flex-col gap-1.5 border-border/80 border-b p-2">
        <div className="flex items-center gap-1">
          <Button size="sm" className="h-7 min-w-0 flex-1 text-xs" onClick={onNewConversation}>
            <PlusIcon className="size-3.5" /> {t("New conversation")}
          </Button>
          <Button
            type="button"
            size="icon-sm"
            variant="outline"
            className="size-7"
            onClick={onOpenTriage}
            title={t("Tidy up with AI")}
            aria-label={t("Tidy up with AI")}
          >
            <SparklesIcon className="size-3.5" />
          </Button>
          <Button
            type="button"
            size="icon-sm"
            variant="outline"
            className="size-7"
            onClick={onOpenOperations}
            title={t("Operations")}
            aria-label={t("Operations")}
          >
            <ListChecksIcon className="size-3.5" />
          </Button>
        </div>

        <div className="flex items-center gap-1">
          <div className="relative min-w-0 flex-1">
            <SearchIcon className="pointer-events-none absolute top-1/2 left-2 size-3 -translate-y-1/2 text-muted-foreground" />
            <Input
              value={query}
              onChange={(e) => onChangeQuery(e.target.value)}
              placeholder={t("Search conversations")}
              className="h-7 pl-6.5 text-xs"
              aria-label={t("Search conversations")}
            />
          </div>
          <Button
            type="button"
            size="icon-sm"
            className="size-7"
            variant={deepSearchOpen ? "secondary" : "ghost"}
            onClick={onToggleDeepSearch}
            disabled={!query.trim()}
            title={t("Search messages")}
            aria-label={t("Search messages")}
          >
            <SearchIcon className="size-3.5" />
          </Button>
          <Button
            type="button"
            size="icon-sm"
            className="size-7"
            variant="ghost"
            onClick={onAskQuestion}
            disabled={!query.trim() || askLoading}
            title={t("Ask across conversations")}
            aria-label={t("Ask across conversations")}
          >
            {askLoading ? <Loader2Icon className="size-3.5 animate-spin" /> : <SparklesIcon className="size-3.5" />}
          </Button>
        </div>

        <div className="-mx-0.5 flex items-center gap-0.5 overflow-x-auto px-0.5 pb-0.5 [scrollbar-width:none]">
          {viewChips.map((chip) => (
            <button
              key={chip.view}
              type="button"
              onClick={() => onChangeView(chip.view)}
              className={cn(
                "inline-flex h-6 shrink-0 items-center gap-1 whitespace-nowrap rounded-[5px] px-2 text-[11px] transition-colors",
                view === chip.view
                  ? "bg-accent font-medium text-foreground"
                  : "text-muted-foreground hover:bg-muted/70 hover:text-foreground",
              )}
            >
              {chip.label}
              {chip.count !== undefined && chip.count > 0 && (
                <span className="tabular-nums opacity-65">{chip.count}</span>
              )}
            </button>
          ))}
        </div>

        {(savedViews.length > 0 || view !== "active" || query.trim() || agentFilter) && (
          <div className="flex flex-wrap items-center gap-1">
            {savedViews.map((sv) => (
              <span
                key={sv.name}
                className="inline-flex items-center gap-0.5 rounded-full border border-dashed px-2 py-0.5 text-[10px] text-muted-foreground"
              >
                <button type="button" onClick={() => onApplySavedView(sv)} className="hover:text-foreground">
                  {sv.name}
                </button>
                <button
                  type="button"
                  onClick={() => onDeleteSavedView(sv.name)}
                  aria-label={t("Remove saved view {name}", { name: sv.name })}
                  className="hover:text-destructive"
                >
                  ×
                </button>
              </span>
            ))}
            <button
              type="button"
              onClick={onSaveView}
              className="rounded-full border px-2 py-0.5 text-[10px] text-muted-foreground hover:bg-muted hover:text-foreground"
            >
              {t("Save view")}
            </button>
          </div>
        )}

        <div className="flex items-center gap-1.5">
          <Select
            value={agentFilter === null ? "all" : `agent:${agentFilter}`}
            onValueChange={(value) => onChangeAgentFilter(value === "all" ? null : value.slice(6))}
            disabled={bulkDeleting}
          >
            <SelectTrigger size="sm" className="min-w-0 flex-1" aria-label={t("Filter conversations by agent")}>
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
          <Button
            type="button"
            size="icon-sm"
            variant="outline"
            onClick={onOpenAiPlan}
            title={t("Ask AI to batch")}
            aria-label={t("Ask AI to batch")}
          >
            <ZapIcon className="size-3.5" />
          </Button>
        </div>

        {convsCount > 0 &&
          (selectionMode ? (
            <div className="space-y-1.5 rounded-md border bg-muted/30 p-1.5">
              <div className="flex items-center gap-2 px-1">
                <Checkbox
                  checked={conversationHeaderChecked}
                  onCheckedChange={(checked) => onToggleAllConversations(checked === true)}
                  aria-label={t("Select all conversations matching the current filter")}
                  disabled={filteredConversations.length === 0 || bulkDeleting}
                />
                <span className="min-w-0 flex-1 text-muted-foreground text-xs tabular-nums">
                  {selectionFilter
                    ? t("{count} matching selected", { count: selectionFilter.matched })
                    : selectedConversationCount > 0
                      ? t("{count} selected", { count: selectedConversationCount })
                      : conversationCountLabel}
                </span>
                <Button size="xs" variant="ghost" onClick={onExitSelectionMode}>
                  {t("Done")}
                </Button>
              </div>
              {!selectionFilter &&
                selectedConversationCount > 0 &&
                filteredConversations.length > 0 &&
                selectedConversationCount === filteredConversations.length &&
                matchingTotal > filteredConversations.length && (
                  <Button size="xs" variant="secondary" className="w-full" onClick={onSelectAllMatching}>
                    {t("Select all {count} matching", { count: matchingTotal })}
                  </Button>
                )}
              {selectionFilter && (
                <Button size="xs" variant="ghost" className="w-full" onClick={onClearSelection}>
                  {t("Clear selection")}
                </Button>
              )}
              <div className="flex flex-wrap gap-1">
                {view === "trash" ? (
                  <>
                    <Button size="xs" variant="outline" disabled={bulkDeleting} onClick={() => onBulkAction("restore")}>
                      <ArchiveRestoreIcon /> {t("Restore")}
                    </Button>
                    <Button
                      size="xs"
                      variant="destructive"
                      disabled={bulkDeleting}
                      onClick={() => onBulkAction("purge")}
                    >
                      <Trash2Icon /> {t("Delete forever")}
                    </Button>
                  </>
                ) : view === "archived" ? (
                  <>
                    <Button
                      size="xs"
                      variant="outline"
                      disabled={bulkDeleting}
                      onClick={() => onBulkAction("unarchive")}
                    >
                      <ArchiveRestoreIcon /> {t("Unarchive")}
                    </Button>
                    <Button size="xs" variant="outline" disabled={bulkDeleting} onClick={() => onBulkAction("trash")}>
                      <Trash2Icon /> {t("Trash")}
                    </Button>
                  </>
                ) : (
                  <>
                    <Button size="xs" variant="outline" disabled={bulkDeleting} onClick={() => onBulkAction("archive")}>
                      <ArchiveIcon /> {t("Archive")}
                    </Button>
                    <Button size="xs" variant="outline" disabled={bulkDeleting} onClick={() => onBulkAction("pin")}>
                      <PinIcon /> {t("Pin")}
                    </Button>
                    <Button size="xs" variant="outline" disabled={bulkDeleting} onClick={() => onBulkAction("trash")}>
                      <Trash2Icon /> {t("Trash")}
                    </Button>
                  </>
                )}
                <Button size="xs" variant="ghost" disabled={bulkDeleting} onClick={onOpenAiPlan}>
                  <SparklesIcon /> {t("AI plan")}
                </Button>
              </div>
            </div>
          ) : (
            <div className="flex items-center gap-2 px-1">
              <span className="min-w-0 flex-1 text-muted-foreground text-xs tabular-nums">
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

      {deepSearchOpen && (
        <div className="max-h-56 shrink-0 overflow-y-auto border-b px-2 py-1.5">
          <div className="mb-1 flex items-center justify-between px-1 text-[11px] text-muted-foreground">
            <span>{t("Message search")}</span>
            {searchLoading && <Spinner className="size-3" />}
          </div>
          {!searchLoading && searchHits.length === 0 && (
            <p className="px-1 py-2 text-muted-foreground text-xs">{t("No matching messages.")}</p>
          )}
          {searchHits.map((hit) => (
            <button
              key={`${hit.conversation_id}-${hit.activity_id}`}
              type="button"
              onClick={() => onSelectConversation(hit.conversation_id)}
              className="mb-1 block w-full rounded-md border px-2 py-1.5 text-left hover:bg-muted/60"
            >
              <div className="flex items-center justify-between gap-2 text-[11px]">
                <span className="truncate font-medium">{hit.title || t("New conversation")}</span>
                <span className="shrink-0 text-muted-foreground">{formatRelTime(hit.created_at)}</span>
              </div>
              <p className="mt-0.5 line-clamp-2 text-[11px] text-muted-foreground">{hit.snippet}</p>
            </button>
          ))}
        </div>
      )}

      {askResult && (
        <div className="max-h-64 shrink-0 overflow-y-auto border-b bg-muted/20 px-3 py-2 text-xs">
          <div className="mb-1 flex items-center gap-1 font-medium">
            <SparklesIcon className="size-3 text-primary" /> {t("Answer from conversations")}
          </div>
          <p className="whitespace-pre-wrap leading-relaxed">{askResult.answer}</p>
          {askResult.citations.length > 0 && (
            <div className="mt-1.5 flex flex-wrap gap-1">
              {askResult.citations.map((c) => (
                <button
                  key={`${c.conversation_id}-${c.activity_id}`}
                  type="button"
                  onClick={() => onSelectConversation(c.conversation_id)}
                  className="rounded-full border px-2 py-0.5 text-[10px] hover:bg-muted"
                  title={c.snippet}
                >
                  #{c.conversation_id} · {c.title || t("Conversation")}
                </button>
              ))}
            </div>
          )}
        </div>
      )}

      <ScrollArea
        key={`${agentFilter ?? "all"}:${view}:${query}`}
        type="auto"
        className="[&_[data-slot=scroll-area-viewport]>div]:block! min-h-0 min-w-0 flex-1"
      >
        <div className="flex min-w-0 flex-col gap-0.5 p-2">
          {view === "continue" ? (
            <div className="space-y-1.5">
              {resumeLoading && (
                <div className="flex items-center gap-2 px-2 py-4 text-muted-foreground text-xs">
                  <Spinner /> {t("Loading…")}
                </div>
              )}
              {!resumeLoading && resumeItems.length === 0 && (
                <p className="px-2 py-6 text-center text-muted-foreground text-xs">
                  {t("No unfinished conversations.")}
                </p>
              )}
              {resumeItems.map((item) => (
                <div key={item.conversation.id} className="rounded-md border p-2 text-xs">
                  <button type="button" onClick={() => onResume(item)} className="block w-full text-left">
                    <div className="flex items-center justify-between gap-2">
                      <span className="truncate font-medium">{item.conversation.title || t("New conversation")}</span>
                      <Badge variant="outline" className="shrink-0 text-[9px]">
                        {item.reason}
                      </Badge>
                    </div>
                    {item.recap ? (
                      <>
                        <p className="mt-1 line-clamp-3 text-muted-foreground">{item.recap.summary}</p>
                        {item.recap.next_step && <p className="mt-1 text-foreground/80">→ {item.recap.next_step}</p>}
                      </>
                    ) : (
                      <p className="mt-1 line-clamp-2 text-muted-foreground">
                        {item.conversation.last_message_preview || t("No recap yet.")}
                      </p>
                    )}
                  </button>
                  <div className="mt-1.5 flex flex-wrap gap-1">
                    <Button size="xs" variant="outline" onClick={() => onResume(item)}>
                      {t("Resume")}
                    </Button>
                    <Button size="xs" variant="ghost" onClick={() => onRecap(item)}>
                      {t("Recap")}
                    </Button>
                    <Button size="xs" variant="ghost" onClick={() => onSnoozeResume(item)}>
                      {t("Snooze 1 day")}
                    </Button>
                    <Button size="xs" variant="ghost" onClick={() => onArchiveResume(item)}>
                      {t("Archive")}
                    </Button>
                  </div>
                </div>
              ))}
            </div>
          ) : (
            <>
              {filteredConversations.length === 0 && (
                <p className="px-2 py-6 text-center text-muted-foreground text-xs">
                  {query.trim()
                    ? t("No matching conversations.")
                    : agentFilter === null
                      ? t("No conversations yet")
                      : t("No conversations for this agent")}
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
                  onArchive={onArchive}
                  onTrash={onTrash}
                  onRestore={onRestore}
                  onPurge={onPurge}
                  onSnooze={onSnooze}
                  onExport={onExport}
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
                          onArchive={onArchive}
                          onTrash={onTrash}
                          onRestore={onRestore}
                          onPurge={onPurge}
                          onSnooze={onSnooze}
                          onExport={onExport}
                          onDelete={onDelete}
                          selectionMode={selectionMode}
                          selectedForDelete={selectedConversationIds.has(c.id)}
                          onSelectedForDeleteChange={onToggleSelectedForDelete}
                        />
                      ))}
                  </React.Fragment>
                );
              })}
              {nextCursor && (
                <Button type="button" variant="ghost" size="sm" className="mt-1 w-full" onClick={onShowMore}>
                  {t("Load more")}
                </Button>
              )}
            </>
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
  const { agentFilter, view, query, collapsedAgents } = state.sidebar;
  const { nextCursor, counts } = state;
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
  const { id: renamingId, text: renameText } = state.rename;
  const { selectionMode, selection: selectedConversationIds, pendingByConv } = state;
  const bulkDeleting = state.requests.bulkDelete.pending;
  const [railCollapsed, setRailCollapsed] = React.useState(false);
  const [mobileDrawerOpen, setMobileDrawerOpen] = React.useState(false);

  // Inbox feature state.
  const [selectionFilter, setSelectionFilter] = React.useState<{ matched: number } | null>(null);
  const [deepSearchOpen, setDeepSearchOpen] = React.useState(false);
  const [searchHits, setSearchHits] = React.useState<ConversationSearchHit[]>([]);
  const [searchLoading, setSearchLoading] = React.useState(false);
  const [askResult, setAskResult] = React.useState<{
    answer: string;
    citations: { conversation_id: number; activity_id: number; title: string; snippet: string }[];
  } | null>(null);
  const [askLoading, setAskLoading] = React.useState(false);
  const [resumeItems, setResumeItems] = React.useState<ConversationResumeItem[]>([]);
  const [resumeLoading, setResumeLoading] = React.useState(false);
  const [triageOpen, setTriageOpen] = React.useState(false);
  const [triageRun, setTriageRun] = React.useState<ConversationTriageRun | null>(null);
  const [triageItems, setTriageItems] = React.useState<ConversationTriageItem[]>([]);
  const [triageSelected, setTriageSelected] = React.useState<Set<number>>(new Set());
  const [triageBusy, setTriageBusy] = React.useState(false);
  const [operationsOpen, setOperationsOpen] = React.useState(false);
  const [aiPlanOpen, setAiPlanOpen] = React.useState(false);
  const [previewOpen, setPreviewOpen] = React.useState(false);
  const [previewRequest, setPreviewRequest] = React.useState<OperationRequest | null>(null);
  const [watchOpId, setWatchOpId] = React.useState<number | null>(null);
  const [compareOpen, setCompareOpen] = React.useState(false);
  const [branches, setBranches] = React.useState<Conversation[]>([]);
  const [promoteOpen, setPromoteOpen] = React.useState(false);
  const [promoteDraft, setPromoteDraft] = React.useState<ConversationTaskDraft | null>(null);
  const [promoteBusy, setPromoteBusy] = React.useState(false);
  const [prefillByConv, setPrefillByConv] = React.useState<Record<number, string>>({});
  const [savedViews, setSavedViews] = React.useState<
    { name: string; view: ConversationView; agent: string | null; query: string }[]
  >([]);
  const sinceRef = React.useRef(new Date().toISOString());
  const convsRef = React.useRef<Conversation[]>([]);
  convsRef.current = convs;

  React.useEffect(() => {
    if (getLocalStorageValue(RAIL_COLLAPSED_KEY) === "1") setRailCollapsed(true);
    const raw = getLocalStorageValue("safeguard.chat.saved-views");
    if (raw) {
      try {
        const parsed = JSON.parse(raw);
        if (Array.isArray(parsed)) setSavedViews(parsed);
      } catch {
        /* ignore malformed saved views */
      }
    }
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

  const buildFilter = React.useCallback((): Record<string, unknown> => {
    const f: Record<string, unknown> = { view: view === "continue" ? "active" : view };
    if (query.trim()) f.q = query.trim();
    if (agentFilter) f.agent = agentFilter;
    return f;
  }, [view, query, agentFilter]);

  const conversationListSeq = React.useRef(0);
  const loadConvs = React.useCallback(
    async (reset = true) => {
      const seq = ++conversationListSeq.current;
      try {
        if (view === "continue") {
          const [items, countsPage] = await Promise.all([
            api.conversationResumeQueue(),
            api.conversationsPage({ view: "active", limit: 1 }),
          ]);
          if (seq !== conversationListSeq.current) return;
          setResumeItems(items);
          dispatch({ type: "list/loaded", items: items.map((i) => i.conversation) });
          dispatch({
            type: "listMetaChanged",
            counts: countsPage.counts,
            total: countsPage.total,
            nextCursor: "",
          });
          dispatch({ type: "list/loadFinished" });
          return;
        }
        const page = await api.conversationsPage({
          q: query.trim() || undefined,
          agent: agentFilter ?? undefined,
          view,
          limit: 50,
          cursor: reset ? undefined : nextCursor || undefined,
        });
        if (seq !== conversationListSeq.current) return;
        if (reset) {
          dispatch({ type: "list/loaded", items: page.items });
          dispatch({
            type: "listMetaChanged",
            nextCursor: page.next_cursor,
            counts: page.counts,
            total: page.total,
          });
          sinceRef.current = new Date().toISOString();
          if (view === "active" && !query.trim() && !agentFilter) cachedConversations = page.items;
        } else {
          dispatch({ type: "listAppended", items: page.items, nextCursor: page.next_cursor });
        }
        dispatch({ type: "list/loadFinished" });
      } catch {
        if (seq === conversationListSeq.current) dispatch({ type: "list/loadFinished" });
      }
    },
    [view, query, agentFilter, nextCursor],
  );
  const loadConvsRef = React.useRef(loadConvs);
  loadConvsRef.current = loadConvs;

  const loadResume = React.useCallback(async () => {
    setResumeLoading(true);
    try {
      setResumeItems(await api.conversationResumeQueue());
    } catch {
      /* transient */
    } finally {
      setResumeLoading(false);
    }
  }, []);

  // biome-ignore lint/correctness/useExhaustiveDependencies: initial mount only; filter changes reload via the effect below.
  React.useEffect(() => {
    const token = syncChatCacheToken();
    if (cachedCatalog) {
      dispatch({ type: "catalogChanged", patch: cachedCatalog });
    }
    if (cachedConversations && view === "active" && !query.trim() && !agentFilter) {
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

  // Reload the first page whenever the view, agent filter or debounced query changes.
  // biome-ignore lint/correctness/useExhaustiveDependencies: loadConvsRef reads the latest filter state.
  React.useEffect(() => {
    const delay = query.trim() ? 250 : 0;
    const timer = setTimeout(() => {
      setSelectionFilter(null);
      void loadConvsRef.current(true);
    }, delay);
    return () => clearTimeout(timer);
  }, [view, agentFilter, query]);

  React.useEffect(() => {
    if (view === "continue") void loadResume();
  }, [view, loadResume]);

  React.useEffect(() => {
    if (!deepSearchOpen || !query.trim()) return;
    const timer = setTimeout(() => {
      setSearchLoading(true);
      api
        .conversationSearch({ q: query.trim(), agent: agentFilter ?? undefined, limit: 20 })
        .then((r) => setSearchHits(r.items))
        .catch(() => setSearchHits([]))
        .finally(() => setSearchLoading(false));
    }, 250);
    return () => clearTimeout(timer);
  }, [deepSearchOpen, query, agentFilter]);

  const runningConversationCount = React.useMemo(() => convs.filter((c) => c.running).length, [convs]);
  const runningCountRef = React.useRef(0);
  runningCountRef.current = runningConversationCount;

  // Delta poll: only changed rows plus the running-id set, never the full list.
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
      try {
        const [changes, runningIds] = await Promise.all([
          api.conversationChanges(sinceRef.current),
          api.conversationRunning(),
        ]);
        if (disposed) return;
        if (changes.server_time) sinceRef.current = changes.server_time;
        const runningSet = new Set(runningIds);
        const patched = changes.items.map((c) => ({ ...c, running: runningSet.has(c.id) }));
        dispatch({ type: "listDeltaApplied", items: patched });
        const known = new Set(convsRef.current.map((c) => c.id));
        const shouldRefresh = patched.some(
          (c) =>
            !known.has(c.id) &&
            !c.deleted_at &&
            !c.archived_at &&
            view !== "trash" &&
            view !== "archived" &&
            view !== "continue",
        );
        if (shouldRefresh) void loadConvsRef.current(true);
      } catch {
        /* transient — the next tick retries */
      }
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
  }, [view]);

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
  const filteredConversations = convs;
  const pinnedConversations = React.useMemo(() => convs.filter(conversationIsPinned), [convs]);
  const agentGroups = React.useMemo(
    () =>
      groupByAgent(
        convs.filter((c) => !conversationIsPinned(c)),
        agentByKey,
      ),
    [convs, agentByKey],
  );
  const chatAgents = React.useMemo(() => agents.filter((a) => !a.builtin || a.role === "assistant"), [agents]);
  const agentFilterOptions = React.useMemo(() => {
    const map = new Map<string, number>();
    if (counts?.by_agent) {
      for (const [key, n] of Object.entries(counts.by_agent)) map.set(key, n);
    } else {
      for (const conversation of convs) {
        map.set(conversation.agent_key, (map.get(conversation.agent_key) ?? 0) + 1);
      }
    }
    const keys = new Set([...chatAgents.map((agent) => agent.key), ...map.keys()]);
    if (agentFilter !== null) keys.add(agentFilter);
    return [...keys]
      .map((key) => ({ key, name: agentByKey.get(key)?.name || key, count: map.get(key) ?? 0 }))
      .sort((a, b) => a.name.localeCompare(b.name, intlLocale));
  }, [convs, chatAgents, agentByKey, agentFilter, counts]);
  const conversationCountLabel = counts
    ? t("{count} total", { count: counts.all })
    : t("{count} total", { count: convs.length });

  function changeAgentFilter(key: string | null) {
    dispatch({ type: "agentFilterChanged", agentFilter: key });
    if (selectedId !== null && nextSelectedIdForAgentFilter(selectedId, convs, key) === null) {
      selectConversation(null);
    }
  }

  const selectedConversationCount = selectionFilter ? selectionFilter.matched : selectedConversationIds.size;
  const allConversationsSelected =
    filteredConversations.length > 0 && selectedConversationIds.size === filteredConversations.length;
  const someConversationsSelected = selectedConversationIds.size > 0 && !allConversationsSelected;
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

  const onOperationDone = React.useCallback((op: Operation) => {
    showOperationToast(op, () => void loadConvsRef.current(true));
    setWatchOpId(null);
    void loadConvsRef.current(true);
  }, []);
  useOperationWatcher(watchOpId, onOperationDone);

  const runConversationOpNow = React.useCallback(
    async (action: string, scope: OperationRequest["scope"], params?: Record<string, unknown>) => {
      try {
        const key =
          typeof crypto !== "undefined" && "randomUUID" in crypto
            ? crypto.randomUUID()
            : `${Date.now()}-${Math.random().toString(36).slice(2)}`;
        const op = await api.createOperation({
          entity: "conversations",
          action,
          scope,
          params,
          idempotency_key: key,
        });
        setWatchOpId(op.id);
      } catch (e) {
        toast.error(t("Operation failed: {error}", { error: (e as Error).message }));
      }
    },
    [],
  );

  const archiveConversation = React.useCallback(
    (c: Conversation) => {
      void runConversationOpNow(c.archived_at ? "unarchive" : "archive", { mode: "ids", ids: [String(c.id)] });
    },
    [runConversationOpNow],
  );
  const trashConversation = React.useCallback(
    (c: Conversation) => {
      if (selectedId === c.id) selectConversation(null);
      void runConversationOpNow("trash", { mode: "ids", ids: [String(c.id)] });
    },
    [runConversationOpNow, selectedId, selectConversation],
  );
  const restoreConversation = React.useCallback(
    (c: Conversation) => {
      void runConversationOpNow("restore", { mode: "ids", ids: [String(c.id)] });
    },
    [runConversationOpNow],
  );
  const purgeConversation = React.useCallback(
    (c: Conversation) => {
      if (selectedId === c.id) selectConversation(null);
      void runConversationOpNow("purge", { mode: "ids", ids: [String(c.id)] });
    },
    [runConversationOpNow, selectedId, selectConversation],
  );
  const snoozeConversation = React.useCallback(async (c: Conversation) => {
    try {
      await api.snoozeConversation(c.id, 24);
      toast.success(t("Snoozed for 1 day"));
      void loadConvsRef.current(true);
    } catch (e) {
      toast.error(t("Snooze failed: {error}", { error: (e as Error).message }));
    }
  }, []);
  const exportConversation = React.useCallback((c: Conversation) => {
    void api
      .downloadConversation(c.id, "md")
      .catch((e) => toast.error(t("Download failed: {error}", { error: (e as Error).message })));
  }, []);

  const bulkAction = React.useCallback(
    (action: string) => {
      const scope: OperationRequest["scope"] = selectionFilter
        ? { mode: "filter", filter: buildFilter() }
        : { mode: "ids", ids: [...selectedConversationIds].map(String) };
      if (scope.mode === "ids" && (scope.ids?.length ?? 0) === 0) {
        toast.error(t("Select at least one conversation"));
        return;
      }
      setPreviewRequest({ entity: "conversations", action, scope });
      setPreviewOpen(true);
    },
    [selectionFilter, buildFilter, selectedConversationIds],
  );

  const selectAllMatching = React.useCallback(async () => {
    try {
      const r = await api.resolveSelection({ entity: "conversations", filter: buildFilter() });
      setSelectionFilter({ matched: r.total });
    } catch (e) {
      toast.error(t("Could not resolve selection: {error}", { error: (e as Error).message }));
    }
  }, [buildFilter]);

  const togglePinned = React.useCallback(async (conversation: Conversation) => {
    const pinned = conversationIsPinned(conversation);
    try {
      await api.pinConversation(conversation.id, !pinned);
      void loadConvsRef.current(true);
    } catch (e) {
      const error = (e as Error).message;
      toast.error(pinned ? t("Failed to unpin: {error}", { error }) : t("Failed to pin: {error}", { error }));
    }
  }, []);

  const startRename = React.useCallback((c: Conversation) => {
    dispatch({ type: "renameChanged", patch: { id: c.id, text: c.title || "" } });
  }, []);
  const setRenameText = React.useCallback((text: string) => dispatch({ type: "renameChanged", patch: { text } }), []);
  const commitRename = React.useCallback(async (id: number, value: string) => {
    const title = value.trim();
    dispatch({ type: "renameChanged", patch: { id: null } });
    if (!title) return;
    try {
      await api.renameConversation(id, title);
      void loadConvsRef.current(true);
    } catch (e) {
      toast.error(t("Rename failed: {error}", { error: (e as Error).message }));
    }
  }, []);
  const cancelRename = React.useCallback(() => dispatch({ type: "renameChanged", patch: { id: null } }), []);

  const del = React.useCallback(
    async (id: number) => {
      try {
        await api.deleteConversation(id);
        cachedHistoryByConv.delete(id);
        setSelectedId((current) => (current === id ? null : current));
        dispatch({ type: "conversationDeleted", id });
        void loadConvsRef.current(true);
      } catch (e) {
        toast.error(t("Delete failed: {error}", { error: (e as Error).message }));
      }
    },
    [setSelectedId],
  );

  // ---- Triage (Tidy up) ----
  const openTriage = React.useCallback(async () => {
    setTriageOpen(true);
    setTriageRun(null);
    setTriageItems([]);
    setTriageSelected(new Set());
    try {
      const run = await api.triagePropose({ filter: buildFilter(), max_items: 100 });
      setTriageRun(run);
    } catch (e) {
      toast.error(t("Triage failed to start: {error}", { error: (e as Error).message }));
    }
  }, [buildFilter]);

  const triageRunId = triageRun?.id ?? null;
  const triageRunStatus = triageRun?.status ?? "";
  React.useEffect(() => {
    if (!triageOpen || !triageRunId || triageRunStatus !== "running") return;
    let live = true;
    let timer: ReturnType<typeof setTimeout> | undefined;
    const tick = async () => {
      try {
        const r = await api.triageGet(triageRunId);
        if (!live) return;
        setTriageRun(r.run);
        setTriageItems(r.items);
        if (r.run.status === "running") timer = setTimeout(() => void tick(), 2000);
      } catch {
        if (live) timer = setTimeout(() => void tick(), 3000);
      }
    };
    void tick();
    return () => {
      live = false;
      if (timer) clearTimeout(timer);
    };
  }, [triageOpen, triageRunId, triageRunStatus]);

  async function applyTriage(applyAll: boolean) {
    if (!triageRun || triageBusy) return;
    setTriageBusy(true);
    try {
      const r = await api.triageApply(triageRun.id, applyAll ? { apply_all: true } : { item_ids: [...triageSelected] });
      toast.success(t("Applied {count} proposals", { count: r.applied }));
      const refreshed = await api.triageGet(triageRun.id);
      setTriageRun(refreshed.run);
      setTriageItems(refreshed.items);
      setTriageSelected(new Set());
      void loadConvsRef.current(true);
    } catch (e) {
      toast.error(t("Apply failed: {error}", { error: (e as Error).message }));
    } finally {
      setTriageBusy(false);
    }
  }

  // ---- Resume queue ----
  const resumeItem = React.useCallback(
    (item: ConversationResumeItem) => {
      selectConversation(item.conversation.id);
      if (item.recap?.suggested_prompt) {
        setPrefillByConv((prev) => ({ ...prev, [item.conversation.id]: item.recap!.suggested_prompt }));
      }
    },
    [selectConversation],
  );
  const recapItem = React.useCallback(async (item: ConversationResumeItem) => {
    try {
      const recap = await api.conversationRecap(item.conversation.id, true);
      setResumeItems((prev) => prev.map((x) => (x.conversation.id === item.conversation.id ? { ...x, recap } : x)));
    } catch (e) {
      toast.error(t("Recap failed: {error}", { error: (e as Error).message }));
    }
  }, []);
  const snoozeResume = React.useCallback(async (item: ConversationResumeItem) => {
    try {
      await api.snoozeConversation(item.conversation.id, 24);
      setResumeItems((prev) => prev.filter((x) => x.conversation.id !== item.conversation.id));
    } catch (e) {
      toast.error(t("Snooze failed: {error}", { error: (e as Error).message }));
    }
  }, []);
  const archiveResume = React.useCallback(
    (item: ConversationResumeItem) => {
      setResumeItems((prev) => prev.filter((x) => x.conversation.id !== item.conversation.id));
      void runConversationOpNow("archive", { mode: "ids", ids: [String(item.conversation.id)] });
    },
    [runConversationOpNow],
  );

  // ---- Deep search / Ask ----
  const toggleDeepSearch = React.useCallback(() => {
    const next = !deepSearchOpen;
    setDeepSearchOpen(next);
    if (next && query.trim()) {
      setSearchLoading(true);
      api
        .conversationSearch({ q: query.trim(), agent: agentFilter ?? undefined, limit: 20 })
        .then((r) => setSearchHits(r.items))
        .catch(() => setSearchHits([]))
        .finally(() => setSearchLoading(false));
    }
  }, [deepSearchOpen, query, agentFilter]);

  const askQuestion = React.useCallback(async () => {
    if (!query.trim() || askLoading) return;
    setAskLoading(true);
    try {
      const r = await api.askConversations({ question: query.trim(), agent: agentFilter ?? undefined, limit: 8 });
      setAskResult({ answer: r.answer, citations: r.citations });
    } catch (e) {
      toast.error(t("Ask failed: {error}", { error: (e as Error).message }));
    } finally {
      setAskLoading(false);
    }
  }, [query, agentFilter, askLoading]);

  const saveCurrentView = React.useCallback(() => {
    const name = window.prompt(t("Name this view"));
    if (!name || !name.trim()) return;
    const entry = { name: name.trim(), view, agent: agentFilter, query };
    setSavedViews((prev) => {
      const next = [...prev.filter((v) => v.name !== entry.name), entry];
      setLocalStorageValue("safeguard.chat.saved-views", JSON.stringify(next));
      return next;
    });
  }, [view, agentFilter, query]);

  const applySavedView = React.useCallback(
    (sv: { name: string; view: ConversationView; agent: string | null; query: string }) => {
      dispatch({ type: "viewChanged", view: sv.view });
      dispatch({ type: "agentFilterChanged", agentFilter: sv.agent });
      dispatch({ type: "queryChanged", query: sv.query });
      setSelectionFilter(null);
    },
    [],
  );

  const deleteSavedView = React.useCallback((name: string) => {
    setSavedViews((prev) => {
      const next = prev.filter((v) => v.name !== name);
      setLocalStorageValue("safeguard.chat.saved-views", JSON.stringify(next));
      return next;
    });
  }, []);

  // Keyboard flow: / focuses search, j/k moves through conversations, x toggles
  // selection, Esc clears it. Ignored while typing in a field.
  React.useEffect(() => {
    const onKey = (event: KeyboardEvent) => {
      const target = event.target as HTMLElement | null;
      if (
        target &&
        (target.tagName === "INPUT" ||
          target.tagName === "TEXTAREA" ||
          target.tagName === "SELECT" ||
          target.isContentEditable)
      ) {
        return;
      }
      if (event.metaKey || event.ctrlKey || event.altKey) return;
      if (event.key === "/") {
        event.preventDefault();
        const input = document.querySelector<HTMLInputElement>('input[aria-label="Search conversations"]');
        input?.focus();
        return;
      }
      if (event.key === "Escape") {
        if (selectionFilter) setSelectionFilter(null);
        if (selectionMode) dispatch({ type: "selectionModeExited" });
        return;
      }
      if (event.key === "j" || event.key === "k") {
        if (convs.length === 0) return;
        event.preventDefault();
        const idx = convs.findIndex((c) => c.id === selectedId);
        const nextIdx = event.key === "j" ? Math.min(convs.length - 1, idx + 1) : Math.max(0, idx - 1);
        if (idx === -1) selectConversation(convs[0].id);
        else if (nextIdx !== idx) selectConversation(convs[nextIdx].id);
        return;
      }
      if (event.key === "x" && selectedId !== null) {
        event.preventDefault();
        if (!selectionMode) dispatch({ type: "selectionModeEntered" });
        dispatch({
          type: "conversationCheckedChanged",
          id: selectedId,
          checked: !selectedConversationIds.has(selectedId),
        });
      }
    };
    window.addEventListener("keydown", onKey);
    return () => window.removeEventListener("keydown", onKey);
  }, [convs, selectedId, selectionMode, selectionFilter, selectedConversationIds, selectConversation]);

  // ---- Branches / Promote ----
  const openCompare = React.useCallback(async () => {
    if (!selectedId) return;
    try {
      const r = await api.conversationBranches(selectedId);
      setBranches(r.items);
      setCompareOpen(true);
    } catch (e) {
      toast.error(t("Could not load branches: {error}", { error: (e as Error).message }));
    }
  }, [selectedId]);

  const openPromote = React.useCallback(async () => {
    if (!selectedId) return;
    try {
      const r = await api.conversationTaskDraft(selectedId);
      setPromoteDraft(r.draft);
      setPromoteOpen(true);
    } catch (e) {
      toast.error(t("Could not draft a task: {error}", { error: (e as Error).message }));
    }
  }, [selectedId]);

  async function createTaskFromDraft() {
    if (!promoteDraft || !selectedId || promoteBusy) return;
    setPromoteBusy(true);
    try {
      const task = await api.createTask({
        name: promoteDraft.name,
        description: promoteDraft.description,
        goal: promoteDraft.goal,
        companyIds: promoteDraft.company_ids,
        sourceConversationId: selectedId,
      });
      toast.success(t("Created task #{id}", { id: task.id }));
      setPromoteOpen(false);
      void loadConvsRef.current(true);
    } catch (e) {
      toast.error(t("Create task failed: {error}", { error: (e as Error).message }));
    } finally {
      setPromoteBusy(false);
    }
  }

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
    visibleConversationCount: convs.length,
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
    view,
    query,
    counts,
    nextCursor,
    selectionFilter,
    deepSearchOpen,
    searchHits,
    searchLoading,
    askResult,
    askLoading,
    resumeItems,
    resumeLoading,
    onNewConversation: () => selectConversation(null),
    onChangeAgentFilter: changeAgentFilter,
    onChangeView: (next: ConversationView) => {
      setSelectionFilter(null);
      dispatch({ type: "viewChanged", view: next });
    },
    onChangeQuery: (next: string) => dispatch({ type: "queryChanged", query: next }),
    onToggleAllConversations: toggleAllConversations,
    onEnterSelectionMode: () => dispatch({ type: "selectionModeEntered" }),
    onExitSelectionMode: () => {
      setSelectionFilter(null);
      dispatch({ type: "selectionModeExited" });
    },
    onSelectConversation: selectConversation,
    onStartRename: startRename,
    onRenameText: setRenameText,
    onCommitRename: commitRename,
    onCancelRename: cancelRename,
    onTogglePinned: togglePinned,
    onArchive: archiveConversation,
    onTrash: trashConversation,
    onRestore: restoreConversation,
    onPurge: purgeConversation,
    onSnooze: snoozeConversation,
    onExport: exportConversation,
    onDelete: del,
    onToggleSelectedForDelete: toggleConversationSelected,
    onToggleAgentCollapsed: toggleAgentCollapsed,
    onShowMore: () => void loadConvsRef.current(false),
    onBulkAction: bulkAction,
    onOpenTriage: () => void openTriage(),
    onOpenOperations: () => setOperationsOpen(true),
    onOpenAiPlan: () => setAiPlanOpen(true),
    onSelectAllMatching: () => void selectAllMatching(),
    onClearSelection: () => {
      setSelectionFilter(null);
      dispatch({ type: "selection/cleared" });
    },
    onToggleDeepSearch: toggleDeepSearch,
    onAskQuestion: () => void askQuestion(),
    onResume: resumeItem,
    onRecap: (item: ConversationResumeItem) => void recapItem(item),
    onSnoozeResume: (item: ConversationResumeItem) => void snoozeResume(item),
    onArchiveResume: archiveResume,
    savedViews,
    onSaveView: saveCurrentView,
    onApplySavedView: applySavedView,
    onDeleteSavedView: deleteSavedView,
  };

  const waitingForSelection = selectedId !== null && !convsLoaded;
  let workspace: React.ReactNode;
  if (selected) {
    workspace = (
      <ChatView
        key={selected.id}
        conv={selected}
        agents={agents}
        profiles={profiles}
        initial={pendingByConv[selected.id]}
        prefill={prefillByConv[selected.id]}
        headerLeft={headerLeft}
        headerQuickNew={headerQuickNew}
        onTitleMaybeChanged={() => void loadConvsRef.current(true)}
        onConvUpdated={() => void loadConvsRef.current(true)}
        onOpenCompare={() => void openCompare()}
        onOpenPromote={() => void openPromote()}
        onPrefillConsumed={() =>
          setPrefillByConv((prev) => {
            if (!(selected.id in prev)) return prev;
            const next = { ...prev };
            delete next[selected.id];
            return next;
          })
        }
        onConversationStarted={(nextConv) => {
          dispatch({ type: "conversationStarted", conversation: nextConv });
          selectConversation(nextConv.id);
          void loadConvsRef.current(true);
        }}
      />
    );
  } else if (waitingForSelection || sourceRequested) {
    workspace = (
      <div className="flex min-h-0 flex-1 flex-col">
        <div className="flex h-12 shrink-0 items-center justify-between gap-2 border-b px-3 sm:px-4">
          <div className="flex items-center gap-2">
            {headerLeft}
            <Bot className="size-4 shrink-0 text-muted-foreground" />
            <span className="truncate font-medium text-sm">{t("Conversations")}</span>
          </div>
          {headerQuickNew}
        </div>
        {waitingForSelection ? (
          <div className="min-h-0 flex-1 overflow-auto">
            <ChatTranscriptSkeleton />
          </div>
        ) : (
          <div role="status" className="p-6 text-muted-foreground text-sm">
            {convsLoaded ? t("The conversation has been deleted") : t("Loading the conversation…")}
          </div>
        )}
      </div>
    );
  } else {
    workspace = (
      <DraftChat
        agents={chatAgents}
        profiles={profiles}
        defaultAgentKey={agentFilter}
        headerLeft={headerLeft}
        onStarted={(c, pending) => {
          dispatch({ type: "conversationStarted", conversation: c, pending });
          setSelectedId(c.id);
          void loadConvsRef.current(true);
        }}
      />
    );
  }

  return (
    <div
      data-content-padding="false"
      data-viewport-lock="true"
      className="flex min-h-0 min-w-0 flex-1 flex-col overflow-hidden"
    >
      <div className="flex min-h-0 min-w-0 flex-1 overflow-hidden bg-card">
        {!railCollapsed && (
          <aside
            aria-label={t("Conversations")}
            className="hidden min-h-0 w-64 shrink-0 flex-col border-border/80 border-r bg-[var(--surface-sunken)]/45 lg:flex xl:w-72"
          >
            <ConversationRail {...railProps} />
          </aside>
        )}
        <div className="flex min-h-0 min-w-0 flex-1 flex-col overflow-hidden">{workspace}</div>
      </div>

      <Sheet open={mobileDrawerOpen} onOpenChange={setMobileDrawerOpen}>
        <SheetContent
          side="left"
          showCloseButton={false}
          className="w-[min(20rem,88vw)] max-w-none gap-0 bg-card p-0 sm:max-w-none"
        >
          <SheetHeader className="sr-only">
            <SheetTitle>{t("Conversations")}</SheetTitle>
            <SheetDescription>{t("Open conversations")}</SheetDescription>
          </SheetHeader>
          <ConversationRail {...railProps} inDrawer onCloseDrawer={() => setMobileDrawerOpen(false)} />
        </SheetContent>
      </Sheet>

      <BatchPreviewDialog
        open={previewOpen}
        onOpenChange={setPreviewOpen}
        request={previewRequest}
        onCreated={(op) => {
          setWatchOpId(op.id);
          setSelectionFilter(null);
          dispatch({ type: "selection/cleared" });
          dispatch({ type: "selectionModeExited" });
        }}
      />
      <OperationsDrawer
        open={operationsOpen}
        onOpenChange={setOperationsOpen}
        onChanged={() => void loadConvsRef.current(true)}
      />
      <AiPlanDialog
        open={aiPlanOpen}
        onOpenChange={setAiPlanOpen}
        context={{ page: "chat", view, agent: agentFilter }}
        onCreated={(op) => {
          setWatchOpId(op.id);
          setSelectionFilter(null);
          dispatch({ type: "selection/cleared" });
        }}
      />

      <Sheet open={triageOpen} onOpenChange={setTriageOpen}>
        <SheetContent side="right" className="flex w-[min(34rem,100vw)] flex-col gap-0 p-0 sm:max-w-none">
          <SheetHeader className="border-b px-4 py-3">
            <SheetTitle className="flex items-center gap-2">
              <SparklesIcon className="size-4 text-primary" /> {t("Tidy up with AI")}
            </SheetTitle>
            <SheetDescription>
              {t("AI proposes reversible archive, rename, pin and tag actions. Nothing changes until you apply.")}
            </SheetDescription>
          </SheetHeader>
          <div className="min-h-0 flex-1 overflow-y-auto p-3">
            {!triageRun && (
              <div className="flex items-center gap-2 py-6 text-muted-foreground text-sm">
                <Spinner /> {t("Reviewing conversations…")}
              </div>
            )}
            {triageRun && (
              <div className="mb-3 flex flex-wrap items-center gap-2 text-xs">
                <OperationStatusBadge
                  status={
                    triageRun.status === "running"
                      ? "running"
                      : triageRun.status === "completed"
                        ? "completed"
                        : "failed"
                  }
                />
                <span className="text-muted-foreground tabular-nums">
                  {t("{processed}/{total} reviewed", { processed: triageRun.processed, total: triageRun.total })}
                </span>
                {triageRun.error && <span className="text-destructive">{triageRun.error}</span>}
              </div>
            )}
            {triageRun?.status === "completed" && triageItems.length === 0 && (
              <p className="py-6 text-center text-muted-foreground text-sm">{t("No cleanup proposals.")}</p>
            )}
            <div className="space-y-1.5">
              {triageItems.map((it) => {
                const conv = convs.find((c) => c.id === it.conversation_id);
                const checked = triageSelected.has(it.id);
                return (
                  <div
                    key={it.id}
                    className={cn(
                      "flex items-start gap-2 rounded-md border p-2 text-xs",
                      it.applied_at && "opacity-60",
                    )}
                  >
                    <Checkbox
                      checked={checked}
                      disabled={Boolean(it.applied_at)}
                      onCheckedChange={(v) => {
                        setTriageSelected((prev) => {
                          const next = new Set(prev);
                          if (v === true) next.add(it.id);
                          else next.delete(it.id);
                          return next;
                        });
                      }}
                    />
                    <div className="min-w-0 flex-1">
                      <div className="flex flex-wrap items-center gap-1.5">
                        <Badge variant="secondary" className="text-[10px]">
                          {it.action}
                        </Badge>
                        <span className="truncate font-medium">
                          {conv?.title || t("Conversation #{id}", { id: it.conversation_id })}
                        </span>
                        <span className="text-muted-foreground">{it.confidence}</span>
                        {it.applied_at && (
                          <Badge variant="outline" className="text-[9px]">
                            {t("Applied")}
                          </Badge>
                        )}
                      </div>
                      {it.payload?.title && <p className="mt-0.5 text-foreground/80">→ {it.payload.title}</p>}
                      {it.payload?.tags && it.payload.tags.length > 0 && (
                        <p className="mt-0.5 text-foreground/80">→ {it.payload.tags.join(", ")}</p>
                      )}
                      {it.reason && <p className="mt-0.5 text-muted-foreground">{it.reason}</p>}
                    </div>
                  </div>
                );
              })}
            </div>
          </div>
          <div className="flex flex-wrap items-center gap-2 border-t p-3">
            <Button
              size="sm"
              variant="outline"
              disabled={triageBusy || triageSelected.size === 0}
              onClick={() => void applyTriage(false)}
            >
              {t("Apply selected ({count})", { count: triageSelected.size })}
            </Button>
            <Button
              size="sm"
              disabled={triageBusy || triageRun?.status !== "completed" || triageItems.length === 0}
              onClick={() => void applyTriage(true)}
            >
              {t("Apply all")}
            </Button>
            <Button size="sm" variant="ghost" className="ml-auto" onClick={() => setTriageOpen(false)}>
              {t("Close")}
            </Button>
          </div>
        </SheetContent>
      </Sheet>

      <Dialog open={compareOpen} onOpenChange={setCompareOpen}>
        <DialogContent className="max-h-[85vh] w-[min(40rem,calc(100vw-1.5rem))] overflow-y-auto">
          <DialogHeader>
            <DialogTitle className="flex items-center gap-2">
              <GitBranchIcon className="size-4" /> {t("Compare branches")}
            </DialogTitle>
            <DialogDescription>
              {t("Branches share the same root conversation. Open one to continue that line of investigation.")}
            </DialogDescription>
          </DialogHeader>
          <div className="space-y-1.5">
            {branches.length === 0 && <p className="text-muted-foreground text-sm">{t("No branches yet.")}</p>}
            {branches.map((b) => (
              <button
                key={b.id}
                type="button"
                onClick={() => {
                  selectConversation(b.id);
                  setCompareOpen(false);
                }}
                className={cn(
                  "block w-full rounded-md border px-3 py-2 text-left text-xs hover:bg-muted/60",
                  b.id === selectedId && "border-primary/50 bg-primary/5",
                )}
              >
                <div className="flex flex-wrap items-center gap-1.5">
                  <span className="truncate font-medium">{b.title || t("New conversation")}</span>
                  {b.branch_label && (
                    <Badge variant="outline" className="text-[9px]">
                      {b.branch_label}
                    </Badge>
                  )}
                  {b.outcome && (
                    <Badge variant="secondary" className="text-[9px]">
                      {outcomeLabel(b.outcome)}
                    </Badge>
                  )}
                  <span className="ml-auto text-muted-foreground">#{b.id}</span>
                </div>
                <p className="mt-0.5 line-clamp-2 text-muted-foreground">
                  {b.last_message_preview || t("No messages yet.")}
                </p>
                <div className="mt-0.5 flex items-center gap-2 text-muted-foreground">
                  <span>{formatRelTime(b.last_activity_at ?? b.updated_at)}</span>
                  {formatCostMicros(b.cost_micros) && <span>{formatCostMicros(b.cost_micros)}</span>}
                </div>
              </button>
            ))}
          </div>
        </DialogContent>
      </Dialog>

      <Dialog open={promoteOpen} onOpenChange={setPromoteOpen}>
        <DialogContent className="max-h-[88vh] w-[min(40rem,calc(100vw-1.5rem))] overflow-y-auto">
          <DialogHeader>
            <DialogTitle className="flex items-center gap-2">
              <SparklesIcon className="size-4 text-primary" /> {t("Create task from chat")}
            </DialogTitle>
            <DialogDescription>
              {t("Review the AI-drafted task before creating it. The conversation will be linked as provenance.")}
            </DialogDescription>
          </DialogHeader>
          {promoteDraft && (
            <div className="space-y-2 text-sm">
              <div className="block space-y-1">
                <span className="text-muted-foreground text-xs">{t("Name")}</span>
                <Input
                  value={promoteDraft.name}
                  onChange={(e) => setPromoteDraft({ ...promoteDraft, name: e.target.value })}
                />
              </div>
              <div className="block space-y-1">
                <span className="text-muted-foreground text-xs">{t("Description")}</span>
                <Textarea
                  rows={3}
                  value={promoteDraft.description}
                  onChange={(e) => setPromoteDraft({ ...promoteDraft, description: e.target.value })}
                />
              </div>
              <div className="block space-y-1">
                <span className="text-muted-foreground text-xs">{t("Goal")}</span>
                <Textarea
                  rows={2}
                  value={promoteDraft.goal}
                  onChange={(e) => setPromoteDraft({ ...promoteDraft, goal: e.target.value })}
                />
              </div>
              {promoteDraft.scope_hints?.length > 0 && (
                <div>
                  <div className="mb-1 text-muted-foreground text-xs">{t("Scope hints")}</div>
                  <div className="flex flex-wrap gap-1">
                    {promoteDraft.scope_hints.map((hint) => (
                      <Badge key={hint} variant="secondary" className="font-mono text-[10px]">
                        {hint}
                      </Badge>
                    ))}
                  </div>
                </div>
              )}
              {promoteDraft.notes && <p className="text-muted-foreground text-xs">{promoteDraft.notes}</p>}
            </div>
          )}
          <DialogFooter>
            <Button variant="outline" onClick={() => setPromoteOpen(false)} disabled={promoteBusy}>
              {t("Cancel")}
            </Button>
            <Button onClick={() => void createTaskFromDraft()} disabled={promoteBusy || !promoteDraft}>
              {promoteBusy ? <Spinner /> : null}
              {t("Create task")}
            </Button>
          </DialogFooter>
        </DialogContent>
      </Dialog>
    </div>
  );
}
