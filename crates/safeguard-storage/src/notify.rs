use rusqlite::{OptionalExtension, params};
use serde::{Deserialize, Serialize};

use crate::db::Storage;
use crate::error::{Result, StorageError};

#[derive(Debug, Clone, Serialize, Deserialize)]
pub struct NotifyChannel {
    pub id: i64,
    pub name: String,
    pub kind: String,
    pub enabled: bool,
    pub mode: String,
    pub min_severity: String,
    pub rate_per_min: i32,
    pub include_kw: String,
    pub exclude_kw: String,
    pub on_status_change: bool,
    pub config_json: String,
    pub updated_at: i64,
}

#[derive(Debug, Clone, Deserialize)]
pub struct SaveNotifyChannel {
    pub name: String,
    pub kind: String,
    #[serde(default = "default_true")]
    pub enabled: bool,
    #[serde(default = "default_mode")]
    pub mode: String,
    #[serde(default = "default_sev")]
    pub min_severity: String,
    #[serde(default = "default_rate")]
    pub rate_per_min: i32,
    #[serde(default)]
    pub include_kw: String,
    #[serde(default)]
    pub exclude_kw: String,
    #[serde(default)]
    pub on_status_change: bool,
    #[serde(default = "default_obj")]
    pub config_json: String,
}

fn default_true() -> bool {
    true
}
fn default_mode() -> String {
    "realtime".into()
}
fn default_sev() -> String {
    "medium".into()
}
fn default_rate() -> i32 {
    20
}
fn default_obj() -> String {
    "{}".into()
}

#[derive(Debug, Clone, Serialize, Deserialize)]
pub struct NotifyEvent {
    pub id: i64,
    pub finding_id: Option<i64>,
    pub event_type: String,
    pub payload_json: String,
    pub created_at: i64,
}

#[derive(Debug, Clone, Serialize, Deserialize)]
pub struct NotifyDelivery {
    pub id: i64,
    pub event_id: i64,
    pub channel_id: i64,
    pub channel_name: String,
    pub status: String,
    pub attempts: i32,
    pub next_attempt_at: i64,
    pub last_error: String,
    pub created_at: i64,
    pub sent_at: Option<i64>,
    pub event_payload: String,
}

pub fn severity_rank(s: &str) -> u8 {
    match s.trim().to_ascii_lowercase().as_str() {
        "critical" => 5,
        "high" => 4,
        "medium" => 3,
        "low" => 2,
        "info" => 1,
        _ => 0,
    }
}

