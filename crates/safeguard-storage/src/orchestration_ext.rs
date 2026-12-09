use rusqlite::{OptionalExtension, params};
use serde::{Deserialize, Serialize};

use crate::db::Storage;
use crate::error::{Result, StorageError};

const CONV_SELECT_COLS: &str =
    "id, title, profile_id, task_id, agent_key, archived, archived_at, created_at, updated_at, context_finding_ids_json, source_report_id";

#[derive(Debug, Clone, Serialize)]
pub struct Conversation {
    pub id: i64,
    pub title: String,
    pub profile_id: Option<i64>,
    pub task_id: Option<i64>,
    #[serde(default)]
    pub source_report_id: Option<i64>,
    pub agent_key: String,
    #[serde(default)]
    pub context_finding_ids: Vec<i64>,
    pub archived: bool,
    pub archived_at: Option<i64>,
    pub created_at: i64,
    pub updated_at: i64,
}

#[derive(Debug, Clone, Serialize)]
pub struct ConversationMessage {
    pub id: i64,
    pub conversation_id: i64,
    pub role: String,
    pub content: String,
    pub tool_calls: Vec<serde_json::Value>,
    pub created_at: i64,
}

#[derive(Debug, Clone, Serialize, Deserialize)]
pub struct AgentRecord {
    pub key: String,
    pub name: String,
    pub role: String,
    pub description: String,
    pub avatar: String,
    pub color: String,
    pub is_builtin: bool,
    pub enabled: bool,
    pub system_prompt: String,
    pub wrapup_prompt: String,
    pub tool_groups: Vec<String>,
    pub tools: Vec<String>,
    pub scripts: Vec<String>,
    pub skills: Vec<String>,
    pub mcp_servers: Vec<String>,
    pub llm_profile_id: Option<i64>,
    pub max_turns: i32,
    pub timeout_seconds: i32,
    pub config: serde_json::Value,
    pub created_at: i64,
    pub updated_at: i64,
}

#[derive(Debug, Clone, Deserialize, Default)]
pub struct SaveAgentInput {
    pub key: String,
    pub name: String,
    #[serde(default = "default_role")]
    pub role: String,
    #[serde(default)]
    pub description: String,
    #[serde(default = "default_avatar")]
    pub avatar: String,
    #[serde(default = "default_color")]
    pub color: String,
    #[serde(default = "default_true")]
    pub enabled: bool,
    #[serde(default)]
    pub system_prompt: String,
    #[serde(default)]
    pub wrapup_prompt: String,
    #[serde(default)]
    pub tool_groups: Vec<String>,
    #[serde(default)]
    pub tools: Vec<String>,
    #[serde(default)]
    pub scripts: Vec<String>,
    #[serde(default)]
    pub skills: Vec<String>,
    #[serde(default)]
    pub mcp_servers: Vec<String>,
    #[serde(default)]
    pub llm_profile_id: Option<i64>,
    #[serde(default = "default_max_turns")]
    pub max_turns: i32,
    #[serde(default = "default_agent_timeout")]
    pub timeout_seconds: i32,
    #[serde(default)]
    pub config: Option<serde_json::Value>,
    #[serde(default)]
    pub note: String,
}

fn default_role() -> String {
    "specialist".into()
}
fn default_avatar() -> String {
    "bot".into()
}
fn default_color() -> String {
    "cyan".into()
}
fn default_max_turns() -> i32 {
    20
}
fn default_agent_timeout() -> i32 {
    300
}

#[derive(Debug, Clone, Serialize)]
pub struct AgentConfigRow {
    pub agent_key: String,
    pub system_prompt: String,
    pub wrapup_prompt: String,
    pub updated_at: i64,
}

#[derive(Debug, Clone, Serialize)]
pub struct PromptVersionRow {
    pub id: i64,
    pub agent_key: String,
    pub system_prompt: String,
    pub wrapup_prompt: String,
    pub note: String,
    pub created_at: i64,
}

#[derive(Debug, Clone, Serialize)]
pub struct CustomTool {
    pub key: String,
    pub name: String,
    pub description: String,
    pub command_template: String,
    pub params_schema_json: String,
    pub enabled: bool,
    pub timeout_seconds: i32,
    pub category: String,
    pub language: String,
    pub script_body: String,
    pub tags: Vec<String>,
    pub use_count: i64,
    pub success_count: i64,
    pub avg_duration_ms: i64,
    pub last_used_at: i64,
    pub source: String,
    pub updated_at: i64,
}

#[derive(Debug, Clone, Deserialize, Default)]
pub struct SaveCustomTool {
    pub key: String,
    pub name: String,
    #[serde(default)]
    pub description: String,
    #[serde(default)]
    pub command_template: String,
    #[serde(default = "default_schema")]
    pub params_schema_json: String,
    #[serde(default = "default_true")]
    pub enabled: bool,
    #[serde(default = "default_timeout")]
    pub timeout_seconds: i32,
    #[serde(default = "default_script_category")]
    pub category: String,
    #[serde(default = "default_script_lang")]
    pub language: String,
    #[serde(default)]
    pub script_body: String,
    #[serde(default)]
    pub tags: Vec<String>,
    #[serde(default = "default_script_source")]
    pub source: String,
}

fn default_script_category() -> String {
    "general".into()
}
fn default_script_lang() -> String {
    "bash".into()
}
fn default_script_source() -> String {
    "manual".into()
}

fn default_schema() -> String {
    "{}".into()
}
fn default_true() -> bool {
    true
}
fn default_timeout() -> i32 {
    30
}

#[derive(Debug, Clone, Serialize)]
pub struct MissingSkillRow {
    pub name: String,
    pub hit_count: i64,
    pub last_seen: i64,
}

impl Storage {
    pub fn list_conversations(&self) -> Result<Vec<Conversation>> {
        self.list_conversations_filtered(None)
    }

    pub fn list_conversations_filtered(&self, agent_key: Option<&str>) -> Result<Vec<Conversation>> {
        self.list_conversations_scoped(agent_key, None, false)
    }

    pub fn list_conversations_scoped(
        &self,
        agent_key: Option<&str>,
        task_id: Option<i64>,
        global_only: bool,
    ) -> Result<Vec<Conversation>> {
        self.list_conversations_scoped_ex(agent_key, task_id, global_only, None)
    }

