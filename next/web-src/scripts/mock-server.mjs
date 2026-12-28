// Zero-dependency mock API + static server for local UI development and E2E.
//
//   node scripts/mock-server.mjs [--port 4173] [--dir out]
//
// Serves the static export from ./out (built by `NEXT_EXPORT=1 next build`) and
// stubs every /api/* endpoint with realistic, stateful in-memory data so pages
// can be exercised end-to-end without PostgreSQL or a runner. The shapes mirror
// next/server handlers and next/store types. Never use real secrets here.

import { existsSync, readFileSync, statSync } from "node:fs";
import { createServer } from "node:http";
import { dirname, extname, join, normalize } from "node:path";
import { fileURLToPath } from "node:url";

const root = join(dirname(fileURLToPath(import.meta.url)), "..");
const args = process.argv.slice(2);
const arg = (name, fallback) => {
  const i = args.indexOf(name);
  return i >= 0 && args[i + 1] ? args[i + 1] : fallback;
};
const port = Number(arg("--port", process.env.MOCK_PORT || "4173"));
const staticDir = join(root, arg("--dir", "out"));

const now = () => new Date().toISOString();
const minutesAgo = (m) => new Date(Date.now() - m * 60000).toISOString();
const hoursAgo = (h) => new Date(Date.now() - h * 3600000).toISOString();
const daysAgo = (d) => new Date(Date.now() - d * 86400000).toISOString();

// --- in-memory fixture state ---
let profileSeq = 4;
let profiles = [
  {
    id: 1,
    name: "primary-openai",
    format: "openai",
    base_url: "https://api.openai.example/v1",
    model: "gpt-5.2",
    has_key: true,
    key_hint: "...9f2a",
    is_default: true,
    created_at: daysAgo(12),
    proxy: "",
    proxy_set: false,
    custom_headers_set: false,
    session_header_mode: "auto",
    session_header_key: "",
    session_recovery_mode: "auto",
    prompt_cache_key_mode: "auto",
    user_agent: "",
    rate_per_second: 0,
    rate_per_minute: 0,
    context_window_k: 256,
    max_tokens: 8192,
    max_tokens_field: "max_completion_tokens",
    streaming: true,
    temperature: null,
    thinking_type: "enabled",
    reasoning_effort: "high",
    price_input_per_m: 1.25,
    price_output_per_m: 10,
    price_cache_read_per_m: 0.125,
    price_cache_write_per_m: 0,
    priority: 10,
    pool_exclude: false,
    enabled: true,
    retry: {
      connect: { attempts: 0, interval_ms: 0 },
      empty: { attempts: 0, interval_ms: 0 },
      stream: { attempts: 0, interval_ms: 0 },
    },
  },
  {
    id: 2,
    name: "claude-fallback",
    format: "anthropic",
    base_url: "https://api.anthropic.example",
    model: "claude-sonnet-5-6",
    has_key: true,
    key_hint: "...7c1d",
    is_default: false,
    created_at: daysAgo(9),
    proxy: "",
    proxy_set: false,
    custom_headers_set: false,
    session_header_mode: "off",
    session_recovery_mode: "off",
    prompt_cache_key_mode: "off",
    user_agent: "",
    rate_per_second: 2,
    rate_per_minute: 60,
    context_window_k: 200,
    max_tokens: 16000,
    max_tokens_field: "",
    streaming: true,
    thinking_type: "enabled",
    reasoning_effort: "medium",
    price_input_per_m: 3,
    price_output_per_m: 15,
    price_cache_read_per_m: 0.3,
    price_cache_write_per_m: 3.75,
    priority: 5,
    pool_exclude: false,
    enabled: true,
    retry: {
      connect: { attempts: 2, interval_ms: 500 },
      empty: { attempts: 0, interval_ms: 0 },
      stream: { attempts: 0, interval_ms: 0 },
    },
  },
  {
    id: 3,
    name: "local-ollama",
    format: "ollama",
    base_url: "http://127.0.0.1:11434/v1",
    model: "llama3.3:70b",
    has_key: false,
    key_hint: "",
    is_default: false,
    created_at: daysAgo(4),
    proxy: "",
    proxy_set: false,
    custom_headers_set: false,
    session_header_mode: "",
    session_recovery_mode: "",
    prompt_cache_key_mode: "",
    user_agent: "",
    rate_per_second: 0,
    rate_per_minute: 0,
    context_window_k: 0,
    max_tokens: 4096,
    max_tokens_field: "",
    streaming: true,
    thinking_type: "",
    reasoning_effort: "",
    price_input_per_m: 0,
    price_output_per_m: 0,
    price_cache_read_per_m: 0,
    price_cache_write_per_m: 0,
    priority: 0,
    pool_exclude: false,
    enabled: true,
    retry: {
      connect: { attempts: 0, interval_ms: 0 },
      empty: { attempts: 0, interval_ms: 0 },
      stream: { attempts: 0, interval_ms: 0 },
    },
  },
];

let retryPolicy = {
  connect: { attempts: 2, interval_ms: 500 },
  empty: { attempts: 1, interval_ms: 0 },
  stream: { attempts: 1, interval_ms: 1000 },
  breaker: { attempts: 3, interval_ms: 0 },
  intent: { attempts: 1, interval_ms: 0 },
  error_rules: [
    { status: "429", action: "failover" },
    { status: "5xx", action: "retry_same" },
  ],
};

let runs = [
  {
    id: "r_2f8a1c9e-7b3d-4c55-9e10-aa11bb22cc33",
    run_seq: 12,
    target: "app.acme-demo.example",
    objective: "Verify authentication bypass candidates on the staging portal and collect evidence.",
    origin: "supervisor",
    item_id: "item_1",
    scope_domains: ["app.acme-demo.example", "api.acme-demo.example"],
    scope_cidrs: ["203.0.113.0/24"],
    allow_public_egress: false,
    deny_rules: [{ kind: "domain", pattern: "billing.acme-demo.example" }],
    policy_revision: 3,
    status: "running",
    model_config_id: 1,
    profile_ids: [1, 2],
    rotate: true,
    enable_intel: true,
    max_rounds: 80,
    max_duration_sec: 7200,
    max_tokens: 0,
    rounds: 14,
    restarts: 1,
    tokens_used: 482133,
    summary: "",
    stop_reason: "",
    error: "",
    created_at: minutesAgo(42),
    started_at: minutesAgo(41),
    verified_count: 2,
  },
  {
    id: "r_1a2b3c4d-5e6f-4a7b-8c9d-0e1f2a3b4c5d",
    run_seq: 11,
    target: "git.acme-demo.example",
    objective: "Review the self-hosted Git service for exposed repositories and weak credentials.",
    origin: "operator",
    scope_domains: ["git.acme-demo.example"],
    scope_cidrs: [],
    allow_public_egress: true,
    deny_rules: [],
    policy_revision: 1,
    status: "done",
    model_config_id: 1,
    profile_ids: [],
    rotate: false,
    enable_intel: false,
    max_rounds: 60,
    max_duration_sec: 3600,
    max_tokens: 0,
    rounds: 37,
    restarts: 0,
    tokens_used: 1210440,
    summary:
      "Confirmed two verified findings: an exposed repository backup and default admin credentials on the CI runner.",
    stop_reason: "completed",
    error: "",
    created_at: hoursAgo(5),
    started_at: hoursAgo(5),
    ended_at: hoursAgo(4),
    verified_count: 2,
  },
  {
    id: "r_9f8e7d6c-5b4a-4321-9876-543210fedcba",
    run_seq: 10,
    target: "mail.acme-demo.example",
    objective: "Check webmail for username enumeration and missing rate limits.",
    scope_domains: ["mail.acme-demo.example"],
    scope_cidrs: [],
    allow_public_egress: false,
    deny_rules: [],
    policy_revision: 1,
    status: "queued",
    model_config_id: 0,
    profile_ids: [],
    rotate: false,
    enable_intel: false,
    max_rounds: 40,
    max_duration_sec: 1800,
    max_tokens: 0,
    rounds: 0,
    restarts: 0,
    tokens_used: 0,
    summary: "",
    stop_reason: "",
    error: "",
    created_at: minutesAgo(3),
    verified_count: 0,
  },
  {
    id: "r_deadbeef-0000-4000-8000-000000000001",
    run_seq: 9,
    target: "cdn.acme-demo.example",
    objective: "Inspect cache key behaviour.",
    scope_domains: ["cdn.acme-demo.example"],
    scope_cidrs: [],
    allow_public_egress: false,
    deny_rules: [],
    policy_revision: 2,
    status: "stopped",
    model_config_id: 2,
    profile_ids: [],
    rotate: false,
    enable_intel: false,
    max_rounds: 30,
    max_duration_sec: 1200,
    max_tokens: 0,
    rounds: 6,
    restarts: 0,
    tokens_used: 90321,
    summary: "Stopped by operator after the cache findings were recorded.",
    stop_reason: "stopped",
    error: "",
    created_at: daysAgo(1),
    started_at: daysAgo(1),
    ended_at: daysAgo(1),
    verified_count: 0,
  },
  {
    id: "r_deadbeef-0000-4000-8000-000000000002",
    run_seq: 8,
    target: "status.acme-demo.example",
    objective: "Test the status page dependencies.",
    scope_domains: ["status.acme-demo.example"],
    scope_cidrs: [],
    allow_public_egress: false,
    deny_rules: [],
    policy_revision: 1,
    status: "error",
    model_config_id: 1,
    profile_ids: [],
    rotate: false,
    enable_intel: false,
    max_rounds: 30,
    max_duration_sec: 1200,
    max_tokens: 0,
    rounds: 2,
    restarts: 1,
    tokens_used: 15442,
    summary: "",
    stop_reason: "error",
    error: "LLM failover: all profiles unavailable (primary returned HTTP 429, breaker open)",
    created_at: daysAgo(2),
    started_at: daysAgo(2),
    ended_at: daysAgo(2),
    verified_count: 0,
  },
];

