use std::collections::HashMap;
use std::convert::Infallible;
use std::path::{Component, Path as StdPath, PathBuf};
use std::sync::{Arc, Mutex};
use std::time::Duration;

use axum::Json;
use axum::extract::{Path, Query, State};
use axum::http::StatusCode;
use axum::response::IntoResponse;
use axum::response::sse::{Event, KeepAlive, Sse};
use futures_util::Stream;
use safeguard_agent::reporter::generate_finding_poc;
use safeguard_agent::tools::{RunCounters, ToolContext, run_custom_tool_dry};
use safeguard_agent::workspace::{task_workspace_root, write_file as ws_write_file};
use safeguard_core::asset::{AssetFilter, AssetInput};
use safeguard_core::skills::load_skills;
use safeguard_llm::{
    ProfileConfig, fetch_remote_models, test_profile_connection,
};
use safeguard_storage::assets::BatchUpsertOptions;
use safeguard_storage::orchestration_ext::SaveCustomTool;
use safeguard_storage::platform_ext::SaveAssetBlockRule;
use safeguard_storage::workflow_ext::{SaveScheduledJob, SaveTaskTemplate};
use serde::Deserialize;
use serde_json::{Value, json};
use tokio::sync::Notify;

use crate::scopesentry::{fetch_project_assets, fetch_projects, probe_scopesentry};
use crate::state::AppState;

const SETTING_DAILY_TOKEN_BUDGET: &str = "llm.daily_token_budget";
const SETTING_SCOPESENTRY_URL: &str = "scopesentry.base_url";
const SETTING_SCOPESENTRY_KEY: &str = "scopesentry.api_key";

fn err_resp(status: StatusCode, msg: impl ToString) -> axum::response::Response {
    (status, Json(json!({ "error": msg.to_string() }))).into_response()
}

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

// ---------- 1. Global Asset Blacklist ----------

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
        Err(e) => err_resp(StatusCode::INTERNAL_SERVER_ERROR, e),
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
                format!("Added/updated blacklist rule '{}' ({} {})", rule.name, rule.kind, rule.pattern),
            );
            (StatusCode::CREATED, Json(rule)).into_response()
        }
        Err(e) => err_resp(StatusCode::BAD_REQUEST, e),
    }
}

pub async fn toggle_blacklist(
    State(state): State<AppState>,
    Path(id): Path<i64>,
    Json(req): Json<ToggleReq>,
) -> impl IntoResponse {
    match state.storage.toggle_asset_block_rule(id, req.enabled) {
        Ok(true) => Json(json!({ "ok": true })).into_response(),
        Ok(false) => err_resp(StatusCode::NOT_FOUND, "blacklist rule not found"),
        Err(e) => err_resp(StatusCode::INTERNAL_SERVER_ERROR, e),
    }
}

