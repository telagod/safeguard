"use client";

import * as React from "react";

import Link from "next/link";
import { useRouter } from "next/navigation";

import {
  AlertTriangleIcon,
  ArrowLeftIcon,
  ClockIcon,
  CompassIcon,
  CpuIcon,
  GlobeIcon,
  MoreHorizontalIcon,
  RefreshCwIcon,
  RotateCcwIcon,
  ShieldBanIcon,
  SquareIcon,
} from "lucide-react";
import { toast } from "sonner";

import { BriefCard, truncateText } from "@/components/runs/brief-card";
import { DepthTab } from "@/components/runs/detail/depth-tab";
import { EgressTab } from "@/components/runs/detail/egress-tab";
import { FilesTab } from "@/components/runs/detail/files-tab";
import { LiveStreamTab } from "@/components/runs/detail/live-stream-tab";
import { LootTab } from "@/components/runs/detail/loot-tab";
import { OverviewTab } from "@/components/runs/detail/overview-tab";
import { ReportTab } from "@/components/runs/detail/report-tab";
import { UsageTab } from "@/components/runs/detail/usage-tab";
import { useRunEvents } from "@/components/runs/detail/use-run-events";
import {
  AddScopeDialog,
  DenyRulesDialog,
  ExtendRunDialog,
  ModelChainDialog,
  SteerRunDialog,
} from "@/components/runs/run-action-dialogs";
import { StatusBadge } from "@/components/status-badge";
import { Alert, AlertDescription, AlertTitle } from "@/components/ui/alert";
import { Badge } from "@/components/ui/badge";
import { Button } from "@/components/ui/button";
import { Card, CardContent } from "@/components/ui/card";
import {
  DropdownMenu,
  DropdownMenuContent,
  DropdownMenuItem,
  DropdownMenuTrigger,
} from "@/components/ui/dropdown-menu";
import { Empty, EmptyContent, EmptyDescription, EmptyHeader, EmptyMedia, EmptyTitle } from "@/components/ui/empty";
import { Progress } from "@/components/ui/progress";
import { Separator } from "@/components/ui/separator";
import { SidebarTrigger } from "@/components/ui/sidebar";
import { Skeleton } from "@/components/ui/skeleton";
import { Tabs, TabsContent, TabsList, TabsTrigger } from "@/components/ui/tabs";
import { useQueryState } from "@/hooks/use-query-state";
import { useSnapshot } from "@/hooks/use-snapshot";
import { t } from "@/i18n";
import { ApiError, api } from "@/lib/api";
import { formatRunElapsed } from "@/lib/download";
import { formatDurationMs, formatTokens } from "@/lib/format";
import { isGracefulStop, stopReasonLabel } from "@/lib/status";
import { formatRelativeTime } from "@/lib/time";
import type { BotInfo } from "@/lib/types";
import { cn } from "@/lib/utils";

const DETAIL_TABS = ["overview", "depth", "stream", "loot", "files", "egress", "usage", "report"] as const;

