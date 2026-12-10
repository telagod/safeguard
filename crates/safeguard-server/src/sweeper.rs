use std::collections::{BTreeSet, HashSet};
use std::net::IpAddr;
use std::sync::atomic::{AtomicBool, Ordering};
use std::sync::{Arc, Mutex};

use futures_util::stream::{self, StreamExt};
use safeguard_agent::evolution::{
    analyze_and_propose_report, repair_corrupted_custom_scripts, run_evolution_hygiene,
};
use safeguard_agent::plain_report::{generate_plain_report, is_negative_conclusion_finding};
use safeguard_agent::retester::run_finding_retest_with_context;
use safeguard_core::exploration::{FindingLiveness, FindingStage, Severity, TaskStatus, ValueTier};
use safeguard_storage::Storage;
use safeguard_storage::funnel::FindingVerificationUpdate;
use safeguard_verifier::{
    CandidateContext, extract_candidate_context, infer_finding_domain, seed_builtin_verifiers,
};
use serde::{Deserialize, Serialize};
use tracing::{info, warn};

use crate::state::AppState;

const SETTING_EVO_JOB_STATUS: &str = "evolution.job_status_json";

#[derive(Debug, Clone, Serialize, Deserialize)]
pub struct EvolutionJobStatus {
    pub running: bool,
    pub job_kind: String,
    pub phase: String,
    pub progress_pct: u8,
    pub message: String,
    pub started_at: Option<i64>,
    pub finished_at: Option<i64>,
    pub created_count: usize,
    pub created_ids: Vec<i64>,
    pub noisy_signals_pruned: usize,
    pub hollow_skills_detected: usize,
    pub zombie_scripts_detected: usize,
    pub error: Option<String>,
}

impl Default for EvolutionJobStatus {
    fn default() -> Self {
        Self {
            running: false,
            job_kind: "idle".into(),
            phase: "idle".into(),
            progress_pct: 0,
            message: String::new(),
            started_at: None,
            finished_at: None,
            created_count: 0,
            created_ids: Vec::new(),
            noisy_signals_pruned: 0,
            hollow_skills_detected: 0,
            zombie_scripts_detected: 0,
            error: None,
        }
    }
}

/// Server-owned, SQLite-persisted async job tracker for Self-Evolution analysis & hygiene.
/// Survives page switches, browser reloads, and server restarts.
pub struct EvolutionJobTracker {
    running: AtomicBool,
    status: Mutex<EvolutionJobStatus>,
}

impl EvolutionJobTracker {
    pub fn load_or_new(storage: &Storage) -> Self {
        let mut st: EvolutionJobStatus = storage
            .get_setting(SETTING_EVO_JOB_STATUS)
            .ok()
            .flatten()
            .and_then(|raw| serde_json::from_str(&raw).ok())
            .unwrap_or_default();
        if st.running {
            // Process restarted while a prior job was running -> settle cleanly
            st.running = false;
            st.phase = "interrupted".into();
            st.message = "上次诊断因服务重启中断，可重新触发".into();
            st.finished_at = Some(Storage::now_ts());
            let _ = Self::persist_raw(storage, &st);
        }
        let _ = repair_corrupted_custom_scripts(storage);
        Self {
            running: AtomicBool::new(false),
            status: Mutex::new(st),
        }
    }

    pub fn snapshot(&self) -> EvolutionJobStatus {
        self.status
            .lock()
            .map(|s| s.clone())
            .unwrap_or_default()
    }

    fn persist_raw(storage: &Storage, st: &EvolutionJobStatus) -> Result<(), String> {
        let raw = serde_json::to_string(st).map_err(|e| e.to_string())?;
        storage
            .set_setting(SETTING_EVO_JOB_STATUS, &raw)
            .map_err(|e| e.to_string())
    }

    fn update_and_persist<F: FnOnce(&mut EvolutionJobStatus)>(&self, storage: &Storage, f: F) {
        let snap = {
            let Ok(mut guard) = self.status.lock() else {
                return;
            };
            f(&mut guard);
            guard.clone()
        };
        let _ = Self::persist_raw(storage, &snap);
    }

