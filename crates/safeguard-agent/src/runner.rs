use std::collections::VecDeque;
use std::sync::Arc;
use std::time::Duration;

use safeguard_core::exploration::{ServerEvent, TaskStatus};
use safeguard_core::text::{truncate_utf8, truncate_utf8_in_place};
use safeguard_llm::{
    ContentBlock, DynProvider, LlmError, LlmRequest, Message, Role, ToolDef, Usage,
};
use safeguard_storage::Storage;
use safeguard_storage::exploration::NewActivity;
use safeguard_storage::platform_ext::NewLlmCallRecord;
use serde::{Deserialize, Serialize};
use tokio::sync::{mpsc, watch};

use crate::process::wait_cancelled;
use crate::token_opt::{TokenEfficiencyStats, distill_tool_output};
use crate::tools::{RunCounters, ToolContext, execute_tool};

pub struct RunOptions {
    pub max_turns: usize,
    pub timeout: Duration,
    pub context_window_chars: usize,
    pub max_tokens: Option<i32>,
    pub distill_outputs: bool,
    pub stats: Option<Arc<TokenEfficiencyStats>>,
    pub session_id: String,
}

impl Default for RunOptions {
    fn default() -> Self {
        Self {
            max_turns: 24,
            timeout: Duration::from_secs(300),
            context_window_chars: 128_000,
            max_tokens: None,
            distill_outputs: true,
            stats: None,
            session_id: String::new(),
        }
    }
}

#[derive(Debug, Clone, Serialize, Deserialize)]
pub struct ToolTraceEntry {
    pub tool: String,
    pub input_preview: String,
    pub output_preview: String,
    pub is_error: bool,
    pub duration_ms: u64,
}

pub struct RunReport {
    pub final_text: String,
    pub usage: Usage,
    pub counters: RunCounters,
    pub aborted: bool,
    pub tool_traces: Vec<ToolTraceEntry>,
    pub messages: Vec<Message>,
}

#[allow(clippy::too_many_arguments)]
pub async fn run_agent_loop(
    provider: DynProvider,
    system: String,
    initial_user_prompt: String,
    tools: Vec<ToolDef>,
    ctx: Arc<ToolContext>,
    opts: RunOptions,
    steer_rx: Option<mpsc::Receiver<String>>,
    cancel_rx: watch::Receiver<bool>,
) -> Result<RunReport, LlmError> {
    run_agent_loop_with_messages(
        provider,
        system,
        vec![Message::user(initial_user_prompt)],
        tools,
        ctx,
        opts,
        steer_rx,
        cancel_rx,
    )
    .await
}

