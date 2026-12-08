import { Check, Copy, Play } from "lucide-react";
import { SkeletonTable } from "../../components/ui/Skeleton";
import {
  CATEGORY_LABELS,
  formatTimeAgo,
  TRIAGE_LABELS,
} from "../../lib/format";
import {
  formatAssetTarget,
  httpStatusBadgeClass,
  PRIORITY_BADGE,
  ScoredAsset,
} from "../../lib/priority";
import { Asset } from "../../types";
import { PriorityMode } from "./assetsTypes";

export function AssetsTable({
  scoredAssets,
  loading,
  loadingMore,
  hasMore,
  selectedIds,
  copiedId,
  quickDispatchId,
  priorityMode,
  onToggleAll,
  onToggleSelect,
  onOpenDetail,
  onCopyTarget,
  onQuickDispatch,
  onMarkDone,
  onLoadMore,
  onResetPriority,
}: {
  scoredAssets: ScoredAsset[];
  loading: boolean;
  loadingMore: boolean;
  hasMore: boolean;
  selectedIds: number[];
  copiedId: number | null;
  quickDispatchId: number | null;
  priorityMode: PriorityMode;
  onToggleAll: () => void;
  onToggleSelect: (id: number) => void;
  onOpenDetail: (a: Asset) => void;
  onCopyTarget: (a: Asset) => void;
  onQuickDispatch: (a: Asset) => void;
  onMarkDone: (id: number) => void;
  onLoadMore: () => void;
  onResetPriority: () => void;
}) {
  if (loading && scoredAssets.length === 0) {
    return (
      <div className="flex-1 overflow-y-auto">
        <SkeletonTable rows={10} cols={6} />
      </div>
    );
  }

  return (
    <div className="flex-1 min-h-0 overflow-auto">
      <table className="w-full text-left text-xs border-collapse">
        <thead className="sticky top-0 z-10 bg-subtle/95 backdrop-blur-sm border-b border-hairline text-[11px] font-semibold uppercase tracking-[0.04em] text-ink-muted">
          <tr>
            <th className="px-3 py-2.5 w-9">
              <input
                type="checkbox"
                checked={
                  scoredAssets.length > 0 &&
                  selectedIds.length === scoredAssets.length
                }
                onChange={onToggleAll}
              />
            </th>
            <th className="px-2.5 py-2.5 w-16">优先级</th>
            <th className="px-3 py-2.5">目标与命中依据</th>
            <th className="px-3 py-2.5 hidden md:table-cell">分类 / 指纹</th>
            <th className="px-2.5 py-2.5 w-20">状态码</th>
            <th className="px-2.5 py-2.5 w-20">处置</th>
            <th className="px-3 py-2.5 text-right w-32">操作</th>
          </tr>
        </thead>
        <tbody className="divide-y divide-hairline">
          {!loading && scoredAssets.length === 0 && (
            <tr>
              <td colSpan={7} className="p-12 text-center text-ink-muted">
                当前筛选条件下暂无资产。
                {priorityMode !== "all" && (
                  <button
                    type="button"
                    onClick={onResetPriority}
                    className="ml-2 text-ink-primary underline"
                  >
                    切换查看全部优先级
                  </button>
                )}
              </td>
            </tr>
          )}
          {scoredAssets.map(({ asset: a, priority }) => {
            const tri =
              TRIAGE_LABELS[a.triage_status] || TRIAGE_LABELS.unprocessed;
            const pMeta = PRIORITY_BADGE[priority.tier];
            const targetLabel = formatAssetTarget(a);
            return (
              <tr
                key={a.id}
                className="group hover:bg-subtle/60 transition-colors"
              >
                <td className="px-3 py-2.5">
                  <input
                    type="checkbox"
                    checked={selectedIds.includes(a.id)}
                    onChange={() => onToggleSelect(a.id)}
                  />
                </td>
                <td className="px-2.5 py-2.5 whitespace-nowrap">
                  <span
                    className={`inline-flex items-center gap-1 px-1.5 py-0.5 rounded border font-mono text-[10.5px] font-semibold ${pMeta.cls}`}
                    title={`评分 ${priority.score} · ${priority.reasons.join(" / ")}`}
                  >
                    <span className={`w-1.5 h-1.5 rounded-full ${pMeta.dot}`} />
                    {pMeta.short}
                  </span>
                </td>
                <td className="px-3 py-2.5 max-w-[320px]">
                  <div className="flex items-center gap-1.5 min-w-0">
                    <button
                      type="button"
                      onClick={() => onOpenDetail(a)}
                      className="font-mono text-[12.5px] font-medium text-ink-primary hover:underline truncate text-left"
                      title={targetLabel}
                    >
                      {targetLabel}
                    </button>
                    {(a.live_findings_count ?? 0) > 0 && (
                      <span className="shrink-0 px-1.5 py-0.5 rounded text-[10px] font-mono font-semibold bg-emerald-500/15 text-emerald-700 dark:text-emerald-300 border border-emerald-500/30">
                        LIVE {a.verified_tier || ""} ×{a.live_findings_count}
                      </span>
                    )}
                    {(a.live_findings_count ?? 0) === 0 &&
                      (a.dead_findings_count ?? 0) > 0 && (
                        <span className="shrink-0 px-1.5 py-0.5 rounded text-[10px] font-mono bg-subtle text-ink-muted border border-hairline">
                          已过滤死链 ×{a.dead_findings_count}
                        </span>
                      )}
                  </div>
                  <div className="text-[11px] text-ink-muted flex items-center gap-1.5 mt-0.5 truncate">
                    {priority.reasons.length > 0 && (
                      <span className="text-ink-secondary font-medium truncate">
                        {priority.reasons.join(" · ")}
                      </span>
                    )}
                    {a.title && (
                      <>
                        {priority.reasons.length > 0 && <span>·</span>}
                        <span className="truncate">{a.title}</span>
                      </>
                    )}
                    {!priority.reasons.length && !a.title && (
                      <span>
                        {a.kind}
                        {a.proto_or_method ? ` · ${a.proto_or_method}` : ""}
                      </span>
                    )}
                  </div>
                </td>
                <td className="px-3 py-2.5 hidden md:table-cell max-w-[200px]">
                  <div className="text-[11.5px] text-ink-secondary truncate">
                    {CATEGORY_LABELS[a.category] || a.category}
                  </div>
                  {a.props?.technologies && a.props.technologies.length > 0 && (
                    <div className="flex flex-wrap gap-1 mt-1">
                      {a.props.technologies.slice(0, 2).map((t) => (
                        <span
                          key={t}
                          className="text-[10px] font-mono px-1.5 py-0.5 rounded bg-subtle text-ink-secondary"
                        >
                          {t}
                        </span>
                      ))}
                    </div>
                  )}
                </td>
                <td className="px-2.5 py-2.5 whitespace-nowrap">
                  {a.status_code > 0 ? (
                    <span
                      className={`px-1.5 py-0.5 rounded border font-mono text-[10.5px] tabular-nums ${httpStatusBadgeClass(
                        a.status_code
                      )}`}
                    >
                      {a.status_code}
                    </span>
                  ) : (
                    <span className="text-ink-subtle font-mono">—</span>
                  )}
                </td>
                <td className="px-2.5 py-2.5 whitespace-nowrap">
                  <span
                    className={`px-1.5 py-0.5 rounded-md border text-[10.5px] ${tri.tone}`}
                  >
                    {tri.label}
                  </span>
                </td>
                <td className="px-3 py-2.5 whitespace-nowrap text-right">
                  <div className="inline-flex items-center gap-1 justify-end">
                    <span className="text-[11px] font-mono text-ink-muted tabular-nums group-hover:hidden">
                      {formatTimeAgo(a.last_seen)}
                    </span>
                    <div className="hidden group-hover:inline-flex items-center gap-1">
                      <button
                        type="button"
                        onClick={() => onCopyTarget(a)}
                        className="p-1 rounded border border-hairline bg-surface text-ink-muted hover:text-ink-primary"
                        title="复制目标"
                      >
                        {copiedId === a.id ? (
                          <Check className="w-3 h-3 text-emerald-500" />
                        ) : (
                          <Copy className="w-3 h-3" />
                        )}
                      </button>
                      <button
                        type="button"
                        disabled={quickDispatchId === a.id}
                        onClick={() => onQuickDispatch(a)}
                        className="inline-flex items-center gap-1 px-2 py-0.5 rounded border border-edge-strong bg-surface hover:bg-inverse hover:text-ink-inverse text-[11px] font-medium transition-colors"
                        title="针对该资产一键派发排查任务"
                      >
                        <Play className="w-3 h-3" />
                        <span>{quickDispatchId === a.id ? "..." : "排查"}</span>
                      </button>
                      {a.triage_status !== "done" && (
                        <button
                          type="button"
                          onClick={() => onMarkDone(a.id)}
                          className="p-1 rounded border border-hairline bg-surface text-emerald-600 dark:text-emerald-400 hover:bg-emerald-500/10"
                          title="标记已处理"
                        >
                          <Check className="w-3 h-3" />
                        </button>
                      )}
                    </div>
                  </div>
                </td>
              </tr>
            );
          })}
        </tbody>
      </table>

      {hasMore && scoredAssets.length > 0 && (
        <div className="p-3 border-t border-hairline flex justify-center">
          <button
            type="button"
            disabled={loadingMore}
            onClick={onLoadMore}
            className="sg-btn-secondary text-xs px-4 py-1.5"
          >
            {loadingMore ? "加载中..." : "加载更多资产"}
          </button>
        </div>
      )}
    </div>
  );
}
