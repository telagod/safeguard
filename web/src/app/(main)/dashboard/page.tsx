"use client";

import * as React from "react";

import Link from "next/link";

import {
  ArrowUpRight,
  CalendarClock,
  CircleAlert,
  ClipboardCheck,
  Cpu,
  Gauge,
  Layers,
  type LucideIcon,
  Plus,
  Radio,
  RefreshCw,
  ShieldCheck,
  Target,
  Workflow,
} from "lucide-react";

import { ApprovalPreview } from "@/components/approval-summary";
import { HighPriorityAssetsPanel } from "@/components/high-priority-assets-panel";
import { Button } from "@/components/ui/button";
import { useApprovalQueue } from "@/hooks/use-approval-queue";
import { snapshotLabel, useSnapshot } from "@/hooks/use-snapshot";
import { t } from "@/i18n";
import { api } from "@/lib/api";
import type { Snapshot } from "@/lib/snapshot";
import { cn } from "@/lib/utils";
import { useActiveCompany, useCompanyStore } from "@/stores/company/company-store";

import { summarizeTasks } from "./workbench";
import { FindingRow, ListSection, TaskRow } from "./workbench-lists";

const ActivityFeed = React.lazy(() =>
  import("./workbench-health").then(({ ActivityFeed }) => ({ default: ActivityFeed })),
);
const SystemHealth = React.lazy(() =>
  import("./workbench-health").then(({ SystemHealth }) => ({ default: SystemHealth })),
);

const reviewHref = "/function/findings?view=inbox&status=pending";
const approvalsHref = "/system/intercept/approvals";

const metricAccents = {
  blue: {
    icon: "bg-blue-500/10 text-blue-600 ring-blue-500/20 dark:text-blue-400",
    blob: "bg-blue-500",
  },
  rose: {
    icon: "bg-rose-500/10 text-rose-600 ring-rose-500/20 dark:text-rose-400",
    blob: "bg-rose-500",
  },
  amber: {
    icon: "bg-amber-500/10 text-amber-600 ring-amber-500/20 dark:text-amber-400",
    blob: "bg-amber-500",
  },
  emerald: {
    icon: "bg-emerald-500/10 text-emerald-600 ring-emerald-500/20 dark:text-emerald-400",
    blob: "bg-emerald-500",
  },
} as const;

type MetricAccent = keyof typeof metricAccents;

function Metric({
  icon: Icon,
  title,
  href,
  value,
  read,
  accent,
  children,
}: {
  icon: LucideIcon;
  title: string;
  href: string;
  value?: number;
  read: Snapshot<unknown>;
  accent: MetricAccent;
  children: React.ReactNode;
}) {
  const tone = metricAccents[accent];
  return (
    <Link
      prefetch={false}
      href={href}
      title={snapshotLabel(read)}
      className="group relative flex min-w-0 flex-col gap-1 overflow-hidden rounded-xl border border-border/60 bg-card p-3 shadow-xs transition-all hover:border-primary/30 hover:shadow-sm focus-visible:z-10"
    >
      <div
        className={cn(
          "pointer-events-none absolute -top-8 -right-8 size-20 rounded-full opacity-10 blur-2xl transition-opacity group-hover:opacity-20",
          tone.blob,
        )}
        aria-hidden="true"
      />
      <div className="flex items-center gap-2">
        <span className={cn("flex size-7 shrink-0 items-center justify-center rounded-lg ring-1", tone.icon)}>
          <Icon className="size-3.5" aria-hidden="true" />
        </span>
        <span className="truncate font-medium text-[11px] text-muted-foreground">{title}</span>
        <ArrowUpRight
          className="ml-auto size-3 shrink-0 text-muted-foreground opacity-0 transition-opacity group-hover:opacity-100 group-focus-visible:opacity-100"
          aria-hidden="true"
        />
      </div>
      <strong className="font-semibold text-2xl tabular-nums leading-none tracking-tight">
        {read.error ? "—" : (value?.toLocaleString() ?? "—")}
      </strong>
      <div
        className={cn(
          "flex flex-wrap gap-x-2 gap-y-0.5 text-[10px] text-muted-foreground",
          read.error && "text-destructive",
        )}
      >
        {read.error || read.value === undefined ? snapshotLabel(read) : children}
      </div>
    </Link>
  );
}

