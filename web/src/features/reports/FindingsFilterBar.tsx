import { useState } from "react";
import { Check, ChevronDown, RotateCcw } from "lucide-react";
import {
  Popover,
  PopoverContent,
  PopoverTrigger,
} from "../../components/ui/Popover";
import { SegmentedControl } from "../../components/ui/SegmentedControl";
import {
  FINDING_CATEGORIES,
  FindingCategoryId,
} from "../../lib/findingTaxonomy";
import { LivenessBucket } from "./reportsMeta";

export function FindingsFilterBar({
  livenessFilter,
  onLivenessChange,
  funnelCounts,
  categoryFilter,
  onCategoryChange,
  categoryCounts,
  bucketTotalCount,
  severityFilter,
  onSeverityChange,
  statusFilter,
  onStatusChange,
  onResetFilters,
}: {
  livenessFilter: LivenessBucket;
  onLivenessChange: (v: LivenessBucket) => void;
  funnelCounts: {
    active: number;
    live: number;
    review: number;
    dead: number;
    all: number;
  };
  categoryFilter: "all" | FindingCategoryId;
  onCategoryChange: (v: "all" | FindingCategoryId) => void;
  categoryCounts: Record<string, { total: number; live: number }>;
  bucketTotalCount: number;
  severityFilter: string;
  onSeverityChange: (v: string) => void;
  statusFilter: string;
  onStatusChange: (v: string) => void;
  onResetFilters: () => void;
}) {
  const [catOpen, setCatOpen] = useState(false);

  const activeCategoryMeta =
    categoryFilter === "all"
      ? null
      : FINDING_CATEGORIES.find((c) => c.id === categoryFilter) ?? null;

  const hasExtraFilter =
    categoryFilter !== "all" ||
    severityFilter !== "all" ||
    statusFilter !== "all";

  return (
    <div className="min-h-[40px] px-4 py-1.5 border-b border-hairline bg-subtle/40 flex items-center justify-between gap-2 flex-wrap shrink-0">
      <SegmentedControl
        size="xs"
        tone="inverse"
        value={livenessFilter}
        onChange={onLivenessChange}
        ariaLabel="战果活体筛选"
        options={[
          { value: "active", label: "有效战果", count: funnelCounts.active },
          {
            value: "live",
            label: "实测活体 LIVE",
            count: funnelCounts.live,
            accentClass: "text-emerald-700 dark:text-emerald-300",
          },
          { value: "review", label: "待复核", count: funnelCounts.review },
          { value: "dead", label: "死链/无额", count: funnelCounts.dead },
          { value: "all", label: "全部", count: funnelCounts.all },
        ]}
      />

      <div className="flex items-center gap-1.5 flex-wrap">
        {/* 8-Category Facet Popover */}
        <Popover open={catOpen} onOpenChange={setCatOpen}>
          <PopoverTrigger asChild>
            <button
              type="button"
              className={`h-7 px-2.5 rounded-md border text-xs font-medium inline-flex items-center gap-1.5 transition-colors whitespace-nowrap ${
                categoryFilter !== "all"
                  ? "bg-inverse text-ink-inverse border-transparent"
                  : "border-edge bg-surface text-ink-primary hover:bg-subtle"
              }`}
            >
              <span>
                {activeCategoryMeta ? activeCategoryMeta.label : "全部分类"}
              </span>
              {activeCategoryMeta && (
                <span className="font-mono text-[10.5px] opacity-80 tabular-nums">
                  {categoryCounts[activeCategoryMeta.id]?.total ?? 0}
                </span>
              )}
              <ChevronDown className="w-3 h-3 opacity-70" />
            </button>
          </PopoverTrigger>
          <PopoverContent className="w-72 p-1.5 space-y-0.5 max-h-[60vh] overflow-y-auto">
            <button
              type="button"
              onClick={() => {
                onCategoryChange("all");
                setCatOpen(false);
              }}
              className={`w-full px-2.5 py-1.5 rounded-md text-left text-xs flex items-center justify-between gap-2 transition-colors ${
                categoryFilter === "all"
                  ? "bg-subtle font-semibold text-ink-primary"
                  : "text-ink-secondary hover:bg-subtle/60"
              }`}
            >
              <span className="inline-flex items-center gap-1.5">
                {categoryFilter === "all" && <Check className="w-3 h-3" />}
                <span>全部分类</span>
              </span>
              <span className="font-mono text-[11px] text-ink-muted tabular-nums">
                {bucketTotalCount}
              </span>
            </button>

            <div className="my-1 border-t border-hairline" />

            {FINDING_CATEGORIES.map((cat) => {
              const stat = categoryCounts[cat.id] ?? { total: 0, live: 0 };
              const active = categoryFilter === cat.id;
              return (
                <button
                  key={cat.id}
                  type="button"
                  onClick={() => {
                    onCategoryChange(active ? "all" : cat.id);
                    setCatOpen(false);
                  }}
                  title={cat.description}
                  className={`w-full px-2.5 py-1.5 rounded-md text-left text-xs flex items-center justify-between gap-2 transition-colors ${
                    active
                      ? "bg-subtle font-semibold text-ink-primary"
                      : stat.total === 0
                      ? "text-ink-subtle hover:bg-subtle/40"
                      : "text-ink-secondary hover:bg-subtle/60"
                  }`}
                >
                  <span className="truncate flex items-center gap-1.5">
                    {active && <Check className="w-3 h-3 shrink-0" />}
                    <span className="truncate">{cat.label}</span>
                  </span>
                  <span className="inline-flex items-center gap-1.5 shrink-0 font-mono text-[11px] tabular-nums">
                    {stat.live > 0 && (
                      <span className="px-1 rounded text-[9.5px] font-semibold bg-emerald-500/15 text-emerald-700 dark:text-emerald-300">
                        {stat.live} LIVE
                      </span>
                    )}
                    <span className="text-ink-muted">{stat.total}</span>
                  </span>
                </button>
              );
            })}
          </PopoverContent>
        </Popover>

        <select
          aria-label="按严重度筛选"
          value={severityFilter}
          onChange={(e) => onSeverityChange(e.target.value)}
          className="sg-input h-7 py-0 px-2 text-xs w-auto shrink-0"
        >
          <option value="all">全部严重度</option>
          <option value="critical">严重</option>
          <option value="high">高危</option>
          <option value="medium">中危</option>
          <option value="low">低危</option>
          <option value="info">信息</option>
        </select>

        <select
          aria-label="按处置状态筛选"
          value={statusFilter}
          onChange={(e) => onStatusChange(e.target.value)}
          className="sg-input h-7 py-0 px-2 text-xs w-auto shrink-0"
        >
          <option value="all">全部处置</option>
          <option value="open">待确认</option>
          <option value="confirmed">已确认</option>
          <option value="fixed">已修复</option>
          <option value="false_positive">误报</option>
        </select>

        {hasExtraFilter && (
          <button
            type="button"
            onClick={onResetFilters}
            className="sg-btn-ghost h-7 px-2 text-[11px]"
            title="重置分类、严重度和处置筛选"
          >
            <RotateCcw className="w-3 h-3" />
            <span>重置</span>
          </button>
        )}
      </div>
    </div>
  );
}
