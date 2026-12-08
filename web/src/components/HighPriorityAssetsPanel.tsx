import { ArrowRight, Crosshair, Flame, Play, ShieldAlert } from "lucide-react";
import { CATEGORY_LABELS, formatTimeAgo } from "../lib/format";
import {
  formatAssetTarget,
  httpStatusBadgeClass,
  PRIORITY_BADGE,
  ScoredAsset,
} from "../lib/priority";
import { Asset } from "../types";
import { SkeletonList } from "./ui/Skeleton";

export function HighPriorityAssetsPanel({
  items,
  loading,
  limit = 7,
  compact = false,
  dispatchingAssetId,
  onDispatchAsset,
  onOpenAllHighPriority,
}: {
  items: ScoredAsset[];
  loading: boolean;
  limit?: number;
  compact?: boolean;
  dispatchingAssetId?: number | null;
  onDispatchAsset: (asset: Asset) => void;
  onOpenAllHighPriority: () => void;
}) {
  const highItems = items.filter(
    (x) => x.priority.tier === "P0" || x.priority.tier === "P1"
  );
  const p0Count = highItems.filter((x) => x.priority.tier === "P0").length;
  const p1Count = highItems.filter((x) => x.priority.tier === "P1").length;
  const visible = (highItems.length > 0 ? highItems : items).slice(0, limit);

  return (
    <div className="sg-card overflow-hidden flex flex-col min-w-0">
      {/* Header */}
      <div className="px-4 sm:px-5 py-3.5 border-b border-[var(--border-hairline)] flex items-center justify-between gap-3">
        <div className="flex items-center gap-2.5 min-w-0">
          <div className="w-7 h-7 rounded-lg bg-rose-500/12 border border-rose-500/25 text-rose-600 dark:text-rose-400 flex items-center justify-center shrink-0">
            <Flame className="w-3.5 h-3.5" />
          </div>
          <div className="min-w-0">
            <div className="flex items-center gap-2">
              <h2 className="sg-section-title truncate">高优先级待排查资产</h2>
              {p0Count > 0 && (
                <span className="px-1.5 py-0.5 rounded border text-[10px] font-mono font-semibold tabular-nums bg-rose-500/12 text-rose-700 dark:text-rose-300 border-rose-500/35">
                  P0 · {p0Count}
                </span>
              )}
              {p1Count > 0 && (
                <span className="px-1.5 py-0.5 rounded border text-[10px] font-mono font-semibold tabular-nums bg-orange-500/12 text-orange-700 dark:text-orange-300 border-orange-500/35">
                  P1 · {p1Count}
                </span>
              )}
            </div>
            {!compact && (
              <p className="text-[11.5px] text-slate-500 dark:text-slate-400 truncate mt-0.5">
                自动按暴露面风险评分排序（管理面 / 数据存储 / 认证入口 / API / 高敏指纹）
              </p>
            )}
          </div>
        </div>

        <button
          type="button"
          onClick={onOpenAllHighPriority}
          className="sg-btn-ghost text-xs py-1 px-2 shrink-0"
        >
          <span>全部高优</span>
          <ArrowRight className="w-3.5 h-3.5" />
        </button>
      </div>

      {/* Body */}
      <div className="flex-1 min-w-0">
        {loading && visible.length === 0 ? (
          <div className="px-4 sm:px-5 py-2">
            <SkeletonList rows={compact ? 4 : 6} />
          </div>
        ) : visible.length === 0 ? (
          <div className="py-10 px-4 text-center space-y-1.5">
            <ShieldAlert className="w-6 h-6 text-slate-300 dark:text-slate-600 mx-auto" />
            <div className="text-xs font-medium text-slate-600 dark:text-slate-300">
              当前暂无待处理的高优先级暴露面
            </div>
            <p className="text-[11px] text-slate-400">
              录入目标或同步 FOFA / Shodan / ScopeSentry 资产后会自动分级高亮
            </p>
          </div>
        ) : (
          <div className="divide-y divide-[var(--border-hairline)]">
            {visible.map(({ asset, priority }) => {
              const pMeta = PRIORITY_BADGE[priority.tier];
              const target = formatAssetTarget(asset);
              const busy = dispatchingAssetId === asset.id;
              return (
                <div
                  key={asset.id}
                  className="group px-4 sm:px-5 py-2.5 flex items-center justify-between gap-3 hover:bg-[var(--bg-subtle)]/70 transition-colors min-w-0"
                >
                  <div className="flex items-start gap-3 min-w-0 flex-1">
                    {/* Priority Pill */}
                    <span
                      className={`mt-0.5 px-1.5 py-0.5 rounded border text-[10.5px] font-mono font-semibold shrink-0 ${pMeta.cls}`}
                      title={`风险评分 ${priority.score} · ${priority.reasons.join(" / ")}`}
                    >
                      {pMeta.short}
                    </span>

                    <div className="min-w-0 flex-1">
                      <div className="flex items-center gap-2 min-w-0">
                        <span
                          className="font-mono text-[12.5px] font-medium text-slate-900 dark:text-[#F3F1EC] truncate"
                          title={target}
                        >
                          {target}
                        </span>
                        {asset.status_code > 0 && (
                          <span
                            className={`px-1.5 py-0.2 rounded border font-mono text-[10px] tabular-nums shrink-0 ${httpStatusBadgeClass(
                              asset.status_code
                            )}`}
                          >
                            {asset.status_code}
                          </span>
                        )}
                      </div>

                      <div className="mt-0.5 flex items-center gap-2 text-[11px] text-slate-500 dark:text-slate-400 min-w-0 flex-wrap">
                        <span className="shrink-0">
                          {CATEGORY_LABELS[asset.category] || asset.category}
                        </span>
                        {priority.reasons.length > 0 && (
                          <>
                            <span className="text-slate-300 dark:text-slate-700">·</span>
                            <span className="truncate text-slate-600 dark:text-slate-300">
                              {priority.reasons.join(" · ")}
                            </span>
                          </>
                        )}
                        {asset.title && !compact && (
                          <>
                            <span className="text-slate-300 dark:text-slate-700 hidden sm:inline">
                              ·
                            </span>
                            <span className="truncate hidden sm:inline text-slate-400 max-w-[180px]">
                              {asset.title}
                            </span>
                          </>
                        )}
                      </div>
                    </div>
                  </div>

                  <div className="flex items-center gap-2 shrink-0">
                    <span className="hidden md:inline text-[11px] font-mono tabular-nums text-slate-400">
                      {formatTimeAgo(asset.last_seen)}
                    </span>
                    <button
                      type="button"
                      disabled={busy}
                      onClick={() => onDispatchAsset(asset)}
                      className="inline-flex items-center gap-1 px-2.5 py-1 rounded-md text-[11.5px] font-medium border border-[var(--border-strong)] bg-[var(--bg-surface)] hover:bg-[#141413] hover:text-[#FAF8F4] hover:border-[#141413] dark:hover:bg-[#F3F1EC] dark:hover:text-[#11100F] dark:hover:border-[#F3F1EC] text-slate-700 dark:text-slate-200 transition-colors"
                      title={`针对 ${target} 立即派发深度排查任务`}
                    >
                      {busy ? (
                        <Crosshair className="w-3 h-3 animate-spin" />
                      ) : (
                        <Play className="w-3 h-3" />
                      )}
                      <span>{busy ? "派发中" : "排查"}</span>
                    </button>
                  </div>
                </div>
              );
            })}
          </div>
        )}
      </div>
    </div>
  );
}
