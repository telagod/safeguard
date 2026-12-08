import {
  Archive,
  ArchiveRestore,
  Gem,
  Layers,
  MessageSquare,
  MessageSquarePlus,
  Plus,
  Search,
  Trash2,
} from "lucide-react";
import { formatTimeAgo } from "../../lib/format";
import { ConvSendingMeta, LiveTaskTicker, SidebarThreadFilter } from "../../stores/commandStore";
import { Conversation, DashboardSummary, Task } from "../../types";

export type UnifiedThreadItem =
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

function taskStatusDotClass(status: string): string {
  if (status === "running" || status === "settling")
    return "bg-emerald-500 animate-pulse";
  if (status === "paused") return "bg-amber-500";
  if (status === "failed" || status === "timeout") return "bg-rose-500";
  if (status === "completed") return "bg-[#1A1917] dark:bg-[#F3EFE6]";
  return "bg-slate-400";
}

/** Unified sidebar listing global chats and tasks strictly sorted by recent work time. */
export function ThreadSidebar({
  threads,
  archivedCount,
  selectedTaskId,
  activeConvId,
  threadSearch,
  onThreadSearchChange,
  threadFilter,
  onThreadFilterChange,
  loadingTasks,
  totalTaskCount,
  liveTaskTicker,
  sendingByConv = {},
  findingsByTask,
  onStartNewGlobalChat,
  onOpenDispatch,
  onOpenTasksDrawer,
  onSelectConv,
  onSelectTask,
  onArchiveTask,
  onArchiveConv,
  onDeleteConv,
}: {
  threads: UnifiedThreadItem[];
  archivedCount: number;
  selectedTaskId: number | null;
  activeConvId: number | null;
  threadSearch: string;
  onThreadSearchChange: (s: string) => void;
  threadFilter: SidebarThreadFilter;
  onThreadFilterChange: (f: SidebarThreadFilter) => void;
  loadingTasks: boolean;
  totalTaskCount: number;
  liveTaskTicker: Record<number, LiveTaskTicker>;
  sendingByConv?: Record<number, ConvSendingMeta>;
  findingsByTask?: DashboardSummary["tasks"]["findings_by_task"];
  onStartNewGlobalChat: () => void;
  onOpenDispatch: () => void;
  onOpenTasksDrawer: () => void;
  onSelectConv: (c: Conversation) => void;
  onSelectTask: (tid: number, statusHint?: string) => void;
  onArchiveTask: (tid: number, nextArchived: boolean) => void;
  onArchiveConv: (convId: number, nextArchived: boolean) => void;
  onDeleteConv: (convId: number) => void;
}) {
  const searchNeedle = threadSearch.trim();

  return (
    <div className="flex flex-col h-full min-h-0">
      <div className="p-2.5 border-b border-slate-200 dark:border-slate-800 space-y-2 shrink-0">
        <div className="flex items-center gap-1.5">
          <button
            type="button"
            onClick={onOpenDispatch}
            className="flex-1 sg-btn-primary text-xs py-1.5 px-2.5"
          >
            <Plus className="w-3.5 h-3.5" />
            <span>新建任务</span>
          </button>
          <button
            type="button"
            onClick={onStartNewGlobalChat}
            className="sg-btn-secondary text-xs py-1.5 px-2.5"
            title="新建全局 Bot 对话"
          >
            <MessageSquarePlus className="w-3.5 h-3.5" />
            <span>新对话</span>
          </button>
        </div>

        <div className="relative">
          <Search className="w-3.5 h-3.5 text-slate-400 absolute left-2.5 top-1/2 -translate-y-1/2 pointer-events-none" />
          <input
            type="text"
            className="sg-input pl-8 pr-2.5 py-1 text-xs"
            placeholder="搜索对话或任务..."
            value={threadSearch}
            onChange={(e) => onThreadSearchChange(e.target.value)}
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
            onClick={() => onThreadFilterChange(chip.key)}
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

      <div
        className="flex-1 overflow-y-auto px-2 py-2 space-y-0.5 min-h-0"
        data-testid="unified-thread-list"
      >
        {threads.length === 0 ? (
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
              onClick={onStartNewGlobalChat}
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
          threads.map((u) => {
            if (u.kind === "conv") {
              const c = u.conv;
              const active = selectedTaskId === null && activeConvId === c.id;
              const boundCount = c.context_finding_ids?.length ?? 0;
              const isThinking = Boolean(sendingByConv[c.id]);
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
                    onClick={() => onSelectConv(c)}
                    className="w-full min-w-0 text-left block"
                  >
                    <div className="flex items-center gap-1.5 min-w-0">
                      {isThinking ? (
                        <span className="w-2 h-2 rounded-full bg-emerald-500 animate-pulse shrink-0" />
                      ) : boundCount > 0 ? (
                        <Gem className="w-3 h-3 text-emerald-600 dark:text-emerald-400 shrink-0" />
                      ) : (
                        <MessageSquare className="w-3 h-3 text-slate-400 shrink-0" />
                      )}
                      <span className="text-xs font-medium truncate flex-1">
                        {c.title}
                      </span>
                      <span className="text-[10px] font-mono tabular-nums text-slate-400 shrink-0 group-hover:opacity-0 group-focus-within:opacity-0 transition-opacity">
                        {u.workTs > 0 ? formatTimeAgo(u.workTs) : ""}
                      </span>
                    </div>
                    <div className="pl-[18px] mt-0.5 text-[10.5px] text-slate-400 truncate flex items-center gap-1.5">
                      <span>@{c.agent_key || "dispatcher"}</span>
                      {boundCount > 0 ? (
                        <span className="text-emerald-700 dark:text-emerald-300 font-medium">
                          · {boundCount} 战果专项
                        </span>
                      ) : (
                        <span>· 全局对话</span>
                      )}
                      {isThinking ? (
                        <span className="text-emerald-600 dark:text-emerald-400">· 回复中...</span>
                      ) : null}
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
                        onArchiveConv(c.id, !c.archived);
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
                        onDeleteConv(c.id);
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
            const fStat = findingsByTask?.[String(t.id)];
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
                  onClick={() => onSelectTask(t.id, t.status)}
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
                      onArchiveTask(t.id, !t.archived);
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
          onClick={onOpenTasksDrawer}
          className="w-full sg-btn-secondary text-xs py-1.5 justify-between px-2.5"
        >
          <span className="flex items-center gap-1.5">
            <Layers className="w-3.5 h-3.5" />
            <span>任务队列与并行管理</span>
          </span>
          <span className="font-mono text-[11px] text-slate-400">
            ({totalTaskCount})
          </span>
        </button>
      </div>
    </div>
  );
}
