"use client";

import * as React from "react";

import { AlertCircleIcon, BoxIcon, Loader2Icon, SaveIcon } from "lucide-react";
import { toast } from "sonner";

import { Alert, AlertDescription } from "@/components/ui/alert";
import { Badge } from "@/components/ui/badge";
import { Button } from "@/components/ui/button";
import { Card, CardContent, CardDescription, CardHeader, CardTitle } from "@/components/ui/card";
import { Input } from "@/components/ui/input";
import { Label } from "@/components/ui/label";
import { Select, SelectContent, SelectItem, SelectTrigger, SelectValue } from "@/components/ui/select";
import { Switch } from "@/components/ui/switch";
import { t } from "@/i18n";
import { api } from "@/lib/api";
import { toneClasses } from "@/lib/status";
import type { AutoscaleSettings, DefaultsSettings, MetricsSnapshot, SandboxResponse, SchedulerInfo } from "@/lib/types";
import { cn } from "@/lib/utils";

function autoscaleModeHelp(mode: string): string {
  switch (mode) {
    case "off":
      return t("Disables host CPU/memory/disk pressure throttling; queueing still follows max_concurrent_runs.");
    case "queue_only":
      return t("Queue runs above max_concurrent_runs and launch them FIFO as slots free up (default).");
    case "pressure_aware":
      return t("Queue runs and pause launching new queued runs whenever host CPU or memory exceeds thresholds.");
    default:
      return "";
  }
}

