use std::path::{Path, PathBuf};
use std::sync::Mutex;
use std::sync::atomic::{AtomicUsize, Ordering};
use std::time::{SystemTime, UNIX_EPOCH};

use arc_swap::ArcSwap;
use rusqlite::{Connection, OpenFlags};
use safeguard_core::scope::{AssetBlacklistIndex, ScopeIndex};
use serde::Serialize;

use crate::blob::BlobStore;
use crate::error::Result;

const SCHEMA_SQL: &str = include_str!("schema.sql");
const FTS_SQL: &str = "CREATE VIRTUAL TABLE IF NOT EXISTS traffic_fts USING fts5(content, tokenize='trigram', content='', contentless_delete=1);";
const READ_POOL_SIZE: usize = 8;

#[derive(Debug, Clone, Serialize)]
pub struct StorageStats {
    pub db_bytes: u64,
    pub wal_bytes: u64,
    pub blob_bytes: u64,
    pub blob_objects: u64,
    pub asset_count: u64,
    pub traffic_count: u64,
    pub fts_enabled: bool,
}

pub struct Storage {
    pub(crate) writer: Mutex<Connection>,
    pub(crate) readers: Vec<Mutex<Connection>>,
    pub(crate) next_reader: AtomicUsize,
    pub(crate) blobs: BlobStore,
    pub(crate) scope_index: ArcSwap<ScopeIndex>,
    pub(crate) blacklist_index: ArcSwap<AssetBlacklistIndex>,
    pub(crate) db_path: PathBuf,
    pub(crate) max_traffic_bytes: u64,
    pub(crate) fts_enabled: bool,
}

impl Storage {
    pub fn open(data_dir: impl AsRef<Path>, cache_mb: u64, max_traffic_mb: u64) -> Result<Self> {
        let data_dir = data_dir.as_ref();
        std::fs::create_dir_all(data_dir)?;
        #[cfg(unix)]
        {
            use std::os::unix::fs::PermissionsExt;
            let _ = std::fs::set_permissions(data_dir, std::fs::Permissions::from_mode(0o700));
        }
        let db_path = data_dir.join("safeguard.db");
        let blobs = BlobStore::new(data_dir.join("blobs"))?;

        let writer = open_rw_conn(&db_path, cache_mb)?;
        #[cfg(unix)]
        {
            use std::os::unix::fs::PermissionsExt;
            let _ = std::fs::set_permissions(&db_path, std::fs::Permissions::from_mode(0o600));
        }
        writer.execute_batch(SCHEMA_SQL)?;
        apply_column_migrations(&writer)?;
        let has_stat1: i64 = writer
            .query_row(
                "SELECT COUNT(*) FROM sqlite_master WHERE type='table' AND name='sqlite_stat1'",
                [],
                |r| r.get(0),
            )
            .unwrap_or(0);
        if has_stat1 == 0 {
            let _ = writer.execute_batch("ANALYZE;");
        } else {
            let _ = writer.execute_batch("PRAGMA optimize;");
        }
        let fts_enabled = writer.execute_batch(FTS_SQL).is_ok();

        let mut readers = Vec::with_capacity(READ_POOL_SIZE);
        for _ in 0..READ_POOL_SIZE {
            readers.push(Mutex::new(open_ro_conn(&db_path, cache_mb)?));
        }

        let storage = Self {
            writer: Mutex::new(writer),
            readers,
            next_reader: AtomicUsize::new(0),
            blobs,
            scope_index: ArcSwap::from_pointee(ScopeIndex::default()),
            blacklist_index: ArcSwap::from_pointee(AssetBlacklistIndex::default()),
            db_path,
            max_traffic_bytes: max_traffic_mb.saturating_mul(1024 * 1024),
            fts_enabled,
        };

        storage.reload_scope_index()?;
        storage.reload_blacklist_index()?;
        storage.seed_builtin_intercept_rules()?;
        storage.seed_builtin_agents()?;
        storage.seed_builtin_scripts()?;
        storage.migrate_prefixed_custom_tools()?;
        storage.backfill_asset_categories()?;
        storage.clean_legacy_dispatcher_prompt()?;
        storage.backfill_completed_task_assets()?;
        Ok(storage)
    }

