// API types for safeguard-next (/api/*). Shapes match the Go handlers in
// next/server and next/store (JSON tags). Platform LLM channel API keys are
// never returned (only has_key/key_hint); discovered target credentials are
// returned in full plaintext by /api/credentials.

export type LlmFormat = "openai" | "anthropic" | "openai-responses" | "ollama" | "bedrock-gateway";

export interface RetryRule {
  attempts: number;
  interval_ms: number;
}

export interface ErrorRule {
  status: string; // "429" | "5xx"
  action: "retry_same" | "failover" | "reject";
  hard_failure?: boolean;
}

export interface RetryOverride {
  connect: RetryRule;
  empty: RetryRule;
  stream: RetryRule;
  error_rules?: ErrorRule[];
}

export interface RetryPolicy {
  connect: RetryRule;
  empty: RetryRule;
  stream: RetryRule;
  breaker: RetryRule;
  intent: RetryRule;
  error_rules?: ErrorRule[];
}

export interface LLMProfile {
  id: number;
  name: string;
  format: LlmFormat;
  base_url: string;
  model: string;
  has_key: boolean;
  key_hint?: string;
  is_default: boolean;
  created_at: string;

  proxy?: string;
  proxy_set: boolean;
  custom_headers_set: boolean;
  session_header_mode?: string;
  session_header_key?: string;
  session_recovery_mode?: string;
  prompt_cache_key_mode?: string;
  user_agent?: string;
  rate_per_second: number;
  rate_per_minute: number;
  context_window_k: number;
  max_tokens: number;
  max_tokens_field?: string;
  streaming: boolean;
  temperature?: number | null;
  thinking_type?: string;
  reasoning_effort?: string;
  price_input_per_m: number;
  price_output_per_m: number;
  price_cache_read_per_m: number;
  price_cache_write_per_m: number;
  priority: number;
  pool_exclude: boolean;
  enabled: boolean;
  retry: RetryOverride;
}

/** Payload for POST /api/llm/profiles (id > 0 updates; omit api_key to keep the stored key when the route is unchanged). */
export interface LLMProfileInput {
  id?: number;
  name: string;
  format: LlmFormat;
  base_url: string;
  model: string;
  api_key?: string;
  is_default?: boolean;
  proxy?: string;
  custom_headers?: string;
  clear_custom_headers?: boolean;
  session_header_mode?: string;
  session_header_key?: string;
  session_recovery_mode?: string;
  prompt_cache_key_mode?: string;
  user_agent?: string;
  rate_per_second?: number;
  rate_per_minute?: number;
  context_window_k?: number;
  max_tokens?: number;
  max_tokens_field?: string;
  streaming?: boolean;
  temperature?: number | null;
  thinking_type?: string;
  reasoning_effort?: string;
  price_input_per_m?: number;
  price_output_per_m?: number;
  price_cache_read_per_m?: number;
  price_cache_write_per_m?: number;
  priority?: number;
  pool_exclude?: boolean;
  enabled?: boolean;
  retry?: RetryOverride;
}

export interface LLMPoolMember {
  profile_id: number;
  name: string;
  model: string;
  format: string;
  priority: number;
  active: boolean;
  excluded: boolean;
  enabled: boolean;
  state: "ok" | "degraded" | "tripped";
  fails: number;
  trips: number;
  cooldown_secs: number;
  last_error?: string;
  last_at?: string;
}

export interface LLMPoolStatus {
  enabled: boolean;
  bind_fallback: boolean;
  breaker_after: number;
  cooldown_sec: number;
  chain: LLMPoolMember[];
}

export interface LLMTestRequest {
  provider: string;
  model: string;
  base_url?: string;
  proxy?: string;
  api_key?: string;
  thinking_type?: string;
  reasoning_effort?: string;
  profile_id?: number;
  streaming?: boolean;
  user_agent?: string;
  custom_headers?: string;
  max_tokens_field?: string;
}

export interface LLMTestResult {
  ok: boolean;
  latency_ms?: number;
  model?: string;
  reply?: string;
  stop_reason?: string;
  error?: string;
}

