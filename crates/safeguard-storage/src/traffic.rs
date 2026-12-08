use std::path::PathBuf;

use rusqlite::{OptionalExtension, ToSql, params};
use serde::Serialize;

use crate::blob::TRAFFIC_INLINE_MAX;
use crate::db::Storage;
use crate::error::Result;

const MAX_INDEX_BODY: usize = 512 * 1024;
const MIN_TRIGRAM_LEN: usize = 3;

type PruneCandidate = (i64, Option<Vec<u8>>, Option<Vec<u8>>);

#[derive(Debug, Clone)]
pub struct CapturedTraffic {
    pub ts: i64,
    pub host: String,
    pub method: String,
    pub url: String,
    pub status: u16,
    pub content_type: String,
    pub req_head: String,
    pub req_body: Vec<u8>,
    pub resp_head: String,
    pub resp_body: Vec<u8>,
}

#[derive(Debug, Clone, Serialize)]
pub struct TrafficSummary {
    pub id: i64,
    pub ts: i64,
    pub host: String,
    pub method: String,
    pub url: String,
    pub status: u16,
    pub content_type: String,
    pub req_len: u64,
    pub resp_len: u64,
}

#[derive(Debug, Clone, Serialize)]
pub struct TrafficDetail {
    pub id: i64,
    pub ts: i64,
    pub host: String,
    pub method: String,
    pub url: String,
    pub status: u16,
    pub content_type: String,
    pub req_head: String,
    pub req_body: String,
    pub req_blob_hex: Option<String>,
    pub resp_head: String,
    pub resp_body: String,
    pub resp_blob_hex: Option<String>,
}

#[derive(Debug, Clone, Default)]
pub struct TrafficFilter {
    pub host: Option<String>,
    pub method: Option<String>,
    pub status: Option<u16>,
    pub query: Option<String>,
    pub limit: Option<usize>,
    pub offset: Option<usize>,
}

