"use client";

import * as React from "react";

import { CheckIcon, PlayIcon, PlusIcon, RefreshCwIcon, ShieldAlertIcon, Trash2Icon } from "lucide-react";
import { toast } from "sonner";

import { Badge } from "@/components/ui/badge";
import { Button } from "@/components/ui/button";
import { Card, CardContent, CardDescription, CardHeader, CardTitle } from "@/components/ui/card";
import { Checkbox } from "@/components/ui/checkbox";
import { Input } from "@/components/ui/input";
import { Label } from "@/components/ui/label";
import { Switch } from "@/components/ui/switch";
import { Table, TableBody, TableCell, TableHead, TableHeader, TableRow } from "@/components/ui/table";
import { Textarea } from "@/components/ui/textarea";
import { snapshotLabel, useSnapshot } from "@/hooks/use-snapshot";
import { intlLocale, t } from "@/i18n";
import { api } from "@/lib/api";
import { parseInterval, scheduleComparison, scheduleControls, scheduledWindow } from "@/lib/schedule-review";
import type { ScheduledJob, ScheduledJobRun } from "@/lib/types";

type CompanyScope = { companyId?: number };

function confirmSchedule(job: ScheduledJob, action: string) {
  return window.confirm(
    [
      `${action} · #${job.id} ${job.name}`,
      companyLabel(job.company_id),
      job.collection_id ? `${t("Collection")} #${job.collection_id}` : "",
      `${t("Interval (minutes)")} · ${job.interval_minutes}`,
      `${t("Goal template")} · ${job.goal_template}`,
    ]
      .filter(Boolean)
      .join("\n"),
  );
}

function companyLabel(companyId?: number) {
  return companyId ? t("Company #{id}", { id: companyId }) : t("No linked company");
}

export function AssetDriftPanel({ companyId }: CompanyScope) {
  const drift = useSnapshot(
    `drift:${companyId}`,
    (signal) => api.assetDrift({ company_id: companyId, limit: 100 }, signal),
    0,
  );
  const [busy, setBusy] = React.useState(false);

  async function runAutoTriage() {
    setBusy(true);
    try {
      const res = await api.batchTriageAssets({ company_id: companyId, include_overridden: false, limit: 1000 });
      toast.success(t("Triaged {count} assets", { count: res.triaged }));
    } catch (e) {
      toast.error((e as Error).message);
    } finally {
      setBusy(false);
    }
  }

  async function ack(id: number) {
    try {
      await api.ackAssetDrift(id);
      void drift.refresh(true);
    } catch (e) {
      toast.error((e as Error).message);
    }
  }

  return (
    <Card>
      <CardHeader>
        <div className="flex flex-wrap items-center justify-between gap-2">
          <div>
            <CardTitle className="flex items-center gap-2 text-base">
              <ShieldAlertIcon className="size-4" />
              {t("Attack-Surface Triage & Drift Events")}
            </CardTitle>
            <CardDescription>
              {t("Automatically classify exposed services and monitor status, port, title, and technology changes.")}
            </CardDescription>
          </div>
          <div className="flex flex-wrap gap-2">
            <span className="text-xs">
              {companyId ? companyLabel(companyId) : t("All companies")} · {snapshotLabel(drift)}
            </span>
            <Button size="sm" variant="outline" onClick={() => drift.refresh()}>
              <RefreshCwIcon className="size-3.5" /> {t("Refresh")}
            </Button>
            <Button size="sm" onClick={runAutoTriage} disabled={busy || !!drift.error || !drift.value}>
              {t("Run Auto-Triage")}
            </Button>
          </div>
        </div>
      </CardHeader>
      <CardContent>
        <Table>
          <TableHeader>
            <TableRow>
              <TableHead>{t("Kind")}</TableHead>
              <TableHead>{t("Severity")}</TableHead>
              <TableHead>{t("Field")}</TableHead>
              <TableHead>{t("Change")}</TableHead>
              <TableHead className="w-24">{t("Actions")}</TableHead>
            </TableRow>
          </TableHeader>
          <TableBody>
            {!drift.value?.length ? (
              <TableRow>
                <TableCell colSpan={5} className="py-6 text-center text-muted-foreground text-sm">
                  {!drift.value ? snapshotLabel(drift) : t("No drift events recorded")}
                </TableCell>
              </TableRow>
            ) : (
              drift.value.map((ev) => (
                <TableRow key={ev.id}>
                  <TableCell>
                    <Badge variant="outline">{ev.drift_kind}</Badge>
                  </TableCell>
                  <TableCell>
                    <Badge variant={ev.severity === "high" ? "destructive" : "secondary"}>{ev.severity}</Badge>
                  </TableCell>
                  <TableCell className="font-mono text-xs">{ev.field_name}</TableCell>
                  <TableCell className="max-w-md whitespace-pre-wrap font-mono text-xs [overflow-wrap:anywhere]">
                    {ev.old_value ? `${ev.old_value} -> ${ev.new_value}` : ev.new_value}
                  </TableCell>
                  <TableCell>
                    {ev.acknowledged ? (
                      <span className="text-muted-foreground text-xs">{t("Acked")}</span>
                    ) : (
                      <Button size="sm" variant="outline" onClick={() => ack(ev.id)}>
                        <CheckIcon className="size-3" /> {t("Ack")}
                      </Button>
                    )}
                  </TableCell>
                </TableRow>
              ))
            )}
          </TableBody>
        </Table>
      </CardContent>
    </Card>
  );
}

