use std::collections::{HashMap, HashSet};

use rusqlite::{Connection, OptionalExtension, ToSql, params};
use safeguard_core::exploration::Finding;
use safeguard_core::text::truncate_utf8;
use serde::{Deserialize, Serialize};

use crate::db::Storage;
use crate::error::{Result, StorageError};
use crate::exploration::{FINDING_SELECT_COLS, FindingRetest, scan_finding_row, scan_retest_row};

const ACTION_REPORT_SELECT_COLS: &str = "id, task_id, title, risk_level, status, asset_count, finding_count,
    asset_ids_json, what_is_it, what_can_it_do, how_to_use, next_steps,
    markdown, generated_by, loot_items_json, scope_key, revision, change_summary, history_json,
    created_at, updated_at";

fn default_revision() -> i64 {
    1
}

#[derive(Debug, Clone, Serialize, Deserialize, Default)]
pub struct VerifiedLootItem {
    #[serde(default)]
    pub finding_id: Option<i64>,
    #[serde(default)]
    pub source_finding_ids: Vec<i64>,
    #[serde(default)]
    pub kind: String,
    #[serde(default)]
    pub title: String,
    #[serde(default)]
    pub target: String,
    #[serde(default)]
    pub related_targets: Vec<String>,
    #[serde(default)]
    pub secret_plain: String,
    #[serde(default)]
    pub capability: String,
    #[serde(default)]
    pub quota_note: String,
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

#[derive(Debug, Clone, Serialize, Deserialize, Default)]
pub struct ActionReportRevision {
    #[serde(default = "default_revision")]
    pub revision: i64,
    #[serde(default)]
    pub title: String,
    #[serde(default)]
    pub change_summary: String,
    #[serde(default)]
    pub finding_count: i64,
    #[serde(default)]
    pub loot_count: usize,
    #[serde(default)]
    pub updated_at: i64,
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
    #[serde(default)]
    pub scope_key: String,
    #[serde(default = "default_revision")]
    pub revision: i64,
    #[serde(default)]
    pub change_summary: String,
    #[serde(default)]
    pub history: Vec<ActionReportRevision>,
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

fn loot_status_rank(status: &str) -> u8 {
    match status {
        "retest_verified" => 5,
        "limited_usable" => 4,
        "observed_usable" => 3,
        "unverified" => 2,
        "invalid" => 1,
        _ => 0,
    }
}

fn normalized_secret_fingerprint(secret: &str) -> Option<String> {
    let trimmed = secret.trim();
    if trimmed.len() < 12 || trimmed.contains("<REDACTED") || trimmed.contains("****") {
        return None;
    }
    Some(blake3::hash(trimmed.as_bytes()).to_hex()[..16].to_string())
}

fn push_unique_str(vec: &mut Vec<String>, raw: &str, exclude: Option<&str>, cap: usize) {
    let clean = raw.trim();
    if clean.is_empty() || exclude.is_some_and(|ex| ex == clean) {
        return;
    }
    if vec.len() < cap && !vec.iter().any(|x| x == clean) {
        vec.push(clean.to_string());
    }
}

fn merge_loot_entry(dst: &mut VerifiedLootItem, src: &VerifiedLootItem) {
    if let Some(fid) = src.finding_id
        && fid > 0
        && !dst.source_finding_ids.contains(&fid)
    {
        dst.source_finding_ids.push(fid);
    }
    for &fid in &src.source_finding_ids {
        if fid > 0 && !dst.source_finding_ids.contains(&fid) {
            dst.source_finding_ids.push(fid);
        }
    }
    if dst.finding_id.is_none() {
        dst.finding_id = src.finding_id;
    }

    if dst.target.trim().is_empty() && !src.target.trim().is_empty() {
        dst.target = src.target.trim().to_string();
    } else if !src.target.trim().is_empty() {
        push_unique_str(&mut dst.related_targets, &src.target, Some(dst.target.trim()), 64);
    }
    for rt in &src.related_targets {
        push_unique_str(&mut dst.related_targets, rt, Some(dst.target.trim()), 64);
    }

    if dst.secret_plain.trim().is_empty() && !src.secret_plain.trim().is_empty() {
        dst.secret_plain = src.secret_plain.clone();
    }
    if dst.verify_cmd.trim().is_empty() && !src.verify_cmd.trim().is_empty() {
        dst.verify_cmd = src.verify_cmd.clone();
    }
    if dst.quota_note.trim().is_empty() && !src.quota_note.trim().is_empty() {
        dst.quota_note = src.quota_note.clone();
    }
    if src.capability.trim().len() > dst.capability.trim().len() {
        dst.capability = src.capability.clone();
    }
    if src.verify_proof.trim().len() > dst.verify_proof.trim().len() {
        dst.verify_proof = src.verify_proof.clone();
    }
    if loot_status_rank(&src.verify_status) > loot_status_rank(&dst.verify_status) {
        dst.verify_status = src.verify_status.clone();
    }
    if dst.liveness.is_empty() && !src.liveness.is_empty() {
        dst.liveness = src.liveness.clone();
    }
    if dst.value_tier.is_empty() && !src.value_tier.is_empty() {
        dst.value_tier = src.value_tier.clone();
    }
    if dst.domain.is_empty() && !src.domain.is_empty() {
        dst.domain = src.domain.clone();
    }
    if dst.verifier_id.is_empty() && !src.verifier_id.is_empty() {
        dst.verifier_id = src.verifier_id.clone();
    }
    if dst.proof_traffic_id.is_none() {
        dst.proof_traffic_id = src.proof_traffic_id;
    }
    if dst.retested_at.is_none() {
        dst.retested_at = src.retested_at;
    }
    if dst.valuation.is_null() && !src.valuation.is_null() {
        dst.valuation = src.valuation.clone();
    }
    if dst.lineage.is_null() && !src.lineage.is_null() {
        dst.lineage = src.lineage.clone();
    }
}

/// Three-stage deterministic loot deduplication:
/// L1: merge identical `finding_id`
/// L2: merge identical plaintext secret across distinct findings into `source_finding_ids` & `related_targets`
pub fn dedup_and_group_loot_items(items: &[VerifiedLootItem]) -> Vec<VerifiedLootItem> {
    let mut by_fid_idx: HashMap<i64, usize> = HashMap::new();
    let mut pass1: Vec<VerifiedLootItem> = Vec::with_capacity(items.len());
    for raw in items {
        let mut item = raw.clone();
        if let Some(fid) = item.finding_id
            && fid > 0
            && !item.source_finding_ids.contains(&fid)
        {
            item.source_finding_ids.insert(0, fid);
        }
        if let Some(fid) = item.finding_id
            && fid > 0
            && let Some(&idx) = by_fid_idx.get(&fid)
        {
            merge_loot_entry(&mut pass1[idx], &item);
            continue;
        }
        if let Some(fid) = item.finding_id
            && fid > 0
        {
            by_fid_idx.insert(fid, pass1.len());
        }
        pass1.push(item);
    }

    let mut by_secret_idx: HashMap<String, usize> = HashMap::new();
    let mut pass2: Vec<VerifiedLootItem> = Vec::with_capacity(pass1.len());
    for item in pass1 {
        if let Some(fp) = normalized_secret_fingerprint(&item.secret_plain) {
            if let Some(&idx) = by_secret_idx.get(&fp) {
                merge_loot_entry(&mut pass2[idx], &item);
                continue;
            }
            by_secret_idx.insert(fp, pass2.len());
        }
        pass2.push(item);
    }

    pass2.sort_by(|a, b| {
        let a_inv = a.verify_status == "invalid";
        let b_inv = b.verify_status == "invalid";
        a_inv.cmp(&b_inv)
    });
    pass2
}

pub fn derive_report_scope_key(
    task_id: Option<i64>,
    asset_ids: &[i64],
    loot_items: &[VerifiedLootItem],
    title: &str,
    explicit: Option<&str>,
) -> String {
    if let Some(exp) = explicit.map(str::trim).filter(|s| !s.is_empty()) {
        return exp.to_string();
    }
    if let Some(tid) = task_id
        && tid > 0
    {
        return format!("task:{tid}");
    }
    let mut fids: Vec<i64> = loot_items
        .iter()
        .flat_map(|it| {
            it.finding_id
                .into_iter()
                .chain(it.source_finding_ids.iter().copied())
        })
        .filter(|&id| id > 0)
        .collect();
    fids.sort_unstable();
    fids.dedup();
    if !fids.is_empty() {
        let joined = fids
            .iter()
            .map(|id| id.to_string())
            .collect::<Vec<_>>()
            .join(",");
        if fids.len() <= 8 {
            return format!("topic:f:{joined}");
        }
        return format!("topic:f:{}", &blake3::hash(joined.as_bytes()).to_hex()[..12]);
    }
    if !asset_ids.is_empty() {
        let mut sorted = asset_ids.to_vec();
        sorted.sort_unstable();
        sorted.dedup();
        let joined = sorted
            .iter()
            .map(|id| id.to_string())
            .collect::<Vec<_>>()
            .join(",");
        return format!("topic:a:{}", &blake3::hash(joined.as_bytes()).to_hex()[..12]);
    }
    let clean_title = title.trim().to_ascii_lowercase();
    format!("topic:t:{}", &blake3::hash(clean_title.as_bytes()).to_hex()[..12])
}

fn format_quota_note(val: &serde_json::Value) -> String {
    let Some(obj) = val.as_object() else {
        return String::new();
    };
    let mut parts: Vec<String> = Vec::new();
    if let Some(q) = obj
        .get("quota_summary")
        .or_else(|| obj.get("quota"))
        .or_else(|| obj.get("rate_limit"))
        .and_then(|v| v.as_str())
        .map(str::trim)
        .filter(|s| !s.is_empty())
    {
        parts.push(truncate_utf8(q, 80).to_string());
    }
    if let Some(usd) = obj
        .get("balance_usd")
        .or_else(|| obj.get("remaining_usd"))
        .or_else(|| obj.get("credits_usd"))
        .and_then(|v| v.as_f64())
    {
        parts.push(format!("余额 ${usd:.2}"));
    } else if let Some(cny) = obj
        .get("balance_cny")
        .or_else(|| obj.get("cny_balance"))
        .and_then(|v| v.as_f64())
    {
        parts.push(format!("余额 ¥{cny:.2}"));
    }
    if let Some(mc) = obj
        .get("model_count")
        .and_then(|v| v.as_i64())
        .filter(|&n| n > 0)
    {
        parts.push(format!("{mc} 模型"));
    }
    if let Some(rc) = obj
        .get("related_resources_count")
        .and_then(|v| v.as_i64())
        .filter(|&n| n > 0)
    {
        parts.push(format!("{rc} 关联资源"));
    }
    parts.join(" · ")
}

fn compute_loot_verify_status(f: &Finding, rt: Option<&FindingRetest>) -> String {
    if matches!(f.status.as_str(), "fixed" | "false_positive" | "ignored")
        || f.stage == "archived_dead"
        || matches!(f.liveness.as_str(), "revoked" | "exhausted")
        || rt.is_some_and(|r| r.status == "completed" && r.verdict == "fixed")
    {
        "invalid".to_string()
    } else if f.liveness == "limited" {
        "limited_usable".to_string()
    } else if f.liveness == "live"
        || rt.is_some_and(|r| r.status == "completed" && r.verdict == "reproducible")
    {
        "retest_verified".to_string()
    } else if f.status == "confirmed" {
        "observed_usable".to_string()
    } else {
        "unverified".to_string()
    }
}

fn hydrate_action_reports_conn(conn: &Connection, reports: &mut [ActionReport]) -> Result<()> {
    let mut fids: Vec<i64> = Vec::new();
    for rpt in reports.iter() {
        for it in &rpt.loot_items {
            if let Some(fid) = it.finding_id
                && fid > 0
                && !fids.contains(&fid)
            {
                fids.push(fid);
            }
            for &sfid in &it.source_finding_ids {
                if sfid > 0 && !fids.contains(&sfid) {
                    fids.push(sfid);
                }
            }
        }
    }
    if fids.is_empty() {
        return Ok(());
    }
    fids.truncate(200);
    let placeholders = (1..=fids.len())
        .map(|i| format!("?{i}"))
        .collect::<Vec<_>>()
        .join(", ");
    let binds: Vec<rusqlite::types::Value> =
        fids.iter().map(|&id| rusqlite::types::Value::Integer(id)).collect();

    let f_sql = format!("SELECT {FINDING_SELECT_COLS} FROM findings WHERE id IN ({placeholders})");
    let mut f_stmt = conn.prepare(&f_sql)?;
    let f_rows = f_stmt.query_map(rusqlite::params_from_iter(binds.iter()), scan_finding_row)?;
    let mut finding_map: HashMap<i64, Finding> = HashMap::new();
    for row in f_rows {
        let f = row?;
        finding_map.insert(f.id, f);
    }

    let rt_sql = format!(
        "SELECT id, finding_id, status, verdict, note, summary, evidence_zstd, created_at, completed_at
         FROM finding_retests
         WHERE finding_id IN ({placeholders})
           AND id IN (SELECT MAX(id) FROM finding_retests WHERE finding_id IN ({placeholders}) GROUP BY finding_id)"
    );
    let mut rt_stmt = conn.prepare(&rt_sql)?;
    let rt_rows = rt_stmt.query_map(rusqlite::params_from_iter(binds.iter()), scan_retest_row)?;
    let mut retest_map: HashMap<i64, FindingRetest> = HashMap::new();
    for row in rt_rows {
        let rt = row?;
        retest_map.insert(rt.finding_id, rt);
    }

    for rpt in reports.iter_mut() {
        for it in &mut rpt.loot_items {
            let primary_fid = it
                .finding_id
                .or_else(|| it.source_finding_ids.first().copied());
            let Some(fid) = primary_fid else {
                continue;
            };
            let Some(f) = finding_map.get(&fid) else {
                continue;
            };
            let rt = retest_map.get(&fid);
            it.verify_status = compute_loot_verify_status(f, rt);
            it.liveness = f.liveness.clone();
            it.value_tier = f.value_tier.clone();
            it.domain = f.domain.clone();
            if !f.verifier_id.trim().is_empty() {
                it.verifier_id = f.verifier_id.clone();
            }
            if f.proof_traffic_id.is_some() {
                it.proof_traffic_id = f.proof_traffic_id;
            }
            if !f.valuation.is_null() {
                it.valuation = f.valuation.clone();
                let qn = format_quota_note(&f.valuation);
                if !qn.is_empty() {
                    it.quota_note = qn;
                }
                if let Some(cap) = f
                    .valuation
                    .get("capability_summary")
                    .and_then(|v| v.as_str())
                    .map(str::trim)
                    .filter(|s| !s.is_empty())
                {
                    it.capability = cap.to_string();
                }
                if let Some(arr) = f.valuation.get("related_resources").and_then(|v| v.as_array()) {
                    for x in arr {
                        if let Some(s) = x.as_str() {
                            push_unique_str(&mut it.related_targets, s, Some(it.target.trim()), 64);
                        }
                    }
                }
            }
            if !f.lineage.is_null() {
                it.lineage = f.lineage.clone();
            }
            it.retested_at = f
                .verified_at
                .or_else(|| rt.and_then(|r| r.completed_at.or(Some(r.created_at))));
            if let Some(vp) = f
                .evidence
                .get("verify_proof")
                .and_then(|v| v.as_str())
                .map(str::trim)
                .filter(|s| !s.is_empty())
                && vp.len() >= it.verify_proof.len()
            {
                it.verify_proof = vp.to_string();
            }
            if let Some(vc) = f
                .evidence
                .get("verify_cmd")
                .and_then(|v| v.as_str())
                .map(str::trim)
                .filter(|s| !s.is_empty())
                && it.verify_cmd.trim().is_empty()
            {
                it.verify_cmd = vc.to_string();
            }
        }
        rpt.loot_items = dedup_and_group_loot_items(&rpt.loot_items);
    }
    Ok(())
}

/// Consolidates pre-existing duplicate action_reports (one canonical Living Briefing per scope_key).
pub fn consolidate_duplicate_action_reports(conn: &Connection) -> Result<()> {
    struct RawRpt {
        id: i64,
        task_id: Option<i64>,
        title: String,
        finding_count: i64,
        asset_ids: Vec<i64>,
        loot_items: Vec<VerifiedLootItem>,
        scope_key: String,
        revision: i64,
        change_summary: String,
        history: Vec<ActionReportRevision>,
        updated_at: i64,
    }

    let rows = {
        let mut stmt = conn.prepare(
            "SELECT id, task_id, title, finding_count, asset_ids_json, loot_items_json,
                    scope_key, revision, change_summary, history_json, updated_at
             FROM action_reports ORDER BY id ASC",
        )?;
        let mapped = stmt.query_map([], |r| {
            let aids: Vec<i64> =
                serde_json::from_str(&r.get::<_, String>(4)?).unwrap_or_default();
            let loot: Vec<VerifiedLootItem> =
                serde_json::from_str(&r.get::<_, String>(5)?).unwrap_or_default();
            let hist: Vec<ActionReportRevision> =
                serde_json::from_str(&r.get::<_, String>(9)?).unwrap_or_default();
            Ok(RawRpt {
                id: r.get(0)?,
                task_id: r.get(1)?,
                title: r.get(2)?,
                finding_count: r.get(3)?,
                asset_ids: aids,
                loot_items: loot,
                scope_key: r.get(6)?,
                revision: r.get(7)?,
                change_summary: r.get(8)?,
                history: hist,
                updated_at: r.get(10)?,
            })
        })?;
        mapped.collect::<std::result::Result<Vec<_>, _>>()?
    };

    if rows.is_empty() {
        return Ok(());
    }

    let mut by_scope: HashMap<String, Vec<RawRpt>> = HashMap::new();
    for mut row in rows {
        let eff_scope = if row.scope_key.trim().is_empty() {
            derive_report_scope_key(
                row.task_id,
                &row.asset_ids,
                &row.loot_items,
                &row.title,
                None,
            )
        } else {
            row.scope_key.trim().to_string()
        };
        if row.scope_key != eff_scope {
            conn.execute(
                "UPDATE action_reports SET scope_key = ?2 WHERE id = ?1",
                params![row.id, eff_scope],
            )?;
            row.scope_key = eff_scope.clone();
        }
        by_scope.entry(eff_scope).or_default().push(row);
    }

    for (scope, mut group) in by_scope {
        let needs_dedup = group.len() > 1
            || group.iter().any(|r| {
                let deduped = dedup_and_group_loot_items(&r.loot_items);
                deduped.len() < r.loot_items.len()
            });
        if !needs_dedup {
            continue;
        }
        let canonical = group.pop().expect("non-empty group");
        let deduped_loot = dedup_and_group_loot_items(&canonical.loot_items);
        let deduped_json = serde_json::to_string(&deduped_loot).unwrap_or_else(|_| "[]".into());
        let mut hist = canonical.history;
        for (idx, old) in group.iter().enumerate() {
            let rev_num = (idx as i64) + 1;
            if !hist.iter().any(|h| h.revision == rev_num) {
                hist.push(ActionReportRevision {
                    revision: rev_num,
                    title: old.title.clone(),
                    change_summary: if old.change_summary.is_empty() {
                        format!("历史快照 #{}", old.id)
                    } else {
                        old.change_summary.clone()
                    },
                    finding_count: old.finding_count,
                    loot_count: old.loot_items.len(),
                    updated_at: old.updated_at,
                });
            }
        }
        hist.sort_by_key(|h| h.revision);
        if hist.len() > 10 {
            let drain_n = hist.len() - 10;
            hist.drain(..drain_n);
        }
        let total_revs = canonical.revision.max((group.len() as i64) + 1);
        let merged_summary = if !canonical.change_summary.trim().is_empty() {
            canonical.change_summary
        } else if !group.is_empty() {
            format!(
                "已自动归并 {} 份历史重复简报为单一活体主简报（v{}）",
                group.len() + 1,
                total_revs
            )
        } else {
            format!("已去重整理 {} 项战利品条目", deduped_loot.len())
        };
        let hist_json = serde_json::to_string(&hist).unwrap_or_else(|_| "[]".into());
        conn.execute(
            "UPDATE action_reports
             SET loot_items_json = ?2, scope_key = ?3, revision = ?4, change_summary = ?5, history_json = ?6
             WHERE id = ?1",
            params![canonical.id, deduped_json, scope, total_revs, merged_summary, hist_json],
        )?;
        conn.execute(
            "DELETE FROM action_reports WHERE scope_key = ?1 AND id != ?2",
            params![scope, canonical.id],
        )?;
    }

    Ok(())
}

impl Storage {
    pub fn create_action_report(&self, req: &NewActionReport) -> Result<ActionReport> {
        self.upsert_action_report(req, None, None)
    }

