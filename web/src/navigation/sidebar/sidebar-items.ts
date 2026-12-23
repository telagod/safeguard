import {
  Activity,
  Ban,
  BellRing,
  Bot,
  Brain,
  Bug,
  ClipboardList,
  FileText,
  FolderOpen,
  FolderSync,
  Globe,
  LayoutDashboard,
  ListChecks,
  type LucideIcon,
  MessageSquare,
  Network,
  Plug,
  Radio,
  ScrollText,
  Send,
  Settings2,
  ShieldAlert,
  Sparkles,
  Target,
  Terminal,
  Wrench,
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

const approvals: NavItem = {
  id: "approvals",
  title: t("Approvals"),
  url: "/system/intercept/approvals",
  icon: ClipboardList,
  aliases: [t("Approval Records"), t("Guardrails")],
};

export const primaryItems: NavItem[] = [
  { id: "dashboard", title: t("Workbench"), url: "/dashboard", icon: LayoutDashboard, aliases: [t("Dashboard")] },
  { id: "tasks", title: t("Tasks"), url: "/function/tasks", icon: Target },
  { id: "findings", title: t("Findings"), url: "/function/findings", icon: Bug },
  { id: "assets", title: t("Assets"), url: "/function/assets", icon: Network },
  approvals,
  { id: "chat", title: t("Assistant"), url: "/chat", icon: MessageSquare, aliases: [t("Chat")] },
];

export const relatedItems: NavItem[] = [
  { id: "workspace", title: t("Workspace"), url: "/function/workspace", icon: FolderOpen, parent: "tasks" },
  { id: "briefings", title: t("Action Briefings"), url: "/function/briefings", icon: FileText, parent: "findings" },
  { id: "sync", title: t("Asset Sync"), url: "/function/sync", icon: FolderSync, parent: "assets" },
  { id: "operations", title: t("Operations"), url: "/function/operations", icon: ListChecks },
];

export const auditItems: NavItem[] = [
  { id: "traffic", title: t("Traffic"), url: "/function/traffic", icon: Activity },
  { id: "browser", title: t("Browser"), url: "/function/browser", icon: Globe },
  { id: "commands", title: t("Tool Execution"), url: "/function/commands", icon: Terminal },
  { id: "llm-records", title: t("LLM Recording"), url: "/function/llm-records", icon: Radio },
  { id: "logs", title: t("Logs"), url: "/system/logs", icon: ScrollText },
  { ...approvals, title: t("Approval Records") },
];

export const settingsItems: NavItem[] = [
  { id: "settings", title: t("System Settings"), url: "/system/settings", icon: Settings2 },
  { id: "llm", title: t("LLM"), url: "/system/llm", icon: Brain },
  { id: "agents", title: t("Agent"), url: "/system/agents", icon: Bot },
  { id: "skills", title: t("Skill"), url: "/system/skills", icon: Sparkles },
  { id: "tools", title: t("Tools"), url: "/system/tools", icon: Wrench },
  { id: "mcp", title: t("MCP"), url: "/system/mcp", icon: Plug },
  { id: "intercept", title: t("Interception Rules"), url: "/system/intercept", icon: ShieldAlert },
  { id: "asset-intercept", title: t("Asset Interception"), url: "/system/intercept/assets", icon: Ban },
  { id: "notify", title: t("Notifications"), url: "/system/notify", icon: BellRing },
  { id: "chat-bridge", title: t("Chat bot"), url: "/system/chat-bridge", icon: Send },
];

export interface NavGroup {
  id: string;
  label: string;
  items: NavItem[];
  aliases?: string[];
  collapsible?: boolean;
  defaultOpen?: boolean;
}

export const auditTitle = t("Audit center");

// Single 6-tier feature hierarchy shared by sidebar, header switcher, and search palette.
// Every one of the 25 destinations lives in exactly one group with no duplicates or hidden pages.
const overviewItems: NavItem[] = [
  { id: "dashboard", title: t("Workbench"), url: "/dashboard", icon: LayoutDashboard, aliases: [t("Dashboard")] },
  { id: "chat", title: t("Assistant"), url: "/chat", icon: MessageSquare, aliases: [t("Chat")] },
  approvals,
];

const engagementItems: NavItem[] = [
  { id: "tasks", title: t("Tasks"), url: "/function/tasks", icon: Target },
  { id: "findings", title: t("Findings"), url: "/function/findings", icon: Bug },
  { id: "briefings", title: t("Action Briefings"), url: "/function/briefings", icon: FileText },
  { id: "assets", title: t("Assets"), url: "/function/assets", icon: Network },
  { id: "sync", title: t("Asset Sync"), url: "/function/sync", icon: FolderSync },
  { id: "workspace", title: t("Workspace"), url: "/function/workspace", icon: FolderOpen },
  { id: "operations", title: t("Operations"), url: "/function/operations", icon: ListChecks },
];

const evidenceItems: NavItem[] = [
  { id: "traffic", title: t("Traffic"), url: "/function/traffic", icon: Activity },
  { id: "browser", title: t("Browser"), url: "/function/browser", icon: Globe },
  { id: "commands", title: t("Tool Execution"), url: "/function/commands", icon: Terminal },
  { id: "llm-records", title: t("LLM Recording"), url: "/function/llm-records", icon: Radio },
];

const aiToolItems: NavItem[] = [
  { id: "llm", title: t("LLM"), url: "/system/llm", icon: Brain },
  { id: "agents", title: t("Agent"), url: "/system/agents", icon: Bot },
  { id: "skills", title: t("Skill"), url: "/system/skills", icon: Sparkles },
  { id: "tools", title: t("Tools"), url: "/system/tools", icon: Wrench },
  { id: "mcp", title: t("MCP"), url: "/system/mcp", icon: Plug },
];

const guardrailItems: NavItem[] = [
  { id: "intercept", title: t("Interception Rules"), url: "/system/intercept", icon: ShieldAlert },
  { id: "asset-intercept", title: t("Asset Interception"), url: "/system/intercept/assets", icon: Ban },
];

const adminItems: NavItem[] = [
  { id: "notify", title: t("Notifications"), url: "/system/notify", icon: BellRing },
  { id: "chat-bridge", title: t("Chat bot"), url: "/system/chat-bridge", icon: Send },
  { id: "logs", title: t("Logs"), url: "/system/logs", icon: ScrollText },
  { id: "settings", title: t("System Settings"), url: "/system/settings", icon: Settings2 },
];

export const navGroups: NavGroup[] = [
  { id: "overview", label: t("Overview"), items: overviewItems },
  { id: "engagements", label: t("Engagements"), items: engagementItems },
  {
    id: "evidence",
    label: t("Evidence"),
    items: evidenceItems,
    aliases: [auditTitle],
    collapsible: true,
    defaultOpen: true,
  },
  {
    id: "ai-tools",
    label: t("AI & Tools"),
    items: aiToolItems,
    aliases: [t("System Settings")],
    collapsible: true,
    defaultOpen: false,
  },
  {
    id: "guardrails",
    label: t("Guardrails"),
    items: guardrailItems,
    aliases: [t("System Settings")],
    collapsible: true,
    defaultOpen: false,
  },
  {
    id: "admin",
    label: t("Administration"),
    items: adminItems,
    aliases: [t("System Settings"), auditTitle],
    collapsible: true,
    defaultOpen: false,
  },
];

// Search, deep-link highlighting and sidebar menus share the same destinations.
// Approvals has two entry points, but only one keyboard result.
export const sidebarItems = [
  ...primaryItems,
  ...relatedItems,
  ...auditItems.filter((item) => item.id !== "approvals"),
  ...settingsItems,
];
