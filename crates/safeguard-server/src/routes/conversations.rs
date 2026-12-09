use std::sync::atomic::{AtomicBool, Ordering};
use std::sync::{Arc, Mutex};
use std::time::{SystemTime, UNIX_EPOCH};

use axum::Json;
use axum::extract::{Path, Query, State};
use axum::http::StatusCode;
use axum::response::IntoResponse;
use dashmap::DashMap;
use safeguard_agent::runner::LiveConvStep;
use safeguard_agent::workspace::{task_workspace_root, write_file as ws_write_file};
use safeguard_core::asset::AssetFilter;
use safeguard_core::exploration::ServerEvent;
use safeguard_storage::Storage;
use safeguard_storage::orchestration_ext::{Conversation, ConversationMessage};
use serde::Deserialize;
use serde_json::{Value, json};
use tokio::sync::{Notify, oneshot, watch};

use crate::routes::ApiError;
use crate::state::{
    ActiveConversationRun, ActiveConversationRunSnapshot, AppState,
    CONV_SHUTDOWN_INTERRUPTED_PREFIX, build_shutdown_interrupted_reply, live_steps_to_tool_traces,
    next_conv_run_id,
};

#[derive(Deserialize, Default)]
pub struct CreateConversationReq {
    #[serde(default)]
    pub title: String,
    pub profile_id: Option<i64>,
    pub task_id: Option<i64>,
    #[serde(default)]
    pub source_report_id: Option<i64>,
    pub agent_key: Option<String>,
    #[serde(default)]
    pub finding_ids: Vec<i64>,
}

#[derive(Deserialize, Default)]
pub struct UpdateConversationReq {
    pub title: Option<String>,
    pub profile_id: Option<Option<i64>>,
    pub agent_key: Option<String>,
    pub finding_ids: Option<Vec<i64>>,
    pub archived: Option<bool>,
}

#[derive(Deserialize, Default)]
pub struct ListConversationsQuery {
    pub agent_key: Option<String>,
    pub task_id: Option<i64>,
    pub global_only: Option<bool>,
    pub archived: Option<bool>,
    pub limit: Option<usize>,
}

#[derive(Deserialize, Default)]
pub struct MessagesQuery {
    pub limit: Option<usize>,
}

#[derive(Deserialize, Default)]
pub struct EnsureTaskConvReq {
    pub agent_key: Option<String>,
}

#[derive(Deserialize)]
pub struct SendMessageReq {
    pub content: String,
    #[serde(default, rename = "async")]
    pub async_run: bool,
}

#[derive(Deserialize, Default)]
pub struct RetryConversationReq {
    #[serde(default, rename = "async")]
    pub async_run: Option<bool>,
}

#[derive(Deserialize)]
pub struct RollbackConversationReq {
    pub message_id: i64,
    #[serde(default)]
    pub inclusive: bool,
}

struct ConvRunGuard {
    runs: Arc<DashMap<i64, ActiveConversationRun>>,
    conv_id: i64,
    run_id: u64,
    done_notify: Arc<Notify>,
}

impl Drop for ConvRunGuard {
    fn drop(&mut self) {
        self.runs
            .remove_if(&self.conv_id, |_, v| v.run_id == self.run_id);
        self.done_notify.notify_waiters();
    }
}

struct ReservedConvRun {
    guard: ConvRunGuard,
    snapshot: ActiveConversationRunSnapshot,
    cancel_rx: watch::Receiver<bool>,
    steps: Arc<Mutex<Vec<LiveConvStep>>>,
    shutdown_interrupted: Arc<AtomicBool>,
    persisted: Arc<AtomicBool>,
    started_at: i64,
}