export interface LLMListModelsResult {
  ok: boolean;
  models?: string[];
  error?: string;
}

// --- runs ---

export type RunStatus = "queued" | "running" | "done" | "stopped" | "interrupted" | "error";

export type EgressRuleKind =
  | "domain_suffix"
  | "exact_domain"
  | "fuzzy_domain"
  | "cidr"
  | "exact_ip"
  | "fuzzy_ip"
  | "domain"
  | "ip";

export interface EgressRule {
  kind: EgressRuleKind;
  pattern: string;
}

export interface BriefCardData {
  headline: string;
  summary?: string;
  target_hint?: string;
  goals: string[];
  known_facts: string[];
  constraints: string[];
  skills: string[];
  raw: string;
}

export interface Run {
  id: string;
  run_seq: number;
  target: string;
  title?: string;
  objective?: string;
  brief?: BriefCardData;
  origin?: "operator" | "bot" | "supervisor" | string;
  origin_chat_id?: string;
  bot_id?: string;
  item_id?: string;
  item_number?: number;
  item_title?: string;
  scope_domains?: string[];
  scope_cidrs?: string[];
  allow_public_egress: boolean;
  deny_rules?: EgressRule[];
  policy_revision: number;
  status: RunStatus;
  model_config_id?: number;
  profile_ids?: number[];
  rotate?: boolean;
  enable_intel?: boolean;
  max_rounds: number;
  max_duration_sec: number;
  rounds: number;
  restarts: number;
  tokens_used: number;
  summary: string;
  stop_reason?: string;
  error?: string;
  created_at: string;
  started_at?: string;
  ended_at?: string;
}

export interface RunCard extends Run {
  verified_count: number;
  hyp_total?: number;
  hyp_verified?: number;
  hyp_active?: number;
  hyp_open?: number;
  hyp_refuted?: number;
  expansion_cycle?: number;
  current_hypothesis?: string;
  is_cve_focused?: boolean;
  queue_blocked_reason?: string;
  last_progress_at?: string;
  stagnant?: boolean;
}

export type HypothesisStatus = "open" | "active" | "verified" | "refuted" | "exhausted";

export interface HypothesisItem {
  id: string;
  title: string;
  target: string;
  kind: string; // rce, sqli, unauth, idor, ssrf, cve, credential, info ...
  location?: string;
  priority_score: number;
  status: HypothesisStatus;
  attempts: number;
  best_signal?: string;
  last_error?: string;
  verified_keys?: string[];
  evidence?: string;
  created_at: string;
  updated_at: string;
}

export interface ForkItem {
  id: number;
  question: string;
  status: "running" | "done";
  summary?: string;
  started_at?: string;
  ended_at?: string;
}

export interface RunStagnation {
  last_progress_at?: string;
  last_nudge_at?: string;
  progress_signals: number;
  idle_minutes: number;
  consec_timeouts: number;
  consec_backend_errors: number;
  exit_reason?: string;
}

export interface RunDepth {
  run_id: string;
  status: string; // queued / running / done / stopped / error ...
  phase: string; // "init" | "exploit" | "expansion" | "queued" | "done"
  expansion_cycle: number;
  current_hypothesis_id?: string;
  current_hypothesis_title?: string;
  current_hypothesis?: string;
  is_cve_focused: boolean;
  queue_blocked_reason?: string;
  stagnation?: RunStagnation;
  max_rounds: number;
  max_duration_sec: number;
  rounds: number;
  tokens_used: number;
  restarts: number;
  counts: {
    hypotheses_total: number;
    hypotheses_open: number;
    hypotheses_active: number;
    hypotheses_verified: number;
    hypotheses_refuted: number;
    hypotheses_exhausted: number;
    verified_loot: number;
    dead_ends: number;
    forks_running: number;
    forks_done: number;
    cve_hypotheses: number;
  };
  hypotheses: HypothesisItem[];
  dead_ends: string[];
  forks: ForkItem[];
  updated_at: string;
}