const quickActions: ReadonlyArray<{
  href: string;
  label: string;
  icon: LucideIcon;
  tone: string;
}> = [
  {
    href: "/function/tasks?create=1",
    label: t("New task"),
    icon: Plus,
    tone: "bg-blue-500/10 text-blue-600 dark:text-blue-400",
  },
  {
    href: "/system/llm",
    label: t("Model profiles"),
    icon: Cpu,
    tone: "bg-violet-500/10 text-violet-600 dark:text-violet-400",
  },
  {
    href: "/system/settings#traffic",
    label: t("Traffic capture"),
    icon: Radio,
    tone: "bg-emerald-500/10 text-emerald-600 dark:text-emerald-400",
  },
  {
    href: "/system/intercept",
    label: t("Interception Rules"),
    icon: ShieldCheck,
    tone: "bg-amber-500/10 text-amber-600 dark:text-amber-400",
  },
  {
    href: "/function/assets?tab=schedules",
    label: t("Schedules"),
    icon: CalendarClock,
    tone: "bg-cyan-500/10 text-cyan-600 dark:text-cyan-400",
  },
  {
    href: "/function/operations",
    label: t("Operations"),
    icon: Workflow,
    tone: "bg-rose-500/10 text-rose-600 dark:text-rose-400",
  },
];

function QuickActions() {
  return (
    <section className="flex min-w-0 flex-col overflow-hidden rounded-xl border border-border/60 bg-card shadow-xs">
      <div className="flex shrink-0 items-center gap-2 border-border/50 border-b px-3 py-2">
        <span className="flex size-7 shrink-0 items-center justify-center rounded-lg bg-primary/10 text-primary ring-1 ring-primary/15">
          <Gauge className="size-4" />
        </span>
        <h2 className="font-semibold text-[13px] leading-tight">{t("Quick actions")}</h2>
      </div>
      <div className="grid grid-cols-2 gap-px bg-border/50">
        {quickActions.map((action) => (
          <Link
            key={action.href}
            prefetch={false}
            href={action.href}
            className="group flex min-w-0 items-center gap-2 bg-card px-3 py-2 transition-colors hover:bg-muted/40"
          >
            <span className={cn("flex size-6 shrink-0 items-center justify-center rounded-md", action.tone)}>
              <action.icon className="size-3.5" aria-hidden="true" />
            </span>
            <span className="truncate font-medium text-[11px]">{action.label}</span>
            <ArrowUpRight
              className="ml-auto size-3 shrink-0 text-muted-foreground opacity-0 transition-opacity group-hover:opacity-100"
              aria-hidden="true"
            />
          </Link>
        ))}
      </div>
    </section>
  );
}

function HealthSkeleton() {
  return (
    <div className="flex min-h-48 animate-pulse flex-col gap-2 rounded-xl border border-border/60 bg-card p-3">
      <div className="h-4 w-32 rounded bg-muted" />
      <div className="h-24 rounded-lg bg-muted/60" />
      <div className="h-16 rounded-lg bg-muted/40" />
    </div>
  );
}

