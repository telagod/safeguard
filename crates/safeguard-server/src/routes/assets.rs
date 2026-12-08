use axum::Json;
use axum::extract::{Path, Query, State};
use axum::http::StatusCode;
use axum::response::IntoResponse;
use safeguard_core::asset::{AssetCategory, AssetFilter, AssetInput, AssetKind, ScopeKind};
use safeguard_core::text::truncate_utf8;
use safeguard_storage::assets::BatchUpsertOptions;
use serde::Deserialize;
use serde_json::json;

use crate::state::AppState;

#[derive(Deserialize)]
pub struct AssetQuery {
    pub kind: Option<String>,
    pub category: Option<String>,
    pub triage_status: Option<String>,
    pub tag: Option<String>,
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
    let kind = match q.kind.as_deref().map(str::trim).filter(|s| !s.is_empty()) {
        Some(raw) => match AssetKind::parse_str(raw) {
            Ok(k) => Some(k),
            Err(e) => {
                return (
                    StatusCode::BAD_REQUEST,
                    Json(json!({ "error": e.to_string() })),
                )
                    .into_response();
            }
        },
        None => None,
    };
    let category = match q.category.as_deref().map(str::trim).filter(|s| !s.is_empty()) {
        Some(raw) => match AssetCategory::parse_str(raw) {
            Ok(c) => Some(c),
            Err(e) => {
                return (
                    StatusCode::BAD_REQUEST,
                    Json(json!({ "error": e.to_string() })),
                )
                    .into_response();
            }
        },
        None => None,
    };
    let filter = AssetFilter {
        kind,
        category,
        triage_status: q.triage_status,
        tag: q.tag,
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
        Ok(rep) => {
            state.invalidate_summary_cache();
            Json(rep).into_response()
        }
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
        Ok(n) => {
            state.invalidate_summary_cache();
            Json(json!({ "deleted": n })).into_response()
        }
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
        Ok(rep) => {
            state.invalidate_summary_cache();
            Json(rep).into_response()
        }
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

pub async fn taxonomy(
    State(state): State<AppState>,
    Query(q): Query<AssetQuery>,
) -> impl IntoResponse {
    match state.storage.asset_taxonomy_summary(q.company_id) {
        Ok(categories) => Json(json!({
            "categories": categories,
            "meta": AssetCategory::all_meta(),
        }))
        .into_response(),
        Err(e) => (
            StatusCode::INTERNAL_SERVER_ERROR,
            Json(json!({ "error": e.to_string() })),
        )
            .into_response(),
    }
}

#[derive(Deserialize)]
pub struct BatchTriageReq {
    pub asset_ids: Vec<i64>,
    pub category: Option<String>,
    pub triage_status: Option<String>,
    pub tags: Option<Vec<String>>,
}

pub async fn batch_triage(
    State(state): State<AppState>,
    Json(req): Json<BatchTriageReq>,
) -> impl IntoResponse {
    let cat = match req.category.as_deref() {
        Some(raw) if !raw.trim().is_empty() => match AssetCategory::parse_str(raw) {
            Ok(c) => Some(c),
            Err(e) => {
                return (
                    StatusCode::BAD_REQUEST,
                    Json(json!({ "error": e.to_string() })),
                )
                    .into_response();
            }
        },
        _ => None,
    };
    match state.storage.batch_update_assets_triage(
        &req.asset_ids,
        cat,
        req.triage_status.as_deref(),
        req.tags.as_deref(),
    ) {
        Ok(updated) => {
            state.invalidate_summary_cache();
            Json(json!({ "updated": updated })).into_response()
        }
        Err(e) => (
            StatusCode::BAD_REQUEST,
            Json(json!({ "error": e.to_string() })),
        )
            .into_response(),
    }
}

pub async fn reclassify(State(state): State<AppState>) -> impl IntoResponse {
    match state.storage.reclassify_unlocked_assets() {
        Ok(updated) => Json(json!({ "reclassified": updated })).into_response(),
        Err(e) => (
            StatusCode::INTERNAL_SERVER_ERROR,
            Json(json!({ "error": e.to_string() })),
        )
            .into_response(),
    }
}

#[derive(Deserialize)]
pub struct AssetsDispatchReq {
    pub asset_ids: Vec<i64>,
    #[serde(default)]
    pub title: String,
    pub goal: String,
    pub agent_key: Option<String>,
    #[serde(default = "default_dispatch_workers")]
    pub max_workers: usize,
}

fn default_dispatch_workers() -> usize {
    3
}

pub async fn dispatch_assets(
    State(state): State<AppState>,
    Json(req): Json<AssetsDispatchReq>,
) -> impl IntoResponse {
    if req.asset_ids.is_empty() {
        return (
            StatusCode::BAD_REQUEST,
            Json(json!({ "error": "请先选择至少一个资产" })),
        )
            .into_response();
    }
    let goal = req.goal.trim();
    if goal.is_empty() {
        return (
            StatusCode::BAD_REQUEST,
            Json(json!({ "error": "任务目标不能为空" })),
        )
            .into_response();
    }
    let title = if req.title.trim().is_empty() {
        truncate_utf8(goal, 48).to_string()
    } else {
        req.title.trim().to_string()
    };
    let agent_key = req
        .agent_key
        .as_deref()
        .map(str::trim)
        .filter(|s| !s.is_empty())
        .unwrap_or("worker");
    let max_workers = req.max_workers.clamp(1, 64);
    match state.storage.create_task_full(
        &title,
        goal,
        "",
        max_workers,
        &[],
        &req.asset_ids,
        0,
        agent_key,
    ) {
        Ok(task) => {
            let _ = state.engine.start_task(task.id).await;
            (
                StatusCode::CREATED,
                Json(json!({ "task": task, "attached_assets": req.asset_ids.len() })),
            )
                .into_response()
        }
        Err(e) => (
            StatusCode::BAD_REQUEST,
            Json(json!({ "error": e.to_string() })),
        )
            .into_response(),
    }
}