const lootByRun = {
  [runs[0].id]: [
    {
      id: 101,
      run_id: runs[0].id,
      dedup_key: "k1",
      kind: "vuln",
      target: "https://app.acme-demo.example/admin/login",
      vuln_class: "Auth bypass",
      plain:
        "Admin panel reachable without a session via the legacy ?debug=1 parameter; it renders the operator console with a read-only banner.",
      fix: "Remove the debug bypass branch from the login middleware or gate it behind a server-side flag.",
      evidence:
        "$ curl -s -o /dev/null -w '%{http_code}' 'https://app.acme-demo.example/admin/?debug=1'\n200\nResponse body contains: <div id=\"operator-console\" data-session=\"anonymous\">",
      verdict: "verified",
      qualification: "qualified",
      spend_usd: 0.42,
      spend_known: true,
      reason: "",
      occurrences: 2,
      updated_at: minutesAgo(12),
      disposition: "confirmed",
      note: "Reproduced twice.",
      tags: ["auth", "high-impact"],
    },
    {
      id: 102,
      run_id: runs[0].id,
      dedup_key: "k2",
      kind: "credential",
      target: "https://api.acme-demo.example/.env",
      vuln_class: "Exposed configuration",
      plain: "Read-only API token exposed in the public .env file: acme_demo_token (placeholder value).",
      fix: "Move the .env out of the web root and rotate the token.",
      evidence:
        "GET /.env -> 200\nDATABASE_URL=postgres://demo:demo@db.internal:5432/app\nAPI_TOKEN=acme_demo_token_placeholder",
      verdict: "verified",
      qualification: "qualified",
      spend_usd: 0.18,
      spend_known: true,
      reason: "",
      occurrences: 1,
      updated_at: minutesAgo(6),
      disposition: "open",
      note: "",
      tags: ["secrets"],
    },
    {
      id: 103,
      run_id: runs[0].id,
      dedup_key: "k3",
      kind: "vuln",
      target: "https://app.acme-demo.example/.git/HEAD",
      vuln_class: "Source leak",
      plain: "Git repository metadata exposed.",
      fix: "Block /.git in the reverse proxy.",
      evidence: "",
      verdict: "sealed",
      qualification: "sealed",
      spend_usd: 0.05,
      spend_known: true,
      reason: "Probe was blocked by egress policy before the response could be verified.",
      occurrences: 1,
      updated_at: minutesAgo(30),
      disposition: "sealed",
    },
  ],
  [runs[1].id]: [
    {
      id: 104,
      run_id: runs[1].id,
      dedup_key: "k4",
      kind: "vuln",
      target: "https://git.acme-demo.example/repos/backup.git",
      vuln_class: "Exposed repository",
      plain: "Backup repository downloadable without authentication.",
      fix: "Require authentication for /repos/*/backup.git.",
      evidence: "HTTP 200, 18 MB archive listing returned.",
      verdict: "verified",
      qualification: "qualified",
      spend_usd: 1.2,
      spend_known: true,
      reason: "",
      occurrences: 1,
      updated_at: hoursAgo(4),
      disposition: "reported",
    },
    {
      id: 105,
      run_id: runs[1].id,
      dedup_key: "k5",
      kind: "credential",
      target: "https://git.acme-demo.example/-/user/login",
      vuln_class: "Default credentials",
      plain: "Default admin/admin credentials accepted by the self-hosted Git service.",
      fix: "Force a password change on first login.",
      evidence: "POST login admin/admin -> 302 /dashboard",
      verdict: "verified",
      qualification: "qualified",
      spend_usd: 0.3,
      spend_known: true,
      reason: "",
      occurrences: 3,
      updated_at: hoursAgo(4),
      disposition: "open",
    },
    {
      id: 106,
      run_id: runs[1].id,
      dedup_key: "k6",
      kind: "vuln",
      target: "https://git.acme-demo.example/api/v1/version",
      vuln_class: "Version disclosure",
      plain: "Version header returned.",
      fix: "Strip the Server header.",
      evidence: "",
      verdict: "low_value",
      qualification: "",
      spend_usd: 0.02,
      spend_known: true,
      reason: "Low informational value.",
      occurrences: 1,
      updated_at: hoursAgo(4),
      disposition: "ignored",
    },
  ],
};

const eventsByRun = {};
function buildEvents(runId) {
  if (eventsByRun[runId]) return eventsByRun[runId];
  const base = runs.find((r) => r.id === runId);
  const start = Date.parse(base?.created_at ?? now()) / 1000;
  const seed = [
    { kind: "status", text: "Run queued" },
    { kind: "status", text: "Run started (round 1)" },
    { kind: "command", text: "./.orch-bin/orch-http fetch https://app.acme-demo.example/ -o /tmp/home.html" },
    { kind: "output", text: "HTTP 200  text/html  12.4 KB" },
    { kind: "log", text: "The landing page links to /admin/ and /api/. Checking both in the next command." },
    { kind: "command", text: "curl -s -o /dev/null -w '%{http_code}' 'https://app.acme-demo.example/admin/?debug=1'" },
    { kind: "output", text: "200" },
    {
      kind: "loot",
      text: "Verified: Auth bypass at https://app.acme-demo.example/admin/login",
      data: { loot_id: 101 },
    },
    {
      kind: "command",
      text: "./.orch-bin/orch-http fetch https://api.acme-demo.example/.env -o /tmp/env.txt && head -3 /tmp/env.txt",
    },
    {
      kind: "output",
      text: "DATABASE_URL=postgres://demo:demo@db.internal:5432/app\nAPI_TOKEN=acme_demo_token_placeholder\nDEBUG=false",
    },
    {
      kind: "loot",
      text: "Verified: Exposed configuration at https://api.acme-demo.example/.env",
      data: { loot_id: 102 },
    },
    { kind: "status", text: "Round 15 started" },
    {
      kind: "log",
      text: "Running an egress check against the external intelligence helper for api.acme-demo.example.",
    },
    {
      kind: "egress",
      text: "allow app.acme-demo.example:443 (203.0.113.10)",
      data: { host: "app.acme-demo.example", port: 443, decision: "allow" },
    },
  ];
  const out = seed.map((e, i) => ({
    run_id: runId,
    seq: i + 1,
    created_at: new Date((start + i * 20) * 1000).toISOString(),
    ...e,
  }));
  eventsByRun[runId] = out;
  return out;
}

const egressByRun = {
  [runs[0].id]: [
    {
      id: 1,
      run_id: runs[0].id,
      ts: minutesAgo(38),
      host: "app.acme-demo.example",
      port: 443,
      resolved_ip: "203.0.113.10",
      protocol: "https",
      decision: "allow",
      bytes: 12400,
      upstream_id: "direct",
      status_code: 200,
      created_at: minutesAgo(38),
    },
    {
      id: 2,
      run_id: runs[0].id,
      ts: minutesAgo(37),
      host: "app.acme-demo.example",
      port: 443,
      resolved_ip: "203.0.113.10",
      protocol: "https",
      decision: "allow",
      bytes: 820,
      upstream_id: "direct",
      status_code: 200,
      created_at: minutesAgo(37),
    },
    {
      id: 3,
      run_id: runs[0].id,
      ts: minutesAgo(35),
      host: "api.acme-demo.example",
      port: 443,
      resolved_ip: "203.0.113.11",
      protocol: "https",
      decision: "allow",
      bytes: 2100,
      upstream_id: "proxy-eu-1",
      status_code: 200,
      created_at: minutesAgo(35),
    },
    {
      id: 4,
      run_id: runs[0].id,
      ts: minutesAgo(34),
      host: "billing.acme-demo.example",
      port: 443,
      resolved_ip: "203.0.113.12",
      protocol: "https",
      decision: "deny",
      bytes: 0,
      upstream_id: "",
      error_code: "denied_by_rule",
      created_at: minutesAgo(34),
    },
    {
      id: 5,
      run_id: runs[0].id,
      ts: minutesAgo(20),
      host: "api.acme-demo.example",
      port: 443,
      resolved_ip: "203.0.113.11",
      protocol: "https",
      decision: "allow",
      bytes: 5480,
      upstream_id: "proxy-eu-1",
      status_code: 404,
      created_at: minutesAgo(20),
    },
  ],
};

const usageRows = [];
(function seedUsage() {
  let id = 1;
  for (let d = 0; d < 14; d++) {
    const calls = d === 0 ? 18 : 6 + ((d * 7) % 11);
    for (let i = 0; i < calls; i++) {
      const isErr = (d + i) % 13 === 0;
      const prof = i % 4 === 0 ? profiles[1] : profiles[0];
      usageRows.push({
        id: id++,
        run_id: d < 2 ? runs[0].id : runs[1 + (d % 2)].id,
        round: 1 + i,
        purpose: i % 5 === 0 ? "compaction" : i % 7 === 0 ? "handoff" : "main",
        profile_id: prof.id,
        profile_name: prof.name,
        model: prof.model,
        format: prof.format,
        input_tokens: 8000 + ((i * 1371 + d * 733) % 42000),
        output_tokens: 400 + ((i * 317 + d * 91) % 3500),
        cache_read_tokens: i % 3 === 0 ? 4000 + ((i * 211) % 12000) : 0,
        cache_write_tokens: i % 4 === 0 ? 1500 : 0,
        latency_ms: isErr ? 120 : 900 + ((i * 251 + d * 53) % 5200),
        status: isErr ? "error" : "ok",
        error_class: isErr ? "http_429" : "",
        created_at: new Date(Date.now() - d * 86400000 - i * 600000).toISOString(),
      });
    }
  }
})();

const settings = {
  egress: {
    mode: "direct",
    rotate_mode: "off",
    rotate_interval_sec: 300,
    skip_unhealthy: true,
    private_proxy_set: false,
    private_proxy_hint: "",
    global_proxy_set: false,
    global_proxy_hint: "",
  },
  intel: {
    web_search: {
      enabled: false,
      provider: "ddgs",
      brave_key_set: false,
      brave_key_hint: "",
      tavily_key_set: false,
      tavily_key_hint: "",
      keenable_key_set: false,
      keenable_key_hint: "",
      keenable_title: "SAFEGUARD",
      proxy_set: false,
      proxy_hint: "",
    },
    shodan: { enabled: false, api_key_set: false, api_key_hint: "", proxy_set: false, proxy_hint: "" },
    fofa: { enabled: false, email: "", api_key_set: false, api_key_hint: "", proxy_set: false, proxy_hint: "" },
  },
  autoscale: {
    mode: "queue_only",
    max_concurrent_runs: 3,
    min_concurrent_runs: 1,
    max_concurrent_cap: 16,
    pressure_cpu_high: 85,
    pressure_mem_high: 85,
  },
  retention: { usage_days: 365, events_days: 60, egress_days: 60 },
  notify: { enabled: true, public_base_url: "", digest_interval_min: 30, summary_max_runes: 120 },
  llm_pool: { enabled: true, bind_fallback: false, breaker_after: 3, cooldown_sec: 0 },
  defaults: { max_rounds: 80, max_duration_sec: 7200, max_tokens: 0 },
  agents: {
    chat_profile_id: 0,
    supervisor_profile_id: 0,
    auto_launch_enabled: true,
    strict_supervisor_dispatch: false,
    daily_token_budget: 0,
    auto_approve_max_concurrent_runs: 3,
    auto_approve_max_budget_tokens: 500000,
    supervisor_auto_reply: true,
    soul_overrides: "",
  },
};

