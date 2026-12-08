import {
  FormEvent,
  useCallback,
  useEffect,
  useMemo,
  useRef,
  useState,
} from "react";
import {
  Archive,
  ArchiveRestore,
  Layers,
  ListChecks,
  MessageSquare,
  MessageSquarePlus,
  PanelLeft,
  Pause,
  Play,
  Plus,
  RotateCcw,
  Search,
  ShieldAlert,
  Square,
  Trash2,
} from "lucide-react";
import {
  DetailPeekDrawer,
  PeekDrawerState,
} from "../components/DetailPeekDrawer";
import {
  ComposerContextRef,
  LiveFindingMilestone,
  MissionFeedTab,
  MissionTimeline,
} from "../components/MissionTimeline";
import { MentionItem, OmniComposer } from "../components/OmniComposer";
import {
  SteerTargetInfo,
  SwarmPulseStrip,
} from "../components/SwarmPulseStrip";
import {
  AllTasksDrawer,
  CollectionItem,
  DispatchTaskModal,
} from "../components/TaskControlModals";
import { api, subscribeEvents } from "../lib/api";
import {
  extractActivityTargetPreview,
  formatTimeAgo,
  isTaskTerminalOrPaused,
  TASK_STATUS_BADGE,
  workerOrderWeight,
} from "../lib/format";
import {
  ActionReport,
  AgentRecord,
  Conversation,
  ConversationMessage,
  DashboardSummary,
  ExplorationNodeItem,
  Finding,
  PageId,
  Task,
  TaskActivityItem,
  TaskGraphOverview,
  ToolTraceEntry,
} from "../types";

interface LiveTaskTicker {
  worker: string;
  tool: string;
  kind: string;
  summary: string;
  detail: string;
  is_error: boolean;
  ts: number;
}

type SidebarThreadFilter = "all" | "running" | "chat" | "task" | "archived";
type ComposerSendMode = "chat" | "continue";

type UnifiedThreadItem =
  | {
      kind: "task";
      key: string;
      workTs: number;
      archived: boolean;
      task: Task;
    }
  | {
      kind: "conv";
      key: string;
      workTs: number;
      archived: boolean;
      conv: Conversation;
    };

const SEVERITY_ORDER: Record<string, number> = {
  critical: 5,
  high: 4,
  medium: 3,
  low: 2,
  info: 1,
};

const INTENT_STATE_PRIORITY: Record<string, number> = {
  running: 0,
  open: 1,
  blocked: 2,
};

function taskStatusDotClass(status: string): string {
  if (status === "running" || status === "settling")
    return "bg-emerald-500 animate-pulse";
  if (status === "paused") return "bg-amber-500";
  if (status === "failed" || status === "timeout") return "bg-rose-500";
  if (status === "completed") return "bg-[#1A1917] dark:bg-[#F3EFE6]";
  return "bg-slate-400";
}

