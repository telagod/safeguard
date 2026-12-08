import React from "react";
import { CheckCircle2, Filter, Flame, Radar, ShieldAlert, Skull, Sparkles } from "lucide-react";
import { EvolutionRadarSummary, FunnelStats } from "../types";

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

export const FunnelStrip: React.FC<FunnelStripProps> = ({
  funnel,
  radar,
  onOpenFindings,
  onOpenRadar,
}) => {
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
        <div className="flex items-center gap-3 text-[11px]">
          {radar && radar.open_signals > 0 && onOpenRadar && (
            <button
              onClick={onOpenRadar}
              className="inline-flex items-center gap-1.5 text-amber-600 dark:text-amber-400 hover:underline font-medium"
            >
              <Radar className="w-3.5 h-3.5" />
              进化雷达 {radar.open_signals} 项待办
              {radar.total_savable_tokens > 0 && (
                <span className="text-[10px] opacity-80">
                  (可省 ~{Math.round(radar.total_savable_tokens / 1000)}K tok)
                </span>
              )}
            </button>
          )}
          {onOpenFindings && (
            <button
              onClick={onOpenFindings}
              className="text-[var(--text-secondary)] hover:text-[var(--text-primary)] font-medium"
            >
              查看白盒证据链 →
            </button>
          )}
        </div>
      </div>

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
