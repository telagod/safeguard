use axum::Json;
use axum::extract::{Path, Query, State};
use axum::http::StatusCode;
use axum::response::IntoResponse;
use safeguard_core::asset::AssetFilter;
use safeguard_storage::workflow_ext::{SaveScheduledJob, SaveTaskTemplate};
use serde::Deserialize;
use serde_json::{Value, json};

use crate::routes::ApiError;
use crate::state::AppState;

#[derive(Deserialize)]
pub struct CategoryNameReq {
    pub name: String,
}

#[derive(Deserialize)]
pub struct BatchCategoryReq {
    pub task_ids: Vec<i64>,
    pub category_id: Option<i64>,
}

#[derive(Deserialize, Default)]
pub struct PatchTaskReq {
    pub title: Option<String>,
    pub goal: Option<String>,
    pub description: Option<String>,
    pub max_workers: Option<usize>,
    pub timeout_seconds: Option<i64>,
    pub token_budget: Option<i64>,
    pub category_id: Option<Option<i64>>,
    pub archived: Option<bool>,
}

#[derive(Deserialize)]
pub struct SetTaskLlmReq {
    pub profile_id: Option<i64>,
}

#[derive(Deserialize)]
pub struct BatchControlReq {
    pub ids: Vec<i64>,
    pub action: String,
}

#[derive(Deserialize)]
pub struct PatchGoalReq {
    pub summary: String,
}

#[derive(Deserialize)]
pub struct ConstraintReq {
    pub kind: String,
    pub text: String,
}

#[derive(Deserialize)]
pub struct ScopeReq {
    pub kind: String,
    pub value: String,
}

#[derive(Deserialize)]
pub struct AttachAssetsReq {
    pub asset_ids: Vec<i64>,
}

#[derive(Deserialize, Default)]
pub struct TaskScopeQuery {
    pub limit: Option<usize>,
    pub q: Option<String>,
}

#[derive(Deserialize)]
pub struct ScheduleDiffQuery {
    pub baseline_task_id: Option<i64>,
}

pub async fn list_categories(State(state): State<AppState>) -> impl IntoResponse {
    match state.storage.list_task_categories() {
        Ok(items) => Json(json!({ "items": items })).into_response(),
        Err(e) => ApiError::from(e).into_response(),
    }
}

pub async fn create_category(
    State(state): State<AppState>,
    Json(req): Json<CategoryNameReq>,
) -> impl IntoResponse {
    match state.storage.create_task_category(&req.name) {
        Ok(c) => (StatusCode::CREATED, Json(c)).into_response(),
        Err(e) => ApiError::bad_request(e.to_string()).into_response(),
    }
}

pub async fn update_category(
    State(state): State<AppState>,
    Path(id): Path<i64>,
    Json(req): Json<CategoryNameReq>,
) -> impl IntoResponse {
    match state.storage.rename_task_category(id, &req.name) {
        Ok(true) => Json(json!({ "ok": true })).into_response(),
        Ok(false) => ApiError::not_found("category not found").into_response(),
        Err(e) => ApiError::bad_request(e.to_string()).into_response(),
    }
}

pub async fn delete_category(
    State(state): State<AppState>,
    Path(id): Path<i64>,
) -> impl IntoResponse {
    match state.storage.delete_task_category(id) {
        Ok(true) => Json(json!({ "ok": true })).into_response(),
        Ok(false) => ApiError::not_found("category not found").into_response(),
        Err(e) => ApiError::from(e).into_response(),
    }
}

pub async fn batch_set_category(
    State(state): State<AppState>,
    Json(req): Json<BatchCategoryReq>,
) -> impl IntoResponse {
    match state
        .storage
        .set_tasks_category_batch(&req.task_ids, req.category_id)
    {
        Ok(updated) => Json(json!({ "updated": updated })).into_response(),
        Err(e) => ApiError::bad_request(e.to_string()).into_response(),
    }
}

pub async fn list_templates(State(state): State<AppState>) -> impl IntoResponse {
    match state.storage.list_task_templates() {
        Ok(items) => Json(json!({ "items": items })).into_response(),
        Err(e) => ApiError::from(e).into_response(),
    }
}

pub async fn create_template(
    State(state): State<AppState>,
    Json(req): Json<SaveTaskTemplate>,
) -> impl IntoResponse {
    match state.storage.create_task_template(&req) {
        Ok(t) => (StatusCode::CREATED, Json(t)).into_response(),
        Err(e) => ApiError::bad_request(e.to_string()).into_response(),
    }
}

