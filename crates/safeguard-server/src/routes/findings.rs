use axum::Json;
use axum::extract::{Path, Query, State};
use axum::http::{StatusCode, header};
use axum::response::IntoResponse;
use safeguard_agent::report::export_findings_report;
use safeguard_agent::retester::{run_finding_retest, run_finding_retest_existing};
use safeguard_storage::Storage;
use safeguard_storage::exploration::FindingsBriefFilter;
use serde::Deserialize;
use serde_json::json;

use crate::state::AppState;

#[derive(Deserialize)]
pub struct FindingsQuery {
    pub task_id: Option<i64>,
    pub limit: Option<usize>,
    pub brief: Option<String>,
    pub ids: Option<String>,
    pub sort: Option<String>,
    pub dir: Option<String>,
    pub severity: Option<String>,
    pub status: Option<String>,
    pub liveness: Option<String>,
    pub tier: Option<String>,
    pub domain: Option<String>,
    pub since: Option<i64>,
    pub has_proof: Option<String>,
    pub q: Option<String>,
}

fn split_csv(opt: Option<&str>) -> Vec<String> {
    opt.map(|raw| {
        raw.split(',')
            .map(|s| s.trim().to_string())
            .filter(|s| !s.is_empty())
            .collect()
    })
    .unwrap_or_default()
}

#[derive(Deserialize)]
pub struct ExportQuery {
    pub task_id: Option<i64>,
    #[serde(default = "default_fmt")]
    pub format: String,
}

fn default_fmt() -> String {
    "json".into()
}

#[derive(Deserialize)]
pub struct PatchFindingReq {
    pub status: String,
}

#[derive(Deserialize)]
pub struct PinTrafficReq {
    pub traffic_id: i64,
}

#[derive(Deserialize)]
pub struct RetestReq {
    #[serde(default)]
    pub note: String,
}

#[derive(Deserialize, Default)]
pub struct DeepenReq {
    #[serde(default)]
    pub note: String,
}

pub async fn list(
    State(state): State<AppState>,
    Query(q): Query<FindingsQuery>,
) -> impl IntoResponse {
    let lim = q.limit.unwrap_or(100);
    let task_id = q.task_id;
    let is_brief = q
        .brief
        .as_deref()
        .is_some_and(|v| matches!(v.trim().to_ascii_lowercase().as_str(), "1" | "true" | "yes"));
    let parsed_ids: Vec<i64> = q
        .ids
        .as_deref()
        .map(|raw| {
            raw.split(',')
                .filter_map(|s| s.trim().parse::<i64>().ok())
                .filter(|&n| n > 0)
                .collect()
        })
        .unwrap_or_default();
    let storage = state.storage.clone();
    if !parsed_ids.is_empty() {
        return match tokio::task::spawn_blocking(move || {
            storage.list_findings_by_ids(&parsed_ids, is_brief)
        })
        .await
        {
            Ok(Ok(items)) => Json(json!({ "items": items })).into_response(),
            Ok(Err(e)) => (
                StatusCode::INTERNAL_SERVER_ERROR,
                Json(json!({ "error": e.to_string() })),
            )
                .into_response(),
            Err(e) => (
                StatusCode::INTERNAL_SERVER_ERROR,
                Json(json!({ "error": e.to_string() })),
            )
                .into_response(),
        };
    }
    if is_brief {
        let has_advanced = q.sort.is_some()
            || q.dir.is_some()
            || q.severity.is_some()
            || q.status.is_some()
            || q.liveness.is_some()
            || q.tier.is_some()
            || q.domain.is_some()
            || q.since.is_some()
            || q.has_proof.is_some()
            || q.q.as_deref().is_some_and(|s| !s.trim().is_empty());

        let brief_filter = has_advanced.then(|| FindingsBriefFilter {
            task_id,
            severities: split_csv(q.severity.as_deref()),
            statuses: split_csv(q.status.as_deref()),
            livenesses: split_csv(q.liveness.as_deref()),
            tiers: split_csv(q.tier.as_deref()),
            domains: split_csv(q.domain.as_deref()),
            since_ts: q.since,
            has_proof: q
                .has_proof
                .as_deref()
                .is_some_and(|v| matches!(v.trim().to_ascii_lowercase().as_str(), "1" | "true" | "yes")),
            query: q.q.clone(),
            sort: q.sort.clone().unwrap_or_else(|| "smart".into()),
            dir: q.dir.clone().unwrap_or_else(|| "desc".into()),
            limit: lim,
        });

        match tokio::task::spawn_blocking(move || {
            let items = if let Some(ref flt) = brief_filter {
                storage.list_findings_brief_filtered(flt)?
            } else {
                storage.list_findings_brief(task_id, lim)?
            };
            Ok::<_, safeguard_storage::StorageError>((
                items,
                storage.findings_summary_counts(task_id)?,
            ))
        })
        .await
        {
            Ok(Ok((items, (total, severity_counts)))) => Json(json!({
                "items": items,
                "total": total,
                "severity_counts": severity_counts,
            }))
            .into_response(),
            Ok(Err(e)) => (
                StatusCode::INTERNAL_SERVER_ERROR,
                Json(json!({ "error": e.to_string() })),
            )
                .into_response(),
            Err(e) => (
                StatusCode::INTERNAL_SERVER_ERROR,
                Json(json!({ "error": e.to_string() })),
            )
                .into_response(),
        }
    } else {
        match tokio::task::spawn_blocking(move || storage.list_findings(task_id, lim)).await {
            Ok(Ok(items)) => Json(json!({ "items": items })).into_response(),
            Ok(Err(e)) => (
                StatusCode::INTERNAL_SERVER_ERROR,
                Json(json!({ "error": e.to_string() })),
            )
                .into_response(),
            Err(e) => (
                StatusCode::INTERNAL_SERVER_ERROR,
                Json(json!({ "error": e.to_string() })),
            )
                .into_response(),
        }
    }
}