    pub fn upsert_action_report(
        &self,
        req: &NewActionReport,
        explicit_scope_key: Option<&str>,
        explicit_change_summary: Option<&str>,
    ) -> Result<ActionReport> {
        let now = Self::now_ts();
        let title = if req.title.trim().is_empty() {
            "安全分析简报".to_string()
        } else {
            req.title.trim().to_string()
        };
        let risk = normalize_risk(&req.risk_level);
        let deduped_loot = dedup_and_group_loot_items(&req.loot_items);
        let scope_key = derive_report_scope_key(
            req.task_id,
            &req.asset_ids,
            &deduped_loot,
            &title,
            explicit_scope_key,
        );
        let asset_ids_json =
            serde_json::to_string(&req.asset_ids).unwrap_or_else(|_| "[]".into());
        let loot_items_json =
            serde_json::to_string(&deduped_loot).unwrap_or_else(|_| "[]".into());
        let gen_by = if req.generated_by.trim().is_empty() {
            "reporter"
        } else {
            req.generated_by.trim()
        };

        self.with_writer(|conn| {
            let tx = conn.transaction()?;
            let existing: Option<ActionReport> = tx
                .query_row(
                    &format!("SELECT {ACTION_REPORT_SELECT_COLS} FROM action_reports WHERE scope_key = ?1 ORDER BY id DESC LIMIT 1"),
                    [&scope_key],
                    scan_report_row,
                )
                .optional()?;

            let report_id = if let Some(prev) = existing {
                let prev_fids: HashSet<i64> = prev
                    .loot_items
                    .iter()
                    .filter_map(|x| x.finding_id)
                    .collect();
                let new_fids: HashSet<i64> = deduped_loot
                    .iter()
                    .filter_map(|x| x.finding_id)
                    .collect();
                let added_cnt = new_fids.difference(&prev_fids).count();
                let prev_statuses: HashMap<i64, &str> = prev
                    .loot_items
                    .iter()
                    .filter_map(|x| x.finding_id.map(|fid| (fid, x.verify_status.as_str())))
                    .collect();
                let changed_cnt = deduped_loot
                    .iter()
                    .filter(|x| {
                        x.finding_id.is_some_and(|fid| {
                            prev_statuses
                                .get(&fid)
                                .is_some_and(|st| *st != x.verify_status)
                        })
                    })
                    .count();
                let material_diff = added_cnt > 0
                    || changed_cnt > 0
                    || prev.loot_items.len() != deduped_loot.len();
                let eff_change = explicit_change_summary
                    .map(str::trim)
                    .filter(|s| !s.is_empty())
                    .map(str::to_string)
                    .unwrap_or_else(|| {
                        if added_cnt > 0 || changed_cnt > 0 {
                            format!(
                                "v{} 自动同步：新增 {} 项战利品，状态更新 {} 项",
                                prev.revision + 1,
                                added_cnt,
                                changed_cnt
                            )
                        } else {
                            format!("v{} 刷新同步（{} 项战利品）", prev.revision + 1, deduped_loot.len())
                        }
                    });
                let new_rev = prev.revision + 1;
                let mut history = prev.history;
                history.push(ActionReportRevision {
                    revision: prev.revision,
                    title: prev.title.clone(),
                    change_summary: prev.change_summary.clone(),
                    finding_count: prev.finding_count,
                    loot_count: prev.loot_items.len(),
                    updated_at: prev.updated_at,
                });
                if history.len() > 10 {
                    let drain_n = history.len() - 10;
                    history.drain(..drain_n);
                }
                let history_json = serde_json::to_string(&history).unwrap_or_else(|_| "[]".into());
                let new_status = if explicit_change_summary.is_some_and(|s| !s.trim().is_empty())
                    || material_diff
                    || prev.status == "unread"
                {
                    "unread"
                } else {
                    prev.status.as_str()
                };

                tx.execute(
                    "UPDATE action_reports SET
                        task_id = COALESCE(?2, task_id),
                        title = ?3,
                        risk_level = ?4,
                        status = ?5,
                        asset_count = ?6,
                        finding_count = ?7,
                        asset_ids_json = ?8,
                        what_is_it = ?9,
                        what_can_it_do = ?10,
                        how_to_use = ?11,
                        next_steps = ?12,
                        markdown = ?13,
                        generated_by = ?14,
                        loot_items_json = ?15,
                        revision = ?16,
                        change_summary = ?17,
                        history_json = ?18,
                        updated_at = ?19
                     WHERE id = ?1",
                    params![
                        prev.id,
                        req.task_id,
                        title,
                        risk,
                        new_status,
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
                        new_rev,
                        eff_change,
                        history_json,
                        now
                    ],
                )?;
                tx.execute(
                    "DELETE FROM action_reports WHERE scope_key = ?1 AND id != ?2",
                    params![scope_key, prev.id],
                )?;
                prev.id
            } else {
                let eff_change = explicit_change_summary
                    .map(str::trim)
                    .filter(|s| !s.is_empty())
                    .map(str::to_string)
                    .unwrap_or_default();
                tx.execute(
                    "INSERT INTO action_reports(
                        task_id, title, risk_level, status, asset_count, finding_count,
                        asset_ids_json, what_is_it, what_can_it_do, how_to_use, next_steps,
                        markdown, generated_by, loot_items_json, scope_key, revision,
                        change_summary, history_json, created_at, updated_at
                     ) VALUES (?1, ?2, ?3, 'unread', ?4, ?5, ?6, ?7, ?8, ?9, ?10, ?11, ?12, ?13, ?14, 1, ?15, '[]', ?16, ?16)",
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
                        scope_key,
                        eff_change,
                        now
                    ],
                )?;
                tx.last_insert_rowid()
            };

            let mut rpt = tx.query_row(
                &format!("SELECT {ACTION_REPORT_SELECT_COLS} FROM action_reports WHERE id = ?1"),
                [report_id],
                scan_report_row,
            )?;
            hydrate_action_reports_conn(&tx, std::slice::from_mut(&mut rpt))?;
            let hydrated_json =
                serde_json::to_string(&rpt.loot_items).unwrap_or_else(|_| "[]".into());
            tx.execute(
                "UPDATE action_reports SET loot_items_json = ?2 WHERE id = ?1",
                params![rpt.id, hydrated_json],
            )?;
            tx.commit()?;
            Ok(rpt)
        })
    }

