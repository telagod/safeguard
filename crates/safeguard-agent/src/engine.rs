use std::collections::{HashMap, HashSet, VecDeque};
use std::path::PathBuf;
use std::sync::atomic::{AtomicBool, AtomicUsize, Ordering};
use std::sync::{Arc, Mutex, Weak};
use std::time::{Duration, SystemTime, UNIX_EPOCH};

use arc_swap::{ArcSwap, ArcSwapOption};
use dashmap::DashMap;
use futures_util::future::BoxFuture;
use reqwest::Client;
use safeguard_core::exploration::{EdgeRel, NodeKind, ServerEvent, Task, TaskStatus};
use safeguard_core::skills::{domains_for_asset_category, filter_skills_for_domains, load_skills};
use safeguard_core::text::truncate_utf8;
use safeguard_guard::GuardEngine;
use safeguard_llm::{ContentBlock, DynProvider, Message, Role, ToolDef};
use safeguard_storage::Storage;
use safeguard_storage::exploration::NewActivity;
use safeguard_storage::orchestration_ext::ConversationMessage;
use safeguard_storage::reports_evolution::ActionReport;
use safeguard_verifier::VerificationDispatcher;
use tokio::sync::{Notify, broadcast, mpsc, watch};
use tokio::task::JoinHandle;
use tracing::{info, warn};

use crate::capabilities::{resolve_skills_for_agent, resolve_tools_for_agent};
use crate::goals::decompose_task_goals;
use crate::process::{ProcessSupervisor, SandboxStats};
use crate::prompts::{
    agent_system_prompt_for, format_collaborator_roster, main_agent_system_prompt_for,
    planner_system_prompt_static, worker_system_prompt_for,
};
use crate::runner::{
    LiveConvStep, RunMode, RunOptions, SteerPayload, ToolTraceEntry, estimate_messages_chars,
    next_span_id, record_conv_step, run_agent_loop, run_agent_loop_with_messages,
};
use crate::shell::ShellManager;
use crate::token_opt::{
    ReadToolCache, TokenEfficiencySnapshot, TokenEfficiencyStats, TokenOptConfig,
};
use crate::tools::{
    DelegateAgentOutcome, DelegateAgentReq, EngineControl, RunCounters, TodoItem, ToolContext,
    main_agent_tool_defs, planner_tool_defs_with_mcp, worker_tool_defs_with_mcp,
};
use crate::workspace::task_workspace_root;

const MAX_DELEGATION_DEPTH: u8 = 2;

struct TaskRuntime {
    cancel_tx: watch::Sender<bool>,
    paused_tx: watch::Sender<bool>,
    planner_wake: Arc<Notify>,
    handles: Vec<JoinHandle<()>>,
}

#[derive(Debug, Clone, serde::Serialize)]
pub struct ContinueTaskOutcome {
    pub task: Task,
    pub previous_status: String,
    pub goal_id: Option<i64>,
    pub hint_id: Option<i64>,
    pub steered_workers: usize,
}

pub struct ExplorationEngine {
    storage: Arc<Storage>,
    guard: Arc<GuardEngine>,
    shells: Arc<ShellManager>,
    processes: Arc<ProcessSupervisor>,
    data_dir: PathBuf,
    provider: ArcSwapOption<DynProvider>,
    profile_providers: DashMap<i64, DynProvider>,
    http_client: Arc<ArcSwap<Client>>,
    skill_dir: PathBuf,
    proxy_addr: Arc<Mutex<Option<String>>>,
    ca_pem_path: Arc<Mutex<Option<PathBuf>>>,
    global_proxy: Arc<Mutex<Option<String>>>,
    traffic_capture: AtomicBool,
    events: Option<broadcast::Sender<ServerEvent>>,
    runtimes: Arc<DashMap<i64, TaskRuntime>>,
    starting_tasks: DashMap<i64, ()>,
    queued_tasks: Mutex<VecDeque<i64>>,
    max_concurrent_tasks: AtomicUsize,
    intent_steer: DashMap<i64, mpsc::Sender<SteerPayload>>,
    intent_cancel: DashMap<i64, watch::Sender<bool>>,
    running_workers: DashMap<i64, (i64, String)>,
    deleting_tasks: DashMap<i64, ()>,
    decomposed_tasks: DashMap<i64, ()>,
    enrich_tx: mpsc::Sender<Vec<i64>>,
    enrich_rx: Mutex<Option<mpsc::Receiver<Vec<i64>>>>,
    self_weak: Mutex<Option<Weak<Self>>>,
    token_opt: Arc<TokenOptConfig>,
    token_stats: Arc<TokenEfficiencyStats>,
    read_cache: Arc<ReadToolCache>,
    verifier: Arc<VerificationDispatcher>,
}

impl ExplorationEngine {
    pub fn new(
        storage: Arc<Storage>,
        guard: Arc<GuardEngine>,
        data_dir: PathBuf,
        skill_dir: PathBuf,
        events: Option<broadcast::Sender<ServerEvent>>,
    ) -> Self {
        let (enrich_tx, enrich_rx) = mpsc::channel::<Vec<i64>>(128);
        let processes = Arc::new(ProcessSupervisor::init());
        let shells = Arc::new(ShellManager::with_processes(processes.clone()));
        let verifier = VerificationDispatcher::spawn(storage.clone(), None, None);
        verifier.set_events(events.clone());
        let engine = Self {
            storage,
            guard,
            shells,
            processes,
            data_dir,
            provider: ArcSwapOption::empty(),
            profile_providers: DashMap::new(),
            http_client: Arc::new(ArcSwap::from_pointee(build_agent_http_client(None, None))),
            skill_dir,
            proxy_addr: Arc::new(Mutex::new(None)),
            ca_pem_path: Arc::new(Mutex::new(None)),
            global_proxy: Arc::new(Mutex::new(None)),
            traffic_capture: AtomicBool::new(true),
            events,
            runtimes: Arc::new(DashMap::new()),
            starting_tasks: DashMap::new(),
            queued_tasks: Mutex::new(VecDeque::new()),
            max_concurrent_tasks: AtomicUsize::new(4),
            intent_steer: DashMap::new(),
            intent_cancel: DashMap::new(),
            running_workers: DashMap::new(),
            deleting_tasks: DashMap::new(),
            decomposed_tasks: DashMap::new(),
            enrich_tx,
            enrich_rx: Mutex::new(Some(enrich_rx)),
            self_weak: Mutex::new(None),
            token_opt: Arc::new(TokenOptConfig::new()),
            token_stats: Arc::new(TokenEfficiencyStats::default()),
            read_cache: Arc::new(ReadToolCache::new()),
            verifier,
        };
        engine.ensure_enricher_started();
        engine
    }

    pub fn verifier(&self) -> Arc<VerificationDispatcher> {
        self.verifier.clone()
    }

    pub fn token_opt(&self) -> Arc<TokenOptConfig> {
        self.token_opt.clone()
    }

    pub fn token_efficiency_stats(&self) -> TokenEfficiencySnapshot {
        self.token_stats.snapshot()
    }

    fn ensure_enricher_started(&self) {
        if tokio::runtime::Handle::try_current().is_err() {
            return;
        }
        self.shells.spawn_reaper();
        let Some(mut rx) = self.enrich_rx.lock().expect("enrich rx lock").take() else {
            return;
        };
        let storage = self.storage.clone();
        let http_swap = self.http_client.clone();
        let runtimes = self.runtimes.clone();
        tokio::spawn(async move {
            while let Some(first) = rx.recv().await {
                let mut ids = HashSet::new();
                for id in first {
                    ids.insert(id);
                }
                while let Ok(more) = rx.try_recv() {
                    for id in more {
                        ids.insert(id);
                    }
                    if ids.len() >= 128 {
                        break;
                    }
                }
                if ids.is_empty() {
                    continue;
                }
                let batch: Vec<i64> = ids.into_iter().collect();
                let http = (*http_swap.load_full()).clone();
                if let Err(e) =
                    crate::enrich::enrich_assets(storage.clone(), http, Some(batch), 64, 8)
                        .await
                {
                    warn!(error = %e, "background auto-enrich batch failed");
                }
                for entry in runtimes.iter() {
                    entry.value().planner_wake.notify_one();
                }
            }
        });
    }

    pub fn set_max_concurrent_tasks(&self, cap: usize) {
        self.max_concurrent_tasks.store(cap.max(1), Ordering::Relaxed);
    }

    pub fn provider(&self) -> Option<DynProvider> {
        self.provider.load_full().map(|arc| (*arc).clone())
    }

    pub fn set_profile_providers(&self, items: Vec<(i64, DynProvider)>) {
        self.profile_providers.clear();
        for (id, p) in items {
            self.profile_providers.insert(id, p);
        }
    }

    pub fn provider_for_profile(&self, profile_id: Option<i64>) -> Option<DynProvider> {
        if let Some(pid) = profile_id
            && let Some(p) = self.profile_providers.get(&pid)
        {
            return Some(p.value().clone());
        }
        self.provider()
    }

    pub fn provider_for_task(&self, task_id: i64) -> Option<DynProvider> {
        let task = self.storage.get_task(task_id).ok().flatten();
        let pid = task.as_ref().and_then(|t| t.llm_profile_id).or_else(|| {
            task.and_then(|t| {
                self.storage
                    .get_agent(&t.agent_key)
                    .ok()
                    .flatten()
                    .and_then(|a| a.llm_profile_id)
            })
        });
        self.provider_for_profile(pid)
    }

    pub fn bind_weak(self: &Arc<Self>) {
        *self.self_weak.lock().expect("weak lock") = Some(Arc::downgrade(self));
    }

    pub fn shells(&self) -> Arc<ShellManager> {
        self.shells.clone()
    }

    pub fn processes(&self) -> Arc<ProcessSupervisor> {
        self.processes.clone()
    }

    pub fn sandbox_stats(&self) -> SandboxStats {
        self.processes.stats(self.shells.active_count())
    }

    pub fn data_dir(&self) -> &PathBuf {
        &self.data_dir
    }

    pub fn mitm_proxy_info(&self) -> (Option<String>, Option<PathBuf>) {
        (
            self.proxy_addr.lock().expect("proxy lock").clone(),
            self.ca_pem_path.lock().expect("ca lock").clone(),
        )
    }

    pub fn proxy_settings(&self) -> (Option<String>, Option<PathBuf>) {
        let mitm = self.proxy_addr.lock().expect("proxy lock").clone();
        let ca = self.ca_pem_path.lock().expect("ca lock").clone();
        if self.traffic_capture.load(Ordering::Relaxed) && mitm.is_some() {
            return (mitm, ca);
        }
        let gp = self.global_proxy.lock().expect("global proxy lock").clone();
        if gp.as_deref().is_some_and(|s| !s.trim().is_empty()) {
            return (gp, None);
        }
        (None, None)
    }

    pub fn current_http_client(&self) -> Client {
        (*self.http_client.load_full()).clone()
    }

    fn rebuild_http_client(&self) {
        let (proxy_addr, ca_pem) = self.proxy_settings();
        let client = build_agent_http_client(proxy_addr.as_deref(), ca_pem.as_deref());
        self.http_client.store(Arc::new(client));
    }

    pub fn set_global_proxy(&self, proxy: Option<String>) {
        *self.global_proxy.lock().unwrap_or_else(|e| e.into_inner()) =
            proxy.map(|s| s.trim().to_string()).filter(|s| !s.is_empty());
        self.rebuild_http_client();
    }

    pub fn set_traffic_capture(&self, enabled: bool) {
        self.traffic_capture.store(enabled, Ordering::Relaxed);
        self.rebuild_http_client();
    }

    pub fn skill_dir(&self) -> &PathBuf {
        &self.skill_dir
    }

    pub fn queued_len(&self) -> usize {
        self.queued_tasks.lock().unwrap_or_else(|e| e.into_inner()).len()
    }

    pub fn enqueue_persisted_task(&self, task_id: i64) {
        let mut q = self.queued_tasks.lock().unwrap_or_else(|e| e.into_inner());
        if !q.contains(&task_id) {
            q.push_back(task_id);
        }
    }

    pub fn set_provider(&self, provider: Option<DynProvider>) {
        self.provider.store(provider.map(Arc::new));
        for entry in self.runtimes.iter() {
            entry.value().planner_wake.notify_one();
        }
    }

    pub fn has_provider(&self) -> bool {
        self.provider.load().is_some()
    }

    pub fn set_proxy(&self, addr: Option<String>, ca_pem: Option<PathBuf>) {
        *self.proxy_addr.lock().unwrap_or_else(|e| e.into_inner()) = addr;
        *self.ca_pem_path.lock().unwrap_or_else(|e| e.into_inner()) = ca_pem;
        self.rebuild_http_client();
    }

    pub fn wake_planner(&self, task_id: i64) {
        if let Some(rt) = self.runtimes.get(&task_id) {
            rt.planner_wake.notify_one();
        }
    }

