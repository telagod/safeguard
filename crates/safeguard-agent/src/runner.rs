use std::collections::VecDeque;
use std::sync::Arc;
use std::sync::atomic::{AtomicU64, Ordering};
use std::time::{Duration, SystemTime, UNIX_EPOCH};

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

#[derive(Debug, Clone, Copy, PartialEq, Eq, Default)]
pub enum RunMode {
    #[default]
    AutonomousWorker,
    InteractiveChat,
}

static SPAN_SEQ: AtomicU64 = AtomicU64::new(1);

pub fn next_span_id(prefix: &str) -> String {
    let seq = SPAN_SEQ.fetch_add(1, Ordering::Relaxed);
    let ts_ms = SystemTime::now()
        .duration_since(UNIX_EPOCH)
        .map(|d| d.as_millis() as u64)
        .unwrap_or(0);
    format!("{prefix}-{ts_ms:x}-{seq:x}")
}

#[derive(Debug, Clone)]
pub struct SteerPayload {
    pub steer_id: String,
    pub message: String,
}

#[derive(Debug, Clone, Serialize, Deserialize)]
pub struct LiveConvStep {
    #[serde(default)]
    pub call_id: String,
    #[serde(default)]
    pub parent_call_id: String,
    #[serde(default)]
    pub agent_key: String,
    #[serde(default)]
    pub agent_name: String,
    pub phase: String,
    pub turn: usize,
    pub tool: String,
    pub input_preview: String,
    pub output_preview: String,
    pub summary: String,
    pub is_error: bool,
    pub duration_ms: u64,
    pub ts: i64,
}

pub struct RunOptions {
    pub max_turns: usize,
    pub timeout: Duration,
    pub context_window_chars: usize,
    pub max_tokens: Option<i32>,
    pub distill_outputs: bool,
    pub stats: Option<Arc<TokenEfficiencyStats>>,
    pub session_id: String,
    pub mode: RunMode,
    pub conversation_id: Option<i64>,
    pub live_steps: Option<Arc<std::sync::Mutex<Vec<LiveConvStep>>>>,
    pub synthesis_timeout: Option<Duration>,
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
            mode: RunMode::AutonomousWorker,
            conversation_id: None,
            live_steps: None,
            synthesis_timeout: None,
        }
    }
}

pub(crate) fn compute_interactive_deadline_credit(
    tool_name: &str,
    is_err: bool,
    elapsed: Duration,
) -> Duration {
    if is_err {
        return Duration::ZERO;
    }
    if matches!(
        tool_name,
        "delegate_agent" | "delegate_parallel" | "retest_finding"
    ) {
        return elapsed.min(Duration::from_secs(300));
    }
    if (tool_name == "Bash" || tool_name.starts_with("custom__"))
        && elapsed >= Duration::from_secs(30)
    {
        return elapsed.min(Duration::from_secs(180));
    }
    Duration::ZERO
}

pub(crate) fn is_premature_transition_reply(text: &str) -> bool {
    let t = text.trim();
    if t.is_empty() || t.chars().count() > 160 {
        return false;
    }
    if t.contains("|---")
        || t.contains("\n## ")
        || t.starts_with("## ")
        || t.starts_with("# ")
    {
        return false;
    }
    if t.ends_with('：') || t.ends_with(':') {
        return true;
    }
    const TRANSITION_MARKERS: &[&str] = &[
        "现在把",
        "接下来我",
        "下面开始",
        "下面继续",
        "立即开始",
        "准备执行",
        "先去查",
        "转换后跑",
        "预算收尾",
        "现在开始收口",
    ];
    TRANSITION_MARKERS.iter().any(|m| t.contains(m))
}

