import { memo, useMemo, useState } from "react";
import {
  ChevronDown,
  ChevronRight,
  Crosshair,
  History,
  Radio,
  Search,
  X,
} from "lucide-react";
import { AgentAvatar } from "../../components/AgentAvatar";
import {
  formatDurationMs,
  formatTimeAgo,
  parseWorkerIdentity,
} from "../../lib/format";
import {
  AgentRecord,
  ExplorationNodeItem,
  TaskActivityItem,
} from "../../types";
import {
  buildUnifiedExecutionFeed,
  ExecutionFeedKindFilter,
  ExecutionFeedRow,
  SteerTargetInfo,
  WorkerLane,
} from "./timelineModel";

function badgeClass(row: ExecutionFeedRow): string {
  if (row.isError) {
    return "bg-rose-500/12 text-rose-700 dark:text-rose-300 border-rose-500/30";
  }
  if (row.category === "verification") {
    return "bg-emerald-500/12 text-emerald-700 dark:text-emerald-300 border-emerald-500/30";
  }
  if (row.category === "assistant") {
    return "bg-amber-500/12 text-amber-800 dark:text-amber-300 border-amber-500/30";
  }
  if (row.category === "steer") {
    return "bg-cyan-500/12 text-cyan-800 dark:text-cyan-300 border-cyan-500/30";
  }
  return "bg-sky-500/10 text-sky-800 dark:text-sky-300 border-sky-500/25";
}

function formatClockTime(ts: number): string {
  if (!ts || ts <= 0) return "--:--:--";
  return new Date(ts * 1000).toLocaleTimeString("zh-CN", {
    hour: "2-digit",
    minute: "2-digit",
    second: "2-digit",
    hour12: false,
  });
}