pub async fn delete_blacklist(
    State(state): State<AppState>,
    Path(id): Path<i64>,
) -> impl IntoResponse {
    match state.storage.delete_asset_block_rule(id) {
        Ok(true) => Json(json!({ "ok": true })).into_response(),
        Ok(false) => err_resp(StatusCode::NOT_FOUND, "blacklist rule not found"),
        Err(e) => err_resp(StatusCode::INTERNAL_SERVER_ERROR, e),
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

// ---------- 2. LLM Test, Remote Models, Call Records & Token Analytics/Budget ----------

#[derive(Deserialize, Default)]
pub struct LlmProbeReq {
    pub profile_id: Option<i64>,
    pub format: Option<String>,
    pub base_url: Option<String>,
    pub proxy: Option<String>,
    pub model: Option<String>,
    pub api_key: Option<String>,
    pub max_tokens: Option<i32>,
    pub max_tokens_field: Option<String>,
    pub session_header_key: Option<String>,
    pub timeout_secs: Option<i32>,
    pub temperature: Option<f64>,
    pub reasoning_effort: Option<String>,
    pub prompt_cache_mode: Option<String>,
    pub extra_headers_json: Option<String>,
    pub extra_body_json: Option<String>,
    pub input_modalities_json: Option<String>,
    pub reasoning_efforts_json: Option<String>,
}

fn resolve_llm_cfg(state: &AppState, req: &LlmProbeReq) -> Result<ProfileConfig, (StatusCode, String)> {
    let base_prof = if let Some(pid) = req.profile_id {
        state
            .storage
            .get_llm_profile(pid)
            .map_err(|e| (StatusCode::INTERNAL_SERVER_ERROR, e.to_string()))?
            .ok_or_else(|| (StatusCode::NOT_FOUND, format!("llm profile {pid} not found")))?
    } else {
        safeguard_storage::llm::LlmProfile {
            id: 0,
            name: "probe".into(),
            format: "openai".into(),
            base_url: String::new(),
            proxy: String::new(),
            model: String::new(),
            api_key: String::new(),
            api_key_hint: String::new(),
            rate_per_second: 0.0,
            rate_per_minute: 0.0,
            context_window_k: 128,
            max_tokens: 64,
            max_tokens_field: String::new(),
            session_header_key: String::new(),
            priority: 0,
            pool_exclude: false,
            is_default: false,
            streaming: false,
            error_rules_json: "[]".into(),
            timeout_secs: 60,
            temperature: None,
            reasoning_effort: String::new(),
            prompt_cache_mode: "auto".into(),
            extra_headers_json: "{}".into(),
            extra_body_json: "{}".into(),
            input_modalities_json: r#"["text"]"#.into(),
            reasoning_efforts_json: String::new(),
            updated_at: 0,
        }
    };

    let pick = |ov: &Option<String>, cur: String| match ov {
        Some(s) if !s.trim().is_empty() => s.trim().to_string(),
        _ => cur,
    };
    let api_key = match &req.api_key {
        Some(k) if !k.trim().is_empty() && !k.contains("****") => k.trim().to_string(),
        _ => base_prof.api_key,
    };
    let format = pick(&req.format, base_prof.format);
    let model = pick(&req.model, base_prof.model);
    let hdr_raw = req
        .extra_headers_json
        .as_deref()
        .unwrap_or(&base_prof.extra_headers_json);
    let body_raw = req
        .extra_body_json
        .as_deref()
        .unwrap_or(&base_prof.extra_body_json);
    let mod_raw = req
        .input_modalities_json
        .as_deref()
        .unwrap_or(&base_prof.input_modalities_json);
    let eff_raw = req
        .reasoning_efforts_json
        .as_deref()
        .unwrap_or(&base_prof.reasoning_efforts_json);
    let extra_headers = safeguard_llm::parse_extra_headers(hdr_raw)
        .map_err(|e| (StatusCode::BAD_REQUEST, e))?;
    let extra_body = safeguard_llm::parse_extra_body(body_raw)
        .map_err(|e| (StatusCode::BAD_REQUEST, e))?;
    let input_modalities = safeguard_llm::parse_input_modalities(mod_raw)
        .map_err(|e| (StatusCode::BAD_REQUEST, e))?;
    let reasoning_efforts = safeguard_llm::parse_reasoning_efforts(eff_raw)
        .map_err(|e| (StatusCode::BAD_REQUEST, e))?;

    Ok(ProfileConfig {
        id: base_prof.id,
        name: base_prof.name,
        format,
        base_url: pick(&req.base_url, base_prof.base_url),
        proxy: pick(&req.proxy, base_prof.proxy),
        model,
        api_key,
        rate_per_second: base_prof.rate_per_second,
        rate_per_minute: base_prof.rate_per_minute,
        context_window_k: base_prof.context_window_k,
        max_tokens: req.max_tokens.unwrap_or(base_prof.max_tokens),
        max_tokens_field: req
            .max_tokens_field
            .as_deref()
            .map(|s| s.trim().to_string())
            .unwrap_or(base_prof.max_tokens_field),
        session_header_key: req
            .session_header_key
            .as_deref()
            .map(|s| s.trim().to_string())
            .unwrap_or(base_prof.session_header_key),
        streaming: false,
        timeout_secs: req.timeout_secs.unwrap_or(base_prof.timeout_secs),
        temperature: req.temperature.or(base_prof.temperature),
        reasoning_effort: req
            .reasoning_effort
            .as_deref()
            .map(|s| s.trim().to_ascii_lowercase())
            .unwrap_or(base_prof.reasoning_effort),
        prompt_cache_mode: req
            .prompt_cache_mode
            .as_deref()
            .map(|s| s.trim().to_ascii_lowercase())
            .filter(|s| !s.is_empty())
            .unwrap_or(base_prof.prompt_cache_mode),
        extra_headers,
        extra_body,
        input_modalities,
        reasoning_efforts,
    })
}

pub async fn test_llm(
    State(state): State<AppState>,
    Json(req): Json<LlmProbeReq>,
) -> impl IntoResponse {
    let cfg = match resolve_llm_cfg(&state, &req) {
        Ok(c) => c,
        Err((st, e)) => return err_resp(st, e),
    };
    if cfg.model.trim().is_empty() {
        return err_resp(StatusCode::BAD_REQUEST, "model is required for connectivity test");
    }
    match test_profile_connection(&cfg).await {
        Ok((latency_ms, reply, usage)) => Json(json!({
            "ok": true,
            "latency_ms": latency_ms,
            "reply": reply,
            "model": cfg.model,
            "usage": {
                "input_tokens": usage.input_tokens,
                "output_tokens": usage.output_tokens,
                "cache_read_tokens": usage.cache_read_tokens,
            }
        }))
        .into_response(),
        Err(e) => (
            StatusCode::BAD_GATEWAY,
            Json(json!({ "ok": false, "error": e })),
        )
            .into_response(),
    }
}

pub async fn list_remote_models(
    State(state): State<AppState>,
    Json(req): Json<LlmProbeReq>,
) -> impl IntoResponse {
    let cfg = match resolve_llm_cfg(&state, &req) {
        Ok(c) => c,
        Err((st, e)) => return err_resp(st, e),
    };
    match fetch_remote_models(&cfg).await {
        Ok(models) => Json(json!({ "models": models })).into_response(),
        Err(e) => err_resp(StatusCode::BAD_GATEWAY, e),
    }
}

#[derive(Deserialize)]
pub struct RecordsQuery {
    pub task_id: Option<i64>,
    pub limit: Option<usize>,
}

pub async fn list_llm_records(
    State(state): State<AppState>,
    Query(q): Query<RecordsQuery>,
) -> impl IntoResponse {
    match state.storage.list_llm_call_records(q.task_id, q.limit.unwrap_or(100)) {
        Ok(items) => Json(json!({ "items": items })).into_response(),
        Err(e) => err_resp(StatusCode::INTERNAL_SERVER_ERROR, e),
    }
}

pub async fn get_llm_record(
    State(state): State<AppState>,
    Path(id): Path<i64>,
) -> impl IntoResponse {
    match state.storage.get_llm_call_record(id) {
        Ok(Some(rec)) => Json(rec).into_response(),
        Ok(None) => err_resp(StatusCode::NOT_FOUND, "llm record not found"),
        Err(e) => err_resp(StatusCode::INTERNAL_SERVER_ERROR, e),
    }
}

pub async fn delete_llm_records(
    State(state): State<AppState>,
    Query(q): Query<RecordsQuery>,
) -> impl IntoResponse {
    match state.storage.delete_llm_call_records(q.task_id) {
        Ok(deleted) => Json(json!({ "deleted": deleted })).into_response(),
        Err(e) => err_resp(StatusCode::INTERNAL_SERVER_ERROR, e),
    }
}

#[derive(Deserialize)]
pub struct DaysQuery {
    pub days: Option<usize>,
}

fn read_daily_budget(state: &AppState) -> i64 {
    state
        .storage
        .get_setting(SETTING_DAILY_TOKEN_BUDGET)
        .ok()
        .flatten()
        .and_then(|s| s.trim().parse::<i64>().ok())
        .filter(|&v| v > 0)
        .unwrap_or(0)
}

pub async fn daily_tokens(
    State(state): State<AppState>,
    Query(q): Query<DaysQuery>,
) -> impl IntoResponse {
    let items = match state.storage.daily_token_stats(q.days.unwrap_or(14)) {
        Ok(v) => v,
        Err(e) => return err_resp(StatusCode::INTERNAL_SERVER_ERROR, e),
    };
    let today_total = state.storage.today_total_tokens().unwrap_or(0);
    let daily_budget = read_daily_budget(&state);
    Json(json!({
        "items": items,
        "today_total": today_total,
        "daily_budget": daily_budget,
    }))
    .into_response()
}

pub async fn tokens_by_model(
    State(state): State<AppState>,
    Query(q): Query<RecordsQuery>,
) -> impl IntoResponse {
    match state.storage.token_stats_by_model(q.task_id) {
        Ok(items) => Json(json!({ "items": items })).into_response(),
        Err(e) => err_resp(StatusCode::INTERNAL_SERVER_ERROR, e),
    }
}

pub async fn get_token_budget(State(state): State<AppState>) -> impl IntoResponse {
    Json(json!({
        "daily_token_budget": read_daily_budget(&state),
        "today_total": state.storage.today_total_tokens().unwrap_or(0),
    }))
}

#[derive(Deserialize)]
pub struct SetBudgetReq {
    pub daily_token_budget: i64,
}

pub async fn set_token_budget(
    State(state): State<AppState>,
    Json(req): Json<SetBudgetReq>,
) -> impl IntoResponse {
    if req.daily_token_budget < 0 {
        return err_resp(StatusCode::BAD_REQUEST, "daily_token_budget must be >= 0");
    }
    if let Err(e) = state
        .storage
        .set_setting(SETTING_DAILY_TOKEN_BUDGET, &req.daily_token_budget.to_string())
    {
        return err_resp(StatusCode::INTERNAL_SERVER_ERROR, e);
    }
    Json(json!({
        "daily_token_budget": req.daily_token_budget,
        "today_total": state.storage.today_total_tokens().unwrap_or(0),
    }))
    .into_response()
}

// ---------- 3. Cross-Task Command Audit & Live Server Logs ----------

#[derive(Deserialize)]
pub struct CommandsQuery {
    pub task_id: Option<i64>,
    pub tool: Option<String>,
    pub limit: Option<usize>,
}

pub async fn list_commands(
    State(state): State<AppState>,
    Query(q): Query<CommandsQuery>,
) -> impl IntoResponse {
    match state
        .storage
        .list_commands(q.task_id, q.tool.as_deref(), q.limit.unwrap_or(100))
    {
        Ok(items) => Json(json!({ "items": items })).into_response(),
        Err(e) => err_resp(StatusCode::INTERNAL_SERVER_ERROR, e),
    }
}

pub async fn tool_stats(State(state): State<AppState>) -> impl IntoResponse {
    match state.storage.tool_call_stats() {
        Ok(items) => Json(json!({ "items": items })).into_response(),
        Err(e) => err_resp(StatusCode::INTERNAL_SERVER_ERROR, e),
    }
}

#[derive(Deserialize)]
pub struct LogsQuery {
    pub limit: Option<usize>,
}

pub async fn list_logs(
    State(state): State<AppState>,
    Query(q): Query<LogsQuery>,
) -> impl IntoResponse {
    Json(json!({ "items": state.logs.recent(q.limit.unwrap_or(200)) }))
}

pub async fn stream_logs(
    State(state): State<AppState>,
) -> Sse<impl Stream<Item = Result<Event, Infallible>>> {
    let rx = state.logs.subscribe();
    let stream = futures_util::stream::unfold(rx, |mut rx| async move {
        loop {
            match rx.recv().await {
                Ok(entry) => {
                    let data = serde_json::to_string(&entry).unwrap_or_default();
                    return Some((Ok(Event::default().data(data)), rx));
                }
                Err(tokio::sync::broadcast::error::RecvError::Lagged(_)) => continue,
                Err(tokio::sync::broadcast::error::RecvError::Closed) => return None,
            }
        }
    });
    Sse::new(stream).keep_alive(KeepAlive::new().interval(Duration::from_secs(15)))
}

// ---------- 4. Findings Groups, Asset Tree, PoC Generator & Traffic Edit ----------

#[derive(Deserialize)]
pub struct OptionalTaskQuery {
    pub task_id: Option<i64>,
}

#[derive(Deserialize)]
pub struct PocQuery {
    #[serde(default = "default_curl")]
    pub lang: String,
}

fn default_curl() -> String {
    "curl".into()
}

#[derive(Deserialize)]
pub struct PatchFindingTrafficReq {
    #[serde(default)]
    pub note: String,
    pub sort_order: Option<i32>,
}

pub async fn finding_groups(
    State(state): State<AppState>,
    Query(q): Query<OptionalTaskQuery>,
) -> impl IntoResponse {
    match state.storage.list_finding_groups(q.task_id) {
        Ok(items) => Json(json!({ "items": items })).into_response(),
        Err(e) => err_resp(StatusCode::INTERNAL_SERVER_ERROR, e),
    }
}

pub async fn finding_asset_tree(
    State(state): State<AppState>,
    Query(q): Query<OptionalTaskQuery>,
) -> impl IntoResponse {
    match state.storage.list_finding_asset_tree(q.task_id) {
        Ok(items) => Json(json!({ "items": items })).into_response(),
        Err(e) => err_resp(StatusCode::INTERNAL_SERVER_ERROR, e),
    }
}

pub async fn finding_poc(
    State(state): State<AppState>,
    Path(id): Path<i64>,
    Query(q): Query<PocQuery>,
) -> impl IntoResponse {
    let lang = if q.lang.eq_ignore_ascii_case("python") {
        "python"
    } else {
        "curl"
    };
    match generate_finding_poc(&state.storage, id, lang) {
        Ok(script) => Json(json!({ "lang": lang, "script": script })).into_response(),
        Err(e) => err_resp(StatusCode::NOT_FOUND, e),
    }
}

pub async fn patch_finding_traffic(
    State(state): State<AppState>,
    Path((fid, tid)): Path<(i64, i64)>,
    Json(req): Json<PatchFindingTrafficReq>,
) -> impl IntoResponse {
    match state
        .storage
        .update_finding_traffic_note(fid, tid, &req.note, req.sort_order)
    {
        Ok(true) => Json(json!({ "ok": true })).into_response(),
        Ok(false) => err_resp(StatusCode::NOT_FOUND, "pinned traffic link not found"),
        Err(e) => err_resp(StatusCode::INTERNAL_SERVER_ERROR, e),
    }
}

pub async fn unpin_finding_traffic(
    State(state): State<AppState>,
    Path((fid, tid)): Path<(i64, i64)>,
) -> impl IntoResponse {
    match state.storage.unpin_finding_traffic(fid, tid) {
        Ok(true) => Json(json!({ "ok": true })).into_response(),
        Ok(false) => err_resp(StatusCode::NOT_FOUND, "pinned traffic link not found"),
        Err(e) => err_resp(StatusCode::INTERNAL_SERVER_ERROR, e),
    }
}

// ---------- 5. Task Categories, Templates, Metadata, LLM Binding, Batch, Archives & Schedules ----------

#[derive(Deserialize)]
pub struct CategoryNameReq {
    pub name: String,
}

#[derive(Deserialize)]
pub struct BatchCategoryReq {
    pub task_ids: Vec<i64>,
    pub category_id: Option<i64>,
}

#[derive(Deserialize, Default)]
pub struct PatchTaskReq {
    pub title: Option<String>,
    pub goal: Option<String>,
    pub description: Option<String>,
    pub max_workers: Option<usize>,
    pub timeout_seconds: Option<i64>,
    pub token_budget: Option<i64>,
    pub category_id: Option<Option<i64>>,
    pub archived: Option<bool>,
}

#[derive(Deserialize)]
pub struct SetTaskLlmReq {
    pub profile_id: Option<i64>,
}

#[derive(Deserialize)]
pub struct BatchControlReq {
    pub ids: Vec<i64>,
    pub action: String,
}

#[derive(Deserialize)]
pub struct PatchGoalReq {
    pub summary: String,
}

#[derive(Deserialize)]
pub struct ConstraintReq {
    pub kind: String,
    pub text: String,
}

#[derive(Deserialize)]
pub struct ScopeReq {
    pub kind: String,
    pub value: String,
}

#[derive(Deserialize)]
pub struct AttachAssetsReq {
    pub asset_ids: Vec<i64>,
}

pub async fn list_categories(State(state): State<AppState>) -> impl IntoResponse {
    match state.storage.list_task_categories() {
        Ok(items) => Json(json!({ "items": items })).into_response(),
        Err(e) => err_resp(StatusCode::INTERNAL_SERVER_ERROR, e),
    }
}

pub async fn create_category(
    State(state): State<AppState>,
    Json(req): Json<CategoryNameReq>,
) -> impl IntoResponse {
    match state.storage.create_task_category(&req.name) {
        Ok(c) => (StatusCode::CREATED, Json(c)).into_response(),
        Err(e) => err_resp(StatusCode::BAD_REQUEST, e),
    }
}

pub async fn update_category(
    State(state): State<AppState>,
    Path(id): Path<i64>,
    Json(req): Json<CategoryNameReq>,
) -> impl IntoResponse {
    match state.storage.rename_task_category(id, &req.name) {
        Ok(true) => Json(json!({ "ok": true })).into_response(),
        Ok(false) => err_resp(StatusCode::NOT_FOUND, "category not found"),
        Err(e) => err_resp(StatusCode::BAD_REQUEST, e),
    }
}

pub async fn delete_category(
    State(state): State<AppState>,
    Path(id): Path<i64>,
) -> impl IntoResponse {
    match state.storage.delete_task_category(id) {
        Ok(true) => Json(json!({ "ok": true })).into_response(),
        Ok(false) => err_resp(StatusCode::NOT_FOUND, "category not found"),
        Err(e) => err_resp(StatusCode::INTERNAL_SERVER_ERROR, e),
    }
}

pub async fn batch_set_category(
    State(state): State<AppState>,
    Json(req): Json<BatchCategoryReq>,
) -> impl IntoResponse {
    match state
        .storage
        .set_tasks_category_batch(&req.task_ids, req.category_id)
    {
        Ok(updated) => Json(json!({ "updated": updated })).into_response(),
        Err(e) => err_resp(StatusCode::BAD_REQUEST, e),
    }
}

pub async fn list_templates(State(state): State<AppState>) -> impl IntoResponse {
    match state.storage.list_task_templates() {
        Ok(items) => Json(json!({ "items": items })).into_response(),
        Err(e) => err_resp(StatusCode::INTERNAL_SERVER_ERROR, e),
    }
}

pub async fn create_template(
    State(state): State<AppState>,
    Json(req): Json<SaveTaskTemplate>,
) -> impl IntoResponse {
    match state.storage.create_task_template(&req) {
        Ok(t) => (StatusCode::CREATED, Json(t)).into_response(),
        Err(e) => err_resp(StatusCode::BAD_REQUEST, e),
    }
}

pub async fn update_template(
    State(state): State<AppState>,
    Path(id): Path<i64>,
    Json(req): Json<SaveTaskTemplate>,
) -> impl IntoResponse {
    match state.storage.update_task_template(id, &req) {
        Ok(Some(t)) => Json(t).into_response(),
        Ok(None) => err_resp(StatusCode::NOT_FOUND, "template not found"),
        Err(e) => err_resp(StatusCode::BAD_REQUEST, e),
    }
}

pub async fn delete_template(
    State(state): State<AppState>,
    Path(id): Path<i64>,
) -> impl IntoResponse {
    match state.storage.delete_task_template(id) {
        Ok(true) => Json(json!({ "ok": true })).into_response(),
        Ok(false) => err_resp(StatusCode::NOT_FOUND, "template not found"),
        Err(e) => err_resp(StatusCode::INTERNAL_SERVER_ERROR, e),
    }
}

pub async fn patch_task(
    State(state): State<AppState>,
    Path(id): Path<i64>,
    Json(req): Json<PatchTaskReq>,
) -> impl IntoResponse {
    let has_meta = req.title.is_some()
        || req.goal.is_some()
        || req.description.is_some()
        || req.max_workers.is_some()
        || req.timeout_seconds.is_some()
        || req.token_budget.is_some()
        || req.category_id.is_some();
    if has_meta {
        match state.storage.update_task_metadata(
            id,
            req.title.as_deref(),
            req.goal.as_deref(),
            req.description.as_deref(),
            req.max_workers,
            req.timeout_seconds,
            req.token_budget,
            req.category_id,
        ) {
            Ok(true) => {}
            Ok(false) => return err_resp(StatusCode::NOT_FOUND, "task not found"),
            Err(e) => return err_resp(StatusCode::BAD_REQUEST, e),
        }
    }
    if let Some(arch) = req.archived {
        match state.storage.set_task_archived(id, arch) {
            Ok(true) => {}
            Ok(false) => return err_resp(StatusCode::NOT_FOUND, "task not found"),
            Err(e) => return err_resp(StatusCode::BAD_REQUEST, e),
        }
    }
    state.invalidate_summary_cache();
    match state.storage.get_task(id) {
        Ok(Some(task)) => Json(Some(task)).into_response(),
        Ok(None) => err_resp(StatusCode::NOT_FOUND, "task not found"),
        Err(e) => err_resp(StatusCode::INTERNAL_SERVER_ERROR, e),
    }
}

pub async fn set_task_llm(
    State(state): State<AppState>,
    Path(id): Path<i64>,
    Json(req): Json<SetTaskLlmReq>,
) -> impl IntoResponse {
    match state.storage.set_task_llm_profile(id, req.profile_id) {
        Ok(true) => Json(json!({ "ok": true, "profile_id": req.profile_id })).into_response(),
        Ok(false) => err_resp(StatusCode::NOT_FOUND, "task not found"),
        Err(e) => err_resp(StatusCode::BAD_REQUEST, e),
    }
}

pub async fn batch_control_tasks(
    State(state): State<AppState>,
    Json(req): Json<BatchControlReq>,
) -> impl IntoResponse {
    let action = req.action.trim().to_ascii_lowercase();
    if !matches!(action.as_str(), "pause" | "resume" | "start" | "stop" | "delete") {
        return err_resp(StatusCode::BAD_REQUEST, format!("unknown batch action: {action}"));
    }
    let mut ok_ids = Vec::new();
    let mut errors = Vec::new();
    for tid in req.ids {
        let res = match action.as_str() {
            "pause" => state.engine.pause_task(tid).await.map(|_| true),
            "resume" | "start" => state.engine.resume_task(tid).await.map(|_| true),
            "stop" => state.engine.stop_task(tid).await.map(|_| true),
            "delete" => state.engine.delete_task(tid).await,
            _ => unreachable!(),
        };
        match res {
            Ok(true) => ok_ids.push(tid),
            Ok(false) => errors.push(json!({ "id": tid, "error": "not found" })),
            Err(e) => errors.push(json!({ "id": tid, "error": e.to_string() })),
        }
    }
    Json(json!({ "ok_ids": ok_ids, "errors": errors })).into_response()
}

pub async fn patch_goal(
    State(state): State<AppState>,
    Path((tid, gid)): Path<(i64, i64)>,
    Json(req): Json<PatchGoalReq>,
) -> impl IntoResponse {
    if req.summary.trim().is_empty() {
        return err_resp(StatusCode::BAD_REQUEST, "summary cannot be empty");
    }
    match state.storage.edit_task_goal(tid, gid, &req.summary) {
        Ok(true) => Json(json!({ "ok": true })).into_response(),
        Ok(false) => err_resp(StatusCode::NOT_FOUND, "goal not found"),
        Err(e) => err_resp(StatusCode::INTERNAL_SERVER_ERROR, e),
    }
}

pub async fn list_constraints(
    State(state): State<AppState>,
    Path(tid): Path<i64>,
) -> impl IntoResponse {
    match state.storage.list_task_constraints(tid) {
        Ok(items) => Json(json!({ "items": items })).into_response(),
        Err(e) => err_resp(StatusCode::INTERNAL_SERVER_ERROR, e),
    }
}

pub async fn patch_constraint(
    State(state): State<AppState>,
    Path((tid, cid)): Path<(i64, i64)>,
    Json(req): Json<ConstraintReq>,
) -> impl IntoResponse {
    if req.text.trim().is_empty() {
        return err_resp(StatusCode::BAD_REQUEST, "constraint text cannot be empty");
    }
    match state.storage.edit_task_constraint(tid, cid, &req.kind, &req.text) {
        Ok(Some(c)) => Json(c).into_response(),
        Ok(None) => err_resp(StatusCode::NOT_FOUND, "constraint not found"),
        Err(e) => err_resp(StatusCode::BAD_REQUEST, e),
    }
}

pub async fn delete_constraint(
    State(state): State<AppState>,
    Path((tid, cid)): Path<(i64, i64)>,
) -> impl IntoResponse {
    match state.storage.delete_task_constraint(tid, cid) {
        Ok(true) => Json(json!({ "ok": true })).into_response(),
        Ok(false) => err_resp(StatusCode::NOT_FOUND, "constraint not found"),
        Err(e) => err_resp(StatusCode::INTERNAL_SERVER_ERROR, e),
    }
}

#[derive(Deserialize, Default)]
pub struct TaskScopeQuery {
    pub limit: Option<usize>,
    pub q: Option<String>,
}

pub async fn list_task_scope(
    State(state): State<AppState>,
    Path(tid): Path<i64>,
    Query(query): Query<TaskScopeQuery>,
) -> impl IntoResponse {
    let has_q = query.q.as_deref().map(str::trim).is_some_and(|s| !s.is_empty());
    if query.limit.is_some() || has_q {
        match state.storage.list_task_scopes_paged(
            tid,
            query.q.as_deref(),
            query.limit.unwrap_or(100),
        ) {
            Ok((rows, total)) => {
                let items: Vec<Value> = rows
                    .into_iter()
                    .map(|(id, kind, value)| json!({ "id": id, "kind": kind, "value": value }))
                    .collect();
                Json(json!({ "items": items, "total": total })).into_response()
            }
            Err(e) => err_resp(StatusCode::INTERNAL_SERVER_ERROR, e),
        }
    } else {
        match state.storage.list_task_scopes_rows(tid) {
            Ok(rows) => {
                let total = rows.len();
                let items: Vec<Value> = rows
                    .into_iter()
                    .map(|(id, kind, value)| json!({ "id": id, "kind": kind, "value": value }))
                    .collect();
                Json(json!({ "items": items, "total": total })).into_response()
            }
            Err(e) => err_resp(StatusCode::INTERNAL_SERVER_ERROR, e),
        }
    }
}

pub async fn add_task_scope(
    State(state): State<AppState>,
    Path(tid): Path<i64>,
    Json(req): Json<ScopeReq>,
) -> impl IntoResponse {
    if req.value.trim().is_empty() {
        return err_resp(StatusCode::BAD_REQUEST, "scope value cannot be empty");
    }
    match state.storage.add_task_scope(tid, &req.kind, &req.value) {
        Ok(()) => (StatusCode::CREATED, Json(json!({ "ok": true }))).into_response(),
        Err(e) => err_resp(StatusCode::BAD_REQUEST, e),
    }
}

pub async fn delete_task_scope(
    State(state): State<AppState>,
    Path((tid, sid)): Path<(i64, i64)>,
) -> impl IntoResponse {
    match state.storage.delete_task_scope(tid, sid) {
        Ok(true) => Json(json!({ "ok": true })).into_response(),
        Ok(false) => err_resp(StatusCode::NOT_FOUND, "task scope not found"),
        Err(e) => err_resp(StatusCode::INTERNAL_SERVER_ERROR, e),
    }
}

pub async fn list_task_assets(
    State(state): State<AppState>,
    Path(tid): Path<i64>,
) -> impl IntoResponse {
    match state.storage.list_assets(&AssetFilter {
        task_id: Some(tid),
        limit: Some(200),
        ..Default::default()
    }) {
        Ok(items) => Json(json!({ "items": items })).into_response(),
        Err(e) => err_resp(StatusCode::INTERNAL_SERVER_ERROR, e),
    }
}

pub async fn attach_task_assets(
    State(state): State<AppState>,
    Path(tid): Path<i64>,
    Json(req): Json<AttachAssetsReq>,
) -> impl IntoResponse {
    match state.storage.attach_task_assets(tid, &req.asset_ids) {
        Ok(added) => Json(json!({ "added": added })).into_response(),
        Err(e) => err_resp(StatusCode::BAD_REQUEST, e),
    }
}

pub async fn detach_task_asset(
    State(state): State<AppState>,
    Path((tid, aid)): Path<(i64, i64)>,
) -> impl IntoResponse {
    match state.storage.detach_task_asset(tid, aid) {
        Ok(true) => Json(json!({ "ok": true })).into_response(),
        Ok(false) => err_resp(StatusCode::NOT_FOUND, "task asset link not found"),
        Err(e) => err_resp(StatusCode::INTERNAL_SERVER_ERROR, e),
    }
}

pub async fn list_managed_archives(State(state): State<AppState>) -> impl IntoResponse {
    match state.storage.list_managed_archives() {
        Ok(items) => Json(json!({ "items": items })).into_response(),
        Err(e) => err_resp(StatusCode::INTERNAL_SERVER_ERROR, e),
    }
}

pub async fn save_managed_archive(
    State(state): State<AppState>,
    Path(tid): Path<i64>,
) -> impl IntoResponse {
    match state.storage.save_managed_archive(tid) {
        Ok(meta) => (StatusCode::CREATED, Json(meta)).into_response(),
        Err(e) => err_resp(StatusCode::BAD_REQUEST, e),
    }
}

pub async fn restore_managed_archive(
    State(state): State<AppState>,
    Path(id): Path<i64>,
) -> impl IntoResponse {
    match state.storage.restore_managed_archive(id) {
        Ok(task) => (StatusCode::CREATED, Json(task)).into_response(),
        Err(e) => err_resp(StatusCode::NOT_FOUND, e),
    }
}

pub async fn delete_managed_archive(
    State(state): State<AppState>,
    Path(id): Path<i64>,
) -> impl IntoResponse {
    match state.storage.delete_managed_archive(id) {
        Ok(true) => Json(json!({ "ok": true })).into_response(),
        Ok(false) => err_resp(StatusCode::NOT_FOUND, "archive not found"),
        Err(e) => err_resp(StatusCode::INTERNAL_SERVER_ERROR, e),
    }
}

pub async fn list_schedules(State(state): State<AppState>) -> impl IntoResponse {
    match state.storage.list_scheduled_jobs() {
        Ok(items) => Json(json!({ "items": items })).into_response(),
        Err(e) => err_resp(StatusCode::INTERNAL_SERVER_ERROR, e),
    }
}

pub async fn create_schedule(
    State(state): State<AppState>,
    Json(req): Json<SaveScheduledJob>,
) -> impl IntoResponse {
    if req.name.trim().is_empty() || req.title.trim().is_empty() || req.goal.trim().is_empty() {
        return err_resp(StatusCode::BAD_REQUEST, "name, title and goal are required");
    }
    match state.storage.create_scheduled_job(&req) {
        Ok(job) => (StatusCode::CREATED, Json(job)).into_response(),
        Err(e) => err_resp(StatusCode::BAD_REQUEST, e),
    }
}

pub async fn update_schedule(
    State(state): State<AppState>,
    Path(id): Path<i64>,
    Json(req): Json<SaveScheduledJob>,
) -> impl IntoResponse {
    match state.storage.update_scheduled_job(id, &req) {
        Ok(Some(job)) => Json(job).into_response(),
        Ok(None) => err_resp(StatusCode::NOT_FOUND, "schedule not found"),
        Err(e) => err_resp(StatusCode::BAD_REQUEST, e),
    }
}

pub async fn delete_schedule(
    State(state): State<AppState>,
    Path(id): Path<i64>,
) -> impl IntoResponse {
    match state.storage.delete_scheduled_job(id) {
        Ok(true) => Json(json!({ "ok": true })).into_response(),
        Ok(false) => err_resp(StatusCode::NOT_FOUND, "schedule not found"),
        Err(e) => err_resp(StatusCode::INTERNAL_SERVER_ERROR, e),
    }
}

pub async fn run_schedule_now(
    State(state): State<AppState>,
    Path(id): Path<i64>,
) -> impl IntoResponse {
    match crate::scheduler::run_scheduled_job_now(&state, id).await {
        Ok((task, diff)) => Json(json!({ "task": task, "diff": diff })).into_response(),
        Err(e) => err_resp(StatusCode::BAD_REQUEST, e),
    }
}

#[derive(Deserialize)]
pub struct ScheduleDiffQuery {
    pub baseline_task_id: Option<i64>,
}

pub async fn schedule_diff(
    State(state): State<AppState>,
    Path(id): Path<i64>,
    Query(q): Query<ScheduleDiffQuery>,
) -> impl IntoResponse {
    let job = match state.storage.get_scheduled_job(id) {
        Ok(Some(j)) => j,
        Ok(None) => return err_resp(StatusCode::NOT_FOUND, "schedule not found"),
        Err(e) => return err_resp(StatusCode::INTERNAL_SERVER_ERROR, e),
    };
    let Some(cur_tid) = job.last_task_id else {
        return Json(json!({
            "current_task_id": null,
            "previous_task_id": q.baseline_task_id,
            "new_findings_count": 0,
            "new_titles": []
        }))
        .into_response();
    };
    match state.storage.compute_finding_diff(cur_tid, q.baseline_task_id) {
        Ok(diff) => Json(diff).into_response(),
        Err(e) => err_resp(StatusCode::INTERNAL_SERVER_ERROR, e),
    }
}

// ---------- 6. Collections Delete, Asset Drifts & ScopeSentry Sync ----------

pub async fn delete_collection(
    State(state): State<AppState>,
    Path(id): Path<i64>,
) -> impl IntoResponse {
    match state.storage.delete_collection(id) {
        Ok(true) => Json(json!({ "ok": true })).into_response(),
        Ok(false) => err_resp(StatusCode::NOT_FOUND, "collection not found"),
        Err(e) => err_resp(StatusCode::INTERNAL_SERVER_ERROR, e),
    }
}

pub async fn list_asset_drifts(
    State(state): State<AppState>,
    Query(q): Query<LogsQuery>,
) -> impl IntoResponse {
    match state.storage.list_asset_drifts(q.limit.unwrap_or(100)) {
        Ok(items) => Json(json!({ "items": items })).into_response(),
        Err(e) => err_resp(StatusCode::INTERNAL_SERVER_ERROR, e),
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
    let (_old_url, old_key) = read_scopesentry_creds(&state);
    let key = if req.api_key.trim().is_empty() || req.api_key.contains("****") {
        old_key
    } else {
        req.api_key.trim().to_string()
    };
    if let Err(e) = state
        .storage
        .set_setting(SETTING_SCOPESENTRY_URL, req.base_url.trim())
    {
        return err_resp(StatusCode::INTERNAL_SERVER_ERROR, e);
    }
    if let Err(e) = state.storage.set_setting(SETTING_SCOPESENTRY_KEY, &key) {
        return err_resp(StatusCode::INTERNAL_SERVER_ERROR, e);
    }
    let connected = probe_scopesentry(&state.http_client, req.base_url.trim(), &key)
        .await
        .is_ok();
    Json(json!({
        "ok": true,
        "connected": connected,
        "base_url": req.base_url.trim(),
        "api_key_hint": mask_secret(&key),
    }))
    .into_response()
}

pub async fn scopesentry_projects(State(state): State<AppState>) -> impl IntoResponse {
    let (base_url, api_key) = read_scopesentry_creds(&state);
    match fetch_projects(&state.http_client, &base_url, &api_key).await {
        Ok(items) => Json(json!({ "items": items })).into_response(),
        Err(e) => err_resp(StatusCode::BAD_GATEWAY, e),
    }
}

pub async fn scopesentry_sync(
    State(state): State<AppState>,
    Json(req): Json<ScopeSentrySyncReq>,
) -> impl IntoResponse {
    if req.project_id.trim().is_empty() {
        return err_resp(StatusCode::BAD_REQUEST, "project_id is required");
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
        Err(e) => return err_resp(StatusCode::BAD_GATEWAY, e),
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
        Err(e) => return err_resp(StatusCode::INTERNAL_SERVER_ERROR, e),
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
        Err(e) => return err_resp(StatusCode::INTERNAL_SERVER_ERROR, e),
    };
    Json(json!({ "collection": col, "report": rep })).into_response()
}

// ---------- 7. Conversations, Mentions & Workspace Upload ----------

#[derive(Deserialize, Default)]
pub struct CreateConversationReq {
    #[serde(default)]
    pub title: String,
    pub profile_id: Option<i64>,
    pub task_id: Option<i64>,
    pub agent_key: Option<String>,
}

#[derive(Deserialize, Default)]
pub struct UpdateConversationReq {
    pub title: Option<String>,
    pub profile_id: Option<Option<i64>>,
    pub agent_key: Option<String>,
    pub archived: Option<bool>,
}

#[derive(Deserialize, Default)]
pub struct ListConversationsQuery {
    pub agent_key: Option<String>,
    pub task_id: Option<i64>,
    pub global_only: Option<bool>,
    pub archived: Option<bool>,
}

#[derive(Deserialize, Default)]
pub struct EnsureTaskConvReq {
    pub agent_key: Option<String>,
}

#[derive(Deserialize)]
pub struct SendMessageReq {
    pub content: String,
}

#[derive(Deserialize)]
pub struct MentionsQuery {
    #[serde(default)]
    pub q: String,
    pub limit: Option<usize>,
}

#[derive(Deserialize)]
pub struct UploadReq {
    pub task_id: i64,
    pub filename: String,
    pub content: String,
}

pub async fn list_conversations(
    State(state): State<AppState>,
    Query(q): Query<ListConversationsQuery>,
) -> impl IntoResponse {
    let storage = state.storage.clone();
    let agent_key = q.agent_key;
    let task_id = q.task_id;
    let global_only = q.global_only.unwrap_or(false);
    let archived = q.archived;
    match tokio::task::spawn_blocking(move || {
        storage.list_conversations_scoped_ex(agent_key.as_deref(), task_id, global_only, archived)
    })
    .await
    {
        Ok(Ok(items)) => Json(json!({ "items": items })).into_response(),
        Ok(Err(e)) => err_resp(StatusCode::INTERNAL_SERVER_ERROR, e),
        Err(e) => err_resp(StatusCode::INTERNAL_SERVER_ERROR, e),
    }
}

pub async fn ensure_task_conversation(
    State(state): State<AppState>,
    Path(task_id): Path<i64>,
    body: Option<Json<EnsureTaskConvReq>>,
) -> impl IntoResponse {
    let req_ak = body
        .as_ref()
        .and_then(|b| b.agent_key.as_deref())
        .map(str::trim)
        .filter(|s| !s.is_empty())
        .map(str::to_string);
    let storage = state.storage.clone();
    let res = tokio::task::spawn_blocking(move || -> Result<Value, (StatusCode, String)> {
        let task = storage
            .get_task(task_id)
            .map_err(|e| (StatusCode::INTERNAL_SERVER_ERROR, e.to_string()))?
            .ok_or_else(|| (StatusCode::NOT_FOUND, format!("task {task_id} not found")))?;
        let default_ak = req_ak.as_deref().unwrap_or("dispatcher");
        let mut conv = storage
            .get_or_create_task_conversation(
                task_id,
                &format!("任务 #{} · {}", task.id, task.title),
                default_ak,
            )
            .map_err(|e| (StatusCode::INTERNAL_SERVER_ERROR, e.to_string()))?;
        if let Some(ref ak) = req_ak
            && conv.agent_key != *ak
        {
            let _ = storage.update_conversation_full(conv.id, None, None, Some(ak));
            if let Ok(Some(updated)) = storage.get_conversation(conv.id) {
                conv = updated;
            }
        }
        let messages = storage
            .list_conversation_messages(conv.id)
            .unwrap_or_default();
        Ok(json!({
            "conversation": conv,
            "messages": messages,
        }))
    })
    .await;
    match res {
        Ok(Ok(payload)) => Json(payload).into_response(),
        Ok(Err((code, msg))) => err_resp(code, msg),
        Err(e) => err_resp(StatusCode::INTERNAL_SERVER_ERROR, e),
    }
}

pub async fn create_conversation(
    State(state): State<AppState>,
    Json(req): Json<CreateConversationReq>,
) -> impl IntoResponse {
    let agent_key = req
        .agent_key
        .as_deref()
        .map(str::trim)
        .filter(|s| !s.is_empty())
        .unwrap_or("dispatcher");
    match state
        .storage
        .create_conversation_for_agent(&req.title, req.profile_id, req.task_id, agent_key)
    {
        Ok(conv) => (StatusCode::CREATED, Json(conv)).into_response(),
        Err(e) => err_resp(StatusCode::BAD_REQUEST, e),
    }
}

pub async fn update_conversation(
    State(state): State<AppState>,
    Path(id): Path<i64>,
    Json(req): Json<UpdateConversationReq>,
) -> impl IntoResponse {
    let has_meta = req.title.is_some() || req.profile_id.is_some() || req.agent_key.is_some();
    if has_meta {
        match state.storage.update_conversation_full(
            id,
            req.title.as_deref(),
            req.profile_id,
            req.agent_key.as_deref(),
        ) {
            Ok(true) => {}
            Ok(false) => return err_resp(StatusCode::NOT_FOUND, "conversation not found"),
            Err(e) => return err_resp(StatusCode::BAD_REQUEST, e),
        }
    }
    if let Some(arch) = req.archived {
        match state.storage.set_conversation_archived(id, arch) {
            Ok(true) => {}
            Ok(false) => return err_resp(StatusCode::NOT_FOUND, "conversation not found"),
            Err(e) => return err_resp(StatusCode::BAD_REQUEST, e),
        }
    }
    match state.storage.get_conversation(id) {
        Ok(Some(conv)) => Json(json!({ "ok": true, "conversation": conv })).into_response(),
        Ok(None) => err_resp(StatusCode::NOT_FOUND, "conversation not found"),
        Err(e) => err_resp(StatusCode::INTERNAL_SERVER_ERROR, e),
    }
}

pub async fn delete_conversation(
    State(state): State<AppState>,
    Path(id): Path<i64>,
) -> impl IntoResponse {
    match state.storage.delete_conversation(id) {
        Ok(true) => Json(json!({ "ok": true })).into_response(),
        Ok(false) => err_resp(StatusCode::NOT_FOUND, "conversation not found"),
        Err(e) => err_resp(StatusCode::INTERNAL_SERVER_ERROR, e),
    }
}

pub async fn list_conversation_messages(
    State(state): State<AppState>,
    Path(id): Path<i64>,
) -> impl IntoResponse {
    match state.storage.get_conversation(id) {
        Ok(Some(_)) => match state.storage.list_conversation_messages(id) {
            Ok(items) => Json(json!({ "items": items })).into_response(),
            Err(e) => err_resp(StatusCode::INTERNAL_SERVER_ERROR, e),
        },
        Ok(None) => err_resp(StatusCode::NOT_FOUND, "conversation not found"),
        Err(e) => err_resp(StatusCode::INTERNAL_SERVER_ERROR, e),
    }
}

pub async fn send_conversation_message(
    State(state): State<AppState>,
    Path(id): Path<i64>,
    Json(req): Json<SendMessageReq>,
) -> impl IntoResponse {
    let content = req.content.trim();
    if content.is_empty() {
        return err_resp(StatusCode::BAD_REQUEST, "message content cannot be empty");
    }
    let conv = match state.storage.get_conversation(id) {
        Ok(Some(c)) => c,
        Ok(None) => return err_resp(StatusCode::NOT_FOUND, "conversation not found"),
        Err(e) => return err_resp(StatusCode::INTERNAL_SERVER_ERROR, e),
    };
    if state.engine.provider_for_profile(conv.profile_id).is_none() {
        return err_resp(StatusCode::BAD_REQUEST, "未配置可用的 LLM 模型配置");
    }

    let user_msg = match state.storage.append_conversation_message(id, "user", content) {
        Ok(m) => m,
        Err(e) => return err_resp(StatusCode::INTERNAL_SERVER_ERROR, e),
    };

    let history = state
        .storage
        .list_conversation_messages(id)
        .unwrap_or_default();
    let agent_key = if conv.agent_key.trim().is_empty() {
        "dispatcher"
    } else {
        conv.agent_key.trim()
    };

    let (reply, traces) = match state
        .engine
        .chat_with_agent(agent_key, id, conv.profile_id, conv.task_id, &history)
        .await
    {
        Ok(res) => res,
        Err(e) => return err_resp(StatusCode::BAD_GATEWAY, e),
    };
    let tc_vals: Vec<Value> = traces
        .into_iter()
        .filter_map(|t| serde_json::to_value(t).ok())
        .collect();

    match state
        .storage
        .append_conversation_message_with_tools(id, "assistant", &reply, &tc_vals)
    {
        Ok(assistant_msg) => Json(json!({
            "user_message": user_msg,
            "assistant_message": assistant_msg,
            "tool_calls": tc_vals,
        }))
        .into_response(),
        Err(e) => err_resp(StatusCode::INTERNAL_SERVER_ERROR, e),
    }
}

pub async fn chat_mentions(
    State(state): State<AppState>,
    Query(q): Query<MentionsQuery>,
) -> impl IntoResponse {
    let needle = q.q.trim().to_ascii_lowercase();
    let cap = q.limit.unwrap_or(20).clamp(1, 50);
    let mut out: Vec<Value> = Vec::new();

    if let Ok(tasks) = state.storage.list_tasks() {
        for t in tasks {
            if out.len() >= cap {
                break;
            }
            if needle.is_empty()
                || t.title.to_ascii_lowercase().contains(&needle)
                || t.goal.to_ascii_lowercase().contains(&needle)
            {
                out.push(json!({
                    "kind": "task",
                    "id": t.id,
                    "label": format!("#task-{} {}", t.id, t.title),
                    "detail": t.status,
                }));
            }
        }
    }

    if out.len() < cap
        && let Ok(assets) = state.storage.list_assets(&AssetFilter {
            query: (!needle.is_empty()).then(|| q.q.trim().to_string()),
            limit: Some(cap - out.len()),
            ..Default::default()
        })
    {
        for a in assets {
            if out.len() >= cap {
                break;
            }
            out.push(json!({
                "kind": "asset",
                "id": a.id,
                "label": format!("@asset:{}", a.host),
                "detail": format!("{} HTTP {}", a.kind.as_str(), a.status_code),
            }));
        }
    }

    if out.len() < cap
        && let Ok(findings) = state.storage.list_findings(None, cap)
    {
        for f in findings {
            if out.len() >= cap {
                break;
            }
            if needle.is_empty()
                || f.title.to_ascii_lowercase().contains(&needle)
                || f.vuln_type.to_ascii_lowercase().contains(&needle)
            {
                out.push(json!({
                    "kind": "finding",
                    "id": f.id,
                    "label": format!("#finding-{} {}", f.id, f.title),
                    "detail": f.severity,
                }));
            }
        }
    }

    Json(json!({ "items": out }))
}

pub async fn chat_upload(
    State(state): State<AppState>,
    Json(req): Json<UploadReq>,
) -> impl IntoResponse {
    let fname = req.filename.trim();
    if fname.is_empty()
        || fname.len() > 128
        || fname.contains('/')
        || fname.contains('\\')
        || fname.contains("..")
        || fname.contains('\0')
        || fname == "."
    {
        return err_resp(StatusCode::BAD_REQUEST, "invalid upload filename");
    }
    let root = task_workspace_root(&state.cfg.data_dir, req.task_id);
    let rel = format!("uploads/{fname}");
    match ws_write_file(&root, &rel, &req.content) {
        Ok(bytes) => (
            StatusCode::CREATED,
            Json(json!({ "ok": true, "path": rel, "bytes": bytes })),
        )
            .into_response(),
        Err(e) => err_resp(StatusCode::BAD_REQUEST, e),
    }
}

// ---------- 8. Agent Prompts, Custom Tools & Skill Editor ----------

const BUILTIN_AGENTS: [(&str, &str, &str); 4] = [
    (
        "planner",
        "自主探索总规划师（Planner）",
        "阅读探索图态势、范围与约束，维护 todo 利用链并发派发非重复高价值意图。",
    ),
    (
        "worker",
        "自主执行探测 Agent（Worker）",
        "领取意图并使用 HTTP/Shell/Probe/Custom Tools/MCP 执行验证并将资产、事实与漏洞写回。",
    ),
    (
        "mainagent",
        "人在环路主控助手（MainAgent）",
        "支持对话引导、增补测试目标/战略提示及读取实时探索态势。",
    ),
    (
        "retester",
        "自动化漏洞复测专家（Retester）",
        "基于原始发现、血缘链与流量进行独立验证并提交 fixed/still_vulnerable/inconclusive 结论。",
    ),
];

#[derive(Deserialize)]
pub struct SaveAgentPromptReq {
    pub system_prompt: String,
    #[serde(default)]
    pub wrapup_prompt: String,
    #[serde(default)]
    pub note: String,
}

pub async fn list_agents(State(state): State<AppState>) -> impl IntoResponse {
    let cfgs = match state.storage.list_agent_configs() {
        Ok(list) => list,
        Err(e) => return err_resp(StatusCode::INTERNAL_SERVER_ERROR, e),
    };
    let by_key: HashMap<String, _> = cfgs.into_iter().map(|c| (c.agent_key.clone(), c)).collect();
    let items: Vec<Value> = BUILTIN_AGENTS
        .iter()
        .map(|(k, title, default_desc)| {
            let cfg = by_key.get(*k);
            json!({
                "key": k,
                "title": title,
                "default_description": default_desc,
                "has_override": cfg.is_some(),
                "system_prompt": cfg.map(|c| c.system_prompt.clone()).unwrap_or_default(),
                "wrapup_prompt": cfg.map(|c| c.wrapup_prompt.clone()).unwrap_or_default(),
                "updated_at": cfg.map(|c| c.updated_at).unwrap_or(0),
            })
        })
        .collect();
    Json(json!({ "items": items })).into_response()
}

pub async fn save_agent_prompt(
    State(state): State<AppState>,
    Path(key): Path<String>,
    Json(req): Json<SaveAgentPromptReq>,
) -> impl IntoResponse {
    let k = key.trim();
    let known = BUILTIN_AGENTS.iter().any(|(bk, _, _)| *bk == k)
        || state.storage.get_agent(k).ok().flatten().is_some();
    if !known {
        return err_resp(StatusCode::BAD_REQUEST, format!("unknown agent key: {k}"));
    }
    match state
        .storage
        .save_agent_prompt(k, &req.system_prompt, &req.wrapup_prompt, &req.note)
    {
        Ok(cfg) => Json(cfg).into_response(),
        Err(e) => err_resp(StatusCode::BAD_REQUEST, e),
    }
}

pub async fn reset_agent_prompt(
    State(state): State<AppState>,
    Path(key): Path<String>,
) -> impl IntoResponse {
    let k = key.trim();
    let known = BUILTIN_AGENTS.iter().any(|(bk, _, _)| *bk == k)
        || state.storage.get_agent(k).ok().flatten().is_some();
    if !known {
        return err_resp(StatusCode::BAD_REQUEST, format!("unknown agent key: {k}"));
    }
    match state.storage.reset_agent_prompt(k) {
        Ok(reset) => Json(json!({ "ok": true, "had_override": reset })).into_response(),
        Err(e) => err_resp(StatusCode::INTERNAL_SERVER_ERROR, e),
    }
}

pub async fn list_agent_versions(
    State(state): State<AppState>,
    Path(key): Path<String>,
) -> impl IntoResponse {
    match state.storage.list_prompt_versions(key.trim(), 30) {
        Ok(items) => Json(json!({ "items": items })).into_response(),
        Err(e) => err_resp(StatusCode::INTERNAL_SERVER_ERROR, e),
    }
}

#[derive(Deserialize)]
pub struct TestCustomToolReq {
    pub key: Option<String>,
    pub tool: Option<SaveCustomTool>,
    #[serde(default)]
    pub args: Value,
    pub task_id: Option<i64>,
}

pub async fn list_custom_tools(State(state): State<AppState>) -> impl IntoResponse {
    match state.storage.list_custom_tools() {
        Ok(items) => Json(json!({ "items": items })).into_response(),
        Err(e) => err_resp(StatusCode::INTERNAL_SERVER_ERROR, e),
    }
}

pub async fn save_custom_tool(
    State(state): State<AppState>,
    Json(req): Json<SaveCustomTool>,
) -> impl IntoResponse {
    match state.storage.save_custom_tool(&req) {
        Ok(t) => Json(t).into_response(),
        Err(e) => err_resp(StatusCode::BAD_REQUEST, e),
    }
}

pub async fn test_custom_tool(
    State(state): State<AppState>,
    Json(req): Json<TestCustomToolReq>,
) -> impl IntoResponse {
    let key = if let Some(t) = req.tool {
        match state.storage.save_custom_tool(&t) {
            Ok(saved) => saved.key,
            Err(e) => return err_resp(StatusCode::BAD_REQUEST, e),
        }
    } else if let Some(k) = req.key
        && !k.trim().is_empty()
    {
        k.trim().to_string()
    } else {
        return err_resp(StatusCode::BAD_REQUEST, "key or tool definition is required");
    };

    let (proxy_addr, ca_pem_path) = state.engine.proxy_settings();
    let (_c_tx, c_rx) = tokio::sync::watch::channel(false);
    let ctx = Arc::new(ToolContext {
        storage: state.storage.clone(),
        guard: state.guard.clone(),
        shells: state.engine.shells(),
        processes: state.engine.processes(),
        http_client: state.http_client.clone(),
        task_id: req.task_id.unwrap_or(0),
        owner_node_id: None,
        worker_name: "custom-tool-test".into(),
        data_dir: state.cfg.data_dir.clone(),
        proxy_addr,
        ca_pem_path,
        skill_dir: state.cfg.skill_dir.clone(),
        todolist: Arc::new(Mutex::new(Vec::new())),
        planner_wake: Arc::new(Notify::new()),
        enrich_tx: None,
        events: Some(state.events.clone()),
        counters: Mutex::new(RunCounters::default()),
        retest_id: None,
        engine_ctrl: None,
        read_cache: None,
        token_opt: None,
        token_stats: None,
        cancel_rx: c_rx,
    });
    let args = if req.args.is_null() {
        json!({})
    } else {
        req.args
    };
    let (output, is_error) = run_custom_tool_dry(&ctx, &key, &args).await;
    Json(json!({
        "ok": !is_error,
        "is_error": is_error,
        "output": output,
    }))
    .into_response()
}

pub async fn delete_custom_tool(
    State(state): State<AppState>,
    Path(key): Path<String>,
) -> impl IntoResponse {
    match state.storage.delete_custom_tool(&key) {
        Ok(true) => Json(json!({ "ok": true })).into_response(),
        Ok(false) => err_resp(StatusCode::NOT_FOUND, "custom tool not found"),
        Err(e) => err_resp(StatusCode::INTERNAL_SERVER_ERROR, e),
    }
}

#[derive(Deserialize)]
pub struct CreateSkillReq {
    pub name: String,
    pub content: String,
}

#[derive(Deserialize)]
pub struct PutSkillFileReq {
    pub content: String,
}

fn validate_skill_name(name: &str) -> Result<&str, (StatusCode, String)> {
    let trimmed = name.trim();
    if trimmed.is_empty()
        || trimmed.len() > 64
        || !trimmed
            .chars()
            .all(|c| c.is_ascii_alphanumeric() || c == '-' || c == '_')
    {
        return Err((
            StatusCode::BAD_REQUEST,
            "skill name must be 1..=64 chars of [a-zA-Z0-9_-]".into(),
        ));
    }
    Ok(trimmed)
}

fn resolve_skill_file_path(
    skill_dir: &StdPath,
    name: &str,
    rel: &str,
    must_exist: bool,
) -> Result<PathBuf, (StatusCode, String)> {
    let valid_name = validate_skill_name(name)?;
    let clean_rel_raw = rel.trim().trim_start_matches('/');
    if clean_rel_raw.is_empty() || clean_rel_raw.contains('\0') || clean_rel_raw.contains('\\') {
        return Err((StatusCode::BAD_REQUEST, "invalid file path".into()));
    }
    let mut clean_rel = PathBuf::new();
    for comp in StdPath::new(clean_rel_raw).components() {
        match comp {
            Component::Normal(p) => clean_rel.push(p),
            Component::CurDir => {}
            Component::ParentDir | Component::RootDir | Component::Prefix(_) => {
                return Err((StatusCode::BAD_REQUEST, "path traversal forbidden".into()));
            }
        }
    }
    if clean_rel.as_os_str().is_empty() {
        return Err((StatusCode::BAD_REQUEST, "invalid file path".into()));
    }

    std::fs::create_dir_all(skill_dir)
        .map_err(|e| (StatusCode::INTERNAL_SERVER_ERROR, format!("skill dir: {e}")))?;
    let canon_root = std::fs::canonicalize(skill_dir)
        .map_err(|e| (StatusCode::INTERNAL_SERVER_ERROR, format!("canon root: {e}")))?;
    let skill_root = canon_root.join(valid_name);
    if must_exist {
        if !skill_root.is_dir() {
            return Err((StatusCode::NOT_FOUND, format!("skill '{valid_name}' not found")));
        }
        let canon_skill = std::fs::canonicalize(&skill_root)
            .map_err(|e| (StatusCode::NOT_FOUND, format!("skill root: {e}")))?;
        if !canon_skill.starts_with(&canon_root) {
            return Err((StatusCode::BAD_REQUEST, "symlink escape blocked".into()));
        }
        let target = canon_skill.join(&clean_rel);
        let canon_target = std::fs::canonicalize(&target)
            .map_err(|e| (StatusCode::NOT_FOUND, format!("skill file: {e}")))?;
        if !canon_target.starts_with(&canon_skill) {
            return Err((StatusCode::BAD_REQUEST, "symlink escape blocked".into()));
        }
        return Ok(canon_target);
    }

    std::fs::create_dir_all(&skill_root)
        .map_err(|e| (StatusCode::INTERNAL_SERVER_ERROR, format!("mkdir skill: {e}")))?;
    let canon_skill = std::fs::canonicalize(&skill_root)
        .map_err(|e| (StatusCode::INTERNAL_SERVER_ERROR, format!("canon skill: {e}")))?;
    if !canon_skill.starts_with(&canon_root) {
        return Err((StatusCode::BAD_REQUEST, "symlink escape blocked".into()));
    }
    let joined = canon_skill.join(&clean_rel);
    if let Some(parent) = joined.parent() {
        std::fs::create_dir_all(parent)
            .map_err(|e| (StatusCode::INTERNAL_SERVER_ERROR, format!("mkdir parent: {e}")))?;
        let canon_parent = std::fs::canonicalize(parent)
            .map_err(|e| (StatusCode::INTERNAL_SERVER_ERROR, format!("canon parent: {e}")))?;
        if !canon_parent.starts_with(&canon_skill) {
            return Err((StatusCode::BAD_REQUEST, "symlink escape blocked".into()));
        }
    }
    Ok(joined)
}

fn collect_skill_files_rec(
    root: &StdPath,
    dir: &StdPath,
    out: &mut Vec<String>,
) -> std::io::Result<()> {
    for entry in std::fs::read_dir(dir)? {
        let entry = entry?;
        let ft = entry.file_type()?;
        if ft.is_symlink() {
            continue;
        }
        let path = entry.path();
        if ft.is_dir() {
            collect_skill_files_rec(root, &path, out)?;
        } else if ft.is_file()
            && let Ok(rel) = path.strip_prefix(root)
        {
            out.push(rel.to_string_lossy().replace('\\', "/"));
        }
    }
    Ok(())
}

pub async fn create_skill(
    State(state): State<AppState>,
    Json(req): Json<CreateSkillReq>,
) -> impl IntoResponse {
    let target = match resolve_skill_file_path(&state.cfg.skill_dir, &req.name, "SKILL.md", false) {
        Ok(p) => p,
        Err((st, e)) => return err_resp(st, e),
    };
    if let Err(e) = std::fs::write(&target, req.content.as_bytes()) {
        return err_resp(StatusCode::INTERNAL_SERVER_ERROR, e);
    }
    let items = load_skills(&state.cfg.skill_dir);
    (StatusCode::CREATED, Json(json!({ "ok": true, "items": items }))).into_response()
}

pub async fn delete_skill(
    State(state): State<AppState>,
    Path(name): Path<String>,
) -> impl IntoResponse {
    let valid_name = match validate_skill_name(&name) {
        Ok(n) => n,
        Err((st, e)) => return err_resp(st, e),
    };
    let Ok(canon_root) = std::fs::canonicalize(&state.cfg.skill_dir) else {
        return err_resp(StatusCode::NOT_FOUND, "skill directory not found");
    };
    let target = canon_root.join(valid_name);
    if !target.exists() {
        return err_resp(StatusCode::NOT_FOUND, "skill not found");
    }
    let Ok(canon_target) = std::fs::canonicalize(&target) else {
        return err_resp(StatusCode::NOT_FOUND, "skill not found");
    };
    if !canon_target.starts_with(&canon_root) || canon_target == canon_root {
        return err_resp(StatusCode::BAD_REQUEST, "invalid skill path");
    }
    if let Err(e) = std::fs::remove_dir_all(&canon_target) {
        return err_resp(StatusCode::INTERNAL_SERVER_ERROR, e);
    }
    Json(json!({ "ok": true })).into_response()
}

pub async fn list_missing_skills(State(state): State<AppState>) -> impl IntoResponse {
    match state.storage.list_missing_skills() {
        Ok(items) => Json(json!({ "items": items })).into_response(),
        Err(e) => err_resp(StatusCode::INTERNAL_SERVER_ERROR, e),
    }
}

pub async fn list_skill_files(
    State(state): State<AppState>,
    Path(name): Path<String>,
) -> impl IntoResponse {
    let valid_name = match validate_skill_name(&name) {
        Ok(n) => n,
        Err((st, e)) => return err_resp(st, e),
    };
    let Ok(canon_root) = std::fs::canonicalize(&state.cfg.skill_dir) else {
        return err_resp(StatusCode::NOT_FOUND, "skill directory not found");
    };
    let skill_root = canon_root.join(valid_name);
    if !skill_root.is_dir() {
        return err_resp(StatusCode::NOT_FOUND, "skill not found");
    }
    let Ok(canon_skill) = std::fs::canonicalize(&skill_root) else {
        return err_resp(StatusCode::NOT_FOUND, "skill not found");
    };
    if !canon_skill.starts_with(&canon_root) {
        return err_resp(StatusCode::BAD_REQUEST, "symlink escape blocked");
    }
    let mut files = Vec::new();
    if let Err(e) = collect_skill_files_rec(&canon_skill, &canon_skill, &mut files) {
        return err_resp(StatusCode::INTERNAL_SERVER_ERROR, e);
    }
    files.sort();
    Json(json!({ "name": valid_name, "files": files })).into_response()
}

pub async fn get_skill_file(
    State(state): State<AppState>,
    Path((name, file)): Path<(String, String)>,
) -> impl IntoResponse {
    let target = match resolve_skill_file_path(&state.cfg.skill_dir, &name, &file, true) {
        Ok(p) => p,
        Err((st, e)) => return err_resp(st, e),
    };
    match std::fs::read_to_string(&target) {
        Ok(content) => Json(json!({ "name": name, "file": file, "content": content })).into_response(),
        Err(e) => err_resp(StatusCode::BAD_REQUEST, e),
    }
}

pub async fn put_skill_file(
    State(state): State<AppState>,
    Path((name, file)): Path<(String, String)>,
    Json(req): Json<PutSkillFileReq>,
) -> impl IntoResponse {
    if req.content.len() > 1024 * 1024 {
        return err_resp(StatusCode::BAD_REQUEST, "file content exceeds 1 MiB limit");
    }
    let target = match resolve_skill_file_path(&state.cfg.skill_dir, &name, &file, false) {
        Ok(p) => p,
        Err((st, e)) => return err_resp(st, e),
    };
    match std::fs::write(&target, req.content.as_bytes()) {
        Ok(()) => Json(json!({ "ok": true, "file": file })).into_response(),
        Err(e) => err_resp(StatusCode::INTERNAL_SERVER_ERROR, e),
    }
}
