use axum::Json;
use axum::extract::{Path, Query, State};
use axum::http::StatusCode;
use axum::response::IntoResponse;
use axum::response::sse::{Event, KeepAlive, Sse};
use futures_util::Stream;
use serde::Deserialize;
use serde_json::json;
use std::convert::Infallible;
use std::time::Duration;

use crate::state::AppState;

#[derive(Deserialize)]
pub struct CreateTaskReq {
    pub title: String,
    pub goal: String,
    #[serde(default)]
    pub description: String,
    pub max_workers: Option<usize>,
    #[serde(default)]
    pub collection_ids: Vec<i64>,
    #[serde(default = "default_true")]
    pub auto_start: bool,
    #[serde(default)]
    pub timeout_seconds: i64,
    pub agent_key: Option<String>,
    #[serde(default)]
    pub asset_ids: Vec<i64>,
}

fn default_true() -> bool {
    true
}

#[derive(Deserialize)]
pub struct ControlReq {
    pub action: String,
}

#[derive(Deserialize)]
pub struct AddConstraintReq {
    pub kind: String,
    pub text: String,
}

#[derive(Deserialize)]
pub struct ChatReq {
    pub message: String,
}

#[derive(Deserialize, Default)]
pub struct ContinueTaskReq {
    #[serde(default)]
    pub message: String,
    pub agent_key: Option<String>,
    pub max_workers: Option<usize>,
    pub conversation_id: Option<i64>,
}

#[derive(Deserialize)]
pub struct SteerReq {
    pub message: String,
}

#[derive(Deserialize)]
pub struct GraphQuery {
    pub brief: Option<String>,
    pub intent_limit: Option<usize>,
}

#[derive(Deserialize)]
pub struct ActivityQuery {
    pub limit: Option<usize>,
    pub after_id: Option<i64>,
    pub before_id: Option<i64>,
    pub brief: Option<String>,
    pub node_id: Option<i64>,
    pub worker: Option<String>,
}

fn is_truthy_flag(v: Option<&str>) -> bool {
    v.is_some_and(|s| matches!(s.trim().to_ascii_lowercase().as_str(), "1" | "true" | "yes"))
}

#[derive(Deserialize)]
pub struct AddGoalReq {
    pub summary: String,
    #[serde(default)]
    pub vulnclass: String,
}

#[derive(Deserialize)]
pub struct AskReq {
    pub question: String,
}

#[derive(Deserialize)]
pub struct DeleteIntentQuery {
    #[serde(default)]
    pub reason: String,
}

#[derive(Deserialize)]
pub struct WorkspaceQuery {
    #[serde(default)]
    pub path: String,
    #[serde(default)]
    pub offset: usize,
    pub limit: Option<usize>,
}

#[derive(Deserialize)]
pub struct WorkspaceWriteReq {
    pub path: String,
    pub content: String,
}

pub async fn list_tasks(State(state): State<AppState>) -> impl IntoResponse {
    let storage = state.storage.clone();
    match tokio::task::spawn_blocking(move || storage.list_tasks()).await {
        Ok(Ok(items)) => Json(json!({ "items": items })).into_response(),
        Ok(Err(e)) => (
            StatusCode::INTERNAL_SERVER_ERROR,
            Json(json!({ "error": e.to_string() })),
        )
            .into_response(),
        Err(e) => (
            StatusCode::INTERNAL_SERVER_ERROR,
            Json(json!({ "error": e.to_string() })),
        )
            .into_response(),
    }
}

pub async fn create_task(
    State(state): State<AppState>,
    Json(req): Json<CreateTaskReq>,
) -> impl IntoResponse {
    let agent_key = req
        .agent_key
        .as_deref()
        .map(str::trim)
        .filter(|s| !s.is_empty())
        .unwrap_or("worker");
    let max_workers = req
        .max_workers
        .filter(|&w| w > 0)
        .unwrap_or_else(|| state.effective_default_workers())
        .clamp(1, 64);
    match state.storage.create_task_full(
        &req.title,
        &req.goal,
        &req.description,
        max_workers,
        &req.collection_ids,
        &req.asset_ids,
        req.timeout_seconds,
        agent_key,
    ) {
        Ok(task) => {
            if req.auto_start {
                let _ = state.engine.start_task(task.id).await;
            }
            state.invalidate_summary_cache();
            (StatusCode::CREATED, Json(task)).into_response()
        }
        Err(e) => (
            StatusCode::BAD_REQUEST,
            Json(json!({ "error": e.to_string() })),
        )
            .into_response(),
    }
}