    pub fn record_hygiene_result(
        &self,
        storage: &Storage,
        rep: &safeguard_agent::evolution::HygieneReport,
    ) -> EvolutionJobStatus {
        let now = Storage::now_ts();
        self.update_and_persist(storage, |s| {
            s.running = false;
            s.job_kind = "hygiene".into();
            s.phase = "completed".into();
            s.progress_pct = 100;
            s.message = format!(
                "防膨胀体检完成：清除 {} 条噪音信号，检出 {} 个冗余 Skill / {} 个僵尸脚本（新增 {} 条清理提案）",
                rep.noisy_signals_pruned,
                rep.hollow_skills_detected,
                rep.zombie_scripts_detected,
                rep.bloat_proposals_created
            );
            s.started_at = Some(now);
            s.finished_at = Some(now);
            s.created_count = rep.bloat_proposals_created;
            s.noisy_signals_pruned = rep.noisy_signals_pruned;
            s.hollow_skills_detected = rep.hollow_skills_detected;
            s.zombie_scripts_detected = rep.zombie_scripts_detected;
            s.error = None;
        });
        self.snapshot()
    }

    /// Launch full portfolio evolution diagnosis in background (deduplicated & persisted).
    pub fn spawn_analyze(
        self: &Arc<Self>,
        state: AppState,
        task_id: Option<i64>,
    ) -> (bool, EvolutionJobStatus) {
        if self
            .running
            .compare_exchange(false, true, Ordering::SeqCst, Ordering::SeqCst)
            .is_err()
        {
            return (false, self.snapshot());
        }
        let now = Storage::now_ts();
        self.update_and_persist(&state.storage, |s| {
            *s = EvolutionJobStatus {
                running: true,
                job_kind: "analyze".into(),
                phase: "pruning_noise".into(),
                progress_pct: 12,
                message: "正在清理泛化噪音信号并加载全库 Skill / 验证器 / 脚本清单...".into(),
                started_at: Some(now),
                finished_at: None,
                ..Default::default()
            };
        });

        let tracker = Arc::clone(self);
        tokio::spawn(async move {
            // Stage 1: Hygiene & inventory scan
            let hygiene_res = run_evolution_hygiene(&state.storage, &state.cfg.skill_dir);
            let (pruned_noise, hollow_sk, zombie_sc) = match hygiene_res {
                Ok(ref h) => (
                    h.noisy_signals_pruned,
                    h.hollow_skills_detected,
                    h.zombie_scripts_detected,
                ),
                Err(_) => (0, 0, 0),
            };

            tracker.update_and_persist(&state.storage, |s| {
                s.phase = "llm_synthesizing".into();
                s.progress_pct = 45;
                s.noisy_signals_pruned = pruned_noise;
                s.hollow_skills_detected = hollow_sk;
                s.zombie_scripts_detected = zombie_sc;
                s.message = if state.engine.has_provider() {
                    "全库盘点完成，正在调用 LLM 进化架构师按「修补优先 / 防膨胀」原则合成高价值提案...".into()
                } else {
                    "未激活 LLM，正在执行确定性规则分析与防膨胀审计...".into()
                };
            });

            // Stage 2: Portfolio Architect synthesis
            let provider = state.engine.provider_for_task(task_id.unwrap_or(0));
            let res = analyze_and_propose_report(
                &state.storage,
                &state.cfg.skill_dir,
                provider.as_ref(),
                task_id,
            )
            .await;

            match res {
                Ok(rep) => {
                    let ids: Vec<i64> = rep.created.iter().map(|p| p.id).collect();
                    let cnt = ids.len();
                    state.invalidate_summary_cache();
                    tracker.update_and_persist(&state.storage, |s| {
                        s.running = false;
                        s.progress_pct = 100;
                        s.finished_at = Some(Storage::now_ts());
                        s.created_count = cnt;
                        s.created_ids = ids;
                        if let Some(ref err) = rep.llm_error {
                            s.error = Some(err.clone());
                            if cnt == 0 {
                                s.phase = "failed".into();
                                s.message = format!("智能诊断失败：{err}");
                            } else {
                                s.phase = "completed".into();
                                s.message = format!(
                                    "LLM 合成降级，已按兜底规则生成 {cnt} 条提案（可点击「一键全部采纳」生效）"
                                );
                            }
                        } else {
                            s.phase = "completed".into();
                            s.error = None;
                            s.message = if cnt > 0 {
                                format!(
                                    "智能诊断完成：新生成 {cnt} 条高价值提案（可点击「一键全部采纳」生效）"
                                )
                            } else {
                                "智能诊断完成：当前 Skill / 验证器 / 脚本均已收敛，暂无新增冗余提案"
                                    .into()
                            };
                        }
                    });
                }
                Err(err) => {
                    tracker.update_and_persist(&state.storage, |s| {
                        s.running = false;
                        s.phase = "failed".into();
                        s.progress_pct = 100;
                        s.finished_at = Some(Storage::now_ts());
                        s.error = Some(err.clone());
                        s.message = format!("智能诊断失败：{err}");
                    });
                }
            }
            tracker.running.store(false, Ordering::SeqCst);
        });

        (true, self.snapshot())
    }
}

