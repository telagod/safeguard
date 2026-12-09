use std::collections::{HashMap, VecDeque};
use std::sync::atomic::{AtomicBool, AtomicU64, Ordering};
use std::sync::{Arc, Mutex};
use std::time::{Duration, Instant, SystemTime, UNIX_EPOCH};

use dashmap::DashMap;
use reqwest::Client;
use safeguard_core::asset::{AssetInput, AssetKind, AssetProps, Collection};
use safeguard_core::config::AppConfig;
use safeguard_core::exploration::ServerEvent;
use safeguard_guard::GuardEngine;
use safeguard_llm::client::ProfileConfig;
use safeguard_llm::{
    BreakerState, DynProvider, ErrorRule, FailoverPool, HealthRegistry, HttpLlmProvider,
    PoolMember, normalize_rules, parse_extra_body, parse_extra_headers, parse_input_modalities,
    parse_reasoning_efforts,
};
use safeguard_storage::Storage;
use safeguard_storage::assets::{BatchUpsertOptions, BatchUpsertReport};
use safeguard_storage::llm::LlmHealthRow;
use safeguard_agent::ExplorationEngine;
use safeguard_agent::runner::LiveConvStep;
use safeguard_notify::NotifyDispatcher;
use safeguard_traffic::TrafficProxyHandle;
use tokio::sync::{Notify, Semaphore, broadcast, watch};

use crate::auth::{AUTH_EPOCH_KEY, AUTH_PASS_KEY, generate_random_token, load_or_create_jwt_key};
use crate::logs::LogHub;
use crate::sweeper::{EvolutionJobTracker, FunnelSweeper};
use crate::updater::UpdateManager;

pub const SETTING_GLOBAL_RETRY_RULES: &str = "llm.global_error_rules";
pub const CONV_SHUTDOWN_INTERRUPTED_PREFIX: &str = "⚠️ 服务重启导致本轮执行中断";

static NEXT_CONV_RUN_ID: AtomicU64 = AtomicU64::new(1);

pub fn next_conv_run_id() -> u64 {
    NEXT_CONV_RUN_ID.fetch_add(1, Ordering::Relaxed)
}

const LOGIN_WINDOW_SECS: i64 = 300;
const LOGIN_MAX_FAILURES: usize = 10;
const LOGIN_MAX_TRACKED_KEYS: usize = 4096;
const SSE_TICKET_TTL_SECS: u64 = 60;
const SSE_TICKET_MAX_PENDING: usize = 1024;

pub struct LoginRateLimiter {
    failures: Mutex<HashMap<String, VecDeque<i64>>>,
}

impl Default for LoginRateLimiter {
    fn default() -> Self {
        Self::new()
    }
}

impl LoginRateLimiter {
    pub fn new() -> Self {
        Self {
            failures: Mutex::new(HashMap::new()),
        }
    }

    fn now_secs() -> i64 {
        SystemTime::now()
            .duration_since(UNIX_EPOCH)
            .map(|d| d.as_secs() as i64)
            .unwrap_or(0)
    }

    fn prune_queue(q: &mut VecDeque<i64>, now: i64) {
        let cutoff = now - LOGIN_WINDOW_SECS;
        while q.front().is_some_and(|&ts| ts < cutoff) {
            q.pop_front();
        }
    }

    fn prune_map(map: &mut HashMap<String, VecDeque<i64>>, now: i64) {
        map.retain(|_, q| {
            Self::prune_queue(q, now);
            !q.is_empty()
        });
        if map.len() > LOGIN_MAX_TRACKED_KEYS {
            let overflow = map.len() - LOGIN_MAX_TRACKED_KEYS;
            let keys: Vec<String> = map.keys().take(overflow).cloned().collect();
            for k in keys {
                map.remove(&k);
            }
        }
    }

    pub fn check_allowed(&self, key: &str) -> bool {
        let now = Self::now_secs();
        let mut map = self.failures.lock().unwrap_or_else(|e| e.into_inner());
        if let Some(q) = map.get_mut(key) {
            Self::prune_queue(q, now);
            q.len() < LOGIN_MAX_FAILURES
        } else {
            true
        }
    }

    pub fn record_failure(&self, key: &str) {
        let now = Self::now_secs();
        let mut map = self.failures.lock().unwrap_or_else(|e| e.into_inner());
        if map.len() >= LOGIN_MAX_TRACKED_KEYS {
            Self::prune_map(&mut map, now);
        }
        let q = map.entry(key.to_string()).or_default();
        Self::prune_queue(q, now);
        q.push_back(now);
    }

