use axum::Json;
use axum::extract::State;
use axum::http::StatusCode;
use axum::response::IntoResponse;
use serde::Deserialize;
use serde_json::json;

use crate::fofa::{fetch_fofa_results, probe_fofa};
use crate::state::AppState;

#[derive(Deserialize)]
pub struct FofaCredsReq {
    pub email: String,
    pub key: String,
}

#[derive(Deserialize)]
pub struct FofaPreviewReq {
    pub query: String,
    pub limit: Option<usize>,
}

#[derive(Deserialize)]
pub struct FofaSyncReq {
    pub query: String,
    pub collection_name: String,
    #[serde(default = "default_max")]
    pub max_results: usize,
    pub company_id: Option<i64>,
}

fn default_max() -> usize {
    500
}

pub async fn status(State(state): State<AppState>) -> impl IntoResponse {
    let email = state
        .storage
        .get_setting("fofa.email")
        .ok()
        .flatten()
        .unwrap_or_default();
    let key = state
        .storage
        .get_setting("fofa.key")
        .ok()
        .flatten()
        .unwrap_or_default();
    let configured = !key.trim().is_empty();
    let reachable = if configured {
        probe_fofa(&state.http_client, &email, &key).await.is_ok()
    } else {
        false
    };
    Json(json!({
        "configured": configured,
        "reachable": reachable,
        "email": email
    }))
}

pub async fn save_creds(
    State(state): State<AppState>,
    Json(req): Json<FofaCredsReq>,
) -> impl IntoResponse {
    if let Err(e) = state.storage.set_setting("fofa.email", req.email.trim()) {
        return (
            StatusCode::INTERNAL_SERVER_ERROR,
            Json(json!({ "error": e.to_string() })),
        )
            .into_response();
    }
    if !req.key.trim().is_empty()
        && !req.key.contains("****")
        && let Err(e) = state.storage.set_setting("fofa.key", req.key.trim())
    {
        return (
            StatusCode::INTERNAL_SERVER_ERROR,
            Json(json!({ "error": e.to_string() })),
        )
            .into_response();
    }
    Json(json!({ "ok": true })).into_response()
}

pub async fn preview(
    State(state): State<AppState>,
    Json(req): Json<FofaPreviewReq>,
) -> impl IntoResponse {
    let email = state
        .storage
        .get_setting("fofa.email")
        .ok()
        .flatten()
        .unwrap_or_default();
    let key = state
        .storage
        .get_setting("fofa.key")
        .ok()
        .flatten()
        .unwrap_or_default();
    if key.trim().is_empty() {
        return (
            StatusCode::BAD_REQUEST,
            Json(json!({ "error": "FOFA key 未配置" })),
        )
            .into_response();
    }
    match fetch_fofa_results(
        &state.http_client,
        &email,
        &key,
        &req.query,
        req.limit.unwrap_or(50).min(100),
    )
    .await
    {
        Ok(rows) => Json(json!({ "items": rows })).into_response(),
        Err(e) => (
            StatusCode::BAD_GATEWAY,
            Json(json!({ "error": e })),
        )
            .into_response(),
    }
}

pub async fn sync(
    State(state): State<AppState>,
    Json(req): Json<FofaSyncReq>,
) -> impl IntoResponse {
    match state
        .sync_fofa_to_collection(
            &req.query,
            &req.collection_name,
            req.max_results,
            req.company_id,
        )
        .await
    {
        Ok((col, rep)) => Json(json!({ "collection": col, "report": rep })).into_response(),
        Err(e) => (
            StatusCode::BAD_REQUEST,
            Json(json!({ "error": e })),
        )
            .into_response(),
    }
}