    pub async fn start_task(self: &Arc<Self>, task_id: i64) -> safeguard_storage::Result<()> {
        *self.self_weak.lock().unwrap_or_else(|e| e.into_inner()) = Some(Arc::downgrade(self));
        self.ensure_enricher_started();
        if self.deleting_tasks.contains_key(&task_id) {
            return Ok(());
        }
        if self.runtimes.contains_key(&task_id) {
            self.wake_planner(task_id);
            return Ok(());
        }
        // Atomic per-task reservation prevents duplicate concurrent runtime launches.
        if self.starting_tasks.insert(task_id, ()).is_some() {
            return Ok(());
        }
        struct StartGuard<'a>(&'a DashMap<i64, ()>, i64);
        impl Drop for StartGuard<'_> {
            fn drop(&mut self) {
                self.0.remove(&self.1);
            }
        }
        let _start_guard = StartGuard(&self.starting_tasks, task_id);
        if self.runtimes.contains_key(&task_id) {
            self.wake_planner(task_id);
            return Ok(());
        }
        let Some(task) = self.storage.get_task(task_id)? else {
            return Err(safeguard_storage::StorageError::NotFound(format!(
                "task {task_id} not found"
            )));
        };
        if task.status.is_terminal() {
            return Ok(());
        }

        let cap = self.max_concurrent_tasks.load(Ordering::Relaxed);
        if self.runtimes.len() >= cap {
            self.storage
                .update_task_status(task_id, TaskStatus::Queued)?;
            let mut q = self.queued_tasks.lock().unwrap_or_else(|e| e.into_inner());
            if !q.contains(&task_id) {
                q.push_back(task_id);
            }
            return Ok(());
        }

        if task.status == TaskStatus::Queued {
            self.storage
                .update_task_status(task_id, TaskStatus::Running)?;
        }
        self.launch_task_runtime(
            task_id,
            task.max_workers,
            task.status == TaskStatus::Paused,
            task.timeout_seconds,
            task.deadline_at,
        );
        Ok(())
    }

    fn launch_task_runtime(
        self: &Arc<Self>,
        task_id: i64,
        max_workers: usize,
        start_paused: bool,
        timeout_seconds: i64,
        deadline_at: Option<i64>,
    ) {
        let _ = self.storage.reset_running_intents(task_id);

        let (cancel_tx, cancel_rx) = watch::channel(false);
        let (paused_tx, paused_rx) = watch::channel(start_paused);
        let planner_wake = Arc::new(Notify::new());
        planner_wake.notify_one();
        let todolist = Arc::new(Mutex::new(Vec::new()));

        let mut handles = Vec::new();
        {
            let eng = self.clone();
            let wake = planner_wake.clone();
            let td = todolist.clone();
            let c_rx = cancel_rx.clone();
            let p_rx = paused_rx.clone();
            handles.push(tokio::spawn(async move {
                eng.planner_loop(task_id, wake, td, c_rx, p_rx).await;
            }));
        }

        for idx in 0..max_workers.max(1) {
            let eng = self.clone();
            let wake = planner_wake.clone();
            let td = todolist.clone();
            let c_rx = cancel_rx.clone();
            let p_rx = paused_rx.clone();
            handles.push(tokio::spawn(async move {
                eng.worker_loop(task_id, idx + 1, wake, td, c_rx, p_rx)
                    .await;
            }));
        }

        if timeout_seconds > 0 {
            let now_ts = SystemTime::now()
                .duration_since(UNIX_EPOCH)
                .unwrap_or_default()
                .as_secs() as i64;
            let effective_deadline = deadline_at.unwrap_or(now_ts + timeout_seconds);
            if deadline_at.is_none() {
                let _ = self
                    .storage
                    .stamp_task_deadline(task_id, Some(effective_deadline));
            }
            let eng = self.clone();
            let wake = planner_wake.clone();
            let c_tx = cancel_tx.clone();
            let c_rx = cancel_rx.clone();
            handles.push(tokio::spawn(async move {
                eng.deadline_coordinator(task_id, effective_deadline, wake, c_tx, c_rx)
                    .await;
            }));
        }

        self.runtimes.insert(
            task_id,
            TaskRuntime {
                cancel_tx,
                paused_tx,
                planner_wake,
                handles,
            },
        );
    }

    async fn deadline_coordinator(
        self: Arc<Self>,
        task_id: i64,
        deadline_at: i64,
        wake: Arc<Notify>,
        cancel_tx: watch::Sender<bool>,
        mut cancel_rx: watch::Receiver<bool>,
    ) {
        let now_ts = SystemTime::now()
            .duration_since(UNIX_EPOCH)
            .unwrap_or_default()
            .as_secs() as i64;
        let remaining = (deadline_at - now_ts).max(0) as u64;
        if remaining > 0 {
            tokio::select! {
                _ = cancel_rx.changed() => return,
                _ = tokio::time::sleep(Duration::from_secs(remaining)) => {}
            }
        }
        if *cancel_rx.borrow() {
            return;
        }
        if let Ok(Some(t)) = self.storage.get_task(task_id)
            && t.status.is_terminal()
        {
            return;
        }

        // Stage 2: Settling stops new intent claims while letting workers wrap up
        let _ = self.storage.update_task_status(task_id, TaskStatus::Settling);
        let grace = Duration::from_secs(8);
        tokio::select! {
            _ = cancel_rx.changed() => return,
            _ = tokio::time::sleep(grace) => {}
        }

        // Stage 4: Final planner round for summary/proving goals
        wake.notify_one();
        tokio::select! {
            _ = cancel_rx.changed() => return,
            _ = tokio::time::sleep(Duration::from_secs(5)) => {}
        }

        // Stage 5-6: Mark timeout if not already completed, close resources, promote next task
        if let Ok(Some(t)) = self.storage.get_task(task_id)
            && !t.status.is_terminal()
        {
            let _ = self.storage.update_task_status(task_id, TaskStatus::Timeout);
            let _ = cancel_tx.send(true);
            wake.notify_waiters();
            self.runtimes.remove(&task_id);
            self.shells.close_for_task(task_id).await;
            self.processes.reap_task(task_id).await;
            let eng_cleanup = self.clone();
            tokio::spawn(async move {
                tokio::time::sleep(Duration::from_millis(250)).await;
                eng_cleanup.processes.reap_task(task_id).await;
                eng_cleanup.processes.remove_task_cgroup(task_id);
                crate::workspace::cleanup_workspace_tmp(&eng_cleanup.data_dir, task_id);
            });
            self.promote_queued().await;
            info!(task_id, "task timed out cleanly via deadline coordinator");
        }
    }

    pub async fn promote_queued(self: &Arc<Self>) {
        let cap = self.max_concurrent_tasks.load(Ordering::Relaxed);
        while self.runtimes.len() < cap {
            let next_id = self.queued_tasks.lock().expect("queue lock").pop_front();
            let Some(tid) = next_id else {
                break;
            };
            if self.deleting_tasks.contains_key(&tid) {
                continue;
            }
            if let Ok(Some(t)) = self.storage.get_task(tid)
                && !t.status.is_terminal()
            {
                let _ = self
                    .storage
                    .update_task_status(tid, TaskStatus::Running);
                self.launch_task_runtime(
                    tid,
                    t.max_workers,
                    false,
                    t.timeout_seconds,
                    t.deadline_at,
                );
            }
        }
    }

    pub async fn pause_task(self: &Arc<Self>, task_id: i64) -> safeguard_storage::Result<()> {
        self.storage.update_task_status(task_id, TaskStatus::Paused)?;
        {
            let mut q = self.queued_tasks.lock().expect("queue lock");
            q.retain(|&id| id != task_id);
        }
        let rt_opt = self.runtimes.remove(&task_id).map(|(_, rt)| rt);
        if let Some(ref rt) = rt_opt {
            let _ = rt.paused_tx.send(true);
            let _ = rt.cancel_tx.send(true);
            rt.planner_wake.notify_waiters();
        }
        let active_intents: Vec<i64> = self
            .running_workers
            .iter()
            .filter(|e| e.value().0 == task_id)
            .map(|e| *e.key())
            .collect();
        for iid in active_intents {
            if let Some(tx) = self.intent_cancel.get(&iid) {
                let _ = tx.send(true);
            }
        }
        self.shells.close_for_task(task_id).await;
        self.processes.reap_task(task_id).await;
        if let Some(rt) = rt_opt {
            let handles = rt.handles;
            let abort_handles: Vec<tokio::task::AbortHandle> =
                handles.iter().map(|h| h.abort_handle()).collect();
            let join_fut = async move {
                for h in handles {
                    let _ = h.await;
                }
            };
            if tokio::time::timeout(Duration::from_millis(1200), join_fut)
                .await
                .is_err()
            {
                for ah in abort_handles {
                    ah.abort();
                }
            }
        }
        self.processes.reap_task(task_id).await;
        self.processes.remove_task_cgroup(task_id);
        self.decomposed_tasks.remove(&task_id);
        let _ = self.storage.reset_running_intents(task_id);
        self.promote_queued().await;
        Ok(())
    }

    pub async fn resume_task(self: &Arc<Self>, task_id: i64) -> safeguard_storage::Result<()> {
        let Some(task) = self.storage.get_task(task_id)? else {
            return Err(safeguard_storage::StorageError::NotFound(format!(
                "task {task_id} not found"
            )));
        };
        self.storage.stamp_task_deadline(task_id, None)?;
        if self.storage.count_open_goals(task_id).unwrap_or(0) == 0 {
            let fallback = format!("继续深化验证：{}", task.goal);
            let _ = self.storage.reopen_latest_goal_or_create(task_id, &fallback);
        }
        // Only reset running intents when no live runtime owns them; resetting while workers are
        // actively executing causes double-claiming and intent DashMap collisions.
        if !self.runtimes.contains_key(&task_id) {
            let _ = self.storage.reset_running_intents(task_id);
        }
        self.storage
            .update_task_status(task_id, TaskStatus::Running)?;
        if let Some(bus) = &self.events {
            let _ = bus.send(ServerEvent::TaskStatus {
                task_id,
                status: "running".into(),
                ts: safeguard_storage::Storage::now_ts(),
            });
        }
        if let Some(rt) = self.runtimes.get(&task_id) {
            let _ = rt.paused_tx.send(false);
            rt.planner_wake.notify_one();
        } else {
            self.start_task(task_id).await?;
        }
        Ok(())
    }

    pub async fn continue_task(
        self: &Arc<Self>,
        task_id: i64,
        instruction: Option<&str>,
        max_workers: Option<usize>,
    ) -> Result<ContinueTaskOutcome, String> {
        self.bind_weak();
        let Some(task_before) = self.storage.get_task(task_id).map_err(|e| e.to_string())? else {
            return Err(format!("task {task_id} not found"));
        };
        let previous_status = task_before.status.as_str().to_string();
        if let Some(w) = max_workers {
            let _ = self.storage.update_task_metadata(
                task_id,
                None,
                None,
                None,
                Some(w.clamp(1, 64)),
                None,
                None,
                None,
            );
        }
        let _ = self.storage.stamp_task_deadline(task_id, None);

        let clean_instr = instruction.map(str::trim).filter(|s| !s.is_empty());
        let mut goal_id = None;
        let mut hint_id = None;
        let mut steered_workers = 0usize;

        if let Some(instr) = clean_instr {
            if let Ok(g) = self.storage.add_task_goal(task_id, instr, "", false) {
                goal_id = Some(g.id);
            }
            let parents: Vec<i64> = self
                .storage
                .begin_node_id(task_id)
                .ok()
                .flatten()
                .into_iter()
                .collect();
            if let Ok(h) = self.storage.add_exploration_node(
                task_id,
                NodeKind::Hint,
                "active",
                100,
                instr,
                &serde_json::json!({ "text": instr, "source": "continue_task" }),
                "operator",
                &parents,
                EdgeRel::Spawns,
                &[],
            ) {
                hint_id = Some(h.id);
            }
            let dir_summary = format!("追加续跑指令: {}", truncate_utf8(instr, 160));
            let act_id = self
                .storage
                .record_activity(&NewActivity {
                    task_id,
                    node_id: goal_id.or(hint_id),
                    worker: "operator".into(),
                    kind: "operator_directive".into(),
                    tool: "directive".into(),
                    is_error: false,
                    summary: dir_summary.clone(),
                    detail: instr.to_string(),
                    agent_key: "operator".into(),
                    ..Default::default()
                })
                .ok()
                .map(|ev| ev.id);
            if let Some(bus) = &self.events {
                let _ = bus.send(ServerEvent::Activity {
                    id: act_id,
                    task_id,
                    node_id: goal_id.or(hint_id),
                    worker: "operator".into(),
                    kind: "operator_directive".into(),
                    tool: "directive".into(),
                    is_error: false,
                    summary: dir_summary,
                    detail_preview: truncate_utf8(instr, 280).to_string(),
                    span_id: String::new(),
                    parent_span_id: String::new(),
                    agent_key: "operator".into(),
                    duration_ms: 0,
                    meta: serde_json::Value::Null,
                    ts: Storage::now_ts(),
                });
            }
            let active_iids: Vec<i64> = self
                .running_workers
                .iter()
                .filter(|e| e.value().0 == task_id)
                .map(|e| *e.key())
                .collect();
            for iid in active_iids {
                if self.steer_intent(iid, instr.to_string()) {
                    steered_workers += 1;
                }
            }
        } else if self.storage.count_open_goals(task_id).unwrap_or(0) == 0
            && let Ok(g) = self
                .storage
                .reopen_latest_goal_or_create(task_id, &format!("继续深化验证：{}", task_before.goal))
        {
            goal_id = Some(g.id);
        }

        self.resume_task(task_id).await.map_err(|e| e.to_string())?;
        let task = self
            .storage
            .get_task(task_id)
            .map_err(|e| e.to_string())?
            .ok_or_else(|| format!("task {task_id} not found after resume"))?;

        Ok(ContinueTaskOutcome {
            task,
            previous_status,
            goal_id,
            hint_id,
            steered_workers,
        })
    }

    pub async fn stop_task(self: &Arc<Self>, task_id: i64) -> safeguard_storage::Result<()> {
        self.storage
            .update_task_status(task_id, TaskStatus::Stopped)?;
        {
            let mut q = self.queued_tasks.lock().expect("queue lock");
            q.retain(|&id| id != task_id);
        }
        let rt_opt = self.runtimes.remove(&task_id).map(|(_, rt)| rt);
        if let Some(ref rt) = rt_opt {
            let _ = rt.cancel_tx.send(true);
            rt.planner_wake.notify_waiters();
        }
        self.shells.close_for_task(task_id).await;
        self.processes.reap_task(task_id).await;
        if let Some(rt) = rt_opt {
            let handles = rt.handles;
            let abort_handles: Vec<tokio::task::AbortHandle> =
                handles.iter().map(|h| h.abort_handle()).collect();
            let join_fut = async move {
                for h in handles {
                    let _ = h.await;
                }
            };
            if tokio::time::timeout(Duration::from_secs(4), join_fut)
                .await
                .is_err()
            {
                warn!(
                    task_id,
                    "stop_task handle join timed out; aborting remaining tasks"
                );
                for ah in abort_handles {
                    ah.abort();
                }
            }
        }
        self.processes.reap_task(task_id).await;
        self.processes.remove_task_cgroup(task_id);
        crate::workspace::cleanup_workspace_tmp(&self.data_dir, task_id);
        self.promote_queued().await;
        Ok(())
    }

    pub async fn delete_task(self: &Arc<Self>, task_id: i64) -> safeguard_storage::Result<bool> {
        self.deleting_tasks.insert(task_id, ());
        let stop_res = self.stop_task(task_id).await;
        self.decomposed_tasks.remove(&task_id);
        let del_res = self.storage.delete_task(task_id);
        let ws_root = task_workspace_root(&self.data_dir, task_id);
        if ws_root.exists() {
            let _ = std::fs::remove_dir_all(&ws_root);
        }
        self.deleting_tasks.remove(&task_id);
        stop_res?;
        del_res
    }

    pub async fn shutdown_all(&self) {
        let keys: Vec<i64> = self.runtimes.iter().map(|e| *e.key()).collect();
        let mut rts = Vec::with_capacity(keys.len());
        for k in keys {
            if let Some((_, rt)) = self.runtimes.remove(&k) {
                let _ = rt.cancel_tx.send(true);
                rt.planner_wake.notify_waiters();
                rts.push(rt);
            }
        }
        self.shells.close_all().await;
        self.processes.reap_all().await;
        let mut abort_handles = Vec::new();
        let mut join_handles = Vec::new();
        for rt in rts {
            for h in rt.handles {
                abort_handles.push(h.abort_handle());
                join_handles.push(h);
            }
        }
        let join_fut = async move {
            for h in join_handles {
                let _ = h.await;
            }
        };
        if tokio::time::timeout(Duration::from_secs(2), join_fut)
            .await
            .is_err()
        {
            for ah in abort_handles {
                ah.abort();
            }
        }
        self.processes.reap_all().await;
    }

    pub fn steer_intent(&self, intent_id: i64, message: String) -> bool {
        self.steer_intent_with_id(intent_id, message).is_some()
    }

    pub fn steer_intent_with_id(&self, intent_id: i64, message: String) -> Option<String> {
        let tx = self.intent_steer.get(&intent_id)?;
        let steer_id = next_span_id("steer");
        if tx
            .try_send(SteerPayload {
                steer_id: steer_id.clone(),
                message,
            })
            .is_ok()
        {
            Some(steer_id)
        } else {
            None
        }
    }

    pub fn stop_intent(&self, intent_id: i64) -> bool {
        if let Some(tx) = self.intent_cancel.get(&intent_id) {
            let ok = tx.send(true).is_ok();
            if tokio::runtime::Handle::try_current().is_ok() {
                let shells = self.shells.clone();
                let procs = self.processes.clone();
                tokio::spawn(async move {
                    shells.close_for_intent(intent_id).await;
                    procs.reap_intent(intent_id).await;
                });
            }
            ok
        } else {
            false
        }
    }

    pub async fn chat_with_agent(
        self: &Arc<Self>,
        agent_key: &str,
        conv_id: i64,
        profile_id: Option<i64>,
        task_id: Option<i64>,
        history: &[ConversationMessage],
    ) -> Result<(String, Vec<ToolTraceEntry>), String> {
        let (_c_tx, c_rx) = watch::channel(false);
        self.chat_with_agent_with_control(
            agent_key,
            conv_id,
            profile_id,
            task_id,
            history,
            c_rx,
            None,
        )
        .await
    }

    #[allow(clippy::too_many_arguments)]
    pub async fn chat_with_agent_with_control(
        self: &Arc<Self>,
        agent_key: &str,
        conv_id: i64,
        profile_id: Option<i64>,
        task_id: Option<i64>,
        history: &[ConversationMessage],
        cancel_rx: watch::Receiver<bool>,
        live_steps: Option<Arc<Mutex<Vec<LiveConvStep>>>>,
    ) -> Result<(String, Vec<ToolTraceEntry>), String> {
        self.bind_weak();
        let agent = self
            .storage
            .get_agent(agent_key)
            .map_err(|e| e.to_string())?
            .or_else(|| self.storage.get_agent("dispatcher").ok().flatten())
            .ok_or_else(|| format!("agent '{agent_key}' not found"))?;
        let eff_pid = profile_id.or(agent.llm_profile_id);
        let Some(prov) = self.provider_for_profile(eff_pid) else {
            return Err("未配置可用的 LLM 模型配置".into());
        };

        let mut tools = resolve_tools_for_agent(&self.storage, &agent);
        let skills = resolve_skills_for_agent(&self.skill_dir, &agent);
        let scripts = self.storage.list_custom_tools().unwrap_or_default();

        let conv_opt = self.storage.get_conversation(conv_id).ok().flatten();
        let locked_finding_ids = conv_opt
            .as_ref()
            .map(|c| c.context_finding_ids.clone())
            .unwrap_or_default();
        let source_report_id = conv_opt.as_ref().and_then(|c| c.source_report_id);
        let eff_task_id = task_id.or_else(|| {
            for &fid in &locked_finding_ids {
                if let Ok(Some(f)) = self.storage.get_finding(fid)
                    && let Some(tid) = f.task_id
                    && tid > 0
                {
                    return Some(tid);
                }
            }
            source_report_id
                .and_then(|rid| self.storage.get_action_report(rid).ok().flatten())
                .and_then(|r| r.task_id)
        });

        let counts = self.storage.asset_counts(None).ok();
        let tasks = self.storage.list_tasks().unwrap_or_default();
        let active_tasks = tasks
            .iter()
            .filter(|t| matches!(t.status, TaskStatus::Running | TaskStatus::Paused))
            .count();
        let rpt_counts = self.storage.action_report_counts().ok();
        let mut ctx_summary = if let Some(tid) = eff_task_id
            && let Ok(ov) = self.storage.graph_overview(tid)
        {
            // Ensure task-bound conversations always have core continuation, retest & report tools.
            let required_names = [
                "graph_overview",
                "list_goals",
                "list_findings",
                "get_finding",
                "query_assets",
                "add_hint",
                "set_goals",
                "set_constraints",
                "continue_task",
                "control_task",
                "list_running_workers",
                "steer_worker",
                "retest_finding",
                "update_finding_intel",
                "sync_task_briefing",
                "generate_action_report",
            ];
            let all_defs: Vec<ToolDef> = crate::capabilities::all_builtin_tool_defs();
            for req_name in required_names {
                if !tools.iter().any(|t| t.name == req_name)
                    && let Some(def) = all_defs.iter().find(|d| d.name == req_name)
                {
                    tools.push(def.clone());
                }
            }

            let retests = self
                .storage
                .list_latest_retests_map(Some(tid))
                .unwrap_or_default();
            let mut findings = self.storage.list_findings(Some(tid), 200).unwrap_or_default();
            findings.sort_by(|a, b| {
                let sa = crate::plain_report::score_finding_for_report(a, retests.get(&a.id));
                let sb = crate::plain_report::score_finding_for_report(b, retests.get(&b.id));
                sb.cmp(&sa).then_with(|| b.id.cmp(&a.id))
            });
            let goal_lines: Vec<String> = ov
                .goals
                .iter()
                .take(8)
                .map(|g| format!("- goal#{} [{}] {}", g.id, g.state, g.summary))
                .collect();
            let finding_lines: Vec<String> = findings
                .iter()
                .take(12)
                .map(|f| {
                    let rt_tag = retests
                        .get(&f.id)
                        .map(|r| format!("retest={}", r.verdict))
                        .unwrap_or_else(|| "unverified".into());
                    format!(
                        "- finding#{} [{}/{}|{}] {}: {}",
                        f.id,
                        f.severity.as_str(),
                        f.status,
                        rt_tag,
                        f.title,
                        truncate_utf8(&f.summary, 180)
                    )
                })
                .collect();
            let fact_lines: Vec<String> = ov
                .facts
                .iter()
                .rev()
                .take(10)
                .map(|f| format!("- fact#{} {}", f.id, truncate_utf8(&f.summary, 140)))
                .collect();
            let act_lines: Vec<String> = self
                .storage
                .list_activity(tid, 8)
                .unwrap_or_default()
                .into_iter()
                .map(|a| format!("- [{}|{}] {}", a.worker, a.tool, truncate_utf8(&a.summary, 120)))
                .collect();

            format!(
                "当前绑定任务 #{}「{}」\n\
                 - 状态：{:?} | 第 {} 轮 | 并发：{}W | 覆盖：{}/{} ({:.1}%)\n\
                 - 原始总目标：{}\n\
                 - 子目标列表：\n{}\n\
                 - 高优漏洞与战利品（Top 12 / 共 {} 条）：\n{}\n\
                 - 近期关键事实：\n{}\n\
                 - 最近执行轨迹：\n{}\n\
                 ## 任务对话协同规范\n\
                 - 若任务当前为 paused / stopped / completed / failed / timeout，而用户要求继续、深化、重跑或切换方向，务必调用 `continue_task` 传入 task_id={} 与明确指令将其唤醒续跑！\n\
                 - 若用户要求核实某条发现/Key 是否可用，调用 `retest_finding` 实测；若要求出简报，调用 `generate_action_report`（设置 `retest_candidates=true`）并全明文汇报。",
                ov.task.id,
                ov.task.title,
                ov.task.status,
                ov.task.round_no,
                ov.task.max_workers,
                ov.coverage.tested_total,
                ov.coverage.scoped_total,
                ov.coverage.coverage_pct,
                ov.task.goal,
                if goal_lines.is_empty() { "- 暂无".into() } else { goal_lines.join("\n") },
                findings.len(),
                if finding_lines.is_empty() { "- 暂无".into() } else { finding_lines.join("\n") },
                if fact_lines.is_empty() { "- 暂无".into() } else { fact_lines.join("\n") },
                if act_lines.is_empty() { "- 暂无".into() } else { act_lines.join("\n") },
                ov.task.id,
            )
        } else {
            format!(
                "全局资产：{}（待处理 {}），任务总数：{}（活跃 {}），未读简报：{}",
                counts.as_ref().map(|c| c.total).unwrap_or(0),
                counts
                    .as_ref()
                    .and_then(|c| c.by_triage.get("unprocessed").copied())
                    .unwrap_or(0),
                tasks.len(),
                active_tasks,
                rpt_counts.map(|r| r.unread).unwrap_or(0)
            )
        };
        if let Ok(tax) = self.storage.asset_taxonomy_summary(None) {
            let cat_str: Vec<String> = tax
                .into_iter()
                .filter(|t| t.total > 0)
                .map(|t| format!("{}={}(待处理{})", t.label, t.total, t.unprocessed))
                .collect();
            if !cat_str.is_empty() {
                ctx_summary.push_str(&format!("\n分类分布：{}", cat_str.join(" | ")));
            }
        }

        // Inject full structured context for conversations scoped to specific finding(s) / loot.
        if !locked_finding_ids.is_empty()
            && let Some(findings_ctx) = self.format_findings_context_blocks(
                &locked_finding_ids,
                "[当前会话锁定的专项战果上下文",
                "用户专门选定了以下战果开启本会话，请始终围绕这些战果进行精准验证、深度利用评估、横向关联或报告输出；\
                 需要实测核验时优先调用 `run_verifier` / `retest_finding` / `delegate_agent` / `web_fetch` / `Bash`；\
                 涉及多枚 Key 或多个端点核验时，优先在同一轮并行发起调用或用一条短脚本批量实测，避免逐条串行消耗交互轮次；\
                 若本轮实测改变了该战果的存活/配额状态（如发现低配额 limited、额度耗尽 exhausted、已失效 revoked）或筛出了新的关联资源/能力边界，在结束回答前务必调用 `update_finding_intel`（会自动同步关联主简报）或 `sync_task_briefing` 正式落库。",
            )
        {
            let required_names = [
                "list_findings",
                "get_finding",
                "retest_finding",
                "update_finding_intel",
                "sync_task_briefing",
                "run_verifier",
                "list_agents",
                "delegate_agent",
                "delegate_parallel",
                "query_assets",
                "traffic_get",
                "traffic_search",
                "web_fetch",
                "Bash",
                "generate_action_report",
                "dispatch_task",
            ];
            let all_defs: Vec<ToolDef> = crate::capabilities::all_builtin_tool_defs();
            for req_name in required_names {
                if !tools.iter().any(|t| t.name == req_name)
                    && let Some(def) = all_defs.iter().find(|d| d.name == req_name)
                {
                    tools.push(def.clone());
                }
            }
            ctx_summary.push_str("\n\n");
            ctx_summary.push_str(&findings_ctx);
        }

        let roster = format_collaborator_roster(&self.storage, &agent.key);
        if !roster.is_empty() {
            ctx_summary.push_str(
                "\n\n## [可联动协作的团队 Agent 名录]\n\
                 遇到跨领域探测、独立复测或专项汇报时，可使用 `delegate_agent` 或 `delegate_parallel` 协同以下专家：\n",
            );
            ctx_summary.push_str(&roster);
        }

        if let Some(last_user) = history.iter().rev().find(|m| m.role == "user") {
            let mentioned = self.detect_mentioned_agents(&last_user.content, &agent.key);
            if !mentioned.is_empty() {
                let tag_list = mentioned
                    .iter()
                    .map(|(k, name)| format!("`@{k}` ({name})"))
                    .collect::<Vec<_>>()
                    .join("、");
                ctx_summary.push_str(&format!(
                    "\n\n【用户点名协作指令】用户在本条消息中点名了协作专家：{tag_list}。请优先调用 `delegate_agent` / `delegate_parallel` 委派其处理相关部分并整合结果。"
                ));
            }
        }

        let system = agent_system_prompt_for(&agent, "", &skills, &scripts);
        let tail_start = if history.len() > 24 {
            (history.len() - 24).div_ceil(8) * 8
        } else {
            0
        };
        let slice = &history[tail_start..];
        let digest_indices: HashSet<usize> = slice
            .iter()
            .enumerate()
            .filter(|(_, m)| m.role == "assistant" && !m.tool_calls.is_empty())
            .map(|(idx, _)| idx)
            .rev()
            .take(3)
            .collect();
        let mut msgs: Vec<Message> = slice
            .iter()
            .enumerate()
            .map(|(idx, m)| {
                if m.role == "assistant" {
                    let body = format_history_assistant_message(m, digest_indices.contains(&idx));
                    Message::assistant_text(body)
                } else {
                    Message::user(&m.content)
                }
            })
            .collect();
        if !ctx_summary.trim().is_empty() {
            let snap = format!("\n\n[当前实时态势快照]\n{}", ctx_summary.trim());
            if let Some(last) = msgs.last_mut()
                && last.role == Role::User
            {
                if let Some(ContentBlock::Text { text }) = last.blocks.last_mut() {
                    text.push_str(&snap);
                } else {
                    last.blocks.push(ContentBlock::Text { text: snap });
                }
            } else {
                msgs.push(Message::user(snap));
            }
        }

        let eff_tid = eff_task_id.unwrap_or(0);
        let wake = eff_task_id
            .and_then(|tid| self.runtimes.get(&tid).map(|r| r.planner_wake.clone()))
            .unwrap_or_else(|| Arc::new(Notify::new()));
        let ctx = self.build_tool_ctx_with_conv(
            eff_tid,
            None,
            &agent.key,
            wake,
            Arc::new(Mutex::new(Vec::new())),
            cancel_rx.clone(),
            Some(conv_id),
            live_steps.clone(),
            0,
            &agent.key,
            &agent.name,
            "",
        );

        let writeback_tools: Vec<ToolDef> = tools
            .iter()
            .filter(|t| matches!(t.name.as_str(), "update_finding_intel" | "sync_task_briefing"))
            .cloned()
            .collect();

        let mut report = run_agent_loop_with_messages(
            prov.clone(),
            system.clone(),
            msgs,
            tools,
            ctx.clone(),
            RunOptions {
                max_turns: agent.max_turns.clamp(8, 64) as usize,
                timeout: Duration::from_secs(agent.timeout_seconds.clamp(60, 1800) as u64),
                context_window_chars: self.token_opt.context_fold_chars(),
                max_tokens: None,
                distill_outputs: self.token_opt.tool_output_distill(),
                stats: Some(self.token_stats.clone()),
                session_id: format!("conv-{conv_id}-{}", agent.key),
                mode: RunMode::InteractiveChat,
                conversation_id: Some(conv_id),
                live_steps,
                synthesis_timeout: Some(Duration::from_secs(180)),
            },
            None,
            cancel_rx.clone(),
        )
        .await
        .map_err(|e| e.to_string())?;

        // Post-loop writeback guardrail for finding-locked conversations:
        // if active probing ran and yielded conclusions without persisting via sync tools, perform a fast 1-turn check.
        let executed_probing = report.tool_traces.iter().any(|t| {
            matches!(
                t.tool.as_str(),
                "Bash"
                    | "web_fetch"
                    | "run_verifier"
                    | "delegate_agent"
                    | "delegate_parallel"
                    | "traffic_search"
                    | "query_assets"
                    | "get_finding"
            )
        });
        let already_synced = report.tool_traces.iter().any(|t| {
            matches!(
                t.tool.as_str(),
                "update_finding_intel"
                    | "sync_task_briefing"
                    | "retest_finding"
                    | "generate_action_report"
            )
        });
        if !report.aborted
            && !locked_finding_ids.is_empty()
            && executed_probing
            && !already_synced
            && !writeback_tools.is_empty()
            && !report.final_text.trim().is_empty()
            && !*cancel_rx.borrow()
        {
            let fid_list = locked_finding_ids
                .iter()
                .map(|id| format!("#{id}"))
                .collect::<Vec<_>>()
                .join(", ");
            let guardrail_prompt = format!(
                "【状态对账检查】刚才针对战果 {fid_list} 执行了实测与分析。\n\
                 请严格对照下方刚刚生成的回复内容：如果回复中发现了新的存活/配额状态（如 `limited` 低配额/限流、`exhausted` 耗尽、`revoked` 失效、`live` 可用）、新的能力边界或筛出了一批关联资源，请**立即调用 `update_finding_intel`（会自动同步关联主简报）或 `sync_task_briefing` 写入数据库**。\n\
                 如无状态变更（仅纯问询解释），直接简短回答「无需更新状态」即可，严禁再次执行探测。\n\n\
                 [刚才生成的助手回复]\n{}",
                truncate_utf8(report.final_text.trim(), 6000)
            );
            if let Ok(wb_report) = run_agent_loop_with_messages(
                prov,
                "你是 Safeguard 状态对账助手，仅负责将已实测确认的新状态/配额/关联资源同步写入 findings 与 action_reports。".to_string(),
                vec![Message::user(guardrail_prompt)],
                writeback_tools,
                ctx,
                RunOptions {
                    max_turns: 2,
                    timeout: Duration::from_secs(30),
                    context_window_chars: 24_000,
                    max_tokens: Some(1024),
                    distill_outputs: false,
                    stats: Some(self.token_stats.clone()),
                    session_id: format!("conv-{conv_id}-writeback"),
                    mode: RunMode::InteractiveChat,
                    conversation_id: Some(conv_id),
                    live_steps: None,
                    synthesis_timeout: Some(Duration::from_secs(20)),
                },
                None,
                cancel_rx,
            )
            .await
            {
                for tr in wb_report.tool_traces {
                    if !tr.is_error
                        && matches!(tr.tool.as_str(), "update_finding_intel" | "sync_task_briefing")
                    {
                        report.tool_traces.push(tr);
                    }
                }
            }
        }

        let final_text = if report.aborted && report.final_text.trim().is_empty() {
            if report.tool_traces.is_empty() {
                "已按指令停止本轮执行。".to_string()
            } else {
                format!(
                    "已按指令停止本轮执行（已完成 {} 项工具调用，可展开过程查看）。",
                    report.tool_traces.len()
                )
            }
        } else {
            report.final_text
        };

        Ok((final_text, report.tool_traces))
    }

    pub async fn sync_conversation_briefing(
        self: &Arc<Self>,
        conv_id: i64,
    ) -> Result<(Vec<ToolTraceEntry>, Option<ActionReport>, Option<i64>), String> {
        let conv = self
            .storage
            .get_conversation(conv_id)
            .map_err(|e| e.to_string())?
            .ok_or_else(|| "conversation not found".to_string())?;
        let messages = self
            .storage
            .list_conversation_messages(conv_id)
            .unwrap_or_default();
        let last_assistant = messages.iter().rev().find(|m| m.role == "assistant");
        let last_msg_id = last_assistant.map(|m| m.id);
        let last_reply = last_assistant
            .map(|m| m.content.clone())
            .unwrap_or_default();
        let last_user = messages
            .iter()
            .rev()
            .find(|m| m.role == "user")
            .map(|m| m.content.as_str())
            .unwrap_or("");

        let eff_task_id = conv.task_id.or_else(|| {
            for &fid in &conv.context_finding_ids {
                if let Ok(Some(f)) = self.storage.get_finding(fid)
                    && let Some(tid) = f.task_id
                    && tid > 0
                {
                    return Some(tid);
                }
            }
            conv.source_report_id
                .and_then(|rid| self.storage.get_action_report(rid).ok().flatten())
                .and_then(|r| r.task_id)
        });

        let mut synced_traces: Vec<ToolTraceEntry> = Vec::new();
        if !last_reply.trim().is_empty()
            && let Some(prov) = self
                .provider_for_profile(conv.profile_id)
                .or_else(|| self.provider())
        {
            let writeback_tools: Vec<ToolDef> = crate::capabilities::all_builtin_tool_defs()
                .into_iter()
                .filter(|t| matches!(t.name.as_str(), "update_finding_intel" | "sync_task_briefing"))
                .collect();
            let findings_ctx = if !conv.context_finding_ids.is_empty() {
                self.format_findings_context_blocks(
                    &conv.context_finding_ids,
                    "[关联锁定战果]",
                    "请将最新助手结论写入以下关联战果及对应活体主简报。",
                )
                .unwrap_or_default()
            } else {
                String::new()
            };
            let prompt = format!(
                "{findings_ctx}\n\
                 [用户提问]\n{}\n\n\
                 [助手最新实测回复]\n{}\n\n\
                 请提取上述回复中的最新存活/配额状态（如 limited/exhausted/revoked/live）、能力变化与筛选出的关联资源清单，调用 `update_finding_intel` 和/或 `sync_task_briefing` 写入数据库与主简报；如果确无实测状态更新，请调用 `sync_task_briefing` 更新变更摘要或直接说明。",
                truncate_utf8(last_user, 800),
                truncate_utf8(&last_reply, 6000)
            );
            let (_c_tx, c_rx) = watch::channel(false);
            let wake = eff_task_id
                .and_then(|tid| self.runtimes.get(&tid).map(|r| r.planner_wake.clone()))
                .unwrap_or_else(|| Arc::new(Notify::new()));
            let ctx = self.build_tool_ctx_with_conv(
                eff_task_id.unwrap_or(0),
                None,
                "dispatcher",
                wake,
                Arc::new(Mutex::new(Vec::new())),
                c_rx.clone(),
                Some(conv_id),
                None,
                0,
                "dispatcher",
                "总调度官",
                "",
            );
            if let Ok(wb) = run_agent_loop_with_messages(
                prov,
                "你是 Safeguard 战果状态与简报对账助手。严格只依据已给出的助手实测回复，调用工具同步数据库与活体主简报。".to_string(),
                vec![Message::user(prompt)],
                writeback_tools,
                ctx,
                RunOptions {
                    max_turns: 3,
                    timeout: Duration::from_secs(45),
                    context_window_chars: 28_000,
                    max_tokens: Some(1200),
                    distill_outputs: false,
                    stats: Some(self.token_stats.clone()),
                    session_id: format!("conv-{conv_id}-manual-sync"),
                    mode: RunMode::InteractiveChat,
                    conversation_id: Some(conv_id),
                    live_steps: None,
                    synthesis_timeout: Some(Duration::from_secs(20)),
                },
                None,
                c_rx,
            )
            .await
            {
                for tr in wb.tool_traces {
                    if !tr.is_error
                        && matches!(tr.tool.as_str(), "update_finding_intel" | "sync_task_briefing")
                    {
                        synced_traces.push(tr);
                    }
                }
            }
        }

        if let Some(msg_id) = last_msg_id
            && !synced_traces.is_empty()
        {
            let tc_vals: Vec<serde_json::Value> = synced_traces
                .iter()
                .filter_map(|t| serde_json::to_value(t).ok())
                .collect();
            let _ = self
                .storage
                .append_conversation_message_tool_traces(msg_id, &tc_vals);
        }

        let mut report_opt: Option<ActionReport> = None;
        if let Some(rid) = conv.source_report_id
            && let Ok(Some(rpt)) = self.storage.sync_action_report_now(rid, None)
        {
            report_opt = crate::plain_report::refresh_action_report_markdown(&self.storage, rpt.id)
                .ok()
                .flatten()
                .or(Some(rpt));
        } else if let Some(tid) = eff_task_id
            && let Ok(list) = self
                .storage
                .list_action_reports(None, None, Some(tid), 1)
            && let Some(first) = list.first()
            && let Ok(Some(rpt)) = self.storage.sync_action_report_now(first.id, None)
        {
            report_opt = crate::plain_report::refresh_action_report_markdown(&self.storage, rpt.id)
                .ok()
                .flatten()
                .or(Some(rpt));
        }

        Ok((synced_traces, report_opt, last_msg_id))
    }

    pub async fn chat_main_agent(
        self: &Arc<Self>,
        task_id: i64,
        user_message: String,
    ) -> Result<String, String> {
        let Some(prov) = self.provider_for_task(task_id) else {
            return Err("no LLM provider configured".into());
        };
        let overview = self
            .storage
            .graph_overview(task_id)
            .map_err(|e| e.to_string())?;
        let system = main_agent_system_prompt_for(&self.storage, &overview);
        let prompt = format!(
            "[当前覆盖率] {}/{} ({:.1}%)\n\n{}",
            overview.coverage.tested_total,
            overview.coverage.scoped_total,
            overview.coverage.coverage_pct,
            user_message
        );
        let wake = self
            .runtimes
            .get(&task_id)
            .map(|r| r.planner_wake.clone())
            .unwrap_or_else(|| Arc::new(Notify::new()));
        let (_c_tx, c_rx) = watch::channel(false);
        let ctx = self.build_tool_ctx(
            task_id,
            None,
            "mainagent",
            wake,
            Arc::new(Mutex::new(Vec::new())),
            c_rx.clone(),
        );

        let report = run_agent_loop(
            prov,
            system,
            prompt,
            main_agent_tool_defs(),
            ctx,
            RunOptions {
                max_turns: 16,
                timeout: Duration::from_secs(240),
                session_id: format!("task-{task_id}-main"),
                mode: RunMode::InteractiveChat,
                ..Default::default()
            },
            None,
            c_rx,
        )
        .await
        .map_err(|e| e.to_string())?;

        Ok(report.final_text)
    }

    async fn planner_loop(
        self: Arc<Self>,
        task_id: i64,
        wake: Arc<Notify>,
        todolist: Arc<Mutex<Vec<TodoItem>>>,
        mut cancel_rx: watch::Receiver<bool>,
        mut paused_rx: watch::Receiver<bool>,
    ) {
        let mut last_fp: Option<u64> = None;
        let mut last_directives: Option<(usize, usize)> = None;
        let mut planner_messages: Vec<Message> = Vec::new();
        let mut planner_epoch_rounds: usize = 0;
        let mut planner_prefix_fp: u64 = 0;
        let mut last_node_id: i64 = 0;
        let mut last_finding_id: i64 = 0;
        let mut last_intent_states: HashMap<i64, String> = HashMap::new();
        loop {
            if *cancel_rx.borrow() || self.deleting_tasks.contains_key(&task_id) {
                break;
            }
            if *paused_rx.borrow() {
                tokio::select! {
                    _ = cancel_rx.changed() => continue,
                    _ = paused_rx.changed() => continue,
                }
            }

            let Some(prov) = self.provider_for_task(task_id) else {
                tokio::select! {
                    _ = cancel_rx.changed() => continue,
                    _ = wake.notified() => continue,
                    _ = tokio::time::sleep(Duration::from_secs(1)) => continue,
                }
            };

            let Ok(Some(task)) = self.storage.get_task(task_id) else {
                break;
            };
            if task.status.is_terminal() {
                break;
            }

            // Round-0 minimal goal/scope decomposition runs once per task
            if task.round_no == 0 && self.decomposed_tasks.insert(task_id, ()).is_none() {
                decompose_task_goals(&self.storage, Some(&prov), &task).await;
            }

            // Zero-token planner gate: skip redundant LLM calls while frontier backlog is healthy
            // or graph fingerprint has not changed since last planning round.
            let mut skip_round = false;
            if let Ok(snap) = self.storage.planner_state_snapshot(task_id) {
                let cur_directives = (snap.hints_count, snap.goals_open);
                let directives_changed = last_directives.is_some_and(|prev| prev != cur_directives);
                if self.token_opt.planner_idle_skip() && task.round_no > 0 && !directives_changed {
                    let backlog_full =
                        snap.open_intents >= task.max_workers.saturating_mul(2).max(4);
                    let unchanged_with_work = Some(snap.fingerprint) == last_fp
                        && (snap.open_intents > 0 || snap.running_intents > 0);
                    if backlog_full || unchanged_with_work {
                        self.token_stats.inc_planner_skip();
                        skip_round = true;
                    }
                }
                last_fp = Some(snap.fingerprint);
                last_directives = Some(cur_directives);
            }

            if !skip_round {
                let round_no = self.storage.increment_task_round(task_id).unwrap_or(0);
                let _ = self.storage.compact_cold_nodes(task_id, round_no, 5);
                let constraints = self.storage.list_task_constraints(task_id).unwrap_or_default();
                let skills = load_skills(&self.skill_dir);
                let sys = planner_system_prompt_static(
                    &self.storage,
                    &task.goal,
                    &task.description,
                    &constraints,
                    &skills,
                );
                let tools = planner_tool_defs_with_mcp(&self.storage);
                let cur_prefix_fp = compute_prefix_fp(&sys, &tools);
                let fold_cap = (self.token_opt.context_fold_chars() * 60 / 100).max(24_000);
                let start_fresh = planner_messages.is_empty()
                    || planner_epoch_rounds >= 8
                    || estimate_messages_chars(&planner_messages) >= fold_cap
                    || cur_prefix_fp != planner_prefix_fp;

                struct PlannerRoundInput {
                    msgs: Vec<Message>,
                    next_nid: i64,
                    next_fid: i64,
                    next_states: HashMap<i64, String>,
                }
                let round_input: Option<PlannerRoundInput> = if start_fresh {
                    self.storage.compact_graph_digest(task_id).ok().map(|digest| {
                        let next_nid = digest["max_node_id"].as_i64().unwrap_or(0);
                        let next_fid = digest["max_finding_id"].as_i64().unwrap_or(0);
                        let next_states =
                            self.storage.task_intent_states(task_id).unwrap_or_default();
                        let prompt = format!(
                            "请检查当前探索态势并决定下一步派发或收尾：\n{}",
                            serde_json::to_string(&digest).unwrap_or_default()
                        );
                        PlannerRoundInput {
                            msgs: vec![Message::user(prompt)],
                            next_nid,
                            next_fid,
                            next_states,
                        }
                    })
                } else {
                    self.storage
                        .planner_delta_digest(
                            task_id,
                            last_node_id,
                            last_finding_id,
                            &last_intent_states,
                        )
                        .ok()
                        .map(|delta| {
                            let mut msgs = planner_messages.clone();
                            msgs.push(Message::user(format!(
                                "【增量探索态势更新】\n{}",
                                serde_json::to_string(&delta.payload).unwrap_or_default()
                            )));
                            PlannerRoundInput {
                                msgs,
                                next_nid: delta.max_node_id,
                                next_fid: delta.max_finding_id,
                                next_states: delta.intent_states,
                            }
                        })
                };

                if let Some(PlannerRoundInput {
                    msgs: round_msgs,
                    next_nid,
                    next_fid,
                    next_states,
                }) = round_input
                {
                    let (round_c_tx, round_c_rx) =
                        watch::channel(*cancel_rx.borrow() || *paused_rx.borrow());
                    let mut pc = cancel_rx.clone();
                    let mut pp = paused_rx.clone();
                    let round_fwd = tokio::spawn(async move {
                        loop {
                            if *pc.borrow() || *pp.borrow() {
                                let _ = round_c_tx.send(true);
                                break;
                            }
                            tokio::select! {
                                r = pc.changed() => { if r.is_err() { break; } }
                                r = pp.changed() => { if r.is_err() { break; } }
                            }
                        }
                    });
                    let ctx = self.build_tool_ctx_with_conv(
                        task_id,
                        None,
                        "planner",
                        wake.clone(),
                        todolist.clone(),
                        round_c_rx.clone(),
                        None,
                        None,
                        0,
                        "planner",
                        "Planner",
                        "",
                    );
                    let res = run_agent_loop_with_messages(
                        prov,
                        sys,
                        round_msgs,
                        tools,
                        ctx,
                        RunOptions {
                            max_turns: 10,
                            timeout: Duration::from_secs(180),
                            context_window_chars: self.token_opt.context_fold_chars(),
                            max_tokens: Some(8192),
                            distill_outputs: self.token_opt.tool_output_distill(),
                            stats: Some(self.token_stats.clone()),
                            session_id: format!("task-{task_id}-planner"),
                            ..Default::default()
                        },
                        None,
                        round_c_rx,
                    )
                    .await;
                    round_fwd.abort();

                    match res {
                        Ok(rep) => {
                            let clean_end = !rep.aborted
                                && rep.messages.last().is_some_and(|m| {
                                    m.role == Role::Assistant && m.tool_uses().is_empty()
                                });
                            if clean_end {
                                if start_fresh {
                                    planner_epoch_rounds = 1;
                                    planner_prefix_fp = cur_prefix_fp;
                                } else {
                                    planner_epoch_rounds += 1;
                                }
                                planner_messages = rep.messages;
                                last_node_id = next_nid;
                                last_finding_id = next_fid;
                                last_intent_states = next_states;
                            } else {
                                planner_messages.clear();
                                planner_epoch_rounds = 0;
                            }

                            if rep.counters.goal_met {
                                info!(task_id, reason = %rep.counters.goal_met_reason, "task completed by planner");
                                let _ = self.storage.mark_task_assets_done(task_id);
                                if let Some((_, rt)) = self.runtimes.remove(&task_id) {
                                    let _ = rt.cancel_tx.send(true);
                                    rt.planner_wake.notify_waiters();
                                }
                                self.shells.close_for_task(task_id).await;
                                self.processes.reap_task(task_id).await;
                                let eng_cleanup = self.clone();
                                tokio::spawn(async move {
                                    tokio::time::sleep(Duration::from_millis(250)).await;
                                    eng_cleanup.processes.reap_task(task_id).await;
                                    eng_cleanup.processes.remove_task_cgroup(task_id);
                                    crate::workspace::cleanup_workspace_tmp(
                                        &eng_cleanup.data_dir,
                                        task_id,
                                    );

                                    let auto_rpt = eng_cleanup
                                        .storage
                                        .get_setting("auto_plain_report")
                                        .ok()
                                        .flatten()
                                        .as_deref()
                                        != Some("0");
                                    let prov_opt = eng_cleanup.provider_for_task(task_id);
                                    let auto_retest = eng_cleanup
                                        .storage
                                        .get_setting("auto_retest_on_report")
                                        .ok()
                                        .flatten()
                                        .as_deref()
                                        != Some("0");
                                    if auto_rpt && auto_retest && let Some(ref p) = prov_opt {
                                        let (proxy_addr, ca_pem) = eng_cleanup.proxy_settings();
                                        let _ = crate::retester::retest_top_candidates_for_report(
                                            eng_cleanup.storage.clone(),
                                            eng_cleanup.guard.clone(),
                                            eng_cleanup.processes.clone(),
                                            eng_cleanup.current_http_client(),
                                            p.clone(),
                                            Some(task_id),
                                            3,
                                            proxy_addr,
                                            ca_pem,
                                            eng_cleanup.skill_dir.clone(),
                                            eng_cleanup.data_dir.clone(),
                                        )
                                        .await;
                                    }
                                    if auto_rpt
                                        && let Ok(rpt) = crate::plain_report::generate_plain_report(
                                            &eng_cleanup.storage,
                                            prov_opt.as_ref(),
                                            Some(task_id),
                                            None,
                                            None,
                                        )
                                        .await
                                        && let Some(bus) = &eng_cleanup.events
                                    {
                                        let _ = bus.send(ServerEvent::ReportGenerated {
                                            report_id: rpt.id,
                                            task_id: Some(task_id),
                                            title: rpt.title,
                                            ts: safeguard_storage::Storage::now_ts(),
                                        });
                                    }

                                    let auto_evo = eng_cleanup
                                        .storage
                                        .get_setting("auto_evolve")
                                        .ok()
                                        .flatten()
                                        .as_deref()
                                        != Some("0");
                                    if auto_evo
                                        && let Ok(props) = crate::evolution::analyze_and_propose(
                                            &eng_cleanup.storage,
                                            &eng_cleanup.skill_dir,
                                            prov_opt.as_ref(),
                                            Some(task_id),
                                        )
                                        .await
                                        && !props.is_empty()
                                        && let Some(bus) = &eng_cleanup.events
                                    {
                                        let _ = bus.send(ServerEvent::EvolutionProposed {
                                            count: props.len(),
                                            ts: safeguard_storage::Storage::now_ts(),
                                        });
                                    }
                                });
                                self.promote_queued().await;
                                break;
                            }
                            if rep.counters.intents_spawned > 0 {
                                wake.notify_waiters();
                            } else if !rep.counters.goal_met
                                && !rep.aborted
                                && let Ok(after_snap) = self.storage.planner_state_snapshot(task_id)
                                && after_snap.open_intents == 0
                                && after_snap.running_intents == 0
                                && after_snap.goals_open > 0
                            {
                                let meta = serde_json::json!({
                                    "anomaly": "planner_idle",
                                    "round": round_no,
                                    "goals_open": after_snap.goals_open,
                                });
                                let idle_sum = format!(
                                    "Planner 第 {round_no} 轮空转：未派发新意图且无进行中任务（尚有 {} 个未完成目标）",
                                    after_snap.goals_open
                                );
                                let act_id = self
                                    .storage
                                    .record_activity(&NewActivity {
                                        task_id,
                                        worker: "planner".into(),
                                        kind: "planner_idle".into(),
                                        tool: "planner".into(),
                                        summary: idle_sum.clone(),
                                        agent_key: "planner".into(),
                                        meta: meta.clone(),
                                        ..Default::default()
                                    })
                                    .ok()
                                    .map(|ev| ev.id);
                                if let Some(bus) = &self.events {
                                    let _ = bus.send(ServerEvent::Activity {
                                        id: act_id,
                                        task_id,
                                        node_id: None,
                                        worker: "planner".into(),
                                        kind: "planner_idle".into(),
                                        tool: "planner".into(),
                                        is_error: false,
                                        summary: idle_sum,
                                        detail_preview: String::new(),
                                        span_id: String::new(),
                                        parent_span_id: String::new(),
                                        agent_key: "planner".into(),
                                        duration_ms: 0,
                                        meta,
                                        ts: Storage::now_ts(),
                                    });
                                }
                            }
                        }
                        Err(e) => {
                            planner_messages.clear();
                            planner_epoch_rounds = 0;
                            warn!(task_id, error = %e, "planner round failed");
                        }
                    }
                }
            }

            // Wait until next graph change (debounced) or periodic heartbeat check.
            tokio::select! {
                _ = cancel_rx.changed() => {}
                _ = paused_rx.changed() => {}
                _ = wake.notified() => {
                    tokio::time::sleep(Duration::from_millis(80)).await;
                }
                _ = tokio::time::sleep(Duration::from_secs(30)) => {}
            }
        }
    }

    async fn worker_loop(
        self: Arc<Self>,
        task_id: i64,
        worker_idx: usize,
        wake: Arc<Notify>,
        todolist: Arc<Mutex<Vec<TodoItem>>>,
        mut cancel_rx: watch::Receiver<bool>,
        mut paused_rx: watch::Receiver<bool>,
    ) {
        let worker_name = format!("worker-{worker_idx}");
        loop {
            if *cancel_rx.borrow() || self.deleting_tasks.contains_key(&task_id) {
                break;
            }
            if *paused_rx.borrow() {
                tokio::select! {
                    _ = cancel_rx.changed() => continue,
                    _ = paused_rx.changed() => continue,
                }
            }

            let Some(prov) = self.provider_for_task(task_id) else {
                tokio::select! {
                    _ = cancel_rx.changed() => continue,
                    _ = tokio::time::sleep(Duration::from_millis(200)) => continue,
                }
            };

            let Ok(Some(task)) = self.storage.get_task(task_id) else {
                break;
            };
            if task.status.is_terminal() {
                break;
            }
            if task.status == TaskStatus::Settling {
                tokio::select! {
                    _ = cancel_rx.changed() => break,
                    _ = tokio::time::sleep(Duration::from_millis(250)) => continue,
                }
            }

            let Ok(Some(intent)) = self.storage.claim_next_intent(task_id, &worker_name) else {
                tokio::select! {
                    _ = cancel_rx.changed() => break,
                    _ = paused_rx.changed() => continue,
                    _ = wake.notified() => continue,
                    _ = tokio::time::sleep(Duration::from_millis(250)) => continue,
                }
            };
            let intent_agent_key = intent
                .payload
                .get("agent_key")
                .and_then(|v| v.as_str())
                .map(str::trim)
                .filter(|s| !s.is_empty())
                .map(str::to_string);
            let routed_agent = intent_agent_key
                .as_deref()
                .and_then(|ak| self.storage.get_agent(ak).ok().flatten())
                .filter(|ag| ag.enabled);
            let agent_opt = routed_agent
                .or_else(|| self.storage.get_agent(&task.agent_key).ok().flatten());
            let effective_worker_name = match agent_opt.as_ref() {
                Some(ag) if intent_agent_key.is_some() && ag.key != "worker" => {
                    format!("{worker_name}@{}", ag.key)
                }
                _ => worker_name.clone(),
            };
            let eff_prov = agent_opt
                .as_ref()
                .and_then(|a| a.llm_profile_id)
                .and_then(|pid| self.provider_for_profile(Some(pid)))
                .unwrap_or_else(|| prov.clone());

            if let Some(bus) = &self.events {
                let _ = bus.send(ServerEvent::IntentUpdate {
                    task_id,
                    intent_id: intent.id,
                    state: "running".into(),
                    owner: effective_worker_name.clone(),
                    summary: intent.summary.clone(),
                    ts: Storage::now_ts(),
                });
            }

            let anchors = self.storage.list_intent_anchor_ids(intent.id).unwrap_or_default();
            let anchor_assets = self.storage.get_assets_by_ids(&anchors).unwrap_or_default();
            let target_domains: Vec<&'static str> = {
                let mut doms = Vec::new();
                for a in &anchor_assets {
                    for &d in domains_for_asset_category(a.category) {
                        if !doms.contains(&d) {
                            doms.push(d);
                        }
                    }
                }
                doms
            };
            let constraints = self.storage.list_task_constraints(task_id).unwrap_or_default();
            let (sys, tools, agent_max_turns, agent_timeout_secs) = if let Some(ref ag) = agent_opt
                && ag.key != "worker"
            {
                let skills = filter_skills_for_domains(
                    &resolve_skills_for_agent(&self.skill_dir, ag),
                    &target_domains,
                );
                let scripts = self.storage.list_custom_tools().unwrap_or_default();
                let mut ctx_str = format!("总目标：{}\n", task.goal);
                if !constraints.is_empty() {
                    ctx_str.push_str("操作约束：\n");
                    for c in &constraints {
                        ctx_str.push_str(&format!("- [{}] {}\n", c.kind, c.text));
                    }
                }
                (
                    agent_system_prompt_for(ag, &ctx_str, &skills, &scripts),
                    resolve_tools_for_agent(&self.storage, ag),
                    ag.max_turns.clamp(4, 64) as usize,
                    ag.timeout_seconds.clamp(30, 1800) as u64,
                )
            } else {
                let raw_skills = agent_opt
                    .as_ref()
                    .map(|ag| resolve_skills_for_agent(&self.skill_dir, ag))
                    .unwrap_or_else(|| load_skills(&self.skill_dir));
                let skills = filter_skills_for_domains(&raw_skills, &target_domains);
                let sys_p = worker_system_prompt_for(&self.storage, &task.goal, &constraints, &skills);
                let tools_p = agent_opt
                    .as_ref()
                    .map(|ag| resolve_tools_for_agent(&self.storage, ag))
                    .unwrap_or_else(|| worker_tool_defs_with_mcp(&self.storage));
                let mt = agent_opt
                    .as_ref()
                    .map(|ag| ag.max_turns.clamp(4, 64) as usize)
                    .unwrap_or(20);
                let to = agent_opt
                    .as_ref()
                    .map(|ag| ag.timeout_seconds.clamp(30, 1800) as u64)
                    .unwrap_or(300);
                (sys_p, tools_p, mt, to)
            };
            let active_hints = self
                .storage
                .list_active_hints(task_id)
                .unwrap_or_default();

            let payload_str = intent.payload.to_string();
            let payload_trimmed = payload_str.trim();
            let omit_payload = intent.payload.is_null()
                || intent.payload.as_object().is_some_and(|m| m.is_empty())
                || intent
                    .payload
                    .as_str()
                    .is_some_and(|s| s.trim().is_empty() || s.trim() == intent.summary.trim())
                || payload_trimmed == intent.summary.trim();
            let mut prompt = if omit_payload {
                format!(
                    "已领取意图 #{}: {}\n锚定资产 IDs: {:?}",
                    intent.id, intent.summary, anchors
                )
            } else {
                let capped_payload = truncate_utf8(payload_trimmed, 4_000);
                format!(
                    "已领取意图 #{}: {}\n锚定资产 IDs: {:?}\nPayload: {}",
                    intent.id, intent.summary, anchors, capped_payload
                )
            };
            if !anchor_assets.is_empty() {
                prompt.push_str("\n\n[预加载锚定资产详情]");
                for a in &anchor_assets {
                    prompt.push_str(&format!(
                        "\n- #{} {} {}:{}{} status={} title={:?} tech={:?}",
                        a.id,
                        a.proto_or_method,
                        a.host,
                        a.port,
                        a.path,
                        a.status_code,
                        a.title,
                        a.props.technologies
                    ));
                }
            }
            if !active_hints.is_empty() {
                prompt.push_str("\n\n[历史策略提示]");
                for h in active_hints.iter().take(8) {
                    prompt.push_str(&format!("\n- {}", h.summary));
                }
            }

            let (steer_tx, steer_rx) = mpsc::channel(8);
            let (ic_tx, ic_rx) = watch::channel(*cancel_rx.borrow() || *paused_rx.borrow());
            self.intent_steer.insert(intent.id, steer_tx);
            self.intent_cancel.insert(intent.id, ic_tx);
            self.running_workers
                .insert(intent.id, (task_id, intent.summary.clone()));

            // Propagate task cancellation or pause into per-intent cancellation watcher
            let mut task_c = cancel_rx.clone();
            let mut task_p = paused_rx.clone();
            let was_paused = Arc::new(AtomicBool::new(*task_p.borrow()));
            let was_paused_fwd = was_paused.clone();
            let ic_tx_fwd = self.intent_cancel.get(&intent.id).map(|e| e.value().clone());
            let fwd_handle = tokio::spawn(async move {
                loop {
                    if *task_p.borrow() {
                        was_paused_fwd.store(true, Ordering::Relaxed);
                    }
                    if *task_c.borrow() || *task_p.borrow() {
                        if let Some(tx) = ic_tx_fwd {
                            let _ = tx.send(true);
                        }
                        break;
                    }
                    tokio::select! {
                        r = task_c.changed() => {
                            if r.is_err() { break; }
                        }
                        r = task_p.changed() => {
                            if r.is_err() { break; }
                        }
                    }
                }
            });

            // RAII drop guard guarantees DashMap cleanup & forwarder abort even if worker_loop is aborted.
            struct IntentCleanupGuard<'a> {
                eng: &'a ExplorationEngine,
                intent_id: i64,
                fwd_abort: tokio::task::AbortHandle,
            }
            impl Drop for IntentCleanupGuard<'_> {
                fn drop(&mut self) {
                    self.fwd_abort.abort();
                    self.eng.running_workers.remove(&self.intent_id);
                    self.eng.intent_steer.remove(&self.intent_id);
                    self.eng.intent_cancel.remove(&self.intent_id);
                }
            }
            let _intent_guard = IntentCleanupGuard {
                eng: &self,
                intent_id: intent.id,
                fwd_abort: fwd_handle.abort_handle(),
            };

            let eff_agent_key = agent_opt
                .as_ref()
                .map(|a| a.key.as_str())
                .unwrap_or("worker");
            let eff_agent_name = agent_opt
                .as_ref()
                .map(|a| a.name.as_str())
                .unwrap_or(effective_worker_name.as_str());
            let intent_span_root = format!("intent-{}", intent.id);
            let mut steer_opt = Some(steer_rx);
            let mut last_res = None;
            for attempt in 0..3u64 {
                let ctx = self.build_tool_ctx_with_conv(
                    task_id,
                    Some(intent.id),
                    &effective_worker_name,
                    wake.clone(),
                    todolist.clone(),
                    ic_rx.clone(),
                    None,
                    None,
                    0,
                    eff_agent_key,
                    eff_agent_name,
                    &intent_span_root,
                );
                let res = run_agent_loop(
                    eff_prov.clone(),
                    sys.clone(),
                    prompt.clone(),
                    tools.clone(),
                    ctx,
                    RunOptions {
                        max_turns: agent_max_turns,
                        timeout: Duration::from_secs(agent_timeout_secs),
                        context_window_chars: self.token_opt.context_fold_chars(),
                        max_tokens: None,
                        distill_outputs: self.token_opt.tool_output_distill(),
                        stats: Some(self.token_stats.clone()),
                        session_id: format!("task-{task_id}-intent-{}", intent.id),
                        ..Default::default()
                    },
                    steer_opt.take(),
                    ic_rx.clone(),
                )
                .await;
                match res {
                    Ok(rep) => {
                        last_res = Some(Ok(rep));
                        break;
                    }
                    Err(e) if e.transient && attempt < 2 && !*ic_rx.borrow() => {
                        #[cfg(test)]
                        const WORKER_RETRY_SECS: [u64; 2] = [0, 0];
                        #[cfg(not(test))]
                        const WORKER_RETRY_SECS: [u64; 2] = [5, 15];
                        let delay_secs = WORKER_RETRY_SECS[attempt as usize];
                        warn!(
                            task_id,
                            intent_id = intent.id,
                            attempt = attempt + 1,
                            delay_secs,
                            error = %e,
                            "transient worker LLM error, retrying"
                        );
                        let mut sleep_cancel_rx = ic_rx.clone();
                        tokio::select! {
                            _ = tokio::time::sleep(Duration::from_secs(delay_secs)) => {}
                            _ = crate::process::wait_cancelled(&mut sleep_cancel_rx) => {
                                last_res = Some(Err(e));
                                break;
                            }
                        }
                        if *ic_rx.borrow() {
                            last_res = Some(Err(e));
                            break;
                        }
                        let (new_tx, new_rx) = mpsc::channel(8);
                        self.intent_steer.insert(intent.id, new_tx);
                        steer_opt = Some(new_rx);
                        last_res = Some(Err(e));
                    }
                    Err(e) => {
                        last_res = Some(Err(e));
                        break;
                    }
                }
            }

            drop(_intent_guard);
            self.shells.close_for_intent(intent.id).await;
            self.processes.reap_intent(intent.id).await;
            crate::workspace::cleanup_workspace_scratch_scope(
                &self.data_dir,
                task_id,
                &format!("intent-{}", intent.id),
            );

            let paused_abort = self
                .storage
                .get_task(task_id)
                .ok()
                .flatten()
                .is_some_and(|t| t.status == TaskStatus::Paused)
                || (was_paused.load(Ordering::Relaxed) && !*cancel_rx.borrow());
            let final_state = match last_res.expect("at least one attempt") {
                Ok(rep) if rep.aborted => {
                    if paused_abort {
                        "open"
                    } else {
                        "stopped"
                    }
                }
                Ok(rep) => {
                    let writes = rep.counters.facts_written
                        + rep.counters.assets_written
                        + rep.counters.findings_written;
                    if writes == 0 { "exhausted" } else { "done" }
                }
                Err(e) => {
                    warn!(task_id, intent_id = intent.id, error = %e, "worker intent failed");
                    "blocked"
                }
            };
            let _ = self.storage.update_node_state(intent.id, final_state);
            if let Some(bus) = &self.events {
                let _ = bus.send(ServerEvent::IntentUpdate {
                    task_id,
                    intent_id: intent.id,
                    state: final_state.to_string(),
                    owner: effective_worker_name,
                    summary: intent.summary.clone(),
                    ts: Storage::now_ts(),
                });
            }
            wake.notify_one();
        }
    }

    fn format_findings_context_blocks(
        &self,
        finding_ids: &[i64],
        heading: &str,
        intro: &str,
    ) -> Option<String> {
        let locked_findings = self
            .storage
            .list_findings_by_ids(finding_ids, false)
            .ok()?;
        if locked_findings.is_empty() {
            return None;
        }
        let mut blocks: Vec<String> = Vec::new();
        for f in locked_findings.iter().take(12) {
            let asset_line = f
                .asset_id
                .and_then(|aid| self.storage.get_asset(aid).ok().flatten())
                .map(|a| format!("{} (asset#{}, port {}, HTTP {})", a.host, a.id, a.port, a.status_code))
                .unwrap_or_else(|| "未绑定资产".into());
            let retest_line = self
                .storage
                .list_finding_retests(f.id)
                .ok()
                .and_then(|mut rts| rts.pop())
                .map(|r| format!("{} · {}", r.verdict, truncate_utf8(&r.summary, 160)))
                .unwrap_or_else(|| "暂无人工/LLM 复测".into());
            let val_str = serde_json::to_string(&f.valuation).unwrap_or_else(|_| "{}".into());
            let ev_str = serde_json::to_string(&f.evidence).unwrap_or_else(|_| "{}".into());
            blocks.push(format!(
                "### 战果 #{} — {}\n\
                 - 严重度/状态：{}/{} | 漏斗阶段：{} | 活体：{} | 价值层级：{} | 领域：{}\n\
                 - 验证器：{} | 流量锚点：{} | 关联任务：{}\n\
                 - 源资产：{}\n\
                 - 估值画像：{}\n\
                 - 摘要：{}\n\
                 - 最近复测：{}\n\
                 - 关键证据：{}",
                f.id,
                f.title,
                f.severity.as_str(),
                f.status,
                f.stage,
                f.liveness,
                f.value_tier,
                f.domain,
                if f.verifier_id.is_empty() { "未匹配" } else { &f.verifier_id },
                f.proof_traffic_id
                    .map(|t| format!("traffic#{t}"))
                    .unwrap_or_else(|| "无".into()),
                f.task_id
                    .map(|t| format!("task#{t}"))
                    .unwrap_or_else(|| "无".into()),
                asset_line,
                truncate_utf8(&val_str, 400),
                truncate_utf8(&f.summary, 400),
                retest_line,
                truncate_utf8(&ev_str, 1600),
            ));
        }
        Some(format!(
            "## {} (共 {} 条)]\n{}\n\n{}",
            heading,
            locked_findings.len(),
            intro,
            blocks.join("\n\n")
        ))
    }

    fn detect_mentioned_agents(&self, text: &str, self_key: &str) -> Vec<(String, String)> {
        let mut agents = self.storage.list_agents().unwrap_or_default();
        agents.retain(|a| a.enabled && a.key != self_key);
        agents.sort_by(|a, b| a.key.cmp(&b.key));
        let is_boundary = |ch: char| !ch.is_ascii_alphanumeric() && ch != '_' && ch != '-' && ch != '.';

        let mut matched = Vec::new();
        for ag in agents {
            let key_lower = ag.key.to_ascii_lowercase();
            let hay_lower = text.to_ascii_lowercase();
            let mut search_from = 0usize;
            let mut found = false;
            while let Some(pos) = hay_lower[search_from..].find('@') {
                let at_idx = search_from + pos;
                let before_ok = text[..at_idx].chars().next_back().is_none_or(is_boundary);
                let rest = &hay_lower[at_idx + 1..];
                if before_ok
                    && rest.starts_with(&key_lower)
                    && rest[key_lower.len()..].chars().next().is_none_or(is_boundary)
                {
                    found = true;
                    break;
                }
                search_from = at_idx + 1;
            }
            if found {
                matched.push((ag.key, ag.name));
            }
        }
        matched
    }

    pub async fn delegate_to_agent(
        self: &Arc<Self>,
        req: DelegateAgentReq,
    ) -> Result<DelegateAgentOutcome, String> {
        if req.delegation_depth >= MAX_DELEGATION_DEPTH {
            return Err("已达最大 Agent 联动嵌套深度 (2)，请直接执行或基于已有结果作答".into());
        }

        let target_key = req.target_agent_key.trim();
        let caller_base = req
            .caller_worker
            .rsplit('@')
            .next()
            .unwrap_or(req.caller_worker.as_str())
            .trim();
        let caller_is_worker = caller_base.starts_with("worker-") || caller_base == "worker";
        if target_key.is_empty()
            || target_key == caller_base
            || (target_key == "worker" && caller_is_worker)
        {
            return Err("不能委派给自己，请直接执行或选择其他专家 Agent".into());
        }

        let target = self
            .storage
            .get_agent(target_key)
            .map_err(|e| e.to_string())?;
        let Some(target) = target.filter(|a| a.enabled) else {
            let mut available: Vec<String> = self
                .storage
                .list_agents()
                .unwrap_or_default()
                .into_iter()
                .filter(|a| a.enabled && a.key != caller_base)
                .map(|a| format!("`{}`({})", a.key, a.name))
                .collect();
            available.sort();
            return Err(format!(
                "目标 Agent `{target_key}` 不存在或未启用；当前可用协作专家：{}",
                if available.is_empty() {
                    "无".into()
                } else {
                    available.join("、")
                }
            ));
        };

        let Some(prov) = self
            .provider_for_profile(target.llm_profile_id)
            .or_else(|| (req.task_id > 0).then(|| self.provider_for_task(req.task_id)).flatten())
            .or_else(|| self.provider())
        else {
            return Err(format!("目标 Agent `{}` 未配置可用的 LLM 模型配置", target.key));
        };

        let next_depth = req.delegation_depth.saturating_add(1);
        let mut tools = resolve_tools_for_agent(&self.storage, &target);
        if next_depth >= MAX_DELEGATION_DEPTH {
            tools.retain(|t| t.name != "delegate_agent" && t.name != "delegate_parallel");
        }
        let skills = resolve_skills_for_agent(&self.skill_dir, &target);
        let scripts = self.storage.list_custom_tools().unwrap_or_default();

        let (max_turns, timeout) = effective_delegate_budget(
            req.conversation_id.is_some(),
            target.max_turns,
            target.timeout_seconds,
            req.max_turns_override,
        );

        let mut delegated_ctx = format!(
            "## 上级委派联动上下文\n\
             - 委派发起方：{}\n\
             - 协作层级：第 {} 层（最大 {} 层）\n\
             - 绑定任务 ID：{}",
            req.caller_worker,
            next_depth,
            MAX_DELEGATION_DEPTH,
            if req.task_id > 0 {
                format!("#{}", req.task_id)
            } else {
                "全局对话".into()
            }
        );
        if req.conversation_id.is_some() {
            delegated_ctx.push_str(&format!(
                "\n- 交互时效约束：当前为实时交互对话委派（最多 {max_turns} 轮 / {}s），如遇外部接口持续 429 限流或重复空结果，请尽快换路或直接基于已有实测证据收敛汇报，避免长耗时阻塞。",
                timeout.as_secs()
            ));
        }
        if !req.extra_context.trim().is_empty() {
            delegated_ctx.push_str("\n- 补充背景与约束：\n");
            delegated_ctx.push_str(req.extra_context.trim());
        }
        if !req.finding_ids.is_empty()
            && let Some(findings_ctx) = self.format_findings_context_blocks(
                &req.finding_ids,
                "[本次委派关联战果",
                "请重点围绕以下关联战果完成实测或分析，并返回真实、可复现的明文结论：",
            )
        {
            delegated_ctx.push_str("\n\n");
            delegated_ctx.push_str(&findings_ctx);
        }

        let system = agent_system_prompt_for(&target, &delegated_ctx, &skills, &scripts);
        let user_prompt = format!(
            "【Agent 协作委派子任务】\n请严格完成以下委托并直接交付清晰、真实、结构化的最终结论（不得捏造未测事实）：\n\n{}",
            req.task_prompt.trim()
        );

        let handoff_span_id = next_span_id("handoff");
        let handoff_meta = serde_json::json!({
            "target_agent_key": target.key,
            "target_agent_name": target.name,
            "caller_worker": req.caller_worker,
        });
        record_conv_step(
            self.events.as_ref(),
            req.live_steps.as_ref(),
            req.conversation_id,
            LiveConvStep {
                call_id: handoff_span_id.clone(),
                parent_call_id: req.parent_span_id.clone(),
                agent_key: target.key.clone(),
                agent_name: target.name.clone(),
                phase: "handoff_start".into(),
                turn: 1,
                tool: "delegate_agent".into(),
                input_preview: truncate_utf8(req.task_prompt.trim(), 240).to_string(),
                output_preview: String::new(),
                summary: format!(
                    "委派 {}：{}",
                    target.name,
                    truncate_utf8(req.task_prompt.trim(), 120)
                ),
                is_error: false,
                duration_ms: 0,
                ts: Storage::now_ts(),
            },
        );
        if req.task_id > 0 {
            let sum = format!(
                "{} → 委派 `{}`：{}",
                req.caller_worker,
                target.key,
                truncate_utf8(req.task_prompt.trim(), 100)
            );
            let act_id = self
                .storage
                .record_activity(&NewActivity {
                    task_id: req.task_id,
                    node_id: req.owner_node_id,
                    worker: req.caller_worker.clone(),
                    kind: "handoff_start".into(),
                    tool: "delegate_agent".into(),
                    is_error: false,
                    summary: sum.clone(),
                    detail: req.task_prompt.clone(),
                    span_id: handoff_span_id.clone(),
                    parent_span_id: req.parent_span_id.clone(),
                    agent_key: target.key.clone(),
                    duration_ms: 0,
                    meta: handoff_meta.clone(),
                    ..Default::default()
                })
                .ok()
                .map(|ev| ev.id);
            if let Some(bus) = &self.events {
                let _ = bus.send(ServerEvent::Activity {
                    id: act_id,
                    task_id: req.task_id,
                    node_id: req.owner_node_id,
                    worker: req.caller_worker.clone(),
                    kind: "handoff_start".into(),
                    tool: "delegate_agent".into(),
                    is_error: false,
                    summary: sum,
                    detail_preview: truncate_utf8(req.task_prompt.trim(), 200).to_string(),
                    span_id: handoff_span_id.clone(),
                    parent_span_id: req.parent_span_id.clone(),
                    agent_key: target.key.clone(),
                    duration_ms: 0,
                    meta: handoff_meta.clone(),
                    ts: Storage::now_ts(),
                });
            }
        }

        let wake = (req.task_id > 0)
            .then(|| self.runtimes.get(&req.task_id).map(|r| r.planner_wake.clone()))
            .flatten()
            .unwrap_or_else(|| Arc::new(Notify::new()));
        let ctx = self.build_tool_ctx_with_conv(
            req.task_id.max(0),
            req.owner_node_id,
            &target.key,
            wake,
            Arc::new(Mutex::new(Vec::new())),
            req.cancel_rx.clone(),
            req.conversation_id,
            req.live_steps.clone(),
            next_depth,
            &target.key,
            &target.name,
            &handoff_span_id,
        );

        let t0 = std::time::Instant::now();
        let res = Box::pin(run_agent_loop_with_messages(
            prov,
            system,
            vec![Message::user(user_prompt)],
            tools,
            ctx,
            RunOptions {
                max_turns,
                timeout,
                context_window_chars: self.token_opt.context_fold_chars(),
                max_tokens: None,
                distill_outputs: self.token_opt.tool_output_distill(),
                stats: Some(self.token_stats.clone()),
                session_id: format!("delegate-{}-to-{}", caller_base, target.key),
                mode: RunMode::InteractiveChat,
                conversation_id: req.conversation_id,
                live_steps: req.live_steps.clone(),
                synthesis_timeout: Some(Duration::from_secs(90)),
            },
            None,
            req.cancel_rx,
        ))
        .await;
        let duration_ms = t0.elapsed().as_millis() as u64;

        let outcome = match res {
            Ok(rep) => {
                let status = if rep.aborted { "aborted" } else { "completed" }.to_string();
                let summary = if rep.final_text.trim().is_empty() {
                    format!(
                        "{} 完成 {} 项工具调用（状态：{status}）。",
                        target.name,
                        rep.tool_traces.len()
                    )
                } else {
                    rep.final_text
                };
                Ok(DelegateAgentOutcome {
                    agent_key: target.key.clone(),
                    agent_name: target.name.clone(),
                    status,
                    duration_ms,
                    tool_calls_count: rep.tool_traces.len(),
                    summary,
                    tool_traces: rep.tool_traces,
                })
            }
            Err(e) => Err(format!("{} 执行失败：{}", target.name, e)),
        };

        let (is_err, step_sum) = match &outcome {
            Ok(o) => (
                o.status != "completed",
                format!(
                    "{} 已返回（{} 步）· {}",
                    o.agent_name,
                    o.tool_calls_count,
                    truncate_utf8(o.summary.trim(), 140)
                ),
            ),
            Err(e) => (true, e.clone()),
        };
        record_conv_step(
            self.events.as_ref(),
            req.live_steps.as_ref(),
            req.conversation_id,
            LiveConvStep {
                call_id: handoff_span_id.clone(),
                parent_call_id: req.parent_span_id.clone(),
                agent_key: target.key.clone(),
                agent_name: target.name.clone(),
                phase: "handoff_done".into(),
                turn: 1,
                tool: "delegate_agent".into(),
                input_preview: String::new(),
                output_preview: outcome
                    .as_ref()
                    .map(|o| truncate_utf8(&o.summary, 400).to_string())
                    .unwrap_or_default(),
                summary: step_sum.clone(),
                is_error: is_err,
                duration_ms,
                ts: Storage::now_ts(),
            },
        );
        if req.task_id > 0 {
            let act_id = self
                .storage
                .record_activity(&NewActivity {
                    task_id: req.task_id,
                    node_id: req.owner_node_id,
                    worker: req.caller_worker.clone(),
                    kind: "handoff_done".into(),
                    tool: "delegate_agent".into(),
                    is_error: is_err,
                    summary: step_sum.clone(),
                    detail: outcome
                        .as_ref()
                        .map(|o| o.summary.clone())
                        .unwrap_or_else(|e| e.clone()),
                    span_id: handoff_span_id.clone(),
                    parent_span_id: req.parent_span_id.clone(),
                    agent_key: target.key.clone(),
                    duration_ms,
                    meta: handoff_meta.clone(),
                    ..Default::default()
                })
                .ok()
                .map(|ev| ev.id);
            if let Some(bus) = &self.events {
                let _ = bus.send(ServerEvent::Activity {
                    id: act_id,
                    task_id: req.task_id,
                    node_id: req.owner_node_id,
                    worker: req.caller_worker,
                    kind: "handoff_done".into(),
                    tool: "delegate_agent".into(),
                    is_error: is_err,
                    summary: step_sum,
                    detail_preview: outcome
                        .as_ref()
                        .map(|o| truncate_utf8(&o.summary, 200).to_string())
                        .unwrap_or_default(),
                    span_id: handoff_span_id,
                    parent_span_id: req.parent_span_id,
                    agent_key: target.key,
                    duration_ms,
                    meta: handoff_meta,
                    ts: Storage::now_ts(),
                });
            }
        }

        outcome
    }

    fn build_tool_ctx(
        self: &Arc<Self>,
        task_id: i64,
        owner_node_id: Option<i64>,
        worker_name: &str,
        planner_wake: Arc<Notify>,
        todolist: Arc<Mutex<Vec<TodoItem>>>,
        cancel_rx: watch::Receiver<bool>,
    ) -> Arc<ToolContext> {
        self.build_tool_ctx_with_conv(
            task_id,
            owner_node_id,
            worker_name,
            planner_wake,
            todolist,
            cancel_rx,
            None,
            None,
            0,
            worker_name,
            "",
            "",
        )
    }

    #[allow(clippy::too_many_arguments)]
    fn build_tool_ctx_with_conv(
        self: &Arc<Self>,
        task_id: i64,
        owner_node_id: Option<i64>,
        worker_name: &str,
        planner_wake: Arc<Notify>,
        todolist: Arc<Mutex<Vec<TodoItem>>>,
        cancel_rx: watch::Receiver<bool>,
        conversation_id: Option<i64>,
        live_steps: Option<Arc<Mutex<Vec<LiveConvStep>>>>,
        delegation_depth: u8,
        agent_key: &str,
        agent_name: &str,
        parent_span_id: &str,
    ) -> Arc<ToolContext> {
        let (proxy_addr, ca_pem_path) = self.proxy_settings();
        Arc::new(ToolContext {
            storage: self.storage.clone(),
            guard: self.guard.clone(),
            shells: self.shells.clone(),
            processes: self.processes.clone(),
            http_client: self.current_http_client(),
            task_id,
            owner_node_id,
            worker_name: worker_name.to_string(),
            data_dir: self.data_dir.clone(),
            proxy_addr,
            ca_pem_path,
            skill_dir: self.skill_dir.clone(),
            todolist,
            planner_wake,
            enrich_tx: Some(self.enrich_tx.clone()),
            events: self.events.clone(),
            counters: Mutex::new(RunCounters::default()),
            retest_id: None,
            engine_ctrl: Some(self.clone()),
            read_cache: Some(self.read_cache.clone()),
            token_opt: Some(self.token_opt.clone()),
            token_stats: Some(self.token_stats.clone()),
            verifier: Some(self.verifier.clone()),
            conversation_id,
            live_steps,
            delegation_depth,
            agent_key: agent_key.to_string(),
            agent_name: agent_name.to_string(),
            parent_span_id: parent_span_id.to_string(),
            active_call_id: Mutex::new(String::new()),
            last_child_traces: Mutex::new(Vec::new()),
            cancel_rx,
        })
    }
}