function runStatus(status: string | undefined) {
  switch (status) {
    case "idle":
      return t("Idle");
    case "reserved":
    case "claimed":
      return t("Claimed");
    case "scope_lost":
      return t("Scope unavailable");
    case "invalid_interval":
      return t("Invalid interval");
    case "unsupported_policy":
      return t("Unsupported legacy settings");
    case "interrupted":
      return t("Interrupted before launch");
    case "completed":
      return t("Completed");
    case "error":
      return t("Error");
    case "running":
      return t("Running");
    case "launched":
      return t("Launched");
    case "incomparable":
      return t("Incomparable");
    case "pending":
      return t("Pending");
    case "baseline":
      return t("Baseline");
    case "compared":
      return t("Compared");
    default:
      return t("Unknown");
  }
}

// The list and the run history can each render many dates on every refresh.
const scheduleTime = new Intl.DateTimeFormat(intlLocale, {
  year: "numeric",
  month: "2-digit",
  day: "2-digit",
  hour: "2-digit",
  minute: "2-digit",
  second: "2-digit",
});
const scheduleZone = scheduleTime.resolvedOptions().timeZone;

function LocalTime({ value }: { value: string }) {
  const timestamp = Date.parse(value);
  if (!Number.isFinite(timestamp)) return <span>{value || "—"}</span>;
  return (
    <time dateTime={value} title={value} className="tabular-nums">
      {scheduleTime.format(timestamp)}
    </time>
  );
}

function SavedTemplate({ template }: { template: string }) {
  const body = <p className="whitespace-pre-wrap leading-relaxed">{template || "—"}</p>;
  if (template && (template.length > 240 || template.split("\n", 5).length > 4)) {
    return (
      <details className="rounded-md bg-muted/50 px-3 py-1.5">
        <summary className="cursor-pointer py-1 font-medium text-xs">{t("Goal template")}</summary>
        {body}
      </details>
    );
  }
  return (
    <div className="rounded-md bg-muted/50 px-3 py-2">
      <p className="mb-0.5 text-muted-foreground text-xs">{t("Goal template")}</p>
      {body}
    </div>
  );
}

function ScheduleWindow({ job }: { job: ScheduledJob }) {
  const window = scheduledWindow(job.next_run_at, job.interval_minutes, job.eligible_after);
  if (!job.enabled || !window) return null;
  return (
    <div className="space-y-1.5 text-xs">
      <p className="text-muted-foreground">
        {t("Planned times (local)")} · {scheduleZone}
      </p>
      <ol className="flex flex-wrap gap-1.5">
        {window.slots.map((slot) => (
          <li key={slot} className="rounded-md border px-2 py-1">
            <LocalTime value={slot} />
          </li>
        ))}
      </ol>
      {window.earliest && (
        <p className="flex flex-wrap gap-x-2 gap-y-1">
          <span className="font-medium">{t("Earliest automatic claim")}</span>
          <LocalTime value={window.earliest} />
        </p>
      )}
    </div>
  );
}

function ScheduleRuns({ job, revision }: { job: ScheduledJob; revision: number }) {
  const runs = useSnapshot(`runs:${job.id}:${revision}`, (signal) => api.scheduleRuns(job.id, 20, signal), 15_000);
  return (
    <Card>
      <CardHeader>
        <CardTitle className="text-base">{t("Run History & FindingDiff")}</CardTitle>
        <p className="font-medium">
          #{job.id} {job.name}
        </p>
        <CardDescription className={runs.error ? "text-destructive" : undefined}>
          {scheduleZone} · {snapshotLabel(runs)}
        </CardDescription>
      </CardHeader>
      <CardContent className="space-y-2">
        {runs.value?.length === 0 && <p>{t("No data")}</p>}
        {runs.value?.map((run) => (
          <RunReceipt key={run.id} run={run} />
        ))}
      </CardContent>
    </Card>
  );
}

