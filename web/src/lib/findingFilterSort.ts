import { Finding } from "../types";
import {
  FindingCategoryId,
  FindingCategoryMeta,
  FunnelBucket,
} from "./findingTaxonomy";
import { LivenessBucket } from "../features/reports/reportsMeta";

export type FindingSortKey =
  | "smart"
  | "newest"
  | "updated"
  | "severity_recent"
  | "tier_live"
  | "balance";

export type SortDir = "desc" | "asc";
export type FindingGroupBy = "none" | "severity" | "time" | "task";
export type FindingTimeRange = "all" | "1h" | "6h" | "24h" | "3d" | "7d";

export interface ClassifiedFinding {
  finding: Finding;
  category: FindingCategoryMeta;
  bucket: FunnelBucket;
}

export interface FindingAdvancedFilters {
  liveness: LivenessBucket;
  severities: string[];
  tiers: string[];
  statuses: string[];
  categories: FindingCategoryId[];
  domains: string[];
  taskId: number | null;
  timeRange: FindingTimeRange;
  hasProofOnly: boolean;
  hasValuationOnly: boolean;
  hideInfo: boolean;
  hideClosed: boolean;
  search: string;
}

export interface FindingGroupSection {
  key: string;
  label: string;
  badge?: string;
  items: Finding[];
}

export interface SortOptionMeta {
  key: FindingSortKey;
  label: string;
  shortLabel: string;
  rule: string;
}

export const SORT_OPTIONS: SortOptionMeta[] = [
  {
    key: "smart",
    label: "综合推荐",
    shortLabel: "综合",
    rule: "活体 × 价值等级 × 严重度 × 时效加权",
  },
  {
    key: "newest",
    label: "时间最近",
    shortLabel: "最新",
    rule: "按发现时间排序（同时间按严重度）",
  },
  {
    key: "severity_recent",
    label: "严重程度优先",
    shortLabel: "程度",
    rule: "严重→高→中→低→信息（同级按最新）",
  },
  {
    key: "updated",
    label: "最近复测/更新",
    shortLabel: "更新",
    rule: "按最新验证或更新时间（含复测刷新）",
  },
  {
    key: "tier_live",
    label: "活体价值优先",
    shortLabel: "活体P0",
    rule: "实测 LIVE + P0→P3 价值等级优先",
  },
  {
    key: "balance",
    label: "实测余额优先",
    shortLabel: "余额",
    rule: "按已探明 USD / CNY 余额排序",
  },
];

export const VALID_SORT_KEYS = new Set<FindingSortKey>(
  SORT_OPTIONS.map((o) => o.key)
);

export const TIME_RANGE_OPTIONS: Array<{
  key: FindingTimeRange;
  label: string;
  seconds: number | null;
}> = [
  { key: "all", label: "全部时间", seconds: null },
  { key: "1h", label: "1小时内", seconds: 3600 },
  { key: "6h", label: "6小时内", seconds: 6 * 3600 },
  { key: "24h", label: "24小时内", seconds: 24 * 3600 },
  { key: "3d", label: "近3天", seconds: 3 * 86400 },
  { key: "7d", label: "近7天", seconds: 7 * 86400 },
];

export const VALID_TIME_RANGES = new Set<FindingTimeRange>(
  TIME_RANGE_OPTIONS.map((o) => o.key)
);

export const GROUP_BY_OPTIONS: Array<{
  key: FindingGroupBy;
  label: string;
}> = [
  { key: "none", label: "不分组" },
  { key: "severity", label: "按严重度" },
  { key: "time", label: "按时间段" },
  { key: "task", label: "按来源任务" },
];

export const VALID_GROUP_BY = new Set<FindingGroupBy>(
  GROUP_BY_OPTIONS.map((o) => o.key)
);