fn reserve_conv_run(
    state: &AppState,
    conv: &Conversation,
    agent_key: &str,
    user_content: &str,
) -> Result<ReservedConvRun, axum::response::Response> {
    use dashmap::mapref::entry::Entry;

    let run_id = next_conv_run_id();
    let started_at = now_millis();
    let (cancel_tx, cancel_rx) = watch::channel(false);
    let steps = Arc::new(Mutex::new(Vec::<LiveConvStep>::new()));
    let shutdown_interrupted = Arc::new(AtomicBool::new(false));
    let persisted = Arc::new(AtomicBool::new(false));
    let done_notify = Arc::new(Notify::new());

    let run_entry = ActiveConversationRun {
        run_id,
        conversation_id: conv.id,
        task_id: conv.task_id,
        agent_key: agent_key.to_string(),
        started_at,
        user_content: user_content.to_string(),
        steps: steps.clone(),
        cancel_tx,
        shutdown_interrupted: shutdown_interrupted.clone(),
        persisted: persisted.clone(),
        done_notify: done_notify.clone(),
    };
    let snapshot = run_entry.snapshot();

    match state.conv_runs.entry(conv.id) {
        Entry::Occupied(_) => {
            return Err(ApiError::new(
                StatusCode::CONFLICT,
                "当前会话仍在执行中，请等待本轮完成或先点击停止",
            )
            .into_response());
        }
        Entry::Vacant(v) => {
            v.insert(run_entry);
        }
    }

    Ok(ReservedConvRun {
        guard: ConvRunGuard {
            runs: state.conv_runs.clone(),
            conv_id: conv.id,
            run_id,
            done_notify,
        },
        snapshot,
        cancel_rx,
        steps,
        shutdown_interrupted,
        persisted,
        started_at,
    })
}

type ConvRunDoneTx = oneshot::Sender<Result<(ConversationMessage, Vec<Value>), ApiError>>;

fn spawn_conversation_run(
    state: AppState,
    conv: Conversation,
    agent_key: String,
    history: Vec<ConversationMessage>,
    reserved: ReservedConvRun,
    done_tx: Option<ConvRunDoneTx>,
) {
    tokio::spawn(async move {
        let ReservedConvRun {
            guard,
            cancel_rx,
            steps,
            shutdown_interrupted,
            persisted,
            started_at,
            ..
        } = reserved;
        let id = conv.id;
        let run_res = state
            .engine
            .chat_with_agent_with_control(
                &agent_key,
                id,
                conv.profile_id,
                conv.task_id,
                &history,
                cancel_rx,
                Some(steps.clone()),
            )
            .await;

        // If shutdown fallback or rollback/delete already claimed this run, avoid duplicate writes or stale events.
        if persisted.swap(true, Ordering::AcqRel) {
            drop(guard);
            return;
        }
        let was_shutdown = shutdown_interrupted.load(Ordering::Acquire);

        match run_res {
            Ok((mut reply, traces)) => {
                let mut tc_vals: Vec<Value> = traces
                    .into_iter()
                    .filter_map(|t| serde_json::to_value(t).ok())
                    .collect();
                if was_shutdown {
                    let live = steps.lock().map(|g| g.clone()).unwrap_or_default();
                    if tc_vals.is_empty() {
                        tc_vals = live_steps_to_tool_traces(&live);
                    }
                    reply = build_shutdown_interrupted_reply(
                        started_at,
                        &live,
                        tc_vals.len(),
                        &reply,
                    );
                }
                match state.storage.append_conversation_message_with_tools(
                    id,
                    "assistant",
                    &reply,
                    &tc_vals,
                ) {
                    Ok(assistant_msg) => {
                        // Clear active run BEFORE broadcasting ConversationReply so any follow-up GET sees active_run = null.
                        drop(guard);
                        let _ = state.events.send(ServerEvent::ConversationReply {
                            conversation_id: id,
                            task_id: conv.task_id,
                            message_id: assistant_msg.id,
                            ts: assistant_msg.created_at,
                        });
                        if let Some(tx) = done_tx {
                            let _ = tx.send(Ok((assistant_msg, tc_vals)));
                        }
                    }
                    Err(e) => {
                        drop(guard);
                        let msg = e.to_string();
                        let _ = state.events.send(ServerEvent::ConversationError {
                            conversation_id: id,
                            task_id: conv.task_id,
                            error: msg,
                            ts: Storage::now_ts(),
                        });
                        if let Some(tx) = done_tx {
                            let _ = tx.send(Err(ApiError::from(e)));
                        }
                    }
                }
            }
            Err(e) => {
                if was_shutdown {
                    let live = steps.lock().map(|g| g.clone()).unwrap_or_default();
                    let tc_vals = live_steps_to_tool_traces(&live);
                    let reply = build_shutdown_interrupted_reply(
                        started_at,
                        &live,
                        tc_vals.len(),
                        "",
                    );
                    if let Ok(assistant_msg) = state.storage.append_conversation_message_with_tools(
                        id,
                        "assistant",
                        &reply,
                        &tc_vals,
                    ) {
                        drop(guard);
                        let _ = state.events.send(ServerEvent::ConversationReply {
                            conversation_id: id,
                            task_id: conv.task_id,
                            message_id: assistant_msg.id,
                            ts: assistant_msg.created_at,
                        });
                        if let Some(tx) = done_tx {
                            let _ = tx.send(Ok((assistant_msg, tc_vals)));
                        }
                        return;
                    }
                }
                drop(guard);
                let _ = state.events.send(ServerEvent::ConversationError {
                    conversation_id: id,
                    task_id: conv.task_id,
                    error: e.clone(),
                    ts: Storage::now_ts(),
                });
                if let Some(tx) = done_tx {
                    let _ = tx.send(Err(ApiError::new(StatusCode::BAD_GATEWAY, e)));
                }
            }
        }
    });
}