impl Storage {
    pub fn insert_traffic_batch(&self, batch: &[CapturedTraffic]) -> Result<Vec<i64>> {
        if batch.is_empty() {
            return Ok(Vec::new());
        }
        let fts_enabled = self.fts_enabled;
        self.with_writer(|conn| {
            let tx = conn.transaction()?;
            let mut ids = Vec::with_capacity(batch.len());

            let mut stmt_ins = tx.prepare_cached(
                "INSERT INTO traffic_exchanges(
                    ts, host, method, url, status, content_type, req_len, resp_len,
                    req_head, req_body_inline, req_body_blob, resp_head, resp_body_inline, resp_body_blob
                 ) VALUES (?1, ?2, ?3, ?4, ?5, ?6, ?7, ?8, ?9, ?10, ?11, ?12, ?13, ?14)",
            )?;

            let mut stmt_fts = if fts_enabled {
                Some(tx.prepare_cached(
                    "INSERT INTO traffic_fts(rowid, content) VALUES (?1, ?2)",
                )?)
            } else {
                None
            };

            for item in batch {
                let (req_inline, req_blob): (Option<&[u8]>, Option<Vec<u8>>) =
                    if item.req_body.len() <= TRAFFIC_INLINE_MAX {
                        (Some(&item.req_body), None)
                    } else {
                        let b = self.blobs.put_tx(&tx, &item.req_body, item.ts)?;
                        (None, Some(b.hash.to_vec()))
                    };

                let (resp_inline, resp_blob): (Option<&[u8]>, Option<Vec<u8>>) =
                    if item.resp_body.len() <= TRAFFIC_INLINE_MAX {
                        (Some(&item.resp_body), None)
                    } else {
                        let b = self.blobs.put_tx(&tx, &item.resp_body, item.ts)?;
                        (None, Some(b.hash.to_vec()))
                    };

                stmt_ins.execute(params![
                    item.ts,
                    item.host,
                    item.method,
                    item.url,
                    item.status as i64,
                    item.content_type,
                    item.req_body.len() as i64,
                    item.resp_body.len() as i64,
                    item.req_head,
                    req_inline,
                    req_blob.as_deref(),
                    item.resp_head,
                    resp_inline,
                    resp_blob.as_deref()
                ])?;
                let rowid = tx.last_insert_rowid();
                ids.push(rowid);

                if let Some(fts) = stmt_fts.as_mut() {
                    let text = build_fts_text(item);
                    if !text.is_empty() {
                        fts.execute(params![rowid, text])?;
                    }
                }
            }

            drop(stmt_ins);
            drop(stmt_fts);
            tx.commit()?;
            Ok(ids)
        })
    }

    pub fn list_traffic(&self, filter: &TrafficFilter) -> Result<Vec<TrafficSummary>> {
        let limit = filter.limit.unwrap_or(100).clamp(1, 500) as i64;
        let offset = filter.offset.unwrap_or(0) as i64;

        let mut conds: Vec<String> = Vec::new();
        let mut binds: Vec<Box<dyn ToSql>> = Vec::new();

        if let Some(h) = filter.host.as_ref().map(|s| s.trim()).filter(|s| !s.is_empty()) {
            binds.push(Box::new(h.to_string()));
            conds.push(format!("t.host = ?{}", binds.len()));
        }
        if let Some(m) = filter.method.as_ref().map(|s| s.trim()).filter(|s| !s.is_empty()) {
            binds.push(Box::new(m.to_ascii_uppercase()));
            conds.push(format!("t.method = ?{}", binds.len()));
        }
        if let Some(st) = filter.status {
            binds.push(Box::new(st as i64));
            conds.push(format!("t.status = ?{}", binds.len()));
        }
        if let Some(q) = filter.query.as_ref().map(|s| s.trim()).filter(|s| !s.is_empty()) {
            if self.fts_enabled && q.chars().count() >= MIN_TRIGRAM_LEN {
                let escaped = q.replace('"', "\"\"");
                binds.push(Box::new(format!("\"{escaped}\"")));
                conds.push(format!(
                    "t.id IN (SELECT rowid FROM traffic_fts WHERE traffic_fts MATCH ?{})",
                    binds.len()
                ));
            } else {
                let pat = format!("%{q}%");
                binds.push(Box::new(pat.clone()));
                let p1 = binds.len();
                binds.push(Box::new(pat));
                let p2 = binds.len();
                conds.push(format!("(t.url LIKE ?{p1} OR t.host LIKE ?{p2})"));
            }
        }

        let where_clause = if conds.is_empty() {
            String::new()
        } else {
            format!(" WHERE {}", conds.join(" AND "))
        };

        binds.push(Box::new(limit));
        let lim_idx = binds.len();
        binds.push(Box::new(offset));
        let off_idx = binds.len();
        let sql = format!(
            "SELECT t.id, t.ts, t.host, t.method, t.url, t.status, t.content_type, t.req_len, t.resp_len
             FROM traffic_exchanges t{where_clause}
             ORDER BY t.id DESC LIMIT ?{lim_idx} OFFSET ?{off_idx}"
        );

        self.with_reader(|conn| {
            let mut stmt = conn.prepare(&sql)?;
            let param_refs: Vec<&dyn ToSql> = binds.iter().map(|b| b.as_ref()).collect();
            let rows = stmt.query_map(param_refs.as_slice(), |r| {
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

    pub fn get_traffic_detail(&self, id: i64) -> Result<Option<TrafficDetail>> {
        self.with_reader(|conn| {
            conn.query_row(
                "SELECT id, ts, host, method, url, status, content_type,
                        req_head, req_body_inline, req_body_blob,
                        resp_head, resp_body_inline, resp_body_blob
                 FROM traffic_exchanges WHERE id = ?1",
                [id],
                |r| {
                    let req_inline: Option<Vec<u8>> = r.get(8)?;
                    let req_blob: Option<Vec<u8>> = r.get(9)?;
                    let resp_inline: Option<Vec<u8>> = r.get(11)?;
                    let resp_blob: Option<Vec<u8>> = r.get(12)?;

                    let req_blob_hex = req_blob.as_deref().map(crate::blob::encode_hex);
                    let resp_blob_hex = resp_blob.as_deref().map(crate::blob::encode_hex);

                    Ok(TrafficDetail {
                        id: r.get(0)?,
                        ts: r.get(1)?,
                        host: r.get(2)?,
                        method: r.get(3)?,
                        url: r.get(4)?,
                        status: r.get::<_, i64>(5)?.clamp(0, 65535) as u16,
                        content_type: r.get(6)?,
                        req_head: r.get(7)?,
                        req_body: resolve_body(&self.blobs, req_inline, req_blob),
                        req_blob_hex,
                        resp_head: r.get(10)?,
                        resp_body: resolve_body(&self.blobs, resp_inline, resp_blob),
                        resp_blob_hex,
                    })
                },
            )
            .optional()
            .map_err(Into::into)
        })
    }

    pub fn read_traffic_blob_slice(
        &self,
        hash_hex: &str,
        offset: usize,
        limit: usize,
    ) -> Result<(String, usize, bool)> {
        let bytes = decode_hex(hash_hex).ok_or_else(|| {
            crate::error::StorageError::Corrupt("invalid hex blob hash".into())
        })?;
        let raw = self.blobs.get(&bytes)?;
        let total = raw.len();
        let start = offset.min(total);
        let cap = limit.clamp(1, 32 * 1024);
        let end = (start + cap).min(total);
        let chunk = String::from_utf8_lossy(&raw[start..end]).into_owned();
        let has_more = end < total;
        Ok((chunk, total, has_more))
    }

    /// Enforce disk quota for traffic blobs + exchanges, deleting oldest exchanges and
    /// unreferenced `.zst` shards and returning reclaimed pages via incremental vacuum.
    pub fn prune_traffic_to_quota(&self, max_bytes_override: Option<u64>) -> Result<usize> {
        let cap = max_bytes_override.unwrap_or(self.max_traffic_bytes);
        if cap == 0 {
            return Ok(0);
        }
        let fts_enabled = self.fts_enabled;
        let mut deleted_rows = 0usize;

        self.with_writer(|conn| {
            let stored = self.blobs.total_stored_bytes(conn)?;
            if stored <= cap {
                return Ok(0);
            }

            let mut to_unlink: Vec<PathBuf> = Vec::new();
            let tx = conn.transaction_with_behavior(rusqlite::TransactionBehavior::Immediate)?;
            let mut current_bytes = stored;

            let candidates: Vec<PruneCandidate> = {
                let mut stmt = tx.prepare(
                    "SELECT id, req_body_blob, resp_body_blob
                     FROM traffic_exchanges
                     WHERE (req_body_blob IS NOT NULL OR resp_body_blob IS NOT NULL)
                       AND id NOT IN (SELECT traffic_id FROM finding_traffic_links)
                     ORDER BY ts ASC, id ASC LIMIT 5000",
                )?;
                let rows = stmt.query_map([], |r| Ok((r.get(0)?, r.get(1)?, r.get(2)?)))?;
                rows.collect::<std::result::Result<Vec<_>, _>>()?
            };

            let mut del_stmt = tx.prepare_cached("DELETE FROM traffic_exchanges WHERE id = ?1")?;
            let mut del_fts = if fts_enabled {
                Some(tx.prepare_cached("DELETE FROM traffic_fts WHERE rowid = ?1")?)
            } else {
                None
            };

            for (id, req_b, resp_b) in candidates {
                if current_bytes <= cap {
                    break;
                }
                for hash in [req_b, resp_b].into_iter().flatten() {
                    let stored_sz: i64 = tx
                        .query_row(
                            "SELECT stored_len FROM blob_objects WHERE hash = ?1",
                            [&hash[..]],
                            |r| r.get(0),
                        )
                        .optional()?
                        .unwrap_or(0);
                    if let Some(path) = self.blobs.release_tx(&tx, &hash)? {
                        current_bytes = current_bytes.saturating_sub(stored_sz.max(0) as u64);
                        to_unlink.push(path);
                    }
                }
                del_stmt.execute([id])?;
                if let Some(fts) = del_fts.as_mut()
                    && let Err(e) = fts.execute([id])
                {
                    eprintln!("safeguard-storage: failed to delete traffic_fts rowid {id}: {e}");
                }
                deleted_rows += 1;
            }

            drop(del_stmt);
            drop(del_fts);
            tx.commit()?;

            // Unlink unreferenced shards while still holding the writer mutex so no concurrent
            // put_tx can observe a stale shard file before unlink completes.
            for path in to_unlink {
                let _ = std::fs::remove_file(path);
            }

            if deleted_rows > 0 {
                let _ = conn.execute_batch("PRAGMA incremental_vacuum(256);");
            }
            Ok(deleted_rows)
        })?;

        Ok(deleted_rows)
    }
}

fn resolve_body(
    blobs: &crate::blob::BlobStore,
    inline: Option<Vec<u8>>,
    blob: Option<Vec<u8>>,
) -> String {
    if let Some(raw) = inline {
        return String::from_utf8_lossy(&raw).into_owned();
    }
    if let Some(hash) = blob {
        return blobs
            .get(&hash)
            .map(|raw| String::from_utf8_lossy(&raw).into_owned())
            .unwrap_or_else(|_| "<blob unavailable>".to_string());
    }
    String::new()
}

fn build_fts_text(item: &CapturedTraffic) -> String {
    let mut out = String::new();
    out.push_str(&item.method);
    out.push(' ');
    out.push_str(&item.url);
    out.push('\n');
    out.push_str(&item.req_head);
    if !item.req_body.is_empty()
        && item.req_body.len() <= MAX_INDEX_BODY
        && let Ok(s) = std::str::from_utf8(&item.req_body)
    {
        out.push('\n');
        out.push_str(s);
    }
    out.push('\n');
    out.push_str(&item.resp_head);
    if !item.resp_body.is_empty()
        && item.resp_body.len() <= MAX_INDEX_BODY
        && let Ok(s) = std::str::from_utf8(&item.resp_body)
    {
        out.push('\n');
        out.push_str(s);
    }
    out
}

fn decode_hex(s: &str) -> Option<Vec<u8>> {
    let clean = s.trim();
    if clean.len() != 64 || !clean.len().is_multiple_of(2) {
        return None;
    }
    let mut out = Vec::with_capacity(clean.len() / 2);
    for i in (0..clean.len()).step_by(2) {
        let byte = u8::from_str_radix(&clean[i..i + 2], 16).ok()?;
        out.push(byte);
    }
    Some(out)
}
