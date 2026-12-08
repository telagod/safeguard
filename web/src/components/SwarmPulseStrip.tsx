import { memo, useState } from "react";
import { ChevronDown, ChevronUp, Crosshair, ListChecks, Target, Zap } from "lucide-react";
import {
  formatReadableAction,
  formatTimeAgo,
  getWorkerAccent,
  workerOrderWeight,
} from "../lib/format";
import { ExplorationNodeItem, TaskActivityItem } from "../types";

export interface SteerTargetInfo {
  intentId: number;
  worker: string;
  summary: string;
}

export const SwarmPulseStrip = memo(function SwarmPulseStrip({
  taskStatus,
  taskGoal,
  runningIntents,
  latestByWorker,
  totalIntentsCount,
  goalsCount,
  activeSteerIntentId,
  onInspectWorker,
  onTargetWorker,
  onOpenGoals,
}: {
  taskStatus: string;
  taskGoal: string;
  runningIntents: ExplorationNodeItem[];
  latestByWorker: Record<string, TaskActivityItem>;
  totalIntentsCount: number;
  goalsCount: number;
  activeSteerIntentId: number | null;
  onInspectWorker: (workerName: string, intent?: ExplorationNodeItem) => void;
  onTargetWorker: (target: SteerTargetInfo) => void;
  onOpenGoals: () => void;
}) {
  const [expandedAll, setExpandedAll] = useState(false);
  const isRunning = taskStatus === "running" || taskStatus === "settling";
  const sortedRunning = [...runningIntents].sort((a, b) => {
    const wa = workerOrderWeight(a.owner || "worker");
    const wb = workerOrderWeight(b.owner || "worker");
    if (wa !== wb) return wa - wb;
    return b.id - a.id;
  });

  const plannerAct = latestByWorker.planner;
  const plannerReadable = plannerAct ? formatReadableAction(plannerAct) : null;
  const showSwarmRow = isRunning || sortedRunning.length > 0 || Boolean(plannerAct);

  if (!showSwarmRow) {
    return (
      <div className="px-3 sm:px-5 py-1.5 border-b border-[var(--border-hairline)] bg-[var(--bg-subtle)]/50 flex items-center justify-between gap-2 text-xs shrink-0 min-w-0">
        <div className="flex items-center gap-1.5 min-w-0 flex-1 text-slate-600 dark:text-slate-300">
          <Target className="w-3.5 h-3.5 shrink-0 text-slate-400" />
          <span className="truncate">{taskGoal}</span>
        </div>
        <button
          type="button"
          onClick={onOpenGoals}
          className="inline-flex items-center gap-1 px-2 py-0.5 rounded-md border border-[var(--border-hairline)] bg-[var(--bg-surface)] text-[11px] font-medium text-slate-700 dark:text-slate-200 hover:bg-[var(--bg-subtle)] shrink-0"
        >
          <ListChecks className="w-3 h-3" />
          <span>目标 & 意图 ({totalIntentsCount})</span>
        </button>
      </div>
    );
  }

  const VISIBLE_CAP = 3;
  const hiddenCount = Math.max(0, sortedRunning.length - VISIBLE_CAP);
  const displayedWorkers = expandedAll
    ? sortedRunning
    : sortedRunning.slice(0, VISIBLE_CAP);

  return (
    <div className="px-3 sm:px-5 py-2 border-b border-[var(--border-hairline)] bg-[var(--bg-subtle)]/45 shrink-0 min-w-0 space-y-2">
      <div className="flex items-center justify-between gap-2 min-w-0">
        <div
          className={`flex-1 min-w-0 flex items-center gap-1.5 ${
            expandedAll ? "flex-wrap" : "overflow-x-auto no-scrollbar"
          }`}
        >
          {/* Planner Pill */}
          <button
            type="button"
            onClick={() => onInspectWorker("planner")}
            className="inline-flex items-center gap-2 px-2.5 py-1 rounded-lg border border-amber-500/25 bg-[var(--bg-surface)] hover:border-amber-500/50 transition-colors shrink-0 max-w-[230px] text-left"
            title={
              plannerReadable
                ? `planner · ${plannerReadable.headline}`
                : "查看 Planner 编排动作"
            }
          >
            <span
              className={`w-1.5 h-1.5 rounded-full shrink-0 ${
                isRunning ? "bg-amber-500 animate-pulse" : "bg-amber-400/70"
              }`}
            />
            <div className="min-w-0">
              <div className="flex items-center gap-1 text-[11px] font-mono font-semibold text-slate-900 dark:text-[#F3F1EC]">
                <Zap className="w-3 h-3 text-amber-500 shrink-0" />
                <span>planner</span>
                {plannerAct && (
                  <span className="text-[10px] font-normal text-slate-400 shrink-0">
                    {formatTimeAgo(plannerAct.created_at)}
                  </span>
                )}
              </div>
              <div className="text-[10.5px] text-slate-500 dark:text-slate-400 truncate">
                {plannerReadable ? plannerReadable.headline : "等待编排轮次"}
              </div>
            </div>
          </button>

          {/* Active Worker Pills (Bounded + Expandable, color-coded by worker identity) */}
          {displayedWorkers.map((it) => {
            const owner = it.owner || "worker";
            const act = latestByWorker[owner];
            const readable = act ? formatReadableAction(act) : null;
            const isTargeted = activeSteerIntentId === it.id;
            const accent = getWorkerAccent(owner);
            return (
              <div
                key={it.id}
                className={`inline-flex items-stretch rounded-lg border transition-colors shrink-0 max-w-[270px] ${
                  isTargeted
                    ? "border-emerald-600 bg-emerald-500/10 dark:border-emerald-400 dark:bg-emerald-500/15"
                    : "border-[var(--border-hairline)] bg-[var(--bg-surface)] hover:border-[var(--border-strong)]"
                }`}
              >
                <button
                  type="button"
                  onClick={() => onInspectWorker(owner, it)}
                  className="flex items-center gap-2 pl-2.5 pr-1.5 py-1 text-left min-w-0 flex-1"
                  title={`查看 ${owner} (#${it.id}) 详情：${it.summary}`}
                >
                  <span className={`w-1.5 h-1.5 rounded-full ${accent.dot} animate-pulse shrink-0`} />
                  <div className="min-w-0">
                    <div className="flex items-center gap-1.5 text-[11px] font-mono font-semibold text-slate-900 dark:text-[#F3F1EC]">
                      <span className="truncate">
                        {owner} #{it.id}
                      </span>
                      <span className="text-[10px] font-normal text-slate-400 shrink-0">
                        {act ? formatTimeAgo(act.created_at) : "刚领取"}
                      </span>
                    </div>
                    <div className="text-[10.5px] text-slate-500 dark:text-slate-400 truncate">
                      {readable ? readable.headline : it.summary}
                    </div>
                  </div>
                </button>
                <button
                  type="button"
                  onClick={() =>
                    onTargetWorker({
                      intentId: it.id,
                      worker: owner,
                      summary: it.summary,
                    })
                  }
                  aria-label={`纠偏 ${owner} #${it.id}`}
                  title={`定向纠偏 ${owner} (#${it.id})`}
                  className={`px-2 flex items-center justify-center border-l border-[var(--border-hairline)] rounded-r-lg transition-colors ${
                    isTargeted
                      ? "bg-emerald-600 text-white"
                      : "text-slate-400 hover:text-emerald-600 dark:hover:text-emerald-300 hover:bg-emerald-500/10"
                  }`}
                >
                  <Crosshair className="w-3.5 h-3.5" />
                </button>
              </div>
            );
          })}

          {hiddenCount > 0 && (
            <button
              type="button"
              onClick={() => setExpandedAll((v) => !v)}
              className="inline-flex items-center gap-1 px-2.5 py-1.5 rounded-lg border border-[var(--border-strong)] bg-[var(--bg-surface)] hover:bg-[var(--bg-hover)] text-[11px] font-mono font-medium text-slate-700 dark:text-slate-200 shrink-0 transition-colors"
            >
              {expandedAll ? (
                <>
                  <ChevronUp className="w-3 h-3" />
                  <span>收起</span>
                </>
              ) : (
                <>
                  <span>+{hiddenCount} Worker</span>
                  <ChevronDown className="w-3 h-3" />
                </>
              )}
            </button>
          )}

          {isRunning && sortedRunning.length === 0 && (
            <div className="px-2.5 py-1 rounded-lg border border-dashed border-[var(--border-strong)] text-[11px] text-slate-400 shrink-0">
              等待 Planner 派发执行意图...
            </div>
          )}
        </div>

        <button
          type="button"
          onClick={onOpenGoals}
          className="hidden sm:inline-flex items-center gap-1.5 px-2.5 py-1 rounded-lg border border-[var(--border-hairline)] bg-[var(--bg-surface)] hover:bg-[var(--bg-subtle)] text-[11px] font-medium text-slate-700 dark:text-slate-200 shrink-0 transition-colors"
          title="查看目标与探索意图队列"
        >
          <ListChecks className="w-3.5 h-3.5" />
          <span>意图 {totalIntentsCount}</span>
          {goalsCount > 0 && (
            <span className="text-[10px] font-mono text-slate-400">· {goalsCount}目标</span>
          )}
        </button>
      </div>
    </div>
  );
});
