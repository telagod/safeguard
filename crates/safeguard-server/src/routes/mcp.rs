use axum::Json;
use axum::extract::{Path, Query, State};
use axum::http::StatusCode;
use axum::response::IntoResponse;
use safeguard_agent::mcp::McpClient;
use safeguard_storage::llm::mask_secret_headers_json;
use safeguard_storage::mcp::{McpServer, SaveMcpServer};
use serde::Deserialize;
use serde_json::json;

use crate::state::AppState;

#[derive(Deserialize)]
pub struct ToolsQuery {
    pub server_id: Option<i64>,
}

fn mask_mcp_server(mut srv: McpServer) -> McpServer {
    srv.headers_json = mask_secret_headers_json(&srv.headers_json);
    srv
}

pub async fn list_servers(State(state): State<AppState>) -> impl IntoResponse {
    match state.storage.list_mcp_servers() {
        Ok(items) => {
            let masked: Vec<McpServer> = items.into_iter().map(mask_mcp_server).collect();
            Json(json!({ "items": masked })).into_response()
        }
        Err(e) => (
            StatusCode::INTERNAL_SERVER_ERROR,
            Json(json!({ "error": e.to_string() })),
        )
            .into_response(),
    }
}

pub async fn save_server(
    State(state): State<AppState>,
    Json(req): Json<SaveMcpServer>,
) -> impl IntoResponse {
    let url = req.url.trim();
    if !(url.starts_with("http://") || url.starts_with("https://"))
        || reqwest::Url::parse(url).ok().and_then(|u| u.host_str().map(str::to_string)).is_none()
    {
        return (
            StatusCode::BAD_REQUEST,
            Json(json!({ "error": "MCP server url 必须为合法的 http:// 或 https:// 地址" })),
        )
            .into_response();
    }
    if !req.headers_json.trim().is_empty()
        && let Err(e) = serde_json::from_str::<serde_json::Map<String, serde_json::Value>>(
            &req.headers_json,
        )
    {
        return (
            StatusCode::BAD_REQUEST,
            Json(json!({ "error": format!("headers_json 格式错误: {e}") })),
        )
            .into_response();
    }
    match state.storage.save_mcp_server(&req) {
        Ok(srv) => (StatusCode::CREATED, Json(mask_mcp_server(srv))).into_response(),
        Err(e) => (
            StatusCode::BAD_REQUEST,
            Json(json!({ "error": e.to_string() })),
        )
            .into_response(),
    }
}

pub async fn delete_server(
    State(state): State<AppState>,
    Path(id): Path<i64>,
) -> impl IntoResponse {
    match state.storage.delete_mcp_server(id) {
        Ok(true) => Json(json!({ "deleted": true })).into_response(),
        Ok(false) => (
            StatusCode::NOT_FOUND,
            Json(json!({ "error": "mcp server not found" })),
        )
            .into_response(),
        Err(e) => (
            StatusCode::INTERNAL_SERVER_ERROR,
            Json(json!({ "error": e.to_string() })),
        )
            .into_response(),
    }
}

pub async fn discover(
    State(state): State<AppState>,
    Path(id): Path<i64>,
) -> impl IntoResponse {
    let srv = match state.storage.get_mcp_server(id) {
        Ok(Some(s)) => s,
        Ok(None) => {
            return (
                StatusCode::NOT_FOUND,
                Json(json!({ "error": "mcp server not found" })),
            )
                .into_response();
        }
        Err(e) => {
            return (
                StatusCode::INTERNAL_SERVER_ERROR,
                Json(json!({ "error": e.to_string() })),
            )
                .into_response();
        }
    };
    let client = McpClient::new(state.http_client.clone());
    match client.discover_tools(&srv).await {
        Ok(tools) => {
            let pairs: Vec<(String, String, String)> = tools
                .iter()
                .map(|t| {
                    (
                        t.name.clone(),
                        t.description.clone(),
                        t.input_schema.to_string(),
                    )
                })
                .collect();
            let _ = state.storage.replace_mcp_tools_cache(srv.id, &pairs);
            Json(json!({ "discovered": tools.len(), "tools": tools })).into_response()
        }
        Err(e) => {
            let safe_err = safeguard_notify::ssrf::redact_error(&e);
            (
                StatusCode::BAD_GATEWAY,
                Json(json!({ "error": safe_err })),
            )
                .into_response()
        }
    }
}

pub async fn list_tools(
    State(state): State<AppState>,
    Query(q): Query<ToolsQuery>,
) -> impl IntoResponse {
    match state.storage.list_mcp_tools(q.server_id) {
        Ok(items) => Json(json!({ "items": items })).into_response(),
        Err(e) => (
            StatusCode::INTERNAL_SERVER_ERROR,
            Json(json!({ "error": e.to_string() })),
        )
            .into_response(),
    }
}