#[derive(Debug, Clone, Serialize, Deserialize)]
pub struct ToolTraceEntry {
    #[serde(default)]
    pub span_id: String,
    #[serde(default)]
    pub parent_span_id: String,
    #[serde(default)]
    pub agent_key: String,
    #[serde(default)]
    pub agent_name: String,
    pub tool: String,
    pub input_preview: String,
    pub output_preview: String,
    pub is_error: bool,
    pub duration_ms: u64,
    #[serde(default, skip_serializing_if = "Vec::is_empty")]
    pub children: Vec<ToolTraceEntry>,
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
    steer_rx: Option<mpsc::Receiver<SteerPayload>>,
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
    mut steer_rx: Option<mpsc::Receiver<SteerPayload>>,
    cancel_rx: watch::Receiver<bool>,
) -> Result<RunReport, LlmError> {
    let mut messages = if initial_messages.is_empty() {
        vec![Message::user("请开始执行任务。")]
    } else {
        initial_messages
    };
    let mut total_usage = Usage::default();
    let mut final_text = String::new();
    let mut last_tool_narration = String::new();
    let mut auto_nudges = 0usize;
    let mut tool_traces: Vec<ToolTraceEntry> = Vec::new();
    let run_start = tokio::time::Instant::now();
    let mut deadline = run_start + opts.timeout;
    let hard_max_deadline =
        run_start + opts.timeout.saturating_mul(2).min(Duration::from_secs(2400));
    let allowed_tools: std::collections::HashSet<&str> =
        tools.iter().map(|t| t.name.as_str()).collect();
    let mut recent_calls: VecDeque<u64> = VecDeque::with_capacity(4);
    let mut consecutive_waf_blocks = 0usize;
    let mut loop_breaker_trips = 0usize;
    let mut pacing_warned = false;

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
                if opts.mode == RunMode::InteractiveChat {
                    run_interactive_synthesis(
                        &provider,
                        &system,
                        &mut messages,
                        &ctx,
                        &opts,
                        &tool_traces,
                        &last_tool_narration,
                        effective_fold_chars,
                        hard_ceiling,
                        turn,
                        &mut compaction_state,
                        &mut total_usage,
                        &mut final_text,
                        cancel_rx.clone(),
                        "已达到本轮交互时间上限",
                    )
                    .await;
                } else {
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
                let trimmed = steer.message.trim();
                if !trimmed.is_empty() {
                    messages.push(Message::user(format!("[指令修正] {trimmed}")));
                    let steer_meta = if steer.steer_id.trim().is_empty() {
                        serde_json::json!({ "applied_turn": turn + 1 })
                    } else {
                        serde_json::json!({
                            "steer_id": steer.steer_id.trim(),
                            "applied_turn": turn + 1,
                        })
                    };
                    emit_activity_ext(
                        &ctx,
                        "steer_applied",
                        "steer",
                        false,
                        format!("已采纳纠偏并注入第 {} 轮推理：{}", turn + 1, truncate(trimmed, 160)),
                        trimmed,
                        0,
                        0,
                        0,
                        steer.steer_id.trim(),
                        &ctx.parent_span_id,
                        0,
                        steer_meta,
                    );
                }
            }
        }

        if opts.mode == RunMode::InteractiveChat
            && !pacing_warned
            && turn >= 2
            && (opts.max_turns.saturating_sub(turn) <= 4
                || deadline.saturating_duration_since(tokio::time::Instant::now())
                    <= Duration::from_secs(90))
        {
            pacing_warned = true;
            messages.push(Message::user(
                "【收敛提示】剩余交互步骤或时间预算已不多。请优先补齐最关键的 1-2 项未核实信息，不要再做发散式探测；完成后请直接面向用户输出完整、结构化、结果导向的实测结论。",
            ));
        } else if opts.mode != RunMode::InteractiveChat
            && allowed_tools.contains("submit_retest_verdict")
            && !pacing_warned
            && turn >= 2
            && (opts.max_turns.saturating_sub(turn) <= 4
                || deadline.saturating_duration_since(tokio::time::Instant::now())
                    <= Duration::from_secs(60))
        {
            pacing_warned = true;
            messages.push(Message::user(
                "【复测收敛提示】剩余复测步数或时间预算已不多。请立即完成最关键的 1 项核实，并务必调用 submit_retest_verdict 提交包含完整明文凭据与实测证据的最终裁决。",
            ));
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

        emit_conv_step(
            &ctx,
            &opts,
            LiveConvStep {
                call_id: String::new(),
                parent_call_id: ctx.parent_span_id.clone(),
                agent_key: if ctx.agent_key.is_empty() {
                    ctx.worker_name.clone()
                } else {
                    ctx.agent_key.clone()
                },
                agent_name: ctx.agent_name.clone(),
                phase: "thinking".into(),
                turn: turn + 1,
                tool: String::new(),
                input_preview: String::new(),
                output_preview: String::new(),
                summary: format!("第 {} 轮推理中...", turn + 1),
                is_error: false,
                duration_ms: 0,
                ts: Storage::now_ts(),
            },
        );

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
        #[cfg(test)]
        const TURN_LLM_RETRY_DELAYS_MS: [u64; 2] = [10, 25];
        #[cfg(not(test))]
        const TURN_LLM_RETRY_DELAYS_MS: [u64; 4] = [1500, 4000, 10_000, 20_000];

        let mut llm_res = Err(LlmError::transport("unreachable"));
        for (retry_idx, delay_opt) in TURN_LLM_RETRY_DELAYS_MS
            .iter()
            .copied()
            .map(Some)
            .chain(std::iter::once(None))
            .enumerate()
        {
            let mut llm_c_rx = cancel_rx.clone();
            let attempt_res = tokio::select! {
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
            match attempt_res {
                Ok(ok) => {
                    llm_res = Ok(ok);
                    break;
                }
                Err(e) if e.transient && delay_opt.is_some() => {
                    let delay_ms = delay_opt.unwrap_or(0);
                    tracing::warn!(
                        session_id = %opts.session_id,
                        turn = turn + 1,
                        attempt = retry_idx + 1,
                        status = ?e.status,
                        delay_ms,
                        error = %e,
                        "transient LLM error in agent turn; backing off and retrying in-place"
                    );
                    let mut wait_c_rx = cancel_rx.clone();
                    tokio::select! {
                        _ = tokio::time::sleep(Duration::from_millis(delay_ms)) => {}
                        _ = wait_cancelled(&mut wait_c_rx) => {
                            return Ok(RunReport {
                                final_text,
                                usage: total_usage,
                                counters: ctx.counters.lock().map(|g| g.clone()).unwrap_or_default(),
                                aborted: true,
                                tool_traces,
                                messages,
                            });
                        }
                    }
                    llm_res = Err(e);
                }
                Err(e) => {
                    llm_res = Err(e);
                    break;
                }
            }
        }
        let (resp, llm_lat_ms) = match llm_res {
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
                (r, lat.max(0) as u64)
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
        let calls: Vec<(String, String, serde_json::Value)> = resp
            .message
            .tool_uses()
            .into_iter()
            .map(|(id, name, input)| (id.to_string(), name.to_string(), input.clone()))
            .collect();

        let turn_span_id = next_span_id("turn");
        emit_activity_ext(
            &ctx,
            "assistant",
            "",
            false,
            format!("turn {} {}", turn + 1, truncate(&text, 120)),
            &text,
            resp.usage.input_tokens,
            resp.usage.output_tokens,
            resp.usage.cache_read_tokens,
            &turn_span_id,
            &ctx.parent_span_id,
            llm_lat_ms,
            serde_json::json!({
                "turn": turn + 1,
                "tool_calls": calls.len(),
            }),
        );

        if !calls.is_empty() {
            if !text.is_empty() {
                last_tool_narration = text.clone();
                if opts.mode != RunMode::InteractiveChat {
                    final_text = text.clone();
                }
                emit_conv_step(
                    &ctx,
                    &opts,
                    LiveConvStep {
                        call_id: next_span_id("thought"),
                        parent_call_id: ctx.parent_span_id.clone(),
                        agent_key: if ctx.agent_key.is_empty() {
                            ctx.worker_name.clone()
                        } else {
                            ctx.agent_key.clone()
                        },
                        agent_name: ctx.agent_name.clone(),
                        phase: "thought".into(),
                        turn: turn + 1,
                        tool: String::new(),
                        input_preview: String::new(),
                        output_preview: String::new(),
                        summary: truncate(&text, 240),
                        is_error: false,
                        duration_ms: 0,
                        ts: Storage::now_ts(),
                    },
                );
            }
            if opts.mode == RunMode::InteractiveChat {
                final_text.clear();
            }
            messages.push(resp.message);
        } else {
            let should_auto_nudge = opts.mode == RunMode::InteractiveChat
                && !text.trim().is_empty()
                && is_premature_transition_reply(&text)
                && auto_nudges < 2
                && turn + 2 < opts.max_turns
                && deadline.saturating_duration_since(tokio::time::Instant::now())
                    > Duration::from_secs(45);
            if should_auto_nudge {
                auto_nudges += 1;
                last_tool_narration = text;
                final_text.clear();
                messages.push(resp.message);
                messages.push(Message::user(
                    "【自动续执行】你刚才只输出了计划/过渡语而未调用工具或未给出完整结果。请不要停下来等待用户回复「继续」——请立刻直接调用工具完成该步骤，或若已全部完成则直接输出完整的结构化最终结论。",
                ));
                continue;
            }
            if !text.is_empty() {
                final_text = text.clone();
            }
            messages.push(resp.message);
            if opts.mode == RunMode::InteractiveChat
                && text.trim().is_empty()
                && !tool_traces.is_empty()
            {
                run_interactive_synthesis(
                    &provider,
                    &system,
                    &mut messages,
                    &ctx,
                    &opts,
                    &tool_traces,
                    &last_tool_narration,
                    effective_fold_chars,
                    hard_ceiling,
                    turn,
                    &mut compaction_state,
                    &mut total_usage,
                    &mut final_text,
                    cancel_rx.clone(),
                    "工具探测已完成但尚未生成面向用户的总结",
                )
                .await;
            }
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
                let loop_msg = if opts.mode == RunMode::InteractiveChat {
                    format!(
                        "【死循环熔断】检测到你反复循环调用 {tool_name}（重复或双步交替循环），系统拒绝继续执行。\
                         请更换思路、切换端点/参数，或停止继续探测并直接基于已有实测结果向用户汇报完整结论。"
                    )
                } else {
                    format!(
                        "【死循环熔断】检测到你反复循环调用 {tool_name}（重复或双步交替循环），系统拒绝继续执行。\
                         请更换思路、切换端点/参数或直接将当前发现写回探索图。"
                    )
                };
                emit_activity_ext(
                    &ctx,
                    "tool_result",
                    &tool_name,
                    true,
                    format!("{tool_name}: loop breaker triggered"),
                    &loop_msg,
                    0,
                    0,
                    0,
                    &call_id,
                    &turn_span_id,
                    0,
                    serde_json::json!({
                        "anomaly": "loop_breaker",
                        "trips": loop_breaker_trips,
                    }),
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

            let tool_span_id = if call_id.trim().is_empty() {
                next_span_id("call")
            } else {
                call_id.clone()
            };
            let step_agent_key = if ctx.agent_key.is_empty() {
                ctx.worker_name.clone()
            } else {
                ctx.agent_key.clone()
            };
            emit_activity_ext(
                &ctx,
                "tool_use",
                &tool_name,
                false,
                format!("call {tool_name}"),
                &input.to_string(),
                0,
                0,
                0,
                &tool_span_id,
                &turn_span_id,
                0,
                serde_json::Value::Null,
            );
            emit_conv_step(
                &ctx,
                &opts,
                LiveConvStep {
                    call_id: tool_span_id.clone(),
                    parent_call_id: ctx.parent_span_id.clone(),
                    agent_key: step_agent_key.clone(),
                    agent_name: ctx.agent_name.clone(),
                    phase: "tool_start".into(),
                    turn: turn + 1,
                    tool: tool_name.clone(),
                    input_preview: truncate(&input.to_string(), 320),
                    output_preview: String::new(),
                    summary: format!("正在执行 {tool_name}"),
                    is_error: false,
                    duration_ms: 0,
                    ts: Storage::now_ts(),
                },
            );

            if let Ok(mut active) = ctx.active_call_id.lock() {
                *active = tool_span_id.clone();
            }
            if let Ok(mut children) = ctx.last_child_traces.lock() {
                children.clear();
            }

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
            let tool_elapsed = tool_t0.elapsed();
            let tool_ms = tool_elapsed.as_millis() as u64;
            if opts.mode == RunMode::InteractiveChat {
                let credit = compute_interactive_deadline_credit(&tool_name, is_err, tool_elapsed);
                if !credit.is_zero() {
                    deadline = (deadline + credit).min(hard_max_deadline);
                }
            }
            let child_traces = ctx
                .last_child_traces
                .lock()
                .map(|mut g| std::mem::take(&mut *g))
                .unwrap_or_default();
            let trace_in = truncate(&input.to_string(), 320);
            let trace_out = truncate(&out, 512);
            tool_traces.push(ToolTraceEntry {
                span_id: tool_span_id.clone(),
                parent_span_id: ctx.parent_span_id.clone(),
                agent_key: step_agent_key.clone(),
                agent_name: ctx.agent_name.clone(),
                tool: tool_name.clone(),
                input_preview: trace_in.clone(),
                output_preview: trace_out.clone(),
                is_error: is_err,
                duration_ms: tool_ms,
                children: child_traces,
            });
            emit_conv_step(
                &ctx,
                &opts,
                LiveConvStep {
                    call_id: tool_span_id.clone(),
                    parent_call_id: ctx.parent_span_id.clone(),
                    agent_key: step_agent_key,
                    agent_name: ctx.agent_name.clone(),
                    phase: "tool_done".into(),
                    turn: turn + 1,
                    tool: tool_name.clone(),
                    input_preview: trace_in,
                    output_preview: trace_out,
                    summary: format!("{tool_name}: {}", truncate(&out, 140)),
                    is_error: is_err,
                    duration_ms: tool_ms,
                    ts: Storage::now_ts(),
                },
            );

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

            emit_activity_ext(
                &ctx,
                "tool_result",
                &tool_name,
                is_err,
                format!("{tool_name}: {}", truncate(&out, 140)),
                &out,
                0,
                0,
                0,
                &tool_span_id,
                &turn_span_id,
                tool_ms,
                serde_json::Value::Null,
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
                if opts.mode == RunMode::InteractiveChat {
                    run_interactive_synthesis(
                        &provider,
                        &system,
                        &mut messages,
                        &ctx,
                        &opts,
                        &tool_traces,
                        &last_tool_narration,
                        effective_fold_chars,
                        hard_ceiling,
                        turn,
                        &mut compaction_state,
                        &mut total_usage,
                        &mut final_text,
                        cancel_rx.clone(),
                        "检测到工具调用陷入重复循环，已停止继续探测",
                    )
                    .await;
                }
                break;
            }
            if turn + 1 == opts.max_turns {
                if opts.mode == RunMode::InteractiveChat {
                    run_interactive_synthesis(
                        &provider,
                        &system,
                        &mut messages,
                        &ctx,
                        &opts,
                        &tool_traces,
                        &last_tool_narration,
                        effective_fold_chars,
                        hard_ceiling,
                        turn,
                        &mut compaction_state,
                        &mut total_usage,
                        &mut final_text,
                        cancel_rx.clone(),
                        "已达到本轮最大工具交互步数上限",
                    )
                    .await;
                } else {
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
    let has_retest_submit = all_tools.iter().any(|t| t.name == "submit_retest_verdict");
    let has_writeback = has_retest_submit
        || all_tools.iter().any(|t| {
            matches!(
                t.name.as_str(),
                "record_fact" | "insert_assets" | "report_finding" | "prove_goal" | "spawn_intent"
            )
        });
    if !has_writeback {
        return;
    }

    if has_retest_submit {
        messages.push(Message::user(
            "【复测收尾轮】你的复测轮次或时间预算已到上限。禁止再启动新探测命令，请立刻基于上方已获得的全部实测输出调用 submit_retest_verdict 提交最终裁决（verdict、liveness、value_tier、summary 与含完整明文凭据/复现命令的 evidence）；若确实存在无法验证项，在 summary 中写明已测事实与阻碍原因，严禁留空。",
        ));
    } else {
        messages.push(Message::user(
            "【预算收尾轮】你的轮次或时间预算即将结束。禁止再启动新探测命令，请立刻把已掌握的事实、资产或漏洞调用 record_fact / insert_assets / report_finding 写回探索图。",
        ));
    }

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
            r = tokio::time::timeout(Duration::from_secs(60), provider.complete_traced(&req)) => {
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
        let mut retest_submitted = false;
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
                        | "submit_retest_verdict"
                );
            let (out, is_err) = if allowed {
                execute_tool(ctx, &tname, &inp).await
            } else {
                (
                    "【预算收尾轮限制】禁止执行新探测，仅允许调用已授权的写回类工具。".to_string(),
                    true,
                )
            };
            if tname == "submit_retest_verdict" && !is_err {
                retest_submitted = true;
            }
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
        if retest_submitted {
            break;
        }
    }
}

#[allow(clippy::too_many_arguments)]
async fn run_interactive_synthesis(
    provider: &DynProvider,
    system: &str,
    messages: &mut Vec<Message>,
    ctx: &Arc<ToolContext>,
    opts: &RunOptions,
    tool_traces: &[ToolTraceEntry],
    last_tool_narration: &str,
    effective_fold_chars: usize,
    hard_ceiling: usize,
    turn: usize,
    compaction_state: &mut CompactionState,
    total_usage: &mut Usage,
    final_text: &mut String,
    mut cancel_rx: watch::Receiver<bool>,
    reason: &str,
) {
    if *cancel_rx.borrow() {
        return;
    }

    emit_conv_step(
        ctx,
        opts,
        LiveConvStep {
            call_id: String::new(),
            parent_call_id: ctx.parent_span_id.clone(),
            agent_key: if ctx.agent_key.is_empty() {
                ctx.worker_name.clone()
            } else {
                ctx.agent_key.clone()
            },
            agent_name: ctx.agent_name.clone(),
            phase: "synthesizing".into(),
            turn: turn + 1,
            tool: String::new(),
            input_preview: String::new(),
            output_preview: String::new(),
            summary: "正在汇总实测结果并生成最终结论...".into(),
            is_error: false,
            duration_ms: 0,
            ts: Storage::now_ts(),
        },
    );

    compact_messages_with_hysteresis(
        messages,
        effective_fold_chars,
        hard_ceiling,
        turn.saturating_add(5),
        compaction_state,
        opts.stats.as_deref(),
    );

    messages.push(Message::user(format!(
        "【最终结论收口】{reason}，当前不再调用任何工具。请直接面向用户，严格基于上方全部已实测的工具输出，给出完整、清晰、结果导向的最终回答：\n\
         1. 首段先给出一句话核心结论（直接回答用户问题）；\n\
         2. 用结构化列表/表格逐项列出已实测确认的关键结论、状态、限额/等级、完整明文凭据或可直接复现的验证命令（严禁编造未测数据，严禁打码/脱敏）；\n\
         3. 若因步骤或时间上限仍有少量未测项，末尾简明列出未覆盖项与下一步建议。\n\
         严禁输出内部流程过渡语或过程性口水话。"
    )));

    let req = LlmRequest {
        system: system.to_string(),
        messages: messages.clone(),
        tools: Vec::new(),
        max_tokens: None,
        session_id: (!opts.session_id.is_empty()).then(|| opts.session_id.clone()),
    };

    let synth_timeout = opts.synthesis_timeout.unwrap_or(Duration::from_secs(180));
    let t0 = std::time::Instant::now();
    enum SynthAttemptOutcome {
        Ok(safeguard_llm::LlmResponse, safeguard_llm::ProviderCallMeta),
        Err(String),
        TimedOut,
        Cancelled,
    }
    let attempt1 = tokio::select! {
        r = tokio::time::timeout(synth_timeout, provider.complete_traced(&req)) => {
            match r {
                Ok(Ok((resp, meta))) => SynthAttemptOutcome::Ok(resp, meta),
                Ok(Err(e)) => SynthAttemptOutcome::Err(e.to_string()),
                Err(_) => SynthAttemptOutcome::TimedOut,
            }
        }
        _ = wait_cancelled(&mut cancel_rx) => SynthAttemptOutcome::Cancelled,
    };

    let mut synthesized = false;
    match attempt1 {
        SynthAttemptOutcome::Cancelled => return,
        SynthAttemptOutcome::Ok(resp, meta) => {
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
            total_usage.input_tokens += resp.usage.input_tokens;
            total_usage.output_tokens += resp.usage.output_tokens;
            total_usage.cache_read_tokens += resp.usage.cache_read_tokens;
            let t = resp.message.text();
            messages.push(resp.message);
            if !t.trim().is_empty() {
                *final_text = t;
                synthesized = true;
            }
        }
        SynthAttemptOutcome::Err(err_msg) => {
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
                latency_ms: t0.elapsed().as_millis() as i64,
                status: "error".into(),
                error: err_msg,
                req_json: String::new(),
                resp_json: String::new(),
            });
        }
        SynthAttemptOutcome::TimedOut => {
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
                latency_ms: t0.elapsed().as_millis() as i64,
                status: "error".into(),
                error: format!("interactive synthesis timed out after {}s", synth_timeout.as_secs()),
                req_json: String::new(),
                resp_json: String::new(),
            });
        }
    }

    // Attempt 2: Fast-path compact digest synthesis if full-history synthesis failed or timed out
    if !synthesized && !*cancel_rx.borrow() && !tool_traces.is_empty() {
        let latest_user_query = messages
            .iter()
            .rev()
            .filter(|m| m.role == Role::User)
            .filter_map(|m| {
                if !m.blocks.iter().any(|b| matches!(b, ContentBlock::Text { .. })) {
                    return None;
                }
                let txt = m.text();
                let trimmed = txt.trim();
                if trimmed.is_empty()
                    || trimmed.starts_with("【最终结论收口】")
                    || trimmed.starts_with("【收敛提示】")
                    || trimmed.starts_with("【自动续执行】")
                {
                    return None;
                }
                Some(truncate(trimmed, 800))
            })
            .next()
            .unwrap_or_else(|| "(延续当前会话任务)".to_string());

        let mut trace_digest = String::new();
        for (idx, tr) in tool_traces.iter().rev().take(16).rev().enumerate() {
            let status_tag = if tr.is_error { "ERR" } else { "ok" };
            let in_p = truncate(tr.input_preview.trim(), 160);
            let out_p = truncate(tr.output_preview.trim(), 500);
            trace_digest.push_str(&format!(
                "{}. {} [{} · {}ms]\n   in: {}\n   out: {}\n",
                idx + 1,
                tr.tool,
                status_tag,
                tr.duration_ms,
                in_p,
                out_p
            ));
        }

        let compact_prompt = format!(
            "【精简汇总兜底（{reason}）】完整对话历史汇总超时或失败，现仅提供用户原始问题与最近实测工具输出摘要，不再调用任何工具，请直接输出结构化、完整明文、结果导向的最终回答：\n\n\
             ## 用户问题\n{latest_user_query}\n\n\
             ## 已完成工具实测结果（共 {} 项，以下为最近结果）\n{trace_digest}\n\
             请严格基于上述已实测输出作答：首段先给核心结论，再分条列出可用性/限额/等级/完整明文凭据/可复现命令；若存在未覆盖项请末尾简述，严禁编造或打码。",
            tool_traces.len()
        );
        let compact_req = LlmRequest {
            system: "你是 Safeguard 平台的汇总专家。请直接面向用户，严格基于工具实测结果输出完整明文、结果导向的结构化结论。".into(),
            messages: vec![Message::user(compact_prompt)],
            tools: Vec::new(),
            max_tokens: None,
            session_id: (!opts.session_id.is_empty()).then(|| opts.session_id.clone()),
        };

        let compact_timeout = synth_timeout.min(Duration::from_secs(90));
        let t1 = std::time::Instant::now();
        let attempt2 = tokio::select! {
            r = tokio::time::timeout(compact_timeout, provider.complete_traced(&compact_req)) => {
                match r {
                    Ok(Ok((resp, meta))) => SynthAttemptOutcome::Ok(resp, meta),
                    Ok(Err(e)) => SynthAttemptOutcome::Err(e.to_string()),
                    Err(_) => SynthAttemptOutcome::TimedOut,
                }
            }
            _ = wait_cancelled(&mut cancel_rx) => SynthAttemptOutcome::Cancelled,
        };
        match attempt2 {
            SynthAttemptOutcome::Cancelled => return,
            SynthAttemptOutcome::Ok(resp, meta) => {
                let _ = ctx.storage.insert_llm_call_record(&NewLlmCallRecord {
                    task_id: (ctx.task_id > 0).then_some(ctx.task_id),
                    session_id: opts.session_id.clone(),
                    profile_id: meta.profile_id,
                    profile_name: meta.profile_name,
                    model: meta.model,
                    input_tokens: resp.usage.input_tokens,
                    output_tokens: resp.usage.output_tokens,
                    cache_read_tokens: resp.usage.cache_read_tokens,
                    latency_ms: t1.elapsed().as_millis() as i64,
                    status: "ok".into(),
                    error: String::new(),
                    req_json: String::new(),
                    resp_json: String::new(),
                });
                total_usage.input_tokens += resp.usage.input_tokens;
                total_usage.output_tokens += resp.usage.output_tokens;
                total_usage.cache_read_tokens += resp.usage.cache_read_tokens;
                let t = resp.message.text();
                if !t.trim().is_empty() {
                    *final_text = t;
                    synthesized = true;
                }
            }
            SynthAttemptOutcome::Err(err_msg) => {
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
                    latency_ms: t1.elapsed().as_millis() as i64,
                    status: "error".into(),
                    error: format!("compact synthesis error: {err_msg}"),
                    req_json: String::new(),
                    resp_json: String::new(),
                });
            }
            SynthAttemptOutcome::TimedOut => {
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
                    latency_ms: t1.elapsed().as_millis() as i64,
                    status: "error".into(),
                    error: format!("compact synthesis timed out after {}s", compact_timeout.as_secs()),
                    req_json: String::new(),
                    resp_json: String::new(),
                });
            }
        }
    }

    if !synthesized {
        let err_cnt = tool_traces.iter().filter(|t| t.is_error).count();
        let mut lines = vec![format!(
            "## 执行阶段汇总（{reason}）\n\n本次已完成 **{}** 项工具调用（{} 项异常），但最终汇总生成超时或返回为空。以下为最近实测结果摘要（完整入参与返回可展开上方执行过程查看）：",
            tool_traces.len(),
            err_cnt
        )];
        for tr in tool_traces.iter().rev().take(12).rev() {
            let preview_src = if tr.output_preview.trim().is_empty() {
                tr.input_preview.trim()
            } else {
                tr.output_preview.trim()
            };
            let snippet = truncate(preview_src, 320);
            let status_tag = if tr.is_error { "异常" } else { "完成" };
            lines.push(format!(
                "- **{}** [{} · {}ms]: {}",
                tr.tool, status_tag, tr.duration_ms, snippet
            ));
        }
        let clean_narration = last_tool_narration.trim();
        if !clean_narration.is_empty() {
            lines.push(format!(
                "\n> 中断前正在推进：{}",
                truncate(clean_narration, 180)
            ));
        }
        lines.push(
            "\n如需针对其中某一项继续深挖或重新汇总，可直接发送追问，无需重复已有步骤。"
                .to_string(),
        );
        *final_text = lines.join("\n");
    }
}

