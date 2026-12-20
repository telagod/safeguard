import { t } from "@/i18n";
import type { TaskPreview } from "@/lib/types";

export function fmtRel(ts?: string | number) {
  if (!ts) return "—";
  const at = typeof ts === "number" ? ts * 1000 : Date.parse(ts);
  if (!Number.isFinite(at)) return "—";
  const seconds = Math.max(0, Math.floor((Date.now() - at) / 1000));
  if (seconds < 60) return t("{n}s ago", { n: seconds });
  if (seconds < 3600) return t("{n}m ago", { n: Math.floor(seconds / 60) });
  if (seconds < 86400) return t("{n}h ago", { n: Math.floor(seconds / 3600) });
  return t("{n}d ago", { n: Math.floor(seconds / 86400) });
}

export function lastActivity(task: TaskPreview) {
  if (task.last_activity_unix) return task.last_activity_unix;
  if (task.last_activity && Number.isFinite(Date.parse(task.last_activity)))
    return Date.parse(task.last_activity) / 1000;
  if (task.created_unix) return task.created_unix;
  return Date.parse(task.created_at) / 1000 || 0;
}

function priority(task: TaskPreview) {
  if (task.status === "stop_unconfirmed") return 0;
  if (task.initialization_requires_review || task.settlement_requires_review) return 1;
  if (task.stalled || task.engine_mode === "stalled") return 2;
  if (task.status === "stopping") return 3;
  if (task.status === "queued" || task.queued) return 4;
  return -1;
}

export function summarizeTasks(tasks: TaskPreview[]) {
  const count = { running: 0, paused: 0, done: 0 };
  const attention: TaskPreview[] = [];
  const recent: TaskPreview[] = [];
  for (const task of tasks) {
    if (task.status === "running" || task.status === "paused" || task.status === "done") count[task.status]++;
    if (priority(task) >= 0) attention.push(task);
    // Keep only five rows in order without sorting the entire list.
    const before = recent.findIndex((row) => lastActivity(row) < lastActivity(task));
    if (before !== -1) recent.splice(before, 0, task);
    else if (recent.length < 5) recent.push(task);
    if (recent.length > 5) recent.pop();
  }
  attention.sort((a, b) => priority(a) - priority(b) || lastActivity(b) - lastActivity(a));
  return { count, attention, recent };
}
