"use client";

import { Badge } from "@/components/ui/badge";
import { t } from "@/i18n";
import type { FindingsPolicy, LootDisposition } from "@/lib/types";
import { cn } from "@/lib/utils";

export const SEVERITIES = ["critical", "high", "medium", "low", "info"] as const;
export type Severity = (typeof SEVERITIES)[number];

export const VERDICTS = ["verified", "unverified", "sealed", "rejected", "low_value", "out_of_scope"] as const;

export const DISPOSITIONS: LootDisposition[] = [
  "open",
  "confirmed",
  "reported",
  "accepted",
  "fixed",
  "ignored",
  "duplicate",
  "rejected",
  "sealed",
];

export function severityLabel(sev: string, policy?: FindingsPolicy | null): string {
  const fromPolicy = policy?.levels.find((l) => l.key === sev)?.label;
  if (fromPolicy) return fromPolicy;
  switch (sev) {
    case "critical":
      return t("Critical");
    case "high":
      return t("High");
    case "medium":
      return t("Medium");
    case "low":
      return t("Low");
    default:
      return t("Info");
  }
}

export const severityBadgeClass: Record<string, string> = {
  critical: "border-red-600/40 bg-red-600/15 text-red-700 dark:border-red-500/50 dark:bg-red-500/20 dark:text-red-300",
  high: "border-orange-500/40 bg-orange-500/12 text-orange-700 dark:bg-orange-500/20 dark:text-orange-300",
  medium: "border-amber-500/40 bg-amber-500/12 text-amber-700 dark:bg-amber-500/20 dark:text-amber-300",
  low: "border-sky-500/40 bg-sky-500/12 text-sky-700 dark:bg-sky-500/20 dark:text-sky-300",
  info: "border-slate-400/40 bg-slate-500/10 text-slate-600 dark:text-slate-300",
};

export function SeverityBadge({
  severity,
  policy,
  className,
}: {
  severity: string;
  policy?: FindingsPolicy | null;
  className?: string;
}) {
  const key = severity in severityBadgeClass ? severity : "medium";
  return (
    <Badge variant="outline" className={cn("shrink-0 gap-1 font-semibold", severityBadgeClass[key], className)}>
      <span
        className={cn(
          "size-1.5 rounded-full",
          {
            critical: "bg-red-600",
            high: "bg-orange-500",
            medium: "bg-amber-500",
            low: "bg-sky-500",
            info: "bg-slate-400",
          }[key],
        )}
      />
      {severityLabel(key, policy)}
    </Badge>
  );
}

export function categoryLabel(key: string | undefined, kind: string, policy?: FindingsPolicy | null): string {
  if (key && policy) {
    const found = policy.categories.find((c) => c.key === key);
    if (found) return found.label;
  }
  if (kind === "credential") return t("凭据/密钥泄露");
  return key && key.trim() !== "" ? key : kind;
}

export const verdictLabelMap: Record<string, () => string> = {
  verified: () => t("已验证"),
  unverified: () => t("待验证"),
  sealed: () => t("已封存"),
  rejected: () => t("已排除"),
  low_value: () => t("低价值"),
  out_of_scope: () => t("超出范围"),
};

export function verdictLabel(v: string): string {
  const fn = verdictLabelMap[v];
  return fn ? fn() : v;
}

export function dispositionLabel(d: string): string {
  switch (d || "open") {
    case "open":
      return t("Open (disposition)");
    case "confirmed":
      return t("Confirmed");
    case "reported":
      return t("Reported");
    case "accepted":
      return t("Accepted");
    case "fixed":
      return t("Fixed");
    case "ignored":
      return t("Ignored");
    case "duplicate":
      return t("Duplicate");
    case "rejected":
      return t("Rejected");
    case "sealed":
      return t("Sealed");
    default:
      return d;
  }
}

export const dispositionBadgeClass: Record<string, string> = {
  open: "text-muted-foreground",
  confirmed: "border-emerald-500/35 bg-emerald-500/10 text-emerald-700 dark:text-emerald-300",
  reported: "border-sky-500/35 bg-sky-500/10 text-sky-700 dark:text-sky-300",
  accepted: "border-amber-500/35 bg-amber-500/10 text-amber-700 dark:text-amber-300",
  fixed: "border-indigo-500/35 bg-indigo-500/10 text-indigo-700 dark:text-indigo-300",
  ignored: "border-slate-400/40 bg-slate-500/10 text-slate-600 dark:text-slate-300",
  duplicate: "border-slate-400/40 bg-slate-500/10 text-slate-600 dark:text-slate-300",
  rejected: "border-rose-500/30 bg-rose-500/10 text-rose-700 dark:text-rose-300",
  sealed: "border-violet-500/30 bg-violet-500/10 text-violet-700 dark:text-violet-300",
};