    pub fn list_conversations_scoped_ex(
        &self,
        agent_key: Option<&str>,
        task_id: Option<i64>,
        global_only: bool,
        archived: Option<bool>,
    ) -> Result<Vec<Conversation>> {
        use rusqlite::ToSql;
        self.with_reader(|conn| {
            let ak_opt = agent_key
                .map(str::trim)
                .filter(|s| !s.is_empty())
                .map(str::to_string);
            let mut conds: Vec<String> = Vec::new();
            let mut binds: Vec<Box<dyn ToSql>> = Vec::new();
            if let Some(tid) = task_id {
                binds.push(Box::new(tid));
                conds.push(format!("task_id = ?{}", binds.len()));
            } else if global_only {
                conds.push("task_id IS NULL".to_string());
            }
            if let Some(ak) = ak_opt {
                binds.push(Box::new(ak));
                conds.push(format!("agent_key = ?{}", binds.len()));
            }
            if let Some(arch) = archived {
                binds.push(Box::new(if arch { 1_i64 } else { 0_i64 }));
                conds.push(format!("archived = ?{}", binds.len()));
            }
            let where_sql = if conds.is_empty() {
                String::new()
            } else {
                format!(" WHERE {}", conds.join(" AND "))
            };
            let sql = format!(
                "SELECT {CONV_SELECT_COLS}
                 FROM conversations{where_sql} ORDER BY updated_at DESC, id DESC"
            );
            let mut stmt = conn.prepare(&sql)?;
            let refs: Vec<&dyn ToSql> = binds.iter().map(|b| b.as_ref()).collect();
            let rows = stmt.query_map(refs.as_slice(), scan_conv_row)?;
            rows.collect::<std::result::Result<Vec<_>, _>>()
                .map_err(Into::into)
        })
    }

    pub fn get_or_create_task_conversation(
        &self,
        task_id: i64,
        title: &str,
        agent_key: &str,
    ) -> Result<Conversation> {
        let now = Self::now_ts();
        let eff_title = if title.trim().is_empty() {
            format!("任务 #{task_id} 对话")
        } else {
            title.trim().to_string()
        };
        let eff_ak = if agent_key.trim().is_empty() {
            "dispatcher"
        } else {
            agent_key.trim()
        };
        self.with_writer(|conn| {
            let tx = conn.transaction_with_behavior(rusqlite::TransactionBehavior::Immediate)?;
            let sql = format!(
                "SELECT {CONV_SELECT_COLS}
                 FROM conversations WHERE task_id = ?1 ORDER BY updated_at DESC, id DESC LIMIT 1"
            );
            if let Some(conv) = tx.query_row(&sql, [task_id], scan_conv_row).optional()? {
                tx.commit()?;
                return Ok(conv);
            }
            tx.execute(
                "INSERT INTO conversations(title, profile_id, task_id, agent_key, created_at, updated_at)
                 VALUES (?1, NULL, ?2, ?3, ?4, ?4)",
                params![eff_title, task_id, eff_ak, now],
            )?;
            let id = tx.last_insert_rowid();
            let sel = format!("SELECT {CONV_SELECT_COLS} FROM conversations WHERE id = ?1");
            let conv = tx.query_row(&sel, [id], scan_conv_row)?;
            tx.commit()?;
            Ok(conv)
        })
    }

    pub fn create_conversation(
        &self,
        title: &str,
        profile_id: Option<i64>,
        task_id: Option<i64>,
    ) -> Result<Conversation> {
        self.create_conversation_for_agent(title, profile_id, task_id, "dispatcher")
    }

    pub fn create_conversation_for_agent(
        &self,
        title: &str,
        profile_id: Option<i64>,
        task_id: Option<i64>,
        agent_key: &str,
    ) -> Result<Conversation> {
        self.create_conversation_with_findings(title, profile_id, task_id, agent_key, &[])
    }

    pub fn create_conversation_with_findings(
        &self,
        title: &str,
        profile_id: Option<i64>,
        task_id: Option<i64>,
        agent_key: &str,
        context_finding_ids: &[i64],
    ) -> Result<Conversation> {
        self.create_conversation_with_context(
            title,
            profile_id,
            task_id,
            agent_key,
            context_finding_ids,
            None,
        )
    }

    pub fn create_conversation_with_context(
        &self,
        title: &str,
        profile_id: Option<i64>,
        task_id: Option<i64>,
        agent_key: &str,
        context_finding_ids: &[i64],
        source_report_id: Option<i64>,
    ) -> Result<Conversation> {
        let now = Self::now_ts();
        let t = if title.trim().is_empty() {
            "新对话"
        } else {
            title.trim()
        };
        let ak = if agent_key.trim().is_empty() {
            "dispatcher"
        } else {
            agent_key.trim()
        };
        let mut dedup_ids: Vec<i64> = Vec::new();
        for &fid in context_finding_ids {
            if fid > 0 && !dedup_ids.contains(&fid) {
                dedup_ids.push(fid);
            }
        }
        let fids_json = serde_json::to_string(&dedup_ids).unwrap_or_else(|_| "[]".into());
        self.with_writer(|conn| {
            conn.execute(
                "INSERT INTO conversations(title, profile_id, task_id, agent_key, context_finding_ids_json, source_report_id, created_at, updated_at)
                 VALUES (?1, ?2, ?3, ?4, ?5, ?6, ?7, ?7)",
                params![t, profile_id, task_id, ak, fids_json, source_report_id, now],
            )?;
            let id = conn.last_insert_rowid();
            let sql = format!("SELECT {CONV_SELECT_COLS} FROM conversations WHERE id = ?1");
            conn.query_row(&sql, [id], scan_conv_row)
                .map_err(Into::into)
        })
    }

    pub fn update_conversation_findings(&self, id: i64, finding_ids: &[i64]) -> Result<bool> {
        let mut dedup_ids: Vec<i64> = Vec::new();
        for &fid in finding_ids {
            if fid > 0 && !dedup_ids.contains(&fid) {
                dedup_ids.push(fid);
            }
        }
        let fids_json = serde_json::to_string(&dedup_ids).unwrap_or_else(|_| "[]".into());
        let now = Self::now_ts();
        self.with_writer(|conn| {
            let n = conn.execute(
                "UPDATE conversations SET context_finding_ids_json = ?2, updated_at = ?3 WHERE id = ?1",
                params![id, fids_json, now],
            )?;
            Ok(n > 0)
        })
    }

    pub fn get_conversation(&self, id: i64) -> Result<Option<Conversation>> {
        self.with_reader(|conn| {
            let sql = format!("SELECT {CONV_SELECT_COLS} FROM conversations WHERE id = ?1");
            conn.query_row(&sql, [id], scan_conv_row)
                .optional()
                .map_err(Into::into)
        })
    }

    pub fn set_conversation_archived(&self, id: i64, archived: bool) -> Result<bool> {
        let archived_at = if archived { Some(Self::now_ts()) } else { None };
        self.with_writer(|conn| {
            let n = conn.execute(
                "UPDATE conversations SET archived = ?2, archived_at = ?3 WHERE id = ?1",
                params![id, if archived { 1 } else { 0 }, archived_at],
            )?;
            Ok(n > 0)
        })
    }

    pub fn update_conversation(
        &self,
        id: i64,
        title: Option<&str>,
        profile_id: Option<Option<i64>>,
    ) -> Result<bool> {
        self.update_conversation_full(id, title, profile_id, None)
    }

