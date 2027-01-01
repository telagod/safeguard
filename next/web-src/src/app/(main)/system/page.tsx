"use client";

import * as React from "react";

import Link from "next/link";

import {
  AlertTriangleIcon,
  ContainerIcon,
  CpuIcon,
  HardDriveIcon,
  LayersIcon,
  MemoryStickIcon,
  RefreshCwIcon,
  SearchIcon,
  ShieldCheckIcon,
  Trash2Icon,
} from "lucide-react";
import { toast } from "sonner";

import { DataToolbar } from "@/components/data/data-toolbar";
import { ListError } from "@/components/data/list-state";
import { type ColumnDef, ResponsiveDataTable } from "@/components/data/responsive-data-table";
import { PageHeader } from "@/components/shell/app-shell";
import { StatusBadge } from "@/components/status-badge";
import { Sparkline } from "@/components/system/sparkline";
import { Alert, AlertDescription, AlertTitle } from "@/components/ui/alert";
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
import { Card, CardContent, CardDescription, CardHeader, CardTitle } from "@/components/ui/card";
import { Input } from "@/components/ui/input";
import { Progress } from "@/components/ui/progress";
import { Skeleton } from "@/components/ui/skeleton";
import { Tabs, TabsContent, TabsList, TabsTrigger } from "@/components/ui/tabs";
import { useQueryState } from "@/hooks/use-query-state";
import { useSnapshot } from "@/hooks/use-snapshot";
import { t } from "@/i18n";
import { api } from "@/lib/api";
import { formatBytes, formatShortDateTime, formatTokens } from "@/lib/format";
import { formatRelativeTime } from "@/lib/time";
import type { AuditEntry, ContainerMetric, HostSample } from "@/lib/types";
import { cn } from "@/lib/utils";

const SYSTEM_TABS = ["sandbox", "queue", "audit"] as const;

