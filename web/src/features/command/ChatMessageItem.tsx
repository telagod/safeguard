import { memo, useEffect, useMemo, useState } from "react";
import {
  AlertCircle,
  Check,
  CheckCircle2,
  ChevronDown,
  ChevronRight,
  Copy,
  GitBranch,
  History,
  Loader2,
  RefreshCw,
  Square,
  Terminal,
  Undo2,
} from "lucide-react";
import { AgentAvatar } from "../../components/AgentAvatar";
import { MarkdownContent } from "../../components/MarkdownContent";
import {
  extractActivityTargetPreview,
  formatDateTime,
  formatDurationMs,
  formatElapsedSec,
  summarizeToolTrace,
  toolDisplayLabel,
} from "../../lib/format";
import { ConvSendingMeta } from "../../stores/commandStore";
import { AgentRecord, ConversationMessage, LiveConvStep, ToolTraceEntry } from "../../types";
import {
  DelegationTreeCard,
  extractDelegationBranches,
  isDelegationToolName,
  LiveDelegationGrid,
} from "./DelegationTreeCard";

function buildGroupedTraceSummary(traces: ToolTraceEntry[]): string {
  const counts = new Map<string, number>();
  for (const tr of traces) {
    const label = toolDisplayLabel(tr.tool, "tool_result");
    counts.set(label, (counts.get(label) ?? 0) + 1);
  }
  const entries = Array.from(counts.entries()).sort((a, b) => b[1] - a[1]);
  const top = entries.slice(0, 3).map(([label, n]) => (n > 1 ? `${label} ×${n}` : label));
  return entries.length > 3 ? `${top.join(" · ")} 等` : top.join(" · ");
}

function extractCollaborators(traces: ToolTraceEntry[]): string[] {
  const names = new Set<string>();
  traces.forEach((tr, idx) => {
    if (!isDelegationToolName(tr.tool)) return;
    for (const b of extractDelegationBranches(tr, idx)) {
      if (b.agentKey) names.add(b.agentKey);
    }
  });
  return Array.from(names);
}

function RawPayloadDrawer({
  inputPreview,
  outputPreview,
}: {
  inputPreview?: string;
  outputPreview?: string;
}) {
  if (!inputPreview && !outputPreview) return null;
  return (
    <div className="ml-5 mt-1 p-2 rounded-lg bg-code text-[#F2EFE9] border border-white/10 font-mono text-[10.5px] space-y-1.5 max-h-48 overflow-y-auto">
      {inputPreview && (
        <div className="text-slate-400 break-all">IN: {inputPreview}</div>
      )}
      {outputPreview && (
        <div className="whitespace-pre-wrap break-all">OUT: {outputPreview}</div>
      )}
    </div>
  );
}

