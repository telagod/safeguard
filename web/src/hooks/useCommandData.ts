import { useMutation, useQuery } from "@tanstack/react-query";
import { useEffect, useRef } from "react";
import { toast } from "sonner";
import { LiveFindingMilestone, MissionFeedTab } from "../components/MissionTimeline";
import { CollectionItem } from "../components/TaskControlModals";
import { api, subscribeEvents } from "../lib/api";
import { sanitizeToastMessage } from "../lib/errorFormat";
import { qk, queryClient } from "../lib/queryClient";
import { LiveTaskTicker, useCommandStore } from "../stores/commandStore";
import {
  ActionReport,
  ActiveConversationRun,
  Conversation,
  ConversationMessage,
  ExplorationNodeItem,
  Finding,
  LiveConvStep,
  Task,
  TaskActivityItem,
  TaskGraphOverview,
} from "../types";

export const SEVERITY_ORDER: Record<string, number> = {
  critical: 5,
  high: 4,
  medium: 3,
  low: 2,
  info: 1,
};

export interface TaskLootPayload {
  findings: Finding[];
  reports: ActionReport[];
}

/** Merge incoming activity events into an ordered, deduplicated ring buffer. */
export function mergeActivityLists(
  incoming: TaskActivityItem[],
  prev: TaskActivityItem[],
  cap = 400
): TaskActivityItem[] {
  const seenIds = new Set<number>();
  const seenFallbacks = new Set<string>();
  const merged: TaskActivityItem[] = [];

  const pushUnique = (item: TaskActivityItem) => {
    if (typeof item.id === "number") {
      if (seenIds.has(item.id)) return;
      seenIds.add(item.id);
      merged.push(item);
    } else {
      const fb = `${item.created_at}|${item.worker}|${item.kind}|${item.summary}`;
      if (seenFallbacks.has(fb)) return;
      seenFallbacks.add(fb);
      merged.push(item);
    }
  };

  for (const item of incoming) pushUnique(item);
  for (const item of prev) {
    if (typeof item.id === "number") {
      pushUnique(item);
    } else {
      const hasPersistedMatch = incoming.some(
        (inc) =>
          typeof inc.id === "number" &&
          inc.worker === item.worker &&
          inc.kind === item.kind &&
          inc.summary === item.summary &&
          Math.abs((inc.created_at || 0) - (item.created_at || 0)) <= 4
      );
      if (!hasPersistedMatch) pushUnique(item);
    }
  }

  merged.sort((a, b) => {
    const ta = Number(a.created_at || 0);
    const tb = Number(b.created_at || 0);
    if (ta !== tb) return tb - ta;
    return (b.id ?? 0) - (a.id ?? 0);
  });
  return merged.slice(0, cap);
}

/** Fetch all tasks ordered by backend recent work time. */
export function useTasksQuery() {
  return useQuery({
    queryKey: qk.tasks,
    queryFn: async ({ signal }) => {
      const res = await api.get<{ items: Task[] }>("/tasks", signal);
      return res.items || [];
    },
  });
}

/** Fetch global conversations ordered by updated_at desc. */
export function useGlobalConversationsQuery() {
  return useQuery({
    queryKey: qk.globalConversations,
    queryFn: async ({ signal }) => {
      const res = await api.get<{ items: Conversation[] }>(
        "/conversations?global_only=true",
        signal
      );
      return res.items || [];
    },
  });
}

/** Fetch messages for an active conversation with TanStack Query caching across page switches. */
export function useConvMessagesQuery(convId: number | null) {
  return useQuery({
    queryKey: qk.convMessages(convId),
    enabled: convId !== null,
    staleTime: 15_000,
    queryFn: async ({ signal }) => {
      const res = await api.get<{
        items: ConversationMessage[];
        active_run?: ActiveConversationRun | null;
      }>(`/conversations/${convId}/messages`, signal);
      if (convId !== null) {
        useCommandStore.getState().hydrateConvRun(convId, res.active_run ?? null);
        if (useCommandStore.getState().sendingByConv[convId]?.pendingPost) {
          const cached = queryClient.getQueryData<ConversationMessage[]>(
            qk.convMessages(convId)
          );
          if (cached && cached.length > (res.items?.length ?? 0)) {
            return cached;
          }
        }
      }
      return res.items || [];
    },
  });
}

