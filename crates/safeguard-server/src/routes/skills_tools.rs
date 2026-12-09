use std::io::Write;
use std::path::{Component, Path as StdPath, PathBuf};
use std::sync::{Arc, Mutex};

use axum::Json;
use axum::extract::{Path, State};
use axum::http::StatusCode;
use axum::response::IntoResponse;
use safeguard_agent::tools::{
    RunCounters, ToolContext, run_custom_tool_dry, run_custom_tool_ephemeral,
};
use safeguard_core::skills::load_skills;
use safeguard_storage::orchestration_ext::{CustomTool, SaveCustomTool};
use serde::Deserialize;
use serde_json::{Value, json};
use tokio::sync::Notify;

use crate::routes::ApiError;
use crate::state::AppState;

const BUILTIN_AGENT_KEYS: [&str; 4] = ["planner", "worker", "mainagent", "retester"];
const MAX_SKILL_FILE_BYTES: usize = 1024 * 1024;

#[derive(Deserialize)]
pub struct SaveAgentPromptReq {
    pub system_prompt: String,
    #[serde(default)]
    pub wrapup_prompt: String,
    #[serde(default)]
    pub note: String,
}

pub async fn save_agent_prompt(
    State(state): State<AppState>,
    Path(key): Path<String>,
    Json(req): Json<SaveAgentPromptReq>,
) -> impl IntoResponse {
    let k = key.trim();
    let known = BUILTIN_AGENT_KEYS.contains(&k)
        || state.storage.get_agent(k).ok().flatten().is_some();
    if !known {
        return ApiError::bad_request(format!("unknown agent key: {k}")).into_response();
    }
    match state
        .storage
        .save_agent_prompt(k, &req.system_prompt, &req.wrapup_prompt, &req.note)
    {
        Ok(cfg) => Json(cfg).into_response(),
        Err(e) => ApiError::bad_request(e.to_string()).into_response(),
    }
}

pub async fn reset_agent_prompt(
    State(state): State<AppState>,
    Path(key): Path<String>,
) -> impl IntoResponse {
    let k = key.trim();
    let known = BUILTIN_AGENT_KEYS.contains(&k)
        || state.storage.get_agent(k).ok().flatten().is_some();
    if !known {
        return ApiError::bad_request(format!("unknown agent key: {k}")).into_response();
    }
    match state.storage.reset_agent_prompt(k) {
        Ok(reset) => Json(json!({ "ok": true, "had_override": reset })).into_response(),
        Err(e) => ApiError::from(e).into_response(),
    }
}

pub async fn list_agent_versions(
    State(state): State<AppState>,
    Path(key): Path<String>,
) -> impl IntoResponse {
    match state.storage.list_prompt_versions(key.trim(), 30) {
        Ok(items) => Json(json!({ "items": items })).into_response(),
        Err(e) => ApiError::from(e).into_response(),
    }
}

#[derive(Deserialize)]
pub struct TestCustomToolReq {
    pub key: Option<String>,
    pub tool: Option<SaveCustomTool>,
    #[serde(default)]
    pub args: Value,
    pub task_id: Option<i64>,
}

pub async fn list_custom_tools(State(state): State<AppState>) -> impl IntoResponse {
    match state.storage.list_custom_tools() {
        Ok(items) => Json(json!({ "items": items })).into_response(),
        Err(e) => ApiError::from(e).into_response(),
    }
}

pub async fn save_custom_tool(
    State(state): State<AppState>,
    Json(req): Json<SaveCustomTool>,
) -> impl IntoResponse {
    match state.storage.save_custom_tool(&req) {
        Ok(t) => Json(t).into_response(),
        Err(e) => ApiError::bad_request(e.to_string()).into_response(),
    }
}

