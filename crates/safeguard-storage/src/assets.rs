use std::collections::{HashMap, HashSet};
use std::sync::Arc;

use rusqlite::{OptionalExtension, ToSql, params};
use safeguard_core::asset::{
    Asset, AssetCategory, AssetCounts, AssetFilter, AssetInput, AssetKind, AssetProps,
    AssetTriageStatus, Collection, Company, CompanyScope, ScopeKind, canonical_asset_key,
    classify_asset, extract_root_domain, format_ip_bytes, normalize_company_nkey, parse_ip_bytes,
};
use safeguard_core::scope::ScopeIndex;

use crate::blob::{compress_inline, decompress_inline};
use crate::db::Storage;
use crate::error::{Result, StorageError};

#[derive(Debug, Clone, Default)]
pub struct BatchUpsertOptions {
    pub task_id: Option<i64>,
    pub source_node_id: Option<i64>,
    pub collection_id: Option<i64>,
    pub link_parents: bool,
}

#[derive(Debug, Clone, serde::Serialize)]
pub struct BatchUpsertReport {
    pub inserted: usize,
    pub updated: usize,
    pub asset_ids: Vec<i64>,
}

#[derive(Debug, Clone, serde::Serialize)]
pub struct AssetCategorySummary {
    pub category: String,
    pub label: String,
    pub description: String,
    pub total: u64,
    pub unprocessed: u64,
    pub processing: u64,
    pub done: u64,
    pub ignored: u64,
}

impl Storage {
    pub fn reload_scope_index(&self) -> Result<()> {
        let scopes = self.list_all_company_scopes()?;
        self.scope_index.store(Arc::new(ScopeIndex::build(&scopes)));
        Ok(())
    }

    pub fn create_company(&self, name: &str) -> Result<Company> {
        let trimmed = name.trim();
        if trimmed.is_empty() {
            return Err(StorageError::Core(
                safeguard_core::CoreError::InvalidInput("company name is empty".into()),
            ));
        }
        let nkey = normalize_company_nkey(trimmed);
        if nkey.is_empty() {
            return Err(StorageError::Core(
                safeguard_core::CoreError::InvalidInput("company name has no valid characters".into()),
            ));
        }
        let now = Self::now_ts();
        self.with_writer(|conn| {
            conn.execute(
                "INSERT INTO companies(name, nkey, created_at) VALUES (?1, ?2, ?3)
                 ON CONFLICT(nkey) DO UPDATE SET name = excluded.name",
                params![trimmed, nkey, now],
            )?;
            let row = conn.query_row(
                "SELECT id, name, nkey, created_at FROM companies WHERE nkey = ?1",
                [&nkey],
                |r| {
                    Ok(Company {
                        id: r.get(0)?,
                        name: r.get(1)?,
                        nkey: r.get(2)?,
                        created_at: r.get(3)?,
                    })
                },
            )?;
            Ok(row)
        })
    }

    pub fn list_companies(&self) -> Result<Vec<Company>> {
        self.with_reader(|conn| {
            let mut stmt = conn.prepare_cached(
                "SELECT id, name, nkey, created_at FROM companies ORDER BY id DESC",
            )?;
            let rows = stmt.query_map([], |r| {
                Ok(Company {
                    id: r.get(0)?,
                    name: r.get(1)?,
                    nkey: r.get(2)?,
                    created_at: r.get(3)?,
                })
            })?;
            rows.collect::<std::result::Result<Vec<_>, _>>()
                .map_err(Into::into)
        })
    }

    pub fn delete_company(&self, id: i64) -> Result<bool> {
        let changed = self.with_writer(|conn| {
            Ok(conn.execute("DELETE FROM companies WHERE id = ?1", [id])? > 0)
        })?;
        if changed {
            self.reload_scope_index()?;
        }
        Ok(changed)
    }

    pub fn add_company_scope(
        &self,
        company_id: i64,
        kind: ScopeKind,
        value: &str,
    ) -> Result<CompanyScope> {
        let val = value.trim();
        if val.is_empty() {
            return Err(StorageError::Core(
                safeguard_core::CoreError::InvalidInput("scope value is empty".into()),
            ));
        }
        let kind_str = kind.as_str();
        let scope = self.with_writer(|conn| {
            conn.execute(
                "INSERT INTO company_scopes(company_id, kind, value) VALUES (?1, ?2, ?3)
                 ON CONFLICT(company_id, kind, value) DO NOTHING",
                params![company_id, kind_str, val],
            )?;
            conn.query_row(
                "SELECT id, company_id, kind, value FROM company_scopes
                 WHERE company_id = ?1 AND kind = ?2 AND value = ?3",
                params![company_id, kind_str, val],
                |r| {
                    let ks: String = r.get(2)?;
                    Ok(CompanyScope {
                        id: r.get(0)?,
                        company_id: r.get(1)?,
                        kind: ScopeKind::parse_str(&ks).unwrap_or(ScopeKind::Keyword),
                        value: r.get(3)?,
                    })
                },
            )
            .map_err(Into::into)
        })?;
        self.reload_scope_index()?;
        Ok(scope)
    }

