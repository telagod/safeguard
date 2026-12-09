import { memo, useState } from "react";
import {
  AlertCircle,
  Check,
  ChevronDown,
  ChevronRight,
  GitBranch,
  Loader2,
  Users,
} from "lucide-react";
import { AgentAvatar } from "../../components/AgentAvatar";
import {
  formatDurationMs,
  parseWorkerIdentity,
  summarizeToolTrace,
} from "../../lib/format";
import { AgentRecord, LiveConvStep, ToolTraceEntry } from "../../types";

export interface DelegationBranchView {
  key: string;
  agentKey: string;
  agentName: string;
  taskPreview: string;
  summary: string;
  isError: boolean;
  durationMs: number;
  statusLabel: string;
  children: ToolTraceEntry[];
  liveChildren?: LiveConvStep[];
  isRunning?: boolean;
}

function tryParseJsonObj(text?: string): Record<string, unknown> | null {
  const t = (text || "").trim();
  if (!t.startsWith("{")) return null;
  try {
    const val = JSON.parse(t);
    return val && typeof val === "object" && !Array.isArray(val)
      ? (val as Record<string, unknown>)
      : null;
  } catch {
    return null;
  }
}

export function isDelegationToolName(tool: string): boolean {
  return (
    tool === "delegate_agent" ||
    tool === "delegate_parallel" ||
    tool === "retest_finding"
  );
}

/** Extract structured specialist handoff branches from persisted `ToolTraceEntry` (with historical JSON fallback). */
export function extractDelegationBranches(
  tr: ToolTraceEntry,
  idx: number
): DelegationBranchView[] {
  if (Array.isArray(tr.children) && tr.children.length > 0) {
    const hasHandoffNodes = tr.children.some((c) => c.tool === "handoff");
    if (hasHandoffNodes) {
      return tr.children
        .filter((c) => c.tool === "handoff")
        .map((c, bIdx) => ({
          key: c.span_id || `branch-${idx}-${bIdx}`,
          agentKey: c.agent_key || "agent",
          agentName: c.agent_name || c.agent_key || "协作专家",
          taskPreview: c.input_preview || "",
          summary: c.output_preview || "",
          isError: c.is_error,
          durationMs: c.duration_ms || 0,
          statusLabel: c.is_error ? "异常/中断" : "已交付",
          children: c.children ?? [],
        }));
    }
    return [
      {
        key: `branch-${idx}-single`,
        agentKey: tr.agent_key || (tr.tool === "retest_finding" ? "retester" : "agent"),
        agentName:
          tr.agent_name || (tr.tool === "retest_finding" ? "漏洞复测专家" : "协作专家"),
        taskPreview: tr.input_preview || "",
        summary: tr.output_preview || "",
        isError: tr.is_error,
        durationMs: tr.duration_ms || 0,
        statusLabel: tr.is_error ? "异常/中断" : "已交付",
        children: tr.children,
      },
    ];
  }

  // Backward-compatible fallback for historical persisted messages without `children`
  const outObj = tryParseJsonObj(tr.output_preview);
  const inObj = tryParseJsonObj(tr.input_preview);

  if (tr.tool === "delegate_parallel" && Array.isArray(outObj?.results)) {
    return (outObj.results as Array<Record<string, unknown>>).map((r, bIdx) => {
      const ak = String(r.agent_key || "agent");
      const ok = Boolean(r.ok);
      const rawTraces = Array.isArray(r.tool_traces)
        ? (r.tool_traces as ToolTraceEntry[])
        : [];
      return {
        key: `hist-par-${idx}-${bIdx}`,
        agentKey: ak,
        agentName: String(r.agent_name || ak),
        taskPreview: "",
        summary: String(r.summary || r.error || ""),
        isError: !ok,
        durationMs: Number(r.duration_ms || 0),
        statusLabel: ok ? "已交付" : "失败",
        children: rawTraces,
      };
    });
  }

  if (tr.tool === "delegate_agent") {
    const ak = String(outObj?.agent_key || inObj?.agent_key || "agent");
    const rawTraces = Array.isArray(outObj?.tool_traces)
      ? (outObj.tool_traces as ToolTraceEntry[])
      : [];
    return [
      {
        key: `hist-del-${idx}`,
        agentKey: ak,
        agentName: String(outObj?.agent_name || ak),
        taskPreview: String(inObj?.task || tr.input_preview || ""),
        summary: String(outObj?.summary || tr.output_preview || ""),
        isError: tr.is_error,
        durationMs: Number(outObj?.duration_ms || tr.duration_ms || 0),
        statusLabel: tr.is_error ? "异常" : "已交付",
        children: rawTraces,
      },
    ];
  }

  if (tr.tool === "retest_finding") {
    return [
      {
        key: `hist-retest-${idx}`,
        agentKey: "retester",
        agentName: "漏洞复测专家",
        taskPreview: String(inObj?.finding_id ? `finding #${inObj.finding_id}` : tr.input_preview || ""),
        summary: String(outObj?.summary || tr.output_preview || ""),
        isError: tr.is_error,
        durationMs: tr.duration_ms || 0,
        statusLabel: String(outObj?.verdict || (tr.is_error ? "失败" : "完成")),
        children: [],
      },
    ];
  }

  return [];
}

