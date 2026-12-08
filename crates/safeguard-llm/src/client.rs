use std::collections::VecDeque;
use std::future::Future;
use std::pin::Pin;
use std::sync::Arc;
use std::sync::atomic::{AtomicBool, Ordering};
use std::time::{Duration, Instant};

use futures_util::StreamExt;
use reqwest::Client;
use serde_json::{Value, json};
use tokio::sync::Mutex;

use crate::types::{
    ContentBlock, LlmError, LlmRequest, LlmResponse, Message, Role, ToolDef, Usage,
};

static PROMPT_CACHE_ENABLED: AtomicBool = AtomicBool::new(true);

pub fn set_prompt_cache_enabled(enabled: bool) {
    PROMPT_CACHE_ENABLED.store(enabled, Ordering::Relaxed);
}

pub fn is_prompt_cache_enabled() -> bool {
    PROMPT_CACHE_ENABLED.load(Ordering::Relaxed)
}

fn sorted_tools(tools: &[ToolDef]) -> Vec<&ToolDef> {
    let mut out: Vec<&ToolDef> = tools.iter().collect();
    out.sort_by(|a, b| a.name.cmp(&b.name));
    out.dedup_by(|a, b| a.name == b.name);
    out
}

fn derive_prompt_cache_key(session_id: Option<&str>) -> Option<String> {
    let raw = session_id.map(str::trim).filter(|s| !s.is_empty())?;
    let key = format!("sg:{raw}");
    if key.len() <= 64 {
        return Some(key);
    }
    let mut end = 64;
    while end > 0 && !key.is_char_boundary(end) {
        end -= 1;
    }
    Some(key[..end].to_string())
}

fn should_strip_prompt_cache_key(status: u16, err_body: &str) -> bool {
    if !matches!(status, 400 | 422) {
        return false;
    }
    let low = err_body.to_ascii_lowercase();
    if low.contains("prompt_cache_key") {
        return true;
    }
    let extra_rejected = low.contains("extra inputs")
        || low.contains("unrecognized")
        || low.contains("unknown field")
        || low.contains("unexpected");
    extra_rejected
        && !low.contains("reasoning_effort")
        && !low.contains("reasoning.effort")
        && !low.contains("reasoning effort")
        && !low.contains("stream_options")
}

fn mark_last_cacheable_block(msg: &mut Value) {
    let Some(arr) = msg.get_mut("content").and_then(|v| v.as_array_mut()) else {
        return;
    };
    for blk in arr.iter_mut().rev() {
        let Some(obj) = blk.as_object_mut() else {
            continue;
        };
        let is_empty_text = obj.get("type").and_then(|v| v.as_str()) == Some("text")
            && obj
                .get("text")
                .and_then(|v| v.as_str())
                .is_none_or(|s| s.is_empty());
        if !is_empty_text {
            obj.insert("cache_control".into(), json!({"type": "ephemeral"}));
            return;
        }
    }
}

fn extract_openai_cached_tokens(u: Option<&Value>) -> i64 {
    let Some(u) = u else {
        return 0;
    };
    u.get("prompt_tokens_details")
        .and_then(|d| d.get("cached_tokens"))
        .and_then(|x| x.as_i64())
        .or_else(|| u.get("prompt_cache_hit_tokens").and_then(|x| x.as_i64()))
        .unwrap_or(0)
}

pub type BoxFuture<'a, T> = Pin<Box<dyn Future<Output = T> + Send + 'a>>;

#[derive(Debug, Clone, Default)]
pub struct ProviderCallMeta {
    pub profile_id: Option<i64>,
    pub profile_name: String,
    pub model: String,
}

pub trait LlmProvider: Send + Sync {
    fn complete<'a>(&'a self, req: &'a LlmRequest) -> BoxFuture<'a, Result<LlmResponse, LlmError>>;

    fn call_meta(&self) -> ProviderCallMeta {
        ProviderCallMeta::default()
    }

    fn complete_traced<'a>(
        &'a self,
        req: &'a LlmRequest,
    ) -> BoxFuture<'a, Result<(LlmResponse, ProviderCallMeta), LlmError>> {
        Box::pin(async move { Ok((self.complete(req).await?, self.call_meta())) })
    }

    fn context_window_k(&self) -> i32 {
        128
    }

    fn supports_image(&self) -> bool {
        false
    }
}

#[derive(Debug, Clone)]
pub struct ProfileConfig {
    pub id: i64,
    pub name: String,
    pub format: String,
    pub base_url: String,
    pub proxy: String,
    pub model: String,
    pub api_key: String,
    pub rate_per_second: f64,
    pub rate_per_minute: f64,
    pub context_window_k: i32,
    pub max_tokens: i32,
    pub max_tokens_field: String,
    pub session_header_key: String,
    pub streaming: bool,
    pub timeout_secs: i32,
    pub temperature: Option<f64>,
    pub reasoning_effort: String,
    pub prompt_cache_mode: String,
    pub extra_headers: Vec<(String, String)>,
    pub extra_body: serde_json::Map<String, Value>,
    pub input_modalities: Vec<String>,
    pub reasoning_efforts: Vec<(String, Option<String>)>,
}

pub fn parse_extra_headers(raw: &str) -> Result<Vec<(String, String)>, String> {
    let t = raw.trim();
    if t.is_empty() {
        return Ok(Vec::new());
    }
    let map: serde_json::Map<String, Value> =
        serde_json::from_str(t).map_err(|e| format!("extra_headers_json 格式错误: {e}"))?;
    let mut out = Vec::with_capacity(map.len());
    for (k, v) in map {
        let key = k.trim().to_string();
        let Some(s) = v.as_str() else {
            return Err(format!("extra_headers_json 中请求头 '{k}' 的值必须为字符串"));
        };
        if key.is_empty() {
            return Err("extra_headers_json 包含空请求头名称".to_string());
        }
        out.push((key, s.to_string()));
    }
    Ok(out)
}

pub fn parse_extra_body(raw: &str) -> Result<serde_json::Map<String, Value>, String> {
    let t = raw.trim();
    if t.is_empty() {
        return Ok(serde_json::Map::new());
    }
    serde_json::from_str(t).map_err(|e| format!("extra_body_json 格式错误: {e}"))
}

pub fn parse_input_modalities(raw: &str) -> Result<Vec<String>, String> {
    let t = raw.trim();
    if t.is_empty() {
        return Ok(vec!["text".to_string()]);
    }
    let arr: Vec<String> =
        serde_json::from_str(t).map_err(|e| format!("input_modalities_json 格式错误: {e}"))?;
    let mut out = Vec::with_capacity(2);
    for m in arr {
        let low = m.trim().to_ascii_lowercase();
        if !matches!(low.as_str(), "text" | "image") {
            return Err(format!("不支持的输入模态: {m}"));
        }
        if !out.contains(&low) {
            out.push(low);
        }
    }
    if out.is_empty() {
        return Err("input_modalities_json 至少需要包含一种输入模态".to_string());
    }
    Ok(out)
}

pub fn parse_reasoning_efforts(raw: &str) -> Result<Vec<(String, Option<String>)>, String> {
    let t = raw.trim();
    if t.is_empty() {
        return Ok(Vec::new());
    }
    let map: serde_json::Map<String, Value> =
        serde_json::from_str(t).map_err(|e| format!("reasoning_efforts_json 格式错误: {e}"))?;
    let mut out = Vec::with_capacity(map.len());
    let mut has_non_off = false;
    for (k, v) in map {
        let lk = k.trim().to_ascii_lowercase();
        if !matches!(
            lk.as_str(),
            "off" | "minimal" | "low" | "medium" | "high" | "xhigh" | "max"
        ) {
            return Err(format!("无效推理档位名称: {k}"));
        }
        if lk == "off" {
            let wire = match v {
                Value::Null => None,
                Value::String(s) => {
                    let ts = s.trim().to_string();
                    (!ts.is_empty()).then_some(ts)
                }
                _ => return Err("reasoning_efforts['off'] 必须为 null 或字符串".to_string()),
            };
            out.push((lk, wire));
        } else {
            let Some(s) = v.as_str().map(str::trim).filter(|s| !s.is_empty()) else {
                return Err(format!("推理档位 '{lk}' 需要填写非空 API 参数值"));
            };
            has_non_off = true;
            out.push((lk, Some(s.to_string())));
        }
    }
    if !has_non_off {
        return Err("reasoning_efforts_json 至少需要包含一个非 off 的思考档位".to_string());
    }
    Ok(out)
}

struct RateGate {
    min_interval: Option<Duration>,
    last_call: Option<Instant>,
    rpm_limit: Option<usize>,
    rpm_window: VecDeque<Instant>,
}

pub fn resolve_openai_chat_url(base_url: &str) -> String {
    let mut b = base_url.trim().trim_end_matches('/');
    if b.is_empty() {
        return "https://api.openai.com/v1/chat/completions".to_string();
    }
    if let Some(stripped) = b.strip_suffix("/chat/completions") {
        b = stripped.trim_end_matches('/');
    }
    format!("{b}/chat/completions")
}

pub fn resolve_anthropic_messages_url(base_url: &str) -> String {
    let mut b = base_url.trim().trim_end_matches('/');
    if b.is_empty() {
        return "https://api.anthropic.com/v1/messages".to_string();
    }
    if let Some(stripped) = b.strip_suffix("/v1/messages") {
        b = stripped.trim_end_matches('/');
    } else if let Some(stripped) = b.strip_suffix("/messages") {
        b = stripped.trim_end_matches('/');
    }
    if b.ends_with("/v1") {
        format!("{b}/messages")
    } else {
        format!("{b}/v1/messages")
    }
}

pub fn resolve_openai_responses_url(base_url: &str) -> String {
    let mut b = base_url.trim().trim_end_matches('/');
    if b.is_empty() {
        return "https://api.openai.com/v1/responses".to_string();
    }
    if let Some(stripped) = b.strip_suffix("/responses") {
        b = stripped.trim_end_matches('/');
    }
    format!("{b}/responses")
}

pub struct HttpLlmProvider {
    cfg: ProfileConfig,
    client: Client,
    rate_gate: Mutex<RateGate>,
    anthropic_cache_ok: AtomicBool,
    openai_stream_usage_ok: AtomicBool,
    openai_prompt_cache_key_ok: AtomicBool,
    reasoning_effort_override: std::sync::RwLock<Option<Option<String>>>,
}