#[derive(Debug, Clone, Serialize, Deserialize)]
pub struct SweepOptions {
    #[serde(default = "default_true")]
    pub run_hygiene: bool,
    #[serde(default = "default_true")]
    pub reclassify_assets: bool,
    #[serde(default = "default_true")]
    pub backfill_links: bool,
    #[serde(default = "default_true")]
    pub verify_legacy_findings: bool,
    #[serde(default = "default_true")]
    pub include_deep_retest: bool,
    #[serde(default = "default_deep_limit")]
    pub deep_limit: usize,
    #[serde(default = "default_deep_concurrency")]
    pub deep_concurrency: usize,
    #[serde(default = "default_min_deep_severity")]
    pub min_deep_severity: String,
    #[serde(default = "default_skip_retested_hours")]
    pub skip_recently_retested_hours: Option<u64>,
    #[serde(default)]
    pub skip_paused_tasks: bool,
    #[serde(default = "default_true")]
    pub refresh_reports: bool,
    #[serde(default)]
    pub stale_hours: Option<u64>,
    #[serde(default = "default_max_findings")]
    pub max_findings: usize,
}

fn default_true() -> bool {
    true
}

fn default_deep_limit() -> usize {
    12
}

fn default_deep_concurrency() -> usize {
    8
}

fn default_min_deep_severity() -> String {
    "high".into()
}

fn default_skip_retested_hours() -> Option<u64> {
    Some(2)
}

fn default_max_findings() -> usize {
    2000
}

impl Default for SweepOptions {
    fn default() -> Self {
        Self {
            run_hygiene: true,
            reclassify_assets: true,
            backfill_links: true,
            verify_legacy_findings: true,
            include_deep_retest: true,
            deep_limit: default_deep_limit(),
            deep_concurrency: default_deep_concurrency(),
            min_deep_severity: default_min_deep_severity(),
            skip_recently_retested_hours: default_skip_retested_hours(),
            skip_paused_tasks: false,
            refresh_reports: true,
            stale_hours: None,
            max_findings: default_max_findings(),
        }
    }
}

#[derive(Debug, Clone, Default, Serialize, Deserialize)]
pub struct SweepStatus {
    pub running: bool,
    pub phase: String,
    pub started_at: Option<i64>,
    pub finished_at: Option<i64>,
    pub titles_restored: usize,
    pub radar_verifiers_removed: usize,
    pub poisoned_findings_reset: usize,
    pub status_normalized: usize,
    pub reclassified_assets: usize,
    pub linked_findings: usize,
    pub domains_backfilled: usize,
    pub total_findings_queued: usize,
    pub processed_findings: usize,
    pub gate1_rejected: usize,
    pub verified_live: usize,
    pub verified_limited: usize,
    pub verified_dead: usize,
    pub needs_review: usize,
    pub marked_unreachable: usize,
    pub deep_total_queued: usize,
    pub deep_retested: usize,
    pub deep_live: usize,
    pub deep_limited: usize,
    pub deep_dead: usize,
    pub assets_updated: usize,
    pub reports_refreshed: usize,
    pub last_error: Option<String>,
}

/// Fully automatic, cancelable, observable background sweeper for legacy assets & findings.
pub struct FunnelSweeper {
    running: AtomicBool,
    cancel: AtomicBool,
    cancel_tx: Mutex<tokio::sync::watch::Sender<bool>>,
    status: Mutex<SweepStatus>,
}

impl Default for FunnelSweeper {
    fn default() -> Self {
        Self::new()
    }
}

impl FunnelSweeper {
    pub fn new() -> Self {
        let (cancel_tx, _) = tokio::sync::watch::channel(false);
        Self {
            running: AtomicBool::new(false),
            cancel: AtomicBool::new(false),
            cancel_tx: Mutex::new(cancel_tx),
            status: Mutex::new(SweepStatus {
                phase: "idle".into(),
                ..Default::default()
            }),
        }
    }

    pub fn snapshot(&self) -> SweepStatus {
        self.status
            .lock()
            .map(|s| s.clone())
            .unwrap_or_default()
    }

    pub fn is_running(&self) -> bool {
        self.running.load(Ordering::SeqCst)
    }