pub async fn test_custom_tool(
    State(state): State<AppState>,
    Json(req): Json<TestCustomToolReq>,
) -> impl IntoResponse {
    let (proxy_addr, ca_pem_path) = state.engine.proxy_settings();
    let (_c_tx, c_rx) = tokio::sync::watch::channel(false);
    let ctx = Arc::new(ToolContext {
        storage: state.storage.clone(),
        guard: state.guard.clone(),
        shells: state.engine.shells(),
        processes: state.engine.processes(),
        http_client: state.http_client.clone(),
        task_id: req.task_id.unwrap_or(0),
        owner_node_id: None,
        worker_name: "custom-tool-test".into(),
        data_dir: state.cfg.data_dir.clone(),
        proxy_addr,
        ca_pem_path,
        skill_dir: state.cfg.skill_dir.clone(),
        todolist: Arc::new(Mutex::new(Vec::new())),
        planner_wake: Arc::new(Notify::new()),
        enrich_tx: None,
        events: Some(state.events.clone()),
        counters: Mutex::new(RunCounters::default()),
        retest_id: None,
        engine_ctrl: None,
        read_cache: None,
        token_opt: None,
        token_stats: None,
        verifier: Some(state.engine.verifier()),
        conversation_id: None,
        live_steps: None,
        delegation_depth: 0,
        agent_key: "custom-tool-test".into(),
        agent_name: String::new(),
        parent_span_id: String::new(),
        active_call_id: Mutex::new(String::new()),
        last_child_traces: Mutex::new(Vec::new()),
        cancel_rx: c_rx,
    });
    let args = if req.args.is_null() {
        json!({})
    } else {
        req.args
    };

    // Inline tool definitions run ephemerally without mutating SQLite.
    let (output, is_error) = if let Some(t) = req.tool {
        let key = if t.key.trim().is_empty() {
            "ephemeral_test".to_string()
        } else {
            t.key.trim().to_string()
        };
        let ephemeral = CustomTool {
            key,
            name: t.name,
            description: t.description,
            category: t.category,
            tags: t.tags,
            language: t.language,
            script_body: t.script_body,
            command_template: t.command_template,
            params_schema_json: t.params_schema_json,
            timeout_seconds: t.timeout_seconds.clamp(1, 600),
            enabled: true,
            source: "ephemeral".into(),
            use_count: 0,
            success_count: 0,
            avg_duration_ms: 0,
            last_used_at: 0,
            updated_at: 0,
        };
        run_custom_tool_ephemeral(&ctx, &ephemeral, &args).await
    } else if let Some(k) = req.key
        && !k.trim().is_empty()
    {
        run_custom_tool_dry(&ctx, k.trim(), &args).await
    } else {
        return ApiError::bad_request("key or tool definition is required").into_response();
    };

    Json(json!({
        "ok": !is_error,
        "is_error": is_error,
        "output": output,
    }))
    .into_response()
}

pub async fn delete_custom_tool(
    State(state): State<AppState>,
    Path(key): Path<String>,
) -> impl IntoResponse {
    match state.storage.delete_custom_tool(&key) {
        Ok(true) => Json(json!({ "ok": true })).into_response(),
        Ok(false) => ApiError::not_found("custom tool not found").into_response(),
        Err(e) => ApiError::from(e).into_response(),
    }
}

#[derive(Deserialize)]
pub struct CreateSkillReq {
    pub name: String,
    pub content: String,
}

#[derive(Deserialize)]
pub struct PutSkillFileReq {
    pub content: String,
}

fn validate_skill_name(name: &str) -> Result<&str, ApiError> {
    let trimmed = name.trim();
    if trimmed.is_empty()
        || trimmed.len() > 64
        || !trimmed
            .chars()
            .all(|c| c.is_ascii_alphanumeric() || c == '-' || c == '_')
    {
        return Err(ApiError::bad_request(
            "skill name must be 1..=64 chars of [a-zA-Z0-9_-]",
        ));
    }
    Ok(trimmed)
}

fn ensure_no_symlink_components(base: &StdPath, rel: &StdPath) -> Result<(), ApiError> {
    let mut cur = base.to_path_buf();
    for comp in rel.components() {
        cur.push(comp);
        if let Ok(meta) = std::fs::symlink_metadata(&cur)
            && meta.file_type().is_symlink()
        {
            return Err(ApiError::bad_request("symlink escape blocked"));
        }
    }
    Ok(())
}

