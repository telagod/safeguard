import {
  FormEvent,
  KeyboardEvent,
  memo,
  useCallback,
  useEffect,
  useMemo,
  useRef,
  useState,
} from "react";
import {
  ArrowRight,
  ArrowUp,
  AtSign,
  Bot,
  Check,
  ChevronDown,
  ChevronRight,
  Copy,
  Layers,
  MessageSquarePlus,
  PanelLeft,
  Pause,
  Play,
  Plus,
  RotateCcw,
  Search,
  ShieldAlert,
  Sparkles,
  Square,
  Target,
  Trash2,
  Wrench,
} from "lucide-react";
import { AgentAvatar } from "../components/AgentAvatar";
import {
  CommandInspector,
  InspectorTab,
  TaskActivityItem,
  TaskGraphOverview,
} from "../components/CommandInspector";
import { MarkdownContent } from "../components/MarkdownContent";
import { AllTasksDrawer, CollectionItem, DispatchTaskModal } from "../components/TaskControlModals";
import { api, subscribeEvents } from "../lib/api";
import {
  extractActivityTargetPreview,
  formatDateTime,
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
  Finding,
  PageId,
  Task,
  ToolTraceEntry,
} from "../types";

interface MentionItem {
  kind: string;
  id: number;
  label: string;
  detail: string;
}

interface LiveTaskTicker {
  worker: string;
  tool: string;
  kind: string;
  summary: string;
  detail: string;
  is_error: boolean;
  ts: number;
}

