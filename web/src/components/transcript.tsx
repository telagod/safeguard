"use client";

import * as React from "react";

import Link from "next/link";

import {
  ChevronDown,
  ChevronRight,
  CrosshairIcon,
  Flag,
  MessageSquare,
  PaperclipIcon,
  RotateCcwIcon,
  ShieldAlertIcon,
  Terminal,
  UserIcon,
  Wrench,
} from "lucide-react";
import { toast } from "sonner";

import {
  type InterceptDecision,
  initialInterceptCardState,
  interceptCardReducer,
} from "@/components/_state/intercept-card.reducer";
import { ApprovalDetail } from "@/components/approval-records";
import { ApprovalSummary, approvalMessage, approvedAction } from "@/components/approval-summary";
import { Markdown } from "@/components/markdown";
import { Badge } from "@/components/ui/badge";
import { Button } from "@/components/ui/button";
import { Collapsible, CollapsibleContent, CollapsibleTrigger } from "@/components/ui/collapsible";
import { intlLocale, t } from "@/i18n";
import { api } from "@/lib/api";
import { isCurrentRequest } from "@/lib/approval-state";
import { reportsBashExit127, reportsCurlCAError } from "@/lib/bash-exit-status";
import { selectedMentions } from "@/lib/chat-mentions";
import { formatBytes } from "@/lib/format";
import { setVisibleInterval } from "@/lib/polling";
import { snapshotReader } from "@/lib/snapshot";
import type { Activity, InterceptDetail } from "@/lib/types";
import { mentionHref } from "@/navigation/sidebar/links";

// ---- per-agent lane color (planner + work#1/#2/#3 …) ---------------------------
const workerColors = ["bg-sky-600", "bg-violet-600", "bg-teal-600", "bg-pink-600", "bg-orange-600"];
function workerColor(name: string): string {
  if (name === "planner") return "bg-amber-600"; // the intent generator, distinct
  if (name === "mainagent") return "bg-primary";
  const m = /#(\d+)/.exec(name);
  const i = m ? (parseInt(m[1], 10) - 1) % workerColors.length : 0;
  return workerColors[Math.max(0, i)];
}

const chip = (worker: string) =>
  `mt-0.5 shrink-0 rounded px-1 text-[9px] font-medium text-white ${workerColor(worker)}`;

// useInView latches true when the ref'd element first comes within `rootMargin` of
// the enclosing scroll viewport. Blocks that always show their full body (user
// bubbles, answers) use it to defer fetching that body until they're about to be
// seen — so opening a long thread doesn't fire a detail request for every off-
// screen step. Observes the ScrollArea viewport (falls back to eager load when
// IntersectionObserver is unavailable, e.g. SSR).
function useInView(rootMargin = "400px", enabled = true): [React.RefObject<HTMLDivElement | null>, boolean] {
  const ref = React.useRef<HTMLDivElement | null>(null);
  const [inView, setInView] = React.useState(false);
  React.useEffect(() => {
    if (!enabled || inView) return; // latch: once seen (or inlined), skip observing
    const el = ref.current;
    if (!el) return;
    if (typeof IntersectionObserver === "undefined") {
      setInView(true);
      return;
    }
    const root = el.closest('[data-slot="scroll-area-viewport"]') as HTMLElement | null;
    const ob = new IntersectionObserver(
      (entries) => {
        if (entries.some((e) => e.isIntersecting)) setInView(true);
      },
      { root, rootMargin },
    );
    ob.observe(el);
    return () => ob.disconnect();
  }, [enabled, inView, rootMargin]);
  return [ref, inView];
}

// A tool group pairs a tool_use with its matching tool_result (by tool_use_id);
// a run of consecutive conversational steps (text/thinking/result) from the same
// agent is one "message".
type Group =
  | { type: "user"; key: number; step: Activity; intent?: boolean }
  | { type: "answer"; key: number; step: Activity }
  | { type: "round"; key: number; label: string }
  | { type: "tool"; key: number; worker: string; use?: Activity; result?: Activity }
  | { type: "msg"; key: number; worker: string; steps: Activity[] }
  | { type: "intercept"; key: number; step: Activity };

