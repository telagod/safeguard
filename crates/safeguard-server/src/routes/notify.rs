use axum::Json;
use axum::extract::{Path, Query, State};
use axum::http::StatusCode;
use axum::response::IntoResponse;
use safeguard_notify::{mask_channel_config, merge_channel_config_safe};
use safeguard_storage::notify::SaveNotifyChannel;
use serde::Deserialize;
use serde_json::{Value, json};

use crate::state::AppState;

#[derive(Deserialize)]
pub struct DeliveriesQuery {
    pub channel_id: Option<i64>,
    pub status: Option<String>,
    pub limit: Option<usize>,
}

pub async fn list_channels(State(state): State<AppState>) -> impl IntoResponse {
    match state.storage.list_notify_channels() {
        Ok(items) => {
            let masked: Vec<Value> = items
                .into_iter()
                .map(|ch| {
                    let raw: Value =
                        serde_json::from_str(&ch.config_json).unwrap_or_else(|_| json!({}));
                    json!({
                        "id": ch.id,
                        "name": ch.name,
                        "kind": ch.kind,
                        "enabled": ch.enabled,
                        "mode": ch.mode,
                        "min_severity": ch.min_severity,
                        "rate_per_min": ch.rate_per_min,
                        "include_kw": ch.include_kw,
                        "exclude_kw": ch.exclude_kw,
                        "on_status_change": ch.on_status_change,
                        "config": mask_channel_config(&raw),
                        "updated_at": ch.updated_at
                    })
                })
                .collect();
            Json(json!({ "items": masked })).into_response()
        }
        Err(e) => (
            StatusCode::INTERNAL_SERVER_ERROR,
            Json(json!({ "error": e.to_string() })),
        )
            .into_response(),
    }
}

pub async fn create_channel(
    State(state): State<AppState>,
    Json(req): Json<SaveNotifyChannel>,
) -> impl IntoResponse {
    match state.storage.save_notify_channel(None, &req) {
        Ok(ch) => (StatusCode::CREATED, Json(mask_channel_row(ch))).into_response(),
        Err(e) => (
            StatusCode::BAD_REQUEST,
            Json(json!({ "error": e.to_string() })),
        )
            .into_response(),
    }
}

pub async fn update_channel(
    State(state): State<AppState>,
    Path(id): Path<i64>,
    Json(mut req): Json<SaveNotifyChannel>,
) -> impl IntoResponse {
    let existing = match state.storage.get_notify_channel(id) {
        Ok(Some(c)) => c,
        Ok(None) => {
            return (
                StatusCode::NOT_FOUND,
                Json(json!({ "error": "channel not found" })),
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
    let old_cfg: Value =
        serde_json::from_str(&existing.config_json).unwrap_or_else(|_| json!({}));
    let new_cfg: Value = match serde_json::from_str(&req.config_json) {
        Ok(v) => v,
        Err(e) => {
            return (
                StatusCode::BAD_REQUEST,
                Json(json!({ "error": format!("invalid config_json: {e}") })),
            )
                .into_response();
        }
    };
    let merged = match merge_channel_config_safe(&old_cfg, &new_cfg) {
        Ok(m) => m,
        Err(msg) => {
            return (StatusCode::BAD_REQUEST, Json(json!({ "error": msg }))).into_response();
        }
    };
    req.config_json = merged.to_string();

    match state.storage.save_notify_channel(Some(id), &req) {
        Ok(ch) => Json(mask_channel_row(ch)).into_response(),
        Err(e) => (
            StatusCode::BAD_REQUEST,
            Json(json!({ "error": e.to_string() })),
        )
            .into_response(),
    }
}

pub async fn delete_channel(
    State(state): State<AppState>,
    Path(id): Path<i64>,
) -> impl IntoResponse {
    match state.storage.delete_notify_channel(id) {
        Ok(true) => Json(json!({ "deleted": true })).into_response(),
        Ok(false) => (
            StatusCode::NOT_FOUND,
            Json(json!({ "error": "channel not found" })),
        )
            .into_response(),
        Err(e) => (
            StatusCode::INTERNAL_SERVER_ERROR,
            Json(json!({ "error": e.to_string() })),
        )
            .into_response(),
    }
}

pub async fn test_channel(
    State(state): State<AppState>,
    Path(id): Path<i64>,
) -> impl IntoResponse {
    let ch = match state.storage.get_notify_channel(id) {
        Ok(Some(c)) => c,
        Ok(None) => {
            return (
                StatusCode::NOT_FOUND,
                Json(json!({ "error": "channel not found" })),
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
    match state.notify.send_test(&ch).await {
        Ok(()) => Json(json!({ "ok": true })).into_response(),
        Err(e) => (
            StatusCode::BAD_GATEWAY,
            Json(json!({ "error": e })),
        )
            .into_response(),
    }
}

pub async fn list_deliveries(
    State(state): State<AppState>,
    Query(q): Query<DeliveriesQuery>,
) -> impl IntoResponse {
    match state
        .storage
        .list_notify_deliveries(q.channel_id, q.status.as_deref(), q.limit.unwrap_or(100))
    {
        Ok(items) => Json(json!({ "items": items })).into_response(),
        Err(e) => (
            StatusCode::INTERNAL_SERVER_ERROR,
            Json(json!({ "error": e.to_string() })),
        )
            .into_response(),
    }
}

pub async fn retry_delivery(
    State(state): State<AppState>,
    Path(id): Path<i64>,
) -> impl IntoResponse {
    match state.storage.retry_delivery(id) {
        Ok(true) => Json(json!({ "ok": true })).into_response(),
        Ok(false) => (
            StatusCode::NOT_FOUND,
            Json(json!({ "error": "delivery not found" })),
        )
            .into_response(),
        Err(e) => (
            StatusCode::INTERNAL_SERVER_ERROR,
            Json(json!({ "error": e.to_string() })),
        )
            .into_response(),
    }
}

fn mask_channel_row(ch: safeguard_storage::notify::NotifyChannel) -> Value {
    let raw: Value = serde_json::from_str(&ch.config_json).unwrap_or_else(|_| json!({}));
    json!({
        "id": ch.id,
        "name": ch.name,
        "kind": ch.kind,
        "enabled": ch.enabled,
        "mode": ch.mode,
        "min_severity": ch.min_severity,
        "rate_per_min": ch.rate_per_min,
        "include_kw": ch.include_kw,
        "exclude_kw": ch.exclude_kw,
        "on_status_change": ch.on_status_change,
        "config": mask_channel_config(&raw),
        "updated_at": ch.updated_at
    })
}
