import {
  CondensedActivityStep,
  condenseActivitySteps,
  formatReadableAction,
  ParsedWorkerIdentity,
  parseWorkerIdentity,
  workerOrderWeight,
} from "../../lib/format";
import {
  AgentRecord,
  ConversationMessage,
  ExplorationNodeItem,
  Finding,
  NodeAnchorBrief,
  TaskActivityItem,
  TaskGraphOverview,
  WorkerTelemetrySummary,
} from "../../types";

export type MissionFeedTab = "swarm" | "chat" | "loot";

export interface LiveFindingMilestone {
  finding_id: number;
  title: string;
  severity: string;
  ts: number;
}

export interface ComposerContextRef {
  kind: "finding" | "step" | "goal";
  label: string;
  prefixText: string;
}

export interface SteerTargetInfo {
  intentId: number;
  worker: string;
  summary: string;
}

export interface SteerReceiptModel {
  key: string;
  steerId?: string;
  ts: number;
  worker: string;
  slotId: string;
  nodeId: number | null;
  instruction: string;
  applied: TaskActivityItem | null;
  appliedTurn?: number;
}

export type TimelineBlock =
  | {
      kind: "message";
      key: string;
      ts: number;
      order: number;
      message: ConversationMessage;
    }
  | {
      kind: "steer_receipt";
      key: string;
      steerId?: string;
      ts: number;
      order: number;
      worker: string;
      nodeId: number | null;
      instruction: string;
      applied: TaskActivityItem | null;
      appliedTurn?: number;
    }
  | {
      kind: "directive";
      key: string;
      ts: number;
      order: number;
      headline: string;
      detail: string;
    }
  | {
      kind: "exec_group";
      key: string;
      ts: number;
      order: number;
      worker: string;
      slotId: string;
      nodeId: number | null;
      items: TaskActivityItem[];
      hasError: boolean;
      isAnomaly: boolean;
    }
  | {
      kind: "milestone";
      key: string;
      ts: number;
      order: number;
      findingId: number;
      severity: string;
      title: string;
      stage?: string;
      liveness?: string;
      valueTier?: string;
      verifierId?: string;
      proofTrafficId?: number | null;
    };

export interface WaterfallSpanItem {
  key: string;
  kind: "llm" | "tool" | "handoff" | "verification" | "anomaly";
  label: string;
  headline: string;
  startMs: number;
  endMs: number;
  durationMs: number;
  isError: boolean;
  tokens: number;
  spanId?: string;
  parentSpanId?: string;
  agentKey?: string;
  nodeId: number | null;
  primaryStep: TaskActivityItem;
}

export interface IntentEpochModel {
  key: string;
  nodeId: number | null;
  workerSlot: string;
  intent: ExplorationNodeItem | null;
  summary: string;
  state: string;
  priority: number;
  identity: ParsedWorkerIdentity;
  anchors: NodeAnchorBrief[];
  startedAt: number;
  endedAt: number;
  condensed: CondensedActivityStep<TaskActivityItem>[];
  spans: WaterfallSpanItem[];
  steers: SteerReceiptModel[];
  findings: Finding[];
  producedFactsCount: number;
  errorCount: number;
  tokens: number;
  durationMs: number;
}

export interface WorkerLane {
  worker: string;
  identity: ParsedWorkerIdentity;
  condensed: CondensedActivityStep<TaskActivityItem>[];
  epochs: IntentEpochModel[];
  rawCount: number;
  loadedCount: number;
  latestNodeId: number | null;
  activeIntent: ExplorationNodeItem | null;
  isRunning: boolean;
  errorCount: number;
  hasAnomaly: boolean;
  firstTs: number;
  lastTs: number;
  totalTokens: number;
  totalDurationMs: number;
}

export type ExecutionFeedKindFilter =
  | "all"
  | "tools"
  | "assistant"
  | "verification"
  | "steer"
  | "error";

export interface ExecutionFeedRow {
  key: string;
  slotId: string;
  identity: ParsedWorkerIdentity;
  nodeId: number | null;
  intentSummary?: string;
  badge: string;
  headline: string;
  subline: string;
  category: Exclude<ExecutionFeedKindFilter, "all" | "error">;
  isError: boolean;
  inFlight: boolean;
  ts: number;
  durationMs: number;
  inputTokens: number;
  outputTokens: number;
  cacheReadTokens: number;
  callInput?: string;
  primaryStep: TaskActivityItem;
}

