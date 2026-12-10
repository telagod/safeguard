export const UNNAMED_PROFILE_PARAM = "__unnamed__";

export interface ProfileFilterOption {
  key: string;
  param: string;
  label: string;
  totalTokens: number;
  isDefault: boolean;
  isArchived: boolean;
  isUnnamed: boolean;
}

function trimTrailingDotZeros(fixed: string): string {
  return fixed.replace(/\.0+$/, "").replace(/(\.\d*[1-9])0+$/, "$1");
}

/**
 * Formats token quantities with K / M / B suffixes (e.g. 950 -> "950",
 * 1234 -> "1.2k", 12_500_000 -> "12.5M", 1_248_530_861 -> "1.25B").
 */
export function formatCompactTokens(n: number | null | undefined): string {
  if (n == null || !Number.isFinite(n) || n <= 0) return "0";
  if (n >= 999_950_000) return `${trimTrailingDotZeros((n / 1_000_000_000).toFixed(2))}B`;
  if (n >= 999_950) return `${trimTrailingDotZeros((n / 1_000_000).toFixed(1))}M`;
  if (n >= 1000) return `${trimTrailingDotZeros((n / 1000).toFixed(1))}k`;
  return String(Math.round(n));
}

/** Formats call/task integer counts cleanly for compact KPI tiles. */
export function formatCompactCount(n: number | null | undefined): string {
  if (n == null || !Number.isFinite(n) || n <= 0) return "0";
  if (n >= 999_950) return `${trimTrailingDotZeros((n / 1_000_000).toFixed(1))}M`;
  if (n >= 1000) return `${trimTrailingDotZeros((n / 1000).toFixed(1))}k`;
  return String(Math.round(n));
}

/** Formats average latency in ms to ms / s / m+s display. */
export function formatLatencyMs(ms: number | null | undefined): string {
  if (ms == null || !Number.isFinite(ms) || ms <= 0) return "—";
  if (ms < 1000) return `${Math.round(ms)}ms`;
  const sec = ms / 1000;
  if (sec < 60) return `${trimTrailingDotZeros(sec.toFixed(1))}s`;
  const mins = Math.floor(sec / 60);
  const remSec = Math.round(sec % 60);
  return `${mins}m${String(remSec).padStart(2, "0")}s`;
}

/** Formats optional EUR spend cleanly when configured on a profile. */
export function formatEur(cost: number | null | undefined): string | null {
  if (cost == null || !Number.isFinite(cost) || cost < 0) return null;
  if (cost === 0) return "€0.00";
  if (cost < 0.01) return "<€0.01";
  if (cost < 100) return `€${cost.toFixed(2)}`;
  return `€${cost.toFixed(1)}`;
}

/** Formats X-axis tick labels cleanly for hourly (local HH:00) or daily (MM-DD) buckets. */
export function formatBucketAxisLabel(ts: string, granularity: "hour" | "day"): string {
  if (!ts) return "";
  if (granularity === "hour") {
    const parsed = new Date(ts);
    if (!Number.isNaN(parsed.getTime())) {
      return `${String(parsed.getHours()).padStart(2, "0")}:00`;
    }
    return ts.length >= 16 ? ts.slice(11, 16) : ts;
  }
  return ts.length >= 10 ? ts.slice(5, 10) : ts;
}

/** Formats tooltip headers with full date/hour precision. */
export function formatBucketTooltipLabel(ts: string, granularity: "hour" | "day"): string {
  if (!ts) return "";
  if (granularity === "hour") {
    const parsed = new Date(ts);
    if (!Number.isNaN(parsed.getTime())) {
      const mm = String(parsed.getMonth() + 1).padStart(2, "0");
      const dd = String(parsed.getDate()).padStart(2, "0");
      const hh = String(parsed.getHours()).padStart(2, "0");
      return `${mm}-${dd} ${hh}:00`;
    }
  }
  return ts;
}

/** Clamps a ratio `part / total * 100` to [0, 100]. */
export function safePct(part: number, total: number): number {
  if (!Number.isFinite(part) || !Number.isFinite(total) || total <= 0 || part <= 0) return 0;
  return Math.min(100, Math.max(0, (part / total) * 100));
}

/** Maps a dimension profile key (`""` -> `"__unnamed__"`) to the API filter query param. */
export function profileToFilterParam(key: string): string {
  return key === "" ? UNNAMED_PROFILE_PARAM : key;
}

/**
 * Merges configured LLM profiles with historical/unassigned profiles observed
 * in `llm_usage` without silently folding archived profiles into Default.
 */
export function buildProfileFilterOptions(
  configured: ReadonlyArray<{ name: string; is_default?: boolean }> | null | undefined,
  observed: ReadonlyArray<{ key: string; total_tokens: number }> | null | undefined,
): ProfileFilterOption[] {
  const safeConfigured = Array.isArray(configured) ? configured : [];
  const safeObserved = Array.isArray(observed) ? observed : [];

  const observedTokens = new Map<string, number>();
  for (const item of safeObserved) {
    observedTokens.set(item.key, item.total_tokens);
  }

  const seen = new Set<string>();
  const configuredOptions: ProfileFilterOption[] = [];
  for (const prof of safeConfigured) {
    if (!prof.name || seen.has(prof.name)) continue;
    seen.add(prof.name);
    configuredOptions.push({
      key: prof.name,
      param: prof.name,
      label: prof.name,
      totalTokens: observedTokens.get(prof.name) ?? 0,
      isDefault: Boolean(prof.is_default),
      isArchived: false,
      isUnnamed: false,
    });
  }

  const archivedOptions: ProfileFilterOption[] = [];
  let unnamedOption: ProfileFilterOption | null = null;
  for (const item of safeObserved) {
    if (seen.has(item.key)) continue;
    seen.add(item.key);
    if (item.key === "") {
      unnamedOption = {
        key: "",
        param: UNNAMED_PROFILE_PARAM,
        label: "",
        totalTokens: item.total_tokens,
        isDefault: false,
        isArchived: false,
        isUnnamed: true,
      };
    } else {
      archivedOptions.push({
        key: item.key,
        param: item.key,
        label: item.key,
        totalTokens: item.total_tokens,
        isDefault: false,
        isArchived: true,
        isUnnamed: false,
      });
    }
  }

  archivedOptions.sort((a, b) => b.totalTokens - a.totalTokens || a.label.localeCompare(b.label));
  return unnamedOption
    ? [...configuredOptions, ...archivedOptions, unnamedOption]
    : [...configuredOptions, ...archivedOptions];
}
