use rusqlite::{OptionalExtension, ToSql, params};
use serde::{Deserialize, Serialize};

use crate::db::Storage;
use crate::error::{Result, StorageError};

#[derive(Debug, Clone, Serialize, Deserialize, Default)]
pub struct VerifiedLootItem {
    #[serde(default)]
    pub finding_id: Option<i64>,
    #[serde(default)]
    pub kind: String,
    #[serde(default)]
    pub title: String,
    #[serde(default)]
    pub target: String,
    #[serde(default)]
    pub secret_plain: String,
    #[serde(default)]
    pub capability: String,
    #[serde(default)]
    pub verify_cmd: String,
    #[serde(default)]
    pub verify_status: String,
    #[serde(default)]
    pub verify_proof: String,
    #[serde(default)]
    pub retested_at: Option<i64>,
    #[serde(default)]
    pub liveness: String,
    #[serde(default)]
    pub value_tier: String,
    #[serde(default)]
    pub domain: String,
    #[serde(default)]
    pub verifier_id: String,
    #[serde(default)]
    pub proof_traffic_id: Option<i64>,
    #[serde(default)]
    pub valuation: serde_json::Value,
    #[serde(default)]
    pub lineage: serde_json::Value,
}

#[derive(Debug, Clone, Serialize, Deserialize)]
pub struct ActionReport {
    pub id: i64,
    pub task_id: Option<i64>,
    pub title: String,
    pub risk_level: String,
    pub status: String,
    pub asset_count: i64,
    pub finding_count: i64,
    pub asset_ids: Vec<i64>,
    #[serde(default)]
    pub loot_items: Vec<VerifiedLootItem>,
    pub what_is_it: String,
    pub what_can_it_do: String,
    pub how_to_use: String,
    pub next_steps: String,
    pub markdown: String,
    pub generated_by: String,
    pub created_at: i64,
    pub updated_at: i64,
}

#[derive(Debug, Clone, Deserialize, Default)]
pub struct NewActionReport {
    pub task_id: Option<i64>,
    pub title: String,
    pub risk_level: String,
    pub asset_count: i64,
    pub finding_count: i64,
    pub asset_ids: Vec<i64>,
    #[serde(default)]
    pub loot_items: Vec<VerifiedLootItem>,
    pub what_is_it: String,
    pub what_can_it_do: String,
    pub how_to_use: String,
    pub next_steps: String,
    pub markdown: String,
    pub generated_by: String,
}

#[derive(Debug, Clone, Default, Serialize)]
pub struct ActionReportCounts {
    pub total: u64,
    pub unread: u64,
    pub read: u64,
    pub archived: u64,
}

#[derive(Debug, Clone, Serialize, Deserialize)]
pub struct EvolutionProposal {
    pub id: i64,
    pub kind: String,
    pub target_key: String,
    pub title: String,
    pub rationale: String,
    pub evidence: serde_json::Value,
    pub before_text: String,
    pub after_text: String,
    pub payload: serde_json::Value,
    pub status: String,
    pub source_task_id: Option<i64>,
    pub created_at: i64,
    pub applied_at: Option<i64>,
}

#[derive(Debug, Clone, Deserialize)]
pub struct NewEvolutionProposal {
    pub kind: String,
    pub target_key: String,
    pub title: String,
    pub rationale: String,
    pub evidence: serde_json::Value,
    pub before_text: String,
    pub after_text: String,
    pub payload: serde_json::Value,
    pub source_task_id: Option<i64>,
}

fn normalize_risk(s: &str) -> &'static str {
    match s.trim().to_ascii_lowercase().as_str() {
        "critical" => "critical",
        "high" => "high",
        "medium" => "medium",
        "low" => "low",
        _ => "info",
    }
}

fn normalize_report_status(s: &str) -> Result<&'static str> {
    match s.trim().to_ascii_lowercase().as_str() {
        "unread" => Ok("unread"),
        "read" => Ok("read"),
        "archived" => Ok("archived"),
        other => Err(StorageError::Core(safeguard_core::CoreError::InvalidInput(
            format!("invalid report status: {other}"),
        ))),
    }
}

