use axum::Json;
use axum::extract::{Path, Query, State};
use axum::http::StatusCode;
use axum::response::IntoResponse;
use safeguard_llm::{ProfileConfig, fetch_remote_models, test_profile_connection};
use safeguard_storage::llm::mask_proxy_userinfo;
use serde::Deserialize;
use serde_json::json;

use crate::routes::ApiError;
use crate::state::AppState;

const SETTING_DAILY_TOKEN_BUDGET: &str = "llm.daily_token_budget";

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

fn resolve_llm_cfg(state: &AppState, req: &LlmProbeReq) -> Result<ProfileConfig, ApiError> {
    let base_prof = if let Some(pid) = req.profile_id {
        state
            .storage
            .get_llm_profile(pid)
            .map_err(ApiError::from)?
            .ok_or_else(|| ApiError::not_found(format!("llm profile {pid} not found")))?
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
    let reusing_stored_key = !base_prof.api_key.trim().is_empty()
        && match &req.api_key {
            Some(k) => k.trim().is_empty() || k.contains("****"),
            None => true,
        };
    let api_key = match &req.api_key {
        Some(k) if !k.trim().is_empty() && !k.contains("****") => k.trim().to_string(),
        _ => base_prof.api_key.clone(),
    };

    let prev_base = base_prof.base_url.trim().trim_end_matches('/').to_string();
    let next_base = pick(&req.base_url, base_prof.base_url.clone());

    let prev_proxy = base_prof.proxy.trim().to_string();
    let prev_proxy_masked = mask_proxy_userinfo(&prev_proxy);
    let next_proxy = match &req.proxy {
        Some(s) if s.trim() == prev_proxy_masked => prev_proxy.clone(),
        Some(s) if !s.trim().is_empty() => s.trim().to_string(),
        _ => prev_proxy.clone(),
    };

    if req.profile_id.is_some()
        && reusing_stored_key
        && (next_base.trim().trim_end_matches('/') != prev_base || next_proxy != prev_proxy)
    {
        return Err(ApiError::bad_request(
            "探测/拉取模型时若修改 base_url 或 proxy，必须重新提供 API Key（防止将已存储密钥发送至新地址）",
        ));
    }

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
    let extra_headers =
        safeguard_llm::parse_extra_headers(hdr_raw).map_err(ApiError::bad_request)?;
    let extra_body = safeguard_llm::parse_extra_body(body_raw).map_err(ApiError::bad_request)?;
    let input_modalities =
        safeguard_llm::parse_input_modalities(mod_raw).map_err(ApiError::bad_request)?;
    let reasoning_efforts =
        safeguard_llm::parse_reasoning_efforts(eff_raw).map_err(ApiError::bad_request)?;

    Ok(ProfileConfig {
        id: base_prof.id,
        name: base_prof.name,
        format,
        base_url: next_base,
        proxy: next_proxy,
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
        Err(e) => return e.into_response(),
    };
    if cfg.model.trim().is_empty() {
        return ApiError::bad_request("model is required for connectivity test").into_response();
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
        Err(e) => return e.into_response(),
    };
    match fetch_remote_models(&cfg).await {
        Ok(models) => Json(json!({ "models": models })).into_response(),
        Err(e) => ApiError::new(StatusCode::BAD_GATEWAY, e).into_response(),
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
    match state
        .storage
        .list_llm_call_records(q.task_id, q.limit.unwrap_or(100))
    {
        Ok(items) => Json(json!({ "items": items })).into_response(),
        Err(e) => ApiError::from(e).into_response(),
    }
}

pub async fn get_llm_record(
    State(state): State<AppState>,
    Path(id): Path<i64>,
) -> impl IntoResponse {
    match state.storage.get_llm_call_record(id) {
        Ok(Some(rec)) => Json(rec).into_response(),
        Ok(None) => ApiError::not_found("llm record not found").into_response(),
        Err(e) => ApiError::from(e).into_response(),
    }
}

pub async fn delete_llm_records(
    State(state): State<AppState>,
    Query(q): Query<RecordsQuery>,
) -> impl IntoResponse {
    match state.storage.delete_llm_call_records(q.task_id) {
        Ok(deleted) => Json(json!({ "deleted": deleted })).into_response(),
        Err(e) => ApiError::from(e).into_response(),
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
        Err(e) => return ApiError::from(e).into_response(),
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
        Err(e) => ApiError::from(e).into_response(),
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
        return ApiError::bad_request("daily_token_budget must be >= 0").into_response();
    }
    if let Err(e) = state
        .storage
        .set_setting(SETTING_DAILY_TOKEN_BUDGET, &req.daily_token_budget.to_string())
    {
        return ApiError::from(e).into_response();
    }
    Json(json!({
        "daily_token_budget": req.daily_token_budget,
        "today_total": state.storage.today_total_tokens().unwrap_or(0),
    }))
    .into_response()
}
