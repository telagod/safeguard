use std::collections::{BTreeMap, HashMap, HashSet, VecDeque};

fn collapse_ws_lower(s: &str) -> String {
    s.split_whitespace()
        .collect::<Vec<_>>()
        .join(" ")
        .to_ascii_lowercase()
}

use rusqlite::{Connection, OptionalExtension, params};
use safeguard_core::asset::{
    Asset, AssetCategory, AssetFilter, AttackSurfaceScore, classify_asset, score_asset_priority,
};
use safeguard_core::exploration::{
    ActivityEvent, EdgeRel, ExplorationEdge, ExplorationNode, Finding, NodeKind, Severity, Task,
    TaskConstraint, TaskCoverage, TaskStatus,
};
use safeguard_core::text::{finding_dedup_hash, truncate_utf8};
use serde::Serialize;

use crate::blob::{ACTIVITY_INLINE_MAX, compress_inline, decompress_inline};
use crate::db::Storage;
use crate::error::{Result, StorageError};
use crate::traffic::TrafficSummary;

pub(crate) const FINDING_BRIEF_COLS: &str = "id, task_id, node_id, asset_id, title, severity, vuln_type, status, summary, created_at, updated_at, stage, liveness, value_tier, domain, verifier_id, proof_traffic_id, valuation_json, lineage_json, verified_at";

#[derive(Debug, Clone, Default)]
pub struct FindingsBriefFilter {
    pub task_id: Option<i64>,
    pub severities: Vec<String>,
    pub statuses: Vec<String>,
    pub livenesses: Vec<String>,
    pub tiers: Vec<String>,
    pub domains: Vec<String>,
    pub since_ts: Option<i64>,
    pub has_proof: bool,
    pub query: Option<String>,
    pub sort: String,
    pub dir: String,
    pub limit: usize,
}

#[derive(Debug, Clone, Serialize)]
pub struct PlannerDelta {
    pub payload: serde_json::Value,
    pub max_node_id: i64,
    pub max_finding_id: i64,
    pub intent_states: HashMap<i64, String>,
}

#[derive(Debug, Clone, Serialize)]
pub struct FindingRetest {
    pub id: i64,
    pub finding_id: i64,
    pub status: String,
    pub verdict: String,
    pub note: String,
    pub summary: String,
    pub evidence: serde_json::Value,
    pub created_at: i64,
    pub completed_at: Option<i64>,
}

#[derive(Debug, Clone, Serialize)]
pub struct FindingLineage {
    pub finding: Finding,
    pub nodes: Vec<ExplorationNode>,
    pub edges: Vec<ExplorationEdge>,
    pub assets: Vec<Asset>,
    pub pinned_traffic: Vec<TrafficSummary>,
}

#[derive(Debug, Clone, Serialize)]
pub struct PlannerStateSnapshot {
    pub fingerprint: u64,
    pub open_intents: usize,
    pub running_intents: usize,
    pub done_intents: usize,
    pub facts_count: usize,
    pub findings_count: usize,
    pub goals_open: usize,
    pub hints_count: usize,
}

#[derive(Debug, Clone, Serialize)]
pub struct WorkerTelemetrySummary {
    pub worker: String,
    pub agent_key: String,
    pub step_count: usize,
    pub error_count: usize,
    pub input_tokens: i64,
    pub output_tokens: i64,
    pub cache_read_tokens: i64,
    pub total_duration_ms: u64,
    pub first_ts: i64,
    pub last_ts: i64,
    pub latest_node_id: Option<i64>,
    pub latest_tool: String,
    pub latest_kind: String,
    pub latest_summary: String,
    pub has_anomaly: bool,
}

#[derive(Debug, Clone, Serialize)]
pub struct NodeAnchorBrief {
    pub node_id: i64,
    pub asset_id: i64,
    pub host: String,
    pub port: u16,
    pub category: String,
}

#[derive(Debug, Clone, Serialize)]
pub struct GraphOverview {
    pub task: Task,
    pub round_no: i64,
    pub coverage: TaskCoverage,
    pub constraints: Vec<TaskConstraint>,
    pub goals: Vec<ExplorationNode>,
    pub intents: Vec<ExplorationNode>,
    pub facts: Vec<ExplorationNode>,
    pub findings: Vec<ExplorationNode>,
    pub hints: Vec<ExplorationNode>,
    pub digests: Vec<ExplorationNode>,
    pub edges: Vec<ExplorationEdge>,
    pub anchors: Vec<NodeAnchorBrief>,
    pub worker_summaries: Vec<WorkerTelemetrySummary>,
    pub planner_stats: Option<PlannerStateSnapshot>,
}

#[derive(Debug, Clone, Default)]
pub struct NewActivity {
    pub task_id: i64,
    pub node_id: Option<i64>,
    pub worker: String,
    pub kind: String,
    pub tool: String,
    pub is_error: bool,
    pub summary: String,
    pub detail: String,
    pub input_tokens: i64,
    pub output_tokens: i64,
    pub cache_read_tokens: i64,
    pub span_id: String,
    pub parent_span_id: String,
    pub agent_key: String,
    pub duration_ms: u64,
    pub meta: serde_json::Value,
}

#[derive(Debug, Clone)]
pub struct NewFinding {
    pub task_id: Option<i64>,
    pub node_id: Option<i64>,
    pub asset_id: Option<i64>,
    pub title: String,
    pub severity: Severity,
    pub vuln_type: String,
    pub summary: String,
    pub evidence: serde_json::Value,
}

#[derive(Debug, Clone, Serialize)]
pub struct TokenTotals {
    pub input_tokens: i64,
    pub output_tokens: i64,
    pub cache_read_tokens: i64,
}

impl Storage {
    pub fn create_task(
        &self,
        title: &str,
        goal: &str,
        description: &str,
        max_workers: usize,
        collection_ids: &[i64],
    ) -> Result<Task> {
        self.create_task_with_timeout(title, goal, description, max_workers, collection_ids, 0)
    }

    pub fn create_task_with_timeout(
        &self,
        title: &str,
        goal: &str,
        description: &str,
        max_workers: usize,
        collection_ids: &[i64],
        timeout_seconds: i64,
    ) -> Result<Task> {
        self.create_task_full(
            title,
            goal,
            description,
            max_workers,
            collection_ids,
            &[],
            timeout_seconds,
            "worker",
        )
    }

    #[allow(clippy::too_many_arguments)]
    pub fn create_task_full(
        &self,
        title: &str,
        goal: &str,
        description: &str,
        max_workers: usize,
        collection_ids: &[i64],
        asset_ids: &[i64],
        timeout_seconds: i64,
        agent_key: &str,
    ) -> Result<Task> {
        let now = Self::now_ts();
        let workers = max_workers.clamp(1, 32) as i64;
        let timeout_sec = timeout_seconds.max(0);
        let clean_agent = if agent_key.trim().is_empty() {
            "worker"
        } else {
            agent_key.trim()
        };
        self.with_writer(|conn| {
            let tx = conn.transaction()?;
            tx.execute(
                "INSERT INTO tasks(title, goal, description, status, round_no, max_workers, timeout_seconds, agent_key, last_active_at, created_at, updated_at)
                 VALUES (?1, ?2, ?3, 'running', 0, ?4, ?5, ?6, ?7, ?7, ?7)",
                params![title.trim(), goal.trim(), description.trim(), workers, timeout_sec, clean_agent, now],
            )?;
            let task_id = tx.last_insert_rowid();

            tx.execute(
                "INSERT INTO exploration_nodes(task_id, kind, state, priority, summary, owner, created_at, updated_at)
                 VALUES (?1, 'begin', 'open', 0, 'Task Root', 'system', ?2, ?2)",
                params![task_id, now],
            )?;
            let begin_id = tx.last_insert_rowid();

            let goal_payload = compress_inline(
                &serde_json::to_vec(&serde_json::json!({ "goal": goal.trim() }))?,
            )?;
            tx.execute(
                "INSERT INTO exploration_nodes(task_id, kind, state, priority, summary, payload_zstd, owner, created_at, updated_at)
                 VALUES (?1, 'goal', 'open', 100, ?2, ?3, 'operator', ?4, ?4)",
                params![task_id, goal.trim(), goal_payload, now],
            )?;
            let goal_id = tx.last_insert_rowid();

            tx.execute(
                "INSERT INTO exploration_edges(task_id, src_id, dst_id, rel) VALUES (?1, ?2, ?3, 'spawns')",
                params![task_id, begin_id, goal_id],
            )?;

            if !collection_ids.is_empty() {
                let mut scope_stmt = tx.prepare_cached(
                    "INSERT INTO task_scopes(task_id, kind, value) VALUES (?1, 'collection', ?2) ON CONFLICT DO NOTHING",
                )?;
                let mut copy_stmt = tx.prepare_cached(
                    "INSERT INTO task_assets(task_id, asset_id, source_node_id)
                     SELECT ?1, asset_id, ?2 FROM collection_assets WHERE collection_id = ?3
                     ON CONFLICT DO NOTHING",
                )?;
                for &cid in collection_ids {
                    scope_stmt.execute(params![task_id, cid.to_string()])?;
                    copy_stmt.execute(params![task_id, begin_id, cid])?;
                }
            }

            if !asset_ids.is_empty() {
                let mut asset_stmt = tx.prepare_cached(
                    "INSERT INTO task_assets(task_id, asset_id, source_node_id)
                     VALUES (?1, ?2, ?3) ON CONFLICT DO NOTHING",
                )?;
                let mut mark_stmt = tx.prepare_cached(
                    "UPDATE assets SET triage_status = 'processing'
                     WHERE id = ?1 AND triage_status = 'unprocessed'",
                )?;
                for &aid in asset_ids {
                    asset_stmt.execute(params![task_id, aid, begin_id])?;
                    let _ = mark_stmt.execute([aid]);
                }
            }

            let task = scan_task_tx(&tx, task_id)?;
            tx.commit()?;
            Ok(task)
        })
    }

    pub fn get_task(&self, task_id: i64) -> Result<Option<Task>> {
        self.with_reader(|conn| {
            let sql = format!("SELECT {TASK_SELECT_COLS} FROM tasks WHERE id = ?1");
            conn.query_row(&sql, [task_id], scan_task_row)
                .optional()
                .map_err(Into::into)
        })
    }

    pub fn list_tasks(&self) -> Result<Vec<Task>> {
        self.with_reader(|conn| {
            let sql = format!(
                "SELECT {TASK_SELECT_COLS} FROM tasks
                 ORDER BY MAX(last_active_at, updated_at, created_at) DESC, id DESC"
            );
            let mut stmt = conn.prepare_cached(&sql)?;
            let rows = stmt.query_map([], scan_task_row)?;
            rows.collect::<std::result::Result<Vec<_>, _>>()
                .map_err(Into::into)
        })
    }

    pub fn mark_task_assets_done(&self, task_id: i64) -> Result<usize> {
        self.with_writer(|conn| {
            let n = conn.execute(
                "UPDATE assets SET triage_status = 'done'
                 WHERE id IN (SELECT asset_id FROM task_assets WHERE task_id = ?1)
                   AND triage_status IN ('unprocessed', 'processing')
                   AND NOT EXISTS (
                       SELECT 1 FROM task_assets ta
                       INNER JOIN tasks t ON t.id = ta.task_id
                       WHERE ta.asset_id = assets.id
                         AND ta.task_id != ?1
                         AND t.status IN ('queued', 'running', 'paused', 'settling')
                   )",
                [task_id],
            )?;
            Ok(n)
        })
    }

    pub fn update_task_status(&self, task_id: i64, status: TaskStatus) -> Result<bool> {
        let now = Self::now_ts();
        let wakes_task = matches!(status, TaskStatus::Running | TaskStatus::Queued);
        self.with_writer(|conn| {
            let sql = if wakes_task {
                "UPDATE tasks SET status = ?2, updated_at = ?3, last_active_at = MAX(last_active_at, ?3), archived = 0, archived_at = NULL WHERE id = ?1"
            } else {
                "UPDATE tasks SET status = ?2, updated_at = ?3, last_active_at = MAX(last_active_at, ?3) WHERE id = ?1"
            };
            let changed = conn.execute(sql, params![task_id, status.as_str(), now])?;
            Ok(changed > 0)
        })
    }

    pub fn set_task_archived(&self, task_id: i64, archived: bool) -> Result<bool> {
        let archived_at = if archived { Some(Self::now_ts()) } else { None };
        self.with_writer(|conn| {
            let changed = conn.execute(
                "UPDATE tasks SET archived = ?2, archived_at = ?3 WHERE id = ?1",
                params![task_id, if archived { 1 } else { 0 }, archived_at],
            )?;
            Ok(changed > 0)
        })
    }

    pub fn stamp_task_deadline(&self, task_id: i64, deadline_at: Option<i64>) -> Result<bool> {
        let now = Self::now_ts();
        self.with_writer(|conn| {
            Ok(conn.execute(
                "UPDATE tasks SET deadline_at = ?2, updated_at = ?3 WHERE id = ?1",
                params![task_id, deadline_at, now],
            )? > 0)
        })
    }

    pub fn delete_task(&self, task_id: i64) -> Result<bool> {
        self.with_writer(|conn| {
            let tx = conn.transaction_with_behavior(rusqlite::TransactionBehavior::Immediate)?;
            let blob_hashes: Vec<Vec<u8>> = {
                let mut stmt = tx.prepare_cached(
                    "SELECT detail_blob FROM activity WHERE task_id = ?1 AND detail_blob IS NOT NULL",
                )?;
                let rows = stmt.query_map([task_id], |r| r.get(0))?;
                rows.collect::<std::result::Result<Vec<_>, _>>()?
            };
            let mut to_unlink = Vec::new();
            for hash in blob_hashes {
                if let Some(path) = self.blobs.release_tx(&tx, &hash)? {
                    to_unlink.push(path);
                }
            }
            let deleted = tx.execute("DELETE FROM tasks WHERE id = ?1", [task_id])? > 0;
            tx.commit()?;
            for path in to_unlink {
                let _ = std::fs::remove_file(path);
            }
            Ok(deleted)
        })
    }

    pub fn increment_task_round(&self, task_id: i64) -> Result<i64> {
        let now = Self::now_ts();
        self.with_writer(|conn| {
            conn.query_row(
                "UPDATE tasks SET round_no = round_no + 1, updated_at = ?2 WHERE id = ?1 RETURNING round_no",
                params![task_id, now],
                |r| r.get(0),
            )
            .map_err(Into::into)
        })
    }

    pub fn add_task_constraint(&self, task_id: i64, kind: &str, text: &str) -> Result<TaskConstraint> {
        let now = Self::now_ts();
        let clean_kind = if kind.eq_ignore_ascii_case("allow") {
            "allow"
        } else {
            "deny"
        };
        self.with_writer(|conn| {
            conn.execute(
                "INSERT INTO task_constraints(task_id, kind, text, created_at) VALUES (?1, ?2, ?3, ?4)",
                params![task_id, clean_kind, text.trim(), now],
            )?;
            let id = conn.last_insert_rowid();
            Ok(TaskConstraint {
                id,
                task_id,
                kind: clean_kind.to_string(),
                text: text.trim().to_string(),
                created_at: now,
            })
        })
    }

    pub fn list_task_constraints(&self, task_id: i64) -> Result<Vec<TaskConstraint>> {
        self.with_reader(|conn| {
            let mut stmt = conn.prepare_cached(
                "SELECT id, task_id, kind, text, created_at FROM task_constraints WHERE task_id = ?1 ORDER BY id",
            )?;
            let rows = stmt.query_map([task_id], |r| {
                Ok(TaskConstraint {
                    id: r.get(0)?,
                    task_id: r.get(1)?,
                    kind: r.get(2)?,
                    text: r.get(3)?,
                    created_at: r.get(4)?,
                })
            })?;
            rows.collect::<std::result::Result<Vec<_>, _>>()
                .map_err(Into::into)
        })
    }

    pub fn list_goals(&self, task_id: i64) -> Result<Vec<ExplorationNode>> {
        self.with_reader(|conn| {
            let mut stmt = conn.prepare_cached(
                "SELECT id, task_id, kind, state, priority, summary, payload_zstd, owner, cold_since_round, created_at, updated_at
                 FROM exploration_nodes WHERE task_id = ?1 AND kind = 'goal' ORDER BY id ASC",
            )?;
            let rows = stmt.query_map([task_id], scan_node_row)?;
            rows.collect::<std::result::Result<Vec<_>, _>>()
                .map_err(Into::into)
        })
    }

