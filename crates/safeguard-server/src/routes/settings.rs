use std::process::Command;
use std::time::{Duration, Instant};

use axum::Json;
use axum::extract::State;
use axum::http::{StatusCode, header};
use axum::response::IntoResponse;
use reqwest::Client;
use safeguard_traffic::proxy::validate_proxy_url;
use serde::Deserialize;
use serde_json::{Value, json};

use crate::state::AppState;

const SETTING_KEYS: [&str; 17] = [
    "global_proxy",
    "traffic_capture",
    "agent_traffic_binding",
    "workers",
    "task_concurrency_enabled",
    "task_concurrency_limit",
    "llm_pool_enabled",
    "llm_pool_bind_fallback",
    "llm_record",
    "constraints_inject_planner",
    "constraints_inject_worker",
    "python_interpreter",
    "web_search_enabled",
    "web_search_backend",
    "web_search_proxy",
    "notify_enabled",
    "notify_public_base_url",
];

#[derive(Deserialize, Default)]
pub struct PutSettingsReq {
    pub global_proxy: Option<String>,
    pub traffic_capture: Option<bool>,
    pub agent_traffic_binding: Option<bool>,
    pub workers: Option<usize>,
    pub task_concurrency_enabled: Option<bool>,
    pub task_concurrency_limit: Option<usize>,
    pub llm_pool_enabled: Option<bool>,
    pub llm_pool_bind_fallback: Option<bool>,
    pub llm_record: Option<bool>,
    pub constraints_inject_planner: Option<bool>,
    pub constraints_inject_worker: Option<bool>,
    pub python_interpreter: Option<String>,
    pub web_search_enabled: Option<bool>,
    pub web_search_backend: Option<String>,
    pub brave_search_api_key: Option<String>,
    pub tavily_search_api_key: Option<String>,
    pub web_search_proxy: Option<String>,
    pub notify_enabled: Option<bool>,
    pub notify_public_base_url: Option<String>,
    pub notify_digest_interval_min: Option<usize>,
}

#[derive(Deserialize, Default)]
pub struct ProxyTestReq {
    pub proxy_url: Option<String>,
    pub target_url: Option<String>,
}

fn read_str(state: &AppState, key: &str, default: &str) -> String {
    state
        .storage
        .get_setting(key)
        .ok()
        .flatten()
        .unwrap_or_else(|| default.to_string())
}

fn read_usize(state: &AppState, key: &str, default: usize) -> usize {
    state
        .storage
        .get_setting(key)
        .ok()
        .flatten()
        .and_then(|s| s.trim().parse::<usize>().ok())
        .filter(|&n| n > 0)
        .unwrap_or(default)
}

fn settings_payload(state: &AppState) -> Value {
    let _ = SETTING_KEYS;
    let (mitm_addr, ca_path) = state.engine.mitm_proxy_info();
    let brave_set = state
        .storage
        .get_setting("web_search_brave_key")
        .ok()
        .flatten()
        .is_some_and(|v| !v.trim().is_empty());
    let tavily_set = state
        .storage
        .get_setting("web_search_tavily_key")
        .ok()
        .flatten()
        .is_some_and(|v| !v.trim().is_empty());
    let backend = {
        let b = read_str(state, "web_search_backend", "ddgs");
        if b.trim().is_empty() {
            "ddgs".to_string()
        } else {
            b.trim().to_string()
        }
    };
    let workers = read_usize(state, "workers", state.cfg.max_workers.max(1));
    let conc_limit = read_usize(state, "task_concurrency_limit", 5);
    let digest_min = read_usize(state, "notify_digest_interval_min", 15);
    let ca_available = ca_path
        .as_ref()
        .is_some_and(|p| p.exists())
        || state.cfg.ca_dir().join("safeguard-ca.pem").exists();

    json!({
        "global_proxy": state.effective_global_proxy(),
        "proxy_addr": mitm_addr.or_else(|| state.cfg.proxy_addr.clone()).unwrap_or_default(),
        "proxy_ca_available": ca_available,
        "traffic_capture": state.get_bool_setting("traffic_capture", true),
        "agent_traffic_binding": state.get_bool_setting("agent_traffic_binding", false),
        "workers": workers,
        "task_concurrency_enabled": state.get_bool_setting("task_concurrency_enabled", false),
        "task_concurrency_limit": conc_limit,
        "llm_pool_enabled": state.get_bool_setting("llm_pool_enabled", true),
        "llm_pool_bind_fallback": state.get_bool_setting("llm_pool_bind_fallback", false),
        "llm_record": state.get_bool_setting("llm_record", false),
        "constraints_inject_planner": state.get_bool_setting("constraints_inject_planner", true),
        "constraints_inject_worker": state.get_bool_setting("constraints_inject_worker", true),
        "python_interpreter": read_str(state, "python_interpreter", "").trim(),
        "web_search_enabled": state.get_bool_setting("web_search_enabled", false),
        "web_search_backend": backend,
        "brave_key_set": brave_set,
        "tavily_key_set": tavily_set,
        "web_search_proxy": read_str(state, "web_search_proxy", "").trim(),
        "notify_enabled": state.get_bool_setting("notify_enabled", true),
        "notify_public_base_url": read_str(state, "notify_public_base_url", "").trim(),
        "notify_digest_interval_min": digest_min,
    })
}

