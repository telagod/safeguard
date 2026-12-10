use std::sync::Arc;

use rusqlite::{OptionalExtension, params};
use safeguard_core::exploration::Severity;
use safeguard_core::scope::{AssetBlockRule, AssetBlacklistIndex};
use serde::{Deserialize, Serialize};

use crate::blob::{compress_inline, decompress_inline};
use crate::db::Storage;
use crate::error::{Result, StorageError};

#[derive(Debug, Clone, Deserialize)]
pub struct SaveAssetBlockRule {
    pub name: String,
    #[serde(default = "default_true")]
    pub enabled: bool,
    pub kind: String,
    pub pattern: String,
    #[serde(default)]
    pub reason: String,
}

fn default_true() -> bool {
    true
}

#[derive(Debug, Clone)]
pub struct NewLlmCallRecord {
    pub task_id: Option<i64>,
    pub session_id: String,
    pub profile_id: Option<i64>,
    pub profile_name: String,
    pub model: String,
    pub input_tokens: i64,
    pub output_tokens: i64,
    pub cache_read_tokens: i64,
    pub latency_ms: i64,
    pub status: String,
    pub error: String,
    pub req_json: String,
    pub resp_json: String,
}

#[derive(Debug, Clone, Serialize)]
pub struct LlmCallRecord {
    pub id: i64,
    pub task_id: Option<i64>,
    pub session_id: String,
    pub profile_id: Option<i64>,
    pub profile_name: String,
    pub model: String,
    pub input_tokens: i64,
    pub output_tokens: i64,
    pub cache_read_tokens: i64,
    pub latency_ms: i64,
    pub status: String,
    pub error: String,
    pub created_at: i64,
}

#[derive(Debug, Clone, Serialize)]
pub struct LlmCallRecordDetail {
    pub record: LlmCallRecord,
    pub req_json: String,
    pub resp_json: String,
}

#[derive(Debug, Clone, Serialize)]
pub struct DailyTokenStat {
    pub day: String,
    pub calls: i64,
    pub input_tokens: i64,
    pub output_tokens: i64,
    pub cache_read_tokens: i64,
}

#[derive(Debug, Clone, Serialize)]
pub struct ModelTokenStat {
    pub model: String,
    pub calls: i64,
    pub input_tokens: i64,
    pub output_tokens: i64,
    pub cache_read_tokens: i64,
}

#[derive(Debug, Clone, Serialize)]
pub struct CommandAuditRow {
    pub id: i64,
    pub task_id: i64,
    pub node_id: Option<i64>,
    pub worker: String,
    pub tool: String,
    pub is_error: bool,
    pub summary: String,
    pub detail: String,
    pub created_at: i64,
}

#[derive(Debug, Clone, Serialize)]
pub struct ToolStatRow {
    pub tool: String,
    pub total_calls: i64,
    pub error_calls: i64,
}

#[derive(Debug, Clone, Serialize)]
pub struct FindingGroup {
    pub vuln_type: String,
    pub max_severity: Severity,
    pub count: i64,
    pub open_count: i64,
    pub latest_at: i64,
}

#[derive(Debug, Clone, Serialize)]
pub struct FindingAssetTreeNode {
    pub asset_id: Option<i64>,
    pub host: String,
    pub count: i64,
    pub critical_high: i64,
    pub latest_at: i64,
}

impl Storage {
    pub fn reload_blacklist_index(&self) -> Result<()> {
        let rules = self.list_asset_block_rules()?;
        self.blacklist_index
            .store(Arc::new(AssetBlacklistIndex::build(&rules)));
        Ok(())
    }

    pub fn list_asset_block_rules(&self) -> Result<Vec<AssetBlockRule>> {
        self.with_reader(|conn| {
            let mut stmt = conn.prepare_cached(
                "SELECT id, name, enabled, kind, pattern, reason, updated_at
                 FROM asset_intercept_rules ORDER BY id DESC",
            )?;
            let rows = stmt.query_map([], |r| {
                Ok(AssetBlockRule {
                    id: r.get(0)?,
                    name: r.get(1)?,
                    enabled: r.get::<_, i64>(2)? != 0,
                    kind: r.get(3)?,
                    pattern: r.get(4)?,
                    reason: r.get(5)?,
                    updated_at: r.get(6)?,
                })
            })?;
            rows.collect::<std::result::Result<Vec<_>, _>>()
                .map_err(Into::into)
        })
    }

