import {
  Archive,
  ArchiveRestore,
  Gem,
  ListChecks,
  PanelLeft,
  Pause,
  Play,
  Plus,
  RotateCcw,
  Square,
} from "lucide-react";
import { Dispatch, SetStateAction, useState } from "react";
import { extractActivityTargetPreview, TASK_STATUS_BADGE } from "../../lib/format";
import { LiveTaskTicker } from "../../stores/commandStore";
import { Conversation, Task, TaskGraphOverview } from "../../types";
import { Popover, PopoverContent, PopoverTrigger } from "../ui/Popover";

/** Single-row workspace header with task controls, Radix popovers, and archive trigger. */
export function CommandTopBar({
  selectedTask,
  activeGlobalConv,
  taskOverview,
  findingCount = 0,
  highCritCount = 0,
  activeWorkerCount = 0,
  onJumpLootTab,
  currentChatAgentName,
  runningTasks,
  liveTaskTicker,
  continuingTask,
  savingTaskId,
  workerEdits,
  setWorkerEdits,
  peekDrawerOpen,
  onToggleSidebar,
  onTaskAction,
  onContinueTask,
  onSaveTaskWorkers,
  onToggleGoalsDrawer,
  onToggleArchiveTask,
  onToggleArchiveConv,
  onSelectTask,
  onOpenAgentBuilder,
}: {
  selectedTask: Task | null;
  activeGlobalConv: Conversation | null;
  taskOverview: TaskGraphOverview | null;
  findingCount?: number;
  highCritCount?: number;
  activeWorkerCount?: number;
  onJumpLootTab?: () => void;
  currentChatAgentName: string;
  runningTasks: Task[];
  liveTaskTicker: Record<number, LiveTaskTicker>;
  continuingTask: boolean;
  savingTaskId: number | null;
  workerEdits: Record<number, string>;
  setWorkerEdits: Dispatch<SetStateAction<Record<number, string>>>;
  peekDrawerOpen: boolean;
  onToggleSidebar: () => void;
  onTaskAction: (tid: number, action: "pause" | "resume" | "stop") => void;
  onContinueTask: (tid: number) => void;
  onSaveTaskWorkers: (tid: number) => Promise<boolean>;
  onToggleGoalsDrawer: () => void;
  onToggleArchiveTask: (tid: number, nextArchived: boolean) => void;
  onToggleArchiveConv: (convId: number, nextArchived: boolean) => void;
  onSelectTask: (tid: number, statusHint?: string) => void;
  onOpenAgentBuilder: () => void;
}) {
  const [workersOpen, setWorkersOpen] = useState(false);
  const [runningOpen, setRunningOpen] = useState(false);

  const selectedBadge = selectedTask
    ? TASK_STATUS_BADGE[selectedTask.status] || TASK_STATUS_BADGE.stopped
    : null;

  return (
    <div className="h-12 px-3 sm:px-5 border-b border-slate-200/80 dark:border-slate-800/80 flex items-center justify-between gap-2 shrink-0">
      <div className="flex items-center gap-2 min-w-0 flex-1">
        <button
          type="button"
          onClick={onToggleSidebar}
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
            <span className="hidden sm:inline-flex items-center gap-2 shrink-0">
              <span
                className={`px-1.5 py-0.5 rounded border text-[10.5px] font-medium ${selectedBadge.cls}`}
              >
                {selectedBadge.label}
              </span>
              <span className="text-[11px] font-mono text-slate-400 tabular-nums">
                R{selectedTask.round_no}
                {taskOverview
                  ? ` · 覆盖 ${taskOverview.coverage.coverage_pct.toFixed(0)}%`
                  : ""}
                {activeWorkerCount > 0 ? ` · ${activeWorkerCount} 活跃` : ""}
              </span>
              {findingCount > 0 && onJumpLootTab && (
                <button
                  type="button"
                  onClick={onJumpLootTab}
                  className={`inline-flex items-center gap-1 px-1.5 py-0.5 rounded border text-[10.5px] font-mono font-semibold tabular-nums transition-colors ${
                    highCritCount > 0
                      ? "bg-rose-500/12 text-rose-700 dark:text-rose-300 border-rose-500/35 hover:bg-rose-500/20"
                      : "bg-emerald-500/12 text-emerald-700 dark:text-emerald-300 border-emerald-500/30 hover:bg-emerald-500/20"
                  }`}
                  title="点击直达本任务战利品与发现列表"
                >
                  <Gem className="w-3 h-3" />
                  <span>
                    {findingCount} 发现{highCritCount > 0 ? ` · ${highCritCount} 高危` : ""}
                  </span>
                </button>
              )}
            </span>
          ) : (
            <span className="hidden sm:inline-flex items-center px-2 py-0.5 rounded-md bg-[var(--bg-subtle)] text-[11px] font-mono text-slate-600 dark:text-slate-300 shrink-0">
              @{currentChatAgentName}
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
                  onClick={() => onTaskAction(selectedTask.id, "pause")}
                  className="sg-btn-secondary text-xs py-1 px-2 text-amber-700 dark:text-amber-300"
                >
                  <Pause className="w-3.5 h-3.5" />
                  <span className="hidden sm:inline">暂停</span>
                </button>
                <button
                  type="button"
                  onClick={() => onTaskAction(selectedTask.id, "stop")}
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
                onClick={() => onTaskAction(selectedTask.id, "stop")}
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
                  onClick={() => onContinueTask(selectedTask.id)}
                  className="sg-btn-primary text-xs py-1 px-2.5"
                >
                  <Play className="w-3.5 h-3.5" />
                  <span className="hidden sm:inline">
                    {continuingTask ? "唤醒中..." : "继续"}
                  </span>
                </button>
                <button
                  type="button"
                  onClick={() => onTaskAction(selectedTask.id, "stop")}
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
                onClick={() => onContinueTask(selectedTask.id)}
                className="sg-btn-primary text-xs py-1 px-2.5"
              >
                <RotateCcw className="w-3.5 h-3.5" />
                <span className="hidden sm:inline">
                  {continuingTask ? "重启中..." : "重启续跑"}
                </span>
              </button>
            )}

            {/* Radix Concurrency Popover Chip */}
            <Popover open={workersOpen} onOpenChange={setWorkersOpen}>
              <PopoverTrigger asChild>
                <button
                  type="button"
                  data-testid="workers-popover-trigger"
                  className="sg-btn-secondary text-xs py-1 px-2 font-mono tabular-nums"
                  title="调整并发 Worker 数"
                >
                  {selectedTask.max_workers}W
                </button>
              </PopoverTrigger>
              <PopoverContent className="w-52 p-3 space-y-2">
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
                    onClick={async () => {
                      const ok = await onSaveTaskWorkers(selectedTask.id);
                      if (ok) setWorkersOpen(false);
                    }}
                    className="sg-btn-primary text-xs py-1 px-2.5"
                  >
                    {savingTaskId === selectedTask.id ? "..." : "应用"}
                  </button>
                </div>
              </PopoverContent>
            </Popover>

            <button
              type="button"
              onClick={onToggleGoalsDrawer}
              className={`inline-flex items-center gap-1.5 rounded-lg px-2.5 py-1 text-xs font-medium border transition-colors ${
                peekDrawerOpen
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
                onToggleArchiveTask(selectedTask.id, !selectedTask.archived)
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
                  onToggleArchiveConv(
                    activeGlobalConv.id,
                    !activeGlobalConv.archived
                  )
                }
                className="sg-btn-secondary text-xs py-1 px-2"
                title={
                  activeGlobalConv.archived ? "取消归档当前对话" : "归档当前对话"
                }
                aria-label={
                  activeGlobalConv.archived ? "取消归档当前对话" : "归档当前对话"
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
              <Popover open={runningOpen} onOpenChange={setRunningOpen}>
                <PopoverTrigger asChild>
                  <button
                    type="button"
                    className="inline-flex items-center gap-1.5 px-2.5 py-1 rounded-full text-xs font-medium bg-emerald-500/12 text-emerald-700 dark:text-emerald-300 border border-emerald-500/30 hover:bg-emerald-500/20 transition-colors"
                  >
                    <span className="w-1.5 h-1.5 rounded-full bg-emerald-500 animate-pulse" />
                    <span>{runningTasks.length} 运行中</span>
                  </button>
                </PopoverTrigger>
                <PopoverContent className="w-80 max-w-[88vw] space-y-1.5">
                  <div className="px-1 text-[11px] font-semibold text-slate-500">
                    运行中任务实时速览
                  </div>
                  {runningTasks.slice(0, 5).map((rt) => {
                    const tk = liveTaskTicker[rt.id];
                    return (
                      <button
                        key={rt.id}
                        type="button"
                        onClick={() => {
                          setRunningOpen(false);
                          onSelectTask(rt.id, rt.status);
                        }}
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
                </PopoverContent>
              </Popover>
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
  );
}