fn bad_req(msg: impl Into<String>) -> axum::response::Response {
    (
        StatusCode::BAD_REQUEST,
        Json(json!({ "error": msg.into() })),
    )
        .into_response()
}

pub async fn get_settings(State(state): State<AppState>) -> impl IntoResponse {
    Json(settings_payload(&state))
}

pub async fn put_settings(
    State(state): State<AppState>,
    Json(req): Json<PutSettingsReq>,
) -> impl IntoResponse {
    if let Some(ref raw) = req.global_proxy {
        match validate_proxy_url(raw) {
            Ok(clean) => {
                if let Err(e) = state
                    .storage
                    .set_setting("global_proxy", clean.as_deref().unwrap_or(""))
                {
                    return bad_req(e.to_string());
                }
            }
            Err(e) => return bad_req(e),
        }
    }
    if let Some(ref raw) = req.web_search_proxy {
        match validate_proxy_url(raw) {
            Ok(clean) => {
                if let Err(e) = state
                    .storage
                    .set_setting("web_search_proxy", clean.as_deref().unwrap_or(""))
                {
                    return bad_req(e.to_string());
                }
            }
            Err(e) => return bad_req(e),
        }
    }
    if let Some(ref url) = req.notify_public_base_url {
        let base = url.trim().trim_end_matches('/').to_string();
        if !base.is_empty() && !base.starts_with("http://") && !base.starts_with("https://") {
            return bad_req("notify_public_base_url 必须以 http:// 或 https:// 开头");
        }
        if let Err(e) = state.storage.set_setting("notify_public_base_url", &base) {
            return bad_req(e.to_string());
        }
    }
    if let Some(mins) = req.notify_digest_interval_min {
        if !(1..=1440).contains(&mins) {
            return bad_req("汇总周期需在 1 到 1440 分钟之间");
        }
        if let Err(e) = state
            .storage
            .set_setting("notify_digest_interval_min", &mins.to_string())
        {
            return bad_req(e.to_string());
        }
    }
    if let Some(w) = req.workers {
        if !(1..=64).contains(&w) {
            return bad_req("并发 Worker 数需在 1 到 64 之间");
        }
        if let Err(e) = state.storage.set_setting("workers", &w.to_string()) {
            return bad_req(e.to_string());
        }
    }
    if let Some(lim) = req.task_concurrency_limit {
        if !(1..=64).contains(&lim) {
            return bad_req("任务并发上限需在 1 到 64 之间");
        }
        if let Err(e) = state
            .storage
            .set_setting("task_concurrency_limit", &lim.to_string())
        {
            return bad_req(e.to_string());
        }
    }
    if let Some(ref backend) = req.web_search_backend {
        let b = backend.trim().to_ascii_lowercase();
        if !matches!(b.as_str(), "ddgs" | "brave" | "tavily") {
            return bad_req("web_search_backend 仅支持 ddgs / brave / tavily");
        }
        if let Err(e) = state.storage.set_setting("web_search_backend", &b) {
            return bad_req(e.to_string());
        }
    }
    if let Some(ref py) = req.python_interpreter
        && let Err(e) = state.storage.set_setting("python_interpreter", py.trim())
    {
        return bad_req(e.to_string());
    }
    if let Some(ref k) = req.brave_search_api_key
        && let Err(e) = state.storage.set_setting("web_search_brave_key", k.trim())
    {
        return bad_req(e.to_string());
    }
    if let Some(ref k) = req.tavily_search_api_key
        && let Err(e) = state.storage.set_setting("web_search_tavily_key", k.trim())
    {
        return bad_req(e.to_string());
    }

    for (key, val_opt) in [
        ("traffic_capture", req.traffic_capture),
        ("agent_traffic_binding", req.agent_traffic_binding),
        ("task_concurrency_enabled", req.task_concurrency_enabled),
        ("llm_pool_enabled", req.llm_pool_enabled),
        ("llm_pool_bind_fallback", req.llm_pool_bind_fallback),
        ("llm_record", req.llm_record),
        ("constraints_inject_planner", req.constraints_inject_planner),
        ("constraints_inject_worker", req.constraints_inject_worker),
        ("web_search_enabled", req.web_search_enabled),
        ("notify_enabled", req.notify_enabled),
    ] {
        if let Some(v) = val_opt
            && let Err(e) = state.set_bool_setting(key, v)
        {
            return bad_req(e);
        }
    }

    if let Err(e) = state.apply_runtime_settings() {
        return bad_req(e);
    }

    Json(settings_payload(&state)).into_response()
}