    /// Add a goal and revive any terminal task back into active exploration when `revive` is true.
    pub fn add_task_goal(
        &self,
        task_id: i64,
        summary: &str,
        vulnclass: &str,
        revive: bool,
    ) -> Result<ExplorationNode> {
        let now = Self::now_ts();
        let payload_zstd = compress_inline(&serde_json::to_vec(&serde_json::json!({
            "goal": summary.trim(),
            "vulnclass": vulnclass.trim()
        }))?)?;
        self.with_writer(|conn| {
            let tx = conn.transaction()?;
            let begin_id: Option<i64> = tx
                .query_row(
                    "SELECT id FROM exploration_nodes WHERE task_id = ?1 AND kind = 'begin' ORDER BY id LIMIT 1",
                    [task_id],
                    |r| r.get(0),
                )
                .optional()?;

            tx.execute(
                "INSERT INTO exploration_nodes(task_id, kind, state, priority, summary, payload_zstd, owner, created_at, updated_at)
                 VALUES (?1, 'goal', 'open', 100, ?2, ?3, 'operator', ?4, ?4)",
                params![task_id, summary.trim(), payload_zstd, now],
            )?;
            let gid = tx.last_insert_rowid();
            if let Some(bid) = begin_id {
                tx.execute(
                    "INSERT INTO exploration_edges(task_id, src_id, dst_id, rel) VALUES (?1, ?2, ?3, 'spawns') ON CONFLICT DO NOTHING",
                    params![task_id, bid, gid],
                )?;
            }
            if revive {
                tx.execute(
                    "UPDATE tasks
                     SET status = CASE WHEN status IN ('paused','completed','stopped','failed','timeout') THEN 'running' ELSE status END,
                         deadline_at = CASE WHEN status IN ('paused','completed','stopped','failed','timeout') THEN NULL ELSE deadline_at END,
                         updated_at = ?2,
                         last_active_at = MAX(last_active_at, ?2),
                         archived = 0,
                         archived_at = NULL
                     WHERE id = ?1",
                    params![task_id, now],
                )?;
            } else {
                tx.execute(
                    "UPDATE tasks SET last_active_at = MAX(last_active_at, ?2) WHERE id = ?1",
                    params![task_id, now],
                )?;
            }
            let node = tx.query_row(
                "SELECT id, task_id, kind, state, priority, summary, payload_zstd, owner, cold_since_round, created_at, updated_at
                 FROM exploration_nodes WHERE id = ?1",
                [gid],
                scan_node_row,
            )?;
            tx.commit()?;
            Ok(node)
        })
    }

    /// Ensure the task has at least one `open` goal by returning an existing open goal,
    /// reopening the latest goal node, or creating a fallback goal.
    pub fn reopen_latest_goal_or_create(
        &self,
        task_id: i64,
        fallback_summary: &str,
    ) -> Result<ExplorationNode> {
        let now = Self::now_ts();
        let existing_open: Option<ExplorationNode> = self.with_reader(|conn| {
            conn.query_row(
                "SELECT id, task_id, kind, state, priority, summary, payload_zstd, owner, cold_since_round, created_at, updated_at
                 FROM exploration_nodes
                 WHERE task_id = ?1 AND kind = 'goal' AND state = 'open'
                 ORDER BY id DESC LIMIT 1",
                [task_id],
                scan_node_row,
            )
            .optional()
            .map_err(Into::into)
        })?;
        if let Some(open_node) = existing_open {
            return Ok(open_node);
        }
        let reopened = self.with_writer(|conn| {
            let latest_id: Option<i64> = conn
                .query_row(
                    "SELECT id FROM exploration_nodes
                     WHERE task_id = ?1 AND kind = 'goal'
                     ORDER BY id DESC LIMIT 1",
                    [task_id],
                    |r| r.get(0),
                )
                .optional()?;
            if let Some(gid) = latest_id {
                conn.execute(
                    "UPDATE exploration_nodes SET state = 'open', updated_at = ?2 WHERE id = ?1",
                    params![gid, now],
                )?;
                let node = conn.query_row(
                    "SELECT id, task_id, kind, state, priority, summary, payload_zstd, owner, cold_since_round, created_at, updated_at
                     FROM exploration_nodes WHERE id = ?1",
                    [gid],
                    scan_node_row,
                )?;
                return Ok(Some(node));
            }
            Ok(None)
        })?;
        if let Some(node) = reopened {
            return Ok(node);
        }
        self.add_task_goal(task_id, fallback_summary, "", false)
    }

    pub fn delete_task_goal(&self, task_id: i64, goal_id: i64) -> Result<bool> {
        self.with_writer(|conn| {
            Ok(conn.execute(
                "DELETE FROM exploration_nodes WHERE task_id = ?1 AND id = ?2 AND kind = 'goal'",
                params![task_id, goal_id],
            )? > 0)
        })
    }

    /// Prove a specific open goal (or all open goals when `goal_id` is None).
    /// Returns `true` when zero open goals remain and the task transitioned to `completed`.
    pub fn prove_goal_by_id(
        &self,
        task_id: i64,
        goal_id: Option<i64>,
        evidence_node_ids: &[i64],
        reason: &str,
    ) -> Result<bool> {
        let now = Self::now_ts();
        self.with_writer(|conn| {
            let tx = conn.transaction()?;
            if let Some(gid) = goal_id {
                let changed = tx.execute(
                    "UPDATE exploration_nodes SET state = 'met', updated_at = ?3
                     WHERE task_id = ?1 AND id = ?2 AND kind = 'goal' AND state = 'open'",
                    params![task_id, gid, now],
                )?;
                if changed == 0 {
                    tx.commit()?;
                    return Ok(false);
                }
                let mut edge_stmt = tx.prepare_cached(
                    "INSERT INTO exploration_edges(task_id, src_id, dst_id, rel)
                     VALUES (?1, ?2, ?3, 'proves') ON CONFLICT DO NOTHING",
                )?;
                for &eid in evidence_node_ids {
                    if eid > 0 && eid != gid {
                        let _ = edge_stmt.execute(params![task_id, eid, gid]);
                    }
                }
            } else {
                tx.execute(
                    "UPDATE exploration_nodes SET state = 'met', updated_at = ?2
                     WHERE task_id = ?1 AND kind = 'goal' AND state = 'open'",
                    params![task_id, now],
                )?;
            }

            let remaining: i64 = tx.query_row(
                "SELECT COUNT(*) FROM exploration_nodes WHERE task_id = ?1 AND kind = 'goal' AND state = 'open'",
                [task_id],
                |r| r.get(0),
            )?;
            let all_met = remaining == 0;
            if all_met {
                tx.execute(
                    "UPDATE tasks SET status = 'completed', updated_at = ?2 WHERE id = ?1",
                    params![task_id, now],
                )?;
            }
            if !reason.trim().is_empty() {
                tx.execute(
                    "INSERT INTO activity(task_id, node_id, worker, kind, summary, created_at)
                     VALUES (?1, ?2, 'planner', 'goal_met', ?3, ?4)",
                    params![task_id, goal_id, reason.trim(), now],
                )?;
            }
            tx.commit()?;
            Ok(all_met)
        })
    }

    pub fn begin_node_id(&self, task_id: i64) -> Result<Option<i64>> {
        self.with_reader(|conn| {
            conn.query_row(
                "SELECT id FROM exploration_nodes WHERE task_id = ?1 AND kind = 'begin' ORDER BY id LIMIT 1",
                [task_id],
                |r| r.get(0),
            )
            .optional()
            .map_err(Into::into)
        })
    }

    #[allow(clippy::too_many_arguments)]
    pub fn add_exploration_node(
        &self,
        task_id: i64,
        kind: NodeKind,
        state: &str,
        priority: i32,
        summary: &str,
        payload: &serde_json::Value,
        owner: &str,
        parent_ids: &[i64],
        rel: EdgeRel,
        anchor_asset_ids: &[i64],
    ) -> Result<ExplorationNode> {
        let now = Self::now_ts();
        let payload_zstd = if payload.is_null() {
            None
        } else {
            Some(compress_inline(&serde_json::to_vec(payload)?)?)
        };

        self.with_writer(|conn| {
            let tx = conn.transaction()?;
            tx.execute(
                "INSERT INTO exploration_nodes(task_id, kind, state, priority, summary, payload_zstd, owner, created_at, updated_at)
                 VALUES (?1, ?2, ?3, ?4, ?5, ?6, ?7, ?8, ?8)",
                params![
                    task_id,
                    kind.as_str(),
                    state,
                    priority,
                    summary.trim(),
                    payload_zstd.as_deref(),
                    owner,
                    now
                ],
            )?;
            let node_id = tx.last_insert_rowid();

            {
                let mut check_stmt = tx.prepare_cached(
                    "SELECT 1 FROM exploration_nodes WHERE id = ?1 AND task_id = ?2",
                )?;
                let mut edge_stmt = tx.prepare_cached(
                    "INSERT INTO exploration_edges(task_id, src_id, dst_id, rel) VALUES (?1, ?2, ?3, ?4) ON CONFLICT DO NOTHING",
                )?;
                for &pid in parent_ids {
                    if pid != node_id && pid > 0 {
                        let exists: bool = check_stmt
                            .query_row(params![pid, task_id], |_| Ok(()))
                            .optional()?
                            .is_some();
                        if exists {
                            edge_stmt.execute(params![task_id, pid, node_id, rel.as_str()])?;
                        }
                    }
                }
            }

            if !anchor_asset_ids.is_empty() {
                let mut anchor_stmt = tx.prepare_cached(
                    "INSERT INTO exploration_anchors(node_id, asset_id) VALUES (?1, ?2) ON CONFLICT DO NOTHING",
                )?;
                let mut task_asset_stmt = tx.prepare_cached(
                    "INSERT INTO task_assets(task_id, asset_id, source_node_id) VALUES (?1, ?2, ?3) ON CONFLICT DO NOTHING",
                )?;
                for &aid in anchor_asset_ids {
                    if aid > 0 {
                        anchor_stmt.execute(params![node_id, aid])?;
                        task_asset_stmt.execute(params![task_id, aid, node_id])?;
                    }
                }
            }

            let node = tx.query_row(
                "SELECT id, task_id, kind, state, priority, summary, payload_zstd, owner, cold_since_round, created_at, updated_at
                 FROM exploration_nodes WHERE id = ?1",
                [node_id],
                scan_node_row,
            )?;
            tx.commit()?;
            Ok(node)
        })
    }

    pub fn update_node_state(&self, node_id: i64, new_state: &str) -> Result<bool> {
        let now = Self::now_ts();
        self.with_writer(|conn| {
            Ok(conn.execute(
                "UPDATE exploration_nodes SET state = ?2, updated_at = ?3 WHERE id = ?1",
                params![node_id, new_state, now],
            )? > 0)
        })
    }

    pub fn get_node_detail(
        &self,
        task_id: i64,
        node_id: i64,
    ) -> Result<Option<ExplorationNode>> {
        self.with_reader(|conn| {
            conn.query_row(
                "SELECT id, task_id, kind, state, priority, summary, payload_zstd, owner, cold_since_round, created_at, updated_at
                 FROM exploration_nodes WHERE task_id = ?1 AND id = ?2",
                params![task_id, node_id],
                scan_node_row,
            )
            .optional()
            .map_err(Into::into)
        })
    }

    pub fn expand_digest(&self, task_id: i64, digest_id: i64) -> Result<Vec<ExplorationNode>> {
        self.with_reader(|conn| {
            let mut stmt = conn.prepare_cached(
                "SELECT n.id, n.task_id, n.kind, n.state, n.priority, n.summary, n.payload_zstd, n.owner, n.cold_since_round, n.created_at, n.updated_at
                 FROM exploration_edges e
                 INNER JOIN exploration_nodes n ON n.id = e.dst_id
                 WHERE e.task_id = ?1 AND e.src_id = ?2 AND e.rel = 'covers'
                 ORDER BY n.id ASC",
            )?;
            let rows = stmt.query_map(params![task_id, digest_id], scan_node_row)?;
            rows.collect::<std::result::Result<Vec<_>, _>>()
                .map_err(Into::into)
        })
    }

    pub fn list_active_hints(&self, task_id: i64) -> Result<Vec<ExplorationNode>> {
        self.with_reader(|conn| {
            let mut stmt = conn.prepare_cached(
                "SELECT id, task_id, kind, state, priority, summary, payload_zstd, owner, cold_since_round, created_at, updated_at
                 FROM exploration_nodes WHERE task_id = ?1 AND kind = 'hint' AND state = 'active' ORDER BY id DESC",
            )?;
            let rows = stmt.query_map([task_id], scan_node_row)?;
            rows.collect::<std::result::Result<Vec<_>, _>>()
                .map_err(Into::into)
        })
    }

    pub fn find_duplicate_open_intent(&self, task_id: i64, summary: &str) -> Result<Option<i64>> {
        let norm = collapse_ws_lower(summary);
        self.with_reader(|conn| {
            let mut stmt = conn.prepare_cached(
                "SELECT id, summary FROM exploration_nodes
                 WHERE task_id = ?1 AND kind = 'intent' AND state IN ('open','running')",
            )?;
            let mut rows = stmt.query([task_id])?;
            while let Some(r) = rows.next()? {
                let id: i64 = r.get(0)?;
                let s: String = r.get(1)?;
                if collapse_ws_lower(&s) == norm {
                    return Ok(Some(id));
                }
            }
            Ok(None)
        })
    }

    pub fn find_similar_open_intent(
        &self,
        task_id: i64,
        summary: &str,
        asset_ids: &[i64],
    ) -> Result<Option<i64>> {
        if let Some(exact) = self.find_duplicate_open_intent(task_id, summary)? {
            return Ok(Some(exact));
        }
        if asset_ids.is_empty() {
            return Ok(None);
        }
        let mut target_assets = asset_ids.to_vec();
        target_assets.sort_unstable();
        target_assets.dedup();
        let new_words: HashSet<String> = collapse_ws_lower(summary)
            .split_whitespace()
            .filter(|w| w.len() >= 2)
            .map(str::to_string)
            .collect();
        if new_words.is_empty() {
            return Ok(None);
        }

        self.with_reader(|conn| {
            let mut stmt = conn.prepare_cached(
                "SELECT id, summary FROM exploration_nodes
                 WHERE task_id = ?1 AND kind = 'intent' AND state IN ('open','running')
                 ORDER BY id DESC LIMIT 100",
            )?;
            let mut anchor_stmt = conn.prepare_cached(
                "SELECT asset_id FROM exploration_anchors WHERE node_id = ?1 ORDER BY asset_id ASC",
            )?;
            let mut rows = stmt.query([task_id])?;
            while let Some(r) = rows.next()? {
                let id: i64 = r.get(0)?;
                let s: String = r.get(1)?;
                let mut existing_assets: Vec<i64> = anchor_stmt
                    .query_map([id], |ar| ar.get(0))?
                    .collect::<std::result::Result<Vec<_>, _>>()?;
                existing_assets.dedup();
                if existing_assets != target_assets {
                    continue;
                }
                let ex_words: HashSet<String> = collapse_ws_lower(&s)
                    .split_whitespace()
                    .filter(|w| w.len() >= 2)
                    .map(str::to_string)
                    .collect();
                if ex_words.is_empty() {
                    continue;
                }
                let inter = new_words.intersection(&ex_words).count();
                let union = new_words.union(&ex_words).count();
                if union > 0 && (inter * 100) / union >= 70 {
                    return Ok(Some(id));
                }
            }
            Ok(None)
        })
    }

    pub fn rerun_intent(&self, task_id: i64, intent_id: i64) -> Result<bool> {
        let now = Self::now_ts();
        self.with_writer(|conn| {
            Ok(conn.execute(
                "UPDATE exploration_nodes SET state = 'open', owner = '', updated_at = ?3
                 WHERE task_id = ?1 AND id = ?2 AND kind = 'intent' AND state IN ('blocked','exhausted','stopped','done')",
                params![task_id, intent_id, now],
            )? > 0)
        })
    }

    pub fn rerun_blocked_intents(&self, task_id: i64) -> Result<usize> {
        let now = Self::now_ts();
        self.with_writer(|conn| {
            Ok(conn.execute(
                "UPDATE exploration_nodes SET state = 'open', owner = '', updated_at = ?2
                 WHERE task_id = ?1 AND kind = 'intent' AND state IN ('blocked','exhausted','stopped')",
                params![task_id, now],
            )?)
        })
    }

    pub fn soft_delete_intent(&self, task_id: i64, intent_id: i64, reason: &str) -> Result<bool> {
        let now = Self::now_ts();
        self.with_writer(|conn| {
            Ok(conn.execute(
                "UPDATE exploration_nodes SET state = 'deleted', delete_reason = ?3, updated_at = ?4
                 WHERE task_id = ?1 AND id = ?2 AND kind = 'intent'",
                params![task_id, intent_id, reason.trim(), now],
            )? > 0)
        })
    }

