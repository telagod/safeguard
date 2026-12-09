use std::collections::HashMap;

use axum::Json;
use axum::extract::{Path, Query, State};
use axum::http::StatusCode;
use axum::response::IntoResponse;
use safeguard_agent::capabilities::capability_groups_catalog;
use safeguard_agent::evolution::{analyze_and_propose_report, apply_evolution_proposal};
use safeguard_agent::plain_report::{extract_json_object, generate_plain_report};
use safeguard_core::asset::AssetCategory;
use safeguard_core::exploration::{ServerEvent, TaskStatus};
use safeguard_core::skills::load_skills;
use safeguard_core::text::truncate_utf8;
use safeguard_llm::{LlmRequest, Message};
use safeguard_storage::Storage;
use safeguard_storage::orchestration_ext::{AgentRecord, SaveAgentInput};
use serde::Deserialize;
use serde_json::{Value, json};

use crate::state::AppState;

fn err_resp(status: StatusCode, msg: impl std::fmt::Display) -> axum::response::Response {
    (status, Json(json!({ "error": msg.to_string() }))).into_response()
}

#[derive(Deserialize, Default)]
pub struct SummaryQuery {
    pub slim: Option<String>,
    pub force: Option<String>,
}

fn flag_is_true(v: Option<&str>) -> bool {
    v.is_some_and(|s| matches!(s.trim().to_ascii_lowercase().as_str(), "1" | "true" | "yes"))
}

pub async fn dashboard_summary(
    State(state): State<AppState>,
    Query(q): Query<SummaryQuery>,
) -> impl IntoResponse {
    let slim = flag_is_true(q.slim.as_deref());
    let force = flag_is_true(q.force.as_deref());

    let cached_payload = if !force {
        state
            .summary_cache
            .lock()
            .ok()
            .and_then(|g| {
                g.as_ref()
                    .filter(|(ts, _)| ts.elapsed() < std::time::Duration::from_secs(5))
                    .map(|(_, val)| val.clone())
            })
    } else {
        None
    };

    let full_payload = if let Some(val) = cached_payload {
        val
    } else {
        let st = state.clone();
        let computed = match tokio::task::spawn_blocking(move || build_dashboard_summary_json(&st))
            .await
        {
            Ok(v) => v,
            Err(e) => {
                return err_resp(
                    StatusCode::INTERNAL_SERVER_ERROR,
                    format!("summary task failed: {e}"),
                );
            }
        };
        let mut g = state.summary_cache.lock().unwrap_or_else(|e| e.into_inner());
        *g = Some((std::time::Instant::now(), computed.clone()));
        computed
    };

    if slim {
        return Json(slim_dashboard_summary_json(full_payload)).into_response();
    }
    Json(full_payload).into_response()
}

fn slim_dashboard_summary_json(mut v: Value) -> Value {
    if let Some(arr) = v.get_mut("agents").and_then(|x| x.as_array_mut()) {
        for item in arr {
            if let Some(obj) = item.as_object_mut() {
                obj.insert("system_prompt".into(), Value::String(String::new()));
                obj.insert("wrapup_prompt".into(), Value::String(String::new()));
            }
        }
    }
    if let Some(arr) = v
        .get_mut("reports")
        .and_then(|r| r.get_mut("recent"))
        .and_then(|x| x.as_array_mut())
    {
        for item in arr {
            if let Some(obj) = item.as_object_mut() {
                obj.insert("markdown".into(), Value::String(String::new()));
            }
        }
    }
    v
}