pub async fn get_task(State(state): State<AppState>, Path(id): Path<i64>) -> impl IntoResponse {
    match state.storage.get_task(id) {
        Ok(Some(t)) => Json(t).into_response(),
        Ok(None) => (
            StatusCode::NOT_FOUND,
            Json(json!({ "error": "task not found" })),
        )
            .into_response(),
        Err(e) => (
            StatusCode::INTERNAL_SERVER_ERROR,
            Json(json!({ "error": e.to_string() })),
        )
            .into_response(),
    }
}

pub async fn control_task(
    State(state): State<AppState>,
    Path(id): Path<i64>,
    Json(req): Json<ControlReq>,
) -> impl IntoResponse {
    let res = match req.action.trim().to_ascii_lowercase().as_str() {
        "pause" => state.engine.pause_task(id).await,
        "resume" | "start" => state.engine.resume_task(id).await,
        "stop" => state.engine.stop_task(id).await,
        other => {
            return (
                StatusCode::BAD_REQUEST,
                Json(json!({ "error": format!("unknown control action: {other}") })),
            )
                .into_response();
        }
    };
    match res {
        Ok(()) => {
            state.invalidate_summary_cache();
            Json(json!({ "ok": true })).into_response()
        }
        Err(e) => (
            StatusCode::INTERNAL_SERVER_ERROR,
            Json(json!({ "error": e.to_string() })),
        )
            .into_response(),
    }
}

pub async fn delete_task(State(state): State<AppState>, Path(id): Path<i64>) -> impl IntoResponse {
    match state.engine.delete_task(id).await {
        Ok(true) => {
            state.invalidate_summary_cache();
            Json(json!({ "deleted": true })).into_response()
        }
        Ok(false) => (
            StatusCode::NOT_FOUND,
            Json(json!({ "error": "task not found" })),
        )
            .into_response(),
        Err(e) => (
            StatusCode::INTERNAL_SERVER_ERROR,
            Json(json!({ "error": e.to_string() })),
        )
            .into_response(),
    }
}

pub async fn graph(
    State(state): State<AppState>,
    Path(id): Path<i64>,
    Query(q): Query<GraphQuery>,
) -> impl IntoResponse {
    let brief = is_truthy_flag(q.brief.as_deref());
    let intent_limit = q.intent_limit.unwrap_or(40).clamp(10, 200);
    let storage = state.storage.clone();
    let res = tokio::task::spawn_blocking(move || {
        if brief {
            storage.graph_overview_brief(id, intent_limit)
        } else {
            storage.graph_overview(id)
        }
    })
    .await;
    match res {
        Ok(Ok(ov)) => Json(ov).into_response(),
        Ok(Err(safeguard_storage::StorageError::NotFound(m))) => (
            StatusCode::NOT_FOUND,
            Json(json!({ "error": m })),
        )
            .into_response(),
        Ok(Err(e)) => (
            StatusCode::INTERNAL_SERVER_ERROR,
            Json(json!({ "error": e.to_string() })),
        )
            .into_response(),
        Err(e) => (
            StatusCode::INTERNAL_SERVER_ERROR,
            Json(json!({ "error": e.to_string() })),
        )
            .into_response(),
    }
}

pub async fn coverage(State(state): State<AppState>, Path(id): Path<i64>) -> impl IntoResponse {
    let storage = state.storage.clone();
    match tokio::task::spawn_blocking(move || storage.task_coverage(id)).await {
        Ok(Ok(c)) => Json(c).into_response(),
        Ok(Err(e)) => (
            StatusCode::INTERNAL_SERVER_ERROR,
            Json(json!({ "error": e.to_string() })),
        )
            .into_response(),
        Err(e) => (
            StatusCode::INTERNAL_SERVER_ERROR,
            Json(json!({ "error": e.to_string() })),
        )
            .into_response(),
    }
}