    pub fn add_task_scope(&self, task_id: i64, kind: &str, value: &str) -> Result<()> {
        let clean_kind = match kind.trim().to_ascii_lowercase().as_str() {
            "subdomain" | "root_domain" | "domain" => "domain",
            "ip" => "ip",
            "cidr" => "cidr",
            "collection" => "collection",
            _ => "asset",
        };
        let val = value.trim().to_ascii_lowercase();
        if val.is_empty() {
            return Ok(());
        }
        self.with_writer(|conn| {
            let tx = conn.transaction()?;
            tx.execute(
                "INSERT INTO task_scopes(task_id, kind, value) VALUES (?1, ?2, ?3) ON CONFLICT DO NOTHING",
                params![task_id, clean_kind, val],
            )?;
            if clean_kind == "domain" {
                let escaped = val
                    .replace('\\', "\\\\")
                    .replace('%', "\\%")
                    .replace('_', "\\_");
                tx.execute(
                    "INSERT INTO task_assets(task_id, asset_id)
                     SELECT ?1, id FROM assets WHERE host = ?2 OR host LIKE ?3 ESCAPE '\\'
                     ON CONFLICT DO NOTHING",
                    params![task_id, val, format!("%.{}", escaped)],
                )?;
            } else if clean_kind == "ip" {
                let ip_bytes = safeguard_core::asset::parse_ip_bytes(&val);
                if let Some(ref bytes) = ip_bytes {
                    tx.execute(
                        "INSERT INTO task_assets(task_id, asset_id)
                         SELECT ?1, id FROM assets WHERE host = ?2 OR ip_bytes = ?3
                         ON CONFLICT DO NOTHING",
                        params![task_id, val, bytes.as_slice()],
                    )?;
                } else {
                    tx.execute(
                        "INSERT INTO task_assets(task_id, asset_id)
                         SELECT ?1, id FROM assets WHERE host = ?2
                         ON CONFLICT DO NOTHING",
                        params![task_id, val],
                    )?;
                }
            }
            tx.commit()?;
            Ok(())
        })
    }

    pub fn build_task_scope_index(&self, task_id: i64) -> Result<safeguard_core::scope::TaskScopeIndex> {
        let scopes = self.list_task_scopes(task_id)?;
        let hosts: Vec<String> = self.with_reader(|conn| {
            let mut stmt = conn.prepare_cached(
                "SELECT a.host FROM assets a
                 INNER JOIN task_assets ta ON ta.asset_id = a.id
                 WHERE ta.task_id = ?1 AND a.host != '' LIMIT 2000",
            )?;
            let rows = stmt.query_map([task_id], |r| r.get::<_, String>(0))?;
            rows.collect::<std::result::Result<Vec<_>, _>>()
                .map_err(Into::into)
        })?;
        Ok(safeguard_core::scope::TaskScopeIndex::build(&scopes, &hosts))
    }

    pub fn list_task_scopes(&self, task_id: i64) -> Result<Vec<(String, String)>> {
        self.with_reader(|conn| {
            let mut stmt = conn.prepare_cached(
                "SELECT kind, value FROM task_scopes WHERE task_id = ?1 ORDER BY id ASC",
            )?;
            let rows = stmt.query_map([task_id], |r| Ok((r.get(0)?, r.get(1)?)))?;
            rows.collect::<std::result::Result<Vec<_>, _>>()
                .map_err(Into::into)
        })
    }

    pub fn claim_next_intent(
        &self,
        task_id: i64,
        worker_name: &str,
    ) -> Result<Option<ExplorationNode>> {
        let now = Self::now_ts();
        self.with_writer(|conn| {
            conn.query_row(
                "UPDATE exploration_nodes
                 SET state = 'running', owner = ?2, updated_at = ?3
                 WHERE id = (
                     SELECT id FROM exploration_nodes
                     WHERE task_id = ?1 AND kind = 'intent' AND state = 'open'
                     ORDER BY priority DESC, id ASC
                     LIMIT 1
                 )
                 RETURNING id, task_id, kind, state, priority, summary, payload_zstd, owner, cold_since_round, created_at, updated_at",
                params![task_id, worker_name, now],
                scan_node_row,
            )
            .optional()
            .map_err(Into::into)
        })
    }

    pub fn reset_running_intents(&self, task_id: i64) -> Result<usize> {
        let now = Self::now_ts();
        self.with_writer(|conn| {
            Ok(conn.execute(
                "UPDATE exploration_nodes SET state = 'open', owner = '', updated_at = ?2
                 WHERE task_id = ?1 AND kind = 'intent' AND state = 'running'",
                params![task_id, now],
            )?)
        })
    }

    pub fn set_all_goals_met(&self, task_id: i64, summary: &str) -> Result<usize> {
        let now = Self::now_ts();
        self.with_writer(|conn| {
            let tx = conn.transaction()?;
            let updated = tx.execute(
                "UPDATE exploration_nodes SET state = 'met', updated_at = ?2
                 WHERE task_id = ?1 AND kind = 'goal' AND state = 'open'",
                params![task_id, now],
            )?;
            tx.execute(
                "UPDATE tasks SET status = 'completed', updated_at = ?2 WHERE id = ?1",
                params![task_id, now],
            )?;
            if !summary.trim().is_empty() {
                tx.execute(
                    "INSERT INTO activity(task_id, worker, kind, summary, created_at)
                     VALUES (?1, 'planner', 'goal_met', ?2, ?3)",
                    params![task_id, summary.trim(), now],
                )?;
            }
            tx.commit()?;
            Ok(updated)
        })
    }

    pub fn count_open_goals(&self, task_id: i64) -> Result<usize> {
        self.with_reader(|conn| {
            let cnt: i64 = conn.query_row(
                "SELECT COUNT(*) FROM exploration_nodes WHERE task_id = ?1 AND kind = 'goal' AND state = 'open'",
                [task_id],
                |r| r.get(0),
            )?;
            Ok(cnt.max(0) as usize)
        })
    }

    pub fn list_intent_anchor_ids(&self, intent_id: i64) -> Result<Vec<i64>> {
        self.with_reader(|conn| {
            let mut stmt = conn.prepare_cached(
                "SELECT asset_id FROM exploration_anchors WHERE node_id = ?1 ORDER BY asset_id",
            )?;
            let rows = stmt.query_map([intent_id], |r| r.get(0))?;
            rows.collect::<std::result::Result<Vec<i64>, _>>()
                .map_err(Into::into)
        })
    }

    pub fn task_coverage(&self, task_id: i64) -> Result<TaskCoverage> {
        self.with_reader(|conn| {
            let scoped_total: i64 = conn.query_row(
                "SELECT COUNT(*) FROM task_assets WHERE task_id = ?1",
                [task_id],
                |r| r.get(0),
            )?;
            let tested_total: i64 = conn.query_row(
                "SELECT COUNT(DISTINCT ea.asset_id)
                 FROM exploration_nodes n
                 INNER JOIN exploration_anchors ea ON ea.node_id = n.id
                 WHERE n.task_id = ?1
                   AND n.kind IN ('intent','fact','finding')
                   AND EXISTS (
                       SELECT 1 FROM task_assets ta
                       WHERE ta.task_id = ?1 AND ta.asset_id = ea.asset_id
                   )",
                [task_id],
                |r| r.get(0),
            )?;
            let s = scoped_total.max(0) as u64;
            let t = tested_total.max(0) as u64;
            let pct = if s == 0 {
                0.0
            } else {
                (t as f64 / s as f64) * 100.0
            };
            Ok(TaskCoverage {
                scoped_total: s,
                tested_total: t,
                coverage_pct: (pct * 100.0).round() / 100.0,
            })
        })
    }

    pub fn list_untested_assets(&self, task_id: i64, limit: usize) -> Result<Vec<Asset>> {
        let lim = limit.clamp(1, 500) as i64;
        self.with_reader(|conn| {
            let mut stmt = conn.prepare_cached(
                "SELECT a.id, a.kind, a.company_id, a.company_src, a.parent_id, a.host,
                        a.ip_bytes, a.port, a.proto_or_method, a.path, a.status_code,
                        a.title, a.props_zstd, a.category, a.category_locked, a.triage_status,
                        a.tags_json, a.first_seen, a.last_seen,
                        a.verified_tier, a.live_findings_count, a.dead_findings_count, a.last_verified_at
                 FROM task_assets ta
                 INNER JOIN assets a ON a.id = ta.asset_id
                 WHERE ta.task_id = ?1
                   AND NOT EXISTS (
                       SELECT 1 FROM exploration_anchors ea
                       INNER JOIN exploration_nodes n ON n.id = ea.node_id
                       WHERE ea.asset_id = a.id AND n.task_id = ?1 AND n.kind IN ('intent','fact','finding')
                   )
                 ORDER BY a.id ASC LIMIT ?2",
            )?;
            let rows = stmt.query_map(params![task_id, lim], |r| {
                let _ = AssetFilter::default();
                let kind_i64: i64 = r.get(1)?;
                let kind = safeguard_core::asset::AssetKind::try_from(kind_i64)
                    .unwrap_or(safeguard_core::asset::AssetKind::Service);
                let src: i64 = r.get(3)?;
                let ip_bytes: Option<Vec<u8>> = r.get(6)?;
                let props_zstd: Option<Vec<u8>> = r.get(12)?;
                let props = props_zstd
                    .as_deref()
                    .and_then(|b| decompress_inline(b).ok())
                    .and_then(|raw| serde_json::from_slice(&raw).ok())
                    .unwrap_or_default();
                let host: String = r.get(5)?;
                let port = r.get::<_, i64>(7)?.clamp(0, 65535) as u16;
                let proto_or_method: String = r.get(8)?;
                let path: String = r.get(9)?;
                let title: String = r.get(11)?;
                let cat_s: String = r.get(13)?;
                let category = if cat_s.trim().is_empty() {
                    classify_asset(kind, &host, port, &proto_or_method, &path, &title, &props)
                } else {
                    AssetCategory::parse_str(&cat_s).unwrap_or_else(|_| {
                        classify_asset(kind, &host, port, &proto_or_method, &path, &title, &props)
                    })
                };
                let category_locked = r.get::<_, i64>(14)? != 0;
                let triage_status: String = r.get(15)?;
                let tags_json: String = r.get(16)?;
                let tags: Vec<String> = serde_json::from_str(&tags_json).unwrap_or_default();
                Ok(Asset {
                    id: r.get(0)?,
                    kind,
                    company_id: r.get(2)?,
                    company_source: if src == 1 {
                        "explicit".into()
                    } else {
                        "scope".into()
                    },
                    parent_id: r.get(4)?,
                    host,
                    ip: ip_bytes
                        .as_deref()
                        .and_then(safeguard_core::asset::format_ip_bytes),
                    port,
                    proto_or_method,
                    path,
                    status_code: r.get::<_, i64>(10)?.clamp(0, 65535) as u16,
                    title,
                    props,
                    category,
                    category_locked,
                    triage_status: if triage_status.trim().is_empty() {
                        "unprocessed".into()
                    } else {
                        triage_status
                    },
                    tags,
                    verified_tier: r.get(19).unwrap_or_default(),
                    live_findings_count: r.get(20).unwrap_or(0),
                    dead_findings_count: r.get(21).unwrap_or(0),
                    last_verified_at: r.get(22).unwrap_or(None),
                    first_seen: r.get(17)?,
                    last_seen: r.get(18)?,
                })
            })?;
            rows.collect::<std::result::Result<Vec<_>, _>>()
                .map_err(Into::into)
        })
    }

    pub fn list_untested_assets_prioritized(
        &self,
        task_id: i64,
        limit: usize,
    ) -> Result<Vec<(Asset, AttackSurfaceScore)>> {
        let mut items = self.list_untested_assets(task_id, 500)?;
        let mut scored: Vec<(Asset, AttackSurfaceScore)> = items
            .drain(..)
            .map(|a| {
                let sc = score_asset_priority(&a);
                (a, sc)
            })
            .collect();
        scored.sort_by(|a, b| b.1.score.cmp(&a.1.score).then_with(|| a.0.id.cmp(&b.0.id)));
        scored.truncate(limit.clamp(1, 500));
        Ok(scored)
    }

    pub fn list_node_anchor_assets(&self, node_id: i64) -> Result<Vec<Asset>> {
        let ids = self.list_intent_anchor_ids(node_id)?;
        self.get_assets_by_ids(&ids)
    }

    pub fn graph_overview(&self, task_id: i64) -> Result<GraphOverview> {
        let task = self
            .get_task(task_id)?
            .ok_or_else(|| StorageError::NotFound(format!("task {task_id} not found")))?;
        let coverage = self.task_coverage(task_id)?;
        let constraints = self.list_task_constraints(task_id)?;
        let planner_stats = self.planner_state_snapshot(task_id).ok();

        self.with_reader(|conn| {
            let mut stmt_nodes = conn.prepare_cached(
                "SELECT id, task_id, kind, state, priority, summary, payload_zstd, owner, cold_since_round, created_at, updated_at
                 FROM exploration_nodes WHERE task_id = ?1 AND state != 'deleted' ORDER BY id ASC",
            )?;
            let nodes: Vec<ExplorationNode> = stmt_nodes
                .query_map([task_id], scan_node_row)?
                .collect::<std::result::Result<Vec<_>, _>>()?;

            let edges = load_task_edges_conn(conn, task_id)?;
            let anchors = load_task_anchors_conn(conn, task_id)?;
            let worker_summaries = compute_worker_summaries_conn(conn, task_id)?;

            let mut goals = Vec::new();
            let mut intents = Vec::new();
            let mut facts = Vec::new();
            let mut findings = Vec::new();
            let mut hints = Vec::new();
            let mut digests = Vec::new();

            for n in nodes {
                match n.kind {
                    NodeKind::Goal => goals.push(n),
                    NodeKind::Intent => intents.push(n),
                    NodeKind::Fact => facts.push(n),
                    NodeKind::Finding => findings.push(n),
                    NodeKind::Hint => hints.push(n),
                    NodeKind::Digest => digests.push(n),
                    NodeKind::Begin => {}
                }
            }

            Ok(GraphOverview {
                round_no: task.round_no,
                task,
                coverage,
                constraints,
                goals,
                intents,
                facts,
                findings,
                hints,
                digests,
                edges,
                anchors,
                worker_summaries,
                planner_stats,
            })
        })
    }