export default function DashboardPage() {
  const company = useActiveCompany();
  const companyName = useCompanyStore((s) => s.companyName);
  const scope = company ?? "all";
  const taskRead = useSnapshot(scope, (signal) => api.taskPreview(company, signal));
  const findingRead = useSnapshot(scope, (signal) => api.findingPreview(company, signal));
  const totals = useSnapshot(scope, (signal) => api.findingStats(company, signal));
  const queue = useApprovalQueue();
  const assetRead = useSnapshot(
    scope,
    (signal) => api.assetCategorySummary(company !== undefined ? Number(company) : undefined, signal),
    30000,
  );
  const { attention, count, recent } = React.useMemo(
    () => summarizeTasks(taskRead.value?.tasks ?? []),
    [taskRead.value],
  );
  const totalAssets = assetRead.value?.total_all;
  const findings = totals.value;
  const pending = queue.value?.preview;
  const reads = [taskRead, findingRead, totals, queue, assetRead];
  const refreshing = reads.some((read) => read.refreshing);
  const failed = reads.some((read) => read.error);
  const refresh = () => Promise.all(reads.map((read) => read.refresh()));
  const hasRequests = pending && pending.length > 0;
  const hasAttention = attention.length > 0;
  let liveDot = "bg-emerald-500";
  if (refreshing) liveDot = "animate-pulse bg-amber-500";
  else if (failed) liveDot = "bg-red-500";
  let liveLabel = t("Live");
  if (failed) liveLabel = t("Refresh failed");
  else if (refreshing) liveLabel = t("Refreshing…");
  let scopeName = t("All companies");
  if (company) scopeName = companyName || t("Company #{id}", { id: company });

  return (
    <div className="flex min-h-0 flex-1 flex-col gap-3 overflow-y-auto bg-gradient-to-b from-muted/20 via-background to-background p-3 lg:overflow-hidden lg:p-4">
      <header className="flex shrink-0 flex-wrap items-center justify-between gap-3">
        <div className="flex min-w-0 items-center gap-3">
          <span className="flex size-9 shrink-0 items-center justify-center rounded-xl bg-primary/10 text-primary ring-1 ring-primary/15">
            <Gauge className="size-4.5" aria-hidden="true" />
          </span>
          <div className="min-w-0">
            <h1 className="font-semibold text-xl leading-tight tracking-tight">{t("Workbench")}</h1>
            <p className="truncate text-[11px] text-muted-foreground">{scopeName}</p>
          </div>
        </div>
        <div className="flex items-center gap-2">
          <span className="hidden items-center gap-1.5 rounded-full border border-border/60 bg-card px-2.5 py-1 text-[10px] text-muted-foreground sm:inline-flex">
            <span className={cn("size-1.5 rounded-full", liveDot)} aria-hidden="true" />
            {liveLabel}
          </span>
          <Button
            size="icon-sm"
            variant="outline"
            type="button"
            onClick={() => void refresh()}
            disabled={refreshing}
            title={t("Refresh")}
            aria-label={t("Refresh")}
          >
            <RefreshCw className={cn("size-3.5", refreshing && "motion-safe:animate-spin")} />
          </Button>
          <Button size="sm" asChild>
            <Link prefetch={false} href="/function/tasks?create=1">
              <Plus />
              {t("New task")}
            </Link>
          </Button>
        </div>
      </header>

      {failed && (
        <div
          role="alert"
          className="flex shrink-0 flex-wrap items-center justify-between gap-2 rounded-xl border border-destructive/40 bg-destructive/5 px-3 py-1.5 text-destructive text-xs"
        >
          {t("Some data could not be refreshed. Check the last update before acting.")}
          <Button size="xs" variant="outline" onClick={() => void refresh()} disabled={refreshing}>
            {t("Retry")}
          </Button>
        </div>
      )}
      {taskRead.value && !taskRead.error && taskRead.value.tasks.length === 0 && (
        <div className="flex shrink-0 flex-wrap items-center gap-x-4 gap-y-1 rounded-xl border border-dashed px-3 py-1.5 text-xs">
          <span className="font-medium">{t("Before your first task")}</span>
          <Link prefetch={false} className="inline-flex items-center gap-1 hover:underline" href="/system/llm">
            {t("Model profiles")} <ArrowUpRight className="size-3" />
          </Link>
          <Link
            prefetch={false}
            className="inline-flex items-center gap-1 hover:underline"
            href="/system/settings#traffic"
          >
            {t("Traffic capture")} <ArrowUpRight className="size-3" />
          </Link>
          <Link prefetch={false} className="inline-flex items-center gap-1 hover:underline" href="/system/intercept">
            {t("Interception Rules")} <ArrowUpRight className="size-3" />
          </Link>
        </div>
      )}

      <div className="grid shrink-0 grid-cols-2 gap-2 lg:grid-cols-4">
        <Metric
          href={approvalsHref}
          title={t("Pending approvals")}
          value={queue.total}
          icon={ClipboardCheck}
          read={queue}
          accent="amber"
        >
          <span>{t("All companies")}</span>
          <span>{!hasRequests ? t("No pending interception approvals") : null}</span>
        </Metric>
        <Metric
          href={reviewHref}
          title={t("Findings to review")}
          value={findings?.pending}
          icon={CircleAlert}
          read={totals}
          accent="rose"
        >
          <span>
            {t("Total findings")} {findings?.total}
          </span>
          <span className={cn(findings?.critical && "text-rose-700 dark:text-rose-300")}>
            {t("Critical {count}", { count: findings?.critical ?? "—" })}
          </span>
          <span className={cn(findings?.high && "text-orange-800 dark:text-orange-300")}>
            {t("High {count}", { count: findings?.high ?? "—" })}
          </span>
          <span>{t("Medium {count}", { count: findings?.medium ?? "—" })}</span>
          <span>{t("Low {count}", { count: findings?.low ?? "—" })}</span>
        </Metric>
        <Metric
          href="/function/tasks"
          title={t("Active tasks")}
          value={taskRead.value ? count.running : undefined}
          icon={Target}
          read={taskRead}
          accent="blue"
        >
          <span>{t("{count} tasks", { count: taskRead.value?.tasks.length ?? 0 })}</span>
          <span>{t("Paused {count}", { count: count.paused })}</span>
          <span>{t("Completed {count}", { count: count.done })}</span>
        </Metric>
        <Metric
          href="/function/assets"
          title={t("Asset nodes")}
          value={totalAssets}
          icon={Layers}
          read={assetRead}
          accent="emerald"
        >
          <span>
            {t("High-priority assets to inspect")} {assetRead.value?.high_priority_count ?? "—"}
          </span>
        </Metric>
      </div>

      <div className="grid min-h-0 flex-1 grid-cols-1 items-start gap-3 lg:grid-cols-12">
        <div className="flex min-h-0 flex-col gap-3 lg:col-span-3">
          {hasRequests && (
            <ListSection
              title={`${t("Pending approvals")} · ${t("All companies")}`}
              href={approvalsHref}
              read={queue}
              icon={<ClipboardCheck className="size-4" />}
              accent="bg-amber-500/10 text-amber-600 ring-amber-500/20 dark:text-amber-400"
              bodyClassName="max-h-40"
            >
              {pending.slice(0, 3).map((row) => (
                <Link
                  prefetch={false}
                  key={row.id}
                  href={`${approvalsHref}?review=${row.id}`}
                  className="flex min-w-0 items-center justify-between gap-2 px-3 py-1.5 text-xs transition-colors hover:bg-muted/40"
                >
                  <ApprovalPreview row={row} />
                  <span className="inline-flex shrink-0 items-center gap-1 font-medium text-[11px]">
                    {t("Review")} <ArrowUpRight className="size-3" />
                  </span>
                </Link>
              ))}
            </ListSection>
          )}
          {hasAttention && (
            <ListSection
              title={`${t("Tasks needing attention")} (${attention.length})`}
              href="/function/tasks"
              read={taskRead}
              icon={<CircleAlert className="size-4" />}
              accent="bg-rose-500/10 text-rose-600 ring-rose-500/20 dark:text-rose-400"
              bodyClassName="max-h-44"
            >
              {attention.slice(0, 4).map((task) => (
                <TaskRow key={task.id} task={task} compact />
              ))}
            </ListSection>
          )}
          <ListSection
            title={t("Recent tasks")}
            href="/function/tasks"
            read={taskRead}
            icon={<Target className="size-4" />}
            accent="bg-blue-500/10 text-blue-600 ring-blue-500/20 dark:text-blue-400"
            bodyClassName="max-h-64"
          >
            {recent.map((task) => (
              <TaskRow key={task.id} task={task} />
            ))}
            {!taskRead.error && taskRead.value && recent.length === 0 && (
              <p className="px-3 py-6 text-center text-muted-foreground text-xs">
                {t("No tasks")} ·{" "}
                <Link prefetch={false} href="/function/tasks?create=1" className="underline underline-offset-4">
                  {t("New task")}
                </Link>
              </p>
            )}
          </ListSection>
          <QuickActions />
        </div>

        <div className="flex min-h-0 flex-col gap-3 lg:col-span-5">
          <ListSection
            title={t("Recent findings")}
            href="/function/findings?view=inbox&sort=time"
            read={findingRead}
            icon={<ShieldCheck className="size-4" />}
            accent="bg-rose-500/10 text-rose-600 ring-rose-500/20 dark:text-rose-400"
            bodyClassName="max-h-80"
          >
            {findingRead.value?.items.map((item) => (
              <FindingRow key={item.finding_id} finding={item} />
            ))}
            {!findingRead.error && findingRead.value?.items.length === 0 && (
              <p className="px-3 py-6 text-center text-muted-foreground text-xs">{t("No findings")}</p>
            )}
          </ListSection>
          <HighPriorityAssetsPanel key={scope} read={assetRead} />
        </div>

        <div className="flex min-h-0 flex-col gap-3 lg:col-span-4">
          <React.Suspense fallback={<HealthSkeleton />}>
            <ActivityFeed company={company} />
          </React.Suspense>
          <React.Suspense fallback={<HealthSkeleton />}>
            <SystemHealth company={company} />
          </React.Suspense>
        </div>
      </div>
    </div>
  );
}
