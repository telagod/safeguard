"use client";

import * as React from "react";

import Link from "next/link";
import { useRouter } from "next/navigation";

import {
  ArrowDownIcon,
  ArrowUpIcon,
  ArrowUpRightIcon,
  ChevronRightIcon,
  Loader2Icon,
  MessageSquareIcon,
} from "lucide-react";
import { toast } from "sonner";

import { StatusBadge } from "@/components/status-badge";
import { Badge } from "@/components/ui/badge";
import { Button } from "@/components/ui/button";
import { Select, SelectContent, SelectGroup, SelectItem, SelectTrigger } from "@/components/ui/select";
import { snapshotLabel, useSnapshot } from "@/hooks/use-snapshot";
import { intlLocale, t } from "@/i18n";
import { api } from "@/lib/api";
import { useStoredSortPreference } from "@/lib/sort-preference";
import { statusMeta } from "@/lib/status";
import type { Finding, FindingStatus } from "@/lib/types";
import { cn } from "@/lib/utils";

import { FINDING_STATUSES, ReportStateBadge, VerificationBadge } from "../../../findings/_components/findings-table";
import type { TaskTab } from "../_components/task-navigation";
import {
  canUpdateTaskFinding,
  type TaskFindingFilter,
  taskFindingHref,
  taskFindingLists,
} from "../_state/task-findings";

const FINDING_SORT_FIELDS = ["time"] as const;
const FINDING_SORT_PREFERENCE_KEY = "safeguard_task_findings_sort";
const FILTERS = [
  { id: "all", label: t("All") },
  { id: "pending", label: t("Pending") },
  { id: "severe", label: t("High and critical") },
] as const;

function findingLabel(finding: Omit<Finding, "vulnclass"> & { vulnclass?: string | null }): string {
  return finding.name?.trim() || finding.vulnclass?.trim() || t("Uncategorized");
}

function FindingEvidence({ finding }: { finding: Omit<Finding, "evidence"> & { evidence?: string | null } }) {
  return (
    <div className="grid min-w-0 @3xl/findings:grid-cols-[minmax(0,2fr)_minmax(12rem,1fr)] gap-4 rounded-md bg-muted/40 p-3 text-sm [overflow-wrap:anywhere]">
      <div className="min-w-0 space-y-1.5">
        <h3 className="font-medium">{t("Evidence / PoC")}</h3>
        {finding.evidence?.trim() ? (
          <pre className="max-h-72 overflow-auto whitespace-pre-wrap rounded-md border bg-background p-3 font-mono text-xs">
            {finding.evidence}
          </pre>
        ) : (
          <p className="text-muted-foreground">{t("No evidence supplied")}</p>
        )}
        {finding.assets?.length ? (
          <div className="flex flex-wrap gap-1.5 text-xs">
            {finding.assets.map((asset) => (
              <code key={asset.id} className="max-w-full">
                {asset.type} · {asset.label}
              </code>
            ))}
          </div>
        ) : null}
      </div>
      <div className="min-w-0 space-y-2">
        <div className="flex flex-wrap items-center gap-2">
          <h3 className="font-medium">{t("Verification")}</h3>
          <VerificationBadge finding={finding} showMissing />
        </div>
        {finding.verification_note && <p className="whitespace-pre-wrap">{finding.verification_note}</p>}
        {finding.evidence_version != null && (
          <p className="text-muted-foreground text-xs">
            {t("Evidence version")} · {finding.evidence_version}
          </p>
        )}
        {finding.verification_evidence_version != null && (
          <p className="text-muted-foreground text-xs">
            {t("Evidence version at verification")} · {finding.verification_evidence_version}
          </p>
        )}
        {finding.confidence_rationale && (
          <div>
            <h4 className="text-muted-foreground text-xs">{t("Confidence rationale")}</h4>
            <p className="whitespace-pre-wrap">{finding.confidence_rationale}</p>
          </div>
        )}
        {finding.counterevidence && (
          <div>
            <h4 className="text-muted-foreground text-xs">{t("Counterevidence")}</h4>
            <p className="whitespace-pre-wrap">{finding.counterevidence}</p>
          </div>
        )}
        {finding.finding_id && (
          <div className="flex flex-wrap items-center gap-2">
            <span className="text-muted-foreground text-xs">{t("Report stage")}</span>
            <ReportStateBadge state={finding.report_state} />
          </div>
        )}
        {finding.report_stale && (
          <p className="text-amber-800 text-xs dark:text-amber-200">
            {t("Traffic evidence has changed; the detailed report is pending an update.")}
          </p>
        )}
      </div>
    </div>
  );
}

