import {
  Bot,
  Brain,
  Coins,
  FolderKanban,
  Gauge,
  KeyRound,
  LibraryBig,
  type LucideIcon,
  MessageSquare,
  Network,
  Server,
  Settings2,
  ShieldAlert,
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
    { id: "overview", title: t("作战态势"), url: "/", icon: Bot, keywords: [t("Home"), t("Dashboard"), "态势"] },
    { id: "chat", title: t("Chat"), url: "/chat", icon: MessageSquare, keywords: [t("Bots"), t("Agent Chat")] },
    { id: "findings", title: t("Findings"), url: "/findings", icon: ShieldAlert, keywords: ["漏洞", "发现", "战果"] },
    { id: "assets", title: "资产库", url: "/assets", icon: Server, keywords: ["Assets", "域名", "IP"] },
    {
      id: "credentials",
      title: t("Credentials"),
      url: "/credentials",
      icon: KeyRound,
      keywords: ["Key", "Token", "密钥", "凭据"],
    },
    { id: "traffic", title: "流量库", url: "/traffic", icon: Network, keywords: ["Traffic", "HTTP", "抓包"] },
    {
      id: "runs",
      title: t("Runs"),
      url: "/runs",
      icon: FolderKanban,
      keywords: [t("Tasks"), t("Run history"), "任务运行"],
    },
  ],
};

export const resourcesGroup: NavGroup = {
  id: "resources",
  label: t("Resources"),
  items: [
    { id: "skills", title: "Skills", url: "/skills", icon: LibraryBig, keywords: ["技能", "playbooks"] },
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

// Mobile bottom bar: 态势 · 对话 · 发现 · 运行 + 更多 (no manual new-task button).
export const mobilePrimaryItems: NavItem[] = [
  workspaceGroup.items[0],
  workspaceGroup.items[1],
  workspaceGroup.items[2],
  workspaceGroup.items[6],
];

export const commandNavItems: (NavItem & { group: string })[] = navGroups.flatMap((g) =>
  g.items.map((item) => ({ ...item, group: g.label })),
);

export const sectionLabels: Record<string, string> = {
  "/": t("作战态势"),
  "/chat": t("Chat"),
  "/findings": t("Findings"),
  "/assets": "资产库",
  "/credentials": t("Credentials"),
  "/traffic": "流量库",
  "/runs": t("Runs"),
  "/runs/detail": t("Run details"),
  "/skills": "Skills",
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
  storage: t("Storage & cleanup"),
  intel: t("External intelligence"),
  automation: t("Automation & scaling"),
  severity: t("评级与分类标准"),
  notifications: t("Notifications"),
  account: t("Account"),
};
