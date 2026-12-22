"use client";

import * as React from "react";

import {
  BotIcon,
  CheckIcon,
  ChevronDownIcon,
  ChevronRightIcon,
  ClipboardListIcon,
  CopyIcon,
  RefreshCwIcon,
  ShieldAlertIcon,
  XIcon,
} from "lucide-react";
import { toast } from "sonner";

import { DestinationPins } from "@/components/destination-pins";
import { TablePagination } from "@/components/table-pagination";
import { Alert, AlertDescription } from "@/components/ui/alert";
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
import { Collapsible, CollapsibleContent, CollapsibleTrigger } from "@/components/ui/collapsible";
import {
  DropdownMenu,
  DropdownMenuContent,
  DropdownMenuItem,
  DropdownMenuTrigger,
} from "@/components/ui/dropdown-menu";
import { Empty, EmptyDescription, EmptyHeader, EmptyMedia, EmptyTitle } from "@/components/ui/empty";
import { Field, FieldGroup, FieldLabel } from "@/components/ui/field";
import { Select, SelectContent, SelectGroup, SelectItem, SelectTrigger, SelectValue } from "@/components/ui/select";
import { Skeleton } from "@/components/ui/skeleton";
import { useApprovalQueue } from "@/hooks/use-approval-queue";
import { useQueryState } from "@/hooks/use-query-state";
import { snapshotLabel, useSnapshot } from "@/hooks/use-snapshot";
import { t } from "@/i18n";
import { api } from "@/lib/api";
import { isCurrentRequest, type Receipt, readApprovals, submitApprovals } from "@/lib/approval-state";
import { formatShortDateTime } from "@/lib/format";
import type {
  InterceptApprovalFilter,
  InterceptApprovalRow,
  InterceptAudit,
  InterceptDetail,
  InterceptReviewInput,
  InterceptRisk,
} from "@/lib/types";
import { cn } from "@/lib/utils";

import { approvalRecordsReducer, initialApprovalRecordsState } from "./_state/approval-records.reducer";
import {
  ApprovalSummary,
  approvalDeadline,
  approvalLifetime,
  approvalMessage,
  approvalOrigin,
  approvedAction,
  DecisionSession,
  receiptLabel,
} from "./approval-summary";

function source(row: InterceptApprovalRow) {
  if (row.decision_source) return row.decision_source;
  if (row.rule_id) return "rule";
  return row.reason?.startsWith("[model]") ? "model" : "unknown";
}

function originLabel(row: InterceptApprovalRow) {
  if (row.task_id) return t("Task #{id}", { id: row.task_id });
  if (row.conversation_id) return t("Conversation #{id}", { id: row.conversation_id });
  return "—";
}

function ApprovalOrigin({ row, detail = false }: { row: InterceptApprovalRow; detail?: boolean }) {
  const [locating, setLocating] = React.useState(false);
  const label = detail && row.task_id ? t("Task {id}", { id: row.task_id }) : originLabel(row);
  const query = new URLSearchParams({ approval: String(row.id) });
  let href: string | undefined;
  if (row.conversation_id) {
    query.set("c", String(row.conversation_id));
    href = `/chat?${query}`;
  } else if (row.task_id) {
    query.set("id", row.task_id);
    href = `/function/tasks/detail?${query}`;
  }
  return href ? (
    <a
      href={href}
      className="text-primary underline-offset-4 hover:underline"
      aria-label={t("Locate the source of approval #{id}: {label}", { id: row.id, label })}
      aria-busy={locating}
      onClick={async (e) => {
        e.stopPropagation();
        if (e.metaKey || e.ctrlKey || e.shiftKey || e.altKey) return;
        e.preventDefault();
        if (locating) return;
        setLocating(true);
        try {
          await api.interceptExecution(row.id, row.conversation_id ?? undefined);
          window.location.assign(href);
        } catch (error) {
          toast.error((error as Error).message || t("Unable to locate the corresponding execution"));
          setLocating(false);
        }
      }}
    >
      {label}
    </a>
  ) : (
    <span>{label}</span>
  );
}

function StatusBadge({ status }: { status: string }) {
  const labels: Record<string, string> = {
    pending: t("Pending approval"),
    allowed: t("Allowed"),
    denied: t("Denied"),
    timeout: t("Timed out"),
  };
  let variant: "default" | "destructive" | "secondary" | "outline" = "outline";
  if (status === "allowed") variant = "default";
  if (status === "denied") variant = "destructive";
  if (status === "pending") variant = "secondary";
  return <Badge variant={variant}>{labels[status] ?? status}</Badge>;
}

const decidedByLabels: Record<string, string> = {
  human: t("Human"),
  rule: t("Rule"),
  model: t("Model"),
  system: t("System"),
};

// decided_by is shown exactly as stored, so a row always sits under the
// "Decided by" filter option matching its badge. A decided row without an actor
// predates the column: it reads "Legacy" and matches no option.
function DecidedByBadge({ row }: { row: InterceptApprovalRow }) {
  if (row.status === "pending") return <span className="text-muted-foreground">—</span>;
  if (!row.decided_by) {
    return (
      <Badge variant="outline" className="text-muted-foreground">
        {t("Legacy")}
      </Badge>
    );
  }
  return <Badge variant="outline">{decidedByLabels[row.decided_by] ?? row.decided_by}</Badge>;
}

const riskLabels: Record<InterceptRisk["level"], string> = { low: t("Low"), medium: t("Medium"), high: t("High") };

// RiskBadge shows the server's deterministic risk level of a pending request.
function RiskBadge({ risk }: { risk?: InterceptRisk }) {
  if (!risk) return null;
  let variant: "destructive" | "secondary" | "outline" = "outline";
  if (risk.level === "high") variant = "destructive";
  if (risk.level === "medium") variant = "secondary";
  return (
    <Badge variant={variant} title={t("Risk score {score}/100", { score: risk.score })}>
      {riskLabels[risk.level] ?? risk.level}
    </Badge>
  );
}

function MatchCell({ row, showReason = true }: { row: InterceptApprovalRow; showReason?: boolean }) {
  const reason = row.reason?.replace(/^\[model\]\s*/, "");
  function renderMatch() {
    if (source(row) === "target") return <Badge variant="outline">{t("Destination approval")}</Badge>;
    if (source(row) === "model")
      return (
        <Badge variant="outline">
          <BotIcon />
          {t("Model decision")}
        </Badge>
      );
    return <span className="truncate">{row.rule_name || t("Rule not recorded or deleted")}</span>;
  }

  return (
    <div className="flex min-w-0 flex-col gap-1">
      {renderMatch()}
      {showReason ? (
        <p className="truncate text-muted-foreground text-xs" title={reason}>
          {reason || t("No reason recorded")}
        </p>
      ) : null}
    </div>
  );
}

