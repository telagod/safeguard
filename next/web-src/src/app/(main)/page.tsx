"use client";

import * as React from "react";

import Link from "next/link";

import {
  AlertTriangleIcon,
  ArrowRightIcon,
  ArrowUpRightIcon,
  BotIcon,
  ClockIcon,
  CoinsIcon,
  InfoIcon,
  LayersIcon,
  MessageSquareIcon,
  PlayCircleIcon,
  PlusIcon,
  RefreshCwIcon,
  ShieldCheckIcon,
} from "lucide-react";

import { botRoleBadgeClass, botRoleIcon, botRoleLabel } from "@/components/chat/bot-meta";
import { ActivityFeed } from "@/components/home/activity-feed";
import { PageHeader } from "@/components/shell/app-shell";
import { useWorkspace } from "@/components/shell/workspace-provider";
import { StatusBadge } from "@/components/status-badge";
import { Alert, AlertDescription, AlertTitle } from "@/components/ui/alert";
import { Badge } from "@/components/ui/badge";
import { Button } from "@/components/ui/button";
import { Card, CardAction, CardContent, CardDescription, CardHeader, CardTitle } from "@/components/ui/card";
import { Empty, EmptyContent, EmptyDescription, EmptyHeader, EmptyMedia, EmptyTitle } from "@/components/ui/empty";
import { Separator } from "@/components/ui/separator";
import { Skeleton } from "@/components/ui/skeleton";
import { Table, TableBody, TableCell, TableHead, TableHeader, TableRow } from "@/components/ui/table";
import { useSnapshot } from "@/hooks/use-snapshot";
import { t } from "@/i18n";
import { api } from "@/lib/api";
import { formatTokens } from "@/lib/format";
import { formatRelativeTime } from "@/lib/time";
import type { BotInfo } from "@/lib/types";
import { cn } from "@/lib/utils";

function botStatusLabel(bot: BotInfo, thinking: boolean): string {
  if (!bot.enabled) return t("Paused");
  if (thinking) return t("Bot thinking");
  return t("{count} active runs", { count: bot.active_runs });
}

function KpiCard({
  label,
  value,
  hint,
  icon: Icon,
  accentClass,
}: {
  label: string;
  value: React.ReactNode;
  hint?: string;
  icon: React.ComponentType<{ className?: string }>;
  accentClass?: string;
}) {
  return (
    <Card size="sm" className="gap-2 py-4 shadow-none">
      <CardContent className="px-4">
        <div className="flex items-center justify-between gap-2">
          <p className="text-muted-foreground text-xs font-medium">{label}</p>
          <span
            className={cn(
              "text-muted-foreground/80 flex size-7 items-center justify-center rounded-md border",
              accentClass,
            )}
          >
            <Icon className="size-3.5" />
          </span>
        </div>
        <p className="mt-1 text-2xl font-semibold tracking-tight tabular-nums">{value}</p>
        {hint && <p className="text-muted-foreground mt-0.5 truncate text-[11px]">{hint}</p>}
      </CardContent>
    </Card>
  );
}

