use rusqlite::{OptionalExtension, params};
use safeguard_core::exploration::{Task, TaskConstraint};
use serde::{Deserialize, Serialize};

use crate::db::Storage;
use crate::error::{Result, StorageError};

pub type TaskScopeRow = (i64, String, String);

#[derive(Debug, Clone, Serialize)]
pub struct TaskCategory {
    pub id: i64,
    pub name: String,
    pub sort_order: i32,
    pub created_at: i64,
}

#[derive(Debug, Clone, Serialize)]
pub struct TaskTemplate {
    pub id: i64,
    pub name: String,
    pub title: String,
    pub goal: String,
    pub description: String,
    pub max_workers: i32,
    pub timeout_seconds: i64,
    pub token_budget: i64,
    pub updated_at: i64,
}

#[derive(Debug, Clone, Deserialize)]
pub struct SaveTaskTemplate {
    pub name: String,
    #[serde(default)]
    pub title: String,
    #[serde(default)]
    pub goal: String,
    #[serde(default)]
    pub description: String,
    #[serde(default = "default_workers")]
    pub max_workers: i32,
    #[serde(default)]
    pub timeout_seconds: i64,
    #[serde(default)]
    pub token_budget: i64,
}

fn default_workers() -> i32 {
    3
}

#[derive(Debug, Clone, Serialize)]
pub struct ManagedArchiveMeta {
    pub id: i64,
    pub task_id: Option<i64>,
    pub title: String,
    pub goal: String,
    pub size_bytes: i64,
    pub created_at: i64,
}

#[derive(Debug, Clone, Serialize)]
pub struct ScheduledJob {
    pub id: i64,
    pub name: String,
    pub enabled: bool,
    pub interval_minutes: i64,
    pub collection_id: Option<i64>,
    pub title: String,
    pub goal: String,
    pub description: String,
    pub max_workers: i32,
    pub timeout_seconds: i64,
    pub last_task_id: Option<i64>,
    pub last_run_at: Option<i64>,
    pub next_run_at: i64,
    pub created_at: i64,
    pub updated_at: i64,
}

#[derive(Debug, Clone, Deserialize)]
pub struct SaveScheduledJob {
    pub name: String,
    #[serde(default = "default_true")]
    pub enabled: bool,
    #[serde(default = "default_interval")]
    pub interval_minutes: i64,
    pub collection_id: Option<i64>,
    pub title: String,
    pub goal: String,
    #[serde(default)]
    pub description: String,
    #[serde(default = "default_workers")]
    pub max_workers: i32,
    #[serde(default)]
    pub timeout_seconds: i64,
}

fn default_true() -> bool {
    true
}
fn default_interval() -> i64 {
    60
}

#[derive(Debug, Clone, Serialize)]
pub struct FindingDiff {
    pub current_task_id: i64,
    pub previous_task_id: Option<i64>,
    pub new_findings_count: usize,
    pub new_titles: Vec<String>,
}

impl Storage {
    pub fn list_task_categories(&self) -> Result<Vec<TaskCategory>> {
        self.with_reader(|conn| {
            let mut stmt = conn.prepare_cached(
                "SELECT id, name, sort_order, created_at FROM task_categories ORDER BY sort_order ASC, id ASC",
            )?;
            let rows = stmt.query_map([], |r| {
                Ok(TaskCategory {
                    id: r.get(0)?,
                    name: r.get(1)?,
                    sort_order: r.get(2)?,
                    created_at: r.get(3)?,
                })
            })?;
            rows.collect::<std::result::Result<Vec<_>, _>>()
                .map_err(Into::into)
        })
    }