pub async fn activity(
    State(state): State<AppState>,
    Path(id): Path<i64>,
    Query(q): Query<ActivityQuery>,
) -> impl IntoResponse {
    let storage = state.storage.clone();
    let brief = is_truthy_flag(q.brief.as_deref()) || q.after_id.is_some() || q.before_id.is_some();
    let res = tokio::task::spawn_blocking(move || {
        if let Some(nid) = q.node_id {
            storage.list_activity_by_node_brief(id, nid, q.limit.unwrap_or(100))
        } else if let Some(worker) = q.worker.as_deref().map(str::trim).filter(|s| !s.is_empty()) {
            storage.list_activity_by_worker_brief(id, worker, q.limit.unwrap_or(100))
        } else if brief {
            storage.list_activity_brief_window(
                id,
                q.after_id,
                q.before_id,
                q.limit.unwrap_or(120),
            )
        } else {
            storage.list_activity(id, q.limit.unwrap_or(100))
        }
    })
    .await;
    match res {
        Ok(Ok(items)) => Json(json!({ "items": items })).into_response(),
        Ok(Err(e)) => (
            StatusCode::INTERNAL_SERVER_ERROR,
            Json(json!({ "error": e.to_string() })),
        )
            .into_response(),
        Err(e) => (
            StatusCode::INTERNAL_SERVER_ERROR,
            Json(json!({ "error": e.to_string() })),
        )
            .into_response(),
    }
}

pub async fn node_detail(
    State(state): State<AppState>,
    Path((id, nid)): Path<(i64, i64)>,
) -> impl IntoResponse {
    let storage = state.storage.clone();
    let res = tokio::task::spawn_blocking(move || {
        let Some(node) = storage.get_node_detail(id, nid)? else {
            return Ok(None);
        };
        let anchors = storage.list_node_anchor_assets(nid)?;
        Ok::<_, safeguard_storage::StorageError>(Some(json!({
            "node": node,
            "anchors": anchors,
        })))
    })
    .await;
    match res {
        Ok(Ok(Some(payload))) => Json(payload).into_response(),
        Ok(Ok(None)) => (
            StatusCode::NOT_FOUND,
            Json(json!({ "error": "node not found in task" })),
        )
            .into_response(),
        Ok(Err(e)) => (
            StatusCode::INTERNAL_SERVER_ERROR,
            Json(json!({ "error": e.to_string() })),
        )
            .into_response(),
        Err(e) => (
            StatusCode::INTERNAL_SERVER_ERROR,
            Json(json!({ "error": e.to_string() })),
        )
            .into_response(),
    }
}

pub async fn activity_one(
    State(state): State<AppState>,
    Path((task_id, act_id)): Path<(i64, i64)>,
) -> impl IntoResponse {
    let storage = state.storage.clone();
    match tokio::task::spawn_blocking(move || storage.get_activity_one(task_id, act_id)).await {
        Ok(Ok(Some(item))) => Json(item).into_response(),
        Ok(Ok(None)) => (
            StatusCode::NOT_FOUND,
            Json(json!({ "error": "activity not found" })),
        )
            .into_response(),
        Ok(Err(e)) => (
            StatusCode::INTERNAL_SERVER_ERROR,
            Json(json!({ "error": e.to_string() })),
        )
            .into_response(),
        Err(e) => (
            StatusCode::INTERNAL_SERVER_ERROR,
            Json(json!({ "error": e.to_string() })),
        )
            .into_response(),
    }
}

pub async fn add_constraint(
    State(state): State<AppState>,
    Path(id): Path<i64>,
    Json(req): Json<AddConstraintReq>,
) -> impl IntoResponse {
    match state.storage.add_task_constraint(id, &req.kind, &req.text) {
        Ok(c) => (StatusCode::CREATED, Json(c)).into_response(),
        Err(e) => (
            StatusCode::BAD_REQUEST,
            Json(json!({ "error": e.to_string() })),
        )
            .into_response(),
    }
}