    pub fn save_action_report_markdown(&self, id: i64, markdown: &str) -> Result<bool> {
        self.with_writer(|conn| {
            Ok(conn.execute(
                "UPDATE action_reports SET markdown = ?2 WHERE id = ?1",
                params![id, markdown],
            )? > 0)
        })
    }

    pub fn sync_finding_into_action_report(
        &self,
        finding_id: i64,
        preferred_report_id: Option<i64>,
        change_note: Option<&str>,
        capability_override: Option<&str>,
        verify_proof_override: Option<&str>,
        verify_cmd_override: Option<&str>,
    ) -> Result<Option<ActionReport>> {
        let now = Self::now_ts();
        self.with_writer(|conn| {
            let tx = conn.transaction()?;
            let finding: Option<Finding> = tx
                .query_row(
                    &format!("SELECT {FINDING_SELECT_COLS} FROM findings WHERE id = ?1"),
                    [finding_id],
                    scan_finding_row,
                )
                .optional()?;
            let Some(finding) = finding else {
                return Ok(None);
            };

            let mut target_report: Option<ActionReport> = if let Some(rid) = preferred_report_id {
                tx.query_row(
                    &format!("SELECT {ACTION_REPORT_SELECT_COLS} FROM action_reports WHERE id = ?1"),
                    [rid],
                    scan_report_row,
                )
                .optional()?
            } else {
                None
            };
            if target_report.is_none()
                && let Some(tid) = finding.task_id
            {
                let scope = format!("task:{tid}");
                target_report = tx
                    .query_row(
                        &format!("SELECT {ACTION_REPORT_SELECT_COLS} FROM action_reports WHERE scope_key = ?1 OR task_id = ?2 ORDER BY id DESC LIMIT 1"),
                        params![scope, tid],
                        scan_report_row,
                    )
                    .optional()?;
            }
            if target_report.is_none() {
                let mut stmt = tx.prepare(
                    &format!("SELECT {ACTION_REPORT_SELECT_COLS} FROM action_reports ORDER BY id DESC LIMIT 40"),
                )?;
                let all_recent = stmt
                    .query_map([], scan_report_row)?
                    .collect::<std::result::Result<Vec<_>, _>>()?;
                target_report = all_recent.into_iter().find(|r| {
                    r.loot_items.iter().any(|it| {
                        it.finding_id == Some(finding_id)
                            || it.source_finding_ids.contains(&finding_id)
                    })
                });
            }

            let Some(prev) = target_report else {
                return Ok(None);
            };

            let mut loot_items = prev.loot_items.clone();
            let mut found_idx = loot_items.iter().position(|it| {
                it.finding_id == Some(finding_id) || it.source_finding_ids.contains(&finding_id)
            });
            if found_idx.is_none()
                && matches!(finding.liveness.as_str(), "live" | "limited")
            {
                loot_items.push(VerifiedLootItem {
                    finding_id: Some(finding.id),
                    source_finding_ids: vec![finding.id],
                    kind: if finding.vuln_type.trim().is_empty() {
                        "other".into()
                    } else {
                        finding.vuln_type.clone()
                    },
                    title: finding.title.clone(),
                    target: finding
                        .evidence
                        .get("target")
                        .or_else(|| finding.evidence.get("url"))
                        .and_then(|v| v.as_str())
                        .unwrap_or("")
                        .to_string(),
                    secret_plain: finding
                        .evidence
                        .get("secret_plain")
                        .and_then(|v| v.as_str())
                        .unwrap_or("")
                        .to_string(),
                    capability: truncate_utf8(&finding.summary, 280).to_string(),
                    verify_cmd: finding
                        .evidence
                        .get("verify_cmd")
                        .and_then(|v| v.as_str())
                        .unwrap_or("")
                        .to_string(),
                    verify_proof: finding
                        .evidence
                        .get("verify_proof")
                        .and_then(|v| v.as_str())
                        .unwrap_or("")
                        .to_string(),
                    ..Default::default()
                });
                found_idx = Some(loot_items.len() - 1);
            }

            if let Some(idx) = found_idx {
                let it = &mut loot_items[idx];
                if let Some(cap) = capability_override.map(str::trim).filter(|s| !s.is_empty()) {
                    it.capability = cap.to_string();
                }
                if let Some(vp) = verify_proof_override.map(str::trim).filter(|s| !s.is_empty()) {
                    it.verify_proof = vp.to_string();
                }
                if let Some(vc) = verify_cmd_override.map(str::trim).filter(|s| !s.is_empty()) {
                    it.verify_cmd = vc.to_string();
                }
            }

            let mut updated_rpt = prev.clone();
            updated_rpt.loot_items = dedup_and_group_loot_items(&loot_items);
            hydrate_action_reports_conn(&tx, std::slice::from_mut(&mut updated_rpt))?;

            let new_rev = prev.revision + 1;
            let eff_change = change_note
                .map(str::trim)
                .filter(|s| !s.is_empty())
                .map(str::to_string)
                .unwrap_or_else(|| {
                    format!(
                        "同步战果 #{} 最新状态：{} / {}",
                        finding.id, finding.liveness, finding.value_tier
                    )
                });
            let mut history = prev.history;
            history.push(ActionReportRevision {
                revision: prev.revision,
                title: prev.title.clone(),
                change_summary: prev.change_summary.clone(),
                finding_count: prev.finding_count,
                loot_count: prev.loot_items.len(),
                updated_at: prev.updated_at,
            });
            if history.len() > 10 {
                let drain_n = history.len() - 10;
                history.drain(..drain_n);
            }

            let loot_json =
                serde_json::to_string(&updated_rpt.loot_items).unwrap_or_else(|_| "[]".into());
            let hist_json = serde_json::to_string(&history).unwrap_or_else(|_| "[]".into());
            tx.execute(
                "UPDATE action_reports SET
                    status = 'unread',
                    loot_items_json = ?2,
                    revision = ?3,
                    change_summary = ?4,
                    history_json = ?5,
                    updated_at = ?6
                 WHERE id = ?1",
                params![prev.id, loot_json, new_rev, eff_change, hist_json, now],
            )?;
            let mut final_rpt = tx.query_row(
                &format!("SELECT {ACTION_REPORT_SELECT_COLS} FROM action_reports WHERE id = ?1"),
                [prev.id],
                scan_report_row,
            )?;
            hydrate_action_reports_conn(&tx, std::slice::from_mut(&mut final_rpt))?;
            tx.commit()?;
            Ok(Some(final_rpt))
        })
    }