pub async fn detect_python(State(state): State<AppState>) -> impl IntoResponse {
    let mut detected = String::new();
    for cand in ["python3", "python"] {
        if let Ok(out) = Command::new("which").arg(cand).output()
            && out.status.success()
        {
            let p = String::from_utf8_lossy(&out.stdout).trim().to_string();
            if !p.is_empty() {
                detected = p;
                break;
            }
        }
        if let Ok(out) = Command::new(cand).arg("--version").output()
            && out.status.success()
        {
            detected = cand.to_string();
            break;
        }
    }
    if detected.is_empty() {
        return (
            StatusCode::NOT_FOUND,
            Json(json!({ "error": "未检测到 python3 或 python" })),
        )
            .into_response();
    }
    let _ = state.storage.set_setting("python_interpreter", &detected);
    Json(json!({ "python_interpreter": detected })).into_response()
}

pub async fn test_proxy(
    State(state): State<AppState>,
    Json(req): Json<ProxyTestReq>,
) -> impl IntoResponse {
    let raw_proxy = req
        .proxy_url
        .unwrap_or_else(|| state.effective_global_proxy());
    let clean_proxy = match validate_proxy_url(&raw_proxy) {
        Ok(v) => v,
        Err(e) => return bad_req(e),
    };
    let target = req
        .target_url
        .as_deref()
        .map(str::trim)
        .filter(|s| !s.is_empty())
        .unwrap_or("https://cp.cloudflare.com/generate_204")
        .to_string();
    if !target.starts_with("http://") && !target.starts_with("https://") {
        return bad_req("测试目标 URL 需以 http:// 或 https:// 开头");
    }

    let mut builder = Client::builder()
        .danger_accept_invalid_certs(true)
        .timeout(Duration::from_secs(8));
    if let Some(ref p) = clean_proxy {
        match reqwest::Proxy::all(p) {
            Ok(px) => builder = builder.proxy(px),
            Err(e) => return bad_req(format!("代理配置无效: {e}")),
        }
    }
    let client = match builder.build() {
        Ok(c) => c,
        Err(e) => return bad_req(format!("构建客户端失败: {e}")),
    };

    let t0 = Instant::now();
    match client.get(&target).send().await {
        Ok(resp) => Json(json!({
            "ok": true,
            "proxy_url": clean_proxy.unwrap_or_default(),
            "target_url": target,
            "status_code": resp.status().as_u16(),
            "latency_ms": t0.elapsed().as_millis() as u64,
        }))
        .into_response(),
        Err(e) => (
            StatusCode::BAD_GATEWAY,
            Json(json!({
                "ok": false,
                "proxy_url": clean_proxy.unwrap_or_default(),
                "target_url": target,
                "latency_ms": t0.elapsed().as_millis() as u64,
                "error": e.to_string(),
            })),
        )
            .into_response(),
    }
}

pub async fn download_ca_pem(State(state): State<AppState>) -> impl IntoResponse {
    let (_, engine_ca) = state.engine.mitm_proxy_info();
    let candidate = engine_ca
        .filter(|p| p.exists())
        .unwrap_or_else(|| state.cfg.ca_dir().join("safeguard-ca.pem"));
    match tokio::fs::read(&candidate).await {
        Ok(bytes) => (
            [
                (header::CONTENT_TYPE, "application/x-pem-file"),
                (
                    header::CONTENT_DISPOSITION,
                    "attachment; filename=\"safeguard-ca.pem\"",
                ),
            ],
            bytes,
        )
            .into_response(),
        Err(_) => (
            StatusCode::NOT_FOUND,
            Json(json!({ "error": "MITM CA 证书尚未生成（请确认未开启 --no-proxy 并重启服务）" })),
        )
            .into_response(),
    }
}