function CodeBlock({ label, text, truncated = false }: { label: string; text: string; truncated?: boolean }) {
  async function copy() {
    try {
      await navigator.clipboard.writeText(text);
      toast.success(t("Copied"));
    } catch {
      toast.error(t("Copy failed; select the content manually to copy"));
    }
  }
  return (
    <section className="flex min-w-0 flex-col gap-2" aria-label={label}>
      <div className="flex items-center justify-between gap-2">
        <h3 className="font-medium text-muted-foreground text-xs">{label}</h3>
        {text ? (
          <Button variant="ghost" size="icon-xs" aria-label={t("Copy {label}", { label })} onClick={() => void copy()}>
            <CopyIcon />
          </Button>
        ) : null}
      </div>
      <pre className="max-h-80 min-w-0 overflow-auto whitespace-pre-wrap break-words rounded-lg bg-muted/60 p-3 font-mono text-xs leading-6 [overflow-wrap:anywhere]">
        {text || t("Not recorded")}
      </pre>
      {truncated ? (
        <p className="text-muted-foreground text-xs">{t("Content truncated; the above is the saved excerpt.")}</p>
      ) : null}
    </section>
  );
}

const contextLabels: Record<string, string> = {
  user: t("User message"),
  assistant: t("Agent message"),
  text: t("Agent message"),
  tool_use: t("Tool request"),
  tool_result: t("Tool output"),
};

const actionLabels: Record<string, string> = {
  allow: t("Allow"),
  ask: t("Escalate to human approval"),
  deny: t("Deny"),
};
const executionLabels: Record<InterceptAudit["execution_status"], string> = {
  not_started: t("Not started"),
  not_executed: t("Not executed"),
  awaiting_result: t("Allowed, awaiting execution result"),
  succeeded: t("Execution succeeded"),
  failed: t("Execution failed"),
  unknown: t("Execution result unknown"),
};

function ModelReviewContext({ input }: { input: InterceptReviewInput }) {
  function renderBackground() {
    if (input.background)
      return (
        <div className="flex min-w-0 flex-col gap-2">
          <CodeBlock
            label={
              input.background.source === "user_message"
                ? t("Background · user message")
                : t("Background · Worker intent summary (legacy)")
            }
            text={input.background.text}
            truncated={input.background.truncated}
          />
          <p className="text-muted-foreground text-xs">
            {input.background.source === "user_message"
              ? t("Taken from the current user message.")
              : t(
                  "This is the legacy Worker intent summary that used to be sent; the new Worker review no longer sends it.",
                )}
          </p>
        </div>
      );
    return <p className="text-muted-foreground text-xs">{t("No background message was attached to this review.")}</p>;
  }

  return (
    <section className="flex min-w-0 flex-col gap-4" aria-label={t("Model review context")}>
      <div className="flex flex-col gap-2">
        <h3 className="font-medium text-sm">{t("Model review context")}</h3>
        <p className="text-muted-foreground text-xs">
          {t(
            "Below is the snapshot of the input actually sent to the review model for this decision. The background only helps it understand the current action; the verdict follows the review policy.",
          )}
          {input.version < 4
            ? ` ${t("This record used the legacy input format; the content actually sent at the time is preserved.")}`
            : null}
        </p>
      </div>
      <CodeBlock
        label={t("Call under review")}
        text={JSON.stringify({ tool_name: input.tool_name, arguments: input.arguments }, null, 2)}
      />
      {input.version >= 2 ? (
        renderBackground()
      ) : (
        <>
          {input.turn_input ? (
            <CodeBlock
              label={t("Current turn input (legacy)")}
              text={input.turn_input}
              truncated={input.background_truncated}
            />
          ) : null}
          {input.task ? (
            <>
              <CodeBlock
                label={t("Task description (legacy)")}
                text={input.task.description}
                truncated={input.task.truncated}
              />
              <CodeBlock label={t("Task goals (legacy)")} text={input.task.goal} truncated={input.task.truncated} />
              <CodeBlock
                label={t("Task operation constraints (legacy)")}
                text={JSON.stringify(input.task.constraints, null, 2)}
              />
            </>
          ) : null}
          {input.worker_intent ? (
            <CodeBlock
              label={t("Worker intent (legacy)")}
              text={input.worker_intent}
              truncated={input.background_truncated}
            />
          ) : null}
        </>
      )}
      {input.working_directory ? <CodeBlock label={t("Working directory")} text={input.working_directory} /> : null}
      {input.version >= 3 ? (
        <p className="text-muted-foreground text-xs">
          {t("No past calls or execution results were sent for this review.")}
        </p>
      ) : (
        <div className="flex min-w-0 flex-col gap-3">
          <h4 className="font-medium text-muted-foreground text-xs">
            {t("Past calls provided to the model at the time (legacy)")}
          </h4>
          {input.history?.length ? (
            input.history.map((entry) => (
              <div key={entry.tool_use_id} className="flex min-w-0 flex-col gap-2 rounded-lg border p-3">
                <p className="break-words font-medium text-xs">
                  {entry.tool} ·{" "}
                  {entry.status === "succeeded" ? t("Succeeded") : t("Failed (may have partial side effects)")}
                </p>
                <CodeBlock
                  label={t("Past call arguments")}
                  text={entry.arguments_preview}
                  truncated={entry.truncated}
                />
                <CodeBlock label={t("Past execution result")} text={entry.result} truncated={entry.truncated} />
              </div>
            ))
          ) : (
            <p className="text-muted-foreground text-xs">{t("No paired past tool executions were provided.")}</p>
          )}
          {input.history_truncated ? (
            <p className="text-muted-foreground text-xs">
              {t("History is a limited window; some content is truncated.")}
            </p>
          ) : null}
        </div>
      )}

      <Collapsible>
        <CollapsibleTrigger asChild>
          <Button variant="outline" size="sm" className="self-start">
            <ChevronDownIcon data-icon="inline-start" />
            {t("View full model review input JSON")}
          </Button>
        </CollapsibleTrigger>
        <CollapsibleContent className="pt-3">
          <CodeBlock label={t("Model review input")} text={JSON.stringify(input, null, 2)} />
        </CollapsibleContent>
      </Collapsible>
    </section>
  );
}

type Decide = (row: InterceptDetail, decision: "allowed" | "denied") => Promise<void>;
type DecideSimilar = (row: InterceptDetail, decision: "allowed" | "denied") => Promise<void>;

