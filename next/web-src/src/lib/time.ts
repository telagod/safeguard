import { t } from "@/i18n";
import { formatShortDateTime } from "@/lib/format";

/** Relative time label for recent timestamps; falls back to short date-time beyond 7 days. */
export function formatRelativeTime(iso: string | null | undefined, empty = "—"): string {
  if (!iso) return empty;
  const ts = Date.parse(iso);
  if (!Number.isFinite(ts)) return empty;
  const diffSec = Math.floor((Date.now() - ts) / 1000);
  if (diffSec < 45) return t("just now");
  const diffMin = Math.floor(diffSec / 60);
  if (diffMin < 60) return t("{count}m ago", { count: diffMin });
  const diffHour = Math.floor(diffMin / 60);
  if (diffHour < 24) return t("{count}h ago", { count: diffHour });
  const diffDay = Math.floor(diffHour / 24);
  if (diffDay < 7) return t("{count}d ago", { count: diffDay });
  return formatShortDateTime(iso, { seconds: false, empty });
}

/** Format remaining cooldown seconds concisely: 45s, 4m 12s, 1h 05m. */
export function formatCooldown(secs: number): string {
  const s = Math.max(0, Math.round(secs));
  if (s < 60) return `${s}s`;
  const m = Math.floor(s / 60);
  const remS = s % 60;
  if (m < 60) return remS > 0 ? `${m}m ${remS}s` : `${m}m`;
  const h = Math.floor(m / 60);
  const remM = m % 60;
  return remM > 0 ? `${h}h ${String(remM).padStart(2, "0")}m` : `${h}h`;
}

/** Parse comma- or newline-separated tokens into a deduplicated string array. */
export function parseListInput(raw: string): string[] {
  const seen = new Set<string>();
  const out: string[] = [];
  for (const part of raw.split(/[\n,]+/)) {
    const trimmed = part.trim();
    if (!trimmed || seen.has(trimmed)) continue;
    seen.add(trimmed);
    out.push(trimmed);
  }
  return out;
}
