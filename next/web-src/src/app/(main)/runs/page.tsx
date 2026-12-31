"use client";

import * as React from "react";

import { useRouter } from "next/navigation";

import {
  ClockIcon,
  GlobeIcon,
  PlayCircleIcon,
  PlusIcon,
  RefreshCwIcon,
  RotateCcwIcon,
  SearchIcon,
  SquareIcon,
  Trash2Icon,
} from "lucide-react";
import { toast } from "sonner";

import { firstLinePreview } from "@/components/runs/brief-card";
import { NewRunSheet } from "@/components/runs/new-run-sheet";
import { AddScopeDialog, ExtendRunDialog } from "@/components/runs/run-action-dialogs";
import { IconTip, PageHeader } from "@/components/shell/app-shell";
import { StatusBadge } from "@/components/status-badge";
import { Alert, AlertDescription } from "@/components/ui/alert";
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
import { Card, CardContent } from "@/components/ui/card";
import { Empty, EmptyContent, EmptyDescription, EmptyHeader, EmptyMedia, EmptyTitle } from "@/components/ui/empty";
import { Input } from "@/components/ui/input";
import { Skeleton } from "@/components/ui/skeleton";
import { Table, TableBody, TableCell, TableHead, TableHeader, TableRow } from "@/components/ui/table";
import { useQueryState } from "@/hooks/use-query-state";
import { useSnapshot } from "@/hooks/use-snapshot";
import { t } from "@/i18n";
import { api } from "@/lib/api";
import { formatRunElapsed } from "@/lib/download";
import { formatShortDateTime, formatTokens } from "@/lib/format";
import { formatRelativeTime } from "@/lib/time";
import type { BotInfo, RunCard } from "@/lib/types";
import { cn } from "@/lib/utils";

const STATUS_FILTERS = ["all", "queued", "running", "done", "stopped", "interrupted", "error"] as const;

function statusFilterLabel(status: (typeof STATUS_FILTERS)[number]): string {
  switch (status) {
    case "all":
      return t("All");
    case "queued":
      return t("Queued");
    case "running":
      return t("Running");
    case "done":
      return t("Completed");
    case "stopped":
      return t("Stopped");
    case "interrupted":
      return t("Interrupted");
    case "error":
      return t("Error");
  }
}

function isTerminal(status: RunCard["status"]): boolean {
  return status === "done" || status === "stopped" || status === "error" || status === "interrupted";
}

function getRunHeadlinePreview(run: RunCard): string {
  const headline = run.brief?.headline?.trim() || run.title?.trim();
  if (headline) return headline;
  if (run.objective?.trim()) return firstLinePreview(run.objective, 60);
  return "";
}

function getRunSummaryPreview(run: RunCard): string {
  if (run.summary.trim()) return firstLinePreview(run.summary, 100);
  const headline = run.brief?.headline?.trim() || run.title?.trim();
  if (headline) return headline;
  if (run.objective?.trim()) return firstLinePreview(run.objective, 60);
  if (run.error?.trim()) return firstLinePreview(run.error, 80);
  return "";
}

function RunItemBadge({ run }: { run: RunCard }) {
  const num = run.item_number;
  if (typeof num === "number" && num > 0) {
    const title = run.item_title?.trim();
    return (
      <Badge
        variant="secondary"
        className="max-w-[160px] truncate text-[10px]"
        title={title ? `${t("Item #{num}", { num })} · ${title}` : undefined}
      >
        {t("Item #{num}", { num })}
      </Badge>
    );
  }
  if (!run.item_id) return null;
  return (
    <Badge variant="secondary" className="font-mono text-[10px]" title={run.item_id}>
      {t("Item {id}", { id: run.item_id.slice(0, 8) })}
    </Badge>
  );
}

