use rusqlite::{OptionalExtension, params};
use safeguard_core::exploration::{
    Finding, FindingLiveness, FindingStage, Severity, ValueTier,
};
use safeguard_core::skills::normalize_domain;
use safeguard_core::text::finding_dedup_hash;
use serde::{Deserialize, Serialize};

use crate::blob::compress_inline;
use crate::db::Storage;
use crate::error::{Result, StorageError};
use crate::exploration::{FINDING_SELECT_COLS, scan_finding_row};

#[derive(Debug, Clone, Serialize, Deserialize)]
pub struct VerifierRecord {
    pub id: String,
    pub name: String,
    pub domain: String,
    pub description: String,
    pub kind: String,
    pub enabled: bool,
    pub yaml_body: String,
    pub source: String,
    pub run_count: i64,
    pub live_count: i64,
    pub dead_count: i64,
    pub avg_latency_ms: i64,
    pub last_run_at: i64,
    pub created_at: i64,
    pub updated_at: i64,
}

#[derive(Debug, Clone, Default, Serialize, Deserialize)]
pub struct SaveVerifierInput {
    pub id: String,
    pub name: String,
    pub domain: String,
    pub description: String,
    pub kind: String,
    pub enabled: bool,
    pub yaml_body: String,
    pub source: String,
}

#[derive(Debug, Clone, Serialize, Deserialize)]
pub struct EvolutionSignal {
    pub id: i64,
    pub domain: String,
    pub signal_kind: String,
    pub signature: String,
    pub title: String,
    pub detail: String,
    pub suggested_direction: String,
    pub sample_task_id: Option<i64>,
    pub sample_finding_id: Option<i64>,
    pub evidence: serde_json::Value,
    pub hit_count: i64,
    pub est_tokens_savable: i64,
    pub status: String,
    pub linked_proposal_id: Option<i64>,
    pub first_seen: i64,
    pub last_seen: i64,
}

#[derive(Debug, Clone, Default, Serialize, Deserialize)]
pub struct NewEvolutionSignal {
    pub domain: String,
    pub signal_kind: String,
    pub signature: String,
    pub title: String,
    pub detail: String,
    pub suggested_direction: String,
    pub sample_task_id: Option<i64>,
    pub sample_finding_id: Option<i64>,
    pub evidence: serde_json::Value,
    pub est_tokens_savable: i64,
    pub linked_proposal_id: Option<i64>,
}

#[derive(Debug, Clone, Default, Serialize, Deserialize)]
pub struct DomainRadarStat {
    pub domain: String,
    pub open_signals: i64,
    pub total_hits: i64,
    pub est_tokens_savable: i64,
}

#[derive(Debug, Clone, Default, Serialize, Deserialize)]
pub struct EvolutionRadarSummary {
    pub open_signals: i64,
    pub total_hits: i64,
    pub total_savable_tokens: i64,
    pub pending_verifier_proposals: i64,
    pub by_domain: Vec<DomainRadarStat>,
    pub top_signals: Vec<EvolutionSignal>,
}

#[derive(Debug, Clone, Default, Serialize, Deserialize)]
pub struct FunnelStats {
    pub total: i64,
    pub candidate: i64,
    pub verifying: i64,
    pub verified: i64,
    pub reported: i64,
    pub needs_review: i64,
    pub archived_dead: i64,
    pub live: i64,
    pub exhausted: i64,
    pub revoked: i64,
    pub unreachable: i64,
    pub unverified: i64,
    pub p0: i64,
    pub p1: i64,
    pub p2: i64,
    pub p3: i64,
    pub by_domain: Vec<DomainFunnelCount>,
}

#[derive(Debug, Clone, Default, Serialize, Deserialize)]
pub struct DomainFunnelCount {
    pub domain: String,
    pub total: i64,
    pub live: i64,
    pub dead: i64,
    pub pending: i64,
}

#[derive(Debug, Clone)]
pub struct NewCandidateFinding {
    pub task_id: Option<i64>,
    pub node_id: Option<i64>,
    pub asset_id: Option<i64>,
    pub title: String,
    pub severity: Severity,
    pub vuln_type: String,
    pub summary: String,
    pub evidence: serde_json::Value,
    pub domain: String,
    pub stage: FindingStage,
    pub liveness: FindingLiveness,
    pub value_tier: ValueTier,
    pub lineage: serde_json::Value,
}

#[derive(Debug, Clone, Default, Serialize, Deserialize)]
pub struct HistoricalHygieneStats {
    pub titles_restored: usize,
    pub radar_verifiers_removed: usize,
    pub poisoned_findings_reset: usize,
    pub status_normalized: usize,
}

#[derive(Debug, Clone, Default)]
pub struct FindingVerificationUpdate {
    pub stage: FindingStage,
    pub liveness: FindingLiveness,
    pub value_tier: ValueTier,
    pub domain: Option<String>,
    pub verifier_id: String,
    pub proof_traffic_id: Option<i64>,
    pub valuation: serde_json::Value,
    pub lineage_patch: Option<serde_json::Value>,
    pub summary_note: Option<String>,
    pub status_override: Option<String>,
    pub emit_verified_notification: bool,
}

#[derive(Debug, Clone, Default)]
pub struct FindingIntelPatch {
    pub liveness: Option<FindingLiveness>,
    pub value_tier: Option<ValueTier>,
    pub status_override: Option<String>,
    pub quota_summary: Option<String>,
    pub capability_note: Option<String>,
    pub verify_proof: Option<String>,
    pub verify_cmd: Option<String>,
    pub related_resources: Vec<String>,
    pub valuation_patch: Option<serde_json::Value>,
    pub evidence_patch: Option<serde_json::Value>,
    pub summary_note: Option<String>,
    pub verifier_id: Option<String>,
}

fn normalize_signal_kind(raw: &str) -> Result<&'static str> {
    match raw.trim().to_ascii_lowercase().as_str() {
        "unmatched_verifier" => Ok("unmatched_verifier"),
        "retest_to_verifier" => Ok("retest_to_verifier"),
        "agent_capability_gap" => Ok("agent_capability_gap"),
        "repeated_manual_probe" => Ok("repeated_manual_probe"),
        "high_noise_detector" => Ok("high_noise_detector"),
        other => Err(StorageError::Core(safeguard_core::CoreError::InvalidInput(
            format!("invalid evolution signal kind: {other}"),
        ))),
    }
}

fn scan_verifier_row(r: &rusqlite::Row<'_>) -> rusqlite::Result<VerifierRecord> {
    Ok(VerifierRecord {
        id: r.get(0)?,
        name: r.get(1)?,
        domain: r.get(2)?,
        description: r.get(3)?,
        kind: r.get(4)?,
        enabled: r.get::<_, i64>(5)? != 0,
        yaml_body: r.get(6)?,
        source: r.get(7)?,
        run_count: r.get(8)?,
        live_count: r.get(9)?,
        dead_count: r.get(10)?,
        avg_latency_ms: r.get(11)?,
        last_run_at: r.get(12)?,
        created_at: r.get(13)?,
        updated_at: r.get(14)?,
    })
}

