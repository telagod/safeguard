use std::sync::Arc;
use std::sync::atomic::{AtomicBool, Ordering};
use std::time::{Duration, SystemTime, UNIX_EPOCH};

use dashmap::DashMap;
use safeguard_core::exploration::{ServerEvent, Task};
use safeguard_storage::workflow_ext::FindingDiff;
use serde_json::json;
use tokio::sync::watch;
use tokio::task::JoinHandle;
use tracing::{info, warn};

use crate::state::AppState;
use crate::sweeper::SweepOptions;

struct JobLockGuard {
    locks: Arc<DashMap<i64, ()>>,
    job_id: i64,
}

impl Drop for JobLockGuard {
    fn drop(&mut self) {
        self.locks.remove(&self.job_id);
    }
}

pub async fn run_scheduled_job_now(
    state: &AppState,
    job_id: i64,
) -> Result<(Task, FindingDiff), String> {
    if state.scheduled_job_locks.insert(job_id, ()).is_some() {
        return Err(format!("scheduled job {job_id} is already launching"));
    }
    let _guard = JobLockGuard {
        locks: state.scheduled_job_locks.clone(),
        job_id,
    };

    let job = state
        .storage
        .get_scheduled_job(job_id)
        .map_err(|e| e.to_string())?
        .ok_or_else(|| format!("scheduled job {job_id} not found"))?;

    // Overlap guard: skip spawning a new run if the previous task for this job is still active.
    if let Some(prev_tid) = job.last_task_id
        && let Ok(Some(prev_task)) = state.storage.get_task(prev_tid)
        && !prev_task.status.is_terminal()
    {
        return Err(format!(
            "scheduled job {job_id} skipped: previous task #{prev_tid} is still {}",
            prev_task.status.as_str()
        ));
    }

    let cols: Vec<i64> = job.collection_id.into_iter().collect();
    let max_workers = job.max_workers.clamp(1, 64) as usize;
    let task = state
        .storage
        .create_task_with_timeout(
            &job.title,
            &job.goal,
            &job.description,
            max_workers,
            &cols,
            job.timeout_seconds,
        )
        .map_err(|e| e.to_string())?;

    let prev_task_id = job.last_task_id;
    let started = if state.engine.has_provider() {
        match state.engine.start_task(task.id).await {
            Ok(()) => true,
            Err(e) => {
                warn!(job_id = job.id, task_id = task.id, error = %e, "scheduled job failed to start task");
                state.logs.push(
                    "warn",
                    "safeguard::scheduler",
                    format!(
                        "Scheduled job #{} spawned task #{} but start_task failed: {e}",
                        job.id, task.id
                    ),
                );
                false
            }
        }
    } else {
        false
    };

    state
        .storage
        .mark_scheduled_job_ran(job.id, task.id)
        .map_err(|e| e.to_string())?;
    state.invalidate_summary_cache();

    state.logs.push(
        "info",
        "safeguard::scheduler",
        format!(
            "Scheduled job #{} '{}' spawned task #{} (started={started})",
            job.id, job.name, task.id
        ),
    );
    info!(
        job_id = job.id,
        task_id = task.id,
        started,
        "scheduled job executed"
    );

    // Compute finding diff AFTER the spawned task completes (not at t=0 when it has 0 findings).
    if started {
        let st_bg = state.clone();
        let job_name = job.name.clone();
        let tid = task.id;
        let jid = job.id;
        tokio::spawn(async move {
            let mut rx = st_bg.events.subscribe();
            let mut poll = tokio::time::interval(Duration::from_secs(10));
            let deadline = tokio::time::Instant::now() + Duration::from_secs(6 * 3600);
            loop {
                tokio::select! {
                    _ = tokio::time::sleep_until(deadline) => break,
                    _ = poll.tick() => {
                        match st_bg.storage.get_task(tid) {
                            Ok(Some(t)) if t.status.is_terminal() => break,
                            Ok(None) => return,
                            _ => {}
                        }
                    }
                    ev = rx.recv() => {
                        if let Ok(ServerEvent::TaskStatus { task_id, status, .. }) = ev
                            && task_id == tid
                            && safeguard_core::exploration::TaskStatus::parse_str(&status).is_terminal()
                        {
                            break;
                        }
                    }
                }
            }
            if let Ok(diff) = st_bg.storage.compute_finding_diff(tid, prev_task_id)
                && diff.new_findings_count > 0
            {
                let payload = json!({
                    "type": "schedule_diff",
                    "severity": "high",
                    "title": format!("定时巡检 [{}] 发现 {} 项新增漏洞", job_name, diff.new_findings_count),
                    "summary": diff.new_titles.join("; "),
                    "job_id": jid,
                    "task_id": tid,
                    "previous_task_id": prev_task_id,
                })
                .to_string();
                let _ = st_bg
                    .storage
                    .insert_notify_event(None, "schedule_diff", &payload);
            }
        });
    }

    let initial_diff = FindingDiff {
        current_task_id: task.id,
        previous_task_id: prev_task_id,
        new_findings_count: 0,
        new_titles: Vec::new(),
    };

    Ok((task, initial_diff))
}