function RunTimestamp({ label, value }: { label: string; value?: string }) {
  if (!value) return null;
  return (
    <div className="@xl/schedule:block flex flex-wrap items-baseline justify-between gap-x-2 gap-y-0.5">
      <dt className="text-muted-foreground">{label}</dt>
      <dd>
        <LocalTime value={value} />
      </dd>
    </div>
  );
}

function RunReceipt({ run }: { run: ScheduledJobRun }) {
  const comparison = scheduleComparison(run);
  return (
    <article className="min-w-0 space-y-2.5 rounded-lg border p-3 text-sm">
      <div className="flex flex-wrap items-center gap-2">
        <h4 className="font-medium">
          {t("Run ID")} #{run.id}
        </h4>
        <Badge
          className="h-auto max-w-full whitespace-normal rounded-md"
          variant={run.status === "error" ? "destructive" : "secondary"}
        >
          {runStatus(run.status)}
        </Badge>
        {run.task_id ? (
          <span className="text-muted-foreground text-xs">{t("Task #{id}", { id: run.task_id })}</span>
        ) : null}
        <span className="@xl/schedule:ml-auto text-xs">
          {t("Comparison")} · {runStatus(run.comparison_status)}
        </span>
      </div>
      {([run.scheduled_for, run.claimed_at, run.finished_at].some(Boolean) || (run.skipped_intervals ?? 0) > 0) && (
        <dl className="grid @3xl/schedule:grid-cols-3 @5xl/schedule:grid-cols-4 @xl/schedule:grid-cols-2 grid-cols-1 gap-x-4 gap-y-1.5 text-xs">
          <RunTimestamp label={t("Planned")} value={run.scheduled_for} />
          <RunTimestamp label={t("Claimed")} value={run.claimed_at} />
          <RunTimestamp label={t("Finished")} value={run.finished_at} />
          {(run.skipped_intervals ?? 0) > 0 && (
            <div className="@xl/schedule:block flex flex-wrap justify-between gap-x-2">
              <dt className="text-muted-foreground">{t("Missed intervals")}</dt>
              <dd>{run.skipped_intervals}</dd>
            </div>
          )}
        </dl>
      )}
      {run.error_text && (
        <p className="whitespace-pre-wrap rounded-md bg-destructive/5 px-2 py-1.5 text-destructive">{run.error_text}</p>
      )}
      {comparison && (
        <div className="grid @5xl/schedule:grid-cols-4 @md/schedule:grid-cols-2 grid-cols-1 gap-2 border-t pt-2 text-xs">
          <span>
            {t("New")} · {comparison.added ?? "—"}
          </span>
          <span>
            {t("Persisting")} · {comparison.persisting ?? "—"}
          </span>
          <span>
            {t("Not observed this run")} · {comparison.missing ?? "—"}
          </span>
          <span>
            {t("Confirmed fixed")} · {comparison.fixed ?? "—"}
          </span>
        </div>
      )}
    </article>
  );
}

