import { useState } from "react";
import {
  ArrowDownWideNarrow,
  ArrowUpDown,
  ArrowUpNarrowWide,
  Check,
  ChevronDown,
  RotateCcw,
  SlidersHorizontal,
  X,
} from "lucide-react";
import {
  Popover,
  PopoverContent,
  PopoverTrigger,
} from "../../components/ui/Popover";
import { SegmentedControl } from "../../components/ui/SegmentedControl";
import {
  DOMAIN_OPTIONS,
  FINDING_QUICK_PRESETS,
  FindingAdvancedFilters,
  FindingFacetCounts,
  FindingGroupBy,
  FindingQuickPreset,
  FindingSortKey,
  FindingTimeRange,
  GROUP_BY_OPTIONS,
  SEVERITY_OPTIONS,
  SORT_OPTIONS,
  STATUS_OPTIONS,
  SortDir,
  TIER_OPTIONS,
  TIME_RANGE_OPTIONS,
  countActiveAdvancedFilters,
  toggleCsvValue,
} from "../../lib/findingFilterSort";
import {
  FINDING_CATEGORIES,
  FindingCategoryId,
} from "../../lib/findingTaxonomy";
import { LivenessBucket } from "./reportsMeta";

const QUICK_PILL_SORTS: FindingSortKey[] = ["smart", "newest", "severity_recent"];

