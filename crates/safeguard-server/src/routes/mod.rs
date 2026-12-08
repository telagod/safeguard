use axum::Json;
use axum::http::StatusCode;
use axum::response::{IntoResponse, Response};
use serde_json::json;

pub mod agents_hub;
pub mod assets;
pub mod auth;
pub mod blacklist;
pub mod conversations;
pub mod finding_views;
pub mod findings;
pub mod fofa;
pub mod funnel;
pub mod guard;
pub mod intel;
pub mod llm;
pub mod llm_ops;
pub mod mcp;
pub mod notify;
pub mod observability;
pub mod settings;
pub mod shodan;
pub mod skills_tools;
pub mod system;
pub mod tasks;
pub mod traffic;
pub mod workflows;

#[derive(Debug)]
pub struct ApiError {
    pub status: StatusCode,
    pub message: String,
}

impl ApiError {
    pub fn new(status: StatusCode, message: impl Into<String>) -> Self {
        Self {
            status,
            message: message.into(),
        }
    }

    pub fn bad_request(msg: impl Into<String>) -> Self {
        Self::new(StatusCode::BAD_REQUEST, msg)
    }

    pub fn not_found(msg: impl Into<String>) -> Self {
        Self::new(StatusCode::NOT_FOUND, msg)
    }

    pub fn internal(msg: impl Into<String>) -> Self {
        Self::new(StatusCode::INTERNAL_SERVER_ERROR, msg)
    }
}

impl IntoResponse for ApiError {
    fn into_response(self) -> Response {
        (self.status, Json(json!({ "error": self.message }))).into_response()
    }
}

impl From<safeguard_storage::StorageError> for ApiError {
    fn from(err: safeguard_storage::StorageError) -> Self {
        match err {
            safeguard_storage::StorageError::NotFound(m) => Self::not_found(m),
            other => Self::internal(other.to_string()),
        }
    }
}
