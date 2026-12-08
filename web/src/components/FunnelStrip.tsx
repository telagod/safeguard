import React, { useEffect, useState } from "react";
import {
  CheckCircle2,
  Filter,
  Flame,
  Loader2,
  Play,
  Radar,
  ShieldAlert,
  Skull,
  Sparkles,
  Square,
} from "lucide-react";
import { api } from "../lib/api";
import { EvolutionRadarSummary, FunnelStats } from "../types";

interface SweepStatus {
  running: boolean;
  phase: string;
  reclassified_assets: number;
  linked_findings: number;
  domains_backfilled: number;
  total_findings_queued: number;
  processed_findings: number;
  gate1_rejected: number;
  verified_live: number;
  verified_dead: number;
  needs_review: number;
  deep_retested: number;
  deep_live: number;
  deep_dead: number;
  assets_updated: number;
  last_error?: string | null;
}

interface FunnelStripProps {
  funnel?: FunnelStats | null;
  radar?: EvolutionRadarSummary | null;
  onOpenFindings?: () => void;
  onOpenRadar?: () => void;
}

const DOMAIN_LABELS: Record<string, string> = {
  "ai-llm": "AI / LLM",
  "cloud-iam": "Cloud / IAM",
  "web-api": "Web / API",
  "data-infra": "Data / Infra",
  "net-iot": "Net / IoT",
  general: "通用",
};

const PHASE_LABELS: Record<string, string> = {
  starting: "初始化巡检",
  reclassifying_assets: "重整资产分类",
  backfilling_lineage: "补齐血缘与领域",
  stage2_verifying: "Stage 2 并发验活",
  stage3_deep_retest: "Stage 3 深度复测",
  recomputing_assets: "回写资产优先级",
  completed: "整理复测完成",
  cancelled: "已停止",
  failed: "执行异常",
};