pub async fn update_template(
    State(state): State<AppState>,
    Path(id): Path<i64>,
    Json(req): Json<SaveTaskTemplate>,
) -> impl IntoResponse {
    match state.storage.update_task_template(id, &req) {
        Ok(Some(t)) => Json(t).into_response(),
        Ok(None) => ApiError::not_found("template not found").into_response(),
        Err(e) => ApiError::bad_request(e.to_string()).into_response(),
    }
}

pub async fn delete_template(
    State(state): State<AppState>,
    Path(id): Path<i64>,
) -> impl IntoResponse {
    match state.storage.delete_task_template(id) {
        Ok(true) => Json(json!({ "ok": true })).into_response(),
        Ok(false) => ApiError::not_found("template not found").into_response(),
        Err(e) => ApiError::from(e).into_response(),
    }
}

pub async fn patch_task(
    State(state): State<AppState>,
    Path(id): Path<i64>,
    Json(req): Json<PatchTaskReq>,
) -> impl IntoResponse {
    let has_meta = req.title.is_some()
        || req.goal.is_some()
        || req.description.is_some()
        || req.max_workers.is_some()
        || req.timeout_seconds.is_some()
        || req.token_budget.is_some()
        || req.category_id.is_some();
    if has_meta {
        match state.storage.update_task_metadata(
            id,
            req.title.as_deref(),
            req.goal.as_deref(),
            req.description.as_deref(),
            req.max_workers,
            req.timeout_seconds,
            req.token_budget,
            req.category_id,
        ) {
            Ok(true) => {}
            Ok(false) => return ApiError::not_found("task not found").into_response(),
            Err(e) => return ApiError::bad_request(e.to_string()).into_response(),
        }
    }
    if let Some(arch) = req.archived {
        match state.storage.set_task_archived(id, arch) {
            Ok(true) => {}
            Ok(false) => return ApiError::not_found("task not found").into_response(),
            Err(e) => return ApiError::bad_request(e.to_string()).into_response(),
        }
    }
    state.invalidate_summary_cache();
    match state.storage.get_task(id) {
        Ok(Some(task)) => Json(Some(task)).into_response(),
        Ok(None) => ApiError::not_found("task not found").into_response(),
        Err(e) => ApiError::from(e).into_response(),
    }
}

pub async fn set_task_llm(
    State(state): State<AppState>,
    Path(id): Path<i64>,
    Json(req): Json<SetTaskLlmReq>,
) -> impl IntoResponse {
    match state.storage.set_task_llm_profile(id, req.profile_id) {
        Ok(true) => Json(json!({ "ok": true, "profile_id": req.profile_id })).into_response(),
        Ok(false) => ApiError::not_found("task not found").into_response(),
        Err(e) => ApiError::bad_request(e.to_string()).into_response(),
    }
}

pub async fn batch_control_tasks(
    State(state): State<AppState>,
    Json(req): Json<BatchControlReq>,
) -> impl IntoResponse {
    let action = req.action.trim().to_ascii_lowercase();
    if !matches!(
        action.as_str(),
        "pause" | "resume" | "start" | "stop" | "delete"
    ) {
        return ApiError::bad_request(format!("unknown batch action: {action}")).into_response();
    }
    if req.ids.len() > 200 {
        return ApiError::bad_request("batch control accepts at most 200 task IDs per request")
            .into_response();
    }
    let mut ok_ids = Vec::new();
    let mut errors = Vec::new();
    for tid in req.ids {
        let res = match action.as_str() {
            "pause" => state.engine.pause_task(tid).await.map(|_| true),
            "resume" | "start" => state.engine.resume_task(tid).await.map(|_| true),
            "stop" => state.engine.stop_task(tid).await.map(|_| true),
            "delete" => state.engine.delete_task(tid).await,
            _ => unreachable!(),
        };
        match res {
            Ok(true) => ok_ids.push(tid),
            Ok(false) => errors.push(json!({ "id": tid, "error": "not found" })),
            Err(e) => errors.push(json!({ "id": tid, "error": e.to_string() })),
        }
    }
    if !ok_ids.is_empty() {
        state.invalidate_summary_cache();
    }
    Json(json!({ "ok_ids": ok_ids, "errors": errors })).into_response()
}

pub async fn patch_goal(
    State(state): State<AppState>,
    Path((tid, gid)): Path<(i64, i64)>,
    Json(req): Json<PatchGoalReq>,
) -> impl IntoResponse {
    if req.summary.trim().is_empty() {
        return ApiError::bad_request("summary cannot be empty").into_response();
    }
    match state.storage.edit_task_goal(tid, gid, &req.summary) {
        Ok(true) => Json(json!({ "ok": true })).into_response(),
        Ok(false) => ApiError::not_found("goal not found").into_response(),
        Err(e) => ApiError::from(e).into_response(),
    }
}

