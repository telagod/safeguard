use axum::Json;
use axum::extract::{Path, Query, State};
use axum::http::StatusCode;
use axum::response::IntoResponse;
use safeguard_agent::workspace::{task_workspace_root, write_file as ws_write_file};
use safeguard_core::asset::AssetFilter;
use serde::Deserialize;
use serde_json::{Value, json};

use crate::routes::ApiError;
use crate::state::AppState;

#[derive(Deserialize, Default)]
pub struct CreateConversationReq {
    #[serde(default)]
    pub title: String,
    pub profile_id: Option<i64>,
    pub task_id: Option<i64>,
    pub agent_key: Option<String>,
    #[serde(default)]
    pub finding_ids: Vec<i64>,
}

#[derive(Deserialize, Default)]
pub struct UpdateConversationReq {
    pub title: Option<String>,
    pub profile_id: Option<Option<i64>>,
    pub agent_key: Option<String>,
    pub finding_ids: Option<Vec<i64>>,
    pub archived: Option<bool>,
}

#[derive(Deserialize, Default)]
pub struct ListConversationsQuery {
    pub agent_key: Option<String>,
    pub task_id: Option<i64>,
    pub global_only: Option<bool>,
    pub archived: Option<bool>,
    pub limit: Option<usize>,
}

#[derive(Deserialize, Default)]
pub struct MessagesQuery {
    pub limit: Option<usize>,
}

#[derive(Deserialize, Default)]
pub struct EnsureTaskConvReq {
    pub agent_key: Option<String>,
}

#[derive(Deserialize)]
pub struct SendMessageReq {
    pub content: String,
}

#[derive(Deserialize)]
pub struct MentionsQuery {
    #[serde(default)]
    pub q: String,
    pub limit: Option<usize>,
}

#[derive(Deserialize)]
pub struct UploadReq {
    pub task_id: i64,
    pub filename: String,
    pub content: String,
}

pub async fn list_conversations(
    State(state): State<AppState>,
    Query(q): Query<ListConversationsQuery>,
) -> impl IntoResponse {
    let storage = state.storage.clone();
    let agent_key = q.agent_key;
    let task_id = q.task_id;
    let global_only = q.global_only.unwrap_or(false);
    let archived = q.archived;
    let lim = q.limit.unwrap_or(200).clamp(1, 500);
    match tokio::task::spawn_blocking(move || {
        storage.list_conversations_scoped_ex(agent_key.as_deref(), task_id, global_only, archived)
    })
    .await
    {
        Ok(Ok(mut items)) => {
            items.truncate(lim);
            Json(json!({ "items": items })).into_response()
        }
        Ok(Err(e)) => ApiError::from(e).into_response(),
        Err(e) => ApiError::internal(e.to_string()).into_response(),
    }
}

pub async fn ensure_task_conversation(
    State(state): State<AppState>,
    Path(task_id): Path<i64>,
    body: Option<Json<EnsureTaskConvReq>>,
) -> impl IntoResponse {
    let req_ak = body
        .as_ref()
        .and_then(|b| b.agent_key.as_deref())
        .map(str::trim)
        .filter(|s| !s.is_empty())
        .map(str::to_string);
    let storage = state.storage.clone();
    let res = tokio::task::spawn_blocking(move || -> Result<Value, ApiError> {
        let task = storage
            .get_task(task_id)
            .map_err(ApiError::from)?
            .ok_or_else(|| ApiError::not_found(format!("task {task_id} not found")))?;
        let default_ak = req_ak.as_deref().unwrap_or("dispatcher");
        let mut conv = storage
            .get_or_create_task_conversation(
                task_id,
                &format!("任务 #{} · {}", task.id, task.title),
                default_ak,
            )
            .map_err(ApiError::from)?;
        if let Some(ref ak) = req_ak
            && conv.agent_key != *ak
        {
            let _ = storage.update_conversation_full(conv.id, None, None, Some(ak));
            if let Ok(Some(updated)) = storage.get_conversation(conv.id) {
                conv = updated;
            }
        }
        let mut messages = storage
            .list_conversation_messages(conv.id)
            .unwrap_or_default();
        if messages.len() > 500 {
            let drain_n = messages.len() - 500;
            messages.drain(..drain_n);
        }
        Ok(json!({
            "conversation": conv,
            "messages": messages,
        }))
    })
    .await;
    match res {
        Ok(Ok(payload)) => Json(payload).into_response(),
        Ok(Err(e)) => e.into_response(),
        Err(e) => ApiError::internal(e.to_string()).into_response(),
    }
}