    pub fn list_company_scopes(&self, company_id: i64) -> Result<Vec<CompanyScope>> {
        self.with_reader(|conn| {
            let mut stmt = conn.prepare_cached(
                "SELECT id, company_id, kind, value FROM company_scopes WHERE company_id = ?1 ORDER BY id",
            )?;
            let rows = stmt.query_map([company_id], |r| {
                let ks: String = r.get(2)?;
                Ok(CompanyScope {
                    id: r.get(0)?,
                    company_id: r.get(1)?,
                    kind: ScopeKind::parse_str(&ks).unwrap_or(ScopeKind::Keyword),
                    value: r.get(3)?,
                })
            })?;
            rows.collect::<std::result::Result<Vec<_>, _>>()
                .map_err(Into::into)
        })
    }

    pub fn list_all_company_scopes(&self) -> Result<Vec<CompanyScope>> {
        self.with_reader(|conn| {
            let mut stmt = conn.prepare_cached(
                "SELECT id, company_id, kind, value FROM company_scopes ORDER BY id",
            )?;
            let rows = stmt.query_map([], |r| {
                let ks: String = r.get(2)?;
                Ok(CompanyScope {
                    id: r.get(0)?,
                    company_id: r.get(1)?,
                    kind: ScopeKind::parse_str(&ks).unwrap_or(ScopeKind::Keyword),
                    value: r.get(3)?,
                })
            })?;
            rows.collect::<std::result::Result<Vec<_>, _>>()
                .map_err(Into::into)
        })
    }

    /// Recompute scope-attributed `company_id` for all assets (`company_src = 0`) using the
    /// lock-free in-memory `ScopeIndex` (preserving `company_src = 1` explicit assignments).
    pub fn reattribute_assets(&self) -> Result<usize> {
        let index = self.scope_index.load();
        self.with_writer(|conn| {
            let tx = conn.transaction()?;
            let updates: Vec<(i64, Option<i64>)> = {
                let mut stmt = tx.prepare(
                    "SELECT id, host, ip_bytes, title, props_zstd FROM assets WHERE company_src = 0",
                )?;
                let mut rows = stmt.query([])?;
                let mut pending = Vec::new();
                while let Some(row) = rows.next()? {
                    let id: i64 = row.get(0)?;
                    let host: String = row.get(1)?;
                    let ip_bytes: Option<Vec<u8>> = row.get(2)?;
                    let title: String = row.get(3)?;
                    let props_zstd: Option<Vec<u8>> = row.get(4)?;
                    let icp = decode_props_opt(props_zstd.as_deref())
                        .map(|p| p.icp)
                        .unwrap_or_default();
                    let new_cid = index.resolve(&host, ip_bytes.as_deref(), &icp, &title);
                    pending.push((id, new_cid));
                }
                pending
            };
            let mut upd = tx.prepare("UPDATE assets SET company_id = ?2 WHERE id = ?1")?;
            for (id, cid) in &updates {
                upd.execute(params![id, cid])?;
            }
            drop(upd);
            tx.commit()?;
            Ok(updates.len())
        })
    }

    pub fn ensure_collection(
        &self,
        name: &str,
        source: &str,
        query: &str,
    ) -> Result<Collection> {
        let trimmed = name.trim();
        if trimmed.is_empty() {
            return Err(StorageError::Core(
                safeguard_core::CoreError::InvalidInput("collection name is empty".into()),
            ));
        }
        let now = Self::now_ts();
        self.with_writer(|conn| {
            conn.execute(
                "INSERT INTO collections(name, source, query, created_at) VALUES (?1, ?2, ?3, ?4)
                 ON CONFLICT(name) DO UPDATE SET
                   source = CASE WHEN excluded.source != '' THEN excluded.source ELSE collections.source END,
                   query  = CASE WHEN excluded.query  != '' THEN excluded.query  ELSE collections.query  END",
                params![trimmed, source, query, now],
            )?;
            conn.query_row(
                "SELECT c.id, c.name, c.source, c.query, c.created_at,
                        (SELECT COUNT(*) FROM collection_assets ca WHERE ca.collection_id = c.id)
                 FROM collections c WHERE c.name = ?1",
                [trimmed],
                |r| {
                    Ok(Collection {
                        id: r.get(0)?,
                        name: r.get(1)?,
                        source: r.get(2)?,
                        query: r.get(3)?,
                        created_at: r.get(4)?,
                        asset_count: r.get::<_, i64>(5)?.max(0) as u64,
                    })
                },
            )
            .map_err(Into::into)
        })
    }

    pub fn list_collections(&self) -> Result<Vec<Collection>> {
        self.with_reader(|conn| {
            let mut stmt = conn.prepare_cached(
                "SELECT c.id, c.name, c.source, c.query, c.created_at, COUNT(ca.asset_id)
                 FROM collections c
                 LEFT JOIN collection_assets ca ON ca.collection_id = c.id
                 GROUP BY c.id
                 ORDER BY c.id DESC",
            )?;
            let rows = stmt.query_map([], |r| {
                Ok(Collection {
                    id: r.get(0)?,
                    name: r.get(1)?,
                    source: r.get(2)?,
                    query: r.get(3)?,
                    created_at: r.get(4)?,
                    asset_count: r.get::<_, i64>(5)?.max(0) as u64,
                })
            })?;
            rows.collect::<std::result::Result<Vec<_>, _>>()
                .map_err(Into::into)
        })
    }

