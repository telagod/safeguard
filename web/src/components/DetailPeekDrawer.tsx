import { FormEvent, memo, useCallback, useEffect, useMemo, useRef, useState } from "react";
import {
  ChevronDown,
  ChevronRight,
  Crosshair,
  ListChecks,
  Plus,
  RefreshCw,
  RotateCcw,
  Shield,
  Square,
  X,
} from "lucide-react";
import { api } from "../lib/api";
import { condenseActivitySteps, formatTimeAgo, getWorkerAccent } from "../lib/format";
import {
  ExplorationNodeItem,
  TaskActivityItem,
  TaskConstraintItem,
} from "../types";
import { SteerTargetInfo } from "./SwarmPulseStrip";

export type PeekDrawerState =
  | {
      mode: "worker";
      workerName: string;
      intentId: number | null;
      intent?: ExplorationNodeItem | null;
    }
  | {
      mode: "goals";
    };

export const DetailPeekDrawer = memo(function DetailPeekDrawer({
  taskId,
  peek,
  onChangePeek,
  onClose,
  allActivities,
  intents,
  goals,
  constraints,
  activityDetailCache,
  loadingActivityDetailId,
  onToggleActivityDetail,
  onTargetWorker,
  onRerunIntent,
  onStopIntent,
  onRerunBlockedIntents,
  newGoalText,
  onNewGoalTextChange,
  addingGoal,
  onAddGoalAndRevive,
}: {
  taskId: number;
  peek: PeekDrawerState;
  onChangePeek: (next: PeekDrawerState) => void;
  onClose: () => void;
  allActivities: TaskActivityItem[];
  intents: ExplorationNodeItem[];
  goals: ExplorationNodeItem[];
  constraints: TaskConstraintItem[];
  activityDetailCache: Record<number, string>;
  loadingActivityDetailId: number | null;
  onToggleActivityDetail: (rowKey: string, act: TaskActivityItem) => void;
  onTargetWorker: (target: SteerTargetInfo) => void;
  onRerunIntent: (intentId: number) => void;
  onStopIntent: (intentId: number) => void;
  onRerunBlockedIntents: () => void;
  newGoalText: string;
  onNewGoalTextChange: (txt: string) => void;
  addingGoal: boolean;
  onAddGoalAndRevive: (e: FormEvent) => void;
}) {
  const [traceItems, setTraceItems] = useState<TaskActivityItem[]>([]);
  const [loadingTrace, setLoadingTrace] = useState(false);
  const [expandedTraceIds, setExpandedTraceIds] = useState<Record<string, boolean>>({});
  const [intentFilter, setIntentFilter] = useState<
    "all" | "running" | "open" | "blocked" | "done"
  >("all");

  const focusedIntent = useMemo(() => {
    if (peek.mode !== "worker") return null;
    if (peek.intentId) {
      return intents.find((i) => i.id === peek.intentId) ?? peek.intent ?? null;
    }
    return peek.intent ?? null;
  }, [peek, intents]);

  const traceAbortRef = useRef<AbortController | null>(null);

  const fetchTrace = useCallback(async () => {
    if (peek.mode !== "worker") return;
    traceAbortRef.current?.abort();
    const ac = new AbortController();
    traceAbortRef.current = ac;
    setLoadingTrace(true);
    try {
      const qs = peek.intentId
        ? `node_id=${peek.intentId}&brief=1&limit=120`
        : `worker=${encodeURIComponent(peek.workerName)}&brief=1&limit=120`;
      const res = await api.get<{ items: TaskActivityItem[] }>(
        `/tasks/${taskId}/activity?${qs}`,
        ac.signal
      );
      if (!ac.signal.aborted) {
        setTraceItems(res.items || []);
      }
    } catch {
      // ignore aborted or transient error
    } finally {
      if (!ac.signal.aborted) {
        setLoadingTrace(false);
      }
    }
  }, [taskId, peek]);

  useEffect(() => {
    setExpandedTraceIds({});
    if (peek.mode === "worker") {
      void fetchTrace();
    }
    return () => {
      traceAbortRef.current?.abort();
    };
  }, [peek, fetchTrace]);

  // Live merge matching recent SSE activities from parent into focused trace
  const mergedTrace = useMemo(() => {
    if (peek.mode !== "worker") return [];
    const seenIds = new Set<number>();
    const map = new Map<string, TaskActivityItem>();
    const pushItem = (a: TaskActivityItem) => {
      if (typeof a.id === "number") {
        if (seenIds.has(a.id)) return;
        seenIds.add(a.id);
        map.set(`id:${a.id}`, a);
      } else {
        map.set(`ts:${a.created_at}:${a.worker}:${a.kind}:${a.summary}`, a);
      }
    };
    for (const a of allActivities) {
      const matchNode =
        peek.intentId !== null
          ? a.node_id === peek.intentId
          : a.worker === peek.workerName;
      if (matchNode) pushItem(a);
    }
    for (const a of traceItems) {
      pushItem(a);
    }
    const list = Array.from(map.values());
    list.sort((a, b) => {
      const ta = Number(a.created_at || 0);
      const tb = Number(b.created_at || 0);
      if (ta !== tb) return tb - ta;
      return (b.id ?? 0) - (a.id ?? 0);
    });
    return list;
  }, [peek, allActivities, traceItems]);

  const condensedTrace = useMemo(() => {
    if (peek.mode !== "worker" || mergedTrace.length === 0) return [];
    const chrono = [...mergedTrace].reverse();
    return condenseActivitySteps(chrono, `peek-${peek.workerName}-${peek.intentId ?? 0}`).reverse();
  }, [peek, mergedTrace]);

  const workerAccent = useMemo(
    () => (peek.mode === "worker" ? getWorkerAccent(peek.workerName) : null),
    [peek]
  );

  const filteredIntents = useMemo(() => {
    if (intentFilter === "all") return intents;
    if (intentFilter === "done") {
      return intents.filter(
        (i) => i.state === "done" || i.state === "exhausted" || i.state === "stopped"
      );
    }
    return intents.filter((i) => i.state === intentFilter);
  }, [intents, intentFilter]);

  return (
    <div className="flex flex-col h-full min-h-0 bg-[#FAF8F4] dark:bg-[#141311]">
      {/* Drawer Top Bar */}
      <div className="h-12 px-3.5 border-b border-slate-200 dark:border-slate-800 flex items-center justify-between gap-2 shrink-0">
        <div className="flex items-center gap-1.5 min-w-0">
          {peek.mode === "worker" ? (
            <>
              <span
                className={`w-2 h-2 rounded-full shrink-0 ${workerAccent?.dot ?? "bg-emerald-500"}`}
              />
              <span className="text-xs font-mono font-semibold text-slate-900 dark:text-[#F3EFE6] truncate">
                {peek.workerName}
                {peek.intentId ? ` · #${peek.intentId}` : ""}
              </span>
              {workerAccent && (
                <span className={`px-1.5 py-0.5 rounded border text-[10px] shrink-0 ${workerAccent.badge}`}>
                  {workerAccent.roleLabel}
                </span>
              )}
            </>
          ) : (
            <>
              <ListChecks className="w-4 h-4 text-slate-700 dark:text-slate-200 shrink-0" />
              <span className="text-xs font-semibold text-slate-900 dark:text-[#F3EFE6] truncate">
                探索目标 · 意图队列 · 约束
              </span>
            </>
          )}
        </div>

        <div className="flex items-center gap-1 shrink-0">
          {peek.mode === "worker" && (
            <button
              type="button"
              onClick={() => onChangePeek({ mode: "goals" })}
              className="px-2 py-1 rounded-md text-[11px] text-slate-600 dark:text-slate-300 hover:bg-[#EEEAE0] dark:hover:bg-[#22201D]"
            >
              全部意图
            </button>
          )}
          <button
            type="button"
            onClick={onClose}
            className="p-1.5 rounded-lg text-slate-400 hover:text-slate-700 dark:hover:text-slate-200 hover:bg-slate-200/60 dark:hover:bg-slate-800 transition-colors"
            aria-label="关闭详情抽屉"
          >
            <X className="w-4 h-4" />
          </button>
        </div>
      </div>

      {/* Mode 1: Worker Focus Trace */}
      {peek.mode === "worker" && (
        <div className="flex-1 overflow-y-auto p-3.5 space-y-3.5 min-h-0">
          <div className="p-3 rounded-xl border border-slate-200 dark:border-slate-800 bg-[#FCFBF8] dark:bg-[#191816] space-y-2.5 text-xs">
            <div className="flex items-center justify-between gap-2">
              <span className="font-mono font-semibold text-slate-900 dark:text-[#F3EFE6]">
                {focusedIntent
                  ? `意图 #${focusedIntent.id}`
                  : peek.workerName === "planner"
                  ? "Planner 全局编排"
                  : peek.workerName}
              </span>
              {focusedIntent && (
                <span
                  className={`px-1.5 py-0.5 rounded text-[10px] font-mono ${
                    focusedIntent.state === "running"
                      ? "bg-emerald-500/15 text-emerald-700 dark:text-emerald-300"
                      : focusedIntent.state === "blocked"
                      ? "bg-rose-500/15 text-rose-700 dark:text-rose-300"
                      : "bg-slate-100 dark:bg-slate-800 text-slate-600 dark:text-slate-300"
                  }`}
                >
                  {focusedIntent.state}
                </span>
              )}
            </div>

            {focusedIntent && (
              <p className="text-[12px] text-slate-700 dark:text-slate-200 leading-relaxed break-words">
                {focusedIntent.summary}
              </p>
            )}

            <div className="flex flex-wrap items-center gap-1.5 pt-0.5">
              {focusedIntent && focusedIntent.state === "running" && (
                <button
                  type="button"
                  onClick={() =>
                    onTargetWorker({
                      intentId: focusedIntent.id,
                      worker: focusedIntent.owner || peek.workerName,
                      summary: focusedIntent.summary,
                    })
                  }
                  className="sg-btn-primary text-[11px] py-1 px-2.5"
                >
                  <Crosshair className="w-3 h-3" />
                  <span>纠偏此 Worker</span>
                </button>
              )}

              {focusedIntent && focusedIntent.state === "running" && (
                <button
                  type="button"
                  onClick={() => onStopIntent(focusedIntent.id)}
                  className="sg-btn-danger text-[11px] py-1 px-2.5"
                >
                  <Square className="w-3 h-3" />
                  <span>终止意图</span>
                </button>
              )}

              {focusedIntent && focusedIntent.state !== "running" && (
                <button
                  type="button"
                  onClick={() => onRerunIntent(focusedIntent.id)}
                  className="sg-btn-secondary text-[11px] py-1 px-2.5"
                >
                  <RotateCcw className="w-3 h-3" />
                  <span>重新入队执行</span>
                </button>
              )}

              <button
                type="button"
                onClick={() => void fetchTrace()}
                className="sg-btn-secondary text-[11px] py-1 px-2"
                title="刷新轨迹"
              >
                <RefreshCw
                  className={`w-3 h-3 ${loadingTrace ? "animate-spin" : ""}`}
                />
                <span>刷新</span>
              </button>
            </div>
          </div>

          <div className="space-y-2">
            <div className="text-[11.5px] font-semibold text-slate-700 dark:text-slate-200 flex items-center justify-between">
              <span>专属执行轨迹（{condensedTrace.length} 项语义动作）</span>
              <span className="text-[10px] font-normal text-slate-400">最新在上</span>
            </div>
            {loadingTrace && condensedTrace.length === 0 ? (
              <div className="py-8 text-center text-xs text-slate-400">
                正在加载轨迹...
              </div>
            ) : condensedTrace.length === 0 ? (
              <div className="py-8 text-center text-xs text-slate-400 rounded-xl border border-dashed border-slate-200 dark:border-slate-800">
                暂无步骤记录
              </div>
            ) : (
              <div className="rounded-xl border border-[var(--border-hairline)] bg-[var(--bg-surface)] divide-y divide-[var(--border-hairline)]/70">
                {condensedTrace.map((cStep) => {
                  const act = cStep.primaryStep;
                  const rowKey = cStep.key;
                  const cachedDetail =
                    typeof act.id === "number"
                      ? activityDetailCache[act.id]
                      : undefined;
                  const effDetail = cachedDetail ?? act.detail ?? "";
                  const hasDetail = Boolean(effDetail.trim());
                  const isOpen = Boolean(expandedTraceIds[rowKey]);
                  const isLoadingFull =
                    typeof act.id === "number" &&
                    loadingActivityDetailId === act.id;
                  const tokTotal =
                    (act.input_tokens ?? 0) + (act.output_tokens ?? 0);

                  return (
                    <div
                      key={rowKey}
                      className={`p-2.5 text-xs space-y-1 min-w-0 ${
                        cStep.isError ? "bg-rose-500/5" : ""
                      }`}
                    >
                      <div className="flex items-center justify-between gap-2">
                        <div className="flex items-center gap-1.5 flex-wrap min-w-0">
                          <span
                            className={`w-1.5 h-1.5 rounded-full shrink-0 ${
                              cStep.isError ? "bg-rose-500" : "bg-emerald-500/75"
                            }`}
                          />
                          <span className="font-medium text-[11.5px] text-slate-900 dark:text-[#F3EFE6]">
                            {cStep.badge}
                          </span>
                          {cStep.isError && (
                            <span className="px-1 rounded bg-rose-500/15 text-rose-700 dark:text-rose-300 text-[10px]">
                              异常
                            </span>
                          )}
                          {tokTotal > 0 && (
                            <span className="text-[10px] font-mono text-slate-400 tabular-nums">
                              {act.input_tokens ?? 0}↑/{act.output_tokens ?? 0}↓
                            </span>
                          )}
                        </div>
                        <div className="flex items-center gap-1.5 shrink-0">
                          <span className="text-[10px] text-slate-400">
                            {formatTimeAgo(cStep.ts)}
                          </span>
                          {hasDetail && (
                            <button
                              type="button"
                              onClick={() => {
                                setExpandedTraceIds((prev) => ({
                                  ...prev,
                                  [rowKey]: !isOpen,
                                }));
                                if (!isOpen) {
                                  onToggleActivityDetail(rowKey, act);
                                }
                              }}
                              className="inline-flex items-center gap-0.5 text-[10px] text-slate-500 dark:text-slate-300 hover:underline"
                            >
                              {isOpen ? (
                                <ChevronDown className="w-3 h-3" />
                              ) : (
                                <ChevronRight className="w-3 h-3" />
                              )}
                              <span>{isLoadingFull ? "加载..." : isOpen ? "收起" : "原始输出"}</span>
                            </button>
                          )}
                        </div>
                      </div>
                      <div className="text-[11.5px] text-slate-700 dark:text-slate-200 break-words pl-3">
                        {cStep.headline}
                      </div>
                      {isOpen && hasDetail && (
                        <pre className="p-2 rounded-lg bg-[#161513] text-[#F2EFE9] border border-[#2C2924] font-mono text-[10.5px] whitespace-pre-wrap break-all overflow-x-auto max-h-56">
                          {isLoadingFull && cachedDetail === undefined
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
        </div>
      )}

      {/* Mode 2: Goals, Intents & Constraints */}
      {peek.mode === "goals" && (
        <div className="flex-1 overflow-y-auto p-3.5 space-y-4 min-h-0">
          {/* Goals + Inline Add */}
          <div className="space-y-2">
            <div className="text-xs font-semibold text-slate-800 dark:text-slate-100">
              探索目标 ({goals.length})
            </div>
            <form onSubmit={onAddGoalAndRevive} className="flex gap-1.5">
              <input
                className="sg-input flex-1 min-w-0 text-xs py-1.5"
                placeholder="追加子目标（提交后自动唤醒续跑）..."
                value={newGoalText}
                onChange={(e) => onNewGoalTextChange(e.target.value)}
              />
              <button
                type="submit"
                disabled={addingGoal || !newGoalText.trim()}
                className="sg-btn-primary text-xs px-2.5 py-1.5 shrink-0"
              >
                <Plus className="w-3.5 h-3.5" />
                <span>{addingGoal ? "..." : "追加"}</span>
              </button>
            </form>
            {goals.length > 0 && (
              <div className="space-y-1">
                {goals.map((g) => (
                  <div
                    key={g.id}
                    className="p-2 rounded-lg border border-slate-200 dark:border-slate-800 bg-[#FCFBF8] dark:bg-[#191816] flex items-start justify-between gap-2 text-[11px]"
                  >
                    <span className="text-slate-800 dark:text-slate-200 break-words">
                      <span className="font-mono text-slate-400">#{g.id}</span>{" "}
                      {g.summary}
                    </span>
                    <span className="px-1.5 py-0.5 rounded bg-slate-100 dark:bg-slate-800 text-[10px] font-mono shrink-0">
                      {g.state}
                    </span>
                  </div>
                ))}
              </div>
            )}
          </div>

          {/* Intents Queue */}
          <div className="space-y-2 pt-2 border-t border-slate-200 dark:border-slate-800">
            <div className="flex items-center justify-between gap-2">
              <span className="text-xs font-semibold text-slate-800 dark:text-slate-100">
                意图队列 ({filteredIntents.length})
              </span>
              <button
                type="button"
                onClick={onRerunBlockedIntents}
                className="sg-btn-secondary text-[11px] py-1 px-2"
              >
                <RefreshCw className="w-3 h-3" />
                <span>重跑阻塞意图</span>
              </button>
            </div>

            <div className="flex flex-wrap gap-1">
              {(
                [
                  { id: "all", label: "全部" },
                  { id: "running", label: "运行中" },
                  { id: "open", label: "待领取" },
                  { id: "blocked", label: "阻塞" },
                  { id: "done", label: "已完成" },
                ] as const
              ).map((f) => (
                <button
                  key={f.id}
                  type="button"
                  onClick={() => setIntentFilter(f.id)}
                  className={`px-2 py-0.5 rounded text-[10.5px] font-medium ${
                    intentFilter === f.id
                      ? "bg-[#1A1917] text-[#FAF8F4] dark:bg-[#F3EFE6] dark:text-[#141311]"
                      : "bg-[#EEEAE0] dark:bg-[#22201D] text-slate-600 dark:text-slate-300"
                  }`}
                >
                  {f.label}
                </button>
              ))}
            </div>

            <div className="space-y-1.5">
              {filteredIntents.slice(0, 60).map((it) => (
                <button
                  key={it.id}
                  type="button"
                  onClick={() =>
                    onChangePeek({
                      mode: "worker",
                      workerName: it.owner || "worker",
                      intentId: it.id,
                      intent: it,
                    })
                  }
                  className={`w-full text-left p-2 rounded-lg border text-xs flex items-start justify-between gap-2 transition-colors ${
                    it.state === "running"
                      ? "border-emerald-500/40 bg-emerald-500/5 hover:border-emerald-500"
                      : "border-slate-200 dark:border-slate-800 bg-[#FCFBF8] dark:bg-[#191816] hover:border-slate-400 dark:hover:border-slate-600"
                  }`}
                >
                  <div className="min-w-0 flex-1 space-y-0.5">
                    <div className="text-[11.5px] text-slate-800 dark:text-slate-200 break-words">
                      <span className="font-mono text-slate-400">#{it.id}</span>{" "}
                      {it.summary}
                    </div>
                    {it.owner && (
                      <div className="text-[10px] font-mono text-slate-400">
                        {it.owner}
                      </div>
                    )}
                  </div>
                  <span className="px-1.5 py-0.5 rounded bg-slate-100 dark:bg-slate-800 text-[10px] font-mono shrink-0">
                    {it.state}
                  </span>
                </button>
              ))}
            </div>
          </div>

          {constraints.length > 0 && (
            <div className="space-y-1.5 pt-2 border-t border-slate-200 dark:border-slate-800">
              <div className="flex items-center gap-1.5 text-xs font-semibold text-slate-800 dark:text-slate-100">
                <Shield className="w-3.5 h-3.5" />
                <span>任务边界约束 ({constraints.length})</span>
              </div>
              {constraints.map((c) => (
                <div
                  key={c.id}
                  className="p-2 rounded-lg border border-slate-200 dark:border-slate-800 bg-[#FCFBF8] dark:bg-[#191816] text-[11px] flex items-start gap-2"
                >
                  <span
                    className={`px-1.5 py-0.5 rounded text-[10px] font-mono shrink-0 ${
                      c.kind === "deny"
                        ? "bg-rose-500/15 text-rose-700 dark:text-rose-300"
                        : "bg-emerald-500/15 text-emerald-700 dark:text-emerald-300"
                    }`}
                  >
                    {c.kind}
                  </span>
                  <span className="text-slate-700 dark:text-slate-200 break-words">
                    {c.text}
                  </span>
                </div>
              ))}
            </div>
          )}
        </div>
      )}
    </div>
  );
});