export interface RunStats {
  total: number;
  by_status: Record<string, number>;
  tokens_used: number;
  verified_loot: number;
}

export interface DelegatedRunResult {
  delegated: true;
  wakeup_id: number;
  message: string;
}

export type CreateRunResult = Run | DelegatedRunResult;

export function isDelegatedRunResult(res: CreateRunResult): res is DelegatedRunResult {
  return "delegated" in res && res.delegated === true;
}

export interface CreateRunInput {
  target: string;
  objective?: string;
  scope_domains?: string[];
  scope_cidrs?: string[];
  allow_public_egress?: boolean;
  model_config_id?: number;
  profile_ids?: number[];
  rotate?: boolean;
  enable_intel?: boolean;
  deny_rules?: EgressRule[];
  max_rounds?: number;
  max_duration_sec?: number;
}

export type LootScope = "vuln" | "credential" | "all";
export type LootSort = "default" | "recent" | "severity" | "target";

export interface LootSummary {
  id: number;
  run_id: string;
  kind: string; // credential | vuln
  target: string;
  vuln_class?: string;
  title?: string;
  category?: string;
  severity: string;
  severity_source?: string; // auto | manual
  plain: string; // clamped to 600 runes in summary mode
  fix?: string; // clamped to 300 runes in summary mode
  verdict: string; // verified | sealed | rejected | unverified | out_of_scope | low_value
  disposition?: string;
  note?: string;
  tags?: string[];
  occurrences: number;
  updated_at: string;
  has_poc: boolean;
  has_baseline: boolean;
  has_evidence: boolean;
  has_secret: boolean;
  secret?: string; // plaintext inline when non-empty
}

export interface LootFacets {
  severity: Record<string, number>;
  category: Record<string, number>;
  verdict: Record<string, number>;
  total: number;
  credential_total: number;
  vuln_total: number;
}

export interface LootListResponse {
  items: LootSummary[];
  total: number;
  limit: number;
  offset: number;
  facets: LootFacets;
  severity_counts?: Record<string, number>;
}

export interface LootQueryParams {
  scope?: LootScope;
  verdict?: string;
  severity?: string;
  category?: string;
  kind?: string;
  vuln_class?: string;
  disposition?: string;
  target?: string;
  q?: string;
  manual?: "true" | "";
  has_poc?: "true" | "false" | "";
  has_secret?: "true" | "false" | "";
  days?: number;
  from?: string;
  to?: string;
  sort?: LootSort;
  limit?: number;
  offset?: number;
}

export interface LootBatchPatchBody {
  ids: number[];
  disposition?: string;
  note?: string;
  tags?: string[];
}

export interface LootBatchPatchResult {
  ok: boolean;
  updated: number;
}

export interface Loot {
  id: number;
  run_id: string;
  dedup_key: string;
  kind: string; // credential | vuln
  target: string;
  vuln_class?: string;
  title?: string;
  category?: string;
  severity: string;
  severity_source?: string; // auto | manual
  plain: string;
  fix?: string;
  evidence?: string;
  verdict: string; // verified | sealed | rejected | unverified | out_of_scope | low_value
  qualification: string;
  spend_usd: number;
  spend_known: boolean;
  reason?: string;
  occurrences: number;
  updated_at: string;
  disposition?: string;
  note?: string;
  tags?: string[];
  secret?: string;
  poc_content?: string;
  baseline_content?: string;
}

export type LootDisposition =
  "open" | "confirmed" | "reported" | "accepted" | "rejected" | "fixed" | "ignored" | "duplicate" | "sealed";

export interface RunEvent {
  run_id: string;
  seq: number;
  created_at: string;
  kind: string; // log | command | output | status | loot | note | error | egress
  text: string;
  data?: Record<string, unknown>;
}

export interface RunEgressEvent {
  id: number;
  run_id: string;
  ts: string;
  host: string;
  port: number;
  resolved_ip?: string;
  protocol?: string;
  decision: string;
  bytes: number;
  upstream_id?: string;
  error_code?: string;
  attempts?: number;
  status_code?: number;
  created_at: string;
}