export const SEVERITY_OPTIONS: Array<{
  key: string;
  label: string;
  dotClass: string;
}> = [
  { key: "critical", label: "严重", dotClass: "bg-rose-500" },
  { key: "high", label: "高危", dotClass: "bg-orange-500" },
  { key: "medium", label: "中危", dotClass: "bg-amber-500" },
  { key: "low", label: "低危", dotClass: "bg-sky-500" },
  { key: "info", label: "信息", dotClass: "bg-zinc-400" },
];

export const TIER_OPTIONS: Array<{ key: string; label: string }> = [
  { key: "P0", label: "P0 核心/高额" },
  { key: "P1", label: "P1 有效付费" },
  { key: "P2", label: "P2 受限/常规" },
  { key: "P3", label: "P3 低价/无额" },
];

export const STATUS_OPTIONS: Array<{ key: string; label: string }> = [
  { key: "open", label: "待确认" },
  { key: "confirmed", label: "已确认" },
  { key: "fixed", label: "已修复" },
  { key: "false_positive", label: "误报" },
  { key: "ignored", label: "已忽略" },
];

export const DOMAIN_OPTIONS: Array<{ key: string; label: string }> = [
  { key: "ai-llm", label: "AI / LLM" },
  { key: "web-api", label: "Web / API" },
  { key: "cloud-iam", label: "云 / IAM" },
  { key: "data-infra", label: "数据与基建" },
  { key: "net-iot", label: "网络 / IoT" },
  { key: "general", label: "通用安全" },
];

export interface FindingQuickPreset {
  id: string;
  label: string;
  description: string;
  sort: FindingSortKey;
  dir: SortDir;
  liveness: LivenessBucket;
  severities?: string[];
  tiers?: string[];
  statuses?: string[];
  timeRange?: FindingTimeRange;
  hasProofOnly?: boolean;
  hideInfo?: boolean;
  hideClosed?: boolean;
}

export const FINDING_QUICK_PRESETS: FindingQuickPreset[] = [
  {
    id: "high_urgent",
    label: "高危急办",
    description: "未关闭的严重 + 高危，按程度与最新排前",
    sort: "severity_recent",
    dir: "desc",
    liveness: "active",
    severities: ["critical", "high"],
    hideClosed: true,
  },
  {
    id: "today_new",
    label: "今日最新",
    description: "近 24 小时新发现（隐去信息级与误报/忽略），最新优先",
    sort: "newest",
    dir: "desc",
    liveness: "active",
    timeRange: "24h",
    hideInfo: true,
    hideClosed: true,
  },
  {
    id: "live_high_value",
    label: "活体高价值",
    description: "实测 LIVE 且价值 P0 / P1",
    sort: "tier_live",
    dir: "desc",
    liveness: "live",
    tiers: ["P0", "P1"],
  },
  {
    id: "proof_open",
    label: "实证待确认",
    description: "带录制流量实证但尚未最终确认，按最新排序",
    sort: "newest",
    dir: "desc",
    liveness: "active",
    statuses: ["open"],
    hasProofOnly: true,
  },
];

const SEV_WEIGHT: Record<string, number> = {
  critical: 5,
  high: 4,
  medium: 3,
  low: 2,
  info: 1,
};

const TIER_WEIGHT: Record<string, number> = {
  P0: 4,
  P1: 3,
  P2: 2,
  P3: 1,
};

const LIVE_WEIGHT: Record<string, number> = {
  live: 5,
  unverified: 3,
  unreachable: 2,
  exhausted: 1,
  revoked: 0,
};

export function extractFindingBalanceUsd(f: Finding): number {
  const val =
    f.valuation && typeof f.valuation === "object" ? f.valuation : null;
  if (!val) return -1;
  const usdCandidates = [val.balance_usd, val.remaining_usd, val.credits_usd];
  for (const raw of usdCandidates) {
    if (typeof raw === "number" && Number.isFinite(raw) && raw >= 0) {
      return raw;
    }
  }
  const cnyCandidates = [val.balance_cny, val.cny_balance];
  for (const raw of cnyCandidates) {
    if (typeof raw === "number" && Number.isFinite(raw) && raw >= 0) {
      return raw / 7.2;
    }
  }
  return -1;
}

