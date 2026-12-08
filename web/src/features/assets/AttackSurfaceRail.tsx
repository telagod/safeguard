import { Flame, Layers } from "lucide-react";
import { formatNumber } from "../../lib/format";
import { P0_CATEGORIES, P1_CATEGORIES } from "../../lib/priority";
import { AssetCategorySummary } from "../../types";
import { PriorityMode } from "./assetsTypes";

export function AttackSurfaceRail({
  taxonomySorted,
  selectedCat,
  priorityMode,
  totalAll,
  totalUnprocessed,
  highPriorityUnprocessed,
  onSelectHighPriority,
  onSelectAll,
  onSelectCategory,
  onReclassify,
}: {
  taxonomySorted: AssetCategorySummary[];
  selectedCat: string;
  priorityMode: PriorityMode;
  totalAll: number;
  totalUnprocessed: number;
  highPriorityUnprocessed: number;
  onSelectHighPriority: () => void;
  onSelectAll: () => void;
  onSelectCategory: (cat: string) => void;
  onReclassify: () => void;
}) {
  return (
    <aside className="hidden lg:flex w-[248px] shrink-0 flex-col border-r border-hairline bg-subtle/35 overflow-y-auto p-2.5 space-y-1">
      <div className="px-2 py-1.5 flex items-center justify-between">
        <span className="sg-kicker flex items-center gap-1.5">
          <Layers className="w-3.5 h-3.5" />
          攻击面视图
        </span>
        <button
          type="button"
          onClick={onReclassify}
          className="text-[11px] text-ink-muted hover:text-ink-primary hover:underline"
          title="根据最新规则重新归类未锁定资产"
        >
          重算分类
        </button>
      </div>

      <button
        type="button"
        onClick={onSelectHighPriority}
        className={`w-full px-2.5 py-2 rounded-lg text-left flex items-center justify-between text-xs transition-colors ${
          selectedCat === "all" && priorityMode !== "all"
            ? "bg-rose-500/12 text-rose-700 dark:text-rose-300 border border-rose-500/30 font-semibold"
            : "text-ink-primary hover:bg-subtle border border-transparent"
        }`}
      >
        <span className="inline-flex items-center gap-1.5 truncate">
          <Flame className="w-3.5 h-3.5 text-rose-500 shrink-0" />
          <span>高优聚焦 (P0/P1)</span>
        </span>
        <span className="tabular-nums font-mono text-[11px]">
          {formatNumber(highPriorityUnprocessed)}
        </span>
      </button>

      <button
        type="button"
        onClick={onSelectAll}
        className={`w-full px-2.5 py-2 rounded-lg text-left flex items-center justify-between text-xs transition-colors ${
          selectedCat === "all" && priorityMode === "all"
            ? "bg-subtle text-ink-primary font-semibold"
            : "text-ink-secondary hover:bg-subtle/70"
        }`}
      >
        <span>全部资产</span>
        <span className="tabular-nums font-mono text-[11px]">
          {formatNumber(totalAll)}
          {totalUnprocessed > 0 && (
            <span className="ml-1 text-[10px] text-amber-600 dark:text-amber-400">
              待{formatNumber(totalUnprocessed)}
            </span>
          )}
        </span>
      </button>

      <div className="pt-2 mt-1 border-t border-hairline space-y-0.5">
        {taxonomySorted.map((cat) => {
          const active = selectedCat === cat.category;
          const isP0 = P0_CATEGORIES.has(cat.category);
          const isP1 = P1_CATEGORIES.has(cat.category);
          const donePct =
            cat.total > 0 ? Math.round((cat.done / cat.total) * 100) : 0;
          return (
            <button
              key={cat.category}
              type="button"
              onClick={() => onSelectCategory(cat.category)}
              title={cat.description}
              className={`w-full px-2.5 py-2 rounded-lg text-left transition-colors space-y-1 ${
                active
                  ? "bg-subtle text-ink-primary font-semibold"
                  : "text-ink-secondary hover:bg-subtle/70"
              }`}
            >
              <div className="flex items-center justify-between gap-2 text-xs">
                <span className="inline-flex items-center gap-1.5 min-w-0 truncate">
                  <span
                    className={`w-1.5 h-1.5 rounded-full shrink-0 ${
                      isP0
                        ? "bg-rose-500"
                        : isP1
                        ? "bg-orange-500"
                        : "bg-ink-subtle"
                    }`}
                  />
                  <span className="truncate">{cat.label}</span>
                </span>
                <span className="shrink-0 tabular-nums font-mono text-[11px]">
                  {formatNumber(cat.total)}
                  {cat.unprocessed > 0 && (
                    <span className="ml-1 text-[10px] text-amber-600 dark:text-amber-400">
                      ({cat.unprocessed})
                    </span>
                  )}
                </span>
              </div>
              <div className="h-[2px] rounded-full bg-hover overflow-hidden">
                <div
                  className="h-full bg-inverse"
                  style={{ width: `${donePct}%` }}
                />
              </div>
            </button>
          );
        })}
      </div>
    </aside>
  );
}