/** Fetch finding metadata bound to a finding-scoped conversation. */
export function useBoundFindingsQuery(findingIds: number[]) {
  const cleanIds = findingIds.filter((n) => n > 0);
  const idsKey = cleanIds.join(",");
  return useQuery({
    queryKey: qk.convFindings(idsKey),
    enabled: cleanIds.length > 0,
    staleTime: 30_000,
    queryFn: async ({ signal }) => {
      const res = await api.get<{ items: Finding[] }>(
        `/findings?ids=${encodeURIComponent(idsKey)}&brief=1`,
        signal
      );
      return res.items || [];
    },
  });
}

/** Lazy-fetch asset collections when dispatch modal opens. */
export function useCollectionsQuery(enabled: boolean) {
  return useQuery({
    queryKey: qk.collections,
    enabled,
    staleTime: 60_000,
    queryFn: async ({ signal }) => {
      const res = await api.get<{ items: CollectionItem[] }>("/collections", signal);
      return res.items || [];
    },
  });
}

/** Fetch selected task graph overview with visibility-aware 30s background reconciliation. */
export function useTaskOverviewQuery(
  tid: number | null,
  refetchWhileRunning: boolean
) {
  return useQuery({
    queryKey: qk.taskOverview(tid),
    enabled: tid !== null,
    queryFn: ({ signal }) =>
      api.get<TaskGraphOverview>(
        `/tasks/${tid}/graph?brief=1&intent_limit=120`,
        signal
      ),
    refetchInterval: refetchWhileRunning
      ? () =>
          typeof document !== "undefined" &&
          document.visibilityState === "visible"
            ? 30_000
            : false
      : false,
  });
}

/** Fetch brief recent activity list for a selected task. */
export function useTaskActivityQuery(tid: number | null) {
  return useQuery({
    queryKey: qk.taskActivity(tid),
    enabled: tid !== null,
    queryFn: async ({ signal }) => {
      const res = await api.get<{ items: TaskActivityItem[] }>(
        `/tasks/${tid}/activity?brief=1&limit=150`,
        signal
      );
      return mergeActivityLists(res.items || [], [], 400);
    },
  });
}

/** Cursor-paginate older task activity rows older than the lowest cached ID. */
export async function loadOlderTaskActivities(
  tid: number
): Promise<{ fetched: number; hasMore: boolean }> {
  const existing =
    queryClient.getQueryData<TaskActivityItem[]>(qk.taskActivity(tid)) ?? [];
  let minId = Infinity;
  for (const a of existing) {
    if (typeof a.id === "number" && a.id > 0 && a.id < minId) {
      minId = a.id;
    }
  }
  const pageSize = 150;
  const url =
    Number.isFinite(minId) && minId < Infinity
      ? `/tasks/${tid}/activity?brief=1&before_id=${minId}&limit=${pageSize}`
      : `/tasks/${tid}/activity?brief=1&limit=${pageSize}`;
  const res = await api.get<{ items: TaskActivityItem[] }>(url);
  const incoming = res.items || [];
  if (incoming.length > 0) {
    queryClient.setQueryData<TaskActivityItem[]>(
      qk.taskActivity(tid),
      (prev = []) =>
        mergeActivityLists(
          incoming,
          prev,
          Math.max(800, prev.length + incoming.length + 50)
        )
    );
  }
  return {
    fetched: incoming.length,
    hasMore: incoming.length >= pageSize,
  };
}

/** Incrementally pull new task activity rows after the highest cached ID. */
export async function refreshTaskActivityIncremental(tid: number) {
  const existing =
    queryClient.getQueryData<TaskActivityItem[]>(qk.taskActivity(tid)) ?? [];
  let maxActId = 0;
  for (const a of existing) {
    if (typeof a.id === "number" && a.id > maxActId) {
      maxActId = a.id;
    }
  }
  const url =
    maxActId > 0
      ? `/tasks/${tid}/activity?brief=1&after_id=${maxActId}&limit=120`
      : `/tasks/${tid}/activity?brief=1&limit=150`;
  try {
    const res = await api.get<{ items: TaskActivityItem[] }>(url);
    const incoming = res.items || [];
    if (incoming.length > 0 || maxActId === 0) {
      queryClient.setQueryData<TaskActivityItem[]>(
        qk.taskActivity(tid),
        (prev = []) =>
          mergeActivityLists(incoming, prev, Math.max(400, prev.length + incoming.length))
      );
      const tickerAct = incoming.find(
        (a) =>
          a.worker && a.worker !== "operator" && a.kind !== "steer_queued"
      );
      if (tickerAct) {
        useCommandStore.getState().mergeLiveTickers({
          [tid]: {
            worker: tickerAct.worker || "agent",
            tool: tickerAct.tool || "",
            kind: tickerAct.kind || "activity",
            summary: tickerAct.summary || "",
            detail: tickerAct.detail || "",
            is_error: Boolean(tickerAct.is_error),
            ts: Number(tickerAct.created_at || 0),
          },
        });
      }
    }
  } catch {
    // ignore transient incremental refresh failure
  }
}