fn now_millis() -> i64 {
    SystemTime::now()
        .duration_since(UNIX_EPOCH)
        .map(|d| d.as_millis() as i64)
        .unwrap_or(0)
}

#[derive(Deserialize)]
pub struct MentionsQuery {
    #[serde(default)]
    pub q: String,
    pub limit: Option<usize>,
}

#[derive(Deserialize)]
pub struct UploadReq {
    pub task_id: i64,
    pub filename: String,
    pub content: String,
}

pub async fn list_conversations(
    State(state): State<AppState>,
    Query(q): Query<ListConversationsQuery>,
) -> impl IntoResponse {
    let storage = state.storage.clone();
    let agent_key = q.agent_key;
    let task_id = q.task_id;
    let global_only = q.global_only.unwrap_or(false);
    let archived = q.archived;
    let lim = q.limit.unwrap_or(200).clamp(1, 500);
    match tokio::task::spawn_blocking(move || {
        storage.list_conversations_scoped_ex(agent_key.as_deref(), task_id, global_only, archived)
    })
    .await
    {
        Ok(Ok(mut items)) => {
            items.truncate(lim);
            Json(json!({ "items": items })).into_response()
        }
        Ok(Err(e)) => ApiError::from(e).into_response(),
        Err(e) => ApiError::internal(e.to_string()).into_response(),
    }
}

pub async fn ensure_task_conversation(
    State(state): State<AppState>,
    Path(task_id): Path<i64>,
    body: Option<Json<EnsureTaskConvReq>>,
) -> impl IntoResponse {
    let req_ak = body
        .as_ref()
        .and_then(|b| b.agent_key.as_deref())
        .map(str::trim)
        .filter(|s| !s.is_empty())
        .map(str::to_string);
    let storage = state.storage.clone();
    let res = tokio::task::spawn_blocking(move || {
        let task = storage
            .get_task(task_id)
            .map_err(ApiError::from)?
            .ok_or_else(|| ApiError::not_found(format!("task {task_id} not found")))?;
        let default_ak = req_ak.as_deref().unwrap_or("dispatcher");
        let mut conv = storage
            .get_or_create_task_conversation(
                task_id,
                &format!("任务 #{} · {}", task.id, task.title),
                default_ak,
            )
            .map_err(ApiError::from)?;
        if let Some(ref ak) = req_ak
            && conv.agent_key != *ak
        {
            let _ = storage.update_conversation_full(conv.id, None, None, Some(ak));
            if let Ok(Some(updated)) = storage.get_conversation(conv.id) {
                conv = updated;
            }
        }
        let mut messages = storage
            .list_conversation_messages(conv.id)
            .unwrap_or_default();
        if messages.len() > 500 {
            let drain_n = messages.len() - 500;
            messages.drain(..drain_n);
        }
        Ok::<_, ApiError>((conv, messages))
    })
    .await;
    match res {
        Ok(Ok((conv, messages))) => {
            let active_run = state.active_conv_run_snapshot(conv.id);
            Json(json!({
                "conversation": conv,
                "messages": messages,
                "active_run": active_run,
            }))
            .into_response()
        }
        Ok(Err(e)) => e.into_response(),
        Err(e) => ApiError::internal(e.to_string()).into_response(),
    }
}