// --- chat, items, supervisor fixtures ---
const HOME_CHAT_ID = "chat_home";
let chatSeq = 2;
let chatMsgSeq = 10;
let itemSeq = 3;
let wakeupSeq = 4;

const chats = [
  {
    id: HOME_CHAT_ID,
    kind: "home",
    title: "Home Chat",
    last_activity_at: minutesAgo(4),
    created_at: daysAgo(3),
  },
];

const chatMessages = {
  [HOME_CHAT_ID]: [
    {
      id: 1,
      chat_id: HOME_CHAT_ID,
      role: "user",
      author: "operator",
      text: "Check staging portal app.acme-demo.example for auth bypasses and keep me posted.",
      created_at: minutesAgo(43),
    },
    {
      id: 2,
      chat_id: HOME_CHAT_ID,
      role: "assistant",
      author: "chat",
      text: "I have registered the goal and handed the instruction to the Supervisor Agent. The supervisor will coordinate the run and report progress here.",
      tool_calls: [
        { name: "delegate_to_supervisor", arguments: '{"instruction":"Assess app.acme-demo.example auth bypass"}' },
      ],
      created_at: minutesAgo(42),
    },
    {
      id: 3,
      chat_id: HOME_CHAT_ID,
      role: "assistant",
      author: "supervisor",
      text: "Supervisor started run `r_2f8a1c9e-7b3d-4c55-9e10-aa11bb22cc33` (#12) targeting `app.acme-demo.example`. Currently 2 verified findings have been recorded; also awaiting your approval on Item #2 to launch a public-egress scan on `portal.acme-demo.example`.",
      created_at: minutesAgo(5),
    },
  ],
};

const agentItems = [
  {
    id: "item_1",
    number: 1,
    chat_id: HOME_CHAT_ID,
    title: "Verify authentication bypasses on app.acme-demo.example",
    done_means: "All staging auth entrypoints verified and PoC evidence collected.",
    status: "in_progress",
    kind: "goal",
    question: { text: "" },
    links: [`run:${runs[0].id}`],
    origin: "operator",
    note: "Run #12 actively exploring admin/login and API tokens.",
    version: 2,
    last_activity_at: minutesAgo(6),
    created_at: minutesAgo(42),
  },
  {
    id: "item_2",
    number: 2,
    chat_id: HOME_CHAT_ID,
    title: "Approve launch_run for portal.acme-demo.example (public egress)",
    done_means: "Owner approves or rejects launching a new run with public egress enabled.",
    status: "needs_you",
    kind: "decision",
    question: {
      text: "Supervisor requests approval to launch a run targeting portal.acme-demo.example with public egress enabled (exceeds auto-launch policy).",
      options: ["批准启动", "拒绝"],
      recommended: 1,
      action: "launch_run",
    },
    action_payload: {
      target: "portal.acme-demo.example",
      objective: "Assess portal.acme-demo.example login and SSO callback endpoints.",
      allow_public_egress: true,
    },
    links: [],
    origin: "supervisor",
    note: "",
    version: 1,
    last_activity_at: minutesAgo(4),
    created_at: minutesAgo(4),
  },
];

const itemEvents = {
  item_1: [
    { id: 1, kind: "created", actor: "operator", body: "Goal registered via Home Chat", created_at: minutesAgo(42) },
    { id: 2, kind: "linked_run", actor: "supervisor", body: `Launched run ${runs[0].id}`, created_at: minutesAgo(41) },
  ],
  item_2: [
    {
      id: 3,
      kind: "needs_you",
      actor: "supervisor",
      body: "Requested owner approval for launch_run",
      created_at: minutesAgo(4),
    },
  ],
};

const supervisorState = {
  state: "idle",
  last_summary: "Monitoring run #12 on app.acme-demo.example; 1 approval awaiting owner.",
  last_error: "",
  last_turn_at: minutesAgo(4),
  turns_total: 7,
  pending_wakeups: 0,
  recent_decisions: [
    "Launched run #12 for app.acme-demo.example (item #1)",
    "Requested owner approval on item #2 for public egress scan",
  ],
};

const supervisorWakeups = [
  {
    id: 1,
    kind: "operator_instruction",
    status: "done",
    created_at: minutesAgo(42),
    payload: { text: "Assess app.acme-demo.example auth bypass", chat_id: HOME_CHAT_ID },
  },
  {
    id: 2,
    kind: "run_progress",
    status: "done",
    created_at: minutesAgo(6),
    payload: { run_id: runs[0].id, verified: 2 },
  },
];

// SSE subscribers per chat_id
const chatSubscribers = new Map();

function publishChatEvent(chatId, event) {
  const payload = { ...event, chat_id: chatId };
  const typ = payload.type || "message";
  const frame = `event: ${typ}\ndata: ${JSON.stringify(payload)}\n\n`;
  const subs = chatSubscribers.get(chatId);
  if (subs) {
    for (const res of subs) {
      try {
        res.write(frame);
      } catch {
        subs.delete(res);
      }
    }
  }
}

function findItemByRef(ref) {
  const n = Number(ref);
  return agentItems.find((it) => it.id === ref || (Number.isFinite(n) && it.number === n));
}

function createMockRun(input, origin = "operator", itemId = "") {
  const r = {
    id: `r_${Math.random().toString(16).slice(2)}-${Date.now().toString(16)}`,
    run_seq: nextRunSeq++,
    target: input.target,
    objective: input.objective || "",
    origin,
    ...(itemId ? { item_id: itemId } : {}),
    scope_domains: input.scope_domains || [input.target],
    scope_cidrs: input.scope_cidrs || [],
    allow_public_egress: Boolean(input.allow_public_egress),
    deny_rules: input.deny_rules || [],
    policy_revision: 1,
    status: "queued",
    model_config_id: input.model_config_id || 0,
    profile_ids: input.profile_ids || [],
    rotate: Boolean(input.rotate),
    enable_intel: Boolean(input.enable_intel),
    max_rounds: input.max_rounds || settings.defaults.max_rounds,
    max_duration_sec: input.max_duration_sec || settings.defaults.max_duration_sec,
    max_tokens: input.max_tokens || 0,
    rounds: 0,
    restarts: 0,
    tokens_used: 0,
    summary: "",
    stop_reason: "",
    error: "",
    created_at: now(),
    verified_count: 0,
  };
  runs.unshift(r);
  return r;
}

let proxyPool = [
  {
    id: 1,
    label: "eu-frankfurt-1",
    address_hint: "http://proxy-eu-1.demo:8080",
    enabled: true,
    last_check_at: minutesAgo(10),
    last_check_ok: true,
    last_check_error: "",
    latency_ms: 42,
    egress_ip: "198.51.100.21",
    created_at: daysAgo(5),
    updated_at: minutesAgo(10),
  },
  {
    id: 2,
    label: "us-east-1",
    address_hint: "socks5://proxy-us-1.demo:1080",
    enabled: true,
    last_check_at: minutesAgo(9),
    last_check_ok: false,
    last_check_error: "dial tcp: i/o timeout",
    latency_ms: 0,
    egress_ip: "",
    created_at: daysAgo(5),
    updated_at: minutesAgo(9),
  },
  {
    id: 3,
    label: "lab-backup",
    address_hint: "http://10.0.0.9:3128",
    enabled: false,
    last_check_at: null,
    last_check_ok: null,
    last_check_error: "",
    latency_ms: 0,
    egress_ip: "",
    created_at: daysAgo(2),
    updated_at: daysAgo(2),
  },
];

let notifySeq = 1;
let notifyChannels = [
  {
    id: notifySeq++,
    name: "Ops DingTalk",
    kind: "dingtalk",
    config: { webhook: "https://oapi.dingtalk.example/robot/send?access_token=demo", secret: "__masked__:…sec123" },
    mode: "realtime",
    enabled: true,
    rate_per_min: 20,
    filter: { events: ["run_done", "loot_verified"] },
    revision: "r3",
    created_at: daysAgo(6),
    updated_at: daysAgo(1),
  },
  {
    id: notifySeq++,
    name: "Weekly webhook",
    kind: "webhook",
    config: { url: "https://hooks.example.invalid/sg", method: "POST", headers: "", body_template: "" },
    mode: "digest",
    enabled: false,
    rate_per_min: 10,
    filter: { events: ["run_done"] },
    revision: "r1",
    created_at: daysAgo(3),
    updated_at: daysAgo(3),
  },
];

const notifyDeliveries = [
  {
    id: 1,
    channel_id: 1,
    channel_name: "Ops DingTalk",
    run_id: runs[1].id,
    kind: "run_done",
    title: "Run completed: git.acme-demo.example",
    summary: "2 verified findings",
    status: "sent",
    attempts: 1,
    last_error: "",
    created_at: hoursAgo(4),
    sent_at: hoursAgo(4),
  },
  {
    id: 2,
    channel_id: 1,
    channel_name: "Ops DingTalk",
    run_id: runs[4].id,
    kind: "run_done",
    title: "Run failed: status.acme-demo.example",
    summary: "LLM failover exhausted",
    status: "failed",
    attempts: 3,
    last_error: "HTTP 502 from webhook",
    created_at: daysAgo(2),
    sent_at: null,
  },
];

const auditLog = [
  { id: 1, ts: minutesAgo(50), actor: "admin", action: "model.save", target: "primary-openai", detail: "id=1" },
  {
    id: 2,
    ts: minutesAgo(43),
    actor: "admin",
    action: "run.create",
    target: runs[0].id,
    detail: "app.acme-demo.example",
  },
  { id: 3, ts: minutesAgo(10), actor: "admin", action: "settings.update", target: "", detail: "llm_pool" },
  { id: 4, ts: hoursAgo(5), actor: "admin", action: "run.stop", target: runs[3].id, detail: "" },
];

let nextRunSeq = 13;
const _lootSeq = 200;

const notifyKinds = [
  {
    kind: "dingtalk",
    label: "DingTalk",
    secret_keys: ["webhook", "secret"],
    destination_keys: ["webhook"],
    default_rate_per_min: 20,
  },
  {
    kind: "feishu",
    label: "Feishu",
    secret_keys: ["webhook", "secret"],
    destination_keys: ["webhook"],
    default_rate_per_min: 100,
  },
  { kind: "wecom", label: "WeCom", secret_keys: ["webhook"], destination_keys: ["webhook"], default_rate_per_min: 20 },
  { kind: "webhook", label: "Generic Webhook", secret_keys: [], destination_keys: ["url"], default_rate_per_min: 60 },
  {
    kind: "telegram",
    label: "Telegram",
    secret_keys: ["bot_token"],
    destination_keys: ["chat_id"],
    default_rate_per_min: 20,
  },
  { kind: "email", label: "Email", secret_keys: ["password"], destination_keys: ["to"], default_rate_per_min: 10 },
  { kind: "slack", label: "Slack", secret_keys: ["webhook"], destination_keys: ["webhook"], default_rate_per_min: 20 },
];