/** Fetch findings and action reports lazily only when the Loot tab is active. */
export function useTaskLootQuery(tid: number | null, enabled = true) {
  return useQuery({
    queryKey: qk.taskLoot(tid),
    enabled: tid !== null && enabled,
    staleTime: 15_000,
    queryFn: async ({ signal }): Promise<TaskLootPayload> => {
      const [findRes, rptRes] = await Promise.all([
        api.get<{ items: Finding[] }>(
          `/findings?task_id=${tid}&brief=1&limit=500`,
          signal
        ),
        api.get<{ items: ActionReport[] }>(
          `/reports?task_id=${tid}&limit=20`,
          signal
        ),
      ]);
      const findings = [...(findRes.items || [])].sort((a, b) => {
        const sa = SEVERITY_ORDER[a.severity] ?? 0;
        const sb = SEVERITY_ORDER[b.severity] ?? 0;
        if (sa !== sb) return sb - sa;
        return b.id - a.id;
      });
      return { findings, reports: rptRes.items || [] };
    },
  });
}

/** Optimistically archive or unarchive a task without bumping its work timestamps. */
export function useArchiveTaskMutation(onRefresh: () => void) {
  return useMutation({
    mutationFn: ({ tid, archived }: { tid: number; archived: boolean }) =>
      api.patch<Task>(`/tasks/${tid}`, { archived }),
    onMutate: async ({ tid, archived }) => {
      await queryClient.cancelQueries({ queryKey: qk.tasks });
      const prev = queryClient.getQueryData<Task[]>(qk.tasks);
      const archTs = archived ? Math.floor(Date.now() / 1000) : null;
      queryClient.setQueryData<Task[]>(qk.tasks, (old = []) =>
        old.map((t) =>
          t.id === tid ? { ...t, archived, archived_at: archTs } : t
        )
      );
      return { prev };
    },
    onError: (err, _vars, ctx) => {
      if (ctx?.prev) {
        queryClient.setQueryData(qk.tasks, ctx.prev);
      }
      toast.error(
        sanitizeToastMessage(err instanceof Error ? err.message : "更新归档状态失败")
      );
    },
    onSuccess: (updated, { tid, archived }) => {
      if (updated && typeof updated.id === "number") {
        queryClient.setQueryData<Task[]>(qk.tasks, (old = []) =>
          old.map((t) => (t.id === tid ? updated : t))
        );
      }
      toast.info(archived ? `任务 #${tid} 已归档` : `任务 #${tid} 已取消归档`);
      onRefresh();
    },
  });
}

/** Optimistically archive or unarchive a global conversation. */
export function useArchiveConvMutation(onRefresh: () => void) {
  return useMutation({
    mutationFn: ({ convId, archived }: { convId: number; archived: boolean }) =>
      api.patch<{ ok: boolean; conversation?: Conversation }>(
        `/conversations/${convId}`,
        { archived }
      ),
    onMutate: async ({ convId, archived }) => {
      await queryClient.cancelQueries({ queryKey: qk.globalConversations });
      const prev = queryClient.getQueryData<Conversation[]>(qk.globalConversations);
      const archTs = archived ? Math.floor(Date.now() / 1000) : null;
      queryClient.setQueryData<Conversation[]>(
        qk.globalConversations,
        (old = []) =>
          old.map((c) =>
            c.id === convId ? { ...c, archived, archived_at: archTs } : c
          )
      );
      return { prev };
    },
    onError: (err, _vars, ctx) => {
      if (ctx?.prev) {
        queryClient.setQueryData(qk.globalConversations, ctx.prev);
      }
      toast.error(
        sanitizeToastMessage(err instanceof Error ? err.message : "更新归档状态失败")
      );
    },
    onSuccess: (res, { convId, archived }) => {
      if (res?.conversation) {
        const nextConv = res.conversation;
        queryClient.setQueryData<Conversation[]>(
          qk.globalConversations,
          (old = []) => old.map((c) => (c.id === convId ? nextConv : c))
        );
      } else {
        void queryClient.invalidateQueries({ queryKey: qk.globalConversations });
      }
      toast.info(archived ? "对话已归档" : "对话已取消归档");
      onRefresh();
    },
  });
}

