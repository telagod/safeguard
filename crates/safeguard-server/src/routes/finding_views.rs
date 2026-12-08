use axum::Json;
use axum::extract::{Path, Query, State};
use axum::response::IntoResponse;
use safeguard_agent::reporter::generate_finding_poc;
use serde::Deserialize;
use serde_json::json;

use crate::routes::ApiError;
use crate::state::AppState;

#[derive(Deserialize)]
pub struct OptionalTaskQuery {
    pub task_id: Option<i64>,
}

#[derive(Deserialize)]
pub struct PocQuery {
    #[serde(default = "default_curl")]
    pub lang: String,
}

fn default_curl() -> String {
    "curl".into()
}

#[derive(Deserialize)]
pub struct PatchFindingTrafficReq {
    #[serde(default)]
    pub note: String,
    pub sort_order: Option<i32>,
}

pub async fn finding_groups(
    State(state): State<AppState>,
    Query(q): Query<OptionalTaskQuery>,
) -> impl IntoResponse {
    match state.storage.list_finding_groups(q.task_id) {
        Ok(items) => Json(json!({ "items": items })).into_response(),
        Err(e) => ApiError::from(e).into_response(),
    }
}

pub async fn finding_asset_tree(
    State(state): State<AppState>,
    Query(q): Query<OptionalTaskQuery>,
) -> impl IntoResponse {
    match state.storage.list_finding_asset_tree(q.task_id) {
        Ok(items) => Json(json!({ "items": items })).into_response(),
        Err(e) => ApiError::from(e).into_response(),
    }
}

pub async fn finding_poc(
    State(state): State<AppState>,
    Path(id): Path<i64>,
    Query(q): Query<PocQuery>,
) -> impl IntoResponse {
    let lang = if q.lang.eq_ignore_ascii_case("python") {
        "python"
    } else {
        "curl"
    };
    match generate_finding_poc(&state.storage, id, lang) {
        Ok(script) => Json(json!({ "lang": lang, "script": script })).into_response(),
        Err(e) => ApiError::not_found(e).into_response(),
    }
}

pub async fn patch_finding_traffic(
    State(state): State<AppState>,
    Path((fid, tid)): Path<(i64, i64)>,
    Json(req): Json<PatchFindingTrafficReq>,
) -> impl IntoResponse {
    match state
        .storage
        .update_finding_traffic_note(fid, tid, &req.note, req.sort_order)
    {
        Ok(true) => Json(json!({ "ok": true })).into_response(),
        Ok(false) => ApiError::not_found("pinned traffic link not found").into_response(),
        Err(e) => ApiError::from(e).into_response(),
    }
}

pub async fn unpin_finding_traffic(
    State(state): State<AppState>,
    Path((fid, tid)): Path<(i64, i64)>,
) -> impl IntoResponse {
    match state.storage.unpin_finding_traffic(fid, tid) {
        Ok(true) => Json(json!({ "ok": true })).into_response(),
        Ok(false) => ApiError::not_found("pinned traffic link not found").into_response(),
        Err(e) => ApiError::from(e).into_response(),
    }
}
