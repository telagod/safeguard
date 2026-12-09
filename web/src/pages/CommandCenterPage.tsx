import { useCallback, useEffect, useMemo, useRef, useState } from "react";
import { ShieldAlert } from "lucide-react";
import { ArchivedBanner } from "../components/command/ArchivedBanner";
import { CommandTopBar } from "../components/command/CommandTopBar";
import {
  ThreadSidebar,
  UnifiedThreadItem,
} from "../components/command/ThreadSidebar";
import { DetailPeekDrawer } from "../components/DetailPeekDrawer";
import { ConfirmDialog } from "../components/ui/ConfirmDialog";
import {
  ComposerContextRef,
  LiveFindingMilestone,
  MissionTimeline,
} from "../components/MissionTimeline";
import { MentionItem, OmniComposer } from "../components/OmniComposer";
import type { SteerTargetInfo } from "../features/command/timelineModel";
import { useCommandActions } from "../hooks/useCommandActions";
import {
  refreshTaskActivityIncremental,
  useArchiveConvMutation,
  useArchiveTaskMutation,
  useBoundFindingsQuery,
  useCommandSseSync,
  useConvMessagesQuery,
  useDeleteConvMutation,
  useGlobalConversationsQuery,
  useTaskActivityQuery,
  useTaskLootQuery,
  useTaskOverviewQuery,
  useTasksQuery,
  useUpdateTaskWorkersMutation,
} from "../hooks/useCommandData";
import { useHighPriorityAssetsQuery } from "../hooks/useGlobalQueries";
import { api } from "../lib/api";
import { buildFindingSessionTitle } from "../lib/findingTaxonomy";
import { formatAssetTarget } from "../lib/priority";
import { qk, queryClient } from "../lib/queryClient";
import { navigateTo, useRoute } from "../lib/router";
import { useCommandStore } from "../stores/commandStore";
import { useUiStore } from "../stores/uiStore";
import {
  ActiveConversationRun,
  AgentRecord,
  Asset,
  Conversation,
  ConversationMessage,
  DashboardSummary,
  ExplorationNodeItem,
  Finding,
  PageId,
  Task,
  TaskActivityItem,
} from "../types";

const INTENT_STATE_PRIORITY: Record<string, number> = {
  running: 0,
  open: 1,
  blocked: 2,
};