pub async fn create_conversation(
    State(state): State<AppState>,
    Json(req): Json<CreateConversationReq>,
) -> impl IntoResponse {
    let agent_key = req
        .agent_key
        .as_deref()
        .map(str::trim)
        .filter(|s| !s.is_empty())
        .unwrap_or("dispatcher");
    let mut finding_ids: Vec<i64> = Vec::new();
    for fid in req.finding_ids {
        if fid > 0 && !finding_ids.contains(&fid) {
            finding_ids.push(fid);
        }
    }
    let mut eff_title = req.title.trim().to_string();
    if eff_title.is_empty() && !finding_ids.is_empty() {
        if finding_ids.len() == 1 {
            if let Ok(Some(f)) = state.storage.get_finding(finding_ids[0]) {
                let short_title: String = f.title.chars().take(30).collect();
                eff_title = format!("战果会话 · #{} {}", f.id, short_title);
            } else {
                eff_title = format!("战果会话 · #{}", finding_ids[0]);
            }
        } else {
            eff_title = format!("战果专项 · {} 条精选战果", finding_ids.len());
        }
    }
    match state.storage.create_conversation_with_findings(
        &eff_title,
        req.profile_id,
        req.task_id,
        agent_key,
        &finding_ids,
    ) {
        Ok(conv) => (StatusCode::CREATED, Json(conv)).into_response(),
        Err(e) => ApiError::bad_request(e.to_string()).into_response(),
    }
}

pub async fn update_conversation(
    State(state): State<AppState>,
    Path(id): Path<i64>,
    Json(req): Json<UpdateConversationReq>,
) -> impl IntoResponse {
    let has_meta = req.title.is_some() || req.profile_id.is_some() || req.agent_key.is_some();
    if has_meta {
        match state.storage.update_conversation_full(
            id,
            req.title.as_deref(),
            req.profile_id,
            req.agent_key.as_deref(),
        ) {
            Ok(true) => {}
            Ok(false) => return ApiError::not_found("conversation not found").into_response(),
            Err(e) => return ApiError::bad_request(e.to_string()).into_response(),
        }
    }
    if let Some(ref fids) = req.finding_ids {
        match state.storage.update_conversation_findings(id, fids) {
            Ok(true) => {}
            Ok(false) => return ApiError::not_found("conversation not found").into_response(),
            Err(e) => return ApiError::bad_request(e.to_string()).into_response(),
        }
    }
    if let Some(arch) = req.archived {
        match state.storage.set_conversation_archived(id, arch) {
            Ok(true) => {}
            Ok(false) => return ApiError::not_found("conversation not found").into_response(),
            Err(e) => return ApiError::bad_request(e.to_string()).into_response(),
        }
    }
    match state.storage.get_conversation(id) {
        Ok(Some(conv)) => Json(json!({ "ok": true, "conversation": conv })).into_response(),
        Ok(None) => ApiError::not_found("conversation not found").into_response(),
        Err(e) => ApiError::from(e).into_response(),
    }
}

pub async fn delete_conversation(
    State(state): State<AppState>,
    Path(id): Path<i64>,
) -> impl IntoResponse {
    match state.storage.delete_conversation(id) {
        Ok(true) => Json(json!({ "ok": true })).into_response(),
        Ok(false) => ApiError::not_found("conversation not found").into_response(),
        Err(e) => ApiError::from(e).into_response(),
    }
}

pub async fn list_conversation_messages(
    State(state): State<AppState>,
    Path(id): Path<i64>,
    Query(q): Query<MessagesQuery>,
) -> impl IntoResponse {
    let lim = q.limit.unwrap_or(500).clamp(1, 2000);
    match state.storage.get_conversation(id) {
        Ok(Some(_)) => match state.storage.list_conversation_messages(id) {
            Ok(mut items) => {
                if items.len() > lim {
                    let drain_n = items.len() - lim;
                    items.drain(..drain_n);
                }
                Json(json!({ "items": items })).into_response()
            }
            Err(e) => ApiError::from(e).into_response(),
        },
        Ok(None) => ApiError::not_found("conversation not found").into_response(),
        Err(e) => ApiError::from(e).into_response(),
    }
}