function DecisionActions({
  row,
  busy,
  decide,
  decideSimilar,
}: {
  row: InterceptDetail;
  busy: boolean;
  decide: Decide;
  decideSimilar?: DecideSimilar;
}) {
  if (row.status !== "pending") return null;
  return (
    <div className="flex flex-wrap gap-2">
      <Button size="sm" disabled={busy} onClick={() => void decide(row, "allowed")}>
        <CheckIcon data-icon="inline-start" />
        {row.decision_source === "target" ? t("Authorize destination") : t("Allow once")}
      </Button>
      <Button size="sm" variant="destructive" disabled={busy} onClick={() => void decide(row, "denied")}>
        <XIcon data-icon="inline-start" />
        {t("Deny")}
      </Button>
      {decideSimilar && (
        <DropdownMenu>
          <DropdownMenuTrigger asChild>
            <Button size="sm" variant="outline" disabled={busy}>
              <CopyIcon data-icon="inline-start" />
              {t("Apply to similar")}
            </Button>
          </DropdownMenuTrigger>
          <DropdownMenuContent align="start">
            <DropdownMenuItem onSelect={() => void decideSimilar(row, "allowed")}>
              <CheckIcon /> {t("Allow all similar")}
            </DropdownMenuItem>
            <DropdownMenuItem variant="destructive" onSelect={() => void decideSimilar(row, "denied")}>
              <XIcon /> {t("Deny all similar")}
            </DropdownMenuItem>
          </DropdownMenuContent>
        </DropdownMenu>
      )}
    </div>
  );
}

// AlwaysAllowAction creates an argv allow rule from a pending Bash request.
// The prefix comes from the server; the request itself stays pending.
function AlwaysAllowAction({ detail, disabled }: { detail: InterceptDetail; disabled: boolean }) {
  const [open, setOpen] = React.useState(false);
  const id = detail.id;
  const prefix = detail.always_allow_prefix;
  const [busy, setBusy] = React.useState(false);
  async function create() {
    setBusy(true);
    try {
      const fresh = await api.interceptDetail(id, AbortSignal.timeout(15000));
      if (disabled || !prefix || !isCurrentRequest(detail, fresh) || fresh.always_allow_prefix !== prefix)
        throw new Error(t("Request changed. Review it again."));
      const res = await api.interceptAlwaysAllow(id, fresh.review_revision);
      setOpen(false);
      toast.success(
        res.created
          ? t("Rule created, the request is still pending approval")
          : t("Rule already exists, the request is still pending approval"),
      );
    } catch (e) {
      toast.error((e as Error).message);
    } finally {
      setBusy(false);
    }
  }
  return (
    <AlertDialog open={open} onOpenChange={(next) => !busy && setOpen(next)}>
      <Button
        size="sm"
        variant="outline"
        className="self-start"
        disabled={disabled || !prefix || busy}
        onClick={() => setOpen(true)}
      >
        {t("Create global rule")}
      </Button>
      <AlertDialogContent className="max-h-[85dvh] overflow-y-auto">
        <AlertDialogHeader>
          <AlertDialogTitle>{t("Create global rule")}</AlertDialogTitle>
          <AlertDialogDescription>
            {t("Applies globally until disabled or deleted. This request stays pending.")}
          </AlertDialogDescription>
        </AlertDialogHeader>
        <code className="whitespace-pre-wrap [overflow-wrap:anywhere]">{prefix} *</code>
        <p className="text-muted-foreground text-xs">
          {t(
            "The prefix does not constrain flags, and it does not cover what the program does next (git hooks, npm scripts, docker images).",
          )}
        </p>
        <AlertDialogFooter>
          <AlertDialogCancel disabled={busy}>{t("Cancel")}</AlertDialogCancel>
          <AlertDialogAction
            disabled={disabled || !prefix || busy}
            onClick={(event) => {
              event.preventDefault();
              void create();
            }}
          >
            {t("Create global rule")}
          </AlertDialogAction>
        </AlertDialogFooter>
      </AlertDialogContent>
    </AlertDialog>
  );
}

