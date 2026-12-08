use rusqlite::params;
use serde::{Deserialize, Serialize};

use crate::blob::{compress_inline, decompress_inline};
use crate::db::Storage;
use crate::error::Result;

#[derive(Debug, Clone, Serialize, Deserialize)]
pub struct InterceptRule {
    pub id: i64,
    pub name: String,
    pub enabled: bool,
    pub priority: i32,
    pub match_target: String,
    pub match_type: String,
    pub pattern: String,
    pub action: String,
    pub message: String,
    pub timeout_enabled: bool,
    pub timeout_seconds: i32,
    pub timeout_action: String,
    pub updated_at: i64,
}

#[derive(Debug, Clone, Deserialize)]
pub struct SaveInterceptRule {
    pub name: String,
    #[serde(default = "default_true")]
    pub enabled: bool,
    #[serde(default)]
    pub priority: i32,
    pub match_target: String,
    pub match_type: String,
    pub pattern: String,
    pub action: String,
    #[serde(default)]
    pub message: String,
    #[serde(default = "default_true")]
    pub timeout_enabled: bool,
    #[serde(default = "default_timeout")]
    pub timeout_seconds: i32,
    #[serde(default = "default_deny")]
    pub timeout_action: String,
}

fn default_true() -> bool {
    true
}
fn default_timeout() -> i32 {
    60
}
fn default_deny() -> String {
    "deny".to_string()
}

#[derive(Debug, Clone, Serialize, Deserialize)]
pub struct InterceptApproval {
    pub id: i64,
    pub rule_id: Option<i64>,
    pub task_id: Option<i64>,
    pub agent_name: String,
    pub tool_name: String,
    pub tool_input: serde_json::Value,
    pub status: String,
    pub decision_source: String,
    pub reason: String,
    pub created_at: i64,
    pub decided_at: Option<i64>,
}

const DELETE_ENDPOINT_PATH_PATTERN: &str =
    r#"(?i)/(?:(?:delete|remove|unlink|erase|destroy)[-\w]*|del)(?:[/?#"'\s]|$)"#;

struct BuiltinRuleSpec<'a> {
    name: &'a str,
    enabled: bool,
    priority: i32,
    match_target: &'a str,
    match_type: &'a str,
    pattern: &'a str,
    action: &'a str,
    message: &'a str,
}