    pub fn reset(&self, key: &str) {
        let mut map = self.failures.lock().unwrap_or_else(|e| e.into_inner());
        map.remove(key);
    }
}

fn is_loopback_listen_addr(addr: &str) -> bool {
    let trimmed = addr.trim();
    if let Ok(sock) = trimmed.parse::<std::net::SocketAddr>() {
        return sock.ip().is_loopback();
    }
    let host = trimmed
        .rsplit_once(':')
        .map(|(h, _)| h)
        .unwrap_or(trimmed)
        .trim_matches(|c| c == '[' || c == ']');
    host.eq_ignore_ascii_case("localhost") || host == "127.0.0.1" || host == "::1"
}

#[derive(Clone)]
pub struct ActiveConversationRun {
    pub run_id: u64,
    pub conversation_id: i64,
    pub task_id: Option<i64>,
    pub agent_key: String,
    pub started_at: i64,
    pub user_content: String,
    pub steps: Arc<Mutex<Vec<LiveConvStep>>>,
    pub cancel_tx: watch::Sender<bool>,
    pub shutdown_interrupted: Arc<AtomicBool>,
    pub persisted: Arc<AtomicBool>,
    pub done_notify: Arc<Notify>,
}

pub fn live_steps_to_tool_traces(steps: &[LiveConvStep]) -> Vec<serde_json::Value> {
    use std::collections::{HashMap, HashSet};

    let mut selected: Vec<&LiveConvStep> = steps
        .iter()
        .filter(|s| matches!(s.phase.as_str(), "tool_done" | "tool_result" | "handoff_done"))
        .collect();
    if selected.is_empty() {
        selected = steps
            .iter()
            .filter(|s| !s.tool.is_empty() && s.phase != "thinking")
            .collect();
    }

    let step_to_json = |s: &LiveConvStep, children: Vec<serde_json::Value>| -> serde_json::Value {
        let mut obj = serde_json::json!({
            "span_id": s.call_id,
            "parent_span_id": s.parent_call_id,
            "agent_key": s.agent_key,
            "agent_name": s.agent_name,
            "tool": if s.phase == "handoff_done" || s.phase == "handoff_start" {
                "handoff".to_string()
            } else {
                s.tool.clone()
            },
            "input_preview": s.input_preview,
            "output_preview": if s.output_preview.is_empty() {
                s.summary.clone()
            } else {
                s.output_preview.clone()
            },
            "is_error": s.is_error,
            "duration_ms": s.duration_ms,
        });
        if !children.is_empty() {
            obj["children"] = serde_json::Value::Array(children);
        }
        obj
    };

    let handoff_ids: HashSet<&str> = selected
        .iter()
        .filter(|s| (s.phase == "handoff_done" || s.phase == "handoff_start") && !s.call_id.is_empty())
        .map(|s| s.call_id.as_str())
        .collect();

    if handoff_ids.is_empty() {
        return selected.into_iter().map(|s| step_to_json(s, Vec::new())).collect();
    }

    let mut handoff_children: HashMap<&str, Vec<serde_json::Value>> = HashMap::new();
    let mut root_outer_ids: HashSet<&str> = HashSet::new();
    for s in &selected {
        if s.phase != "handoff_done" && s.phase != "handoff_start" {
            if !s.parent_call_id.is_empty() && handoff_ids.contains(s.parent_call_id.as_str()) {
                handoff_children
                    .entry(s.parent_call_id.as_str())
                    .or_default()
                    .push(step_to_json(s, Vec::new()));
            } else if !s.call_id.is_empty() {
                root_outer_ids.insert(s.call_id.as_str());
            }
        }
    }

    let mut outer_handoffs: HashMap<&str, Vec<serde_json::Value>> = HashMap::new();
    let mut unattached_handoffs: Vec<serde_json::Value> = Vec::new();
    for s in &selected {
        if s.phase == "handoff_done" || s.phase == "handoff_start" {
            let children = if s.call_id.is_empty() {
                Vec::new()
            } else {
                handoff_children.remove(s.call_id.as_str()).unwrap_or_default()
            };
            let h_val = step_to_json(s, children);
            if !s.parent_call_id.is_empty() && root_outer_ids.contains(s.parent_call_id.as_str()) {
                outer_handoffs
                    .entry(s.parent_call_id.as_str())
                    .or_default()
                    .push(h_val);
            } else {
                unattached_handoffs.push(h_val);
            }
        }
    }

    let mut out = Vec::new();
    for s in &selected {
        if s.phase != "handoff_done" && s.phase != "handoff_start" {
            if !s.parent_call_id.is_empty() && handoff_ids.contains(s.parent_call_id.as_str()) {
                continue;
            }
            let children = if s.call_id.is_empty() {
                Vec::new()
            } else {
                outer_handoffs.remove(s.call_id.as_str()).unwrap_or_default()
            };
            out.push(step_to_json(s, children));
        }
    }
    out.extend(unattached_handoffs);
    out
}

