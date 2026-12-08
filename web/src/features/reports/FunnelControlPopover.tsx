import { useEffect, useState } from "react";
import {
  CheckCircle2,
  ChevronDown,
  Filter,
  Loader2,
  Play,
  ShieldAlert,
  Skull,
  Sparkles,
  Square,
} from "lucide-react";
import {
  Popover,
  PopoverContent,
  PopoverTrigger,
} from "../../components/ui/Popover";
import { api } from "../../lib/api";
import { qk, queryClient } from "../../lib/queryClient";
import { FunnelStats } from "../../types";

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

/** Compact inline funnel summary pill that expands full 5-stage telemetry + sweep controls on click. */
export function FunnelControlPopover({
  funnel,
  onSweepCompleted,
}: {
  funnel?: FunnelStats | null;
  onSweepCompleted?: () => void;
}) {
  const [open, setOpen] = useState(false);
  const [sweep, setSweep] = useState<SweepStatus | null>(null);
  const [busy, setBusy] = useState(false);

  useEffect(() => {
    let alive = true;
    const poll = async () => {
      try {
        const st = await api.get<SweepStatus>("/funnel/sweep/status");
        if (!alive) return;
        setSweep((prev) => {
          if (prev?.running && !st.running) {
            void queryClient.invalidateQueries({ queryKey: qk.findings });
            void queryClient.invalidateQueries({ queryKey: qk.funnelStats });
            onSweepCompleted?.();
          }
          return st;
        });
      } catch {
        // ignore
      }
    };
    void poll();
    const timer = window.setInterval(() => {
      if (sweep?.running) void poll();
    }, 2500);
    return () => {
      alive = false;
      window.clearInterval(timer);
    };
  }, [sweep?.running, onSweepCompleted]);

  const startSweep = async () => {
    setBusy(true);
    try {
      const res = await api.post<{ started: boolean; status: SweepStatus }>(
        "/funnel/sweep",
        {
          reclassify_assets: true,
          backfill_links: true,
          verify_legacy_findings: true,
          include_deep_retest: true,
          deep_limit: 12,
        }
      );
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
      const res = await api.post<{ status: SweepStatus }>(
        "/funnel/sweep/stop",
        {}
      );
      setSweep(res.status);
    } catch {
      // ignore
    } finally {
      setBusy(false);
    }
  };

  const inFlight = funnel ? funnel.candidate + funnel.verifying : 0;

  return (
    <Popover open={open} onOpenChange={setOpen}>
      <PopoverTrigger asChild>
        <button
          type="button"
          className={`inline-flex items-center gap-1.5 h-8 px-2.5 rounded-lg border text-xs font-medium transition-colors whitespace-nowrap ${
            sweep?.running
              ? "border-emerald-500/40 bg-emerald-500/10 text-emerald-700 dark:text-emerald-300"
              : "border-edge bg-surface hover:bg-subtle text-ink-primary"
          }`}
          title="查看验证漏斗与一键整理复测"
        >
          {sweep?.running ? (
            <Loader2 className="w-3.5 h-3.5 animate-spin text-emerald-500" />
          ) : (
            <Filter className="w-3.5 h-3.5 text-emerald-500" />
          )}
          {sweep?.running ? (
            <span className="font-mono text-[11px]">
              {PHASE_LABELS[sweep.phase] || sweep.phase}
              {sweep.total_findings_queued > 0
                ? ` ${sweep.processed_findings}/${sweep.total_findings_queued}`
                : ""}
            </span>
          ) : funnel ? (
            <span className="inline-flex items-center gap-1.5 font-mono text-[11px] tabular-nums">
              <span className="text-emerald-600 dark:text-emerald-400 font-semibold">
                LIVE {funnel.live}
              </span>
              <span className="text-ink-subtle">·</span>
              <span className="text-ink-muted">待核 {funnel.needs_review}</span>
            </span>
          ) : (
            <span>验证漏斗</span>
          )}
          <ChevronDown className="w-3 h-3 text-ink-muted" />
        </button>
      </PopoverTrigger>

      <PopoverContent className="w-[380px] max-w-[92vw] p-3.5 space-y-3">
        <div className="flex items-center justify-between gap-2">
          <div className="flex items-center gap-1.5 text-xs font-semibold text-ink-primary">
            <Filter className="w-3.5 h-3.5 text-emerald-500" />
            <span>智能验证漏斗 (Gate 1 / Stage 2 / Gate 3)</span>
          </div>
          {sweep?.running ? (
            <button
              type="button"
              disabled={busy}
              onClick={() => void stopSweep()}
              className="sg-btn-danger h-7 text-[11px] px-2 py-0"
            >
              <Square className="w-2.5 h-2.5 fill-current" />
              <span>停止巡检</span>
            </button>
          ) : (
            <button
              type="button"
              disabled={busy}
              onClick={() => void startSweep()}
              className="sg-btn-primary h-7 text-[11px] px-2.5 py-0"
            >
              <Play className="w-2.5 h-2.5 fill-current" />
              <span>全自动整理复测</span>
            </button>
          )}
        </div>

        {funnel && (
          <>
            <div className="grid grid-cols-2 gap-2 text-xs">
              <div className="p-2.5 rounded-lg bg-subtle/70 border border-hairline">
                <div className="text-[11px] text-ink-muted flex items-center gap-1">
                  <CheckCircle2 className="w-3 h-3 text-emerald-500" />
                  <span>实测活体战果</span>
                </div>
                <div className="mt-1 flex items-baseline gap-2">
                  <span className="text-lg font-semibold tabular-nums text-emerald-600 dark:text-emerald-400">
                    {funnel.live}
                  </span>
                  <span className="text-[10.5px] font-mono text-ink-muted">
                    P0:{funnel.p0} · P1:{funnel.p1}
                  </span>
                </div>
              </div>

              <div className="p-2.5 rounded-lg bg-subtle/70 border border-hairline">
                <div className="text-[11px] text-ink-muted flex items-center gap-1">
                  <ShieldAlert className="w-3 h-3 text-amber-500" />
                  <span>待复核 / 深度复测</span>
                </div>
                <div className="mt-1 flex items-baseline gap-2">
                  <span className="text-lg font-semibold tabular-nums text-ink-primary">
                    {funnel.needs_review}
                  </span>
                  <span className="text-[10.5px] text-ink-muted">Stage 3</span>
                </div>
              </div>

              <div className="p-2.5 rounded-lg bg-subtle/70 border border-hairline">
                <div className="text-[11px] text-ink-muted flex items-center gap-1">
                  <Sparkles className="w-3 h-3 text-sky-500" />
                  <span>候选 / 验证中</span>
                </div>
                <div className="mt-1 flex items-baseline gap-2">
                  <span className="text-lg font-semibold tabular-nums text-ink-primary">
                    {inFlight}
                  </span>
                  <span className="text-[10.5px] text-ink-muted">
                    总计 {funnel.total}
                  </span>
                </div>
              </div>

              <div className="p-2.5 rounded-lg bg-subtle/70 border border-hairline">
                <div className="text-[11px] text-ink-muted flex items-center gap-1">
                  <Skull className="w-3 h-3 text-ink-muted" />
                  <span>已过滤死链/无额</span>
                </div>
                <div className="mt-1 flex items-baseline gap-2">
                  <span className="text-lg font-semibold tabular-nums text-ink-secondary">
                    {funnel.archived_dead}
                  </span>
                  <span className="text-[10.5px] text-ink-muted">
                    无额:{funnel.exhausted} · 吊销:{funnel.revoked}
                  </span>
                </div>
              </div>
            </div>

            {funnel.by_domain.length > 0 && (
              <div className="space-y-1.5 pt-1 border-t border-hairline">
                <div className="text-[11px] text-ink-muted">领域活体分布</div>
                <div className="flex flex-wrap gap-1.5">
                  {funnel.by_domain.map((d) => (
                    <span
                      key={d.domain}
                      className="inline-flex items-center gap-1 px-2 py-0.5 rounded bg-subtle text-[10.5px] font-mono text-ink-secondary"
                    >
                      {DOMAIN_LABELS[d.domain] || d.domain}
                      <span className="text-emerald-600 dark:text-emerald-400 font-semibold">
                        {d.live}
                      </span>
                      /{d.total}
                    </span>
                  ))}
                </div>
              </div>
            )}
          </>
        )}

        {sweep && !sweep.running && sweep.phase === "completed" && sweep.processed_findings > 0 && (
          <div className="pt-2 border-t border-hairline text-[11px] font-mono text-ink-secondary space-y-0.5">
            <div className="text-emerald-600 dark:text-emerald-400 font-semibold">
              最近整理复测已完成
            </div>
            <div>
              重整资产 {sweep.reclassified_assets} · 复测 {sweep.processed_findings} 条 ·
              活体 {sweep.verified_live + sweep.deep_live} · 过滤 {sweep.verified_dead + sweep.deep_dead}
            </div>
          </div>
        )}
      </PopoverContent>
    </Popover>
  );
}
