use axum::Json;
use axum::extract::{Path, State};
use axum::http::{HeaderMap, StatusCode, header};
use axum::response::{IntoResponse, Response};
use safeguard_core::skills::load_skills;
use serde::Deserialize;
use serde_json::json;

use crate::console_assets::{INDEX_ETAG, INDEX_HTML, get_asset};
use crate::routes::ApiError;
use crate::state::AppState;

fn etag_matches(headers: &HeaderMap, expected: &str) -> bool {
    let Some(raw) = headers.get(header::IF_NONE_MATCH).and_then(|v| v.to_str().ok()) else {
        return false;
    };
    raw.split(',').any(|part| {
        let tag = part.trim();
        let norm = tag.strip_prefix("W/").unwrap_or(tag);
        norm == expected || norm == "*"
    })
}

pub async fn console(headers: HeaderMap) -> Response {
    if etag_matches(&headers, INDEX_ETAG) {
        return (
            StatusCode::NOT_MODIFIED,
            [
                (header::ETAG, INDEX_ETAG),
                (header::CACHE_CONTROL, "no-cache"),
                (header::X_CONTENT_TYPE_OPTIONS, "nosniff"),
            ],
        )
            .into_response();
    }
    (
        StatusCode::OK,
        [
            (header::CONTENT_TYPE, "text/html; charset=utf-8"),
            (header::CACHE_CONTROL, "no-cache"),
            (header::ETAG, INDEX_ETAG),
            (header::X_CONTENT_TYPE_OPTIONS, "nosniff"),
        ],
        INDEX_HTML,
    )
        .into_response()
}

pub async fn console_asset(Path(path): Path<String>) -> Response {
    let rel = path.trim_start_matches('/');
    if rel.is_empty() || rel.contains("..") {
        return StatusCode::NOT_FOUND.into_response();
    }
    let Some((mime, bytes)) = get_asset(rel) else {
        return StatusCode::NOT_FOUND.into_response();
    };
    (
        StatusCode::OK,
        [
            (header::CONTENT_TYPE, mime),
            (header::CACHE_CONTROL, "public, max-age=31536000, immutable"),
            (header::X_CONTENT_TYPE_OPTIONS, "nosniff"),
        ],
        bytes,
    )
        .into_response()
}

pub async fn health(State(state): State<AppState>) -> impl IntoResponse {
    Json(json!({
        "status": "ok",
        "service": "safeguard",
        "version": env!("CARGO_PKG_VERSION"),
        "llm_configured": state.engine.has_provider(),
    }))
}

pub async fn metrics(State(state): State<AppState>) -> impl IntoResponse {
    let storage = match state.storage.stats() {
        Ok(s) => s,
        Err(e) => {
            return (
                StatusCode::INTERNAL_SERVER_ERROR,
                Json(json!({ "error": e.to_string() })),
            )
                .into_response();
        }
    };
    let tokens = state.storage.token_totals().ok();
    let guard_attrib = state.guard.attributions();
    let guard_rules = state.guard.compiled_snapshot().len();
    let sandbox = state.engine.sandbox_stats();
    let token_efficiency = state.engine.token_efficiency_stats();

    Json(json!({
        "storage": storage,
        "tokens": tokens,
        "token_efficiency": token_efficiency,
        "guard": {
            "compiled_rules": guard_rules,
            "attributions": guard_attrib,
            "recent_audit_len": state.guard.recent_audit().len()
        },
        "sandbox": sandbox,
        "rss_bytes": read_rss_bytes()
    }))
    .into_response()
}

pub async fn skills(State(state): State<AppState>) -> impl IntoResponse {
    let items = load_skills(&state.cfg.skill_dir);
    Json(json!({ "items": items }))
}

fn read_rss_bytes() -> Option<u64> {
    let txt = std::fs::read_to_string("/proc/self/status").ok()?;
    for line in txt.lines() {
        if let Some(rest) = line.strip_prefix("VmRSS:") {
            let kb: u64 = rest.split_whitespace().next()?.parse().ok()?;
            return Some(kb * 1024);
        }
    }
    None
}

// ── In-App Hot Update Endpoints ──────────────────────────────────────────

#[derive(Deserialize, Default)]
pub struct CheckUpdateReq {
    pub repo: Option<String>,
}

#[derive(Deserialize, Default)]
pub struct ApplyUpdateReq {
    #[serde(default)]
    pub force: bool,
}

#[derive(Deserialize)]
pub struct UpdateConfigReq {
    pub repo: String,
}

pub async fn get_update_status(State(state): State<AppState>) -> impl IntoResponse {
    Json(state.updater.snapshot())
}

pub async fn check_update(
    State(state): State<AppState>,
    body: Option<Json<CheckUpdateReq>>,
) -> impl IntoResponse {
    let repo_override = body.and_then(|b| b.0.repo);
    let gp = state.effective_global_proxy();
    let proxy = (!gp.trim().is_empty()).then_some(gp);
    match state
        .updater
        .check_update(repo_override.as_deref(), proxy.as_deref())
        .await
    {
        Ok(snap) => Json(snap).into_response(),
        Err(e) => ApiError::bad_request(e).into_response(),
    }
}

pub async fn apply_update(
    State(state): State<AppState>,
    body: Option<Json<ApplyUpdateReq>>,
) -> impl IntoResponse {
    let force = body.map(|b| b.0.force).unwrap_or(false);
    let gp = state.effective_global_proxy();
    let proxy = (!gp.trim().is_empty()).then_some(gp);
    match state.updater.start_apply_update(proxy, force) {
        Ok(snap) => Json(snap).into_response(),
        Err(e) => ApiError::bad_request(e).into_response(),
    }
}

pub async fn save_update_config(
    State(state): State<AppState>,
    Json(req): Json<UpdateConfigReq>,
) -> impl IntoResponse {
    match state.updater.set_repo(&req.repo) {
        Ok(snap) => Json(snap).into_response(),
        Err(e) => ApiError::bad_request(e).into_response(),
    }
}