    pub fn update_conversation_full(
        &self,
        id: i64,
        title: Option<&str>,
        profile_id: Option<Option<i64>>,
        agent_key: Option<&str>,
    ) -> Result<bool> {
        let now = Self::now_ts();
        self.with_writer(|conn| {
            let cur: Option<(String, Option<i64>, String)> = conn
                .query_row(
                    "SELECT title, profile_id, agent_key FROM conversations WHERE id = ?1",
                    [id],
                    |r| Ok((r.get(0)?, r.get(1)?, r.get(2)?)),
                )
                .optional()?;
            let Some((cur_t, cur_p, cur_a)) = cur else {
                return Ok(false);
            };
            let next_ak = agent_key
                .map(str::trim)
                .filter(|s| !s.is_empty())
                .map(str::to_string)
                .unwrap_or(cur_a);
            conn.execute(
                "UPDATE conversations SET title = ?2, profile_id = ?3, agent_key = ?4, updated_at = ?5 WHERE id = ?1",
                params![
                    id,
                    title.map(|s| s.trim().to_string()).unwrap_or(cur_t),
                    profile_id.unwrap_or(cur_p),
                    next_ak,
                    now
                ],
            )?;
            Ok(true)
        })
    }

    pub fn delete_conversation(&self, id: i64) -> Result<bool> {
        self.with_writer(|conn| {
            let n = conn.execute("DELETE FROM conversations WHERE id = ?1", [id])?;
            Ok(n > 0)
        })
    }

    fn row_to_conversation_message(r: &rusqlite::Row<'_>) -> rusqlite::Result<ConversationMessage> {
        let tc_raw: String = r.get(4)?;
        let tool_calls: Vec<serde_json::Value> =
            serde_json::from_str(&tc_raw).unwrap_or_default();
        Ok(ConversationMessage {
            id: r.get(0)?,
            conversation_id: r.get(1)?,
            role: r.get(2)?,
            content: r.get(3)?,
            tool_calls,
            created_at: r.get(5)?,
        })
    }

    pub fn list_conversation_messages(&self, conv_id: i64) -> Result<Vec<ConversationMessage>> {
        self.with_reader(|conn| {
            let mut stmt = conn.prepare_cached(
                "SELECT id, conversation_id, role, content, tool_calls_json, created_at
                 FROM conversation_messages WHERE conversation_id = ?1 ORDER BY id ASC",
            )?;
            let rows = stmt.query_map([conv_id], Self::row_to_conversation_message)?;
            rows.collect::<std::result::Result<Vec<_>, _>>()
                .map_err(Into::into)
        })
    }

    pub fn append_conversation_message(
        &self,
        conv_id: i64,
        role: &str,
        content: &str,
    ) -> Result<ConversationMessage> {
        self.append_conversation_message_with_tools(conv_id, role, content, &[])
    }

    pub fn append_conversation_message_with_tools(
        &self,
        conv_id: i64,
        role: &str,
        content: &str,
        tool_calls: &[serde_json::Value],
    ) -> Result<ConversationMessage> {
        let now = Self::now_ts();
        let clean_role = match role.trim() {
            "assistant" => "assistant",
            "system" => "system",
            _ => "user",
        };
        let tc_json = serde_json::to_string(tool_calls).unwrap_or_else(|_| "[]".into());
        self.with_writer(|conn| {
            let tx = conn.transaction()?;
            tx.execute(
                "INSERT INTO conversation_messages(conversation_id, role, content, tool_calls_json, created_at)
                 VALUES (?1, ?2, ?3, ?4, ?5)",
                params![conv_id, clean_role, content, tc_json, now],
            )?;
            let id = tx.last_insert_rowid();
            tx.execute(
                "UPDATE conversations SET updated_at = ?2, archived = 0, archived_at = NULL WHERE id = ?1",
                params![conv_id, now],
            )?;
            tx.execute(
                "UPDATE tasks
                 SET updated_at = MAX(updated_at, ?2),
                     last_active_at = MAX(last_active_at, ?2),
                     archived = 0,
                     archived_at = NULL
                 WHERE id = (SELECT task_id FROM conversations WHERE id = ?1 AND task_id IS NOT NULL)",
                params![conv_id, now],
            )?;
            tx.commit()?;
            Ok(ConversationMessage {
                id,
                conversation_id: conv_id,
                role: clean_role.into(),
                content: content.into(),
                tool_calls: tool_calls.to_vec(),
                created_at: now,
            })
        })
    }

    pub fn append_conversation_message_tool_traces(
        &self,
        msg_id: i64,
        extra: &[serde_json::Value],
    ) -> Result<bool> {
        if extra.is_empty() {
            return Ok(false);
        }
        self.with_writer(|conn| {
            let cur_raw: Option<String> = conn
                .query_row(
                    "SELECT tool_calls_json FROM conversation_messages WHERE id = ?1",
                    [msg_id],
                    |r| r.get(0),
                )
                .optional()?;
            let Some(raw) = cur_raw else {
                return Ok(false);
            };
            let mut list: Vec<serde_json::Value> =
                serde_json::from_str(&raw).unwrap_or_default();
            list.extend(extra.iter().cloned());
            let next_json = serde_json::to_string(&list).unwrap_or_else(|_| "[]".into());
            Ok(conn.execute(
                "UPDATE conversation_messages SET tool_calls_json = ?2 WHERE id = ?1",
                params![msg_id, next_json],
            )? > 0)
        })
    }

    /// Roll back a conversation relative to `message_id`.
    /// - `inclusive == true`: delete `message_id` and all later messages (`id >= message_id`).
    /// - `inclusive == false`: keep `message_id` and delete all strictly later messages (`id > message_id`).
    ///
    /// Returns `Ok(None)` if `message_id` does not exist in `conv_id`;
    /// otherwise `Ok(Some((deleted_count, target_message, remaining_messages)))`.
    pub fn rollback_conversation_messages(
        &self,
        conv_id: i64,
        message_id: i64,
        inclusive: bool,
    ) -> Result<Option<(usize, ConversationMessage, Vec<ConversationMessage>)>> {
        let now = Self::now_ts();
        self.with_writer(|conn| {
            let tx = conn.transaction()?;
            let target = tx
                .query_row(
                    "SELECT id, conversation_id, role, content, tool_calls_json, created_at
                     FROM conversation_messages
                     WHERE id = ?1 AND conversation_id = ?2",
                    params![message_id, conv_id],
                    Self::row_to_conversation_message,
                )
                .optional()?;
            let Some(target_msg) = target else {
                return Ok(None);
            };
            let sql = if inclusive {
                "DELETE FROM conversation_messages WHERE conversation_id = ?1 AND id >= ?2"
            } else {
                "DELETE FROM conversation_messages WHERE conversation_id = ?1 AND id > ?2"
            };
            let deleted_count = tx.execute(sql, params![conv_id, message_id])?;
            tx.execute(
                "UPDATE conversations SET updated_at = ?2 WHERE id = ?1",
                params![conv_id, now],
            )?;
            let mut stmt = tx.prepare_cached(
                "SELECT id, conversation_id, role, content, tool_calls_json, created_at
                 FROM conversation_messages WHERE conversation_id = ?1 ORDER BY id ASC",
            )?;
            let remaining = stmt
                .query_map([conv_id], Self::row_to_conversation_message)?
                .collect::<std::result::Result<Vec<_>, _>>()?;
            drop(stmt);
            tx.commit()?;
            Ok(Some((deleted_count, target_msg, remaining)))
        })
    }