export function hasFindingValuation(f: Finding): boolean {
  if (extractFindingBalanceUsd(f) >= 0) return true;
  const val =
    f.valuation && typeof f.valuation === "object" ? f.valuation : null;
  if (!val) return false;
  if (typeof val.model_count === "number" && val.model_count > 0) return true;
  if (Array.isArray(val.models) && val.models.length > 0) return true;
  if (typeof val.scopes === "string" && val.scopes.trim().length > 0)
    return true;
  if (Array.isArray(val.scopes) && val.scopes.length > 0) return true;
  if (typeof val.db_keys === "number" && val.db_keys > 0) return true;
  if (typeof val.indices_count === "number" && val.indices_count > 0)
    return true;
  return false;
}

export function findingEffectiveUpdatedTs(f: Finding): number {
  return Math.max(f.verified_at || 0, f.updated_at || 0, f.created_at || 0);
}

export function computeSmartScore(f: Finding, nowSec: number): number {
  let score = 0;
  const lv = (f.liveness || "unverified").toLowerCase();
  if (lv === "live") score += 45;
  else if (lv === "unverified") score += 12;
  else if (lv === "exhausted") score -= 15;
  else if (lv === "revoked") score -= 35;

  const tier = (f.value_tier || "P2").toUpperCase();
  if (tier === "P0") score += 40;
  else if (tier === "P1") score += 28;
  else if (tier === "P2") score += 12;
  else if (tier === "P3") score -= 10;

  const sev = (f.severity || "info").toLowerCase();
  if (sev === "critical") score += 36;
  else if (sev === "high") score += 26;
  else if (sev === "medium") score += 14;
  else if (sev === "low") score += 5;
  else score -= 8;

  const st = (f.status || "open").toLowerCase();
  if (st === "confirmed") score += 10;
  else if (st === "fixed") score -= 25;
  else if (st === "ignored") score -= 45;
  else if (st === "false_positive") score -= 60;

  const age = Math.max(0, nowSec - (f.created_at || 0));
  if (age <= 3600) score += 24;
  else if (age <= 6 * 3600) score += 18;
  else if (age <= 86400) score += 12;
  else if (age <= 3 * 86400) score += 6;
  else if (age <= 7 * 86400) score += 2;

  if (f.proof_traffic_id) score += 4;
  if (extractFindingBalanceUsd(f) > 0) score += 15;
  return score;
}

