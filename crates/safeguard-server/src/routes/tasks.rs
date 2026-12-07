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

#[derive(Deserialize)]
pub struct SteerReq {
    pub message: String,
}

#[derive(Deserialize)]
pub struct LimitQuery {
    pub limit: Option<usize>,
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
    match state.storage.list_tasks() {
        Ok(items) => Json(json!({ "items": items })).into_response(),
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
        Ok(()) => Json(json!({ "ok": true })).into_response(),
        Err(e) => (
            StatusCode::INTERNAL_SERVER_ERROR,
            Json(json!({ "error": e.to_string() })),
        )
            .into_response(),
    }
}

pub async fn delete_task(State(state): State<AppState>, Path(id): Path<i64>) -> impl IntoResponse {
    match state.engine.delete_task(id).await {
        Ok(true) => Json(json!({ "deleted": true })).into_response(),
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

pub async fn graph(State(state): State<AppState>, Path(id): Path<i64>) -> impl IntoResponse {
    match state.storage.graph_overview(id) {
        Ok(ov) => Json(ov).into_response(),
        Err(e) => (
            StatusCode::NOT_FOUND,
            Json(json!({ "error": e.to_string() })),
        )
            .into_response(),
    }
}

pub async fn coverage(State(state): State<AppState>, Path(id): Path<i64>) -> impl IntoResponse {
    match state.storage.task_coverage(id) {
        Ok(c) => Json(c).into_response(),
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
    Query(q): Query<LimitQuery>,
) -> impl IntoResponse {
    match state.storage.list_activity(id, q.limit.unwrap_or(100)) {
        Ok(items) => Json(json!({ "items": items })).into_response(),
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
    Path((_task_id, iid)): Path<(i64, i64)>,
    Json(req): Json<SteerReq>,
) -> impl IntoResponse {
    let sent = state.engine.steer_intent(iid, req.message);
    Json(json!({ "delivered": sent })).into_response()
}

pub async fn chat(
    State(state): State<AppState>,
    Path(id): Path<i64>,
    Json(req): Json<ChatReq>,
) -> impl IntoResponse {
    match state.engine.chat_main_agent(id, req.message).await {
        Ok(reply) => Json(json!({ "reply": reply })).into_response(),
        Err(e) => (
            StatusCode::BAD_REQUEST,
            Json(json!({ "error": e })),
        )
            .into_response(),
    }
}

pub async fn export_archive(
    State(state): State<AppState>,
    Path(id): Path<i64>,
) -> impl IntoResponse {
    match state.storage.export_task_archive_zst(id) {
        Ok(bytes) => (
            [(axum::http::header::CONTENT_TYPE, "application/zstd")],
            bytes,
        )
            .into_response(),
        Err(e) => (
            StatusCode::NOT_FOUND,
            Json(json!({ "error": e.to_string() })),
        )
            .into_response(),
    }
}

pub async fn restore_archive(
    State(state): State<AppState>,
    body: axum::body::Bytes,
) -> impl IntoResponse {
    match state.storage.restore_task_archive_zst(&body) {
        Ok(task) => (StatusCode::CREATED, Json(task)).into_response(),
        Err(e) => (
            StatusCode::BAD_REQUEST,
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
        loop {
            match rx.recv().await {
                Ok(ev) => {
                    let data = serde_json::to_string(&ev).unwrap_or_default();
                    return Some((Ok(Event::default().data(data)), rx));
                }
                Err(tokio::sync::broadcast::error::RecvError::Lagged(_)) => continue,
                Err(tokio::sync::broadcast::error::RecvError::Closed) => return None,
            }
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
    let root = safeguard_agent::workspace::task_workspace_root(&state.cfg.data_dir, id);
    let rel = q.path.trim();
    if rel.is_empty() || rel.ends_with('/') {
        return match safeguard_agent::workspace::list_dir(&root, rel) {
            Ok(entries) => Json(json!({ "kind": "dir", "entries": entries })).into_response(),
            Err(e) => (
                StatusCode::BAD_REQUEST,
                Json(json!({ "error": e })),
            )
                .into_response(),
        };
    }
    match safeguard_agent::workspace::is_dir(&root, rel) {
        Ok(true) => match safeguard_agent::workspace::list_dir(&root, rel) {
            Ok(entries) => Json(json!({ "kind": "dir", "entries": entries })).into_response(),
            Err(e) => (
                StatusCode::BAD_REQUEST,
                Json(json!({ "error": e })),
            )
                .into_response(),
        },
        Ok(false) => match safeguard_agent::workspace::read_file(
            &root,
            rel,
            q.offset,
            q.limit.unwrap_or(16384),
        ) {
            Ok((content, total_bytes, truncated)) => Json(json!({
                "kind": "file",
                "content": content,
                "total_bytes": total_bytes,
                "truncated": truncated,
            }))
            .into_response(),
            Err(e) => (
                StatusCode::BAD_REQUEST,
                Json(json!({ "error": e })),
            )
                .into_response(),
        },
        Err(e) => (
            StatusCode::BAD_REQUEST,
            Json(json!({ "error": e })),
        )
            .into_response(),
    }
}

pub async fn workspace_write(
    State(state): State<AppState>,
    Path(id): Path<i64>,
    Json(req): Json<WorkspaceWriteReq>,
) -> impl IntoResponse {
    let root = safeguard_agent::workspace::task_workspace_root(&state.cfg.data_dir, id);
    match safeguard_agent::workspace::write_file(&root, &req.path, &req.content) {
        Ok(n) => (StatusCode::CREATED, Json(json!({ "written": n }))).into_response(),
        Err(e) => (
            StatusCode::BAD_REQUEST,
            Json(json!({ "error": e })),
        )
            .into_response(),
    }
}
