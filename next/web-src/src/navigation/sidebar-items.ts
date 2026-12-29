import {
  Activity,
  Brain,
  Coins,
  Gauge,
  type LucideIcon,
  MessageSquare,
  Settings2,
  ShieldCheck,
  SquareTerminal,
} from "lucide-react";

import { t } from "@/i18n";

export interface NavItem {
  id: string;
  title: string;
  url: string;
  icon: LucideIcon;
  keywords?: string[];
}

export interface NavGroup {
  id: string;
  label: string;
  items: NavItem[];
}

export const workspaceGroup: NavGroup = {
  id: "workspace",
  label: t("Workspace"),
  items: [
    { id: "overview", title: t("Overview"), url: "/", icon: SquareTerminal, keywords: [t("Home"), t("Dashboard")] },
    { id: "chat", title: t("Chat"), url: "/chat", icon: MessageSquare, keywords: [t("Bots"), t("Agent Chat")] },
    { id: "runs", title: t("Runs"), url: "/runs", icon: Activity, keywords: [t("Tasks"), t("Run history")] },
  ],
};

export const resourcesGroup: NavGroup = {
  id: "resources",
  label: t("Resources"),
  items: [
    { id: "models", title: t("Models"), url: "/models", icon: Brain, keywords: [t("LLM"), t("Model channels")] },
    { id: "usage", title: t("Usage"), url: "/usage", icon: Coins, keywords: [t("LLM Usage"), t("Tokens")] },
  ],
};

export const systemGroup: NavGroup = {
  id: "system-group",
  label: t("System management"),
  items: [
    { id: "system", title: t("System"), url: "/system", icon: Gauge, keywords: [t("System Monitor"), t("Queue")] },
    { id: "settings", title: t("Settings"), url: "/settings", icon: Settings2, keywords: [t("System Settings")] },
  ],
};

export const navGroups: NavGroup[] = [workspaceGroup, resourcesGroup, systemGroup];

export const sidebarItems: NavItem[] = navGroups.flatMap((g) => g.items);

// Mobile bottom bar: daily work destinations first; Settings, Models, Usage live under "More".
export const mobilePrimaryItems: NavItem[] = workspaceGroup.items.filter((item) =>
  ["overview", "chat", "runs"].includes(item.id),
);
mobilePrimaryItems.push(systemGroup.items[0]);

export const commandNavItems: (NavItem & { group: string })[] = navGroups.flatMap((g) =>
  g.items.map((item) => ({ ...item, group: g.label })),
);

// Sub-page labels used for breadcrumbs (longest url/query match wins).
export const sectionLabels: Record<string, string> = {
  "/": t("Overview"),
  "/chat": t("Chat"),
  "/runs": t("Runs"),
  "/runs/detail": t("Run details"),
  "/models": t("Models"),
  "/usage": t("Usage"),
  "/system": t("System"),
  "/settings": t("Settings"),
};

export const SETTINGS_TAB_LABELS: Record<string, string> = {
  overview: t("Overview"),
  agents: t("Bots & Scheduling"),
  network: t("Network & egress"),
  traffic: t("Traffic & forensics"),
  intel: t("External intelligence"),
  automation: t("Automation & scaling"),
  notifications: t("Notifications"),
  account: t("Account"),
};

export const QUICK_ACTION_ICONS = {
  approvals: ShieldCheck,
};