pub fn build_shutdown_interrupted_reply(
    started_at_ms: i64,
    steps: &[LiveConvStep],
    tool_traces_count: usize,
    partial_text: &str,
) -> String {
    let now_ms = SystemTime::now()
        .duration_since(UNIX_EPOCH)
        .map(|d| d.as_millis() as i64)
        .unwrap_or(started_at_ms);
    let elapsed_secs = (now_ms - started_at_ms).max(0) / 1000;
    let step_done_count = steps
        .iter()
        .filter(|s| matches!(s.phase.as_str(), "tool_done" | "tool_result" | "handoff_done"))
        .count();
    let completed_steps = tool_traces_count.max(step_done_count);

    let mut out = format!(
        "{CONV_SHUTDOWN_INTERRUPTED_PREFIX}（已运行 {elapsed_secs}s，完成 {completed_steps} 项步骤，可点击下方「继续未完成任务」接着执行）。"
    );

    let clean_partial = partial_text.trim();
    if !clean_partial.is_empty() && !clean_partial.starts_with("已按指令停止本轮执行") {
        out.push_str("\n\n**中断前已有输出：**\n");
        out.push_str(clean_partial);
    } else {
        let mut recent: Vec<String> = steps
            .iter()
            .filter(|s| {
                matches!(
                    s.phase.as_str(),
                    "tool_done" | "tool_result" | "handoff_start" | "handoff_done"
                )
            })
            .map(|s| s.summary.trim().to_string())
            .filter(|s| !s.is_empty())
            .collect();
        if recent.len() > 6 {
            recent.drain(..recent.len() - 6);
        }
        if !recent.is_empty() {
            out.push_str("\n\n**中断前最近进展：**\n");
            for item in recent {
                out.push_str("- ");
                out.push_str(&item);
                out.push('\n');
            }
            if out.ends_with('\n') {
                out.pop();
            }
        }
    }
    out
}

impl ActiveConversationRun {
    pub fn snapshot(&self) -> ActiveConversationRunSnapshot {
        let steps = self
            .steps
            .lock()
            .map(|g| g.clone())
            .unwrap_or_default();
        ActiveConversationRunSnapshot {
            conversation_id: self.conversation_id,
            agent_key: self.agent_key.clone(),
            started_at: self.started_at,
            user_content: self.user_content.clone(),
            steps,
        }
    }
}

#[derive(Clone, serde::Serialize)]
pub struct ActiveConversationRunSnapshot {
    pub conversation_id: i64,
    pub agent_key: String,
    pub started_at: i64,
    pub user_content: String,
    pub steps: Vec<LiveConvStep>,
}

#[derive(Clone)]
pub struct AppState {
    pub cfg: AppConfig,
    pub storage: Arc<Storage>,
    pub guard: Arc<GuardEngine>,
    pub engine: Arc<ExplorationEngine>,
    pub health: Arc<HealthRegistry>,
    pub notify: Arc<NotifyDispatcher>,
    pub logs: Arc<LogHub>,
    pub login_limiter: Arc<LoginRateLimiter>,
    pub http_client: Client,
    pub proxy_handle: Arc<Mutex<Option<Arc<TrafficProxyHandle>>>>,
    pub jwt_key: Arc<Vec<u8>>,
    pub token_epoch: Arc<AtomicU64>,
    pub sse_tickets: Arc<DashMap<String, Instant>>,
    pub argon2_sem: Arc<Semaphore>,
    pub init_bootstrap_token: Option<String>,
    pub scheduled_job_locks: Arc<DashMap<i64, ()>>,
    pub conv_runs: Arc<DashMap<i64, ActiveConversationRun>>,
    pub events: broadcast::Sender<ServerEvent>,
    pub summary_cache: Arc<Mutex<Option<(Instant, serde_json::Value)>>>,
    pub sweeper: Arc<FunnelSweeper>,
    pub evo_job: Arc<EvolutionJobTracker>,
    pub report_jobs: Arc<crate::jobs::ReportJobManager>,
    pub updater: Arc<UpdateManager>,
}