fn scan_signal_row(r: &rusqlite::Row<'_>) -> rusqlite::Result<EvolutionSignal> {
    let ev_raw: String = r.get(9)?;
    Ok(EvolutionSignal {
        id: r.get(0)?,
        domain: r.get(1)?,
        signal_kind: r.get(2)?,
        signature: r.get(3)?,
        title: r.get(4)?,
        detail: r.get(5)?,
        suggested_direction: r.get(6)?,
        sample_task_id: r.get(7)?,
        sample_finding_id: r.get(8)?,
        evidence: serde_json::from_str(&ev_raw).unwrap_or_else(|_| serde_json::json!({})),
        hit_count: r.get(10)?,
        est_tokens_savable: r.get(11)?,
        status: r.get(12)?,
        linked_proposal_id: r.get(13)?,
        first_seen: r.get(14)?,
        last_seen: r.get(15)?,
    })
}

fn merge_json_objects(base: &mut serde_json::Value, patch: &serde_json::Value) {
    if !base.is_object() {
        *base = serde_json::json!({});
    }
    if let (Some(dst), Some(src)) = (base.as_object_mut(), patch.as_object()) {
        for (k, v) in src {
            if !v.is_null() {
                dst.insert(k.clone(), v.clone());
            }
        }
    }
}

impl Storage {
    // ── Verifiers CRUD ────────────────────────────────────────────────────