export function isPlannerIdleAnomaly(act: TaskActivityItem): boolean {
  const slot = (act.worker || "").trim().split("@", 1)[0].toLowerCase();
  if (act.kind === "planner_idle") return true;
  if (act.meta && act.meta.anomaly === "planner_idle") return true;
  if (slot !== "planner") return false;
  const txt = `${act.summary || ""} ${act.detail || ""}`;
  return (
    txt.includes("0 个意图") ||
    txt.includes("空转") ||
    txt.includes("暂无可执行意图")
  );
}

export function isLoopBreakerAnomaly(act: TaskActivityItem): boolean {
  if (act.meta && act.meta.anomaly === "loop_breaker") return true;
  const txt = `${act.summary || ""} ${act.detail || ""}`;
  return txt.includes("loop breaker") || txt.includes("死循环熔断");
}

function getSteerId(act: TaskActivityItem): string | undefined {
  const fromMeta = act.meta?.steer_id;
  if (typeof fromMeta === "string" && fromMeta.trim()) return fromMeta.trim();
  if (
    (act.kind === "steer_queued" || act.kind === "steer_applied") &&
    act.span_id &&
    act.span_id.trim()
  ) {
    return act.span_id.trim();
  }
  return undefined;
}

function getAppliedTurn(act: TaskActivityItem): number | undefined {
  const fromMeta = act.meta?.applied_turn;
  if (typeof fromMeta === "number" && Number.isFinite(fromMeta) && fromMeta > 0) {
    return fromMeta;
  }
  const m = (act.summary || "").match(/第\s*(\d+)\s*轮/);
  if (m) {
    const parsed = Number.parseInt(m[1], 10);
    if (Number.isFinite(parsed) && parsed > 0) return parsed;
  }
  return undefined;
}

export function correlateSteerReceipts(
  chronoActs: TaskActivityItem[],
  agents?: AgentRecord[]
): SteerReceiptModel[] {
  const appliedEvents = chronoActs.filter((a) => a.kind === "steer_applied");
  const appliedBySteerId = new Map<string, TaskActivityItem>();
  for (const ap of appliedEvents) {
    const sid = getSteerId(ap);
    if (sid) appliedBySteerId.set(sid, ap);
  }
  const matchedAppliedSet = new Set<TaskActivityItem>();
  const receipts: SteerReceiptModel[] = [];

  for (let i = 0; i < chronoActs.length; i++) {
    const act = chronoActs[i];
    if (act.kind !== "steer_queued") continue;
    const steerId = getSteerId(act);
    let match: TaskActivityItem | undefined;
    if (steerId && appliedBySteerId.has(steerId)) {
      const candidate = appliedBySteerId.get(steerId);
      if (candidate && !matchedAppliedSet.has(candidate)) {
        match = candidate;
      }
    }
    if (!match) {
      match = appliedEvents.find(
        (ap) =>
          !matchedAppliedSet.has(ap) &&
          !getSteerId(ap) &&
          (act.node_id == null || ap.node_id === act.node_id) &&
          Number(ap.created_at || 0) >= Number(act.created_at || 0) - 2 &&
          (act.id == null || ap.id == null || ap.id > act.id)
      );
    }
    if (!match && !steerId) {
      match = appliedEvents.find(
        (ap) =>
          !matchedAppliedSet.has(ap) &&
          (act.node_id == null || ap.node_id === act.node_id) &&
          Number(ap.created_at || 0) >= Number(act.created_at || 0) - 2 &&
          (act.id == null || ap.id == null || ap.id > act.id)
      );
    }
    if (match) matchedAppliedSet.add(match);
    const id = parseWorkerIdentity(act.worker || "worker", act.agent_key, agents);
    receipts.push({
      key: `steer-q-${act.id ?? act.created_at}-${i}`,
      steerId,
      ts: Number(act.created_at || 0),
      worker: act.worker || "worker",
      slotId: id.slotId,
      nodeId: act.node_id ?? null,
      instruction: act.detail || act.summary,
      applied: match ?? null,
      appliedTurn: match ? getAppliedTurn(match) : undefined,
    });
  }

  for (let i = 0; i < chronoActs.length; i++) {
    const act = chronoActs[i];
    if (act.kind !== "steer_applied" || matchedAppliedSet.has(act)) continue;
    const id = parseWorkerIdentity(act.worker || "worker", act.agent_key, agents);
    receipts.push({
      key: `steer-a-${act.id ?? act.created_at}-${i}`,
      steerId: getSteerId(act),
      ts: Number(act.created_at || 0),
      worker: act.worker || "worker",
      slotId: id.slotId,
      nodeId: act.node_id ?? null,
      instruction: act.detail || act.summary,
      applied: act,
      appliedTurn: getAppliedTurn(act),
    });
  }

  return receipts;
}