#[allow(clippy::too_many_arguments)]
pub async fn run_agent_loop_with_messages(
    provider: DynProvider,
    system: String,
    initial_messages: Vec<Message>,
    tools: Vec<ToolDef>,
    ctx: Arc<ToolContext>,
    opts: RunOptions,
    mut steer_rx: Option<mpsc::Receiver<String>>,
    cancel_rx: watch::Receiver<bool>,
) -> Result<RunReport, LlmError> {
    let mut messages = if initial_messages.is_empty() {
        vec![Message::user("请开始执行任务。")]
    } else {
        initial_messages
    };
    let mut total_usage = Usage::default();
    let mut final_text = String::new();
    let mut tool_traces: Vec<ToolTraceEntry> = Vec::new();
    let deadline = tokio::time::Instant::now() + opts.timeout;
    let allowed_tools: std::collections::HashSet<&str> =
        tools.iter().map(|t| t.name.as_str()).collect();
    let mut recent_calls: VecDeque<u64> = VecDeque::with_capacity(4);
    let mut consecutive_waf_blocks = 0usize;
    let mut loop_breaker_trips = 0usize;

    let model_char_cap = (provider.context_window_k().max(4) as usize).saturating_mul(2200);
    let effective_fold_chars = opts.context_window_chars.min(model_char_cap).max(8_000);
    let hard_ceiling = (effective_fold_chars.saturating_mul(135) / 100)
        .min(model_char_cap)
        .max(effective_fold_chars);
    let mut compaction_state = CompactionState::default();
    let record_full = ctx
        .storage
        .get_setting("llm_record")
        .ok()
        .flatten()
        .is_some_and(|v| {
            matches!(
                v.trim().to_ascii_lowercase().as_str(),
                "1" | "true" | "yes" | "on"
            )
        });

    for turn in 0..opts.max_turns {
        if *cancel_rx.borrow() || tokio::time::Instant::now() >= deadline {
            if !*cancel_rx.borrow() {
                run_settlement_turns(
                    &provider,
                    &system,
                    &mut messages,
                    &tools,
                    &allowed_tools,
                    &ctx,
                    &opts,
                    &mut total_usage,
                    &mut final_text,
                    cancel_rx.clone(),
                )
                .await;
            }
            return Ok(RunReport {
                final_text,
                usage: total_usage,
                counters: ctx.counters.lock().map(|g| g.clone()).unwrap_or_default(),
                aborted: *cancel_rx.borrow(),
                tool_traces,
                messages,
            });
        }

        if let Some(rx) = steer_rx.as_mut() {
            while let Ok(steer) = rx.try_recv() {
                let trimmed = steer.trim();
                if !trimmed.is_empty() {
                    messages.push(Message::user(format!("[指令修正] {trimmed}")));
                    emit_activity(
                        &ctx,
                        "steer_applied",
                        "steer",
                        false,
                        format!("已采纳纠偏并注入第 {} 轮推理：{}", turn + 1, truncate(trimmed, 160)),
                        trimmed,
                        0,
                        0,
                        0,
                    );
                }
            }
        }

        compact_messages_with_hysteresis(
            &mut messages,
            effective_fold_chars,
            hard_ceiling,
            turn,
            &mut compaction_state,
            opts.stats.as_deref(),
        );

        if let Some(reason) = check_token_budget(&ctx) {
            emit_activity(
                &ctx,
                "error",
                "",
                true,
                reason.clone(),
                &reason,
                0,
                0,
                0,
            );
            if ctx.task_id > 0
                && let Ok(Some(t)) = ctx.storage.get_task(ctx.task_id)
                && !t.status.is_terminal()
            {
                let _ = ctx.storage.update_task_status(ctx.task_id, TaskStatus::Paused);
                if let Some(bus) = &ctx.events {
                    let _ = bus.send(ServerEvent::TaskStatus {
                        task_id: ctx.task_id,
                        status: "paused".into(),
                        ts: Storage::now_ts(),
                    });
                }
                if let Some(ctrl) = &ctx.engine_ctrl {
                    let _ = ctrl.control_task_sync(ctx.task_id, "pause".into());
                }
            }
            if final_text.is_empty() {
                final_text = reason;
            }
            break;
        }

        let req = LlmRequest {
            system: system.clone(),
            messages: messages.clone(),
            tools: tools.clone(),
            max_tokens: opts.max_tokens,
            session_id: (!opts.session_id.is_empty()).then(|| opts.session_id.clone()),
        };

        let call_t0 = std::time::Instant::now();
        let req_preview = if record_full {
            let full_req = serde_json::json!({
                "system_len": system.len(),
                "system_preview": truncate_utf8(&system, 4096),
                "tools": tools.len(),
                "messages": &messages,
            });
            truncate_utf8(&full_req.to_string(), 32_768).to_string()
        } else {
            truncate_utf8(
                &format!("system_len={} msgs={}", system.len(), messages.len()),
                2048,
            )
            .to_string()
        };
        let mut llm_c_rx = cancel_rx.clone();
        let llm_res = tokio::select! {
            res = provider.complete_traced(&req) => res,
            _ = wait_cancelled(&mut llm_c_rx) => {
                return Ok(RunReport {
                    final_text,
                    usage: total_usage,
                    counters: ctx.counters.lock().map(|g| g.clone()).unwrap_or_default(),
                    aborted: true,
                    tool_traces,
                    messages,
                });
            }
        };
        let resp = match llm_res {
            Ok((r, meta)) => {
                let lat = call_t0.elapsed().as_millis() as i64;
                let resp_preview = if record_full {
                    serde_json::to_string(&r.message)
                        .map(|s| truncate_utf8(&s, 32_768).to_string())
                        .unwrap_or_else(|_| truncate_utf8(&r.message.text(), 8192).to_string())
                } else {
                    truncate_utf8(&r.message.text(), 8192).to_string()
                };
                let _ = ctx.storage.insert_llm_call_record(&NewLlmCallRecord {
                    task_id: (ctx.task_id > 0).then_some(ctx.task_id),
                    session_id: opts.session_id.clone(),
                    profile_id: meta.profile_id,
                    profile_name: meta.profile_name,
                    model: meta.model,
                    input_tokens: r.usage.input_tokens,
                    output_tokens: r.usage.output_tokens,
                    cache_read_tokens: r.usage.cache_read_tokens,
                    latency_ms: lat,
                    status: "ok".into(),
                    error: String::new(),
                    req_json: req_preview.clone(),
                    resp_json: resp_preview,
                });
                r
            }
            Err(e) => {
                let lat = call_t0.elapsed().as_millis() as i64;
                let meta = provider.call_meta();
                let _ = ctx.storage.insert_llm_call_record(&NewLlmCallRecord {
                    task_id: (ctx.task_id > 0).then_some(ctx.task_id),
                    session_id: opts.session_id.clone(),
                    profile_id: meta.profile_id,
                    profile_name: meta.profile_name,
                    model: meta.model,
                    input_tokens: 0,
                    output_tokens: 0,
                    cache_read_tokens: 0,
                    latency_ms: lat,
                    status: "error".into(),
                    error: e.to_string(),
                    req_json: req_preview,
                    resp_json: String::new(),
                });
                return Err(e);
            }
        };
        total_usage.input_tokens += resp.usage.input_tokens;
        total_usage.output_tokens += resp.usage.output_tokens;
        total_usage.cache_read_tokens += resp.usage.cache_read_tokens;

        let text = resp.message.text();
        if !text.is_empty() {
            final_text = text.clone();
        }
        emit_activity(
            &ctx,
            "assistant",
            "",
            false,
            format!("turn {} {}", turn + 1, truncate(&text, 120)),
            &text,
            resp.usage.input_tokens,
            resp.usage.output_tokens,
            resp.usage.cache_read_tokens,
        );

        let calls: Vec<(String, String, serde_json::Value)> = resp
            .message
            .tool_uses()
            .into_iter()
            .map(|(id, name, input)| (id.to_string(), name.to_string(), input.clone()))
            .collect();

        messages.push(resp.message);

        if calls.is_empty() {
            break;
        }

        let mut result_blocks = Vec::with_capacity(calls.len());
        let mut hard_loop_abort = false;
        let mut mid_turn_cancelled = false;
        for (call_id, tool_name, input) in calls {
            if *cancel_rx.borrow() {
                mid_turn_cancelled = true;
                break;
            }
            let call_sig = compute_call_sig(&tool_name, &input);
            let is_repeat_loop = (recent_calls.len() >= 2
                && recent_calls.iter().rev().take(2).all(|&x| x == call_sig))
                || (recent_calls.len() >= 3
                    && recent_calls[recent_calls.len() - 2] == call_sig
                    && recent_calls[recent_calls.len() - 1]
                        == recent_calls[recent_calls.len() - 3]);
            if is_repeat_loop {
                loop_breaker_trips += 1;
                let loop_msg = format!(
                    "【死循环熔断】检测到你反复循环调用 {tool_name}（重复或双步交替循环），系统拒绝继续执行。\
                     请更换思路、切换端点/参数或直接将当前发现写回探索图。"
                );
                emit_activity(
                    &ctx,
                    "tool_result",
                    &tool_name,
                    true,
                    format!("{tool_name}: loop breaker triggered"),
                    &loop_msg,
                    0,
                    0,
                    0,
                );
                result_blocks.push(ContentBlock::ToolResult {
                    tool_use_id: call_id,
                    content: loop_msg,
                    is_error: true,
                });
                if loop_breaker_trips >= 2 {
                    hard_loop_abort = true;
                }
                continue;
            }
            loop_breaker_trips = 0;
            if recent_calls.len() >= 4 {
                recent_calls.pop_front();
            }
            recent_calls.push_back(call_sig);

            // Enforce strict execution-time allowlist against the tools granted to this agent role.
            if !allowed_tools.contains(tool_name.as_str()) {
                let deny_msg = format!(
                    "【权限拒绝】当前 Agent 角色未被授权调用工具 `{tool_name}`。请仅使用已声明工具。"
                );
                emit_activity(
                    &ctx,
                    "tool_result",
                    &tool_name,
                    true,
                    format!("{tool_name}: unauthorized tool call blocked"),
                    &deny_msg,
                    0,
                    0,
                    0,
                );
                result_blocks.push(ContentBlock::ToolResult {
                    tool_use_id: call_id,
                    content: deny_msg,
                    is_error: true,
                });
                continue;
            }

            emit_activity(
                &ctx,
                "tool_use",
                &tool_name,
                false,
                format!("call {tool_name}"),
                &input.to_string(),
                0,
                0,
                0,
            );

            let mut tool_c_rx = cancel_rx.clone();
            let tool_t0 = std::time::Instant::now();
            let tool_res = tokio::select! {
                res = execute_tool(&ctx, &tool_name, &input) => Some(res),
                _ = wait_cancelled(&mut tool_c_rx) => None,
            };
            let Some((mut out, is_err)) = tool_res else {
                return Ok(RunReport {
                    final_text,
                    usage: total_usage,
                    counters: ctx.counters.lock().map(|g| g.clone()).unwrap_or_default(),
                    aborted: true,
                    tool_traces,
                    messages,
                });
            };
            let tool_ms = tool_t0.elapsed().as_millis() as u64;
            tool_traces.push(ToolTraceEntry {
                tool: tool_name.clone(),
                input_preview: truncate(&input.to_string(), 320),
                output_preview: truncate(&out, 512),
                is_error: is_err,
                duration_ms: tool_ms,
            });

            // Adaptive WAF / rate-limit pivot hint after consecutive target blocks
            let lower = out.to_ascii_lowercase();
            let looks_waf = ["403", "forbidden", "waf", "429", "captcha", "rate limit"]
                .iter()
                .any(|kw| lower.contains(kw))
                && !out.contains("Safeguard 平台管控");
            if looks_waf {
                consecutive_waf_blocks += 1;
                if consecutive_waf_blocks >= 3 {
                    out.push_str(
                        "\n\n【自适应提示】连续多次命中目标 WAF/限流(403/429)。建议调整策略：降低请求速率、检查编码/Header/换用已发现的非拦截接口，或记录事实后切换目标。",
                    );
                }
            } else {
                consecutive_waf_blocks = 0;
            }

            emit_activity(
                &ctx,
                "tool_result",
                &tool_name,
                is_err,
                format!("{tool_name}: {}", truncate(&out, 140)),
                &out,
                0,
                0,
                0,
            );

            let llm_out = if opts.distill_outputs {
                let (distilled, saved) = distill_tool_output(&tool_name, &out, 6144);
                if let Some(st) = &opts.stats {
                    st.add_chars_distilled(saved);
                }
                distilled
            } else {
                out
            };

            result_blocks.push(ContentBlock::ToolResult {
                tool_use_id: call_id,
                content: llm_out,
                is_error: is_err,
            });
        }

        if mid_turn_cancelled || *cancel_rx.borrow() {
            return Ok(RunReport {
                final_text,
                usage: total_usage,
                counters: ctx.counters.lock().map(|g| g.clone()).unwrap_or_default(),
                aborted: true,
                tool_traces,
                messages,
            });
        }

        if !result_blocks.is_empty() {
            messages.push(Message {
                role: Role::User,
                blocks: result_blocks,
            });
            if hard_loop_abort {
                break;
            }
            if turn + 1 == opts.max_turns {
                run_settlement_turns(
                    &provider,
                    &system,
                    &mut messages,
                    &tools,
                    &allowed_tools,
                    &ctx,
                    &opts,
                    &mut total_usage,
                    &mut final_text,
                    cancel_rx.clone(),
                )
                .await;
            }
        }
    }

    Ok(RunReport {
        final_text,
        usage: total_usage,
        counters: ctx.counters.lock().map(|g| g.clone()).unwrap_or_default(),
        aborted: false,
        tool_traces,
        messages,
    })
}