    pub fn list_agent_configs(&self) -> Result<Vec<AgentConfigRow>> {
        self.with_reader(|conn| {
            let mut stmt = conn.prepare_cached(
                "SELECT agent_key, system_prompt, wrapup_prompt, updated_at
                 FROM agent_configs ORDER BY agent_key ASC",
            )?;
            let rows = stmt.query_map([], |r| {
                Ok(AgentConfigRow {
                    agent_key: r.get(0)?,
                    system_prompt: r.get(1)?,
                    wrapup_prompt: r.get(2)?,
                    updated_at: r.get(3)?,
                })
            })?;
            rows.collect::<std::result::Result<Vec<_>, _>>()
                .map_err(Into::into)
        })
    }

    pub fn get_agent_config(&self, agent_key: &str) -> Result<Option<AgentConfigRow>> {
        self.with_reader(|conn| {
            conn.query_row(
                "SELECT agent_key, system_prompt, wrapup_prompt, updated_at
                 FROM agent_configs WHERE agent_key = ?1",
                [agent_key.trim()],
                |r| {
                    Ok(AgentConfigRow {
                        agent_key: r.get(0)?,
                        system_prompt: r.get(1)?,
                        wrapup_prompt: r.get(2)?,
                        updated_at: r.get(3)?,
                    })
                },
            )
            .optional()
            .map_err(Into::into)
        })
    }

    pub fn save_agent_prompt(
        &self,
        agent_key: &str,
        system_prompt: &str,
        wrapup_prompt: &str,
        note: &str,
    ) -> Result<AgentConfigRow> {
        let key = agent_key.trim();
        let now = Self::now_ts();
        self.with_writer(|conn| {
            let tx = conn.transaction()?;
            tx.execute(
                "INSERT INTO agent_configs(agent_key, system_prompt, wrapup_prompt, updated_at)
                 VALUES (?1, ?2, ?3, ?4)
                 ON CONFLICT(agent_key) DO UPDATE SET
                    system_prompt = excluded.system_prompt,
                    wrapup_prompt = excluded.wrapup_prompt,
                    updated_at = excluded.updated_at",
                params![key, system_prompt, wrapup_prompt, now],
            )?;
            tx.execute(
                "UPDATE agents SET system_prompt = ?2, wrapup_prompt = ?3, updated_at = ?4 WHERE key = ?1",
                params![key, system_prompt, wrapup_prompt, now],
            )?;
            tx.execute(
                "INSERT INTO agent_prompt_versions(agent_key, system_prompt, wrapup_prompt, note, created_at)
                 VALUES (?1, ?2, ?3, ?4, ?5)",
                params![key, system_prompt, wrapup_prompt, note.trim(), now],
            )?;
            tx.commit()?;
            Ok(AgentConfigRow {
                agent_key: key.into(),
                system_prompt: system_prompt.into(),
                wrapup_prompt: wrapup_prompt.into(),
                updated_at: now,
            })
        })
    }

    pub fn reset_agent_prompt(&self, agent_key: &str) -> Result<bool> {
        let key = agent_key.trim();
        let now = Self::now_ts();
        self.with_writer(|conn| {
            let tx = conn.transaction()?;
            let n = tx.execute(
                "DELETE FROM agent_configs WHERE agent_key = ?1",
                [key],
            )?;
            let m = tx.execute(
                "UPDATE agents SET system_prompt = '', wrapup_prompt = '', updated_at = ?2 WHERE key = ?1 AND (system_prompt != '' OR wrapup_prompt != '')",
                params![key, now],
            )?;
            tx.execute(
                "INSERT INTO agent_prompt_versions(agent_key, system_prompt, wrapup_prompt, note, created_at)
                 VALUES (?1, '', '', 'reset to builtin default', ?2)",
                params![key, now],
            )?;
            tx.commit()?;
            Ok(n > 0 || m > 0)
        })
    }

    pub fn list_prompt_versions(&self, agent_key: &str, limit: usize) -> Result<Vec<PromptVersionRow>> {
        let cap = limit.clamp(1, 50) as i64;
        self.with_reader(|conn| {
            let mut stmt = conn.prepare_cached(
                "SELECT id, agent_key, system_prompt, wrapup_prompt, note, created_at
                 FROM agent_prompt_versions WHERE agent_key = ?1 ORDER BY id DESC LIMIT ?2",
            )?;
            let rows = stmt.query_map(params![agent_key.trim(), cap], |r| {
                Ok(PromptVersionRow {
                    id: r.get(0)?,
                    agent_key: r.get(1)?,
                    system_prompt: r.get(2)?,
                    wrapup_prompt: r.get(3)?,
                    note: r.get(4)?,
                    created_at: r.get(5)?,
                })
            })?;
            rows.collect::<std::result::Result<Vec<_>, _>>()
                .map_err(Into::into)
        })
    }

    pub fn list_custom_tools(&self) -> Result<Vec<CustomTool>> {
        self.with_reader(|conn| {
            let mut stmt = conn.prepare_cached(
                "SELECT key, name, description, command_template, params_schema_json,
                        enabled, timeout_seconds, category, language, script_body, tags_json,
                        use_count, success_count, avg_duration_ms, last_used_at, source, updated_at
                 FROM custom_tools ORDER BY use_count DESC, key ASC",
            )?;
            let rows = stmt.query_map([], scan_custom_tool_row)?;
            rows.collect::<std::result::Result<Vec<_>, _>>()
                .map_err(Into::into)
        })
    }

    pub fn get_custom_tool(&self, key: &str) -> Result<Option<CustomTool>> {
        self.with_reader(|conn| {
            conn.query_row(
                "SELECT key, name, description, command_template, params_schema_json,
                        enabled, timeout_seconds, category, language, script_body, tags_json,
                        use_count, success_count, avg_duration_ms, last_used_at, source, updated_at
                 FROM custom_tools WHERE key = ?1",
                [key.trim()],
                scan_custom_tool_row,
            )
            .optional()
            .map_err(Into::into)
        })
    }