fn build_dashboard_summary_json(state: &AppState) -> Value {
    let (counts, taxonomy) = state
        .storage
        .asset_counts_and_taxonomy(None)
        .unwrap_or_default();
    let tasks = state.storage.list_tasks().unwrap_or_default();
    let running = tasks
        .iter()
        .filter(|t| matches!(t.status, TaskStatus::Running | TaskStatus::Settling))
        .count();
    let queued = tasks
        .iter()
        .filter(|t| t.status == TaskStatus::Queued)
        .count();
    let paused = tasks
        .iter()
        .filter(|t| t.status == TaskStatus::Paused)
        .count();
    let completed = tasks
        .iter()
        .filter(|t| t.status == TaskStatus::Completed)
        .count();
    let stopped = tasks
        .iter()
        .filter(|t| t.status == TaskStatus::Stopped)
        .count();
    let failed = tasks
        .iter()
        .filter(|t| t.status == TaskStatus::Failed)
        .count();
    let timeout = tasks
        .iter()
        .filter(|t| t.status == TaskStatus::Timeout)
        .count();
    let findings_by_task: HashMap<String, Value> = state
        .storage
        .task_finding_counts_map()
        .unwrap_or_default()
        .into_iter()
        .map(|(tid, (total, high_crit))| {
            (
                tid.to_string(),
                json!({ "total": total, "high_crit": high_crit }),
            )
        })
        .collect();
    let active_tasks: Vec<_> = tasks
        .iter()
        .filter(|t| !t.status.is_terminal())
        .take(16)
        .cloned()
        .collect();
    let conc_enabled = state.get_bool_setting("task_concurrency_enabled", false);
    let conc_limit = if conc_enabled {
        state
            .storage
            .get_setting("task_concurrency_limit")
            .ok()
            .flatten()
            .and_then(|s| s.trim().parse::<usize>().ok())
            .filter(|&n| n > 0)
            .unwrap_or(5)
    } else {
        64
    };
    let default_workers = state.effective_default_workers();

    let agents = state.storage.list_agents().unwrap_or_default();
    let report_counts = state.storage.action_report_counts().unwrap_or_default();
    let recent_reports = state
        .storage
        .list_action_reports(None, None, None, 6)
        .unwrap_or_default();

    let (f_total, sev_counts) = state
        .storage
        .findings_summary_counts(None)
        .unwrap_or_default();
    let open_f = state.storage.findings_open_count(None).unwrap_or(0);
    let crit = sev_counts.get("critical").copied().unwrap_or(0);
    let high = sev_counts.get("high").copied().unwrap_or(0);
    let med = sev_counts.get("medium").copied().unwrap_or(0);
    let low = sev_counts.get("low").copied().unwrap_or(0);
    let info = sev_counts.get("info").copied().unwrap_or(0);

    let tokens = state.storage.token_totals().ok();
    let in_tok = tokens.as_ref().map(|t| t.input_tokens).unwrap_or(0);
    let out_tok = tokens.as_ref().map(|t| t.output_tokens).unwrap_or(0);
    let cache_tok = tokens.as_ref().map(|t| t.cache_read_tokens).unwrap_or(0);
    let cache_denom = in_tok.max(cache_tok);
    let cache_hit_pct = if cache_denom > 0 {
        ((cache_tok as f64 / cache_denom as f64) * 1000.0).round() / 10.0
    } else {
        0.0
    };
    let eff = state.engine.token_efficiency_stats();
    let prompt_cache_enabled = state.get_bool_setting("prompt_cache_enabled", true);
    let today_tokens = state.storage.today_total_tokens().unwrap_or(0);
    let scripts = state.storage.list_custom_tools().unwrap_or_default();
    let total_script_uses: i64 = scripts.iter().map(|s| s.use_count).sum();
    let enabled_scripts = scripts.iter().filter(|s| s.enabled).count();
    let pending_evo = state
        .storage
        .list_evolution_proposals(Some("pending"), 200)
        .map(|v| v.len())
        .unwrap_or(0);

    json!({
        "assets": {
            "total": counts.total,
            "by_category": counts.by_category,
            "by_triage": counts.by_triage,
            "taxonomy": taxonomy,
        },
        "tasks": {
            "total": tasks.len(),
            "running": running,
            "queued": queued,
            "paused": paused,
            "completed": completed,
            "stopped": stopped,
            "failed": failed,
            "timeout": timeout,
            "concurrency_limit": conc_limit,
            "default_workers": default_workers,
            "findings_by_task": findings_by_task,
            "active": active_tasks,
            "recent": tasks.into_iter().take(50).collect::<Vec<_>>(),
        },
        "agents": agents,
        "reports": {
            "total": report_counts.total,
            "unread": report_counts.unread,
            "read": report_counts.read,
            "archived": report_counts.archived,
            "recent": recent_reports,
        },
        "findings": {
            "total": f_total,
            "open": open_f,
            "critical": crit,
            "high": high,
            "medium": med,
            "low": low,
            "info": info,
        },
        "tokens": {
            "input_tokens": in_tok,
            "output_tokens": out_tok,
            "cache_read_tokens": cache_tok,
            "today_tokens": today_tokens,
        },
        "token_efficiency": {
            "prompt_cache_enabled": prompt_cache_enabled,
            "cache_hit_pct": cache_hit_pct,
            "planner_skips": eff.planner_skips,
            "tool_dedup_hits": eff.tool_dedup_hits,
            "intent_dedups": eff.intent_dedups,
            "chars_distilled": eff.chars_distilled,
            "context_folds": eff.context_folds,
            "est_tokens_saved": eff.est_tokens_saved,
        },
        "scripts": {
            "total": scripts.len(),
            "enabled": enabled_scripts,
            "total_uses": total_script_uses,
        },
        "evolution": {
            "pending_count": pending_evo,
            "radar": state.storage.evolution_radar_summary().unwrap_or_default(),
        },
        "funnel": state.storage.funnel_stats(None).unwrap_or_default(),
        "sandbox": state.engine.sandbox_stats(),
        "llm_configured": state.engine.has_provider(),
    })
}

