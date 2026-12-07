use axum::Json;
use axum::extract::{Path, Query, State};
use axum::http::StatusCode;
use axum::response::IntoResponse;
use safeguard_storage::traffic::TrafficFilter;
use serde::Deserialize;
use serde_json::json;

use crate::state::AppState;

#[derive(Deserialize)]
pub struct TrafficQuery {
    pub host: Option<String>,
    pub method: Option<String>,
    pub status: Option<u16>,
    pub q: Option<String>,
    pub limit: Option<usize>,
    pub offset: Option<usize>,
}

#[derive(Deserialize)]
pub struct PruneReq {
    pub max_bytes: Option<u64>,
}

#[derive(Deserialize)]
pub struct BlobQuery {
    #[serde(default)]
    pub offset: usize,
    pub limit: Option<usize>,
}

pub async fn list(
    State(state): State<AppState>,
    Query(q): Query<TrafficQuery>,
) -> impl IntoResponse {
    let filter = TrafficFilter {
        host: q.host,
        method: q.method,
        status: q.status,
        query: q.q,
        limit: q.limit,
        offset: q.offset,
    };
    match state.storage.list_traffic(&filter) {
        Ok(items) => Json(json!({ "items": items })).into_response(),
        Err(e) => (
            StatusCode::INTERNAL_SERVER_ERROR,
            Json(json!({ "error": e.to_string() })),
        )
            .into_response(),
    }
}

pub async fn detail(State(state): State<AppState>, Path(id): Path<i64>) -> impl IntoResponse {
    match state.storage.get_traffic_detail(id) {
        Ok(Some(d)) => Json(d).into_response(),
        Ok(None) => (
            StatusCode::NOT_FOUND,
            Json(json!({ "error": "traffic exchange not found" })),
        )
            .into_response(),
        Err(e) => (
            StatusCode::INTERNAL_SERVER_ERROR,
            Json(json!({ "error": e.to_string() })),
        )
            .into_response(),
    }
}

pub async fn prune(
    State(state): State<AppState>,
    Json(req): Json<PruneReq>,
) -> impl IntoResponse {
    match state.storage.prune_traffic_to_quota(req.max_bytes) {
        Ok(evicted) => Json(json!({ "evicted": evicted })).into_response(),
        Err(e) => (
            StatusCode::INTERNAL_SERVER_ERROR,
            Json(json!({ "error": e.to_string() })),
        )
            .into_response(),
    }
}

pub async fn blob(
    State(state): State<AppState>,
    Path(hash): Path<String>,
    Query(q): Query<BlobQuery>,
) -> impl IntoResponse {
    match state
        .storage
        .read_traffic_blob_slice(&hash, q.offset, q.limit.unwrap_or(16384))
    {
        Ok((content, total_bytes, truncated)) => Json(json!({
            "hash": hash,
            "content": content,
            "total_bytes": total_bytes,
            "truncated": truncated,
        }))
        .into_response(),
        Err(safeguard_storage::StorageError::NotFound(e)) => (
            StatusCode::NOT_FOUND,
            Json(json!({ "error": e })),
        )
            .into_response(),
        Err(e) => (
            StatusCode::BAD_REQUEST,
            Json(json!({ "error": e.to_string() })),
        )
            .into_response(),
    }
}