// --- usage ---

export interface UsageTotals {
  days: number;
  calls: number;
  errors: number;
  input_tokens: number;
  output_tokens: number;
  cache_read_tokens: number;
  cache_write_tokens: number;
  cost_eur: number;
  avg_latency_ms: number;
}

export interface UsageSummary {
  day?: string;
  run_id?: string;
  profile_id?: number;
  profile_name?: string;
  model?: string;
  format?: string;
  calls: number;
  errors: number;
  input_tokens: number;
  output_tokens: number;
  cache_read_tokens: number;
  cache_write_tokens: number;
  cost_eur: number;
  avg_latency_ms: number;
}

export interface LLMUsage {
  id: number;
  run_id?: string;
  round?: number;
  purpose?: string;
  profile_id?: number;
  profile_name?: string;
  model?: string;
  format?: string;
  input_tokens: number;
  output_tokens: number;
  cache_read_tokens?: number;
  cache_write_tokens?: number;
  latency_ms: number;
  status: string; // ok | error
  error_class?: string;
  created_at: string;
}

// --- settings ---

export interface EgressSettings {
  mode: "direct" | "proxy" | "pool" | "blocked";
  rotate_mode: "off" | "interval" | "per_request" | "sticky";
  rotate_interval_sec: number;
  skip_unhealthy: boolean;
  private_proxy?: string;
  global_proxy?: string;
}

export interface PublicEgress {
  mode: string;
  rotate_mode: string;
  rotate_interval_sec: number;
  skip_unhealthy: boolean;
  private_proxy_set: boolean;
  private_proxy_hint?: string;
  global_proxy_set: boolean;
  global_proxy_hint?: string;
}

export interface WebSearchSettings {
  enabled: boolean;
  provider: "ddgs" | "brave-free" | "tavily" | "keenable";
  brave_key?: string;
  tavily_key?: string;
  keenable_key?: string;
  keenable_title?: string;
  proxy?: string;
}

export interface PublicWebSearch {
  enabled: boolean;
  provider: string;
  brave_key_set: boolean;
  brave_key_hint?: string;
  tavily_key_set: boolean;
  tavily_key_hint?: string;
  keenable_key_set: boolean;
  keenable_key_hint?: string;
  keenable_title?: string;
  proxy_set: boolean;
  proxy_hint?: string;
}

export interface IntelSettings {
  web_search: WebSearchSettings;
  shodan: { enabled: boolean; api_key?: string; proxy?: string };
  fofa: { enabled: boolean; email?: string; api_key?: string; proxy?: string };
}

export interface PublicIntel {
  web_search: PublicWebSearch;
  shodan: { enabled: boolean; api_key_set: boolean; api_key_hint?: string; proxy_set: boolean; proxy_hint?: string };
  fofa: {
    enabled: boolean;
    email?: string;
    api_key_set: boolean;
    api_key_hint?: string;
    proxy_set: boolean;
    proxy_hint?: string;
  };
}

export interface AutoscaleSettings {
  mode: "off" | "queue_only" | "pressure_aware";
  max_concurrent_runs: number;
  min_concurrent_runs: number;
  max_concurrent_cap: number;
  pressure_cpu_high: number;
  pressure_mem_high: number;
  pressure_disk_high: number;
  target_lease_enabled: boolean;
}

export interface RetentionSettings {
  usage_days: number;
  events_days: number;
  egress_days: number;
  run_days: number;
  disk_soft_percent?: number;
  disk_hard_percent?: number;
  session_compress_days?: number;
  http_keep_days?: number;
}

export interface NotifySettings {
  enabled: boolean;
  public_base_url?: string;
  digest_interval_min: number;
  summary_max_runes: number;
}

export interface LLMPoolSettings {
  enabled: boolean;
  bind_fallback: boolean;
  breaker_after: number;
  cooldown_sec: number;
}

export interface DefaultsSettings {
  max_rounds: number;
  max_duration_sec: number;
}