type SidebarTaskFilter = "all" | "running" | "paused" | "completed";
type ComposerSendMode = "chat" | "continue";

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
  if (status === "running" || status === "settling") return "bg-emerald-500 animate-pulse";
  if (status === "paused") return "bg-amber-500";
  if (status === "failed" || status === "timeout") return "bg-rose-500";
  if (status === "completed") return "bg-[#1A1917] dark:bg-[#F3EFE6]";
  return "bg-slate-400";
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
  const [inspectorTab, setInspectorTab] = useState<InspectorTab | null>(null);
  const [dispatchOpen, setDispatchOpen] = useState(false);
  const [tasksDrawerOpen, setTasksDrawerOpen] = useState(false);

  // Header & Composer popovers
  const [workersPopoverOpen, setWorkersPopoverOpen] = useState(false);
  const [runningPopoverOpen, setRunningPopoverOpen] = useState(false);
  const [agentPickerOpen, setAgentPickerOpen] = useState(false);
  const [quickMenuOpen, setQuickMenuOpen] = useState(false);

  // Sidebar threads & filtering
  const [threadSearch, setThreadSearch] = useState("");
  const [missionFilter, setMissionFilter] = useState<SidebarTaskFilter>("all");
  const [selectedTaskId, setSelectedTaskId] = useState<number | null>(null);
  const [allTasks, setAllTasks] = useState<Task[]>([]);
  const [loadingTasks, setLoadingTasks] = useState(false);
  const [collections, setCollections] = useState<CollectionItem[]>([]);
  const [workerEdits, setWorkerEdits] = useState<Record<number, string>>({});
  const [savingTaskId, setSavingTaskId] = useState<number | null>(null);
  const [batchBusy, setBatchBusy] = useState(false);

  // Conversations & Bot Composer
  const [selectedAgentKey, setSelectedAgentKey] = useState<string>("dispatcher");
  const [conversations, setConversations] = useState<Conversation[]>([]);
  const [activeConvId, setActiveConvId] = useState<number | null>(null);
  const [activeConvAgent, setActiveConvAgent] = useState<string>("dispatcher");
  const [messages, setMessages] = useState<ConversationMessage[]>([]);
  const [chatInput, setChatInput] = useState("");
  const [taskSendMode, setTaskSendMode] = useState<ComposerSendMode>("chat");
  const [sending, setSending] = useState(false);
  const [continuingTask, setContinuingTask] = useState(false);
  const [mentions, setMentions] = useState<MentionItem[]>([]);
  const [showMentions, setShowMentions] = useState(false);
  const [mentionIndex, setMentionIndex] = useState(0);

  // Task Live Inspector & Loot State
  const [taskOverview, setTaskOverview] = useState<TaskGraphOverview | null>(null);
  const [taskActivity, setTaskActivity] = useState<TaskActivityItem[]>([]);
  const [taskFindings, setTaskFindings] = useState<Finding[]>([]);
  const [taskReports, setTaskReports] = useState<ActionReport[]>([]);
  const [loadingLoot, setLoadingLoot] = useState(false);
  const [newGoalText, setNewGoalText] = useState("");
  const [addingGoal, setAddingGoal] = useState(false);
  const [steerMap, setSteerMap] = useState<Record<number, string>>({});
  const [retestingFid, setRetestingFid] = useState<number | null>(null);
  const [genReportBusy, setGenReportBusy] = useState(false);
  const [liveTaskTicker, setLiveTaskTicker] = useState<Record<number, LiveTaskTicker>>({});
  const [workerFilter, setWorkerFilter] = useState<string>("all");
  const [expandedActivityIds, setExpandedActivityIds] = useState<Record<string, boolean>>({});
  const [activityDetailCache, setActivityDetailCache] = useState<Record<number, string>>({});
  const [loadingActivityDetailId, setLoadingActivityDetailId] = useState<number | null>(null);
  const [activityVisibleLimit, setActivityVisibleLimit] = useState(40);
  const [liveStreamPaused, setLiveStreamPaused] = useState(false);
  const [copiedSecretKey, setCopiedSecretKey] = useState<string | null>(null);

  // Refs for stable callbacks, SSE batching, and single-flight requests
  const chatEndRef = useRef<HTMLDivElement | null>(null);
  const textareaRef = useRef<HTMLTextAreaElement | null>(null);
  const selectedTaskIdRef = useRef<number | null>(null);
  const inspectorTabRef = useRef<InspectorTab | null>(null);
  const liveStreamPausedRef = useRef<boolean>(false);
  const taskActivityRef = useRef<TaskActivityItem[]>([]);
  const debouncedReloadRef = useRef<number | null>(null);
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
  inspectorTabRef.current = inspectorTab;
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
      (taskOverview ? (missionTasks.find((t) => t.id === taskOverview.task.id) ?? null) : null)
    );
  }, [selectedTaskId, missionTasks, taskOverview]);

  const activeGlobalConv: Conversation | null = useMemo(() => {
    if (selectedTaskId || !activeConvId) return null;
    return conversations.find((c) => c.id === activeConvId) ?? null;
  }, [selectedTaskId, activeConvId, conversations]);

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
    return items.slice(0, 30);
  }, [taskOverview]);

  const latestByWorker = useMemo(() => {
    const map: Record<string, TaskActivityItem> = {};
    for (const act of taskActivity) {
      if (act.worker && !map[act.worker]) {
        map[act.worker] = act;
      }
    }
    return map;
  }, [taskActivity]);

  const activityWorkers = useMemo(() => {
    const set = new Set<string>();
    for (const it of runningIntents) {
      if (it.owner) set.add(it.owner);
    }
    for (const act of taskActivity) {
      if (act.worker) set.add(act.worker);
    }
    return Array.from(set).sort((a, b) => {
      const wa = workerOrderWeight(a);
      const wb = workerOrderWeight(b);
      if (wa !== wb) return wa - wb;
      return a.localeCompare(b);
    });
  }, [runningIntents, taskActivity]);

  const filteredActivities = useMemo(() => {
    if (workerFilter === "all") return taskActivity;
    if (workerFilter === "errors") return taskActivity.filter((a) => Boolean(a.is_error));
    return taskActivity.filter((a) => a.worker === workerFilter);
  }, [taskActivity, workerFilter]);

  const currentChatAgentKey = selectedTaskId ? activeConvAgent : selectedAgentKey;
  const currentChatAgent: AgentRecord | undefined =
    agents.find((a) => a.key === currentChatAgentKey) ?? enabledAgents[0] ?? agents[0];

  const selectTask = useCallback((tid: number, statusHint?: string) => {
    setSelectedTaskId(tid);
    setMobileSidebarOpen(false);
    setWorkersPopoverOpen(false);
    setRunningPopoverOpen(false);
    setAgentPickerOpen(false);
    setQuickMenuOpen(false);
    const isRunning = statusHint === "running" || statusHint === "settling";
    const isWide = typeof window !== "undefined" && window.innerWidth >= 1280;
    setInspectorTab(isRunning && isWide ? "live" : null);
  }, []);

  // Close open popovers cleanly on Escape
  useEffect(() => {
    const onKey = (e: globalThis.KeyboardEvent) => {
      if (e.key === "Escape") {
        setAgentPickerOpen(false);
        setQuickMenuOpen(false);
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

  // Reset send mode cleanly when switching task or status category changes
  const selectedTaskIsTerminal = selectedTask ? isTaskTerminalOrPaused(selectedTask.status) : false;
  useEffect(() => {
    if (!selectedTaskId) {
      setTaskSendMode("chat");
      return;
    }
    setTaskSendMode(selectedTaskIsTerminal ? "continue" : "chat");
  }, [selectedTaskId, selectedTaskIsTerminal]);

  // Handle focus jump from Dashboard or Reports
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
      // ignore transient errors; summary.tasks.recent covers fallback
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
    api
      .get<{ items: CollectionItem[] }>("/collections")
      .then((res) => setCollections(res.items || []))
      .catch(() => {});
    void loadAllTasks();
    void loadGlobalConversations();
  }, [refreshSignal, loadAllTasks, loadGlobalConversations]);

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
          ? `/tasks/${tid}/activity?brief=1&after_id=${maxActId}&limit=60`
          : `/tasks/${tid}/activity?brief=1&limit=60`;

      try {
        const [ovRes, actRes] = await Promise.all([
          api.get<TaskGraphOverview>(`/tasks/${tid}/graph?brief=1&intent_limit=40`, ac.signal),
          api.get<{ items: TaskActivityItem[] }>(actUrl, ac.signal),
        ]);
        if (ac.signal.aborted || selectedTaskIdRef.current !== tid) {
          return;
        }
        setTaskOverview(ovRes);
        setWorkerEdits((prev) => ({ ...prev, [tid]: String(ovRes.task.max_workers) }));

        const incoming = actRes.items || [];
        if (incremental && maxActId > 0) {
          if (incoming.length > 0) {
            const newestTs = Number(incoming[0].created_at || 0);
            setTaskActivity((prev) => {
              const seenIds = new Set<number>();
              const merged: TaskActivityItem[] = [];
              for (const item of incoming) {
                if (typeof item.id === "number") {
                  if (seenIds.has(item.id)) continue;
                  seenIds.add(item.id);
                }
                merged.push(item);
              }
              for (const item of prev) {
                if (typeof item.id === "number") {
                  if (seenIds.has(item.id)) continue;
                  seenIds.add(item.id);
                  merged.push(item);
                } else if (Number(item.created_at || 0) > newestTs) {
                  merged.push(item);
                }
              }
              return merged.slice(0, 80);
            });
          }
        } else {
          setTaskActivity(incoming.slice(0, 80));
        }

        if (incoming.length > 0) {
          const newest = incoming[0];
          setLiveTaskTicker((prev) => ({
            ...prev,
            [tid]: {
              worker: newest.worker || "agent",
              tool: newest.tool || "",
              kind: newest.kind || "activity",
              summary: newest.summary || "",
              detail: newest.detail || "",
              is_error: Boolean(newest.is_error),
              ts: Number(newest.created_at || 0),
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
      setTimeout(() => chatEndRef.current?.scrollIntoView({ behavior: "smooth" }), 50);
    } catch {
      // ignore
    }
  }, []);

  // Load task workspace only when selectedTaskId changes (never reset filters on refreshSignal)
  useEffect(() => {
    setWorkerFilter("all");
    setExpandedActivityIds({});
    setActivityDetailCache({});
    setActivityVisibleLimit(40);
    pendingSseActivitiesRef.current = [];
    lootLoadedTaskRef.current = null;
    if (debouncedReloadRef.current !== null) {
      window.clearTimeout(debouncedReloadRef.current);
      debouncedReloadRef.current = null;
    }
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

  // Lazy loot load ONLY when inspectorTab === "loot"
  useEffect(() => {
    if (
      selectedTaskId &&
      inspectorTab === "loot" &&
      lootLoadedTaskRef.current !== selectedTaskId
    ) {
      void loadTaskLoot(selectedTaskId, { force: true });
    }
  }, [selectedTaskId, inspectorTab, loadTaskLoot]);

  // Load global conversation messages when switching global conversation thread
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
        setTimeout(() => chatEndRef.current?.scrollIntoView({ behavior: "smooth" }), 50);
      })
      .catch(() => {});
  }, [activeConvId, selectedTaskId]);

  // Real-time SSE activity subscription with 350ms UI batching + 3s incremental refresh debounce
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
          const ordered = [...matching].reverse();
          setTaskActivity((prev) => [...ordered, ...prev].slice(0, 80));
        }
      }
    };

    const unsub = subscribeEvents((ev) => {
      const evType = String(ev.type || "");
      if (evType === "finding_created" || evType === "finding_added" || evType === "report_generated") {
        const curTid = selectedTaskIdRef.current;
        if (
          curTid &&
          inspectorTabRef.current === "loot" &&
          (!ev.task_id || Number(ev.task_id) === curTid)
        ) {
          void loadTaskLoot(curTid);
        }
        return;
      }
      if (evType !== "activity") return;
      const tid = Number(ev.task_id || 0);
      if (!tid) return;
      const worker = String(ev.worker || "agent");
      const tool = String(ev.tool || "");
      const kind = String(ev.kind || "activity");
      const summaryText = String(ev.summary || "");
      const detailPreview = String(ev.detail_preview || "");
      const isErr = Boolean(ev.is_error);
      const ts = Number(ev.ts || Math.floor(Date.now() / 1000));

      pendingSseTickersRef.current[tid] = {
        worker,
        tool,
        kind,
        summary: summaryText,
        detail: detailPreview,
        is_error: isErr,
        ts,
      };

      if (selectedTaskIdRef.current === tid && !liveStreamPausedRef.current) {
        pendingSseActivitiesRef.current.push({
          task_id: tid,
          node_id: ev.node_id !== undefined && ev.node_id !== null ? Number(ev.node_id) : null,
          worker,
          kind,
          tool,
          is_error: isErr,
          summary: summaryText,
          detail: detailPreview,
          created_at: ts,
        });
        if (debouncedReloadRef.current !== null) {
          window.clearTimeout(debouncedReloadRef.current);
        }
        debouncedReloadRef.current = window.setTimeout(() => {
          debouncedReloadRef.current = null;
          if (selectedTaskIdRef.current === tid && !liveStreamPausedRef.current) {
            void loadTaskRealtime(tid, { incremental: true });
          }
        }, 3000);
      }

      if (sseBatchFlushRef.current === null) {
        sseBatchFlushRef.current = window.setTimeout(flushSseBatch, 350);
      }
    });

    return () => {
      unsub();
      if (sseBatchFlushRef.current !== null) {
        window.clearTimeout(sseBatchFlushRef.current);
        sseBatchFlushRef.current = null;
      }
      if (debouncedReloadRef.current !== null) {
        window.clearTimeout(debouncedReloadRef.current);
        debouncedReloadRef.current = null;
      }
    };
  }, [loadTaskRealtime, loadTaskLoot]);

  // 8s visibility-aware incremental polling fallback while inspecting a running task
  useEffect(() => {
    if (!selectedTaskId || liveStreamPaused) return;
    const status = selectedTask?.status;
    if (status !== "running" && status !== "settling") return;
    let tick = 0;
    const timer = window.setInterval(() => {
      if (document.visibilityState !== "visible") return;
      tick += 1;
      void loadTaskRealtime(selectedTaskId, { incremental: true });
      if (tick % 3 === 0) {
        void loadAllTasks();
      }
    }, 8000);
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
      notify("success", `任务 #${tid} 已由「${res.previous_status}」切回运行中并唤醒执行`);
      await loadAllTasks();
      await loadTaskRealtime(tid);
      await loadTaskConversation(tid);
      onRefresh();
    } catch (err) {
      notify("error", err instanceof Error ? err.message : "续跑任务失败");
    } finally {
      setContinuingTask(false);
    }
  };

  const handleSelectComposerAgent = async (nextAgentKey: string) => {
    setAgentPickerOpen(false);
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

  const handleSaveTaskWorkers = async (taskId: number) => {
    const raw = (workerEdits[taskId] ?? "").trim();
    const parsed = Number.parseInt(raw, 10);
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
        void loadTaskRealtime(taskId);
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

  const handleAddGoalAndRevive = useCallback(
    async (e: FormEvent) => {
      e.preventDefault();
      const tid = selectedTaskIdRef.current;
      if (!tid || !newGoalText.trim()) return;
      setAddingGoal(true);
      try {
        await api.post(`/tasks/${tid}/goals`, { summary: newGoalText.trim() });
        setNewGoalText("");
        notify("success", `已为任务 #${tid} 追加目标并唤醒运行`);
        await loadAllTasks();
        await loadTaskRealtime(tid);
        onRefresh();
      } catch (err) {
        notify("error", err instanceof Error ? err.message : "追加目标失败");
      } finally {
        setAddingGoal(false);
      }
    },
    [newGoalText, loadAllTasks, loadTaskRealtime, onRefresh, notify]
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

  const handleSteerIntent = useCallback(
    async (intentId: number) => {
      const tid = selectedTaskIdRef.current;
      if (!tid) return;
      const msg = (steerMap[intentId] || "").trim();
      if (!msg) return;
      try {
        const res = await api.post<{ delivered: boolean }>(
          `/tasks/${tid}/intents/${intentId}/steer`,
          { message: msg }
        );
        if (res.delivered) {
          setSteerMap((prev) => ({ ...prev, [intentId]: "" }));
          notify("success", `已向意图 #${intentId} 实时注入纠偏指令`);
        } else {
          notify("info", `意图 #${intentId} 当前未处于运行态，建议直接追加战略指令续跑`);
        }
      } catch (err) {
        notify("error", err instanceof Error ? err.message : "注入失败");
      }
    },
    [steerMap, notify]
  );

  const handleToggleActivityDetail = useCallback(
    async (rowKey: string, act: TaskActivityItem) => {
      const willOpen = !expandedActivityIds[rowKey];
      setExpandedActivityIds((prev) => ({ ...prev, [rowKey]: willOpen }));
      const tid = selectedTaskIdRef.current;
      if (willOpen && tid && act.id && !(act.id in activityDetailCache)) {
        setLoadingActivityDetailId(act.id);
        try {
          const full = await api.get<TaskActivityItem>(`/tasks/${tid}/activity/${act.id}`);
          if (selectedTaskIdRef.current === tid) {
            setActivityDetailCache((prev) => ({
              ...prev,
              [act.id!]: full.detail || act.detail || "",
            }));
          }
        } catch {
          // ignore lazy detail fetch error; fallback to preview
        } finally {
          setLoadingActivityDetailId((cur) => (cur === act.id ? null : cur));
        }
      }
    },
    [expandedActivityIds, activityDetailCache]
  );

  const handleRefreshRealtime = useCallback(() => {
    const tid = selectedTaskIdRef.current;
    if (tid) void loadTaskRealtime(tid);
  }, [loadTaskRealtime]);

  const handleToggleStreamPaused = useCallback(() => {
    setLiveStreamPaused((p) => !p);
  }, []);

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

  const startNewGlobalChat = () => {
    setSelectedTaskId(null);
    setActiveConvId(null);
    setMessages([]);
    setInspectorTab(null);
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
    setQuickMenuOpen(false);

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
      if (selectedTaskId) {
        void loadAllTasks();
        void loadTaskRealtime(selectedTaskId, { incremental: true });
      } else {
        void loadGlobalConversations();
      }
      onRefresh();
      setTimeout(() => chatEndRef.current?.scrollIntoView({ behavior: "smooth" }), 50);
    } catch (err) {
      notify("error", err instanceof Error ? err.message : "发送失败");
    } finally {
      setSending(false);
    }
  };

  const handleComposerSubmit = () => {
    const txt = chatInput.trim();
    if (!txt || sending || continuingTask) return;
    if (selectedTask && taskSendMode === "continue") {
      void handleContinueTask(selectedTask.id, txt);
    } else {
      void sendMessage();
    }
  };

  const triggerMentionQuery = async (query: string) => {
    try {
      const res = await api.get<{ items: MentionItem[] }>(
        `/chat/mentions?q=${encodeURIComponent(query)}&limit=8`
      );
      const list = res.items || [];
      setMentions(list);
      setMentionIndex(0);
      setShowMentions(list.length > 0);
    } catch {
      setShowMentions(false);
    }
  };

  const handleChatInputChange = async (val: string) => {
    setChatInput(val);
    const match = val.match(/@([^\s@]*)$/);
    if (match) {
      await triggerMentionQuery(match[1]);
    } else {
      setShowMentions(false);
    }
  };

  const insertMention = (label: string) => {
    setChatInput((prev) => {
      if (/@([^\s@]*)$/.test(prev)) {
        return prev.replace(/@([^\s@]*)$/, `${label} `);
      }
      return `${prev}${prev && !prev.endsWith(" ") ? " " : ""}${label} `;
    });
    setShowMentions(false);
    textareaRef.current?.focus();
  };

  const handleComposerKeyDown = (e: KeyboardEvent<HTMLTextAreaElement>) => {
    if (showMentions && mentions.length > 0) {
      if (e.key === "ArrowDown") {
        e.preventDefault();
        setMentionIndex((i) => (i + 1) % mentions.length);
        return;
      }
      if (e.key === "ArrowUp") {
        e.preventDefault();
        setMentionIndex((i) => (i - 1 + mentions.length) % mentions.length);
        return;
      }
      if (e.key === "Enter" && !e.shiftKey) {
        e.preventDefault();
        const picked = mentions[mentionIndex] ?? mentions[0];
        if (picked) insertMention(picked.label);
        return;
      }
      if (e.key === "Escape") {
        e.preventDefault();
        setShowMentions(false);
        return;
      }
    }
    if (e.key === "Enter" && !e.shiftKey) {
      e.preventDefault();
      handleComposerSubmit();
    }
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

  const searchNeedle = threadSearch.trim().toLowerCase();

  const filteredConversations = useMemo(() => {
    if (!searchNeedle) return conversations;
    return conversations.filter(
      (c) =>
        c.title.toLowerCase().includes(searchNeedle) ||
        c.agent_key.toLowerCase().includes(searchNeedle)
    );
  }, [conversations, searchNeedle]);

  const filteredMissionTasks = useMemo(() => {
    return missionTasks.filter((t) => {
      if (missionFilter === "running") {
        if (t.status !== "running" && t.status !== "settling") return false;
      } else if (missionFilter !== "all" && t.status !== missionFilter) {
        return false;
      }
      if (!searchNeedle) return true;
      return (
        `#${t.id}`.includes(searchNeedle) ||
        t.title.toLowerCase().includes(searchNeedle) ||
        t.goal.toLowerCase().includes(searchNeedle)
      );
    });
  }, [missionTasks, missionFilter, searchNeedle]);

  const toggleSidebar = () => {
    if (typeof window !== "undefined" && window.innerWidth >= 1024) {
      setDesktopSidebarOpen((v) => !v);
    } else {
      setMobileSidebarOpen((v) => !v);
    }
  };

  const selectedTaskFindingTotal = selectedTask
    ? taskFindings.length > 0
      ? taskFindings.length
      : summary?.tasks.findings_by_task?.[String(selectedTask.id)]?.total ?? 0
    : 0;

  const sidebarBody = (
    <div className="flex flex-col h-full min-h-0">
      {/* Sidebar Top Actions */}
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

      {/* Scrollable Thread Groups */}
      <div className="flex-1 overflow-y-auto px-2 py-2.5 space-y-4 min-h-0">
        {/* Group 1: Global Conversations */}
        <div className="space-y-1">
          <div className="px-2 flex items-center justify-between text-[11px] font-semibold text-slate-400 uppercase tracking-wider">
            <span>全局对话 ({filteredConversations.length})</span>
            <button
              type="button"
              onClick={startNewGlobalChat}
              className="text-slate-500 hover:text-slate-900 dark:hover:text-slate-100"
              title="开启空白对话"
            >
              <Plus className="w-3 h-3" />
            </button>
          </div>

          {filteredConversations.length === 0 ? (
            <button
              type="button"
              onClick={startNewGlobalChat}
              className={`w-full px-2.5 py-2 rounded-lg text-left text-xs transition-colors ${
                selectedTaskId === null && activeConvId === null
                  ? "bg-[#E9E4DA] dark:bg-[#24221F] text-slate-900 dark:text-[#F3EFE6] font-medium"
                  : "text-slate-500 dark:text-slate-400 hover:bg-[#EEEAE0]/70 dark:hover:bg-[#1E1D1A]"
              }`}
            >
              {searchNeedle ? "无匹配对话" : "开始新对话 · 全局总控"}
            </button>
          ) : (
            filteredConversations.map((c) => {
              const active = selectedTaskId === null && activeConvId === c.id;
              return (
                <div
                  key={c.id}
                  className={`group flex items-center gap-1.5 rounded-lg px-2.5 py-1.5 transition-colors ${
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
                      setInspectorTab(null);
                      setMobileSidebarOpen(false);
                    }}
                    className="flex-1 min-w-0 text-left"
                  >
                    <div className="text-xs font-medium truncate">{c.title}</div>
                    <div className="text-[10.5px] text-slate-400 flex items-center gap-1.5 truncate">
                      <span>@{c.agent_key || "dispatcher"}</span>
                      <span>·</span>
                      <span>{formatTimeAgo(c.updated_at)}</span>
                    </div>
                  </button>
                  <button
                    type="button"
                    onClick={(e) => {
                      e.stopPropagation();
                      void deleteGlobalConversation(c.id);
                    }}
                    className="opacity-0 group-hover:opacity-100 focus:opacity-100 p-1 rounded text-slate-400 hover:text-rose-500 transition-opacity shrink-0"
                    title="删除对话"
                    aria-label={`删除对话 ${c.title}`}
                  >
                    <Trash2 className="w-3 h-3" />
                  </button>
                </div>
              );
            })
          )}
        </div>

        {/* Group 2: Task Threads */}
        <div className="space-y-1.5">
          <div className="px-2 flex items-center justify-between gap-1">
            <span className="text-[11px] font-semibold text-slate-400 uppercase tracking-wider">
              任务线程 ({missionTasks.length})
            </span>
          </div>

          <div className="px-1 flex items-center gap-1 flex-wrap">
            {(
              [
                { key: "all", label: "全部" },
                { key: "running", label: "运行" },
                { key: "paused", label: "暂停" },
                { key: "completed", label: "完成" },
              ] as const
            ).map((chip) => (
              <button
                key={chip.key}
                type="button"
                onClick={() => setMissionFilter(chip.key)}
                className={`px-2 py-0.5 rounded text-[10.5px] font-medium transition-colors ${
                  missionFilter === chip.key
                    ? "bg-[#1A1917] text-[#FAF8F4] dark:bg-[#F3EFE6] dark:text-[#141311]"
                    : "text-slate-500 dark:text-slate-400 hover:bg-[#EEEAE0]/80 dark:hover:bg-[#1E1D1A]"
                }`}
              >
                {chip.label}
              </button>
            ))}
          </div>

          <div className="space-y-0.5">
            {filteredMissionTasks.length === 0 ? (
              <div className="py-6 text-center text-[11px] text-slate-400">
                {loadingTasks ? "加载任务中..." : "暂无匹配任务"}
              </div>
            ) : (
              filteredMissionTasks.map((t) => {
                const active = selectedTaskId === t.id;
                const fStat = summary?.tasks.findings_by_task?.[String(t.id)];
                const tk = liveTaskTicker[t.id];
                const isRunning = t.status === "running" || t.status === "settling";
                return (
                  <button
                    key={t.id}
                    type="button"
                    onClick={() => selectTask(t.id, t.status)}
                    className={`w-full px-2.5 py-2 rounded-lg text-left transition-colors min-w-0 ${
                      active
                        ? "bg-[#E9E4DA] dark:bg-[#24221F] text-slate-900 dark:text-[#F3EFE6]"
                        : "text-slate-700 dark:text-slate-300 hover:bg-[#EEEAE0]/70 dark:hover:bg-[#1E1D1A]"
                    }`}
                  >
                    <div className="flex items-center gap-2 min-w-0">
                      <span
                        className={`w-1.5 h-1.5 rounded-full shrink-0 ${taskStatusDotClass(t.status)}`}
                      />
                      <span className="text-xs font-medium truncate flex-1">
                        #{t.id} {t.title}
                      </span>
                    </div>
                    <div className="pl-3.5 mt-0.5 text-[10.5px] truncate">
                      {isRunning && tk ? (
                        <span className="font-mono text-emerald-700 dark:text-emerald-300">
                          {tk.worker} · {tk.tool || tk.kind}
                        </span>
                      ) : (
                        <span className="text-slate-400 tabular-nums font-mono">
                          第{t.round_no}轮 · {t.max_workers}W
                          {fStat && fStat.total > 0 ? ` · ${fStat.total}发现` : ""}
                        </span>
                      )}
                    </div>
                  </button>
                );
              })
            )}
          </div>
        </div>
      </div>

      {/* Bottom Sticky Row */}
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
          <span className="font-mono text-[11px] text-slate-400">({missionTasks.length})</span>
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

  const primaryActionLabel =
    selectedTask && taskSendMode === "continue"
      ? isTaskTerminalOrPaused(selectedTask.status)
        ? "发送并续跑任务"
        : "注入指令"
      : "发送";

  const selectedBadge = selectedTask
    ? TASK_STATUS_BADGE[selectedTask.status] || TASK_STATUS_BADGE.stopped
    : null;

  return (
    <div className="flex-1 min-h-0 flex relative overflow-hidden">
      {/* Desktop Collapsible Thread Sidebar */}
      {desktopSidebarOpen && (
        <aside className="hidden lg:flex w-[264px] xl:w-[280px] shrink-0 flex-col border-r border-slate-200 dark:border-slate-800 bg-[#F6F3EC]/80 dark:bg-[#141311] min-h-0">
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

      {/* Center Orca Bot Canvas */}
      <div className="flex-1 min-w-0 min-h-0 flex flex-col bg-[#FCFBF8] dark:bg-[#171614]">
        {/* Minimal Single-Row Top Bar */}
        <div className="h-12 px-3 sm:px-5 border-b border-slate-200/80 dark:border-slate-800/80 flex items-center justify-between gap-2 shrink-0">
          <div className="flex items-center gap-2 min-w-0">
            <button
              type="button"
              onClick={toggleSidebar}
              className="p-1.5 rounded-lg text-slate-500 hover:text-slate-900 dark:text-slate-400 dark:hover:text-slate-100 hover:bg-[#EEEAE0] dark:hover:bg-[#22201D] transition-colors shrink-0"
              aria-label="切换对话与任务边栏"
              title="切换边栏"
            >
              <PanelLeft className="w-4 h-4" />
            </button>

            <div className="flex items-center gap-2 min-w-0">
              <span className="text-sm font-semibold text-slate-900 dark:text-[#F3EFE6] truncate">
                {selectedTask
                  ? `#${selectedTask.id} ${selectedTask.title}`
                  : activeGlobalConv
                  ? activeGlobalConv.title
                  : "新对话"}
              </span>

              {selectedTask && selectedBadge ? (
                <span className="hidden sm:inline-flex items-center gap-1.5 shrink-0">
                  <span className={`px-1.5 py-0.5 rounded border text-[10.5px] ${selectedBadge.cls}`}>
                    {selectedBadge.label}
                  </span>
                  <span className="text-[11px] font-mono text-slate-400 tabular-nums">
                    第{selectedTask.round_no}轮
                    {taskOverview
                      ? ` · 覆盖${taskOverview.coverage.coverage_pct.toFixed(0)}%`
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
                {(selectedTask.status === "running" || selectedTask.status === "settling") && (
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
                          value={workerEdits[selectedTask.id] ?? String(selectedTask.max_workers)}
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

                {/* Inspector Toggle Buttons */}
                <button
                  type="button"
                  onClick={() => setInspectorTab((t) => (t === "live" ? null : "live"))}
                  className={`inline-flex items-center gap-1.5 rounded-lg px-2.5 py-1 text-xs font-medium border transition-colors ${
                    inspectorTab === "live"
                      ? "bg-[#1A1917] text-[#FAF8F4] border-[#1A1917] dark:bg-[#F3EFE6] dark:text-[#141311] dark:border-[#F3EFE6]"
                      : "border-slate-200 dark:border-slate-700 bg-[#FCFBF8] dark:bg-[#22201D] text-slate-700 dark:text-slate-200 hover:bg-slate-100 dark:hover:bg-[#2C2925]"
                  }`}
                >
                  <span
                    className={`w-1.5 h-1.5 rounded-full ${
                      selectedTask.status === "running" || selectedTask.status === "settling"
                        ? "bg-emerald-500 animate-pulse"
                        : "bg-slate-400"
                    }`}
                  />
                  <span>实时监控</span>
                  {runningIntents.length > 0 && (
                    <span className="font-mono text-[10.5px]">({runningIntents.length})</span>
                  )}
                </button>

                <button
                  type="button"
                  onClick={() => setInspectorTab((t) => (t === "loot" ? null : "loot"))}
                  className={`inline-flex items-center gap-1 rounded-lg px-2.5 py-1 text-xs font-medium border transition-colors ${
                    inspectorTab === "loot"
                      ? "bg-[#1A1917] text-[#FAF8F4] border-[#1A1917] dark:bg-[#F3EFE6] dark:text-[#141311] dark:border-[#F3EFE6]"
                      : "border-slate-200 dark:border-slate-700 bg-[#FCFBF8] dark:bg-[#22201D] text-slate-700 dark:text-slate-200 hover:bg-slate-100 dark:hover:bg-[#2C2925]"
                  }`}
                >
                  <span>战利品</span>
                  {selectedTaskFindingTotal > 0 && (
                    <span className="font-mono text-[10.5px]">({selectedTaskFindingTotal})</span>
                  )}
                </button>
              </>
            ) : (
              <>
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
                                      extractActivityTargetPreview(tk.detail) || tk.summary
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

        {/* Slim Alerts & Live Ticker Strip */}
        {summary && !summary.llm_configured && (
          <div className="px-4 py-1.5 border-b border-amber-300/70 dark:border-amber-500/30 bg-amber-50 dark:bg-amber-500/10 flex items-center justify-between gap-3 text-xs shrink-0">
            <div className="flex items-center gap-1.5 text-amber-800 dark:text-amber-200 truncate">
              <ShieldAlert className="w-3.5 h-3.5 shrink-0" />
              <span className="truncate">尚未激活大模型 (LLM) 配置，请先前往系统设置启用节点。</span>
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

        {selectedTask &&
          (selectedTask.status === "running" || selectedTask.status === "settling") &&
          inspectorTab === null && (
            <div className="h-9 px-4 border-b border-slate-200/80 dark:border-slate-800/80 bg-[#FAF8F4] dark:bg-[#141311] flex items-center justify-between gap-2 text-xs shrink-0">
              <div className="flex items-center gap-2 min-w-0 flex-1">
                <span className="w-1.5 h-1.5 rounded-full bg-emerald-500 animate-pulse shrink-0" />
                <span className="font-medium text-emerald-700 dark:text-emerald-300 shrink-0">
                  执行中 ({runningIntents.length} 活跃)
                </span>
                <span className="font-mono text-[11px] text-slate-600 dark:text-slate-300 truncate">
                  {taskActivity[0]
                    ? `${taskActivity[0].worker} · ${taskActivity[0].tool || taskActivity[0].kind} · ${
                        extractActivityTargetPreview(taskActivity[0].detail) || taskActivity[0].summary
                      }`
                    : "等待 Agent 动作回传..."}
                </span>
              </div>
              <button
                type="button"
                onClick={() => setInspectorTab("live")}
                className="inline-flex items-center gap-1 text-[11px] font-semibold text-slate-900 dark:text-[#F3EFE6] hover:underline shrink-0"
              >
                <span>展开实时监控</span>
                <ArrowRight className="w-3 h-3" />
              </button>
            </div>
          )}

        {/* Centered Airy Message Stream */}
        <div className="flex-1 overflow-y-auto min-h-0">
          <div className="max-w-[820px] mx-auto w-full px-4 sm:px-6 py-6 space-y-6">
            {messages.length === 0 ? (
              <div className="pt-8 pb-4 flex flex-col items-center text-center">
                <AgentAvatar
                  avatar={currentChatAgent?.avatar || "compass"}
                  color={currentChatAgent?.color || "amber"}
                  size="lg"
                />
                <h3 className="mt-3.5 text-base sm:text-lg font-semibold tracking-tight text-slate-900 dark:text-[#F8F5EE]">
                  {selectedTask
                    ? `#${selectedTask.id} ${selectedTask.title}`
                    : "今天想排查或推进什么？"}
                </h3>
                {selectedTask ? (
                  <div className="mt-2.5 max-w-xl w-full rounded-xl border border-slate-200 dark:border-slate-800 bg-[#FAF8F4] dark:bg-[#1A1917] px-4 py-2.5 text-left text-xs text-slate-600 dark:text-slate-300 flex items-start gap-2">
                    <Target className="w-3.5 h-3.5 mt-0.5 shrink-0 text-slate-700 dark:text-slate-200" />
                    <span className="break-words">{selectedTask.goal}</span>
                  </div>
                ) : (
                  <p className="mt-1.5 text-xs text-slate-500 dark:text-slate-400 max-w-md">
                    直接向「{currentChatAgent?.name || selectedAgentKey}」下达指令：盘点资产、派发任务、明文复测战利品或触发系统进化。
                  </p>
                )}

                <div className="mt-6 grid grid-cols-1 sm:grid-cols-2 gap-2.5 w-full max-w-xl">
                  {quickPrompts.map((q) => (
                    <button
                      key={q}
                      type="button"
                      onClick={() => void sendMessage(q)}
                      className="p-3 rounded-xl border border-slate-200 dark:border-slate-800 bg-[#FAF8F4] dark:bg-[#1B1A17] hover:border-slate-400 dark:hover:border-slate-600 text-left text-xs text-slate-700 dark:text-slate-200 transition-colors"
                    >
                      {q}
                    </button>
                  ))}
                </div>
              </div>
            ) : (
              messages.map((m) => (
                <ChatMessageItem
                  key={m.id}
                  message={m}
                  agent={currentChatAgent}
                  agentFallbackName={currentChatAgentKey}
                  onCopy={(txt) => void handleCopyPlain(`msg-${m.id}`, txt)}
                  copied={copiedSecretKey === `msg-${m.id}`}
                />
              ))
            )}

            {(sending || continuingTask) && (
              <div className="flex items-center gap-2.5 text-xs text-slate-500 dark:text-slate-400">
                <AgentAvatar
                  avatar={currentChatAgent?.avatar}
                  color={currentChatAgent?.color}
                  size="sm"
                />
                <span className="inline-flex items-center gap-1.5">
                  <Sparkles className="w-3.5 h-3.5 animate-pulse" />
                  <span>正在思考并调用工具...</span>
                </span>
              </div>
            )}
            <div ref={chatEndRef} />
          </div>
        </div>

        {/* Floating Orca-Style Bottom Composer */}
        <div className="max-w-[820px] mx-auto w-full px-3 sm:px-5 pb-3 sm:pb-4 pt-1 shrink-0">
          <div className="relative bg-[#FAF8F4] dark:bg-[#1E1D1A] border border-slate-300/80 dark:border-slate-700/80 rounded-2xl shadow-[0_2px_10px_rgba(24,22,19,0.05)] focus-within:border-slate-500 dark:focus-within:border-slate-500 transition-colors">
            {/* @ Mention Popover */}
            {showMentions && mentions.length > 0 && (
              <div className="absolute bottom-full left-0 right-0 mb-2 sg-card shadow-xl max-h-52 overflow-y-auto z-30 p-1">
                {mentions.map((mt, idx) => (
                  <button
                    key={`${mt.kind}-${mt.id}`}
                    type="button"
                    onClick={() => insertMention(mt.label)}
                    className={`w-full px-3 py-1.5 text-left text-xs rounded-lg flex items-center justify-between gap-2 transition-colors ${
                      idx === mentionIndex
                        ? "bg-[#EEEAE0] dark:bg-[#2A2824]"
                        : "hover:bg-slate-100 dark:hover:bg-slate-800"
                    }`}
                  >
                    <span className="font-mono font-semibold text-slate-900 dark:text-slate-100 truncate">
                      {mt.label}
                    </span>
                    <span className="text-slate-400 shrink-0">{mt.detail}</span>
                  </button>
                ))}
              </div>
            )}

            {/* Task Send-Mode Micro-Bar */}
            {selectedTask && (
              <div className="px-3 pt-2 pb-0.5 flex items-center justify-between gap-2 text-[11px] flex-wrap">
                <div className="inline-flex items-center gap-1 p-0.5 rounded-lg bg-[#EEEAE0] dark:bg-[#151412]">
                  {isTaskTerminalOrPaused(selectedTask.status) ? (
                    <>
                      <button
                        type="button"
                        onClick={() => setTaskSendMode("continue")}
                        className={`px-2 py-0.5 rounded-md font-medium transition-colors ${
                          taskSendMode === "continue"
                            ? "bg-[#1A1917] text-[#FAF8F4] dark:bg-[#F3EFE6] dark:text-[#141311]"
                            : "text-slate-600 dark:text-slate-400"
                        }`}
                      >
                        发送并续跑任务
                      </button>
                      <button
                        type="button"
                        onClick={() => setTaskSendMode("chat")}
                        className={`px-2 py-0.5 rounded-md font-medium transition-colors ${
                          taskSendMode === "chat"
                            ? "bg-[#1A1917] text-[#FAF8F4] dark:bg-[#F3EFE6] dark:text-[#141311]"
                            : "text-slate-600 dark:text-slate-400"
                        }`}
                      >
                        仅对话提问
                      </button>
                    </>
                  ) : (
                    <>
                      <button
                        type="button"
                        onClick={() => setTaskSendMode("chat")}
                        className={`px-2 py-0.5 rounded-md font-medium transition-colors ${
                          taskSendMode === "chat"
                            ? "bg-[#1A1917] text-[#FAF8F4] dark:bg-[#F3EFE6] dark:text-[#141311]"
                            : "text-slate-600 dark:text-slate-400"
                        }`}
                      >
                        对话提问
                      </button>
                      <button
                        type="button"
                        onClick={() => setTaskSendMode("continue")}
                        className={`px-2 py-0.5 rounded-md font-medium transition-colors ${
                          taskSendMode === "continue"
                            ? "bg-[#1A1917] text-[#FAF8F4] dark:bg-[#F3EFE6] dark:text-[#141311]"
                            : "text-slate-600 dark:text-slate-400"
                        }`}
                      >
                        注入指令/纠偏
                      </button>
                    </>
                  )}
                </div>
                <span className="text-slate-400 truncate max-w-[300px] hidden sm:inline">
                  目标：{selectedTask.goal}
                </span>
              </div>
            )}

            {/* Borderless Auto-Growing Textarea */}
            <textarea
              ref={textareaRef}
              rows={1}
              className="w-full bg-transparent px-3.5 pt-2.5 pb-1 text-sm text-slate-900 dark:text-slate-100 placeholder:text-slate-400 dark:placeholder:text-slate-500 resize-none focus:outline-none min-h-[44px] max-h-[180px]"
              placeholder={
                selectedTask
                  ? `向任务 #${selectedTask.id} 发送指令或提问（@ 引用资产/发现）`
                  : `给 ${currentChatAgent?.name || selectedAgentKey} 下达指令（@ 引用资产/任务）`
              }
              value={chatInput}
              onChange={(e) => void handleChatInputChange(e.target.value)}
              onKeyDown={handleComposerKeyDown}
            />

            {/* Integrated Bottom Toolbar */}
            <div className="px-3 pb-2.5 pt-1 flex items-center justify-between gap-2">
              <div className="flex items-center gap-1.5 relative min-w-0">
                {/* Agent Picker Pill */}
                <div className="relative">
                  <button
                    type="button"
                    aria-label="切换协同 Agent"
                    onClick={() => {
                      setAgentPickerOpen((o) => !o);
                      setQuickMenuOpen(false);
                    }}
                    className="inline-flex items-center gap-1.5 px-2.5 py-1 rounded-full bg-[#EEEAE0] dark:bg-[#272522] hover:bg-[#E4DFD2] dark:hover:bg-[#312E2A] text-xs font-medium text-slate-800 dark:text-slate-100 transition-colors max-w-[170px]"
                  >
                    <Bot className="w-3.5 h-3.5 shrink-0" />
                    <span className="truncate">{currentChatAgent?.name || currentChatAgentKey}</span>
                    <ChevronDown className="w-3 h-3 shrink-0 text-slate-400" />
                  </button>

                  {agentPickerOpen && (
                    <div className="absolute bottom-full left-0 mb-2 w-64 max-w-[85vw] sg-card shadow-xl p-1.5 z-30 max-h-64 overflow-y-auto space-y-0.5">
                      <div className="px-2 py-1 text-[10.5px] font-semibold text-slate-400">
                        选择协同 Agent
                      </div>
                      {enabledAgents.map((ag) => (
                        <button
                          key={ag.key}
                          type="button"
                          onClick={() => void handleSelectComposerAgent(ag.key)}
                          className={`w-full flex items-center gap-2 px-2 py-1.5 rounded-lg text-left text-xs transition-colors ${
                            ag.key === currentChatAgentKey
                              ? "bg-[#EEEAE0] dark:bg-[#2A2824] font-semibold"
                              : "hover:bg-slate-100 dark:hover:bg-slate-800"
                          }`}
                        >
                          <AgentAvatar avatar={ag.avatar} color={ag.color} size="sm" />
                          <div className="min-w-0 flex-1">
                            <div className="truncate text-slate-900 dark:text-slate-100">
                              {ag.name}
                            </div>
                            <div className="text-[10.5px] text-slate-400 truncate">{ag.role}</div>
                          </div>
                        </button>
                      ))}
                    </div>
                  )}
                </div>

                {/* @ Mention Trigger Button */}
                <button
                  type="button"
                  onClick={() => {
                    setChatInput((prev) => (prev.endsWith("@") ? prev : `${prev}@`));
                    textareaRef.current?.focus();
                    void triggerMentionQuery("");
                  }}
                  className="p-1.5 rounded-lg text-slate-500 hover:text-slate-900 dark:text-slate-400 dark:hover:text-slate-100 hover:bg-[#EEEAE0] dark:hover:bg-[#272522] transition-colors"
                  title="引用任务或资产 (@)"
                  aria-label="插入 @ 引用"
                >
                  <AtSign className="w-3.5 h-3.5" />
                </button>

                {/* Quick Actions Popover */}
                <div className="relative">
                  <button
                    type="button"
                    onClick={() => {
                      setQuickMenuOpen((o) => !o);
                      setAgentPickerOpen(false);
                    }}
                    className="p-1.5 rounded-lg text-slate-500 hover:text-slate-900 dark:text-slate-400 dark:hover:text-slate-100 hover:bg-[#EEEAE0] dark:hover:bg-[#272522] transition-colors"
                    title="快捷指令"
                    aria-label="快捷指令菜单"
                  >
                    <Sparkles className="w-3.5 h-3.5" />
                  </button>
                  {quickMenuOpen && (
                    <div className="absolute bottom-full left-0 mb-2 w-72 max-w-[85vw] sg-card shadow-xl p-1.5 z-30 space-y-0.5">
                      <div className="px-2 py-1 text-[10.5px] font-semibold text-slate-400">
                        快捷动作
                      </div>
                      {quickPrompts.map((q) => (
                        <button
                          key={q}
                          type="button"
                          onClick={() => void sendMessage(q)}
                          className="w-full px-2.5 py-1.5 rounded-lg text-left text-xs text-slate-700 dark:text-slate-200 hover:bg-[#EEEAE0] dark:hover:bg-[#2A2824]"
                        >
                          {q}
                        </button>
                      ))}
                      {selectedTask && (
                        <button
                          type="button"
                          onClick={() => {
                            setQuickMenuOpen(false);
                            setInspectorTab("loot");
                            void handleGenerateTaskLootReport();
                          }}
                          className="w-full px-2.5 py-1.5 rounded-lg text-left text-xs font-medium text-emerald-700 dark:text-emerald-300 hover:bg-emerald-500/10 border-t border-slate-200 dark:border-slate-800 mt-1 pt-2"
                        >
                          复测候选并生成明文战利品简报
                        </button>
                      )}
                    </div>
                  )}
                </div>
              </div>

              <div className="flex items-center gap-2 shrink-0">
                <span className="hidden sm:inline text-[11px] text-slate-400">
                  Enter {primaryActionLabel}
                </span>
                <button
                  type="button"
                  disabled={sending || continuingTask || !chatInput.trim()}
                  onClick={handleComposerSubmit}
                  className="w-8 h-8 rounded-xl inline-flex items-center justify-center bg-[#1A1917] hover:bg-[#2F2D29] text-[#FAF8F4] dark:bg-[#F3EFE6] dark:hover:bg-[#E5DFD3] dark:text-[#141311] disabled:opacity-40 disabled:pointer-events-none transition-colors"
                  title={primaryActionLabel}
                  aria-label={primaryActionLabel}
                >
                  <ArrowUp className="w-4 h-4" />
                </button>
              </div>
            </div>
          </div>
        </div>
      </div>

      {/* Right Inspector Panel (Docked on xl+, Slide-over on < xl) */}
      {selectedTask && inspectorTab !== null && (
        <>
          <aside className="hidden xl:flex w-[390px] 2xl:w-[430px] border-l border-slate-200 dark:border-slate-800 shrink-0 min-h-0 flex-col">
            <CommandInspector
              activeTab={inspectorTab}
              onTabChange={setInspectorTab}
              onClose={() => setInspectorTab(null)}
              taskStatus={selectedTask.status}
              runningIntents={runningIntents}
              latestByWorker={latestByWorker}
              steerMap={steerMap}
              setSteerMap={setSteerMap}
              onSteerIntent={handleSteerIntent}
              onRefreshRealtime={handleRefreshRealtime}
              liveStreamPaused={liveStreamPaused}
              onToggleStreamPaused={handleToggleStreamPaused}
              workerFilter={workerFilter}
              setWorkerFilter={setWorkerFilter}
              activityWorkers={activityWorkers}
              totalActivityCount={taskActivity.length}
              errorActivityCount={taskActivity.filter((a) => Boolean(a.is_error)).length}
              filteredActivities={filteredActivities}
              visibleLimit={activityVisibleLimit}
              onShowMore={() => setActivityVisibleLimit((v) => v + 40)}
              expandedActivityIds={expandedActivityIds}
              activityDetailCache={activityDetailCache}
              loadingActivityDetailId={loadingActivityDetailId}
              onToggleActivityDetail={handleToggleActivityDetail}
              totalIntentsCount={taskOverview?.intents.length ?? 0}
              sortedIntents={sortedIntents}
              onRerunBlockedIntents={handleRerunBlockedIntents}
              newGoalText={newGoalText}
              setNewGoalText={setNewGoalText}
              addingGoal={addingGoal}
              onAddGoalAndRevive={handleAddGoalAndRevive}
              goals={taskOverview?.goals ?? []}
              taskFindings={taskFindings}
              taskReports={taskReports}
              loadingLoot={loadingLoot}
              retestingFid={retestingFid}
              onRetestFinding={(fid) => void handleRetestInline(fid)}
              genReportBusy={genReportBusy}
              onGenerateTaskLootReport={() => void handleGenerateTaskLootReport()}
              onNavigate={onNavigate}
              copiedSecretKey={copiedSecretKey}
              onCopyPlain={(k, v) => void handleCopyPlain(k, v)}
            />
          </aside>

          <div className="xl:hidden fixed inset-0 z-40 flex justify-end">
            <div
              className="fixed inset-0 bg-[#11100F]/50"
              onClick={() => setInspectorTab(null)}
            />
            <div className="relative z-10 w-full max-w-[420px] h-full border-l border-slate-200 dark:border-slate-800 shadow-2xl flex flex-col min-h-0">
              <CommandInspector
                activeTab={inspectorTab}
                onTabChange={setInspectorTab}
                onClose={() => setInspectorTab(null)}
                taskStatus={selectedTask.status}
                runningIntents={runningIntents}
                latestByWorker={latestByWorker}
                steerMap={steerMap}
                setSteerMap={setSteerMap}
                onSteerIntent={handleSteerIntent}
                onRefreshRealtime={handleRefreshRealtime}
                liveStreamPaused={liveStreamPaused}
                onToggleStreamPaused={handleToggleStreamPaused}
                workerFilter={workerFilter}
                setWorkerFilter={setWorkerFilter}
                activityWorkers={activityWorkers}
                totalActivityCount={taskActivity.length}
                errorActivityCount={taskActivity.filter((a) => Boolean(a.is_error)).length}
                filteredActivities={filteredActivities}
                visibleLimit={activityVisibleLimit}
                onShowMore={() => setActivityVisibleLimit((v) => v + 40)}
                expandedActivityIds={expandedActivityIds}
                activityDetailCache={activityDetailCache}
                loadingActivityDetailId={loadingActivityDetailId}
                onToggleActivityDetail={handleToggleActivityDetail}
                totalIntentsCount={taskOverview?.intents.length ?? 0}
                sortedIntents={sortedIntents}
                onRerunBlockedIntents={handleRerunBlockedIntents}
                newGoalText={newGoalText}
                setNewGoalText={setNewGoalText}
                addingGoal={addingGoal}
                onAddGoalAndRevive={handleAddGoalAndRevive}
                goals={taskOverview?.goals ?? []}
                taskFindings={taskFindings}
                taskReports={taskReports}
                loadingLoot={loadingLoot}
                retestingFid={retestingFid}
                onRetestFinding={(fid) => void handleRetestInline(fid)}
                genReportBusy={genReportBusy}
                onGenerateTaskLootReport={() => void handleGenerateTaskLootReport()}
                onNavigate={onNavigate}
                copiedSecretKey={copiedSecretKey}
                onCopyPlain={(k, v) => void handleCopyPlain(k, v)}
              />
            </div>
          </div>
        </>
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

const ChatMessageItem = memo(function ChatMessageItem({
  message,
  agent,
  agentFallbackName,
  onCopy,
  copied,
}: {
  message: ConversationMessage;
  agent?: AgentRecord;
  agentFallbackName: string;
  onCopy: (content: string) => void;
  copied: boolean;
}) {
  const [traceOpen, setTraceOpen] = useState(false);
  const isUser = message.role === "user";

  if (isUser) {
    return (
      <div className="flex flex-col items-end min-w-0">
        <div className="max-w-[85%] sm:max-w-[78%] rounded-2xl rounded-br-md px-4 py-2.5 bg-[#EEEAE0] dark:bg-[#252320] text-slate-900 dark:text-[#F3EFE6] text-[14px] leading-relaxed whitespace-pre-wrap break-words">
          {message.content}
        </div>
        <span className="text-[10.5px] text-slate-400 mt-1 px-1">
          {formatDateTime(message.created_at)}
        </span>
      </div>
    );
  }

  const traces = message.tool_calls || [];
  const totalMs = traces.reduce((sum, t) => sum + (t.duration_ms || 0), 0);
  const hasErr = traces.some((t) => t.is_error);

  return (
    <div className="w-full space-y-2 min-w-0 group">
      <div className="flex items-center justify-between gap-2">
        <div className="flex items-center gap-2 min-w-0">
          <AgentAvatar avatar={agent?.avatar} color={agent?.color} size="sm" />
          <span className="text-xs font-semibold text-slate-800 dark:text-slate-100 truncate">
            {agent?.name || agentFallbackName}
          </span>
          <span className="text-[11px] text-slate-400 shrink-0">
            {formatDateTime(message.created_at)}
          </span>
        </div>
        <button
          type="button"
          onClick={() => onCopy(message.content)}
          className="opacity-0 group-hover:opacity-100 focus:opacity-100 inline-flex items-center gap-1 px-2 py-0.5 rounded text-[11px] text-slate-400 hover:text-slate-700 dark:hover:text-slate-200 hover:bg-[#EEEAE0] dark:hover:bg-[#24221F] transition-opacity"
          title="复制回复"
        >
          {copied ? (
            <>
              <Check className="w-3 h-3 text-emerald-500" />
              <span>已复制</span>
            </>
          ) : (
            <>
              <Copy className="w-3 h-3" />
              <span>复制</span>
            </>
          )}
        </button>
      </div>

      {/* Orca-style Collapsible Tool Steps Pill */}
      {traces.length > 0 && (
        <div className="space-y-2">
          <button
            type="button"
            onClick={() => setTraceOpen((o) => !o)}
            className="inline-flex items-center gap-1.5 px-2.5 py-1 rounded-full border border-slate-200 dark:border-slate-700/80 bg-[#FAF8F4] dark:bg-[#1E1D1A] hover:bg-[#EEEAE0] dark:hover:bg-[#262420] text-[11.5px] text-slate-600 dark:text-slate-300 transition-colors"
          >
            <span
              className={`w-1.5 h-1.5 rounded-full ${hasErr ? "bg-rose-500" : "bg-emerald-500"}`}
            />
            <Wrench className="w-3 h-3 text-slate-400" />
            <span>
              已调用 {traces.length} 个工具 · {totalMs}ms
            </span>
            {traceOpen ? (
              <ChevronDown className="w-3 h-3 text-slate-400" />
            ) : (
              <ChevronRight className="w-3 h-3 text-slate-400" />
            )}
          </button>

          {traceOpen && (
            <div className="border-l-2 border-slate-200 dark:border-slate-700 pl-3 ml-1.5 space-y-2">
              {traces.map((tr, idx) => (
                <div
                  key={idx}
                  className="rounded-xl border border-slate-200 dark:border-slate-800 bg-[#FAF8F4] dark:bg-[#141311] p-2.5 text-xs space-y-1 min-w-0"
                >
                  <div className="flex items-center justify-between gap-2 font-mono">
                    <span
                      className={
                        tr.is_error
                          ? "text-rose-600 dark:text-rose-400 font-semibold"
                          : "text-slate-900 dark:text-[#F3EFE6] font-semibold"
                      }
                    >
                      {tr.tool}
                    </span>
                    <span className="text-[10.5px] text-slate-400 tabular-nums shrink-0">
                      {tr.duration_ms}ms
                    </span>
                  </div>
                  {tr.input_preview && (
                    <div className="text-[11px] text-slate-500 dark:text-slate-400 font-mono truncate">
                      入参: {tr.input_preview}
                    </div>
                  )}
                  {tr.output_preview && (
                    <div className="text-[11px] text-slate-700 dark:text-slate-300 font-mono whitespace-pre-wrap break-all max-h-40 overflow-y-auto">
                      {tr.output_preview}
                    </div>
                  )}
                </div>
              ))}
            </div>
          )}
        </div>
      )}

      <div className="pl-0.5 min-w-0">
        <MarkdownContent content={message.content} />
      </div>
    </div>
  );
});