    /// High-throughput transactional batch asset upsert.
    ///
    /// Deduplicates by `(kind, 16-byte BLAKE3 hash)` inside a single WAL transaction,
    /// compresses cold `props` JSON with Zstd only when non-empty, resolves `company_id`
    /// via lock-free `ScopeIndex`, and optionally links parent root domains, task assets,
    /// or collection membership.
    pub fn upsert_assets_batch(
        &self,
        inputs: &[AssetInput],
        opts: &BatchUpsertOptions,
    ) -> Result<BatchUpsertReport> {
        if inputs.is_empty() {
            return Ok(BatchUpsertReport {
                inserted: 0,
                updated: 0,
                asset_ids: Vec::new(),
            });
        }

        let scope = self.scope_index.load();
        let now = Self::now_ts();

        struct PreparedRow<'a> {
            input: &'a AssetInput,
            kind_i64: i64,
            dedup_hash: Vec<u8>,
            host: String,
            ip_bytes: Option<Vec<u8>>,
            port: i64,
            proto_or_method: String,
            path: String,
            status_code: i64,
            title: String,
            company_id: Option<i64>,
            company_src: i64,
            props_zstd: Option<Vec<u8>>,
            category: String,
            category_locked: i64,
            triage_status: String,
            triage_explicit: i64,
            tags_json: String,
            tags_explicit: i64,
        }

        let mut prepared = Vec::with_capacity(inputs.len());
        let mut root_cache: HashMap<String, i64> = HashMap::new();

        for item in inputs {
            let (dedup_hash, host, port, proto_or_method, path) = canonical_asset_key(item)?;
            let ip_bytes = if !item.ip.is_empty() {
                parse_ip_bytes(&item.ip)
            } else {
                parse_ip_bytes(&host)
            };
            let (company_id, company_src) = if let Some(cid) = item.company_id {
                (Some(cid), 1)
            } else {
                (
                    scope.resolve(&host, ip_bytes.as_deref(), &item.props.icp, &item.title),
                    0,
                )
            };
            let props_zstd = if item.props.is_empty() {
                None
            } else {
                let raw = serde_json::to_vec(&item.props)?;
                Some(compress_inline(&raw)?)
            };
            let (category, category_locked) = if let Some(c) = item.category {
                (c.as_str().to_string(), 1)
            } else {
                let cat = classify_asset(
                    item.kind,
                    &host,
                    port,
                    &proto_or_method,
                    &path,
                    &item.title,
                    &item.props,
                );
                (cat.as_str().to_string(), 0)
            };
            let (triage_status, triage_explicit) = if let Some(ref ts) = item.triage_status {
                let parsed = AssetTriageStatus::parse_str(ts)
                    .map(|s| s.as_str().to_string())
                    .unwrap_or_else(|_| "unprocessed".to_string());
                (parsed, 1)
            } else {
                ("unprocessed".to_string(), 0)
            };
            let clean_tags: Vec<String> = item
                .tags
                .iter()
                .map(|t| t.trim().to_string())
                .filter(|t| !t.is_empty())
                .collect();
            let tags_explicit = i64::from(!clean_tags.is_empty());
            let tags_json = serde_json::to_string(&clean_tags).unwrap_or_else(|_| "[]".into());
            prepared.push(PreparedRow {
                input: item,
                kind_i64: item.kind.as_u8() as i64,
                dedup_hash,
                host,
                ip_bytes,
                port: port as i64,
                proto_or_method,
                path,
                status_code: item.status_code as i64,
                title: item.title.clone(),
                company_id,
                company_src,
                props_zstd,
                category,
                category_locked,
                triage_status,
                triage_explicit,
                tags_json,
                tags_explicit,
            });
        }

        self.with_writer(|conn| {
            let tx = conn.transaction()?;
            let mut inserted = 0usize;
            let mut updated = 0usize;
            let mut asset_ids = Vec::with_capacity(prepared.len());

            let max_id_before: i64 =
                tx.query_row("SELECT COALESCE(MAX(id), 0) FROM assets", [], |r| r.get(0))?;
            let mut new_ids_seen: HashSet<i64> = HashSet::with_capacity(prepared.len());

            let mut stmt_upsert = tx.prepare_cached(
                "INSERT INTO assets (
                    kind, dedup_hash, company_id, company_src, parent_id,
                    host, ip_bytes, port, proto_or_method, path, status_code, title,
                    props_zstd, category, category_locked, triage_status, tags_json,
                    first_seen, last_seen
                 ) VALUES (?1, ?2, ?3, ?4, ?5, ?6, ?7, ?8, ?9, ?10, ?11, ?12, ?13, ?14, ?15, ?16, ?17, ?18, ?18)
                 ON CONFLICT(kind, dedup_hash) DO UPDATE SET
                    last_seen       = excluded.last_seen,
                    company_id      = COALESCE(CASE WHEN excluded.company_src = 1 AND excluded.company_id IS NOT NULL THEN excluded.company_id WHEN assets.company_src = 1 THEN assets.company_id ELSE excluded.company_id END, assets.company_id),
                    company_src     = MAX(assets.company_src, excluded.company_src),
                    parent_id       = COALESCE(excluded.parent_id, assets.parent_id),
                    ip_bytes        = COALESCE(excluded.ip_bytes, assets.ip_bytes),
                    status_code     = CASE WHEN excluded.status_code != 0 THEN excluded.status_code ELSE assets.status_code END,
                    title           = CASE WHEN excluded.title != '' THEN excluded.title ELSE assets.title END,
                    props_zstd      = COALESCE(excluded.props_zstd, assets.props_zstd),
                    category        = CASE WHEN excluded.category_locked = 1 OR assets.category_locked = 0 THEN excluded.category ELSE assets.category END,
                    category_locked = MAX(assets.category_locked, excluded.category_locked),
                    triage_status   = CASE WHEN ?19 = 1 THEN excluded.triage_status ELSE assets.triage_status END,
                    tags_json       = CASE WHEN ?20 = 1 THEN excluded.tags_json ELSE assets.tags_json END
                 RETURNING id",
            )?;

            let mut stmt_root = tx.prepare_cached(
                "INSERT INTO assets (
                    kind, dedup_hash, company_id, company_src, host, category, first_seen, last_seen
                 ) VALUES (1, ?1, ?2, ?3, ?4, 'network_infra', ?5, ?5)
                 ON CONFLICT(kind, dedup_hash) DO UPDATE SET last_seen = excluded.last_seen
                 RETURNING id",
            )?;