export interface AgentsSettings {
  autonomy_mode: string;
  chat_profile_id: number;
  supervisor_profile_id: number;
  auto_launch_enabled: boolean;
  strict_supervisor_dispatch: boolean;
  auto_approve_max_concurrent_runs: number;
  supervisor_auto_reply: boolean;
  soul_overrides: string;
  bot_max_steps: number;
  bot_turn_timeout_sec: number;
  patrol_minutes: number;
  patrol_stale_minutes: number;
  patrol_backoff_minutes: number;
  patrol_backoff_cap_minutes: number;
  knowledge_retrieval: boolean;
  auto_model_select: boolean;
  stagnation_no_progress_min?: number;
  stagnation_hard_exit_min?: number;
  stagnation_nudge_min?: number;
  sandbox_stall_timeouts?: number;
  sandbox_stall_window_min?: number;
  sandbox_error_burst?: number;
}

export interface PublicSettings {
  egress: PublicEgress;
  intel: PublicIntel;
  autoscale: AutoscaleSettings;
  retention: RetentionSettings;
  notify: NotifySettings;
  llm_pool: LLMPoolSettings;
  defaults: DefaultsSettings;
  agents?: AgentsSettings;
  llm_retry?: RetryPolicy;
}

export interface EgressStatus {
  pushed: boolean;
  last_push_at?: string;
  last_error?: string;
}

export interface NotifyMeta {
  enabled: boolean;
  digest_interval_min: number;
  summary_max_runes: number;
  public_base_url?: string;
}

export interface SettingsResponse {
  settings: PublicSettings;
  egress: EgressStatus;
  retry: RetryPolicy;
  notify: NotifyMeta;
}

export interface IntelTestResult {
  ok: boolean;
  message?: string;
  error?: string;
}

export type ProxyTestResult = { ok: boolean; latency_ms?: number; egress_ip?: string; error?: string };

export interface ProxyEntry {
  id: number;
  label: string;
  address_hint: string;
  enabled: boolean;
  last_check_at?: string;
  last_check_ok?: boolean;
  last_check_error?: string;
  latency_ms?: number;
  egress_ip?: string;
  created_at: string;
  updated_at: string;
}

export interface ProxyCheckResult {
  id: number;
  ok: boolean;
  latency_ms?: number;
  egress_ip?: string;
  error?: string;
}

// --- notify ---

export interface NotifyKindMeta {
  kind: string;
  label: string;
  secret_keys: string[];
  destination_keys: string[];
  default_rate_per_min: number;
}

export interface NotifyFilter {
  events?: string[];
  min_verdict?: string;
}

export interface NotifyChannel {
  id: number;
  name: string;
  kind: string;
  config: Record<string, unknown>;
  mode: "realtime" | "digest";
  enabled: boolean;
  rate_per_min: number;
  filter: NotifyFilter;
  revision: string;
  created_at: string;
  updated_at: string;
}

export interface NotifyChannelInput {
  name: string;
  kind: string;
  config: Record<string, unknown>;
  mode?: "realtime" | "digest";
  enabled?: boolean;
  rate_per_min?: number;
  filter?: NotifyFilter;
}

export interface NotifyDelivery {
  id: number;
  channel_id: number;
  channel_name?: string;
  run_id?: string;
  kind?: string;
  title?: string;
  summary?: string;
  status: string;
  attempts: number;
  last_error?: string;
  created_at: string;
  sent_at?: string;
}

export interface NotifyStats {
  channels: number;
  channels_on: number;
  sent_today: number;
  pending: number;
  failed: number;
}

export interface NotifyMetaResponse {
  kinds: NotifyKindMeta[];
  stats: NotifyStats;
  global: NotifyMeta;
}

// --- system ---

export interface HostSample {
  ts: number;
  cpu_percent: number;
  cpu_ema: number;
  cpu_count: number;
  load1: number;
  load5: number;
  load15: number;
  mem_total_bytes: number;
  mem_available_bytes: number;
  mem_used_bytes: number;
  mem_percent: number;
  mem_ema: number;
  disk_total_bytes: number;
  disk_free_bytes: number;
  disk_percent: number;
}