    pub fn sync_action_report_now(
        &self,
        id: i64,
        change_note: Option<&str>,
    ) -> Result<Option<ActionReport>> {
        let now = Self::now_ts();
        self.with_writer(|conn| {
            let tx = conn.transaction()?;
            let prev: Option<ActionReport> = tx
                .query_row(
                    &format!("SELECT {ACTION_REPORT_SELECT_COLS} FROM action_reports WHERE id = ?1"),
                    [id],
                    scan_report_row,
                )
                .optional()?;
            let Some(prev) = prev else {
                return Ok(None);
            };
            let prev_json = serde_json::to_string(&prev.loot_items).unwrap_or_default();
            let mut hydrated = prev.clone();
            hydrated.loot_items = dedup_and_group_loot_items(&hydrated.loot_items);
            hydrate_action_reports_conn(&tx, std::slice::from_mut(&mut hydrated))?;
            let next_json = serde_json::to_string(&hydrated.loot_items).unwrap_or_default();
            let changed = prev_json != next_json
                || change_note.is_some_and(|s| !s.trim().is_empty());

            if changed {
                let new_rev = prev.revision + 1;
                let eff_change = change_note
                    .map(str::trim)
                    .filter(|s| !s.is_empty())
                    .map(str::to_string)
                    .unwrap_or_else(|| format!("v{new_rev} 与战果库最新复测状态对齐"));
                let mut history = prev.history;
                history.push(ActionReportRevision {
                    revision: prev.revision,
                    title: prev.title.clone(),
                    change_summary: prev.change_summary.clone(),
                    finding_count: prev.finding_count,
                    loot_count: prev.loot_items.len(),
                    updated_at: prev.updated_at,
                });
                if history.len() > 10 {
                    let drain_n = history.len() - 10;
                    history.drain(..drain_n);
                }
                let hist_json = serde_json::to_string(&history).unwrap_or_else(|_| "[]".into());
                tx.execute(
                    "UPDATE action_reports SET
                        loot_items_json = ?2,
                        revision = ?3,
                        change_summary = ?4,
                        history_json = ?5,
                        updated_at = ?6
                     WHERE id = ?1",
                    params![id, next_json, new_rev, eff_change, hist_json, now],
                )?;
                hydrated.revision = new_rev;
                hydrated.change_summary = eff_change;
                hydrated.history = history;
                hydrated.updated_at = now;
            }
            tx.commit()?;
            Ok(Some(hydrated))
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
            "SELECT {ACTION_REPORT_SELECT_COLS}
             FROM action_reports{where_clause} ORDER BY updated_at DESC, id DESC LIMIT ?{}",
            binds.len()
        );
        self.with_reader(|conn| {
            let mut stmt = conn.prepare(&sql)?;
            let refs: Vec<&dyn ToSql> = binds.iter().map(|b| b.as_ref()).collect();
            let rows = stmt.query_map(refs.as_slice(), scan_report_row)?;
            let mut items = rows.collect::<std::result::Result<Vec<_>, _>>()?;
            hydrate_action_reports_conn(conn, &mut items)?;
            Ok(items)
        })
    }

    pub fn get_action_report(&self, id: i64) -> Result<Option<ActionReport>> {
        self.with_reader(|conn| {
            let mut opt = conn
                .query_row(
                    &format!("SELECT {ACTION_REPORT_SELECT_COLS} FROM action_reports WHERE id = ?1"),
                    [id],
                    scan_report_row,
                )
                .optional()?;
            if let Some(ref mut rpt) = opt {
                hydrate_action_reports_conn(conn, std::slice::from_mut(rpt))?;
            }
            Ok(opt)
        })
    }

    pub fn update_action_report_status(&self, id: i64, status: &str) -> Result<Option<ActionReport>> {
        let clean = normalize_report_status(status)?;
        self.with_writer(|conn| {
            let n = conn.execute(
                "UPDATE action_reports SET status = ?2 WHERE id = ?1",
                params![id, clean],
            )?;
            if n == 0 {
                return Ok(None);
            }
            let mut opt = conn
                .query_row(
                    &format!("SELECT {ACTION_REPORT_SELECT_COLS} FROM action_reports WHERE id = ?1"),
                    [id],
                    scan_report_row,
                )
                .optional()?;
            if let Some(ref mut rpt) = opt {
                hydrate_action_reports_conn(conn, std::slice::from_mut(rpt))?;
            }
            Ok(opt)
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
    let hist_raw: String = r.get(18).unwrap_or_else(|_| "[]".into());
    let history: Vec<ActionReportRevision> = serde_json::from_str(&hist_raw).unwrap_or_default();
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
        scope_key: r.get(15).unwrap_or_default(),
        revision: r.get(16).unwrap_or(1).max(1),
        change_summary: r.get(17).unwrap_or_default(),
        history,
        created_at: r.get(19)?,
        updated_at: r.get(20)?,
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
