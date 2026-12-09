import { describe, expect, it } from "bun:test";
import { buildExplorationGraphLayout } from "../src/features/command/graphLayout";
import { ExplorationNodeItem, Finding, TaskGraphOverview } from "../src/types";

function makeBaseOverview(): TaskGraphOverview {
  const goals: ExplorationNodeItem[] = [
    { id: 1, kind: "goal", state: "open", priority: 100, summary: "Audit target", owner: "planner", created_at: 10 },
  ];
  const intents: ExplorationNodeItem[] = [
    { id: 10, kind: "intent", state: "running", priority: 90, summary: "Inspect auth", owner: "worker-1", created_at: 20 },
    { id: 11, kind: "intent", state: "done", priority: 80, summary: "Inspect static JS", owner: "worker-2", created_at: 21 },
  ];
  // 6 leaf facts on intent #10 (should collapse into cluster) + 1 evidenced fact on #11
  const facts: ExplorationNodeItem[] = [];
  const edges = [
    { src_id: 1, dst_id: 10, rel: "spawns" },
    { src_id: 1, dst_id: 11, rel: "spawns" },
    // Introduce a cycle between intents to test cycle safety
    { src_id: 10, dst_id: 11, rel: "derived_from" },
    { src_id: 11, dst_id: 10, rel: "derived_from" },
  ];
  for (let i = 0; i < 6; i++) {
    const fid = 100 + i;
    facts.push({
      id: fid,
      kind: "fact",
      state: "valid",
      priority: 50,
      summary: `Leaf fact ${i}`,
      owner: "worker-1",
      created_at: 30 + i,
    });
    edges.push({ src_id: 10, dst_id: fid, rel: "yields" });
  }
  const evidencedFact: ExplorationNodeItem = {
    id: 200,
    kind: "fact",
    state: "valid",
    priority: 60,
    summary: "Found OpenAI key in bundle",
    owner: "worker-2",
    created_at: 40,
  };
  facts.push(evidencedFact);
  edges.push({ src_id: 11, dst_id: 200, rel: "yields" });

  const findingNode: ExplorationNodeItem = {
    id: 300,
    kind: "finding",
    state: "open",
    priority: 100,
    summary: "Leaked OpenAI Key",
    owner: "worker-2",
    created_at: 50,
  };
  edges.push({ src_id: 200, dst_id: 300, rel: "proves" });

  return {
    task: { id: 1, max_workers: 2 },
    round_no: 2,
    coverage: { scoped_total: 2, tested_total: 2, coverage_pct: 100 },
    constraints: [],
    goals,
    intents,
    facts,
    findings: [findingNode],
    hints: [],
    edges,
  };
}

describe("graphLayout", () => {
  it("handles cyclic edges without hanging and collapses >4 leaf facts into cluster nodes", () => {
    const overview = makeBaseOverview();
    const layout = buildExplorationGraphLayout({
      overview,
      filterMode: "all",
    });

    const cluster = layout.nodes.find((n) => n.kind === "fact_cluster");
    expect(cluster).toBeDefined();
    expect(cluster?.clusterCount).toBe(4); // 6 leaf facts -> 2 shown + 4 clustered
    expect(layout.stats.facts).toBe(7); // total still counted accurately

    const goalNode = layout.nodes.find((n) => n.id === "n-1")!;
    const intentNode = layout.nodes.find((n) => n.id === "n-10")!;
    const findingNode = layout.nodes.find((n) => n.id === "n-300")!;
    expect(goalNode.x).toBeLessThan(intentNode.x);
    expect(intentNode.x).toBeLessThan(cluster!.x);
    expect(cluster!.x).toBeLessThan(findingNode.x);

    // Expanding cluster restores all 6 leaf facts
    const expanded = buildExplorationGraphLayout({
      overview,
      filterMode: "all",
      expandedClusterIds: { [cluster!.id]: true },
    });
    expect(expanded.nodes.some((n) => n.kind === "fact_cluster")).toBe(false);
    expect(expanded.nodes.filter((n) => n.kind === "fact").length).toBe(7);
  });

  it("filters strictly to finding lineage in loot_lineage mode", () => {
    const overview = makeBaseOverview();
    const findings: Finding[] = [
      {
        id: 1,
        task_id: 1,
        node_id: 300,
        asset_id: null,
        title: "Leaked OpenAI Key",
        severity: "critical",
        vuln_type: "api_key_leak",
        status: "confirmed",
        summary: "Confirmed live",
        evidence: {},
        report_md: "",
        stage: "verified",
        liveness: "live",
        value_tier: "P0",
        created_at: 50,
        updated_at: 51,
      },
    ];
    const layout = buildExplorationGraphLayout({
      overview,
      findings,
      filterMode: "loot_lineage",
    });

    // Leaf facts 100..105 have no path to Finding #300 and must be pruned
    expect(layout.nodes.some((n) => n.numericId === 100)).toBe(false);
    expect(layout.nodes.some((n) => n.numericId === 200)).toBe(true);
    expect(layout.nodes.some((n) => n.numericId === 300)).toBe(true);
    expect(layout.nodes.some((n) => n.numericId === 1)).toBe(true);
  });
});
