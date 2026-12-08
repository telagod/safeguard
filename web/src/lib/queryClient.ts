import { QueryClient } from "@tanstack/react-query";

/** Shared TanStack Query client for the console UI. */
export const queryClient = new QueryClient({
  defaultOptions: {
    queries: {
      staleTime: 10_000,
      gcTime: 5 * 60_000,
      retry: 1,
      refetchOnWindowFocus: false,
    },
  },
});

/** Centralized cache keys across all console pages and modals. */
export const qk = {
  // Global & Dashboard
  summaryRoot: ["dashboard"] as const,
  summary: (slim: boolean) =>
    ["dashboard", "summary", slim ? "slim" : "full"] as const,
  dashboardAnalytics: ["dashboard", "analytics"] as const,
  approvals: ["guard", "approvals"] as const,

  // Tasks & Conversations (Command Center + Global Drawers)
  tasks: ["tasks"] as const,
  globalConversations: ["conversations", "global"] as const,
  collections: ["collections"] as const,
  taskOverview: (tid: number | null) => ["task", tid, "overview"] as const,
  taskActivity: (tid: number | null) => ["task", tid, "activity"] as const,
  taskLoot: (tid: number | null) => ["task", tid, "loot"] as const,
  taskConversation: (tid: number | null) =>
    ["task", tid, "conversation"] as const,
  convMessages: (cid: number | null) =>
    ["conversation", cid, "messages"] as const,
  convFindings: (idsKey: string) =>
    ["conversation", "findings", idsKey] as const,

  // Assets
  assetsRoot: ["assets"] as const,
  assets: (paramsKey: string) => ["assets", "list", paramsKey] as const,
  assetsMeta: ["assets", "meta"] as const,
  highPriorityAssets: (onlyUnprocessed: boolean) =>
    ["assets", "high-priority", onlyUnprocessed] as const,

  // Reports & Findings
  findings: ["findings"] as const,
  findingDetail: (id: number | null) => ["finding", id] as const,
  findingRetests: (id: number | null) => ["finding", id, "retests"] as const,
  funnelStats: ["funnel", "stats"] as const,
  reportsRoot: ["reports"] as const,
  reports: (status: string, risk: string) => ["reports", status, risk] as const,

  // Agents & Settings
  agentsHub: ["agents", "hub"] as const,
  settingsCore: ["settings", "core"] as const,
};
