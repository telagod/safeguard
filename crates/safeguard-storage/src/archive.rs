use std::collections::HashMap;

use rusqlite::params;
use safeguard_core::asset::Asset;
use safeguard_core::exploration::{
    ActivityEvent, EdgeRel, ExplorationEdge, ExplorationNode, Finding, Severity, Task, TaskStatus,
};
use serde::{Deserialize, Serialize};

use crate::blob::compress_inline;
use crate::db::Storage;
use crate::error::{Result, StorageError};

#[derive(Debug, Serialize, Deserialize)]
struct ArchiveManifest {
    version: u32,
    blake3_hex: String,
    payload: ArchivePayload,
}

#[derive(Debug, Serialize, Deserialize)]
struct ArchivePayload {
    task: Task,
    constraints: Vec<(String, String)>,
    nodes: Vec<ExplorationNode>,
    edges: Vec<ExplorationEdge>,
    findings: Vec<Finding>,
    linked_assets: Vec<Asset>,
    activities: Vec<ActivityEvent>,
}

impl Storage {
    pub fn export_task_archive_zst(&self, task_id: i64) -> Result<Vec<u8>> {
        let ov = self.graph_overview(task_id)?;
        let mut nodes = ov.goals;
        nodes.extend(ov.intents);
        nodes.extend(ov.facts);
        nodes.extend(ov.findings);
        nodes.extend(ov.hints);
        nodes.extend(ov.digests);
        nodes.sort_by_key(|n| n.id);

        let findings = self.list_findings(Some(task_id), 500)?;
        let activities = self.list_activity(task_id, 500)?;
        let linked_assets = self.list_assets(&safeguard_core::asset::AssetFilter {
            task_id: Some(task_id),
            limit: Some(2000),
            ..Default::default()
        })?;
        let constraints = ov
            .constraints
            .into_iter()
            .map(|c| (c.kind, c.text))
            .collect();

        let payload = ArchivePayload {
            task: ov.task,
            constraints,
            nodes,
            edges: ov.edges,
            findings,
            linked_assets,
            activities,
        };
        let payload_bytes = serde_json::to_vec(&payload)?;
        let hash = crate::blob::encode_hex(blake3::hash(&payload_bytes).as_bytes());
        let manifest = ArchiveManifest {
            version: 1,
            blake3_hex: hash,
            payload,
        };
        let json_bytes = serde_json::to_vec(&manifest)?;
        compress_inline(&json_bytes)
    }

    pub fn restore_task_archive_zst(&self, bundle_zst: &[u8]) -> Result<Task> {
        let json_bytes = crate::blob::decompress_inline(bundle_zst)?;
        let manifest: ArchiveManifest = serde_json::from_slice(&json_bytes)?;
        if manifest.version != 1 {
            return Err(StorageError::Corrupt(format!(
                "unsupported archive version {}",
                manifest.version
            )));
        }
        let payload_bytes = serde_json::to_vec(&manifest.payload)?;
        let computed = crate::blob::encode_hex(blake3::hash(&payload_bytes).as_bytes());
        if computed != manifest.blake3_hex {
            return Err(StorageError::Corrupt(
                "archive BLAKE3 checksum mismatch".into(),
            ));
        }

        let p = manifest.payload;
        let now = Self::now_ts();

        self.with_writer(|conn| {
            let tx = conn.transaction()?;
            tx.execute(
                "INSERT INTO tasks(title, goal, description, status, round_no, max_workers, agent_key, created_at, updated_at)
                 VALUES (?1, ?2, ?3, ?4, ?5, ?6, ?7, ?8, ?8)",
                params![
                    format!("{} (Restored)", p.task.title),
                    p.task.goal,
                    p.task.description,
                    TaskStatus::Stopped.as_str(),
                    p.task.round_no,
                    p.task.max_workers as i64,
                    if p.task.agent_key.trim().is_empty() { "worker" } else { p.task.agent_key.trim() },
                    now
                ],
            )?;
            let new_task_id = tx.last_insert_rowid();

            for (kind, text) in &p.constraints {
                tx.execute(
                    "INSERT INTO task_constraints(task_id, kind, text, created_at) VALUES (?1, ?2, ?3, ?4)",
                    params![new_task_id, kind, text, now],
                )?;
            }

            tx.execute(
                "INSERT INTO exploration_nodes(task_id, kind, state, priority, summary, owner, created_at, updated_at)
                 VALUES (?1, 'begin', 'open', 0, 'Task Root', 'system', ?2, ?2)",
                params![new_task_id, now],
            )?;

            let mut node_map: HashMap<i64, i64> = HashMap::with_capacity(p.nodes.len());
            for n in &p.nodes {
                let payload_zstd = if n.payload.is_null() {
                    None
                } else {
                    Some(compress_inline(&serde_json::to_vec(&n.payload)?)?)
                };
                tx.execute(
                    "INSERT INTO exploration_nodes(task_id, kind, state, priority, summary, payload_zstd, owner, cold_since_round, created_at, updated_at)
                     VALUES (?1, ?2, ?3, ?4, ?5, ?6, ?7, ?8, ?9, ?9)",
                    params![
                        new_task_id,
                        n.kind.as_str(),
                        n.state,
                        n.priority,
                        n.summary,
                        payload_zstd.as_deref(),
                        n.owner,
                        n.cold_since_round,
                        now
                    ],
                )?;
                node_map.insert(n.id, tx.last_insert_rowid());
            }

            for e in &p.edges {
                if let (Some(&s), Some(&d)) = (node_map.get(&e.src_id), node_map.get(&e.dst_id)) {
                    let rel = match e.rel.as_str() {
                        "derived_from" => EdgeRel::DerivedFrom,
                        "yields" => EdgeRel::Yields,
                        "proves" => EdgeRel::Proves,
                        "covers" => EdgeRel::Covers,
                        _ => EdgeRel::Spawns,
                    };
                    tx.execute(
                        "INSERT INTO exploration_edges(task_id, src_id, dst_id, rel) VALUES (?1, ?2, ?3, ?4) ON CONFLICT DO NOTHING",
                        params![new_task_id, s, d, rel.as_str()],
                    )?;
                }
            }

            for f in &p.findings {
                let ev_zstd = if f.evidence.is_null() {
                    None
                } else {
                    Some(compress_inline(&serde_json::to_vec(&f.evidence)?)?)
                };
                let mapped_node = f.node_id.and_then(|id| node_map.get(&id).copied());
                tx.execute(
                    "INSERT INTO findings(task_id, node_id, asset_id, title, severity, vuln_type, status, summary, evidence_zstd, created_at, updated_at)
                     VALUES (?1, ?2, NULL, ?3, ?4, ?5, ?6, ?7, ?8, ?9, ?9)",
                    params![
                        new_task_id,
                        mapped_node,
                        f.title,
                        Severity::as_str(f.severity),
                        f.vuln_type,
                        f.status,
                        f.summary,
                        ev_zstd.as_deref(),
                        now
                    ],
                )?;
            }

            let task = tx.query_row(
                "SELECT id, title, goal, description, status, round_no, max_workers, timeout_seconds, deadline_at, category_id, llm_profile_id, token_budget, agent_key, created_at, updated_at
                 FROM tasks WHERE id = ?1",
                [new_task_id],
                |r| {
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
                    })
                },
            )?;
            tx.commit()?;
            Ok(task)
        })
    }
}