pub async fn steer_intent(
    State(state): State<AppState>,
    Path((task_id, iid)): Path<(i64, i64)>,
    Json(req): Json<SteerReq>,
) -> impl IntoResponse {
    let trimmed = req.message.trim().to_string();
    if trimmed.is_empty() {
        return (
            StatusCode::BAD_REQUEST,
            Json(json!({ "error": "steer message is required" })),
        )
            .into_response();
    }
    let Some(node) = state.storage.get_node_detail(task_id, iid).ok().flatten() else {
        return (
            StatusCode::NOT_FOUND,
            Json(json!({ "error": "intent not found in task" })),
        )
            .into_response();
    };
    let Some(steer_id) = state.engine.steer_intent_with_id(iid, trimmed.clone()) else {
        return Json(json!({ "delivered": false })).into_response();
    };
    let owner = if !node.owner.is_empty() {
        node.owner
    } else {
        "worker".to_string()
    };
    let steer_meta = json!({ "steer_id": steer_id });
    let act_id = state
        .storage
        .record_activity(&safeguard_storage::exploration::NewActivity {
            task_id,
            node_id: Some(iid),
            worker: owner.clone(),
            kind: "steer_queued".into(),
            tool: "steer".into(),
            is_error: false,
            summary: trimmed.clone(),
            detail: trimmed.clone(),
            span_id: steer_id.clone(),
            agent_key: "operator".into(),
            meta: steer_meta.clone(),
            ..Default::default()
        })
        .ok()
        .map(|ev| ev.id);
    let _ = state.events.send(safeguard_core::exploration::ServerEvent::Activity {
        id: act_id,
        task_id,
        node_id: Some(iid),
        worker: owner.clone(),
        kind: "steer_queued".into(),
        tool: "steer".into(),
        is_error: false,
        summary: trimmed.clone(),
        detail_preview: trimmed.chars().take(280).collect(),
        span_id: steer_id.clone(),
        parent_span_id: String::new(),
        agent_key: "operator".into(),
        duration_ms: 0,
        meta: steer_meta,
        ts: safeguard_storage::Storage::now_ts(),
    });
    Json(json!({
        "delivered": true,
        "steer_id": steer_id,
        "activity_id": act_id,
        "worker": owner,
    }))
    .into_response()
}

pub async fn stop_intent(
    State(state): State<AppState>,
    Path((task_id, iid)): Path<(i64, i64)>,
) -> impl IntoResponse {
    let Some(node) = state.storage.get_node_detail(task_id, iid).ok().flatten() else {
        return (
            StatusCode::NOT_FOUND,
            Json(json!({ "error": "intent not found in task" })),
        )
            .into_response();
    };
    let stopped = state.engine.stop_intent(iid);
    if stopped {
        let owner = if !node.owner.is_empty() {
            node.owner
        } else {
            "worker".to_string()
        };
        let summary = node.summary;
        let msg = format!("手动终止运行中意图 #{iid}");
        let act_id = state
            .storage
            .record_activity(&safeguard_storage::exploration::NewActivity {
                task_id,
                node_id: Some(iid),
                worker: "operator".into(),
                kind: "operator_directive".into(),
                tool: "stop_intent".into(),
                is_error: false,
                summary: msg.clone(),
                detail: msg.clone(),
                agent_key: "operator".into(),
                ..Default::default()
            })
            .ok()
            .map(|ev| ev.id);
        let now = safeguard_storage::Storage::now_ts();
        let _ = state.events.send(safeguard_core::exploration::ServerEvent::Activity {
            id: act_id,
            task_id,
            node_id: Some(iid),
            worker: "operator".into(),
            kind: "operator_directive".into(),
            tool: "stop_intent".into(),
            is_error: false,
            summary: msg.clone(),
            detail_preview: msg,
            span_id: String::new(),
            parent_span_id: String::new(),
            agent_key: "operator".into(),
            duration_ms: 0,
            meta: serde_json::Value::Null,
            ts: now,
        });
        let _ = state.events.send(safeguard_core::exploration::ServerEvent::IntentUpdate {
            task_id,
            intent_id: iid,
            state: "stopped".into(),
            owner,
            summary,
            ts: now,
        });
    }
    Json(json!({ "stopped": stopped })).into_response()
}

