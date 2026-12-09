import { memo, useMemo, useState } from "react";
import {
  Check,
  ChevronDown,
  ChevronRight,
  Crosshair,
  ShieldAlert,
  X,
} from "lucide-react";
import { api } from "../../lib/api";
import {
  extractActivityTargetPreview,
  formatTimeAgo,
  parseWorkerIdentity,
} from "../../lib/format";
import { qk, queryClient } from "../../lib/queryClient";
import {
  PendingGuardApproval,
  usePendingApprovalsQuery,
} from "../../hooks/useGlobalQueries";
import { refreshTaskActivityIncremental } from "../../hooks/useCommandData";
import { SteerTargetInfo } from "../../features/command/timelineModel";
import { AgentRecord, ExplorationNodeItem, Task } from "../../types";
import { AgentAvatar } from "../AgentAvatar";

/** Inline Guard HITL Approval Gate mounted in-place inside Command Center when actions await decision. */
export const InlineApprovalGate = memo(function InlineApprovalGate({
  selectedTask,
  runningIntents,
  agents,
  onTargetWorker,
  notify,
}: {
  selectedTask: Task;
  runningIntents: ExplorationNodeItem[];
  agents: AgentRecord[];
  onTargetWorker: (target: SteerTargetInfo) => void;
  notify?: (kind: "success" | "error" | "info", msg: string) => void;
}) {
  const approvalsQuery = usePendingApprovalsQuery(true);
  const [busyId, setBusyId] = useState<number | null>(null);
  const [expandedId, setExpandedId] = useState<number | null>(null);
  const [steerPromptOpenId, setSteerPromptOpenId] = useState<number | null>(null);
  const [steerNote, setSteerNote] = useState("");

  const taskApprovals = useMemo(() => {
    const items = approvalsQuery.data ?? [];
    return items.filter(
      (ap) =>
        ap.status === "pending" &&
        (!ap.task_id || ap.task_id === selectedTask.id)
    );
  }, [approvalsQuery.data, selectedTask.id]);

  if (taskApprovals.length === 0) return null;

  const findMatchingIntent = (agentName: string): ExplorationNodeItem | null => {
    const targetSlot = parseWorkerIdentity(agentName, undefined, agents).slotId;
    return (
      runningIntents.find((it) => {
        const ownerSlot = parseWorkerIdentity(it.owner || "", undefined, agents).slotId;
        return it.owner === agentName || ownerSlot === targetSlot;
      }) ?? null
    );
  };

  const handleDecide = async (
    ap: PendingGuardApproval,
    allow: boolean,
    withSteerMessage?: string
  ) => {
    setBusyId(ap.id);
    try {
      await api.post(`/guard/approvals/${ap.id}/decide`, { allow });
      queryClient.setQueryData<PendingGuardApproval[]>(
        qk.approvals,
        (prev = []) => prev.filter((item) => item.id !== ap.id)
      );
      void queryClient.invalidateQueries({ queryKey: qk.approvals });

      if (!allow && withSteerMessage !== undefined) {
        const matchedIntent = findMatchingIntent(ap.agent_name);
        const trimmed = withSteerMessage.trim();
        if (matchedIntent && trimmed) {
          await api.post(
            `/tasks/${selectedTask.id}/intents/${matchedIntent.id}/steer`,
            { message: trimmed }
          );
          void refreshTaskActivityIncremental(selectedTask.id);
          notify?.("info", `已拒绝高危动作并向 ${ap.agent_name} 下发纠偏`);
        } else if (matchedIntent) {
          onTargetWorker({
            intentId: matchedIntent.id,
            worker: matchedIntent.owner || ap.agent_name,
            summary: matchedIntent.summary,
          });
          notify?.("info", "已拒绝该动作，可在下方输入框继续纠偏方向");
        } else {
          notify?.("info", "已拒绝该高危动作");
        }
      } else {
        notify?.(
          allow ? "success" : "info",
          allow ? `已放行 ${ap.tool_name}` : `已拒绝 ${ap.tool_name}`
        );
      }
      setSteerPromptOpenId(null);
      setSteerNote("");
    } catch (err) {
      notify?.(
        "error",
        err instanceof Error ? err.message : "审批操作提交失败"
      );
    } finally {
      setBusyId(null);
    }
  };

  return (
    <div className="border-b border-amber-500/35 bg-amber-500/[0.07] dark:bg-amber-500/[0.11] px-3 sm:px-5 py-2 space-y-2 shrink-0">
      {taskApprovals.map((ap) => {
        const id = parseWorkerIdentity(ap.agent_name, undefined, agents);
        const inputText =
          typeof ap.tool_input === "string"
            ? ap.tool_input
            : JSON.stringify(ap.tool_input ?? {}, null, 2);
        const preview = extractActivityTargetPreview(
          typeof ap.tool_input === "string"
            ? ap.tool_input
            : JSON.stringify(ap.tool_input ?? {})
        );
        const isBusy = busyId === ap.id;
        const isOpen = expandedId === ap.id;
        const isSteerOpen = steerPromptOpenId === ap.id;

        return (
          <div
            key={ap.id}
            className="rounded-lg border border-amber-500/40 bg-surface/95 px-3 py-2 text-xs space-y-2 shadow-sm"
          >
            <div className="flex items-start justify-between gap-3 flex-wrap">
              <div className="min-w-0 flex-1 space-y-1">
                <div className="flex items-center gap-1.5 flex-wrap">
                  <ShieldAlert className="w-3.5 h-3.5 text-amber-600 dark:text-amber-400 shrink-0 animate-pulse" />
                  <span className="font-semibold text-amber-800 dark:text-amber-200">
                    Guard 拦截待审批 #{ap.id}
                  </span>
                  <AgentAvatar avatar={id.avatar} color={id.color} size="xs" />
                  <span className="font-mono font-semibold text-ink-primary">
                    {id.displaySlot}
                  </span>
                  <span className="px-1.5 py-0.5 rounded bg-subtle border border-hairline font-mono text-[10.5px] text-ink-primary">
                    {ap.tool_name}
                  </span>
                  <span className="text-[10.5px] text-ink-muted">
                    {formatTimeAgo(ap.created_at)}
                  </span>
                </div>

                {ap.reason && (
                  <div className="text-[11px] text-amber-700 dark:text-amber-300 break-words">
                    命中规则：{ap.reason}
                  </div>
                )}

                {preview && (
                  <div className="flex items-center gap-1.5 min-w-0">
                    <code className="text-[11px] font-mono text-ink-secondary bg-subtle px-1.5 py-0.5 rounded truncate max-w-full">
                      {preview}
                    </code>
                    <button
                      type="button"
                      onClick={() => setExpandedId(isOpen ? null : ap.id)}
                      className="inline-flex items-center gap-0.5 text-[10.5px] text-ink-muted hover:text-ink-primary shrink-0"
                    >
                      {isOpen ? (
                        <ChevronDown className="w-3 h-3" />
                      ) : (
                        <ChevronRight className="w-3 h-3" />
                      )}
                      <span>{isOpen ? "收起参数" : "完整参数"}</span>
                    </button>
                  </div>
                )}
              </div>

              <div className="flex items-center gap-1.5 shrink-0 flex-wrap">
                <button
                  type="button"
                  disabled={isBusy}
                  onClick={() => void handleDecide(ap, true)}
                  className="sg-btn-primary text-[11px] py-1 px-2.5"
                >
                  <Check className="w-3 h-3" />
                  <span>批准放行</span>
                </button>
                <button
                  type="button"
                  disabled={isBusy}
                  onClick={() => void handleDecide(ap, false)}
                  className="sg-btn-danger text-[11px] py-1 px-2.5"
                >
                  <X className="w-3 h-3" />
                  <span>拒绝拦截</span>
                </button>
                <button
                  type="button"
                  disabled={isBusy}
                  onClick={() => {
                    if (isSteerOpen) {
                      setSteerPromptOpenId(null);
                    } else {
                      setSteerPromptOpenId(ap.id);
                      setSteerNote("");
                    }
                  }}
                  className="sg-btn-secondary text-[11px] py-1 px-2.5 border-amber-500/35"
                >
                  <Crosshair className="w-3 h-3 text-emerald-600 dark:text-emerald-400" />
                  <span>拒绝并纠偏</span>
                </button>
              </div>
            </div>

            {isOpen && (
              <pre className="p-2 rounded-lg bg-code text-[#F2EFE9] border border-white/10 font-mono text-[10.5px] whitespace-pre-wrap break-all max-h-40 overflow-y-auto">
                {inputText}
              </pre>
            )}

            {isSteerOpen && (
              <form
                onSubmit={(e) => {
                  e.preventDefault();
                  void handleDecide(ap, false, steerNote);
                }}
                className="flex items-center gap-1.5 pt-1 border-t border-hairline"
              >
                <input
                  type="text"
                  value={steerNote}
                  onChange={(e) => setSteerNote(e.target.value)}
                  placeholder="输入拒绝后的替代排查指引（留空则在下方框指定纠偏）..."
                  className="sg-input flex-1 min-w-0 text-xs py-1"
                  autoFocus
                />
                <button
                  type="submit"
                  disabled={isBusy}
                  className="sg-btn-danger text-[11px] py-1 px-2.5 shrink-0"
                >
                  确认拒绝并纠偏
                </button>
              </form>
            )}
          </div>
        );
      })}
    </div>
  );
});