            let mut stmt_task_link = if opts.task_id.is_some() {
                Some(tx.prepare_cached(
                    "INSERT INTO task_assets(task_id, asset_id, source_node_id)
                     VALUES (?1, ?2, ?3) ON CONFLICT DO NOTHING",
                )?)
            } else {
                None
            };

            let mut stmt_col_link = if opts.collection_id.is_some() {
                Some(tx.prepare_cached(
                    "INSERT INTO collection_assets(collection_id, asset_id)
                     VALUES (?1, ?2) ON CONFLICT DO NOTHING",
                )?)
            } else {
                None
            };

            for row in &prepared {
                let parent_id = if opts.link_parents
                    && matches!(
                        row.input.kind,
                        AssetKind::Subdomain | AssetKind::Service | AssetKind::Endpoint
                    ) {
                    let root_dom = if !row.input.props.root_domain.is_empty() {
                        row.input.props.root_domain.to_ascii_lowercase()
                    } else {
                        extract_root_domain(&row.host)
                    };
                    if !root_dom.is_empty() && root_dom != row.host {
                        if let Some(&pid) = root_cache.get(&root_dom) {
                            Some(pid)
                        } else {
                            let rhash = root_domain_dedup_hash(&root_dom);
                            let rcid = row.company_id.or_else(|| {
                                scope.resolve(&root_dom, None, "", "")
                            });
                            let pid: i64 = stmt_root.query_row(
                                params![&rhash[..], rcid, row.company_src, root_dom, now],
                                |r| r.get(0),
                            )?;
                            root_cache.insert(root_dom, pid);
                            Some(pid)
                        }
                    } else {
                        None
                    }
                } else {
                    None
                };

                let id: i64 = stmt_upsert.query_row(
                    params![
                        row.kind_i64,
                        &row.dedup_hash[..],
                        row.company_id,
                        row.company_src,
                        parent_id,
                        row.host,
                        row.ip_bytes.as_deref(),
                        row.port,
                        row.proto_or_method,
                        row.path,
                        row.status_code,
                        row.title,
                        row.props_zstd.as_deref(),
                        row.category,
                        row.category_locked,
                        row.triage_status,
                        row.tags_json,
                        now,
                        row.triage_explicit,
                        row.tags_explicit
                    ],
                    |r| r.get(0),
                )?;

                if id > max_id_before && new_ids_seen.insert(id) {
                    inserted += 1;
                } else {
                    updated += 1;
                }
                asset_ids.push(id);

                if let (Some(tid), Some(stmt)) = (opts.task_id, stmt_task_link.as_mut()) {
                    stmt.execute(params![tid, id, opts.source_node_id])?;
                }
                if let (Some(cid), Some(stmt)) = (opts.collection_id, stmt_col_link.as_mut()) {
                    stmt.execute(params![cid, id])?;
                }
            }

            drop(stmt_upsert);
            drop(stmt_root);
            drop(stmt_task_link);
            drop(stmt_col_link);
            tx.commit()?;