function usageTotals(days) {
  const since = Date.now() - days * 86400000;
  const rows = usageRows.filter((u) => Date.parse(u.created_at) >= since);
  const t = {
    days,
    calls: rows.length,
    errors: 0,
    input_tokens: 0,
    output_tokens: 0,
    cache_read_tokens: 0,
    cache_write_tokens: 0,
    cost_eur: 0,
    avg_latency_ms: 0,
  };
  let lat = 0;
  for (const u of rows) {
    if (u.status !== "ok") t.errors++;
    t.input_tokens += u.input_tokens;
    t.output_tokens += u.output_tokens;
    t.cache_read_tokens += u.cache_read_tokens;
    t.cache_write_tokens += u.cache_write_tokens;
    lat += u.latency_ms;
    const p = profiles.find((x) => x.id === u.profile_id);
    if (p) {
      t.cost_eur +=
        (u.input_tokens / 1e6) * p.price_input_per_m +
        (u.output_tokens / 1e6) * p.price_output_per_m +
        (u.cache_read_tokens / 1e6) * p.price_cache_read_per_m +
        (u.cache_write_tokens / 1e6) * p.price_cache_write_per_m;
    }
  }
  t.avg_latency_ms = rows.length ? lat / rows.length : 0;
  return t;
}

function groupUsage(rows, keyFn, extra) {
  const m = new Map();
  for (const u of rows) {
    const k = keyFn(u);
    let g = m.get(k);
    if (!g) {
      g = {
        calls: 0,
        errors: 0,
        input_tokens: 0,
        output_tokens: 0,
        cache_read_tokens: 0,
        cache_write_tokens: 0,
        cost_eur: 0,
        avg_latency_ms: 0,
        _lat: 0,
        ...extra(u),
      };
      m.set(k, g);
    }
    g.calls++;
    if (u.status !== "ok") g.errors++;
    g.input_tokens += u.input_tokens;
    g.output_tokens += u.output_tokens;
    g.cache_read_tokens += u.cache_read_tokens;
    g.cache_write_tokens += u.cache_write_tokens;
    g._lat += u.latency_ms;
    const p = profiles.find((x) => x.id === u.profile_id);
    if (p) {
      g.cost_eur +=
        (u.input_tokens / 1e6) * p.price_input_per_m +
        (u.output_tokens / 1e6) * p.price_output_per_m +
        (u.cache_read_tokens / 1e6) * p.price_cache_read_per_m +
        (u.cache_write_tokens / 1e6) * p.price_cache_write_per_m;
    }
  }
  return [...m.values()].map((g) => ({ ...g, avg_latency_ms: g.calls ? g._lat / g.calls : 0, _lat: undefined }));
}

function profileView(p) {
  return {
    ...p,
    key_hint: p.has_key ? p.key_hint || "...demo" : "",
    has_key: p.format === "ollama" ? p.has_key : p.has_key,
  };
}

function poolStatus() {
  return {
    enabled: settings.llm_pool.enabled,
    bind_fallback: settings.llm_pool.bind_fallback,
    breaker_after: settings.llm_pool.breaker_after,
    cooldown_sec: settings.llm_pool.cooldown_sec,
    chain: profiles.map((p) => ({
      profile_id: p.id,
      name: p.name,
      model: p.model,
      format: p.format,
      priority: p.priority,
      active: p.is_default,
      excluded: p.pool_exclude,
      enabled: p.enabled,
      state: p.id === 2 ? "degraded" : "ok",
      fails: p.id === 2 ? 1 : 0,
      trips: 0,
      cooldown_secs: 0,
      last_error: p.id === 2 ? "HTTP 429 from upstream" : "",
      last_at: p.id === 2 ? minutesAgo(2) : minutesAgo(30),
    })),
  };
}

function metricsSnapshot() {
  const hist = [];
  let cpu = 28;
  for (let i = 59; i >= 0; i--) {
    cpu = Math.max(4, Math.min(92, cpu + Math.sin(i / 6) * 9 + (i % 7) * 0.6));
    hist.push({
      ts: Math.floor(Date.now() / 1000) - i * 5,
      cpu_percent: cpu,
      cpu_ema: cpu * 0.9,
      cpu_count: 16,
      load1: 1.2 + (i % 5) * 0.2,
      load5: 1.1,
      load15: 1.0,
      mem_total_bytes: 64 * 1024 ** 3,
      mem_available_bytes: 34 * 1024 ** 3,
      mem_used_bytes: 30 * 1024 ** 3,
      mem_percent: 46.8 + Math.sin(i / 9) * 2,
      mem_ema: 47,
      disk_total_bytes: 500 * 1024 ** 3,
      disk_free_bytes: 210 * 1024 ** 3,
      disk_percent: 58,
    });
  }
  const host = hist[hist.length - 1];
  return {
    timestamp: Math.floor(Date.now() / 1000),
    host,
    history: hist,
    runner: {
      ok: true,
      docker: true,
      version: "0.9.4-next",
      host_cpu_cores: 16,
      host_mem_total_bytes: 64 * 1024 ** 3,
      worker_memory_mb: 2048,
      managed_containers: 3,
      running_workers: 2,
      running_proxies: 1,
      total_cpu_percent: 32.4,
      total_mem_bytes: 1.9 * 1024 ** 3,
      containers: [
        {
          id: "c1",
          name: "safeguard-worker-run12",
          task_id: runs[0].id,
          component: "worker",
          state: "running",
          cpu_percent: 24.5,
          mem_bytes: 820 * 1024 ** 2,
          mem_limit: 2048 * 1024 ** 2,
          mem_percent: 40,
          pids: 14,
        },
        {
          id: "c2",
          name: "safeguard-proxy-run12",
          task_id: runs[0].id,
          component: "egress-proxy",
          state: "running",
          cpu_percent: 1.2,
          mem_bytes: 24 * 1024 ** 2,
          mem_limit: 256 * 1024 ** 2,
          mem_percent: 9.4,
          pids: 5,
        },
        {
          id: "c3",
          name: "safeguard-worker-run9",
          task_id: runs[3].id,
          component: "worker",
          state: "exited",
          cpu_percent: 0,
          mem_bytes: 0,
          mem_limit: 2048 * 1024 ** 2,
          mem_percent: 0,
          pids: 0,
        },
      ],
      updated_at: Math.floor(Date.now() / 1000),
    },
    scheduler: schedulerInfo(),
    sandbox: {
      run_isolation: "required",
      lease_protocol: 3,
      ok: true,
      docker: true,
      workers: 2,
      version: "0.9.4-next",
    },
  };
}

function schedulerInfo() {
  const running = runs.filter((r) => r.status === "running").map((r) => r.id);
  const queued = runs.filter((r) => r.status === "queued").map((r) => r.id);
  return {
    running: running.length,
    queued: queued.length,
    max_concurrent: settings.autoscale.max_concurrent_runs,
    mode: settings.autoscale.mode,
    paused: false,
    paused_reason: "",
    active_run_ids: running,
    queue_run_ids: queued,
    cooling_profiles: [],
  };
}

function json(res, status, body) {
  const data = JSON.stringify(body);
  res.writeHead(status, { "Content-Type": "application/json; charset=utf-8", "Cache-Control": "no-store" });
  res.end(data);
}

function readBody(req) {
  return new Promise((resolve) => {
    const chunks = [];
    req.on("data", (c) => chunks.push(c));
    req.on("end", () => {
      const raw = Buffer.concat(chunks).toString("utf8");
      if (!raw) return resolve({});
      try {
        resolve(JSON.parse(raw));
      } catch {
        resolve({});
      }
    });
  });
}

const MIME = {
  ".html": "text/html; charset=utf-8",
  ".js": "text/javascript; charset=utf-8",
  ".css": "text/css; charset=utf-8",
  ".json": "application/json; charset=utf-8",
  ".svg": "image/svg+xml",
  ".png": "image/png",
  ".webp": "image/webp",
  ".woff2": "font/woff2",
  ".txt": "text/plain; charset=utf-8",
  ".ico": "image/x-icon",
};

function serveStatic(_req, res, pathname) {
  const clean = normalize(decodeURIComponent(pathname)).replace(/^(\.\.[/\\])+/, "");
  const candidates = [];
  if (pathname === "/") candidates.push("index.html");
  else {
    candidates.push(clean.replace(/^\/+/, ""));
    candidates.push(`${clean.replace(/^\/+/, "")}/index.html`);
    candidates.push(`${clean.replace(/^\/+/, "")}.html`);
  }
  for (const c of candidates) {
    const f = join(staticDir, c);
    if (!f.startsWith(staticDir)) continue;
    if (existsSync(f) && statSync(f).isFile()) {
      const ext = extname(f);
      res.writeHead(200, { "Content-Type": MIME[ext] || "application/octet-stream" });
      res.end(readFileSync(f));
      return true;
    }
  }
  const idx = join(staticDir, "index.html");
  if (existsSync(idx)) {
    res.writeHead(200, { "Content-Type": MIME[".html"] });
    res.end(readFileSync(idx));
    return true;
  }
  res.writeHead(404);
  res.end("not found");
  return false;
}