    pub fn create_task_category(&self, name: &str) -> Result<TaskCategory> {
        let trimmed = name.trim();
        if trimmed.is_empty() {
            return Err(StorageError::Core(safeguard_core::CoreError::InvalidInput(
                "category name is empty".into(),
            )));
        }
        let now = Self::now_ts();
        self.with_writer(|conn| {
            conn.execute(
                "INSERT INTO task_categories(name, created_at) VALUES (?1, ?2)",
                params![trimmed, now],
            )?;
            let id = conn.last_insert_rowid();
            Ok(TaskCategory {
                id,
                name: trimmed.into(),
                sort_order: 0,
                created_at: now,
            })
        })
    }

    pub fn rename_task_category(&self, id: i64, name: &str) -> Result<bool> {
        let trimmed = name.trim();
        if trimmed.is_empty() {
            return Ok(false);
        }
        self.with_writer(|conn| {
            let n = conn.execute(
                "UPDATE task_categories SET name = ?2 WHERE id = ?1",
                params![id, trimmed],
            )?;
            Ok(n > 0)
        })
    }

    pub fn delete_task_category(&self, id: i64) -> Result<bool> {
        self.with_writer(|conn| {
            conn.execute("UPDATE tasks SET category_id = NULL WHERE category_id = ?1", [id])?;
            let n = conn.execute("DELETE FROM task_categories WHERE id = ?1", [id])?;
            Ok(n > 0)
        })
    }

    pub fn set_tasks_category_batch(&self, task_ids: &[i64], category_id: Option<i64>) -> Result<usize> {
        if task_ids.is_empty() {
            return Ok(0);
        }
        self.with_writer(|conn| {
            let tx = conn.transaction()?;
            let mut total = 0usize;
            {
                let mut stmt =
                    tx.prepare_cached("UPDATE tasks SET category_id = ?2 WHERE id = ?1")?;
                for &tid in task_ids {
                    total += stmt.execute(params![tid, category_id])?;
                }
            }
            tx.commit()?;
            Ok(total)
        })
    }

    pub fn list_task_templates(&self) -> Result<Vec<TaskTemplate>> {
        self.with_reader(|conn| {
            let mut stmt = conn.prepare_cached(
                "SELECT id, name, title, goal, description, max_workers, timeout_seconds, token_budget, updated_at
                 FROM task_templates ORDER BY id DESC",
            )?;
            let rows = stmt.query_map([], scan_template_row)?;
            rows.collect::<std::result::Result<Vec<_>, _>>()
                .map_err(Into::into)
        })
    }

    pub fn create_task_template(&self, req: &SaveTaskTemplate) -> Result<TaskTemplate> {
        let now = Self::now_ts();
        let name = req.name.trim();
        if name.is_empty() {
            return Err(StorageError::Core(safeguard_core::CoreError::InvalidInput(
                "template name is required".into(),
            )));
        }
        self.with_writer(|conn| {
            conn.execute(
                "INSERT INTO task_templates(name, title, goal, description, max_workers, timeout_seconds, token_budget, updated_at)
                 VALUES (?1, ?2, ?3, ?4, ?5, ?6, ?7, ?8)",
                params![
                    name,
                    req.title.trim(),
                    req.goal.trim(),
                    req.description.trim(),
                    req.max_workers.clamp(1, 32),
                    req.timeout_seconds.max(0),
                    req.token_budget.max(0),
                    now
                ],
            )?;
            let id = conn.last_insert_rowid();
            conn.query_row(
                "SELECT id, name, title, goal, description, max_workers, timeout_seconds, token_budget, updated_at
                 FROM task_templates WHERE id = ?1",
                [id],
                scan_template_row,
            )
            .map_err(Into::into)
        })
    }

    pub fn update_task_template(&self, id: i64, req: &SaveTaskTemplate) -> Result<Option<TaskTemplate>> {
        let now = Self::now_ts();
        self.with_writer(|conn| {
            let n = conn.execute(
                "UPDATE task_templates SET name = ?2, title = ?3, goal = ?4, description = ?5,
                    max_workers = ?6, timeout_seconds = ?7, token_budget = ?8, updated_at = ?9
                 WHERE id = ?1",
                params![
                    id,
                    req.name.trim(),
                    req.title.trim(),
                    req.goal.trim(),
                    req.description.trim(),
                    req.max_workers.clamp(1, 32),
                    req.timeout_seconds.max(0),
                    req.token_budget.max(0),
                    now
                ],
            )?;
            if n == 0 {
                return Ok(None);
            }
            conn.query_row(
                "SELECT id, name, title, goal, description, max_workers, timeout_seconds, token_budget, updated_at
                 FROM task_templates WHERE id = ?1",
                [id],
                scan_template_row,
            )
            .optional()
            .map_err(Into::into)
        })
    }