pub async fn list_constraints(
    State(state): State<AppState>,
    Path(tid): Path<i64>,
) -> impl IntoResponse {
    match state.storage.list_task_constraints(tid) {
        Ok(items) => Json(json!({ "items": items })).into_response(),
        Err(e) => ApiError::from(e).into_response(),
    }
}

pub async fn patch_constraint(
    State(state): State<AppState>,
    Path((tid, cid)): Path<(i64, i64)>,
    Json(req): Json<ConstraintReq>,
) -> impl IntoResponse {
    if req.text.trim().is_empty() {
        return ApiError::bad_request("constraint text cannot be empty").into_response();
    }
    match state
        .storage
        .edit_task_constraint(tid, cid, &req.kind, &req.text)
    {
        Ok(Some(c)) => Json(c).into_response(),
        Ok(None) => ApiError::not_found("constraint not found").into_response(),
        Err(e) => ApiError::bad_request(e.to_string()).into_response(),
    }
}

pub async fn delete_constraint(
    State(state): State<AppState>,
    Path((tid, cid)): Path<(i64, i64)>,
) -> impl IntoResponse {
    match state.storage.delete_task_constraint(tid, cid) {
        Ok(true) => Json(json!({ "ok": true })).into_response(),
        Ok(false) => ApiError::not_found("constraint not found").into_response(),
        Err(e) => ApiError::from(e).into_response(),
    }
}

pub async fn list_task_scope(
    State(state): State<AppState>,
    Path(tid): Path<i64>,
    Query(query): Query<TaskScopeQuery>,
) -> impl IntoResponse {
    let lim = query.limit.unwrap_or(500).clamp(1, 2000);
    match state
        .storage
        .list_task_scopes_paged(tid, query.q.as_deref(), lim)
    {
        Ok((rows, total)) => {
            let items: Vec<Value> = rows
                .into_iter()
                .map(|(id, kind, value)| json!({ "id": id, "kind": kind, "value": value }))
                .collect();
            Json(json!({ "items": items, "total": total })).into_response()
        }
        Err(e) => ApiError::from(e).into_response(),
    }
}

pub async fn add_task_scope(
    State(state): State<AppState>,
    Path(tid): Path<i64>,
    Json(req): Json<ScopeReq>,
) -> impl IntoResponse {
    if req.value.trim().is_empty() {
        return ApiError::bad_request("scope value cannot be empty").into_response();
    }
    match state.storage.add_task_scope(tid, &req.kind, &req.value) {
        Ok(()) => (StatusCode::CREATED, Json(json!({ "ok": true }))).into_response(),
        Err(e) => ApiError::bad_request(e.to_string()).into_response(),
    }
}

pub async fn delete_task_scope(
    State(state): State<AppState>,
    Path((tid, sid)): Path<(i64, i64)>,
) -> impl IntoResponse {
    match state.storage.delete_task_scope(tid, sid) {
        Ok(true) => Json(json!({ "ok": true })).into_response(),
        Ok(false) => ApiError::not_found("task scope not found").into_response(),
        Err(e) => ApiError::from(e).into_response(),
    }
}

pub async fn list_task_assets(
    State(state): State<AppState>,
    Path(tid): Path<i64>,
) -> impl IntoResponse {
    match state.storage.list_assets(&AssetFilter {
        task_id: Some(tid),
        limit: Some(200),
        ..Default::default()
    }) {
        Ok(items) => Json(json!({ "items": items })).into_response(),
        Err(e) => ApiError::from(e).into_response(),
    }
}

pub async fn attach_task_assets(
    State(state): State<AppState>,
    Path(tid): Path<i64>,
    Json(req): Json<AttachAssetsReq>,
) -> impl IntoResponse {
    match state.storage.attach_task_assets(tid, &req.asset_ids) {
        Ok(added) => Json(json!({ "added": added })).into_response(),
        Err(e) => ApiError::bad_request(e.to_string()).into_response(),
    }
}

pub async fn detach_task_asset(
    State(state): State<AppState>,
    Path((tid, aid)): Path<(i64, i64)>,
) -> impl IntoResponse {
    match state.storage.detach_task_asset(tid, aid) {
        Ok(true) => Json(json!({ "ok": true })).into_response(),
        Ok(false) => ApiError::not_found("task asset link not found").into_response(),
        Err(e) => ApiError::from(e).into_response(),
    }
}

pub async fn list_managed_archives(State(state): State<AppState>) -> impl IntoResponse {
    match state.storage.list_managed_archives() {
        Ok(items) => Json(json!({ "items": items })).into_response(),
        Err(e) => ApiError::from(e).into_response(),
    }
}