#[derive(Deserialize)]
pub struct DispatchReq {
    #[serde(default)]
    pub title: String,
    pub goal: String,
    #[serde(default)]
    pub description: String,
    pub agent_key: Option<String>,
    #[serde(default)]
    pub asset_ids: Vec<i64>,
    pub category: Option<String>,
    #[serde(default = "default_true")]
    pub only_unprocessed: bool,
    #[serde(default)]
    pub collection_ids: Vec<i64>,
    pub max_workers: Option<usize>,
    #[serde(default)]
    pub timeout_seconds: i64,
}

fn default_true() -> bool {
    true
}

pub async fn dispatch_mission(
    State(state): State<AppState>,
    Json(req): Json<DispatchReq>,
) -> impl IntoResponse {
    let goal = req.goal.trim();
    if goal.is_empty() {
        return err_resp(StatusCode::BAD_REQUEST, "任务目标不能为空");
    }
    let title = if req.title.trim().is_empty() {
        truncate_utf8(goal, 48).to_string()
    } else {
        req.title.trim().to_string()
    };

    let agent_key = req
        .agent_key
        .as_deref()
        .map(str::trim)
        .filter(|s| !s.is_empty())
        .unwrap_or("worker")
        .to_string();
    if state
        .storage
        .get_agent(&agent_key)
        .ok()
        .flatten()
        .is_none()
        && agent_key != "worker"
    {
        return err_resp(
            StatusCode::BAD_REQUEST,
            format!("未知的 Agent: {agent_key}"),
        );
    }

    let mut asset_ids = req.asset_ids.clone();
    if asset_ids.is_empty()
        && let Some(ref cat_raw) = req.category
        && !cat_raw.trim().is_empty()
    {
        let cat = match AssetCategory::parse_str(cat_raw) {
            Ok(c) => c,
            Err(e) => return err_resp(StatusCode::BAD_REQUEST, e),
        };
        asset_ids = state
            .storage
            .list_asset_ids_by_category(cat, req.only_unprocessed, 300)
            .unwrap_or_default();
        if asset_ids.is_empty() && req.only_unprocessed {
            asset_ids = state
                .storage
                .list_asset_ids_by_category(cat, false, 300)
                .unwrap_or_default();
        }
    }

    let max_workers = req
        .max_workers
        .filter(|&w| w > 0)
        .unwrap_or_else(|| state.effective_default_workers())
        .clamp(1, 64);
    match state.storage.create_task_full(
        &title,
        goal,
        req.description.trim(),
        max_workers,
        &req.collection_ids,
        &asset_ids,
        req.timeout_seconds,
        &agent_key,
    ) {
        Ok(task) => {
            let _ = state.engine.start_task(task.id).await;
            state.invalidate_summary_cache();
            (
                StatusCode::CREATED,
                Json(json!({
                    "task": task,
                    "attached_assets": asset_ids.len(),
                })),
            )
                .into_response()
        }
        Err(e) => err_resp(StatusCode::BAD_REQUEST, e),
    }
}