fn resolve_skill_file_path(
    skill_dir: &StdPath,
    name: &str,
    rel: &str,
    must_exist: bool,
) -> Result<PathBuf, ApiError> {
    let valid_name = validate_skill_name(name)?;
    let clean_rel_raw = rel.trim().trim_start_matches('/');
    if clean_rel_raw.is_empty() || clean_rel_raw.contains('\0') || clean_rel_raw.contains('\\') {
        return Err(ApiError::bad_request("invalid file path"));
    }
    let mut clean_rel = PathBuf::new();
    for comp in StdPath::new(clean_rel_raw).components() {
        match comp {
            Component::Normal(p) => clean_rel.push(p),
            Component::CurDir => {}
            Component::ParentDir | Component::RootDir | Component::Prefix(_) => {
                return Err(ApiError::bad_request("path traversal forbidden"));
            }
        }
    }
    if clean_rel.as_os_str().is_empty() {
        return Err(ApiError::bad_request("invalid file path"));
    }

    std::fs::create_dir_all(skill_dir)
        .map_err(|e| ApiError::internal(format!("skill dir: {e}")))?;
    let canon_root = std::fs::canonicalize(skill_dir)
        .map_err(|e| ApiError::internal(format!("canon root: {e}")))?;
    let skill_root = canon_root.join(valid_name);
    if let Ok(meta) = std::fs::symlink_metadata(&skill_root)
        && meta.file_type().is_symlink()
    {
        return Err(ApiError::bad_request("symlink escape blocked"));
    }

    if must_exist {
        if !skill_root.is_dir() {
            return Err(ApiError::not_found(format!("skill '{valid_name}' not found")));
        }
        let canon_skill = std::fs::canonicalize(&skill_root)
            .map_err(|e| ApiError::not_found(format!("skill root: {e}")))?;
        if !canon_skill.starts_with(&canon_root) {
            return Err(ApiError::bad_request("symlink escape blocked"));
        }
        ensure_no_symlink_components(&canon_skill, &clean_rel)?;
        let target = canon_skill.join(&clean_rel);
        let canon_target = std::fs::canonicalize(&target)
            .map_err(|e| ApiError::not_found(format!("skill file: {e}")))?;
        if !canon_target.starts_with(&canon_skill) {
            return Err(ApiError::bad_request("symlink escape blocked"));
        }
        return Ok(canon_target);
    }

    std::fs::create_dir_all(&skill_root)
        .map_err(|e| ApiError::internal(format!("mkdir skill: {e}")))?;
    let canon_skill = std::fs::canonicalize(&skill_root)
        .map_err(|e| ApiError::internal(format!("canon skill: {e}")))?;
    if !canon_skill.starts_with(&canon_root) {
        return Err(ApiError::bad_request("symlink escape blocked"));
    }
    ensure_no_symlink_components(&canon_skill, &clean_rel)?;
    let joined = canon_skill.join(&clean_rel);
    if let Some(parent) = joined.parent() {
        std::fs::create_dir_all(parent)
            .map_err(|e| ApiError::internal(format!("mkdir parent: {e}")))?;
        let canon_parent = std::fs::canonicalize(parent)
            .map_err(|e| ApiError::internal(format!("canon parent: {e}")))?;
        if !canon_parent.starts_with(&canon_skill) {
            return Err(ApiError::bad_request("symlink escape blocked"));
        }
    }
    if let Ok(meta) = std::fs::symlink_metadata(&joined)
        && meta.file_type().is_symlink()
    {
        return Err(ApiError::bad_request("symlink escape blocked"));
    }
    Ok(joined)
}

fn write_file_nofollow(path: &StdPath, bytes: &[u8]) -> std::io::Result<()> {
    #[cfg(unix)]
    {
        use std::os::unix::fs::OpenOptionsExt;
        let mut f = std::fs::OpenOptions::new()
            .create(true)
            .write(true)
            .truncate(true)
            .custom_flags(libc::O_NOFOLLOW)
            .open(path)?;
        f.write_all(bytes)
    }
    #[cfg(not(unix))]
    {
        std::fs::write(path, bytes)
    }
}

fn collect_skill_files_rec(
    root: &StdPath,
    dir: &StdPath,
    out: &mut Vec<String>,
) -> std::io::Result<()> {
    for entry in std::fs::read_dir(dir)? {
        let entry = entry?;
        let ft = entry.file_type()?;
        if ft.is_symlink() {
            continue;
        }
        let path = entry.path();
        if ft.is_dir() {
            collect_skill_files_rec(root, &path, out)?;
        } else if ft.is_file()
            && let Ok(rel) = path.strip_prefix(root)
        {
            out.push(rel.to_string_lossy().replace('\\', "/"));
        }
    }
    Ok(())
}

pub async fn create_skill(
    State(state): State<AppState>,
    Json(req): Json<CreateSkillReq>,
) -> impl IntoResponse {
    if req.content.len() > MAX_SKILL_FILE_BYTES {
        return ApiError::bad_request("skill content exceeds 1 MiB limit").into_response();
    }
    let skill_dir = state.cfg.skill_dir.clone();
    let res = tokio::task::spawn_blocking(move || -> Result<Value, ApiError> {
        let target = resolve_skill_file_path(&skill_dir, &req.name, "SKILL.md", false)?;
        write_file_nofollow(&target, req.content.as_bytes())
            .map_err(|e| ApiError::internal(e.to_string()))?;
        let items = load_skills(&skill_dir);
        Ok(json!({ "ok": true, "items": items }))
    })
    .await;
    match res {
        Ok(Ok(payload)) => (StatusCode::CREATED, Json(payload)).into_response(),
        Ok(Err(e)) => e.into_response(),
        Err(e) => ApiError::internal(e.to_string()).into_response(),
    }
}

