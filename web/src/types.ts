export type PageId = "command" | "dashboard" | "agents" | "assets" | "reports" | "settings";

export interface AgentRecord {
  key: string;
  name: string;
  title?: string;
  role: string;
  description: string;
  avatar: string;
  color: string;
  is_builtin: boolean;
  enabled: boolean;
  has_override?: boolean;
  system_prompt: string;
  wrapup_prompt: string;
  tool_groups: string[];
  tools: string[];
  scripts: string[];
  skills: string[];
  mcp_servers: string[];
  llm_profile_id: number | null;
  max_turns: number;
  timeout_seconds: number;
  config?: Record<string, unknown>;
  conversation_count?: number;
  created_at: number;
  updated_at: number;
}

export interface CapabilityGroupMeta {
  key: string;
  label: string;
  description: string;
  tools: string[];
  tool_details?: Array<{ name: string; description: string }>;
}

export interface CustomScript {
  key: string;
  name: string;
  description: string;
  command_template: string;
  params_schema_json: string;
  enabled: boolean;
  timeout_seconds: number;
  category: string;
  language: string;
  script_body: string;
  tags: string[];
  use_count: number;
  success_count: number;
  avg_duration_ms: number;
  last_used_at: number;
  source: string;
  updated_at: number;
}

export interface SkillMeta {
  name: string;
  description: string;
  domain?: string;
  tags?: string[];
  path: string;
}

export interface MissingSkillRow {
  name: string;
  hit_count: number;
  last_seen: number;
}

export interface McpServer {
  id: number;
  name: string;
  transport: string;
  url: string;
  headers_json: string;
  enabled: boolean;
  updated_at: number;
}

export interface LlmProfileBrief {
  id: number;
  name: string;
  model: string;
  is_default: boolean;
}

export interface LlmErrorRule {
  status: string;
  action: "retry_same" | "failover" | "reject";
  hard_failure: boolean;
}

export interface LlmHealthState {
  fails: number;
  trips: number;
  open_until: number;
  last_error: string;
  last_at: number;
}

export interface LlmProfilesResponse {
  items: LlmProfile[];
  global_error_rules: LlmErrorRule[];
  health: Array<[number, LlmHealthState]>;
  bound_agents?: Record<string, Array<{ key: string; name: string }>>;
  breaker_policy?: {
    soft_trip_after: number;
    cooldown_secs: number;
  };
}

export interface LlmCallRecord {
  id: number;
  task_id: number | null;
  session_id: string;
  profile_id: number | null;
  profile_name: string;
  model: string;
  input_tokens: number;
  output_tokens: number;
  cache_read_tokens: number;
  latency_ms: number;
  status: string;
  error: string;
  created_at: number;
}

export interface LlmCallRecordDetail {
  record: LlmCallRecord;
  req_json: string;
  resp_json: string;
}

export interface DailyTokenStat {
  day: string;
  calls: number;
  input_tokens: number;
  output_tokens: number;
  cache_read_tokens: number;
}

export interface ModelTokenStat {
  model: string;
  calls: number;
  input_tokens: number;
  output_tokens: number;
  cache_read_tokens: number;
}

export interface LlmProfile extends LlmProfileBrief {
  format: "openai" | "anthropic" | "openai-responses";
  base_url: string;
  proxy: string;
  api_key?: string;
  api_key_hint?: string;
  api_key_set?: boolean;
  rate_per_second: number;
  rate_per_minute: number;
  context_window_k: number;
  max_tokens: number;
  max_tokens_field: string;
  session_header_key: string;
  priority: number;
  pool_exclude: boolean;
  streaming: boolean;
  error_rules_json: string;
  timeout_secs: number;
  temperature: number | null;
  reasoning_effort: string;
  prompt_cache_mode: "auto" | "on" | "off" | string;
  extra_headers_json: string;
  extra_body_json: string;
  input_modalities_json?: string;
  reasoning_efforts_json?: string;
  updated_at: number;
}

export interface CapabilitiesCatalog {
  groups: CapabilityGroupMeta[];
  scripts: CustomScript[];
  skills: SkillMeta[];
  mcp_servers: McpServer[];
  llm_profiles: LlmProfileBrief[];
}

export interface AssetCategorySummary {
  category: string;
  label: string;
  description: string;
  total: number;
  unprocessed: number;
  processing: number;
  done: number;
  ignored: number;
}

