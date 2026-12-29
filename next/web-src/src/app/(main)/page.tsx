"use client";

import * as React from "react";

import Link from "next/link";

import {
  AlertTriangleIcon,
  ArrowRightIcon,
  ClockIcon,
  CoinsIcon,
  InfoIcon,
  LayersIcon,
  PlayCircleIcon,
  ShieldCheckIcon,
} from "lucide-react";

import { ActivityFeed } from "@/components/home/activity-feed";
import { AutonomyStatus } from "@/components/home/autonomy-status";
import { RunLaunchCard } from "@/components/home/run-launch-card";
import { PageHeader } from "@/components/shell/app-shell";
import { StatusBadge } from "@/components/status-badge";
import { Alert, AlertDescription, AlertTitle } from "@/components/ui/alert";
import { Badge } from "@/components/ui/badge";
import { Button } from "@/components/ui/button";
import { Card, CardAction, CardContent, CardDescription, CardHeader, CardTitle } from "@/components/ui/card";
import { Empty, EmptyDescription, EmptyHeader, EmptyMedia, EmptyTitle } from "@/components/ui/empty";
import { Skeleton } from "@/components/ui/skeleton";
import { useSnapshot } from "@/hooks/use-snapshot";
import { t } from "@/i18n";
import { api } from "@/lib/api";
import { formatShortDateTime, formatTokens } from "@/lib/format";
import { formatRelativeTime } from "@/lib/time";

