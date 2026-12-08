use std::convert::Infallible;
use std::time::Duration;

use axum::Json;
use axum::extract::{Query, State};
use axum::response::IntoResponse;
use axum::response::sse::{Event, KeepAlive, Sse};
use futures_util::Stream;
use serde::Deserialize;
use serde_json::json;

use crate::routes::ApiError;
use crate::state::AppState;

#[derive(Deserialize)]
pub struct CommandsQuery {
    pub task_id: Option<i64>,
    pub tool: Option<String>,
    pub limit: Option<usize>,
}

pub async fn list_commands(
    State(state): State<AppState>,
    Query(q): Query<CommandsQuery>,
) -> impl IntoResponse {
    match state
        .storage
        .list_commands(q.task_id, q.tool.as_deref(), q.limit.unwrap_or(100))
    {
        Ok(items) => Json(json!({ "items": items })).into_response(),
        Err(e) => ApiError::from(e).into_response(),
    }
}

pub async fn tool_stats(State(state): State<AppState>) -> impl IntoResponse {
    match state.storage.tool_call_stats() {
        Ok(items) => Json(json!({ "items": items })).into_response(),
        Err(e) => ApiError::from(e).into_response(),
    }
}

#[derive(Deserialize)]
pub struct LogsQuery {
    pub limit: Option<usize>,
}

pub async fn list_logs(
    State(state): State<AppState>,
    Query(q): Query<LogsQuery>,
) -> impl IntoResponse {
    Json(json!({ "items": state.logs.recent(q.limit.unwrap_or(200)) }))
}

pub async fn stream_logs(
    State(state): State<AppState>,
) -> Sse<impl Stream<Item = Result<Event, Infallible>>> {
    let rx = state.logs.subscribe();
    let stream = futures_util::stream::unfold(rx, |mut rx| async move {
        match rx.recv().await {
            Ok(entry) => {
                let data = serde_json::to_string(&entry).unwrap_or_default();
                Some((Ok(Event::default().data(data)), rx))
            }
            Err(tokio::sync::broadcast::error::RecvError::Lagged(dropped)) => {
                let payload = json!({ "type": "resync", "dropped": dropped }).to_string();
                Some((Ok(Event::default().event("resync").data(payload)), rx))
            }
            Err(tokio::sync::broadcast::error::RecvError::Closed) => None,
        }
    });
    Sse::new(stream).keep_alive(KeepAlive::new().interval(Duration::from_secs(15)))
}
