"use client";

import * as React from "react";

import { Button } from "@/components/ui/button";
import { TabsList, TabsTrigger } from "@/components/ui/tabs";
import { t } from "@/i18n";

// The URL stores only the original tab. Both levels of navigation follow it on
// refresh and back/forward, including links created before the views existed.
export const TASK_VIEWS = [
  {
    id: "findings",
    label: t("Findings"),
    tabs: [
      { value: "findings", label: t("Weaknesses") },
      { value: "retests", label: t("Retests") },
      { value: "report", label: t("Report") },
    ],
  },
  {
    id: "progress",
    label: t("Progress"),
    tabs: [
      { value: "overview", label: t("Overview") },
      { value: "sessions", label: t("Sessions") },
      { value: "intercept", label: t("Interception approval") },
      { value: "graph", label: t("Exploration graph") },
      { value: "broadcast", label: t("Broadcast") },
    ],
  },
  {
    id: "resources",
    label: t("Resources"),
    tabs: [
      { value: "assets", label: t("Test assets") },
      { value: "coverage", label: t("Asset coverage") },
      { value: "credentials", label: t("Credentials") },
    ],
  },
] as const;

export type TaskTab = (typeof TASK_VIEWS)[number]["tabs"][number]["value"];

export const TASK_TABS = TASK_VIEWS.flatMap((view) => view.tabs.map((item) => item.value));

export function defaultTaskTab(approval: string | null): TaskTab {
  // Approval-origin links have historically contained only id and approval.
  const id = Number(approval);
  return Number.isSafeInteger(id) && id > 0 ? "sessions" : "findings";
}

export function taskViewFor(tab: string) {
  return TASK_VIEWS.find((view) => view.tabs.some((item) => item.value === tab)) ?? TASK_VIEWS[0];
}

export function TaskNavigation({
  tab,
  onNavigate,
  pendingCount,
}: {
  tab: string;
  onNavigate: (tab: TaskTab) => void;
  pendingCount: number;
}) {
  const current = taskViewFor(tab);
  const strip = React.useRef<HTMLDivElement>(null);
  React.useEffect(() => {
    const container = strip.current;
    const active = container?.querySelector<HTMLElement>(`[role="tab"][data-task-tab="${tab}"]`);
    if (!container || !active) return;
    // Only move the strip. Opening approvals must leave the header in view.
    const viewport = container.getBoundingClientRect();
    const bounds = active.getBoundingClientRect();
    if (bounds.left < viewport.left || bounds.right > viewport.right) {
      container.scrollLeft += (bounds.left + bounds.right - viewport.left - viewport.right) / 2;
    }
  }, [tab]);

  return (
    <div className="flex min-w-0 @3xl/task-header:flex-row flex-col @3xl/task-header:items-center gap-x-5 gap-y-1">
      <fieldset
        aria-label={t("Task views")}
        className="flex min-w-0 shrink-0 items-center gap-0.5 rounded-lg bg-muted p-0.5"
      >
        {TASK_VIEWS.map((view) => (
          <Button
            key={view.id}
            type="button"
            size="sm"
            variant="ghost"
            aria-pressed={view === current}
            data-task-view={view.id}
            className="h-auto min-h-7 min-w-0 flex-1 whitespace-normal @sm/task-header:px-4 px-1 @sm/task-header:text-sm text-muted-foreground text-xs [overflow-wrap:anywhere] aria-pressed:bg-background aria-pressed:text-foreground aria-pressed:shadow-xs"
            onClick={() => onNavigate(view.tabs[0].value)}
          >
            {view.label}
          </Button>
        ))}
      </fieldset>
      <div className="min-w-0 overflow-x-auto" ref={strip}>
        <TabsList aria-label={current.label} variant="line" className="min-w-max gap-1 px-1 sm:gap-2">
          {current.tabs.map((item) => (
            <TabsTrigger key={item.value} data-task-tab={item.value} value={item.value} className="px-2 text-[13px]">
              {item.label}
              {item.value === "intercept" && pendingCount > 0 && (
                <span className="rounded-md bg-amber-500/15 px-1.5 font-semibold text-amber-900 text-xs tabular-nums dark:text-amber-200">
                  {pendingCount}
                </span>
              )}
            </TabsTrigger>
          ))}
        </TabsList>
      </div>
    </div>
  );
}
