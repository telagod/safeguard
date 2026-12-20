"use client";

import * as React from "react";

import Link from "next/link";

import {
  ActivityIcon,
  BoxIcon,
  CpuIcon,
  HardDriveIcon,
  MemoryStickIcon,
  ServerIcon,
  Settings2Icon,
  SlidersHorizontalIcon,
} from "lucide-react";
import { Area, AreaChart, CartesianGrid, XAxis, YAxis } from "recharts";

import { Badge } from "@/components/ui/badge";
import { Button } from "@/components/ui/button";
import { Card } from "@/components/ui/card";
import { type ChartConfig, ChartContainer, ChartTooltip, ChartTooltipContent } from "@/components/ui/chart";
import { Progress } from "@/components/ui/progress";
import { Tabs, TabsContent, TabsList, TabsTrigger } from "@/components/ui/tabs";
import { snapshotLabel, useSnapshot } from "@/hooks/use-snapshot";
import { intlLocale, t } from "@/i18n";
import { api } from "@/lib/api";
import { formatBytes } from "@/lib/format";
import { cn } from "@/lib/utils";

import { BudgetDiagnostics, DispatchStatus } from "./dispatch-diagnostics";

const perfChartConfig = {
  cpu_percent: { label: t("CPU"), color: "hsl(217 91% 60%)" },
  mem_percent: { label: t("Memory"), color: "hsl(263 70% 60%)" },
  runner_cpu_percent: { label: t("Sandbox CPU"), color: "hsl(160 60% 45%)" },
} satisfies ChartConfig;

function fmtSize(bytes: number | null | undefined): string {
  if (bytes == null || !Number.isFinite(bytes) || bytes <= 0) return "0 B";
  const tb = 1024 ** 4;
  if (bytes >= tb) return `${(bytes / tb).toFixed(2)} TB`;
  return formatBytes(bytes);
}

function fmtUptime(sec: number): string {
  if (!Number.isFinite(sec) || sec <= 0) return "0s";
  const d = Math.floor(sec / 86400);
  const h = Math.floor((sec % 86400) / 3600);
  const m = Math.floor((sec % 3600) / 60);
  if (d > 0) return `${d}d ${h}h`;
  if (h > 0) return `${h}h ${m}m`;
  if (m > 0) return `${m}m`;
  return `${Math.floor(sec)}s`;
}

function fmtSampleTime(unixSec: number): string {
  if (!unixSec) return "";
  return new Date(unixSec * 1000).toLocaleTimeString(intlLocale, {
    hour: "2-digit",
    minute: "2-digit",
    second: "2-digit",
    hour12: false,
  });
}

function pressureBadgeClass(pressure: string): string {
  switch (pressure) {
    case "critical":
      return "border-red-500/30 bg-red-500/10 text-red-400";
    case "high":
      return "border-orange-500/30 bg-orange-500/10 text-orange-400";
    case "elevated":
      return "border-amber-500/30 bg-amber-500/10 text-amber-400";
    case "normal":
      return "border-emerald-500/30 bg-emerald-500/10 text-emerald-400";
    default:
      return "text-muted-foreground";
  }
}

function pressureLabel(pressure: string): string {
  switch (pressure) {
    case "critical":
      return t("Critical");
    case "high":
      return t("High");
    case "elevated":
      return t("Elevated");
    case "normal":
      return t("Normal");
    default:
      return t("Unknown");
  }
}

function progressBarTone(pct: number, warn = 70, high = 85): string {
  if (pct >= high) return "[&_[data-slot=progress-indicator]]:bg-red-500";
  if (pct >= warn) return "[&_[data-slot=progress-indicator]]:bg-amber-500";
  return "[&_[data-slot=progress-indicator]]:bg-blue-500";
}