export default function HomePage() {
  const runsSnap = useSnapshot(
    "home:runs",
    async (signal) => {
      const [runsRes, queue] = await Promise.all([api.runs(signal), api.systemQueue(signal).catch(() => undefined)]);
      return { items: runsRes.items ?? [], queue };
    },
    5_000,
  );

  const metaSnap = useSnapshot(
    "home:meta",
    async (signal) => {
      const [health, profilesRes, settingsRes, botsRes] = await Promise.all([
        api.health(signal).catch(() => undefined),
        api.llmProfiles(signal).catch(() => ({ profiles: [], items: [] })),
        api.settings(signal).catch(() => undefined),
        api.bots(signal).catch(() => undefined),
      ]);
      return {
        health,
        profiles: profilesRes.profiles ?? profilesRes.items ?? [],
        defaults: settingsRes?.settings.defaults,
        autonomyMode: settingsRes?.settings.agents?.autonomy_mode ?? "full_auto",
        bots: botsRes?.items ?? [],
      };
    },
    10_000,
  );

  const runs = runsSnap.value?.items ?? [];
  const queue = runsSnap.value?.queue;
  const health = metaSnap.value?.health;

  const stats = React.useMemo(() => {
    let running = 0;
    let queued = 0;
    let verified = 0;
    let tokens = 0;
    for (const r of runs) {
      if (r.status === "running") running++;
      else if (r.status === "queued") queued++;
      verified += r.verified_count || 0;
      tokens += r.tokens_used || 0;
    }
    return { running, queued, total: runs.length, verified, tokens };
  }, [runs]);

  const recentRuns = React.useMemo(() => {
    return [...runs].sort((a, b) => Date.parse(b.created_at) - Date.parse(a.created_at)).slice(0, 6);
  }, [runs]);

  const runnerUnavailable =
    Boolean(health?.runner_error) || (health?.runner !== undefined && health.runner.ok === false);
  const queuedCount = queue?.queued ?? stats.queued;

  return (
    <div className="grid gap-5">
      <PageHeader
        title={t("New run")}
        description={t(
          "Enter a target and objective to run automated reconnaissance, verification, and loot collection.",
        )}
      />

      {/* Health & queue alerts */}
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

      {runsSnap.error && (
        <Alert variant="destructive">
          <AlertDescription>{runsSnap.error.message}</AlertDescription>
        </Alert>
      )}

      {/* Main launch form */}
      <RunLaunchCard
        profiles={metaSnap.value?.profiles ?? []}
        defaults={metaSnap.value?.defaults}
        onCreated={() => void runsSnap.refresh(true)}
      />

      {/* Stats strip */}
      <div className="grid grid-cols-2 gap-3 lg:grid-cols-5">
        <Card size="sm">
          <CardContent className="flex items-center justify-between gap-2">
            <div>
              <p className="text-muted-foreground text-xs">{t("Running")}</p>
              <p className="mt-1 text-2xl font-semibold tabular-nums">{stats.running}</p>
            </div>
            <PlayCircleIcon className="size-4 text-blue-500" aria-hidden="true" />
          </CardContent>
        </Card>
        <Card size="sm">
          <CardContent className="flex items-center justify-between gap-2">
            <div>
              <p className="text-muted-foreground text-xs">{t("Queued")}</p>
              <p className="mt-1 text-2xl font-semibold tabular-nums">{stats.queued}</p>
            </div>
            <ClockIcon className="size-4 text-amber-500" aria-hidden="true" />
          </CardContent>
        </Card>
        <Card size="sm">
          <CardContent className="flex items-center justify-between gap-2">
            <div>
              <p className="text-muted-foreground text-xs">{t("Total runs")}</p>
              <p className="mt-1 text-2xl font-semibold tabular-nums">{stats.total}</p>
            </div>
            <LayersIcon className="text-muted-foreground size-4" aria-hidden="true" />
          </CardContent>
        </Card>
        <Card size="sm">
          <CardContent className="flex items-center justify-between gap-2">
            <div>
              <p className="text-muted-foreground text-xs">{t("Verified findings")}</p>
              <p className="mt-1 text-2xl font-semibold tabular-nums">{stats.verified}</p>
            </div>
            <ShieldCheckIcon className="size-4 text-emerald-500" aria-hidden="true" />
          </CardContent>
        </Card>
        <Card size="sm" className="col-span-2 lg:col-span-1">
          <CardContent className="flex items-center justify-between gap-2">
            <div>
              <p className="text-muted-foreground text-xs">{t("Tokens used")}</p>
              <p className="mt-1 text-2xl font-semibold tabular-nums">{formatTokens(stats.tokens)}</p>
            </div>
            <CoinsIcon className="text-muted-foreground size-4" aria-hidden="true" />
          </CardContent>
        </Card>
      </div>

      {/* Autonomy mode status + real-time activity feed */}
      <AutonomyStatus mode={metaSnap.value?.autonomyMode} bots={metaSnap.value?.bots ?? []} />
      <ActivityFeed />

      {/* Active & Recent runs */}
      <Card>
        <CardHeader>
          <CardTitle>{t("Recent runs")}</CardTitle>
          <CardDescription>{t("Latest active and completed runs across all targets.")}</CardDescription>
          <CardAction>
            <Button asChild variant="outline" size="sm">
              <Link prefetch={false} href="/runs">
                {t("View all")}
                <ArrowRightIcon className="size-3.5" aria-hidden="true" />
              </Link>
            </Button>
          </CardAction>
        </CardHeader>
        <CardContent>
          {!runsSnap.value && runsSnap.refreshing && (
            <div className="grid gap-2.5">
              <Skeleton className="h-14 w-full rounded-lg" />
              <Skeleton className="h-14 w-full rounded-lg" />
              <Skeleton className="h-14 w-full rounded-lg" />
            </div>
          )}
          {Boolean(runsSnap.value || !runsSnap.refreshing) && recentRuns.length === 0 && (
            <Empty className="border py-10">
              <EmptyHeader>
                <EmptyMedia variant="icon">
                  <PlayCircleIcon />
                </EmptyMedia>
                <EmptyTitle>{t("No runs yet")}</EmptyTitle>
                <EmptyDescription>{t("Enter a target above to start your first automated run.")}</EmptyDescription>
              </EmptyHeader>
            </Empty>
          )}
          {recentRuns.length > 0 && (
            <div className="divide-y rounded-lg border">
              {recentRuns.map((run) => (
                <Link
                  key={run.id}
                  prefetch={false}
                  href={`/runs/detail?id=${encodeURIComponent(run.id)}`}
                  className="hover:bg-muted/40 focus-visible:outline-ring flex flex-col gap-2 px-3.5 py-3 transition-colors focus-visible:outline-2 sm:flex-row sm:items-center sm:justify-between"
                >
                  <div className="min-w-0 flex-1 space-y-1">
                    <div className="flex flex-wrap items-center gap-2">
                      <StatusBadge
                        domain="task"
                        value={run.status}
                        dot
                        className={run.status === "running" ? "[&>span:first-child]:animate-pulse" : undefined}
                      />
                      <span className="truncate font-mono text-sm font-medium">{run.target}</span>
                      <span className="text-muted-foreground font-mono text-xs">#{run.run_seq}</span>
                    </div>
                    {run.objective && (
                      <p className="text-muted-foreground truncate text-xs" title={run.objective}>
                        {run.objective}
                      </p>
                    )}
                  </div>
                  <div className="text-muted-foreground flex shrink-0 flex-wrap items-center gap-2 text-xs">
                    <span className="font-mono">{t("{count} rounds", { count: run.rounds })}</span>
                    <span aria-hidden="true">·</span>
                    <span className="font-mono">{formatTokens(run.tokens_used)}</span>
                    {run.verified_count > 0 && (
                      <Badge
                        variant="outline"
                        className="border-emerald-500/30 bg-emerald-500/10 font-mono text-[11px] text-emerald-700 dark:text-emerald-300"
                      >
                        {t("{count} verified", { count: run.verified_count })}
                      </Badge>
                    )}
                    <span aria-hidden="true">·</span>
                    <span className="font-mono whitespace-nowrap" title={formatShortDateTime(run.created_at)}>
                      {formatRelativeTime(run.created_at)}
                    </span>
                  </div>
                </Link>
              ))}
            </div>
          )}
        </CardContent>
      </Card>
    </div>
  );
}
