use std::sync::atomic::{AtomicU64, Ordering};
use std::sync::{Arc, Mutex};

use dashmap::DashMap;
use safeguard_agent::plain_report::generate_plain_report;
use safeguard_core::exploration::ServerEvent;
use safeguard_storage::Storage;
use safeguard_storage::reports_evolution::ActionReport;
use serde::{Deserialize, Serialize};

use crate::state::AppState;

const MAX_RETAINED_REPORT_JOBS: usize = 64;

#[derive(Debug, Clone)]
pub struct ReportJobSpec {
    pub task_id: Option<i64>,
    pub asset_ids: Vec<i64>,
    pub title: Option<String>,
    pub retest_candidates: bool,
    pub max_retests: Option<usize>,
}

#[derive(Debug, Clone, Serialize, Deserialize)]
pub struct ReportJobStatus {
    pub job_id: String,
    pub status: String,
    pub phase: String,
    pub message: String,
    pub task_id: Option<i64>,
    pub started_at: i64,
    pub finished_at: Option<i64>,
    pub report_id: Option<i64>,
    pub report: Option<ActionReport>,
    pub error: Option<String>,
}

pub struct ReportJobManager {
    counter: AtomicU64,
    start_lock: Mutex<()>,
    jobs: DashMap<String, ReportJobStatus>,
    inflight_by_scope: DashMap<String, String>,
}

impl Default for ReportJobManager {
    fn default() -> Self {
        Self::new()
    }
}

impl ReportJobManager {
    pub fn new() -> Self {
        Self {
            counter: AtomicU64::new(1),
            start_lock: Mutex::new(()),
            jobs: DashMap::new(),
            inflight_by_scope: DashMap::new(),
        }
    }

    pub fn scope_key(spec: &ReportJobSpec) -> String {
        let mut sorted_assets = spec.asset_ids.clone();
        sorted_assets.sort_unstable();
        sorted_assets.dedup();
        let assets_str = sorted_assets
            .iter()
            .map(i64::to_string)
            .collect::<Vec<_>>()
            .join(",");
        format!(
            "task={}|assets=[{}]|retest={}",
            spec.task_id
                .map_or_else(|| "all".into(), |t| t.to_string()),
            assets_str,
            spec.retest_candidates
        )
    }

    fn prune_finished_if_needed(&self) {
        if self.jobs.len() <= MAX_RETAINED_REPORT_JOBS {
            return;
        }
        let mut finished: Vec<(String, i64)> = self
            .jobs
            .iter()
            .filter(|e| e.value().status != "running")
            .map(|e| (e.key().clone(), e.value().started_at))
            .collect();
        finished.sort_by_key(|(_, ts)| *ts);
        let excess = self.jobs.len().saturating_sub(MAX_RETAINED_REPORT_JOBS);
        for (jid, _) in finished.into_iter().take(excess) {
            self.jobs.remove(&jid);
        }
    }

    fn update<F: FnOnce(&mut ReportJobStatus)>(&self, job_id: &str, f: F) {
        if let Some(mut entry) = self.jobs.get_mut(job_id) {
            f(entry.value_mut());
        }
    }

    pub fn get(&self, job_id: &str) -> Option<ReportJobStatus> {
        self.jobs.get(job_id).map(|e| e.value().clone())
    }