fn check_token_budget(ctx: &ToolContext) -> Option<String> {
    if ctx.task_id > 0
        && let Ok(Some(task)) = ctx.storage.get_task(ctx.task_id)
        && task.token_budget > 0
        && let Ok(used) = ctx.storage.task_total_tokens(ctx.task_id)
        && used >= task.token_budget
    {
        return Some(format!(
            "单任务 Token 预算已达上限 ({used} / {})，任务停止继续消耗",
            task.token_budget
        ));
    }
    if let Ok(Some(raw)) = ctx.storage.get_setting("llm.daily_token_budget")
        && let Ok(daily_cap) = raw.trim().parse::<i64>()
        && daily_cap > 0
        && let Ok(today_used) = ctx.storage.today_total_tokens()
        && today_used >= daily_cap
    {
        return Some(format!(
            "全局日 Token 预算已达上限 ({today_used} / {daily_cap})，暂停执行以控制成本"
        ));
    }
    None
}

#[allow(clippy::too_many_arguments)]
async fn run_settlement_turns(
    provider: &DynProvider,
    system: &str,
    messages: &mut Vec<Message>,
    all_tools: &[ToolDef],
    allowed_tools: &std::collections::HashSet<&str>,
    ctx: &Arc<ToolContext>,
    opts: &RunOptions,
    total_usage: &mut Usage,
    final_text: &mut String,
    mut cancel_rx: watch::Receiver<bool>,
) {
    if *cancel_rx.borrow() {
        return;
    }
    let has_writeback = all_tools.iter().any(|t| {
        matches!(
            t.name.as_str(),
            "record_fact" | "insert_assets" | "report_finding" | "prove_goal" | "spawn_intent"
        )
    });
    if !has_writeback {
        return;
    }

    messages.push(Message::user(
        "【预算收尾轮】你的轮次或时间预算即将结束。禁止再启动新探测命令，请立刻把已掌握的事实、资产或漏洞调用 record_fact / insert_assets / report_finding 写回探索图。",
    ));

    for _ in 0..2 {
        if *cancel_rx.borrow() {
            break;
        }
        let req = LlmRequest {
            system: system.to_string(),
            messages: messages.clone(),
            tools: all_tools.to_vec(),
            max_tokens: None,
            session_id: (!opts.session_id.is_empty()).then(|| opts.session_id.clone()),
        };
        let t0 = std::time::Instant::now();
        let resp = tokio::select! {
            r = tokio::time::timeout(Duration::from_secs(30), provider.complete_traced(&req)) => {
                match r {
                    Ok(Ok((resp, meta))) => {
                        let _ = ctx.storage.insert_llm_call_record(&NewLlmCallRecord {
                            task_id: (ctx.task_id > 0).then_some(ctx.task_id),
                            session_id: opts.session_id.clone(),
                            profile_id: meta.profile_id,
                            profile_name: meta.profile_name,
                            model: meta.model,
                            input_tokens: resp.usage.input_tokens,
                            output_tokens: resp.usage.output_tokens,
                            cache_read_tokens: resp.usage.cache_read_tokens,
                            latency_ms: t0.elapsed().as_millis() as i64,
                            status: "ok".into(),
                            error: String::new(),
                            req_json: String::new(),
                            resp_json: String::new(),
                        });
                        resp
                    }
                    _ => break,
                }
            }
            _ = wait_cancelled(&mut cancel_rx) => break,
        };
        total_usage.input_tokens += resp.usage.input_tokens;
        total_usage.output_tokens += resp.usage.output_tokens;
        total_usage.cache_read_tokens += resp.usage.cache_read_tokens;
        let t = resp.message.text();
        if !t.is_empty() {
            *final_text = t;
        }
        let calls: Vec<(String, String, serde_json::Value)> = resp
            .message
            .tool_uses()
            .into_iter()
            .map(|(id, name, input)| (id.to_string(), name.to_string(), input.clone()))
            .collect();
        messages.push(resp.message);
        if calls.is_empty() {
            break;
        }
        let mut results = Vec::new();
        for (cid, tname, inp) in calls {
            if *cancel_rx.borrow() {
                return;
            }
            let allowed = allowed_tools.contains(tname.as_str())
                && matches!(
                    tname.as_str(),
                    "record_fact"
                        | "insert_assets"
                        | "report_finding"
                        | "prove_goal"
                        | "spawn_intent"
                        | "add_hint"
                        | "todo_write"
                );
            let (out, is_err) = if allowed {
                execute_tool(ctx, &tname, &inp).await
            } else {
                (
                    "【预算收尾轮限制】禁止执行新探测，仅允许调用已授权的写回类工具。".to_string(),
                    true,
                )
            };
            results.push(ContentBlock::ToolResult {
                tool_use_id: cid,
                content: out,
                is_error: is_err,
            });
        }
        messages.push(Message {
            role: Role::User,
            blocks: results,
        });
    }
}

