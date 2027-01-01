"use client";

import * as React from "react";

import Link from "next/link";

import {
  ArrowRightIcon,
  ArrowUpIcon,
  BotIcon,
  CoinsIcon,
  Loader2Icon,
  PlayCircleIcon,
  RefreshCwIcon,
  ShieldAlertIcon,
  SparklesIcon,
} from "lucide-react";

import { botRoleBadgeClass, botRoleIcon, botRoleLabel } from "@/components/chat/bot-meta";
import { categoryLabel, SeverityBadge } from "@/components/findings-meta";
import { ActivityFeed } from "@/components/home/activity-feed";
import { PageHeader } from "@/components/shell/app-shell";
import { useWorkspace } from "@/components/shell/workspace-provider";
import { StatusBadge } from "@/components/status-badge";
import { Badge } from "@/components/ui/badge";
import { Button } from "@/components/ui/button";
import { Card, CardAction, CardContent, CardHeader, CardTitle } from "@/components/ui/card";
import { Textarea } from "@/components/ui/textarea";
import { useSnapshot } from "@/hooks/use-snapshot";
import { t } from "@/i18n";
import { api } from "@/lib/api";
import { formatTokens } from "@/lib/format";
import { formatRelativeTime } from "@/lib/time";
import type { BotInfo, FindingsPolicy } from "@/lib/types";
import { cn } from "@/lib/utils";

const QUICK_PROMPTS = [
  "盘点当前正在运行的任务和 Bot 进展，汇报已确认战果",
  "查看漏洞库中高危与严重发现，安排针对性补充验证",
  "对当前发现的可疑入口做深度渗透，先阅读匹配的 Skill",
];

