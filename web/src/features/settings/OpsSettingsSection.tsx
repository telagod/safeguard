import { useState } from "react";
import { Clock, Play, RefreshCw, Trash2 } from "lucide-react";
import { SystemUpdateCard } from "../../components/SystemUpdateCard";
import { api } from "../../lib/api";
import { formatBytes, formatDateTime } from "../../lib/format";
import {
  ConfirmActionRequest,
  MetricsData,
  ScheduledJob,
  ServerLogLine,
} from "./settingsTypes";

export function OpsSettingsSection({
  metrics,
  schedules,
  logs,
  onReload,
  onRequestConfirm,
  notify,
}: {
  metrics: MetricsData | null;
  schedules: ScheduledJob[];
  logs: ServerLogLine[];
  onReload: () => void;
  onRequestConfirm: (req: ConfirmActionRequest) => void;
  notify: (kind: "success" | "error" | "info", msg: string) => void;
}) {
  const [newSchedule, setNewSchedule] = useState({
    name: "",
    title: "",
    goal: "",
    interval_minutes: 60,
  });

  return (
    <div className="space-y-4">
      <SystemUpdateCard notify={notify} />

      {/* Sandbox & Metrics */}
      <div className="sg-card p-4 grid grid-cols-2 sm:grid-cols-4 gap-3 text-xs">
        <div>
          <div className="text-ink-muted">沙箱模式</div>
          <div className="font-mono font-semibold text-ink-primary mt-1">
            {metrics?.sandbox?.mode || "—"}
          </div>
        </div>
        <div>
          <div className="text-ink-muted">活跃命令 / Shell</div>
          <div className="font-mono font-semibold text-ink-primary mt-1 tabular-nums">
            {metrics?.sandbox?.active_commands ?? 0} /{" "}
            {metrics?.sandbox?.active_shells ?? 0}
          </div>
        </div>
        <div>
          <div className="text-ink-muted">已累计回收 / 强杀逃逸</div>
          <div className="font-mono font-semibold text-ink-primary mt-1 tabular-nums">
            {metrics?.sandbox?.total_reaped ?? 0} /{" "}
            {metrics?.sandbox?.total_escaped_killed ?? 0}
          </div>
        </div>
        <div>
          <div className="text-ink-muted">服务内存 RSS</div>
          <div className="font-mono font-semibold text-ink-primary mt-1 tabular-nums">
            {metrics?.rss_bytes ? formatBytes(metrics.rss_bytes) : "—"}
          </div>
        </div>
      </div>

      {/* Scheduled Jobs */}
      <div className="sg-card p-4 space-y-3">
        <h3 className="text-sm font-semibold text-ink-primary flex items-center gap-2">
          <Clock className="w-4 h-4 text-ink-secondary" />
          <span>定时巡检计划 ({schedules.length})</span>
        </h3>
        <form
          onSubmit={async (e) => {
            e.preventDefault();
            try {
              await api.post("/schedules", newSchedule);
              setNewSchedule({
                name: "",
                title: "",
                goal: "",
                interval_minutes: 60,
              });
              notify("success", "已创建定时巡检");
              onReload();
            } catch (err) {
              notify(
                "error",
                err instanceof Error ? err.message : "创建定时巡检失败"
              );
            }
          }}
          className="grid grid-cols-1 sm:grid-cols-6 gap-2"
        >
          <input
            className="sg-input text-xs sm:col-span-1"
            placeholder="计划名"
            value={newSchedule.name}
            onChange={(e) =>
              setNewSchedule({ ...newSchedule, name: e.target.value })
            }
            required
          />
          <input
            className="sg-input text-xs sm:col-span-1"
            placeholder="任务标题"
            value={newSchedule.title}
            onChange={(e) =>
              setNewSchedule({ ...newSchedule, title: e.target.value })
            }
            required
          />
          <input
            className="sg-input text-xs sm:col-span-2"
            placeholder="执行目标..."
            value={newSchedule.goal}
            onChange={(e) =>
              setNewSchedule({ ...newSchedule, goal: e.target.value })
            }
            required
          />
          <input
            type="number"
            min={5}
            className="sg-input text-xs sm:col-span-1"
            value={newSchedule.interval_minutes}
            onChange={(e) =>
              setNewSchedule({
                ...newSchedule,
                interval_minutes: Number(e.target.value),
              })
            }
          />
          <button type="submit" className="sg-btn-primary text-xs sm:col-span-1">
            新增计划
          </button>
        </form>

        <div className="space-y-1.5">
          {schedules.map((sc) => (
            <div
              key={sc.id}
              className="p-2.5 rounded-lg border border-hairline flex items-center justify-between gap-2 text-xs"
            >
              <div className="min-w-0">
                <span className="font-semibold text-ink-primary">
                  {sc.name}
                </span>
                <span className="ml-2 text-ink-muted">
                  每 {sc.interval_minutes} 分钟 · {sc.title}
                </span>
              </div>
              <div className="flex items-center gap-1.5 shrink-0">
                <button
                  type="button"
                  onClick={async () => {
                    try {
                      await api.post(`/schedules/${sc.id}/run`, {});
                      notify("success", "已触发立即执行");
                      onReload();
                    } catch (err) {
                      notify(
                        "error",
                        err instanceof Error ? err.message : "触发运行失败"
                      );
                    }
                  }}
                  className="sg-btn-secondary text-xs px-2 py-1"
                >
                  <Play className="w-3 h-3" />
                  <span>立即运行</span>
                </button>
                <button
                  type="button"
                  onClick={() =>
                    onRequestConfirm({
                      title: "删除定时巡检计划",
                      description: `确认删除定时巡检计划「${sc.name}」？`,
                      run: async () => {
                        try {
                          await api.del(`/schedules/${sc.id}`);
                          onReload();
                        } catch (err) {
                          notify(
                            "error",
                            err instanceof Error ? err.message : "删除失败"
                          );
                        }
                      },
                    })
                  }
                  className="text-rose-500 p-1"
                >
                  <Trash2 className="w-3.5 h-3.5" />
                </button>
              </div>
            </div>
          ))}
        </div>
      </div>

      {/* Live Server Logs */}
      <div className="sg-card p-4 space-y-2">
        <div className="flex items-center justify-between">
          <h3 className="text-sm font-semibold text-ink-primary">
            近期服务运行日志
          </h3>
          <button
            type="button"
            onClick={onReload}
            className="sg-btn-secondary text-xs px-2.5 py-1"
          >
            <RefreshCw className="w-3 h-3" />
            <span>刷新日志</span>
          </button>
        </div>
        <div className="rounded-xl bg-code text-[#F2EFE9] border border-white/10 p-3 font-mono text-[11px] max-h-64 overflow-y-auto space-y-1">
          {logs.length === 0 ? (
            <div className="text-stone-400">暂无最近日志</div>
          ) : (
            logs.map((l, idx) => (
              <div key={idx} className="break-all">
                <span className="text-stone-500">
                  {l.ts ? formatDateTime(l.ts) : ""}
                </span>{" "}
                <span
                  className={
                    l.level === "error"
                      ? "text-rose-400"
                      : l.level === "warn"
                      ? "text-amber-400"
                      : "text-stone-300"
                  }
                >
                  [{(l.level || "info").toUpperCase()}]
                </span>{" "}
                <span className="text-stone-400">{l.target}</span> {l.message}
              </div>
            ))
          )}
        </div>
      </div>
    </div>
  );
}