export function filterClassifiedFindings(
  items: ClassifiedFinding[],
  filters: FindingAdvancedFilters,
  nowSec: number
): ClassifiedFinding[] {
  const sevSet =
    filters.severities.length > 0 ? new Set(filters.severities) : null;
  const tierSet =
    filters.tiers.length > 0
      ? new Set(filters.tiers.map((t) => t.toUpperCase()))
      : null;
  const statusSet =
    filters.statuses.length > 0 ? new Set(filters.statuses) : null;
  const catSet =
    filters.categories.length > 0 ? new Set(filters.categories) : null;
  const domainSet =
    filters.domains.length > 0
      ? new Set(filters.domains.map((d) => d.toLowerCase()))
      : null;

  const trOpt = TIME_RANGE_OPTIONS.find((t) => t.key === filters.timeRange);
  const minCreatedTs =
    trOpt?.seconds != null ? nowSec - trOpt.seconds : null;

  const searchTokens = filters.search
    .trim()
    .toLowerCase()
    .split(/\s+/)
    .filter(Boolean);

  return items.filter((item) => {
    const f = item.finding;
    if (filters.liveness === "active" && item.bucket === "dead") return false;
    if (filters.liveness === "live" && item.bucket !== "live") return false;
    if (filters.liveness === "review" && item.bucket !== "review") return false;
    if (filters.liveness === "dead" && item.bucket !== "dead") return false;

    if (sevSet && !sevSet.has((f.severity || "info").toLowerCase())) {
      return false;
    }
    if (tierSet && !tierSet.has((f.value_tier || "P2").toUpperCase())) {
      return false;
    }
    if (statusSet && !statusSet.has((f.status || "open").toLowerCase())) {
      return false;
    }
    if (catSet && !catSet.has(item.category.id)) {
      return false;
    }
    if (domainSet && !domainSet.has((f.domain || "general").toLowerCase())) {
      return false;
    }
    if (filters.taskId !== null && f.task_id !== filters.taskId) {
      return false;
    }
    if (minCreatedTs !== null && (f.created_at || 0) < minCreatedTs) {
      return false;
    }
    if (filters.hasProofOnly && !f.proof_traffic_id) {
      return false;
    }
    if (filters.hasValuationOnly && !hasFindingValuation(f)) {
      return false;
    }
    if (filters.hideInfo && (f.severity || "").toLowerCase() === "info") {
      return false;
    }
    if (
      filters.hideClosed &&
      (f.status === "false_positive" ||
        f.status === "ignored" ||
        f.status === "fixed")
    ) {
      return false;
    }
    if (searchTokens.length > 0) {
      const hay = [
        `#${f.id}`,
        String(f.id),
        f.task_id ? `t#${f.task_id}` : "",
        f.proof_traffic_id ? `traffic#${f.proof_traffic_id}` : "",
        f.title || "",
        f.vuln_type || "",
        f.summary || "",
        f.domain || "",
        f.verifier_id || "",
        item.category.label,
      ]
        .join(" ")
        .toLowerCase();
      for (const tok of searchTokens) {
        if (!hay.includes(tok)) return false;
      }
    }
    return true;
  });
}

export function sortFindings(
  items: Finding[],
  sortKey: FindingSortKey,
  dir: SortDir,
  nowSec: number
): Finding[] {
  const sign = dir === "asc" ? -1 : 1;
  const copy = [...items];
  copy.sort((a, b) => {
    const sevA = SEV_WEIGHT[(a.severity || "info").toLowerCase()] ?? 0;
    const sevB = SEV_WEIGHT[(b.severity || "info").toLowerCase()] ?? 0;
    const tierA = TIER_WEIGHT[(a.value_tier || "P2").toUpperCase()] ?? 0;
    const tierB = TIER_WEIGHT[(b.value_tier || "P2").toUpperCase()] ?? 0;
    const liveA = LIVE_WEIGHT[(a.liveness || "unverified").toLowerCase()] ?? 0;
    const liveB = LIVE_WEIGHT[(b.liveness || "unverified").toLowerCase()] ?? 0;

    let primary = 0;
    switch (sortKey) {
      case "newest": {
        primary = (a.created_at || 0) - (b.created_at || 0);
        if (primary !== 0) return sign * -primary;
        if (sevA !== sevB) return sevB - sevA;
        return dir === "asc" ? a.id - b.id : b.id - a.id;
      }
      case "updated": {
        const ua = findingEffectiveUpdatedTs(a);
        const ub = findingEffectiveUpdatedTs(b);
        if (ua !== ub) return dir === "asc" ? ua - ub : ub - ua;
        if (sevA !== sevB) return sevB - sevA;
        return dir === "asc" ? a.id - b.id : b.id - a.id;
      }
      case "severity_recent": {
        if (sevA !== sevB) return dir === "asc" ? sevA - sevB : sevB - sevA;
        if (tierA !== tierB) return dir === "asc" ? tierA - tierB : tierB - tierA;
        if ((a.created_at || 0) !== (b.created_at || 0)) {
          return (b.created_at || 0) - (a.created_at || 0);
        }
        return b.id - a.id;
      }
      case "tier_live": {
        const la = liveA === 5 ? 1 : 0;
        const lb = liveB === 5 ? 1 : 0;
        if (la !== lb) return dir === "asc" ? la - lb : lb - la;
        if (tierA !== tierB) return dir === "asc" ? tierA - tierB : tierB - tierA;
        if (liveA !== liveB) return dir === "asc" ? liveA - liveB : liveB - liveA;
        if (sevA !== sevB) return sevB - sevA;
        return (b.created_at || 0) - (a.created_at || 0) || b.id - a.id;
      }
      case "balance": {
        const ba = extractFindingBalanceUsd(a);
        const bb = extractFindingBalanceUsd(b);
        const hasA = ba >= 0 ? 1 : 0;
        const hasB = bb >= 0 ? 1 : 0;
        if (hasA !== hasB) return hasB - hasA;
        if (ba !== bb) return dir === "asc" ? ba - bb : bb - ba;
        if (tierA !== tierB) return tierB - tierA;
        return (b.created_at || 0) - (a.created_at || 0) || b.id - a.id;
      }
      case "smart":
      default: {
        const sa = computeSmartScore(a, nowSec);
        const sb = computeSmartScore(b, nowSec);
        if (sa !== sb) return dir === "asc" ? sa - sb : sb - sa;
        if ((a.created_at || 0) !== (b.created_at || 0)) {
          return (b.created_at || 0) - (a.created_at || 0);
        }
        return b.id - a.id;
      }
    }
  });
  return copy;
}