    pub fn upsert_verifier(&self, input: &SaveVerifierInput) -> Result<VerifierRecord> {
        let id = input.id.trim().to_ascii_lowercase();
        if id.is_empty()
            || id.len() > 96
            || !id
                .chars()
                .all(|c| c.is_ascii_alphanumeric() || c == '_' || c == '-' || c == '.')
        {
            return Err(StorageError::Core(safeguard_core::CoreError::InvalidInput(
                "invalid verifier id (use [a-z0-9_.-])".into(),
            )));
        }
        let name = if input.name.trim().is_empty() {
            id.clone()
        } else {
            input.name.trim().to_string()
        };
        let domain = normalize_domain(&input.domain);
        let kind = match input.kind.trim().to_ascii_lowercase().as_str() {
            "builtin" => "builtin",
            _ => "yaml",
        };
        let source = if input.source.trim().is_empty() {
            "custom"
        } else {
            input.source.trim()
        };
        let now = Self::now_ts();

        self.with_writer(|conn| {
            conn.execute(
                "INSERT INTO verifiers(
                    id, name, domain, description, kind, enabled, yaml_body, source,
                    created_at, updated_at
                 ) VALUES (?1, ?2, ?3, ?4, ?5, ?6, ?7, ?8, ?9, ?9)
                 ON CONFLICT(id) DO UPDATE SET
                    name = excluded.name,
                    domain = excluded.domain,
                    description = excluded.description,
                    kind = excluded.kind,
                    enabled = excluded.enabled,
                    yaml_body = CASE
                        WHEN excluded.kind = 'builtin' THEN ''
                        WHEN length(excluded.yaml_body) > 0 THEN excluded.yaml_body
                        ELSE verifiers.yaml_body
                    END,
                    source = excluded.source,
                    updated_at = excluded.updated_at",
                params![
                    id,
                    name,
                    domain,
                    input.description.trim(),
                    kind,
                    if input.enabled { 1 } else { 0 },
                    input.yaml_body,
                    source,
                    now
                ],
            )?;
            conn.query_row(
                "SELECT id, name, domain, description, kind, enabled, yaml_body, source,
                        run_count, live_count, dead_count, avg_latency_ms, last_run_at,
                        created_at, updated_at
                 FROM verifiers WHERE id = ?1",
                [id],
                scan_verifier_row,
            )
            .map_err(Into::into)
        })
    }

    pub fn get_verifier(&self, id: &str) -> Result<Option<VerifierRecord>> {
        self.with_reader(|conn| {
            conn.query_row(
                "SELECT id, name, domain, description, kind, enabled, yaml_body, source,
                        run_count, live_count, dead_count, avg_latency_ms, last_run_at,
                        created_at, updated_at
                 FROM verifiers WHERE id = ?1",
                [id.trim()],
                scan_verifier_row,
            )
            .optional()
            .map_err(Into::into)
        })
    }

    pub fn list_verifiers(
        &self,
        domain: Option<&str>,
        enabled_only: bool,
    ) -> Result<Vec<VerifierRecord>> {
        self.with_reader(|conn| {
            let mut sql = String::from(
                "SELECT id, name, domain, description, kind, enabled, yaml_body, source,
                        run_count, live_count, dead_count, avg_latency_ms, last_run_at,
                        created_at, updated_at
                 FROM verifiers WHERE 1=1",
            );
            let mut binds: Vec<rusqlite::types::Value> = Vec::new();
            if let Some(d) = domain.filter(|s| !s.trim().is_empty()) {
                binds.push(rusqlite::types::Value::Text(normalize_domain(d).into()));
                sql.push_str(&format!(" AND domain = ?{}", binds.len()));
            }
            if enabled_only {
                sql.push_str(" AND enabled = 1");
            }
            sql.push_str(" ORDER BY domain ASC, kind ASC, id ASC");
            let mut stmt = conn.prepare(&sql)?;
            let rows = stmt.query_map(rusqlite::params_from_iter(binds.iter()), scan_verifier_row)?;
            rows.collect::<std::result::Result<Vec<_>, _>>()
                .map_err(Into::into)
        })
    }

    pub fn toggle_verifier(&self, id: &str, enabled: bool) -> Result<bool> {
        let now = Self::now_ts();
        self.with_writer(|conn| {
            Ok(conn.execute(
                "UPDATE verifiers SET enabled = ?2, updated_at = ?3 WHERE id = ?1",
                params![id.trim(), if enabled { 1 } else { 0 }, now],
            )? > 0)
        })
    }

    pub fn delete_verifier(&self, id: &str) -> Result<bool> {
        self.with_writer(|conn| {
            let kind: Option<String> = conn
                .query_row(
                    "SELECT kind FROM verifiers WHERE id = ?1",
                    [id.trim()],
                    |r| r.get(0),
                )
                .optional()?;
            if kind.as_deref() == Some("builtin") {
                return Err(StorageError::Core(safeguard_core::CoreError::InvalidInput(
                    "builtin verifiers cannot be deleted (disable instead)".into(),
                )));
            }
            Ok(conn.execute("DELETE FROM verifiers WHERE id = ?1", [id.trim()])? > 0)
        })
    }

    pub fn record_verifier_run(
        &self,
        id: &str,
        liveness: FindingLiveness,
        latency_ms: i64,
    ) -> Result<()> {
        let now = Self::now_ts();
        let live_inc = if liveness == FindingLiveness::Live { 1i64 } else { 0 };
        let dead_inc = if liveness.is_dead() { 1i64 } else { 0 };
        self.with_writer(|conn| {
            conn.execute(
                "UPDATE verifiers SET
                    run_count = run_count + 1,
                    live_count = live_count + ?2,
                    dead_count = dead_count + ?3,
                    avg_latency_ms = CASE
                        WHEN run_count = 0 THEN ?4
                        ELSE ((avg_latency_ms * run_count) + ?4) / (run_count + 1)
                    END,
                    last_run_at = ?5,
                    updated_at = ?5
                 WHERE id = ?1",
                params![id.trim(), live_inc, dead_inc, latency_ms.max(0), now],
            )?;
            Ok(())
        })
    }

    // ── Candidate Creation & Verification Update + Asset Feedback ────────

    pub fn create_candidate_finding(&self, f: &NewCandidateFinding) -> Result<(Finding, bool)> {
        let now = Self::now_ts();
        let dhash = finding_dedup_hash(f.task_id, f.asset_id, &f.vuln_type, &f.title);
        let evidence_zstd = if f.evidence.is_null() {
            None
        } else {
            Some(compress_inline(&serde_json::to_vec(&f.evidence)?)?)
        };
        let domain = normalize_domain(&f.domain);
        let lineage_json = serde_json::to_string(&f.lineage)?;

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
                    return Ok((finding, false));
                }
            }

            tx.execute(
                "INSERT INTO findings(
                    task_id, node_id, asset_id, title, severity, vuln_type, status, summary,
                    evidence_zstd, report_md, dedup_hash,
                    stage, liveness, value_tier, domain, verifier_id, proof_traffic_id,
                    valuation_json, lineage_json, verified_at, created_at, updated_at
                 ) VALUES (?1, ?2, ?3, ?4, ?5, ?6, 'open', ?7, ?8, '', ?9,
                           ?10, ?11, ?12, ?13, '', NULL, '{}', ?14, NULL, ?15, ?15)",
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
                    f.stage.as_str(),
                    f.liveness.as_str(),
                    f.value_tier.as_str(),
                    domain,
                    lineage_json,
                    now
                ],
            )?;
            let id = tx.last_insert_rowid();
            let finding = tx.query_row(
                &format!("SELECT {FINDING_SELECT_COLS} FROM findings WHERE id = ?1"),
                [id],
                scan_finding_row,
            )?;
            tx.commit()?;
            Ok((finding, true))
        })
    }

    pub fn mark_finding_verifying(&self, finding_id: i64) -> Result<bool> {
        let now = Self::now_ts();
        self.with_writer(|conn| {
            Ok(conn.execute(
                "UPDATE findings SET stage = 'verifying', updated_at = ?2 WHERE id = ?1 AND stage = 'candidate'",
                params![finding_id, now],
            )? > 0)
        })
    }

    /// Atomically apply verification results, pin proof traffic, emit verified notification if live,
    /// and recalculate source asset's verified priority tier.
    pub fn update_finding_verification(
        &self,
        finding_id: i64,
        upd: &FindingVerificationUpdate,
    ) -> Result<Option<Finding>> {
        let now = Self::now_ts();
        self.with_writer(|conn| {
            let tx = conn.transaction()?;
            let cur: Option<Finding> = tx
                .query_row(
                    &format!("SELECT {FINDING_SELECT_COLS} FROM findings WHERE id = ?1"),
                    [finding_id],
                    scan_finding_row,
                )
                .optional()?;
            let Some(cur) = cur else {
                return Ok(None);
            };

            let mut lineage = cur.lineage.clone();
            if let Some(patch) = &upd.lineage_patch {
                merge_json_objects(&mut lineage, patch);
            }
            if !upd.verifier_id.trim().is_empty() {
                merge_json_objects(
                    &mut lineage,
                    &serde_json::json!({
                        "verifier_id": upd.verifier_id.trim(),
                        "verified_at": now,
                    }),
                );
            }
            if let Some(tid) = upd.proof_traffic_id {
                merge_json_objects(
                    &mut lineage,
                    &serde_json::json!({ "proof_traffic_id": tid }),
                );
            }

            let new_domain = upd
                .domain
                .as_deref()
                .map(normalize_domain)
                .unwrap_or_else(|| normalize_domain(&cur.domain));

            let new_status = if let Some(s) = upd.status_override.as_deref() {
                s.to_string()
            } else if upd.liveness.is_usable()
                && matches!(upd.stage, FindingStage::Verified | FindingStage::Reported)
            {
                "confirmed".to_string()
            } else if upd.stage == FindingStage::ArchivedDead {
                if cur.status == "open" {
                    "ignored".to_string()
                } else {
                    cur.status.clone()
                }
            } else {
                cur.status.clone()
            };

            let new_summary = match upd.summary_note.as_deref().map(str::trim) {
                Some(note) if !note.is_empty() && !cur.summary.contains(note) => {
                    if cur.summary.trim().is_empty() {
                        note.to_string()
                    } else {
                        format!("{} | {}", cur.summary.trim(), note)
                    }
                }
                _ => cur.summary.clone(),
            };

            let val_json = serde_json::to_string(&upd.valuation)?;
            let lin_json = serde_json::to_string(&lineage)?;

            tx.execute(
                "UPDATE findings SET
                    stage = ?2,
                    liveness = ?3,
                    value_tier = ?4,
                    domain = ?5,
                    verifier_id = CASE WHEN length(?6) > 0 THEN ?6 ELSE verifier_id END,
                    proof_traffic_id = COALESCE(?7, proof_traffic_id),
                    valuation_json = ?8,
                    lineage_json = ?9,
                    status = ?10,
                    summary = ?11,
                    verified_at = ?12,
                    updated_at = ?12
                 WHERE id = ?1",
                params![
                    finding_id,
                    upd.stage.as_str(),
                    upd.liveness.as_str(),
                    upd.value_tier.as_str(),
                    new_domain,
                    upd.verifier_id.trim(),
                    upd.proof_traffic_id,
                    val_json,
                    lin_json,
                    new_status,
                    new_summary,
                    now
                ],
            )?;

            if let Some(tid) = upd.proof_traffic_id {
                let exists: Option<i64> = tx
                    .query_row("SELECT id FROM traffic_exchanges WHERE id = ?1", [tid], |r| r.get(0))
                    .optional()?;
                if exists.is_some() {
                    let _ = tx.execute(
                        "INSERT OR IGNORE INTO finding_traffic_links(finding_id, traffic_id, note, sort_order) VALUES (?1, ?2, 'verification_proof', 0)",
                        params![finding_id, tid],
                    );
                }
            }

            // Recompute dynamic verification feedback on source asset if linked
            if let Some(asset_id) = cur.asset_id {
                recompute_asset_verification_tx(&tx, asset_id, now)?;
            }

            let updated = tx.query_row(
                &format!("SELECT {FINDING_SELECT_COLS} FROM findings WHERE id = ?1"),
                [finding_id],
                scan_finding_row,
            )?;

            // Emit notification only when promoted to verified live loot
            if upd.emit_verified_notification
                && upd.liveness == FindingLiveness::Live
                && upd.value_tier.is_reportable()
                && cur.liveness != "live"
            {
                let payload_json = serde_json::to_string(&serde_json::json!({
                    "event": "finding_verified_live",
                    "finding_id": updated.id,
                    "task_id": updated.task_id,
                    "title": updated.title,
                    "severity": updated.severity.as_str(),
                    "value_tier": updated.value_tier,
                    "liveness": updated.liveness,
                    "domain": updated.domain,
                    "verifier_id": updated.verifier_id,
                    "valuation": updated.valuation,
                    "summary": updated.summary,
                }))?;
                tx.execute(
                    "INSERT INTO notification_events(finding_id, event_type, payload_json, created_at)
                     VALUES (?1, 'finding_created', ?2, ?3)",
                    params![updated.id, payload_json, now],
                )?;
            }

            tx.commit()?;
            Ok(Some(updated))
        })
    }

    pub fn funnel_stats(&self, task_id: Option<i64>) -> Result<FunnelStats> {
        self.with_reader(|conn| {
            let mut stats = FunnelStats::default();
            let (where_sql, binds): (&str, Vec<rusqlite::types::Value>) = match task_id {
                Some(tid) => ("WHERE task_id = ?1", vec![rusqlite::types::Value::Integer(tid)]),
                None => ("", Vec::new()),
            };
            let sql = format!(
                "SELECT stage, liveness, value_tier, domain FROM findings {where_sql}"
            );
            let mut stmt = conn.prepare(&sql)?;
            let mut domain_map: std::collections::BTreeMap<String, DomainFunnelCount> =
                std::collections::BTreeMap::new();
            let rows = stmt.query_map(rusqlite::params_from_iter(binds.iter()), |r| {
                Ok((
                    r.get::<_, String>(0)?,
                    r.get::<_, String>(1)?,
                    r.get::<_, String>(2)?,
                    r.get::<_, String>(3)?,
                ))
            })?;
            for row in rows {
                let (stage, liveness, tier, domain) = row?;
                stats.total += 1;
                match stage.as_str() {
                    "candidate" => stats.candidate += 1,
                    "verifying" => stats.verifying += 1,
                    "verified" => stats.verified += 1,
                    "reported" => stats.reported += 1,
                    "needs_review" => stats.needs_review += 1,
                    "archived_dead" => stats.archived_dead += 1,
                    _ => stats.candidate += 1,
                }
                match liveness.as_str() {
                    "live" | "limited" => stats.live += 1,
                    "exhausted" => stats.exhausted += 1,
                    "revoked" => stats.revoked += 1,
                    "unreachable" => stats.unreachable += 1,
                    _ => stats.unverified += 1,
                }
                match tier.as_str() {
                    "P0" => stats.p0 += 1,
                    "P1" => stats.p1 += 1,
                    "P3" => stats.p3 += 1,
                    _ => stats.p2 += 1,
                }
                let dom_key = normalize_domain(&domain).to_string();
                let entry = domain_map.entry(dom_key.clone()).or_insert_with(|| DomainFunnelCount {
                    domain: dom_key,
                    ..Default::default()
                });
                entry.total += 1;
                if liveness == "live" {
                    entry.live += 1;
                } else if liveness == "revoked" || liveness == "exhausted" || stage == "archived_dead"
                {
                    entry.dead += 1;
                } else {
                    entry.pending += 1;
                }
            }
            stats.by_domain = domain_map.into_values().collect();
            Ok(stats)
        })
    }

    pub fn list_findings_filtered(
        &self,
        task_id: Option<i64>,
        stage: Option<&str>,
        liveness: Option<&str>,
        domain: Option<&str>,
        limit: usize,
    ) -> Result<Vec<Finding>> {
        let lim = limit.clamp(1, 500) as i64;
        self.with_reader(|conn| {
            let mut sql = format!("SELECT {FINDING_SELECT_COLS} FROM findings WHERE 1=1");
            let mut binds: Vec<rusqlite::types::Value> = Vec::new();
            if let Some(tid) = task_id {
                binds.push(rusqlite::types::Value::Integer(tid));
                sql.push_str(&format!(" AND task_id = ?{}", binds.len()));
            }
            if let Some(st) = stage.filter(|s| !s.trim().is_empty()) {
                binds.push(rusqlite::types::Value::Text(st.trim().to_string()));
                sql.push_str(&format!(" AND stage = ?{}", binds.len()));
            }
            if let Some(lv) = liveness.filter(|s| !s.trim().is_empty()) {
                binds.push(rusqlite::types::Value::Text(lv.trim().to_string()));
                sql.push_str(&format!(" AND liveness = ?{}", binds.len()));
            }
            if let Some(dm) = domain.filter(|s| !s.trim().is_empty()) {
                binds.push(rusqlite::types::Value::Text(normalize_domain(dm).to_string()));
                sql.push_str(&format!(" AND domain = ?{}", binds.len()));
            }
            binds.push(rusqlite::types::Value::Integer(lim));
            sql.push_str(&format!(
                " ORDER BY CASE value_tier WHEN 'P0' THEN 0 WHEN 'P1' THEN 1 WHEN 'P2' THEN 2 ELSE 3 END ASC, id DESC LIMIT ?{}",
                binds.len()
            ));
            let mut stmt = conn.prepare(&sql)?;
            let rows = stmt.query_map(rusqlite::params_from_iter(binds.iter()), scan_finding_row)?;
            rows.collect::<std::result::Result<Vec<_>, _>>()
                .map_err(Into::into)
        })
    }

    // ── Evolution Signals & Radar ────────────────────────────────────────

    pub fn record_evolution_signal(&self, sig: &NewEvolutionSignal) -> Result<EvolutionSignal> {
        let domain = normalize_domain(&sig.domain);
        let kind = normalize_signal_kind(&sig.signal_kind)?;
        let signature = sig.signature.trim();
        if signature.is_empty() {
            return Err(StorageError::Core(safeguard_core::CoreError::InvalidInput(
                "evolution signal signature cannot be empty".into(),
            )));
        }
        let title = if sig.title.trim().is_empty() {
            signature.to_string()
        } else {
            sig.title.trim().to_string()
        };
        let ev_json = serde_json::to_string(&sig.evidence)?;
        let now = Self::now_ts();

        self.with_writer(|conn| {
            conn.execute(
                "INSERT INTO evolution_signals(
                    domain, signal_kind, signature, title, detail, suggested_direction,
                    sample_task_id, sample_finding_id, evidence_json,
                    hit_count, est_tokens_savable, status, linked_proposal_id,
                    first_seen, last_seen
                 ) VALUES (?1, ?2, ?3, ?4, ?5, ?6, ?7, ?8, ?9, 1, ?10, 'open', ?11, ?12, ?12)
                 ON CONFLICT(domain, signal_kind, signature) DO UPDATE SET
                    title = CASE WHEN length(excluded.title) > length(evolution_signals.title) THEN excluded.title ELSE evolution_signals.title END,
                    detail = CASE WHEN length(excluded.detail) > length(evolution_signals.detail) THEN excluded.detail ELSE evolution_signals.detail END,
                    suggested_direction = CASE WHEN length(excluded.suggested_direction) > 0 THEN excluded.suggested_direction ELSE evolution_signals.suggested_direction END,
                    sample_task_id = COALESCE(excluded.sample_task_id, evolution_signals.sample_task_id),
                    sample_finding_id = COALESCE(excluded.sample_finding_id, evolution_signals.sample_finding_id),
                    evidence_json = excluded.evidence_json,
                    hit_count = evolution_signals.hit_count + 1,
                    est_tokens_savable = evolution_signals.est_tokens_savable + excluded.est_tokens_savable,
                    linked_proposal_id = COALESCE(excluded.linked_proposal_id, evolution_signals.linked_proposal_id),
                    last_seen = excluded.last_seen",
                params![
                    domain,
                    kind,
                    signature,
                    title,
                    sig.detail.trim(),
                    sig.suggested_direction.trim(),
                    sig.sample_task_id,
                    sig.sample_finding_id,
                    ev_json,
                    sig.est_tokens_savable.max(0),
                    sig.linked_proposal_id,
                    now
                ],
            )?;
            conn.query_row(
                "SELECT id, domain, signal_kind, signature, title, detail, suggested_direction,
                        sample_task_id, sample_finding_id, evidence_json,
                        hit_count, est_tokens_savable, status, linked_proposal_id,
                        first_seen, last_seen
                 FROM evolution_signals
                 WHERE domain = ?1 AND signal_kind = ?2 AND signature = ?3",
                params![domain, kind, signature],
                scan_signal_row,
            )
            .map_err(Into::into)
        })
    }

    pub fn list_evolution_signals(
        &self,
        domain: Option<&str>,
        status: Option<&str>,
        limit: usize,
    ) -> Result<Vec<EvolutionSignal>> {
        let lim = limit.clamp(1, 200) as i64;
        self.with_reader(|conn| {
            let mut sql = String::from(
                "SELECT id, domain, signal_kind, signature, title, detail, suggested_direction,
                        sample_task_id, sample_finding_id, evidence_json,
                        hit_count, est_tokens_savable, status, linked_proposal_id,
                        first_seen, last_seen
                 FROM evolution_signals WHERE 1=1",
            );
            let mut binds: Vec<rusqlite::types::Value> = Vec::new();
            if let Some(d) = domain.filter(|s| !s.trim().is_empty()) {
                binds.push(rusqlite::types::Value::Text(normalize_domain(d).into()));
                sql.push_str(&format!(" AND domain = ?{}", binds.len()));
            }
            if let Some(s) = status.filter(|s| !s.trim().is_empty()) {
                binds.push(rusqlite::types::Value::Text(s.trim().to_string()));
                sql.push_str(&format!(" AND status = ?{}", binds.len()));
            }
            binds.push(rusqlite::types::Value::Integer(lim));
            sql.push_str(&format!(
                " ORDER BY hit_count DESC, est_tokens_savable DESC, last_seen DESC LIMIT ?{}",
                binds.len()
            ));
            let mut stmt = conn.prepare(&sql)?;
            let rows = stmt.query_map(rusqlite::params_from_iter(binds.iter()), scan_signal_row)?;
            rows.collect::<std::result::Result<Vec<_>, _>>()
                .map_err(Into::into)
        })
    }

    pub fn get_evolution_signal(&self, id: i64) -> Result<Option<EvolutionSignal>> {
        self.with_reader(|conn| {
            conn.query_row(
                "SELECT id, domain, signal_kind, signature, title, detail, suggested_direction,
                        sample_task_id, sample_finding_id, evidence_json,
                        hit_count, est_tokens_savable, status, linked_proposal_id,
                        first_seen, last_seen
                 FROM evolution_signals WHERE id = ?1",
                [id],
                scan_signal_row,
            )
            .optional()
            .map_err(Into::into)
        })
    }

    pub fn sync_signals_for_proposal(&self, proposal_id: i64, new_status: &str) -> Result<usize> {
        let now = Self::now_ts();
        let st = match new_status {
            "resolved" => "resolved",
            "open" => "open",
            "dismissed" => "dismissed",
            _ => "proposed",
        };
        self.with_writer(|conn| {
            let changed = if st == "open" {
                conn.execute(
                    "UPDATE evolution_signals
                     SET status = 'open', linked_proposal_id = NULL, last_seen = ?2
                     WHERE linked_proposal_id = ?1",
                    params![proposal_id, now],
                )?
            } else {
                conn.execute(
                    "UPDATE evolution_signals
                     SET status = ?2, last_seen = ?3
                     WHERE linked_proposal_id = ?1",
                    params![proposal_id, st, now],
                )?
            };
            Ok(changed)
        })
    }

    pub fn prune_noisy_evolution_signals(&self) -> Result<usize> {
        self.with_writer(|conn| {
            // Remove fragmented `vuln:*` noise, web-port `service_port:*` false positives,
            // and `secret:*` entries already handled by builtin Stage 2 Rust verifiers.
            let deleted = conn.execute(
                "DELETE FROM evolution_signals
                 WHERE signal_kind = 'unmatched_verifier'
                   AND status IN ('open','dismissed')
                   AND (
                     signature LIKE 'vuln:%'
                     OR signature LIKE 'service_port:%'
                     OR signature IN (
                       'secret:openai',
                       'secret:anthropic',
                       'secret:openrouter',
                       'secret:deepseek',
                       'secret:gemini',
                       'secret:azure_openai',
                       'secret:github_pat',
                       'secret:gitlab_pat'
                     )
                   )",
                [],
            )?;
            Ok(deleted)
        })
    }

    pub fn update_evolution_signal_status(
        &self,
        id: i64,
        status: &str,
        linked_proposal_id: Option<i64>,
    ) -> Result<bool> {
        let st = match status.trim().to_ascii_lowercase().as_str() {
            "open" => "open",
            "proposed" => "proposed",
            "resolved" => "resolved",
            "dismissed" => "dismissed",
            other => {
                return Err(StorageError::Core(safeguard_core::CoreError::InvalidInput(
                    format!("invalid signal status: {other}"),
                )));
            }
        };
        let now = Self::now_ts();
        self.with_writer(|conn| {
            Ok(conn.execute(
                "UPDATE evolution_signals SET
                    status = ?2,
                    linked_proposal_id = COALESCE(?3, linked_proposal_id),
                    last_seen = ?4
                 WHERE id = ?1",
                params![id, st, linked_proposal_id, now],
            )? > 0)
        })
    }

    pub fn evolution_radar_summary(&self) -> Result<EvolutionRadarSummary> {
        self.with_reader(|conn| {
            let (open_signals, total_hits, total_savable_tokens): (i64, i64, i64) =
                conn.query_row(
                    "SELECT COUNT(*), COALESCE(SUM(hit_count),0), COALESCE(SUM(est_tokens_savable),0)
                     FROM evolution_signals WHERE status IN ('open','proposed')",
                    [],
                    |r| Ok((r.get(0)?, r.get(1)?, r.get(2)?)),
                )?;

            let pending_verifier_proposals: i64 = conn.query_row(
                "SELECT COUNT(*) FROM evolution_proposals
                 WHERE status = 'pending' AND kind IN ('verifier_create','verifier_improve')",
                [],
                |r| r.get(0),
            )?;

            let mut dom_stmt = conn.prepare(
                "SELECT domain, COUNT(*), COALESCE(SUM(hit_count),0), COALESCE(SUM(est_tokens_savable),0)
                 FROM evolution_signals
                 WHERE status IN ('open','proposed')
                 GROUP BY domain
                 ORDER BY SUM(hit_count) DESC, SUM(est_tokens_savable) DESC",
            )?;
            let by_domain = dom_stmt
                .query_map([], |r| {
                    Ok(DomainRadarStat {
                        domain: r.get(0)?,
                        open_signals: r.get(1)?,
                        total_hits: r.get(2)?,
                        est_tokens_savable: r.get(3)?,
                    })
                })?
                .collect::<std::result::Result<Vec<_>, _>>()?;

            let mut top_stmt = conn.prepare(
                "SELECT id, domain, signal_kind, signature, title, detail, suggested_direction,
                        sample_task_id, sample_finding_id, evidence_json,
                        hit_count, est_tokens_savable, status, linked_proposal_id,
                        first_seen, last_seen
                 FROM evolution_signals
                 WHERE status IN ('open','proposed')
                 ORDER BY hit_count DESC, est_tokens_savable DESC, last_seen DESC
                 LIMIT 30",
            )?;
            let top_signals = top_stmt
                .query_map([], scan_signal_row)?
                .collect::<std::result::Result<Vec<_>, _>>()?;

            Ok(EvolutionRadarSummary {
                open_signals,
                total_hits,
                total_savable_tokens,
                pending_verifier_proposals,
                by_domain,
                top_signals,
            })
        })
    }

    // ── Legacy Sweep & Automatic Backfill Helpers ────────────────────────

    pub fn list_findings_needing_verification(
        &self,
        stale_before_ts: Option<i64>,
        limit: usize,
    ) -> Result<Vec<Finding>> {
        let lim = limit.clamp(1, 5000) as i64;
        self.with_reader(|conn| {
            let sql = if stale_before_ts.is_some() {
                format!(
                    "SELECT {FINDING_SELECT_COLS} FROM findings
                     WHERE status NOT IN ('fixed','false_positive')
                       AND (verified_at IS NULL OR liveness = 'unverified' OR verified_at < ?1)
                     ORDER BY CASE LOWER(severity)
                         WHEN 'critical' THEN 0 WHEN 'high' THEN 1 WHEN 'medium' THEN 2 WHEN 'low' THEN 3 ELSE 4
                     END ASC, id DESC
                     LIMIT ?2"
                )
            } else {
                format!(
                    "SELECT {FINDING_SELECT_COLS} FROM findings
                     WHERE status NOT IN ('fixed','false_positive')
                       AND (verified_at IS NULL OR liveness = 'unverified')
                     ORDER BY CASE LOWER(severity)
                         WHEN 'critical' THEN 0 WHEN 'high' THEN 1 WHEN 'medium' THEN 2 WHEN 'low' THEN 3 ELSE 4
                     END ASC, id DESC
                     LIMIT ?1"
                )
            };
            let mut stmt = conn.prepare(&sql)?;
            let rows = if let Some(cutoff) = stale_before_ts {
                stmt.query_map(params![cutoff, lim], scan_finding_row)?
            } else {
                stmt.query_map(params![lim], scan_finding_row)?
            };
            rows.collect::<std::result::Result<Vec<_>, _>>()
                .map_err(Into::into)
        })
    }

    pub fn find_asset_id_by_host(&self, host: &str) -> Result<Option<i64>> {
        let h = host.trim().to_ascii_lowercase();
        if h.is_empty() {
            return Ok(None);
        }
        self.with_reader(|conn| {
            conn.query_row(
                "SELECT id FROM assets
                 WHERE LOWER(host) = ?1
                 ORDER BY CASE kind WHEN 4 THEN 0 WHEN 5 THEN 1 WHEN 2 THEN 2 ELSE 3 END ASC, last_seen DESC
                 LIMIT 1",
                [h],
                |r| r.get(0),
            )
            .optional()
            .map_err(Into::into)
        })
    }

    pub fn backfill_finding_asset_and_domain(
        &self,
        finding_id: i64,
        asset_id: Option<i64>,
        domain: Option<&str>,
    ) -> Result<bool> {
        let dom = domain.map(normalize_domain);
        let now = Self::now_ts();
        self.with_writer(|conn| {
            let changed = conn.execute(
                "UPDATE findings SET
                    asset_id = COALESCE(asset_id, ?2),
                    domain = CASE WHEN (domain = '' OR domain = 'general') AND ?3 IS NOT NULL THEN ?3 ELSE domain END,
                    updated_at = ?4
                 WHERE id = ?1
                   AND ((asset_id IS NULL AND ?2 IS NOT NULL)
                        OR ((domain = '' OR domain = 'general') AND ?3 IS NOT NULL AND ?3 != 'general'))",
                params![finding_id, asset_id, dom, now],
            )?;
            Ok(changed > 0)
        })
    }

    pub fn recompute_all_asset_verifications(&self) -> Result<usize> {
        let now = Self::now_ts();
        self.with_writer(|conn| {
            let tx = conn.transaction()?;
            let asset_ids: Vec<i64> = {
                let mut stmt = tx.prepare(
                    "SELECT DISTINCT asset_id FROM findings WHERE asset_id IS NOT NULL",
                )?;
                let rows = stmt.query_map([], |r| r.get::<_, i64>(0))?;
                rows.collect::<std::result::Result<Vec<_>, _>>()?
            };
            let count = asset_ids.len();
            for aid in asset_ids {
                recompute_asset_verification_tx(&tx, aid, now)?;
            }
            tx.commit()?;
            Ok(count)
        })
    }

    /// Rehabilitate legacy placeholder titles, remove bogus auto-drafted `radar_*`
    /// catch-all verifiers, reset findings poisoned by overbroad Stage 2 rules,
    /// and normalize inconsistent status/stage pairs. Idempotent.
    pub fn run_historical_findings_hygiene(&self) -> Result<HistoricalHygieneStats> {
        let now = Self::now_ts();
        self.with_writer(|conn| {
            let tx = conn.transaction()?;
            let mut stats = HistoricalHygieneStats::default();

            // 1. Recover real titles for `Legacy Finding #<id>` rows from report_md `# Heading` or summary.
            let legacy_rows: Vec<(i64, String, String, String)> = {
                let mut stmt = tx.prepare(
                    "SELECT id, title, summary, report_md FROM findings WHERE title LIKE 'Legacy Finding #%'",
                )?;
                let rows = stmt.query_map([], |r| {
                    Ok((
                        r.get::<_, i64>(0)?,
                        r.get::<_, String>(1)?,
                        r.get::<_, String>(2)?,
                        r.get::<_, String>(3)?,
                    ))
                })?;
                rows.collect::<std::result::Result<Vec<_>, _>>()?
            };
            for (fid, _old_title, summary, report_md) in legacy_rows {
                if let Some(restored) = recover_legacy_finding_title(&summary, &report_md) {
                    stats.titles_restored += tx.execute(
                        "UPDATE findings SET title = ?2, updated_at = ?3 WHERE id = ?1",
                        params![fid, restored, now],
                    )?;
                }
            }

            // 2. Purge catch-all `radar_*` YAML verifiers that treat any HTTP 200 on `/` as live P1.
            stats.radar_verifiers_removed += tx.execute(
                "DELETE FROM verifiers
                 WHERE id IN (
                     'radar_vuln_credential_exposure',
                     'radar_vuln_information_disclosure',
                     'radar_secret_aws_access_key'
                 )
                 OR (id LIKE 'radar_%' AND yaml_body LIKE '%url: \"{{base_url}}/\"%' AND yaml_body LIKE '%steps.probe.status == 200%')",
                [],
            )?;

            // 3. Reset findings misclassified by removed `radar_*` verifiers or overbroad YAML keywords.
            let reset_radar = tx.execute(
                "UPDATE findings SET
                    stage = 'needs_review',
                    liveness = 'unverified',
                    status = CASE WHEN status IN ('fixed', 'false_positive') THEN status ELSE 'open' END,
                    verifier_id = '',
                    verified_at = NULL,
                    updated_at = ?1
                 WHERE verifier_id LIKE 'radar_%'
                   AND (stage != 'needs_review' OR liveness != 'unverified' OR verifier_id != '')",
                params![now],
            )?;

            let reset_overbroad = tx.execute(
                "UPDATE findings SET
                    stage = 'needs_review',
                    liveness = 'unverified',
                    status = CASE WHEN status IN ('fixed', 'false_positive') THEN status ELSE 'open' END,
                    verifier_id = '',
                    verified_at = NULL,
                    updated_at = ?1
                 WHERE (
                     verifier_id = 'spring_actuator_env'
                     AND LOWER(title || ' ' || vuln_type) NOT LIKE '%actuator%'
                     AND LOWER(title || ' ' || vuln_type) NOT LIKE '%heapdump%'
                 ) OR (
                     verifier_id = 'docker_registry_unauth'
                     AND LOWER(title || ' ' || vuln_type) NOT LIKE '%docker registry%'
                     AND LOWER(title || ' ' || vuln_type) NOT LIKE '%harbor%'
                     AND LOWER(title || ' ' || vuln_type) NOT LIKE '%_catalog%'
                     AND LOWER(title || ' ' || vuln_type) NOT LIKE '%container registry%'
                 ) OR (
                     verifier_id = 'k8s_kubelet_unauth'
                     AND LOWER(title || ' ' || vuln_type) NOT LIKE '%kubelet%'
                     AND LOWER(title || ' ' || vuln_type) NOT LIKE '%kubernetes api%'
                     AND LOWER(title || ' ' || vuln_type) NOT LIKE '%apiserver%'
                     AND LOWER(title || ' ' || vuln_type) NOT LIKE '%:6443%'
                     AND LOWER(title || ' ' || vuln_type) NOT LIKE '%:10250%'
                 ) OR (
                     verifier_id = 'prometheus_grafana_unauth'
                     AND LOWER(title || ' ' || vuln_type) NOT LIKE '%prometheus%'
                     AND LOWER(title || ' ' || vuln_type) NOT LIKE '%grafana%'
                 ) OR (
                     verifier_id = 'ollama_vllm_unauth'
                     AND stage = 'archived_dead'
                     AND LOWER(title || ' ' || vuln_type) NOT LIKE '%ollama%'
                     AND LOWER(title || ' ' || vuln_type) NOT LIKE '%vllm%'
                     AND LOWER(title || ' ' || vuln_type) NOT LIKE '%11434%'
                 )",
                params![now],
            )?;
            stats.poisoned_findings_reset = reset_radar + reset_overbroad;

            // 4. Normalize inconsistent status/stage combinations.
            let norm_fixed = tx.execute(
                "UPDATE findings SET
                    stage = 'archived_dead',
                    liveness = 'revoked',
                    value_tier = 'P3',
                    updated_at = ?1
                 WHERE status IN ('fixed', 'false_positive') AND stage != 'archived_dead'",
                params![now],
            )?;
            let norm_dead_confirmed = tx.execute(
                "UPDATE findings SET
                    status = 'fixed',
                    updated_at = ?1
                 WHERE stage = 'archived_dead' AND status = 'confirmed'",
                params![now],
            )?;
            let norm_verified_usable = tx.execute(
                "UPDATE findings SET
                    status = 'confirmed',
                    updated_at = ?1
                 WHERE stage = 'verified'
                   AND liveness IN ('live', 'limited')
                   AND status IN ('ignored', 'open')",
                params![now],
            )?;
            stats.status_normalized = norm_fixed + norm_dead_confirmed + norm_verified_usable;

            tx.commit()?;
            Ok(stats)
        })
    }

    pub fn update_finding_intel(
        &self,
        finding_id: i64,
        patch: &FindingIntelPatch,
    ) -> Result<Option<Finding>> {
        let now = Self::now_ts();
        self.with_writer(|conn| {
            let tx = conn.transaction()?;
            let cur: Option<Finding> = tx
                .query_row(
                    &format!("SELECT {FINDING_SELECT_COLS} FROM findings WHERE id = ?1"),
                    [finding_id],
                    scan_finding_row,
                )
                .optional()?;
            let Some(cur) = cur else {
                return Ok(None);
            };

            let new_liveness = patch
                .liveness
                .unwrap_or_else(|| FindingLiveness::parse_str(&cur.liveness));
            let new_stage = if patch.liveness.is_some() {
                match new_liveness {
                    FindingLiveness::Live | FindingLiveness::Limited => FindingStage::Verified,
                    FindingLiveness::Revoked | FindingLiveness::Exhausted => {
                        FindingStage::ArchivedDead
                    }
                    _ => FindingStage::NeedsReview,
                }
            } else {
                FindingStage::parse_str(&cur.stage)
            };
            let new_tier = patch
                .value_tier
                .unwrap_or_else(|| ValueTier::parse_str(&cur.value_tier));
            let new_status = if let Some(s) = patch
                .status_override
                .as_deref()
                .map(str::trim)
                .filter(|s| !s.is_empty())
            {
                s.to_string()
            } else if new_liveness.is_usable()
                && matches!(new_stage, FindingStage::Verified | FindingStage::Reported)
            {
                "confirmed".to_string()
            } else if new_stage == FindingStage::ArchivedDead && cur.status == "open" {
                "ignored".to_string()
            } else {
                cur.status.clone()
            };

            let mut valuation = cur.valuation.clone();
            if !valuation.is_object() {
                valuation = serde_json::json!({});
            }
            if let Some(vp) = &patch.valuation_patch {
                merge_json_objects(&mut valuation, vp);
            }
            if let Some(q) = patch.quota_summary.as_deref().map(str::trim).filter(|s| !s.is_empty())
                && let Some(obj) = valuation.as_object_mut()
            {
                obj.insert("quota_summary".into(), serde_json::json!(q));
            }
            if let Some(cap) = patch.capability_note.as_deref().map(str::trim).filter(|s| !s.is_empty())
                && let Some(obj) = valuation.as_object_mut()
            {
                obj.insert("capability_summary".into(), serde_json::json!(cap));
            }
            if !patch.related_resources.is_empty()
                && let Some(obj) = valuation.as_object_mut()
            {
                let mut merged: Vec<String> = obj
                    .get("related_resources")
                    .and_then(|v| v.as_array())
                    .map(|arr| {
                        arr.iter()
                            .filter_map(|x| x.as_str().map(|s| s.trim().to_string()))
                            .filter(|s| !s.is_empty())
                            .collect()
                    })
                    .unwrap_or_default();
                for r in &patch.related_resources {
                    let rt = r.trim();
                    if !rt.is_empty() && !merged.iter().any(|x| x == rt) {
                        merged.push(rt.to_string());
                    }
                }
                merged.truncate(100);
                let cnt = merged.len();
                obj.insert("related_resources".into(), serde_json::json!(merged));
                obj.insert("related_resources_count".into(), serde_json::json!(cnt));
            }

            let mut evidence = cur.evidence.clone();
            if !evidence.is_object() {
                evidence = serde_json::json!({});
            }
            if let Some(ep) = &patch.evidence_patch {
                merge_json_objects(&mut evidence, ep);
            }
            if let Some(vp) = patch.verify_proof.as_deref().map(str::trim).filter(|s| !s.is_empty())
                && let Some(obj) = evidence.as_object_mut()
            {
                obj.insert("verify_proof".into(), serde_json::json!(vp));
            }
            if let Some(vc) = patch.verify_cmd.as_deref().map(str::trim).filter(|s| !s.is_empty())
                && let Some(obj) = evidence.as_object_mut()
            {
                obj.insert("verify_cmd".into(), serde_json::json!(vc));
            }
            if let Some(cap) = patch.capability_note.as_deref().map(str::trim).filter(|s| !s.is_empty())
                && let Some(obj) = evidence.as_object_mut()
            {
                obj.insert("capability".into(), serde_json::json!(cap));
            }

            let ev_zstd = if evidence.as_object().is_some_and(|m| m.is_empty()) {
                None
            } else {
                Some(compress_inline(&serde_json::to_vec(&evidence)?)?)
            };

            let mut new_summary = cur.summary.clone();
            let note_opt = patch
                .summary_note
                .as_deref()
                .or(patch.quota_summary.as_deref())
                .map(str::trim)
                .filter(|s| !s.is_empty());
            if let Some(note) = note_opt
                && !new_summary.contains(note)
            {
                new_summary = if new_summary.trim().is_empty() {
                    note.to_string()
                } else {
                    format!("{} | {}", new_summary.trim(), note)
                };
            }

            let verifier_id = patch
                .verifier_id
                .as_deref()
                .map(str::trim)
                .filter(|s| !s.is_empty())
                .unwrap_or("");
            let val_json = serde_json::to_string(&valuation)?;

            tx.execute(
                "UPDATE findings SET
                    stage = ?2,
                    liveness = ?3,
                    value_tier = ?4,
                    verifier_id = CASE WHEN length(?5) > 0 THEN ?5 ELSE verifier_id END,
                    valuation_json = ?6,
                    evidence_zstd = COALESCE(?7, evidence_zstd),
                    status = ?8,
                    summary = ?9,
                    verified_at = COALESCE(verified_at, ?10),
                    updated_at = ?10
                 WHERE id = ?1",
                params![
                    finding_id,
                    new_stage.as_str(),
                    new_liveness.as_str(),
                    new_tier.as_str(),
                    verifier_id,
                    val_json,
                    ev_zstd.as_deref(),
                    new_status,
                    new_summary,
                    now
                ],
            )?;

            if let Some(asset_id) = cur.asset_id {
                recompute_asset_verification_tx(&tx, asset_id, now)?;
            }

            let updated = tx.query_row(
                &format!("SELECT {FINDING_SELECT_COLS} FROM findings WHERE id = ?1"),
                [finding_id],
                scan_finding_row,
            )?;
            tx.commit()?;
            Ok(Some(updated))
        })
    }
}