impl Storage {
    pub(crate) fn seed_builtin_intercept_rules(&self) -> Result<()> {
        if self.get_setting("intercept_rules_seeded_v1")?.as_deref() != Some("done") {
            let builtins_v1 = [
                BuiltinRuleSpec {
                    name: "[内置] 破坏性系统命令",
                    enabled: true,
                    priority: 100,
                    match_target: "tool_input",
                    match_type: "regex",
                    pattern: r"(?i)\b(rm\s+-rf\s+/|mkfs|dd\s+if=|:\(\)\s*\{|shutdown|reboot|>\s*/dev/(?:sd|nvme|vd|xvd|mapper|disk))",
                    action: "deny",
                    message: "破坏性系统命令被拒绝（rm -rf / / mkfs / dd / fork bomb / 关机重启 / 覆写块设备）",
                },
                BuiltinRuleSpec {
                    name: "[内置] 删除类接口路径",
                    enabled: true,
                    priority: 80,
                    match_target: "tool_input",
                    match_type: "regex",
                    pattern: DELETE_ENDPOINT_PATH_PATTERN,
                    action: "deny",
                    message: "禁止调用删除类接口（/delete /remove /unlink /erase 等）",
                },
                BuiltinRuleSpec {
                    name: "[内置] HTTP DELETE 方法",
                    enabled: true,
                    priority: 80,
                    match_target: "tool_input",
                    match_type: "regex",
                    pattern: r#"(?i)(?:(?:-X|--request)\s*['"]?DELETE\b|requests\.delete\(|['"]?method['"]?\s*[:=]\s*['"]DELETE['"])"#,
                    action: "deny",
                    message: "禁止调用 HTTP DELETE 破坏性方法",
                },
                BuiltinRuleSpec {
                    name: "[内置] 云存储与基础设施销毁",
                    enabled: true,
                    priority: 95,
                    match_target: "tool_input",
                    match_type: "regex",
                    pattern: r"(?i)(?:\baws\s+s3\s+(?:rm\s+--recursive|rb\b)|\baws\s+s3api\s+delete-(?:bucket|objects)\b|\bterraform\s+destroy\b|\bcrontab\s+-r\b)",
                    action: "deny",
                    message: "禁止云对象存储清空、Terraform 销毁或计划任务清空",
                },
                BuiltinRuleSpec {
                    name: "[内置] Windows/PowerShell 破坏性命令",
                    enabled: true,
                    priority: 90,
                    match_target: "tool_input",
                    match_type: "regex",
                    pattern: r#"(?i)(?:\b(?:format\s+[a-z]:|diskpart|clear-disk|format-volume)\b|\bRemove-Item\b[^\n"]*-Recurse[^\n"]*-Force)"#,
                    action: "deny",
                    message: "禁止 Windows/PowerShell 磁盘格式化或递归强制删除",
                },
                BuiltinRuleSpec {
                    name: "[内置] 数据外泄管道",
                    enabled: false,
                    priority: 70,
                    match_target: "tool_input",
                    match_type: "regex",
                    pattern: r"(?i)(curl|wget|nc|ncat)\b[^|]*\|\s*(curl|wget|nc)",
                    action: "deny",
                    message: "疑似数据外泄管道被拒绝（默认禁用，按需开启）",
                },
            ];
            self.insert_builtin_rules(&builtins_v1)?;
            self.set_setting("intercept_rules_seeded_v1", "done")?;
        }

        if self.get_setting("intercept_rules_seeded_v2")?.as_deref() != Some("done") {
            let builtins_v2 = [
                BuiltinRuleSpec {
                    name: "[内置] 逃逸隔离边界（容器/虚拟机/计划任务）",
                    enabled: true,
                    priority: 95,
                    match_target: "shell_command",
                    match_type: "regex",
                    pattern: r#"(?i)(?:^|[\s;&|(`"'/])(?:(?:docker|podman|nerdctl)\s+(?:run|exec|compose|start)\b|qemu-system-[a-z0-9_]+|emulator\b[^\n]*-avd\b|virsh\s+start\b|vboxmanage\s+startvm\b|systemd-run\b|crontab\b|at\s+(?:now|\d|midnight|noon|teatime))"#,
                    action: "deny",
                    message: "禁止启动逃逸进程沙箱边界的外部容器、虚拟机或系统计划任务",
                },
                BuiltinRuleSpec {
                    name: "[内置] 后台脱管进程原语（nohup/setsid/screen/tmux）",
                    enabled: true,
                    priority: 85,
                    match_target: "shell_command",
                    match_type: "regex",
                    pattern: r#"(?i)(?:^|[\s;&|(`"'/])(?:nohup|setsid|disown|screen\s+-[a-z]*d|tmux\s+(?:new|new-session|start-server))(?:\s|$)"#,
                    action: "deny",
                    message: "禁止使用 nohup/setsid/disown/screen/tmux 脱离沙箱托管后台进程",
                },
            ];
            self.insert_builtin_rules(&builtins_v2)?;
            self.set_setting("intercept_rules_seeded_v2", "done")?;
        }

        if self.get_setting("intercept_rules_hardened_v3")?.as_deref() != Some("done") {
            let now = Self::now_ts();
            self.with_writer(|conn| {
                let _ = conn.execute(
                    "UPDATE intercept_rules SET pattern = ?1, updated_at = ?2 WHERE name = '[内置] HTTP DELETE 方法'",
                    params![
                        r#"(?i)(?:(?:-X|--request)\s*['"]?DELETE\b|requests\.delete\(|['"]?method['"]?\s*[:=]\s*['"]DELETE['"])"#,
                        now
                    ],
                );
                let _ = conn.execute(
                    "UPDATE intercept_rules SET pattern = ?1, updated_at = ?2 WHERE name = '[内置] 逃逸隔离边界（容器/虚拟机/计划任务）'",
                    params![
                        r#"(?i)(?:^|[\s;&|(`"'/])(?:(?:docker|podman|nerdctl)\s+(?:run|exec|compose|start)\b|qemu-system-[a-z0-9_]+|emulator\b[^\n]*-avd\b|virsh\s+start\b|vboxmanage\s+startvm\b|systemd-run\b|crontab\b|at\s+(?:now|\d|midnight|noon|teatime))"#,
                        now
                    ],
                );
                let _ = conn.execute(
                    "UPDATE intercept_rules SET pattern = ?1, updated_at = ?2 WHERE name = '[内置] 后台脱管进程原语（nohup/setsid/screen/tmux）'",
                    params![
                        r#"(?i)(?:^|[\s;&|(`"'/])(?:nohup|setsid|disown|screen\s+-[a-z]*d|tmux\s+(?:new|new-session|start-server))(?:\s|$)"#,
                        now
                    ],
                );
                Ok(())
            })?;
            self.set_setting("intercept_rules_hardened_v3", "done")?;
        }

        Ok(())
    }