pub async fn create_conversation(
    State(state): State<AppState>,
    Json(req): Json<CreateConversationReq>,
) -> impl IntoResponse {
    let agent_key = req
        .agent_key
        .as_deref()
        .map(str::trim)
        .filter(|s| !s.is_empty())
        .unwrap_or("dispatcher");
    let mut finding_ids: Vec<i64> = Vec::new();
    for fid in req.finding_ids {
        if fid > 0 && !finding_ids.contains(&fid) {
            finding_ids.push(fid);
        }
    }
    let mut eff_title = req.title.trim().to_string();
    if eff_title.is_empty() && !finding_ids.is_empty() {
        if finding_ids.len() == 1 {
            if let Ok(Some(f)) = state.storage.get_finding(finding_ids[0]) {
                let short_title: String = f.title.chars().take(30).collect();
                eff_title = format!("战果会话 · #{} {}", f.id, short_title);
            } else {
                eff_title = format!("战果会话 · #{}", finding_ids[0]);
            }
        } else {
            eff_title = format!("战果专项 · {} 条精选战果", finding_ids.len());
        }
    }
    match state.storage.create_conversation_with_context(
        &eff_title,
        req.profile_id,
        req.task_id,
        agent_key,
        &finding_ids,
        req.source_report_id,
    ) {
        Ok(conv) => (StatusCode::CREATED, Json(conv)).into_response(),
        Err(e) => ApiError::bad_request(e.to_string()).into_response(),
    }
}

pub async fn update_conversation(
    State(state): State<AppState>,
    Path(id): Path<i64>,
    Json(req): Json<UpdateConversationReq>,
) -> impl IntoResponse {
    let has_meta = req.title.is_some() || req.profile_id.is_some() || req.agent_key.is_some();
    if has_meta {
        match state.storage.update_conversation_full(
            id,
            req.title.as_deref(),
            req.profile_id,
            req.agent_key.as_deref(),
        ) {
            Ok(true) => {}
            Ok(false) => return ApiError::not_found("conversation not found").into_response(),
            Err(e) => return ApiError::bad_request(e.to_string()).into_response(),
        }
    }
    if let Some(ref fids) = req.finding_ids {
        match state.storage.update_conversation_findings(id, fids) {
            Ok(true) => {}
            Ok(false) => return ApiError::not_found("conversation not found").into_response(),
            Err(e) => return ApiError::bad_request(e.to_string()).into_response(),
        }
    }
    if let Some(arch) = req.archived {
        match state.storage.set_conversation_archived(id, arch) {
            Ok(true) => {}
            Ok(false) => return ApiError::not_found("conversation not found").into_response(),
            Err(e) => return ApiError::bad_request(e.to_string()).into_response(),
        }
    }
    match state.storage.get_conversation(id) {
        Ok(Some(conv)) => Json(json!({ "ok": true, "conversation": conv })).into_response(),
        Ok(None) => ApiError::not_found("conversation not found").into_response(),
        Err(e) => ApiError::from(e).into_response(),
    }
}

pub async fn delete_conversation(
    State(state): State<AppState>,
    Path(id): Path<i64>,
) -> impl IntoResponse {
    if let Some((_, run)) = state.conv_runs.remove(&id) {
        run.persisted.store(true, Ordering::Release);
        let _ = run.cancel_tx.send(true);
        run.done_notify.notify_waiters();
    }
    match state.storage.delete_conversation(id) {
        Ok(true) => Json(json!({ "ok": true })).into_response(),
        Ok(false) => ApiError::not_found("conversation not found").into_response(),
        Err(e) => ApiError::from(e).into_response(),
    }
}

pub async fn list_conversation_messages(
    State(state): State<AppState>,
    Path(id): Path<i64>,
    Query(q): Query<MessagesQuery>,
) -> impl IntoResponse {
    let lim = q.limit.unwrap_or(500).clamp(1, 2000);
    match state.storage.get_conversation(id) {
        Ok(Some(_)) => match state.storage.list_conversation_messages(id) {
            Ok(mut items) => {
                if items.len() > lim {
                    let drain_n = items.len() - lim;
                    items.drain(..drain_n);
                }
                let active_run = state.active_conv_run_snapshot(id);
                Json(json!({ "items": items, "active_run": active_run })).into_response()
            }
            Err(e) => ApiError::from(e).into_response(),
        },
        Ok(None) => ApiError::not_found("conversation not found").into_response(),
        Err(e) => ApiError::from(e).into_response(),
    }
}

