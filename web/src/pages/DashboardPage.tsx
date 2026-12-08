import { useCallback, useEffect, useMemo, useState } from "react";
import {
  Activity,
  ArrowRight,
  Cpu,
  Database,
  FileText,
  Layers,
  Pause,
  Play,
  Plus,
  ShieldAlert,
  Sparkles,
  Terminal,
} from "lucide-react";
import { AllTasksDrawer, CollectionItem, DispatchTaskModal } from "../components/TaskControlModals";
import { api } from "../lib/api";
import {
  formatNumber,
  formatTimeAgo,
  isTaskTerminalOrPaused,
  RISK_BADGE,
  TASK_STATUS_BADGE,
} from "../lib/format";
import {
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

export function DashboardPage({
  summary,
  refreshSignal,
  onRefresh,
  onNavigate,
  onJumpCategory,
  onJumpTask,
  notify,
}: {
  summary: DashboardSummary | null;
  refreshSignal: number;
  onRefresh: () => void;
  onNavigate: (p: PageId) => void;
  onJumpCategory: (cat: string) => void;
  onJumpTask: (tid: number) => void;
  notify: (kind: "success" | "error" | "info", msg: string) => void;
}) {
  const [dailyTokens, setDailyTokens] = useState<DailyTokenStat[]>([]);
  const [modelStats, setModelStats] = useState<ModelTokenStat[]>([]);
  const [toolStats, setToolStats] = useState<ToolStatRow[]>([]);
  const [allTasks, setAllTasks] = useState<Task[]>([]);
  const [collections, setCollections] = useState<CollectionItem[]>([]);
  const [loadingTasks, setLoadingTasks] = useState(false);

  const [selectedDayIdx, setSelectedDayIdx] = useState<number | null>(null);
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
          if (!(t.id in next)) {
            next[t.id] = String(t.max_workers);
          }
        }
        return next;
      });
    } catch {
      // ignore transient errors; fallback to summary.tasks.recent
    } finally {
      setLoadingTasks(false);
    }
  }, []);

  const loadAnalytics = useCallback(async () => {
    const [dailyRes, modelRes, toolRes, colRes] = await Promise.allSettled([
      api.get<{ items: DailyTokenStat[] }>("/tokens/daily?days=14"),
      api.get<{ items: ModelTokenStat[] }>("/tokens/by-model"),
      api.get<{ items: ToolStatRow[] }>("/commands/stats"),
      api.get<{ items: CollectionItem[] }>("/collections"),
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
  }, []);

  useEffect(() => {
    void loadAnalytics();
    void loadAllTasks();
  }, [refreshSignal, loadAnalytics, loadAllTasks]);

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

  const totalAssets = summary?.assets.total ?? 0;
  const doneAssets = summary?.assets.by_triage?.done ?? 0;
  const processingAssets = summary?.assets.by_triage?.processing ?? 0;
  const unprocessedAssets = summary?.assets.by_triage?.unprocessed ?? 0;
  const donePct = totalAssets > 0 ? Math.round((doneAssets / totalAssets) * 100) : 0;
  const processingPct = totalAssets > 0 ? Math.round((processingAssets / totalAssets) * 100) : 0;

  const totalFindings = summary?.findings.total ?? 0;
  const highCritCount = (summary?.findings.critical ?? 0) + (summary?.findings.high ?? 0);

  const maxDailyTotal = useMemo(() => {
    let m = 1;
    for (const d of dailyTokens) {
      const tot = (d.cache_read_tokens || 0) + (d.input_tokens || 0) + (d.output_tokens || 0);
      if (tot > m) m = tot;
    }
    return m;
  }, [dailyTokens]);

  const activeDayStat =
    selectedDayIdx !== null && dailyTokens[selectedDayIdx]
      ? dailyTokens[selectedDayIdx]
      : dailyTokens[dailyTokens.length - 1] ?? null;

  return (
    <div className="space-y-5 min-w-0">
      {/* 1. Top Header Row */}
      <div className="flex flex-wrap items-center justify-between gap-3">
        <div className="min-w-0">
          <h1 className="text-lg sm:text-xl font-bold tracking-tight text-slate-900 dark:text-[#F8F5EE]">
            安全态势数据大屏
          </h1>
          <p className="text-xs text-slate-500 dark:text-slate-400 mt-0.5">
            资产处置分布、算力与 KV 缓存效率、自主任务进度与最新战利品简报总览
          </p>
        </div>

        <div className="flex flex-wrap items-center gap-2 shrink-0">
          <button
            type="button"
            onClick={() => setDispatchOpen(true)}
            className="sg-btn-primary text-xs py-1.5 px-3"
          >
            <Plus className="w-3.5 h-3.5" />
            <span>新建任务</span>
          </button>
          <button
            type="button"
            onClick={() => onNavigate("command")}
            className="sg-btn-secondary text-xs py-1.5 px-3"
          >
            <span>进入指挥中心</span>
            <ArrowRight className="w-3.5 h-3.5" />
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
            <span>全部任务 ({missionTasks.length})</span>
          </button>
        </div>
      </div>

      {summary && !summary.llm_configured && (
        <div className="rounded-xl border border-amber-300 dark:border-amber-500/40 bg-amber-50 dark:bg-amber-500/10 px-4 py-3 flex flex-wrap items-center justify-between gap-3 text-sm">
          <div className="flex items-center gap-2 text-amber-800 dark:text-amber-200">
            <ShieldAlert className="w-4 h-4 shrink-0" />
            <span>尚未激活大模型 (LLM) 配置，Agent 调度、复测与简报生成需要先完成系统设置。</span>
          </div>
          <button
            type="button"
            onClick={() => onNavigate("settings")}
            className="sg-btn-primary text-xs py-1.5"
          >
            前往系统设置
          </button>
        </div>
      )}

      {/* 2. 4 Hero KPI Cards */}
      <section className="grid grid-cols-1 sm:grid-cols-2 xl:grid-cols-4 gap-3.5">
        {/* Card 1: Assets */}
        <button
          type="button"
          onClick={() => onNavigate("assets")}
          className="sg-card p-4 text-left hover:border-slate-400 dark:hover:border-slate-600 transition-colors min-w-0"
        >
          <div className="flex items-center justify-between text-xs text-slate-500 dark:text-slate-400">
            <span>资产处置总盘</span>
            <Database className="w-4 h-4 text-slate-700 dark:text-slate-200" />
          </div>
          <div className="mt-2 flex items-baseline justify-between gap-2">
            <span className="text-2xl font-bold tabular-nums text-slate-900 dark:text-[#F8F5EE]">
              {formatNumber(totalAssets)}
            </span>
            <span className="text-xs font-semibold text-emerald-600 dark:text-emerald-400 tabular-nums">
              已处置 {donePct}%
            </span>
          </div>
          <div className="mt-2.5 h-1.5 rounded-full bg-[#EEEAE0] dark:bg-[#24221F] overflow-hidden flex">
            <div className="h-full bg-[#1A1917] dark:bg-[#F3EFE6]" style={{ width: `${donePct}%` }} />
            <div className="h-full bg-amber-500" style={{ width: `${processingPct}%` }} />
          </div>
          <div className="mt-2 text-[11px] text-slate-500 dark:text-slate-400 flex items-center justify-between tabular-nums">
            <span>待处理 {formatNumber(unprocessedAssets)}</span>
            <span>处理中 {formatNumber(processingAssets)}</span>
          </div>
        </button>

        {/* Card 2: Tasks */}
        <button
          type="button"
          onClick={() => {
            setTasksDrawerOpen(true);
            void loadAllTasks();
          }}
          className="sg-card p-4 text-left hover:border-slate-400 dark:hover:border-slate-600 transition-colors min-w-0"
        >
          <div className="flex items-center justify-between text-xs text-slate-500 dark:text-slate-400">
            <span>任务调度态势</span>
            <Activity className="w-4 h-4 text-emerald-500" />
          </div>
          <div className="mt-2 flex items-baseline justify-between gap-2">
            <span className="text-2xl font-bold tabular-nums text-slate-900 dark:text-[#F8F5EE]">
              {summary?.tasks.running ?? 0}
              <span className="text-xs font-normal text-slate-400 ml-1">运行中</span>
            </span>
            <span className="text-xs text-slate-500 dark:text-slate-400 tabular-nums">
              总 {summary?.tasks.total ?? 0} 个
            </span>
          </div>
          <div className="mt-2.5 text-[11px] text-slate-500 dark:text-slate-400 tabular-nums truncate">
            排队 {summary?.tasks.queued ?? 0} · 暂停 {summary?.tasks.paused ?? 0} · 完成{" "}
            {summary?.tasks.completed ?? 0}
          </div>
          <div className="mt-1.5 text-[11px] text-slate-500 dark:text-slate-400 flex items-center justify-between tabular-nums">
            <span>并发上限 {summary?.tasks.concurrency_limit ?? 5}</span>
            <span className="font-mono">
              脚本复用 {summary?.scripts.total_uses ?? 0} 次
            </span>
          </div>
        </button>

        {/* Card 3: Findings & Briefings */}
        <button
          type="button"
          onClick={() => onNavigate("reports")}
          className="sg-card p-4 text-left hover:border-rose-500/40 transition-colors min-w-0"
        >
          <div className="flex items-center justify-between text-xs text-slate-500 dark:text-slate-400">
            <span>战利品与高危漏洞</span>
            <FileText className="w-4 h-4 text-rose-500" />
          </div>
          <div className="mt-2 flex items-baseline justify-between gap-2">
            <span className="text-2xl font-bold tabular-nums text-slate-900 dark:text-[#F8F5EE]">
              {highCritCount}
              <span className="text-xs font-normal text-slate-400 ml-1">高危+严重</span>
            </span>
            {(summary?.reports.unread ?? 0) > 0 && (
              <span className="px-1.5 py-0.5 rounded-full text-[10.5px] font-semibold bg-rose-500/15 text-rose-700 dark:text-rose-300 tabular-nums">
                {summary?.reports.unread} 未读简报
              </span>
            )}
          </div>
          <div className="mt-2.5 h-1.5 rounded-full bg-[#EEEAE0] dark:bg-[#24221F] overflow-hidden flex">
            {totalFindings > 0 && (
              <>
                <div
                  className="h-full bg-rose-600"
                  style={{ width: `${((summary?.findings.critical ?? 0) / totalFindings) * 100}%` }}
                />
                <div
                  className="h-full bg-orange-500"
                  style={{ width: `${((summary?.findings.high ?? 0) / totalFindings) * 100}%` }}
                />
                <div
                  className="h-full bg-amber-400"
                  style={{ width: `${((summary?.findings.medium ?? 0) / totalFindings) * 100}%` }}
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
          <div className="mt-2 text-[11px] text-slate-500 dark:text-slate-400 flex items-center justify-between tabular-nums">
            <span>总漏洞 {totalFindings}</span>
            <span>简报 {summary?.reports.total ?? 0} 份</span>
          </div>
        </button>

        {/* Card 4: Today Compute & KV Efficiency */}
        <div className="sg-card p-4 min-w-0">
          <div className="flex items-center justify-between text-xs text-slate-500 dark:text-slate-400">
            <span>今日算力与 KV 效率</span>
            <Cpu className="w-4 h-4 text-slate-700 dark:text-slate-200" />
          </div>
          <div className="mt-2 flex items-baseline justify-between gap-2">
            <span className="text-2xl font-bold tabular-nums text-slate-900 dark:text-[#F8F5EE]">
              {formatNumber(summary?.tokens.today_tokens ?? 0)}
            </span>
            <span className="px-1.5 py-0.5 rounded bg-emerald-500/15 text-emerald-700 dark:text-emerald-300 text-[11px] font-mono shrink-0">
              KV {(summary?.token_efficiency?.cache_hit_pct ?? 0).toFixed(1)}%
            </span>
          </div>
          <div className="mt-2.5 text-[11px] text-slate-500 dark:text-slate-400 flex items-center justify-between gap-2 tabular-nums">
            <span>估算节省 {formatNumber(summary?.token_efficiency?.est_tokens_saved ?? 0)}</span>
            <span className="font-mono shrink-0">{summary?.sandbox.mode || "cgroup-v2"}</span>
          </div>
          <div className="mt-1.5 text-[11px] text-slate-400 flex items-center justify-between tabular-nums">
            <span>累计输入 {formatNumber(summary?.tokens.input_tokens ?? 0)}</span>
            <span>输出 {formatNumber(summary?.tokens.output_tokens ?? 0)}</span>
          </div>
        </div>
      </section>

      {/* 3. Primary Analytics Row: 8-Category Matrix + 14-Day Token & Efficiency */}
      <section className="grid grid-cols-1 xl:grid-cols-12 gap-4 items-start">
        {/* Left: 8-Category Asset Matrix */}
        <div className="xl:col-span-7 sg-card p-4 space-y-3 min-w-0">
          <div className="flex items-center justify-between gap-2">
            <div className="flex items-center gap-2 min-w-0">
              <Layers className="w-4 h-4 text-slate-700 dark:text-slate-200 shrink-0" />
              <h2 className="text-sm font-semibold text-slate-900 dark:text-[#F8F5EE] truncate">
                8 大专业资产分类矩阵
              </h2>
            </div>
            <span className="text-[11px] text-slate-400 shrink-0">点击卡片直达对应分类</span>
          </div>

          <div className="grid grid-cols-1 sm:grid-cols-2 gap-2.5">
            {(summary?.assets.taxonomy ?? []).map((cat) => {
              const t = Math.max(1, cat.total);
              const doneW = (cat.done / t) * 100;
              const procW = (cat.processing / t) * 100;
              const unprocW = (cat.unprocessed / t) * 100;
              return (
                <button
                  key={cat.category}
                  type="button"
                  onClick={() => onJumpCategory(cat.category)}
                  className="p-3 rounded-xl border border-slate-200 dark:border-slate-800 bg-[#FAF8F4] dark:bg-[#151412] hover:border-slate-400 dark:hover:border-slate-600 text-left transition-colors space-y-2 min-w-0"
                >
                  <div className="flex items-center justify-between gap-2">
                    <span className="text-xs font-semibold text-slate-900 dark:text-slate-100 truncate">
                      {cat.label}
                    </span>
                    <div className="flex items-center gap-1.5 shrink-0">
                      <span className="text-sm font-bold tabular-nums text-slate-900 dark:text-[#F8F5EE]">
                        {formatNumber(cat.total)}
                      </span>
                      {cat.unprocessed > 0 && (
                        <span className="px-1.5 py-0.5 rounded bg-amber-500/15 text-amber-700 dark:text-amber-300 text-[10px] font-medium tabular-nums">
                          待 {cat.unprocessed}
                        </span>
                      )}
                    </div>
                  </div>
                  <div className="h-1.5 rounded-full bg-[#E3DDD1] dark:bg-[#24221F] overflow-hidden flex">
                    <div
                      className="h-full bg-[#1A1917] dark:bg-[#F3EFE6]"
                      style={{ width: `${doneW}%` }}
                    />
                    <div className="h-full bg-amber-500" style={{ width: `${procW}%` }} />
                    <div className="h-full bg-stone-400/70" style={{ width: `${unprocW}%` }} />
                  </div>
                  <div className="flex items-center justify-between text-[10.5px] text-slate-500 dark:text-slate-400 tabular-nums">
                    <span>已处理 {cat.done}</span>
                    <span>处理中 {cat.processing}</span>
                    <span>忽略 {cat.ignored}</span>
                  </div>
                </button>
              );
            })}
          </div>
        </div>

        {/* Right: 14-Day Token Trend SVG + 6-Layer Efficiency */}
        <div className="xl:col-span-5 sg-card p-4 space-y-3.5 min-w-0">
          <div className="flex items-center justify-between gap-2">
            <h2 className="text-sm font-semibold text-slate-900 dark:text-[#F8F5EE]">
              近 14 日 Token 消耗与 6 层省流
            </h2>
            {activeDayStat && (
              <span className="text-[11px] font-mono text-slate-500 dark:text-slate-400 tabular-nums">
                {activeDayStat.day || "—"} · {activeDayStat.calls} 次
              </span>
            )}
          </div>

          {dailyTokens.length === 0 ? (
            <div className="h-36 rounded-xl border border-dashed border-slate-200 dark:border-slate-800 flex items-center justify-center text-xs text-slate-400">
              暂无最近 14 日 LLM 调用记录
            </div>
          ) : (
            <div className="space-y-2">
              <div className="rounded-xl border border-slate-200 dark:border-slate-800 bg-[#FAF8F4] dark:bg-[#151412] p-3">
                <svg
                  viewBox="0 0 280 100"
                  className="w-full h-28 overflow-visible"
                  role="img"
                  aria-label="近 14 日 Token 趋势柱状图"
                >
                  {dailyTokens.map((d, idx) => {
                    const slotW = 280 / Math.max(1, dailyTokens.length);
                    const barW = Math.max(6, Math.min(14, slotW - 4));
                    const x = idx * slotW + (slotW - barW) / 2;
                    const cacheH = ((d.cache_read_tokens || 0) / maxDailyTotal) * 86;
                    const inputH = ((d.input_tokens || 0) / maxDailyTotal) * 86;
                    const outputH = ((d.output_tokens || 0) / maxDailyTotal) * 86;
                    const yOut = 92 - outputH;
                    const yIn = yOut - inputH;
                    const yCache = yIn - cacheH;
                    return (
                      <g
                        key={d.day || idx}
                        className="cursor-pointer"
                        onMouseEnter={() => setSelectedDayIdx(idx)}
                        onClick={() => setSelectedDayIdx(idx)}
                      >
                        <rect
                          x={x - 2}
                          y={0}
                          width={barW + 4}
                          height={96}
                          fill="transparent"
                        />
                        {cacheH > 0 && (
                          <rect
                            x={x}
                            y={yCache}
                            width={barW}
                            height={Math.max(1.5, cacheH)}
                            rx={1.5}
                            fill="#10b981"
                          />
                        )}
                        {inputH > 0 && (
                          <rect
                            x={x}
                            y={yIn}
                            width={barW}
                            height={Math.max(1.5, inputH)}
                            rx={1.5}
                            fill="#696359"
                          />
                        )}
                        {outputH > 0 && (
                          <rect
                            x={x}
                            y={yOut}
                            width={barW}
                            height={Math.max(1.5, outputH)}
                            rx={1.5}
                            fill="#d97706"
                          />
                        )}
                      </g>
                    );
                  })}
                </svg>

                <div className="mt-2 pt-2 border-t border-slate-200/80 dark:border-slate-800 flex flex-wrap items-center justify-between gap-2 text-[10.5px] text-slate-500 dark:text-slate-400">
                  <div className="flex items-center gap-3">
                    <span className="inline-flex items-center gap-1">
                      <span className="w-2 h-2 rounded-sm bg-emerald-500" />
                      <span>KV 缓存</span>
                    </span>
                    <span className="inline-flex items-center gap-1">
                      <span className="w-2 h-2 rounded-sm bg-[#696359]" />
                      <span>输入</span>
                    </span>
                    <span className="inline-flex items-center gap-1">
                      <span className="w-2 h-2 rounded-sm bg-amber-600" />
                      <span>输出</span>
                    </span>
                  </div>
                  {activeDayStat && (
                    <span className="font-mono tabular-nums">
                      入 {formatNumber(activeDayStat.input_tokens)} / 出{" "}
                      {formatNumber(activeDayStat.output_tokens)} / 缓存{" "}
                      {formatNumber(activeDayStat.cache_read_tokens)}
                    </span>
                  )}
                </div>
              </div>

              {modelStats.length > 0 && (
                <div className="flex flex-wrap gap-1.5">
                  {modelStats.slice(0, 4).map((m) => (
                    <span
                      key={m.model}
                      className="px-2 py-0.5 rounded-md border border-slate-200 dark:border-slate-800 bg-[#FAF8F4] dark:bg-[#151412] text-[10.5px] font-mono text-slate-600 dark:text-slate-300 tabular-nums"
                    >
                      {m.model}: {formatNumber(m.input_tokens + m.output_tokens)}
                    </span>
                  ))}
                </div>
              )}
            </div>
          )}

          {/* 3x2 Efficiency Grid */}
          <div className="grid grid-cols-3 gap-2">
            {[
              {
                label: "KV 命中率",
                val: `${(summary?.token_efficiency?.cache_hit_pct ?? 0).toFixed(1)}%`,
              },
              {
                label: "估算节省",
                val: formatNumber(summary?.token_efficiency?.est_tokens_saved ?? 0),
              },
              {
                label: "Planner 跳过",
                val: String(summary?.token_efficiency?.planner_skips ?? 0),
              },
              {
                label: "工具去重",
                val: String(summary?.token_efficiency?.tool_dedup_hits ?? 0),
              },
              {
                label: "意图去重",
                val: String(summary?.token_efficiency?.intent_dedups ?? 0),
              },
              {
                label: "折叠 / 蒸馏",
                val: `${summary?.token_efficiency?.context_folds ?? 0} / ${formatNumber(
                  summary?.token_efficiency?.chars_distilled ?? 0
                )}`,
              },
            ].map((eff) => (
              <div
                key={eff.label}
                className="p-2 rounded-lg border border-slate-200 dark:border-slate-800 bg-[#FAF8F4] dark:bg-[#151412] min-w-0"
              >
                <div className="text-[10px] text-slate-400 truncate">{eff.label}</div>
                <div className="text-xs font-semibold font-mono text-slate-900 dark:text-slate-100 tabular-nums mt-0.5 truncate">
                  {eff.val}
                </div>
              </div>
            ))}
          </div>
        </div>
      </section>

      {/* 4. Operational Row: Recent Tasks + Recent Reports & Runtime Base */}
      <section className="grid grid-cols-1 xl:grid-cols-12 gap-4 items-start">
        {/* Left: Active & Recent Tasks */}
        <div className="xl:col-span-7 sg-card p-4 space-y-3 min-w-0">
          <div className="flex items-center justify-between gap-2">
            <h2 className="text-sm font-semibold text-slate-900 dark:text-[#F8F5EE]">
              活跃与近期任务态势
            </h2>
            <button
              type="button"
              onClick={() => {
                setTasksDrawerOpen(true);
                void loadAllTasks();
              }}
              className="text-xs text-slate-500 hover:text-slate-900 dark:text-slate-400 dark:hover:text-slate-100 hover:underline"
            >
              管理全部 ({missionTasks.length})
            </button>
          </div>

          {missionTasks.length === 0 ? (
            <div className="py-10 text-center text-xs text-slate-400 rounded-xl border border-dashed border-slate-200 dark:border-slate-800">
              暂无任务记录，点击右上角「新建任务」即可启动探索
            </div>
          ) : (
            <div className="divide-y divide-slate-200/80 dark:divide-slate-800/80 rounded-xl border border-slate-200 dark:border-slate-800 bg-[#FAF8F4] dark:bg-[#151412]">
              {missionTasks.slice(0, 8).map((t) => {
                const badge = TASK_STATUS_BADGE[t.status] || TASK_STATUS_BADGE.stopped;
                const fStat = summary?.tasks.findings_by_task?.[String(t.id)];
                const isRunning = t.status === "running" || t.status === "settling";
                const canResume = isTaskTerminalOrPaused(t.status);
                return (
                  <div
                    key={t.id}
                    className="p-3 flex flex-wrap items-center justify-between gap-2.5 text-xs min-w-0"
                  >
                    <div className="min-w-0 flex-1 space-y-1">
                      <div className="flex items-center gap-2 flex-wrap">
                        <span className={`px-1.5 py-0.5 rounded border text-[10px] ${badge.cls}`}>
                          {badge.label}
                        </span>
                        <span className="font-semibold text-slate-900 dark:text-slate-100 truncate">
                          #{t.id} {t.title}
                        </span>
                        {fStat && fStat.total > 0 && (
                          <span className="px-1.5 py-0.5 rounded bg-rose-500/12 text-rose-700 dark:text-rose-300 font-mono text-[10px] tabular-nums">
                            {fStat.total} 发现
                            {fStat.high_crit > 0 ? ` · ${fStat.high_crit} 高危` : ""}
                          </span>
                        )}
                      </div>
                      <div className="text-[11px] text-slate-500 dark:text-slate-400 font-mono tabular-nums truncate">
                        @{t.agent_key} · 第 {t.round_no} 轮 · {t.max_workers}W ·{" "}
                        {formatTimeAgo(t.updated_at)}
                      </div>
                    </div>

                    <div className="flex items-center gap-1.5 shrink-0">
                      {isRunning && (
                        <button
                          type="button"
                          onClick={() => void handleTaskAction(t.id, "pause")}
                          className="sg-btn-secondary text-[11px] py-1 px-2 text-amber-700 dark:text-amber-300"
                        >
                          <Pause className="w-3 h-3" />
                          <span>暂停</span>
                        </button>
                      )}
                      {canResume && (
                        <button
                          type="button"
                          onClick={() => void handleContinueTask(t.id)}
                          className="sg-btn-secondary text-[11px] py-1 px-2 text-emerald-700 dark:text-emerald-300"
                        >
                          <Play className="w-3 h-3" />
                          <span>续跑</span>
                        </button>
                      )}
                      <button
                        type="button"
                        onClick={() => onJumpTask(t.id)}
                        className="sg-btn-primary text-[11px] py-1 px-2.5"
                      >
                        <span>进入指挥</span>
                        <ArrowRight className="w-3 h-3" />
                      </button>
                    </div>
                  </div>
                );
              })}
            </div>
          )}
        </div>

        {/* Right: Recent Reports + Runtime Sandbox & Top Tools */}
        <div className="xl:col-span-5 space-y-4 min-w-0">
          {/* Recent Plaintext Reports */}
          <div className="sg-card p-4 space-y-3">
            <div className="flex items-center justify-between gap-2">
              <h2 className="text-sm font-semibold text-slate-900 dark:text-[#F8F5EE]">
                最新明文战利品简报
              </h2>
              <button
                type="button"
                onClick={() => onNavigate("reports")}
                className="text-xs text-slate-500 hover:text-slate-900 dark:text-slate-400 dark:hover:text-slate-100 hover:underline"
              >
                全部简报
              </button>
            </div>

            {(summary?.reports.recent ?? []).length === 0 ? (
              <div className="py-6 text-center text-xs text-slate-400 rounded-xl border border-dashed border-slate-200 dark:border-slate-800">
                暂无已生成简报
              </div>
            ) : (
              <div className="space-y-2">
                {(summary?.reports.recent ?? []).slice(0, 4).map((rpt) => {
                  const risk = RISK_BADGE[rpt.risk_level] || RISK_BADGE.info;
                  const lootCount = rpt.loot_items?.length ?? 0;
                  return (
                    <button
                      key={rpt.id}
                      type="button"
                      onClick={() => onNavigate("reports")}
                      className="w-full p-2.5 rounded-xl border border-slate-200 dark:border-slate-800 bg-[#FAF8F4] dark:bg-[#151412] hover:border-slate-400 dark:hover:border-slate-600 text-left transition-colors space-y-1"
                    >
                      <div className="flex items-center justify-between gap-2">
                        <span className="text-xs font-semibold text-slate-900 dark:text-slate-100 truncate">
                          #{rpt.id} {rpt.title}
                        </span>
                        <span className={`px-1.5 py-0.5 rounded border text-[10px] shrink-0 ${risk.cls}`}>
                          {risk.label}
                        </span>
                      </div>
                      <div className="flex items-center justify-between text-[10.5px] text-slate-500 dark:text-slate-400 tabular-nums">
                        <span>
                          {lootCount > 0
                            ? `${lootCount} 条可验证战利品`
                            : `${rpt.finding_count} 条关联发现`}
                        </span>
                        <span>{formatTimeAgo(rpt.created_at)}</span>
                      </div>
                    </button>
                  );
                })}
              </div>
            )}
          </div>

          {/* Runtime Sandbox & Top Tools */}
          <div className="sg-card p-4 space-y-3">
            <div className="flex items-center justify-between gap-2">
              <div className="flex items-center gap-1.5">
                <Terminal className="w-4 h-4 text-slate-700 dark:text-slate-200" />
                <h2 className="text-sm font-semibold text-slate-900 dark:text-[#F8F5EE]">
                  运行底座与高频工具
                </h2>
              </div>
              {(summary?.evolution.pending_count ?? 0) > 0 && (
                <button
                  type="button"
                  onClick={() => onNavigate("agents")}
                  className="inline-flex items-center gap-1 text-[11px] font-medium text-amber-700 dark:text-amber-300 hover:underline"
                >
                  <Sparkles className="w-3 h-3" />
                  <span>{summary?.evolution.pending_count} 条进化建议</span>
                </button>
              )}
            </div>

            <div className="grid grid-cols-3 gap-2 text-xs">
              <div className="p-2 rounded-lg border border-slate-200 dark:border-slate-800 bg-[#FAF8F4] dark:bg-[#151412]">
                <div className="text-[10px] text-slate-400">隔离模式</div>
                <div className="font-mono font-semibold mt-0.5 truncate">
                  {summary?.sandbox.mode || "cgroup-v2"}
                </div>
              </div>
              <div className="p-2 rounded-lg border border-slate-200 dark:border-slate-800 bg-[#FAF8F4] dark:bg-[#151412]">
                <div className="text-[10px] text-slate-400">活跃子进程</div>
                <div className="font-mono font-semibold mt-0.5 tabular-nums">
                  {summary?.sandbox.active_commands ?? 0}
                </div>
              </div>
              <div className="p-2 rounded-lg border border-slate-200 dark:border-slate-800 bg-[#FAF8F4] dark:bg-[#151412]">
                <div className="text-[10px] text-slate-400">累计回收</div>
                <div className="font-mono font-semibold mt-0.5 tabular-nums">
                  {summary?.sandbox.total_reaped ?? 0} / {summary?.sandbox.total_spawned ?? 0}
                </div>
              </div>
            </div>

            {toolStats.length > 0 && (
              <div className="space-y-1.5">
                <div className="text-[11px] font-medium text-slate-500">Top 调用工具</div>
                <div className="grid grid-cols-1 sm:grid-cols-2 gap-1.5">
                  {toolStats.slice(0, 6).map((ts) => {
                    const errRate =
                      ts.total_calls > 0
                        ? Math.round((ts.error_calls / ts.total_calls) * 100)
                        : 0;
                    return (
                      <div
                        key={ts.tool}
                        className="px-2.5 py-1.5 rounded-lg border border-slate-200 dark:border-slate-800 bg-[#FAF8F4] dark:bg-[#151412] flex items-center justify-between gap-2 text-[11px]"
                      >
                        <span className="font-mono truncate text-slate-800 dark:text-slate-200">
                          {ts.tool}
                        </span>
                        <span className="font-mono text-slate-500 tabular-nums shrink-0">
                          {ts.total_calls}
                          {errRate > 0 ? ` (${errRate}%错)` : ""}
                        </span>
                      </div>
                    );
                  })}
                </div>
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