function groupSteps(steps: Activity[], chat: boolean): Group[] {
  const out: Group[] = [];
  const byToolId = new Map<string, Extract<Group, { type: "tool" }>>();
  for (const s of steps) {
    // Usage markers and defender handoff metadata have no transcript body.
    if (s.kind === "usage" || s.kind === "native_http_response_id") continue;
    if (s.kind === "round") {
      out.push({ type: "round", key: s.seq, label: s.summary || t("New round") }); // planner round boundary
      continue;
    }
    if (s.kind === "intercept_request") {
      out.push({ type: "intercept", key: s.seq, step: s });
      continue;
    }
    if (s.kind === "user" || s.kind === "intent") {
      // human turn OR the LLM-generated intent leading a worker session — both are
      // right-aligned bubbles; `intent` swaps the avatar to a non-human icon.
      out.push({ type: "user", key: s.seq, step: s, intent: s.kind === "intent" });
      continue;
    }
    // In a chat (main agent) the assistant's text/result IS the answer — render it
    // full (markdown), never collapsed. thinking still folds into a compact block.
    if (s.kind === "result" || (chat && s.kind === "text")) {
      out.push({ type: "answer", key: s.seq, step: s });
      continue;
    }
    if (s.kind === "tool_use") {
      const g: Extract<Group, { type: "tool" }> = { type: "tool", key: s.seq, worker: s.worker, use: s };
      if (s.tool_use_id) byToolId.set(s.tool_use_id, g);
      out.push(g);
      continue;
    }
    if (s.kind === "tool_result") {
      // bind to its tool_use by id (NOT adjacency — tools can run in parallel)
      const g = s.tool_use_id ? byToolId.get(s.tool_use_id) : undefined;
      if (g && !g.result) g.result = s;
      else out.push({ type: "tool", key: s.seq, worker: s.worker, result: s }); // orphan result
      continue;
    }
    const last = out[out.length - 1];
    if (last && last.type === "msg" && last.worker === s.worker) last.steps.push(s);
    else out.push({ type: "msg", key: s.seq, worker: s.worker, steps: [s] });
  }
  return out;
}

function kindLabel(k: string) {
  if (k === "thinking") return t("Thinking");
  if (k === "result") return t("Summary");
  return t("Note");
}

function ActivityTime({ ts }: { ts: string }) {
  const date = new Date(ts);
  if (!ts || Number.isNaN(date.getTime())) return null;
  return (
    <time
      dateTime={date.toISOString()}
      title={date.toLocaleString(intlLocale)}
      className="text-[10px] text-muted-foreground tabular-nums"
      suppressHydrationWarning
    >
      {date.toLocaleString(intlLocale, {
        month: "2-digit",
        day: "2-digit",
        hour: "2-digit",
        minute: "2-digit",
        hour12: false,
      })}
    </time>
  );
}

// toolInputText renders a tool_use input for display. For Bash it pulls the shell
// command out of the raw input JSON ({"command":…,"description":…}) so the UI shows
// the command itself instead of JSON; other tools fall back to the raw text.
function toolInputText(tool: string, raw: string): string {
  if (tool !== "Bash") return raw;
  // full input (expanded detail): parse and pull the command out.
  try {
    const o = JSON.parse(raw);
    if (o && typeof o.command === "string") return o.command;
  } catch {
    // collapsed-row summaries are truncated to ~200 chars by the backend, so the
    // JSON tail is cut off and JSON.parse fails — fall through and extract the
    // "command" field by hand, tolerating the missing closing quote.
  }
  const m = raw.match(/"command"\s*:\s*"((?:\\.|[^"\\])*)/);
  if (m) {
    try {
      // re-wrap the captured body and parse to unescape \n, \", \\, etc.
      return JSON.parse(`"${m[1]}"`);
    } catch {
      // truncated mid-escape — unescape the common sequences best-effort.
      return m[1].replace(/\\(["\\/nrt])/g, (_s, c) => {
        if (c === "n") return "\n";
        if (c === "r") return "\r";
        if (c === "t") return "\t";
        return c;
      });
    }
  }
  return raw;
}