    pub fn save_custom_tool(&self, req: &SaveCustomTool) -> Result<CustomTool> {
        let key_owned = normalize_custom_tool_key(&req.key);
        let key = key_owned.as_str();
        if key.is_empty()
            || !key
                .chars()
                .all(|c| c.is_ascii_alphanumeric() || c == '_' || c == '-')
        {
            return Err(StorageError::Core(safeguard_core::CoreError::InvalidInput(
                "tool key must be alphanumeric/_/-".into(),
            )));
        }
        if req.command_template.trim().is_empty() && req.script_body.trim().is_empty() {
            return Err(StorageError::Core(safeguard_core::CoreError::InvalidInput(
                "command_template or script_body is required".into(),
            )));
        }
        let cmd_tmpl = if req.command_template.trim().is_empty() {
            "{{script}}".to_string()
        } else {
            req.command_template.trim().to_string()
        };
        let cat = if req.category.trim().is_empty() {
            "general"
        } else {
            req.category.trim()
        };
        let lang = match req.language.trim().to_ascii_lowercase().as_str() {
            "python" | "py" => "python",
            "sh" => "sh",
            _ => "bash",
        };
        let src = if req.source.trim().is_empty() {
            "manual"
        } else {
            req.source.trim()
        };
        let tags_json = serde_json::to_string(&req.tags).unwrap_or_else(|_| "[]".into());
        let now = Self::now_ts();
        self.with_writer(|conn| {
            conn.execute(
                "INSERT INTO custom_tools(
                    key, name, description, command_template, params_schema_json, enabled, timeout_seconds,
                    category, language, script_body, tags_json, source, updated_at
                 )
                 VALUES (?1, ?2, ?3, ?4, ?5, ?6, ?7, ?8, ?9, ?10, ?11, ?12, ?13)
                 ON CONFLICT(key) DO UPDATE SET
                    name = excluded.name,
                    description = excluded.description,
                    command_template = excluded.command_template,
                    params_schema_json = excluded.params_schema_json,
                    enabled = excluded.enabled,
                    timeout_seconds = excluded.timeout_seconds,
                    category = excluded.category,
                    language = excluded.language,
                    script_body = excluded.script_body,
                    tags_json = excluded.tags_json,
                    source = CASE WHEN custom_tools.source = 'manual' THEN excluded.source ELSE custom_tools.source END,
                    updated_at = excluded.updated_at",
                params![
                    key,
                    if req.name.trim().is_empty() { key } else { req.name.trim() },
                    req.description.trim(),
                    cmd_tmpl,
                    req.params_schema_json,
                    if req.enabled { 1 } else { 0 },
                    req.timeout_seconds.clamp(1, 300),
                    cat,
                    lang,
                    req.script_body,
                    tags_json,
                    src,
                    now
                ],
            )?;
            conn.query_row(
                "SELECT key, name, description, command_template, params_schema_json,
                        enabled, timeout_seconds, category, language, script_body, tags_json,
                        use_count, success_count, avg_duration_ms, last_used_at, source, updated_at
                 FROM custom_tools WHERE key = ?1",
                [key],
                scan_custom_tool_row,
            )
            .map_err(Into::into)
        })
    }

    pub fn record_script_run(&self, key: &str, success: bool, duration_ms: i64) -> Result<()> {
        let now = Self::now_ts();
        let dur = duration_ms.max(0);
        let inc_ok = if success { 1i64 } else { 0i64 };
        self.with_writer(|conn| {
            conn.execute(
                "UPDATE custom_tools SET
                    use_count = use_count + 1,
                    success_count = success_count + ?2,
                    avg_duration_ms = CASE WHEN use_count = 0 THEN ?3 ELSE (avg_duration_ms * use_count + ?3) / (use_count + 1) END,
                    last_used_at = ?4
                 WHERE key = ?1",
                params![key.trim(), inc_ok, dur, now],
            )?;
            Ok(())
        })
    }

    pub fn migrate_prefixed_custom_tools(&self) -> Result<usize> {
        self.with_writer(|conn| {
            let tx = conn.transaction()?;
            let mut stmt = tx.prepare(
                "SELECT key, use_count, success_count
                 FROM custom_tools
                 WHERE key LIKE 'custom\\_\\_%' ESCAPE '\\'
                 ORDER BY key ASC",
            )?;
            let rows: Vec<(String, i64, i64)> = stmt
                .query_map([], |r| Ok((r.get(0)?, r.get(1)?, r.get(2)?)))?
                .collect::<std::result::Result<Vec<_>, _>>()?;
            drop(stmt);

            let mut migrated = 0usize;
            for (old_key, u_cnt, s_cnt) in rows {
                let clean = normalize_custom_tool_key(&old_key);
                if clean.is_empty()
                    || clean == old_key
                    || !clean
                        .chars()
                        .all(|c| c.is_ascii_alphanumeric() || c == '_' || c == '-')
                {
                    continue;
                }
                let exists: bool = tx
                    .query_row(
                        "SELECT 1 FROM custom_tools WHERE key = ?1",
                        [&clean],
                        |_| Ok(true),
                    )
                    .optional()?
                    .unwrap_or(false);
                if exists {
                    tx.execute(
                        "UPDATE custom_tools
                         SET use_count = use_count + ?1,
                             success_count = success_count + ?2
                         WHERE key = ?3",
                        params![u_cnt, s_cnt, clean],
                    )?;
                    tx.execute("DELETE FROM custom_tools WHERE key = ?1", [&old_key])?;
                } else {
                    tx.execute(
                        "UPDATE custom_tools SET key = ?1 WHERE key = ?2",
                        params![clean, old_key],
                    )?;
                }
                migrated += 1;
            }
            tx.commit()?;
            Ok(migrated)
        })
    }

    pub fn seed_builtin_scripts(&self) -> Result<()> {
        if self.get_setting("reusable_scripts_seeded_v1")?.as_deref() == Some("done") {
            return Ok(());
        }
        let builtins = [
            SaveCustomTool {
                key: "http_fingerprint".into(),
                name: "HTTP 服务与组件指纹探测".into(),
                description: "快速抓取目标响应码、标题、Server、跳转链与关键安全头。".into(),
                command_template: "{{script}}".into(),
                params_schema_json: r#"{"type":"object","required":["url"],"properties":{"url":{"type":"string","description":"目标 URL，如 https://example.com"}}}"#.into(),
                enabled: true,
                timeout_seconds: 25,
                category: "web_app".into(),
                language: "bash".into(),
                script_body: "curl -skIL --max-time 10 \"$SG_ARG_URL\" | head -n 40".into(),
                tags: vec!["http".into(), "fingerprint".into(), "fast".into()],
                source: "builtin".into(),
            },
            SaveCustomTool {
                key: "api_spec_probe".into(),
                name: "API 文档与端点暴露快速探测".into(),
                description: "批量探测常见 OpenAPI/Swagger/GraphQL/Actuator 端点是否暴露。".into(),
                command_template: "{{script}}".into(),
                params_schema_json: r#"{"type":"object","required":["base_url"],"properties":{"base_url":{"type":"string","description":"基础 URL，如 https://api.example.com"}}}"#.into(),
                enabled: true,
                timeout_seconds: 40,
                category: "api_service".into(),
                language: "bash".into(),
                script_body: "base=\"${SG_ARG_BASE_URL%/}\"\nfor p in /swagger-ui.html /swagger/v1/swagger.json /v2/api-docs /v3/api-docs /openapi.json /graphql /actuator /actuator/env /actuator/health; do\n  code=$(curl -sk -o /dev/null -w '%{http_code}' --max-time 6 \"$base$p\")\n  echo \"$code $base$p\"\ndone".into(),
                tags: vec!["api".into(), "swagger".into(), "actuator".into()],
                source: "builtin".into(),
            },
            SaveCustomTool {
                key: "tls_cert_inspect".into(),
                name: "TLS 证书 SAN 与有效期检查".into(),
                description: "提取目标 HTTPS 端口证书主体、SAN 扩展域名与过期时间以扩展攻击面。".into(),
                command_template: "{{script}}".into(),
                params_schema_json: r#"{"type":"object","required":["host"],"properties":{"host":{"type":"string"},"port":{"type":"integer"}}}"#.into(),
                enabled: true,
                timeout_seconds: 20,
                category: "network_infra".into(),
                language: "bash".into(),
                script_body: "port=\"${SG_ARG_PORT:-443}\"\necho | openssl s_client -servername \"$SG_ARG_HOST\" -connect \"$SG_ARG_HOST:$port\" 2>/dev/null | openssl x509 -noout -subject -issuer -dates -ext subjectAltName 2>/dev/null || echo 'no tls cert'".into(),
                tags: vec!["tls".into(), "san".into(), "recon".into()],
                source: "builtin".into(),
            },
            SaveCustomTool {
                key: "port_banner_batch".into(),
                name: "常用高危端口连通与 Banner 检查".into(),
                description: "针对目标主机探测常见数据库、管理面与中间件端口连通情况。".into(),
                command_template: "{{script}}".into(),
                params_schema_json: r#"{"type":"object","required":["host"],"properties":{"host":{"type":"string"}}}"#.into(),
                enabled: true,
                timeout_seconds: 30,
                category: "database_cache".into(),
                language: "bash".into(),
                script_body: "for p in 22 80 443 2375 3306 5432 6379 8080 9200 27017; do\n  timeout 2 bash -c \"</dev/tcp/$SG_ARG_HOST/$p\" 2>/dev/null && echo \"OPEN $SG_ARG_HOST:$p\"\ndone || true".into(),
                tags: vec!["port".into(), "banner".into(), "infra".into()],
                source: "builtin".into(),
            },
        ];
        for s in &builtins {
            if self.get_custom_tool(&s.key)?.is_none() {
                let _ = self.save_custom_tool(s);
            }
        }
        self.set_setting("reusable_scripts_seeded_v1", "done")?;
        Ok(())
    }

    pub fn seed_builtin_agents(&self) -> Result<()> {
        let now = Self::now_ts();
        let legacy: std::collections::HashMap<String, AgentConfigRow> = self
            .list_agent_configs()?
            .into_iter()
            .map(|c| (c.agent_key.clone(), c))
            .collect();

        struct BuiltinAgentSeed<'a> {
            key: &'a str,
            name: &'a str,
            role: &'a str,
            description: &'a str,
            avatar: &'a str,
            color: &'a str,
            groups: &'a [&'a str],
            tools: &'a [&'a str],
            scripts: &'a [&'a str],
            skills: &'a [&'a str],
            max_turns: i32,
            timeout_s: i32,
        }

        let builtins = [
            BuiltinAgentSeed {
                key: "dispatcher",
                name: "总调度官 (Dispatcher)",
                role: "dispatcher",
                description: "全局指挥与人机对话主控：理解你的意图，查看资产分类进度、派发专业 Agent 执行任务、沉淀脚本并生成人话简报。",
                avatar: "compass",
                color: "cyan",
                groups: &["assets", "dispatch", "scripts", "skills", "report", "evolution", "web", "traffic"],
                tools: &[],
                scripts: &["*"],
                skills: &["*"],
                max_turns: 48,
                timeout_s: 900,
            },
            BuiltinAgentSeed {
                key: "planner",
                name: "探索规划师 (Planner)",
                role: "planner",
                description: "阅读探索图态势、范围与约束，维护多步利用链 Todo，并向执行 Agent 派发非重复高价值意图。",
                avatar: "network",
                color: "indigo",
                groups: &["explore_plan", "assets", "scripts", "skills"],
                tools: &[],
                scripts: &[],
                skills: &["*"],
                max_turns: 12,
                timeout_s: 180,
            },
            BuiltinAgentSeed {
                key: "worker",
                name: "全能执行手 (Worker)",
                role: "worker",
                description: "领取任务意图并使用 Shell、Web 探测、复用脚本库与 MCP 工具执行验证，自动沉淀可复用脚本并将资产/事实/漏洞写回。",
                avatar: "terminal",
                color: "emerald",
                groups: &["explore_work", "shell", "web", "traffic", "scripts", "skills"],
                tools: &[],
                scripts: &["*"],
                skills: &["*"],
                max_turns: 24,
                timeout_s: 300,
            },
            BuiltinAgentSeed {
                key: "retester",
                name: "漏洞复测专家 (Retester)",
                role: "retester",
                description: "基于历史漏洞证据、血缘链与钉选流量进行独立复测验证，并给出 reproducible / fixed / inconclusive 结论。",
                avatar: "shield",
                color: "amber",
                groups: &["retest", "web", "shell", "traffic", "scripts", "skills"],
                tools: &[],
                scripts: &["*"],
                skills: &["*"],
                max_turns: 24,
                timeout_s: 360,
            },
            BuiltinAgentSeed {
                key: "reporter",
                name: "人话简报官 (Reporter)",
                role: "reporter",
                description: "将技术发现与资产结果翻译为大白话行动简报：只说清楚「是什么、能做什么、怎么用」与下一步建议。",
                avatar: "file-text",
                color: "rose",
                groups: &["report", "assets", "traffic", "evolution"],
                tools: &[],
                scripts: &[],
                skills: &[],
                max_turns: 10,
                timeout_s: 120,
            },
        ];

        self.with_writer(|conn| {
            let tx = conn.transaction()?;
            for b in &builtins {
                let ov = legacy.get(b.key);
                let sys_p = ov.map(|c| c.system_prompt.as_str()).unwrap_or("");
                let wrap_p = ov.map(|c| c.wrapup_prompt.as_str()).unwrap_or("");
                let tg_json = serde_json::to_string(b.groups).unwrap_or_else(|_| "[]".into());
                let t_json = serde_json::to_string(b.tools).unwrap_or_else(|_| "[]".into());
                let sc_json = serde_json::to_string(b.scripts).unwrap_or_else(|_| "[]".into());
                let sk_json = serde_json::to_string(b.skills).unwrap_or_else(|_| "[]".into());
                let mcp_json = "[\"*\"]";
                tx.execute(
                    "INSERT OR IGNORE INTO agents(
                        key, name, role, description, avatar, color, is_builtin, enabled,
                        system_prompt, wrapup_prompt, tool_groups_json, tools_json, scripts_json,
                        skills_json, mcp_servers_json, llm_profile_id, max_turns, timeout_seconds,
                        config_json, created_at, updated_at
                     ) VALUES (?1, ?2, ?3, ?4, ?5, ?6, 1, 1, ?7, ?8, ?9, ?10, ?11, ?12, ?13, NULL, ?14, ?15, '{}', ?16, ?16)",
                    params![
                        b.key, b.name, b.role, b.description, b.avatar, b.color, sys_p, wrap_p,
                        tg_json, t_json, sc_json, sk_json, mcp_json,
                        b.max_turns, b.timeout_s, now
                    ],
                )?;
            }
            tx.execute(
                "UPDATE agents SET max_turns = 48, timeout_seconds = 900, updated_at = ?1
                 WHERE key = 'dispatcher' AND is_builtin = 1
                   AND ((max_turns = 16 AND timeout_seconds = 180) OR (max_turns = 32 AND timeout_seconds = 420))",
                params![now],
            )?;
            tx.execute(
                "UPDATE agents SET max_turns = 24, timeout_seconds = 360, updated_at = ?1
                 WHERE key = 'retester' AND is_builtin = 1 AND max_turns = 16 AND timeout_seconds = 240",
                params![now],
            )?;
            tx.commit()?;
            Ok(())
        })
    }

    pub fn list_agents(&self) -> Result<Vec<AgentRecord>> {
        self.with_reader(|conn| {
            let mut stmt = conn.prepare_cached(
                "SELECT key, name, role, description, avatar, color, is_builtin, enabled,
                        system_prompt, wrapup_prompt, tool_groups_json, tools_json, scripts_json,
                        skills_json, mcp_servers_json, llm_profile_id, max_turns, timeout_seconds,
                        config_json, created_at, updated_at
                 FROM agents ORDER BY is_builtin DESC, created_at ASC, key ASC",
            )?;
            let rows = stmt.query_map([], scan_agent_row)?;
            rows.collect::<std::result::Result<Vec<_>, _>>()
                .map_err(Into::into)
        })
    }

    pub fn get_agent(&self, key: &str) -> Result<Option<AgentRecord>> {
        self.with_reader(|conn| {
            conn.query_row(
                "SELECT key, name, role, description, avatar, color, is_builtin, enabled,
                        system_prompt, wrapup_prompt, tool_groups_json, tools_json, scripts_json,
                        skills_json, mcp_servers_json, llm_profile_id, max_turns, timeout_seconds,
                        config_json, created_at, updated_at
                 FROM agents WHERE key = ?1",
                [key.trim()],
                scan_agent_row,
            )
            .optional()
            .map_err(Into::into)
        })
    }

    pub fn save_agent(&self, req: &SaveAgentInput) -> Result<AgentRecord> {
        let key = req.key.trim().to_ascii_lowercase();
        if key.is_empty()
            || key.len() > 48
            || !key
                .chars()
                .all(|c| c.is_ascii_lowercase() || c.is_ascii_digit() || c == '_' || c == '-')
        {
            return Err(StorageError::Core(safeguard_core::CoreError::InvalidInput(
                "agent key 需为 1..=48 位小写字母、数字、_ 或 -".into(),
            )));
        }
        let name = if req.name.trim().is_empty() {
            key.clone()
        } else {
            req.name.trim().to_string()
        };
        let role = if req.role.trim().is_empty() {
            "specialist"
        } else {
            req.role.trim()
        };
        let avatar = if req.avatar.trim().is_empty() {
            "bot"
        } else {
            req.avatar.trim()
        };
        let color = if req.color.trim().is_empty() {
            "cyan"
        } else {
            req.color.trim()
        };
        let tg_json = serde_json::to_string(&req.tool_groups).unwrap_or_else(|_| "[]".into());
        let t_json = serde_json::to_string(&req.tools).unwrap_or_else(|_| "[]".into());
        let sc_json = serde_json::to_string(&req.scripts).unwrap_or_else(|_| "[]".into());
        let sk_json = serde_json::to_string(&req.skills).unwrap_or_else(|_| "[]".into());
        let mcp_json = serde_json::to_string(&req.mcp_servers).unwrap_or_else(|_| "[]".into());
        let cfg_json = req
            .config
            .as_ref()
            .map(|v| serde_json::to_string(v).unwrap_or_else(|_| "{}".into()))
            .unwrap_or_else(|| "{}".into());
        let now = Self::now_ts();

        self.with_writer(|conn| {
            let existing_prompt: Option<String> = conn
                .query_row(
                    "SELECT system_prompt FROM agents WHERE key = ?1",
                    [&key],
                    |r| r.get(0),
                )
                .optional()?;

            let tx = conn.transaction()?;
            tx.execute(
                "INSERT INTO agents(
                    key, name, role, description, avatar, color, is_builtin, enabled,
                    system_prompt, wrapup_prompt, tool_groups_json, tools_json, scripts_json,
                    skills_json, mcp_servers_json, llm_profile_id, max_turns, timeout_seconds,
                    config_json, created_at, updated_at
                 ) VALUES (?1, ?2, ?3, ?4, ?5, ?6, 0, ?7, ?8, ?9, ?10, ?11, ?12, ?13, ?14, ?15, ?16, ?17, ?18, ?19, ?19)
                 ON CONFLICT(key) DO UPDATE SET
                    name = excluded.name,
                    role = excluded.role,
                    description = excluded.description,
                    avatar = excluded.avatar,
                    color = excluded.color,
                    enabled = excluded.enabled,
                    system_prompt = excluded.system_prompt,
                    wrapup_prompt = excluded.wrapup_prompt,
                    tool_groups_json = excluded.tool_groups_json,
                    tools_json = excluded.tools_json,
                    scripts_json = excluded.scripts_json,
                    skills_json = excluded.skills_json,
                    mcp_servers_json = excluded.mcp_servers_json,
                    llm_profile_id = excluded.llm_profile_id,
                    max_turns = excluded.max_turns,
                    timeout_seconds = excluded.timeout_seconds,
                    config_json = excluded.config_json,
                    updated_at = excluded.updated_at",
                params![
                    key,
                    name,
                    role,
                    req.description.trim(),
                    avatar,
                    color,
                    if req.enabled { 1 } else { 0 },
                    req.system_prompt,
                    req.wrapup_prompt,
                    tg_json,
                    t_json,
                    sc_json,
                    sk_json,
                    mcp_json,
                    req.llm_profile_id,
                    req.max_turns.clamp(1, 64),
                    req.timeout_seconds.clamp(15, 3600),
                    cfg_json,
                    now
                ],
            )?;
            tx.execute(
                "INSERT INTO agent_configs(agent_key, system_prompt, wrapup_prompt, updated_at)
                 VALUES (?1, ?2, ?3, ?4)
                 ON CONFLICT(agent_key) DO UPDATE SET
                   system_prompt = excluded.system_prompt,
                   wrapup_prompt = excluded.wrapup_prompt,
                   updated_at = excluded.updated_at",
                params![key, req.system_prompt, req.wrapup_prompt, now],
            )?;
            let prompt_changed = existing_prompt.as_deref() != Some(req.system_prompt.as_str())
                && (!req.system_prompt.trim().is_empty() || !req.note.trim().is_empty());
            if prompt_changed || !req.note.trim().is_empty() {
                tx.execute(
                    "INSERT INTO agent_prompt_versions(agent_key, system_prompt, wrapup_prompt, note, created_at)
                     VALUES (?1, ?2, ?3, ?4, ?5)",
                    params![key, req.system_prompt, req.wrapup_prompt, req.note.trim(), now],
                )?;
            }
            let rec = tx.query_row(
                "SELECT key, name, role, description, avatar, color, is_builtin, enabled,
                        system_prompt, wrapup_prompt, tool_groups_json, tools_json, scripts_json,
                        skills_json, mcp_servers_json, llm_profile_id, max_turns, timeout_seconds,
                        config_json, created_at, updated_at
                 FROM agents WHERE key = ?1",
                [&key],
                scan_agent_row,
            )?;
            tx.commit()?;
            Ok(rec)
        })
    }

    pub fn delete_agent(&self, key: &str) -> Result<bool> {
        let k = key.trim();
        let existing = self.get_agent(k)?;
        let Some(agent) = existing else {
            return Ok(false);
        };
        if agent.is_builtin {
            return Err(StorageError::Core(safeguard_core::CoreError::InvalidInput(
                format!("内置 Agent `{k}` 不允许删除，可禁用或调整能力组合"),
            )));
        }
        self.with_writer(|conn| {
            let n = conn.execute("DELETE FROM agents WHERE key = ?1 AND is_builtin = 0", [k])?;
            Ok(n > 0)
        })
    }

    pub fn delete_custom_tool(&self, key: &str) -> Result<bool> {
        self.with_writer(|conn| {
            let n = conn.execute("DELETE FROM custom_tools WHERE key = ?1", [key.trim()])?;
            Ok(n > 0)
        })
    }

    pub fn record_missing_skill(&self, name: &str) -> Result<()> {
        let trimmed = name.trim();
        if trimmed.is_empty() {
            return Ok(());
        }
        let now = Self::now_ts();
        self.with_writer(|conn| {
            conn.execute(
                "INSERT INTO skill_missing_counts(name, hit_count, last_seen) VALUES (?1, 1, ?2)
                 ON CONFLICT(name) DO UPDATE SET hit_count = skill_missing_counts.hit_count + 1, last_seen = excluded.last_seen",
                params![trimmed, now],
            )?;
            Ok(())
        })
    }

    pub fn list_missing_skills(&self) -> Result<Vec<MissingSkillRow>> {
        self.with_reader(|conn| {
            let mut stmt = conn.prepare_cached(
                "SELECT name, hit_count, last_seen FROM skill_missing_counts
                 ORDER BY hit_count DESC, last_seen DESC LIMIT 100",
            )?;
            let rows = stmt.query_map([], |r| {
                Ok(MissingSkillRow {
                    name: r.get(0)?,
                    hit_count: r.get(1)?,
                    last_seen: r.get(2)?,
                })
            })?;
            rows.collect::<std::result::Result<Vec<_>, _>>()
                .map_err(Into::into)
        })
    }
}