pub async fn send_conversation_message(
    State(state): State<AppState>,
    Path(id): Path<i64>,
    Json(req): Json<SendMessageReq>,
) -> impl IntoResponse {
    let content = req.content.trim().to_string();
    if content.is_empty() {
        return ApiError::bad_request("message content cannot be empty").into_response();
    }
    let conv = match state.storage.get_conversation(id) {
        Ok(Some(c)) => c,
        Ok(None) => return ApiError::not_found("conversation not found").into_response(),
        Err(e) => return ApiError::from(e).into_response(),
    };
    if state.engine.provider_for_profile(conv.profile_id).is_none() {
        return ApiError::bad_request("未配置可用的 LLM 模型配置").into_response();
    }

    let agent_key = if conv.agent_key.trim().is_empty() {
        "dispatcher".to_string()
    } else {
        conv.agent_key.trim().to_string()
    };

    let reserved = match reserve_conv_run(&state, &conv, &agent_key, &content) {
        Ok(r) => r,
        Err(resp) => return resp,
    };
    let snapshot = reserved.snapshot.clone();

    let user_msg = match state.storage.append_conversation_message(id, "user", &content) {
        Ok(m) => m,
        Err(e) => return ApiError::from(e).into_response(),
    };

    let history = state
        .storage
        .list_conversation_messages(id)
        .unwrap_or_default();

    let (done_tx, done_rx) = if req.async_run {
        (None, None)
    } else {
        let (tx, rx) = oneshot::channel();
        (Some(tx), Some(rx))
    };

    spawn_conversation_run(state.clone(), conv, agent_key, history, reserved, done_tx);

    if let Some(rx) = done_rx {
        match rx.await {
            Ok(Ok((assistant_msg, tc_vals))) => Json(json!({
                "user_message": user_msg,
                "assistant_message": assistant_msg,
                "tool_calls": tc_vals,
            }))
            .into_response(),
            Ok(Err(err)) => err.into_response(),
            Err(_) => ApiError::internal("conversation task interrupted").into_response(),
        }
    } else {
        (
            StatusCode::ACCEPTED,
            Json(json!({
                "accepted": true,
                "user_message": user_msg,
                "active_run": snapshot,
            })),
        )
            .into_response()
    }
}

pub async fn retry_conversation_run(
    State(state): State<AppState>,
    Path(id): Path<i64>,
    body: Option<Json<RetryConversationReq>>,
) -> impl IntoResponse {
    let conv = match state.storage.get_conversation(id) {
        Ok(Some(c)) => c,
        Ok(None) => return ApiError::not_found("conversation not found").into_response(),
        Err(e) => return ApiError::from(e).into_response(),
    };
    if state.engine.provider_for_profile(conv.profile_id).is_none() {
        return ApiError::bad_request("未配置可用的 LLM 模型配置").into_response();
    }

    let mut history = match state.storage.list_conversation_messages(id) {
        Ok(msgs) => msgs,
        Err(e) => return ApiError::from(e).into_response(),
    };
    let Some(last) = history.last().cloned() else {
        return ApiError::bad_request("当前会话没有可重试的消息").into_response();
    };

    enum RetryMode {
        OrphanUser(ConversationMessage),
        ResumeInterrupted,
    }
    let (mode, user_content) = if last.role == "user" {
        let content = last.content.clone();
        (RetryMode::OrphanUser(last), content)
    } else if last.role == "assistant"
        && last
            .content
            .trim_start()
            .starts_with(CONV_SHUTDOWN_INTERRUPTED_PREFIX)
    {
        (
            RetryMode::ResumeInterrupted,
            "继续完成上一轮因服务重启中断的任务，优先基于已记录进展直接收敛并给出完整结果。"
                .to_string(),
        )
    } else {
        return ApiError::bad_request("当前会话最后一条消息已完成回复，无需重试").into_response();
    };

    let agent_key = if conv.agent_key.trim().is_empty() {
        "dispatcher".to_string()
    } else {
        conv.agent_key.trim().to_string()
    };

    let reserved = match reserve_conv_run(&state, &conv, &agent_key, &user_content) {
        Ok(r) => r,
        Err(resp) => return resp,
    };
    let snapshot = reserved.snapshot.clone();

    let (user_msg, appended_user_msg) = match mode {
        RetryMode::OrphanUser(existing) => (existing, None),
        RetryMode::ResumeInterrupted => {
            match state
                .storage
                .append_conversation_message(id, "user", &user_content)
            {
                Ok(new_user) => {
                    history.push(new_user.clone());
                    (new_user.clone(), Some(new_user))
                }
                Err(e) => return ApiError::from(e).into_response(),
            }
        }
    };

    let async_run = body.as_ref().and_then(|b| b.async_run).unwrap_or(true);
    let (done_tx, done_rx) = if async_run {
        (None, None)
    } else {
        let (tx, rx) = oneshot::channel();
        (Some(tx), Some(rx))
    };

    spawn_conversation_run(state.clone(), conv, agent_key, history, reserved, done_tx);

    if let Some(rx) = done_rx {
        match rx.await {
            Ok(Ok((assistant_msg, tc_vals))) => Json(json!({
                "user_message": user_msg,
                "appended_user_message": appended_user_msg,
                "assistant_message": assistant_msg,
                "tool_calls": tc_vals,
            }))
            .into_response(),
            Ok(Err(err)) => err.into_response(),
            Err(_) => ApiError::internal("conversation task interrupted").into_response(),
        }
    } else {
        (
            StatusCode::ACCEPTED,
            Json(json!({
                "accepted": true,
                "user_message": user_msg,
                "appended_user_message": appended_user_msg,
                "active_run": snapshot,
            })),
        )
            .into_response()
    }
}