pub async fn agent_capabilities(State(state): State<AppState>) -> impl IntoResponse {
    let scripts = state.storage.list_custom_tools().unwrap_or_default();
    let skills = load_skills(&state.cfg.skill_dir);
    let mcp_servers: Vec<_> = state
        .storage
        .list_mcp_servers()
        .unwrap_or_default()
        .into_iter()
        .map(|mut s| {
            s.headers_json = safeguard_storage::llm::mask_secret_headers_json(&s.headers_json);
            s
        })
        .collect();
    let llm_profiles = state
        .storage
        .list_llm_profiles(false)
        .unwrap_or_default()
        .into_iter()
        .map(|p| {
            json!({
                "id": p.id,
                "name": p.name,
                "model": p.model,
                "is_default": p.is_default,
            })
        })
        .collect::<Vec<_>>();

    Json(json!({
        "groups": capability_groups_catalog(),
        "scripts": scripts,
        "skills": skills,
        "mcp_servers": mcp_servers,
        "llm_profiles": llm_profiles,
    }))
}

fn agent_to_api_json(a: &AgentRecord, conv_count: usize) -> Value {
    json!({
        "key": a.key,
        "name": a.name,
        "title": a.name,
        "role": a.role,
        "description": a.description,
        "default_description": a.description,
        "avatar": a.avatar,
        "color": a.color,
        "is_builtin": a.is_builtin,
        "enabled": a.enabled,
        "has_override": !a.system_prompt.trim().is_empty(),
        "system_prompt": a.system_prompt,
        "wrapup_prompt": a.wrapup_prompt,
        "tool_groups": a.tool_groups,
        "tools": a.tools,
        "scripts": a.scripts,
        "skills": a.skills,
        "mcp_servers": a.mcp_servers,
        "llm_profile_id": a.llm_profile_id,
        "max_turns": a.max_turns,
        "timeout_seconds": a.timeout_seconds,
        "config": a.config,
        "conversation_count": conv_count,
        "created_at": a.created_at,
        "updated_at": a.updated_at,
    })
}

pub async fn list_agents_full(State(state): State<AppState>) -> impl IntoResponse {
    let agents = match state.storage.list_agents() {
        Ok(list) => list,
        Err(e) => return err_resp(StatusCode::INTERNAL_SERVER_ERROR, e),
    };
    let convs = state.storage.list_conversations().unwrap_or_default();
    let mut conv_counts: HashMap<String, usize> = HashMap::new();
    for c in convs {
        *conv_counts.entry(c.agent_key).or_insert(0) += 1;
    }
    let items: Vec<Value> = agents
        .iter()
        .map(|a| {
            let cnt = conv_counts.get(&a.key).copied().unwrap_or(0);
            agent_to_api_json(a, cnt)
        })
        .collect();
    Json(json!({ "items": items })).into_response()
}

pub async fn get_agent_detail(
    State(state): State<AppState>,
    Path(key): Path<String>,
) -> impl IntoResponse {
    match state.storage.get_agent(&key) {
        Ok(Some(a)) => Json(agent_to_api_json(&a, 0)).into_response(),
        Ok(None) => err_resp(StatusCode::NOT_FOUND, "agent not found"),
        Err(e) => err_resp(StatusCode::INTERNAL_SERVER_ERROR, e),
    }
}

pub async fn create_agent(
    State(state): State<AppState>,
    Json(req): Json<SaveAgentInput>,
) -> impl IntoResponse {
    match state.storage.save_agent(&req) {
        Ok(a) => {
            state.invalidate_summary_cache();
            (StatusCode::CREATED, Json(agent_to_api_json(&a, 0))).into_response()
        }
        Err(e) => err_resp(StatusCode::BAD_REQUEST, e),
    }
}

pub async fn update_agent(
    State(state): State<AppState>,
    Path(key): Path<String>,
    Json(mut req): Json<SaveAgentInput>,
) -> impl IntoResponse {
    req.key = key;
    match state.storage.save_agent(&req) {
        Ok(a) => {
            state.invalidate_summary_cache();
            Json(agent_to_api_json(&a, 0)).into_response()
        }
        Err(e) => err_resp(StatusCode::BAD_REQUEST, e),
    }
}

