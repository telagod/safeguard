import {
  Dispatch,
  FormEvent,
  KeyboardEvent,
  memo,
  RefObject,
  SetStateAction,
  useCallback,
  useEffect,
  useMemo,
  useRef,
  useState,
} from "react";
import {
  Activity,
  ArrowRight,
  Bot,
  ChevronDown,
  ChevronRight,
  ClipboardCopy,
  Check,
  Cpu,
  Database,
  FileText,
  Layers,
  MessageSquarePlus,
  Pause,
  Play,
  Plus,
  RefreshCw,
  RotateCcw,
  Send,
  ShieldAlert,
  Sparkles,
  Square,
  Target,
  Terminal,
  Trash2,
  Wrench,
} from "lucide-react";
import { AgentAvatar } from "../components/AgentAvatar";
import { CodeBlock } from "../components/CodeBlock";
import { Drawer, Modal } from "../components/Modal";
import { api, subscribeEvents } from "../lib/api";
import {
  formatDateTime,
  formatNumber,
  formatTimeAgo,
  RISK_BADGE,
  TASK_STATUS_BADGE,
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

interface CollectionItem {
  id: number;
  name: string;
  asset_count: number;
}

interface MentionItem {
  kind: string;
  id: number;
  label: string;
  detail: string;
}

interface ExplorationNodeItem {
  id: number;
  kind: string;
  state: string;
  priority: number;
  summary: string;
  owner: string;
  created_at: number;
}

interface TaskConstraintItem {
  id: number;
  kind: string;
  text: string;
}

interface TaskGraphOverview {
  task: Task;
  round_no: number;
  coverage: { scoped_total: number; tested_total: number; coverage_pct: number };
  constraints: TaskConstraintItem[];
  goals: ExplorationNodeItem[];
  intents: ExplorationNodeItem[];
  facts: ExplorationNodeItem[];
  findings: ExplorationNodeItem[];
  hints: ExplorationNodeItem[];
}

interface TaskActivityItem {
  id?: number;
  task_id?: number;
  node_id?: number | null;
  worker: string;
  kind: string;
  tool: string;
  is_error?: boolean;
  summary: string;
  detail?: string;
  input_tokens?: number;
  output_tokens?: number;
  cache_read_tokens?: number;
  created_at: number;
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

type MissionFilter = "all" | "running" | "paused" | "completed" | "stopped";
type TaskWorkspaceTab = "chat" | "goals" | "loot";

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

function extractActivityTargetPreview(detail?: string): string {
  if (!detail) return "";
  const trimmed = detail.trim();
  if (!trimmed) return "";
  if (trimmed.startsWith("{")) {
    try {
      const obj = JSON.parse(trimmed) as Record<string, unknown>;
      if (typeof obj.command === "string" && obj.command.trim()) {
        return `$ ${obj.command.trim().replace(/\s+/g, " ").slice(0, 140)}`;
      }
      for (const k of ["url", "query", "target", "path", "intent_id", "message"]) {
        const val = obj[k];
        if (typeof val === "string" && val.trim()) {
          return `${k}: ${val.trim().replace(/\s+/g, " ").slice(0, 140)}`;
        }
        if (typeof val === "number") {
          return `${k}: ${val}`;
        }
      }
    } catch {
      // fall through to plain text preview
    }
  }
  const firstLine = trimmed.split(/\r?\n/)[0]?.trim() ?? "";
  return firstLine.slice(0, 140);
}

function workerOrderWeight(name: string): number {
  if (name === "planner") return 0;
  if (name.startsWith("worker-")) {
    const n = Number.parseInt(name.slice(7), 10);
    return Number.isFinite(n) ? 1 + n : 50;
  }
  return 100;
}

function isTaskTerminalOrPaused(status: string): boolean {
  return (
    status === "paused" ||
    status === "completed" ||
    status === "stopped" ||
    status === "failed" ||
    status === "timeout"
  );
}

export function HomePage({
  summary,
  refreshSignal,
  initialTaskId,
  onClearInitialTask,
  onRefresh,
  onNavigate,
  onJumpCategory,
  onOpenAgentBuilder,
  notify,
}: {
  summary: DashboardSummary | null;
  refreshSignal: number;
  initialTaskId?: number | null;
  onClearInitialTask?: () => void;
  onRefresh: () => void;
  onNavigate: (p: PageId) => void;
  onJumpCategory: (cat: string) => void;
  onOpenAgentBuilder: () => void;
  notify: (kind: "success" | "error" | "info", msg: string) => void;
}) {
  // New task modal / dispatcher state
  const [dispatchOpen, setDispatchOpen] = useState(false);
  const [goal, setGoal] = useState("");
  const [scopeMode, setScopeMode] = useState<"free" | "category" | "collection">("free");
  const [scopeCat, setScopeCat] = useState("web_app");
  const [scopeColId, setScopeColId] = useState<string>("");
  const [dispatchAgent, setDispatchAgent] = useState("worker");
  const [dispatchWorkers, setDispatchWorkers] = useState("");
  const [dispatching, setDispatching] = useState(false);
  const [collections, setCollections] = useState<CollectionItem[]>([]);

  // Unified Mission Selection: null = Global Dispatch Room, number = Task #id Workspace
  const [selectedTaskId, setSelectedTaskId] = useState<number | null>(null);
  const [missionFilter, setMissionFilter] = useState<MissionFilter>("all");
  const [taskSubTab, setTaskSubTab] = useState<TaskWorkspaceTab>("chat");

  // Task Workspace Live Data
  const [taskOverview, setTaskOverview] = useState<TaskGraphOverview | null>(null);
  const [taskActivity, setTaskActivity] = useState<TaskActivityItem[]>([]);
  const [taskFindings, setTaskFindings] = useState<Finding[]>([]);
  const [taskReports, setTaskReports] = useState<ActionReport[]>([]);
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

  // All-tasks & concurrency drawer
  const [tasksDrawerOpen, setTasksDrawerOpen] = useState(false);
  const [allTasks, setAllTasks] = useState<Task[]>([]);
  const [loadingTasks, setLoadingTasks] = useState(false);
  const [drawerFilter, setDrawerFilter] = useState<MissionFilter | "queued">("all");
  const [workerEdits, setWorkerEdits] = useState<Record<number, string>>({});
  const [savingTaskId, setSavingTaskId] = useState<number | null>(null);
  const [batchBusy, setBatchBusy] = useState(false);

  // Agent roster & shared persistent conversation state (used both for task & global mode)
  const [selectedAgentKey, setSelectedAgentKey] = useState<string>("dispatcher");
  const [conversations, setConversations] = useState<Conversation[]>([]);
  const [activeConvId, setActiveConvId] = useState<number | null>(null);
  const [activeConvAgent, setActiveConvAgent] = useState<string>("dispatcher");
  const [messages, setMessages] = useState<ConversationMessage[]>([]);
  const [chatInput, setChatInput] = useState("");
  const [sending, setSending] = useState(false);
  const [continuingTask, setContinuingTask] = useState(false);
  const [mentions, setMentions] = useState<MentionItem[]>([]);
  const [showMentions, setShowMentions] = useState(false);
  const [expandedTraceMsgIds, setExpandedTraceMsgIds] = useState<Record<number, boolean>>({});
  const chatEndRef = useRef<HTMLDivElement | null>(null);
  const selectedTaskIdRef = useRef<number | null>(null);
  const liveStreamPausedRef = useRef<boolean>(false);
  const taskActivityRef = useRef<TaskActivityItem[]>([]);
  const debouncedReloadRef = useRef<number | null>(null);
  const realtimeInFlightRef = useRef<boolean>(false);
  const realtimeAbortRef = useRef<AbortController | null>(null);
  const lootInFlightRef = useRef<boolean>(false);
  const lootAbortRef = useRef<AbortController | null>(null);
  const pendingSseTickersRef = useRef<Record<number, LiveTaskTicker>>({});
  const pendingSseActivitiesRef = useRef<TaskActivityItem[]>([]);
  const sseBatchFlushRef = useRef<number | null>(null);

  selectedTaskIdRef.current = selectedTaskId;
  liveStreamPausedRef.current = liveStreamPaused;
  taskActivityRef.current = taskActivity;

  const agents = summary?.agents ?? [];
  const enabledAgents = agents.filter((a) => a.enabled);
  const missionTasks = allTasks.length > 0 ? allTasks : summary?.tasks.recent ?? [];

  const runningTasks = useMemo(
    () => missionTasks.filter((t) => t.status === "running" || t.status === "settling"),
    [missionTasks]
  );

  const selectedTask: Task | null = useMemo(() => {
    if (!selectedTaskId) return null;
    return (
      missionTasks.find((t) => t.id === selectedTaskId) ??
      (taskOverview?.task.id === selectedTaskId ? taskOverview.task : null)
    );
  }, [selectedTaskId, missionTasks, taskOverview]);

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
    agents.find((a) => a.key === currentChatAgentKey) ?? agents[0];

  useEffect(() => {
    if (initialTaskId && initialTaskId > 0) {
      setSelectedTaskId(initialTaskId);
      setTaskSubTab("chat");
      onClearInitialTask?.();
    }
  }, [initialTaskId, onClearInitialTask]);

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

  useEffect(() => {
    api
      .get<{ items: CollectionItem[] }>("/collections")
      .then((res) => setCollections(res.items || []))
      .catch(() => {});
    void loadAllTasks();
  }, [refreshSignal, loadAllTasks]);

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
    } catch {
      // ignore aborted or transient errors
    } finally {
      if (lootAbortRef.current === ac) {
        lootInFlightRef.current = false;
      }
    }
  }, []);

  const loadGlobalConversations = useCallback(async (agentKey: string) => {
    try {
      const res = await api.get<{ items: Conversation[] }>(
        `/conversations?global_only=true&agent_key=${encodeURIComponent(agentKey)}`
      );
      const list = res.items || [];
      setConversations(list);
      if (list.length > 0) {
        setActiveConvId((prev) => (prev && list.some((c) => c.id === prev) ? prev : list[0].id));
      } else {
        setActiveConvId(null);
        setMessages([]);
      }
    } catch {
      // ignore
    }
  }, []);

  const loadTaskConversation = useCallback(async (tid: number) => {
    try {
      const res = await api.post<{
        conversation: Conversation;
        messages: ConversationMessage[];
      }>(`/tasks/${tid}/conversation`, {});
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
    if (debouncedReloadRef.current !== null) {
      window.clearTimeout(debouncedReloadRef.current);
      debouncedReloadRef.current = null;
    }
    if (selectedTaskId) {
      void loadTaskRealtime(selectedTaskId);
      void loadTaskLoot(selectedTaskId, { force: true });
      void loadTaskConversation(selectedTaskId);
    } else {
      if (realtimeAbortRef.current) realtimeAbortRef.current.abort();
      if (lootAbortRef.current) lootAbortRef.current.abort();
      realtimeInFlightRef.current = false;
      lootInFlightRef.current = false;
      setTaskOverview(null);
      setTaskActivity([]);
      setTaskFindings([]);
      setTaskReports([]);
    }
  }, [selectedTaskId, loadTaskRealtime, loadTaskLoot, loadTaskConversation]);

  // Global conversations when viewing Global Dispatch Room
  useEffect(() => {
    if (!selectedTaskId) {
      void loadGlobalConversations(selectedAgentKey);
    }
  }, [selectedTaskId, selectedAgentKey, loadGlobalConversations]);

  // Refresh loot lazily when switching to the loot tab
  useEffect(() => {
    if (selectedTaskId && taskSubTab === "loot") {
      void loadTaskLoot(selectedTaskId);
    }
  }, [selectedTaskId, taskSubTab, loadTaskLoot]);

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
        if (curTid && (!ev.task_id || Number(ev.task_id) === curTid)) {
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

  // Only load messages on global conversation switch (task conversation loads with messages)
  useEffect(() => {
    if (selectedTaskId) return;
    if (!activeConvId) {
      setMessages([]);
      return;
    }
    api
      .get<{ items: ConversationMessage[] }>(`/conversations/${activeConvId}/messages`)
      .then((res) => {
        setMessages(res.items || []);
        setTimeout(() => chatEndRef.current?.scrollIntoView({ behavior: "smooth" }), 50);
      })
      .catch(() => {});
  }, [activeConvId, selectedTaskId]);

  const handleDispatch = async (e: FormEvent) => {
    e.preventDefault();
    if (!goal.trim()) {
      notify("error", "请输入要下发的调度指令");
      return;
    }
    setDispatching(true);
    try {
      const payload: Record<string, unknown> = {
        goal: goal.trim(),
        agent_key: dispatchAgent,
      };
      if (scopeMode === "category") {
        payload.category = scopeCat;
        payload.only_unprocessed = true;
      } else if (scopeMode === "collection" && scopeColId) {
        payload.collection_ids = [Number(scopeColId)];
      }
      if (dispatchWorkers.trim()) {
        const w = Number.parseInt(dispatchWorkers.trim(), 10);
        if (!Number.isInteger(w) || w < 1 || w > 64) {
          notify("error", "并发 Worker 数需为 1–64 的整数");
          return;
        }
        payload.max_workers = w;
      }
      const res = await api.post<{ task: Task; attached_assets: number }>("/dispatch", payload);
      setGoal("");
      setDispatchWorkers("");
      setDispatchOpen(false);
      notify(
        "success",
        `任务 #${res.task.id} 已派发给 ${dispatchAgent}（关联 ${res.attached_assets} 个资产）`
      );
      await loadAllTasks();
      onRefresh();
      setSelectedTaskId(res.task.id);
      setTaskSubTab("chat");
    } catch (err) {
      notify("error", err instanceof Error ? err.message : "派发失败");
    } finally {
      setDispatching(false);
    }
  };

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
      notify(
        "success",
        `任务 #${tid} 已由「${res.previous_status}」切回运行中并唤醒执行`
      );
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

  const handleChangeTaskConvAgent = async (nextAgentKey: string) => {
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

  const handleAddGoalAndRevive = async (e: FormEvent) => {
    e.preventDefault();
    if (!selectedTaskId || !newGoalText.trim()) return;
    setAddingGoal(true);
    try {
      await api.post(`/tasks/${selectedTaskId}/goals`, { summary: newGoalText.trim() });
      setNewGoalText("");
      notify("success", `已为任务 #${selectedTaskId} 追加目标并唤醒运行`);
      await loadAllTasks();
      await loadTaskRealtime(selectedTaskId);
      onRefresh();
    } catch (err) {
      notify("error", err instanceof Error ? err.message : "追加目标失败");
    } finally {
      setAddingGoal(false);
    }
  };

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

  const handleRetestInline = async (findingId: number) => {
    setRetestingFid(findingId);
    try {
      const res = await api.post<{ verdict: string; summary: string }>(
        `/findings/${findingId}/retests`,
        { note: "控制台发起实时复测，完整明文验证可用性" }
      );
      notify("success", `漏洞 #${findingId} 复测结论：${res.verdict || "completed"}`);
      if (selectedTaskId) {
        await loadTaskLoot(selectedTaskId, { force: true });
      }
      onRefresh();
    } catch (err) {
      notify("error", err instanceof Error ? err.message : "复测失败");
    } finally {
      setRetestingFid(null);
    }
  };

  const handleGenerateTaskLootReport = async (tid: number) => {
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
  };

  const createNewGlobalConversation = async () => {
    try {
      const agName = currentChatAgent?.name || selectedAgentKey;
      const conv = await api.post<Conversation>("/conversations", {
        title: `与 ${agName} 对话`,
        agent_key: selectedAgentKey,
      });
      await loadGlobalConversations(selectedAgentKey);
      setActiveConvId(conv.id);
    } catch (err) {
      notify("error", err instanceof Error ? err.message : "创建会话失败");
    }
  };

  const deleteActiveConversation = async () => {
    if (!activeConvId) return;
    try {
      await api.del(`/conversations/${activeConvId}`);
      setActiveConvId(null);
      if (selectedTaskId) {
        await loadTaskConversation(selectedTaskId);
      } else {
        await loadGlobalConversations(selectedAgentKey);
      }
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
            title: content.slice(0, 24),
            agent_key: selectedAgentKey,
          });
          convId = conv.id;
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
        void loadGlobalConversations(selectedAgentKey);
      }
      onRefresh();
      setTimeout(() => chatEndRef.current?.scrollIntoView({ behavior: "smooth" }), 50);
    } catch (err) {
      notify("error", err instanceof Error ? err.message : "发送失败");
    } finally {
      setSending(false);
    }
  };

  const handlePrimaryComposerAction = () => {
    const txt = chatInput.trim();
    if (!txt) return;
    if (selectedTask && isTaskTerminalOrPaused(selectedTask.status)) {
      void handleContinueTask(selectedTask.id, txt);
    } else {
      void sendMessage();
    }
  };

  const handleChatInputChange = async (val: string) => {
    setChatInput(val);
    const match = val.match(/@([^\s@]*)$/);
    if (match) {
      try {
        const res = await api.get<{ items: MentionItem[] }>(
          `/chat/mentions?q=${encodeURIComponent(match[1])}&limit=8`
        );
        setMentions(res.items || []);
        setShowMentions((res.items || []).length > 0);
      } catch {
        setShowMentions(false);
      }
    } else {
      setShowMentions(false);
    }
  };

  const insertMention = (label: string) => {
    setChatInput((prev) => prev.replace(/@([^\s@]*)$/, `${label} `));
    setShowMentions(false);
  };

  const handleComposerKeyDown = (e: KeyboardEvent<HTMLTextAreaElement>) => {
    if (e.key === "Enter" && !e.shiftKey) {
      e.preventDefault();
      handlePrimaryComposerAction();
    }
  };

  const handleCopyPlain = async (key: string, value: string) => {
    try {
      await navigator.clipboard.writeText(value);
      setCopiedSecretKey(key);
      setTimeout(() => setCopiedSecretKey(null), 1600);
      notify("success", "已复制明文内容");
    } catch {
      notify("error", "剪贴板复制失败");
    }
  };

  const filteredMissionTasks = useMemo(() => {
    return missionTasks.filter((t) => {
      if (missionFilter === "all") return true;
      if (missionFilter === "stopped") {
        return t.status === "stopped" || t.status === "failed" || t.status === "timeout";
      }
      return t.status === missionFilter;
    });
  }, [missionTasks, missionFilter]);

  const totalAssets = summary?.assets.total ?? 0;
  const doneAssets = summary?.assets.by_triage?.done ?? 0;
  const donePct = totalAssets > 0 ? Math.round((doneAssets / totalAssets) * 100) : 0;

  return (
    <div className="space-y-4 min-w-0">
      {!summary?.llm_configured && (
        <div className="rounded-xl border border-amber-300 dark:border-amber-500/40 bg-amber-50 dark:bg-amber-500/10 px-4 py-3 flex flex-wrap items-center justify-between gap-3 text-sm">
          <div className="flex items-center gap-2 text-amber-800 dark:text-amber-200">
            <ShieldAlert className="w-4 h-4 shrink-0" />
            <span>尚未激活大模型 (LLM) 配置，Agent 对话、复测与续跑需要先完成系统设置。</span>
          </div>
          <button
            onClick={() => onNavigate("settings")}
            className="sg-btn-primary text-xs py-1.5"
          >
            前往系统设置
          </button>
        </div>
      )}

      {/* 1. 紧凑数据屏 + 8大资产分类 */}
      <section className="space-y-3">
        <div className="grid grid-cols-1 sm:grid-cols-2 xl:grid-cols-4 gap-3">
          <button
            onClick={() => onNavigate("assets")}
            className="sg-card p-3.5 text-left hover:border-slate-400 dark:hover:border-slate-600 transition-colors"
          >
            <div className="flex items-center justify-between text-xs text-slate-500 dark:text-slate-400">
              <span>资产总盘与处置率</span>
              <Database className="w-4 h-4 text-slate-700 dark:text-slate-200" />
            </div>
            <div className="mt-1.5 flex items-baseline justify-between">
              <span className="text-xl font-bold tabular-nums">{formatNumber(totalAssets)}</span>
              <span className="text-xs font-medium text-emerald-600 dark:text-emerald-400 tabular-nums">
                已完成 {donePct}%
              </span>
            </div>
            <div className="mt-2 h-1.5 rounded-full bg-slate-100 dark:bg-slate-800 overflow-hidden">
              <div
                className="h-full bg-[#1A1917] dark:bg-[#F3EFE6] rounded-full transition-all"
                style={{ width: `${donePct}%` }}
              />
            </div>
          </button>

          <div className="sg-card p-3.5">
            <div className="flex items-center justify-between text-xs text-slate-500 dark:text-slate-400">
              <span>总调度运行态</span>
              <Activity className="w-4 h-4 text-emerald-500" />
            </div>
            <div className="mt-1.5 flex items-baseline justify-between gap-2">
              <span className="text-xl font-bold tabular-nums">
                {summary?.tasks.running ?? 0}
                <span className="text-xs font-normal text-slate-400 ml-1">运行中</span>
              </span>
              <span className="text-xs text-slate-500 dark:text-slate-400 tabular-nums truncate">
                暂停 {summary?.tasks.paused ?? 0} · 完成 {summary?.tasks.completed ?? 0} / 总{" "}
                {summary?.tasks.total ?? 0}
              </span>
            </div>
            <div className="mt-1.5 text-xs text-slate-500 dark:text-slate-400 flex items-center justify-between gap-2">
              <span>脚本库复用</span>
              <span className="font-mono font-semibold text-slate-800 dark:text-slate-200 tabular-nums">
                {summary?.scripts.total_uses ?? 0} 次 ({summary?.scripts.total ?? 0} 个)
              </span>
            </div>
          </div>

          <button
            onClick={() => onNavigate("reports")}
            className="sg-card p-3.5 text-left hover:border-rose-500/50 transition-colors"
          >
            <div className="flex items-center justify-between text-xs text-slate-500 dark:text-slate-400">
              <span>可用战利品简报与漏洞</span>
              <FileText className="w-4 h-4 text-rose-500" />
            </div>
            <div className="mt-1.5 flex items-baseline justify-between">
              <span className="text-xl font-bold tabular-nums">
                {summary?.reports.unread ?? 0}
                <span className="text-xs font-normal text-slate-400 ml-1">未读简报</span>
              </span>
              <span className="text-xs font-medium text-rose-600 dark:text-rose-400 tabular-nums">
                高危+严重 {(summary?.findings.critical ?? 0) + (summary?.findings.high ?? 0)}
              </span>
            </div>
            <div className="mt-1.5 text-xs text-slate-500 dark:text-slate-400 flex items-center justify-between">
              <span>总漏洞 / 总简报</span>
              <span className="tabular-nums">
                {summary?.findings.total ?? 0} / {summary?.reports.total ?? 0}
              </span>
            </div>
          </button>

          <div className="sg-card p-3.5">
            <div className="flex items-center justify-between text-xs text-slate-500 dark:text-slate-400">
              <span>算力与 Token 效率</span>
              <Cpu className="w-4 h-4 text-slate-700 dark:text-slate-200" />
            </div>
            <div className="mt-1.5 flex items-baseline justify-between gap-2">
              <span className="text-xl font-bold tabular-nums">
                {formatNumber(summary?.tokens.today_tokens ?? 0)}
                <span className="text-xs font-normal text-slate-400 ml-1">今日Token</span>
              </span>
              <span className="text-[11px] px-1.5 py-0.5 rounded bg-emerald-500/15 text-emerald-700 dark:text-emerald-300 font-mono shrink-0">
                KV 命中 {(summary?.token_efficiency?.cache_hit_pct ?? 0).toFixed(1)}%
              </span>
            </div>
            <div className="mt-1.5 text-xs text-slate-500 dark:text-slate-400 flex items-center justify-between gap-2">
              <span className="truncate min-w-0 tabular-nums">
                估省 {formatNumber(summary?.token_efficiency?.est_tokens_saved ?? 0)} · 跳过{" "}
                {summary?.token_efficiency?.planner_skips ?? 0} · 去重{" "}
                {summary?.token_efficiency?.tool_dedup_hits ?? 0}
              </span>
              <span className="tabular-nums font-mono shrink-0">
                {summary?.sandbox.mode || "cgroup-v2"}
              </span>
            </div>
          </div>
        </div>

        {/* 8-Category Clickable Strip */}
        <div className="sg-card p-2.5">
          <div className="flex items-center justify-between mb-2 px-1">
            <span className="text-xs font-medium text-slate-500 dark:text-slate-400 flex items-center gap-1.5">
              <Layers className="w-3.5 h-3.5 text-slate-700 dark:text-slate-200" />
              8 大专业资产分类分布（点击直达分类）
            </span>
            <span className="text-[11px] text-slate-400">
              待进化提案：{summary?.evolution.pending_count ?? 0}
            </span>
          </div>
          <div className="grid grid-cols-2 sm:grid-cols-4 xl:grid-cols-8 gap-2">
            {(summary?.assets.taxonomy ?? []).map((cat) => (
              <button
                key={cat.category}
                onClick={() => onJumpCategory(cat.category)}
                className="px-2.5 py-1.5 rounded-lg border border-slate-200 dark:border-slate-800 hover:border-slate-400 dark:hover:border-slate-600 bg-slate-50/70 dark:bg-[#151412] text-left transition-colors min-w-0"
              >
                <div className="text-[11px] font-medium text-slate-700 dark:text-slate-200 truncate">
                  {cat.label}
                </div>
                <div className="mt-0.5 flex items-baseline justify-between gap-1">
                  <span className="text-sm font-bold tabular-nums">{cat.total}</span>
                  {cat.unprocessed > 0 && (
                    <span className="text-[10px] text-amber-600 dark:text-amber-400 tabular-nums">
                      待 {cat.unprocessed}
                    </span>
                  )}
                </div>
              </button>
            ))}
          </div>
        </div>
      </section>

      {/* 2. 统一任务与对话工作台 Header */}
      <section className="space-y-3 min-w-0">
        <div className="sg-card px-4 py-3 flex flex-wrap items-center justify-between gap-2.5">
          <div className="min-w-0">
            <div className="flex items-center gap-2">
              <span className="w-2 h-2 rounded-full bg-[#1A1917] dark:bg-[#F3EFE6]" />
              <h3 className="text-sm font-semibold">总调度台 · 任务与对话统一工作区</h3>
            </div>
            <p className="text-xs text-slate-500 dark:text-slate-400 mt-0.5">
              左侧点选任意任务（含已暂停 / 已停止 / 已完成）即可继续对话下发新指令、查看战利品并生成明文简报。
            </p>
          </div>
          <div className="flex flex-wrap items-center gap-2">
            <button
              type="button"
              onClick={() => setDispatchOpen(true)}
              className="sg-btn-primary text-xs py-1.5 px-3"
            >
              <Plus className="w-3.5 h-3.5" />
              <span>新建并派发任务</span>
            </button>
            <button
              type="button"
              onClick={() => {
                setTasksDrawerOpen(true);
                void loadAllTasks();
              }}
              className="sg-btn-secondary text-xs py-1.5 px-3"
            >
              <Layers className="w-3.5 h-3.5" />
              <span>全部任务与并行 ({missionTasks.length})</span>
            </button>
          </div>
        </div>

        {/* 3. Unified Two-Column Workspace */}
        <div className="grid grid-cols-1 lg:grid-cols-12 gap-4 items-stretch min-w-0">
          {/* Left Mission Rail */}
          <div className="lg:col-span-4 xl:col-span-3 sg-card p-3 flex flex-col max-h-[540px] lg:h-[680px] lg:max-h-none min-w-0">
            {/* Pinned Global Dispatch Room */}
            <button
              type="button"
              onClick={() => setSelectedTaskId(null)}
              className={`w-full p-2.5 rounded-xl border text-left transition-all mb-2.5 shrink-0 ${
                selectedTaskId === null
                  ? "border-[#1A1917] bg-[#EEEAE0] dark:border-[#E8E2D6]/70 dark:bg-[#24221F]"
                  : "border-slate-200 dark:border-slate-800 hover:border-slate-300 dark:hover:border-slate-700 bg-slate-50/50 dark:bg-[#151412]"
              }`}
            >
              <div className="flex items-center gap-2.5">
                <AgentAvatar
                  avatar={currentChatAgent?.avatar || "compass"}
                  color={currentChatAgent?.color || "amber"}
                  size="sm"
                />
                <div className="min-w-0 flex-1">
                  <div className="flex items-center justify-between gap-1">
                    <span className="text-sm font-semibold truncate">总调度指挥室</span>
                    <span className="text-[10px] px-1.5 py-0.5 rounded bg-slate-200/70 dark:bg-slate-800 text-slate-600 dark:text-slate-300 shrink-0">
                      全局协同
                    </span>
                  </div>
                  <div className="text-[11px] text-slate-500 dark:text-slate-400 truncate mt-0.5">
                    跨任务资产盘点 · Agent 编排 · 自进化
                  </div>
                </div>
              </div>
            </button>

            {/* Task Status Filters */}
            <div className="flex flex-wrap items-center gap-1 pb-2.5 border-b border-slate-200 dark:border-slate-800 shrink-0">
              {(
                [
                  { key: "all", label: `全部 (${missionTasks.length})` },
                  {
                    key: "running",
                    label: `运行 (${missionTasks.filter((t) => t.status === "running").length})`,
                  },
                  {
                    key: "paused",
                    label: `暂停 (${missionTasks.filter((t) => t.status === "paused").length})`,
                  },
                  {
                    key: "completed",
                    label: `完成 (${missionTasks.filter((t) => t.status === "completed").length})`,
                  },
                  {
                    key: "stopped",
                    label: `停止 (${
                      missionTasks.filter((t) =>
                        t.status === "stopped" || t.status === "failed" || t.status === "timeout"
                      ).length
                    })`,
                  },
                ] as const
              ).map((chip) => (
                <button
                  key={chip.key}
                  type="button"
                  onClick={() => setMissionFilter(chip.key)}
                  className={`px-2 py-1 rounded-md text-[11px] font-medium transition-colors ${
                    missionFilter === chip.key
                      ? "bg-[#1A1917] text-[#FAF8F4] dark:bg-[#F3EFE6] dark:text-[#141311]"
                      : "text-slate-500 dark:text-slate-400 hover:bg-slate-100 dark:hover:bg-slate-800"
                  }`}
                >
                  {chip.label}
                </button>
              ))}
            </div>

            {/* Task List */}
            <div className="flex-1 overflow-y-auto space-y-2 pt-2.5 pr-0.5 min-h-0">
              {filteredMissionTasks.length === 0 ? (
                <div className="py-10 text-center text-xs text-slate-400">
                  {loadingTasks ? "加载任务中..." : "暂无匹配任务，点上方「新建并派发任务」即可开始"}
                </div>
              ) : (
                filteredMissionTasks.map((t) => {
                  const active = selectedTaskId === t.id;
                  const badge = TASK_STATUS_BADGE[t.status] || TASK_STATUS_BADGE.stopped;
                  const fStat = summary?.tasks.findings_by_task?.[String(t.id)];
                  const ticker = liveTaskTicker[t.id];
                  const isRunning = t.status === "running" || t.status === "settling";
                  return (
                    <button
                      key={t.id}
                      type="button"
                      onClick={() => {
                        setSelectedTaskId(t.id);
                        setTaskSubTab(isRunning ? "goals" : "chat");
                      }}
                      className={`w-full p-2.5 rounded-xl border text-left transition-all min-w-0 ${
                        active
                          ? "border-[#1A1917] bg-[#EEEAE0] dark:border-[#E8E2D6]/70 dark:bg-[#24221F]"
                          : "border-slate-200 dark:border-slate-800 hover:border-slate-300 dark:hover:border-slate-700 bg-slate-50/50 dark:bg-[#151412]"
                      }`}
                    >
                      <div className="flex items-start justify-between gap-2 min-w-0">
                        <span className="text-xs font-semibold text-slate-900 dark:text-slate-100 line-clamp-1">
                          #{t.id} {t.title}
                        </span>
                        <span
                          className={`px-1.5 py-0.5 rounded border text-[10px] shrink-0 ${badge.cls}`}
                        >
                          {badge.label}
                        </span>
                      </div>
                      <p className="text-[11px] text-slate-500 dark:text-slate-400 line-clamp-1 mt-0.5">
                        {t.goal}
                      </p>
                      {isRunning && (
                        <div className="mt-1 flex items-center gap-1.5 text-[10px] font-mono text-emerald-700 dark:text-emerald-300 min-w-0">
                          <span className="w-1.5 h-1.5 rounded-full bg-emerald-500 animate-pulse shrink-0" />
                          <span className="truncate">
                            {ticker
                              ? `${ticker.worker} · ${ticker.tool || ticker.kind} · ${
                                  extractActivityTargetPreview(ticker.detail) || ticker.summary
                                }`
                              : "正在执行 · 点此查看实时状态流"}
                          </span>
                        </div>
                      )}
                      <div className="mt-1.5 flex items-center justify-between gap-2 text-[10px] text-slate-400 tabular-nums">
                        <span className="font-mono truncate">
                          @{t.agent_key} · 第{t.round_no}轮 · {t.max_workers}W
                        </span>
                        {fStat && fStat.total > 0 && (
                          <span className="shrink-0 font-mono text-rose-600 dark:text-rose-400">
                            发现 {fStat.total}
                            {fStat.high_crit > 0 ? ` (${fStat.high_crit}高危)` : ""}
                          </span>
                        )}
                      </div>
                    </button>
                  );
                })
              )}
            </div>
          </div>

          {/* Right Panel: Task Workspace OR Global Multi-Agent Chat */}
          <div className="lg:col-span-8 xl:col-span-9 sg-card flex flex-col min-h-[580px] lg:h-[680px] min-w-0">
            {selectedTask ? (
              <>
                {/* Task Command Header */}
                <div className="px-4 py-3 border-b border-slate-200 dark:border-slate-800 space-y-2.5 shrink-0">
                  <div className="flex flex-wrap items-start justify-between gap-2.5">
                    <div className="min-w-0 flex-1">
                      <div className="flex flex-wrap items-center gap-2">
                        <span className="text-sm font-bold text-slate-900 dark:text-slate-100 break-words">
                          #{selectedTask.id} {selectedTask.title}
                        </span>
                        <span
                          className={`px-2 py-0.5 rounded border text-[11px] ${
                            (TASK_STATUS_BADGE[selectedTask.status] || TASK_STATUS_BADGE.stopped).cls
                          }`}
                        >
                          {(TASK_STATUS_BADGE[selectedTask.status] || TASK_STATUS_BADGE.stopped).label}
                        </span>
                        <span className="text-[11px] font-mono text-slate-400 tabular-nums">
                          @{selectedTask.agent_key} · 第 {selectedTask.round_no} 轮
                          {taskOverview
                            ? ` · 覆盖 ${taskOverview.coverage.tested_total}/${taskOverview.coverage.scoped_total} (${taskOverview.coverage.coverage_pct.toFixed(1)}%)`
                            : ""}
                        </span>
                      </div>
                    </div>

                    {/* Inline Controls */}
                    <div className="flex flex-wrap items-center gap-1.5 shrink-0">
                      <div className="inline-flex items-center gap-1 border border-slate-200 dark:border-slate-700 rounded-lg px-2 py-0.5 bg-slate-50/70 dark:bg-[#151412]">
                        <span className="text-[11px] text-slate-500">并发</span>
                        <input
                          type="number"
                          min={1}
                          max={64}
                          aria-label="当前任务并发 Worker 数"
                          className="w-12 bg-transparent text-xs font-mono tabular-nums focus:outline-none text-slate-900 dark:text-slate-100"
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
                          className="text-[11px] font-medium text-slate-700 dark:text-slate-200 hover:underline"
                        >
                          {savingTaskId === selectedTask.id ? "..." : "应用"}
                        </button>
                      </div>

                      {(selectedTask.status === "running" || selectedTask.status === "settling") && (
                        <>
                          <button
                            type="button"
                            onClick={() => void handleTaskAction(selectedTask.id, "pause")}
                            className="sg-btn-secondary text-xs py-1 px-2.5 text-amber-700 dark:text-amber-300"
                          >
                            <Pause className="w-3.5 h-3.5" />
                            <span>暂停</span>
                          </button>
                          <button
                            type="button"
                            onClick={() => void handleTaskAction(selectedTask.id, "stop")}
                            className="sg-btn-secondary text-xs py-1 px-2.5 text-rose-600 dark:text-rose-300"
                          >
                            <Square className="w-3.5 h-3.5" />
                            <span>停止</span>
                          </button>
                        </>
                      )}

                      {selectedTask.status === "queued" && (
                        <button
                          type="button"
                          onClick={() => void handleTaskAction(selectedTask.id, "stop")}
                          className="sg-btn-secondary text-xs py-1 px-2.5 text-rose-600 dark:text-rose-300"
                        >
                          <Square className="w-3.5 h-3.5" />
                          <span>停止</span>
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
                            <span>{continuingTask ? "唤醒中..." : "继续运行"}</span>
                          </button>
                          <button
                            type="button"
                            onClick={() => void handleTaskAction(selectedTask.id, "stop")}
                            className="sg-btn-secondary text-xs py-1 px-2.5 text-rose-600 dark:text-rose-300"
                          >
                            <Square className="w-3.5 h-3.5" />
                            <span>停止</span>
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
                          <span>{continuingTask ? "重启中..." : "重启续跑"}</span>
                        </button>
                      )}

                      <button
                        type="button"
                        disabled={genReportBusy}
                        onClick={() => void handleGenerateTaskLootReport(selectedTask.id)}
                        className="sg-btn-secondary text-xs py-1 px-2.5"
                      >
                        <Sparkles className="w-3.5 h-3.5" />
                        <span>{genReportBusy ? "复测出简报中..." : "复测生成简报"}</span>
                      </button>
                    </div>
                  </div>

                  {/* Sub-tabs + Task Collaborator Agent Selector */}
                  <div className="flex flex-wrap items-center justify-between gap-2">
                    <div className="inline-flex flex-wrap gap-1 p-0.5 rounded-lg bg-slate-100/90 dark:bg-[#151412] border border-slate-200 dark:border-slate-800">
                      {(
                        [
                          { id: "chat", label: "对话续跑" },
                          {
                            id: "goals",
                            label: `目标与轨迹 · 实时 (${
                              runningIntents.length > 0
                                ? `${runningIntents.length}活跃`
                                : taskOverview?.goals.length ?? 0
                            })`,
                          },
                          {
                            id: "loot",
                            label: `战利品与简报 (${taskFindings.length})`,
                          },
                        ] as const
                      ).map((tabItem) => (
                        <button
                          key={tabItem.id}
                          type="button"
                          onClick={() => setTaskSubTab(tabItem.id)}
                          className={`px-2.5 py-1 rounded-md text-xs font-medium transition-colors ${
                            taskSubTab === tabItem.id
                              ? "bg-[#1A1917] text-[#FAF8F4] dark:bg-[#F3EFE6] dark:text-[#141311]"
                              : "text-slate-600 dark:text-slate-400 hover:text-slate-900 dark:hover:text-slate-200"
                          }`}
                        >
                          {tabItem.label}
                        </button>
                      ))}
                    </div>

                    <div className="flex items-center gap-2 text-xs">
                      <span className="text-slate-400">对话专家</span>
                      <select
                        aria-label="切换任务对话专家"
                        className="sg-input py-1 px-2 text-xs w-40"
                        value={activeConvAgent}
                        onChange={(e) => void handleChangeTaskConvAgent(e.target.value)}
                      >
                        {enabledAgents.map((a) => (
                          <option key={a.key} value={a.key}>
                            {a.name}
                          </option>
                        ))}
                      </select>
                    </div>
                  </div>
                </div>

                {/* Task Sub-tab 1: 对话续跑 */}
                {taskSubTab === "chat" && (
                  <>
                    <div className="px-4 py-2 border-b border-slate-200 dark:border-slate-800 bg-[#EFECE4]/70 dark:bg-[#151412] text-xs space-y-1 shrink-0">
                      <div className="flex items-start gap-2 min-w-0">
                        <Target className="w-3.5 h-3.5 mt-0.5 shrink-0 text-slate-700 dark:text-slate-200" />
                        <span className="text-slate-700 dark:text-slate-200 line-clamp-2 break-words">
                          <strong className="font-semibold">任务目标：</strong>
                          {selectedTask.goal}
                        </span>
                      </div>
                      {isTaskTerminalOrPaused(selectedTask.status) && (
                        <div className="text-[11px] text-amber-800 dark:text-amber-300">
                          当前任务处于「{(TASK_STATUS_BADGE[selectedTask.status] || TASK_STATUS_BADGE.stopped).label}」状态：下方输入新指令点击「发送并续跑任务」，即可自动恢复并继续探索；或点「仅对话提问」先让专家分析现状。
                        </div>
                      )}
                      {(selectedTask.status === "running" || selectedTask.status === "settling") && (
                        <div className="pt-1 flex flex-wrap items-center justify-between gap-2 border-t border-[#DCD5C7] dark:border-[#2E2B25]">
                          <div className="flex items-center gap-2 min-w-0 flex-1">
                            <span className="w-2 h-2 rounded-full bg-emerald-500 animate-pulse shrink-0" />
                            <span className="font-semibold text-emerald-700 dark:text-emerald-300 shrink-0">
                              实时执行中 ({runningIntents.length} 活跃)
                            </span>
                            <span className="font-mono text-[11px] text-slate-600 dark:text-slate-300 truncate">
                              {taskActivity[0]
                                ? `${taskActivity[0].worker} · ${
                                    taskActivity[0].tool || taskActivity[0].kind
                                  } · ${
                                    extractActivityTargetPreview(taskActivity[0].detail) ||
                                    taskActivity[0].summary
                                  }`
                                : "等待 Agent 动作回传..."}
                            </span>
                          </div>
                          <button
                            type="button"
                            onClick={() => setTaskSubTab("goals")}
                            className="inline-flex items-center gap-1 text-[11px] font-semibold text-slate-900 dark:text-[#F3EFE6] hover:underline shrink-0"
                          >
                            <span>查看实时执行流</span>
                            <ArrowRight className="w-3 h-3" />
                          </button>
                        </div>
                      )}
                    </div>

                    <SharedChatStreamAndComposer
                      messages={messages}
                      expandedTraceMsgIds={expandedTraceMsgIds}
                      setExpandedTraceMsgIds={setExpandedTraceMsgIds}
                      sending={sending || continuingTask}
                      chatEndRef={chatEndRef}
                      emptyTitle={`任务 #${selectedTask.id} 统一对话与续跑`}
                      emptyDesc="可直接询问进展、要求对某条战利品立即实测复验，或下达新指令将已停止/已完成的任务直接唤醒继续跑。"
                      quickPrompts={[
                        "盘点本任务已发现的可用战利品并用完整明文汇报",
                        "对当前最高危候选进行实测复验并生成明文战利品简报",
                        "换个突破方向继续深挖，优先复用脚本库",
                      ]}
                      onQuickPrompt={(q) => void sendMessage(q)}
                      showMentions={showMentions}
                      mentions={mentions}
                      onInsertMention={insertMention}
                      chatInput={chatInput}
                      onChatInputChange={handleChatInputChange}
                      onComposerKeyDown={handleComposerKeyDown}
                      placeholder={`向任务 #${selectedTask.id} 发送指令或提问（Enter 触发主动作，@ 引用资产/发现）`}
                      primaryLabel={
                        isTaskTerminalOrPaused(selectedTask.status) ? "发送并续跑任务" : "发送对话"
                      }
                      onPrimarySubmit={handlePrimaryComposerAction}
                      secondaryLabel={
                        isTaskTerminalOrPaused(selectedTask.status) ? "仅对话提问" : "注入指令/纠偏"
                      }
                      onSecondarySubmit={() => {
                        const txt = chatInput.trim();
                        if (!txt) return;
                        if (isTaskTerminalOrPaused(selectedTask.status)) {
                          void sendMessage();
                        } else {
                          void handleContinueTask(selectedTask.id, txt);
                        }
                      }}
                    />
                  </>
                )}

                {/* Task Sub-tab 2: 实时监控 + 目标与轨迹 */}
                {taskSubTab === "goals" && (
                  <TaskLiveMonitorSection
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
                  />
                )}

                {/* Task Sub-tab 3: 战利品与简报 */}
                {taskSubTab === "loot" && (
                  <div className="flex-1 overflow-y-auto p-4 space-y-4 min-h-0">
                    <div className="flex flex-wrap items-center justify-between gap-2">
                      <div>
                        <div className="text-xs font-semibold text-slate-800 dark:text-slate-100">
                          本任务关联简报与候选战利品（完整明文显示）
                        </div>
                        <div className="text-[11px] text-slate-400">
                          点击「立即复测」会使用 Retester 真实无害核验可用性；生成的简报将置顶展示可利用明文战利品。
                        </div>
                      </div>
                      <button
                        type="button"
                        disabled={genReportBusy}
                        onClick={() => void handleGenerateTaskLootReport(selectedTask.id)}
                        className="sg-btn-primary text-xs px-3 py-1.5"
                      >
                        <Sparkles className="w-3.5 h-3.5" />
                        <span>
                          {genReportBusy ? "实测并生成中..." : "复测候选并生成战利品简报"}
                        </span>
                      </button>
                    </div>

                    {/* Reports with Loot Items */}
                    {taskReports.length > 0 && (
                      <div className="space-y-3">
                        <div className="text-xs font-semibold text-slate-600 dark:text-slate-300">
                          任务战利品简报 ({taskReports.length})
                        </div>
                        {taskReports.map((rpt) => (
                          <div
                            key={rpt.id}
                            className="p-3 rounded-xl border border-slate-200 dark:border-slate-800 bg-[#FAF8F4] dark:bg-[#151412] space-y-2"
                          >
                            <div className="flex flex-wrap items-center justify-between gap-2">
                              <span className="text-xs font-semibold text-slate-900 dark:text-slate-100">
                                #{rpt.id} {rpt.title}
                              </span>
                              <button
                                type="button"
                                onClick={() => onNavigate("reports")}
                                className="text-[11px] underline text-slate-700 dark:text-slate-200"
                              >
                                在简报中心完整阅读
                              </button>
                            </div>
                            {(rpt.loot_items ?? []).length > 0 ? (
                              <div className="space-y-2">
                                {(rpt.loot_items ?? []).map((item, idx) => (
                                  <div
                                    key={idx}
                                    className="p-2.5 rounded-lg border border-stone-200 dark:border-stone-700 bg-[#F6F3EC] dark:bg-[#1A1917] space-y-1.5 text-xs"
                                  >
                                    <div className="flex items-center justify-between gap-2 flex-wrap">
                                      <span className="font-semibold text-slate-900 dark:text-slate-100">
                                        {item.title}
                                      </span>
                                      <span className="text-[10px] px-1.5 py-0.5 rounded border border-emerald-500/30 bg-emerald-500/15 text-emerald-700 dark:text-emerald-300">
                                        {item.verify_status === "retest_verified"
                                          ? "已复测可用"
                                          : item.verify_status === "observed_usable"
                                          ? "实测可用"
                                          : item.verify_status}
                                      </span>
                                    </div>
                                    {item.secret_plain && (
                                      <div className="flex items-start justify-between gap-2 p-2 rounded bg-[#161513] text-[#F2EFE9] font-mono text-[11px]">
                                        <span className="break-all select-all">
                                          {item.secret_plain}
                                        </span>
                                        <button
                                          type="button"
                                          onClick={() =>
                                            void handleCopyPlain(
                                              `rpt-${rpt.id}-${idx}`,
                                              item.secret_plain
                                            )
                                          }
                                          className="shrink-0 text-[10px] px-1.5 py-0.5 rounded bg-[#2B2925] hover:bg-[#3A3732]"
                                        >
                                          {copiedSecretKey === `rpt-${rpt.id}-${idx}` ? (
                                            <Check className="w-3 h-3 text-emerald-400" />
                                          ) : (
                                            <ClipboardCopy className="w-3 h-3" />
                                          )}
                                        </button>
                                      </div>
                                    )}
                                    {item.verify_cmd && (
                                      <CodeBlock label="验证命令" code={item.verify_cmd} />
                                    )}
                                  </div>
                                ))}
                              </div>
                            ) : (
                              <p className="text-xs text-slate-500 line-clamp-2">
                                {rpt.what_is_it}
                              </p>
                            )}
                          </div>
                        ))}
                      </div>
                    )}

                    {/* Top Task Findings */}
                    <div className="space-y-2">
                      <div className="text-xs font-semibold text-slate-600 dark:text-slate-300">
                        高优发现与候选战利品 ({taskFindings.length})
                      </div>
                      {taskFindings.length === 0 ? (
                        <div className="py-8 text-center text-xs text-slate-400">
                          本任务暂无已记录漏洞或战利品
                        </div>
                      ) : (
                        taskFindings.slice(0, 30).map((f) => {
                          const sev = RISK_BADGE[f.severity] || RISK_BADGE.info;
                          return (
                            <div
                              key={f.id}
                              className="p-3 rounded-xl border border-slate-200 dark:border-slate-800 bg-[#FCFBF8] dark:bg-[#151412] space-y-2 text-xs"
                            >
                              <div className="flex flex-wrap items-start justify-between gap-2">
                                <div className="min-w-0 flex-1">
                                  <div className="flex flex-wrap items-center gap-1.5">
                                    <span
                                      className={`px-1.5 py-0.5 rounded border text-[10px] ${sev.cls}`}
                                    >
                                      {sev.label}
                                    </span>
                                    <span className="font-mono text-slate-400">#{f.id}</span>
                                    <span className="px-1.5 py-0.5 rounded bg-slate-100 dark:bg-slate-800 text-[10px] font-mono">
                                      {f.status}
                                    </span>
                                  </div>
                                  <div className="font-semibold text-slate-900 dark:text-slate-100 mt-1 break-words">
                                    {f.title}
                                  </div>
                                </div>
                                <button
                                  type="button"
                                  disabled={retestingFid === f.id}
                                  onClick={() => void handleRetestInline(f.id)}
                                  className="sg-btn-secondary text-xs py-1 px-2.5 shrink-0"
                                >
                                  <Play className="w-3 h-3" />
                                  <span>{retestingFid === f.id ? "复测中..." : "立即复测"}</span>
                                </button>
                              </div>
                              <p className="text-slate-600 dark:text-slate-300 whitespace-pre-wrap break-all">
                                {f.summary}
                              </p>
                            </div>
                          );
                        })
                      )}
                    </div>
                  </div>
                )}
              </>
            ) : (
              /* Global Dispatch Room */
              <>
                <div className="px-4 py-3 border-b border-slate-200 dark:border-slate-800 space-y-2.5 shrink-0">
                  <div className="flex flex-wrap items-center justify-between gap-2">
                    <div className="flex items-center gap-2.5 min-w-0">
                      <AgentAvatar
                        avatar={currentChatAgent?.avatar}
                        color={currentChatAgent?.color}
                        size="sm"
                      />
                      <div className="min-w-0">
                        <div className="text-sm font-semibold truncate">
                          总调度指挥室 · {currentChatAgent?.name || selectedAgentKey}
                        </div>
                        <div className="text-[11px] text-slate-400 truncate">
                          {currentChatAgent?.tool_groups.join(" · ") || "全局多 Agent 协同就绪"}
                        </div>
                      </div>
                    </div>

                    <div className="flex flex-wrap items-center gap-2 shrink-0">
                      <select
                        className="sg-input py-1 text-xs w-40"
                        aria-label="选择全局对话历史"
                        value={activeConvId ?? ""}
                        onChange={(e) => setActiveConvId(Number(e.target.value) || null)}
                      >
                        {conversations.length === 0 && <option value="">新建全局对话</option>}
                        {conversations.map((c) => (
                          <option key={c.id} value={c.id}>
                            {c.title} ({formatTimeAgo(c.updated_at)})
                          </option>
                        ))}
                      </select>
                      <button
                        type="button"
                        onClick={createNewGlobalConversation}
                        className="sg-btn-secondary text-xs py-1 px-2.5"
                      >
                        <MessageSquarePlus className="w-3.5 h-3.5" />
                        <span className="hidden sm:inline">新对话</span>
                      </button>
                      {activeConvId && (
                        <button
                          type="button"
                          onClick={deleteActiveConversation}
                          className="sg-btn-secondary text-xs py-1 px-2 text-rose-500"
                          title="删除当前会话"
                        >
                          <Trash2 className="w-3.5 h-3.5" />
                        </button>
                      )}
                      <button
                        type="button"
                        onClick={onOpenAgentBuilder}
                        className="sg-btn-secondary text-xs py-1 px-2.5"
                      >
                        <Plus className="w-3.5 h-3.5" />
                        <span>对话新建</span>
                      </button>
                    </div>
                  </div>

                  {/* Agent Pills */}
                  <div className="flex items-center gap-1.5 overflow-x-auto pb-0.5">
                    {enabledAgents.map((ag) => (
                      <button
                        key={ag.key}
                        type="button"
                        onClick={() => setSelectedAgentKey(ag.key)}
                        className={`shrink-0 inline-flex items-center gap-1.5 px-2.5 py-1 rounded-lg border text-xs transition-colors ${
                          ag.key === selectedAgentKey
                            ? "bg-[#1A1917] text-[#FAF8F4] border-[#1A1917] dark:bg-[#F3EFE6] dark:text-[#141311] dark:border-[#F3EFE6]"
                            : "border-slate-200 dark:border-slate-800 text-slate-600 dark:text-slate-300 hover:bg-slate-100 dark:hover:bg-slate-800"
                        }`}
                      >
                        <Bot className="w-3 h-3" />
                        <span>{ag.name}</span>
                      </button>
                    ))}
                  </div>
                </div>

                {/* Live Running Tasks Ticker Banner inside Global Dispatch Room */}
                {runningTasks.length > 0 && (
                  <div className="px-4 py-2.5 border-b border-[#DCD5C7] dark:border-[#2E2B25] bg-[#FAF8F4] dark:bg-[#151412] space-y-2 shrink-0">
                    <div className="flex items-center justify-between gap-2 text-xs">
                      <span className="inline-flex items-center gap-1.5 font-semibold text-slate-900 dark:text-[#F3EFE6]">
                        <span className="w-2 h-2 rounded-full bg-emerald-500 animate-pulse shrink-0" />
                        <span>正在运行的任务实时播报 ({runningTasks.length})</span>
                      </span>
                      <span className="text-[11px] text-slate-500 dark:text-slate-400">
                        点击右侧按钮直接看全部 Agent 在做什么
                      </span>
                    </div>
                    <div className="space-y-1.5">
                      {runningTasks.slice(0, 3).map((rt) => {
                        const tk = liveTaskTicker[rt.id];
                        return (
                          <div
                            key={rt.id}
                            className="p-2 rounded-lg border border-slate-200 dark:border-slate-800 bg-[#FCFBF8] dark:bg-[#1A1917] flex items-center justify-between gap-2 text-xs min-w-0"
                          >
                            <div className="min-w-0 flex-1 space-y-0.5">
                              <div className="flex items-center gap-2 flex-wrap">
                                <span className="font-semibold text-slate-900 dark:text-slate-100 truncate">
                                  #{rt.id} {rt.title}
                                </span>
                                <span className="text-[10px] font-mono text-slate-400 shrink-0">
                                  第{rt.round_no}轮 · {rt.max_workers}W
                                </span>
                              </div>
                              <div className="font-mono text-[11px] text-emerald-700 dark:text-emerald-300 truncate">
                                {tk
                                  ? `${tk.worker} · ${tk.tool || tk.kind} · ${
                                      extractActivityTargetPreview(tk.detail) || tk.summary
                                    }`
                                  : "运行中，等待下一个动作回传..."}
                              </div>
                            </div>
                            <button
                              type="button"
                              onClick={() => {
                                setSelectedTaskId(rt.id);
                                setTaskSubTab("goals");
                              }}
                              className="sg-btn-primary text-[11px] py-1 px-2.5 shrink-0"
                            >
                              <span>查看实时监控</span>
                              <ArrowRight className="w-3 h-3" />
                            </button>
                          </div>
                        );
                      })}
                    </div>
                  </div>
                )}

                <SharedChatStreamAndComposer
                  messages={messages}
                  expandedTraceMsgIds={expandedTraceMsgIds}
                  setExpandedTraceMsgIds={setExpandedTraceMsgIds}
                  sending={sending}
                  chatEndRef={chatEndRef}
                  emptyTitle={`直接指挥「${currentChatAgent?.name || selectedAgentKey}」`}
                  emptyDesc="输入指令即可跨任务盘点资产、派发或唤醒任意任务、执行复用脚本、生成明文战利品简报或触发系统自我进化。支持 @ 引用。"
                  quickPrompts={[
                    "盘点当前待处理高价值资产并按风险排序",
                    "把最新可用战利品全部明文复测并生成人话简报",
                    "派发任务排查 API 与微服务分类资产",
                    "复盘近期工具调用并提出自我进化建议",
                  ]}
                  onQuickPrompt={(q) => void sendMessage(q)}
                  showMentions={showMentions}
                  mentions={mentions}
                  onInsertMention={insertMention}
                  chatInput={chatInput}
                  onChatInputChange={handleChatInputChange}
                  onComposerKeyDown={handleComposerKeyDown}
                  placeholder={`给 ${currentChatAgent?.name || selectedAgentKey} 下达全局指令（Enter 发送，@ 引用资产/任务）`}
                  primaryLabel="发送"
                  onPrimarySubmit={() => void sendMessage()}
                />
              </>
            )}
          </div>
        </div>
      </section>

      {/* New Task Dispatch Modal */}
      <Modal
        open={dispatchOpen}
        onClose={() => setDispatchOpen(false)}
        title="新建并派发自主任务"
        subtitle="选定目标范围并指派执行 Agent，创建后将立即进入该任务的统一对话工作区"
        maxWidth="max-w-xl"
      >
        <form onSubmit={handleDispatch} className="space-y-4">
          <div>
            <label className="block text-xs font-medium text-slate-600 dark:text-slate-300 mb-1">
              调度目标
            </label>
            <textarea
              rows={3}
              className="sg-input"
              placeholder="输入调度目标（如：排查所有待处理 API 接口未授权访问并提取完整明文可用凭据）"
              value={goal}
              onChange={(e) => setGoal(e.target.value)}
            />
          </div>

          <div className="grid grid-cols-1 sm:grid-cols-2 gap-3">
            <div>
              <label className="block text-xs font-medium text-slate-600 dark:text-slate-300 mb-1">
                目标范围
              </label>
              <select
                className="sg-input"
                value={scopeMode}
                onChange={(e) => setScopeMode(e.target.value as "free" | "category" | "collection")}
              >
                <option value="free">自由目标 / 全盘</option>
                <option value="category">按专业分类</option>
                <option value="collection">按资产合集</option>
              </select>
            </div>

            {scopeMode === "category" && (
              <div>
                <label className="block text-xs font-medium text-slate-600 dark:text-slate-300 mb-1">
                  专业分类
                </label>
                <select
                  className="sg-input"
                  value={scopeCat}
                  onChange={(e) => setScopeCat(e.target.value)}
                >
                  {(summary?.assets.taxonomy ?? []).map((c) => (
                    <option key={c.category} value={c.category}>
                      {c.label} ({c.total})
                    </option>
                  ))}
                </select>
              </div>
            )}

            {scopeMode === "collection" && (
              <div>
                <label className="block text-xs font-medium text-slate-600 dark:text-slate-300 mb-1">
                  资产合集
                </label>
                <select
                  className="sg-input"
                  value={scopeColId}
                  onChange={(e) => setScopeColId(e.target.value)}
                >
                  <option value="">选择资产合集</option>
                  {collections.map((c) => (
                    <option key={c.id} value={c.id}>
                      {c.name} ({c.asset_count})
                    </option>
                  ))}
                </select>
              </div>
            )}

            <div>
              <label className="block text-xs font-medium text-slate-600 dark:text-slate-300 mb-1">
                指派执行 Agent
              </label>
              <select
                className="sg-input"
                value={dispatchAgent}
                onChange={(e) => setDispatchAgent(e.target.value)}
              >
                {enabledAgents.map((a) => (
                  <option key={a.key} value={a.key}>
                    {a.name}
                  </option>
                ))}
              </select>
            </div>

            <div>
              <label className="block text-xs font-medium text-slate-600 dark:text-slate-300 mb-1">
                并行 Worker 数 (1-64)
              </label>
              <input
                type="number"
                min={1}
                max={64}
                className="sg-input tabular-nums"
                placeholder={`留空默认 ${summary?.tasks.default_workers ?? 3}`}
                value={dispatchWorkers}
                onChange={(e) => setDispatchWorkers(e.target.value)}
              />
            </div>
          </div>

          <div className="flex justify-end gap-2 pt-2">
            <button
              type="button"
              onClick={() => setDispatchOpen(false)}
              className="sg-btn-secondary"
            >
              取消
            </button>
            <button type="submit" disabled={dispatching} className="sg-btn-primary">
              <Play className="w-3.5 h-3.5" />
              <span>{dispatching ? "派发中..." : "立即创建并启动"}</span>
            </button>
          </div>
        </form>
      </Modal>

      {/* All-Tasks & Concurrency Management Drawer */}
      <Drawer
        open={tasksDrawerOpen}
        onClose={() => setTasksDrawerOpen(false)}
        title="全部任务与并行调度"
        subtitle={`全局并行上限 ${summary?.tasks.concurrency_limit ?? 3} 任务 · 新任务默认 ${summary?.tasks.default_workers ?? 3} Worker`}
      >
        <div className="space-y-4 min-w-0">
          <div className="flex flex-wrap items-center justify-between gap-2">
            <div className="flex flex-wrap items-center gap-1.5">
              {(
                [
                  { key: "all", label: `全部 (${allTasks.length})` },
                  {
                    key: "running",
                    label: `运行中 (${allTasks.filter((t) => t.status === "running").length})`,
                  },
                  {
                    key: "queued",
                    label: `排队 (${allTasks.filter((t) => t.status === "queued").length})`,
                  },
                  {
                    key: "paused",
                    label: `已暂停 (${allTasks.filter((t) => t.status === "paused").length})`,
                  },
                  {
                    key: "completed",
                    label: `已完成 (${allTasks.filter((t) => t.status === "completed").length})`,
                  },
                ] as const
              ).map((tabItem) => (
                <button
                  key={tabItem.key}
                  type="button"
                  onClick={() => setDrawerFilter(tabItem.key)}
                  className={`px-2.5 py-1 rounded-lg text-xs font-medium transition-colors ${
                    drawerFilter === tabItem.key
                      ? "bg-[#1A1917] text-[#FAF8F4] dark:bg-[#F3EFE6] dark:text-[#141311]"
                      : "border border-slate-200 dark:border-slate-800 text-slate-600 dark:text-slate-300 hover:bg-[#EEEAE0] dark:hover:bg-[#22201D]"
                  }`}
                >
                  {tabItem.label}
                </button>
              ))}
            </div>

            <div className="flex flex-wrap items-center gap-2">
              {allTasks.some((t) => t.status === "running") && (
                <button
                  type="button"
                  disabled={batchBusy}
                  onClick={handleBatchPauseRunning}
                  className="sg-btn-secondary text-xs py-1 px-2.5 text-amber-700 dark:text-amber-300"
                >
                  <Pause className="w-3.5 h-3.5" />
                  <span>{batchBusy ? "处理中..." : "批量暂停运行中"}</span>
                </button>
              )}
              <button
                type="button"
                disabled={loadingTasks}
                onClick={() => void loadAllTasks()}
                className="sg-btn-secondary text-xs py-1 px-2.5"
              >
                <RefreshCw className={`w-3.5 h-3.5 ${loadingTasks ? "animate-spin" : ""}`} />
                <span>刷新</span>
              </button>
            </div>
          </div>

          <div className="space-y-2.5">
            {allTasks.filter((t) =>
              drawerFilter === "all" ? true : t.status === drawerFilter
            ).length === 0 ? (
              <div className="py-10 text-center text-xs text-slate-400">
                {loadingTasks ? "加载任务列表中..." : "当前筛选条件下暂无任务"}
              </div>
            ) : (
              allTasks
                .filter((t) => (drawerFilter === "all" ? true : t.status === drawerFilter))
                .map((t) => {
                  const badge = TASK_STATUS_BADGE[t.status] || TASK_STATUS_BADGE.stopped;
                  const canRevive = isTaskTerminalOrPaused(t.status);
                  const canStop =
                    t.status === "running" || t.status === "paused" || t.status === "queued";
                  return (
                    <div
                      key={t.id}
                      className="p-3 rounded-xl border border-slate-200 dark:border-slate-800 bg-[#FCFBF8] dark:bg-[#151412] space-y-2 min-w-0"
                    >
                      <div className="flex items-start justify-between gap-2 min-w-0">
                        <button
                          type="button"
                          onClick={() => {
                            setTasksDrawerOpen(false);
                            setSelectedTaskId(t.id);
                            setTaskSubTab("chat");
                          }}
                          className="text-left min-w-0 flex-1 hover:underline"
                          title={t.goal}
                        >
                          <div className="text-sm font-semibold text-slate-900 dark:text-slate-100 truncate">
                            #{t.id} {t.title}
                          </div>
                          <div className="text-xs text-slate-500 dark:text-slate-400 line-clamp-1 mt-0.5">
                            {t.goal}
                          </div>
                        </button>
                        <span className={`px-1.5 py-0.5 rounded border text-[10px] shrink-0 ${badge.cls}`}>
                          {badge.label}
                        </span>
                      </div>

                      <div className="flex flex-wrap items-center justify-between gap-2 text-xs">
                        <div className="text-slate-500 dark:text-slate-400 font-mono tabular-nums">
                          @{t.agent_key} · 第 {t.round_no} 轮 · {formatTimeAgo(t.updated_at)}
                        </div>
                        <div className="flex flex-wrap items-center gap-1.5">
                          <span className="text-[11px] text-slate-500 dark:text-slate-400">并发</span>
                          <input
                            type="number"
                            min={1}
                            max={64}
                            aria-label={`任务 #${t.id} 并行数`}
                            className="w-16 sg-input py-1 px-2 text-xs tabular-nums"
                            value={workerEdits[t.id] ?? String(t.max_workers)}
                            onChange={(e) =>
                              setWorkerEdits((prev) => ({ ...prev, [t.id]: e.target.value }))
                            }
                          />
                          <button
                            type="button"
                            disabled={savingTaskId === t.id}
                            onClick={() => void handleSaveTaskWorkers(t.id)}
                            className="sg-btn-secondary text-xs py-1 px-2"
                          >
                            {savingTaskId === t.id ? "保存中" : "保存"}
                          </button>

                          {t.status === "running" && (
                            <button
                              type="button"
                              onClick={() => void handleTaskAction(t.id, "pause")}
                              className="sg-btn-secondary text-xs py-1 px-2 text-amber-600 dark:text-amber-300"
                            >
                              <Pause className="w-3 h-3" />
                              <span>暂停</span>
                            </button>
                          )}
                          {canRevive && (
                            <button
                              type="button"
                              onClick={() => void handleContinueTask(t.id)}
                              className="sg-btn-secondary text-xs py-1 px-2 text-emerald-700 dark:text-emerald-300"
                            >
                              <Play className="w-3 h-3" />
                              <span>续跑</span>
                            </button>
                          )}
                          {canStop && (
                            <button
                              type="button"
                              onClick={() => void handleTaskAction(t.id, "stop")}
                              className="sg-btn-secondary text-xs py-1 px-2 text-rose-600 dark:text-rose-300"
                            >
                              <Square className="w-3 h-3" />
                              <span>停止</span>
                            </button>
                          )}
                        </div>
                      </div>
                    </div>
                  );
                })
            )}
          </div>
        </div>
      </Drawer>
    </div>
  );
}

