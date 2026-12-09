import { memo, useMemo, useState } from "react";
import {
  ArrowDownWideNarrow,
  ArrowUpNarrowWide,
  Check,
  ClipboardCopy,
  MessageSquare,
  Play,
  RotateCcw,
  Search,
} from "lucide-react";
import { CodeBlock } from "../../components/CodeBlock";
import { SegmentedControl } from "../../components/ui/SegmentedControl";
import {
  FindingSortKey,
  SortDir,
  sortFindings,
  toggleCsvValue,
} from "../../lib/findingFilterSort";
import { findingFunnelBucket } from "../../lib/findingTaxonomy";
import { formatDateTime, formatTimeAgo, RISK_BADGE } from "../../lib/format";
import { ActionReport, Finding, PageId } from "../../types";
import { LIVENESS_BADGE, LOOT_STATUS_META } from "../reports/reportsMeta";
import { ComposerContextRef } from "./timelineModel";

const LOOT_SORT_OPTIONS: Array<{ key: FindingSortKey; label: string }> = [
  { key: "newest", label: "时间最近" },
  { key: "severity_recent", label: "严重程度" },
  { key: "tier_live", label: "活体价值" },
  { key: "smart", label: "综合推荐" },
];

const LOOT_SEV_GROUPS: Array<{ key: string; label: string }> = [
  { key: "critical", label: "严重" },
  { key: "high", label: "高危" },
  { key: "medium", label: "中危" },
  { key: "low_info", label: "低/信息" },
];