/** Single specialist handoff card (or branch card inside a Parallel Swarm Grid). */
const BranchRelayCard = memo(function BranchRelayCard({
  branch,
  agents,
  defaultExpanded = false,
}: {
  branch: DelegationBranchView;
  agents?: AgentRecord[];
  defaultExpanded?: boolean;
}) {
  const [open, setOpen] = useState(defaultExpanded || Boolean(branch.isRunning));
  const id = parseWorkerIdentity(branch.agentKey, branch.agentKey, agents);
  const childCount = branch.children.length + (branch.liveChildren?.length ?? 0);

  return (
    <div
      className={`rounded-xl border p-2.5 text-xs space-y-1.5 min-w-0 transition-colors ${
        branch.isRunning
          ? "border-cyan-500/45 bg-cyan-500/[0.06]"
          : branch.isError
          ? "border-amber-500/40 bg-amber-500/[0.05]"
          : "border-hairline bg-elevated/80"
      }`}
    >
      <div className="flex items-center justify-between gap-2 min-w-0">
        <div className="flex items-center gap-1.5 min-w-0">
          <AgentAvatar avatar={id.avatar} color={id.color} size="xs" />
          <span className="font-semibold text-ink-primary truncate">
            {branch.agentName || id.personaName}
          </span>
          <span className="font-mono text-[10px] text-ink-muted shrink-0">
            @{branch.agentKey}
          </span>
        </div>

        <div className="flex items-center gap-1.5 shrink-0">
          {branch.isRunning ? (
            <span className="inline-flex items-center gap-1 px-1.5 py-0.5 rounded bg-cyan-500/15 text-cyan-700 dark:text-cyan-300 text-[10px] font-medium">
              <Loader2 className="w-2.5 h-2.5 animate-spin" />
              <span>执行中</span>
            </span>
          ) : (
            <span
              className={`px-1.5 py-0.5 rounded text-[10px] font-medium ${
                branch.isError
                  ? "bg-amber-500/15 text-amber-700 dark:text-amber-300"
                  : "bg-emerald-500/12 text-emerald-700 dark:text-emerald-300"
              }`}
            >
              {branch.statusLabel}
            </span>
          )}
          {branch.durationMs > 0 && (
            <span className="font-mono text-[10px] text-ink-muted tabular-nums">
              {formatDurationMs(branch.durationMs)}
            </span>
          )}
        </div>
      </div>

      {branch.taskPreview && (
        <div className="text-[11px] text-ink-muted line-clamp-2 break-words">
          任务：{branch.taskPreview}
        </div>
      )}

      {branch.summary && (
        <div className="text-[11.5px] text-ink-secondary leading-relaxed line-clamp-3 break-words">
          {branch.summary}
        </div>
      )}

      {childCount > 0 && (
        <div className="pt-0.5">
          <button
            type="button"
            onClick={() => setOpen((v) => !v)}
            className="inline-flex items-center gap-1 text-[10.5px] text-ink-muted hover:text-ink-primary"
          >
            {open ? (
              <ChevronDown className="w-3 h-3" />
            ) : (
              <ChevronRight className="w-3 h-3" />
            )}
            <span>子专家调用过程 ({childCount} 步)</span>
          </button>

          {open && (
            <div className="mt-1.5 pl-2.5 border-l border-hairline space-y-1">
              {branch.children.map((c, ci) => {
                const { label, summary } = summarizeToolTrace(
                  c.tool,
                  c.input_preview,
                  c.output_preview,
                  c.is_error
                );
                return (
                  <div
                    key={ci}
                    className="flex items-start justify-between gap-2 text-[11px]"
                  >
                    <div className="flex items-start gap-1.5 min-w-0 flex-1">
                      {c.is_error ? (
                        <AlertCircle className="w-3 h-3 text-amber-500 mt-0.5 shrink-0" />
                      ) : (
                        <Check className="w-3 h-3 text-emerald-500 mt-0.5 shrink-0" />
                      )}
                      <div className="min-w-0">
                        <span className="font-medium text-ink-primary mr-1">
                          {label}
                        </span>
                        <span className="text-ink-secondary break-words">
                          {summary}
                        </span>
                      </div>
                    </div>
                    <span className="font-mono text-[10px] text-ink-muted tabular-nums shrink-0">
                      {formatDurationMs(c.duration_ms)}
                    </span>
                  </div>
                );
              })}

              {(branch.liveChildren ?? []).map((ls, li) => {
                const { label, summary } = summarizeToolTrace(
                  ls.tool,
                  ls.input_preview,
                  ls.output_preview || ls.summary,
                  ls.is_error
                );
                return (
                  <div
                    key={`live-${li}`}
                    className="flex items-start justify-between gap-2 text-[11px]"
                  >
                    <div className="flex items-start gap-1.5 min-w-0 flex-1">
                      {ls.phase === "tool_start" ? (
                        <Loader2 className="w-3 h-3 animate-spin text-cyan-500 mt-0.5 shrink-0" />
                      ) : ls.is_error ? (
                        <AlertCircle className="w-3 h-3 text-amber-500 mt-0.5 shrink-0" />
                      ) : (
                        <Check className="w-3 h-3 text-emerald-500 mt-0.5 shrink-0" />
                      )}
                      <div className="min-w-0">
                        {ls.phase === "thought" ? (
                          <span className="text-ink-muted">· {ls.summary}</span>
                        ) : (
                          <>
                            <span className="font-medium text-ink-primary mr-1">
                              {label}
                            </span>
                            <span className="text-ink-secondary break-words">
                              {summary}
                            </span>
                          </>
                        )}
                      </div>
                    </div>
                    {ls.duration_ms > 0 && (
                      <span className="font-mono text-[10px] text-ink-muted tabular-nums shrink-0">
                        {formatDurationMs(ls.duration_ms)}
                      </span>
                    )}
                  </div>
                );
              })}
            </div>
          )}
        </div>
      )}
    </div>
  );
});