export interface Asset {
  id: number;
  kind: string;
  company_id: number | null;
  company_source: string;
  parent_id: number | null;
  host: string;
  ip: string | null;
  port: number;
  proto_or_method: string;
  path: string;
  status_code: number;
  title: string;
  props: {
    root_domain?: string;
    icp?: string;
    technologies?: string[];
    service_name?: string;
    app_name?: string;
    bundle_id?: string;
    favicon_mmh3?: string;
    extra?: Record<string, unknown>;
  };
  category: string;
  category_locked: boolean;
  triage_status: "unprocessed" | "processing" | "done" | "ignored" | string;
  tags: string[];
  verified_tier?: string;
  live_findings_count?: number;
  dead_findings_count?: number;
  last_verified_at?: number | null;
  first_seen: number;
  last_seen: number;
}

export interface Task {
  id: number;
  title: string;
  goal: string;
  description: string;
  status: string;
  round_no: number;
  max_workers: number;
  timeout_seconds: number;
  deadline_at: number | null;
  category_id: number | null;
  llm_profile_id: number | null;
  token_budget: number;
  agent_key: string;
  archived?: boolean;
  archived_at?: number | null;
  last_active_at?: number;
  created_at: number;
  updated_at: number;
}

export interface VerifiedLootItem {
  finding_id: number | null;
  source_finding_ids?: number[];
  kind: string;
  title: string;
  target: string;
  related_targets?: string[];
  secret_plain: string;
  capability: string;
  quota_note?: string;
  verify_cmd: string;
  verify_status:
    | "retest_verified"
    | "limited_usable"
    | "observed_usable"
    | "unverified"
    | "invalid"
    | string;
  verify_proof: string;
  retested_at?: number | null;
  liveness?: string;
  value_tier?: string;
  domain?: string;
  verifier_id?: string;
  proof_traffic_id?: number | null;
  valuation?: Record<string, unknown>;
  lineage?: Record<string, unknown>;
}

export interface ActionReportRevision {
  revision: number;
  title: string;
  change_summary: string;
  finding_count: number;
  loot_count: number;
  updated_at: number;
}

export interface ActionReport {
  id: number;
  task_id: number | null;
  title: string;
  risk_level: "critical" | "high" | "medium" | "low" | "info" | string;
  status: "unread" | "read" | "archived" | string;
  asset_count: number;
  finding_count: number;
  asset_ids: number[];
  loot_items?: VerifiedLootItem[];
  what_is_it: string;
  what_can_it_do: string;
  how_to_use: string;
  next_steps: string;
  markdown: string;
  generated_by: string;
  scope_key?: string;
  revision?: number;
  change_summary?: string;
  history?: ActionReportRevision[];
  created_at: number;
  updated_at: number;
}

export interface FindingRetest {
  id: number;
  finding_id: number;
  status: "running" | "completed" | "failed" | string;
  verdict: "reproducible" | "fixed" | "inconclusive" | "" | string;
  note: string;
  summary: string;
  evidence?: unknown;
  created_at: number;
  completed_at?: number | null;
}

export interface EvolutionProposal {
  id: number;
  kind: string;
  target_key: string;
  title: string;
  rationale: string;
  evidence: Record<string, unknown>;
  before_text: string;
  after_text: string;
  payload: Record<string, unknown>;
  status: "pending" | "applied" | "rejected" | string;
  source_task_id: number | null;
  created_at: number;
  applied_at: number | null;
}

export interface ToolTraceEntry {
  span_id?: string;
  parent_span_id?: string;
  agent_key?: string;
  agent_name?: string;
  tool: string;
  input_preview: string;
  output_preview: string;
  is_error: boolean;
  duration_ms: number;
  children?: ToolTraceEntry[];
}

export interface LiveConvStep {
  call_id?: string;
  parent_call_id?: string;
  agent_key?: string;
  agent_name?: string;
  phase:
    | "thinking"
    | "thought"
    | "tool_start"
    | "tool_done"
    | "synthesizing"
    | "handoff_start"
    | "handoff_done"
    | string;
  turn: number;
  tool: string;
  input_preview: string;
  output_preview: string;
  summary: string;
  is_error: boolean;
  duration_ms: number;
  ts: number;
}

export interface ActiveConversationRun {
  conversation_id: number;
  agent_key: string;
  started_at: number;
  user_content: string;
  steps: LiveConvStep[];
}

export interface Conversation {
  id: number;
  title: string;
  profile_id: number | null;
  task_id: number | null;
  source_report_id?: number | null;
  agent_key: string;
  context_finding_ids?: number[];
  archived?: boolean;
  archived_at?: number | null;
  created_at: number;
  updated_at: number;
}

export interface ConversationMessage {
  id: number;
  conversation_id: number;
  role: "user" | "assistant" | "system";
  content: string;
  tool_calls?: ToolTraceEntry[];
  created_at: number;
}