impl HttpLlmProvider {
    pub fn new(cfg: ProfileConfig, _shared_client: Option<Client>) -> Result<Self, LlmError> {
        let timeout = Duration::from_secs(if cfg.timeout_secs <= 0 {
            180
        } else {
            cfg.timeout_secs.clamp(10, 900) as u64
        });
        let client = if cfg.proxy.trim().is_empty() {
            Client::builder()
                .redirect(reqwest::redirect::Policy::none())
                .timeout(timeout)
                .build()
                .map_err(|e| LlmError::transport(format!("client build: {e}")))?
        } else {
            let proxy = reqwest::Proxy::all(cfg.proxy.trim())
                .map_err(|e| LlmError::transport(format!("invalid proxy: {e}")))?;
            Client::builder()
                .redirect(reqwest::redirect::Policy::none())
                .proxy(proxy)
                .timeout(timeout)
                .build()
                .map_err(|e| LlmError::transport(format!("client build: {e}")))?
        };
        let min_interval = if cfg.rate_per_second.is_finite() && cfg.rate_per_second > 0.0 {
            let clamped = cfg.rate_per_second.clamp(0.01, 10_000.0);
            Some(Duration::from_secs_f64(1.0 / clamped))
        } else {
            None
        };
        let rpm_limit = if cfg.rate_per_minute.is_finite() && cfg.rate_per_minute > 0.0 {
            let clamped = cfg.rate_per_minute.clamp(1.0, 600_000.0);
            Some((clamped.floor() as usize).max(1))
        } else {
            None
        };
        Ok(Self {
            cfg,
            client,
            rate_gate: Mutex::new(RateGate {
                min_interval,
                last_call: None,
                rpm_limit,
                rpm_window: VecDeque::new(),
            }),
            anthropic_cache_ok: AtomicBool::new(true),
            openai_stream_usage_ok: AtomicBool::new(true),
            openai_prompt_cache_key_ok: AtomicBool::new(true),
            reasoning_effort_override: std::sync::RwLock::new(None),
        })
    }

    fn effective_prompt_cache(&self) -> bool {
        match self.cfg.prompt_cache_mode.trim().to_ascii_lowercase().as_str() {
            "on" => true,
            "off" => false,
            _ => is_prompt_cache_enabled(),
        }
    }

    fn resolve_max_tokens(req_cap: Option<i32>, cfg_cap: i32) -> Option<i32> {
        match (req_cap.filter(|&v| v > 0), (cfg_cap > 0).then_some(cfg_cap)) {
            (Some(r), Some(c)) => Some(r.min(c)),
            (Some(r), None) => Some(r),
            (None, Some(c)) => Some(c),
            (None, None) => None,
        }
    }

    fn resolve_openai_max_tokens(&self, req_cap: Option<i32>) -> Option<i32> {
        if self.effective_reasoning_wire().is_some()
            && let Some(r) = req_cap.filter(|&v| v > 64)
        {
            return if self.cfg.max_tokens > 0 {
                Some(self.cfg.max_tokens.max(r))
            } else {
                None
            };
        }
        Self::resolve_max_tokens(req_cap, self.cfg.max_tokens)
    }

    fn merge_extra_body(&self, body: &mut serde_json::Map<String, Value>, reserved: &[&str]) {
        for (k, v) in &self.cfg.extra_body {
            if !reserved.contains(&k.as_str()) {
                body.insert(k.clone(), v.clone());
            }
        }
    }

    fn active_reasoning_wire(&self) -> Option<String> {
        let eff = self.cfg.reasoning_effort.trim().to_ascii_lowercase();
        if eff.is_empty() || eff == "off" {
            return None;
        }
        if !self.cfg.reasoning_efforts.is_empty() {
            return self
                .cfg
                .reasoning_efforts
                .iter()
                .find(|(k, _)| k.eq_ignore_ascii_case(&eff))
                .and_then(|(_, wire)| wire.as_deref().map(str::trim).filter(|s| !s.is_empty()))
                .map(str::to_string);
        }
        Some(eff)
    }

    fn effective_reasoning_wire(&self) -> Option<String> {
        if let Ok(guard) = self.reasoning_effort_override.read()
            && let Some(ov) = &*guard
        {
            return ov.clone();
        }
        self.active_reasoning_wire()
    }

    fn anthropic_thinking_budget(&self) -> Option<i32> {
        let wire = self.effective_reasoning_wire()?;
        if let Ok(n) = wire.trim().parse::<i32>()
            && n >= 1024
        {
            return Some(n);
        }
        match wire.trim().to_ascii_lowercase().as_str() {
            "minimal" => Some(1024),
            "low" => Some(2048),
            "medium" => Some(8192),
            "high" => Some(16384),
            "xhigh" | "max" => Some(32768),
            _ => Some(8192),
        }
    }

    fn apply_extra_headers(
        &self,
        mut rb: reqwest::RequestBuilder,
        req: &LlmRequest,
    ) -> reqwest::RequestBuilder {
        if !self.cfg.session_header_key.trim().is_empty()
            && let Some(sid) = &req.session_id
        {
            rb = rb.header(self.cfg.session_header_key.trim(), sid);
        }
        for (k, v) in &self.cfg.extra_headers {
            rb = rb.header(k.as_str(), v.as_str());
        }
        rb
    }

    async fn wait_rate_limit(&self) {
        let sleep_for = {
            let mut gate = self.rate_gate.lock().await;
            let now = Instant::now();
            let mut scheduled = now;

            if let Some(interval) = gate.min_interval
                && let Some(prev) = gate.last_call
            {
                let target = prev + interval;
                if target > scheduled {
                    scheduled = target;
                }
            }

            if let Some(rpm) = gate.rpm_limit {
                let window = Duration::from_secs(60);
                while gate
                    .rpm_window
                    .front()
                    .is_some_and(|t| scheduled.saturating_duration_since(*t) >= window)
                {
                    gate.rpm_window.pop_front();
                }
                if gate.rpm_window.len() >= rpm
                    && let Some(oldest) = gate.rpm_window.front()
                {
                    let target = *oldest + window;
                    if target > scheduled {
                        scheduled = target;
                    }
                    gate.rpm_window.pop_front();
                }
                gate.rpm_window.push_back(scheduled);
            }

            if gate.min_interval.is_some() {
                gate.last_call = Some(scheduled);
            }
            scheduled.saturating_duration_since(now)
        };
        if !sleep_for.is_zero() {
            tokio::time::sleep(sleep_for).await;
        }
    }

    fn build_openai_body(
        &self,
        req: &LlmRequest,
        msgs: &[Value],
        include_stream_usage: bool,
        include_prompt_cache_key: bool,
    ) -> Value {
        let mut body = serde_json::Map::new();
        body.insert("model".into(), json!(self.cfg.model));
        body.insert("messages".into(), Value::Array(msgs.to_vec()));
        body.insert("stream".into(), json!(self.cfg.streaming));
        if self.cfg.streaming && include_stream_usage {
            body.insert("stream_options".into(), json!({ "include_usage": true }));
        }

        if !req.tools.is_empty() {
            let tools: Vec<Value> = sorted_tools(&req.tools)
                .into_iter()
                .map(|t| {
                    json!({
                        "type": "function",
                        "function": {
                            "name": t.name,
                            "description": t.description,
                            "parameters": t.parameters
                        }
                    })
                })
                .collect();
            body.insert("tools".into(), Value::Array(tools));
        }

        if let Some(m) = self.resolve_openai_max_tokens(req.max_tokens) {
            let field = if self.cfg.max_tokens_field.trim().is_empty() {
                "max_tokens"
            } else {
                self.cfg.max_tokens_field.trim()
            };
            body.insert(field.into(), json!(m));
        }

        if let Some(t) = self.cfg.temperature {
            body.insert("temperature".into(), json!(t));
        }
        if let Some(wire) = self.effective_reasoning_wire() {
            body.insert("reasoning_effort".into(), json!(wire));
        }
        if include_prompt_cache_key
            && let Some(cache_key) = derive_prompt_cache_key(req.session_id.as_deref())
        {
            body.insert("prompt_cache_key".into(), json!(cache_key));
        }
        self.merge_extra_body(&mut body, &["model", "messages", "stream"]);

        Value::Object(body)
    }

    fn build_openai_messages(&self, req: &LlmRequest) -> Vec<Value> {
        let image_ok = self.supports_image();
        let mut msgs = Vec::new();
        if !req.system.trim().is_empty() {
            msgs.push(json!({ "role": "system", "content": req.system }));
        }
        for m in &req.messages {
            match m.role {
                Role::System => msgs.push(json!({ "role": "system", "content": m.text() })),
                Role::User => {
                    let mut tool_results = Vec::new();
                    let mut text_parts: Vec<String> = Vec::new();
                    let mut parts: Vec<Value> = Vec::new();
                    let mut has_real_image = false;
                    for b in &m.blocks {
                        match b {
                            ContentBlock::Text { text } => {
                                text_parts.push(text.clone());
                                parts.push(json!({ "type": "text", "text": text }));
                            }
                            ContentBlock::Image {
                                media_type,
                                data_base64,
                            } => {
                                if image_ok {
                                    has_real_image = true;
                                    parts.push(json!({
                                        "type": "image_url",
                                        "image_url": {
                                            "url": format!("data:{media_type};base64,{data_base64}")
                                        }
                                    }));
                                } else {
                                    let fallback = "[image omitted: model does not support image input]";
                                    text_parts.push(fallback.to_string());
                                    parts.push(json!({ "type": "text", "text": fallback }));
                                }
                            }
                            ContentBlock::ToolResult {
                                tool_use_id,
                                content,
                                ..
                            } => tool_results.push(json!({
                                "role": "tool",
                                "tool_call_id": tool_use_id,
                                "content": content
                            })),
                            ContentBlock::ToolUse { .. } => {}
                        }
                    }
                    for tr in tool_results {
                        msgs.push(tr);
                    }
                    if has_real_image {
                        msgs.push(json!({ "role": "user", "content": parts }));
                    } else if !text_parts.is_empty() {
                        msgs.push(json!({ "role": "user", "content": text_parts.join("\n") }));
                    }
                }
                Role::Assistant => {
                    let mut tool_calls = Vec::new();
                    for (id, name, input) in m.tool_uses() {
                        tool_calls.push(json!({
                            "id": id,
                            "type": "function",
                            "function": {
                                "name": name,
                                "arguments": input.to_string(),
                            }
                        }));
                    }
                    let mut obj = serde_json::Map::new();
                    obj.insert("role".into(), json!("assistant"));
                    let t = m.text();
                    if !t.is_empty() || tool_calls.is_empty() {
                        obj.insert("content".into(), json!(t));
                    }
                    if !tool_calls.is_empty() {
                        obj.insert("tool_calls".into(), Value::Array(tool_calls));
                    }
                    msgs.push(Value::Object(obj));
                }
                Role::Tool => {
                    for b in &m.blocks {
                        if let ContentBlock::ToolResult {
                            tool_use_id,
                            content,
                            ..
                        } = b
                        {
                            msgs.push(json!({
                                "role": "tool",
                                "tool_call_id": tool_use_id,
                                "content": content
                            }));
                        }
                    }
                }
            }
        }
        msgs
    }

