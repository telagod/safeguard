use axum::Json;
use axum::extract::{Path, Query, State};
use axum::http::StatusCode;
use axum::response::IntoResponse;
use safeguard_agent::mcp::McpClient;
use safeguard_storage::mcp::SaveMcpServer;
use serde::Deserialize;
use serde_json::json;

use crate::state::AppState;

#[derive(Deserialize)]
pub struct ToolsQuery {
    pub server_id: Option<i64>,
}

pub async fn list_servers(State(state): State<AppState>) -> impl IntoResponse {
    match state.storage.list_mcp_servers() {
        Ok(items) => Json(json!({ "items": items })).into_response(),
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
    match state.storage.save_mcp_server(&req) {
        Ok(srv) => (StatusCode::CREATED, Json(srv)).into_response(),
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
        Err(e) => (
            StatusCode::BAD_GATEWAY,
            Json(json!({ "error": e })),
        )
            .into_response(),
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