export default function OverviewPage() {
  const { openNewRun, approvals, approvalsCount, openItem } = useWorkspace();

  const runsSnap = useSnapshot(
    "home:runs",
    async (signal) => {
      const [runsRes, queue] = await Promise.all([api.runs(signal), api.systemQueue(signal).catch(() => undefined)]);
      return { items: runsRes.items ?? [], queue };
    },
    8_000,
  );

  const statsSnap = useSnapshot("home:run-stats", (signal) => api.runStats(signal), 15_000);

  const metaSnap = useSnapshot(
    "home:meta",
    async (signal) => {
      const [health, botsRes, settingsRes] = await Promise.all([
        api.health(signal).catch(() => undefined),
        api.bots(signal).catch(() => undefined),
        api.settings(signal).catch(() => undefined),
      ]);
      return {
        health,
        bots: botsRes?.items ?? ([] as BotInfo[]),
        autonomyMode: settingsRes?.settings.agents?.autonomy_mode ?? "full_auto",
      };
    },
    15_000,
  );

  const runs = runsSnap.value?.items ?? [];
  const queue = runsSnap.value?.queue;
  const health = metaSnap.value?.health;
  const bots = metaSnap.value?.bots ?? [];
  const stats = statsSnap.value;

  const runningCount = stats ? (stats.by_status.running ?? 0) : runs.filter((r) => r.status === "running").length;
  const queuedCount = queue?.queued ?? (stats ? (stats.by_status.queued ?? 0) : 0);
  const totalRuns = stats ? stats.total : runs.length;
  const verifiedCount = stats ? stats.verified_loot : runs.reduce((sum, r) => sum + (r.verified_count || 0), 0);
  const tokensUsed = stats ? stats.tokens_used : runs.reduce((sum, r) => sum + (r.tokens_used || 0), 0);

  const recentRuns = React.useMemo(
    () => [...runs].sort((a, b) => Date.parse(b.created_at) - Date.parse(a.created_at)).slice(0, 7),
    [runs],
  );

  const runnerUnavailable =
    Boolean(health?.runner_error) || (health?.runner !== undefined && health.runner.ok === false);

  return (
    <div className="grid gap-5">
      <PageHeader
        title={t("Overview")}
        description={t("Live status across Bots, task runs, verified findings, and pending approvals.")}
        actions={
          <>
            <Button
              type="button"
              variant="outline"
              size="sm"
              onClick={() => {
                void runsSnap.refresh(true);
                void statsSnap.refresh(true);
                void metaSnap.refresh(true);
              }}
              disabled={runsSnap.refreshing}
            >
              <RefreshCwIcon className={cn(runsSnap.refreshing && "animate-spin")} />
              {t("Refresh")}
            </Button>
            <Button asChild variant="outline" size="sm">
              <Link prefetch={false} href="/chat">
                <MessageSquareIcon />
                {t("Chat")}
              </Link>
            </Button>
            <Button type="button" size="sm" onClick={openNewRun}>
              <PlusIcon />
              {t("New run")}
            </Button>
          </>
        }
      />

      {/* Operational alerts */}
      {runnerUnavailable && (
        <Alert variant="destructive">
          <AlertTriangleIcon />
          <AlertTitle>{t("Runner unavailable")}</AlertTitle>
          <AlertDescription>{health?.runner_error || t("Sandbox runner reported unhealthy status.")}</AlertDescription>
        </Alert>
      )}

      {queue?.paused && (
        <Alert>
          <AlertTriangleIcon className="text-amber-500" />
          <AlertTitle>{t("Scheduler paused")}</AlertTitle>
          <AlertDescription>{queue.paused_reason || t("New queued runs are temporarily paused.")}</AlertDescription>
        </Alert>
      )}

      {!queue?.paused && queuedCount > 0 && (
        <Alert>
          <InfoIcon className="text-blue-500" />
          <AlertDescription>
            {t("{queued} runs waiting in queue (max concurrent {max}).", {
              queued: queuedCount,
              max: queue?.max_concurrent ?? 3,
            })}
          </AlertDescription>
        </Alert>
      )}

      {approvalsCount > 0 && (
        <Card className="border-amber-500/40 bg-amber-500/[0.06] shadow-none">
          <CardHeader className="pb-3">
            <div className="flex flex-wrap items-center justify-between gap-2">
              <div className="flex items-center gap-2">
                <ShieldCheckIcon className="size-4 text-amber-500" />
                <CardTitle className="text-base">{t("Pending approvals")}</CardTitle>
                <Badge className="bg-amber-500 text-white hover:bg-amber-500">{approvalsCount}</Badge>
              </div>
              <Button asChild variant="ghost" size="sm" className="h-7 text-xs">
                <Link prefetch={false} href="/chat?items=approvals">
                  {t("Open approvals in Chat")}
                  <ArrowUpRightIcon />
                </Link>
              </Button>
            </div>
            <CardDescription>
              {t("Over-threshold actions and Bot proposals waiting for your decision.")}
            </CardDescription>
          </CardHeader>
          <CardContent className="flex flex-wrap gap-2">
            {approvals.slice(0, 4).map((item) => (
              <button
                key={item.id}
                type="button"
                onClick={() => openItem(item)}
                className="bg-background hover:bg-muted/70 flex max-w-full items-center gap-2 rounded-md border px-3 py-2 text-left text-xs transition-colors"
              >
                <span className="text-muted-foreground font-mono">#{item.number}</span>
                <span className="truncate font-medium">{item.title}</span>
                <ArrowRightIcon className="text-muted-foreground size-3 shrink-0" />
              </button>
            ))}
            {approvals.length > 4 && (
              <Button asChild variant="ghost" size="sm" className="h-9 text-xs">
                <Link prefetch={false} href="/chat?items=approvals">
                  {t("+{count} more", { count: approvals.length - 4 })}
                </Link>
              </Button>
            )}
          </CardContent>
        </Card>
      )}

      {/* KPI strip — global totals from /runs/stats (not capped to latest 200) */}
      <div className="grid grid-cols-2 gap-3 md:grid-cols-3 xl:grid-cols-5">
        <KpiCard
          label={t("Running")}
          value={statsSnap.value || runsSnap.value ? runningCount : "—"}
          hint={t("Active task runs")}
          icon={PlayCircleIcon}
          accentClass="border-blue-500/20 bg-blue-500/5 text-blue-500"
        />
        <KpiCard
          label={t("Queued")}
          value={statsSnap.value || runsSnap.value ? queuedCount : "—"}
          hint={t("Waiting for runner")}
          icon={ClockIcon}
          accentClass="border-amber-500/20 bg-amber-500/5 text-amber-500"
        />
        <KpiCard
          label={t("Total runs")}
          value={statsSnap.value || runsSnap.value ? totalRuns : "—"}
          hint={t("All recorded runs")}
          icon={LayersIcon}
        />
        <KpiCard
          label={t("Verified findings")}
          value={statsSnap.value || runsSnap.value ? verifiedCount : "—"}
          hint={t("Verified across all runs")}
          icon={ShieldCheckIcon}
          accentClass="border-emerald-500/20 bg-emerald-500/5 text-emerald-500"
        />
        <KpiCard
          label={t("Tokens used")}
          value={statsSnap.value || runsSnap.value ? formatTokens(tokensUsed) : "—"}
          hint={t("Cumulative LLM tokens")}
          icon={CoinsIcon}
        />
      </div>

      {/* Main 2-column dashboard */}
      <div className="grid gap-5 xl:grid-cols-[minmax(0,1.75fr)_minmax(320px,1fr)]">
        <div className="grid content-start gap-5">
          <Card className="shadow-none">
            <CardHeader>
              <CardTitle className="text-base">{t("Recent runs")}</CardTitle>
              <CardDescription>{t("Latest active and completed runs across all targets.")}</CardDescription>
              <CardAction>
                <Button asChild variant="ghost" size="sm" className="h-7 text-xs">
                  <Link prefetch={false} href="/runs">
                    {t("View all")}
                    <ArrowRightIcon />
                  </Link>
                </Button>
              </CardAction>
            </CardHeader>
            <CardContent className="px-0 pb-0">
              {!runsSnap.value && runsSnap.refreshing ? (
                <div className="space-y-2 px-6 pb-6">
                  <Skeleton className="h-11 w-full" />
                  <Skeleton className="h-11 w-full" />
                  <Skeleton className="h-11 w-full" />
                </div>
              ) : recentRuns.length === 0 ? (
                <div className="px-6 pb-6">
                  <Empty className="border py-10">
                    <EmptyHeader>
                      <EmptyMedia variant="icon">
                        <PlayCircleIcon />
                      </EmptyMedia>
                      <EmptyTitle>{t("No runs yet")}</EmptyTitle>
                      <EmptyDescription>{t("Launch a task or ask a Bot in Chat to get started.")}</EmptyDescription>
                    </EmptyHeader>
                    <EmptyContent>
                      <Button type="button" size="sm" onClick={openNewRun}>
                        <PlusIcon />
                        {t("New run")}
                      </Button>
                    </EmptyContent>
                  </Empty>
                </div>
              ) : (
                <div className="overflow-x-auto">
                  <Table>
                    <TableHeader>
                      <TableRow className="bg-muted/30 hover:bg-muted/30">
                        <TableHead className="pl-6">{t("Run")}</TableHead>
                        <TableHead>{t("Status")}</TableHead>
                        <TableHead className="hidden md:table-cell">{t("Origin")}</TableHead>
                        <TableHead className="text-right">{t("Verified")}</TableHead>
                        <TableHead className="hidden sm:table-cell text-right">{t("Tokens")}</TableHead>
                        <TableHead className="pr-6 text-right">{t("Created")}</TableHead>
                      </TableRow>
                    </TableHeader>
                    <TableBody>
                      {recentRuns.map((run) => (
                        <TableRow key={run.id}>
                          <TableCell className="pl-6">
                            <Link
                              prefetch={false}
                              href={`/runs/detail?id=${encodeURIComponent(run.id)}`}
                              className="hover:text-primary block max-w-56 truncate font-mono text-xs font-medium hover:underline sm:max-w-72 sm:text-sm"
                            >
                              {run.target}
                            </Link>
                            <span className="text-muted-foreground font-mono text-[11px]">#{run.run_seq}</span>
                          </TableCell>
                          <TableCell>
                            <StatusBadge
                              domain="task"
                              value={run.status}
                              dot
                              className={run.status === "running" ? "[&>span:first-child]:animate-pulse" : undefined}
                            />
                          </TableCell>
                          <TableCell className="hidden md:table-cell">
                            <span className="text-muted-foreground text-xs">
                              {run.origin === "operator" ? t("Owner") : t("Bot")}
                            </span>
                          </TableCell>
                          <TableCell className="text-right font-mono text-xs tabular-nums">
                            {run.verified_count > 0 ? (
                              <span className="text-emerald-600 font-semibold dark:text-emerald-400">
                                {run.verified_count}
                              </span>
                            ) : (
                              <span className="text-muted-foreground">0</span>
                            )}
                          </TableCell>
                          <TableCell className="hidden sm:table-cell text-right font-mono text-xs tabular-nums">
                            {formatTokens(run.tokens_used || 0)}
                          </TableCell>
                          <TableCell className="text-muted-foreground pr-6 text-right text-xs">
                            {formatRelativeTime(run.created_at)}
                          </TableCell>
                        </TableRow>
                      ))}
                    </TableBody>
                  </Table>
                </div>
              )}
            </CardContent>
          </Card>

          <ActivityFeed />
        </div>

        {/* Right rail: autonomy + Bots */}
        <div className="grid content-start gap-5">
          <Card className="shadow-none" size="sm">
            <CardHeader className="pb-3">
              <CardTitle className="text-sm font-medium">{t("Autonomy")}</CardTitle>
              <CardAction>
                <Badge variant={metaSnap.value?.autonomyMode === "full_auto" ? "default" : "secondary"}>
                  {metaSnap.value?.autonomyMode === "full_auto" ? t("Full auto") : t("Supervised")}
                </Badge>
              </CardAction>
            </CardHeader>
            <CardContent className="text-muted-foreground space-y-2 text-xs">
              <div className="flex items-center justify-between">
                <span>{t("Bots online")}</span>
                <span className="text-foreground font-medium tabular-nums">
                  {bots.filter((b) => b.enabled).length} / {bots.length}
                </span>
              </div>
              <Separator />
              <p className="leading-relaxed">
                {metaSnap.value?.autonomyMode === "full_auto"
                  ? t("Bots launch and coordinate tasks immediately; actions stream live.")
                  : t("High-risk actions pause for your approval before executing.")}
              </p>
              <div className="pt-1">
                <Button asChild variant="outline" size="sm" className="w-full">
                  <Link prefetch={false} href="/settings?tab=agents">
                    {t("Bots & Scheduling")}
                    <ArrowUpRightIcon />
                  </Link>
                </Button>
              </div>
            </CardContent>
          </Card>

          <Card className="shadow-none">
            <CardHeader>
              <CardTitle className="flex items-center gap-2 text-base">
                <BotIcon className="size-4" />
                {t("Bots")}
                <Badge variant="secondary" className="font-mono text-[10px]">
                  {bots.length}
                </Badge>
              </CardTitle>
              <CardAction>
                <Button asChild variant="ghost" size="sm" className="h-7 text-xs">
                  <Link prefetch={false} href="/chat">
                    {t("Open chat")}
                    <ArrowRightIcon />
                  </Link>
                </Button>
              </CardAction>
            </CardHeader>
            <CardContent>
              {bots.length === 0 ? (
                <p className="text-muted-foreground py-6 text-center text-xs">{t("No Bots configured yet.")}</p>
              ) : (
                <div className="space-y-1.5">
                  {bots.slice(0, 8).map((bot) => {
                    const RoleIcon = botRoleIcon(bot.role_template);
                    const thinking = bot.enabled && bot.state === "thinking";
                    return (
                      <Link
                        key={bot.id}
                        prefetch={false}
                        href={`/chat?bot=${encodeURIComponent(bot.id)}`}
                        className="hover:bg-muted/50 flex items-center gap-3 rounded-lg border border-transparent px-2.5 py-2 transition-colors hover:border-border"
                      >
                        <span className="bg-muted flex size-8 shrink-0 items-center justify-center rounded-md">
                          <RoleIcon className="size-4" />
                        </span>
                        <div className="min-w-0 flex-1">
                          <div className="flex items-center gap-1.5">
                            <span className="truncate text-xs font-medium">{bot.title}</span>
                            {bot.needs_you_items > 0 && (
                              <span
                                className="size-2 shrink-0 rounded-full bg-amber-500"
                                title={t("Pending approvals")}
                              />
                            )}
                          </div>
                          <p className="text-muted-foreground truncate text-[11px]">{botStatusLabel(bot, thinking)}</p>
                        </div>
                        <Badge
                          variant="outline"
                          className={cn("shrink-0 text-[10px]", botRoleBadgeClass(bot.role_template))}
                        >
                          {botRoleLabel(bot.role_template)}
                        </Badge>
                      </Link>
                    );
                  })}
                </div>
              )}
            </CardContent>
          </Card>
        </div>
      </div>
    </div>
  );
}