function mergeActivityLists(
  incoming: TaskActivityItem[],
  prev: TaskActivityItem[],
  cap = 150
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

export function CommandCenterPage({
  summary,
  refreshSignal,
  initialTaskId,
  onClearInitialTask,
  onRefresh,
  onNavigate,
  onOpenAgentBuilder,
  notify,
}: {
  summary: DashboardSummary | null;
  refreshSignal: number;
  initialTaskId?: number | null;
  onClearInitialTask?: () => void;
  onRefresh: () => void;
  onNavigate: (p: PageId) => void;
  onOpenAgentBuilder: () => void;
  notify: (kind: "success" | "error" | "info", msg: string) => void;
}) {
  // Layout & Panels
  const [desktopSidebarOpen, setDesktopSidebarOpen] = useState(true);
  const [mobileSidebarOpen, setMobileSidebarOpen] = useState(false);
  const [peekDrawer, setPeekDrawer] = useState<PeekDrawerState | null>(null);
  const [feedTab, setFeedTab] = useState<MissionFeedTab>("all");
  const [dispatchOpen, setDispatchOpen] = useState(false);
  const [tasksDrawerOpen, setTasksDrawerOpen] = useState(false);

  // Popovers
  const [workersPopoverOpen, setWorkersPopoverOpen] = useState(false);
  const [runningPopoverOpen, setRunningPopoverOpen] = useState(false);

  // Sidebar threads & filtering
  const [threadSearch, setThreadSearch] = useState("");
  const [threadFilter, setThreadFilter] = useState<SidebarThreadFilter>("all");
  const [selectedTaskId, setSelectedTaskId] = useState<number | null>(null);
  const [allTasks, setAllTasks] = useState<Task[]>([]);
  const [loadingTasks, setLoadingTasks] = useState(false);
  const [collections, setCollections] = useState<CollectionItem[]>([]);
  const [collectionsLoaded, setCollectionsLoaded] = useState(false);
  const [workerEdits, setWorkerEdits] = useState<Record<number, string>>({});
  const [savingTaskId, setSavingTaskId] = useState<number | null>(null);
  const [batchBusy, setBatchBusy] = useState(false);

  // Conversations & Omni-Composer
  const [selectedAgentKey, setSelectedAgentKey] = useState<string>("dispatcher");
  const [conversations, setConversations] = useState<Conversation[]>([]);
  const [activeConvId, setActiveConvId] = useState<number | null>(null);
  const [activeConvAgent, setActiveConvAgent] = useState<string>("dispatcher");
  const [messages, setMessages] = useState<ConversationMessage[]>([]);
  const [chatInput, setChatInput] = useState("");
  const [taskSendMode, setTaskSendMode] = useState<ComposerSendMode>("continue");
  const [steerTarget, setSteerTarget] = useState<SteerTargetInfo | null>(null);
  const [contextRef, setContextRef] = useState<ComposerContextRef | null>(null);
  const [sending, setSending] = useState(false);
  const [continuingTask, setContinuingTask] = useState(false);
  const [mentions, setMentions] = useState<MentionItem[]>([]);
  const [showMentions, setShowMentions] = useState(false);
  const [mentionIndex, setMentionIndex] = useState(0);
  const [scrollTriggerToken, setScrollTriggerToken] = useState(0);

  // Task Live & Loot State
  const [taskOverview, setTaskOverview] = useState<TaskGraphOverview | null>(null);
  const [taskActivity, setTaskActivity] = useState<TaskActivityItem[]>([]);
  const [liveMilestones, setLiveMilestones] = useState<LiveFindingMilestone[]>([]);
  const [liveFindingDelta, setLiveFindingDelta] = useState(0);
  const [taskFindings, setTaskFindings] = useState<Finding[]>([]);
  const [taskReports, setTaskReports] = useState<ActionReport[]>([]);
  const [loadingLoot, setLoadingLoot] = useState(false);
  const [newGoalText, setNewGoalText] = useState("");
  const [addingGoal, setAddingGoal] = useState(false);
  const [retestingFid, setRetestingFid] = useState<number | null>(null);
  const [genReportBusy, setGenReportBusy] = useState(false);
  const [liveTaskTicker, setLiveTaskTicker] = useState<Record<number, LiveTaskTicker>>({});
  const [workerFilter, setWorkerFilter] = useState<string>("all");
  const [expandedActivityIds, setExpandedActivityIds] = useState<Record<string, boolean>>({});
  const [activityDetailCache, setActivityDetailCache] = useState<Record<number, string>>({});
  const [loadingActivityDetailId, setLoadingActivityDetailId] = useState<number | null>(null);
  const [liveStreamPaused, setLiveStreamPaused] = useState(false);
  const [copiedSecretKey, setCopiedSecretKey] = useState<string | null>(null);

  // Refs for stable SSE handlers & single-flight fetches
  const textareaRef = useRef<HTMLTextAreaElement | null>(null);
  const selectedTaskIdRef = useRef<number | null>(null);
  const feedTabRef = useRef<MissionFeedTab>(feedTab);
  const peekDrawerRef = useRef<PeekDrawerState | null>(peekDrawer);
  const liveStreamPausedRef = useRef<boolean>(false);
  const taskActivityRef = useRef<TaskActivityItem[]>([]);
  const realtimeInFlightRef = useRef<boolean>(false);
  const realtimeAbortRef = useRef<AbortController | null>(null);
  const lootInFlightRef = useRef<boolean>(false);
  const lootAbortRef = useRef<AbortController | null>(null);
  const lootLoadedTaskRef = useRef<number | null>(null);
  const pendingSseTickersRef = useRef<Record<number, LiveTaskTicker>>({});
  const pendingSseActivitiesRef = useRef<TaskActivityItem[]>([]);
  const sseBatchFlushRef = useRef<number | null>(null);
  const skipNextConvMsgFetchRef = useRef<number | null>(null);

  selectedTaskIdRef.current = selectedTaskId;
  feedTabRef.current = feedTab;
  peekDrawerRef.current = peekDrawer;
  liveStreamPausedRef.current = liveStreamPaused;
  taskActivityRef.current = taskActivity;

  const agents = summary?.agents ?? [];
  const enabledAgents = useMemo(() => agents.filter((a) => a.enabled), [agents]);
  const missionTasks = allTasks.length > 0 ? allTasks : summary?.tasks.recent ?? [];

  const runningTasks = useMemo(
    () => missionTasks.filter((t) => t.status === "running" || t.status === "settling"),
    [missionTasks]
  );

  const selectedTask: Task | null = useMemo(() => {
    if (!selectedTaskId) return null;
    return (
      missionTasks.find((t) => t.id === selectedTaskId) ??
      (taskOverview
        ? missionTasks.find((t) => t.id === taskOverview.task.id) ?? null
        : null)
    );
  }, [selectedTaskId, missionTasks, taskOverview]);

  const activeGlobalConv: Conversation | null = useMemo(() => {
    if (selectedTaskId || !activeConvId) return null;
    return conversations.find((c) => c.id === activeConvId) ?? null;
  }, [selectedTaskId, activeConvId, conversations]);

  const selectedTaskRef = useRef<Task | null>(null);
  const activeGlobalConvRef = useRef<Conversation | null>(null);
  selectedTaskRef.current = selectedTask;
  activeGlobalConvRef.current = activeGlobalConv;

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

  const latestByWorker = useMemo(() => {
    const map: Record<string, TaskActivityItem> = {};
    for (const act of taskActivity) {
      if (
        act.worker &&
        act.worker !== "operator" &&
        act.kind !== "steer_queued" &&
        !map[act.worker]
      ) {
        map[act.worker] = act;
      }
    }
    return map;
  }, [taskActivity]);

  const currentChatAgentKey = selectedTaskId ? activeConvAgent : selectedAgentKey;
  const currentChatAgent: AgentRecord | undefined =
    agents.find((a) => a.key === currentChatAgentKey) ?? enabledAgents[0] ?? agents[0];

  const selectTask = useCallback((tid: number, statusHint?: string) => {
    setSelectedTaskId(tid);
    setMobileSidebarOpen(false);
    setWorkersPopoverOpen(false);
    setRunningPopoverOpen(false);
    setPeekDrawer(null);
    setSteerTarget(null);
    setContextRef(null);
    const isRunning = statusHint === "running" || statusHint === "settling";
    setFeedTab(isRunning ? "all" : "chat");
  }, []);

  useEffect(() => {
    const onKey = (e: globalThis.KeyboardEvent) => {
      if (e.key === "Escape") {
        setWorkersPopoverOpen(false);
        setRunningPopoverOpen(false);
        setShowMentions(false);
      }
    };
    window.addEventListener("keydown", onKey);
    return () => window.removeEventListener("keydown", onKey);
  }, []);

  // Auto-resize composer textarea cleanly
  useEffect(() => {
    const el = textareaRef.current;
    if (!el) return;
    el.style.height = "auto";
    const nextH = Math.min(180, Math.max(44, el.scrollHeight));
    el.style.height = `${nextH}px`;
  }, [chatInput]);

  // Reset default mode when switching tasks cleanly
  const selectedTaskIsTerminal = selectedTask
    ? isTaskTerminalOrPaused(selectedTask.status)
    : false;
  useEffect(() => {
    if (!selectedTaskId) {
      setTaskSendMode("chat");
      return;
    }
    setTaskSendMode(selectedTaskIsTerminal ? "continue" : "continue");
  }, [selectedTaskId, selectedTaskIsTerminal]);

  // Focus jump from Dashboard or Reports
  useEffect(() => {
    if (initialTaskId && initialTaskId > 0) {
      const matched = missionTasks.find((t) => t.id === initialTaskId);
      selectTask(initialTaskId, matched?.status);
      onClearInitialTask?.();
    }
  }, [initialTaskId, missionTasks, selectTask, onClearInitialTask]);

  const loadAllTasks = useCallback(async () => {
    setLoadingTasks(true);
    try {
      const res = await api.get<{ items: Task[] }>("/tasks");
      const list = res.items || [];
      setAllTasks(list);
      setWorkerEdits((prev) => {
        const next: Record<number, string> = { ...prev };
        for (const t of list) {
          if (!(t.id in next)) {
            next[t.id] = String(t.max_workers);
          }
        }
        return next;
      });
    } catch {
      // summary.tasks.recent covers transient failure fallback
    } finally {
      setLoadingTasks(false);
    }
  }, []);

  const loadGlobalConversations = useCallback(async () => {
    try {
      const res = await api.get<{ items: Conversation[] }>("/conversations?global_only=true");
      setConversations(res.items || []);
    } catch {
      // ignore
    }
  }, []);

  useEffect(() => {
    void loadAllTasks();
    void loadGlobalConversations();
  }, [refreshSignal, loadAllTasks, loadGlobalConversations]);

  // Lazy-load collections only when dispatch modal opens
  useEffect(() => {
    if (dispatchOpen && !collectionsLoaded) {
      api
        .get<{ items: CollectionItem[] }>("/collections")
        .then((res) => {
          setCollections(res.items || []);
          setCollectionsLoaded(true);
        })
        .catch(() => {});
    }
  }, [dispatchOpen, collectionsLoaded]);

  const loadTaskRealtime = useCallback(
    async (tid: number, opts?: { incremental?: boolean }) => {
      const incremental = Boolean(opts?.incremental);
      if (incremental && realtimeInFlightRef.current) {
        return;
      }
      if (!incremental && realtimeAbortRef.current) {
        realtimeAbortRef.current.abort();
      }
      const ac = new AbortController();
      realtimeAbortRef.current = ac;
      realtimeInFlightRef.current = true;

      let maxActId = 0;
      if (incremental && selectedTaskIdRef.current === tid) {
        for (const a of taskActivityRef.current) {
          if (typeof a.id === "number" && a.id > maxActId) {
            maxActId = a.id;
          }
        }
      }

      const actUrl =
        incremental && maxActId > 0
          ? `/tasks/${tid}/activity?brief=1&after_id=${maxActId}&limit=80`
          : `/tasks/${tid}/activity?brief=1&limit=80`;

      try {
        const [ovRes, actRes] = await Promise.all([
          api.get<TaskGraphOverview>(`/tasks/${tid}/graph?brief=1&intent_limit=60`, ac.signal),
          api.get<{ items: TaskActivityItem[] }>(actUrl, ac.signal),
        ]);
        if (ac.signal.aborted || selectedTaskIdRef.current !== tid) {
          return;
        }
        setTaskOverview(ovRes);
        setWorkerEdits((prev) => ({
          ...prev,
          [tid]: String(ovRes.task.max_workers),
        }));

        const incoming = actRes.items || [];
        if (incremental && maxActId > 0) {
          if (incoming.length > 0) {
            setTaskActivity((prev) => mergeActivityLists(incoming, prev, 150));
          }
        } else {
          setTaskActivity(mergeActivityLists(incoming, [], 150));
        }

        const tickerAct = incoming.find(
          (a) => a.worker && a.worker !== "operator" && a.kind !== "steer_queued"
        );
        if (tickerAct) {
          setLiveTaskTicker((prev) => ({
            ...prev,
            [tid]: {
              worker: tickerAct.worker || "agent",
              tool: tickerAct.tool || "",
              kind: tickerAct.kind || "activity",
              summary: tickerAct.summary || "",
              detail: tickerAct.detail || "",
              is_error: Boolean(tickerAct.is_error),
              ts: Number(tickerAct.created_at || 0),
            },
          }));
        }
      } catch {
        // ignore aborted or transient errors
      } finally {
        if (realtimeAbortRef.current === ac) {
          realtimeInFlightRef.current = false;
        }
      }
    },
    []
  );

  const loadTaskLoot = useCallback(async (tid: number, opts?: { force?: boolean }) => {
    const force = Boolean(opts?.force);
    if (lootInFlightRef.current && !force) {
      return;
    }
    if (lootAbortRef.current) {
      lootAbortRef.current.abort();
    }
    const ac = new AbortController();
    lootAbortRef.current = ac;
    lootInFlightRef.current = true;
    setLoadingLoot(true);

    try {
      const [findRes, rptRes] = await Promise.all([
        api.get<{ items: Finding[] }>(`/findings?task_id=${tid}&brief=1&limit=150`, ac.signal),
        api.get<{ items: ActionReport[] }>(`/reports?task_id=${tid}&limit=20`, ac.signal),
      ]);
      if (ac.signal.aborted || selectedTaskIdRef.current !== tid) {
        return;
      }
      const sortedFindings = [...(findRes.items || [])].sort((a, b) => {
        const sa = SEVERITY_ORDER[a.severity] ?? 0;
        const sb = SEVERITY_ORDER[b.severity] ?? 0;
        if (sa !== sb) return sb - sa;
        return b.id - a.id;
      });
      setTaskFindings(sortedFindings);
      setTaskReports(rptRes.items || []);
      setLiveFindingDelta(0);
      lootLoadedTaskRef.current = tid;
    } catch {
      // ignore aborted or transient errors
    } finally {
      if (lootAbortRef.current === ac) {
        lootInFlightRef.current = false;
        setLoadingLoot(false);
      }
    }
  }, []);

  const loadTaskConversation = useCallback(async (tid: number) => {
    try {
      const res = await api.post<{
        conversation: Conversation;
        messages: ConversationMessage[];
      }>(`/tasks/${tid}/conversation`, {});
      if (selectedTaskIdRef.current !== tid) return;
      setActiveConvId(res.conversation.id);
      setActiveConvAgent(res.conversation.agent_key || "dispatcher");
      setMessages(res.messages || []);
      setScrollTriggerToken((v) => v + 1);
    } catch {
      // ignore
    }
  }, []);

  // Load selected task data
  useEffect(() => {
    setWorkerFilter("all");
    setExpandedActivityIds({});
    setActivityDetailCache({});
    setLiveMilestones([]);
    setLiveFindingDelta(0);
    pendingSseActivitiesRef.current = [];
    lootLoadedTaskRef.current = null;
    if (selectedTaskId) {
      setTaskFindings([]);
      setTaskReports([]);
      void loadTaskRealtime(selectedTaskId);
      void loadTaskConversation(selectedTaskId);
    } else {
      if (realtimeAbortRef.current) realtimeAbortRef.current.abort();
      if (lootAbortRef.current) lootAbortRef.current.abort();
      realtimeInFlightRef.current = false;
      lootInFlightRef.current = false;
      setLoadingLoot(false);
      setTaskOverview(null);
      setTaskActivity([]);
      setTaskFindings([]);
      setTaskReports([]);
    }
  }, [selectedTaskId, loadTaskRealtime, loadTaskConversation]);

  // Lazy loot load ONLY when feedTab === "loot"
  useEffect(() => {
    if (
      selectedTaskId &&
      feedTab === "loot" &&
      lootLoadedTaskRef.current !== selectedTaskId
    ) {
      void loadTaskLoot(selectedTaskId, { force: true });
    }
  }, [selectedTaskId, feedTab, loadTaskLoot]);

  // Load global conversation messages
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
    api
      .get<{ items: ConversationMessage[] }>(`/conversations/${activeConvId}/messages`)
      .then((res) => {
        if (selectedTaskIdRef.current !== null) return;
        setMessages(res.items || []);
        setScrollTriggerToken((v) => v + 1);
      })
      .catch(() => {});
  }, [activeConvId, selectedTaskId]);

  // Real-time SSE-first incremental state engine (ZERO 3s /graph polling!)
  useEffect(() => {
    const flushSseBatch = () => {
      sseBatchFlushRef.current = null;
      const tickers = pendingSseTickersRef.current;
      const acts = pendingSseActivitiesRef.current;
      pendingSseTickersRef.current = {};
      pendingSseActivitiesRef.current = [];

      if (Object.keys(tickers).length > 0) {
        setLiveTaskTicker((prev) => ({ ...prev, ...tickers }));
      }
      if (acts.length > 0) {
        const curTid = selectedTaskIdRef.current;
        const matching = acts.filter((a) => a.task_id === curTid);
        if (matching.length > 0 && !liveStreamPausedRef.current) {
          setTaskActivity((prev) => mergeActivityLists(matching, prev, 150));
        }
      }
    };

    const unsub = subscribeEvents((ev) => {
      const evType = String(ev.type || "");
      const curTid = selectedTaskIdRef.current;

      if (evType === "task_status") {
        const tid = Number(ev.task_id || 0);
        const st = String(ev.status || "");
        const ts = Number(ev.ts || Math.floor(Date.now() / 1000));
        if (tid && st) {
          const wakesTask = st === "running" || st === "queued";
          setAllTasks((prev) =>
            prev.map((t) =>
              t.id === tid
                ? {
                    ...t,
                    status: st,
                    last_active_at: Math.max(t.last_active_at ?? 0, ts),
                    ...(wakesTask ? { archived: false, archived_at: null } : {}),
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
        const owner = String(ev.owner || "");
        const summaryText = String(ev.summary || "");
        const ts = Number(ev.ts || Math.floor(Date.now() / 1000));
        setTaskOverview((prev) => {
          if (!prev || prev.task.id !== tid) return prev;
          const idx = prev.intents.findIndex((it) => it.id === iid);
          let nextIntents: ExplorationNodeItem[];
          if (idx >= 0) {
            nextIntents = prev.intents.map((it) =>
              it.id === iid
                ? {
                    ...it,
                    state,
                    owner: owner || it.owner,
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
        });
        return;
      }

      if (evType === "finding_created" || evType === "finding_added") {
        const evTid = ev.task_id ? Number(ev.task_id) : null;
        if (curTid && (!evTid || evTid === curTid)) {
          const fid = Number(ev.finding_id || 0);
          const title = String(ev.title || "新发现候选项");
          const severity = String(ev.severity || "medium");
          const ts = Number(ev.ts || Math.floor(Date.now() / 1000));
          setLiveFindingDelta((d) => d + 1);
          if (fid > 0) {
            setLiveMilestones((prev) => {
              if (prev.some((m) => m.finding_id === fid)) return prev;
              return [...prev, { finding_id: fid, title, severity, ts }].slice(-20);
            });
          }
          if (feedTabRef.current === "loot") {
            void loadTaskLoot(curTid);
          }
        }
        return;
      }

      if (evType === "report_generated") {
        const evTid = ev.task_id ? Number(ev.task_id) : null;
        if (
          curTid &&
          feedTabRef.current === "loot" &&
          (!evTid || evTid === curTid)
        ) {
          void loadTaskLoot(curTid);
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
        pendingSseTickersRef.current[tid] = {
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
        pendingSseActivitiesRef.current.push({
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
          created_at: ts,
        });
      }

      if (sseBatchFlushRef.current === null) {
        sseBatchFlushRef.current = window.setTimeout(flushSseBatch, 300);
      }
    });

    return () => {
      unsub();
      if (sseBatchFlushRef.current !== null) {
        window.clearTimeout(sseBatchFlushRef.current);
        sseBatchFlushRef.current = null;
      }
    };
  }, [loadTaskLoot]);

  // Gentle 30s visibility-aware background reconciliation while inspecting a running task
  useEffect(() => {
    if (!selectedTaskId || liveStreamPaused) return;
    const status = selectedTask?.status;
    if (status !== "running" && status !== "settling") return;
    const timer = window.setInterval(() => {
      if (document.visibilityState !== "visible") return;
      void loadTaskRealtime(selectedTaskId, { incremental: true });
      void loadAllTasks();
    }, 30000);
    return () => window.clearInterval(timer);
  }, [selectedTaskId, selectedTask?.status, liveStreamPaused, loadTaskRealtime, loadAllTasks]);

  const handleTaskAction = async (tid: number, action: "pause" | "resume" | "stop") => {
    try {
      if (action === "resume") {
        await api.post(`/tasks/${tid}/continue`, { message: "" });
      } else {
        await api.post(`/tasks/${tid}/control`, { action });
      }
      notify(
        "info",
        action === "pause"
          ? `任务 #${tid} 已暂停`
          : action === "stop"
          ? `任务 #${tid} 已停止`
          : `任务 #${tid} 已唤醒并继续运行`
      );
      await loadAllTasks();
      if (selectedTaskId === tid) {
        void loadTaskRealtime(tid);
        void loadTaskConversation(tid);
      }
      onRefresh();
    } catch (err) {
      notify("error", err instanceof Error ? err.message : "操作失败");
    }
  };

  const handleContinueTask = async (tid: number, messageText?: string) => {
    if (continuingTask || sending) return;
    setContinuingTask(true);
    setShowMentions(false);
    try {
      const msg = (messageText ?? "").trim();
      const res = await api.post<{
        task: Task;
        previous_status: string;
        conversation: Conversation;
        user_message?: ConversationMessage | null;
        assistant_message?: ConversationMessage | null;
      }>(`/tasks/${tid}/continue`, {
        message: msg,
        agent_key: activeConvAgent,
        conversation_id: activeConvId,
      });
      if (messageText !== undefined && messageText.trim() === chatInput.trim()) {
        setChatInput("");
      }
      setContextRef(null);
      notify(
        "success",
        `任务 #${tid} 已由「${res.previous_status}」切回运行中并唤醒执行`
      );
      if (feedTab === "loot") setFeedTab("all");
      setScrollTriggerToken((v) => v + 1);
      await loadAllTasks();
      await loadTaskRealtime(tid, { incremental: true });
      await loadTaskConversation(tid);
      onRefresh();
    } catch (err) {
      notify("error", err instanceof Error ? err.message : "续跑任务失败");
    } finally {
      setContinuingTask(false);
    }
  };

  const handleSteerTargetSubmit = async (
    tid: number,
    target: SteerTargetInfo,
    rawMessage: string
  ) => {
    const trimmed = rawMessage.trim();
    if (!trimmed || sending || continuingTask) return;
    setSending(true);
    try {
      const res = await api.post<{
        delivered: boolean;
        activity_id?: number;
        worker?: string;
      }>(`/tasks/${tid}/intents/${target.intentId}/steer`, {
        message: trimmed,
      });
      if (res.delivered) {
        setChatInput("");
        setSteerTarget(null);
        setContextRef(null);
        if (feedTab === "loot" || feedTab === "stream") {
          setFeedTab("all");
        }
        const optAct: TaskActivityItem = {
          id: res.activity_id,
          task_id: tid,
          node_id: target.intentId,
          worker: res.worker || target.worker,
          kind: "steer_queued",
          tool: "steer",
          is_error: false,
          summary: trimmed,
          detail: trimmed,
          created_at: Math.floor(Date.now() / 1000),
        };
        setTaskActivity((prev) => mergeActivityLists([optAct], prev, 150));
        setScrollTriggerToken((v) => v + 1);
        notify("success", `已向 ${target.worker} (#${target.intentId}) 排入定向纠偏`);
      } else {
        setSteerTarget(null);
        setTaskSendMode("continue");
        notify(
          "info",
          `${target.worker} (#${target.intentId}) 已不在运行态，已切换为战略纠偏，按回车可同步广播活跃 Worker`
        );
      }
    } catch (err) {
      notify("error", err instanceof Error ? err.message : "定向纠偏失败");
    } finally {
      setSending(false);
    }
  };

  const handleSelectComposerAgent = async (nextAgentKey: string) => {
    if (!selectedTaskId) {
      setSelectedAgentKey(nextAgentKey);
      if (activeConvId) {
        try {
          await api.patch(`/conversations/${activeConvId}`, { agent_key: nextAgentKey });
          await loadGlobalConversations();
        } catch {
          // ignore
        }
      }
      return;
    }
    setActiveConvAgent(nextAgentKey);
    if (!activeConvId) return;
    try {
      await api.patch(`/conversations/${activeConvId}`, { agent_key: nextAgentKey });
      notify("info", `当前任务对话已切换协同专家：@${nextAgentKey}`);
    } catch (err) {
      notify("error", err instanceof Error ? err.message : "切换专家失败");
    }
  };

  const handleSaveTaskWorkers = async (taskId: number, explicitValue?: number) => {
    const parsed =
      explicitValue ?? Number.parseInt((workerEdits[taskId] ?? "").trim(), 10);
    if (!Number.isInteger(parsed) || parsed < 1 || parsed > 64) {
      notify("error", "并发 Worker 数需为 1–64 的整数");
      return;
    }
    setSavingTaskId(taskId);
    try {
      await api.patch<Task>(`/tasks/${taskId}`, { max_workers: parsed });
      notify("success", `任务 #${taskId} 并行数已更新为 ${parsed}`);
      setWorkersPopoverOpen(false);
      await loadAllTasks();
      if (selectedTaskId === taskId) {
        void loadTaskRealtime(taskId, { incremental: true });
      }
      onRefresh();
    } catch (err) {
      notify("error", err instanceof Error ? err.message : "更新并发数失败");
    } finally {
      setSavingTaskId(null);
    }
  };

  const handleBatchPauseRunning = async () => {
    const ids = allTasks.filter((t) => t.status === "running").map((t) => t.id);
    if (ids.length === 0) {
      notify("info", "当前没有运行中任务");
      return;
    }
    setBatchBusy(true);
    try {
      const res = await api.post<{ ok_ids: number[]; errors: unknown[] }>(
        "/tasks/control/batch",
        { ids, action: "pause" }
      );
      notify("success", `已暂停 ${res.ok_ids?.length ?? 0} 个运行中任务`);
      await loadAllTasks();
      onRefresh();
    } catch (err) {
      notify("error", err instanceof Error ? err.message : "批量暂停失败");
    } finally {
      setBatchBusy(false);
    }
  };

  const submitGoalText = useCallback(
    async (tid: number, summaryText: string) => {
      if (!summaryText.trim()) return;
      setAddingGoal(true);
      try {
        await api.post(`/tasks/${tid}/goals`, { summary: summaryText.trim() });
        setNewGoalText("");
        notify("success", `已为任务 #${tid} 追加目标并唤醒运行`);
        await loadAllTasks();
        await loadTaskRealtime(tid, { incremental: true });
        onRefresh();
      } catch (err) {
        notify("error", err instanceof Error ? err.message : "追加目标失败");
      } finally {
        setAddingGoal(false);
      }
    },
    [loadAllTasks, loadTaskRealtime, onRefresh, notify]
  );

  const handleAddGoalAndRevive = useCallback(
    async (e: FormEvent) => {
      e.preventDefault();
      const tid = selectedTaskIdRef.current;
      if (!tid || !newGoalText.trim()) return;
      await submitGoalText(tid, newGoalText.trim());
    },
    [newGoalText, submitGoalText]
  );

  const handleRerunBlockedIntents = useCallback(async () => {
    const tid = selectedTaskIdRef.current;
    if (!tid) return;
    try {
      const res = await api.post<{ rerun_count: number }>(
        `/tasks/${tid}/intents/rerun-blocked`,
        {}
      );
      notify("success", `已重排队 ${res.rerun_count} 条阻塞意图`);
      await loadTaskRealtime(tid);
    } catch (err) {
      notify("error", err instanceof Error ? err.message : "操作失败");
    }
  }, [loadTaskRealtime, notify]);

  const handleRerunSingleIntent = useCallback(
    async (intentId: number) => {
      const tid = selectedTaskIdRef.current;
      if (!tid) return;
      try {
        await api.post(`/tasks/${tid}/intents/${intentId}/rerun`, {});
        notify("success", `意图 #${intentId} 已重新入队`);
        await loadTaskRealtime(tid);
      } catch (err) {
        notify("error", err instanceof Error ? err.message : "重排队失败");
      }
    },
    [loadTaskRealtime, notify]
  );

  const handleStopSingleIntent = useCallback(
    async (intentId: number) => {
      const tid = selectedTaskIdRef.current;
      if (!tid) return;
      try {
        const res = await api.post<{ stopped: boolean }>(
          `/tasks/${tid}/intents/${intentId}/stop`,
          {}
        );
        if (res.stopped) {
          notify("info", `已发送终止信号给意图 #${intentId}`);
        } else {
          notify("info", `意图 #${intentId} 当前已不在运行态`);
        }
        await loadTaskRealtime(tid, { incremental: true });
      } catch (err) {
        notify("error", err instanceof Error ? err.message : "终止失败");
      }
    },
    [loadTaskRealtime, notify]
  );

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

  const handleRetestInline = useCallback(
    async (findingId: number) => {
      setRetestingFid(findingId);
      try {
        const res = await api.post<{ verdict: string; summary: string }>(
          `/findings/${findingId}/retests`,
          { note: "控制台发起实时复测，完整明文验证可用性" }
        );
        notify("success", `漏洞 #${findingId} 复测结论：${res.verdict || "completed"}`);
        const tid = selectedTaskIdRef.current;
        if (tid) {
          await loadTaskLoot(tid, { force: true });
        }
        onRefresh();
      } catch (err) {
        notify("error", err instanceof Error ? err.message : "复测失败");
      } finally {
        setRetestingFid(null);
      }
    },
    [loadTaskLoot, onRefresh, notify]
  );

  const handleGenerateTaskLootReport = useCallback(async () => {
    const tid = selectedTaskIdRef.current;
    if (!tid) return;
    setGenReportBusy(true);
    try {
      const rpt = await api.post<ActionReport>("/reports/generate", {
        task_id: tid,
        retest_candidates: true,
        max_retests: 5,
      });
      notify("success", `已生成明文战利品简报「${rpt.title}」`);
      await loadTaskLoot(tid, { force: true });
      onRefresh();
    } catch (err) {
      notify("error", err instanceof Error ? err.message : "生成战利品简报失败");
    } finally {
      setGenReportBusy(false);
    }
  }, [loadTaskLoot, onRefresh, notify]);

  const handleSetTaskArchived = useCallback(
    async (tid: number, nextArchived: boolean) => {
      const archTs = nextArchived ? Math.floor(Date.now() / 1000) : null;
      setAllTasks((prev) =>
        prev.map((t) =>
          t.id === tid
            ? { ...t, archived: nextArchived, archived_at: archTs }
            : t
        )
      );
      try {
        const updated = await api.patch<Task>(`/tasks/${tid}`, {
          archived: nextArchived,
        });
        if (updated && typeof updated.id === "number") {
          setAllTasks((prev) =>
            prev.map((t) => (t.id === tid ? updated : t))
          );
        }
        notify(
          "info",
          nextArchived ? `任务 #${tid} 已归档` : `任务 #${tid} 已取消归档`
        );
        onRefresh();
      } catch (err) {
        await loadAllTasks();
        notify("error", err instanceof Error ? err.message : "更新归档状态失败");
      }
    },
    [loadAllTasks, onRefresh, notify]
  );

  const handleSetConvArchived = useCallback(
    async (convId: number, nextArchived: boolean) => {
      const archTs = nextArchived ? Math.floor(Date.now() / 1000) : null;
      setConversations((prev) =>
        prev.map((c) =>
          c.id === convId
            ? { ...c, archived: nextArchived, archived_at: archTs }
            : c
        )
      );
      try {
        await api.patch<{ ok: boolean; conversation?: Conversation }>(
          `/conversations/${convId}`,
          { archived: nextArchived }
        );
        await loadGlobalConversations();
        notify("info", nextArchived ? "对话已归档" : "对话已取消归档");
        onRefresh();
      } catch (err) {
        await loadGlobalConversations();
        notify("error", err instanceof Error ? err.message : "更新归档状态失败");
      }
    },
    [loadGlobalConversations, onRefresh, notify]
  );

  const handleExecuteSlashAction = useCallback(
    async (rawCommand: string): Promise<boolean> => {
      const trimmed = rawCommand.trim();
      const [cmd, ...rest] = trimmed.split(/\s+/);
      const arg = rest.join(" ").trim();
      const tid = selectedTaskIdRef.current;

      if (cmd === "/archive") {
        setChatInput("");
        const curTask = selectedTaskRef.current;
        if (curTask) {
          await handleSetTaskArchived(curTask.id, !curTask.archived);
          return true;
        }
        const curConv = activeGlobalConvRef.current;
        if (curConv) {
          await handleSetConvArchived(curConv.id, !curConv.archived);
          return true;
        }
        return false;
      }

      if (!tid) return false;

      if (cmd === "/pause") {
        await handleTaskAction(tid, "pause");
        return true;
      }
      if (cmd === "/resume") {
        await handleTaskAction(tid, "resume");
        return true;
      }
      if (cmd === "/stop") {
        await handleTaskAction(tid, "stop");
        return true;
      }
      if (cmd === "/rerun") {
        await handleRerunBlockedIntents();
        return true;
      }
      if (cmd === "/report") {
        setFeedTab("loot");
        await handleGenerateTaskLootReport();
        return true;
      }
      if (cmd === "/goal" && arg) {
        setChatInput("");
        await submitGoalText(tid, arg);
        return true;
      }
      if (cmd === "/workers" && arg) {
        const n = Number.parseInt(arg, 10);
        setChatInput("");
        await handleSaveTaskWorkers(tid, n);
        return true;
      }
      return false;
    },
    [
      handleRerunBlockedIntents,
      handleGenerateTaskLootReport,
      submitGoalText,
      handleSetTaskArchived,
      handleSetConvArchived,
    ]
  );

  const startNewGlobalChat = () => {
    setSelectedTaskId(null);
    setActiveConvId(null);
    setMessages([]);
    setPeekDrawer(null);
    setSteerTarget(null);
    setContextRef(null);
    setMobileSidebarOpen(false);
    setTimeout(() => textareaRef.current?.focus(), 40);
  };

  const deleteGlobalConversation = async (convId: number) => {
    try {
      await api.del(`/conversations/${convId}`);
      if (activeConvId === convId) {
        setActiveConvId(null);
        setMessages([]);
      }
      await loadGlobalConversations();
      notify("info", "对话已删除");
    } catch (err) {
      notify("error", err instanceof Error ? err.message : "删除会话失败");
    }
  };

  const sendMessage = async (textOverride?: string) => {
    const content = (textOverride ?? chatInput).trim();
    if (!content || sending || continuingTask) return;
    setSending(true);
    setShowMentions(false);

    try {
      let convId = activeConvId;
      if (!convId) {
        if (selectedTaskId) {
          const ens = await api.post<{ conversation: Conversation }>(
            `/tasks/${selectedTaskId}/conversation`,
            { agent_key: activeConvAgent }
          );
          convId = ens.conversation.id;
          setActiveConvId(convId);
        } else {
          const conv = await api.post<Conversation>("/conversations", {
            title: content.slice(0, 28),
            agent_key: selectedAgentKey,
          });
          convId = conv.id;
          skipNextConvMsgFetchRef.current = convId;
          setActiveConvId(convId);
        }
      }

      const optimisticUser: ConversationMessage = {
        id: Date.now(),
        conversation_id: convId,
        role: "user",
        content,
        created_at: Math.floor(Date.now() / 1000),
      };
      setMessages((prev) => [...prev, optimisticUser]);
      if (!textOverride) setChatInput("");
      setContextRef(null);
      if (selectedTaskId && (feedTab === "loot" || feedTab === "stream")) {
        setFeedTab("chat");
      }
      setScrollTriggerToken((v) => v + 1);

      const optNow = Math.floor(Date.now() / 1000);
      if (selectedTaskId) {
        setAllTasks((prev) =>
          prev.map((t) =>
            t.id === selectedTaskId
              ? {
                  ...t,
                  archived: false,
                  archived_at: null,
                  updated_at: Math.max(t.updated_at || 0, optNow),
                  last_active_at: Math.max(t.last_active_at || 0, optNow),
                }
              : t
          )
        );
      } else {
        setConversations((prev) =>
          prev.map((c) =>
            c.id === convId
              ? {
                  ...c,
                  archived: false,
                  archived_at: null,
                  updated_at: Math.max(c.updated_at || 0, optNow),
                }
              : c
          )
        );
      }

      const res = await api.post<{
        user_message: ConversationMessage;
        assistant_message: ConversationMessage;
        tool_calls?: ToolTraceEntry[];
      }>(`/conversations/${convId}/messages`, { content });

      setMessages((prev) => [
        ...prev.filter((m) => m.id !== optimisticUser.id),
        res.user_message,
        {
          ...res.assistant_message,
          tool_calls: res.tool_calls || res.assistant_message.tool_calls || [],
        },
      ]);
      setScrollTriggerToken((v) => v + 1);
      if (selectedTaskId) {
        void loadAllTasks();
        void loadTaskRealtime(selectedTaskId, { incremental: true });
      } else {
        void loadGlobalConversations();
      }
      onRefresh();
    } catch (err) {
      notify("error", err instanceof Error ? err.message : "发送失败");
    } finally {
      setSending(false);
    }
  };

  const handleComposerSubmit = async () => {
    const raw = chatInput.trim();
    if (!raw || sending || continuingTask) return;

    if (raw.startsWith("/")) {
      const handled = await handleExecuteSlashAction(raw);
      if (handled) return;
    }

    const fullPayload = contextRef ? `${contextRef.prefixText}\n${raw}` : raw;

    if (selectedTask && steerTarget) {
      await handleSteerTargetSubmit(selectedTask.id, steerTarget, fullPayload);
      return;
    }

    if (selectedTask && taskSendMode === "continue") {
      await handleContinueTask(selectedTask.id, fullPayload);
      return;
    }

    await sendMessage(fullPayload);
    if (!steerTarget) setChatInput("");
  };

  const triggerMentionQuery = useCallback(async (query: string) => {
    try {
      const res = await api.get<{ items: MentionItem[] }>(
        `/chat/mentions?q=${encodeURIComponent(query)}&limit=8`
      );
      const list = res.items || [];
      setMentions(list);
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
    [taskOverview]
  );

  const handleTargetWorker = useCallback((target: SteerTargetInfo) => {
    setSteerTarget(target);
    setTimeout(() => textareaRef.current?.focus(), 30);
  }, []);

  const handleAttachContext = useCallback((ctx: ComposerContextRef) => {
    setContextRef(ctx);
    if (ctx.kind === "goal") {
      setTaskSendMode("continue");
    }
    setTimeout(() => textareaRef.current?.focus(), 30);
  }, []);

  const searchNeedle = threadSearch.trim().toLowerCase();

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

  const toggleSidebar = () => {
    if (typeof window !== "undefined" && window.innerWidth >= 1024) {
      setDesktopSidebarOpen((v) => !v);
    } else {
      setMobileSidebarOpen((v) => !v);
    }
  };

  // Single unified truth for selected task finding count across tabs
  const selectedTaskFindingTotal = selectedTask
    ? taskFindings.length > 0
      ? taskFindings.length
      : (summary?.tasks.findings_by_task?.[String(selectedTask.id)]?.total ?? 0) +
        liveFindingDelta
    : 0;

  const sidebarBody = (
    <div className="flex flex-col h-full min-h-0">
      <div className="p-2.5 border-b border-slate-200 dark:border-slate-800 space-y-2 shrink-0">
        <div className="flex items-center gap-1.5">
          <button
            type="button"
            onClick={() => {
              setDispatchOpen(true);
              setMobileSidebarOpen(false);
            }}
            className="flex-1 sg-btn-primary text-xs py-1.5 px-2.5"
          >
            <Plus className="w-3.5 h-3.5" />
            <span>新建任务</span>
          </button>
          <button
            type="button"
            onClick={startNewGlobalChat}
            className="sg-btn-secondary text-xs py-1.5 px-2.5"
            title="新建全局 Bot 对话"
          >
            <MessageSquarePlus className="w-3.5 h-3.5" />
            <span>新对话</span>
          </button>
        </div>

        <div className="relative">
          <Search className="w-3.5 h-3.5 text-slate-400 absolute left-2.5 top-2" />
          <input
            type="text"
            className="sg-input pl-8 pr-2.5 py-1 text-xs"
            placeholder="搜索对话或任务..."
            value={threadSearch}
            onChange={(e) => setThreadSearch(e.target.value)}
          />
        </div>
      </div>

      <div className="px-2 py-2 border-b border-slate-200/70 dark:border-slate-800/70 flex items-center gap-1 flex-wrap shrink-0">
        {(
          [
            { key: "all", label: "全部" },
            { key: "running", label: "运行" },
            { key: "chat", label: "对话" },
            { key: "task", label: "任务" },
            { key: "archived", label: `已归档 (${archivedCount})` },
          ] as const
        ).map((chip) => (
          <button
            key={chip.key}
            type="button"
            data-testid={`thread-filter-${chip.key}`}
            onClick={() => setThreadFilter(chip.key)}
            className={`px-2 py-0.5 rounded text-[10.5px] font-medium tabular-nums transition-colors ${
              threadFilter === chip.key
                ? "bg-[#1A1917] text-[#FAF8F4] dark:bg-[#F3EFE6] dark:text-[#141311]"
                : "text-slate-500 dark:text-slate-400 hover:bg-[#EEEAE0]/80 dark:hover:bg-[#1E1D1A]"
            }`}
          >
            {chip.label}
          </button>
        ))}
      </div>

      <div className="flex-1 overflow-y-auto px-2 py-2 space-y-0.5 min-h-0" data-testid="unified-thread-list">
        {filteredThreads.length === 0 ? (
          threadFilter === "archived" ? (
            <div className="py-8 px-2 text-center text-[11px] text-slate-400">
              {searchNeedle ? "无匹配归档会话或任务" : "暂无已归档会话或任务"}
            </div>
          ) : threadFilter === "running" ? (
            <div className="py-8 px-2 text-center text-[11px] text-slate-400">
              当前暂无运行中任务
            </div>
          ) : (
            <button
              type="button"
              onClick={startNewGlobalChat}
              className={`w-full px-2.5 py-2 rounded-lg text-left text-xs transition-colors ${
                selectedTaskId === null && activeConvId === null
                  ? "bg-[#E9E4DA] dark:bg-[#24221F] text-slate-900 dark:text-[#F3EFE6] font-medium"
                  : "text-slate-500 dark:text-slate-400 hover:bg-[#EEEAE0]/70 dark:hover:bg-[#1E1D1A]"
              }`}
            >
              {searchNeedle
                ? "无匹配对话或任务"
                : loadingTasks
                ? "加载线程中..."
                : "开始新对话 · 全局总控"}
            </button>
          )
        ) : (
          filteredThreads.map((u) => {
            if (u.kind === "conv") {
              const c = u.conv;
              const active = selectedTaskId === null && activeConvId === c.id;
              return (
                <div
                  key={u.key}
                  data-testid={`thread-item-conv-${c.id}`}
                  data-work-ts={u.workTs}
                  className={`group relative rounded-lg px-2.5 py-2 transition-colors ${
                    active
                      ? "bg-[#E9E4DA] dark:bg-[#24221F] text-slate-900 dark:text-[#F3EFE6]"
                      : "text-slate-700 dark:text-slate-300 hover:bg-[#EEEAE0]/70 dark:hover:bg-[#1E1D1A]"
                  }`}
                >
                  <button
                    type="button"
                    onClick={() => {
                      setSelectedTaskId(null);
                      setActiveConvId(c.id);
                      setSelectedAgentKey(c.agent_key || "dispatcher");
                      setPeekDrawer(null);
                      setSteerTarget(null);
                      setContextRef(null);
                      setMobileSidebarOpen(false);
                    }}
                    className="w-full min-w-0 text-left block"
                  >
                    <div className="flex items-center gap-1.5 min-w-0">
                      <MessageSquare className="w-3 h-3 text-slate-400 shrink-0" />
                      <span className="text-xs font-medium truncate flex-1">
                        {c.title}
                      </span>
                      <span className="text-[10px] font-mono tabular-nums text-slate-400 shrink-0 group-hover:opacity-0 group-focus-within:opacity-0 transition-opacity">
                        {u.workTs > 0 ? formatTimeAgo(u.workTs) : ""}
                      </span>
                    </div>
                    <div className="pl-[18px] mt-0.5 text-[10.5px] text-slate-400 truncate">
                      @{c.agent_key || "dispatcher"} · 全局对话
                      {c.archived ? " · 已归档" : ""}
                    </div>
                  </button>

                  <div
                    className={`absolute right-1.5 top-1.5 flex items-center gap-0.5 rounded px-0.5 opacity-0 pointer-events-none group-hover:opacity-100 group-hover:pointer-events-auto group-focus-within:opacity-100 group-focus-within:pointer-events-auto focus-within:opacity-100 transition-opacity ${
                      active
                        ? "bg-[#E9E4DA] dark:bg-[#24221F]"
                        : "bg-[#EEEAE0] dark:bg-[#1E1D1A]"
                    }`}
                  >
                    <button
                      type="button"
                      onClick={(e) => {
                        e.stopPropagation();
                        void handleSetConvArchived(c.id, !c.archived);
                      }}
                      className="p-1 rounded text-slate-400 hover:text-slate-900 dark:hover:text-slate-100 transition-colors"
                      title={c.archived ? "取消归档对话" : "归档对话"}
                      aria-label={
                        c.archived
                          ? `取消归档对话 ${c.title}`
                          : `归档对话 ${c.title}`
                      }
                    >
                      {c.archived ? (
                        <ArchiveRestore className="w-3 h-3" />
                      ) : (
                        <Archive className="w-3 h-3" />
                      )}
                    </button>
                    <button
                      type="button"
                      onClick={(e) => {
                        e.stopPropagation();
                        void deleteGlobalConversation(c.id);
                      }}
                      className="p-1 rounded text-slate-400 hover:text-rose-500 transition-colors"
                      title="删除对话"
                      aria-label={`删除对话 ${c.title}`}
                    >
                      <Trash2 className="w-3 h-3" />
                    </button>
                  </div>
                </div>
              );
            }

            const t = u.task;
            const active = selectedTaskId === t.id;
            const fStat = summary?.tasks.findings_by_task?.[String(t.id)];
            const tk = liveTaskTicker[t.id];
            const isRunning = t.status === "running" || t.status === "settling";
            return (
              <div
                key={u.key}
                data-testid={`thread-item-task-${t.id}`}
                data-work-ts={u.workTs}
                className={`group relative rounded-lg px-2.5 py-2 transition-colors ${
                  active
                    ? "bg-[#E9E4DA] dark:bg-[#24221F] text-slate-900 dark:text-[#F3EFE6]"
                    : "text-slate-700 dark:text-slate-300 hover:bg-[#EEEAE0]/70 dark:hover:bg-[#1E1D1A]"
                }`}
              >
                <button
                  type="button"
                  onClick={() => selectTask(t.id, t.status)}
                  className="w-full min-w-0 text-left block"
                >
                  <div className="flex items-center gap-1.5 min-w-0">
                    <span
                      className={`w-1.5 h-1.5 rounded-full shrink-0 ${taskStatusDotClass(
                        t.status
                      )}`}
                    />
                    <span className="text-xs font-medium truncate flex-1">
                      #{t.id} {t.title}
                    </span>
                    <span className="text-[10px] font-mono tabular-nums text-slate-400 shrink-0 group-hover:opacity-0 group-focus-within:opacity-0 transition-opacity">
                      {u.workTs > 0 ? formatTimeAgo(u.workTs) : ""}
                    </span>
                  </div>
                  <div className="pl-3 mt-0.5 text-[10.5px] truncate">
                    {isRunning && tk ? (
                      <span className="font-mono text-emerald-700 dark:text-emerald-300">
                        {tk.worker} · {tk.tool || tk.kind}
                      </span>
                    ) : (
                      <span className="text-slate-400 tabular-nums font-mono">
                        第{t.round_no}轮 · {t.max_workers}W
                        {fStat && fStat.total > 0 ? ` · ${fStat.total}发现` : ""}
                        {t.archived ? " · 已归档" : ""}
                      </span>
                    )}
                  </div>
                </button>

                <div
                  className={`absolute right-1.5 top-1.5 flex items-center gap-0.5 rounded px-0.5 opacity-0 pointer-events-none group-hover:opacity-100 group-hover:pointer-events-auto group-focus-within:opacity-100 group-focus-within:pointer-events-auto focus-within:opacity-100 transition-opacity ${
                    active
                      ? "bg-[#E9E4DA] dark:bg-[#24221F]"
                      : "bg-[#EEEAE0] dark:bg-[#1E1D1A]"
                  }`}
                >
                  <button
                    type="button"
                    onClick={(e) => {
                      e.stopPropagation();
                      void handleSetTaskArchived(t.id, !t.archived);
                    }}
                    className="p-1 rounded text-slate-400 hover:text-slate-900 dark:hover:text-slate-100 transition-colors"
                    title={t.archived ? "取消归档任务" : "归档任务"}
                    aria-label={
                      t.archived
                        ? `取消归档任务 #${t.id}`
                        : `归档任务 #${t.id}`
                    }
                  >
                    {t.archived ? (
                      <ArchiveRestore className="w-3 h-3" />
                    ) : (
                      <Archive className="w-3 h-3" />
                    )}
                  </button>
                </div>
              </div>
            );
          })
        )}
      </div>

      <div className="p-2.5 border-t border-slate-200 dark:border-slate-800 shrink-0">
        <button
          type="button"
          onClick={() => {
            setTasksDrawerOpen(true);
            setMobileSidebarOpen(false);
            void loadAllTasks();
          }}
          className="w-full sg-btn-secondary text-xs py-1.5 justify-between px-2.5"
        >
          <span className="flex items-center gap-1.5">
            <Layers className="w-3.5 h-3.5" />
            <span>任务队列与并行管理</span>
          </span>
          <span className="font-mono text-[11px] text-slate-400">
            ({missionTasks.length})
          </span>
        </button>
      </div>
    </div>
  );

  const quickPrompts = selectedTask
    ? [
        "盘点本任务已发现的可用战利品并用完整明文汇报",
        "对当前最高危候选进行实测复验并生成明文战利品简报",
        "换个突破方向继续深挖，优先复用脚本库",
        "总结当前覆盖进度与下一步高价值目标",
      ]
    : [
        "盘点当前待处理高价值资产并按风险排序",
        "把最新可用战利品全部明文复测并生成人话简报",
        "派发任务排查 API 与微服务分类资产",
        "复盘近期工具调用并提出自我进化建议",
      ];

  const selectedBadge = selectedTask
    ? TASK_STATUS_BADGE[selectedTask.status] || TASK_STATUS_BADGE.stopped
    : null;

  const sortedRunningWorkerWeightIntents = useMemo(() => {
    return [...runningIntents].sort((a, b) => {
      const wa = workerOrderWeight(a.owner || "worker");
      const wb = workerOrderWeight(b.owner || "worker");
      if (wa !== wb) return wa - wb;
      return b.id - a.id;
    });
  }, [runningIntents]);

  return (
    <div className="flex-1 min-h-0 flex relative overflow-hidden">
      {/* Desktop Collapsible Thread Sidebar */}
      {desktopSidebarOpen && (
        <aside className="hidden lg:flex w-[248px] xl:w-[264px] shrink-0 flex-col border-r border-slate-200 dark:border-slate-800 bg-[#F6F3EC]/80 dark:bg-[#141311] min-h-0">
          {sidebarBody}
        </aside>
      )}

      {/* Mobile Slide-Over Thread Sidebar */}
      {mobileSidebarOpen && (
        <div className="fixed inset-0 z-40 flex lg:hidden">
          <div
            className="fixed inset-0 bg-[#11100F]/55"
            onClick={() => setMobileSidebarOpen(false)}
          />
          <aside className="relative z-10 w-[280px] max-w-[84vw] h-full bg-[#F6F3EC] dark:bg-[#141311] border-r border-slate-200 dark:border-slate-800 flex flex-col">
            {sidebarBody}
          </aside>
        </div>
      )}

      {/* Main Mission Workspace */}
      <div className="flex-1 min-w-0 min-h-0 flex flex-col bg-[#FCFBF8] dark:bg-[#171614]">
        {/* Spacious Single-Row Top Bar */}
        <div className="h-12 px-3 sm:px-5 border-b border-slate-200/80 dark:border-slate-800/80 flex items-center justify-between gap-2 shrink-0">
          <div className="flex items-center gap-2 min-w-0 flex-1">
            <button
              type="button"
              onClick={toggleSidebar}
              className="p-1.5 rounded-lg text-slate-500 hover:text-slate-900 dark:text-slate-400 dark:hover:text-slate-100 hover:bg-[#EEEAE0] dark:hover:bg-[#22201D] transition-colors shrink-0"
              aria-label="切换对话与任务边栏"
              title="切换边栏"
            >
              <PanelLeft className="w-4 h-4" />
            </button>

            <div className="flex items-center gap-2 min-w-0 flex-1">
              <h1
                data-testid="command-header-title"
                className="text-sm font-semibold text-slate-900 dark:text-[#F3EFE6] truncate"
                title={
                  selectedTask
                    ? `#${selectedTask.id} ${selectedTask.title}`
                    : activeGlobalConv?.title || "新对话"
                }
              >
                {selectedTask
                  ? `#${selectedTask.id} ${selectedTask.title}`
                  : activeGlobalConv
                  ? activeGlobalConv.title
                  : "新对话"}
              </h1>

              {selectedTask && selectedBadge ? (
                <span className="hidden sm:inline-flex items-center gap-1.5 shrink-0">
                  <span
                    className={`px-1.5 py-0.5 rounded border text-[10.5px] ${selectedBadge.cls}`}
                  >
                    {selectedBadge.label}
                  </span>
                  <span className="text-[11px] font-mono text-slate-400 tabular-nums">
                    第{selectedTask.round_no}轮
                    {taskOverview
                      ? ` · 覆盖${taskOverview.coverage.coverage_pct.toFixed(1)}%`
                      : ""}
                  </span>
                </span>
              ) : (
                <span className="hidden sm:inline-flex items-center px-2 py-0.5 rounded-full bg-[#EEEAE0] dark:bg-[#24221F] text-[11px] text-slate-600 dark:text-slate-300 shrink-0">
                  @{currentChatAgent?.name || selectedAgentKey}
                </span>
              )}
            </div>
          </div>

          <div className="flex items-center gap-1.5 shrink-0">
            {selectedTask ? (
              <>
                {(selectedTask.status === "running" ||
                  selectedTask.status === "settling") && (
                  <>
                    <button
                      type="button"
                      onClick={() => void handleTaskAction(selectedTask.id, "pause")}
                      className="sg-btn-secondary text-xs py-1 px-2 text-amber-700 dark:text-amber-300"
                    >
                      <Pause className="w-3.5 h-3.5" />
                      <span className="hidden sm:inline">暂停</span>
                    </button>
                    <button
                      type="button"
                      onClick={() => void handleTaskAction(selectedTask.id, "stop")}
                      className="sg-btn-secondary text-xs py-1 px-2 text-rose-600 dark:text-rose-300"
                      title="停止任务"
                      aria-label="停止任务"
                    >
                      <Square className="w-3.5 h-3.5" />
                    </button>
                  </>
                )}

                {selectedTask.status === "queued" && (
                  <button
                    type="button"
                    onClick={() => void handleTaskAction(selectedTask.id, "stop")}
                    className="sg-btn-secondary text-xs py-1 px-2 text-rose-600 dark:text-rose-300"
                    title="停止排队任务"
                    aria-label="停止排队任务"
                  >
                    <Square className="w-3.5 h-3.5" />
                  </button>
                )}

                {selectedTask.status === "paused" && (
                  <>
                    <button
                      type="button"
                      disabled={continuingTask}
                      onClick={() => void handleContinueTask(selectedTask.id)}
                      className="sg-btn-primary text-xs py-1 px-2.5"
                    >
                      <Play className="w-3.5 h-3.5" />
                      <span className="hidden sm:inline">
                        {continuingTask ? "唤醒中..." : "继续"}
                      </span>
                    </button>
                    <button
                      type="button"
                      onClick={() => void handleTaskAction(selectedTask.id, "stop")}
                      className="sg-btn-secondary text-xs py-1 px-2 text-rose-600 dark:text-rose-300"
                      title="停止任务"
                      aria-label="停止任务"
                    >
                      <Square className="w-3.5 h-3.5" />
                    </button>
                  </>
                )}

                {(selectedTask.status === "completed" ||
                  selectedTask.status === "stopped" ||
                  selectedTask.status === "failed" ||
                  selectedTask.status === "timeout") && (
                  <button
                    type="button"
                    disabled={continuingTask}
                    onClick={() => void handleContinueTask(selectedTask.id)}
                    className="sg-btn-primary text-xs py-1 px-2.5"
                  >
                    <RotateCcw className="w-3.5 h-3.5" />
                    <span className="hidden sm:inline">
                      {continuingTask ? "重启中..." : "重启续跑"}
                    </span>
                  </button>
                )}

                {/* Concurrency Popover Chip */}
                <div className="relative">
                  <button
                    type="button"
                    onClick={() => setWorkersPopoverOpen((o) => !o)}
                    className="sg-btn-secondary text-xs py-1 px-2 font-mono tabular-nums"
                    title="调整并发 Worker 数"
                  >
                    {selectedTask.max_workers}W
                  </button>
                  {workersPopoverOpen && (
                    <div className="absolute right-0 top-full mt-1.5 w-52 sg-card p-3 shadow-xl z-30 space-y-2">
                      <div className="text-xs font-semibold text-slate-800 dark:text-slate-100">
                        并发 Worker 数量 (1–64)
                      </div>
                      <div className="flex gap-1.5">
                        <input
                          type="number"
                          min={1}
                          max={64}
                          aria-label="任务并发 Worker 数"
                          className="sg-input py-1 px-2 text-xs tabular-nums flex-1"
                          value={
                            workerEdits[selectedTask.id] ??
                            String(selectedTask.max_workers)
                          }
                          onChange={(e) =>
                            setWorkerEdits((prev) => ({
                              ...prev,
                              [selectedTask.id]: e.target.value,
                            }))
                          }
                        />
                        <button
                          type="button"
                          disabled={savingTaskId === selectedTask.id}
                          onClick={() => void handleSaveTaskWorkers(selectedTask.id)}
                          className="sg-btn-primary text-xs py-1 px-2.5"
                        >
                          {savingTaskId === selectedTask.id ? "..." : "应用"}
                        </button>
                      </div>
                    </div>
                  )}
                </div>

                {/* Goals / Intents Focus Drawer Toggle */}
                <button
                  type="button"
                  onClick={() =>
                    setPeekDrawer((p) =>
                      p?.mode === "goals" ? null : { mode: "goals" }
                    )
                  }
                  className={`inline-flex items-center gap-1.5 rounded-lg px-2.5 py-1 text-xs font-medium border transition-colors ${
                    peekDrawer !== null
                      ? "bg-[#1A1917] text-[#FAF8F4] border-[#1A1917] dark:bg-[#F3EFE6] dark:text-[#141311] dark:border-[#F3EFE6]"
                      : "border-slate-200 dark:border-slate-700 bg-[#FCFBF8] dark:bg-[#22201D] text-slate-700 dark:text-slate-200 hover:bg-slate-100 dark:hover:bg-[#2C2925]"
                  }`}
                  title="打开目标与探索意图抽屉"
                >
                  <ListChecks className="w-3.5 h-3.5" />
                  <span className="hidden md:inline">目标与意图</span>
                </button>

                <button
                  type="button"
                  data-testid="topbar-archive-btn"
                  onClick={() =>
                    void handleSetTaskArchived(
                      selectedTask.id,
                      !selectedTask.archived
                    )
                  }
                  className="sg-btn-secondary text-xs py-1 px-2"
                  title={selectedTask.archived ? "取消归档当前任务" : "归档当前任务"}
                  aria-label={
                    selectedTask.archived ? "取消归档当前任务" : "归档当前任务"
                  }
                >
                  {selectedTask.archived ? (
                    <ArchiveRestore className="w-3.5 h-3.5" />
                  ) : (
                    <Archive className="w-3.5 h-3.5" />
                  )}
                  <span className="hidden xl:inline">
                    {selectedTask.archived ? "恢复" : "归档"}
                  </span>
                </button>
              </>
            ) : (
              <>
                {activeGlobalConv && (
                  <button
                    type="button"
                    data-testid="topbar-archive-btn"
                    onClick={() =>
                      void handleSetConvArchived(
                        activeGlobalConv.id,
                        !activeGlobalConv.archived
                      )
                    }
                    className="sg-btn-secondary text-xs py-1 px-2"
                    title={
                      activeGlobalConv.archived
                        ? "取消归档当前对话"
                        : "归档当前对话"
                    }
                    aria-label={
                      activeGlobalConv.archived
                        ? "取消归档当前对话"
                        : "归档当前对话"
                    }
                  >
                    {activeGlobalConv.archived ? (
                      <ArchiveRestore className="w-3.5 h-3.5" />
                    ) : (
                      <Archive className="w-3.5 h-3.5" />
                    )}
                    <span className="hidden xl:inline">
                      {activeGlobalConv.archived ? "恢复" : "归档"}
                    </span>
                  </button>
                )}

                {runningTasks.length > 0 && (
                  <div className="relative">
                    <button
                      type="button"
                      onClick={() => setRunningPopoverOpen((o) => !o)}
                      className="inline-flex items-center gap-1.5 px-2.5 py-1 rounded-full text-xs font-medium bg-emerald-500/12 text-emerald-700 dark:text-emerald-300 border border-emerald-500/30 hover:bg-emerald-500/20 transition-colors"
                    >
                      <span className="w-1.5 h-1.5 rounded-full bg-emerald-500 animate-pulse" />
                      <span>{runningTasks.length} 运行中</span>
                    </button>
                    {runningPopoverOpen && (
                      <div className="absolute right-0 top-full mt-1.5 w-80 max-w-[88vw] sg-card p-2.5 shadow-xl z-30 space-y-1.5">
                        <div className="px-1 text-[11px] font-semibold text-slate-500">
                          运行中任务实时速览
                        </div>
                        {runningTasks.slice(0, 5).map((rt) => {
                          const tk = liveTaskTicker[rt.id];
                          return (
                            <button
                              key={rt.id}
                              type="button"
                              onClick={() => selectTask(rt.id, rt.status)}
                              className="w-full p-2 rounded-lg text-left hover:bg-[#EEEAE0] dark:hover:bg-[#22201D] transition-colors space-y-0.5"
                            >
                              <div className="flex items-center justify-between gap-2 text-xs font-semibold text-slate-900 dark:text-slate-100">
                                <span className="truncate">
                                  #{rt.id} {rt.title}
                                </span>
                                <span className="text-[10px] font-mono text-slate-400 shrink-0">
                                  {rt.max_workers}W
                                </span>
                              </div>
                              <div className="text-[10.5px] font-mono text-emerald-700 dark:text-emerald-300 truncate">
                                {tk
                                  ? `${tk.worker} · ${tk.tool || tk.kind} · ${
                                      extractActivityTargetPreview(tk.detail) ||
                                      tk.summary
                                    }`
                                  : "等待动作回传..."}
                              </div>
                            </button>
                          );
                        })}
                      </div>
                    )}
                  </div>
                )}

                <button
                  type="button"
                  onClick={onOpenAgentBuilder}
                  className="sg-btn-secondary text-xs py-1 px-2.5"
                >
                  <Plus className="w-3.5 h-3.5" />
                  <span className="hidden sm:inline">对话新建 Agent</span>
                </button>
              </>
            )}
          </div>
        </div>

        {/* LLM Unconfigured Alert */}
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

        {/* Slim Archived Thread Banner */}
        {(selectedTask?.archived || activeGlobalConv?.archived) && (
          <div
            data-testid="archived-thread-banner"
            className="px-4 py-1.5 border-b border-slate-200 dark:border-slate-800 bg-[#EFECE3] dark:bg-[#1E1C19] flex items-center justify-between gap-3 text-xs shrink-0"
          >
            <div className="flex items-center gap-1.5 text-slate-600 dark:text-slate-300 truncate">
              <Archive className="w-3.5 h-3.5 shrink-0 text-slate-500" />
              <span className="truncate">
                {selectedTask
                  ? `任务 #${selectedTask.id} 已归档（新消息或唤醒续跑会自动恢复至活跃列表）`
                  : "此全局对话已归档（发送新消息会自动恢复至活跃列表）"}
              </span>
            </div>
            <button
              type="button"
              data-testid="archived-banner-restore-btn"
              onClick={() =>
                selectedTask
                  ? void handleSetTaskArchived(selectedTask.id, false)
                  : activeGlobalConv
                  ? void handleSetConvArchived(activeGlobalConv.id, false)
                  : undefined
              }
              className="inline-flex items-center gap-1 px-2 py-0.5 rounded bg-[#1A1917] text-[#FAF8F4] dark:bg-[#F3EFE6] dark:text-[#141311] text-[11px] font-medium shrink-0 hover:opacity-90 transition-opacity"
            >
              <ArchiveRestore className="w-3 h-3" />
              <span>取消归档</span>
            </button>
          </div>
        )}

        {/* Swarm Pulse Strip (replaces cramped 5-input drawer!) */}
        {selectedTask && (
          <SwarmPulseStrip
            taskStatus={selectedTask.status}
            taskGoal={selectedTask.goal}
            runningIntents={sortedRunningWorkerWeightIntents}
            latestByWorker={latestByWorker}
            totalIntentsCount={taskOverview?.intents.length ?? 0}
            goalsCount={taskOverview?.goals.length ?? 0}
            activeSteerIntentId={steerTarget?.intentId ?? null}
            onInspectWorker={(workerName, intent) =>
              setPeekDrawer({
                mode: "worker",
                workerName,
                intentId: intent?.id ?? null,
                intent: intent ?? null,
              })
            }
            onTargetWorker={handleTargetWorker}
            onOpenGoals={() =>
              setPeekDrawer((p) =>
                p?.mode === "goals" ? null : { mode: "goals" }
              )
            }
          />
        )}

        {/* Unified Mission Timeline (Chat + Grouped Execution + Steering Receipts + Loot Workbench) */}
        <MissionTimeline
          selectedTask={selectedTask}
          feedTab={feedTab}
          onTabChange={setFeedTab}
          messages={messages}
          currentChatAgent={currentChatAgent}
          currentChatAgentKey={currentChatAgentKey}
          activities={taskActivity}
          liveMilestones={liveMilestones}
          taskFindings={taskFindings}
          taskReports={taskReports}
          totalFindingCount={selectedTaskFindingTotal}
          loadingLoot={loadingLoot}
          retestingFid={retestingFid}
          genReportBusy={genReportBusy}
          liveStreamPaused={liveStreamPaused}
          onToggleStreamPaused={() => setLiveStreamPaused((p) => !p)}
          workerFilter={workerFilter}
          onWorkerFilterChange={setWorkerFilter}
          expandedActivityIds={expandedActivityIds}
          activityDetailCache={activityDetailCache}
          loadingActivityDetailId={loadingActivityDetailId}
          onToggleActivityDetail={handleToggleActivityDetail}
          onInspectWorker={handleInspectWorker}
          onTargetWorker={handleTargetWorker}
          onAttachContext={handleAttachContext}
          onRerunBlockedIntents={() => void handleRerunBlockedIntents()}
          onRetestFinding={(fid) => void handleRetestInline(fid)}
          onGenerateTaskLootReport={() => void handleGenerateTaskLootReport()}
          onSendQuickPrompt={(q) => void sendMessage(q)}
          quickPrompts={quickPrompts}
          onNavigate={onNavigate}
          copiedSecretKey={copiedSecretKey}
          onCopyPlain={(k, v) => void handleCopyPlain(k, v)}
          sendingOrContinuing={sending || continuingTask}
          scrollTriggerToken={scrollTriggerToken}
        />

        {/* Single Unified Omni-Composer */}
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
          onSelectAgent={(ak) => void handleSelectComposerAgent(ak)}
          quickPrompts={quickPrompts}
          onSubmit={() => void handleComposerSubmit()}
          onSendQuickPrompt={(q) => void sendMessage(q)}
          onExecuteSlashAction={handleExecuteSlashAction}
          canArchiveGlobalConv={!selectedTask && Boolean(activeGlobalConv)}
          sending={sending}
          continuingTask={continuingTask}
          onOpenLootReport={() => {
            setFeedTab("loot");
            void handleGenerateTaskLootReport();
          }}
        />
      </div>

      {/* On-Demand Focus Detail Peek Drawer (Single Responsive Mount) */}
      {selectedTask && peekDrawer !== null && (
        <div className="fixed inset-0 z-40 flex justify-end xl:static xl:inset-auto xl:z-auto xl:w-[420px] 2xl:w-[460px] xl:shrink-0 min-h-0">
          <div
            className="fixed inset-0 bg-[#11100F]/50 xl:hidden"
            onClick={() => setPeekDrawer(null)}
          />
          <aside className="relative z-10 w-full max-w-[440px] xl:max-w-none h-full border-l border-slate-200 dark:border-slate-800 shadow-2xl xl:shadow-none flex flex-col min-h-0">
            <DetailPeekDrawer
              taskId={selectedTask.id}
              peek={peekDrawer}
              onChangePeek={setPeekDrawer}
              onClose={() => setPeekDrawer(null)}
              allActivities={taskActivity}
              intents={sortedIntents}
              goals={taskOverview?.goals ?? []}
              constraints={taskOverview?.constraints ?? []}
              activityDetailCache={activityDetailCache}
              loadingActivityDetailId={loadingActivityDetailId}
              onToggleActivityDetail={handleToggleActivityDetail}
              onTargetWorker={(t) => {
                handleTargetWorker(t);
                if (typeof window !== "undefined" && window.innerWidth < 1280) {
                  setPeekDrawer(null);
                }
              }}
              onRerunIntent={(iid) => void handleRerunSingleIntent(iid)}
              onStopIntent={(iid) => void handleStopSingleIntent(iid)}
              onRerunBlockedIntents={() => void handleRerunBlockedIntents()}
              newGoalText={newGoalText}
              onNewGoalTextChange={setNewGoalText}
              addingGoal={addingGoal}
              onAddGoalAndRevive={(e) => void handleAddGoalAndRevive(e)}
            />
          </aside>
        </div>
      )}

      {/* New Task Dispatch Modal */}
      <DispatchTaskModal
        open={dispatchOpen}
        onClose={() => setDispatchOpen(false)}
        taxonomy={summary?.assets.taxonomy ?? []}
        collections={collections}
        enabledAgents={enabledAgents}
        defaultWorkers={summary?.tasks.default_workers ?? 3}
        onCreated={async (task) => {
          await loadAllTasks();
          onRefresh();
          selectTask(task.id, task.status);
        }}
        notify={notify}
      />

      {/* All-Tasks & Concurrency Drawer */}
      <AllTasksDrawer
        open={tasksDrawerOpen}
        onClose={() => setTasksDrawerOpen(false)}
        tasks={allTasks}
        loadingTasks={loadingTasks}
        concurrencyLimit={summary?.tasks.concurrency_limit ?? 3}
        defaultWorkers={summary?.tasks.default_workers ?? 3}
        onRefreshTasks={loadAllTasks}
        onSelectTask={(tid) => {
          const matched = allTasks.find((x) => x.id === tid);
          selectTask(tid, matched?.status);
        }}
        onTaskAction={handleTaskAction}
        onContinueTask={(tid) => handleContinueTask(tid)}
        onBatchPauseRunning={handleBatchPauseRunning}
        batchBusy={batchBusy}
        workerEdits={workerEdits}
        setWorkerEdits={setWorkerEdits}
        savingTaskId={savingTaskId}
        onSaveTaskWorkers={handleSaveTaskWorkers}
      />
    </div>
  );
}
