use axum::Json;
use axum::extract::{Path, Query, State};
use safeguard_agent::evolution::{
    apply_evolution_proposals_batch, propose_from_signal, run_evolution_hygiene,
};
use safeguard_core::skills::normalize_domain;
use safeguard_storage::funnel::SaveVerifierInput;
use safeguard_verifier::{CandidateContext, parse_and_validate_yaml_verifier};
use serde::Deserialize;
use serde_json::{Value, json};

use crate::routes::ApiError;
use crate::state::AppState;
use crate::sweeper::SweepOptions;

#[derive(Deserialize)]
pub struct FunnelQuery {
    pub task_id: Option<i64>,
    pub stage: Option<String>,
    pub liveness: Option<String>,
    pub domain: Option<String>,
    pub limit: Option<usize>,
}

pub async fn get_funnel_stats(
    State(state): State<AppState>,
    Query(q): Query<FunnelQuery>,
) -> Result<Json<Value>, ApiError> {
    let stats = state.storage.funnel_stats(q.task_id)?;
    Ok(Json(serde_json::to_value(stats).unwrap_or_else(|_| json!({}))))
}

pub async fn list_funnel_findings(
    State(state): State<AppState>,
    Query(q): Query<FunnelQuery>,
) -> Result<Json<Value>, ApiError> {
    let items = state.storage.list_findings_filtered(
        q.task_id,
        q.stage.as_deref(),
        q.liveness.as_deref(),
        q.domain.as_deref(),
        q.limit.unwrap_or(100),
    )?;
    Ok(Json(json!({ "findings": items })))
}

#[derive(Deserialize, Default)]
pub struct VerifyFindingReq {
    pub verifier_id: Option<String>,
}

pub async fn verify_finding_now(
    State(state): State<AppState>,
    Path(id): Path<i64>,
    body: Option<Json<VerifyFindingReq>>,
) -> Result<Json<Value>, ApiError> {
    let vid = body.and_then(|b| b.0.verifier_id);
    let (finding, outcome) = state
        .engine
        .verifier()
        .verify_finding_now(id, vid.as_deref())
        .await
        .map_err(ApiError::bad_request)?;
    Ok(Json(json!({
        "finding": finding,
        "outcome": outcome,
    })))
}

// ── Verifiers (Domain Packs) ──────────────────────────────────────────────

#[derive(Deserialize)]
pub struct VerifierListQuery {
    pub domain: Option<String>,
    pub enabled_only: Option<bool>,
}

pub async fn list_verifiers(
    State(state): State<AppState>,
    Query(q): Query<VerifierListQuery>,
) -> Result<Json<Value>, ApiError> {
    let items = state
        .storage
        .list_verifiers(q.domain.as_deref(), q.enabled_only.unwrap_or(false))?;
    Ok(Json(json!({ "verifiers": items })))
}

#[derive(Deserialize)]
pub struct SaveVerifierReq {
    pub id: Option<String>,
    pub name: Option<String>,
    pub domain: Option<String>,
    pub description: Option<String>,
    #[serde(default = "default_true")]
    pub enabled: bool,
    pub yaml_body: String,
}

fn default_true() -> bool {
    true
}

pub async fn save_verifier(
    State(state): State<AppState>,
    Json(req): Json<SaveVerifierReq>,
) -> Result<Json<Value>, ApiError> {
    let spec = parse_and_validate_yaml_verifier(&req.yaml_body).map_err(ApiError::bad_request)?;
    let id = req
        .id
        .as_deref()
        .map(str::trim)
        .filter(|s| !s.is_empty())
        .unwrap_or(&spec.id)
        .to_string();
    let name = req
        .name
        .as_deref()
        .map(str::trim)
        .filter(|s| !s.is_empty())
        .unwrap_or(&spec.name)
        .to_string();
    let domain = req
        .domain
        .as_deref()
        .filter(|s| !s.trim().is_empty())
        .map(normalize_domain)
        .unwrap_or_else(|| normalize_domain(&spec.domain))
        .to_string();
    let description = req
        .description
        .as_deref()
        .map(str::trim)
        .filter(|s| !s.is_empty())
        .unwrap_or(&spec.description)
        .to_string();

    let saved = state.storage.upsert_verifier(&SaveVerifierInput {
        id,
        name,
        domain,
        description,
        kind: "yaml".into(),
        enabled: req.enabled,
        yaml_body: req.yaml_body,
        source: "custom".into(),
    })?;
    Ok(Json(json!({ "verifier": saved })))
}

