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