function RunDepthCell({ run }: { run: RunCard }) {
  const total = run.hyp_total ?? 0;
  const verified = run.hyp_verified ?? 0;
  const active = run.hyp_active ?? 0;
  const open = run.hyp_open ?? 0;
  const refuted = run.hyp_refuted ?? 0;
  const denom = Math.max(1, total, verified + active + open + refuted);
  const vPct = (verified / denom) * 100;
  const aPct = (active / denom) * 100;
  const oPct = (open / denom) * 100;
  const rPct = (refuted / denom) * 100;

  const breakdownTitle = t("Verified {verified} · Active {active} · Open {open} · Refuted {refuted}", {
    verified,
    active,
    open,
    refuted,
  });

  let subline = "";
  if (run.current_hypothesis) {
    subline = run.current_hypothesis;
  } else if ((run.expansion_cycle ?? 0) > 0) {
    subline = t("Expansion cycle {cycle}", { cycle: run.expansion_cycle ?? 0 });
  }

  if (total === 0 && !subline) {
    return <span className="text-muted-foreground font-mono text-xs">—</span>;
  }

  return (
    <div className="grid max-w-[210px] min-w-[140px] gap-1" title={total > 0 ? breakdownTitle : undefined}>
      {total > 0 && (
        <div className="flex items-center gap-2">
          <div className="bg-muted flex h-1.5 min-w-[64px] flex-1 overflow-hidden rounded-full">
            {vPct > 0 && <div className="bg-emerald-500" style={{ width: `${vPct}%` }} />}
            {aPct > 0 && <div className="bg-blue-500" style={{ width: `${aPct}%` }} />}
            {oPct > 0 && <div className="bg-amber-500" style={{ width: `${oPct}%` }} />}
            {rPct > 0 && <div className="bg-slate-400 dark:bg-slate-600" style={{ width: `${rPct}%` }} />}
          </div>
          <span className="text-muted-foreground shrink-0 font-mono text-[11px] tabular-nums">
            {verified}/{total}
          </span>
        </div>
      )}
      {subline && (
        <p className="text-muted-foreground truncate text-[11px]" title={subline}>
          {subline}
        </p>
      )}
    </div>
  );
}