    pub fn request_stop(&self) -> bool {
        if self.running.load(Ordering::SeqCst) {
            self.cancel.store(true, Ordering::SeqCst);
            if let Ok(tx) = self.cancel_tx.lock() {
                let _ = tx.send(true);
            }
            true
        } else {
            false
        }
    }

    fn reset_cancel_watch(&self) {
        let (tx, _) = tokio::sync::watch::channel(false);
        if let Ok(mut guard) = self.cancel_tx.lock() {
            *guard = tx;
        }
    }

    fn subscribe_cancel_watch(&self) -> tokio::sync::watch::Receiver<bool> {
        self.cancel_tx
            .lock()
            .unwrap_or_else(|e| e.into_inner())
            .subscribe()
    }

    fn update<F: FnOnce(&mut SweepStatus)>(&self, f: F) {
        if let Ok(mut guard) = self.status.lock() {
            f(&mut guard);
        }
    }

    /// Launch the automatic legacy sweep in the background. Returns `(started_now, current_status)`.
    pub fn spawn_sweep(self: &Arc<Self>, state: AppState, opts: SweepOptions) -> (bool, SweepStatus) {
        if self
            .running
            .compare_exchange(false, true, Ordering::SeqCst, Ordering::SeqCst)
            .is_err()
        {
            return (false, self.snapshot());
        }
        self.cancel.store(false, Ordering::SeqCst);
        self.reset_cancel_watch();
        let now = Storage::now_ts();
        self.update(|s| {
            *s = SweepStatus {
                running: true,
                phase: "starting".into(),
                started_at: Some(now),
                ..Default::default()
            };
        });

        let sweeper = Arc::clone(self);
        tokio::spawn(async move {
            sweeper.run_sweep_inner(state, opts).await;
        });

        (true, self.snapshot())
    }

    /// Execute the sweep synchronously (used by CLI `safeguard funnel sweep`).
    pub async fn run_sweep_blocking(self: &Arc<Self>, state: AppState, opts: SweepOptions) -> SweepStatus {
        if self
            .running
            .compare_exchange(false, true, Ordering::SeqCst, Ordering::SeqCst)
            .is_err()
        {
            return self.snapshot();
        }
        self.cancel.store(false, Ordering::SeqCst);
        self.reset_cancel_watch();
        let now = Storage::now_ts();
        self.update(|s| {
            *s = SweepStatus {
                running: true,
                phase: "starting".into(),
                started_at: Some(now),
                ..Default::default()
            };
        });
        self.run_sweep_inner(state, opts).await;
        self.snapshot()
    }