export function buildTimelineBlocks({
  activities,
  messages,
  liveMilestones,
  taskFindings,
  feedTab,
  agents,
}: {
  activities: TaskActivityItem[];
  messages: ConversationMessage[];
  liveMilestones: LiveFindingMilestone[];
  taskFindings: Finding[];
  feedTab: MissionFeedTab;
  agents?: AgentRecord[];
}): { timelineBlocks: TimelineBlock[]; interventionCount: number } {
  const blocks: TimelineBlock[] = [];
  let seq = 0;

  const sortedMsgs = [...messages].sort(
    (a, b) => (a.created_at || 0) - (b.created_at || 0) || a.id - b.id
  );
  for (const m of sortedMsgs) {
    blocks.push({
      kind: "message",
      key: `msg-${m.id}`,
      ts: Number(m.created_at || 0),
      order: seq++,
      message: m,
    });
  }

  const chronoActs = [...activities].sort((a, b) => {
    const ta = Number(a.created_at || 0);
    const tb = Number(b.created_at || 0);
    if (ta !== tb) return ta - tb;
    return (a.id ?? 0) - (b.id ?? 0);
  });

  const steers = correlateSteerReceipts(chronoActs, agents);
  let interventions = steers.length;
  for (const sr of steers) {
    blocks.push({
      kind: "steer_receipt",
      key: sr.key,
      steerId: sr.steerId,
      ts: sr.ts,
      order: seq++,
      worker: sr.worker,
      nodeId: sr.nodeId,
      instruction: sr.instruction,
      applied: sr.applied,
      appliedTurn: sr.appliedTurn,
    });
  }

  for (const act of chronoActs) {
    if (act.kind === "operator_directive" || act.kind === "continue") {
      const dirText = (act.detail || act.summary || "").trim();
      const actTs = Number(act.created_at || 0);
      const dupWithUserMsg = sortedMsgs.some(
        (m) =>
          m.role === "user" &&
          m.content.trim() === dirText &&
          Math.abs(Number(m.created_at || 0) - actTs) <= 10
      );
      if (dupWithUserMsg) continue;
      interventions++;
      blocks.push({
        kind: "directive",
        key: `dir-${act.id ?? act.created_at}-${seq}`,
        ts: actTs,
        order: seq++,
        headline: act.summary || "下发战略指令",
        detail: act.detail || "",
      });
    }
  }

  const findingById = new Map<number, Finding>();
  for (const f of taskFindings) findingById.set(f.id, f);

  if (feedTab === "swarm") {
    let curGroup: {
      worker: string;
      slotId: string;
      nodeId: number | null;
      startTs: number;
      endTs: number;
      items: TaskActivityItem[];
      hasError: boolean;
      isAnomaly: boolean;
    } | null = null;

    const flushGroup = () => {
      if (!curGroup || curGroup.items.length === 0) return;
      const first = curGroup.items[0];
      blocks.push({
        kind: "exec_group",
        key: `grp-${curGroup.slotId}-${first.id ?? curGroup.startTs}-${seq}`,
        ts: curGroup.endTs,
        order: seq++,
        worker: curGroup.worker,
        slotId: curGroup.slotId,
        nodeId: curGroup.nodeId,
        items: curGroup.items,
        hasError: curGroup.hasError,
        isAnomaly: curGroup.isAnomaly,
      });
      curGroup = null;
    };

    for (const act of chronoActs) {
      if (
        act.kind === "steer_queued" ||
        act.kind === "steer_applied" ||
        act.kind === "operator_directive" ||
        act.kind === "continue"
      ) {
        flushGroup();
        continue;
      }
      const worker = act.worker || "agent";
      const slotId = parseWorkerIdentity(worker, act.agent_key, agents).slotId;
      const nodeId = act.node_id ?? null;
      const ts = Number(act.created_at || 0);
      const isErr = Boolean(act.is_error);
      const isAnom = isPlannerIdleAnomaly(act) || isLoopBreakerAnomaly(act);

      if (isErr || isAnom) {
        flushGroup();
        blocks.push({
          kind: "exec_group",
          key: `hl-${slotId}-${act.id ?? ts}-${seq}`,
          ts,
          order: seq++,
          worker,
          slotId,
          nodeId,
          items: [act],
          hasError: isErr,
          isAnomaly: isAnom,
        });
        continue;
      }

      const canJoin =
        curGroup &&
        curGroup.slotId === slotId &&
        curGroup.nodeId === nodeId &&
        !curGroup.hasError &&
        !curGroup.isAnomaly &&
        ts - curGroup.endTs <= 300 &&
        curGroup.items.length < 12;

      if (canJoin && curGroup) {
        curGroup.items.push(act);
        curGroup.endTs = Math.max(curGroup.endTs, ts);
      } else {
        flushGroup();
        curGroup = {
          worker,
          slotId,
          nodeId,
          startTs: ts,
          endTs: ts,
          items: [act],
          hasError: false,
          isAnomaly: false,
        };
      }
    }
    flushGroup();
  }

  if (feedTab === "swarm" || feedTab === "chat") {
    const seenFids = new Set<number>();
    for (const m of liveMilestones) {
      if (seenFids.has(m.finding_id)) continue;
      seenFids.add(m.finding_id);
      const full = findingById.get(m.finding_id);
      blocks.push({
        kind: "milestone",
        key: `ms-${m.finding_id}`,
        ts: m.ts,
        order: seq++,
        findingId: m.finding_id,
        severity: full?.severity ?? m.severity,
        title: full?.title ?? m.title,
        stage: full?.stage,
        liveness: full?.liveness,
        valueTier: full?.value_tier,
        verifierId: full?.verifier_id,
        proofTrafficId: full?.proof_traffic_id,
      });
    }
    for (const f of taskFindings.slice(0, 10)) {
      if (seenFids.has(f.id)) continue;
      seenFids.add(f.id);
      blocks.push({
        kind: "milestone",
        key: `ms-f-${f.id}`,
        ts: Number(f.created_at || 0),
        order: seq++,
        findingId: f.id,
        severity: f.severity,
        title: f.title,
        stage: f.stage,
        liveness: f.liveness,
        valueTier: f.value_tier,
        verifierId: f.verifier_id,
        proofTrafficId: f.proof_traffic_id,
      });
    }
  }

  blocks.sort((a, b) => a.ts - b.ts || a.order - b.order);
  return { timelineBlocks: blocks, interventionCount: interventions };
}

