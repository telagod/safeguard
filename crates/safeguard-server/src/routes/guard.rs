use axum::Json;
use axum::extract::{Path, Query, State};
use axum::http::StatusCode;
use axum::response::IntoResponse;
use safeguard_guard::GuardOutcome;
use safeguard_storage::guard::SaveInterceptRule;
use serde::Deserialize;
use serde_json::json;

use crate::state::AppState;

#[derive(Deserialize)]
pub struct ToggleReq {
    pub enabled: bool,
}

#[derive(Deserialize)]
pub struct DecideReq {
    pub allow: bool,
}

#[derive(Deserialize)]
pub struct DryRunReq {
    pub tool_name: String,
    pub tool_input: serde_json::Value,
}

#[derive(Deserialize)]
pub struct ApprovalsQuery {
    pub status: Option<String>,
    pub limit: Option<usize>,
}

pub async fn list_rules(State(state): State<AppState>) -> impl IntoResponse {
    match state.storage.list_intercept_rules() {
        Ok(items) => Json(json!({ "items": items })).into_response(),
        Err(e) => (
            StatusCode::INTERNAL_SERVER_ERROR,
            Json(json!({ "error": e.to_string() })),
        )
            .into_response(),
    }
}

pub async fn create_rule(
    State(state): State<AppState>,
    Json(req): Json<SaveInterceptRule>,
) -> impl IntoResponse {
    match state.storage.create_intercept_rule(&req) {
        Ok(r) => {
            let _ = state.guard.reload_rules();
            (StatusCode::CREATED, Json(r)).into_response()
        }
        Err(e) => (
            StatusCode::BAD_REQUEST,
            Json(json!({ "error": e.to_string() })),
        )
            .into_response(),
    }
}

pub async fn toggle_rule(
    State(state): State<AppState>,
    Path(id): Path<i64>,
    Json(req): Json<ToggleReq>,
) -> impl IntoResponse {
    match state.storage.toggle_intercept_rule(id, req.enabled) {
        Ok(true) => {
            let _ = state.guard.reload_rules();
            Json(json!({ "ok": true })).into_response()
        }
        Ok(false) => (
            StatusCode::NOT_FOUND,
            Json(json!({ "error": "rule not found" })),
        )
            .into_response(),
        Err(e) => (
            StatusCode::INTERNAL_SERVER_ERROR,
            Json(json!({ "error": e.to_string() })),
        )
            .into_response(),
    }
}

pub async fn delete_rule(State(state): State<AppState>, Path(id): Path<i64>) -> impl IntoResponse {
    match state.storage.delete_intercept_rule(id) {
        Ok(true) => {
            let _ = state.guard.reload_rules();
            Json(json!({ "deleted": true })).into_response()
        }
        Ok(false) => (
            StatusCode::NOT_FOUND,
            Json(json!({ "error": "rule not found" })),
        )
            .into_response(),
        Err(e) => (
            StatusCode::INTERNAL_SERVER_ERROR,
            Json(json!({ "error": e.to_string() })),
        )
            .into_response(),
    }
}

pub async fn dry_run(
    State(state): State<AppState>,
    Json(req): Json<DryRunReq>,
) -> impl IntoResponse {
    match state.guard.evaluate_dry_run(&req.tool_name, &req.tool_input) {
        GuardOutcome::Allow => Json(json!({ "decision": "allow" })).into_response(),
        GuardOutcome::Deny {
            reason,
            model_message,
        } => Json(json!({
            "decision": "deny",
            "reason": reason,
            "model_message": model_message
        }))
        .into_response(),
    }
}

pub async fn list_approvals(
    State(state): State<AppState>,
    Query(q): Query<ApprovalsQuery>,
) -> impl IntoResponse {
    match state
        .storage
        .list_intercept_approvals(q.status.as_deref(), q.limit.unwrap_or(100))
    {
        Ok(items) => Json(json!({ "items": items })).into_response(),
        Err(e) => (
            StatusCode::INTERNAL_SERVER_ERROR,
            Json(json!({ "error": e.to_string() })),
        )
            .into_response(),
    }
}

#[derive(Deserialize)]
pub struct ToggleJudgeReq {
    pub enabled: bool,
}

pub async fn get_judge(State(state): State<AppState>) -> impl IntoResponse {
    Json(state.guard.judge_stats()).into_response()
}

pub async fn set_judge(
    State(state): State<AppState>,
    Json(req): Json<ToggleJudgeReq>,
) -> impl IntoResponse {
    let val = if req.enabled { "1" } else { "0" };
    if let Err(e) = state.storage.set_setting("guard.judge_enabled", val) {
        return (
            StatusCode::INTERNAL_SERVER_ERROR,
            Json(json!({ "error": e.to_string() })),
        )
            .into_response();
    }
    state.sync_guard_judge_from_settings();
    Json(state.guard.judge_stats()).into_response()
}

pub async fn list_task_rules(
    State(state): State<AppState>,
    Path(tid): Path<i64>,
) -> impl IntoResponse {
    match state.storage.list_task_intercept_rules(tid) {
        Ok(items) => Json(json!({ "items": items })).into_response(),
        Err(e) => (
            StatusCode::INTERNAL_SERVER_ERROR,
            Json(json!({ "error": e.to_string() })),
        )
            .into_response(),
    }
}

pub async fn create_task_rule(
    State(state): State<AppState>,
    Path(tid): Path<i64>,
    Json(req): Json<SaveInterceptRule>,
) -> impl IntoResponse {
    match state.storage.create_task_intercept_rule(tid, &req) {
        Ok(r) => (StatusCode::CREATED, Json(r)).into_response(),
        Err(e) => (
            StatusCode::BAD_REQUEST,
            Json(json!({ "error": e.to_string() })),
        )
            .into_response(),
    }
}

pub async fn delete_task_rule(
    State(state): State<AppState>,
    Path((tid, rid)): Path<(i64, i64)>,
) -> impl IntoResponse {
    match state.storage.delete_task_intercept_rule(tid, rid) {
        Ok(true) => Json(json!({ "deleted": true })).into_response(),
        Ok(false) => (
            StatusCode::NOT_FOUND,
            Json(json!({ "error": "task rule not found" })),
        )
            .into_response(),
        Err(e) => (
            StatusCode::INTERNAL_SERVER_ERROR,
            Json(json!({ "error": e.to_string() })),
        )
            .into_response(),
    }
}

pub async fn decide_approval(
    State(state): State<AppState>,
    Path(id): Path<i64>,
    Json(req): Json<DecideReq>,
) -> impl IntoResponse {
    match state.guard.decide_pending(id, req.allow) {
        Ok(true) => Json(json!({ "ok": true })).into_response(),
        Ok(false) => (
            StatusCode::NOT_FOUND,
            Json(json!({ "error": "pending approval not found" })),
        )
            .into_response(),
        Err(e) => (
            StatusCode::INTERNAL_SERVER_ERROR,
            Json(json!({ "error": e.to_string() })),
        )
            .into_response(),
    }
}
