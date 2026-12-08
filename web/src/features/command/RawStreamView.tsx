import { memo } from "react";
import { ChevronDown, ChevronRight } from "lucide-react";
import { formatReadableAction, formatTimeAgo } from "../../lib/format";
import { TaskActivityItem } from "../../types";

export const RawStreamView = memo(function RawStreamView({
  activities,
  expandedActivityIds,
  activityDetailCache,
  loadingActivityDetailId,
  onToggleActivityDetail,
  onInspectWorker,
}: {
  activities: TaskActivityItem[];
  expandedActivityIds: Record<string, boolean>;
  activityDetailCache: Record<number, string>;
  loadingActivityDetailId: number | null;
  onToggleActivityDetail: (rowKey: string, act: TaskActivityItem) => void;
  onInspectWorker: (workerName: string, nodeId?: number | null) => void;
}) {
  if (activities.length === 0) {
    return (
      <div className="py-10 text-center text-xs text-ink-muted rounded-xl border border-dashed border-hairline">
        暂无匹配执行轨迹
      </div>
    );
  }

  return (
    <div className="rounded-xl border border-hairline bg-surface divide-y divide-hairline">
      {activities.slice(0, 120).map((act, idx) => {
        const rowKey = String(act.id ?? `raw-${act.created_at}-${idx}`);
        const readable = formatReadableAction(act);
        const cachedDetail =
          typeof act.id === "number" ? activityDetailCache[act.id] : undefined;
        const effectiveDetail = cachedDetail ?? act.detail ?? "";
        const hasDetail = Boolean(effectiveDetail.trim());
        const isOpen = Boolean(expandedActivityIds[rowKey]);
        const isLoadingFull =
          typeof act.id === "number" && loadingActivityDetailId === act.id;
        const tokTotal = (act.input_tokens ?? 0) + (act.output_tokens ?? 0);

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
                    onInspectWorker(act.worker || "agent", act.node_id ?? null)
                  }
                  className="px-1.5 py-0.5 rounded bg-subtle hover:bg-hover font-mono text-[10.5px] font-semibold text-ink-primary"
                >
                  {act.worker || "agent"}
                  {act.node_id ? ` · #${act.node_id}` : ""}
                </button>
                <span className="font-mono text-[11px] text-ink-secondary">
                  {readable.badge}
                </span>
                {act.is_error && (
                  <span className="px-1 rounded bg-rose-500/15 text-rose-700 dark:text-rose-300 text-[10px] font-semibold">
                    报错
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
  );
});
