use rusqlite::{OptionalExtension, params};
use serde::{Deserialize, Serialize};

use crate::db::Storage;
use crate::error::{Result, StorageError};

#[derive(Debug, Clone, Serialize)]
pub struct Conversation {
    pub id: i64,
    pub title: String,
    pub profile_id: Option<i64>,
    pub task_id: Option<i64>,
    pub created_at: i64,
    pub updated_at: i64,
}

#[derive(Debug, Clone, Serialize)]
pub struct ConversationMessage {
    pub id: i64,
    pub conversation_id: i64,
    pub role: String,
    pub content: String,
    pub created_at: i64,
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
    pub updated_at: i64,
}

#[derive(Debug, Clone, Deserialize)]
pub struct SaveCustomTool {
    pub key: String,
    pub name: String,
    #[serde(default)]
    pub description: String,
    pub command_template: String,
    #[serde(default = "default_schema")]
    pub params_schema_json: String,
    #[serde(default = "default_true")]
    pub enabled: bool,
    #[serde(default = "default_timeout")]
    pub timeout_seconds: i32,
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
        self.with_reader(|conn| {
            let mut stmt = conn.prepare_cached(
                "SELECT id, title, profile_id, task_id, created_at, updated_at
                 FROM conversations ORDER BY updated_at DESC, id DESC",
            )?;
            let rows = stmt.query_map([], scan_conv_row)?;
            rows.collect::<std::result::Result<Vec<_>, _>>()
                .map_err(Into::into)
        })
    }

    pub fn create_conversation(
        &self,
        title: &str,
        profile_id: Option<i64>,
        task_id: Option<i64>,
    ) -> Result<Conversation> {
        let now = Self::now_ts();
        let t = if title.trim().is_empty() {
            "新对话"
        } else {
            title.trim()
        };
        self.with_writer(|conn| {
            conn.execute(
                "INSERT INTO conversations(title, profile_id, task_id, created_at, updated_at)
                 VALUES (?1, ?2, ?3, ?4, ?4)",
                params![t, profile_id, task_id, now],
            )?;
            let id = conn.last_insert_rowid();
            conn.query_row(
                "SELECT id, title, profile_id, task_id, created_at, updated_at FROM conversations WHERE id = ?1",
                [id],
                scan_conv_row,
            )
            .map_err(Into::into)
        })
    }

    pub fn get_conversation(&self, id: i64) -> Result<Option<Conversation>> {
        self.with_reader(|conn| {
            conn.query_row(
                "SELECT id, title, profile_id, task_id, created_at, updated_at FROM conversations WHERE id = ?1",
                [id],
                scan_conv_row,
            )
            .optional()
            .map_err(Into::into)
        })
    }

    pub fn update_conversation(
        &self,
        id: i64,
        title: Option<&str>,
        profile_id: Option<Option<i64>>,
    ) -> Result<bool> {
        let now = Self::now_ts();
        self.with_writer(|conn| {
            let cur: Option<(String, Option<i64>)> = conn
                .query_row(
                    "SELECT title, profile_id FROM conversations WHERE id = ?1",
                    [id],
                    |r| Ok((r.get(0)?, r.get(1)?)),
                )
                .optional()?;
            let Some((cur_t, cur_p)) = cur else {
                return Ok(false);
            };
            conn.execute(
                "UPDATE conversations SET title = ?2, profile_id = ?3, updated_at = ?4 WHERE id = ?1",
                params![
                    id,
                    title.map(|s| s.trim().to_string()).unwrap_or(cur_t),
                    profile_id.unwrap_or(cur_p),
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

    pub fn list_conversation_messages(&self, conv_id: i64) -> Result<Vec<ConversationMessage>> {
        self.with_reader(|conn| {
            let mut stmt = conn.prepare_cached(
                "SELECT id, conversation_id, role, content, created_at
                 FROM conversation_messages WHERE conversation_id = ?1 ORDER BY id ASC",
            )?;
            let rows = stmt.query_map([conv_id], |r| {
                Ok(ConversationMessage {
                    id: r.get(0)?,
                    conversation_id: r.get(1)?,
                    role: r.get(2)?,
                    content: r.get(3)?,
                    created_at: r.get(4)?,
                })
            })?;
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
        let now = Self::now_ts();
        let clean_role = match role.trim() {
            "assistant" => "assistant",
            "system" => "system",
            _ => "user",
        };
        self.with_writer(|conn| {
            conn.execute(
                "INSERT INTO conversation_messages(conversation_id, role, content, created_at)
                 VALUES (?1, ?2, ?3, ?4)",
                params![conv_id, clean_role, content, now],
            )?;
            let id = conn.last_insert_rowid();
            conn.execute(
                "UPDATE conversations SET updated_at = ?2 WHERE id = ?1",
                params![conv_id, now],
            )?;
            Ok(ConversationMessage {
                id,
                conversation_id: conv_id,
                role: clean_role.into(),
                content: content.into(),
                created_at: now,
            })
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
            tx.execute(
                "INSERT INTO agent_prompt_versions(agent_key, system_prompt, wrapup_prompt, note, created_at)
                 VALUES (?1, '', '', 'reset to builtin default', ?2)",
                params![key, now],
            )?;
            tx.commit()?;
            Ok(n > 0)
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
                        enabled, timeout_seconds, updated_at
                 FROM custom_tools ORDER BY key ASC",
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
                        enabled, timeout_seconds, updated_at
                 FROM custom_tools WHERE key = ?1",
                [key.trim()],
                scan_custom_tool_row,
            )
            .optional()
            .map_err(Into::into)
        })
    }

    pub fn save_custom_tool(&self, req: &SaveCustomTool) -> Result<CustomTool> {
        let key = req.key.trim();
        if key.is_empty()
            || !key
                .chars()
                .all(|c| c.is_ascii_alphanumeric() || c == '_' || c == '-')
        {
            return Err(StorageError::Core(safeguard_core::CoreError::InvalidInput(
                "tool key must be alphanumeric/_/-".into(),
            )));
        }
        if req.command_template.trim().is_empty() {
            return Err(StorageError::Core(safeguard_core::CoreError::InvalidInput(
                "command_template is required".into(),
            )));
        }
        let now = Self::now_ts();
        self.with_writer(|conn| {
            conn.execute(
                "INSERT INTO custom_tools(key, name, description, command_template, params_schema_json, enabled, timeout_seconds, updated_at)
                 VALUES (?1, ?2, ?3, ?4, ?5, ?6, ?7, ?8)
                 ON CONFLICT(key) DO UPDATE SET
                    name = excluded.name,
                    description = excluded.description,
                    command_template = excluded.command_template,
                    params_schema_json = excluded.params_schema_json,
                    enabled = excluded.enabled,
                    timeout_seconds = excluded.timeout_seconds,
                    updated_at = excluded.updated_at",
                params![
                    key,
                    req.name.trim(),
                    req.description.trim(),
                    req.command_template.trim(),
                    req.params_schema_json,
                    if req.enabled { 1 } else { 0 },
                    req.timeout_seconds.clamp(1, 300),
                    now
                ],
            )?;
            conn.query_row(
                "SELECT key, name, description, command_template, params_schema_json,
                        enabled, timeout_seconds, updated_at
                 FROM custom_tools WHERE key = ?1",
                [key],
                scan_custom_tool_row,
            )
            .map_err(Into::into)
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
    Ok(Conversation {
        id: r.get(0)?,
        title: r.get(1)?,
        profile_id: r.get(2)?,
        task_id: r.get(3)?,
        created_at: r.get(4)?,
        updated_at: r.get(5)?,
    })
}

fn scan_custom_tool_row(r: &rusqlite::Row<'_>) -> rusqlite::Result<CustomTool> {
    Ok(CustomTool {
        key: r.get(0)?,
        name: r.get(1)?,
        description: r.get(2)?,
        command_template: r.get(3)?,
        params_schema_json: r.get(4)?,
        enabled: r.get::<_, i64>(5)? != 0,
        timeout_seconds: r.get(6)?,
        updated_at: r.get(7)?,
    })
}
