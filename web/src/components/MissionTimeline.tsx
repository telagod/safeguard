import { memo, useCallback, useEffect, useMemo, useRef, useState } from "react";
import { AlertTriangle, ArrowDown, Gem, RotateCcw, Undo2, X } from "lucide-react";
import {
  classifyFinding,
  extractValuationChips,
} from "../lib/findingTaxonomy";
import { parseWorkerIdentity } from "../lib/format";
import { ScoredAsset } from "../lib/priority";
import { loadOlderTaskActivities } from "../hooks/useCommandData";
import { ConvSendingMeta, useCommandStore } from "../stores/commandStore";
import {
  ActionReport,
  AgentRecord,
  Asset,
  ConversationMessage,
  ExplorationNodeItem,
  Finding,
  PageId,
  Task,
  TaskActivityItem,
  TaskGraphOverview,
} from "../types";
import { CommandSubBar } from "./command/CommandSubBar";
import { InlineApprovalGate } from "./command/InlineApprovalGate";
import { SwarmHudStrip } from "./command/SwarmHudStrip";
import { AgentSwimlanesView } from "../features/command/AgentSwimlanesView";
import { ThinkingBanner } from "../features/command/ChatMessageItem";
import { CommandHomeEmpty } from "../features/command/CommandHomeEmpty";
import { ExplorationGraphView } from "../features/command/ExplorationGraphView";
import { RawStreamView } from "../features/command/RawStreamView";
import { SwarmWaterfallView } from "../features/command/SwarmWaterfallView";
import { TaskLootWorkbench } from "../features/command/TaskLootWorkbench";
import {
  buildTimelineBlocks,
  buildWorkerLanes,
  ComposerContextRef,
  LiveFindingMilestone,
  MissionFeedTab,
  SteerTargetInfo,
} from "../features/command/timelineModel";
import { UnifiedTimelineView } from "../features/command/UnifiedTimelineView";

export type { MissionFeedTab, LiveFindingMilestone, ComposerContextRef };

