use std::time::{Duration, SystemTime, UNIX_EPOCH};

use safeguard_core::exploration::Task;
use safeguard_storage::workflow_ext::FindingDiff;
use serde_json::json;
use tokio::sync::watch;
use tracing::{info, warn};

use crate::state::AppState;

pub async fn run_scheduled_job_now(
    state: &AppState,
    job_id: i64,
) -> Result<(Task, FindingDiff), String> {
    let job = state
        .storage
        .get_scheduled_job(job_id)
        .map_err(|e| e.to_string())?
        .ok_or_else(|| format!("scheduled job {job_id} not found"))?;

    let cols: Vec<i64> = job.collection_id.into_iter().collect();
    let max_workers = job.max_workers.max(1) as usize;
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

    if state.engine.has_provider() {
        let _ = state.engine.start_task(task.id).await;
    }

    let diff = state
        .storage
        .compute_finding_diff(task.id, job.last_task_id)
        .unwrap_or(FindingDiff {
            current_task_id: task.id,
            previous_task_id: job.last_task_id,
            new_findings_count: 0,
            new_titles: Vec::new(),
        });

    state
        .storage
        .mark_scheduled_job_ran(job.id, task.id)
        .map_err(|e| e.to_string())?;

    state.logs.push(
        "info",
        "safeguard::scheduler",
        format!(
            "Scheduled job #{} '{}' spawned task #{} (diff new findings={})",
            job.id, job.name, task.id, diff.new_findings_count
        ),
    );
    info!(
        job_id = job.id,
        task_id = task.id,
        diff_count = diff.new_findings_count,
        "scheduled job executed"
    );

    if diff.new_findings_count > 0 {
        let payload = json!({
            "type": "schedule_diff",
            "severity": "high",
            "title": format!("定时巡检 [{}] 发现 {} 项新增漏洞", job.name, diff.new_findings_count),
            "summary": diff.new_titles.join("; "),
            "job_id": job.id,
            "task_id": task.id,
            "previous_task_id": job.last_task_id,
        })
        .to_string();
        let _ = state.storage.insert_notify_event(None, "schedule_diff", &payload);
    }

    Ok((task, diff))
}

pub fn spawn_scheduler(state: AppState) -> watch::Sender<bool> {
    let (tx, mut rx) = watch::channel(false);
    tokio::spawn(async move {
        let mut interval = tokio::time::interval(Duration::from_secs(30));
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
                    let now = SystemTime::now()
                        .duration_since(UNIX_EPOCH)
                        .map(|d| d.as_secs() as i64)
                        .unwrap_or(0);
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
    tx
}