    pub fn delete_task_template(&self, id: i64) -> Result<bool> {
        self.with_writer(|conn| {
            let n = conn.execute("DELETE FROM task_templates WHERE id = ?1", [id])?;
            Ok(n > 0)
        })
    }

    #[allow(clippy::too_many_arguments)]
    pub fn update_task_metadata(
        &self,
        task_id: i64,
        title: Option<&str>,
        goal: Option<&str>,
        description: Option<&str>,
        max_workers: Option<usize>,
        timeout_seconds: Option<i64>,
        token_budget: Option<i64>,
        category_id: Option<Option<i64>>,
    ) -> Result<bool> {
        type ExistingMeta = (String, String, String, i64, i64, i64, Option<i64>);
        let now = Self::now_ts();
        self.with_writer(|conn| {
            let existing: Option<ExistingMeta> = conn
                .query_row(
                    "SELECT title, goal, description, max_workers, timeout_seconds, token_budget, category_id
                     FROM tasks WHERE id = ?1",
                    [task_id],
                    |r| {
                        Ok((
                            r.get(0)?,
                            r.get(1)?,
                            r.get(2)?,
                            r.get(3)?,
                            r.get(4)?,
                            r.get(5)?,
                            r.get(6)?,
                        ))
                    },
                )
                .optional()?;
            let Some((cur_t, cur_g, cur_d, cur_w, cur_to, cur_b, cur_cat)) = existing else {
                return Ok(false);
            };
            conn.execute(
                "UPDATE tasks SET title = ?2, goal = ?3, description = ?4, max_workers = ?5,
                    timeout_seconds = ?6, token_budget = ?7, category_id = ?8, updated_at = ?9,
                    last_active_at = MAX(last_active_at, ?9)
                 WHERE id = ?1",
                params![
                    task_id,
                    title.map(|s| s.trim().to_string()).unwrap_or(cur_t),
                    goal.map(|s| s.trim().to_string()).unwrap_or(cur_g),
                    description.map(|s| s.trim().to_string()).unwrap_or(cur_d),
                    max_workers.map(|w| w.clamp(1, 32) as i64).unwrap_or(cur_w),
                    timeout_seconds.map(|v| v.max(0)).unwrap_or(cur_to),
                    token_budget.map(|v| v.max(0)).unwrap_or(cur_b),
                    category_id.unwrap_or(cur_cat),
                    now
                ],
            )?;
            Ok(true)
        })
    }

    pub fn set_task_llm_profile(&self, task_id: i64, profile_id: Option<i64>) -> Result<bool> {
        let now = Self::now_ts();
        self.with_writer(|conn| {
            let n = conn.execute(
                "UPDATE tasks SET llm_profile_id = ?2, updated_at = ?3 WHERE id = ?1",
                params![task_id, profile_id, now],
            )?;
            Ok(n > 0)
        })
    }

    pub fn edit_task_goal(&self, task_id: i64, goal_id: i64, summary: &str) -> Result<bool> {
        let now = Self::now_ts();
        self.with_writer(|conn| {
            let n = conn.execute(
                "UPDATE exploration_nodes SET summary = ?3, updated_at = ?4
                 WHERE task_id = ?1 AND id = ?2 AND kind = 'goal'",
                params![task_id, goal_id, summary.trim(), now],
            )?;
            Ok(n > 0)
        })
    }