pub async fn chat(
    State(state): State<AppState>,
    Path(id): Path<i64>,
    Json(req): Json<ChatReq>,
) -> impl IntoResponse {
    let task = match state.storage.get_task(id) {
        Ok(Some(t)) => t,
        Ok(None) => {
            return (
                StatusCode::NOT_FOUND,
                Json(json!({ "error": format!("task {id} not found") })),
            )
                .into_response();
        }
        Err(e) => {
            return (
                StatusCode::INTERNAL_SERVER_ERROR,
                Json(json!({ "error": e.to_string() })),
            )
                .into_response();
        }
    };
    let conv = match state.storage.get_or_create_task_conversation(
        id,
        &format!("任务 #{} · {}", task.id, task.title),
        "dispatcher",
    ) {
        Ok(c) => c,
        Err(e) => {
            return (
                StatusCode::INTERNAL_SERVER_ERROR,
                Json(json!({ "error": e.to_string() })),
            )
                .into_response();
        }
    };
    if let Err(e) = state
        .storage
        .append_conversation_message(conv.id, "user", req.message.trim())
    {
        return (
            StatusCode::INTERNAL_SERVER_ERROR,
            Json(json!({ "error": e.to_string() })),
        )
            .into_response();
    }
    let history = state
        .storage
        .list_conversation_messages(conv.id)
        .unwrap_or_default();
    let eff_ak = if conv.agent_key.trim().is_empty() {
        "dispatcher"
    } else {
        conv.agent_key.trim()
    };
    match state
        .engine
        .chat_with_agent(eff_ak, conv.id, conv.profile_id, Some(id), &history)
        .await
    {
        Ok((reply, traces)) => {
            let tc_vals: Vec<serde_json::Value> = traces
                .into_iter()
                .filter_map(|t| serde_json::to_value(t).ok())
                .collect();
            let _ = state.storage.append_conversation_message_with_tools(
                conv.id,
                "assistant",
                &reply,
                &tc_vals,
            );
            Json(json!({ "reply": reply, "conversation_id": conv.id, "tool_calls": tc_vals }))
                .into_response()
        }
        Err(e) => (
            StatusCode::BAD_REQUEST,
            Json(json!({ "error": e })),
        )
            .into_response(),
    }
}