pub async fn delete_skill(
    State(state): State<AppState>,
    Path(name): Path<String>,
) -> impl IntoResponse {
    let skill_dir = state.cfg.skill_dir.clone();
    let res = tokio::task::spawn_blocking(move || -> Result<(), ApiError> {
        let valid_name = validate_skill_name(&name)?;
        let Ok(canon_root) = std::fs::canonicalize(&skill_dir) else {
            return Err(ApiError::not_found("skill directory not found"));
        };
        let target = canon_root.join(valid_name);
        if let Ok(meta) = std::fs::symlink_metadata(&target)
            && meta.file_type().is_symlink()
        {
            return Err(ApiError::bad_request("symlink escape blocked"));
        }
        if !target.exists() {
            return Err(ApiError::not_found("skill not found"));
        }
        let Ok(canon_target) = std::fs::canonicalize(&target) else {
            return Err(ApiError::not_found("skill not found"));
        };
        if !canon_target.starts_with(&canon_root) || canon_target == canon_root {
            return Err(ApiError::bad_request("invalid skill path"));
        }
        std::fs::remove_dir_all(&canon_target).map_err(|e| ApiError::internal(e.to_string()))
    })
    .await;
    match res {
        Ok(Ok(())) => Json(json!({ "ok": true })).into_response(),
        Ok(Err(e)) => e.into_response(),
        Err(e) => ApiError::internal(e.to_string()).into_response(),
    }
}

pub async fn list_missing_skills(State(state): State<AppState>) -> impl IntoResponse {
    match state.storage.list_missing_skills() {
        Ok(items) => Json(json!({ "items": items })).into_response(),
        Err(e) => ApiError::from(e).into_response(),
    }
}

pub async fn list_skill_files(
    State(state): State<AppState>,
    Path(name): Path<String>,
) -> impl IntoResponse {
    let skill_dir = state.cfg.skill_dir.clone();
    let res = tokio::task::spawn_blocking(move || -> Result<Value, ApiError> {
        let valid_name = validate_skill_name(&name)?;
        let Ok(canon_root) = std::fs::canonicalize(&skill_dir) else {
            return Err(ApiError::not_found("skill directory not found"));
        };
        let skill_root = canon_root.join(valid_name);
        if let Ok(meta) = std::fs::symlink_metadata(&skill_root)
            && meta.file_type().is_symlink()
        {
            return Err(ApiError::bad_request("symlink escape blocked"));
        }
        if !skill_root.is_dir() {
            return Err(ApiError::not_found("skill not found"));
        }
        let Ok(canon_skill) = std::fs::canonicalize(&skill_root) else {
            return Err(ApiError::not_found("skill not found"));
        };
        if !canon_skill.starts_with(&canon_root) {
            return Err(ApiError::bad_request("symlink escape blocked"));
        }
        let mut files = Vec::new();
        collect_skill_files_rec(&canon_skill, &canon_skill, &mut files)
            .map_err(|e| ApiError::internal(e.to_string()))?;
        files.sort();
        Ok(json!({ "name": valid_name, "files": files }))
    })
    .await;
    match res {
        Ok(Ok(payload)) => Json(payload).into_response(),
        Ok(Err(e)) => e.into_response(),
        Err(e) => ApiError::internal(e.to_string()).into_response(),
    }
}

pub async fn get_skill_file(
    State(state): State<AppState>,
    Path((name, file)): Path<(String, String)>,
) -> impl IntoResponse {
    let skill_dir = state.cfg.skill_dir.clone();
    let res = tokio::task::spawn_blocking(move || -> Result<Value, ApiError> {
        let target = resolve_skill_file_path(&skill_dir, &name, &file, true)?;
        let meta = std::fs::metadata(&target).map_err(|e| ApiError::bad_request(e.to_string()))?;
        if meta.len() as usize > MAX_SKILL_FILE_BYTES {
            return Err(ApiError::bad_request("skill file exceeds 1 MiB read limit"));
        }
        let content =
            std::fs::read_to_string(&target).map_err(|e| ApiError::bad_request(e.to_string()))?;
        Ok(json!({ "name": name, "file": file, "content": content }))
    })
    .await;
    match res {
        Ok(Ok(payload)) => Json(payload).into_response(),
        Ok(Err(e)) => e.into_response(),
        Err(e) => ApiError::internal(e.to_string()).into_response(),
    }
}

pub async fn put_skill_file(
    State(state): State<AppState>,
    Path((name, file)): Path<(String, String)>,
    Json(req): Json<PutSkillFileReq>,
) -> impl IntoResponse {
    if req.content.len() > MAX_SKILL_FILE_BYTES {
        return ApiError::bad_request("file content exceeds 1 MiB limit").into_response();
    }
    let skill_dir = state.cfg.skill_dir.clone();
    let res = tokio::task::spawn_blocking(move || -> Result<Value, ApiError> {
        let target = resolve_skill_file_path(&skill_dir, &name, &file, false)?;
        write_file_nofollow(&target, req.content.as_bytes())
            .map_err(|e| ApiError::internal(e.to_string()))?;
        Ok(json!({ "ok": true, "file": file }))
    })
    .await;
    match res {
        Ok(Ok(payload)) => Json(payload).into_response(),
        Ok(Err(e)) => e.into_response(),
        Err(e) => ApiError::internal(e.to_string()).into_response(),
    }
}
