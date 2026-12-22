"use client";

import * as React from "react";

import Link from "next/link";

import {
  ArrowUpRight,
  CircleAlert,
  ClipboardCheck,
  Gauge,
  Layers,
  type LucideIcon,
  Plus,
  RefreshCw,
  Target,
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

const Diagnostics = React.lazy(() => import("./diagnostics").then(({ Diagnostics }) => ({ default: Diagnostics })));
const reviewHref = "/function/findings?view=inbox&status=pending";
const approvalsHref = "/system/intercept/approvals";

function Metric({
  icon: Icon,
  title,
  href,
  value,
  read,
  children,
}: {
  icon: LucideIcon;
  title: string;
  href: string;
  value?: number;
  read: Snapshot<unknown>;
  children: React.ReactNode;
}) {
  return (
    <Link
      prefetch={false}
      href={href}
      title={snapshotLabel(read)}
      className="group flex min-w-0 flex-col gap-0.5 bg-card px-2.5 py-2 hover:bg-muted/50 focus-visible:z-10"
    >
      <div className="flex items-center gap-1.5 text-[11px] text-muted-foreground">
        <Icon className="size-3.5 shrink-0" aria-hidden="true" /> {title}
        <ArrowUpRight
          className="ml-auto size-3 shrink-0 opacity-0 group-hover:opacity-100 group-focus-visible:opacity-100"
          aria-hidden="true"
        />
      </div>
      <strong className="font-semibold text-xl tabular-nums leading-tight tracking-tight">
        {read.error ? "—" : (value?.toLocaleString() ?? "—")}
      </strong>
      <div
        className={cn(
          "flex flex-wrap gap-x-2 gap-y-0 text-[11px] text-muted-foreground",
          read.error && "text-destructive",
        )}
      >
        {read.error || read.value === undefined ? snapshotLabel(read) : children}
      </div>
    </Link>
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

  return (
    <div className="flex min-h-0 flex-1 flex-col gap-2 overflow-y-auto pb-3 lg:overflow-hidden lg:pb-0">
      <div className="flex shrink-0 flex-wrap items-center justify-between gap-2">
        <div className="min-w-0">
          <h1 className="font-semibold text-lg leading-tight tracking-tight">{t("Workbench")}</h1>
          <p className="truncate text-[11px] text-muted-foreground">
            {company ? companyName || t("Company #{id}", { id: company }) : t("All companies")}
          </p>
        </div>
        <div className="flex items-center gap-1.5">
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
      </div>

      {failed && (
        <div
          role="alert"
          className="flex shrink-0 flex-wrap items-center justify-between gap-2 rounded-lg border border-destructive/40 px-3 py-1.5 text-destructive text-xs"
        >
          {t("Some data could not be refreshed. Check the last update before acting.")}
          <Button size="xs" variant="outline" onClick={() => void refresh()} disabled={refreshing}>
            {t("Retry")}
          </Button>
        </div>
      )}
      {taskRead.value && !taskRead.error && taskRead.value.tasks.length === 0 && (
        <div className="flex shrink-0 flex-wrap items-center gap-x-4 gap-y-1 rounded-lg border px-3 py-1.5 text-xs">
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

      <div className="grid shrink-0 grid-cols-2 gap-px overflow-hidden rounded-lg border bg-border sm:grid-cols-4">
        <Metric
          href={approvalsHref}
          title={t("Pending approvals")}
          value={queue.total}
          icon={ClipboardCheck}
          read={queue}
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
        >
          <span>{t("{count} tasks", { count: taskRead.value?.tasks.length ?? 0 })}</span>
          <span>{t("Paused {count}", { count: count.paused })}</span>
          <span>{t("Completed {count}", { count: count.done })}</span>
        </Metric>
        <Metric href="/function/assets" title={t("Asset nodes")} value={totalAssets} icon={Layers} read={assetRead}>
          <span>
            {t("High-priority assets to inspect")} {assetRead.value?.high_priority_count ?? "—"}
          </span>
        </Metric>
      </div>

      <div className="grid min-h-0 flex-1 grid-cols-1 gap-2 lg:grid-cols-2 xl:grid-cols-12">
        <div className="flex min-h-0 flex-col gap-2 xl:col-span-4">
          {hasRequests && (
            <ListSection
              title={`${t("Pending approvals")} · ${t("All companies")}`}
              href={approvalsHref}
              read={queue}
              className="max-h-48 shrink-0"
            >
              {pending.slice(0, 3).map((row) => (
                <Link
                  prefetch={false}
                  key={row.id}
                  href={`${approvalsHref}?review=${row.id}`}
                  className="flex min-w-0 items-center justify-between gap-2 px-3 py-1.5 text-xs hover:bg-muted/50"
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
              className="max-h-52 shrink-0"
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
            className="min-h-48 flex-1 xl:min-h-0"
          >
            {recent.map((task) => (
              <TaskRow key={task.id} task={task} />
            ))}
            {!taskRead.error && taskRead.value && recent.length === 0 && (
              <p className="px-3 py-4 text-center text-muted-foreground text-xs">
                {t("No tasks")} ·{" "}
                <Link prefetch={false} href="/function/tasks?create=1" className="underline underline-offset-4">
                  {t("New task")}
                </Link>
              </p>
            )}
          </ListSection>
        </div>

        <div className="flex min-h-0 flex-col gap-2 xl:col-span-4">
          <ListSection
            title={t("Recent findings")}
            href="/function/findings?view=inbox&sort=time"
            read={findingRead}
            className="min-h-48 flex-1 xl:min-h-0"
          >
            {findingRead.value?.items.map((item) => (
              <FindingRow key={item.finding_id} finding={item} />
            ))}
            {!findingRead.error && findingRead.value?.items.length === 0 && (
              <p className="px-3 py-4 text-center text-muted-foreground text-xs">{t("No findings")}</p>
            )}
          </ListSection>
          <div className="max-h-64 shrink-0 overflow-y-auto">
            <HighPriorityAssetsPanel key={scope} read={assetRead} />
          </div>
        </div>

        <section className="flex min-h-48 min-w-0 flex-col rounded-lg border bg-card xl:col-span-4 xl:min-h-0">
          <div className="flex shrink-0 items-center gap-1.5 border-b px-3 py-1.5">
            <Gauge className="size-3.5 text-muted-foreground" />
            <span className="font-semibold text-xs">{t("Activity and system health")}</span>
            <span className="ml-auto truncate text-[11px] text-muted-foreground">
              {t("Activity feed")} · {t("Traffic exchanges")} · {t("Token usage")} · {t("System status")}
            </span>
          </div>
          <div className="min-h-0 flex-1 overflow-y-auto p-2">
            <React.Suspense
              fallback={
                <p role="status" className="text-muted-foreground text-xs">
                  {t("Loading…")}
                </p>
              }
            >
              <Diagnostics company={company} />
            </React.Suspense>
          </div>
        </section>
      </div>
    </div>
  );
}