impl AppState {
    pub fn init(cfg: AppConfig) -> Result<Self, String> {
        let storage = Arc::new(
            Storage::open(&cfg.data_dir, cfg.db_cache_mb, cfg.max_traffic_mb)
                .map_err(|e| format!("open storage: {e}"))?,
        );

        let jwt_key = Arc::new(
            load_or_create_jwt_key(&cfg.data_dir)
                .map_err(|e| format!("jwt key: {e}"))?,
        );
        let initial_epoch = storage
            .get_setting(AUTH_EPOCH_KEY)
            .ok()
            .flatten()
            .and_then(|s| s.trim().parse::<u64>().ok())
            .unwrap_or(0);
        let token_epoch = Arc::new(AtomicU64::new(initial_epoch));

        let admin_initialized = storage
            .get_setting(AUTH_PASS_KEY)
            .ok()
            .flatten()
            .is_some_and(|s| !s.is_empty());
        let env_init_token = std::env::var("SAFEGUARD_INIT_TOKEN")
            .ok()
            .map(|s| s.trim().to_string())
            .filter(|s| !s.is_empty());
        let allow_open_init = std::env::var("SAFEGUARD_ALLOW_OPEN_INIT")
            .ok()
            .is_some_and(|v| matches!(v.trim().to_ascii_lowercase().as_str(), "1" | "true" | "yes"));
        let init_bootstrap_token = if let Some(tok) = env_init_token {
            Some(tok)
        } else if !admin_initialized && !is_loopback_listen_addr(&cfg.addr) && !allow_open_init {
            generate_random_token(24).ok()
        } else {
            None
        };

        let (events, _) = broadcast::channel(512);
        let guard = Arc::new(
            GuardEngine::new(storage.clone(), Some(events.clone()))
                .map_err(|e| format!("init guard: {e}"))?,
        );

        let st_persist = storage.clone();
        let persist = Arc::new(move |id: i64, st: BreakerState| {
            let _ = st_persist.upsert_llm_health(&LlmHealthRow {
                profile_id: id,
                fails: st.fails,
                trips: st.trips,
                open_until: st.open_until,
                last_error: st.last_error,
                last_at: st.last_at,
            });
        });
        let st_forget = storage.clone();
        let forget = Arc::new(move |id: i64| {
            let _ = st_forget.delete_llm_health(id);
        });
        let health = Arc::new(HealthRegistry::new(Some(persist), Some(forget)));
        if let Ok(rows) = storage.list_llm_health() {
            for r in rows {
                health.restore(
                    r.profile_id,
                    BreakerState {
                        fails: r.fails,
                        trips: r.trips,
                        open_until: r.open_until,
                        last_error: r.last_error,
                        last_at: r.last_at,
                    },
                );
            }
        }

        let engine = Arc::new(ExplorationEngine::new(
            storage.clone(),
            guard.clone(),
            cfg.data_dir.clone(),
            cfg.skill_dir.clone(),
            Some(events.clone()),
        ));
        engine.bind_weak();

        let http_client = Client::builder()
            .timeout(Duration::from_secs(30))
            .build()
            .map_err(|e| format!("http client: {e}"))?;

        let notify = Arc::new(NotifyDispatcher::new(storage.clone()));
        let logs = Arc::new(LogHub::new());
        let login_limiter = Arc::new(LoginRateLimiter::new());
        let sweeper = Arc::new(FunnelSweeper::new());
        let evo_job = Arc::new(EvolutionJobTracker::load_or_new(&storage));
        let report_jobs = Arc::new(crate::jobs::ReportJobManager::new());
        let updater = Arc::new(UpdateManager::new(storage.clone()));
        logs.push("info", "safeguard::server", "AppState initialized");
        let state = Self {
            cfg,
            storage,
            guard,
            engine,
            health,
            notify,
            logs,
            login_limiter,
            http_client,
            proxy_handle: Arc::new(Mutex::new(None)),
            jwt_key,
            token_epoch,
            sse_tickets: Arc::new(DashMap::new()),
            argon2_sem: Arc::new(Semaphore::new(4)),
            init_bootstrap_token,
            scheduled_job_locks: Arc::new(DashMap::new()),
            conv_runs: Arc::new(DashMap::new()),
            events,
            summary_cache: Arc::new(Mutex::new(None)),
            sweeper,
            evo_job,
            report_jobs,
            updater,
        };
        state.rebuild_llm_pool();
        state.sync_guard_judge_from_settings();
        let _ = state.apply_runtime_settings();
        Ok(state)
    }

