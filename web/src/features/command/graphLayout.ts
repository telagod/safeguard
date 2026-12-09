import {
  AgentRecord,
  ExplorationEdgeItem,
  ExplorationNodeItem,
  Finding,
  NodeAnchorBrief,
  TaskGraphOverview,
} from "../../types";
import { ParsedWorkerIdentity, parseWorkerIdentity } from "../../lib/format";

export type GraphFilterMode = "all" | "active" | "loot_lineage";

export type DagNodeKind =
  | "goal"
  | "hint"
  | "intent"
  | "fact"
  | "digest"
  | "fact_cluster"
  | "finding";

export interface PositionedGraphNode {
  id: string;
  numericId: number | null;
  kind: DagNodeKind;
  rawKind: string;
  state: string;
  summary: string;
  priority: number;
  column: number;
  x: number;
  y: number;
  width: number;
  height: number;
  owner: string;
  identity: ParsedWorkerIdentity | null;
  anchors: NodeAnchorBrief[];
  finding?: Finding;
  clusterCount?: number;
  clusterMembers?: ExplorationNodeItem[];
  parentIntentId?: number;
  isActive: boolean;
}

export interface PositionedGraphEdge {
  key: string;
  srcKey: string;
  dstKey: string;
  rel: string;
  isAnimated: boolean;
  isDimmed?: boolean;
}

export interface GraphLayoutResult {
  nodes: PositionedGraphNode[];
  edges: PositionedGraphEdge[];
  width: number;
  height: number;
  stats: {
    goals: number;
    intents: number;
    facts: number;
    findings: number;
    clusteredFacts: number;
  };
}

const COL_WIDTH = 248;
const COL_GAP = 72;
const NODE_GAP_Y = 18;
const PADDING_X = 36;
const PADDING_Y = 32;

function nodeHeight(kind: DagNodeKind, hasAnchors: boolean): number {
  if (kind === "fact_cluster") return 56;
  if (kind === "goal" || kind === "hint") return 80;
  if (kind === "finding") return 96;
  if (kind === "intent") return hasAnchors ? 104 : 88;
  return 76;
}

export function computeLineageSet(
  focusKey: string | null,
  edges: PositionedGraphEdge[]
): Set<string> | null {
  if (!focusKey) return null;
  const set = new Set<string>([focusKey]);

  const parentsOf = new Map<string, string[]>();
  const childrenOf = new Map<string, string[]>();
  for (const e of edges) {
    if (!childrenOf.has(e.srcKey)) childrenOf.set(e.srcKey, []);
    childrenOf.get(e.srcKey)!.push(e.dstKey);
    if (!parentsOf.has(e.dstKey)) parentsOf.set(e.dstKey, []);
    parentsOf.get(e.dstKey)!.push(e.srcKey);
  }

  // BFS upstream
  const upQ: string[] = [focusKey];
  while (upQ.length > 0) {
    const cur = upQ.shift()!;
    for (const p of parentsOf.get(cur) ?? []) {
      if (!set.has(p)) {
        set.add(p);
        upQ.push(p);
      }
    }
  }

  // BFS downstream
  const downQ: string[] = [focusKey];
  while (downQ.length > 0) {
    const cur = downQ.shift()!;
    for (const c of childrenOf.get(cur) ?? []) {
      if (!set.has(c)) {
        set.add(c);
        downQ.push(c);
      }
    }
  }

  return set;
}