    async fn call_openai(&self, req: &LlmRequest) -> Result<LlmResponse, LlmError> {
        let url = resolve_openai_chat_url(&self.cfg.base_url);
        let msgs = self.build_openai_messages(req);

        let mut final_resp = None;
        for attempt in 0..4 {
            let include_usage =
                self.cfg.streaming && self.openai_stream_usage_ok.load(Ordering::Relaxed);
            let send_cache_key = self.effective_prompt_cache()
                && self.openai_prompt_cache_key_ok.load(Ordering::Relaxed)
                && derive_prompt_cache_key(req.session_id.as_deref()).is_some();
            let current_wire = self.effective_reasoning_wire();
            let body = self.build_openai_body(req, &msgs, include_usage, send_cache_key);
            let rb = self
                .client
                .post(&url)
                .bearer_auth(&self.cfg.api_key)
                .json(&body);
            let resp = self
                .apply_extra_headers(rb, req)
                .send()
                .await
                .map_err(|e| LlmError::transport(e.to_string()))?;
            let status = resp.status().as_u16();
            if resp.status().is_success() {
                final_resp = Some(resp);
                break;
            }
            let txt = resp.text().await.unwrap_or_default();
            if attempt < 3 {
                if status == 400
                    && include_usage
                    && txt.to_ascii_lowercase().contains("stream_options")
                {
                    self.openai_stream_usage_ok.store(false, Ordering::Relaxed);
                    continue;
                }
                if send_cache_key && should_strip_prompt_cache_key(status, &txt) {
                    self.openai_prompt_cache_key_ok
                        .store(false, Ordering::Relaxed);
                    tracing::warn!(
                        profile = %self.cfg.name,
                        model = %self.cfg.model,
                        "upstream rejected prompt_cache_key; disabling for this provider and retrying"
                    );
                    continue;
                }
                if matches!(status, 400 | 422)
                    && let Some(ref wire) = current_wire
                    && let Some(next_ov) = negotiate_reasoning_fallback(wire, &txt)
                {
                    if let Ok(mut guard) = self.reasoning_effort_override.write() {
                        *guard = Some(next_ov.clone());
                    }
                    tracing::warn!(
                        profile = %self.cfg.name,
                        model = %self.cfg.model,
                        from = %wire,
                        to = ?next_ov,
                        "upstream rejected reasoning_effort; adapting and retrying"
                    );
                    continue;
                }
            }
            return Err(LlmError::http(status, txt));
        }
        let resp = final_resp.ok_or_else(|| LlmError::transport("openai call attempts exhausted"))?;

        if self.cfg.streaming {
            parse_openai_sse(resp).await
        } else {
            let v: Value = resp
                .json()
                .await
                .map_err(|e| LlmError::transport(e.to_string()))?;
            parse_openai_json(&v)
        }
    }

    fn build_anthropic_body(&self, req: &LlmRequest, use_cache: bool) -> Value {
        let image_ok = self.supports_image();
        let mut msgs: Vec<Value> = Vec::with_capacity(req.messages.len());
        for m in &req.messages {
            let role_s = match m.role {
                Role::Assistant => "assistant",
                _ => "user",
            };
            let blocks: Vec<Value> = m
                .blocks
                .iter()
                .map(|b| match b {
                    ContentBlock::Text { text } => json!({"type":"text","text":text}),
                    ContentBlock::Image {
                        media_type,
                        data_base64,
                    } => {
                        if image_ok {
                            json!({
                                "type": "image",
                                "source": {
                                    "type": "base64",
                                    "media_type": media_type,
                                    "data": data_base64,
                                }
                            })
                        } else {
                            json!({
                                "type": "text",
                                "text": "[image omitted: model does not support image input]"
                            })
                        }
                    }
                    ContentBlock::ToolUse { id, name, input } => {
                        json!({"type":"tool_use","id":id,"name":name,"input":input})
                    }
                    ContentBlock::ToolResult {
                        tool_use_id,
                        content,
                        is_error,
                    } => {
                        json!({"type":"tool_result","tool_use_id":tool_use_id,"content":content,"is_error":is_error})
                    }
                })
                .collect();
            msgs.push(json!({"role": role_s, "content": blocks}));
        }

        if use_cache && !msgs.is_empty() {
            let last_idx = msgs.len() - 1;
            mark_last_cacheable_block(&mut msgs[last_idx]);
            if msgs.len() >= 3 {
                let anchor_idx = msgs.len() - 3;
                mark_last_cacheable_block(&mut msgs[anchor_idx]);
            }
        }

        let mut max_tok = Self::resolve_max_tokens(req.max_tokens, self.cfg.max_tokens).unwrap_or(4096);
        let thinking_budget = self.anthropic_thinking_budget();
        if let Some(budget) = thinking_budget {
            max_tok = max_tok.max(budget.saturating_add(1024));
        }

        let mut body = serde_json::Map::new();
        body.insert("model".into(), json!(self.cfg.model));
        body.insert("max_tokens".into(), json!(max_tok));
        body.insert("messages".into(), Value::Array(msgs));
        if let Some(budget) = thinking_budget {
            body.insert(
                "thinking".into(),
                json!({ "type": "enabled", "budget_tokens": budget }),
            );
        } else if let Some(t) = self.cfg.temperature {
            body.insert("temperature".into(), json!(t));
        }
        if !req.system.trim().is_empty() {
            if use_cache {
                body.insert(
                    "system".into(),
                    json!([{
                        "type": "text",
                        "text": req.system,
                        "cache_control": { "type": "ephemeral" }
                    }]),
                );
            } else {
                body.insert("system".into(), json!(req.system));
            }
        }
        if !req.tools.is_empty() {
            let mut tools: Vec<Value> = sorted_tools(&req.tools)
                .into_iter()
                .map(|t| {
                    json!({
                        "name": t.name,
                        "description": t.description,
                        "input_schema": t.parameters
                    })
                })
                .collect();
            if use_cache
                && let Some(last_tool) = tools.last_mut().and_then(|v| v.as_object_mut())
            {
                last_tool.insert("cache_control".into(), json!({"type":"ephemeral"}));
            }
            body.insert("tools".into(), Value::Array(tools));
        }
        self.merge_extra_body(&mut body, &["model", "messages", "stream"]);

        Value::Object(body)
    }

    async fn send_anthropic(
        &self,
        url: &str,
        req: &LlmRequest,
        use_cache: bool,
    ) -> Result<LlmResponse, LlmError> {
        let body = self.build_anthropic_body(req, use_cache);
        let rb = self
            .client
            .post(url)
            .header("x-api-key", &self.cfg.api_key)
            .header("anthropic-version", "2023-06-01")
            .json(&body);
        let rb = self.apply_extra_headers(rb, req);

        let resp = rb
            .send()
            .await
            .map_err(|e| LlmError::transport(e.to_string()))?;
        let status = resp.status().as_u16();
        if !resp.status().is_success() {
            let txt = resp.text().await.unwrap_or_default();
            return Err(LlmError::http(status, txt));
        }
        let v: Value = resp
            .json()
            .await
            .map_err(|e| LlmError::transport(e.to_string()))?;
        parse_anthropic_json(&v)
    }

    async fn call_anthropic(&self, req: &LlmRequest) -> Result<LlmResponse, LlmError> {
        let url = resolve_anthropic_messages_url(&self.cfg.base_url);
        let use_cache =
            self.effective_prompt_cache() && self.anthropic_cache_ok.load(Ordering::Relaxed);
        match self.send_anthropic(&url, req, use_cache).await {
            Ok(resp) => Ok(resp),
            Err(e) if use_cache && e.status == Some(400) => {
                let low = e.message.to_ascii_lowercase();
                if low.contains("cache_control")
                    || low.contains("ephemeral")
                    || low.contains("prompt caching")
                    || low.contains("prompt_caching")
                {
                    self.anthropic_cache_ok.store(false, Ordering::Relaxed);
                    self.wait_rate_limit().await;
                    return self.send_anthropic(&url, req, false).await;
                }
                Err(e)
            }
            Err(e) => Err(e),
        }
    }