/** Delete a global conversation and evict it from query cache. */
export function useDeleteConvMutation(
  onRefresh: () => void,
  onDeletedActive?: (convId: number) => void
) {
  return useMutation({
    mutationFn: (convId: number) => api.del(`/conversations/${convId}`),
    onSuccess: (_res, convId) => {
      queryClient.setQueryData<Conversation[]>(
        qk.globalConversations,
        (old = []) => old.filter((c) => c.id !== convId)
      );
      onDeletedActive?.(convId);
      toast.info("对话已删除");
      onRefresh();
    },
    onError: (err) => {
      toast.error(
        sanitizeToastMessage(err instanceof Error ? err.message : "删除会话失败")
      );
    },
  });
}

/** Update concurrent worker ceiling for a task. */
export function useUpdateTaskWorkersMutation(onRefresh: () => void) {
  return useMutation({
    mutationFn: ({ tid, maxWorkers }: { tid: number; maxWorkers: number }) =>
      api.patch<Task>(`/tasks/${tid}`, { max_workers: maxWorkers }),
    onSuccess: (updated, { tid, maxWorkers }) => {
      if (updated && typeof updated.id === "number") {
        queryClient.setQueryData<Task[]>(qk.tasks, (old = []) =>
          old.map((t) => (t.id === tid ? updated : t))
        );
      } else {
        void queryClient.invalidateQueries({ queryKey: qk.tasks });
      }
      void queryClient.invalidateQueries({ queryKey: qk.taskOverview(tid) });
      toast.success(`任务 #${tid} 并行数已更新为 ${maxWorkers}`);
      onRefresh();
    },
    onError: (err) => {
      toast.error(
        sanitizeToastMessage(err instanceof Error ? err.message : "更新并发数失败")
      );
    },
  });
}

