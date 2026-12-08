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
    pub llm_breaker_soft_trip_after: Option<usize>,
    pub llm_breaker_cooldown_secs: Option<usize>,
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
    pub auto_plain_report: Option<bool>,
    pub auto_evolve: Option<bool>,
    pub default_agent_key: Option<String>,
    pub sandbox_cmd_timeout_secs: Option<usize>,
    pub prompt_cache_enabled: Option<bool>,
    pub planner_idle_skip: Option<bool>,
    pub tool_output_distill: Option<bool>,
    pub tool_dedup_enabled: Option<bool>,
    pub context_fold_chars: Option<usize>,
    pub ext: Option<serde_json::Map<String, Value>>,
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
    let workers = state.effective_default_workers();
    let conc_limit = read_usize(state, "task_concurrency_limit", 5);
    let digest_min = read_usize(state, "notify_digest_interval_min", 15);
    let cmd_timeout = read_usize(state, "sandbox_cmd_timeout_secs", 120);
    let fold_chars = read_usize(state, "context_fold_chars", 128_000).clamp(12_000, 512_000);
    let soft_trip_after = read_usize(state, "llm_breaker_soft_trip_after", 3).clamp(1, 20);
    let cooldown_secs = state
        .storage
        .get_setting("llm_breaker_cooldown_secs")
        .ok()
        .flatten()
        .and_then(|s| s.trim().parse::<usize>().ok())
        .unwrap_or(0)
        .min(3600);
    let default_agent = {
        let s = read_str(state, "default_agent_key", "dispatcher");
        if s.trim().is_empty() {
            "dispatcher".to_string()
        } else {
            s.trim().to_string()
        }
    };
    let mut ext = serde_json::Map::new();
    if let Ok(pairs) = state.storage.list_settings_prefix("ext.") {
        for (k, v) in pairs {
            if let Some(sub) = k.strip_prefix("ext.") {
                let val = serde_json::from_str::<Value>(&v).unwrap_or(Value::String(v));
                ext.insert(sub.to_string(), val);
            }
        }
    }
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
        "llm_breaker_soft_trip_after": soft_trip_after,
        "llm_breaker_cooldown_secs": cooldown_secs,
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
        "auto_plain_report": state.get_bool_setting("auto_plain_report", true),
        "auto_evolve": state.get_bool_setting("auto_evolve", true),
        "default_agent_key": default_agent,
        "sandbox_cmd_timeout_secs": cmd_timeout,
        "prompt_cache_enabled": state.get_bool_setting("prompt_cache_enabled", true),
        "planner_idle_skip": state.get_bool_setting("planner_idle_skip", true),
        "tool_output_distill": state.get_bool_setting("tool_output_distill", true),
        "tool_dedup_enabled": state.get_bool_setting("tool_dedup_enabled", true),
        "context_fold_chars": fold_chars,
        "ext": ext,
    })
}

