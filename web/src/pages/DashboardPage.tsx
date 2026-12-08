import { useCallback, useEffect, useMemo, useState } from "react";
import {
  Activity,
  ArrowRight,
  Cpu,
  FileText,
  Flame,
  Layers,
  Pause,
  Play,
  Plus,
  ShieldAlert,
  Sparkles,
  Terminal,
} from "lucide-react";
import { FunnelStrip } from "../components/FunnelStrip";
import { HighPriorityAssetsPanel } from "../components/HighPriorityAssetsPanel";
import { AllTasksDrawer, CollectionItem, DispatchTaskModal } from "../components/TaskControlModals";
import { TokenChart } from "../components/ui/TokenChart";
import { api } from "../lib/api";
import {
  formatNumber,
  formatTimeAgo,
  isTaskTerminalOrPaused,
  RISK_BADGE,
  TASK_STATUS_BADGE,
} from "../lib/format";
import {
  fetchHighPriorityAssets,
  formatAssetTarget,
  HIGH_PRIORITY_CATEGORIES,
  P0_CATEGORIES,
  P1_CATEGORIES,
  ScoredAsset,
} from "../lib/priority";
import {
  Asset,
  DailyTokenStat,
  DashboardSummary,
  ModelTokenStat,
  PageId,
  Task,
} from "../types";

interface ToolStatRow {
  tool: string;
  total_calls: number;
  error_calls: number;
}

const HIGH_CAT_SET = new Set<string>(HIGH_PRIORITY_CATEGORIES);

