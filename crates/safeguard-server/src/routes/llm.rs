use std::collections::HashMap;

use axum::Json;
use axum::extract::{Path, State};
use axum::http::StatusCode;
use axum::response::IntoResponse;
use safeguard_llm::{
    ErrorRule, normalize_rules, parse_extra_body, parse_extra_headers, parse_input_modalities,
    parse_reasoning_efforts,
};
use safeguard_storage::llm::SaveLlmProfile;
use serde::Deserialize;
use serde_json::{Value, json};

use crate::state::{AppState, SETTING_GLOBAL_RETRY_RULES};

#[derive(Deserialize)]
pub struct SaveErrorRulesReq {
    pub rules: Vec<ErrorRule>,
}

pub async fn list_profiles(State(state): State<AppState>) -> impl IntoResponse {
    match state.storage.list_llm_profiles(false) {
        Ok(items) => {
            let mut bound_agents: HashMap<String, Vec<Value>> = HashMap::new();
            if let Ok(agents) = state.storage.list_agents() {
                for a in agents {
                    if let Some(pid) = a.llm_profile_id {
                        bound_agents
                            .entry(pid.to_string())
                            .or_default()
                            .push(json!({ "key": a.key, "name": a.name }));
                    }
                }
            }
            let soft_trip_after = state
                .storage
                .get_setting("llm_breaker_soft_trip_after")
                .ok()
                .flatten()
                .and_then(|s| s.trim().parse::<i32>().ok())
                .unwrap_or(3)
                .clamp(1, 20);
            let cooldown_secs = state
                .storage
                .get_setting("llm_breaker_cooldown_secs")
                .ok()
                .flatten()
                .and_then(|s| s.trim().parse::<u64>().ok())
                .unwrap_or(0)
                .min(3600);
            Json(json!({
                "items": items,
                "global_error_rules": state.global_error_rules(),
                "health": state.health.snapshot(),
                "bound_agents": bound_agents,
                "breaker_policy": {
                    "soft_trip_after": soft_trip_after,
                    "cooldown_secs": cooldown_secs,
                }
            }))
            .into_response()
        }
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
    if let Err(e) = parse_extra_headers(&req.extra_headers_json) {
        return (StatusCode::BAD_REQUEST, Json(json!({ "error": e }))).into_response();
    }
    if let Err(e) = parse_extra_body(&req.extra_body_json) {
        return (StatusCode::BAD_REQUEST, Json(json!({ "error": e }))).into_response();
    }
    if let Err(e) = parse_input_modalities(&req.input_modalities_json) {
        return (StatusCode::BAD_REQUEST, Json(json!({ "error": e }))).into_response();
    }
    if let Err(e) = parse_reasoning_efforts(&req.reasoning_efforts_json) {
        return (StatusCode::BAD_REQUEST, Json(json!({ "error": e }))).into_response();
    }

    // Prevent target-change secret exfiltration: when updating an existing profile and reusing its
    // stored api_key (empty or masked), forbid changing base_url or proxy unless a fresh api_key is provided.
    let existing = if let Some(pid) = req.id {
        state.storage.get_llm_profile(pid).ok().flatten()
    } else if !req.name.trim().is_empty() {
        state
            .storage
            .list_llm_profiles(true)
            .ok()
            .and_then(|list| list.into_iter().find(|p| p.name == req.name.trim()))
    } else {
        None
    };
    if let Some(prev) = existing {
        let reusing_stored_key = !prev.api_key.trim().is_empty()
            && (req.api_key.trim().is_empty() || req.api_key.contains("****"));
        let prev_base = prev.base_url.trim().trim_end_matches('/');
        let next_base = req.base_url.trim().trim_end_matches('/');
        let prev_proxy = prev.proxy.trim();
        let next_proxy_raw = req.proxy.trim();
        let prev_proxy_masked = safeguard_storage::llm::mask_proxy_userinfo(prev_proxy);
        if next_proxy_raw == prev_proxy_masked {
            req.proxy = prev.proxy.clone();
        }
        let proxy_changed = req.proxy.trim() != prev_proxy;
        if reusing_stored_key && (next_base != prev_base || proxy_changed) {
            return (
                StatusCode::BAD_REQUEST,
                Json(json!({ "error": "修改 LLM base_url 或 proxy 时必须重新填写 API Key（防止复用已存储密钥泄露至新目标）" })),
            )
                .into_response();
        }
    }

    match state.storage.save_llm_profile(&req) {
        Ok(mut p) => {
            p.api_key.clear();
            p.proxy = safeguard_storage::llm::mask_proxy_userinfo(&p.proxy);
            p.extra_headers_json =
                safeguard_storage::llm::mask_secret_headers_json(&p.extra_headers_json);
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