fn normalize_evo_kind(s: &str) -> Result<&'static str> {
    match s.trim().to_ascii_lowercase().as_str() {
        "prompt_improve" => Ok("prompt_improve"),
        "script_create" => Ok("script_create"),
        "script_improve" => Ok("script_improve"),
        "script_prune" => Ok("script_prune"),
        "skill_create" => Ok("skill_create"),
        "skill_improve" => Ok("skill_improve"),
        "skill_prune" => Ok("skill_prune"),
        "workflow_tune" => Ok("workflow_tune"),
        "verifier_create" => Ok("verifier_create"),
        "verifier_improve" => Ok("verifier_improve"),
        other => Err(StorageError::Core(safeguard_core::CoreError::InvalidInput(
            format!("invalid evolution proposal kind: {other}"),
        ))),
    }
}

impl Storage {
    pub fn create_action_report(&self, req: &NewActionReport) -> Result<ActionReport> {
        let now = Self::now_ts();
        let title = if req.title.trim().is_empty() {
            "安全分析简报".to_string()
        } else {
            req.title.trim().to_string()
        };
        let risk = normalize_risk(&req.risk_level);
        let asset_ids_json =
            serde_json::to_string(&req.asset_ids).unwrap_or_else(|_| "[]".into());
        let loot_items_json =
            serde_json::to_string(&req.loot_items).unwrap_or_else(|_| "[]".into());
        let gen_by = if req.generated_by.trim().is_empty() {
            "reporter"
        } else {
            req.generated_by.trim()
        };

        self.with_writer(|conn| {
            conn.execute(
                "INSERT INTO action_reports(
                    task_id, title, risk_level, status, asset_count, finding_count,
                    asset_ids_json, what_is_it, what_can_it_do, how_to_use, next_steps,
                    markdown, generated_by, loot_items_json, created_at, updated_at
                 ) VALUES (?1, ?2, ?3, 'unread', ?4, ?5, ?6, ?7, ?8, ?9, ?10, ?11, ?12, ?13, ?14, ?14)",
                params![
                    req.task_id,
                    title,
                    risk,
                    req.asset_count.max(0),
                    req.finding_count.max(0),
                    asset_ids_json,
                    req.what_is_it,
                    req.what_can_it_do,
                    req.how_to_use,
                    req.next_steps,
                    req.markdown,
                    gen_by,
                    loot_items_json,
                    now
                ],
            )?;
            let id = conn.last_insert_rowid();
            conn.query_row(
                "SELECT id, task_id, title, risk_level, status, asset_count, finding_count,
                        asset_ids_json, what_is_it, what_can_it_do, how_to_use, next_steps,
                        markdown, generated_by, loot_items_json, created_at, updated_at
                 FROM action_reports WHERE id = ?1",
                [id],
                scan_report_row,
            )
            .map_err(Into::into)
        })
    }

    pub fn list_action_reports(
        &self,
        status: Option<&str>,
        risk_level: Option<&str>,
        task_id: Option<i64>,
        limit: usize,
    ) -> Result<Vec<ActionReport>> {
        let cap = limit.clamp(1, 200) as i64;
        let mut conds: Vec<String> = Vec::new();
        let mut binds: Vec<Box<dyn ToSql>> = Vec::new();
        if let Some(st) = status.map(str::trim).filter(|s| !s.is_empty()) {
            binds.push(Box::new(st.to_ascii_lowercase()));
            conds.push(format!("status = ?{}", binds.len()));
        }
        if let Some(rl) = risk_level.map(str::trim).filter(|s| !s.is_empty()) {
            binds.push(Box::new(rl.to_ascii_lowercase()));
            conds.push(format!("risk_level = ?{}", binds.len()));
        }
        if let Some(tid) = task_id {
            binds.push(Box::new(tid));
            conds.push(format!("task_id = ?{}", binds.len()));
        }
        let where_clause = if conds.is_empty() {
            String::new()
        } else {
            format!(" WHERE {}", conds.join(" AND "))
        };
        binds.push(Box::new(cap));
        let sql = format!(
            "SELECT id, task_id, title, risk_level, status, asset_count, finding_count,
                    asset_ids_json, what_is_it, what_can_it_do, how_to_use, next_steps,
                    markdown, generated_by, loot_items_json, created_at, updated_at
             FROM action_reports{where_clause} ORDER BY id DESC LIMIT ?{}",
            binds.len()
        );
        self.with_reader(|conn| {
            let mut stmt = conn.prepare(&sql)?;
            let refs: Vec<&dyn ToSql> = binds.iter().map(|b| b.as_ref()).collect();
            let rows = stmt.query_map(refs.as_slice(), scan_report_row)?;
            rows.collect::<std::result::Result<Vec<_>, _>>()
                .map_err(Into::into)
        })
    }

    pub fn get_action_report(&self, id: i64) -> Result<Option<ActionReport>> {
        self.with_reader(|conn| {
            conn.query_row(
                "SELECT id, task_id, title, risk_level, status, asset_count, finding_count,
                        asset_ids_json, what_is_it, what_can_it_do, how_to_use, next_steps,
                        markdown, generated_by, loot_items_json, created_at, updated_at
                 FROM action_reports WHERE id = ?1",
                [id],
                scan_report_row,
            )
            .optional()
            .map_err(Into::into)
        })
    }

    pub fn update_action_report_status(&self, id: i64, status: &str) -> Result<Option<ActionReport>> {
        let clean = normalize_report_status(status)?;
        let now = Self::now_ts();
        self.with_writer(|conn| {
            let n = conn.execute(
                "UPDATE action_reports SET status = ?2, updated_at = ?3 WHERE id = ?1",
                params![id, clean, now],
            )?;
            if n == 0 {
                return Ok(None);
            }
            conn.query_row(
                "SELECT id, task_id, title, risk_level, status, asset_count, finding_count,
                        asset_ids_json, what_is_it, what_can_it_do, how_to_use, next_steps,
                        markdown, generated_by, loot_items_json, created_at, updated_at
                 FROM action_reports WHERE id = ?1",
                [id],
                scan_report_row,
            )
            .optional()
            .map_err(Into::into)
        })
    }

    pub fn delete_action_report(&self, id: i64) -> Result<bool> {
        self.with_writer(|conn| {
            Ok(conn.execute("DELETE FROM action_reports WHERE id = ?1", [id])? > 0)
        })
    }

    pub fn action_report_counts(&self) -> Result<ActionReportCounts> {
        self.with_reader(|conn| {
            let mut out = ActionReportCounts::default();
            let mut stmt =
                conn.prepare_cached("SELECT status, COUNT(*) FROM action_reports GROUP BY status")?;
            let mut rows = stmt.query([])?;
            while let Some(r) = rows.next()? {
                let st: String = r.get(0)?;
                let cnt = r.get::<_, i64>(1)?.max(0) as u64;
                out.total += cnt;
                match st.as_str() {
                    "unread" => out.unread = cnt,
                    "read" => out.read = cnt,
                    "archived" => out.archived = cnt,
                    _ => {}
                }
            }
            Ok(out)
        })
    }

    pub fn create_evolution_proposal(
        &self,
        req: &NewEvolutionProposal,
    ) -> Result<EvolutionProposal> {
        let kind = normalize_evo_kind(&req.kind)?;
        let now = Self::now_ts();
        let ev_json = serde_json::to_string(&req.evidence).unwrap_or_else(|_| "{}".into());
        let p_json = serde_json::to_string(&req.payload).unwrap_or_else(|_| "{}".into());
        self.with_writer(|conn| {
            conn.execute(
                "INSERT INTO evolution_proposals(
                    kind, target_key, title, rationale, evidence_json, before_text, after_text,
                    payload_json, status, source_task_id, created_at
                 ) VALUES (?1, ?2, ?3, ?4, ?5, ?6, ?7, ?8, 'pending', ?9, ?10)",
                params![
                    kind,
                    req.target_key.trim(),
                    req.title.trim(),
                    req.rationale.trim(),
                    ev_json,
                    req.before_text,
                    req.after_text,
                    p_json,
                    req.source_task_id,
                    now
                ],
            )?;
            let id = conn.last_insert_rowid();
            conn.query_row(
                "SELECT id, kind, target_key, title, rationale, evidence_json, before_text, after_text,
                        payload_json, status, source_task_id, created_at, applied_at
                 FROM evolution_proposals WHERE id = ?1",
                [id],
                scan_evo_row,
            )
            .map_err(Into::into)
        })
    }

    pub fn list_evolution_proposals(
        &self,
        status: Option<&str>,
        limit: usize,
    ) -> Result<Vec<EvolutionProposal>> {
        let cap = limit.clamp(1, 200) as i64;
        self.with_reader(|conn| {
            let st_opt = status.map(str::trim).filter(|s| !s.is_empty());
            let mut stmt = if st_opt.is_some() {
                conn.prepare_cached(
                    "SELECT id, kind, target_key, title, rationale, evidence_json, before_text, after_text,
                            payload_json, status, source_task_id, created_at, applied_at
                     FROM evolution_proposals WHERE status = ?1 ORDER BY id DESC LIMIT ?2",
                )?
            } else {
                conn.prepare_cached(
                    "SELECT id, kind, target_key, title, rationale, evidence_json, before_text, after_text,
                            payload_json, status, source_task_id, created_at, applied_at
                     FROM evolution_proposals ORDER BY id DESC LIMIT ?1",
                )?
            };
            let rows = if let Some(st) = st_opt {
                stmt.query_map(params![st, cap], scan_evo_row)?
            } else {
                stmt.query_map(params![cap], scan_evo_row)?
            };
            rows.collect::<std::result::Result<Vec<_>, _>>()
                .map_err(Into::into)
        })
    }

    pub fn get_evolution_proposal(&self, id: i64) -> Result<Option<EvolutionProposal>> {
        self.with_reader(|conn| {
            conn.query_row(
                "SELECT id, kind, target_key, title, rationale, evidence_json, before_text, after_text,
                        payload_json, status, source_task_id, created_at, applied_at
                 FROM evolution_proposals WHERE id = ?1",
                [id],
                scan_evo_row,
            )
            .optional()
            .map_err(Into::into)
        })
    }

    pub fn mark_evolution_proposal_status(
        &self,
        id: i64,
        status: &str,
    ) -> Result<Option<EvolutionProposal>> {
        let clean = match status.trim().to_ascii_lowercase().as_str() {
            "pending" => "pending",
            "applied" => "applied",
            "rejected" => "rejected",
            other => {
                return Err(StorageError::Core(safeguard_core::CoreError::InvalidInput(
                    format!("invalid proposal status: {other}"),
                )));
            }
        };
        let applied_at = if clean == "applied" {
            Some(Self::now_ts())
        } else {
            None
        };
        self.with_writer(|conn| {
            let n = conn.execute(
                "UPDATE evolution_proposals SET status = ?2, applied_at = ?3 WHERE id = ?1",
                params![id, clean, applied_at],
            )?;
            if n == 0 {
                return Ok(None);
            }
            conn.query_row(
                "SELECT id, kind, target_key, title, rationale, evidence_json, before_text, after_text,
                        payload_json, status, source_task_id, created_at, applied_at
                 FROM evolution_proposals WHERE id = ?1",
                [id],
                scan_evo_row,
            )
            .optional()
            .map_err(Into::into)
        })
    }
}