pub async fn delete_agent(
    State(state): State<AppState>,
    Path(key): Path<String>,
) -> impl IntoResponse {
    match state.storage.delete_agent(&key) {
        Ok(true) => {
            state.invalidate_summary_cache();
            Json(json!({ "deleted": true })).into_response()
        }
        Ok(false) => err_resp(StatusCode::NOT_FOUND, "agent not found"),
        Err(e) => err_resp(StatusCode::BAD_REQUEST, e),
    }
}

#[derive(Deserialize)]
pub struct BuilderChatMsg {
    pub role: String,
    pub content: String,
}

#[derive(Deserialize)]
pub struct BuilderChatReq {
    pub messages: Vec<BuilderChatMsg>,
    pub draft: Option<Value>,
}

pub async fn builder_chat(
    State(state): State<AppState>,
    Json(req): Json<BuilderChatReq>,
) -> impl IntoResponse {
    let last_user = req
        .messages
        .iter()
        .rev()
        .find(|m| m.role == "user")
        .map(|m| m.content.trim().to_string())
        .unwrap_or_default();
    if last_user.is_empty() {
        return err_resp(StatusCode::BAD_REQUEST, "请先描述你想创建的 Agent 职责和目标");
    }

    let scripts = state.storage.list_custom_tools().unwrap_or_default();
    let skills = load_skills(&state.cfg.skill_dir);
    let mcp_servers = state.storage.list_mcp_servers().unwrap_or_default();

    if let Some(prov) = state.engine.provider() {
        let catalog = json!({
            "tool_groups": capability_groups_catalog(),
            "scripts": scripts.iter().map(|s| json!({"key": s.key, "name": s.name, "category": s.category})).collect::<Vec<_>>(),
            "skills": skills.iter().map(|s| json!({"name": s.name, "description": s.description})).collect::<Vec<_>>(),
            "mcp_servers": mcp_servers.iter().map(|m| m.name.clone()).collect::<Vec<_>>(),
        });
        let sys = format!(
            "你是 Safeguard 的「Agent 架构师」。通过多轮对话帮用户按可插拔能力组合打造专属 Agent。\n\
             可用能力目录：{catalog}\n\
             严格只返回 JSON 对象：\n\
             {{\"reply\":\"对用户说的人话回复与确认\",\"ready\":true,\"draft\":{{\"key\":\"snake_case英文标识\",\"name\":\"中文名称\",\"role\":\"specialist|dispatcher|reporter|worker\",\"description\":\"一句话职责\",\"avatar\":\"bot|compass|shield|terminal|radar|database|cpu|file-text\",\"color\":\"cyan|emerald|indigo|amber|rose|violet\",\"system_prompt\":\"清晰的中文系统提示词（要求优先复用脚本库）\",\"wrapup_prompt\":\"简短收尾要求\",\"tool_groups\":[\"...\"],\"scripts\":[\"...\"],\"skills\":[\"...\"],\"mcp_servers\":[\"*\"],\"max_turns\":20,\"timeout_seconds\":300}}}}\n\
             注意：tool_groups/scripts/skills 必须只从上面目录里选真实存在的 key。"
        );
        let mut msgs: Vec<Message> = req
            .messages
            .iter()
            .map(|m| {
                if m.role == "assistant" {
                    Message::assistant_text(&m.content)
                } else {
                    Message::user(&m.content)
                }
            })
            .collect();
        if let Some(ref d) = req.draft {
            msgs.push(Message::user(format!("当前草稿状态：{d}")));
        }
        let llm_req = LlmRequest {
            system: sys,
            messages: msgs,
            tools: Vec::new(),
            max_tokens: Some(1500),
            session_id: Some("agent-builder".into()),
        };
        if let Ok(resp) = prov.complete(&llm_req).await
            && let Some(parsed) = extract_json_object(&resp.message.text())
            && parsed.get("draft").is_some()
        {
            let reply = parsed
                .get("reply")
                .and_then(|v| v.as_str())
                .unwrap_or("已为你生成可插拔 Agent 蓝图。")
                .to_string();
            let ready = parsed
                .get("ready")
                .and_then(|v| v.as_bool())
                .unwrap_or(true);
            return Json(json!({
                "reply": reply,
                "ready": ready,
                "draft": parsed["draft"],
            }))
            .into_response();
        }
    }

    // Smart deterministic fallback when LLM is not configured or unparseable
    let lower = last_user.to_ascii_lowercase();
    let mut groups: Vec<&str> = vec!["assets", "scripts", "skills"];
    let mut rec_scripts: Vec<String> = Vec::new();
    let mut rec_skills: Vec<String> = Vec::new();
    let mut name = "专项安全分析 Agent".to_string();
    let mut key = "custom_specialist".to_string();
    let mut avatar = "bot";
    let mut color = "cyan";
    let mut role = "specialist";

    if lower.contains("api") || lower.contains("接口") || lower.contains("swagger") {
        key = "api_auditor".into();
        name = "API 专项猎手".into();
        avatar = "radar";
        color = "indigo";
        groups.extend(["web", "traffic", "explore_work"]);
        rec_scripts.push("api_spec_probe".into());
        if skills.iter().any(|s| s.name == "api-recon") {
            rec_skills.push("api-recon".into());
        }
    } else if lower.contains("iot") || lower.contains("mqtt") || lower.contains("硬件") || lower.contains("设备") {
        key = "iot_scanner".into();
        name = "IoT 与协议探测手".into();
        avatar = "cpu";
        color = "amber";
        groups.extend(["web", "shell", "explore_work"]);
        rec_scripts.push("port_banner_batch".into());
        for sk in ["iot-protocols", "mqtt-iov"] {
            if skills.iter().any(|s| s.name == sk) {
                rec_skills.push(sk.into());
            }
        }
    } else if lower.contains("数据库") || lower.contains("redis") || lower.contains("mysql") || lower.contains("端口") {
        key = "db_infra_guard".into();
        name = "数据与运维面审计手".into();
        avatar = "database";
        color = "emerald";
        groups.extend(["web", "shell", "explore_work"]);
        rec_scripts.push("port_banner_batch".into());
        rec_scripts.push("tls_cert_inspect".into());
    } else if lower.contains("报告") || lower.contains("简报") || lower.contains("总结") || lower.contains("人话") {
        key = "plain_briefer".into();
        name = "人话成果简报官".into();
        avatar = "file-text";
        color = "rose";
        role = "reporter";
        groups.extend(["report", "traffic"]);
    } else {
        groups.extend(["web", "shell", "explore_work", "report"]);
        rec_scripts.push("http_fingerprint".into());
    }

    groups.sort_unstable();
    groups.dedup();
    let ts_suffix = Storage::now_ts() % 1000;
    if state.storage.get_agent(&key).ok().flatten().is_some() {
        key = format!("{key}_{ts_suffix}");
    }

    let draft = json!({
        "key": key,
        "name": name,
        "role": role,
        "description": format!("根据你的需求定制：{last_user}"),
        "avatar": avatar,
        "color": color,
        "system_prompt": format!(
            "你专注于以下目标：{last_user}\n\
             执行前优先查询 list_scripts 复用脚本库中的现成脚本；新摸索出的高效探测流程请调用 save_reusable_script 沉淀。\n\
             完成后用大白话写清楚：这是什么、能做什么、怎么用。"
        ),
        "wrapup_prompt": "汇总已验证事实，确保不留孤儿进程并生成精炼人话结论。",
        "tool_groups": groups,
        "scripts": rec_scripts,
        "skills": rec_skills,
        "mcp_servers": ["*"],
        "max_turns": 20,
        "timeout_seconds": 300,
    });

    Json(json!({
        "reply": format!("已根据你的需求组装了「{name}」蓝图，右侧已自动勾好对应的能力组与复用脚本。你可以直接微调右侧配置，或告诉我还要增减哪些能力；确认无误点「创建并启用」即可开用。"),
        "ready": true,
        "draft": draft,
    }))
    .into_response()
}