pub fn record_conv_step(
    events: Option<&tokio::sync::broadcast::Sender<ServerEvent>>,
    live_steps: Option<&Arc<std::sync::Mutex<Vec<LiveConvStep>>>>,
    conversation_id: Option<i64>,
    step: LiveConvStep,
) {
    let Some(conversation_id) = conversation_id else {
        return;
    };
    if step.phase != "thinking"
        && let Some(buf) = live_steps
        && let Ok(mut guard) = buf.lock()
    {
        let start_phase = match step.phase.as_str() {
            "tool_done" => Some("tool_start"),
            "handoff_done" => Some("handoff_start"),
            _ => None,
        };
        if let Some(target_start) = start_phase {
            let matched = if !step.call_id.is_empty() {
                guard
                    .iter()
                    .rposition(|s| s.phase == target_start && s.call_id == step.call_id)
            } else {
                None
            }
            .or_else(|| {
                if step.phase == "tool_done" {
                    guard.iter().rposition(|s| {
                        s.phase == target_start
                            && s.tool == step.tool
                            && s.turn == step.turn
                            && s.agent_key == step.agent_key
                    })
                } else {
                    None
                }
            });
            if let Some(pos) = matched {
                guard[pos] = step.clone();
            } else {
                guard.push(step.clone());
            }
        } else {
            guard.push(step.clone());
        }
        if guard.len() > 160 {
            let drain_n = guard.len() - 160;
            guard.drain(..drain_n);
        }
    }
    if let Some(bus) = events {
        let _ = bus.send(ServerEvent::ConversationStep {
            conversation_id,
            call_id: step.call_id,
            parent_call_id: step.parent_call_id,
            agent_key: step.agent_key,
            agent_name: step.agent_name,
            phase: step.phase,
            turn: step.turn,
            tool: step.tool,
            input_preview: step.input_preview,
            output_preview: step.output_preview,
            summary: step.summary,
            is_error: step.is_error,
            duration_ms: step.duration_ms,
            ts: step.ts,
        });
    }
}