    fn build_openai_responses_body(
        &self,
        req: &LlmRequest,
        include_prompt_cache_key: bool,
    ) -> Value {
        let image_ok = self.supports_image();
        let mut input_items = Vec::new();
        for m in &req.messages {
            match m.role {
                Role::System => {
                    input_items.push(json!({ "role": "developer", "content": m.text() }));
                }
                Role::User | Role::Tool => {
                    let mut text_parts: Vec<String> = Vec::new();
                    let mut parts: Vec<Value> = Vec::new();
                    let mut has_real_image = false;
                    for b in &m.blocks {
                        match b {
                            ContentBlock::Text { text } => {
                                text_parts.push(text.clone());
                                parts.push(json!({ "type": "input_text", "text": text }));
                            }
                            ContentBlock::Image {
                                media_type,
                                data_base64,
                            } => {
                                if image_ok {
                                    has_real_image = true;
                                    parts.push(json!({
                                        "type": "input_image",
                                        "image_url": format!("data:{media_type};base64,{data_base64}")
                                    }));
                                } else {
                                    let fallback = "[image omitted: model does not support image input]";
                                    text_parts.push(fallback.to_string());
                                    parts.push(json!({ "type": "input_text", "text": fallback }));
                                }
                            }
                            ContentBlock::ToolResult {
                                tool_use_id,
                                content,
                                ..
                            } => input_items.push(json!({
                                "type": "function_call_output",
                                "call_id": tool_use_id,
                                "output": content
                            })),
                            ContentBlock::ToolUse { .. } => {}
                        }
                    }
                    if has_real_image {
                        input_items.push(json!({ "role": "user", "content": parts }));
                    } else if !text_parts.is_empty() {
                        input_items.push(json!({
                            "role": "user",
                            "content": text_parts.join("\n")
                        }));
                    }
                }
                Role::Assistant => {
                    let t = m.text();
                    if !t.is_empty() {
                        input_items.push(json!({ "role": "assistant", "content": t }));
                    }
                    for (id, name, input) in m.tool_uses() {
                        input_items.push(json!({
                            "type": "function_call",
                            "call_id": id,
                            "name": name,
                            "arguments": input.to_string()
                        }));
                    }
                }
            }
        }

        let mut body = serde_json::Map::new();
        body.insert("model".into(), json!(self.cfg.model));
        body.insert("input".into(), Value::Array(input_items));
        if !req.system.trim().is_empty() {
            body.insert("instructions".into(), json!(req.system));
        }
        if !req.tools.is_empty() {
            let tools: Vec<Value> = sorted_tools(&req.tools)
                .into_iter()
                .map(|t| {
                    json!({
                        "type": "function",
                        "name": t.name,
                        "description": t.description,
                        "parameters": t.parameters
                    })
                })
                .collect();
            body.insert("tools".into(), Value::Array(tools));
        }
        if let Some(m) = self.resolve_openai_max_tokens(req.max_tokens) {
            body.insert("max_output_tokens".into(), json!(m));
        }
        if let Some(t) = self.cfg.temperature {
            body.insert("temperature".into(), json!(t));
        }
        if let Some(wire) = self.effective_reasoning_wire() {
            body.insert("reasoning".into(), json!({ "effort": wire }));
        }
        if include_prompt_cache_key
            && let Some(cache_key) = derive_prompt_cache_key(req.session_id.as_deref())
        {
            body.insert("prompt_cache_key".into(), json!(cache_key));
        }
        self.merge_extra_body(&mut body, &["model", "input"]);
        Value::Object(body)
    }

    async fn call_openai_responses(&self, req: &LlmRequest) -> Result<LlmResponse, LlmError> {
        let url = resolve_openai_responses_url(&self.cfg.base_url);
        let mut final_resp = None;
        for attempt in 0..3 {
            let send_cache_key = self.effective_prompt_cache()
                && self.openai_prompt_cache_key_ok.load(Ordering::Relaxed)
                && derive_prompt_cache_key(req.session_id.as_deref()).is_some();
            let current_wire = self.effective_reasoning_wire();
            let payload = self.build_openai_responses_body(req, send_cache_key);

            let rb = self
                .client
                .post(&url)
                .bearer_auth(&self.cfg.api_key)
                .json(&payload);
            let rb = self.apply_extra_headers(rb, req);

            let resp = rb
                .send()
                .await
                .map_err(|e| LlmError::transport(e.to_string()))?;
            let status = resp.status().as_u16();
            if resp.status().is_success() {
                final_resp = Some(resp);
                break;
            }
            let txt = resp.text().await.unwrap_or_default();
            if attempt < 2 {
                if send_cache_key && should_strip_prompt_cache_key(status, &txt) {
                    self.openai_prompt_cache_key_ok
                        .store(false, Ordering::Relaxed);
                    tracing::warn!(
                        profile = %self.cfg.name,
                        model = %self.cfg.model,
                        "upstream rejected responses prompt_cache_key; disabling and retrying"
                    );
                    continue;
                }
                if matches!(status, 400 | 422)
                    && let Some(ref wire) = current_wire
                    && let Some(next_ov) = negotiate_reasoning_fallback(wire, &txt)
                {
                    if let Ok(mut guard) = self.reasoning_effort_override.write() {
                        *guard = Some(next_ov.clone());
                    }
                    tracing::warn!(
                        profile = %self.cfg.name,
                        model = %self.cfg.model,
                        from = %wire,
                        to = ?next_ov,
                        "upstream rejected reasoning_effort; adapting and retrying"
                    );
                    continue;
                }
            }
            return Err(LlmError::http(status, txt));
        }
        let resp = final_resp.ok_or_else(|| LlmError::transport("responses call attempts exhausted"))?;
        let v: Value = resp
            .json()
            .await
            .map_err(|e| LlmError::transport(e.to_string()))?;
        parse_openai_responses_json(&v)
    }
}

pub(crate) fn negotiate_reasoning_fallback(
    current_wire: &str,
    err_body: &str,
) -> Option<Option<String>> {
    let low = err_body.to_ascii_lowercase();
    if !(low.contains("reasoning_effort")
        || low.contains("reasoning.effort")
        || low.contains("reasoning effort"))
    {
        return None;
    }

    let markers = [
        "supported levels:",
        "supported values:",
        "allowed values:",
        "valid values:",
        "must be one of",
    ];
    for marker in markers {
        if let Some(pos) = low.find(marker) {
            let tail = &low[pos + marker.len()..];
            let mut end = tail.len();
            let mut escaped = false;
            for (idx, ch) in tail.char_indices() {
                if !escaped && matches!(ch, '"' | '}' | '\n' | ';' | '.') {
                    end = idx;
                    break;
                }
                if ch == '\\' {
                    escaped = !escaped;
                } else {
                    escaped = false;
                }
            }
            let segment = &tail[..end];
            let candidates: Vec<&str> = segment
                .split(|c: char| {
                    matches!(
                        c,
                        ',' | '|' | '/' | '[' | ']' | '(' | ')' | '\'' | '"' | '\\' | ':'
                    ) || c.is_whitespace()
                })
                .filter(|tok| {
                    !tok.is_empty()
                        && tok.chars().all(|c| c.is_ascii_alphanumeric() || c == '-' || c == '_')
                        && !matches!(
                            *tok,
                            "or" | "and"
                                | "are"
                                | "is"
                                | "the"
                                | "by"
                                | "of"
                                | "be"
                                | "one"
                                | "levels"
                                | "values"
                        )
                        && !tok.eq_ignore_ascii_case(current_wire)
                })
                .collect();

            if !candidates.is_empty() {
                let prefs: &[&str] = match current_wire.trim().to_ascii_lowercase().as_str() {
                    "medium" => &["high", "low", "xhigh", "minimal", "max"],
                    "max" => &["xhigh", "high", "medium", "low"],
                    "xhigh" => &["high", "max", "medium", "low"],
                    "high" => &["xhigh", "medium", "low", "max"],
                    "low" => &["minimal", "medium", "high"],
                    "minimal" => &["low", "medium", "high"],
                    _ => &[],
                };
                for p in prefs {
                    if let Some(hit) = candidates.iter().find(|c| *c == p) {
                        return Some(Some((*hit).to_string()));
                    }
                }
                return Some(Some(candidates[0].to_string()));
            }
        }
    }

    let reject_phrases = [
        "not supported",
        "unsupported",
        "unknown",
        "unrecognized",
        "invalid",
        "extra inputs",
        "not allowed",
        "unexpected",
        "forbidden",
    ];
    if reject_phrases.iter().any(|p| low.contains(p)) {
        return Some(None);
    }
    None
}

impl LlmProvider for HttpLlmProvider {
    fn complete<'a>(&'a self, req: &'a LlmRequest) -> BoxFuture<'a, Result<LlmResponse, LlmError>> {
        Box::pin(async move {
            self.wait_rate_limit().await;
            match self.cfg.format.as_str() {
                "anthropic" => self.call_anthropic(req).await,
                "openai-responses" => self.call_openai_responses(req).await,
                _ => self.call_openai(req).await,
            }
        })
    }

    fn call_meta(&self) -> ProviderCallMeta {
        ProviderCallMeta {
            profile_id: (self.cfg.id > 0).then_some(self.cfg.id),
            profile_name: self.cfg.name.clone(),
            model: self.cfg.model.clone(),
        }
    }

    fn complete_traced<'a>(
        &'a self,
        req: &'a LlmRequest,
    ) -> BoxFuture<'a, Result<(LlmResponse, ProviderCallMeta), LlmError>> {
        Box::pin(async move {
            let resp = self.complete(req).await?;
            Ok((resp, self.call_meta()))
        })
    }

    fn context_window_k(&self) -> i32 {
        self.cfg.context_window_k.max(4)
    }

    fn supports_image(&self) -> bool {
        self.cfg
            .input_modalities
            .iter()
            .any(|m| m.eq_ignore_ascii_case("image"))
    }
}

pub fn parse_openai_json(v: &Value) -> Result<LlmResponse, LlmError> {
    let choice = v
        .get("choices")
        .and_then(|c| c.get(0))
        .ok_or_else(|| LlmError::transport("openai response missing choices[0]"))?;
    let msg = choice
        .get("message")
        .ok_or_else(|| LlmError::transport("openai choice missing message"))?;

    let mut blocks = Vec::new();
    if let Some(txt) = msg.get("content").and_then(|c| c.as_str())
        && !txt.is_empty()
    {
        blocks.push(ContentBlock::Text {
            text: txt.to_string(),
        });
    }
    if let Some(tcs) = msg.get("tool_calls").and_then(|t| t.as_array()) {
        for tc in tcs {
            let id = tc
                .get("id")
                .and_then(|x| x.as_str())
                .unwrap_or_default()
                .to_string();
            let func = tc.get("function");
            let name = func
                .and_then(|f| f.get("name"))
                .and_then(|x| x.as_str())
                .unwrap_or_default()
                .to_string();
            let args_raw = func
                .and_then(|f| f.get("arguments"))
                .and_then(|x| x.as_str())
                .unwrap_or("{}");
            let input = if args_raw.trim().is_empty() {
                json!({})
            } else {
                serde_json::from_str(args_raw).map_err(|e| {
                    LlmError::transport(format!("malformed tool_call JSON for '{name}': {e}"))
                })?
            };
            blocks.push(ContentBlock::ToolUse { id, name, input });
        }
    }
    let usage_obj = v.get("usage");
    let usage = Usage {
        input_tokens: usage_obj
            .and_then(|u| u.get("prompt_tokens"))
            .and_then(|x| x.as_i64())
            .unwrap_or(0),
        output_tokens: usage_obj
            .and_then(|u| u.get("completion_tokens"))
            .and_then(|x| x.as_i64())
            .unwrap_or(0),
        cache_read_tokens: extract_openai_cached_tokens(usage_obj),
    };
    let stop_reason = choice
        .get("finish_reason")
        .and_then(|s| s.as_str())
        .unwrap_or("stop")
        .to_string();

    Ok(LlmResponse {
        message: Message {
            role: Role::Assistant,
            blocks,
        },
        usage,
        stop_reason,
    })
}

