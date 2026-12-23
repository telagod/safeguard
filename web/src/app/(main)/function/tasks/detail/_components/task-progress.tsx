"use client";

import { ArrowRightIcon } from "lucide-react";

import { StatusBadge } from "@/components/status-badge";
import { Button } from "@/components/ui/button";
import { Progress } from "@/components/ui/progress";
import { intlLocale, t } from "@/i18n";
import { formatShortDateTime } from "@/lib/format";
import type { Finding, Stats, Task, TaskNode } from "@/lib/types";
import { cn } from "@/lib/utils";

import type { TaskTab } from "./task-navigation";

function intentSummary(payload?: string | null): string {
  if (!payload) return "";
  const trimmed = payload.trim();
  if (trimmed.startsWith("{")) {
    try {
      const parsed = JSON.parse(trimmed) as { summary?: unknown; title?: unknown; description?: unknown };
      const text = parsed.summary ?? parsed.title ?? parsed.description;
      if (typeof text === "string" && text.trim()) return text.trim();
    } catch {
      /* keep raw text */
    }
  }
  return trimmed;
}

type ProgressProps = {
  task: Task | null;
  stats?: (Pick<Stats, "active_task"> & { exploration?: { intent?: number; finding?: number } }) | null;
  running: TaskNode[];
  blocked: number;
  open: number;
  total: number;
  findings: Finding[];
  onNavigate: (tab: TaskTab) => void;
};

// The unpaged intent and finding reads return only the latest nodes for this task.
const INTENT_LIMIT = 300;
const FINDING_LIMIT = 200;

