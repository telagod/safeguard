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
    out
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

pub trait LlmProvider: Send + Sync {
    fn complete<'a>(&'a self, req: &'a LlmRequest) -> BoxFuture<'a, Result<LlmResponse, LlmError>>;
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
    pub max_tokens: i32,
    pub max_tokens_field: String,
    pub session_header_key: String,
    pub streaming: bool,
}

struct RateGate {
    min_interval: Option<Duration>,
    last_call: Option<Instant>,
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
}

impl HttpLlmProvider {
    pub fn new(cfg: ProfileConfig, shared_client: Option<Client>) -> Result<Self, LlmError> {
        let client = if cfg.proxy.trim().is_empty() {
            shared_client.unwrap_or_else(|| {
                Client::builder()
                    .timeout(Duration::from_secs(180))
                    .build()
                    .expect("reqwest client")
            })
        } else {
            let proxy = reqwest::Proxy::all(cfg.proxy.trim())
                .map_err(|e| LlmError::transport(format!("invalid proxy: {e}")))?;
            Client::builder()
                .proxy(proxy)
                .timeout(Duration::from_secs(180))
                .build()
                .map_err(|e| LlmError::transport(format!("client build: {e}")))?
        };
        let min_interval = if cfg.rate_per_second > 0.0 {
            Some(Duration::from_secs_f64(1.0 / cfg.rate_per_second))
        } else {
            None
        };
        Ok(Self {
            cfg,
            client,
            rate_gate: Mutex::new(RateGate {
                min_interval,
                last_call: None,
            }),
            anthropic_cache_ok: AtomicBool::new(true),
            openai_stream_usage_ok: AtomicBool::new(true),
        })
    }

    async fn wait_rate_limit(&self) {
        let sleep_for = {
            let mut gate = self.rate_gate.lock().await;
            let Some(interval) = gate.min_interval else {
                return;
            };
            let now = Instant::now();
            if let Some(prev) = gate.last_call {
                let target = prev + interval;
                if target > now {
                    gate.last_call = Some(target);
                    Some(target - now)
                } else {
                    gate.last_call = Some(now);
                    None
                }
            } else {
                gate.last_call = Some(now);
                None
            }
        };
        if let Some(d) = sleep_for {
            tokio::time::sleep(d).await;
        }
    }

    fn build_openai_body(
        &self,
        req: &LlmRequest,
        msgs: &[Value],
        include_stream_usage: bool,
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

        let cap = req
            .max_tokens
            .filter(|&v| v > 0)
            .or_else(|| (self.cfg.max_tokens > 0).then_some(self.cfg.max_tokens));
        if let Some(m) = cap {
            let field = if self.cfg.max_tokens_field.trim().is_empty() {
                "max_tokens"
            } else {
                self.cfg.max_tokens_field.trim()
            };
            body.insert(field.into(), json!(m));
        }

        Value::Object(body)
    }