/** Command Center primary viewport orchestrating Swarm HUD, HITL gate, flagship visualizations, chat, and loot. */
export const MissionTimeline = memo(function MissionTimeline({
  selectedTask,
  overview = null,
  agents = [],
  messages,
  currentChatAgent,
  currentChatAgentKey,
  activities,
  intents = [],
  liveMilestones,
  taskFindings,
  taskReports,
  totalFindingCount,
  loadingLoot,
  retestingFid,
  genReportBusy,
  expandedActivityIds,
  activityDetailCache,
  loadingActivityDetailId,
  onToggleActivityDetail,
  onInspectWorker,
  onInspectNode,
  onOpenGoals,
  selectedInspectNodeId = null,
  onTargetWorker,
  onAttachContext,
  onRerunBlockedIntents,
  onRetestFinding,
  onGenerateTaskLootReport,
  onSendQuickPrompt,
  quickPrompts,
  onNavigate,
  copiedSecretKey,
  onCopyPlain,
  notify,
  sendingOrContinuing,
  sendingMeta = null,
  activeConvId = null,
  onStopConversation,
  onRetryConversation,
  onRollbackMessage,
  canSyncBriefing = false,
  syncingBriefing = false,
  onSyncBriefing,
  boundFindings = [],
  onStartFindingChat,
  onRemoveBoundFinding,
  runningTasks = [],
  highPriorityAssets = [],
  loadingHighPriority = false,
  dispatchingAssetId = null,
  onSelectTask,
  onDispatchHighPriorityAsset,
  onJumpHighPriorityAssets,
}: {
  selectedTask: Task | null;
  overview?: TaskGraphOverview | null;
  agents?: AgentRecord[];
  messages: ConversationMessage[];
  currentChatAgent?: AgentRecord;
  currentChatAgentKey: string;
  activities: TaskActivityItem[];
  intents?: ExplorationNodeItem[];
  liveMilestones: LiveFindingMilestone[];
  taskFindings: Finding[];
  taskReports: ActionReport[];
  totalFindingCount: number;
  loadingLoot: boolean;
  retestingFid: number | null;
  genReportBusy: boolean;
  expandedActivityIds: Record<string, boolean>;
  activityDetailCache: Record<number, string>;
  loadingActivityDetailId: number | null;
  onToggleActivityDetail: (rowKey: string, act: TaskActivityItem) => void;
  onInspectWorker: (workerName: string, nodeId?: number | null) => void;
  onInspectNode?: (nodeId: number, hint?: ExplorationNodeItem | null) => void;
  onOpenGoals?: () => void;
  selectedInspectNodeId?: number | null;
  onTargetWorker: (target: SteerTargetInfo) => void;
  onAttachContext: (ctx: ComposerContextRef) => void;
  onRerunBlockedIntents: () => void;
  onRetestFinding: (fid: number) => void;
  onGenerateTaskLootReport: () => void;
  onSendQuickPrompt: (prompt: string) => void;
  quickPrompts: string[];
  onNavigate: (p: PageId) => void;
  copiedSecretKey: string | null;
  onCopyPlain: (key: string, text: string) => void;
  notify?: (kind: "success" | "error" | "info", msg: string) => void;
  sendingOrContinuing: boolean;
  sendingMeta?: ConvSendingMeta | null;
  activeConvId?: number | null;
  onStopConversation?: () => void;
  onRetryConversation?: () => void;
  onRollbackMessage?: (req: {
    message: ConversationMessage;
    inclusive: boolean;
    restoreToComposer: boolean;
  }) => void;
  canSyncBriefing?: boolean;
  syncingBriefing?: boolean;
  onSyncBriefing?: () => void;
  boundFindings?: Finding[];
  onStartFindingChat?: (findings: Finding[]) => void;
  onRemoveBoundFinding?: (findingId: number) => void;
  runningTasks?: Task[];
  highPriorityAssets?: ScoredAsset[];
  loadingHighPriority?: boolean;
  dispatchingAssetId?: number | null;
  onSelectTask?: (tid: number, status?: string) => void;
  onDispatchHighPriorityAsset?: (asset: Asset) => void;
  onJumpHighPriorityAssets?: () => void;
}) {
  const feedTab = useCommandStore((s) => s.feedTab);
  const setFeedTab = useCommandStore((s) => s.setFeedTab);
  const allViewMode = useCommandStore((s) => s.allViewMode);
  const setAllViewMode = useCommandStore((s) => s.setAllViewMode);
  const workerFilter = useCommandStore((s) => s.workerFilter);
  const setWorkerFilter = useCommandStore((s) => s.setWorkerFilter);
  const liveStreamPaused = useCommandStore((s) => s.liveStreamPaused);
  const setLiveStreamPaused = useCommandStore((s) => s.setLiveStreamPaused);
  const steerTarget = useCommandStore((s) => s.steerTarget);
  const scrollTriggerToken = useCommandStore((s) => s.scrollTriggerToken);

  const scrollContainerRef = useRef<HTMLDivElement | null>(null);
  const bottomSentinelRef = useRef<HTMLDivElement | null>(null);
  const isNearBottomRef = useRef(true);
  const [unseenCount, setUnseenCount] = useState(0);
  const prevSignalCountRef = useRef(0);
  const [loadingOlder, setLoadingOlder] = useState(false);
  const [hasMoreOlderByTask, setHasMoreOlderByTask] = useState<
    Record<number, boolean>
  >({});

  const intentById = useMemo(() => {
    const map = new Map<number, ExplorationNodeItem>();
    for (const it of intents) map.set(it.id, it);
    return map;
  }, [intents]);

  const runningWorkerSet = useMemo(() => {
    const set = new Set<string>();
    for (const it of intents) {
      if (it.state === "running" && it.owner) {
        set.add(parseWorkerIdentity(it.owner, undefined, agents).slotId);
      }
    }
    return set;
  }, [intents, agents]);

  const runningIntents = useMemo(
    () => intents.filter((it) => it.state === "running"),
    [intents]
  );

  const { timelineBlocks, interventionCount } = useMemo(
    () =>
      buildTimelineBlocks({
        activities,
        messages,
        liveMilestones,
        taskFindings,
        feedTab,
        agents,
      }),
    [activities, messages, liveMilestones, taskFindings, feedTab, agents]
  );

  // Full roster lanes for HUD strip (unfiltered) vs filtered lanes for Swimlanes view
  const hudWorkerLanes = useMemo(
    () =>
      buildWorkerLanes({
        activities,
        intents,
        intentById,
        runningWorkerSet,
        taskStatus: selectedTask?.status,
        workerFilter: "all",
        overview,
        taskFindings,
        agents,
      }),
    [
      activities,
      intents,
      intentById,
      runningWorkerSet,
      selectedTask?.status,
      overview,
      taskFindings,
      agents,
    ]
  );

  const workerLanes = useMemo(() => {
    if (workerFilter === "all") return hudWorkerLanes;
    if (workerFilter === "errors") {
      return hudWorkerLanes.filter((l) => l.errorCount > 0 || l.hasAnomaly);
    }
    const filterSlot = parseWorkerIdentity(workerFilter, undefined, agents).slotId;
    return hudWorkerLanes.filter(
      (l) => l.worker === filterSlot || l.worker === workerFilter
    );
  }, [hudWorkerLanes, workerFilter, agents]);

  const filteredStreamActivities = useMemo(() => {
    if (workerFilter === "all") return activities;
    if (workerFilter === "errors") {
      return activities.filter(
        (a) => Boolean(a.is_error) || a.kind === "planner_idle"
      );
    }
    const filterSlot = parseWorkerIdentity(workerFilter, undefined, agents).slotId;
    return activities.filter((a) => {
      const slot = parseWorkerIdentity(a.worker, a.agent_key, agents).slotId;
      return a.worker === workerFilter || slot === filterSlot;
    });
  }, [activities, workerFilter, agents]);

  const handleLoadOlder = useCallback(async () => {
    if (!selectedTask || loadingOlder) return;
    setLoadingOlder(true);
    try {
      const res = await loadOlderTaskActivities(selectedTask.id);
      setHasMoreOlderByTask((prev) => ({
        ...prev,
        [selectedTask.id]: res.hasMore,
      }));
      if (res.fetched === 0) {
        notify?.("info", "已加载至该任务最早一条执行记录");
      }
    } catch {
      notify?.("error", "加载更早执行记录失败");
    } finally {
      setLoadingOlder(false);
    }
  }, [selectedTask, loadingOlder, notify]);

  const handleInspectNodeSafe = useCallback(
    (nid: number, hint?: ExplorationNodeItem | null) => {
      if (onInspectNode) {
        onInspectNode(nid, hint);
      } else {
        const it = intentById.get(nid) ?? hint;
        onInspectWorker(it?.owner || "worker", nid);
      }
    },
    [onInspectNode, intentById, onInspectWorker]
  );

  const handleScroll = () => {
    const el = scrollContainerRef.current;
    if (!el) return;
    const distFromBottom = el.scrollHeight - el.scrollTop - el.clientHeight;
    const near = distFromBottom <= 120;
    isNearBottomRef.current = near;
    if (near && unseenCount > 0) setUnseenCount(0);
  };

  const scrollToBottom = (smooth = true) => {
    bottomSentinelRef.current?.scrollIntoView({
      behavior: smooth ? "smooth" : "auto",
    });
    setUnseenCount(0);
    isNearBottomRef.current = true;
  };

  useEffect(() => {
    if (scrollTriggerToken > 0) {
      setTimeout(() => scrollToBottom(true), 40);
    }
  }, [scrollTriggerToken]);

  useEffect(() => {
    setUnseenCount(0);
    if (!selectedTask || feedTab === "chat") {
      setTimeout(() => scrollToBottom(false), 30);
    }
  }, [selectedTask?.id, feedTab]);

  const signalCount =
    feedTab === "stream"
      ? filteredStreamActivities.length
      : timelineBlocks.length;

  const prevStepCountRef = useRef(0);
  const liveStepCount = sendingMeta?.steps?.length ?? 0;

  useEffect(() => {
    const prev = prevSignalCountRef.current;
    prevSignalCountRef.current = signalCount;
    if (signalCount > prev && prev > 0) {
      if (isNearBottomRef.current && (!selectedTask || feedTab === "chat")) {
        bottomSentinelRef.current?.scrollIntoView({ behavior: "smooth" });
      } else if (!selectedTask || feedTab === "chat") {
        setUnseenCount((n) => n + Math.max(1, signalCount - prev));
      }
    }
  }, [signalCount, feedTab, selectedTask]);

  useEffect(() => {
    const prev = prevStepCountRef.current;
    prevStepCountRef.current = liveStepCount;
    if (
      liveStepCount > prev &&
      isNearBottomRef.current &&
      (!selectedTask || feedTab === "chat")
    ) {
      bottomSentinelRef.current?.scrollIntoView({ behavior: "smooth" });
    }
  }, [liveStepCount, feedTab, selectedTask]);

  const chatBlocks = useMemo(
    () =>
      timelineBlocks.filter(
        (b) =>
          b.kind === "message" ||
          b.kind === "steer_receipt" ||
          b.kind === "directive" ||
          b.kind === "milestone"
      ),
    [timelineBlocks]
  );

  const lastMessage =
    messages.length > 0 ? messages[messages.length - 1] : null;
  const interruptedKind = useMemo<
    "orphan_user" | "shutdown_interrupted" | null
  >(() => {
    if (
      (selectedTask && feedTab !== "chat") ||
      sendingOrContinuing ||
      Boolean(sendingMeta) ||
      !onRetryConversation ||
      !lastMessage ||
      lastMessage.id <= 0
    ) {
      return null;
    }
    if (
      activeConvId != null &&
      lastMessage.conversation_id !== activeConvId
    ) {
      return null;
    }
    if (lastMessage.role === "user") {
      return "orphan_user";
    }
    if (
      lastMessage.role === "assistant" &&
      lastMessage.content
        .trimStart()
        .startsWith("⚠️ 服务重启导致本轮执行中断")
    ) {
      return "shutdown_interrupted";
    }
    return null;
  }, [
    selectedTask,
    feedTab,
    sendingOrContinuing,
    sendingMeta,
    onRetryConversation,
    lastMessage,
    activeConvId,
  ]);

  const containerMaxWidth = selectedTask
    ? feedTab === "swarm"
      ? "max-w-[1440px]"
      : feedTab === "loot"
      ? "max-w-[1200px]"
      : feedTab === "stream"
      ? "max-w-[1160px]"
      : "max-w-[920px]"
    : "max-w-[920px]";

  const totalTelemetryActivitiesCount = useMemo(() => {
    const serverSumCount = (overview?.worker_summaries ?? []).reduce(
      (s, w) => s + w.step_count,
      0
    );
    return Math.max(activities.length, serverSumCount);
  }, [overview?.worker_summaries, activities.length]);

  return (
    <div className="flex-1 min-h-0 flex flex-col relative">
      {selectedTask && (
        <>
          <CommandSubBar
            feedTab={feedTab}
            onTabChange={setFeedTab}
            allViewMode={allViewMode}
            onAllViewModeChange={setAllViewMode}
            messagesCount={messages.length}
            interventionCount={interventionCount}
            totalFindingCount={totalFindingCount}
            activitiesCount={totalTelemetryActivitiesCount}
            liveStreamPaused={liveStreamPaused}
            onToggleStreamPaused={() => setLiveStreamPaused((p) => !p)}
            genReportBusy={genReportBusy}
            onGenerateTaskLootReport={onGenerateTaskLootReport}
          />
          <SwarmHudStrip
            selectedTask={selectedTask}
            overview={overview}
            workerLanes={hudWorkerLanes}
            taskFindings={taskFindings}
            totalFindingCount={totalFindingCount}
            agents={agents}
            workerFilter={workerFilter}
            activeSteerIntentId={steerTarget?.intentId ?? null}
            onSelectWorkerFilter={setWorkerFilter}
            onInspectWorker={onInspectWorker}
            onOpenGoals={() =>
              onOpenGoals ? onOpenGoals() : onInspectWorker("planner", null)
            }
            onJumpLootTab={() => setFeedTab("loot")}
            onTargetWorker={onTargetWorker}
          />
          <InlineApprovalGate
            selectedTask={selectedTask}
            runningIntents={runningIntents}
            agents={agents}
            onTargetWorker={onTargetWorker}
            notify={notify}
          />
        </>
      )}

      {/* Main Scrollable Viewport */}
      <div
        ref={scrollContainerRef}
        onScroll={handleScroll}
        className="flex-1 overflow-y-auto min-h-0"
      >
        <div
          className={`${containerMaxWidth} mx-auto w-full px-3 sm:px-6 py-4 sm:py-5 space-y-4`}
        >
          {/* Finding-scoped Conversation Banner */}
          {!selectedTask && boundFindings.length > 0 && (
            <div className="rounded-xl border border-emerald-500/30 bg-emerald-500/[0.04] dark:bg-emerald-500/[0.07] p-3.5 space-y-2.5">
              <div className="flex items-center justify-between gap-2 flex-wrap">
                <div className="flex items-center gap-2 text-xs font-semibold text-ink-primary">
                  <Gem className="w-4 h-4 text-emerald-600 dark:text-emerald-400 shrink-0" />
                  <span>
                    当前会话已锁定 {boundFindings.length} 条专项战果上下文
                  </span>
                </div>
                <span className="text-[11px] text-ink-muted">
                  Agent 每轮对话自动携带完整证据、估值与验活工具
                </span>
              </div>
              <div className="flex flex-wrap gap-2">
                {boundFindings.map((bf) => {
                  const cat = classifyFinding(bf);
                  const valChips = extractValuationChips(bf);
                  return (
                    <div
                      key={bf.id}
                      className="inline-flex items-center gap-1.5 px-2.5 py-1.5 rounded-lg border border-hairline bg-surface text-xs max-w-full"
                    >
                      <span className="font-mono font-semibold text-emerald-700 dark:text-emerald-300 shrink-0">
                        #{bf.id}
                      </span>
                      <span
                        className={`px-1.5 py-0.5 rounded border text-[10px] shrink-0 ${cat.tone}`}
                      >
                        {cat.shortLabel}
                      </span>
                      {bf.liveness === "live" && (
                        <span className="px-1.5 py-0.5 rounded border border-emerald-500/35 bg-emerald-500/12 text-emerald-700 dark:text-emerald-300 text-[10px] font-mono font-semibold shrink-0">
                          {bf.value_tier || "P1"} LIVE
                        </span>
                      )}
                      <span className="font-medium text-ink-primary truncate max-w-[220px]">
                        {bf.title}
                      </span>
                      {valChips[0] && (
                        <span className="hidden sm:inline text-[10.5px] font-mono text-ink-muted shrink-0">
                          · {valChips[0].label}
                        </span>
                      )}
                      {onRemoveBoundFinding && (
                        <button
                          type="button"
                          onClick={() => onRemoveBoundFinding(bf.id)}
                          className="p-0.5 rounded text-ink-muted hover:text-rose-500 shrink-0"
                          title="从本会话移除该战果上下文"
                          aria-label={`移除战果 #${bf.id}`}
                        >
                          <X className="w-3 h-3" />
                        </button>
                      )}
                    </div>
                  );
                })}
              </div>
            </div>
          )}

          {/* Task View: Swarm Modes (Waterfall / Causal Graph / Swimlanes) */}
          {selectedTask && feedTab === "swarm" && (
            <>
              {allViewMode === "waterfall" && (
                <SwarmWaterfallView
                  selectedTask={selectedTask}
                  overview={overview}
                  activities={activities}
                  taskFindings={taskFindings}
                  agents={agents}
                  workerFilter={workerFilter}
                  onInspectWorker={onInspectWorker}
                  onInspectNode={(nid) => handleInspectNodeSafe(nid)}
                  onTargetWorker={onTargetWorker}
                />
              )}

              {allViewMode === "graph" && (
                <ExplorationGraphView
                  overview={overview}
                  taskFindings={taskFindings}
                  agents={agents}
                  selectedNodeId={selectedInspectNodeId}
                  onInspectNode={handleInspectNodeSafe}
                  onTargetWorker={onTargetWorker}
                  onJumpLootTab={() => setFeedTab("loot")}
                />
              )}

              {allViewMode === "lanes" && (
                <AgentSwimlanesView
                  selectedTask={selectedTask}
                  currentChatAgent={currentChatAgent}
                  workerLanes={workerLanes}
                  workerFilter={workerFilter}
                  expandedActivityIds={expandedActivityIds}
                  activityDetailCache={activityDetailCache}
                  loadingActivityDetailId={loadingActivityDetailId}
                  onToggleActivityDetail={onToggleActivityDetail}
                  onInspectWorker={onInspectWorker}
                  onInspectNode={handleInspectNodeSafe}
                  onTargetWorker={onTargetWorker}
                  onAttachContext={onAttachContext}
                  onRerunBlockedIntents={onRerunBlockedIntents}
                />
              )}
            </>
          )}

          {/* Task View: Loot & Verification Funnel */}
          {selectedTask && feedTab === "loot" && (
            <TaskLootWorkbench
              taskFindings={taskFindings}
              taskReports={taskReports}
              totalFindingCount={totalFindingCount}
              loadingLoot={loadingLoot}
              retestingFid={retestingFid}
              copiedSecretKey={copiedSecretKey}
              onCopyPlain={onCopyPlain}
              onRetestFinding={onRetestFinding}
              onAttachContext={onAttachContext}
              onStartFindingChat={onStartFindingChat}
              onNavigate={onNavigate}
            />
          )}

          {/* Task View: Raw Telemetry Stream with Filters & Pagination */}
          {selectedTask && feedTab === "stream" && (
            <RawStreamView
              activities={filteredStreamActivities}
              agents={agents}
              expandedActivityIds={expandedActivityIds}
              activityDetailCache={activityDetailCache}
              loadingActivityDetailId={loadingActivityDetailId}
              onToggleActivityDetail={onToggleActivityDetail}
              onInspectWorker={onInspectWorker}
              onInspectNode={(nid) => handleInspectNodeSafe(nid)}
              onLoadOlder={() => void handleLoadOlder()}
              loadingOlder={loadingOlder}
              hasMoreOlder={hasMoreOlderByTask[selectedTask.id] ?? true}
            />
          )}

          {/* Command Chat View (Task `chat` tab OR Global Conversation) */}
          {(!selectedTask || feedTab === "chat") && (
            <>
              {chatBlocks.length === 0 ? (
                selectedTask ? (
                  <div className="sg-card p-8 text-center space-y-2.5">
                    <div className="text-sm font-semibold text-ink-primary">
                      指挥与联动对话 ({currentChatAgent?.name || currentChatAgentKey})
                    </div>
                    <p className="text-xs text-ink-muted max-w-md mx-auto">
                      在此向专家发出指令、串联多路复测或要求汇总战报，不会干扰「蜂群编排」画布结构。
                    </p>
                    <div className="flex flex-wrap justify-center gap-1.5 pt-1">
                      {quickPrompts.map((qp) => (
                        <button
                          key={qp}
                          type="button"
                          onClick={() => onSendQuickPrompt(qp)}
                          className="sg-btn-secondary text-[11px] py-1 px-2.5"
                        >
                          {qp}
                        </button>
                      ))}
                    </div>
                  </div>
                ) : (
                  <CommandHomeEmpty
                    selectedTask={selectedTask}
                    currentChatAgent={currentChatAgent}
                    currentChatAgentKey={currentChatAgentKey}
                    boundFindings={boundFindings}
                    runningTasks={runningTasks}
                    highPriorityAssets={highPriorityAssets}
                    loadingHighPriority={loadingHighPriority}
                    dispatchingAssetId={dispatchingAssetId}
                    quickPrompts={quickPrompts}
                    onSelectTask={onSelectTask}
                    onDispatchHighPriorityAsset={onDispatchHighPriorityAsset}
                    onJumpHighPriorityAssets={onJumpHighPriorityAssets}
                    onSendQuickPrompt={onSendQuickPrompt}
                  />
                )
              ) : (
                <UnifiedTimelineView
                  blocks={chatBlocks}
                  intentById={intentById}
                  currentChatAgent={currentChatAgent}
                  agents={agents}
                  currentChatAgentKey={currentChatAgentKey}
                  retestingFid={retestingFid}
                  copiedSecretKey={copiedSecretKey}
                  expandedActivityIds={expandedActivityIds}
                  activityDetailCache={activityDetailCache}
                  loadingActivityDetailId={loadingActivityDetailId}
                  onToggleActivityDetail={onToggleActivityDetail}
                  onInspectWorker={onInspectWorker}
                  onTargetWorker={onTargetWorker}
                  onAttachContext={onAttachContext}
                  onRerunBlockedIntents={onRerunBlockedIntents}
                  onRetestFinding={onRetestFinding}
                  onCopyPlain={onCopyPlain}
                  messages={messages}
                  convRunning={Boolean(sendingMeta)}
                  canSyncBriefing={canSyncBriefing}
                  syncingBriefing={syncingBriefing}
                  onSyncBriefing={onSyncBriefing}
                  onWithdrawMessage={
                    onRollbackMessage
                      ? (msg) =>
                          onRollbackMessage({
                            message: msg,
                            inclusive: true,
                            restoreToComposer: msg.role === "user",
                          })
                      : undefined
                  }
                  onRewindToMessage={
                    onRollbackMessage
                      ? (msg) =>
                          onRollbackMessage({
                            message: msg,
                            inclusive: false,
                            restoreToComposer: false,
                          })
                      : undefined
                  }
                />
              )}
            </>
          )}

          {interruptedKind !== null && lastMessage && onRetryConversation && (
            <div className="rounded-xl border border-amber-500/35 bg-amber-500/[0.06] dark:bg-amber-500/[0.1] p-3.5 flex items-center justify-between gap-3 flex-wrap">
              <div className="flex items-start gap-2.5 min-w-0 flex-1">
                <AlertTriangle className="w-4 h-4 text-amber-600 dark:text-amber-400 shrink-0 mt-0.5" />
                <div className="min-w-0 space-y-0.5">
                  <div className="text-xs font-semibold text-ink-primary">
                    {interruptedKind === "orphan_user"
                      ? "上一条消息尚未收到回复"
                      : "本轮执行因服务重启中断"}
                  </div>
                  <div className="text-[11.5px] text-ink-secondary">
                    {interruptedKind === "orphan_user"
                      ? "可能因服务重启、网络断开或模型调用异常中断，当前服务正常，可直接重跑本轮。"
                      : "中断前已执行的步骤已保存在上方记录中，点击可基于已有进展继续执行。"}
                  </div>
                </div>
              </div>
              <div className="flex items-center gap-2 shrink-0">
                <button
                  type="button"
                  onClick={onRetryConversation}
                  className="sg-btn-primary text-xs py-1.5 px-3"
                >
                  <RotateCcw className="w-3.5 h-3.5" />
                  <span>
                    {interruptedKind === "orphan_user"
                      ? "重试本轮"
                      : "继续未完成任务"}
                  </span>
                </button>
                {onRollbackMessage && (
                  <button
                    type="button"
                    onClick={() =>
                      onRollbackMessage({
                        message: lastMessage,
                        inclusive: true,
                        restoreToComposer: interruptedKind === "orphan_user",
                      })
                    }
                    className="sg-btn-secondary text-xs py-1.5 px-2.5"
                  >
                    <Undo2 className="w-3.5 h-3.5" />
                    <span>
                      {interruptedKind === "orphan_user"
                        ? "撤回消息"
                        : "撤回中断记录"}
                    </span>
                  </button>
                )}
              </div>
            </div>
          )}

          {(!selectedTask || feedTab === "chat") &&
            (sendingOrContinuing || sendingMeta) && (
              <ThinkingBanner
                agent={currentChatAgent}
                agents={agents}
                agentFallbackName={currentChatAgentKey}
                startedAt={sendingMeta?.startedAt ?? null}
                sendingMeta={sendingMeta}
                onStop={sendingMeta ? onStopConversation : undefined}
              />
            )}

          <div ref={bottomSentinelRef} />
        </div>
      </div>

      {unseenCount > 0 && (!selectedTask || feedTab === "chat") && (
        <div className="absolute bottom-3 left-1/2 -translate-x-1/2 z-20 pointer-events-auto">
          <button
            type="button"
            onClick={() => scrollToBottom(true)}
            className="inline-flex items-center gap-1.5 px-3 py-1.5 rounded-full bg-inverse text-ink-inverse text-xs font-medium shadow-lg hover:opacity-95 transition-opacity"
          >
            <ArrowDown className="w-3.5 h-3.5" />
            <span>{unseenCount} 条新消息</span>
          </button>
        </div>
      )}
    </div>
  );
});