function Row({
  f,
  contextTaskId,
  onStatus,
  saving,
  onChat,
  chatting,
}: {
  f: Finding;
  contextTaskId: string;
  onStatus: (f: Finding, next: FindingStatus) => void;
  saving?: FindingStatus;
  onChat: (f: Finding) => void;
  chatting: boolean;
}) {
  const [open, setOpen] = React.useState(false);
  const href = taskFindingHref(f, contextTaskId);
  const label = findingLabel(f);
  return (
    <li className="cv-row min-w-0 space-y-2 px-3 py-2 text-sm transition-colors hover:bg-muted/25">
      <div className="flex min-w-0 @3xl/findings:flex-row flex-col @3xl/findings:items-start @3xl/findings:gap-3 gap-1">
        <button
          type="button"
          onClick={() => setOpen((o) => !o)}
          aria-expanded={open}
          className="flex min-w-0 flex-1 items-start gap-2 rounded-md text-left focus-visible:ring-2 focus-visible:ring-ring"
        >
          <ChevronRightIcon
            className={cn("mt-0.5 size-3.5 shrink-0 text-muted-foreground transition-transform", open && "rotate-90")}
          />
          <span className="flex min-w-0 flex-1 flex-col gap-1">
            <span className="flex min-w-0 flex-wrap items-center gap-1.5">
              <StatusBadge domain="severity" value={f.severity} className="shrink-0" />
              <span className="min-w-0 font-medium text-[13px] leading-snug [overflow-wrap:anywhere]">{label}</span>
              {f.inherited && (
                <Badge variant="outline" className="max-w-full whitespace-normal text-[10px]">
                  {t("Source #{id} · read-only", { id: f.source_task_id ?? f.task_id ?? "—" })}
                </Badge>
              )}
            </span>
            {f.summary && (
              <span
                className={cn(
                  "text-muted-foreground text-xs leading-snug [overflow-wrap:anywhere]",
                  !open && "line-clamp-1",
                )}
              >
                {f.summary}
              </span>
            )}
            <span className="flex min-w-0 flex-wrap items-center gap-x-2.5 gap-y-0.5 text-[11px] text-muted-foreground tabular-nums">
              {!open && <VerificationBadge finding={f} />}
              <span>{t("Traffic evidence {count}", { count: f.traffic_count ?? 0 })}</span>
              {!open &&
                f.assets?.slice(0, 2).map((asset) => (
                  <code
                    key={asset.id}
                    className="max-w-40 truncate rounded bg-muted/70 px-1 py-px font-mono text-[10px]"
                    title={`${asset.type} · ${asset.label}`}
                  >
                    {asset.label}
                  </code>
                ))}
              {!open && f.assets && f.assets.length > 2 && <span>+{f.assets.length - 2}</span>}
              <time dateTime={f.ts}>{new Date(f.ts).toLocaleString(intlLocale)}</time>
            </span>
          </span>
        </button>
        <div className="flex @3xl/findings:shrink-0 flex-wrap items-center gap-1.5 @3xl/findings:pl-0 pl-6">
          {canUpdateTaskFinding(f, contextTaskId) ? (
            <Select
              value={saving ?? f.status}
              onValueChange={(v) => onStatus(f, v as FindingStatus)}
              disabled={Boolean(saving)}
            >
              <SelectTrigger
                size="sm"
                className="h-7 w-auto border-none px-1 shadow-none"
                aria-label={`${t("Review status")} · ${label} · ${statusMeta("finding", saving ?? f.status).label}`}
              >
                <StatusBadge domain="finding" value={saving ?? f.status} />
              </SelectTrigger>
              <SelectContent position="popper" align="end">
                <SelectGroup>
                  {FINDING_STATUSES.map((st) => (
                    <SelectItem key={st} value={st}>
                      {statusMeta("finding", st).label}
                    </SelectItem>
                  ))}
                </SelectGroup>
              </SelectContent>
            </Select>
          ) : (
            <StatusBadge domain="finding" value={f.status} />
          )}
          {href && (
            <>
              <Button type="button" size="sm" variant="ghost" disabled={chatting} onClick={() => onChat(f)}>
                {chatting ? <Loader2Icon className="animate-spin" /> : <MessageSquareIcon />}
                {t("Chat")}
              </Button>
              <Button asChild size="sm" variant="ghost">
                <Link prefetch={false} href={href} title={t("View weakness details")}>
                  {t("Details")} <ArrowUpRightIcon />
                </Link>
              </Button>
            </>
          )}
        </div>
      </div>
      {open && <FindingEvidence finding={f} />}
    </li>
  );
}