fn scan_conv_row(r: &rusqlite::Row<'_>) -> rusqlite::Result<Conversation> {
    let ak: String = r.get(4)?;
    let fids_raw: String = r.get::<_, String>(9).unwrap_or_else(|_| "[]".into());
    let context_finding_ids: Vec<i64> = serde_json::from_str(&fids_raw).unwrap_or_default();
    Ok(Conversation {
        id: r.get(0)?,
        title: r.get(1)?,
        profile_id: r.get(2)?,
        task_id: r.get(3)?,
        source_report_id: r.get(10).ok().flatten(),
        agent_key: if ak.trim().is_empty() {
            "dispatcher".to_string()
        } else {
            ak
        },
        context_finding_ids,
        archived: r.get::<_, i64>(5)? != 0,
        archived_at: r.get(6)?,
        created_at: r.get(7)?,
        updated_at: r.get(8)?,
    })
}

pub fn normalize_custom_tool_key(raw: &str) -> String {
    let mut s = raw.trim();
    while s.len() > 8 && s[..8].eq_ignore_ascii_case("custom__") {
        s = s[8..].trim_start();
    }
    s.trim().to_string()
}

fn scan_custom_tool_row(r: &rusqlite::Row<'_>) -> rusqlite::Result<CustomTool> {
    let tags_raw: String = r.get(10)?;
    let tags: Vec<String> = serde_json::from_str(&tags_raw).unwrap_or_default();
    Ok(CustomTool {
        key: r.get(0)?,
        name: r.get(1)?,
        description: r.get(2)?,
        command_template: r.get(3)?,
        params_schema_json: r.get(4)?,
        enabled: r.get::<_, i64>(5)? != 0,
        timeout_seconds: r.get(6)?,
        category: r.get(7)?,
        language: r.get(8)?,
        script_body: r.get(9)?,
        tags,
        use_count: r.get(11)?,
        success_count: r.get(12)?,
        avg_duration_ms: r.get(13)?,
        last_used_at: r.get(14)?,
        source: r.get(15)?,
        updated_at: r.get(16)?,
    })
}