pub async fn save_managed_archive(
    State(state): State<AppState>,
    Path(tid): Path<i64>,
) -> impl IntoResponse {
    let storage = state.storage.clone();
    match tokio::task::spawn_blocking(move || storage.save_managed_archive(tid)).await {
        Ok(Ok(meta)) => (StatusCode::CREATED, Json(meta)).into_response(),
        Ok(Err(e)) => ApiError::bad_request(e.to_string()).into_response(),
        Err(e) => ApiError::internal(e.to_string()).into_response(),
    }
}

pub async fn restore_managed_archive(
    State(state): State<AppState>,
    Path(id): Path<i64>,
) -> impl IntoResponse {
    let storage = state.storage.clone();
    match tokio::task::spawn_blocking(move || storage.restore_managed_archive(id)).await {
        Ok(Ok(task)) => {
            state.invalidate_summary_cache();
            (StatusCode::CREATED, Json(task)).into_response()
        }
        Ok(Err(safeguard_storage::StorageError::NotFound(m))) => {
            ApiError::not_found(m).into_response()
        }
        Ok(Err(e)) => ApiError::bad_request(e.to_string()).into_response(),
        Err(e) => ApiError::internal(e.to_string()).into_response(),
    }
}

pub async fn delete_managed_archive(
    State(state): State<AppState>,
    Path(id): Path<i64>,
) -> impl IntoResponse {
    match state.storage.delete_managed_archive(id) {
        Ok(true) => Json(json!({ "ok": true })).into_response(),
        Ok(false) => ApiError::not_found("archive not found").into_response(),
        Err(e) => ApiError::from(e).into_response(),
    }
}

pub async fn list_schedules(State(state): State<AppState>) -> impl IntoResponse {
    match state.storage.list_scheduled_jobs() {
        Ok(items) => Json(json!({ "items": items })).into_response(),
        Err(e) => ApiError::from(e).into_response(),
    }
}

pub async fn create_schedule(
    State(state): State<AppState>,
    Json(req): Json<SaveScheduledJob>,
) -> impl IntoResponse {
    if req.name.trim().is_empty() || req.title.trim().is_empty() || req.goal.trim().is_empty() {
        return ApiError::bad_request("name, title and goal are required").into_response();
    }
    match state.storage.create_scheduled_job(&req) {
        Ok(job) => (StatusCode::CREATED, Json(job)).into_response(),
        Err(e) => ApiError::bad_request(e.to_string()).into_response(),
    }
}

pub async fn update_schedule(
    State(state): State<AppState>,
    Path(id): Path<i64>,
    Json(req): Json<SaveScheduledJob>,
) -> impl IntoResponse {
    match state.storage.update_scheduled_job(id, &req) {
        Ok(Some(job)) => Json(job).into_response(),
        Ok(None) => ApiError::not_found("schedule not found").into_response(),
        Err(e) => ApiError::bad_request(e.to_string()).into_response(),
    }
}

pub async fn delete_schedule(
    State(state): State<AppState>,
    Path(id): Path<i64>,
) -> impl IntoResponse {
    match state.storage.delete_scheduled_job(id) {
        Ok(true) => Json(json!({ "ok": true })).into_response(),
        Ok(false) => ApiError::not_found("schedule not found").into_response(),
        Err(e) => ApiError::from(e).into_response(),
    }
}

pub async fn run_schedule_now(
    State(state): State<AppState>,
    Path(id): Path<i64>,
) -> impl IntoResponse {
    match crate::scheduler::run_scheduled_job_now(&state, id).await {
        Ok((task, diff)) => Json(json!({ "task": task, "diff": diff })).into_response(),
        Err(e) => ApiError::bad_request(e).into_response(),
    }
}

pub async fn schedule_diff(
    State(state): State<AppState>,
    Path(id): Path<i64>,
    Query(q): Query<ScheduleDiffQuery>,
) -> impl IntoResponse {
    let job = match state.storage.get_scheduled_job(id) {
        Ok(Some(j)) => j,
        Ok(None) => return ApiError::not_found("schedule not found").into_response(),
        Err(e) => return ApiError::from(e).into_response(),
    };
    let Some(cur_tid) = job.last_task_id else {
        return Json(json!({
            "current_task_id": null,
            "previous_task_id": q.baseline_task_id,
            "new_findings_count": 0,
            "new_titles": []
        }))
        .into_response();
    };
    match state
        .storage
        .compute_finding_diff(cur_tid, q.baseline_task_id)
    {
        Ok(diff) => Json(diff).into_response(),
        Err(e) => ApiError::from(e).into_response(),
    }
}