pub fn spawn_scheduler(state: AppState) -> (watch::Sender<bool>, JoinHandle<()>) {
    let (tx, mut rx) = watch::channel(false);
    let maint_running = Arc::new(AtomicBool::new(false));
    let handle = tokio::spawn(async move {
        let mut interval = tokio::time::interval(Duration::from_secs(30));
        let mut ticks = 0u64;
        let mut auto_sweep_checked_boot = false;
        let mut last_periodic_sweep_ts: i64 = 0;
        let mut storage_maint_boot_done = false;
        let mut last_storage_maint_ts: i64 = 0;
        // Skip immediate initial tick so server boot finishes cleanly first
        interval.tick().await;
        loop {
            tokio::select! {
                _ = rx.changed() => {
                    if *rx.borrow() {
                        break;
                    }
                }
                _ = interval.tick() => {
                    ticks += 1;
                    let now = SystemTime::now()
                        .duration_since(UNIX_EPOCH)
                        .map(|d| d.as_secs() as i64)
                        .unwrap_or(0);

                    if ticks >= 2
                        && (!storage_maint_boot_done || now - last_storage_maint_ts >= 6 * 3600)
                        && maint_running
                            .compare_exchange(false, true, Ordering::SeqCst, Ordering::SeqCst)
                            .is_ok()
                    {
                        storage_maint_boot_done = true;
                        last_storage_maint_ts = now;
                        let st_maint = state.storage.clone();
                        let dd_maint = state.cfg.data_dir.clone();
                        let guard_flag = maint_running.clone();
                        tokio::spawn(async move {
                            let _ = tokio::task::spawn_blocking(move || {
                                let (stripped, deleted) = st_maint
                                    .prune_llm_call_records_retention(3 * 86400, 30 * 86400, 2000)
                                    .unwrap_or((0, 0));
                                let traffic_pruned =
                                    st_maint.prune_traffic_to_quota(None).unwrap_or(0);
                                let tmp_pruned = safeguard_agent::workspace::prune_stale_workspace_tmp(
                                    &dd_maint,
                                    Duration::from_secs(2 * 3600),
                                );
                                let mut term_tmp_cleaned = 0usize;
                                for t in st_maint.list_tasks().unwrap_or_default() {
                                    if t.status.is_terminal() {
                                        safeguard_agent::workspace::cleanup_workspace_tmp(
                                            &dd_maint,
                                            t.id,
                                        );
                                        term_tmp_cleaned += 1;
                                    }
                                }
                                if stripped + deleted + traffic_pruned + tmp_pruned > 0 {
                                    info!(
                                        llm_stripped = stripped,
                                        llm_deleted = deleted,
                                        traffic_pruned,
                                        tmp_pruned,
                                        term_tmp_cleaned,
                                        "periodic storage & workspace lifecycle cleanup finished"
                                    );
                                }
                            })
                            .await;
                            guard_flag.store(false, Ordering::SeqCst);
                        });
                    }

                    // Automatic self-healing legacy & stale verification sweep:
                    // 1) Once on boot (30s after start) if unverified legacy findings exist
                    // 2) Every 6 hours automatically refresh stale verifications (>24h old)
                    let auto_sweep_enabled = state
                        .storage
                        .get_setting("auto_funnel_sweep")
                        .ok()
                        .flatten()
                        .is_none_or(|v| !matches!(v.trim(), "0" | "false" | "off"));
                    if auto_sweep_enabled {
                        if state.sweeper.is_running() {
                            auto_sweep_checked_boot = true;
                        } else if !auto_sweep_checked_boot {
                            auto_sweep_checked_boot = true;
                            if let Ok(stats) = state.storage.funnel_stats(None)
                                && stats.candidate > 0
                            {
                                info!(
                                    unverified = stats.unverified,
                                    candidates = stats.candidate,
                                    "auto-triggering startup legacy verification sweep"
                                );
                                let _ = state.sweeper.spawn_sweep(
                                    state.clone(),
                                    SweepOptions {
                                        reclassify_assets: false,
                                        include_deep_retest: false,
                                        refresh_reports: false,
                                        skip_paused_tasks: true,
                                        ..SweepOptions::default()
                                    },
                                );
                                last_periodic_sweep_ts = now;
                            }
                        } else if now - last_periodic_sweep_ts >= 6 * 3600 {
                            last_periodic_sweep_ts = now;
                            let _ = state.sweeper.spawn_sweep(
                                state.clone(),
                                SweepOptions {
                                    reclassify_assets: false,
                                    include_deep_retest: false,
                                    deep_limit: 0,
                                    stale_hours: Some(24),
                                    max_findings: 1000,
                                    skip_paused_tasks: true,
                                    refresh_reports: false,
                                    ..SweepOptions::default()
                                },
                            );
                        }
                    }

                    let due = match state.storage.list_due_scheduled_jobs(now) {
                        Ok(list) => list,
                        Err(e) => {
                            warn!(error = %e, "scheduler failed to query due jobs");
                            continue;
                        }
                    };
                    for job in due {
                        if let Err(e) = run_scheduled_job_now(&state, job.id).await {
                            warn!(job_id = job.id, error = %e, "scheduled job execution failed");
                            state.logs.push(
                                "warn",
                                "safeguard::scheduler",
                                format!("Scheduled job #{} failed: {e}", job.id),
                            );
                        }
                    }
                }
            }
        }
    });
    (tx, handle)
}