    pub fn current_token_epoch(&self) -> u64 {
        self.token_epoch.load(Ordering::Acquire)
    }

    pub fn bump_token_epoch(&self) -> Result<u64, String> {
        let next = self.token_epoch.fetch_add(1, Ordering::AcqRel) + 1;
        self.storage
            .set_setting(AUTH_EPOCH_KEY, &next.to_string())
            .map_err(|e| e.to_string())?;
        self.sse_tickets.clear();
        Ok(next)
    }

    pub fn issue_sse_ticket(&self) -> Result<String, String> {
        let now = Instant::now();
        let ttl = Duration::from_secs(SSE_TICKET_TTL_SECS);
        if self.sse_tickets.len() >= SSE_TICKET_MAX_PENDING {
            self.sse_tickets
                .retain(|_, issued_at| now.saturating_duration_since(*issued_at) < ttl);
            if self.sse_tickets.len() >= SSE_TICKET_MAX_PENDING {
                return Err("too many active SSE tickets".into());
            }
        }
        let ticket = generate_random_token(24)?;
        self.sse_tickets.insert(ticket.clone(), now);
        Ok(ticket)
    }

    pub fn consume_sse_ticket(&self, ticket: &str) -> bool {
        let Some((_, issued_at)) = self.sse_tickets.remove(ticket) else {
            return false;
        };
        issued_at.elapsed() <= Duration::from_secs(SSE_TICKET_TTL_SECS)
    }

    pub fn invalidate_summary_cache(&self) {
        let mut g = self.summary_cache.lock().unwrap_or_else(|e| e.into_inner());
        *g = None;
    }

    pub fn active_conv_run_snapshot(&self, conv_id: i64) -> Option<ActiveConversationRunSnapshot> {
        self.conv_runs.get(&conv_id).map(|e| e.value().snapshot())
    }

    pub async fn shutdown_active_conversations(&self) {
        self.shutdown_active_conversations_with_timeout(Duration::from_millis(2000))
            .await;
    }

    pub async fn shutdown_active_conversations_with_timeout(&self, drain_timeout: Duration) {
        let active: Vec<(i64, ActiveConversationRun)> = self
            .conv_runs
            .iter()
            .map(|e| (*e.key(), e.value().clone()))
            .collect();
        if active.is_empty() {
            return;
        }
        for (_, run) in &active {
            run.shutdown_interrupted.store(true, Ordering::Release);
            let _ = run.cancel_tx.send(true);
        }
        let deadline = Instant::now() + drain_timeout;
        while !self.conv_runs.is_empty() && Instant::now() < deadline {
            tokio::time::sleep(Duration::from_millis(40)).await;
        }
        for (conv_id, run) in active {
            if !run.persisted.swap(true, Ordering::AcqRel) {
                self.conv_runs
                    .remove_if(&conv_id, |_, v| v.run_id == run.run_id);
                let steps = run.steps.lock().map(|g| g.clone()).unwrap_or_default();
                let tc_vals = live_steps_to_tool_traces(&steps);
                let reply =
                    build_shutdown_interrupted_reply(run.started_at, &steps, tc_vals.len(), "");
                let storage = self.storage.clone();
                let task_id = run.task_id;
                let saved = tokio::task::spawn_blocking(move || {
                    storage.append_conversation_message_with_tools(
                        conv_id,
                        "assistant",
                        &reply,
                        &tc_vals,
                    )
                })
                .await;
                if let Ok(Ok(msg)) = saved {
                    let _ = self.events.send(ServerEvent::ConversationReply {
                        conversation_id: conv_id,
                        task_id,
                        message_id: msg.id,
                        ts: msg.created_at,
                    });
                }
            }
        }
    }

    pub fn attach_proxy_handle(&self, handle: Arc<TrafficProxyHandle>) {
        *self.proxy_handle.lock().unwrap_or_else(|e| e.into_inner()) = Some(handle);
        let _ = self.apply_runtime_settings();
    }

    pub fn get_bool_setting(&self, key: &str, default: bool) -> bool {
        match self.storage.get_setting(key).ok().flatten() {
            Some(v) => matches!(
                v.trim().to_ascii_lowercase().as_str(),
                "1" | "true" | "yes" | "on"
            ),
            None => default,
        }
    }