#[derive(Debug, Default)]
struct CompactionState {
    last_fold_turn: Option<usize>,
}

pub(crate) fn estimate_messages_chars(messages: &[Message]) -> usize {
    messages
        .iter()
        .map(|m| {
            m.blocks
                .iter()
                .map(|b| match b {
                    ContentBlock::Text { text } => text.len(),
                    ContentBlock::ToolUse { input, .. } => input.to_string().len(),
                    ContentBlock::ToolResult { content, .. } => content.len(),
                    ContentBlock::Image { data_base64, .. } => data_base64.len(),
                })
                .sum::<usize>()
        })
        .sum()
}

fn compact_messages_with_hysteresis(
    messages: &mut [Message],
    high_watermark: usize,
    hard_ceiling: usize,
    turn: usize,
    state: &mut CompactionState,
    stats: Option<&TokenEfficiencyStats>,
) {
    if messages.len() <= 8 {
        return;
    }
    let total = estimate_messages_chars(messages);
    if total <= high_watermark {
        return;
    }
    let in_cooldown = state.last_fold_turn.is_some_and(|t| turn < t + 5);
    if in_cooldown && total <= hard_ceiling {
        return;
    }

    // Epoch-based folding: preserve message[0] (goal) + last 4 turns to protect KV cache prefix.
    let keep_tail_start = messages.len().saturating_sub(4);
    let mut folded_any = false;
    for msg in messages[1..keep_tail_start].iter_mut() {
        for block in &mut msg.blocks {
            if let ContentBlock::ToolResult { content, .. } = block
                && content.len() > 260
                && !content.ends_with("...[folded]")
            {
                let before = content.chars().count();
                truncate_utf8_in_place(content, 200);
                content.push_str("...[folded]");
                let after = content.chars().count();
                if let Some(st) = stats {
                    st.add_chars_distilled(before.saturating_sub(after));
                }
                folded_any = true;
            }
        }
    }

    if estimate_messages_chars(messages) > (high_watermark.saturating_mul(60) / 100) {
        for msg in messages[1..keep_tail_start].iter_mut() {
            if msg.role != Role::Assistant {
                continue;
            }
            for block in &mut msg.blocks {
                if let ContentBlock::Text { text } = block
                    && text.len() > 640
                    && !text.ends_with("...[folded]")
                {
                    let before = text.chars().count();
                    truncate_utf8_in_place(text, 400);
                    text.push_str("...[folded]");
                    let after = text.chars().count();
                    if let Some(st) = stats {
                        st.add_chars_distilled(before.saturating_sub(after));
                    }
                    folded_any = true;
                }
            }
        }
    }

    if folded_any {
        state.last_fold_turn = Some(turn);
        if let Some(st) = stats {
            st.inc_context_fold();
        }
    }
}

