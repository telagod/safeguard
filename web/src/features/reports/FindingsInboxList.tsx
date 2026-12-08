import { memo } from "react";
import { MessageSquare } from "lucide-react";
import { SkeletonList } from "../../components/ui/Skeleton";
import {
  classifyFinding,
  extractPrimaryHighlightChip,
  severityDotClass,
} from "../../lib/findingTaxonomy";
import { formatTimeAgo, RISK_BADGE } from "../../lib/format";
import { Finding } from "../../types";
import { LIVENESS_BADGE } from "./reportsMeta";

export const FindingsInboxList = memo(function FindingsInboxList({
  findings,
  loading,
  selectedFindingId,
  checkedFindingIds,
  visibleCap,
  onSelectFinding,
  onToggleChecked,
  onToggleBatch20,
  onLoadMore,
  onStartSingleFindingChat,
}: {
  findings: Finding[];
  loading: boolean;
  selectedFindingId: number | null;
  checkedFindingIds: Set<number>;
  visibleCap: number;
  onSelectFinding: (id: number) => void;
  onToggleChecked: (id: number) => void;
  onToggleBatch20: () => void;
  onLoadMore: () => void;
  onStartSingleFindingChat?: (f: Finding) => void;
}) {
  return (
    <div className="lg:col-span-4 flex flex-col min-w-0 min-h-0 overflow-hidden bg-surface border-b lg:border-b-0 border-hairline">
      <div className="h-9 px-4 border-b border-hairline bg-subtle/35 flex items-center justify-between gap-2 shrink-0 text-[11.5px]">
        <div className="flex items-center gap-2 text-ink-secondary">
          <span className="font-medium tabular-nums">
            命中 {findings.length} 条
          </span>
          {checkedFindingIds.size > 0 && (
            <span className="px-1.5 py-0.5 rounded bg-emerald-500/12 text-emerald-700 dark:text-emerald-300 font-mono text-[10.5px] font-semibold">
              已选 {checkedFindingIds.size}
            </span>
          )}
        </div>
        {findings.length > 0 && (
          <button
            type="button"
            onClick={onToggleBatch20}
            className="text-[11px] text-ink-muted hover:text-ink-primary hover:underline"
          >
            {checkedFindingIds.size > 0 ? "清空勾选" : "勾选前 20 条"}
          </button>
        )}
      </div>

      <div className="flex-1 overflow-y-auto divide-y divide-hairline min-h-0">
        {loading && findings.length === 0 ? (
          <div className="p-3">
            <SkeletonList rows={6} />
          </div>
        ) : findings.length === 0 ? (
          <div className="py-14 text-center text-xs text-ink-muted">
            当前分类下暂无匹配战果或漏洞记录
          </div>
        ) : (
          <>
            {findings.slice(0, visibleCap).map((f) => {
              const active = f.id === selectedFindingId;
              const checked = checkedFindingIds.has(f.id);
              const cat = classifyFinding(f);
              const highlight = extractPrimaryHighlightChip(f);
              const isLive = f.liveness === "live";
              return (
                <div
                  key={f.id}
                  onClick={() => onSelectFinding(f.id)}
                  role="button"
                  tabIndex={0}
                  onKeyDown={(e) => {
                    if (e.key === "Enter" || e.key === " ") {
                      e.preventDefault();
                      onSelectFinding(f.id);
                    }
                  }}
                  className={`group relative w-full text-left px-4 py-3 border-l-[3px] transition-colors cursor-pointer ${
                    active
                      ? "border-l-inverse bg-subtle/80"
                      : checked
                      ? "border-l-emerald-500 bg-emerald-500/[0.04]"
                      : "border-l-transparent hover:bg-subtle/45"
                  }`}
                >
                  <div className="flex items-start gap-2.5">
                    <input
                      type="checkbox"
                      checked={checked}
                      onClick={(e) => e.stopPropagation()}
                      onChange={() => onToggleChecked(f.id)}
                      aria-label={`选择战果 #${f.id} 开启对话`}
                      className="mt-1 h-3.5 w-3.5 rounded border-edge accent-emerald-600 shrink-0 cursor-pointer"
                    />
                    <div className="min-w-0 flex-1 space-y-1.5">
                      <div className="flex items-start justify-between gap-2">
                        <div className="flex items-start gap-2 min-w-0 flex-1">
                          <span
                            className={`mt-1.5 w-2 h-2 rounded-full shrink-0 ${severityDotClass(
                              f.severity
                            )}`}
                            title={(RISK_BADGE[f.severity] || RISK_BADGE.info).label}
                          />
                          <span
                            className={`text-[13px] leading-snug line-clamp-2 ${
                              active
                                ? "font-semibold text-ink-primary"
                                : "font-medium text-ink-primary/90"
                            }`}
                          >
                            {f.title}
                          </span>
                        </div>
                        <span className="text-[11px] text-ink-muted shrink-0 tabular-nums pt-0.5">
                          {formatTimeAgo(f.created_at)}
                        </span>
                      </div>

                      <div className="flex items-center justify-between gap-2 pl-4 text-[11px]">
                        <div className="flex items-center gap-1.5 min-w-0 text-ink-muted truncate">
                          <span className="font-mono shrink-0">#{f.id}</span>
                          {isLive ? (
                            <span className="inline-flex items-center gap-1 font-mono font-semibold text-emerald-700 dark:text-emerald-300 shrink-0">
                              <span className="w-1.5 h-1.5 rounded-full bg-emerald-500" />
                              {f.value_tier || "P1"} LIVE
                            </span>
                          ) : (
                            <span className="shrink-0">
                              {
                                (
                                  LIVENESS_BADGE[f.liveness || "unverified"] ||
                                  LIVENESS_BADGE.unverified
                                ).label
                              }
                            </span>
                          )}
                          <span className="opacity-35">·</span>
                          <span className="truncate">{cat.shortLabel}</span>
                          {highlight && (
                            <>
                              <span className="opacity-35">·</span>
                              <span className="font-mono text-ink-primary truncate">
                                {highlight}
                              </span>
                            </>
                          )}
                        </div>

                        {onStartSingleFindingChat && (
                          <button
                            type="button"
                            onClick={(e) => {
                              e.stopPropagation();
                              onStartSingleFindingChat(f);
                            }}
                            className="opacity-0 group-hover:opacity-100 focus:opacity-100 inline-flex items-center gap-1 h-5 px-2 rounded bg-inverse text-ink-inverse text-[10.5px] font-medium shrink-0 transition-opacity"
                            title="围绕该战果立即开启专项对话"
                          >
                            <MessageSquare className="w-2.5 h-2.5" />
                            <span>对话</span>
                          </button>
                        )}
                      </div>
                    </div>
                  </div>
                </div>
              );
            })}

            {findings.length > visibleCap && (
              <div className="p-3">
                <button
                  type="button"
                  onClick={onLoadMore}
                  className="w-full h-8 rounded-lg border border-dashed border-edge-strong text-xs text-ink-secondary hover:bg-subtle transition-colors"
                >
                  加载更多（剩余 {findings.length - visibleCap} 条）
                </button>
              </div>
            )}
          </>
        )}
      </div>
    </div>
  );
});
