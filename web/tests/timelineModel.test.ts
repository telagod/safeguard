import { describe, expect, it } from "bun:test";
import { parseWorkerIdentity } from "../src/lib/format";
import {
  buildSwarmWaterfallModel,
  buildTimelineBlocks,
  buildWorkerLanes,
} from "../src/features/command/timelineModel";
import {
  AgentRecord,
  ExplorationNodeItem,
  Finding,
  TaskActivityItem,
  TaskGraphOverview,
} from "../src/types";

const MOCK_AGENTS: AgentRecord[] = [
  {
    key: "api_auditor",
    name: "API 接口审计专家",
    role: "specialist",
    description: "",
    avatar: "shield",
    color: "indigo",
    is_builtin: false,
    enabled: true,
    system_prompt: "",
    wrapup_prompt: "",
    tool_groups: [],
    tools: [],
    scripts: [],
    skills: [],
    mcp_servers: [],
    llm_profile_id: null,
    max_turns: 16,
    timeout_seconds: 300,
    created_at: 1,
    updated_at: 1,
  },
];

describe("timelineModel", () => {
  it("normalizes canonical worker slots and specialist personas", () => {
    const w1Spec = parseWorkerIdentity("worker-1@api_auditor", undefined, MOCK_AGENTS);
    expect(w1Spec.slotId).toBe("worker-1");
    expect(w1Spec.displaySlot).toBe("worker-1");
    expect(w1Spec.personaKey).toBe("api_auditor");
    expect(w1Spec.personaName).toBe("API 接口审计专家");
    expect(w1Spec.avatar).toBe("shield");
    expect(w1Spec.color).toBe("indigo");

    const planner = parseWorkerIdentity("planner");
    expect(planner.isPlanner).toBe(true);
    expect(planner.displaySlot).toBe("Planner");

    const verifier = parseWorkerIdentity("verifier");
    expect(verifier.isVerifier).toBe(true);
    expect(verifier.displaySlot).toBe("Verifier");

    const retester = parseWorkerIdentity("retester-17");
    expect(retester.isRetester).toBe(true);
    expect(retester.slotId).toBe("retester");
  });

  it("merges untruncated worker_summaries even when ring buffer is truncated", () => {
    const intents: ExplorationNodeItem[] = [
      {
        id: 101,
        kind: "intent",
        state: "running",
        priority: 90,
        summary: "Audit JWT endpoint",
        owner: "worker-1@api_auditor",
        payload: { agent_key: "api_auditor" },
        created_at: 1000,
      },
    ];
    const overview: TaskGraphOverview = {
      task: { id: 1, max_workers: 2 },
      round_no: 2,
      coverage: { scoped_total: 4, tested_total: 2, coverage_pct: 50 },
      constraints: [],
      goals: [{ id: 1, kind: "goal", state: "open", priority: 100, summary: "Audit", owner: "planner", created_at: 990 }],
      intents,
      facts: [],
      findings: [],
      hints: [],
      anchors: [
        { node_id: 101, asset_id: 55, host: "api.target.test", port: 443, category: "api_service" },
      ],
      worker_summaries: [
        {
          worker: "worker-1@api_auditor",
          agent_key: "api_auditor",
          step_count: 42,
          error_count: 3,
          input_tokens: 15_000,
          output_tokens: 3_500,
          cache_read_tokens: 8_000,
          total_duration_ms: 19_400,
          first_ts: 1000,
          last_ts: 1080,
          latest_node_id: 101,
          latest_tool: "web_fetch",
          latest_kind: "tool_result",
          latest_summary: "200 OK",
          has_anomaly: false,
        },
      ],
    };

    // Local buffer only kept 2 most recent rows
    const recentActivities: TaskActivityItem[] = [
      {
        id: 501,
        task_id: 1,
        node_id: 101,
        worker: "worker-1@api_auditor",
        agent_key: "api_auditor",
        kind: "tool_use",
        tool: "web_fetch",
        summary: "call web_fetch",
        detail: '{"url":"https://api.target.test/v1/login"}',
        span_id: "call_501",
        created_at: 1078,
      },
      {
        id: 502,
        task_id: 1,
        node_id: 101,
        worker: "worker-1@api_auditor",
        agent_key: "api_auditor",
        kind: "tool_result",
        tool: "web_fetch",
        summary: "web_fetch: 200 OK",
        detail: "OK",
        span_id: "call_501",
        duration_ms: 340,
        input_tokens: 100,
        output_tokens: 25,
        created_at: 1080,
      },
    ];

    const lanes = buildWorkerLanes({
      activities: recentActivities,
      intents,
      intentById: new Map([[101, intents[0]]]),
      runningWorkerSet: new Set(["worker-1"]),
      taskStatus: "running",
      workerFilter: "all",
      overview,
      agents: MOCK_AGENTS,
    });

    expect(lanes.length).toBe(1);
    const w1 = lanes[0];
    expect(w1.worker).toBe("worker-1");
    expect(w1.rawCount).toBe(42);
    expect(w1.errorCount).toBe(3);
    expect(w1.totalTokens).toBe(18_500);
    expect(w1.totalDurationMs).toBe(19_400);
    expect(w1.epochs.length).toBe(1);
    expect(w1.epochs[0].anchors[0].host).toBe("api.target.test");
    expect(w1.epochs[0].spans.some((s) => s.durationMs === 340)).toBe(true);

    const wf = buildSwarmWaterfallModel({
      activities: recentActivities,
      overview,
      agents: MOCK_AGENTS,
      taskStatus: "running",
    });
    expect(wf.tracks.length).toBe(1);
    expect(wf.tracks[0].slotId).toBe("worker-1");
  });

  it("correlates steer_queued and steer_applied deterministically via steer_id and applied_turn", () => {
    const acts: TaskActivityItem[] = [
      {
        id: 10,
        task_id: 1,
        node_id: 101,
        worker: "worker-1",
        kind: "steer_queued",
        tool: "steer",
        summary: "steer A",
        detail: "steer A",
        span_id: "steer-a",
        meta: { steer_id: "steer-a" },
        created_at: 1000,
      },
      {
        id: 11,
        task_id: 1,
        node_id: 101,
        worker: "worker-1",
        kind: "steer_queued",
        tool: "steer",
        summary: "steer B",
        detail: "steer B",
        span_id: "steer-b",
        meta: { steer_id: "steer-b" },
        created_at: 1001,
      },
      {
        id: 12,
        task_id: 1,
        node_id: 101,
        worker: "worker-1",
        kind: "steer_applied",
        tool: "steer",
        summary: "已采纳纠偏并注入第 4 轮推理：steer B",
        detail: "steer B",
        span_id: "steer-b",
        meta: { steer_id: "steer-b", applied_turn: 4 },
        created_at: 1003,
      },
    ];

    const findings: Finding[] = [
      {
        id: 77,
        task_id: 1,
        node_id: 101,
        asset_id: null,
        title: "Exposed Key",
        severity: "critical",
        vuln_type: "api_key_leak",
        status: "confirmed",
        summary: "live key",
        evidence: {},
        report_md: "",
        stage: "verified",
        liveness: "live",
        value_tier: "P0",
        proof_traffic_id: 901,
        created_at: 1005,
        updated_at: 1006,
      },
    ];

    const { timelineBlocks } = buildTimelineBlocks({
      activities: acts,
      messages: [],
      liveMilestones: [],
      taskFindings: findings,
      feedTab: "chat",
    });

    const steerBlocks = timelineBlocks.filter((b) => b.kind === "steer_receipt");
    expect(steerBlocks.length).toBe(2);
    const blockA = steerBlocks.find((b) => b.kind === "steer_receipt" && b.steerId === "steer-a");
    const blockB = steerBlocks.find((b) => b.kind === "steer_receipt" && b.steerId === "steer-b");
    expect(blockA && blockA.kind === "steer_receipt" ? blockA.applied : "fail").toBeNull();
    expect(blockB && blockB.kind === "steer_receipt" ? blockB.applied?.id : -1).toBe(12);
    expect(blockB && blockB.kind === "steer_receipt" ? blockB.appliedTurn : 0).toBe(4);

    const ms = timelineBlocks.find((b) => b.kind === "milestone");
    expect(ms && ms.kind === "milestone" ? ms.liveness : "").toBe("live");
    expect(ms && ms.kind === "milestone" ? ms.valueTier : "").toBe("P0");
  });

  it("anchors waterfall [minTs, maxTs] to loaded activities instead of 48h-old worker_summaries.first_ts", () => {
    const oldStart = 1796650000;
    const recentA = 1796827000;
    const recentB = 1796827120;
    const overview: TaskGraphOverview = {
      task: { id: 10, max_workers: 2 },
      round_no: 5,
      coverage: { scoped_total: 10, tested_total: 10, coverage_pct: 100 },
      constraints: [],
      goals: [
        {
          id: 1,
          kind: "goal",
          state: "met",
          priority: 100,
          summary: "Audit",
          owner: "planner",
          created_at: oldStart,
        },
      ],
      intents: [],
      facts: [],
      findings: [],
      hints: [],
      anchors: [],
      worker_summaries: [
        {
          worker: "worker-1@api_auditor",
          agent_key: "api_auditor",
          step_count: 500,
          error_count: 20,
          input_tokens: 100_000,
          output_tokens: 10_000,
          cache_read_tokens: 50_000,
          total_duration_ms: 90_000,
          first_ts: oldStart,
          last_ts: oldStart + 1000,
          latest_node_id: null,
          latest_tool: "web_fetch",
          latest_kind: "tool_result",
          latest_summary: "old historical step",
          has_anomaly: false,
        },
        {
          worker: "verifier",
          agent_key: "verifier",
          step_count: 12,
          error_count: 0,
          input_tokens: 4_000,
          output_tokens: 600,
          cache_read_tokens: 0,
          total_duration_ms: 4_200,
          first_ts: recentA,
          last_ts: recentB,
          latest_node_id: null,
          latest_tool: "verify_secret",
          latest_kind: "tool_result",
          latest_summary: "verified key",
          has_anomaly: false,
        },
      ],
    };
    const activities: TaskActivityItem[] = [
      {
        id: 901,
        task_id: 10,
        node_id: null,
        worker: "verifier",
        kind: "tool_use",
        tool: "verify_secret",
        summary: "verify key",
        detail: "{}",
        span_id: "v1",
        created_at: recentA,
      },
      {
        id: 902,
        task_id: 10,
        node_id: null,
        worker: "verifier",
        kind: "tool_result",
        tool: "verify_secret",
        summary: "200 OK",
        detail: "ok",
        span_id: "v1",
        duration_ms: 450,
        created_at: recentB,
      },
    ];

    const wf = buildSwarmWaterfallModel({
      activities,
      overview,
      agents: MOCK_AGENTS,
      taskStatus: "completed",
    });

    expect(wf.minTs).toBeGreaterThanOrEqual(recentA - 5);
    expect(wf.minTs).not.toBe(oldStart);
    expect(wf.maxTs).toBeGreaterThanOrEqual(recentB);
    const verifierTrack = wf.tracks.find((t) => t.slotId === "verifier");
    const worker1Track = wf.tracks.find((t) => t.slotId === "worker-1");
    expect(verifierTrack).toBeDefined();
    expect(verifierTrack?.epochs.length).toBeGreaterThan(0);
    expect(worker1Track).toBeDefined();
    expect(worker1Track?.epochs.length).toBe(0);
  });
});
