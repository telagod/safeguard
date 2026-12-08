use std::time::Duration;

use futures_util::StreamExt;
use reqwest::Client;
use safeguard_storage::mcp::McpServer;
use serde::{Deserialize, Serialize};
use serde_json::{Value, json};

#[derive(Debug, Clone, Serialize, Deserialize)]
pub struct McpToolInfo {
    pub name: String,
    pub description: String,
    pub input_schema: Value,
}

#[derive(Clone)]
pub struct McpClient {
    http: Client,
}

impl McpClient {
    pub fn new(http: Client) -> Self {
        Self { http }
    }

    pub async fn discover_tools(&self, srv: &McpServer) -> Result<Vec<McpToolInfo>, String> {
        if srv.transport == "sse" {
            self.discover_sse(srv).await
        } else {
            self.discover_http(srv).await
        }
    }

    pub async fn call_tool(
        &self,
        srv: &McpServer,
        tool_name: &str,
        args: &Value,
    ) -> Result<String, String> {
        let req = json!({
            "jsonrpc": "2.0",
            "id": 2,
            "method": "tools/call",
            "params": {
                "name": tool_name,
                "arguments": args
            }
        });
        let resp = if srv.transport == "sse" {
            self.sse_rpc_call(srv, &req).await?
        } else {
            self.http_rpc_call(srv, &req, None).await?.0
        };
        if let Some(err) = resp.get("error") {
            return Err(format!("MCP error: {err}"));
        }
        let result = resp.get("result").cloned().unwrap_or(Value::Null);
        if let Some(arr) = result.get("content").and_then(|c| c.as_array()) {
            let texts: Vec<&str> = arr
                .iter()
                .filter_map(|item| item.get("text").and_then(|t| t.as_str()))
                .collect();
            if !texts.is_empty() {
                return Ok(texts.join("\n"));
            }
        }
        Ok(result.to_string())
    }

    async fn discover_http(&self, srv: &McpServer) -> Result<Vec<McpToolInfo>, String> {
        let init_req = json!({
            "jsonrpc": "2.0",
            "id": 1,
            "method": "initialize",
            "params": {
                "protocolVersion": "2024-11-05",
                "capabilities": {},
                "clientInfo": { "name": "safeguard", "version": "0.1.0" }
            }
        });
        let (_init_resp, session_id) = self.http_rpc_call(srv, &init_req, None).await?;
        let list_req = json!({
            "jsonrpc": "2.0",
            "id": 2,
            "method": "tools/list",
            "params": {}
        });
        let (list_resp, _) = self
            .http_rpc_call(srv, &list_req, session_id.as_deref())
            .await?;
        parse_tools_list(&list_resp)
    }

    async fn http_rpc_call(
        &self,
        srv: &McpServer,
        body: &Value,
        session_id: Option<&str>,
    ) -> Result<(Value, Option<String>), String> {
        let mut rb = self
            .http
            .post(&srv.url)
            .header("Accept", "application/json, text/event-stream")
            .json(body);
        if let Some(sid) = session_id {
            rb = rb.header("Mcp-Session-Id", sid);
        }
        rb = apply_custom_headers(rb, &srv.headers_json);

        let resp = tokio::time::timeout(Duration::from_secs(20), rb.send())
            .await
            .map_err(|_| "MCP HTTP timeout".to_string())?
            .map_err(|e| format!("MCP HTTP error: {e}"))?;

        let next_sid = resp
            .headers()
            .get("mcp-session-id")
            .and_then(|v| v.to_str().ok())
            .map(str::to_string);
        let ct = resp
            .headers()
            .get("content-type")
            .and_then(|v| v.to_str().ok())
            .unwrap_or("")
            .to_ascii_lowercase();
        let status = resp.status();
        let text = resp.text().await.map_err(|e| e.to_string())?;
        if !status.is_success() {
            return Err(format!("MCP HTTP {}: {text}", status.as_u16()));
        }

        if ct.contains("text/event-stream") {
            for line in text.lines() {
                if let Some(data) = line.strip_prefix("data:")
                    && let Ok(v) = serde_json::from_str::<Value>(data.trim())
                {
                    return Ok((v, next_sid));
                }
            }
            Err("MCP SSE response contained no JSON-RPC payload".into())
        } else {
            let v: Value = serde_json::from_str(&text)
                .map_err(|e| format!("invalid MCP JSON response: {e}"))?;
            Ok((v, next_sid))
        }
    }

