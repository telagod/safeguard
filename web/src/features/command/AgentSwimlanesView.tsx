import { memo, useState } from "react";
import {
  AlertTriangle,
  ChevronDown,
  ChevronRight,
  Compass,
  Crosshair,
  FileText,
  Gem,
  GitBranch,
  RefreshCw,
  Terminal,
} from "lucide-react";
import { AgentAvatar } from "../../components/AgentAvatar";
import {
  formatDurationMs,
  formatNumber,
  formatTimeAgo,
  getWorkerAccent,
} from "../../lib/format";
import {
  AgentRecord,
  ExplorationNodeItem,
  Task,
  TaskActivityItem,
} from "../../types";
import {
  ComposerContextRef,
  IntentEpochModel,
  SteerTargetInfo,
  WorkerLane,
} from "./timelineModel";

/** Upgraded Worker Swimlanes view organized cleanly by Worker Slot -> Intent Epochs (without narrative chat dump). */
export const AgentSwimlanesView = memo(function AgentSwimlanesView({
  selectedTask,
  currentChatAgent,
  workerLanes,
  workerFilter,
  expandedActivityIds,
  activityDetailCache,
  loadingActivityDetailId,
  onToggleActivityDetail,
  onInspectWorker,
  onInspectNode,
  onTargetWorker,
  onAttachContext,
  onRerunBlockedIntents,
}: {
  selectedTask: Task;
  currentChatAgent?: AgentRecord;
  workerLanes: WorkerLane[];
  workerFilter: string;
  expandedActivityIds: Record<string, boolean>;
  activityDetailCache: Record<number, string>;
  loadingActivityDetailId: number | null;
  onToggleActivityDetail: (rowKey: string, act: TaskActivityItem) => void;
  onInspectWorker: (workerName: string, nodeId?: number | null) => void;
  onInspectNode: (nodeId: number, hint?: ExplorationNodeItem | null) => void;
  onTargetWorker: (target: SteerTargetInfo) => void;
  onAttachContext: (ctx: ComposerContextRef) => void;
  onRerunBlockedIntents: () => void;
}) {
  const [expandedEpochKeys, setExpandedEpochKeys] = useState<
    Record<string, boolean>
  >({});

  if (workerLanes.length === 0) {
    return (
      <div className="pt-4 pb-6 space-y-4">
        <div className="flex items-center gap-3">
          <AgentAvatar
            avatar={currentChatAgent?.avatar || "compass"}
            color={currentChatAgent?.color || "amber"}
            size="md"
          />
          <div className="min-w-0">
            <h3 className="text-[16px] font-semibold text-ink-primary truncate">
              #{selectedTask.id} {selectedTask.title}
            </h3>
            <p className="text-xs text-ink-muted truncate mt-0.5">
              {selectedTask.goal}
            </p>
          </div>
        </div>
        <div className="py-10 text-center text-xs text-ink-muted rounded-xl border border-dashed border-hairline">
          {workerFilter === "all"
            ? "等待 Planner 与 Worker 上报执行步骤..."
            : "当前筛选条件下暂无执行记录"}
        </div>
      </div>
    );
  }

  return (
    <div className="space-y-3">
      <div className="flex items-center justify-between gap-2 px-0.5">
        <span className="sg-kicker">
          职责与意图泳道（{workerLanes.length} 轨道 · 按物理槽位与 Intent Epoch 聚合）
        </span>
        <span className="text-[11px] text-ink-muted">
          点击 #意图 可在右侧打开完整因果节点检查器
        </span>
      </div>

      <div className="grid grid-cols-1 xl:grid-cols-2 gap-3">
        {workerLanes.map((lane) => {
          const accent = getWorkerAccent(lane.worker);
          const id = lane.identity;
          const isPlanner = lane.worker === "planner";
          const spanFull = isPlanner || workerLanes.length === 1;
          const orderedEpochs = [...lane.epochs].reverse(); // newest intent epoch on top

          return (
            <div
              key={lane.worker}
              className={`rounded-xl border border-hairline border-l-[3px] ${
                accent.borderLeft
              } bg-surface p-3.5 flex flex-col gap-2.5 min-w-0 ${
                spanFull ? "xl:col-span-2" : ""
              } ${lane.errorCount > 0 ? "ring-1 ring-rose-500/20" : ""}`}
            >
              {/* Canonical Worker Slot Header */}
              <div className="flex items-start justify-between gap-2 flex-wrap">
                <div className="min-w-0 flex-1 space-y-1">
                  <div className="flex items-center gap-1.5 flex-wrap">
                    <AgentAvatar avatar={id.avatar} color={id.color} size="xs" />
                    <span className="font-mono font-semibold text-[13px] text-ink-primary">
                      {id.displaySlot}
                    </span>
                    <span
                      className={`px-1.5 py-0.5 rounded border text-[10px] font-medium ${accent.badge}`}
                    >
                      @{id.personaName}
                    </span>
                    <span className="text-[10.5px] font-mono text-ink-muted tabular-nums">
                      {lane.rawCount} 步
                      {lane.totalTokens > 0
                        ? ` · ${formatNumber(lane.totalTokens)} tok`
                        : ""}
                      {lane.totalDurationMs > 0
                        ? ` · ${formatDurationMs(lane.totalDurationMs)}`
                        : ""}
                    </span>
                    {lane.isRunning && (
                      <span className="inline-flex items-center gap-1 px-1.5 py-0.5 rounded bg-emerald-500/12 text-emerald-700 dark:text-emerald-300 text-[10px] font-medium">
                        <span className="w-1.5 h-1.5 rounded-full bg-emerald-500 animate-pulse" />
                        运行中
                      </span>
                    )}
                    {lane.errorCount > 0 && (
                      <span className="inline-flex items-center gap-0.5 px-1.5 py-0.5 rounded bg-rose-500/12 text-rose-700 dark:text-rose-300 text-[10px] font-semibold">
                        <AlertTriangle className="w-2.5 h-2.5" />
                        {lane.errorCount} 异常
                      </span>
                    )}
                    {lane.hasAnomaly && (
                      <span className="px-1.5 py-0.5 rounded bg-amber-500/12 text-amber-700 dark:text-amber-300 text-[10px] font-semibold">
                        {isPlanner ? "空转提醒" : "熔断触发"}
                      </span>
                    )}
                  </div>
                </div>

                <div className="flex items-center gap-1 shrink-0">
                  <span className="text-[10.5px] font-mono text-ink-muted mr-1 tabular-nums">
                    {lane.lastTs > 0 ? formatTimeAgo(lane.lastTs) : "—"}
                  </span>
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
                        className="inline-flex items-center gap-1 px-1.5 py-0.5 rounded border border-hairline bg-canvas hover:border-emerald-500 text-[10.5px] text-ink-primary"
                        title={`定向纠偏 ${id.displaySlot}`}
                      >
                        <Crosshair className="w-3 h-3 text-emerald-600 dark:text-emerald-400" />
                        <span>纠偏</span>
                      </button>
                    )}
                  <button
                    type="button"
                    onClick={() =>
                      onInspectWorker(lane.worker, lane.latestNodeId)
                    }
                    className="inline-flex items-center gap-1 px-1.5 py-0.5 rounded border border-hairline bg-canvas hover:bg-subtle text-[10.5px] text-ink-secondary"
                  >
                    <Terminal className="w-3 h-3" />
                    <span>全部轨迹</span>
                  </button>
                </div>
              </div>

              {/* Intent Epoch Cards inside this Worker Lane */}
              {orderedEpochs.length === 0 ? (
                <div className="pl-3 py-2 text-[11.5px] text-ink-muted rounded-lg bg-subtle/40">
                  已在全量历史中统计 {lane.rawCount} 步；更早步骤可通过「全部轨迹」或原始流翻页查看。
                </div>
              ) : (
                <div className="space-y-2">
                  {orderedEpochs.map((ep: IntentEpochModel) => {
                    const epExpanded = Boolean(expandedEpochKeys[ep.key]);
                    const visibleSteps = epExpanded
                      ? ep.condensed
                      : ep.condensed.slice(-4);
                    const hiddenCount = Math.max(
                      0,
                      ep.condensed.length - visibleSteps.length
                    );
                    const showPersona =
                      ep.identity.personaKey !== id.personaKey &&
                      ep.identity.personaKey !== "worker";

                    return (
                      <div
                        key={ep.key}
                        className={`rounded-lg border p-2.5 space-y-2 ${
                          ep.state === "running"
                            ? "border-emerald-500/40 bg-emerald-500/[0.04]"
                            : ep.errorCount > 0 || ep.state === "blocked"
                            ? "border-rose-500/30 bg-rose-500/[0.03]"
                            : "border-hairline bg-subtle/30"
                        }`}
                      >
                        {/* Epoch Header */}
                        <div className="flex items-start justify-between gap-2">
                          <div className="min-w-0 flex-1 space-y-1">
                            <div className="flex items-center gap-1.5 flex-wrap text-[11px]">
                              {ep.nodeId != null ? (
                                <button
                                  type="button"
                                  onClick={() => onInspectNode(ep.nodeId!, ep.intent)}
                                  className="font-mono font-semibold text-ink-primary hover:underline"
                                >
                                  意图 #{ep.nodeId}
                                </button>
                              ) : (
                                <span className="font-mono font-semibold text-ink-secondary">
                                  常规调度段
                                </span>
                              )}
                              <span
                                className={`px-1.5 py-0 rounded text-[9.5px] font-mono ${
                                  ep.state === "running"
                                    ? "bg-emerald-500/15 text-emerald-700 dark:text-emerald-300 font-semibold"
                                    : ep.state === "blocked" || ep.state === "failed"
                                    ? "bg-rose-500/15 text-rose-700 dark:text-rose-300"
                                    : "bg-surface border border-hairline text-ink-muted"
                                }`}
                              >
                                {ep.state}
                              </span>
                              {showPersona && (
                                <span className="px-1.5 py-0 rounded bg-surface border border-hairline text-[9.5px] text-ink-secondary">
                                  @{ep.identity.personaName}
                                </span>
                              )}
                              {ep.producedFactsCount > 0 && (
                                <span className="inline-flex items-center gap-0.5 text-[10px] text-sky-600 dark:text-sky-400">
                                  <FileText className="w-2.5 h-2.5" />
                                  {ep.producedFactsCount}
                                </span>
                              )}
                              {ep.findings.length > 0 && (
                                <span className="inline-flex items-center gap-0.5 text-[10px] text-emerald-600 dark:text-emerald-400 font-semibold">
                                  <Gem className="w-2.5 h-2.5" />
                                  {ep.findings.length}
                                </span>
                              )}
                            </div>

                            <div className="text-[12px] font-medium text-ink-primary break-words">
                              {ep.summary}
                            </div>

                            {ep.anchors.length > 0 && (
                              <div className="flex flex-wrap gap-1 pt-0.5">
                                {ep.anchors.slice(0, 3).map((an) => (
                                  <span
                                    key={`${an.node_id}-${an.asset_id}`}
                                    className="px-1.5 py-0.5 rounded bg-surface border border-hairline font-mono text-[9.5px] text-ink-muted"
                                  >
                                    {an.host}
                                    {an.port ? `:${an.port}` : ""}
                                  </span>
                                ))}
                                {ep.anchors.length > 3 && (
                                  <span className="text-[9.5px] text-ink-muted">
                                    +{ep.anchors.length - 3}
                                  </span>
                                )}
                              </div>
                            )}
                          </div>

                          <div className="flex items-center gap-1 shrink-0">
                            {ep.nodeId != null &&
                              ep.state === "running" &&
                              !isPlanner && (
                                <button
                                  type="button"
                                  onClick={() =>
                                    onTargetWorker({
                                      intentId: ep.nodeId!,
                                      worker: lane.worker,
                                      summary: ep.summary,
                                    })
                                  }
                                  className="px-1.5 py-0.5 rounded border border-hairline bg-surface hover:border-emerald-500 text-[10px] text-ink-primary inline-flex items-center gap-0.5"
                                >
                                  <Crosshair className="w-2.5 h-2.5 text-emerald-600" />
                                  <span>纠偏</span>
                                </button>
                              )}
                            {ep.nodeId != null && (
                              <button
                                type="button"
                                onClick={() => onInspectNode(ep.nodeId!, ep.intent)}
                                className="px-1.5 py-0.5 rounded border border-hairline bg-surface hover:bg-subtle text-[10px] text-ink-muted hover:text-ink-primary"
                              >
                                节点
                              </button>
                            )}
                          </div>
                        </div>

                        {/* Correlated Steer Receipts inside this Epoch */}
                        {ep.steers.map((sr) => {
                          const adopted = sr.applied !== null;
                          return (
                            <div
                              key={sr.key}
                              className={`px-2 py-1.5 rounded-md border text-[11px] flex items-center justify-between gap-2 flex-wrap ${
                                adopted
                                  ? "border-emerald-500/35 bg-emerald-500/10 text-emerald-800 dark:text-emerald-200"
                                  : "border-amber-500/40 bg-amber-500/10 text-amber-800 dark:text-amber-200"
                              }`}
                            >
                              <span className="inline-flex items-center gap-1 min-w-0">
                                <Crosshair className="w-3 h-3 shrink-0" />
                                <span className="truncate font-medium">
                                  纠偏：{sr.instruction}
                                </span>
                              </span>
                              <span className="text-[10px] font-mono shrink-0">
                                {adopted
                                  ? sr.appliedTurn
                                    ? `✓ 第 ${sr.appliedTurn} 轮已注入`
                                    : "✓ 已采纳"
                                  : "⏳ 排队中"}
                              </span>
                            </div>
                          );
                        })}

                        {/* Epoch Condensed Steps */}
                        {ep.condensed.length > 0 && (
                          <div className="pl-2.5 border-l border-hairline space-y-0.5 divide-y divide-hairline/70">
                            {hiddenCount > 0 && (
                              <button
                                type="button"
                                onClick={() =>
                                  setExpandedEpochKeys((prev) => ({
                                    ...prev,
                                    [ep.key]: true,
                                  }))
                                }
                                className="pb-1 text-[10.5px] font-medium text-ink-muted hover:text-ink-primary inline-flex items-center gap-1"
                              >
                                <ChevronRight className="w-3 h-3" />
                                <span>展开更早的 {hiddenCount} 项动作</span>
                              </button>
                            )}
                            {epExpanded && ep.condensed.length > 4 && (
                              <button
                                type="button"
                                onClick={() =>
                                  setExpandedEpochKeys((prev) => ({
                                    ...prev,
                                    [ep.key]: false,
                                  }))
                                }
                                className="pb-1 text-[10.5px] font-medium text-ink-muted hover:text-ink-primary inline-flex items-center gap-1"
                              >
                                <ChevronDown className="w-3 h-3" />
                                <span>仅显示最近 4 项</span>
                              </button>
                            )}
                            {visibleSteps.map((cStep) => {
                              const step = cStep.primaryStep;
                              const rKey = `lane-${cStep.key}`;
                              const cachedDetail =
                                typeof step.id === "number"
                                  ? activityDetailCache[step.id]
                                  : undefined;
                              const effDetail = cachedDetail ?? step.detail ?? "";
                              const hasDet = Boolean(effDetail.trim());
                              const detOpen = Boolean(expandedActivityIds[rKey]);
                              const loadingDet =
                                typeof step.id === "number" &&
                                loadingActivityDetailId === step.id;
                              const isHandoff =
                                step.kind === "handoff_start" ||
                                step.kind === "handoff_done";

                              return (
                                <div
                                  key={rKey}
                                  className="py-1.5 first:pt-0.5 last:pb-0 space-y-1"
                                >
                                  <div className="flex items-start justify-between gap-2">
                                    <div className="flex items-start gap-1.5 min-w-0 flex-1">
                                      {isHandoff ? (
                                        <GitBranch className="w-3 h-3 text-cyan-500 mt-1 shrink-0" />
                                      ) : (
                                        <span
                                          className={`mt-1.5 w-1.5 h-1.5 rounded-full shrink-0 ${
                                            cStep.isError
                                              ? "bg-rose-500"
                                              : "bg-emerald-500/75"
                                          }`}
                                        />
                                      )}
                                      <div className="min-w-0 text-[11.5px] leading-relaxed">
                                        <span className="font-medium text-ink-primary mr-1.5">
                                          {cStep.badge}
                                        </span>
                                        <span className="text-ink-secondary break-words">
                                          {cStep.headline}
                                        </span>
                                      </div>
                                    </div>
                                    <div className="flex items-center gap-1.5 shrink-0 text-[10px] text-ink-muted tabular-nums pt-0.5">
                                      {cStep.durationMs > 0 && (
                                        <span className="font-mono">
                                          {formatDurationMs(cStep.durationMs)}
                                        </span>
                                      )}
                                      <span>{formatTimeAgo(cStep.ts)}</span>
                                      {hasDet && (
                                        <button
                                          type="button"
                                          onClick={() =>
                                            onToggleActivityDetail(rKey, step)
                                          }
                                          className="text-ink-secondary hover:text-ink-primary hover:underline"
                                        >
                                          {loadingDet
                                            ? "加载..."
                                            : detOpen
                                            ? "收起"
                                            : "输出"}
                                        </button>
                                      )}
                                    </div>
                                  </div>
                                  {detOpen && hasDet && (
                                    <pre className="ml-3 p-2 rounded-lg bg-code text-[#F2EFE9] border border-white/10 font-mono text-[10.5px] whitespace-pre-wrap break-all overflow-x-auto max-h-52">
                                      {loadingDet && cachedDetail === undefined
                                        ? "正在加载完整输出..."
                                        : effDetail}
                                    </pre>
                                  )}
                                </div>
                              );
                            })}
                          </div>
                        )}
                      </div>
                    );
                  })}
                </div>
              )}

              {(lane.hasAnomaly || lane.errorCount > 0) && (
                <div className="pt-0.5 flex flex-wrap items-center gap-1.5">
                  <button
                    type="button"
                    onClick={() =>
                      onAttachContext({
                        kind: "goal",
                        label: lane.hasAnomaly
                          ? "换方向追加突破点"
                          : `基于 ${id.displaySlot} 异常调整策略`,
                        prefixText: lane.hasAnomaly
                          ? "当前 Planner 未产出新意图，请切换排查方向并优先深挖高价值资产："
                          : `针对 ${id.displaySlot} 的执行异常，请调整排查方案：`,
                      })
                    }
                    className="sg-btn-secondary text-[11px] py-0.5 px-2"
                  >
                    <Compass className="w-3 h-3" />
                    <span>指示新突破方向</span>
                  </button>
                  <button
                    type="button"
                    onClick={onRerunBlockedIntents}
                    className="sg-btn-secondary text-[11px] py-0.5 px-2"
                  >
                    <RefreshCw className="w-3 h-3" />
                    <span>重跑阻塞意图</span>
                  </button>
                </div>
              )}
            </div>
          );
        })}
      </div>
    </div>
  );
});