impl EngineControl for ExplorationEngine {
    fn list_running_workers(&self, task_id: i64) -> Vec<(i64, String)> {
        self.running_workers
            .iter()
            .filter(|e| e.value().0 == task_id)
            .map(|e| (*e.key(), e.value().1.clone()))
            .collect()
    }

    fn steer_worker(&self, intent_id: i64, msg: String) -> bool {
        self.steer_intent(intent_id, msg)
    }

    fn kill_worker(&self, intent_id: i64) -> bool {
        self.stop_intent(intent_id)
    }

    fn revive_task(&self, task_id: i64) {
        if let Ok(Some(t)) = self.storage.get_task(task_id)
            && (t.status.is_terminal() || t.status == TaskStatus::Paused)
        {
            if let Some(weak) = self.self_weak.lock().expect("weak lock").clone()
                && let Some(eng) = weak.upgrade()
            {
                tokio::spawn(async move {
                    let _ = eng.resume_task(task_id).await;
                });
                return;
            }
            let _ = self.storage.update_task_status(task_id, TaskStatus::Running);
        }
        if self.runtimes.contains_key(&task_id) {
            self.wake_planner(task_id);
        } else if let Some(weak) = self.self_weak.lock().expect("weak lock").clone()
            && let Some(eng) = weak.upgrade()
        {
            tokio::spawn(async move {
                let _ = eng.start_task(task_id).await;
            });
        }
    }