export function collectActivityWorkers({
  activities,
  intents,
  workerSummaries,
  agents,
}: {
  activities: TaskActivityItem[];
  intents: ExplorationNodeItem[];
  workerSummaries?: WorkerTelemetrySummary[];
  agents?: AgentRecord[];
}): string[] {
  const set = new Set<string>();
  for (const ws of workerSummaries ?? []) {
    if (ws.worker && ws.worker !== "operator") {
      set.add(parseWorkerIdentity(ws.worker, ws.agent_key, agents).slotId);
    }
  }
  for (const act of activities) {
    if (act.worker && act.worker !== "operator") {
      set.add(parseWorkerIdentity(act.worker, act.agent_key, agents).slotId);
    }
  }
  for (const it of intents) {
    if (it.state === "running" && it.owner) {
      set.add(parseWorkerIdentity(it.owner, undefined, agents).slotId);
    }
  }
  return Array.from(set).sort((a, b) => {
    const wa = workerOrderWeight(a);
    const wb = workerOrderWeight(b);
    if (wa !== wb) return wa - wb;
    return a.localeCompare(b);
  });
}

function buildSpansForActivities(
  items: TaskActivityItem[],
  groupKey: string
): { condensed: CondensedActivityStep<TaskActivityItem>[]; spans: WaterfallSpanItem[] } {
  const condensed = condenseActivitySteps(items, groupKey);
  const spans: WaterfallSpanItem[] = [];

  for (let i = 0; i < items.length; i++) {
    const act = items[i];
    const kind = (act.kind || "").trim();
    if (
      kind === "steer_queued" ||
      kind === "steer_applied" ||
      kind === "operator_directive" ||
      kind === "continue"
    ) {
      continue;
    }

    const endMs = Number(act.created_at || 0) * 1000;
    const rawDur = Number(act.duration_ms ?? 0);

    if (kind === "tool_use" || kind === "handoff_start") {
      // Only emit standalone if not paired later in condensed list, so running calls show up!
      const hasResult = items.some(
        (other, j) =>
          j > i &&
          ((kind === "tool_use" && other.kind === "tool_result") ||
            (kind === "handoff_start" && other.kind === "handoff_done")) &&
          ((act.span_id && other.span_id === act.span_id) ||
            (!act.span_id && other.tool === act.tool))
      );
      if (hasResult) continue;
      const readable = formatReadableAction(act);
      spans.push({
        key: String(act.id ?? `${groupKey}-open-${i}`),
        kind: kind === "handoff_start" ? "handoff" : "tool",
        label: readable.badge,
        headline: readable.headline,
        startMs: endMs,
        endMs: endMs + 1000,
        durationMs: 0,
        isError: Boolean(act.is_error),
        tokens: 0,
        spanId: act.span_id,
        parentSpanId: act.parent_span_id,
        agentKey: act.agent_key,
        nodeId: act.node_id ?? null,
        primaryStep: act,
      });
      continue;
    }

    const durMs = Math.max(0, rawDur);
    const startMs = durMs > 0 ? Math.max(0, endMs - durMs) : endMs;
    const readable = formatReadableAction(act);
    const isAnom = isPlannerIdleAnomaly(act) || isLoopBreakerAnomaly(act);

    let spanKind: WaterfallSpanItem["kind"] = "tool";
    if (isAnom) spanKind = "anomaly";
    else if (kind === "assistant") spanKind = "llm";
    else if (kind === "handoff_done") spanKind = "handoff";
    else if (kind === "verification") spanKind = "verification";

    spans.push({
      key: String(act.id ?? `${groupKey}-sp-${i}`),
      kind: spanKind,
      label: readable.badge,
      headline: readable.headline,
      startMs,
      endMs: Math.max(startMs + 250, endMs),
      durationMs: durMs,
      isError: Boolean(act.is_error),
      tokens: (act.input_tokens ?? 0) + (act.output_tokens ?? 0),
      spanId: act.span_id,
      parentSpanId: act.parent_span_id,
      agentKey: act.agent_key,
      nodeId: act.node_id ?? null,
      primaryStep: act,
    });
  }

  return { condensed, spans };
}