fn compute_call_sig(tool_name: &str, input: &serde_json::Value) -> u64 {
    use std::hash::{Hash, Hasher};
    let mut h = std::collections::hash_map::DefaultHasher::new();
    tool_name.hash(&mut h);
    input.to_string().hash(&mut h);
    h.finish()
}

#[allow(clippy::too_many_arguments)]
fn emit_activity(
    ctx: &ToolContext,
    kind: &str,
    tool: &str,
    is_error: bool,
    summary: String,
    detail: &str,
    input_tokens: i64,
    output_tokens: i64,
    cache_read_tokens: i64,
) {
    let act_id = if ctx.task_id > 0 {
        ctx.storage
            .record_activity(&NewActivity {
                task_id: ctx.task_id,
                node_id: ctx.owner_node_id,
                worker: ctx.worker_name.clone(),
                kind: kind.to_string(),
                tool: tool.to_string(),
                is_error,
                summary: summary.clone(),
                detail: detail.to_string(),
                input_tokens,
                output_tokens,
                cache_read_tokens,
            })
            .ok()
            .map(|ev| ev.id)
    } else {
        None
    };
    if let Some(bus) = &ctx.events {
        let _ = bus.send(ServerEvent::Activity {
            id: act_id,
            task_id: ctx.task_id,
            node_id: ctx.owner_node_id,
            worker: ctx.worker_name.clone(),
            kind: kind.to_string(),
            tool: tool.to_string(),
            is_error,
            summary,
            detail_preview: truncate(detail, 280),
            ts: Storage::now_ts(),
        });
    }
}