fn emit_conv_step(ctx: &ToolContext, opts: &RunOptions, mut step: LiveConvStep) {
    if step.agent_key.is_empty() {
        step.agent_key = if ctx.agent_key.is_empty() {
            ctx.worker_name.clone()
        } else {
            ctx.agent_key.clone()
        };
    }
    if step.agent_name.is_empty() && !ctx.agent_name.is_empty() {
        step.agent_name = ctx.agent_name.clone();
    }
    if step.parent_call_id.is_empty() && !ctx.parent_span_id.is_empty() {
        step.parent_call_id = ctx.parent_span_id.clone();
    }
    record_conv_step(
        ctx.events.as_ref(),
        opts.live_steps.as_ref(),
        opts.conversation_id,
        step,
    );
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
    emit_activity_ext(
        ctx,
        kind,
        tool,
        is_error,
        summary,
        detail,
        input_tokens,
        output_tokens,
        cache_read_tokens,
        "",
        &ctx.parent_span_id,
        0,
        serde_json::Value::Null,
    );
}

#[allow(clippy::too_many_arguments)]
fn emit_activity_ext(
    ctx: &ToolContext,
    kind: &str,
    tool: &str,
    is_error: bool,
    summary: String,
    detail: &str,
    input_tokens: i64,
    output_tokens: i64,
    cache_read_tokens: i64,
    span_id: &str,
    parent_span_id: &str,
    duration_ms: u64,
    meta: serde_json::Value,
) {
    let eff_agent_key = if ctx.agent_key.is_empty() {
        ctx.worker_name.clone()
    } else {
        ctx.agent_key.clone()
    };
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
                span_id: span_id.to_string(),
                parent_span_id: parent_span_id.to_string(),
                agent_key: eff_agent_key.clone(),
                duration_ms,
                meta: meta.clone(),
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
            span_id: span_id.to_string(),
            parent_span_id: parent_span_id.to_string(),
            agent_key: eff_agent_key,
            duration_ms,
            meta,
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
            conversation_id: None,
            live_steps: None,
            delegation_depth: 0,
            agent_key: "worker".into(),
            agent_name: String::new(),
            parent_span_id: String::new(),
            active_call_id: Mutex::new(String::new()),
            last_child_traces: Mutex::new(Vec::new()),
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
            conversation_id: None,
            live_steps: None,
            delegation_depth: 0,
            agent_key: String::new(),
            agent_name: String::new(),
            parent_span_id: String::new(),
            active_call_id: Mutex::new(String::new()),
            last_child_traces: Mutex::new(Vec::new()),
            cancel_rx: c_rx.clone(),
        });

        let (steer_tx, steer_rx) = tokio::sync::mpsc::channel(4);
        steer_tx
            .send(SteerPayload {
                steer_id: "steer-unit-1".into(),
                message: "skip docs and inspect git .env commits".to_string(),
            })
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
            acts.iter().any(|a| a.kind == "steer_applied"
                && a.detail.contains("skip docs and inspect git .env commits")
                && a.meta["steer_id"] == "steer-unit-1"
                && a.meta["applied_turn"] == 1),
            "expected steer_applied with steer_id & applied_turn in activity table, got {acts:?}"
        );

        let mut saw_sse = false;
        while let Ok(ev) = ev_rx.try_recv() {
            if let ServerEvent::Activity {
                id,
                kind,
                node_id,
                detail_preview,
                meta,
                ..
            } = ev
                && kind == "steer_applied"
            {
                assert!(id.is_some());
                assert_eq!(node_id, Some(node.id));
                assert!(detail_preview.contains("skip docs"));
                assert_eq!(meta["steer_id"], "steer-unit-1");
                assert_eq!(meta["applied_turn"], 1);
                saw_sse = true;
            }
        }
        assert!(saw_sse, "expected ServerEvent::Activity(steer_applied)");

        drop(storage);
        let _ = std::fs::remove_dir_all(&dir);
    }

    struct InteractiveMockProvider {
        seen_tools_empty: Arc<Mutex<Vec<bool>>>,
        seen_prompts: Arc<Mutex<Vec<String>>>,
        turn: Arc<Mutex<usize>>,
        fixed_reply: &'static str,
    }

    impl LlmProvider for InteractiveMockProvider {
        fn complete<'a>(
            &'a self,
            req: &'a LlmRequest,
        ) -> BoxFuture<'a, Result<LlmResponse, LlmError>> {
            Box::pin(async move {
                self.seen_tools_empty.lock().unwrap().push(req.tools.is_empty());
                let prompt_dump = req
                    .messages
                    .iter()
                    .map(|m| m.text())
                    .collect::<Vec<_>>()
                    .join("\n---\n");
                self.seen_prompts.lock().unwrap().push(prompt_dump);

                let mut t = self.turn.lock().unwrap();
                *t += 1;
                if req.tools.is_empty() {
                    Ok(LlmResponse {
                        message: Message::assistant_text(self.fixed_reply),
                        usage: Usage {
                            input_tokens: 50,
                            output_tokens: 30,
                            cache_read_tokens: 0,
                        },
                        stop_reason: "stop".into(),
                    })
                } else {
                    Ok(LlmResponse {
                        message: Message {
                            role: Role::Assistant,
                            blocks: vec![
                                ContentBlock::Text {
                                    text: format!("正在执行第 {} 步核验", *t),
                                },
                                ContentBlock::ToolUse {
                                    id: format!("call_{}", *t),
                                    name: "todo_read".into(),
                                    input: serde_json::json!({}),
                                },
                            ],
                        },
                        usage: Usage {
                            input_tokens: 40,
                            output_tokens: 20,
                            cache_read_tokens: 0,
                        },
                        stop_reason: "tool_use".into(),
                    })
                }
            })
        }
    }

    #[tokio::test]
    async fn interactive_chat_synthesizes_result_without_tools_on_max_turns() {
        let dir = std::env::temp_dir().join(format!(
            "sg_interactive_max_turns_{}",
            std::time::SystemTime::now()
                .duration_since(std::time::UNIX_EPOCH)
                .unwrap()
                .as_nanos()
        ));
        std::fs::create_dir_all(&dir).unwrap();
        let storage = Arc::new(Storage::open(&dir, 4, 4).unwrap());
        let guard = Arc::new(GuardEngine::new(storage.clone(), None).unwrap());
        let procs = Arc::new(crate::process::ProcessSupervisor::new_fallback());
        let shells = Arc::new(crate::shell::ShellManager::with_processes(procs.clone()));
        let (_c_tx, c_rx) = watch::channel(false);
        let (ev_tx, mut ev_rx) = tokio::sync::broadcast::channel(64);
        let ctx = Arc::new(ToolContext {
            storage: storage.clone(),
            guard,
            shells,
            processes: procs,
            http_client: reqwest::Client::new(),
            task_id: 0,
            owner_node_id: None,
            worker_name: "dispatcher".into(),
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
            conversation_id: None,
            live_steps: None,
            delegation_depth: 0,
            agent_key: String::new(),
            agent_name: String::new(),
            parent_span_id: String::new(),
            active_call_id: Mutex::new(String::new()),
            last_child_traces: Mutex::new(Vec::new()),
            cancel_rx: c_rx.clone(),
        });

        let seen_tools_empty = Arc::new(Mutex::new(Vec::new()));
        let seen_prompts = Arc::new(Mutex::new(Vec::new()));
        let prov: DynProvider = Arc::new(InteractiveMockProvider {
            seen_tools_empty: seen_tools_empty.clone(),
            seen_prompts: seen_prompts.clone(),
            turn: Arc::new(Mutex::new(0)),
            fixed_reply: "实测结论：4 枚 Key 中 2 枚有效（Tier 2），限额分别为 $120/月。",
        });
        let tools = vec![
            ToolDef {
                name: "insert_assets".into(),
                description: "write assets".into(),
                parameters: serde_json::json!({"type":"object"}),
            },
            ToolDef {
                name: "todo_read".into(),
                description: "read todo".into(),
                parameters: serde_json::json!({"type":"object"}),
            },
        ];
        let live_steps = Arc::new(std::sync::Mutex::new(Vec::new()));
        let rep = run_agent_loop_with_messages(
            prov,
            "sys".into(),
            vec![Message::user("核实 key 可用性与限额")],
            tools,
            ctx,
            RunOptions {
                max_turns: 2,
                timeout: Duration::from_secs(30),
                session_id: "conv-77-dispatcher".into(),
                mode: RunMode::InteractiveChat,
                conversation_id: Some(77),
                live_steps: Some(live_steps.clone()),
                ..Default::default()
            },
            None,
            c_rx,
        )
        .await
        .unwrap();

        assert_eq!(
            rep.final_text,
            "实测结论：4 枚 Key 中 2 枚有效（Tier 2），限额分别为 $120/月。"
        );
        assert_eq!(rep.tool_traces.len(), 2);

        let flags = seen_tools_empty.lock().unwrap();
        assert_eq!(*flags, vec![false, false, true]);

        let prompts = seen_prompts.lock().unwrap();
        assert!(prompts.iter().all(|p| !p.contains("写回探索图") && !p.contains("预算收尾轮")));
        assert!(prompts.last().unwrap().contains("最终结论收口"));

        let mut phases = Vec::new();
        while let Ok(ev) = ev_rx.try_recv() {
            if let ServerEvent::ConversationStep {
                conversation_id,
                phase,
                ..
            } = ev
            {
                assert_eq!(conversation_id, 77);
                phases.push(phase);
            }
        }
        assert!(phases.contains(&"tool_start".to_string()));
        assert!(phases.contains(&"tool_done".to_string()));
        assert!(phases.contains(&"synthesizing".to_string()));

        let snap_phases: Vec<String> = live_steps
            .lock()
            .unwrap()
            .iter()
            .map(|s| s.phase.clone())
            .collect();
        assert!(snap_phases.contains(&"tool_done".to_string()));
        assert!(snap_phases.contains(&"synthesizing".to_string()));
        assert!(!snap_phases.contains(&"tool_start".to_string()));

        drop(storage);
        let _ = std::fs::remove_dir_all(&dir);
    }

    #[tokio::test]
    async fn interactive_chat_synthesizes_result_on_hard_loop_abort() {
        let dir = std::env::temp_dir().join(format!(
            "sg_interactive_loop_abort_{}",
            std::time::SystemTime::now()
                .duration_since(std::time::UNIX_EPOCH)
                .unwrap()
                .as_nanos()
        ));
        std::fs::create_dir_all(&dir).unwrap();
        let storage = Arc::new(Storage::open(&dir, 4, 4).unwrap());
        let guard = Arc::new(GuardEngine::new(storage.clone(), None).unwrap());
        let procs = Arc::new(crate::process::ProcessSupervisor::new_fallback());
        let shells = Arc::new(crate::shell::ShellManager::with_processes(procs.clone()));
        let (_c_tx, c_rx) = watch::channel(false);
        let ctx = Arc::new(ToolContext {
            storage: storage.clone(),
            guard,
            shells,
            processes: procs,
            http_client: reqwest::Client::new(),
            task_id: 0,
            owner_node_id: None,
            worker_name: "dispatcher".into(),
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
            conversation_id: None,
            live_steps: None,
            delegation_depth: 0,
            agent_key: String::new(),
            agent_name: String::new(),
            parent_span_id: String::new(),
            active_call_id: Mutex::new(String::new()),
            last_child_traces: Mutex::new(Vec::new()),
            cancel_rx: c_rx.clone(),
        });

        let seen_tools_empty = Arc::new(Mutex::new(Vec::new()));
        let seen_prompts = Arc::new(Mutex::new(Vec::new()));
        let prov: DynProvider = Arc::new(InteractiveMockProvider {
            seen_tools_empty: seen_tools_empty.clone(),
            seen_prompts: seen_prompts.clone(),
            turn: Arc::new(Mutex::new(0)),
            fixed_reply: "已停止重复探测，结论：仅首次查询结果为有效凭证。",
        });
        let tools = vec![ToolDef {
            name: "todo_read".into(),
            description: "read todo".into(),
            parameters: serde_json::json!({"type":"object"}),
        }];

        let rep = run_agent_loop_with_messages(
            prov,
            "sys".into(),
            vec![Message::user("检查目标")],
            tools,
            ctx,
            RunOptions {
                max_turns: 8,
                timeout: Duration::from_secs(30),
                session_id: "conv-88-dispatcher".into(),
                mode: RunMode::InteractiveChat,
                conversation_id: Some(88),
                ..Default::default()
            },
            None,
            c_rx,
        )
        .await
        .unwrap();

        assert_eq!(
            rep.final_text,
            "已停止重复探测，结论：仅首次查询结果为有效凭证。"
        );
        let flags = seen_tools_empty.lock().unwrap();
        assert!(flags.last().copied().unwrap_or(false));
        assert!(flags.len() < 8);
        let prompts = seen_prompts.lock().unwrap();
        assert!(prompts.last().unwrap().contains("陷入重复循环"));

        drop(storage);
        let _ = std::fs::remove_dir_all(&dir);
    }

    struct MockRetesterSettlementProvider {
        seen_tools: Arc<Mutex<Vec<Vec<String>>>>,
        seen_prompts: Arc<Mutex<Vec<String>>>,
        turn: Arc<Mutex<usize>>,
    }

    impl LlmProvider for MockRetesterSettlementProvider {
        fn complete<'a>(
            &'a self,
            req: &'a LlmRequest,
        ) -> BoxFuture<'a, Result<LlmResponse, LlmError>> {
            Box::pin(async move {
                let names: Vec<String> = req.tools.iter().map(|t| t.name.clone()).collect();
                self.seen_tools.lock().unwrap().push(names);
                if let Some(last) = req.messages.last() {
                    self.seen_prompts.lock().unwrap().push(last.text());
                }
                let mut t = self.turn.lock().unwrap();
                *t += 1;
                if *t == 1 {
                    Ok(LlmResponse {
                        message: Message {
                            role: Role::Assistant,
                            blocks: vec![ContentBlock::ToolUse {
                                id: "r1".into(),
                                name: "web_fetch".into(),
                                input: serde_json::json!({"url": "http://127.0.0.1:9/never"}),
                            }],
                        },
                        usage: Usage::default(),
                        stop_reason: "tool_use".into(),
                    })
                } else if *t == 2 {
                    Ok(LlmResponse {
                        message: Message {
                            role: Role::Assistant,
                            blocks: vec![
                                ContentBlock::ToolUse {
                                    id: "r_blocked".into(),
                                    name: "web_fetch".into(),
                                    input: serde_json::json!({"url": "http://127.0.0.1:9/more"}),
                                },
                                ContentBlock::ToolUse {
                                    id: "r_submit".into(),
                                    name: "submit_retest_verdict".into(),
                                    input: serde_json::json!({
                                        "verdict": "reproducible",
                                        "liveness": "live",
                                        "value_tier": "P1",
                                        "summary": "Live key verified with plaintext evidence",
                                        "evidence": {
                                            "secret_plain": "sk-proj-LivePlain99887766",
                                            "target": "https://api.openai.com/v1/me"
                                        }
                                    }),
                                },
                            ],
                        },
                        usage: Usage::default(),
                        stop_reason: "tool_use".into(),
                    })
                } else {
                    Ok(LlmResponse {
                        message: Message::assistant_text("retest settled"),
                        usage: Usage::default(),
                        stop_reason: "stop".into(),
                    })
                }
            })
        }
    }

    #[tokio::test]
    async fn retester_settlement_turns_allow_and_execute_submit_retest_verdict() {
        let dir = std::env::temp_dir().join(format!(
            "sg_retester_settle_{}",
            std::time::SystemTime::now()
                .duration_since(std::time::UNIX_EPOCH)
                .unwrap()
                .as_nanos()
        ));
        std::fs::create_dir_all(&dir).unwrap();
        let storage = Arc::new(Storage::open(&dir, 4, 4).unwrap());
        let finding = storage
            .create_finding(&safeguard_storage::exploration::NewFinding {
                task_id: None,
                node_id: None,
                asset_id: None,
                title: "Retest Finding".into(),
                severity: safeguard_core::exploration::Severity::Medium,
                vuln_type: "api_key_leak".into(),
                summary: "Summary".into(),
                evidence: serde_json::json!({}),
            })
            .unwrap();
        let rt = storage.create_finding_retest(finding.id, "verify").unwrap();
        let guard = Arc::new(GuardEngine::new(storage.clone(), None).unwrap());
        let procs = Arc::new(crate::process::ProcessSupervisor::new_fallback());
        let shells = Arc::new(crate::shell::ShellManager::with_processes(procs.clone()));
        let (_c_tx, c_rx) = watch::channel(false);
        let ctx = Arc::new(ToolContext {
            storage: storage.clone(),
            guard,
            shells,
            processes: procs,
            http_client: reqwest::Client::new(),
            task_id: 0,
            owner_node_id: None,
            worker_name: "retester".into(),
            data_dir: dir.clone(),
            proxy_addr: None,
            ca_pem_path: None,
            skill_dir: dir.join("skills"),
            todolist: Arc::new(Mutex::new(Vec::new())),
            planner_wake: Arc::new(tokio::sync::Notify::new()),
            enrich_tx: None,
            events: None,
            counters: Mutex::new(RunCounters::default()),
            retest_id: Some(rt.id),
            engine_ctrl: None,
            read_cache: None,
            token_opt: None,
            token_stats: None,
            verifier: None,
            conversation_id: None,
            live_steps: None,
            delegation_depth: 1,
            agent_key: "retester".into(),
            agent_name: String::new(),
            parent_span_id: String::new(),
            active_call_id: Mutex::new(String::new()),
            last_child_traces: Mutex::new(Vec::new()),
            cancel_rx: c_rx.clone(),
        });
        let seen_tools = Arc::new(Mutex::new(Vec::new()));
        let seen_prompts = Arc::new(Mutex::new(Vec::new()));
        let prov: DynProvider = Arc::new(MockRetesterSettlementProvider {
            seen_tools: seen_tools.clone(),
            seen_prompts: seen_prompts.clone(),
            turn: Arc::new(Mutex::new(0)),
        });

        let _rep = run_agent_loop_with_messages(
            prov,
            "sys".into(),
            vec![Message::user("verify")],
            crate::retester::retest_tool_defs(),
            ctx,
            RunOptions {
                max_turns: 1,
                timeout: Duration::from_secs(30),
                session_id: format!("retest-{}", rt.id),
                mode: RunMode::AutonomousWorker,
                ..Default::default()
            },
            None,
            c_rx,
        )
        .await
        .unwrap();

        let prompts = seen_prompts.lock().unwrap();
        assert!(prompts.iter().any(|p| p.contains("复测收尾轮")));
        let completed = storage
            .list_finding_retests(finding.id)
            .unwrap()
            .into_iter()
            .find(|r| r.id == rt.id)
            .unwrap();
        assert_eq!(completed.status, "completed");
        assert_eq!(completed.verdict, "reproducible");
        assert_eq!(completed.summary, "Live key verified with plaintext evidence");

        drop(storage);
        let _ = std::fs::remove_dir_all(&dir);
    }

    fn make_runner_test_ctx(
        tag: &str,
        conv_id: Option<i64>,
    ) -> (std::path::PathBuf, Arc<Storage>, Arc<ToolContext>, watch::Receiver<bool>) {
        let dir = std::env::temp_dir().join(format!(
            "sg_runner_{tag}_{}",
            std::time::SystemTime::now()
                .duration_since(std::time::UNIX_EPOCH)
                .unwrap()
                .as_nanos()
        ));
        std::fs::create_dir_all(&dir).unwrap();
        let storage = Arc::new(Storage::open(&dir, 4, 4).unwrap());
        let guard = Arc::new(GuardEngine::new(storage.clone(), None).unwrap());
        let procs = Arc::new(crate::process::ProcessSupervisor::new_fallback());
        let shells = Arc::new(crate::shell::ShellManager::with_processes(procs.clone()));
        let (_c_tx, c_rx) = watch::channel(false);
        let ctx = Arc::new(ToolContext {
            storage: storage.clone(),
            guard,
            shells,
            processes: procs,
            http_client: reqwest::Client::new(),
            task_id: 0,
            owner_node_id: None,
            worker_name: "dispatcher".into(),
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
            conversation_id: conv_id,
            live_steps: None,
            delegation_depth: 0,
            agent_key: String::new(),
            agent_name: String::new(),
            parent_span_id: String::new(),
            active_call_id: Mutex::new(String::new()),
            last_child_traces: Mutex::new(Vec::new()),
            cancel_rx: c_rx.clone(),
        });
        (dir, storage, ctx, c_rx)
    }

    #[test]
    fn deadline_credit_and_transition_detection_rules() {
        assert_eq!(
            compute_interactive_deadline_credit("delegate_parallel", true, Duration::from_secs(200)),
            Duration::ZERO
        );
        assert_eq!(
            compute_interactive_deadline_credit("delegate_parallel", false, Duration::from_secs(400)),
            Duration::from_secs(300)
        );
        assert_eq!(
            compute_interactive_deadline_credit("retest_finding", false, Duration::from_secs(164)),
            Duration::from_secs(164)
        );
        assert_eq!(
            compute_interactive_deadline_credit("Bash", false, Duration::from_secs(20)),
            Duration::ZERO
        );
        assert_eq!(
            compute_interactive_deadline_credit("Bash", false, Duration::from_secs(45)),
            Duration::from_secs(45)
        );
        assert_eq!(
            compute_interactive_deadline_credit("custom__matrix", false, Duration::from_secs(250)),
            Duration::from_secs(180)
        );
        assert_eq!(
            compute_interactive_deadline_credit("web_fetch", false, Duration::from_secs(50)),
            Duration::ZERO
        );

        assert!(is_premature_transition_reply(
            "权限边界已收敛。现在把战果收口：更新 #1153 终判、沉淀新发现、补一条可复用脚本。"
        ));
        assert!(is_premature_transition_reply(
            "池文件是单 key/行 格式，转换后跑矩阵（约 2.5 分钟）："
        ));
        assert!(!is_premature_transition_reply("无权限，实测 403。"));
        assert!(!is_premature_transition_reply(
            "## 结论：已全部实测\n\n| Key | 结果 |\n|---|---|\n| test | 403 |"
        ));
    }

    #[tokio::test]
    async fn interactive_synthesis_failure_never_leaks_stale_pre_tool_narration() {
        struct FailSynthMock {
            calls: Arc<Mutex<usize>>,
        }
        impl LlmProvider for FailSynthMock {
            fn complete<'a>(
                &'a self,
                req: &'a LlmRequest,
            ) -> BoxFuture<'a, Result<LlmResponse, LlmError>> {
                Box::pin(async move {
                    let mut c = self.calls.lock().unwrap();
                    *c += 1;
                    if !req.tools.is_empty() {
                        Ok(LlmResponse {
                            message: Message {
                                role: Role::Assistant,
                                blocks: vec![
                                    ContentBlock::Text {
                                        text: "权限边界已收敛。现在把战果收口：更新 #1153 终判、沉淀新发现、补一条可复用脚本。".into(),
                                    },
                                    ContentBlock::ToolUse {
                                        id: "c1".into(),
                                        name: "todo_read".into(),
                                        input: serde_json::json!({}),
                                    },
                                ],
                            },
                            usage: Usage {
                                input_tokens: 20,
                                output_tokens: 15,
                                cache_read_tokens: 0,
                            },
                            stop_reason: "tool_use".into(),
                        })
                    } else {
                        Err(LlmError::transport("synthetic synthesis failure"))
                    }
                })
            }
        }

        let (dir, storage, ctx, c_rx) = make_runner_test_ctx("fail_synth_leak", Some(9));
        let calls = Arc::new(Mutex::new(0));
        let prov: DynProvider = Arc::new(FailSynthMock {
            calls: calls.clone(),
        });
        let tools = vec![ToolDef {
            name: "todo_read".into(),
            description: "read".into(),
            parameters: serde_json::json!({"type":"object"}),
        }];

        let rep = run_agent_loop_with_messages(
            prov,
            "sys".into(),
            vec![Message::user("继续深挖")],
            tools,
            ctx,
            RunOptions {
                max_turns: 1,
                timeout: Duration::from_secs(30),
                session_id: "conv-9-dispatcher".into(),
                mode: RunMode::InteractiveChat,
                conversation_id: Some(9),
                ..Default::default()
            },
            None,
            c_rx,
        )
        .await
        .unwrap();

        assert_eq!(*calls.lock().unwrap(), 3);
        assert!(rep.final_text.starts_with("## 执行阶段汇总"));
        assert!(rep.final_text.contains("todo_read"));
        assert!(rep.final_text.contains("中断前正在推进："));
        assert!(!rep.final_text.starts_with("权限边界已收敛"));

        drop(storage);
        let _ = std::fs::remove_dir_all(&dir);
    }

    #[tokio::test]
    async fn interactive_synthesis_compact_retry_recovers_after_primary_failure() {
        struct CompactRetryMock {
            calls: Arc<Mutex<usize>>,
        }
        impl LlmProvider for CompactRetryMock {
            fn complete<'a>(
                &'a self,
                req: &'a LlmRequest,
            ) -> BoxFuture<'a, Result<LlmResponse, LlmError>> {
                Box::pin(async move {
                    let mut c = self.calls.lock().unwrap();
                    *c += 1;
                    if !req.tools.is_empty() {
                        Ok(LlmResponse {
                            message: Message {
                                role: Role::Assistant,
                                blocks: vec![
                                    ContentBlock::Text {
                                        text: "正在核验".into(),
                                    },
                                    ContentBlock::ToolUse {
                                        id: "c1".into(),
                                        name: "todo_read".into(),
                                        input: serde_json::json!({}),
                                    },
                                ],
                            },
                            usage: Usage {
                                input_tokens: 20,
                                output_tokens: 10,
                                cache_read_tokens: 0,
                            },
                            stop_reason: "tool_use".into(),
                        })
                    } else if *c == 2 {
                        Err(LlmError::transport("primary synthesis failed"))
                    } else {
                        assert_eq!(req.messages.len(), 1);
                        let p = req.messages[0].text();
                        assert!(p.contains("精简汇总兜底"));
                        assert!(p.contains("todo_read"));
                        assert!(p.contains("核查 #1153 终判"));
                        Ok(LlmResponse {
                            message: Message::assistant_text(
                                "最终汇总（紧凑恢复）：已完成核验，无可用活 key。",
                            ),
                            usage: Usage {
                                input_tokens: 30,
                                output_tokens: 20,
                                cache_read_tokens: 0,
                            },
                            stop_reason: "stop".into(),
                        })
                    }
                })
            }
        }

        let (dir, storage, ctx, c_rx) = make_runner_test_ctx("compact_retry", Some(10));
        let calls = Arc::new(Mutex::new(0));
        let prov: DynProvider = Arc::new(CompactRetryMock {
            calls: calls.clone(),
        });
        let tools = vec![ToolDef {
            name: "todo_read".into(),
            description: "read".into(),
            parameters: serde_json::json!({"type":"object"}),
        }];

        let rep = run_agent_loop_with_messages(
            prov,
            "sys".into(),
            vec![Message::user("核查 #1153 终判")],
            tools,
            ctx,
            RunOptions {
                max_turns: 1,
                timeout: Duration::from_secs(30),
                session_id: "conv-10-dispatcher".into(),
                mode: RunMode::InteractiveChat,
                conversation_id: Some(10),
                ..Default::default()
            },
            None,
            c_rx,
        )
        .await
        .unwrap();

        assert_eq!(*calls.lock().unwrap(), 3);
        assert_eq!(
            rep.final_text,
            "最终汇总（紧凑恢复）：已完成核验，无可用活 key。"
        );
        let recs = storage.list_llm_call_records(None, 20).unwrap();
        assert!(recs.iter().any(|r| r.status == "error" && r.error.contains("primary synthesis failed")));
        assert!(recs.iter().filter(|r| r.status == "ok").count() >= 2);

        drop(storage);
        let _ = std::fs::remove_dir_all(&dir);
    }

    #[tokio::test]
    async fn interactive_chat_auto_nudges_premature_transition_reply() {
        struct NudgeMock {
            first_reply: &'static str,
            second_reply: &'static str,
            seen_prompts: Arc<Mutex<Vec<String>>>,
        }
        impl LlmProvider for NudgeMock {
            fn complete<'a>(
                &'a self,
                req: &'a LlmRequest,
            ) -> BoxFuture<'a, Result<LlmResponse, LlmError>> {
                Box::pin(async move {
                    let last = req.messages.last().map(|m| m.text()).unwrap_or_default();
                    let mut seen = self.seen_prompts.lock().unwrap();
                    seen.push(last.clone());
                    let text = if seen.len() == 1 {
                        self.first_reply
                    } else {
                        assert!(last.contains("自动续执行"));
                        self.second_reply
                    };
                    Ok(LlmResponse {
                        message: Message::assistant_text(text),
                        usage: Usage {
                            input_tokens: 15,
                            output_tokens: 15,
                            cache_read_tokens: 0,
                        },
                        stop_reason: "stop".into(),
                    })
                })
            }
        }

        // Case 1: premature transition reply gets auto-nudged and completed in same run
        let (dir1, storage1, ctx1, c_rx1) = make_runner_test_ctx("auto_nudge_yes", Some(11));
        let seen1 = Arc::new(Mutex::new(Vec::new()));
        let prov1: DynProvider = Arc::new(NudgeMock {
            first_reply: "权限边界已收敛。现在把战果收口：",
            second_reply: "## 终判结论：已完成全部核验并落库。",
            seen_prompts: seen1.clone(),
        });
        let rep1 = run_agent_loop_with_messages(
            prov1,
            "sys".into(),
            vec![Message::user("继续")],
            vec![],
            ctx1,
            RunOptions {
                max_turns: 6,
                timeout: Duration::from_secs(120),
                session_id: "conv-11-dispatcher".into(),
                mode: RunMode::InteractiveChat,
                conversation_id: Some(11),
                ..Default::default()
            },
            None,
            c_rx1,
        )
        .await
        .unwrap();
        assert_eq!(seen1.lock().unwrap().len(), 2);
        assert_eq!(rep1.final_text, "## 终判结论：已完成全部核验并落库。");
        drop(storage1);
        let _ = std::fs::remove_dir_all(&dir1);

        // Case 2: short concrete final reply completes cleanly in 1 turn without nudging
        let (dir2, storage2, ctx2, c_rx2) = make_runner_test_ctx("auto_nudge_no", Some(12));
        let seen2 = Arc::new(Mutex::new(Vec::new()));
        let prov2: DynProvider = Arc::new(NudgeMock {
            first_reply: "无权限，实测 403。",
            second_reply: "should not run",
            seen_prompts: seen2.clone(),
        });
        let rep2 = run_agent_loop_with_messages(
            prov2,
            "sys".into(),
            vec![Message::user("能不能开新部署")],
            vec![],
            ctx2,
            RunOptions {
                max_turns: 6,
                timeout: Duration::from_secs(120),
                session_id: "conv-12-dispatcher".into(),
                mode: RunMode::InteractiveChat,
                conversation_id: Some(12),
                ..Default::default()
            },
            None,
            c_rx2,
        )
        .await
        .unwrap();
        assert_eq!(seen2.lock().unwrap().len(), 1);
        assert_eq!(rep2.final_text, "无权限，实测 403。");
        drop(storage2);
        let _ = std::fs::remove_dir_all(&dir2);
    }

    #[tokio::test]
    async fn in_turn_transient_llm_error_retries_without_losing_messages() {
        struct Transient502Mock {
            calls: Arc<Mutex<usize>>,
        }
        impl LlmProvider for Transient502Mock {
            fn complete<'a>(
                &'a self,
                _req: &'a LlmRequest,
            ) -> BoxFuture<'a, Result<LlmResponse, LlmError>> {
                Box::pin(async move {
                    let mut c = self.calls.lock().unwrap();
                    *c += 1;
                    if *c <= 2 {
                        return Err(LlmError::http(502, "bad gateway"));
                    }
                    Ok(LlmResponse {
                        message: Message::assistant_text("recovered_after_502"),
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

        let (dir, storage, ctx, c_rx) = make_runner_test_ctx("in_turn_502_retry", None);
        let calls = Arc::new(Mutex::new(0));
        let prov: DynProvider = Arc::new(Transient502Mock {
            calls: calls.clone(),
        });

        let rep = run_agent_loop(
            prov,
            "sys".into(),
            "hello".into(),
            vec![],
            ctx,
            RunOptions {
                max_turns: 2,
                timeout: Duration::from_secs(10),
                session_id: "sess-502".into(),
                ..Default::default()
            },
            None,
            c_rx,
        )
        .await
        .unwrap();

        assert_eq!(*calls.lock().unwrap(), 3);
        assert_eq!(rep.final_text, "recovered_after_502");
        drop(storage);
        let _ = std::fs::remove_dir_all(&dir);
    }
}