// ---------- Reports ----------

#[derive(Deserialize, Default)]
pub struct ReportQuery {
    pub status: Option<String>,
    pub risk_level: Option<String>,
    pub task_id: Option<i64>,
    pub limit: Option<usize>,
}

pub async fn list_reports(
    State(state): State<AppState>,
    Query(q): Query<ReportQuery>,
) -> impl IntoResponse {
    match state.storage.list_action_reports(
        q.status.as_deref(),
        q.risk_level.as_deref(),
        q.task_id,
        q.limit.unwrap_or(50),
    ) {
        Ok(items) => {
            let counts = state.storage.action_report_counts().unwrap_or_default();
            Json(json!({ "items": items, "counts": counts })).into_response()
        }
        Err(e) => err_resp(StatusCode::INTERNAL_SERVER_ERROR, e),
    }
}

pub async fn get_report(
    State(state): State<AppState>,
    Path(id): Path<i64>,
) -> impl IntoResponse {
    match state.storage.get_action_report(id) {
        Ok(Some(r)) => Json(r).into_response(),
        Ok(None) => err_resp(StatusCode::NOT_FOUND, "report not found"),
        Err(e) => err_resp(StatusCode::INTERNAL_SERVER_ERROR, e),
    }
}

#[derive(Deserialize, Default)]
pub struct GenerateReportReq {
    pub task_id: Option<i64>,
    #[serde(default)]
    pub asset_ids: Vec<i64>,
    pub title: Option<String>,
    #[serde(default)]
    pub retest_candidates: bool,
    pub max_retests: Option<usize>,
}

