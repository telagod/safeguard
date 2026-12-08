import { Dispatch, FormEvent, SetStateAction, useEffect, useState } from "react";
import { Pause, Play, RefreshCw, Square } from "lucide-react";
import { Drawer, Modal } from "./Modal";
import { api } from "../lib/api";
import { formatTimeAgo, isTaskTerminalOrPaused, TASK_STATUS_BADGE } from "../lib/format";
import { AgentRecord, AssetCategorySummary, Task } from "../types";

export interface CollectionItem {
  id: number;
  name: string;
  asset_count: number;
}

type DrawerFilter = "all" | "running" | "queued" | "paused" | "completed";

export function DispatchTaskModal({
  open,
  onClose,
  taxonomy,
  collections,
  enabledAgents,
  defaultWorkers,
  onCreated,
  notify,
}: {
  open: boolean;
  onClose: () => void;
  taxonomy: AssetCategorySummary[];
  collections: CollectionItem[];
  enabledAgents: AgentRecord[];
  defaultWorkers: number;
  onCreated: (task: Task, attachedAssets: number) => void | Promise<void>;
  notify: (kind: "success" | "error" | "info", msg: string) => void;
}) {
  const [goal, setGoal] = useState("");
  const [scopeMode, setScopeMode] = useState<"free" | "category" | "collection">("free");
  const [scopeCat, setScopeCat] = useState("web_app");
  const [scopeColId, setScopeColId] = useState("");
  const [dispatchAgent, setDispatchAgent] = useState("worker");
  const [dispatchWorkers, setDispatchWorkers] = useState("");
  const [dispatching, setDispatching] = useState(false);

  useEffect(() => {
    if (enabledAgents.length > 0 && !enabledAgents.some((a) => a.key === dispatchAgent)) {
      setDispatchAgent(enabledAgents[0].key);
    }
  }, [enabledAgents, dispatchAgent]);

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
      onClose();
      notify(
        "success",
        `任务 #${res.task.id} 已派发给 ${dispatchAgent}（关联 ${res.attached_assets} 个资产）`
      );
      await onCreated(res.task, res.attached_assets);
    } catch (err) {
      notify("error", err instanceof Error ? err.message : "派发失败");
    } finally {
      setDispatching(false);
    }
  };

  return (
    <Modal
      open={open}
      onClose={onClose}
      title="新建并派发自主任务"
      subtitle="选定目标范围并指派执行 Agent，创建后将立即进入该任务对话工作区"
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
                {taxonomy.map((c) => (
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
              placeholder={`留空默认 ${defaultWorkers}`}
              value={dispatchWorkers}
              onChange={(e) => setDispatchWorkers(e.target.value)}
            />
          </div>
        </div>

        <div className="flex justify-end gap-2 pt-2">
          <button type="button" onClick={onClose} className="sg-btn-secondary">
            取消
          </button>
          <button type="submit" disabled={dispatching} className="sg-btn-primary">
            <Play className="w-3.5 h-3.5" />
            <span>{dispatching ? "派发中..." : "立即创建并启动"}</span>
          </button>
        </div>
      </form>
    </Modal>
  );
}

export function AllTasksDrawer({
  open,
  onClose,
  tasks,
  loadingTasks,
  concurrencyLimit,
  defaultWorkers,
  onRefreshTasks,
  onSelectTask,
  onTaskAction,
  onContinueTask,
  onBatchPauseRunning,
  batchBusy,
  workerEdits,
  setWorkerEdits,
  savingTaskId,
  onSaveTaskWorkers,
}: {
  open: boolean;
  onClose: () => void;
  tasks: Task[];
  loadingTasks: boolean;
  concurrencyLimit: number;
  defaultWorkers: number;
  onRefreshTasks: () => void | Promise<void>;
  onSelectTask: (taskId: number) => void;
  onTaskAction: (taskId: number, action: "pause" | "resume" | "stop") => void | Promise<void>;
  onContinueTask: (taskId: number) => void | Promise<void>;
  onBatchPauseRunning: () => void | Promise<void>;
  batchBusy: boolean;
  workerEdits: Record<number, string>;
  setWorkerEdits: Dispatch<SetStateAction<Record<number, string>>>;
  savingTaskId: number | null;
  onSaveTaskWorkers: (taskId: number) => void | Promise<void>;
}) {
  const [drawerFilter, setDrawerFilter] = useState<DrawerFilter>("all");
  const filtered = tasks.filter((t) => (drawerFilter === "all" ? true : t.status === drawerFilter));

  return (
    <Drawer
      open={open}
      onClose={onClose}
      title="全部任务与并行调度"
      subtitle={`全局并行上限 ${concurrencyLimit} 任务 · 新任务默认 ${defaultWorkers} Worker`}
    >
      <div className="space-y-4 min-w-0">
        <div className="flex flex-wrap items-center justify-between gap-2">
          <div className="flex flex-wrap items-center gap-1.5">
            {(
              [
                { key: "all", label: `全部 (${tasks.length})` },
                {
                  key: "running",
                  label: `运行中 (${tasks.filter((t) => t.status === "running").length})`,
                },
                {
                  key: "queued",
                  label: `排队 (${tasks.filter((t) => t.status === "queued").length})`,
                },
                {
                  key: "paused",
                  label: `已暂停 (${tasks.filter((t) => t.status === "paused").length})`,
                },
                {
                  key: "completed",
                  label: `已完成 (${tasks.filter((t) => t.status === "completed").length})`,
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
            {tasks.some((t) => t.status === "running") && (
              <button
                type="button"
                disabled={batchBusy}
                onClick={() => void onBatchPauseRunning()}
                className="sg-btn-secondary text-xs py-1 px-2.5 text-amber-700 dark:text-amber-300"
              >
                <Pause className="w-3.5 h-3.5" />
                <span>{batchBusy ? "处理中..." : "批量暂停运行中"}</span>
              </button>
            )}
            <button
              type="button"
              disabled={loadingTasks}
              onClick={() => void onRefreshTasks()}
              className="sg-btn-secondary text-xs py-1 px-2.5"
            >
              <RefreshCw className={`w-3.5 h-3.5 ${loadingTasks ? "animate-spin" : ""}`} />
              <span>刷新</span>
            </button>
          </div>
        </div>

        <div className="space-y-2.5">
          {filtered.length === 0 ? (
            <div className="py-10 text-center text-xs text-slate-400">
              {loadingTasks ? "加载任务列表中..." : "当前筛选条件下暂无任务"}
            </div>
          ) : (
            filtered.map((t) => {
              const badge = TASK_STATUS_BADGE[t.status] || TASK_STATUS_BADGE.stopped;
              const canRevive = isTaskTerminalOrPaused(t.status);
              const canStop =
                t.status === "running" ||
                t.status === "settling" ||
                t.status === "paused" ||
                t.status === "queued";
              return (
                <div
                  key={t.id}
                  className="p-3 rounded-xl border border-slate-200 dark:border-slate-800 bg-[#FCFBF8] dark:bg-[#151412] space-y-2 min-w-0"
                >
                  <div className="flex items-start justify-between gap-2 min-w-0">
                    <button
                      type="button"
                      onClick={() => {
                        onClose();
                        onSelectTask(t.id);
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
                      <span className="text-[11px] text-slate-400">并行</span>
                      <input
                        type="number"
                        min={1}
                        max={64}
                        aria-label={`任务 #${t.id} 并行 Worker 数`}
                        className="w-16 sg-input py-1 px-2 text-xs tabular-nums"
                        value={workerEdits[t.id] ?? String(t.max_workers)}
                        onChange={(e) =>
                          setWorkerEdits((prev) => ({ ...prev, [t.id]: e.target.value }))
                        }
                      />
                      <button
                        type="button"
                        disabled={savingTaskId === t.id}
                        onClick={() => void onSaveTaskWorkers(t.id)}
                        className="sg-btn-secondary text-xs py-1 px-2"
                      >
                        {savingTaskId === t.id ? "保存中" : "保存"}
                      </button>

                      {(t.status === "running" || t.status === "settling") && (
                        <button
                          type="button"
                          onClick={() => void onTaskAction(t.id, "pause")}
                          className="sg-btn-secondary text-xs py-1 px-2 text-amber-600 dark:text-amber-300"
                        >
                          <Pause className="w-3 h-3" />
                          <span>暂停</span>
                        </button>
                      )}
                      {canRevive && (
                        <button
                          type="button"
                          onClick={() => void onContinueTask(t.id)}
                          className="sg-btn-secondary text-xs py-1 px-2 text-emerald-700 dark:text-emerald-300"
                        >
                          <Play className="w-3 h-3" />
                          <span>续跑</span>
                        </button>
                      )}
                      {canStop && (
                        <button
                          type="button"
                          onClick={() => void onTaskAction(t.id, "stop")}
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
  );
}
