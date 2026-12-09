import { describe, expect, it } from "bun:test";
import { parseWorkerIdentity } from "../src/lib/format";
import {
  buildTimelineBlocks,
  buildUnifiedExecutionFeed,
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

  it("builds a clean, paired, newest-first execution feed and filters accurately", () => {
    const intents: ExplorationNodeItem[] = [
      {
        id: 201,
        kind: "intent",
        state: "running",
        priority: 95,
        summary: "Verify leaked Gemini key quota",
        owner: "retester",
        created_at: 2000,
      },
    ];
    const activities: TaskActivityItem[] = [
      {
        id: 1,
        task_id: 10,
        node_id: 200,
        worker: "worker-1@api_auditor",
        agent_key: "api_auditor",
        kind: "assistant",
        tool: "",
        summary: "turn 1",
        detail: "",
        created_at: 2001,
      },
      {
        id: 2,
        task_id: 10,
        node_id: 200,
        worker: "worker-1@api_auditor",
        agent_key: "api_auditor",
        kind: "tool_use",
        tool: "Bash",
        summary: "run curl",
        detail: '{"command":"curl -sS https://api.target.test/health"}',
        span_id: "span-w1",
        created_at: 2002,
      },
      {
        id: 3,
        task_id: 10,
        node_id: 201,
        worker: "verifier",
        kind: "verification",
        tool: "run_verifier",
        summary: "Stage 2 verified key live",
        detail: '{"liveness":"live"}',
        duration_ms: 180,
        created_at: 2003,
      },
      {
        id: 4,
        task_id: 10,
        node_id: 200,
        worker: "worker-1@api_auditor",
        agent_key: "api_auditor",
        kind: "tool_result",
        tool: "Bash",
        summary: "HTTP 500 Internal Error",
        detail: "500 Internal Server Error",
        is_error: true,
        span_id: "span-w1",
        duration_ms: 620,
        input_tokens: 220,
        output_tokens: 45,
        created_at: 2004,
      },
      {
        id: 5,
        task_id: 10,
        node_id: 201,
        worker: "retester",
        kind: "tool_use",
        tool: "web_fetch",
        summary: "fetch quota endpoint",
        detail: '{"url":"https://generativelanguage.googleapis.com/v1beta/models"}',
        span_id: "span-rt",
        created_at: 2005,
      },
    ];

    const runningFeed = buildUnifiedExecutionFeed({
      activities,
      intents,
      agents: MOCK_AGENTS,
      taskStatus: "running",
    });

    // Empty "turn 1" stripped; w1 tool_use + tool_result paired into 1 row => 3 rows newest-first
    expect(runningFeed.length).toBe(3);
    expect(runningFeed.map((r) => r.key)).toEqual(["5", "4", "3"]);
    expect(runningFeed[0].inFlight).toBe(true);
    expect(runningFeed[1].callInput).toContain("api.target.test/health");
    expect(runningFeed[1].durationMs).toBe(620);
    expect(runningFeed[1].isError).toBe(true);
    expect(runningFeed[2].category).toBe("verification");

    const completedFeed = buildUnifiedExecutionFeed({
      activities,
      intents,
      agents: MOCK_AGENTS,
      taskStatus: "completed",
    });
    expect(completedFeed[0].inFlight).toBe(false);

    const errRows = buildUnifiedExecutionFeed({
      activities,
      intents,
      agents: MOCK_AGENTS,
      taskStatus: "running",
      kindFilter: "error",
    });
    expect(errRows.length).toBe(1);
    expect(errRows[0].slotId).toBe("worker-1");

    const verifRows = buildUnifiedExecutionFeed({
      activities,
      intents,
      agents: MOCK_AGENTS,
      taskStatus: "running",
      kindFilter: "verification",
    });
    expect(verifRows.length).toBe(1);
    expect(verifRows[0].slotId).toBe("verifier");

    const byWorkerAndNodeSearch = buildUnifiedExecutionFeed({
      activities,
      intents,
      agents: MOCK_AGENTS,
      taskStatus: "running",
      workerFilter: "retester",
      searchText: "#201",
    });
    expect(byWorkerAndNodeSearch.length).toBe(1);
    expect(byWorkerAndNodeSearch[0].key).toBe("5");
  });
});
