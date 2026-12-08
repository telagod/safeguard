use std::sync::atomic::{AtomicBool, Ordering};
use std::sync::{Arc, Mutex};

use futures_util::stream::{self, StreamExt};
use safeguard_agent::retester::run_finding_retest;
use safeguard_core::exploration::{FindingLiveness, FindingStage, Severity};
use safeguard_storage::Storage;
use safeguard_verifier::{extract_candidate_context, infer_finding_domain};
use serde::{Deserialize, Serialize};
use tracing::{info, warn};

use crate::state::AppState;

#[derive(Debug, Clone, Serialize, Deserialize)]
pub struct SweepOptions {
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

fn default_max_findings() -> usize {
    2000
}

impl Default for SweepOptions {
    fn default() -> Self {
        Self {
            reclassify_assets: true,
            backfill_links: true,
            verify_legacy_findings: true,
            include_deep_retest: true,
            deep_limit: default_deep_limit(),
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
    pub reclassified_assets: usize,
    pub linked_findings: usize,
    pub domains_backfilled: usize,
    pub total_findings_queued: usize,
    pub processed_findings: usize,
    pub gate1_rejected: usize,
    pub verified_live: usize,
    pub verified_dead: usize,
    pub needs_review: usize,
    pub deep_retested: usize,
    pub deep_live: usize,
    pub deep_dead: usize,
    pub assets_updated: usize,
    pub last_error: Option<String>,
}

/// Fully automatic, cancelable, observable background sweeper for legacy assets & findings.
pub struct FunnelSweeper {
    running: AtomicBool,
    cancel: AtomicBool,
    status: Mutex<SweepStatus>,
}

impl Default for FunnelSweeper {
    fn default() -> Self {
        Self::new()
    }
}

impl FunnelSweeper {
    pub fn new() -> Self {
        Self {
            running: AtomicBool::new(false),
            cancel: AtomicBool::new(false),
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
            true
        } else {
            false
        }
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
        state.logs.push(
            "info",
            "safeguard::sweeper",
            format!(
                "Starting automatic legacy asset & finding sweep (reclassify={}, backfill={}, stage2={}, deep={}, deep_limit={})",
                opts.reclassify_assets,
                opts.backfill_links,
                opts.verify_legacy_findings,
                opts.include_deep_retest,
                opts.deep_limit
            ),
        );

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

        // Load candidate legacy findings
        let stale_before = opts.stale_hours.map(|h| Storage::now_ts() - (h as i64) * 3600);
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
        let mut stage3_candidates: Vec<i64> = Vec::new();
        if opts.verify_legacy_findings && !findings.is_empty() && !self.cancel.load(Ordering::SeqCst)
        {
            self.update(|s| s.phase = "stage2_verifying".into());
            let verifier = state.engine.verifier();
            let finding_ids: Vec<(i64, Severity)> =
                findings.iter().map(|f| (f.id, f.severity)).collect();

            let mut results_stream = stream::iter(finding_ids.into_iter().map(|(fid, sev)| {
                let v = verifier.clone();
                async move {
                    let res = v.verify_finding_now(fid, None).await;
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
                        self.update(|s| {
                            s.processed_findings += 1;
                            if outcome.verifier_id.starts_with("gate1:") {
                                s.gate1_rejected += 1;
                                s.verified_dead += 1;
                            } else if outcome.liveness == FindingLiveness::Live {
                                s.verified_live += 1;
                            } else if outcome.liveness.is_dead()
                                || updated.stage == FindingStage::ArchivedDead.as_str()
                            {
                                s.verified_dead += 1;
                            } else {
                                s.needs_review += 1;
                            }
                        });
                        if updated.stage == FindingStage::NeedsReview.as_str()
                            && matches!(sev, Severity::Critical | Severity::High)
                        {
                            stage3_candidates.push(fid);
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

        // Phase D: Bounded Stage 3 Deep Retester for high/critical unmatched findings (only if LLM is configured)
        let deep_limit = opts.deep_limit.min(50);
        if opts.include_deep_retest
            && deep_limit > 0
            && !stage3_candidates.is_empty()
            && !self.cancel.load(Ordering::SeqCst)
            && let Some(provider) = state.engine.provider_for_task(0)
        {
            self.update(|s| s.phase = "stage3_deep_retest".into());
            let selected: Vec<i64> = stage3_candidates.into_iter().take(deep_limit).collect();
            let (proxy_addr, ca_pem_path) = state.engine.proxy_settings();
            let http_client = state.http_client.clone();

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
                async move {
                    let Ok(Some(f)) = st.get_finding(fid) else {
                        return None;
                    };
                    run_finding_retest(
                        st,
                        gd,
                        pr,
                        hc,
                        pv,
                        f,
                        "旧资产全自动整理复测（Stage 3 深度验证与额度评估）".into(),
                        pa,
                        ca,
                        sd,
                        dd,
                    )
                    .await
                    .ok()
                }
            }))
            .buffer_unordered(3);

            while let Some(rt_opt) = deep_stream.next().await {
                if self.cancel.load(Ordering::SeqCst) {
                    break;
                }
                if let Some(rt) = rt_opt {
                    self.update(|s| {
                        s.deep_retested += 1;
                        match rt.verdict.as_str() {
                            "reproducible" => s.deep_live += 1,
                            "fixed" => s.deep_dead += 1,
                            _ => {}
                        }
                    });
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
                "Legacy sweep {} (reclassified={}, linked={}, processed={}/{}, live={}, dead={}, gate1={}, review={}, deep={}, assets_updated={})",
                snap.phase,
                snap.reclassified_assets,
                snap.linked_findings,
                snap.processed_findings,
                snap.total_findings_queued,
                snap.verified_live,
                snap.verified_dead,
                snap.gate1_rejected,
                snap.needs_review,
                snap.deep_retested,
                snap.assets_updated
            ),
        );
    }
}