pub async fn generate_report(
    State(state): State<AppState>,
    Json(req): Json<GenerateReportReq>,
) -> impl IntoResponse {
    let prov = req
        .task_id
        .and_then(|tid| state.engine.provider_for_task(tid))
        .or_else(|| state.engine.provider());
    if req.retest_candidates
        && let Some(ref p) = prov
    {
        let (proxy_addr, ca_pem) = state.engine.proxy_settings();
        let _ = safeguard_agent::retester::retest_top_candidates_for_report(
            state.storage.clone(),
            state.guard.clone(),
            state.engine.processes(),
            state.http_client.clone(),
            p.clone(),
            req.task_id,
            req.max_retests.unwrap_or(5).clamp(1, 8),
            proxy_addr,
            ca_pem,
            state.engine.skill_dir().clone(),
            state.engine.data_dir().clone(),
        )
        .await;
    }
    let aids = (!req.asset_ids.is_empty()).then_some(req.asset_ids.as_slice());
    match generate_plain_report(
        &state.storage,
        prov.as_ref(),
        req.task_id,
        aids,
        req.title.as_deref(),
    )
    .await
    {
        Ok(rpt) => {
            state.invalidate_summary_cache();
            let _ = state.events.send(ServerEvent::ReportGenerated {
                report_id: rpt.id,
                task_id: rpt.task_id,
                title: rpt.title.clone(),
                ts: Storage::now_ts(),
            });
            (StatusCode::CREATED, Json(rpt)).into_response()
        }
        Err(e) => err_resp(StatusCode::BAD_REQUEST, e),
    }
}

pub async fn start_generate_report(
    State(state): State<AppState>,
    Json(req): Json<GenerateReportReq>,
) -> impl IntoResponse {
    let spec = crate::jobs::ReportJobSpec {
        task_id: req.task_id,
        asset_ids: req.asset_ids,
        title: req.title,
        retest_candidates: req.retest_candidates,
        max_retests: req.max_retests,
    };
    let (started, job) = state.report_jobs.start(state.clone(), spec);
    (
        StatusCode::ACCEPTED,
        Json(json!({ "started": started, "job": job })),
    )
}

pub async fn get_generate_report_job(
    State(state): State<AppState>,
    Path(job_id): Path<String>,
) -> impl IntoResponse {
    match state.report_jobs.get(&job_id) {
        Some(job) => Json(job).into_response(),
        None => err_resp(StatusCode::NOT_FOUND, "report job not found"),
    }
}

#[derive(Deserialize)]
pub struct PatchReportReq {
    pub status: String,
}

pub async fn patch_report(
    State(state): State<AppState>,
    Path(id): Path<i64>,
    Json(req): Json<PatchReportReq>,
) -> impl IntoResponse {
    match state.storage.update_action_report_status(id, &req.status) {
        Ok(Some(r)) => {
            state.invalidate_summary_cache();
            Json(r).into_response()
        }
        Ok(None) => err_resp(StatusCode::NOT_FOUND, "report not found"),
        Err(e) => err_resp(StatusCode::BAD_REQUEST, e),
    }
}