    fn dispatch_task(
        &self,
        title: String,
        goal: String,
        agent_key: String,
        asset_ids: Vec<i64>,
        collection_ids: Vec<i64>,
        max_workers: usize,
    ) -> Result<i64, String> {
        let task = self
            .storage
            .create_task_full(
                &title,
                &goal,
                "",
                max_workers,
                &collection_ids,
                &asset_ids,
                0,
                &agent_key,
            )
            .map_err(|e| e.to_string())?;
        if let Some(weak) = self.self_weak.lock().expect("weak lock").clone()
            && let Some(eng) = weak.upgrade()
        {
            let tid = task.id;
            tokio::spawn(async move {
                let _ = eng.start_task(tid).await;
            });
        }
        Ok(task.id)
    }

    fn control_task_sync(&self, task_id: i64, action: String) -> Result<(), String> {
        let Some(weak) = self.self_weak.lock().expect("weak lock").clone() else {
            return Err("engine runtime unavailable".into());
        };
        let Some(eng) = weak.upgrade() else {
            return Err("engine dropped".into());
        };
        let act = action.trim().to_ascii_lowercase();
        if !matches!(act.as_str(), "pause" | "resume" | "start" | "stop") {
            return Err(format!("unknown control action: {act}"));
        }
        tokio::spawn(async move {
            match act.as_str() {
                "pause" => {
                    let _ = eng.pause_task(task_id).await;
                }
                "resume" | "start" => {
                    let _ = eng.resume_task(task_id).await;
                }
                "stop" => {
                    let _ = eng.stop_task(task_id).await;
                }
                _ => {}
            }
        });
        Ok(())
    }