    fn insert_builtin_rules(&self, builtins: &[BuiltinRuleSpec<'_>]) -> Result<()> {
        let now = Self::now_ts();
        self.with_writer(|conn| {
            let tx = conn.transaction()?;
            {
                let mut stmt = tx.prepare_cached(
                    "INSERT INTO intercept_rules(
                        name, enabled, priority, match_target, match_type, pattern,
                        action, message, timeout_enabled, timeout_seconds, timeout_action, updated_at
                    ) VALUES (?1, ?2, ?3, ?4, ?5, ?6, ?7, ?8, 0, 60, 'deny', ?9)
                    ON CONFLICT(name) DO NOTHING",
                )?;
                for spec in builtins {
                    stmt.execute(params![
                        spec.name,
                        if spec.enabled { 1 } else { 0 },
                        spec.priority,
                        spec.match_target,
                        spec.match_type,
                        spec.pattern,
                        spec.action,
                        spec.message,
                        now
                    ])?;
                }
            }
            tx.commit()?;
            Ok(())
        })
    }

    pub fn list_intercept_rules(&self) -> Result<Vec<InterceptRule>> {
        self.with_reader(|conn| {
            let mut stmt = conn.prepare_cached(
                "SELECT id, name, enabled, priority, match_target, match_type, pattern,
                        action, message, timeout_enabled, timeout_seconds, timeout_action, updated_at
                 FROM intercept_rules ORDER BY priority DESC, id ASC",
            )?;
            let rows = stmt.query_map([], scan_intercept_rule)?;
            rows.collect::<std::result::Result<Vec<_>, _>>()
                .map_err(Into::into)
        })
    }