    pub fn with_reader<F, T>(&self, f: F) -> Result<T>
    where
        F: FnOnce(&Connection) -> Result<T>,
    {
        let idx = self.next_reader.fetch_add(1, Ordering::Relaxed) % self.readers.len();
        let guard = self.readers[idx]
            .lock()
            .unwrap_or_else(|e| e.into_inner());
        f(&guard)
    }

    pub fn with_writer<F, T>(&self, f: F) -> Result<T>
    where
        F: FnOnce(&mut Connection) -> Result<T>,
    {
        let mut guard = self.writer.lock().unwrap_or_else(|e| e.into_inner());
        f(&mut guard)
    }

    pub fn blobs(&self) -> &BlobStore {
        &self.blobs
    }

    pub fn scope_index(&self) -> arc_swap::Guard<std::sync::Arc<ScopeIndex>> {
        self.scope_index.load()
    }

    pub fn blacklist_index(&self) -> arc_swap::Guard<std::sync::Arc<AssetBlacklistIndex>> {
        self.blacklist_index.load()
    }

    pub fn fts_enabled(&self) -> bool {
        self.fts_enabled
    }

    pub fn now_ts() -> i64 {
        SystemTime::now()
            .duration_since(UNIX_EPOCH)
            .map(|d| d.as_secs() as i64)
            .unwrap_or(0)
    }

    pub fn get_setting(&self, key: &str) -> Result<Option<String>> {
        self.with_reader(|conn| {
            let mut stmt = conn.prepare_cached("SELECT value FROM settings WHERE key = ?1")?;
            let mut rows = stmt.query([key])?;
            if let Some(row) = rows.next()? {
                Ok(Some(row.get(0)?))
            } else {
                Ok(None)
            }
        })
    }

    pub fn set_setting(&self, key: &str, value: &str) -> Result<()> {
        let now = Self::now_ts();
        self.with_writer(|conn| {
            conn.execute(
                "INSERT INTO settings(key, value, updated_at) VALUES (?1, ?2, ?3)
                 ON CONFLICT(key) DO UPDATE SET value = excluded.value, updated_at = excluded.updated_at",
                rusqlite::params![key, value, now],
            )?;
            Ok(())
        })
    }

    pub fn insert_setting_if_absent(&self, key: &str, value: &str) -> Result<bool> {
        let now = Self::now_ts();
        self.with_writer(|conn| {
            let changed = conn.execute(
                "INSERT INTO settings(key, value, updated_at) VALUES (?1, ?2, ?3)
                 ON CONFLICT(key) DO NOTHING",
                rusqlite::params![key, value, now],
            )?;
            Ok(changed > 0)
        })
    }

    pub fn list_settings_prefix(&self, prefix: &str) -> Result<Vec<(String, String)>> {
        let pat = format!("{prefix}%");
        self.with_reader(|conn| {
            let mut stmt = conn.prepare_cached(
                "SELECT key, value FROM settings WHERE key LIKE ?1 ORDER BY key ASC",
            )?;
            let rows = stmt.query_map([pat], |r| Ok((r.get(0)?, r.get(1)?)))?;
            rows.collect::<std::result::Result<Vec<_>, _>>()
                .map_err(Into::into)
        })
    }

    pub fn delete_setting(&self, key: &str) -> Result<bool> {
        self.with_writer(|conn| {
            Ok(conn.execute("DELETE FROM settings WHERE key = ?1", [key])? > 0)
        })
    }