export default function RunsPage() {
  const router = useRouter();
  const [statusFilter, setStatusFilter] = useQueryState("status", "all", STATUS_FILTERS);
  const [query, setQuery] = React.useState("");

  const [newSheetOpen, setNewSheetOpen] = React.useState(false);
  const [extendingRun, setExtendingRun] = React.useState<RunCard | null>(null);
  const [scopingRun, setScopingRun] = React.useState<RunCard | null>(null);
  const [deletingRun, setDeletingRun] = React.useState<RunCard | null>(null);
  const [busyId, setBusyId] = React.useState<string | null>(null);
  const [deleting, setDeleting] = React.useState(false);

  const runsSnap = useSnapshot("runs:list", (signal) => api.runs(signal, 200), 8_000);
  const metaSnap = useSnapshot(
    "runs:meta",
    async (signal) => {
      const [profilesRes, settingsRes, botsRes] = await Promise.all([
        api.llmProfiles(signal).catch(() => ({ profiles: [], items: [] })),
        api.settings(signal).catch(() => undefined),
        api.bots(signal, { lite: true }).catch(() => ({ items: [] as BotInfo[], chief_id: "" })),
      ]);
      return {
        profiles: profilesRes.profiles ?? profilesRes.items ?? [],
        defaults: settingsRes?.settings.defaults,
        bots: botsRes.items ?? [],
      };
    },
    30_000,
  );

  const botNameById = React.useMemo(() => {
    const map = new Map<string, string>();
    for (const b of metaSnap.value?.bots ?? []) {
      map.set(b.id, b.name);
    }
    return map;
  }, [metaSnap.value?.bots]);

  function runOriginLabel(run: RunCard): string {
    if (run.origin === "verification") return t("沙箱验证 worker");
    if (run.origin === "operator") return t("Owner created");
    if (run.bot_id) {
      const name = botNameById.get(run.bot_id);
      if (name) return t("Bot: {name}", { name });
    }
    return t("Bot created");
  }

  const allRuns = runsSnap.value?.items ?? [];

  const counts = React.useMemo(() => {
    const map: Record<string, number> = { all: allRuns.length };
    for (const r of allRuns) {
      map[r.status] = (map[r.status] ?? 0) + 1;
    }
    return map;
  }, [allRuns]);

  const filteredRuns = React.useMemo(() => {
    const q = query.trim().toLowerCase();
    return [...allRuns]
      .filter((r) => {
        if (statusFilter !== "all" && r.status !== statusFilter) return false;
        if (!q) return true;
        return (
          r.target.toLowerCase().includes(q) ||
          (r.title ?? "").toLowerCase().includes(q) ||
          (r.brief?.headline ?? "").toLowerCase().includes(q) ||
          (r.item_title ?? "").toLowerCase().includes(q) ||
          (r.objective ?? "").toLowerCase().includes(q) ||
          (r.summary ?? "").toLowerCase().includes(q) ||
          (r.current_hypothesis ?? "").toLowerCase().includes(q) ||
          (r.queue_blocked_reason ?? "").toLowerCase().includes(q) ||
          r.id.toLowerCase().includes(q)
        );
      })
      .sort((a, b) => Date.parse(b.created_at) - Date.parse(a.created_at));
  }, [allRuns, statusFilter, query]);

  function openDetail(runId: string) {
    router.push(`/runs/detail?id=${encodeURIComponent(runId)}`);
  }

  async function handleStop(run: RunCard) {
    setBusyId(run.id);
    try {
      await api.stopRun(run.id);
      toast.success(t("Stopped run {target}", { target: run.target }));
      await runsSnap.refresh(true);
    } catch (err) {
      toast.error((err as Error).message);
    } finally {
      setBusyId(null);
    }
  }

  async function handleRerun(run: RunCard) {
    setBusyId(run.id);
    try {
      const next = await api.rerun(run.id);
      toast.success(t("Rerun queued for {target}", { target: next.target }));
      await runsSnap.refresh(true);
    } catch (err) {
      toast.error((err as Error).message);
    } finally {
      setBusyId(null);
    }
  }

  async function handleConfirmDelete() {
    if (!deletingRun) return;
    setDeleting(true);
    try {
      await api.deleteRun(deletingRun.id);
      toast.success(t("Deleted run {target}", { target: deletingRun.target }));
      setDeletingRun(null);
      await runsSnap.refresh(true);
    } catch (err) {
      toast.error((err as Error).message);
      setDeletingRun(null);
    } finally {
      setDeleting(false);
    }
  }

  function renderActions(run: RunCard) {
    const busy = busyId === run.id;
    return (
      <div className="flex items-center justify-end gap-1">
        {(run.status === "queued" || run.status === "running") && (
          <IconTip label={t("Stop")}>
            <Button
              type="button"
              size="icon-xs"
              variant="ghost"
              disabled={busy}
              aria-label={t("Stop")}
              onClick={(e) => {
                e.stopPropagation();
                void handleStop(run);
              }}
              className="text-muted-foreground hover:text-destructive"
            >
              <SquareIcon className="size-3.5" />
            </Button>
          </IconTip>
        )}
        {run.status === "running" && (
          <>
            <IconTip label={t("Extend")}>
              <Button
                type="button"
                size="icon-xs"
                variant="ghost"
                disabled={busy}
                aria-label={t("Extend")}
                onClick={(e) => {
                  e.stopPropagation();
                  setExtendingRun(run);
                }}
              >
                <ClockIcon className="size-3.5" />
              </Button>
            </IconTip>
            <IconTip label={t("Add scope")}>
              <Button
                type="button"
                size="icon-xs"
                variant="ghost"
                disabled={busy}
                aria-label={t("Add scope")}
                onClick={(e) => {
                  e.stopPropagation();
                  setScopingRun(run);
                }}
              >
                <GlobeIcon className="size-3.5" />
              </Button>
            </IconTip>
          </>
        )}
        {isTerminal(run.status) && (
          <>
            <IconTip label={t("Rerun")}>
              <Button
                type="button"
                size="icon-xs"
                variant="ghost"
                disabled={busy}
                aria-label={t("Rerun")}
                onClick={(e) => {
                  e.stopPropagation();
                  void handleRerun(run);
                }}
              >
                <RotateCcwIcon className="size-3.5" />
              </Button>
            </IconTip>
            <IconTip label={t("Delete")}>
              <Button
                type="button"
                size="icon-xs"
                variant="ghost"
                disabled={busy}
                aria-label={t("Delete")}
                onClick={(e) => {
                  e.stopPropagation();
                  setDeletingRun(run);
                }}
                className="text-muted-foreground hover:text-destructive"
              >
                <Trash2Icon className="size-3.5" />
              </Button>
            </IconTip>
          </>
        )}
      </div>
    );
  }

  return (
    <div className="grid min-w-0 grid-cols-1 gap-4 [&>*]:min-w-0">
      <PageHeader
        title={t("Runs")}
        description={t("Monitor active runs, adjust scope or duration, and review completed assessments.")}
        actions={
          <>
            <Button
              type="button"
              variant="outline"
              size="sm"
              onClick={() => void runsSnap.refresh(true)}
              aria-label={t("Refresh")}
            >
              <RefreshCwIcon className={runsSnap.refreshing ? "animate-spin" : undefined} />
              {t("Refresh")}
            </Button>
            <Button type="button" size="sm" onClick={() => setNewSheetOpen(true)}>
              <PlusIcon />
              {t("New run")}
            </Button>
          </>
        }
      />

      {runsSnap.error && (
        <Alert variant="destructive">
          <AlertDescription>{runsSnap.error.message}</AlertDescription>
        </Alert>
      )}

      {/* Filter bar */}
      <div className="flex min-w-0 flex-col gap-3 sm:flex-row sm:items-center sm:justify-between">
        <div className="flex min-w-0 items-center gap-1 overflow-x-auto pb-1 sm:pb-0">
          {STATUS_FILTERS.map((st) => {
            const active = statusFilter === st;
            const count = counts[st] ?? 0;
            return (
              <button
                key={st}
                type="button"
                onClick={() => setStatusFilter(st)}
                className={cn(
                  "focus-visible:outline-ring inline-flex shrink-0 items-center gap-1.5 rounded-md border px-2.5 py-1 text-xs font-medium transition-colors focus-visible:outline-2",
                  active
                    ? "border-primary bg-primary text-primary-foreground"
                    : "border-border bg-background text-muted-foreground hover:bg-muted/60 hover:text-foreground",
                )}
              >
                <span>{statusFilterLabel(st)}</span>
                <span className={cn("font-mono text-[11px]", active ? "opacity-80" : "text-muted-foreground")}>
                  {count}
                </span>
              </button>
            );
          })}
        </div>
        <div className="relative w-full sm:w-64">
          <SearchIcon
            className="text-muted-foreground pointer-events-none absolute top-1/2 left-2.5 size-3.5 -translate-y-1/2"
            aria-hidden="true"
          />
          <Input
            value={query}
            onChange={(e) => setQuery(e.target.value)}
            placeholder={t("Filter by target or objective…")}
            aria-label={t("Filter by target or objective…")}
            className="h-8 pl-8 text-xs"
          />
        </div>
      </div>

      {/* Loading skeleton */}
      {!runsSnap.value && runsSnap.refreshing && (
        <div className="grid gap-2.5">
          <Skeleton className="h-14 w-full rounded-lg" />
          <Skeleton className="h-14 w-full rounded-lg" />
          <Skeleton className="h-14 w-full rounded-lg" />
        </div>
      )}

      {/* Empty state */}
      {Boolean(runsSnap.value || !runsSnap.refreshing) && filteredRuns.length === 0 && (
        <Empty className="bg-card border py-12">
          <EmptyHeader>
            <EmptyMedia variant="icon">
              <PlayCircleIcon />
            </EmptyMedia>
            <EmptyTitle>{allRuns.length === 0 ? t("No runs yet") : t("No matching runs")}</EmptyTitle>
            <EmptyDescription>
              {allRuns.length === 0
                ? t("Launch your first automated run to begin reconnaissance and verification.")
                : t("Try clearing the status filter or search query.")}
            </EmptyDescription>
          </EmptyHeader>
          {allRuns.length === 0 && (
            <EmptyContent>
              <Button type="button" onClick={() => setNewSheetOpen(true)}>
                <PlusIcon />
                {t("New run")}
              </Button>
            </EmptyContent>
          )}
        </Empty>
      )}

      {/* Desktop table */}
      {filteredRuns.length > 0 && (
        <>
          <Card className="hidden overflow-hidden md:block">
            <CardContent className="p-0">
              <div className="overflow-x-auto">
                <Table className="min-w-[980px]">
                  <TableHeader>
                    <TableRow>
                      <TableHead className="w-36">{t("Status")}</TableHead>
                      <TableHead>{t("Target")}</TableHead>
                      <TableHead className="w-48">{t("Depth")}</TableHead>
                      <TableHead className="w-24 text-right">{t("Verified")}</TableHead>
                      <TableHead>{t("Summary / Objective")}</TableHead>
                      <TableHead className="w-24 text-right">{t("Rounds")}</TableHead>
                      <TableHead className="w-20 text-right">{t("Tokens")}</TableHead>
                      <TableHead className="w-36">{t("Time & duration")}</TableHead>
                      <TableHead className="w-24 text-right">{t("Actions")}</TableHead>
                    </TableRow>
                  </TableHeader>
                  <TableBody>
                    {filteredRuns.map((run) => {
                      const headlinePreview = getRunHeadlinePreview(run);
                      const summaryPreview = getRunSummaryPreview(run);
                      return (
                        <TableRow key={run.id} className="cursor-pointer" onClick={() => openDetail(run.id)}>
                          <TableCell>
                            <div className="flex flex-col items-start gap-1">
                              <div className="flex flex-wrap items-center gap-1">
                                <StatusBadge
                                  domain="task"
                                  value={run.status}
                                  dot
                                  className={
                                    run.status === "running" ? "[&>span:first-child]:animate-pulse" : undefined
                                  }
                                />
                                {(run.origin || run.bot_id) && (
                                  <Badge variant="outline" className="text-[10px]">
                                    {runOriginLabel(run)}
                                  </Badge>
                                )}
                              </div>
                              {run.status === "queued" && run.queue_blocked_reason && (
                                <span
                                  className="max-w-[180px] truncate text-[11px] leading-snug text-amber-600 dark:text-amber-400"
                                  title={run.queue_blocked_reason}
                                >
                                  {run.queue_blocked_reason}
                                </span>
                              )}
                              <RunItemBadge run={run} />
                            </div>
                          </TableCell>
                          <TableCell>
                            <div className="grid max-w-[260px] gap-0.5">
                              <div className="flex items-center gap-1.5">
                                <span
                                  className="max-w-[200px] truncate font-mono text-xs font-medium"
                                  title={run.target}
                                >
                                  {run.target}
                                </span>
                                <span className="text-muted-foreground font-mono text-[11px]">#{run.run_seq}</span>
                                {run.is_cve_focused && (
                                  <Badge
                                    variant="outline"
                                    className="border-violet-500/40 bg-violet-500/10 px-1.5 py-0 font-mono text-[10px] text-violet-700 dark:text-violet-300"
                                  >
                                    CVE
                                  </Badge>
                                )}
                              </div>
                              {headlinePreview && (
                                <p className="text-muted-foreground truncate text-[11px]" title={headlinePreview}>
                                  {headlinePreview}
                                </p>
                              )}
                            </div>
                          </TableCell>
                          <TableCell>
                            <RunDepthCell run={run} />
                          </TableCell>
                          <TableCell className="text-right">
                            {run.verified_count > 0 ? (
                              <Badge
                                variant="outline"
                                className="border-emerald-500/35 bg-emerald-500/10 font-mono text-[11px] text-emerald-700 tabular-nums dark:text-emerald-300"
                              >
                                {run.verified_count}
                              </Badge>
                            ) : (
                              <span className="text-muted-foreground font-mono text-xs tabular-nums">0</span>
                            )}
                          </TableCell>
                          <TableCell className="max-w-[260px]">
                            <p className="text-muted-foreground truncate text-xs" title={summaryPreview}>
                              {summaryPreview || "—"}
                            </p>
                          </TableCell>
                          <TableCell className="text-right font-mono text-xs tabular-nums">
                            {run.rounds}
                            {run.max_rounds > 0 ? ` / ${run.max_rounds}` : ""}
                          </TableCell>
                          <TableCell className="text-right font-mono text-xs tabular-nums">
                            {formatTokens(run.tokens_used)}
                          </TableCell>
                          <TableCell className="text-xs">
                            <div className="grid gap-0.5">
                              <span
                                className="font-mono whitespace-nowrap"
                                title={formatShortDateTime(run.started_at ?? run.created_at)}
                              >
                                {formatRelativeTime(run.started_at ?? run.created_at)}
                              </span>
                              <span className="text-muted-foreground font-mono text-[11px]">
                                {run.started_at ? formatRunElapsed(run.started_at, run.ended_at) : t("Waiting")}
                              </span>
                            </div>
                          </TableCell>
                          <TableCell className="text-right">{renderActions(run)}</TableCell>
                        </TableRow>
                      );
                    })}
                  </TableBody>
                </Table>
              </div>
            </CardContent>
          </Card>

          {/* Mobile card list */}
          <div className="grid min-w-0 grid-cols-1 gap-2.5 md:hidden">
            {filteredRuns.map((run) => {
              const cardTitle = run.title?.trim() || run.brief?.headline?.trim();
              const summaryPreview = getRunSummaryPreview(run);
              return (
                <Card
                  key={run.id}
                  size="sm"
                  className="min-w-0 cursor-pointer overflow-hidden"
                  onClick={() => openDetail(run.id)}
                >
                  <CardContent className="grid gap-2.5">
                    <div className="flex items-start justify-between gap-2">
                      <div className="min-w-0 flex-1 space-y-1">
                        <div className="flex flex-wrap items-center gap-1.5">
                          <StatusBadge
                            domain="task"
                            value={run.status}
                            dot
                            className={run.status === "running" ? "[&>span:first-child]:animate-pulse" : undefined}
                          />
                          {(run.origin || run.bot_id) && (
                            <Badge variant="outline" className="text-[10px]">
                              {runOriginLabel(run)}
                            </Badge>
                          )}
                          <span className="text-muted-foreground font-mono text-xs">#{run.run_seq}</span>
                          <RunItemBadge run={run} />
                          {run.verified_count > 0 && (
                            <Badge
                              variant="outline"
                              className="border-emerald-500/30 bg-emerald-500/10 font-mono text-[10px] text-emerald-700 dark:text-emerald-300"
                            >
                              {t("{count} verified", { count: run.verified_count })}
                            </Badge>
                          )}
                        </div>
                        {run.status === "queued" && run.queue_blocked_reason && (
                          <p className="text-[11px] leading-snug text-amber-600 dark:text-amber-400">
                            {run.queue_blocked_reason}
                          </p>
                        )}
                        <div className="flex items-center gap-1.5">
                          <p className={cn("truncate text-sm font-medium", !cardTitle && "font-mono")}>
                            {cardTitle || run.target}
                          </p>
                          {run.is_cve_focused && (
                            <Badge
                              variant="outline"
                              className="shrink-0 border-violet-500/40 bg-violet-500/10 px-1.5 py-0 font-mono text-[10px] text-violet-700 dark:text-violet-300"
                            >
                              CVE
                            </Badge>
                          )}
                        </div>
                        {cardTitle && (
                          <p className="text-muted-foreground truncate font-mono text-[11px]">{run.target}</p>
                        )}
                      </div>
                      {renderActions(run)}
                    </div>
                    {((run.hyp_total ?? 0) > 0 || run.current_hypothesis || (run.expansion_cycle ?? 0) > 0) && (
                      <RunDepthCell run={run} />
                    )}
                    {summaryPreview && summaryPreview !== cardTitle && (
                      <p className="text-muted-foreground line-clamp-2 text-xs">{summaryPreview}</p>
                    )}
                    <div className="text-muted-foreground flex flex-wrap items-center gap-2 font-mono text-[11px]">
                      <span>
                        {t("{count} rounds", { count: run.rounds })}
                        {run.max_rounds > 0 ? ` / ${run.max_rounds}` : ""}
                      </span>
                      <span aria-hidden="true">·</span>
                      <span>{formatTokens(run.tokens_used)}</span>
                      <span aria-hidden="true">·</span>
                      <span>{formatRelativeTime(run.started_at ?? run.created_at)}</span>
                      {run.started_at && (
                        <>
                          <span aria-hidden="true">·</span>
                          <span>{formatRunElapsed(run.started_at, run.ended_at)}</span>
                        </>
                      )}
                    </div>
                  </CardContent>
                </Card>
              );
            })}
          </div>
        </>
      )}

      <NewRunSheet
        open={newSheetOpen}
        onOpenChange={setNewSheetOpen}
        profiles={metaSnap.value?.profiles ?? []}
        defaults={metaSnap.value?.defaults}
        onCreated={() => void runsSnap.refresh(true)}
      />

      <ExtendRunDialog
        run={extendingRun}
        open={extendingRun !== null}
        onOpenChange={(o) => !o && setExtendingRun(null)}
        onUpdated={() => void runsSnap.refresh(true)}
      />

      <AddScopeDialog
        run={scopingRun}
        open={scopingRun !== null}
        onOpenChange={(o) => !o && setScopingRun(null)}
        onUpdated={() => void runsSnap.refresh(true)}
      />

      <AlertDialog open={deletingRun !== null} onOpenChange={(o) => !o && setDeletingRun(null)}>
        <AlertDialogContent>
          <AlertDialogHeader>
            <AlertDialogTitle>{t("Delete run?")}</AlertDialogTitle>
            <AlertDialogDescription>
              {deletingRun
                ? t("This will permanently remove run #{seq} ({target}) and its recorded events.", {
                    seq: deletingRun.run_seq,
                    target: deletingRun.target,
                  })
                : ""}
            </AlertDialogDescription>
          </AlertDialogHeader>
          <AlertDialogFooter>
            <AlertDialogCancel disabled={deleting}>{t("Cancel")}</AlertDialogCancel>
            <AlertDialogAction
              variant="destructive"
              disabled={deleting}
              onClick={(e) => {
                e.preventDefault();
                void handleConfirmDelete();
              }}
            >
              {deleting ? t("Deleting…") : t("Delete")}
            </AlertDialogAction>
          </AlertDialogFooter>
        </AlertDialogContent>
      </AlertDialog>
    </div>
  );
}
