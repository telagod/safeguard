import { memo, useMemo } from "react";
import {
  Activity,
  AlertTriangle,
  CheckCircle2,
  Coins,
  Crosshair,
  Gem,
  Target,
  Zap,
} from "lucide-react";
import { AgentAvatar } from "../AgentAvatar";
import { formatNumber, parseWorkerIdentity } from "../../lib/format";
import { SteerTargetInfo, WorkerLane } from "../../features/command/timelineModel";
import {
  AgentRecord,
  Finding,
  Task,
  TaskGraphOverview,
} from "../../types";

/** Always-visible top Swarm HUD strip surfacing goals, intent frontier, worker slots & funnel health. */
export const SwarmHudStrip = memo(function SwarmHudStrip({
  selectedTask,
  overview,
  workerLanes,
  taskFindings,
  totalFindingCount,
  agents,
  workerFilter,
  activeSteerIntentId,
  onSelectWorkerFilter,
  onInspectWorker,
  onOpenGoals,
  onJumpLootTab,
  onTargetWorker,
}: {
  selectedTask: Task;
  overview: TaskGraphOverview | null;
  workerLanes: WorkerLane[];
  taskFindings: Finding[];
  totalFindingCount: number;
  agents: AgentRecord[];
  workerFilter: string;
  activeSteerIntentId: number | null;
  onSelectWorkerFilter: (slot: string) => void;
  onInspectWorker: (workerName: string, nodeId?: number | null) => void;
  onOpenGoals: () => void;
  onJumpLootTab: () => void;
  onTargetWorker: (target: SteerTargetInfo) => void;
}) {
  const goals = overview?.goals ?? [];
  const intents = overview?.intents ?? [];
  const plannerStats = overview?.planner_stats;

  const { achievedGoals, totalGoals } = useMemo(() => {
    const achieved = goals.filter(
      (g) => g.state === "achieved" || g.state === "done" || g.state === "met"
    ).length;
    return { achievedGoals: achieved, totalGoals: goals.length };
  }, [goals]);

  const frontierCounts = useMemo(() => {
    if (plannerStats) {
      const blocked = intents.filter((i) => i.state === "blocked" || i.state === "failed").length;
      return {
        running: plannerStats.running_intents,
        open: plannerStats.open_intents,
        done: plannerStats.done_intents,
        blocked,
      };
    }
    let running = 0;
    let open = 0;
    let done = 0;
    let blocked = 0;
    for (const it of intents) {
      if (it.state === "running") running++;
      else if (it.state === "open") open++;
      else if (it.state === "done" || it.state === "exhausted") done++;
      else if (it.state === "blocked" || it.state === "failed") blocked++;
    }
    return { running, open, done, blocked };
  }, [intents, plannerStats]);

  const funnelCounts = useMemo(() => {
    let liveP01 = 0;
    let liveOther = 0;
    for (const f of taskFindings) {
      if (f.liveness === "live") {
        if (f.value_tier === "P0" || f.value_tier === "P1") liveP01++;
        else liveOther++;
      }
    }
    return {
      liveP01,
      liveTotal: liveP01 + liveOther,
      total: Math.max(totalFindingCount, taskFindings.length),
    };
  }, [taskFindings, totalFindingCount]);

  const totalTokens = useMemo(
    () => workerLanes.reduce((s, l) => s + l.totalTokens, 0),
    [workerLanes]
  );

  const isTaskRunning =
    selectedTask.status === "running" || selectedTask.status === "settling";

  return (
    <div className="border-b border-hairline bg-subtle/45 px-3 sm:px-5 py-1.5 flex items-center justify-between gap-2 min-w-0 shrink-0">
      {/* Left Fixed Segment: Goals + Intent Frontier + All Reset */}
      <div className="flex items-center gap-1.5 shrink-0">
        {/* Goal Progress Pill */}
        <button
          type="button"
          onClick={onOpenGoals}
          className="h-7 px-2 rounded-md border border-hairline bg-surface hover:border-edge-strong inline-flex items-center gap-1.5 text-[11px] font-medium text-ink-primary shrink-0 transition-colors"
          title="点击查看或追加探索目标、意图队列与约束"
        >
          <Target className="w-3.5 h-3.5 text-emerald-600 dark:text-emerald-400 shrink-0" />
          <span>目标</span>
          <span className="font-mono tabular-nums text-ink-secondary">
            {totalGoals > 0 ? `${achievedGoals}/${totalGoals}` : `R${overview?.round_no ?? selectedTask.round_no ?? 0}`}
          </span>
        </button>

        {/* Intent Frontier Status */}
        <button
          type="button"
          onClick={onOpenGoals}
          className="h-7 px-2 rounded-md border border-hairline bg-surface hover:border-edge-strong hidden md:inline-flex items-center gap-1.5 text-[11px] shrink-0 transition-colors"
          title="探索意图分布：运行中 / 待领取 / 完成 / 阻塞"
        >
          <Activity className="w-3 h-3 text-ink-muted" />
          <span className="font-mono tabular-nums text-emerald-700 dark:text-emerald-300 font-semibold">
            {frontierCounts.running}跑
          </span>
          <span className="text-ink-subtle">/</span>
          <span className="font-mono tabular-nums text-ink-secondary">
            {frontierCounts.open}排
          </span>
          <span className="text-ink-subtle">/</span>
          <span className="font-mono tabular-nums text-ink-muted">
            {frontierCounts.done}完
          </span>
          {frontierCounts.blocked > 0 && (
            <>
              <span className="text-ink-subtle">/</span>
              <span className="font-mono tabular-nums text-rose-600 dark:text-rose-300 font-semibold">
                {frontierCounts.blocked}阻
              </span>
            </>
          )}
        </button>

        <span className="h-4 w-px bg-hairline shrink-0 mx-0.5" />

        {/* All-Agent filter reset */}
        <button
          type="button"
          onClick={() => onSelectWorkerFilter("all")}
          className={`h-7 px-2 rounded-md text-[11px] font-medium whitespace-nowrap shrink-0 transition-colors ${
            workerFilter === "all"
              ? "bg-inverse text-ink-inverse"
              : "bg-surface border border-hairline text-ink-secondary hover:text-ink-primary"
          }`}
        >
          全蜂群 ({workerLanes.length})
        </button>
      </div>

      {/* Middle Scrollable Roster Slot Container (never collides with right badges) */}
      <div className="flex-1 min-w-0 flex items-center gap-1.5 overflow-x-auto no-scrollbar">
        {/* Canonical Agent Roster Chips */}
        {workerLanes.map((lane) => {
          const id =
            lane.identity ?? parseWorkerIdentity(lane.worker, undefined, agents);
          const isActiveFilter = workerFilter === lane.worker;
          const isTargeted =
            lane.activeIntent != null &&
            activeSteerIntentId === lane.activeIntent.id &&
            lane.activeIntent.state === "running";
          const isPlanner = lane.worker === "planner";
          const hasLiveAlert =
            lane.hasAnomaly || lane.activeIntent?.state === "blocked";
          const showPersonaSuffix =
            !isPlanner &&
            !id.isVerifier &&
            !id.isRetester &&
            id.personaKey !== "worker" &&
            id.personaKey !== lane.worker;
          const stepTitle = `${id.displaySlot}${showPersonaSuffix ? ` (${id.personaName})` : ""} · ${lane.rawCount} 步 · ${formatNumber(lane.totalTokens)} tok`;

          return (
            <div
              key={lane.worker}
              className={`inline-flex items-stretch h-7 rounded-md border text-[11px] shrink-0 transition-colors ${
                isTargeted
                  ? "border-emerald-500 bg-emerald-500/12 text-emerald-800 dark:text-emerald-200"
                  : isActiveFilter
                  ? "border-inverse bg-inverse text-ink-inverse"
                  : hasLiveAlert
                  ? "border-amber-500/45 bg-amber-500/8 text-ink-primary"
                  : "border-hairline bg-surface text-ink-primary hover:border-edge-strong"
              }`}
              title={stepTitle}
            >
              <button
                type="button"
                onClick={() =>
                  onSelectWorkerFilter(isActiveFilter ? "all" : lane.worker)
                }
                className="inline-flex items-center gap-1.5 px-2 min-w-0"
              >
                {isPlanner ? (
                  <Zap
                    className={`w-3 h-3 shrink-0 ${
                      isTaskRunning ? "text-amber-500 animate-pulse" : "text-amber-500"
                    }`}
                  />
                ) : (
                  <AgentAvatar
                    avatar={id.avatar}
                    color={id.color}
                    size="xs"
                    className="!w-4 !h-4 !rounded"
                  />
                )}
                <span className="font-mono font-semibold whitespace-nowrap">
                  {id.displaySlot}
                </span>
                {showPersonaSuffix && (
                  <span
                    className={`hidden xl:inline text-[10px] truncate max-w-[78px] ${
                      isActiveFilter ? "opacity-80" : "text-ink-muted"
                    }`}
                  >
                    @{id.personaName}
                  </span>
                )}
                {lane.isRunning && !isPlanner && (
                  <span className="w-1.5 h-1.5 rounded-full bg-emerald-500 animate-pulse shrink-0" />
                )}
                <span
                  className={`font-mono text-[10px] tabular-nums shrink-0 ${
                    isActiveFilter ? "opacity-75" : "text-ink-muted"
                  }`}
                >
                  {lane.rawCount}
                </span>
                {hasLiveAlert && (
                  <AlertTriangle className="w-3 h-3 text-amber-500 shrink-0" />
                )}
              </button>

              {lane.activeIntent &&
                lane.activeIntent.state === "running" &&
                !isPlanner && (
                  <button
                    type="button"
                    onClick={() =>
                      onTargetWorker({
                        intentId: lane.activeIntent!.id,
                        worker: lane.worker,
                        summary: lane.activeIntent!.summary,
                      })
                    }
                    title={`定向纠偏 ${id.displaySlot} (#${lane.activeIntent.id})`}
                    className={`px-1.5 border-l flex items-center justify-center transition-colors ${
                      isActiveFilter
                        ? "border-white/15 hover:bg-white/10"
                        : "border-hairline text-ink-muted hover:text-emerald-600 hover:bg-emerald-500/10"
                    }`}
                  >
                    <Crosshair className="w-3 h-3" />
                  </button>
                )}

              <button
                type="button"
                onClick={() => onInspectWorker(lane.worker, lane.latestNodeId)}
                title={`打开 ${id.displaySlot} 详情检查器`}
                className={`px-1.5 border-l rounded-r-md flex items-center justify-center text-[10px] font-medium transition-colors ${
                  isActiveFilter
                    ? "border-white/15 hover:bg-white/10"
                    : "border-hairline text-ink-muted hover:text-ink-primary hover:bg-subtle"
                }`}
              >
                详
              </button>
            </div>
          );
        })}
      </div>

      {/* Right Summary: Live Loot Funnel + Total Tokens */}
      <div className="flex items-center gap-1.5 shrink-0 pl-2 border-l border-hairline">
        <button
          type="button"
          onClick={onJumpLootTab}
          className={`h-7 px-2 rounded-md border text-[11px] inline-flex items-center gap-1.5 transition-colors ${
            funnelCounts.liveP01 > 0
              ? "border-emerald-500/40 bg-emerald-500/10 text-emerald-700 dark:text-emerald-300 font-semibold"
              : "border-hairline bg-surface text-ink-secondary hover:text-ink-primary"
          }`}
          title="切换至战果验活漏斗工作台"
        >
          {funnelCounts.liveTotal > 0 ? (
            <CheckCircle2 className="w-3.5 h-3.5 text-emerald-600 dark:text-emerald-400 shrink-0" />
          ) : (
            <Gem className="w-3.5 h-3.5 shrink-0" />
          )}
          <span className="font-mono tabular-nums">
            {funnelCounts.liveTotal > 0
              ? `${funnelCounts.liveTotal} LIVE`
              : `${funnelCounts.total} 发现`}
          </span>
        </button>

        {totalTokens > 0 && (
          <span
            className="hidden lg:inline-flex items-center gap-1 h-7 px-2 rounded-md border border-hairline bg-surface text-[10.5px] font-mono tabular-nums text-ink-muted"
            title="本任务全量 Worker 累计 Token 消耗（服务端精确统计）"
          >
            <Coins className="w-3 h-3 shrink-0" />
            <span>{formatNumber(totalTokens)}</span>
          </span>
        )}
      </div>
    </div>
  );
});