pub async fn get_one(State(state): State<AppState>, Path(id): Path<i64>) -> impl IntoResponse {
    match state.storage.get_finding(id) {
        Ok(Some(f)) => Json(f).into_response(),
        Ok(None) => (
            StatusCode::NOT_FOUND,
            Json(json!({ "error": "finding not found" })),
        )
            .into_response(),
        Err(e) => (
            StatusCode::INTERNAL_SERVER_ERROR,
            Json(json!({ "error": e.to_string() })),
        )
            .into_response(),
    }
}

pub async fn patch(
    State(state): State<AppState>,
    Path(id): Path<i64>,
    Json(req): Json<PatchFindingReq>,
) -> impl IntoResponse {
    match state.storage.update_finding_status(id, &req.status) {
        Ok(true) => {
            state.invalidate_summary_cache();
            Json(json!({ "ok": true })).into_response()
        }
        Ok(false) => (
            StatusCode::NOT_FOUND,
            Json(json!({ "error": "finding not found" })),
        )
            .into_response(),
        Err(e) => (
            StatusCode::BAD_REQUEST,
            Json(json!({ "error": e.to_string() })),
        )
            .into_response(),
    }
}

pub async fn lineage(State(state): State<AppState>, Path(id): Path<i64>) -> impl IntoResponse {
    match state.storage.finding_lineage(id) {
        Ok(Some(lin)) => Json(lin).into_response(),
        Ok(None) => (
            StatusCode::NOT_FOUND,
            Json(json!({ "error": "finding not found" })),
        )
            .into_response(),
        Err(e) => (
            StatusCode::INTERNAL_SERVER_ERROR,
            Json(json!({ "error": e.to_string() })),
        )
            .into_response(),
    }
}

pub async fn list_traffic(State(state): State<AppState>, Path(id): Path<i64>) -> impl IntoResponse {
    match state.storage.list_finding_traffic(id) {
        Ok(items) => Json(json!({ "items": items })).into_response(),
        Err(e) => (
            StatusCode::INTERNAL_SERVER_ERROR,
            Json(json!({ "error": e.to_string() })),
        )
            .into_response(),
    }
}

