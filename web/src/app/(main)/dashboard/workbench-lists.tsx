import type { ReactNode } from "react";

import Link from "next/link";

import { ArrowUpRight, ChevronRight } from "lucide-react";

import { StatusBadge } from "@/components/status-badge";
import { Progress } from "@/components/ui/progress";
import { snapshotLabel } from "@/hooks/use-snapshot";
import { t } from "@/i18n";
import type { Snapshot } from "@/lib/snapshot";
import { statusMeta, toneDot } from "@/lib/status";
import type { FindingPreview, TaskPreview } from "@/lib/types";
import { cn } from "@/lib/utils";

import { fmtRel, lastActivity } from "./workbench";

export function ListSection({
  title,
  href,
  read,
  children,
  className,
  bodyClassName,
  icon,
  accent = "bg-primary/10 text-primary ring-primary/15",
}: {
  title: string;
  href: string;
  read: Snapshot<unknown>;
  children: ReactNode;
  className?: string;
  bodyClassName?: string;
  icon?: ReactNode;
  accent?: string;
}) {
  return (
    <section
      className={cn(
        "flex min-h-0 min-w-0 flex-col overflow-hidden rounded-xl border border-border/60 bg-card shadow-xs",
        className,
      )}
    >
      <div className="flex shrink-0 items-center justify-between gap-2 border-border/50 border-b px-3 py-2">
        <h2 className="flex min-w-0 items-center gap-2 font-semibold text-[13px] leading-tight">
          {icon && (
            <span className={cn("flex size-7 shrink-0 items-center justify-center rounded-lg ring-1", accent)}>
              {icon}
            </span>
          )}
          <Link prefetch={false} href={href} className="inline-flex min-w-0 items-center gap-1 hover:underline">
            <span className="truncate">{title}</span>
            <ArrowUpRight className="size-3 shrink-0 text-muted-foreground" aria-hidden="true" />
          </Link>
        </h2>
        <span className={cn("shrink-0 text-[10px] text-muted-foreground", read.error && "text-destructive")}>
          {snapshotLabel(read)}
        </span>
      </div>
      <div className={cn("min-h-0 flex-1 divide-y divide-border/50 overflow-y-auto empty:hidden", bodyClassName)}>
        {children}
      </div>
    </section>
  );
}

function taskDotClass(task: TaskPreview): string {
  const meta = statusMeta("task", task.status);
  if (meta.tone === "rose") return "bg-white";
  return toneDot[meta.tone];
}

export function TaskRow({ task, compact = false }: { task: TaskPreview; compact?: boolean }) {
  const href = `/function/tasks/detail?id=${encodeURIComponent(task.id)}`;
  const name = task.name?.trim() ? task.name : task.description || task.id;
  const needsReview = Boolean(task.initialization_requires_review) || task.settlement_requires_review;
  const taskMeta = statusMeta("task", task.status);
  const engineMeta = task.engine_mode ? statusMeta("engine", task.engine_mode) : null;
  const showEngine = engineMeta !== null && engineMeta.label !== taskMeta.label;
  const status = <StatusBadge domain="task" value={task.status} className="shrink-0" />;
  if (compact) {
    return (
      <Link
        prefetch={false}
        href={`${href}&tab=overview`}
        className="group flex min-w-0 items-center gap-2 px-3 py-1.5 text-xs transition-colors hover:bg-muted/40"
      >
        {status}
        {needsReview ? (
          <span className="text-amber-800 text-xs dark:text-amber-300">{t("Pending review")}</span>
        ) : (
          (task.stalled || task.engine_mode === "stalled") && <StatusBadge domain="engine" value="stalled" />
        )}
        <span className="min-w-0 flex-1 truncate" title={name}>
          {name}
        </span>
        <ChevronRight
          className="size-3.5 text-muted-foreground transition-transform group-hover:translate-x-0.5"
          aria-hidden="true"
        />
      </Link>
    );
  }
  return (
    <Link prefetch={false} href={href} className="group block min-w-0 px-3 py-2 transition-colors hover:bg-muted/40">
      <div className="flex min-w-0 items-center gap-2">
        <span className={cn("size-1.5 shrink-0 rounded-full", taskDotClass(task))} aria-hidden="true" />
        <span className="min-w-0 flex-1 truncate font-medium text-[13px]" title={task.description}>
          {name}
        </span>
        {status}
      </div>
      <div className="mt-1 flex flex-wrap items-center gap-x-2.5 gap-y-0.5 pl-3.5 text-[11px] text-muted-foreground">
        <span className="max-w-32 truncate font-mono" title={task.id}>
          #{task.id}
        </span>
        {showEngine && task.engine_mode && (
          <StatusBadge domain="engine" value={task.engine_mode} className="border-0 bg-transparent px-0 py-0" dot />
        )}
        {!!task.goals_total && (
          <span className="flex items-center gap-1.5 tabular-nums" title={t("Goal progress")}>
            <Progress
              aria-label={t("Goal progress")}
              value={Math.min(100, ((task.goals_met ?? 0) / task.goals_total) * 100)}
              className="h-1 w-12"
            />
            {task.goals_met ?? 0}/{task.goals_total}
          </span>
        )}
        {!!task.in_flight && (
          <span>
            {t("In flight")} {task.in_flight}
          </span>
        )}
        <span className="ml-auto tabular-nums" title={t("Last activity")}>
          {fmtRel(lastActivity(task))}
        </span>
      </div>
    </Link>
  );
}

function severityBarClass(severity: string): string {
  switch (severity) {
    case "critical":
      return "bg-rose-500";
    case "high":
      return "bg-red-500";
    case "medium":
      return "bg-amber-500";
    default:
      return "bg-slate-400";
  }
}

export function FindingRow({ finding: item }: { finding: FindingPreview }) {
  const title = item.name?.trim() ? item.name : item.vulnclass;
  const href = `/function/findings/detail?id=${encodeURIComponent(item.finding_id)}`;
  return (
    <Link
      prefetch={false}
      href={href}
      className="group flex min-w-0 items-start gap-2.5 px-3 py-2 transition-colors hover:bg-muted/40"
    >
      <span
        className={cn("mt-0.5 h-8 w-0.5 shrink-0 rounded-full", severityBarClass(item.severity))}
        aria-hidden="true"
      />
      <StatusBadge domain="severity" value={item.severity} className="mt-0.5 shrink-0" />
      <div className="min-w-0 flex-1">
        <div className="flex min-w-0 items-baseline gap-2">
          <span className="truncate font-medium text-[13px]" title={title}>
            {title}
          </span>
          <span
            className="hidden max-w-[38%] truncate text-[11px] text-muted-foreground sm:block"
            title={item.task_description}
          >
            {item.task_description}
          </span>
        </div>
        <p className="mt-0.5 truncate text-[11px] text-muted-foreground" title={item.summary}>
          {item.summary}
        </p>
      </div>
      <span className="shrink-0 pt-0.5 text-[10px] text-muted-foreground tabular-nums">{fmtRel(item.ts)}</span>
    </Link>
  );
}