fn truncate(s: &str, max_chars: usize) -> String {
    let clean: String = s
        .chars()
        .map(|c| if c == '\n' || c == '\r' { ' ' } else { c })
        .take(max_chars)
        .collect();
    clean
}

#[cfg(test)]
mod tests {
    use super::*;
    use safeguard_guard::GuardEngine;
    use safeguard_llm::client::BoxFuture;
    use safeguard_llm::{LlmProvider, LlmResponse};
    use std::sync::Mutex;

    #[test]
    fn hysteresis_compaction_respects_cooldown_and_folds_to_stable_epoch() {
        let mut msgs = vec![Message::user("GOAL")];
        for i in 0..5 {
            msgs.push(Message::assistant_text(format!("a-{i}-{}", "X".repeat(700))));
            msgs.push(Message {
                role: Role::User,
                blocks: vec![ContentBlock::ToolResult {
                    tool_use_id: format!("c-{i}"),
                    content: format!("res-{i}-{}", "Y".repeat(900)),
                    is_error: false,
                }],
            });
        }
        assert_eq!(msgs.len(), 11);

        let stats = TokenEfficiencyStats::default();
        let mut state = CompactionState::default();
        let high = 3000;
        let hard = 12000;

        compact_messages_with_hysteresis(&mut msgs, high, hard, 5, &mut state, Some(&stats));
        assert_eq!(state.last_fold_turn, Some(5));
        assert_eq!(stats.snapshot().context_folds, 1);

        // Middle tool results and large assistant turns were folded cleanly
        let mid_snap: Vec<String> = msgs[1..7]
            .iter()
            .map(|m| serde_json::to_string(m).unwrap())
            .collect();
        assert!(mid_snap[0].ends_with("...[folded]\"}]}"));
        assert!(mid_snap[1].contains("...[folded]"));

        // Add one more assistant + large tool result at turn 6 -> stays inside cooldown and below hard_ceiling
        msgs.push(Message::assistant_text("a-5"));
        msgs.push(Message {
            role: Role::User,
            blocks: vec![ContentBlock::ToolResult {
                tool_use_id: "c-5".into(),
                content: "Z".repeat(2500),
                is_error: false,
            }],
        });
        compact_messages_with_hysteresis(&mut msgs, high, hard, 6, &mut state, Some(&stats));
        assert_eq!(state.last_fold_turn, Some(5));
        assert_eq!(stats.snapshot().context_folds, 1);
        for (i, snap) in mid_snap.iter().enumerate() {
            assert_eq!(serde_json::to_string(&msgs[1 + i]).unwrap(), *snap);
        }

        // At turn 10 (cooldown elapsed), compaction triggers again cleanly
        compact_messages_with_hysteresis(&mut msgs, high, hard, 10, &mut state, Some(&stats));
        assert_eq!(state.last_fold_turn, Some(10));
        assert_eq!(stats.snapshot().context_folds, 2);
    }

    struct MockSettlementProvider {
        seen_tools: Arc<Mutex<Vec<Vec<String>>>>,
        turn: Arc<Mutex<usize>>,
    }