    pub fn graph_overview_brief(
        &self,
        task_id: i64,
        intent_limit: usize,
    ) -> Result<GraphOverview> {
        let task = self
            .get_task(task_id)?
            .ok_or_else(|| StorageError::NotFound(format!("task {task_id} not found")))?;
        let coverage = self.task_coverage(task_id)?;
        let constraints = self.list_task_constraints(task_id)?;
        let planner_stats = self.planner_state_snapshot(task_id).ok();
        let ilim = intent_limit.clamp(10, 200) as i64;

        self.with_reader(|conn| {
            let mut stmt_goals = conn.prepare_cached(
                "SELECT id, task_id, kind, state, priority, summary, owner, cold_since_round, created_at, updated_at
                 FROM exploration_nodes
                 WHERE task_id = ?1 AND kind = 'goal' AND state != 'deleted'
                 ORDER BY id ASC",
            )?;
            let goals: Vec<ExplorationNode> = stmt_goals
                .query_map([task_id], scan_node_brief_row)?
                .collect::<std::result::Result<Vec<_>, _>>()?;

            let mut stmt_intents = conn.prepare_cached(
                "SELECT id, task_id, kind, state, priority, summary, owner, cold_since_round, created_at, updated_at
                 FROM exploration_nodes
                 WHERE task_id = ?1 AND kind = 'intent' AND state != 'deleted'
                 ORDER BY CASE state WHEN 'running' THEN 0 WHEN 'open' THEN 1 WHEN 'blocked' THEN 2 ELSE 3 END, id DESC
                 LIMIT ?2",
            )?;
            let intents: Vec<ExplorationNode> = stmt_intents
                .query_map(params![task_id, ilim], scan_node_brief_row)?
                .collect::<std::result::Result<Vec<_>, _>>()?;

            let mut stmt_facts = conn.prepare_cached(
                "SELECT id, task_id, kind, state, priority, summary, owner, cold_since_round, created_at, updated_at
                 FROM exploration_nodes
                 WHERE task_id = ?1 AND kind = 'fact' AND state != 'deleted'
                 ORDER BY id DESC
                 LIMIT 100",
            )?;
            let mut facts: Vec<ExplorationNode> = stmt_facts
                .query_map([task_id], scan_node_brief_row)?
                .collect::<std::result::Result<Vec<_>, _>>()?;
            facts.reverse();

            let mut stmt_findings = conn.prepare_cached(
                "SELECT id, task_id, kind, state, priority, summary, owner, cold_since_round, created_at, updated_at
                 FROM exploration_nodes
                 WHERE task_id = ?1 AND kind = 'finding' AND state != 'deleted'
                 ORDER BY id ASC",
            )?;
            let findings: Vec<ExplorationNode> = stmt_findings
                .query_map([task_id], scan_node_brief_row)?
                .collect::<std::result::Result<Vec<_>, _>>()?;

            let mut stmt_hints = conn.prepare_cached(
                "SELECT id, task_id, kind, state, priority, summary, owner, cold_since_round, created_at, updated_at
                 FROM exploration_nodes
                 WHERE task_id = ?1 AND kind = 'hint' AND state != 'deleted'
                 ORDER BY id ASC",
            )?;
            let hints: Vec<ExplorationNode> = stmt_hints
                .query_map([task_id], scan_node_brief_row)?
                .collect::<std::result::Result<Vec<_>, _>>()?;

            let mut stmt_digests = conn.prepare_cached(
                "SELECT id, task_id, kind, state, priority, summary, owner, cold_since_round, created_at, updated_at
                 FROM exploration_nodes
                 WHERE task_id = ?1 AND kind = 'digest' AND state != 'deleted'
                 ORDER BY id DESC
                 LIMIT 20",
            )?;
            let mut digests: Vec<ExplorationNode> = stmt_digests
                .query_map([task_id], scan_node_brief_row)?
                .collect::<std::result::Result<Vec<_>, _>>()?;
            digests.reverse();

            let edges = load_task_edges_conn(conn, task_id)?;
            let anchors = load_task_anchors_conn(conn, task_id)?;
            let worker_summaries = compute_worker_summaries_conn(conn, task_id)?;

            Ok(GraphOverview {
                round_no: task.round_no,
                task,
                coverage,
                constraints,
                goals,
                intents,
                facts,
                findings,
                hints,
                digests,
                edges,
                anchors,
                worker_summaries,
                planner_stats,
            })
        })
    }

    pub fn planner_state_snapshot(&self, task_id: i64) -> Result<PlannerStateSnapshot> {
        use std::hash::{Hash, Hasher};
        let task = self
            .get_task(task_id)?
            .ok_or_else(|| StorageError::NotFound(format!("task {task_id} not found")))?;
        let coverage = self.task_coverage(task_id)?;
        let constraints = self.list_task_constraints(task_id)?;

        self.with_reader(|conn| {
            let mut stmt = conn.prepare_cached(
                "SELECT kind, state, COUNT(*), COALESCE(MAX(id), 0), COALESCE(MAX(updated_at), 0)
                 FROM exploration_nodes
                 WHERE task_id = ?1 AND state != 'deleted'
                 GROUP BY kind, state
                 ORDER BY kind ASC, state ASC",
            )?;
            let mut snap = PlannerStateSnapshot {
                fingerprint: 0,
                open_intents: 0,
                running_intents: 0,
                done_intents: 0,
                facts_count: 0,
                findings_count: 0,
                goals_open: 0,
                hints_count: 0,
            };
            let mut h = std::collections::hash_map::DefaultHasher::new();
            task.status.as_str().hash(&mut h);
            coverage.scoped_total.hash(&mut h);
            coverage.tested_total.hash(&mut h);
            constraints.len().hash(&mut h);

            let mut rows = stmt.query([task_id])?;
            while let Some(r) = rows.next()? {
                let kind: String = r.get(0)?;
                let state: String = r.get(1)?;
                let cnt = r.get::<_, i64>(2)?.max(0) as usize;
                let max_id: i64 = r.get(3)?;
                let max_upd: i64 = r.get(4)?;
                kind.hash(&mut h);
                state.hash(&mut h);
                cnt.hash(&mut h);
                max_id.hash(&mut h);
                max_upd.hash(&mut h);
                match (kind.as_str(), state.as_str()) {
                    ("intent", "open") => snap.open_intents += cnt,
                    ("intent", "running") => snap.running_intents += cnt,
                    ("intent", "done" | "exhausted" | "blocked") => snap.done_intents += cnt,
                    ("fact", _) => snap.facts_count += cnt,
                    ("finding", _) => snap.findings_count += cnt,
                    ("goal", "open") => snap.goals_open += cnt,
                    ("hint", "active") => snap.hints_count += cnt,
                    _ => {}
                }
            }
            let (tbl_findings, max_f_upd): (i64, i64) = conn.query_row(
                "SELECT COUNT(*), COALESCE(MAX(updated_at), 0) FROM findings WHERE task_id = ?1",
                [task_id],
                |r| Ok((r.get(0)?, r.get(1)?)),
            )?;
            tbl_findings.hash(&mut h);
            max_f_upd.hash(&mut h);
            snap.findings_count = snap.findings_count.max(tbl_findings.max(0) as usize);
            snap.fingerprint = h.finish();
            Ok(snap)
        })
    }

    pub fn compact_graph_digest(&self, task_id: i64) -> Result<serde_json::Value> {
        let task = self
            .get_task(task_id)?
            .ok_or_else(|| StorageError::NotFound(format!("task {task_id} not found")))?;
        let coverage = self.task_coverage(task_id)?;

        self.with_reader(|conn| {
            let mut stmt = conn.prepare_cached(
                "SELECT id, kind, state, priority, summary, owner
                 FROM exploration_nodes
                 WHERE task_id = ?1 AND state != 'deleted'
                 ORDER BY id DESC",
            )?;
            let mut max_node_id = 0i64;
            let mut goals = Vec::new();
            let mut open_intents = Vec::new();
            let mut running_intents = Vec::new();
            let mut recent_done = Vec::new();
            let mut done_total = 0usize;
            let mut recent_facts = Vec::new();
            let mut facts_total = 0usize;
            let mut active_hints = Vec::new();
            let mut digests = Vec::new();

            let mut rows = stmt.query([task_id])?;
            while let Some(r) = rows.next()? {
                let id: i64 = r.get(0)?;
                if id > max_node_id {
                    max_node_id = id;
                }
                let kind: String = r.get(1)?;
                let state: String = r.get(2)?;
                let priority: i32 = r.get(3)?;
                let summary: String = r.get(4)?;
                let owner: String = r.get(5)?;
                match kind.as_str() {
                    "goal" => goals.push(serde_json::json!({
                        "id": id,
                        "state": state,
                        "summary": truncate_utf8(&summary, 320)
                    })),
                    "intent" => match state.as_str() {
                        "open" if open_intents.len() < 20 => open_intents.push(serde_json::json!({
                            "id": id,
                            "priority": priority,
                            "summary": truncate_utf8(&summary, 360)
                        })),
                        "running" if running_intents.len() < 20 => {
                            running_intents.push(serde_json::json!({
                                "id": id,
                                "owner": owner,
                                "summary": truncate_utf8(&summary, 360)
                            }))
                        }
                        "done" | "exhausted" | "blocked" => {
                            done_total += 1;
                            if recent_done.len() < 10 {
                                recent_done.push(serde_json::json!({
                                    "id": id,
                                    "state": state,
                                    "summary": truncate_utf8(&summary, 260)
                                }));
                            }
                        }
                        _ => {}
                    },
                    "fact" => {
                        facts_total += 1;
                        if recent_facts.len() < 12 {
                            recent_facts.push(serde_json::json!({
                                "id": id,
                                "summary": truncate_utf8(&summary, 260)
                            }));
                        }
                    }
                    "hint" if state == "active" && active_hints.len() < 8 => {
                        active_hints.push(truncate_utf8(&summary, 260).to_string());
                    }
                    "digest" if digests.len() < 4 => {
                        digests.push(truncate_utf8(&summary, 360).to_string());
                    }
                    _ => {}
                }
            }
            goals.reverse();
            open_intents.reverse();
            running_intents.reverse();
            recent_done.reverse();
            recent_facts.reverse();
            active_hints.reverse();
            digests.reverse();

            let (findings_total, max_finding_id): (i64, i64) = conn.query_row(
                "SELECT COUNT(*), COALESCE(MAX(id), 0) FROM findings WHERE task_id = ?1",
                [task_id],
                |r| Ok((r.get(0)?, r.get(1)?)),
            )?;
            let mut f_stmt = conn.prepare_cached(
                "SELECT id, LOWER(severity), title FROM findings WHERE task_id = ?1 ORDER BY id DESC LIMIT 12",
            )?;
            let mut recent_findings: Vec<serde_json::Value> = f_stmt
                .query_map([task_id], |r| {
                    let title: String = r.get(2)?;
                    Ok(serde_json::json!({
                        "id": r.get::<_, i64>(0)?,
                        "severity": r.get::<_, String>(1)?,
                        "title": truncate_utf8(&title, 200),
                    }))
                })?
                .collect::<std::result::Result<Vec<_>, _>>()?;
            recent_findings.reverse();

            Ok(serde_json::json!({
                "task_id": task.id,
                "round_no": task.round_no,
                "goal": task.goal,
                "coverage": coverage,
                "max_node_id": max_node_id,
                "max_finding_id": max_finding_id,
                "goals": goals,
                "open_intents": open_intents,
                "running_intents": running_intents,
                "done_total": done_total,
                "recent_done": recent_done,
                "facts_total": facts_total,
                "recent_facts": recent_facts,
                "findings_total": findings_total,
                "recent_findings": recent_findings,
                "active_hints": active_hints,
                "digests": digests,
            }))
        })
    }

    pub fn task_intent_states(&self, task_id: i64) -> Result<HashMap<i64, String>> {
        self.with_reader(|conn| {
            let mut stmt = conn.prepare_cached(
                "SELECT id, state FROM exploration_nodes
                 WHERE task_id = ?1 AND kind = 'intent' AND state != 'deleted'",
            )?;
            let mut map = HashMap::new();
            let mut rows = stmt.query([task_id])?;
            while let Some(r) = rows.next()? {
                map.insert(r.get(0)?, r.get(1)?);
            }
            Ok(map)
        })
    }

    pub fn planner_delta_digest(
        &self,
        task_id: i64,
        since_node_id: i64,
        since_finding_id: i64,
        prev_intent_states: &HashMap<i64, String>,
    ) -> Result<PlannerDelta> {
        let task = self
            .get_task(task_id)?
            .ok_or_else(|| StorageError::NotFound(format!("task {task_id} not found")))?;
        let coverage = self.task_coverage(task_id)?;

        self.with_reader(|conn| {
            let mut stmt = conn.prepare_cached(
                "SELECT id, kind, state, summary, owner
                 FROM exploration_nodes
                 WHERE task_id = ?1 AND state != 'deleted'
                 ORDER BY id ASC",
            )?;
            let mut max_node_id = since_node_id;
            let mut intent_states = HashMap::new();
            let mut open_intent_ids = Vec::new();
            let mut running_intents = Vec::new();
            let mut changed_intents: Vec<serde_json::Value> = Vec::new();
            let mut new_facts: Vec<serde_json::Value> = Vec::new();
            let mut new_goals = Vec::new();
            let mut new_hints = Vec::new();

            let mut rows = stmt.query([task_id])?;
            while let Some(r) = rows.next()? {
                let id: i64 = r.get(0)?;
                if id > max_node_id {
                    max_node_id = id;
                }
                let kind: String = r.get(1)?;
                let state: String = r.get(2)?;
                let summary: String = r.get(3)?;
                let owner: String = r.get(4)?;

                match kind.as_str() {
                    "intent" => {
                        intent_states.insert(id, state.clone());
                        if state == "open" {
                            open_intent_ids.push(id);
                        } else if state == "running" {
                            running_intents.push(serde_json::json!({
                                "id": id,
                                "owner": owner
                            }));
                        }
                        let transitioned = prev_intent_states
                            .get(&id)
                            .is_some_and(|old| old != &state)
                            || (id > since_node_id
                                && matches!(state.as_str(), "done" | "exhausted" | "blocked"));
                        if transitioned {
                            changed_intents.push(serde_json::json!({
                                "id": id,
                                "state": state,
                                "summary": truncate_utf8(&summary, 200)
                            }));
                        }
                    }
                    "fact" if id > since_node_id => {
                        new_facts.push(serde_json::json!({
                            "id": id,
                            "summary": truncate_utf8(&summary, 260)
                        }));
                    }
                    "goal" if id > since_node_id => {
                        new_goals.push(serde_json::json!({
                            "id": id,
                            "state": state,
                            "summary": truncate_utf8(&summary, 320)
                        }));
                    }
                    "hint" if id > since_node_id && state == "active" => {
                        new_hints.push(truncate_utf8(&summary, 260).to_string());
                    }
                    _ => {}
                }
            }

            if changed_intents.len() > 24 {
                let start = changed_intents.len() - 24;
                changed_intents.drain(..start);
            }
            if new_facts.len() > 16 {
                let start = new_facts.len() - 16;
                new_facts.drain(..start);
            }

            let mut f_stmt = conn.prepare_cached(
                "SELECT id, LOWER(severity), title
                 FROM findings
                 WHERE task_id = ?1 AND id > ?2
                 ORDER BY id ASC",
            )?;
            let mut max_finding_id = since_finding_id;
            let mut new_findings: Vec<serde_json::Value> = f_stmt
                .query_map(params![task_id, since_finding_id], |r| {
                    let id: i64 = r.get(0)?;
                    let sev: String = r.get(1)?;
                    let title: String = r.get(2)?;
                    Ok((id, sev, title))
                })?
                .filter_map(|res| res.ok())
                .map(|(id, sev, title)| {
                    if id > max_finding_id {
                        max_finding_id = id;
                    }
                    serde_json::json!({
                        "id": id,
                        "severity": sev,
                        "title": truncate_utf8(&title, 200)
                    })
                })
                .collect();
            if new_findings.len() > 16 {
                let start = new_findings.len() - 16;
                new_findings.drain(..start);
            }

            let payload = serde_json::json!({
                "round_no": task.round_no,
                "coverage": coverage,
                "max_node_id": max_node_id,
                "max_finding_id": max_finding_id,
                "open_intent_ids": open_intent_ids,
                "running_intents": running_intents,
                "changed_intents": changed_intents,
                "new_goals": new_goals,
                "new_hints": new_hints,
                "new_facts": new_facts,
                "new_findings": new_findings,
            });

            Ok(PlannerDelta {
                payload,
                max_node_id,
                max_finding_id,
                intent_states,
            })
        })
    }

