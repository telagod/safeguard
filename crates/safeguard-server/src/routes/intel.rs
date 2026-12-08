use axum::Json;
use axum::extract::{Path, Query, State};
use axum::http::StatusCode;
use axum::response::IntoResponse;
use safeguard_core::asset::AssetInput;
use safeguard_storage::assets::BatchUpsertOptions;
use serde::Deserialize;
use serde_json::json;

use crate::routes::ApiError;
use crate::routes::observability::LogsQuery;
use crate::scopesentry::{
    fetch_project_assets, fetch_projects, probe_scopesentry, validate_base_url,
};
use crate::state::AppState;

const SETTING_SCOPESENTRY_URL: &str = "scopesentry.base_url";
const SETTING_SCOPESENTRY_KEY: &str = "scopesentry.api_key";

fn mask_secret(raw: &str) -> String {
    let t = raw.trim();
    if t.is_empty() {
        return String::new();
    }
    let chars: Vec<char> = t.chars().collect();
    if chars.len() <= 6 {
        return "****".to_string();
    }
    let head: String = chars[..3].iter().collect();
    let tail: String = chars[chars.len() - 4..].iter().collect();
    format!("{head}****{tail}")
}

pub async fn delete_collection(
    State(state): State<AppState>,
    Path(id): Path<i64>,
) -> impl IntoResponse {
    match state.storage.delete_collection(id) {
        Ok(true) => Json(json!({ "ok": true })).into_response(),
        Ok(false) => ApiError::not_found("collection not found").into_response(),
        Err(e) => ApiError::from(e).into_response(),
    }
}

pub async fn list_asset_drifts(
    State(state): State<AppState>,
    Query(q): Query<LogsQuery>,
) -> impl IntoResponse {
    match state.storage.list_asset_drifts(q.limit.unwrap_or(100)) {
        Ok(items) => Json(json!({ "items": items })).into_response(),
        Err(e) => ApiError::from(e).into_response(),
    }
}

#[derive(Deserialize)]
pub struct ScopeSentryCredsReq {
    pub base_url: String,
    #[serde(default)]
    pub api_key: String,
}

#[derive(Deserialize)]
pub struct ScopeSentrySyncReq {
    pub project_id: String,
    #[serde(default)]
    pub collection_name: String,
    #[serde(default = "default_sync_limit")]
    pub max_results: usize,
    pub company_id: Option<i64>,
}

fn default_sync_limit() -> usize {
    500
}

fn read_scopesentry_creds(state: &AppState) -> (String, String) {
    let url = state
        .storage
        .get_setting(SETTING_SCOPESENTRY_URL)
        .ok()
        .flatten()
        .unwrap_or_default();
    let key = state
        .storage
        .get_setting(SETTING_SCOPESENTRY_KEY)
        .ok()
        .flatten()
        .unwrap_or_default();
    (url, key)
}

pub async fn scopesentry_status(State(state): State<AppState>) -> impl IntoResponse {
    let (base_url, api_key) = read_scopesentry_creds(&state);
    Json(json!({
        "configured": !base_url.trim().is_empty() && !api_key.trim().is_empty(),
        "base_url": base_url,
        "api_key_hint": mask_secret(&api_key),
    }))
}

pub async fn scopesentry_save_creds(
    State(state): State<AppState>,
    Json(req): Json<ScopeSentryCredsReq>,
) -> impl IntoResponse {
    let clean_url = match validate_base_url(&req.base_url) {
        Ok(u) => u,
        Err(e) => return ApiError::bad_request(e).into_response(),
    };
    let (old_url, old_key) = read_scopesentry_creds(&state);
    let reusing_key = req.api_key.trim().is_empty() || req.api_key.contains("****");
    if reusing_key
        && !old_key.trim().is_empty()
        && !old_url.trim().is_empty()
        && clean_url != old_url.trim().trim_end_matches('/')
    {
        return ApiError::bad_request(
            "修改 ScopeSentry base_url 时必须重新填写 API Key（禁止将已保存密钥发送至新地址）",
        )
        .into_response();
    }
    let key = if reusing_key {
        old_key
    } else {
        req.api_key.trim().to_string()
    };
    if let Err(e) = state
        .storage
        .set_setting(SETTING_SCOPESENTRY_URL, &clean_url)
    {
        return ApiError::from(e).into_response();
    }
    if let Err(e) = state.storage.set_setting(SETTING_SCOPESENTRY_KEY, &key) {
        return ApiError::from(e).into_response();
    }
    let connected = probe_scopesentry(&state.http_client, &clean_url, &key)
        .await
        .is_ok();
    Json(json!({
        "ok": true,
        "connected": connected,
        "base_url": clean_url,
        "api_key_hint": mask_secret(&key),
    }))
    .into_response()
}

pub async fn scopesentry_projects(State(state): State<AppState>) -> impl IntoResponse {
    let (base_url, api_key) = read_scopesentry_creds(&state);
    match fetch_projects(&state.http_client, &base_url, &api_key).await {
        Ok(items) => Json(json!({ "items": items })).into_response(),
        Err(e) => ApiError::new(StatusCode::BAD_GATEWAY, e).into_response(),
    }
}

pub async fn scopesentry_sync(
    State(state): State<AppState>,
    Json(req): Json<ScopeSentrySyncReq>,
) -> impl IntoResponse {
    if req.project_id.trim().is_empty() {
        return ApiError::bad_request("project_id is required").into_response();
    }
    let (base_url, api_key) = read_scopesentry_creds(&state);
    let mut inputs: Vec<AssetInput> = match fetch_project_assets(
        &state.http_client,
        &base_url,
        &api_key,
        &req.project_id,
        req.max_results,
    )
    .await
    {
        Ok(v) => v,
        Err(e) => return ApiError::new(StatusCode::BAD_GATEWAY, e).into_response(),
    };
    for inp in &mut inputs {
        inp.company_id = req.company_id;
    }
    let col_name = if req.collection_name.trim().is_empty() {
        format!("ScopeSentry-{}", req.project_id.trim())
    } else {
        req.collection_name.trim().to_string()
    };
    let col = match state
        .storage
        .ensure_collection(&col_name, "scopesentry", req.project_id.trim())
    {
        Ok(c) => c,
        Err(e) => return ApiError::from(e).into_response(),
    };
    let rep = match state.storage.upsert_assets_batch(
        &inputs,
        &BatchUpsertOptions {
            collection_id: Some(col.id),
            link_parents: true,
            ..Default::default()
        },
    ) {
        Ok(r) => r,
        Err(e) => return ApiError::from(e).into_response(),
    };
    state.invalidate_summary_cache();
    Json(json!({ "collection": col, "report": rep })).into_response()
}