const MAX_SSE_TOOL_CALLS: usize = 256;
const MAX_SSE_BUFFER_BYTES: usize = 4 * 1024 * 1024;

#[derive(Default)]
struct OpenAiSseAccumulator {
    buf: Vec<u8>,
    text_acc: String,
    reasoning_acc: String,
    tool_acc: Vec<(String, String, String)>,
    usage: Usage,
    stop_reason: Option<String>,
    stream_error: Option<String>,
    saw_done: bool,
}

impl OpenAiSseAccumulator {
    fn push_bytes(&mut self, bytes: &[u8]) {
        if self.stream_error.is_some() {
            return;
        }
        if self.buf.len().saturating_add(bytes.len()) > MAX_SSE_BUFFER_BYTES {
            self.stream_error = Some("SSE line buffer exceeded 4 MiB limit".into());
            self.buf.clear();
            return;
        }
        self.buf.extend_from_slice(bytes);
        while let Some(pos) = self.buf.iter().position(|&b| b == b'\n') {
            let line_bytes: Vec<u8> = self.buf.drain(..=pos).collect();
            let line = String::from_utf8_lossy(&line_bytes);
            self.process_line(line.trim());
            if self.stream_error.is_some() {
                break;
            }
        }
    }

    fn process_line(&mut self, line: &str) {
        let Some(data) = line.strip_prefix("data:") else {
            return;
        };
        let data = data.trim();
        if data == "[DONE]" {
            self.saw_done = true;
            return;
        }
        if data.is_empty() {
            return;
        }
        let Ok(v) = serde_json::from_str::<Value>(data) else {
            return;
        };
        if let Some(err) = v.get("error")
            && !err.is_null()
        {
            let msg = err
                .get("message")
                .and_then(|m| m.as_str())
                .map(str::to_string)
                .unwrap_or_else(|| err.to_string());
            self.stream_error = Some(format!("upstream SSE error: {msg}"));
            return;
        }
        if let Some(u) = v.get("usage") {
            self.usage.input_tokens = u
                .get("prompt_tokens")
                .and_then(|x| x.as_i64())
                .unwrap_or(self.usage.input_tokens);
            self.usage.output_tokens = u
                .get("completion_tokens")
                .and_then(|x| x.as_i64())
                .unwrap_or(self.usage.output_tokens);
            let cached = extract_openai_cached_tokens(Some(u));
            if cached > 0 {
                self.usage.cache_read_tokens = cached;
            }
        }
        if let Some(ch) = v.get("choices").and_then(|c| c.get(0)) {
            if let Some(fr) = ch.get("finish_reason").and_then(|x| x.as_str()) {
                self.stop_reason = Some(fr.to_string());
            }
            if let Some(delta) = ch.get("delta") {
                if let Some(c) = delta.get("content").and_then(|x| x.as_str())
                    && self.text_acc.len().saturating_add(c.len()) <= MAX_SSE_BUFFER_BYTES
                {
                    self.text_acc.push_str(c);
                }
                if let Some(rc) = delta
                    .get("reasoning_content")
                    .or_else(|| delta.get("reasoning"))
                    .and_then(|x| x.as_str())
                    && self.reasoning_acc.len().saturating_add(rc.len()) <= MAX_SSE_BUFFER_BYTES
                {
                    self.reasoning_acc.push_str(rc);
                }
                if let Some(tcs) = delta.get("tool_calls").and_then(|x| x.as_array()) {
                    for tc in tcs {
                        let raw_idx = tc.get("index").and_then(|x| x.as_u64()).unwrap_or(0);
                        if raw_idx >= MAX_SSE_TOOL_CALLS as u64 {
                            self.stream_error = Some(format!(
                                "SSE tool_calls index {raw_idx} exceeds safety cap ({MAX_SSE_TOOL_CALLS})"
                            ));
                            return;
                        }
                        let idx = raw_idx as usize;
                        while self.tool_acc.len() <= idx {
                            self.tool_acc
                                .push((String::new(), String::new(), String::new()));
                        }
                        if let Some(id) = tc.get("id").and_then(|x| x.as_str()) {
                            self.tool_acc[idx].0.push_str(id);
                        }
                        if let Some(f) = tc.get("function") {
                            if let Some(n) = f.get("name").and_then(|x| x.as_str()) {
                                self.tool_acc[idx].1.push_str(n);
                            }
                            if let Some(a) = f.get("arguments").and_then(|x| x.as_str())
                                && self.tool_acc[idx].2.len().saturating_add(a.len())
                                    <= MAX_SSE_BUFFER_BYTES
                            {
                                self.tool_acc[idx].2.push_str(a);
                            }
                        }
                    }
                }
            }
        }
    }

    fn finish(mut self) -> Result<LlmResponse, LlmError> {
        if let Some(err) = self.stream_error {
            return Err(LlmError::transport(err));
        }
        if !self.buf.is_empty() {
            let tail = String::from_utf8_lossy(&self.buf).trim().to_string();
            self.buf.clear();
            if !tail.is_empty() {
                self.process_line(&tail);
                if let Some(err) = self.stream_error {
                    return Err(LlmError::transport(err));
                }
            }
        }
        if !self.saw_done && self.stop_reason.is_none() && !self.tool_acc.is_empty() {
            return Err(LlmError::transport(
                "SSE stream terminated prematurely before finish_reason/[DONE]",
            ));
        }
        let stop_reason = self.stop_reason.unwrap_or_else(|| "stop".to_string());
        let mut blocks = Vec::new();
        if !self.text_acc.is_empty() {
            blocks.push(ContentBlock::Text {
                text: self.text_acc,
            });
        }
        for (id, name, args) in self.tool_acc {
            if !name.is_empty() {
                let input = if args.trim().is_empty() {
                    json!({})
                } else {
                    serde_json::from_str(&args).map_err(|e| {
                        LlmError::transport(format!(
                            "malformed streamed tool_call JSON for '{name}': {e}"
                        ))
                    })?
                };
                blocks.push(ContentBlock::ToolUse { id, name, input });
            }
        }
        if blocks.is_empty() {
            if !self.reasoning_acc.is_empty() {
                return Err(LlmError::transport(format!(
                    "streaming response exhausted in reasoning tokens without content or tool_calls (finish_reason={stop_reason}, reasoning_chars={})",
                    self.reasoning_acc.chars().count()
                )));
            }
            return Err(LlmError::transport("empty streaming response"));
        }
        Ok(LlmResponse {
            message: Message {
                role: Role::Assistant,
                blocks,
            },
            usage: self.usage,
            stop_reason,
        })
    }
}

async fn parse_openai_sse(resp: reqwest::Response) -> Result<LlmResponse, LlmError> {
    let mut stream = resp.bytes_stream();
    let mut acc = OpenAiSseAccumulator::default();
    while let Some(chunk) = stream.next().await {
        let bytes = chunk.map_err(|e| LlmError::transport(e.to_string()))?;
        acc.push_bytes(&bytes);
    }
    acc.finish()
}

pub fn parse_anthropic_json(v: &Value) -> Result<LlmResponse, LlmError> {
    let mut blocks = Vec::new();
    if let Some(arr) = v.get("content").and_then(|c| c.as_array()) {
        for item in arr {
            match item.get("type").and_then(|t| t.as_str()) {
                Some("text") => {
                    if let Some(t) = item.get("text").and_then(|x| x.as_str())
                        && !t.is_empty()
                    {
                        blocks.push(ContentBlock::Text {
                            text: t.to_string(),
                        });
                    }
                }
                Some("tool_use") => {
                    let id = item
                        .get("id")
                        .and_then(|x| x.as_str())
                        .unwrap_or_default()
                        .to_string();
                    let name = item
                        .get("name")
                        .and_then(|x| x.as_str())
                        .unwrap_or_default()
                        .to_string();
                    let input = item.get("input").cloned().unwrap_or(json!({}));
                    blocks.push(ContentBlock::ToolUse { id, name, input });
                }
                _ => {}
            }
        }
    }
    let u = v.get("usage");
    let raw_in = u
        .and_then(|x| x.get("input_tokens"))
        .and_then(|x| x.as_i64())
        .unwrap_or(0);
    let cache_read = u
        .and_then(|x| x.get("cache_read_input_tokens"))
        .and_then(|x| x.as_i64())
        .unwrap_or(0);
    let cache_create = u
        .and_then(|x| x.get("cache_creation_input_tokens"))
        .and_then(|x| x.as_i64())
        .unwrap_or(0);
    let usage = Usage {
        input_tokens: raw_in + cache_read + cache_create,
        output_tokens: u
            .and_then(|x| x.get("output_tokens"))
            .and_then(|x| x.as_i64())
            .unwrap_or(0),
        cache_read_tokens: cache_read,
    };
    let stop_reason = v
        .get("stop_reason")
        .and_then(|s| s.as_str())
        .unwrap_or("end_turn")
        .to_string();

    Ok(LlmResponse {
        message: Message {
            role: Role::Assistant,
            blocks,
        },
        usage,
        stop_reason,
    })
}

pub fn parse_openai_responses_json(v: &Value) -> Result<LlmResponse, LlmError> {
    let mut blocks = Vec::new();
    if let Some(items) = v.get("output").and_then(|o| o.as_array()) {
        for item in items {
            match item.get("type").and_then(|t| t.as_str()) {
                Some("message") => {
                    if let Some(contents) = item.get("content").and_then(|c| c.as_array()) {
                        for c in contents {
                            if let Some(t) = c.get("text").and_then(|x| x.as_str())
                                && !t.is_empty()
                            {
                                blocks.push(ContentBlock::Text {
                                    text: t.to_string(),
                                });
                            }
                        }
                    }
                }
                Some("function_call") => {
                    let id = item
                        .get("call_id")
                        .or_else(|| item.get("id"))
                        .and_then(|x| x.as_str())
                        .unwrap_or_default()
                        .to_string();
                    let name = item
                        .get("name")
                        .and_then(|x| x.as_str())
                        .unwrap_or_default()
                        .to_string();
                    let args_raw = item
                        .get("arguments")
                        .and_then(|x| x.as_str())
                        .unwrap_or("{}");
                    let input = serde_json::from_str(args_raw).unwrap_or(json!({}));
                    blocks.push(ContentBlock::ToolUse { id, name, input });
                }
                _ => {}
            }
        }
    }

    let u = v.get("usage");
    let usage = Usage {
        input_tokens: u
            .and_then(|x| x.get("input_tokens"))
            .and_then(|x| x.as_i64())
            .unwrap_or(0),
        output_tokens: u
            .and_then(|x| x.get("output_tokens"))
            .and_then(|x| x.as_i64())
            .unwrap_or(0),
        cache_read_tokens: u
            .and_then(|x| {
                x.get("input_tokens_details")
                    .or_else(|| x.get("prompt_tokens_details"))
            })
            .and_then(|d| d.get("cached_tokens"))
            .and_then(|x| x.as_i64())
            .unwrap_or(0),
    };
    let stop_reason = v
        .get("status")
        .and_then(|s| s.as_str())
        .unwrap_or("completed")
        .to_string();

    Ok(LlmResponse {
        message: Message {
            role: Role::Assistant,
            blocks,
        },
        usage,
        stop_reason,
    })
}