export function FindingsTab({ taskId, onNavigate }: { taskId: string; onNavigate: (tab: TaskTab) => void }) {
  const router = useRouter();
  const snapshot = useSnapshot(taskId, (signal) => api.findings(taskId, undefined, signal), 3000);
  const [filter, setFilter] = React.useState<TaskFindingFilter>("all");
  const [saving, setSaving] = React.useState<Record<string, FindingStatus>>({});
  const [chattingId, setChattingId] = React.useState<string | null>(null);
  const chatRequest = React.useRef(0);
  React.useEffect(() => {
    return () => {
      chatRequest.current++;
    };
  }, []);
  const [sortPreference, setSortPreference] = useStoredSortPreference(
    FINDING_SORT_PREFERENCE_KEY,
    FINDING_SORT_FIELDS,
    "time",
    "desc",
  );
  const lists = React.useMemo(
    () => taskFindingLists(snapshot.value ?? [], taskId, sortPreference.direction),
    [snapshot.value, taskId, sortPreference.direction],
  );

  async function onStatus(f: Finding, next: FindingStatus) {
    const id = f.finding_id;
    if (!id || !canUpdateTaskFinding(f, taskId) || saving[id] || next === f.status) return;
    setSaving((current) => ({ ...current, [id]: next }));
    try {
      await api.setFindingStatus(id, next);
      toast.success(t('Marked as "{status}"', { status: statusMeta("finding", next).label }));
      await snapshot.refresh(true);
    } catch (e) {
      toast.error(t("Update failed: {error}", { error: (e as Error).message }));
    } finally {
      setSaving((current) => {
        const remaining = { ...current };
        delete remaining[id];
        return remaining;
      });
    }
  }

  async function onChat(f: Finding) {
    if (!f.finding_id) return;
    const request = ++chatRequest.current;
    setChattingId(f.finding_id);
    try {
      const res = await api.startFindingChat(f.finding_id);
      if (request === chatRequest.current) router.push(`/chat?c=${res.conversation.id}`);
    } catch (e) {
      if (request === chatRequest.current) toast.error((e as Error).message);
    } finally {
      if (request === chatRequest.current) setChattingId(null);
    }
  }

  const ascending = sortPreference.direction === "asc";
  const items = lists[filter];
  return (
    <section className="@container/findings min-w-0" aria-label={t("Weaknesses")}>
      {snapshot.error && (
        <div role="alert" className="flex flex-wrap items-center gap-2 pb-3 text-destructive text-sm">
          {t("Failed to load task weaknesses: {error}", { error: snapshotLabel(snapshot) })}
          <Button size="sm" variant="outline" disabled={snapshot.refreshing} onClick={() => void snapshot.refresh()}>
            {t("Retry")}
          </Button>
        </div>
      )}
      {!snapshot.value && !snapshot.error && (
        <p role="status" className="py-12 text-center text-muted-foreground text-sm">
          {t("Loading…")}
        </p>
      )}
      {snapshot.value && lists.all.length === 0 && !snapshot.error && (
        <div className="flex flex-col items-center gap-3 py-14 text-center">
          <h2 className="font-medium">{t("No findings yet")}</h2>
          <p className="max-w-md text-muted-foreground">
            {t("No confirmed findings yet for this task or its directly linked tasks.")}
          </p>
          <div className="flex flex-wrap justify-center gap-2">
            <Button size="sm" onClick={() => onNavigate("overview")}>
              {t("View progress")}
            </Button>
            <Button size="sm" variant="outline" onClick={() => onNavigate("sessions")}>
              {t("Sessions")}
            </Button>
          </div>
        </div>
      )}
      {lists.all.length > 0 && (
        <div className="overflow-hidden rounded-lg border border-border bg-card">
          <div className="flex flex-wrap items-center justify-between gap-2 border-border/70 border-b bg-muted/25 px-2.5 py-1.5">
            <fieldset
              aria-label={t("Findings")}
              className="flex min-w-0 flex-wrap items-center gap-0.5 rounded-md border border-border/60 bg-muted/50 p-0.5"
            >
              {FILTERS.map(({ id, label }) => (
                <Button
                  key={id}
                  size="xs"
                  variant="ghost"
                  aria-pressed={id === filter}
                  className={cn(
                    "h-6 gap-1 rounded-[4px] px-2 text-[11.5px] text-muted-foreground",
                    id === filter && "bg-background font-medium text-foreground shadow-[0_1px_1px_rgb(0_0_0/0.06)]",
                  )}
                  onClick={() => setFilter(id)}
                >
                  {label}
                  <span className="text-[10.5px] text-muted-foreground tabular-nums">{lists[id].length}</span>
                </Button>
              ))}
            </fieldset>
            <div className="flex flex-wrap items-center gap-1 text-muted-foreground">
              <Button
                size="xs"
                variant="ghost"
                className="h-6 text-[11.5px]"
                aria-label={
                  ascending
                    ? t("Discovery time currently ascending, click to toggle sort direction")
                    : t("Discovery time currently descending, click to toggle sort direction")
                }
                onClick={() =>
                  setSortPreference((current) => ({
                    field: "time",
                    direction: current.direction === "asc" ? "desc" : "asc",
                  }))
                }
              >
                {t("Discovery time")}
                {ascending ? <ArrowUpIcon className="size-3" /> : <ArrowDownIcon className="size-3" />}
              </Button>
              <Button size="xs" variant="ghost" className="h-6 text-[11.5px]" asChild>
                <Link prefetch={false} href={`/function/findings?view=inbox&task=${encodeURIComponent(taskId)}`}>
                  {t("Open in all findings")} <ArrowUpRightIcon className="size-3" />
                </Link>
              </Button>
            </div>
          </div>
          <ul className="divide-y divide-border/60">
            {items.map((f) => (
              <Row
                key={`${f.source_task_id ?? f.task_id}:${f.id}`}
                f={f}
                contextTaskId={taskId}
                onStatus={onStatus}
                saving={f.finding_id ? saving[f.finding_id] : undefined}
                onChat={onChat}
                chatting={Boolean(f.finding_id && chattingId === f.finding_id)}
              />
            ))}
          </ul>
          {!items.length && (
            <div className="flex flex-wrap items-center justify-center gap-2 py-10 text-muted-foreground text-xs">
              {t("No matching findings.")}
              <Button size="xs" variant="outline" onClick={() => setFilter("all")}>
                {t("Clear filters")}
              </Button>
            </div>
          )}
        </div>
      )}
    </section>
  );
}
