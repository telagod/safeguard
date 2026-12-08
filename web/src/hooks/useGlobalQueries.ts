import { useQuery } from "@tanstack/react-query";
import { api } from "../lib/api";
import { fetchHighPriorityAssets, ScoredAsset } from "../lib/priority";
import { qk, queryClient } from "../lib/queryClient";
import {
  DailyTokenStat,
  DashboardSummary,
  ModelTokenStat,
} from "../types";

export interface PendingGuardApproval {
  id: number;
  task_id?: number | null;
  agent_name: string;
  tool_name: string;
  tool_input: unknown;
  status: string;
  reason: string;
  created_at: number;
}

export interface ToolStatRow {
  tool: string;
  total_calls: number;
  error_calls: number;
}

export interface DashboardAnalyticsData {
  dailyTokens: DailyTokenStat[];
  modelStats: ModelTokenStat[];
  toolStats: ToolStatRow[];
}

/** Fetch global dashboard summary (slim outside dashboard, full on dashboard). */
export function useDashboardSummaryQuery(enabled: boolean, full: boolean) {
  return useQuery<DashboardSummary>({
    queryKey: qk.summary(full ? false : true),
    enabled,
    staleTime: 15_000,
    placeholderData: (prev) => prev,
    queryFn: ({ signal }) =>
      api.get<DashboardSummary>(
        full ? "/dashboard/summary" : "/dashboard/summary?slim=1",
        signal
      ),
    refetchInterval: () =>
      typeof document !== "undefined" && document.visibilityState === "visible"
        ? 25_000
        : false,
  });
}

/** Fetch pending Guard human-in-the-loop approvals queue. */
export function usePendingApprovalsQuery(enabled: boolean) {
  return useQuery({
    queryKey: qk.approvals,
    enabled,
    staleTime: 10_000,
    queryFn: async ({ signal }) => {
      const res = await api.get<{ items: PendingGuardApproval[] }>(
        "/guard/approvals?status=pending&limit=50",
        signal
      );
      return res.items || [];
    },
    refetchInterval: () =>
      typeof document !== "undefined" && document.visibilityState === "visible"
        ? 25_000
        : false,
  });
}

/** Shared cached query for high-priority assets (CommandCenter + Dashboard + Palette). */
export function useHighPriorityAssetsQuery(
  enabled: boolean,
  onlyUnprocessed = true
) {
  return useQuery<ScoredAsset[]>({
    queryKey: qk.highPriorityAssets(onlyUnprocessed),
    enabled,
    staleTime: 30_000,
    queryFn: ({ signal }) =>
      fetchHighPriorityAssets({
        onlyUnprocessed,
        perCategoryLimit: 25,
        signal,
      }),
  });
}

/** Fetch 14-day daily token series, model breakdown, and tool telemetry for Dashboard. */
export function useDashboardAnalyticsQuery(enabled: boolean) {
  return useQuery<DashboardAnalyticsData>({
    queryKey: qk.dashboardAnalytics,
    enabled,
    staleTime: 30_000,
    queryFn: async ({ signal }) => {
      const [dailyRes, modelRes, toolRes] = await Promise.allSettled([
        api.get<{ items: DailyTokenStat[] }>("/tokens/daily?days=14", signal),
        api.get<{ items: ModelTokenStat[] }>("/tokens/by-model", signal),
        api.get<{ items: ToolStatRow[] }>("/commands/stats", signal),
      ]);
      return {
        dailyTokens:
          dailyRes.status === "fulfilled"
            ? [...(dailyRes.value.items || [])].reverse()
            : [],
        modelStats:
          modelRes.status === "fulfilled" ? modelRes.value.items || [] : [],
        toolStats:
          toolRes.status === "fulfilled" ? toolRes.value.items || [] : [],
      };
    },
  });
}

/** Invalidate global overview, task, and findings caches without page reload. */
export function invalidateAllGlobalQueries() {
  void queryClient.invalidateQueries({ queryKey: qk.summaryRoot });
  void queryClient.invalidateQueries({ queryKey: qk.approvals });
  void queryClient.invalidateQueries({ queryKey: qk.tasks });
  void queryClient.invalidateQueries({ queryKey: qk.globalConversations });
  void queryClient.invalidateQueries({ queryKey: qk.assetsRoot });
  void queryClient.invalidateQueries({ queryKey: qk.findings });
  void queryClient.invalidateQueries({ queryKey: qk.funnelStats });
  void queryClient.invalidateQueries({ queryKey: qk.reportsRoot });
  void queryClient.invalidateQueries({ queryKey: qk.agentsHub });
  void queryClient.invalidateQueries({ queryKey: qk.settingsCore });
}