export function TaskProgress({ task, stats, running, blocked, open, total, findings, onNavigate }: ProgressProps) {
  if (!task) return null;
  const met = task.goals_met;
  const goals = task.goals_total;
  const goalLabel = t("Goals {met}/{total}", { met: met ?? "—", total: goals ?? "—" });
  const completedAt = task.completed_unix ? new Date(task.completed_unix * 1000) : null;
  const active = stats?.active_task;
  const matchingStats = active && active.id === task.id ? stats : undefined;
  const counts = matchingStats?.exploration;
  const liveActivity = Number(matchingStats?.active_task?.last_activity);
  const lastActivity = Math.max(task.last_activity_unix ?? 0, Number.isFinite(liveActivity) ? liveActivity : 0);
  const lastActivityMs = lastActivity > 0 ? lastActivity * 1000 : Date.parse(task.last_activity ?? "");

  const intentTotal = counts?.intent;
  const buckets = task.findings;
  const findingTotal = counts?.finding ?? (buckets && buckets.critical + buckets.high + buckets.medium + buckets.low);
  const partialIntents = intentTotal == null ? total >= INTENT_LIMIT : intentTotal > total;
  const partialFindings = findingTotal == null ? findings.length >= FINDING_LIMIT : findingTotal > findings.length;
  const confirmed = findings.filter((finding) => finding.status === "confirmed").length;
  const runningCount = task.in_flight ?? (partialIntents ? `≥${running.length}` : running.length);

  return (
    <section className="@container/task-progress min-w-0 space-y-2.5 pb-3">
      <div className="flex flex-wrap items-center gap-x-3 gap-y-1.5 text-muted-foreground text-xs">
        <h2 className="font-semibold text-[13px] text-foreground tracking-tight">{t("Heartbeat")}</h2>
        <div className="flex items-center gap-1.5">
          {t("Engine state")}
          {task.engine_mode ? <StatusBadge domain="engine" value={task.engine_mode} dot /> : t("Unavailable")}
        </div>
        <span className="tabular-nums">
          {t("Last activity")} · {Number.isFinite(lastActivityMs) ? formatShortDateTime(lastActivityMs) : "—"}
        </span>
        {completedAt && (
          <span className="tabular-nums">
            {t("Completed at")} · {completedAt.toLocaleString(intlLocale)}
          </span>
        )}
        <div className="@3xl/task-progress:ml-auto flex min-w-36 @3xl/task-progress:max-w-56 grow items-center gap-2">
          <span className="shrink-0 font-medium text-foreground tabular-nums">{goalLabel}</span>
          {goals != null && goals > 0 && met != null && (
            <Progress className="h-1.5 flex-1" aria-label={goalLabel} value={Math.round((met / goals) * 100)} />
          )}
        </div>
      </div>
      <dl className="grid @4xl/task-progress:grid-cols-6 @md/task-progress:grid-cols-3 grid-cols-2 divide-border overflow-hidden rounded-lg border border-border bg-card @4xl/task-progress:divide-x @4xl/task-progress:divide-y-0">
        <div className="border-border border-r border-b px-3 py-2 @4xl/task-progress:border-0">
          <dt className="truncate text-[11px] text-muted-foreground">{t("Running workers")}</dt>
          <dd className="mt-0.5 font-semibold text-lg leading-tight tabular-nums">{runningCount}</dd>
        </div>
        <div className="border-border border-b px-3 py-2 @md/task-progress:border-r @4xl/task-progress:border-0">
          <dt className="truncate text-[11px] text-muted-foreground">
            {partialIntents ? t("Open in latest {count} intents", { count: total }) : t("Open intents")}
          </dt>
          <dd className="mt-0.5 font-semibold text-lg leading-tight tabular-nums">{open}</dd>
        </div>
        <div className="border-border border-r border-b px-3 py-2 @md/task-progress:border-r-0 @4xl/task-progress:border-0">
          <dt className="truncate text-[11px] text-muted-foreground">
            {partialIntents ? t("Blocked in latest {count} intents", { count: total }) : t("Blocked intents")}
          </dt>
          <dd
            className={cn("mt-0.5 font-semibold text-lg leading-tight tabular-nums", blocked > 0 && "text-destructive")}
          >
            {blocked}
          </dd>
        </div>
        <div className="border-border border-b px-3 py-2 @md/task-progress:border-r @md/task-progress:border-b-0 @4xl/task-progress:border-0">
          <dt className="truncate text-[11px] text-muted-foreground">{t("Total intents")}</dt>
          <dd className="mt-0.5 font-semibold text-lg leading-tight tabular-nums">
            {intentTotal == null && partialIntents ? `≥${total}` : Math.max(intentTotal ?? 0, total)}
          </dd>
        </div>
        <div className="border-border border-r px-3 py-2 @4xl/task-progress:border-0">
          <dt className="truncate text-[11px] text-muted-foreground">{t("Findings")}</dt>
          <dd className="mt-0.5 font-semibold text-lg leading-tight tabular-nums">
            {findingTotal == null && partialFindings
              ? `≥${findings.length}`
              : Math.max(findingTotal ?? 0, findings.length)}
          </dd>
        </div>
        <div className="px-3 py-2">
          <dt className="truncate text-[11px] text-muted-foreground">
            {partialFindings
              ? t("Confirmed in latest {count} findings", { count: findings.length })
              : t("Confirmed findings")}
          </dt>
          <dd className="mt-0.5 font-semibold text-lg leading-tight tabular-nums">{confirmed}</dd>
        </div>
      </dl>
      <div className="grid @2xl/task-progress:grid-cols-2 gap-2.5">
        <section className="min-w-0 overflow-hidden rounded-lg border border-border bg-card">
          <div className="flex h-8 items-center justify-between gap-2 border-border/70 border-b bg-muted/25 px-3">
            <h3 className="font-semibold text-[12px] tracking-tight">{t("Running intents")}</h3>
            <Button
              size="xs"
              variant="ghost"
              className="h-6 px-1.5 text-[11px] text-muted-foreground"
              onClick={() => onNavigate("sessions")}
            >
              {t("Sessions")} <ArrowRightIcon className="size-3" />
            </Button>
          </div>
          <div className="divide-y divide-border/60">
            {running.slice(0, 6).map((item) => {
              const label = intentSummary(item.payload);
              return (
                <div key={item.id} className="flex min-w-0 items-center gap-2 px-3 py-1.5 text-xs hover:bg-muted/30">
                  <StatusBadge domain="intent" value={item.state} className="shrink-0" />
                  <span className="min-w-0 flex-1 truncate" title={label}>
                    {label}
                  </span>
                </div>
              );
            })}
            {!running.length && (
              <p className="px-3 py-4 text-center text-muted-foreground text-xs">
                {partialIntents || task.in_flight
                  ? t("No running intents in the latest {count}", { count: total })
                  : t("No running intents")}
              </p>
            )}
          </div>
        </section>
        <section className="min-w-0 overflow-hidden rounded-lg border border-border bg-card">
          <div className="flex h-8 items-center justify-between gap-2 border-border/70 border-b bg-muted/25 px-3">
            <h3 className="font-semibold text-[12px] tracking-tight">{t("Recent findings")}</h3>
            <Button
              size="xs"
              variant="ghost"
              className="h-6 px-1.5 text-[11px] text-muted-foreground"
              onClick={() => onNavigate("findings")}
            >
              {t("Findings")} <ArrowRightIcon className="size-3" />
            </Button>
          </div>
          <div className="divide-y divide-border/60">
            {findings.slice(0, 6).map((finding) => (
              <div key={finding.id} className="flex min-w-0 items-center gap-2 px-3 py-1.5 text-xs hover:bg-muted/30">
                <StatusBadge domain="severity" value={finding.severity} className="shrink-0" />
                <span className="min-w-0 flex-1 truncate" title={finding.summary}>
                  {finding.name || finding.summary}
                </span>
              </div>
            ))}
            {!findings.length && (
              <p className="px-3 py-4 text-center text-muted-foreground text-xs">
                {partialFindings ? t("Unavailable") : t("No findings yet")}
              </p>
            )}
          </div>
        </section>
      </div>
    </section>
  );
}
