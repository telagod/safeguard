"use client";

import * as React from "react";

import Link from "next/link";

import {
  ActivityIcon,
  ArrowUpRightIcon,
  CpuIcon,
  GaugeIcon,
  HardDriveIcon,
  MemoryStickIcon,
  ServerIcon,
  ShieldCheckIcon,
  ZapIcon,
} from "lucide-react";

import { Badge } from "@/components/ui/badge";
import { Progress } from "@/components/ui/progress";
import { formatCompactTokens } from "@/custom/token-usage-helpers";
import { snapshotLabel, useSnapshot } from "@/hooks/use-snapshot";
import { t } from "@/i18n";
import { api } from "@/lib/api";
import type { Activity, TokenUsageSummary } from "@/lib/types";
import { cn } from "@/lib/utils";

import { fmtRel } from "./workbench";

function workerTone(worker: string): string {
  if (worker === "planner") return "border-violet-500/25 bg-violet-500/10 text-violet-700 dark:text-violet-300";
  if (worker === "mainagent") return "border-cyan-500/25 bg-cyan-500/10 text-cyan-800 dark:text-cyan-300";
  if (worker === "user") return "border-emerald-500/25 bg-emerald-500/10 text-emerald-800 dark:text-emerald-300";
  return "border-blue-500/25 bg-blue-500/10 text-blue-700 dark:text-blue-300";
}

function activityKindLabel(a: Activity): string {
  if (a.kind === "tool_use") return a.tool ?? t("tool_use");
  if (a.kind === "tool_result") return t("tool_result");
  return t(a.kind);
}

function CardShell({
  icon,
  title,
  subtitle,
  href,
  action,
  children,
  className,
}: {
  icon: React.ReactNode;
  title: string;
  subtitle?: string;
  href?: string;
  action?: React.ReactNode;
  children: React.ReactNode;
  className?: string;
}) {
  return (
    <section
      className={cn(
        "flex min-h-0 min-w-0 flex-col overflow-hidden rounded-xl border border-border/60 bg-card shadow-xs",
        className,
      )}
    >
      <div className="flex shrink-0 items-center justify-between gap-2 border-border/50 border-b px-3 py-2">
        <div className="flex min-w-0 items-center gap-2">
          <span className="flex size-7 shrink-0 items-center justify-center rounded-lg bg-primary/10 text-primary ring-1 ring-primary/15">
            {icon}
          </span>
          <div className="min-w-0">
            <h2 className="truncate font-semibold text-[13px] leading-tight">
              {href ? (
                <Link prefetch={false} href={href} className="inline-flex items-center gap-1 hover:underline">
                  {title}
                  <ArrowUpRightIcon className="size-3 text-muted-foreground" aria-hidden="true" />
                </Link>
              ) : (
                title
              )}
            </h2>
            {subtitle && <p className="truncate text-[11px] text-muted-foreground">{subtitle}</p>}
          </div>
        </div>
        {action}
      </div>
      {children}
    </section>
  );
}