    pub fn stats(&self) -> Result<StorageStats> {
        // Flush WAL frames cleanly enough to report realistic disk size.
        let db_bytes = std::fs::metadata(&self.db_path)
            .map(|m| m.len())
            .unwrap_or(0);
        let wal_path = PathBuf::from(format!("{}-wal", self.db_path.display()));
        let wal_bytes = std::fs::metadata(&wal_path).map(|m| m.len()).unwrap_or(0);

        self.with_reader(|conn| {
            let (blob_bytes, blob_objects): (i64, i64) = conn.query_row(
                "SELECT COALESCE(SUM(stored_len), 0), COUNT(*) FROM blob_objects",
                [],
                |r| Ok((r.get(0)?, r.get(1)?)),
            )?;
            let asset_count: i64 =
                conn.query_row("SELECT COUNT(*) FROM assets", [], |r| r.get(0))?;
            let traffic_count: i64 =
                conn.query_row("SELECT COUNT(*) FROM traffic_exchanges", [], |r| r.get(0))?;
            Ok(StorageStats {
                db_bytes,
                wal_bytes,
                blob_bytes: blob_bytes.max(0) as u64,
                blob_objects: blob_objects.max(0) as u64,
                asset_count: asset_count.max(0) as u64,
                traffic_count: traffic_count.max(0) as u64,
                fts_enabled: self.fts_enabled,
            })
        })
    }

    pub fn checkpoint_wal(&self) -> Result<()> {
        self.with_writer(|conn| {
            conn.execute_batch("PRAGMA wal_checkpoint(TRUNCATE);")?;
            Ok(())
        })
    }
}

fn open_rw_conn(path: &Path, cache_mb: u64) -> Result<Connection> {
    let conn = Connection::open_with_flags(
        path,
        OpenFlags::SQLITE_OPEN_READ_WRITE
            | OpenFlags::SQLITE_OPEN_CREATE
            | OpenFlags::SQLITE_OPEN_NO_MUTEX,
    )?;
    let cache_kib = -((cache_mb.max(4) * 1024) as i64);
    conn.execute_batch(&format!(
        "PRAGMA auto_vacuum = INCREMENTAL;
         PRAGMA journal_mode = WAL;
         PRAGMA synchronous = NORMAL;
         PRAGMA foreign_keys = ON;
         PRAGMA temp_store = MEMORY;
         PRAGMA mmap_size = 134217728;
         PRAGMA cache_size = {cache_kib};
         PRAGMA busy_timeout = 5000;"
    ))?;
    Ok(conn)
}

fn open_ro_conn(path: &Path, cache_mb: u64) -> Result<Connection> {
    let conn = Connection::open_with_flags(
        path,
        OpenFlags::SQLITE_OPEN_READ_ONLY | OpenFlags::SQLITE_OPEN_NO_MUTEX,
    )?;
    let cache_kib = -(((cache_mb / 2).max(2) * 1024) as i64);
    conn.execute_batch(&format!(
        "PRAGMA query_only = ON;
         PRAGMA temp_store = MEMORY;
         PRAGMA mmap_size = 134217728;
         PRAGMA cache_size = {cache_kib};
         PRAGMA busy_timeout = 5000;"
    ))?;
    Ok(conn)
}