    fn continue_task_ctrl(
        &self,
        task_id: i64,
        instruction: Option<String>,
        max_workers: Option<usize>,
    ) -> BoxFuture<'_, Result<serde_json::Value, String>> {
        let weak = self.self_weak.lock().expect("weak lock").clone();
        Box::pin(async move {
            let Some(eng) = weak.and_then(|w| w.upgrade()) else {
                return Err("engine runtime unavailable".into());
            };
            let out = eng
                .continue_task(task_id, instruction.as_deref(), max_workers)
                .await?;
            serde_json::to_value(out).map_err(|e| e.to_string())
        })
    }

    fn provider_for_task_ctrl(&self, task_id: Option<i64>) -> Option<DynProvider> {
        task_id
            .filter(|&id| id > 0)
            .and_then(|id| self.provider_for_task(id))
            .or_else(|| self.provider())
    }

    fn delegate_agent_ctrl(
        &self,
        req: DelegateAgentReq,
    ) -> BoxFuture<'_, Result<DelegateAgentOutcome, String>> {
        let weak = self.self_weak.lock().expect("weak lock").clone();
        Box::pin(async move {
            let Some(eng) = weak.and_then(|w| w.upgrade()) else {
                return Err("engine runtime unavailable".into());
            };
            eng.delegate_to_agent(req).await
        })
    }

    fn provider_for_agent_ctrl(&self, agent_key: &str, task_id: Option<i64>) -> Option<DynProvider> {
        self.storage
            .get_agent(agent_key)
            .ok()
            .flatten()
            .and_then(|a| a.llm_profile_id)
            .and_then(|pid| self.provider_for_profile(Some(pid)))
            .or_else(|| self.provider_for_task_ctrl(task_id))
    }
}