async function handleApi(req, res, url) {
  const method = req.method || "GET";
  const p = url.pathname.replace(/^\/api/, "") || "/";
  const q = url.searchParams;

  // --- auth ---
  if (p === "/auth/status") return json(res, 200, { auth_enabled: true, initialized: true, active_sessions: 2 });
  if (p === "/auth/login" && method === "POST") {
    const b = await readBody(req);
    if (!b.password || String(b.password).length < 4)
      return json(res, 401, { error: "incorrect username or password" });
    const payload = Buffer.from(
      JSON.stringify({ sub: "admin", jti: "mock", ver: 1, exp: Math.floor(Date.now() / 1000) + 86400 }),
    ).toString("base64url");
    return json(res, 200, {
      token: `eyJhbGciOiJIUzI1NiJ9.${payload}.mock`,
      expires_at: new Date(Date.now() + 86400e3).toISOString(),
      username: "admin",
    });
  }
  if (p === "/auth/init" && method === "POST") return json(res, 200, { ok: true });
  if (p === "/auth/logout") return json(res, 200, { ok: true });
  if (p === "/auth/me")
    return json(res, 200, {
      username: "admin",
      role: "admin",
      auth_enabled: true,
      session_id: "mock",
      expires_at: new Date(Date.now() + 86400e3).toISOString(),
    });
  if (p === "/auth/change-password" && method === "POST") {
    const b = await readBody(req);
    if (b.old_password === "wrong") return json(res, 403, { error: "current password is incorrect" });
    return json(res, 200, {
      token: "eyJhbGciOiJIUzI1NiJ9.eyJzdWIiOiJhZG1pbiJ9.mock",
      expires_at: new Date(Date.now() + 86400e3).toISOString(),
    });
  }
  if (p === "/health")
    return json(res, 200, {
      ok: true,
      service: "safeguard-next",
      time: now(),
      version: "next-dev-mock",
      auth_enabled: true,
      queue: { running: 1, queued: 1, max_concurrent: 3, paused: false },
    });

  // --- llm ---
  if (p === "/llm/profiles" && method === "GET")
    return json(res, 200, { profiles: profiles.map(profileView), items: profiles.map(profileView) });
  if (p === "/llm/profiles" && method === "POST") {
    const b = await readBody(req);
    if (!b.name || !b.model) return json(res, 400, { error: "name and model are required" });
    if (b.id) {
      const i = profiles.findIndex((x) => x.id === b.id);
      if (i < 0) return json(res, 404, { error: "not found" });
      const cur = profiles[i];
      const routeChanged = cur.format !== b.format || cur.base_url !== b.base_url || cur.proxy !== (b.proxy || "");
      if (routeChanged && !b.api_key && b.format !== "ollama")
        return json(res, 400, { error: "route changed: re-enter the API key" });
      const next = {
        ...cur,
        ...b,
        has_key: b.format === "ollama" ? cur.has_key : Boolean(b.api_key) || cur.has_key,
        key_hint: b.api_key ? `...${String(b.api_key).slice(-4)}` : cur.key_hint,
      };
      profiles[i] = next;
      return json(res, 200, { id: next.id, profile: profileView(next) });
    }
    const np = {
      id: profileSeq++,
      name: b.name,
      format: b.format || "openai",
      base_url: b.base_url || "",
      model: b.model,
      has_key: Boolean(b.api_key) || b.format === "ollama",
      key_hint: b.api_key ? `...${String(b.api_key).slice(-4)}` : "",
      is_default: Boolean(b.is_default),
      created_at: now(),
      proxy: b.proxy || "",
      proxy_set: Boolean(b.proxy),
      custom_headers_set: Boolean(b.custom_headers),
      session_header_mode: b.session_header_mode || "auto",
      session_header_key: b.session_header_key || "",
      session_recovery_mode: b.session_recovery_mode || "auto",
      prompt_cache_key_mode: b.prompt_cache_key_mode || "auto",
      user_agent: b.user_agent || "",
      rate_per_second: b.rate_per_second || 0,
      rate_per_minute: b.rate_per_minute || 0,
      context_window_k: b.context_window_k || 0,
      max_tokens: b.max_tokens || 0,
      max_tokens_field: b.max_tokens_field || "",
      streaming: b.streaming !== false,
      temperature: b.temperature ?? null,
      thinking_type: b.thinking_type || "",
      reasoning_effort: b.reasoning_effort || "",
      price_input_per_m: b.price_input_per_m || 0,
      price_output_per_m: b.price_output_per_m || 0,
      price_cache_read_per_m: b.price_cache_read_per_m || 0,
      price_cache_write_per_m: b.price_cache_write_per_m || 0,
      priority: b.priority || 0,
      pool_exclude: Boolean(b.pool_exclude),
      enabled: b.enabled !== false,
      retry: b.retry || {
        connect: { attempts: 0, interval_ms: 0 },
        empty: { attempts: 0, interval_ms: 0 },
        stream: { attempts: 0, interval_ms: 0 },
      },
    };
    if (np.is_default) {
      for (const x of profiles) x.is_default = false;
    }
    profiles.push(np);
    return json(res, 200, { id: np.id, profile: profileView(np) });
  }
  {
    const m = p.match(/^\/llm\/profiles\/(\d+)$/);
    if (m && method === "DELETE") {
      const id = Number(m[1]);
      const cur = profiles.find((x) => x.id === id);
      if (!cur) return json(res, 404, { error: "not found" });
      if (cur.is_default)
        return json(res, 400, { error: "cannot delete the active profile; activate another profile first" });
      profiles = profiles.filter((x) => x.id !== id);
      return json(res, 200, { ok: true });
    }
  }
  if (p === "/llm/profiles/active" && method === "POST") {
    const b = await readBody(req);
    for (const x of profiles) x.is_default = x.id === b.id;
    return json(res, 200, { ok: true });
  }
  if (p === "/llm/test" && method === "POST") {
    const b = await readBody(req);
    if (!b.model) return json(res, 200, { ok: false, error: "model is required" });
    if (b.api_key === "bad-key")
      return json(res, 200, { ok: false, error: "HTTP 401: invalid api key", latency_ms: 130 });
    return json(res, 200, { ok: true, latency_ms: 412, model: b.model, reply: "pong", stop_reason: "stop" });
  }
  if (p === "/llm/models" && method === "POST") {
    const b = await readBody(req);
    if (!b.base_url && !b.profile_id) return json(res, 200, { ok: false, error: "base_url is required" });
    return json(res, 200, { ok: true, models: ["gpt-5.2", "gpt-5.2-mini", "gpt-4.1", "o4-mini"] });
  }
  if (p === "/llm/pool" && method === "GET") return json(res, 200, poolStatus());
  if (p === "/llm/pool/reset" && method === "POST") return json(res, 200, poolStatus());
  if (p === "/llm/retry-policy" && method === "GET") return json(res, 200, retryPolicy);
  if (p === "/llm/retry-policy" && method === "POST") {
    const b = await readBody(req);
    retryPolicy = { ...retryPolicy, ...b };
    return json(res, 200, retryPolicy);
  }

  // --- runs ---
  if (p === "/runs" && method === "GET") return json(res, 200, { items: runs });
  if (p === "/runs" && method === "POST") {
    const b = await readBody(req);
    if (!b.target) return json(res, 400, { error: "target is required" });
    if (settings.agents.strict_supervisor_dispatch) {
      const wid = wakeupSeq++;
      supervisorWakeups.unshift({
        id: wid,
        kind: "delegated_run",
        status: "queued",
        created_at: now(),
        payload: { target: b.target, objective: b.objective || "" },
      });
      return json(res, 202, {
        delegated: true,
        wakeup_id: wid,
        message: `Strict supervisor dispatch enabled: run request for ${b.target} queued for supervisor review.`,
      });
    }
    const r = createMockRun(b, "operator");
    return json(res, 201, r);
  }
  {
    const m = p.match(/^\/runs\/([^/]+)(?:\/(.*))?$/);
    if (m) {
      const id = decodeURIComponent(m[1]);
      const sub = m[2] || "";
      const run = runs.find((r) => r.id === id);
      if (!run) return json(res, 404, { error: "run not found" });
      if (!sub && method === "GET") {
        const loot = lootByRun[id] || [];
        return json(res, 200, {
          run,
          verified: loot.filter((l) => l.verdict === "verified"),
          excluded: loot.filter((l) => l.verdict !== "verified"),
        });
      }
      if (!sub && method === "DELETE") {
        runs = runs.filter((r) => r.id !== id);
        return json(res, 200, { ok: true });
      }
      if (sub === "stop" && method === "POST") {
        if (run.status === "queued") run.status = "stopped";
        else if (run.status === "running") {
          run.status = "stopped";
          run.stop_reason = "stopped";
          run.ended_at = now();
        }
        return json(res, 200, { ok: true });
      }
      if (sub === "steer" && method === "POST") {
        const b = await readBody(req);
        const text = String(b.text || b.instruction || "").trim();
        if (!text) return json(res, 400, { error: "instruction text is required" });
        const evs = buildEvents(id);
        evs.push({
          run_id: id,
          seq: (evs[evs.length - 1]?.seq || 0) + 1,
          created_at: now(),
          kind: "note",
          text: `[Steer] ${text}`,
        });
        auditLog.unshift({
          id: auditLog.length + 1,
          ts: now(),
          actor: "admin",
          action: "run.steer",
          target: id,
          detail: text,
        });
        return json(res, 200, { ok: true, at: now() });
      }
      if (sub === "extend" && method === "POST") {
        const b = await readBody(req);
        run.max_duration_sec += Number(b.seconds) || 0;
        return json(res, 200, run);
      }
      if (sub === "scope" && method === "POST") {
        const b = await readBody(req);
        if (b.domains?.length) run.scope_domains = [...new Set([...(run.scope_domains || []), ...b.domains])];
        if (b.cidrs?.length) run.scope_cidrs = [...new Set([...(run.scope_cidrs || []), ...b.cidrs])];
        if (typeof b.allow_public_egress === "boolean") run.allow_public_egress = b.allow_public_egress;
        run.policy_revision++;
        return json(res, 200, run);
      }
      if (sub === "deny-rules" && method === "POST") {
        const b = await readBody(req);
        run.deny_rules = b.rules || [];
        run.policy_revision++;
        return json(res, 200, run);
      }
      if (sub === "profiles" && method === "POST") {
        const b = await readBody(req);
        run.profile_ids = b.profile_ids || [];
        run.rotate = Boolean(b.rotate);
        return json(res, 200, run);
      }
      if (sub === "rerun" && method === "POST") {
        const nr = {
          ...run,
          id: `r_${Math.random().toString(16).slice(2)}`,
          run_seq: nextRunSeq++,
          status: "queued",
          rounds: 0,
          restarts: 0,
          tokens_used: 0,
          summary: "",
          stop_reason: "",
          error: "",
          created_at: now(),
          started_at: undefined,
          ended_at: undefined,
          verified_count: 0,
        };
        runs.unshift(nr);
        return json(res, 201, nr);
      }
      if (sub === "loot") return json(res, 200, { items: lootByRun[id] || [] });
      if (sub === "report") {
        const loot = lootByRun[id] || [];
        const v = loot.filter((l) => l.verdict === "verified");
        const md = `# 战果报告\n\n## 目标\n\n${run.target}\n\n## 结论摘要\n\n${run.summary || "（运行尚未结束）"}\n\n## 已确认战果（${v.length}）\n\n${v.map((l, i) => `### ${i + 1}. ${l.vuln_class} — ${l.target}\n\n- 拿到啥：${l.plain}\n- 证据：\n\n\`\`\`\n${l.evidence}\n\`\`\`\n\n- 修复建议：${l.fix}\n`).join("\n")}\n`;
        if (q.get("format") === "json")
          return json(res, 200, {
            report_md: md,
            open_leads_md:
              "## 开放线索\n\n- Re-check the API docs endpoint for version disclosure.\n- Probe the static asset directory for leftover backups.\n",
          });
        res.writeHead(200, { "Content-Type": "text/markdown; charset=utf-8" });
        return res.end(md);
      }
      if (sub === "events") {
        const after = Number(q.get("after") || 0);
        return json(res, 200, { items: buildEvents(id).filter((e) => e.seq > after) });
      }
      if (sub === "egress") {
        const after = Number(q.get("after") || 0);
        return json(res, 200, { items: (egressByRun[id] || []).filter((e) => e.id > after) });
      }
      if (sub === "usage") {
        const rows = usageRows.filter((u) => u.run_id === id);
        const tot = {
          days: 0,
          calls: rows.length,
          errors: rows.filter((u) => u.status !== "ok").length,
          input_tokens: 0,
          output_tokens: 0,
          cache_read_tokens: 0,
          cache_write_tokens: 0,
          cost_eur: 0,
          avg_latency_ms: 0,
        };
        let lat = 0;
        for (const u of rows) {
          tot.input_tokens += u.input_tokens;
          tot.output_tokens += u.output_tokens;
          tot.cache_read_tokens += u.cache_read_tokens;
          tot.cache_write_tokens += u.cache_write_tokens;
          lat += u.latency_ms;
          const pr = profiles.find((x) => x.id === u.profile_id);
          if (pr)
            tot.cost_eur +=
              (u.input_tokens / 1e6) * pr.price_input_per_m +
              (u.output_tokens / 1e6) * pr.price_output_per_m +
              (u.cache_read_tokens / 1e6) * pr.price_cache_read_per_m;
        }
        tot.avg_latency_ms = rows.length ? lat / rows.length : 0;
        return json(res, 200, { totals: tot, items: rows.slice(0, Number(q.get("limit") || 200)) });
      }
      if (sub === "stream") {
        res.writeHead(200, {
          "Content-Type": "text/event-stream",
          "Cache-Control": "no-cache",
          Connection: "keep-alive",
        });
        const evs = buildEvents(id);
        let last = 0;
        let i = 0;
        const send = (e) => {
          res.write(`id: ${e.seq}\nevent: message\ndata: ${JSON.stringify(e)}\n\n`);
          last = e.seq;
        };
        for (const e of evs) {
          send(e);
          i++;
        }
        const live = run.status === "running";
        const timer = setInterval(() => {
          if (live && i < evs.length + 40) {
            i++;
            const e = {
              run_id: id,
              seq: last + 1,
              created_at: now(),
              kind: i % 3 === 0 ? "log" : "command",
              text:
                i % 3 === 0
                  ? "Checking the next candidate endpoint from the discovered API routes."
                  : `./.orch-bin/orch-http fetch https://${run.target}/api/v1/items?page=${i} -o /tmp/page.json`,
            };
            send(e);
          } else {
            res.write(": keepalive\n\n");
          }
        }, 2500);
        req.on("close", () => clearInterval(timer));
        return;
      }
    }
  }

  // --- loot ---
  if (p === "/loot" && method === "GET") {
    let items = Object.values(lootByRun).flat();
    if (q.get("verdict")) items = items.filter((l) => l.verdict === q.get("verdict"));
    if (q.get("disposition")) items = items.filter((l) => l.disposition === q.get("disposition"));
    if (q.get("q"))
      items = items.filter((l) =>
        JSON.stringify(l)
          .toLowerCase()
          .includes(String(q.get("q")).toLowerCase()),
      );
    return json(res, 200, { items });
  }
  {
    const m = p.match(/^\/loot\/(\d+)$/);
    if (m && method === "PATCH") {
      const b = await readBody(req);
      for (const arr of Object.values(lootByRun)) {
        const l = arr.find((x) => x.id === Number(m[1]));
        if (l) {
          if (b.disposition !== undefined) l.disposition = b.disposition;
          if (b.note !== undefined) l.note = b.note;
          if (b.tags !== undefined) l.tags = b.tags;
          return json(res, 200, l);
        }
      }
      return json(res, 404, { error: "loot not found" });
    }
  }

  // --- usage ---
  if (p === "/usage/summary") {
    const days = Number(q.get("days") || 30);
    const since = Date.now() - days * 86400000;
    const rows = usageRows.filter((u) => Date.parse(u.created_at) >= since);
    const byDay = groupUsage(
      rows,
      (u) => u.created_at.slice(0, 10),
      (u) => ({ day: u.created_at.slice(0, 10) }),
    ).sort((a, b) => a.day.localeCompare(b.day));
    return json(res, 200, { totals: usageTotals(days), by_day: byDay });
  }
  if (p === "/usage/by-profile") {
    const days = Number(q.get("days") || 30);
    const rows = usageRows.filter((u) => Date.parse(u.created_at) >= Date.now() - days * 86400000);
    return json(res, 200, {
      items: groupUsage(
        rows,
        (u) => u.profile_id,
        (u) => ({ profile_id: u.profile_id, profile_name: u.profile_name, model: u.model, format: u.format }),
      ),
    });
  }
  if (p === "/usage/by-run") {
    const days = Number(q.get("days") || 30);
    const rows = usageRows.filter((u) => Date.parse(u.created_at) >= Date.now() - days * 86400000);
    return json(res, 200, {
      items: groupUsage(
        rows,
        (u) => u.run_id,
        (u) => ({ profile_id: u.run_id }),
      ),
    });
  }
  if (p === "/usage/recent")
    return json(res, 200, {
      items: [...usageRows].sort((a, b) => b.id - a.id).slice(0, Number(q.get("limit") || 100)),
    });
  if (p === "/usage/export.csv") {
    res.writeHead(200, {
      "Content-Type": "text/csv; charset=utf-8",
      "Content-Disposition": 'attachment; filename="safeguard-usage.csv"',
    });
    return res.end(
      "id,created_at,run_id,round,purpose,profile_id,profile_name,model,format,input_tokens,output_tokens,cache_read_tokens,cache_write_tokens,latency_ms,status,error_class\n1,2026-01-01T00:00:00Z,r_demo,1,main,1,primary,gpt-5.2,openai,1000,200,0,0,900,ok,\n",
    );
  }

  // --- settings ---
  if (p === "/settings" && method === "GET") {
    return json(res, 200, {
      settings,
      egress: { pushed: false, last_error: "" },
      retry: retryPolicy,
      notify: settings.notify,
    });
  }
  if (p === "/settings" && method === "PUT") {
    const b = await readBody(req);
    // Simple sections: shallow merge over the current values.
    for (const k of ["autoscale", "retention", "notify", "llm_pool", "defaults", "agents"]) {
      if (b[k]) settings[k] = { ...settings[k], ...b[k] };
    }
    if (b.agents) {
      const ag = settings.agents;
      if (ag.auto_approve_max_concurrent_runs < 1 || ag.auto_approve_max_concurrent_runs > 32) {
        return json(res, 400, { error: "agents.auto_approve_max_concurrent_runs must be between 1 and 32" });
      }
      if (ag.daily_token_budget < 0 || ag.auto_approve_max_budget_tokens < 0) {
        return json(res, 400, { error: "agents token budgets must be >= 0" });
      }
    }
    // Secret-aware helper: a non-empty value stores the hint; "" (or "__clear__") clears;
    // "__keep__" (or "__masked__…") leaves the stored secret alone (mirrors ApplySecretSentinels).
    const applySecret = (cur, _key, value, setKey, hintKey) => {
      if (typeof value !== "string") return;
      if (value === "__keep__" || value.startsWith("__masked__")) return;
      if (value === "" || value === "__clear__") {
        cur[setKey] = false;
        cur[hintKey] = "";
        return;
      }
      cur[setKey] = true;
      cur[hintKey] = `…${value.slice(-4)}`;
    };
    if (b.egress) {
      const eg = b.egress;
      if (eg.mode) settings.egress.mode = eg.mode;
      if (eg.rotate_mode) settings.egress.rotate_mode = eg.rotate_mode;
      if (eg.rotate_interval_sec) settings.egress.rotate_interval_sec = eg.rotate_interval_sec;
      if (typeof eg.skip_unhealthy === "boolean") settings.egress.skip_unhealthy = eg.skip_unhealthy;
      applySecret(settings.egress, "global_proxy", eg.global_proxy, "global_proxy_set", "global_proxy_hint");
      applySecret(settings.egress, "private_proxy", eg.private_proxy, "private_proxy_set", "private_proxy_hint");
      if (settings.egress.mode === "proxy" && !settings.egress.global_proxy_set) {
        return json(res, 400, { error: "egress.global_proxy is required when mode is proxy" });
      }
    }
    if (b.intel) {
      const mergeSub = (cur, patch) => {
        for (const [kk, vv] of Object.entries(patch || {})) {
          if (kk.endsWith("_key") || kk === "proxy") {
            const setK = kk === "proxy" ? "proxy_set" : `${kk}_set`;
            const hintK = kk === "proxy" ? "proxy_hint" : `${kk}_hint`;
            applySecret(cur, kk, vv, setK, hintK);
          } else if (vv !== undefined) cur[kk] = vv;
        }
      };
      if (b.intel.web_search) mergeSub(settings.intel.web_search, b.intel.web_search);
      if (b.intel.shodan) mergeSub(settings.intel.shodan, b.intel.shodan);
      if (b.intel.fofa) mergeSub(settings.intel.fofa, b.intel.fofa);
      if (settings.intel.shodan.enabled && !settings.intel.shodan.api_key_set)
        return json(res, 400, { error: "shodan requires an API key" });
      if (settings.intel.fofa.enabled && (!settings.intel.fofa.email || !settings.intel.fofa.api_key_set))
        return json(res, 400, { error: "fofa requires an email and API key" });
      if (settings.intel.web_search.provider === "brave-free" && !settings.intel.web_search.brave_key_set)
        return json(res, 400, { error: "brave-free provider requires a Brave API key" });
      if (settings.intel.web_search.provider === "tavily" && !settings.intel.web_search.tavily_key_set)
        return json(res, 400, { error: "tavily provider requires a Tavily API key" });
    }
    if (b.autoscale) {
      const a = settings.autoscale;
      if (a.mode && !["off", "queue_only", "pressure_aware"].includes(a.mode))
        return json(res, 400, { error: "autoscale.mode must be off, queue_only or pressure_aware" });
      if (a.max_concurrent_runs < 1 || a.max_concurrent_runs > 64)
        return json(res, 400, { error: "autoscale.max_concurrent_runs must be between 1 and 64" });
      if (a.min_concurrent_runs < 1 || a.min_concurrent_runs > a.max_concurrent_runs)
        return json(res, 400, { error: "autoscale.min_concurrent_runs must be between 1 and max_concurrent_runs" });
      if (a.pressure_cpu_high < 40 || a.pressure_cpu_high > 98)
        return json(res, 400, { error: "autoscale.pressure_cpu_high must be between 40 and 98" });
      if (a.pressure_mem_high < 40 || a.pressure_mem_high > 98)
        return json(res, 400, { error: "autoscale.pressure_mem_high must be between 40 and 98" });
    }
    auditLog.unshift({
      id: auditLog.length + 1,
      ts: now(),
      actor: "admin",
      action: "settings.update",
      target: "",
      detail: Object.keys(b).join(","),
    });
    return json(res, 200, { settings });
  }
  if (p === "/settings/intel/test" && method === "POST") {
    const b = await readBody(req);
    if (b.provider === "shodan" && b.settings?.intel?.shodan?.api_key === "bad")
      return json(res, 200, { ok: false, error: "shodan: HTTP 401 (invalid API key)" });
    if (b.provider === "fofa" && !b.settings?.intel?.fofa?.email)
      return json(res, 200, { ok: false, error: "fofa: email is required" });
    return json(res, 200, { ok: true, message: `${b.provider}: connection ok` });
  }
  if (p === "/settings/proxy/test" && method === "POST") {
    const b = await readBody(req);
    if (!b.proxy) return json(res, 400, { error: "proxy is required" });
    if (b.proxy.includes("bad"))
      return json(res, 200, {
        ok: false,
        error: "proxy test failed (could not reach the egress IP echo endpoint through the proxy)",
      });
    return json(res, 200, { ok: true, latency_ms: 88, egress_ip: "198.51.100.44" });
  }
  if (p === "/proxy-pool" && method === "GET")
    return json(res, 200, { items: proxyPool, status: { pushed: true, last_push_at: minutesAgo(2), last_error: "" } });
  if (p === "/proxy-pool" && method === "POST") {
    const b = await readBody(req);
    if (!b.address || !/^(http|https|socks5h?):\/\//.test(b.address))
      return json(res, 400, { error: "proxy URL must start with http://, https:// or socks5://" });
    const e = {
      id: Math.max(0, ...proxyPool.map((x) => x.id)) + 1,
      label: b.label || b.address.replace(/^[a-z0-9]+:\/\//, ""),
      address_hint: b.address.replace(/^([a-z0-9]+:\/\/)[^@]*@/, "$1"),
      enabled: b.enabled !== false,
      last_check_at: null,
      last_check_ok: null,
      last_check_error: "",
      latency_ms: 0,
      egress_ip: "",
      created_at: now(),
      updated_at: now(),
    };
    proxyPool.push(e);
    return json(res, 201, e);
  }
  {
    const m = p.match(/^\/proxy-pool\/(\d+)(?:\/(check))?$/);
    if (m) {
      const id = Number(m[1]);
      const e = proxyPool.find((x) => x.id === id);
      if (!e) return json(res, 404, { error: "not found" });
      if (!m[2] && method === "PATCH") {
        const b = await readBody(req);
        if (b.label !== undefined) e.label = b.label;
        if (b.enabled !== undefined) e.enabled = b.enabled;
        if (b.address) e.address_hint = b.address.replace(/^([a-z0-9]+:\/\/)[^@]*@/, "$1");
        e.updated_at = now();
        return json(res, 200, e);
      }
      if (!m[2] && method === "DELETE") {
        proxyPool = proxyPool.filter((x) => x.id !== id);
        return json(res, 200, { ok: true });
      }
      if (m[2] === "check" && method === "POST") {
        e.last_check_at = now();
        e.last_check_ok = !e.label.includes("fail");
        e.last_check_error = e.last_check_ok ? "" : "dial tcp: i/o timeout";
        e.latency_ms = e.last_check_ok ? 55 : 0;
        e.egress_ip = e.last_check_ok ? "198.51.100.21" : "";
        return json(res, 200, {
          id,
          ok: e.last_check_ok,
          latency_ms: e.latency_ms,
          egress_ip: e.egress_ip,
          error: e.last_check_error,
        });
      }
    }
  }
  if (p === "/proxy-pool/check-all" && method === "POST") {
    const results = proxyPool
      .filter((e) => e.enabled)
      .map((e) => ({ id: e.id, ok: !e.label.includes("fail"), latency_ms: 50, egress_ip: "198.51.100.21", error: "" }));
    return json(res, 200, {
      results,
      checked: results.length,
      ok_count: results.filter((r) => r.ok).length,
      failed_count: results.filter((r) => !r.ok).length,
    });
  }
  if (p === "/proxy-pool/rotate" && method === "POST") return json(res, 200, { ok: true, entry: proxyPool[0] });

  // --- notify ---
  if (p === "/notify/meta") {
    return json(res, 200, {
      kinds: notifyKinds,
      stats: {
        channels: notifyChannels.length,
        channels_on: notifyChannels.filter((c) => c.enabled).length,
        sent_today: 3,
        pending: 0,
        failed: 1,
      },
      global: settings.notify,
    });
  }
  if (p === "/notify/channels" && method === "GET") return json(res, 200, { channels: notifyChannels });
  if (p === "/notify/channels" && method === "POST") {
    const b = await readBody(req);
    if (!b.name || !b.kind) return json(res, 400, { error: "name and kind are required" });
    const cfg = {};
    for (const [k, v] of Object.entries(b.config || {}))
      cfg[k] =
        typeof v === "string" && v.length > 6 && notifyKinds.find((n) => n.kind === b.kind)?.secret_keys.includes(k)
          ? `__masked__:…${v.slice(-6)}`
          : v;
    const ch = {
      id: notifySeq++,
      name: b.name,
      kind: b.kind,
      config: cfg,
      mode: b.mode || "realtime",
      enabled: b.enabled !== false,
      rate_per_min: b.rate_per_min || 20,
      filter: b.filter || {},
      revision: "r1",
      created_at: now(),
      updated_at: now(),
    };
    notifyChannels.push(ch);
    return json(res, 201, { id: ch.id, channel: ch });
  }
  {
    const m = p.match(/^\/notify\/channels\/(\d+)(?:\/(test))?$/);
    if (m) {
      const id = Number(m[1]);
      const ch = notifyChannels.find((x) => x.id === id);
      if (!ch) return json(res, 404, { error: "not found" });
      if (m[2] === "test" && method === "POST") return json(res, 200, { ok: true, latency_ms: 133 });
      if (!m[2] && method === "PATCH") {
        const b = await readBody(req);
        if (b.name !== undefined) ch.name = b.name;
        if (b.enabled !== undefined) ch.enabled = b.enabled;
        if (b.mode !== undefined) ch.mode = b.mode;
        if (b.rate_per_min !== undefined) ch.rate_per_min = b.rate_per_min;
        if (b.filter !== undefined) ch.filter = b.filter;
        if (b.config) {
          for (const [k, v] of Object.entries(b.config)) if (v !== undefined) ch.config[k] = v;
        }
        ch.updated_at = now();
        ch.revision = `r${Number(ch.revision.slice(1)) + 1}`;
        return json(res, 200, { id, channel: ch });
      }
      if (!m[2] && method === "DELETE") {
        notifyChannels = notifyChannels.filter((x) => x.id !== id);
        return json(res, 200, { ok: true });
      }
    }
  }
  if (p === "/notify/deliveries") return json(res, 200, { items: notifyDeliveries });

  // --- system / audit ---
  if (p === "/system/metrics") return json(res, 200, metricsSnapshot());
  if (p === "/system/sandbox")
    return json(res, 200, {
      configured: true,
      health: {
        run_isolation: "required",
        lease_protocol: 3,
        ok: true,
        docker: true,
        workers: 2,
        version: "0.9.4-next",
      },
      egress: { pushed: true, last_push_at: minutesAgo(2), last_error: "" },
    });
  if (p === "/system/queue") return json(res, 200, schedulerInfo());
  if (p === "/audit") return json(res, 200, { items: auditLog.slice(0, Number(q.get("limit") || 200)) });
  if (p === "/egress-events" && method === "DELETE") return json(res, 200, { deleted: 42 });

  // --- chats / items / supervisor ---
  if (p === "/chats" && method === "GET") {
    return json(res, 200, { items: chats, home_chat_id: HOME_CHAT_ID });
  }
  if (p === "/chats" && method === "POST") {
    const b = await readBody(req);
    const title = String(b.title || "").trim() || "New chat";
    const c = {
      id: `chat_${chatSeq++}`,
      kind: "chat",
      title,
      last_activity_at: now(),
      created_at: now(),
    };
    chats.push(c);
    chatMessages[c.id] = [];
    return json(res, 201, c);
  }
  {
    const m = p.match(/^\/chats\/([^/]+)(?:\/(messages|stream|reset))?$/);
    if (m) {
      const chatId = decodeURIComponent(m[1]);
      const sub = m[2] || "";
      const chat = chats.find((c) => c.id === chatId);
      if (!chat) return json(res, 404, { error: "chat not found" });

      if (!sub && method === "GET") {
        const after = Number(q.get("after") || 0);
        const limit = Number(q.get("limit") || 100);
        const list = (chatMessages[chatId] || []).filter((msg) => msg.id > after).slice(-limit);
        return json(res, 200, { chat, messages: list });
      }

      if (sub === "stream" && method === "GET") {
        res.writeHead(200, {
          "Content-Type": "text/event-stream",
          "Cache-Control": "no-cache",
          Connection: "keep-alive",
        });
        if (!chatSubscribers.has(chatId)) chatSubscribers.set(chatId, new Set());
        chatSubscribers.get(chatId).add(res);
        res.write(`event: ready\ndata: ${JSON.stringify({ type: "ready", chat_id: chatId, at: now() })}\n\n`);
        const timer = setInterval(() => {
          try {
            res.write(": keepalive\n\n");
          } catch {
            clearInterval(timer);
          }
        }, 15000);
        req.on("close", () => {
          clearInterval(timer);
          chatSubscribers.get(chatId)?.delete(res);
        });
        return;
      }

      if (sub === "reset" && method === "POST") {
        chat.closed_at = now();
        const nc = {
          id: `chat_${chatSeq++}`,
          kind: "chat",
          title: chat.title,
          parent_id: chat.id,
          last_activity_at: now(),
          created_at: now(),
        };
        chats.push(nc);
        chatMessages[nc.id] = [
          {
            id: chatMsgSeq++,
            chat_id: nc.id,
            role: "assistant",
            author: "chat",
            text: `Started a fresh segment continuing from ${chat.title}. Previous context has been summarized.`,
            created_at: now(),
          },
        ];
        return json(res, 200, nc);
      }

      if (sub === "messages" && method === "POST") {
        const b = await readBody(req);
        const text = String(b.text || "").trim();
        if (!text) return json(res, 400, { error: "message text is required" });
        if (chat.closed_at) return json(res, 400, { error: "chat is closed; start a new conversation" });

        const turnId = `ct-${Date.now()}-${Math.random().toString(16).slice(2, 6)}`;
        const userMsg = {
          id: chatMsgSeq++,
          chat_id: chatId,
          turn_id: turnId,
          role: "user",
          author: "operator",
          text,
          created_at: now(),
        };
        if (!chatMessages[chatId]) chatMessages[chatId] = [];
        chatMessages[chatId].push(userMsg);
        chat.last_activity_at = now();
        publishChatEvent(chatId, { type: "chat_message", turn_id: turnId, message: userMsg });

        // Extract domain-like target from user message or fallback to example.com.
        const hostMatch = text.match(/([a-zA-Z0-9-]+(?:\.[a-zA-Z0-9-]+)+)/);
        const targetHost = hostMatch ? hostMatch[1] : "example.com";

        setTimeout(() => {
          publishChatEvent(chatId, { type: "turn_start", turn_id: turnId });
          publishChatEvent(chatId, {
            type: "chat_tool",
            turn_id: turnId,
            phase: "call",
            name: "delegate_to_supervisor",
            arguments: JSON.stringify({ instruction: text }),
          });
          setTimeout(() => {
            publishChatEvent(chatId, {
              type: "chat_tool",
              turn_id: turnId,
              phase: "result",
              name: "delegate_to_supervisor",
              is_error: false,
              preview: '{"status":"queued_for_supervisor"}',
            });
            const chunks = [
              "已理解你的需求，",
              `正在将针对 \`${targetHost}\` 的测试任务`,
              "转交主管 Agent 评估并调度执行，请稍候查看主管汇报。",
            ];
            chunks.forEach((delta, idx) => {
              setTimeout(() => {
                publishChatEvent(chatId, { type: "chat_delta", turn_id: turnId, delta });
              }, idx * 80);
            });
            setTimeout(
              () => {
                const replyMsg = {
                  id: chatMsgSeq++,
                  chat_id: chatId,
                  turn_id: turnId,
                  role: "assistant",
                  author: "chat",
                  text: chunks.join(""),
                  tool_calls: [{ name: "delegate_to_supervisor", arguments: JSON.stringify({ instruction: text }) }],
                  created_at: now(),
                };
                chatMessages[chatId].push(replyMsg);
                chat.last_activity_at = now();
                publishChatEvent(chatId, { type: "chat_message", turn_id: turnId, message: replyMsg });
              },
              chunks.length * 80 + 60,
            );
          }, 120);
        }, 250);

        setTimeout(() => {
          const newRun = createMockRun({ target: targetHost, objective: text }, "supervisor");
          const supMsg = {
            id: chatMsgSeq++,
            chat_id: chatId,
            role: "assistant",
            author: "supervisor",
            text: `主管已接管：为你创建了 run \`${newRun.id}\`（#${newRun.run_seq}，目标 \`${newRun.target}\`），正在队列中准备执行。`,
            created_at: now(),
          };
          chatMessages[chatId].push(supMsg);
          chat.last_activity_at = now();
          supervisorState.turns_total++;
          supervisorState.last_turn_at = now();
          supervisorState.last_summary = `Launched run #${newRun.run_seq} for ${newRun.target}`;
          supervisorState.recent_decisions.unshift(`Launched run #${newRun.run_seq} for ${newRun.target}`);
          publishChatEvent(chatId, { type: "chat_message", message: supMsg });
        }, 1100);

        return json(res, 202, { turn_id: turnId, chat_id: chatId, status: "accepted" });
      }
    }
  }

  if (p === "/items" && method === "GET") {
    const st = q.get("status") || "";
    let list = agentItems;
    if (st === "open") {
      list = agentItems.filter((it) => !["done", "canceled"].includes(it.status));
    } else if (st && st !== "all") {
      list = agentItems.filter((it) => it.status === st);
    }
    return json(res, 200, { items: list });
  }
  if (p === "/items" && method === "POST") {
    const b = await readBody(req);
    const title = String(b.title || "").trim();
    if (!title) return json(res, 400, { error: "title is required" });
    const num = itemSeq++;
    const it = {
      id: `item_${num}`,
      number: num,
      chat_id: b.chat_id || HOME_CHAT_ID,
      title,
      done_means: b.done_means || "",
      status: "planned",
      kind: "goal",
      question: { text: "" },
      links: [],
      origin: "operator",
      note: "",
      version: 1,
      last_activity_at: now(),
      created_at: now(),
    };
    agentItems.unshift(it);
    itemEvents[it.id] = [{ id: Date.now(), kind: "created", actor: "admin", body: title, created_at: now() }];
    publishChatEvent(it.chat_id, { type: "item_updated", item: it });
    return json(res, 201, it);
  }
  {
    const m = p.match(/^\/items\/([^/]+)(?:\/(answer|status))?$/);
    if (m) {
      const ref = decodeURIComponent(m[1]);
      const sub = m[2] || "";
      const it = findItemByRef(ref);
      if (!it) return json(res, 404, { error: "item not found" });

      if (!sub && method === "GET") {
        return json(res, 200, { item: it, events: itemEvents[it.id] || [] });
      }

      if (sub === "answer" && method === "POST") {
        if (it.status !== "needs_you") {
          return json(res, 400, { error: `item #${it.number} is not awaiting approval (status=${it.status})` });
        }
        const b = await readBody(req);
        const approve = b.approve !== false;
        const answerText = String(b.answer || (approve ? "Approved" : "Rejected"));
        it.question = { ...it.question, answer: answerText, answered_by: "admin" };
        it.version++;
        it.last_activity_at = now();
        it.closed_at = now();

        let supText = "";
        if (approve && it.question.action === "launch_run") {
          const payload = it.action_payload || { target: "approved-target.example", objective: it.title };
          const nr = createMockRun(payload, "supervisor", it.id);
          it.links = [...new Set([...(it.links || []), `run:${nr.id}`])];
          it.status = "done";
          supText = `已收到审批（Item #${it.number}：${answerText}），主管已启动 run \`${nr.id}\`（#${nr.run_seq}，目标 \`${nr.target}\`）。`;
        } else if (approve) {
          it.status = "done";
          supText = `已收到决策回复（Item #${it.number}：${answerText}），主管将继续推进。`;
        } else {
          it.status = "canceled";
          supText = `审批已拒绝（Item #${it.number}：${answerText}），主管已取消该待办动作。`;
        }

        if (!itemEvents[it.id]) itemEvents[it.id] = [];
        itemEvents[it.id].push({
          id: Date.now(),
          kind: approve ? "approved" : "rejected",
          actor: "admin",
          body: answerText,
          created_at: now(),
        });

        const cid = it.chat_id || HOME_CHAT_ID;
        const supMsg = {
          id: chatMsgSeq++,
          chat_id: cid,
          role: "assistant",
          author: "supervisor",
          text: supText,
          created_at: now(),
        };
        if (!chatMessages[cid]) chatMessages[cid] = [];
        chatMessages[cid].push(supMsg);
        publishChatEvent(cid, { type: "item_updated", item: it });
        publishChatEvent(cid, { type: "chat_message", message: supMsg });
        return json(res, 200, it);
      }

      if (sub === "status" && method === "POST") {
        const b = await readBody(req);
        const st = String(b.status || "").trim();
        if (!st) return json(res, 400, { error: "status is required" });
        if (st === "needs_you") return json(res, 400, { error: "status needs_you can only be set by supervisor" });
        it.status = st;
        if (b.note !== undefined) it.note = String(b.note);
        it.version++;
        it.last_activity_at = now();
        if (st === "done" || st === "canceled") it.closed_at = now();
        publishChatEvent(it.chat_id || HOME_CHAT_ID, { type: "item_updated", item: it });
        return json(res, 200, it);
      }
    }
  }

  if (p === "/supervisor" && method === "GET") {
    return json(res, 200, {
      supervisor: supervisorState,
      recent_wakeups: supervisorWakeups.slice(0, 10),
      settings: settings.agents,
    });
  }
  if (p === "/supervisor/instruct" && method === "POST") {
    const b = await readBody(req);
    const text = String(b.text || "").trim();
    if (!text) return json(res, 400, { error: "text is required" });
    const wid = wakeupSeq++;
    supervisorWakeups.unshift({
      id: wid,
      kind: "operator_instruction",
      status: "queued",
      created_at: now(),
      payload: { text, run_ids: b.run_ids || [] },
    });
    supervisorState.state = "thinking";
    supervisorState.pending_wakeups++;
    setTimeout(() => {
      supervisorState.state = "idle";
      supervisorState.pending_wakeups = Math.max(0, supervisorState.pending_wakeups - 1);
      supervisorState.turns_total++;
      supervisorState.last_turn_at = now();
      supervisorState.last_summary = `Processed direct instruction: ${text.slice(0, 80)}`;
      const msg = {
        id: chatMsgSeq++,
        chat_id: HOME_CHAT_ID,
        role: "assistant",
        author: "supervisor",
        text: `主管已收到直接指令（wakeup #${wid}）：${text}`,
        created_at: now(),
      };
      chatMessages[HOME_CHAT_ID].push(msg);
      publishChatEvent(HOME_CHAT_ID, { type: "chat_message", message: msg });
    }, 500);
    return json(res, 202, { wakeup_id: wid, status: "queued" });
  }

  // legacy aliases
  if (p === "/models" && method === "GET")
    return json(res, 200, { items: profiles.map(profileView), profiles: profiles.map(profileView) });

  return json(res, 404, { error: `mock: no handler for ${method} ${p}` });
}

const server = createServer(async (req, res) => {
  const url = new URL(req.url || "/", `http://localhost:${port}`);
  try {
    if (url.pathname.startsWith("/api/") || url.pathname === "/api") {
      await handleApi(req, res, url);
      return;
    }
    serveStatic(req, res, url.pathname);
  } catch (err) {
    json(res, 500, { error: String(err?.message || err) });
  }
});

server.listen(port, "127.0.0.1", () => {
  console.log(`mock server: http://127.0.0.1:${port}  (static: ${staticDir})`);
});