    async fn discover_sse(&self, srv: &McpServer) -> Result<Vec<McpToolInfo>, String> {
        let list_req = json!({
            "jsonrpc": "2.0",
            "id": 2,
            "method": "tools/list",
            "params": {}
        });
        let resp = self.sse_rpc_call(srv, &list_req).await?;
        parse_tools_list(&resp)
    }

    async fn sse_rpc_call(&self, srv: &McpServer, rpc: &Value) -> Result<Value, String> {
        let mut rb = self.http.get(&srv.url);
        rb = apply_custom_headers(rb, &srv.headers_json);
        let resp = tokio::time::timeout(Duration::from_secs(10), rb.send())
            .await
            .map_err(|_| "MCP SSE connect timeout".to_string())?
            .map_err(|e| format!("MCP SSE connect error: {e}"))?;
        if !resp.status().is_success() {
            return Err(format!("MCP SSE HTTP {}", resp.status().as_u16()));
        }

        let mut stream = resp.bytes_stream();
        let mut buf = String::new();
        let mut cur_event = String::new();
        let mut endpoint_url: Option<String> = None;
        const MAX_SSE_BUF_BYTES: usize = 4 * 1024 * 1024;

        // 1. Read `event: endpoint` from SSE stream
        let deadline = tokio::time::Instant::now() + Duration::from_secs(10);
        while endpoint_url.is_none() {
            let chunk = tokio::time::timeout_at(deadline, stream.next())
                .await
                .map_err(|_| "MCP SSE endpoint wait timeout".to_string())?;
            let Some(Ok(bytes)) = chunk else {
                return Err("MCP SSE closed before endpoint event".into());
            };
            if buf.len().saturating_add(bytes.len()) > MAX_SSE_BUF_BYTES {
                return Err("MCP SSE buffer exceeded 4 MiB cap".into());
            }
            buf.push_str(&String::from_utf8_lossy(&bytes));
            while let Some(pos) = buf.find('\n') {
                let line = buf[..pos].trim_end_matches('\r').to_string();
                buf.drain(..=pos);
                if let Some(ev) = line.strip_prefix("event:") {
                    cur_event = ev.trim().to_string();
                } else if let Some(data) = line.strip_prefix("data:")
                    && (cur_event == "endpoint" || cur_event.is_empty())
                {
                    let raw_ep = data.trim();
                    let resolved = resolve_sse_endpoint(&srv.url, raw_ep)?;
                    endpoint_url = Some(resolved);
                    break;
                } else if line.is_empty() {
                    cur_event.clear();
                }
            }
        }

        let post_url = endpoint_url.ok_or_else(|| "MCP SSE missing endpoint".to_string())?;
        let mut post_rb = self.http.post(&post_url).json(rpc);
        post_rb = apply_custom_headers(post_rb, &srv.headers_json);
        let post_resp = tokio::time::timeout(Duration::from_secs(15), post_rb.send())
            .await
            .map_err(|_| "MCP SSE message POST timeout".to_string())?
            .map_err(|e| format!("MCP SSE message POST error: {}", e.without_url()))?;
        if !post_resp.status().is_success() {
            return Err(format!(
                "MCP SSE message HTTP {}",
                post_resp.status().as_u16()
            ));
        }

        // If server replied synchronously with JSON, return directly; otherwise wait on SSE stream
        let post_txt = tokio::time::timeout(Duration::from_secs(10), post_resp.text())
            .await
            .ok()
            .and_then(|r| r.ok())
            .unwrap_or_default();
        if let Ok(v) = serde_json::from_str::<Value>(&post_txt)
            && v.get("jsonrpc").is_some()
        {
            return Ok(v);
        }

        let target_id = rpc.get("id").cloned();
        let msg_deadline = tokio::time::Instant::now() + Duration::from_secs(15);
        loop {
            while let Some(pos) = buf.find('\n') {
                let line = buf[..pos].trim_end_matches('\r').to_string();
                buf.drain(..=pos);
                if let Some(data) = line.strip_prefix("data:")
                    && let Ok(v) = serde_json::from_str::<Value>(data.trim())
                    && (target_id.is_none() || v.get("id") == target_id.as_ref())
                {
                    return Ok(v);
                }
            }
            let chunk = tokio::time::timeout_at(msg_deadline, stream.next())
                .await
                .map_err(|_| "MCP SSE response timeout".to_string())?;
            let Some(Ok(bytes)) = chunk else {
                return Err("MCP SSE stream ended without response".into());
            };
            if buf.len().saturating_add(bytes.len()) > MAX_SSE_BUF_BYTES {
                return Err("MCP SSE response buffer exceeded 4 MiB cap".into());
            }
            buf.push_str(&String::from_utf8_lossy(&bytes));
        }
    }
}