export interface SchedulerInfo {
  running: number;
  queued: number;
  max_concurrent: number;
  mode: string;
  paused: boolean;
  paused_reason?: string;
  active_run_ids?: string[];
  queue_run_ids?: string[];
  cooling_profiles?: number[];
}

export interface ContainerMetric {
  id: string;
  name: string;
  task_id?: string;
  component?: string;
  state: string;
  cpu_percent: number;
  mem_bytes: number;
  mem_limit: number;
  mem_percent: number;
  pids: number;
}

export interface RunnerView {
  ok: boolean;
  docker: boolean;
  version?: string;
  host_cpu_cores?: number;
  host_mem_total_bytes?: number;
  worker_memory_mb?: number;
  managed_containers: number;
  running_workers: number;
  running_proxies: number;
  total_cpu_percent: number;
  total_mem_bytes: number;
  containers: ContainerMetric[];
  updated_at: number;
}

export interface SandboxHealth {
  run_isolation?: string;
  lease_protocol?: number;
  ok: boolean;
  docker: boolean;
  workers: number;
  version?: string;
}

export interface MetricsSnapshot {
  timestamp: number;
  host: HostSample;
  history: HostSample[];
  runner?: RunnerView;
  runner_error?: string;
  scheduler: SchedulerInfo;
  sandbox?: SandboxHealth;
}

export interface SandboxResponse {
  configured: boolean;
  health?: SandboxHealth;
  error?: string;
  egress?: EgressStatus;
}

export interface AuditEntry {
  id: number;
  ts: string;
  actor: string;
  action: string;
  target?: string;
  detail?: string;
}

export interface HealthResponse {
  ok: boolean;
  service: string;
  time: string;
  version?: string;
  auth_enabled: boolean;
  runner?: Record<string, unknown>;
  runner_error?: string;
  queue?: {
    running: number;
    queued: number;
    max_concurrent: number;
    paused: boolean;
    paused_reason?: string;
  };
}

export interface AuthStatus {
  auth_enabled: boolean;
  initialized: boolean;
  active_sessions?: number;
}

export interface LoginResponse {
  token: string;
  expires_at: string;
  username?: string;
}

export interface AuthMe {
  username: string;
  role: string;
  auth_enabled: boolean;
  session_id?: string;
  expires_at?: string;
}

// --- bots, chat, items, supervisor ---

export interface BotInfo {
  id: string;
  name: string;
  title: string;
  role_template: "chief" | "recon" | "vuln" | "intel" | "report" | "custom" | string;
  soul: string;
  model_profile_id: number;
  is_chief: boolean;
  enabled: boolean;
  autonomy: "bounded" | "supervised" | string;
  max_concurrent_runs: number;
  public_launch_requires_approval: boolean;
  state: "idle" | "thinking" | string;
  last_summary?: string;
  last_error?: string;
  turns_total: number;
  home_chat_id?: string;
  created_by?: string;
  created_at: string;
  updated_at: string;
  pending_wakeups: number;
  active_runs: number;
  needs_you_items: number;
}

export interface BotTemplate {
  role_template: string;
  title: string;
  description: string;
  soul: string;
  max_concurrent_runs: number;
  public_launch_requires_approval: boolean;
  autonomy: string;
}

export interface CreateBotInput {
  name: string;
  title: string;
  role_template: string;
  soul?: string;
  model_profile_id?: number;
  max_concurrent_runs?: number;
  public_launch_requires_approval?: boolean;
  autonomy?: string;
}

export type UpdateBotPatch = Partial<{
  title: string;
  soul: string;
  model_profile_id: number;
  enabled: boolean;
  autonomy: string;
  max_concurrent_runs: number;
  public_launch_requires_approval: boolean;
}>;

