import { memo, useMemo, useState } from "react";
import {
  AlertTriangle,
  ChevronDown,
  ChevronRight,
  Compass,
  Crosshair,
  Gem,
  MessageSquare,
  Play,
  RefreshCw,
  Terminal,
} from "lucide-react";
import { AgentAvatar } from "../../components/AgentAvatar";
import {
  formatDateTime,
  formatTimeAgo,
  getWorkerAccent,
  RISK_BADGE,
} from "../../lib/format";
import {
  AgentRecord,
  ConversationMessage,
  Finding,
  Task,
  TaskActivityItem,
} from "../../types";
import { ChatMessageItem } from "./ChatMessageItem";
import {
  ComposerContextRef,
  SteerTargetInfo,
  TimelineBlock,
  WorkerLane,
} from "./timelineModel";

export const AgentSwimlanesView = memo(function AgentSwimlanesView({
  selectedTask,
  currentChatAgent,
  currentChatAgentKey,
  narrativeBlocks,
  workerLanes,
  taskFindings,
  workerFilter,
  retestingFid,
  copiedSecretKey,
  expandedActivityIds,
  activityDetailCache,
  loadingActivityDetailId,
  onToggleActivityDetail,
  onInspectWorker,
  onTargetWorker,
  onAttachContext,
  onRerunBlockedIntents,
  onRetestFinding,
  onStartFindingChat,
  onCopyPlain,
  messages = [],
  convRunning = false,
  onWithdrawMessage,
  onRewindToMessage,
}: {
  selectedTask: Task;
  currentChatAgent?: AgentRecord;
  currentChatAgentKey: string;
  narrativeBlocks: TimelineBlock[];
  workerLanes: WorkerLane[];
  taskFindings: Finding[];
  workerFilter: string;
  retestingFid: number | null;
  copiedSecretKey: string | null;
  expandedActivityIds: Record<string, boolean>;
  activityDetailCache: Record<number, string>;
  loadingActivityDetailId: number | null;
  onToggleActivityDetail: (rowKey: string, act: TaskActivityItem) => void;
  onInspectWorker: (workerName: string, nodeId?: number | null) => void;
  onTargetWorker: (target: SteerTargetInfo) => void;
  onAttachContext: (ctx: ComposerContextRef) => void;
  onRerunBlockedIntents: () => void;
  onRetestFinding: (fid: number) => void;
  onStartFindingChat?: (findings: Finding[]) => void;
  onCopyPlain: (key: string, text: string) => void;
  messages?: ConversationMessage[];
  convRunning?: boolean;
  onWithdrawMessage?: (msg: ConversationMessage) => void;
  onRewindToMessage?: (msg: ConversationMessage) => void;
}) {
  const [expandedLaneKeys, setExpandedLaneKeys] = useState<
    Record<string, boolean>
  >({});

  const messageOrderById = useMemo(() => {
    const map = new Map<number, number>();
    messages.forEach((m, idx) => map.set(m.id, idx));
    return map;
  }, [messages]);

  return (
    <div className="space-y-4">
      {narrativeBlocks.length > 0 && (
        <div className="space-y-3">
          <div className="sg-kicker px-0.5">
            人机协同与战果里程碑 ({narrativeBlocks.length})
          </div>
          {narrativeBlocks.map((block) => {
            if (block.kind === "message") {
              const idx = messageOrderById.get(block.message.id);
              const total = messages.length;
              const isLastMessage =
                idx !== undefined ? idx === total - 1 : false;
              const laterMessageCount =
                idx !== undefined ? Math.max(0, total - 1 - idx) : 0;
              return (
                <ChatMessageItem
                  key={block.key}
                  message={block.message}
                  agent={currentChatAgent}
                  agentFallbackName={currentChatAgentKey}
                  onCopy={(txt) =>
                    onCopyPlain(`msg-${block.message.id}`, txt)
                  }
                  copied={copiedSecretKey === `msg-${block.message.id}`}
                  isLastMessage={isLastMessage}
                  laterMessageCount={laterMessageCount}
                  convRunning={convRunning}
                  onWithdraw={onWithdrawMessage}
                  onRewindTo={onRewindToMessage}
                />
              );
            }
            if (block.kind === "steer_receipt") {
              const adopted = block.applied !== null;
              return (
                <div key={block.key} className="flex justify-end min-w-0">
                  <div
                    className={`max-w-[90%] sm:max-w-[80%] rounded-2xl rounded-br-md border px-3.5 py-2.5 text-xs space-y-1.5 ${
                      adopted
                        ? "border-emerald-500/35 bg-emerald-500/10 dark:bg-emerald-500/15"
                        : "border-amber-500/40 bg-amber-500/10 dark:bg-amber-500/15"
                    }`}
                  >
                    <div className="flex items-center justify-between gap-2 flex-wrap">
                      <span className="inline-flex items-center gap-1.5 font-mono font-semibold text-ink-primary">
                        <Crosshair className="w-3.5 h-3.5 text-emerald-600 dark:text-emerald-400" />
                        <span>
                          定向纠偏 → {block.worker}
                          {block.nodeId ? ` (#${block.nodeId})` : ""}
                        </span>
                      </span>
                      <span className="text-[10.5px] text-ink-muted">
                        {formatDateTime(block.ts)}
                      </span>
                    </div>
                    <div className="text-[13px] text-ink-primary whitespace-pre-wrap break-words">
                      {block.instruction}
                    </div>
                    <div
                      className={`inline-flex items-center gap-1.5 text-[11px] font-medium ${
                        adopted
                          ? "text-emerald-700 dark:text-emerald-300"
                          : "text-amber-700 dark:text-amber-300"
                      }`}
                    >
                      <span
                        className={`w-1.5 h-1.5 rounded-full ${
                          adopted
                            ? "bg-emerald-500"
                            : "bg-amber-500 animate-pulse"
                        }`}
                      />
                      <span>
                        {adopted
                          ? block.applied?.summary || "✓ 已采纳并注入推理"
                          : "⏳ 已排入队列，等待本轮工具返回后注入"}
                      </span>
                    </div>
                  </div>
                </div>
              );
            }
            if (block.kind === "directive") {
              return (
                <div key={block.key} className="flex justify-end min-w-0">
                  <div className="max-w-[90%] sm:max-w-[80%] rounded-2xl rounded-br-md border border-edge bg-subtle px-3.5 py-2.5 text-xs space-y-1">
                    <div className="flex items-center justify-between gap-2 text-[11px] text-ink-muted">
                      <span className="inline-flex items-center gap-1 font-medium text-ink-secondary">
                        <Compass className="w-3.5 h-3.5" />
                        <span>战略指令 / 续跑</span>
                      </span>
                      <span>{formatDateTime(block.ts)}</span>
                    </div>
                    <div className="text-[13px] text-ink-primary whitespace-pre-wrap break-words">
                      {block.detail || block.headline}
                    </div>
                  </div>
                </div>
              );
            }
            if (block.kind === "milestone") {
              const sev = RISK_BADGE[block.severity] || RISK_BADGE.info;
              const matchedFinding = taskFindings.find(
                (f) => f.id === block.findingId
              );
              return (
                <div
                  key={block.key}
                  className="rounded-xl border border-emerald-500/35 bg-emerald-500/5 dark:bg-emerald-500/10 p-3 text-xs flex items-center justify-between gap-2 flex-wrap"
                >
                  <div className="flex items-center gap-2 min-w-0 flex-1">
                    <Gem className="w-4 h-4 text-emerald-600 dark:text-emerald-400 shrink-0" />
                    <span
                      className={`px-1.5 py-0.5 rounded border text-[10px] shrink-0 ${sev.cls}`}
                    >
                      {sev.label}
                    </span>
                    <span className="font-semibold text-ink-primary truncate">
                      发现 #{block.findingId} · {block.title}
                    </span>
                  </div>
                  <div className="flex items-center gap-1.5 shrink-0 flex-wrap">
                    {onStartFindingChat && (
                      <button
                        type="button"
                        onClick={() =>
                          onStartFindingChat([
                            matchedFinding ?? {
                              id: block.findingId,
                              task_id: selectedTask.id,
                              node_id: null,
                              asset_id: null,
                              title: block.title,
                              severity: block.severity,
                              vuln_type: "finding",
                              status: "open",
                              summary: block.title,
                              evidence: {},
                              report_md: "",
                              created_at: block.ts,
                              updated_at: block.ts,
                            },
                          ])
                        }
                        className="sg-btn-primary text-[11px] py-1 px-2"
                      >
                        <MessageSquare className="w-3 h-3" />
                        <span>专项对话</span>
                      </button>
                    )}
                    <button
                      type="button"
                      onClick={() => onRetestFinding(block.findingId)}
                      disabled={retestingFid === block.findingId}
                      className="sg-btn-secondary text-[11px] py-1 px-2"
                    >
                      <Play className="w-3 h-3" />
                      <span>
                        {retestingFid === block.findingId ? "复测中..." : "实测复测"}
                      </span>
                    </button>
                  </div>
                </div>
              );
            }
            return null;
          })}
        </div>
      )}

      {/* Per-Agent Swimlanes Board */}
      {workerLanes.length === 0 && narrativeBlocks.length === 0 ? (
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
      ) : workerLanes.length > 0 ? (
        <div className="space-y-3">
          <div className="flex items-center justify-between gap-2 px-0.5">
            <span className="sg-kicker">
              多 Agent 协同泳道（{workerLanes.length} 个节点）
            </span>
            <span className="text-[11px] text-ink-muted">
              每个 Agent 独立聚合步骤，点击「详情」查看完整时间轴
            </span>
          </div>

          <div className="grid grid-cols-1 xl:grid-cols-2 gap-3">
            {workerLanes.map((lane) => {
              const accent = getWorkerAccent(lane.worker);
              const isPlanner = lane.worker === "planner";
              const spanFull = isPlanner || workerLanes.length === 1;
              const laneExpanded = Boolean(expandedLaneKeys[lane.worker]);
              const visibleSteps = laneExpanded
                ? lane.condensed
                : lane.condensed.slice(-4);
              const hiddenStepCount = Math.max(
                0,
                lane.condensed.length - visibleSteps.length
              );

              return (
                <div
                  key={lane.worker}
                  className={`rounded-xl border border-hairline border-l-[3px] ${accent.borderLeft} bg-surface p-3.5 flex flex-col gap-2.5 min-w-0 ${
                    spanFull ? "xl:col-span-2" : ""
                  } ${lane.errorCount > 0 ? "ring-1 ring-rose-500/20" : ""}`}
                >
                  <div className="flex items-start justify-between gap-2">
                    <div className="min-w-0 flex-1 space-y-1">
                      <div className="flex items-center gap-1.5 flex-wrap">
                        <span
                          className={`w-2 h-2 rounded-full shrink-0 ${accent.dot} ${
                            lane.isRunning ? "animate-pulse" : ""
                          }`}
                        />
                        <span className="font-mono font-semibold text-[13px] text-ink-primary">
                          {lane.worker}
                        </span>
                        <span
                          className={`px-1.5 py-0.5 rounded border text-[10px] font-medium ${accent.badge}`}
                        >
                          {accent.roleLabel}
                        </span>
                        {lane.activeIntent && (
                          <span className="px-1.5 py-0.5 rounded bg-subtle font-mono text-[10px] text-ink-secondary">
                            意图 #{lane.activeIntent.id} · {lane.activeIntent.state}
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
                            空转提醒
                          </span>
                        )}
                      </div>

                      {lane.activeIntent?.summary && (
                        <div
                          className="text-[12px] font-medium text-ink-secondary line-clamp-2 pl-3.5"
                          title={lane.activeIntent.summary}
                        >
                          {lane.activeIntent.summary}
                        </div>
                      )}
                    </div>

                    <div className="flex items-center gap-1 shrink-0">
                      <span className="text-[10.5px] font-mono text-ink-muted mr-1 tabular-nums">
                        {lane.lastTs > 0 ? formatTimeAgo(lane.lastTs) : "运行中"}
                      </span>
                      {lane.latestNodeId && !isPlanner && (
                        <button
                          type="button"
                          onClick={() =>
                            onTargetWorker({
                              intentId: lane.latestNodeId!,
                              worker: lane.worker,
                              summary:
                                lane.activeIntent?.summary ||
                                lane.condensed[lane.condensed.length - 1]
                                  ?.headline ||
                                "",
                            })
                          }
                          className="inline-flex items-center gap-1 px-1.5 py-0.5 rounded border border-hairline bg-canvas hover:border-emerald-500 text-[10.5px] text-ink-primary"
                          title={`定向纠偏 ${lane.worker}`}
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
                        <span>详情</span>
                      </button>
                    </div>
                  </div>

                  {lane.condensed.length === 0 ? (
                    <div className="pl-3.5 py-1 text-[11.5px] text-ink-muted">
                      已认领意图，正在初始化工具调用...
                    </div>
                  ) : (
                    <div className="pl-3.5 border-l border-hairline ml-1 space-y-0.5 divide-y divide-hairline">
                      {hiddenStepCount > 0 && (
                        <button
                          type="button"
                          onClick={() =>
                            setExpandedLaneKeys((prev) => ({
                              ...prev,
                              [lane.worker]: true,
                            }))
                          }
                          className="pb-1.5 text-[11px] font-medium text-ink-muted hover:text-ink-primary inline-flex items-center gap-1"
                        >
                          <ChevronRight className="w-3 h-3" />
                          <span>展开更早的 {hiddenStepCount} 项动作</span>
                        </button>
                      )}
                      {laneExpanded && lane.condensed.length > 4 && (
                        <button
                          type="button"
                          onClick={() =>
                            setExpandedLaneKeys((prev) => ({
                              ...prev,
                              [lane.worker]: false,
                            }))
                          }
                          className="pb-1.5 text-[11px] font-medium text-ink-muted hover:text-ink-primary inline-flex items-center gap-1"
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
                        return (
                          <div
                            key={rKey}
                            className="py-1.5 first:pt-0.5 last:pb-0 space-y-1.5"
                          >
                            <div className="flex items-start justify-between gap-2">
                              <div className="flex items-start gap-2 min-w-0 flex-1">
                                <span
                                  className={`mt-1.5 w-1.5 h-1.5 rounded-full shrink-0 ${
                                    cStep.isError
                                      ? "bg-rose-500"
                                      : "bg-emerald-500/75"
                                  }`}
                                />
                                <div className="min-w-0 text-[12px] leading-relaxed">
                                  <span className="font-medium text-ink-primary mr-1.5">
                                    {cStep.badge}
                                  </span>
                                  <span className="text-ink-secondary break-words">
                                    {cStep.headline}
                                  </span>
                                </div>
                              </div>
                              <div className="flex items-center gap-1.5 shrink-0 text-[10px] text-ink-muted pt-0.5">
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
                              <pre className="ml-3.5 p-2 rounded-lg bg-code text-[#F2EFE9] border border-white/10 font-mono text-[10.5px] whitespace-pre-wrap break-all overflow-x-auto max-h-52">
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

                  {(lane.hasAnomaly || lane.errorCount > 0) && (
                    <div className="pt-1 flex flex-wrap items-center gap-1.5">
                      <button
                        type="button"
                        onClick={() =>
                          onAttachContext({
                            kind: "goal",
                            label: lane.hasAnomaly
                              ? "换方向追加突破点"
                              : `基于 ${lane.worker} 异常调整策略`,
                            prefixText: lane.hasAnomaly
                              ? "当前 Planner 未产出新意图，请切换排查方向并优先深挖高价值资产："
                              : `针对 ${lane.worker} 的执行异常，请调整排查方案：`,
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
      ) : null}
    </div>
  );
});