/** Single clean paired execution step feed replacing overlapping waterfall/graph/swimlane canvases. */
export const RawStreamView = memo(function RawStreamView({
  activities,
  intents = [],
  workerLanes = [],
  taskStatus,
  workerFilter = "all",
  onClearWorkerFilter,
  onTargetWorker,
  agents = [],
  expandedActivityIds,
  activityDetailCache,
  loadingActivityDetailId,
  onToggleActivityDetail,
  onInspectWorker,
  onInspectNode,
  onLoadOlder,
  loadingOlder = false,
  hasMoreOlder = true,
}: {
  activities: TaskActivityItem[];
  intents?: ExplorationNodeItem[];
  workerLanes?: WorkerLane[];
  taskStatus?: string;
  workerFilter?: string;
  onClearWorkerFilter?: () => void;
  onTargetWorker?: (target: SteerTargetInfo) => void;
  agents?: AgentRecord[];
  expandedActivityIds: Record<string, boolean>;
  activityDetailCache: Record<number, string>;
  loadingActivityDetailId: number | null;
  onToggleActivityDetail: (rowKey: string, act: TaskActivityItem) => void;
  onInspectWorker: (workerName: string, nodeId?: number | null) => void;
  onInspectNode?: (nodeId: number, hint?: ExplorationNodeItem | null) => void;
  onLoadOlder?: () => void;
  loadingOlder?: boolean;
  hasMoreOlder?: boolean;
}) {
  const [kindFilter, setKindFilter] = useState<ExecutionFeedKindFilter>("all");
  const [searchText, setSearchText] = useState("");

  const isTaskRunning = taskStatus === "running" || taskStatus === "settling";

  const runningLanes = useMemo(() => {
    if (!isTaskRunning) return [];
    const active = workerLanes.filter(
      (l) =>
        l.isRunning && l.activeIntent && l.activeIntent.state === "running"
    );
    if (workerFilter === "all" || workerFilter === "errors") return active;
    const filterSlot = parseWorkerIdentity(workerFilter, undefined, agents).slotId;
    return active.filter(
      (l) => l.worker === filterSlot || l.worker === workerFilter
    );
  }, [isTaskRunning, workerLanes, workerFilter, agents]);

  const intentById = useMemo(() => {
    const map = new Map<number, ExplorationNodeItem>();
    for (const it of intents) map.set(it.id, it);
    return map;
  }, [intents]);

  const rows = useMemo(
    () =>
      buildUnifiedExecutionFeed({
        activities,
        intents,
        agents,
        taskStatus,
        workerFilter,
        kindFilter,
        searchText,
      }),
    [activities, intents, agents, taskStatus, workerFilter, kindFilter, searchText]
  );

  const filterBadgeLabel = useMemo(() => {
    if (workerFilter === "all") return "";
    if (workerFilter === "errors") return "仅异常步骤";
    const parsed = parseWorkerIdentity(workerFilter, undefined, agents);
    return parsed.displaySlot || workerFilter;
  }, [workerFilter, agents]);

  return (
    <div className="space-y-3">
      {/* Live Running Strip — omitted cleanly when task is idle */}
      {runningLanes.length > 0 && (
        <div className="rounded-xl border border-emerald-500/30 bg-emerald-500/[0.04] dark:bg-emerald-500/[0.08] px-3 py-2 space-y-1.5">
          <div className="flex items-center gap-1.5 text-[11px] font-semibold text-emerald-700 dark:text-emerald-300">
            <Radio className="w-3.5 h-3.5 animate-pulse shrink-0" />
            <span>当前正在执行 · {runningLanes.length}</span>
          </div>
          <div className="space-y-1">
            {runningLanes.map((lane) => {
              const intent = lane.activeIntent!;
              const id =
                lane.identity ?? parseWorkerIdentity(lane.worker, undefined, agents);
              const latestStep =
                lane.condensed.length > 0
                  ? lane.condensed[lane.condensed.length - 1]
                  : null;
              return (
                <div
                  key={lane.worker}
                  className="flex items-center justify-between gap-2 text-xs rounded-lg bg-surface/85 border border-hairline px-2.5 py-1.5 min-w-0"
                >
                  <div className="flex items-center gap-2 min-w-0 flex-1">
                    <span className="w-1.5 h-1.5 rounded-full bg-emerald-500 animate-pulse shrink-0" />
                    <button
                      type="button"
                      onClick={() => onInspectWorker(lane.worker, intent.id)}
                      className="inline-flex items-center gap-1 font-mono font-semibold text-ink-primary hover:underline shrink-0"
                    >
                      <AgentAvatar
                        avatar={id.avatar}
                        color={id.color}
                        size="xs"
                        className="!w-4 !h-4 !rounded"
                      />
                      <span>{id.displaySlot}</span>
                    </button>
                    <button
                      type="button"
                      onClick={() =>
                        onInspectNode
                          ? onInspectNode(intent.id, intent)
                          : onInspectWorker(lane.worker, intent.id)
                      }
                      className="px-1.5 py-0.5 rounded border border-hairline text-[10.5px] font-mono text-ink-secondary hover:text-ink-primary shrink-0"
                    >
                      #{intent.id}
                    </button>
                    <span className="truncate text-ink-primary">
                      {latestStep?.headline || intent.summary}
                    </span>
                  </div>
                  {onTargetWorker && (
                    <button
                      type="button"
                      onClick={() =>
                        onTargetWorker({
                          intentId: intent.id,
                          worker: lane.worker,
                          summary: intent.summary,
                        })
                      }
                      className="inline-flex items-center gap-1 px-2 py-0.5 rounded border border-hairline bg-canvas hover:border-emerald-500 text-[11px] text-ink-secondary hover:text-emerald-600 shrink-0"
                    >
                      <Crosshair className="w-3 h-3" />
                      <span>纠偏</span>
                    </button>
                  )}
                </div>
              );
            })}
          </div>
        </div>
      )}

      {/* Filter & Search Toolbar */}
      <div className="flex items-center justify-between gap-2 flex-wrap">
        <div className="flex items-center gap-2 flex-wrap">
          <div className="inline-flex items-center rounded-lg border border-hairline bg-surface p-0.5 text-[11px] flex-wrap">
            {(
              [
                { id: "all", label: "全部" },
                { id: "tools", label: "工具/命令" },
                { id: "assistant", label: "推理决策" },
                { id: "verification", label: "验活/战果" },
                { id: "steer", label: "纠偏/委派" },
                { id: "error", label: "异常" },
              ] as const
            ).map((f) => (
              <button
                key={f.id}
                type="button"
                onClick={() => setKindFilter(f.id)}
                className={`px-2 py-0.5 rounded-md transition-colors ${
                  kindFilter === f.id
                    ? "bg-inverse text-ink-inverse font-medium"
                    : "text-ink-muted hover:text-ink-primary"
                }`}
              >
                {f.label}
              </button>
            ))}
          </div>

          {workerFilter !== "all" && onClearWorkerFilter && (
            <button
              type="button"
              onClick={onClearWorkerFilter}
              className="inline-flex items-center gap-1 px-2 py-0.5 rounded-md border border-edge bg-subtle text-[11px] font-medium text-ink-primary hover:bg-hover"
              title="清除顶部成员过滤"
            >
              <span>仅看: {filterBadgeLabel}</span>
              <X className="w-3 h-3 text-ink-muted" />
            </button>
          )}
        </div>

        <div className="flex items-center gap-2">
          <div className="relative">
            <Search className="w-3 h-3 text-ink-muted absolute left-2 top-1/2 -translate-y-1/2 pointer-events-none" />
            <input
              type="text"
              value={searchText}
              onChange={(e) => setSearchText(e.target.value)}
              placeholder="过滤命令 / URL / 内容 / #ID"
              className="sg-input h-7 pl-6 pr-2 text-[11px] w-44 sm:w-56"
            />
          </div>
          <span className="text-[11px] font-mono text-ink-muted tabular-nums">
            {rows.length} 步
          </span>
        </div>
      </div>

      {/* Paired Execution Feed */}
      {rows.length === 0 ? (
        <div className="py-10 text-center text-xs text-ink-muted rounded-xl border border-dashed border-hairline">
          暂无匹配执行记录
        </div>
      ) : (
        <div className="rounded-xl border border-hairline bg-surface divide-y divide-hairline">
          {rows.map((row) => {
            const act = row.primaryStep;
            const id = row.identity;
            const cachedDetail =
              typeof act.id === "number" ? activityDetailCache[act.id] : undefined;
            const effectiveDetail = cachedDetail ?? act.detail ?? "";
            const trimmedInput = (row.callInput || "").trim();
            const trimmedDetail = effectiveDetail.trim();
            const hasDistinctInput =
              Boolean(trimmedInput) && trimmedInput !== trimmedDetail;
            const hasExpandable = Boolean(trimmedDetail || trimmedInput);
            const isOpen = Boolean(expandedActivityIds[row.key]);
            const isLoadingFull =
              typeof act.id === "number" && loadingActivityDetailId === act.id;
            const tokTotal = row.inputTokens + row.outputTokens;
            const showPersona =
              row.slotId !== "planner" &&
              !id.isVerifier &&
              !id.isRetester &&
              id.personaKey !== "worker" &&
              id.personaKey !== row.slotId;

            return (
              <div
                key={row.key}
                style={{
                  contentVisibility: "auto",
                  containIntrinsicSize: "0 72px",
                }}
                className={`px-3.5 py-2.5 text-xs space-y-1.5 min-w-0 ${
                  row.isError ? "bg-rose-500/[0.04]" : ""
                }`}
              >
                <div className="flex items-center justify-between gap-2 flex-wrap">
                  <div className="flex items-center gap-1.5 flex-wrap min-w-0">
                    <span
                      className="font-mono text-[10.5px] text-ink-muted tabular-nums shrink-0"
                      title={formatTimeAgo(row.ts)}
                    >
                      {formatClockTime(row.ts)}
                    </span>

                    <button
                      type="button"
                      onClick={() => onInspectWorker(row.slotId, row.nodeId)}
                      className="inline-flex items-center gap-1 px-1.5 py-0.5 rounded bg-subtle hover:bg-hover font-mono text-[11px] font-semibold text-ink-primary shrink-0"
                    >
                      <AgentAvatar
                        avatar={id.avatar}
                        color={id.color}
                        size="xs"
                        className="!w-3.5 !h-3.5 !rounded"
                      />
                      <span>{id.displaySlot}</span>
                      {showPersona && (
                        <span className="font-sans font-normal text-[10px] text-ink-muted">
                          @{id.personaName}
                        </span>
                      )}
                    </button>

                    {row.nodeId != null && (
                      <button
                        type="button"
                        onClick={() =>
                          onInspectNode
                            ? onInspectNode(
                                row.nodeId!,
                                intentById.get(row.nodeId!) ?? null
                              )
                            : onInspectWorker(row.slotId, row.nodeId)
                        }
                        title={row.intentSummary || `节点 #${row.nodeId}`}
                        className="px-1.5 py-0.5 rounded border border-hairline text-[10px] font-mono text-ink-muted hover:text-ink-primary shrink-0"
                      >
                        #{row.nodeId}
                      </button>
                    )}

                    <span
                      className={`px-1.5 py-0.5 rounded border font-mono text-[10.5px] font-medium shrink-0 ${badgeClass(
                        row
                      )}`}
                    >
                      {row.badge}
                    </span>

                    {row.inFlight && (
                      <span className="px-1.5 py-0.5 rounded bg-emerald-500/15 text-emerald-700 dark:text-emerald-300 text-[10px] font-semibold animate-pulse shrink-0">
                        执行中
                      </span>
                    )}

                    {row.isError && (
                      <span className="px-1.5 py-0.5 rounded bg-rose-500/15 text-rose-700 dark:text-rose-300 text-[10px] font-semibold shrink-0">
                        报错
                      </span>
                    )}
                  </div>

                  <div className="flex items-center gap-2.5 shrink-0 font-mono text-[10.5px] text-ink-muted tabular-nums">
                    {row.durationMs > 0 && (
                      <span>{formatDurationMs(row.durationMs)}</span>
                    )}
                    {tokTotal > 0 && (
                      <span>
                        {row.inputTokens}↑/{row.outputTokens}↓
                        {row.cacheReadTokens > 0
                          ? ` · KV ${row.cacheReadTokens}`
                          : ""}
                      </span>
                    )}
                    {hasExpandable && (
                      <button
                        type="button"
                        onClick={() => onToggleActivityDetail(row.key, act)}
                        className="inline-flex items-center gap-0.5 font-sans text-[11px] text-ink-secondary hover:text-ink-primary hover:underline"
                      >
                        {isOpen ? (
                          <ChevronDown className="w-3 h-3" />
                        ) : (
                          <ChevronRight className="w-3 h-3" />
                        )}
                        <span>
                          {isLoadingFull ? "加载..." : isOpen ? "收起" : "详情"}
                        </span>
                      </button>
                    )}
                  </div>
                </div>

                <div
                  className={`text-[12.5px] leading-relaxed text-ink-primary break-words ${
                    isOpen ? "whitespace-pre-wrap" : "line-clamp-2"
                  }`}
                >
                  {row.headline}
                </div>

                {!isOpen && row.subline && row.subline !== row.headline && (
                  <div className="font-mono text-[11px] text-ink-muted truncate">
                    {row.subline}
                  </div>
                )}

                {isOpen && hasExpandable && (
                  <div className="space-y-1.5 pt-0.5">
                    {hasDistinctInput && (
                      <div className="space-y-1">
                        <div className="text-[10px] font-mono uppercase tracking-wider text-ink-muted">
                          输入 / 命令
                        </div>
                        <pre className="p-2.5 rounded-lg bg-code text-[#F2EFE9] border border-white/10 font-mono text-[11px] whitespace-pre-wrap break-all overflow-x-auto max-h-48">
                          {trimmedInput}
                        </pre>
                      </div>
                    )}
                    {(trimmedDetail || (isLoadingFull && cachedDetail === undefined)) && (
                      <div className="space-y-1">
                        {hasDistinctInput && (
                          <div className="text-[10px] font-mono uppercase tracking-wider text-ink-muted">
                            输出 / 结果
                          </div>
                        )}
                        <pre className="p-2.5 rounded-lg bg-code text-[#F2EFE9] border border-white/10 font-mono text-[11px] whitespace-pre-wrap break-all overflow-x-auto max-h-64">
                          {isLoadingFull && cachedDetail === undefined
                            ? "正在按需加载完整输出..."
                            : effectiveDetail}
                        </pre>
                      </div>
                    )}
                  </div>
                )}
              </div>
            );
          })}
        </div>
      )}

      {/* Cursor Pagination: Load Older Historical Activities */}
      {onLoadOlder && activities.length >= 60 && hasMoreOlder && (
        <div className="flex justify-center pt-1">
          <button
            type="button"
            disabled={loadingOlder}
            onClick={onLoadOlder}
            className="sg-btn-secondary text-xs py-1.5 px-4"
          >
            <History className="w-3.5 h-3.5" />
            <span>
              {loadingOlder
                ? "正在分页加载更早记录..."
                : `加载更早历史事件（当前已载入 ${activities.length} 条）`}
            </span>
          </button>
        </div>
      )}
    </div>
  );
});
