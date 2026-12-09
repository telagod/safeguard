import { memo, useMemo, useState } from "react";
import { ChevronDown, ChevronRight, History, Search } from "lucide-react";
import {
  formatDurationMs,
  formatReadableAction,
  formatTimeAgo,
  parseWorkerIdentity,
} from "../../lib/format";
import { AgentRecord, TaskActivityItem } from "../../types";

type StreamKindFilter =
  | "all"
  | "assistant"
  | "tools"
  | "handoff"
  | "steer"
  | "verification"
  | "error";

export const RawStreamView = memo(function RawStreamView({
  activities,
  agents,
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
  agents?: AgentRecord[];
  expandedActivityIds: Record<string, boolean>;
  activityDetailCache: Record<number, string>;
  loadingActivityDetailId: number | null;
  onToggleActivityDetail: (rowKey: string, act: TaskActivityItem) => void;
  onInspectWorker: (workerName: string, nodeId?: number | null) => void;
  onInspectNode?: (nodeId: number) => void;
  onLoadOlder?: () => void;
  loadingOlder?: boolean;
  hasMoreOlder?: boolean;
}) {
  const [kindFilter, setKindFilter] = useState<StreamKindFilter>("all");
  const [searchText, setSearchText] = useState("");

  const filtered = useMemo(() => {
    const q = searchText.trim().toLowerCase();
    return activities.filter((act) => {
      if (kindFilter === "error" && !act.is_error && act.kind !== "error" && act.kind !== "planner_idle") {
        return false;
      }
      if (kindFilter === "assistant" && act.kind !== "assistant") return false;
      if (
        kindFilter === "tools" &&
        act.kind !== "tool_use" &&
        act.kind !== "tool_result"
      ) {
        return false;
      }
      if (
        kindFilter === "handoff" &&
        act.kind !== "handoff_start" &&
        act.kind !== "handoff_done"
      ) {
        return false;
      }
      if (
        kindFilter === "steer" &&
        act.kind !== "steer_queued" &&
        act.kind !== "steer_applied" &&
        act.kind !== "operator_directive"
      ) {
        return false;
      }
      if (kindFilter === "verification" && act.kind !== "verification") {
        return false;
      }
      if (!q) return true;
      return (
        (act.worker || "").toLowerCase().includes(q) ||
        (act.tool || "").toLowerCase().includes(q) ||
        (act.summary || "").toLowerCase().includes(q) ||
        (act.detail || "").toLowerCase().includes(q) ||
        (act.agent_key || "").toLowerCase().includes(q) ||
        (act.node_id != null && `#${act.node_id}`.includes(q))
      );
    });
  }, [activities, kindFilter, searchText]);

  return (
    <div className="space-y-2.5">
      {/* Stream Filter Bar */}
      <div className="flex items-center justify-between gap-2 flex-wrap">
        <div className="inline-flex items-center rounded-lg border border-hairline bg-surface p-0.5 text-[11px] flex-wrap">
          {(
            [
              { id: "all", label: "全部" },
              { id: "tools", label: "工具调用" },
              { id: "assistant", label: "LLM 推理" },
              { id: "handoff", label: "委派交接" },
              { id: "steer", label: "纠偏/指令" },
              { id: "verification", label: "验活" },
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

        <div className="flex items-center gap-2">
          <div className="relative">
            <Search className="w-3 h-3 text-ink-muted absolute left-2 top-1/2 -translate-y-1/2 pointer-events-none" />
            <input
              type="text"
              value={searchText}
              onChange={(e) => setSearchText(e.target.value)}
              placeholder="过滤工具 / 内容 / #ID"
              className="sg-input h-7 pl-6 pr-2 text-[11px] w-44 sm:w-56"
            />
          </div>
          <span className="text-[11px] font-mono text-ink-muted tabular-nums">
            {filtered.length}/{activities.length}
          </span>
        </div>
      </div>

      {filtered.length === 0 ? (
        <div className="py-10 text-center text-xs text-ink-muted rounded-xl border border-dashed border-hairline">
          暂无匹配执行轨迹
        </div>
      ) : (
        <div className="rounded-xl border border-hairline bg-surface divide-y divide-hairline">
          {filtered.map((act, idx) => {
            const rowKey = String(act.id ?? `raw-${act.created_at}-${idx}`);
            const readable = formatReadableAction(act);
            const id = parseWorkerIdentity(
              act.worker || "agent",
              act.agent_key,
              agents
            );
            const cachedDetail =
              typeof act.id === "number" ? activityDetailCache[act.id] : undefined;
            const effectiveDetail = cachedDetail ?? act.detail ?? "";
            const hasDetail = Boolean(effectiveDetail.trim());
            const isOpen = Boolean(expandedActivityIds[rowKey]);
            const isLoadingFull =
              typeof act.id === "number" && loadingActivityDetailId === act.id;
            const tokTotal = (act.input_tokens ?? 0) + (act.output_tokens ?? 0);
            const durMs = act.duration_ms ?? 0;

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
                        onInspectWorker(id.slotId, act.node_id ?? null)
                      }
                      className="px-1.5 py-0.5 rounded bg-subtle hover:bg-hover font-mono text-[10.5px] font-semibold text-ink-primary"
                    >
                      {id.displaySlot}
                      {id.personaKey &&
                      id.personaKey !== id.slotId &&
                      id.personaKey !== "worker"
                        ? `@${id.personaName}`
                        : ""}
                    </button>
                    {act.node_id != null && (
                      <button
                        type="button"
                        onClick={() =>
                          onInspectNode
                            ? onInspectNode(act.node_id!)
                            : onInspectWorker(id.slotId, act.node_id)
                        }
                        className="px-1.5 py-0.5 rounded border border-hairline text-[10px] font-mono text-ink-muted hover:text-ink-primary"
                      >
                        #{act.node_id}
                      </button>
                    )}
                    <span className="font-mono text-[11px] text-ink-secondary">
                      {readable.badge}
                    </span>
                    {act.is_error && (
                      <span className="px-1 rounded bg-rose-500/15 text-rose-700 dark:text-rose-300 text-[10px] font-semibold">
                        报错
                      </span>
                    )}
                    {durMs > 0 && (
                      <span className="text-[10px] font-mono text-ink-muted tabular-nums">
                        {formatDurationMs(durMs)}
                      </span>
                    )}
                    {tokTotal > 0 && (
                      <span className="text-[10px] font-mono text-ink-muted tabular-nums">
                        {act.input_tokens ?? 0}↑/{act.output_tokens ?? 0}↓
                        {(act.cache_read_tokens ?? 0) > 0
                          ? ` · KV ${act.cache_read_tokens}`
                          : ""}
                      </span>
                    )}
                  </div>
                  <div className="flex items-center gap-2 shrink-0">
                    <span className="text-[10px] text-ink-muted">
                      {formatTimeAgo(Number(act.created_at || 0))}
                    </span>
                    {hasDetail && (
                      <button
                        type="button"
                        onClick={() => onToggleActivityDetail(rowKey, act)}
                        className="inline-flex items-center gap-0.5 text-[10.5px] text-ink-secondary hover:text-ink-primary hover:underline"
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
                <div className="text-[11.5px] text-ink-primary break-words">
                  {readable.headline}
                </div>
                {!isOpen &&
                  readable.subline &&
                  readable.subline !== readable.headline && (
                    <div className="font-mono text-[10.5px] text-ink-muted truncate">
                      {readable.subline}
                    </div>
                  )}
                {isOpen && hasDetail && (
                  <pre className="p-2.5 rounded-lg bg-code text-[#F2EFE9] border border-white/10 font-mono text-[11px] whitespace-pre-wrap break-all overflow-x-auto max-h-64">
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
