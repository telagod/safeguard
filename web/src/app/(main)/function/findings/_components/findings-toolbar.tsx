"use client";

import * as React from "react";

import { BugIcon, SearchIcon, SlidersHorizontalIcon, XIcon } from "lucide-react";

import { Badge } from "@/components/ui/badge";
import { Button } from "@/components/ui/button";
import { InputGroup, InputGroupAddon, InputGroupInput } from "@/components/ui/input-group";
import { Select, SelectContent, SelectItem, SelectTrigger, SelectValue } from "@/components/ui/select";
import { ToggleGroup, ToggleGroupItem } from "@/components/ui/toggle-group";
import { t } from "@/i18n";
import { FINDING_CATEGORIES, vulnClassLabel } from "@/lib/finding-taxonomy-meta";
import { statusMeta } from "@/lib/status";
import type { FindingReportState, FindingStats, FindingStatus, Severity, VerificationStatus } from "@/lib/types";
import { cn } from "@/lib/utils";

import type { FindingsFilters } from "../_state/findings-page.reducer";
import {
  FINDING_REPORT_STATES,
  FINDING_STATUSES,
  REPORT_STATE_META,
  UNASSIGNED_TASK,
  VERIFICATION_META,
  VERIFICATION_STATUSES,
} from "./findings-table";

const severityDot = {
  critical: "bg-rose-600",
  high: "bg-red-500",
  medium: "bg-amber-500",
  low: "bg-slate-500",
};