    pub fn create_asset_block_rule(&self, rule: &SaveAssetBlockRule) -> Result<AssetBlockRule> {
        let kind = rule.kind.trim().to_ascii_lowercase();
        if !matches!(kind.as_str(), "domain" | "ip" | "cidr" | "url") {
            return Err(StorageError::Core(safeguard_core::CoreError::InvalidInput(
                format!("invalid block rule kind: {kind}"),
            )));
        }
        let pattern = rule.pattern.trim();
        if pattern.is_empty() || rule.name.trim().is_empty() {
            return Err(StorageError::Core(safeguard_core::CoreError::InvalidInput(
                "name and pattern are required".into(),
            )));
        }
        let now = Self::now_ts();
        let created = self.with_writer(|conn| {
            conn.execute(
                "INSERT INTO asset_intercept_rules(name, enabled, kind, pattern, reason, updated_at)
                 VALUES (?1, ?2, ?3, ?4, ?5, ?6)
                 ON CONFLICT(name) DO UPDATE SET
                    enabled = excluded.enabled,
                    kind = excluded.kind,
                    pattern = excluded.pattern,
                    reason = excluded.reason,
                    updated_at = excluded.updated_at",
                params![
                    rule.name.trim(),
                    if rule.enabled { 1 } else { 0 },
                    kind,
                    pattern,
                    rule.reason.trim(),
                    now
                ],
            )?;
            conn.query_row(
                "SELECT id, name, enabled, kind, pattern, reason, updated_at
                 FROM asset_intercept_rules WHERE name = ?1",
                [rule.name.trim()],
                |r| {
                    Ok(AssetBlockRule {
                        id: r.get(0)?,
                        name: r.get(1)?,
                        enabled: r.get::<_, i64>(2)? != 0,
                        kind: r.get(3)?,
                        pattern: r.get(4)?,
                        reason: r.get(5)?,
                        updated_at: r.get(6)?,
                    })
                },
            )
            .map_err(Into::into)
        })?;
        self.reload_blacklist_index()?;
        Ok(created)
    }

    pub fn toggle_asset_block_rule(&self, id: i64, enabled: bool) -> Result<bool> {
        let now = Self::now_ts();
        let ok = self.with_writer(|conn| {
            let n = conn.execute(
                "UPDATE asset_intercept_rules SET enabled = ?2, updated_at = ?3 WHERE id = ?1",
                params![id, if enabled { 1 } else { 0 }, now],
            )?;
            Ok(n > 0)
        })?;
        if ok {
            self.reload_blacklist_index()?;
        }
        Ok(ok)
    }

    pub fn delete_asset_block_rule(&self, id: i64) -> Result<bool> {
        let ok = self.with_writer(|conn| {
            let n = conn.execute("DELETE FROM asset_intercept_rules WHERE id = ?1", [id])?;
            Ok(n > 0)
        })?;
        if ok {
            self.reload_blacklist_index()?;
        }
        Ok(ok)
    }

