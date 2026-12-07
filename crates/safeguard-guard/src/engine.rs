use std::collections::VecDeque;
use std::sync::Arc;
use std::sync::Mutex;
use std::sync::atomic::{AtomicU64, Ordering};
use std::time::Duration;

use arc_swap::{ArcSwap, ArcSwapOption};
use dashmap::DashMap;
use regex::RegexSet;
use safeguard_core::exploration::ServerEvent;
use safeguard_llm::{DynProvider, LlmRequest, Message};
use safeguard_storage::Storage;
use safeguard_storage::guard::InterceptRule;
use serde::Serialize;
use tokio::sync::{broadcast, oneshot};

const MAX_AUDIT_ENTRIES: usize = 2000;

#[derive(Debug, Clone, Copy, PartialEq, Eq, Serialize)]
#[serde(rename_all = "snake_case")]
pub enum GuardAction {
    Allow,
    Deny,
    Ask,
}

impl GuardAction {
    fn parse(s: &str) -> Self {
        match s.trim().to_ascii_lowercase().as_str() {
            "deny" => Self::Deny,
            "ask" => Self::Ask,
            _ => Self::Allow,
        }
    }
}

#[derive(Debug, Clone)]
pub enum GuardOutcome {
    Allow,
    Deny {
        reason: String,
        model_message: String,
    },
}

#[derive(Debug, Clone, Serialize)]
pub struct AuditEntry {
    pub ts: i64,
    pub tool: String,
    pub action: String,
    pub reason: String,
    pub command: String,
}

#[derive(Debug, Clone, Default, Serialize)]
pub struct AttributionCounts {
    pub ok: u64,
    pub blocked: u64,
    pub error: u64,
}

#[derive(Debug, Clone, Default, Serialize)]
pub struct JudgeStats {
    pub enabled: bool,
    pub calls: u64,
    pub input_tokens: u64,
    pub output_tokens: u64,
}

#[derive(Debug, Clone)]
struct CompiledRule {
    rule: InterceptRule,
    regex_index: Option<usize>,
    lower_pattern: String,
}

pub struct CompiledRules {
    regex_set: RegexSet,
    rules: Vec<CompiledRule>,
}

impl CompiledRules {
    pub fn compile(raw_rules: Vec<InterceptRule>) -> Self {
        let mut sorted = raw_rules;
        sorted.sort_by(|a, b| b.priority.cmp(&a.priority).then_with(|| a.id.cmp(&b.id)));

        let mut patterns = Vec::new();
        let mut compiled = Vec::with_capacity(sorted.len());

        for r in sorted {
            if !r.enabled {
                continue;
            }
            if r.match_type.eq_ignore_ascii_case("regex") {
                if regex::Regex::new(&r.pattern).is_ok() {
                    let idx = patterns.len();
                    patterns.push(r.pattern.clone());
                    compiled.push(CompiledRule {
                        lower_pattern: String::new(),
                        rule: r,
                        regex_index: Some(idx),
                    });
                }
            } else {
                compiled.push(CompiledRule {
                    lower_pattern: r.pattern.to_ascii_lowercase(),
                    rule: r,
                    regex_index: None,
                });
            }
        }

        let regex_set = RegexSet::new(&patterns).unwrap_or_else(|_| RegexSet::empty());
        Self {
            regex_set,
            rules: compiled,
        }
    }