export const ChatMessageItem = memo(function ChatMessageItem({
  message,
  agent,
  agents,
  agentFallbackName,
  onCopy,
  copied,
  isLastMessage = false,
  laterMessageCount = 0,
  convRunning = false,
  canSyncBriefing = false,
  syncingBriefing = false,
  onSyncBriefing,
  onWithdraw,
  onRewindTo,
}: {
  message: ConversationMessage;
  agent?: AgentRecord;
  agents?: AgentRecord[];
  agentFallbackName: string;
  onCopy: (content: string) => void;
  copied: boolean;
  isLastMessage?: boolean;
  laterMessageCount?: number;
  convRunning?: boolean;
  canSyncBriefing?: boolean;
  syncingBriefing?: boolean;
  onSyncBriefing?: () => void;
  onWithdraw?: (msg: ConversationMessage) => void;
  onRewindTo?: (msg: ConversationMessage) => void;
}) {
  const [traceOpen, setTraceOpen] = useState(false);
  const [errorsOnly, setErrorsOnly] = useState(false);
  const [rawTraceIdx, setRawTraceIdx] = useState<Record<number, boolean>>({});
  const isUser = message.role === "user";

  const traces = message.tool_calls || [];
  const totalMs = useMemo(
    () => traces.reduce((sum, t) => sum + (t.duration_ms || 0), 0),
    [traces]
  );
  const errorCount = useMemo(
    () => traces.filter((t) => t.is_error).length,
    [traces]
  );
  const groupedSummary = useMemo(
    () => (traces.length > 0 ? buildGroupedTraceSummary(traces) : ""),
    [traces]
  );
  const collaborators = useMemo(
    () => (traces.length > 0 ? extractCollaborators(traces) : []),
    [traces]
  );
  const syncReceipts = useMemo(() => {
    const items: Array<{
      key: string;
      findingId?: number;
      liveness?: string;
      valueTier?: string;
      quotaSummary?: string;
      relatedCount?: number;
      reportRevision?: number;
      changeSummary?: string;
    }> = [];
    traces.forEach((tr, idx) => {
      if (
        tr.is_error ||
        (tr.tool !== "update_finding_intel" && tr.tool !== "sync_task_briefing")
      ) {
        return;
      }
      let parsed: Record<string, unknown> = {};
      try {
        if (tr.output_preview && tr.output_preview.trim().startsWith("{")) {
          parsed = JSON.parse(tr.output_preview) as Record<string, unknown>;
        }
      } catch {
        parsed = {};
      }
      items.push({
        key: `${tr.tool}-${idx}`,
        findingId:
          typeof parsed.finding_id === "number" ? parsed.finding_id : undefined,
        liveness:
          typeof parsed.liveness === "string" ? parsed.liveness : undefined,
        valueTier:
          typeof parsed.value_tier === "string" ? parsed.value_tier : undefined,
        quotaSummary:
          typeof parsed.quota_summary === "string"
            ? parsed.quota_summary
            : undefined,
        relatedCount:
          typeof parsed.related_resources_count === "number"
            ? parsed.related_resources_count
            : undefined,
        reportRevision:
          typeof parsed.report_revision === "number"
            ? parsed.report_revision
            : typeof parsed.revision === "number"
            ? parsed.revision
            : undefined,
        changeSummary:
          typeof parsed.change_summary === "string"
            ? parsed.change_summary
            : typeof parsed.capability_summary === "string"
            ? parsed.capability_summary
            : tr.output_preview
            ? tr.output_preview.slice(0, 140)
            : undefined,
      });
    });
    return items;
  }, [traces]);

  if (isUser) {
    const canRollback = message.id > 0 && Boolean(onWithdraw);
    return (
      <div className="flex flex-col items-end min-w-0 group">
        <div className="max-w-[85%] sm:max-w-[78%] rounded-2xl rounded-br-md px-4 py-2.5 bg-subtle text-ink-primary text-[14px] leading-relaxed whitespace-pre-wrap break-words">
          {message.content}
        </div>
        <div className="flex items-center gap-2 mt-1 px-1">
          <div className="opacity-0 group-hover:opacity-100 focus-within:opacity-100 inline-flex items-center gap-1 transition-opacity">
            <button
              type="button"
              onClick={() => onCopy(message.content)}
              className="inline-flex items-center gap-1 px-1.5 py-0.5 rounded text-[11px] text-ink-muted hover:text-ink-primary hover:bg-subtle transition-colors"
              title="复制消息"
            >
              {copied ? (
                <>
                  <Check className="w-3 h-3 text-emerald-500" />
                  <span>已复制</span>
                </>
              ) : (
                <>
                  <Copy className="w-3 h-3" />
                  <span>复制</span>
                </>
              )}
            </button>
            {canRollback && onWithdraw && (
              <button
                type="button"
                onClick={() => onWithdraw(message)}
                className="inline-flex items-center gap-1 px-1.5 py-0.5 rounded text-[11px] text-ink-muted hover:text-amber-700 dark:hover:text-amber-300 hover:bg-amber-500/10 transition-colors"
                title="撤回该消息及后续对话并还原到输入框"
              >
                {laterMessageCount > 1 ? (
                  <>
                    <History className="w-3 h-3" />
                    <span>回溯并撤回</span>
                  </>
                ) : (
                  <>
                    <Undo2 className="w-3 h-3" />
                    <span>撤回</span>
                  </>
                )}
              </button>
            )}
          </div>
          <span className="text-[10.5px] text-ink-muted">
            {formatDateTime(message.created_at)}
          </span>
        </div>
      </div>
    );
  }

  const delegationTraces = useMemo(
    () =>
      traces
        .map((tr, origIdx) => ({ tr, origIdx }))
        .filter(({ tr }) => isDelegationToolName(tr.tool)),
    [traces]
  );

  const visibleTraces =
    errorsOnly && errorCount > 0
      ? traces
          .map((tr, origIdx) => ({ tr, origIdx }))
          .filter(({ tr }) => tr.is_error)
      : traces.map((tr, origIdx) => ({ tr, origIdx }));

  return (
    <div className="w-full space-y-2.5 min-w-0 group">
      <div className="flex items-center justify-between gap-2">
        <div className="flex items-center gap-2 min-w-0">
          <AgentAvatar
            avatar={agent?.avatar}
            color={agent?.color}
            size="sm"
          />
          <span className="text-xs font-semibold text-ink-primary truncate">
            {agent?.name || agentFallbackName}
          </span>
          <span className="text-[11px] text-ink-muted shrink-0">
            {formatDateTime(message.created_at)}
          </span>
        </div>
        <div className="flex items-center gap-1 opacity-0 group-hover:opacity-100 focus-within:opacity-100 transition-opacity shrink-0">
          {message.id > 0 && onRewindTo && (!isLastMessage || convRunning) && (
            <button
              type="button"
              onClick={() => onRewindTo(message)}
              className="inline-flex items-center gap-1 px-2 py-0.5 rounded text-[11px] text-ink-muted hover:text-amber-700 dark:hover:text-amber-300 hover:bg-amber-500/10 transition-colors"
              title="保留到此条回复，清除其后所有消息"
            >
              <History className="w-3 h-3" />
              <span>回溯到此</span>
            </button>
          )}
          {message.id > 0 && onWithdraw && (
            <button
              type="button"
              onClick={() => onWithdraw(message)}
              className="inline-flex items-center gap-1 px-2 py-0.5 rounded text-[11px] text-ink-muted hover:text-rose-600 dark:hover:text-rose-400 hover:bg-rose-500/10 transition-colors"
              title="撤回此条回复及其后续消息"
            >
              <Undo2 className="w-3 h-3" />
              <span>撤回回复</span>
            </button>
          )}
          <button
            type="button"
            onClick={() => onCopy(message.content)}
            className="inline-flex items-center gap-1 px-2 py-0.5 rounded text-[11px] text-ink-muted hover:text-ink-primary hover:bg-subtle transition-colors"
            title="复制回复"
          >
            {copied ? (
              <>
                <Check className="w-3 h-3 text-emerald-500" />
                <span>已复制</span>
              </>
            ) : (
              <>
                <Copy className="w-3 h-3" />
                <span>复制</span>
              </>
            )}
          </button>
        </div>
      </div>

      {traces.length > 0 && (
        <div className="space-y-1.5">
          <button
            type="button"
            onClick={() => setTraceOpen((o) => !o)}
            className="inline-flex items-center gap-1.5 py-0.5 text-left text-[12px] text-ink-secondary hover:text-ink-primary transition-colors flex-wrap"
          >
            {traceOpen ? (
              <ChevronDown className="w-3.5 h-3.5 text-ink-muted shrink-0" />
            ) : (
              <ChevronRight className="w-3.5 h-3.5 text-ink-muted shrink-0" />
            )}
            <Terminal className="w-3.5 h-3.5 text-ink-muted shrink-0" />
            <span>
              已执行 {traces.length} 步{groupedSummary ? ` · ${groupedSummary}` : ""}
            </span>
            {collaborators.length > 0 && (
              <span
                className="inline-flex items-center gap-1 px-1.5 py-0.5 rounded bg-cyan-500/10 text-cyan-700 dark:text-cyan-300 text-[11px] font-medium"
                title={`协作专家：${collaborators.map((c) => `@${c}`).join("、")}`}
              >
                <GitBranch className="w-3 h-3" />
                <span>联动 {collaborators.length} 位专家</span>
              </span>
            )}
            <span className="text-ink-muted tabular-nums">
              · {formatDurationMs(totalMs)}
            </span>
            {errorCount > 0 && (
              <span className="text-amber-700 dark:text-amber-300 font-medium">
                · {errorCount} 项异常
              </span>
            )}
          </button>

          {traceOpen && (
            <div className="space-y-1.5 pl-1.5">
              {errorCount > 0 && traces.length > 5 && (
                <div className="flex items-center gap-2 pl-3 text-[11px]">
                  <button
                    type="button"
                    onClick={() => setErrorsOnly(false)}
                    className={`px-2 py-0.5 rounded-md transition-colors ${
                      !errorsOnly
                        ? "bg-subtle text-ink-primary font-medium"
                        : "text-ink-muted hover:text-ink-primary"
                    }`}
                  >
                    全部 ({traces.length})
                  </button>
                  <button
                    type="button"
                    onClick={() => setErrorsOnly(true)}
                    className={`px-2 py-0.5 rounded-md transition-colors ${
                      errorsOnly
                        ? "bg-amber-500/15 text-amber-700 dark:text-amber-300 font-medium"
                        : "text-ink-muted hover:text-ink-primary"
                    }`}
                  >
                    仅看异常 ({errorCount})
                  </button>
                </div>
              )}

              <div className="border-l border-hairline pl-3 max-h-[420px] overflow-y-auto pr-1 divide-y divide-hairline/70">
                {visibleTraces.map(({ tr, origIdx }) => {
                  if (isDelegationToolName(tr.tool)) {
                    return (
                      <DelegationTreeCard
                        key={origIdx}
                        trace={tr}
                        index={origIdx}
                        agents={agents}
                      />
                    );
                  }
                  const { label, summary } = summarizeToolTrace(
                    tr.tool,
                    tr.input_preview,
                    tr.output_preview,
                    tr.is_error
                  );
                  const rawOpen = Boolean(rawTraceIdx[origIdx]);
                  const hasRaw = Boolean(tr.input_preview || tr.output_preview);
                  return (
                    <div
                      key={origIdx}
                      className="py-1.5 first:pt-0.5 last:pb-0 text-xs space-y-1 min-w-0"
                    >
                      <div className="flex items-start justify-between gap-2">
                        <div className="flex items-start gap-1.5 min-w-0 flex-1">
                          {tr.is_error ? (
                            <AlertCircle className="w-3.5 h-3.5 text-amber-600 dark:text-amber-400 mt-0.5 shrink-0" />
                          ) : (
                            <Check className="w-3.5 h-3.5 text-emerald-600/80 dark:text-emerald-400/80 mt-0.5 shrink-0" />
                          )}
                          <div className="min-w-0 text-[12px] leading-relaxed">
                            <span
                              className={`font-medium mr-1.5 ${
                                tr.is_error
                                  ? "text-amber-700 dark:text-amber-300"
                                  : "text-ink-primary"
                              }`}
                            >
                              {label}
                            </span>
                            <span className="text-ink-secondary break-words">
                              {summary}
                            </span>
                          </div>
                        </div>
                        <div className="flex items-center gap-2 shrink-0 text-[10.5px] text-ink-muted tabular-nums pt-0.5">
                          <span>{formatDurationMs(tr.duration_ms)}</span>
                          {hasRaw && (
                            <button
                              type="button"
                              onClick={() =>
                                setRawTraceIdx((p) => ({
                                  ...p,
                                  [origIdx]: !rawOpen,
                                }))
                              }
                              className="text-ink-secondary hover:text-ink-primary hover:underline"
                            >
                              {rawOpen ? "收起" : "载荷"}
                            </button>
                          )}
                        </div>
                      </div>
                      {rawOpen && (
                        <RawPayloadDrawer
                          inputPreview={tr.input_preview}
                          outputPreview={tr.output_preview}
                        />
                      )}
                    </div>
                  );
                })}
              </div>
            </div>
          )}

          {/* Always surface specialist handoff summary cards cleanly even when raw trace is collapsed */}
          {!traceOpen && delegationTraces.length > 0 && (
            <div className="pl-2 space-y-1.5">
              {delegationTraces.map(({ tr, origIdx }) => (
                <DelegationTreeCard
                  key={`summary-del-${origIdx}`}
                  trace={tr}
                  index={origIdx}
                  agents={agents}
                />
              ))}
            </div>
          )}
        </div>
      )}

      <div className="pl-0.5 min-w-0">
        <MarkdownContent content={message.content} />
      </div>

      {syncReceipts.length > 0 && (
        <div className="rounded-xl border border-emerald-500/35 bg-emerald-500/[0.08] dark:bg-emerald-500/[0.12] px-3 py-2 text-xs space-y-1">
          {syncReceipts.map((rc) => (
            <div
              key={rc.key}
              className="flex items-center justify-between gap-2 flex-wrap"
            >
              <div className="flex items-center gap-1.5 min-w-0 flex-wrap text-emerald-800 dark:text-emerald-200 font-medium">
                <CheckCircle2 className="w-3.5 h-3.5 text-emerald-600 dark:text-emerald-400 shrink-0" />
                <span>状态已回写同步</span>
                {rc.findingId && (
                  <span className="font-mono px-1.5 py-0.5 rounded bg-surface/80 border border-emerald-500/25 text-[10.5px]">
                    #{rc.findingId}
                    {rc.liveness ? ` · ${rc.liveness.toUpperCase()}` : ""}
                    {rc.valueTier ? ` · ${rc.valueTier}` : ""}
                  </span>
                )}
                {rc.relatedCount != null && rc.relatedCount > 0 && (
                  <span className="font-mono px-1.5 py-0.5 rounded bg-surface/80 border border-emerald-500/25 text-[10.5px]">
                    {rc.relatedCount} 关联资源
                  </span>
                )}
                {rc.reportRevision && (
                  <span className="font-mono px-1.5 py-0.5 rounded bg-emerald-600 text-white text-[10.5px]">
                    主简报 v{rc.reportRevision}
                  </span>
                )}
              </div>
              {(rc.quotaSummary || rc.changeSummary) && (
                <span className="text-[11px] text-emerald-700/90 dark:text-emerald-300/90 truncate max-w-full">
                  {rc.quotaSummary || rc.changeSummary}
                </span>
              )}
            </div>
          ))}
        </div>
      )}

      {isLastMessage &&
        canSyncBriefing &&
        syncReceipts.length === 0 &&
        !convRunning &&
        onSyncBriefing &&
        message.id > 0 && (
          <div className="pt-0.5">
            <button
              type="button"
              disabled={syncingBriefing}
              onClick={onSyncBriefing}
              className="inline-flex items-center gap-1.5 px-2.5 py-1 rounded-lg border border-hairline bg-surface hover:border-emerald-500/45 hover:bg-emerald-500/8 text-[11px] font-medium text-ink-secondary hover:text-emerald-700 dark:hover:text-emerald-300 transition-colors"
            >
              <RefreshCw
                className={`w-3 h-3 ${syncingBriefing ? "animate-spin" : ""}`}
              />
              <span>
                {syncingBriefing
                  ? "正在同步战果与主简报..."
                  : "同步本轮结论至战果与主简报"}
              </span>
            </button>
          </div>
        )}
    </div>
  );
});