    pub fn record_activity(&self, ev: &NewActivity) -> Result<ActivityEvent> {
        let now = Self::now_ts();
        let detail_bytes = ev.detail.as_bytes();
        let meta_val = if ev.meta.is_null() {
            serde_json::json!({})
        } else {
            ev.meta.clone()
        };
        let meta_str = serde_json::to_string(&meta_val).unwrap_or_else(|_| "{}".to_string());
        self.with_writer(|conn| {
            let tx = conn.transaction()?;
            let (inline, blob_hash): (Option<&str>, Option<Vec<u8>>) =
                if detail_bytes.len() <= ACTIVITY_INLINE_MAX {
                    (Some(&ev.detail), None)
                } else {
                    let stored = self.blobs.put_tx(&tx, detail_bytes, now)?;
                    (None, Some(stored.hash.to_vec()))
                };

            tx.execute(
                "INSERT INTO activity(
                    task_id, node_id, worker, kind, tool, is_error, summary,
                    detail_inline, detail_blob, input_tokens, output_tokens, cache_read_tokens,
                    span_id, parent_span_id, agent_key, duration_ms, meta_json, created_at
                 ) VALUES (?1, ?2, ?3, ?4, ?5, ?6, ?7, ?8, ?9, ?10, ?11, ?12, ?13, ?14, ?15, ?16, ?17, ?18)",
                params![
                    ev.task_id,
                    ev.node_id,
                    ev.worker,
                    ev.kind,
                    ev.tool,
                    if ev.is_error { 1 } else { 0 },
                    ev.summary,
                    inline,
                    blob_hash.as_deref(),
                    ev.input_tokens,
                    ev.output_tokens,
                    ev.cache_read_tokens,
                    ev.span_id,
                    ev.parent_span_id,
                    ev.agent_key,
                    ev.duration_ms as i64,
                    meta_str,
                    now
                ],
            )?;
            let id = tx.last_insert_rowid();
            tx.execute(
                "UPDATE tasks SET last_active_at = MAX(last_active_at, ?2) WHERE id = ?1",
                params![ev.task_id, now],
            )?;
            tx.commit()?;

            Ok(ActivityEvent {
                id,
                task_id: ev.task_id,
                node_id: ev.node_id,
                worker: ev.worker.clone(),
                kind: ev.kind.clone(),
                tool: ev.tool.clone(),
                is_error: ev.is_error,
                summary: ev.summary.clone(),
                detail: ev.detail.clone(),
                input_tokens: ev.input_tokens,
                output_tokens: ev.output_tokens,
                cache_read_tokens: ev.cache_read_tokens,
                span_id: ev.span_id.clone(),
                parent_span_id: ev.parent_span_id.clone(),
                agent_key: ev.agent_key.clone(),
                duration_ms: ev.duration_ms,
                meta: meta_val,
                created_at: now,
            })
        })
    }

    pub fn list_activity(&self, task_id: i64, limit: usize) -> Result<Vec<ActivityEvent>> {
        let lim = limit.clamp(1, 500) as i64;
        self.with_reader(|conn| {
            let mut stmt = conn.prepare_cached(
                "SELECT id, task_id, node_id, worker, kind, tool, is_error, summary,
                        detail_inline, detail_blob, input_tokens, output_tokens, cache_read_tokens, created_at,
                        span_id, parent_span_id, agent_key, duration_ms, meta_json
                 FROM activity WHERE task_id = ?1 ORDER BY id DESC LIMIT ?2",
            )?;
            let rows = stmt.query_map(params![task_id, lim], |r| self.scan_activity_row(r))?;
            rows.collect::<std::result::Result<Vec<_>, _>>()
                .map_err(Into::into)
        })
    }

    pub fn list_activity_brief(
        &self,
        task_id: i64,
        after_id: Option<i64>,
        limit: usize,
    ) -> Result<Vec<ActivityEvent>> {
        self.list_activity_brief_window(task_id, after_id, None, limit)
    }

    pub fn list_activity_brief_window(
        &self,
        task_id: i64,
        after_id: Option<i64>,
        before_id: Option<i64>,
        limit: usize,
    ) -> Result<Vec<ActivityEvent>> {
        let lim = limit.clamp(1, 300) as i64;
        self.with_reader(|conn| {
            let rows = if let Some(aid) = after_id {
                let mut stmt = conn.prepare_cached(
                    "SELECT id, task_id, node_id, worker, kind, tool, is_error, summary,
                            substr(COALESCE(detail_inline, ''), 1, 320),
                            CASE WHEN detail_blob IS NOT NULL THEN 1 ELSE 0 END,
                            input_tokens, output_tokens, cache_read_tokens, created_at,
                            span_id, parent_span_id, agent_key, duration_ms, meta_json
                     FROM activity
                     WHERE task_id = ?1 AND id > ?2
                     ORDER BY id DESC LIMIT ?3",
                )?;
                stmt.query_map(params![task_id, aid, lim], scan_activity_brief_row)?
                    .collect::<std::result::Result<Vec<_>, _>>()?
            } else if let Some(bid) = before_id {
                let mut stmt = conn.prepare_cached(
                    "SELECT id, task_id, node_id, worker, kind, tool, is_error, summary,
                            substr(COALESCE(detail_inline, ''), 1, 320),
                            CASE WHEN detail_blob IS NOT NULL THEN 1 ELSE 0 END,
                            input_tokens, output_tokens, cache_read_tokens, created_at,
                            span_id, parent_span_id, agent_key, duration_ms, meta_json
                     FROM activity
                     WHERE task_id = ?1 AND id < ?2
                     ORDER BY id DESC LIMIT ?3",
                )?;
                stmt.query_map(params![task_id, bid, lim], scan_activity_brief_row)?
                    .collect::<std::result::Result<Vec<_>, _>>()?
            } else {
                let mut stmt = conn.prepare_cached(
                    "SELECT id, task_id, node_id, worker, kind, tool, is_error, summary,
                            substr(COALESCE(detail_inline, ''), 1, 320),
                            CASE WHEN detail_blob IS NOT NULL THEN 1 ELSE 0 END,
                            input_tokens, output_tokens, cache_read_tokens, created_at,
                            span_id, parent_span_id, agent_key, duration_ms, meta_json
                     FROM activity
                     WHERE task_id = ?1
                     ORDER BY id DESC LIMIT ?2",
                )?;
                stmt.query_map(params![task_id, lim], scan_activity_brief_row)?
                    .collect::<std::result::Result<Vec<_>, _>>()?
            };
            Ok(rows)
        })
    }

    pub fn get_activity_one(&self, task_id: i64, act_id: i64) -> Result<Option<ActivityEvent>> {
        self.with_reader(|conn| {
            let mut stmt = conn.prepare_cached(
                "SELECT id, task_id, node_id, worker, kind, tool, is_error, summary,
                        detail_inline, detail_blob, input_tokens, output_tokens, cache_read_tokens, created_at,
                        span_id, parent_span_id, agent_key, duration_ms, meta_json
                 FROM activity WHERE id = ?1 AND task_id = ?2",
            )?;
            stmt.query_row(params![act_id, task_id], |r| self.scan_activity_row(r))
                .optional()
                .map_err(Into::into)
        })
    }

    pub fn search_worker_traces(
        &self,
        task_id: i64,
        exclude_node_id: Option<i64>,
        query: &str,
        limit: usize,
    ) -> Result<Vec<ActivityEvent>> {
        let pat = format!("%{}%", query.trim());
        let lim = limit.clamp(1, 100) as i64;
        let excl = exclude_node_id.unwrap_or(-1);
        self.with_reader(|conn| {
            let mut stmt = conn.prepare_cached(
                "SELECT id, task_id, node_id, worker, kind, tool, is_error, summary,
                        detail_inline, detail_blob, input_tokens, output_tokens, cache_read_tokens, created_at,
                        span_id, parent_span_id, agent_key, duration_ms, meta_json
                 FROM activity
                 WHERE task_id = ?1
                   AND COALESCE(node_id, -2) != ?2
                   AND (summary LIKE ?3 OR COALESCE(detail_inline, '') LIKE ?3)
                 ORDER BY id DESC LIMIT ?4",
            )?;
            let rows = stmt.query_map(params![task_id, excl, pat, lim], |r| {
                self.scan_activity_row(r)
            })?;
            rows.collect::<std::result::Result<Vec<_>, _>>()
                .map_err(Into::into)
        })
    }

    pub fn list_activity_by_node_brief(
        &self,
        task_id: i64,
        node_id: i64,
        limit: usize,
    ) -> Result<Vec<ActivityEvent>> {
        let lim = limit.clamp(1, 300) as i64;
        self.with_reader(|conn| {
            let mut stmt = conn.prepare_cached(
                "SELECT id, task_id, node_id, worker, kind, tool, is_error, summary,
                        substr(COALESCE(detail_inline, ''), 1, 320),
                        CASE WHEN detail_blob IS NOT NULL THEN 1 ELSE 0 END,
                        input_tokens, output_tokens, cache_read_tokens, created_at,
                        span_id, parent_span_id, agent_key, duration_ms, meta_json
                 FROM activity
                 WHERE task_id = ?1 AND node_id = ?2
                 ORDER BY id DESC LIMIT ?3",
            )?;
            let rows = stmt.query_map(params![task_id, node_id, lim], scan_activity_brief_row)?;
            rows.collect::<std::result::Result<Vec<_>, _>>()
                .map_err(Into::into)
        })
    }

    pub fn list_activity_by_worker_brief(
        &self,
        task_id: i64,
        worker: &str,
        limit: usize,
    ) -> Result<Vec<ActivityEvent>> {
        let lim = limit.clamp(1, 300) as i64;
        let slot = worker.split('@').next().unwrap_or(worker);
        let slot_pat = format!("{slot}@%");
        self.with_reader(|conn| {
            let mut stmt = conn.prepare_cached(
                "SELECT id, task_id, node_id, worker, kind, tool, is_error, summary,
                        substr(COALESCE(detail_inline, ''), 1, 320),
                        CASE WHEN detail_blob IS NOT NULL THEN 1 ELSE 0 END,
                        input_tokens, output_tokens, cache_read_tokens, created_at,
                        span_id, parent_span_id, agent_key, duration_ms, meta_json
                 FROM activity
                 WHERE task_id = ?1 AND (worker = ?2 OR worker = ?3 OR worker LIKE ?4)
                 ORDER BY id DESC LIMIT ?5",
            )?;
            let rows = stmt.query_map(
                params![task_id, worker, slot, slot_pat, lim],
                scan_activity_brief_row,
            )?;
            rows.collect::<std::result::Result<Vec<_>, _>>()
                .map_err(Into::into)
        })
    }

    pub fn get_worker_trace(&self, task_id: i64, node_id: i64) -> Result<Vec<ActivityEvent>> {
        self.with_reader(|conn| {
            let mut stmt = conn.prepare_cached(
                "SELECT id, task_id, node_id, worker, kind, tool, is_error, summary,
                        detail_inline, detail_blob, input_tokens, output_tokens, cache_read_tokens, created_at,
                        span_id, parent_span_id, agent_key, duration_ms, meta_json
                 FROM activity WHERE task_id = ?1 AND node_id = ?2 ORDER BY id ASC LIMIT 200",
            )?;
            let rows = stmt.query_map(params![task_id, node_id], |r| self.scan_activity_row(r))?;
            rows.collect::<std::result::Result<Vec<_>, _>>()
                .map_err(Into::into)
        })
    }

    pub fn token_totals(&self) -> Result<TokenTotals> {
        self.with_reader(|conn| {
            conn.query_row(
                "SELECT COALESCE(SUM(input_tokens),0), COALESCE(SUM(output_tokens),0), COALESCE(SUM(cache_read_tokens),0) FROM activity",
                [],
                |r| {
                    Ok(TokenTotals {
                        input_tokens: r.get(0)?,
                        output_tokens: r.get(1)?,
                        cache_read_tokens: r.get(2)?,
                    })
                },
            )
            .map_err(Into::into)
        })
    }

    /// Create a finding with BLAKE3 deduplication within the same task/asset/type/title.
    /// Atomically enqueues a `notification_events` row when newly created.
    pub fn create_finding(&self, f: &NewFinding) -> Result<Finding> {
        let now = Self::now_ts();
        let dhash = finding_dedup_hash(f.task_id, f.asset_id, &f.vuln_type, &f.title);
        let evidence_zstd = if f.evidence.is_null() {
            None
        } else {
            Some(compress_inline(&serde_json::to_vec(&f.evidence)?)?)
        };

        self.with_writer(|conn| {
            let tx = conn.transaction()?;

            if let Some(tid) = f.task_id {
                let existing_id: Option<i64> = tx
                    .query_row(
                        "SELECT id FROM findings WHERE task_id = ?1 AND dedup_hash = ?2 ORDER BY id LIMIT 1",
                        params![tid, &dhash[..]],
                        |r| r.get(0),
                    )
                    .optional()?;
                if let Some(eid) = existing_id {
                    tx.execute(
                        "UPDATE findings SET
                           summary = CASE WHEN length(?2) > length(summary) THEN ?2 ELSE summary END,
                           evidence_zstd = COALESCE(?3, evidence_zstd),
                           updated_at = ?4
                         WHERE id = ?1",
                        params![eid, f.summary.trim(), evidence_zstd.as_deref(), now],
                    )?;
                    let finding = tx.query_row(
                        &format!("SELECT {FINDING_SELECT_COLS} FROM findings WHERE id = ?1"),
                        [eid],
                        scan_finding_row,
                    )?;
                    tx.commit()?;
                    return Ok(finding);
                }
            }

            tx.execute(
                "INSERT INTO findings(task_id, node_id, asset_id, title, severity, vuln_type, status, summary, evidence_zstd, report_md, dedup_hash, created_at, updated_at)
                 VALUES (?1, ?2, ?3, ?4, ?5, ?6, 'open', ?7, ?8, '', ?9, ?10, ?10)",
                params![
                    f.task_id,
                    f.node_id,
                    f.asset_id,
                    f.title.trim(),
                    f.severity.as_str(),
                    f.vuln_type.trim(),
                    f.summary.trim(),
                    evidence_zstd.as_deref(),
                    &dhash[..],
                    now
                ],
            )?;
            let id = tx.last_insert_rowid();
            let finding = tx.query_row(
                &format!("SELECT {FINDING_SELECT_COLS} FROM findings WHERE id = ?1"),
                [id],
                scan_finding_row,
            )?;

            let payload_json = serde_json::to_string(&serde_json::json!({
                "event": "finding_created",
                "finding_id": finding.id,
                "task_id": finding.task_id,
                "title": finding.title,
                "severity": finding.severity.as_str(),
                "vuln_type": finding.vuln_type,
                "status": finding.status,
                "summary": finding.summary,
            }))?;
            tx.execute(
                "INSERT INTO notification_events(finding_id, event_type, payload_json, created_at)
                 VALUES (?1, 'finding_created', ?2, ?3)",
                params![finding.id, payload_json, now],
            )?;
            tx.commit()?;
            Ok(finding)
        })
    }

    pub fn update_finding_report(&self, finding_id: i64, report_md: &str) -> Result<bool> {
        let now = Self::now_ts();
        self.with_writer(|conn| {
            Ok(conn.execute(
                "UPDATE findings SET report_md = ?2, updated_at = ?3 WHERE id = ?1",
                params![finding_id, report_md, now],
            )? > 0)
        })
    }

    pub fn get_finding(&self, id: i64) -> Result<Option<Finding>> {
        self.with_reader(|conn| {
            let sql = format!("SELECT {FINDING_SELECT_COLS} FROM findings WHERE id = ?1");
            conn.query_row(&sql, [id], scan_finding_row)
                .optional()
                .map_err(Into::into)
        })
    }

    pub fn list_findings_by_traffic_id(&self, traffic_id: i64) -> Result<Vec<Finding>> {
        self.with_reader(|conn| {
            let sql = format!(
                "SELECT {FINDING_SELECT_COLS} FROM findings
                 WHERE proof_traffic_id = ?1
                    OR id IN (SELECT finding_id FROM finding_traffic_links WHERE traffic_id = ?1)
                 ORDER BY id DESC LIMIT 20"
            );
            let mut stmt = conn.prepare_cached(&sql)?;
            let rows = stmt.query_map([traffic_id], scan_finding_row)?;
            rows.collect::<std::result::Result<Vec<_>, _>>()
                .map_err(Into::into)
        })
    }

    pub fn search_findings(
        &self,
        task_id: Option<i64>,
        severity: Option<&str>,
        query: Option<&str>,
        proof_traffic_id: Option<i64>,
        limit: usize,
    ) -> Result<Vec<Finding>> {
        let lim = limit.clamp(1, 200);
        let sev_norm = severity
            .map(|s| s.trim().to_ascii_lowercase())
            .filter(|s| !s.is_empty());
        let query_norm = query
            .map(str::trim)
            .filter(|s| !s.is_empty())
            .map(|s| s.to_ascii_lowercase());

        if query_norm.is_none() && proof_traffic_id.is_none() && sev_norm.is_none() {
            return self.list_findings(task_id, lim.max(500));
        }

        self.with_reader(|conn| {
            let mut base_clauses: Vec<String> = Vec::new();
            let mut base_binds: Vec<rusqlite::types::Value> = Vec::new();

            if let Some(tid) = task_id {
                base_binds.push(rusqlite::types::Value::Integer(tid));
                base_clauses.push(format!("task_id = ?{}", base_binds.len()));
            }
            if let Some(ref sf) = sev_norm {
                base_binds.push(rusqlite::types::Value::Text(sf.clone()));
                base_clauses.push(format!("LOWER(severity) = ?{}", base_binds.len()));
            }
            if let Some(pt) = proof_traffic_id {
                base_binds.push(rusqlite::types::Value::Integer(pt));
                let idx = base_binds.len();
                base_clauses.push(format!(
                    "(proof_traffic_id = ?{idx} OR id IN (SELECT finding_id FROM finding_traffic_links WHERE traffic_id = ?{idx}))"
                ));
            }

            if let Some(ref needle) = query_norm {
                let like_pat = format!(
                    "%{}%",
                    needle
                        .replace('\\', "\\\\")
                        .replace('%', "\\%")
                        .replace('_', "\\_")
                );
                let mut p1_clauses = base_clauses.clone();
                let mut p1_binds = base_binds.clone();
                p1_binds.push(rusqlite::types::Value::Text(like_pat));
                let pat_idx = p1_binds.len();
                p1_clauses.push(format!(
                    "(LOWER(title) LIKE ?{pat_idx} ESCAPE '\\' \
                     OR LOWER(summary) LIKE ?{pat_idx} ESCAPE '\\' \
                     OR LOWER(report_md) LIKE ?{pat_idx} ESCAPE '\\' \
                     OR LOWER(domain) LIKE ?{pat_idx} ESCAPE '\\' \
                     OR LOWER(vuln_type) LIKE ?{pat_idx} ESCAPE '\\' \
                     OR LOWER(valuation_json) LIKE ?{pat_idx} ESCAPE '\\' \
                     OR LOWER(lineage_json) LIKE ?{pat_idx} ESCAPE '\\')"
                ));
                p1_binds.push(rusqlite::types::Value::Integer(lim as i64));
                let lim_idx = p1_binds.len();
                let where_sql = if p1_clauses.is_empty() {
                    String::new()
                } else {
                    format!("WHERE {}", p1_clauses.join(" AND "))
                };
                let sql = format!(
                    "SELECT {FINDING_SELECT_COLS} FROM findings {where_sql} ORDER BY id DESC LIMIT ?{lim_idx}"
                );
                let mut stmt = conn.prepare(&sql)?;
                let mut out: Vec<Finding> = stmt
                    .query_map(rusqlite::params_from_iter(p1_binds.iter()), scan_finding_row)?
                    .collect::<std::result::Result<Vec<_>, _>>()?;

                if out.len() < lim {
                    let seen_ids: std::collections::HashSet<i64> =
                        out.iter().map(|f| f.id).collect();
                    let mut p2_binds = base_binds;
                    p2_binds.push(rusqlite::types::Value::Integer(1500));
                    let p2_lim_idx = p2_binds.len();
                    let p2_where = if base_clauses.is_empty() {
                        String::new()
                    } else {
                        format!("WHERE {}", base_clauses.join(" AND "))
                    };
                    let p2_sql = format!(
                        "SELECT {FINDING_SELECT_COLS} FROM findings {p2_where} ORDER BY id DESC LIMIT ?{p2_lim_idx}"
                    );
                    let mut p2_stmt = conn.prepare(&p2_sql)?;
                    let mut rows = p2_stmt.query(rusqlite::params_from_iter(p2_binds.iter()))?;
                    while let Some(row) = rows.next()? {
                        let f = scan_finding_row(row)?;
                        if seen_ids.contains(&f.id) {
                            continue;
                        }
                        if f.evidence
                            .to_string()
                            .to_ascii_lowercase()
                            .contains(needle)
                        {
                            out.push(f);
                            if out.len() >= lim {
                                break;
                            }
                        }
                    }
                }
                Ok(out)
            } else {
                let mut binds = base_binds;
                let row_cap = if proof_traffic_id.is_some() {
                    lim
                } else {
                    lim.max(500)
                };
                binds.push(rusqlite::types::Value::Integer(row_cap as i64));
                let lim_idx = binds.len();
                let where_sql = if base_clauses.is_empty() {
                    String::new()
                } else {
                    format!("WHERE {}", base_clauses.join(" AND "))
                };
                let sql = format!(
                    "SELECT {FINDING_SELECT_COLS} FROM findings {where_sql} ORDER BY id DESC LIMIT ?{lim_idx}"
                );
                let mut stmt = conn.prepare(&sql)?;
                let rows = stmt.query_map(rusqlite::params_from_iter(binds.iter()), scan_finding_row)?;
                rows.collect::<std::result::Result<Vec<_>, _>>()
                    .map_err(Into::into)
            }
        })
    }

    pub fn list_findings(&self, task_id: Option<i64>, limit: usize) -> Result<Vec<Finding>> {
        let lim = limit.clamp(1, 500) as i64;
        self.with_reader(|conn| {
            let sql_tid = format!(
                "SELECT {FINDING_SELECT_COLS} FROM findings WHERE task_id = ?1 ORDER BY id DESC LIMIT ?2"
            );
            let sql_all = format!(
                "SELECT {FINDING_SELECT_COLS} FROM findings ORDER BY id DESC LIMIT ?1"
            );
            let mut stmt = if task_id.is_some() {
                conn.prepare_cached(&sql_tid)?
            } else {
                conn.prepare_cached(&sql_all)?
            };
            let rows = if let Some(tid) = task_id {
                stmt.query_map(params![tid, lim], scan_finding_row)?
            } else {
                stmt.query_map(params![lim], scan_finding_row)?
            };
            rows.collect::<std::result::Result<Vec<_>, _>>()
                .map_err(Into::into)
        })
    }

    pub fn list_findings_brief(&self, task_id: Option<i64>, limit: usize) -> Result<Vec<Finding>> {
        let lim = limit.clamp(1, 5000) as i64;
        self.with_reader(|conn| {
            let mut stmt = if task_id.is_some() {
                conn.prepare_cached(&format!(
                    "SELECT {FINDING_BRIEF_COLS}
                     FROM findings WHERE task_id = ?1
                     ORDER BY
                       CASE liveness WHEN 'live' THEN 0 WHEN 'unverified' THEN 1 WHEN 'unreachable' THEN 2 WHEN 'exhausted' THEN 3 WHEN 'revoked' THEN 4 ELSE 5 END ASC,
                       CASE value_tier WHEN 'P0' THEN 0 WHEN 'P1' THEN 1 WHEN 'P2' THEN 2 ELSE 3 END ASC,
                       CASE LOWER(severity) WHEN 'critical' THEN 0 WHEN 'high' THEN 1 WHEN 'medium' THEN 2 WHEN 'low' THEN 3 ELSE 4 END ASC,
                       created_at DESC, id DESC
                     LIMIT ?2"
                ))?
            } else {
                conn.prepare_cached(&format!(
                    "SELECT {FINDING_BRIEF_COLS}
                     FROM findings
                     ORDER BY
                       CASE liveness WHEN 'live' THEN 0 WHEN 'unverified' THEN 1 WHEN 'unreachable' THEN 2 WHEN 'exhausted' THEN 3 WHEN 'revoked' THEN 4 ELSE 5 END ASC,
                       CASE value_tier WHEN 'P0' THEN 0 WHEN 'P1' THEN 1 WHEN 'P2' THEN 2 ELSE 3 END ASC,
                       CASE LOWER(severity) WHEN 'critical' THEN 0 WHEN 'high' THEN 1 WHEN 'medium' THEN 2 WHEN 'low' THEN 3 ELSE 4 END ASC,
                       created_at DESC, id DESC
                     LIMIT ?1"
                ))?
            };
            let rows = if let Some(tid) = task_id {
                stmt.query_map(params![tid, lim], scan_finding_brief_row)?
            } else {
                stmt.query_map(params![lim], scan_finding_brief_row)?
            };
            rows.collect::<std::result::Result<Vec<_>, _>>()
                .map_err(Into::into)
        })
    }

    pub fn list_findings_brief_filtered(&self, f: &FindingsBriefFilter) -> Result<Vec<Finding>> {
        const LIVE_RANK: &str = "CASE liveness WHEN 'live' THEN 0 WHEN 'unverified' THEN 1 WHEN 'unreachable' THEN 2 WHEN 'exhausted' THEN 3 WHEN 'revoked' THEN 4 ELSE 5 END";
        const TIER_RANK: &str = "CASE value_tier WHEN 'P0' THEN 0 WHEN 'P1' THEN 1 WHEN 'P2' THEN 2 ELSE 3 END";
        const SEV_RANK: &str = "CASE LOWER(severity) WHEN 'critical' THEN 0 WHEN 'high' THEN 1 WHEN 'medium' THEN 2 WHEN 'low' THEN 3 ELSE 4 END";

        fn push_in_clause(
            clauses: &mut Vec<String>,
            binds: &mut Vec<rusqlite::types::Value>,
            expr: &str,
            values: &[String],
            upper: bool,
        ) {
            let clean: Vec<String> = values
                .iter()
                .map(|v| {
                    let t = v.trim();
                    if upper {
                        t.to_ascii_uppercase()
                    } else {
                        t.to_ascii_lowercase()
                    }
                })
                .filter(|v| !v.is_empty())
                .collect();
            if clean.is_empty() {
                return;
            }
            let start = binds.len() + 1;
            let placeholders: Vec<String> = (0..clean.len())
                .map(|i| format!("?{}", start + i))
                .collect();
            for val in clean {
                binds.push(rusqlite::types::Value::Text(val));
            }
            clauses.push(format!("{expr} IN ({})", placeholders.join(", ")));
        }

        let lim = f.limit.clamp(1, 5000) as i64;
        self.with_reader(|conn| {
            let mut clauses: Vec<String> = Vec::new();
            let mut binds: Vec<rusqlite::types::Value> = Vec::new();

            if let Some(tid) = f.task_id {
                binds.push(rusqlite::types::Value::Integer(tid));
                clauses.push(format!("task_id = ?{}", binds.len()));
            }
            push_in_clause(&mut clauses, &mut binds, "LOWER(severity)", &f.severities, false);
            push_in_clause(&mut clauses, &mut binds, "LOWER(status)", &f.statuses, false);
            push_in_clause(&mut clauses, &mut binds, "LOWER(liveness)", &f.livenesses, false);
            push_in_clause(&mut clauses, &mut binds, "UPPER(value_tier)", &f.tiers, true);
            push_in_clause(&mut clauses, &mut binds, "LOWER(domain)", &f.domains, false);

            if let Some(since) = f.since_ts.filter(|&s| s > 0) {
                binds.push(rusqlite::types::Value::Integer(since));
                clauses.push(format!("created_at >= ?{}", binds.len()));
            }
            if f.has_proof {
                clauses.push("proof_traffic_id IS NOT NULL".into());
            }
            if let Some(ref raw_q) = f.query {
                for tok in raw_q.split_whitespace().take(6) {
                    let clean = tok.trim().trim_start_matches('#').to_ascii_lowercase();
                    if clean.is_empty() {
                        continue;
                    }
                    let like_pat = format!(
                        "%{}%",
                        clean
                            .replace('\\', "\\\\")
                            .replace('%', "\\%")
                            .replace('_', "\\_")
                    );
                    binds.push(rusqlite::types::Value::Text(clean));
                    let exact_idx = binds.len();
                    binds.push(rusqlite::types::Value::Text(like_pat));
                    let pat_idx = binds.len();
                    clauses.push(format!(
                        "(CAST(id AS TEXT) = ?{exact_idx} \
                         OR LOWER(title) LIKE ?{pat_idx} ESCAPE '\\' \
                         OR LOWER(summary) LIKE ?{pat_idx} ESCAPE '\\' \
                         OR LOWER(vuln_type) LIKE ?{pat_idx} ESCAPE '\\' \
                         OR LOWER(domain) LIKE ?{pat_idx} ESCAPE '\\' \
                         OR LOWER(verifier_id) LIKE ?{pat_idx} ESCAPE '\\')"
                    ));
                }
            }

            let where_sql = if clauses.is_empty() {
                String::new()
            } else {
                format!("WHERE {}", clauses.join(" AND "))
            };
            let asc = f.dir.trim().eq_ignore_ascii_case("asc");
            let order_sql = match f.sort.trim().to_ascii_lowercase().as_str() {
                "newest" => {
                    if asc {
                        format!("created_at ASC, {SEV_RANK} ASC, id ASC")
                    } else {
                        format!("created_at DESC, {SEV_RANK} ASC, id DESC")
                    }
                }
                "updated" => {
                    if asc {
                        format!("MAX(COALESCE(verified_at, 0), updated_at, created_at) ASC, {SEV_RANK} ASC, id ASC")
                    } else {
                        format!("MAX(COALESCE(verified_at, 0), updated_at, created_at) DESC, {SEV_RANK} ASC, id DESC")
                    }
                }
                "severity" | "severity_recent" => {
                    if asc {
                        format!("{SEV_RANK} DESC, {TIER_RANK} DESC, created_at DESC, id DESC")
                    } else {
                        format!("{SEV_RANK} ASC, {TIER_RANK} ASC, {LIVE_RANK} ASC, created_at DESC, id DESC")
                    }
                }
                "tier" | "tier_live" => {
                    if asc {
                        format!("{TIER_RANK} DESC, {LIVE_RANK} DESC, created_at DESC, id DESC")
                    } else {
                        format!("{LIVE_RANK} ASC, {TIER_RANK} ASC, {SEV_RANK} ASC, created_at DESC, id DESC")
                    }
                }
                "id" => {
                    if asc {
                        "id ASC".into()
                    } else {
                        "id DESC".into()
                    }
                }
                _ => {
                    if asc {
                        format!("{LIVE_RANK} DESC, {TIER_RANK} DESC, {SEV_RANK} DESC, created_at ASC, id ASC")
                    } else {
                        format!("{LIVE_RANK} ASC, {TIER_RANK} ASC, {SEV_RANK} ASC, created_at DESC, id DESC")
                    }
                }
            };

            binds.push(rusqlite::types::Value::Integer(lim));
            let lim_idx = binds.len();
            let sql = format!(
                "SELECT {FINDING_BRIEF_COLS} FROM findings {where_sql} ORDER BY {order_sql} LIMIT ?{lim_idx}"
            );
            let mut stmt = conn.prepare(&sql)?;
            let rows = stmt.query_map(rusqlite::params_from_iter(binds.iter()), scan_finding_brief_row)?;
            rows.collect::<std::result::Result<Vec<_>, _>>()
                .map_err(Into::into)
        })
    }

    pub fn list_findings_by_ids(&self, ids: &[i64], brief: bool) -> Result<Vec<Finding>> {
        let mut clean: Vec<i64> = Vec::new();
        for &id in ids {
            if id > 0 && !clean.contains(&id) {
                clean.push(id);
            }
            if clean.len() >= 100 {
                break;
            }
        }
        if clean.is_empty() {
            return Ok(Vec::new());
        }
        self.with_reader(|conn| {
            let placeholders = (1..=clean.len())
                .map(|i| format!("?{i}"))
                .collect::<Vec<_>>()
                .join(", ");
            let sql = if brief {
                format!(
                    "SELECT id, task_id, node_id, asset_id, title, severity, vuln_type, status, summary, created_at, updated_at,
                            stage, liveness, value_tier, domain, verifier_id, proof_traffic_id, valuation_json, lineage_json, verified_at
                     FROM findings WHERE id IN ({placeholders}) ORDER BY id DESC"
                )
            } else {
                format!(
                    "SELECT {FINDING_SELECT_COLS} FROM findings WHERE id IN ({placeholders}) ORDER BY id DESC"
                )
            };
            let mut stmt = conn.prepare(&sql)?;
            let binds: Vec<rusqlite::types::Value> =
                clean.iter().map(|&id| rusqlite::types::Value::Integer(id)).collect();
            let mapper: fn(&rusqlite::Row<'_>) -> rusqlite::Result<Finding> = if brief {
                scan_finding_brief_row
            } else {
                scan_finding_row
            };
            let rows = stmt.query_map(rusqlite::params_from_iter(binds.iter()), mapper)?;
            rows.collect::<std::result::Result<Vec<_>, _>>()
                .map_err(Into::into)
        })
    }

    pub fn findings_summary_counts(
        &self,
        task_id: Option<i64>,
    ) -> Result<(usize, BTreeMap<String, usize>)> {
        self.with_reader(|conn| {
            let mut stmt = if task_id.is_some() {
                conn.prepare_cached(
                    "SELECT LOWER(severity), COUNT(*) FROM findings WHERE task_id = ?1 GROUP BY LOWER(severity)",
                )?
            } else {
                conn.prepare_cached(
                    "SELECT LOWER(severity), COUNT(*) FROM findings GROUP BY LOWER(severity)",
                )?
            };
            let mut counts: BTreeMap<String, usize> = BTreeMap::new();
            let mut total = 0usize;
            if let Some(tid) = task_id {
                let mut rows = stmt.query(params![tid])?;
                while let Some(r) = rows.next()? {
                    let sev: String = r.get(0)?;
                    let cnt = r.get::<_, i64>(1)?.max(0) as usize;
                    total += cnt;
                    *counts.entry(sev).or_insert(0) += cnt;
                }
            } else {
                let mut rows = stmt.query([])?;
                while let Some(r) = rows.next()? {
                    let sev: String = r.get(0)?;
                    let cnt = r.get::<_, i64>(1)?.max(0) as usize;
                    total += cnt;
                    *counts.entry(sev).or_insert(0) += cnt;
                }
            }
            Ok((total, counts))
        })
    }

    pub fn findings_open_count(&self, task_id: Option<i64>) -> Result<usize> {
        self.with_reader(|conn| {
            let cnt: i64 = if let Some(tid) = task_id {
                conn.query_row(
                    "SELECT COUNT(*) FROM findings WHERE task_id = ?1 AND status IN ('open', 'confirmed')",
                    [tid],
                    |r| r.get(0),
                )?
            } else {
                conn.query_row(
                    "SELECT COUNT(*) FROM findings WHERE status IN ('open', 'confirmed')",
                    [],
                    |r| r.get(0),
                )?
            };
            Ok(cnt.max(0) as usize)
        })
    }

    pub fn task_finding_counts_map(&self) -> Result<std::collections::HashMap<i64, (usize, usize)>> {
        self.with_reader(|conn| {
            let mut stmt = conn.prepare_cached(
                "SELECT task_id,
                        COUNT(*),
                        SUM(CASE WHEN LOWER(severity) IN ('critical', 'high') THEN 1 ELSE 0 END)
                 FROM findings
                 WHERE task_id IS NOT NULL AND status NOT IN ('false_positive', 'ignored')
                 GROUP BY task_id",
            )?;
            let mut map = std::collections::HashMap::new();
            let mut rows = stmt.query([])?;
            while let Some(r) = rows.next()? {
                let tid: i64 = r.get(0)?;
                let total = r.get::<_, i64>(1)?.max(0) as usize;
                let hc = r.get::<_, Option<i64>>(2)?.unwrap_or(0).max(0) as usize;
                map.insert(tid, (total, hc));
            }
            Ok(map)
        })
    }

    pub fn update_finding_status(&self, finding_id: i64, status: &str) -> Result<bool> {
        let valid = matches!(
            status,
            "open" | "confirmed" | "fixed" | "false_positive" | "ignored"
        );
        if !valid {
            return Err(StorageError::Core(
                safeguard_core::CoreError::InvalidInput(format!("invalid finding status: {status}")),
            ));
        }
        let now = Self::now_ts();
        self.with_writer(|conn| {
            let tx = conn.transaction()?;
            let changed = tx.execute(
                "UPDATE findings SET status = ?2, updated_at = ?3 WHERE id = ?1",
                params![finding_id, status, now],
            )?;
            if changed > 0
                && let Some(f) = tx
                    .query_row(
                        &format!("SELECT {FINDING_SELECT_COLS} FROM findings WHERE id = ?1"),
                        [finding_id],
                        scan_finding_row,
                    )
                    .optional()?
            {
                let payload_json = serde_json::to_string(&serde_json::json!({
                    "event": "status_changed",
                    "finding_id": f.id,
                    "task_id": f.task_id,
                    "title": f.title,
                    "severity": f.severity.as_str(),
                    "vuln_type": f.vuln_type,
                    "status": f.status,
                    "summary": f.summary,
                }))?;
                tx.execute(
                    "INSERT INTO notification_events(finding_id, event_type, payload_json, created_at)
                     VALUES (?1, 'status_changed', ?2, ?3)",
                    params![f.id, payload_json, now],
                )?;
            }
            tx.commit()?;
            Ok(changed > 0)
        })
    }

    pub fn delete_finding(&self, finding_id: i64) -> Result<bool> {
        self.with_writer(|conn| {
            let n = conn.execute("DELETE FROM findings WHERE id = ?1", [finding_id])?;
            Ok(n > 0)
        })
    }

    pub fn pin_finding_traffic(&self, finding_id: i64, traffic_id: i64) -> Result<()> {
        self.with_writer(|conn| {
            conn.execute(
                "INSERT INTO finding_traffic_links(finding_id, traffic_id) VALUES (?1, ?2) ON CONFLICT DO NOTHING",
                params![finding_id, traffic_id],
            )?;
            Ok(())
        })
    }

    pub fn list_finding_traffic(&self, finding_id: i64) -> Result<Vec<TrafficSummary>> {
        self.with_reader(|conn| {
            let mut stmt = conn.prepare_cached(
                "SELECT t.id, t.ts, t.host, t.method, t.url, t.status, t.content_type, t.req_len, t.resp_len
                 FROM finding_traffic_links ft
                 INNER JOIN traffic_exchanges t ON t.id = ft.traffic_id
                 WHERE ft.finding_id = ?1 ORDER BY t.id DESC",
            )?;
            let rows = stmt.query_map([finding_id], |r| {
                Ok(TrafficSummary {
                    id: r.get(0)?,
                    ts: r.get(1)?,
                    host: r.get(2)?,
                    method: r.get(3)?,
                    url: r.get(4)?,
                    status: r.get::<_, i64>(5)?.clamp(0, 65535) as u16,
                    content_type: r.get(6)?,
                    req_len: r.get::<_, i64>(7)?.max(0) as u64,
                    resp_len: r.get::<_, i64>(8)?.max(0) as u64,
                })
            })?;
            rows.collect::<std::result::Result<Vec<_>, _>>()
                .map_err(Into::into)
        })
    }

    pub fn finding_lineage(&self, finding_id: i64) -> Result<Option<FindingLineage>> {
        let Some(finding) = self.get_finding(finding_id)? else {
            return Ok(None);
        };
        let pinned_traffic = self.list_finding_traffic(finding_id)?;
        let mut nodes = Vec::new();
        let mut edges = Vec::new();
        let mut assets = Vec::new();

        if let (Some(tid), Some(start_nid)) = (finding.task_id, finding.node_id) {
            let mut visited: HashSet<i64> = HashSet::new();
            let mut queue: VecDeque<i64> = VecDeque::new();
            visited.insert(start_nid);
            queue.push_back(start_nid);

            let (all_nodes, all_edges) = self.with_reader(|conn| {
                let mut sn = conn.prepare_cached(
                    "SELECT id, task_id, kind, state, priority, summary, payload_zstd, owner, cold_since_round, created_at, updated_at
                     FROM exploration_nodes WHERE task_id = ?1",
                )?;
                let ns: Vec<ExplorationNode> = sn
                    .query_map([tid], scan_node_row)?
                    .collect::<std::result::Result<Vec<_>, _>>()?;

                let mut se = conn.prepare_cached(
                    "SELECT task_id, src_id, dst_id, rel FROM exploration_edges WHERE task_id = ?1",
                )?;
                let es: Vec<ExplorationEdge> = se
                    .query_map([tid], |r| {
                        Ok(ExplorationEdge {
                            task_id: r.get(0)?,
                            src_id: r.get(1)?,
                            dst_id: r.get(2)?,
                            rel: r.get(3)?,
                        })
                    })?
                    .collect::<std::result::Result<Vec<_>, _>>()?;
                Ok((ns, es))
            })?;

            let mut rev_adj: std::collections::HashMap<i64, Vec<ExplorationEdge>> =
                std::collections::HashMap::with_capacity(all_edges.len());
            for e in all_edges {
                rev_adj.entry(e.dst_id).or_default().push(e);
            }
            while let Some(cur) = queue.pop_front() {
                if let Some(in_edges) = rev_adj.get(&cur) {
                    for e in in_edges {
                        edges.push(e.clone());
                        if visited.insert(e.src_id) {
                            queue.push_back(e.src_id);
                        }
                    }
                }
            }
            nodes = all_nodes
                .into_iter()
                .filter(|n| visited.contains(&n.id))
                .collect();
            nodes.sort_by_key(|n| n.id);
        }

        if let Some(aid) = finding.asset_id
            && let Some(a) = self.get_asset(aid)?
        {
            assets.push(a);
        }

        Ok(Some(FindingLineage {
            finding,
            nodes,
            edges,
            assets,
            pinned_traffic,
        }))
    }

    pub fn create_finding_retest(&self, finding_id: i64, note: &str) -> Result<FindingRetest> {
        let now = Self::now_ts();
        self.with_writer(|conn| {
            conn.execute(
                "INSERT INTO finding_retests(finding_id, status, verdict, note, summary, created_at)
                 VALUES (?1, 'running', '', ?2, '', ?3)",
                params![finding_id, note.trim(), now],
            )?;
            let id = conn.last_insert_rowid();
            conn.query_row(
                "SELECT id, finding_id, status, verdict, note, summary, evidence_zstd, created_at, completed_at
                 FROM finding_retests WHERE id = ?1",
                [id],
                scan_retest_row,
            )
            .map_err(Into::into)
        })
    }

    pub fn complete_finding_retest(
        &self,
        retest_id: i64,
        status: &str,
        verdict: &str,
        summary: &str,
        evidence: &serde_json::Value,
    ) -> Result<Option<FindingRetest>> {
        let now = Self::now_ts();
        let ev_zstd = if evidence.is_null() {
            None
        } else {
            Some(compress_inline(&serde_json::to_vec(evidence)?)?)
        };
        self.with_writer(|conn| {
            let tx = conn.transaction()?;
            let finding_id: Option<i64> = tx
                .query_row(
                    "SELECT finding_id FROM finding_retests WHERE id = ?1",
                    [retest_id],
                    |r| r.get(0),
                )
                .optional()?;
            let Some(fid) = finding_id else {
                return Ok(None);
            };
            tx.execute(
                "UPDATE finding_retests
                 SET status = ?2, verdict = ?3, summary = ?4, evidence_zstd = ?5, completed_at = ?6
                 WHERE id = ?1",
                params![retest_id, status, verdict, summary.trim(), ev_zstd.as_deref(), now],
            )?;
            if status == "completed" && verdict == "fixed" {
                tx.execute(
                    "UPDATE findings SET status = 'fixed', updated_at = ?2 WHERE id = ?1",
                    params![fid, now],
                )?;
            } else if status == "completed" && verdict == "reproducible" {
                tx.execute(
                    "UPDATE findings SET status = 'confirmed', updated_at = ?2
                     WHERE id = ?1 AND status IN ('open', 'fixed')",
                    params![fid, now],
                )?;
            }
            let row = tx.query_row(
                "SELECT id, finding_id, status, verdict, note, summary, evidence_zstd, created_at, completed_at
                 FROM finding_retests WHERE id = ?1",
                [retest_id],
                scan_retest_row,
            )?;
            tx.commit()?;
            Ok(Some(row))
        })
    }

    pub fn get_finding_retest(&self, retest_id: i64) -> Result<Option<FindingRetest>> {
        self.with_reader(|conn| {
            conn.query_row(
                "SELECT id, finding_id, status, verdict, note, summary, evidence_zstd, created_at, completed_at
                 FROM finding_retests WHERE id = ?1",
                [retest_id],
                scan_retest_row,
            )
            .optional()
            .map_err(Into::into)
        })
    }

    pub fn list_finding_retests(&self, finding_id: i64) -> Result<Vec<FindingRetest>> {
        self.with_reader(|conn| {
            let mut stmt = conn.prepare_cached(
                "SELECT id, finding_id, status, verdict, note, summary, evidence_zstd, created_at, completed_at
                 FROM finding_retests WHERE finding_id = ?1 ORDER BY id DESC",
            )?;
            let rows = stmt.query_map([finding_id], scan_retest_row)?;
            rows.collect::<std::result::Result<Vec<_>, _>>()
                .map_err(Into::into)
        })
    }

    pub fn get_finding_by_retest_id(&self, retest_id: i64) -> Result<Option<Finding>> {
        let fid: Option<i64> = self.with_reader(|conn| {
            conn.query_row(
                "SELECT finding_id FROM finding_retests WHERE id = ?1",
                [retest_id],
                |r| r.get(0),
            )
            .optional()
            .map_err(Into::into)
        })?;
        match fid {
            Some(id) => self.get_finding(id),
            None => Ok(None),
        }
    }

    pub fn fail_stale_running_retests(
        &self,
        finding_ids: Option<&[i64]>,
        older_than_secs: i64,
        reason: &str,
    ) -> Result<usize> {
        if matches!(finding_ids, Some([])) {
            return Ok(0);
        }
        let now = Self::now_ts();
        let cutoff = if older_than_secs > 0 {
            now - older_than_secs
        } else {
            i64::MAX
        };
        let msg = reason.trim();
        self.with_writer(|conn| {
            let tx = conn.transaction()?;
            let changed = match finding_ids {
                Some(ids) => {
                    let mut total = 0usize;
                    let mut stmt = tx.prepare_cached(
                        "UPDATE finding_retests
                         SET status = 'failed', verdict = 'inconclusive', summary = ?2, completed_at = ?3
                         WHERE finding_id = ?1 AND status = 'running' AND created_at <= ?4",
                    )?;
                    for &fid in ids {
                        total += stmt.execute(params![fid, msg, now, cutoff])?;
                    }
                    total
                }
                None => tx.execute(
                    "UPDATE finding_retests
                     SET status = 'failed', verdict = 'inconclusive', summary = ?1, completed_at = ?2
                     WHERE status = 'running' AND created_at <= ?3",
                    params![msg, now, cutoff],
                )?,
            };
            tx.commit()?;
            Ok(changed)
        })
    }

    pub fn list_latest_retests_map(
        &self,
        task_id: Option<i64>,
    ) -> Result<std::collections::HashMap<i64, FindingRetest>> {
        self.with_reader(|conn| {
            let mut stmt = if task_id.is_some() {
                conn.prepare_cached(
                    "SELECT r.id, r.finding_id, r.status, r.verdict, r.note, r.summary, r.evidence_zstd, r.created_at, r.completed_at
                     FROM finding_retests r
                     INNER JOIN findings f ON f.id = r.finding_id
                     WHERE f.task_id = ?1
                       AND r.id IN (SELECT MAX(id) FROM finding_retests GROUP BY finding_id)",
                )?
            } else {
                conn.prepare_cached(
                    "SELECT id, finding_id, status, verdict, note, summary, evidence_zstd, created_at, completed_at
                     FROM finding_retests
                     WHERE id IN (SELECT MAX(id) FROM finding_retests GROUP BY finding_id)",
                )?
            };
            let rows = if let Some(tid) = task_id {
                stmt.query_map([tid], scan_retest_row)?
            } else {
                stmt.query_map([], scan_retest_row)?
            };
            let mut out = std::collections::HashMap::new();
            for row in rows {
                let r = row?;
                out.insert(r.finding_id, r);
            }
            Ok(out)
        })
    }

    pub fn compact_cold_nodes(
        &self,
        task_id: i64,
        current_round: i64,
        stale_rounds: i64,
    ) -> Result<usize> {
        let cutoff_round = current_round - stale_rounds.max(1);
        let now = Self::now_ts();
        self.with_writer(|conn| {
            let tx = conn.transaction()?;
            tx.execute(
                "UPDATE exploration_nodes
                 SET cold_since_round = ?2
                 WHERE task_id = ?1
                   AND kind IN ('intent','fact')
                   AND state IN ('done','exhausted','stopped','confirmed','dismissed')
                   AND cold_since_round IS NULL",
                params![task_id, current_round],
            )?;
            if cutoff_round <= 0 {
                tx.commit()?;
                return Ok(0);
            }

            let cold_nodes: Vec<(i64, String, String)> = {
                let mut stmt = tx.prepare_cached(
                    "SELECT id, kind, summary FROM exploration_nodes
                     WHERE task_id = ?1
                       AND kind IN ('intent','fact')
                       AND cold_since_round IS NOT NULL
                       AND cold_since_round <= ?2
                       AND id NOT IN (
                           SELECT dst_id FROM exploration_edges WHERE task_id = ?1 AND rel = 'covers'
                       )
                     ORDER BY id ASC LIMIT 50",
                )?;
                let rows = stmt.query_map(params![task_id, cutoff_round], |r| {
                    Ok((r.get(0)?, r.get(1)?, r.get(2)?))
                })?;
                rows.collect::<std::result::Result<Vec<_>, _>>()?
            };

            if cold_nodes.len() < 5 {
                tx.commit()?;
                return Ok(0);
            }

            let count = cold_nodes.len();
            let digest_lines: Vec<String> = cold_nodes
                .iter()
                .map(|(id, k, s)| format!("[{k}#{id}] {s}"))
                .collect();
            let digest_summary = format!("Cold digest ({count} items @ round {current_round})");
            let payload_zstd = compress_inline(&serde_json::to_vec(&serde_json::json!({
                "items": digest_lines
            }))?)?;

            tx.execute(
                "INSERT INTO exploration_nodes(task_id, kind, state, priority, summary, payload_zstd, owner, created_at, updated_at)
                 VALUES (?1, 'digest', 'active', 0, ?2, ?3, 'compactor', ?4, ?4)",
                params![task_id, digest_summary, payload_zstd, now],
            )?;
            let digest_id = tx.last_insert_rowid();

            {
                let mut edge_stmt = tx.prepare_cached(
                    "INSERT INTO exploration_edges(task_id, src_id, dst_id, rel) VALUES (?1, ?2, ?3, 'covers') ON CONFLICT DO NOTHING",
                )?;
                for (nid, _, _) in &cold_nodes {
                    edge_stmt.execute(params![task_id, digest_id, nid])?;
                }
            }

            tx.commit()?;
            Ok(count)
        })
    }

    fn scan_activity_row(&self, r: &rusqlite::Row<'_>) -> rusqlite::Result<ActivityEvent> {
        let inline: Option<String> = r.get(8)?;
        let blob: Option<Vec<u8>> = r.get(9)?;
        let detail = if let Some(s) = inline {
            s
        } else if let Some(hash) = blob {
            self.blobs
                .get(&hash)
                .map(|b| String::from_utf8_lossy(&b).into_owned())
                .unwrap_or_else(|_| "<blob missing>".to_string())
        } else {
            String::new()
        };
        let meta_raw: String = r.get(18).unwrap_or_else(|_| "{}".to_string());
        let meta = serde_json::from_str(&meta_raw).unwrap_or_else(|_| serde_json::json!({}));

        Ok(ActivityEvent {
            id: r.get(0)?,
            task_id: r.get(1)?,
            node_id: r.get(2)?,
            worker: r.get(3)?,
            kind: r.get(4)?,
            tool: r.get(5)?,
            is_error: r.get::<_, i64>(6)? != 0,
            summary: r.get(7)?,
            detail,
            input_tokens: r.get(10)?,
            output_tokens: r.get(11)?,
            cache_read_tokens: r.get(12)?,
            created_at: r.get(13)?,
            span_id: r.get(14).unwrap_or_default(),
            parent_span_id: r.get(15).unwrap_or_default(),
            agent_key: r.get(16).unwrap_or_default(),
            duration_ms: r.get::<_, i64>(17).unwrap_or(0).max(0) as u64,
            meta,
        })
    }
}