    pub fn insert_llm_call_record(&self, rec: &NewLlmCallRecord) -> Result<i64> {
        let now = Self::now_ts();
        let req_z = if rec.req_json.is_empty() {
            None
        } else {
            Some(compress_inline(rec.req_json.as_bytes())?)
        };
        let resp_z = if rec.resp_json.is_empty() {
            None
        } else {
            Some(compress_inline(rec.resp_json.as_bytes())?)
        };
        self.with_writer(|conn| {
            conn.execute(
                "INSERT INTO llm_call_records(
                    task_id, session_id, profile_id, profile_name, model,
                    input_tokens, output_tokens, cache_read_tokens, latency_ms,
                    status, error, req_zstd, resp_zstd, created_at
                 ) VALUES (?1, ?2, ?3, ?4, ?5, ?6, ?7, ?8, ?9, ?10, ?11, ?12, ?13, ?14)",
                params![
                    rec.task_id,
                    rec.session_id,
                    rec.profile_id,
                    rec.profile_name,
                    rec.model,
                    rec.input_tokens,
                    rec.output_tokens,
                    rec.cache_read_tokens,
                    rec.latency_ms,
                    rec.status,
                    rec.error,
                    req_z.as_deref(),
                    resp_z.as_deref(),
                    now
                ],
            )?;
            Ok(conn.last_insert_rowid())
        })
    }

    pub fn list_llm_call_records(
        &self,
        task_id: Option<i64>,
        limit: usize,
    ) -> Result<Vec<LlmCallRecord>> {
        let cap = limit.clamp(1, 500) as i64;
        self.with_reader(|conn| {
            let mut out = Vec::new();
            let mut stmt = if task_id.is_some() {
                conn.prepare_cached(
                    "SELECT id, task_id, session_id, profile_id, profile_name, model,
                            input_tokens, output_tokens, cache_read_tokens, latency_ms,
                            status, error, created_at
                     FROM llm_call_records WHERE task_id = ?1 ORDER BY id DESC LIMIT ?2",
                )?
            } else {
                conn.prepare_cached(
                    "SELECT id, task_id, session_id, profile_id, profile_name, model,
                            input_tokens, output_tokens, cache_read_tokens, latency_ms,
                            status, error, created_at
                     FROM llm_call_records ORDER BY id DESC LIMIT ?1",
                )?
            };
            let map_row = |r: &rusqlite::Row<'_>| -> rusqlite::Result<LlmCallRecord> {
                Ok(LlmCallRecord {
                    id: r.get(0)?,
                    task_id: r.get(1)?,
                    session_id: r.get(2)?,
                    profile_id: r.get(3)?,
                    profile_name: r.get(4)?,
                    model: r.get(5)?,
                    input_tokens: r.get(6)?,
                    output_tokens: r.get(7)?,
                    cache_read_tokens: r.get(8)?,
                    latency_ms: r.get(9)?,
                    status: r.get(10)?,
                    error: r.get(11)?,
                    created_at: r.get(12)?,
                })
            };
            if let Some(tid) = task_id {
                let rows = stmt.query_map(params![tid, cap], map_row)?;
                for r in rows {
                    out.push(r?);
                }
            } else {
                let rows = stmt.query_map(params![cap], map_row)?;
                for r in rows {
                    out.push(r?);
                }
            }
            Ok(out)
        })
    }

    pub fn get_llm_call_record(&self, id: i64) -> Result<Option<LlmCallRecordDetail>> {
        self.with_reader(|conn| {
            conn.query_row(
                "SELECT id, task_id, session_id, profile_id, profile_name, model,
                        input_tokens, output_tokens, cache_read_tokens, latency_ms,
                        status, error, req_zstd, resp_zstd, created_at
                 FROM llm_call_records WHERE id = ?1",
                [id],
                |r| {
                    let req_b: Option<Vec<u8>> = r.get(12)?;
                    let resp_b: Option<Vec<u8>> = r.get(13)?;
                    let req_json = req_b
                        .as_deref()
                        .and_then(|b| decompress_inline(b).ok())
                        .map(|v| String::from_utf8_lossy(&v).into_owned())
                        .unwrap_or_default();
                    let resp_json = resp_b
                        .as_deref()
                        .and_then(|b| decompress_inline(b).ok())
                        .map(|v| String::from_utf8_lossy(&v).into_owned())
                        .unwrap_or_default();
                    Ok(LlmCallRecordDetail {
                        record: LlmCallRecord {
                            id: r.get(0)?,
                            task_id: r.get(1)?,
                            session_id: r.get(2)?,
                            profile_id: r.get(3)?,
                            profile_name: r.get(4)?,
                            model: r.get(5)?,
                            input_tokens: r.get(6)?,
                            output_tokens: r.get(7)?,
                            cache_read_tokens: r.get(8)?,
                            latency_ms: r.get(9)?,
                            status: r.get(10)?,
                            error: r.get(11)?,
                            created_at: r.get(14)?,
                        },
                        req_json,
                        resp_json,
                    })
                },
            )
            .optional()
            .map_err(Into::into)
        })
    }

    pub fn delete_llm_call_records(&self, task_id: Option<i64>) -> Result<usize> {
        self.with_writer(|conn| {
            let n = if let Some(tid) = task_id {
                conn.execute("DELETE FROM llm_call_records WHERE task_id = ?1", [tid])?
            } else {
                conn.execute("DELETE FROM llm_call_records", [])?
            };
            Ok(n)
        })
    }

    pub fn prune_llm_call_records_retention(
        &self,
        strip_payload_older_secs: i64,
        delete_older_secs: i64,
        keep_full_recent: usize,
    ) -> Result<(usize, usize)> {
        let now = Self::now_ts();
        let strip_cutoff = now.saturating_sub(strip_payload_older_secs.max(3600));
        let delete_cutoff = now.saturating_sub(delete_older_secs.max(86400));
        let keep_n = keep_full_recent.clamp(100, 100_000) as i64;
        self.with_writer(|conn| {
            let stripped = conn.execute(
                "UPDATE llm_call_records
                 SET req_zstd = NULL, resp_zstd = NULL
                 WHERE (req_zstd IS NOT NULL OR resp_zstd IS NOT NULL)
                   AND (created_at < ?1
                        OR id NOT IN (SELECT id FROM llm_call_records ORDER BY id DESC LIMIT ?2))",
                params![strip_cutoff, keep_n],
            )?;
            let deleted = conn.execute(
                "DELETE FROM llm_call_records WHERE created_at < ?1",
                params![delete_cutoff],
            )?;
            Ok((stripped, deleted))
        })
    }

    pub fn daily_token_stats(&self, days: usize) -> Result<Vec<DailyTokenStat>> {
        let cap = days.clamp(1, 90) as i64;
        self.with_reader(|conn| {
            let mut stmt = conn.prepare_cached(
                "SELECT date(created_at, 'unixepoch', 'localtime') AS d,
                        COUNT(*),
                        COALESCE(SUM(input_tokens), 0),
                        COALESCE(SUM(output_tokens), 0),
                        COALESCE(SUM(cache_read_tokens), 0)
                 FROM llm_call_records
                 GROUP BY d
                 ORDER BY d DESC
                 LIMIT ?1",
            )?;
            let rows = stmt.query_map([cap], |r| {
                Ok(DailyTokenStat {
                    day: r.get::<_, Option<String>>(0)?.unwrap_or_default(),
                    calls: r.get(1)?,
                    input_tokens: r.get(2)?,
                    output_tokens: r.get(3)?,
                    cache_read_tokens: r.get(4)?,
                })
            })?;
            rows.collect::<std::result::Result<Vec<_>, _>>()
                .map_err(Into::into)
        })
    }

    pub fn token_stats_by_model(&self, task_id: Option<i64>) -> Result<Vec<ModelTokenStat>> {
        self.with_reader(|conn| {
            let mut out = Vec::new();
            let map_row = |r: &rusqlite::Row<'_>| -> rusqlite::Result<ModelTokenStat> {
                Ok(ModelTokenStat {
                    model: r.get(0)?,
                    calls: r.get(1)?,
                    input_tokens: r.get(2)?,
                    output_tokens: r.get(3)?,
                    cache_read_tokens: r.get(4)?,
                })
            };
            if let Some(tid) = task_id {
                let mut stmt = conn.prepare_cached(
                    "SELECT CASE WHEN model = '' THEN 'unknown' ELSE model END AS m,
                            COUNT(*),
                            COALESCE(SUM(input_tokens), 0),
                            COALESCE(SUM(output_tokens), 0),
                            COALESCE(SUM(cache_read_tokens), 0)
                     FROM llm_call_records WHERE task_id = ?1
                     GROUP BY m ORDER BY (SUM(input_tokens) + SUM(output_tokens)) DESC",
                )?;
                let rows = stmt.query_map([tid], map_row)?;
                for r in rows {
                    out.push(r?);
                }
            } else {
                let mut stmt = conn.prepare_cached(
                    "SELECT CASE WHEN model = '' THEN 'unknown' ELSE model END AS m,
                            COUNT(*),
                            COALESCE(SUM(input_tokens), 0),
                            COALESCE(SUM(output_tokens), 0),
                            COALESCE(SUM(cache_read_tokens), 0)
                     FROM llm_call_records
                     GROUP BY m ORDER BY (SUM(input_tokens) + SUM(output_tokens)) DESC",
                )?;
                let rows = stmt.query_map([], map_row)?;
                for r in rows {
                    out.push(r?);
                }
            }
            Ok(out)
        })
    }

    pub fn task_total_tokens(&self, task_id: i64) -> Result<i64> {
        self.with_reader(|conn| {
            let rec_sum: i64 = conn.query_row(
                "SELECT COALESCE(SUM(input_tokens + output_tokens), 0) FROM llm_call_records WHERE task_id = ?1",
                [task_id],
                |r| r.get(0),
            )?;
            let act_sum: i64 = conn.query_row(
                "SELECT COALESCE(SUM(input_tokens + output_tokens), 0) FROM activity WHERE task_id = ?1",
                [task_id],
                |r| r.get(0),
            )?;
            Ok(rec_sum.max(act_sum))
        })
    }

    pub fn today_total_tokens(&self) -> Result<i64> {
        self.with_reader(|conn| {
            let rec_sum: i64 = conn.query_row(
                "SELECT COALESCE(SUM(input_tokens + output_tokens), 0)
                 FROM llm_call_records
                 WHERE date(created_at, 'unixepoch', 'localtime') = date('now', 'localtime')",
                [],
                |r| r.get(0),
            )?;
            let act_sum: i64 = conn.query_row(
                "SELECT COALESCE(SUM(input_tokens + output_tokens), 0)
                 FROM activity
                 WHERE date(created_at, 'unixepoch', 'localtime') = date('now', 'localtime')",
                [],
                |r| r.get(0),
            )?;
            Ok(rec_sum.max(act_sum))
        })
    }

    pub fn list_commands(&self, task_id: Option<i64>, tool: Option<&str>, limit: usize) -> Result<Vec<CommandAuditRow>> {
        let cap = limit.clamp(1, 500) as i64;
        self.with_reader(|conn| {
            let mut stmt = conn.prepare_cached(
                "SELECT id, task_id, node_id, worker, tool, is_error, summary,
                        detail_inline, detail_blob, created_at
                 FROM activity
                 WHERE kind = 'tool_use'
                   AND (?1 IS NULL OR task_id = ?1)
                   AND (?2 IS NULL OR tool = ?2)
                 ORDER BY id DESC LIMIT ?3",
            )?;
            let tool_opt = tool.map(str::trim).filter(|s| !s.is_empty());
            let rows = stmt.query_map(params![task_id, tool_opt, cap], |r| {
                let inline: Option<String> = r.get(7)?;
                let blob: Option<Vec<u8>> = r.get(8)?;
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
                Ok(CommandAuditRow {
                    id: r.get(0)?,
                    task_id: r.get(1)?,
                    node_id: r.get(2)?,
                    worker: r.get(3)?,
                    tool: r.get(4)?,
                    is_error: r.get::<_, i64>(5)? != 0,
                    summary: r.get(6)?,
                    detail,
                    created_at: r.get(9)?,
                })
            })?;
            rows.collect::<std::result::Result<Vec<_>, _>>()
                .map_err(Into::into)
        })
    }

    pub fn tool_call_stats(&self) -> Result<Vec<ToolStatRow>> {
        self.with_reader(|conn| {
            let mut stmt = conn.prepare_cached(
                "SELECT tool,
                        COUNT(*) AS total_calls,
                        COALESCE(SUM(CASE WHEN is_error != 0 THEN 1 ELSE 0 END), 0) AS err_calls
                 FROM activity
                 WHERE kind = 'tool_result' AND tool != ''
                 GROUP BY tool
                 ORDER BY total_calls DESC
                 LIMIT 50",
            )?;
            let rows = stmt.query_map([], |r| {
                Ok(ToolStatRow {
                    tool: r.get(0)?,
                    total_calls: r.get(1)?,
                    error_calls: r.get(2)?,
                })
            })?;
            rows.collect::<std::result::Result<Vec<_>, _>>()
                .map_err(Into::into)
        })
    }

    pub fn list_finding_groups(&self, task_id: Option<i64>) -> Result<Vec<FindingGroup>> {
        self.with_reader(|conn| {
            let mut stmt = conn.prepare_cached(
                "SELECT vuln_type,
                        MAX(CASE severity
                            WHEN 'critical' THEN 4 WHEN 'high' THEN 3
                            WHEN 'medium' THEN 2 WHEN 'low' THEN 1 ELSE 0 END) AS sev_rank,
                        COUNT(*) AS cnt,
                        COALESCE(SUM(CASE WHEN status IN ('open','confirmed') THEN 1 ELSE 0 END), 0) AS open_cnt,
                        MAX(updated_at) AS latest
                 FROM findings
                 WHERE (?1 IS NULL OR task_id = ?1)
                 GROUP BY vuln_type
                 ORDER BY sev_rank DESC, cnt DESC",
            )?;
            let rows = stmt.query_map([task_id], |r| {
                let rank: i64 = r.get(1)?;
                let max_severity = match rank {
                    4 => Severity::Critical,
                    3 => Severity::High,
                    2 => Severity::Medium,
                    1 => Severity::Low,
                    _ => Severity::Info,
                };
                Ok(FindingGroup {
                    vuln_type: r.get(0)?,
                    max_severity,
                    count: r.get(2)?,
                    open_count: r.get(3)?,
                    latest_at: r.get(4)?,
                })
            })?;
            rows.collect::<std::result::Result<Vec<_>, _>>()
                .map_err(Into::into)
        })
    }

    pub fn list_finding_asset_tree(&self, task_id: Option<i64>) -> Result<Vec<FindingAssetTreeNode>> {
        self.with_reader(|conn| {
            let mut stmt = conn.prepare_cached(
                "SELECT f.asset_id,
                        COALESCE(a.host, 'unlinked') AS host,
                        COUNT(*) AS cnt,
                        COALESCE(SUM(CASE WHEN f.severity IN ('critical','high') THEN 1 ELSE 0 END), 0) AS ch_cnt,
                        MAX(f.updated_at) AS latest
                 FROM findings f
                 LEFT JOIN assets a ON a.id = f.asset_id
                 WHERE (?1 IS NULL OR f.task_id = ?1)
                 GROUP BY f.asset_id, host
                 ORDER BY ch_cnt DESC, cnt DESC",
            )?;
            let rows = stmt.query_map([task_id], |r| {
                Ok(FindingAssetTreeNode {
                    asset_id: r.get(0)?,
                    host: r.get(1)?,
                    count: r.get(2)?,
                    critical_high: r.get(3)?,
                    latest_at: r.get(4)?,
                })
            })?;
            rows.collect::<std::result::Result<Vec<_>, _>>()
                .map_err(Into::into)
        })
    }

    pub fn update_finding_traffic_note(
        &self,
        finding_id: i64,
        traffic_id: i64,
        note: &str,
        sort_order: Option<i32>,
    ) -> Result<bool> {
        self.with_writer(|conn| {
            let n = if let Some(ord) = sort_order {
                conn.execute(
                    "UPDATE finding_traffic_links SET note = ?3, sort_order = ?4
                     WHERE finding_id = ?1 AND traffic_id = ?2",
                    params![finding_id, traffic_id, note.trim(), ord],
                )?
            } else {
                conn.execute(
                    "UPDATE finding_traffic_links SET note = ?3
                     WHERE finding_id = ?1 AND traffic_id = ?2",
                    params![finding_id, traffic_id, note.trim()],
                )?
            };
            Ok(n > 0)
        })
    }

    pub fn unpin_finding_traffic(&self, finding_id: i64, traffic_id: i64) -> Result<bool> {
        self.with_writer(|conn| {
            let n = conn.execute(
                "DELETE FROM finding_traffic_links WHERE finding_id = ?1 AND traffic_id = ?2",
                params![finding_id, traffic_id],
            )?;
            Ok(n > 0)
        })
    }
}