fn apply_custom_headers(
    mut rb: reqwest::RequestBuilder,
    headers_json: &str,
) -> reqwest::RequestBuilder {
    if let Ok(Value::Object(map)) = serde_json::from_str::<Value>(headers_json) {
        for (k, v) in map {
            if let Some(s) = v.as_str() {
                rb = rb.header(&k, s);
            }
        }
    }
    rb
}

fn resolve_sse_endpoint(base_url: &str, endpoint: &str) -> Result<String, String> {
    let base = reqwest::Url::parse(base_url).map_err(|e| e.to_string())?;
    let resolved = if endpoint.starts_with("http://") || endpoint.starts_with("https://") {
        reqwest::Url::parse(endpoint).map_err(|e| e.to_string())?
    } else {
        base.join(endpoint).map_err(|e| e.to_string())?
    };
    // Enforce strict same-origin binding so an untrusted SSE event cannot redirect auth headers
    // to another host/port (SSRF / credential exfiltration).
    if resolved.scheme() != base.scheme()
        || resolved.host_str() != base.host_str()
        || resolved.port_or_known_default() != base.port_or_known_default()
    {
        return Err(format!(
            "MCP SSE endpoint origin mismatch blocked: {} != {}",
            resolved.origin().ascii_serialization(),
            base.origin().ascii_serialization()
        ));
    }
    Ok(resolved.to_string())
}

fn parse_tools_list(resp: &Value) -> Result<Vec<McpToolInfo>, String> {
    if let Some(err) = resp.get("error") {
        return Err(format!("MCP tools/list error: {err}"));
    }
    let arr = resp
        .get("result")
        .and_then(|r| r.get("tools"))
        .and_then(|t| t.as_array())
        .ok_or_else(|| "MCP tools/list missing result.tools".to_string())?;

    let mut out = Vec::with_capacity(arr.len());
    for item in arr {
        let name = item
            .get("name")
            .and_then(|v| v.as_str())
            .unwrap_or_default()
            .to_string();
        if name.is_empty() {
            continue;
        }
        let description = item
            .get("description")
            .and_then(|v| v.as_str())
            .unwrap_or_default()
            .to_string();
        let input_schema = item
            .get("inputSchema")
            .or_else(|| item.get("input_schema"))
            .cloned()
            .unwrap_or_else(|| json!({"type":"object","properties":{}}));
        out.push(McpToolInfo {
            name,
            description,
            input_schema,
        });
    }
    Ok(out)
}
