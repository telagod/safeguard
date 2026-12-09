import { useCallback, useState } from "react";
import { toast } from "sonner";
import { api } from "../lib/api";
import { sanitizeToastMessage } from "../lib/errorFormat";
import { qk, queryClient } from "../lib/queryClient";
import { Task } from "../types";

/** Shared task control actions used by global AllTasksDrawer and Dashboard. */
export function useTaskControlActions() {
  const [savingTaskId, setSavingTaskId] = useState<number | null>(null);
  const [batchBusy, setBatchBusy] = useState(false);

  const refreshTasks = useCallback(() => {
    void queryClient.invalidateQueries({ queryKey: qk.tasks });
    void queryClient.invalidateQueries({ queryKey: qk.summaryRoot });
  }, []);

  const handleTaskAction = useCallback(
    async (tid: number, action: "pause" | "resume" | "stop") => {
      try {
        if (action === "resume") {
          await api.post(`/tasks/${tid}/continue`, { message: "" });
        } else {
          await api.post(`/tasks/${tid}/control`, { action });
        }
        toast.info(
          action === "pause"
            ? `任务 #${tid} 已暂停`
            : action === "stop"
            ? `任务 #${tid} 已停止`
            : `任务 #${tid} 已唤醒运行`
        );
        refreshTasks();
      } catch (err) {
        toast.error(sanitizeToastMessage(err instanceof Error ? err.message : "操作失败"));
      }
    },
    [refreshTasks]
  );

  const handleContinueTask = useCallback(
    async (tid: number) => {
      try {
        const res = await api.post<{ previous_status: string }>(
          `/tasks/${tid}/continue`,
          { message: "" }
        );
        toast.success(`任务 #${tid} 已由「${res.previous_status}」恢复运行`);
        refreshTasks();
      } catch (err) {
        toast.error(sanitizeToastMessage(err instanceof Error ? err.message : "续跑任务失败"));
      }
    },
    [refreshTasks]
  );

  const handleSaveTaskWorkers = useCallback(
    async (tid: number, rawValue: string) => {
      const parsed = Number.parseInt((rawValue ?? "").trim(), 10);
      if (!Number.isInteger(parsed) || parsed < 1 || parsed > 64) {
        toast.error("并发 Worker 数需为 1–64 的整数");
        return false;
      }
      setSavingTaskId(tid);
      try {
        await api.patch<Task>(`/tasks/${tid}`, { max_workers: parsed });
        toast.success(`任务 #${tid} 并发数已更新为 ${parsed}`);
        refreshTasks();
        return true;
      } catch (err) {
        toast.error(sanitizeToastMessage(err instanceof Error ? err.message : "更新并发数失败"));
        return false;
      } finally {
        setSavingTaskId(null);
      }
    },
    [refreshTasks]
  );

  const handleBatchPauseRunning = useCallback(
    async (tasks: Task[]) => {
      const ids = tasks.filter((t) => t.status === "running").map((t) => t.id);
      if (ids.length === 0) {
        toast.info("当前无运行中任务");
        return;
      }
      setBatchBusy(true);
      try {
        const res = await api.post<{ ok_ids: number[] }>(
          "/tasks/control/batch",
          { ids, action: "pause" }
        );
        toast.success(`已暂停 ${res.ok_ids?.length ?? 0} 个运行中任务`);
        refreshTasks();
      } catch (err) {
        toast.error(sanitizeToastMessage(err instanceof Error ? err.message : "批量暂停失败"));
      } finally {
        setBatchBusy(false);
      }
    },
    [refreshTasks]
  );

  return {
    savingTaskId,
    batchBusy,
    handleTaskAction,
    handleContinueTask,
    handleSaveTaskWorkers,
    handleBatchPauseRunning,
  };
}
