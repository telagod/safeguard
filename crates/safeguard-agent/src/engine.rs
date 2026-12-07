use std::collections::{HashSet, VecDeque};
use std::path::PathBuf;
use std::sync::atomic::{AtomicBool, AtomicUsize, Ordering};
use std::sync::{Arc, Mutex, Weak};
use std::time::{Duration, SystemTime, UNIX_EPOCH};

use arc_swap::ArcSwapOption;
use dashmap::DashMap;
use reqwest::Client;
use safeguard_core::exploration::{ServerEvent, TaskStatus};
use safeguard_core::skills::load_skills;
use safeguard_guard::GuardEngine;
use safeguard_llm::{DynProvider, Message};
use safeguard_storage::Storage;
use safeguard_storage::orchestration_ext::ConversationMessage;
use tokio::sync::{Notify, broadcast, mpsc, watch};
use tokio::task::JoinHandle;
use tracing::{info, warn};

use crate::capabilities::{resolve_skills_for_agent, resolve_tools_for_agent};
use crate::goals::decompose_task_goals;
use crate::process::{ProcessSupervisor, SandboxStats};
use crate::prompts::{
    agent_system_prompt_for, main_agent_system_prompt_for, planner_system_prompt_static,
    worker_system_prompt_for,
};
use crate::runner::{RunOptions, ToolTraceEntry, run_agent_loop, run_agent_loop_with_messages};
use crate::shell::ShellManager;
use crate::token_opt::{
    ReadToolCache, TokenEfficiencySnapshot, TokenEfficiencyStats, TokenOptConfig,
};
use crate::tools::{
    EngineControl, RunCounters, TodoItem, ToolContext, main_agent_tool_defs,
    planner_tool_defs_with_mcp, worker_tool_defs_with_mcp,
};
use crate::workspace::task_workspace_root;

struct TaskRuntime {
    cancel_tx: watch::Sender<bool>,
    paused_tx: watch::Sender<bool>,
    planner_wake: Arc<Notify>,
    handles: Vec<JoinHandle<()>>,
}

pub struct ExplorationEngine {
    storage: Arc<Storage>,
    guard: Arc<GuardEngine>,
    shells: Arc<ShellManager>,
    processes: Arc<ProcessSupervisor>,
    data_dir: PathBuf,
    provider: ArcSwapOption<DynProvider>,
    profile_providers: DashMap<i64, DynProvider>,
    http_client: Client,
    skill_dir: PathBuf,
    proxy_addr: Arc<Mutex<Option<String>>>,
    ca_pem_path: Arc<Mutex<Option<PathBuf>>>,
    global_proxy: Arc<Mutex<Option<String>>>,
    traffic_capture: AtomicBool,
    events: Option<broadcast::Sender<ServerEvent>>,
    runtimes: Arc<DashMap<i64, TaskRuntime>>,
    queued_tasks: Mutex<VecDeque<i64>>,
    max_concurrent_tasks: AtomicUsize,
    intent_steer: DashMap<i64, mpsc::Sender<String>>,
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
        let engine = Self {
            storage,
            guard,
            shells,
            processes,
            data_dir,
            provider: ArcSwapOption::empty(),
            profile_providers: DashMap::new(),
            http_client: Client::builder()
                .timeout(Duration::from_secs(30))
                .build()
                .expect("http client"),
            skill_dir,
            proxy_addr: Arc::new(Mutex::new(None)),
            ca_pem_path: Arc::new(Mutex::new(None)),
            global_proxy: Arc::new(Mutex::new(None)),
            traffic_capture: AtomicBool::new(true),
            events,
            runtimes: Arc::new(DashMap::new()),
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
        };
        engine.ensure_enricher_started();
        engine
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
        let http = self.http_client.clone();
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
                if let Err(e) =
                    crate::enrich::enrich_assets(storage.clone(), http.clone(), Some(batch), 64, 8)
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

    pub fn set_global_proxy(&self, proxy: Option<String>) {
        *self.global_proxy.lock().expect("global proxy lock") =
            proxy.map(|s| s.trim().to_string()).filter(|s| !s.is_empty());
    }

    pub fn set_traffic_capture(&self, enabled: bool) {
        self.traffic_capture.store(enabled, Ordering::Relaxed);
    }

    pub fn skill_dir(&self) -> &PathBuf {
        &self.skill_dir
    }

    pub fn queued_len(&self) -> usize {
        self.queued_tasks.lock().expect("queue lock").len()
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
        *self.proxy_addr.lock().expect("proxy lock") = addr;
        *self.ca_pem_path.lock().expect("ca lock") = ca_pem;
    }

