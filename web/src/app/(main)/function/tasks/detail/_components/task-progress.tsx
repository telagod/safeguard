"use client";

import { ArrowRightIcon } from "lucide-react";

import { StatusBadge } from "@/components/status-badge";
import { Button } from "@/components/ui/button";
import { Progress } from "@/components/ui/progress";
import { intlLocale, t } from "@/i18n";
import { formatShortDateTime } from "@/lib/format";
import type { Finding, Stats, Task, TaskNode } from "@/lib/types";

import type { TaskTab } from "./task-navigation";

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
    <section className="@container/task-progress min-w-0 space-y-3 pb-4">
      <div className="flex flex-wrap items-center gap-x-4 gap-y-2 text-muted-foreground text-xs">
        <h2 className="font-medium text-base text-foreground">{t("Heartbeat")}</h2>
        <div className="flex items-center gap-1.5">
          {t("Engine state")}
          {task.engine_mode ? <StatusBadge domain="engine" value={task.engine_mode} dot /> : t("Unavailable")}
        </div>
        <span>
          {t("Last activity")} · {Number.isFinite(lastActivityMs) ? formatShortDateTime(lastActivityMs) : "—"}
        </span>
        {completedAt && (
          <span>
            {t("Completed at")} · {completedAt.toLocaleString(intlLocale)}
          </span>
        )}
        <div className="@3xl/task-progress:ml-auto min-w-36 @3xl/task-progress:max-w-56 grow space-y-1">
          <span className="tabular-nums">{goalLabel}</span>
          {goals != null && goals > 0 && met != null && (
            <Progress aria-label={goalLabel} value={Math.round((met / goals) * 100)} />
          )}
        </div>
      </div>
      <dl className="grid @4xl/task-progress:grid-cols-6 @md/task-progress:grid-cols-3 grid-cols-2 gap-x-3 gap-y-2 rounded-md bg-muted/50 px-3 py-2">
        <div>
          <dt className="text-muted-foreground text-xs">{t("Running workers")}</dt>
          <dd className="font-medium text-lg tabular-nums">{runningCount}</dd>
        </div>
        <div>
          <dt className="text-muted-foreground text-xs">
            {partialIntents ? t("Open in latest {count} intents", { count: total }) : t("Open intents")}
          </dt>
          <dd className="font-medium text-lg tabular-nums">{open}</dd>
        </div>
        <div>
          <dt className="text-muted-foreground text-xs">
            {partialIntents ? t("Blocked in latest {count} intents", { count: total }) : t("Blocked intents")}
          </dt>
          <dd
            className={
              blocked ? "font-medium text-destructive text-lg tabular-nums" : "font-medium text-lg tabular-nums"
            }
          >
            {blocked}
          </dd>
        </div>
        <div>
          <dt className="text-muted-foreground text-xs">{t("Total intents")}</dt>
          <dd className="font-medium text-lg tabular-nums">
            {intentTotal == null && partialIntents ? `≥${total}` : Math.max(intentTotal ?? 0, total)}
          </dd>
        </div>
        <div>
          <dt className="text-muted-foreground text-xs">{t("Findings")}</dt>
          <dd className="font-medium text-lg tabular-nums">
            {findingTotal == null && partialFindings
              ? `≥${findings.length}`
              : Math.max(findingTotal ?? 0, findings.length)}
          </dd>
        </div>
        <div>
          <dt className="text-muted-foreground text-xs">
            {partialFindings
              ? t("Confirmed in latest {count} findings", { count: findings.length })
              : t("Confirmed findings")}
          </dt>
          <dd className="font-medium text-lg tabular-nums">{confirmed}</dd>
        </div>
      </dl>
      <div className="grid @2xl/task-progress:grid-cols-2 @2xl/task-progress:gap-6 gap-3">
        <section className="min-w-0 space-y-1">
          <div className="flex items-center justify-between gap-2">
            <h3 className="font-medium">{t("Running intents")}</h3>
            <Button size="xs" variant="ghost" onClick={() => onNavigate("sessions")}>
              {t("Sessions")} <ArrowRightIcon />
            </Button>
          </div>
          {running.slice(0, 6).map((item) => (
            <div key={item.id} className="flex min-w-0 items-center gap-2">
              <StatusBadge domain="intent" value={item.state} />
              <span className="min-w-0 flex-1 truncate" title={item.payload}>
                {item.payload}
              </span>
            </div>
          ))}
          {!running.length && (
            <p className="text-muted-foreground text-sm">
              {partialIntents || task.in_flight
                ? t("No running intents in the latest {count}", { count: total })
                : t("No running intents")}
            </p>
          )}
        </section>
        <section className="min-w-0 space-y-1">
          <div className="flex items-center justify-between gap-2">
            <h3 className="font-medium">{t("Recent findings")}</h3>
            <Button size="xs" variant="ghost" onClick={() => onNavigate("findings")}>
              {t("Findings")} <ArrowRightIcon />
            </Button>
          </div>
          {findings.slice(0, 6).map((finding) => (
            <div key={finding.id} className="flex min-w-0 items-center gap-2">
              <StatusBadge domain="severity" value={finding.severity} />
              <span className="min-w-0 flex-1 truncate" title={finding.summary}>
                {finding.name || finding.summary}
              </span>
            </div>
          ))}
          {!findings.length && (
            <p className="text-muted-foreground text-sm">{partialFindings ? t("Unavailable") : t("No findings yet")}</p>
          )}
        </section>
      </div>
    </section>
  );
}