    async fn call_openai(&self, req: &LlmRequest) -> Result<LlmResponse, LlmError> {
        let url = resolve_openai_chat_url(&self.cfg.base_url);

        let mut msgs = Vec::new();
        if !req.system.trim().is_empty() {
            msgs.push(json!({ "role": "system", "content": req.system }));
        }
        for m in &req.messages {
            match m.role {
                Role::System => msgs.push(json!({ "role": "system", "content": m.text() })),
                Role::User => {
                    let mut tool_results = Vec::new();
                    let mut text_parts = Vec::new();
                    for b in &m.blocks {
                        match b {
                            ContentBlock::Text { text } => text_parts.push(text.as_str()),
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
                    if !text_parts.is_empty() {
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
                Role::Tool => {}
            }
        }

        let include_usage =
            self.cfg.streaming && self.openai_stream_usage_ok.load(Ordering::Relaxed);
        let body = self.build_openai_body(req, &msgs, include_usage);
        let send_body = |payload: Value| {
            let mut rb = self
                .client
                .post(&url)
                .bearer_auth(&self.cfg.api_key)
                .json(&payload);
            if !self.cfg.session_header_key.trim().is_empty()
                && let Some(sid) = &req.session_id
            {
                rb = rb.header(self.cfg.session_header_key.trim(), sid);
            }
            rb
        };

        let mut resp = send_body(body)
            .send()
            .await
            .map_err(|e| LlmError::transport(e.to_string()))?;
        let mut status = resp.status().as_u16();
        if !resp.status().is_success() {
            let txt = resp.text().await.unwrap_or_default();
            if status == 400
                && include_usage
                && txt.to_ascii_lowercase().contains("stream_options")
            {
                self.openai_stream_usage_ok.store(false, Ordering::Relaxed);
                let retry_body = self.build_openai_body(req, &msgs, false);
                resp = send_body(retry_body)
                    .send()
                    .await
                    .map_err(|e| LlmError::transport(e.to_string()))?;
                status = resp.status().as_u16();
                if !resp.status().is_success() {
                    let retry_txt = resp.text().await.unwrap_or_default();
                    return Err(LlmError::http(status, retry_txt));
                }
            } else {
                return Err(LlmError::http(status, txt));
            }
        }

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

        if use_cache && msgs.len() >= 2 {
            let pen_idx = msgs.len() - 2;
            if let Some(arr) = msgs[pen_idx]
                .get_mut("content")
                .and_then(|v| v.as_array_mut())
                && let Some(last_blk) = arr.last_mut().and_then(|v| v.as_object_mut())
            {
                last_blk.insert("cache_control".into(), json!({"type":"ephemeral"}));
            }
        }

        let max_tok = req
            .max_tokens
            .filter(|&v| v > 0)
            .or_else(|| (self.cfg.max_tokens > 0).then_some(self.cfg.max_tokens))
            .unwrap_or(4096);

        let mut body = serde_json::Map::new();
        body.insert("model".into(), json!(self.cfg.model));
        body.insert("max_tokens".into(), json!(max_tok));
        body.insert("messages".into(), Value::Array(msgs));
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

        Value::Object(body)
    }

    async fn send_anthropic(
        &self,
        url: &str,
        req: &LlmRequest,
        use_cache: bool,
    ) -> Result<LlmResponse, LlmError> {
        let body = self.build_anthropic_body(req, use_cache);
        let mut rb = self
            .client
            .post(url)
            .header("x-api-key", &self.cfg.api_key)
            .header("anthropic-version", "2023-06-01")
            .json(&body);
        if !self.cfg.session_header_key.trim().is_empty()
            && let Some(sid) = &req.session_id
        {
            rb = rb.header(self.cfg.session_header_key.trim(), sid);
        }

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
            is_prompt_cache_enabled() && self.anthropic_cache_ok.load(Ordering::Relaxed);
        match self.send_anthropic(&url, req, use_cache).await {
            Ok(resp) => Ok(resp),
            Err(e) if use_cache && e.status == Some(400) => {
                let low = e.message.to_ascii_lowercase();
                if low.contains("cache_control")
                    || low.contains("system")
                    || low.contains("unexpected")
                    || low.contains("unsupported")
                {
                    self.anthropic_cache_ok.store(false, Ordering::Relaxed);
                    return self.send_anthropic(&url, req, false).await;
                }
                Err(e)
            }
            Err(e) => Err(e),
        }
    }

    async fn call_openai_responses(&self, req: &LlmRequest) -> Result<LlmResponse, LlmError> {
        let url = resolve_openai_responses_url(&self.cfg.base_url);

        let mut input_items = Vec::new();
        for m in &req.messages {
            match m.role {
                Role::System => {
                    input_items.push(json!({ "role": "developer", "content": m.text() }));
                }
                Role::User | Role::Tool => {
                    let mut text_parts = Vec::new();
                    for b in &m.blocks {
                        match b {
                            ContentBlock::Text { text } => text_parts.push(text.as_str()),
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
                    if !text_parts.is_empty() {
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
        let cap = req
            .max_tokens
            .filter(|&v| v > 0)
            .or_else(|| (self.cfg.max_tokens > 0).then_some(self.cfg.max_tokens));
        if let Some(m) = cap {
            body.insert("max_output_tokens".into(), json!(m));
        }

        let mut rb = self
            .client
            .post(&url)
            .bearer_auth(&self.cfg.api_key)
            .json(&Value::Object(body));
        if !self.cfg.session_header_key.trim().is_empty()
            && let Some(sid) = &req.session_id
        {
            rb = rb.header(self.cfg.session_header_key.trim(), sid);
        }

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
        parse_openai_responses_json(&v)
    }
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
            let input = serde_json::from_str(args_raw).unwrap_or(json!({}));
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

async fn parse_openai_sse(resp: reqwest::Response) -> Result<LlmResponse, LlmError> {
    let mut stream = resp.bytes_stream();
    let mut buf = String::new();
    let mut text_acc = String::new();
    let mut tool_acc: Vec<(String, String, String)> = Vec::new();
    let mut usage = Usage::default();
    let mut stop_reason = "stop".to_string();

    while let Some(chunk) = stream.next().await {
        let bytes = chunk.map_err(|e| LlmError::transport(e.to_string()))?;
        buf.push_str(&String::from_utf8_lossy(&bytes));
        while let Some(pos) = buf.find('\n') {
            let line = buf[..pos].trim().to_string();
            buf.drain(..=pos);
            let Some(data) = line.strip_prefix("data:") else {
                continue;
            };
            let data = data.trim();
            if data == "[DONE]" || data.is_empty() {
                continue;
            }
            let Ok(v) = serde_json::from_str::<Value>(data) else {
                continue;
            };
            if let Some(u) = v.get("usage") {
                usage.input_tokens = u
                    .get("prompt_tokens")
                    .and_then(|x| x.as_i64())
                    .unwrap_or(usage.input_tokens);
                usage.output_tokens = u
                    .get("completion_tokens")
                    .and_then(|x| x.as_i64())
                    .unwrap_or(usage.output_tokens);
                let cached = extract_openai_cached_tokens(Some(u));
                if cached > 0 {
                    usage.cache_read_tokens = cached;
                }
            }
            if let Some(ch) = v.get("choices").and_then(|c| c.get(0)) {
                if let Some(fr) = ch.get("finish_reason").and_then(|x| x.as_str()) {
                    stop_reason = fr.to_string();
                }
                if let Some(delta) = ch.get("delta") {
                    if let Some(c) = delta.get("content").and_then(|x| x.as_str()) {
                        text_acc.push_str(c);
                    }
                    if let Some(tcs) = delta.get("tool_calls").and_then(|x| x.as_array()) {
                        for tc in tcs {
                            let idx = tc.get("index").and_then(|x| x.as_u64()).unwrap_or(0) as usize;
                            while tool_acc.len() <= idx {
                                tool_acc.push((String::new(), String::new(), String::new()));
                            }
                            if let Some(id) = tc.get("id").and_then(|x| x.as_str()) {
                                tool_acc[idx].0.push_str(id);
                            }
                            if let Some(f) = tc.get("function") {
                                if let Some(n) = f.get("name").and_then(|x| x.as_str()) {
                                    tool_acc[idx].1.push_str(n);
                                }
                                if let Some(a) = f.get("arguments").and_then(|x| x.as_str()) {
                                    tool_acc[idx].2.push_str(a);
                                }
                            }
                        }
                    }
                }
            }
        }
    }

    let mut blocks = Vec::new();
    if !text_acc.is_empty() {
        blocks.push(ContentBlock::Text { text: text_acc });
    }
    for (id, name, args) in tool_acc {
        if !name.is_empty() {
            let input = serde_json::from_str(&args).unwrap_or(json!({}));
            blocks.push(ContentBlock::ToolUse { id, name, input });
        }
    }
    if blocks.is_empty() {
        return Err(LlmError::transport("empty streaming response"));
    }
    Ok(LlmResponse {
        message: Message {
            role: Role::Assistant,
            blocks,
        },
        usage,
        stop_reason,
    })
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
            .and_then(|x| x.get("cache_read_input_tokens"))
            .and_then(|x| x.as_i64())
            .unwrap_or(0),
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

pub async fn test_profile_connection(cfg: &ProfileConfig) -> Result<(u64, String), String> {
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
    Ok((ms, resp.message.text()))
}

pub async fn fetch_remote_models(cfg: &ProfileConfig) -> Result<Vec<String>, String> {
    let client = if cfg.proxy.trim().is_empty() {
        Client::builder()
            .timeout(Duration::from_secs(20))
            .build()
            .map_err(|e| format!("http client: {e}"))?
    } else {
        let proxy = reqwest::Proxy::all(cfg.proxy.trim())
            .map_err(|e| format!("invalid proxy: {e}"))?;
        Client::builder()
            .proxy(proxy)
            .timeout(Duration::from_secs(20))
            .build()
            .map_err(|e| format!("http client: {e}"))?
    };

    let fmt = cfg.format.trim().to_ascii_lowercase();
    let base_raw = cfg.base_url.trim().trim_end_matches('/');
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

    let resp = req
        .send()
        .await
        .map_err(|e| format!("request {url}: {e}"))?;
    let status = resp.status();
    let body: Value = resp
        .json()
        .await
        .map_err(|e| format!("parse models JSON ({status}): {e}"))?;
    if !status.is_success() {
        return Err(format!("models HTTP {status}: {body}"));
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
            max_tokens: 1024,
            max_tokens_field: String::new(),
            session_header_key: String::new(),
            streaming: false,
        };
        let prov = HttpLlmProvider::new(cfg, None).unwrap();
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
            ],
            max_tokens: None,
            session_id: None,
        };
        let body = prov.build_anthropic_body(&req, true);
        assert_eq!(body["system"][0]["cache_control"]["type"], "ephemeral");
        assert_eq!(body["tools"][0]["name"], "a_tool");
        assert_eq!(body["tools"][1]["name"], "z_tool");
        assert_eq!(body["tools"][1]["cache_control"]["type"], "ephemeral");
        assert_eq!(
            body["messages"][1]["content"][0]["cache_control"]["type"],
            "ephemeral"
        );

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
    }
}