export function ServerPerfPanel() {
  const snapshot = useSnapshot("system-metrics", api.systemMetrics);
  const { value: data, error } = snapshot;

  const chartData = React.useMemo(() => {
    const hist = Array.isArray(data?.history) ? data.history : [];
    return hist.map((p) => ({
      ...p,
      time: fmtSampleTime(p.timestamp_unix),
    }));
  }, [data?.history]);

  const telemetryFault = data?.autoscaler?.dispatch_block_reason?.startsWith("telemetry_");
  const host = telemetryFault ? undefined : data?.host;
  const proc = data?.process;
  const runner = data?.runner;
  const auto = data?.autoscaler;
  const runnerContainers = runner?.containers ?? [];
  const autoTasks = auto?.tasks ?? [];
  const pressure = error || telemetryFault ? "" : (host?.pressure ?? auto?.pressure ?? "");
  const effectiveMemPct = host ? Math.max(host.mem_percent, host.cgroup_mem_percent ?? 0) : 0;

  return (
    <Card className="min-w-0 p-4 [overflow-wrap:anywhere]">
      <div className="mb-3 flex flex-wrap items-center justify-between gap-2">
        <div className="flex flex-wrap items-center gap-2">
          <div className="flex items-center gap-1.5 text-xs font-semibold">
            <ServerIcon className="size-3.5 text-muted-foreground" />
            {t("Server performance & worker scaling")}
          </div>
          <Badge variant="outline" className={cn("text-[10px]", pressureBadgeClass(pressure))}>
            {pressureLabel(pressure)}
          </Badge>
          {auto && (
            <Badge variant="outline" className="font-mono text-[10px] text-muted-foreground">
              {auto.mode === "auto"
                ? t("Auto {min}–{max}", { min: auto.min_workers, max: auto.max_workers })
                : t("Fixed {n}", { n: auto.fixed_workers })}
            </Badge>
          )}
        </div>

        <div className="flex flex-wrap items-center gap-3 text-[10px] text-muted-foreground">
          {!!data?.timestamp_unix && (
            <span>
              {t("Host sample")} · {fmtSampleTime(data.timestamp_unix)}
            </span>
          )}
          {host && (
            <span className="font-mono">
              {t("{cores} vCPU · Load {l1} / {l5} / {l15}", {
                cores: host.cpu_cores,
                l1: host.load1.toFixed(2),
                l5: host.load5.toFixed(2),
                l15: host.load15.toFixed(2),
              })}
            </span>
          )}
          {proc && (
            <span className="hidden font-mono sm:inline">
              {t("Uptime {uptime}", { uptime: fmtUptime(proc.uptime_seconds) })}
            </span>
          )}
          <Link
            href="/system/settings"
            className="flex items-center gap-1 text-muted-foreground transition-colors hover:text-foreground"
          >
            <Settings2Icon className="size-3" />
            {t("Configure")}
          </Link>
        </div>
      </div>

      {error && (
        <div role="alert" className="flex flex-wrap items-center gap-2 text-destructive text-xs">
          <span>{snapshotLabel(snapshot)}</span>
          <Button variant="outline" size="xs" disabled={snapshot.refreshing} onClick={() => void snapshot.refresh()}>
            {t("Retry")}
          </Button>
        </div>
      )}
      {!data ? (
        <div className="rounded-lg border bg-muted/20 px-3 py-6 text-center text-xs text-muted-foreground">
          {error ? t("Server telemetry unavailable") : t("Loading…")}
        </div>
      ) : (
        <div className="flex flex-col gap-3">
          <DispatchStatus auto={auto} stale={!!error} />
          {/* Top 4 compact metric cards */}
          <div className="grid grid-cols-2 gap-3 lg:grid-cols-4">
            {/* CPU */}
            <div className="rounded-lg border bg-muted/15 p-3">
              <div className="mb-1 flex items-center justify-between text-[10px] text-muted-foreground">
                <span className="flex items-center gap-1">
                  <CpuIcon className="size-3" />
                  {t("CPU")}
                </span>
                <span className="font-mono font-semibold text-foreground tabular-nums">
                  {host ? `${host.cpu_percent.toFixed(1)}%` : "—"}
                </span>
              </div>
              {host && (
                <Progress
                  aria-label={t("CPU")}
                  value={host.cpu_percent}
                  className={cn("h-1.5", progressBarTone(host.cpu_percent, 65, auto?.cpu_high_percent ?? 80))}
                />
              )}
              <div className="mt-1.5 flex items-center justify-between text-[10px] text-muted-foreground">
                <span>{host ? t("EMA {ema}%", { ema: host.cpu_ema.toFixed(1) }) : "—"}</span>
                <span className="font-mono">{host ? t("{cores} cores", { cores: host.cpu_cores }) : ""}</span>
              </div>
            </div>

            {/* Memory */}
            <div className="rounded-lg border bg-muted/15 p-3">
              <div className="mb-1 flex items-center justify-between text-[10px] text-muted-foreground">
                <span className="flex items-center gap-1">
                  <MemoryStickIcon className="size-3" />
                  {t("Memory")}
                </span>
                <span className="font-mono font-semibold text-foreground tabular-nums">
                  {host ? `${effectiveMemPct.toFixed(1)}%` : "—"}
                </span>
              </div>
              {host && (
                <Progress
                  aria-label={t("Memory")}
                  value={effectiveMemPct}
                  className={cn("h-1.5", progressBarTone(effectiveMemPct, 73, auto?.mem_high_percent ?? 85))}
                />
              )}
              <div className="mt-1.5 flex items-center justify-between gap-2 text-[10px] text-muted-foreground">
                <span className="truncate font-mono">
                  {host ? `${fmtSize(host.mem_used_bytes)} / ${fmtSize(host.mem_total_bytes)}` : "—"}
                </span>
                {host?.cgroup_mem_limit_bytes ? (
                  <span className="shrink-0 font-mono text-amber-400">
                    {t("cg {pct}%", { pct: (host.cgroup_mem_percent ?? 0).toFixed(0) })}
                  </span>
                ) : null}
              </div>
            </div>

            {/* Disk */}
            <div className="rounded-lg border bg-muted/15 p-3">
              <div className="mb-1 flex items-center justify-between text-[10px] text-muted-foreground">
                <span className="flex items-center gap-1">
                  <HardDriveIcon className="size-3" />
                  {t("Disk")}
                </span>
                <span className="font-mono font-semibold text-foreground tabular-nums">
                  {host ? `${host.disk_percent.toFixed(1)}%` : "—"}
                </span>
              </div>
              {host && (
                <Progress
                  aria-label={t("Disk")}
                  value={host.disk_percent}
                  className={cn("h-1.5", progressBarTone(host.disk_percent, 80, 95))}
                />
              )}
              <div className="mt-1.5 flex items-center justify-between gap-2 text-[10px] text-muted-foreground">
                <span className="truncate font-mono">
                  {host ? `${fmtSize(host.disk_used_bytes)} / ${fmtSize(host.disk_total_bytes)}` : "—"}
                </span>
                <span className="truncate font-mono">{host?.disk_path ?? "—"}</span>
              </div>
            </div>

            {/* Workers & Sandbox */}
            <div className="rounded-lg border bg-muted/15 p-3">
              <div className="mb-1 flex items-center justify-between text-[10px] text-muted-foreground">
                <span className="flex items-center gap-1">
                  <SlidersHorizontalIcon className="size-3" />
                  {t("Workers & Sandbox")}
                </span>
                <span className="font-mono font-semibold text-foreground tabular-nums">
                  {auto ? `${auto.total_active_workers} / ${auto.total_desired_workers}` : "—"}
                </span>
              </div>
              <div className="mt-1 flex items-center justify-between text-[10px]">
                <span className="text-muted-foreground">
                  {auto
                    ? t("{busy} busy · {tasks} tasks", {
                        busy: auto.total_busy_workers,
                        tasks: auto.active_tasks,
                      })
                    : "—"}
                </span>
                {auto && auto.rate_limited_profiles > 0 && (
                  <Badge variant="outline" className="border-amber-500/30 bg-amber-500/10 text-[9px] text-amber-400">
                    {t("429 ×{n}", { n: auto.rate_limited_profiles })}
                  </Badge>
                )}
              </div>
              <div className="mt-1.5 truncate font-mono text-[10px] text-muted-foreground">
                {(() => {
                  if (!runner) return "—";
                  if (runner.sandbox_mode !== "required") {
                    return t("Panel RSS {rss} · {g} goroutines", {
                      rss: fmtSize(proc?.rss_bytes ?? proc?.heap_sys_bytes ?? 0),
                      g: proc?.goroutines ?? 0,
                    });
                  }
                  if (!runner.reachable) return t("Runner unreachable");
                  return t("Runner {w}W / {p}P · {mem}", {
                    w: runner.running_workers,
                    p: runner.running_proxies,
                    mem: fmtSize(runner.total_mem_bytes),
                  });
                })()}
              </div>
            </div>
          </div>

          {/* Trend chart + Tabs */}
          <div className="grid grid-cols-1 gap-3 lg:grid-cols-12">
            <div className="rounded-lg border bg-muted/10 p-3 lg:col-span-6">
              <div className="mb-2 flex items-center justify-between">
                <div className="flex items-center gap-1.5 text-[11px] font-medium">
                  <ActivityIcon className="size-3 text-muted-foreground" />
                  {t("5-minute resource trend")}
                </div>
                <div className="flex items-center gap-3 text-[9px] text-muted-foreground">
                  <span className="flex items-center gap-1">
                    <span
                      className="inline-block size-2 rounded-sm"
                      style={{ background: perfChartConfig.cpu_percent.color }}
                    />
                    {t("CPU")}
                  </span>
                  <span className="flex items-center gap-1">
                    <span
                      className="inline-block size-2 rounded-sm"
                      style={{ background: perfChartConfig.mem_percent.color }}
                    />
                    {t("Memory")}
                  </span>
                  <span className="flex items-center gap-1">
                    <span
                      className="inline-block size-2 rounded-sm"
                      style={{ background: perfChartConfig.runner_cpu_percent.color }}
                    />
                    {t("Sandbox CPU")}
                  </span>
                </div>
              </div>

              {chartData.length === 0 ? (
                <div className="flex h-40 items-center justify-center text-xs text-muted-foreground">
                  {t("Collecting performance samples…")}
                </div>
              ) : (
                <ChartContainer config={perfChartConfig} className="h-40 w-full">
                  <AreaChart data={chartData} margin={{ top: 4, right: 6, left: -16, bottom: 0 }}>
                    <CartesianGrid vertical={false} strokeDasharray="3 3" strokeOpacity={0.2} />
                    <XAxis
                      dataKey="time"
                      tickLine={false}
                      axisLine={false}
                      tick={{ fontSize: 9 }}
                      interval="preserveStartEnd"
                    />
                    <YAxis
                      domain={[0, 100]}
                      tickFormatter={(v) => `${v}%`}
                      tickLine={false}
                      axisLine={false}
                      tick={{ fontSize: 9 }}
                      width={38}
                    />
                    <ChartTooltip
                      cursor={false}
                      content={
                        <ChartTooltipContent
                          indicator="line"
                          formatter={(value, name, item) => {
                            const payload = item?.payload as
                              | { active_workers?: number; desired_workers_total?: number }
                              | undefined;
                            const label =
                              (perfChartConfig as Record<string, { label: string }>)[String(name)]?.label ??
                              String(name);
                            return (
                              <div className="flex w-full items-center justify-between gap-4">
                                <span>{label}</span>
                                <span className="font-mono font-semibold tabular-nums">
                                  {Number(value).toFixed(1)}%
                                  {name === "cpu_percent" && payload
                                    ? ` (${payload.active_workers ?? 0}/${payload.desired_workers_total ?? 0}W)`
                                    : ""}
                                </span>
                              </div>
                            );
                          }}
                        />
                      }
                    />
                    <Area
                      type="monotone"
                      dataKey="cpu_percent"
                      stroke="var(--color-cpu_percent)"
                      fill="var(--color-cpu_percent)"
                      fillOpacity={0.18}
                      strokeWidth={1.5}
                      isAnimationActive={false}
                    />
                    <Area
                      type="monotone"
                      dataKey="mem_percent"
                      stroke="var(--color-mem_percent)"
                      fill="var(--color-mem_percent)"
                      fillOpacity={0.12}
                      strokeWidth={1.5}
                      isAnimationActive={false}
                    />
                    <Area
                      type="monotone"
                      dataKey="runner_cpu_percent"
                      stroke="var(--color-runner_cpu_percent)"
                      fill="var(--color-runner_cpu_percent)"
                      fillOpacity={0.08}
                      strokeWidth={1.25}
                      isAnimationActive={false}
                    />
                  </AreaChart>
                </ChartContainer>
              )}
            </div>

            <div className="min-w-0 rounded-lg border bg-muted/10 p-3 lg:col-span-6">
              <Tabs defaultValue="scaling" className="h-full">
                <div className="mb-2 flex min-w-0 flex-wrap items-center justify-between gap-2">
                  <TabsList className="h-auto max-w-full flex-wrap">
                    <TabsTrigger value="scaling" className="px-2.5 text-[11px]">
                      {t("Worker scaling")}
                    </TabsTrigger>
                    <TabsTrigger value="containers" className="px-2.5 text-[11px]">
                      {t("Sandbox containers")} ({runnerContainers.length})
                    </TabsTrigger>
                  </TabsList>
                  {proc && (
                    <span className="hidden font-mono text-[10px] text-muted-foreground sm:inline">
                      {t("Heap {heap} · {g}G", {
                        heap: fmtSize(proc.heap_alloc_bytes),
                        g: proc.goroutines,
                      })}
                    </span>
                  )}
                </div>

                <TabsContent value="scaling" className="mt-0 min-w-0 space-y-2">
                  <p className="text-muted-foreground text-xs">{t("Paused tasks may be absent from these metrics.")}</p>
                  {!auto || autoTasks.length === 0 ? (
                    <div className="flex h-36 flex-col items-center justify-center gap-1 rounded-md border border-dashed px-3 text-center">
                      <span className="text-xs text-muted-foreground">
                        {error || !Array.isArray(auto?.tasks) ? t("Unavailable") : t("No active tasks running")}
                      </span>
                      {auto && (
                        <span className="font-mono text-[10px] text-muted-foreground">
                          {auto.mode === "auto"
                            ? t("Bounds {min}–{max} · CPU < {cpu}% · Mem < {mem}%", {
                                min: auto.min_workers,
                                max: auto.max_workers,
                                cpu: auto.cpu_high_percent,
                                mem: auto.mem_high_percent,
                              })
                            : t("Fixed {n} workers per task", { n: auto.fixed_workers })}
                        </span>
                      )}
                    </div>
                  ) : (
                    <div className="flex max-h-[min(55dvh,30rem)] min-w-0 flex-col gap-1.5 overflow-y-auto pr-1">
                      {autoTasks.map((tk) => (
                        <div key={tk.task_id} className="min-w-0 rounded-md border bg-background/60 px-2.5 py-2">
                          <div className="flex min-w-0 flex-wrap items-center justify-between gap-2 text-xs">
                            <Link
                              href={`/function/tasks/detail?id=${encodeURIComponent(tk.task_id)}`}
                              className="min-w-0 font-medium underline underline-offset-2"
                            >
                              #{tk.task_id} {tk.task_name || t("Unnamed task")}
                            </Link>
                            <div className="flex shrink-0 items-center gap-1.5 font-mono text-[10px]">
                              {tk.rate_limit_backoff > 0 && (
                                <Badge
                                  variant="outline"
                                  className="border-amber-500/30 bg-amber-500/10 text-[9px] text-amber-400"
                                >
                                  {t("Backoff L{n}", { n: tk.rate_limit_backoff })}
                                </Badge>
                              )}
                              <span className="font-semibold text-foreground">
                                {tk.active_workers}/{tk.desired_workers}W
                              </span>
                              <span className="text-muted-foreground">
                                ({t("{busy} busy", { busy: tk.busy_workers })})
                              </span>
                            </div>
                          </div>
                          <div className="mt-1 flex flex-wrap items-center justify-between gap-2 text-[10px] text-muted-foreground">
                            <span>{tk.reason}</span>
                            <span className="shrink-0 font-mono">
                              {t("LLM {lc} · Host {sc}", { lc: tk.llm_cap, sc: tk.server_cap })}
                              {tk.effective_rpm > 0 ? ` · ${tk.effective_rpm.toFixed(0)} RPM` : ` · ${t("Unlimited")}`}
                            </span>
                          </div>
                          <BudgetDiagnostics budget={tk.budget} stale={!!error} />
                        </div>
                      ))}
                    </div>
                  )}
                </TabsContent>

                <TabsContent value="containers" className="mt-0">
                  {(() => {
                    if (!runner || runner.sandbox_mode !== "required") {
                      return (
                        <div className="flex h-36 items-center justify-center rounded-md border border-dashed px-3 text-center text-xs text-muted-foreground">
                          {t("Sandbox mode is off (commands run locally on panel)")}
                        </div>
                      );
                    }
                    if (!runner.reachable) {
                      return (
                        <div className="flex h-36 items-center justify-center rounded-md border border-amber-500/20 bg-amber-500/5 px-3 text-center text-xs text-amber-400">
                          {t("Runner unreachable: {error}", { error: runner.error ?? t("unknown error") })}
                        </div>
                      );
                    }
                    if (runnerContainers.length === 0) {
                      return (
                        <div className="flex h-36 items-center justify-center rounded-md border border-dashed px-3 text-center text-xs text-muted-foreground">
                          {t("No running sandbox containers")}
                        </div>
                      );
                    }
                    return (
                      <div className="flex max-h-40 flex-col gap-1.5 overflow-y-auto pr-1">
                        {runnerContainers.map((c) => (
                          <div
                            key={c.id}
                            className="flex items-center justify-between gap-2 rounded-md border bg-background/60 px-2.5 py-1.5 text-[11px]"
                          >
                            <div className="flex min-w-0 items-center gap-2">
                              <BoxIcon className="size-3.5 shrink-0 text-muted-foreground" />
                              <div className="min-w-0">
                                <div className="truncate font-mono text-[11px] font-medium">{c.name}</div>
                                <div className="text-[10px] text-muted-foreground">
                                  #{c.task_id ?? "—"} · {c.component ?? c.state} · {c.pids} PIDs
                                </div>
                              </div>
                            </div>
                            <div className="shrink-0 text-right font-mono text-[10px]">
                              <div className="text-foreground">{c.cpu_percent.toFixed(1)}% CPU</div>
                              <div className="text-muted-foreground">
                                {fmtSize(c.mem_bytes)}
                                {c.mem_limit > 0 ? ` / ${fmtSize(c.mem_limit)}` : ""}
                              </div>
                            </div>
                          </div>
                        ))}
                      </div>
                    );
                  })()}
                </TabsContent>
              </Tabs>
            </div>
          </div>
        </div>
      )}
    </Card>
  );
}