fn apply_column_migrations(conn: &Connection) -> Result<()> {
    let ensure_col = |table: &str, col: &str, def_sql: &str| -> Result<()> {
        let mut stmt = conn.prepare(&format!("PRAGMA table_info({table})"))?;
        let exists = stmt
            .query_map([], |r| r.get::<_, String>(1))?
            .filter_map(|x| x.ok())
            .any(|name| name == col);
        if !exists {
            conn.execute_batch(&format!("ALTER TABLE {table} ADD COLUMN {col} {def_sql};"))?;
        }
        Ok(())
    };
    ensure_col("tasks", "timeout_seconds", "INTEGER NOT NULL DEFAULT 0")?;
    ensure_col("tasks", "deadline_at", "INTEGER")?;
    ensure_col("exploration_nodes", "delete_reason", "TEXT NOT NULL DEFAULT ''")?;
    ensure_col("findings", "report_md", "TEXT NOT NULL DEFAULT ''")?;
    ensure_col("findings", "dedup_hash", "BLOB")?;
    ensure_col("tasks", "category_id", "INTEGER")?;
    ensure_col("tasks", "llm_profile_id", "INTEGER")?;
    ensure_col("tasks", "token_budget", "INTEGER NOT NULL DEFAULT 0")?;
    ensure_col("finding_traffic_links", "note", "TEXT NOT NULL DEFAULT ''")?;
    ensure_col("finding_traffic_links", "sort_order", "INTEGER NOT NULL DEFAULT 0")?;
    ensure_col("assets", "category", "TEXT NOT NULL DEFAULT ''")?;
    ensure_col("assets", "category_locked", "INTEGER NOT NULL DEFAULT 0")?;
    ensure_col("assets", "triage_status", "TEXT NOT NULL DEFAULT 'unprocessed'")?;
    ensure_col("assets", "tags_json", "TEXT NOT NULL DEFAULT '[]'")?;
    ensure_col("assets", "verified_tier", "TEXT NOT NULL DEFAULT ''")?;
    ensure_col("assets", "live_findings_count", "INTEGER NOT NULL DEFAULT 0")?;
    ensure_col("assets", "dead_findings_count", "INTEGER NOT NULL DEFAULT 0")?;
    ensure_col("assets", "last_verified_at", "INTEGER")?;
    ensure_col("findings", "stage", "TEXT NOT NULL DEFAULT 'candidate'")?;
    ensure_col("findings", "liveness", "TEXT NOT NULL DEFAULT 'unverified'")?;
    ensure_col("findings", "value_tier", "TEXT NOT NULL DEFAULT 'P2'")?;
    ensure_col("findings", "domain", "TEXT NOT NULL DEFAULT 'general'")?;
    ensure_col("findings", "verifier_id", "TEXT NOT NULL DEFAULT ''")?;
    ensure_col("findings", "proof_traffic_id", "INTEGER")?;
    ensure_col("findings", "valuation_json", "TEXT NOT NULL DEFAULT '{}'")?;
    ensure_col("findings", "lineage_json", "TEXT NOT NULL DEFAULT '{}'")?;
    ensure_col("findings", "verified_at", "INTEGER")?;
    ensure_col("tasks", "archived", "INTEGER NOT NULL DEFAULT 0")?;
    ensure_col("tasks", "archived_at", "INTEGER")?;
    ensure_col("tasks", "last_active_at", "INTEGER NOT NULL DEFAULT 0")?;
    ensure_col("conversations", "archived", "INTEGER NOT NULL DEFAULT 0")?;
    ensure_col("conversations", "archived_at", "INTEGER")?;
    ensure_col("conversations", "context_finding_ids_json", "TEXT NOT NULL DEFAULT '[]'")?;
    conn.execute_batch(
        "CREATE INDEX IF NOT EXISTS idx_findings_dedup ON findings(task_id, dedup_hash);
         CREATE INDEX IF NOT EXISTS idx_findings_funnel ON findings(stage, liveness, value_tier, id DESC);
         CREATE INDEX IF NOT EXISTS idx_assets_category ON assets(category, id DESC);
         CREATE INDEX IF NOT EXISTS idx_assets_triage ON assets(triage_status, id DESC);
         CREATE INDEX IF NOT EXISTS idx_activity_created ON activity(created_at DESC);
         CREATE INDEX IF NOT EXISTS idx_activity_task_worker ON activity(task_id, worker, id DESC);
         CREATE INDEX IF NOT EXISTS idx_activity_task_created ON activity(task_id, created_at DESC);
         CREATE INDEX IF NOT EXISTS idx_tasks_archived_active ON tasks(archived, last_active_at DESC, updated_at DESC, id DESC);
         CREATE INDEX IF NOT EXISTS idx_conversations_archived_upd ON conversations(archived, updated_at DESC, id DESC);
         CREATE INDEX IF NOT EXISTS idx_conversations_task_upd ON conversations(task_id, updated_at DESC, id DESC);
         UPDATE tasks
         SET last_active_at = MAX(
             created_at,
             updated_at,
             COALESCE((SELECT MAX(a.created_at) FROM activity a WHERE a.task_id = tasks.id), 0),
             COALESCE((SELECT MAX(c.updated_at) FROM conversations c WHERE c.task_id = tasks.id), 0)
         )
         WHERE last_active_at = 0;",
    )?;
    ensure_col("custom_tools", "category", "TEXT NOT NULL DEFAULT 'general'")?;
    ensure_col("custom_tools", "language", "TEXT NOT NULL DEFAULT 'bash'")?;
    ensure_col("custom_tools", "script_body", "TEXT NOT NULL DEFAULT ''")?;
    ensure_col("custom_tools", "tags_json", "TEXT NOT NULL DEFAULT '[]'")?;
    ensure_col("custom_tools", "use_count", "INTEGER NOT NULL DEFAULT 0")?;
    ensure_col("custom_tools", "success_count", "INTEGER NOT NULL DEFAULT 0")?;
    ensure_col("custom_tools", "avg_duration_ms", "INTEGER NOT NULL DEFAULT 0")?;
    ensure_col("custom_tools", "last_used_at", "INTEGER NOT NULL DEFAULT 0")?;
    ensure_col("custom_tools", "source", "TEXT NOT NULL DEFAULT 'manual'")?;
    ensure_col("conversations", "agent_key", "TEXT NOT NULL DEFAULT 'dispatcher'")?;
    ensure_col("conversation_messages", "tool_calls_json", "TEXT NOT NULL DEFAULT '[]'")?;
    ensure_col("activity", "span_id", "TEXT NOT NULL DEFAULT ''")?;
    ensure_col("activity", "parent_span_id", "TEXT NOT NULL DEFAULT ''")?;
    ensure_col("activity", "agent_key", "TEXT NOT NULL DEFAULT ''")?;
    ensure_col("activity", "duration_ms", "INTEGER NOT NULL DEFAULT 0")?;
    ensure_col("activity", "meta_json", "TEXT NOT NULL DEFAULT '{}'")?;
    conn.execute_batch(
        "CREATE INDEX IF NOT EXISTS idx_activity_task_span ON activity(task_id, span_id) WHERE span_id != '';",
    )?;
    ensure_col("tasks", "agent_key", "TEXT NOT NULL DEFAULT 'worker'")?;
    ensure_col("llm_profiles", "timeout_secs", "INTEGER NOT NULL DEFAULT 180")?;
    ensure_col("llm_profiles", "temperature", "REAL")?;
    ensure_col("llm_profiles", "reasoning_effort", "TEXT NOT NULL DEFAULT ''")?;
    ensure_col("llm_profiles", "prompt_cache_mode", "TEXT NOT NULL DEFAULT 'auto'")?;
    ensure_col("llm_profiles", "extra_headers_json", "TEXT NOT NULL DEFAULT '{}'")?;
    ensure_col("llm_profiles", "extra_body_json", "TEXT NOT NULL DEFAULT '{}'")?;
    ensure_col("llm_profiles", "input_modalities_json", "TEXT NOT NULL DEFAULT '[\"text\"]'")?;
    ensure_col("llm_profiles", "reasoning_efforts_json", "TEXT NOT NULL DEFAULT ''")?;
    ensure_col("action_reports", "loot_items_json", "TEXT NOT NULL DEFAULT '[]'")?;
    ensure_col("conversations", "source_report_id", "INTEGER")?;
    ensure_col("action_reports", "scope_key", "TEXT NOT NULL DEFAULT ''")?;
    ensure_col("action_reports", "revision", "INTEGER NOT NULL DEFAULT 1")?;
    ensure_col("action_reports", "change_summary", "TEXT NOT NULL DEFAULT ''")?;
    ensure_col("action_reports", "history_json", "TEXT NOT NULL DEFAULT '[]'")?;
    conn.execute_batch(
        "CREATE INDEX IF NOT EXISTS idx_action_reports_scope ON action_reports(scope_key, id DESC) WHERE scope_key != '';",
    )?;
    crate::reports_evolution::consolidate_duplicate_action_reports(conn)?;
    migrate_match_target_check(
        conn,
        "intercept_rules",
        "BEGIN;
         CREATE TABLE intercept_rules_new (
             id              INTEGER PRIMARY KEY,
             name            TEXT NOT NULL UNIQUE,
             enabled         INTEGER NOT NULL DEFAULT 1,
             priority        INTEGER NOT NULL DEFAULT 0,
             match_target    TEXT NOT NULL CHECK (match_target IN ('tool_name','tool_input','shell_command')),
             match_type      TEXT NOT NULL CHECK (match_type IN ('string','regex')),
             pattern         TEXT NOT NULL,
             action          TEXT NOT NULL CHECK (action IN ('allow','deny','ask')),
             message         TEXT NOT NULL DEFAULT '',
             timeout_enabled INTEGER NOT NULL DEFAULT 1,
             timeout_seconds INTEGER NOT NULL DEFAULT 60,
             timeout_action  TEXT NOT NULL DEFAULT 'deny',
             updated_at      INTEGER NOT NULL
         );
         INSERT INTO intercept_rules_new
             SELECT id, name, enabled, priority, match_target, match_type, pattern, action, message,
                    timeout_enabled, timeout_seconds, timeout_action, updated_at
             FROM intercept_rules;
         DROP TABLE intercept_rules;
         ALTER TABLE intercept_rules_new RENAME TO intercept_rules;
         COMMIT;",
    )?;
    migrate_match_target_check(
        conn,
        "task_intercept_rules",
        "BEGIN;
         CREATE TABLE task_intercept_rules_new (
             id           INTEGER PRIMARY KEY,
             task_id      INTEGER NOT NULL REFERENCES tasks(id) ON DELETE CASCADE,
             name         TEXT NOT NULL,
             enabled      INTEGER NOT NULL DEFAULT 1,
             priority     INTEGER NOT NULL DEFAULT 0,
             match_target TEXT NOT NULL CHECK (match_target IN ('tool_name','tool_input','shell_command')),
             match_type   TEXT NOT NULL CHECK (match_type IN ('string','regex')),
             pattern      TEXT NOT NULL,
             action       TEXT NOT NULL CHECK (action IN ('allow','deny','ask')),
             message      TEXT NOT NULL DEFAULT '',
             updated_at   INTEGER NOT NULL,
             UNIQUE(task_id, name)
         );
         INSERT INTO task_intercept_rules_new
             SELECT id, task_id, name, enabled, priority, match_target, match_type, pattern, action, message, updated_at
             FROM task_intercept_rules;
         DROP TABLE task_intercept_rules;
         ALTER TABLE task_intercept_rules_new RENAME TO task_intercept_rules;
         CREATE INDEX IF NOT EXISTS idx_task_intercept_rules_tid ON task_intercept_rules(task_id, enabled);
         COMMIT;",
    )?;
    migrate_evolution_proposals_check(conn)?;
    let _ = conn.execute_batch("PRAGMA user_version = 5;");
    Ok(())
}