export function ApprovalDetail({
  row,
  busy,
  decide,
  decideSimilar,
  revision,
  readOnly = false,
  defaultExpanded = false,
  onResolved,
}: {
  row: InterceptApprovalRow;
  busy: boolean;
  decide: Decide;
  decideSimilar?: DecideSimilar;
  revision: number;
  readOnly?: boolean;
  defaultExpanded?: boolean;
  onResolved?: (status: "allowed" | "denied" | "timeout") => void;
}) {
  const [more, setMore] = React.useState(defaultExpanded);
  const [poll, setPoll] = React.useState(true);
  const snapshot = useSnapshot(
    `${row.id}:${row.status}:${revision}`,
    (signal) => api.interceptDetail(row.id, signal),
    poll ? 5000 : 0,
  );
  const detail = snapshot.value?.id === row.id ? snapshot.value : undefined;
  const error = snapshot.error?.message;
  React.useEffect(() => {
    if (!detail) return;
    if (detail.status !== "pending") onResolved?.(detail.status);
    setPoll(detail.status === "pending" || detail.audit?.execution_status === "awaiting_result");
  }, [detail, onResolved]);
  const current = detail && (detail.status !== "pending" || row.status === "pending") ? detail : row;
  const canDecide = !readOnly && !snapshot.error && isCurrentRequest(row, detail);
  const audit = detail?.audit;
  const executionStatus = audit?.execution_status ?? current.execution_status;
  let execution = executionStatus ? executionLabels[executionStatus] : t("Not recorded");
  if (current.status === "pending") execution = t("Not started");
  if (audit && audit.correlation !== "exact" && audit.effective_action === "allow")
    execution = t("No linked execution result");
  const command = typeof current.tool_input?.command === "string" ? current.tool_input.command : undefined;
  let initialLabel = source(row) === "model" ? t("Model initial decision") : t("Rule initial decision");
  if (source(row) === "target") initialLabel = t("Destination approval");
  if (audit?.model_fallback) initialLabel = t("Model error fallback");

  return (
    <div className="flex min-w-0 flex-col gap-4 p-3 sm:p-5">
      <div className="grid min-w-0 gap-5 rounded-xl border bg-muted/20 p-4 lg:grid-cols-2">
        <div className="flex min-w-0 flex-col gap-3">
          <ApprovalSummary row={current} />
          <CodeBlock
            label={t("{agent} · tool request", { agent: current.agent_name || current.conv_agent_key || t("Agent") })}
            text={JSON.stringify(current.tool_input ?? {}, null, 2)}
          />
          {command ? (
            <Collapsible>
              <CollapsibleTrigger asChild>
                <Button variant="ghost" size="sm">
                  <ChevronDownIcon data-icon="inline-start" />
                  {t("View command content")}
                </Button>
              </CollapsibleTrigger>
              <CollapsibleContent className="pt-2">
                <CodeBlock label={t("Command content")} text={command} />
              </CollapsibleContent>
            </Collapsible>
          ) : null}
          <p className="text-muted-foreground text-xs">
            {t("Execution result:")}{" "}
            <span className="text-foreground">{detail ? execution : snapshotLabel(snapshot)}</span>
          </p>
        </div>
        <div className="flex min-w-0 flex-col gap-4 lg:border-l lg:pl-5">
          <h3 className="font-medium text-muted-foreground text-xs">
            {current.status === "pending" ? t("Review status") : t("Approval decision")}
          </h3>
          <div className="flex flex-wrap items-center gap-2">
            <StatusBadge status={current.status} />
            <MatchCell row={current} showReason={false} />
          </div>
          <p className="whitespace-pre-wrap break-words text-sm leading-7 [overflow-wrap:anywhere]">
            {current.reason?.replace(/^\[model\]\s*/, "") || t("No approval reason recorded")}
          </p>
          {audit?.decision_reason ? <p className="text-sm">{audit.decision_reason}</p> : null}
          {current.status !== "pending" && (
            <p className="text-sm">{t("Final action: {action}", { action: approvedAction(current) })}</p>
          )}
          <dl className="grid grid-cols-[fit-content(42%)_minmax(0,1fr)] gap-x-4 gap-y-2 text-xs [overflow-wrap:anywhere]">
            <dt className="text-muted-foreground">{t("Source")}</dt>
            <dd className="break-words">
              <ApprovalOrigin row={current} detail />
            </dd>
            <dt className="text-muted-foreground">{t("Requested at")}</dt>
            <dd>{formatShortDateTime(row.created_at, { empty: "—" })}</dd>
            <dt className="text-muted-foreground">{t("Decided at")}</dt>
            <dd>{formatShortDateTime(current.decided_at, { empty: "—" })}</dd>
            <dt className="text-muted-foreground">{t("Decided by")}</dt>
            <dd>
              <DecidedByBadge row={current} />
            </dd>
            {current.status !== "pending" && <DecisionSession session={audit?.approver_session} />}
            {row.risk ? (
              <>
                <dt className="text-muted-foreground">{t("Risk")}</dt>
                <dd className="flex flex-col gap-1">
                  <span className="flex items-center gap-2">
                    <RiskBadge risk={row.risk} />
                    <span className="text-muted-foreground">{row.risk.score}/100</span>
                  </span>
                  {row.risk.reasons.length ? (
                    <ul className="list-disc pl-4">
                      {row.risk.reasons.map((reason) => (
                        <li key={reason}>{reason}</li>
                      ))}
                    </ul>
                  ) : null}
                </dd>
              </>
            ) : null}
            {audit?.rule_name ? (
              <>
                <dt className="text-muted-foreground">{t("Rule snapshot")}</dt>
                <dd>{audit.rule_name}</dd>
              </>
            ) : null}
            {audit?.profile_id ? (
              <>
                <dt className="text-muted-foreground">{t("Approval model profile")}</dt>
                <dd>#{audit.profile_id}</dd>
              </>
            ) : null}
          </dl>
          {!readOnly && detail?.decision_source === "target" && (detail.task_id || detail.conversation_id) && (
            <DestinationPins
              scope={
                detail.task_id
                  ? { kind: "tasks", id: detail.task_id }
                  : { kind: "conversations", id: String(detail.conversation_id) }
              }
            />
          )}
          {!readOnly && current.status === "pending" && detail && (
            <>
              {!canDecide && <span role="alert">{t("Request changed. Review it again.")}</span>}
              <DecisionActions row={detail} busy={busy || !canDecide} decide={decide} decideSimilar={decideSimilar} />
              {detail.always_allow_prefix && <AlwaysAllowAction detail={detail} disabled={busy || !canDecide} />}
            </>
          )}
        </div>
      </div>
      {error ? (
        <Alert variant="destructive">
          <AlertDescription>
            <div className="flex flex-wrap items-center gap-2">
              <span>{t("Failed to load details: {error}", { error })}</span>
              <Button variant="outline" size="sm" onClick={() => void snapshot.refresh()}>
                {t("Retry")}
              </Button>
            </div>
          </AlertDescription>
        </Alert>
      ) : null}
      {!detail && !error ? <Skeleton className="h-8 w-60" /> : null}
      {detail && !audit ? (
        <Alert>
          <AlertDescription>
            {t(
              "This record has no saved approval detail snapshot, so the context, model initial decision, and execution output at the time cannot be restored.",
            )}
          </AlertDescription>
        </Alert>
      ) : null}
      {audit ? (
        <Collapsible open={more} onOpenChange={setMore}>
          <CollapsibleTrigger asChild>
            <Button variant="ghost" size="sm">
              <ChevronDownIcon data-icon="inline-start" className={cn(more && "rotate-180")} />
              {more ? t("Collapse context") : t("View context and execution result")}
            </Button>
          </CollapsibleTrigger>
          <CollapsibleContent className="pt-4">
            <div className="flex min-w-0 flex-col gap-5">
              {audit.model_input ? (
                <ModelReviewContext input={audit.model_input} />
              ) : (
                <Alert>
                  <AlertDescription>
                    {audit.model_input_digest
                      ? t(
                          "This legacy record saved only the review input fingerprint, not the input itself, so the context sent to the model at the time cannot be restored. This does not mean the review had no context; newly produced model decisions keep an input snapshot.",
                        )
                      : t(
                          "This record has no saved model review input; it may have been decided directly by a rule, failed before the model call, or come from an old version.",
                        )}
                  </AlertDescription>
                </Alert>
              )}
              {audit.user_message || audit.context?.length ? (
                <Collapsible>
                  <CollapsibleTrigger asChild>
                    <Button variant="ghost" size="sm">
                      <ChevronDownIcon data-icon="inline-start" />
                      {audit.model_input && audit.model_input.version >= 3
                        ? t("View conversation audit excerpt (not sent to model)")
                        : t("View conversation audit excerpt")}
                    </Button>
                  </CollapsibleTrigger>
                  <CollapsibleContent className="pt-3">
                    <div className="flex min-w-0 flex-col gap-3">
                      {audit.user_message ? (
                        <CodeBlock
                          label={t("Conversation current-turn input (audit excerpt)")}
                          text={audit.user_message}
                          truncated={audit.user_truncated}
                        />
                      ) : null}
                      <section className="flex min-w-0 flex-col gap-3">
                        <h3 className="font-medium text-muted-foreground text-xs">
                          {t("Visible conversation context")}
                        </h3>
                        <p className="text-muted-foreground text-xs">
                          {t(
                            'Conversation record excerpt saved at {time}. What the model actually used follows "Model review input".',
                            {
                              time: formatShortDateTime(audit.captured_at, { empty: "—" }),
                            },
                          )}
                        </p>
                        {audit.context_truncated ? (
                          <p className="text-muted-foreground text-xs">
                            {t("Only the most recent context is saved; some content is truncated.")}
                          </p>
                        ) : null}
                        {audit.context?.length ? (
                          audit.context.map((entry, index) => (
                            <CodeBlock
                              key={`${entry.kind}-${entry.tool_use_id || index}`}
                              label={`${contextLabels[entry.kind] ?? entry.kind}${entry.tool ? ` · ${entry.tool}` : ""}${entry.is_error ? ` · ${t("error")}` : ""}`}
                              text={entry.text}
                              truncated={entry.truncated}
                            />
                          ))
                        ) : (
                          <p className="text-muted-foreground text-sm">{t("No linkable context recorded")}</p>
                        )}
                      </section>
                    </div>
                  </CollapsibleContent>
                </Collapsible>
              ) : null}
              <CodeBlock
                label={`${initialLabel}: ${actionLabels[audit.initial_action] ?? audit.initial_action}`}
                text={(audit.initial_reason ?? "").replace(/^\[model\]\s*/, "")}
              />
              {audit.judge_answers?.length ? (
                <CodeBlock
                  label={t("Judge answers")}
                  text={audit.judge_answers
                    .map((a) => `${a.id}: ${a.answer}${a.evidence ? ` - ${a.evidence}` : ""}`)
                    .join("\n")}
                />
              ) : null}
              <CodeBlock
                label={t("Execution output")}
                text={
                  audit.output ??
                  (audit.execution_status === "not_executed" ? t("Tool not executed.") : t("No execution output yet"))
                }
                truncated={audit.output_truncated}
              />
              {audit.correlation !== "exact" ? (
                <Alert>
                  <AlertDescription>
                    {audit.correlation === "ambiguous"
                      ? t(
                          "Concurrent calls with identical arguments exist, so the tool call cannot be uniquely linked; this record does not show a guessed execution result.",
                        )
                      : t("No uniquely linkable tool call ID recorded.")}
                  </AlertDescription>
                </Alert>
              ) : null}
              <dl className="grid gap-2 text-muted-foreground text-xs [overflow-wrap:anywhere]">
                <div>{t("Tool call ID: {value}", { value: audit.tool_use_id || t("Not recorded") })}</div>
                <div>{t("Arguments digest SHA-256: {value}", { value: audit.input_digest })}</div>
                <div>
                  {t("Review config fingerprint SHA-256: {value}", { value: audit.config_digest || t("Not recorded") })}
                </div>
                {audit.model_input_digest ? (
                  <div>{t("Model review input SHA-256: {value}", { value: audit.model_input_digest })}</div>
                ) : null}
                {audit.execution_ended_at ? (
                  <div>
                    {t("Result recorded at: {time}", {
                      time: formatShortDateTime(audit.execution_ended_at, { empty: "—" }),
                    })}
                  </div>
                ) : null}
              </dl>
            </div>
          </CollapsibleContent>
        </Collapsible>
      ) : null}
    </div>
  );
}