fn scan_agent_row(r: &rusqlite::Row<'_>) -> rusqlite::Result<AgentRecord> {
    let parse_vec = |idx: usize| -> rusqlite::Result<Vec<String>> {
        let s: String = r.get(idx)?;
        Ok(serde_json::from_str(&s).unwrap_or_default())
    };
    let cfg_raw: String = r.get(18)?;
    let config = serde_json::from_str(&cfg_raw).unwrap_or_else(|_| serde_json::json!({}));
    Ok(AgentRecord {
        key: r.get(0)?,
        name: r.get(1)?,
        role: r.get(2)?,
        description: r.get(3)?,
        avatar: r.get(4)?,
        color: r.get(5)?,
        is_builtin: r.get::<_, i64>(6)? != 0,
        enabled: r.get::<_, i64>(7)? != 0,
        system_prompt: r.get(8)?,
        wrapup_prompt: r.get(9)?,
        tool_groups: parse_vec(10)?,
        tools: parse_vec(11)?,
        scripts: parse_vec(12)?,
        skills: parse_vec(13)?,
        mcp_servers: parse_vec(14)?,
        llm_profile_id: r.get(15)?,
        max_turns: r.get(16)?,
        timeout_seconds: r.get(17)?,
        config,
        created_at: r.get(19)?,
        updated_at: r.get(20)?,
    })
}
