import { FormEvent, memo, useCallback, useEffect, useMemo, useRef, useState } from "react";
import {
  ArrowDownRight,
  ArrowUpRight,
  CheckCircle2,
  ChevronDown,
  ChevronRight,
  Crosshair,
  FileText,
  Gem,
  GitFork,
  ListChecks,
  Plus,
  RefreshCw,
  RotateCcw,
  Server,
  Shield,
  Square,
  X,
} from "lucide-react";
import { api } from "../lib/api";
import {
  condenseActivitySteps,
  formatDurationMs,
  formatTimeAgo,
  getWorkerAccent,
  parseWorkerIdentity,
  RISK_BADGE,
} from "../lib/format";
import {
  AgentRecord,
  ExplorationNodeDetailResponse,
  ExplorationNodeItem,
  Finding,
  TaskActivityItem,
  TaskConstraintItem,
  TaskGraphOverview,
} from "../types";
import { AgentAvatar } from "./AgentAvatar";
import { SteerTargetInfo } from "./SwarmPulseStrip";

export type PeekDrawerState =
  | {
      mode: "worker";
      workerName: string;
      intentId: number | null;
      intent?: ExplorationNodeItem | null;
    }
  | {
      mode: "node";
      nodeId: number;
      nodeHint?: ExplorationNodeItem | null;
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
  overview,
  intents,
  goals,
  constraints,
  taskFindings = [],
  agents = [],
  activityDetailCache,
  loadingActivityDetailId,
  onToggleActivityDetail,
  onTargetWorker,
  onRerunIntent,
  onStopIntent,
  onRerunBlockedIntents,
  onJumpLootTab,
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
  overview?: TaskGraphOverview | null;
  intents: ExplorationNodeItem[];
  goals: ExplorationNodeItem[];
  constraints: TaskConstraintItem[];
  taskFindings?: Finding[];
  agents?: AgentRecord[];
  activityDetailCache: Record<number, string>;
  loadingActivityDetailId: number | null;
  onToggleActivityDetail: (rowKey: string, act: TaskActivityItem) => void;
  onTargetWorker: (target: SteerTargetInfo) => void;
  onRerunIntent: (intentId: number) => void;
  onStopIntent: (intentId: number) => void;
  onRerunBlockedIntents: () => void;
  onJumpLootTab?: () => void;
  newGoalText: string;
  onNewGoalTextChange: (txt: string) => void;
  addingGoal: boolean;
  onAddGoalAndRevive: (e: FormEvent) => void;
}) {
  const [traceItems, setTraceItems] = useState<TaskActivityItem[]>([]);
  const [loadingTrace, setLoadingTrace] = useState(false);
  const [nodeDetail, setNodeDetail] = useState<ExplorationNodeDetailResponse | null>(
    null
  );
  const [loadingNodeDetail, setLoadingNodeDetail] = useState(false);
  const [workerTab, setWorkerTab] = useState<"trace" | "facts">("trace");
  const [expandedTraceIds, setExpandedTraceIds] = useState<Record<string, boolean>>({});
  const [intentFilter, setIntentFilter] = useState<
    "all" | "running" | "open" | "blocked" | "done"
  >("all");

  const nodeMap = useMemo(() => {
    const m = new Map<number, ExplorationNodeItem>();
    for (const g of goals) m.set(g.id, g);
    for (const i of intents) m.set(i.id, i);
    for (const h of overview?.hints ?? []) m.set(h.id, h);
    for (const f of overview?.facts ?? []) m.set(f.id, f);
    for (const d of overview?.digests ?? []) m.set(d.id, d);
    for (const fn of overview?.findings ?? []) m.set(fn.id, fn);
    return m;
  }, [goals, intents, overview]);

  const focusedNodeId =
    peek.mode === "node"
      ? peek.nodeId
      : peek.mode === "worker"
      ? peek.intentId
      : null;

  const focusedIntent = useMemo(() => {
    if (peek.mode === "node") {
      return nodeDetail?.node ?? nodeMap.get(peek.nodeId) ?? peek.nodeHint ?? null;
    }
    if (peek.mode !== "worker") return null;
    if (peek.intentId) {
      return intents.find((i) => i.id === peek.intentId) ?? peek.intent ?? null;
    }
    return peek.intent ?? null;
  }, [peek, intents, nodeDetail, nodeMap]);

  const traceAbortRef = useRef<AbortController | null>(null);
  const nodeAbortRef = useRef<AbortController | null>(null);

  const fetchTrace = useCallback(async () => {
    if (peek.mode === "goals") return;
    traceAbortRef.current?.abort();
    const ac = new AbortController();
    traceAbortRef.current = ac;
    setLoadingTrace(true);
    try {
      const qs =
        peek.mode === "node"
          ? `node_id=${peek.nodeId}&brief=1&limit=150`
          : peek.intentId
          ? `node_id=${peek.intentId}&brief=1&limit=150`
          : `worker=${encodeURIComponent(peek.workerName)}&brief=1&limit=150`;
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

  const fetchNodeDetail = useCallback(async (nid: number) => {
    nodeAbortRef.current?.abort();
    const ac = new AbortController();
    nodeAbortRef.current = ac;
    setLoadingNodeDetail(true);
    try {
      const res = await api.get<ExplorationNodeDetailResponse>(
        `/tasks/${taskId}/nodes/${nid}`,
        ac.signal
      );
      if (!ac.signal.aborted) {
        setNodeDetail(res);
      }
    } catch {
      if (!ac.signal.aborted) {
        setNodeDetail(null);
      }
    } finally {
      if (!ac.signal.aborted) {
        setLoadingNodeDetail(false);
      }
    }
  }, [taskId]);

  useEffect(() => {
    setExpandedTraceIds({});
    if (peek.mode === "worker") {
      setWorkerTab("trace");
      void fetchTrace();
    } else if (peek.mode === "node") {
      setNodeDetail(null);
      void fetchNodeDetail(peek.nodeId);
      void fetchTrace();
    }
    return () => {
      traceAbortRef.current?.abort();
      nodeAbortRef.current?.abort();
    };
  }, [peek, fetchTrace, fetchNodeDetail]);

  // Live merge matching recent SSE activities from parent into focused trace
  const mergedTrace = useMemo(() => {
    if (peek.mode === "goals") return [];
    const seenIds = new Set<number>();
    const map = new Map<string, TaskActivityItem>();
    const targetSlot =
      peek.mode === "worker"
        ? parseWorkerIdentity(peek.workerName, undefined, agents).slotId
        : "";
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
      if (peek.mode === "node") {
        if (a.node_id === peek.nodeId) pushItem(a);
      } else if (peek.intentId !== null) {
        if (a.node_id === peek.intentId) pushItem(a);
      } else {
        const actSlot = parseWorkerIdentity(a.worker, a.agent_key, agents).slotId;
        if (a.worker === peek.workerName || actSlot === targetSlot) {
          pushItem(a);
        }
      }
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
  }, [peek, allActivities, traceItems, agents]);

  const condensedTrace = useMemo(() => {
    if (peek.mode === "goals" || mergedTrace.length === 0) return [];
    const chrono = [...mergedTrace].reverse();
    const keyTag =
      peek.mode === "node"
        ? `node-${peek.nodeId}`
        : `peek-${peek.workerName}-${peek.intentId ?? 0}`;
    return condenseActivitySteps(chrono, keyTag).reverse();
  }, [peek, mergedTrace]);

  const workerIdentity = useMemo(
    () =>
      peek.mode === "worker"
        ? parseWorkerIdentity(peek.workerName, undefined, agents)
        : focusedIntent?.owner
        ? parseWorkerIdentity(
            focusedIntent.owner,
            focusedIntent.payload?.agent_key as string | undefined,
            agents
          )
        : null,
    [peek, agents, focusedIntent]
  );

  const workerAccent = useMemo(
    () => (peek.mode === "worker" ? getWorkerAccent(peek.workerName) : null),
    [peek]
  );

  // Compute upstream & downstream causal links for focusedNodeId (used in `node` mode)
  const { upstreamNodes, downstreamNodes, linkedFindings } = useMemo(() => {
    if (focusedNodeId == null) {
      return { upstreamNodes: [], downstreamNodes: [], linkedFindings: [] };
    }
    const edges = overview?.edges ?? [];
    const upIds = new Set<number>();
    const downIds = new Set<number>();
    for (const e of edges) {
      if (e.dst_id === focusedNodeId) upIds.add(e.src_id);
      if (e.src_id === focusedNodeId) downIds.add(e.dst_id);
    }
    const up = Array.from(upIds)
      .map((id) => nodeMap.get(id))
      .filter((n): n is ExplorationNodeItem => Boolean(n));
    const down = Array.from(downIds)
      .map((id) => nodeMap.get(id))
      .filter((n): n is ExplorationNodeItem => Boolean(n));
    const lf = taskFindings.filter(
      (f) => f.node_id === focusedNodeId || downIds.has(f.node_id ?? -1)
    );
    return { upstreamNodes: up, downstreamNodes: down, linkedFindings: lf };
  }, [focusedNodeId, overview, nodeMap, taskFindings]);

  // Facts & findings owned by a worker slot (used in `worker` mode -> `facts` tab)
  const { workerFacts, workerFindings } = useMemo(() => {
    if (peek.mode !== "worker") return { workerFacts: [], workerFindings: [] };
    const slot = parseWorkerIdentity(peek.workerName, undefined, agents).slotId;
    const ownedIntentIds = new Set<number>();
    for (const it of intents) {
      if (parseWorkerIdentity(it.owner || "", undefined, agents).slotId === slot) {
        ownedIntentIds.add(it.id);
      }
    }
    if (peek.intentId) ownedIntentIds.add(peek.intentId);

    const producedIds = new Set<number>();
    for (const e of overview?.edges ?? []) {
      if (ownedIntentIds.has(e.src_id)) producedIds.add(e.dst_id);
    }
    const facts = (overview?.facts ?? []).filter(
      (f) =>
        producedIds.has(f.id) ||
        parseWorkerIdentity(f.owner || "", undefined, agents).slotId === slot
    );
    const findings = taskFindings.filter(
      (f) => f.node_id != null && (ownedIntentIds.has(f.node_id) || producedIds.has(f.node_id))
    );
    return { workerFacts: facts, workerFindings: findings };
  }, [peek, agents, intents, overview, taskFindings]);

  const filteredIntents = useMemo(() => {
    if (intentFilter === "all") return intents;
    if (intentFilter === "done") {
      return intents.filter(
        (i) => i.state === "done" || i.state === "exhausted" || i.state === "stopped"
      );
    }
    return intents.filter((i) => i.state === intentFilter);
  }, [intents, intentFilter]);

  const renderTraceList = () => (
    <div className="space-y-2">
      <div className="text-[11.5px] font-semibold text-ink-primary flex items-center justify-between">
        <span>执行轨迹（{condensedTrace.length} 项语义动作）</span>
        <span className="text-[10px] font-normal text-ink-muted">最新在上</span>
      </div>
      {loadingTrace && condensedTrace.length === 0 ? (
        <div className="py-8 text-center text-xs text-ink-muted">
          正在加载轨迹...
        </div>
      ) : condensedTrace.length === 0 ? (
        <div className="py-8 text-center text-xs text-ink-muted rounded-xl border border-dashed border-hairline">
          暂无步骤记录
        </div>
      ) : (
        <div className="rounded-xl border border-hairline bg-surface divide-y divide-hairline/70">
          {condensedTrace.map((cStep) => {
            const act = cStep.primaryStep;
            const rowKey = cStep.key;
            const cachedDetail =
              typeof act.id === "number" ? activityDetailCache[act.id] : undefined;
            const effDetail = cachedDetail ?? act.detail ?? "";
            const hasDetail = Boolean(effDetail.trim());
            const isOpen = Boolean(expandedTraceIds[rowKey]);
            const isLoadingFull =
              typeof act.id === "number" && loadingActivityDetailId === act.id;
            const tokTotal = (act.input_tokens ?? 0) + (act.output_tokens ?? 0);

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
                    <span className="font-medium text-[11.5px] text-ink-primary">
                      {cStep.badge}
                    </span>
                    {cStep.isError && (
                      <span className="px-1 rounded bg-rose-500/15 text-rose-700 dark:text-rose-300 text-[10px]">
                        异常
                      </span>
                    )}
                    {cStep.durationMs > 0 && (
                      <span className="text-[10px] font-mono text-ink-muted tabular-nums">
                        {formatDurationMs(cStep.durationMs)}
                      </span>
                    )}
                    {tokTotal > 0 && (
                      <span className="text-[10px] font-mono text-ink-muted tabular-nums">
                        {act.input_tokens ?? 0}↑/{act.output_tokens ?? 0}↓
                      </span>
                    )}
                  </div>
                  <div className="flex items-center gap-1.5 shrink-0">
                    <span className="text-[10px] text-ink-muted">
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
                        className="inline-flex items-center gap-0.5 text-[10px] text-ink-secondary hover:text-ink-primary hover:underline"
                      >
                        {isOpen ? (
                          <ChevronDown className="w-3 h-3" />
                        ) : (
                          <ChevronRight className="w-3 h-3" />
                        )}
                        <span>
                          {isLoadingFull ? "加载..." : isOpen ? "收起" : "原始输出"}
                        </span>
                      </button>
                    )}
                  </div>
                </div>
                <div className="text-[11.5px] text-ink-secondary break-words pl-3">
                  {cStep.headline}
                </div>
                {isOpen && hasDetail && (
                  <pre className="p-2 rounded-lg bg-code text-[#F2EFE9] border border-white/10 font-mono text-[10.5px] whitespace-pre-wrap break-all overflow-x-auto max-h-56">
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
  );

  return (
    <div className="flex flex-col h-full min-h-0 bg-surface">
      {/* Drawer Top Bar */}
      <div className="h-12 px-3.5 border-b border-hairline flex items-center justify-between gap-2 shrink-0">
        <div className="flex items-center gap-1.5 min-w-0">
          {peek.mode === "node" ? (
            <>
              <GitFork className="w-4 h-4 text-emerald-600 dark:text-emerald-400 shrink-0" />
              <span className="text-xs font-mono font-semibold text-ink-primary truncate">
                节点 #{peek.nodeId}
                {focusedIntent ? ` · ${focusedIntent.kind}` : ""}
              </span>
              {focusedIntent && (
                <span className="px-1.5 py-0.5 rounded bg-subtle text-[10px] font-mono text-ink-secondary shrink-0">
                  {focusedIntent.state}
                </span>
              )}
            </>
          ) : peek.mode === "worker" ? (
            <>
              {workerIdentity ? (
                <AgentAvatar
                  avatar={workerIdentity.avatar}
                  color={workerIdentity.color}
                  size="xs"
                />
              ) : (
                <span
                  className={`w-2 h-2 rounded-full shrink-0 ${workerAccent?.dot ?? "bg-emerald-500"}`}
                />
              )}
              <span className="text-xs font-mono font-semibold text-ink-primary truncate">
                {workerIdentity?.displaySlot ?? peek.workerName}
                {peek.intentId ? ` · #${peek.intentId}` : ""}
              </span>
              {workerIdentity && (
                <span className="px-1.5 py-0.5 rounded border border-hairline bg-subtle text-[10px] text-ink-secondary shrink-0">
                  @{workerIdentity.personaName}
                </span>
              )}
            </>
          ) : (
            <>
              <ListChecks className="w-4 h-4 text-ink-secondary shrink-0" />
              <span className="text-xs font-semibold text-ink-primary truncate">
                探索目标 · 意图队列 · 约束
              </span>
            </>
          )}
        </div>

        <div className="flex items-center gap-1 shrink-0">
          {peek.mode !== "goals" && (
            <button
              type="button"
              onClick={() => onChangePeek({ mode: "goals" })}
              className="px-2 py-1 rounded-md text-[11px] text-ink-secondary hover:bg-subtle hover:text-ink-primary"
            >
              全部意图
            </button>
          )}
          <button
            type="button"
            onClick={onClose}
            className="p-1.5 rounded-lg text-ink-muted hover:text-ink-primary hover:bg-subtle transition-colors"
            aria-label="关闭详情抽屉"
          >
            <X className="w-4 h-4" />
          </button>
        </div>
      </div>

      {/* Mode 1: Node Causal Inspector */}
      {peek.mode === "node" && (
        <div className="flex-1 overflow-y-auto p-3.5 space-y-3.5 min-h-0">
          <div className="p-3 rounded-xl border border-hairline bg-elevated space-y-2.5 text-xs">
            <div className="flex items-center justify-between gap-2">
              <div className="flex items-center gap-1.5">
                <span className="font-mono font-semibold text-ink-primary">
                  #{peek.nodeId} {focusedIntent?.kind?.toUpperCase() ?? "NODE"}
                </span>
                {focusedIntent && (
                  <span className="text-[10.5px] font-mono text-ink-muted">
                    P{focusedIntent.priority}
                  </span>
                )}
              </div>
              {focusedIntent?.owner && (
                <button
                  type="button"
                  onClick={() =>
                    onChangePeek({
                      mode: "worker",
                      workerName: workerIdentity?.slotId || focusedIntent.owner,
                      intentId:
                        focusedIntent.kind === "intent" ? peek.nodeId : null,
                      intent:
                        focusedIntent.kind === "intent" ? focusedIntent : null,
                    })
                  }
                  className="px-1.5 py-0.5 rounded bg-surface border border-hairline hover:border-edge-strong font-mono text-[10px] text-ink-secondary"
                >
                  {focusedIntent.owner}
                </button>
              )}
            </div>

            {focusedIntent && (
              <p className="text-[12px] text-ink-primary leading-relaxed break-words">
                {focusedIntent.summary}
              </p>
            )}

            {/* Bound Asset Anchors */}
            {(nodeDetail?.anchors?.length ?? 0) > 0 && (
              <div className="space-y-1 pt-1 border-t border-hairline">
                <div className="text-[10.5px] font-semibold text-ink-muted inline-flex items-center gap-1">
                  <Server className="w-3 h-3" />
                  <span>锚定资产 ({nodeDetail!.anchors.length})</span>
                </div>
                <div className="flex flex-wrap gap-1">
                  {nodeDetail!.anchors.map((an) => (
                    <span
                      key={an.asset_id}
                      className="px-1.5 py-0.5 rounded bg-surface border border-hairline font-mono text-[10px] text-ink-secondary"
                    >
                      #{an.asset_id} {an.host}
                      {an.port ? `:${an.port}` : ""}
                      {an.category ? ` · ${an.category}` : ""}
                    </span>
                  ))}
                </div>
              </div>
            )}

            {/* Intent Controls */}
            {focusedIntent?.kind === "intent" && (
              <div className="flex flex-wrap items-center gap-1.5 pt-1">
                {focusedIntent.state === "running" && (
                  <>
                    <button
                      type="button"
                      onClick={() =>
                        onTargetWorker({
                          intentId: peek.nodeId,
                          worker:
                            workerIdentity?.slotId ||
                            focusedIntent.owner ||
                            "worker",
                          summary: focusedIntent.summary,
                        })
                      }
                      className="sg-btn-primary text-[11px] py-1 px-2.5"
                    >
                      <Crosshair className="w-3 h-3" />
                      <span>纠偏此意图</span>
                    </button>
                    <button
                      type="button"
                      onClick={() => onStopIntent(peek.nodeId)}
                      className="sg-btn-danger text-[11px] py-1 px-2.5"
                    >
                      <Square className="w-3 h-3" />
                      <span>终止</span>
                    </button>
                  </>
                )}
                {focusedIntent.state !== "running" && (
                  <button
                    type="button"
                    onClick={() => onRerunIntent(peek.nodeId)}
                    className="sg-btn-secondary text-[11px] py-1 px-2.5"
                  >
                    <RotateCcw className="w-3 h-3" />
                    <span>重新入队执行</span>
                  </button>
                )}
                <button
                  type="button"
                  onClick={() => {
                    void fetchNodeDetail(peek.nodeId);
                    void fetchTrace();
                  }}
                  className="sg-btn-secondary text-[11px] py-1 px-2"
                >
                  <RefreshCw
                    className={`w-3 h-3 ${
                      loadingNodeDetail || loadingTrace ? "animate-spin" : ""
                    }`}
                  />
                  <span>刷新</span>
                </button>
              </div>
            )}
          </div>

          {/* Upstream & Downstream Causal Lineage Links */}
          {(upstreamNodes.length > 0 ||
            downstreamNodes.length > 0 ||
            linkedFindings.length > 0) && (
            <div className="space-y-2 text-xs">
              {upstreamNodes.length > 0 && (
                <div className="space-y-1">
                  <div className="text-[10.5px] font-semibold text-ink-muted inline-flex items-center gap-1">
                    <ArrowUpRight className="w-3 h-3" />
                    <span>上游因果来源 ({upstreamNodes.length})</span>
                  </div>
                  <div className="space-y-1">
                    {upstreamNodes.map((un) => (
                      <button
                        key={un.id}
                        type="button"
                        onClick={() =>
                          onChangePeek({ mode: "node", nodeId: un.id, nodeHint: un })
                        }
                        className="w-full text-left p-2 rounded-lg border border-hairline bg-subtle/40 hover:bg-subtle text-[11px] flex items-center justify-between gap-2"
                      >
                        <span className="truncate text-ink-primary">
                          <span className="font-mono text-ink-muted">#{un.id}</span>{" "}
                          [{un.kind}] {un.summary}
                        </span>
                        <span className="font-mono text-[10px] text-ink-muted shrink-0">
                          {un.state}
                        </span>
                      </button>
                    ))}
                  </div>
                </div>
              )}

              {downstreamNodes.length > 0 && (
                <div className="space-y-1">
                  <div className="text-[10.5px] font-semibold text-ink-muted inline-flex items-center gap-1">
                    <ArrowDownRight className="w-3 h-3" />
                    <span>下游产出事实/子节点 ({downstreamNodes.length})</span>
                  </div>
                  <div className="space-y-1 max-h-48 overflow-y-auto">
                    {downstreamNodes.map((dn) => (
                      <button
                        key={dn.id}
                        type="button"
                        onClick={() =>
                          onChangePeek({ mode: "node", nodeId: dn.id, nodeHint: dn })
                        }
                        className="w-full text-left p-2 rounded-lg border border-hairline bg-subtle/40 hover:bg-subtle text-[11px] flex items-center justify-between gap-2"
                      >
                        <span className="truncate text-ink-primary">
                          <span className="font-mono text-ink-muted">#{dn.id}</span>{" "}
                          [{dn.kind}] {dn.summary}
                        </span>
                        <span className="font-mono text-[10px] text-ink-muted shrink-0">
                          {dn.state}
                        </span>
                      </button>
                    ))}
                  </div>
                </div>
              )}

              {linkedFindings.length > 0 && (
                <div className="space-y-1">
                  <div className="text-[10.5px] font-semibold text-emerald-700 dark:text-emerald-300 inline-flex items-center gap-1">
                    <Gem className="w-3 h-3" />
                    <span>关联战果 ({linkedFindings.length})</span>
                  </div>
                  {linkedFindings.map((f) => {
                    const sev = RISK_BADGE[f.severity] || RISK_BADGE.info;
                    return (
                      <button
                        key={f.id}
                        type="button"
                        onClick={() => onJumpLootTab?.()}
                        className="w-full text-left p-2 rounded-lg border border-emerald-500/35 bg-emerald-500/5 hover:bg-emerald-500/10 text-[11px] flex items-center justify-between gap-2"
                      >
                        <span className="truncate font-medium text-ink-primary">
                          #{f.id} {f.title}
                        </span>
                        <span className={`px-1 rounded border text-[9.5px] shrink-0 ${sev.cls}`}>
                          {f.liveness === "live" ? `LIVE ${f.value_tier || "P1"}` : sev.label}
                        </span>
                      </button>
                    );
                  })}
                </div>
              )}
            </div>
          )}

          {/* Node Payload */}
          {nodeDetail?.node?.payload &&
            Object.keys(nodeDetail.node.payload).length > 0 && (
              <details className="rounded-xl border border-hairline bg-subtle/30 p-2.5 text-xs">
                <summary className="cursor-pointer font-medium text-ink-secondary">
                  结构化载荷 (Payload)
                </summary>
                <pre className="mt-2 p-2 rounded-lg bg-code text-[#F2EFE9] border border-white/10 font-mono text-[10.5px] whitespace-pre-wrap break-all max-h-48 overflow-y-auto">
                  {JSON.stringify(nodeDetail.node.payload, null, 2)}
                </pre>
              </details>
            )}

          {renderTraceList()}
        </div>
      )}

      {/* Mode 2: Worker Focus Trace & Facts */}
      {peek.mode === "worker" && (
        <div className="flex-1 overflow-y-auto p-3.5 space-y-3.5 min-h-0">
          <div className="p-3 rounded-xl border border-hairline bg-elevated space-y-2.5 text-xs">
            <div className="flex items-center justify-between gap-2">
              <span className="font-mono font-semibold text-ink-primary">
                {focusedIntent
                  ? `意图 #${focusedIntent.id}`
                  : peek.workerName === "planner"
                  ? "Planner 全局编排"
                  : workerIdentity?.displaySlot ?? peek.workerName}
              </span>
              {focusedIntent && (
                <span
                  className={`px-1.5 py-0.5 rounded text-[10px] font-mono ${
                    focusedIntent.state === "running"
                      ? "bg-emerald-500/15 text-emerald-700 dark:text-emerald-300"
                      : focusedIntent.state === "blocked"
                      ? "bg-rose-500/15 text-rose-700 dark:text-rose-300"
                      : "bg-subtle text-ink-secondary"
                  }`}
                >
                  {focusedIntent.state}
                </span>
              )}
            </div>

            {focusedIntent && (
              <p className="text-[12px] text-ink-secondary leading-relaxed break-words">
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
                      worker: workerIdentity?.slotId || peek.workerName,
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

              {focusedIntent && (
                <button
                  type="button"
                  onClick={() =>
                    onChangePeek({
                      mode: "node",
                      nodeId: focusedIntent.id,
                      nodeHint: focusedIntent,
                    })
                  }
                  className="sg-btn-secondary text-[11px] py-1 px-2"
                >
                  <GitFork className="w-3 h-3" />
                  <span>因果节点</span>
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

          {/* Sub-tabs inside Worker Inspector: Trace vs Produced Facts & Findings */}
          <div className="inline-flex items-center rounded-lg border border-hairline bg-subtle/50 p-0.5 text-[11px]">
            <button
              type="button"
              onClick={() => setWorkerTab("trace")}
              className={`px-2.5 py-1 rounded-md transition-colors ${
                workerTab === "trace"
                  ? "bg-surface text-ink-primary font-semibold shadow-xs"
                  : "text-ink-muted hover:text-ink-primary"
              }`}
            >
              执行轨迹 ({condensedTrace.length})
            </button>
            <button
              type="button"
              onClick={() => setWorkerTab("facts")}
              className={`px-2.5 py-1 rounded-md transition-colors ${
                workerTab === "facts"
                  ? "bg-surface text-ink-primary font-semibold shadow-xs"
                  : "text-ink-muted hover:text-ink-primary"
              }`}
            >
              产出事实与战果 ({workerFacts.length + workerFindings.length})
            </button>
          </div>

          {workerTab === "trace" ? (
            renderTraceList()
          ) : (
            <div className="space-y-3 text-xs">
              <div className="space-y-1.5">
                <div className="text-[11px] font-semibold text-ink-secondary inline-flex items-center gap-1">
                  <Gem className="w-3.5 h-3.5 text-emerald-500" />
                  <span>上报战果 ({workerFindings.length})</span>
                </div>
                {workerFindings.length === 0 ? (
                  <div className="p-4 rounded-xl border border-dashed border-hairline text-center text-ink-muted text-[11px]">
                    该节点暂未直接上报漏洞战果
                  </div>
                ) : (
                  workerFindings.map((f) => {
                    const sev = RISK_BADGE[f.severity] || RISK_BADGE.info;
                    const isLive = f.liveness === "live";
                    return (
                      <div
                        key={f.id}
                        className="p-2.5 rounded-lg border border-hairline bg-elevated space-y-1"
                      >
                        <div className="flex items-center justify-between gap-2">
                          <span className="font-semibold text-ink-primary truncate">
                            #{f.id} {f.title}
                          </span>
                          <div className="flex items-center gap-1 shrink-0">
                            <span className={`px-1 rounded border text-[9.5px] ${sev.cls}`}>
                              {sev.label}
                            </span>
                            {isLive && (
                              <span className="inline-flex items-center gap-0.5 px-1 rounded bg-emerald-500/15 text-emerald-700 dark:text-emerald-300 text-[9.5px] font-mono">
                                <CheckCircle2 className="w-2.5 h-2.5" />
                                {f.value_tier || "P1"}
                              </span>
                            )}
                          </div>
                        </div>
                        <div className="text-[11px] text-ink-secondary line-clamp-2">
                          {f.summary}
                        </div>
                      </div>
                    );
                  })
                )}
              </div>

              <div className="space-y-1.5">
                <div className="text-[11px] font-semibold text-ink-secondary inline-flex items-center gap-1">
                  <FileText className="w-3.5 h-3.5 text-sky-500" />
                  <span>记录事实 ({workerFacts.length})</span>
                </div>
                {workerFacts.length === 0 ? (
                  <div className="p-4 rounded-xl border border-dashed border-hairline text-center text-ink-muted text-[11px]">
                    暂无关联 Fact 节点
                  </div>
                ) : (
                  workerFacts.map((fact) => (
                    <button
                      key={fact.id}
                      type="button"
                      onClick={() =>
                        onChangePeek({
                          mode: "node",
                          nodeId: fact.id,
                          nodeHint: fact,
                        })
                      }
                      className="w-full text-left p-2.5 rounded-lg border border-hairline bg-elevated hover:border-edge-strong space-y-1"
                    >
                      <div className="flex items-center justify-between gap-2">
                        <span className="font-mono text-[10.5px] text-sky-700 dark:text-sky-300 font-semibold">
                          Fact #{fact.id}
                        </span>
                        <span className="text-[10px] text-ink-muted">
                          {formatTimeAgo(fact.created_at)}
                        </span>
                      </div>
                      <div className="text-[11.5px] text-ink-primary break-words">
                        {fact.summary}
                      </div>
                    </button>
                  ))
                )}
              </div>
            </div>
          )}
        </div>
      )}

      {/* Mode 3: Goals, Intents & Constraints */}
      {peek.mode === "goals" && (
        <div className="flex-1 overflow-y-auto p-3.5 space-y-4 min-h-0">
          {/* Goals + Inline Add */}
          <div className="space-y-2">
            <div className="text-xs font-semibold text-ink-primary">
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
                  <button
                    key={g.id}
                    type="button"
                    onClick={() =>
                      onChangePeek({ mode: "node", nodeId: g.id, nodeHint: g })
                    }
                    className="w-full text-left p-2 rounded-lg border border-hairline bg-elevated hover:border-edge-strong flex items-start justify-between gap-2 text-[11px]"
                  >
                    <span className="text-ink-primary break-words">
                      <span className="font-mono text-ink-muted">#{g.id}</span>{" "}
                      {g.summary}
                    </span>
                    <span className="px-1.5 py-0.5 rounded bg-subtle text-[10px] font-mono shrink-0 text-ink-secondary">
                      {g.state}
                    </span>
                  </button>
                ))}
              </div>
            )}
          </div>

          {/* Intents Queue */}
          <div className="space-y-2 pt-2 border-t border-hairline">
            <div className="flex items-center justify-between gap-2">
              <span className="text-xs font-semibold text-ink-primary">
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
                  className={`px-2 py-0.5 rounded text-[10.5px] font-medium transition-colors ${
                    intentFilter === f.id
                      ? "bg-inverse text-ink-inverse"
                      : "bg-subtle text-ink-secondary hover:text-ink-primary"
                  }`}
                >
                  {f.label}
                </button>
              ))}
            </div>

            <div className="space-y-1.5">
              {filteredIntents.slice(0, 80).map((it) => (
                <button
                  key={it.id}
                  type="button"
                  onClick={() =>
                    onChangePeek({
                      mode: "node",
                      nodeId: it.id,
                      nodeHint: it,
                    })
                  }
                  className={`w-full text-left p-2 rounded-lg border text-xs flex items-start justify-between gap-2 transition-colors ${
                    it.state === "running"
                      ? "border-emerald-500/40 bg-emerald-500/5 hover:border-emerald-500"
                      : "border-hairline bg-elevated hover:border-edge-strong"
                  }`}
                >
                  <div className="min-w-0 flex-1 space-y-0.5">
                    <div className="text-[11.5px] text-ink-primary break-words">
                      <span className="font-mono text-ink-muted">#{it.id}</span>{" "}
                      {it.summary}
                    </div>
                    {it.owner && (
                      <div className="text-[10px] font-mono text-ink-muted">
                        {it.owner}
                      </div>
                    )}
                  </div>
                  <span className="px-1.5 py-0.5 rounded bg-subtle text-[10px] font-mono shrink-0 text-ink-secondary">
                    {it.state}
                  </span>
                </button>
              ))}
            </div>
          </div>

          {constraints.length > 0 && (
            <div className="space-y-1.5 pt-2 border-t border-hairline">
              <div className="flex items-center gap-1.5 text-xs font-semibold text-ink-primary">
                <Shield className="w-3.5 h-3.5" />
                <span>任务边界约束 ({constraints.length})</span>
              </div>
              {constraints.map((c) => (
                <div
                  key={c.id}
                  className="p-2 rounded-lg border border-hairline bg-elevated text-[11px] flex items-start gap-2"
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
                  <span className="text-ink-primary break-words">{c.text}</span>
                </div>
              ))}
            </div>
          )}
        </div>
      )}
    </div>
  );
});
