"use client";

import * as React from "react";

import { Badge } from "@/components/ui/badge";
import { t } from "@/i18n";
import type { FindingsPolicy } from "@/lib/types";
import { cn } from "@/lib/utils";

export const SEVERITIES = ["critical", "high", "medium", "low", "info"] as const;
export type Severity = (typeof SEVERITIES)[number];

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
  return key || kind;
}

export const verdictLabelMap: Record<string, () => string> = {
  verified: () => t("已验证"),
  unverified: () => t("待验证"),
  sealed: () => t("已封存"),
  rejected: () => t("已排除"),
  low_value: () => t("低价值"),
  out_of_scope: () => t("超出范围"),
};