export default function SystemPage() {
  const [tab, setTab] = useQueryState("tab", "sandbox", SYSTEM_TABS);
  const [auditQuery, setAuditQuery] = React.useState("");
  const [auditActionFilter, setAuditActionFilter] = React.useState("");
  const [purgeOpen, setPurgeOpen] = React.useState(false);
  const [purging, setPurging] = React.useState(false);
  const [fallbackHistory, setFallbackHistory] = React.useState<HostSample[]>([]);

  const snap = useSnapshot(
    "system:monitor",
    async (signal) => {
      const [metrics, sandbox, queue, runsRes] = await Promise.all([
        api.systemMetrics(signal),
        api.systemSandbox(signal),
        api.systemQueue(signal),
        api.runs(signal).catch(() => ({ items: [] })),
      ]);
      return { metrics, sandbox, queue, runs: runsRes.items ?? [] };
    },
    4_000,
  );

  const auditSnap = useSnapshot("system:audit", (signal) => api.auditLog(200, signal), 15_000);

  const metrics = snap.value?.metrics;
  const sandbox = snap.value?.sandbox;
  const queue = snap.value?.queue ?? metrics?.scheduler;
  const runs = snap.value?.runs ?? [];

  // Keep a rolling 30-sample buffer when backend metrics.history is empty.
  React.useEffect(() => {
    const sample = metrics?.host;
    if (!sample) return;
    setFallbackHistory((prev) => {
      if (prev.length > 0 && prev[prev.length - 1]?.ts === sample.ts) return prev;
      return [...prev.slice(-29), sample];
    });
  }, [metrics?.host]);

  const history = metrics?.history && metrics.history.length > 1 ? metrics.history : fallbackHistory;
  const cpuSeries = React.useMemo(() => history.map((h) => h.cpu_percent), [history]);
  const memSeries = React.useMemo(() => history.map((h) => h.mem_percent), [history]);
  const loadSeries = React.useMemo(() => history.map((h) => h.load1), [history]);

  const activeRuns = React.useMemo(() => runs.filter((r) => r.status === "running" || r.status === "queued"), [runs]);

  const auditItems = auditSnap.value?.items ?? [];
  const auditActions = React.useMemo(() => {
    const set = new Set<string>();
    for (const item of auditItems) if (item.action) set.add(item.action);
    return [...set].sort();
  }, [auditItems]);

  const filteredAudit = React.useMemo(() => {
    const q = auditQuery.trim().toLowerCase();
    return auditItems.filter((entry) => {
      if (auditActionFilter && entry.action !== auditActionFilter) return false;
      if (!q) return true;
      const ip = (entry as AuditEntry & { ip?: string }).ip ?? "";
      return (
        entry.actor.toLowerCase().includes(q) ||
        entry.action.toLowerCase().includes(q) ||
        (entry.target ?? "").toLowerCase().includes(q) ||
        (entry.detail ?? "").toLowerCase().includes(q) ||
        ip.toLowerCase().includes(q)
      );
    });
  }, [auditItems, auditQuery, auditActionFilter]);

  async function handleConfirmPurge() {
    setPurging(true);
    try {
      const res = await api.purgeEgress();
      toast.success(t("Purged {count} egress events", { count: res.deleted }));
      setPurgeOpen(false);
    } catch (err) {
      toast.error((err as Error).message);
      setPurgeOpen(false);
    } finally {
      setPurging(false);
    }
  }

  const host = metrics?.host;
  const diskUsedBytes = host ? Math.max(0, host.disk_total_bytes - host.disk_free_bytes) : 0;
  const health = sandbox?.health ?? metrics?.sandbox;
  const runner = metrics?.runner;

  const containerColumns = React.useMemo<ColumnDef<ContainerMetric>[]>(
    () => [
      {
        key: "name",
        header: t("Container"),
        mobile: "primary",
        className: "font-mono text-xs font-medium break-all",
        render: (c) => (
          <div className="flex flex-wrap items-center gap-1.5">
            <span className="font-mono text-xs font-medium break-all">{c.name}</span>
            <Badge variant="outline" className="font-mono text-[10px]">
              {c.component || "worker"}
            </Badge>
          </div>
        ),
      },
      {
        key: "state",
        header: t("State"),
        mobile: "secondary",
        render: (c) => (
          <Badge
            variant="outline"
            className={cn(
              "text-[11px]",
              c.state === "running"
                ? "border-emerald-500/30 bg-emerald-500/10 text-emerald-700 dark:text-emerald-300"
                : "text-muted-foreground",
            )}
          >
            {c.state}
          </Badge>
        ),
      },
      {
        key: "run",
        header: t("Run"),
        mobile: "secondary",
        className: "font-mono text-xs",
        render: (c) =>
          c.task_id ? (
            <Link href={`/runs/detail?id=${encodeURIComponent(c.task_id)}`} className="text-primary hover:underline">
              {c.task_id.slice(0, 14)}
            </Link>
          ) : (
            "—"
          ),
      },
      {
        key: "cpu",
        header: t("CPU"),
        mobile: "meta",
        headerClassName: "text-right",
        className: "text-right font-mono text-xs tabular-nums",
        render: (c) => `${c.cpu_percent.toFixed(1)}%`,
      },
      {
        key: "memory",
        header: t("Memory"),
        mobile: "meta",
        headerClassName: "text-right",
        className: "text-right font-mono text-xs tabular-nums",
        render: (c) => `${formatBytes(c.mem_bytes)}${c.mem_limit > 0 ? ` / ${formatBytes(c.mem_limit)}` : ""}`,
      },
      {
        key: "pids",
        header: t("PIDs"),
        mobile: "meta",
        headerClassName: "text-right",
        className: "text-right font-mono text-xs tabular-nums",
        render: (c) => c.pids,
      },
    ],
    [],
  );

  const auditColumns = React.useMemo<ColumnDef<AuditEntry>[]>(
    () => [
      {
        key: "action",
        header: t("Action"),
        mobile: "primary",
        headerClassName: "w-40",
        render: (entry) => (
          <Badge variant="outline" className="font-mono text-[11px]">
            {entry.action}
          </Badge>
        ),
      },
      {
        key: "actor",
        header: t("Actor"),
        mobile: "secondary",
        headerClassName: "w-28",
        className: "font-mono text-xs",
        render: (entry) => {
          const ip = (entry as AuditEntry & { ip?: string }).ip;
          return (
            <div className="grid">
              <span>{entry.actor}</span>
              {ip && <span className="text-muted-foreground text-[10px]">{ip}</span>}
            </div>
          );
        },
      },
      {
        key: "target",
        header: t("Target"),
        mobile: "secondary",
        className: "max-w-[240px] truncate font-mono text-xs",
        render: (entry) => (
          <span title={entry.target ?? ""} className="block truncate">
            {entry.target || "—"}
          </span>
        ),
      },
      {
        key: "detail",
        header: t("Detail"),
        mobile: "meta",
        className: "text-muted-foreground max-w-[320px] truncate font-mono text-xs",
        render: (entry) => entry.detail || "—",
      },
      {
        key: "ts",
        header: t("Time"),
        mobile: "meta",
        headerClassName: "w-36",
        className: "font-mono text-xs whitespace-nowrap",
        render: (entry) => formatShortDateTime(entry.ts),
      },
    ],
    [],
  );

  return (
    <div className="grid min-w-0 grid-cols-1 gap-4 [&>*]:min-w-0">
      <PageHeader
        title={t("System")}
        description={t("Live host resources, sandbox runner isolation, scheduler queue, and audit trail.")}
        actions={
          <>
            <Button
              type="button"
              variant="outline"
              size="sm"
              onClick={() => {
                void snap.refresh(true);
                void auditSnap.refresh(true);
              }}
            >
              <RefreshCwIcon className={snap.refreshing ? "animate-spin" : undefined} />
              {t("Refresh")}
            </Button>
            <Button type="button" variant="outline" size="sm" onClick={() => setPurgeOpen(true)}>
              <Trash2Icon className="size-3.5" />
              {t("Purge egress")}
            </Button>
          </>
        }
      />

      {snap.error && <ListError error={snap.error} onRetry={() => void snap.refresh(true)} />}

      {(sandbox?.error || metrics?.runner_error) && (
        <Alert variant="destructive">
          <AlertTriangleIcon />
          <AlertTitle>{t("Runner warning")}</AlertTitle>
          <AlertDescription>{sandbox?.error || metrics?.runner_error}</AlertDescription>
        </Alert>
      )}

      {/* Host metrics strip */}
      {!host ? (
        <div className="grid grid-cols-1 gap-3 sm:grid-cols-2 lg:grid-cols-3 xl:grid-cols-4">
          <Skeleton className="h-32 rounded-xl" />
          <Skeleton className="h-32 rounded-xl" />
          <Skeleton className="h-32 rounded-xl" />
          <Skeleton className="h-32 rounded-xl" />
        </div>
      ) : (
        <div className="grid grid-cols-1 gap-3 sm:grid-cols-2 lg:grid-cols-3 xl:grid-cols-4">
          <Card size="sm">
            <CardContent className="grid gap-2">
              <div className="flex items-center justify-between gap-2">
                <span className="text-muted-foreground flex items-center gap-1.5 text-xs">
                  <CpuIcon className="size-3.5" aria-hidden="true" />
                  {t("CPU")}
                </span>
                <span className="text-muted-foreground font-mono text-[11px]">
                  {t("{cores} cores", { cores: host.cpu_count })}
                </span>
              </div>
              <div className="flex items-baseline justify-between gap-2">
                <span className="font-mono text-2xl font-semibold tabular-nums">{host.cpu_percent.toFixed(1)}%</span>
                <span className="text-muted-foreground font-mono text-[11px]">EMA {host.cpu_ema.toFixed(1)}%</span>
              </div>
              <Sparkline values={cpuSeries} max={100} strokeClassName="text-blue-500" label={t("CPU trend")} />
            </CardContent>
          </Card>

          <Card size="sm">
            <CardContent className="grid gap-2">
              <div className="flex items-center justify-between gap-2">
                <span className="text-muted-foreground flex items-center gap-1.5 text-xs">
                  <MemoryStickIcon className="size-3.5" aria-hidden="true" />
                  {t("Memory")}
                </span>
                <span className="text-muted-foreground font-mono text-[11px]">
                  {formatBytes(host.mem_used_bytes)} / {formatBytes(host.mem_total_bytes)}
                </span>
              </div>
              <div className="flex items-baseline justify-between gap-2">
                <span className="font-mono text-2xl font-semibold tabular-nums">{host.mem_percent.toFixed(1)}%</span>
                <span className="text-muted-foreground font-mono text-[11px]">EMA {host.mem_ema.toFixed(1)}%</span>
              </div>
              <Sparkline values={memSeries} max={100} strokeClassName="text-emerald-500" label={t("Memory trend")} />
            </CardContent>
          </Card>

          <Card size="sm">
            <CardContent className="grid gap-2">
              <div className="flex items-center justify-between gap-2">
                <span className="text-muted-foreground flex items-center gap-1.5 text-xs">
                  <LayersIcon className="size-3.5" aria-hidden="true" />
                  {t("Load average")}
                </span>
                <span className="text-muted-foreground font-mono text-[11px]">1m / 5m / 15m</span>
              </div>
              <div className="flex items-baseline justify-between gap-2">
                <span className="font-mono text-2xl font-semibold tabular-nums">{host.load1.toFixed(2)}</span>
                <span className="text-muted-foreground font-mono text-xs tabular-nums">
                  {host.load5.toFixed(2)} · {host.load15.toFixed(2)}
                </span>
              </div>
              <Sparkline
                values={loadSeries}
                max={Math.max(host.cpu_count, 4)}
                strokeClassName="text-violet-500"
                label={t("Load trend")}
              />
            </CardContent>
          </Card>

          <Card size="sm">
            <CardContent className="grid gap-2">
              <div className="flex items-center justify-between gap-2">
                <span className="text-muted-foreground flex items-center gap-1.5 text-xs">
                  <HardDriveIcon className="size-3.5" aria-hidden="true" />
                  {t("Disk")}
                </span>
                <span className="text-muted-foreground font-mono text-[11px]">
                  {formatBytes(diskUsedBytes)} / {formatBytes(host.disk_total_bytes)}
                </span>
              </div>
              <div className="flex items-baseline justify-between gap-2">
                <span className="font-mono text-2xl font-semibold tabular-nums">{host.disk_percent.toFixed(1)}%</span>
                <span className="text-muted-foreground font-mono text-[11px]">
                  {t("{free} free", { free: formatBytes(host.disk_free_bytes) })}
                </span>
              </div>
              <div className="pt-2.5">
                <Progress value={Math.min(100, host.disk_percent)} className="h-2" />
              </div>
            </CardContent>
          </Card>
        </div>
      )}

      {/* Tabs: Sandbox & Runner, Scheduler & Queue, Audit log */}
      <Tabs value={tab} onValueChange={setTab} className="min-w-0 gap-4">
        <div className="max-w-full min-w-0 overflow-x-auto pb-1">
          <TabsList className="w-max sm:w-fit">
            <TabsTrigger value="sandbox">{t("Runner & sandbox")}</TabsTrigger>
            <TabsTrigger value="queue">
              {t("Scheduler & queue")}
              {queue && (
                <Badge variant="secondary" className="ml-1.5 font-mono text-[10px]">
                  {queue.running}/{queue.max_concurrent > 0 ? queue.max_concurrent : "∞"}
                </Badge>
              )}
            </TabsTrigger>
            <TabsTrigger value="audit">
              {t("Audit log")}
              <Badge variant="secondary" className="ml-1.5 font-mono text-[10px]">
                {auditItems.length}
              </Badge>
            </TabsTrigger>
          </TabsList>
        </div>

        <TabsContent value="sandbox" className="grid min-w-0 grid-cols-1 gap-4 [&>*]:min-w-0">
          <div className="grid min-w-0 grid-cols-1 gap-4 lg:grid-cols-2 [&>*]:min-w-0">
            <Card>
              <CardHeader>
                <CardTitle className="flex items-center gap-2 text-base">
                  <ShieldCheckIcon className="size-4 text-emerald-500" aria-hidden="true" />
                  {t("Sandbox health & isolation")}
                </CardTitle>
                <CardDescription>
                  {t("Runner configuration, lease protocol, and worker isolation limits.")}
                </CardDescription>
              </CardHeader>
              <CardContent className="grid gap-3 text-xs">
                <div className="flex flex-wrap gap-1.5">
                  <Badge
                    variant="outline"
                    className={cn(
                      sandbox?.configured
                        ? "border-emerald-500/30 bg-emerald-500/10 text-emerald-700 dark:text-emerald-300"
                        : "border-amber-500/30 bg-amber-500/10 text-amber-700 dark:text-amber-300",
                    )}
                  >
                    {sandbox?.configured ? t("Configured") : t("Not configured")}
                  </Badge>
                  {health && (
                    <>
                      <Badge
                        variant="outline"
                        className={cn(
                          health.ok
                            ? "border-emerald-500/30 bg-emerald-500/10 text-emerald-700 dark:text-emerald-300"
                            : "border-red-500/30 bg-red-500/10 text-red-700 dark:text-red-300",
                        )}
                      >
                        {health.ok ? t("Healthy") : t("Unhealthy")}
                      </Badge>
                      <Badge variant="secondary" className="font-mono">
                        {t("Docker")}: {health.docker ? t("OK") : t("Unavailable")}
                      </Badge>
                      {health.run_isolation && (
                        <Badge variant="outline" className="font-mono">
                          isolation={health.run_isolation}
                        </Badge>
                      )}
                      {health.lease_protocol !== undefined && (
                        <Badge variant="outline" className="font-mono">
                          lease v{health.lease_protocol}
                        </Badge>
                      )}
                      <Badge variant="outline" className="font-mono">
                        {t("{count} workers", { count: health.workers })}
                      </Badge>
                      {health.version && (
                        <Badge variant="outline" className="font-mono">
                          {health.version}
                        </Badge>
                      )}
                    </>
                  )}
                </div>

                {runner && (
                  <div className="grid grid-cols-1 gap-2.5 border-t pt-3 sm:grid-cols-3">
                    <div>
                      <p className="text-muted-foreground">{t("Worker memory cap")}</p>
                      <p className="mt-0.5 font-mono font-medium">
                        {runner.worker_memory_mb ? `${runner.worker_memory_mb} MB` : "—"}
                      </p>
                    </div>
                    <div>
                      <p className="text-muted-foreground">{t("Managed containers")}</p>
                      <p className="mt-0.5 font-mono font-medium">
                        {runner.managed_containers} ({runner.running_workers}w / {runner.running_proxies}p)
                      </p>
                    </div>
                    <div>
                      <p className="text-muted-foreground">{t("Container load")}</p>
                      <p className="mt-0.5 font-mono font-medium">
                        {runner.total_cpu_percent.toFixed(1)}% · {formatBytes(runner.total_mem_bytes)}
                      </p>
                    </div>
                  </div>
                )}
              </CardContent>
            </Card>

            <Card>
              <CardHeader>
                <CardTitle className="text-base">{t("Egress policy push")}</CardTitle>
                <CardDescription>
                  {t("Synchronization state between control plane and sandbox egress proxy.")}
                </CardDescription>
              </CardHeader>
              <CardContent className="grid gap-2.5 text-xs">
                <div className="flex items-center justify-between gap-2">
                  <span className="text-muted-foreground">{t("Sync status")}</span>
                  <Badge
                    variant="outline"
                    className={cn(
                      sandbox?.egress?.pushed
                        ? "border-emerald-500/30 bg-emerald-500/10 text-emerald-700 dark:text-emerald-300"
                        : "border-amber-500/30 bg-amber-500/10 text-amber-700 dark:text-amber-300",
                    )}
                  >
                    {sandbox?.egress?.pushed ? t("Pushed") : t("Pending")}
                  </Badge>
                </div>
                <div className="flex items-center justify-between gap-2">
                  <span className="text-muted-foreground">{t("Last pushed")}</span>
                  <span className="font-mono">
                    {sandbox?.egress?.last_push_at ? formatRelativeTime(sandbox.egress.last_push_at) : "—"}
                  </span>
                </div>
                {sandbox?.egress?.last_error && (
                  <Alert variant="destructive" className="mt-1">
                    <AlertDescription className="font-mono text-xs break-words">
                      {sandbox.egress.last_error}
                    </AlertDescription>
                  </Alert>
                )}
              </CardContent>
            </Card>
          </div>

          <Card className="min-w-0 overflow-hidden max-lg:border-0 max-lg:bg-transparent">
            <CardHeader className="max-lg:px-0">
              <CardTitle className="flex items-center gap-2 text-base">
                <ContainerIcon className="size-4" aria-hidden="true" />
                {t("Managed containers")}
              </CardTitle>
            </CardHeader>
            <CardContent className="p-0">
              <ResponsiveDataTable
                columns={containerColumns}
                rows={runner?.containers ?? []}
                getRowKey={(c) => c.id}
                empty={{
                  icon: <ContainerIcon />,
                  title: t("No managed containers"),
                  description: t("Worker and egress proxy containers will appear here when running."),
                }}
              />
            </CardContent>
          </Card>
        </TabsContent>

        <TabsContent value="queue" className="grid min-w-0 grid-cols-1 gap-4 [&>*]:min-w-0">
          {queue && (
            <div className="grid grid-cols-1 gap-3 sm:grid-cols-2 lg:grid-cols-3 xl:grid-cols-5">
              <Card size="sm">
                <CardContent>
                  <p className="text-muted-foreground text-xs">{t("Running")}</p>
                  <p className="mt-1 font-mono text-2xl font-semibold tabular-nums">{queue.running}</p>
                </CardContent>
              </Card>
              <Card size="sm">
                <CardContent>
                  <p className="text-muted-foreground text-xs">{t("Queued")}</p>
                  <p className="mt-1 font-mono text-2xl font-semibold tabular-nums">{queue.queued}</p>
                </CardContent>
              </Card>
              <Card size="sm">
                <CardContent>
                  <p className="text-muted-foreground text-xs">{t("Max concurrent")}</p>
                  <p className="mt-1 font-mono text-2xl font-semibold tabular-nums">
                    {queue.max_concurrent > 0 ? queue.max_concurrent : t("Unlimited")}
                  </p>
                </CardContent>
              </Card>
              <Card size="sm">
                <CardContent>
                  <p className="text-muted-foreground text-xs">{t("Mode")}</p>
                  <p className="mt-1 font-mono text-base font-semibold">{queue.mode}</p>
                </CardContent>
              </Card>
              <Card size="sm" className="sm:col-span-2 lg:col-span-1">
                <CardContent>
                  <p className="text-muted-foreground text-xs">{t("Pressure (CPU / Mem)")}</p>
                  <p className="mt-1 font-mono text-base font-semibold tabular-nums">
                    {host ? `${host.cpu_ema.toFixed(0)}% / ${host.mem_ema.toFixed(0)}%` : "—"}
                  </p>
                </CardContent>
              </Card>
            </div>
          )}

          {queue?.paused && (
            <Alert>
              <AlertTriangleIcon className="text-amber-500" />
              <AlertTitle>{t("Scheduler paused")}</AlertTitle>
              <AlertDescription>{queue.paused_reason || t("New queued runs are temporarily paused.")}</AlertDescription>
            </Alert>
          )}

          <Card>
            <CardHeader>
              <CardTitle className="text-base">{t("Active & queued runs")}</CardTitle>
              <CardDescription>{t("Click any run to inspect its live stream and policy controls.")}</CardDescription>
            </CardHeader>
            <CardContent>
              {activeRuns.length === 0 ? (
                <p className="text-muted-foreground py-6 text-center text-xs">{t("No running or queued runs.")}</p>
              ) : (
                <div className="divide-y rounded-lg border">
                  {activeRuns.map((run) => {
                    const blockedReason =
                      run.status === "queued"
                        ? run.queue_blocked_reason || (queue?.paused ? queue.paused_reason : "")
                        : "";
                    return (
                      <Link
                        key={run.id}
                        href={`/runs/detail?id=${encodeURIComponent(run.id)}`}
                        className="hover:bg-muted/40 flex flex-col gap-1.5 px-3.5 py-2.5 text-xs transition-colors"
                      >
                        <div className="flex flex-wrap items-center justify-between gap-2">
                          <div className="flex min-w-0 flex-wrap items-center gap-2">
                            <StatusBadge
                              domain="task"
                              value={run.status}
                              dot
                              className={run.status === "running" ? "[&>span:first-child]:animate-pulse" : undefined}
                            />
                            <span className="truncate font-mono font-medium">{run.target}</span>
                            <span className="text-muted-foreground font-mono">#{run.run_seq}</span>
                            {run.stagnant && run.status === "running" && (
                              <Badge
                                variant="outline"
                                className="border-amber-500/40 bg-amber-500/10 text-[10px] text-amber-700 dark:text-amber-300"
                              >
                                {t("Stagnant")}
                              </Badge>
                            )}
                          </div>
                          <div className="text-muted-foreground flex flex-wrap items-center gap-2 font-mono">
                            <span>
                              {run.rounds}
                              {run.max_rounds > 0 ? ` / ${run.max_rounds}` : " / ∞"}
                            </span>
                            <span>·</span>
                            <span>{formatTokens(run.tokens_used)}</span>
                            {(run.hyp_total ?? 0) > 0 && (
                              <>
                                <span>·</span>
                                <span title={t("Hypotheses")}>
                                  {t("Hyp {verified}/{total}", {
                                    verified: run.hyp_verified ?? 0,
                                    total: run.hyp_total ?? 0,
                                  })}
                                  {(run.hyp_active ?? 0) > 0 ? ` (${t("{count} active", { count: run.hyp_active ?? 0 })})` : ""}
                                </span>
                              </>
                            )}
                            {(run.expansion_cycle ?? 0) > 0 && (
                              <>
                                <span>·</span>
                                <span>{t("Cycle {cycle}", { cycle: run.expansion_cycle ?? 0 })}</span>
                              </>
                            )}
                            {run.last_progress_at && (
                              <>
                                <span>·</span>
                                <span title={formatShortDateTime(run.last_progress_at)}>
                                  {t("Progress {time}", { time: formatRelativeTime(run.last_progress_at) })}
                                </span>
                              </>
                            )}
                          </div>
                        </div>
                        {run.current_hypothesis && (
                          <p className="text-muted-foreground truncate text-[11px]" title={run.current_hypothesis}>
                            {t("Active hypothesis")}: {run.current_hypothesis}
                          </p>
                        )}
                        {blockedReason && (
                          <p className="text-[11px] text-amber-600 dark:text-amber-400">{blockedReason}</p>
                        )}
                      </Link>
                    );
                  })}
                </div>
              )}
            </CardContent>
          </Card>
        </TabsContent>

        <TabsContent value="audit" className="min-w-0 space-y-3">
          <DataToolbar
            search={
              <div className="relative">
                <SearchIcon
                  className="text-muted-foreground pointer-events-none absolute top-1/2 left-2.5 size-3.5 -translate-y-1/2"
                  aria-hidden="true"
                />
                <Input
                  value={auditQuery}
                  onChange={(e) => setAuditQuery(e.target.value)}
                  placeholder={t("Filter actor, target, or detail…")}
                  className="h-8 pl-8 text-xs"
                />
              </div>
            }
            filters={
              auditActions.length > 0 ? (
                <>
                  <button
                    type="button"
                    onClick={() => setAuditActionFilter("")}
                    className={cn(
                      "shrink-0 rounded-md border px-2 py-0.5 font-mono text-xs transition-colors",
                      auditActionFilter === ""
                        ? "border-primary bg-primary text-primary-foreground"
                        : "border-border text-muted-foreground hover:text-foreground",
                    )}
                  >
                    {t("All")}
                  </button>
                  {auditActions.map((act) => (
                    <button
                      key={act}
                      type="button"
                      onClick={() => setAuditActionFilter(act)}
                      className={cn(
                        "shrink-0 rounded-md border px-2 py-0.5 font-mono text-xs transition-colors",
                        auditActionFilter === act
                          ? "border-primary bg-primary text-primary-foreground"
                          : "border-border text-muted-foreground hover:text-foreground",
                      )}
                    >
                      {act}
                    </button>
                  ))}
                </>
              ) : undefined
            }
          />

          {auditSnap.error && <ListError error={auditSnap.error} onRetry={() => void auditSnap.refresh(true)} />}

          <Card className="min-w-0 overflow-hidden max-lg:border-0 max-lg:bg-transparent">
            <CardContent className="p-0">
              <ResponsiveDataTable
                columns={auditColumns}
                rows={filteredAudit}
                getRowKey={(entry) => String(entry.id)}
                empty={{
                  title: t("No audit entries found."),
                }}
              />
            </CardContent>
          </Card>
        </TabsContent>
      </Tabs>

      <AlertDialog open={purgeOpen} onOpenChange={setPurgeOpen}>
        <AlertDialogContent>
          <AlertDialogHeader>
            <AlertDialogTitle>{t("Purge recorded egress events?")}</AlertDialogTitle>
            <AlertDialogDescription>
              {t(
                "This permanently deletes stored outbound egress event logs across runs. This action cannot be undone.",
              )}
            </AlertDialogDescription>
          </AlertDialogHeader>
          <AlertDialogFooter>
            <AlertDialogCancel disabled={purging}>{t("Cancel")}</AlertDialogCancel>
            <AlertDialogAction
              variant="destructive"
              disabled={purging}
              onClick={(e) => {
                e.preventDefault();
                void handleConfirmPurge();
              }}
            >
              {purging ? t("Purging…") : t("Purge egress")}
            </AlertDialogAction>
          </AlertDialogFooter>
        </AlertDialogContent>
      </AlertDialog>
    </div>
  );
}