pub type DynProvider = Arc<dyn LlmProvider>;

pub async fn test_profile_connection(cfg: &ProfileConfig) -> Result<(u64, String, Usage), String> {
    let mut probe_cfg = cfg.clone();
    probe_cfg.streaming = false;
    if probe_cfg.max_tokens <= 0 {
        probe_cfg.max_tokens = 32;
    }
    let prov = HttpLlmProvider::new(probe_cfg, None).map_err(|e| e.to_string())?;
    let req = LlmRequest {
        system: "Connectivity check".into(),
        messages: vec![Message::user("Reply with OK")],
        tools: Vec::new(),
        max_tokens: Some(32),
        session_id: None,
    };
    let t0 = Instant::now();
    let resp = prov.complete(&req).await.map_err(|e| e.to_string())?;
    let ms = t0.elapsed().as_millis() as u64;
    Ok((ms, resp.message.text(), resp.usage))
}

pub async fn fetch_remote_models(cfg: &ProfileConfig) -> Result<Vec<String>, String> {
    let timeout = Duration::from_secs(if cfg.timeout_secs <= 0 {
        20
    } else {
        cfg.timeout_secs.clamp(10, 120) as u64
    });
    let client = if cfg.proxy.trim().is_empty() {
        Client::builder()
            .redirect(reqwest::redirect::Policy::none())
            .timeout(timeout)
            .build()
            .map_err(|e| format!("http client: {e}"))?
    } else {
        let proxy = reqwest::Proxy::all(cfg.proxy.trim())
            .map_err(|e| format!("invalid proxy: {e}"))?;
        Client::builder()
            .redirect(reqwest::redirect::Policy::none())
            .proxy(proxy)
            .timeout(timeout)
            .build()
            .map_err(|e| format!("http client: {e}"))?
    };

    let fmt = cfg.format.trim().to_ascii_lowercase();
    let base_raw = cfg
        .base_url
        .trim()
        .trim_end_matches('/')
        .trim_end_matches("/chat/completions")
        .trim_end_matches("/responses")
        .trim_end_matches("/messages")
        .trim_end_matches('/');
    let url = if fmt == "anthropic" {
        let b = if base_raw.is_empty() {
            "https://api.anthropic.com"
        } else {
            base_raw
        };
        if b.ends_with("/v1") {
            format!("{b}/models")
        } else {
            format!("{b}/v1/models")
        }
    } else {
        let b = if base_raw.is_empty() {
            "https://api.openai.com/v1"
        } else {
            base_raw
        };
        format!("{b}/models")
    };

    let mut req = client.get(&url);
    if fmt == "anthropic" {
        if !cfg.api_key.trim().is_empty() {
            req = req
                .header("x-api-key", cfg.api_key.trim())
                .header("anthropic-version", "2023-06-01");
        }
    } else if !cfg.api_key.trim().is_empty() {
        req = req.bearer_auth(cfg.api_key.trim());
    }
    for (k, v) in &cfg.extra_headers {
        req = req.header(k.as_str(), v.as_str());
    }

    let resp = req
        .send()
        .await
        .map_err(|e| format!("request failed: {}", e.without_url()))?;
    let status = resp.status();
    let body: Value = resp
        .json()
        .await
        .map_err(|e| format!("parse models JSON ({status}): {e}"))?;
    if !status.is_success() {
        let preview: String = body.to_string().chars().take(400).collect();
        return Err(format!("models HTTP {status}: {preview}"));
    }

    let mut ids: Vec<String> = body
        .get("data")
        .and_then(|v| v.as_array())
        .into_iter()
        .flatten()
        .filter_map(|item| item.get("id").and_then(|v| v.as_str()).map(str::to_string))
        .collect();
    ids.sort();
    ids.dedup();
    Ok(ids)
}

#[cfg(test)]
mod tests {
    use super::*;

    #[test]
    fn parses_openai_anthropic_and_responses_payloads() {
        let oa = json!({
            "choices": [{
                "finish_reason": "tool_calls",
                "message": {
                    "content": "checking",
                    "tool_calls": [{
                        "id": "call_1",
                        "function": { "name": "Bash", "arguments": "{\"command\":\"id\"}" }
                    }]
                }
            }],
            "usage": { "prompt_tokens": 11, "completion_tokens": 7 }
        });
        let r_oa = parse_openai_json(&oa).unwrap();
        assert_eq!(r_oa.usage.input_tokens, 11);
        assert_eq!(r_oa.message.tool_uses().len(), 1);

        let ant = json!({
            "content": [
                { "type": "text", "text": "ok" },
                { "type": "tool_use", "id": "tu_1", "name": "record_fact", "input": { "summary": "s" } }
            ],
            "stop_reason": "tool_use",
            "usage": { "input_tokens": 15, "output_tokens": 9 }
        });
        let r_ant = parse_anthropic_json(&ant).unwrap();
        assert_eq!(r_ant.usage.output_tokens, 9);
        assert_eq!(r_ant.message.tool_uses()[0].1, "record_fact");

        let resp = json!({
            "status": "completed",
            "output": [
                { "type": "message", "content": [{ "type": "output_text", "text": "done" }] },
                { "type": "function_call", "call_id": "fc_1", "name": "web_fetch", "arguments": "{\"url\":\"http://t\"}" }
            ],
            "usage": { "input_tokens": 20, "output_tokens": 12 }
        });
        let r_resp = parse_openai_responses_json(&resp).unwrap();
        assert_eq!(r_resp.message.text(), "done");
        assert_eq!(r_resp.message.tool_uses()[0].1, "web_fetch");
        assert_eq!(r_resp.usage.input_tokens, 20);
    }

    #[test]
    fn resolves_provider_endpoint_urls_cleanly() {
        assert_eq!(
            resolve_anthropic_messages_url(""),
            "https://api.anthropic.com/v1/messages"
        );
        assert_eq!(
            resolve_anthropic_messages_url("https://www.lmnio.com"),
            "https://www.lmnio.com/v1/messages"
        );
        assert_eq!(
            resolve_anthropic_messages_url("https://www.lmnio.com/"),
            "https://www.lmnio.com/v1/messages"
        );
        assert_eq!(
            resolve_anthropic_messages_url("https://api.anthropic.com/v1"),
            "https://api.anthropic.com/v1/messages"
        );
        assert_eq!(
            resolve_anthropic_messages_url("https://www.lmnio.com/v1/messages"),
            "https://www.lmnio.com/v1/messages"
        );
        assert_eq!(
            resolve_openai_chat_url(""),
            "https://api.openai.com/v1/chat/completions"
        );
        assert_eq!(
            resolve_openai_chat_url("https://proxy.example/v1/chat/completions/"),
            "https://proxy.example/v1/chat/completions"
        );
        assert_eq!(
            resolve_openai_responses_url(""),
            "https://api.openai.com/v1/responses"
        );
        assert_eq!(
            resolve_openai_responses_url("https://proxy.example/v1/responses"),
            "https://proxy.example/v1/responses"
        );
    }