export function groupFindings(
  items: Finding[],
  groupBy: FindingGroupBy,
  taskTitleMap: Map<number, string>,
  nowSec: number
): FindingGroupSection[] {
  if (groupBy === "none") {
    return items.length > 0 ? [{ key: "all", label: "", items }] : [];
  }

  if (groupBy === "severity") {
    const map = new Map<string, Finding[]>();
    for (const s of SEVERITY_OPTIONS) map.set(s.key, []);
    for (const f of items) {
      const k = (f.severity || "info").toLowerCase();
      const bucket = map.get(k);
      if (bucket) bucket.push(f);
      else map.get("info")?.push(f);
    }
    return SEVERITY_OPTIONS.map((s) => ({
      key: `sev-${s.key}`,
      label: s.label,
      items: map.get(s.key) || [],
    })).filter((g) => g.items.length > 0);
  }

  if (groupBy === "time") {
    const buckets: Array<{ key: string; label: string; items: Finding[] }> = [
      { key: "t-1h", label: "1 小时内", items: [] },
      { key: "t-24h", label: "今天（24 小时内）", items: [] },
      { key: "t-48h", label: "昨天（24–48 小时）", items: [] },
      { key: "t-7d", label: "近 7 天", items: [] },
      { key: "t-old", label: "更早", items: [] },
    ];
    for (const f of items) {
      const age = Math.max(0, nowSec - (f.created_at || 0));
      if (age <= 3600) buckets[0].items.push(f);
      else if (age <= 86400) buckets[1].items.push(f);
      else if (age <= 2 * 86400) buckets[2].items.push(f);
      else if (age <= 7 * 86400) buckets[3].items.push(f);
      else buckets[4].items.push(f);
    }
    return buckets.filter((b) => b.items.length > 0);
  }

  // groupBy === "task" (preserve order of first appearance from current sort)
  const taskOrder: number[] = [];
  const taskMap = new Map<number, Finding[]>();
  for (const f of items) {
    const tid = f.task_id ?? 0;
    let arr = taskMap.get(tid);
    if (!arr) {
      arr = [];
      taskMap.set(tid, arr);
      taskOrder.push(tid);
    }
    arr.push(f);
  }
  return taskOrder.map((tid) => {
    const title = tid > 0 ? taskTitleMap.get(tid) : undefined;
    const label =
      tid > 0
        ? title
          ? `任务 #${tid} · ${title}`
          : `任务 #${tid}`
        : "独立/历史导入战果";
    return {
      key: `task-${tid}`,
      label,
      items: taskMap.get(tid) || [],
    };
  });
}