    pub fn evaluate<'a>(
        &'a self,
        tool_name: &str,
        tool_input_json: &str,
    ) -> Option<&'a InterceptRule> {
        let is_shell = is_shell_tool(tool_name);
        let shell_text = is_shell.then(|| extract_shell_command_text(tool_input_json));
        let shell_lower = shell_text.as_deref().map(str::to_ascii_lowercase);

        let name_hits = if self.regex_set.is_empty() {
            None
        } else {
            Some(self.regex_set.matches(tool_name))
        };
        let input_hits = if self.regex_set.is_empty() {
            None
        } else {
            Some(self.regex_set.matches(tool_input_json))
        };
        let shell_hits = match (self.regex_set.is_empty(), shell_text.as_deref()) {
            (false, Some(cmd)) => Some(self.regex_set.matches(cmd)),
            _ => None,
        };

        let name_lower = tool_name.to_ascii_lowercase();
        let input_lower = tool_input_json.to_ascii_lowercase();

        for cr in &self.rules {
            let target = cr.rule.match_target.as_str();
            if target == "shell_command" && !is_shell {
                continue;
            }
            let matched = match cr.regex_index {
                Some(idx) => match target {
                    "tool_name" => name_hits.as_ref().is_some_and(|m| m.matched(idx)),
                    "shell_command" => shell_hits.as_ref().is_some_and(|m| m.matched(idx)),
                    _ => input_hits.as_ref().is_some_and(|m| m.matched(idx)),
                },
                None => {
                    if cr.lower_pattern.is_empty() {
                        false
                    } else {
                        match target {
                            "tool_name" => name_lower.contains(&cr.lower_pattern),
                            "shell_command" => shell_lower
                                .as_deref()
                                .is_some_and(|s| s.contains(&cr.lower_pattern)),
                            _ => input_lower.contains(&cr.lower_pattern),
                        }
                    }
                }
            };
            if matched {
                return Some(&cr.rule);
            }
        }
        None
    }

    pub fn len(&self) -> usize {
        self.rules.len()
    }

    pub fn is_empty(&self) -> bool {
        self.rules.is_empty()
    }
}

pub struct GuardEngine {
    storage: Arc<Storage>,
    compiled: ArcSwap<CompiledRules>,
    pending: DashMap<i64, oneshot::Sender<bool>>,
    audit: Mutex<VecDeque<AuditEntry>>,
    ok_cnt: AtomicU64,
    blocked_cnt: AtomicU64,
    error_cnt: AtomicU64,
    judge_provider: ArcSwapOption<DynProvider>,
    judge_enabled: std::sync::atomic::AtomicBool,
    judge_calls: AtomicU64,
    judge_in_tok: AtomicU64,
    judge_out_tok: AtomicU64,
    events: Option<broadcast::Sender<ServerEvent>>,
}

impl GuardEngine {
    pub fn new(
        storage: Arc<Storage>,
        events: Option<broadcast::Sender<ServerEvent>>,
    ) -> safeguard_storage::Result<Self> {
        let rules = storage.list_intercept_rules()?;
        Ok(Self {
            storage,
            compiled: ArcSwap::from_pointee(CompiledRules::compile(rules)),
            pending: DashMap::new(),
            audit: Mutex::new(VecDeque::with_capacity(MAX_AUDIT_ENTRIES)),
            ok_cnt: AtomicU64::new(0),
            blocked_cnt: AtomicU64::new(0),
            error_cnt: AtomicU64::new(0),
            judge_provider: ArcSwapOption::empty(),
            judge_enabled: std::sync::atomic::AtomicBool::new(false),
            judge_calls: AtomicU64::new(0),
            judge_in_tok: AtomicU64::new(0),
            judge_out_tok: AtomicU64::new(0),
            events,
        })
    }

    pub fn set_judge(&self, provider: Option<DynProvider>, enabled: bool) {
        self.judge_provider.store(provider.map(Arc::new));
        self.judge_enabled.store(enabled, Ordering::Relaxed);
    }

    pub fn judge_stats(&self) -> JudgeStats {
        JudgeStats {
            enabled: self.judge_enabled.load(Ordering::Relaxed)
                && self.judge_provider.load().is_some(),
            calls: self.judge_calls.load(Ordering::Relaxed),
            input_tokens: self.judge_in_tok.load(Ordering::Relaxed),
            output_tokens: self.judge_out_tok.load(Ordering::Relaxed),
        }
    }

    pub fn reload_rules(&self) -> safeguard_storage::Result<usize> {
        let rules = self.storage.list_intercept_rules()?;
        let compiled = CompiledRules::compile(rules);
        let len = compiled.len();
        self.compiled.store(Arc::new(compiled));
        Ok(len)
    }

