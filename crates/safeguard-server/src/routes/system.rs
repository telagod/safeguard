use axum::Json;
use axum::extract::State;
use axum::http::{StatusCode, header};
use axum::response::IntoResponse;
use safeguard_core::skills::load_skills;
use serde_json::json;

use crate::state::AppState;

const CONSOLE_HTML: &str = include_str!("../console.html");

pub async fn console() -> impl IntoResponse {
    (
        [
            (header::CONTENT_TYPE, "text/html; charset=utf-8"),
            (header::CACHE_CONTROL, "no-cache"),
            (header::X_CONTENT_TYPE_OPTIONS, "nosniff"),
        ],
        CONSOLE_HTML,
    )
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