fn compute_prefix_fp(sys: &str, tools: &[ToolDef]) -> u64 {
    use std::hash::{Hash, Hasher};
    let mut h = std::collections::hash_map::DefaultHasher::new();
    sys.hash(&mut h);
    let mut sorted: Vec<&ToolDef> = tools.iter().collect();
    sorted.sort_by(|a, b| a.name.cmp(&b.name));
    sorted.dedup_by(|a, b| a.name == b.name);
    for t in sorted {
        t.name.hash(&mut h);
        t.description.hash(&mut h);
        t.parameters.to_string().hash(&mut h);
    }
    h.finish()
}

fn build_agent_http_client(proxy: Option<&str>, ca_pem: Option<&std::path::Path>) -> Client {
    let mut builder = Client::builder()
        .redirect(reqwest::redirect::Policy::none())
        .timeout(Duration::from_secs(30));
    if let Some(p) = proxy.map(str::trim).filter(|s| !s.is_empty()) {
        let proxy_url = if p.starts_with("http://")
            || p.starts_with("https://")
            || p.starts_with("socks5://")
            || p.starts_with("socks5h://")
        {
            p.to_string()
        } else {
            format!("http://{p}")
        };
        if let Ok(rp) = reqwest::Proxy::all(&proxy_url) {
            builder = builder.proxy(rp);
        }
    }
    if let Some(ca) = ca_pem
        && let Ok(pem) = std::fs::read(ca)
        && let Ok(cert) = reqwest::Certificate::from_pem(&pem)
    {
        builder = builder.add_root_certificate(cert);
    }
    builder.build().unwrap_or_else(|_| {
        Client::builder()
            .redirect(reqwest::redirect::Policy::none())
            .timeout(Duration::from_secs(30))
            .build()
            .expect("fallback http client")
    })
}

