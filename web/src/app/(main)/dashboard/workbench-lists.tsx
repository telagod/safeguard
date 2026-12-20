import type { ReactNode } from "react";

import Link from "next/link";

import { ArrowUpRight, ChevronRight } from "lucide-react";

import { StatusBadge } from "@/components/status-badge";
import { Progress } from "@/components/ui/progress";
import { snapshotLabel } from "@/hooks/use-snapshot";
import { t } from "@/i18n";
import type { Snapshot } from "@/lib/snapshot";
import type { FindingPreview, TaskPreview } from "@/lib/types";
import { cn } from "@/lib/utils";

import { fmtRel, lastActivity } from "./workbench";

export function ListSection({
  title,
  href,
  read,
  children,
}: {
  title: string;
  href: string;
  read: Snapshot<unknown>;
  children: ReactNode;
}) {
  return (
    <section className="min-w-0 rounded-lg border bg-card">
      <div className="flex flex-wrap items-center justify-between gap-x-3 gap-y-1 border-b px-4 py-3">
        <h2 className="text-sm font-semibold">
          <Link prefetch={false} href={href} className="inline-flex items-center gap-1 hover:underline">
            {title} <ArrowUpRight className="size-3.5 text-muted-foreground" aria-hidden="true" />
          </Link>
        </h2>
        <span className={cn("text-xs text-muted-foreground", read.error && "text-destructive")}>
          {snapshotLabel(read)}
        </span>
      </div>
      <div className="divide-y empty:hidden">{children}</div>
    </section>
  );
}

export function TaskRow({ task, compact = false }: { task: TaskPreview; compact?: boolean }) {
  const href = `/function/tasks/detail?id=${encodeURIComponent(task.id)}`;
  const name = task.name?.trim() ? task.name : task.description || task.id;
  const needsReview = Boolean(task.initialization_requires_review) || task.settlement_requires_review;
  const status = <StatusBadge domain="task" value={task.status} className="shrink-0" />;
  if (compact) {
    return (
      <Link
        prefetch={false}
        href={`${href}&tab=overview`}
        className="flex min-w-0 items-center gap-2 px-4 py-2.5 text-sm hover:bg-muted/50"
      >
        {status}
        {needsReview ? (
          <span className="text-xs text-amber-800 dark:text-amber-300">{t("Pending review")}</span>
        ) : task.stalled || task.engine_mode === "stalled" ? (
          <StatusBadge domain="engine" value="stalled" />
        ) : null}
        <span className="min-w-0 flex-1 truncate" title={name}>
          {name}
        </span>
        <ChevronRight className="size-3.5 text-muted-foreground" aria-hidden="true" />
      </Link>
    );
  }
  return (
    <Link prefetch={false} href={href} className="block min-w-0 px-4 py-3 hover:bg-muted/50">
      <div className="flex min-w-0 items-center gap-2">
        <span className="min-w-0 flex-1 truncate text-sm font-medium" title={task.description}>
          {name}
        </span>
        {status}
      </div>
      <div className="mt-1.5 flex flex-wrap items-center gap-x-3 gap-y-1 text-xs text-muted-foreground">
        <span className="max-w-32 truncate font-mono" title={task.id}>
          #{task.id}
        </span>
        {task.engine_mode && (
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

export function FindingRow({ finding: item }: { finding: FindingPreview }) {
  const title = item.name?.trim() ? item.name : item.vulnclass;
  const href = `/function/findings/detail?id=${encodeURIComponent(item.finding_id)}`;
  return (
    <Link prefetch={false} href={href} className="flex min-w-0 items-start gap-2.5 px-4 py-2.5 hover:bg-muted/50">
      <StatusBadge domain="severity" value={item.severity} className="shrink-0" />
      <div className="min-w-0 flex-1">
        <div className="flex items-baseline gap-2">
          <span className="max-w-full truncate text-sm font-medium" title={title}>
            {title}
          </span>
          <span
            className="hidden max-w-[38%] truncate text-xs text-muted-foreground sm:block"
            title={item.task_description}
          >
            {item.task_description}
          </span>
        </div>
        <p className="mt-0.5 truncate text-xs text-muted-foreground" title={item.summary}>
          {item.summary}
        </p>
      </div>
      <span className="shrink-0 text-xs tabular-nums text-muted-foreground">{fmtRel(item.ts)}</span>
    </Link>
  );
}