    pub fn edit_task_constraint(&self, task_id: i64, cid: i64, kind: &str, text: &str) -> Result<Option<TaskConstraint>> {
        let k = if kind.eq_ignore_ascii_case("allow") {
            "allow"
        } else {
            "deny"
        };
        self.with_writer(|conn| {
            let n = conn.execute(
                "UPDATE task_constraints SET kind = ?3, text = ?4 WHERE task_id = ?1 AND id = ?2",
                params![task_id, cid, k, text.trim()],
            )?;
            if n == 0 {
                return Ok(None);
            }
            conn.query_row(
                "SELECT id, task_id, kind, text, created_at FROM task_constraints WHERE id = ?1",
                [cid],
                |r| {
                    Ok(TaskConstraint {
                        id: r.get(0)?,
                        task_id: r.get(1)?,
                        kind: r.get(2)?,
                        text: r.get(3)?,
                        created_at: r.get(4)?,
                    })
                },
            )
            .optional()
            .map_err(Into::into)
        })
    }

    pub fn delete_task_constraint(&self, task_id: i64, cid: i64) -> Result<bool> {
        self.with_writer(|conn| {
            let n = conn.execute(
                "DELETE FROM task_constraints WHERE task_id = ?1 AND id = ?2",
                params![task_id, cid],
            )?;
            Ok(n > 0)
        })
    }

    pub fn delete_task_scope(&self, task_id: i64, scope_id: i64) -> Result<bool> {
        self.with_writer(|conn| {
            let n = conn.execute(
                "DELETE FROM task_scopes WHERE task_id = ?1 AND id = ?2",
                params![task_id, scope_id],
            )?;
            Ok(n > 0)
        })
    }

    pub fn list_task_scopes_rows(&self, task_id: i64) -> Result<Vec<TaskScopeRow>> {
        self.with_reader(|conn| {
            let mut stmt = conn.prepare_cached(
                "SELECT id, kind, value FROM task_scopes WHERE task_id = ?1 ORDER BY id ASC",
            )?;
            let rows = stmt.query_map([task_id], |r| Ok((r.get(0)?, r.get(1)?, r.get(2)?)))?;
            rows.collect::<std::result::Result<Vec<_>, _>>()
                .map_err(Into::into)
        })
    }

    pub fn list_task_scopes_paged(
        &self,
        task_id: i64,
        q: Option<&str>,
        limit: usize,
    ) -> Result<(Vec<TaskScopeRow>, usize)> {
        let lim = limit.clamp(1, 500) as i64;
        let query = q.map(str::trim).filter(|s| !s.is_empty());
        self.with_reader(|conn| {
            let total: i64 = if let Some(needle) = query {
                conn.query_row(
                    "SELECT COUNT(*) FROM task_scopes
                     WHERE task_id = ?1 AND instr(LOWER(kind || ':' || value), LOWER(?2)) > 0",
                    params![task_id, needle],
                    |r| r.get(0),
                )?
            } else {
                conn.query_row(
                    "SELECT COUNT(*) FROM task_scopes WHERE task_id = ?1",
                    [task_id],
                    |r| r.get(0),
                )?
            };
            let items = if let Some(needle) = query {
                let mut stmt = conn.prepare_cached(
                    "SELECT id, kind, value FROM task_scopes
                     WHERE task_id = ?1 AND instr(LOWER(kind || ':' || value), LOWER(?2)) > 0
                     ORDER BY id ASC LIMIT ?3",
                )?;
                let rows = stmt.query_map(params![task_id, needle, lim], |r| {
                    Ok((r.get(0)?, r.get(1)?, r.get(2)?))
                })?;
                rows.collect::<std::result::Result<Vec<_>, _>>()?
            } else {
                let mut stmt = conn.prepare_cached(
                    "SELECT id, kind, value FROM task_scopes
                     WHERE task_id = ?1 ORDER BY id ASC LIMIT ?2",
                )?;
                let rows = stmt.query_map(params![task_id, lim], |r| {
                    Ok((r.get(0)?, r.get(1)?, r.get(2)?))
                })?;
                rows.collect::<std::result::Result<Vec<_>, _>>()?
            };
            Ok((items, total.max(0) as usize))
        })
    }

