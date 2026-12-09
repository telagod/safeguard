import { memo, useMemo, useState } from "react";
import {
  AlertTriangle,
  CheckCircle2,
  ChevronDown,
  ChevronRight,
  Compass,
  Crosshair,
  Gem,
  Play,
  RefreshCw,
  Search,
  Terminal,
} from "lucide-react";
import {
  condenseActivitySteps,
  formatDateTime,
  formatReadableAction,
  formatTimeAgo,
  getWorkerAccent,
  RISK_BADGE,
  stripMarkdownNoise,
} from "../../lib/format";
import {
  AgentRecord,
  ConversationMessage,
  ExplorationNodeItem,
  TaskActivityItem,
} from "../../types";
import { ChatMessageItem } from "./ChatMessageItem";
import {
  ComposerContextRef,
  SteerTargetInfo,
  TimelineBlock,
} from "./timelineModel";

export const UnifiedTimelineView = memo(function UnifiedTimelineView({
  blocks,
  intentById,
  currentChatAgent,
  agents = [],
  currentChatAgentKey,
  retestingFid,
  copiedSecretKey,
  expandedActivityIds,
  activityDetailCache,
  loadingActivityDetailId,
  onToggleActivityDetail,
  onInspectWorker,
  onTargetWorker,
  onAttachContext,
  onRerunBlockedIntents,
  onRetestFinding,
  onCopyPlain,
  messages = [],
  convRunning = false,
  canSyncBriefing = false,
  syncingBriefing = false,
  onSyncBriefing,
  onWithdrawMessage,
  onRewindToMessage,
}: {
  blocks: TimelineBlock[];
  intentById: Map<number, ExplorationNodeItem>;
  currentChatAgent?: AgentRecord;
  agents?: AgentRecord[];
  currentChatAgentKey: string;
  retestingFid: number | null;
  copiedSecretKey: string | null;
  expandedActivityIds: Record<string, boolean>;
  activityDetailCache: Record<number, string>;
  loadingActivityDetailId: number | null;
  onToggleActivityDetail: (rowKey: string, act: TaskActivityItem) => void;
  onInspectWorker: (workerName: string, nodeId?: number | null) => void;
  onTargetWorker: (target: SteerTargetInfo) => void;
  onAttachContext: (ctx: ComposerContextRef) => void;
  onRerunBlockedIntents: () => void;
  onRetestFinding: (fid: number) => void;
  onCopyPlain: (key: string, text: string) => void;
  messages?: ConversationMessage[];
  convRunning?: boolean;
  canSyncBriefing?: boolean;
  syncingBriefing?: boolean;
  onSyncBriefing?: () => void;
  onWithdrawMessage?: (msg: ConversationMessage) => void;
  onRewindToMessage?: (msg: ConversationMessage) => void;
}) {
  const [expandedGroupKeys, setExpandedGroupKeys] = useState<
    Record<string, boolean>
  >({});

  const messageOrderById = useMemo(() => {
    const map = new Map<number, number>();
    messages.forEach((m, idx) => map.set(m.id, idx));
    return map;
  }, [messages]);

  return (
    <>
      {blocks.map((block) => {
        if (block.kind === "message") {
          const idx = messageOrderById.get(block.message.id);
          const total = messages.length;
          const isLastMessage =
            idx !== undefined ? idx === total - 1 : false;
          const laterMessageCount =
            idx !== undefined ? Math.max(0, total - 1 - idx) : 0;
          return (
            <ChatMessageItem
              key={block.key}
              message={block.message}
              agent={currentChatAgent}
              agents={agents}
              agentFallbackName={currentChatAgentKey}
              onCopy={(txt) => onCopyPlain(`msg-${block.message.id}`, txt)}
              copied={copiedSecretKey === `msg-${block.message.id}`}
              isLastMessage={isLastMessage}
              laterMessageCount={laterMessageCount}
              convRunning={convRunning}
              canSyncBriefing={canSyncBriefing}
              syncingBriefing={syncingBriefing}
              onSyncBriefing={onSyncBriefing}
              onWithdraw={onWithdrawMessage}
              onRewindTo={onRewindToMessage}
            />
          );
        }

        if (block.kind === "steer_receipt") {
          const adopted = block.applied !== null;
          return (
            <div key={block.key} className="flex justify-end min-w-0">
              <div
                className={`max-w-[90%] sm:max-w-[80%] rounded-2xl rounded-br-md border px-3.5 py-2.5 text-xs space-y-1.5 ${
                  adopted
                    ? "border-emerald-500/35 bg-emerald-500/10 dark:bg-emerald-500/15"
                    : "border-amber-500/40 bg-amber-500/10 dark:bg-amber-500/15"
                }`}
              >
                <div className="flex items-center justify-between gap-2 flex-wrap">
                  <span className="inline-flex items-center gap-1.5 font-mono font-semibold text-ink-primary">
                    <Crosshair className="w-3.5 h-3.5 text-emerald-600 dark:text-emerald-400" />
                    <span>
                      定向纠偏 → {block.worker}
                      {block.nodeId ? ` (#${block.nodeId})` : ""}
                    </span>
                  </span>
                  <span className="text-[10.5px] text-ink-muted">
                    {formatDateTime(block.ts)}
                  </span>
                </div>
                <div className="text-[13px] text-ink-primary whitespace-pre-wrap break-words">
                  {block.instruction}
                </div>
                <div
                  className={`inline-flex items-center gap-1.5 text-[11px] font-medium ${
                    adopted
                      ? "text-emerald-700 dark:text-emerald-300"
                      : "text-amber-700 dark:text-amber-300"
                  }`}
                >
                  <span
                    className={`w-1.5 h-1.5 rounded-full ${
                      adopted ? "bg-emerald-500" : "bg-amber-500 animate-pulse"
                    }`}
                  />
                  <span>
                    {adopted
                      ? block.appliedTurn
                        ? `✓ 已于第 ${block.appliedTurn} 轮注入推理`
                        : block.applied?.summary || "✓ 已采纳并注入推理"
                      : "⏳ 已排入队列，等待本轮工具返回后注入"}
                  </span>
                </div>
              </div>
            </div>
          );
        }

        if (block.kind === "directive") {
          return (
            <div key={block.key} className="flex justify-end min-w-0">
              <div className="max-w-[90%] sm:max-w-[80%] rounded-2xl rounded-br-md border border-edge bg-subtle px-3.5 py-2.5 text-xs space-y-1">
                <div className="flex items-center justify-between gap-2 text-[11px] text-ink-muted">
                  <span className="inline-flex items-center gap-1 font-medium text-ink-secondary">
                    <Compass className="w-3.5 h-3.5" />
                    <span>战略指令 / 续跑</span>
                  </span>
                  <span>{formatDateTime(block.ts)}</span>
                </div>
                <div className="text-[13px] text-ink-primary whitespace-pre-wrap break-words">
                  {block.detail || block.headline}
                </div>
              </div>
            </div>
          );
        }

        if (block.kind === "milestone") {
          const sev = RISK_BADGE[block.severity] || RISK_BADGE.info;
          const isLive = block.liveness === "live";
          const isDead =
            block.liveness === "revoked" || block.liveness === "exhausted";
          return (
            <div
              key={block.key}
              className={`rounded-xl border p-3 text-xs flex items-center justify-between gap-2 flex-wrap ${
                isLive
                  ? "border-emerald-500/45 bg-emerald-500/[0.08] dark:bg-emerald-500/[0.12]"
                  : isDead
                  ? "border-hairline bg-subtle/40 opacity-75"
                  : "border-emerald-500/35 bg-emerald-500/5 dark:bg-emerald-500/10"
              }`}
            >
              <div className="flex items-center gap-2 min-w-0 flex-1 flex-wrap">
                {isLive ? (
                  <CheckCircle2 className="w-4 h-4 text-emerald-600 dark:text-emerald-400 shrink-0" />
                ) : (
                  <Gem className="w-4 h-4 text-emerald-600 dark:text-emerald-400 shrink-0" />
                )}
                <span
                  className={`px-1.5 py-0.5 rounded border text-[10px] shrink-0 ${sev.cls}`}
                >
                  {sev.label}
                </span>
                {block.liveness && block.liveness !== "unverified" && (
                  <span
                    className={`px-1.5 py-0.5 rounded font-mono text-[10px] font-semibold shrink-0 ${
                      isLive
                        ? "bg-emerald-500/15 text-emerald-700 dark:text-emerald-300"
                        : "bg-subtle text-ink-muted"
                    }`}
                  >
                    {block.liveness.toUpperCase()}
                    {block.valueTier ? ` · ${block.valueTier}` : ""}
                  </span>
                )}
                <span className="font-semibold text-ink-primary truncate">
                  发现 #{block.findingId} · {block.title}
                </span>
                {block.proofTrafficId && (
                  <span className="text-[10px] font-mono text-ink-muted shrink-0">
                    流量 #{block.proofTrafficId}
                  </span>
                )}
              </div>
              <div className="flex items-center gap-1.5 shrink-0">
                <button
                  type="button"
                  onClick={() => onRetestFinding(block.findingId)}
                  disabled={retestingFid === block.findingId}
                  className="sg-btn-secondary text-[11px] py-1 px-2"
                >
                  <Play className="w-3 h-3" />
                  <span>
                    {retestingFid === block.findingId ? "复测中..." : "实测复测"}
                  </span>
                </button>
                <button
                  type="button"
                  onClick={() =>
                    onAttachContext({
                      kind: "finding",
                      label: `发现 #${block.findingId} · ${block.title.slice(0, 22)}`,
                      prefixText: `围绕发现 #${block.findingId}（${block.title}）进一步深挖或串联利用：`,
                    })
                  }
                  className="sg-btn-secondary text-[11px] py-1 px-2"
                >
                  <Search className="w-3 h-3" />
                  <span>顺着深挖</span>
                </button>
              </div>
            </div>
          );
        }

        const isOpen = Boolean(expandedGroupKeys[block.key]);
        const condensedSteps = condenseActivitySteps(block.items, block.key);
        const latestStep = condensedSteps[condensedSteps.length - 1];
        const latestReadable = latestStep
          ? { badge: latestStep.badge, headline: latestStep.headline }
          : formatReadableAction(block.items[block.items.length - 1]);
        const uniqueLabels = Array.from(
          new Set(condensedSteps.map((s) => s.badge).filter(Boolean))
        ).slice(0, 3);
        const accent = getWorkerAccent(block.worker);
        const linkedIntent =
          block.nodeId != null ? intentById.get(block.nodeId) ?? null : null;

        return (
          <div
            key={block.key}
            className={`group rounded-xl border border-l-[3px] p-3 text-xs transition-colors min-w-0 ${
              block.hasError
                ? "border-rose-500/40 border-l-rose-500 bg-rose-500/5"
                : block.isAnomaly
                ? "border-amber-500/40 border-l-amber-500 bg-amber-500/5"
                : `border-hairline ${accent.borderLeft} bg-surface`
            }`}
          >
            <div className="flex items-center justify-between gap-2 flex-wrap">
              <div className="flex items-center gap-2 min-w-0 flex-wrap">
                <button
                  type="button"
                  onClick={() =>
                    setExpandedGroupKeys((prev) => ({
                      ...prev,
                      [block.key]: !isOpen,
                    }))
                  }
                  className="inline-flex items-center gap-1.5 font-mono font-semibold text-ink-primary hover:underline"
                >
                  {isOpen ? (
                    <ChevronDown className="w-3.5 h-3.5 text-ink-muted" />
                  ) : (
                    <ChevronRight className="w-3.5 h-3.5 text-ink-muted" />
                  )}
                  <span className={`w-1.5 h-1.5 rounded-full ${accent.dot}`} />
                  <span>
                    {block.worker}
                    {block.nodeId ? ` #${block.nodeId}` : ""}
                  </span>
                </button>
                <span className="text-[11px] text-ink-muted">
                  {condensedSteps.length > 1
                    ? `${condensedSteps.length} 项动作 · ${uniqueLabels.join(" / ")}`
                    : latestReadable.badge}
                </span>
                {block.hasError && (
                  <span className="inline-flex items-center gap-1 px-1.5 py-0.5 rounded bg-rose-500/12 text-rose-700 dark:text-rose-300 text-[10px] font-semibold">
                    <AlertTriangle className="w-3 h-3" />
                    <span>异常</span>
                  </span>
                )}
                {block.isAnomaly && (
                  <span className="inline-flex items-center gap-1 px-1.5 py-0.5 rounded bg-amber-500/12 text-amber-700 dark:text-amber-300 text-[10px] font-semibold">
                    <AlertTriangle className="w-3 h-3" />
                    <span>空转</span>
                  </span>
                )}
              </div>

              <div className="flex items-center gap-1.5 shrink-0">
                <span className="text-[10.5px] text-ink-muted">
                  {formatTimeAgo(block.ts)}
                </span>
                {block.nodeId && block.worker !== "planner" && (
                  <button
                    type="button"
                    onClick={() =>
                      onTargetWorker({
                        intentId: block.nodeId!,
                        worker: block.worker,
                        summary: linkedIntent?.summary || latestReadable.headline,
                      })
                    }
                    className="inline-flex items-center gap-1 px-1.5 py-0.5 rounded border border-hairline bg-subtle hover:border-emerald-500 text-[10.5px] text-ink-primary"
                    title={`纠偏 ${block.worker}`}
                  >
                    <Crosshair className="w-3 h-3 text-emerald-600 dark:text-emerald-400" />
                    <span>纠偏</span>
                  </button>
                )}
                <button
                  type="button"
                  onClick={() => onInspectWorker(block.worker, block.nodeId)}
                  className="inline-flex items-center gap-1 px-1.5 py-0.5 rounded border border-hairline bg-subtle hover:bg-hover text-[10.5px] text-ink-secondary"
                >
                  <Terminal className="w-3 h-3" />
                  <span>详情</span>
                </button>
              </div>
            </div>

            {linkedIntent?.summary && (
              <div className="mt-1 pl-4 text-[11px] font-medium text-ink-muted truncate">
                目标：{linkedIntent.summary}
              </div>
            )}

            <div className="mt-1 text-[12px] text-ink-secondary break-words pl-4">
              {stripMarkdownNoise(latestReadable.headline)}
            </div>

            {(block.isAnomaly || block.hasError) && (
              <div className="mt-2 pl-4 flex flex-wrap items-center gap-1.5">
                <button
                  type="button"
                  onClick={() =>
                    onAttachContext({
                      kind: "goal",
                      label: block.isAnomaly
                        ? "换方向追加突破点"
                        : `基于 ${block.worker} 报错调整策略`,
                      prefixText: block.isAnomaly
                        ? "当前 Planner 未产出新意图，请切换排查方向并优先深挖高价值资产："
                        : `针对 ${block.worker} 刚才的执行异常（${latestReadable.headline.slice(0, 80)}），调整指令如下：`,
                    })
                  }
                  className="sg-btn-secondary text-[11px] py-0.5 px-2"
                >
                  <Compass className="w-3 h-3" />
                  <span>指示新突破方向</span>
                </button>
                <button
                  type="button"
                  onClick={onRerunBlockedIntents}
                  className="sg-btn-secondary text-[11px] py-0.5 px-2"
                >
                  <RefreshCw className="w-3 h-3" />
                  <span>重跑阻塞意图</span>
                </button>
              </div>
            )}

            {isOpen && (
              <div className="mt-2.5 ml-1.5 pl-3 border-l border-hairline divide-y divide-hairline">
                {condensedSteps.map((cStep) => {
                  const step = cStep.primaryStep;
                  const rKey = cStep.key;
                  const cachedDetail =
                    typeof step.id === "number"
                      ? activityDetailCache[step.id]
                      : undefined;
                  const effDetail = cachedDetail ?? step.detail ?? "";
                  const hasDet = Boolean(effDetail.trim());
                  const detOpen = Boolean(expandedActivityIds[rKey]);
                  const loadingDet =
                    typeof step.id === "number" &&
                    loadingActivityDetailId === step.id;
                  return (
                    <div
                      key={rKey}
                      className="py-1.5 first:pt-0.5 last:pb-0 space-y-1.5"
                    >
                      <div className="flex items-start justify-between gap-3">
                        <div className="flex items-start gap-2 min-w-0 flex-1">
                          <span
                            className={`mt-1.5 w-1.5 h-1.5 rounded-full shrink-0 ${
                              cStep.isError
                                ? "bg-rose-500"
                                : "bg-emerald-500/75"
                            }`}
                          />
                          <div className="min-w-0 text-[12px] leading-relaxed">
                            <span className="font-medium text-ink-primary mr-1.5">
                              {cStep.badge}
                            </span>
                            <span className="text-ink-secondary break-words">
                              {cStep.headline}
                            </span>
                          </div>
                        </div>
                        <div className="flex items-center gap-2 shrink-0 text-[10.5px] text-ink-muted pt-0.5">
                          <span>{formatTimeAgo(cStep.ts)}</span>
                          {hasDet && (
                            <button
                              type="button"
                              onClick={() => onToggleActivityDetail(rKey, step)}
                              className="text-ink-secondary hover:text-ink-primary hover:underline"
                            >
                              {loadingDet
                                ? "加载..."
                                : detOpen
                                ? "收起"
                                : "原始输出"}
                            </button>
                          )}
                        </div>
                      </div>
                      {detOpen && hasDet && (
                        <pre className="ml-3.5 p-2.5 rounded-lg bg-code text-[#F2EFE9] border border-white/10 font-mono text-[10.5px] whitespace-pre-wrap break-all overflow-x-auto max-h-56">
                          {loadingDet && cachedDetail === undefined
                            ? "正在加载完整输出..."
                            : effDetail}
                        </pre>
                      )}
                    </div>
                  );
                })}
              </div>
            )}
          </div>
        );
      })}
    </>
  );
});