pub async fn continue_task(
    State(state): State<AppState>,
    Path(id): Path<i64>,
    Json(req): Json<ContinueTaskReq>,
) -> impl IntoResponse {
    let task_before = match state.storage.get_task(id) {
        Ok(Some(t)) => t,
        Ok(None) => {
            return (
                StatusCode::NOT_FOUND,
                Json(json!({ "error": format!("task {id} not found") })),
            )
                .into_response();
        }
        Err(e) => {
            return (
                StatusCode::INTERNAL_SERVER_ERROR,
                Json(json!({ "error": e.to_string() })),
            )
                .into_response();
        }
    };
    let eff_agent = req
        .agent_key
        .as_deref()
        .map(str::trim)
        .filter(|s| !s.is_empty())
        .unwrap_or("dispatcher");

    let mut conv = if let Some(cid) = req.conversation_id
        && let Ok(Some(c)) = state.storage.get_conversation(cid)
        && c.task_id == Some(id)
    {
        c
    } else {
        match state.storage.get_or_create_task_conversation(
            id,
            &format!("任务 #{} · {}", task_before.id, task_before.title),
            eff_agent,
        ) {
            Ok(c) => c,
            Err(e) => {
                return (
                    StatusCode::INTERNAL_SERVER_ERROR,
                    Json(json!({ "error": e.to_string() })),
                )
                    .into_response();
            }
        }
    };
    if req.agent_key.as_deref().is_some_and(|s| !s.trim().is_empty())
        && conv.agent_key != eff_agent
    {
        let _ = state
            .storage
            .update_conversation_full(conv.id, None, None, Some(eff_agent));
        if let Ok(Some(updated)) = state.storage.get_conversation(conv.id) {
            conv = updated;
        }
    }

    let trimmed = req.message.trim();
    let user_message = if !trimmed.is_empty() {
        match state
            .storage
            .append_conversation_message(conv.id, "user", trimmed)
        {
            Ok(m) => Some(m),
            Err(e) => {
                return (
                    StatusCode::INTERNAL_SERVER_ERROR,
                    Json(json!({ "error": e.to_string() })),
                )
                    .into_response();
            }
        }
    } else {
        None
    };

    let outcome = match state
        .engine
        .continue_task(
            id,
            (!trimmed.is_empty()).then_some(trimmed),
            req.max_workers,
        )
        .await
    {
        Ok(o) => o,
        Err(e) => {
            return (
                StatusCode::BAD_REQUEST,
                Json(json!({ "error": e })),
            )
                .into_response();
        }
    };

    let mut parts = vec![format!(
        "任务 #{} 状态已从 `{}` 切换为 `{}`（并发 {}W）并唤醒 Planner / Worker。",
        outcome.task.id,
        outcome.previous_status,
        outcome.task.status.as_str(),
        outcome.task.max_workers
    )];
    if let Some(gid) = outcome.goal_id {
        parts.push(format!("已激活/追加目标节点 goal#{gid}"));
    }
    if let Some(hid) = outcome.hint_id {
        parts.push(format!("已注入最高优先级战略提示 hint#{hid}"));
    }
    if outcome.steered_workers > 0 {
        parts.push(format!("已向 {} 个运行中 Worker 实时下发指令纠偏", outcome.steered_workers));
    }
    let ack = parts.join(" ");
    let assistant_message = state
        .storage
        .append_conversation_message(conv.id, "assistant", &ack)
        .ok();

    if let Ok(Some(refreshed)) = state.storage.get_conversation(conv.id) {
        conv = refreshed;
    }
    state.invalidate_summary_cache();

    Json(json!({
        "task": outcome.task,
        "previous_status": outcome.previous_status,
        "conversation": conv,
        "user_message": user_message,
        "assistant_message": assistant_message,
        "goal_id": outcome.goal_id,
        "hint_id": outcome.hint_id,
        "steered_workers": outcome.steered_workers,
    }))
    .into_response()
}

pub async fn export_archive(
    State(state): State<AppState>,
    Path(id): Path<i64>,
) -> impl IntoResponse {
    let storage = state.storage.clone();
    match tokio::task::spawn_blocking(move || storage.export_task_archive_zst(id)).await {
        Ok(Ok(bytes)) => (
            [(axum::http::header::CONTENT_TYPE, "application/zstd")],
            bytes,
        )
            .into_response(),
        Ok(Err(safeguard_storage::StorageError::NotFound(m))) => (
            StatusCode::NOT_FOUND,
            Json(json!({ "error": m })),
        )
            .into_response(),
        Ok(Err(e)) => (
            StatusCode::INTERNAL_SERVER_ERROR,
            Json(json!({ "error": e.to_string() })),
        )
            .into_response(),
        Err(e) => (
            StatusCode::INTERNAL_SERVER_ERROR,
            Json(json!({ "error": e.to_string() })),
        )
            .into_response(),
    }
}

pub async fn restore_archive(
    State(state): State<AppState>,
    body: axum::body::Bytes,
) -> impl IntoResponse {
    let storage = state.storage.clone();
    match tokio::task::spawn_blocking(move || storage.restore_task_archive_zst(&body)).await {
        Ok(Ok(task)) => {
            state.invalidate_summary_cache();
            (StatusCode::CREATED, Json(task)).into_response()
        }
        Ok(Err(e)) => (
            StatusCode::BAD_REQUEST,
            Json(json!({ "error": e.to_string() })),
        )
            .into_response(),
        Err(e) => (
            StatusCode::INTERNAL_SERVER_ERROR,
            Json(json!({ "error": e.to_string() })),
        )
            .into_response(),
    }
}

pub async fn stream_events(
    State(state): State<AppState>,
) -> Sse<impl Stream<Item = Result<Event, Infallible>>> {
    let rx = state.events.subscribe();
    let stream = async_stream_events(rx);
    Sse::new(stream).keep_alive(KeepAlive::new().interval(Duration::from_secs(15)))
}