impl Storage {
    pub fn clean_legacy_dispatcher_prompt(&self) -> Result<()> {
        if self.get_setting("dispatcher_prompt_clean_v1")?.as_deref() == Some("done") {
            return Ok(());
        }
        let now = Self::now_ts();
        self.with_writer(|conn| {
            let tx = conn.transaction()?;
            if let Some(prompt) = rusqlite::OptionalExtension::optional(tx.query_row(
                "SELECT system_prompt FROM agents WHERE key = 'dispatcher'",
                [],
                |r| r.get::<_, String>(0),
            ))? && (prompt.contains("{{.Goal}}")
                || prompt.contains("add_intent")
                || prompt.contains("list_facts"))
            {
                tx.execute(
                    "UPDATE agents SET system_prompt = '', updated_at = ?1 WHERE key = 'dispatcher'",
                    [now],
                )?;
            }
            tx.execute(
                "INSERT INTO settings(key, value, updated_at) VALUES ('dispatcher_prompt_clean_v1', 'done', ?1)
                 ON CONFLICT(key) DO UPDATE SET value = excluded.value, updated_at = excluded.updated_at",
                [now],
            )?;
            tx.commit()?;
            Ok(())
        })
    }

    pub fn backfill_completed_task_assets(&self) -> Result<()> {
        if self.get_setting("backfill_completed_task_assets_v1")?.as_deref() == Some("done") {
            return Ok(());
        }
        let now = Self::now_ts();
        self.with_writer(|conn| {
            let tx = conn.transaction()?;
            tx.execute(
                "UPDATE assets
                 SET triage_status = 'done'
                 WHERE triage_status IN ('unprocessed', 'processing')
                   AND id IN (
                       SELECT DISTINCT ta.asset_id
                       FROM task_assets ta
                       JOIN tasks t ON t.id = ta.task_id
                       WHERE t.status = 'completed'
                   )
                   AND id NOT IN (
                       SELECT DISTINCT ta2.asset_id
                       FROM task_assets ta2
                       JOIN tasks t2 ON t2.id = ta2.task_id
                       WHERE t2.status IN ('running', 'paused', 'queued', 'settling')
                   )",
                [],
            )?;
            tx.execute(
                "INSERT INTO settings(key, value, updated_at) VALUES ('backfill_completed_task_assets_v1', 'done', ?1)
                 ON CONFLICT(key) DO UPDATE SET value = excluded.value, updated_at = excluded.updated_at",
                [now],
            )?;
            tx.commit()?;
            Ok(())
        })
    }
}