    pub fn set_bool_setting(&self, key: &str, val: bool) -> Result<(), String> {
        self.storage
            .set_setting(key, if val { "1" } else { "0" })
            .map_err(|e| e.to_string())
    }

    pub fn effective_global_proxy(&self) -> String {
        match self.storage.get_setting("global_proxy").ok().flatten() {
            Some(v) => v.trim().to_string(),
            None => self.cfg.global_proxy.clone().unwrap_or_default(),
        }
    }

    pub fn effective_default_workers(&self) -> usize {
        self.storage
            .get_setting("workers")
            .ok()
            .flatten()
            .and_then(|s| s.trim().parse::<usize>().ok())
            .filter(|&n| n > 0)
            .unwrap_or_else(|| self.cfg.max_workers.max(1))
            .clamp(1, 64)
    }

    pub fn apply_runtime_settings(&self) -> Result<(), String> {
        let gp = self.effective_global_proxy();
        let cap = self.get_bool_setting("traffic_capture", true);
        let conc_on = self.get_bool_setting("task_concurrency_enabled", false);
        let conc_limit = self
            .storage
            .get_setting("task_concurrency_limit")
            .ok()
            .flatten()
            .and_then(|s| s.trim().parse::<usize>().ok())
            .filter(|&n| n > 0)
            .unwrap_or(5);

        self.engine
            .set_global_proxy((!gp.is_empty()).then(|| gp.clone()));
        self.engine.set_traffic_capture(cap);
        self.engine
            .set_max_concurrent_tasks(if conc_on { conc_limit } else { 64 });

        let prompt_cache = self.get_bool_setting("prompt_cache_enabled", true);
        safeguard_llm::set_prompt_cache_enabled(prompt_cache);

        let planner_skip = self.get_bool_setting("planner_idle_skip", true);
        let distill = self.get_bool_setting("tool_output_distill", true);
        let dedup = self.get_bool_setting("tool_dedup_enabled", true);
        let fold_chars = self
            .storage
            .get_setting("context_fold_chars")
            .ok()
            .flatten()
            .and_then(|s| s.trim().parse::<usize>().ok())
            .filter(|&n| n >= 12_000)
            .unwrap_or(128_000);
        self.engine
            .token_opt()
            .apply(planner_skip, distill, dedup, fold_chars);

        let soft_trip = self
            .storage
            .get_setting("llm_breaker_soft_trip_after")
            .ok()
            .flatten()
            .and_then(|s| s.trim().parse::<i32>().ok())
            .unwrap_or(3)
            .clamp(1, 20);
        let cooldown_secs = self
            .storage
            .get_setting("llm_breaker_cooldown_secs")
            .ok()
            .flatten()
            .and_then(|s| s.trim().parse::<u64>().ok())
            .unwrap_or(0)
            .min(3600);
        self.health.set_policy(
            soft_trip,
            (cooldown_secs > 0).then(|| std::time::Duration::from_secs(cooldown_secs)),
        );

        if tokio::runtime::Handle::try_current().is_ok() {
            let eng = self.engine.clone();
            tokio::spawn(async move {
                eng.promote_queued().await;
            });
        }

        let handle_opt = self
            .proxy_handle
            .lock()
            .unwrap_or_else(|e| e.into_inner())
            .clone();
        if let Some(h) = handle_opt {
            h.set_upstream_proxy(Some(&gp))?;
            h.set_capture_enabled(cap);
        }

        self.rebuild_llm_pool();
        Ok(())
    }

    pub fn sync_guard_judge_from_settings(&self) {
        let enabled = self
            .storage
            .get_setting("guard.judge_enabled")
            .ok()
            .flatten()
            .as_deref()
            == Some("1");
        let prov = self.engine.provider();
        self.guard.set_judge(prov, enabled);
    }

    pub fn global_error_rules(&self) -> Vec<ErrorRule> {
        self.storage
            .get_setting(SETTING_GLOBAL_RETRY_RULES)
            .ok()
            .flatten()
            .and_then(|s| serde_json::from_str::<Vec<ErrorRule>>(&s).ok())
            .and_then(|r| normalize_rules(&r).ok())
            .unwrap_or_default()
    }

