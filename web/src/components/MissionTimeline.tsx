import { memo, useEffect, useMemo, useRef, useState } from "react";
import {
  AlertTriangle,
  ArrowDown,
  Check,
  ChevronDown,
  ChevronRight,
  ClipboardCopy,
  Compass,
  Copy,
  Crosshair,
  Gem,
  Pause,
  Play,
  RefreshCw,
  Search,
  Sparkles,
  Terminal,
  Wrench,
} from "lucide-react";
import { AgentAvatar } from "./AgentAvatar";
import { CodeBlock } from "./CodeBlock";
import { HighPriorityAssetsPanel } from "./HighPriorityAssetsPanel";
import { MarkdownContent } from "./MarkdownContent";
import { ScoredAsset } from "../lib/priority";
import { Asset } from "../types";
import {
  condenseActivitySteps,
  formatDateTime,
  formatReadableAction,
  formatTimeAgo,
  RISK_BADGE,
  stripMarkdownNoise,
  workerOrderWeight,
} from "../lib/format";
import {
  ActionReport,
  AgentRecord,
  ConversationMessage,
  Finding,
  PageId,
  Task,
  TaskActivityItem,
} from "../types";
import { SteerTargetInfo } from "./SwarmPulseStrip";

export type MissionFeedTab = "all" | "chat" | "loot" | "stream";

export interface LiveFindingMilestone {
  finding_id: number;
  title: string;
  severity: string;
  ts: number;
}

export interface ComposerContextRef {
  kind: "finding" | "step" | "goal";
  label: string;
  prefixText: string;
}

type TimelineBlock =
  | {
      kind: "message";
      key: string;
      ts: number;
      order: number;
      message: ConversationMessage;
    }
  | {
      kind: "steer_receipt";
      key: string;
      ts: number;
      order: number;
      worker: string;
      nodeId: number | null;
      instruction: string;
      applied: TaskActivityItem | null;
    }
  | {
      kind: "directive";
      key: string;
      ts: number;
      order: number;
      headline: string;
      detail: string;
    }
  | {
      kind: "exec_group";
      key: string;
      ts: number;
      order: number;
      worker: string;
      nodeId: number | null;
      items: TaskActivityItem[];
      hasError: boolean;
      isAnomaly: boolean;
    }
  | {
      kind: "milestone";
      key: string;
      ts: number;
      order: number;
      findingId: number;
      severity: string;
      title: string;
    };

function isPlannerIdleAnomaly(act: TaskActivityItem): boolean {
  if (act.worker !== "planner") return false;
  const txt = `${act.summary || ""} ${act.detail || ""}`;
  return (
    txt.includes("0 个意图") ||
    txt.includes("空转") ||
    txt.includes("暂无可执行意图")
  );
}