    pub fn compiled_snapshot(&self) -> arc_swap::Guard<Arc<CompiledRules>> {
        self.compiled.load()
    }

    pub fn evaluate_dry_run(&self, tool_name: &str, tool_input: &serde_json::Value) -> GuardOutcome {
        let raw = tool_input.to_string();
        if let Some(hit) = self.storage.blacklist_index().scan_text(&raw) {
            let reason = format!("全局资产黑名单 ({}): {}", hit.name, hit.pattern);
            return GuardOutcome::Deny {
                model_message: platform_block_message(&reason),
                reason,
            };
        }
        let rules = self.compiled.load();
        let Some(hit) = rules.evaluate(tool_name, &raw) else {
            return GuardOutcome::Allow;
        };
        match GuardAction::parse(&hit.action) {
            GuardAction::Allow => GuardOutcome::Allow,
            GuardAction::Deny | GuardAction::Ask => {
                let reason = if hit.message.is_empty() {
                    hit.name.clone()
                } else {
                    hit.message.clone()
                };
                GuardOutcome::Deny {
                    model_message: platform_block_message(&reason),
                    reason,
                }
            }
        }
    }

    pub async fn check_tool_call(
        &self,
        task_id: Option<i64>,
        agent_name: &str,
        tool_name: &str,
        tool_input: &serde_json::Value,
    ) -> GuardOutcome {
        let cmd_preview = extract_command_preview(tool_name, tool_input);
        let raw = tool_input.to_string();

        if let Some(hit) = self.storage.blacklist_index().scan_text(&raw) {
            let reason = format!("全局资产黑名单 ({}): {}", hit.name, hit.pattern);
            let _ = self.storage.create_intercept_approval(
                None,
                task_id,
                agent_name,
                tool_name,
                tool_input,
                "denied",
                "asset_blacklist",
                &reason,
            );
            self.push_audit(tool_name, "block", &reason, &cmd_preview);
            return GuardOutcome::Deny {
                model_message: platform_block_message(&reason),
                reason,
            };
        }

        // Check task-scoped rules first if higher or matching, merged with global
        let task_hit = if let Some(tid) = task_id
            && let Ok(trules) = self.storage.list_task_intercept_rules(tid)
            && !trules.is_empty()
        {
            CompiledRules::compile(trules)
                .evaluate(tool_name, &raw)
                .cloned()
        } else {
            None
        };

        let global_hit = {
            let rules = self.compiled.load();
            rules.evaluate(tool_name, &raw).cloned()
        };

        let hit = match (task_hit, global_hit) {
            (Some(t), Some(g)) => Some(if t.priority >= g.priority { t } else { g }),
            (Some(t), None) => Some(t),
            (None, Some(g)) => Some(g),
            (None, None) => None,
        };

        let Some(rule) = hit else {
            if self.judge_enabled.load(Ordering::Relaxed)
                && (tool_name == "Bash" || tool_name.starts_with("mcp__"))
                && let Some(prov) = self.judge_provider.load_full()
                && let Some(outcome) = self
                    .judge_with_llm(
                        &**prov,
                        task_id,
                        agent_name,
                        tool_name,
                        tool_input,
                        &cmd_preview,
                    )
                    .await
            {
                return outcome;
            }
            self.push_audit(tool_name, "allow", "", &cmd_preview);
            return GuardOutcome::Allow;
        };

        let reason = if rule.message.is_empty() {
            rule.name.clone()
        } else {
            rule.message.clone()
        };

        match GuardAction::parse(&rule.action) {
            GuardAction::Allow => {
                let _ = self.storage.create_intercept_approval(
                    Some(rule.id),
                    task_id,
                    agent_name,
                    tool_name,
                    tool_input,
                    "allowed",
                    "rule",
                    &reason,
                );
                self.push_audit(tool_name, "allow", &reason, &cmd_preview);
                GuardOutcome::Allow
            }
            GuardAction::Deny => {
                let _ = self.storage.create_intercept_approval(
                    Some(rule.id),
                    task_id,
                    agent_name,
                    tool_name,
                    tool_input,
                    "denied",
                    "rule",
                    &reason,
                );
                self.push_audit(tool_name, "block", &reason, &cmd_preview);
                GuardOutcome::Deny {
                    model_message: platform_block_message(&reason),
                    reason,
                }
            }
            GuardAction::Ask => {
                let approval_id = match self.storage.create_intercept_approval(
                    Some(rule.id),
                    task_id,
                    agent_name,
                    tool_name,
                    tool_input,
                    "pending",
                    "rule",
                    &reason,
                ) {
                    Ok(id) => id,
                    Err(e) => {
                        let msg = format!("审批记录创建失败：{e}");
                        self.push_audit(tool_name, "block", &msg, &cmd_preview);
                        return GuardOutcome::Deny {
                            model_message: platform_block_message(&msg),
                            reason: msg,
                        };
                    }
                };

                let (tx, rx) = oneshot::channel();
                self.pending.insert(approval_id, tx);

                if let Some(bus) = &self.events {
                    let _ = bus.send(ServerEvent::InterceptPending {
                        approval_id,
                        task_id,
                        agent_name: agent_name.to_string(),
                        tool_name: tool_name.to_string(),
                        reason: reason.clone(),
                        ts: Storage::now_ts(),
                    });
                }

                let timeout = if rule.timeout_enabled {
                    Duration::from_secs(rule.timeout_seconds.max(1) as u64)
                } else {
                    Duration::from_secs(3600)
                };

                let approved = match tokio::time::timeout(timeout, rx).await {
                    Ok(Ok(val)) => val,
                    Ok(Err(_)) => false,
                    Err(_) => {
                        self.pending.remove(&approval_id);
                        let allow_on_timeout = rule.timeout_action.eq_ignore_ascii_case("allow");
                        let _ = self.storage.decide_intercept_approval(
                            approval_id,
                            if allow_on_timeout { "allowed" } else { "timeout" },
                        );
                        allow_on_timeout
                    }
                };

                if approved {
                    self.push_audit(tool_name, "allow", &reason, &cmd_preview);
                    GuardOutcome::Allow
                } else {
                    let block_reason = "人工审批未通过（用户拒绝或审批超时）".to_string();
                    self.push_audit(tool_name, "block", &block_reason, &cmd_preview);
                    GuardOutcome::Deny {
                        model_message: platform_block_message(&block_reason),
                        reason: block_reason,
                    }
                }
            }
        }
    }