pub async fn sync_report(
    State(state): State<AppState>,
    Path(id): Path<i64>,
) -> impl IntoResponse {
    match state.storage.sync_action_report_now(id, None) {
        Ok(Some(rpt)) => {
            let final_rpt = safeguard_agent::plain_report::refresh_action_report_markdown(
                &state.storage,
                rpt.id,
            )
            .ok()
            .flatten()
            .unwrap_or(rpt);
            state.invalidate_summary_cache();
            let _ = state.events.send(ServerEvent::ReportGenerated {
                report_id: final_rpt.id,
                task_id: final_rpt.task_id,
                title: final_rpt.title.clone(),
                ts: Storage::now_ts(),
            });
            Json(final_rpt).into_response()
        }
        Ok(None) => err_resp(StatusCode::NOT_FOUND, "report not found"),
        Err(e) => err_resp(StatusCode::INTERNAL_SERVER_ERROR, e),
    }
}

pub async fn delete_report(
    State(state): State<AppState>,
    Path(id): Path<i64>,
) -> impl IntoResponse {
    match state.storage.delete_action_report(id) {
        Ok(true) => {
            state.invalidate_summary_cache();
            Json(json!({ "deleted": true })).into_response()
        }
        Ok(false) => err_resp(StatusCode::NOT_FOUND, "report not found"),
        Err(e) => err_resp(StatusCode::INTERNAL_SERVER_ERROR, e),
    }
}

// ---------- Self-Evolution ----------

#[derive(Deserialize, Default)]
pub struct EvolutionQuery {
    pub status: Option<String>,
    pub limit: Option<usize>,
}

pub async fn list_evolution_proposals(
    State(state): State<AppState>,
    Query(q): Query<EvolutionQuery>,
) -> impl IntoResponse {
    match state
        .storage
        .list_evolution_proposals(q.status.as_deref(), q.limit.unwrap_or(50))
    {
        Ok(items) => Json(json!({ "items": items })).into_response(),
        Err(e) => err_resp(StatusCode::INTERNAL_SERVER_ERROR, e),
    }
}

#[derive(Deserialize, Default)]
pub struct AnalyzeEvoReq {
    pub task_id: Option<i64>,
}

pub async fn trigger_evolution_analyze(
    State(state): State<AppState>,
    Json(req): Json<AnalyzeEvoReq>,
) -> impl IntoResponse {
    let prov = state.engine.provider();
    match analyze_and_propose_report(
        &state.storage,
        &state.cfg.skill_dir,
        prov.as_ref(),
        req.task_id,
    )
    .await
    {
        Ok(rep) => {
            if !rep.created.is_empty() {
                let _ = state.events.send(ServerEvent::EvolutionProposed {
                    count: rep.created.len(),
                    ts: Storage::now_ts(),
                });
            }
            Json(json!({ "created": rep.created, "warning": rep.llm_error })).into_response()
        }
        Err(e) => err_resp(StatusCode::INTERNAL_SERVER_ERROR, e),
    }
}

pub async fn apply_evolution(
    State(state): State<AppState>,
    Path(id): Path<i64>,
) -> impl IntoResponse {
    match apply_evolution_proposal(&state.storage, &state.cfg.skill_dir, id) {
        Ok(prop) => {
            state.invalidate_summary_cache();
            Json(prop).into_response()
        }
        Err(e) => err_resp(StatusCode::BAD_REQUEST, e),
    }
}

pub async fn reject_evolution(
    State(state): State<AppState>,
    Path(id): Path<i64>,
) -> impl IntoResponse {
    match state.storage.mark_evolution_proposal_status(id, "rejected") {
        Ok(Some(prop)) => {
            let _ = state.storage.sync_signals_for_proposal(id, "open");
            state.invalidate_summary_cache();
            Json(prop).into_response()
        }
        Ok(None) => err_resp(StatusCode::NOT_FOUND, "proposal not found"),
        Err(e) => err_resp(StatusCode::BAD_REQUEST, e),
    }
}
