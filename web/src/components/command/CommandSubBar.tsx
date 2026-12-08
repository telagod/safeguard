import { memo } from "react";
import {
  Crosshair,
  LayoutGrid,
  List,
  Pause,
  Play,
  Sparkles,
  Terminal,
  Zap,
} from "lucide-react";
import {
  formatReadableAction,
  formatTimeAgo,
  getWorkerAccent,
  workerOrderWeight,
} from "../../lib/format";
import {
  MissionFeedTab,
  SteerTargetInfo,
} from "../../features/command/timelineModel";
import { MissionAllViewMode } from "../../stores/commandStore";
import { ExplorationNodeItem, Task, TaskActivityItem } from "../../types";
import { SegmentedControl } from "../ui/SegmentedControl";

export const CommandSubBar = memo(function CommandSubBar({
  selectedTask,
  feedTab,
  onTabChange,
  allViewMode,
  onAllViewModeChange,
  messagesCount,
  interventionCount,
  totalFindingCount,
  activitiesCount,
  liveStreamPaused,
  onToggleStreamPaused,
  genReportBusy,
  onGenerateTaskLootReport,
  activityWorkers,
  runningIntents,
  latestByWorker,
  workerStepCounts,
  workerFilter,
  onWorkerFilterChange,
  errorActivityCount,
  activeSteerIntentId,
  onInspectWorker,
  onTargetWorker,
}: {
  selectedTask: Task;
  feedTab: MissionFeedTab;
  onTabChange: (tab: MissionFeedTab) => void;
  allViewMode: MissionAllViewMode;
  onAllViewModeChange: (mode: MissionAllViewMode) => void;
  messagesCount: number;
  interventionCount: number;
  totalFindingCount: number;
  activitiesCount: number;
  liveStreamPaused: boolean;
  onToggleStreamPaused: () => void;
  genReportBusy: boolean;
  onGenerateTaskLootReport: () => void;
  activityWorkers: string[];
  runningIntents: ExplorationNodeItem[];
  latestByWorker: Record<string, TaskActivityItem>;
  workerStepCounts: Record<string, number>;
  workerFilter: string;
  onWorkerFilterChange: (w: string) => void;
  errorActivityCount: number;
  activeSteerIntentId: number | null;
  onInspectWorker: (workerName: string, nodeId?: number | null) => void;
  onTargetWorker: (target: SteerTargetInfo) => void;
}) {
  const isRunning =
    selectedTask.status === "running" || selectedTask.status === "settling";

  const runningByWorker = new Map<string, ExplorationNodeItem>();
  const sortedRunning = [...runningIntents].sort((a, b) => {
    const wa = workerOrderWeight(a.owner || "worker");
    const wb = workerOrderWeight(b.owner || "worker");
    if (wa !== wb) return wa - wb;
    return b.id - a.id;
  });
  for (const it of sortedRunning) {
    const owner = it.owner || "worker";
    if (!runningByWorker.has(owner)) runningByWorker.set(owner, it);
  }

  const showUnifiedSwarmStrip =
    (feedTab === "all" || feedTab === "stream") &&
    (isRunning ||
      activityWorkers.length > 0 ||
      Boolean(latestByWorker.planner));

  return (
    <div className="border-b border-hairline bg-surface/95 backdrop-blur-sm shrink-0">
      {/* Row A: Feed View Tabs + Mode Action */}
      <div className="h-10 px-3 sm:px-5 flex items-center justify-between gap-2">
        <SegmentedControl
          size="xs"
          tone="inverse"
          value={feedTab}
          onChange={onTabChange}
          ariaLabel="任务视图过滤"
          options={[
            { value: "all", label: "全部战情" },
            {
              value: "chat",
              label: "对话与干预",
              count:
                interventionCount > 0
                  ? messagesCount + interventionCount
                  : messagesCount,
            },
            { value: "loot", label: "战利品", count: totalFindingCount },
            { value: "stream", label: "终端流", count: activitiesCount },
          ]}
        />

        <div className="flex items-center gap-1.5 shrink-0">
          {feedTab === "all" && (
            <SegmentedControl
              size="xs"
              value={allViewMode}
              onChange={onAllViewModeChange}
              ariaLabel="全览视图模式"
              options={[
                {
                  value: "lanes",
                  label: "分栏",
                  icon: <LayoutGrid className="w-3 h-3" />,
                  title: "每个 Agent 独立分栏展示，避免多 Agent 步骤交错混乱",
                },
                {
                  value: "timeline",
                  label: "时间线",
                  icon: <List className="w-3 h-3" />,
                  title: "按时间先后合并展示所有动态",
                },
              ]}
            />
          )}

          {feedTab === "stream" && (
            <button
              type="button"
              onClick={onToggleStreamPaused}
              className={`sg-btn-secondary h-7 text-[11px] py-0 px-2.5 ${
                liveStreamPaused
                  ? "border-amber-500/40 text-amber-700 dark:text-amber-300"
                  : ""
              }`}
            >
              {liveStreamPaused ? (
                <>
                  <Play className="w-3 h-3" />
                  <span>恢复实时</span>
                </>
              ) : (
                <>
                  <Pause className="w-3 h-3" />
                  <span>暂停滚屏</span>
                </>
              )}
            </button>
          )}

          {feedTab === "loot" && (
            <button
              type="button"
              disabled={genReportBusy}
              onClick={onGenerateTaskLootReport}
              className="sg-btn-primary h-7 text-xs py-0 px-2.5"
            >
              <Sparkles className="w-3.5 h-3.5" />
              <span>
                {genReportBusy ? "实测生成中..." : "复测候选并生成明文简报"}
              </span>
            </button>
          )}
        </div>
      </div>

      {/* Row B: Unified Active Swarm & Worker Filter Strip */}
      {showUnifiedSwarmStrip && (
        <div className="px-3 sm:px-5 py-1.5 border-t border-hairline bg-subtle/45 flex items-center gap-1.5 overflow-x-auto no-scrollbar">
          <button
            type="button"
            onClick={() => onWorkerFilterChange("all")}
            className={`h-7 px-2.5 rounded-md text-[11px] font-medium whitespace-nowrap shrink-0 transition-colors ${
              workerFilter === "all"
                ? "bg-inverse text-ink-inverse"
                : "bg-surface border border-hairline text-ink-secondary hover:bg-subtle hover:text-ink-primary"
            }`}
          >
            全部 Agent ({activityWorkers.length})
          </button>

          {activityWorkers.map((w) => {
            const isPlanner = w === "planner";
            const accent = getWorkerAccent(w);
            const runningIntent = runningByWorker.get(w);
            const isRunningW =
              Boolean(runningIntent) || (isPlanner && isRunning);
            const act = latestByWorker[w];
            const readable = act ? formatReadableAction(act) : null;
            const cnt = workerStepCounts[w] ?? 0;
            const active = workerFilter === w;
            const isTargeted =
              runningIntent != null &&
              activeSteerIntentId === runningIntent.id;
            const snippet = readable?.headline || runningIntent?.summary || "";

            return (
              <div
                key={w}
                className={`inline-flex items-stretch h-7 rounded-md border text-[11px] shrink-0 max-w-[260px] transition-colors ${
                  isTargeted
                    ? "border-emerald-500 bg-emerald-500/12 text-emerald-800 dark:text-emerald-200"
                    : active
                    ? "border-inverse bg-inverse text-ink-inverse"
                    : "border-hairline bg-surface text-ink-primary hover:border-edge-strong"
                }`}
              >
                <button
                  type="button"
                  onClick={() => onWorkerFilterChange(active ? "all" : w)}
                  className="inline-flex items-center gap-1.5 px-2 min-w-0"
                  title={
                    snippet
                      ? `${w}${runningIntent ? ` #${runningIntent.id}` : ""} · ${snippet}`
                      : `按 ${w} 过滤`
                  }
                >
                  {isPlanner ? (
                    <Zap
                      className={`w-3 h-3 shrink-0 ${
                        active ? "text-amber-400" : "text-amber-500"
                      }`}
                    />
                  ) : (
                    <span
                      className={`w-1.5 h-1.5 rounded-full shrink-0 ${accent.dot} ${
                        isRunningW ? "animate-pulse" : ""
                      }`}
                    />
                  )}
                  <span className="font-mono font-semibold shrink-0">{w}</span>
                  {runningIntent && (
                    <span
                      className={`font-mono text-[10px] shrink-0 ${
                        active ? "opacity-80" : "text-ink-muted"
                      }`}
                    >
                      #{runningIntent.id}
                    </span>
                  )}
                  {snippet && (
                    <span
                      className={`hidden md:inline truncate max-w-[115px] text-[10.5px] ${
                        active ? "opacity-80" : "text-ink-muted"
                      }`}
                    >
                      · {snippet}
                    </span>
                  )}
                  {cnt > 0 && (
                    <span
                      className={`font-mono text-[10px] tabular-nums shrink-0 ${
                        active ? "opacity-75" : "text-ink-muted"
                      }`}
                    >
                      {cnt}
                    </span>
                  )}
                  {act && isRunningW && (
                    <span
                      className={`hidden xl:inline font-mono text-[9.5px] tabular-nums shrink-0 ${
                        active ? "opacity-65" : "text-ink-subtle"
                      }`}
                    >
                      {formatTimeAgo(act.created_at)}
                    </span>
                  )}
                </button>

                {runningIntent && !isPlanner && (
                  <button
                    type="button"
                    onClick={() =>
                      onTargetWorker({
                        intentId: runningIntent.id,
                        worker: w,
                        summary: runningIntent.summary,
                      })
                    }
                    aria-label={`纠偏 ${w} #${runningIntent.id}`}
                    title={`定向纠偏 ${w} (#${runningIntent.id})`}
                    className={`px-1.5 flex items-center justify-center border-l transition-colors ${
                      active
                        ? "border-white/15 hover:bg-white/10"
                        : "border-hairline hover:bg-emerald-500/10 hover:text-emerald-600 dark:hover:text-emerald-300"
                    } ${isTargeted ? "bg-emerald-600 text-white" : ""}`}
                  >
                    <Crosshair className="w-3 h-3" />
                  </button>
                )}

                <button
                  type="button"
                  onClick={() =>
                    onInspectWorker(w, runningIntent?.id ?? null)
                  }
                  aria-label={`查看 ${w} 详情`}
                  title={`查看 ${w} 详细轨迹`}
                  className={`px-1.5 flex items-center justify-center border-l rounded-r-md transition-colors ${
                    active
                      ? "border-white/15 hover:bg-white/10"
                      : "border-hairline text-ink-muted hover:text-ink-primary hover:bg-subtle"
                  }`}
                >
                  <Terminal className="w-3 h-3" />
                </button>
              </div>
            );
          })}

          {errorActivityCount > 0 && (
            <button
              type="button"
              onClick={() =>
                onWorkerFilterChange(
                  workerFilter === "errors" ? "all" : "errors"
                )
              }
              className={`h-7 px-2.5 rounded-md text-[11px] font-medium whitespace-nowrap shrink-0 transition-colors ${
                workerFilter === "errors"
                  ? "bg-rose-600 text-white"
                  : "bg-rose-500/10 text-rose-700 dark:text-rose-300 border border-rose-500/25 hover:bg-rose-500/15"
              }`}
            >
              仅异常 ({errorActivityCount})
            </button>
          )}
        </div>
      )}
    </div>
  );
});