fn load_task_edges_conn(conn: &Connection, task_id: i64) -> Result<Vec<ExplorationEdge>> {
    let mut stmt_edges = conn.prepare_cached(
        "SELECT task_id, src_id, dst_id, rel FROM exploration_edges WHERE task_id = ?1",
    )?;
    let rows = stmt_edges.query_map([task_id], |r| {
        Ok(ExplorationEdge {
            task_id: r.get(0)?,
            src_id: r.get(1)?,
            dst_id: r.get(2)?,
            rel: r.get(3)?,
        })
    })?;
    rows.collect::<std::result::Result<Vec<_>, _>>()
        .map_err(Into::into)
}

fn load_task_anchors_conn(conn: &Connection, task_id: i64) -> Result<Vec<NodeAnchorBrief>> {
    let mut stmt = conn.prepare_cached(
        "SELECT ea.node_id, a.id, a.host, a.port, a.category
         FROM exploration_anchors ea
         INNER JOIN exploration_nodes n ON n.id = ea.node_id
         INNER JOIN assets a ON a.id = ea.asset_id
         WHERE n.task_id = ?1 AND n.state != 'deleted'
         ORDER BY ea.node_id ASC, a.id ASC",
    )?;
    let rows = stmt.query_map([task_id], |r| {
        Ok(NodeAnchorBrief {
            node_id: r.get(0)?,
            asset_id: r.get(1)?,
            host: r.get(2)?,
            port: r.get::<_, i64>(3)?.clamp(0, 65535) as u16,
            category: r.get(4)?,
        })
    })?;
    rows.collect::<std::result::Result<Vec<_>, _>>()
        .map_err(Into::into)
}