export function FindingsToolbar({
  filters,
  stats,
  loaded,
  hasFilters,
  onChange,
  onClear,
}: {
  filters: FindingsFilters;
  stats: Omit<FindingStats, "tasks" | "vulnclasses"> & {
    tasks?: FindingStats["tasks"] | null;
    vulnclasses?: FindingStats["vulnclasses"] | null;
  };
  loaded: boolean;
  hasFilters: boolean;
  onChange: (patch: Partial<FindingsFilters>) => void;
  onClear: () => void;
}) {
  const [expanded, setExpanded] = React.useState(false);
  const [advanced, setAdvanced] = React.useState(false);
  const { severity, status, reportState, verificationStatus, findingCategory, vulnclass, task, sort, search } = filters;
  const selectedTask = (stats.tasks ?? []).find((option) => String(option.id) === task);
  const advancedCount = [reportState, vulnclass, task, findingCategory].filter((value) => value !== "all").length;
  const filterCount = advancedCount + [status, verificationStatus, severity].filter((value) => value !== "all").length;
  const overview = [
    [t("Total findings"), stats.total],
    [t("Pending"), stats.pending],
    [t("Submitted"), stats.submitted],
    [t("Accepted"), stats.accepted],
  ] as const;
  return (
    <div className="@container flex min-w-0 shrink-0 flex-col gap-1.5">
      <div
        className={cn(
          "@2xl:order-none order-last @2xl:flex flex-wrap items-center justify-between gap-x-4 gap-y-1",
          expanded ? "flex" : "hidden",
        )}
      >
        <dl className="flex flex-wrap items-center gap-x-3.5 gap-y-1 text-xs">
          {overview.map(([label, count]) => (
            <div key={label} className="flex items-baseline gap-1">
              <dt className="text-muted-foreground">{label}</dt>
              <dd className="font-semibold text-[13px] tabular-nums">{loaded ? count : "—"}</dd>
            </div>
          ))}
        </dl>
        <ToggleGroup
          type="single"
          value={severity}
          onValueChange={(value) => value && onChange({ severity: value as "all" | Severity })}
          aria-label={t("Severity")}
          className="flex-wrap"
          variant="default"
          size="sm"
          spacing={1}
        >
          {(
            [
              ["all", t("All")],
              ["critical", t("Critical")],
              ["high", t("High")],
              ["medium", t("Medium")],
              ["low", t("Low")],
            ] as const
          ).map(([val, label]) => (
            <ToggleGroupItem
              key={val}
              value={val}
              aria-label={t("Filter by {label} severity", { label })}
              className="gap-1.5 px-1.5 text-muted-foreground data-[state=on]:text-foreground"
            >
              {val !== "all" && <span aria-hidden="true" className={cn("size-1.5 rounded-full", severityDot[val])} />}
              {label}
              {val !== "all" && <span className="font-semibold tabular-nums">{loaded ? stats[val] : "—"}</span>}
            </ToggleGroupItem>
          ))}
        </ToggleGroup>
      </div>
      <div className="grid @3xl:grid-cols-[minmax(10rem,1fr)_auto_auto_auto_auto] grid-cols-2 items-center gap-2">
        <div className="@3xl:col-span-1 col-span-2 flex min-w-0 items-center gap-2">
          <InputGroup className="min-w-0 flex-1">
            <InputGroupInput
              type="search"
              value={search}
              onChange={(event) => onChange({ search: event.target.value })}
              placeholder={t("Search findings")}
              aria-label={t("Search findings")}
            />
            <InputGroupAddon>
              <SearchIcon aria-hidden="true" />
            </InputGroupAddon>
          </InputGroup>
          <Button
            type="button"
            variant={expanded ? "secondary" : "outline"}
            aria-expanded={expanded}
            aria-controls="finding-filters"
            className="@3xl:hidden"
            onClick={() => setExpanded((open) => !open)}
          >
            <SlidersHorizontalIcon />
            {t("Filters")}
            {filterCount > 0 && <span className="font-semibold tabular-nums">{filterCount}</span>}
          </Button>
        </div>
        <div id="finding-filters" className={expanded ? "contents" : "@3xl:contents hidden"}>
          <Select
            value={verificationStatus}
            onValueChange={(v) => onChange({ verificationStatus: v as "all" | VerificationStatus })}
          >
            <SelectTrigger className="w-full min-w-0" aria-label={t("Verification")}>
              <SelectValue placeholder={t("Verification")} />
            </SelectTrigger>
            <SelectContent>
              <SelectItem value="all">{t("All verification states")}</SelectItem>
              {VERIFICATION_STATUSES.map((st) => (
                <SelectItem key={st} value={st}>
                  {VERIFICATION_META[st].label}
                </SelectItem>
              ))}
            </SelectContent>
          </Select>
          <Select value={status} onValueChange={(v) => onChange({ status: v as "all" | FindingStatus })}>
            <SelectTrigger className="w-full min-w-0" aria-label={t("Status")}>
              <SelectValue placeholder={t("Status")} />
            </SelectTrigger>
            <SelectContent>
              <SelectItem value="all">{t("All statuses")}</SelectItem>
              {FINDING_STATUSES.map((st) => (
                <SelectItem key={st} value={st}>
                  {statusMeta("finding", st).label}
                </SelectItem>
              ))}
            </SelectContent>
          </Select>
          <Select value={sort} onValueChange={(v) => onChange({ sort: v as "severity" | "time" })}>
            <SelectTrigger className="w-full min-w-0" aria-label={t("Sort by")}>
              <SelectValue />
            </SelectTrigger>
            <SelectContent>
              <SelectItem value="severity">{t("By severity")}</SelectItem>
              <SelectItem value="time">{t("By time")}</SelectItem>
            </SelectContent>
          </Select>
          <div className="flex min-w-0 items-center gap-1">
            <Button
              variant="outline"
              className="min-w-0 flex-1 shrink"
              aria-expanded={advanced}
              aria-controls="advanced-finding-filters"
              onClick={() => setAdvanced((open) => !open)}
            >
              <SlidersHorizontalIcon />
              <span className="truncate">{t("Advanced filters")}</span>
              {advancedCount > 0 && <span className="text-primary tabular-nums">{advancedCount}</span>}
            </Button>
            {hasFilters && (
              <Button
                variant="ghost"
                size="icon"
                onClick={onClear}
                title={t("Clear filters")}
                aria-label={t("Clear filters")}
              >
                <XIcon />
              </Button>
            )}
          </div>
          <div id="advanced-finding-filters" hidden={!advanced} className="col-span-full space-y-2.5 border-t pt-2.5">
            <div className="grid min-w-0 @xl:grid-cols-3 grid-cols-1 gap-2">
              <Select
                value={reportState}
                onValueChange={(v) => onChange({ reportState: v as "all" | FindingReportState })}
              >
                <SelectTrigger className="w-full min-w-0" aria-label={t("Report stage")}>
                  <SelectValue placeholder={t("Report stage")} />
                </SelectTrigger>
                <SelectContent>
                  <SelectItem value="all">{t("All report stages")}</SelectItem>
                  {FINDING_REPORT_STATES.map((st) => (
                    <SelectItem key={st} value={st}>
                      {REPORT_STATE_META[st].label}
                    </SelectItem>
                  ))}
                </SelectContent>
              </Select>
              <Select value={vulnclass} onValueChange={(v) => onChange({ vulnclass: v })}>
                <SelectTrigger className="w-full min-w-0" aria-label={t("Weakness type")}>
                  <SelectValue placeholder={t("Weakness type")} />
                </SelectTrigger>
                <SelectContent>
                  <SelectItem value="all">{t("All types")}</SelectItem>
                  {(stats.vulnclasses ?? []).map((vc) => (
                    <SelectItem key={vc} value={vc}>
                      {vulnClassLabel(vc)}
                    </SelectItem>
                  ))}
                </SelectContent>
              </Select>
              <Select value={task} onValueChange={(v) => onChange({ task: v })}>
                <SelectTrigger className="w-full min-w-0" aria-label={t("Task")}>
                  <SelectValue placeholder={t("Task")} />
                </SelectTrigger>
                <SelectContent>
                  <SelectItem value="all">{t("All tasks")}</SelectItem>
                  <SelectItem value={UNASSIGNED_TASK}>{t("Unlinked / task deleted")}</SelectItem>
                  {task !== "all" && task !== UNASSIGNED_TASK && !selectedTask && (
                    <SelectItem value={task}>{t("Task #{id}", { id: task })}</SelectItem>
                  )}
                  {(stats.tasks ?? []).map((option) => {
                    const id = String(option.id);
                    const label = option.name || option.description || t("Task #{id} (deleted)", { id });
                    return (
                      <SelectItem key={id} value={id}>
                        <span className="flex w-full items-center gap-2">
                          <span className="max-w-[14rem] truncate" title={label}>
                            {label}
                          </span>
                          <span className="inline-flex items-center gap-1 text-muted-foreground tabular-nums">
                            <BugIcon className="size-3.5" aria-hidden="true" />
                            {option.count}
                          </span>
                        </span>
                      </SelectItem>
                    );
                  })}
                </SelectContent>
              </Select>
            </div>
            <div className="flex flex-wrap items-center gap-1.5">
              <Button
                type="button"
                size="sm"
                variant={findingCategory === "all" ? "default" : "outline"}
                className="h-7 gap-1.5 rounded-md px-2 text-xs"
                onClick={() => onChange({ findingCategory: "all" })}
              >
                <span>{t("All categories")}</span>
                <Badge variant="secondary" className="h-4 px-1.5 font-mono text-[10px]">
                  {loaded ? stats.total : "—"}
                </Badge>
              </Button>
              {FINDING_CATEGORIES.map((cat) => {
                const active = findingCategory === cat.key;
                const count = stats.by_category?.[cat.key] ?? 0;
                return (
                  <Button
                    key={cat.key}
                    type="button"
                    size="sm"
                    variant={active ? "default" : "outline"}
                    className="h-7 gap-1.5 rounded-md px-2 text-xs"
                    title={cat.description}
                    onClick={() => onChange({ findingCategory: active ? "all" : cat.key })}
                  >
                    <span>{cat.label}</span>
                    <Badge variant="secondary" className="h-4 px-1.5 font-mono text-[10px]">
                      {loaded ? count : "—"}
                    </Badge>
                  </Button>
                );
              })}
            </div>
          </div>
        </div>
      </div>
      {!advanced && task !== "all" && (
        <Button
          variant="secondary"
          size="sm"
          className="max-w-full self-start"
          onClick={() => onChange({ task: "all" })}
        >
          <span className="truncate">
            {task === UNASSIGNED_TASK
              ? t("Unlinked / task deleted")
              : selectedTask?.name || selectedTask?.description || t("Task #{id}", { id: task })}
          </span>
          <XIcon />
        </Button>
      )}
    </div>
  );
}
