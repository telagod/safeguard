use axum::Json;
use axum::extract::State;
use axum::http::StatusCode;
use axum::response::IntoResponse;
use serde::Deserialize;
use serde_json::json;

use crate::shodan::{
    DEFAULT_SHODAN_BASE, count_shodan, fetch_shodan_host, fetch_shodan_search, normalize_base_url,
    probe_shodan,
};
use crate::state::AppState;

#[derive(Deserialize)]
pub struct ShodanCredsReq {
    #[serde(default)]
    pub api_key: String,
    #[serde(default)]
    pub base_url: String,
}

#[derive(Deserialize)]
pub struct ShodanQueryReq {
    pub query: String,
}

#[derive(Deserialize)]
pub struct ShodanPreviewReq {
    pub query: String,
    pub limit: Option<usize>,
}

#[derive(Deserialize)]
pub struct ShodanSyncReq {
    pub query: String,
    #[serde(default)]
    pub collection_name: String,
    #[serde(default = "default_max")]
    pub max_results: usize,
    pub company_id: Option<i64>,
}

#[derive(Deserialize)]
pub struct ShodanHostReq {
    pub ip: String,
    #[serde(default)]
    pub save: bool,
    #[serde(default)]
    pub collection_name: String,
    pub company_id: Option<i64>,
}

fn default_max() -> usize {
    500
}

fn mask_key(raw: &str) -> String {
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

fn err_resp(status: StatusCode, msg: impl ToString) -> axum::response::Response {
    (status, Json(json!({ "error": msg.to_string() }))).into_response()
}

pub async fn status(State(state): State<AppState>) -> impl IntoResponse {
    let (base_url, key) = state.read_shodan_creds();
    let configured = !key.trim().is_empty();
    let info = if configured {
        probe_shodan(&state.http_client, &base_url, &key).await.ok()
    } else {
        None
    };
    Json(json!({
        "configured": configured,
        "reachable": info.is_some(),
        "base_url": if base_url.trim().is_empty() { DEFAULT_SHODAN_BASE } else { base_url.trim() },
        "api_key_hint": mask_key(&key),
        "plan": info.as_ref().map(|i| i.plan.as_str()).unwrap_or(""),
        "query_credits": info.as_ref().map(|i| i.query_credits).unwrap_or(0),
        "scan_credits": info.as_ref().map(|i| i.scan_credits).unwrap_or(0),
    }))
}

pub async fn save_creds(
    State(state): State<AppState>,
    Json(req): Json<ShodanCredsReq>,
) -> impl IntoResponse {
    let (old_base, old_key) = state.read_shodan_creds();
    let effective_old_base = if old_base.trim().is_empty() {
        DEFAULT_SHODAN_BASE.to_string()
    } else {
        old_base.trim().trim_end_matches('/').to_string()
    };
    let next_base = if req.base_url.trim().is_empty() {
        effective_old_base.clone()
    } else {
        match normalize_base_url(&req.base_url) {
            Ok(b) => b,
            Err(e) => return err_resp(StatusCode::BAD_REQUEST, e),
        }
    };
    let reusing_key = req.api_key.trim().is_empty() || req.api_key.contains("****");
    if reusing_key
        && !old_key.trim().is_empty()
        && next_base.trim_end_matches('/') != effective_old_base
    {
        return err_resp(
            StatusCode::BAD_REQUEST,
            "修改 Shodan base_url 时必须重新提供 API Key（禁止向新目标复用已保存密钥）",
        );
    }
    let next_key = if reusing_key {
        old_key
    } else {
        req.api_key.trim().to_string()
    };

    if let Err(e) = state.storage.set_setting("shodan.base_url", &next_base) {
        return err_resp(StatusCode::INTERNAL_SERVER_ERROR, e);
    }
    if let Err(e) = state.storage.set_setting("shodan.key", &next_key) {
        return err_resp(StatusCode::INTERNAL_SERVER_ERROR, e);
    }

    let info = if !next_key.is_empty() {
        probe_shodan(&state.http_client, &next_base, &next_key)
            .await
            .ok()
    } else {
        None
    };

    Json(json!({
        "ok": true,
        "reachable": info.is_some(),
        "base_url": next_base,
        "api_key_hint": mask_key(&next_key),
        "info": info,
    }))
    .into_response()
}

pub async fn count(
    State(state): State<AppState>,
    Json(req): Json<ShodanQueryReq>,
) -> impl IntoResponse {
    let (base_url, key) = state.read_shodan_creds();
    if key.trim().is_empty() {
        return err_resp(StatusCode::BAD_REQUEST, "Shodan API key 未配置");
    }
    match count_shodan(&state.http_client, &base_url, &key, &req.query).await {
        Ok(res) => Json(res).into_response(),
        Err(e) => err_resp(StatusCode::BAD_GATEWAY, e),
    }
}

pub async fn preview(
    State(state): State<AppState>,
    Json(req): Json<ShodanPreviewReq>,
) -> impl IntoResponse {
    let (base_url, key) = state.read_shodan_creds();
    if key.trim().is_empty() {
        return err_resp(StatusCode::BAD_REQUEST, "Shodan API key 未配置");
    }
    let lim = req.limit.unwrap_or(20).clamp(1, 100);
    match fetch_shodan_search(&state.http_client, &base_url, &key, &req.query, lim).await {
        Ok((total, items)) => Json(json!({ "total": total, "items": items })).into_response(),
        Err(e) => err_resp(StatusCode::BAD_GATEWAY, e),
    }
}

pub async fn sync(
    State(state): State<AppState>,
    Json(req): Json<ShodanSyncReq>,
) -> impl IntoResponse {
    let col_name = if req.collection_name.trim().is_empty() {
        "shodan-sync".to_string()
    } else {
        req.collection_name.trim().to_string()
    };
    match state
        .sync_shodan_to_collection(&req.query, &col_name, req.max_results, req.company_id)
        .await
    {
        Ok((col, rep, total)) => {
            Json(json!({ "collection": col, "report": rep, "total": total })).into_response()
        }
        Err(e) => err_resp(StatusCode::BAD_REQUEST, e),
    }
}

pub async fn host(
    State(state): State<AppState>,
    Json(req): Json<ShodanHostReq>,
) -> impl IntoResponse {
    if req.ip.trim().parse::<std::net::IpAddr>().is_err() {
        return err_resp(
            StatusCode::BAD_REQUEST,
            format!("无效 IP 地址: '{}'", req.ip.trim()),
        );
    }
    if req.save {
        let col_name = if req.collection_name.trim().is_empty() {
            format!("shodan-host-{}", req.ip.trim())
        } else {
            req.collection_name.trim().to_string()
        };
        return match state
            .sync_shodan_host_to_collection(&req.ip, &col_name, req.company_id)
            .await
        {
            Ok((col, rep, items)) => Json(json!({
                "saved": true,
                "collection": col,
                "report": rep,
                "items": items,
            }))
            .into_response(),
            Err(e) => err_resp(StatusCode::BAD_GATEWAY, e),
        };
    }

    let (base_url, key) = state.read_shodan_creds();
    if key.trim().is_empty() {
        return err_resp(StatusCode::BAD_REQUEST, "Shodan API key 未配置");
    }
    match fetch_shodan_host(&state.http_client, &base_url, &key, &req.ip).await {
        Ok(items) => Json(json!({ "saved": false, "items": items })).into_response(),
        Err(e) => err_resp(StatusCode::BAD_GATEWAY, e),
    }
}
