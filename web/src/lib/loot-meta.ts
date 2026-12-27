import { t } from "@/i18n";

export function normalizeLootTier(tier?: string): "P0" | "P1" | "P2" | "P3" {
  const norm = (tier ?? "").toUpperCase();
  if (norm === "P0" || norm === "P1" || norm === "P3") {
    return norm;
  }
  return "P2";
}

const LIVENESS_META = new Map<string, { label: () => string; badgeClass: string }>([
  [
    "live",
    {
      label: () => t("Live"),
      badgeClass: "border-emerald-500/40 bg-emerald-500/12 text-emerald-600 dark:text-emerald-300",
    },
  ],
  [
    "limited",
    {
      label: () => t("Quota limited"),
      badgeClass: "border-amber-500/40 bg-amber-500/12 text-amber-600 dark:text-amber-300",
    },
  ],
  [
    "observed",
    {
      label: () => t("Observed usable"),
      badgeClass: "border-sky-500/40 bg-sky-500/12 text-sky-600 dark:text-sky-300",
    },
  ],
  [
    "unverified",
    {
      label: () => t("Unverified"),
      badgeClass: "border-border bg-muted text-muted-foreground",
    },
  ],
  [
    "unreachable",
    {
      label: () => t("Unreachable"),
      badgeClass: "border-zinc-500/40 bg-zinc-500/10 text-zinc-600 dark:text-zinc-300",
    },
  ],
  [
    "exhausted",
    {
      label: () => t("Quota exhausted"),
      badgeClass: "border-orange-500/40 bg-orange-500/10 text-orange-600 dark:text-orange-300",
    },
  ],
  [
    "revoked",
    {
      label: () => t("Revoked / Dead"),
      badgeClass: "border-rose-500/40 bg-rose-500/10 text-rose-600 dark:text-rose-300",
    },
  ],
]);

export function lootLivenessBadge(lv: string) {
  return (
    LIVENESS_META.get(lv.toLowerCase()) ?? {
      label: () => lv || t("Unverified"),
      badgeClass: "border-border bg-muted text-muted-foreground",
    }
  );
}

const ORIGIN_META = new Map<string, { label: () => string; badgeClass: string }>([
  [
    "official",
    {
      label: () => t("Official Key"),
      badgeClass: "border-emerald-500/40 bg-emerald-500/12 text-emerald-600 dark:text-emerald-300",
    },
  ],
  [
    "gateway",
    {
      label: () => t("Self-hosted Gateway"),
      badgeClass: "border-violet-500/40 bg-violet-500/12 text-violet-600 dark:text-violet-300",
    },
  ],
  [
    "agent_platform",
    {
      label: () => t("Agent Platform"),
      badgeClass: "border-fuchsia-500/40 bg-fuchsia-500/12 text-fuchsia-600 dark:text-fuchsia-300",
    },
  ],
  [
    "cloud_iam",
    {
      label: () => t("Cloud IAM"),
      badgeClass: "border-amber-500/40 bg-amber-500/12 text-amber-600 dark:text-amber-300",
    },
  ],
  [
    "infrastructure",
    {
      label: () => t("Infrastructure"),
      badgeClass: "border-sky-500/40 bg-sky-500/12 text-sky-600 dark:text-sky-300",
    },
  ],
  [
    "credential",
    {
      label: () => t("Credential"),
      badgeClass: "border-orange-500/40 bg-orange-500/12 text-orange-600 dark:text-orange-300",
    },
  ],
  [
    "unknown",
    {
      label: () => t("Unclassified"),
      badgeClass: "border-border bg-muted text-muted-foreground",
    },
  ],
]);

export function lootOriginBadge(origin?: string) {
  const norm = (origin ?? "").trim().toLowerCase();
  return (
    ORIGIN_META.get(norm) ?? {
      label: () => norm || t("Unclassified"),
      badgeClass: "border-border bg-muted text-muted-foreground",
    }
  );
}

const QUALIFICATION_META = new Map<string, { label: () => string; badgeClass: string }>([
  [
    "qualified",
    {
      label: () => t("Qualified"),
      badgeClass: "border-emerald-500/40 bg-emerald-500/12 text-emerald-600 dark:text-emerald-300",
    },
  ],
  [
    "sealed",
    {
      label: () => t("Sealed"),
      badgeClass: "border-slate-500/40 bg-slate-500/10 text-slate-600 dark:text-slate-300",
    },
  ],
  [
    "unverified",
    {
      label: () => t("Unverified"),
      badgeClass: "border-border bg-muted text-muted-foreground",
    },
  ],
]);

export function lootQualificationBadge(qualification?: string) {
  const norm = (qualification ?? "").trim().toLowerCase();
  return (
    QUALIFICATION_META.get(norm) ?? {
      label: () => norm || t("Unverified"),
      badgeClass: "border-border bg-muted text-muted-foreground",
    }
  );
}