export interface FindingFacetCounts {
  severities: Record<string, number>;
  tiers: Record<string, number>;
  statuses: Record<string, number>;
  categories: Record<string, { total: number; live: number }>;
  domains: Record<string, number>;
  tasks: Array<{ taskId: number; count: number; live: number }>;
  hasProof: number;
  hasValuation: number;
  infoCount: number;
  closedCount: number;
}

export function computeFacetCounts(
  bucketFiltered: ClassifiedFinding[]
): FindingFacetCounts {
  const severities: Record<string, number> = {};
  const tiers: Record<string, number> = {};
  const statuses: Record<string, number> = {};
  const categories: Record<string, { total: number; live: number }> = {};
  const domains: Record<string, number> = {};
  const taskCounter = new Map<number, { count: number; live: number }>();
  let hasProof = 0;
  let hasValuation = 0;
  let infoCount = 0;
  let closedCount = 0;

  for (const item of bucketFiltered) {
    const f = item.finding;
    const sev = (f.severity || "info").toLowerCase();
    severities[sev] = (severities[sev] || 0) + 1;
    if (sev === "info") infoCount++;

    const tier = (f.value_tier || "P2").toUpperCase();
    tiers[tier] = (tiers[tier] || 0) + 1;

    const st = (f.status || "open").toLowerCase();
    statuses[st] = (statuses[st] || 0) + 1;
    if (st === "false_positive" || st === "ignored" || st === "fixed") {
      closedCount++;
    }

    const catSlot =
      categories[item.category.id] ||
      (categories[item.category.id] = { total: 0, live: 0 });
    catSlot.total++;
    if (item.bucket === "live") catSlot.live++;

    const dom = (f.domain || "general").toLowerCase();
    domains[dom] = (domains[dom] || 0) + 1;

    if (f.task_id) {
      const slot = taskCounter.get(f.task_id) || { count: 0, live: 0 };
      slot.count++;
      if (item.bucket === "live") slot.live++;
      taskCounter.set(f.task_id, slot);
    }

    if (f.proof_traffic_id) hasProof++;
    if (hasFindingValuation(f)) hasValuation++;
  }

  const tasks = Array.from(taskCounter.entries())
    .map(([taskId, v]) => ({ taskId, count: v.count, live: v.live }))
    .sort((a, b) => b.count - a.count || b.taskId - a.taskId);

  return {
    severities,
    tiers,
    statuses,
    categories,
    domains,
    tasks,
    hasProof,
    hasValuation,
    infoCount,
    closedCount,
  };
}

export function countActiveAdvancedFilters(
  filters: FindingAdvancedFilters
): number {
  let count = 0;
  if (filters.severities.length > 0) count++;
  if (filters.tiers.length > 0) count++;
  if (filters.statuses.length > 0) count++;
  if (filters.categories.length > 0) count++;
  if (filters.domains.length > 0) count++;
  if (filters.taskId !== null) count++;
  if (filters.timeRange !== "all") count++;
  if (filters.hasProofOnly) count++;
  if (filters.hasValuationOnly) count++;
  if (filters.hideInfo) count++;
  if (filters.hideClosed) count++;
  return count;
}

export function parseCsvList<T extends string = string>(
  raw: string | null,
  valid?: Set<T>
): T[] {
  if (!raw || raw.trim() === "" || raw.trim() === "all") return [];
  const seen = new Set<T>();
  const out: T[] = [];
  for (const part of raw.split(",")) {
    const clean = part.trim();
    if (!clean || clean === "all") continue;
    if (valid && !valid.has(clean as T)) continue;
    if (!seen.has(clean as T)) {
      seen.add(clean as T);
      out.push(clean as T);
    }
  }
  return out;
}

export function encodeCsvList(vals: string[]): string | null {
  return vals.length > 0 ? vals.join(",") : null;
}

export function toggleCsvValue<T extends string>(arr: T[], val: T): T[] {
  return arr.includes(val) ? arr.filter((x) => x !== val) : [...arr, val];
}
