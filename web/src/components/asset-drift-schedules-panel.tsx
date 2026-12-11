"use client";

import * as React from "react";

import { CheckIcon, PlayIcon, PlusIcon, RefreshCwIcon, ShieldAlertIcon, Trash2Icon } from "lucide-react";
import { toast } from "sonner";

import { Badge } from "@/components/ui/badge";
import { Button } from "@/components/ui/button";
import { Card, CardContent, CardDescription, CardHeader, CardTitle } from "@/components/ui/card";
import { Input } from "@/components/ui/input";
import { Label } from "@/components/ui/label";
import { Switch } from "@/components/ui/switch";
import { Table, TableBody, TableCell, TableHead, TableHeader, TableRow } from "@/components/ui/table";
import { t } from "@/i18n";
import { api } from "@/lib/api";
import type { AssetDriftEvent, ScheduledJob, ScheduledJobRun } from "@/lib/types";

export function AssetDriftPanel() {
  const [events, setEvents] = React.useState<AssetDriftEvent[]>([]);
  const [busy, setBusy] = React.useState(false);

  const load = React.useCallback(() => {
    api
      .assetDrift({ limit: 100 })
      .then(setEvents)
      .catch(() => setEvents([]));
  }, []);

  React.useEffect(() => {
    load();
  }, [load]);

  async function runAutoTriage() {
    setBusy(true);
    try {
      const res = await api.batchTriageAssets({ include_overridden: false, limit: 1000 });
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
      load();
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
          <div className="flex gap-2">
            <Button size="sm" variant="outline" onClick={load}>
              <RefreshCwIcon className="size-3.5" /> {t("Refresh")}
            </Button>
            <Button size="sm" onClick={runAutoTriage} disabled={busy}>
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
            {events.length === 0 ? (
              <TableRow>
                <TableCell colSpan={5} className="py-6 text-center text-muted-foreground text-sm">
                  {t("No drift events recorded")}
                </TableCell>
              </TableRow>
            ) : (
              events.map((ev) => (
                <TableRow key={ev.id}>
                  <TableCell>
                    <Badge variant="outline">{ev.drift_kind}</Badge>
                  </TableCell>
                  <TableCell>
                    <Badge variant={ev.severity === "high" ? "destructive" : "secondary"}>{ev.severity}</Badge>
                  </TableCell>
                  <TableCell className="font-mono text-xs">{ev.field_name}</TableCell>
                  <TableCell className="max-w-md truncate font-mono text-xs">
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

export function ScheduledSweepsPanel() {
  const [jobs, setJobs] = React.useState<ScheduledJob[]>([]);
  const [selectedJob, setSelectedJob] = React.useState<number | null>(null);
  const [runs, setRuns] = React.useState<ScheduledJobRun[]>([]);
  const [name, setName] = React.useState("");
  const [cronExpr, setCronExpr] = React.useState("0 */6 * * *");
  const [goalTemplate, setGoalTemplate] = React.useState(
    "Check exposed services, AI endpoints, and drift for regressions",
  );
  const [busy, setBusy] = React.useState(false);

  const loadJobs = React.useCallback(() => {
    api
      .schedules()
      .then(setJobs)
      .catch(() => setJobs([]));
  }, []);

  const loadRuns = React.useCallback((jobId: number) => {
    api
      .scheduleRuns(jobId, 20)
      .then(setRuns)
      .catch(() => setRuns([]));
  }, []);

  React.useEffect(() => {
    loadJobs();
  }, [loadJobs]);

  React.useEffect(() => {
    if (selectedJob) loadRuns(selectedJob);
  }, [selectedJob, loadRuns]);

  async function createJob() {
    if (!name.trim() || !goalTemplate.trim()) return;
    setBusy(true);
    try {
      const created = await api.createSchedule({
        name: name.trim(),
        cron_expr: cronExpr.trim(),
        goal_template: goalTemplate.trim(),
        enabled: true,
        verify_funnel: true,
      });
      setName("");
      setSelectedJob(created.id);
      toast.success(t("Schedule created"));
      loadJobs();
    } catch (e) {
      toast.error((e as Error).message);
    } finally {
      setBusy(false);
    }
  }

  async function toggleJob(j: ScheduledJob) {
    try {
      await api.updateSchedule(j.id, { enabled: !j.enabled });
      loadJobs();
    } catch (e) {
      toast.error((e as Error).message);
    }
  }

  async function runNow(id: number) {
    try {
      await api.runScheduleNow(id);
      setSelectedJob(id);
      loadRuns(id);
      toast.success(t("Scheduled sweep launched"));
    } catch (e) {
      toast.error((e as Error).message);
    }
  }

  async function removeJob(id: number) {
    try {
      await api.deleteSchedule(id);
      if (selectedJob === id) {
        setSelectedJob(null);
        setRuns([]);
      }
      loadJobs();
    } catch (e) {
      toast.error((e as Error).message);
    }
  }

  return (
    <div className="space-y-4">
      <Card>
        <CardHeader>
          <CardTitle className="text-base">{t("Recurring Attack-Surface Sweeps")}</CardTitle>
          <CardDescription>
            {t("Schedule recurring scans and inspect FindingDiff changes (+new / -resolved) across runs.")}
          </CardDescription>
        </CardHeader>
        <CardContent className="space-y-4">
          <div className="grid gap-3 md:grid-cols-3">
            <div className="grid gap-1">
              <Label className="text-xs">{t("Name")}</Label>
              <Input value={name} onChange={(e) => setName(e.target.value)} placeholder="nightly-ai-sweep" />
            </div>
            <div className="grid gap-1">
              <Label className="text-xs">{t("Cron expression")}</Label>
              <Input value={cronExpr} onChange={(e) => setCronExpr(e.target.value)} className="font-mono text-xs" />
            </div>
            <div className="grid gap-1">
              <Label className="text-xs">{t("Goal template")}</Label>
              <Input value={goalTemplate} onChange={(e) => setGoalTemplate(e.target.value)} />
            </div>
          </div>
          <Button size="sm" onClick={createJob} disabled={busy || !name.trim()}>
            <PlusIcon className="size-3.5" /> {t("Create schedule")}
          </Button>

          <Table>
            <TableHeader>
              <TableRow>
                <TableHead>{t("Name")}</TableHead>
                <TableHead>{t("Schedule")}</TableHead>
                <TableHead>{t("Enabled")}</TableHead>
                <TableHead>{t("Last status")}</TableHead>
                <TableHead className="w-36">{t("Actions")}</TableHead>
              </TableRow>
            </TableHeader>
            <TableBody>
              {jobs.length === 0 ? (
                <TableRow>
                  <TableCell colSpan={5} className="py-6 text-center text-muted-foreground text-sm">
                    {t("No scheduled sweeps configured")}
                  </TableCell>
                </TableRow>
              ) : (
                jobs.map((j) => (
                  <TableRow key={j.id}>
                    <TableCell className="font-medium text-sm">
                      <button type="button" className="hover:underline" onClick={() => setSelectedJob(j.id)}>
                        {j.name}
                      </button>
                    </TableCell>
                    <TableCell className="font-mono text-xs">{j.cron_expr || `${j.interval_minutes}m`}</TableCell>
                    <TableCell>
                      <Switch checked={j.enabled} onCheckedChange={() => toggleJob(j)} />
                    </TableCell>
                    <TableCell>
                      <Badge variant="outline">{j.last_status}</Badge>
                    </TableCell>
                    <TableCell className="flex gap-1">
                      <Button size="sm" variant="outline" onClick={() => runNow(j.id)}>
                        <PlayIcon className="size-3" /> {t("Run")}
                      </Button>
                      <Button size="icon" variant="ghost" onClick={() => removeJob(j.id)}>
                        <Trash2Icon className="size-3.5 text-destructive" />
                      </Button>
                    </TableCell>
                  </TableRow>
                ))
              )}
            </TableBody>
          </Table>
        </CardContent>
      </Card>

      {selectedJob && (
        <Card>
          <CardHeader>
            <CardTitle className="text-base">{t("Run History & FindingDiff")}</CardTitle>
          </CardHeader>
          <CardContent>
            <Table>
              <TableHeader>
                <TableRow>
                  <TableHead>{t("Run ID")}</TableHead>
                  <TableHead>{t("Status")}</TableHead>
                  <TableHead>{t("New")}</TableHead>
                  <TableHead>{t("Resolved")}</TableHead>
                  <TableHead>{t("Persisting")}</TableHead>
                </TableRow>
              </TableHeader>
              <TableBody>
                {runs.map((r) => (
                  <TableRow key={r.id}>
                    <TableCell className="font-mono text-xs">#{r.id}</TableCell>
                    <TableCell>
                      <Badge variant="outline">{r.status}</Badge>
                    </TableCell>
                    <TableCell className="text-xs text-destructive">+{r.new_findings}</TableCell>
                    <TableCell className="text-xs text-emerald-600">-{r.resolved_findings}</TableCell>
                    <TableCell className="text-xs text-muted-foreground">={r.persisting_findings}</TableCell>
                  </TableRow>
                ))}
              </TableBody>
            </Table>
          </CardContent>
        </Card>
      )}
    </div>
  );
}