export const MissionTimeline = memo(function MissionTimeline({
  selectedTask,
  feedTab,
  onTabChange,
  messages,
  currentChatAgent,
  currentChatAgentKey,
  activities,
  liveMilestones,
  taskFindings,
  taskReports,
  totalFindingCount,
  loadingLoot,
  retestingFid,
  genReportBusy,
  liveStreamPaused,
  onToggleStreamPaused,
  workerFilter,
  onWorkerFilterChange,
  expandedActivityIds,
  activityDetailCache,
  loadingActivityDetailId,
  onToggleActivityDetail,
  onInspectWorker,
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
  sendingOrContinuing,
  scrollTriggerToken,
  runningTasks = [],
  highPriorityAssets = [],
  loadingHighPriority = false,
  dispatchingAssetId = null,
  onSelectTask,
  onDispatchHighPriorityAsset,
  onJumpHighPriorityAssets,
}: {
  selectedTask: Task | null;
  feedTab: MissionFeedTab;
  onTabChange: (tab: MissionFeedTab) => void;
  messages: ConversationMessage[];
  currentChatAgent?: AgentRecord;
  currentChatAgentKey: string;
  activities: TaskActivityItem[];
  liveMilestones: LiveFindingMilestone[];
  taskFindings: Finding[];
  taskReports: ActionReport[];
  totalFindingCount: number;
  loadingLoot: boolean;
  retestingFid: number | null;
  genReportBusy: boolean;
  liveStreamPaused: boolean;
  onToggleStreamPaused: () => void;
  workerFilter: string;
  onWorkerFilterChange: (w: string) => void;
  expandedActivityIds: Record<string, boolean>;
  activityDetailCache: Record<number, string>;
  loadingActivityDetailId: number | null;
  onToggleActivityDetail: (rowKey: string, act: TaskActivityItem) => void;
  onInspectWorker: (workerName: string, nodeId?: number | null) => void;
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
  sendingOrContinuing: boolean;
  scrollTriggerToken: number;
  runningTasks?: Task[];
  highPriorityAssets?: ScoredAsset[];
  loadingHighPriority?: boolean;
  dispatchingAssetId?: number | null;
  onSelectTask?: (tid: number, status?: string) => void;
  onDispatchHighPriorityAsset?: (asset: Asset) => void;
  onJumpHighPriorityAssets?: () => void;
}) {
  const scrollContainerRef = useRef<HTMLDivElement | null>(null);
  const bottomSentinelRef = useRef<HTMLDivElement | null>(null);
  const isNearBottomRef = useRef(true);
  const [unseenCount, setUnseenCount] = useState(0);
  const [expandedGroupKeys, setExpandedGroupKeys] = useState<Record<string, boolean>>({});
  const [lootSevFilter, setLootSevFilter] = useState<"all" | "critical" | "high" | "other">("all");
  const prevSignalCountRef = useRef(0);

  // Pair steer_queued + steer_applied and construct unified chronological feed blocks
  const { timelineBlocks, interventionCount } = useMemo(() => {
    const blocks: TimelineBlock[] = [];
    let seq = 0;

    // 1. Messages (oldest -> newest)
    const sortedMsgs = [...messages].sort(
      (a, b) => (a.created_at || 0) - (b.created_at || 0) || a.id - b.id
    );
    for (const m of sortedMsgs) {
      blocks.push({
        kind: "message",
        key: `msg-${m.id}`,
        ts: Number(m.created_at || 0),
        order: seq++,
        message: m,
      });
    }

    // 2. Activities (store holds newest first -> reverse to oldest -> newest for chronological narrative)
    const chronoActs = [...activities].sort((a, b) => {
      const ta = Number(a.created_at || 0);
      const tb = Number(b.created_at || 0);
      if (ta !== tb) return ta - tb;
      return (a.id ?? 0) - (b.id ?? 0);
    });

    const appliedEvents = chronoActs.filter((a) => a.kind === "steer_applied");
    const matchedAppliedSet = new Set<TaskActivityItem>();
    let interventions = 0;

    // Pair steer_queued with earliest subsequent steer_applied on same node_id
    for (const act of chronoActs) {
      if (act.kind === "steer_queued") {
        const match = appliedEvents.find(
          (ap) =>
            !matchedAppliedSet.has(ap) &&
            (act.node_id == null || ap.node_id === act.node_id) &&
            Number(ap.created_at || 0) >= Number(act.created_at || 0) - 2 &&
            (act.id == null || ap.id == null || ap.id > act.id)
        );
        if (match) matchedAppliedSet.add(match);
        interventions++;
        blocks.push({
          kind: "steer_receipt",
          key: `steer-q-${act.id ?? act.created_at}-${seq}`,
          ts: Number(act.created_at || 0),
          order: seq++,
          worker: act.worker || "worker",
          nodeId: act.node_id ?? null,
          instruction: act.detail || act.summary,
          applied: match ?? null,
        });
      }
    }

    // Add standalone steer_applied (e.g., triggered via global continue_task) and operator_directive
    for (const act of chronoActs) {
      if (act.kind === "steer_applied" && !matchedAppliedSet.has(act)) {
        interventions++;
        blocks.push({
          kind: "steer_receipt",
          key: `steer-a-${act.id ?? act.created_at}-${seq}`,
          ts: Number(act.created_at || 0),
          order: seq++,
          worker: act.worker || "worker",
          nodeId: act.node_id ?? null,
          instruction: act.detail || act.summary,
          applied: act,
        });
      } else if (act.kind === "operator_directive" || act.kind === "continue") {
        const dirText = (act.detail || act.summary || "").trim();
        const actTs = Number(act.created_at || 0);
        const dupWithUserMsg = sortedMsgs.some(
          (m) =>
            m.role === "user" &&
            m.content.trim() === dirText &&
            Math.abs(Number(m.created_at || 0) - actTs) <= 10
        );
        if (dupWithUserMsg) {
          continue;
        }
        interventions++;
        blocks.push({
          kind: "directive",
          key: `dir-${act.id ?? act.created_at}-${seq}`,
          ts: actTs,
          order: seq++,
          headline: act.summary || "下发战略指令",
          detail: act.detail || "",
        });
      }
    }

    // Group routine non-steering steps in "all" view
    if (feedTab === "all") {
      let curGroup: {
        worker: string;
        nodeId: number | null;
        startTs: number;
        endTs: number;
        items: TaskActivityItem[];
        hasError: boolean;
        isAnomaly: boolean;
      } | null = null;

      const flushGroup = () => {
        if (!curGroup || curGroup.items.length === 0) return;
        const first = curGroup.items[0];
        blocks.push({
          kind: "exec_group",
          key: `grp-${curGroup.worker}-${first.id ?? curGroup.startTs}-${seq}`,
          ts: curGroup.endTs,
          order: seq++,
          worker: curGroup.worker,
          nodeId: curGroup.nodeId,
          items: curGroup.items,
          hasError: curGroup.hasError,
          isAnomaly: curGroup.isAnomaly,
        });
        curGroup = null;
      };

      for (const act of chronoActs) {
        if (
          act.kind === "steer_queued" ||
          act.kind === "steer_applied" ||
          act.kind === "operator_directive" ||
          act.kind === "continue"
        ) {
          flushGroup();
          continue;
        }
        const worker = act.worker || "agent";
        const nodeId = act.node_id ?? null;
        const ts = Number(act.created_at || 0);
        const isErr = Boolean(act.is_error);
        const isAnom = isPlannerIdleAnomaly(act);

        if (isErr || isAnom) {
          flushGroup();
          blocks.push({
            kind: "exec_group",
            key: `hl-${worker}-${act.id ?? ts}-${seq}`,
            ts,
            order: seq++,
            worker,
            nodeId,
            items: [act],
            hasError: isErr,
            isAnomaly: isAnom,
          });
          continue;
        }

        const canJoin =
          curGroup &&
          curGroup.worker === worker &&
          curGroup.nodeId === nodeId &&
          !curGroup.hasError &&
          !curGroup.isAnomaly &&
          ts - curGroup.endTs <= 300 &&
          curGroup.items.length < 12;

        if (canJoin && curGroup) {
          curGroup.items.push(act);
          curGroup.endTs = Math.max(curGroup.endTs, ts);
        } else {
          flushGroup();
          curGroup = {
            worker,
            nodeId,
            startTs: ts,
            endTs: ts,
            items: [act],
            hasError: false,
            isAnomaly: false,
          };
        }
      }
      flushGroup();

      // Inline Finding Milestones (from SSE + loaded findings if any, deduped)
      const seenFids = new Set<number>();
      for (const m of liveMilestones) {
        if (seenFids.has(m.finding_id)) continue;
        seenFids.add(m.finding_id);
        blocks.push({
          kind: "milestone",
          key: `ms-${m.finding_id}`,
          ts: m.ts,
          order: seq++,
          findingId: m.finding_id,
          severity: m.severity,
          title: m.title,
        });
      }
      for (const f of taskFindings.slice(0, 8)) {
        if (seenFids.has(f.id)) continue;
        seenFids.add(f.id);
        blocks.push({
          kind: "milestone",
          key: `ms-f-${f.id}`,
          ts: Number(f.created_at || 0),
          order: seq++,
          findingId: f.id,
          severity: f.severity,
          title: f.title,
        });
      }
    }

    blocks.sort((a, b) => a.ts - b.ts || a.order - b.order);
    return { timelineBlocks: blocks, interventionCount: interventions };
  }, [activities, messages, liveMilestones, taskFindings, feedTab]);

  const activityWorkers = useMemo(() => {
    const set = new Set<string>();
    for (const act of activities) {
      if (act.worker) set.add(act.worker);
    }
    return Array.from(set).sort((a, b) => {
      const wa = workerOrderWeight(a);
      const wb = workerOrderWeight(b);
      if (wa !== wb) return wa - wb;
      return a.localeCompare(b);
    });
  }, [activities]);

  const filteredStreamActivities = useMemo(() => {
    if (workerFilter === "all") return activities;
    if (workerFilter === "errors") return activities.filter((a) => Boolean(a.is_error));
    return activities.filter((a) => a.worker === workerFilter);
  }, [activities, workerFilter]);

  const filteredLootFindings = useMemo(() => {
    if (lootSevFilter === "all") return taskFindings;
    if (lootSevFilter === "critical") {
      return taskFindings.filter((f) => f.severity === "critical");
    }
    if (lootSevFilter === "high") {
      return taskFindings.filter((f) => f.severity === "high");
    }
    return taskFindings.filter(
      (f) => f.severity !== "critical" && f.severity !== "high"
    );
  }, [taskFindings, lootSevFilter]);

  const errorActivityCount = useMemo(
    () => activities.filter((a) => Boolean(a.is_error)).length,
    [activities]
  );

  // Scroll tracking for smart sticky bottom
  const handleScroll = () => {
    const el = scrollContainerRef.current;
    if (!el) return;
    const distFromBottom = el.scrollHeight - el.scrollTop - el.clientHeight;
    const near = distFromBottom <= 120;
    isNearBottomRef.current = near;
    if (near && unseenCount > 0) {
      setUnseenCount(0);
    }
  };

  const scrollToBottom = (smooth = true) => {
    bottomSentinelRef.current?.scrollIntoView({
      behavior: smooth ? "smooth" : "auto",
    });
    setUnseenCount(0);
    isNearBottomRef.current = true;
  };

  // Force scroll when user explicitly sends a message / changes task
  useEffect(() => {
    if (scrollTriggerToken > 0) {
      setTimeout(() => scrollToBottom(true), 40);
    }
  }, [scrollTriggerToken]);

  // Reset unseen badge when switching tabs or tasks
  useEffect(() => {
    setUnseenCount(0);
    setExpandedGroupKeys({});
    if (feedTab === "all" || feedTab === "chat") {
      setTimeout(() => scrollToBottom(false), 30);
    }
  }, [selectedTask?.id, feedTab]);

  // Sticky auto-scroll or unseen badge increment when new feed items arrive
  const signalCount =
    feedTab === "stream"
      ? filteredStreamActivities.length
      : timelineBlocks.length;
  useEffect(() => {
    const prev = prevSignalCountRef.current;
    prevSignalCountRef.current = signalCount;
    if (signalCount > prev && prev > 0) {
      if (isNearBottomRef.current && (feedTab === "all" || feedTab === "chat")) {
        bottomSentinelRef.current?.scrollIntoView({ behavior: "smooth" });
      } else if (feedTab === "all" || feedTab === "chat") {
        setUnseenCount((n) => n + Math.max(1, signalCount - prev));
      }
    }
  }, [signalCount, feedTab]);

  const displayedBlocks = useMemo(() => {
    if (feedTab === "chat") {
      return timelineBlocks.filter(
        (b) =>
          b.kind === "message" ||
          b.kind === "steer_receipt" ||
          b.kind === "directive"
      );
    }
    return timelineBlocks;
  }, [timelineBlocks, feedTab]);

  return (
    <div className="flex-1 min-h-0 flex flex-col relative">
      {/* Task View Filter Bar */}
      {selectedTask && (
        <div className="px-3 sm:px-5 py-2 border-b border-slate-200/80 dark:border-slate-800/80 bg-[#FCFBF8]/95 dark:bg-[#171614]/95 backdrop-blur-sm shrink-0 space-y-2">
          <div className="flex items-center justify-between gap-2 flex-wrap">
            <div
              role="tablist"
              aria-label="任务视图过滤"
              className="inline-flex items-center gap-1 p-0.5 rounded-xl bg-[#EEEAE0] dark:bg-[#1E1D1A] border border-slate-200/80 dark:border-slate-800 overflow-x-auto max-w-full"
            >
              {(
                [
                  { id: "all", label: "全部战情" },
                  {
                    id: "chat",
                    label:
                      interventionCount > 0
                        ? `对话与干预 (${messages.length + interventionCount})`
                        : `对话与干预 (${messages.length})`,
                  },
                  { id: "loot", label: `战利品 (${totalFindingCount})` },
                  { id: "stream", label: `终端流 (${activities.length})` },
                ] as const
              ).map((tab) => (
                <button
                  key={tab.id}
                  type="button"
                  role="tab"
                  aria-selected={feedTab === tab.id}
                  onClick={() => onTabChange(tab.id)}
                  className={`px-2.5 py-1 rounded-lg text-xs font-medium whitespace-nowrap transition-colors ${
                    feedTab === tab.id
                      ? "bg-[#1A1917] text-[#FAF8F4] dark:bg-[#F3EFE6] dark:text-[#141311] shadow-sm"
                      : "text-slate-600 dark:text-slate-300 hover:text-slate-950 dark:hover:text-white"
                  }`}
                >
                  {tab.label}
                </button>
              ))}
            </div>

            {feedTab === "stream" && (
              <button
                type="button"
                onClick={onToggleStreamPaused}
                className={`sg-btn-secondary text-[11px] py-1 px-2.5 ${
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
                className="sg-btn-primary text-xs py-1 px-2.5"
              >
                <Sparkles className="w-3.5 h-3.5" />
                <span>{genReportBusy ? "实测生成中..." : "复测候选并生成明文简报"}</span>
              </button>
            )}
          </div>

          {feedTab === "stream" && (
            <div className="flex flex-wrap items-center gap-1">
              <button
                type="button"
                onClick={() => onWorkerFilterChange("all")}
                className={`px-2 py-0.5 rounded-md text-[11px] font-medium transition-colors ${
                  workerFilter === "all"
                    ? "bg-[#1A1917] text-[#FAF8F4] dark:bg-[#F3EFE6] dark:text-[#141311]"
                    : "bg-[#EEEAE0]/80 dark:bg-[#22201D] text-slate-600 dark:text-slate-300"
                }`}
              >
                全部 ({activities.length})
              </button>
              {activityWorkers.map((w) => (
                <button
                  key={w}
                  type="button"
                  onClick={() => onWorkerFilterChange(w)}
                  className={`px-2 py-0.5 rounded-md text-[11px] font-mono transition-colors ${
                    workerFilter === w
                      ? "bg-[#1A1917] text-[#FAF8F4] dark:bg-[#F3EFE6] dark:text-[#141311]"
                      : "bg-[#EEEAE0]/80 dark:bg-[#22201D] text-slate-600 dark:text-slate-300"
                  }`}
                >
                  {w}
                </button>
              ))}
              <button
                type="button"
                onClick={() => onWorkerFilterChange("errors")}
                className={`px-2 py-0.5 rounded-md text-[11px] font-medium transition-colors ${
                  workerFilter === "errors"
                    ? "bg-rose-600 text-[#FAF8F4]"
                    : "bg-rose-500/10 text-rose-700 dark:text-rose-300"
                }`}
              >
                仅报错 ({errorActivityCount})
              </button>
            </div>
          )}
        </div>
      )}

      {/* Main Scrollable Viewport */}
      <div
        ref={scrollContainerRef}
        onScroll={handleScroll}
        className="flex-1 overflow-y-auto min-h-0"
      >
        <div className="max-w-[900px] mx-auto w-full px-3 sm:px-6 py-4 sm:py-5 space-y-4">
          {/* LOOT WORKBENCH TAB */}
          {selectedTask && feedTab === "loot" && (
            <div className="space-y-4">
              {loadingLoot && taskFindings.length === 0 && taskReports.length === 0 ? (
                <div className="py-12 text-center text-xs text-slate-400">
                  正在加载实测战利品与关联简报...
                </div>
              ) : null}

              {taskReports.length > 0 && (
                <div className="space-y-2.5">
                  <div className="text-xs font-semibold text-slate-700 dark:text-slate-200 flex items-center justify-between">
                    <span>明文直出战利品简报 ({taskReports.length})</span>
                    <button
                      type="button"
                      onClick={() => onNavigate("reports")}
                      className="text-[11px] underline text-slate-600 dark:text-slate-300"
                    >
                      打开完整简报区
                    </button>
                  </div>
                  <div className="grid grid-cols-1 gap-3">
                    {taskReports.map((rpt) => (
                      <div
                        key={rpt.id}
                        className="p-3.5 rounded-xl border border-slate-200 dark:border-slate-800 bg-[#FAF8F4] dark:bg-[#191816] space-y-2.5"
                      >
                        <div className="flex items-center justify-between gap-2">
                          <span className="text-sm font-semibold text-slate-900 dark:text-[#F8F5EE] truncate">
                            #{rpt.id} {rpt.title}
                          </span>
                          <span className="text-[11px] text-slate-400 shrink-0">
                            {formatTimeAgo(rpt.created_at)}
                          </span>
                        </div>
                        {(rpt.loot_items ?? []).length > 0 ? (
                          <div className="grid grid-cols-1 gap-2">
                            {(rpt.loot_items ?? []).map((item, idx) => (
                              <div
                                key={idx}
                                className="p-2.5 rounded-lg border border-stone-200 dark:border-stone-700 bg-[#FCFBF8] dark:bg-[#141311] space-y-1.5 text-xs"
                              >
                                <div className="flex items-center justify-between gap-2 flex-wrap">
                                  <span className="font-semibold text-slate-900 dark:text-slate-100">
                                    {item.title}
                                  </span>
                                  <span className="text-[10px] px-1.5 py-0.5 rounded border border-emerald-500/30 bg-emerald-500/15 text-emerald-700 dark:text-emerald-300">
                                    {item.verify_status === "retest_verified"
                                      ? "已复测可用"
                                      : item.verify_status === "observed_usable"
                                      ? "实测可用"
                                      : item.verify_status}
                                  </span>
                                </div>
                                {item.secret_plain && (
                                  <div className="flex items-start justify-between gap-2 p-2 rounded bg-[#161513] text-[#F2EFE9] font-mono text-[11px]">
                                    <span className="break-all select-all">
                                      {item.secret_plain}
                                    </span>
                                    <button
                                      type="button"
                                      onClick={() =>
                                        onCopyPlain(
                                          `rpt-${rpt.id}-${idx}`,
                                          item.secret_plain
                                        )
                                      }
                                      className="shrink-0 text-[10px] px-1.5 py-0.5 rounded bg-[#2B2925] hover:bg-[#3A3732]"
                                    >
                                      {copiedSecretKey === `rpt-${rpt.id}-${idx}` ? (
                                        <Check className="w-3 h-3 text-emerald-400" />
                                      ) : (
                                        <ClipboardCopy className="w-3 h-3" />
                                      )}
                                    </button>
                                  </div>
                                )}
                                {item.verify_cmd && (
                                  <CodeBlock label="验证命令" code={item.verify_cmd} />
                                )}
                              </div>
                            ))}
                          </div>
                        ) : (
                          <p className="text-xs text-slate-500 line-clamp-2">
                            {rpt.what_is_it}
                          </p>
                        )}
                      </div>
                    ))}
                  </div>
                </div>
              )}

              <div className="space-y-2.5">
                <div className="flex items-center justify-between gap-2 flex-wrap">
                  <div className="text-xs font-semibold text-slate-700 dark:text-slate-200">
                    候选发现（共 {totalFindingCount} 条 · 当前加载{" "}
                    {taskFindings.length} 条）
                  </div>
                  <div className="flex items-center gap-1">
                    {(
                      [
                        { id: "all", label: "全部" },
                        { id: "critical", label: "严重" },
                        { id: "high", label: "高危" },
                        { id: "other", label: "中低危" },
                      ] as const
                    ).map((s) => (
                      <button
                        key={s.id}
                        type="button"
                        onClick={() => setLootSevFilter(s.id)}
                        className={`px-2 py-0.5 rounded-md text-[11px] font-medium ${
                          lootSevFilter === s.id
                            ? "bg-[#1A1917] text-[#FAF8F4] dark:bg-[#F3EFE6] dark:text-[#141311]"
                            : "bg-[#EEEAE0] dark:bg-[#22201D] text-slate-600 dark:text-slate-300"
                        }`}
                      >
                        {s.label}
                      </button>
                    ))}
                  </div>
                </div>

                {filteredLootFindings.length === 0 && !loadingLoot ? (
                  <div className="py-10 text-center text-xs text-slate-400 rounded-xl border border-dashed border-slate-200 dark:border-slate-800">
                    暂无匹配的漏洞或战利品记录
                  </div>
                ) : (
                  <div className="space-y-2">
                    {filteredLootFindings.slice(0, 80).map((f) => {
                      const sev = RISK_BADGE[f.severity] || RISK_BADGE.info;
                      return (
                        <div
                          key={f.id}
                          style={{
                            contentVisibility: "auto",
                            containIntrinsicSize: "0 92px",
                          }}
                          className="p-3 rounded-xl border border-slate-200 dark:border-slate-800 bg-[#FAF8F4] dark:bg-[#191816] space-y-1.5 text-xs"
                        >
                          <div className="flex items-start justify-between gap-2 flex-wrap sm:flex-nowrap">
                            <div className="min-w-0 flex-1">
                              <div className="flex flex-wrap items-center gap-1.5">
                                <span
                                  className={`px-1.5 py-0.5 rounded border text-[10px] ${sev.cls}`}
                                >
                                  {sev.label}
                                </span>
                                <span className="font-mono text-slate-400">
                                  #{f.id}
                                </span>
                                <span className="px-1.5 py-0.5 rounded bg-slate-100 dark:bg-slate-800 text-[10px] font-mono">
                                  {f.status}
                                </span>
                              </div>
                              <div className="font-semibold text-slate-900 dark:text-slate-100 mt-1 break-words">
                                {f.title}
                              </div>
                            </div>
                            <div className="flex items-center gap-1.5 shrink-0">
                              <button
                                type="button"
                                onClick={() =>
                                  onAttachContext({
                                    kind: "finding",
                                    label: `发现 #${f.id} · ${f.title.slice(0, 26)}`,
                                    prefixText: `针对发现 #${f.id}（${f.title}）继续顺藤摸瓜深挖：`,
                                  })
                                }
                                className="sg-btn-secondary text-[11px] py-1 px-2"
                              >
                                <Search className="w-3 h-3" />
                                <span>顺着深挖</span>
                              </button>
                              <button
                                type="button"
                                disabled={retestingFid === f.id}
                                onClick={() => onRetestFinding(f.id)}
                                className="sg-btn-secondary text-[11px] py-1 px-2"
                              >
                                <Play className="w-3 h-3" />
                                <span>
                                  {retestingFid === f.id ? "复测中..." : "实测复测"}
                                </span>
                              </button>
                            </div>
                          </div>
                          <p className="text-[11.5px] text-slate-600 dark:text-slate-300 whitespace-pre-wrap break-all">
                            {f.summary}
                          </p>
                        </div>
                      );
                    })}
                  </div>
                )}
              </div>
            </div>
          )}

          {/* RAW STREAM TAB */}
          {selectedTask && feedTab === "stream" && (
            <div className="space-y-2">
              {filteredStreamActivities.length === 0 ? (
                <div className="py-10 text-center text-xs text-slate-400 rounded-xl border border-dashed border-slate-200 dark:border-slate-800">
                  暂无匹配执行轨迹
                </div>
              ) : (
                <div className="rounded-xl border border-slate-200 dark:border-slate-800 bg-[#FAF8F4] dark:bg-[#171614] divide-y divide-slate-200/80 dark:divide-slate-800/80">
                  {filteredStreamActivities.slice(0, 120).map((act, idx) => {
                    const rowKey = String(act.id ?? `raw-${act.created_at}-${idx}`);
                    const readable = formatReadableAction(act);
                    const cachedDetail =
                      typeof act.id === "number"
                        ? activityDetailCache[act.id]
                        : undefined;
                    const effectiveDetail = cachedDetail ?? act.detail ?? "";
                    const hasDetail = Boolean(effectiveDetail.trim());
                    const isOpen = Boolean(expandedActivityIds[rowKey]);
                    const isLoadingFull =
                      typeof act.id === "number" &&
                      loadingActivityDetailId === act.id;
                    const tokTotal =
                      (act.input_tokens ?? 0) + (act.output_tokens ?? 0);

                    return (
                      <div
                        key={rowKey}
                        style={{
                          contentVisibility: "auto",
                          containIntrinsicSize: "0 64px",
                        }}
                        className={`p-2.5 text-xs space-y-1 min-w-0 ${
                          act.is_error ? "bg-rose-500/5" : ""
                        }`}
                      >
                        <div className="flex items-center justify-between gap-2">
                          <div className="flex items-center gap-1.5 flex-wrap min-w-0">
                            <button
                              type="button"
                              onClick={() =>
                                onInspectWorker(
                                  act.worker || "agent",
                                  act.node_id ?? null
                                )
                              }
                              className="px-1.5 py-0.5 rounded bg-[#EEEAE0] dark:bg-[#24221F] hover:bg-[#E2DCCE] dark:hover:bg-[#312E29] font-mono text-[10.5px] font-semibold text-slate-900 dark:text-[#F3EFE6]"
                            >
                              {act.worker || "agent"}
                              {act.node_id ? ` · #${act.node_id}` : ""}
                            </button>
                            <span className="font-mono text-[11px] text-slate-700 dark:text-slate-200">
                              {readable.badge}
                            </span>
                            {act.is_error && (
                              <span className="px-1 rounded bg-rose-500/15 text-rose-700 dark:text-rose-300 text-[10px] font-semibold">
                                报错
                              </span>
                            )}
                            {tokTotal > 0 && (
                              <span className="text-[10px] font-mono text-slate-400 tabular-nums">
                                {act.input_tokens ?? 0}↑/{act.output_tokens ?? 0}↓
                                {(act.cache_read_tokens ?? 0) > 0
                                  ? ` · KV ${act.cache_read_tokens}`
                                  : ""}
                              </span>
                            )}
                          </div>
                          <div className="flex items-center gap-2 shrink-0">
                            <span className="text-[10px] text-slate-400">
                              {formatTimeAgo(Number(act.created_at || 0))}
                            </span>
                            {hasDetail && (
                              <button
                                type="button"
                                onClick={() => onToggleActivityDetail(rowKey, act)}
                                className="inline-flex items-center gap-0.5 text-[10.5px] text-slate-600 dark:text-slate-300 hover:underline"
                              >
                                {isOpen ? (
                                  <ChevronDown className="w-3 h-3" />
                                ) : (
                                  <ChevronRight className="w-3 h-3" />
                                )}
                                <span>{isLoadingFull ? "加载..." : "详情"}</span>
                              </button>
                            )}
                          </div>
                        </div>
                        <div className="text-[11.5px] text-slate-800 dark:text-slate-200 break-words">
                          {readable.headline}
                        </div>
                        {!isOpen &&
                          readable.subline &&
                          readable.subline !== readable.headline && (
                            <div className="font-mono text-[10.5px] text-slate-500 dark:text-slate-400 truncate">
                              {readable.subline}
                            </div>
                          )}
                        {isOpen && hasDetail && (
                          <pre className="p-2.5 rounded-lg bg-[#161513] text-[#F2EFE9] border border-[#2C2924] font-mono text-[11px] whitespace-pre-wrap break-all overflow-x-auto max-h-64">
                            {isLoadingFull && cachedDetail === undefined
                              ? "正在按需加载完整输出..."
                              : effectiveDetail}
                          </pre>
                        )}
                      </div>
                    );
                  })}
                </div>
              )}
            </div>
          )}

          {/* UNIFIED TIMELINE ("all" & "chat") OR GLOBAL EMPTY WELCOME */}
          {(!selectedTask || feedTab === "all" || feedTab === "chat") && (
            <>
              {displayedBlocks.length === 0 ? (
                <div className="pt-4 pb-6 space-y-5">
                  {/* Compact Tactical Header */}
                  <div className="flex items-center justify-between gap-3 flex-wrap">
                    <div className="flex items-center gap-3 min-w-0">
                      <AgentAvatar
                        avatar={currentChatAgent?.avatar || "compass"}
                        color={currentChatAgent?.color || "amber"}
                        size="md"
                      />
                      <div className="min-w-0">
                        <h3 className="text-[16px] font-semibold tracking-[-0.02em] text-slate-900 dark:text-[#F3F1EC] truncate">
                          {selectedTask
                            ? `#${selectedTask.id} ${selectedTask.title}`
                            : "作战指挥台"}
                        </h3>
                        <p className="text-xs text-slate-500 dark:text-slate-400 truncate mt-0.5">
                          {selectedTask
                            ? selectedTask.goal
                            : `当前会话由「${currentChatAgent?.name || currentChatAgentKey}」主控 · 支持任务调度、资产深挖与实时纠偏`}
                        </p>
                      </div>
                    </div>
                  </div>

                  {/* Active Running Missions Strip (Global View) */}
                  {!selectedTask && runningTasks.length > 0 && onSelectTask && (
                    <div className="sg-card overflow-hidden">
                      <div className="px-4 py-2.5 border-b border-[var(--border-hairline)] flex items-center justify-between">
                        <span className="sg-kicker flex items-center gap-1.5">
                          <span className="w-1.5 h-1.5 rounded-full bg-emerald-500 animate-pulse" />
                          运行中任务 ({runningTasks.length})
                        </span>
                      </div>
                      <div className="divide-y divide-[var(--border-hairline)]">
                        {runningTasks.slice(0, 3).map((t) => (
                          <button
                            key={t.id}
                            type="button"
                            onClick={() => onSelectTask(t.id, t.status)}
                            className="w-full px-4 py-2.5 text-left flex items-center justify-between gap-3 hover:bg-[var(--bg-subtle)]/70 transition-colors text-xs"
                          >
                            <span className="font-medium text-slate-900 dark:text-[#F3F1EC] truncate">
                              #{t.id} {t.title}
                            </span>
                            <span className="font-mono text-[11px] text-emerald-600 dark:text-emerald-400 shrink-0 tabular-nums">
                              R{t.round_no} · {t.max_workers}W →
                            </span>
                          </button>
                        ))}
                      </div>
                    </div>
                  )}

                  {/* High-Priority Targets Spotlight right in Command Center Home */}
                  {!selectedTask && onDispatchHighPriorityAsset && onJumpHighPriorityAssets && (
                    <HighPriorityAssetsPanel
                      items={highPriorityAssets}
                      loading={loadingHighPriority}
                      limit={5}
                      compact
                      dispatchingAssetId={dispatchingAssetId}
                      onDispatchAsset={onDispatchHighPriorityAsset}
                      onOpenAllHighPriority={onJumpHighPriorityAssets}
                    />
                  )}

                  {/* Quick Tactical Directives */}
                  <div className="space-y-2">
                    <div className="sg-kicker px-0.5">快捷指令</div>
                    <div className="grid grid-cols-1 sm:grid-cols-2 gap-2">
                      {quickPrompts.map((q) => (
                        <button
                          key={q}
                          type="button"
                          onClick={() => onSendQuickPrompt(q)}
                          className="px-3.5 py-2.5 rounded-lg border border-[var(--border-hairline)] bg-[var(--bg-surface)] hover:border-[var(--border-strong)] hover:bg-[var(--bg-subtle)]/60 text-left text-xs text-slate-700 dark:text-slate-200 transition-colors"
                        >
                          {q}
                        </button>
                      ))}
                    </div>
                  </div>
                </div>
              ) : (
                displayedBlocks.map((block) => {
                  if (block.kind === "message") {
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
                      />
                    );
                  }

                  if (block.kind === "steer_receipt") {
                    const adopted = block.applied !== null;
                    return (
                      <div
                        key={block.key}
                        className="flex justify-end min-w-0"
                      >
                        <div
                          className={`max-w-[90%] sm:max-w-[80%] rounded-2xl rounded-br-md border px-3.5 py-2.5 text-xs space-y-1.5 ${
                            adopted
                              ? "border-emerald-500/35 bg-emerald-500/10 dark:bg-emerald-500/15"
                              : "border-amber-500/40 bg-amber-500/10 dark:bg-amber-500/15"
                          }`}
                        >
                          <div className="flex items-center justify-between gap-2 flex-wrap">
                            <span className="inline-flex items-center gap-1.5 font-mono font-semibold text-slate-900 dark:text-[#F3EFE6]">
                              <Crosshair className="w-3.5 h-3.5 text-emerald-600 dark:text-emerald-400" />
                              <span>
                                定向纠偏 → {block.worker}
                                {block.nodeId ? ` (#${block.nodeId})` : ""}
                              </span>
                            </span>
                            <span className="text-[10.5px] text-slate-400">
                              {formatDateTime(block.ts)}
                            </span>
                          </div>
                          <div className="text-[13px] text-slate-900 dark:text-slate-100 whitespace-pre-wrap break-words">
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
                      <div
                        key={block.key}
                        className="flex justify-end min-w-0"
                      >
                        <div className="max-w-[90%] sm:max-w-[80%] rounded-2xl rounded-br-md border border-slate-300/80 dark:border-slate-700 bg-[#EEEAE0]/80 dark:bg-[#24221F] px-3.5 py-2.5 text-xs space-y-1">
                          <div className="flex items-center justify-between gap-2 text-[11px] text-slate-500 dark:text-slate-400">
                            <span className="inline-flex items-center gap-1 font-medium text-slate-800 dark:text-slate-200">
                              <Compass className="w-3.5 h-3.5" />
                              <span>战略指令 / 续跑</span>
                            </span>
                            <span>{formatDateTime(block.ts)}</span>
                          </div>
                          <div className="text-[13px] text-slate-900 dark:text-slate-100 whitespace-pre-wrap break-words">
                            {block.detail || block.headline}
                          </div>
                        </div>
                      </div>
                    );
                  }

                  if (block.kind === "milestone") {
                    const sev = RISK_BADGE[block.severity] || RISK_BADGE.info;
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
                          <span className="font-semibold text-slate-900 dark:text-[#F3EFE6] truncate">
                            发现 #{block.findingId} · {block.title}
                          </span>
                        </div>
                        <div className="flex items-center gap-1.5 shrink-0">
                          <button
                            type="button"
                            onClick={() => onRetestFinding(block.findingId)}
                            disabled={retestingFid === block.findingId}
                            className="sg-btn-secondary text-[11px] py-1 px-2"
                          >
                            <Play className="w-3 h-3" />
                            <span>
                              {retestingFid === block.findingId
                                ? "复测中..."
                                : "实测复测"}
                            </span>
                          </button>
                          <button
                            type="button"
                            onClick={() =>
                              onAttachContext({
                                kind: "finding",
                                label: `发现 #${block.findingId} · ${block.title.slice(0, 22)}`,
                                prefixText: `围绕发现 #${block.findingId}（${block.title}）进一步深挖或串联利用：`,
                              })
                            }
                            className="sg-btn-secondary text-[11px] py-1 px-2"
                          >
                            <Search className="w-3 h-3" />
                            <span>顺着深挖</span>
                          </button>
                        </div>
                      </div>
                    );
                  }

                  // Execution Group Card (condensed, human-readable, zero JSON vomit & zero box-in-box)
                  const isOpen = Boolean(expandedGroupKeys[block.key]);
                  const condensedSteps = condenseActivitySteps(block.items, block.key);
                  const latestStep = condensedSteps[condensedSteps.length - 1];
                  const latestReadable = latestStep
                    ? { badge: latestStep.badge, headline: latestStep.headline }
                    : formatReadableAction(block.items[block.items.length - 1]);
                  const uniqueLabels = Array.from(
                    new Set(condensedSteps.map((s) => s.badge).filter(Boolean))
                  ).slice(0, 3);

                  return (
                    <div
                      key={block.key}
                      className={`group rounded-xl border p-3 text-xs transition-colors min-w-0 ${
                        block.hasError
                          ? "border-rose-500/40 border-l-4 border-l-rose-500 bg-rose-500/5"
                          : block.isAnomaly
                          ? "border-amber-500/40 border-l-4 border-l-amber-500 bg-amber-500/5"
                          : "border-[var(--border-hairline)] bg-[var(--bg-surface)]"
                      }`}
                    >
                      <div className="flex items-center justify-between gap-2 flex-wrap">
                        <div className="flex items-center gap-2 min-w-0 flex-wrap">
                          <button
                            type="button"
                            onClick={() =>
                              setExpandedGroupKeys((prev) => ({
                                ...prev,
                                [block.key]: !isOpen,
                              }))
                            }
                            className="inline-flex items-center gap-1 font-mono font-semibold text-slate-900 dark:text-[#F3EFE6] hover:underline"
                          >
                            {isOpen ? (
                              <ChevronDown className="w-3.5 h-3.5 text-slate-400" />
                            ) : (
                              <ChevronRight className="w-3.5 h-3.5 text-slate-400" />
                            )}
                            <span>
                              {block.worker}
                              {block.nodeId ? ` #${block.nodeId}` : ""}
                            </span>
                          </button>
                          <span className="text-[11px] text-[var(--text-muted)]">
                            {condensedSteps.length > 1
                              ? `${condensedSteps.length} 项动作 · ${uniqueLabels.join(" / ")}`
                              : latestReadable.badge}
                          </span>
                          {block.hasError && (
                            <span className="inline-flex items-center gap-1 px-1.5 py-0.5 rounded bg-rose-500/12 text-rose-700 dark:text-rose-300 text-[10px] font-semibold">
                              <AlertTriangle className="w-3 h-3" />
                              <span>异常</span>
                            </span>
                          )}
                          {block.isAnomaly && (
                            <span className="inline-flex items-center gap-1 px-1.5 py-0.5 rounded bg-amber-500/12 text-amber-700 dark:text-amber-300 text-[10px] font-semibold">
                              <AlertTriangle className="w-3 h-3" />
                              <span>空转</span>
                            </span>
                          )}
                        </div>

                        <div className="flex items-center gap-1.5 shrink-0">
                          <span className="text-[10.5px] text-slate-400">
                            {formatTimeAgo(block.ts)}
                          </span>
                          {block.nodeId && block.worker !== "planner" && (
                            <button
                              type="button"
                              onClick={() =>
                                onTargetWorker({
                                  intentId: block.nodeId!,
                                  worker: block.worker,
                                  summary: latestReadable.headline,
                                })
                              }
                              className="inline-flex items-center gap-1 px-1.5 py-0.5 rounded border border-slate-200 dark:border-slate-700 bg-[#FCFBF8] dark:bg-[#22201D] hover:border-emerald-500 text-[10.5px] text-slate-700 dark:text-slate-200"
                              title={`纠偏 ${block.worker}`}
                            >
                              <Crosshair className="w-3 h-3 text-emerald-600 dark:text-emerald-400" />
                              <span>纠偏</span>
                            </button>
                          )}
                          <button
                            type="button"
                            onClick={() =>
                              onInspectWorker(block.worker, block.nodeId)
                            }
                            className="inline-flex items-center gap-1 px-1.5 py-0.5 rounded border border-slate-200 dark:border-slate-700 bg-[#FCFBF8] dark:bg-[#22201D] hover:bg-[#EEEAE0] dark:hover:bg-[#2C2925] text-[10.5px] text-slate-600 dark:text-slate-300"
                          >
                            <Terminal className="w-3 h-3" />
                            <span>详情</span>
                          </button>
                        </div>
                      </div>

                      <div className="mt-1.5 text-[12px] text-slate-700 dark:text-slate-200 break-words pl-4">
                        {stripMarkdownNoise(latestReadable.headline)}
                      </div>

                      {(block.isAnomaly || block.hasError) && (
                        <div className="mt-2 pl-4 flex flex-wrap items-center gap-1.5">
                          <button
                            type="button"
                            onClick={() =>
                              onAttachContext({
                                kind: "goal",
                                label:
                                  block.isAnomaly
                                    ? "换方向追加突破点"
                                    : `基于 ${block.worker} 报错调整策略`,
                                prefixText: block.isAnomaly
                                  ? "当前 Planner 未产出新意图，请切换排查方向并优先深挖高价值资产："
                                  : `针对 ${block.worker} 刚才的执行异常（${latestReadable.headline.slice(0, 80)}），调整指令如下：`,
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

                      {isOpen && (
                        <div className="mt-2.5 ml-1.5 pl-3 border-l border-[var(--border-hairline)] divide-y divide-[var(--border-hairline)]/60">
                          {condensedSteps.map((cStep) => {
                            const step = cStep.primaryStep;
                            const rKey = cStep.key;
                            const cachedDetail =
                              typeof step.id === "number"
                                ? activityDetailCache[step.id]
                                : undefined;
                            const effDetail =
                              cachedDetail ?? step.detail ?? "";
                            const hasDet = Boolean(effDetail.trim());
                            const detOpen = Boolean(expandedActivityIds[rKey]);
                            const loadingDet =
                              typeof step.id === "number" &&
                              loadingActivityDetailId === step.id;
                            return (
                              <div key={rKey} className="py-1.5 first:pt-0.5 last:pb-0 space-y-1.5">
                                <div className="flex items-start justify-between gap-3">
                                  <div className="flex items-start gap-2 min-w-0 flex-1">
                                    <span
                                      className={`mt-1.5 w-1.5 h-1.5 rounded-full shrink-0 ${
                                        cStep.isError
                                          ? "bg-rose-500"
                                          : "bg-emerald-500/75"
                                      }`}
                                    />
                                    <div className="min-w-0 text-[12px] leading-relaxed">
                                      <span className="font-medium text-[var(--text-primary)] mr-1.5">
                                        {cStep.badge}
                                      </span>
                                      <span className="text-[var(--text-secondary)] break-words">
                                        {cStep.headline}
                                      </span>
                                    </div>
                                  </div>
                                  <div className="flex items-center gap-2 shrink-0 text-[10.5px] text-[var(--text-muted)] pt-0.5">
                                    <span>{formatTimeAgo(cStep.ts)}</span>
                                    {hasDet && (
                                      <button
                                        type="button"
                                        onClick={() =>
                                          onToggleActivityDetail(rKey, step)
                                        }
                                        className="text-[var(--text-secondary)] hover:text-[var(--text-primary)] hover:underline"
                                      >
                                        {loadingDet
                                          ? "加载..."
                                          : detOpen
                                          ? "收起"
                                          : "原始输出"}
                                      </button>
                                    )}
                                  </div>
                                </div>
                                {detOpen && hasDet && (
                                  <pre className="ml-3.5 p-2.5 rounded-lg bg-[#161513] text-[#F2EFE9] border border-[#2C2924] font-mono text-[10.5px] whitespace-pre-wrap break-all overflow-x-auto max-h-56">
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
                })
              )}
            </>
          )}

          {sendingOrContinuing && (
            <div className="flex items-center gap-2.5 text-xs text-slate-500 dark:text-slate-400 pt-1">
              <AgentAvatar
                avatar={currentChatAgent?.avatar}
                color={currentChatAgent?.color}
                size="sm"
              />
              <span className="inline-flex items-center gap-1.5">
                <Sparkles className="w-3.5 h-3.5 animate-pulse" />
                <span>正在处理请求并实时同步进展...</span>
              </span>
            </div>
          )}

          <div ref={bottomSentinelRef} />
        </div>
      </div>

      {/* Floating Unseen Live Items Pill when Scrolled Up */}
      {unseenCount > 0 && (feedTab === "all" || feedTab === "chat") && (
        <div className="absolute bottom-3 left-1/2 -translate-x-1/2 z-20 pointer-events-auto">
          <button
            type="button"
            onClick={() => scrollToBottom(true)}
            className="inline-flex items-center gap-1.5 px-3 py-1.5 rounded-full bg-[#1A1917] text-[#FAF8F4] dark:bg-[#F3EFE6] dark:text-[#141311] text-xs font-medium shadow-lg hover:opacity-95 transition-opacity"
          >
            <ArrowDown className="w-3.5 h-3.5" />
            <span>{unseenCount} 条新动态</span>
          </button>
        </div>
      )}
    </div>
  );
});

const ChatMessageItem = memo(function ChatMessageItem({
  message,
  agent,
  agentFallbackName,
  onCopy,
  copied,
}: {
  message: ConversationMessage;
  agent?: AgentRecord;
  agentFallbackName: string;
  onCopy: (content: string) => void;
  copied: boolean;
}) {
  const [traceOpen, setTraceOpen] = useState(false);
  const isUser = message.role === "user";

  if (isUser) {
    return (
      <div className="flex flex-col items-end min-w-0">
        <div className="max-w-[85%] sm:max-w-[78%] rounded-2xl rounded-br-md px-4 py-2.5 bg-[#EEEAE0] dark:bg-[#252320] text-slate-900 dark:text-[#F3EFE6] text-[14px] leading-relaxed whitespace-pre-wrap break-words">
          {message.content}
        </div>
        <span className="text-[10.5px] text-slate-400 mt-1 px-1">
          {formatDateTime(message.created_at)}
        </span>
      </div>
    );
  }

  const traces = message.tool_calls || [];
  const totalMs = traces.reduce((sum, t) => sum + (t.duration_ms || 0), 0);
  const hasErr = traces.some((t) => t.is_error);

  return (
    <div className="w-full space-y-2 min-w-0 group">
      <div className="flex items-center justify-between gap-2">
        <div className="flex items-center gap-2 min-w-0">
          <AgentAvatar
            avatar={agent?.avatar}
            color={agent?.color}
            size="sm"
          />
          <span className="text-xs font-semibold text-slate-800 dark:text-slate-100 truncate">
            {agent?.name || agentFallbackName}
          </span>
          <span className="text-[11px] text-slate-400 shrink-0">
            {formatDateTime(message.created_at)}
          </span>
        </div>
        <button
          type="button"
          onClick={() => onCopy(message.content)}
          className="opacity-0 group-hover:opacity-100 focus:opacity-100 inline-flex items-center gap-1 px-2 py-0.5 rounded text-[11px] text-slate-400 hover:text-slate-700 dark:hover:text-slate-200 hover:bg-[#EEEAE0] dark:hover:bg-[#24221F] transition-opacity"
          title="复制回复"
        >
          {copied ? (
            <>
              <Check className="w-3 h-3 text-emerald-500" />
              <span>已复制</span>
            </>
          ) : (
            <>
              <Copy className="w-3 h-3" />
              <span>复制</span>
            </>
          )}
        </button>
      </div>

      {traces.length > 0 && (
        <div className="space-y-2">
          <button
            type="button"
            onClick={() => setTraceOpen((o) => !o)}
            className="inline-flex items-center gap-1.5 px-2.5 py-1 rounded-full border border-slate-200 dark:border-slate-700/80 bg-[#FAF8F4] dark:bg-[#1E1D1A] hover:bg-[#EEEAE0] dark:hover:bg-[#262420] text-[11.5px] text-slate-600 dark:text-slate-300 transition-colors"
          >
            <span
              className={`w-1.5 h-1.5 rounded-full ${
                hasErr ? "bg-rose-500" : "bg-emerald-500"
              }`}
            />
            <Wrench className="w-3 h-3 text-slate-400" />
            <span>
              已调用 {traces.length} 个工具 · {totalMs}ms
            </span>
            {traceOpen ? (
              <ChevronDown className="w-3 h-3 text-slate-400" />
            ) : (
              <ChevronRight className="w-3 h-3 text-slate-400" />
            )}
          </button>

          {traceOpen && (
            <div className="border-l-2 border-slate-200 dark:border-slate-700 pl-3 ml-1.5 space-y-2">
              {traces.map((tr, idx) => (
                <div
                  key={idx}
                  className="rounded-xl border border-slate-200 dark:border-slate-800 bg-[#FAF8F4] dark:bg-[#141311] p-2.5 text-xs space-y-1 min-w-0"
                >
                  <div className="flex items-center justify-between gap-2 font-mono">
                    <span
                      className={
                        tr.is_error
                          ? "text-rose-600 dark:text-rose-400 font-semibold"
                          : "text-slate-900 dark:text-[#F3EFE6] font-semibold"
                      }
                    >
                      {tr.tool}
                    </span>
                    <span className="text-[10.5px] text-slate-400 tabular-nums shrink-0">
                      {tr.duration_ms}ms
                    </span>
                  </div>
                  {tr.input_preview && (
                    <div className="text-[11px] text-slate-500 dark:text-slate-400 font-mono truncate">
                      入参: {tr.input_preview}
                    </div>
                  )}
                  {tr.output_preview && (
                    <div className="text-[11px] text-slate-700 dark:text-slate-300 font-mono whitespace-pre-wrap break-all max-h-40 overflow-y-auto">
                      {tr.output_preview}
                    </div>
                  )}
                </div>
              ))}
            </div>
          )}
        </div>
      )}

      <div className="pl-0.5 min-w-0">
        <MarkdownContent content={message.content} />
      </div>
    </div>
  );
});
