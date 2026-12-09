import { memo, useState } from "react";
import { ChevronDown, ChevronRight, MessageSquare } from "lucide-react";
import { SkeletonList } from "../../components/ui/Skeleton";
import {
  FindingGroupBy,
  FindingGroupSection,
  FindingSortKey,
  SORT_OPTIONS,
  STATUS_OPTIONS,
  SortDir,
  findingEffectiveUpdatedTs,
} from "../../lib/findingFilterSort";
import {
  classifyFinding,
  extractPrimaryHighlightChip,
} from "../../lib/findingTaxonomy";
import { formatDateTime, formatTimeAgo, RISK_BADGE } from "../../lib/format";
import { Finding } from "../../types";
import { LIVENESS_BADGE } from "./reportsMeta";

export const FindingsInboxList = memo(function FindingsInboxList({
  groups,
  totalFilteredCount,
  totalAllCount,
  loading,
  selectedFindingId,
  checkedFindingIds,
  visibleCap,
  sortKey,
  sortDir,
  groupBy,
  taskTitleMap,
  onSelectFinding,
  onToggleChecked,
  onToggleBatch20,
  onLoadMore,
  onStartSingleFindingChat,
}: {
  groups: FindingGroupSection[];
  totalFilteredCount: number;
  totalAllCount: number;
  loading: boolean;
  selectedFindingId: number | null;
  checkedFindingIds: Set<number>;
  visibleCap: number;
  sortKey: FindingSortKey;
  sortDir: SortDir;
  groupBy: FindingGroupBy;
  taskTitleMap: Map<number, string>;
  onSelectFinding: (id: number) => void;
  onToggleChecked: (id: number) => void;
  onToggleBatch20: () => void;
  onLoadMore: () => void;
  onStartSingleFindingChat?: (f: Finding) => void;
}) {
  const [collapsedGroups, setCollapsedGroups] = useState<
    Record<string, boolean>
  >({});

  const sortLabel =
    SORT_OPTIONS.find((o) => o.key === sortKey)?.shortLabel || "综合";

  const toggleGroup = (key: string) => {
    setCollapsedGroups((prev) => ({ ...prev, [key]: !prev[key] }));
  };

  let remainingQuota = visibleCap;

  return (
    <div className="lg:col-span-4 flex flex-col min-w-0 min-h-0 overflow-hidden bg-surface border-b lg:border-b-0 border-hairline">
      <div className="h-9 px-4 border-b border-hairline bg-subtle/35 flex items-center justify-between gap-2 shrink-0 text-[11.5px]">
        <div className="flex items-center gap-2 text-ink-secondary min-w-0">
          <span className="font-medium tabular-nums truncate">
            命中 {totalFilteredCount}
            {totalAllCount > totalFilteredCount ? ` / ${totalAllCount}` : ""} 条
          </span>
          <span className="px-1.5 py-0.5 rounded bg-surface border border-hairline text-[10px] font-mono text-ink-muted shrink-0">
            {sortLabel} {sortDir === "desc" ? "↓" : "↑"}
          </span>
          {checkedFindingIds.size > 0 && (
            <span className="px-1.5 py-0.5 rounded bg-emerald-500/12 text-emerald-700 dark:text-emerald-300 font-mono text-[10.5px] font-semibold shrink-0">
              已选 {checkedFindingIds.size}
            </span>
          )}
        </div>
        {totalFilteredCount > 0 && (
          <button
            type="button"
            onClick={onToggleBatch20}
            className="text-[11px] text-ink-muted hover:text-ink-primary hover:underline shrink-0"
          >
            {checkedFindingIds.size > 0 ? "清空勾选" : "勾选前 20 条"}
          </button>
        )}
      </div>

      <div className="flex-1 overflow-y-auto min-h-0">
        {loading && totalAllCount === 0 ? (
          <div className="p-3">
            <SkeletonList rows={6} />
          </div>
        ) : totalFilteredCount === 0 ? (
          <div className="py-14 text-center text-xs text-ink-muted">
            当前筛选条件下暂无匹配战果或漏洞记录
          </div>
        ) : (
          <>
            {groups.map((group) => {
              const collapsed = Boolean(collapsedGroups[group.key]);
              if (groupBy !== "none" && remainingQuota <= 0 && !collapsed) {
                return null;
              }
              const slice = collapsed
                ? []
                : group.items.slice(0, Math.max(0, remainingQuota));
              remainingQuota = Math.max(0, remainingQuota - slice.length);

              return (
                <div key={group.key}>
                  {groupBy !== "none" && (
                    <button
                      type="button"
                      onClick={() => toggleGroup(group.key)}
                      className="sticky top-0 z-10 w-full px-4 py-1.5 bg-elevated/95 backdrop-blur-sm border-b border-hairline flex items-center justify-between text-[11px] font-semibold text-ink-secondary hover:text-ink-primary"
                    >
                      <span className="inline-flex items-center gap-1.5 min-w-0 truncate">
                        {collapsed ? (
                          <ChevronRight className="w-3.5 h-3.5 shrink-0" />
                        ) : (
                          <ChevronDown className="w-3.5 h-3.5 shrink-0" />
                        )}
                        <span className="truncate">{group.label}</span>
                      </span>
                      <span className="font-mono text-[10.5px] text-ink-muted shrink-0 tabular-nums">
                        {group.items.length} 条
                      </span>
                    </button>
                  )}

                  <div className="divide-y divide-hairline">
                    {slice.map((f) => {
                      const active = f.id === selectedFindingId;
                      const checked = checkedFindingIds.has(f.id);
                      const cat = classifyFinding(f);
                      const highlight = extractPrimaryHighlightChip(f);
                      const isLive = f.liveness === "live";
                      const sevBadge = RISK_BADGE[f.severity] || RISK_BADGE.info;
                      const displayTs =
                        sortKey === "updated"
                          ? findingEffectiveUpdatedTs(f)
                          : f.created_at;
                      const nonOpenStatus =
                        f.status && f.status !== "open"
                          ? STATUS_OPTIONS.find((s) => s.key === f.status)?.label ||
                            f.status
                          : null;
                      const taskTitle = f.task_id
                        ? taskTitleMap.get(f.task_id)
                        : undefined;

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
                                <div className="flex items-start gap-1.5 min-w-0 flex-1">
                                  <span
                                    className={`mt-0.5 px-1.5 py-0 rounded border text-[10px] font-medium shrink-0 ${sevBadge.cls}`}
                                  >
                                    {sevBadge.label}
                                  </span>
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
                                <span
                                  className="text-[11px] text-ink-muted shrink-0 tabular-nums pt-0.5"
                                  title={formatDateTime(displayTs)}
                                >
                                  {formatTimeAgo(displayTs)}
                                </span>
                              </div>

                              <div className="flex items-center justify-between gap-2 text-[11px]">
                                <div className="flex items-center gap-1.5 min-w-0 text-ink-muted truncate">
                                  <span className="font-mono shrink-0">
                                    #{f.id}
                                  </span>
                                  {isLive ? (
                                    <span className="inline-flex items-center gap-1 font-mono font-semibold text-emerald-700 dark:text-emerald-300 shrink-0">
                                      <span className="w-1.5 h-1.5 rounded-full bg-emerald-500" />
                                      {f.value_tier || "P1"} LIVE
                                    </span>
                                  ) : (
                                    <span className="shrink-0">
                                      {
                                        (
                                          LIVENESS_BADGE[
                                            f.liveness || "unverified"
                                          ] || LIVENESS_BADGE.unverified
                                        ).label
                                      }
                                    </span>
                                  )}
                                  {nonOpenStatus && (
                                    <span className="px-1 py-0 rounded bg-subtle border border-hairline text-[10px] shrink-0">
                                      {nonOpenStatus}
                                    </span>
                                  )}
                                  {f.task_id && (
                                    <span
                                      className="font-mono text-[10px] shrink-0 opacity-80"
                                      title={taskTitle || `任务 #${f.task_id}`}
                                    >
                                      T#{f.task_id}
                                    </span>
                                  )}
                                  <span className="opacity-35">·</span>
                                  <span className="truncate">
                                    {cat.shortLabel}
                                  </span>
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
                  </div>
                </div>
              );
            })}

            {totalFilteredCount > visibleCap && (
              <div className="p-3 border-t border-hairline">
                <button
                  type="button"
                  onClick={onLoadMore}
                  className="w-full h-8 rounded-lg border border-dashed border-edge-strong text-xs text-ink-secondary hover:bg-subtle transition-colors"
                >
                  加载更多（剩余 {totalFilteredCount - visibleCap} 条）
                </button>
              </div>
            )}
          </>
        )}
      </div>
    </div>
  );
});