pub(crate) fn format_history_assistant_message(
    msg: &ConversationMessage,
    include_tool_digest: bool,
) -> String {
    if !include_tool_digest || msg.tool_calls.is_empty() {
        return msg.content.clone();
    }
    let total = msg.tool_calls.len();
    let format_entry = |tc: &serde_json::Value| -> String {
        let tool = tc
            .get("tool")
            .or_else(|| tc.get("name"))
            .and_then(|v| v.as_str())
            .unwrap_or("unknown");
        let is_err = tc.get("is_error").and_then(|v| v.as_bool()).unwrap_or(false);
        let ms = tc.get("duration_ms").and_then(|v| v.as_u64()).unwrap_or(0);
        let in_raw = tc
            .get("input_preview")
            .and_then(|v| v.as_str())
            .unwrap_or("");
        let out_raw = tc
            .get("output_preview")
            .and_then(|v| v.as_str())
            .unwrap_or("");
        let in_clean = truncate_utf8(in_raw, 100).replace(['\r', '\n'], " ");
        let out_clean = truncate_utf8(out_raw, 140).replace(['\r', '\n'], " ");
        let status = if is_err { "ERR" } else { "ok" };
        format!("- {tool}({in_clean}) -> {status}({ms}ms): {out_clean}")
    };

    let mut lines: Vec<String> = Vec::new();
    if total <= 16 {
        for tc in &msg.tool_calls {
            lines.push(format_entry(tc));
        }
    } else {
        for tc in &msg.tool_calls[..4] {
            lines.push(format_entry(tc));
        }
        lines.push(format!("- ...（中间省略 {} 次调用）...", total - 16));
        for tc in &msg.tool_calls[total - 12..] {
            lines.push(format_entry(tc));
        }
    }
    let joined = lines.join("\n");
    let digest = truncate_utf8(&joined, 2400);
    format!(
        "{}\n\n[上轮已执行工具轨迹摘要（共 {} 次；以下路径与结论已在本轮实测，追问时请直接承接，勿盲目重跑已证伪路径）]\n{}",
        msg.content.trim_end(),
        total,
        digest
    )
}