            Ok(BatchUpsertReport {
                inserted,
                updated,
                asset_ids,
            })
        })
    }

    pub fn list_assets(&self, filter: &AssetFilter) -> Result<Vec<Asset>> {
        let limit = filter.limit.unwrap_or(100).clamp(1, 2000) as i64;
        let offset = filter.offset.unwrap_or(0) as i64;

        let mut joins = String::new();
        let mut conds: Vec<String> = Vec::new();
        let mut binds: Vec<Box<dyn ToSql>> = Vec::new();

        if let Some(tid) = filter.task_id {
            joins.push_str(" INNER JOIN task_assets ta ON ta.asset_id = a.id");
            binds.push(Box::new(tid));
            conds.push(format!("ta.task_id = ?{}", binds.len()));
        }
        if let Some(col_id) = filter.collection_id {
            joins.push_str(" INNER JOIN collection_assets ca ON ca.asset_id = a.id");
            binds.push(Box::new(col_id));
            conds.push(format!("ca.collection_id = ?{}", binds.len()));
        }
        if let Some(kind) = filter.kind {
            binds.push(Box::new(kind.as_u8() as i64));
            conds.push(format!("a.kind = ?{}", binds.len()));
        }
        if let Some(cat) = filter.category {
            binds.push(Box::new(cat.as_str().to_string()));
            conds.push(format!("a.category = ?{}", binds.len()));
        }
        if let Some(ts) = filter
            .triage_status
            .as_ref()
            .map(|s| s.trim())
            .filter(|s| !s.is_empty())
        {
            binds.push(Box::new(ts.to_ascii_lowercase()));
            conds.push(format!("a.triage_status = ?{}", binds.len()));
        }
        if let Some(tag) = filter.tag.as_ref().map(|s| s.trim()).filter(|s| !s.is_empty()) {
            let escaped = tag
                .replace('\\', "\\\\")
                .replace('%', "\\%")
                .replace('_', "\\_")
                .replace('"', "\\\"");
            binds.push(Box::new(format!("%\"{escaped}\"%")));
            conds.push(format!("a.tags_json LIKE ?{} ESCAPE '\\'", binds.len()));
        }
        if let Some(cid) = filter.company_id {
            binds.push(Box::new(cid));
            conds.push(format!("a.company_id = ?{}", binds.len()));
        }
        if let Some(q) = filter.query.as_ref().map(|s| s.trim()).filter(|s| !s.is_empty()) {
            let escaped = q
                .replace('\\', "\\\\")
                .replace('%', "\\%")
                .replace('_', "\\_");
            let pat = format!("%{escaped}%");
            binds.push(Box::new(pat.clone()));
            let p1 = binds.len();
            binds.push(Box::new(pat.clone()));
            let p2 = binds.len();
            binds.push(Box::new(pat));
            let p3 = binds.len();
            conds.push(format!(
                "(a.host LIKE ?{p1} ESCAPE '\\' OR a.title LIKE ?{p2} ESCAPE '\\' OR a.path LIKE ?{p3} ESCAPE '\\')"
            ));
        }
        if let Some(cursor) = filter.cursor_id {
            binds.push(Box::new(cursor));
            conds.push(format!("a.id < ?{}", binds.len()));
        }

        let where_clause = if conds.is_empty() {
            String::new()
        } else {
            format!(" WHERE {}", conds.join(" AND "))
        };

        binds.push(Box::new(limit));
        let lim_idx = binds.len();
        let sql = if filter.cursor_id.is_some() {
            format!(
                "SELECT a.id, a.kind, a.company_id, a.company_src, a.parent_id, a.host,
                        a.ip_bytes, a.port, a.proto_or_method, a.path, a.status_code,
                        a.title, a.props_zstd, a.category, a.category_locked, a.triage_status,
                        a.tags_json, a.first_seen, a.last_seen,
                        a.verified_tier, a.live_findings_count, a.dead_findings_count, a.last_verified_at
                 FROM assets a{joins}{where_clause}
                 ORDER BY a.id DESC LIMIT ?{lim_idx}"
            )
        } else {
            binds.push(Box::new(offset));
            let off_idx = binds.len();
            format!(
                "SELECT a.id, a.kind, a.company_id, a.company_src, a.parent_id, a.host,
                        a.ip_bytes, a.port, a.proto_or_method, a.path, a.status_code,
                        a.title, a.props_zstd, a.category, a.category_locked, a.triage_status,
                        a.tags_json, a.first_seen, a.last_seen,
                        a.verified_tier, a.live_findings_count, a.dead_findings_count, a.last_verified_at
                 FROM assets a{joins}{where_clause}
                 ORDER BY a.id DESC LIMIT ?{lim_idx} OFFSET ?{off_idx}"
            )
        };

        self.with_reader(|conn| {
            let mut stmt = conn.prepare(&sql)?;
            let param_refs: Vec<&dyn ToSql> = binds.iter().map(|b| b.as_ref()).collect();
            let rows = stmt.query_map(param_refs.as_slice(), scan_asset_row)?;
            rows.collect::<std::result::Result<Vec<_>, _>>()
                .map_err(Into::into)
        })
    }

    pub fn asset_counts(&self, company_id: Option<i64>) -> Result<AssetCounts> {
        self.with_reader(|conn| {
            let mut counts = AssetCounts::default();
            let mut stmt = if company_id.is_some() {
                conn.prepare(
                    "SELECT kind, COUNT(*) FROM assets WHERE company_id = ?1 GROUP BY kind",
                )?
            } else {
                conn.prepare("SELECT kind, COUNT(*) FROM assets GROUP BY kind")?
            };
            let mut rows = if let Some(cid) = company_id {
                stmt.query([cid])?
            } else {
                stmt.query([])?
            };
            while let Some(r) = rows.next()? {
                let kind: i64 = r.get(0)?;
                let cnt = r.get::<_, i64>(1)?.max(0) as u64;
                counts.total += cnt;
                match AssetKind::try_from(kind) {
                    Ok(AssetKind::RootDomain) => counts.root_domain = cnt,
                    Ok(AssetKind::Subdomain) => counts.subdomain = cnt,
                    Ok(AssetKind::Ip) => counts.ip = cnt,
                    Ok(AssetKind::Service) => counts.service = cnt,
                    Ok(AssetKind::Endpoint) => counts.endpoint = cnt,
                    Ok(AssetKind::App) => counts.app = cnt,
                    Err(_) => {}
                }
            }

            let mut stmt_cat = if company_id.is_some() {
                conn.prepare(
                    "SELECT CASE WHEN category = '' THEN 'network_infra' ELSE category END AS c, COUNT(*)
                     FROM assets WHERE company_id = ?1 GROUP BY c",
                )?
            } else {
                conn.prepare(
                    "SELECT CASE WHEN category = '' THEN 'network_infra' ELSE category END AS c, COUNT(*)
                     FROM assets GROUP BY c",
                )?
            };
            let mut cat_rows = if let Some(cid) = company_id {
                stmt_cat.query([cid])?
            } else {
                stmt_cat.query([])?
            };
            while let Some(r) = cat_rows.next()? {
                let cat: String = r.get(0)?;
                let cnt = r.get::<_, i64>(1)?.max(0) as u64;
                counts.by_category.insert(cat, cnt);
            }

            let mut stmt_tr = if company_id.is_some() {
                conn.prepare(
                    "SELECT triage_status, COUNT(*) FROM assets WHERE company_id = ?1 GROUP BY triage_status",
                )?
            } else {
                conn.prepare("SELECT triage_status, COUNT(*) FROM assets GROUP BY triage_status")?
            };
            let mut tr_rows = if let Some(cid) = company_id {
                stmt_tr.query([cid])?
            } else {
                stmt_tr.query([])?
            };
            while let Some(r) = tr_rows.next()? {
                let ts: String = r.get(0)?;
                let cnt = r.get::<_, i64>(1)?.max(0) as u64;
                counts.by_triage.insert(ts, cnt);
            }
            Ok(counts)
        })
    }

    pub fn asset_taxonomy_summary(
        &self,
        company_id: Option<i64>,
    ) -> Result<Vec<AssetCategorySummary>> {
        self.with_reader(|conn| {
            let mut map: HashMap<String, (u64, u64, u64, u64, u64)> = HashMap::new();
            let mut stmt = if company_id.is_some() {
                conn.prepare(
                    "SELECT CASE WHEN category = '' THEN 'network_infra' ELSE category END AS cat,
                            triage_status, COUNT(*)
                     FROM assets WHERE company_id = ?1 GROUP BY cat, triage_status",
                )?
            } else {
                conn.prepare(
                    "SELECT CASE WHEN category = '' THEN 'network_infra' ELSE category END AS cat,
                            triage_status, COUNT(*)
                     FROM assets GROUP BY cat, triage_status",
                )?
            };
            let mut rows = if let Some(cid) = company_id {
                stmt.query([cid])?
            } else {
                stmt.query([])?
            };
            while let Some(r) = rows.next()? {
                let cat: String = r.get(0)?;
                let ts: String = r.get(1)?;
                let cnt = r.get::<_, i64>(2)?.max(0) as u64;
                let entry = map.entry(cat).or_insert((0, 0, 0, 0, 0));
                entry.0 += cnt;
                match ts.as_str() {
                    "processing" => entry.2 += cnt,
                    "done" => entry.3 += cnt,
                    "ignored" => entry.4 += cnt,
                    _ => entry.1 += cnt,
                }
            }
            Ok(AssetCategory::ALL
                .iter()
                .map(|c| {
                    let key = c.as_str();
                    let (total, unprocessed, processing, done, ignored) =
                        map.get(key).copied().unwrap_or((0, 0, 0, 0, 0));
                    AssetCategorySummary {
                        category: key.to_string(),
                        label: c.label_zh().to_string(),
                        description: c.description_zh().to_string(),
                        total,
                        unprocessed,
                        processing,
                        done,
                        ignored,
                    }
                })
                .collect())
        })
    }

    /// Single-pass aggregation returning both [`AssetCounts`] and category taxonomy summary.
    pub fn asset_counts_and_taxonomy(
        &self,
        company_id: Option<i64>,
    ) -> Result<(AssetCounts, Vec<AssetCategorySummary>)> {
        self.with_reader(|conn| {
            let mut counts = AssetCounts::default();
            let mut cat_map: HashMap<String, (u64, u64, u64, u64, u64)> = HashMap::new();
            let mut stmt = if company_id.is_some() {
                conn.prepare_cached(
                    "SELECT kind,
                            CASE WHEN category = '' THEN 'network_infra' ELSE category END AS cat,
                            triage_status,
                            COUNT(*)
                     FROM assets WHERE company_id = ?1
                     GROUP BY kind, cat, triage_status",
                )?
            } else {
                conn.prepare_cached(
                    "SELECT kind,
                            CASE WHEN category = '' THEN 'network_infra' ELSE category END AS cat,
                            triage_status,
                            COUNT(*)
                     FROM assets
                     GROUP BY kind, cat, triage_status",
                )?
            };
            let mut rows = if let Some(cid) = company_id {
                stmt.query([cid])?
            } else {
                stmt.query([])?
            };
            while let Some(r) = rows.next()? {
                let kind: i64 = r.get(0)?;
                let cat: String = r.get(1)?;
                let ts: String = r.get(2)?;
                let cnt = r.get::<_, i64>(3)?.max(0) as u64;
                if cnt == 0 {
                    continue;
                }
                counts.total += cnt;
                match AssetKind::try_from(kind) {
                    Ok(AssetKind::RootDomain) => counts.root_domain += cnt,
                    Ok(AssetKind::Subdomain) => counts.subdomain += cnt,
                    Ok(AssetKind::Ip) => counts.ip += cnt,
                    Ok(AssetKind::Service) => counts.service += cnt,
                    Ok(AssetKind::Endpoint) => counts.endpoint += cnt,
                    Ok(AssetKind::App) => counts.app += cnt,
                    Err(_) => {}
                }
                *counts.by_category.entry(cat.clone()).or_insert(0) += cnt;
                *counts.by_triage.entry(ts.clone()).or_insert(0) += cnt;

                let entry = cat_map.entry(cat).or_insert((0, 0, 0, 0, 0));
                entry.0 += cnt;
                match ts.as_str() {
                    "processing" => entry.2 += cnt,
                    "done" => entry.3 += cnt,
                    "ignored" => entry.4 += cnt,
                    _ => entry.1 += cnt,
                }
            }
            let taxonomy = AssetCategory::ALL
                .iter()
                .map(|c| {
                    let key = c.as_str();
                    let (total, unprocessed, processing, done, ignored) =
                        cat_map.get(key).copied().unwrap_or((0, 0, 0, 0, 0));
                    AssetCategorySummary {
                        category: key.to_string(),
                        label: c.label_zh().to_string(),
                        description: c.description_zh().to_string(),
                        total,
                        unprocessed,
                        processing,
                        done,
                        ignored,
                    }
                })
                .collect();
            Ok((counts, taxonomy))
        })
    }

    pub fn batch_update_assets_triage(
        &self,
        ids: &[i64],
        category: Option<AssetCategory>,
        triage_status: Option<&str>,
        tags: Option<&[String]>,
    ) -> Result<usize> {
        if ids.is_empty() {
            return Ok(0);
        }
        let clean_ts = match triage_status {
            Some(raw) => Some(AssetTriageStatus::parse_str(raw)?.as_str().to_string()),
            None => None,
        };
        let clean_tags_json = tags.map(|list| {
            let clean: Vec<String> = list
                .iter()
                .map(|s| s.trim().to_string())
                .filter(|s| !s.is_empty())
                .collect();
            serde_json::to_string(&clean).unwrap_or_else(|_| "[]".into())
        });
        let cat_str = category.map(|c| c.as_str().to_string());

        self.with_writer(|conn| {
            let tx = conn.transaction()?;
            let mut updated = 0usize;
            for &id in ids {
                let mut changed = 0usize;
                if let Some(ref c) = cat_str {
                    changed += tx.execute(
                        "UPDATE assets SET category = ?2, category_locked = 1 WHERE id = ?1",
                        params![id, c],
                    )?;
                }
                if let Some(ref ts) = clean_ts {
                    changed += tx.execute(
                        "UPDATE assets SET triage_status = ?2 WHERE id = ?1",
                        params![id, ts],
                    )?;
                }
                if let Some(ref tj) = clean_tags_json {
                    changed += tx.execute(
                        "UPDATE assets SET tags_json = ?2 WHERE id = ?1",
                        params![id, tj],
                    )?;
                }
                if changed > 0 {
                    updated += 1;
                }
            }
            tx.commit()?;
            Ok(updated)
        })
    }

    pub fn backfill_asset_categories(&self) -> Result<usize> {
        self.reclassify_assets_where("category = ''")
    }

    pub fn reclassify_unlocked_assets(&self) -> Result<usize> {
        self.reclassify_assets_where("category_locked = 0")
    }

    fn reclassify_assets_where(&self, cond: &str) -> Result<usize> {
        self.with_writer(|conn| {
            let mut rows_to_upd: Vec<(i64, String)> = Vec::new();
            {
                let mut stmt = conn.prepare(&format!(
                    "SELECT id, kind, host, port, proto_or_method, path, title, props_zstd
                     FROM assets WHERE {cond}"
                ))?;
                let mut rows = stmt.query([])?;
                while let Some(r) = rows.next()? {
                    let id: i64 = r.get(0)?;
                    let kind_i64: i64 = r.get(1)?;
                    let kind = AssetKind::try_from(kind_i64).unwrap_or(AssetKind::Service);
                    let host: String = r.get(2)?;
                    let port = r.get::<_, i64>(3)?.clamp(0, 65535) as u16;
                    let proto: String = r.get(4)?;
                    let path: String = r.get(5)?;
                    let title: String = r.get(6)?;
                    let props_z: Option<Vec<u8>> = r.get(7)?;
                    let props = decode_props_opt(props_z.as_deref()).unwrap_or_default();
                    let cat = classify_asset(kind, &host, port, &proto, &path, &title, &props);
                    rows_to_upd.push((id, cat.as_str().to_string()));
                }
            }
            if rows_to_upd.is_empty() {
                return Ok(0);
            }
            let tx = conn.transaction()?;
            {
                let mut upd = tx.prepare_cached("UPDATE assets SET category = ?2 WHERE id = ?1")?;
                for (id, cat) in &rows_to_upd {
                    upd.execute(params![id, cat])?;
                }
            }
            tx.commit()?;
            Ok(rows_to_upd.len())
        })
    }

    pub fn list_asset_ids_by_category(
        &self,
        category: AssetCategory,
        only_unprocessed: bool,
        limit: usize,
    ) -> Result<Vec<i64>> {
        let cap = limit.clamp(1, 2000) as i64;
        self.with_reader(|conn| {
            let sql = if only_unprocessed {
                "SELECT id FROM assets WHERE category = ?1 AND triage_status = 'unprocessed' ORDER BY id DESC LIMIT ?2"
            } else {
                "SELECT id FROM assets WHERE category = ?1 ORDER BY id DESC LIMIT ?2"
            };
            let mut stmt = conn.prepare_cached(sql)?;
            let rows = stmt.query_map(params![category.as_str(), cap], |r| r.get(0))?;
            rows.collect::<std::result::Result<Vec<i64>, _>>()
                .map_err(Into::into)
        })
    }

    pub fn delete_assets(&self, ids: &[i64]) -> Result<usize> {
        if ids.is_empty() {
            return Ok(0);
        }
        self.with_writer(|conn| {
            let tx = conn.transaction()?;
            let mut deleted = 0usize;
            {
                let mut stmt = tx.prepare_cached("DELETE FROM assets WHERE id = ?1")?;
                for &id in ids {
                    deleted += stmt.execute([id])?;
                }
            }
            tx.commit()?;
            Ok(deleted)
        })
    }

    pub fn get_asset(&self, id: i64) -> Result<Option<Asset>> {
        self.with_reader(|conn| {
            conn.query_row(
                "SELECT id, kind, company_id, company_src, parent_id, host,
                        ip_bytes, port, proto_or_method, path, status_code,
                        title, props_zstd, category, category_locked, triage_status,
                        tags_json, first_seen, last_seen,
                        verified_tier, live_findings_count, dead_findings_count, last_verified_at
                 FROM assets WHERE id = ?1",
                [id],
                scan_asset_row,
            )
            .optional()
            .map_err(Into::into)
        })
    }

    pub fn get_assets_by_ids(&self, ids: &[i64]) -> Result<Vec<Asset>> {
        if ids.is_empty() {
            return Ok(Vec::new());
        }
        let mut out = Vec::with_capacity(ids.len());
        self.with_reader(|conn| {
            let mut stmt = conn.prepare_cached(
                "SELECT id, kind, company_id, company_src, parent_id, host,
                        ip_bytes, port, proto_or_method, path, status_code,
                        title, props_zstd, category, category_locked, triage_status,
                        tags_json, first_seen, last_seen,
                        verified_tier, live_findings_count, dead_findings_count, last_verified_at
                 FROM assets WHERE id = ?1",
            )?;
            for &id in ids {
                if let Some(a) = stmt.query_row([id], scan_asset_row).optional()? {
                    out.push(a);
                }
            }
            Ok(out)
        })
    }

    pub fn delete_collection(&self, id: i64) -> Result<bool> {
        self.with_writer(|conn| {
            let n = conn.execute("DELETE FROM collections WHERE id = ?1", [id])?;
            Ok(n > 0)
        })
    }

    pub fn list_asset_drifts(&self, limit: usize) -> Result<Vec<AssetDriftEvent>> {
        let cap = limit.clamp(1, 500) as i64;
        self.with_reader(|conn| {
            let mut stmt = conn.prepare_cached(
                "SELECT id, asset_id, host, kind, old_val, new_val, created_at
                 FROM asset_drift_events ORDER BY id DESC LIMIT ?1",
            )?;
            let rows = stmt.query_map([cap], |r| {
                Ok(AssetDriftEvent {
                    id: r.get(0)?,
                    asset_id: r.get(1)?,
                    host: r.get(2)?,
                    kind: r.get(3)?,
                    old_val: r.get(4)?,
                    new_val: r.get(5)?,
                    created_at: r.get(6)?,
                })
            })?;
            rows.collect::<std::result::Result<Vec<_>, _>>()
                .map_err(Into::into)
        })
    }
}