impl Storage {
    pub fn save_notify_channel(
        &self,
        id: Option<i64>,
        ch: &SaveNotifyChannel,
    ) -> Result<NotifyChannel> {
        let kind = ch.kind.trim().to_ascii_lowercase();
        if !matches!(
            kind.as_str(),
            "dingtalk" | "feishu" | "wecom" | "telegram" | "webhook" | "email"
        ) {
            return Err(StorageError::Core(
                safeguard_core::CoreError::InvalidInput(format!("invalid channel kind: {kind}")),
            ));
        }
        let min_sev = ch.min_severity.trim().to_ascii_lowercase();
        if severity_rank(&min_sev) == 0 {
            return Err(StorageError::Core(
                safeguard_core::CoreError::InvalidInput(format!(
                    "invalid min_severity: '{}' (must be critical|high|medium|low|info)",
                    ch.min_severity
                )),
            ));
        }
        let mode = if ch.mode.eq_ignore_ascii_case("digest") {
            "digest"
        } else {
            "realtime"
        };
        let now = Self::now_ts();
        self.with_writer(|conn| {
            let cid = if let Some(eid) = id {
                conn.execute(
                    "UPDATE notification_channels SET
                        name = ?2, kind = ?3, enabled = ?4, mode = ?5, min_severity = ?6,
                        rate_per_min = ?7, include_kw = ?8, exclude_kw = ?9,
                        on_status_change = ?10, config_json = ?11, updated_at = ?12
                     WHERE id = ?1",
                    params![
                        eid,
                        ch.name.trim(),
                        kind,
                        if ch.enabled { 1 } else { 0 },
                        mode,
                        min_sev,
                        ch.rate_per_min.max(0),
                        ch.include_kw.trim(),
                        ch.exclude_kw.trim(),
                        if ch.on_status_change { 1 } else { 0 },
                        ch.config_json,
                        now
                    ],
                )?;
                eid
            } else {
                conn.execute(
                    "INSERT INTO notification_channels(
                        name, kind, enabled, mode, min_severity, rate_per_min,
                        include_kw, exclude_kw, on_status_change, config_json, updated_at
                     ) VALUES (?1, ?2, ?3, ?4, ?5, ?6, ?7, ?8, ?9, ?10, ?11)",
                    params![
                        ch.name.trim(),
                        kind,
                        if ch.enabled { 1 } else { 0 },
                        mode,
                        min_sev,
                        ch.rate_per_min.max(0),
                        ch.include_kw.trim(),
                        ch.exclude_kw.trim(),
                        if ch.on_status_change { 1 } else { 0 },
                        ch.config_json,
                        now
                    ],
                )?;
                conn.last_insert_rowid()
            };
            conn.query_row(
                "SELECT id, name, kind, enabled, mode, min_severity, rate_per_min,
                        include_kw, exclude_kw, on_status_change, config_json, updated_at
                 FROM notification_channels WHERE id = ?1",
                [cid],
                scan_notify_channel,
            )
            .map_err(Into::into)
        })
    }

    pub fn get_notify_channel(&self, id: i64) -> Result<Option<NotifyChannel>> {
        self.with_reader(|conn| {
            conn.query_row(
                "SELECT id, name, kind, enabled, mode, min_severity, rate_per_min,
                        include_kw, exclude_kw, on_status_change, config_json, updated_at
                 FROM notification_channels WHERE id = ?1",
                [id],
                scan_notify_channel,
            )
            .optional()
            .map_err(Into::into)
        })
    }

    pub fn list_notify_channels(&self) -> Result<Vec<NotifyChannel>> {
        self.with_reader(|conn| {
            let mut stmt = conn.prepare_cached(
                "SELECT id, name, kind, enabled, mode, min_severity, rate_per_min,
                        include_kw, exclude_kw, on_status_change, config_json, updated_at
                 FROM notification_channels ORDER BY id ASC",
            )?;
            let rows = stmt.query_map([], scan_notify_channel)?;
            rows.collect::<std::result::Result<Vec<_>, _>>()
                .map_err(Into::into)
        })
    }

    pub fn delete_notify_channel(&self, id: i64) -> Result<bool> {
        self.with_writer(|conn| {
            Ok(conn.execute("DELETE FROM notification_channels WHERE id = ?1", [id])? > 0)
        })
    }

    pub fn list_unmaterialized_notify_events(&self, after_id: i64) -> Result<Vec<NotifyEvent>> {
        self.with_reader(|conn| {
            let mut stmt = conn.prepare_cached(
                "SELECT id, finding_id, event_type, payload_json, created_at
                 FROM notification_events WHERE id > ?1 ORDER BY id ASC LIMIT 200",
            )?;
            let rows = stmt.query_map([after_id], |r| {
                Ok(NotifyEvent {
                    id: r.get(0)?,
                    finding_id: r.get(1)?,
                    event_type: r.get(2)?,
                    payload_json: r.get(3)?,
                    created_at: r.get(4)?,
                })
            })?;
            rows.collect::<std::result::Result<Vec<_>, _>>()
                .map_err(Into::into)
        })
    }

    pub fn insert_notify_event(
        &self,
        finding_id: Option<i64>,
        event_type: &str,
        payload_json: &str,
    ) -> Result<i64> {
        let now = Self::now_ts();
        self.with_writer(|conn| {
            conn.execute(
                "INSERT INTO notification_events(finding_id, event_type, payload_json, created_at)
                 VALUES (?1, ?2, ?3, ?4)",
                params![finding_id, event_type.trim(), payload_json, now],
            )?;
            Ok(conn.last_insert_rowid())
        })
    }

    pub fn insert_notify_delivery(&self, event_id: i64, channel_id: i64) -> Result<()> {
        let now = Self::now_ts();
        self.with_writer(|conn| {
            conn.execute(
                "INSERT INTO notification_deliveries(event_id, channel_id, status, attempts, next_attempt_at, last_error, created_at)
                 VALUES (?1, ?2, 'pending', 0, ?3, '', ?3) ON CONFLICT DO NOTHING",
                params![event_id, channel_id, now],
            )?;
            Ok(())
        })
    }

    pub fn claim_due_deliveries(
        &self,
        channel_id: i64,
        limit: usize,
        lease_secs: i64,
    ) -> Result<Vec<NotifyDelivery>> {
        if limit == 0 {
            return Ok(Vec::new());
        }
        let now = Self::now_ts();
        let lease_until = now + lease_secs.max(10);
        self.with_writer(|conn| {
            let tx = conn.transaction_with_behavior(rusqlite::TransactionBehavior::Immediate)?;
            // Fail any expired 'sending' rows that have already exhausted retry attempts.
            tx.execute(
                "UPDATE notification_deliveries
                 SET status = 'failed', last_error = CASE WHEN last_error = '' THEN 'delivery lease expired repeatedly' ELSE last_error END
                 WHERE channel_id = ?1 AND status = 'sending' AND next_attempt_at <= ?2 AND attempts >= 3",
                params![channel_id, now],
            )?;
            let ids: Vec<i64> = {
                let mut stmt = tx.prepare_cached(
                    "SELECT id FROM notification_deliveries
                     WHERE channel_id = ?1
                       AND ((status = 'pending' AND next_attempt_at <= ?2)
                            OR (status = 'sending' AND next_attempt_at <= ?2 AND attempts < 3))
                     ORDER BY id ASC LIMIT ?3",
                )?;
                let rows = stmt.query_map(params![channel_id, now, limit as i64], |r| r.get(0))?;
                rows.collect::<std::result::Result<Vec<_>, _>>()?
            };
            if ids.is_empty() {
                tx.commit()?;
                return Ok(Vec::new());
            }
            {
                let mut upd = tx.prepare_cached(
                    "UPDATE notification_deliveries
                     SET attempts = CASE WHEN status = 'sending' THEN attempts + 1 ELSE attempts END,
                         status = 'sending',
                         next_attempt_at = ?2
                     WHERE id = ?1",
                )?;
                for id in &ids {
                    upd.execute(params![id, lease_until])?;
                }
            }
            let mut out = Vec::with_capacity(ids.len());
            {
                let mut sel = tx.prepare_cached(
                    "SELECT d.id, d.event_id, d.channel_id, c.name, d.status, d.attempts,
                            d.next_attempt_at, d.last_error, d.created_at, d.sent_at, e.payload_json
                     FROM notification_deliveries d
                     INNER JOIN notification_channels c ON c.id = d.channel_id
                     INNER JOIN notification_events e ON e.id = d.event_id
                     WHERE d.id = ?1",
                )?;
                for id in ids {
                    out.push(sel.query_row([id], scan_notify_delivery)?);
                }
            }
            tx.commit()?;
            Ok(out)
        })
    }

    pub fn mark_delivery_sent(&self, id: i64) -> Result<()> {
        let now = Self::now_ts();
        self.with_writer(|conn| {
            conn.execute(
                "UPDATE notification_deliveries SET status = 'sent', sent_at = ?2, last_error = ''
                 WHERE id = ?1 AND status = 'sending'",
                params![id, now],
            )?;
            Ok(())
        })
    }

    pub fn defer_delivery_without_attempt(&self, id: i64) -> Result<()> {
        let now = Self::now_ts();
        self.with_writer(|conn| {
            conn.execute(
                "UPDATE notification_deliveries SET status = 'pending', next_attempt_at = ?2
                 WHERE id = ?1 AND status = 'sending'",
                params![id, now + 5],
            )?;
            Ok(())
        })
    }

    pub fn mark_delivery_error(&self, id: i64, err_msg: &str, permanent: bool) -> Result<()> {
        let now = Self::now_ts();
        self.with_writer(|conn| {
            let attempts: i32 = conn
                .query_row(
                    "SELECT attempts FROM notification_deliveries WHERE id = ?1",
                    [id],
                    |r| r.get(0),
                )
                .unwrap_or(0)
                + 1;
            let final_fail = permanent || attempts >= 3;
            let status = if final_fail { "failed" } else { "pending" };
            let next_at = now + (15 * (1i64 << attempts.min(5)));
            conn.execute(
                "UPDATE notification_deliveries SET status = ?2, attempts = ?3, next_attempt_at = ?4, last_error = ?5
                 WHERE id = ?1 AND status = 'sending'",
                params![id, status, attempts, next_at, err_msg],
            )?;
            Ok(())
        })
    }

    pub fn retry_delivery(&self, id: i64) -> Result<bool> {
        let now = Self::now_ts();
        self.with_writer(|conn| {
            Ok(conn.execute(
                "UPDATE notification_deliveries SET status = 'pending', attempts = 0, next_attempt_at = ?2, last_error = '' WHERE id = ?1",
                params![id, now],
            )? > 0)
        })
    }

    pub fn list_notify_deliveries(
        &self,
        channel_id: Option<i64>,
        status: Option<&str>,
        limit: usize,
    ) -> Result<Vec<NotifyDelivery>> {
        let lim = limit.clamp(1, 200) as i64;
        self.with_reader(|conn| {
            let mut stmt = conn.prepare(
                "SELECT d.id, d.event_id, d.channel_id, c.name, d.status, d.attempts,
                        d.next_attempt_at, d.last_error, d.created_at, d.sent_at, e.payload_json
                 FROM notification_deliveries d
                 INNER JOIN notification_channels c ON c.id = d.channel_id
                 INNER JOIN notification_events e ON e.id = d.event_id
                 WHERE (?1 IS NULL OR d.channel_id = ?1)
                   AND (?2 IS NULL OR d.status = ?2)
                 ORDER BY d.id DESC LIMIT ?3",
            )?;
            let rows = stmt.query_map(params![channel_id, status, lim], scan_notify_delivery)?;
            rows.collect::<std::result::Result<Vec<_>, _>>()
                .map_err(Into::into)
        })
    }
}

fn scan_notify_channel(r: &rusqlite::Row<'_>) -> rusqlite::Result<NotifyChannel> {
    Ok(NotifyChannel {
        id: r.get(0)?,
        name: r.get(1)?,
        kind: r.get(2)?,
        enabled: r.get::<_, i64>(3)? != 0,
        mode: r.get(4)?,
        min_severity: r.get(5)?,
        rate_per_min: r.get(6)?,
        include_kw: r.get(7)?,
        exclude_kw: r.get(8)?,
        on_status_change: r.get::<_, i64>(9)? != 0,
        config_json: r.get(10)?,
        updated_at: r.get(11)?,
    })
}

fn scan_notify_delivery(r: &rusqlite::Row<'_>) -> rusqlite::Result<NotifyDelivery> {
    Ok(NotifyDelivery {
        id: r.get(0)?,
        event_id: r.get(1)?,
        channel_id: r.get(2)?,
        channel_name: r.get(3)?,
        status: r.get(4)?,
        attempts: r.get(5)?,
        next_attempt_at: r.get(6)?,
        last_error: r.get(7)?,
        created_at: r.get(8)?,
        sent_at: r.get(9)?,
        event_payload: r.get(10)?,
    })
}