const TaskLiveMonitorSection = memo(function TaskLiveMonitorSection({
  taskStatus,
  runningIntents,
  latestByWorker,
  steerMap,
  setSteerMap,
  onSteerIntent,
  onRefreshRealtime,
  liveStreamPaused,
  onToggleStreamPaused,
  workerFilter,
  setWorkerFilter,
  activityWorkers,
  totalActivityCount,
  errorActivityCount,
  filteredActivities,
  visibleLimit,
  onShowMore,
  expandedActivityIds,
  activityDetailCache,
  loadingActivityDetailId,
  onToggleActivityDetail,
  totalIntentsCount,
  sortedIntents,
  onRerunBlockedIntents,
  newGoalText,
  setNewGoalText,
  addingGoal,
  onAddGoalAndRevive,
  goals,
}: {
  taskStatus: string;
  runningIntents: ExplorationNodeItem[];
  latestByWorker: Record<string, TaskActivityItem>;
  steerMap: Record<number, string>;
  setSteerMap: Dispatch<SetStateAction<Record<number, string>>>;
  onSteerIntent: (intentId: number) => void;
  onRefreshRealtime: () => void;
  liveStreamPaused: boolean;
  onToggleStreamPaused: () => void;
  workerFilter: string;
  setWorkerFilter: Dispatch<SetStateAction<string>>;
  activityWorkers: string[];
  totalActivityCount: number;
  errorActivityCount: number;
  filteredActivities: TaskActivityItem[];
  visibleLimit: number;
  onShowMore: () => void;
  expandedActivityIds: Record<string, boolean>;
  activityDetailCache: Record<number, string>;
  loadingActivityDetailId: number | null;
  onToggleActivityDetail: (rowKey: string, act: TaskActivityItem) => void;
  totalIntentsCount: number;
  sortedIntents: ExplorationNodeItem[];
  onRerunBlockedIntents: () => void;
  newGoalText: string;
  setNewGoalText: Dispatch<SetStateAction<string>>;
  addingGoal: boolean;
  onAddGoalAndRevive: (e: FormEvent) => void;
  goals: ExplorationNodeItem[];
}) {
  const visibleActivities = filteredActivities.slice(0, visibleLimit);
  const remainingActivities = filteredActivities.length - visibleActivities.length;

  return (
    <div className="flex-1 overflow-y-auto p-4 space-y-4 min-h-0">
      {/* Live Active Agents / Workers Panel */}
      <div className="rounded-xl border border-[#DCD5C7] dark:border-[#302D27] bg-[#FAF8F4] dark:bg-[#151412] p-3.5 space-y-3">
        <div className="flex flex-wrap items-center justify-between gap-2">
          <div className="flex items-center gap-2">
            <span
              className={`w-2 h-2 rounded-full shrink-0 ${
                taskStatus === "running" || taskStatus === "settling"
                  ? "bg-emerald-500 animate-pulse"
                  : "bg-slate-400"
              }`}
            />
            <span className="text-xs font-bold text-slate-900 dark:text-[#F3EFE6]">
              活跃 Agent 实时状态 ({runningIntents.length} 个执行中意图)
            </span>
          </div>
          <button
            type="button"
            onClick={onRefreshRealtime}
            className="sg-btn-secondary text-[11px] py-1 px-2"
          >
            <RefreshCw className="w-3 h-3" />
            <span>立即刷新</span>
          </button>
        </div>

        <div className="grid grid-cols-1 xl:grid-cols-2 gap-2.5">
          {/* Planner live status card */}
          {(() => {
            const pAct = latestByWorker.planner;
            const preview = extractActivityTargetPreview(pAct?.detail);
            return (
              <div className="p-2.5 rounded-lg border border-slate-200 dark:border-slate-800 bg-[#FCFBF8] dark:bg-[#1A1917] space-y-1.5 text-xs min-w-0">
                <div className="flex items-center justify-between gap-2">
                  <span className="inline-flex items-center gap-1.5 font-mono font-semibold text-slate-900 dark:text-[#F3EFE6]">
                    <span className="w-1.5 h-1.5 rounded-full bg-amber-500 shrink-0" />
                    <span>planner · 总控编排</span>
                  </span>
                  <span className="text-[10px] text-slate-400 shrink-0">
                    {pAct ? formatTimeAgo(pAct.created_at) : "等待调度"}
                  </span>
                </div>
                <div className="text-[11px] text-slate-700 dark:text-slate-300 line-clamp-2 break-words">
                  {pAct ? `[${pAct.tool || pAct.kind}] ${pAct.summary}` : "尚未产生 Planner 轨迹"}
                </div>
                {preview && (
                  <div className="text-[10px] font-mono text-slate-500 dark:text-slate-400 truncate">
                    {preview}
                  </div>
                )}
              </div>
            );
          })()}

          {/* Active Worker Cards for every running intent */}
          {runningIntents.map((it) => {
            const owner = it.owner || "worker";
            const wAct = latestByWorker[owner];
            const preview = extractActivityTargetPreview(wAct?.detail);
            return (
              <div
                key={it.id}
                className="p-2.5 rounded-lg border border-emerald-500/35 bg-[#FCFBF8] dark:bg-[#1A1917] space-y-2 text-xs min-w-0"
              >
                <div className="flex items-center justify-between gap-2">
                  <span className="inline-flex items-center gap-1.5 font-mono font-semibold text-emerald-700 dark:text-emerald-300 min-w-0">
                    <span className="w-1.5 h-1.5 rounded-full bg-emerald-500 animate-pulse shrink-0" />
                    <span className="truncate">
                      {owner} · 意图 #{it.id}
                    </span>
                  </span>
                  <span className="text-[10px] text-slate-400 shrink-0">
                    {wAct ? formatTimeAgo(wAct.created_at) : "刚领取"}
                  </span>
                </div>
                <div className="text-[11px] text-slate-800 dark:text-slate-200 line-clamp-2 break-words">
                  {it.summary}
                </div>
                {wAct && (
                  <div className="p-1.5 rounded bg-[#EEEAE0]/80 dark:bg-[#11100F] text-[11px] space-y-0.5 min-w-0">
                    <div className="flex items-center gap-1.5 flex-wrap">
                      <span className="font-mono font-semibold text-slate-900 dark:text-[#F3EFE6]">
                        {wAct.tool || wAct.kind}
                      </span>
                      {wAct.is_error && (
                        <span className="px-1 py-0.2 rounded bg-rose-500/15 text-rose-600 dark:text-rose-300 text-[10px]">
                          报错
                        </span>
                      )}
                      <span className="text-slate-600 dark:text-slate-300 truncate">
                        {wAct.summary}
                      </span>
                    </div>
                    {preview && (
                      <div className="font-mono text-[10px] text-slate-500 dark:text-slate-400 truncate">
                        {preview}
                      </div>
                    )}
                  </div>
                )}
                <div className="flex gap-1.5">
                  <input
                    className="sg-input py-1 text-[11px] flex-1"
                    placeholder="向当前运行中 Worker 实时发送纠偏提示..."
                    value={steerMap[it.id] || ""}
                    onChange={(e) =>
                      setSteerMap((prev) => ({ ...prev, [it.id]: e.target.value }))
                    }
                  />
                  <button
                    type="button"
                    onClick={() => onSteerIntent(it.id)}
                    className="sg-btn-secondary text-[11px] py-1 px-2 shrink-0"
                  >
                    纠偏
                  </button>
                </div>
              </div>
            );
          })}
        </div>
      </div>

      {/* Live Activity Stream */}
      <div className="space-y-2.5">
        <div className="flex flex-wrap items-center justify-between gap-2">
          <div className="flex items-center gap-2 flex-wrap">
            <Terminal className="w-3.5 h-3.5 text-slate-700 dark:text-slate-200" />
            <span className="text-xs font-semibold text-slate-800 dark:text-slate-100">
              实时执行流 ({filteredActivities.length})
            </span>
            <span
              className={`px-2 py-0.5 rounded-full text-[10px] font-medium border ${
                liveStreamPaused
                  ? "border-amber-500/40 bg-amber-500/10 text-amber-700 dark:text-amber-300"
                  : "border-emerald-500/35 bg-emerald-500/10 text-emerald-700 dark:text-emerald-300"
              }`}
            >
              {liveStreamPaused ? "已暂停刷新" : "实时推送中"}
            </span>
          </div>
          <button
            type="button"
            onClick={onToggleStreamPaused}
            className="sg-btn-secondary text-[11px] py-1 px-2.5"
          >
            {liveStreamPaused ? (
              <>
                <Play className="w-3 h-3" />
                <span>恢复实时</span>
              </>
            ) : (
              <>
                <Pause className="w-3 h-3" />
                <span>暂停滚动</span>
              </>
            )}
          </button>
        </div>

        {/* Worker & Error Filters */}
        <div className="flex flex-wrap items-center gap-1">
          <button
            type="button"
            onClick={() => setWorkerFilter("all")}
            className={`px-2 py-0.5 rounded-md text-[11px] font-medium transition-colors ${
              workerFilter === "all"
                ? "bg-[#1A1917] text-[#FAF8F4] dark:bg-[#F3EFE6] dark:text-[#141311]"
                : "bg-[#EEEAE0]/70 dark:bg-[#22201D] text-slate-600 dark:text-slate-300"
            }`}
          >
            全部 ({totalActivityCount})
          </button>
          {activityWorkers.map((w) => (
            <button
              key={w}
              type="button"
              onClick={() => setWorkerFilter(w)}
              className={`px-2 py-0.5 rounded-md text-[11px] font-mono transition-colors ${
                workerFilter === w
                  ? "bg-[#1A1917] text-[#FAF8F4] dark:bg-[#F3EFE6] dark:text-[#141311]"
                  : "bg-[#EEEAE0]/70 dark:bg-[#22201D] text-slate-600 dark:text-slate-300"
              }`}
            >
              {w}
            </button>
          ))}
          <button
            type="button"
            onClick={() => setWorkerFilter("errors")}
            className={`px-2 py-0.5 rounded-md text-[11px] font-medium transition-colors ${
              workerFilter === "errors"
                ? "bg-rose-600 text-[#FAF8F4]"
                : "bg-rose-500/10 text-rose-700 dark:text-rose-300"
            }`}
          >
            仅报错 ({errorActivityCount})
          </button>
        </div>

        {filteredActivities.length === 0 ? (
          <div className="py-8 text-center text-xs text-slate-400 rounded-xl border border-dashed border-slate-200 dark:border-slate-800">
            暂无匹配的执行轨迹记录
          </div>
        ) : (
          <div className="space-y-1.5 max-h-[340px] overflow-y-auto pr-0.5">
            {visibleActivities.map((act, idx) => {
              const rowKey = String(act.id ?? `live-${act.created_at}-${idx}`);
              const cachedDetail =
                typeof act.id === "number" ? activityDetailCache[act.id] : undefined;
              const effectiveDetail = cachedDetail ?? act.detail ?? "";
              const hasDetail = Boolean(effectiveDetail.trim());
              const isOpen = Boolean(expandedActivityIds[rowKey]);
              const isLoadingFull =
                typeof act.id === "number" && loadingActivityDetailId === act.id;
              const preview = extractActivityTargetPreview(effectiveDetail);
              const tokTotal = (act.input_tokens ?? 0) + (act.output_tokens ?? 0);
              return (
                <div
                  key={rowKey}
                  style={{ contentVisibility: "auto", containIntrinsicSize: "0 76px" }}
                  className={`p-2.5 rounded-lg border text-xs space-y-1 min-w-0 ${
                    act.is_error
                      ? "border-rose-500/40 bg-rose-500/5"
                      : "border-slate-200 dark:border-slate-800 bg-[#FCFBF8] dark:bg-[#151412]"
                  }`}
                >
                  <div className="flex items-center justify-between gap-2 flex-wrap">
                    <div className="flex items-center gap-1.5 flex-wrap min-w-0">
                      <span className="px-1.5 py-0.5 rounded bg-[#EEEAE0] dark:bg-[#24221F] font-mono text-[11px] font-semibold text-slate-900 dark:text-[#F3EFE6]">
                        {act.worker || "agent"}
                      </span>
                      <span className="font-mono text-[11px] text-slate-700 dark:text-slate-200">
                        {act.tool || act.kind || "step"}
                      </span>
                      {act.node_id ? (
                        <span className="text-[10px] font-mono text-slate-400">
                          #{act.node_id}
                        </span>
                      ) : null}
                      {act.is_error && (
                        <span className="px-1.5 py-0.5 rounded bg-rose-500/15 text-rose-700 dark:text-rose-300 text-[10px] font-semibold">
                          报错
                        </span>
                      )}
                      {tokTotal > 0 && (
                        <span className="text-[10px] font-mono text-slate-400 tabular-nums">
                          {act.input_tokens ?? 0}↑/{act.output_tokens ?? 0}↓
                        </span>
                      )}
                    </div>
                    <div className="flex items-center gap-1.5 shrink-0">
                      <span className="text-[10px] text-slate-400">
                        {formatTimeAgo(Number(act.created_at || 0))}
                      </span>
                      {hasDetail && (
                        <button
                          type="button"
                          onClick={() => onToggleActivityDetail(rowKey, act)}
                          className="inline-flex items-center gap-0.5 text-[10px] text-slate-600 dark:text-slate-300 hover:underline"
                        >
                          {isOpen ? (
                            <ChevronDown className="w-3 h-3" />
                          ) : (
                            <ChevronRight className="w-3 h-3" />
                          )}
                          <span>{isLoadingFull ? "加载..." : "详情"}</span>
                        </button>
                      )}
                    </div>
                  </div>

                  <div className="text-slate-700 dark:text-slate-200 break-words">
                    {act.summary}
                  </div>

                  {!isOpen && preview && preview !== act.summary && (
                    <div className="font-mono text-[11px] text-slate-500 dark:text-slate-400 truncate">
                      {preview}
                    </div>
                  )}

                  {isOpen && hasDetail && (
                    <pre className="p-2.5 rounded-lg bg-[#161513] text-[#F2EFE9] border border-[#2C2924] font-mono text-[11px] whitespace-pre-wrap break-all overflow-x-auto max-h-64">
                      {isLoadingFull && cachedDetail === undefined
                        ? "正在按需加载完整输出..."
                        : effectiveDetail}
                    </pre>
                  )}
                </div>
              );
            })}
            {remainingActivities > 0 && (
              <div className="pt-1 text-center">
                <button
                  type="button"
                  onClick={onShowMore}
                  className="sg-btn-secondary text-[11px] py-1 px-3"
                >
                  显示更多更早轨迹（剩余 {remainingActivities} 条）
                </button>
              </div>
            )}
          </div>
        )}
      </div>

      {/* Intents Queue (running first, never hiding active low-id intents) */}
      <div className="space-y-2 pt-2 border-t border-slate-200 dark:border-slate-800">
        <div className="flex items-center justify-between gap-2 flex-wrap">
          <span className="text-xs font-semibold text-slate-600 dark:text-slate-300">
            探索意图队列 ({totalIntentsCount})
          </span>
          <button
            type="button"
            onClick={onRerunBlockedIntents}
            className="sg-btn-secondary text-xs py-1 px-2.5"
          >
            <RefreshCw className="w-3 h-3" />
            <span>重跑阻塞/停止意图</span>
          </button>
        </div>
        <div className="space-y-1.5 max-h-64 overflow-y-auto">
          {sortedIntents.map((it) => (
            <div
              key={it.id}
              className={`p-2.5 rounded-lg border text-xs space-y-1.5 ${
                it.state === "running"
                  ? "border-emerald-500/40 bg-emerald-500/5"
                  : "border-slate-200 dark:border-slate-800"
              }`}
            >
              <div className="flex items-start justify-between gap-2">
                <span className="text-slate-800 dark:text-slate-200 break-words">
                  <span className="font-mono text-slate-400">#{it.id}</span> {it.summary}
                </span>
                <div className="flex items-center gap-1.5 shrink-0">
                  {it.owner && (
                    <span className="text-[10px] font-mono text-slate-500 dark:text-slate-400">
                      {it.owner}
                    </span>
                  )}
                  <span className="px-1.5 py-0.5 rounded bg-slate-100 dark:bg-slate-800 text-[10px] font-mono">
                    {it.state}
                  </span>
                </div>
              </div>
            </div>
          ))}
        </div>
      </div>

      {/* Add Sub-goal + Goals */}
      <div className="space-y-2.5 pt-2 border-t border-slate-200 dark:border-slate-800">
        <form onSubmit={onAddGoalAndRevive} className="flex flex-wrap gap-2">
          <input
            className="sg-input flex-1 min-w-[200px] text-xs"
            placeholder="输入追加的新子目标或新验证范围（提交后自动唤醒并继续执行）..."
            value={newGoalText}
            onChange={(e) => setNewGoalText(e.target.value)}
          />
          <button
            type="submit"
            disabled={addingGoal || !newGoalText.trim()}
            className="sg-btn-primary text-xs px-3 py-1.5"
          >
            <Plus className="w-3.5 h-3.5" />
            <span>{addingGoal ? "提交中..." : "追加目标并续跑"}</span>
          </button>
        </form>

        <div className="space-y-1.5">
          <div className="text-xs font-semibold text-slate-600 dark:text-slate-300">
            任务目标节点 ({goals.length})
          </div>
          {goals.map((g) => (
            <div
              key={g.id}
              className="p-2.5 rounded-lg border border-slate-200 dark:border-slate-800 bg-slate-50/70 dark:bg-[#151412] flex items-start justify-between gap-2 text-xs"
            >
              <span className="text-slate-800 dark:text-slate-200 break-words">
                #{g.id} {g.summary}
              </span>
              <span
                className={`px-1.5 py-0.5 rounded text-[10px] font-mono shrink-0 ${
                  g.state === "open"
                    ? "bg-emerald-500/15 text-emerald-700 dark:text-emerald-300"
                    : "bg-slate-200/80 dark:bg-slate-800 text-slate-600 dark:text-slate-300"
                }`}
              >
                {g.state}
              </span>
            </div>
          ))}
        </div>
      </div>
    </div>
  );
});