    pub fn attach_task_assets(&self, task_id: i64, asset_ids: &[i64]) -> Result<usize> {
        if asset_ids.is_empty() {
            return Ok(0);
        }
        let begin_id = self.begin_node_id(task_id)?;
        self.with_writer(|conn| {
            let tx = conn.transaction()?;
            let mut added = 0usize;
            {
                let mut stmt = tx.prepare_cached(
                    "INSERT INTO task_assets(task_id, asset_id, source_node_id)
                     VALUES (?1, ?2, ?3) ON CONFLICT DO NOTHING",
                )?;
                for &aid in asset_ids {
                    added += stmt.execute(params![task_id, aid, begin_id])?;
                }
            }
            tx.commit()?;
            Ok(added)
        })
    }

    pub fn detach_task_asset(&self, task_id: i64, asset_id: i64) -> Result<bool> {
        self.with_writer(|conn| {
            let n = conn.execute(
                "DELETE FROM task_assets WHERE task_id = ?1 AND asset_id = ?2",
                params![task_id, asset_id],
            )?;
            Ok(n > 0)
        })
    }

    pub fn save_managed_archive(&self, task_id: i64) -> Result<ManagedArchiveMeta> {
        let Some(task) = self.get_task(task_id)? else {
            return Err(StorageError::NotFound(format!("task {task_id} not found")));
        };
        let bytes = self.export_task_archive_zst(task_id)?;
        let size = bytes.len() as i64;
        let now = Self::now_ts();
        self.with_writer(|conn| {
            conn.execute(
                "INSERT INTO task_archives(task_id, title, goal, size_bytes, archive_zstd, created_at)
                 VALUES (?1, ?2, ?3, ?4, ?5, ?6)",
                params![task_id, task.title, task.goal, size, &bytes, now],
            )?;
            let id = conn.last_insert_rowid();
            Ok(ManagedArchiveMeta {
                id,
                task_id: Some(task_id),
                title: task.title,
                goal: task.goal,
                size_bytes: size,
                created_at: now,
            })
        })
    }

    pub fn list_managed_archives(&self) -> Result<Vec<ManagedArchiveMeta>> {
        self.with_reader(|conn| {
            let mut stmt = conn.prepare_cached(
                "SELECT id, task_id, title, goal, size_bytes, created_at
                 FROM task_archives ORDER BY id DESC",
            )?;
            let rows = stmt.query_map([], |r| {
                Ok(ManagedArchiveMeta {
                    id: r.get(0)?,
                    task_id: r.get(1)?,
                    title: r.get(2)?,
                    goal: r.get(3)?,
                    size_bytes: r.get(4)?,
                    created_at: r.get(5)?,
                })
            })?;
            rows.collect::<std::result::Result<Vec<_>, _>>()
                .map_err(Into::into)
        })
    }

    pub fn get_managed_archive_bytes(&self, id: i64) -> Result<Option<Vec<u8>>> {
        self.with_reader(|conn| {
            conn.query_row(
                "SELECT archive_zstd FROM task_archives WHERE id = ?1",
                [id],
                |r| r.get(0),
            )
            .optional()
            .map_err(Into::into)
        })
    }

    pub fn restore_managed_archive(&self, id: i64) -> Result<Task> {
        let Some(bytes) = self.get_managed_archive_bytes(id)? else {
            return Err(StorageError::NotFound(format!("archive {id} not found")));
        };
        self.restore_task_archive_zst(&bytes)
    }

    pub fn delete_managed_archive(&self, id: i64) -> Result<bool> {
        self.with_writer(|conn| {
            let n = conn.execute("DELETE FROM task_archives WHERE id = ?1", [id])?;
            Ok(n > 0)
        })
    }