/** Subscribe once to global SSE stream and patch TanStack Query + Zustand caches in real time. */
export function useCommandSseSync({
  selectedTaskId,
  feedTab,
  liveStreamPaused,
  onMilestone,
}: {
  selectedTaskId: number | null;
  feedTab: MissionFeedTab;
  liveStreamPaused: boolean;
  onMilestone: (m: LiveFindingMilestone) => void;
}) {
  const selectedTaskIdRef = useRef<number | null>(selectedTaskId);
  const feedTabRef = useRef<MissionFeedTab>(feedTab);
  const liveStreamPausedRef = useRef<boolean>(liveStreamPaused);
  const onMilestoneRef = useRef(onMilestone);

  selectedTaskIdRef.current = selectedTaskId;
  feedTabRef.current = feedTab;
  liveStreamPausedRef.current = liveStreamPaused;
  onMilestoneRef.current = onMilestone;

  useEffect(() => {
    let pendingTickers: Record<number, LiveTaskTicker> = {};
    let pendingActs: TaskActivityItem[] = [];
    let flushTimer: number | null = null;

    const flushBatch = () => {
      flushTimer = null;
      const tickers = pendingTickers;
      const acts = pendingActs;
      pendingTickers = {};
      pendingActs = [];

      if (Object.keys(tickers).length > 0) {
        useCommandStore.getState().mergeLiveTickers(tickers);
      }
      if (acts.length > 0 && !liveStreamPausedRef.current) {
        const curTid = selectedTaskIdRef.current;
        if (curTid) {
          const matching = acts.filter((a) => a.task_id === curTid);
          if (matching.length > 0) {
            queryClient.setQueryData<TaskActivityItem[]>(
              qk.taskActivity(curTid),
              (prev = []) =>
                mergeActivityLists(matching, prev, Math.max(400, prev.length + matching.length))
            );
          }
        }
      }
    };

    const unsub = subscribeEvents((ev) => {
      const evType = String(ev.type || "");
      const curTid = selectedTaskIdRef.current;

      if (evType === "resync") {
        void queryClient.invalidateQueries({ queryKey: qk.tasks });
        const activeRunIds = Object.keys(useCommandStore.getState().sendingByConv);
        for (const rawId of activeRunIds) {
          const cid = Number(rawId);
          if (cid > 0) {
            void queryClient.invalidateQueries({ queryKey: qk.convMessages(cid) });
          }
        }
        if (curTid) {
          void queryClient.invalidateQueries({ queryKey: qk.taskOverview(curTid) });
          void queryClient.invalidateQueries({ queryKey: qk.taskLoot(curTid) });
          void refreshTaskActivityIncremental(curTid);
        }
        return;
      }

      if (evType === "task_status") {
        const tid = Number(ev.task_id || 0);
        const st = String(ev.status || "");
        const ts = Number(ev.ts || Math.floor(Date.now() / 1000));
        if (tid && st) {
          const wakesTask = st === "running" || st === "queued";
          const isTerminal =
            st === "completed" || st === "stopped" || st === "failed" || st === "timeout";
          if (isTerminal) {
            useCommandStore.getState().pruneLiveTicker(tid);
          }
          queryClient.setQueryData<Task[]>(qk.tasks, (prev = []) =>
            prev.map((t) =>
              t.id === tid
                ? {
                    ...t,
                    status: st,
                    last_active_at: Math.max(t.last_active_at ?? 0, ts),
                    ...(wakesTask
                      ? { archived: false, archived_at: null }
                      : {}),
                  }
                : t
            )
          );
        }
        return;
      }

      if (evType === "intent_update") {
        const tid = Number(ev.task_id || 0);
        const iid = Number(ev.intent_id || 0);
        if (!tid || !iid || curTid !== tid) return;
        const state = String(ev.state || "open");
        const hasOwnerField = Object.prototype.hasOwnProperty.call(ev, "owner");
        const owner = String(ev.owner ?? "");
        const summaryText = String(ev.summary || "");
        const ts = Number(ev.ts || Math.floor(Date.now() / 1000));
        queryClient.setQueryData<TaskGraphOverview>(
          qk.taskOverview(tid),
          (prev) => {
            if (!prev || prev.task.id !== tid) return prev;
            const idx = prev.intents.findIndex((it) => it.id === iid);
            let nextIntents: ExplorationNodeItem[];
            if (idx >= 0) {
              nextIntents = prev.intents.map((it) =>
                it.id === iid
                  ? {
                      ...it,
                      state,
                      owner: hasOwnerField ? owner : it.owner,
                      summary: summaryText || it.summary,
                    }
                  : it
              );
            } else {
              nextIntents = [
                {
                  id: iid,
                  kind: "intent",
                  state,
                  priority: 50,
                  summary: summaryText,
                  owner,
                  created_at: ts,
                },
                ...prev.intents,
              ];
            }
            return { ...prev, intents: nextIntents };
          }
        );
        return;
      }

      if (evType === "finding_created") {
        const evTid = ev.task_id ? Number(ev.task_id) : null;
        if (curTid && (!evTid || evTid === curTid)) {
          const fid = Number(ev.finding_id || 0);
          const title = String(ev.title || "新发现候选项");
          const severity = String(ev.severity || "medium");
          const ts = Number(ev.ts || Math.floor(Date.now() / 1000));
          onMilestoneRef.current({ finding_id: fid, title, severity, ts });
          void queryClient.invalidateQueries({ queryKey: qk.taskLoot(curTid) });
          void queryClient.invalidateQueries({ queryKey: qk.taskOverview(curTid) });
        }
        return;
      }

      if (evType === "finding_verified") {
        const evTid = ev.task_id ? Number(ev.task_id) : null;
        const fid = Number(ev.finding_id || 0);
        const stage = String(ev.stage || "");
        const liveness = String(ev.liveness || "");
        const valueTier = String(ev.value_tier || "");
        const verifierId = String(ev.verifier_id || "");
        const ts = Number(ev.ts || Math.floor(Date.now() / 1000));
        if (curTid && (!evTid || evTid === curTid)) {
          queryClient.setQueryData<TaskLootPayload>(qk.taskLoot(curTid), (prev) => {
            if (!prev) return prev;
            return {
              ...prev,
              findings: prev.findings.map((f) =>
                f.id === fid
                  ? {
                      ...f,
                      stage: stage || f.stage,
                      liveness: liveness || f.liveness,
                      value_tier: valueTier || f.value_tier,
                      verifier_id: verifierId || f.verifier_id,
                      verified_at: ts,
                    }
                  : f
              ),
            };
          });
          void queryClient.invalidateQueries({ queryKey: qk.taskLoot(curTid) });
          void queryClient.invalidateQueries({ queryKey: qk.taskOverview(curTid) });
        }
        void queryClient.invalidateQueries({ queryKey: qk.funnelStats });
        return;
      }

      if (evType === "intercept_pending" || evType === "intercept_resolved") {
        void queryClient.invalidateQueries({ queryKey: qk.approvals });
        return;
      }

      if (evType === "conversation_step") {
        const cid = Number(ev.conversation_id || 0);
        if (cid > 0) {
          const agentKey = typeof ev.agent_key === "string" ? ev.agent_key : "";
          const agentName = typeof ev.agent_name === "string" ? ev.agent_name : "";
          const step: LiveConvStep = {
            call_id: typeof ev.call_id === "string" ? ev.call_id : "",
            parent_call_id:
              typeof ev.parent_call_id === "string" ? ev.parent_call_id : "",
            agent_key: agentKey,
            agent_name: agentName,
            phase: String(ev.phase || "thinking"),
            turn: Number(ev.turn || 1),
            tool: String(ev.tool || ""),
            input_preview: String(ev.input_preview || ""),
            output_preview: String(ev.output_preview || ""),
            summary: String(ev.summary || ""),
            is_error: Boolean(ev.is_error),
            duration_ms: Number(ev.duration_ms || 0),
            ts: Number(ev.ts || Math.floor(Date.now() / 1000)),
          };
          useCommandStore
            .getState()
            .appendConvStep(cid, step, agentKey || undefined);
        }
        return;
      }

      if (evType === "conversation_error") {
        const cid = Number(ev.conversation_id || 0);
        if (cid > 0) {
          useCommandStore.getState().setConvSending(cid, null);
          toast.error(sanitizeToastMessage(String(ev.error || "对话执行失败")));
          void queryClient.invalidateQueries({ queryKey: qk.convMessages(cid) });
        }
        return;
      }

      if (evType === "conversation_reply") {
        const cid = Number(ev.conversation_id || 0);
        const tid = ev.task_id ? Number(ev.task_id) : null;
        if (cid > 0) {
          useCommandStore.getState().setConvSending(cid, null);
          void queryClient.invalidateQueries({ queryKey: qk.convMessages(cid) });
          void queryClient.invalidateQueries({ queryKey: qk.globalConversations });
          useCommandStore.getState().bumpScroll();
        }
        if (tid) {
          void queryClient.invalidateQueries({ queryKey: qk.tasks });
          void refreshTaskActivityIncremental(tid);
        }
        return;
      }

      if (evType === "report_generated") {
        const evTid = ev.task_id ? Number(ev.task_id) : null;
        if (curTid && (!evTid || evTid === curTid)) {
          void queryClient.invalidateQueries({ queryKey: qk.taskLoot(curTid) });
        }
        return;
      }

      if (evType !== "activity") return;
      const tid = Number(ev.task_id || 0);
      if (!tid) return;
      const actId =
        ev.id !== undefined && ev.id !== null ? Number(ev.id) : undefined;
      const worker = String(ev.worker || "agent");
      const tool = String(ev.tool || "");
      const kind = String(ev.kind || "activity");
      const summaryText = String(ev.summary || "");
      const detailPreview = String(ev.detail_preview || "");
      const isErr = Boolean(ev.is_error);
      const ts = Number(ev.ts || Math.floor(Date.now() / 1000));

      if (worker !== "operator" && kind !== "steer_queued") {
        pendingTickers[tid] = {
          worker,
          tool,
          kind,
          summary: summaryText,
          detail: detailPreview,
          is_error: isErr,
          ts,
        };
      }

      if (curTid === tid && !liveStreamPausedRef.current) {
        const metaObj =
          ev.meta && typeof ev.meta === "object"
            ? (ev.meta as Record<string, unknown>)
            : null;
        pendingActs.push({
          id: actId,
          task_id: tid,
          node_id:
            ev.node_id !== undefined && ev.node_id !== null
              ? Number(ev.node_id)
              : null,
          worker,
          kind,
          tool,
          is_error: isErr,
          summary: summaryText,
          detail: detailPreview,
          span_id: typeof ev.span_id === "string" ? ev.span_id : undefined,
          parent_span_id:
            typeof ev.parent_span_id === "string" ? ev.parent_span_id : undefined,
          agent_key: typeof ev.agent_key === "string" ? ev.agent_key : undefined,
          duration_ms:
            typeof ev.duration_ms === "number" ? ev.duration_ms : undefined,
          meta: metaObj,
          created_at: ts,
        });
      }

      if (flushTimer === null) {
        flushTimer = window.setTimeout(flushBatch, 300);
      }
    });

    return () => {
      unsub();
      if (flushTimer !== null) {
        window.clearTimeout(flushTimer);
        flushTimer = null;
      }
    };
  }, []);
}