export function FindingsFilterBar({
  filters,
  sortKey,
  sortDir,
  groupBy,
  funnelCounts,
  facetCounts,
  taskTitleMap,
  onFiltersChange,
  onSortChange,
  onSortDirToggle,
  onGroupByChange,
  onApplyPreset,
  onResetAll,
}: {
  filters: FindingAdvancedFilters;
  sortKey: FindingSortKey;
  sortDir: SortDir;
  groupBy: FindingGroupBy;
  funnelCounts: {
    active: number;
    live: number;
    review: number;
    dead: number;
    all: number;
  };
  facetCounts: FindingFacetCounts;
  taskTitleMap: Map<number, string>;
  onFiltersChange: (patch: Partial<FindingAdvancedFilters>) => void;
  onSortChange: (nextSort: FindingSortKey) => void;
  onSortDirToggle: () => void;
  onGroupByChange: (nextGroup: FindingGroupBy) => void;
  onApplyPreset: (preset: FindingQuickPreset) => void;
  onResetAll: () => void;
}) {
  const [sortOpen, setSortOpen] = useState(false);
  const [advOpen, setAdvOpen] = useState(false);

  const activeAdvCount = countActiveAdvancedFilters(filters);
  const activeSortMeta =
    SORT_OPTIONS.find((o) => o.key === sortKey) ?? SORT_OPTIONS[0];
  const isExtraSort = !QUICK_PILL_SORTS.includes(sortKey);

  // Active chips list for quick removal
  const activeChips: Array<{
    key: string;
    label: string;
    onClear: () => void;
  }> = [];

  if (filters.timeRange !== "all") {
    const lbl =
      TIME_RANGE_OPTIONS.find((t) => t.key === filters.timeRange)?.label ||
      filters.timeRange;
    activeChips.push({
      key: "time",
      label: `时间: ${lbl}`,
      onClear: () => onFiltersChange({ timeRange: "all" }),
    });
  }
  if (groupBy !== "none") {
    const lbl =
      GROUP_BY_OPTIONS.find((g) => g.key === groupBy)?.label || groupBy;
    activeChips.push({
      key: "group",
      label: `分组: ${lbl}`,
      onClear: () => onGroupByChange("none"),
    });
  }
  for (const s of filters.severities) {
    const lbl = SEVERITY_OPTIONS.find((o) => o.key === s)?.label || s;
    activeChips.push({
      key: `sev-${s}`,
      label: `程度: ${lbl}`,
      onClear: () =>
        onFiltersChange({ severities: filters.severities.filter((x) => x !== s) }),
    });
  }
  for (const t of filters.tiers) {
    activeChips.push({
      key: `tier-${t}`,
      label: `等级: ${t}`,
      onClear: () =>
        onFiltersChange({ tiers: filters.tiers.filter((x) => x !== t) }),
    });
  }
  for (const st of filters.statuses) {
    const lbl = STATUS_OPTIONS.find((o) => o.key === st)?.label || st;
    activeChips.push({
      key: `status-${st}`,
      label: `处置: ${lbl}`,
      onClear: () =>
        onFiltersChange({ statuses: filters.statuses.filter((x) => x !== st) }),
    });
  }
  for (const cid of filters.categories) {
    const lbl =
      FINDING_CATEGORIES.find((c) => c.id === cid)?.shortLabel || cid;
    activeChips.push({
      key: `cat-${cid}`,
      label: `分类: ${lbl}`,
      onClear: () =>
        onFiltersChange({
          categories: filters.categories.filter((x) => x !== cid),
        }),
    });
  }
  for (const dom of filters.domains) {
    const lbl = DOMAIN_OPTIONS.find((d) => d.key === dom)?.label || dom;
    activeChips.push({
      key: `dom-${dom}`,
      label: `领域: ${lbl}`,
      onClear: () =>
        onFiltersChange({ domains: filters.domains.filter((x) => x !== dom) }),
    });
  }
  if (filters.taskId !== null) {
    const tName = taskTitleMap.get(filters.taskId);
    activeChips.push({
      key: "task",
      label: tName
        ? `任务 #${filters.taskId} ${tName.slice(0, 14)}`
        : `任务 #${filters.taskId}`,
      onClear: () => onFiltersChange({ taskId: null }),
    });
  }
  if (filters.hasProofOnly) {
    activeChips.push({
      key: "proof",
      label: "仅流量实证",
      onClear: () => onFiltersChange({ hasProofOnly: false }),
    });
  }
  if (filters.hasValuationOnly) {
    activeChips.push({
      key: "valued",
      label: "仅含余额/估值",
      onClear: () => onFiltersChange({ hasValuationOnly: false }),
    });
  }
  if (filters.hideInfo) {
    activeChips.push({
      key: "hide-info",
      label: "隐藏信息级",
      onClear: () => onFiltersChange({ hideInfo: false }),
    });
  }
  if (filters.hideClosed) {
    activeChips.push({
      key: "hide-closed",
      label: "隐藏误报/已忽略/已修复",
      onClear: () => onFiltersChange({ hideClosed: false }),
    });
  }
  if (filters.search.trim()) {
    activeChips.push({
      key: "search",
      label: `搜索: ${filters.search.trim()}`,
      onClear: () => onFiltersChange({ search: "" }),
    });
  }

  return (
    <div className="border-b border-hairline bg-subtle/40 shrink-0">
      {/* Main Control Row */}
      <div className="min-h-[42px] px-4 py-1.5 flex items-center justify-between gap-2 flex-wrap">
        <SegmentedControl
          size="xs"
          tone="inverse"
          value={filters.liveness}
          onChange={(v: LivenessBucket) => onFiltersChange({ liveness: v })}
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
          {/* Quick Sort Pills + More Sort Menu */}
          <div className="inline-flex items-center rounded-md border border-edge bg-surface p-0.5">
            {QUICK_PILL_SORTS.map((sk) => {
              const meta = SORT_OPTIONS.find((o) => o.key === sk)!;
              const active = sortKey === sk;
              return (
                <button
                  key={sk}
                  type="button"
                  onClick={() => onSortChange(sk)}
                  title={meta.rule}
                  className={`h-6 px-2 rounded text-[11.5px] transition-colors whitespace-nowrap ${
                    active
                      ? "bg-inverse text-ink-inverse font-medium"
                      : "text-ink-secondary hover:text-ink-primary hover:bg-subtle/60"
                  }`}
                >
                  {meta.shortLabel}
                </button>
              );
            })}

            <Popover open={sortOpen} onOpenChange={setSortOpen}>
              <PopoverTrigger asChild>
                <button
                  type="button"
                  title="选择更多排序方式"
                  className={`h-6 px-2 rounded text-[11.5px] inline-flex items-center gap-1 transition-colors whitespace-nowrap ${
                    isExtraSort
                      ? "bg-inverse text-ink-inverse font-medium"
                      : "text-ink-secondary hover:text-ink-primary hover:bg-subtle/60"
                  }`}
                >
                  {isExtraSort ? (
                    <span>{activeSortMeta.shortLabel}</span>
                  ) : (
                    <ArrowUpDown className="w-3 h-3" />
                  )}
                  <ChevronDown className="w-3 h-3 opacity-75" />
                </button>
              </PopoverTrigger>
              <PopoverContent className="w-72 p-1.5 space-y-0.5">
                <div className="px-2.5 py-1 text-[10.5px] font-semibold uppercase tracking-wider text-ink-muted">
                  排序维度
                </div>
                {SORT_OPTIONS.map((opt) => {
                  const active = sortKey === opt.key;
                  return (
                    <button
                      key={opt.key}
                      type="button"
                      onClick={() => {
                        onSortChange(opt.key);
                        setSortOpen(false);
                      }}
                      className={`w-full px-2.5 py-1.5 rounded-md text-left transition-colors flex items-start justify-between gap-2 ${
                        active
                          ? "bg-subtle text-ink-primary font-semibold"
                          : "text-ink-secondary hover:bg-subtle/60"
                      }`}
                    >
                      <div className="min-w-0">
                        <div className="text-xs leading-snug">{opt.label}</div>
                        <div className="text-[10.5px] text-ink-muted leading-tight mt-0.5">
                          {opt.rule}
                        </div>
                      </div>
                      {active && <Check className="w-3.5 h-3.5 shrink-0 mt-0.5" />}
                    </button>
                  );
                })}
              </PopoverContent>
            </Popover>
          </div>

          <button
            type="button"
            onClick={onSortDirToggle}
            title={
              sortDir === "desc"
                ? "当前降序（大/新在前），点击切换为升序"
                : "当前升序（小/旧在前），点击切换为降序"
            }
            aria-label="切换升降序"
            className="h-7 px-2 rounded-md border border-edge bg-surface text-ink-secondary hover:text-ink-primary hover:bg-subtle text-xs inline-flex items-center gap-1 transition-colors shrink-0"
          >
            {sortDir === "desc" ? (
              <ArrowDownWideNarrow className="w-3.5 h-3.5" />
            ) : (
              <ArrowUpNarrowWide className="w-3.5 h-3.5" />
            )}
            <span className="hidden sm:inline text-[11px]">
              {sortDir === "desc" ? "降序" : "升序"}
            </span>
          </button>

          {/* Time Window */}
          <select
            aria-label="按时间范围筛选"
            value={filters.timeRange}
            onChange={(e) =>
              onFiltersChange({ timeRange: e.target.value as FindingTimeRange })
            }
            className="sg-input h-7 py-0 px-2 text-xs w-auto shrink-0"
          >
            {TIME_RANGE_OPTIONS.map((t) => (
              <option key={t.key} value={t.key}>
                {t.label}
              </option>
            ))}
          </select>

          {/* Group By */}
          <select
            aria-label="列表分组方式"
            value={groupBy}
            onChange={(e) =>
              onGroupByChange(e.target.value as FindingGroupBy)
            }
            className="sg-input h-7 py-0 px-2 text-xs w-auto shrink-0"
          >
            {GROUP_BY_OPTIONS.map((g) => (
              <option key={g.key} value={g.key}>
                {g.label}
              </option>
            ))}
          </select>

          {/* Advanced Filters Popover */}
          <Popover open={advOpen} onOpenChange={setAdvOpen}>
            <PopoverTrigger asChild>
              <button
                type="button"
                className={`h-7 px-2.5 rounded-md border text-xs font-medium inline-flex items-center gap-1.5 transition-colors whitespace-nowrap shrink-0 ${
                  activeAdvCount > 0
                    ? "bg-inverse text-ink-inverse border-transparent"
                    : "border-edge bg-surface text-ink-primary hover:bg-subtle"
                }`}
              >
                <SlidersHorizontal className="w-3 h-3" />
                <span>高级筛选</span>
                {activeAdvCount > 0 && (
                  <span className="px-1 rounded-full text-[10px] font-mono bg-white/20 tabular-nums">
                    {activeAdvCount}
                  </span>
                )}
              </button>
            </PopoverTrigger>
            <PopoverContent className="w-[460px] max-w-[calc(100vw-24px)] p-3 space-y-3 max-h-[76vh] overflow-y-auto">
              {/* Quick Presets */}
              <div className="space-y-1.5">
                <div className="text-[11px] font-semibold text-ink-secondary">
                  快捷场景（一键组合排序 + 筛选）
                </div>
                <div className="flex flex-wrap gap-1.5">
                  {FINDING_QUICK_PRESETS.map((preset) => (
                    <button
                      key={preset.id}
                      type="button"
                      title={preset.description}
                      onClick={() => {
                        onApplyPreset(preset);
                        setAdvOpen(false);
                      }}
                      className="h-7 px-2.5 rounded-md border border-edge bg-subtle/60 hover:bg-inverse hover:text-ink-inverse text-xs font-medium text-ink-primary transition-colors"
                    >
                      {preset.label}
                    </button>
                  ))}
                </div>
              </div>

              <div className="border-t border-hairline" />

              {/* Severities (Multi-select) */}
              <div className="space-y-1.5">
                <div className="text-[11px] font-semibold text-ink-secondary">
                  严重程度（可多选，留空为全部）
                </div>
                <div className="flex flex-wrap gap-1.5">
                  {SEVERITY_OPTIONS.map((sev) => {
                    const active = filters.severities.includes(sev.key);
                    const cnt = facetCounts.severities[sev.key] ?? 0;
                    return (
                      <button
                        key={sev.key}
                        type="button"
                        onClick={() =>
                          onFiltersChange({
                            severities: toggleCsvValue(filters.severities, sev.key),
                          })
                        }
                        className={`h-7 px-2.5 rounded-md border text-xs inline-flex items-center gap-1.5 transition-colors ${
                          active
                            ? "bg-inverse text-ink-inverse border-transparent font-medium"
                            : "border-edge bg-surface text-ink-secondary hover:bg-subtle"
                        }`}
                      >
                        <span className={`w-2 h-2 rounded-full ${sev.dotClass}`} />
                        <span>{sev.label}</span>
                        <span className="font-mono text-[10.5px] opacity-75 tabular-nums">
                          {cnt}
                        </span>
                      </button>
                    );
                  })}
                </div>
              </div>

              {/* Value Tiers */}
              <div className="space-y-1.5">
                <div className="text-[11px] font-semibold text-ink-secondary">
                  价值等级（可多选）
                </div>
                <div className="flex flex-wrap gap-1.5">
                  {TIER_OPTIONS.map((tier) => {
                    const active = filters.tiers.includes(tier.key);
                    const cnt = facetCounts.tiers[tier.key] ?? 0;
                    return (
                      <button
                        key={tier.key}
                        type="button"
                        onClick={() =>
                          onFiltersChange({
                            tiers: toggleCsvValue(filters.tiers, tier.key),
                          })
                        }
                        className={`h-7 px-2.5 rounded-md border text-xs inline-flex items-center gap-1.5 transition-colors ${
                          active
                            ? "bg-inverse text-ink-inverse border-transparent font-medium"
                            : "border-edge bg-surface text-ink-secondary hover:bg-subtle"
                        }`}
                      >
                        <span>{tier.label}</span>
                        <span className="font-mono text-[10.5px] opacity-75 tabular-nums">
                          {cnt}
                        </span>
                      </button>
                    );
                  })}
                </div>
              </div>

              {/* Statuses */}
              <div className="space-y-1.5">
                <div className="text-[11px] font-semibold text-ink-secondary">
                  处置状态（可多选）
                </div>
                <div className="flex flex-wrap gap-1.5">
                  {STATUS_OPTIONS.map((st) => {
                    const active = filters.statuses.includes(st.key);
                    const cnt = facetCounts.statuses[st.key] ?? 0;
                    return (
                      <button
                        key={st.key}
                        type="button"
                        onClick={() =>
                          onFiltersChange({
                            statuses: toggleCsvValue(filters.statuses, st.key),
                          })
                        }
                        className={`h-7 px-2.5 rounded-md border text-xs inline-flex items-center gap-1.5 transition-colors ${
                          active
                            ? "bg-inverse text-ink-inverse border-transparent font-medium"
                            : "border-edge bg-surface text-ink-secondary hover:bg-subtle"
                        }`}
                      >
                        <span>{st.label}</span>
                        <span className="font-mono text-[10.5px] opacity-75 tabular-nums">
                          {cnt}
                        </span>
                      </button>
                    );
                  })}
                </div>
              </div>

              {/* Categories (8-facet 2-column grid) */}
              <div className="space-y-1.5">
                <div className="text-[11px] font-semibold text-ink-secondary">
                  战果分类（可多选）
                </div>
                <div className="grid grid-cols-2 gap-1.5">
                  {FINDING_CATEGORIES.map((cat) => {
                    const stat = facetCounts.categories[cat.id] ?? {
                      total: 0,
                      live: 0,
                    };
                    const active = filters.categories.includes(cat.id);
                    return (
                      <button
                        key={cat.id}
                        type="button"
                        title={cat.description}
                        onClick={() =>
                          onFiltersChange({
                            categories: toggleCsvValue<FindingCategoryId>(
                              filters.categories,
                              cat.id
                            ),
                          })
                        }
                        className={`h-7 px-2 rounded-md border text-left text-xs flex items-center justify-between gap-1.5 transition-colors ${
                          active
                            ? "bg-inverse text-ink-inverse border-transparent font-medium"
                            : stat.total === 0
                            ? "border-hairline bg-surface text-ink-subtle"
                            : "border-edge bg-surface text-ink-secondary hover:bg-subtle"
                        }`}
                      >
                        <span className="truncate">{cat.shortLabel}</span>
                        <span className="inline-flex items-center gap-1 font-mono text-[10.5px] shrink-0 tabular-nums">
                          {stat.live > 0 && (
                            <span
                              className={
                                active
                                  ? "text-emerald-300 font-semibold"
                                  : "text-emerald-600 dark:text-emerald-400 font-semibold"
                              }
                            >
                              {stat.live}L
                            </span>
                          )}
                          <span className="opacity-75">{stat.total}</span>
                        </span>
                      </button>
                    );
                  })}
                </div>
              </div>

              {/* Domain + Source Task */}
              <div className="grid grid-cols-1 sm:grid-cols-2 gap-2.5">
                <div className="space-y-1.5">
                  <div className="text-[11px] font-semibold text-ink-secondary">
                    安全领域（可多选）
                  </div>
                  <div className="flex flex-wrap gap-1">
                    {DOMAIN_OPTIONS.map((dom) => {
                      const active = filters.domains.includes(dom.key);
                      const cnt = facetCounts.domains[dom.key] ?? 0;
                      return (
                        <button
                          key={dom.key}
                          type="button"
                          onClick={() =>
                            onFiltersChange({
                              domains: toggleCsvValue(filters.domains, dom.key),
                            })
                          }
                          className={`h-6 px-2 rounded border text-[11px] inline-flex items-center gap-1 transition-colors ${
                            active
                              ? "bg-inverse text-ink-inverse border-transparent font-medium"
                              : "border-edge bg-surface text-ink-secondary hover:bg-subtle"
                          }`}
                        >
                          <span>{dom.label}</span>
                          <span className="font-mono text-[10px] opacity-75">
                            {cnt}
                          </span>
                        </button>
                      );
                    })}
                  </div>
                </div>

                <div className="space-y-1.5">
                  <div className="text-[11px] font-semibold text-ink-secondary">
                    来源任务
                  </div>
                  <select
                    aria-label="按来源任务筛选"
                    value={filters.taskId !== null ? String(filters.taskId) : ""}
                    onChange={(e) => {
                      const raw = e.target.value;
                      onFiltersChange({
                        taskId: raw ? Number.parseInt(raw, 10) : null,
                      });
                    }}
                    className="sg-input h-7 py-0 px-2 text-xs w-full"
                  >
                    <option value="">全部任务</option>
                    {facetCounts.tasks.map((t) => {
                      const title = taskTitleMap.get(t.taskId);
                      const label = title
                        ? `#${t.taskId} ${title.slice(0, 22)}`
                        : `任务 #${t.taskId}`;
                      return (
                        <option key={t.taskId} value={String(t.taskId)}>
                          {label} ({t.count}
                          {t.live > 0 ? ` · ${t.live} LIVE` : ""})
                        </option>
                      );
                    })}
                  </select>
                </div>
              </div>

              {/* Toggles */}
              <div className="space-y-1.5">
                <div className="text-[11px] font-semibold text-ink-secondary">
                  实证与降噪条件
                </div>
                <div className="grid grid-cols-2 gap-1.5">
                  <button
                    type="button"
                    onClick={() =>
                      onFiltersChange({ hasProofOnly: !filters.hasProofOnly })
                    }
                    className={`h-7 px-2.5 rounded-md border text-xs flex items-center justify-between transition-colors ${
                      filters.hasProofOnly
                        ? "bg-inverse text-ink-inverse border-transparent font-medium"
                        : "border-edge bg-surface text-ink-secondary hover:bg-subtle"
                    }`}
                  >
                    <span>仅含流量实证</span>
                    <span className="font-mono text-[10.5px] opacity-75">
                      {facetCounts.hasProof}
                    </span>
                  </button>
                  <button
                    type="button"
                    onClick={() =>
                      onFiltersChange({
                        hasValuationOnly: !filters.hasValuationOnly,
                      })
                    }
                    className={`h-7 px-2.5 rounded-md border text-xs flex items-center justify-between transition-colors ${
                      filters.hasValuationOnly
                        ? "bg-inverse text-ink-inverse border-transparent font-medium"
                        : "border-edge bg-surface text-ink-secondary hover:bg-subtle"
                    }`}
                  >
                    <span>仅含余额/估值</span>
                    <span className="font-mono text-[10.5px] opacity-75">
                      {facetCounts.hasValuation}
                    </span>
                  </button>
                  <button
                    type="button"
                    onClick={() =>
                      onFiltersChange({ hideInfo: !filters.hideInfo })
                    }
                    className={`h-7 px-2.5 rounded-md border text-xs flex items-center justify-between transition-colors ${
                      filters.hideInfo
                        ? "bg-inverse text-ink-inverse border-transparent font-medium"
                        : "border-edge bg-surface text-ink-secondary hover:bg-subtle"
                    }`}
                  >
                    <span>隐藏信息级 (info)</span>
                    <span className="font-mono text-[10.5px] opacity-75">
                      {facetCounts.infoCount}
                    </span>
                  </button>
                  <button
                    type="button"
                    onClick={() =>
                      onFiltersChange({ hideClosed: !filters.hideClosed })
                    }
                    className={`h-7 px-2.5 rounded-md border text-xs flex items-center justify-between transition-colors ${
                      filters.hideClosed
                        ? "bg-inverse text-ink-inverse border-transparent font-medium"
                        : "border-edge bg-surface text-ink-secondary hover:bg-subtle"
                    }`}
                  >
                    <span>隐去误报/忽略/已修</span>
                    <span className="font-mono text-[10.5px] opacity-75">
                      {facetCounts.closedCount}
                    </span>
                  </button>
                </div>
              </div>

              <div className="pt-2 border-t border-hairline flex items-center justify-between gap-2">
                <button
                  type="button"
                  onClick={onResetAll}
                  className="sg-btn-ghost h-7 px-2 text-xs"
                >
                  <RotateCcw className="w-3 h-3" />
                  <span>重置全部</span>
                </button>
                <button
                  type="button"
                  onClick={() => setAdvOpen(false)}
                  className="sg-btn-primary h-7 px-3 text-xs py-0"
                >
                  完成
                </button>
              </div>
            </PopoverContent>
          </Popover>
        </div>
      </div>

      {/* Active Filter Chips Strip */}
      {activeChips.length > 0 && (
        <div className="px-4 py-1.5 border-t border-hairline/70 bg-surface/60 flex items-center gap-1.5 flex-wrap">
          <span className="text-[11px] text-ink-muted shrink-0">已启用：</span>
          {activeChips.map((chip) => (
            <button
              key={chip.key}
              type="button"
              onClick={chip.onClear}
              className="h-5 px-2 rounded-full border border-edge bg-subtle/80 hover:bg-subtle text-[11px] text-ink-primary inline-flex items-center gap-1 transition-colors"
              title="点击移除该条件"
            >
              <span>{chip.label}</span>
              <X className="w-2.5 h-2.5 text-ink-muted" />
            </button>
          ))}
          <button
            type="button"
            onClick={onResetAll}
            className="text-[11px] text-ink-muted hover:text-ink-primary hover:underline ml-1"
          >
            清空全部
          </button>
        </div>
      )}
    </div>
  );
}