fn migrate_match_target_check(conn: &Connection, table: &str, rebuild_sql: &str) -> Result<()> {
    let sql_opt: Option<String> = conn
        .query_row(
            "SELECT sql FROM sqlite_master WHERE type = 'table' AND name = ?1",
            [table],
            |r| r.get(0),
        )
        .ok();
    let Some(ddl) = sql_opt else {
        return Ok(());
    };
    if ddl.contains("shell_command") {
        return Ok(());
    }
    conn.execute_batch("PRAGMA foreign_keys = OFF;")?;
    let res = conn.execute_batch(rebuild_sql);
    if res.is_err() {
        let _ = conn.execute_batch("ROLLBACK;");
    }
    let fk_res = conn.execute_batch("PRAGMA foreign_keys = ON;");
    res?;
    fk_res?;
    Ok(())
}

fn migrate_evolution_proposals_check(conn: &Connection) -> Result<()> {
    let sql_opt: Option<String> = conn
        .query_row(
            "SELECT sql FROM sqlite_master WHERE type = 'table' AND name = 'evolution_proposals'",
            [],
            |r| r.get(0),
        )
        .ok();
    let Some(ddl) = sql_opt else {
        return Ok(());
    };
    if ddl.contains("skill_prune") {
        return Ok(());
    }
    conn.execute_batch("PRAGMA foreign_keys = OFF;")?;
    let res = conn.execute_batch(
        "BEGIN;
         CREATE TABLE evolution_proposals_new (
             id             INTEGER PRIMARY KEY,
             kind           TEXT NOT NULL CHECK (kind IN ('prompt_improve','script_create','script_improve','script_prune','skill_create','skill_improve','skill_prune','workflow_tune','verifier_create','verifier_improve')),
             target_key     TEXT NOT NULL DEFAULT '',
             title          TEXT NOT NULL,
             rationale      TEXT NOT NULL DEFAULT '',
             evidence_json  TEXT NOT NULL DEFAULT '{}',
             before_text    TEXT NOT NULL DEFAULT '',
             after_text     TEXT NOT NULL DEFAULT '',
             payload_json   TEXT NOT NULL DEFAULT '{}',
             status         TEXT NOT NULL DEFAULT 'pending' CHECK (status IN ('pending','applied','rejected')),
             source_task_id INTEGER,
             created_at     INTEGER NOT NULL,
             applied_at     INTEGER
         );
         INSERT INTO evolution_proposals_new
             SELECT id, kind, target_key, title, rationale, evidence_json, before_text, after_text,
                    payload_json, status, source_task_id, created_at, applied_at
             FROM evolution_proposals;
         DROP TABLE evolution_proposals;
         ALTER TABLE evolution_proposals_new RENAME TO evolution_proposals;
         CREATE INDEX IF NOT EXISTS idx_evolution_status ON evolution_proposals(status, id DESC);
         COMMIT;",
    );
    if res.is_err() {
        let _ = conn.execute_batch("ROLLBACK;");
    }
    let fk_res = conn.execute_batch("PRAGMA foreign_keys = ON;");
    res?;
    fk_res?;
    Ok(())
}