    pub fn wake_planner(&self, task_id: i64) {
        if let Some(rt) = self.runtimes.get(&task_id) {
            rt.planner_wake.notify_one();
        }
    }

    pub async fn start_task(self: &Arc<Self>, task_id: i64) -> safeguard_storage::Result<()> {
        *self.self_weak.lock().expect("weak lock") = Some(Arc::downgrade(self));
        self.ensure_enricher_started();
        if self.deleting_tasks.contains_key(&task_id) {
            return Ok(());
        }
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
            let mut q = self.queued_tasks.lock().expect("queue lock");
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
        let _ = self.storage.reset_running_intents(task_id);
        self.promote_queued().await;
        Ok(())
    }

    pub async fn resume_task(self: &Arc<Self>, task_id: i64) -> safeguard_storage::Result<()> {
        self.storage
            .update_task_status(task_id, TaskStatus::Running)?;
        if let Some(rt) = self.runtimes.get(&task_id) {
            let _ = rt.paused_tx.send(false);
            rt.planner_wake.notify_one();
        } else {
            self.start_task(task_id).await?;
        }
        Ok(())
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
        if let Some(tx) = self.intent_steer.get(&intent_id) {
            tx.try_send(message).is_ok()
        } else {
            false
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

        let tools = resolve_tools_for_agent(&self.storage, &agent);
        let skills = resolve_skills_for_agent(&self.skill_dir, &agent);
        let scripts = self.storage.list_custom_tools().unwrap_or_default();

        let counts = self.storage.asset_counts(None).ok();
        let tasks = self.storage.list_tasks().unwrap_or_default();
        let active_tasks = tasks
            .iter()
            .filter(|t| matches!(t.status, TaskStatus::Running | TaskStatus::Paused))
            .count();
        let rpt_counts = self.storage.action_report_counts().ok();
        let mut ctx_summary = if let Some(tid) = task_id
            && let Ok(ov) = self.storage.graph_overview(tid)
        {
            format!(
                "绑定任务 #{}「{}」(status={:?}, 覆盖={:.1}%, 漏洞={})",
                ov.task.id,
                ov.task.title,
                ov.task.status,
                ov.coverage.coverage_pct,
                ov.findings.len()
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

        let system = agent_system_prompt_for(&agent, &ctx_summary, &skills, &scripts);
        let tail_start = history.len().saturating_sub(24);
        let msgs: Vec<Message> = history[tail_start..]
            .iter()
            .map(|m| {
                if m.role == "assistant" {
                    Message::assistant_text(&m.content)
                } else {
                    Message::user(&m.content)
                }
            })
            .collect();

        let eff_tid = task_id.unwrap_or(0);
        let wake = task_id
            .and_then(|tid| self.runtimes.get(&tid).map(|r| r.planner_wake.clone()))
            .unwrap_or_else(|| Arc::new(Notify::new()));
        let (_c_tx, c_rx) = watch::channel(false);
        let ctx = self.build_tool_ctx(
            eff_tid,
            None,
            &agent.key,
            wake,
            Arc::new(Mutex::new(Vec::new())),
            c_rx.clone(),
        );

        let report = run_agent_loop_with_messages(
            prov,
            system,
            msgs,
            tools,
            ctx,
            RunOptions {
                max_turns: agent.max_turns.clamp(2, 32) as usize,
                timeout: Duration::from_secs(agent.timeout_seconds.clamp(30, 600) as u64),
                context_window_chars: self.token_opt.context_fold_chars(),
                max_tokens: Some(4096),
                distill_outputs: self.token_opt.tool_output_distill(),
                stats: Some(self.token_stats.clone()),
                session_id: format!("conv-{conv_id}-{}", agent.key),
            },
            None,
            c_rx,
        )
        .await
        .map_err(|e| e.to_string())?;

        Ok((report.final_text, report.tool_traces))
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
            user_message,
            main_agent_tool_defs(),
            ctx,
            RunOptions {
                max_turns: 8,
                timeout: Duration::from_secs(120),
                session_id: format!("task-{task_id}-main"),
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
                if self.token_opt.planner_idle_skip() && task.round_no > 0 {
                    let backlog_full = snap.open_intents >= task.max_workers.saturating_mul(2).max(4);
                    let unchanged_with_work = Some(snap.fingerprint) == last_fp
                        && (snap.open_intents > 0 || snap.running_intents > 0);
                    if backlog_full || unchanged_with_work {
                        self.token_stats.inc_planner_skip();
                        skip_round = true;
                    }
                }
                last_fp = Some(snap.fingerprint);
            }

            if !skip_round {
                let round_no = self.storage.increment_task_round(task_id).unwrap_or(0);
                let _ = self.storage.compact_cold_nodes(task_id, round_no, 5);
                if let Ok(digest) = self.storage.compact_graph_digest(task_id) {
                    let constraints = self.storage.list_task_constraints(task_id).unwrap_or_default();
                    let skills = load_skills(&self.skill_dir);
                    let sys = planner_system_prompt_static(
                        &self.storage,
                        &task.goal,
                        &task.description,
                        &constraints,
                        &skills,
                    );
                    let prompt = format!(
                        "请检查当前探索态势并决定下一步派发或收尾：\n{}",
                        serde_json::to_string(&digest).unwrap_or_default()
                    );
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
                    let ctx = self.build_tool_ctx(
                        task_id,
                        None,
                        "planner",
                        wake.clone(),
                        todolist.clone(),
                        round_c_rx.clone(),
                    );
                    let res = run_agent_loop(
                        prov,
                        sys,
                        prompt,
                        planner_tool_defs_with_mcp(&self.storage),
                        ctx,
                        RunOptions {
                            max_turns: 10,
                            timeout: Duration::from_secs(180),
                            context_window_chars: self.token_opt.context_fold_chars(),
                            max_tokens: Some(1536),
                            distill_outputs: self.token_opt.tool_output_distill(),
                            stats: Some(self.token_stats.clone()),
                            session_id: format!("task-{task_id}-planner"),
                        },
                        None,
                        round_c_rx,
                    )
                    .await;
                    round_fwd.abort();

                    match res {
                        Ok(rep) => {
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

                                    let auto_rpt = eng_cleanup
                                        .storage
                                        .get_setting("auto_plain_report")
                                        .ok()
                                        .flatten()
                                        .as_deref()
                                        != Some("0");
                                    let prov_opt = eng_cleanup.provider_for_task(task_id);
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
                            }
                        }
                        Err(e) => {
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

            let constraints = self.storage.list_task_constraints(task_id).unwrap_or_default();
            let agent_opt = self.storage.get_agent(&task.agent_key).ok().flatten();
            let (sys, tools, agent_max_turns, agent_timeout_secs) = if let Some(ref ag) = agent_opt
                && ag.key != "worker"
            {
                let skills = resolve_skills_for_agent(&self.skill_dir, ag);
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
                let skills = agent_opt
                    .as_ref()
                    .map(|ag| resolve_skills_for_agent(&self.skill_dir, ag))
                    .unwrap_or_else(|| load_skills(&self.skill_dir));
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
            let anchors = self.storage.list_intent_anchor_ids(intent.id).unwrap_or_default();
            let anchor_assets = self.storage.get_assets_by_ids(&anchors).unwrap_or_default();
            let active_hints = self
                .storage
                .list_active_hints(task_id)
                .unwrap_or_default();

            let mut prompt = format!(
                "已领取意图 #{}: {}\n锚定资产 IDs: {:?}\nPayload: {}",
                intent.id, intent.summary, anchors, intent.payload
            );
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

            let mut steer_opt = Some(steer_rx);
            let mut last_res = None;
            for attempt in 0..3u64 {
                let ctx = self.build_tool_ctx(
                    task_id,
                    Some(intent.id),
                    &worker_name,
                    wake.clone(),
                    todolist.clone(),
                    ic_rx.clone(),
                );
                let res = run_agent_loop(
                    prov.clone(),
                    sys.clone(),
                    prompt.clone(),
                    tools.clone(),
                    ctx,
                    RunOptions {
                        max_turns: agent_max_turns,
                        timeout: Duration::from_secs(agent_timeout_secs),
                        context_window_chars: self.token_opt.context_fold_chars(),
                        max_tokens: Some(4096),
                        distill_outputs: self.token_opt.tool_output_distill(),
                        stats: Some(self.token_stats.clone()),
                        session_id: format!("task-{task_id}-intent-{}", intent.id),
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
                        warn!(
                            task_id,
                            intent_id = intent.id,
                            attempt = attempt + 1,
                            error = %e,
                            "transient worker LLM error, retrying"
                        );
                        tokio::time::sleep(Duration::from_secs(attempt + 1)).await;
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

            fwd_handle.abort();
            self.running_workers.remove(&intent.id);
            self.intent_steer.remove(&intent.id);
            self.intent_cancel.remove(&intent.id);
            self.shells.close_for_intent(intent.id).await;
            self.processes.reap_intent(intent.id).await;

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
            wake.notify_one();
        }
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
        let (proxy_addr, ca_pem_path) = self.proxy_settings();
        Arc::new(ToolContext {
            storage: self.storage.clone(),
            guard: self.guard.clone(),
            shells: self.shells.clone(),
            processes: self.processes.clone(),
            http_client: self.http_client.clone(),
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
            && t.status.is_terminal()
        {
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
}