fn async_stream_events(
    rx: tokio::sync::broadcast::Receiver<safeguard_core::exploration::ServerEvent>,
) -> impl Stream<Item = Result<Event, Infallible>> {
    futures_util::stream::unfold(rx, |mut rx| async move {
        match rx.recv().await {
            Ok(ev) => {
                let data = serde_json::to_string(&ev).unwrap_or_default();
                Some((Ok(Event::default().data(data)), rx))
            }
            Err(tokio::sync::broadcast::error::RecvError::Lagged(dropped)) => {
                let payload = json!({ "type": "resync", "dropped": dropped }).to_string();
                Some((Ok(Event::default().event("resync").data(payload)), rx))
            }
            Err(tokio::sync::broadcast::error::RecvError::Closed) => None,
        }
    })
}

pub async fn list_goals(State(state): State<AppState>, Path(id): Path<i64>) -> impl IntoResponse {
    match state.storage.list_goals(id) {
        Ok(items) => Json(json!({ "items": items })).into_response(),
        Err(e) => (
            StatusCode::INTERNAL_SERVER_ERROR,
            Json(json!({ "error": e.to_string() })),
        )
            .into_response(),
    }
}

pub async fn add_goal(
    State(state): State<AppState>,
    Path(id): Path<i64>,
    Json(req): Json<AddGoalReq>,
) -> impl IntoResponse {
    if req.summary.trim().is_empty() {
        return (
            StatusCode::BAD_REQUEST,
            Json(json!({ "error": "goal summary is required" })),
        )
            .into_response();
    }
    match state
        .storage
        .add_task_goal(id, &req.summary, &req.vulnclass, true)
    {
        Ok(goal) => {
            let _ = state.engine.start_task(id).await;
            state.invalidate_summary_cache();
            (StatusCode::CREATED, Json(goal)).into_response()
        }
        Err(e) => (
            StatusCode::BAD_REQUEST,
            Json(json!({ "error": e.to_string() })),
        )
            .into_response(),
    }
}

pub async fn delete_goal(
    State(state): State<AppState>,
    Path((id, gid)): Path<(i64, i64)>,
) -> impl IntoResponse {
    match state.storage.delete_task_goal(id, gid) {
        Ok(true) => Json(json!({ "deleted": true })).into_response(),
        Ok(false) => (
            StatusCode::NOT_FOUND,
            Json(json!({ "error": "goal not found" })),
        )
            .into_response(),
        Err(e) => (
            StatusCode::INTERNAL_SERVER_ERROR,
            Json(json!({ "error": e.to_string() })),
        )
            .into_response(),
    }
}

pub async fn ask(
    State(state): State<AppState>,
    Path(id): Path<i64>,
    Json(req): Json<AskReq>,
) -> impl IntoResponse {
    if req.question.trim().is_empty() {
        return (
            StatusCode::BAD_REQUEST,
            Json(json!({ "error": "question is empty" })),
        )
            .into_response();
    }
    let Some(prov) = state.engine.provider() else {
        return (
            StatusCode::BAD_REQUEST,
            Json(json!({ "error": "no LLM provider configured" })),
        )
            .into_response();
    };
    match safeguard_agent::side_question::ask_side_question(
        &state.storage,
        &prov,
        id,
        &req.question,
    )
    .await
    {
        Ok(answer) => Json(json!({ "answer": answer })).into_response(),
        Err(e) => (
            StatusCode::BAD_REQUEST,
            Json(json!({ "error": e })),
        )
            .into_response(),
    }
}

pub async fn rerun_intent(
    State(state): State<AppState>,
    Path((id, iid)): Path<(i64, i64)>,
) -> impl IntoResponse {
    match state.storage.rerun_intent(id, iid) {
        Ok(ok) => {
            if ok {
                state.engine.wake_planner(id);
            }
            Json(json!({ "rerun": ok })).into_response()
        }
        Err(e) => (
            StatusCode::INTERNAL_SERVER_ERROR,
            Json(json!({ "error": e.to_string() })),
        )
            .into_response(),
    }
}