export default function RunDetailPage() {
  const router = useRouter();
  const [runId] = useQueryState("id", "");
  const [tab, setTab] = useQueryState("tab", "depth", DETAIL_TABS);

  const [extendOpen, setExtendOpen] = React.useState(false);
  const [scopeOpen, setScopeOpen] = React.useState(false);
  const [denyOpen, setDenyOpen] = React.useState(false);
  const [modelOpen, setModelOpen] = React.useState(false);
  const [steerOpen, setSteerOpen] = React.useState(false);
  const [busyAction, setBusyAction] = React.useState<string | null>(null);

  const detailSnap = useSnapshot(
    runId ? `run:detail:${runId}` : null,
    async (signal) => {
      const [detail, queue, profilesRes, botsRes] = await Promise.all([
        api.run(runId, signal),
        api.systemQueue(signal).catch(() => undefined),
        api.llmProfiles(signal).catch(() => ({ profiles: [], items: [] })),
        api.bots(signal).catch(() => ({ items: [] as BotInfo[], chief_id: "" })),
      ]);
      return {
        run: detail.run,
        userDenyRules: detail.user_deny_rules,
        brief: detail.brief ?? detail.run.brief,
        itemNumber: detail.run.item_number ?? detail.item_number,
        itemTitle: detail.run.item_title ?? detail.item_title,
        verified: detail.verified ?? [],
        excluded: detail.excluded ?? [],
        queue,
        profiles: profilesRes.profiles ?? profilesRes.items ?? [],
        bots: botsRes.items ?? [],
      };
    },
    5_000,
  );

  const depthSnap = useSnapshot(
    runId ? `run:depth:${runId}` : null,
    (signal) => api.runDepth(runId, signal).catch(() => undefined),
    4_000,
  );

  const run = detailSnap.value?.run;
  const userDenyRules = detailSnap.value?.userDenyRules;
  const brief = detailSnap.value?.brief;
  const itemNumber = detailSnap.value?.itemNumber;
  const itemTitle = detailSnap.value?.itemTitle;
  const depth = depthSnap.value;
  const verified = detailSnap.value?.verified ?? [];
  const excluded = detailSnap.value?.excluded ?? [];
  const queue = detailSnap.value?.queue;
  const profiles = detailSnap.value?.profiles ?? [];
  const bots = detailSnap.value?.bots ?? [];

  const rawTitle = run ? run.title?.trim() || brief?.headline?.trim() || run.target : "";
  const displayTitle = rawTitle ? truncateText(rawTitle, 72) : "";
  const hasItemNumber = typeof itemNumber === "number" && itemNumber > 0;
  const trimmedItemTitle = itemTitle?.trim() ?? "";
  const itemBadgeLabel = React.useMemo(() => {
    if (!run) return null;
    if (hasItemNumber) {
      if (trimmedItemTitle) {
        return t("Item #{num} · {title}", {
          num: itemNumber,
          title: truncateText(trimmedItemTitle, 20),
        });
      }
      return t("Item #{num}", { num: itemNumber });
    }
    if (run.item_id) {
      return t("Item {id}", { id: run.item_id.slice(0, 8) });
    }
    return null;
  }, [run, hasItemNumber, itemNumber, trimmedItemTitle]);

  const runOriginLabel = React.useMemo(() => {
    if (!run || (!run.origin && !run.bot_id)) return null;
    if (run.origin === "verification") return t("沙箱验证 worker");
    if (run.origin === "operator") return t("Owner created");
    if (run.bot_id) {
      const matched = bots.find((b) => b.id === run.bot_id);
      if (matched) return t("Bot: {name}", { name: matched.name });
    }
    return t("Bot created");
  }, [run, bots]);

  const isActive = run?.status === "running" || run?.status === "queued";
  const stream = useRunEvents(run ? run.id : null, Boolean(isActive));

  async function handleStop() {
    if (!run) return;
    setBusyAction("stop");
    try {
      await api.stopRun(run.id);
      toast.success(t("Stopped run {target}", { target: run.target }));
      await detailSnap.refresh(true);
    } catch (err) {
      toast.error((err as Error).message);
    } finally {
      setBusyAction(null);
    }
  }

  async function handleRerun() {
    if (!run) return;
    setBusyAction("rerun");
    try {
      const next = await api.rerun(run.id);
      toast.success(t("Rerun queued for {target}", { target: next.target }));
      router.push(`/runs/detail?id=${encodeURIComponent(next.id)}`);
    } catch (err) {
      toast.error((err as Error).message);
    } finally {
      setBusyAction(null);
    }
  }

  const notFound = !runId || (detailSnap.error instanceof ApiError && detailSnap.error.status === 404);

  const roundsPct = run && run.max_rounds > 0 ? Math.min(100, Math.round((run.rounds / run.max_rounds) * 100)) : 0;
  const tokensPerRound = run ? Math.round(run.tokens_used / Math.max(1, run.rounds)) : 0;
  const hypVerified = depth?.counts.hypotheses_verified ?? 0;
  const hypTotal = depth?.counts.hypotheses_total ?? 0;
  const hypVerifiedPct = hypTotal > 0 ? Math.min(100, Math.round((hypVerified / hypTotal) * 100)) : 0;
  const elapsedSec = React.useMemo(() => {
    if (!run?.started_at) return 0;
    const start = Date.parse(run.started_at);
    const end = run.ended_at ? Date.parse(run.ended_at) : Date.now();
    if (!Number.isFinite(start) || !Number.isFinite(end)) return 0;
    return Math.max(0, Math.floor((end - start) / 1000));
  }, [run?.started_at, run?.ended_at]);
  const durationPct =
    run && run.max_duration_sec > 0 ? Math.min(100, Math.round((elapsedSec / run.max_duration_sec) * 100)) : 0;

  return (
    <div className="flex min-h-full min-w-0 flex-col">
      {/* Top sticky header (AppShell sets isFullBleed on /runs/detail) */}
      <header className="bg-background/80 sticky top-0 z-30 flex h-12 shrink-0 items-center justify-between gap-2 border-b px-3 backdrop-blur-md sm:px-4 lg:px-6">
        <div className="flex min-w-0 items-center gap-1.5">
          <SidebarTrigger className="-ml-1" />
          <Separator orientation="vertical" className="mx-1 data-[orientation=vertical]:h-4" />
          <Button asChild variant="ghost" size="sm" className="gap-1 px-2">
            <Link href="/runs">
              <ArrowLeftIcon className="size-3.5" aria-hidden="true" />
              <span>{t("Runs")}</span>
            </Link>
          </Button>
          {run && (
            <>
              <span className="text-muted-foreground hidden sm:inline">/</span>
              <span className="hidden max-w-[280px] truncate text-xs font-medium sm:inline" title={rawTitle}>
                {displayTitle}
              </span>
              <span className="text-muted-foreground hidden font-mono text-xs sm:inline">#{run.run_seq}</span>
            </>
          )}
        </div>
        <div className="flex shrink-0 items-center gap-1.5">
          <Button
            type="button"
            variant="ghost"
            size="icon-sm"
            aria-label={t("Refresh")}
            onClick={() => {
              void detailSnap.refresh(true);
              void depthSnap.refresh(true);
              void stream.refresh();
            }}
          >
            <RefreshCwIcon
              className={cn("size-3.5", (detailSnap.refreshing || depthSnap.refreshing) && "animate-spin")}
            />
          </Button>
        </div>
      </header>

      <div className="min-w-0 flex-1 overflow-x-hidden p-4 pb-[calc(4.5rem+env(safe-area-inset-bottom))] md:p-6 md:pb-6">
        {notFound && (
          <Empty className="bg-card mx-auto mt-8 max-w-lg border py-12">
            <EmptyHeader>
              <EmptyMedia variant="icon">
                <AlertTriangleIcon />
              </EmptyMedia>
              <EmptyTitle>{!runId ? t("No run selected") : t("Run not found")}</EmptyTitle>
              <EmptyDescription>
                {!runId
                  ? t("Select a run from the Runs list to inspect its live stream, findings, and report.")
                  : t("The requested run could not be found or has been deleted.")}
              </EmptyDescription>
            </EmptyHeader>
            <EmptyContent>
              <Button asChild>
                <Link href="/runs">
                  <ArrowLeftIcon className="size-4" />
                  {t("Back to runs")}
                </Link>
              </Button>
            </EmptyContent>
          </Empty>
        )}
        {!notFound && !run && (
          <div className="grid gap-4">
            <Skeleton className="h-28 rounded-xl" />
            <Skeleton className="h-10 w-80 rounded-lg" />
            <Skeleton className="h-72 rounded-xl" />
          </div>
        )}
        {!notFound && run && (
          <div className="grid min-w-0 grid-cols-1 gap-4 [&>*]:min-w-0">
            {/* Run header summary + actions */}
            <div className="flex flex-col gap-3 lg:flex-row lg:items-start lg:justify-between">
              <div className="min-w-0 space-y-2">
                <div className="flex min-w-0 flex-wrap items-center gap-2">
                  <StatusBadge
                    domain="task"
                    value={run.status}
                    dot
                    className={run.status === "running" ? "[&>span:first-child]:animate-pulse" : undefined}
                  />
                  <h1 className="min-w-0 truncate text-lg font-semibold tracking-tight sm:text-xl" title={rawTitle}>
                    {displayTitle}
                  </h1>
                  <Badge variant="outline" className="max-w-[240px] truncate font-mono text-xs" title={run.target}>
                    {run.target}
                  </Badge>
                  <Badge variant="outline" className="font-mono text-xs">
                    #{run.run_seq}
                  </Badge>
                </div>

                {(depth?.is_cve_focused ||
                  runOriginLabel ||
                  itemBadgeLabel ||
                  run.stop_reason ||
                  (run.status === "queued" && queue)) && (
                  <div className="flex flex-wrap items-center gap-1.5">
                    {depth?.is_cve_focused && (
                      <Badge
                        variant="outline"
                        className="border-violet-500/40 bg-violet-500/10 font-mono text-xs text-violet-700 dark:text-violet-300"
                      >
                        CVE
                      </Badge>
                    )}
                    {runOriginLabel && (
                      <Badge variant="outline" className="text-xs">
                        {runOriginLabel}
                      </Badge>
                    )}
                    {itemBadgeLabel && (
                      <Link href="/chat">
                        <Badge
                          variant="secondary"
                          className={cn(
                            "max-w-[260px] truncate text-xs hover:underline",
                            !hasItemNumber && "font-mono",
                          )}
                          title={
                            hasItemNumber && trimmedItemTitle
                              ? `${t("Item #{num}", { num: itemNumber })} · ${trimmedItemTitle}`
                              : undefined
                          }
                        >
                          {itemBadgeLabel}
                        </Badge>
                      </Link>
                    )}
                    {run.stop_reason && (
                      <Badge variant="secondary" className="text-xs" title={run.stop_reason}>
                        {stopReasonLabel(run.stop_reason)}
                      </Badge>
                    )}
                    {run.status === "queued" && queue && (
                      <Badge
                        variant="outline"
                        className="border-amber-500/35 bg-amber-500/10 font-mono text-[11px] text-amber-800 dark:text-amber-300"
                      >
                        {t("Queue: {running}/{max} running · {queued} queued", {
                          running: queue.running,
                          max: queue.max_concurrent > 0 ? queue.max_concurrent : "∞",
                          queued: queue.queued,
                        })}
                      </Badge>
                    )}
                    {run.status === "queued" &&
                      (depth?.queue_blocked_reason || (queue?.paused && queue.paused_reason)) && (
                        <Badge
                          variant="outline"
                          className="border-amber-500/40 bg-amber-500/10 text-[11px] text-amber-700 dark:text-amber-300"
                        >
                          {depth?.queue_blocked_reason || queue?.paused_reason}
                        </Badge>
                      )}
                  </div>
                )}
              </div>

              <div className="flex shrink-0 flex-wrap items-center gap-1.5">
                {isActive && (
                  <Button
                    type="button"
                    size="sm"
                    variant="destructive"
                    disabled={busyAction !== null}
                    onClick={() => void handleStop()}
                  >
                    <SquareIcon className="size-3.5" />
                    {t("Stop")}
                  </Button>
                )}
                {!isActive && (
                  <Button
                    type="button"
                    size="sm"
                    variant="outline"
                    disabled={busyAction !== null}
                    onClick={() => void handleRerun()}
                  >
                    <RotateCcwIcon className="size-3.5" />
                    {t("Rerun")}
                  </Button>
                )}
                {isActive && (
                  <Button type="button" size="sm" variant="default" onClick={() => setSteerOpen(true)}>
                    <CompassIcon className="size-3.5" />
                    {t("Steer run")}
                  </Button>
                )}
                <DropdownMenu>
                  <DropdownMenuTrigger asChild>
                    <Button type="button" size="sm" variant="outline">
                      <MoreHorizontalIcon className="size-3.5" aria-hidden="true" />
                      {t("More actions")}
                    </Button>
                  </DropdownMenuTrigger>
                  <DropdownMenuContent align="end" className="w-44">
                    {run.status === "running" && run.max_duration_sec > 0 && (
                      <DropdownMenuItem onSelect={() => setExtendOpen(true)}>
                        <ClockIcon className="size-3.5" />
                        {t("Extend")}
                      </DropdownMenuItem>
                    )}
                    {isActive && (
                      <DropdownMenuItem onSelect={() => setScopeOpen(true)}>
                        <GlobeIcon className="size-3.5" />
                        {t("Add scope")}
                      </DropdownMenuItem>
                    )}
                    <DropdownMenuItem onSelect={() => setDenyOpen(true)}>
                      <ShieldBanIcon className="size-3.5" />
                      {t("Deny rules")}
                    </DropdownMenuItem>
                    <DropdownMenuItem onSelect={() => setModelOpen(true)}>
                      <CpuIcon className="size-3.5" />
                      {t("Model chain")}
                    </DropdownMenuItem>
                  </DropdownMenuContent>
                </DropdownMenu>
              </div>
            </div>

            {run.error &&
              (isGracefulStop(run.status, run.stop_reason) ? (
                <Alert className="border-amber-500/35 bg-amber-500/10 text-amber-900 dark:text-amber-200">
                  <AlertTriangleIcon className="text-amber-600 dark:text-amber-400" />
                  <AlertTitle>{t("Stop note")}</AlertTitle>
                  <AlertDescription className="text-xs">{run.error}</AlertDescription>
                </Alert>
              ) : (
                <Alert variant="destructive">
                  <AlertTriangleIcon />
                  <AlertTitle>{t("Run error")}</AlertTitle>
                  <AlertDescription className="font-mono text-xs">{run.error}</AlertDescription>
                </Alert>
              ))}

            {detailSnap.error && (
              <Alert variant="destructive">
                <AlertDescription>{detailSnap.error.message}</AlertDescription>
              </Alert>
            )}

            {/* Structured task brief */}
            <BriefCard brief={brief} objective={run.objective} target={run.target} />

            {/* Progress cards */}
            <div className="grid gap-3 sm:grid-cols-3">
              <Card size="sm">
                <CardContent className="grid gap-1.5">
                  <div className="flex items-center justify-between text-xs">
                    <span className="text-muted-foreground">{t("Rounds")}</span>
                    <span className="font-mono font-medium">
                      {run.rounds} / {run.max_rounds > 0 ? run.max_rounds : "∞"}
                    </span>
                  </div>
                  {run.max_rounds > 0 ? (
                    <Progress value={roundsPct} className="h-1.5" />
                  ) : (
                    <span className="text-muted-foreground text-[11px]">{t("Unlimited")}</span>
                  )}
                </CardContent>
              </Card>
              <Card size="sm">
                <CardContent className="grid gap-1.5">
                  <div className="flex items-center justify-between gap-2 text-xs">
                    <span className="text-muted-foreground">{t("Tokens")}</span>
                    <span className="font-mono font-medium tabular-nums">
                      {formatTokens(run.tokens_used)}
                      <span className="text-muted-foreground ml-1.5 text-[11px] font-normal">
                        ({t("{avg}/round", { avg: formatTokens(tokensPerRound) })})
                      </span>
                    </span>
                  </div>
                  <div className="flex items-center justify-between gap-2 text-[11px]">
                    <span className="text-muted-foreground">{t("Hypothesis verification")}</span>
                    <span className="text-muted-foreground font-mono tabular-nums">
                      {hypVerified} / {hypTotal}
                    </span>
                  </div>
                  <Progress value={hypVerifiedPct} className="h-1.5" />
                </CardContent>
              </Card>
              <Card size="sm">
                <CardContent className="grid gap-1.5">
                  <div className="flex items-center justify-between text-xs">
                    <span className="text-muted-foreground">{t("Duration")}</span>
                    <span className="font-mono font-medium">
                      {formatRunElapsed(run.started_at, run.ended_at)}
                      {" / "}
                      {run.max_duration_sec > 0 ? formatDurationMs(run.max_duration_sec * 1000) : "∞"}
                    </span>
                  </div>
                  {run.max_duration_sec > 0 ? (
                    <Progress value={durationPct} className="h-1.5" />
                  ) : (
                    <span className="text-muted-foreground text-[11px]">{t("Unlimited")}</span>
                  )}
                </CardContent>
              </Card>
            </div>

            {depth?.stagnation && (run.status === "running" || depth.stagnation.exit_reason) && (
              <div
                className={cn(
                  "flex flex-wrap items-center justify-between gap-2 rounded-lg border px-3.5 py-2 text-xs",
                  depth.stagnation.idle_minutes >= 30 ||
                    depth.stagnation.consec_timeouts >= 3 ||
                    depth.stagnation.consec_backend_errors >= 3 ||
                    depth.stagnation.exit_reason
                    ? "border-amber-500/40 bg-amber-500/10 text-amber-900 dark:text-amber-200"
                    : "bg-muted/30 text-muted-foreground",
                )}
              >
                <div className="flex flex-wrap items-center gap-2">
                  <span className="text-foreground font-medium">{t("Watchdog")}</span>
                  <span className="font-mono">
                    {t("{min}m since progress", { min: Math.round(depth.stagnation.idle_minutes) })}
                  </span>
                  {depth.stagnation.last_progress_at && (
                    <span>({formatRelativeTime(depth.stagnation.last_progress_at)})</span>
                  )}
                  <span aria-hidden="true">·</span>
                  <span className="font-mono">
                    {t("{count} signals", { count: depth.stagnation.progress_signals })}
                  </span>
                </div>
                <div className="flex flex-wrap items-center gap-2 font-mono text-[11px]">
                  {depth.stagnation.consec_timeouts > 0 && (
                    <Badge
                      variant="outline"
                      className={cn(
                        "font-mono text-[10px]",
                        depth.stagnation.consec_timeouts >= 3 &&
                          "border-amber-500/50 bg-amber-500/15 text-amber-800 dark:text-amber-300",
                      )}
                    >
                      {t("Timeouts: {count}", { count: depth.stagnation.consec_timeouts })}
                    </Badge>
                  )}
                  {depth.stagnation.consec_backend_errors > 0 && (
                    <Badge
                      variant="outline"
                      className={cn(
                        "font-mono text-[10px]",
                        depth.stagnation.consec_backend_errors >= 3 &&
                          "border-amber-500/50 bg-amber-500/15 text-amber-800 dark:text-amber-300",
                      )}
                    >
                      {t("Backend errors: {count}", { count: depth.stagnation.consec_backend_errors })}
                    </Badge>
                  )}
                  {depth.stagnation.exit_reason && (
                    <Badge variant="secondary" className="text-[10px]">
                      {stopReasonLabel(depth.stagnation.exit_reason)}
                    </Badge>
                  )}
                </div>
              </div>
            )}

            {/* 7 Tabs */}
            <Tabs value={tab} onValueChange={setTab} className="min-w-0 gap-4">
              <div className="max-w-full min-w-0 overflow-x-auto pb-1">
                <TabsList className="w-max sm:w-fit">
                  <TabsTrigger value="overview">{t("Overview")}</TabsTrigger>
                  <TabsTrigger value="depth">
                    {t("Depth")}
                    {depth && (
                      <Badge variant="secondary" className="ml-1.5 font-mono text-[10px]">
                        {depth.counts.hypotheses_total}
                      </Badge>
                    )}
                  </TabsTrigger>
                  <TabsTrigger value="stream">
                    {t("Live stream")}
                    <Badge variant="secondary" className="ml-1.5 font-mono text-[10px]">
                      {stream.events.length}
                    </Badge>
                  </TabsTrigger>
                  <TabsTrigger value="loot">
                    {t("Loot")}
                    <Badge variant="secondary" className="ml-1.5 font-mono text-[10px]">
                      {verified.length + excluded.length}
                    </Badge>
                  </TabsTrigger>
                  <TabsTrigger value="files">{t("Files")}</TabsTrigger>
                  <TabsTrigger value="egress">{t("Network (Egress)")}</TabsTrigger>
                  <TabsTrigger value="usage">{t("Usage")}</TabsTrigger>
                  <TabsTrigger value="report">{t("Report")}</TabsTrigger>
                </TabsList>
              </div>

              <TabsContent value="overview">
                <OverviewTab
                  run={run}
                  brief={brief}
                  depth={depth}
                  verified={verified}
                  excluded={excluded}
                  profiles={profiles}
                  onOpenLoot={() => setTab("loot")}
                  onOpenDepth={() => setTab("depth")}
                />
              </TabsContent>

              <TabsContent value="depth">
                <DepthTab
                  run={run}
                  depth={depth}
                  loading={depthSnap.refreshing && !depth}
                  onOpenLoot={() => setTab("loot")}
                />
              </TabsContent>

              <TabsContent value="stream">
                <LiveStreamTab
                  events={stream.events}
                  depth={depth}
                  mode={stream.mode}
                  loading={stream.loading}
                  error={stream.error}
                  onRefresh={() => void stream.refresh()}
                />
              </TabsContent>

              <TabsContent value="loot">
                <LootTab verified={verified} excluded={excluded} onUpdated={() => void detailSnap.refresh(true)} />
              </TabsContent>

              <TabsContent value="files">
                <FilesTab runId={run.id} />
              </TabsContent>

              <TabsContent value="egress">
                <EgressTab runId={run.id} />
              </TabsContent>

              <TabsContent value="usage">
                <UsageTab runId={run.id} />
              </TabsContent>

              <TabsContent value="report">
                <ReportTab runId={run.id} target={run.target} />
              </TabsContent>
            </Tabs>

            <ExtendRunDialog
              run={run}
              open={extendOpen}
              onOpenChange={setExtendOpen}
              onUpdated={() => void detailSnap.refresh(true)}
            />
            <AddScopeDialog
              run={run}
              open={scopeOpen}
              onOpenChange={setScopeOpen}
              onUpdated={() => void detailSnap.refresh(true)}
            />
            <DenyRulesDialog
              run={run}
              userDenyRules={userDenyRules}
              open={denyOpen}
              onOpenChange={setDenyOpen}
              onUpdated={() => void detailSnap.refresh(true)}
            />
            <ModelChainDialog
              run={run}
              profiles={profiles}
              open={modelOpen}
              onOpenChange={setModelOpen}
              onUpdated={() => void detailSnap.refresh(true)}
            />
            <SteerRunDialog
              run={run}
              open={steerOpen}
              onOpenChange={setSteerOpen}
              onSent={() => void stream.refresh()}
            />
          </div>
        )}
      </div>
    </div>
  );
}