pub async fn rollback_conversation(
    State(state): State<AppState>,
    Path(id): Path<i64>,
    Json(req): Json<RollbackConversationReq>,
) -> impl IntoResponse {
    if req.message_id <= 0 {
        return ApiError::bad_request("invalid message_id").into_response();
    }
    let conv = match state.storage.get_conversation(id) {
        Ok(Some(c)) => c,
        Ok(None) => return ApiError::not_found("conversation not found").into_response(),
        Err(e) => return ApiError::from(e).into_response(),
    };
    let mut cancelled_active_run = false;
    if let Some((_, run)) = state.conv_runs.remove(&id) {
        run.persisted.store(true, Ordering::Release);
        let _ = run.cancel_tx.send(true);
        run.done_notify.notify_waiters();
        cancelled_active_run = true;
    }

    let storage = state.storage.clone();
    let msg_id = req.message_id;
    let inclusive = req.inclusive;
    match tokio::task::spawn_blocking(move || {
        storage.rollback_conversation_messages(id, msg_id, inclusive)
    })
    .await
    {
        Ok(Ok(Some((deleted_count, target_msg, remaining)))) => {
            let last_id = remaining.last().map(|m| m.id).unwrap_or(0);
            let _ = state.events.send(ServerEvent::ConversationReply {
                conversation_id: id,
                task_id: conv.task_id,
                message_id: last_id,
                ts: Storage::now_ts(),
            });
            Json(json!({
                "ok": true,
                "deleted_count": deleted_count,
                "cancelled_active_run": cancelled_active_run,
                "withdrawn_message": if inclusive {
                    Some(target_msg)
                } else {
                    None::<ConversationMessage>
                },
                "messages": remaining,
            }))
            .into_response()
        }
        Ok(Ok(None)) => ApiError::not_found("message not found in conversation").into_response(),
        Ok(Err(e)) => ApiError::from(e).into_response(),
        Err(e) => ApiError::internal(e.to_string()).into_response(),
    }
}

pub async fn stop_conversation_run(
    State(state): State<AppState>,
    Path(id): Path<i64>,
) -> impl IntoResponse {
    let stopped = if let Some(entry) = state.conv_runs.get(&id) {
        let _ = entry.value().cancel_tx.send(true);
        true
    } else {
        false
    };
    Json(json!({ "stopped": stopped }))
}

pub async fn sync_conversation_briefing(
    State(state): State<AppState>,
    Path(id): Path<i64>,
) -> impl IntoResponse {
    match state.engine.sync_conversation_briefing(id).await {
        Ok((traces, report_opt, message_id)) => {
            state.invalidate_summary_cache();
            if let Some(ref rpt) = report_opt {
                let _ = state.events.send(ServerEvent::ReportGenerated {
                    report_id: rpt.id,
                    task_id: rpt.task_id,
                    title: rpt.title.clone(),
                    ts: Storage::now_ts(),
                });
            }
            if let Some(mid) = message_id {
                let task_id = state
                    .storage
                    .get_conversation(id)
                    .ok()
                    .flatten()
                    .and_then(|c| c.task_id);
                let _ = state.events.send(ServerEvent::ConversationReply {
                    conversation_id: id,
                    task_id,
                    message_id: mid,
                    ts: Storage::now_ts(),
                });
            }
            Json(json!({
                "ok": true,
                "message_id": message_id,
                "traces": traces,
                "report": report_opt,
            }))
            .into_response()
        }
        Err(e) => ApiError::bad_request(e).into_response(),
    }
}