export interface SandboxStats {
  mode: string;
  active_commands: number;
  active_shells: number;
  total_spawned: number;
  total_reaped: number;
  total_escaped_killed: number;
  total_flood_killed: number;
  cgroup_root?: string | null;
}

export interface DashboardSummary {
  assets: {
    total: number;
    by_category: Record<string, number>;
    by_triage: Record<string, number>;
    taxonomy: AssetCategorySummary[];
  };
  tasks: {
    total: number;
    running: number;
    queued?: number;
    paused: number;
    completed: number;
    stopped?: number;
    failed?: number;
    timeout?: number;
    concurrency_limit?: number;
    default_workers?: number;
    findings_by_task?: Record<string, { total: number; high_crit: number }>;
    active: Task[];
    recent: Task[];
  };
  agents: AgentRecord[];
  reports: {
    total: number;
    unread: number;
    read: number;
    archived: number;
    recent: ActionReport[];
  };
  findings: {
    total: number;
    open: number;
    critical: number;
    high: number;
    medium: number;
    low: number;
    info: number;
  };
  tokens: {
    input_tokens: number;
    output_tokens: number;
    cache_read_tokens: number;
    today_tokens: number;
  };
  token_efficiency?: {
    prompt_cache_enabled: boolean;
    cache_hit_pct: number;
    planner_skips: number;
    tool_dedup_hits: number;
    intent_dedups: number;
    chars_distilled: number;
    context_folds: number;
    est_tokens_saved: number;
  };
  scripts: {
    total: number;
    enabled: number;
    total_uses: number;
  };
  evolution: {
    pending_count: number;
    radar?: EvolutionRadarSummary;
  };
  funnel?: FunnelStats;
  sandbox: SandboxStats;
  llm_configured: boolean;
}

export interface SettingsData {
  global_proxy: string;
  proxy_addr: string;
  proxy_ca_available: boolean;
  traffic_capture: boolean;
  agent_traffic_binding: boolean;
  workers: number;
  task_concurrency_enabled: boolean;
  task_concurrency_limit: number;
  llm_pool_enabled: boolean;
  llm_pool_bind_fallback: boolean;
  llm_record: boolean;
  llm_breaker_soft_trip_after?: number;
  llm_breaker_cooldown_secs?: number;
  constraints_inject_planner: boolean;
  constraints_inject_worker: boolean;
  python_interpreter: string;
  web_search_enabled: boolean;
  web_search_backend: string;
  brave_key_set: boolean;
  tavily_key_set: boolean;
  web_search_proxy: string;
  notify_enabled: boolean;
  notify_public_base_url: string;
  notify_digest_interval_min: number;
  auto_plain_report: boolean;
  auto_evolve: boolean;
  default_agent_key: string;
  sandbox_cmd_timeout_secs: number;
  prompt_cache_enabled?: boolean;
  planner_idle_skip?: boolean;
  tool_output_distill?: boolean;
  tool_dedup_enabled?: boolean;
  context_fold_chars?: number;
  ext: Record<string, unknown>;
}

export interface SchemaField {
  key: string;
  label: string;
  type: "string" | "boolean" | "number" | "select" | "secret" | "python_path";
  default?: unknown;
  min?: number;
  max?: number;
  options?: string[];
  placeholder?: string;
}

export interface SchemaGroup {
  key: string;
  label: string;
  description?: string;
  panel?: string;
  fields: SchemaField[];
}

export interface SettingsSchema {
  tiers: Array<{
    key: "required" | "advanced";
    label: string;
    description: string;
    groups: SchemaGroup[];
  }>;
}

export interface Finding {
  id: number;
  task_id: number | null;
  node_id: number | null;
  asset_id: number | null;
  title: string;
  severity: "critical" | "high" | "medium" | "low" | "info" | string;
  vuln_type: string;
  status: string;
  summary: string;
  evidence: unknown;
  report_md: string;
  stage?: string;
  liveness?: string;
  value_tier?: string;
  domain?: string;
  verifier_id?: string;
  proof_traffic_id?: number | null;
  valuation?: Record<string, unknown>;
  lineage?: Record<string, unknown>;
  verified_at?: number | null;
  created_at: number;
  updated_at: number;
}

export interface DomainFunnelCount {
  domain: string;
  total: number;
  live: number;
  dead: number;
  pending: number;
}