    pub fn rebuild_llm_pool(&self) {
        let Ok(profiles) = self.storage.list_llm_profiles(true) else {
            return;
        };
        let pool_enabled = self.get_bool_setting("llm_pool_enabled", true);
        let bind_fallback = self.get_bool_setting("llm_pool_bind_fallback", false);
        let global_rules = self.global_error_rules();
        let mut built: Vec<(i64, bool, PoolMember)> = Vec::new();
        for p in profiles {
            let excluded = if pool_enabled {
                p.pool_exclude && !p.is_default
            } else {
                !p.is_default
            };
            let rules = serde_json::from_str::<Vec<ErrorRule>>(&p.error_rules_json)
                .ok()
                .and_then(|r| normalize_rules(&r).ok())
                .unwrap_or_default();
            let extra_headers = parse_extra_headers(&p.extra_headers_json).unwrap_or_default();
            let extra_body = parse_extra_body(&p.extra_body_json).unwrap_or_default();
            let input_modalities = parse_input_modalities(&p.input_modalities_json)
                .unwrap_or_else(|_| vec!["text".to_string()]);
            let reasoning_efforts = parse_reasoning_efforts(&p.reasoning_efforts_json).unwrap_or_default();
            let cfg = ProfileConfig {
                id: p.id,
                name: p.name.clone(),
                format: p.format,
                base_url: p.base_url,
                proxy: p.proxy,
                model: p.model,
                api_key: p.api_key,
                rate_per_second: p.rate_per_second,
                rate_per_minute: p.rate_per_minute,
                context_window_k: p.context_window_k,
                max_tokens: p.max_tokens,
                max_tokens_field: p.max_tokens_field,
                session_header_key: p.session_header_key,
                streaming: p.streaming,
                timeout_secs: p.timeout_secs,
                temperature: p.temperature,
                reasoning_effort: p.reasoning_effort,
                prompt_cache_mode: p.prompt_cache_mode,
                extra_headers,
                extra_body,
                input_modalities,
                reasoning_efforts,
            };
            if let Ok(prov) = HttpLlmProvider::new(cfg, None) {
                let member = PoolMember {
                    profile_id: p.id,
                    name: p.name,
                    provider: Arc::new(prov),
                    rules,
                };
                built.push((p.id, excluded, member));
            }
        }
        let pool_members: Vec<PoolMember> = built
            .iter()
            .filter(|(_, excluded, _)| !*excluded)
            .map(|(_, _, m)| m.clone())
            .collect();

        let mut per_profile: Vec<(i64, DynProvider)> = Vec::with_capacity(built.len());
        for (pid, _, member) in &built {
            let mut sub = vec![member.clone()];
            if bind_fallback {
                for pm in &pool_members {
                    if pm.profile_id != *pid {
                        sub.push(pm.clone());
                    }
                }
            }
            let wrapped: DynProvider = Arc::new(FailoverPool::new(
                sub,
                self.health.clone(),
                global_rules.clone(),
            ));
            per_profile.push((*pid, wrapped));
        }
        self.engine.set_profile_providers(per_profile);
        if pool_members.is_empty() {
            self.engine.set_provider(None);
        } else {
            let pool: DynProvider = Arc::new(FailoverPool::new(
                pool_members,
                self.health.clone(),
                global_rules,
            ));
            self.engine.set_provider(Some(pool));
        }
        self.sync_guard_judge_from_settings();
    }

    pub async fn sync_fofa_to_collection(
        &self,
        query: &str,
        collection_name: &str,
        max_results: usize,
        company_id: Option<i64>,
    ) -> Result<(Collection, BatchUpsertReport), String> {
        let email = self
            .storage
            .get_setting("fofa.email")
            .ok()
            .flatten()
            .unwrap_or_default();
        let key = self
            .storage
            .get_setting("fofa.key")
            .ok()
            .flatten()
            .unwrap_or_default();
        if key.trim().is_empty() {
            return Err("FOFA API key 未配置".into());
        }

        let rows = crate::fofa::fetch_fofa_results(
            &self.http_client,
            &email,
            &key,
            query,
            max_results,
        )
        .await?;
        let col = self
            .storage
            .ensure_collection(collection_name, "fofa", query)
            .map_err(|e| e.to_string())?;

        let inputs: Vec<AssetInput> = rows
            .into_iter()
            .filter_map(|r| fofa_row_to_asset(r, company_id))
            .collect();

        let rep = self
            .storage
            .upsert_assets_batch(
                &inputs,
                &BatchUpsertOptions {
                    collection_id: Some(col.id),
                    link_parents: true,
                    ..Default::default()
                },
            )
            .map_err(|e| e.to_string())?;
        let updated_col = self
            .storage
            .ensure_collection(collection_name, "fofa", query)
            .map_err(|e| e.to_string())?;
        Ok((updated_col, rep))
    }

