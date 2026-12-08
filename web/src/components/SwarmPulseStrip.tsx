import { memo } from "react";
import { Crosshair, ListChecks, Target, Zap } from "lucide-react";
import {
  formatReadableAction,
  formatTimeAgo,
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
  const isRunning = taskStatus === "running" || taskStatus === "settling";
  const sortedRunning = [...runningIntents].sort((a, b) => {
    const wa = workerOrderWeight(a.owner || "worker");
    const wb = workerOrderWeight(b.owner || "worker");
    if (wa !== wb) return wa - wb;
    return b.id - a.id;
  });

  const plannerAct = latestByWorker.planner;
  const plannerReadable = plannerAct
    ? formatReadableAction(plannerAct)
    : null;
  const showSwarmRow = isRunning || sortedRunning.length > 0 || Boolean(plannerAct);

  if (!showSwarmRow) {
    return (
      <div className="px-3 sm:px-5 py-1.5 border-b border-slate-200/80 dark:border-slate-800/80 bg-[#FAF8F4] dark:bg-[#141311] flex items-center justify-between gap-2 text-xs shrink-0 min-w-0">
        <div className="flex items-center gap-1.5 min-w-0 flex-1 text-slate-600 dark:text-slate-300">
          <Target className="w-3.5 h-3.5 shrink-0 text-slate-500" />
          <span className="truncate">{taskGoal}</span>
        </div>
        <button
          type="button"
          onClick={onOpenGoals}
          className="inline-flex items-center gap-1 px-2 py-0.5 rounded-md border border-slate-200 dark:border-slate-700 bg-[#FCFBF8] dark:bg-[#1F1D1A] text-[11px] font-medium text-slate-700 dark:text-slate-200 hover:bg-[#EEEAE0] dark:hover:bg-[#2A2723] shrink-0"
        >
          <ListChecks className="w-3 h-3" />
          <span>目标 & 意图 ({totalIntentsCount})</span>
        </button>
      </div>
    );
  }

  return (
    <div className="px-3 sm:px-5 py-2 border-b border-slate-200/80 dark:border-slate-800/80 bg-[#FAF8F4] dark:bg-[#141311] flex items-center gap-2 shrink-0 min-w-0">
      <div className="flex-1 min-w-0 flex items-center gap-1.5 overflow-x-auto no-scrollbar py-0.5">
        {/* Planner Pulse Pill */}
        <button
          type="button"
          onClick={() => onInspectWorker("planner")}
          className="group inline-flex items-center gap-2 px-2.5 py-1.5 rounded-xl border border-amber-500/30 bg-[#FCFBF8] dark:bg-[#1A1917] hover:border-amber-500/60 transition-colors shrink-0 max-w-[260px] text-left"
          title={
            plannerReadable
              ? `planner · ${plannerReadable.headline}`
              : "查看 Planner 编排动作"
          }
        >
          <span
            className={`w-2 h-2 rounded-full shrink-0 ${
              isRunning ? "bg-amber-500 animate-pulse" : "bg-amber-400/70"
            }`}
          />
          <div className="min-w-0">
            <div className="flex items-center gap-1.5 text-[11px] font-mono font-semibold text-slate-900 dark:text-[#F3EFE6]">
              <Zap className="w-3 h-3 text-amber-500 shrink-0" />
              <span>planner</span>
              {plannerAct && (
                <span className="text-[10px] font-normal text-slate-400 shrink-0">
                  {formatTimeAgo(plannerAct.created_at)}
                </span>
              )}
            </div>
            <div className="text-[10.5px] text-slate-600 dark:text-slate-300 truncate">
              {plannerReadable ? plannerReadable.headline : "等待编排轮次"}
            </div>
          </div>
        </button>

        {/* Active Worker Pills */}
        {sortedRunning.map((it) => {
          const owner = it.owner || "worker";
          const act = latestByWorker[owner];
          const readable = act ? formatReadableAction(act) : null;
          const isTargeted = activeSteerIntentId === it.id;
          return (
            <div
              key={it.id}
              className={`inline-flex items-stretch rounded-xl border transition-colors shrink-0 max-w-[300px] ${
                isTargeted
                  ? "border-emerald-600 bg-emerald-500/10 dark:border-emerald-400 dark:bg-emerald-500/15"
                  : "border-emerald-500/35 bg-[#FCFBF8] dark:bg-[#1A1917] hover:border-emerald-500/70"
              }`}
            >
              <button
                type="button"
                onClick={() => onInspectWorker(owner, it)}
                className="flex items-center gap-2 pl-2.5 pr-1.5 py-1.5 text-left min-w-0 flex-1"
                title={`点击查看 ${owner} (#${it.id}) 执行详情：${it.summary}`}
              >
                <span className="w-2 h-2 rounded-full bg-emerald-500 animate-pulse shrink-0" />
                <div className="min-w-0">
                  <div className="flex items-center gap-1.5 text-[11px] font-mono font-semibold text-emerald-700 dark:text-emerald-300">
                    <span className="truncate">
                      {owner} · #{it.id}
                    </span>
                    {readable && (
                      <span className="px-1 rounded bg-[#EEEAE0] dark:bg-[#24221F] text-slate-700 dark:text-slate-200 text-[9.5px] font-normal shrink-0">
                        {readable.badge}
                      </span>
                    )}
                    <span className="text-[10px] font-normal text-slate-400 shrink-0">
                      {act ? formatTimeAgo(act.created_at) : "刚领取"}
                    </span>
                  </div>
                  <div className="text-[10.5px] text-slate-600 dark:text-slate-300 truncate">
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
                className={`px-2 flex items-center justify-center border-l border-emerald-500/20 rounded-r-xl transition-colors ${
                  isTargeted
                    ? "bg-emerald-600 text-white"
                    : "text-slate-500 hover:text-emerald-700 dark:text-slate-400 dark:hover:text-emerald-300 hover:bg-emerald-500/10"
                }`}
              >
                <Crosshair className="w-3.5 h-3.5" />
              </button>
            </div>
          );
        })}

        {isRunning && sortedRunning.length === 0 && (
          <div className="px-2.5 py-1.5 rounded-xl border border-dashed border-slate-200 dark:border-slate-800 text-[11px] text-slate-400 shrink-0">
            暂无活跃 Worker · 等待 Planner 下发或空转观察中
          </div>
        )}
      </div>

      <button
        type="button"
        onClick={onOpenGoals}
        className="hidden sm:inline-flex items-center gap-1.5 px-2.5 py-1.5 rounded-xl border border-slate-200 dark:border-slate-700 bg-[#FCFBF8] dark:bg-[#1F1D1A] hover:bg-[#EEEAE0] dark:hover:bg-[#2B2823] text-[11px] font-medium text-slate-700 dark:text-slate-200 shrink-0 transition-colors"
        title="查看目标与探索意图队列"
      >
        <ListChecks className="w-3.5 h-3.5" />
        <span>意图 ({totalIntentsCount})</span>
        {goalsCount > 0 && (
          <span className="text-[10px] font-mono text-slate-400">· {goalsCount}目标</span>
        )}
      </button>
    </div>
  );
});