    impl LlmProvider for MockSettlementProvider {
        fn complete<'a>(
            &'a self,
            req: &'a LlmRequest,
        ) -> BoxFuture<'a, Result<LlmResponse, LlmError>> {
            Box::pin(async move {
                let names: Vec<String> = req.tools.iter().map(|t| t.name.clone()).collect();
                self.seen_tools.lock().unwrap().push(names);
                let mut t = self.turn.lock().unwrap();
                *t += 1;
                if *t == 1 {
                    Ok(LlmResponse {
                        message: Message {
                            role: Role::Assistant,
                            blocks: vec![
                                ContentBlock::ToolUse {
                                    id: "t1".into(),
                                    name: "Bash".into(),
                                    input: serde_json::json!({"command":"echo bad"}),
                                },
                                ContentBlock::ToolUse {
                                    id: "t2".into(),
                                    name: "record_fact".into(),
                                    input: serde_json::json!({"summary":"verified fact"}),
                                },
                            ],
                        },
                        usage: Usage {
                            input_tokens: 100,
                            output_tokens: 20,
                            cache_read_tokens: 90,
                        },
                        stop_reason: "tool_use".into(),
                    })
                } else {
                    Ok(LlmResponse {
                        message: Message::assistant_text("settled"),
                        usage: Usage {
                            input_tokens: 120,
                            output_tokens: 10,
                            cache_read_tokens: 110,
                        },
                        stop_reason: "stop".into(),
                    })
                }
            })
        }
    }

    #[tokio::test]
    async fn settlement_turns_preserve_tools_and_block_non_writeback_calls() {
        let dir = std::env::temp_dir().join(format!(
            "sg_settle_test_{}",
            std::time::SystemTime::now()
                .duration_since(std::time::UNIX_EPOCH)
                .unwrap()
                .as_nanos()
        ));
        std::fs::create_dir_all(&dir).unwrap();
        let storage = Arc::new(Storage::open(&dir, 4, 4).unwrap());
        let task = storage
            .create_task_full("t", "g", "", 1, &[], &[], 0, "worker")
            .unwrap();
        let guard = Arc::new(GuardEngine::new(storage.clone(), None).unwrap());
        let procs = Arc::new(crate::process::ProcessSupervisor::new_fallback());
        let shells = Arc::new(crate::shell::ShellManager::with_processes(procs.clone()));
        let (_c_tx, c_rx) = watch::channel(false);
        let ctx = Arc::new(ToolContext {
            storage,
            guard,
            shells,
            processes: procs,
            http_client: reqwest::Client::new(),
            task_id: task.id,
            owner_node_id: None,
            worker_name: "worker-1".into(),
            data_dir: dir.clone(),
            proxy_addr: None,
            ca_pem_path: None,
            skill_dir: dir.join("skills"),
            todolist: Arc::new(Mutex::new(Vec::new())),
            planner_wake: Arc::new(tokio::sync::Notify::new()),
            enrich_tx: None,
            events: None,
            counters: Mutex::new(RunCounters::default()),
            retest_id: None,
            engine_ctrl: None,
            read_cache: None,
            token_opt: None,
            token_stats: None,
            verifier: None,
            cancel_rx: c_rx,
        });

        let seen_tools = Arc::new(Mutex::new(Vec::new()));
        let prov: DynProvider = Arc::new(MockSettlementProvider {
            seen_tools: seen_tools.clone(),
            turn: Arc::new(Mutex::new(0)),
        });
        let all_tools = vec![
            ToolDef {
                name: "Bash".into(),
                description: "shell".into(),
                parameters: serde_json::json!({"type":"object"}),
            },
            ToolDef {
                name: "record_fact".into(),
                description: "fact".into(),
                parameters: serde_json::json!({"type":"object"}),
            },
        ];
        let mut msgs = vec![Message::user("start")];
        let mut usage = Usage::default();
        let mut final_text = String::new();
        let opts = RunOptions::default();

        let allowed: std::collections::HashSet<&str> =
            all_tools.iter().map(|t| t.name.as_str()).collect();
        let (_c_tx, c_rx) = watch::channel(false);
        run_settlement_turns(
            &prov,
            "sys",
            &mut msgs,
            &all_tools,
            &allowed,
            &ctx,
            &opts,
            &mut usage,
            &mut final_text,
            c_rx,
        )
        .await;

        assert_eq!(final_text, "settled");
        assert_eq!(usage.cache_read_tokens, 200);
        let calls = seen_tools.lock().unwrap();
        assert_eq!(calls.len(), 2);
        assert_eq!(calls[0], vec!["Bash", "record_fact"]);
        assert_eq!(calls[1], vec!["Bash", "record_fact"]);

        // Verify Bash call returned synthetic error block while record_fact succeeded
        let tool_res_msg = &msgs[3];
        assert_eq!(tool_res_msg.blocks.len(), 2);
        match &tool_res_msg.blocks[0] {
            ContentBlock::ToolResult {
                content, is_error, ..
            } => {
                assert!(*is_error);
                assert!(content.contains("预算收尾轮限制"));
            }
            _ => panic!("expected ToolResult"),
        }
        match &tool_res_msg.blocks[1] {
            ContentBlock::ToolResult { is_error, .. } => assert!(!*is_error),
            _ => panic!("expected ToolResult"),
        }

        let _ = std::fs::remove_dir_all(&dir);
    }

    struct SimpleDoneProvider;

    impl LlmProvider for SimpleDoneProvider {
        fn complete<'a>(
            &'a self,
            _req: &'a LlmRequest,
        ) -> std::pin::Pin<Box<dyn std::future::Future<Output = Result<LlmResponse, LlmError>> + Send + 'a>> {
            Box::pin(async {
                Ok(LlmResponse {
                    message: Message::assistant_text("done after steer"),
                    usage: Usage {
                        input_tokens: 10,
                        output_tokens: 5,
                        cache_read_tokens: 0,
                    },
                    stop_reason: "stop".into(),
                })
            })
        }
    }

    #[tokio::test]
    async fn steering_message_persists_and_emits_steer_applied_activity() {
        let dir = std::env::temp_dir().join(format!(
            "sg_steer_applied_test_{}",
            std::time::SystemTime::now()
                .duration_since(std::time::UNIX_EPOCH)
                .unwrap()
                .as_nanos()
        ));
        std::fs::create_dir_all(&dir).unwrap();
        let storage = Arc::new(Storage::open(&dir, 4, 4).unwrap());
        let task = storage
            .create_task_full("t-steer", "g", "", 1, &[], &[], 0, "worker")
            .unwrap();
        let node = storage
            .add_exploration_node(
                task.id,
                safeguard_core::exploration::NodeKind::Intent,
                "running",
                50,
                "check env",
                &serde_json::json!({}),
                "worker-1",
                &[],
                safeguard_core::exploration::EdgeRel::Spawns,
                &[],
            )
            .unwrap();
        let guard = Arc::new(GuardEngine::new(storage.clone(), None).unwrap());
        let procs = Arc::new(crate::process::ProcessSupervisor::new_fallback());
        let shells = Arc::new(crate::shell::ShellManager::with_processes(procs.clone()));
        let (_c_tx, c_rx) = watch::channel(false);
        let (ev_tx, mut ev_rx) = tokio::sync::broadcast::channel(16);
        let ctx = Arc::new(ToolContext {
            storage: storage.clone(),
            guard,
            shells,
            processes: procs,
            http_client: reqwest::Client::new(),
            task_id: task.id,
            owner_node_id: Some(node.id),
            worker_name: "worker-1".into(),
            data_dir: dir.clone(),
            proxy_addr: None,
            ca_pem_path: None,
            skill_dir: dir.join("skills"),
            todolist: Arc::new(Mutex::new(Vec::new())),
            planner_wake: Arc::new(tokio::sync::Notify::new()),
            enrich_tx: None,
            events: Some(ev_tx),
            counters: Mutex::new(RunCounters::default()),
            retest_id: None,
            engine_ctrl: None,
            read_cache: None,
            token_opt: None,
            token_stats: None,
            verifier: None,
            cancel_rx: c_rx.clone(),
        });

        let (steer_tx, steer_rx) = tokio::sync::mpsc::channel(4);
        steer_tx
            .send("skip docs and inspect git .env commits".to_string())
            .await
            .unwrap();
        let prov: DynProvider = Arc::new(SimpleDoneProvider);
        let rep = run_agent_loop(
            prov,
            "sys".into(),
            "go".into(),
            Vec::new(),
            ctx,
            RunOptions::default(),
            Some(steer_rx),
            c_rx,
        )
        .await
        .unwrap();
        assert_eq!(rep.final_text, "done after steer");

        let acts = storage
            .list_activity_by_node_brief(task.id, node.id, 20)
            .unwrap();
        assert!(
            acts.iter()
                .any(|a| a.kind == "steer_applied"
                    && a.detail.contains("skip docs and inspect git .env commits")),
            "expected steer_applied in activity table, got {acts:?}"
        );

        let mut saw_sse = false;
        while let Ok(ev) = ev_rx.try_recv() {
            if let ServerEvent::Activity {
                id,
                kind,
                node_id,
                detail_preview,
                ..
            } = ev
                && kind == "steer_applied"
            {
                assert!(id.is_some());
                assert_eq!(node_id, Some(node.id));
                assert!(detail_preview.contains("skip docs"));
                saw_sse = true;
            }
        }
        assert!(saw_sse, "expected ServerEvent::Activity(steer_applied)");

        drop(storage);
        let _ = std::fs::remove_dir_all(&dir);
    }
}