#[derive(Deserialize)]
pub struct ToggleVerifierReq {
    pub enabled: bool,
}

pub async fn toggle_verifier(
    State(state): State<AppState>,
    Path(id): Path<String>,
    Json(req): Json<ToggleVerifierReq>,
) -> Result<Json<Value>, ApiError> {
    let ok = state.storage.toggle_verifier(&id, req.enabled)?;
    if !ok {
        return Err(ApiError::not_found("verifier not found"));
    }
    Ok(Json(json!({ "ok": true, "id": id, "enabled": req.enabled })))
}

pub async fn delete_verifier(
    State(state): State<AppState>,
    Path(id): Path<String>,
) -> Result<Json<Value>, ApiError> {
    let ok = state
        .storage
        .delete_verifier(&id)
        .map_err(|e| ApiError::bad_request(e.to_string()))?;
    if !ok {
        return Err(ApiError::not_found("verifier not found"));
    }
    Ok(Json(json!({ "ok": true })))
}

#[derive(Deserialize)]
pub struct TestVerifierReq {
    pub verifier_id: Option<String>,
    pub yaml_body: Option<String>,
    pub secret: Option<String>,
    pub base_url: Option<String>,
    pub domain: Option<String>,
    pub vuln_type: Option<String>,
}

pub async fn test_verifier(
    State(state): State<AppState>,
    Json(req): Json<TestVerifierReq>,
) -> Result<Json<Value>, ApiError> {
    let target_host = req
        .base_url
        .as_deref()
        .and_then(|u| reqwest::Url::parse(u).ok())
        .and_then(|u| u.host_str().map(String::from));
    let target_port = req
        .base_url
        .as_deref()
        .and_then(|u| reqwest::Url::parse(u).ok())
        .and_then(|u| u.port_or_known_default());
    let vuln_type = req.vuln_type.unwrap_or_else(|| "api_key_leak".into());
    let raw_text = format!(
        "{} {} {}",
        vuln_type,
        req.base_url.as_deref().unwrap_or(""),
        req.secret.as_deref().unwrap_or("")
    );
    let ctx = CandidateContext {
        finding_id: 0,
        task_id: None,
        asset_id: None,
        domain: req
            .domain
            .as_deref()
            .map(normalize_domain)
            .unwrap_or("general")
            .to_string(),
        vuln_type,
        title: "interactive verifier test".into(),
        summary: String::new(),
        secret: req.secret,
        secret_kind: None,
        base_url: req.base_url,
        target_host,
        target_port,
        raw_text,
    };
    let outcome = state
        .engine
        .verifier()
        .run_adhoc(req.verifier_id.as_deref(), req.yaml_body.as_deref(), &ctx)
        .await
        .map_err(ApiError::bad_request)?;
    Ok(Json(json!({ "outcome": outcome })))
}

// ── Evolution Radar & In-Loop Signals ────────────────────────────────────

pub async fn get_evolution_radar(
    State(state): State<AppState>,
) -> Result<Json<Value>, ApiError> {
    let summary = state.storage.evolution_radar_summary()?;
    Ok(Json(serde_json::to_value(summary).unwrap_or_else(|_| json!({}))))
}

#[derive(Deserialize)]
pub struct SignalListQuery {
    pub domain: Option<String>,
    pub status: Option<String>,
    pub limit: Option<usize>,
}

pub async fn list_evolution_signals(
    State(state): State<AppState>,
    Query(q): Query<SignalListQuery>,
) -> Result<Json<Value>, ApiError> {
    let items = state.storage.list_evolution_signals(
        q.domain.as_deref(),
        q.status.as_deref(),
        q.limit.unwrap_or(50),
    )?;
    Ok(Json(json!({ "signals": items })))
}

#[derive(Deserialize)]
pub struct UpdateSignalStatusReq {
    pub status: String,
    pub linked_proposal_id: Option<i64>,
}

