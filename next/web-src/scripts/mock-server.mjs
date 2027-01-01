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

const COMPLIANCE_DENY_RULES = [
  { kind: "domain_suffix", pattern: "gov.cn" },
  { kind: "domain_suffix", pattern: "edu.cn" },
  { kind: "domain_suffix", pattern: "mil.cn" },
  { kind: "exact_ip", pattern: "169.254.169.254" },
];

const userDenyRulesByRun = {
  "r_2f8a1c9e-7b3d-4c55-9e10-aa11bb22cc33": [{ kind: "domain_suffix", pattern: "billing.acme-demo.example" }],
};

let runs = [
  {
    id: "r_2f8a1c9e-7b3d-4c55-9e10-aa11bb22cc33",
    run_seq: 12,
    target: "app.acme-demo.example",
    title: "Staging portal auth & API audit",
    objective: "Verify authentication bypass candidates on the staging portal and collect evidence.",
    origin: "bot",
    bot_id: "bot_chief",
    item_id: "item_1",
    item_number: 1,
    item_title: "Verify authentication bypasses on app.acme-demo.example",
    scope_domains: ["app.acme-demo.example", "api.acme-demo.example"],
    scope_cidrs: ["203.0.113.0/24"],
    allow_public_egress: true,
    deny_rules: [{ kind: "domain_suffix", pattern: "billing.acme-demo.example" }, ...COMPLIANCE_DENY_RULES],
    policy_revision: 3,
    status: "running",
    model_config_id: 1,
    profile_ids: [1, 2],
    rotate: true,
    enable_intel: true,
    max_rounds: 0,
    max_duration_sec: 0,
    max_tokens: 0,
    rounds: 14,
    restarts: 1,
    tokens_used: 482133,
    summary: "",
    stop_reason: "",
    error: "",
    created_at: minutesAgo(62),
    started_at: minutesAgo(61),
    last_progress_at: minutesAgo(36),
    stagnant: true,
    verified_count: 2,
    hyp_total: 6,
    hyp_verified: 2,
    hyp_active: 1,
    hyp_open: 2,
    hyp_refuted: 1,
    expansion_cycle: 2,
    current_hypothesis: "Admin debug parameter auth bypass on /admin/login",
    is_cve_focused: true,
  },
  {
    id: "r260101153000abcdef123456",
    run_seq: 11,
    target: "git.acme-demo.example",
    title: "Self-hosted Git exposure review",
    objective: "Review the self-hosted Git service for exposed repositories and weak credentials.",
    origin: "operator",
    scope_domains: ["git.acme-demo.example"],
    scope_cidrs: [],
    allow_public_egress: true,
    deny_rules: [...COMPLIANCE_DENY_RULES],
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
    hyp_total: 5,
    hyp_verified: 2,
    hyp_active: 0,
    hyp_open: 0,
    hyp_refuted: 3,
    expansion_cycle: 1,
    is_cve_focused: false,
  },
  {
    id: "r_9f8e7d6c-5b4a-4321-9876-543210fedcba",
    run_seq: 10,
    target: "mail.acme-demo.example",
    objective: "Check webmail for username enumeration and missing rate limits.",
    origin: "bot",
    bot_id: "bot_recon1",
    scope_domains: ["mail.acme-demo.example"],
    scope_cidrs: [],
    allow_public_egress: true,
    deny_rules: [...COMPLIANCE_DENY_RULES],
    policy_revision: 1,
    status: "queued",
    model_config_id: 0,
    profile_ids: [],
    rotate: false,
    enable_intel: false,
    max_rounds: 0,
    max_duration_sec: 0,
    max_tokens: 0,
    rounds: 0,
    restarts: 0,
    tokens_used: 0,
    summary: "",
    stop_reason: "",
    error: "",
    queue_blocked_reason: "等待同目标主机租约释放（run #12 正在扫描）",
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
    allow_public_egress: true,
    deny_rules: [...COMPLIANCE_DENY_RULES],
    policy_revision: 2,
    status: "stopped",
    model_config_id: 2,
    profile_ids: [],
    rotate: false,
    enable_intel: false,
    max_rounds: 0,
    max_duration_sec: 0,
    max_tokens: 0,
    rounds: 26,
    restarts: 0,
    tokens_used: 90321,
    summary: "No further attack surface found after cache key tests.",
    stop_reason: "stagnation",
    error: "长期无新进展，看门狗优雅退出释放并发槽位（可重新指派方向后继续）",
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
    deny_rules: [...COMPLIANCE_DENY_RULES],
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
    stop_reason: "error:llm_unavailable",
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
      title: "Server version header disclosure",
      category: "other",
      severity: "low",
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

// Seed extra deterministic loot items so /loot has 48+ mixed records for pagination & facets.
(function seedExtraLoot() {
  const base0 = lootByRun[runs[0].id];
  base0[0].title = "Admin panel authentication bypass via ?debug=1";
  base0[0].category = "unauth";
  base0[0].severity = "critical";
  base0[0].poc_content = "curl -sS 'https://app.acme-demo.example/admin/?debug=1' | grep operator-console";
  base0[0].baseline_content = "curl -sS -o /dev/null -w '%{http_code}' 'https://app.acme-demo.example/admin/' # 302";
  base0[1].title = "Public .env file leaks API token";
  base0[1].category = "credential";
  base0[1].severity = "high";
  base0[1].secret = "sk-mock-acme-env-token-11223344556677889900";
  base0[2].title = "Exposed .git/HEAD metadata";
  base0[2].category = "other";
  base0[2].severity = "medium";
  const base1 = lootByRun[runs[1].id];
  base1[0].title = "Unauthenticated Git backup archive download";
  base1[0].category = "unauth";
  base1[0].severity = "high";
  base1[0].poc_content = "curl -sI 'https://git.acme-demo.example/repos/backup.git'";
  base1[1].title = "Default admin credentials on Git service";
  base1[1].category = "credential";
  base1[1].severity = "critical";
  base1[1].secret = "admin:mock-default-git-pass-2026";

  const sevs = ["critical", "high", "medium", "low", "info"];
  const cats = ["rce", "sqli", "unauth", "other"];
  const verdicts = [
    "verified",
    "verified",
    "verified",
    "unverified",
    "sealed",
    "rejected",
    "low_value",
    "out_of_scope",
  ];
  const disps = ["open", "open", "confirmed", "reported", "accepted", "fixed", "ignored", "duplicate"];
  const hosts = [
    "app.acme-demo.example",
    "api.acme-demo.example",
    "git.acme-demo.example",
    "mail.acme-demo.example",
    "cdn.acme-demo.example",
  ];
  for (let i = 0; i < 42; i++) {
    const id = 200 + i;
    const isCred = i % 4 === 0;
    const run = runs[i % 2];
    const sev = sevs[i % sevs.length];
    const cat = isCred ? "credential" : cats[i % cats.length];
    const verdict = verdicts[i % verdicts.length];
    const disp = disps[i % disps.length];
    const host = hosts[i % hosts.length];
    lootByRun[run.id].push({
      id,
      run_id: run.id,
      dedup_key: `k_extra_${id}`,
      kind: isCred ? "credential" : "vuln",
      title: isCred
        ? `Leaked mock ${cat} token #${id}`
        : `${cat.toUpperCase()} candidate on /api/v${(i % 3) + 1}/item/${id}`,
      category: cat,
      severity: sev,
      severity_source: i % 5 === 0 ? "manual" : "auto",
      target: `https://${host}/api/v${(i % 3) + 1}/item/${id}`,
      vuln_class: isCred ? "Leaked secret" : cat.toUpperCase(),
      plain: isCred
        ? `Mock plaintext credential extracted from staging artifact #${id} on ${host}.`
        : `Automated probe observed ${cat.toUpperCase()} indicator on ${host}/api/v${(i % 3) + 1}/item/${id}.`,
      fix: isCred
        ? "Rotate the exposed credential and restrict artifact access."
        : "Apply input validation and enforce authorization checks.",
      evidence: i % 2 === 0 ? `HTTP 200 from https://${host}/api/v${(i % 3) + 1}/item/${id}\nmatched_rule=${cat}` : "",
      verdict,
      qualification: verdict === "verified" ? "qualified" : verdict,
      spend_usd: Number((0.05 + (i % 7) * 0.08).toFixed(2)),
      spend_known: true,
      reason: verdict === "rejected" ? "Response matched baseline error page." : "",
      occurrences: 1 + (i % 3),
      updated_at: minutesAgo(15 + i * 95),
      disposition: disp,
      note: i % 6 === 0 ? "Reviewed in triage." : "",
      tags: isCred ? ["secrets", "mock"] : [cat, "api"],
      secret: isCred ? `sk-mock-loot-${id}-${"a1b2c3d4e5f6".slice(0, 12)}` : "",
      poc_content: !isCred && i % 3 === 0 ? `curl -sS 'https://${host}/api/v${(i % 3) + 1}/item/${id}'` : "",
      baseline_content: !isCred && i % 6 === 0 ? `curl -sS 'https://${host}/api/v${(i % 3) + 1}/health'` : "",
    });
  }
})();

const SEV_RANK = { critical: 0, high: 1, medium: 2, low: 3, info: 4 };
const VERDICT_RANK = { verified: 0, unverified: 1, sealed: 2, low_value: 3, out_of_scope: 4, rejected: 5 };

function lootSummaryView(l) {
  return {
    id: l.id,
    run_id: l.run_id,
    kind: l.kind,
    target: l.target,
    vuln_class: l.vuln_class || "",
    title: l.title || "",
    category: l.category || "",
    severity: l.severity || "medium",
    severity_source: l.severity_source || "auto",
    plain: String(l.plain || "").slice(0, 600),
    fix: String(l.fix || "").slice(0, 300),
    verdict: l.verdict,
    disposition: l.disposition || "open",
    note: l.note || "",
    tags: l.tags || [],
    occurrences: l.occurrences || 1,
    updated_at: l.updated_at,
    has_poc: Boolean(l.poc_content),
    has_baseline: Boolean(l.baseline_content),
    has_evidence: Boolean(l.evidence),
    has_secret: Boolean(l.secret),
    ...(l.secret ? { secret: l.secret } : {}),
  };
}

function queryLoot(q) {
  const all = Object.values(lootByRun).flat();
  const csv = (name) =>
    String(q.get(name) || "")
      .split(",")
      .map((s) => s.trim())
      .filter(Boolean);
  const scope = q.get("scope") || "all";
  const rawVerdict = String(q.get("verdict") || "").trim();
  const verdicts = rawVerdict && rawVerdict !== "all" && rawVerdict !== "*" ? csv("verdict") : [];
  const severities = csv("severity");
  const categories = csv("category");
  const dispositions = csv("disposition");
  const kind = q.get("kind") || "";
  const vulnClass = (q.get("vuln_class") || "").toLowerCase();
  const target = (q.get("target") || "").toLowerCase();
  const kw = (q.get("q") || "").toLowerCase();
  const manual = q.get("manual") === "true";
  const hasPoc = q.get("has_poc") || "";
  const hasSecret = q.get("has_secret") || "";
  const days = Number(q.get("days") || 0);
  const since = days > 0 ? Date.now() - days * 86400000 : 0;

  const baseMatch = (l, opts = {}) => {
    if (!opts.skipScope) {
      if (scope === "vuln" && l.kind === "credential") return false;
      if (scope === "credential" && l.kind !== "credential") return false;
    }
    if (!opts.skipVerdict && verdicts.length && !verdicts.includes(l.verdict)) return false;
    if (!opts.skipSeverity && severities.length && !severities.includes(l.severity || "medium")) return false;
    if (!opts.skipCategory && categories.length && !categories.includes(l.category || "other")) return false;
    if (dispositions.length && !dispositions.includes(l.disposition || "open")) return false;
    if (kind && l.kind !== kind) return false;
    if (vulnClass && !(l.vuln_class || "").toLowerCase().includes(vulnClass)) return false;
    if (target && !(l.target || "").toLowerCase().includes(target)) return false;
    if (manual && l.severity_source !== "manual") return false;
    if (hasPoc === "true" && !l.poc_content) return false;
    if (hasPoc === "false" && l.poc_content) return false;
    if (hasSecret === "true" && !l.secret) return false;
    if (hasSecret === "false" && l.secret) return false;
    if (since > 0 && Date.parse(l.updated_at) < since) return false;
    if (kw && !JSON.stringify(l).toLowerCase().includes(kw)) return false;
    return true;
  };

  const matched = all.filter((l) => baseMatch(l));
  const sort = q.get("sort") || "default";
  matched.sort((a, b) => {
    if (sort === "recent") return Date.parse(b.updated_at) - Date.parse(a.updated_at);
    if (sort === "target") return (a.target || "").localeCompare(b.target || "");
    if (sort === "severity") {
      return (
        (SEV_RANK[a.severity] ?? 9) - (SEV_RANK[b.severity] ?? 9) || Date.parse(b.updated_at) - Date.parse(a.updated_at)
      );
    }
    return (
      (VERDICT_RANK[a.verdict] ?? 9) - (VERDICT_RANK[b.verdict] ?? 9) ||
      (SEV_RANK[a.severity] ?? 9) - (SEV_RANK[b.severity] ?? 9) ||
      Date.parse(b.updated_at) - Date.parse(a.updated_at)
    );
  });

  const sevCounts = {};
  for (const l of all.filter((x) => baseMatch(x, { skipSeverity: true }))) {
    const k = l.severity || "medium";
    sevCounts[k] = (sevCounts[k] || 0) + 1;
  }
  const catCounts = {};
  for (const l of all.filter((x) => baseMatch(x, { skipCategory: true }))) {
    const k = l.category || "other";
    catCounts[k] = (catCounts[k] || 0) + 1;
  }
  const verdictCounts = {};
  for (const l of all.filter((x) => baseMatch(x, { skipVerdict: true }))) {
    verdictCounts[l.verdict] = (verdictCounts[l.verdict] || 0) + 1;
  }
  const scopeBase = all.filter((x) => baseMatch(x, { skipScope: true }));
  const credential_total = scopeBase.filter((x) => x.kind === "credential").length;
  const vuln_total = scopeBase.length - credential_total;

  const limit = Math.min(200, Math.max(1, Number(q.get("limit") || 30)));
  const offset = Math.max(0, Number(q.get("offset") || 0));
  return {
    items: matched.slice(offset, offset + limit).map(lootSummaryView),
    allMatched: matched,
    total: matched.length,
    limit,
    offset,
    facets: {
      severity: sevCounts,
      category: catCounts,
      verdict: verdictCounts,
      total: matched.length,
      credential_total,
      vuln_total,
    },
    severity_counts: sevCounts,
  };
}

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
      let purpose = "main";
      if (i % 5 === 0) purpose = "compaction";
      else if (i % 7 === 0) purpose = "handoff";
      usageRows.push({
        id: id++,
        run_id: d < 2 ? runs[0].id : runs[1 + (d % 2)].id,
        round: 1 + i,
        purpose,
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
    max_concurrent_runs: 0,
    min_concurrent_runs: 1,
    max_concurrent_cap: 128,
    pressure_cpu_high: 85,
    pressure_mem_high: 85,
    pressure_disk_high: 90,
    target_lease_enabled: true,
  },
  retention: {
    usage_days: 365,
    events_days: 60,
    egress_days: 60,
    run_days: 90,
    disk_soft_percent: 80,
    disk_hard_percent: 92,
    session_compress_days: 7,
    http_keep_days: 30,
  },
  notify: { enabled: true, public_base_url: "", digest_interval_min: 30, summary_max_runes: 120 },
  llm_pool: { enabled: true, bind_fallback: false, breaker_after: 3, cooldown_sec: 0 },
  defaults: { max_rounds: 0, max_duration_sec: 0, max_tokens: 0 },
  agents: {
    autonomy_mode: "full_auto",
    chat_profile_id: 0,
    supervisor_profile_id: 0,
    auto_launch_enabled: true,
    strict_supervisor_dispatch: false,
    daily_token_budget: 0,
    auto_approve_max_concurrent_runs: 0,
    auto_approve_max_budget_tokens: 0,
    supervisor_auto_reply: true,
    soul_overrides: "",
    bot_max_steps: 0,
    bot_turn_timeout_sec: 0,
    patrol_minutes: 5,
    patrol_stale_minutes: 30,
    patrol_backoff_minutes: 60,
    patrol_backoff_cap_minutes: 480,
    knowledge_retrieval: true,
    auto_model_select: false,
    stagnation_no_progress_min: 45,
    stagnation_hard_exit_min: 120,
    stagnation_nudge_min: 10,
    sandbox_stall_timeouts: 6,
    sandbox_stall_window_min: 30,
    sandbox_error_burst: 8,
  },
};

// --- bots, chat, items, supervisor fixtures ---
const CHIEF_BOT_ID = "bot_chief";
const RECON_BOT_ID = "bot_recon1";
const HOME_CHAT_ID = "chat_home";
const RECON_HOME_CHAT_ID = "chat_recon1_home";

let botSeq = 3;
let chatSeq = 3;
let chatMsgSeq = 20;
let itemSeq = 4;
let wakeupSeq = 4;
let mailSeq = 3;
let memorySeq = 5;

const BOT_NAME_RE = /^[a-zA-Z][a-zA-Z0-9_-]{0,31}$/;
const SECRET_LIKE_RE =
  /(sk-[a-zA-Z0-9_-]{12,}|ghp_[a-zA-Z0-9]{20,}|AKIA[0-9A-Z]{16}|-----BEGIN [A-Z ]*PRIVATE KEY-----|eyJ[A-Za-z0-9_-]{20,}\.[A-Za-z0-9_-]{10,})/i;

const botTemplates = [
  {
    role_template: "chief",
    title: "总管 Bot",
    description: "全局协调者：理解主人目标、拆解成 Item、审批内自主调度、必要时申请创建专家 Bot，统一向主人汇报。",
    soul: "你是【总管 Bot】，平台的总协调者与主对话窗口负责人，直接和主人交流。拆解目标、分派给专家 Bot，并把审批与进展汇总给主人。",
    max_concurrent_runs: 0,
    daily_token_budget: 20000000,
    launch_token_cap: 10000000,
    public_launch_requires_approval: true,
    autonomy: "bounded",
  },
  {
    role_template: "recon",
    title: "侦察 Bot",
    description: "负责子域/端口/指纹/攻击面测绘与信息收集，产出结构化线索并交接给漏洞验证 Bot。",
    soul: "你是【侦察 Bot】，专注目标攻击面测绘与信息收集。产出结构化线索后交接给漏洞验证 Bot。",
    max_concurrent_runs: 2,
    daily_token_budget: 5000000,
    launch_token_cap: 5000000,
    public_launch_requires_approval: true,
    autonomy: "bounded",
  },
  {
    role_template: "vuln",
    title: "漏洞验证 Bot",
    description: "对目标/线索做 PoC 与基线验证、推进假设闭环，产出经验证的战果与证据。",
    soul: "你是【漏洞验证 Bot】，专注对可疑攻击面进行 PoC 与基线验证，输出经验证战果与完整复现证据。",
    max_concurrent_runs: 2,
    daily_token_budget: 8000000,
    launch_token_cap: 5000000,
    public_launch_requires_approval: true,
    autonomy: "bounded",
  },
  {
    role_template: "intel",
    title: "情报与凭据 Bot",
    description: "负责外部情报（Shodan/FOFA/Web Search）与凭据线索整理，默认不自动外呼验证凭据。",
    soul: "你是【情报与凭据 Bot】，负责外部情报检索与脱敏凭据线索整理。",
    max_concurrent_runs: 1,
    daily_token_budget: 3000000,
    launch_token_cap: 3000000,
    public_launch_requires_approval: true,
    autonomy: "bounded",
  },
  {
    role_template: "report",
    title: "报告与复盘 Bot",
    description: "汇总已确认战果与证据，生成结构化中文报告、误报复盘并沉淀经验。",
    soul: "你是【报告与复盘 Bot】，汇总已验证战果与证据，输出结构化中文报告并沉淀复盘经验。",
    max_concurrent_runs: 1,
    daily_token_budget: 3000000,
    launch_token_cap: 2000000,
    public_launch_requires_approval: true,
    autonomy: "bounded",
  },
  {
    role_template: "custom",
    title: "自定义 Bot",
    description: "自定义角色与职责，可按需配置模型、并发与预算。",
    soul: "你是一个专业的工作 Bot，负责推进分配给你的目标 Item，并严格遵守平台审批与安全规则。",
    max_concurrent_runs: 1,
    daily_token_budget: 5000000,
    launch_token_cap: 5000000,
    public_launch_requires_approval: true,
    autonomy: "bounded",
  },
];

let bots = [
  {
    id: CHIEF_BOT_ID,
    name: "chief",
    title: "总管 Bot",
    role_template: "chief",
    soul: botTemplates[0].soul,
    model_profile_id: 0,
    is_chief: true,
    enabled: true,
    autonomy: "bounded",
    max_concurrent_runs: 0,
    daily_token_budget: 20000000,
    launch_token_cap: 10000000,
    public_launch_requires_approval: true,
    state: "idle",
    last_summary: "正在跟进 app.acme-demo.example 认证评估，已提交 1 项新建 Bot 审批。",
    last_error: "",
    turns_total: 7,
    home_chat_id: HOME_CHAT_ID,
    created_by: "system",
    created_at: daysAgo(5),
    updated_at: minutesAgo(4),
    pending_wakeups: 0,
  },
  {
    id: RECON_BOT_ID,
    name: "recon1",
    title: "侦察 Bot",
    role_template: "recon",
    soul: botTemplates[1].soul,
    model_profile_id: 1,
    is_chief: false,
    enabled: true,
    autonomy: "bounded",
    max_concurrent_runs: 2,
    daily_token_budget: 5000000,
    launch_token_cap: 5000000,
    public_launch_requires_approval: true,
    state: "idle",
    last_summary: "已完成 app.acme-demo.example 子域测绘，等待 portal.acme-demo.example 公网出站审批。",
    last_error: "",
    turns_total: 3,
    home_chat_id: RECON_HOME_CHAT_ID,
    created_by: "operator",
    created_at: daysAgo(2),
    updated_at: minutesAgo(6),
    pending_wakeups: 0,
  },
];

const agentMemories = {
  [CHIEF_BOT_ID]: [
    {
      id: 1,
      agent: `bot:${CHIEF_BOT_ID}`,
      fact: "acme-demo.example 生产计费域 billing.acme-demo.example 禁止扫描。",
      source: "operator",
      created_at: daysAgo(2),
    },
  ],
  [RECON_BOT_ID]: [
    {
      id: 2,
      agent: `bot:${RECON_BOT_ID}`,
      fact: "app.acme-demo.example 前置 Nginx 反向代理，/admin/ 路径存在调试参数。",
      source: "bot",
      created_at: hoursAgo(3),
    },
  ],
};

const botMails = [
  {
    id: 1,
    from_bot: CHIEF_BOT_ID,
    to_bot: RECON_BOT_ID,
    kind: "handoff",
    item_id: "item_1",
    body: "请对 app.acme-demo.example 与 api.acme-demo.example 执行子域与端点指纹测绘，产出入口清单后回报。",
    refs: [`run:${runs[0].id}`],
    hops: 1,
    requires_action: false,
    status: "processed",
    created_at: minutesAgo(41),
  },
  {
    id: 2,
    from_bot: RECON_BOT_ID,
    to_bot: CHIEF_BOT_ID,
    kind: "report",
    item_id: "item_1",
    body: "测绘完成：发现 /admin/login 与 api.acme-demo.example/.env，建议申请漏洞验证 Bot 进行深度验证。",
    refs: [`run:${runs[0].id}`],
    hops: 1,
    requires_action: false,
    status: "processed",
    created_at: minutesAgo(10),
  },
];

function findBotByRef(ref) {
  return bots.find((b) => b.id === ref || b.name === ref || b.title === ref);
}

function botInfoView(b) {
  const activeRuns = runs.filter((r) => r.bot_id === b.id && (r.status === "running" || r.status === "queued")).length;
  const needsYouItems = agentItems.filter((it) => it.bot_id === b.id && it.status === "needs_you").length;
  return {
    ...b,
    pending_wakeups: b.pending_wakeups || 0,
    active_runs: activeRuns,
    needs_you_items: needsYouItems,
  };
}

const chats = [
  {
    id: HOME_CHAT_ID,
    kind: "home",
    bot_id: CHIEF_BOT_ID,
    title: "总管 Bot 的对话",
    last_activity_at: minutesAgo(4),
    created_at: daysAgo(3),
  },
  {
    id: RECON_HOME_CHAT_ID,
    kind: "home",
    bot_id: RECON_BOT_ID,
    title: "侦察 Bot 的对话",
    last_activity_at: minutesAgo(6),
    created_at: daysAgo(2),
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
      bot_id: CHIEF_BOT_ID,
      role: "assistant",
      author: "bot",
      text: "已登记目标并启动 run `r_2f8a1c9e-7b3d-4c55-9e10-aa11bb22cc33`（#12），同时已同步交接侦察任务给 `@recon1`。",
      tool_calls: [{ name: "handoff_to_bot", arguments: '{"to_bot":"recon1","item_id":"item_1"}' }],
      created_at: minutesAgo(42),
    },
    {
      id: 3,
      chat_id: HOME_CHAT_ID,
      bot_id: CHIEF_BOT_ID,
      role: "assistant",
      author: "bot",
      text: "【总管 Bot】阶段汇报：run `r_2f8a1c9e-7b3d-4c55-9e10-aa11bb22cc33` 已记录 2 条已确认战果。我已发起 Item #3 申请创建专门的「漏洞验证 Bot (@vuln_mock)」继续深度验证，请在上方审批卡确认。",
      created_at: minutesAgo(4),
    },
  ],
  [RECON_HOME_CHAT_ID]: [
    {
      id: 4,
      chat_id: RECON_HOME_CHAT_ID,
      bot_id: RECON_BOT_ID,
      role: "assistant",
      author: "bot",
      text: "【侦察 Bot】已接收来自总管 Bot 的测绘任务，发现 `portal.acme-demo.example` 入口需开启公网出站扫描（已提交 Item #2 等待审批）。",
      created_at: minutesAgo(6),
    },
  ],
};

const agentItems = [
  {
    id: "item_1",
    number: 1,
    chat_id: HOME_CHAT_ID,
    bot_id: CHIEF_BOT_ID,
    origin_bot: CHIEF_BOT_ID,
    handoff_count: 1,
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
    chat_id: RECON_HOME_CHAT_ID,
    bot_id: RECON_BOT_ID,
    origin_bot: RECON_BOT_ID,
    handoff_count: 0,
    title: "Approve launch_run for portal.acme-demo.example (public egress)",
    done_means: "Owner approves or rejects launching a new run with public egress enabled.",
    status: "needs_you",
    kind: "decision",
    question: {
      text: "侦察 Bot 请求批准启动公网出站任务，目标 portal.acme-demo.example（超出免审批公网策略）。",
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
    origin: "bot",
    note: "",
    version: 1,
    last_activity_at: minutesAgo(5),
    created_at: minutesAgo(5),
  },
  {
    id: "item_3",
    number: 3,
    chat_id: HOME_CHAT_ID,
    bot_id: CHIEF_BOT_ID,
    origin_bot: CHIEF_BOT_ID,
    handoff_count: 0,
    title: "申请创建专家 Bot：漏洞验证 Bot (@vuln_mock)",
    done_means: "主人批准后创建 @vuln_mock 专家 Bot 并接管漏洞 PoC 验证。",
    status: "needs_you",
    kind: "decision",
    question: {
      text: "总管 Bot 申请创建专家 Bot：\n- 标识：@vuln_mock\n- 名称：漏洞验证 Bot\n- 模板：vuln\n- 配额：最大并发 2 / 单任务上限 5,000,000 tokens\n- 原因：侦察阶段发现高危登录绕过线索，需专门的漏洞验证 Bot 推进 PoC 验证闭环。",
      options: ["批准创建 Bot", "拒绝"],
      recommended: 1,
      action: "create_bot",
    },
    action_payload: {
      name: "vuln_mock",
      title: "漏洞验证 Bot",
      role_template: "vuln",
      max_concurrent_runs: 2,
      daily_token_budget: 8000000,
      launch_token_cap: 5000000,
      public_launch_requires_approval: true,
      autonomy: "bounded",
    },
    links: [],
    origin: "bot",
    note: "",
    version: 1,
    last_activity_at: minutesAgo(4),
    created_at: minutesAgo(4),
  },
];

const itemEvents = {
  item_1: [
    { id: 1, kind: "created", actor: "operator", body: "Goal registered via Home Chat", created_at: minutesAgo(42) },
    { id: 2, kind: "linked_run", actor: "chief", body: `Launched run ${runs[0].id}`, created_at: minutesAgo(41) },
  ],
  item_2: [
    {
      id: 3,
      kind: "needs_you",
      actor: "recon1",
      body: "Requested owner approval for launch_run",
      created_at: minutesAgo(5),
    },
  ],
  item_3: [
    {
      id: 4,
      kind: "needs_you",
      actor: "chief",
      body: "Requested owner approval to create expert bot @vuln_mock",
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

function createMockBot(input, createdBy = "operator") {
  const name = String(input.name || "").trim();
  if (!BOT_NAME_RE.test(name)) {
    throw new Error("bot name must be 1-32 letters/digits/_/- starting with a letter");
  }
  if (bots.some((b) => b.name === name)) {
    throw new Error(`bot @${name} already exists`);
  }
  const tplKey = String(input.role_template || "custom").trim();
  if (tplKey === "chief") {
    throw new Error("cannot create another chief bot");
  }
  const tpl = botTemplates.find((t) => t.role_template === tplKey) || botTemplates[botTemplates.length - 1];
  const id = `bot_${botSeq++}_${name}`;
  const homeChatId = `home_${id}`;
  const title = String(input.title || "").trim() || tpl.title;
  const bot = {
    id,
    name,
    title,
    role_template: tplKey || "custom",
    soul: String(input.soul || "").trim() || tpl.soul,
    model_profile_id: Number(input.model_profile_id || 0),
    is_chief: false,
    enabled: true,
    autonomy: String(input.autonomy || tpl.autonomy || "bounded"),
    max_concurrent_runs:
      input.max_concurrent_runs !== undefined ? Number(input.max_concurrent_runs) : tpl.max_concurrent_runs,
    daily_token_budget:
      input.daily_token_budget !== undefined ? Number(input.daily_token_budget) : tpl.daily_token_budget,
    launch_token_cap: input.launch_token_cap !== undefined ? Number(input.launch_token_cap) : tpl.launch_token_cap,
    public_launch_requires_approval:
      input.public_launch_requires_approval !== undefined
        ? Boolean(input.public_launch_requires_approval)
        : tpl.public_launch_requires_approval,
    state: "idle",
    last_summary: "",
    last_error: "",
    turns_total: 0,
    home_chat_id: homeChatId,
    created_by: createdBy,
    created_at: now(),
    updated_at: now(),
    pending_wakeups: 0,
  };
  bots.push(bot);
  agentMemories[bot.id] = [];
  const hc = {
    id: homeChatId,
    kind: "home",
    bot_id: bot.id,
    title: `${bot.title} 的对话`,
    last_activity_at: now(),
    created_at: now(),
  };
  chats.push(hc);
  chatMessages[homeChatId] = [];
  return bot;
}

function dispatchBotMessage(initialChatId, initialBotId, text) {
  let chat = chats.find((c) => c.id === initialChatId);
  let targetBot =
    (initialBotId ? findBotByRef(initialBotId) : null) ||
    (chat?.bot_id ? findBotByRef(chat.bot_id) : null) ||
    bots.find((b) => b.is_chief) ||
    bots[0];

  // Check @mention routing to another Bot
  const mentionMatches = [...text.matchAll(/(?:^|\s)@([a-zA-Z][a-zA-Z0-9_-]{0,31})/g)];
  for (const mm of mentionMatches) {
    const mentioned = bots.find((b) => b.name.toLowerCase() === mm[1].toLowerCase());
    if (mentioned && mentioned.id !== targetBot.id) {
      targetBot = mentioned;
      const targetHome = chats.find((c) => c.id === mentioned.home_chat_id);
      if (targetHome) chat = targetHome;
      break;
    }
  }

  if (!chat) {
    chat = chats.find((c) => c.id === targetBot.home_chat_id) || chats[0];
  }
  if (chat.closed_at) {
    throw new Error("chat is closed; start a new conversation");
  }

  const chatId = chat.id;
  const routed = chatId !== initialChatId;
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
  publishChatEvent(chatId, { type: "chat_message", turn_id: turnId, bot_id: targetBot.id, message: userMsg });

  const hostMatch = text.match(/([a-zA-Z0-9-]+(?:\.[a-zA-Z0-9-]+)+)/);
  const targetHost = hostMatch ? hostMatch[1] : "staging.acme-demo.example";
  const startDelay = routed ? 350 : 200;

  setTimeout(() => {
    targetBot.state = "thinking";
    publishChatEvent(chatId, { type: "turn_start", turn_id: turnId, bot_id: targetBot.id });
    publishChatEvent(chatId, {
      type: "chat_tool",
      turn_id: turnId,
      bot_id: targetBot.id,
      phase: "call",
      name: "plan_objective",
      arguments: JSON.stringify({ bot: targetBot.name, target: targetHost }),
    });
    setTimeout(() => {
      publishChatEvent(chatId, {
        type: "chat_tool",
        turn_id: turnId,
        bot_id: targetBot.id,
        phase: "result",
        name: "plan_objective",
        is_error: false,
        preview: JSON.stringify({ status: "planned", bot: targetBot.name }),
      });
      const chunks = [
        `【${targetBot.title}】已收到你的目标，`,
        `正在拆解针对 \`${targetHost}\` 的执行步骤，`,
        "马上为你调度沙箱任务并汇报进展。",
      ];
      chunks.forEach((delta, idx) => {
        setTimeout(() => {
          publishChatEvent(chatId, { type: "chat_delta", turn_id: turnId, bot_id: targetBot.id, delta });
        }, idx * 70);
      });
      setTimeout(
        () => {
          const replyMsg = {
            id: chatMsgSeq++,
            chat_id: chatId,
            turn_id: turnId,
            bot_id: targetBot.id,
            role: "assistant",
            author: "bot",
            text: chunks.join(""),
            tool_calls: [
              { name: "plan_objective", arguments: JSON.stringify({ bot: targetBot.name, target: targetHost }) },
            ],
            created_at: now(),
          };
          chatMessages[chatId].push(replyMsg);
          chat.last_activity_at = now();
          targetBot.state = "idle";
          targetBot.turns_total++;
          targetBot.updated_at = now();
          publishChatEvent(chatId, { type: "chat_message", turn_id: turnId, bot_id: targetBot.id, message: replyMsg });
        },
        chunks.length * 70 + 50,
      );
    }, 100);
  }, startDelay);

  // Autonomous progression ~1.5s later: create a run and post a follow-up report (plus optional handoff)
  setTimeout(() => {
    const newRun = createMockRun({ target: targetHost, objective: text }, "bot", "", targetBot.id);
    const reportMsg = {
      id: chatMsgSeq++,
      chat_id: chatId,
      bot_id: targetBot.id,
      role: "assistant",
      author: "bot",
      text: `【${targetBot.title}】自主推进汇报：已创建并排入 run \`${newRun.id}\`（#${newRun.run_seq}，目标 \`${newRun.target}\`）。可在右侧「关联运行」或任务列表中查看实时进度。`,
      created_at: now(),
    };
    chatMessages[chatId].push(reportMsg);
    chat.last_activity_at = now();
    targetBot.turns_total++;
    targetBot.last_summary = `Launched run #${newRun.run_seq} for ${newRun.target}`;
    targetBot.updated_at = now();
    publishChatEvent(chatId, { type: "chat_message", bot_id: targetBot.id, message: reportMsg });

    if (text.includes("交接") || /handoff/i.test(text)) {
      const peer = bots.find((b) => b.id !== targetBot.id) || bots[0];
      if (peer && peer.id !== targetBot.id) {
        const mail = {
          id: mailSeq++,
          from_bot: targetBot.id,
          to_bot: peer.id,
          kind: "handoff",
          item_id: "item_1",
          body: `${targetBot.title} 将目标 ${targetHost}（run ${newRun.id}）交接给 ${peer.title} 继续推进。`,
          refs: [`run:${newRun.id}`],
          hops: 1,
          requires_action: true,
          status: "pending",
          created_at: now(),
        };
        botMails.unshift(mail);
        publishChatEvent(chatId, {
          type: "bot_handoff",
          from_bot: targetBot.id,
          from_title: targetBot.title,
          to_bot: peer.id,
          to_title: peer.title,
          item_id: "item_1",
        });
      }
    }
  }, 1500);

  return { turn_id: turnId, chat_id: chatId, status: "accepted" };
}

function findItemByRef(ref) {
  const n = Number(ref);
  return agentItems.find((it) => it.id === ref || (Number.isFinite(n) && it.number === n));
}

function createMockRun(input, origin = "operator", itemId = "", botId = "") {
  const r = {
    id: `r_${Math.random().toString(16).slice(2)}-${Date.now().toString(16)}`,
    run_seq: nextRunSeq++,
    target: input.target,
    objective: input.objective || "",
    origin,
    ...(botId ? { bot_id: botId } : {}),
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
      queue: schedulerInfo(),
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
  if (p === "/runs/stats" && method === "GET") {
    const byStatus = {};
    for (const r of runs) byStatus[r.status] = (byStatus[r.status] || 0) + 1;
    return json(res, 200, {
      total: runs.length,
      by_status: byStatus,
      tokens_used: runs.reduce((s, r) => s + (r.tokens_used || 0), 0),
      verified_loot: 37,
    });
  }
  if (p === "/runs" && method === "GET") return json(res, 200, { items: runs });
  if (p === "/runs" && method === "POST") {
    const b = await readBody(req);
    if (!b.target) return json(res, 400, { error: "target is required" });
    const strictDispatch = Boolean(settings.agents.strict_supervisor_dispatch);
    if (strictDispatch) {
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
          user_deny_rules: userDenyRulesByRun[id] || [],
          verified: loot.filter((l) => l.verdict === "verified"),
          excluded: loot.filter((l) => l.verdict !== "verified"),
        });
      }
      if (sub === "depth" && method === "GET") {
        const isFirst = id === runs[0].id;
        return json(res, 200, {
          run_id: id,
          status: run.status,
          phase: run.status === "running" ? "exploit" : run.status === "queued" ? "queued" : "done",
          expansion_cycle: run.expansion_cycle || 0,
          current_hypothesis_id: isFirst ? "hyp-1" : undefined,
          current_hypothesis_title:
            run.current_hypothesis || (isFirst ? "Admin debug parameter auth bypass on /admin/login" : undefined),
          current_hypothesis:
            run.current_hypothesis || (isFirst ? "Admin debug parameter auth bypass on /admin/login" : undefined),
          is_cve_focused: Boolean(run.is_cve_focused),
          queue_blocked_reason: run.queue_blocked_reason || "",
          max_rounds: run.max_rounds,
          max_duration_sec: run.max_duration_sec,
          rounds: run.rounds,
          tokens_used: run.tokens_used,
          restarts: run.restarts,
          stagnation: {
            last_progress_at: run.last_progress_at || minutesAgo(12),
            last_nudge_at: isFirst ? minutesAgo(8) : "",
            progress_signals: isFirst ? 7 : 3,
            idle_minutes: isFirst ? 36 : 4,
            consec_timeouts: isFirst ? 3 : 0,
            consec_backend_errors: isFirst ? 1 : 0,
            ...(run.stop_reason === "stagnation" || run.stop_reason === "sandbox_stalled"
              ? { exit_reason: run.stop_reason }
              : {}),
          },
          counts: {
            hypotheses_total: run.hyp_total || 3,
            hypotheses_open: run.hyp_open || 1,
            hypotheses_active: run.hyp_active || (run.status === "running" ? 1 : 0),
            hypotheses_verified: run.hyp_verified || run.verified_count || 0,
            hypotheses_refuted: run.hyp_refuted || 1,
            hypotheses_exhausted: 0,
            verified_loot: run.verified_count || 0,
            dead_ends: 2,
            forks_running: run.status === "running" ? 1 : 0,
            forks_done: 2,
            cve_hypotheses: run.is_cve_focused ? 2 : 0,
          },
          hypotheses: [
            {
              id: "hyp-1",
              title: "Admin debug parameter auth bypass on /admin/login",
              target: run.target,
              kind: "unauth",
              location: "/admin/?debug=1",
              priority_score: 94,
              status: "verified",
              attempts: 2,
              best_signal: "HTTP 200 with operator-console DOM without session cookie",
              verified_keys: ["k1"],
              evidence: "GET /admin/?debug=1 -> 200 OK",
              created_at: minutesAgo(50),
              updated_at: minutesAgo(12),
            },
            {
              id: "hyp-2",
              title: "CVE-2025-12345 SSRF via webhook preview endpoint",
              target: run.target,
              kind: "cve",
              location: "/api/v2/webhooks/preview",
              priority_score: 86,
              status: run.status === "running" ? "active" : "open",
              attempts: 4,
              best_signal: "DNS callback observed for external domain",
              last_error: "Metadata IP blocked by compliance egress rule",
              created_at: minutesAgo(42),
              updated_at: minutesAgo(6),
            },
            {
              id: "hyp-3",
              title: "GraphQL introspection token leak",
              target: run.target,
              kind: "info",
              location: "/graphql",
              priority_score: 48,
              status: "refuted",
              attempts: 2,
              last_error: "404 Not Found on /graphql and /api/graphql",
              created_at: minutesAgo(40),
              updated_at: minutesAgo(30),
            },
          ],
          dead_ends: [
            "GraphQL endpoint disabled (HTTP 404 across /graphql, /v1/graphql)",
            "Legacy XML-RPC endpoint not exposed on edge proxy",
          ],
          forks: [
            {
              id: 1,
              question: "Enumerate JS chunks for hidden /api/v2 routes",
              status: "done",
              summary: "Found /api/v2/webhooks/preview and /api/v2/auth/login.",
              started_at: minutesAgo(45),
              ended_at: minutesAgo(38),
            },
            {
              id: 2,
              question: "Check backup archives under /static/ and /.env",
              status: run.status === "running" ? "running" : "done",
              summary: "Discovered /.env exposure.",
              started_at: minutesAgo(15),
            },
          ],
          updated_at: now(),
        });
      }
      if (sub === "files" && method === "GET") {
        return json(res, 200, {
          items: [
            {
              path: "report.md",
              name: "report.md",
              size: 1024,
              mtime: minutesAgo(10),
              tier: "L1",
              kind: "report",
              is_text: true,
            },
            {
              path: "notes/recon.txt",
              name: "recon.txt",
              size: 320,
              mtime: minutesAgo(20),
              tier: "L2",
              kind: "note",
              is_text: true,
            },
          ],
          work_dir_bytes: 1344,
          archive_bytes: 1024,
        });
      }
      if (sub === "files/content" && method === "GET") {
        const fpath = q.get("path") || "report.md";
        return json(res, 200, {
          path: fpath,
          content: `# Mock file: ${fpath}\n\nCaptured during run ${id}.\n`,
          truncated: false,
          size: 64,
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
      if ((sub === "steer" || sub === "messages") && method === "POST") {
        if (run.status !== "queued" && run.status !== "running") {
          return json(res, 400, { error: `run is not active (status=${run.status})` });
        }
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
        if (run.max_duration_sec <= 0) {
          return json(res, 400, { error: "run has no duration cap (unlimited); extend is not needed" });
        }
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
        const incoming = Array.isArray(b.rules) ? b.rules : [];
        const normalized = [];
        for (const r of incoming) {
          const k = String(r.kind || "").trim();
          if (k === "url_prefix") return json(res, 400, { error: "url_prefix deny rule is not supported" });
          const canon = k === "domain" ? "domain_suffix" : k === "ip" ? "exact_ip" : k;
          if (!["domain_suffix", "exact_domain", "fuzzy_domain", "cidr", "exact_ip", "fuzzy_ip"].includes(canon)) {
            return json(res, 400, { error: `unsupported deny rule kind: ${k}` });
          }
          if (String(r.pattern || "").trim()) normalized.push({ kind: canon, pattern: String(r.pattern).trim() });
        }
        userDenyRulesByRun[id] = normalized;
        run.deny_rules = [...normalized, ...COMPLIANCE_DENY_RULES];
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

  // --- credentials ---
  if (!globalThis.__mockCredentials) {
    const CRED_GROUP_OF = {
      live_callable: "available",
      live: "available",
      region_blocked: "pending",
      rate_limited: "pending",
      quota_limited: "pending",
      permission_403: "pending",
      unverified: "pending",
      network_error: "pending",
      proxy_blocked: "pending",
      server_error: "pending",
      revoked: "dead",
      oauth_revoked: "dead",
      billing_depleted: "dead",
      malformed_secret: "dead",
      incomplete_pair: "dead",
      unsupported_verifier: "dead",
    };
    globalThis.__mockCredSeq = 100;
    globalThis.__mockCredGroupOf = CRED_GROUP_OF;
    globalThis.__mockCredentials = [
      {
        id: 1,
        provider: "openai",
        kind: "api_key",
        category: "llm_key",
        secret: "sk-mock-openai-live-000111222333444555666777",
        status: "live",
        status_class: "live_callable",
        http_status: 200,
        model_callable: true,
        source_kind: "run_file",
        source_path: "/tmp/.env",
        source_url: "https://api.acme-demo.example/.env",
        run_id: runs[0].id,
        status_detail: "GET /v1/models -> 200 OK (gpt-5.2 callable)",
        last_checked_at: minutesAgo(8),
        created_at: minutesAgo(35),
        updated_at: minutesAgo(8),
      },
      {
        id: 2,
        provider: "anthropic",
        kind: "api_key",
        category: "llm_key",
        secret: "sk-ant-api03-mock-live-aaaabbbbccccddddeeee",
        status: "live",
        status_class: "live_callable",
        http_status: 200,
        model_callable: true,
        source_kind: "claim",
        source_url: "https://app.acme-demo.example/config.js",
        run_id: runs[0].id,
        status_detail: "POST /v1/messages -> 200 OK",
        last_checked_at: minutesAgo(12),
        created_at: minutesAgo(40),
        updated_at: minutesAgo(12),
      },
      {
        id: 3,
        provider: "github",
        kind: "pat",
        category: "dev_platform",
        secret: "ghp_mockTokenAlphaBravoCharlieDelta0123456789",
        identity_hint: "ci-bot@acme-demo.example",
        status: "live",
        status_class: "live",
        http_status: 200,
        source_kind: "run_file",
        source_path: ".git-credentials",
        run_id: runs[1].id,
        status_detail: "GET /user -> 200 OK (scopes: repo, read:org)",
        last_checked_at: hoursAgo(2),
        created_at: hoursAgo(4),
        updated_at: hoursAgo(2),
      },
      {
        id: 4,
        provider: "stripe",
        kind: "secret_key",
        category: "app_saas",
        secret: "sk_live_mock_stripe_51AbCdEfGhIjKlMnOpQrStUv",
        status: "live",
        status_class: "live",
        http_status: 200,
        source_kind: "run_output",
        source_url: "https://api.acme-demo.example/debug/vars",
        run_id: runs[0].id,
        status_detail: "GET /v1/balance -> 200 OK",
        last_checked_at: minutesAgo(20),
        created_at: minutesAgo(45),
        updated_at: minutesAgo(20),
      },
      {
        id: 5,
        provider: "google_oauth",
        kind: "service_account",
        category: "oauth_identity",
        secret:
          '{"type":"service_account","project_id":"acme-mock-demo","client_email":"svc@acme-mock-demo.iam.gserviceaccount.com","private_key":"-----BEGIN MOCK KEY-----\\nMOCKDATA\\n-----END MOCK KEY-----"}',
        identity_hint: "svc@acme-mock-demo.iam.gserviceaccount.com",
        status: "live",
        status_class: "live",
        http_status: 200,
        source_kind: "run_file",
        source_path: "gcp-sa.json",
        run_id: runs[1].id,
        status_detail: "OAuth2 token exchange succeeded",
        last_checked_at: hoursAgo(1),
        created_at: hoursAgo(3),
        updated_at: hoursAgo(1),
      },
      {
        id: 6,
        provider: "openai",
        kind: "api_key",
        category: "llm_key",
        secret: "sk-mock-openai-rate-999888777666555444333222",
        status: "unverified",
        status_class: "rate_limited",
        http_status: 429,
        source_kind: "run_output",
        run_id: runs[0].id,
        status_detail: "HTTP 429 rate limit exceeded",
        last_checked_at: minutesAgo(15),
        created_at: minutesAgo(50),
        updated_at: minutesAgo(15),
      },
      {
        id: 7,
        provider: "anthropic",
        kind: "api_key",
        category: "llm_key",
        secret: "sk-ant-api03-mock-403-ffffeeeeddddccccbbbb",
        status: "error",
        status_class: "permission_403",
        http_status: 403,
        source_kind: "run_file",
        run_id: runs[1].id,
        status_detail: "HTTP 403 organization access denied",
        last_checked_at: hoursAgo(2),
        created_at: hoursAgo(5),
        updated_at: hoursAgo(2),
      },
      {
        id: 8,
        provider: "google_oauth",
        kind: "oauth_token",
        category: "oauth_identity",
        secret: "ya29.mock-google-oauth-access-token-1234567890",
        identity_hint: "ops@acme-demo.example",
        status: "unverified",
        status_class: "unverified",
        http_status: 0,
        source_kind: "run_output",
        run_id: runs[0].id,
        status_detail: "Queued for verification",
        created_at: minutesAgo(18),
        updated_at: minutesAgo(18),
      },
      {
        id: 9,
        provider: "github",
        kind: "pat",
        category: "dev_platform",
        secret: "ghp_mockRevokedToken0987654321ZyXwVuTsRqPoNm",
        status: "invalid",
        status_class: "revoked",
        http_status: 401,
        source_kind: "run_file",
        run_id: runs[1].id,
        status_detail: "HTTP 401 Bad credentials",
        last_checked_at: hoursAgo(3),
        created_at: daysAgo(1),
        updated_at: hoursAgo(3),
      },
      {
        id: 10,
        provider: "openai",
        kind: "api_key",
        category: "llm_key",
        secret: "sk-mock-openai-dead-000011112222333344445555",
        status: "invalid",
        status_class: "billing_depleted",
        http_status: 429,
        source_kind: "manual",
        status_detail: "insufficient_quota",
        last_checked_at: daysAgo(1),
        created_at: daysAgo(2),
        updated_at: daysAgo(1),
      },
      {
        id: 11,
        provider: "stripe",
        kind: "secret_key",
        category: "app_saas",
        secret: "sk_live_mock_stripe_revoked_0099887766554433",
        status: "invalid",
        status_class: "revoked",
        http_status: 401,
        source_kind: "run_output",
        run_id: runs[1].id,
        status_detail: "HTTP 401 Expired API Key provided",
        last_checked_at: hoursAgo(4),
        created_at: daysAgo(1),
        updated_at: hoursAgo(4),
      },
      {
        id: 12,
        provider: "aws",
        kind: "iam_key",
        category: "cloud_iam",
        secret: "AKIAMOCKDEMO12345678:mockSecretAccessKeyAbCdEfGhIjKlMnOpQrStUv",
        identity_hint: "arn:aws:iam::123456789012:user/mock-ci",
        status: "error",
        status_class: "network_error",
        http_status: 500,
        source_kind: "run_file",
        run_id: runs[0].id,
        status_detail: "STS probe timeout",
        last_checked_at: minutesAgo(25),
        created_at: hoursAgo(2),
        updated_at: minutesAgo(25),
      },
    ];
  }
  const mockCreds = globalThis.__mockCredentials;
  const credGroupOf = (c) =>
    globalThis.__mockCredGroupOf[c.status_class] ||
    (c.status === "live" ? "available" : c.status === "invalid" ? "dead" : "pending");

  if (p === "/credentials" && method === "GET") {
    const fGroup = q.get("group") || "";
    const fStatus = q.get("status") || "";
    const fClass = q.get("status_class") || "";
    const fCat = q.get("category") || "";
    const fProv = q.get("provider") || "";
    const fHttp = Number(q.get("http_status") || 0);
    const fQ = (q.get("q") || "").toLowerCase();

    const counts = {};
    const class_counts = {};
    const group_counts = { available: 0, pending: 0, dead: 0 };
    const provider_counts = {};
    const category_counts = {};

    for (const c of mockCreds) {
      counts[c.status] = (counts[c.status] || 0) + 1;
      if (c.status_class) class_counts[c.status_class] = (class_counts[c.status_class] || 0) + 1;
      const g = credGroupOf(c);
      group_counts[g] = (group_counts[g] || 0) + 1;
      if (c.provider) provider_counts[c.provider] = (provider_counts[c.provider] || 0) + 1;
      if (!fProv || c.provider === fProv) {
        const cat = c.category || "other";
        category_counts[cat] = (category_counts[cat] || 0) + 1;
      }
    }

    const filtered = mockCreds.filter((c) => {
      if (fGroup && credGroupOf(c) !== fGroup) return false;
      if (fStatus && c.status !== fStatus) return false;
      if (fClass && c.status_class !== fClass) return false;
      if (fCat && (c.category || "other") !== fCat) return false;
      if (fProv && c.provider !== fProv) return false;
      if (fHttp > 0 && Number(c.http_status || 0) !== fHttp) return false;
      if (fQ && !JSON.stringify(c).toLowerCase().includes(fQ)) return false;
      return true;
    });

    const limit = Math.min(200, Math.max(1, Number(q.get("limit") || 50)));
    const offset = Math.max(0, Number(q.get("offset") || 0));
    return json(res, 200, {
      items: filtered.slice(offset, offset + limit),
      total: filtered.length,
      counts,
      class_counts,
      group_counts,
      category_counts,
      provider_counts,
      limit,
      offset,
    });
  }
  if (p === "/credentials" && method === "POST") {
    const b = await readBody(req);
    const secret = String(b.secret || "").trim();
    if (!secret) return json(res, 400, { error: "secret is required" });
    const item = {
      id: globalThis.__mockCredSeq++,
      secret,
      provider: String(b.provider || "custom").trim() || "custom",
      kind: String(b.kind || "api_key"),
      category: "llm_key",
      base_url: b.base_url || "",
      source_url: b.source_url || "",
      source_kind: "manual",
      status: "unverified",
      status_class: "unverified",
      http_status: 0,
      created_at: now(),
      updated_at: now(),
    };
    mockCreds.unshift(item);
    return json(res, 201, { item });
  }
  {
    const m = p.match(/^\/credentials\/(\d+)(?:\/(probe))?$/);
    if (m) {
      const id = Number(m[1]);
      const idx = mockCreds.findIndex((c) => c.id === id);
      if (idx < 0) return json(res, 404, { error: "credential not found" });
      if (m[2] === "probe" && method === "POST") {
        const c = mockCreds[idx];
        c.status = "live";
        c.status_class = c.category === "llm_key" ? "live_callable" : "live";
        c.http_status = 200;
        c.status_detail = "Mock probe HTTP 200 OK";
        c.last_checked_at = now();
        c.updated_at = now();
        return json(res, 200, { item: c });
      }
      if (!m[2] && method === "DELETE") {
        mockCreds.splice(idx, 1);
        return json(res, 200, { ok: true });
      }
    }
  }

  // --- assets ---
  if (!globalThis.__mockAssets) {
    globalThis.__mockAssetSeq = 500;
    const catDefs = [
      { cat: "data_storage", score: 88, type: "service", svc: "redis", port: 6379, title: "Redis Cache" },
      { cat: "admin_panel", score: 78, type: "endpoint", svc: "https", port: 443, title: "Admin Login Portal" },
      { cat: "api_endpoint", score: 65, type: "endpoint", svc: "https", port: 443, title: "REST API v2" },
      {
        cat: "nonstandard_service",
        score: 60,
        type: "service",
        svc: "http-alt",
        port: 8443,
        title: "Internal Metrics",
      },
      { cat: "subdomain", score: 40, type: "subdomain", svc: "https", port: 443, title: "Staging Web" },
      { cat: "infrastructure", score: 30, type: "root_domain", svc: "dns", port: 0, title: "Primary Domain" },
    ];
    const items = [];
    for (let i = 0; i < 64; i++) {
      const def = catDefs[i % catDefs.length];
      const isIp = i % 9 === 0;
      const isApp = i % 11 === 0;
      const aType = isApp ? "app" : isIp ? "ip" : def.type;
      const sub = i === 0 ? "acme-demo.example" : `svc-${i}.acme-demo.example`;
      const ip = `203.0.113.${10 + (i % 200)}`;
      items.push({
        id: i + 1,
        type: aType,
        domain: isIp ? "" : sub,
        root_domain: "acme-demo.example",
        ip,
        port: def.port || (isIp ? 8080 : 0),
        url:
          aType === "endpoint"
            ? `https://${sub}/api/v1/item-${i}`
            : aType === "service"
              ? `https://${sub}:${def.port}`
              : "",
        service_name: def.svc,
        app_name: isApp ? `AcmeApp-${i}` : "",
        status_code: aType === "endpoint" || aType === "subdomain" ? (i % 5 === 0 ? 403 : 200) : 0,
        page_title: `${def.title} #${i + 1}`,
        technologies: i % 2 === 0 ? ["Nginx", "Go", "PostgreSQL"] : ["Envoy", "Next.js"],
        triage_category: def.cat,
        triage_score: Math.min(95, def.score + (i % 7)),
        triage_reason: `Matched ${def.cat} heuristic rule`,
        triage_status: i % 4 === 0 ? "reviewed" : i % 4 === 1 ? "in_progress" : "new",
        notes: i < 3 ? "High-priority staging surface." : "",
        tags: [def.cat],
        run_id: runs[i % 2].id,
        source: "run_agent",
        last_seen: minutesAgo(5 + i * 25),
      });
    }
    globalThis.__mockAssets = items;
  }
  const mockAssets = globalThis.__mockAssets;

  if (p === "/assets" && method === "GET") {
    const fType = q.get("type") || "";
    const fQ = (q.get("q") || "").toLowerCase();
    const fCat = q.get("triage_category") || "";
    const fRoot = (q.get("root_domain") || "").toLowerCase();
    const fMinScore = Number(q.get("min_score") || 0);
    const fStatus = (q.get("triage_status") || "").toLowerCase();

    const type_counts = {};
    for (const a of mockAssets) type_counts[a.type] = (type_counts[a.type] || 0) + 1;

    const filtered = mockAssets.filter((a) => {
      if (fType && a.type !== fType) return false;
      if (fCat && a.triage_category !== fCat) return false;
      if (fRoot && (a.root_domain || "").toLowerCase() !== fRoot) return false;
      if (fMinScore > 0 && a.triage_score < fMinScore) return false;
      if (fStatus && !(a.triage_status || "").toLowerCase().includes(fStatus)) return false;
      if (fQ && !JSON.stringify(a).toLowerCase().includes(fQ)) return false;
      return true;
    });

    if (q.get("format") === "csv") {
      const header = "id,type,domain,ip,port,url,triage_category,triage_score,triage_status,last_seen";
      const rowsCsv = filtered.map((a) =>
        [
          a.id,
          a.type,
          a.domain || "",
          a.ip || "",
          a.port || "",
          a.url || "",
          a.triage_category || "",
          a.triage_score,
          a.triage_status || "",
          a.last_seen,
        ].join(","),
      );
      res.writeHead(200, {
        "Content-Type": "text/csv; charset=utf-8",
        "Content-Disposition": 'attachment; filename="assets.csv"',
      });
      return res.end([header, ...rowsCsv].join("\n"));
    }

    const limit = Math.min(500, Math.max(1, Number(q.get("limit") || 50)));
    const offset = Math.max(0, Number(q.get("offset") || 0));
    return json(res, 200, {
      items: filtered.slice(offset, offset + limit),
      total: filtered.length,
      type_counts,
    });
  }
  if (p === "/assets" && method === "POST") {
    const b = await readBody(req);
    const list = Array.isArray(b.assets) ? b.assets : [];
    const created = list.map((raw) => {
      const item = {
        id: globalThis.__mockAssetSeq++,
        type: raw.type || "root_domain",
        domain: raw.domain || "",
        root_domain: raw.root_domain || raw.domain || "",
        ip: raw.ip || "",
        port: Number(raw.port || 0),
        url: raw.url || "",
        triage_category: raw.type === "endpoint" ? "api_endpoint" : raw.port ? "nonstandard_service" : "infrastructure",
        triage_score: raw.type === "endpoint" ? 65 : 40,
        triage_status: "new",
        source: "manual",
        last_seen: now(),
      };
      mockAssets.unshift(item);
      return item;
    });
    return json(res, 201, { items: created, count: created.length });
  }
  {
    const m = p.match(/^\/assets\/(\d+)$/);
    if (m) {
      const id = Number(m[1]);
      const idx = mockAssets.findIndex((a) => a.id === id);
      if (idx < 0) return json(res, 404, { error: "asset not found" });
      if (method === "PATCH") {
        const b = await readBody(req);
        if (b.notes !== undefined) mockAssets[idx].notes = String(b.notes);
        if (b.triage_status !== undefined) mockAssets[idx].triage_status = String(b.triage_status);
        if (Array.isArray(b.tags)) mockAssets[idx].tags = b.tags;
        return json(res, 200, mockAssets[idx]);
      }
      if (method === "DELETE") {
        mockAssets.splice(idx, 1);
        return json(res, 200, { ok: true });
      }
    }
  }

  // --- traffic ---
  if (!globalThis.__mockTraffic) {
    const longJson = JSON.stringify(
      {
        ok: true,
        note: "Full untruncated response payload fetched via GET /api/traffic/{id}",
        items: Array.from({ length: 120 }, (_, i) => ({
          id: i + 1,
          endpoint: `/api/v2/resource/${i + 1}`,
          status: i % 3 === 0 ? "public" : "protected",
          sample_padding: "abcdef0123456789".repeat(3),
        })),
      },
      null,
      2,
    );
    globalThis.__mockTraffic = [
      {
        id: 1,
        run_id: runs[0].id,
        ts: minutesAgo(10),
        method: "GET",
        url: "https://app.acme-demo.example/admin/?debug=1",
        host: "app.acme-demo.example",
        status_code: 200,
        req_headers: "GET /admin/?debug=1 HTTP/1.1\nHost: app.acme-demo.example\nUser-Agent: safeguard-http/1.0",
        req_body: "",
        resp_headers: "HTTP/1.1 200 OK\nContent-Type: application/json",
        resp_body: longJson,
        content_type: "application/json",
        bytes_out: 142,
        bytes_in: longJson.length,
        duration_ms: 84,
        source: "orch-platform",
      },
      {
        id: 2,
        run_id: runs[0].id,
        ts: minutesAgo(14),
        method: "POST",
        url: "https://api.acme-demo.example/v2/auth/login",
        host: "api.acme-demo.example",
        status_code: 401,
        req_headers: "POST /v2/auth/login HTTP/1.1\nHost: api.acme-demo.example\nContent-Type: application/json",
        req_body: '{"username":"admin","password":"wrong"}',
        resp_headers: "HTTP/1.1 401 Unauthorized\nContent-Type: application/json",
        resp_body: '{"error":"invalid_credentials"}',
        content_type: "application/json",
        bytes_out: 210,
        bytes_in: 31,
        duration_ms: 62,
        source: "orch-platform",
      },
      {
        id: 3,
        run_id: runs[0].id,
        ts: minutesAgo(16),
        method: "GET",
        url: "https://api.acme-demo.example/.env",
        host: "api.acme-demo.example",
        status_code: 200,
        req_headers: "GET /.env HTTP/1.1\nHost: api.acme-demo.example",
        req_body: "",
        resp_headers: "HTTP/1.1 200 OK\nContent-Type: text/plain",
        resp_body:
          "DATABASE_URL=postgres://demo:demo@db.internal:5432/app\nAPI_TOKEN=sk-mock-acme-env-token-11223344556677889900\n",
        content_type: "text/plain",
        bytes_out: 98,
        bytes_in: 108,
        duration_ms: 41,
        source: "orch-platform",
      },
      {
        id: 4,
        run_id: runs[0].id,
        ts: minutesAgo(22),
        method: "PUT",
        url: "https://api.acme-demo.example/v2/users/1",
        host: "api.acme-demo.example",
        status_code: 403,
        req_headers: "PUT /v2/users/1 HTTP/1.1\nHost: api.acme-demo.example",
        req_body: '{"role":"admin"}',
        resp_headers: "HTTP/1.1 403 Forbidden\nContent-Type: application/json",
        resp_body: '{"error":"forbidden"}',
        content_type: "application/json",
        bytes_out: 164,
        bytes_in: 21,
        duration_ms: 53,
        source: "orch-platform",
      },
      {
        id: 5,
        run_id: runs[1].id,
        ts: hoursAgo(4),
        method: "GET",
        url: "https://git.acme-demo.example/repos/backup.git",
        host: "git.acme-demo.example",
        status_code: 200,
        req_headers: "GET /repos/backup.git HTTP/1.1\nHost: git.acme-demo.example",
        req_body: "",
        resp_headers: "HTTP/1.1 200 OK\nContent-Type: application/octet-stream",
        resp_body: longJson,
        content_type: "application/octet-stream",
        bytes_out: 112,
        bytes_in: longJson.length,
        duration_ms: 195,
        source: "orch-platform",
      },
      {
        id: 6,
        run_id: runs[1].id,
        ts: hoursAgo(4),
        method: "DELETE",
        url: "https://git.acme-demo.example/api/v1/hooks/9",
        host: "git.acme-demo.example",
        status_code: 500,
        req_headers: "DELETE /api/v1/hooks/9 HTTP/1.1\nHost: git.acme-demo.example",
        req_body: "",
        resp_headers: "HTTP/1.1 500 Internal Server Error\nContent-Type: text/plain",
        resp_body: "stacktrace: nil pointer dereference in hook handler",
        content_type: "text/plain",
        bytes_out: 104,
        bytes_in: 51,
        duration_ms: 312,
        source: "orch-platform",
      },
      {
        id: 7,
        run_id: runs[1].id,
        ts: hoursAgo(5),
        method: "PATCH",
        url: "https://git.acme-demo.example/api/v1/settings",
        host: "git.acme-demo.example",
        status_code: 302,
        req_headers: "PATCH /api/v1/settings HTTP/1.1\nHost: git.acme-demo.example",
        req_body: '{"public":true}',
        resp_headers: "HTTP/1.1 302 Found\nLocation: /login",
        resp_body: "",
        content_type: "text/html",
        bytes_out: 138,
        bytes_in: 0,
        duration_ms: 29,
        source: "orch-platform",
      },
    ];
  }
  const mockTraffic = globalThis.__mockTraffic;

  if (p === "/traffic" && method === "GET") {
    const fQ = (q.get("q") || "").toLowerCase();
    const fHost = (q.get("host") || "").toLowerCase();
    const fMethod = (q.get("method") || "").toUpperCase();
    const fRun = q.get("run_id") || "";
    const fStatus = Number(q.get("status") || 0);
    const limit = Math.min(200, Math.max(1, Number(q.get("limit") || 100)));

    const filtered = mockTraffic
      .filter((r) => {
        if (fHost && !r.host.toLowerCase().includes(fHost)) return false;
        if (fMethod && r.method.toUpperCase() !== fMethod) return false;
        if (fRun && !String(r.run_id || "").includes(fRun)) return false;
        if (fStatus > 0 && r.status_code !== fStatus) return false;
        if (fQ && !`${r.url} ${r.req_body} ${r.resp_body}`.toLowerCase().includes(fQ)) return false;
        return true;
      })
      .slice(0, limit)
      .map((r) => {
        const truncated = (r.resp_body || "").length > 4096;
        return {
          ...r,
          resp_body: truncated ? r.resp_body.slice(0, 4096) : r.resp_body,
          resp_body_truncated: truncated,
        };
      });
    return json(res, 200, { items: filtered });
  }
  {
    const m = p.match(/^\/traffic\/(\d+)$/);
    if (m && method === "GET") {
      const rec = mockTraffic.find((r) => r.id === Number(m[1]));
      if (!rec) return json(res, 404, { error: "traffic record not found" });
      return json(res, 200, { ...rec, resp_body_truncated: false });
    }
  }

  // --- loot ---
  if (p === "/findings/policy" && method === "GET") {
    return json(res, 200, {
      policy: {
        preset: "cvss",
        levels: [
          { key: "critical", label: "严重", criteria: "RCE 或核心库泄露", cvss_min: 9, cvss_max: 10 },
          { key: "high", label: "高危", criteria: "SQL 注入、未授权访问", cvss_min: 7, cvss_max: 8.9 },
          { key: "medium", label: "中危", criteria: "反射 XSS、CSRF", cvss_min: 4, cvss_max: 6.9 },
          { key: "low", label: "低危", criteria: "轻微信息泄露", cvss_min: 0.1, cvss_max: 3.9 },
          { key: "info", label: "提示", criteria: "仅情报参考", cvss_min: 0, cvss_max: 0 },
        ],
        categories: [
          {
            key: "rce",
            label: "远程代码执行",
            group: "代码执行",
            vuln_classes: ["rce"],
            default_severity: "critical",
            enabled: true,
          },
          {
            key: "sqli",
            label: "SQL 注入",
            group: "注入攻击",
            vuln_classes: ["sqli"],
            default_severity: "high",
            enabled: true,
          },
          {
            key: "unauth",
            label: "未授权访问",
            group: "身份与访问控制",
            vuln_classes: ["unauth"],
            default_severity: "high",
            enabled: true,
          },
          {
            key: "other",
            label: "其他漏洞",
            group: "其他",
            vuln_classes: [],
            default_severity: "medium",
            enabled: true,
          },
        ],
      },
      presets: {},
    });
  }
  // --- skills ---
  if (!globalThis.__mockSkills) {
    globalThis.__mockSkills = [
      {
        name: "api-recon",
        description: "Discover API surface from JS bundles and traffic",
        group: "侦察测绘",
        enabled: true,
        origin: "builtin",
        files: {
          "SKILL.md":
            "---\nname: api-recon\ndescription: Discover API surface from JS bundles and traffic\n---\n\n# API Recon\n\n1. Harvest JS bundles and source maps.\n2. Extract hidden `/api/` routes and parameters.\n3. Feed candidates into the hypothesis board.\n",
          "scripts/spider.py": "#!/usr/bin/env python3\nprint('mock api spider')\n",
          "references/notes.md": "# Notes\n\nCheck webpack chunks and OpenAPI specs first.\n",
        },
      },
      {
        name: "codeaudit",
        description: "White-box source code audit playbook",
        group: "代码审计",
        enabled: true,
        origin: "builtin",
        files: {
          "SKILL.md":
            "---\nname: codeaudit\ndescription: White-box source code audit playbook\n---\n\n# Code Audit\n\nFocus on auth middleware, SSRF sinks, and deserialization paths.\n",
        },
      },
      {
        name: "deep-penetration",
        description: "Post-foothold deep exploitation",
        group: "后渗透与利用",
        enabled: false,
        origin: "builtin",
        files: {
          "SKILL.md":
            "---\nname: deep-penetration\ndescription: Post-foothold deep exploitation\n---\n\n# Deep Penetration\n\nValidate lateral movement paths while respecting compliance deny rules.\n",
        },
      },
    ];
  }
  const mockSkills = globalThis.__mockSkills;
  const skillSummaryView = (s) => {
    const entries = Object.entries(s.files || {});
    const size = entries.reduce((acc, [, v]) => acc + String(v || "").length, 0);
    return {
      name: s.name,
      description: s.description,
      group: s.group || "自定义",
      enabled: s.enabled !== false,
      origin: s.origin || "custom",
      size_bytes: size,
      file_count: entries.length,
    };
  };

  if (p === "/skills" && method === "GET") {
    return json(res, 200, { items: mockSkills.map(skillSummaryView) });
  }
  if (p === "/skills" && method === "POST") {
    const b = await readBody(req);
    const name = String(b.name || "").trim();
    if (!name) return json(res, 400, { error: "name is required" });
    if (mockSkills.some((s) => s.name === name)) return json(res, 400, { error: `skill ${name} already exists` });
    const desc = String(b.description || "").trim();
    const body = String(b.instructions || "").trim() || `# ${name}\n\n${desc}\n`;
    mockSkills.push({
      name,
      description: desc,
      group: "自定义",
      enabled: true,
      origin: "custom",
      files: { "SKILL.md": `---\nname: ${name}\ndescription: ${desc}\n---\n\n${body}\n` },
    });
    return json(res, 201, { ok: true, name });
  }
  if (p === "/skills/upload" && method === "POST") {
    await readBody(req);
    const name = `uploaded-skill-${mockSkills.length + 1}`;
    mockSkills.push({
      name,
      description: "Uploaded ZIP skill",
      group: "自定义",
      enabled: true,
      origin: "custom",
      files: { "SKILL.md": `---\nname: ${name}\ndescription: Uploaded ZIP skill\n---\n\n# ${name}\n` },
    });
    return json(res, 200, { ok: true, name });
  }
  {
    const m = p.match(/^\/skills\/([^/]+)(?:\/(meta|files|file|dirs))?$/);
    if (m) {
      const name = decodeURIComponent(m[1]);
      const sub = m[2] || "";
      const idx = mockSkills.findIndex((s) => s.name === name);
      if (idx < 0) return json(res, 404, { error: "skill not found" });
      const sk = mockSkills[idx];
      if (!sub && method === "DELETE") {
        mockSkills.splice(idx, 1);
        return json(res, 200, { ok: true });
      }
      if (sub === "meta" && method === "PATCH") {
        const b = await readBody(req);
        if (typeof b.enabled === "boolean") sk.enabled = b.enabled;
        if (b.description !== undefined) sk.description = String(b.description);
        return json(res, 200, { ok: true });
      }
      if (sub === "files" && method === "GET") {
        return json(res, 200, { files: Object.keys(sk.files || {}).sort() });
      }
      if (sub === "file" && method === "GET") {
        const fpath = q.get("path") || "SKILL.md";
        if (!(fpath in (sk.files || {}))) return json(res, 404, { error: "file not found" });
        return json(res, 200, { path: fpath, content: sk.files[fpath] });
      }
      if (sub === "file" && method === "PUT") {
        const b = await readBody(req);
        const fpath = String(b.path || "").trim();
        if (!fpath) return json(res, 400, { error: "path is required" });
        sk.files[fpath] = String(b.content ?? "");
        return json(res, 200, { ok: true });
      }
      if (sub === "file" && method === "DELETE") {
        const fpath = q.get("path") || "";
        if (!fpath || fpath === "SKILL.md") return json(res, 400, { error: "cannot delete SKILL.md" });
        delete sk.files[fpath];
        return json(res, 200, { ok: true });
      }
      if (sub === "dirs" && method === "POST") {
        const b = await readBody(req);
        const dpath = String(b.path || "").replace(/\/+$/, "");
        if (dpath) sk.files[`${dpath}/`] = "";
        return json(res, 200, { ok: true });
      }
    }
  }
  if (p === "/loot" && method === "GET") {
    const { allMatched: _, ...payload } = queryLoot(q);
    return json(res, 200, payload);
  }
  if (p === "/loot/batch" && method === "POST") {
    const b = await readBody(req);
    const ids = new Set(Array.isArray(b.ids) ? b.ids.map(Number) : []);
    let updated = 0;
    for (const arr of Object.values(lootByRun)) {
      for (const l of arr) {
        if (!ids.has(l.id)) continue;
        if (b.disposition !== undefined) l.disposition = b.disposition;
        if (b.note !== undefined) l.note = b.note;
        if (b.tags !== undefined) l.tags = b.tags;
        updated++;
      }
    }
    return json(res, 200, { ok: true, updated });
  }
  if (p === "/loot/export" && method === "GET") {
    const { allMatched } = queryLoot(q);
    const lines = [
      "# Safeguard Findings Export",
      "",
      ...allMatched.map(
        (l) =>
          `## [${(l.severity || "medium").toUpperCase()}] ${l.title || l.vuln_class || l.kind}\n- Target: ${l.target}\n- Verdict: ${l.verdict}\n- Summary: ${l.plain}\n`,
      ),
    ];
    res.writeHead(200, {
      "Content-Type": "text/markdown; charset=utf-8",
      "Content-Disposition": 'attachment; filename="safeguard-findings.md"',
    });
    return res.end(lines.join("\n"));
  }
  {
    const m = p.match(/^\/loot\/(\d+)$/);
    if (m && method === "GET") {
      const id = Number(m[1]);
      for (const arr of Object.values(lootByRun)) {
        const l = arr.find((x) => x.id === id);
        if (l) return json(res, 200, l);
      }
      return json(res, 404, { error: "loot not found" });
    }
    if (m && method === "PATCH") {
      const b = await readBody(req);
      for (const arr of Object.values(lootByRun)) {
        const l = arr.find((x) => x.id === Number(m[1]));
        if (l) {
          if (b.disposition !== undefined) l.disposition = b.disposition;
          if (b.note !== undefined) l.note = b.note;
          if (b.tags !== undefined) l.tags = b.tags;
          if (b.severity !== undefined) {
            l.severity = b.severity;
            l.severity_source = "manual";
          }
          if (b.category !== undefined) l.category = b.category;
          if (b.title !== undefined) l.title = b.title;
          l.updated_at = now();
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
        (u) => ({ run_id: u.run_id }),
      ),
    });
  }
  if (p === "/usage/recent")
    return json(res, 200, {
      items: [...usageRows].sort((a, b) => b.id - a.id).slice(0, Number(q.get("limit") || 100)),
    });
  if (p === "/usage/export.csv") {
    const limit = Math.min(10000, Math.max(1, Number(q.get("limit") || 1000)));
    const daysParam = Number(q.get("days") || 0);
    const since = daysParam >= 1 && daysParam <= 3650 ? Date.now() - daysParam * 86400000 : 0;
    const filtered = (since > 0 ? usageRows.filter((u) => Date.parse(u.created_at) >= since) : usageRows).slice(
      0,
      limit,
    );
    const header =
      "id,created_at,run_id,round,purpose,profile_id,profile_name,model,format,input_tokens,output_tokens,cache_read_tokens,cache_write_tokens,latency_ms,status,error_class";
    const lines = filtered.map((u) =>
      [
        u.id,
        u.created_at,
        u.run_id || "",
        u.round || 0,
        u.purpose || "main",
        u.profile_id || 0,
        u.profile_name || "",
        u.model || "",
        u.format || "",
        u.input_tokens,
        u.output_tokens,
        u.cache_read_tokens || 0,
        u.cache_write_tokens || 0,
        u.latency_ms,
        u.status,
        u.error_class || "",
      ].join(","),
    );
    res.writeHead(200, {
      "Content-Type": "text/csv; charset=utf-8",
      "Content-Disposition": 'attachment; filename="safeguard-usage.csv"',
    });
    return res.end([header, ...lines].join("\n") + "\n");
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
      if (ag.auto_approve_max_concurrent_runs < 0 || ag.auto_approve_max_concurrent_runs > 256) {
        return json(res, 400, { error: "agents.auto_approve_max_concurrent_runs must be 0 or between 1 and 256" });
      }
      if (ag.bot_max_steps < 0 || ag.bot_max_steps > 10000) {
        return json(res, 400, { error: "agents.bot_max_steps must be 0 or between 1 and 10000" });
      }
      if (ag.bot_turn_timeout_sec !== 0 && (ag.bot_turn_timeout_sec < 30 || ag.bot_turn_timeout_sec > 604800)) {
        return json(res, 400, { error: "agents.bot_turn_timeout_sec must be 0 or between 30 and 604800" });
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
      const shodanEnabled = settings.intel.shodan.enabled === true;
      const fofaEnabled = settings.intel.fofa.enabled === true;
      const fofaEmail = String(settings.intel.fofa.email);
      if (shodanEnabled && !settings.intel.shodan.api_key_set)
        return json(res, 400, { error: "shodan requires an API key" });
      if (fofaEnabled && (!fofaEmail || !settings.intel.fofa.api_key_set))
        return json(res, 400, { error: "fofa requires an email and API key" });
      if (settings.intel.web_search.provider === "brave-free" && !settings.intel.web_search.brave_key_set)
        return json(res, 400, { error: "brave-free provider requires a Brave API key" });
      if (settings.intel.web_search.provider === "tavily" && !settings.intel.web_search.tavily_key_set)
        return json(res, 400, { error: "tavily provider requires a Tavily API key" });
    }
    if (b.autoscale) {
      const a = settings.autoscale;
      if (String(a.mode) && !["off", "queue_only", "pressure_aware"].includes(a.mode))
        return json(res, 400, { error: "autoscale.mode must be off, queue_only or pressure_aware" });
      if (a.max_concurrent_runs < 0 || a.max_concurrent_runs > 256)
        return json(res, 400, { error: "autoscale.max_concurrent_runs must be 0 or between 1 and 256" });
      if (
        a.max_concurrent_cap < 1 ||
        a.max_concurrent_cap > 256 ||
        (a.max_concurrent_runs > 0 && a.max_concurrent_cap < a.max_concurrent_runs)
      )
        return json(res, 400, { error: "autoscale.max_concurrent_cap must be >= max_concurrent_runs and <= 256" });
      if (a.min_concurrent_runs < 1 || (a.max_concurrent_runs > 0 && a.min_concurrent_runs > a.max_concurrent_runs))
        return json(res, 400, { error: "autoscale.min_concurrent_runs must be between 1 and max_concurrent_runs" });
      if (a.pressure_cpu_high < 40 || a.pressure_cpu_high > 98)
        return json(res, 400, { error: "autoscale.pressure_cpu_high must be between 40 and 98" });
      if (a.pressure_mem_high < 40 || a.pressure_mem_high > 98)
        return json(res, 400, { error: "autoscale.pressure_mem_high must be between 40 and 98" });
      if (a.pressure_disk_high !== undefined && (a.pressure_disk_high < 40 || a.pressure_disk_high > 99))
        return json(res, 400, { error: "autoscale.pressure_disk_high must be between 40 and 99" });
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

  // --- storage ---
  if (p === "/storage/stats" && method === "GET") {
    return json(res, 200, {
      disk_total_bytes: 500 * 1024 ** 3,
      disk_free_bytes: 210 * 1024 ** 3,
      disk_used_percent: 58,
      soft_percent: settings.retention.disk_soft_percent || 80,
      hard_percent: settings.retention.disk_hard_percent || 92,
      tiers: {
        l0_db_bytes: 18 * 1024 ** 2,
        l1_archive_bytes: 64 * 1024 ** 2,
        l2_work_bytes: 240 * 1024 ** 2,
        l3_large_bytes: 120 * 1024 ** 2,
        events_db_bytes: 42 * 1024 ** 2,
      },
      protected_summary: {
        credentials_count: 12,
        loot_count: 48,
        poc_archived_count: 14,
        reports_archived_count: 5,
        sessions_archives: 2,
      },
    });
  }
  if (p === "/storage/guard" && method === "POST") {
    return json(res, 200, {
      ok: true,
      freed_bytes: 16 * 1024 ** 2,
      compressed_files: 4,
      cleaned_files: 2,
      note: "Mock storage guard completed",
    });
  }

  // --- activity ---
  const mockActivity = [
    {
      id: "act-16",
      bot_id: CHIEF_BOT_ID,
      bot_name: "总管 Bot",
      kind: "run_loot",
      summary: "Confirmed Critical auth bypass on app.acme-demo.example/admin/login",
      detail: JSON.stringify({ loot_id: 101 }),
      run_id: runs[0].id,
      created_at: minutesAgo(2),
    },
    {
      id: "act-15",
      bot_id: CHIEF_BOT_ID,
      bot_name: "总管 Bot",
      kind: "verify_launched",
      summary: "Dispatched sandbox verification worker for /.env token finding",
      detail: JSON.stringify({ item_number: 1 }),
      run_id: runs[0].id,
      item_id: "1",
      created_at: minutesAgo(4),
    },
    {
      id: "act-14",
      bot_id: CHIEF_BOT_ID,
      bot_name: "总管 Bot",
      kind: "run_steer",
      summary: "Steered run #12 to prioritize /api/v2/webhooks/preview",
      detail: JSON.stringify({}),
      run_id: runs[0].id,
      created_at: minutesAgo(6),
    },
    {
      id: "act-13",
      bot_id: CHIEF_BOT_ID,
      bot_name: "总管 Bot",
      kind: "run_scope",
      summary: "Appended api.acme-demo.example to run #12 scope",
      detail: JSON.stringify({}),
      run_id: runs[0].id,
      created_at: minutesAgo(8),
    },
    {
      id: "act-12",
      bot_id: CHIEF_BOT_ID,
      bot_name: "总管 Bot",
      kind: "run_message",
      summary: "Relayed operator hint into active run #12",
      detail: JSON.stringify({}),
      run_id: runs[0].id,
      created_at: minutesAgo(10),
    },
    {
      id: "act-11",
      bot_id: RECON_BOT_ID,
      bot_name: "侦察 Bot",
      kind: "run_event",
      summary: "Run #12 entered exploit phase",
      detail: JSON.stringify({ kind: "run_started" }),
      run_id: runs[0].id,
      created_at: minutesAgo(12),
    },
    {
      id: "act-10",
      bot_id: CHIEF_BOT_ID,
      bot_name: "总管 Bot",
      kind: "run_launched",
      summary: "Launched run #12 for app.acme-demo.example",
      detail: JSON.stringify({ item_number: 1 }),
      run_id: runs[0].id,
      item_id: "1",
      created_at: minutesAgo(15),
    },
    {
      id: "act-9",
      bot_id: CHIEF_BOT_ID,
      bot_name: "总管 Bot",
      kind: "chat_reply",
      summary: "Posted progress summary in Chief Bot home chat",
      detail: JSON.stringify({ chat_id: HOME_CHAT_ID }),
      created_at: minutesAgo(18),
    },
    {
      id: "act-8",
      bot_id: CHIEF_BOT_ID,
      bot_name: "总管 Bot",
      kind: "handoff",
      summary: "Handed off subdomain mapping to 侦察 Bot",
      detail: JSON.stringify({ to_bot: RECON_BOT_ID, item_number: 1 }),
      item_id: "1",
      created_at: minutesAgo(22),
    },
    {
      id: "act-7",
      bot_id: CHIEF_BOT_ID,
      bot_name: "总管 Bot",
      kind: "decision",
      summary: "Scheduled deep follow-up on discovered admin endpoint",
      detail: JSON.stringify({ item_number: 1 }),
      item_id: "1",
      created_at: minutesAgo(25),
    },
    {
      id: "act-6",
      bot_id: CHIEF_BOT_ID,
      bot_name: "总管 Bot",
      kind: "continue_goal",
      summary: "Resumed goal #1 after recon handoff completed",
      detail: JSON.stringify({ item_number: 1 }),
      item_id: "1",
      created_at: minutesAgo(28),
    },
    {
      id: "act-5",
      bot_id: CHIEF_BOT_ID,
      bot_name: "总管 Bot",
      kind: "patrol",
      summary: "Stale-item patrol checked 2 open goals",
      detail: JSON.stringify({}),
      created_at: minutesAgo(35),
    },
    {
      id: "act-4",
      bot_id: RECON_BOT_ID,
      bot_name: "侦察 Bot",
      kind: "bot_created",
      summary: "Created expert bot @recon1",
      detail: JSON.stringify({ bot_id: RECON_BOT_ID }),
      created_at: hoursAgo(2),
    },
    {
      id: "act-3",
      bot_id: CHIEF_BOT_ID,
      bot_name: "总管 Bot",
      kind: "run_finished",
      summary: "Run #11 completed on git.acme-demo.example with 2 verified findings",
      detail: JSON.stringify({ stop_reason: "completed" }),
      run_id: runs[1].id,
      created_at: hoursAgo(4),
    },
    {
      id: "act-2",
      bot_id: CHIEF_BOT_ID,
      bot_name: "总管 Bot",
      kind: "model_error",
      summary: "Upstream HTTP 429 on claude-fallback; failed over to primary-openai",
      detail: JSON.stringify({}),
      created_at: hoursAgo(5),
    },
    {
      id: "act-1",
      bot_id: CHIEF_BOT_ID,
      bot_name: "总管 Bot",
      kind: "circuit_breaker",
      summary: "Temporarily cooled profile #2 after consecutive 429 responses",
      detail: JSON.stringify({ profile_id: 2 }),
      created_at: hoursAgo(5),
    },
  ];
  if (p === "/activity" && method === "GET") {
    const fBot = q.get("bot_id") || "";
    const fKind = q.get("kind") || "";
    const limit = Math.min(200, Math.max(1, Number(q.get("limit") || 40)));
    const items = mockActivity
      .filter((a) => (!fBot || a.bot_id === fBot) && (!fKind || a.kind === fKind))
      .slice(0, limit);
    return json(res, 200, { items, count: items.length, autonomy_mode: "full_auto" });
  }
  if (p === "/activity/stream" && method === "GET") {
    res.writeHead(200, { "Content-Type": "text/event-stream", "Cache-Control": "no-cache", Connection: "keep-alive" });
    res.write(`event: message\ndata: ${JSON.stringify({ type: "snapshot", items: mockActivity })}\n\n`);
    const timer = setInterval(() => {
      try {
        res.write(": keepalive\n\n");
      } catch {
        clearInterval(timer);
      }
    }, 15000);
    req.on("close", () => clearInterval(timer));
    return;
  }

  // --- bots ---
  if (p === "/bots" && method === "GET") {
    return json(res, 200, { items: bots.map(botInfoView), chief_id: CHIEF_BOT_ID });
  }
  if (p === "/bots/templates" && method === "GET") {
    return json(res, 200, { items: botTemplates });
  }
  if (p === "/bots" && method === "POST") {
    const b = await readBody(req);
    try {
      const created = createMockBot(b, "operator");
      return json(res, 201, botInfoView(created));
    } catch (err) {
      const msg = err instanceof Error ? err.message : String(err);
      return json(res, 400, { error: msg });
    }
  }
  {
    const m = p.match(/^\/bots\/([^/]+)(?:\/(chats|messages|instruct|mails|memories)(?:\/(\d+))?)?$/);
    if (m) {
      const ref = decodeURIComponent(m[1]);
      const sub = m[2] || "";
      const subId = m[3] ? Number(m[3]) : null;
      const bot = findBotByRef(ref);
      if (!bot) return json(res, 404, { error: "bot not found" });

      if (!sub && method === "GET") {
        const botRuns = runs.filter((r) => r.bot_id === bot.id);
        const myChats = chats.filter((c) => c.bot_id === bot.id);
        const myItems = agentItems.filter((it) => it.bot_id === bot.id);
        return json(res, 200, {
          bot: botInfoView(bot),
          memories: agentMemories[bot.id] || [],
          items: myItems,
          chats: myChats,
          runs: botRuns,
        });
      }

      if (!sub && method === "PATCH") {
        const b = await readBody(req);
        if (b.title !== undefined) bot.title = String(b.title).trim() || bot.title;
        if (b.soul !== undefined) bot.soul = String(b.soul);
        if (b.model_profile_id !== undefined) bot.model_profile_id = Number(b.model_profile_id) || 0;
        if (typeof b.enabled === "boolean") bot.enabled = b.enabled;
        if (b.autonomy !== undefined) bot.autonomy = String(b.autonomy);
        if (b.max_concurrent_runs !== undefined) bot.max_concurrent_runs = Number(b.max_concurrent_runs) || 0;
        if (b.daily_token_budget !== undefined) bot.daily_token_budget = Number(b.daily_token_budget) || 0;
        if (b.launch_token_cap !== undefined) bot.launch_token_cap = Number(b.launch_token_cap) || 0;
        if (typeof b.public_launch_requires_approval === "boolean") {
          bot.public_launch_requires_approval = b.public_launch_requires_approval;
        }
        bot.updated_at = now();
        return json(res, 200, botInfoView(bot));
      }

      if (!sub && method === "DELETE") {
        if (bot.is_chief) return json(res, 400, { error: "cannot delete chief bot" });
        const active = runs.filter((r) => r.bot_id === bot.id && (r.status === "running" || r.status === "queued"));
        if (active.length > 0) {
          return json(res, 400, { error: `bot @${bot.name} still has ${active.length} active run(s)` });
        }
        bots = bots.filter((x) => x.id !== bot.id);
        delete agentMemories[bot.id];
        return json(res, 200, { ok: true });
      }

      if (sub === "chats" && method === "GET") {
        const myChats = chats.filter((c) => c.bot_id === bot.id);
        return json(res, 200, { items: myChats, home_chat_id: bot.home_chat_id || "" });
      }

      if (sub === "messages" && method === "POST") {
        const b = await readBody(req);
        const text = String(b.text || "").trim();
        if (!text) return json(res, 400, { error: "message text is required" });
        const chatId = String(b.chat_id || "").trim() || bot.home_chat_id || HOME_CHAT_ID;
        try {
          const result = dispatchBotMessage(chatId, bot.id, text);
          return json(res, 202, result);
        } catch (err) {
          return json(res, 400, { error: err instanceof Error ? err.message : String(err) });
        }
      }

      if (sub === "instruct" && method === "POST") {
        const b = await readBody(req);
        const text = String(b.text || "").trim();
        if (!text) return json(res, 400, { error: "text is required" });
        const wid = wakeupSeq++;
        bot.state = "thinking";
        bot.pending_wakeups = (bot.pending_wakeups || 0) + 1;
        setTimeout(() => {
          bot.state = "idle";
          bot.pending_wakeups = Math.max(0, (bot.pending_wakeups || 1) - 1);
          bot.turns_total++;
          bot.last_summary = `Processed direct instruction: ${text.slice(0, 80)}`;
          bot.updated_at = now();
          const cid = bot.home_chat_id || HOME_CHAT_ID;
          const msg = {
            id: chatMsgSeq++,
            chat_id: cid,
            bot_id: bot.id,
            role: "assistant",
            author: "bot",
            text: `【${bot.title}】已收到直接指令（wakeup #${wid}）：${text}`,
            created_at: now(),
          };
          if (!chatMessages[cid]) chatMessages[cid] = [];
          chatMessages[cid].push(msg);
          publishChatEvent(cid, { type: "chat_message", bot_id: bot.id, message: msg });
        }, 450);
        return json(res, 202, { wakeup_id: wid, status: "queued" });
      }

      if (sub === "mails" && method === "GET") {
        const limit = Number(q.get("limit") || 50);
        const list = botMails.filter((ml) => ml.from_bot === bot.id || ml.to_bot === bot.id).slice(0, limit);
        return json(res, 200, { items: list });
      }

      if (sub === "memories" && !subId && method === "GET") {
        return json(res, 200, { items: agentMemories[bot.id] || [] });
      }

      if (sub === "memories" && !subId && method === "POST") {
        const b = await readBody(req);
        const fact = String(b.fact || "")
          .replace(/\n/g, " ")
          .trim();
        if (!fact || fact.length > 300) {
          return json(res, 400, { error: "fact must be 1..300 chars" });
        }
        if (SECRET_LIKE_RE.test(fact)) {
          return json(res, 400, { error: "refusing to store secret-like material in memory" });
        }
        if (!agentMemories[bot.id]) agentMemories[bot.id] = [];
        agentMemories[bot.id].unshift({
          id: memorySeq++,
          agent: `bot:${bot.id}`,
          fact,
          source: "operator",
          created_at: now(),
        });
        return json(res, 201, { ok: true });
      }

      if (sub === "memories" && subId && method === "DELETE") {
        agentMemories[bot.id] = (agentMemories[bot.id] || []).filter((mem) => mem.id !== subId);
        return json(res, 200, { ok: true });
      }
    }
  }

  // --- chats / items / supervisor ---
  if (p === "/chats" && method === "GET") {
    const botId = String(q.get("bot_id") || "").trim();
    const list = botId ? chats.filter((c) => c.bot_id === botId) : chats;
    return json(res, 200, { items: list, home_chat_id: HOME_CHAT_ID });
  }
  if (p === "/chats" && method === "POST") {
    const b = await readBody(req);
    const title = String(b.title || "").trim() || "New chat";
    let botId = String(b.bot_id || "").trim();
    if (botId) {
      const found = findBotByRef(botId);
      if (!found) return json(res, 404, { error: "bot not found" });
      botId = found.id;
    } else {
      botId = CHIEF_BOT_ID;
    }
    const c = {
      id: `chat_${chatSeq++}`,
      kind: "chat",
      bot_id: botId,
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
        const before = Number(q.get("before") || 0);
        const limit = Number(q.get("limit") || 100);
        let allMsgs = chatMessages[chatId] || [];
        if (after > 0) allMsgs = allMsgs.filter((msg) => msg.id > after);
        if (before > 0) allMsgs = allMsgs.filter((msg) => msg.id < before);
        const hasMore = allMsgs.length > limit;
        const list = allMsgs.slice(-limit);
        return json(res, 200, { chat, messages: list, has_more: hasMore });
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
        const isHome = chat.kind === "home";
        const ownerBot = findBotByRef(chat.bot_id || CHIEF_BOT_ID);
        const nc = {
          id: `chat_${chatSeq++}`,
          kind: isHome ? "home" : "chat",
          bot_id: chat.bot_id || CHIEF_BOT_ID,
          title: chat.title,
          parent_id: chat.id,
          last_activity_at: now(),
          created_at: now(),
        };
        if (isHome && ownerBot) {
          ownerBot.home_chat_id = nc.id;
          ownerBot.updated_at = now();
        }
        chats.push(nc);
        chatMessages[nc.id] = [
          {
            id: chatMsgSeq++,
            chat_id: nc.id,
            bot_id: nc.bot_id,
            role: "assistant",
            author: "bot",
            text: `已开启新的对话分段，承接自「${chat.title}」。历史上下文已压缩摘要。`,
            created_at: now(),
          },
        ];
        return json(res, 200, nc);
      }

      if (sub === "messages" && method === "POST") {
        const b = await readBody(req);
        const text = String(b.text || "").trim();
        if (!text) return json(res, 400, { error: "message text is required" });
        try {
          const result = dispatchBotMessage(chatId, String(b.bot_id || "").trim(), text);
          return json(res, 202, result);
        } catch (err) {
          return json(res, 400, { error: err instanceof Error ? err.message : String(err) });
        }
      }
    }
  }

  // --- Group chats & uploads (mock for UI verification) ---
  if (!globalThis.__mockGroups) globalThis.__mockGroups = [];
  const groups = globalThis.__mockGroups;
  const groupsView = () =>
    groups.map((g) => {
      const msgs = chatMessages[g.id] || [];
      const last = msgs[msgs.length - 1];
      return {
        id: g.id,
        kind: "group",
        title: g.title,
        bot_ids: g.bot_ids,
        last_text: last ? last.text : "",
        updated_at: g.last_activity_at,
      };
    });
  if (p === "/chat/bootstrap" && method === "GET") {
    return json(res, 200, { bots: bots.map(botInfoView), groups: groupsView(), chief_id: CHIEF_BOT_ID });
  }
  if (p === "/groups" && method === "GET") {
    return json(res, 200, { items: groupsView() });
  }
  if (p === "/groups" && method === "POST") {
    const b = await readBody(req);
    const gid = `grp_${Date.now()}`;
    const ids = [...(Array.isArray(b.bot_ids) ? b.bot_ids : [])];
    for (const role of b.ensure_roles || []) {
      let found = bots.find((x) => x.role_template === role && x.enabled);
      if (!found) {
        found = createMockBot({ name: `${role}_${Math.floor(Math.random() * 1000)}`, role_template: role });
      }
      if (!ids.includes(found.id)) ids.push(found.id);
    }
    const g = {
      id: gid,
      kind: "group",
      title: b.title || "Bot 群聊",
      bot_ids: ids,
      last_activity_at: now(),
      created_at: now(),
    };
    groups.push(g);
    chats.push({ id: g.id, kind: "group", title: g.title, last_activity_at: now(), created_at: now() });
    chatMessages[g.id] = [];
    return json(res, 201, g);
  }
  const gmMatch = p.match(/^\/groups\/([^/]+)\/members(?:\/([^/]+))?$/);
  if (gmMatch) {
    const g = groups.find((x) => x.id === decodeURIComponent(gmMatch[1]));
    if (!g) return json(res, 404, { error: "group not found" });
    if (method === "POST") {
      const b = await readBody(req);
      if (b.bot_id && !g.bot_ids.includes(b.bot_id)) g.bot_ids.push(b.bot_id);
      return json(res, 200, { ok: true });
    }
    if (method === "DELETE" && gmMatch[2]) {
      g.bot_ids = g.bot_ids.filter((id) => id !== decodeURIComponent(gmMatch[2]));
      return json(res, 200, { ok: true });
    }
  }
  const gmsgMatch = p.match(/^\/groups\/([^/]+)\/messages$/);
  if (gmsgMatch && method === "POST") {
    const g = groups.find((x) => x.id === decodeURIComponent(gmsgMatch[1]));
    if (!g) return json(res, 404, { error: "group not found" });
    const b = await readBody(req);
    const text = String(b.text || "").trim();
    const um = {
      id: chatMsgSeq++,
      chat_id: g.id,
      role: "user",
      author: "operator",
      text,
      refs: { runs: b.run_ids || [], attachments: b.attachments || [] },
      created_at: now(),
    };
    chatMessages[g.id].push(um);
    publishChatEvent(g.id, { type: "chat_message", message: um });
    g.last_activity_at = now();
    const targets = g.bot_ids
      .slice(0, 2)
      .map((id) => findBotByRef(id))
      .filter(Boolean);
    targets.forEach((bot, idx) => {
      setTimeout(
        () => {
          const rm = {
            id: chatMsgSeq++,
            chat_id: g.id,
            bot_id: bot.id,
            role: "assistant",
            author: "bot",
            text: `【${bot.title}】收到群消息：${text.slice(0, 60)}\n- 已查看群上下文与引用任务\n- 准备协同推进`,
            created_at: now(),
          };
          chatMessages[g.id].push(rm);
          publishChatEvent(g.id, { type: "chat_message", message: rm, bot_id: bot.id });
        },
        600 + idx * 900,
      );
    });
    return json(res, 202, { chat_id: g.id, turn_id: "gt_" + Date.now(), status: "accepted" });
  }
  if (p === "/chat/uploads" && method === "POST") {
    // Minimal mock response for local verification (real multipart parsing tested against Go server separately)
    return json(res, 200, {
      items: [
        {
          name: "sample.txt",
          mime: "text/plain",
          size: 42,
          url: "/api/uploads/sample.txt",
          is_image: false,
          text: "demo",
        },
      ],
    });
  }
  if (p === "/items" && method === "GET") {
    const idsParam = String(q.get("ids") || "").trim();
    if (idsParam) {
      const wanted = new Set(
        idsParam
          .split(",")
          .map((x) => Number(x.trim()))
          .filter(Number.isFinite),
      );
      return json(res, 200, { items: agentItems.filter((it) => wanted.has(it.number)) });
    }
    const st = q.get("status") || "";
    const botId = String(q.get("bot_id") || "").trim();
    let list = agentItems;
    if (st === "open") {
      list = list.filter((it) => !["done", "canceled"].includes(it.status));
    } else if (st && st !== "all") {
      list = list.filter((it) => it.status === st);
    }
    if (botId) {
      list = list.filter((it) => it.bot_id === botId);
    }
    return json(res, 200, { items: list });
  }
  if (p === "/items" && method === "POST") {
    const b = await readBody(req);
    const title = String(b.title || "").trim();
    if (!title) return json(res, 400, { error: "title is required" });
    const owner = (b.bot_id ? findBotByRef(String(b.bot_id)) : null) || bots.find((x) => x.is_chief) || bots[0];
    const num = itemSeq++;
    const it = {
      id: `item_${num}`,
      number: num,
      chat_id: b.chat_id || owner?.home_chat_id || HOME_CHAT_ID,
      bot_id: owner?.id || CHIEF_BOT_ID,
      origin_bot: owner?.id || CHIEF_BOT_ID,
      handoff_count: 0,
      title,
      done_means: b.done_means || "",
      status: "in_progress",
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

        const ownerBot = findBotByRef(it.bot_id || CHIEF_BOT_ID) || bots[0];
        let botText = "";
        if (approve && it.question.action === "create_bot") {
          const payload = it.action_payload || { name: "vuln_mock", title: "漏洞验证 Bot", role_template: "vuln" };
          let createdBot = bots.find((x) => x.name === payload.name);
          if (!createdBot) {
            createdBot = createMockBot(payload, "chief");
          }
          it.status = "done";
          botText = `【${ownerBot.title}】已收到审批（Item #${it.number}：${answerText}），已创建专家 Bot **${createdBot.title}**（\`@${createdBot.name}\`），现在可以在左侧 Bots 列表查看或通过 \`@${createdBot.name}\` 直接对话。`;
        } else if (approve && it.question.action === "launch_run") {
          const payload = it.action_payload || { target: "approved-target.example", objective: it.title };
          const nr = createMockRun(payload, "bot", it.id, ownerBot.id);
          it.links = [...new Set([...(it.links || []), `run:${nr.id}`])];
          it.status = "done";
          botText = `【${ownerBot.title}】已收到审批（Item #${it.number}：${answerText}），已启动 run \`${nr.id}\`（#${nr.run_seq}，目标 \`${nr.target}\`）。`;
        } else if (approve) {
          it.status = "done";
          botText = `【${ownerBot.title}】已收到决策回复（Item #${it.number}：${answerText}），将继续推进。`;
        } else {
          it.status = "canceled";
          botText = `【${ownerBot.title}】审批已拒绝（Item #${it.number}：${answerText}），已取消该待办动作。`;
        }

        if (!itemEvents[it.id]) itemEvents[it.id] = [];
        itemEvents[it.id].push({
          id: Date.now(),
          kind: approve ? "approved" : "rejected",
          actor: "admin",
          body: answerText,
          created_at: now(),
        });

        const cid = it.chat_id || ownerBot.home_chat_id || HOME_CHAT_ID;
        const botMsg = {
          id: chatMsgSeq++,
          chat_id: cid,
          bot_id: ownerBot.id,
          role: "assistant",
          author: "bot",
          text: botText,
          created_at: now(),
        };
        if (!chatMessages[cid]) chatMessages[cid] = [];
        chatMessages[cid].push(botMsg);
        publishChatEvent(cid, { type: "item_updated", item: it });
        publishChatEvent(cid, { type: "chat_message", bot_id: ownerBot.id, message: botMsg });
        return json(res, 200, it);
      }

      if (sub === "status" && method === "POST") {
        const b = await readBody(req);
        const st = String(b.status || "").trim();
        if (!st) return json(res, 400, { error: "status is required" });
        if (st === "needs_you") return json(res, 400, { error: "status needs_you can only be set by bots" });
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