    pub fn list_scheduled_jobs(&self) -> Result<Vec<ScheduledJob>> {
        self.with_reader(|conn| {
            let mut stmt = conn.prepare_cached(
                "SELECT id, name, enabled, interval_minutes, collection_id, title, goal,
                        description, max_workers, timeout_seconds, last_task_id, last_run_at,
                        next_run_at, created_at, updated_at
                 FROM scheduled_jobs ORDER BY id DESC",
            )?;
            let rows = stmt.query_map([], scan_job_row)?;
            rows.collect::<std::result::Result<Vec<_>, _>>()
                .map_err(Into::into)
        })
    }

    pub fn get_scheduled_job(&self, id: i64) -> Result<Option<ScheduledJob>> {
        self.with_reader(|conn| {
            conn.query_row(
                "SELECT id, name, enabled, interval_minutes, collection_id, title, goal,
                        description, max_workers, timeout_seconds, last_task_id, last_run_at,
                        next_run_at, created_at, updated_at
                 FROM scheduled_jobs WHERE id = ?1",
                [id],
                scan_job_row,
            )
            .optional()
            .map_err(Into::into)
        })
    }

    pub fn create_scheduled_job(&self, req: &SaveScheduledJob) -> Result<ScheduledJob> {
        let now = Self::now_ts();
        let interval = req.interval_minutes.clamp(1, 525_600);
        let next_run = now.saturating_add(interval.saturating_mul(60));
        self.with_writer(|conn| {
            conn.execute(
                "INSERT INTO scheduled_jobs(
                    name, enabled, interval_minutes, collection_id, title, goal, description,
                    max_workers, timeout_seconds, next_run_at, created_at, updated_at
                 ) VALUES (?1, ?2, ?3, ?4, ?5, ?6, ?7, ?8, ?9, ?10, ?11, ?11)",
                params![
                    req.name.trim(),
                    if req.enabled { 1 } else { 0 },
                    interval,
                    req.collection_id,
                    req.title.trim(),
                    req.goal.trim(),
                    req.description.trim(),
                    req.max_workers.clamp(1, 32),
                    req.timeout_seconds.max(0),
                    next_run,
                    now
                ],
            )?;
            let id = conn.last_insert_rowid();
            conn.query_row(
                "SELECT id, name, enabled, interval_minutes, collection_id, title, goal,
                        description, max_workers, timeout_seconds, last_task_id, last_run_at,
                        next_run_at, created_at, updated_at
                 FROM scheduled_jobs WHERE id = ?1",
                [id],
                scan_job_row,
            )
            .map_err(Into::into)
        })
    }

    pub fn update_scheduled_job(&self, id: i64, req: &SaveScheduledJob) -> Result<Option<ScheduledJob>> {
        let now = Self::now_ts();
        let interval = req.interval_minutes.clamp(1, 525_600);
        let next_run = now.saturating_add(interval.saturating_mul(60));
        self.with_writer(|conn| {
            let n = conn.execute(
                "UPDATE scheduled_jobs SET name = ?2, enabled = ?3, interval_minutes = ?4,
                    collection_id = ?5, title = ?6, goal = ?7, description = ?8,
                    max_workers = ?9, timeout_seconds = ?10,
                    next_run_at = CASE WHEN interval_minutes != ?4 THEN ?11 ELSE next_run_at END,
                    updated_at = ?12
                 WHERE id = ?1",
                params![
                    id,
                    req.name.trim(),
                    if req.enabled { 1 } else { 0 },
                    interval,
                    req.collection_id,
                    req.title.trim(),
                    req.goal.trim(),
                    req.description.trim(),
                    req.max_workers.clamp(1, 32),
                    req.timeout_seconds.max(0),
                    next_run,
                    now
                ],
            )?;
            if n == 0 {
                return Ok(None);
            }
            conn.query_row(
                "SELECT id, name, enabled, interval_minutes, collection_id, title, goal,
                        description, max_workers, timeout_seconds, last_task_id, last_run_at,
                        next_run_at, created_at, updated_at
                 FROM scheduled_jobs WHERE id = ?1",
                [id],
                scan_job_row,
            )
            .optional()
            .map_err(Into::into)
        })
    }

    pub fn delete_scheduled_job(&self, id: i64) -> Result<bool> {
        self.with_writer(|conn| {
            let n = conn.execute("DELETE FROM scheduled_jobs WHERE id = ?1", [id])?;
            Ok(n > 0)
        })
    }

    pub fn list_due_scheduled_jobs(&self, now_ts: i64) -> Result<Vec<ScheduledJob>> {
        self.with_reader(|conn| {
            let mut stmt = conn.prepare_cached(
                "SELECT id, name, enabled, interval_minutes, collection_id, title, goal,
                        description, max_workers, timeout_seconds, last_task_id, last_run_at,
                        next_run_at, created_at, updated_at
                 FROM scheduled_jobs WHERE enabled = 1 AND next_run_at <= ?1 ORDER BY next_run_at ASC",
            )?;
            let rows = stmt.query_map([now_ts], scan_job_row)?;
            rows.collect::<std::result::Result<Vec<_>, _>>()
                .map_err(Into::into)
        })
    }

    pub fn mark_scheduled_job_ran(&self, job_id: i64, task_id: i64) -> Result<()> {
        let now = Self::now_ts();
        self.with_writer(|conn| {
            conn.execute(
                "UPDATE scheduled_jobs SET last_task_id = ?2, last_run_at = ?3,
                    next_run_at = ?3 + MIN(MAX(interval_minutes, 1), 525600) * 60, updated_at = ?3
                 WHERE id = ?1",
                params![job_id, task_id, now],
            )?;
            Ok(())
        })
    }

    pub fn compute_finding_diff(&self, cur_task_id: i64, prev_task_id: Option<i64>) -> Result<FindingDiff> {
        let cur = self.list_findings(Some(cur_task_id), 2000)?;
        let prev_titles: std::collections::HashSet<String> = match prev_task_id {
            Some(pid) => self
                .list_findings(Some(pid), 2000)?
                .into_iter()
                .map(|f| format!("{}::{}", f.vuln_type, f.title))
                .collect(),
            None => std::collections::HashSet::new(),
        };
        let new_titles: Vec<String> = cur
            .into_iter()
            .filter(|f| !prev_titles.contains(&format!("{}::{}", f.vuln_type, f.title)))
            .map(|f| format!("[{}] {}", f.severity.as_str(), f.title))
            .collect();
        Ok(FindingDiff {
            current_task_id: cur_task_id,
            previous_task_id: prev_task_id,
            new_findings_count: new_titles.len(),
            new_titles,
        })
    }
}

fn scan_template_row(r: &rusqlite::Row<'_>) -> rusqlite::Result<TaskTemplate> {
    Ok(TaskTemplate {
        id: r.get(0)?,
        name: r.get(1)?,
        title: r.get(2)?,
        goal: r.get(3)?,
        description: r.get(4)?,
        max_workers: r.get(5)?,
        timeout_seconds: r.get(6)?,
        token_budget: r.get(7)?,
        updated_at: r.get(8)?,
    })
}

fn scan_job_row(r: &rusqlite::Row<'_>) -> rusqlite::Result<ScheduledJob> {
    Ok(ScheduledJob {
        id: r.get(0)?,
        name: r.get(1)?,
        enabled: r.get::<_, i64>(2)? != 0,
        interval_minutes: r.get(3)?,
        collection_id: r.get(4)?,
        title: r.get(5)?,
        goal: r.get(6)?,
        description: r.get(7)?,
        max_workers: r.get(8)?,
        timeout_seconds: r.get(9)?,
        last_task_id: r.get(10)?,
        last_run_at: r.get(11)?,
        next_run_at: r.get(12)?,
        created_at: r.get(13)?,
        updated_at: r.get(14)?,
    })
}