pub async fn send_conversation_message(
    State(state): State<AppState>,
    Path(id): Path<i64>,
    Json(req): Json<SendMessageReq>,
) -> impl IntoResponse {
    let content = req.content.trim();
    if content.is_empty() {
        return ApiError::bad_request("message content cannot be empty").into_response();
    }
    let conv = match state.storage.get_conversation(id) {
        Ok(Some(c)) => c,
        Ok(None) => return ApiError::not_found("conversation not found").into_response(),
        Err(e) => return ApiError::from(e).into_response(),
    };
    if state.engine.provider_for_profile(conv.profile_id).is_none() {
        return ApiError::bad_request("未配置可用的 LLM 模型配置").into_response();
    }

    let user_msg = match state.storage.append_conversation_message(id, "user", content) {
        Ok(m) => m,
        Err(e) => return ApiError::from(e).into_response(),
    };

    let history = state
        .storage
        .list_conversation_messages(id)
        .unwrap_or_default();
    let agent_key = if conv.agent_key.trim().is_empty() {
        "dispatcher"
    } else {
        conv.agent_key.trim()
    };

    let (reply, traces) = match state
        .engine
        .chat_with_agent(agent_key, id, conv.profile_id, conv.task_id, &history)
        .await
    {
        Ok(res) => res,
        Err(e) => return ApiError::new(StatusCode::BAD_GATEWAY, e).into_response(),
    };
    let tc_vals: Vec<Value> = traces
        .into_iter()
        .filter_map(|t| serde_json::to_value(t).ok())
        .collect();

    match state
        .storage
        .append_conversation_message_with_tools(id, "assistant", &reply, &tc_vals)
    {
        Ok(assistant_msg) => {
            let _ = state
                .events
                .send(safeguard_core::exploration::ServerEvent::ConversationReply {
                    conversation_id: id,
                    task_id: conv.task_id,
                    message_id: assistant_msg.id,
                    ts: assistant_msg.created_at,
                });
            Json(json!({
                "user_message": user_msg,
                "assistant_message": assistant_msg,
                "tool_calls": tc_vals,
            }))
            .into_response()
        }
        Err(e) => ApiError::from(e).into_response(),
    }
}

pub async fn chat_mentions(
    State(state): State<AppState>,
    Query(q): Query<MentionsQuery>,
) -> impl IntoResponse {
    let needle = q.q.trim().to_ascii_lowercase();
    let cap = q.limit.unwrap_or(20).clamp(1, 50);
    let mut out: Vec<Value> = Vec::new();

    if let Ok(tasks) = state.storage.list_tasks() {
        for t in tasks {
            if out.len() >= cap {
                break;
            }
            if needle.is_empty()
                || t.title.to_ascii_lowercase().contains(&needle)
                || t.goal.to_ascii_lowercase().contains(&needle)
            {
                out.push(json!({
                    "kind": "task",
                    "id": t.id,
                    "label": format!("#task-{} {}", t.id, t.title),
                    "detail": t.status,
                }));
            }
        }
    }

    if out.len() < cap
        && let Ok(assets) = state.storage.list_assets(&AssetFilter {
            query: (!needle.is_empty()).then(|| q.q.trim().to_string()),
            limit: Some(cap - out.len()),
            ..Default::default()
        })
    {
        for a in assets {
            if out.len() >= cap {
                break;
            }
            out.push(json!({
                "kind": "asset",
                "id": a.id,
                "label": format!("@asset:{}", a.host),
                "detail": format!("{} HTTP {}", a.kind.as_str(), a.status_code),
            }));
        }
    }

    if out.len() < cap
        && let Ok(findings) = state.storage.list_findings_brief(None, cap.max(40))
    {
        for f in findings {
            if out.len() >= cap {
                break;
            }
            if needle.is_empty()
                || f.title.to_ascii_lowercase().contains(&needle)
                || f.vuln_type.to_ascii_lowercase().contains(&needle)
                || f.domain.to_ascii_lowercase().contains(&needle)
                || format!("#{}", f.id).contains(&needle)
            {
                let liveness_tag = if f.liveness == "live" {
                    format!("{} LIVE", f.value_tier)
                } else {
                    f.severity.as_str().to_string()
                };
                out.push(json!({
                    "kind": "finding",
                    "id": f.id,
                    "label": format!("#finding-{} {}", f.id, f.title),
                    "detail": format!("{} · {}", liveness_tag, f.domain),
                }));
            }
        }
    }

    Json(json!({ "items": out }))
}

pub async fn chat_upload(
    State(state): State<AppState>,
    Json(req): Json<UploadReq>,
) -> impl IntoResponse {
    if req.task_id <= 0 || state.storage.get_task(req.task_id).ok().flatten().is_none() {
        return ApiError::not_found("task not found").into_response();
    }
    let fname = req.filename.trim().to_string();
    if fname.is_empty()
        || fname.len() > 128
        || fname.contains('/')
        || fname.contains('\\')
        || fname.contains("..")
        || fname.contains('\0')
        || fname == "."
    {
        return ApiError::bad_request("invalid upload filename").into_response();
    }
    let root = task_workspace_root(&state.cfg.data_dir, req.task_id);
    let rel = format!("uploads/{fname}");
    let rel_clone = rel.clone();
    let content = req.content;
    match tokio::task::spawn_blocking(move || ws_write_file(&root, &rel_clone, &content)).await {
        Ok(Ok(bytes)) => (
            StatusCode::CREATED,
            Json(json!({ "ok": true, "path": rel, "bytes": bytes })),
        )
            .into_response(),
        Ok(Err(e)) => ApiError::bad_request(e).into_response(),
        Err(e) => ApiError::internal(e.to_string()).into_response(),
    }
}
