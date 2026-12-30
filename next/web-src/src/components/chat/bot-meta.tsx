"use client";

import { BotIcon, BugIcon, CrownIcon, FileTextIcon, GlobeIcon, type LucideIcon, RadarIcon } from "lucide-react";

import { t } from "@/i18n";

export function botRoleIcon(roleTemplate: string): LucideIcon {
  switch (roleTemplate) {
    case "chief":
      return CrownIcon;
    case "recon":
      return RadarIcon;
    case "vuln":
      return BugIcon;
    case "intel":
      return GlobeIcon;
    case "report":
      return FileTextIcon;
    default:
      return BotIcon;
  }
}

export function botRoleBadgeClass(roleTemplate: string): string {
  switch (roleTemplate) {
    case "chief":
      return "border-primary/30 bg-primary/10 text-primary";
    case "recon":
      return "border-cyan-500/30 bg-cyan-500/10 text-cyan-700 dark:text-cyan-300";
    case "vuln":
      return "border-violet-500/30 bg-violet-500/10 text-violet-700 dark:text-violet-300";
    case "intel":
      return "border-amber-500/30 bg-amber-500/10 text-amber-700 dark:text-amber-300";
    case "report":
      return "border-emerald-500/30 bg-emerald-500/10 text-emerald-700 dark:text-emerald-300";
    default:
      return "border-border bg-muted text-muted-foreground";
  }
}

export function botRoleIconColorClass(roleTemplate: string): string {
  switch (roleTemplate) {
    case "chief":
      return "text-primary";
    case "recon":
      return "text-cyan-600 dark:text-cyan-400";
    case "vuln":
      return "text-violet-600 dark:text-violet-400";
    case "intel":
      return "text-amber-600 dark:text-amber-400";
    case "report":
      return "text-emerald-600 dark:text-emerald-400";
    default:
      return "text-muted-foreground";
  }
}

export function botRoleLabel(roleTemplate: string): string {
  switch (roleTemplate) {
    case "chief":
      return t("Chief");
    case "recon":
      return t("Recon");
    case "vuln":
      return t("Vuln");
    case "intel":
      return t("Intel");
    case "report":
      return t("Report");
    default:
      return t("Custom");
  }
}

export function botAvatarEmoji(roleTemplate: string): string {
  switch (roleTemplate) {
    case "chief":
      return "🦉";
    case "recon":
      return "🦊";
    case "vuln":
      return "🐝";
    case "intel":
      return "🐙";
    case "report":
      return "🐨";
    default:
      return "🐱";
  }
}

export function botAvatarClass(roleTemplate: string): string {
  switch (roleTemplate) {
    case "chief":
      return "bg-gradient-to-br from-amber-500/20 via-orange-400/15 to-rose-400/20";
    case "recon":
      return "bg-gradient-to-br from-sky-400/20 via-cyan-400/15 to-emerald-400/20";
    case "vuln":
      return "bg-gradient-to-br from-violet-500/20 via-purple-400/15 to-fuchsia-400/20";
    case "intel":
      return "bg-gradient-to-br from-amber-400/20 via-yellow-400/15 to-lime-400/20";
    case "report":
      return "bg-gradient-to-br from-emerald-400/20 via-teal-400/15 to-cyan-400/20";
    default:
      return "bg-gradient-to-br from-pink-400/20 via-rose-400/15 to-orange-400/20";
  }
}

export function botModelLabel(modelProfileId: number, profiles: { id: number; model: string; name: string }[]): string {
  const p = profiles.find((x) => x.id === modelProfileId);
  if (p) return p.model || p.name;
  return t("Auto");
}
