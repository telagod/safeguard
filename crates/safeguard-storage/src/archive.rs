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
        let json_bytes = crate::blob::decompress_inline_capped(
            bundle_zst,
            crate::blob::MAX_ARCHIVE_DECOMPRESS_BYTES,
        )?;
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

        // Upsert linked assets first so restored task can re-link them cleanly.
        let mut asset_id_map: HashMap<i64, i64> = HashMap::new();
        if !p.linked_assets.is_empty() {
            let inputs: Vec<safeguard_core::asset::AssetInput> = p
                .linked_assets
                .iter()
                .map(|a| safeguard_core::asset::AssetInput {
                    kind: a.kind,
                    host: a.host.clone(),
                    ip: a.ip.clone().unwrap_or_default(),
                    port: a.port,
                    proto_or_method: a.proto_or_method.clone(),
                    path: a.path.clone(),
                    status_code: a.status_code,
                    title: a.title.clone(),
                    company_id: a.company_id,
                    props: a.props.clone(),
                    category: Some(a.category),
                    triage_status: Some(a.triage_status.clone()),
                    tags: a.tags.clone(),
                })
                .collect();
            if let Ok(res) =
                self.upsert_assets_batch(&inputs, &crate::assets::BatchUpsertOptions::default())
            {
                for (orig, new_id) in p.linked_assets.iter().zip(res.asset_ids) {
                    asset_id_map.insert(orig.id, new_id);
                }
            }
        }

        self.with_writer(|conn| {
            let tx = conn.transaction_with_behavior(rusqlite::TransactionBehavior::Immediate)?;
            tx.execute(
                "INSERT INTO tasks(title, goal, description, status, round_no, max_workers, agent_key, created_at, updated_at, last_active_at)
                 VALUES (?1, ?2, ?3, ?4, ?5, ?6, ?7, ?8, ?8, ?8)",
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

            for &new_aid in asset_id_map.values() {
                tx.execute(
                    "INSERT INTO task_assets(task_id, asset_id) VALUES (?1, ?2) ON CONFLICT DO NOTHING",
                    params![new_task_id, new_aid],
                )?;
            }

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
            let begin_id = tx.last_insert_rowid();

            let mut node_map: HashMap<i64, i64> = HashMap::with_capacity(p.nodes.len());
            for n in &p.nodes {
                if n.kind == safeguard_core::exploration::NodeKind::Begin {
                    node_map.insert(n.id, begin_id);
                    continue;
                }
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
                let mapped_asset = f.asset_id.and_then(|id| asset_id_map.get(&id).copied());
                let dedup = {
                    let mut h = blake3::Hasher::new();
                    h.update(&new_task_id.to_be_bytes());
                    h.update(&mapped_asset.unwrap_or(0).to_be_bytes());
                    h.update(f.vuln_type.trim().to_ascii_lowercase().as_bytes());
                    h.update(&[0]);
                    h.update(f.title.trim().to_ascii_lowercase().as_bytes());
                    h.finalize().as_bytes()[..16].to_vec()
                };
                tx.execute(
                    "INSERT INTO findings(task_id, node_id, asset_id, title, severity, vuln_type, status, summary, evidence_zstd, report_md, dedup_hash, created_at, updated_at)
                     VALUES (?1, ?2, ?3, ?4, ?5, ?6, ?7, ?8, ?9, ?10, ?11, ?12, ?12)",
                    params![
                        new_task_id,
                        mapped_node,
                        mapped_asset,
                        f.title,
                        Severity::as_str(f.severity),
                        f.vuln_type,
                        f.status,
                        f.summary,
                        ev_zstd.as_deref(),
                        f.report_md,
                        dedup,
                        now
                    ],
                )?;
            }

            for act in p.activities.iter().rev() {
                let mapped_node = act.node_id.and_then(|id| node_map.get(&id).copied());
                let detail_bytes = act.detail.as_bytes();
                let (inline, blob_hash): (Option<&str>, Option<Vec<u8>>) =
                    if detail_bytes.len() <= crate::blob::ACTIVITY_INLINE_MAX {
                        (Some(&act.detail), None)
                    } else {
                        let stored = self.blobs.put_tx(&tx, detail_bytes, now)?;
                        (None, Some(stored.hash.to_vec()))
                    };
                let meta_str = if act.meta.is_null() {
                    "{}".to_string()
                } else {
                    serde_json::to_string(&act.meta).unwrap_or_else(|_| "{}".to_string())
                };
                tx.execute(
                    "INSERT INTO activity(
                        task_id, node_id, worker, kind, tool, is_error, summary,
                        detail_inline, detail_blob, input_tokens, output_tokens, cache_read_tokens,
                        span_id, parent_span_id, agent_key, duration_ms, meta_json, created_at
                     ) VALUES (?1, ?2, ?3, ?4, ?5, ?6, ?7, ?8, ?9, ?10, ?11, ?12, ?13, ?14, ?15, ?16, ?17, ?18)",
                    params![
                        new_task_id,
                        mapped_node,
                        act.worker,
                        act.kind,
                        act.tool,
                        if act.is_error { 1 } else { 0 },
                        act.summary,
                        inline,
                        blob_hash.as_deref(),
                        act.input_tokens,
                        act.output_tokens,
                        act.cache_read_tokens,
                        act.span_id,
                        act.parent_span_id,
                        act.agent_key,
                        act.duration_ms as i64,
                        meta_str,
                        act.created_at.max(1)
                    ],
                )?;
            }

            let sql = format!(
                "SELECT {} FROM tasks WHERE id = ?1",
                crate::exploration::TASK_SELECT_COLS
            );
            let task = tx.query_row(&sql, [new_task_id], crate::exploration::scan_task_row)?;
            tx.commit()?;
            Ok(task)
        })
    }
}
