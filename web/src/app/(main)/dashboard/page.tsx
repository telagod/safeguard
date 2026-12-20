"use client";

import * as React from "react";

import Link from "next/link";

import {
  ArrowUpRight,
  ChevronDown,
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
      className="group flex min-w-0 flex-col gap-1.5 bg-card px-3 py-3 hover:bg-muted/50 focus-visible:z-10 sm:px-4"
    >
      <div className="flex items-center gap-1.5 text-xs text-muted-foreground">
        <Icon className="size-3.5 shrink-0" aria-hidden="true" /> {title}
        <ArrowUpRight
          className="ml-auto size-3.5 shrink-0 opacity-0 group-hover:opacity-100 group-focus-visible:opacity-100"
          aria-hidden="true"
        />
      </div>
      <strong className="text-2xl font-semibold tabular-nums tracking-tight">
        {read.error ? "—" : (value?.toLocaleString() ?? "—")}
      </strong>
      <div
        className={cn(
          "flex flex-wrap gap-x-2 gap-y-0.5 text-xs text-muted-foreground",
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
  // Only approvals are global. Do not transfer system settings to render a list of tasks.
  const queue = useApprovalQueue();
  const assetRead = useSnapshot(
    scope,
    (signal) => api.assetCategorySummary(company !== undefined ? Number(company) : undefined, signal),
    30000,
  );
  const [showDiagnostics, setShowDiagnostics] = React.useState(false);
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
    <div className="flex min-w-0 flex-col gap-4 pb-6">
      <div className="flex flex-wrap items-center justify-between gap-3">
        <div className="min-w-0">
          <h1 className="text-xl font-semibold tracking-tight">{t("Workbench")}</h1>
          <p className="mt-1 truncate text-xs text-muted-foreground">
            {company ? companyName || t("Company #{id}", { id: company }) : t("All companies")}
          </p>
        </div>
        <div className="flex items-center gap-2">
          <Button
            size="icon-sm"
            variant="outline"
            type="button"
            onClick={() => void refresh()}
            disabled={refreshing}
            title={t("Refresh")}
            aria-label={t("Refresh")}
          >
            <RefreshCw className={cn("size-4", refreshing && "motion-safe:animate-spin")} />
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
          className="flex flex-wrap items-center justify-between gap-2 rounded-lg border border-destructive/40 px-3 py-2 text-sm text-destructive"
        >
          {t("Some data could not be refreshed. Check the last update before acting.")}
          <Button size="xs" variant="outline" onClick={() => void refresh()} disabled={refreshing}>
            {t("Retry")}
          </Button>
        </div>
      )}
      {taskRead.value && !taskRead.error && taskRead.value.tasks.length === 0 && (
        <div className="flex flex-wrap items-center gap-x-5 gap-y-2 rounded-lg border p-4 text-sm">
          <span className="font-medium">{t("Before your first task")}</span>
          <Link prefetch={false} className="inline-flex items-center gap-1 hover:underline" href="/system/llm">
            {t("Model profiles")} <ArrowUpRight className="size-3.5" />
          </Link>
          <Link
            prefetch={false}
            className="inline-flex items-center gap-1 hover:underline"
            href="/system/settings#traffic"
          >
            {t("Traffic capture")} <ArrowUpRight className="size-3.5" />
          </Link>
          <Link prefetch={false} className="inline-flex items-center gap-1 hover:underline" href="/system/intercept">
            {t("Interception Rules")} <ArrowUpRight className="size-3.5" />
          </Link>
        </div>
      )}

      <div className="grid grid-cols-2 gap-px overflow-hidden rounded-lg border bg-border xl:grid-cols-4">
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

      {(hasRequests || hasAttention) && (
        <div className={cn("grid min-w-0 gap-4", hasRequests && hasAttention && "xl:grid-cols-2")}>
          {hasRequests && (
            <ListSection title={`${t("Pending approvals")} · ${t("All companies")}`} href={approvalsHref} read={queue}>
              {pending.slice(0, 3).map((row) => (
                <Link
                  prefetch={false}
                  key={row.id}
                  href={`${approvalsHref}?review=${row.id}`}
                  className="flex min-w-0 items-center justify-between gap-3 px-4 py-3 hover:bg-muted/50"
                >
                  <ApprovalPreview row={row} />
                  <span className="inline-flex shrink-0 items-center gap-1 text-xs font-medium">
                    {t("Review")} <ArrowUpRight className="size-3.5" />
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
            >
              {attention.slice(0, 4).map((task) => (
                <TaskRow key={task.id} task={task} compact />
              ))}
            </ListSection>
          )}
        </div>
      )}

      <div className="grid min-w-0 items-start gap-4 xl:grid-cols-2">
        <ListSection title={t("Recent findings")} href="/function/findings?view=inbox&sort=time" read={findingRead}>
          {findingRead.value?.items.map((item) => (
            <FindingRow key={item.finding_id} finding={item} />
          ))}
          {!findingRead.error && findingRead.value?.items.length === 0 && (
            <p className="px-4 py-8 text-center text-sm text-muted-foreground">{t("No findings")}</p>
          )}
        </ListSection>
        <div className="grid min-w-0 gap-4">
          <ListSection title={t("Recent tasks")} href="/function/tasks" read={taskRead}>
            {recent.map((task) => (
              <TaskRow key={task.id} task={task} />
            ))}
            {!taskRead.error && taskRead.value && recent.length === 0 && (
              <p className="px-4 py-8 text-center text-sm text-muted-foreground">
                {t("No tasks")} ·{" "}
                <Link prefetch={false} href="/function/tasks?create=1" className="underline underline-offset-4">
                  {t("New task")}
                </Link>
              </p>
            )}
          </ListSection>
          <HighPriorityAssetsPanel key={scope} read={assetRead} />
        </div>
      </div>
      <section>
        <button
          type="button"
          className="flex w-full flex-wrap items-center gap-x-3 gap-y-1 rounded-lg border px-4 py-3 text-left hover:bg-muted/50"
          aria-expanded={showDiagnostics}
          aria-controls="diagnostics"
          onClick={() => setShowDiagnostics((prev) => !prev)}
        >
          <Gauge className="size-4 text-muted-foreground" />
          <span className="text-sm font-semibold">{t("Activity and system health")}</span>
          <ChevronDown className={cn("ml-auto size-4 text-muted-foreground", showDiagnostics && "rotate-180")} />
          <span className="w-full pl-7 text-xs text-muted-foreground">
            {t("Activity feed")} · {t("Traffic exchanges")} · {t("Token usage")} · {t("System status")}
          </span>
        </button>
        <div id="diagnostics" hidden={!showDiagnostics} className="pt-4">
          {showDiagnostics && (
            <React.Suspense
              fallback={
                <p role="status" className="text-sm text-muted-foreground">
                  {t("Loading…")}
                </p>
              }
            >
              <Diagnostics company={company} />
            </React.Suspense>
          )}
        </div>
      </section>
    </div>
  );
}