export function buildExplorationGraphLayout({
  overview,
  findings = [],
  agents,
  filterMode = "all",
  expandedClusterIds = {},
  searchQuery = "",
}: {
  overview: TaskGraphOverview | null;
  findings?: Finding[];
  agents?: AgentRecord[];
  filterMode?: GraphFilterMode;
  expandedClusterIds?: Record<string, boolean>;
  searchQuery?: string;
}): GraphLayoutResult {
  if (!overview) {
    return {
      nodes: [],
      edges: [],
      width: 640,
      height: 320,
      stats: { goals: 0, intents: 0, facts: 0, findings: 0, clusteredFacts: 0 },
    };
  }

  const rawById = new Map<number, ExplorationNodeItem>();
  const registerNodes = (list: ExplorationNodeItem[] | undefined) => {
    for (const n of list ?? []) {
      rawById.set(n.id, n);
    }
  };
  registerNodes(overview.goals);
  registerNodes(overview.hints);
  registerNodes(overview.intents);
  registerNodes(overview.facts);
  registerNodes(overview.digests);
  registerNodes(overview.findings);

  const anchorsByNode = new Map<number, NodeAnchorBrief[]>();
  for (const an of overview.anchors ?? []) {
    if (!anchorsByNode.has(an.node_id)) anchorsByNode.set(an.node_id, []);
    anchorsByNode.get(an.node_id)!.push(an);
  }

  const findingByNodeId = new Map<number, Finding>();
  for (const f of findings) {
    if (f.node_id != null && !findingByNodeId.has(f.node_id)) {
      findingByNodeId.set(f.node_id, f);
    }
  }

  // Build deduplicated edge list from exploration_edges + implicit finding links
  const rawEdges: ExplorationEdgeItem[] = [...(overview.edges ?? [])];
  const edgeKeys = new Set<string>(
    rawEdges.map((e) => `${e.src_id}->${e.dst_id}:${e.rel}`)
  );

  // Ensure every Finding record has a node representation connected from its intent node
  const virtualFindings: Array<{ key: string; finding: Finding; intentId: number | null }> = [];
  const findingGraphNodes = overview.findings ?? [];
  for (const f of findings) {
    const hasGraphNode = findingGraphNodes.some((gn) => gn.id === f.node_id || gn.summary === f.title);
    if (!hasGraphNode) {
      virtualFindings.push({
        key: `vf-${f.id}`,
        finding: f,
        intentId: f.node_id ?? null,
      });
    }
  }

  // Build parent -> child adjacency for cycle-safe wave calculation
  const outgoing = new Map<number, ExplorationEdgeItem[]>();
  const incoming = new Map<number, ExplorationEdgeItem[]>();
  for (const e of rawEdges) {
    if (e.src_id === e.dst_id) continue;
    if (!outgoing.has(e.src_id)) outgoing.set(e.src_id, []);
    outgoing.get(e.src_id)!.push(e);
    if (!incoming.has(e.dst_id)) incoming.set(e.dst_id, []);
    incoming.get(e.dst_id)!.push(e);
  }

  // Filter visibility before clustering
  const visibleRealIds = new Set<number>();
  const visibleVirtualKeys = new Set<string>();

  if (filterMode === "loot_lineage") {
    const queue: number[] = [];
    for (const fn of findingGraphNodes) {
      visibleRealIds.add(fn.id);
      queue.push(fn.id);
    }
    for (const vf of virtualFindings) {
      visibleVirtualKeys.add(vf.key);
      if (vf.intentId != null && rawById.has(vf.intentId)) {
        visibleRealIds.add(vf.intentId);
        queue.push(vf.intentId);
      }
    }
    while (queue.length > 0) {
      const cur = queue.shift()!;
      for (const e of incoming.get(cur) ?? []) {
        if (!visibleRealIds.has(e.src_id) && rawById.has(e.src_id)) {
          visibleRealIds.add(e.src_id);
          queue.push(e.src_id);
        }
      }
    }
  } else if (filterMode === "active") {
    const queue: number[] = [];
    for (const g of overview.goals ?? []) visibleRealIds.add(g.id);
    for (const it of overview.intents ?? []) {
      if (it.state === "running" || it.state === "open" || it.state === "blocked") {
        visibleRealIds.add(it.id);
        queue.push(it.id);
      }
    }
    // Upstream + immediate 1-hop downstream facts/findings of active intents
    const upQ = [...queue];
    while (upQ.length > 0) {
      const cur = upQ.shift()!;
      for (const e of incoming.get(cur) ?? []) {
        if (!visibleRealIds.has(e.src_id) && rawById.has(e.src_id)) {
          visibleRealIds.add(e.src_id);
          upQ.push(e.src_id);
        }
      }
    }
    for (const nid of queue) {
      for (const e of outgoing.get(nid) ?? []) {
        if (rawById.has(e.dst_id)) visibleRealIds.add(e.dst_id);
      }
    }
    for (const vf of virtualFindings) {
      if (vf.intentId == null || visibleRealIds.has(vf.intentId)) {
        visibleVirtualKeys.add(vf.key);
      }
    }
  } else {
    for (const id of rawById.keys()) visibleRealIds.add(id);
    for (const vf of virtualFindings) visibleVirtualKeys.add(vf.key);
  }

  // Search filter highlights matching nodes + keeps ancestors/descendants connected if non-empty
  const needle = searchQuery.trim().toLowerCase();
  if (needle) {
    const matchedIds = new Set<number>();
    for (const id of visibleRealIds) {
      const n = rawById.get(id)!;
      const anchorStr = (anchorsByNode.get(id) ?? []).map((a) => a.host).join(" ");
      if (
        `#${n.id}`.includes(needle) ||
        n.summary.toLowerCase().includes(needle) ||
        n.owner.toLowerCase().includes(needle) ||
        anchorStr.toLowerCase().includes(needle)
      ) {
        matchedIds.add(id);
      }
    }
    for (const vf of virtualFindings) {
      if (!visibleVirtualKeys.has(vf.key)) continue;
      if (
        `#${vf.finding.id}`.includes(needle) ||
        vf.finding.title.toLowerCase().includes(needle)
      ) {
        if (vf.intentId != null) matchedIds.add(vf.intentId);
      } else {
        visibleVirtualKeys.delete(vf.key);
      }
    }
    if (matchedIds.size > 0 || visibleVirtualKeys.size === 0) {
      const lineageKeep = new Set<number>(matchedIds);
      const q = [...matchedIds];
      while (q.length > 0) {
        const cur = q.shift()!;
        for (const e of incoming.get(cur) ?? []) {
          if (visibleRealIds.has(e.src_id) && !lineageKeep.has(e.src_id)) {
            lineageKeep.add(e.src_id);
            q.push(e.src_id);
          }
        }
      }
      for (const id of Array.from(visibleRealIds)) {
        if (!lineageKeep.has(id)) visibleRealIds.delete(id);
      }
    }
  }

  // Cycle-safe wave depth computation for Intents (bounded 1..=3)
  const intentDepth = new Map<number, number>();
  const intentIds = Array.from(visibleRealIds).filter(
    (id) => rawById.get(id)?.kind === "intent"
  );
  // Seed roots (no intent parent) at depth 1
  const bfsQueue: number[] = [];
  for (const iid of intentIds) {
    const hasIntentParent = (incoming.get(iid) ?? []).some(
      (e) => visibleRealIds.has(e.src_id) && rawById.get(e.src_id)?.kind === "intent"
    );
    if (!hasIntentParent) {
      intentDepth.set(iid, 1);
      bfsQueue.push(iid);
    }
  }
  // If cycle caused no seed, seed lowest ID
  for (const iid of intentIds) {
    if (!intentDepth.has(iid)) {
      intentDepth.set(iid, 1);
      bfsQueue.push(iid);
    }
  }
  const visitedEdges = new Set<string>();
  while (bfsQueue.length > 0) {
    const cur = bfsQueue.shift()!;
    const curD = intentDepth.get(cur) ?? 1;
    for (const e of outgoing.get(cur) ?? []) {
      const ek = `${e.src_id}->${e.dst_id}`;
      if (visitedEdges.has(ek)) continue;
      visitedEdges.add(ek);
      const dst = rawById.get(e.dst_id);
      if (dst && dst.kind === "intent" && visibleRealIds.has(dst.id)) {
        const nextD = Math.min(3, curD + 1);
        if ((intentDepth.get(dst.id) ?? 0) < nextD) {
          intentDepth.set(dst.id, nextD);
          bfsQueue.push(dst.id);
        }
      }
    }
  }

  let maxIntentCol = 1;
  for (const d of intentDepth.values()) {
    if (d > maxIntentCol) maxIntentCol = d;
  }
  const factCol = maxIntentCol + 1;
  const findingCol = maxIntentCol + 2;

  // Anti-hairball leaf Fact clustering per parent Intent:
  // Any leaf Fact/Digest node (no outgoing edge to any Finding/other visible node)
  // sharing a single parent Intent gets collapsed if count > 4 and cluster isn't expanded.
  const leafFactsByParent = new Map<number, ExplorationNodeItem[]>();
  const collapsedFactIds = new Set<number>();
  for (const id of visibleRealIds) {
    const n = rawById.get(id)!;
    if (n.kind !== "fact" && n.kind !== "digest") continue;
    const hasVisibleOut = (outgoing.get(id) ?? []).some((e) =>
      visibleRealIds.has(e.dst_id)
    );
    const linkedFinding = findingByNodeId.has(id);
    if (hasVisibleOut || linkedFinding) continue;

    const intentParents = (incoming.get(id) ?? [])
      .map((e) => e.src_id)
      .filter((pid) => visibleRealIds.has(pid) && rawById.get(pid)?.kind === "intent");
    if (intentParents.length === 1) {
      const pid = intentParents[0];
      if (!leafFactsByParent.has(pid)) leafFactsByParent.set(pid, []);
      leafFactsByParent.get(pid)!.push(n);
    }
  }

  interface DraftNode {
    id: string;
    numericId: number | null;
    kind: DagNodeKind;
    rawKind: string;
    state: string;
    summary: string;
    priority: number;
    column: number;
    owner: string;
    identity: ParsedWorkerIdentity | null;
    anchors: NodeAnchorBrief[];
    finding?: Finding;
    clusterCount?: number;
    clusterMembers?: ExplorationNodeItem[];
    parentIntentId?: number;
    isActive: boolean;
  }

  const draftNodes: DraftNode[] = [];
  const draftEdges: PositionedGraphEdge[] = [];
  let clusteredFacts = 0;

  for (const [pid, group] of leafFactsByParent.entries()) {
    const clusterKey = `cluster-intent-${pid}`;
    if (group.length > 4 && !expandedClusterIds[clusterKey]) {
      const sorted = [...group].sort((a, b) => b.id - a.id);
      const hidden = sorted.slice(2);
      for (const h of hidden) collapsedFactIds.add(h.id);
      clusteredFacts += hidden.length;

      const parentIntent = rawById.get(pid);
      draftNodes.push({
        id: clusterKey,
        numericId: null,
        kind: "fact_cluster",
        rawKind: "fact_cluster",
        state: "valid",
        summary: `+${hidden.length} 条关联事实（点击展开详情）`,
        priority: 40,
        column: factCol,
        owner: parentIntent?.owner || "",
        identity: null,
        anchors: [],
        clusterCount: hidden.length,
        clusterMembers: hidden,
        parentIntentId: pid,
        isActive: false,
      });
      draftEdges.push({
        key: `e-${pid}-${clusterKey}`,
        srcKey: `n-${pid}`,
        dstKey: clusterKey,
        rel: "yields",
        isAnimated: parentIntent?.state === "running",
      });
    }
  }

  for (const id of visibleRealIds) {
    if (collapsedFactIds.has(id)) continue;
    const n = rawById.get(id)!;
    const rawKind = (n.kind || "fact").toLowerCase();
    let kind: DagNodeKind = "fact";
    let column = factCol;
    if (rawKind === "goal") {
      kind = "goal";
      column = 0;
    } else if (rawKind === "hint") {
      kind = "hint";
      column = 0;
    } else if (rawKind === "intent") {
      kind = "intent";
      column = intentDepth.get(n.id) ?? 1;
    } else if (rawKind === "finding") {
      kind = "finding";
      column = findingCol;
    } else if (rawKind === "digest") {
      kind = "digest";
      column = factCol;
    }

    const identity =
      n.owner && n.owner !== "planner" && n.owner !== "operator"
        ? parseWorkerIdentity(
            n.owner,
            n.payload?.agent_key as string | undefined,
            agents
          )
        : n.owner === "planner"
        ? parseWorkerIdentity("planner", "planner", agents)
        : null;

    const matchedFinding =
      findingByNodeId.get(n.id) ??
      findings.find((f) => kind === "finding" && f.title === n.summary);

    draftNodes.push({
      id: `n-${n.id}`,
      numericId: n.id,
      kind,
      rawKind,
      state: n.state || "open",
      summary: n.summary,
      priority: n.priority ?? 50,
      column,
      owner: n.owner || "",
      identity,
      anchors: anchorsByNode.get(n.id) ?? [],
      finding: matchedFinding,
      isActive: n.state === "running",
    });
  }

  for (const vf of virtualFindings) {
    if (!visibleVirtualKeys.has(vf.key)) continue;
    draftNodes.push({
      id: vf.key,
      numericId: null,
      kind: "finding",
      rawKind: "finding",
      state: vf.finding.liveness === "live" ? "live" : vf.finding.status || "open",
      summary: vf.finding.title,
      priority: 100,
      column: findingCol,
      owner: "",
      identity: null,
      anchors: [],
      finding: vf.finding,
      isActive: vf.finding.liveness === "live",
    });
    if (vf.intentId != null && visibleRealIds.has(vf.intentId) && !collapsedFactIds.has(vf.intentId)) {
      draftEdges.push({
        key: `ve-${vf.intentId}-${vf.key}`,
        srcKey: `n-${vf.intentId}`,
        dstKey: vf.key,
        rel: "proves",
        isAnimated: false,
      });
    }
  }

  const nodeMap = new Map<string, DraftNode>();
  for (const dn of draftNodes) nodeMap.set(dn.id, dn);

  const seenEdge = new Set<string>(draftEdges.map((e) => e.key));
  for (const e of rawEdges) {
    if (!visibleRealIds.has(e.src_id) || !visibleRealIds.has(e.dst_id)) continue;
    if (collapsedFactIds.has(e.src_id) || collapsedFactIds.has(e.dst_id)) continue;
    const sk = `n-${e.src_id}`;
    const dk = `n-${e.dst_id}`;
    if (!nodeMap.has(sk) || !nodeMap.has(dk)) continue;
    const ek = `${sk}->${dk}:${e.rel}`;
    if (seenEdge.has(ek)) continue;
    seenEdge.add(ek);
    const dstNode = nodeMap.get(dk)!;
    draftEdges.push({
      key: ek,
      srcKey: sk,
      dstKey: dk,
      rel: e.rel,
      isAnimated: dstNode.isActive || nodeMap.get(sk)?.isActive === true,
    });
  }

  // Group into columns & barycenter-sort columns > 0 to reduce crossings
  const colBuckets = new Map<number, DraftNode[]>();
  for (const dn of draftNodes) {
    if (!colBuckets.has(dn.column)) colBuckets.set(dn.column, []);
    colBuckets.get(dn.column)!.push(dn);
  }
  const cols = Array.from(colBuckets.keys()).sort((a, b) => a - b);

  // Initial sort within column: running first, then priority/numericId
  for (const col of cols) {
    colBuckets.get(col)!.sort((a, b) => {
      if (a.isActive !== b.isActive) return a.isActive ? -1 : 1;
      if (a.kind !== b.kind) {
        const order = { goal: 0, hint: 1, intent: 2, fact: 3, digest: 4, fact_cluster: 5, finding: 6 };
        return (order[a.kind] ?? 9) - (order[b.kind] ?? 9);
      }
      if (b.priority !== a.priority) return b.priority - a.priority;
      return (b.numericId ?? 0) - (a.numericId ?? 0);
    });
  }

  // Barycenter pass left-to-right based on parent index in earlier columns
  const rowIndexById = new Map<string, number>();
  const parentsOfKey = new Map<string, string[]>();
  for (const e of draftEdges) {
    if (!parentsOfKey.has(e.dstKey)) parentsOfKey.set(e.dstKey, []);
    parentsOfKey.get(e.dstKey)!.push(e.srcKey);
  }
  for (let pass = 0; pass < cols.length; pass++) {
    const col = cols[pass];
    const bucket = colBuckets.get(col)!;
    if (pass > 0) {
      bucket.sort((a, b) => {
        const pa = (parentsOfKey.get(a.id) ?? [])
          .map((pid) => rowIndexById.get(pid))
          .filter((idx): idx is number => idx !== undefined);
        const pb = (parentsOfKey.get(b.id) ?? [])
          .map((pid) => rowIndexById.get(pid))
          .filter((idx): idx is number => idx !== undefined);
        const ba = pa.length > 0 ? pa.reduce((s, v) => s + v, 0) / pa.length : 1e6;
        const bb = pb.length > 0 ? pb.reduce((s, v) => s + v, 0) / pb.length : 1e6;
        if (Math.abs(ba - bb) > 0.01) return ba - bb;
        if (a.isActive !== b.isActive) return a.isActive ? -1 : 1;
        return (b.numericId ?? 0) - (a.numericId ?? 0);
      });
    }
    bucket.forEach((n, idx) => rowIndexById.set(n.id, idx));
  }

  // Assign pixel coordinates with equal compact vertical centers
  const colHeights = new Map<number, number>();
  let maxColH = 0;
  for (const col of cols) {
    const bucket = colBuckets.get(col)!;
    let h = 0;
    bucket.forEach((dn, idx) => {
      h += nodeHeight(dn.kind, dn.anchors.length > 0);
      if (idx + 1 < bucket.length) h += NODE_GAP_Y;
    });
    colHeights.set(col, h);
    if (h > maxColH) maxColH = h;
  }

  const positionedNodes: PositionedGraphNode[] = [];
  let maxRight = 0;
  cols.forEach((col, colVisualIdx) => {
    const bucket = colBuckets.get(col)!;
    const x = PADDING_X + colVisualIdx * (COL_WIDTH + COL_GAP);
    const totalColH = colHeights.get(col) ?? 0;
    let y = PADDING_Y + Math.max(0, (maxColH - totalColH) / 2);
    for (const dn of bucket) {
      const h = nodeHeight(dn.kind, dn.anchors.length > 0);
      positionedNodes.push({
        ...dn,
        x,
        y,
        width: COL_WIDTH,
        height: h,
      });
      y += h + NODE_GAP_Y;
    }
    maxRight = Math.max(maxRight, x + COL_WIDTH + PADDING_X);
  });

  // Unused check guard to satisfy noUnusedLocals if needed
  void edgeKeys;

  return {
    nodes: positionedNodes,
    edges: draftEdges,
    width: Math.max(680, maxRight),
    height: Math.max(360, maxColH + PADDING_Y * 2),
    stats: {
      goals: positionedNodes.filter((n) => n.kind === "goal" || n.kind === "hint").length,
      intents: positionedNodes.filter((n) => n.kind === "intent").length,
      facts:
        positionedNodes.filter((n) => n.kind === "fact" || n.kind === "digest").length +
        clusteredFacts,
      findings: positionedNodes.filter((n) => n.kind === "finding").length,
      clusteredFacts,
    },
  };
}
