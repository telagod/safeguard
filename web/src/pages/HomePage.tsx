import { FormEvent, KeyboardEvent, useCallback, useEffect, useRef, useState } from "react";
import {
  Activity,
  Bot,
  ChevronDown,
  ChevronRight,
  Cpu,
  Database,
  FileText,
  Layers,
  MessageSquarePlus,
  Pause,
  Play,
  Plus,
  RefreshCw,
  Send,
  ShieldAlert,
  Sparkles,
  Square,
  Trash2,
  Wrench,
} from "lucide-react";
import { AgentAvatar } from "../components/AgentAvatar";
import { Drawer } from "../components/Modal";
import { api } from "../lib/api";
import {
  formatNumber,
  formatTimeAgo,
  TASK_STATUS_BADGE,
} from "../lib/format";
import {
  AgentRecord,
  Conversation,
  ConversationMessage,
  DashboardSummary,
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

export function HomePage({
  summary,
  refreshSignal,
  onRefresh,
  onNavigate,
  onJumpCategory,
  onOpenAgentBuilder,
  notify,
}: {
  summary: DashboardSummary | null;
  refreshSignal: number;
  onRefresh: () => void;
  onNavigate: (p: PageId) => void;
  onJumpCategory: (cat: string) => void;
  onOpenAgentBuilder: () => void;
  notify: (kind: "success" | "error" | "info", msg: string) => void;
}) {
  // Dispatcher bar state
  const [goal, setGoal] = useState("");
  const [scopeMode, setScopeMode] = useState<"free" | "category" | "collection">("free");
  const [scopeCat, setScopeCat] = useState("web_app");
  const [scopeColId, setScopeColId] = useState<string>("");
  const [dispatchAgent, setDispatchAgent] = useState("worker");
  const [dispatchWorkers, setDispatchWorkers] = useState("");
  const [dispatching, setDispatching] = useState(false);
  const [collections, setCollections] = useState<CollectionItem[]>([]);

  // Active task detail drawer
  const [inspectTask, setInspectTask] = useState<Task | null>(null);
  const [taskActivity, setTaskActivity] = useState<Array<Record<string, unknown>>>([]);

  // All-tasks & concurrency drawer
  const [tasksDrawerOpen, setTasksDrawerOpen] = useState(false);
  const [allTasks, setAllTasks] = useState<Task[]>([]);
  const [loadingTasks, setLoadingTasks] = useState(false);
  const [taskStatusFilter, setTaskStatusFilter] = useState<
    "all" | "running" | "queued" | "paused" | "completed"
  >("all");
  const [workerEdits, setWorkerEdits] = useState<Record<number, string>>({});
  const [savingTaskId, setSavingTaskId] = useState<number | null>(null);
  const [batchBusy, setBatchBusy] = useState(false);

  // Agent roster & chat state
  const [selectedAgentKey, setSelectedAgentKey] = useState<string>("dispatcher");
  const [conversations, setConversations] = useState<Conversation[]>([]);
  const [activeConvId, setActiveConvId] = useState<number | null>(null);
  const [messages, setMessages] = useState<ConversationMessage[]>([]);
  const [chatInput, setChatInput] = useState("");
  const [sending, setSending] = useState(false);
  const [mentions, setMentions] = useState<MentionItem[]>([]);
  const [showMentions, setShowMentions] = useState(false);
  const [expandedTraceMsgIds, setExpandedTraceMsgIds] = useState<Record<number, boolean>>({});
  const chatEndRef = useRef<HTMLDivElement | null>(null);

  const agents = summary?.agents ?? [];
  const enabledAgents = agents.filter((a) => a.enabled);
  const selectedAgent: AgentRecord | undefined =
    agents.find((a) => a.key === selectedAgentKey) ?? agents[0];

  useEffect(() => {
    api
      .get<{ items: CollectionItem[] }>("/collections")
      .then((res) => setCollections(res.items || []))
      .catch(() => {});
  }, [refreshSignal]);

  const loadConversations = useCallback(async (agentKey: string) => {
    try {
      const res = await api.get<{ items: Conversation[] }>(
        `/conversations?agent_key=${encodeURIComponent(agentKey)}`
      );
      const list = res.items || [];
      setConversations(list);
      if (list.length > 0) {
        setActiveConvId((prev) =>
          prev && list.some((c) => c.id === prev) ? prev : list[0].id
        );
      } else {
        setActiveConvId(null);
        setMessages([]);
      }
    } catch {
      // ignore
    }
  }, []);

  useEffect(() => {
    loadConversations(selectedAgentKey);
  }, [selectedAgentKey, loadConversations, refreshSignal]);

  useEffect(() => {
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
  }, [activeConvId]);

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
      const res = await api.post<{ task: Task; attached_assets: number }>(
        "/dispatch",
        payload
      );
      setGoal("");
      setDispatchWorkers("");
      notify(
        "success",
        `任务 #${res.task.id} 已派发给 ${dispatchAgent}（关联 ${res.attached_assets} 个资产）`
      );
      onRefresh();
    } catch (err) {
      notify("error", err instanceof Error ? err.message : "派发失败");
    } finally {
      setDispatching(false);
    }
  };

  const loadAllTasks = useCallback(async () => {
    setLoadingTasks(true);
    try {
      const res = await api.get<{ items: Task[] }>("/tasks");
      const list = res.items || [];
      setAllTasks(list);
      setWorkerEdits((prev) => {
        const next: Record<number, string> = { ...prev };
        for (const t of list) {
          next[t.id] = String(t.max_workers);
        }
        return next;
      });
    } catch (err) {
      notify("error", err instanceof Error ? err.message : "加载任务列表失败");
    } finally {
      setLoadingTasks(false);
    }
  }, [notify]);

  const openTasksDrawer = () => {
    setTasksDrawerOpen(true);
    void loadAllTasks();
  };

  const handleTaskAction = async (tid: number, action: "pause" | "resume" | "stop") => {
    try {
      await api.post(`/tasks/${tid}/control`, { action });
      notify("info", `任务 #${tid} 已执行 ${action}`);
      onRefresh();
      if (tasksDrawerOpen) {
        void loadAllTasks();
      }
    } catch (err) {
      notify("error", err instanceof Error ? err.message : "操作失败");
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

  const openTaskInspector = async (t: Task) => {
    setInspectTask(t);
    try {
      const res = await api.get<{ items: Array<Record<string, unknown>> }>(
        `/tasks/${t.id}/activity?limit=30`
      );
      setTaskActivity(res.items || []);
    } catch {
      setTaskActivity([]);
    }
  };

  const createNewConversation = async () => {
    try {
      const agName = selectedAgent?.name || selectedAgentKey;
      const conv = await api.post<Conversation>("/conversations", {
        title: `与 ${agName} 对话`,
        agent_key: selectedAgentKey,
      });
      await loadConversations(selectedAgentKey);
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
      await loadConversations(selectedAgentKey);
    } catch (err) {
      notify("error", err instanceof Error ? err.message : "删除会话失败");
    }
  };

  const sendMessage = async (textOverride?: string) => {
    const content = (textOverride ?? chatInput).trim();
    if (!content || sending) return;
    setSending(true);
    setShowMentions(false);

    try {
      let convId = activeConvId;
      if (!convId) {
        const conv = await api.post<Conversation>("/conversations", {
          title: content.slice(0, 24),
          agent_key: selectedAgentKey,
        });
        convId = conv.id;
        setActiveConvId(convId);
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
      loadConversations(selectedAgentKey);
      onRefresh();
      setTimeout(() => chatEndRef.current?.scrollIntoView({ behavior: "smooth" }), 50);
    } catch (err) {
      notify("error", err instanceof Error ? err.message : "发送失败");
    } finally {
      setSending(false);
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
      sendMessage();
    }
  };

  const totalAssets = summary?.assets.total ?? 0;
  const doneAssets = summary?.assets.by_triage?.done ?? 0;
  const donePct = totalAssets > 0 ? Math.round((doneAssets / totalAssets) * 100) : 0;

  return (
    <div className="space-y-5">
      {!summary?.llm_configured && (
        <div className="rounded-xl border border-amber-300 dark:border-amber-500/40 bg-amber-50 dark:bg-amber-500/10 px-4 py-3 flex flex-wrap items-center justify-between gap-3 text-sm">
          <div className="flex items-center gap-2 text-amber-800 dark:text-amber-200">
            <ShieldAlert className="w-4 h-4 shrink-0" />
            <span>尚未激活大模型 (LLM) 配置，Agent 对话与智能调度需要先完成必须配置。</span>
          </div>
          <button
            onClick={() => onNavigate("settings")}
            className="sg-btn-primary text-xs py-1.5"
          >
            前往必须配置
          </button>
        </div>
      )}

      {/* 1. 数据屏 (Telemetry & 8-Category Overview) */}
      <section className="space-y-3">
        <div className="grid grid-cols-1 sm:grid-cols-2 xl:grid-cols-4 gap-3.5">
          <button
            onClick={() => onNavigate("assets")}
            className="sg-card p-4 text-left hover:border-slate-400 dark:hover:border-slate-600 transition-colors"
          >
            <div className="flex items-center justify-between text-xs text-slate-500 dark:text-slate-400">
              <span>资产总盘与处置率</span>
              <Database className="w-4 h-4 text-slate-700 dark:text-slate-200" />
            </div>
            <div className="mt-2 flex items-baseline justify-between">
              <span className="text-2xl font-bold tabular-nums">
                {formatNumber(totalAssets)}
              </span>
              <span className="text-xs font-medium text-emerald-600 dark:text-emerald-400 tabular-nums">
                已完成 {donePct}%
              </span>
            </div>
            <div className="mt-2.5 h-1.5 rounded-full bg-slate-100 dark:bg-slate-800 overflow-hidden">
              <div
                className="h-full bg-[#1A1917] dark:bg-[#F3EFE6] rounded-full transition-all"
                style={{ width: `${donePct}%` }}
              />
            </div>
          </button>

          <div className="sg-card p-4">
            <div className="flex items-center justify-between text-xs text-slate-500 dark:text-slate-400">
              <span>总调度运行态</span>
              <Activity className="w-4 h-4 text-emerald-500" />
            </div>
            <div className="mt-2 flex items-baseline justify-between gap-2">
              <span className="text-2xl font-bold tabular-nums">
                {summary?.tasks.running ?? 0}
                <span className="text-xs font-normal text-slate-400 ml-1">运行中</span>
              </span>
              <span className="text-xs text-slate-500 dark:text-slate-400 tabular-nums truncate">
                排队 {summary?.tasks.queued ?? 0} · 完成 {summary?.tasks.completed ?? 0} / 总 {summary?.tasks.total ?? 0}
              </span>
            </div>
            <div className="mt-2 text-xs text-slate-500 dark:text-slate-400 flex items-center justify-between gap-2">
              <span>脚本库复用</span>
              <span className="font-mono font-semibold text-slate-800 dark:text-slate-200 tabular-nums">
                {summary?.scripts.total_uses ?? 0} 次 ({summary?.scripts.total ?? 0} 个)
              </span>
            </div>
          </div>

          <button
            onClick={() => onNavigate("reports")}
            className="sg-card p-4 text-left hover:border-rose-500/50 transition-colors"
          >
            <div className="flex items-center justify-between text-xs text-slate-500 dark:text-slate-400">
              <span>人话简报与漏洞</span>
              <FileText className="w-4 h-4 text-rose-500" />
            </div>
            <div className="mt-2 flex items-baseline justify-between">
              <span className="text-2xl font-bold tabular-nums">
                {summary?.reports.unread ?? 0}
                <span className="text-xs font-normal text-slate-400 ml-1">未读简报</span>
              </span>
              <span className="text-xs font-medium text-rose-600 dark:text-rose-400 tabular-nums">
                高危+严重 {(summary?.findings.critical ?? 0) + (summary?.findings.high ?? 0)}
              </span>
            </div>
            <div className="mt-2 text-xs text-slate-500 dark:text-slate-400 flex items-center justify-between">
              <span>总漏洞 / 总简报</span>
              <span className="tabular-nums">
                {summary?.findings.total ?? 0} / {summary?.reports.total ?? 0}
              </span>
            </div>
          </button>

          <div className="sg-card p-4">
            <div className="flex items-center justify-between text-xs text-slate-500 dark:text-slate-400">
              <span>算力与 Token 效率</span>
              <Cpu className="w-4 h-4 text-slate-700 dark:text-slate-200" />
            </div>
            <div className="mt-2 flex items-baseline justify-between gap-2">
              <span className="text-2xl font-bold tabular-nums">
                {formatNumber(summary?.tokens.today_tokens ?? 0)}
                <span className="text-xs font-normal text-slate-400 ml-1">今日Token</span>
              </span>
              <span className="text-[11px] px-1.5 py-0.5 rounded bg-emerald-500/15 text-emerald-700 dark:text-emerald-300 font-mono shrink-0">
                KV 命中 {(summary?.token_efficiency?.cache_hit_pct ?? 0).toFixed(1)}%
              </span>
            </div>
            <div className="mt-2 text-xs text-slate-500 dark:text-slate-400 flex items-center justify-between gap-2">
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
        <div className="sg-card p-3">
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
                className="px-2.5 py-2 rounded-lg border border-slate-200 dark:border-slate-800 hover:border-slate-400 dark:hover:border-slate-600 bg-slate-50/70 dark:bg-[#151412] text-left transition-colors min-w-0"
              >
                <div className="text-[11px] font-medium text-slate-700 dark:text-slate-200 truncate">
                  {cat.label}
                </div>
                <div className="mt-1 flex items-baseline justify-between gap-1">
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

      {/* 2. 总调度 (Master Dispatcher) */}
      <section className="sg-card p-4 space-y-3">
        <div className="flex flex-wrap items-center justify-between gap-2">
          <div className="flex items-center gap-2">
            <span className="w-2 h-2 rounded-full bg-[#1A1917] dark:bg-[#F3EFE6]" />
            <h3 className="text-sm font-semibold">总调度台</h3>
            <span className="text-xs text-slate-500 dark:text-slate-400">
              选定目标范围并指派任意 Agent 一键拉起执行
            </span>
          </div>
          <button
            type="button"
            onClick={openTasksDrawer}
            className="sg-btn-secondary text-xs py-1 px-2.5"
          >
            <Layers className="w-3.5 h-3.5" />
            <span>全部任务与并行 ({summary?.tasks.total ?? 0})</span>
          </button>
        </div>

        <form onSubmit={handleDispatch} className="grid grid-cols-1 md:grid-cols-12 gap-2.5">
          <input
            className="sg-input md:col-span-4"
            placeholder="输入调度目标（如：排查所有待处理 API 接口未授权访问并生成人话简报）"
            value={goal}
            onChange={(e) => setGoal(e.target.value)}
          />
          <select
            className="sg-input md:col-span-2"
            value={scopeMode}
            onChange={(e) => setScopeMode(e.target.value as "free" | "category" | "collection")}
          >
            <option value="free">自由目标 / 全盘</option>
            <option value="category">按专业分类</option>
            <option value="collection">按资产合集</option>
          </select>

          {scopeMode === "category" && (
            <select
              className="sg-input md:col-span-2"
              value={scopeCat}
              onChange={(e) => setScopeCat(e.target.value)}
            >
              {(summary?.assets.taxonomy ?? []).map((c) => (
                <option key={c.category} value={c.category}>
                  {c.label} ({c.total})
                </option>
              ))}
            </select>
          )}
          {scopeMode === "collection" && (
            <select
              className="sg-input md:col-span-2"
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
          )}
          {scopeMode === "free" && (
            <div className="hidden md:flex md:col-span-2 items-center px-3 rounded-lg border border-dashed border-slate-200 dark:border-slate-800 text-xs text-slate-400">
              自动提取范围
            </div>
          )}

          <input
            type="number"
            min={1}
            max={64}
            className="sg-input md:col-span-1 tabular-nums"
            placeholder={`${summary?.tasks.default_workers ?? 3}并发`}
            title="单任务并行 Worker 数（留空继承全局默认）"
            value={dispatchWorkers}
            onChange={(e) => setDispatchWorkers(e.target.value)}
          />

          <select
            className="sg-input md:col-span-2"
            value={dispatchAgent}
            onChange={(e) => setDispatchAgent(e.target.value)}
          >
            {enabledAgents.map((a) => (
              <option key={a.key} value={a.key}>
                {a.name}
              </option>
            ))}
          </select>

          <button
            type="submit"
            disabled={dispatching}
            className="sg-btn-primary md:col-span-1"
          >
            <Play className="w-3.5 h-3.5" />
            <span>{dispatching ? "派发中" : "派发"}</span>
          </button>
        </form>

        {(summary?.tasks.recent ?? []).length > 0 && (
          <div className="flex items-center gap-2 overflow-x-auto pb-1 pt-1">
            {(summary?.tasks.recent ?? []).slice(0, 6).map((t) => {
              const badge = TASK_STATUS_BADGE[t.status] || TASK_STATUS_BADGE.running;
              return (
                <div
                  key={t.id}
                  className="shrink-0 flex items-center gap-2 px-3 py-1.5 rounded-lg border border-slate-200 dark:border-slate-800 bg-slate-50/70 dark:bg-[#151412] text-xs"
                >
                  <button
                    onClick={() => openTaskInspector(t)}
                    className="font-medium hover:underline truncate max-w-[180px]"
                    title={t.goal}
                  >
                    #{t.id} {t.title}
                  </button>
                  <span className={`px-1.5 py-0.5 rounded border text-[10px] ${badge.cls}`}>
                    {badge.label}
                  </span>
                  <span className="text-[10px] font-mono text-slate-400">
                    @{t.agent_key} · {t.max_workers}W
                  </span>
                  {t.status === "running" && (
                    <button
                      onClick={() => handleTaskAction(t.id, "pause")}
                      className="p-0.5 text-amber-500 hover:bg-amber-500/10 rounded"
                      title="暂停"
                    >
                      <Pause className="w-3 h-3" />
                    </button>
                  )}
                  {t.status === "paused" && (
                    <button
                      onClick={() => handleTaskAction(t.id, "resume")}
                      className="p-0.5 text-emerald-500 hover:bg-emerald-500/10 rounded"
                      title="继续"
                    >
                      <Play className="w-3 h-3" />
                    </button>
                  )}
                  {(t.status === "running" || t.status === "paused" || t.status === "queued") && (
                    <button
                      onClick={() => handleTaskAction(t.id, "stop")}
                      className="p-0.5 text-rose-500 hover:bg-rose-500/10 rounded"
                      title="停止"
                    >
                      <Square className="w-3 h-3" />
                    </button>
                  )}
                </div>
              );
            })}
          </div>
        )}
      </section>

      {/* 3. 主工作区：左 Agent 列表 + 右 Agent 对话界面 */}
      <section className="grid grid-cols-1 lg:grid-cols-12 gap-4 items-stretch">
        {/* Left: Agent Roster */}
        <div className="lg:col-span-4 xl:col-span-3 sg-card p-3.5 flex flex-col max-h-[620px]">
          <div className="flex items-center justify-between mb-3">
            <div className="flex items-center gap-2">
              <Bot className="w-4 h-4 text-slate-700 dark:text-slate-200" />
              <h3 className="text-sm font-semibold">Agent 列表</h3>
              <span className="text-xs text-slate-400 tabular-nums">({enabledAgents.length})</span>
            </div>
            <button
              onClick={onOpenAgentBuilder}
              className="sg-btn-secondary text-xs px-2.5 py-1"
            >
              <Plus className="w-3.5 h-3.5" />
              <span>对话新建</span>
            </button>
          </div>

          <div className="flex-1 overflow-y-auto space-y-2 pr-0.5">
            {enabledAgents.map((ag) => {
              const active = ag.key === selectedAgentKey;
              const capCount =
                ag.tool_groups.length + ag.scripts.length + ag.skills.length;
              return (
                <button
                  key={ag.key}
                  onClick={() => setSelectedAgentKey(ag.key)}
                  className={`w-full p-2.5 rounded-xl border text-left transition-all ${
                    active
                      ? "border-[#1A1917] bg-[#EEEAE0] dark:border-[#E8E2D6]/70 dark:bg-[#24221F]"
                      : "border-slate-200 dark:border-slate-800 hover:border-slate-300 dark:hover:border-slate-700 bg-slate-50/50 dark:bg-[#151412]"
                  }`}
                >
                  <div className="flex items-start gap-2.5">
                    <AgentAvatar avatar={ag.avatar} color={ag.color} size="md" />
                    <div className="min-w-0 flex-1">
                      <div className="flex items-center justify-between gap-1">
                        <span className="text-sm font-medium truncate">
                          {ag.name}
                        </span>
                        <span className="text-[10px] px-1.5 py-0.5 rounded bg-slate-200/70 dark:bg-slate-800 text-slate-600 dark:text-slate-300 shrink-0">
                          {ag.role}
                        </span>
                      </div>
                      <p className="text-xs text-slate-500 dark:text-slate-400 line-clamp-2 mt-0.5">
                        {ag.description}
                      </p>
                      <div className="mt-1.5 flex items-center gap-2 text-[10px] text-slate-400 tabular-nums">
                        <span>{capCount} 项能力</span>
                        <span>·</span>
                        <span>{ag.conversation_count ?? 0} 会话</span>
                      </div>
                    </div>
                  </div>
                </button>
              );
            })}
          </div>
        </div>

        {/* Right: Real Tool-Equipped Agent Chat */}
        <div className="lg:col-span-8 xl:col-span-9 sg-card flex flex-col h-[620px] min-w-0">
          {/* Chat Header */}
          <div className="px-4 py-3 border-b border-slate-200 dark:border-slate-800 flex flex-wrap items-center justify-between gap-2">
            <div className="flex items-center gap-2.5 min-w-0">
              <AgentAvatar
                avatar={selectedAgent?.avatar}
                color={selectedAgent?.color}
                size="sm"
              />
              <div className="min-w-0">
                <div className="text-sm font-semibold truncate">
                  {selectedAgent?.name || selectedAgentKey}
                </div>
                <div className="text-[11px] text-slate-400 truncate">
                  {selectedAgent?.tool_groups.join(" · ") || "可插拔能力已就绪"}
                </div>
              </div>
            </div>

            <div className="flex items-center gap-2 shrink-0">
              <select
                className="sg-input py-1 text-xs w-44"
                value={activeConvId ?? ""}
                onChange={(e) => setActiveConvId(Number(e.target.value) || null)}
              >
                {conversations.length === 0 && <option value="">新建对话即可开始</option>}
                {conversations.map((c) => (
                  <option key={c.id} value={c.id}>
                    {c.title} ({formatTimeAgo(c.updated_at)})
                  </option>
                ))}
              </select>
              <button
                onClick={createNewConversation}
                className="sg-btn-secondary text-xs py-1 px-2.5"
                title="开启新会话"
              >
                <MessageSquarePlus className="w-3.5 h-3.5" />
                <span className="hidden sm:inline">新对话</span>
              </button>
              {activeConvId && (
                <button
                  onClick={deleteActiveConversation}
                  className="sg-btn-secondary text-xs py-1 px-2 text-rose-500"
                  title="删除当前会话"
                >
                  <Trash2 className="w-3.5 h-3.5" />
                </button>
              )}
            </div>
          </div>

          {/* Messages Stream */}
          <div className="flex-1 overflow-y-auto p-4 space-y-3">
            {messages.length === 0 && (
              <div className="h-full flex flex-col items-center justify-center text-center max-w-md mx-auto py-8">
                <AgentAvatar
                  avatar={selectedAgent?.avatar}
                  color={selectedAgent?.color}
                  size="lg"
                />
                <h4 className="mt-3 text-sm font-semibold">
                  直接指挥「{selectedAgent?.name || selectedAgentKey}」
                </h4>
                <p className="mt-1 text-xs text-slate-500 dark:text-slate-400">
                  输入指令即可调用资产库、派发任务、执行复用脚本、生成人话简报或触发系统自我进化。支持输入 <code className="px-1 py-0.5 rounded bg-slate-100 dark:bg-slate-800">@</code> 引用资产或任务。
                </p>
                <div className="mt-4 flex flex-wrap justify-center gap-2">
                  {[
                    "盘点当前待处理资产并按风险排序",
                    "派发任务排查 API 与微服务分类资产",
                    "把最近结果整理成一份人话简报",
                    "复盘近期工具调用并提出自我进化建议",
                  ].map((q) => (
                    <button
                      key={q}
                      onClick={() => sendMessage(q)}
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
                  className={`flex flex-col ${isUser ? "items-end" : "items-start"}`}
                >
                  <div
                    className={`max-w-[88%] rounded-2xl px-4 py-2.5 text-sm leading-relaxed whitespace-pre-wrap break-words ${
                      isUser
                        ? "bg-[#1A1917] text-[#FAF8F4] dark:bg-[#F3EFE6] dark:text-[#141311] rounded-br-sm"
                        : "bg-slate-100 dark:bg-[#22201D] text-slate-900 dark:text-slate-100 border border-slate-200 dark:border-slate-800 rounded-bl-sm"
                    }`}
                  >
                    {m.content}
                  </div>
                  {!isUser && traces.length > 0 && (
                    <div className="mt-1.5 max-w-[88%] w-full">
                      <button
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
                </div>
              );
            })}
            {sending && (
              <div className="flex items-center gap-2 text-xs text-slate-400 px-1">
                <Sparkles className="w-3.5 h-3.5 animate-pulse text-slate-700 dark:text-slate-200" />
                <span>Agent 正在思考并调用工具执行中...</span>
              </div>
            )}
            <div ref={chatEndRef} />
          </div>

          {/* Chat Composer */}
          <div className="p-3 border-t border-slate-200 dark:border-slate-800 relative">
            {showMentions && mentions.length > 0 && (
              <div className="absolute bottom-full left-3 right-3 mb-1 sg-card shadow-xl max-h-48 overflow-y-auto z-20 p-1">
                {mentions.map((mt) => (
                  <button
                    key={`${mt.kind}-${mt.id}`}
                    type="button"
                    onClick={() => insertMention(mt.label)}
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
            <div className="flex items-end gap-2">
              <textarea
                rows={2}
                className="sg-input resize-none flex-1"
                placeholder={`给 ${selectedAgent?.name || selectedAgentKey} 下达指令（Enter 发送，Shift+Enter 换行，@ 引用资产/任务）`}
                value={chatInput}
                onChange={(e) => handleChatInputChange(e.target.value)}
                onKeyDown={handleComposerKeyDown}
              />
              <button
                type="button"
                disabled={sending || !chatInput.trim()}
                onClick={() => sendMessage()}
                className="sg-btn-primary h-[58px] px-4"
              >
                <Send className="w-4 h-4" />
                <span className="hidden sm:inline">发送</span>
              </button>
            </div>
          </div>
        </div>
      </section>

      {/* Task Activity Inspector Drawer */}
      <Drawer
        open={!!inspectTask}
        onClose={() => setInspectTask(null)}
        title={inspectTask ? `任务 #${inspectTask.id} · ${inspectTask.title}` : ""}
        subtitle={inspectTask ? `绑定 Agent: @${inspectTask.agent_key} · 状态: ${inspectTask.status}` : ""}
      >
        {inspectTask && (
          <div className="space-y-4">
            <div className="sg-card-elevated p-3.5 text-xs space-y-1.5">
              <div className="font-semibold text-slate-700 dark:text-slate-200">任务目标</div>
              <div className="text-slate-600 dark:text-slate-300 whitespace-pre-wrap">
                {inspectTask.goal}
              </div>
            </div>
            <div>
              <h4 className="text-xs font-semibold text-slate-500 dark:text-slate-400 mb-2">
                最近执行轨迹 ({taskActivity.length})
              </h4>
              <div className="space-y-2">
                {taskActivity.length === 0 && (
                  <p className="text-xs text-slate-400">暂无轨迹记录</p>
                )}
                {taskActivity.map((act, idx) => (
                  <div
                    key={idx}
                    className="p-2.5 rounded-lg border border-slate-200 dark:border-slate-800 text-xs space-y-1"
                  >
                    <div className="flex items-center justify-between">
                      <span className="font-mono font-semibold text-slate-800 dark:text-slate-100">
                        {String(act.worker || "")} · {String(act.tool || act.kind || "")}
                      </span>
                      <span className="text-[10px] text-slate-400">
                        {formatTimeAgo(Number(act.created_at || 0))}
                      </span>
                    </div>
                    <div className="text-slate-600 dark:text-slate-300 break-words">
                      {String(act.summary || "")}
                    </div>
                  </div>
                ))}
              </div>
            </div>
          </div>
        )}
      </Drawer>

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
                  onClick={() => setTaskStatusFilter(tabItem.key)}
                  className={`px-2.5 py-1 rounded-lg text-xs font-medium transition-colors ${
                    taskStatusFilter === tabItem.key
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
              taskStatusFilter === "all" ? true : t.status === taskStatusFilter
            ).length === 0 ? (
              <div className="py-10 text-center text-xs text-slate-400">
                {loadingTasks ? "加载任务列表中..." : "当前筛选条件下暂无任务"}
              </div>
            ) : (
              allTasks
                .filter((t) =>
                  taskStatusFilter === "all" ? true : t.status === taskStatusFilter
                )
                .map((t) => {
                  const badge = TASK_STATUS_BADGE[t.status] || TASK_STATUS_BADGE.stopped;
                  const canResume =
                    t.status === "paused" || t.status === "stopped" || t.status === "failed";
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
                            void openTaskInspector(t);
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
                              title="暂停"
                            >
                              <Pause className="w-3 h-3" />
                              <span>暂停</span>
                            </button>
                          )}
                          {canResume && (
                            <button
                              type="button"
                              onClick={() => void handleTaskAction(t.id, "resume")}
                              className="sg-btn-secondary text-xs py-1 px-2 text-emerald-700 dark:text-emerald-300"
                              title="继续"
                            >
                              <Play className="w-3 h-3" />
                              <span>继续</span>
                            </button>
                          )}
                          {canStop && (
                            <button
                              type="button"
                              onClick={() => void handleTaskAction(t.id, "stop")}
                              className="sg-btn-secondary text-xs py-1 px-2 text-rose-600 dark:text-rose-300"
                              title="停止"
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