pub async fn pin_traffic(
    State(state): State<AppState>,
    Path(id): Path<i64>,
    Json(req): Json<PinTrafficReq>,
) -> impl IntoResponse {
    match state.storage.pin_finding_traffic(id, req.traffic_id) {
        Ok(()) => Json(json!({ "ok": true })).into_response(),
        Err(e) => (
            StatusCode::BAD_REQUEST,
            Json(json!({ "error": e.to_string() })),
        )
            .into_response(),
    }
}

pub async fn list_retests(State(state): State<AppState>, Path(id): Path<i64>) -> impl IntoResponse {
    match state.storage.list_finding_retests(id) {
        Ok(items) => Json(json!({ "items": items })).into_response(),
        Err(e) => (
            StatusCode::INTERNAL_SERVER_ERROR,
            Json(json!({ "error": e.to_string() })),
        )
            .into_response(),
    }
}

pub async fn start_retest(
    State(state): State<AppState>,
    Path(id): Path<i64>,
    Json(req): Json<RetestReq>,
) -> impl IntoResponse {
    let finding = match state.storage.get_finding(id) {
        Ok(Some(f)) => f,
        Ok(None) => {
            return (
                StatusCode::NOT_FOUND,
                Json(json!({ "error": "finding not found" })),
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
    let Some(prov) = state.engine.provider() else {
        return (
            StatusCode::BAD_REQUEST,
            Json(json!({ "error": "no LLM provider configured for retest" })),
        )
            .into_response();
    };
    let (proxy_addr, ca_pem) = state.engine.proxy_settings();
    match run_finding_retest(
        state.storage.clone(),
        state.guard.clone(),
        state.engine.processes(),
        state.http_client.clone(),
        prov,
        finding,
        req.note,
        proxy_addr,
        ca_pem,
        state.engine.skill_dir().clone(),
        state.engine.data_dir().clone(),
    )
    .await
    {
        Ok(rt) => Json(rt).into_response(),
        Err(e) => (
            StatusCode::INTERNAL_SERVER_ERROR,
            Json(json!({ "error": e })),
        )
            .into_response(),
    }
}

pub async fn start_retest_async(
    State(state): State<AppState>,
    Path(id): Path<i64>,
    Json(req): Json<RetestReq>,
) -> impl IntoResponse {
    let finding = match state.storage.get_finding(id) {
        Ok(Some(f)) => f,
        Ok(None) => {
            return (
                StatusCode::NOT_FOUND,
                Json(json!({ "error": "finding not found" })),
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
    let Some(prov) = state.engine.provider() else {
        return (
            StatusCode::BAD_REQUEST,
            Json(json!({ "error": "no LLM provider configured for retest" })),
        )
            .into_response();
    };

    let now = Storage::now_ts();
    if let Ok(existing_list) = state.storage.list_finding_retests(id)
        && let Some(existing) = existing_list
            .into_iter()
            .find(|rt| rt.status == "running" && now - rt.created_at < 300)
    {
        return (
            StatusCode::OK,
            Json(json!({ "started": false, "retest": existing })),
        )
            .into_response();
    }

    let created = match state.storage.create_finding_retest(finding.id, &req.note) {
        Ok(rt) => rt,
        Err(e) => {
            return (
                StatusCode::INTERNAL_SERVER_ERROR,
                Json(json!({ "error": e.to_string() })),
            )
                .into_response();
        }
    };

    let (proxy_addr, ca_pem) = state.engine.proxy_settings();
    let state_clone = state.clone();
    let retest_clone = created.clone();
    let retest_id = created.id;
    tokio::spawn(async move {
        let res = run_finding_retest_existing(
            state_clone.storage.clone(),
            state_clone.guard.clone(),
            state_clone.engine.processes(),
            state_clone.http_client.clone(),
            prov,
            finding,
            retest_clone,
            proxy_addr,
            ca_pem,
            state_clone.engine.skill_dir().clone(),
            state_clone.engine.data_dir().clone(),
        )
        .await;
        if let Err(e) = res
            && let Ok(Some(cur)) = state_clone.storage.get_finding_retest(retest_id)
            && cur.status == "running"
        {
            let _ = state_clone.storage.complete_finding_retest(
                retest_id,
                "failed",
                "inconclusive",
                &e,
                &serde_json::Value::Null,
            );
        }
        state_clone.invalidate_summary_cache();
    });

    (
        StatusCode::ACCEPTED,
        Json(json!({ "started": true, "retest": created })),
    )
        .into_response()
}

pub async fn get_retest(
    State(state): State<AppState>,
    Path((id, retest_id)): Path<(i64, i64)>,
) -> impl IntoResponse {
    match state.storage.get_finding_retest(retest_id) {
        Ok(Some(rt)) if rt.finding_id == id => Json(rt).into_response(),
        Ok(_) => (
            StatusCode::NOT_FOUND,
            Json(json!({ "error": "retest not found" })),
        )
            .into_response(),
        Err(e) => (
            StatusCode::INTERNAL_SERVER_ERROR,
            Json(json!({ "error": e.to_string() })),
        )
            .into_response(),
    }
}

pub async fn export(
    State(state): State<AppState>,
    Query(q): Query<ExportQuery>,
) -> impl IntoResponse {
    match export_findings_report(&state.storage, q.task_id, &q.format) {
        Ok((ct, body)) => {
            if q.format.trim().eq_ignore_ascii_case("html") {
                return (
                    [
                        (header::CONTENT_TYPE, ct),
                        (
                            header::CONTENT_DISPOSITION,
                            "attachment; filename=\"safeguard-report.html\"".to_string(),
                        ),
                        (
                            header::CONTENT_SECURITY_POLICY,
                            "sandbox; default-src 'none'; style-src 'unsafe-inline'; img-src data:".to_string(),
                        ),
                    ],
                    body,
                )
                    .into_response();
            }
            ([(header::CONTENT_TYPE, ct)], body).into_response()
        }
        Err(e) => (
            StatusCode::BAD_REQUEST,
            Json(json!({ "error": e })),
        )
            .into_response(),
    }
}

pub async fn deepen(
    State(state): State<AppState>,
    Path(id): Path<i64>,
    body: Option<Json<DeepenReq>>,
) -> impl IntoResponse {
    let note = body.map(|b| b.0.note).unwrap_or_default();
    match safeguard_agent::reporter::deepen_finding(&state.storage, id, &note) {
        Ok(node) => {
            let _ = state.engine.start_task(node.task_id).await;
            (StatusCode::CREATED, Json(node)).into_response()
        }
        Err(e) => {
            let code = if e.to_ascii_lowercase().contains("not found") {
                StatusCode::NOT_FOUND
            } else {
                StatusCode::BAD_REQUEST
            };
            (code, Json(json!({ "error": e }))).into_response()
        }
    }
}

pub async fn report(State(state): State<AppState>, Path(id): Path<i64>) -> impl IntoResponse {
    let prov = state.engine.provider();
    match safeguard_agent::reporter::generate_finding_report(&state.storage, prov.as_ref(), id)
        .await
    {
        Ok(md) => Json(json!({ "finding_id": id, "report_md": md })).into_response(),
        Err(e) => {
            let code = if e.to_ascii_lowercase().contains("not found") {
                StatusCode::NOT_FOUND
            } else {
                StatusCode::INTERNAL_SERVER_ERROR
            };
            (code, Json(json!({ "error": e }))).into_response()
        }
    }
}

pub async fn delete_one(
    State(state): State<AppState>,
    Path(id): Path<i64>,
) -> impl IntoResponse {
    match state.storage.delete_finding(id) {
        Ok(true) => {
            state.invalidate_summary_cache();
            Json(json!({ "deleted": true })).into_response()
        }
        Ok(false) => (
            StatusCode::NOT_FOUND,
            Json(json!({ "error": "finding not found" })),
        )
            .into_response(),
        Err(e) => (
            StatusCode::INTERNAL_SERVER_ERROR,
            Json(json!({ "error": e.to_string() })),
        )
            .into_response(),
    }
}