export const ThinkingBanner = memo(function ThinkingBanner({
  agent,
  agents,
  agentFallbackName,
  startedAt,
  sendingMeta,
  onStop,
}: {
  agent?: AgentRecord;
  agents?: AgentRecord[];
  agentFallbackName: string;
  startedAt: number | null;
  sendingMeta?: ConvSendingMeta | null;
  onStop?: () => void;
}) {
  const effStartedAt = sendingMeta?.startedAt ?? startedAt;
  const [elapsedSec, setElapsedSec] = useState(() =>
    effStartedAt ? Math.max(0, Math.floor((Date.now() - effStartedAt) / 1000)) : 0
  );
  const [showAllSteps, setShowAllSteps] = useState(false);
  const [rawStepIdx, setRawStepIdx] = useState<Record<number, boolean>>({});

  useEffect(() => {
    if (!effStartedAt) {
      setElapsedSec(0);
      return;
    }
    const tick = () =>
      setElapsedSec(Math.max(0, Math.floor((Date.now() - effStartedAt) / 1000)));
    tick();
    const timer = window.setInterval(tick, 1000);
    return () => window.clearInterval(timer);
  }, [effStartedAt]);

  const steps = useMemo(
    () => (sendingMeta?.steps ?? []).filter((s) => s.phase !== "thinking"),
    [sendingMeta?.steps]
  );
  const rootAgentKey = agent?.key || sendingMeta?.agentKey || agentFallbackName;

  const activeTool = useMemo(() => {
    for (let i = steps.length - 1; i >= 0; i--) {
      if (steps[i].phase === "tool_start" || steps[i].phase === "handoff_start") {
        return steps[i];
      }
    }
    return null;
  }, [steps]);

  const completedTools = useMemo(
    () => steps.filter((s) => s.phase === "tool_done").length,
    [steps]
  );

  const statusText = sendingMeta?.stopping
    ? "正在停止..."
    : activeTool?.phase === "handoff_start"
    ? `委派协作 @${activeTool.agent_key || "专家"} 执行中...`
    : activeTool
    ? `正在执行 ${toolDisplayLabel(activeTool.tool, "tool_use")}${
        activeTool.agent_key && activeTool.agent_key !== rootAgentKey
          ? ` (@${activeTool.agent_key})`
          : ""
      }...`
    : sendingMeta?.phase === "synthesizing"
    ? "正在汇总实测结果并生成最终结论..."
    : sendingMeta?.phase === "thought"
    ? "继续分析并规划下一步..."
    : "思考并分析上下文中...";

  const rootSteps = useMemo(() => {
    const handoffMap = new Map<
      string,
      { handoffStep: LiveConvStep; children: LiveConvStep[] }
    >();
    for (const s of steps) {
      if ((s.phase === "handoff_start" || s.phase === "handoff_done") && s.call_id) {
        handoffMap.set(s.call_id, { handoffStep: s, children: [] });
      }
    }
    const top: LiveConvStep[] = [];
    for (const s of steps) {
      if (s.phase !== "handoff_start" && s.phase !== "handoff_done" && s.parent_call_id && handoffMap.has(s.parent_call_id)) {
        handoffMap.get(s.parent_call_id)!.children.push(s);
      } else {
        top.push(s);
      }
    }
    const activeHandoffs = Array.from(handoffMap.values());
    return { top, activeHandoffs };
  }, [steps]);

  const foldedCount = rootSteps.top.length > 4 && !showAllSteps ? rootSteps.top.length - 3 : 0;
  const visibleSteps = foldedCount > 0 ? rootSteps.top.slice(-3) : rootSteps.top;
  const startIndex = foldedCount > 0 ? rootSteps.top.length - 3 : 0;

  return (
    <div className="w-full space-y-2 min-w-0">
      <div className="flex items-center justify-between gap-2 text-xs">
        <div className="flex items-center gap-2 min-w-0">
          <AgentAvatar
            avatar={agent?.avatar}
            color={agent?.color}
            size="sm"
          />
          <span className="font-semibold text-ink-primary truncate">
            {agent?.name || agentFallbackName}
          </span>
          <span className="inline-flex items-center gap-1.5 text-ink-secondary min-w-0">
            <Loader2 className="w-3.5 h-3.5 animate-spin text-emerald-600 dark:text-emerald-400 shrink-0" />
            <span className="truncate">{statusText}</span>
          </span>
        </div>

        <div className="flex items-center gap-2 shrink-0">
          {completedTools > 0 ? (
            <span className="text-[11px] font-mono tabular-nums text-ink-muted">
              {completedTools} 步
            </span>
          ) : sendingMeta?.turn && sendingMeta.turn > 1 ? (
            <span className="text-[11px] font-mono tabular-nums text-ink-muted">
              第 {sendingMeta.turn} 轮
            </span>
          ) : null}
          <span className="text-[11px] font-mono tabular-nums text-ink-muted">
            {effStartedAt ? formatElapsedSec(elapsedSec) : "同步中"}
          </span>
          {onStop && (
            <button
              type="button"
              disabled={Boolean(sendingMeta?.stopping)}
              onClick={onStop}
              className="inline-flex items-center gap-1 px-2 py-0.5 rounded-md border border-hairline bg-surface hover:bg-subtle text-[11px] text-ink-secondary hover:text-ink-primary disabled:opacity-50 transition-colors"
              title="停止当前执行"
            >
              <Square className="w-2.5 h-2.5 fill-current" />
              <span>{sendingMeta?.stopping ? "停止中" : "停止"}</span>
            </button>
          )}
        </div>
      </div>

      {steps.length > 0 && (
        <div className="pl-2 space-y-1.5">
          {rootSteps.activeHandoffs.length > 0 && (
            <LiveDelegationGrid handoffs={rootSteps.activeHandoffs} agents={agents} />
          )}

          {rootSteps.top.length > 4 && (
            <button
              type="button"
              onClick={() => setShowAllSteps((v) => !v)}
              className="inline-flex items-center gap-1 text-[11.5px] text-ink-muted hover:text-ink-primary pl-2 transition-colors"
            >
              {showAllSteps ? (
                <>
                  <ChevronDown className="w-3 h-3" />
                  <span>收起早期步骤（保留最近 3 步）</span>
                </>
              ) : (
                <>
                  <ChevronRight className="w-3 h-3" />
                  <span>已折叠前 {foldedCount} 步过程 · 展开全部 {rootSteps.top.length} 步</span>
                </>
              )}
            </button>
          )}

          <div
            className={`border-l border-hairline pl-3 space-y-1.5 ${
              showAllSteps && visibleSteps.length > 8
                ? "max-h-[300px] overflow-y-auto pr-1"
                : ""
            }`}
          >
            {visibleSteps.map((st, idx) => {
              const globalIdx = startIndex + idx;
              const rawOpen = Boolean(rawStepIdx[globalIdx]);
              const isSubAgent = Boolean(st.agent_key && st.agent_key !== rootAgentKey);

              if (st.phase === "handoff_start") {
                return (
                  <div
                    key={globalIdx}
                    className="flex items-start gap-1.5 text-[12px] text-cyan-700 dark:text-cyan-300"
                  >
                    <Loader2 className="w-3.5 h-3.5 animate-spin mt-0.5 shrink-0" />
                    <GitBranch className="w-3.5 h-3.5 mt-0.5 shrink-0" />
                    <div className="min-w-0 leading-relaxed">
                      <span className="font-mono font-semibold mr-1.5">
                        委派 → @{st.agent_key || "专家"}
                      </span>
                      <span className="text-ink-secondary break-words">
                        {st.summary}
                      </span>
                    </div>
                  </div>
                );
              }

              if (st.phase === "handoff_done") {
                return (
                  <div
                    key={globalIdx}
                    className="flex items-start justify-between gap-2 text-[12px]"
                  >
                    <div className="flex items-start gap-1.5 min-w-0 flex-1">
                      <GitBranch
                        className={`w-3.5 h-3.5 mt-0.5 shrink-0 ${
                          st.is_error
                            ? "text-amber-600 dark:text-amber-400"
                            : "text-cyan-600 dark:text-cyan-400"
                        }`}
                      />
                      <div className="min-w-0 leading-relaxed">
                        <span
                          className={`font-mono font-semibold mr-1.5 ${
                            st.is_error
                              ? "text-amber-700 dark:text-amber-300"
                              : "text-cyan-700 dark:text-cyan-300"
                          }`}
                        >
                          @{st.agent_key || "专家"} 已返回
                        </span>
                        <span className="text-ink-secondary break-words">
                          {st.summary}
                        </span>
                      </div>
                    </div>
                    <span className="text-[10.5px] text-ink-muted tabular-nums shrink-0 pt-0.5">
                      {formatDurationMs(st.duration_ms)}
                    </span>
                  </div>
                );
              }

              if (st.phase === "thought") {
                return (
                  <div
                    key={globalIdx}
                    className="text-[11.5px] text-ink-muted leading-relaxed pl-0.5 break-words line-clamp-2"
                  >
                    {isSubAgent && (
                      <span className="font-mono text-[10.5px] px-1 py-0.5 mr-1.5 rounded bg-cyan-500/10 text-cyan-700 dark:text-cyan-300">
                        @{st.agent_key}
                      </span>
                    )}
                    · {st.summary}
                  </div>
                );
              }

              if (st.phase === "synthesizing") {
                return (
                  <div
                    key={globalIdx}
                    className="flex items-center gap-1.5 text-[12px] text-emerald-700 dark:text-emerald-300"
                  >
                    <Loader2 className="w-3.5 h-3.5 animate-spin shrink-0" />
                    {isSubAgent && (
                      <span className="font-mono text-[10.5px] px-1 py-0.5 rounded bg-cyan-500/10 text-cyan-700 dark:text-cyan-300">
                        @{st.agent_key}
                      </span>
                    )}
                    <span>{st.summary || "正在汇总实测结果并生成最终结论..."}</span>
                  </div>
                );
              }

              if (st.phase === "tool_start") {
                const targetPreview = extractActivityTargetPreview(st.input_preview);
                const hasRaw = Boolean(st.input_preview);
                return (
                  <div key={globalIdx} className="text-xs space-y-1 min-w-0">
                    <div className="flex items-start justify-between gap-2">
                      <div className="flex items-start gap-1.5 min-w-0 flex-1">
                        <Loader2 className="w-3.5 h-3.5 animate-spin text-emerald-600 dark:text-emerald-400 mt-0.5 shrink-0" />
                        <div className="min-w-0 text-[12px] leading-relaxed">
                          {isSubAgent && (
                            <span className="font-mono text-[10.5px] px-1 py-0.5 mr-1.5 rounded bg-cyan-500/10 text-cyan-700 dark:text-cyan-300">
                              @{st.agent_key}
                            </span>
                          )}
                          <span className="font-medium text-ink-primary mr-1.5">
                            {toolDisplayLabel(st.tool, "tool_use")}
                          </span>
                          {targetPreview && (
                            <span className="text-ink-secondary font-mono text-[11px] break-all">
                              {targetPreview}
                            </span>
                          )}
                        </div>
                      </div>
                      <div className="flex items-center gap-2 shrink-0 text-[10.5px] text-ink-muted pt-0.5">
                        <span>运行中</span>
                        {hasRaw && (
                          <button
                            type="button"
                            onClick={() =>
                              setRawStepIdx((p) => ({
                                ...p,
                                [globalIdx]: !rawOpen,
                              }))
                            }
                            className="hover:text-ink-primary hover:underline"
                          >
                            {rawOpen ? "收起" : "参数"}
                          </button>
                        )}
                      </div>
                    </div>
                    {rawOpen && (
                      <RawPayloadDrawer inputPreview={st.input_preview} />
                    )}
                  </div>
                );
              }

              const { label, summary } = summarizeToolTrace(
                st.tool,
                st.input_preview,
                st.output_preview,
                st.is_error
              );
              const hasRaw = Boolean(st.input_preview || st.output_preview);
              return (
                <div key={globalIdx} className="text-xs space-y-1 min-w-0">
                  <div className="flex items-start justify-between gap-2">
                    <div className="flex items-start gap-1.5 min-w-0 flex-1">
                      {st.is_error ? (
                        <AlertCircle className="w-3.5 h-3.5 text-amber-600 dark:text-amber-400 mt-0.5 shrink-0" />
                      ) : (
                        <Check className="w-3.5 h-3.5 text-emerald-600/80 dark:text-emerald-400/80 mt-0.5 shrink-0" />
                      )}
                      <div className="min-w-0 text-[12px] leading-relaxed">
                        {isSubAgent && (
                          <span className="font-mono text-[10.5px] px-1 py-0.5 mr-1.5 rounded bg-cyan-500/10 text-cyan-700 dark:text-cyan-300">
                            @{st.agent_key}
                          </span>
                        )}
                        <span
                          className={`font-medium mr-1.5 ${
                            st.is_error
                              ? "text-amber-700 dark:text-amber-300"
                              : "text-ink-primary"
                          }`}
                        >
                          {label}
                        </span>
                        <span className="text-ink-secondary break-words">
                          {summary}
                        </span>
                      </div>
                    </div>
                    <div className="flex items-center gap-2 shrink-0 text-[10.5px] text-ink-muted tabular-nums pt-0.5">
                      <span>{formatDurationMs(st.duration_ms)}</span>
                      {hasRaw && (
                        <button
                          type="button"
                          onClick={() =>
                            setRawStepIdx((p) => ({
                              ...p,
                              [globalIdx]: !rawOpen,
                            }))
                          }
                          className="hover:text-ink-primary hover:underline"
                        >
                          {rawOpen ? "收起" : "载荷"}
                        </button>
                      )}
                    </div>
                  </div>
                  {rawOpen && (
                    <RawPayloadDrawer
                      inputPreview={st.input_preview}
                      outputPreview={st.output_preview}
                    />
                  )}
                </div>
              );
            })}
          </div>
        </div>
      )}
    </div>
  );
});