#[derive(Debug, Clone, serde::Serialize, serde::Deserialize)]
pub struct AssetDriftEvent {
    pub id: i64,
    pub asset_id: i64,
    pub host: String,
    pub kind: String,
    pub old_val: String,
    pub new_val: String,
    pub created_at: i64,
}

fn root_domain_dedup_hash(domain: &str) -> [u8; 16] {
    let mut hasher = blake3::Hasher::new();
    hasher.update(&[AssetKind::RootDomain.as_u8()]);
    hasher.update(domain.as_bytes());
    let mut out = [0u8; 16];
    out.copy_from_slice(&hasher.finalize().as_bytes()[..16]);
    out
}

fn decode_props_opt(raw_zstd: Option<&[u8]>) -> Option<AssetProps> {
    let bytes = raw_zstd?;
    let plain = decompress_inline(bytes).ok()?;
    serde_json::from_slice(&plain).ok()
}

fn scan_asset_row(r: &rusqlite::Row<'_>) -> rusqlite::Result<Asset> {
    let kind_i64: i64 = r.get(1)?;
    let kind = AssetKind::try_from(kind_i64).unwrap_or(AssetKind::Service);
    let src: i64 = r.get(3)?;
    let ip_bytes: Option<Vec<u8>> = r.get(6)?;
    let props_zstd: Option<Vec<u8>> = r.get(12)?;
    let props = decode_props_opt(props_zstd.as_deref()).unwrap_or_default();
    let host: String = r.get(5)?;
    let port = r.get::<_, i64>(7)?.clamp(0, 65535) as u16;
    let proto_or_method: String = r.get(8)?;
    let path: String = r.get(9)?;
    let title: String = r.get(11)?;
    let cat_str: String = r.get(13)?;
    let category = if cat_str.trim().is_empty() {
        classify_asset(kind, &host, port, &proto_or_method, &path, &title, &props)
    } else {
        AssetCategory::parse_str(&cat_str).unwrap_or_else(|_| {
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
            "explicit".to_string()
        } else {
            "scope".to_string()
        },
        parent_id: r.get(4)?,
        host,
        ip: ip_bytes.as_deref().and_then(format_ip_bytes),
        port,
        proto_or_method,
        path,
        status_code: r.get::<_, i64>(10)?.clamp(0, 65535) as u16,
        title,
        props,
        category,
        category_locked,
        triage_status: if triage_status.trim().is_empty() {
            "unprocessed".to_string()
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
}