export const FunnelStrip: React.FC<FunnelStripProps> = ({
  funnel,
  radar,
  onOpenFindings,
  onOpenRadar,
}) => {
  const [sweep, setSweep] = useState<SweepStatus | null>(null);
  const [busy, setBusy] = useState(false);

  useEffect(() => {
    let alive = true;
    const poll = async () => {
      try {
        const st = await api.get<SweepStatus>("/funnel/sweep/status");
        if (alive) setSweep(st);
      } catch {
        // ignore
      }
    };
    void poll();
    const timer = setInterval(() => {
      if (sweep?.running) void poll();
    }, 2500);
    return () => {
      alive = false;
      clearInterval(timer);
    };
  }, [sweep?.running]);

  const startSweep = async () => {
    setBusy(true);
    try {
      const res = await api.post<{ started: boolean; status: SweepStatus }>("/funnel/sweep", {
        reclassify_assets: true,
        backfill_links: true,
        verify_legacy_findings: true,
        include_deep_retest: true,
        deep_limit: 12,
      });
      setSweep(res.status);
    } catch {
      // ignore
    } finally {
      setBusy(false);
    }
  };

  const stopSweep = async () => {
    setBusy(true);
    try {
      const res = await api.post<{ status: SweepStatus }>("/funnel/sweep/stop", {});
      setSweep(res.status);
    } catch {
      // ignore
    } finally {
      setBusy(false);
    }
  };

  if (!funnel) return null;
  const inFlight = funnel.candidate + funnel.verifying;
  const verifiedLive = funnel.live;
  const deadFiltered = funnel.archived_dead;
  const reviewQueue = funnel.needs_review;

  return (
    <div className="sg-card overflow-hidden">
      <div className="px-4 py-2.5 border-b border-[var(--border-hairline)] flex flex-wrap items-center justify-between gap-2">
        <div className="flex items-center gap-2">
          <Filter className="w-3.5 h-3.5 text-emerald-500" />
          <span className="text-[11px] font-semibold uppercase tracking-wider text-[var(--text-muted)]">
            智能验证漏斗 · Gate 1 / Stage 2 纯 Rust 引擎 / Gate 3
          </span>
        </div>
        <div className="flex flex-wrap items-center gap-2.5 text-[11px]">
          {sweep?.running ? (
            <div className="inline-flex items-center gap-2 px-2 py-0.5 rounded-md bg-emerald-500/10 border border-emerald-500/30 text-emerald-700 dark:text-emerald-300 font-mono">
              <Loader2 className="w-3 h-3 animate-spin" />
              <span>
                {PHASE_LABELS[sweep.phase] || sweep.phase}
                {sweep.total_findings_queued > 0
                  ? ` ${sweep.processed_findings}/${sweep.total_findings_queued}`
                  : ""}
                {sweep.verified_live > 0 ? ` · 活体 ${sweep.verified_live}` : ""}
              </span>
              <button
                type="button"
                disabled={busy}
                onClick={() => void stopSweep()}
                className="text-rose-600 dark:text-rose-400 hover:underline inline-flex items-center gap-0.5 ml-1"
              >
                <Square className="w-2.5 h-2.5 fill-current" />
                停止
              </button>
            </div>
          ) : (
            <button
              type="button"
              disabled={busy}
              onClick={() => void startSweep()}
              className="inline-flex items-center gap-1 px-2 py-0.5 rounded-md border border-[var(--border-hairline)] hover:border-[var(--border-strong)] text-[var(--text-secondary)] hover:text-[var(--text-primary)] font-medium transition-colors"
              title="全自动重整旧资产分类、补齐血缘并执行 Stage 2/3 复测"
            >
              <Play className="w-2.5 h-2.5 text-emerald-500 fill-current" />
              全自动整理复测
            </button>
          )}
          {radar && radar.open_signals > 0 && onOpenRadar && (
            <button
              type="button"
              onClick={onOpenRadar}
              className="inline-flex items-center gap-1 text-amber-600 dark:text-amber-400 hover:underline font-medium"
            >
              <Radar className="w-3.5 h-3.5" />
              进化雷达 {radar.open_signals}
            </button>
          )}
          {onOpenFindings && (
            <button
              type="button"
              onClick={onOpenFindings}
              className="text-[var(--text-secondary)] hover:text-[var(--text-primary)] font-medium"
            >
              白盒证据链 →
            </button>
          )}
        </div>
      </div>

      {sweep && !sweep.running && sweep.phase === "completed" && sweep.processed_findings > 0 && (
        <div className="px-4 py-1.5 border-b border-[var(--border-hairline)] bg-emerald-500/5 text-[11px] font-mono text-[var(--text-secondary)] flex flex-wrap items-center gap-x-4 gap-y-1">
          <span className="text-emerald-700 dark:text-emerald-300 font-medium">
            最近自动整理复测完成：
          </span>
          <span>重整资产 {sweep.reclassified_assets}</span>
          <span>补齐关联 {sweep.linked_findings}</span>
          <span>复测 {sweep.processed_findings} 条</span>
          <span className="text-emerald-600 dark:text-emerald-400">
            活体 {sweep.verified_live + sweep.deep_live}
          </span>
          <span>过滤死链/噪音 {sweep.verified_dead + sweep.deep_dead}</span>
          <span>刷新资产优先级 {sweep.assets_updated}</span>
        </div>
      )}

      <div className="grid grid-cols-2 sm:grid-cols-5 divide-y sm:divide-y-0 sm:divide-x divide-[var(--border-hairline)]">
        <div className="px-4 py-3">
          <div className="text-[11px] text-[var(--text-muted)] flex items-center gap-1.5">
            <Sparkles className="w-3 h-3 text-sky-500" />
            候选 / 验证中
          </div>
          <div className="mt-1 flex items-baseline gap-2">
            <span className="text-xl font-semibold tabular-nums text-[var(--text-primary)]">
              {inFlight}
            </span>
            <span className="text-[11px] text-[var(--text-muted)]">总计 {funnel.total}</span>
          </div>
        </div>

        <div className="px-4 py-3">
          <div className="text-[11px] text-emerald-600 dark:text-emerald-400 flex items-center gap-1.5 font-medium">
            <CheckCircle2 className="w-3 h-3" />
            实测活体战果
          </div>
          <div className="mt-1 flex items-baseline gap-2">
            <span className="text-xl font-semibold tabular-nums text-emerald-600 dark:text-emerald-400">
              {verifiedLive}
            </span>
            <span className="text-[11px] font-mono text-[var(--text-muted)]">
              P0:{funnel.p0} · P1:{funnel.p1}
            </span>
          </div>
        </div>

        <div className="px-4 py-3">
          <div className="text-[11px] text-amber-600 dark:text-amber-400 flex items-center gap-1.5">
            <ShieldAlert className="w-3 h-3" />
            待复核 / 深度复测
          </div>
          <div className="mt-1 flex items-baseline gap-2">
            <span className="text-xl font-semibold tabular-nums text-[var(--text-primary)]">
              {reviewQueue}
            </span>
            <span className="text-[11px] text-[var(--text-muted)]">Stage 3</span>
          </div>
        </div>

        <div className="px-4 py-3">
          <div className="text-[11px] text-[var(--text-muted)] flex items-center gap-1.5">
            <Skull className="w-3 h-3 text-slate-400" />
            已过滤死链/无额
          </div>
          <div className="mt-1 flex items-baseline gap-2">
            <span className="text-xl font-semibold tabular-nums text-[var(--text-secondary)]">
              {deadFiltered}
            </span>
            <span className="text-[11px] text-[var(--text-muted)]">
              无额:{funnel.exhausted} · 吊销:{funnel.revoked}
            </span>
          </div>
        </div>

        <div className="px-4 py-3 col-span-2 sm:col-span-1">
          <div className="text-[11px] text-[var(--text-muted)] flex items-center gap-1.5">
            <Flame className="w-3 h-3 text-rose-500" />
            领域活体分布
          </div>
          <div className="mt-1.5 flex flex-wrap gap-1">
            {funnel.by_domain.length === 0 ? (
              <span className="text-[11px] text-[var(--text-muted)]">暂无数据</span>
            ) : (
              funnel.by_domain.slice(0, 4).map((d) => (
                <span
                  key={d.domain}
                  className="inline-flex items-center gap-1 px-1.5 py-0.5 rounded text-[10px] font-mono bg-[var(--bg-subtle)] text-[var(--text-secondary)]"
                >
                  {DOMAIN_LABELS[d.domain] || d.domain}
                  <span className="text-emerald-600 dark:text-emerald-400 font-semibold">
                    {d.live}
                  </span>
                  /{d.total}
                </span>
              ))
            )}
          </div>
        </div>
      </div>
    </div>
  );
};