export interface FunnelStats {
  total: number;
  candidate: number;
  verifying: number;
  verified: number;
  reported: number;
  needs_review: number;
  archived_dead: number;
  live: number;
  exhausted: number;
  revoked: number;
  unreachable: number;
  unverified: number;
  p0: number;
  p1: number;
  p2: number;
  p3: number;
  by_domain: DomainFunnelCount[];
}

export interface VerifierRecord {
  id: string;
  name: string;
  domain: string;
  description: string;
  kind: "builtin" | "yaml" | string;
  enabled: boolean;
  yaml_body: string;
  source: string;
  run_count: number;
  live_count: number;
  dead_count: number;
  avg_latency_ms: number;
  last_run_at: number;
  created_at: number;
  updated_at: number;
}

export interface VerificationOutcome {
  matched: boolean;
  verifier_id: string;
  domain: string;
  liveness: string;
  value_tier: string;
  summary: string;
  valuation: Record<string, unknown>;
  proof_traffic_id: number | null;
  latency_ms: number;
  steps_log: Array<Record<string, unknown>>;
}

export interface EvolutionSignal {
  id: number;
  domain: string;
  signal_kind:
    | "unmatched_verifier"
    | "retest_to_verifier"
    | "agent_capability_gap"
    | "repeated_manual_probe"
    | "high_noise_detector"
    | string;
  signature: string;
  title: string;
  detail: string;
  suggested_direction: string;
  sample_task_id: number | null;
  sample_finding_id: number | null;
  evidence: Record<string, unknown>;
  hit_count: number;
  est_tokens_savable: number;
  status: "open" | "proposed" | "resolved" | "dismissed" | string;
  linked_proposal_id: number | null;
  first_seen: number;
  last_seen: number;
}

export interface DomainRadarStat {
  domain: string;
  open_signals: number;
  total_hits: number;
  est_tokens_savable: number;
}

export interface EvolutionRadarSummary {
  open_signals: number;
  total_hits: number;
  total_savable_tokens: number;
  pending_verifier_proposals: number;
  by_domain: DomainRadarStat[];
  top_signals: EvolutionSignal[];
}

export interface ExplorationNodeItem {
  id: number;
  kind: string;
  state: string;
  priority: number;
  summary: string;
  owner: string;
  payload?: Record<string, unknown>;
  created_at: number;
  updated_at?: number;
}

export interface ExplorationEdgeItem {
  src_id: number;
  dst_id: number;
  rel: string;
}

export interface NodeAnchorBrief {
  node_id: number;
  asset_id: number;
  host: string;
  port: number;
  category: string;
}

export interface WorkerTelemetrySummary {
  worker: string;
  agent_key: string;
  step_count: number;
  error_count: number;
  input_tokens: number;
  output_tokens: number;
  cache_read_tokens: number;
  total_duration_ms: number;
  first_ts: number;
  last_ts: number;
  latest_node_id: number | null;
  latest_tool: string;
  latest_kind: string;
  latest_summary: string;
  has_anomaly: boolean;
}

export interface PlannerStateSnapshot {
  fingerprint: number;
  open_intents: number;
  running_intents: number;
  done_intents: number;
  facts_count: number;
  findings_count: number;
  goals_open: number;
  hints_count: number;
}

export interface ExplorationNodeDetailResponse {
  node: ExplorationNodeItem & {
    payload?: Record<string, unknown>;
    delete_reason?: string;
  };
  anchors: NodeAnchorBrief[];
}

export interface TaskConstraintItem {
  id: number;
  kind: string;
  text: string;
}

export interface TaskGraphOverview {
  task: {
    id: number;
    max_workers: number;
  };
  round_no: number;
  coverage: { scoped_total: number; tested_total: number; coverage_pct: number };
  constraints: TaskConstraintItem[];
  goals: ExplorationNodeItem[];
  intents: ExplorationNodeItem[];
  facts: ExplorationNodeItem[];
  findings: ExplorationNodeItem[];
  hints: ExplorationNodeItem[];
  digests?: ExplorationNodeItem[];
  edges?: ExplorationEdgeItem[];
  anchors?: NodeAnchorBrief[];
  worker_summaries?: WorkerTelemetrySummary[];
  planner_stats?: PlannerStateSnapshot | null;
}

export interface TaskActivityItem {
  id?: number;
  task_id?: number;
  node_id?: number | null;
  worker: string;
  kind: string;
  tool: string;
  is_error?: boolean;
  summary: string;
  detail?: string;
  input_tokens?: number;
  output_tokens?: number;
  cache_read_tokens?: number;
  span_id?: string;
  parent_span_id?: string;
  agent_key?: string;
  duration_ms?: number;
  meta?: Record<string, unknown> | null;
  created_at: number;
}
