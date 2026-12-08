import {
  CondensedActivityStep,
  condenseActivitySteps,
  workerOrderWeight,
} from "../../lib/format";
import {
  ConversationMessage,
  ExplorationNodeItem,
  Finding,
  TaskActivityItem,
} from "../../types";

export type MissionFeedTab = "all" | "chat" | "loot" | "stream";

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
      ts: number;
      order: number;
      worker: string;
      nodeId: number | null;
      instruction: string;
      applied: TaskActivityItem | null;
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
    };

export interface WorkerLane {
  worker: string;
  condensed: CondensedActivityStep<TaskActivityItem>[];
  rawCount: number;
  latestNodeId: number | null;
  activeIntent: ExplorationNodeItem | null;
  isRunning: boolean;
  errorCount: number;
  hasAnomaly: boolean;
  lastTs: number;
  totalTokens: number;
}

export function isPlannerIdleAnomaly(act: TaskActivityItem): boolean {
  if (act.worker !== "planner") return false;
  const txt = `${act.summary || ""} ${act.detail || ""}`;
  return (
    txt.includes("0 个意图") ||
    txt.includes("空转") ||
    txt.includes("暂无可执行意图")
  );
}

export function buildTimelineBlocks({
  activities,
  messages,
  liveMilestones,
  taskFindings,
  feedTab,
}: {
  activities: TaskActivityItem[];
  messages: ConversationMessage[];
  liveMilestones: LiveFindingMilestone[];
  taskFindings: Finding[];
  feedTab: MissionFeedTab;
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

  const appliedEvents = chronoActs.filter((a) => a.kind === "steer_applied");
  const matchedAppliedSet = new Set<TaskActivityItem>();
  let interventions = 0;

  for (const act of chronoActs) {
    if (act.kind === "steer_queued") {
      const match = appliedEvents.find(
        (ap) =>
          !matchedAppliedSet.has(ap) &&
          (act.node_id == null || ap.node_id === act.node_id) &&
          Number(ap.created_at || 0) >= Number(act.created_at || 0) - 2 &&
          (act.id == null || ap.id == null || ap.id > act.id)
      );
      if (match) matchedAppliedSet.add(match);
      interventions++;
      blocks.push({
        kind: "steer_receipt",
        key: `steer-q-${act.id ?? act.created_at}-${seq}`,
        ts: Number(act.created_at || 0),
        order: seq++,
        worker: act.worker || "worker",
        nodeId: act.node_id ?? null,
        instruction: act.detail || act.summary,
        applied: match ?? null,
      });
    }
  }

  for (const act of chronoActs) {
    if (act.kind === "steer_applied" && !matchedAppliedSet.has(act)) {
      interventions++;
      blocks.push({
        kind: "steer_receipt",
        key: `steer-a-${act.id ?? act.created_at}-${seq}`,
        ts: Number(act.created_at || 0),
        order: seq++,
        worker: act.worker || "worker",
        nodeId: act.node_id ?? null,
        instruction: act.detail || act.summary,
        applied: act,
      });
    } else if (act.kind === "operator_directive" || act.kind === "continue") {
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

  if (feedTab === "all") {
    let curGroup: {
      worker: string;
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
        key: `grp-${curGroup.worker}-${first.id ?? curGroup.startTs}-${seq}`,
        ts: curGroup.endTs,
        order: seq++,
        worker: curGroup.worker,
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
      const nodeId = act.node_id ?? null;
      const ts = Number(act.created_at || 0);
      const isErr = Boolean(act.is_error);
      const isAnom = isPlannerIdleAnomaly(act);

      if (isErr || isAnom) {
        flushGroup();
        blocks.push({
          kind: "exec_group",
          key: `hl-${worker}-${act.id ?? ts}-${seq}`,
          ts,
          order: seq++,
          worker,
          nodeId,
          items: [act],
          hasError: isErr,
          isAnomaly: isAnom,
        });
        continue;
      }

      const canJoin =
        curGroup &&
        curGroup.worker === worker &&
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

    const seenFids = new Set<number>();
    for (const m of liveMilestones) {
      if (seenFids.has(m.finding_id)) continue;
      seenFids.add(m.finding_id);
      blocks.push({
        kind: "milestone",
        key: `ms-${m.finding_id}`,
        ts: m.ts,
        order: seq++,
        findingId: m.finding_id,
        severity: m.severity,
        title: m.title,
      });
    }
    for (const f of taskFindings.slice(0, 8)) {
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
      });
    }
  }

  blocks.sort((a, b) => a.ts - b.ts || a.order - b.order);
  return { timelineBlocks: blocks, interventionCount: interventions };
}

export function collectActivityWorkers({
  activities,
  intents,
}: {
  activities: TaskActivityItem[];
  intents: ExplorationNodeItem[];
}): string[] {
  const set = new Set<string>();
  for (const act of activities) {
    if (act.worker && act.worker !== "operator") set.add(act.worker);
  }
  for (const it of intents) {
    if (it.state === "running" && it.owner) set.add(it.owner);
  }
  return Array.from(set).sort((a, b) => {
    const wa = workerOrderWeight(a);
    const wb = workerOrderWeight(b);
    if (wa !== wb) return wa - wb;
    return a.localeCompare(b);
  });
}

export function buildWorkerLanes({
  activities,
  intents,
  intentById,
  runningWorkerSet,
  taskStatus,
  workerFilter,
}: {
  activities: TaskActivityItem[];
  intents: ExplorationNodeItem[];
  intentById: Map<number, ExplorationNodeItem>;
  runningWorkerSet: Set<string>;
  taskStatus?: string;
  workerFilter: string;
}): WorkerLane[] {
  const chronoActs = [...activities].sort((a, b) => {
    const ta = Number(a.created_at || 0);
    const tb = Number(b.created_at || 0);
    if (ta !== tb) return ta - tb;
    return (a.id ?? 0) - (b.id ?? 0);
  });

  const grouped = new Map<string, TaskActivityItem[]>();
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
    const w = act.worker || "agent";
    const arr = grouped.get(w) ?? [];
    arr.push(act);
    grouped.set(w, arr);
  }

  for (const it of intents) {
    if (it.state === "running" && it.owner && !grouped.has(it.owner)) {
      grouped.set(it.owner, []);
    }
  }

  const lanes: WorkerLane[] = Array.from(grouped.entries()).map(
    ([worker, rawItems]) => {
      const condensed = condenseActivitySteps(rawItems, `lane-${worker}`);
      const latestAct = rawItems[rawItems.length - 1] ?? null;
      const runningIntent =
        intents.find((it) => it.owner === worker && it.state === "running") ??
        null;
      const latestNodeId =
        runningIntent?.id ??
        [...rawItems].reverse().find((a) => a.node_id != null)?.node_id ??
        null;
      const activeIntent =
        runningIntent ??
        (latestNodeId != null ? intentById.get(latestNodeId) ?? null : null);
      const errorCount = condensed.filter((s) => s.isError).length;
      const hasAnomaly = rawItems.some((a) => isPlannerIdleAnomaly(a));
      const lastTs = latestAct
        ? Number(latestAct.created_at || 0)
        : activeIntent?.created_at ?? 0;
      const totalTokens = rawItems.reduce(
        (sum, a) => sum + (a.input_tokens ?? 0) + (a.output_tokens ?? 0),
        0
      );
      return {
        worker,
        condensed,
        rawCount: rawItems.length,
        latestNodeId,
        activeIntent,
        isRunning:
          runningWorkerSet.has(worker) ||
          (worker === "planner" &&
            (taskStatus === "running" || taskStatus === "settling")),
        errorCount,
        hasAnomaly,
        lastTs,
        totalTokens,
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
    return lanes.filter((l) => l.worker === workerFilter);
  }
  return lanes;
}