/** Orchestration workspace uniting chat threads, task execution, steering & loot workbench. */
export function CommandCenterPage({
  summary,
  onRefresh,
  onNavigate,
  onJumpHighPriorityAssets,
  onOpenAgentBuilder,
  notify,
}: {
  summary: DashboardSummary | null;
  onRefresh: () => void;
  onNavigate: (p: PageId) => void;
  onJumpHighPriorityAssets?: () => void;
  onOpenAgentBuilder: () => void;
  notify: (kind: "success" | "error" | "info", msg: string) => void;
}) {
  const { params } = useRoute();
  const openDispatch = useUiStore((s) => s.openDispatch);
  const openTasksDrawer = useUiStore((s) => s.openTasksDrawer);

  const {
    desktopSidebarOpen,
    mobileSidebarOpen,
    peekDrawer,
    feedTab,
    threadSearch,
    threadFilter,
    selectedTaskId,
    activeConvId,
    selectedAgentKey,
    activeConvAgent,
    taskSendMode,
    steerTarget,
    contextRef,
    liveStreamPaused,
    liveTaskTicker,
    sendingByConv,
    setMobileSidebarOpen,
    toggleSidebar,
    setPeekDrawer,
    setFeedTab,
    setThreadSearch,
    setThreadFilter,
    setActiveConvId,
    setSelectedAgentKey,
    setActiveConvAgent,
    setTaskSendMode,
    setSteerTarget,
    setContextRef,
    mergeLiveTickers,
    bumpScroll,
    selectTask,
    selectGlobalConv,
    startNewGlobalChat,
  } = useCommandStore();

  const [workerEdits, setWorkerEdits] = useState<Record<number, string>>({});
  const [messages, setMessages] = useState<ConversationMessage[]>([]);
  const [chatInput, setChatInput] = useState("");
  const [mentions, setMentions] = useState<MentionItem[]>([]);
  const [showMentions, setShowMentions] = useState(false);
  const [mentionIndex, setMentionIndex] = useState(0);
  const [liveMilestones, setLiveMilestones] = useState<LiveFindingMilestone[]>([]);
  const [liveFindingDelta, setLiveFindingDelta] = useState(0);
  const [newGoalText, setNewGoalText] = useState("");
  const [expandedActivityIds, setExpandedActivityIds] = useState<Record<string, boolean>>({});
  const [activityDetailCache, setActivityDetailCache] = useState<Record<number, string>>({});
  const [loadingActivityDetailId, setLoadingActivityDetailId] = useState<number | null>(null);
  const [copiedSecretKey, setCopiedSecretKey] = useState<string | null>(null);
  const [dispatchingAssetId, setDispatchingAssetId] = useState<number | null>(null);
  const [pendingRollback, setPendingRollback] = useState<{
    message: ConversationMessage;
    inclusive: boolean;
    restoreToComposer: boolean;
    deleteCount: number;
  } | null>(null);
  const [rollbackBusy, setRollbackBusy] = useState(false);
  const [syncingBriefing, setSyncingBriefing] = useState(false);

  const highPriorityQuery = useHighPriorityAssetsQuery(selectedTaskId === null, true);
  const highPriorityAssets = highPriorityQuery.data ?? [];
  const loadingHighPriority = highPriorityQuery.isLoading;

  const handleDispatchHighPriorityAsset = useCallback(
    async (asset: Asset) => {
      setDispatchingAssetId(asset.id);
      const target = formatAssetTarget(asset);
      try {
        const res = await api.post<Task>("/tasks", {
          title: `高优排查 · ${target.slice(0, 48)}`,
          goal: `针对高优先级资产 ${target} 进行深度安全排查、权限绕过验证与可利用漏洞复现`,
          asset_ids: [asset.id],
          max_workers: summary?.tasks.default_workers ?? 3,
          agent_key: "worker",
        });
        notify("success", `已创建排查任务 #${res.id}`);
        void queryClient.invalidateQueries({ queryKey: qk.tasks });
        onRefresh();
        selectTask(res.id, res.status);
        navigateTo("command", { task: res.id }, { replace: false });
      } catch (err) {
        notify("error", err instanceof Error ? err.message : "派发排查任务失败");
      } finally {
        setDispatchingAssetId(null);
      }
    },
    [summary, notify, onRefresh, selectTask]
  );

  const textareaRef = useRef<HTMLTextAreaElement | null>(null);
  const selectedTaskIdRef = useRef<number | null>(null);
  const activeConvIdRef = useRef<number | null>(null);
  const selectedTaskRef = useRef<Task | null>(null);
  const activeGlobalConvRef = useRef<Conversation | null>(null);
  const skipNextConvMsgFetchRef = useRef<number | null>(null);
  const inFlightSendConvRef = useRef<number | null>(null);
  const convMsgAbortRef = useRef<AbortController | null>(null);
  const msgFetchSeqRef = useRef(0);

  selectedTaskIdRef.current = selectedTaskId;
  activeConvIdRef.current = activeConvId;

  const tasksQuery = useTasksQuery();
  const convsQuery = useGlobalConversationsQuery();

  const allTasks = tasksQuery.data ?? [];
  const conversations = convsQuery.data ?? [];
  const loadingTasks = tasksQuery.isLoading;

  const agents = summary?.agents ?? [];
  const enabledAgents = useMemo(() => agents.filter((a) => a.enabled), [agents]);
  const missionTasks = allTasks.length > 0 ? allTasks : summary?.tasks.recent ?? [];

  const runningTasks = useMemo(
    () => missionTasks.filter((t) => t.status === "running" || t.status === "settling"),
    [missionTasks]
  );

  const selectedTask: Task | null = useMemo(() => {
    if (!selectedTaskId) return null;
    return missionTasks.find((t) => t.id === selectedTaskId) ?? null;
  }, [selectedTaskId, missionTasks]);

  const activeGlobalConv: Conversation | null = useMemo(() => {
    if (selectedTaskId || !activeConvId) return null;
    return conversations.find((c) => c.id === activeConvId) ?? null;
  }, [selectedTaskId, activeConvId, conversations]);

  selectedTaskRef.current = selectedTask;
  activeGlobalConvRef.current = activeGlobalConv;

  const selectedIsRunning =
    selectedTask?.status === "running" || selectedTask?.status === "settling";

  const overviewQuery = useTaskOverviewQuery(
    selectedTaskId,
    Boolean(selectedIsRunning && !liveStreamPaused)
  );
  const activityQuery = useTaskActivityQuery(selectedTaskId);
  const lootQuery = useTaskLootQuery(selectedTaskId, selectedTaskId !== null);

  const taskOverview = overviewQuery.data ?? null;
  const taskActivity = activityQuery.data ?? [];
  const taskFindings = lootQuery.data?.findings ?? [];
  const taskReports = lootQuery.data?.reports ?? [];
  const loadingLoot = lootQuery.isLoading;

  const convMessagesQuery = useConvMessagesQuery(activeConvId);
  const boundFindingIds = activeGlobalConv?.context_finding_ids ?? [];
  const boundFindingsQuery = useBoundFindingsQuery(boundFindingIds);
  const boundFindings = boundFindingsQuery.data ?? [];

  // Keep local messages in sync with TanStack Query cache so switching pages never drops messages
  useEffect(() => {
    if (!activeConvId) {
      if (!selectedTaskId) setMessages([]);
      return;
    }
    if (convMessagesQuery.data) {
      setMessages(convMessagesQuery.data);
    }
  }, [activeConvId, selectedTaskId, convMessagesQuery.data]);

  const archiveTaskMut = useArchiveTaskMutation(onRefresh);
  const archiveConvMut = useArchiveConvMutation(onRefresh);
  const deleteConvMut = useDeleteConvMutation(onRefresh, (deletedId) => {
    if (activeConvIdRef.current === deletedId) {
      setActiveConvId(null);
      setMessages([]);
    }
  });
  const updateWorkersMut = useUpdateTaskWorkersMutation(onRefresh);

  useEffect(() => {
    if (allTasks.length === 0) return;
    setWorkerEdits((prev) => {
      const next: Record<number, string> = { ...prev };
      let changed = false;
      for (const t of allTasks) {
        if (!(t.id in next)) {
          next[t.id] = String(t.max_workers);
          changed = true;
        }
      }
      return changed ? next : prev;
    });
  }, [allTasks]);

  useEffect(() => {
    if (taskOverview) {
      setWorkerEdits((prev) => ({
        ...prev,
        [taskOverview.task.id]: String(taskOverview.task.max_workers),
      }));
    }
  }, [taskOverview]);

  useEffect(() => {
    if (!selectedTaskId || taskActivity.length === 0) return;
    const tickerAct = taskActivity.find(
      (a) => a.worker && a.worker !== "operator" && a.kind !== "steer_queued"
    );
    if (tickerAct) {
      mergeLiveTickers({
        [selectedTaskId]: {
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
  }, [selectedTaskId, taskActivity, mergeLiveTickers]);

  useEffect(() => {
    if (!selectedTaskId || liveStreamPaused || !selectedIsRunning) return;
    const timer = window.setInterval(() => {
      if (document.visibilityState !== "visible") return;
      void refreshTaskActivityIncremental(selectedTaskId);
      void queryClient.invalidateQueries({ queryKey: qk.tasks });
    }, 30_000);
    return () => window.clearInterval(timer);
  }, [selectedTaskId, selectedIsRunning, liveStreamPaused]);

  useEffect(() => {
    const el = textareaRef.current;
    if (!el) return;
    el.style.height = "auto";
    el.style.height = `${Math.min(180, Math.max(44, el.scrollHeight))}px`;
  }, [chatInput]);

  useEffect(() => {
    const onKey = (e: globalThis.KeyboardEvent) => {
      if (e.key === "Escape") setShowMentions(false);
    };
    window.addEventListener("keydown", onKey);
    return () => window.removeEventListener("keydown", onKey);
  }, []);

  const handleMilestone = useCallback((m: LiveFindingMilestone) => {
    setLiveFindingDelta((d) => d + 1);
    if (m.finding_id > 0) {
      setLiveMilestones((prev) => {
        if (prev.some((x) => x.finding_id === m.finding_id)) return prev;
        return [...prev, m].slice(-20);
      });
    }
  }, []);

  useCommandSseSync({
    selectedTaskId,
    feedTab,
    liveStreamPaused,
    onMilestone: handleMilestone,
  });

  useEffect(() => {
    const rawTask = params.get("task");
    const rawConv = params.get("conv");
    const rawTab = params.get("tab");
    const tid = rawTask ? Number.parseInt(rawTask, 10) : NaN;
    const cid = rawConv ? Number.parseInt(rawConv, 10) : NaN;
    if (Number.isInteger(tid) && tid > 0) {
      if (selectedTaskIdRef.current !== tid) {
        const matched = missionTasks.find((t) => t.id === tid);
        selectTask(tid, matched?.status);
      }
      if (rawTab === "all" || rawTab === "swarm") {
        setFeedTab("swarm");
      } else if (
        rawTab === "chat" ||
        rawTab === "loot" ||
        rawTab === "stream"
      ) {
        setFeedTab(rawTab);
      }
      return;
    }
    if (Number.isInteger(cid) && cid > 0) {
      if (selectedTaskIdRef.current !== null || activeConvIdRef.current !== cid) {
        const matched = conversations.find((c) => c.id === cid);
        if (matched) {
          selectGlobalConv(matched);
        } else {
          useCommandStore.setState({
            selectedTaskId: null,
            activeConvId: cid,
            taskSendMode: "chat",
          });
          void queryClient.invalidateQueries({ queryKey: qk.globalConversations });
        }
      }
    }
  }, [params, missionTasks, conversations, selectTask, selectGlobalConv]);

  const handleSelectTaskSynced = useCallback(
    (tid: number, statusHint?: string) => {
      selectTask(tid, statusHint);
      navigateTo("command", { task: tid }, { replace: false });
    },
    [selectTask]
  );

  const handleSelectConvSynced = useCallback(
    (c: Conversation) => {
      selectGlobalConv(c);
      navigateTo("command", { conv: c.id }, { replace: false });
    },
    [selectGlobalConv]
  );

  const handleStartNewChatSynced = useCallback(() => {
    startNewGlobalChat();
    setMessages([]);
    navigateTo("command", {}, { replace: false });
    setTimeout(() => textareaRef.current?.focus(), 40);
  }, [startNewGlobalChat]);

  const loadTaskConversation = useCallback(
    async (tid: number) => {
      convMsgAbortRef.current?.abort();
      const ac = new AbortController();
      convMsgAbortRef.current = ac;
      const seq = ++msgFetchSeqRef.current;
      try {
        const res = await api.post<{
          conversation: Conversation;
          messages: ConversationMessage[];
          active_run?: ActiveConversationRun | null;
        }>(`/tasks/${tid}/conversation`, {}, { signal: ac.signal });
        if (
          ac.signal.aborted ||
          seq !== msgFetchSeqRef.current ||
          selectedTaskIdRef.current !== tid
        ) {
          return;
        }
        setActiveConvId(res.conversation.id);
        setActiveConvAgent(res.conversation.agent_key || "dispatcher");
        useCommandStore
          .getState()
          .hydrateConvRun(res.conversation.id, res.active_run ?? null);
        const isInFlight = inFlightSendConvRef.current === res.conversation.id;
        if (!isInFlight) {
          const nextMsgs = res.messages || [];
          queryClient.setQueryData(qk.convMessages(res.conversation.id), nextMsgs);
          setMessages(nextMsgs);
          bumpScroll();
        }
      } catch {
        // ignore aborted or transient errors
      }
    },
    [setActiveConvId, setActiveConvAgent, bumpScroll]
  );

  useEffect(() => {
    setLiveMilestones([]);
    setLiveFindingDelta(0);
    setExpandedActivityIds({});
    setActivityDetailCache({});
    if (selectedTaskId) {
      void loadTaskConversation(selectedTaskId);
    }
  }, [selectedTaskId, loadTaskConversation]);

  useEffect(() => {
    if (selectedTaskId) return;
    if (!activeConvId) {
      setMessages([]);
      return;
    }
    if (skipNextConvMsgFetchRef.current === activeConvId) {
      skipNextConvMsgFetchRef.current = null;
      return;
    }
    if (inFlightSendConvRef.current === activeConvId) {
      return;
    }

    convMsgAbortRef.current?.abort();
    const ac = new AbortController();
    convMsgAbortRef.current = ac;
    const seq = ++msgFetchSeqRef.current;
    api
      .get<{
        items: ConversationMessage[];
        active_run?: ActiveConversationRun | null;
      }>(`/conversations/${activeConvId}/messages`, ac.signal)
      .then((res) => {
        if (
          ac.signal.aborted ||
          seq !== msgFetchSeqRef.current ||
          selectedTaskIdRef.current !== null ||
          inFlightSendConvRef.current === activeConvId
        ) {
          return;
        }
        useCommandStore
          .getState()
          .hydrateConvRun(activeConvId, res.active_run ?? null);
        const nextMsgs = res.items || [];
        queryClient.setQueryData(qk.convMessages(activeConvId), nextMsgs);
        setMessages(nextMsgs);
        bumpScroll();
      })
      .catch(() => {});

    return () => {
      ac.abort();
    };
  }, [activeConvId, selectedTaskId, bumpScroll]);

  const handleStartFindingChat = useCallback(
    async (picked: Finding[]) => {
      const fids = Array.from(new Set(picked.map((f) => f.id).filter((id) => id > 0)));
      if (fids.length === 0) return;
      try {
        const created = await api.post<Conversation>("/conversations", {
          title: buildFindingSessionTitle(picked),
          agent_key: selectedAgentKey || "dispatcher",
          finding_ids: fids,
        });
        queryClient.setQueryData<Conversation[]>(qk.globalConversations, (old = []) => [
          created,
          ...old.filter((c) => c.id !== created.id),
        ]);
        selectGlobalConv(created);
        navigateTo("command", { conv: created.id }, { replace: false });
        notify("success", `已开启战果专项对话「${created.title}」`);
        setTimeout(() => textareaRef.current?.focus(), 60);
      } catch (err) {
        notify("error", err instanceof Error ? err.message : "开启战果对话失败");
      }
    },
    [selectedAgentKey, selectGlobalConv, notify]
  );

  const handleRemoveBoundFinding = useCallback(
    async (fid: number) => {
      if (!activeGlobalConv) return;
      const nextIds = (activeGlobalConv.context_finding_ids ?? []).filter((id) => id !== fid);
      try {
        const res = await api.patch<{ ok: boolean; conversation?: Conversation }>(
          `/conversations/${activeGlobalConv.id}`,
          { finding_ids: nextIds }
        );
        if (res.conversation) {
          queryClient.setQueryData<Conversation[]>(qk.globalConversations, (old = []) =>
            old.map((c) => (c.id === activeGlobalConv.id ? res.conversation! : c))
          );
        } else {
          void queryClient.invalidateQueries({ queryKey: qk.globalConversations });
        }
      } catch (err) {
        notify("error", err instanceof Error ? err.message : "更新战果上下文失败");
      }
    },
    [activeGlobalConv, notify]
  );

  const handleSetTaskArchived = useCallback(
    (tid: number, nextArchived: boolean) => {
      archiveTaskMut.mutate({ tid, archived: nextArchived });
    },
    [archiveTaskMut]
  );

  const handleSetConvArchived = useCallback(
    (convId: number, nextArchived: boolean) => {
      archiveConvMut.mutate({ convId, archived: nextArchived });
    },
    [archiveConvMut]
  );

  const summaryFindingBase = selectedTask
    ? summary?.tasks.findings_by_task?.[String(selectedTask.id)]?.total ?? 0
    : 0;

  useEffect(() => {
    setLiveFindingDelta(0);
  }, [summaryFindingBase]);

  const actions = useCommandActions({
    allTasks,
    selectedTask,
    selectedTaskId,
    activeConvId,
    selectedAgentKey,
    activeConvAgent,
    taskSendMode,
    steerTarget,
    contextRef,
    feedTab,
    chatInput,
    newGoalText,
    workerEdits,
    setChatInput,
    setNewGoalText,
    setShowMentions,
    setMessages,
    setActiveConvId,
    setSelectedAgentKey,
    setActiveConvAgent,
    setTaskSendMode,
    setSteerTarget,
    setContextRef,
    setFeedTab,
    bumpScroll,
    selectedTaskIdRef,
    activeConvIdRef,
    selectedTaskRef,
    activeGlobalConvRef,
    skipNextConvMsgFetchRef,
    inFlightSendConvRef,
    msgFetchSeqRef,
    loadTaskConversation,
    handleSetTaskArchived,
    handleSetConvArchived,
    updateWorkersMut,
    onRefresh,
    notify,
  });

  const handleToggleActivityDetail = useCallback(
    async (rowKey: string, act: TaskActivityItem) => {
      const willOpen = !expandedActivityIds[rowKey];
      setExpandedActivityIds((prev) => ({ ...prev, [rowKey]: willOpen }));
      const tid = selectedTaskIdRef.current;
      if (tid && act.id && !(act.id in activityDetailCache)) {
        setLoadingActivityDetailId(act.id);
        try {
          const full = await api.get<TaskActivityItem>(
            `/tasks/${tid}/activity/${act.id}`
          );
          if (selectedTaskIdRef.current === tid) {
            setActivityDetailCache((prev) => ({
              ...prev,
              [act.id!]: full.detail || act.detail || "",
            }));
          }
        } catch {
          // ignore lazy fetch error
        } finally {
          setLoadingActivityDetailId((cur) => (cur === act.id ? null : cur));
        }
      }
    },
    [expandedActivityIds, activityDetailCache]
  );

  const triggerMentionQuery = useCallback(async (query: string) => {
    try {
      const res = await api.get<{ items: MentionItem[] }>(
        `/chat/mentions?q=${encodeURIComponent(query)}&limit=8`
      );
      setMentions(res.items || []);
      setMentionIndex(0);
      setShowMentions(true);
    } catch {
      setShowMentions(false);
    }
  }, []);

  const handleChatInputChange = async (val: string) => {
    setChatInput(val);
    const match = val.match(/@([^\s@]*)$/);
    if (match) {
      await triggerMentionQuery(match[1]);
    } else {
      setShowMentions(false);
    }
  };

  const insertMention = (item: MentionItem) => {
    if (item.workerTarget) {
      setSteerTarget(item.workerTarget);
      setChatInput((prev) => prev.replace(/@([^\s@]*)$/, "").trimStart());
      setShowMentions(false);
      textareaRef.current?.focus();
      return;
    }
    setChatInput((prev) => {
      if (/@([^\s@]*)$/.test(prev)) {
        return prev.replace(/@([^\s@]*)$/, `${item.label} `);
      }
      return `${prev}${prev && !prev.endsWith(" ") ? " " : ""}${item.label} `;
    });
    setShowMentions(false);
    textareaRef.current?.focus();
  };

  const handleCopyPlain = useCallback(
    async (key: string, value: string) => {
      try {
        await navigator.clipboard.writeText(value);
        setCopiedSecretKey(key);
        setTimeout(() => setCopiedSecretKey(null), 1600);
        notify("success", "已复制明文内容");
      } catch {
        notify("error", "剪贴板复制失败");
      }
    },
    [notify]
  );

  const handleInspectWorker = useCallback(
    (workerName: string, nodeId?: number | null) => {
      const matched =
        nodeId != null
          ? taskOverview?.intents.find((i) => i.id === nodeId) ?? null
          : null;
      setPeekDrawer({
        mode: "worker",
        workerName,
        intentId: nodeId ?? matched?.id ?? null,
        intent: matched,
      });
    },
    [taskOverview, setPeekDrawer]
  );

  const handleInspectNode = useCallback(
    (nodeId: number, hint?: ExplorationNodeItem | null) => {
      setPeekDrawer({
        mode: "node",
        nodeId,
        nodeHint: hint ?? taskOverview?.intents.find((i) => i.id === nodeId) ?? null,
      });
    },
    [taskOverview, setPeekDrawer]
  );

  const handleTargetWorker = useCallback(
    (target: SteerTargetInfo) => {
      setSteerTarget(target);
      setTimeout(() => textareaRef.current?.focus(), 30);
    },
    [setSteerTarget]
  );

  const handleAttachContext = useCallback(
    (ctx: ComposerContextRef) => {
      setContextRef(ctx);
      if (ctx.kind === "goal") setTaskSendMode("continue");
      setTimeout(() => textareaRef.current?.focus(), 30);
    },
    [setContextRef, setTaskSendMode]
  );

  const runningIntents = useMemo(
    () => (taskOverview?.intents ?? []).filter((it) => it.state === "running"),
    [taskOverview]
  );

  const sortedIntents = useMemo(() => {
    const items = [...(taskOverview?.intents ?? [])];
    items.sort((a, b) => {
      const pa = INTENT_STATE_PRIORITY[a.state] ?? 3;
      const pb = INTENT_STATE_PRIORITY[b.state] ?? 3;
      if (pa !== pb) return pa - pb;
      return b.id - a.id;
    });
    return items;
  }, [taskOverview]);

  const currentChatAgentKey = selectedTaskId ? activeConvAgent : selectedAgentKey;
  const currentChatAgent: AgentRecord | undefined =
    agents.find((a) => a.key === currentChatAgentKey) ?? enabledAgents[0] ?? agents[0];

  const unifiedThreads = useMemo<UnifiedThreadItem[]>(() => {
    const items: UnifiedThreadItem[] = [];
    for (const c of conversations) {
      items.push({
        kind: "conv",
        key: `conv-${c.id}`,
        workTs: Math.max(c.updated_at || 0, c.created_at || 0),
        archived: Boolean(c.archived),
        conv: c,
      });
    }
    for (const t of missionTasks) {
      const tk = liveTaskTicker[t.id];
      items.push({
        kind: "task",
        key: `task-${t.id}`,
        workTs: Math.max(
          t.last_active_at || 0,
          t.updated_at || 0,
          t.created_at || 0,
          tk?.ts || 0
        ),
        archived: Boolean(t.archived),
        task: t,
      });
    }
    items.sort((a, b) => {
      if (b.workTs !== a.workTs) return b.workTs - a.workTs;
      const bId = b.kind === "task" ? b.task.id : b.conv.id;
      const aId = a.kind === "task" ? a.task.id : a.conv.id;
      if (bId !== aId) return bId - aId;
      return a.kind === b.kind ? 0 : a.kind === "task" ? -1 : 1;
    });
    return items;
  }, [conversations, missionTasks, liveTaskTicker]);

  const archivedCount = useMemo(
    () => unifiedThreads.filter((u) => u.archived).length,
    [unifiedThreads]
  );

  const searchNeedle = threadSearch.trim().toLowerCase();
  const filteredThreads = useMemo(() => {
    return unifiedThreads.filter((u) => {
      if (threadFilter === "archived") {
        if (!u.archived) return false;
      } else {
        if (u.archived) return false;
        if (threadFilter === "running") {
          if (
            u.kind !== "task" ||
            (u.task.status !== "running" && u.task.status !== "settling")
          ) {
            return false;
          }
        } else if (threadFilter === "chat") {
          if (u.kind !== "conv") return false;
        } else if (threadFilter === "task") {
          if (u.kind !== "task") return false;
        }
      }
      if (!searchNeedle) return true;
      if (u.kind === "conv") {
        return (
          u.conv.title.toLowerCase().includes(searchNeedle) ||
          u.conv.agent_key.toLowerCase().includes(searchNeedle)
        );
      }
      const t = u.task;
      return (
        `#${t.id}`.includes(searchNeedle) ||
        t.title.toLowerCase().includes(searchNeedle) ||
        t.goal.toLowerCase().includes(searchNeedle)
      );
    });
  }, [unifiedThreads, threadFilter, searchNeedle]);

  const selectedTaskFindingTotal = selectedTask
    ? taskFindings.length > 0
      ? taskFindings.length
      : summaryFindingBase + liveFindingDelta
    : 0;

  const quickPrompts = selectedTask
    ? [
        "盘点本任务已发现的可用战利品并用完整明文汇报",
        "对当前最高危候选进行实测复验并生成明文战利品简报",
        "换个突破方向继续深挖，优先复用脚本库",
        "总结当前覆盖进度与下一步高价值目标",
      ]
    : boundFindings.length > 0
    ? [
        "立即实测复验锁定的战果，核实当前可用性、余额与权限边界",
        "针对锁定战果给出可直接复现的 PoC / curl 验证命令",
        "分析这些战果的横向拓展路径与串联利用价值",
        "将锁定战果整理成结构化人话简报与修复建议",
      ]
    : [
        "盘点当前待处理高价值资产并按风险排序",
        "把最新可用战利品全部明文复测并生成人话简报",
        "派发任务排查 API 与微服务分类资产",
        "复盘近期工具调用并提出自我进化建议",
      ];

  const activeSendingMeta = activeConvId ? sendingByConv[activeConvId] ?? null : null;

  const executeRollback = useCallback(
    async (req: {
      message: ConversationMessage;
      inclusive: boolean;
      restoreToComposer: boolean;
    }) => {
      const cid = activeConvIdRef.current;
      if (!cid) return;
      setRollbackBusy(true);
      try {
        const ok = await actions.handleRollbackConversation(cid, {
          messageId: req.message.id,
          inclusive: req.inclusive,
          restoreToComposer: req.restoreToComposer,
        });
        if (ok && req.restoreToComposer) {
          setTimeout(() => textareaRef.current?.focus(), 30);
        }
      } finally {
        setRollbackBusy(false);
        setPendingRollback(null);
      }
    },
    [actions]
  );

  const handleRequestRollbackMessage = useCallback(
    (req: {
      message: ConversationMessage;
      inclusive: boolean;
      restoreToComposer: boolean;
    }) => {
      const deleteCount = messages.filter((m) =>
        req.inclusive ? m.id >= req.message.id : m.id > req.message.id
      ).length;
      if (!req.inclusive || deleteCount >= 3 || Boolean(activeSendingMeta)) {
        setPendingRollback({ ...req, deleteCount });
        return;
      }
      void executeRollback(req);
    },
    [messages, activeSendingMeta, executeRollback]
  );

  const handleSyncConvBriefing = useCallback(async () => {
    const cid = activeConvIdRef.current;
    if (!cid || syncingBriefing) return;
    setSyncingBriefing(true);
    try {
      const res = await api.post<{
        ok: boolean;
        report?: { id: number; revision?: number; title: string } | null;
      }>(`/conversations/${cid}/sync-briefing`, {});
      await queryClient.invalidateQueries({ queryKey: qk.convMessages(cid) });
      await queryClient.invalidateQueries({ queryKey: qk.reportsRoot });
      await queryClient.invalidateQueries({ queryKey: qk.findings });
      await queryClient.invalidateQueries({
        queryKey: ["conversation", "findings"],
      });
      if (selectedTaskIdRef.current) {
        await queryClient.invalidateQueries({
          queryKey: qk.taskLoot(selectedTaskIdRef.current),
        });
      }
      onRefresh();
      notify(
        "success",
        res.report
          ? `已同步战果并更新主简报 v${res.report.revision ?? 1}`
          : "已提取并同步最新战果状态"
      );
    } catch (err) {
      notify(
        "error",
        err instanceof Error ? err.message : "同步战果与主简报失败"
      );
    } finally {
      setSyncingBriefing(false);
    }
  }, [syncingBriefing, onRefresh, notify]);

  useEffect(() => {
    if (!activeConvId || !activeSendingMeta) return;
    const targetConvId = activeConvId;
    const timer = window.setInterval(() => {
      if (
        document.visibilityState !== "visible" ||
        inFlightSendConvRef.current === targetConvId
      ) {
        return;
      }
      void api
        .get<{
          items: ConversationMessage[];
          active_run?: ActiveConversationRun | null;
        }>(`/conversations/${targetConvId}/messages`)
        .then((res) => {
          if (activeConvIdRef.current !== targetConvId) return;
          useCommandStore
            .getState()
            .hydrateConvRun(targetConvId, res.active_run ?? null);
          if (!res.active_run) {
            const nextMsgs = res.items || [];
            queryClient.setQueryData(qk.convMessages(targetConvId), nextMsgs);
            setMessages(nextMsgs);
            bumpScroll();
            if (selectedTaskIdRef.current) {
              void queryClient.invalidateQueries({ queryKey: qk.tasks });
              void refreshTaskActivityIncremental(selectedTaskIdRef.current);
            } else {
              void queryClient.invalidateQueries({
                queryKey: qk.globalConversations,
              });
            }
            onRefresh();
          }
        })
        .catch(() => {});
    }, 15_000);
    return () => window.clearInterval(timer);
  }, [activeConvId, activeSendingMeta, bumpScroll, onRefresh]);

  const sidebarNode = (
    <ThreadSidebar
      threads={filteredThreads}
      archivedCount={archivedCount}
      selectedTaskId={selectedTaskId}
      activeConvId={activeConvId}
      threadSearch={threadSearch}
      onThreadSearchChange={setThreadSearch}
      threadFilter={threadFilter}
      onThreadFilterChange={setThreadFilter}
      loadingTasks={loadingTasks}
      totalTaskCount={missionTasks.length}
      liveTaskTicker={liveTaskTicker}
      sendingByConv={sendingByConv}
      findingsByTask={summary?.tasks.findings_by_task}
      onStartNewGlobalChat={handleStartNewChatSynced}
      onOpenDispatch={() => {
        openDispatch();
        setMobileSidebarOpen(false);
      }}
      onOpenTasksDrawer={() => {
        openTasksDrawer();
        setMobileSidebarOpen(false);
        void queryClient.invalidateQueries({ queryKey: qk.tasks });
      }}
      onSelectConv={handleSelectConvSynced}
      onSelectTask={handleSelectTaskSynced}
      onArchiveTask={handleSetTaskArchived}
      onArchiveConv={handleSetConvArchived}
      onDeleteConv={(cid) => deleteConvMut.mutate(cid)}
    />
  );

  return (
    <div className="flex-1 min-h-0 flex relative overflow-hidden">
      {desktopSidebarOpen && (
        <aside className="hidden lg:flex w-[248px] xl:w-[264px] shrink-0 flex-col border-r border-hairline bg-subtle/45 min-h-0">
          {sidebarNode}
        </aside>
      )}

      {mobileSidebarOpen && (
        <div className="fixed inset-0 z-40 flex lg:hidden">
          <div
            className="fixed inset-0 bg-black/55"
            onClick={() => setMobileSidebarOpen(false)}
          />
          <aside className="relative z-10 w-[280px] max-w-[84vw] h-full bg-surface border-r border-hairline flex flex-col">
            {sidebarNode}
          </aside>
        </div>
      )}

      <div className="flex-1 min-w-0 min-h-0 flex flex-col bg-canvas">
        <CommandTopBar
          selectedTask={selectedTask}
          activeGlobalConv={activeGlobalConv}
          taskOverview={taskOverview}
          findingCount={selectedTaskFindingTotal}
          highCritCount={
            selectedTask
              ? summary?.tasks.findings_by_task?.[String(selectedTask.id)]?.high_crit ?? 0
              : 0
          }
          activeWorkerCount={runningIntents.length}
          onJumpLootTab={() => setFeedTab("loot")}
          currentChatAgentName={currentChatAgent?.name || currentChatAgentKey}
          runningTasks={runningTasks}
          liveTaskTicker={liveTaskTicker}
          continuingTask={actions.continuingTask}
          savingTaskId={
            updateWorkersMut.isPending
              ? updateWorkersMut.variables?.tid ?? null
              : null
          }
          workerEdits={workerEdits}
          setWorkerEdits={setWorkerEdits}
          peekDrawerOpen={peekDrawer !== null}
          onToggleSidebar={toggleSidebar}
          onTaskAction={(tid, act) => void actions.handleTaskAction(tid, act)}
          onContinueTask={(tid) => void actions.handleContinueTask(tid)}
          onSaveTaskWorkers={actions.handleSaveTaskWorkers}
          onToggleGoalsDrawer={() =>
            setPeekDrawer((p) => (p?.mode === "goals" ? null : { mode: "goals" }))
          }
          onToggleArchiveTask={handleSetTaskArchived}
          onToggleArchiveConv={handleSetConvArchived}
          onSelectTask={handleSelectTaskSynced}
          onOpenAgentBuilder={onOpenAgentBuilder}
        />

        {summary && !summary.llm_configured && (
          <div className="px-4 py-1.5 border-b border-amber-300/70 dark:border-amber-500/30 bg-amber-50 dark:bg-amber-500/10 flex items-center justify-between gap-3 text-xs shrink-0">
            <div className="flex items-center gap-1.5 text-amber-800 dark:text-amber-200 truncate">
              <ShieldAlert className="w-3.5 h-3.5 shrink-0" />
              <span className="truncate">
                尚未激活大模型 (LLM) 配置，请先前往系统设置启用节点。
              </span>
            </div>
            <button
              type="button"
              onClick={() => onNavigate("settings")}
              className="text-xs font-semibold underline text-amber-900 dark:text-amber-100 shrink-0"
            >
              前往设置
            </button>
          </div>
        )}

        <ArchivedBanner
          selectedTask={selectedTask}
          activeGlobalConv={activeGlobalConv}
          onRestoreTask={(tid) => handleSetTaskArchived(tid, false)}
          onRestoreConv={(cid) => handleSetConvArchived(cid, false)}
        />

        <MissionTimeline
          selectedTask={selectedTask}
          overview={taskOverview}
          agents={agents}
          messages={messages}
          currentChatAgent={currentChatAgent}
          currentChatAgentKey={currentChatAgentKey}
          activities={taskActivity}
          intents={sortedIntents}
          liveMilestones={liveMilestones}
          taskFindings={taskFindings}
          taskReports={taskReports}
          totalFindingCount={selectedTaskFindingTotal}
          loadingLoot={loadingLoot}
          retestingFid={actions.retestingFid}
          genReportBusy={actions.genReportBusy}
          expandedActivityIds={expandedActivityIds}
          activityDetailCache={activityDetailCache}
          loadingActivityDetailId={loadingActivityDetailId}
          onToggleActivityDetail={handleToggleActivityDetail}
          onInspectWorker={handleInspectWorker}
          onInspectNode={handleInspectNode}
          onOpenGoals={() => setPeekDrawer({ mode: "goals" })}
          selectedInspectNodeId={
            peekDrawer?.mode === "node"
              ? peekDrawer.nodeId
              : peekDrawer?.mode === "worker"
              ? peekDrawer.intentId
              : null
          }
          onTargetWorker={handleTargetWorker}
          onAttachContext={handleAttachContext}
          onRerunBlockedIntents={() => void actions.handleRerunBlockedIntents()}
          onRetestFinding={(fid) => void actions.handleRetestInline(fid)}
          onGenerateTaskLootReport={() => void actions.handleGenerateTaskLootReport()}
          onSendQuickPrompt={(q) => void actions.sendMessage(q)}
          quickPrompts={quickPrompts}
          onNavigate={onNavigate}
          copiedSecretKey={copiedSecretKey}
          onCopyPlain={(k, v) => void handleCopyPlain(k, v)}
          notify={notify}
          sendingOrContinuing={actions.sending || actions.continuingTask || Boolean(activeSendingMeta)}
          sendingMeta={activeSendingMeta}
          activeConvId={activeConvId}
          onStopConversation={
            activeConvId ? () => void actions.handleStopConversation(activeConvId) : undefined
          }
          onRetryConversation={
            activeConvId ? () => void actions.handleRetryConversation(activeConvId) : undefined
          }
          onRollbackMessage={handleRequestRollbackMessage}
          canSyncBriefing={
            Boolean(activeConvId) &&
            (boundFindingIds.length > 0 || Boolean(selectedTask))
          }
          syncingBriefing={syncingBriefing}
          onSyncBriefing={() => void handleSyncConvBriefing()}
          boundFindings={boundFindings}
          onStartFindingChat={(picked) => void handleStartFindingChat(picked)}
          onRemoveBoundFinding={(fid) => void handleRemoveBoundFinding(fid)}
          runningTasks={runningTasks}
          highPriorityAssets={highPriorityAssets}
          loadingHighPriority={loadingHighPriority}
          dispatchingAssetId={dispatchingAssetId}
          onSelectTask={handleSelectTaskSynced}
          onDispatchHighPriorityAsset={(a) => void handleDispatchHighPriorityAsset(a)}
          onJumpHighPriorityAssets={onJumpHighPriorityAssets}
        />

        <OmniComposer
          textareaRef={textareaRef}
          selectedTask={selectedTask}
          runningIntents={runningIntents}
          taskSendMode={taskSendMode}
          onTaskSendModeChange={setTaskSendMode}
          steerTarget={steerTarget}
          onClearSteerTarget={() => setSteerTarget(null)}
          onSelectSteerTarget={(t) => {
            setSteerTarget(t);
            setTimeout(() => textareaRef.current?.focus(), 30);
          }}
          contextRef={contextRef}
          onClearContextRef={() => setContextRef(null)}
          chatInput={chatInput}
          onChatInputChange={(val) => void handleChatInputChange(val)}
          showMentions={showMentions}
          onCloseMentions={() => setShowMentions(false)}
          mentions={mentions}
          mentionIndex={mentionIndex}
          onMentionIndexChange={setMentionIndex}
          onInsertMention={insertMention}
          onTriggerMentionQuery={(q) => void triggerMentionQuery(q)}
          currentChatAgent={currentChatAgent}
          currentChatAgentKey={currentChatAgentKey}
          enabledAgents={enabledAgents}
          onSelectAgent={(ak) => void actions.handleSelectComposerAgent(ak)}
          quickPrompts={quickPrompts}
          onSubmit={() => void actions.handleComposerSubmit()}
          onSendQuickPrompt={(q) => void actions.sendMessage(q)}
          onExecuteSlashAction={actions.handleExecuteSlashAction}
          canArchiveGlobalConv={!selectedTask && Boolean(activeGlobalConv)}
          sending={actions.sending || Boolean(activeSendingMeta)}
          continuingTask={actions.continuingTask}
          onOpenLootReport={() => {
            setFeedTab("loot");
            void actions.handleGenerateTaskLootReport();
          }}
        />
      </div>

      {selectedTask && peekDrawer !== null && (
        <div className="fixed inset-0 z-40 flex justify-end xl:static xl:inset-auto xl:z-auto xl:w-[420px] 2xl:w-[460px] xl:shrink-0 min-h-0">
          <div
            className="fixed inset-0 bg-black/50 xl:hidden"
            onClick={() => setPeekDrawer(null)}
          />
          <aside className="relative z-10 w-full max-w-[440px] xl:max-w-none h-full border-l border-hairline shadow-2xl xl:shadow-none flex flex-col min-h-0">
            <DetailPeekDrawer
              taskId={selectedTask.id}
              peek={peekDrawer}
              onChangePeek={setPeekDrawer}
              onClose={() => setPeekDrawer(null)}
              allActivities={taskActivity}
              overview={taskOverview}
              intents={sortedIntents}
              goals={taskOverview?.goals ?? []}
              constraints={taskOverview?.constraints ?? []}
              taskFindings={taskFindings}
              agents={agents}
              activityDetailCache={activityDetailCache}
              loadingActivityDetailId={loadingActivityDetailId}
              onToggleActivityDetail={handleToggleActivityDetail}
              onTargetWorker={(t) => {
                handleTargetWorker(t);
                if (typeof window !== "undefined" && window.innerWidth < 1280) {
                  setPeekDrawer(null);
                }
              }}
              onRerunIntent={(iid) => void actions.handleRerunSingleIntent(iid)}
              onStopIntent={(iid) => void actions.handleStopSingleIntent(iid)}
              onRerunBlockedIntents={() => void actions.handleRerunBlockedIntents()}
              onJumpLootTab={() => setFeedTab("loot")}
              newGoalText={newGoalText}
              onNewGoalTextChange={setNewGoalText}
              addingGoal={actions.addingGoal}
              onAddGoalAndRevive={(e) => void actions.handleAddGoalAndRevive(e)}
            />
          </aside>
        </div>
      )}

      <ConfirmDialog
        open={pendingRollback !== null}
        title={
          pendingRollback?.inclusive
            ? "确认撤回消息并回溯对话？"
            : "确认回溯到此节点？"
        }
        description={
          pendingRollback
            ? `${activeSendingMeta ? "将先中止当前仍在执行的后台推理，" : ""}${
                pendingRollback.inclusive
                  ? `将删除该条消息及后续共 ${pendingRollback.deleteCount} 条对话记录${
                      pendingRollback.restoreToComposer ? "（原消息内容会还原到输入框）" : ""
                    }`
                  : `将保留到此条回复，并删除其后的 ${pendingRollback.deleteCount} 条消息记录`
              }。该操作仅清理对话历史，不会删除已写入的漏洞战果与流量记录。`
            : ""
        }
        confirmLabel={pendingRollback?.inclusive ? "确认撤回" : "确认回溯"}
        tone="danger"
        busy={rollbackBusy}
        onCancel={() => {
          if (!rollbackBusy) setPendingRollback(null);
        }}
        onConfirm={() => {
          if (pendingRollback) void executeRollback(pendingRollback);
        }}
      />
    </div>
  );
}
