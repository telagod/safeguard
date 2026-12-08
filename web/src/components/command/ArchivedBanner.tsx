import { Archive, ArchiveRestore } from "lucide-react";
import { Conversation, Task } from "../../types";

/** Slim top banner displayed when inspecting an archived task or conversation. */
export function ArchivedBanner({
  selectedTask,
  activeGlobalConv,
  onRestoreTask,
  onRestoreConv,
}: {
  selectedTask: Task | null;
  activeGlobalConv: Conversation | null;
  onRestoreTask: (tid: number) => void;
  onRestoreConv: (convId: number) => void;
}) {
  if (!selectedTask?.archived && !activeGlobalConv?.archived) return null;

  return (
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
        onClick={() => {
          if (selectedTask) {
            onRestoreTask(selectedTask.id);
          } else if (activeGlobalConv) {
            onRestoreConv(activeGlobalConv.id);
          }
        }}
        className="inline-flex items-center gap-1 px-2 py-0.5 rounded bg-[#1A1917] text-[#FAF8F4] dark:bg-[#F3EFE6] dark:text-[#141311] text-[11px] font-medium shrink-0 hover:opacity-90 transition-opacity"
      >
        <ArchiveRestore className="w-3 h-3" />
        <span>取消归档</span>
      </button>
    </div>
  );
}