fn recompute_asset_verification_tx(
    tx: &rusqlite::Transaction<'_>,
    asset_id: i64,
    now: i64,
) -> rusqlite::Result<()> {
    let mut stmt = tx.prepare_cached(
        "SELECT stage, liveness, value_tier FROM findings WHERE asset_id = ?1",
    )?;
    let mut live_count = 0i64;
    let mut dead_count = 0i64;
    let mut best_tier: Option<ValueTier> = None;

    let rows = stmt.query_map([asset_id], |r| {
        Ok((
            r.get::<_, String>(0)?,
            r.get::<_, String>(1)?,
            r.get::<_, String>(2)?,
        ))
    })?;
    for row in rows {
        let (stage, liveness, tier_s) = row?;
        let lv = FindingLiveness::parse_str(&liveness);
        let st = FindingStage::parse_str(&stage);
        let tier = ValueTier::parse_str(&tier_s);
        if lv.is_usable() && matches!(st, FindingStage::Verified | FindingStage::Reported)
        {
            live_count += 1;
            best_tier = Some(match best_tier {
                Some(cur) => cur.min(tier),
                None => tier,
            });
        } else if lv.is_dead() || st == FindingStage::ArchivedDead {
            dead_count += 1;
        }
    }

    let verified_tier = if let Some(t) = best_tier {
        t.as_str()
    } else if dead_count > 0 && live_count == 0 {
        "P3"
    } else {
        ""
    };

    tx.execute(
        "UPDATE assets SET
            verified_tier = ?2,
            live_findings_count = ?3,
            dead_findings_count = ?4,
            last_verified_at = ?5
         WHERE id = ?1",
        params![asset_id, verified_tier, live_count, dead_count, now],
    )?;
    Ok(())
}

fn recover_legacy_finding_title(summary: &str, report_md: &str) -> Option<String> {
    let strip_prefix = |raw: &str| -> String {
        let trimmed = raw.trim().trim_matches('*').trim();
        for p in ["漏洞报告：", "漏洞报告:", "漏洞记录：", "漏洞记录:"] {
            if let Some(rest) = trimmed.strip_prefix(p) {
                return rest.trim().to_string();
            }
        }
        trimmed.to_string()
    };

    for line in report_md.lines() {
        let s = line.trim();
        if let Some(h1) = s.strip_prefix("# ") {
            let cand = strip_prefix(h1);
            if cand.chars().count() >= 6 && !cand.starts_with("Legacy Finding") {
                return Some(cand.chars().take(140).collect());
            }
        }
    }

    if let Some(first_line) = summary.lines().map(str::trim).find(|s| !s.is_empty()) {
        let clause = first_line
            .split(['。', '；'])
            .next()
            .unwrap_or(first_line)
            .trim();
        if clause.chars().count() >= 6 && !clause.starts_with("Legacy Finding") {
            return Some(clause.chars().take(140).collect());
        }
    }
    None
}