    async fn run_sweep_inner(&self, state: AppState, opts: SweepOptions) {
        let cancel_rx = self.subscribe_cancel_watch();
        let inactive_task_ids: HashSet<i64> = if opts.skip_paused_tasks {
            state
                .storage
                .list_tasks()
                .unwrap_or_default()
                .into_iter()
                .filter(|t| matches!(t.status, TaskStatus::Paused | TaskStatus::Stopped))
                .map(|t| t.id)
                .collect()
        } else {
            HashSet::new()
        };

        state.logs.push(
            "info",
            "safeguard::sweeper",
            format!(
                "Starting automatic legacy asset & finding sweep (hygiene={}, reclassify={}, backfill={}, stage2={}, deep={}, deep_limit={}, concurrency={}, min_sev={})",
                opts.run_hygiene,
                opts.reclassify_assets,
                opts.backfill_links,
                opts.verify_legacy_findings,
                opts.include_deep_retest,
                opts.deep_limit,
                opts.deep_concurrency,
                opts.min_deep_severity
            ),
        );

        // Phase 0: Recover legacy titles, purge catch-all radar verifiers, reset poisoned rows
        if opts.run_hygiene && !self.cancel.load(Ordering::SeqCst) {
            self.update(|s| s.phase = "hygiene_cleanup".into());
            let st = state.storage.clone();
            match tokio::task::spawn_blocking(move || {
                seed_builtin_verifiers(&st);
                st.run_historical_findings_hygiene()
            })
            .await
            {
                Ok(Ok(h)) => {
                    self.update(|s| {
                        s.titles_restored = h.titles_restored;
                        s.radar_verifiers_removed = h.radar_verifiers_removed;
                        s.poisoned_findings_reset = h.poisoned_findings_reset;
                        s.status_normalized = h.status_normalized;
                    });
                    info!(
                        titles = h.titles_restored,
                        radar_removed = h.radar_verifiers_removed,
                        poisoned_reset = h.poisoned_findings_reset,
                        normalized = h.status_normalized,
                        "historical findings hygiene finished"
                    );
                }
                Ok(Err(e)) => {
                    warn!(error = %e, "run_historical_findings_hygiene failed");
                    self.update(|s| s.last_error = Some(e.to_string()));
                }
                Err(e) => {
                    self.update(|s| s.last_error = Some(e.to_string()));
                }
            }
        }

        // Phase A: Reclassify unlocked assets using the 8-category taxonomy
        if opts.reclassify_assets && !self.cancel.load(Ordering::SeqCst) {
            self.update(|s| s.phase = "reclassifying_assets".into());
            let st = state.storage.clone();
            match tokio::task::spawn_blocking(move || st.reclassify_unlocked_assets()).await {
                Ok(Ok(count)) => {
                    self.update(|s| s.reclassified_assets = count);
                    info!(reclassified = count, "legacy asset reclassification finished");
                }
                Ok(Err(e)) => {
                    warn!(error = %e, "reclassify_unlocked_assets failed");
                    self.update(|s| s.last_error = Some(e.to_string()));
                }
                Err(e) => {
                    self.update(|s| s.last_error = Some(e.to_string()));
                }
            }
        }

        // Load candidate legacy findings (`stale_hours == 0` includes findings updated in this second)
        let stale_before = opts.stale_hours.map(|h| {
            let now = Storage::now_ts();
            if h == 0 {
                now + 1
            } else {
                now - (h as i64) * 3600
            }
        });
        let findings = match state
            .storage
            .list_findings_needing_verification(stale_before, opts.max_findings.clamp(1, 5000))
        {
            Ok(list) => list,
            Err(e) => {
                warn!(error = %e, "failed to list legacy findings for sweep");
                self.update(|s| {
                    s.running = false;
                    s.phase = "failed".into();
                    s.finished_at = Some(Storage::now_ts());
                    s.last_error = Some(e.to_string());
                });
                self.running.store(false, Ordering::SeqCst);
                return;
            }
        };

        self.update(|s| s.total_findings_queued = findings.len());

        // Phase B: Backfill missing asset_id links & security domain tags for legacy findings
        if opts.backfill_links && !findings.is_empty() && !self.cancel.load(Ordering::SeqCst) {
            self.update(|s| s.phase = "backfilling_lineage".into());
            let mut linked = 0usize;
            let mut dom_filled = 0usize;
            for f in &findings {
                if self.cancel.load(Ordering::SeqCst) {
                    break;
                }
                let ctx = extract_candidate_context(&state.storage, f);
                let inferred_asset_id = if f.asset_id.is_none() {
                    ctx.target_host
                        .as_deref()
                        .and_then(|h| state.storage.find_asset_id_by_host(h).ok().flatten())
                } else {
                    None
                };
                let inferred_domain = if f.domain.is_empty() || f.domain == "general" {
                    let d = infer_finding_domain(
                        &f.title,
                        &f.vuln_type,
                        &f.summary,
                        ctx.secret_kind.as_deref(),
                    );
                    if d != "general" { Some(d) } else { None }
                } else {
                    None
                };
                if (inferred_asset_id.is_some() || inferred_domain.is_some())
                    && state
                        .storage
                        .backfill_finding_asset_and_domain(f.id, inferred_asset_id, inferred_domain)
                        .unwrap_or(false)
                {
                    if inferred_asset_id.is_some() {
                        linked += 1;
                    }
                    if inferred_domain.is_some() {
                        dom_filled += 1;
                    }
                }
            }
            self.update(|s| {
                s.linked_findings = linked;
                s.domains_backfilled = dom_filled;
            });
            info!(linked, dom_filled, "legacy finding asset & domain backfill complete");
        }

        // Phase C: High-concurrency Stage 2 deterministic verification (zero LLM tokens)
        let min_sev_rank = severity_rank_str(&opts.min_deep_severity);
        let mut stage3_candidates: Vec<(i64, u8)> = Vec::new();
        if opts.verify_legacy_findings && !findings.is_empty() && !self.cancel.load(Ordering::SeqCst)
        {
            self.update(|s| s.phase = "stage2_verifying".into());
            let verifier = state.engine.verifier();
            let finding_ids: Vec<(i64, Severity)> =
                findings.iter().map(|f| (f.id, f.severity)).collect();

            let mut results_stream = stream::iter(finding_ids.into_iter().map(|(fid, sev)| {
                let v = verifier.clone();
                async move {
                    let res = v.verify_finding_with_opts(fid, None, false).await;
                    (fid, sev, res)
                }
            }))
            .buffer_unordered(24);

            while let Some((fid, sev, res)) = results_stream.next().await {
                if self.cancel.load(Ordering::SeqCst) {
                    break;
                }
                match res {
                    Ok((updated, outcome)) => {
                        let mut marked_internal_unreachable = false;
                        if updated.stage == FindingStage::NeedsReview.as_str()
                            && outcome.liveness != FindingLiveness::Unreachable
                        {
                            let ctx = extract_candidate_context(&state.storage, &updated);
                            if is_internal_only_candidate(&ctx) {
                                let _ = state.storage.update_finding_verification(
                                    fid,
                                    &FindingVerificationUpdate {
                                        stage: FindingStage::NeedsReview,
                                        liveness: FindingLiveness::Unreachable,
                                        value_tier: ValueTier::parse_str(&updated.value_tier),
                                        domain: None,
                                        verifier_id: "gate1:internal_only_target".into(),
                                        proof_traffic_id: None,
                                        valuation: serde_json::json!({
                                            "unreachable_reason": "rfc1918_or_cluster_internal_only",
                                            "target_host": ctx.target_host,
                                        }),
                                        lineage_patch: None,
                                        summary_note: Some("私网/集群内目标，公网沙箱不可达".into()),
                                        status_override: None,
                                        emit_verified_notification: false,
                                    },
                                );
                                marked_internal_unreachable = true;
                            }
                        }

                        self.update(|s| {
                            s.processed_findings += 1;
                            if marked_internal_unreachable {
                                s.needs_review += 1;
                                s.marked_unreachable += 1;
                            } else if outcome.verifier_id.starts_with("gate1:") {
                                s.gate1_rejected += 1;
                                s.verified_dead += 1;
                            } else if outcome.liveness == FindingLiveness::Live {
                                s.verified_live += 1;
                            } else if outcome.liveness == FindingLiveness::Limited {
                                s.verified_limited += 1;
                            } else if outcome.liveness.is_dead()
                                || updated.stage == FindingStage::ArchivedDead.as_str()
                            {
                                s.verified_dead += 1;
                            } else {
                                s.needs_review += 1;
                            }
                        });

                        let sev_rank = severity_rank(sev);
                        let task_inactive = updated
                            .task_id
                            .is_some_and(|tid| inactive_task_ids.contains(&tid));
                        if !marked_internal_unreachable
                            && !task_inactive
                            && updated.stage == FindingStage::NeedsReview.as_str()
                            && outcome.liveness != FindingLiveness::Unreachable
                            && sev_rank <= min_sev_rank
                            && !is_negative_conclusion_finding(&updated)
                        {
                            stage3_candidates.push((fid, sev_rank));
                        }
                    }
                    Err(e) => {
                        self.update(|s| {
                            s.processed_findings += 1;
                            s.last_error = Some(e);
                        });
                    }
                }
            }
        }

        // Phase D: High-concurrency Stage 3 Deep Retester (prioritize never-retested & high severity)
        let deep_limit = opts.deep_limit.min(5000);
        let provider_opt = state.engine.provider_for_task(0);
        if opts.include_deep_retest
            && deep_limit > 0
            && !stage3_candidates.is_empty()
            && !self.cancel.load(Ordering::SeqCst)
            && let Some(provider) = provider_opt.clone()
        {
            self.update(|s| s.phase = "stage3_deep_retest".into());
            let now_ts = Storage::now_ts();
            let latest_retests = state
                .storage
                .list_latest_retests_map(None)
                .unwrap_or_default();
            let skip_cutoff = opts
                .skip_recently_retested_hours
                .filter(|&h| h > 0)
                .map(|h| now_ts - (h as i64) * 3600);

            let mut ranked: Vec<(u8, u8, i64)> = stage3_candidates
                .into_iter()
                .filter_map(|(fid, sev_rank)| {
                    if let Some(rt) = latest_retests.get(&fid) {
                        if let Some(cutoff) = skip_cutoff {
                            let ts = rt.completed_at.unwrap_or(rt.created_at);
                            if rt.status == "completed" && ts >= cutoff {
                                return None;
                            }
                        }
                        if rt.status == "completed" && rt.verdict == "fixed" {
                            return None;
                        }
                        let has_completed = u8::from(rt.status == "completed");
                        Some((has_completed, sev_rank, fid))
                    } else {
                        Some((0, sev_rank, fid))
                    }
                })
                .collect();
            ranked.sort_by(|a, b| a.0.cmp(&b.0).then_with(|| a.1.cmp(&b.1)).then_with(|| b.2.cmp(&a.2)));

            let selected: Vec<i64> = ranked.into_iter().take(deep_limit).map(|(_, _, fid)| fid).collect();
            self.update(|s| s.deep_total_queued = selected.len());

            if !selected.is_empty() {
                let (proxy_addr, ca_pem_path) = state.engine.proxy_settings();
                let http_client = state.http_client.clone();
                let concurrency = opts.deep_concurrency.clamp(1, 32);

                let mut deep_stream = stream::iter(selected.into_iter().map(|fid| {
                    let st = state.storage.clone();
                    let gd = state.guard.clone();
                    let pr = state.engine.processes();
                    let hc = http_client.clone();
                    let pv = provider.clone();
                    let pa = proxy_addr.clone();
                    let ca = ca_pem_path.clone();
                    let sd = state.cfg.skill_dir.clone();
                    let dd = state.cfg.data_dir.clone();
                    let ev = Some(state.events.clone());
                    let c_rx = cancel_rx.clone();
                    async move {
                        let Ok(Some(f)) = st.get_finding(fid) else {
                            return None;
                        };
                        let rt = run_finding_retest_with_context(
                            st.clone(),
                            gd,
                            pr,
                            hc,
                            pv,
                            f,
                            "历史全量复盘与 Stage 3 深度验证（存活判定与额度画像）".into(),
                            pa,
                            ca,
                            sd,
                            dd,
                            ev,
                            None,
                            None,
                            Some(c_rx),
                        )
                        .await
                        .ok()?;
                        let refreshed = st.get_finding(fid).ok().flatten();
                        Some((rt, refreshed))
                    }
                }))
                .buffer_unordered(concurrency);

                while let Some(res_opt) = deep_stream.next().await {
                    if self.cancel.load(Ordering::SeqCst) {
                        break;
                    }
                    if let Some((rt, refreshed)) = res_opt {
                        let is_limited = refreshed
                            .as_ref()
                            .is_some_and(|f| f.liveness == FindingLiveness::Limited.as_str());
                        self.update(|s| {
                            s.deep_retested += 1;
                            match rt.verdict.as_str() {
                                "reproducible" => {
                                    if is_limited {
                                        s.deep_limited += 1;
                                    } else {
                                        s.deep_live += 1;
                                    }
                                }
                                "fixed" => s.deep_dead += 1,
                                _ => {}
                            }
                        });
                    }
                }
            }
        }

        // Phase E: Globally recompute asset verification priority feedback
        if !self.cancel.load(Ordering::SeqCst) {
            self.update(|s| s.phase = "recomputing_assets".into());
            let st = state.storage.clone();
            if let Ok(Ok(updated_assets)) =
                tokio::task::spawn_blocking(move || st.recompute_all_asset_verifications()).await
            {
                self.update(|s| s.assets_updated = updated_assets);
            }
        }

        // Phase F: Regenerate canonical task Living Briefings & sync topic briefings
        if opts.refresh_reports && !self.cancel.load(Ordering::SeqCst) {
            self.update(|s| s.phase = "refreshing_reports".into());
            let _ = state.storage.with_writer(|conn| {
                safeguard_storage::reports_evolution::consolidate_duplicate_action_reports(conn)
            });
            let existing_reports = state
                .storage
                .list_action_reports(None, None, None, 200)
                .unwrap_or_default();
            let mut task_ids: BTreeSet<i64> = BTreeSet::new();
            for r in &existing_reports {
                if let Some(tid) = r
                    .scope_key
                    .strip_prefix("task:")
                    .and_then(|s| s.parse::<i64>().ok())
                {
                    task_ids.insert(tid);
                }
            }
            if let Ok(verified_live) =
                state
                    .storage
                    .list_findings_filtered(None, Some("verified"), None, None, 500)
            {
                for f in verified_live {
                    if let Some(tid) = f.task_id.filter(|&id| id > 0) {
                        task_ids.insert(tid);
                    }
                }
            }

            let mut refreshed = 0usize;
            for tid in task_ids {
                if self.cancel.load(Ordering::SeqCst) {
                    break;
                }
                if generate_plain_report(
                    &state.storage,
                    provider_opt.as_ref(),
                    Some(tid),
                    None,
                    None,
                )
                .await
                .is_ok()
                {
                    refreshed += 1;
                }
            }
            for r in &existing_reports {
                if self.cancel.load(Ordering::SeqCst) {
                    break;
                }
                if !r.scope_key.starts_with("task:")
                    && state
                        .storage
                        .sync_action_report_now(
                            r.id,
                            Some("历史全面复盘整理后自动对齐战利品活体状态"),
                        )
                        .ok()
                        .flatten()
                        .is_some()
                {
                    refreshed += 1;
                }
            }
            self.update(|s| s.reports_refreshed = refreshed);
        }

        let cancelled = self.cancel.load(Ordering::SeqCst);
        self.update(|s| {
            s.running = false;
            s.phase = if cancelled {
                "cancelled".into()
            } else {
                "completed".into()
            };
            s.finished_at = Some(Storage::now_ts());
        });
        self.running.store(false, Ordering::SeqCst);
        state.invalidate_summary_cache();

        let snap = self.snapshot();
        state.logs.push(
            "info",
            "safeguard::sweeper",
            format!(
                "Legacy sweep {} (titles={}, poisoned_reset={}, processed={}/{}, live={}, limited={}, dead={}, deep={}/{}, reports={})",
                snap.phase,
                snap.titles_restored,
                snap.poisoned_findings_reset,
                snap.processed_findings,
                snap.total_findings_queued,
                snap.verified_live,
                snap.verified_limited,
                snap.verified_dead,
                snap.deep_retested,
                snap.deep_total_queued,
                snap.reports_refreshed
            ),
        );
    }
}