export interface BotMail {
  id: number;
  from_bot: string;
  to_bot: string;
  kind: string; // handoff | question | reply | report
  item_id?: string;
  body: string;
  refs: string[];
  hops: number;
  requires_action: boolean;
  status: string;
  created_at: string;
  done_at?: string;
}

export interface AgentMemory {
  id: number;
  agent: string;
  fact: string;
  source?: string;
  created_at: string;
}

export interface ChatInfo {
  id: string;
  kind: "home" | "chat" | string;
  title: string;
  bot_id?: string;
  parent_id?: string;
  closed_at?: string;
  last_activity_at: string;
  created_at: string;
}

export interface ChatToolCall {
  name: string;
  arguments?: string;
}

export interface AttachmentRef {
  name: string;
  mime: string;
  size: number;
  url: string;
  is_image: boolean;
  text?: string;
}

export interface ChatMessageMeta {
  runs?: string[];
  attachments?: AttachmentRef[];
}

export interface ChatMessage {
  id: number;
  chat_id: string;
  turn_id?: string;
  bot_id?: string;
  role: "user" | "assistant" | string;
  author: "operator" | "bot" | "chat" | "supervisor" | string;
  text: string;
  tool_calls?: ChatToolCall[] | unknown;
  refs?: ChatMessageMeta | unknown;
  created_at: string;
}

export interface GroupChatView {
  id: string;
  kind: "group" | string;
  title: string;
  bot_ids: string[];
  last_text?: string;
  updated_at: string;
}

export interface ItemQuestion {
  text: string;
  options?: string[];
  recommended?: number; // 1-based
  answer?: string;
  answered_by?: string;
  action?: string; // e.g. "launch_run" | "create_bot"
}

export type AgentItemStatus = "planned" | "in_progress" | "waiting" | "needs_you" | "done" | "canceled";

export interface AgentItem {
  id: string;
  number: number;
  chat_id?: string;
  bot_id?: string;
  origin_bot?: string;
  handoff_count?: number;
  title: string;
  done_means?: string;
  status: AgentItemStatus;
  kind: "goal" | "decision" | string;
  question: ItemQuestion;
  links: string[];
  origin: string;
  note?: string;
  version: number;
  last_activity_at: string;
  created_at: string;
  closed_at?: string;
}

export interface AgentItemEvent {
  id: number;
  kind: string;
  actor: string;
  body: string;
  created_at: string;
}

export interface SupervisorStatus {
  state: "idle" | "thinking" | string;
  last_summary?: string;
  last_error?: string;
  last_turn_at?: string;
  turns_total: number;
  pending_wakeups: number;
  recent_decisions: string[];
}

export interface SupervisorWakeup {
  id: number;
  kind: string;
  status: string;
  created_at: string;
  payload: unknown;
}

export interface ActivityItem {
  id: string;
  bot_id: string;
  bot_name: string;
  kind: string;
  summary: string;
  detail: string;
  run_id?: string;
  item_id?: string;
  created_at: string;
}

export interface ActivityResponse {
  items: ActivityItem[];
  count: number;
  autonomy_mode: string;
}

// --- Findings severity & category policy ---

export interface SeverityLevelSpec {
  key: string;
  label: string;
  criteria: string;
  cvss_min: number;
  cvss_max: number;
}

export interface SeverityCategorySpec {
  key: string;
  label: string;
  group: string;
  vuln_classes: string[];
  default_severity: string;
  enabled: boolean;
}

export interface FindingsPolicy {
  preset: string;
  levels: SeverityLevelSpec[];
  categories: SeverityCategorySpec[];
}

export interface SkillSummary {
  name: string;
  description: string;
  group: string;
  enabled: boolean;
  origin: string;
  size_bytes: number;
  file_count: number;
}

export interface AssetItem {
  id: number;
  type: string;
  domain?: string;
  root_domain?: string;
  ip?: string;
  port?: number;
  url?: string;
  service_name?: string;
  service_type?: string;
  app_name?: string;
  method?: string;
  status_code?: number;
  content_length?: number;
  page_title?: string;
  icp?: string;
  technologies?: string[];
  triage_category?: string;
  triage_score: number;
  triage_reason?: string;
  triage_status?: string;
  notes?: string;
  tags?: string[];
  run_id?: string;
  source: string;
  last_seen: string;
}