type Selection = { selected: Set<number>; toggle: (id: number) => void; toggleAll: () => void };

function selectedForRow(selection: Selection | null | undefined, id: number) {
  if (selection == null) return undefined;
  return selection.selected.has(id);
}

function readDetail(id: number) {
  return api.interceptDetail(id, AbortSignal.timeout(15000));
}

function ApprovalTable({
  rows,
  busy,
  decide,
  decideSimilar,
  revision,
  label,
  selection,
  reviewId,
}: {
  rows: InterceptApprovalRow[];
  busy: boolean;
  decide: Decide;
  decideSimilar?: DecideSimilar;
  revision: number;
  label: string;
  selection?: Selection;
  reviewId?: number;
}) {
  // A link from the workbench expands exactly one live request. It must
  // never select it for batch processing or confirm a decision.
  const [expanded, setExpanded] = React.useState<Set<number>>(() => new Set(reviewId ? [reviewId] : []));
  const target = React.useRef<HTMLButtonElement>(null);
  React.useEffect(() => {
    if (reviewId) target.current?.focus();
  }, [reviewId]);
  const selectedCount = selection ? rows.filter((row) => selection.selected.has(row.id)).length : 0;
  let allChecked: boolean | "indeterminate" = selectedCount > 0 ? "indeterminate" : false;
  if (selectedCount > 0 && selectedCount === rows.length) allChecked = true;
  const prefix = React.useId();
  function toggle(id: number) {
    setExpanded((prev) => {
      const next = new Set(prev);
      if (next.has(id)) next.delete(id);
      else next.add(id);
      return next;
    });
  }
  return (
    <fieldset aria-label={label} className="min-w-0 divide-y">
      {selection && (
        <label htmlFor={`${prefix}-all`} className="flex items-center gap-3 p-3 text-sm">
          <Checkbox
            id={`${prefix}-all`}
            checked={allChecked}
            disabled={busy || !rows.length}
            onCheckedChange={selection.toggleAll}
          />
          {t("Select all {count} pending requests", { count: rows.length })}
        </label>
      )}
      {rows.map((row) => {
        const open = expanded.has(row.id);
        const panelID = `${prefix}-${row.id}`;
        const checked = selectedForRow(selection, row.id);
        return (
          <article key={row.id} className={cn("min-w-0", checked && "bg-primary/5")}>
            <div className="flex items-start gap-2 p-3 sm:gap-3">
              {selection && (
                <Checkbox
                  className="mt-2"
                  aria-label={`${t("Select approval #{id}", { id: row.id })} · ${approvalOrigin(row)}`}
                  checked={!!checked}
                  disabled={busy || row.status !== "pending"}
                  onCheckedChange={() => selection.toggle(row.id)}
                />
              )}
              <div className="min-w-0 flex-1">
                <button
                  type="button"
                  ref={reviewId === row.id ? target : undefined}
                  data-approval-id={row.id}
                  className="flex w-full min-w-0 gap-2 rounded-md text-start focus-visible:outline-2 focus-visible:outline-ring"
                  aria-expanded={open}
                  aria-controls={open ? panelID : undefined}
                  onClick={() => toggle(row.id)}
                >
                  {open ? (
                    <ChevronDownIcon className="mt-1 size-4 shrink-0" />
                  ) : (
                    <ChevronRightIcon className="mt-1 size-4 shrink-0" />
                  )}
                  <span className="sr-only">
                    {open ? t("Collapse approval #{id}", { id: row.id }) : t("Expand approval #{id}", { id: row.id })}
                  </span>
                  <ApprovalSummary row={row} compact />
                </button>
                <div className="mt-2 flex flex-wrap items-center gap-2 pl-6 text-xs">
                  <RiskBadge risk={row.risk} />
                  <StatusBadge status={row.status} />
                  {row.status !== "pending" && (
                    <>
                      <DecidedByBadge row={row} />
                      <span>
                        {t("Final action: {action}", {
                          action: approvedAction(row),
                        })}
                      </span>
                      <span>
                        {t("Execution result:")}{" "}
                        {row.execution_status ? executionLabels[row.execution_status] : t("Unknown")}
                      </span>
                    </>
                  )}
                  <ApprovalOrigin row={row} />
                  <span className="text-muted-foreground">
                    {t("Requested at")} {formatShortDateTime(row.created_at, { empty: "—" })}
                  </span>
                  {row.decided_at && (
                    <span className="text-muted-foreground">
                      {t("Decided at")} {formatShortDateTime(row.decided_at)}
                    </span>
                  )}
                </div>
              </div>
              <div className="hidden min-w-0 max-w-[35%] text-sm lg:block">
                <MatchCell row={row} />
              </div>
            </div>
            {open && (
              <section id={panelID} aria-label={t("Approval details #{id}", { id: row.id })}>
                <ApprovalDetail
                  row={row}
                  busy={busy}
                  decide={decide}
                  decideSimilar={decideSimilar}
                  revision={revision}
                />
              </section>
            )}
          </article>
        );
      })}
    </fieldset>
  );
}