// InterceptCard renders an inline intercept_request approval card. The pending_id
// is extracted from the summary (format: "tool X requests approval (#N)") so buttons are
// offered only after the authoritative review loads.
const InterceptCard = React.memo(function InterceptCard({
  step,
  getDetail,
}: {
  step: Activity;
  getDetail: (seq: number) => Promise<string>;
}) {
  // extract pending_id from summary: "tool Bash requests approval (#42)"
  const pendingId = React.useMemo(() => {
    const m = /\(#(\d+)\)/.exec(step.summary);
    return m ? parseInt(m[1], 10) : null;
  }, [step.summary]);

  const toolName = React.useMemo(() => {
    const m = /tool\s+(\S+)\s+requests/.exec(step.summary);
    return m ? m[1] : step.summary;
  }, [step.summary]);

  const [state, dispatch] = React.useReducer(interceptCardReducer, initialInterceptCardState);
  const { detail, expanded } = state;
  const { pending, decided, statusError, retry } = state.approval;
  const deciding = state.requests.decide.pending;
  // Stable: ApprovalDetail reloads whenever onResolved changes.
  const onResolved = React.useCallback((decision: InterceptDecision) => dispatch({ type: "decided", decision }), []);

  // Load persisted detail JSON + check the real current status from the backend
  // so that a page refresh shows the already-decided state instead of re-offering buttons.
  React.useEffect(() => {
    let live = true;
    getDetail(step.seq)
      .then((raw) => {
        if (!live || !raw) return;
        try {
          dispatch({ type: "detailLoaded", detail: JSON.parse(raw) });
        } catch {
          /* ignore */
        }
      })
      .catch(() => {
        /* ignore */
      });
    return () => {
      live = false;
    };
  }, [step.seq, getDetail]);

  // biome-ignore lint/correctness/useExhaustiveDependencies: Retry explicitly reloads the same approval after a failed request.
  React.useEffect(() => {
    if (!pendingId) return;
    const reader = snapshotReader(
      (signal) => api.interceptGetOne(pendingId, signal),
      ({ value, error, refreshing }) => {
        if (refreshing) return;
        if (error || !value || value.id !== pendingId) {
          dispatch({ type: "approvalLoadFailed", error: error?.message || t("Failed to load approval details") });
          return;
        }
        dispatch({ type: "approvalLoaded", pending: value });
        if (value.status !== "pending") stop();
      },
    );
    const stop = setVisibleInterval(() => reader.refresh(), 5000);
    void reader.refresh();
    return () => {
      stop();
      reader.dispose();
    };
  }, [pendingId, retry]);

  async function decide(reviewed: InterceptDetail, decision: "allowed" | "denied") {
    if (step.inherited || !pendingId || deciding) return;
    dispatch({ type: "request/started", key: "decide" });
    try {
      const current = await api.interceptDetail(pendingId, AbortSignal.timeout(15000));
      if (!isCurrentRequest(reviewed, current)) {
        dispatch({ type: "approvalLoaded", pending: current });
        toast.error(t("Request changed. Review it again."));
        return;
      }
      const result = await api.interceptDecide(pendingId, decision, current.review_revision);
      if (!result.ok) throw new Error(t("Receipt unknown"));
      dispatch({ type: "decided", decision });
      toast.success(approvalMessage(decision === "allowed", Boolean(result.sandbox_egress_note)));
    } catch {
      toast.warning(t("Receipt unknown"));
      dispatch({ type: "approvalLoadFailed", error: t("Receipt unknown") });
    } finally {
      dispatch({ type: "retryRequested" });

      dispatch({ type: "request/finished", key: "decide" });
    }
  }

  const inputStr = detail?.input ? JSON.stringify(detail.input).slice(0, 200) : null;

  const row =
    pending && pending.id === pendingId
      ? { ...pending, status: decided || pending.status, conv_title: "", conv_agent_key: "", rule_name: "" }
      : null;

  function decisionClass() {
    if (decided === "allowed") return "bg-emerald-100 text-emerald-700 dark:bg-emerald-900/40 dark:text-emerald-400";
    if (decided === "timeout") return "bg-zinc-100 text-zinc-600 dark:bg-zinc-800 dark:text-zinc-400";
    return "bg-red-100 text-red-700 dark:bg-red-900/40 dark:text-red-400";
  }
  function decisionLabel() {
    if (decided === "allowed") return t("Allowed");
    if (decided === "timeout") return t("Timed out");
    return t("Denied");
  }

  function renderDecision() {
    if (step.inherited) return <Badge variant="outline">{t("History · Read-only")}</Badge>;
    if (decided)
      return (
        <span className={`shrink-0 rounded px-2 py-0.5 font-medium text-[11px] ${decisionClass()}`}>
          {decisionLabel()}
        </span>
      );
    return (
      <span role="status">{statusError || (!pending ? t("Loading approval details…") : t("Pending approval"))}</span>
    );
  }

  function renderDetails() {
    if (expanded && row && !statusError)
      return (
        <ApprovalDetail
          row={row}
          busy={deciding}
          decide={decide}
          revision={retry}
          readOnly={Boolean(step.inherited)}
          defaultExpanded
          onResolved={onResolved}
        />
      );
    if (statusError)
      return (
        <div className="flex flex-wrap items-center gap-2 p-3" role="alert">
          <span>{statusError}</span>
          <Button variant="outline" size="sm" onClick={() => dispatch({ type: "retryRequested" })}>
            {t("Retry details")}
          </Button>
        </div>
      );
    return <p className="p-3 text-muted-foreground">{t("Loading approval details…")}</p>;
  }

  return (
    <div className="my-2 min-w-0 rounded-lg border border-amber-400/50 bg-amber-50/40 p-3 text-xs dark:bg-amber-950/15">
      <div className="flex flex-wrap items-start justify-between gap-3">
        <div className="flex min-w-0 flex-1 items-start gap-2">
          <ShieldAlertIcon className="mt-0.5 h-3.5 w-3.5 shrink-0 text-amber-500" />
          <div className="min-w-0 space-y-0.5">
            <div className="flex items-center gap-1.5 font-medium">
              <span className="text-amber-700 dark:text-amber-400">{t("Approval request")}</span>
              <code className="rounded bg-amber-100 px-1 font-mono text-amber-800 dark:bg-amber-900/50 dark:text-amber-300">
                {toolName}
              </code>
              {pendingId && <span className="text-muted-foreground">#{pendingId}</span>}
            </div>
            {inputStr && <p className="truncate font-mono text-muted-foreground">{inputStr}</p>}
          </div>
        </div>

        {renderDecision()}
      </div>
      {row && !decided && <ApprovalSummary row={row} compact />}
      {row && decided && <p>{t("Final action: {action}", { action: approvedAction(row) })}</p>}
      {pendingId ? (
        <Collapsible
          open={expanded}
          onOpenChange={(open) => dispatch({ type: "expandedChanged", expanded: open })}
          className="mt-2 min-w-0"
        >
          <CollapsibleTrigger asChild>
            <Button
              variant="ghost"
              size="sm"
              aria-label={expanded ? t("Collapse approval details") : t("Expand approval details")}
            >
              {expanded ? <ChevronDown data-icon="inline-start" /> : <ChevronRight data-icon="inline-start" />}
              {expanded ? t("Collapse approval details") : t("Expand approval details")}
            </Button>
          </CollapsibleTrigger>
          <CollapsibleContent>{renderDetails()}</CollapsibleContent>
        </Collapsible>
      ) : null}
    </div>
  );
});

// ToolBlock renders ONE tool call: the command and its result bound into a single
// row (collapsed shows the command + a status/result preview; expand shows the
// full input AND output together). Lazy-loads both details on expand.
const ToolBlock = React.memo(function ToolBlock({
  group,
  getDetail,
  showWorker,
  focused = false,
}: {
  group: Extract<Group, { type: "tool" }>;
  getDetail: (seq: number) => Promise<string>;
  showWorker?: boolean;
  focused?: boolean;
}) {
  const [open, setOpen] = React.useState(focused);
  const targetRef = React.useRef<HTMLElement>(null);
  const [detail, setDetail] = React.useState<{ text: string; bashExit127: boolean; caError: boolean } | null>(null);
  // what we last loaded, keyed by the underlying step seqs. When the tool result
  // arrives after we expanded mid-run (command only), this key changes and the
  // effect below re-fetches — so the output shows up instead of being cached out.
  const loadedKey = React.useRef<string | null>(null);
  const { use, result } = group;
  const rawToolName = use?.tool || result?.tool || "";
  const toolName = rawToolName || "Tool";
  const ToolIcon = toolName === "Bash" ? Terminal : Wrench;
  const running = !result;
  const ok = !!result && !result.is_error;
  function toolStatusTone() {
    if (running) return "text-muted-foreground";
    if (ok && detail?.caError) return "text-amber-700 dark:text-amber-400";
    return ok ? "text-emerald-600 dark:text-emerald-400" : "text-red-600 dark:text-red-400";
  }
  const statusTone = toolStatusTone();
  const rawCmd = use?.summary.startsWith(toolName)
    ? use.summary.slice(toolName.length).trimStart()
    : (use?.summary ?? "");
  const cmd = toolInputText(toolName, rawCmd);
  // status only — the full result lives behind the expand ([Output]), not previewed inline
  function toolStatusText() {
    if (running) return t("Running…");
    if (ok && detail?.caError) return t("curl CA error (77)");
    return ok ? "✓" : t("✕ Failed");
  }
  const statusText = toolStatusText();

  // key over the seqs we'd load; changes when the result (or command) arrives.
  const detailKey = `${use?.seq ?? ""}:${result?.seq ?? ""}`;
  React.useEffect(() => {
    if (!open || loadedKey.current === detailKey) return;
    let live = true;
    const segs = [use, result].filter((step) => step !== undefined);
    void Promise.all(
      segs.map((x) =>
        getDetail(x.seq)
          .then((d) => d || t("(empty)"))
          .catch(() => t("(failed to load)")),
      ),
    ).then((parts) => {
      if (!live) return;
      const resultText = result ? parts[parts.length - 1] : undefined;
      const caError = reportsCurlCAError(toolName, resultText ?? "");
      let outputMark = result?.is_error ? " ✕" : " ✓";
      if (caError && !result?.is_error) outputMark = " ⚠";
      setDetail({
        caError,
        text: segs
          .map((step, i) =>
            step === use
              ? `[${t("Command")}]\n${toolInputText(toolName, parts[i])}`
              : `[${t("Output")}${outputMark}]\n${parts[i]}`,
          )
          .join("\n\n"),
        bashExit127:
          toolName === "Bash" &&
          result?.is_error === true &&
          resultText !== undefined &&
          reportsBashExit127(resultText),
      });
      loadedKey.current = detailKey;
    });
    return () => {
      live = false;
    };
  }, [open, detailKey, use, result, getDetail, toolName]);

  const scrolledRef = React.useRef(false);
  React.useEffect(() => {
    scrolledRef.current = false;
    if (focused) setOpen(true);
  }, [focused]);
  React.useEffect(() => {
    if (!focused || !open || detail === null || scrolledRef.current) return;
    const el = targetRef.current;
    const viewport = el?.closest('[data-slot="scroll-area-viewport"]');
    if (!el || !viewport) return;
    scrolledRef.current = true;
    const center = () => {
      const rect = el.getBoundingClientRect();
      const bounds = viewport.getBoundingClientRect();
      viewport.scrollTop += rect.top + rect.height / 2 - bounds.top - bounds.height / 2;
    };
    // User bubbles load their full text lazily. Allow their initial layout to
    // settle, but stop anchoring immediately if the user interacts or after 2s.
    const observer = new ResizeObserver(center);
    observer.observe(el.parentElement ?? el);
    observer.observe(viewport);
    const stop = () => observer.disconnect();
    viewport.addEventListener("wheel", stop, { passive: true, once: true });
    viewport.addEventListener("touchstart", stop, { passive: true, once: true });
    viewport.addEventListener("pointerdown", stop, { once: true });
    const frame = requestAnimationFrame(center);
    const timer = setTimeout(stop, 2000);
    return () => {
      cancelAnimationFrame(frame);
      clearTimeout(timer);
      stop();
      viewport.removeEventListener("wheel", stop);
      viewport.removeEventListener("touchstart", stop);
      viewport.removeEventListener("pointerdown", stop);
    };
  }, [focused, open, detail]);

  function toggle() {
    setOpen((o) => !o);
  }

  return (
    <section
      ref={targetRef}
      aria-label={focused ? t("Focused tool call #{seq}", { seq: use?.seq ?? "" }) : undefined}
      className={focused ? "rounded-lg border-2 border-primary bg-primary/5 p-3 text-xs" : "text-xs"}
    >
      <button
        type="button"
        onClick={toggle}
        className="flex w-full min-w-0 items-start gap-2 rounded-md px-1 py-1 text-left hover:bg-muted/40"
      >
        <span className="mt-0.5 text-muted-foreground">
          {open ? <ChevronDown className="size-3" /> : <ChevronRight className="size-3" />}
        </span>
        <ToolIcon className={`mt-0.5 size-3.5 shrink-0 ${running ? "text-sky-600 dark:text-sky-400" : statusTone}`} />
        {showWorker && <span className={chip(group.worker)}>{group.worker}</span>}
        <span className="shrink-0 font-medium text-sky-600 dark:text-sky-400">{rawToolName || t("Tool")}</span>
        {cmd && <span className="min-w-0 flex-1 truncate font-mono text-muted-foreground">{cmd}</span>}
        <span className={`ml-auto shrink-0 font-medium ${statusTone}`}>{statusText}</span>
      </button>
      {open && detail?.caError && (
        <p className="mb-1 ml-3 text-amber-700 sm:ml-7 dark:text-amber-400" role="status">
          {t("The output contains curl error 77. curl could not read its CA certificate file.")}
        </p>
      )}
      {open && detail?.bashExit127 && (
        <p className="mb-1 ml-3 text-muted-foreground sm:ml-7" role="status">
          {t("Bash reported exit code 127. Check whether the command or its interpreter is available in this runtime.")}
        </p>
      )}
      {open && (
        <pre className="mb-1 ml-3 max-h-72 overflow-auto whitespace-pre-wrap break-all rounded-md bg-muted/50 p-2 font-mono text-[11px] leading-relaxed sm:ml-7">
          {detail?.text ?? t("Loading…")}
        </pre>
      )}
    </section>
  );
});

// MessageBlock renders a coalesced agent message (merged streaming text/thinking/
// result fragments into one block) so the conversation reads as messages, not rows.
const MessageBlock = React.memo(function MessageBlock({
  group,
  getDetail,
  showWorker,
}: {
  group: Extract<Group, { type: "msg" }>;
  getDetail: (seq: number) => Promise<string>;
  showWorker?: boolean;
}) {
  const [open, setOpen] = React.useState(false);
  const [detail, setDetail] = React.useState<string | null>(null);
  // like ToolBlock: keyed by the group's step seqs so streamed steps arriving
  // after an early expand re-fetch instead of being cached out.
  const loadedKey = React.useRef<string | null>(null);
  const speak = group.steps.filter((s) => s.kind !== "thinking");
  const hasThinking = group.steps.some((s) => s.kind === "thinking");
  const isError = group.steps.some((s) => s.is_error);
  const body = (speak.length ? speak : group.steps).map((s) => s.summary).join("  ") || "…";
  const Icon = isError ? Flag : MessageSquare;
  const tone = isError ? "text-red-600 dark:text-red-400" : "text-foreground";

  const detailKey = group.steps.map((s) => s.seq).join(",");
  React.useEffect(() => {
    if (!open || loadedKey.current === detailKey) return;
    let live = true;
    void Promise.all(
      group.steps.map((s) =>
        getDetail(s.seq)
          .then((d) => d || s.summary)
          .catch(() => s.summary),
      ),
    ).then((parts) => {
      if (!live) return;
      setDetail(group.steps.map((s, i) => `[${kindLabel(s.kind)}]\n${parts[i]}`).join("\n\n"));
      loadedKey.current = detailKey;
    });
    return () => {
      live = false;
    };
  }, [open, detailKey, group.steps, getDetail]);

  function toggle() {
    setOpen((o) => !o);
  }

  return (
    <div className="text-xs">
      <button
        type="button"
        onClick={toggle}
        className="flex w-full min-w-0 items-start gap-2 rounded-md px-1 py-1 text-left hover:bg-muted/40"
      >
        <span className="mt-0.5 text-muted-foreground">
          {open ? <ChevronDown className="size-3" /> : <ChevronRight className="size-3" />}
        </span>
        <Icon className={`mt-0.5 size-3.5 shrink-0 ${tone}`} />
        {showWorker && <span className={chip(group.worker)}>{group.worker}</span>}
        <span className={`min-w-0 flex-1 truncate ${tone}`}>
          {body}
          {hasThinking && <span className="ml-1 text-[10px] text-muted-foreground">· {t("includes thinking")}</span>}
        </span>
      </button>
      {open && (
        <pre className="mb-1 ml-3 max-h-72 overflow-auto whitespace-pre-wrap break-all rounded-md bg-muted/50 p-2 font-mono text-[11px] leading-relaxed sm:ml-7">
          {detail ?? t("Loading…")}
        </pre>
      )}
    </div>
  );
});

type MsgAttachment = { name: string; path: string; size: number };

// parseUserBody splits a user turn's body into text + attachments. The backend stores
// Detail as JSON {text, attachments} when files were uploaded, else plain text — so we
// parse defensively and fall back to treating the whole body as text. An ask_operator
// request that names hosts outside the task goal also carries target_derived_hosts (F12).
function parseUserBody(body: string): { text: string; attachments: MsgAttachment[]; targetDerivedHosts?: string[] } {
  if (body.startsWith("{")) {
    try {
      const p = JSON.parse(body);
      if (p && Array.isArray(p.attachments)) {
        const hosts = Array.isArray(p.target_derived_hosts) ? (p.target_derived_hosts as string[]) : undefined;
        return {
          text: typeof p.text === "string" ? p.text : "",
          attachments: p.attachments,
          targetDerivedHosts: hosts,
        };
      }
    } catch {
      /* plain text that merely starts with "{" */
    }
  }
  return { text: body, attachments: [] };
}

function UserMessageText({ text }: { text: string }) {
  if (!text.includes("@[")) return text;
  const parts: React.ReactNode[] = [];
  let cursor = 0;
  for (const mention of selectedMentions(text)) {
    const href = mentionHref(mention);
    if (!href) continue;
    parts.push(text.slice(cursor, mention.start));
    parts.push(
      <Link
        key={mention.start}
        href={href}
        prefetch={false}
        className="underline decoration-current/60 underline-offset-4 hover:decoration-current"
      >
        {mention.token}
      </Link>,
    );
    cursor = mention.start + mention.token.length;
  }
  return (
    <>
      {parts}
      {text.slice(cursor)}
    </>
  );
}

// UserRow renders a right-aligned chat bubble: either a human turn (the message you
// sent the main agent) or, in a worker session, the LLM-generated intent that leads
// it (intent=true) — same bubble, but a destination icon instead of the human avatar.
// summary is a truncated first line, so the full message is pulled from the detail
// and shown in full (bubble is whitespace-pre-wrap, so long/multi-line text wraps).
const UserRow = React.memo(function UserRow({
  step,
  intent,
  getDetail,
  onRollback,
  onBranch,
}: {
  step: Activity;
  intent?: boolean;
  getDetail: (seq: number) => Promise<string>;
  onRollback?: (seq: number) => void;
  onBranch?: (seq: number) => void;
}) {
  const Icon = intent ? CrosshairIcon : UserIcon;
  // Optimistic echoes and display-always history rows carry their detail inline.
  const inline = step.detail && step.detail.length > 0 ? step.detail : null;
  const [ref, inView] = useInView("400px", !inline);
  const [full, setFull] = React.useState<string | null>(inline);
  React.useEffect(() => {
    if (inline) {
      setFull(inline);
      return;
    }
    if (!inView) return; // fetch the full message only when the bubble nears view
    let live = true;
    getDetail(step.seq)
      .then((d) => {
        if (live) setFull(d || step.summary);
      })
      .catch(() => {
        if (live) setFull(step.summary);
      });
    return () => {
      live = false;
    };
  }, [inView, step.seq, getDetail, step.summary, inline]);
  const { text, attachments, targetDerivedHosts } = parseUserBody(full ?? step.summary);
  return (
    <div ref={ref} className="mt-3 mb-2 flex min-w-0 justify-end gap-2">
      <div className="flex min-w-0 max-w-[90%] flex-col items-end gap-1.5 sm:max-w-[82%]">
        {targetDerivedHosts && targetDerivedHosts.length > 0 && (
          <span
            className="rounded-md border border-amber-500/50 bg-amber-500/10 px-2 py-0.5 text-amber-700 text-xs [overflow-wrap:anywhere] dark:text-amber-400"
            title={t("This request names hosts that are not in the task goal; they may come from destination content.")}
          >
            {t("Contains destination-derived text: {hosts}", { hosts: targetDerivedHosts.join(", ") })}
          </span>
        )}
        {attachments.length > 0 && (
          <div className="flex min-w-0 max-w-full flex-wrap justify-end gap-1.5">
            {attachments.map((a) => (
              <div
                key={a.path}
                className="flex min-w-0 max-w-full items-center gap-1.5 rounded-md border bg-card px-2 py-1 text-xs shadow-sm"
                title={a.path}
              >
                <PaperclipIcon className="size-3 shrink-0 text-primary" />
                <span className="max-w-[min(11.25rem,55vw)] truncate font-medium">{a.name}</span>
                <span className="shrink-0 text-muted-foreground">{formatBytes(a.size)}</span>
              </div>
            ))}
          </div>
        )}
        {text && (
          <div className="min-w-0 max-w-full whitespace-pre-wrap rounded-2xl rounded-tr-sm bg-primary px-3.5 py-2 text-primary-foreground text-sm [overflow-wrap:anywhere]">
            {intent || targetDerivedHosts?.length ? text : <UserMessageText text={text} />}
          </div>
        )}
        <div className="flex items-center gap-1.5">
          {onRollback && !intent && step.seq > 0 && (
            <button
              type="button"
              onClick={() => onRollback(step.seq)}
              className="inline-flex items-center gap-1 rounded px-1 py-0.5 text-[10px] text-muted-foreground/70 transition-colors hover:text-foreground"
              title={t("Rollback conversation to this turn")}
            >
              <RotateCcwIcon className="size-2.5" />
              {t("Rollback")}
            </button>
          )}
          {onBranch && !intent && step.seq > 0 && (
            <button
              type="button"
              onClick={() => onBranch(step.seq)}
              className="inline-flex items-center gap-1 rounded px-1 py-0.5 text-[10px] text-muted-foreground/70 transition-colors hover:text-foreground"
              title={t("Branch a new conversation from this turn")}
            >
              <MessageSquare className="size-2.5" />
              {t("Branch")}
            </button>
          )}
          <ActivityTime ts={step.ts} />
        </div>
      </div>
      <div className="mt-0.5 flex size-6 shrink-0 items-center justify-center rounded-full bg-primary/10">
        <Icon className="size-3.5 text-primary" />
      </div>
    </div>
  );
});

// AnswerBlock renders the agent's FINAL answer (kind="result") in full — never
// collapsed. The backend inlines up to 64 KiB on history/live fetches so answers
// render right away; larger bodies fall back to lazy detail fetching.
const AnswerBlock = React.memo(function AnswerBlock({
  step,
  getDetail,
}: {
  step: Activity;
  getDetail: (seq: number) => Promise<string>;
}) {
  const inline = step.detail && step.detail.length > 0 ? step.detail : null;
  const [ref, inView] = useInView("400px", !inline);
  const [full, setFull] = React.useState<string | null>(inline);
  React.useEffect(() => {
    if (inline) {
      setFull(inline);
      return;
    }
    if (!inView) return; // fetch the full answer only when it nears view
    let live = true;
    getDetail(step.seq)
      .then((d) => {
        if (live) setFull(d || step.summary);
      })
      .catch(() => {
        if (live) setFull(step.summary);
      });
    return () => {
      live = false;
    };
  }, [inView, step.seq, getDetail, step.summary, inline]);
  return (
    <div ref={ref} className="mt-1 mb-2 flex min-w-0 flex-col gap-1">
      <div
        className={`min-w-0 flex-1 break-words rounded-xl bg-muted/80 px-3.5 py-2.5 [overflow-wrap:anywhere] ${step.is_error ? "text-red-600 text-sm dark:text-red-400" : ""}`}
      >
        {step.is_error ? (
          <span className="whitespace-pre-wrap">{full ?? step.summary}</span>
        ) : (
          <Markdown text={full ?? step.summary} />
        )}
      </div>
      <ActivityTime ts={step.ts} />
    </div>
  );
});

// ExecView renders an agent execution replay (planner / worker / main agent) in
// the compact, grouped, expand-to-detail format — thinking, tool calls/results,
// and (for the main agent) the human turns. Worker lane chips show only when the
// view actually mixes agents.
function ExecView({
  activity,
  taskId,
  chat,
  fetchDetail,
  focusedSeq,
  onRollback,
  onBranch,
}: {
  activity: Activity[];
  taskId?: string;
  chat?: boolean;
  fetchDetail?: (seq: number) => Promise<string>;
  focusedSeq?: number;
  onRollback?: (seq: number) => void;
  onBranch?: (seq: number) => void;
}) {
  const showWorker = React.useMemo(() => new Set(activity.map((a) => a.worker)).size > 1, [activity]);
  const grouped = React.useMemo(() => groupSteps(activity, !!chat), [activity, chat]);
  // default detail fetcher: the task-scoped activity endpoint. The chat page passes
  // its own (conversation-scoped) fetcher instead.
  const getDetail = React.useCallback(
    (seq: number) => (fetchDetail ? fetchDetail(seq) : api.activityDetail(seq, taskId).then((r) => r.detail ?? "")),
    [fetchDetail, taskId],
  );
  function renderGroup(g: Group) {
    if (g.type === "round")
      return (
        <div key={`r${g.key}`} className="my-2 flex items-center gap-2 font-medium text-[10px] text-muted-foreground">
          <span className="h-px flex-1 bg-border" />
          {g.label}
          <span className="h-px flex-1 bg-border" />
        </div>
      );
    if (g.type === "user")
      return (
        <UserRow
          key={`u${g.key}`}
          step={g.step}
          intent={g.intent}
          getDetail={getDetail}
          onRollback={onRollback}
          onBranch={onBranch}
        />
      );
    if (g.type === "answer") return <AnswerBlock key={`a${g.key}`} step={g.step} getDetail={getDetail} />;
    if (g.type === "tool")
      return (
        <ToolBlock
          key={`t${g.key}`}
          group={g}
          getDetail={getDetail}
          showWorker={showWorker}
          focused={focusedSeq != null && g.use?.seq === focusedSeq}
        />
      );
    if (g.type === "intercept")
      return <InterceptCard key={`ic${g.key}:${g.step.summary}`} step={g.step} getDetail={getDetail} />;
    return <MessageBlock key={`m${g.key}`} group={g} getDetail={getDetail} showWorker={showWorker} />;
  }

  return <div className="flex flex-col">{grouped.map(renderGroup)}</div>;
}

// Transcript renders a session's activity as a compact grouped execution replay:
// human turns, thinking, tool calls (command+result paired), and messages — for
// the main agent (interactive) and worker/planner (read-only) alike.
export const Transcript = React.memo(function Transcript({
  activity,
  live,
  taskId,
  chat,
  fetchDetail,
  focusedSeq,
  onRollback,
  onBranch,
}: {
  activity: Activity[];
  live?: boolean;
  taskId?: string;
  chat?: boolean;
  fetchDetail?: (seq: number) => Promise<string>;
  focusedSeq?: number;
  onRollback?: (seq: number) => void;
  onBranch?: (seq: number) => void;
}) {
  const transcriptRef = React.useRef<HTMLDivElement>(null);
  const [focusPadding, setFocusPadding] = React.useState(0);
  React.useLayoutEffect(() => {
    if (focusedSeq == null) {
      setFocusPadding(0);
      return;
    }
    const viewport = transcriptRef.current?.closest('[data-slot="scroll-area-viewport"]');
    if (!viewport) return;
    const measure = () => setFocusPadding(viewport.clientHeight / 2);
    measure();
    const observer = new ResizeObserver(measure);
    observer.observe(viewport);
    return () => observer.disconnect();
  }, [focusedSeq]);
  return (
    <div
      ref={transcriptRef}
      className="flex flex-col gap-1"
      style={focusPadding ? { paddingBlock: focusPadding } : undefined}
    >
      <ExecView
        activity={activity}
        taskId={taskId}
        chat={chat}
        fetchDetail={fetchDetail}
        focusedSeq={focusedSeq}
        onRollback={onRollback}
        onBranch={onBranch}
      />
      {live && (
        <div className="flex items-center gap-2 pt-1 pl-2 text-muted-foreground text-xs">
          <span className="flex gap-1">
            <span className="size-1.5 animate-bounce rounded-full bg-blue-500 [animation-delay:-0.3s]" />
            <span className="size-1.5 animate-bounce rounded-full bg-blue-500 [animation-delay:-0.15s]" />
            <span className="size-1.5 animate-bounce rounded-full bg-blue-500" />
          </span>
          {t("Live streaming…")}
        </div>
      )}
    </div>
  );
});