export function buildWorkerLanes({
  activities,
  intents,
  intentById,
  runningWorkerSet,
  taskStatus,
  workerFilter,
  overview,
  taskFindings = [],
  agents,
}: {
  activities: TaskActivityItem[];
  intents: ExplorationNodeItem[];
  intentById: Map<number, ExplorationNodeItem>;
  runningWorkerSet: Set<string>;
  taskStatus?: string;
  workerFilter: string;
  overview?: TaskGraphOverview | null;
  taskFindings?: Finding[];
  agents?: AgentRecord[];
}): WorkerLane[] {
  const chronoActs = [...activities].sort((a, b) => {
    const ta = Number(a.created_at || 0);
    const tb = Number(b.created_at || 0);
    if (ta !== tb) return ta - tb;
    return (a.id ?? 0) - (b.id ?? 0);
  });

  const steers = correlateSteerReceipts(chronoActs, agents);

  const summaryBySlot = new Map<string, WorkerTelemetrySummary>();
  for (const ws of overview?.worker_summaries ?? []) {
    const slot = parseWorkerIdentity(ws.worker, ws.agent_key, agents).slotId;
    const prev = summaryBySlot.get(slot);
    if (!prev) {
      summaryBySlot.set(slot, ws);
    } else {
      summaryBySlot.set(slot, {
        ...prev,
        agent_key: ws.last_ts >= prev.last_ts ? ws.agent_key || prev.agent_key : prev.agent_key,
        step_count: prev.step_count + ws.step_count,
        error_count: prev.error_count + ws.error_count,
        input_tokens: prev.input_tokens + ws.input_tokens,
        output_tokens: prev.output_tokens + ws.output_tokens,
        cache_read_tokens: prev.cache_read_tokens + ws.cache_read_tokens,
        total_duration_ms: prev.total_duration_ms + ws.total_duration_ms,
        first_ts: prev.first_ts > 0 && ws.first_ts > 0 ? Math.min(prev.first_ts, ws.first_ts) : prev.first_ts || ws.first_ts,
        last_ts: Math.max(prev.last_ts, ws.last_ts),
        latest_node_id: ws.last_ts >= prev.last_ts ? ws.latest_node_id : prev.latest_node_id,
        has_anomaly: prev.has_anomaly || ws.has_anomaly,
      });
    }
  }

  const anchorsByNode = new Map<number, NodeAnchorBrief[]>();
  for (const an of overview?.anchors ?? []) {
    const arr = anchorsByNode.get(an.node_id) ?? [];
    arr.push(an);
    anchorsByNode.set(an.node_id, arr);
  }

  const factsCountByIntent = new Map<number, number>();
  for (const e of overview?.edges ?? []) {
    if (e.rel === "yields" || e.rel === "derived_from") {
      factsCountByIntent.set(e.src_id, (factsCountByIntent.get(e.src_id) ?? 0) + 1);
    }
  }

  const findingsByNode = new Map<number, Finding[]>();
  for (const f of taskFindings) {
    if (f.node_id != null) {
      const arr = findingsByNode.get(f.node_id) ?? [];
      arr.push(f);
      findingsByNode.set(f.node_id, arr);
    }
  }

  const grouped = new Map<string, TaskActivityItem[]>();
  for (const ws of overview?.worker_summaries ?? []) {
    if (ws.worker && ws.worker !== "operator") {
      const slot = parseWorkerIdentity(ws.worker, ws.agent_key, agents).slotId;
      if (!grouped.has(slot)) grouped.set(slot, []);
    }
  }

  for (const act of chronoActs) {
    if (
      act.kind === "steer_queued" ||
      act.kind === "steer_applied" ||
      act.kind === "operator_directive" ||
      act.kind === "continue" ||
      act.worker === "operator"
    ) {
      continue;
    }
    const slot = parseWorkerIdentity(act.worker || "agent", act.agent_key, agents).slotId;
    const arr = grouped.get(slot) ?? [];
    arr.push(act);
    grouped.set(slot, arr);
  }

  for (const it of intents) {
    if (it.state === "running" && it.owner) {
      const slot = parseWorkerIdentity(it.owner, undefined, agents).slotId;
      if (!grouped.has(slot)) grouped.set(slot, []);
    }
  }

  const runningSlots = new Set<string>();
  for (const rawOwner of runningWorkerSet) {
    runningSlots.add(parseWorkerIdentity(rawOwner, undefined, agents).slotId);
  }

  const lanes: WorkerLane[] = Array.from(grouped.entries()).map(
    ([slotId, rawItems]) => {
      const serverSum = summaryBySlot.get(slotId);
      const { condensed } = buildSpansForActivities(rawItems, `lane-${slotId}`);
      const latestAct = rawItems[rawItems.length - 1] ?? null;
      const latestAgentKeyHint =
        latestAct?.agent_key ||
        (latestAct?.worker?.includes("@")
          ? latestAct.worker.split("@", 2)[1]
          : undefined) ||
        serverSum?.agent_key;

      const runningIntent =
        intents.find(
          (it) =>
            it.state === "running" &&
            parseWorkerIdentity(it.owner || "", undefined, agents).slotId === slotId
        ) ?? null;

      const latestNodeId =
        runningIntent?.id ??
        [...rawItems].reverse().find((a) => a.node_id != null)?.node_id ??
        serverSum?.latest_node_id ??
        null;

      const activeIntent =
        runningIntent ??
        (latestNodeId != null ? intentById.get(latestNodeId) ?? null : null);

      const rawWorkerForIdentity =
        activeIntent?.owner && activeIntent.owner.includes("@")
          ? activeIntent.owner
          : latestAct?.worker || serverSum?.worker || slotId;
      const identity = parseWorkerIdentity(
        rawWorkerForIdentity,
        latestAgentKeyHint,
        agents
      );

      // Build Intent Epochs within this worker slot
      const byEpoch = new Map<string, TaskActivityItem[]>();
      const epochOrder: string[] = [];
      for (const act of rawItems) {
        const key = act.node_id != null ? String(act.node_id) : "unscoped";
        if (!byEpoch.has(key)) {
          byEpoch.set(key, []);
          epochOrder.push(key);
        }
        byEpoch.get(key)!.push(act);
      }
      if (runningIntent) {
        const rk = String(runningIntent.id);
        if (!byEpoch.has(rk)) {
          byEpoch.set(rk, []);
          epochOrder.push(rk);
        }
      }

      const epochs: IntentEpochModel[] = epochOrder.map((epKey) => {
        const nodeId = epKey === "unscoped" ? null : Number(epKey);
        const items = byEpoch.get(epKey) ?? [];
        const intent = nodeId != null ? intentById.get(nodeId) ?? null : null;
        const firstIt = items[0] ?? null;
        const lastIt = items[items.length - 1] ?? null;
        const epAgentKey =
          (intent?.payload?.agent_key as string | undefined) ||
          lastIt?.agent_key ||
          identity.personaKey;
        const epIdentity = parseWorkerIdentity(
          intent?.owner || lastIt?.worker || slotId,
          epAgentKey,
          agents
        );
        const { condensed: epCondensed, spans } = buildSpansForActivities(
          items,
          `epoch-${slotId}-${epKey}`
        );
        const epSteers = steers.filter(
          (sr) =>
            (nodeId != null && sr.nodeId === nodeId) ||
            (nodeId == null && sr.slotId === slotId)
        );
        const epFindings = nodeId != null ? findingsByNode.get(nodeId) ?? [] : [];
        const tsList = items.map((a) => Number(a.created_at || 0)).filter((t) => t > 0);
        const startedAt =
          tsList.length > 0
            ? Math.min(...tsList)
            : intent?.created_at || serverSum?.first_ts || 0;
        const endedAt =
          tsList.length > 0
            ? Math.max(...tsList)
            : intent?.state === "running"
            ? Math.floor(Date.now() / 1000)
            : startedAt;
        const epDurationMs = spans.reduce((s, sp) => s + sp.durationMs, 0);
        const epTokens = items.reduce(
          (s, a) => s + (a.input_tokens ?? 0) + (a.output_tokens ?? 0),
          0
        );
        const epErrors = epCondensed.filter((s) => s.isError).length;

        return {
          key: `${slotId}-${epKey}`,
          nodeId,
          workerSlot: slotId,
          intent,
          summary:
            intent?.summary ||
            (firstIt ? formatReadableAction(firstIt).headline : `${identity.displaySlot} 任务片段`),
          state: intent?.state || (epErrors > 0 ? "blocked" : "done"),
          priority: intent?.priority ?? 50,
          identity: epIdentity,
          anchors: nodeId != null ? anchorsByNode.get(nodeId) ?? [] : [],
          startedAt,
          endedAt: Math.max(startedAt, endedAt),
          condensed: epCondensed,
          spans,
          steers: epSteers,
          findings: epFindings,
          producedFactsCount: nodeId != null ? factsCountByIntent.get(nodeId) ?? 0 : 0,
          errorCount: epErrors,
          tokens: epTokens,
          durationMs: epDurationMs,
        };
      });

      const localErrors = condensed.filter((s) => s.isError).length;
      const localTokens = rawItems.reduce(
        (sum, a) => sum + (a.input_tokens ?? 0) + (a.output_tokens ?? 0),
        0
      );
      const localDuration = rawItems.reduce(
        (sum, a) => sum + (a.duration_ms ?? 0),
        0
      );
      const serverTokens = serverSum
        ? (serverSum.input_tokens || 0) + (serverSum.output_tokens || 0)
        : 0;
      const localFirstTs =
        rawItems.length > 0 ? Number(rawItems[0].created_at || 0) : 0;
      const localLastTs = latestAct
        ? Number(latestAct.created_at || 0)
        : activeIntent?.created_at ?? 0;

      const hasAnomaly =
        Boolean(serverSum?.has_anomaly) ||
        rawItems.some((a) => isPlannerIdleAnomaly(a) || isLoopBreakerAnomaly(a));

      return {
        worker: slotId,
        identity,
        condensed,
        epochs,
        rawCount: Math.max(rawItems.length, serverSum?.step_count ?? 0),
        loadedCount: rawItems.length,
        latestNodeId,
        activeIntent,
        isRunning:
          runningSlots.has(slotId) ||
          (slotId === "planner" &&
            (taskStatus === "running" || taskStatus === "settling")),
        errorCount: Math.max(localErrors, serverSum?.error_count ?? 0),
        hasAnomaly,
        firstTs:
          serverSum?.first_ts && localFirstTs
            ? Math.min(serverSum.first_ts, localFirstTs)
            : serverSum?.first_ts || localFirstTs,
        lastTs: Math.max(localLastTs, serverSum?.last_ts ?? 0),
        totalTokens: Math.max(localTokens, serverTokens),
        totalDurationMs: Math.max(localDuration, serverSum?.total_duration_ms ?? 0),
      };
    }
  );

  lanes.sort((a, b) => {
    const wa = workerOrderWeight(a.worker);
    const wb = workerOrderWeight(b.worker);
    if (wa !== wb) return wa - wb;
    return a.worker.localeCompare(b.worker);
  });

  if (workerFilter === "errors") {
    return lanes.filter((l) => l.errorCount > 0 || l.hasAnomaly);
  }
  if (workerFilter !== "all") {
    const filterSlot = parseWorkerIdentity(workerFilter, undefined, agents).slotId;
    return lanes.filter((l) => l.worker === filterSlot || l.worker === workerFilter);
  }
  return lanes;
}