pub async fn update_evolution_signal_status(
    State(state): State<AppState>,
    Path(id): Path<i64>,
    Json(req): Json<UpdateSignalStatusReq>,
) -> Result<Json<Value>, ApiError> {
    let ok = state
        .storage
        .update_evolution_signal_status(id, &req.status, req.linked_proposal_id)
        .map_err(|e| ApiError::bad_request(e.to_string()))?;
    if !ok {
        return Err(ApiError::not_found("evolution signal not found"));
    }
    Ok(Json(json!({ "ok": true, "id": id, "status": req.status })))
}

pub async fn propose_from_evolution_signal(
    State(state): State<AppState>,
    Path(id): Path<i64>,
) -> Result<Json<Value>, ApiError> {
    let provider = state.engine.provider_for_task(0);
    let (proposal, signal) = propose_from_signal(
        &state.storage,
        &state.cfg.skill_dir,
        provider.as_ref(),
        id,
    )
    .await
    .map_err(ApiError::bad_request)?;
    state.invalidate_summary_cache();
    Ok(Json(json!({
        "proposal": proposal,
        "signal": signal,
    })))
}

#[derive(Deserialize, Default)]
pub struct BatchApplyProposalsReq {
    #[serde(default)]
    pub ids: Vec<i64>,
    #[serde(default)]
    pub all_pending: bool,
}

pub async fn apply_evolution_batch(
    State(state): State<AppState>,
    body: Option<Json<BatchApplyProposalsReq>>,
) -> Result<Json<Value>, ApiError> {
    let req = body.map(|b| b.0).unwrap_or_default();
    let res = apply_evolution_proposals_batch(
        &state.storage,
        &state.cfg.skill_dir,
        &req.ids,
        req.all_pending || req.ids.is_empty(),
    );
    state.invalidate_summary_cache();
    Ok(Json(serde_json::to_value(res).unwrap_or_else(|_| json!({}))))
}

pub async fn trigger_evolution_hygiene(
    State(state): State<AppState>,
) -> Result<Json<Value>, ApiError> {
    let report = run_evolution_hygiene(&state.storage, &state.cfg.skill_dir)
        .map_err(ApiError::internal)?;
    let job_status = state
        .evo_job
        .record_hygiene_result(&state.storage, &report);
    state.invalidate_summary_cache();
    Ok(Json(json!({
        "noisy_signals_pruned": report.noisy_signals_pruned,
        "bloat_proposals_created": report.bloat_proposals_created,
        "skills_total": report.skills_total,
        "hollow_skills_detected": report.hollow_skills_detected,
        "zombie_scripts_detected": report.zombie_scripts_detected,
        "job_status": job_status,
    })))
}

#[derive(Deserialize, Default)]
pub struct StartAnalyzeReq {
    pub task_id: Option<i64>,
}

pub async fn start_evolution_analyze(
    State(state): State<AppState>,
    body: Option<Json<StartAnalyzeReq>>,
) -> Result<Json<Value>, ApiError> {
    let task_id = body.and_then(|b| b.0.task_id);
    let (started, status) = state.evo_job.spawn_analyze(state.clone(), task_id);
    Ok(Json(json!({
        "started": started,
        "status": status,
    })))
}

pub async fn get_evolution_analyze_status(
    State(state): State<AppState>,
) -> Result<Json<Value>, ApiError> {
    let status = state.evo_job.snapshot();
    Ok(Json(serde_json::to_value(status).unwrap_or_else(|_| json!({}))))
}

// ── Automatic Legacy Sweep Controls ──────────────────────────────────────

pub async fn start_funnel_sweep(
    State(state): State<AppState>,
    body: Option<Json<SweepOptions>>,
) -> Result<Json<Value>, ApiError> {
    let opts = body.map(|b| b.0).unwrap_or_default();
    let (started, status) = state.sweeper.spawn_sweep(state.clone(), opts);
    Ok(Json(json!({
        "started": started,
        "status": status,
    })))
}

pub async fn get_funnel_sweep_status(
    State(state): State<AppState>,
) -> Result<Json<Value>, ApiError> {
    let status = state.sweeper.snapshot();
    Ok(Json(serde_json::to_value(status).unwrap_or_else(|_| json!({}))))
}

pub async fn stop_funnel_sweep(
    State(state): State<AppState>,
) -> Result<Json<Value>, ApiError> {
    let stopped = state.sweeper.request_stop();
    Ok(Json(json!({
        "stop_requested": stopped,
        "status": state.sweeper.snapshot(),
    })))
}