pub(crate) fn effective_delegate_budget(
    is_interactive: bool,
    target_max_turns: i32,
    target_timeout_seconds: i32,
    max_turns_override: Option<usize>,
) -> (usize, Duration) {
    let (max_default, max_cap, timeout_cap) = if is_interactive {
        (12, 14, 150)
    } else {
        (16, 20, 240)
    };
    let max_turns = max_turns_override
        .unwrap_or_else(|| target_max_turns.clamp(4, max_default) as usize)
        .clamp(2, max_cap);
    let timeout = Duration::from_secs(target_timeout_seconds.clamp(30, timeout_cap) as u64);
    (max_turns, timeout)
}

#[cfg(test)]
mod tests {
    use super::*;
    use serde_json::json;

    #[test]
    fn effective_delegate_budget_caps_interactive_turns_and_timeout() {
        let (turns, dur) = effective_delegate_budget(true, 24, 300, None);
        assert_eq!(turns, 12);
        assert_eq!(dur, Duration::from_secs(150));

        let (turns_over, dur_over) = effective_delegate_budget(true, 24, 300, Some(24));
        assert_eq!(turns_over, 14);
        assert_eq!(dur_over, Duration::from_secs(150));

        let (turns_low, dur_low) = effective_delegate_budget(true, 2, 10, Some(1));
        assert_eq!(turns_low, 2);
        assert_eq!(dur_low, Duration::from_secs(30));

        let (auto_turns, auto_dur) = effective_delegate_budget(false, 24, 300, None);
        assert_eq!(auto_turns, 16);
        assert_eq!(auto_dur, Duration::from_secs(240));

        let (auto_over, _) = effective_delegate_budget(false, 24, 300, Some(24));
        assert_eq!(auto_over, 20);
    }

    #[test]
    fn history_assistant_message_includes_compact_tool_digest_and_bounds_long_traces() {
        let mut traces = Vec::new();
        for i in 0..20 {
            traces.push(json!({
                "tool": if i % 2 == 0 { "traffic_get" } else { "Bash" },
                "input_preview": format!(r#"{{"id":{i}}}"#),
                "output_preview": format!("res-{i}-{}", "A".repeat(200)),
                "is_error": i == 3,
                "duration_ms": 10 + i,
            }));
        }
        let msg = ConversationMessage {
            id: 17,
            conversation_id: 7,
            role: "assistant".into(),
            content: "初步排查结论如下".into(),
            tool_calls: traces,
            created_at: 100,
        };

        assert_eq!(format_history_assistant_message(&msg, false), "初步排查结论如下");

        let with_digest = format_history_assistant_message(&msg, true);
        assert!(with_digest.starts_with("初步排查结论如下\n\n[上轮已执行工具轨迹摘要（共 20 次"));
        assert!(with_digest.contains("中间省略 4 次调用"));
        assert!(with_digest.contains("ERR(13ms)"));
        assert!(with_digest.chars().count() <= 2700);
    }
}