    #[test]
    fn anthropic_cache_breakpoints_and_deterministic_tool_order() {
        let cfg = ProfileConfig {
            id: 1,
            name: "test".into(),
            format: "anthropic".into(),
            base_url: "https://api.anthropic.com".into(),
            proxy: String::new(),
            model: "claude-sonnet".into(),
            api_key: "sk".into(),
            rate_per_second: 0.0,
            rate_per_minute: 0.0,
            context_window_k: 200,
            max_tokens: 1024,
            max_tokens_field: String::new(),
            session_header_key: String::new(),
            streaming: false,
            timeout_secs: 180,
            temperature: Some(0.3),
            reasoning_effort: String::new(),
            prompt_cache_mode: "auto".into(),
            extra_headers: Vec::new(),
            extra_body: serde_json::Map::new(),
            input_modalities: vec!["text".to_string()],
            reasoning_efforts: Vec::new(),
        };
        let prov = HttpLlmProvider::new(cfg.clone(), None).unwrap();
        let req = LlmRequest {
            system: "Static sys prompt".into(),
            messages: vec![
                Message::user("first"),
                Message::assistant_text("reply"),
                Message::user("second"),
            ],
            tools: vec![
                ToolDef {
                    name: "z_tool".into(),
                    description: "z".into(),
                    parameters: json!({"type":"object"}),
                },
                ToolDef {
                    name: "a_tool".into(),
                    description: "a".into(),
                    parameters: json!({"type":"object"}),
                },
                ToolDef {
                    name: "a_tool".into(),
                    description: "a dup".into(),
                    parameters: json!({"type":"object"}),
                },
            ],
            max_tokens: None,
            session_id: None,
        };
        let body = prov.build_anthropic_body(&req, true);
        assert_eq!(body["system"][0]["cache_control"]["type"], "ephemeral");
        assert_eq!(body["tools"].as_array().unwrap().len(), 2);
        assert_eq!(body["tools"][0]["name"], "a_tool");
        assert_eq!(body["tools"][1]["name"], "z_tool");
        assert_eq!(body["tools"][1]["cache_control"]["type"], "ephemeral");
        assert_eq!(
            body["messages"][0]["content"][0]["cache_control"]["type"],
            "ephemeral"
        );
        assert!(body["messages"][1]["content"][0].get("cache_control").is_none());
        assert_eq!(
            body["messages"][2]["content"][0]["cache_control"]["type"],
            "ephemeral"
        );

        let turn1_req = LlmRequest {
            system: "Static sys prompt".into(),
            messages: vec![Message::user("turn 1")],
            tools: Vec::new(),
            max_tokens: None,
            session_id: None,
        };
        let turn1_body = prov.build_anthropic_body(&turn1_req, true);
        assert_eq!(
            turn1_body["messages"][0]["content"][0]["cache_control"]["type"],
            "ephemeral"
        );

        let ant_cached = json!({
            "content": [{ "type": "text", "text": "ok" }],
            "stop_reason": "end_turn",
            "usage": {
                "input_tokens": 15,
                "cache_read_input_tokens": 80,
                "cache_creation_input_tokens": 5,
                "output_tokens": 10
            }
        });
        let ant_parsed = parse_anthropic_json(&ant_cached).unwrap();
        assert_eq!(ant_parsed.usage.input_tokens, 100);
        assert_eq!(ant_parsed.usage.cache_read_tokens, 80);

        let ds = json!({
            "choices": [{
                "finish_reason": "stop",
                "message": { "content": "hi" }
            }],
            "usage": {
                "prompt_tokens": 100,
                "completion_tokens": 10,
                "prompt_cache_hit_tokens": 80
            }
        });
        assert_eq!(parse_openai_json(&ds).unwrap().usage.cache_read_tokens, 80);

        let oa = json!({
            "choices": [{
                "finish_reason": "stop",
                "message": { "content": "hi" }
            }],
            "usage": {
                "prompt_tokens": 100,
                "completion_tokens": 10,
                "prompt_tokens_details": { "cached_tokens": 64 }
            }
        });
        assert_eq!(parse_openai_json(&oa).unwrap().usage.cache_read_tokens, 64);

        let resp = json!({
            "status": "completed",
            "output": [{ "type": "message", "content": [{ "type": "output_text", "text": "ok" }] }],
            "usage": {
                "input_tokens": 50,
                "output_tokens": 5,
                "input_tokens_details": { "cached_tokens": 40 }
            }
        });
        assert_eq!(
            parse_openai_responses_json(&resp)
                .unwrap()
                .usage
                .cache_read_tokens,
            40
        );

        // Temperature & extra_body merge while protecting reserved keys
        let b_temp = prov.build_anthropic_body(&req, true);
        assert_eq!(b_temp["temperature"], 0.3);
        assert_eq!(b_temp["max_tokens"], 1024);

        // Thinking mode omits temperature and forces max_tokens > budget_tokens; prompt_cache_mode="off" skips cache_control
        let mut eb = serde_json::Map::new();
        eb.insert("top_p".into(), json!(0.85));
        eb.insert("model".into(), json!("hijack"));
        let prov_think = HttpLlmProvider::new(
            ProfileConfig {
                reasoning_effort: "medium".into(),
                prompt_cache_mode: "off".into(),
                extra_body: eb.clone(),
                ..cfg.clone()
            },
            None,
        )
        .unwrap();
        assert!(!prov_think.effective_prompt_cache());
        let b_think = prov_think.build_anthropic_body(&req, false);
        assert!(b_think.get("temperature").is_none());
        assert_eq!(b_think["thinking"]["budget_tokens"], 8192);
        assert_eq!(b_think["max_tokens"], 9216);
        assert_eq!(b_think["top_p"], 0.85);
        assert_eq!(b_think["model"], "claude-sonnet");

        let prov_oa = HttpLlmProvider::new(
            ProfileConfig {
                format: "openai".into(),
                max_tokens: 2048,
                max_tokens_field: "max_completion_tokens".into(),
                reasoning_effort: "high".into(),
                extra_body: eb,
                ..cfg
            },
            None,
        )
        .unwrap();
        let oa_body =
            prov_oa.build_openai_body(&req, &[json!({"role":"user","content":"hi"})], false, false);
        assert_eq!(oa_body["max_completion_tokens"], 2048);
        assert_eq!(oa_body["reasoning_effort"], "high");
        assert_eq!(oa_body["temperature"], 0.3);
        assert_eq!(oa_body["top_p"], 0.85);
        assert_eq!(oa_body["model"], "claude-sonnet");
        assert!(oa_body.get("prompt_cache_key").is_none());

        let mut oa_req_sid = req.clone();
        oa_req_sid.session_id = Some("task-10-intent-758".into());
        let oa_cached_body =
            prov_oa.build_openai_body(&oa_req_sid, &[json!({"role":"user","content":"hi"})], false, true);
        assert_eq!(oa_cached_body["prompt_cache_key"], "sg:task-10-intent-758");

        // Multimodal image blocks + reasoning_efforts custom wire mapping
        let mm_req = LlmRequest {
            system: "sys".into(),
            messages: vec![Message {
                role: Role::User,
                blocks: vec![
                    ContentBlock::Text {
                        text: "check screenshot".into(),
                    },
                    ContentBlock::Image {
                        media_type: "image/png".into(),
                        data_base64: "AAAA".into(),
                    },
                ],
            }],
            tools: Vec::new(),
            max_tokens: None,
            session_id: None,
        };
        let efforts = parse_reasoning_efforts(r#"{"off":null,"low":"low","max":"ultra","xhigh":"xhigh"}"#).unwrap();
        let prov_vision = HttpLlmProvider::new(
            ProfileConfig {
                format: "openai".into(),
                input_modalities: parse_input_modalities(r#"["text","image"]"#).unwrap(),
                reasoning_effort: "max".into(),
                reasoning_efforts: efforts.clone(),
                ..prov_oa.cfg.clone()
            },
            None,
        )
        .unwrap();
        assert!(prov_vision.supports_image());
        let oa_mm_msgs = prov_vision.build_openai_messages(&mm_req);
        assert_eq!(oa_mm_msgs[0]["content"], "sys");
        assert_eq!(oa_mm_msgs[1]["content"][1]["type"], "image_url");
        assert_eq!(oa_mm_msgs[1]["content"][1]["image_url"]["url"], "data:image/png;base64,AAAA");
        let oa_mm_body = prov_vision.build_openai_body(&mm_req, &oa_mm_msgs, false, false);
        assert_eq!(oa_mm_body["reasoning_effort"], "ultra");

        let prov_text_only = HttpLlmProvider::new(
            ProfileConfig {
                format: "anthropic".into(),
                input_modalities: vec!["text".into()],
                reasoning_effort: "xhigh".into(),
                reasoning_efforts: efforts,
                ..prov_oa.cfg.clone()
            },
            None,
        )
        .unwrap();
        assert!(!prov_text_only.supports_image());
        let ant_txt_body = prov_text_only.build_anthropic_body(&mm_req, false);
        assert_eq!(
            ant_txt_body["messages"][0]["content"][1]["text"],
            "[image omitted: model does not support image input]"
        );
        assert_eq!(ant_txt_body["thinking"]["budget_tokens"], 32768);
        assert_eq!(ant_txt_body["max_tokens"], 33792);
    }

    #[test]
    fn reasoning_mode_avoids_small_max_tokens_exhaustion() {
        let base_cfg = ProfileConfig {
            id: 1,
            name: "qwen".into(),
            format: "openai".into(),
            base_url: "https://example.invalid/v1".into(),
            proxy: String::new(),
            model: "qwen4".into(),
            api_key: "sk-test".into(),
            rate_per_second: 0.0,
            rate_per_minute: 0.0,
            context_window_k: 128,
            max_tokens: 0,
            max_tokens_field: String::new(),
            session_header_key: String::new(),
            streaming: true,
            timeout_secs: 60,
            temperature: None,
            reasoning_effort: "high".into(),
            prompt_cache_mode: "auto".into(),
            extra_headers: Vec::new(),
            extra_body: serde_json::Map::new(),
            input_modalities: vec!["text".into()],
            reasoning_efforts: Vec::new(),
        };
        let msgs = vec![json!({"role":"user","content":"hi"})];

        let prov_reason = HttpLlmProvider::new(base_cfg.clone(), None).unwrap();
        let req_normal = LlmRequest {
            system: "sys".into(),
            messages: vec![Message::user("hi")],
            tools: Vec::new(),
            max_tokens: Some(1800),
            session_id: None,
        };
        let b1 = prov_reason.build_openai_body(&req_normal, &msgs, false, false);
        assert!(b1.get("max_tokens").is_none());

        let req_probe = LlmRequest {
            max_tokens: Some(32),
            ..req_normal.clone()
        };
        let b_probe = prov_reason.build_openai_body(&req_probe, &msgs, false, false);
        assert_eq!(b_probe["max_tokens"], 32);

        let prov_no_reason = HttpLlmProvider::new(
            ProfileConfig {
                reasoning_effort: String::new(),
                ..base_cfg
            },
            None,
        )
        .unwrap();
        let b2 = prov_no_reason.build_openai_body(&req_normal, &msgs, false, false);
        assert_eq!(b2["max_tokens"], 1800);
    }

    #[test]
    fn negotiates_reasoning_effort_fallback_cleanly() {
        let qwen_err = r#"{"error":{"code":400,"message":"reasoning_effort \"medium\" is not supported by the chat template, supported levels: low, high, xhigh","type":"invalid_request_error"}}"#;
        assert_eq!(
            negotiate_reasoning_fallback("medium", qwen_err),
            Some(Some("high".to_string()))
        );
        assert_eq!(
            negotiate_reasoning_fallback(
                "high",
                r#"{"error":{"message":"Extra inputs are not permitted for reasoning_effort"}}"#
            ),
            Some(None)
        );
        assert_eq!(
            negotiate_reasoning_fallback(
                "medium",
                r#"{"error":{"message":"context length exceeded"}}"#
            ),
            None
        );
    }

    #[tokio::test]
    async fn openai_call_auto_adapts_rejected_reasoning_effort_and_caches_override() {
        use std::sync::atomic::{AtomicUsize, Ordering};
        use tokio::io::{AsyncReadExt, AsyncWriteExt};
        use tokio::net::TcpListener;

        let listener = TcpListener::bind("127.0.0.1:0").await.unwrap();
        let addr = listener.local_addr().unwrap();
        let req_count = std::sync::Arc::new(AtomicUsize::new(0));
        let seen_efforts = std::sync::Arc::new(std::sync::Mutex::new(Vec::<String>::new()));
        let req_count_srv = req_count.clone();
        let seen_srv = seen_efforts.clone();

        let srv_handle = tokio::spawn(async move {
            for _ in 0..3 {
                let (mut sock, _) = listener.accept().await.unwrap();
                let mut buf = Vec::new();
                let mut tmp = [0u8; 4096];
                loop {
                    let n = sock.read(&mut tmp).await.unwrap();
                    if n == 0 {
                        break;
                    }
                    buf.extend_from_slice(&tmp[..n]);
                    if let Some(hdr_end) = buf.windows(4).position(|w| w == b"\r\n\r\n") {
                        let hdr_s = String::from_utf8_lossy(&buf[..hdr_end]);
                        let clen = hdr_s
                            .lines()
                            .find_map(|l| {
                                let (k, v) = l.split_once(':')?;
                                k.trim()
                                    .eq_ignore_ascii_case("content-length")
                                    .then(|| v.trim().parse::<usize>().ok())
                                    .flatten()
                            })
                            .unwrap_or(0);
                        if buf.len() >= hdr_end + 4 + clen {
                            let body_slice = &buf[hdr_end + 4..hdr_end + 4 + clen];
                            let body_json: Value =
                                serde_json::from_slice(body_slice).unwrap_or_default();
                            let eff = body_json["reasoning_effort"]
                                .as_str()
                                .unwrap_or("<none>")
                                .to_string();
                            seen_srv.lock().unwrap().push(eff.clone());
                            req_count_srv.fetch_add(1, Ordering::SeqCst);

                            let (status_line, resp_body) = if eff == "medium" {
                                (
                                    "HTTP/1.1 400 Bad Request",
                                    r#"{"error":{"code":400,"message":"reasoning_effort \"medium\" is not supported by the chat template, supported levels: low, high, xhigh","type":"invalid_request_error"}}"#,
                                )
                            } else {
                                (
                                    "HTTP/1.1 200 OK",
                                    r#"{"choices":[{"finish_reason":"stop","message":{"content":"ok adapted"}}],"usage":{"prompt_tokens":10,"completion_tokens":3}}"#,
                                )
                            };
                            let wire_resp = format!(
                                "{status_line}\r\nContent-Type: application/json\r\nContent-Length: {}\r\nConnection: close\r\n\r\n{resp_body}",
                                resp_body.len()
                            );
                            sock.write_all(wire_resp.as_bytes()).await.unwrap();
                            sock.shutdown().await.unwrap();
                            break;
                        }
                    }
                }
            }
        });

        let cfg = ProfileConfig {
            id: 2,
            name: "qwen".into(),
            format: "openai".into(),
            base_url: format!("http://{addr}/v1"),
            proxy: String::new(),
            model: "qwen4".into(),
            api_key: "sk-test".into(),
            rate_per_second: 0.0,
            rate_per_minute: 0.0,
            context_window_k: 128,
            max_tokens: 1024,
            max_tokens_field: String::new(),
            session_header_key: String::new(),
            streaming: false,
            timeout_secs: 30,
            temperature: None,
            reasoning_effort: "medium".into(),
            prompt_cache_mode: "auto".into(),
            extra_headers: Vec::new(),
            extra_body: serde_json::Map::new(),
            input_modalities: vec!["text".into()],
            reasoning_efforts: vec![
                ("off".into(), None),
                ("low".into(), Some("low".into())),
                ("medium".into(), Some("medium".into())),
                ("high".into(), Some("high".into())),
            ],
        };
        let prov = HttpLlmProvider::new(cfg, None).unwrap();
        let req = LlmRequest {
            system: "sys".into(),
            messages: vec![Message::user("hi")],
            tools: Vec::new(),
            max_tokens: None,
            session_id: None,
        };

        let (r1, m1) = prov.complete_traced(&req).await.unwrap();
        assert_eq!(r1.message.text(), "ok adapted");
        assert_eq!(m1.profile_id, Some(2));
        assert_eq!(m1.profile_name, "qwen");
        assert_eq!(m1.model, "qwen4");

        let r2 = prov.complete(&req).await.unwrap();
        assert_eq!(r2.message.text(), "ok adapted");

        srv_handle.await.unwrap();
        assert_eq!(req_count.load(Ordering::SeqCst), 3);
        assert_eq!(
            *seen_efforts.lock().unwrap(),
            vec!["medium".to_string(), "high".to_string(), "high".to_string()]
        );
    }

    #[test]
    fn openai_sse_handles_split_utf8_trailing_line_and_reasoning_exhaustion() {
        // Split multi-byte CJK character "测" (e6 b5 8b) across byte chunks and omit trailing '\n'
        let line1 = "data: {\"choices\":[{\"delta\":{\"content\":\"开始测";
        let line2 = "试\"}}]}\n";
        let tail = "data: {\"choices\":[{\"finish_reason\":\"stop\",\"delta\":{\"content\":\"完成\"}}]}";
        let raw1 = line1.as_bytes();
        // Cut right inside "测" (last 2 bytes of raw1)
        let split_at = raw1.len() - 2;
        let mut acc = OpenAiSseAccumulator::default();
        acc.push_bytes(&raw1[..split_at]);
        acc.push_bytes(&raw1[split_at..]);
        acc.push_bytes(line2.as_bytes());
        acc.push_bytes(tail.as_bytes());
        let resp = acc.finish().unwrap();
        assert_eq!(resp.message.text(), "开始测试完成");
        assert_eq!(resp.stop_reason, "stop");

        let mut reasoning_only = OpenAiSseAccumulator::default();
        reasoning_only.push_bytes(
            br#"data: {"choices":[{"finish_reason":"length","delta":{"reasoning_content":"step 1 deep thought"}}]}"#,
        );
        let err = reasoning_only.finish().unwrap_err();
        let msg = err.to_string();
        assert!(msg.contains("reasoning tokens"), "got: {msg}");
        assert!(msg.contains("finish_reason=length"), "got: {msg}");
    }

    #[tokio::test]
    async fn openai_prompt_cache_key_sent_and_auto_falls_back_on_rejection() {
        use std::sync::atomic::{AtomicUsize, Ordering};
        use tokio::io::{AsyncReadExt, AsyncWriteExt};
        use tokio::net::TcpListener;

        let listener = TcpListener::bind("127.0.0.1:0").await.unwrap();
        let addr = listener.local_addr().unwrap();
        let req_count = std::sync::Arc::new(AtomicUsize::new(0));
        let seen_keys = std::sync::Arc::new(std::sync::Mutex::new(Vec::<Option<String>>::new()));
        let req_count_srv = req_count.clone();
        let seen_srv = seen_keys.clone();

        let srv_handle = tokio::spawn(async move {
            for _ in 0..3 {
                let (mut sock, _) = listener.accept().await.unwrap();
                let mut buf = Vec::new();
                let mut tmp = [0u8; 4096];
                loop {
                    let n = sock.read(&mut tmp).await.unwrap();
                    if n == 0 {
                        break;
                    }
                    buf.extend_from_slice(&tmp[..n]);
                    if let Some(hdr_end) = buf.windows(4).position(|w| w == b"\r\n\r\n") {
                        let hdr_s = String::from_utf8_lossy(&buf[..hdr_end]);
                        let clen = hdr_s
                            .lines()
                            .find_map(|l| {
                                let (k, v) = l.split_once(':')?;
                                k.trim()
                                    .eq_ignore_ascii_case("content-length")
                                    .then(|| v.trim().parse::<usize>().ok())
                                    .flatten()
                            })
                            .unwrap_or(0);
                        if buf.len() >= hdr_end + 4 + clen {
                            let body_slice = &buf[hdr_end + 4..hdr_end + 4 + clen];
                            let body_json: Value =
                                serde_json::from_slice(body_slice).unwrap_or_default();
                            let pck = body_json
                                .get("prompt_cache_key")
                                .and_then(|v| v.as_str())
                                .map(str::to_string);
                            seen_srv.lock().unwrap().push(pck.clone());
                            req_count_srv.fetch_add(1, Ordering::SeqCst);

                            let (status_line, resp_body) = if pck.is_some() {
                                (
                                    "HTTP/1.1 400 Bad Request",
                                    r#"{"error":{"code":400,"message":"Unknown field prompt_cache_key"}}"#,
                                )
                            } else {
                                (
                                    "HTTP/1.1 200 OK",
                                    r#"{"choices":[{"finish_reason":"stop","message":{"content":"ok no key"}}],"usage":{"prompt_tokens":10,"completion_tokens":3}}"#,
                                )
                            };
                            let wire_resp = format!(
                                "{status_line}\r\nContent-Type: application/json\r\nContent-Length: {}\r\nConnection: close\r\n\r\n{resp_body}",
                                resp_body.len()
                            );
                            sock.write_all(wire_resp.as_bytes()).await.unwrap();
                            sock.shutdown().await.unwrap();
                            break;
                        }
                    }
                }
            }
        });

        let cfg = ProfileConfig {
            id: 3,
            name: "oa-cache-fallback".into(),
            format: "openai".into(),
            base_url: format!("http://{addr}/v1"),
            proxy: String::new(),
            model: "qwen4".into(),
            api_key: "sk-test".into(),
            rate_per_second: 0.0,
            rate_per_minute: 0.0,
            context_window_k: 128,
            max_tokens: 1024,
            max_tokens_field: String::new(),
            session_header_key: String::new(),
            streaming: false,
            timeout_secs: 30,
            temperature: None,
            reasoning_effort: String::new(),
            prompt_cache_mode: "on".into(),
            extra_headers: Vec::new(),
            extra_body: serde_json::Map::new(),
            input_modalities: vec!["text".into()],
            reasoning_efforts: Vec::new(),
        };
        let prov = HttpLlmProvider::new(cfg, None).unwrap();
        let long_sid = format!("task-10-{}", "x".repeat(80));
        let req = LlmRequest {
            system: "sys".into(),
            messages: vec![Message::user("hi")],
            tools: Vec::new(),
            max_tokens: None,
            session_id: Some(long_sid),
        };

        let r1 = prov.complete(&req).await.unwrap();
        assert_eq!(r1.message.text(), "ok no key");
        let r2 = prov.complete(&req).await.unwrap();
        assert_eq!(r2.message.text(), "ok no key");

        srv_handle.await.unwrap();
        assert_eq!(req_count.load(Ordering::SeqCst), 3);
        let keys = seen_keys.lock().unwrap();
        assert_eq!(keys.len(), 3);
        let first_key = keys[0].as_ref().expect("first call must carry prompt_cache_key");
        assert!(first_key.starts_with("sg:task-10-"));
        assert!(first_key.len() <= 64);
        assert!(keys[1].is_none(), "retry must strip prompt_cache_key");
        assert!(keys[2].is_none(), "subsequent call must keep prompt_cache_key disabled");
    }
}