fn severity_rank(sev: Severity) -> u8 {
    match sev {
        Severity::Critical => 0,
        Severity::High => 1,
        Severity::Medium => 2,
        Severity::Low => 3,
        Severity::Info => 4,
    }
}

fn severity_rank_str(raw: &str) -> u8 {
    match raw.trim().to_ascii_lowercase().as_str() {
        "critical" => 0,
        "high" => 1,
        "medium" => 2,
        "low" => 3,
        "info" => 4,
        _ => 1,
    }
}

fn is_internal_host(host: &str) -> bool {
    let h = host
        .trim()
        .trim_start_matches('[')
        .trim_end_matches(']')
        .to_ascii_lowercase();
    if h.is_empty() {
        return false;
    }
    if h == "localhost"
        || h.ends_with(".cluster.local")
        || h.ends_with(".svc")
        || h.ends_with(".local")
    {
        return true;
    }
    if let Ok(ip) = h.parse::<IpAddr>() {
        return match ip {
            IpAddr::V4(v4) => {
                v4.is_private()
                    || v4.is_loopback()
                    || v4.is_link_local()
                    || v4.is_unspecified()
                    || (v4.octets()[0] == 100 && (v4.octets()[1] & 0b1100_0000) == 64)
            }
            IpAddr::V6(v6) => v6.is_loopback() || v6.is_unspecified(),
        };
    }
    false
}