export function ActivityFeed({ company }: { company?: string }) {
  const activityRead = useSnapshot("global", (signal) => api.activity(undefined, { limit: 30 }, signal));
  const activity = activityRead.value?.items ?? [];
  const recentActivity = React.useMemo(
    () =>
      [...activity]
        .filter((a) => a.kind !== "usage")
        .sort((a, b) => b.seq - a.seq)
        .slice(0, 6),
    [activity],
  );
  const visible = activity.filter((a) => a.kind !== "usage");
  const kinds = (["tool_use", "tool_result", "text", "thinking", "result"] as const)
    .map((kind) => ({ kind, count: visible.filter((a) => a.kind === kind).length }))
    .filter((row) => row.count > 0);

  return (
    <CardShell
      icon={<ActivityIcon className="size-4" />}
      title={t("Activity feed")}
      subtitle={company ? t("Company #{id}", { id: company }) : t("All companies")}
      action={
        <div className="flex shrink-0 items-center gap-2">
          <span className="text-[11px] text-muted-foreground tabular-nums">
            {activityRead.value ? t("{count} events", { count: visible.length }) : snapshotLabel(activityRead)}
          </span>
          <Link
            prefetch={false}
            href="/function/tasks"
            className="inline-flex items-center gap-0.5 text-[11px] text-muted-foreground hover:text-foreground"
          >
            {t("View tasks")} <ArrowUpRightIcon className="size-3" />
          </Link>
        </div>
      }
    >
      {kinds.length > 0 && (
        <div className="flex shrink-0 flex-wrap gap-1.5 border-border/50 border-b px-3 py-1">
          {kinds.map(({ kind, count }) => (
            <span
              key={kind}
              className="inline-flex items-center gap-1 rounded-md border border-border/50 bg-muted/30 px-1.5 py-0.5 text-[10px] text-muted-foreground"
            >
              {t(kind)}
              <strong className="font-semibold text-foreground/80 tabular-nums">{count}</strong>
            </span>
          ))}
        </div>
      )}
      <div className="max-h-44 min-h-0 flex-1 divide-y divide-border/50 overflow-y-auto xl:max-h-56">
        {recentActivity.length === 0 ? (
          <div className="flex min-h-32 items-center justify-center px-3 py-6 text-center text-muted-foreground text-xs">
            {activityRead.value && !activityRead.error ? t("No activity records") : snapshotLabel(activityRead)}
          </div>
        ) : (
          recentActivity.map((a) => (
            <div key={a.seq} className="flex min-w-0 items-start gap-2.5 px-3 py-1 transition-colors hover:bg-muted/30">
              <span
                className={cn(
                  "mt-0.5 shrink-0 rounded-md border px-1.5 py-0.5 font-mono text-[10px]",
                  workerTone(a.worker),
                )}
              >
                {a.worker}
              </span>
              <div className="min-w-0 flex-1">
                <div className="flex items-center gap-1.5">
                  <span className="truncate font-medium text-[11px]">{activityKindLabel(a)}</span>
                  <Badge variant="outline" className="h-4 px-1.5 py-0 text-[10px] text-muted-foreground">
                    {t(a.kind)}
                  </Badge>
                </div>
                <p className="mt-0.5 truncate text-[11px] text-muted-foreground" title={a.summary}>
                  {a.summary}
                </p>
              </div>
              <span className="shrink-0 pt-0.5 text-[10px] text-muted-foreground tabular-nums">{fmtRel(a.ts)}</span>
            </div>
          ))
        )}
      </div>
    </CardShell>
  );
}

function ResourceBar({
  icon,
  label,
  value,
  tone,
}: {
  icon: React.ReactNode;
  label: string;
  value: number;
  tone: string;
}) {
  const pct = Math.max(0, Math.min(100, Number.isFinite(value) ? value : 0));
  return (
    <div className="flex items-center gap-2">
      <span className="flex w-16 shrink-0 items-center gap-1 text-[11px] text-muted-foreground">
        {icon}
        {label}
      </span>
      <Progress
        aria-label={label}
        value={pct}
        className={cn("h-1.5 flex-1 bg-muted/70", `[&_[data-slot=progress-indicator]]:${tone}`)}
      />
      <span className="w-9 shrink-0 text-right font-medium text-[11px] tabular-nums">{pct.toFixed(0)}%</span>
    </div>
  );
}

function statusTone(pct: number): string {
  if (pct >= 85) return "bg-red-500";
  if (pct >= 70) return "bg-amber-500";
  return "bg-emerald-500";
}