export const TaskLootWorkbench = memo(function TaskLootWorkbench({
  taskFindings,
  taskReports,
  totalFindingCount,
  loadingLoot,
  retestingFid,
  copiedSecretKey,
  onCopyPlain,
  onRetestFinding,
  onAttachContext,
  onStartFindingChat,
  onNavigate,
}: {
  taskFindings: Finding[];
  taskReports: ActionReport[];
  totalFindingCount: number;
  loadingLoot: boolean;
  retestingFid: number | null;
  copiedSecretKey: string | null;
  onCopyPlain: (key: string, text: string) => void;
  onRetestFinding: (fid: number) => void;
  onAttachContext: (ctx: ComposerContextRef) => void;
  onStartFindingChat?: (findings: Finding[]) => void;
  onNavigate: (p: PageId) => void;
}) {
  const [sortKey, setSortKey] = useState<FindingSortKey>("newest");
  const [sortDir, setSortDir] = useState<SortDir>("desc");
  const [livenessFilter, setLivenessFilter] = useState<
    "all" | "live" | "review" | "dead"
  >("all");
  const [sevFilter, setSevFilter] = useState<string[]>([]);
  const [searchText, setSearchText] = useState("");
  const [visibleCap, setVisibleCap] = useState(80);
  const [expandAllBriefLoot, setExpandAllBriefLoot] = useState(false);
  const [hideBriefed, setHideBriefed] = useState(true);

  const canonicalReport = taskReports[0] ?? null;
  const canonicalLoot = canonicalReport?.loot_items ?? [];
  const briefedFindingIds = useMemo(() => {
    const ids = new Set<number>();
    for (const item of canonicalLoot) {
      if (item.finding_id) ids.add(item.finding_id);
      for (const sfid of item.source_finding_ids ?? []) ids.add(sfid);
    }
    return ids;
  }, [canonicalLoot]);

  const nowSec = useMemo(
    () => Math.floor(Date.now() / 1000),
    [taskFindings, sortKey, sortDir, livenessFilter, sevFilter, searchText]
  );

  const livenessCounts = useMemo(() => {
    let live = 0;
    let review = 0;
    let dead = 0;
    for (const f of taskFindings) {
      const b = findingFunnelBucket(f);
      if (b === "live") live++;
      else if (b === "dead") dead++;
      else review++;
    }
    return { all: taskFindings.length, live, review, dead };
  }, [taskFindings]);

  const sortedLootFindings = useMemo(() => {
    const tokens = searchText.trim().toLowerCase().split(/\s+/).filter(Boolean);
    const filtered = taskFindings.filter((f) => {
      if (hideBriefed && briefedFindingIds.has(f.id)) return false;
      const bucket = findingFunnelBucket(f);
      if (livenessFilter === "live" && bucket !== "live") return false;
      if (livenessFilter === "review" && bucket !== "review") return false;
      if (livenessFilter === "dead" && bucket !== "dead") return false;

      if (sevFilter.length > 0) {
        const sev = (f.severity || "info").toLowerCase();
        const groupKey = sev === "low" || sev === "info" ? "low_info" : sev;
        if (!sevFilter.includes(groupKey)) return false;
      }

      if (tokens.length > 0) {
        const hay = `${f.id} #${f.id} ${f.title} ${f.summary} ${
          f.domain || ""
        } ${f.verifier_id || ""}`.toLowerCase();
        for (const t of tokens) {
          if (!hay.includes(t)) return false;
        }
      }
      return true;
    });

    return sortFindings(filtered, sortKey, sortDir, nowSec);
  }, [
    taskFindings,
    hideBriefed,
    briefedFindingIds,
    livenessFilter,
    sevFilter,
    searchText,
    sortKey,
    sortDir,
    nowSec,
  ]);

  const hasFilter =
    livenessFilter !== "all" || sevFilter.length > 0 || searchText.trim() !== "";

  return (
    <div className="space-y-4">
      {loadingLoot && taskFindings.length === 0 && taskReports.length === 0 ? (
        <div className="py-12 text-center text-xs text-ink-muted">
          正在加载实测战利品与关联简报...
        </div>
      ) : null}

      {canonicalReport && (
        <div className="space-y-2.5">
          <div className="text-xs font-semibold text-ink-primary flex items-center justify-between gap-2 flex-wrap">
            <div className="flex items-center gap-2">
              <span>活体战利品主简报</span>
              {(canonicalReport.revision ?? 1) > 1 && (
                <span className="px-1.5 py-0.5 rounded bg-emerald-500/12 border border-emerald-500/35 text-emerald-700 dark:text-emerald-300 font-mono text-[10.5px]">
                  v{canonicalReport.revision}
                </span>
              )}
              <span className="text-[11px] font-normal text-ink-muted">
                {canonicalLoot.length} 项独立战利品
              </span>
            </div>
            <button
              type="button"
              onClick={() => onNavigate("reports")}
              className="text-[11px] underline text-ink-secondary hover:text-ink-primary"
            >
              打开完整简报区
            </button>
          </div>

          <div className="p-3.5 rounded-xl border border-hairline bg-surface space-y-2.5">
            <div className="flex items-center justify-between gap-2">
              <span className="text-sm font-semibold text-ink-primary truncate">
                #{canonicalReport.id} {canonicalReport.title}
              </span>
              <span className="text-[11px] text-ink-muted shrink-0">
                {formatTimeAgo(canonicalReport.updated_at || canonicalReport.created_at)}
              </span>
            </div>
            {canonicalReport.change_summary && (
              <div className="text-[11.5px] text-emerald-800 dark:text-emerald-300 bg-emerald-500/[0.08] border border-emerald-500/25 rounded-lg px-2.5 py-1.5">
                {canonicalReport.change_summary}
              </div>
            )}
            {canonicalLoot.length > 0 ? (
              (() => {
                const active = canonicalLoot.filter((i) => i.verify_status !== "invalid");
                const visible = expandAllBriefLoot ? active : active.slice(0, 3);
                const invalidCnt = canonicalLoot.length - active.length;
                return (
                  <div className="space-y-2">
                    {visible.map((item, idx) => {
                      const stMeta =
                        LOOT_STATUS_META[item.verify_status] ||
                        LOOT_STATUS_META.unverified;
                      return (
                        <div
                          key={`${item.finding_id ?? idx}-${idx}`}
                          className="p-2.5 rounded-lg border border-hairline bg-elevated space-y-1.5 text-xs"
                        >
                          <div className="flex items-center justify-between gap-2 flex-wrap">
                            <span className="font-semibold text-ink-primary">
                              {item.title}
                            </span>
                            <div className="flex items-center gap-1.5 shrink-0">
                              {item.quota_note && (
                                <span className="text-[10px] px-1.5 py-0.5 rounded border border-amber-500/35 bg-amber-500/10 text-amber-800 dark:text-amber-200">
                                  {item.quota_note}
                                </span>
                              )}
                              <span
                                className={`text-[10px] px-1.5 py-0.5 rounded border ${stMeta.cls}`}
                              >
                                {stMeta.label}
                              </span>
                            </div>
                          </div>
                          {item.secret_plain && (
                            <div className="flex items-start justify-between gap-2 p-2 rounded bg-code text-[#F2EFE9] font-mono text-[11px]">
                              <span className="break-all select-all">
                                {item.secret_plain}
                              </span>
                              <button
                                type="button"
                                onClick={() =>
                                  onCopyPlain(
                                    `rpt-${canonicalReport.id}-${idx}`,
                                    item.secret_plain
                                  )
                                }
                                className="shrink-0 text-[10px] px-1.5 py-0.5 rounded bg-white/10 hover:bg-white/20"
                              >
                                {copiedSecretKey === `rpt-${canonicalReport.id}-${idx}` ? (
                                  <Check className="w-3 h-3 text-emerald-400" />
                                ) : (
                                  <ClipboardCopy className="w-3 h-3" />
                                )}
                              </button>
                            </div>
                          )}
                          {item.verify_cmd && (
                            <CodeBlock label="验证命令" code={item.verify_cmd} />
                          )}
                        </div>
                      );
                    })}
                    {(active.length > 3 || invalidCnt > 0) && (
                      <div className="flex items-center justify-between text-[11px] pt-0.5">
                        {active.length > 3 ? (
                          <button
                            type="button"
                            onClick={() => setExpandAllBriefLoot((v) => !v)}
                            className="text-ink-secondary hover:text-ink-primary underline"
                          >
                            {expandAllBriefLoot
                              ? "收起为 Top 3 战利品"
                              : `展开其余 ${active.length - 3} 项战利品`}
                          </button>
                        ) : (
                          <span />
                        )}
                        {invalidCnt > 0 && (
                          <span className="text-ink-muted">
                            另有 {invalidCnt} 项已失效归档（完整简报页可查）
                          </span>
                        )}
                      </div>
                    )}
                  </div>
                );
              })()
            ) : (
              <p className="text-xs text-ink-muted line-clamp-2">
                {canonicalReport.what_is_it}
              </p>
            )}
          </div>
        </div>
      )}

      <div className="space-y-2.5">
        <div className="flex items-center justify-between gap-2 flex-wrap">
          <div className="text-xs font-semibold text-ink-primary">
            候选发现（命中 {sortedLootFindings.length} / 总计{" "}
            {totalFindingCount} 条）
          </div>

          <div className="flex items-center gap-1.5 flex-wrap">
            <select
              aria-label="候选发现排序方式"
              value={sortKey}
              onChange={(e) => setSortKey(e.target.value as FindingSortKey)}
              className="sg-input h-7 py-0 px-2 text-xs w-auto"
            >
              {LOOT_SORT_OPTIONS.map((opt) => (
                <option key={opt.key} value={opt.key}>
                  排序: {opt.label}
                </option>
              ))}
            </select>

            <button
              type="button"
              onClick={() =>
                setSortDir((prev) => (prev === "desc" ? "asc" : "desc"))
              }
              title={sortDir === "desc" ? "降序，点击切升序" : "升序，点击切降序"}
              aria-label="切换升降序"
              className="h-7 px-2 rounded-md border border-edge bg-surface text-ink-secondary hover:text-ink-primary hover:bg-subtle text-xs inline-flex items-center"
            >
              {sortDir === "desc" ? (
                <ArrowDownWideNarrow className="w-3.5 h-3.5" />
              ) : (
                <ArrowUpNarrowWide className="w-3.5 h-3.5" />
              )}
            </button>

            <input
              type="search"
              value={searchText}
              onChange={(e) => setSearchText(e.target.value)}
              placeholder="搜标题 / #ID..."
              className="sg-input h-7 py-0 px-2 text-xs w-32 sm:w-40"
            />
          </div>
        </div>

        <div className="flex items-center justify-between gap-2 flex-wrap">
          <SegmentedControl
            size="xs"
            tone="inverse"
            value={livenessFilter}
            onChange={setLivenessFilter}
            ariaLabel="按活体状态筛选"
            options={[
              { value: "all", label: "全部", count: livenessCounts.all },
              {
                value: "live",
                label: "LIVE",
                count: livenessCounts.live,
                accentClass: "text-emerald-700 dark:text-emerald-300",
              },
              { value: "review", label: "待复核", count: livenessCounts.review },
              { value: "dead", label: "死链", count: livenessCounts.dead },
            ]}
          />

          <div className="flex items-center gap-1 flex-wrap">
            {briefedFindingIds.size > 0 && (
              <button
                type="button"
                onClick={() => setHideBriefed((v) => !v)}
                className={`h-6 px-2 rounded border text-[11px] transition-colors ${
                  hideBriefed
                    ? "bg-emerald-500/12 text-emerald-800 dark:text-emerald-200 border-emerald-500/35 font-medium"
                    : "border-edge bg-surface text-ink-secondary hover:bg-subtle"
                }`}
                title="隐藏已在上方主简报展示过的条目，避免同屏重复"
              >
                {hideBriefed ? `已去重简报 (${briefedFindingIds.size})` : "显示全部含简报"}
              </button>
            )}
            {LOOT_SEV_GROUPS.map((g) => {
              const active = sevFilter.includes(g.key);
              return (
                <button
                  key={g.key}
                  type="button"
                  onClick={() => setSevFilter((prev) => toggleCsvValue(prev, g.key))}
                  className={`h-6 px-2 rounded border text-[11px] transition-colors ${
                    active
                      ? "bg-inverse text-ink-inverse border-transparent font-medium"
                      : "border-edge bg-surface text-ink-secondary hover:bg-subtle"
                  }`}
                >
                  {g.label}
                </button>
              );
            })}
            {hasFilter && (
              <button
                type="button"
                onClick={() => {
                  setLivenessFilter("all");
                  setSevFilter([]);
                  setSearchText("");
                }}
                className="sg-btn-ghost h-6 px-1.5 text-[11px]"
                title="清空筛选"
              >
                <RotateCcw className="w-3 h-3" />
              </button>
            )}
          </div>
        </div>

        {sortedLootFindings.length === 0 && !loadingLoot ? (
          <div className="py-10 text-center text-xs text-ink-muted rounded-xl border border-dashed border-hairline">
            暂无匹配的漏洞或战利品记录
          </div>
        ) : (
          <div className="space-y-2">
            {sortedLootFindings.slice(0, visibleCap).map((f) => {
              const sev = RISK_BADGE[f.severity] || RISK_BADGE.info;
              const isLive = f.liveness === "live";
              return (
                <div
                  key={f.id}
                  style={{
                    contentVisibility: "auto",
                    containIntrinsicSize: "0 92px",
                  }}
                  className="p-3 rounded-xl border border-hairline bg-surface space-y-1.5 text-xs"
                >
                  <div className="flex items-start justify-between gap-2 flex-wrap sm:flex-nowrap">
                    <div className="min-w-0 flex-1">
                      <div className="flex flex-wrap items-center gap-1.5">
                        <span
                          className={`px-1.5 py-0.5 rounded border text-[10px] ${sev.cls}`}
                        >
                          {sev.label}
                        </span>
                        <span className="font-mono text-ink-muted">#{f.id}</span>
                        {isLive ? (
                          <span className="px-1.5 py-0.5 rounded border border-emerald-500/35 bg-emerald-500/12 text-[10px] font-mono font-semibold text-emerald-700 dark:text-emerald-300">
                            {f.value_tier || "P1"} LIVE
                          </span>
                        ) : f.liveness ? (
                          <span className="px-1.5 py-0.5 rounded border border-hairline bg-subtle text-[10px] text-ink-muted">
                            {(LIVENESS_BADGE[f.liveness] || LIVENESS_BADGE.unverified).label}
                          </span>
                        ) : null}
                        <span className="px-1.5 py-0.5 rounded bg-subtle text-[10px] font-mono text-ink-secondary">
                          {f.status}
                        </span>
                        <span
                          className="text-[11px] text-ink-muted tabular-nums ml-auto sm:ml-1"
                          title={formatDateTime(f.created_at)}
                        >
                          {formatTimeAgo(f.created_at)}
                        </span>
                      </div>
                      <div className="font-semibold text-ink-primary mt-1 break-words">
                        {f.title}
                      </div>
                    </div>
                    <div className="flex items-center gap-1.5 shrink-0 flex-wrap">
                      {onStartFindingChat && (
                        <button
                          type="button"
                          onClick={() => onStartFindingChat([f])}
                          className="sg-btn-primary text-[11px] py-1 px-2"
                          title="围绕此战果开启独立 Agent 对话"
                        >
                          <MessageSquare className="w-3 h-3" />
                          <span>专项对话</span>
                        </button>
                      )}
                      <button
                        type="button"
                        onClick={() =>
                          onAttachContext({
                            kind: "finding",
                            label: `发现 #${f.id} · ${f.title.slice(0, 26)}`,
                            prefixText: `针对发现 #${f.id}（${f.title}）继续顺藤摸瓜深挖：`,
                          })
                        }
                        className="sg-btn-secondary text-[11px] py-1 px-2"
                      >
                        <Search className="w-3 h-3" />
                        <span>顺着深挖</span>
                      </button>
                      <button
                        type="button"
                        disabled={retestingFid === f.id}
                        onClick={() => onRetestFinding(f.id)}
                        className="sg-btn-secondary text-[11px] py-1 px-2"
                      >
                        <Play className="w-3 h-3" />
                        <span>
                          {retestingFid === f.id ? "复测中..." : "实测复测"}
                        </span>
                      </button>
                    </div>
                  </div>
                  <p className="text-[11.5px] text-ink-secondary whitespace-pre-wrap break-all">
                    {f.summary}
                  </p>
                </div>
              );
            })}
            {sortedLootFindings.length > visibleCap && (
              <button
                type="button"
                onClick={() => setVisibleCap((n) => n + 80)}
                className="w-full h-8 rounded-lg border border-dashed border-edge-strong text-xs text-ink-secondary hover:bg-subtle transition-colors"
              >
                加载更多（剩余 {sortedLootFindings.length - visibleCap} 条）
              </button>
            )}
          </div>
        )}
      </div>
    </div>
  );
});