    pub fn start(
        self: &Arc<Self>,
        state: AppState,
        spec: ReportJobSpec,
    ) -> (bool, ReportJobStatus) {
        let scope = Self::scope_key(&spec);
        let initial = {
            let _guard = self.start_lock.lock().unwrap_or_else(|e| e.into_inner());
            if let Some(existing_id) = self
                .inflight_by_scope
                .get(&scope)
                .map(|r| r.value().clone())
                && let Some(st) = self.jobs.get(&existing_id)
                && st.status == "running"
            {
                return (false, st.clone());
            }

            self.prune_finished_if_needed();
            let now = Storage::now_ts();
            let seq = self.counter.fetch_add(1, Ordering::Relaxed);
            let job_id = format!("rpt-{seq}-{now}");
            let (phase, message) = if spec.retest_candidates {
                (
                    "retesting".to_string(),
                    "正在后台实测复验高价值候选战利品...".to_string(),
                )
            } else {
                (
                    "generating".to_string(),
                    "正在汇总明文战利品并生成简报...".to_string(),
                )
            };
            let status = ReportJobStatus {
                job_id: job_id.clone(),
                status: "running".into(),
                phase,
                message,
                task_id: spec.task_id,
                started_at: now,
                finished_at: None,
                report_id: None,
                report: None,
                error: None,
            };
            self.jobs.insert(job_id.clone(), status.clone());
            self.inflight_by_scope.insert(scope.clone(), job_id);
            status
        };

        let mgr = Arc::clone(self);
        let job_id = initial.job_id.clone();
        tokio::spawn(async move {
            struct InflightCleanup {
                mgr: Arc<ReportJobManager>,
                scope: String,
                job_id: String,
            }
            impl Drop for InflightCleanup {
                fn drop(&mut self) {
                    self.mgr
                        .inflight_by_scope
                        .remove_if(&self.scope, |_, v| v == &self.job_id);
                    if let Some(mut st) = self.mgr.jobs.get_mut(&self.job_id)
                        && st.status == "running"
                    {
                        st.status = "failed".into();
                        st.phase = "failed".into();
                        st.message = "简报生成任务意外中断".into();
                        st.finished_at = Some(Storage::now_ts());
                        st.error = Some("report generation task terminated unexpectedly".into());
                    }
                }
            }

            let _cleanup = InflightCleanup {
                mgr: Arc::clone(&mgr),
                scope,
                job_id: job_id.clone(),
            };

            let prov = spec
                .task_id
                .and_then(|tid| state.engine.provider_for_task(tid))
                .or_else(|| state.engine.provider());

            if spec.retest_candidates
                && let Some(ref p) = prov
            {
                mgr.update(&job_id, |s| {
                    s.phase = "retesting".into();
                    s.message = "正在后台实测复验高价值候选战利品...".into();
                });
                let (proxy_addr, ca_pem) = state.engine.proxy_settings();
                let _ = safeguard_agent::retester::retest_top_candidates_for_report(
                    state.storage.clone(),
                    state.guard.clone(),
                    state.engine.processes(),
                    state.http_client.clone(),
                    p.clone(),
                    spec.task_id,
                    spec.max_retests.unwrap_or(5).clamp(1, 8),
                    proxy_addr,
                    ca_pem,
                    state.engine.skill_dir().clone(),
                    state.engine.data_dir().clone(),
                )
                .await;
            }

            mgr.update(&job_id, |s| {
                s.phase = "generating".into();
                s.message = "正在汇总明文战利品并生成简报...".into();
            });

            let aids = (!spec.asset_ids.is_empty()).then_some(spec.asset_ids.as_slice());
            match generate_plain_report(
                &state.storage,
                prov.as_ref(),
                spec.task_id,
                aids,
                spec.title.as_deref(),
            )
            .await
            {
                Ok(rpt) => {
                    state.invalidate_summary_cache();
                    let _ = state.events.send(ServerEvent::ReportGenerated {
                        report_id: rpt.id,
                        task_id: rpt.task_id,
                        title: rpt.title.clone(),
                        ts: Storage::now_ts(),
                    });
                    let rid = rpt.id;
                    let title = rpt.title.clone();
                    mgr.update(&job_id, |s| {
                        s.status = "completed".into();
                        s.phase = "completed".into();
                        s.message = format!("已生成明文简报「{title}」");
                        s.finished_at = Some(Storage::now_ts());
                        s.report_id = Some(rid);
                        s.report = Some(rpt);
                        s.error = None;
                    });
                }
                Err(e) => {
                    mgr.update(&job_id, |s| {
                        s.status = "failed".into();
                        s.phase = "failed".into();
                        s.message = e.clone();
                        s.finished_at = Some(Storage::now_ts());
                        s.error = Some(e);
                    });
                }
            }
        });

        (true, initial)
    }
}