export function ScheduledSweepsPanel({ companyId }: CompanyScope) {
  const jobs = useSnapshot(
    `schedules:${companyId}`,
    async (signal) => {
      const all = await api.schedules(signal);
      return companyId ? all.filter((job) => job.company_id === companyId) : all;
    },
    15_000,
  );
  const [selectedJob, setSelectedJob] = React.useState<number | null>(null);
  const [revision, setRevision] = React.useState(0);
  const [name, setName] = React.useState("");
  const [minutes, setMinutes] = React.useState("360");
  const [confirmed, setConfirmed] = React.useState(false);
  const [goalTemplate, setGoalTemplate] = React.useState(
    "Check exposed services, AI endpoints, and drift for regressions",
  );
  const [busy, setBusy] = React.useState(false);
  const interval = parseInterval(minutes);
  const ready = confirmed && interval && name.trim() && goalTemplate.trim() && !busy;
  const job = jobs.value?.find((j) => j.id === selectedJob);

  async function mutate(action: () => Promise<void>) {
    if (busy) return;
    setBusy(true);
    try {
      await action();
    } catch (e) {
      toast.error((e as Error).message);
    } finally {
      await jobs.refresh(true);
      setBusy(false);
    }
  }

  function createJob() {
    if (!ready || !interval) return;
    void mutate(async () => {
      const created = await api.createSchedule({
        name: name.trim(),
        company_id: companyId,
        interval_minutes: interval,
        goal_template: goalTemplate.trim(),
        enabled: true,
      });
      setName("");
      setConfirmed(false);
      setSelectedJob(created.id);
      toast.success(t("Schedule created"));
    });
  }

  function runNow(job: ScheduledJob) {
    if (!confirmSchedule(job, t("Run"))) return;
    void mutate(async () => {
      const run = await api.runScheduleNow(job.id, job.updated_at);
      setSelectedJob(job.id);
      setRevision((n) => n + 1);
      toast(`${t("Run ID")} #${run.id} · ${runStatus(run.status)}`, { description: run.error_text });
    });
  }

  return (
    <div className="@container/schedule min-w-0 space-y-4 [overflow-wrap:anywhere]">
      <Card>
        <CardHeader>
          <CardTitle className="text-base">{t("Recurring Attack-Surface Sweeps")}</CardTitle>
          <CardDescription>
            {t("Only comparable completed runs show changes.")}{" "}
            {t("Missed intervals are skipped. A run awaiting comparison blocks the next run.")}
          </CardDescription>
        </CardHeader>
        <CardContent className="space-y-4">
          <div className="grid min-w-0 @xl/schedule:grid-cols-[minmax(0,1fr)_minmax(13rem,0.65fr)] grid-cols-1 items-end gap-3">
            <div className="grid min-w-0 gap-1.5">
              <Label htmlFor="schedule-name" className="text-xs leading-normal">
                {t("Name")}
              </Label>
              <Input
                id="schedule-name"
                disabled={busy}
                value={name}
                onChange={(e) => {
                  setName(e.target.value);
                  setConfirmed(false);
                }}
                placeholder="nightly-ai-sweep"
              />
            </div>
            <div className="grid min-w-0 gap-1.5">
              <Label htmlFor="schedule-interval" className="text-xs leading-normal">
                {t("Interval (minutes)")} · 1–525600
              </Label>
              <Input
                id="schedule-interval"
                disabled={busy}
                type="number"
                min={1}
                max={525600}
                step={1}
                value={minutes}
                aria-invalid={!interval}
                onChange={(e) => {
                  setMinutes(e.target.value);
                  setConfirmed(false);
                }}
              />
            </div>
            <div className="col-span-full grid min-w-0 gap-1.5">
              <Label htmlFor="schedule-template" className="text-xs leading-normal">
                {t("Goal template")}
              </Label>
              <Textarea
                id="schedule-template"
                disabled={busy}
                rows={3}
                className="min-h-20 min-w-0 resize-y leading-relaxed [overflow-wrap:anywhere]"
                value={goalTemplate}
                onChange={(e) => {
                  setGoalTemplate(e.target.value);
                  setConfirmed(false);
                }}
              />
            </div>
          </div>
          <div className="flex flex-wrap items-center justify-between gap-3">
            <Label htmlFor="schedule-confirm" className="min-w-0 items-start gap-2 leading-normal">
              <Checkbox
                id="schedule-confirm"
                className="mt-0.5"
                checked={confirmed}
                onCheckedChange={(v) => setConfirmed(v === true)}
                disabled={busy || !interval}
              />
              <span>
                {t("Confirm recurring scope")}
                <span className="mt-0.5 block font-normal text-muted-foreground text-xs">
                  {companyLabel(companyId)} · {t("Interval (minutes)")} {interval ?? "—"}
                </span>
              </span>
            </Label>
            <Button
              size="sm"
              className="h-auto min-h-9 @xl/schedule:w-auto w-full whitespace-normal py-2"
              onClick={createJob}
              disabled={!ready}
            >
              <PlusIcon className="size-3.5" /> {t("Create schedule")}
            </Button>
          </div>
          <div className="flex flex-wrap items-center justify-between gap-2 border-t pt-4 text-sm">
            <div className="min-w-0">
              <h3 className="font-medium">
                {t("Schedules")} · {companyId ? companyLabel(companyId) : t("All companies")}
              </h3>
              <p role="status" className={jobs.error ? "text-destructive text-xs" : "text-muted-foreground text-xs"}>
                {snapshotLabel(jobs)}
              </p>
            </div>
            <Button size="sm" className="min-h-9" variant="outline" onClick={() => jobs.refresh()}>
              <RefreshCwIcon className="size-3.5" />
              {t("Refresh")}
            </Button>
          </div>
          {!jobs.value?.length && jobs.value && <p>{t("No scheduled sweeps configured")}</p>}
          {jobs.value?.map((j) => (
            <article
              key={j.id}
              aria-labelledby={`schedule-title-${j.id}`}
              className="grid min-w-0 @4xl/schedule:grid-cols-[minmax(0,1fr)_auto] grid-cols-1 items-start gap-3 rounded-lg border @4xl/schedule:p-4 p-3 text-sm"
            >
              <div className="min-w-0 space-y-2.5">
                <div className="flex flex-wrap items-center justify-between gap-x-3 gap-y-1">
                  <button
                    type="button"
                    id={`schedule-title-${j.id}`}
                    className="min-w-0 rounded-sm text-left font-medium underline decoration-muted-foreground/60 underline-offset-4 hover:decoration-current focus-visible:ring-2 focus-visible:ring-ring aria-pressed:text-primary"
                    aria-pressed={selectedJob === j.id}
                    onClick={() => setSelectedJob(j.id)}
                  >
                    #{j.id} {j.name}
                    <span className="sr-only"> · {t("Run History & FindingDiff")}</span>
                  </button>
                  <Badge variant="secondary" className="h-auto max-w-full whitespace-normal rounded-md">
                    {t("Last status")} · {runStatus(j.last_status)}
                  </Badge>
                </div>
                <div className="flex flex-wrap items-baseline gap-x-4 gap-y-1 text-xs">
                  <span>
                    {companyLabel(j.company_id)}
                    {j.collection_id ? ` · ${t("Collection")} #${j.collection_id}` : ""}
                  </span>
                  <span>
                    {t("Interval (minutes)")} · {j.interval_minutes || "—"}
                  </span>
                  {j.cron_expr && (
                    <span>
                      {t("Legacy expression")} · <code>{j.cron_expr}</code>
                    </span>
                  )}
                </div>
                <SavedTemplate template={j.goal_template} />
                <ScheduleWindow job={j} />
                {j.last_status === "unsupported_policy" && (
                  <div className="space-y-2">
                    <p className="text-muted-foreground">
                      {t("This schedule is paused. Review the default agent and global verification policy.")}
                    </p>
                    <Button
                      size="sm"
                      variant="outline"
                      className="h-auto min-h-9 max-w-full whitespace-normal py-2"
                      disabled={busy || !!jobs.error}
                      onClick={() => {
                        if (!confirmSchedule(j, t("Restore defaults and keep paused"))) return;
                        void mutate(async () => {
                          await api.updateSchedule(
                            j.id,
                            { enabled: false, agent_key: "auto", verify_funnel: true },
                            j.updated_at,
                          );
                        });
                      }}
                    >
                      {t("Restore defaults and keep paused")}
                    </Button>
                  </div>
                )}
              </div>
              <div className="flex min-w-0 flex-wrap items-center gap-2 border-t @4xl/schedule:border-t-0 @4xl/schedule:pt-0 pt-2">
                <Label
                  htmlFor={`schedule-enabled-${j.id}`}
                  className="@4xl/schedule:mr-1 mr-auto min-h-9 leading-normal"
                >
                  <Switch
                    id={`schedule-enabled-${j.id}`}
                    checked={j.enabled}
                    disabled={busy || !!jobs.error || !scheduleControls(j).canToggle}
                    onCheckedChange={() => {
                      if (!j.enabled && !confirmSchedule(j, t("Confirm recurring scope"))) return;
                      void mutate(async () => {
                        await api.updateSchedule(j.id, { enabled: !j.enabled }, j.updated_at);
                      });
                    }}
                  />{" "}
                  {j.enabled ? t("Enabled") : t("Disabled")}
                  <span className="sr-only">#{j.id}</span>
                </Label>
                <Button
                  size="sm"
                  variant="outline"
                  className="min-h-9"
                  aria-label={`${t("Run")} #${j.id}`}
                  disabled={busy || !!jobs.error || !scheduleControls(j).canRun}
                  onClick={() => runNow(j)}
                >
                  <PlayIcon className="size-3" /> {t("Run")}
                </Button>
                <Button
                  size="icon"
                  variant="ghost"
                  disabled={busy || !!jobs.error || !scheduleControls(j).canDelete}
                  aria-label={`${t("Delete")} #${j.id}`}
                  onClick={() => {
                    if (!confirmSchedule(j, t("Permanently delete this schedule and its run history?"))) return;
                    void mutate(async () => {
                      await api.deleteSchedule(j.id, j.updated_at);
                      if (selectedJob === j.id) setSelectedJob(null);
                    });
                  }}
                >
                  <Trash2Icon className="size-3.5 text-destructive" />
                </Button>
              </div>
            </article>
          ))}
        </CardContent>
      </Card>
      {job && <ScheduleRuns key={job.id} job={job} revision={revision} />}
    </div>
  );
}