export function DashboardPage({
  summary,
  refreshSignal,
  onRefresh,
  onNavigate,
  onJumpCategory,
  onJumpHighPriorityAssets,
  onJumpTask,
  notify,
}: {
  summary: DashboardSummary | null;
  refreshSignal: number;
  onRefresh: () => void;
  onNavigate: (p: PageId) => void;
  onJumpCategory: (cat: string) => void;
  onJumpHighPriorityAssets: () => void;
  onJumpTask: (tid: number) => void;
  notify: (kind: "success" | "error" | "info", msg: string) => void;
}) {
  const [dailyTokens, setDailyTokens] = useState<DailyTokenStat[]>([]);
  const [modelStats, setModelStats] = useState<ModelTokenStat[]>([]);
  const [toolStats, setToolStats] = useState<ToolStatRow[]>([]);
  const [allTasks, setAllTasks] = useState<Task[]>([]);
  const [collections, setCollections] = useState<CollectionItem[]>([]);
  const [highPriorityAssets, setHighPriorityAssets] = useState<ScoredAsset[]>([]);
  const [loadingHighPriority, setLoadingHighPriority] = useState(true);
  const [dispatchingAssetId, setDispatchingAssetId] = useState<number | null>(null);
  const [loadingTasks, setLoadingTasks] = useState(false);

  const [dispatchOpen, setDispatchOpen] = useState(false);
  const [tasksDrawerOpen, setTasksDrawerOpen] = useState(false);
  const [workerEdits, setWorkerEdits] = useState<Record<number, string>>({});
  const [savingTaskId, setSavingTaskId] = useState<number | null>(null);
  const [batchBusy, setBatchBusy] = useState(false);

  const loadAllTasks = useCallback(async () => {
    setLoadingTasks(true);
    try {
      const res = await api.get<{ items: Task[] }>("/tasks");
      const list = res.items || [];
      setAllTasks(list);
      setWorkerEdits((prev) => {
        const next: Record<number, string> = { ...prev };
        for (const t of list) {
          if (!(t.id in next)) next[t.id] = String(t.max_workers);
        }
        return next;
      });
    } catch {
      // fallback to summary.tasks.recent
    } finally {
      setLoadingTasks(false);
    }
  }, []);

  const loadAnalyticsAndPriority = useCallback(async () => {
    setLoadingHighPriority(true);
    const [dailyRes, modelRes, toolRes, colRes, hpRes] = await Promise.allSettled([
      api.get<{ items: DailyTokenStat[] }>("/tokens/daily?days=14"),
      api.get<{ items: ModelTokenStat[] }>("/tokens/by-model"),
      api.get<{ items: ToolStatRow[] }>("/commands/stats"),
      api.get<{ items: CollectionItem[] }>("/collections"),
      fetchHighPriorityAssets({ onlyUnprocessed: true, perCategoryLimit: 25 }),
    ]);
    if (dailyRes.status === "fulfilled") {
      setDailyTokens([...(dailyRes.value.items || [])].reverse());
    }
    if (modelRes.status === "fulfilled") {
      setModelStats(modelRes.value.items || []);
    }
    if (toolRes.status === "fulfilled") {
      setToolStats(toolRes.value.items || []);
    }
    if (colRes.status === "fulfilled") {
      setCollections(colRes.value.items || []);
    }
    if (hpRes.status === "fulfilled") {
      setHighPriorityAssets(hpRes.value);
    }
    setLoadingHighPriority(false);
  }, []);

  useEffect(() => {
    void loadAnalyticsAndPriority();
    void loadAllTasks();
  }, [refreshSignal, loadAnalyticsAndPriority, loadAllTasks]);

  const handleQuickDispatchAsset = async (asset: Asset) => {
    setDispatchingAssetId(asset.id);
    const target = formatAssetTarget(asset);
    try {
      const res = await api.post<Task>("/tasks", {
        title: `高优排查 · ${target.slice(0, 48)}`,
        goal: `针对高优先级资产 ${target} 进行深度安全排查、权限绕过探测与可验证漏洞复现`,
        asset_ids: [asset.id],
        max_workers: summary?.tasks.default_workers ?? 3,
        agent_key: "worker",
      });
      notify("success", `已为 ${target} 创建任务 #${res.id}`);
      onRefresh();
      onJumpTask(res.id);
    } catch (err) {
      notify("error", err instanceof Error ? err.message : "派发排查任务失败");
    } finally {
      setDispatchingAssetId(null);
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
          : `任务 #${tid} 已唤醒运行`
      );
      await loadAllTasks();
      onRefresh();
    } catch (err) {
      notify("error", err instanceof Error ? err.message : "操作失败");
    }
  };

  const handleContinueTask = async (tid: number) => {
    try {
      const res = await api.post<{ previous_status: string }>(`/tasks/${tid}/continue`, {
        message: "",
      });
      notify("success", `任务 #${tid} 已由「${res.previous_status}」恢复运行`);
      await loadAllTasks();
      onRefresh();
    } catch (err) {
      notify("error", err instanceof Error ? err.message : "续跑任务失败");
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
      notify("success", `任务 #${taskId} 并发数已更新为 ${parsed}`);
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
      notify("info", "当前无运行中任务");
      return;
    }
    setBatchBusy(true);
    try {
      const res = await api.post<{ ok_ids: number[] }>("/tasks/control/batch", {
        ids,
        action: "pause",
      });
      notify("success", `已暂停 ${res.ok_ids?.length ?? 0} 个运行中任务`);
      await loadAllTasks();
      onRefresh();
    } catch (err) {
      notify("error", err instanceof Error ? err.message : "批量暂停失败");
    } finally {
      setBatchBusy(false);
    }
  };

  const agents = summary?.agents ?? [];
  const enabledAgents = useMemo(() => agents.filter((a) => a.enabled), [agents]);
  const missionTasks = allTasks.length > 0 ? allTasks : summary?.tasks.recent ?? [];

  // Sort active running tasks to top for operational clarity
  const prioritizedTasks = useMemo(() => {
    return [...missionTasks].sort((a, b) => {
      const aRun = a.status === "running" || a.status === "settling" ? 0 : 1;
      const bRun = b.status === "running" || b.status === "settling" ? 0 : 1;
      if (aRun !== bRun) return aRun - bRun;
      return (b.last_active_at || b.updated_at || 0) - (a.last_active_at || a.updated_at || 0);
    });
  }, [missionTasks]);

  const taxonomySorted = useMemo(() => {
    const list = [...(summary?.assets.taxonomy ?? [])];
    const weight = (cat: string) =>
      P0_CATEGORIES.has(cat) ? 0 : P1_CATEGORIES.has(cat) ? 1 : 2;
    list.sort((a, b) => {
      const wa = weight(a.category);
      const wb = weight(b.category);
      if (wa !== wb) return wa - wb;
      return b.unprocessed - a.unprocessed || b.total - a.total;
    });
    return list;
  }, [summary]);

  const totalAssets = summary?.assets.total ?? 0;
  const doneAssets = summary?.assets.by_triage?.done ?? 0;
  const donePct = totalAssets > 0 ? Math.round((doneAssets / totalAssets) * 100) : 0;

  const highPriorityUnprocessed = useMemo(() => {
    return (summary?.assets.taxonomy ?? [])
      .filter((c) => HIGH_CAT_SET.has(c.category))
      .reduce((acc, c) => acc + (c.unprocessed || 0), 0);
  }, [summary]);

  const totalFindings = summary?.findings.total ?? 0;
  const highCritCount = (summary?.findings.critical ?? 0) + (summary?.findings.high ?? 0);

  return (
    <div className="space-y-6 min-w-0">
      {/* Compact Action Strip (no duplicate boxed title banner) */}
      <div className="flex flex-wrap items-end justify-between gap-3">
        <div className="min-w-0">
          <div className="sg-kicker">OPERATIONS OVERVIEW</div>
          <h1 className="text-[20px] sm:text-[22px] font-semibold tracking-[-0.02em] text-slate-900 dark:text-[#F3F1EC] mt-0.5">
            安全作战态势
          </h1>
        </div>

        <div className="flex flex-wrap items-center gap-2 shrink-0">
          <button
            type="button"
            onClick={() => {
              setTasksDrawerOpen(true);
              void loadAllTasks();
            }}
            className="sg-btn-secondary text-xs py-1.5 px-3"
          >
            <Layers className="w-3.5 h-3.5" />
            <span>任务队列 ({missionTasks.length})</span>
          </button>
          <button
            type="button"
            onClick={() => onNavigate("command")}
            className="sg-btn-secondary text-xs py-1.5 px-3"
          >
            <span>指挥中心</span>
            <ArrowRight className="w-3.5 h-3.5" />
          </button>
          <button
            type="button"
            onClick={() => setDispatchOpen(true)}
            className="sg-btn-primary text-xs py-1.5 px-3.5"
          >
            <Plus className="w-3.5 h-3.5" />
            <span>新建任务</span>
          </button>
        </div>
      </div>

      {summary && !summary.llm_configured && (
        <div className="rounded-xl border border-amber-500/35 bg-amber-500/8 px-4 py-3 flex flex-wrap items-center justify-between gap-3 text-xs">
          <div className="flex items-center gap-2 text-amber-800 dark:text-amber-200 font-medium">
            <ShieldAlert className="w-4 h-4 shrink-0" />
            <span>尚未激活大模型节点，Agent 调度、漏洞复测与战果生成需要先完成平台设置。</span>
          </div>
          <button
            type="button"
            onClick={() => onNavigate("settings")}
            className="sg-btn-primary text-xs py-1 px-3"
          >
            配置模型
          </button>
        </div>
      )}

      {/* Row 1: 4 Clean, Single-Domain Hero KPIs */}
      <section className="grid grid-cols-1 sm:grid-cols-2 xl:grid-cols-4 gap-3.5">
        {/* KPI 1: High-Priority Unprocessed Assets */}
        <button
          type="button"
          onClick={onJumpHighPriorityAssets}
          className="sg-card p-4 sm:p-5 text-left hover:border-[var(--border-strong)] transition-colors min-w-0 group"
        >
          <div className="flex items-center justify-between">
            <span className="sg-kicker">高优待排查资产</span>
            <Flame className="w-4 h-4 text-rose-500" />
          </div>
          <div className="mt-3 flex items-baseline justify-between gap-2">
            <span className="text-[30px] font-semibold tracking-[-0.03em] leading-none tabular-nums text-slate-900 dark:text-[#F3F1EC]">
              {formatNumber(highPriorityUnprocessed)}
            </span>
            <span className="text-xs font-medium text-rose-600 dark:text-rose-400 group-hover:underline">
              立即聚焦 →
            </span>
          </div>
          <div className="mt-3.5 h-1 rounded-full bg-[var(--bg-subtle)] overflow-hidden">
            <div
              className="h-full bg-[#141413] dark:bg-[#F3F1EC] rounded-full"
              style={{ width: `${donePct}%` }}
            />
          </div>
          <div className="mt-2 text-[11.5px] text-slate-500 dark:text-slate-400 flex items-center justify-between tabular-nums">
            <span>总资产 {formatNumber(totalAssets)}</span>
            <span>处置率 {donePct}%</span>
          </div>
        </button>

        {/* KPI 2: Critical/High Findings & Unread Briefings */}
        <button
          type="button"
          onClick={() => onNavigate("reports")}
          className="sg-card p-4 sm:p-5 text-left hover:border-[var(--border-strong)] transition-colors min-w-0"
        >
          <div className="flex items-center justify-between">
            <span className="sg-kicker">高危与严重战果</span>
            <FileText className="w-4 h-4 text-orange-500" />
          </div>
          <div className="mt-3 flex items-baseline justify-between gap-2">
            <span className="text-[30px] font-semibold tracking-[-0.03em] leading-none tabular-nums text-slate-900 dark:text-[#F3F1EC]">
              {highCritCount}
            </span>
            {(summary?.reports.unread ?? 0) > 0 ? (
              <span className="px-1.5 py-0.5 rounded bg-rose-500/12 text-rose-700 dark:text-rose-300 border border-rose-500/30 text-[10.5px] font-mono font-semibold tabular-nums">
                {summary?.reports.unread} 未读
              </span>
            ) : (
              <span className="text-xs text-slate-400 tabular-nums">
                共 {summary?.reports.total ?? 0} 份简报
              </span>
            )}
          </div>
          <div className="mt-3.5 h-1 rounded-full bg-[var(--bg-subtle)] overflow-hidden flex">
            {totalFindings > 0 && (
              <>
                <div
                  className="h-full bg-rose-600"
                  style={{
                    width: `${((summary?.findings.critical ?? 0) / totalFindings) * 100}%`,
                  }}
                />
                <div
                  className="h-full bg-orange-500"
                  style={{
                    width: `${((summary?.findings.high ?? 0) / totalFindings) * 100}%`,
                  }}
                />
                <div
                  className="h-full bg-amber-400"
                  style={{
                    width: `${((summary?.findings.medium ?? 0) / totalFindings) * 100}%`,
                  }}
                />
                <div
                  className="h-full bg-slate-400"
                  style={{
                    width: `${
                      (((summary?.findings.low ?? 0) + (summary?.findings.info ?? 0)) /
                        totalFindings) *
                      100
                    }%`,
                  }}
                />
              </>
            )}
          </div>
          <div className="mt-2 text-[11.5px] text-slate-500 dark:text-slate-400 flex items-center justify-between tabular-nums">
            <span>严重 {summary?.findings.critical ?? 0} · 高危 {summary?.findings.high ?? 0}</span>
            <span>总发现 {totalFindings}</span>
          </div>
        </button>

        {/* KPI 3: Live Mission Concurrency */}
        <button
          type="button"
          onClick={() => {
            setTasksDrawerOpen(true);
            void loadAllTasks();
          }}
          className="sg-card p-4 sm:p-5 text-left hover:border-[var(--border-strong)] transition-colors min-w-0"
        >
          <div className="flex items-center justify-between">
            <span className="sg-kicker">运行中任务</span>
            <Activity className="w-4 h-4 text-emerald-500" />
          </div>
          <div className="mt-3 flex items-baseline justify-between gap-2">
            <span className="text-[30px] font-semibold tracking-[-0.03em] leading-none tabular-nums text-slate-900 dark:text-[#F3F1EC]">
              {summary?.tasks.running ?? 0}
            </span>
            <span className="text-xs font-mono text-slate-400 tabular-nums">
              上限 {summary?.tasks.concurrency_limit ?? 5}
            </span>
          </div>
          <div className="mt-4 text-[11.5px] text-slate-500 dark:text-slate-400 flex items-center justify-between tabular-nums">
            <span>
              排队 {summary?.tasks.queued ?? 0} · 暂停 {summary?.tasks.paused ?? 0}
            </span>
            <span>完成 {summary?.tasks.completed ?? 0}</span>
          </div>
        </button>

        {/* KPI 4: Today Compute & KV Cache */}
        <div className="sg-card p-4 sm:p-5 min-w-0">
          <div className="flex items-center justify-between">
            <span className="sg-kicker">今日算力与缓存</span>
            <Cpu className="w-4 h-4 text-slate-400" />
          </div>
          <div className="mt-3 flex items-baseline justify-between gap-2">
            <span className="text-[30px] font-semibold tracking-[-0.03em] leading-none tabular-nums text-slate-900 dark:text-[#F3F1EC]">
              {formatNumber(summary?.tokens.today_tokens ?? 0)}
            </span>
            <span className="px-1.5 py-0.5 rounded bg-emerald-500/12 text-emerald-700 dark:text-emerald-300 text-[11px] font-mono font-medium tabular-nums">
              KV {(summary?.token_efficiency?.cache_hit_pct ?? 0).toFixed(1)}%
            </span>
          </div>
          <div className="mt-4 text-[11.5px] text-slate-500 dark:text-slate-400 flex items-center justify-between tabular-nums">
            <span>省流 {formatNumber(summary?.token_efficiency?.est_tokens_saved ?? 0)}</span>
            <span className="font-mono">
              入 {formatNumber(summary?.tokens.input_tokens ?? 0)}
            </span>
          </div>
        </div>
      </section>

      {/* Verification Funnel & In-Loop Radar Telemetry Strip */}
      <FunnelStrip
        funnel={summary?.funnel}
        radar={summary?.evolution?.radar}
        onOpenFindings={() => onNavigate("reports")}
        onOpenRadar={() => onNavigate("agents")}
      />

      {/* Row 2 (Above the Fold): High-Priority Targets (Left 7) + Active Tasks & Verified Loot (Right 5) */}
      <section className="grid grid-cols-1 xl:grid-cols-12 gap-5 items-start">
        <div className="xl:col-span-7 min-w-0">
          <HighPriorityAssetsPanel
            items={highPriorityAssets}
            loading={loadingHighPriority}
            limit={8}
            dispatchingAssetId={dispatchingAssetId}
            onDispatchAsset={(a) => void handleQuickDispatchAsset(a)}
            onOpenAllHighPriority={onJumpHighPriorityAssets}
          />
        </div>

        <div className="xl:col-span-5 space-y-5 min-w-0">
          {/* Active & Recent Missions */}
          <div className="sg-card overflow-hidden">
            <div className="px-4 sm:px-5 py-3.5 border-b border-[var(--border-hairline)] flex items-center justify-between gap-2">
              <div className="flex items-center gap-2">
                <h2 className="sg-section-title">实时与近期任务</h2>
                {(summary?.tasks.running ?? 0) > 0 && (
                  <span className="w-2 h-2 rounded-full bg-emerald-500 animate-pulse" />
                )}
              </div>
              <button
                type="button"
                onClick={() => {
                  setTasksDrawerOpen(true);
                  void loadAllTasks();
                }}
                className="sg-btn-ghost text-xs py-1 px-2"
              >
                全部 ({missionTasks.length})
              </button>
            </div>

            {prioritizedTasks.length === 0 ? (
              <div className="py-9 text-center text-xs text-slate-400">
                暂无任务，可从左侧高优资产一键发起排查
              </div>
            ) : (
              <div className="divide-y divide-[var(--border-hairline)]">
                {prioritizedTasks.slice(0, 5).map((t) => {
                  const badge = TASK_STATUS_BADGE[t.status] || TASK_STATUS_BADGE.stopped;
                  const fStat = summary?.tasks.findings_by_task?.[String(t.id)];
                  const isRunning = t.status === "running" || t.status === "settling";
                  const canResume = isTaskTerminalOrPaused(t.status);
                  return (
                    <div
                      key={t.id}
                      className="px-4 sm:px-5 py-3 flex items-center justify-between gap-3 hover:bg-[var(--bg-subtle)]/60 transition-colors min-w-0"
                    >
                      <button
                        type="button"
                        onClick={() => onJumpTask(t.id)}
                        className="min-w-0 flex-1 text-left space-y-1"
                      >
                        <div className="flex items-center gap-2 min-w-0">
                          <span
                            className={`px-1.5 py-0.5 rounded border text-[10px] font-medium shrink-0 ${badge.cls}`}
                          >
                            {badge.label}
                          </span>
                          <span className="text-[13px] font-medium text-slate-900 dark:text-[#F3F1EC] truncate">
                            #{t.id} {t.title}
                          </span>
                        </div>
                        <div className="flex items-center gap-2 text-[11px] font-mono text-slate-400 tabular-nums">
                          <span>第{t.round_no}轮</span>
                          <span>·</span>
                          <span>{t.max_workers}W</span>
                          {fStat && fStat.total > 0 && (
                            <>
                              <span>·</span>
                              <span className="text-rose-600 dark:text-rose-400 font-semibold">
                                {fStat.total} 发现
                                {fStat.high_crit > 0 ? ` (${fStat.high_crit} 高危)` : ""}
                              </span>
                            </>
                          )}
                          <span>·</span>
                          <span>{formatTimeAgo(t.last_active_at || t.updated_at)}</span>
                        </div>
                      </button>

                      <div className="flex items-center gap-1 shrink-0">
                        {isRunning && (
                          <button
                            type="button"
                            onClick={() => void handleTaskAction(t.id, "pause")}
                            className="p-1.5 rounded-md border border-[var(--border-hairline)] text-amber-600 dark:text-amber-400 hover:bg-[var(--bg-subtle)]"
                            title="暂停任务"
                          >
                            <Pause className="w-3.5 h-3.5" />
                          </button>
                        )}
                        {canResume && (
                          <button
                            type="button"
                            onClick={() => void handleContinueTask(t.id)}
                            className="p-1.5 rounded-md border border-[var(--border-hairline)] text-emerald-600 dark:text-emerald-400 hover:bg-[var(--bg-subtle)]"
                            title="唤醒续跑"
                          >
                            <Play className="w-3.5 h-3.5" />
                          </button>
                        )}
                        <button
                          type="button"
                          onClick={() => onJumpTask(t.id)}
                          className="p-1.5 rounded-md border border-[var(--border-hairline)] text-slate-500 hover:text-slate-900 dark:hover:text-slate-100 hover:bg-[var(--bg-subtle)]"
                          title="进入指挥中心"
                        >
                          <ArrowRight className="w-3.5 h-3.5" />
                        </button>
                      </div>
                    </div>
                  );
                })}
              </div>
            )}
          </div>

          {/* Latest Verified Briefings */}
          <div className="sg-card overflow-hidden">
            <div className="px-4 sm:px-5 py-3.5 border-b border-[var(--border-hairline)] flex items-center justify-between gap-2">
              <h2 className="sg-section-title">最新战果简报</h2>
              <button
                type="button"
                onClick={() => onNavigate("reports")}
                className="sg-btn-ghost text-xs py-1 px-2"
              >
                全部战果
              </button>
            </div>

            {(summary?.reports.recent ?? []).length === 0 ? (
              <div className="py-7 text-center text-xs text-slate-400">
                暂无已生成简报
              </div>
            ) : (
              <div className="divide-y divide-[var(--border-hairline)]">
                {(summary?.reports.recent ?? []).slice(0, 4).map((rpt) => {
                  const risk = RISK_BADGE[rpt.risk_level] || RISK_BADGE.info;
                  const lootCount = rpt.loot_items?.length ?? 0;
                  return (
                    <button
                      key={rpt.id}
                      type="button"
                      onClick={() => onNavigate("reports")}
                      className="w-full px-4 sm:px-5 py-3 text-left hover:bg-[var(--bg-subtle)]/60 transition-colors flex items-center justify-between gap-3"
                    >
                      <div className="min-w-0 flex-1">
                        <div className="flex items-center gap-2 min-w-0">
                          <span
                            className={`px-1.5 py-0.5 rounded border text-[10px] font-medium shrink-0 ${risk.cls}`}
                          >
                            {risk.label}
                          </span>
                          <span className="text-[13px] font-medium text-slate-900 dark:text-[#F3F1EC] truncate">
                            {rpt.title}
                          </span>
                        </div>
                        <div className="mt-0.5 text-[11px] text-slate-400 tabular-nums">
                          {lootCount > 0
                            ? `${lootCount} 条可验证战利品`
                            : `${rpt.finding_count} 条关联发现`}{" "}
                          · {formatTimeAgo(rpt.created_at)}
                        </div>
                      </div>
                      <ArrowRight className="w-3.5 h-3.5 text-slate-400 shrink-0" />
                    </button>
                  );
                })}
              </div>
            )}
          </div>
        </div>
      </section>

      {/* Row 3: Attack Surface Matrix (Clean Table Rows) + 14-Day Compute Chart & Runtime */}
      <section className="grid grid-cols-1 xl:grid-cols-12 gap-5 items-start">
        {/* Attack Surface Distribution (No nested card-in-card soup) */}
        <div className="xl:col-span-6 sg-card overflow-hidden min-w-0">
          <div className="px-4 sm:px-5 py-3.5 border-b border-[var(--border-hairline)] flex items-center justify-between gap-2">
            <div>
              <h2 className="sg-section-title">8 大攻击面资产分布</h2>
              <p className="text-[11px] text-slate-400 mt-0.5">
                按暴露面优先级排序，点击任意行直达资产筛选
              </p>
            </div>
            <button
              type="button"
              onClick={() => onNavigate("assets")}
              className="sg-btn-ghost text-xs py-1 px-2"
            >
              资产测绘
            </button>
          </div>

          <div className="divide-y divide-[var(--border-hairline)]">
            {taxonomySorted.map((cat) => {
              const t = Math.max(1, cat.total);
              const doneW = (cat.done / t) * 100;
              const procW = (cat.processing / t) * 100;
              const tierTag = P0_CATEGORIES.has(cat.category)
                ? { text: "P0", cls: "text-rose-600 dark:text-rose-400 bg-rose-500/10" }
                : P1_CATEGORIES.has(cat.category)
                ? { text: "P1", cls: "text-orange-600 dark:text-orange-400 bg-orange-500/10" }
                : { text: "P2", cls: "text-slate-500 dark:text-slate-400 bg-slate-500/10" };
              return (
                <button
                  key={cat.category}
                  type="button"
                  onClick={() => onJumpCategory(cat.category)}
                  className="w-full px-4 sm:px-5 py-2.5 text-left hover:bg-[var(--bg-subtle)]/70 transition-colors flex items-center gap-3 min-w-0"
                >
                  <span
                    className={`w-7 text-center py-0.5 rounded font-mono text-[10px] font-semibold shrink-0 ${tierTag.cls}`}
                  >
                    {tierTag.text}
                  </span>
                  <div className="min-w-0 flex-1">
                    <div className="flex items-center justify-between gap-2 text-xs">
                      <span className="font-medium text-slate-800 dark:text-slate-100 truncate">
                        {cat.label}
                      </span>
                      <div className="flex items-center gap-2 font-mono tabular-nums shrink-0">
                        {cat.unprocessed > 0 && (
                          <span className="text-[11px] text-amber-600 dark:text-amber-400">
                            待 {formatNumber(cat.unprocessed)}
                          </span>
                        )}
                        <span className="font-semibold text-slate-900 dark:text-[#F3F1EC] w-11 text-right">
                          {formatNumber(cat.total)}
                        </span>
                      </div>
                    </div>
                    <div className="mt-1.5 h-1 rounded-full bg-[var(--bg-subtle)] overflow-hidden flex">
                      <div
                        className="h-full bg-[#141413] dark:bg-[#F3F1EC]"
                        style={{ width: `${doneW}%` }}
                      />
                      <div
                        className="h-full bg-amber-500"
                        style={{ width: `${procW}%` }}
                      />
                    </div>
                  </div>
                </button>
              );
            })}
          </div>
        </div>

        {/* 14-Day Token Chart + Compact Efficiency & Sandbox Footer */}
        <div className="xl:col-span-6 space-y-5 min-w-0">
          <div className="sg-card p-4 sm:p-5 space-y-4">
            <div className="flex items-center justify-between gap-2">
              <h2 className="sg-section-title">近 14 日算力趋势与 6 层省流</h2>
              {modelStats.length > 0 && (
                <span className="text-[11px] font-mono text-slate-400 truncate max-w-[200px]">
                  主力：{modelStats[0].model}
                </span>
              )}
            </div>

            <TokenChart data={dailyTokens} />

            {/* Clean Divider Metrics Strip (no 6 nested boxes!) */}
            <div className="pt-3 border-t border-[var(--border-hairline)] grid grid-cols-2 sm:grid-cols-4 gap-3 text-xs">
              <div>
                <div className="text-[11px] text-slate-400">Planner 跳过</div>
                <div className="font-mono font-semibold text-slate-900 dark:text-[#F3F1EC] tabular-nums mt-0.5">
                  {summary?.token_efficiency?.planner_skips ?? 0}
                </div>
              </div>
              <div>
                <div className="text-[11px] text-slate-400">工具去重命中</div>
                <div className="font-mono font-semibold text-slate-900 dark:text-[#F3F1EC] tabular-nums mt-0.5">
                  {summary?.token_efficiency?.tool_dedup_hits ?? 0}
                </div>
              </div>
              <div>
                <div className="text-[11px] text-slate-400">意图去重</div>
                <div className="font-mono font-semibold text-slate-900 dark:text-[#F3F1EC] tabular-nums mt-0.5">
                  {summary?.token_efficiency?.intent_dedups ?? 0}
                </div>
              </div>
              <div>
                <div className="text-[11px] text-slate-400">折叠 / 蒸馏</div>
                <div className="font-mono font-semibold text-slate-900 dark:text-[#F3F1EC] tabular-nums mt-0.5">
                  {summary?.token_efficiency?.context_folds ?? 0} /{" "}
                  {formatNumber(summary?.token_efficiency?.chars_distilled ?? 0)}
                </div>
              </div>
            </div>
          </div>

          {/* Runtime Sandbox & Top Tools (Slim Technical Footer) */}
          <div className="sg-card px-4 sm:px-5 py-3.5 space-y-3">
            <div className="flex items-center justify-between gap-2">
              <div className="flex items-center gap-2">
                <Terminal className="w-3.5 h-3.5 text-slate-400" />
                <span className="sg-section-title">运行沙箱与工具遥测</span>
              </div>
              <div className="flex items-center gap-3 text-[11px] font-mono text-slate-500 dark:text-slate-400 tabular-nums">
                <span>{summary?.sandbox.mode || "cgroup-v2"}</span>
                <span>·</span>
                <span>活跃进程 {summary?.sandbox.active_commands ?? 0}</span>
                <span>·</span>
                <span>
                  回收 {summary?.sandbox.total_reaped ?? 0}/{summary?.sandbox.total_spawned ?? 0}
                </span>
                {(summary?.evolution.pending_count ?? 0) > 0 && (
                  <button
                    type="button"
                    onClick={() => onNavigate("agents")}
                    className="inline-flex items-center gap-1 text-amber-600 dark:text-amber-400 hover:underline font-sans font-medium"
                  >
                    <Sparkles className="w-3 h-3" />
                    <span>{summary?.evolution.pending_count} 进化</span>
                  </button>
                )}
              </div>
            </div>

            {toolStats.length > 0 && (
              <div className="flex flex-wrap gap-1.5 pt-1">
                {toolStats.slice(0, 8).map((ts) => {
                  const errRate =
                    ts.total_calls > 0
                      ? Math.round((ts.error_calls / ts.total_calls) * 100)
                      : 0;
                  return (
                    <span
                      key={ts.tool}
                      className="inline-flex items-center gap-1.5 px-2 py-0.5 rounded-md bg-[var(--bg-subtle)] text-[11px] font-mono text-slate-700 dark:text-slate-300 tabular-nums"
                    >
                      <span>{ts.tool}</span>
                      <span className="text-slate-400">{ts.total_calls}</span>
                      {errRate > 0 && (
                        <span className="text-rose-500 text-[10px]">{errRate}%err</span>
                      )}
                    </span>
                  );
                })}
              </div>
            )}
          </div>
        </div>
      </section>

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
          onJumpTask(task.id);
        }}
        notify={notify}
      />

      <AllTasksDrawer
        open={tasksDrawerOpen}
        onClose={() => setTasksDrawerOpen(false)}
        tasks={allTasks}
        loadingTasks={loadingTasks}
        concurrencyLimit={summary?.tasks.concurrency_limit ?? 3}
        defaultWorkers={summary?.tasks.default_workers ?? 3}
        onRefreshTasks={loadAllTasks}
        onSelectTask={(tid) => onJumpTask(tid)}
        onTaskAction={handleTaskAction}
        onContinueTask={handleContinueTask}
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