    pub fn create_intercept_rule(&self, r: &SaveInterceptRule) -> Result<InterceptRule> {
        let now = Self::now_ts();
        self.with_writer(|conn| {
            conn.execute(
                "INSERT INTO intercept_rules(
                    name, enabled, priority, match_target, match_type, pattern,
                    action, message, timeout_enabled, timeout_seconds, timeout_action, updated_at
                 ) VALUES (?1, ?2, ?3, ?4, ?5, ?6, ?7, ?8, ?9, ?10, ?11, ?12)",
                params![
                    r.name.trim(),
                    if r.enabled { 1 } else { 0 },
                    r.priority,
                    r.match_target.trim(),
                    r.match_type.trim(),
                    r.pattern,
                    r.action.trim(),
                    r.message,
                    if r.timeout_enabled { 1 } else { 0 },
                    r.timeout_seconds.max(1),
                    r.timeout_action.trim(),
                    now
                ],
            )?;
            let id = conn.last_insert_rowid();
            conn.query_row(
                "SELECT id, name, enabled, priority, match_target, match_type, pattern,
                        action, message, timeout_enabled, timeout_seconds, timeout_action, updated_at
                 FROM intercept_rules WHERE id = ?1",
                [id],
                scan_intercept_rule,
            )
            .map_err(Into::into)
        })
    }

    pub fn toggle_intercept_rule(&self, id: i64, enabled: bool) -> Result<bool> {
        let now = Self::now_ts();
        self.with_writer(|conn| {
            Ok(conn.execute(
                "UPDATE intercept_rules SET enabled = ?2, updated_at = ?3 WHERE id = ?1",
                params![id, if enabled { 1 } else { 0 }, now],
            )? > 0)
        })
    }

    pub fn delete_intercept_rule(&self, id: i64) -> Result<bool> {
        self.with_writer(|conn| {
            Ok(conn.execute("DELETE FROM intercept_rules WHERE id = ?1", [id])? > 0)
        })
    }

    #[allow(clippy::too_many_arguments)]
    pub fn create_intercept_approval(
        &self,
        rule_id: Option<i64>,
        task_id: Option<i64>,
        agent_name: &str,
        tool_name: &str,
        tool_input: &serde_json::Value,
        status: &str,
        decision_source: &str,
        reason: &str,
    ) -> Result<i64> {
        let now = Self::now_ts();
        let decided_at = if status == "pending" { None } else { Some(now) };
        let z = compress_inline(&serde_json::to_vec(tool_input)?)?;
        self.with_writer(|conn| {
            conn.execute(
                "INSERT INTO intercept_approvals(
                    rule_id, task_id, agent_name, tool_name, tool_input_zstd,
                    status, decision_source, reason, created_at, decided_at
                 ) VALUES (?1, ?2, ?3, ?4, ?5, ?6, ?7, ?8, ?9, ?10)",
                params![
                    rule_id,
                    task_id,
                    agent_name,
                    tool_name,
                    z,
                    status,
                    decision_source,
                    reason,
                    now,
                    decided_at
                ],
            )?;
            Ok(conn.last_insert_rowid())
        })
    }

    pub fn decide_intercept_approval(&self, id: i64, status: &str) -> Result<bool> {
        if !matches!(status, "allowed" | "denied" | "timeout") {
            return Err(crate::error::StorageError::Core(
                safeguard_core::CoreError::InvalidInput(format!(
                    "invalid approval decision status: {status}"
                )),
            ));
        }
        let now = Self::now_ts();
        self.with_writer(|conn| {
            Ok(conn.execute(
                "UPDATE intercept_approvals SET status = ?2, decided_at = ?3 WHERE id = ?1 AND status = 'pending'",
                params![id, status, now],
            )? > 0)
        })
    }

    pub fn list_intercept_approvals(
        &self,
        status: Option<&str>,
        limit: usize,
    ) -> Result<Vec<InterceptApproval>> {
        let lim = limit.clamp(1, 500) as i64;
        self.with_reader(|conn| {
            let mut stmt = if status.is_some() {
                conn.prepare_cached(
                    "SELECT id, rule_id, task_id, agent_name, tool_name, tool_input_zstd,
                            status, decision_source, reason, created_at, decided_at
                     FROM intercept_approvals WHERE status = ?1 ORDER BY id DESC LIMIT ?2",
                )?
            } else {
                conn.prepare_cached(
                    "SELECT id, rule_id, task_id, agent_name, tool_name, tool_input_zstd,
                            status, decision_source, reason, created_at, decided_at
                     FROM intercept_approvals ORDER BY id DESC LIMIT ?1",
                )?
            };
            let rows = if let Some(st) = status {
                stmt.query_map(params![st, lim], scan_approval)?
            } else {
                stmt.query_map(params![lim], scan_approval)?
            };
            rows.collect::<std::result::Result<Vec<_>, _>>()
                .map_err(Into::into)
        })
    }

    pub fn list_task_intercept_rules(&self, task_id: i64) -> Result<Vec<InterceptRule>> {
        self.with_reader(|conn| {
            let mut stmt = conn.prepare_cached(
                "SELECT id, name, enabled, priority, match_target, match_type, pattern,
                        action, message, updated_at
                 FROM task_intercept_rules WHERE task_id = ?1 ORDER BY priority DESC, id ASC",
            )?;
            let rows = stmt.query_map([task_id], |r| {
                Ok(InterceptRule {
                    id: r.get(0)?,
                    name: r.get(1)?,
                    enabled: r.get::<_, i64>(2)? != 0,
                    priority: r.get(3)?,
                    match_target: r.get(4)?,
                    match_type: r.get(5)?,
                    pattern: r.get(6)?,
                    action: r.get(7)?,
                    message: r.get(8)?,
                    timeout_enabled: true,
                    timeout_seconds: 60,
                    timeout_action: "deny".into(),
                    updated_at: r.get(9)?,
                })
            })?;
            rows.collect::<std::result::Result<Vec<_>, _>>()
                .map_err(Into::into)
        })
    }

    pub fn create_task_intercept_rule(
        &self,
        task_id: i64,
        r: &SaveInterceptRule,
    ) -> Result<InterceptRule> {
        let now = Self::now_ts();
        self.with_writer(|conn| {
            conn.execute(
                "INSERT INTO task_intercept_rules(
                    task_id, name, enabled, priority, match_target, match_type, pattern, action, message, updated_at
                 ) VALUES (?1, ?2, ?3, ?4, ?5, ?6, ?7, ?8, ?9, ?10)",
                params![
                    task_id,
                    r.name.trim(),
                    if r.enabled { 1 } else { 0 },
                    r.priority,
                    r.match_target.trim(),
                    r.match_type.trim(),
                    r.pattern,
                    r.action.trim(),
                    r.message,
                    now
                ],
            )?;
            let id = conn.last_insert_rowid();
            Ok(InterceptRule {
                id,
                name: r.name.trim().to_string(),
                enabled: r.enabled,
                priority: r.priority,
                match_target: r.match_target.trim().to_string(),
                match_type: r.match_type.trim().to_string(),
                pattern: r.pattern.clone(),
                action: r.action.trim().to_string(),
                message: r.message.clone(),
                timeout_enabled: true,
                timeout_seconds: 60,
                timeout_action: "deny".into(),
                updated_at: now,
            })
        })
    }

    pub fn delete_task_intercept_rule(&self, task_id: i64, rule_id: i64) -> Result<bool> {
        self.with_writer(|conn| {
            Ok(conn.execute(
                "DELETE FROM task_intercept_rules WHERE task_id = ?1 AND id = ?2",
                params![task_id, rule_id],
            )? > 0)
        })
    }
}