fn compute_worker_summaries_conn(
    conn: &Connection,
    task_id: i64,
) -> Result<Vec<WorkerTelemetrySummary>> {
    let mut stmt = conn.prepare_cached(
        "SELECT node_id, worker, kind, tool, is_error, summary,
                input_tokens, output_tokens, cache_read_tokens,
                agent_key, duration_ms, meta_json, created_at
         FROM activity
         WHERE task_id = ?1 AND worker != '' AND worker != 'operator'
         ORDER BY id ASC",
    )?;

    struct Acc {
        summary: WorkerTelemetrySummary,
        pending_tool_use: Option<String>,
    }

    let mut by_slot: BTreeMap<String, Acc> = BTreeMap::new();
    let mut rows = stmt.query([task_id])?;
    while let Some(r) = rows.next()? {
        let node_id: Option<i64> = r.get(0)?;
        let raw_worker: String = r.get(1)?;
        let kind: String = r.get(2)?;
        let tool: String = r.get(3)?;
        let is_error = r.get::<_, i64>(4)? != 0;
        let summary_txt: String = r.get(5)?;
        let in_tok: i64 = r.get(6)?;
        let out_tok: i64 = r.get(7)?;
        let cache_tok: i64 = r.get(8)?;
        let explicit_ak: String = r.get(9).unwrap_or_default();
        let dur_ms: u64 = r.get::<_, i64>(10).unwrap_or(0).max(0) as u64;
        let meta_raw: String = r.get(11).unwrap_or_else(|_| "{}".to_string());
        let ts: i64 = r.get(12)?;

        let (slot, suffix_ak) = match raw_worker.split_once('@') {
            Some((s, a)) => (s.trim().to_string(), a.trim().to_string()),
            None => (raw_worker.trim().to_string(), String::new()),
        };
        if slot.is_empty() {
            continue;
        }
        let resolved_ak = if !explicit_ak.trim().is_empty() {
            explicit_ak.trim().to_string()
        } else if !suffix_ak.is_empty() {
            suffix_ak
        } else if slot == "planner" || slot == "verifier" || slot == "retester" {
            slot.clone()
        } else {
            "worker".to_string()
        };

        let entry = by_slot.entry(slot.clone()).or_insert_with(|| Acc {
            summary: WorkerTelemetrySummary {
                worker: slot,
                agent_key: resolved_ak.clone(),
                step_count: 0,
                error_count: 0,
                input_tokens: 0,
                output_tokens: 0,
                cache_read_tokens: 0,
                total_duration_ms: 0,
                first_ts: ts,
                last_ts: ts,
                latest_node_id: node_id,
                latest_tool: String::new(),
                latest_kind: String::new(),
                latest_summary: String::new(),
                has_anomaly: false,
            },
            pending_tool_use: None,
        });

        let w = &mut entry.summary;
        if !resolved_ak.is_empty() && (w.agent_key == "worker" || !explicit_ak.is_empty() || !raw_worker.contains('@')) {
            w.agent_key = resolved_ak;
        }
        w.input_tokens += in_tok;
        w.output_tokens += out_tok;
        w.cache_read_tokens += cache_tok;
        w.total_duration_ms = w.total_duration_ms.saturating_add(dur_ms);
        if ts > 0 {
            if w.first_ts == 0 || ts < w.first_ts {
                w.first_ts = ts;
            }
            if ts > w.last_ts {
                w.last_ts = ts;
            }
        }
        if let Some(nid) = node_id {
            w.latest_node_id = Some(nid);
        }

        let is_bare_turn = kind == "assistant"
            && summary_txt
                .trim()
                .strip_prefix("turn ")
                .is_some_and(|rest| rest.trim().chars().all(|c| c.is_ascii_digit()));

        if kind == "tool_use" {
            entry.pending_tool_use = Some(tool.clone());
            w.step_count += 1;
        } else if kind == "tool_result" {
            let paired = entry
                .pending_tool_use
                .take()
                .is_some_and(|prev_t| prev_t == tool);
            if !paired {
                w.step_count += 1;
            }
            if is_error {
                w.error_count += 1;
            }
        } else if kind != "steer_queued" && !is_bare_turn {
            entry.pending_tool_use = None;
            w.step_count += 1;
            if is_error {
                w.error_count += 1;
            }
        } else if is_error {
            w.error_count += 1;
        }

        if kind != "steer_queued" && !is_bare_turn {
            w.latest_tool = tool;
            w.latest_kind = kind;
            w.latest_summary = summary_txt.clone();
        }

        if meta_raw.contains("\"anomaly\"")
            || (w.worker == "planner"
                && (summary_txt.contains("0 个意图")
                    || summary_txt.contains("空转")
                    || summary_txt.contains("暂无可执行意图")))
        {
            w.has_anomaly = true;
        }
    }

    Ok(by_slot.into_values().map(|a| a.summary).collect())
}