export function SystemHealth({ company }: { company?: string }) {
  const statsRead = useSnapshot("global", (signal) => api.stats(undefined, signal), 15000);
  const settingsRead = useSnapshot("global", api.settings, 15000);
  const metricsRead = useSnapshot("system-metrics", api.systemMetrics, 15000);
  const tokensRead = useSnapshot("tokens-all", () => api.tokenUsageOverview("all", ""), 15000);
  const scope = company ?? "all";
  const companyId = company ? Number(company) : undefined;
  const trafficRead = useSnapshot(
    scope,
    (signal) => api.traffic(0, 50, "", "", "", { company: companyId }, signal),
    15000,
  );

  const stats = statsRead.value;
  const settings = settingsRead.value;
  const metrics = metricsRead.value;
  const tokens: TokenUsageSummary | undefined = tokensRead.value?.all_time;
  const trafficTotal = company ? trafficRead.value?.total : trafficRead.value?.count;
  const host = metrics?.host;
  const runner = metrics?.runner;
  const auto = metrics?.autoscaler;
  const proc = metrics?.process;

  const captureOn = settings?.traffic_capture === true;
  const llmConfigured = stats?.llm_configured === true;
  const workers = runner?.running_workers ?? 0;
  const desired = auto?.total_desired_workers ?? 0;
  const pressure = host?.pressure ?? auto?.pressure ?? "";
  const pressureMeta: Record<string, { label: string; tone: string }> = {
    critical: {
      label: t("Critical"),
      tone: "border-red-500/30 bg-red-500/10 text-red-700 dark:text-red-300",
    },
    high: {
      label: t("High"),
      tone: "border-orange-500/30 bg-orange-500/10 text-orange-700 dark:text-orange-300",
    },
    elevated: {
      label: t("Elevated"),
      tone: "border-amber-500/30 bg-amber-500/10 text-amber-800 dark:text-amber-300",
    },
    normal: {
      label: t("Normal"),
      tone: "border-emerald-500/30 bg-emerald-500/10 text-emerald-800 dark:text-emerald-300",
    },
  };
  const pressureInfo = pressureMeta[pressure];
  const pressureLabel = pressureInfo?.label ?? "";
  const pressureTone = pressureInfo?.tone ?? "border-border text-muted-foreground";
  let llmValue = "—";
  if (stats) llmValue = llmConfigured ? t("Configured") : t("Not configured");

  const tiles = [
    {
      icon: <ActivityIcon className="size-3.5" />,
      label: t("Traffic exchanges"),
      value: trafficTotal?.toLocaleString() ?? "—",
      sub: (
        <>
          {t("Traffic capture")}{" "}
          <span className={captureOn ? "text-emerald-600 dark:text-emerald-400" : "text-amber-700 dark:text-amber-300"}>
            {captureOn ? t("On") : t("Off")}
          </span>
        </>
      ),
    },
    {
      icon: <ZapIcon className="size-3.5" />,
      label: t("Token usage"),
      value: tokens ? formatCompactTokens(tokens.total_tokens) : "—",
      sub: tokens ? t("All companies") : t("No data"),
    },
    {
      icon: <ShieldCheckIcon className="size-3.5" />,
      label: t("LLM config"),
      value: llmValue,
      sub: t("Model profiles"),
    },
    {
      icon: <ServerIcon className="size-3.5" />,
      label: t("Workers"),
      value: `${workers}${desired ? `/${desired}` : ""}`,
      sub: t("Running workers"),
    },
  ];

  return (
    <CardShell
      icon={<GaugeIcon className="size-4" />}
      title={t("System status")}
      subtitle={company ? t("Company #{id}", { id: company }) : t("All companies")}
      href="/system/settings"
      action={
        <div className="flex shrink-0 items-center gap-2">
          {pressureLabel && (
            <Badge variant="outline" className={cn("h-5 px-1.5 text-[10px]", pressureTone)}>
              {pressureLabel}
            </Badge>
          )}
          <Link
            prefetch={false}
            href="/system/settings"
            className="inline-flex items-center gap-0.5 text-[11px] text-muted-foreground hover:text-foreground"
          >
            {t("Details")} <ArrowUpRightIcon className="size-3" />
          </Link>
        </div>
      }
    >
      <div className="grid shrink-0 grid-cols-2 gap-px bg-border/50">
        {tiles.map((tile) => (
          <div key={tile.label} className="min-w-0 bg-card px-3 py-1">
            <div className="flex items-center gap-1 text-[10px] text-muted-foreground">
              {tile.icon}
              <span className="truncate">{tile.label}</span>
            </div>
            <div className="mt-0.5 truncate font-semibold text-[15px] tabular-nums leading-tight">{tile.value}</div>
            <div className="mt-0.5 truncate text-[10px] text-muted-foreground">{tile.sub}</div>
          </div>
        ))}
      </div>

      {host && (
        <div className="flex shrink-0 flex-col gap-0.5 border-border/50 border-t px-3 py-1">
          <ResourceBar
            icon={<CpuIcon className="size-3" />}
            label={t("CPU")}
            value={host.cpu_percent}
            tone={statusTone(host.cpu_percent)}
          />
          <ResourceBar
            icon={<MemoryStickIcon className="size-3" />}
            label={t("Memory")}
            value={Math.max(host.mem_percent, host.cgroup_mem_percent ?? 0)}
            tone={statusTone(Math.max(host.mem_percent, host.cgroup_mem_percent ?? 0))}
          />
          <ResourceBar
            icon={<HardDriveIcon className="size-3" />}
            label={t("Disk")}
            value={host.disk_percent}
            tone={statusTone(host.disk_percent)}
          />
        </div>
      )}

      <div className="mt-auto flex shrink-0 flex-wrap items-center justify-between gap-2 border-border/50 border-t px-3 py-1.5 text-[10px] text-muted-foreground">
        <span className="truncate">
          {proc
            ? t("Uptime {uptime}", {
                uptime:
                  proc.uptime_seconds >= 3600
                    ? `${Math.floor(proc.uptime_seconds / 3600)}h ${Math.floor((proc.uptime_seconds % 3600) / 60)}m`
                    : `${Math.floor(proc.uptime_seconds / 60)}m`,
              })
            : snapshotLabel(metricsRead)}
        </span>
        {host && (
          <span className="truncate font-mono">
            {t("{cores} vCPU · Load {l1} / {l5} / {l15}", {
              cores: host.cpu_cores,
              l1: host.load1.toFixed(2),
              l5: host.load5.toFixed(2),
              l15: host.load15.toFixed(2),
            })}
          </span>
        )}
      </div>
    </CardShell>
  );
}
