import {
  Activity,
  BellRing,
  Brain,
  Gauge,
  LayoutDashboard,
  ListChecks,
  type LucideIcon,
  Settings2,
  Target,
} from "lucide-react";

import { t } from "@/i18n";

export interface NavItem {
  id: string;
  title: string;
  url: string;
  icon: LucideIcon;
  aliases?: string[];
  parent?: string;
}

export const primaryItems: NavItem[] = [
  { id: "home", title: t("Run"), url: "/", icon: LayoutDashboard, aliases: [t("Home")] },
  { id: "runs", title: t("Runs"), url: "/runs", icon: Target, aliases: [t("Tasks")] },
  { id: "models", title: t("Models"), url: "/models", icon: Brain, aliases: [t("LLM")] },
  { id: "usage", title: t("Usage"), url: "/usage", icon: Activity, aliases: [t("LLM Usage")] },
  { id: "settings", title: t("Settings"), url: "/settings", icon: Settings2, aliases: [t("System Settings")] },
  { id: "system", title: t("System"), url: "/system", icon: Gauge, aliases: [t("System Monitor")] },
];

export const notifyItem: NavItem = {
  id: "notifications",
  title: t("Notifications"),
  url: "/notify",
  icon: BellRing,
};

export const sidebarItems: NavItem[] = [...primaryItems, notifyItem];

// Mobile bottom bar shows the four most-used destinations; "More" opens the full sidebar sheet.
export const mobilePrimaryItems: NavItem[] = primaryItems.filter((item) =>
  ["home", "runs", "models", "settings"].includes(item.id),
);

export const searchItems: NavItem[] = [
  ...sidebarItems,
  { id: "queue", title: t("Queue"), url: "/system?tab=queue", icon: ListChecks },
];