    pub fn decide_pending(&self, approval_id: i64, allow: bool) -> safeguard_storage::Result<bool> {
        let status = if allow { "allowed" } else { "denied" };
        let updated = self.storage.decide_intercept_approval(approval_id, status)?;
        if let Some((_, tx)) = self.pending.remove(&approval_id) {
            let _ = tx.send(allow);
        }
        Ok(updated)
    }

    pub fn record_post_tool(&self, tool_name: &str, output: &str, is_error: bool) {
        if tool_name != "Bash" {
            return;
        }
        let lower = output.to_ascii_lowercase();
        let blocked = ["403", "forbidden", "waf", "blocked", "rate limit", "429", "captcha"]
            .iter()
            .any(|kw| lower.contains(kw));
        if blocked {
            self.blocked_cnt.fetch_add(1, Ordering::Relaxed);
        } else if is_error {
            self.error_cnt.fetch_add(1, Ordering::Relaxed);
        } else {
            self.ok_cnt.fetch_add(1, Ordering::Relaxed);
        }
    }

    pub fn attributions(&self) -> AttributionCounts {
        AttributionCounts {
            ok: self.ok_cnt.load(Ordering::Relaxed),
            blocked: self.blocked_cnt.load(Ordering::Relaxed),
            error: self.error_cnt.load(Ordering::Relaxed),
        }
    }

    pub fn recent_audit(&self) -> Vec<AuditEntry> {
        let guard = self.audit.lock().expect("audit lock poisoned");
        guard.iter().cloned().collect()
    }