const SharedChatStreamAndComposer = memo(function SharedChatStreamAndComposer({
  messages,
  expandedTraceMsgIds,
  setExpandedTraceMsgIds,
  sending,
  chatEndRef,
  emptyTitle,
  emptyDesc,
  quickPrompts,
  onQuickPrompt,
  showMentions,
  mentions,
  onInsertMention,
  chatInput,
  onChatInputChange,
  onComposerKeyDown,
  placeholder,
  primaryLabel,
  onPrimarySubmit,
  secondaryLabel,
  onSecondarySubmit,
}: {
  messages: ConversationMessage[];
  expandedTraceMsgIds: Record<number, boolean>;
  setExpandedTraceMsgIds: Dispatch<SetStateAction<Record<number, boolean>>>;
  sending: boolean;
  chatEndRef: RefObject<HTMLDivElement>;
  emptyTitle: string;
  emptyDesc: string;
  quickPrompts: string[];
  onQuickPrompt: (q: string) => void;
  showMentions: boolean;
  mentions: MentionItem[];
  onInsertMention: (label: string) => void;
  chatInput: string;
  onChatInputChange: (val: string) => void;
  onComposerKeyDown: (e: KeyboardEvent<HTMLTextAreaElement>) => void;
  placeholder: string;
  primaryLabel: string;
  onPrimarySubmit: () => void;
  secondaryLabel?: string;
  onSecondarySubmit?: () => void;
}) {
  return (
    <>
      {/* Messages Stream */}
      <div className="flex-1 overflow-y-auto p-4 space-y-3 min-h-0">
        {messages.length === 0 && (
          <div className="h-full flex flex-col items-center justify-center text-center max-w-md mx-auto py-6">
            <Sparkles className="w-8 h-8 text-slate-500 dark:text-slate-400" />
            <h4 className="mt-2.5 text-sm font-semibold">{emptyTitle}</h4>
            <p className="mt-1 text-xs text-slate-500 dark:text-slate-400">{emptyDesc}</p>
            <div className="mt-3.5 flex flex-wrap justify-center gap-2">
              {quickPrompts.map((q) => (
                <button
                  key={q}
                  type="button"
                  onClick={() => onQuickPrompt(q)}
                  className="text-xs px-3 py-1.5 rounded-full border border-slate-200 dark:border-slate-700 hover:border-slate-400 dark:hover:border-slate-500 bg-slate-50 dark:bg-slate-800/70 transition-colors"
                >
                  {q}
                </button>
              ))}
            </div>
          </div>
        )}

        {messages.map((m) => {
          const isUser = m.role === "user";
          const traces = m.tool_calls || [];
          const traceOpen = !!expandedTraceMsgIds[m.id];
          return (
            <div
              key={m.id}
              className={`flex flex-col ${isUser ? "items-end" : "items-start"} min-w-0`}
            >
              <div
                className={`max-w-[92%] sm:max-w-[85%] rounded-2xl px-3.5 py-2.5 text-sm leading-relaxed whitespace-pre-wrap break-words ${
                  isUser
                    ? "bg-[#1A1917] text-[#FAF8F4] dark:bg-[#F3EFE6] dark:text-[#141311] rounded-br-sm"
                    : "bg-slate-100 dark:bg-[#22201D] text-slate-900 dark:text-slate-100 border border-slate-200 dark:border-slate-800 rounded-bl-sm"
                }`}
              >
                {m.content}
              </div>
              {!isUser && traces.length > 0 && (
                <div className="mt-1.5 max-w-[92%] sm:max-w-[85%] w-full">
                  <button
                    type="button"
                    onClick={() =>
                      setExpandedTraceMsgIds((prev) => ({
                        ...prev,
                        [m.id]: !prev[m.id],
                      }))
                    }
                    className="inline-flex items-center gap-1.5 text-[11px] text-slate-500 dark:text-slate-400 hover:text-slate-900 dark:hover:text-slate-100 px-2 py-0.5 rounded bg-slate-100/80 dark:bg-slate-800/60"
                  >
                    <Wrench className="w-3 h-3" />
                    <span>已调用 {traces.length} 次工具/脚本</span>
                    {traceOpen ? (
                      <ChevronDown className="w-3 h-3" />
                    ) : (
                      <ChevronRight className="w-3 h-3" />
                    )}
                  </button>
                  {traceOpen && (
                    <div className="mt-1.5 space-y-1.5">
                      {traces.map((tr, i) => (
                        <div
                          key={i}
                          className="rounded-lg border border-slate-200 dark:border-slate-800 bg-[#FCFBF8] dark:bg-[#151412] p-2.5 text-xs"
                        >
                          <div className="flex items-center justify-between gap-2 font-mono">
                            <span
                              className={
                                tr.is_error
                                  ? "text-rose-500"
                                  : "text-slate-900 dark:text-slate-100 font-semibold"
                              }
                            >
                              {tr.tool}
                            </span>
                            <span className="text-[10px] text-slate-400 tabular-nums">
                              {tr.duration_ms}ms
                            </span>
                          </div>
                          <div className="text-[11px] text-slate-400 mt-1 font-mono truncate">
                            入参: {tr.input_preview}
                          </div>
                          <div className="text-[11px] text-slate-600 dark:text-slate-300 mt-1 font-mono whitespace-pre-wrap break-all">
                            {tr.output_preview}
                          </div>
                        </div>
                      ))}
                    </div>
                  )}
                </div>
              )}
              <span className="text-[10px] text-slate-400 mt-0.5 px-1">
                {formatDateTime(m.created_at)}
              </span>
            </div>
          );
        })}

        {sending && (
          <div className="flex items-center gap-2 text-xs text-slate-400 px-1">
            <Sparkles className="w-3.5 h-3.5 animate-pulse text-slate-700 dark:text-slate-200" />
            <span>正在处理指令并调用工具执行中...</span>
          </div>
        )}
        <div ref={chatEndRef} />
      </div>

      {/* Composer */}
      <div className="p-3 border-t border-slate-200 dark:border-slate-800 relative shrink-0">
        {showMentions && mentions.length > 0 && (
          <div className="absolute bottom-full left-3 right-3 mb-1 sg-card shadow-xl max-h-48 overflow-y-auto z-20 p-1">
            {mentions.map((mt) => (
              <button
                key={`${mt.kind}-${mt.id}`}
                type="button"
                onClick={() => onInsertMention(mt.label)}
                className="w-full px-3 py-1.5 text-left text-xs rounded-lg hover:bg-slate-100 dark:hover:bg-slate-800 flex items-center justify-between gap-2"
              >
                <span className="font-mono font-semibold text-slate-900 dark:text-slate-100 truncate">
                  {mt.label}
                </span>
                <span className="text-slate-400 shrink-0">{mt.detail}</span>
              </button>
            ))}
          </div>
        )}
        <div className="flex flex-col sm:flex-row sm:items-end gap-2">
          <textarea
            rows={2}
            className="sg-input resize-none flex-1 min-w-0"
            placeholder={placeholder}
            value={chatInput}
            onChange={(e) => void onChatInputChange(e.target.value)}
            onKeyDown={onComposerKeyDown}
          />
          <div className="flex items-center gap-1.5 shrink-0 justify-end">
            {secondaryLabel && onSecondarySubmit && (
              <button
                type="button"
                disabled={sending || !chatInput.trim()}
                onClick={onSecondarySubmit}
                className="sg-btn-secondary text-xs h-10 sm:h-[58px] px-3 whitespace-nowrap"
              >
                {secondaryLabel}
              </button>
            )}
            <button
              type="button"
              disabled={sending || !chatInput.trim()}
              onClick={onPrimarySubmit}
              className="sg-btn-primary text-xs h-10 sm:h-[58px] px-3.5 whitespace-nowrap"
            >
              <Send className="w-3.5 h-3.5" />
              <span>{primaryLabel}</span>
            </button>
          </div>
        </div>
      </div>
    </>
  );
});