    pub fn read_shodan_creds(&self) -> (String, String) {
        let base_url = self
            .storage
            .get_setting("shodan.base_url")
            .ok()
            .flatten()
            .unwrap_or_default();
        let key = self
            .storage
            .get_setting("shodan.key")
            .ok()
            .flatten()
            .unwrap_or_default();
        (base_url, key)
    }

    pub async fn sync_shodan_to_collection(
        &self,
        query: &str,
        collection_name: &str,
        max_results: usize,
        company_id: Option<i64>,
    ) -> Result<(Collection, BatchUpsertReport, u64), String> {
        let (base_url, key) = self.read_shodan_creds();
        let (total, rows) = crate::shodan::fetch_shodan_search(
            &self.http_client,
            &base_url,
            &key,
            query,
            max_results,
        )
        .await?;
        let col = self
            .storage
            .ensure_collection(collection_name, "shodan", query)
            .map_err(|e| e.to_string())?;
        let inputs: Vec<AssetInput> = rows
            .iter()
            .filter_map(|r| crate::shodan::shodan_row_to_asset(r, company_id))
            .collect();
        let rep = self
            .storage
            .upsert_assets_batch(
                &inputs,
                &BatchUpsertOptions {
                    collection_id: Some(col.id),
                    link_parents: true,
                    ..Default::default()
                },
            )
            .map_err(|e| e.to_string())?;
        let updated_col = self
            .storage
            .ensure_collection(collection_name, "shodan", query)
            .map_err(|e| e.to_string())?;
        self.logs.push(
            "info",
            "safeguard::shodan",
            format!(
                "Shodan sync '{}' -> collection #{} '{}' (total={}, inserted={}, updated={})",
                query, updated_col.id, updated_col.name, total, rep.inserted, rep.updated
            ),
        );
        Ok((updated_col, rep, total))
    }

    pub async fn sync_shodan_host_to_collection(
        &self,
        ip: &str,
        collection_name: &str,
        company_id: Option<i64>,
    ) -> Result<(Collection, BatchUpsertReport, Vec<crate::shodan::ShodanRow>), String> {
        let (base_url, key) = self.read_shodan_creds();
        let rows =
            crate::shodan::fetch_shodan_host(&self.http_client, &base_url, &key, ip).await?;
        let col = self
            .storage
            .ensure_collection(collection_name, "shodan-host", ip)
            .map_err(|e| e.to_string())?;
        let inputs: Vec<AssetInput> = rows
            .iter()
            .filter_map(|r| crate::shodan::shodan_row_to_asset(r, company_id))
            .collect();
        let rep = self
            .storage
            .upsert_assets_batch(
                &inputs,
                &BatchUpsertOptions {
                    collection_id: Some(col.id),
                    link_parents: true,
                    ..Default::default()
                },
            )
            .map_err(|e| e.to_string())?;
        let updated_col = self
            .storage
            .ensure_collection(collection_name, "shodan-host", ip)
            .map_err(|e| e.to_string())?;
        self.logs.push(
            "info",
            "safeguard::shodan",
            format!(
                "Shodan host {} -> collection #{} '{}' (services={}, inserted={}, updated={})",
                ip,
                updated_col.id,
                updated_col.name,
                rows.len(),
                rep.inserted,
                rep.updated
            ),
        );
        Ok((updated_col, rep, rows))
    }
}

fn fofa_row_to_asset(r: crate::fofa::FofaRow, company_id: Option<i64>) -> Option<AssetInput> {
    let host = if !r.host.trim().is_empty() {
        r.host.trim().to_string()
    } else if !r.domain.trim().is_empty() {
        r.domain.trim().to_string()
    } else {
        r.ip.trim().to_string()
    };
    if host.is_empty() {
        return None;
    }
    let port = r.port.trim().parse::<u16>().unwrap_or(0);
    let mut props = AssetProps {
        icp: r.icp,
        service_name: r.server,
        ..Default::default()
    };
    let _ = &mut props;
    Some(AssetInput {
        kind: AssetKind::Service,
        host,
        ip: r.ip,
        port,
        proto_or_method: r.protocol,
        path: "/".into(),
        status_code: 0,
        title: r.title,
        company_id,
        props,
        ..Default::default()
    })
}