pub(crate) const TASK_SELECT_COLS: &str = "id, title, goal, description, status, round_no, max_workers, timeout_seconds, deadline_at, category_id, llm_profile_id, token_budget, agent_key, created_at, updated_at, archived, archived_at, MAX(last_active_at, updated_at, created_at)";

fn scan_task_tx(conn: &Connection, id: i64) -> Result<Task> {
    let sql = format!("SELECT {TASK_SELECT_COLS} FROM tasks WHERE id = ?1");
    conn.query_row(&sql, [id], scan_task_row).map_err(Into::into)
}

pub(crate) fn scan_task_row(r: &rusqlite::Row<'_>) -> rusqlite::Result<Task> {
    let st: String = r.get(4)?;
    let ak: String = r.get(12)?;
    Ok(Task {
        id: r.get(0)?,
        title: r.get(1)?,
        goal: r.get(2)?,
        description: r.get(3)?,
        status: TaskStatus::parse_str(&st),
        round_no: r.get(5)?,
        max_workers: r.get::<_, i64>(6)?.max(1) as usize,
        timeout_seconds: r.get(7)?,
        deadline_at: r.get(8)?,
        category_id: r.get(9)?,
        llm_profile_id: r.get(10)?,
        token_budget: r.get(11)?,
        agent_key: if ak.trim().is_empty() {
            "worker".to_string()
        } else {
            ak
        },
        created_at: r.get(13)?,
        updated_at: r.get(14)?,
        archived: r.get::<_, i64>(15)? != 0,
        archived_at: r.get(16)?,
        last_active_at: r.get(17)?,
    })
}

fn scan_node_brief_row(r: &rusqlite::Row<'_>) -> rusqlite::Result<ExplorationNode> {
    let kind_s: String = r.get(2)?;
    Ok(ExplorationNode {
        id: r.get(0)?,
        task_id: r.get(1)?,
        kind: NodeKind::parse_str(&kind_s).unwrap_or(NodeKind::Fact),
        state: r.get(3)?,
        priority: r.get(4)?,
        summary: r.get(5)?,
        payload: serde_json::Value::Null,
        owner: r.get(6)?,
        cold_since_round: r.get(7)?,
        created_at: r.get(8)?,
        updated_at: r.get(9)?,
    })
}

fn scan_activity_brief_row(r: &rusqlite::Row<'_>) -> rusqlite::Result<ActivityEvent> {
    let preview: String = r.get(8)?;
    let has_blob = r.get::<_, i64>(9)? != 0;
    let detail = if preview.is_empty() && has_blob {
        "[完整输出已归档，点击「详情」按需加载]".to_string()
    } else {
        preview
    };
    let meta_raw: String = r.get(18).unwrap_or_else(|_| "{}".to_string());
    let meta = serde_json::from_str(&meta_raw).unwrap_or_else(|_| serde_json::json!({}));
    Ok(ActivityEvent {
        id: r.get(0)?,
        task_id: r.get(1)?,
        node_id: r.get(2)?,
        worker: r.get(3)?,
        kind: r.get(4)?,
        tool: r.get(5)?,
        is_error: r.get::<_, i64>(6)? != 0,
        summary: r.get(7)?,
        detail,
        input_tokens: r.get(10)?,
        output_tokens: r.get(11)?,
        cache_read_tokens: r.get(12)?,
        created_at: r.get(13)?,
        span_id: r.get(14).unwrap_or_default(),
        parent_span_id: r.get(15).unwrap_or_default(),
        agent_key: r.get(16).unwrap_or_default(),
        duration_ms: r.get::<_, i64>(17).unwrap_or(0).max(0) as u64,
        meta,
    })
}

fn scan_node_row(r: &rusqlite::Row<'_>) -> rusqlite::Result<ExplorationNode> {
    let kind_s: String = r.get(2)?;
    let z: Option<Vec<u8>> = r.get(6)?;
    let payload = z
        .as_deref()
        .and_then(|b| decompress_inline(b).ok())
        .and_then(|raw| serde_json::from_slice(&raw).ok())
        .unwrap_or(serde_json::Value::Null);

    Ok(ExplorationNode {
        id: r.get(0)?,
        task_id: r.get(1)?,
        kind: NodeKind::parse_str(&kind_s).unwrap_or(NodeKind::Fact),
        state: r.get(3)?,
        priority: r.get(4)?,
        summary: r.get(5)?,
        payload,
        owner: r.get(7)?,
        cold_since_round: r.get(8)?,
        created_at: r.get(9)?,
        updated_at: r.get(10)?,
    })
}

pub(crate) const FINDING_SELECT_COLS: &str = "id, task_id, node_id, asset_id, title, severity, vuln_type, status, summary, evidence_zstd, report_md, created_at, updated_at, stage, liveness, value_tier, domain, verifier_id, proof_traffic_id, valuation_json, lineage_json, verified_at";

pub(crate) fn scan_finding_row(r: &rusqlite::Row<'_>) -> rusqlite::Result<Finding> {
    let sev: String = r.get(5)?;
    let z: Option<Vec<u8>> = r.get(9)?;
    let evidence = z
        .as_deref()
        .and_then(|b| decompress_inline(b).ok())
        .and_then(|raw| serde_json::from_slice(&raw).ok())
        .unwrap_or(serde_json::Value::Null);
    let val_raw: String = r.get(19).unwrap_or_else(|_| "{}".into());
    let lin_raw: String = r.get(20).unwrap_or_else(|_| "{}".into());

    Ok(Finding {
        id: r.get(0)?,
        task_id: r.get(1)?,
        node_id: r.get(2)?,
        asset_id: r.get(3)?,
        title: r.get(4)?,
        severity: Severity::parse_str(&sev),
        vuln_type: r.get(6)?,
        status: r.get(7)?,
        summary: r.get(8)?,
        evidence,
        report_md: r.get(10)?,
        stage: r.get(13).unwrap_or_else(|_| "candidate".into()),
        liveness: r.get(14).unwrap_or_else(|_| "unverified".into()),
        value_tier: r.get(15).unwrap_or_else(|_| "P2".into()),
        domain: r.get(16).unwrap_or_else(|_| "general".into()),
        verifier_id: r.get(17).unwrap_or_default(),
        proof_traffic_id: r.get(18).unwrap_or(None),
        valuation: serde_json::from_str(&val_raw).unwrap_or_else(|_| serde_json::json!({})),
        lineage: serde_json::from_str(&lin_raw).unwrap_or_else(|_| serde_json::json!({})),
        verified_at: r.get(21).unwrap_or(None),
        created_at: r.get(11)?,
        updated_at: r.get(12)?,
    })
}

fn scan_finding_brief_row(r: &rusqlite::Row<'_>) -> rusqlite::Result<Finding> {
    let sev: String = r.get(5)?;
    let val_raw: String = r.get(17).unwrap_or_else(|_| "{}".into());
    let lin_raw: String = r.get(18).unwrap_or_else(|_| "{}".into());
    Ok(Finding {
        id: r.get(0)?,
        task_id: r.get(1)?,
        node_id: r.get(2)?,
        asset_id: r.get(3)?,
        title: r.get(4)?,
        severity: Severity::parse_str(&sev),
        vuln_type: r.get(6)?,
        status: r.get(7)?,
        summary: r.get(8)?,
        evidence: serde_json::Value::Null,
        report_md: String::new(),
        stage: r.get(11).unwrap_or_else(|_| "candidate".into()),
        liveness: r.get(12).unwrap_or_else(|_| "unverified".into()),
        value_tier: r.get(13).unwrap_or_else(|_| "P2".into()),
        domain: r.get(14).unwrap_or_else(|_| "general".into()),
        verifier_id: r.get(15).unwrap_or_default(),
        proof_traffic_id: r.get(16).unwrap_or(None),
        valuation: serde_json::from_str(&val_raw).unwrap_or_else(|_| serde_json::json!({})),
        lineage: serde_json::from_str(&lin_raw).unwrap_or_else(|_| serde_json::json!({})),
        verified_at: r.get(19).unwrap_or(None),
        created_at: r.get(9)?,
        updated_at: r.get(10)?,
    })
}

pub(crate) fn scan_retest_row(r: &rusqlite::Row<'_>) -> rusqlite::Result<FindingRetest> {
    let z: Option<Vec<u8>> = r.get(6)?;
    let evidence = z
        .as_deref()
        .and_then(|b| decompress_inline(b).ok())
        .and_then(|raw| serde_json::from_slice(&raw).ok())
        .unwrap_or(serde_json::Value::Null);

    Ok(FindingRetest {
        id: r.get(0)?,
        finding_id: r.get(1)?,
        status: r.get(2)?,
        verdict: r.get(3)?,
        note: r.get(4)?,
        summary: r.get(5)?,
        evidence,
        created_at: r.get(7)?,
        completed_at: r.get(8)?,
    })
}