fn scan_report_row(r: &rusqlite::Row<'_>) -> rusqlite::Result<ActionReport> {
    let aids_raw: String = r.get(7)?;
    let asset_ids: Vec<i64> = serde_json::from_str(&aids_raw).unwrap_or_default();
    let loot_raw: String = r.get(14)?;
    let loot_items: Vec<VerifiedLootItem> = serde_json::from_str(&loot_raw).unwrap_or_default();
    Ok(ActionReport {
        id: r.get(0)?,
        task_id: r.get(1)?,
        title: r.get(2)?,
        risk_level: r.get(3)?,
        status: r.get(4)?,
        asset_count: r.get(5)?,
        finding_count: r.get(6)?,
        asset_ids,
        loot_items,
        what_is_it: r.get(8)?,
        what_can_it_do: r.get(9)?,
        how_to_use: r.get(10)?,
        next_steps: r.get(11)?,
        markdown: r.get(12)?,
        generated_by: r.get(13)?,
        created_at: r.get(15)?,
        updated_at: r.get(16)?,
    })
}

fn scan_evo_row(r: &rusqlite::Row<'_>) -> rusqlite::Result<EvolutionProposal> {
    let ev_raw: String = r.get(5)?;
    let pl_raw: String = r.get(8)?;
    Ok(EvolutionProposal {
        id: r.get(0)?,
        kind: r.get(1)?,
        target_key: r.get(2)?,
        title: r.get(3)?,
        rationale: r.get(4)?,
        evidence: serde_json::from_str(&ev_raw).unwrap_or_else(|_| serde_json::json!({})),
        before_text: r.get(6)?,
        after_text: r.get(7)?,
        payload: serde_json::from_str(&pl_raw).unwrap_or_else(|_| serde_json::json!({})),
        status: r.get(9)?,
        source_task_id: r.get(10)?,
        created_at: r.get(11)?,
        applied_at: r.get(12)?,
    })
}