export interface HttpRecord {
  id: number;
  run_id?: string;
  ts: string;
  method: string;
  url: string;
  host: string;
  status_code: number;
  req_headers?: string;
  req_body?: string;
  resp_headers?: string;
  resp_body?: string;
  resp_body_truncated?: boolean;
  content_type?: string;
  bytes_out: number;
  bytes_in: number;
  duration_ms: number;
  source: string;
}

// --- credentials ---

export type CredentialStatus = "live" | "invalid" | "unverified" | "error";

export type CredentialStatusClass =
  | "live_callable"
  | "live"
  | "region_blocked"
  | "rate_limited"
  | "quota_limited"
  | "permission_403"
  | "unverified"
  | "network_error"
  | "proxy_blocked"
  | "server_error"
  | "revoked"
  | "oauth_revoked"
  | "billing_depleted"
  | "malformed_secret"
  | "incomplete_pair"
  | "unsupported_verifier";

export type CredentialGroup = "available" | "pending" | "dead";

export type CredentialCategory = "llm_key" | "cloud_iam" | "oauth_identity" | "dev_platform" | "app_saas" | "other";

export interface CredentialItem {
  status_class?: string;
  http_status?: number;
  category?: string;
  identity_hint?: string;
  id: number;
  secret: string;
  kind: string;
  provider: string;
  base_url?: string;
  source_url?: string;
  source_path?: string;
  run_id?: string;
  item_id?: string;
  bot_id?: string;
  source_kind: string;
  status: CredentialStatus;
  status_detail?: string;
  model_callable?: boolean;
  spend_usd?: number;
  spend_known?: boolean;
  last_checked_at?: string;
  created_at: string;
  updated_at: string;
}

export interface CredentialsQuery {
  status?: string;
  statusClass?: string;
  group?: string;
  category?: string;
  provider?: string;
  httpStatus?: number;
  q?: string;
  limit?: number;
  offset?: number;
}

export interface CredentialGroupCounts {
  available: number;
  pending: number;
  dead: number;
}

export interface CredentialsResponse {
  items: CredentialItem[];
  total?: number;
  counts?: Record<string, number>;
  class_counts?: Record<string, number>;
  group_counts?: CredentialGroupCounts;
  category_counts?: Record<string, number>;
  provider_counts?: Record<string, number>;
  limit?: number;
  offset?: number;
}

export interface CreateCredentialInput {
  secret: string;
  provider?: string;
  base_url?: string;
  kind?: string;
  source_url?: string;
}

// --- run files ---

export type RunFileTier = "L1" | "L2" | "L3";

export interface RunFileEntry {
  path: string;
  name: string;
  size: number;
  mtime: string;
  tier: RunFileTier;
  kind: string;
  is_text: boolean;
  source_url?: string;
  cleaned?: boolean;
}

export interface RunFileContent {
  path: string;
  content: string;
  truncated: boolean;
  size: number;
  is_archive_member?: boolean;
}

// --- storage tiers & guard ---

export interface StorageStats {
  disk_total_bytes: number;
  disk_free_bytes: number;
  disk_used_percent: number;
  soft_percent: number;
  hard_percent: number;
  tiers: {
    l0_db_bytes: number;
    l1_archive_bytes: number;
    l2_work_bytes: number;
    l3_large_bytes: number;
    events_db_bytes: number;
  };
  protected_summary: {
    credentials_count: number;
    loot_count: number;
    poc_archived_count: number;
    reports_archived_count: number;
    sessions_archives: number;
  };
  last_guard?: {
    at: string;
    freed_bytes: number;
    compressed_files: number;
    cleaned_files: number;
    dedup_files: number;
    note: string;
  };
}

export interface StorageGuardResult {
  ok: boolean;
  freed_bytes: number;
  compressed_files: number;
  cleaned_files: number;
  note: string;
}