export function AutomationSection({
  autoscale,
  defaults,
  queue,
  sandbox,
  metrics,
  onSaved,
}: {
  autoscale: AutoscaleSettings;
  defaults: DefaultsSettings;
  queue?: SchedulerInfo;
  sandbox?: SandboxResponse;
  metrics?: MetricsSnapshot;
  onSaved: () => Promise<void>;
}) {
  // Autoscale state
  const [mode, setMode] = React.useState<AutoscaleSettings["mode"]>(autoscale.mode);
  const [maxConc, setMaxConc] = React.useState(String(autoscale.max_concurrent_runs));
  const [minConc, setMinConc] = React.useState(String(autoscale.min_concurrent_runs));
  const [capConc, setCapConc] = React.useState(String(autoscale.max_concurrent_cap));
  const [cpuHigh, setCpuHigh] = React.useState(String(autoscale.pressure_cpu_high));
  const [memHigh, setMemHigh] = React.useState(String(autoscale.pressure_mem_high));
  const [diskHigh, setDiskHigh] = React.useState(String(autoscale.pressure_disk_high));
  const [targetLease, setTargetLease] = React.useState(autoscale.target_lease_enabled);
  const [savingAuto, setSavingAuto] = React.useState(false);
  const [autoError, setAutoError] = React.useState("");

  // Defaults state
  const [maxRounds, setMaxRounds] = React.useState(String(defaults.max_rounds));
  const [maxDuration, setMaxDuration] = React.useState(String(defaults.max_duration_sec));
  const [savingDefaults, setSavingDefaults] = React.useState(false);
  const [defaultsError, setDefaultsError] = React.useState("");

  const lastAutoKey = React.useRef("");
  React.useEffect(() => {
    const key = JSON.stringify(autoscale);
    if (key === lastAutoKey.current) return;
    lastAutoKey.current = key;
    setMode(autoscale.mode);
    setMaxConc(String(autoscale.max_concurrent_runs));
    setMinConc(String(autoscale.min_concurrent_runs));
    setCapConc(String(autoscale.max_concurrent_cap));
    setCpuHigh(String(autoscale.pressure_cpu_high));
    setMemHigh(String(autoscale.pressure_mem_high));
    setDiskHigh(String(autoscale.pressure_disk_high));
    setTargetLease(autoscale.target_lease_enabled);
  }, [autoscale]);

  const lastDefKey = React.useRef("");
  React.useEffect(() => {
    const key = JSON.stringify(defaults);
    if (key === lastDefKey.current) return;
    lastDefKey.current = key;
    setMaxRounds(String(defaults.max_rounds));
    setMaxDuration(String(defaults.max_duration_sec));
  }, [defaults]);

  async function handleSaveAutoscale(e: React.FormEvent) {
    e.preventDefault();
    const parseIntStrict = (v: string) => {
      const s = v.trim();
      if (s === "") return Number.NaN;
      const n = Number(s);
      return Number.isFinite(n) && Number.isInteger(n) ? n : Number.NaN;
    };
    const maxC = parseIntStrict(maxConc);
    const minC = parseIntStrict(minConc);
    const capC = parseIntStrict(capConc);
    const cpuH = parseIntStrict(cpuHigh);
    const memH = parseIntStrict(memHigh);
    const diskH = parseIntStrict(diskHigh);

    if (Number.isNaN(maxC) || maxC < 0 || maxC > 256) {
      setAutoError(t("Max concurrent runs must be 0 (unlimited) or between 1 and 256"));
      return;
    }
    if (Number.isNaN(capC) || capC < 1 || capC > 256 || (maxC > 0 && capC < maxC)) {
      setAutoError(t("Max concurrency cap must be between 1 and 256 and >= max concurrent runs"));
      return;
    }
    if (Number.isNaN(minC) || minC < 1 || (maxC > 0 && minC > maxC) || minC > capC) {
      setAutoError(t("Min concurrent runs must be >= 1 and <= max concurrent runs"));
      return;
    }
    if (Number.isNaN(cpuH) || cpuH < 40 || cpuH > 98) {
      setAutoError(t("CPU pressure threshold must be between 40 and 98%"));
      return;
    }
    if (Number.isNaN(memH) || memH < 40 || memH > 98) {
      setAutoError(t("Memory pressure threshold must be between 40 and 98%"));
      return;
    }
    if (Number.isNaN(diskH) || diskH < 40 || diskH > 99) {
      setAutoError(t("Disk pressure threshold must be between 40 and 99%"));
      return;
    }

    setSavingAuto(true);
    setAutoError("");
    try {
      await api.putSettings({
        autoscale: {
          mode,
          max_concurrent_runs: maxC,
          min_concurrent_runs: minC,
          max_concurrent_cap: capC,
          pressure_cpu_high: cpuH,
          pressure_mem_high: memH,
          pressure_disk_high: diskH,
          target_lease_enabled: targetLease,
        },
      });
      toast.success(t("Automation & scaling settings saved"));
      await onSaved();
    } catch (err) {
      const msg = (err as Error).message;
      setAutoError(msg);
      toast.error(msg);
    } finally {
      setSavingAuto(false);
    }
  }

  async function handleSaveDefaults(e: React.FormEvent) {
    e.preventDefault();
    const rounds = Math.trunc(Number(maxRounds));
    const dur = Math.trunc(Number(maxDuration));
    if (!Number.isFinite(rounds) || rounds < 0 || rounds > 1000000) {
      setDefaultsError(t("最大轮数须为 0（不限）或 1–1000000"));
      return;
    }
    if (!Number.isFinite(dur) || (dur !== 0 && (dur < 60 || dur > 2592000))) {
      setDefaultsError(t("最长秒数须为 0（不限）或 60–2592000"));
      return;
    }
    setSavingDefaults(true);
    setDefaultsError("");
    try {
      await api.putSettings({
        defaults: {
          max_rounds: rounds,
          max_duration_sec: dur,
        },
      });
      toast.success(t("Default run budgets saved"));
      await onSaved();
    } catch (err) {
      const msg = (err as Error).message;
      setDefaultsError(msg);
      toast.error(msg);
    } finally {
      setSavingDefaults(false);
    }
  }

  const workerMemMb = metrics?.runner?.worker_memory_mb;

  return (
    <div className="grid gap-4">
      {/* Autoscale */}
      <Card>
        <CardHeader>
          <CardTitle>{t("Concurrency & autoscaling")}</CardTitle>
          <CardDescription>{t("Control run queueing and host resource pressure gates.")}</CardDescription>
        </CardHeader>
        <CardContent className="grid gap-4">
          <form noValidate onSubmit={(e) => void handleSaveAutoscale(e)} className="grid gap-4">
            {autoError && (
              <Alert variant="destructive">
                <AlertCircleIcon />
                <AlertDescription>{autoError}</AlertDescription>
              </Alert>
            )}

            <div className="grid gap-1.5">
              <Label htmlFor="auto-mode">{t("Scheduler mode")}</Label>
              <Select value={mode} disabled={savingAuto} onValueChange={(v) => setMode(v as AutoscaleSettings["mode"])}>
                <SelectTrigger id="auto-mode" className="w-full sm:max-w-xs">
                  <SelectValue />
                </SelectTrigger>
                <SelectContent>
                  <SelectItem value="off">off</SelectItem>
                  <SelectItem value="queue_only">{t("queue_only (default)")}</SelectItem>
                  <SelectItem value="pressure_aware">pressure_aware</SelectItem>
                </SelectContent>
              </Select>
              <p className="text-muted-foreground text-xs">{autoscaleModeHelp(mode)}</p>
            </div>

            <div className="grid gap-3 sm:grid-cols-3">
              <div className="grid gap-1.5">
                <Label htmlFor="auto-max-conc">{t("Max concurrent runs")}</Label>
                <Input
                  id="auto-max-conc"
                  type="number"
                  min={0}
                  max={256}
                  value={maxConc}
                  disabled={savingAuto}
                  onChange={(e) => setMaxConc(e.target.value)}
                />
                <p className="text-muted-foreground text-xs">{t("0 = unlimited, or 1–256")}</p>
              </div>
              <div className="grid gap-1.5">
                <Label htmlFor="auto-min-conc">{t("Min concurrent runs")}</Label>
                <Input
                  id="auto-min-conc"
                  type="number"
                  min={1}
                  max={256}
                  value={minConc}
                  disabled={savingAuto}
                  onChange={(e) => setMinConc(e.target.value)}
                />
                <p className="text-muted-foreground text-xs">{t("1 to max concurrent")}</p>
              </div>
              <div className="grid gap-1.5">
                <Label htmlFor="auto-cap-conc">{t("Max concurrency cap")}</Label>
                <Input
                  id="auto-cap-conc"
                  type="number"
                  min={1}
                  max={256}
                  value={capConc}
                  disabled={savingAuto}
                  onChange={(e) => setCapConc(e.target.value)}
                />
                <p className="text-muted-foreground text-xs">{t("1–256, default 128")}</p>
              </div>
            </div>

            <div className="grid gap-3 sm:grid-cols-3">
              <div className="grid gap-1.5">
                <Label htmlFor="auto-cpu-high">{t("CPU pressure threshold (%)")}</Label>
                <Input
                  id="auto-cpu-high"
                  type="number"
                  value={cpuHigh}
                  disabled={savingAuto}
                  onChange={(e) => setCpuHigh(e.target.value)}
                />
                <p className="text-muted-foreground text-xs">{t("40–98%")}</p>
              </div>
              <div className="grid gap-1.5">
                <Label htmlFor="auto-mem-high">{t("Memory pressure threshold (%)")}</Label>
                <Input
                  id="auto-mem-high"
                  type="number"
                  value={memHigh}
                  disabled={savingAuto}
                  onChange={(e) => setMemHigh(e.target.value)}
                />
                <p className="text-muted-foreground text-xs">{t("40–98%")}</p>
              </div>
              <div className="grid gap-1.5">
                <Label htmlFor="auto-disk-high">{t("Disk pressure threshold (%)")}</Label>
                <Input
                  id="auto-disk-high"
                  type="number"
                  value={diskHigh}
                  disabled={savingAuto}
                  onChange={(e) => setDiskHigh(e.target.value)}
                />
                <p className="text-muted-foreground text-xs">{t("40–99%")}</p>
              </div>
            </div>

            <div className="flex items-center justify-between gap-3 rounded-lg border px-3 py-2.5">
              <div className="grid gap-0.5">
                <Label htmlFor="auto-target-lease" className="cursor-pointer text-sm">
                  {t("Target host lease")}
                </Label>
                <p className="text-muted-foreground text-xs">
                  {t("Run only one task per target host at a time (prevents WAF bans and baseline pollution).")}
                </p>
              </div>
              <Switch
                id="auto-target-lease"
                checked={targetLease}
                disabled={savingAuto}
                onCheckedChange={setTargetLease}
              />
            </div>

            <div>
              <Button type="submit" disabled={savingAuto}>
                {savingAuto ? <Loader2Icon className="animate-spin" /> : <SaveIcon />}
                {savingAuto ? t("Saving…") : t("Save scaling settings")}
              </Button>
            </div>
          </form>

          {queue && (
            <div className="bg-muted/30 flex flex-wrap items-center gap-3 rounded-lg border px-3 py-2.5 text-xs">
              <span className="font-medium">{t("Current scheduler")}</span>
              <Badge variant="secondary" className="font-mono">
                {queue.mode}
              </Badge>
              <span className="font-mono">
                {t("Running {running}/{max}", {
                  running: queue.running,
                  max: queue.max_concurrent > 0 ? queue.max_concurrent : "∞",
                })}
              </span>
              <span className="font-mono">{t("Queued {count}", { count: queue.queued })}</span>
              <span
                className={cn(
                  "inline-flex rounded border px-1.5 py-0.5 text-[11px] font-medium",
                  queue.paused ? toneClasses.amber : toneClasses.green,
                )}
              >
                {queue.paused ? t("Paused") : t("Active")}
              </span>
              {queue.paused_reason && <span className="text-muted-foreground">{queue.paused_reason}</span>}
            </div>
          )}
        </CardContent>
      </Card>

      {/* Defaults */}
      <Card>
        <CardHeader>
          <CardTitle>{t("Default run budgets")}</CardTitle>
          <CardDescription>{t("Pre-filled limits for new runs unless overridden on the launch page.")}</CardDescription>
        </CardHeader>
        <CardContent>
          <form noValidate onSubmit={(e) => void handleSaveDefaults(e)} className="grid gap-4">
            {defaultsError && (
              <Alert variant="destructive">
                <AlertCircleIcon />
                <AlertDescription>{defaultsError}</AlertDescription>
              </Alert>
            )}
            <div className="grid gap-3 sm:grid-cols-2">
              <div className="grid gap-1.5">
                <Label htmlFor="def-max-rounds">{t("Max rounds")}</Label>
                <Input
                  id="def-max-rounds"
                  type="number"
                  value={maxRounds}
                  disabled={savingDefaults}
                  onChange={(e) => setMaxRounds(e.target.value)}
                />
                <p className="text-muted-foreground text-xs">{t("0 = 不限轮次（默认无限，跑到目标达成为止）")}</p>
              </div>
              <div className="grid gap-1.5">
                <Label htmlFor="def-max-duration">{t("Max duration (seconds)")}</Label>
                <Input
                  id="def-max-duration"
                  type="number"
                  value={maxDuration}
                  disabled={savingDefaults}
                  onChange={(e) => setMaxDuration(e.target.value)}
                />
                <p className="text-muted-foreground text-xs">{t("0 = 不限时长（默认无限，跑到 Bot 主动结束）")}</p>
              </div>
            </div>
            <div>
              <Button type="submit" disabled={savingDefaults}>
                {savingDefaults ? <Loader2Icon className="animate-spin" /> : <SaveIcon />}
                {savingDefaults ? t("Saving…") : t("Save defaults")}
              </Button>
            </div>
          </form>
        </CardContent>
      </Card>

      {/* Worker isolation read-only card */}
      <Card>
        <CardHeader>
          <CardTitle className="flex items-center gap-2 text-base">
            <BoxIcon className="text-muted-foreground size-4" aria-hidden="true" />
            {t("Worker isolation")}
          </CardTitle>
          <CardDescription>{t("Read-only sandbox enforcement reported by the runner.")}</CardDescription>
        </CardHeader>
        <CardContent className="grid gap-3 text-sm">
          <div className="grid gap-2 sm:grid-cols-2 lg:grid-cols-3">
            <div className="rounded-lg border px-3 py-2">
              <div className="text-muted-foreground text-xs">{t("Run isolation")}</div>
              <div className="mt-0.5 font-mono font-medium">{sandbox?.health?.run_isolation ?? "—"}</div>
            </div>
            <div className="rounded-lg border px-3 py-2">
              <div className="text-muted-foreground text-xs">{t("Lease protocol")}</div>
              <div className="mt-0.5 font-mono font-medium">
                {sandbox?.health?.lease_protocol !== undefined ? `v${sandbox.health.lease_protocol}` : "—"}
              </div>
            </div>
            <div className="rounded-lg border px-3 py-2">
              <div className="text-muted-foreground text-xs">{t("Active workers")}</div>
              <div className="mt-0.5 font-mono font-medium">{sandbox?.health?.workers ?? 0}</div>
            </div>
            <div className="rounded-lg border px-3 py-2">
              <div className="text-muted-foreground text-xs">{t("Docker backend")}</div>
              <div className="mt-0.5 font-mono font-medium">
                {sandbox?.health?.docker ? t("Connected") : t("Unavailable")}
              </div>
            </div>
            <div className="rounded-lg border px-3 py-2">
              <div className="text-muted-foreground text-xs">{t("Runner version")}</div>
              <div className="mt-0.5 font-mono font-medium">{sandbox?.health?.version ?? "—"}</div>
            </div>
            <div className="rounded-lg border px-3 py-2">
              <div className="text-muted-foreground text-xs">{t("Worker memory cap")}</div>
              <div className="mt-0.5 font-mono font-medium">{workerMemMb ? `${workerMemMb} MB` : "—"}</div>
            </div>
          </div>
          <p className="text-muted-foreground text-xs leading-relaxed">
            {t(
              "Each run executes inside a dedicated sandbox worker container with a read-only root filesystem, cap-drop ALL, no-new-privileges, Landlock enforcement, isolated network and egress proxy, and a non-root UID. Per-worker resource limits are configured via runner environment variables SAFEGUARD_WORKER_MEMORY_MB and SAFEGUARD_WORKER_CPUS. Pressure-aware mode only pauses launching newly queued runs and never terminates running workers.",
            )}
          </p>
        </CardContent>
      </Card>
    </div>
  );
}