export default function OverviewPage() {
  const { instructBot, instructing } = useWorkspace();
  const [prompt, setPrompt] = React.useState("");

  const runsSnap = useSnapshot(
    "home:runs",
    async (signal) => {
      const [runsRes, queue] = await Promise.all([
        api.runs(signal, 200),
        api.systemQueue(signal).catch(() => undefined),
      ]);
      return { items: runsRes.items ?? [], queue };
    },
    15_000,
  );
  const statsSnap = useSnapshot("home:run-stats", (signal) => api.runStats(signal), 15_000);
  const policySnap = useSnapshot("home:findings-policy", (signal) => api.findingsPolicy(signal), 60_000);
  const lootSnap = useSnapshot(
    "home:recent-loot",
    async (signal) => {
      const allRes = await api.loot({ verdict: "all", sort: "recent", limit: 8 }, signal).catch(() => ({ items: [] }));
      return allRes.items ?? [];
    },
    20_000,
  );

  const metaSnap = useSnapshot(
    "home:meta",
    async (signal) => {
      const [health, botsRes] = await Promise.all([
        api.health(signal).catch(() => undefined),
        api.bots(signal, { lite: true }).catch(() => undefined),
      ]);
      return { health, bots: botsRes?.items ?? ([] as BotInfo[]) };
    },
    15_000,
  );

  const policy: FindingsPolicy | undefined = policySnap.value?.policy;
  const bots = metaSnap.value?.bots ?? [];
  const runs = runsSnap.value?.items ?? [];
  const queue = runsSnap.value?.queue;
  const loot = lootSnap.value ?? [];
  const runningBots = bots.filter((b) => b.enabled && b.state === "thinking").length;
  const activeRuns = runs.filter((r) => r.status === "running").length;

  async function sendPrompt(text: string) {
    const clean = text.trim();
    if (!clean || instructing) return;
    const ok = await instructBot(clean);
    if (ok) setPrompt("");
  }

  return (
    <div className="grid gap-5">
      <PageHeader
        title={t("作战态势")}
        description={t("Bot 是唯一入口：给总管 Bot 下达目标，Bot 全自动调度任务、验证漏洞并汇报发现，无需手动审批。")}
        actions={
          <Button
            type="button"
            variant="outline"
            size="sm"
            onClick={() => {
              void runsSnap.refresh(true);
              void statsSnap.refresh(true);
              void metaSnap.refresh(true);
              void lootSnap.refresh(true);
            }}
            disabled={runsSnap.refreshing}
          >
            <RefreshCwIcon className={cn(runsSnap.refreshing && "animate-spin")} />
            {t("Refresh")}
          </Button>
        }
      />

      <Card className="border-primary/25 shadow-none">
        <CardContent className="space-y-3 px-4 py-4 sm:px-5">
          <div className="flex flex-wrap items-center justify-between gap-2">
            <span className="flex items-center gap-2 text-sm font-semibold">
              <SparklesIcon className="size-4 text-primary" />
              给总管 Bot 下达目标
            </span>
            <Badge variant="secondary" className="text-[10px]">
              全自动模式 · 不限轮次 · Worker 不限
            </Badge>
          </div>
          <div className="relative">
            <Textarea
              rows={2}
              value={prompt}
              onChange={(e) => setPrompt(e.target.value)}
              onKeyDown={(e) => {
                if (e.key === "Enter" && !e.shiftKey && !e.nativeEvent.isComposing) {
                  e.preventDefault();
                  void sendPrompt(prompt);
                }
              }}
              placeholder="直接说你想做什么，例如：对 example.com 做一次深度渗透，重点关注越权和未授权接口，发现漏洞后自动深挖…"
              className="resize-none pr-12 text-sm"
            />
            <Button
              type="button"
              size="icon-sm"
              className="absolute right-2.5 bottom-2.5 rounded-full"
              aria-label="发送给总管 Bot"
              disabled={!prompt.trim() || instructing}
              onClick={() => void sendPrompt(prompt)}
            >
              {instructing ? <Loader2Icon className="animate-spin" /> : <ArrowUpIcon />}
            </Button>
          </div>
          <div className="flex flex-wrap gap-1.5">
            {QUICK_PROMPTS.map((q) => (
              <button
                key={q}
                type="button"
                onClick={() => void sendPrompt(q)}
                disabled={instructing}
                className="text-muted-foreground hover:text-foreground hover:border-foreground/20 rounded-full border px-2.5 py-1 text-left text-[11px] transition-colors"
              >
                {q}
              </button>
            ))}
          </div>
        </CardContent>
      </Card>

      <div className="grid grid-cols-2 gap-3 md:grid-cols-4">
        <Card size="sm" className="shadow-none">
          <CardContent className="flex items-center justify-between px-4 py-3">
            <div>
              <p className="text-muted-foreground text-xs">活跃 Bots</p>
              <p className="mt-0.5 text-xl font-semibold tabular-nums">
                {runningBots}{" "}
                <span className="text-muted-foreground text-xs font-normal">思考中 / 共 {bots.length}</span>
              </p>
            </div>
            <BotIcon className="size-4 text-blue-500" />
          </CardContent>
        </Card>
        <Card size="sm" className="shadow-none">
          <CardContent className="flex items-center justify-between px-4 py-3">
            <div className="min-w-0">
              <p className="text-muted-foreground text-xs">{t("Running tasks / Queue")}</p>
              <p className="mt-0.5 text-xl font-semibold tabular-nums">
                {queue ? (
                  <>
                    {queue.running}
                    <span className="text-muted-foreground font-mono text-sm font-normal">
                      /{queue.max_concurrent > 0 ? queue.max_concurrent : "∞"}
                    </span>
                    {queue.queued > 0 && (
                      <span className="text-muted-foreground ml-1.5 text-xs font-normal">
                        · {t("{count} queued", { count: queue.queued })}
                      </span>
                    )}
                  </>
                ) : (
                  <>
                    {activeRuns} <span className="text-muted-foreground text-xs font-normal">{t("active")}</span>
                  </>
                )}
              </p>
              {queue?.paused && (
                <p
                  className="mt-0.5 truncate text-[11px] text-amber-600 dark:text-amber-400"
                  title={queue.paused_reason || t("Scheduler paused")}
                >
                  {t("Paused")}: {queue.paused_reason || t("Queue paused")}
                </p>
              )}
            </div>
            <PlayCircleIcon className="size-4 shrink-0 text-emerald-500" />
          </CardContent>
        </Card>
        <Card size="sm" className="shadow-none">
          <CardContent className="flex items-center justify-between px-4 py-3">
            <div>
              <p className="text-muted-foreground text-xs">累计已验证战果</p>
              <p className="mt-0.5 text-xl font-semibold tabular-nums">{statsSnap.value?.verified_loot ?? "—"}</p>
            </div>
            <ShieldAlertIcon className="size-4 text-red-500" />
          </CardContent>
        </Card>
        <Card size="sm" className="shadow-none">
          <CardContent className="flex items-center justify-between px-4 py-3">
            <div>
              <p className="text-muted-foreground text-xs">历史总任务 / 消耗</p>
              <p className="mt-0.5 text-xl font-semibold tabular-nums">
                {statsSnap.value?.total ?? runs.length}{" "}
                <span className="text-muted-foreground text-xs font-normal">
                  · {formatTokens(statsSnap.value?.tokens_used ?? runs.reduce((s, r) => s + (r.tokens_used || 0), 0))}
                </span>
              </p>
            </div>
            <CoinsIcon className="text-muted-foreground size-4" />
          </CardContent>
        </Card>
      </div>

      <div className="grid gap-5 xl:grid-cols-2">
        <Card className="shadow-none">
          <CardHeader>
            <CardTitle className="flex items-center gap-2 text-base">
              <BotIcon className="size-4" />
              Bots 工作群
            </CardTitle>
            <CardAction>
              <Button asChild variant="ghost" size="sm" className="h-7 text-xs">
                <Link href="/chat">
                  进入对话
                  <ArrowRightIcon />
                </Link>
              </Button>
            </CardAction>
          </CardHeader>
          <CardContent className="space-y-2">
            {bots.length === 0 ? (
              <p className="text-muted-foreground py-8 text-center text-xs">正在加载 Bot…</p>
            ) : (
              bots.map((bot) => {
                const RoleIcon = botRoleIcon(bot.role_template);
                const thinking = bot.enabled && bot.state === "thinking";
                const statusText = !bot.enabled
                  ? t("Paused")
                  : thinking
                    ? "正在思考 / 调度…"
                    : bot.active_runs > 0
                      ? `${bot.active_runs} 个任务进行中`
                      : t("空闲待命（收到指令立即自动执行）");
                return (
                  <div
                    key={bot.id}
                    className="hover:bg-muted/30 flex items-center gap-3 rounded-lg border p-3 transition-colors"
                  >
                    <span className="bg-muted flex size-9 shrink-0 items-center justify-center rounded-md">
                      <RoleIcon className="size-4" />
                    </span>
                    <div className="min-w-0 flex-1">
                      <div className="flex flex-wrap items-center gap-1.5">
                        <Link
                          href={`/chat?bot=${encodeURIComponent(bot.id)}`}
                          className="text-xs font-semibold hover:underline"
                        >
                          {bot.title}
                        </Link>
                        <Badge variant="outline" className={cn("text-[9px]", botRoleBadgeClass(bot.role_template))}>
                          {botRoleLabel(bot.role_template)}
                        </Badge>
                      </div>
                      <p className="text-muted-foreground mt-0.5 truncate text-[11px]">{statusText}</p>
                    </div>
                    <div className="flex shrink-0 items-center gap-2">
                      <span className="text-muted-foreground hidden text-[11px] sm:inline">
                        {bot.max_concurrent_runs === 0 ? "并发不限" : `${bot.active_runs}/${bot.max_concurrent_runs}`}
                      </span>
                      <Button asChild variant="outline" size="xs">
                        <Link href={`/chat?bot=${encodeURIComponent(bot.id)}`}>对话</Link>
                      </Button>
                    </div>
                  </div>
                );
              })
            )}
          </CardContent>
        </Card>

        <Card className="shadow-none">
          <CardHeader>
            <CardTitle className="flex items-center gap-2 text-base">
              <ShieldAlertIcon className="size-4 text-red-500" />
              最新漏洞发现
            </CardTitle>
            <CardAction>
              <Button asChild variant="ghost" size="sm" className="h-7 text-xs">
                <Link href="/findings?verdict=all&sort=recent">
                  {t("All findings")}
                  <ArrowRightIcon />
                </Link>
              </Button>
            </CardAction>
          </CardHeader>
          <CardContent>
            {loot.length === 0 ? (
              <div className="py-8 text-center text-xs">
                <p className="text-muted-foreground">还没有发现战果，给总管 Bot 一个目标即可自动开始。</p>
              </div>
            ) : (
              <div className="space-y-2">
                {loot.map((item) => {
                  const scopeParam = item.kind === "credential" ? "credential" : "vuln";
                  const href = `/findings?verdict=all&sort=recent&scope=${scopeParam}&focus=${item.id}`;
                  return (
                    <Link
                      key={item.id}
                      href={href}
                      className="hover:bg-muted/40 block rounded-lg border p-2.5 transition-colors"
                    >
                      <div className="flex flex-wrap items-center gap-1.5">
                        <SeverityBadge severity={item.severity || "medium"} policy={policy} />
                        <span className="truncate text-xs font-medium">
                          {item.title || item.plain.slice(0, 36) || item.vuln_class}
                        </span>
                        <Badge variant="outline" className="text-[10px] font-normal">
                          {categoryLabel(item.category, item.kind, policy)}
                        </Badge>
                      </div>
                      <div className="text-muted-foreground mt-1 flex items-center justify-between gap-2 font-mono text-[11px]">
                        <span className="truncate">{item.target}</span>
                        <span className="shrink-0 font-sans">{formatRelativeTime(item.updated_at)}</span>
                      </div>
                    </Link>
                  );
                })}
              </div>
            )}
          </CardContent>
        </Card>
      </div>

      <div className="grid gap-5 xl:grid-cols-[minmax(0,1.3fr)_minmax(0,1fr)]">
        <Card className="shadow-none">
          <CardHeader>
            <CardTitle className="text-base">运行中的任务</CardTitle>
            <CardAction>
              <Button asChild variant="ghost" size="sm" className="h-7 text-xs">
                <Link href="/runs">
                  全部运行
                  <ArrowRightIcon />
                </Link>
              </Button>
            </CardAction>
          </CardHeader>
          <CardContent className="space-y-2">
            {runs.filter((r) => r.status === "running" || r.status === "queued").length === 0 ? (
              <p className="text-muted-foreground py-6 text-center text-xs">当前没有排队或执行中的任务</p>
            ) : (
              runs
                .filter((r) => r.status === "running" || r.status === "queued")
                .slice(0, 6)
                .map((r) => (
                  <Link
                    key={r.id}
                    href={`/runs/detail?id=${encodeURIComponent(r.id)}`}
                    className="hover:bg-muted/40 flex items-center justify-between gap-3 rounded-lg border p-2.5 text-xs"
                  >
                    <div className="min-w-0 flex-1 space-y-0.5">
                      <div className="flex items-center gap-1.5">
                        <p className="truncate font-mono font-medium">{r.target}</p>
                        {r.is_cve_focused && (
                          <Badge
                            variant="outline"
                            className="shrink-0 border-violet-500/40 bg-violet-500/10 px-1.5 py-0 font-mono text-[10px] text-violet-700 dark:text-violet-300"
                          >
                            CVE
                          </Badge>
                        )}
                      </div>
                      <p className="text-muted-foreground truncate text-[11px]">
                        {r.max_rounds > 0 ? `${r.rounds}/${r.max_rounds} 轮` : `第 ${r.rounds} 轮（不限轮次）`} ·{" "}
                        {formatTokens(r.tokens_used || 0)} tokens
                      </p>
                      {r.current_hypothesis && (
                        <p
                          className="text-muted-foreground flex items-center gap-1.5 truncate text-[11px]"
                          title={r.current_hypothesis}
                        >
                          {r.status === "running" && (
                            <span
                              className="size-1.5 shrink-0 animate-pulse rounded-full bg-blue-500"
                              aria-hidden="true"
                            />
                          )}
                          <span className="truncate">{r.current_hypothesis}</span>
                        </p>
                      )}
                      {r.status === "queued" && r.queue_blocked_reason && (
                        <p
                          className="truncate text-[11px] text-amber-600 dark:text-amber-400"
                          title={r.queue_blocked_reason}
                        >
                          {r.queue_blocked_reason}
                        </p>
                      )}
                    </div>
                    <div className="flex shrink-0 items-center gap-1.5">
                      {(r.hyp_total ?? 0) > 0 && (
                        <Badge
                          variant="outline"
                          className={cn(
                            "font-mono text-[10px] tabular-nums",
                            (r.hyp_verified ?? 0) > 0 &&
                              "border-emerald-500/35 bg-emerald-500/10 text-emerald-700 dark:text-emerald-300",
                          )}
                          title={t("Verified / total hypotheses")}
                        >
                          {`${r.hyp_verified ?? 0}/${r.hyp_total}`}
                        </Badge>
                      )}
                      <StatusBadge domain="task" value={r.status} dot />
                    </div>
                  </Link>
                ))
            )}
          </CardContent>
        </Card>
        <ActivityFeed />
      </div>
    </div>
  );
}