pub async fn chat_mentions(
    State(state): State<AppState>,
    Query(q): Query<MentionsQuery>,
) -> impl IntoResponse {
    let needle = q.q.trim().to_ascii_lowercase();
    let cap = q.limit.unwrap_or(20).clamp(1, 50);
    let mut out: Vec<Value> = Vec::new();

    if let Ok(mut agents) = state.storage.list_agents() {
        agents.retain(|a| a.enabled);
        agents.sort_by(|a, b| a.key.cmp(&b.key));
        for (idx, a) in agents.into_iter().enumerate() {
            if out.len() >= cap {
                break;
            }
            if needle.is_empty()
                || a.key.to_ascii_lowercase().contains(&needle)
                || a.name.to_ascii_lowercase().contains(&needle)
                || a.role.to_ascii_lowercase().contains(&needle)
            {
                out.push(json!({
                    "kind": "agent",
                    "id": idx + 1,
                    "label": format!("@{}", a.key),
                    "detail": format!("{} · {}", a.name, a.role),
                }));
            }
        }
    }

    if let Ok(tasks) = state.storage.list_tasks() {
        for t in tasks {
            if out.len() >= cap {
                break;
            }
            if needle.is_empty()
                || t.title.to_ascii_lowercase().contains(&needle)
                || t.goal.to_ascii_lowercase().contains(&needle)
            {
                out.push(json!({
                    "kind": "task",
                    "id": t.id,
                    "label": format!("#task-{} {}", t.id, t.title),
                    "detail": t.status,
                }));
            }
        }
    }

    if out.len() < cap
        && let Ok(assets) = state.storage.list_assets(&AssetFilter {
            query: (!needle.is_empty()).then(|| q.q.trim().to_string()),
            limit: Some(cap - out.len()),
            ..Default::default()
        })
    {
        for a in assets {
            if out.len() >= cap {
                break;
            }
            out.push(json!({
                "kind": "asset",
                "id": a.id,
                "label": format!("@asset:{}", a.host),
                "detail": format!("{} HTTP {}", a.kind.as_str(), a.status_code),
            }));
        }
    }

    if out.len() < cap
        && let Ok(findings) = state.storage.list_findings_brief(None, cap.max(40))
    {
        for f in findings {
            if out.len() >= cap {
                break;
            }
            if needle.is_empty()
                || f.title.to_ascii_lowercase().contains(&needle)
                || f.vuln_type.to_ascii_lowercase().contains(&needle)
                || f.domain.to_ascii_lowercase().contains(&needle)
                || format!("#{}", f.id).contains(&needle)
            {
                let liveness_tag = if f.liveness == "live" {
                    format!("{} LIVE", f.value_tier)
                } else {
                    f.severity.as_str().to_string()
                };
                out.push(json!({
                    "kind": "finding",
                    "id": f.id,
                    "label": format!("#finding-{} {}", f.id, f.title),
                    "detail": format!("{} · {}", liveness_tag, f.domain),
                }));
            }
        }
    }

    Json(json!({ "items": out }))
}

pub async fn chat_upload(
    State(state): State<AppState>,
    Json(req): Json<UploadReq>,
) -> impl IntoResponse {
    if req.task_id <= 0 || state.storage.get_task(req.task_id).ok().flatten().is_none() {
        return ApiError::not_found("task not found").into_response();
    }
    let fname = req.filename.trim().to_string();
    if fname.is_empty()
        || fname.len() > 128
        || fname.contains('/')
        || fname.contains('\\')
        || fname.contains("..")
        || fname.contains('\0')
        || fname == "."
    {
        return ApiError::bad_request("invalid upload filename").into_response();
    }
    let root = task_workspace_root(&state.cfg.data_dir, req.task_id);
    let rel = format!("uploads/{fname}");
    let rel_clone = rel.clone();
    let content = req.content;
    match tokio::task::spawn_blocking(move || ws_write_file(&root, &rel_clone, &content)).await {
        Ok(Ok(bytes)) => (
            StatusCode::CREATED,
            Json(json!({ "ok": true, "path": rel, "bytes": bytes })),
        )
            .into_response(),
        Ok(Err(e)) => ApiError::bad_request(e).into_response(),
        Err(e) => ApiError::internal(e.to_string()).into_response(),
    }
}