pub async fn get_settings_schema() -> impl IntoResponse {
    Json(json!({
        "tiers": [
            {
                "key": "required",
                "label": "必须配置",
                "description": "保证系统可连通大模型、安全出网并保护控制台的最小核心配置。",
                "groups": [
                    {
                        "key": "llm_core",
                        "label": "大模型 (LLM) 配置池",
                        "panel": "llm_profiles",
                        "description": "至少配置并激活一个可用的 OpenAI / Anthropic / Responses 模型接口。",
                        "fields": [
                            { "key": "llm_pool_enabled", "label": "启用多模型故障转移池", "type": "boolean", "default": true }
                        ]
                    },
                    {
                        "key": "proxy_core",
                        "label": "网络出口与代理",
                        "panel": "proxy_test",
                        "description": "配置扫描与探测流量出口代理（支持 HTTP / HTTPS / SOCKS5 / SOCKS5H）。",
                        "fields": [
                            { "key": "global_proxy", "label": "全局出口代理 URL", "type": "string", "placeholder": "http://user:pass@host:port 或留空直连" },
                            { "key": "default_agent_key", "label": "首页默认主控 Agent", "type": "string", "default": "dispatcher" }
                        ]
                    },
                    {
                        "key": "account_core",
                        "label": "管理员账号与安全",
                        "panel": "account_security",
                        "description": "管理控制台单层登录用户名与密码凭据。",
                        "fields": []
                    }
                ]
            },
            {
                "key": "advanced",
                "label": "高级配置",
                "description": "引擎并发、自我进化开关、安全护栏、流量代理、外部情报源、MCP 与自定义扩展。",
                "groups": [
                    {
                        "key": "engine_auto",
                        "label": "执行引擎与自我进化",
                        "fields": [
                            { "key": "workers", "label": "单任务默认并发 Worker 数", "type": "number", "min": 1, "max": 64, "default": 3 },
                            { "key": "task_concurrency_enabled", "label": "限制同时运行任务上限", "type": "boolean", "default": false },
                            { "key": "task_concurrency_limit", "label": "最大并行任务数", "type": "number", "min": 1, "max": 64, "default": 5 },
                            { "key": "prompt_cache_enabled", "label": "启用 KV Prompt 缓存 (大幅降低重复输入 Token)", "type": "boolean", "default": true },
                            { "key": "planner_idle_skip", "label": "开启零消耗调度门控 (无变更或积压时跳过空转规划)", "type": "boolean", "default": true },
                            { "key": "tool_output_distill", "label": "工具输出智能蒸馏 (过滤噪声并保留首尾关键信息)", "type": "boolean", "default": true },
                            { "key": "tool_dedup_enabled", "label": "只读工具短期去重缓存 (90秒 TTL)", "type": "boolean", "default": true },
                            { "key": "context_fold_chars", "label": "长对话自动折叠阈值 (字符数)", "type": "number", "min": 12000, "max": 512000, "default": 128000 },
                            { "key": "sandbox_cmd_timeout_secs", "label": "单命令默认超时 (秒)", "type": "number", "min": 5, "max": 600, "default": 120 },
                            { "key": "auto_plain_report", "label": "任务完成后自动生成人话简报", "type": "boolean", "default": true },
                            { "key": "auto_evolve", "label": "任务完成后自动复盘并提出进化建议", "type": "boolean", "default": true },
                            { "key": "constraints_inject_planner", "label": "向 Planner 注入任务约束", "type": "boolean", "default": true },
                            { "key": "constraints_inject_worker", "label": "向 Worker 注入任务约束", "type": "boolean", "default": true },
                            { "key": "llm_pool_bind_fallback", "label": "任务绑定模型异常时自动回退池", "type": "boolean", "default": false },
                            { "key": "llm_record", "label": "录制完整 LLM 调用日志", "type": "boolean", "default": false },
                            { "key": "llm_breaker_soft_trip_after", "label": "软失败熔断阈值 (连续失败次数)", "type": "number", "min": 1, "max": 20, "default": 3 },
                            { "key": "llm_breaker_cooldown_secs", "label": "固定熔断冷却时间 (秒，0=阶梯退避 60s/5m/30m)", "type": "number", "min": 0, "max": 3600, "default": 0 },
                            { "key": "python_interpreter", "label": "Python 解释器路径", "type": "python_path", "placeholder": "python3" }
                        ]
                    },
                    {
                        "key": "traffic_mitm",
                        "label": "MITM 流量录制与证书",
                        "panel": "mitm_ca",
                        "fields": [
                            { "key": "traffic_capture", "label": "开启 MITM 代理流量录制", "type": "boolean", "default": true },
                            { "key": "agent_traffic_binding", "label": "自动绑定代理流量到发现记录", "type": "boolean", "default": false }
                        ]
                    },
                    {
                        "key": "web_search",
                        "label": "在线搜索与外部情报凭证",
                        "panel": "intel_creds",
                        "fields": [
                            { "key": "web_search_enabled", "label": "启用在线搜索工具", "type": "boolean", "default": false },
                            { "key": "web_search_backend", "label": "搜索引擎后端", "type": "select", "options": ["ddgs", "brave", "tavily"], "default": "ddgs" },
                            { "key": "web_search_proxy", "label": "搜索专用代理 URL", "type": "string", "placeholder": "留空则直连" },
                            { "key": "brave_search_api_key", "label": "Brave Search API Key", "type": "secret" },
                            { "key": "tavily_search_api_key", "label": "Tavily API Key", "type": "secret" }
                        ]
                    },
                    {
                        "key": "notify_cfg",
                        "label": "通知推送与摘要频率",
                        "panel": "notify_channels",
                        "fields": [
                            { "key": "notify_enabled", "label": "开启告警与结果推送", "type": "boolean", "default": true },
                            { "key": "notify_public_base_url", "label": "回调/外链公网基址", "type": "string", "placeholder": "https://sec.example.com" },
                            { "key": "notify_digest_interval_min", "label": "汇总推送间隔 (分钟)", "type": "number", "min": 1, "max": 1440, "default": 15 }
                        ]
                    },
                    { "key": "guard_panel", "label": "安全护栏与资产黑名单", "panel": "guard_blacklist", "fields": [] },
                    { "key": "mcp_panel", "label": "MCP 服务接入", "panel": "mcp_servers", "fields": [] },
                    { "key": "ops_panel", "label": "定时巡检、日志与沙箱运行态", "panel": "ops_monitor", "fields": [] },
                    { "key": "ext_kv", "label": "可扩展自定义参数 (ext.*)", "panel": "ext_kv", "fields": [] }
                ]
            }
        ]
    }))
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
        ("auto_plain_report", req.auto_plain_report),
        ("auto_evolve", req.auto_evolve),
        ("prompt_cache_enabled", req.prompt_cache_enabled),
        ("planner_idle_skip", req.planner_idle_skip),
        ("tool_output_distill", req.tool_output_distill),
        ("tool_dedup_enabled", req.tool_dedup_enabled),
    ] {
        if let Some(v) = val_opt
            && let Err(e) = state.set_bool_setting(key, v)
        {
            return bad_req(e);
        }
    }

    if let Some(chars) = req.context_fold_chars {
        if !(12_000..=512_000).contains(&chars) {
            return bad_req("context_fold_chars 需在 12000 到 512000 之间");
        }
        if let Err(e) = state
            .storage
            .set_setting("context_fold_chars", &chars.to_string())
        {
            return bad_req(e.to_string());
        }
    }

    if let Some(secs) = req.sandbox_cmd_timeout_secs {
        if !(5..=600).contains(&secs) {
            return bad_req("sandbox_cmd_timeout_secs 需在 5 到 600 秒之间");
        }
        if let Err(e) = state
            .storage
            .set_setting("sandbox_cmd_timeout_secs", &secs.to_string())
        {
            return bad_req(e.to_string());
        }
    }
    if let Some(n) = req.llm_breaker_soft_trip_after {
        if !(1..=20).contains(&n) {
            return bad_req("llm_breaker_soft_trip_after 需在 1 到 20 之间");
        }
        if let Err(e) = state
            .storage
            .set_setting("llm_breaker_soft_trip_after", &n.to_string())
        {
            return bad_req(e.to_string());
        }
    }
    if let Some(secs) = req.llm_breaker_cooldown_secs {
        if secs > 3600 {
            return bad_req("llm_breaker_cooldown_secs 需在 0 到 3600 秒之间");
        }
        if let Err(e) = state
            .storage
            .set_setting("llm_breaker_cooldown_secs", &secs.to_string())
        {
            return bad_req(e.to_string());
        }
    }
    if let Some(ref ak) = req.default_agent_key {
        let clean = ak.trim();
        if !clean.is_empty()
            && let Err(e) = state.storage.set_setting("default_agent_key", clean)
        {
            return bad_req(e.to_string());
        }
    }
    if let Some(ref ext_map) = req.ext {
        for (sub_key, val) in ext_map {
            let clean = sub_key.trim();
            if clean.is_empty()
                || clean.len() > 64
                || !clean
                    .chars()
                    .all(|c| c.is_ascii_alphanumeric() || matches!(c, '.' | '_' | '-'))
            {
                return bad_req(format!("非法的扩展配置键: {clean}"));
            }
            let full_key = format!("ext.{clean}");
            if val.is_null() {
                if let Err(e) = state.storage.delete_setting(&full_key) {
                    return bad_req(e.to_string());
                }
            } else {
                let s = match val {
                    Value::String(st) => st.clone(),
                    other => other.to_string(),
                };
                if let Err(e) = state.storage.set_setting(&full_key, &s) {
                    return bad_req(e.to_string());
                }
            }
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
        Err(e) => {
            let mut chain = vec![e.to_string()];
            let mut cur: Option<&(dyn std::error::Error + 'static)> =
                std::error::Error::source(&e);
            while let Some(src) = cur {
                let msg = src.to_string();
                if !chain.iter().any(|x| x == &msg) {
                    chain.push(msg);
                }
                cur = src.source();
            }
            (
                StatusCode::BAD_GATEWAY,
                Json(json!({
                    "ok": false,
                    "proxy_url": clean_proxy.unwrap_or_default(),
                    "target_url": target,
                    "latency_ms": t0.elapsed().as_millis() as u64,
                    "error": chain.join(" -> "),
                })),
            )
                .into_response()
        }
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
