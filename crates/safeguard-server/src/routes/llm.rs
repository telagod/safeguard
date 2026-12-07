use axum::Json;
use axum::extract::{Path, State};
use axum::http::StatusCode;
use axum::response::IntoResponse;
use safeguard_llm::{ErrorRule, normalize_rules};
use safeguard_storage::llm::SaveLlmProfile;
use serde::Deserialize;
use serde_json::json;

use crate::state::{AppState, SETTING_GLOBAL_RETRY_RULES};

#[derive(Deserialize)]
pub struct SaveErrorRulesReq {
    pub rules: Vec<ErrorRule>,
}

pub async fn list_profiles(State(state): State<AppState>) -> impl IntoResponse {
    match state.storage.list_llm_profiles(false) {
        Ok(items) => Json(json!({
            "items": items,
            "global_error_rules": state.global_error_rules(),
            "health": state.health.snapshot()
        }))
        .into_response(),
        Err(e) => (
            StatusCode::INTERNAL_SERVER_ERROR,
            Json(json!({ "error": e.to_string() })),
        )
            .into_response(),
    }
}

pub async fn save_profile(
    State(state): State<AppState>,
    Json(mut req): Json<SaveLlmProfile>,
) -> impl IntoResponse {
    if !req.error_rules_json.trim().is_empty() {
        let parsed: Vec<ErrorRule> = match serde_json::from_str(&req.error_rules_json) {
            Ok(v) => v,
            Err(e) => {
                return (
                    StatusCode::BAD_REQUEST,
                    Json(json!({ "error": format!("error_rules_json 格式错误: {e}") })),
                )
                    .into_response();
            }
        };
        let norm = match normalize_rules(&parsed) {
            Ok(v) => v,
            Err(e) => {
                return (
                    StatusCode::BAD_REQUEST,
                    Json(json!({ "error": e.to_string() })),
                )
                    .into_response();
            }
        };
        req.error_rules_json = serde_json::to_string(&norm).unwrap_or_else(|_| "[]".into());
    }

    match state.storage.save_llm_profile(&req) {
        Ok(mut p) => {
            p.api_key.clear();
            state.rebuild_llm_pool();
            Json(p).into_response()
        }
        Err(e) => (
            StatusCode::BAD_REQUEST,
            Json(json!({ "error": e.to_string() })),
        )
            .into_response(),
    }
}

pub async fn activate_profile(
    State(state): State<AppState>,
    Path(id): Path<i64>,
) -> impl IntoResponse {
    match state.storage.activate_llm_profile(id) {
        Ok(true) => {
            state.rebuild_llm_pool();
            Json(json!({ "ok": true })).into_response()
        }
        Ok(false) => (
            StatusCode::NOT_FOUND,
            Json(json!({ "error": "profile not found" })),
        )
            .into_response(),
        Err(e) => (
            StatusCode::INTERNAL_SERVER_ERROR,
            Json(json!({ "error": e.to_string() })),
        )
            .into_response(),
    }
}

pub async fn delete_profile(
    State(state): State<AppState>,
    Path(id): Path<i64>,
) -> impl IntoResponse {
    match state.storage.delete_llm_profile(id) {
        Ok(true) => {
            state.rebuild_llm_pool();
            Json(json!({ "deleted": true })).into_response()
        }
        Ok(false) => (
            StatusCode::NOT_FOUND,
            Json(json!({ "error": "profile not found" })),
        )
            .into_response(),
        Err(e) => (
            StatusCode::INTERNAL_SERVER_ERROR,
            Json(json!({ "error": e.to_string() })),
        )
            .into_response(),
    }
}

pub async fn save_global_error_rules(
    State(state): State<AppState>,
    Json(req): Json<SaveErrorRulesReq>,
) -> impl IntoResponse {
    let norm = match normalize_rules(&req.rules) {
        Ok(r) => r,
        Err(e) => {
            return (
                StatusCode::BAD_REQUEST,
                Json(json!({ "error": e.to_string() })),
            )
                .into_response();
        }
    };
    let raw = serde_json::to_string(&norm).unwrap_or_else(|_| "[]".into());
    match state.storage.set_setting(SETTING_GLOBAL_RETRY_RULES, &raw) {
        Ok(()) => {
            state.rebuild_llm_pool();
            Json(json!({ "rules": norm })).into_response()
        }
        Err(e) => (
            StatusCode::INTERNAL_SERVER_ERROR,
            Json(json!({ "error": e.to_string() })),
        )
            .into_response(),
    }
}

pub async fn reset_health(State(state): State<AppState>) -> impl IntoResponse {
    state.health.reset_all();
    Json(json!({ "ok": true }))
}