function classifyFeedRowCategory(
  primary: TaskActivityItem
): Exclude<ExecutionFeedKindFilter, "all" | "error"> {
  const kind = (primary.kind || "").trim();
  const tool = (primary.tool || "").trim();
  if (
    kind === "verification" ||
    tool === "run_verifier" ||
    tool === "report_finding" ||
    tool === "submit_retest_verdict" ||
    tool === "update_finding_intel"
  ) {
    return "verification";
  }
  if (
    kind === "steer_queued" ||
    kind === "steer_applied" ||
    kind === "operator_directive" ||
    kind === "handoff_start" ||
    kind === "handoff_done" ||
    tool === "delegate_to_agent" ||
    tool === "parallel_delegate"
  ) {
    return "steer";
  }
  if (kind === "assistant") {
    return "assistant";
  }
  return "tools";
}

/** Build one clean, paired, newest-first execution stream grouped per worker slot so concurrent runs stay correlated. */
export function buildUnifiedExecutionFeed({
  activities,
  intents = [],
  agents = [],
  taskStatus,
  workerFilter = "all",
  kindFilter = "all",
  searchText = "",
}: {
  activities: TaskActivityItem[];
  intents?: ExplorationNodeItem[];
  agents?: AgentRecord[];
  taskStatus?: string;
  workerFilter?: string;
  kindFilter?: ExecutionFeedKindFilter;
  searchText?: string;
}): ExecutionFeedRow[] {
  const intentById = new Map<number, ExplorationNodeItem>();
  const runningWorkerSet = new Set<string>();
  for (const it of intents) {
    intentById.set(it.id, it);
    if (it.state === "running" && it.owner) {
      runningWorkerSet.add(parseWorkerIdentity(it.owner, undefined, agents).slotId);
    }
  }
  const isTaskRunning = taskStatus === "running" || taskStatus === "settling";

  const bySlot = new Map<string, TaskActivityItem[]>();
  for (const act of activities) {
    const slotId = parseWorkerIdentity(act.worker || "agent", act.agent_key, agents).slotId;
    const arr = bySlot.get(slotId);
    if (arr) arr.push(act);
    else bySlot.set(slotId, [act]);
  }

  const allRows: ExecutionFeedRow[] = [];
  for (const [slotId, slotActs] of bySlot.entries()) {
    const chrono = [...slotActs].sort((a, b) => {
      const ta = Number(a.created_at || 0);
      const tb = Number(b.created_at || 0);
      if (ta !== tb) return ta - tb;
      return (a.id ?? 0) - (b.id ?? 0);
    });
    const condensed = condenseActivitySteps(chrono, slotId);

    for (let idx = 0; idx < condensed.length; idx++) {
      const step = condensed[idx];
      if (
        step.key.endsWith("-thinking") &&
        !(isTaskRunning && runningWorkerSet.has(slotId))
      ) {
        continue;
      }
      const primary = step.primaryStep;
      const key =
        typeof primary.id === "number" ? String(primary.id) : step.key;
      const identity = parseWorkerIdentity(
        primary.worker || slotId,
        step.agentKey || primary.agent_key,
        agents
      );
      const nodeId = primary.node_id ?? null;
      const intentSummary =
        nodeId != null ? intentById.get(nodeId)?.summary : undefined;
      const readable = formatReadableAction({
        ...primary,
        callInput: step.callInput,
      });
      const category = classifyFeedRowCategory(primary);
      const isError = Boolean(
        step.isError ||
          primary.is_error ||
          primary.kind === "error" ||
          isPlannerIdleAnomaly(primary)
      );
      const inFlight = Boolean(
        isTaskRunning &&
          idx === condensed.length - 1 &&
          (primary.kind === "tool_use" || primary.kind === "handoff_start")
      );

      allRows.push({
        key,
        slotId,
        identity,
        nodeId,
        intentSummary,
        badge: readable.badge,
        headline: readable.headline,
        subline: readable.subline || "",
        category,
        isError,
        inFlight,
        ts: step.ts,
        durationMs: step.durationMs,
        inputTokens: primary.input_tokens ?? 0,
        outputTokens: primary.output_tokens ?? 0,
        cacheReadTokens: primary.cache_read_tokens ?? 0,
        callInput: step.callInput,
        primaryStep: primary,
      });
    }
  }

  allRows.sort((a, b) => {
    if (b.ts !== a.ts) return b.ts - a.ts;
    return (b.primaryStep.id ?? 0) - (a.primaryStep.id ?? 0);
  });

  const filterSlot =
    workerFilter !== "all" && workerFilter !== "errors"
      ? parseWorkerIdentity(workerFilter, undefined, agents).slotId
      : "";
  const q = searchText.trim().toLowerCase();

  return allRows.filter((row) => {
    if (workerFilter === "errors" && !row.isError) return false;
    if (
      filterSlot &&
      row.slotId !== filterSlot &&
      row.primaryStep.worker !== workerFilter
    ) {
      return false;
    }
    if (kindFilter === "error" && !row.isError) return false;
    if (
      kindFilter !== "all" &&
      kindFilter !== "error" &&
      row.category !== kindFilter
    ) {
      return false;
    }
    if (!q) return true;
    return (
      row.identity.displaySlot.toLowerCase().includes(q) ||
      row.identity.personaName.toLowerCase().includes(q) ||
      row.badge.toLowerCase().includes(q) ||
      row.headline.toLowerCase().includes(q) ||
      row.subline.toLowerCase().includes(q) ||
      (row.callInput || "").toLowerCase().includes(q) ||
      (row.primaryStep.detail || "").toLowerCase().includes(q) ||
      (row.primaryStep.tool || "").toLowerCase().includes(q) ||
      (row.intentSummary || "").toLowerCase().includes(q) ||
      (row.nodeId != null && `#${row.nodeId}`.includes(q))
    );
  });
}