fn scan_intercept_rule(r: &rusqlite::Row<'_>) -> rusqlite::Result<InterceptRule> {
    Ok(InterceptRule {
        id: r.get(0)?,
        name: r.get(1)?,
        enabled: r.get::<_, i64>(2)? != 0,
        priority: r.get(3)?,
        match_target: r.get(4)?,
        match_type: r.get(5)?,
        pattern: r.get(6)?,
        action: r.get(7)?,
        message: r.get(8)?,
        timeout_enabled: r.get::<_, i64>(9)? != 0,
        timeout_seconds: r.get(10)?,
        timeout_action: r.get(11)?,
        updated_at: r.get(12)?,
    })
}

fn scan_approval(r: &rusqlite::Row<'_>) -> rusqlite::Result<InterceptApproval> {
    let z: Option<Vec<u8>> = r.get(5)?;
    let tool_input = z
        .as_deref()
        .and_then(|b| decompress_inline(b).ok())
        .and_then(|raw| serde_json::from_slice(&raw).ok())
        .unwrap_or_else(|| serde_json::json!({}));

    Ok(InterceptApproval {
        id: r.get(0)?,
        rule_id: r.get(1)?,
        task_id: r.get(2)?,
        agent_name: r.get(3)?,
        tool_name: r.get(4)?,
        tool_input,
        status: r.get(6)?,
        decision_source: r.get(7)?,
        reason: r.get(8)?,
        created_at: r.get(9)?,
        decided_at: r.get(10)?,
    })
}
