import { useQuery } from "@tanstack/react-query";
import { api } from "../../lib/api";
import { qk } from "../../lib/queryClient";
import { Finding, FindingRetest, FunnelStats, Task } from "../../types";
import { ReportsResp } from "./reportsMeta";

/** Fetch all brief findings list for the inbox workbench. */
export function useFindingsListQuery() {
  return useQuery<Finding[]>({
    queryKey: qk.findings,
    staleTime: 15_000,
    queryFn: async ({ signal }) => {
      const res = await api.get<{ items: Finding[] }>(
        "/findings?brief=1&limit=5000",
        signal
      );
      return res.items || [];
    },
  });
}

/** Fetch tasks catalog for finding source filtering & task group headers. */
export function useFindingTasksQuery() {
  return useQuery<Task[]>({
    queryKey: qk.tasks,
    staleTime: 30_000,
    queryFn: async ({ signal }) => {
      const res = await api.get<{ items: Task[] }>("/tasks?limit=100", signal);
      return res.items || [];
    },
  });
}

/** Fetch verification funnel telemetry counts. */
export function useFunnelStatsQuery() {
  return useQuery<FunnelStats | null>({
    queryKey: qk.funnelStats,
    staleTime: 15_000,
    queryFn: async ({ signal }) => {
      try {
        return await api.get<FunnelStats>("/funnel/stats", signal);
      } catch {
        return null;
      }
    },
  });
}

/** Fetch full finding detail including full evidence and markdown report. */
export function useFindingDetailQuery(id: number | null) {
  return useQuery<Finding | null>({
    queryKey: qk.findingDetail(id),
    enabled: id !== null,
    staleTime: 20_000,
    queryFn: async ({ signal }) => {
      try {
        return await api.get<Finding>(`/findings/${id}`, signal);
      } catch {
        return null;
      }
    },
  });
}

/** Fetch retest audit trail for a selected finding. */
export function useFindingRetestsQuery(id: number | null) {
  return useQuery<FindingRetest[]>({
    queryKey: qk.findingRetests(id),
    enabled: id !== null,
    staleTime: 15_000,
    queryFn: async ({ signal }) => {
      try {
        const res = await api.get<{ items: FindingRetest[] }>(
          `/findings/${id}/retests`,
          signal
        );
        return res.items || [];
      } catch {
        return [];
      }
    },
  });
}

/** Fetch plain-language loot reports filtered by status & risk. */
export function usePlainReportsQuery(status: string, risk: string) {
  return useQuery<ReportsResp>({
    queryKey: qk.reports(status, risk),
    staleTime: 15_000,
    queryFn: async ({ signal }) => {
      const qs = new URLSearchParams({ limit: "100" });
      if (status !== "all") qs.set("status", status);
      if (risk !== "all") qs.set("risk_level", risk);
      return api.get<ReportsResp>(`/reports?${qs.toString()}`, signal);
    },
  });
}