fn has_public_http_url(raw_text: &str) -> bool {
    let mut rest = raw_text;
    loop {
        let next_idx = match (rest.find("http://"), rest.find("https://")) {
            (Some(a), Some(b)) => Some(a.min(b)),
            (Some(a), None) => Some(a),
            (None, Some(b)) => Some(b),
            (None, None) => None,
        };
        let Some(idx) = next_idx else {
            break;
        };
        let after = &rest[idx..];
        let scheme_len = if after.starts_with("https://") { 8 } else { 7 };
        let tail = &after[scheme_len..];
        let authority = tail
            .split(|c: char| c.is_whitespace() || matches!(c, '/' | '?' | '#' | '"' | '\'' | ')' | ']' | '}' | ',' | ';'))
            .next()
            .unwrap_or("");
        let host_port = authority.rsplit('@').next().unwrap_or(authority);
        let host = if host_port.starts_with('[') {
            host_port
                .split(']')
                .next()
                .map(|s| s.trim_start_matches('['))
                .unwrap_or("")
        } else {
            host_port.split(':').next().unwrap_or("")
        };
        if !host.is_empty() && !is_internal_host(host) && (host.contains('.') || host.parse::<IpAddr>().is_ok()) {
            return true;
        }
        rest = &tail[authority.len()..];
    }
    false
}

fn is_internal_only_candidate(ctx: &CandidateContext) -> bool {
    if ctx.secret_kind.is_some() || ctx.secret.is_some() {
        return false;
    }
    let Some(ref host) = ctx.target_host else {
        return false;
    };
    is_internal_host(host) && !has_public_http_url(&ctx.raw_text)
}