export function ApprovalRecords({
  taskId,
  onRefresh,
}: {
  taskId?: string;
  onRefresh?: (invalidate?: boolean) => Promise<void>;
}) {
  const [state, dispatch] = React.useReducer(approvalRecordsReducer, initialApprovalRecordsState);
  const { filter, pagination, batch } = state;
  const { page, size: pageSize } = pagination;
  const history = useSnapshot(JSON.stringify([taskId, page, pageSize, filter]), (signal) =>
    taskId
      ? api.interceptTaskPage(taskId, page, pageSize, filter, signal)
      : api.interceptHistoryPage(page, pageSize, filter, signal),
  );
  const globalQueue = useApprovalQueue();
  // A task review reads just its own queue and is independent of sidebar count failures.
  const taskQueue = useSnapshot(taskId ?? null, async (signal) => ({
    pending: await api.interceptPending(signal, taskId),
  }));
  const queue = taskId === undefined ? globalQueue : taskQueue;
  const rows = history.value?.items ?? [];
  const total = history.value?.total ?? 0;
  const pendingRows = queue.value?.pending ?? [];
  const error = history.error?.message;
  const pendingError = queue.error ? queue.error.message || t("Unavailable") : undefined;
  const loading = !history.value && !error;
  const refreshing = history.refreshing || queue.refreshing;
  const [revision, bumpRevision] = React.useReducer((v) => v + 1, 0);
  const deciding = state.requests.decide.pending;
  const selected = state.selection;
  const batchDecision = batch.decision;
  const decisionLock = React.useRef(false);
  const filterID = React.useId();
  const filtered = Boolean(filter.status || filter.decision_source || filter.decided_by);
  const [receipts, setReceipts] = React.useState<Receipt[]>([]);
  const [sandboxNote, setSandboxNote] = React.useState(false);
  const [review, setReview] = React.useState<InterceptDetail[]>([]);
  const root = React.useRef<HTMLDivElement>(null);
  const nextFocus = React.useRef<number | null>(null);
  React.useEffect(() => {
    const next = nextFocus.current;
    if (next === null || deciding || queue.refreshing) return;
    nextFocus.current = null;
    const buttons = root.current?.querySelectorAll<HTMLButtonElement>("[data-pending] [data-approval-id]");
    (buttons?.[Math.min(next, buttons.length - 1)] ?? root.current?.querySelector("h1"))?.focus();
  }, [deciding, queue.refreshing]);
  const changeFilter = (next: InterceptApprovalFilter) => dispatch({ type: "filterChanged", filter: next });
  const reload = async (invalidate = false) => {
    bumpRevision();
    await Promise.all([
      globalQueue.refresh(invalidate),
      taskQueue.refresh(invalidate),
      history.refresh(invalidate),
      onRefresh?.(invalidate),
    ]);
  };

  const historyById = new Map(rows.map((row) => [row.id, row]));
  const pending: InterceptApprovalRow[] = pendingRows
    .filter((row) => !taskId || row.task_id === taskId)
    .map((row) => ({
      conv_title: "",
      conv_agent_key: "",
      rule_name: row.rule_id ? t("Rule #{id}", { id: row.rule_id }) : "",
      ...historyById.get(row.id),
      ...row,
    }));
  // Only rows still in the pending queue count as selected.
  const selectedRows = pending.filter((row) => selected.has(row.id));
  const missingRisk = selectedRows.some((row) => !row.risk);
  const selectedHigh = selectedRows.filter((row) => row.risk?.level === "high").length;
  const reviewCurrent =
    !queue.error &&
    review.length > 0 &&
    review.length === selectedRows.length &&
    review.every((detail) => {
      const row = selectedRows.find((item) => item.id === detail.id);
      return !!row && isCurrentRequest(row, detail);
    });
  const selection: Selection = {
    selected,
    toggle: (id) => dispatch({ type: "selection/toggled", id }),
    toggleAll: () =>
      dispatch(
        selectedRows.length === pending.length
          ? { type: "selection/cleared" }
          : { type: "selection/set", ids: pending.map((row) => row.id) },
      ),
  };

  async function beginReview(decision: "allowed" | "denied") {
    if (decisionLock.current) return;
    decisionLock.current = true;
    dispatch({ type: "request/started", key: "decide" });
    try {
      const details = await readApprovals(
        selectedRows.map((row) => row.id),
        readDetail,
      );
      if (!selectedRows.every((row) => isCurrentRequest(row, details.get(row.id)))) {
        toast.error(t("Request changed. Review it again."));
        void reload(true);
        return;
      }
      setReview(selectedRows.flatMap((row) => details.get(row.id) ?? []));
      dispatch({ type: "batchChanged", patch: { decision } });
    } finally {
      decisionLock.current = false;
      dispatch({ type: "request/finished", key: "decide" });
    }
  }

  const save = async (details: InterceptDetail[], decision: "allowed" | "denied", single = false) => {
    if (!details.length || decisionLock.current) return;
    decisionLock.current = true;
    dispatch({ type: "request/started", key: "decide" });
    try {
      const ids = details.map((row) => row.id);
      const fresh = await readApprovals(ids, readDetail);
      if (!details.every((row) => isCurrentRequest(row, fresh.get(row.id)))) {
        toast.error(t("Request changed. Review it again."));
        return;
      }
      const result = await submitApprovals(
        ids,
        decision,
        single
          ? async ([id], choice) => {
              const response = await api.interceptDecide(id, choice, fresh.get(id)?.review_revision);
              return {
                ...response,
                decided: response.ok ? 1 : 0,
                failed: response.ok ? 0 : 1,
                results: [{ id, ok: response.ok }],
              };
            }
          : (chunk, choice) => {
              const versions: Record<number, string> = {};
              for (const id of chunk) {
                const revision = fresh.get(id)?.review_revision;
                if (revision) versions[id] = revision;
              }
              return api.interceptBatchDecide(chunk, choice, Object.keys(versions).length ? versions : undefined);
            },
        readDetail,
      );
      setReceipts(result.receipts);
      setSandboxNote(result.sandboxNote);
      const pendingRetry = result.receipts.filter((r) => r.outcome === "pending").map((r) => r.id);
      const remaining = single ? [...selected].filter((id) => !ids.includes(id)) : [];
      dispatch({ type: "selection/set", ids: [...remaining, ...pendingRetry] });
      if (result.receipts.every((r) => r.outcome === "saved")) {
        toast.success(approvalMessage(decision === "allowed", result.sandboxNote));
        const index = pending.findIndex((row) => ids.includes(row.id));
        if (index >= 0) nextFocus.current = index;
      } else toast.warning(t("Check the individual receipts before retrying."));
    } finally {
      dispatch({ type: "batchChanged", patch: { decision: null } });
      setReview([]);
      void reload(true);
      decisionLock.current = false;
      dispatch({ type: "request/finished", key: "decide" });
    }
  };
  const decide: Decide = (row, decision) => save([row], decision, true);
  const decideSimilar: DecideSimilar = async (row, decision) => {
    const signature = (r: { tool_name?: string; tool_input?: Record<string, unknown>; targets?: unknown }) =>
      `${r.tool_name ?? ""}|${JSON.stringify(r.tool_input ?? {})}|${JSON.stringify(r.targets ?? [])}`;
    const key = signature(row);
    const similar = pending.filter((p) => p.id !== row.id && signature(p) === key);
    if (similar.length === 0) {
      toast.info(t("No similar pending requests."));
      return;
    }
    const details = await readApprovals(
      similar.map((p) => p.id),
      readDetail,
    );
    const list = Array.from(details.values());
    if (list.length !== similar.length) {
      toast.error(t("Some similar requests changed. Review them again."));
      return;
    }
    await save(list, decision, false);
  };
  const groups = new Map<string, InterceptDetail[]>();
  for (const item of review) {
    const label = [approvalOrigin(item), approvalLifetime(item), approvalDeadline(item)].join(" · ");
    const group = groups.get(label) ?? [];
    group.push(item);
    groups.set(label, group);
  }
  const [reviewParam] = useQueryState("review", "");
  const reviewId =
    !taskId && /^[1-9]\d*$/.test(reviewParam) && Number.isSafeInteger(Number(reviewParam))
      ? Number(reviewParam)
      : undefined;
  const requested = reviewId && pending.some((row) => row.id === reviewId) ? reviewId : undefined;
  const title = taskId ? t("Interception approval") : t("Approval records");
  function selectedRiskLabel() {
    if (missingRisk) return t("Risk unknown");
    if (selectedHigh) return t("{count} of them are high risk.", { count: selectedHigh });
    return t("None of them is high risk.");
  }
  return (
    <div ref={root} className="flex min-w-0 flex-col gap-5">
      <div className="flex flex-wrap items-center justify-between gap-3">
        <div className="flex items-center gap-2">
          <ClipboardListIcon className="size-5 text-muted-foreground" />
          <h1 tabIndex={-1} className="font-semibold text-xl">
            {title}
          </h1>
          {!pendingError && pending.length ? (
            <Badge variant="secondary">{t("{count} pending", { count: pending.length })}</Badge>
          ) : null}
        </div>
        <Button variant="outline" size="sm" onClick={() => void reload()} disabled={refreshing}>
          <RefreshCwIcon data-icon="inline-start" className={cn(refreshing && "animate-spin")} />
          {t("Refresh")}
        </Button>
      </div>
      <p className="text-muted-foreground text-sm">
        {t(
          "Expand a record to view the tool request and approval decision, along with the context and execution result at the time.",
        )}
      </p>
      {pendingError ? (
        <Alert variant="destructive">
          <AlertDescription>
            {t("Failed to load pending approvals: {error}. Click Refresh to retry.", { error: pendingError })}
          </AlertDescription>
        </Alert>
      ) : null}
      <div className="text-muted-foreground text-xs">
        {taskId ? t("Task #{id}", { id: taskId }) : t("All companies")} · {t("Pending approvals")} ·{" "}
        {snapshotLabel(queue)}
      </div>
      <div role="status" aria-live="polite" className="empty:hidden">
        {receipts.length > 0 && (
          <div className="space-y-2 rounded-lg border p-3 text-sm">
            <strong>{t("Decision receipts")}</strong>
            {sandboxNote && <p>{approvalMessage(true, true)}</p>}
            <ul className="max-h-48 overflow-y-auto">
              {receipts.map((r) => (
                <li key={r.id}>
                  #{r.id} · {receiptLabel(r)}
                </li>
              ))}
            </ul>
          </div>
        )}
      </div>
      {reviewId &&
      queue.value?.pending &&
      !pendingError &&
      !requested &&
      !receipts.some((row) => row.id === reviewId) ? (
        <p role="status" className="rounded-md border bg-muted/30 px-3 py-2 text-sm">
          {t("Request #{id} is no longer in the pending queue.", { id: reviewId })}
        </p>
      ) : null}
      {pending.length ? (
        <section data-pending className="overflow-hidden rounded-xl border">
          <div className="flex items-center gap-2 border-b bg-muted/40 px-4 py-3 font-medium text-sm">
            <ShieldAlertIcon className="size-4" />
            {t("Pending ({count})", { count: pending.length })}
            <span className="text-muted-foreground text-xs">{t("expand to allow or deny")}</span>
          </div>
          <ApprovalTable
            key={reviewId ?? "queue"}
            reviewId={requested}
            rows={pending}
            busy={deciding || !!pendingError}
            decide={decide}
            decideSimilar={decideSimilar}
            revision={revision}
            label={t("Pending approvals")}
            selection={selection}
          />
          <div className="flex flex-wrap items-center justify-between gap-2 border-t px-4 py-3 text-sm">
            <span className="text-muted-foreground">{t("{count} selected", { count: selectedRows.length })}</span>
            <div className="flex flex-wrap gap-2">
              <Button
                size="sm"
                disabled={deciding || !!pendingError || !selectedRows.length}
                onClick={() => void beginReview("allowed")}
              >
                <CheckIcon data-icon="inline-start" />
                {t("Approve selected")}
              </Button>
              <Button
                size="sm"
                variant="destructive"
                disabled={deciding || !!pendingError || !selectedRows.length}
                onClick={() => void beginReview("denied")}
              >
                <XIcon data-icon="inline-start" />
                {t("Deny selected")}
              </Button>
            </div>
          </div>
        </section>
      ) : null}
      {taskId && <DestinationPins scope={{ kind: "tasks", id: taskId }} />}
      <AlertDialog
        open={batchDecision != null}
        onOpenChange={(open) => {
          if (!open && !deciding) dispatch({ type: "batchChanged", patch: { decision: null } });
        }}
      >
        <AlertDialogContent className="max-h-[88dvh] overflow-y-auto">
          <AlertDialogHeader>
            <AlertDialogTitle>
              {batchDecision === "denied"
                ? t("Deny {count} request(s)?", { count: selectedRows.length })
                : t("Approve {count} request(s)?", { count: selectedRows.length })}
            </AlertDialogTitle>
            <AlertDialogDescription>
              {selectedRiskLabel()} {t("Check each scope before confirming. Execution is tracked separately.")}
            </AlertDialogDescription>
          </AlertDialogHeader>
          {!reviewCurrent && <p role="alert">{t("Request changed. Review it again.")}</p>}
          {[...groups].map(([label, items]) => (
            <section key={label} className="space-y-2">
              <h3 className="font-medium text-sm">{label}</h3>
              {items.map((item) => (
                <div key={item.id} className="space-y-1 rounded-lg border p-2">
                  <ApprovalSummary row={item} />
                  <RiskBadge risk={selectedRows.find((row) => row.id === item.id)?.risk} />
                  <p className="whitespace-pre-wrap text-xs [overflow-wrap:anywhere]">{item.reason}</p>
                  <pre className="whitespace-pre-wrap text-xs [overflow-wrap:anywhere]">
                    {JSON.stringify(item.tool_input, null, 2)}
                  </pre>
                </div>
              ))}
            </section>
          ))}
          <AlertDialogFooter>
            <AlertDialogCancel disabled={deciding}>{t("Cancel")}</AlertDialogCancel>
            <AlertDialogAction
              variant={batchDecision === "denied" ? "destructive" : "default"}
              disabled={deciding || !reviewCurrent}
              onClick={(event) => {
                event.preventDefault();
                if (batchDecision && reviewCurrent) void save(review, batchDecision);
              }}
            >
              {batchDecision === "denied" ? t("Deny selected") : t("Approve selected")}
            </AlertDialogAction>
          </AlertDialogFooter>
        </AlertDialogContent>
      </AlertDialog>
      <section className="overflow-hidden rounded-xl border">
        <h2 className="p-4 font-semibold">
          {t("Approval records")} · {snapshotLabel(history)}
        </h2>
        <div className="px-4 pb-4">
          <FieldGroup className="flex-row flex-wrap items-end gap-3" aria-label={t("Approval record filters")}>
            <Field className="w-full sm:w-40">
              <FieldLabel htmlFor={`${filterID}-status`}>{t("Approval status")}</FieldLabel>
              <Select
                value={filter.status ?? "all"}
                onValueChange={(value) =>
                  changeFilter({
                    ...filter,
                    status: value === "all" ? undefined : (value as InterceptApprovalFilter["status"]),
                  })
                }
              >
                <SelectTrigger id={`${filterID}-status`}>
                  <SelectValue />
                </SelectTrigger>
                <SelectContent>
                  <SelectGroup>
                    <SelectItem value="all">{t("All statuses")}</SelectItem>
                    <SelectItem value="denied">{t("Denied")}</SelectItem>
                    <SelectItem value="pending">{t("Pending approval")}</SelectItem>
                    <SelectItem value="allowed">{t("Allowed")}</SelectItem>
                    <SelectItem value="timeout">{t("Timed out")}</SelectItem>
                  </SelectGroup>
                </SelectContent>
              </Select>
            </Field>
            <Field className="w-full sm:w-40">
              <FieldLabel htmlFor={`${filterID}-source`}>{t("Decision source")}</FieldLabel>
              <Select
                value={filter.decision_source ?? "all"}
                onValueChange={(value) =>
                  changeFilter({
                    ...filter,
                    decision_source:
                      value === "all" ? undefined : (value as InterceptApprovalFilter["decision_source"]),
                  })
                }
              >
                <SelectTrigger id={`${filterID}-source`}>
                  <SelectValue />
                </SelectTrigger>
                <SelectContent>
                  <SelectGroup>
                    <SelectItem value="all">{t("All sources")}</SelectItem>
                    <SelectItem value="model">{t("Model decision")}</SelectItem>
                    <SelectItem value="rule">{t("Rule decision")}</SelectItem>
                    <SelectItem value="target">{t("Destination approval")}</SelectItem>
                    <SelectItem value="unknown">{t("Unknown source")}</SelectItem>
                  </SelectGroup>
                </SelectContent>
              </Select>
            </Field>
            <Field className="w-full sm:w-40">
              <FieldLabel htmlFor={`${filterID}-decided-by`}>{t("Decided by")}</FieldLabel>
              <Select
                value={filter.decided_by ?? "all"}
                onValueChange={(value) =>
                  changeFilter({
                    ...filter,
                    decided_by: value === "all" ? undefined : (value as InterceptApprovalFilter["decided_by"]),
                  })
                }
              >
                <SelectTrigger id={`${filterID}-decided-by`}>
                  <SelectValue />
                </SelectTrigger>
                <SelectContent>
                  <SelectGroup>
                    <SelectItem value="all">{t("All actors")}</SelectItem>
                    <SelectItem value="model">{t("AI-decided")}</SelectItem>
                    <SelectItem value="human">{t("Human")}</SelectItem>
                    <SelectItem value="rule">{t("Rule")}</SelectItem>
                    <SelectItem value="system">{t("System")}</SelectItem>
                  </SelectGroup>
                </SelectContent>
              </Select>
            </Field>
            {filtered ? (
              <Button variant="ghost" size="sm" onClick={() => changeFilter({})}>
                {t("Clear filters")}
              </Button>
            ) : null}
          </FieldGroup>
          {error ? (
            <Alert variant="destructive">
              <AlertDescription>
                {t("Failed to load records: {error}. Click Refresh to retry.", { error })}
              </AlertDescription>
            </Alert>
          ) : null}
        </div>
        <div className="border-b px-4 py-3 font-medium text-sm">
          {filtered ? t("Filtered results ({total})", { total }) : t("All records ({total})", { total })}
        </div>
        {loading ? (
          <div className="flex flex-col gap-3 p-4">
            <Skeleton className="h-10 w-full" />
            <Skeleton className="h-10 w-full" />
            <Skeleton className="h-10 w-full" />
          </div>
        ) : null}
        {!loading && !rows.length && !error ? (
          <Empty>
            <EmptyHeader>
              <EmptyMedia variant="icon">
                <ClipboardListIcon />
              </EmptyMedia>
              <EmptyTitle>
                {filtered ? t("No approval records match the filters") : t("No approval records")}
              </EmptyTitle>
              <EmptyDescription>
                {filtered
                  ? t(
                      "Adjust the approval status, decision source or deciding actor, or clear the filters to see all records.",
                    )
                  : t("Records will appear here once a rule or model makes an approval decision.")}
              </EmptyDescription>
            </EmptyHeader>
          </Empty>
        ) : null}
        {rows.length ? (
          <ApprovalTable
            rows={rows}
            busy={deciding || !!error || !!pendingError}
            decide={decide}
            revision={revision}
            label={t("Approval record list")}
          />
        ) : null}
        {!loading && !error ? (
          <TablePagination
            page={page}
            pageSize={pageSize}
            total={total}
            onPageChange={(next) => dispatch({ type: "pagination/pageChanged", page: next })}
            onPageSizeChange={(size) => dispatch({ type: "pagination/sizeChanged", size })}
            pageSizeOptions={[10, 20, 50]}
          />
        ) : null}
      </section>
    </div>
  );
}
