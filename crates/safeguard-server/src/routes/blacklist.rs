use axum::Json;
use axum::extract::{Path, State};
use axum::http::StatusCode;
use axum::response::IntoResponse;
use safeguard_storage::platform_ext::SaveAssetBlockRule;
use serde::Deserialize;
use serde_json::json;

use crate::routes::ApiError;
use crate::state::AppState;

#[derive(Deserialize)]
pub struct ToggleReq {
    pub enabled: bool,
}

#[derive(Deserialize)]
pub struct BlacklistTestReq {
    #[serde(default)]
    pub host: String,
    #[serde(default)]
    pub url: String,
    #[serde(default)]
    pub text: String,
}

pub async fn list_blacklist(State(state): State<AppState>) -> impl IntoResponse {
    match state.storage.list_asset_block_rules() {
        Ok(items) => Json(json!({ "items": items })).into_response(),
        Err(e) => ApiError::from(e).into_response(),
    }
}

pub async fn create_blacklist(
    State(state): State<AppState>,
    Json(req): Json<SaveAssetBlockRule>,
) -> impl IntoResponse {
    match state.storage.create_asset_block_rule(&req) {
        Ok(rule) => {
            state.logs.push(
                "info",
                "safeguard::blacklist",
                format!(
                    "Added/updated blacklist rule '{}' ({} {})",
                    rule.name, rule.kind, rule.pattern
                ),
            );
            (StatusCode::CREATED, Json(rule)).into_response()
        }
        Err(e) => ApiError::bad_request(e.to_string()).into_response(),
    }
}

pub async fn toggle_blacklist(
    State(state): State<AppState>,
    Path(id): Path<i64>,
    Json(req): Json<ToggleReq>,
) -> impl IntoResponse {
    match state.storage.toggle_asset_block_rule(id, req.enabled) {
        Ok(true) => Json(json!({ "ok": true })).into_response(),
        Ok(false) => ApiError::not_found("blacklist rule not found").into_response(),
        Err(e) => ApiError::from(e).into_response(),
    }
}

pub async fn delete_blacklist(
    State(state): State<AppState>,
    Path(id): Path<i64>,
) -> impl IntoResponse {
    match state.storage.delete_asset_block_rule(id) {
        Ok(true) => Json(json!({ "ok": true })).into_response(),
        Ok(false) => ApiError::not_found("blacklist rule not found").into_response(),
        Err(e) => ApiError::from(e).into_response(),
    }
}

pub async fn test_blacklist(
    State(state): State<AppState>,
    Json(req): Json<BlacklistTestReq>,
) -> impl IntoResponse {
    let idx = state.storage.blacklist_index();
    let hit = idx
        .check_target(
            &req.host,
            (!req.url.trim().is_empty()).then_some(req.url.as_str()),
        )
        .or_else(|| (!req.text.trim().is_empty()).then(|| idx.scan_text(&req.text)).flatten())
        .or_else(|| (!req.url.trim().is_empty()).then(|| idx.scan_text(&req.url)).flatten())
        .cloned();
    Json(json!({
        "blocked": hit.is_some(),
        "rule": hit,
    }))
}