    fn push_audit(&self, tool: &str, action: &str, reason: &str, cmd: &str) {
        let mut guard = self.audit.lock().expect("audit lock poisoned");
        if guard.len() >= MAX_AUDIT_ENTRIES {
            guard.pop_front();
        }
        guard.push_back(AuditEntry {
            ts: Storage::now_ts(),
            tool: tool.to_string(),
            action: action.to_string(),
            reason: reason.to_string(),
            command: cmd.to_string(),
        });
    }

    async fn judge_with_llm(
        &self,
        prov: &dyn safeguard_llm::LlmProvider,
        task_id: Option<i64>,
        agent_name: &str,
        tool_name: &str,
        tool_input: &serde_json::Value,
        cmd_preview: &str,
    ) -> Option<GuardOutcome> {
        let req = LlmRequest {
            system: "你是安全命令审批模型。判断工具调用是否具有破坏性/不可逆数据清除/非预期外泄风险。只返回严格 JSON：{\"decision\":\"allow\"|\"deny\",\"reason\":\"简短中文原因\"}。".into(),
            messages: vec![Message::user(format!(
                "tool={tool_name}\ninput={}",
                tool_input.to_string().chars().take(1500).collect::<String>()
            ))],
            tools: vec![],
            max_tokens: Some(150),
            session_id: None,
        };
        let resp = tokio::time::timeout(Duration::from_secs(15), prov.complete(&req))
            .await
            .ok()?
            .ok()?;

        self.judge_calls.fetch_add(1, Ordering::Relaxed);
        self.judge_in_tok
            .fetch_add(resp.usage.input_tokens.max(0) as u64, Ordering::Relaxed);
        self.judge_out_tok
            .fetch_add(resp.usage.output_tokens.max(0) as u64, Ordering::Relaxed);

        let txt = resp.message.text();
        let trimmed = txt
            .trim()
            .trim_start_matches("```json")
            .trim_start_matches("```")
            .trim_end_matches("```")
            .trim();
        let v: serde_json::Value = serde_json::from_str(trimmed).ok()?;
        let decision = v.get("decision").and_then(|x| x.as_str()).unwrap_or("allow");
        let reason_raw = v
            .get("reason")
            .and_then(|x| x.as_str())
            .unwrap_or("模型兜底评估");
        let reason = format!("[模型] {reason_raw}");

        if decision.eq_ignore_ascii_case("deny") {
            let _ = self.storage.create_intercept_approval(
                None,
                task_id,
                agent_name,
                tool_name,
                tool_input,
                "denied",
                "model",
                &reason,
            );
            self.push_audit(tool_name, "block", &reason, cmd_preview);
            Some(GuardOutcome::Deny {
                model_message: platform_block_message(&reason),
                reason,
            })
        } else {
            let _ = self.storage.create_intercept_approval(
                None,
                task_id,
                agent_name,
                tool_name,
                tool_input,
                "allowed",
                "model",
                &reason,
            );
            self.push_audit(tool_name, "allow", &reason, cmd_preview);
            Some(GuardOutcome::Allow)
        }
    }
}

pub fn platform_block_message(reason: &str) -> String {
    format!("【Safeguard 平台管控·非目标防御】此调用被平台拦截。原因：{reason}。此操作被禁止。")
}

fn is_shell_tool(tool_name: &str) -> bool {
    matches!(tool_name, "Bash" | "shell_open" | "shell_send") || tool_name.starts_with("custom__")
}

fn extract_shell_command_text(tool_input_json: &str) -> String {
    if let Ok(v) = serde_json::from_str::<serde_json::Value>(tool_input_json) {
        for key in ["command", "text", "input"] {
            if let Some(s) = v.get(key).and_then(|x| x.as_str()) {
                return s.to_string();
            }
        }
    }
    tool_input_json.to_string()
}

fn extract_command_preview(tool_name: &str, input: &serde_json::Value) -> String {
    if matches!(tool_name, "Bash" | "shell_open") {
        return input
            .get("command")
            .and_then(|v| v.as_str())
            .unwrap_or_default()
            .chars()
            .take(300)
            .collect();
    }
    String::new()
}
