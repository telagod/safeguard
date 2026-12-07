use axum::Json;
use axum::extract::{Path, Query, State};
use axum::http::StatusCode;
use axum::response::IntoResponse;
use safeguard_core::asset::{AssetFilter, AssetInput, AssetKind, ScopeKind};
use safeguard_storage::assets::BatchUpsertOptions;
use serde::Deserialize;
use serde_json::json;

use crate::state::AppState;

#[derive(Deserialize)]
pub struct AssetQuery {
    pub kind: Option<String>,
    pub company_id: Option<i64>,
    pub task_id: Option<i64>,
    pub collection_id: Option<i64>,
    pub q: Option<String>,
    pub cursor_id: Option<i64>,
    pub limit: Option<usize>,
    pub offset: Option<usize>,
}

#[derive(Deserialize)]
pub struct BatchUpsertReq {
    pub assets: Vec<AssetInput>,
    pub task_id: Option<i64>,
    pub collection_id: Option<i64>,
    #[serde(default = "default_true")]
    pub link_parents: bool,
}

fn default_true() -> bool {
    true
}

#[derive(Deserialize)]
pub struct DeleteAssetsReq {
    pub ids: Vec<i64>,
}

#[derive(Deserialize)]
pub struct CreateCompanyReq {
    pub name: String,
}

#[derive(Deserialize)]
pub struct AddScopeReq {
    pub kind: String,
    pub value: String,
}

pub async fn list_assets(
    State(state): State<AppState>,
    Query(q): Query<AssetQuery>,
) -> impl IntoResponse {
    let kind = q.kind.as_deref().and_then(|s| AssetKind::parse_str(s).ok());
    let filter = AssetFilter {
        kind,
        company_id: q.company_id,
        task_id: q.task_id,
        collection_id: q.collection_id,
        query: q.q,
        cursor_id: q.cursor_id,
        limit: q.limit,
        offset: q.offset,
    };
    match state.storage.list_assets(&filter) {
        Ok(items) => Json(json!({ "items": items })).into_response(),
        Err(e) => (
            StatusCode::INTERNAL_SERVER_ERROR,
            Json(json!({ "error": e.to_string() })),
        )
            .into_response(),
    }
}

pub async fn counts(
    State(state): State<AppState>,
    Query(q): Query<AssetQuery>,
) -> impl IntoResponse {
    match state.storage.asset_counts(q.company_id) {
        Ok(c) => Json(c).into_response(),
        Err(e) => (
            StatusCode::INTERNAL_SERVER_ERROR,
            Json(json!({ "error": e.to_string() })),
        )
            .into_response(),
    }
}

pub async fn batch_upsert(
    State(state): State<AppState>,
    Json(req): Json<BatchUpsertReq>,
) -> impl IntoResponse {
    match state.storage.upsert_assets_batch(
        &req.assets,
        &BatchUpsertOptions {
            task_id: req.task_id,
            collection_id: req.collection_id,
            link_parents: req.link_parents,
            ..Default::default()
        },
    ) {
        Ok(rep) => Json(rep).into_response(),
        Err(e) => (
            StatusCode::BAD_REQUEST,
            Json(json!({ "error": e.to_string() })),
        )
            .into_response(),
    }
}

pub async fn delete_assets(
    State(state): State<AppState>,
    Json(req): Json<DeleteAssetsReq>,
) -> impl IntoResponse {
    match state.storage.delete_assets(&req.ids) {
        Ok(n) => Json(json!({ "deleted": n })).into_response(),
        Err(e) => (
            StatusCode::INTERNAL_SERVER_ERROR,
            Json(json!({ "error": e.to_string() })),
        )
            .into_response(),
    }
}

pub async fn list_companies(State(state): State<AppState>) -> impl IntoResponse {
    match state.storage.list_companies() {
        Ok(items) => Json(json!({ "items": items })).into_response(),
        Err(e) => (
            StatusCode::INTERNAL_SERVER_ERROR,
            Json(json!({ "error": e.to_string() })),
        )
            .into_response(),
    }
}

pub async fn create_company(
    State(state): State<AppState>,
    Json(req): Json<CreateCompanyReq>,
) -> impl IntoResponse {
    match state.storage.create_company(&req.name) {
        Ok(c) => (StatusCode::CREATED, Json(c)).into_response(),
        Err(e) => (
            StatusCode::BAD_REQUEST,
            Json(json!({ "error": e.to_string() })),
        )
            .into_response(),
    }
}

pub async fn add_company_scope(
    State(state): State<AppState>,
    Path(id): Path<i64>,
    Json(req): Json<AddScopeReq>,
) -> impl IntoResponse {
    let kind = match ScopeKind::parse_str(&req.kind) {
        Ok(k) => k,
        Err(e) => {
            return (
                StatusCode::BAD_REQUEST,
                Json(json!({ "error": e.to_string() })),
            )
                .into_response();
        }
    };
    match state.storage.add_company_scope(id, kind, &req.value) {
        Ok(s) => (StatusCode::CREATED, Json(s)).into_response(),
        Err(e) => (
            StatusCode::BAD_REQUEST,
            Json(json!({ "error": e.to_string() })),
        )
            .into_response(),
    }
}

pub async fn reattribute(State(state): State<AppState>) -> impl IntoResponse {
    match state.storage.reattribute_assets() {
        Ok(updated) => Json(json!({ "reattributed": updated })).into_response(),
        Err(e) => (
            StatusCode::INTERNAL_SERVER_ERROR,
            Json(json!({ "error": e.to_string() })),
        )
            .into_response(),
    }
}

#[derive(Deserialize)]
pub struct EnrichReq {
    pub asset_ids: Option<Vec<i64>>,
    #[serde(default = "default_enrich_limit")]
    pub limit: usize,
    #[serde(default = "default_enrich_conc")]
    pub concurrency: usize,
}

fn default_enrich_limit() -> usize {
    100
}
fn default_enrich_conc() -> usize {
    32
}

pub async fn enrich(
    State(state): State<AppState>,
    Json(req): Json<EnrichReq>,
) -> impl IntoResponse {
    match safeguard_agent::enrich::enrich_assets(
        state.storage.clone(),
        state.http_client.clone(),
        req.asset_ids,
        req.limit,
        req.concurrency,
    )
    .await
    {
        Ok(rep) => Json(rep).into_response(),
        Err(e) => (
            StatusCode::INTERNAL_SERVER_ERROR,
            Json(json!({ "error": e })),
        )
            .into_response(),
    }
}

pub async fn list_collections(State(state): State<AppState>) -> impl IntoResponse {
    match state.storage.list_collections() {
        Ok(items) => Json(json!({ "items": items })).into_response(),
        Err(e) => (
            StatusCode::INTERNAL_SERVER_ERROR,
            Json(json!({ "error": e.to_string() })),
        )
            .into_response(),
    }
}