/** Renders persisted delegation / parallel-swarm / retest tool trace entries as hierarchical relay cards. */
export const DelegationTreeCard = memo(function DelegationTreeCard({
  trace,
  index,
  agents,
}: {
  trace: ToolTraceEntry;
  index: number;
  agents?: AgentRecord[];
}) {
  const branches = extractDelegationBranches(trace, index);
  const isParallel = trace.tool === "delegate_parallel" || branches.length > 1;
  const succeeded = branches.filter((b) => !b.isError).length;

  return (
    <div className="py-2 space-y-2 min-w-0">
      <div className="flex items-center justify-between gap-2 text-xs">
        <div className="flex items-center gap-1.5 min-w-0">
          {isParallel ? (
            <Users className="w-3.5 h-3.5 text-cyan-600 dark:text-cyan-400 shrink-0" />
          ) : (
            <GitBranch className="w-3.5 h-3.5 text-cyan-600 dark:text-cyan-400 shrink-0" />
          )}
          <span className="font-semibold text-ink-primary">
            {trace.tool === "retest_finding"
              ? "专项复测交接 (Retester)"
              : isParallel
              ? `并行蜂群协作 (${succeeded}/${branches.length} 路成功)`
              : "专家协同交接 (Handoff)"}
          </span>
        </div>
        <span className="font-mono text-[10.5px] text-ink-muted tabular-nums">
          {formatDurationMs(trace.duration_ms)}
        </span>
      </div>

      {branches.length === 0 ? (
        <div className="text-[11.5px] text-ink-secondary pl-5">
          {trace.output_preview || trace.input_preview || "完成委派"}
        </div>
      ) : isParallel ? (
        <div className="grid grid-cols-1 md:grid-cols-2 gap-2">
          {branches.map((b) => (
            <BranchRelayCard key={b.key} branch={b} agents={agents} />
          ))}
        </div>
      ) : (
        <BranchRelayCard branch={branches[0]} agents={agents} />
      )}
    </div>
  );
});

/** Live streaming Swarm Handoff Grid rendered inside ThinkingBanner when sub-agents run concurrently. */
export const LiveDelegationGrid = memo(function LiveDelegationGrid({
  handoffs,
  agents,
}: {
  handoffs: Array<{
    handoffStep: LiveConvStep;
    children: LiveConvStep[];
  }>;
  agents?: AgentRecord[];
}) {
  if (handoffs.length === 0) return null;

  return (
    <div
      className={
        handoffs.length > 1
          ? "grid grid-cols-1 md:grid-cols-2 gap-2 py-1"
          : "space-y-1.5 py-1"
      }
    >
      {handoffs.map(({ handoffStep, children }, idx) => {
        const isDone = handoffStep.phase === "handoff_done";
        const branch: DelegationBranchView = {
          key: handoffStep.call_id || `live-h-${idx}`,
          agentKey: handoffStep.agent_key || "agent",
          agentName: handoffStep.agent_name || handoffStep.agent_key || "专家",
          taskPreview: handoffStep.input_preview || "",
          summary: handoffStep.output_preview || handoffStep.summary || "",
          isError: handoffStep.is_error,
          durationMs: handoffStep.duration_ms || 0,
          statusLabel: handoffStep.is_error ? "异常" : "已返回",
          children: [],
          liveChildren: children,
          isRunning: !isDone,
        };
        return (
          <BranchRelayCard
            key={branch.key}
            branch={branch}
            agents={agents}
            defaultExpanded={true}
          />
        );
      })}
    </div>
  );
});
