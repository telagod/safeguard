import { ActionReport } from "../../types";

export type ReportsTab = "findings" | "plain";
export type LivenessBucket = "active" | "live" | "review" | "dead" | "all";

export interface ReportsResp {
  items: ActionReport[];
  counts: {
    total: number;
    unread: number;
    read: number;
    archived: number;
  };
}

export const LIVENESS_BADGE: Record<string, { label: string; cls: string }> = {
  live: {
    label: "LIVE 活体",
    cls: "bg-emerald-500/12 text-emerald-700 dark:text-emerald-300 border-emerald-500/35",
  },
  limited: {
    label: "LIMITED 配额受限",
    cls: "bg-amber-500/12 text-amber-700 dark:text-amber-300 border-amber-500/35",
  },
  exhausted: {
    label: "EXHAUSTED 无额",
    cls: "bg-amber-500/12 text-amber-700 dark:text-amber-300 border-amber-500/30",
  },
  revoked: {
    label: "REVOKED 已吊销",
    cls: "bg-subtle text-ink-muted border-hairline",
  },
  unreachable: {
    label: "UNREACHABLE 不可达",
    cls: "bg-subtle text-ink-muted border-hairline",
  },
  unverified: {
    label: "待验证",
    cls: "bg-sky-500/10 text-sky-700 dark:text-sky-300 border-sky-500/25",
  },
};

export const LOOT_STATUS_META: Record<string, { label: string; cls: string }> = {
  retest_verified: {
    label: "已复测可用",
    cls: "bg-emerald-500/12 text-emerald-700 dark:text-emerald-300 border-emerald-500/35",
  },
  limited_usable: {
    label: "可用 · 配额受限",
    cls: "bg-amber-500/12 text-amber-700 dark:text-amber-300 border-amber-500/35",
  },
  observed_usable: {
    label: "实测可用",
    cls: "bg-sky-500/12 text-sky-700 dark:text-sky-300 border-sky-500/35",
  },
  invalid: {
    label: "已失效",
    cls: "bg-rose-500/12 text-rose-700 dark:text-rose-300 border-rose-500/35",
  },
  unverified: {
    label: "待复测",
    cls: "bg-subtle text-ink-secondary border-hairline",
  },
};

export const VERDICT_META: Record<string, { label: string; cls: string }> = {
  reproducible: {
    label: "复测可用",
    cls: "bg-emerald-500/12 text-emerald-700 dark:text-emerald-300 border-emerald-500/35",
  },
  fixed: {
    label: "已修复",
    cls: "bg-subtle text-ink-secondary border-hairline",
  },
  inconclusive: {
    label: "待确认",
    cls: "bg-amber-500/12 text-amber-700 dark:text-amber-300 border-amber-500/35",
  },
};

export const REPORT_STATUS_META: Record<string, { label: string; cls: string }> = {
  unread: {
    label: "未读",
    cls: "bg-inverse text-ink-inverse border-transparent",
  },
  read: {
    label: "已读",
    cls: "bg-subtle text-ink-secondary border-hairline",
  },
  archived: {
    label: "已归档",
    cls: "bg-subtle text-ink-muted border-hairline",
  },
};

export function hasRetestEvidence(ev: unknown): boolean {
  if (ev === undefined || ev === null) return false;
  if (typeof ev === "string") return ev.trim().length > 0;
  if (typeof ev === "object")
    return Object.keys(ev as Record<string, unknown>).length > 0;
  return true;
}

export function parseHowToSegments(
  text: string
): Array<{ kind: "text" | "code"; value: string; lang?: string }> {
  if (!text) return [];
  const parts: Array<{ kind: "text" | "code"; value: string; lang?: string }> =
    [];
  const regex = /```([a-zA-Z0-9_-]*)\n([\s\S]*?)```/g;
  let lastIndex = 0;
  let m: RegExpExecArray | null;
  while ((m = regex.exec(text)) !== null) {
    if (m.index > lastIndex) {
      const pre = text.slice(lastIndex, m.index).trim();
      if (pre) parts.push({ kind: "text", value: pre });
    }
    const code = m[2].trim();
    if (code) {
      parts.push({ kind: "code", value: code, lang: m[1] || undefined });
    }
    lastIndex = regex.lastIndex;
  }
  if (lastIndex < text.length) {
    const rest = text.slice(lastIndex).trim();
    if (rest) parts.push({ kind: "text", value: rest });
  }
  return parts;
}