pub async fn rerun_blocked(
    State(state): State<AppState>,
    Path(id): Path<i64>,
) -> impl IntoResponse {
    match state.storage.rerun_blocked_intents(id) {
        Ok(n) => {
            if n > 0 {
                state.engine.wake_planner(id);
            }
            Json(json!({ "rerun_count": n })).into_response()
        }
        Err(e) => (
            StatusCode::INTERNAL_SERVER_ERROR,
            Json(json!({ "error": e.to_string() })),
        )
            .into_response(),
    }
}

pub async fn delete_intent(
    State(state): State<AppState>,
    Path((id, iid)): Path<(i64, i64)>,
    Query(q): Query<DeleteIntentQuery>,
) -> impl IntoResponse {
    if state.storage.get_node_detail(id, iid).ok().flatten().is_none() {
        return (
            StatusCode::NOT_FOUND,
            Json(json!({ "error": "intent not found in task" })),
        )
            .into_response();
    }
    let _ = state.engine.stop_intent(iid);
    let reason = if q.reason.trim().is_empty() {
        "deleted via API"
    } else {
        q.reason.trim()
    };
    match state.storage.soft_delete_intent(id, iid, reason) {
        Ok(ok) => Json(json!({ "deleted": ok })).into_response(),
        Err(e) => (
            StatusCode::INTERNAL_SERVER_ERROR,
            Json(json!({ "error": e.to_string() })),
        )
            .into_response(),
    }
}

pub async fn workspace_get(
    State(state): State<AppState>,
    Path(id): Path<i64>,
    Query(q): Query<WorkspaceQuery>,
) -> impl IntoResponse {
    if id <= 0 || state.storage.get_task(id).ok().flatten().is_none() {
        return (
            StatusCode::NOT_FOUND,
            Json(json!({ "error": "task not found" })),
        )
            .into_response();
    }
    let root = safeguard_agent::workspace::task_workspace_root(&state.cfg.data_dir, id);
    let rel = q.path.trim().to_string();
    let offset = q.offset;
    let limit = q.limit.unwrap_or(16384);
    let res = tokio::task::spawn_blocking(move || {
        if rel.is_empty() || rel.ends_with('/') {
            safeguard_agent::workspace::list_dir(&root, &rel)
                .map(|entries| json!({ "kind": "dir", "entries": entries }))
        } else if safeguard_agent::workspace::is_dir(&root, &rel)? {
            safeguard_agent::workspace::list_dir(&root, &rel)
                .map(|entries| json!({ "kind": "dir", "entries": entries }))
        } else {
            safeguard_agent::workspace::read_file(&root, &rel, offset, limit).map(
                |(content, total_bytes, truncated)| {
                    json!({
                        "kind": "file",
                        "content": content,
                        "total_bytes": total_bytes,
                        "truncated": truncated,
                    })
                },
            )
        }
    })
    .await;
    match res {
        Ok(Ok(payload)) => Json(payload).into_response(),
        Ok(Err(e)) => (StatusCode::BAD_REQUEST, Json(json!({ "error": e }))).into_response(),
        Err(e) => (
            StatusCode::INTERNAL_SERVER_ERROR,
            Json(json!({ "error": e.to_string() })),
        )
            .into_response(),
    }
}

pub async fn workspace_write(
    State(state): State<AppState>,
    Path(id): Path<i64>,
    Json(req): Json<WorkspaceWriteReq>,
) -> impl IntoResponse {
    if id <= 0 || state.storage.get_task(id).ok().flatten().is_none() {
        return (
            StatusCode::NOT_FOUND,
            Json(json!({ "error": "task not found" })),
        )
            .into_response();
    }
    let root = safeguard_agent::workspace::task_workspace_root(&state.cfg.data_dir, id);
    let path = req.path;
    let content = req.content;
    match tokio::task::spawn_blocking(move || {
        safeguard_agent::workspace::write_file(&root, &path, &content)
    })
    .await
    {
        Ok(Ok(n)) => (StatusCode::CREATED, Json(json!({ "written": n }))).into_response(),
        Ok(Err(e)) => (StatusCode::BAD_REQUEST, Json(json!({ "error": e }))).into_response(),
        Err(e) => (
            StatusCode::INTERNAL_SERVER_ERROR,
            Json(json!({ "error": e.to_string() })),
        )
            .into_response(),
    }
}
