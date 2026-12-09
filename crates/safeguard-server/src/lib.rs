pub mod auth;
mod console_assets;
pub mod fofa;
pub mod jobs;
pub mod logs;
pub mod routes;
pub mod scheduler;
pub mod scopesentry;
pub mod shodan;
pub mod state;
pub mod sweeper;
pub mod updater;

use axum::Router;
use axum::extract::DefaultBodyLimit;
use axum::middleware;
use axum::routing::{delete, get, patch, post, put};
use tower_http::cors::CorsLayer;
use tower_http::limit::RequestBodyLimitLayer;

use crate::auth::{require_auth, security_headers};
use crate::state::AppState;

const MAX_REQUEST_BODY_BYTES: usize = 16 * 1024 * 1024;

pub fn build_router(state: AppState) -> Router {
    let api = Router::new()
        .route("/health", get(routes::system::health))
        .route("/metrics", get(routes::system::metrics))
        .route("/system/update/status", get(routes::system::get_update_status))
        .route("/system/update/check", post(routes::system::check_update))
        .route("/system/update/apply", post(routes::system::apply_update))
        .route("/system/update/config", patch(routes::system::save_update_config))
        .route("/skills", get(routes::system::skills).post(routes::skills_tools::create_skill))
        .route("/skills/missing", get(routes::skills_tools::list_missing_skills))
        .route("/skills/{name}", delete(routes::skills_tools::delete_skill))
        .route("/skills/{name}/files", get(routes::skills_tools::list_skill_files))
        .route(
            "/skills/{name}/files/{*file}",
            get(routes::skills_tools::get_skill_file).put(routes::skills_tools::put_skill_file),
        )
        // Auth
        .route("/auth/status", get(routes::auth::status))
        .route("/auth/init", post(routes::auth::init))
        .route("/auth/login", post(routes::auth::login))
        .route("/auth/change-password", post(routes::auth::change_password))
        .route("/auth/logout", post(routes::auth::logout))
        .route("/auth/sse-ticket", post(routes::auth::sse_ticket))
        // Assets, Companies & Collections
        .route("/assets", get(routes::assets::list_assets).delete(routes::assets::delete_assets))
        .route("/assets/counts", get(routes::assets::counts))
        .route("/assets/taxonomy", get(routes::assets::taxonomy))
        .route("/assets/triage", patch(routes::assets::batch_triage))
        .route("/assets/reclassify", post(routes::assets::reclassify))
        .route("/assets/dispatch", post(routes::assets::dispatch_assets))
        .route("/assets/batch", post(routes::assets::batch_upsert))
        .route("/assets/enrich", post(routes::assets::enrich))
        .route("/assets/drifts", get(routes::intel::list_asset_drifts))
        // Dashboard & Master Dispatch
        .route("/dashboard/summary", get(routes::agents_hub::dashboard_summary))
        .route("/dispatch", post(routes::agents_hub::dispatch_mission))
        .route("/companies", get(routes::assets::list_companies).post(routes::assets::create_company))
        .route("/companies/{id}/scope", post(routes::assets::add_company_scope))
        .route("/companies/reattribute", post(routes::assets::reattribute))
        .route("/collections", get(routes::assets::list_collections))
        .route("/collections/{id}", delete(routes::intel::delete_collection))
        // FOFA, ScopeSentry & Shodan Sync
        .route("/sync/fofa/status", get(routes::fofa::status))
        .route("/sync/fofa/creds", post(routes::fofa::save_creds))
        .route("/sync/fofa/preview", post(routes::fofa::preview))
        .route("/sync/fofa/sync", post(routes::fofa::sync))
        .route("/sync/scopesentry/status", get(routes::intel::scopesentry_status))
        .route("/sync/scopesentry/creds", post(routes::intel::scopesentry_save_creds))
        .route("/sync/scopesentry/projects", get(routes::intel::scopesentry_projects))
        .route("/sync/scopesentry/sync", post(routes::intel::scopesentry_sync))
        .route("/sync/shodan/status", get(routes::shodan::status))
        .route("/sync/shodan/creds", post(routes::shodan::save_creds))
        .route("/sync/shodan/count", post(routes::shodan::count))
        .route("/sync/shodan/preview", post(routes::shodan::preview))
        .route("/sync/shodan/sync", post(routes::shodan::sync))
        .route("/sync/shodan/host", post(routes::shodan::host))
        // Tasks & Exploration
        .route("/tasks", get(routes::tasks::list_tasks).post(routes::tasks::create_task))
        .route("/tasks/category/batch", post(routes::workflows::batch_set_category))
        .route("/tasks/control/batch", post(routes::workflows::batch_control_tasks))
        .route(
            "/tasks/{id}",
            get(routes::tasks::get_task)
                .patch(routes::workflows::patch_task)
                .delete(routes::tasks::delete_task),
        )
        .route("/tasks/{id}/llm", put(routes::workflows::set_task_llm))
        .route("/tasks/{id}/control", post(routes::tasks::control_task))
        .route("/tasks/{id}/graph", get(routes::tasks::graph))
        .route("/tasks/{id}/nodes/{nid}", get(routes::tasks::node_detail))
        .route("/tasks/{id}/coverage", get(routes::tasks::coverage))
        .route("/tasks/{id}/activity", get(routes::tasks::activity))
        .route("/tasks/{id}/activity/{act_id}", get(routes::tasks::activity_one))
        .route(
            "/tasks/{id}/constraints",
            get(routes::workflows::list_constraints).post(routes::tasks::add_constraint),
        )
        .route(
            "/tasks/{id}/constraints/{cid}",
            patch(routes::workflows::patch_constraint).delete(routes::workflows::delete_constraint),
        )
        .route("/tasks/{id}/goals", get(routes::tasks::list_goals).post(routes::tasks::add_goal))
        .route(
            "/tasks/{id}/goals/{gid}",
            patch(routes::workflows::patch_goal).delete(routes::tasks::delete_goal),
        )
        .route(
            "/tasks/{id}/scope",
            get(routes::workflows::list_task_scope).post(routes::workflows::add_task_scope),
        )
        .route("/tasks/{id}/scope/{sid}", delete(routes::workflows::delete_task_scope))
        .route(
            "/tasks/{id}/assets",
            get(routes::workflows::list_task_assets).post(routes::workflows::attach_task_assets),
        )
        .route("/tasks/{id}/assets/{aid}", delete(routes::workflows::detach_task_asset))
        .route("/tasks/{id}/ask", post(routes::tasks::ask))
        .route("/tasks/{id}/intents/{iid}/steer", post(routes::tasks::steer_intent))
        .route("/tasks/{id}/intents/{iid}/stop", post(routes::tasks::stop_intent))
        .route("/tasks/{id}/intents/{iid}/rerun", post(routes::tasks::rerun_intent))
        .route("/tasks/{id}/intents/rerun-blocked", post(routes::tasks::rerun_blocked))
        .route("/tasks/{id}/intents/{iid}", delete(routes::tasks::delete_intent))
        .route("/tasks/{id}/workspace", get(routes::tasks::workspace_get).post(routes::tasks::workspace_write))
        .route("/tasks/{id}/chat", post(routes::tasks::chat))
        .route("/tasks/{id}/continue", post(routes::tasks::continue_task))
        .route("/tasks/{id}/conversation", post(routes::conversations::ensure_task_conversation))
        .route("/tasks/{id}/archive", post(routes::tasks::export_archive))
        .route("/tasks/{id}/archive-save", post(routes::workflows::save_managed_archive))
        .route("/tasks/restore", post(routes::tasks::restore_archive))
        .route("/tasks/{id}/guard/rules", get(routes::guard::list_task_rules).post(routes::guard::create_task_rule))
        .route("/tasks/{id}/guard/rules/{rid}", delete(routes::guard::delete_task_rule))
        .route("/events/stream", get(routes::tasks::stream_events))
        // Task Categories, Templates, Managed Archives & Schedules
        .route(
            "/task-categories",
            get(routes::workflows::list_categories).post(routes::workflows::create_category),
        )
        .route(
            "/task-categories/{id}",
            patch(routes::workflows::update_category).delete(routes::workflows::delete_category),
        )
        .route(
            "/task-templates",
            get(routes::workflows::list_templates).post(routes::workflows::create_template),
        )
        .route(
            "/task-templates/{id}",
            patch(routes::workflows::update_template).delete(routes::workflows::delete_template),
        )
        .route("/task-archives", get(routes::workflows::list_managed_archives))
        .route("/task-archives/{id}", delete(routes::workflows::delete_managed_archive))
        .route("/task-archives/{id}/restore", post(routes::workflows::restore_managed_archive))
        .route(
            "/schedules",
            get(routes::workflows::list_schedules).post(routes::workflows::create_schedule),
        )
        .route(
            "/schedules/{id}",
            patch(routes::workflows::update_schedule).delete(routes::workflows::delete_schedule),
        )
        .route("/schedules/{id}/run", post(routes::workflows::run_schedule_now))
        .route("/schedules/{id}/diff", get(routes::workflows::schedule_diff))
        // Findings
        .route("/findings", get(routes::findings::list))
        .route("/findings/export", get(routes::findings::export))
        .route("/findings/groups", get(routes::finding_views::finding_groups))
        .route("/findings/asset-tree", get(routes::finding_views::finding_asset_tree))
        .route(
            "/findings/{id}",
            get(routes::findings::get_one)
                .patch(routes::findings::patch)
                .delete(routes::findings::delete_one),
        )
        .route("/findings/{id}/lineage", get(routes::findings::lineage))
        .route("/findings/{id}/poc", get(routes::finding_views::finding_poc))
        .route("/findings/{id}/traffic", get(routes::findings::list_traffic).post(routes::findings::pin_traffic))
        .route(
            "/findings/{id}/traffic/{tid}",
            patch(routes::finding_views::patch_finding_traffic)
                .delete(routes::finding_views::unpin_finding_traffic),
        )
        .route("/findings/{id}/retests", get(routes::findings::list_retests).post(routes::findings::start_retest))
        .route("/findings/{id}/retests/start", post(routes::findings::start_retest_async))
        .route("/findings/{id}/retests/{retest_id}", get(routes::findings::get_retest))
        .route("/findings/{id}/deepen", post(routes::findings::deepen))
        .route("/findings/{id}/report", post(routes::findings::report))
        // LLM Pool, Connectivity, Analytics & Error Policy
        .route("/llm/profiles", get(routes::llm::list_profiles).post(routes::llm::save_profile))
        .route("/llm/profiles/{id}", delete(routes::llm::delete_profile))
        .route("/llm/profiles/{id}/activate", post(routes::llm::activate_profile))
        .route("/llm/test", post(routes::llm_ops::test_llm))
        .route("/llm/models", post(routes::llm_ops::list_remote_models))
        .route(
            "/llm/records",
            get(routes::llm_ops::list_llm_records).delete(routes::llm_ops::delete_llm_records),
        )
        .route("/llm/records/{id}", get(routes::llm_ops::get_llm_record))
        .route("/llm/error-rules", post(routes::llm::save_global_error_rules))
        .route("/llm/health/reset", post(routes::llm::reset_health))
        .route("/tokens/daily", get(routes::llm_ops::daily_tokens))
        .route("/tokens/by-model", get(routes::llm_ops::tokens_by_model))
        .route(
            "/tokens/budget",
            get(routes::llm_ops::get_token_budget).post(routes::llm_ops::set_token_budget),
        )
        // Guard, Intercept & Global Asset Blacklist
        .route("/guard/rules", get(routes::guard::list_rules).post(routes::guard::create_rule))
        .route("/guard/rules/{id}", delete(routes::guard::delete_rule))
        .route("/guard/rules/{id}/toggle", post(routes::guard::toggle_rule))
        .route("/guard/test", post(routes::guard::dry_run))
        .route("/guard/approvals", get(routes::guard::list_approvals))
        .route("/guard/approvals/{id}/decide", post(routes::guard::decide_approval))
        .route("/guard/judge", get(routes::guard::get_judge).post(routes::guard::set_judge))
        .route(
            "/asset-blacklist",
            get(routes::blacklist::list_blacklist).post(routes::blacklist::create_blacklist),
        )
        .route("/asset-blacklist/test", post(routes::blacklist::test_blacklist))
        .route("/asset-blacklist/{id}/toggle", post(routes::blacklist::toggle_blacklist))
        .route("/asset-blacklist/{id}", delete(routes::blacklist::delete_blacklist))
        // Cross-Task Command Audit & Server Logs
        .route("/commands", get(routes::observability::list_commands))
        .route("/commands/stats", get(routes::observability::tool_stats))
        .route("/logs", get(routes::observability::list_logs))
        .route("/logs/stream", get(routes::observability::stream_logs))
        // Persistent Conversations, Agents & Custom Tools
        .route(
            "/conversations",
            get(routes::conversations::list_conversations)
                .post(routes::conversations::create_conversation),
        )
        .route(
            "/conversations/{id}",
            patch(routes::conversations::update_conversation)
                .delete(routes::conversations::delete_conversation),
        )
        .route(
            "/conversations/{id}/messages",
            get(routes::conversations::list_conversation_messages)
                .post(routes::conversations::send_conversation_message),
        )
        .route("/conversations/{id}/stop", post(routes::conversations::stop_conversation_run))
        .route("/conversations/{id}/retry", post(routes::conversations::retry_conversation_run))
        .route("/conversations/{id}/rollback", post(routes::conversations::rollback_conversation))
        .route("/conversations/{id}/sync-briefing", post(routes::conversations::sync_conversation_briefing))
        .route("/chat/mentions", get(routes::conversations::chat_mentions))
        .route("/chat/upload", post(routes::conversations::chat_upload))
        .route("/agents", get(routes::agents_hub::list_agents_full).post(routes::agents_hub::create_agent))
        .route("/agents/capabilities", get(routes::agents_hub::agent_capabilities))
        .route("/agents/builder/chat", post(routes::agents_hub::builder_chat))
        .route(
            "/agents/{key}",
            get(routes::agents_hub::get_agent_detail)
                .put(routes::agents_hub::update_agent)
                .delete(routes::agents_hub::delete_agent),
        )
        .route("/agents/{key}/prompt", put(routes::skills_tools::save_agent_prompt))
        .route("/agents/{key}/prompt/reset", post(routes::skills_tools::reset_agent_prompt))
        .route("/agents/{key}/versions", get(routes::skills_tools::list_agent_versions))
        // Action Reports & Self-Evolution
        .route("/reports", get(routes::agents_hub::list_reports))
        .route("/reports/generate", post(routes::agents_hub::generate_report))
        .route("/reports/generate/start", post(routes::agents_hub::start_generate_report))
        .route("/reports/generate/jobs/{job_id}", get(routes::agents_hub::get_generate_report_job))
        .route(
            "/reports/{id}",
            get(routes::agents_hub::get_report)
                .patch(routes::agents_hub::patch_report)
                .delete(routes::agents_hub::delete_report),
        )
        .route("/reports/{id}/sync", post(routes::agents_hub::sync_report))
        .route("/evolution/proposals", get(routes::agents_hub::list_evolution_proposals))
        .route("/evolution/proposals/apply-batch", post(routes::funnel::apply_evolution_batch))
        .route("/evolution/analyze", post(routes::agents_hub::trigger_evolution_analyze))
        .route("/evolution/analyze/start", post(routes::funnel::start_evolution_analyze))
        .route("/evolution/analyze/status", get(routes::funnel::get_evolution_analyze_status))
        .route("/evolution/hygiene", post(routes::funnel::trigger_evolution_hygiene))
        .route("/evolution/proposals/{id}/apply", post(routes::agents_hub::apply_evolution))
        .route("/evolution/proposals/{id}/reject", post(routes::agents_hub::reject_evolution))
        .route("/evolution/radar", get(routes::funnel::get_evolution_radar))
        .route("/evolution/signals", get(routes::funnel::list_evolution_signals))
        .route("/evolution/signals/{id}/status", post(routes::funnel::update_evolution_signal_status))
        .route("/evolution/signals/{id}/propose", post(routes::funnel::propose_from_evolution_signal))
        // V2 Verification Funnel & Pure-Rust/YAML Verifiers
        .route("/funnel/stats", get(routes::funnel::get_funnel_stats))
        .route("/funnel/sweep", post(routes::funnel::start_funnel_sweep))
        .route("/funnel/sweep/status", get(routes::funnel::get_funnel_sweep_status))
        .route("/funnel/sweep/stop", post(routes::funnel::stop_funnel_sweep))
        .route("/findings/funnel", get(routes::funnel::list_funnel_findings))
        .route("/findings/{id}/verify", post(routes::funnel::verify_finding_now))
        .route("/verifiers", get(routes::funnel::list_verifiers).post(routes::funnel::save_verifier))
        .route("/verifiers/test", post(routes::funnel::test_verifier))
        .route("/verifiers/{id}", delete(routes::funnel::delete_verifier))
        .route("/verifiers/{id}/toggle", post(routes::funnel::toggle_verifier))
        .route(
            "/tools/custom",
            get(routes::skills_tools::list_custom_tools).post(routes::skills_tools::save_custom_tool),
        )
        .route("/tools/custom/test", post(routes::skills_tools::test_custom_tool))
        .route("/tools/custom/{key}", delete(routes::skills_tools::delete_custom_tool))
        // MCP Servers
        .route("/mcp/servers", get(routes::mcp::list_servers).post(routes::mcp::save_server))
        .route("/mcp/servers/{id}", delete(routes::mcp::delete_server))
        .route("/mcp/servers/{id}/discover", post(routes::mcp::discover))
        .route("/mcp/tools", get(routes::mcp::list_tools))
        // Notifications
        .route("/notify/channels", get(routes::notify::list_channels).post(routes::notify::create_channel))
        .route("/notify/channels/{id}", axum::routing::put(routes::notify::update_channel).delete(routes::notify::delete_channel))
        .route("/notify/channels/{id}/test", post(routes::notify::test_channel))
        .route("/notify/deliveries", get(routes::notify::list_deliveries))
        .route("/notify/deliveries/{id}/retry", post(routes::notify::retry_delivery))
        // Runtime Settings & Proxy Controls
        .route("/settings", get(routes::settings::get_settings).put(routes::settings::put_settings))
        .route("/settings/schema", get(routes::settings::get_settings_schema))
        .route("/settings/detect-python", post(routes::settings::detect_python))
        .route("/settings/proxy-test", post(routes::settings::test_proxy))
        .route("/proxy/ca.pem", get(routes::settings::download_ca_pem))
        // Traffic
        .route("/traffic", get(routes::traffic::list))
        .route("/traffic/{id}", get(routes::traffic::detail))
        .route("/traffic/blob/{hash}", get(routes::traffic::blob))
        .route("/traffic/prune", post(routes::traffic::prune));

    Router::new()
        .route("/", get(routes::system::console))
        .route("/assets/{*path}", get(routes::system::console_asset))
        .route("/api/health", get(routes::system::health))
        .nest("/api/v1", api)
        .layer(DefaultBodyLimit::max(MAX_REQUEST_BODY_BYTES))
        .layer(RequestBodyLimitLayer::new(MAX_REQUEST_BODY_BYTES))
        .layer(middleware::from_fn_with_state(state.clone(), require_auth))
        .layer(middleware::from_fn(security_headers))
        .layer(build_cors_layer())
        .with_state(state)
}

fn build_cors_layer() -> CorsLayer {
    use http::{HeaderName, HeaderValue, Method, header};
    use tower_http::cors::AllowOrigin;

    let raw = std::env::var("SAFEGUARD_CORS_ORIGINS").unwrap_or_default();
    let origins: Vec<HeaderValue> = raw
        .split(',')
        .map(str::trim)
        .filter(|s| !s.is_empty())
        .filter_map(|s| HeaderValue::from_str(s).ok())
        .collect();
    if origins.is_empty() {
        return CorsLayer::new();
    }
    CorsLayer::new()
        .allow_origin(AllowOrigin::list(origins))
        .allow_methods([
            Method::GET,
            Method::POST,
            Method::PUT,
            Method::PATCH,
            Method::DELETE,
            Method::OPTIONS,
        ])
        .allow_headers([
            header::AUTHORIZATION,
            header::CONTENT_TYPE,
            HeaderName::from_static("x-requested-with"),
        ])
}

#[cfg(test)]
mod tests {
    use super::*;
    use axum::body::Body;
    use axum::http::{Request, StatusCode, header};
    use safeguard_core::config::AppConfig;
    use serde_json::{Value, json};
    use std::time::{SystemTime, UNIX_EPOCH};
    use tower::ServiceExt;

    fn temp_dir(tag: &str) -> std::path::PathBuf {
        let nanos = SystemTime::now()
            .duration_since(UNIX_EPOCH)
            .unwrap()
            .as_nanos();
        std::env::temp_dir().join(format!("safeguard_srv_{tag}_{nanos}"))
    }

    async fn json_req(
        app: &Router,
        method: &str,
        uri: &str,
        token: Option<&str>,
        body: Option<Value>,
    ) -> (StatusCode, Value) {
        let mut builder = Request::builder().method(method).uri(uri);
        if let Some(t) = token {
            builder = builder.header(header::AUTHORIZATION, format!("Bearer {t}"));
        }
        let req = if let Some(b) = body {
            builder
                .header(header::CONTENT_TYPE, "application/json")
                .body(Body::from(b.to_string()))
                .unwrap()
        } else {
            builder.body(Body::empty()).unwrap()
        };
        let resp = app.clone().oneshot(req).await.unwrap();
        let status = resp.status();
        let bytes = axum::body::to_bytes(resp.into_body(), 1024 * 1024)
            .await
            .unwrap();
        let v = serde_json::from_slice(&bytes).unwrap_or(Value::Null);
        (status, v)
    }

    #[tokio::test]
    async fn api_v1_end_to_end_auth_assets_llm_guard_tasks() {
        let dir = temp_dir("api");
        let cfg = AppConfig {
            data_dir: dir.clone(),
            ..Default::default()
        };
        let state = AppState::init(cfg).unwrap();
        let state_seed = state.clone();
        let app = build_router(state);

        // 1. Health open without token
        let (st, health) = json_req(&app, "GET", "/api/v1/health", None, None).await;
        assert_eq!(st, StatusCode::OK);
        assert_eq!(health["service"], "safeguard");

        // 2. Protected route rejects unauthenticated
        let (st, _) = json_req(&app, "GET", "/api/v1/metrics", None, None).await;
        assert_eq!(st, StatusCode::UNAUTHORIZED);

        // 3. Init admin password & login
        let (st, init_res) = json_req(
            &app,
            "POST",
            "/api/v1/auth/init",
            None,
            Some(json!({ "password": "SuperSecurePassword123" })),
        )
        .await;
        assert_eq!(st, StatusCode::OK);
        let token = init_res["token"].as_str().unwrap().to_string();

        // 4. Create company + scope + batch upsert assets
        let (st, comp) = json_req(
            &app,
            "POST",
            "/api/v1/companies",
            Some(&token),
            Some(json!({ "name": "Example Corp" })),
        )
        .await;
        assert_eq!(st, StatusCode::CREATED);
        let cid = comp["id"].as_i64().unwrap();

        let (st, _) = json_req(
            &app,
            "POST",
            &format!("/api/v1/companies/{cid}/scope"),
            Some(&token),
            Some(json!({ "kind": "domain", "value": "example.org" })),
        )
        .await;
        assert_eq!(st, StatusCode::CREATED);

        let (st, rep) = json_req(
            &app,
            "POST",
            "/api/v1/assets/batch",
            Some(&token),
            Some(json!({
                "assets": [
                    { "kind": "service", "host": "https://api.example.org:443/v1", "status_code": 200 },
                    { "kind": "service", "host": "api.example.org", "port": 443, "proto_or_method": "https", "path": "/v1" }
                ]
            })),
        )
        .await;
        assert_eq!(st, StatusCode::OK);
        assert_eq!(rep["inserted"], 1);
        assert_eq!(rep["updated"], 1);

        // 5. LLM global error rules rejects non-reject for 413
        let (st, _) = json_req(
            &app,
            "POST",
            "/api/v1/llm/error-rules",
            Some(&token),
            Some(json!({
                "rules": [{ "status": "413", "action": "failover", "hard_failure": false }]
            })),
        )
        .await;
        assert_eq!(st, StatusCode::BAD_REQUEST);

        // 6. Guard dry-run catches destructive delete path
        let (st, dry) = json_req(
            &app,
            "POST",
            "/api/v1/guard/test",
            Some(&token),
            Some(json!({
                "tool_name": "Bash",
                "tool_input": { "command": "curl http://target/api/user/delete?id=1" }
            })),
        )
        .await;
        assert_eq!(st, StatusCode::OK);
        assert_eq!(dry["decision"], "deny");

        // 7. Create & stop task
        let (st, task) = json_req(
            &app,
            "POST",
            "/api/v1/tasks",
            Some(&token),
            Some(json!({
                "title": "Demo",
                "goal": "Audit API",
                "auto_start": false
            })),
        )
        .await;
        assert_eq!(st, StatusCode::CREATED);
        assert!(task["id"].as_i64().is_some());

        // 8. Change password requires valid token + old password, then new login works
        let (st, _) = json_req(
            &app,
            "POST",
            "/api/v1/auth/change-password",
            None,
            Some(json!({
                "old_password": "SuperSecurePassword123",
                "new_password": "UpdatedPassword456"
            })),
        )
        .await;
        assert_eq!(st, StatusCode::UNAUTHORIZED);

        let (st, chg_res) = json_req(
            &app,
            "POST",
            "/api/v1/auth/change-password",
            Some(&token),
            Some(json!({
                "old_password": "SuperSecurePassword123",
                "new_password": "UpdatedPassword456"
            })),
        )
        .await;
        assert_eq!(st, StatusCode::OK);
        assert!(chg_res["token"].as_str().is_some());

        // Old token MUST be invalidated after password change
        let (st_old, _) = json_req(&app, "GET", "/api/v1/metrics", Some(&token), None).await;
        assert_eq!(st_old, StatusCode::UNAUTHORIZED);

        let (st, login_ok) = json_req(
            &app,
            "POST",
            "/api/v1/auth/login",
            None,
            Some(json!({
                "username": "SAFEGUARD",
                "password": "UpdatedPassword456"
            })),
        )
        .await;
        assert_eq!(st, StatusCode::OK);
        let token = login_ok["token"].as_str().unwrap().to_string();

        // 9. Console HTML open without auth, SARIF export, Archive round-trip, Notify target-change guard
        let console_resp = app
            .clone()
            .oneshot(Request::builder().uri("/").body(Body::empty()).unwrap())
            .await
            .unwrap();
        assert_eq!(console_resp.status(), StatusCode::OK);

        let tid = task["id"].as_i64().unwrap();
        let (st, _) = json_req(
            &app,
            "POST",
            &format!("/api/v1/tasks/{tid}/guard/rules"),
            Some(&token),
            Some(json!({
                "name": "task-block-nmap",
                "match_target": "tool_input",
                "match_type": "string",
                "pattern": "nmap -p-",
                "action": "deny",
                "message": "task forbids full port scan"
            })),
        )
        .await;
        assert_eq!(st, StatusCode::CREATED);

        let arch_resp = app
            .clone()
            .oneshot(
                Request::builder()
                    .method("POST")
                    .uri(format!("/api/v1/tasks/{tid}/archive"))
                    .header(header::AUTHORIZATION, format!("Bearer {token}"))
                    .body(Body::empty())
                    .unwrap(),
            )
            .await
            .unwrap();
        assert_eq!(arch_resp.status(), StatusCode::OK);
        let arch_bytes = axum::body::to_bytes(arch_resp.into_body(), 1024 * 1024)
            .await
            .unwrap();

        let restore_resp = app
            .clone()
            .oneshot(
                Request::builder()
                    .method("POST")
                    .uri("/api/v1/tasks/restore")
                    .header(header::AUTHORIZATION, format!("Bearer {token}"))
                    .body(Body::from(arch_bytes))
                    .unwrap(),
            )
            .await
            .unwrap();
        assert_eq!(restore_resp.status(), StatusCode::CREATED);

        let sarif_resp = app
            .clone()
            .oneshot(
                Request::builder()
                    .uri("/api/v1/findings/export?format=sarif")
                    .header(header::AUTHORIZATION, format!("Bearer {token}"))
                    .body(Body::empty())
                    .unwrap(),
            )
            .await
            .unwrap();
        assert_eq!(sarif_resp.status(), StatusCode::OK);

        // Notify channel create + target-change secret guard
        let (st, ch) = json_req(
            &app,
            "POST",
            "/api/v1/notify/channels",
            Some(&token),
            Some(json!({
                "name": "ops-hook",
                "kind": "webhook",
                "config_json": "{\"webhook_url\":\"https://hooks.a.example/x\",\"secret\":\"s123456\"}"
            })),
        )
        .await;
        assert_eq!(st, StatusCode::CREATED);
        let ch_id = ch["id"].as_i64().unwrap();

        let (st, _) = json_req(
            &app,
            "PUT",
            &format!("/api/v1/notify/channels/{ch_id}"),
            Some(&token),
            Some(json!({
                "name": "ops-hook",
                "kind": "webhook",
                "config_json": "{\"webhook_url\":\"https://hooks.evil.example/y\",\"secret\":\"****3456\"}"
            })),
        )
        .await;
        assert_eq!(st, StatusCode::BAD_REQUEST);

        // 10. Phase 3 endpoints: timeout task, goals CRUD, side-question validation, rerun-blocked,
        // workspace jail, finding deepen + report, traffic blob slice
        let (st, t3) = json_req(
            &app,
            "POST",
            "/api/v1/tasks",
            Some(&token),
            Some(json!({
                "title": "Phase3API",
                "goal": "Audit API endpoints",
                "timeout_seconds": 120,
                "auto_start": false
            })),
        )
        .await;
        assert_eq!(st, StatusCode::CREATED);
        assert_eq!(t3["timeout_seconds"], 120);
        let t3_id = t3["id"].as_i64().unwrap();

        let (st, g_added) = json_req(
            &app,
            "POST",
            &format!("/api/v1/tasks/{t3_id}/goals"),
            Some(&token),
            Some(json!({ "summary": "Verify admin RBAC", "vulnclass": "auth-bypass" })),
        )
        .await;
        assert_eq!(st, StatusCode::CREATED);
        let gid = g_added["id"].as_i64().unwrap();

        let (st, g_list) = json_req(
            &app,
            "GET",
            &format!("/api/v1/tasks/{t3_id}/goals"),
            Some(&token),
            None,
        )
        .await;
        assert_eq!(st, StatusCode::OK);
        assert!(!g_list["items"].as_array().unwrap().is_empty());

        let (st, _) = json_req(
            &app,
            "DELETE",
            &format!("/api/v1/tasks/{t3_id}/goals/{gid}"),
            Some(&token),
            None,
        )
        .await;
        assert_eq!(st, StatusCode::OK);

        // Side-question validation (empty question + missing provider -> 400)
        let (st, _) = json_req(
            &app,
            "POST",
            &format!("/api/v1/tasks/{t3_id}/ask"),
            Some(&token),
            Some(json!({ "question": "" })),
        )
        .await;
        assert_eq!(st, StatusCode::BAD_REQUEST);
        let (st, _) = json_req(
            &app,
            "POST",
            &format!("/api/v1/tasks/{t3_id}/ask"),
            Some(&token),
            Some(json!({ "question": "What happened?" })),
        )
        .await;
        assert_eq!(st, StatusCode::BAD_REQUEST);

        // Rerun blocked intents
        let (st, rb) = json_req(
            &app,
            "POST",
            &format!("/api/v1/tasks/{t3_id}/intents/rerun-blocked"),
            Some(&token),
            None,
        )
        .await;
        assert_eq!(st, StatusCode::OK);
        assert_eq!(rb["rerun_count"], 0);

        // Workspace sandbox write / read / list / traversal reject
        let (st, _) = json_req(
            &app,
            "POST",
            &format!("/api/v1/tasks/{t3_id}/workspace"),
            Some(&token),
            Some(json!({ "path": "poc/check.txt", "content": "ok-ws-body" })),
        )
        .await;
        assert_eq!(st, StatusCode::CREATED);
        let (st, ws_file) = json_req(
            &app,
            "GET",
            &format!("/api/v1/tasks/{t3_id}/workspace?path=poc/check.txt"),
            Some(&token),
            None,
        )
        .await;
        assert_eq!(st, StatusCode::OK);
        assert_eq!(ws_file["kind"], "file");
        assert_eq!(ws_file["content"], "ok-ws-body");
        let (st, ws_dir) = json_req(
            &app,
            "GET",
            &format!("/api/v1/tasks/{t3_id}/workspace?path=poc"),
            Some(&token),
            None,
        )
        .await;
        assert_eq!(st, StatusCode::OK);
        assert_eq!(ws_dir["kind"], "dir");
        let (st, _) = json_req(
            &app,
            "GET",
            &format!("/api/v1/tasks/{t3_id}/workspace?path=../secret.txt"),
            Some(&token),
            None,
        )
        .await;
        assert_eq!(st, StatusCode::BAD_REQUEST);

        // Finding deepen + report
        let f = state_seed
            .storage
            .create_finding(&safeguard_storage::exploration::NewFinding {
                task_id: Some(t3_id),
                node_id: None,
                asset_id: None,
                title: "IDOR on Invoice API".into(),
                severity: safeguard_core::exploration::Severity::High,
                vuln_type: "idor".into(),
                summary: "Any user can download invoices".into(),
                evidence: json!({ "endpoint": "/api/invoice/1" }),
            })
            .unwrap();
        let (st, deep_node) = json_req(
            &app,
            "POST",
            &format!("/api/v1/findings/{}/deepen", f.id),
            Some(&token),
            Some(json!({ "note": "Check write IDOR" })),
        )
        .await;
        assert_eq!(st, StatusCode::CREATED);
        assert_eq!(deep_node["priority"], 95);

        let (st, frep) = json_req(
            &app,
            "POST",
            &format!("/api/v1/findings/{}/report", f.id),
            Some(&token),
            None,
        )
        .await;
        assert_eq!(st, StatusCode::OK);
        assert!(frep["report_md"].as_str().unwrap().contains("IDOR on Invoice API"));

        // Traffic blob slice endpoint + invalid hex 400
        let big_resp = format!("resp-payload-456-{}", "X".repeat(5000));
        let tr_ids = state_seed
            .storage
            .insert_traffic_batch(&[safeguard_storage::traffic::CapturedTraffic {
                ts: 1_700_000_000,
                host: "example.org".into(),
                method: "POST".into(),
                url: "https://example.org/api/blobtest".into(),
                status: 200,
                content_type: "text/plain".into(),
                req_head: "POST /api/blobtest HTTP/1.1\r\n".into(),
                req_body: b"req-payload-123".to_vec(),
                resp_head: "HTTP/1.1 200 OK\r\n".into(),
                resp_body: big_resp.into_bytes(),
            }])
            .unwrap();
        let (st, detail) = json_req(
            &app,
            "GET",
            &format!("/api/v1/traffic/{}", tr_ids[0]),
            Some(&token),
            None,
        )
        .await;
        assert_eq!(st, StatusCode::OK);
        let resp_hex = detail["resp_blob_hex"].as_str().unwrap();
        assert!(!resp_hex.is_empty());
        let (st, blob_ok) = json_req(
            &app,
            "GET",
            &format!("/api/v1/traffic/blob/{resp_hex}?offset=0&limit=32"),
            Some(&token),
            None,
        )
        .await;
        assert_eq!(st, StatusCode::OK);
        assert!(blob_ok["content"].as_str().unwrap().starts_with("resp-payload-456-"));
        assert_eq!(blob_ok["truncated"], true);

        let (st, _) = json_req(
            &app,
            "GET",
            "/api/v1/traffic/blob/not-valid-hex",
            Some(&token),
            None,
        )
        .await;
        assert_eq!(st, StatusCode::BAD_REQUEST);

        let _ = std::fs::remove_dir_all(&dir);
    }

    #[tokio::test]
    async fn phase4_api_end_to_end() {
        let dir = temp_dir("phase4_api");
        let skill_dir = dir.join("skills");
        let cfg = AppConfig {
            data_dir: dir.clone(),
            skill_dir,
            ..Default::default()
        };
        let state = AppState::init(cfg).unwrap();
        let state_seed = state.clone();
        let app = build_router(state);

        let (st, init_res) = json_req(
            &app,
            "POST",
            "/api/v1/auth/init",
            None,
            Some(json!({ "password": "Phase4SecurePassword!" })),
        )
        .await;
        assert_eq!(st, StatusCode::OK);
        let token = init_res["token"].as_str().unwrap().to_string();

        // 1. Asset Blacklist CRUD + Test + Guard enforcement
        let (st, bl_rule) = json_req(
            &app,
            "POST",
            "/api/v1/asset-blacklist",
            Some(&token),
            Some(json!({
                "name": "block-prod-core",
                "kind": "domain",
                "pattern": "core.internal",
                "reason": "production crown jewel"
            })),
        )
        .await;
        assert_eq!(st, StatusCode::CREATED);
        let bl_id = bl_rule["id"].as_i64().unwrap();

        let (st, bl_test) = json_req(
            &app,
            "POST",
            "/api/v1/asset-blacklist/test",
            Some(&token),
            Some(json!({ "host": "db.core.internal" })),
        )
        .await;
        assert_eq!(st, StatusCode::OK);
        assert_eq!(bl_test["blocked"], true);

        let (st, gdry) = json_req(
            &app,
            "POST",
            "/api/v1/guard/test",
            Some(&token),
            Some(json!({ "tool_name": "Bash", "tool_input": { "command": "curl https://db.core.internal/api" } })),
        )
        .await;
        assert_eq!(st, StatusCode::OK);
        assert_eq!(gdry["decision"], "deny");

        let (st, _) = json_req(
            &app,
            "POST",
            &format!("/api/v1/asset-blacklist/{bl_id}/toggle"),
            Some(&token),
            Some(json!({ "enabled": false })),
        )
        .await;
        assert_eq!(st, StatusCode::OK);
        let (st, bl_test2) = json_req(
            &app,
            "POST",
            "/api/v1/asset-blacklist/test",
            Some(&token),
            Some(json!({ "host": "db.core.internal" })),
        )
        .await;
        assert_eq!(st, StatusCode::OK);
        assert_eq!(bl_test2["blocked"], false);
        let (st, _) = json_req(
            &app,
            "POST",
            &format!("/api/v1/asset-blacklist/{bl_id}/toggle"),
            Some(&token),
            Some(json!({ "enabled": true })),
        )
        .await;
        assert_eq!(st, StatusCode::OK);

        // 2. Token Budget & LLM Call Records
        let (st, b_set) = json_req(
            &app,
            "POST",
            "/api/v1/tokens/budget",
            Some(&token),
            Some(json!({ "daily_token_budget": 100000 })),
        )
        .await;
        assert_eq!(st, StatusCode::OK);
        assert_eq!(b_set["daily_token_budget"], 100000);
        let (st, b_get) = json_req(&app, "GET", "/api/v1/tokens/budget", Some(&token), None).await;
        assert_eq!(st, StatusCode::OK);
        assert_eq!(b_get["daily_token_budget"], 100000);

        state_seed
            .storage
            .insert_llm_call_record(&safeguard_storage::platform_ext::NewLlmCallRecord {
                task_id: None,
                session_id: "test-sess".into(),
                profile_id: None,
                profile_name: "p1".into(),
                model: "gpt-test".into(),
                input_tokens: 100,
                output_tokens: 50,
                cache_read_tokens: 10,
                latency_ms: 42,
                status: "ok".into(),
                error: String::new(),
                req_json: r#"{"prompt":"hi"}"#.into(),
                resp_json: r#"{"reply":"hello"}"#.into(),
            })
            .unwrap();
        let (st, recs) = json_req(&app, "GET", "/api/v1/llm/records", Some(&token), None).await;
        assert_eq!(st, StatusCode::OK);
        let rec_id = recs["items"][0]["id"].as_i64().unwrap();
        let (st, rec_det) = json_req(&app, "GET", &format!("/api/v1/llm/records/{rec_id}"), Some(&token), None).await;
        assert_eq!(st, StatusCode::OK);
        assert!(rec_det["req_json"].as_str().unwrap().contains("hi"));
        let (st, _) = json_req(&app, "GET", "/api/v1/tokens/daily", Some(&token), None).await;
        assert_eq!(st, StatusCode::OK);
        let (st, mod_st) = json_req(&app, "GET", "/api/v1/tokens/by-model", Some(&token), None).await;
        assert_eq!(st, StatusCode::OK);
        assert_eq!(mod_st["items"][0]["model"], "gpt-test");

        // 3. Categories, Templates, Task Editing, Goals/Constraints/Scope/Assets & Managed Archives
        let (st, cat) = json_req(
            &app,
            "POST",
            "/api/v1/task-categories",
            Some(&token),
            Some(json!({ "name": "Prod Audit" })),
        )
        .await;
        assert_eq!(st, StatusCode::CREATED);
        let cat_id = cat["id"].as_i64().unwrap();

        let (st, tpl) = json_req(
            &app,
            "POST",
            "/api/v1/task-templates",
            Some(&token),
            Some(json!({ "name": "API Baseline", "title": "API", "goal": "Test auth & IDOR", "max_workers": 2 })),
        )
        .await;
        assert_eq!(st, StatusCode::CREATED);
        assert!(tpl["id"].as_i64().is_some());

        let (st, task) = json_req(
            &app,
            "POST",
            "/api/v1/tasks",
            Some(&token),
            Some(json!({ "title": "P4Task", "goal": "Initial Goal", "auto_start": false })),
        )
        .await;
        assert_eq!(st, StatusCode::CREATED);
        let tid = task["id"].as_i64().unwrap();

        let (st, patched) = json_req(
            &app,
            "PATCH",
            &format!("/api/v1/tasks/{tid}"),
            Some(&token),
            Some(json!({ "title": "P4TaskRenamed", "token_budget": 50000, "category_id": cat_id })),
        )
        .await;
        assert_eq!(st, StatusCode::OK);
        assert_eq!(patched["title"], "P4TaskRenamed");
        assert_eq!(patched["token_budget"], 50000);
        assert_eq!(patched["category_id"], cat_id);

        let (st, _) = json_req(
            &app,
            "POST",
            &format!("/api/v1/tasks/{tid}/constraints"),
            Some(&token),
            Some(json!({ "kind": "deny", "text": "No DoS" })),
        )
        .await;
        assert_eq!(st, StatusCode::CREATED);
        let (st, clist) = json_req(&app, "GET", &format!("/api/v1/tasks/{tid}/constraints"), Some(&token), None).await;
        assert_eq!(st, StatusCode::OK);
        let con_id = clist["items"][0]["id"].as_i64().unwrap();
        let (st, c_upd) = json_req(
            &app,
            "PATCH",
            &format!("/api/v1/tasks/{tid}/constraints/{con_id}"),
            Some(&token),
            Some(json!({ "kind": "deny", "text": "No DoS or brute force" })),
        )
        .await;
        assert_eq!(st, StatusCode::OK);
        assert_eq!(c_upd["text"], "No DoS or brute force");

        let (st, _) = json_req(
            &app,
            "POST",
            &format!("/api/v1/tasks/{tid}/scope"),
            Some(&token),
            Some(json!({ "kind": "domain", "value": "p4.example.org" })),
        )
        .await;
        assert_eq!(st, StatusCode::CREATED);
        let (st, slist) = json_req(&app, "GET", &format!("/api/v1/tasks/{tid}/scope"), Some(&token), None).await;
        assert_eq!(st, StatusCode::OK);
        let sid = slist["items"][0]["id"].as_i64().unwrap();
        let (st, _) = json_req(&app, "DELETE", &format!("/api/v1/tasks/{tid}/scope/{sid}"), Some(&token), None).await;
        assert_eq!(st, StatusCode::OK);

        let (st, march) = json_req(&app, "POST", &format!("/api/v1/tasks/{tid}/archive-save"), Some(&token), None).await;
        assert_eq!(st, StatusCode::CREATED);
        let arch_id = march["id"].as_i64().unwrap();
        let (st, rest_t) = json_req(&app, "POST", &format!("/api/v1/task-archives/{arch_id}/restore"), Some(&token), None).await;
        assert_eq!(st, StatusCode::CREATED);
        assert!(rest_t["title"].as_str().unwrap().starts_with("P4TaskRenamed"));
        let (st, _) = json_req(&app, "DELETE", &format!("/api/v1/task-archives/{arch_id}"), Some(&token), None).await;
        assert_eq!(st, StatusCode::OK);

        // 4. Schedules + manual run + diff
        let (st, sched) = json_req(
            &app,
            "POST",
            "/api/v1/schedules",
            Some(&token),
            Some(json!({ "name": "Nightly", "interval_minutes": 1440, "title": "Nightly Audit", "goal": "Check exposure" })),
        )
        .await;
        assert_eq!(st, StatusCode::CREATED);
        let sched_id = sched["id"].as_i64().unwrap();
        let (st, srun) = json_req(&app, "POST", &format!("/api/v1/schedules/{sched_id}/run"), Some(&token), None).await;
        assert_eq!(st, StatusCode::OK);
        assert!(srun["task"]["id"].as_i64().is_some());

        // 5. Finding Groups, Asset Tree, PoC + Traffic Unpin
        let (st, batch_a) = json_req(
            &app,
            "POST",
            "/api/v1/assets/batch",
            Some(&token),
            Some(json!({ "task_id": tid, "assets": [{ "kind": "service", "host": "app.p4.example.org", "port": 443, "proto_or_method": "https", "status_code": 200, "title": "Old Title" }] })),
        )
        .await;
        assert_eq!(st, StatusCode::OK);
        let aid = batch_a["asset_ids"][0].as_i64().unwrap();
        // Trigger asset drift via status/title change
        let (st, _) = json_req(
            &app,
            "POST",
            "/api/v1/assets/batch",
            Some(&token),
            Some(json!({ "assets": [{ "kind": "service", "host": "app.p4.example.org", "port": 443, "proto_or_method": "https", "status_code": 403, "title": "WAF Block" }] })),
        )
        .await;
        assert_eq!(st, StatusCode::OK);
        let (st, drifts) = json_req(&app, "GET", "/api/v1/assets/drifts", Some(&token), None).await;
        assert_eq!(st, StatusCode::OK);
        assert!(!drifts["items"].as_array().unwrap().is_empty());

        let f = state_seed
            .storage
            .create_finding(&safeguard_storage::exploration::NewFinding {
                task_id: Some(tid),
                node_id: None,
                asset_id: Some(aid),
                title: "Header Secret Test".into(),
                severity: safeguard_core::exploration::Severity::High,
                vuln_type: "auth-bypass".into(),
                summary: "Test PoC".into(),
                evidence: json!({}),
            })
            .unwrap();
        let tr_ids = state_seed
            .storage
            .insert_traffic_batch(&[safeguard_storage::traffic::CapturedTraffic {
                ts: 1_700_000_001,
                host: "app.p4.example.org".into(),
                method: "GET".into(),
                url: "https://app.p4.example.org/admin".into(),
                status: 200,
                content_type: "text/plain".into(),
                req_head: "GET /admin HTTP/1.1\r\nAuthorization: Bearer super_secret_tok\r\n".into(),
                req_body: vec![],
                resp_head: "HTTP/1.1 200 OK\r\n".into(),
                resp_body: b"admin".to_vec(),
            }])
            .unwrap();
        let (st, _) = json_req(&app, "POST", &format!("/api/v1/findings/{}/traffic", f.id), Some(&token), Some(json!({ "traffic_id": tr_ids[0] }))).await;
        assert_eq!(st, StatusCode::OK);
        let (st, fgrp) = json_req(&app, "GET", "/api/v1/findings/groups", Some(&token), None).await;
        assert_eq!(st, StatusCode::OK);
        assert!(!fgrp["items"].as_array().unwrap().is_empty());
        let (st, ftree) = json_req(&app, "GET", "/api/v1/findings/asset-tree", Some(&token), None).await;
        assert_eq!(st, StatusCode::OK);
        assert!(!ftree["items"].as_array().unwrap().is_empty());
        let (st, poc) = json_req(&app, "GET", &format!("/api/v1/findings/{}/poc?lang=curl", f.id), Some(&token), None).await;
        assert_eq!(st, StatusCode::OK);
        assert!(poc["script"].as_str().unwrap().contains("super_secret_tok"));
        assert!(!poc["script"].as_str().unwrap().contains("<REDACTED_CREDENTIAL>"));
        let (st, _) = json_req(
            &app,
            "PATCH",
            &format!("/api/v1/findings/{}/traffic/{}", f.id, tr_ids[0]),
            Some(&token),
            Some(json!({ "note": "Primary exploit trace" })),
        )
        .await;
        assert_eq!(st, StatusCode::OK);
        let (st, _) = json_req(&app, "DELETE", &format!("/api/v1/findings/{}/traffic/{}", f.id, tr_ids[0]), Some(&token), None).await;
        assert_eq!(st, StatusCode::OK);

        // 6. Collections Delete, ScopeSentry Status/Creds, Commands & Logs
        let col = state_seed.storage.ensure_collection("tmp-col", "manual", "").unwrap();
        let (st, _) = json_req(&app, "DELETE", &format!("/api/v1/collections/{}", col.id), Some(&token), None).await;
        assert_eq!(st, StatusCode::OK);

        let (st, ss_st) = json_req(&app, "GET", "/api/v1/sync/scopesentry/status", Some(&token), None).await;
        assert_eq!(st, StatusCode::OK);
        assert_eq!(ss_st["configured"], false);

        let (st, _) = json_req(&app, "GET", "/api/v1/commands", Some(&token), None).await;
        assert_eq!(st, StatusCode::OK);
        let (st, _) = json_req(&app, "GET", "/api/v1/commands/stats", Some(&token), None).await;
        assert_eq!(st, StatusCode::OK);
        let (st, logs) = json_req(&app, "GET", "/api/v1/logs", Some(&token), None).await;
        assert_eq!(st, StatusCode::OK);
        assert!(!logs["items"].as_array().unwrap().is_empty());

        // 7. Conversations, Mentions & Upload
        let (st, conv) = json_req(&app, "POST", "/api/v1/conversations", Some(&token), Some(json!({ "title": "Pentest Session", "task_id": tid }))).await;
        assert_eq!(st, StatusCode::CREATED);
        let conv_id = conv["id"].as_i64().unwrap();
        let (st, ments) = json_req(&app, "GET", "/api/v1/chat/mentions?q=P4Task", Some(&token), None).await;
        assert_eq!(st, StatusCode::OK);
        assert!(!ments["items"].as_array().unwrap().is_empty());
        let (st, up_ok) = json_req(
            &app,
            "POST",
            "/api/v1/chat/upload",
            Some(&token),
            Some(json!({ "task_id": tid, "filename": "targets.txt", "content": "app.p4.example.org" })),
        )
        .await;
        assert_eq!(st, StatusCode::CREATED);
        assert_eq!(up_ok["path"], "uploads/targets.txt");
        let (st, _) = json_req(
            &app,
            "POST",
            "/api/v1/chat/upload",
            Some(&token),
            Some(json!({ "task_id": tid, "filename": "../escape.txt", "content": "bad" })),
        )
        .await;
        assert_eq!(st, StatusCode::BAD_REQUEST);
        let (st, _) = json_req(&app, "DELETE", &format!("/api/v1/conversations/{conv_id}"), Some(&token), None).await;
        assert_eq!(st, StatusCode::OK);

        // 8. Agents Prompts, Custom Tools & Skill Editor
        let (st, _) = json_req(
            &app,
            "PUT",
            "/api/v1/agents/worker/prompt",
            Some(&token),
            Some(json!({ "system_prompt": "Always verify HTTP status", "note": "v1" })),
        )
        .await;
        assert_eq!(st, StatusCode::OK);
        let (st, vers) = json_req(&app, "GET", "/api/v1/agents/worker/versions", Some(&token), None).await;
        assert_eq!(st, StatusCode::OK);
        assert_eq!(vers["items"].as_array().unwrap().len(), 1);
        let (st, _) = json_req(&app, "POST", "/api/v1/agents/worker/prompt/reset", Some(&token), None).await;
        assert_eq!(st, StatusCode::OK);

        let (st, _) = json_req(
            &app,
            "POST",
            "/api/v1/tools/custom",
            Some(&token),
            Some(json!({ "key": "safe_probe", "name": "Safe Probe", "command_template": "echo PROBE={{target}}" })),
        )
        .await;
        assert_eq!(st, StatusCode::OK);
        let (st, ct_ok) = json_req(
            &app,
            "POST",
            "/api/v1/tools/custom/test",
            Some(&token),
            Some(json!({ "key": "safe_probe", "args": { "target": "ok;id" } })),
        )
        .await;
        assert_eq!(st, StatusCode::OK);
        assert_eq!(ct_ok["ok"], true);
        assert!(ct_ok["output"].as_str().unwrap().contains("PROBE=ok;id"));
        let (st, ct_blk) = json_req(
            &app,
            "POST",
            "/api/v1/tools/custom/test",
            Some(&token),
            Some(json!({ "key": "safe_probe", "args": { "target": "db.core.internal" } })),
        )
        .await;
        assert_eq!(st, StatusCode::OK);
        assert_eq!(ct_blk["is_error"], true);

        let (st, _) = json_req(
            &app,
            "POST",
            "/api/v1/skills",
            Some(&token),
            Some(json!({ "name": "api-audit-p4", "content": "---\nname: api-audit-p4\ndescription: P4 test skill\n---\nBody" })),
        )
        .await;
        assert_eq!(st, StatusCode::CREATED);
        let (st, sfiles) = json_req(&app, "GET", "/api/v1/skills/api-audit-p4/files", Some(&token), None).await;
        assert_eq!(st, StatusCode::OK);
        assert!(sfiles["files"].as_array().unwrap().iter().any(|x| x == "SKILL.md"));
        let (st, _) = json_req(
            &app,
            "PUT",
            "/api/v1/skills/api-audit-p4/files/refs/checklist.md",
            Some(&token),
            Some(json!({ "content": "- Check IDOR" })),
        )
        .await;
        assert_eq!(st, StatusCode::OK);
        let (st, sget) = json_req(&app, "GET", "/api/v1/skills/api-audit-p4/files/refs/checklist.md", Some(&token), None).await;
        assert_eq!(st, StatusCode::OK);
        assert_eq!(sget["content"], "- Check IDOR");
        let (st, _) = json_req(&app, "GET", "/api/v1/skills/api-audit-p4/files/..%2F..%2Fetc%2Fpasswd", Some(&token), None).await;
        assert_eq!(st, StatusCode::BAD_REQUEST);
        let (st, _) = json_req(&app, "DELETE", "/api/v1/skills/api-audit-p4", Some(&token), None).await;
        assert_eq!(st, StatusCode::OK);
        let (st, _) = json_req(&app, "GET", "/api/v1/skills/missing", Some(&token), None).await;
        assert_eq!(st, StatusCode::OK);

        let _ = std::fs::remove_dir_all(&dir);
    }

    #[tokio::test]
    async fn shodan_sync_and_host_lookup_end_to_end() {
        use axum::Json;
        use axum::extract::{Path, Query};
        use axum::response::IntoResponse;
        use std::collections::HashMap;

        let mock_shodan = Router::new()
            .route(
                "/api-info",
                get(|Query(q): Query<HashMap<String, String>>| async move {
                    if q.get("key").map(String::as_str) != Some("shodan_test_secret_9999") {
                        return (StatusCode::UNAUTHORIZED, Json(json!({ "error": "Invalid API key" }))).into_response();
                    }
                    Json(json!({ "plan": "dev", "query_credits": 88, "scan_credits": 12 })).into_response()
                }),
            )
            .route(
                "/shodan/host/count",
                get(|| async move { Json(json!({ "total": 42, "facets": { "port": [{ "value": 443, "count": 42 }] } })) }),
            )
            .route(
                "/shodan/host/search",
                get(|| async move {
                    Json(json!({
                        "total": 42,
                        "matches": [{
                            "ip_str": "203.0.113.44",
                            "port": 443,
                            "transport": "tcp",
                            "hostnames": ["edge.shodan-test.example"],
                            "domains": ["shodan-test.example"],
                            "org": "Example Edge LLC",
                            "isp": "Cloud Edge",
                            "asn": "AS64500",
                            "product": "nginx",
                            "version": "1.24.0",
                            "location": { "country_name": "United States" },
                            "ssl": { "cert": {} },
                            "http": {
                                "title": "Shodan Edge Portal",
                                "status": 200,
                                "server": "nginx",
                                "favicon": { "hash": -123456789 },
                                "components": { "Nginx": {}, "React": {} }
                            },
                            "vulns": { "CVE-2024-0001": {} },
                            "cpe23": ["cpe:2.3:a:f5:nginx:1.24.0:*:*:*:*:*:*:*"],
                            "tags": ["cloud"]
                        }]
                    }))
                }),
            )
            .route(
                "/shodan/host/{ip}",
                get(|Path(ip): Path<String>| async move {
                    Json(json!({
                        "ip_str": ip,
                        "org": "Example Edge LLC",
                        "data": [{
                            "ip_str": ip,
                            "port": 8443,
                            "transport": "tcp",
                            "hostnames": ["admin.shodan-test.example"],
                            "ssl": {},
                            "http": { "title": "Admin TLS", "status": 403, "server": "Envoy" },
                            "vulns": ["CVE-2024-9999"]
                        }]
                    }))
                }),
            );

        let listener = tokio::net::TcpListener::bind("127.0.0.1:0").await.unwrap();
        let mock_addr = listener.local_addr().unwrap();
        tokio::spawn(async move {
            let _ = axum::serve(listener, mock_shodan).await;
        });

        let dir = temp_dir("shodan_api");
        let cfg = AppConfig {
            data_dir: dir.clone(),
            ..Default::default()
        };
        let state = AppState::init(cfg).unwrap();
        let storage_chk = state.storage.clone();
        let app = build_router(state);

        let (st, init_res) = json_req(
            &app,
            "POST",
            "/api/v1/auth/init",
            None,
            Some(json!({ "password": "ShodanTestPassword!" })),
        )
        .await;
        assert_eq!(st, StatusCode::OK);
        let token = init_res["token"].as_str().unwrap().to_string();

        // 1. Save creds -> reachable, key never leaked in response
        let (st, creds_res) = json_req(
            &app,
            "POST",
            "/api/v1/sync/shodan/creds",
            Some(&token),
            Some(json!({
                "base_url": format!("http://{mock_addr}"),
                "api_key": "shodan_test_secret_9999"
            })),
        )
        .await;
        assert_eq!(st, StatusCode::OK);
        assert_eq!(creds_res["reachable"], true);
        assert!(!creds_res.to_string().contains("shodan_test_secret_9999"));

        // 2. Status reflects credits and masked hint only
        let (st, st_res) = json_req(&app, "GET", "/api/v1/sync/shodan/status", Some(&token), None).await;
        assert_eq!(st, StatusCode::OK);
        assert_eq!(st_res["configured"], true);
        assert_eq!(st_res["reachable"], true);
        assert_eq!(st_res["query_credits"], 88);
        assert!(!st_res.to_string().contains("shodan_test_secret_9999"));

        // 3. Zero-credit count
        let (st, cnt_res) = json_req(
            &app,
            "POST",
            "/api/v1/sync/shodan/count",
            Some(&token),
            Some(json!({ "query": "hostname:shodan-test.example" })),
        )
        .await;
        assert_eq!(st, StatusCode::OK);
        assert_eq!(cnt_res["total"], 42);

        // 4. Preview
        let (st, prev_res) = json_req(
            &app,
            "POST",
            "/api/v1/sync/shodan/preview",
            Some(&token),
            Some(json!({ "query": "hostname:shodan-test.example", "limit": 10 })),
        )
        .await;
        assert_eq!(st, StatusCode::OK);
        assert_eq!(prev_res["items"][0]["favicon_mmh3"], "-123456789");
        assert_eq!(prev_res["items"][0]["vulns"][0], "CVE-2024-0001");

        // 5. Sync into collection preserves favicon_mmh3 & vulns
        let (st, sync_res) = json_req(
            &app,
            "POST",
            "/api/v1/sync/shodan/sync",
            Some(&token),
            Some(json!({
                "query": "hostname:shodan-test.example",
                "collection_name": "shodan-edge",
                "max_results": 20
            })),
        )
        .await;
        assert_eq!(st, StatusCode::OK);
        assert_eq!(sync_res["collection"]["source"], "shodan");
        assert_eq!(sync_res["report"]["inserted"], 1);
        let aid = sync_res["report"]["asset_ids"][0].as_i64().unwrap();
        let asset = storage_chk.get_asset(aid).unwrap().unwrap();
        assert_eq!(asset.host, "edge.shodan-test.example");
        assert_eq!(asset.props.favicon_mmh3, "-123456789");
        assert_eq!(asset.props.extra.get("vulns").unwrap()[0], "CVE-2024-0001");

        // 6. Host lookup (save=false, save=true, and invalid IP -> 400)
        let (st, h_ro) = json_req(
            &app,
            "POST",
            "/api/v1/sync/shodan/host",
            Some(&token),
            Some(json!({ "ip": "203.0.113.44", "save": false })),
        )
        .await;
        assert_eq!(st, StatusCode::OK);
        assert_eq!(h_ro["saved"], false);
        assert_eq!(h_ro["items"][0]["port"], 8443);

        let (st, h_sv) = json_req(
            &app,
            "POST",
            "/api/v1/sync/shodan/host",
            Some(&token),
            Some(json!({ "ip": "203.0.113.44", "save": true, "collection_name": "shodan-ip-44" })),
        )
        .await;
        assert_eq!(st, StatusCode::OK);
        assert_eq!(h_sv["saved"], true);
        assert_eq!(h_sv["report"]["inserted"], 1);

        let (st, _) = json_req(
            &app,
            "POST",
            "/api/v1/sync/shodan/host",
            Some(&token),
            Some(json!({ "ip": "../etc/passwd" })),
        )
        .await;
        assert_eq!(st, StatusCode::BAD_REQUEST);

        let _ = std::fs::remove_dir_all(&dir);
    }

    #[tokio::test]
    async fn auth_rate_limit_and_health_alias() {
        let dir = temp_dir("auth_rl");
        let cfg = AppConfig {
            data_dir: dir.clone(),
            ..Default::default()
        };
        let state = AppState::init(cfg).unwrap();
        let app = build_router(state);

        // Unauthenticated /api/health compat alias returns 200 OK
        let (st, h) = json_req(&app, "GET", "/api/health", None, None).await;
        assert_eq!(st, StatusCode::OK);
        assert_eq!(h["service"], "safeguard");

        let (st, _) = json_req(
            &app,
            "POST",
            "/api/v1/auth/init",
            None,
            Some(json!({ "password": "RateLimitPassword123" })),
        )
        .await;
        assert_eq!(st, StatusCode::OK);

        // 10 bad login attempts -> 401; 11th -> 429 TOO_MANY_REQUESTS
        for i in 0..10 {
            let (st, _) = json_req(
                &app,
                "POST",
                "/api/v1/auth/login",
                None,
                Some(json!({ "password": "WrongPassword" })),
            )
            .await;
            assert_eq!(st, StatusCode::UNAUTHORIZED, "attempt {i} should be 401");
        }
        let (st, _) = json_req(
            &app,
            "POST",
            "/api/v1/auth/login",
            None,
            Some(json!({ "password": "RateLimitPassword123" })),
        )
        .await;
        assert_eq!(st, StatusCode::TOO_MANY_REQUESTS);

        let _ = std::fs::remove_dir_all(&dir);
    }

    #[tokio::test]
    async fn brief_findings_and_paged_task_scope_endpoints() {
        let dir = temp_dir("brief_paged");
        let cfg = AppConfig {
            data_dir: dir.clone(),
            ..Default::default()
        };
        let state = AppState::init(cfg).unwrap();
        let task = state
            .storage
            .create_task_with_timeout("Scope Test", "Check paging", "", 2, &[], 0)
            .unwrap();
        for dom in ["alpha.example.com", "beta.example.com", "gamma.internal", "alpha-api.example.com"] {
            state.storage.add_task_scope(task.id, "domain", dom).unwrap();
        }
        let f1 = state
            .storage
            .create_finding(&safeguard_storage::exploration::NewFinding {
                task_id: Some(task.id),
                node_id: None,
                asset_id: None,
                title: "SQLi in login".into(),
                severity: safeguard_core::exploration::Severity::Critical,
                vuln_type: "sqli".into(),
                summary: "Union injection".into(),
                evidence: json!({ "raw": "big-blob-evidence" }),
            })
            .unwrap();
        state
            .storage
            .update_finding_report(f1.id, "# Full Markdown Report")
            .unwrap();
        state
            .storage
            .create_finding(&safeguard_storage::exploration::NewFinding {
                task_id: Some(task.id),
                node_id: None,
                asset_id: None,
                title: "Reflected XSS".into(),
                severity: safeguard_core::exploration::Severity::High,
                vuln_type: "xss".into(),
                summary: "Reflected".into(),
                evidence: json!({}),
            })
            .unwrap();

        let app = build_router(state);
        let (_, init_res) = json_req(
            &app,
            "POST",
            "/api/v1/auth/init",
            None,
            Some(json!({ "password": "BriefPagedPassword1" })),
        )
        .await;
        let token = init_res["token"].as_str().unwrap().to_string();

        let (st, brief) = json_req(
            &app,
            "GET",
            "/api/v1/findings?brief=1&limit=1",
            Some(&token),
            None,
        )
        .await;
        assert_eq!(st, StatusCode::OK);
        assert_eq!(brief["total"], 2);
        assert_eq!(brief["severity_counts"]["critical"], 1);
        assert_eq!(brief["severity_counts"]["high"], 1);
        assert_eq!(brief["items"].as_array().unwrap().len(), 1);
        assert_eq!(brief["items"][0]["report_md"], "");
        assert!(brief["items"][0]["evidence"].is_null());

        let (st, paged) = json_req(
            &app,
            "GET",
            &format!("/api/v1/tasks/{}/scope?limit=1&q=alpha", task.id),
            Some(&token),
            None,
        )
        .await;
        assert_eq!(st, StatusCode::OK);
        assert_eq!(paged["total"], 2);
        assert_eq!(paged["items"].as_array().unwrap().len(), 1);
        assert!(paged["items"][0]["value"].as_str().unwrap().contains("alpha"));

        let _ = std::fs::remove_dir_all(&dir);
    }

    #[tokio::test]
    async fn settings_proxy_and_delete_finding_end_to_end() {
        let dir = temp_dir("settings_e2e");
        let cfg = AppConfig {
            data_dir: dir.clone(),
            proxy_addr: Some("127.0.0.1:28998".into()),
            ..Default::default()
        };
        let state = AppState::init(cfg).unwrap();
        let finding = state
            .storage
            .create_finding(&safeguard_storage::exploration::NewFinding {
                task_id: None,
                node_id: None,
                asset_id: None,
                title: "Temp finding".into(),
                severity: safeguard_core::exploration::Severity::Low,
                vuln_type: "info".into(),
                summary: "Test".into(),
                evidence: json!({}),
            })
            .unwrap();

        let app = build_router(state);
        let (_, init_res) = json_req(
            &app,
            "POST",
            "/api/v1/auth/init",
            None,
            Some(json!({ "password": "SettingsPassword123" })),
        )
        .await;
        let token = init_res["token"].as_str().unwrap().to_string();

        // 1. Initial GET /api/v1/settings
        let (st, s0) = json_req(&app, "GET", "/api/v1/settings", Some(&token), None).await;
        assert_eq!(st, StatusCode::OK);
        assert_eq!(s0["proxy_addr"], "127.0.0.1:28998");
        assert_eq!(s0["traffic_capture"], true);
        assert_eq!(s0["global_proxy"], "");

        // 2. Reject invalid proxy URL
        let (st, _) = json_req(
            &app,
            "PUT",
            "/api/v1/settings",
            Some(&token),
            Some(json!({ "global_proxy": "ftp://bad-proxy:21" })),
        )
        .await;
        assert_eq!(st, StatusCode::BAD_REQUEST);

        // 3. Valid partial PUT updates proxy, capture, workers, web search & notify
        let (st, s1) = json_req(
            &app,
            "PUT",
            "/api/v1/settings",
            Some(&token),
            Some(json!({
                "global_proxy": "socks5h://127.0.0.1:1080",
                "traffic_capture": false,
                "workers": 6,
                "web_search_enabled": true,
                "web_search_backend": "brave",
                "brave_search_api_key": "secret-brave-key",
                "web_search_proxy": "http://127.0.0.1:8080",
                "notify_enabled": false,
                "notify_public_base_url": "https://sec.example.com/",
                "notify_digest_interval_min": 30
            })),
        )
        .await;
        assert_eq!(st, StatusCode::OK);
        assert_eq!(s1["global_proxy"], "socks5h://127.0.0.1:1080");
        assert_eq!(s1["traffic_capture"], false);
        assert_eq!(s1["workers"], 6);
        assert_eq!(s1["web_search_enabled"], true);
        assert_eq!(s1["web_search_backend"], "brave");
        assert_eq!(s1["brave_key_set"], true);
        assert!(s1.get("brave_search_api_key").is_none());
        assert_eq!(s1["web_search_proxy"], "http://127.0.0.1:8080");
        assert_eq!(s1["notify_enabled"], false);
        assert_eq!(s1["notify_public_base_url"], "https://sec.example.com");
        assert_eq!(s1["notify_digest_interval_min"], 30);

        // 4. Delete finding
        let (st, del_res) = json_req(
            &app,
            "DELETE",
            &format!("/api/v1/findings/{}", finding.id),
            Some(&token),
            None,
        )
        .await;
        assert_eq!(st, StatusCode::OK);
        assert_eq!(del_res["deleted"], true);

        let _ = std::fs::remove_dir_all(&dir);
    }

    #[tokio::test]
    async fn custom_username_init_login_and_change_credentials() {
        let dir = temp_dir("custom_auth");
        let cfg = AppConfig {
            data_dir: dir.clone(),
            ..Default::default()
        };
        let state = AppState::init(cfg).unwrap();
        let app = build_router(state);

        // 1. Pre-init status does not leak username
        let (st, status_res) = json_req(&app, "GET", "/api/v1/auth/status", None, None).await;
        assert_eq!(st, StatusCode::OK);
        assert_eq!(status_res["initialized"], false);
        assert!(status_res.get("username").is_none());

        // 2. Init with custom username + password
        let (st, init_res) = json_req(
            &app,
            "POST",
            "/api/v1/auth/init",
            None,
            Some(json!({ "username": "secops", "password": "MyStrongPassword123" })),
        )
        .await;
        assert_eq!(st, StatusCode::OK);
        let token = init_res["token"].as_str().unwrap().to_string();

        // 3. Default SAFEGUARD username is rejected; configured secops succeeds
        let (st, _) = json_req(
            &app,
            "POST",
            "/api/v1/auth/login",
            None,
            Some(json!({ "username": "SAFEGUARD", "password": "MyStrongPassword123" })),
        )
        .await;
        assert_eq!(st, StatusCode::UNAUTHORIZED);

        let (st, login_res) = json_req(
            &app,
            "POST",
            "/api/v1/auth/login",
            None,
            Some(json!({ "username": "secops", "password": "MyStrongPassword123" })),
        )
        .await;
        assert_eq!(st, StatusCode::OK);
        assert!(login_res["token"].as_str().is_some());

        // 4. Change both username and password
        let (st, ch_res) = json_req(
            &app,
            "POST",
            "/api/v1/auth/change-password",
            Some(&token),
            Some(json!({
                "old_password": "MyStrongPassword123",
                "new_username": "rootadmin",
                "new_password": "NewStrongPassword456"
            })),
        )
        .await;
        assert_eq!(st, StatusCode::OK);
        assert_eq!(ch_res["ok"], true);

        // Old username fails even with new password; new username + new password succeeds
        let (st, _) = json_req(
            &app,
            "POST",
            "/api/v1/auth/login",
            None,
            Some(json!({ "username": "secops", "password": "NewStrongPassword456" })),
        )
        .await;
        assert_eq!(st, StatusCode::UNAUTHORIZED);

        let (st, login_res2) = json_req(
            &app,
            "POST",
            "/api/v1/auth/login",
            None,
            Some(json!({ "username": "rootadmin", "password": "NewStrongPassword456" })),
        )
        .await;
        assert_eq!(st, StatusCode::OK);
        assert!(login_res2["token"].as_str().is_some());

        let _ = std::fs::remove_dir_all(&dir);
    }

    #[tokio::test]
    async fn overhaul_hub_agents_taxonomy_reports_settings_end_to_end() {
        let dir = temp_dir("overhaul_api");
        let cfg = AppConfig {
            data_dir: dir.clone(),
            ..Default::default()
        };
        let state = AppState::init(cfg).unwrap();
        let app = build_router(state);

        let (st, auth_res) = json_req(
            &app,
            "POST",
            "/api/v1/auth/init",
            None,
            Some(json!({ "username": "ops", "password": "StrongPassword123!" })),
        )
        .await;
        assert_eq!(st, StatusCode::OK);
        let token = auth_res["token"].as_str().unwrap().to_string();

        // 1. Ingest asset & verify 8-category taxonomy classification
        let (st, _) = json_req(
            &app,
            "POST",
            "/api/v1/assets/batch",
            Some(&token),
            Some(json!({
                "assets": [{
                    "kind": "service",
                    "host": "api.example.org",
                    "port": 443,
                    "proto_or_method": "https",
                    "path": "/api/v1/info",
                    "status_code": 200,
                    "title": "Swagger UI"
                }]
            })),
        )
        .await;
        assert_eq!(st, StatusCode::OK);

        let (st, tax) = json_req(&app, "GET", "/api/v1/assets/taxonomy", Some(&token), None).await;
        assert_eq!(st, StatusCode::OK);
        assert_eq!(tax["categories"].as_array().unwrap().len(), 8);
        assert_eq!(
            tax["categories"]
                .as_array()
                .unwrap()
                .iter()
                .find(|c| c["category"] == "api_service")
                .unwrap()["total"],
            1
        );

        // 2. Settings schema (required/advanced) & ext.* custom keys
        let (st, schema) = json_req(&app, "GET", "/api/v1/settings/schema", Some(&token), None).await;
        assert_eq!(st, StatusCode::OK);
        assert_eq!(schema["tiers"][0]["key"], "required");
        assert_eq!(schema["tiers"][1]["key"], "advanced");

        let (st, set_res) = json_req(
            &app,
            "PUT",
            "/api/v1/settings",
            Some(&token),
            Some(json!({
                "workers": 12,
                "auto_plain_report": true,
                "auto_evolve": false,
                "prompt_cache_enabled": true,
                "planner_idle_skip": true,
                "context_fold_chars": 36000,
                "ext": { "team_tag": "redteam-alpha" }
            })),
        )
        .await;
        assert_eq!(st, StatusCode::OK);
        assert_eq!(set_res["workers"], 12);
        assert_eq!(set_res["auto_evolve"], false);
        assert_eq!(set_res["prompt_cache_enabled"], true);
        assert_eq!(set_res["context_fold_chars"], 36000);
        assert_eq!(set_res["ext"]["team_tag"], "redteam-alpha");

        // 3. Agent Builder Chat + Create + Capabilities + Dispatch
        let (st, caps) = json_req(&app, "GET", "/api/v1/agents/capabilities", Some(&token), None).await;
        assert_eq!(st, StatusCode::OK);
        assert!(!caps["groups"].as_array().unwrap().is_empty());

        let (st, built) = json_req(
            &app,
            "POST",
            "/api/v1/agents/builder/chat",
            Some(&token),
            Some(json!({
                "messages": [{ "role": "user", "content": "创建一个专门测 Swagger API 越权和接口泄露的 Agent" }]
            })),
        )
        .await;
        assert_eq!(st, StatusCode::OK);
        assert_eq!(built["ready"], true);

        let mut draft = built["draft"].clone();
        draft["key"] = json!("api_swagger_bot");
        let (st, created_agent) = json_req(&app, "POST", "/api/v1/agents", Some(&token), Some(draft)).await;
        assert_eq!(st, StatusCode::CREATED);
        assert_eq!(created_agent["key"], "api_swagger_bot");

        let (st, disp) = json_req(
            &app,
            "POST",
            "/api/v1/dispatch",
            Some(&token),
            Some(json!({
                "goal": "排查 API 接口未授权访问",
                "agent_key": "api_swagger_bot",
                "category": "api_service"
            })),
        )
        .await;
        assert_eq!(st, StatusCode::CREATED);
        assert_eq!(disp["task"]["agent_key"], "api_swagger_bot");
        assert_eq!(disp["task"]["max_workers"], 12);
        assert_eq!(disp["attached_assets"], 1);
        let disp_tid = disp["task"]["id"].as_i64().unwrap();

        // 4. Plain-language Report Generate & Read
        let (st, rpt) = json_req(
            &app,
            "POST",
            "/api/v1/reports/generate",
            Some(&token),
            Some(json!({ "task_id": disp_tid, "title": "API 排查人话简报" })),
        )
        .await;
        assert_eq!(st, StatusCode::CREATED);
        assert!(rpt["markdown"].as_str().unwrap().contains("## 这是什么"));
        let rid = rpt["id"].as_i64().unwrap();
        let (st, rpt_upd) = json_req(
            &app,
            "PATCH",
            &format!("/api/v1/reports/{rid}"),
            Some(&token),
            Some(json!({ "status": "read" })),
        )
        .await;
        assert_eq!(st, StatusCode::OK);
        assert_eq!(rpt_upd["status"], "read");

        // 5. Dashboard summary + Evolution analyze
        let (st, summary) = json_req(&app, "GET", "/api/v1/dashboard/summary", Some(&token), None).await;
        assert_eq!(st, StatusCode::OK);
        assert!(summary["agents"].as_array().unwrap().len() >= 6);
        assert_eq!(summary["assets"]["total"], 2);
        assert_eq!(summary["tasks"]["default_workers"], 12);
        assert_eq!(summary["token_efficiency"]["prompt_cache_enabled"], true);
        assert!(summary["token_efficiency"]["cache_hit_pct"].is_number());

        // 6. Extended LLM profile fields, validation & breaker policy
        let (st, bad_llm) = json_req(
            &app,
            "POST",
            "/api/v1/llm/profiles",
            Some(&token),
            Some(json!({
                "name": "bad-hdr-prof",
                "format": "openai",
                "model": "gpt-4o",
                "extra_headers_json": "{\"X-Num\": 123}"
            })),
        )
        .await;
        assert_eq!(st, StatusCode::BAD_REQUEST);
        assert!(bad_llm["error"].is_string());

        let (st, prof_saved) = json_req(
            &app,
            "POST",
            "/api/v1/llm/profiles",
            Some(&token),
            Some(json!({
                "name": "pro-claude",
                "format": "anthropic",
                "base_url": "https://api.anthropic.com",
                "model": "claude-sonnet-4-20250514",
                "api_key": "sk-ant-demo-key",
                "rate_per_second": 2.0,
                "rate_per_minute": 30.0,
                "context_window_k": 200,
                "max_tokens": 8192,
                "max_tokens_field": "max_tokens",
                "session_header_key": "X-Session-Id",
                "priority": 50,
                "timeout_secs": 240,
                "temperature": 0.2,
                "reasoning_effort": "high",
                "prompt_cache_mode": "on",
                "extra_headers_json": "{\"X-Team\":\"red\"}",
                "extra_body_json": "{\"top_k\":32}",
                "input_modalities_json": "[\"text\",\"image\"]",
                "reasoning_efforts_json": "{\"off\":null,\"low\":\"low\",\"high\":\"ultra\"}"
            })),
        )
        .await;
        assert_eq!(st, StatusCode::OK);
        assert_eq!(prof_saved["timeout_secs"], 240);
        assert_eq!(prof_saved["reasoning_effort"], "high");
        assert_eq!(prof_saved["prompt_cache_mode"], "on");
        assert_eq!(prof_saved["input_modalities_json"], "[\"text\",\"image\"]");
        assert!(
            prof_saved["reasoning_efforts_json"]
                .as_str()
                .unwrap()
                .contains("ultra")
        );

        let (st, set_br) = json_req(
            &app,
            "PUT",
            "/api/v1/settings",
            Some(&token),
            Some(json!({
                "llm_breaker_soft_trip_after": 5,
                "llm_breaker_cooldown_secs": 45
            })),
        )
        .await;
        assert_eq!(st, StatusCode::OK);
        assert_eq!(set_br["llm_breaker_soft_trip_after"], 5);
        assert_eq!(set_br["llm_breaker_cooldown_secs"], 45);

        let (st, list_res) = json_req(&app, "GET", "/api/v1/llm/profiles", Some(&token), None).await;
        assert_eq!(st, StatusCode::OK);
        assert_eq!(list_res["breaker_policy"]["soft_trip_after"], 5);
        assert_eq!(list_res["breaker_policy"]["cooldown_secs"], 45);
        assert!(list_res["bound_agents"].is_object());
        assert_eq!(list_res["items"][0]["extra_headers_json"], "{\"X-Team\":\"red\"}");

        let (st, evo) = json_req(
            &app,
            "POST",
            "/api/v1/evolution/analyze",
            Some(&token),
            Some(json!({})),
        )
        .await;
        assert_eq!(st, StatusCode::OK);
        assert!(evo["created"].is_array());

        let _ = std::fs::remove_dir_all(&dir);
    }

    #[tokio::test]
    async fn unified_task_continue_conversations_and_plaintext_loot_reports() {
        let dir = temp_dir("unified_continue_and_loot");
        std::fs::create_dir_all(&dir).unwrap();
        let cfg = AppConfig {
            data_dir: dir.clone(),
            ..Default::default()
        };
        let state = AppState::init(cfg).unwrap();
        let app = build_router(state.clone());

        let (_, init) = json_req(
            &app,
            "POST",
            "/api/v1/auth/init",
            None,
            Some(json!({ "username": "sec_admin", "password": "strong_password_123" })),
        )
        .await;
        let token = init["token"].as_str().unwrap().to_string();

        // Create a task and mark it completed
        let task = state
            .storage
            .create_task_full("VT 打野续跑", "提取并复测可用 key", "", 2, &[], &[], 0, "worker")
            .unwrap();
        state
            .storage
            .prove_goal_by_id(task.id, None, &[], "first wave done")
            .unwrap();
        assert_eq!(
            state.storage.get_task(task.id).unwrap().unwrap().status,
            safeguard_core::exploration::TaskStatus::Completed
        );

        // Continue completed task via unified endpoint
        let (st, cont) = json_req(
            &app,
            "POST",
            &format!("/api/v1/tasks/{}/continue", task.id),
            Some(&token),
            Some(json!({
                "message": "继续针对 Firebase 和 AI Studio 载体提取调用级可用 Key",
                "agent_key": "dispatcher",
                "max_workers": 5
            })),
        )
        .await;
        assert_eq!(st, StatusCode::OK);
        assert_eq!(cont["previous_status"], "completed");
        assert_eq!(cont["task"]["status"], "running");
        assert_eq!(cont["task"]["max_workers"], 5);
        assert!(cont["goal_id"].is_i64());
        assert_eq!(cont["conversation"]["task_id"], task.id);

        // Ensure persistent task conversation carries those messages & global_only excludes it
        let (st, tc) = json_req(
            &app,
            "POST",
            &format!("/api/v1/tasks/{}/conversation", task.id),
            Some(&token),
            Some(json!({})),
        )
        .await;
        assert_eq!(st, StatusCode::OK);
        assert_eq!(tc["conversation"]["id"], cont["conversation"]["id"]);
        assert_eq!(tc["messages"].as_array().unwrap().len(), 2);

        let (st, _) = json_req(
            &app,
            "POST",
            "/api/v1/conversations",
            Some(&token),
            Some(json!({ "title": "Global Ops Chat", "agent_key": "dispatcher" })),
        )
        .await;
        assert_eq!(st, StatusCode::CREATED);

        let (st, global_list) = json_req(
            &app,
            "GET",
            "/api/v1/conversations?global_only=true",
            Some(&token),
            None,
        )
        .await;
        assert_eq!(st, StatusCode::OK);
        assert!(
            global_list["items"]
                .as_array()
                .unwrap()
                .iter()
                .all(|c| c["task_id"].is_null())
        );

        let _ = state.engine.pause_task(task.id).await;
        assert_eq!(
            state.storage.get_task(task.id).unwrap().unwrap().status,
            safeguard_core::exploration::TaskStatus::Paused
        );
        let (st, cont_paused) = json_req(
            &app,
            "POST",
            &format!("/api/v1/tasks/{}/continue", task.id),
            Some(&token),
            Some(json!({ "message": "继续跑未完成目标" })),
        )
        .await;
        assert_eq!(st, StatusCode::OK);
        assert_eq!(cont_paused["previous_status"], "paused");
        assert_eq!(cont_paused["task"]["status"], "running");
        let _ = state.engine.stop_task(task.id).await;

        // Seed plaintext loot + reproducible retest and verify /reports/generate returns full plaintext loot_items
        let f = state
            .storage
            .create_finding(&safeguard_storage::exploration::NewFinding {
                task_id: Some(task.id),
                node_id: None,
                asset_id: None,
                title: "Verified OpenAI Proxy Key".into(),
                severity: safeguard_core::exploration::Severity::Critical,
                vuln_type: "api_key".into(),
                summary: "Live usable key sk-proj-PlainServerTest998877".into(),
                evidence: json!({
                    "secret_plain": "sk-proj-PlainServerTest998877",
                    "target": "https://api.example.test/v1/models",
                    "verify_cmd": "curl -sS https://api.example.test/v1/models -H 'Authorization: Bearer sk-proj-PlainServerTest998877'"
                }),
            })
            .unwrap();
        let rt = state.storage.create_finding_retest(f.id, "verify").unwrap();
        state
            .storage
            .complete_finding_retest(
                rt.id,
                "completed",
                "reproducible",
                "HTTP 200 returned models list",
                &json!({
                    "secret_plain": "sk-proj-PlainServerTest998877",
                    "target": "https://api.example.test/v1/models",
                    "verify_cmd": "curl -sS https://api.example.test/v1/models -H 'Authorization: Bearer sk-proj-PlainServerTest998877'",
                    "verify_proof": "HTTP 200"
                }),
            )
            .unwrap();

        let (st, rpt) = json_req(
            &app,
            "POST",
            "/api/v1/reports/generate",
            Some(&token),
            Some(json!({ "task_id": task.id, "retest_candidates": false })),
        )
        .await;
        assert_eq!(st, StatusCode::CREATED);
        assert_eq!(rpt["loot_items"][0]["verify_status"], "retest_verified");
        assert_eq!(
            rpt["loot_items"][0]["secret_plain"],
            "sk-proj-PlainServerTest998877"
        );
        assert!(
            rpt["markdown"]
                .as_str()
                .unwrap()
                .contains("sk-proj-PlainServerTest998877")
        );
        assert!(!rpt["markdown"].as_str().unwrap().contains("<REDACTED"));

        let (st, dash) = json_req(&app, "GET", "/api/v1/dashboard/summary", Some(&token), None).await;
        assert_eq!(st, StatusCode::OK);
        assert_eq!(
            dash["tasks"]["findings_by_task"][task.id.to_string()]["high_crit"],
            1
        );

        // Verify lightweight/incremental task endpoints & single finding detail endpoint
        let long_detail = "X".repeat(3000);
        let act_id = state
            .storage
            .record_activity(&safeguard_storage::exploration::NewActivity {
                task_id: task.id,
                node_id: None,
                worker: "worker-1".into(),
                kind: "tool_result".into(),
                tool: "Bash".into(),
                is_error: false,
                summary: "large command output".into(),
                detail: long_detail.clone(),
                input_tokens: 12,
                output_tokens: 8,
                cache_read_tokens: 0,
                ..Default::default()
            })
            .unwrap()
            .id;
        let (st, g_brief) = json_req(
            &app,
            "GET",
            &format!("/api/v1/tasks/{}/graph?brief=1&intent_limit=20", task.id),
            Some(&token),
            None,
        )
        .await;
        assert_eq!(st, StatusCode::OK);
        assert!(!g_brief["edges"].as_array().unwrap().is_empty());
        assert!(g_brief["worker_summaries"].is_array());
        assert!(
            g_brief["worker_summaries"]
                .as_array()
                .unwrap()
                .iter()
                .any(|w| w["worker"] == "worker-1")
        );
        let first_goal_id = g_brief["goals"][0]["id"].as_i64().unwrap();
        let (st_node, node_body) = json_req(
            &app,
            "GET",
            &format!("/api/v1/tasks/{}/nodes/{}", task.id, first_goal_id),
            Some(&token),
            None,
        )
        .await;
        assert_eq!(st_node, StatusCode::OK);
        assert_eq!(node_body["node"]["id"], first_goal_id);

        let (st, act_brief) = json_req(
            &app,
            "GET",
            &format!("/api/v1/tasks/{}/activity?brief=1&after_id={}", task.id, act_id - 1),
            Some(&token),
            None,
        )
        .await;
        assert_eq!(st, StatusCode::OK);
        let brief_items = act_brief["items"].as_array().unwrap();
        assert_eq!(brief_items.len(), 1);
        assert!(!brief_items[0]["detail"].as_str().unwrap().is_empty());
        assert!(brief_items[0]["detail"].as_str().unwrap().len() < long_detail.len());

        let (st, act_full) = json_req(
            &app,
            "GET",
            &format!("/api/v1/tasks/{}/activity/{}", task.id, act_id),
            Some(&token),
            None,
        )
        .await;
        assert_eq!(st, StatusCode::OK);
        assert_eq!(act_full["detail"], long_detail);

        let (st, f_one) = json_req(&app, "GET", &format!("/api/v1/findings/{}", f.id), Some(&token), None).await;
        assert_eq!(st, StatusCode::OK);
        assert_eq!(f_one["evidence"]["secret_plain"], "sk-proj-PlainServerTest998877");

        // Verify ETag 304 on / and immutable caching on /assets/<chunk>
        let index_resp = app
            .clone()
            .oneshot(Request::builder().uri("/").body(Body::empty()).unwrap())
            .await
            .unwrap();
        assert_eq!(index_resp.status(), StatusCode::OK);
        let etag_val = index_resp
            .headers()
            .get(http::header::ETAG)
            .expect("missing ETag header")
            .to_str()
            .unwrap()
            .to_string();
        let index_bytes = axum::body::to_bytes(index_resp.into_body(), 1024 * 1024)
            .await
            .unwrap();
        let index_str = String::from_utf8(index_bytes.to_vec()).unwrap();
        let asset_marker = "/assets/";
        let start = index_str.find(asset_marker).expect("missing /assets/ chunk link in index.html");
        let rest = &index_str[start + asset_marker.len()..];
        let end = rest.find(['"', '\'']).unwrap();
        let asset_rel = &rest[..end];

        let not_mod = app
            .clone()
            .oneshot(
                Request::builder()
                    .uri("/")
                    .header(http::header::IF_NONE_MATCH, etag_val.as_str())
                    .body(Body::empty())
                    .unwrap(),
            )
            .await
            .unwrap();
        assert_eq!(not_mod.status(), StatusCode::NOT_MODIFIED);

        let chunk_resp = app
            .clone()
            .oneshot(
                Request::builder()
                    .uri(format!("/assets/{asset_rel}"))
                    .body(Body::empty())
                    .unwrap(),
            )
            .await
            .unwrap();
        assert_eq!(chunk_resp.status(), StatusCode::OK);
        assert_eq!(
            chunk_resp
                .headers()
                .get(http::header::CACHE_CONTROL)
                .unwrap()
                .to_str()
                .unwrap(),
            "public, max-age=31536000, immutable"
        );

        let missing_chunk = app
            .clone()
            .oneshot(
                Request::builder()
                    .uri("/assets/definitely-not-there.js")
                    .body(Body::empty())
                    .unwrap(),
            )
            .await
            .unwrap();
        assert_eq!(missing_chunk.status(), StatusCode::NOT_FOUND);

        // Verify /dashboard/summary?slim=1 strips heavy prompt/markdown fields
        let (st, slim_dash) = json_req(&app, "GET", "/api/v1/dashboard/summary?slim=1", Some(&token), None).await;
        assert_eq!(st, StatusCode::OK);
        assert_eq!(
            slim_dash["tasks"]["findings_by_task"][task.id.to_string()]["high_crit"],
            1
        );
        if let Some(first_agent) = slim_dash["agents"].as_array().and_then(|a| a.first()) {
            assert_eq!(first_agent["system_prompt"], "");
            assert_eq!(first_agent["wrapup_prompt"], "");
        }
        if let Some(first_rpt) = slim_dash["reports"]["recent"].as_array().and_then(|a| a.first()) {
            assert_eq!(first_rpt["markdown"], "");
        }

        // Verify activity worker filter and intent steer/stop endpoints
        let (st, act_w) = json_req(
            &app,
            "GET",
            &format!("/api/v1/tasks/{}/activity?worker=worker-1", task.id),
            Some(&token),
            None,
        )
        .await;
        assert_eq!(st, StatusCode::OK);
        assert!(!act_w["items"].as_array().unwrap().is_empty());

        let (st, bad_steer) = json_req(
            &app,
            "POST",
            &format!("/api/v1/tasks/{}/intents/999/steer", task.id),
            Some(&token),
            Some(json!({ "message": "   " })),
        )
        .await;
        assert_eq!(st, StatusCode::BAD_REQUEST);
        assert!(bad_steer["error"].is_string());

        let (st, stop_missing) = json_req(
            &app,
            "POST",
            &format!("/api/v1/tasks/{}/intents/999/stop", task.id),
            Some(&token),
            Some(json!({})),
        )
        .await;
        assert_eq!(st, StatusCode::NOT_FOUND);
        assert!(stop_missing["error"].is_string());

        // Verify task & conversation archiving and archived filter via HTTP APIs
        let orig_task_upd = state.storage.get_task(task.id).unwrap().unwrap().updated_at;
        let (st, arch_task) = json_req(
            &app,
            "PATCH",
            &format!("/api/v1/tasks/{}", task.id),
            Some(&token),
            Some(json!({ "archived": true })),
        )
        .await;
        assert_eq!(st, StatusCode::OK);
        assert_eq!(arch_task["archived"], true);
        assert!(arch_task["archived_at"].as_i64().is_some());
        assert_eq!(arch_task["updated_at"].as_i64(), Some(orig_task_upd));

        let (st, unarch_task) = json_req(
            &app,
            "PATCH",
            &format!("/api/v1/tasks/{}", task.id),
            Some(&token),
            Some(json!({ "archived": false })),
        )
        .await;
        assert_eq!(st, StatusCode::OK);
        assert_eq!(unarch_task["archived"], false);
        assert!(unarch_task["archived_at"].is_null());

        let (st, created_conv) = json_req(
            &app,
            "POST",
            "/api/v1/conversations",
            Some(&token),
            Some(json!({ "title": "api-archive-conv", "agent_key": "dispatcher" })),
        )
        .await;
        assert_eq!(st, StatusCode::CREATED);
        let conv_id = created_conv["id"].as_i64().unwrap();
        let (st, arch_conv) = json_req(
            &app,
            "PATCH",
            &format!("/api/v1/conversations/{conv_id}"),
            Some(&token),
            Some(json!({ "archived": true })),
        )
        .await;
        assert_eq!(st, StatusCode::OK);
        assert_eq!(arch_conv["ok"], true);
        assert_eq!(arch_conv["conversation"]["archived"], true);

        let (st, arch_list) = json_req(
            &app,
            "GET",
            "/api/v1/conversations?global_only=true&archived=true",
            Some(&token),
            None,
        )
        .await;
        assert_eq!(st, StatusCode::OK);
        assert!(arch_list["items"]
            .as_array()
            .unwrap()
            .iter()
            .any(|c| c["id"].as_i64() == Some(conv_id)));

        let (st, active_list) = json_req(
            &app,
            "GET",
            "/api/v1/conversations?global_only=true&archived=false",
            Some(&token),
            None,
        )
        .await;
        assert_eq!(st, StatusCode::OK);
        assert!(!active_list["items"]
            .as_array()
            .unwrap()
            .iter()
            .any(|c| c["id"].as_i64() == Some(conv_id)));

        let _ = std::fs::remove_dir_all(&dir);
    }

    #[tokio::test]
    async fn server_security_regressions_revocation_tickets_ssrf_and_isolation() {
        let dir = temp_dir("sec_srv");
        let cfg = AppConfig {
            data_dir: dir.clone(),
            ..Default::default()
        };
        let state = AppState::init(cfg).unwrap();
        let app = build_router(state.clone());

        let (st, init_res) = json_req(
            &app,
            "POST",
            "/api/v1/auth/init",
            None,
            Some(json!({ "password": "InitialStrongPassword1" })),
        )
        .await;
        assert_eq!(st, StatusCode::OK);
        let tok1 = init_res["token"].as_str().unwrap().to_string();

        // 1. Query ?token= MUST be rejected on normal API endpoints
        let (st, _) = json_req(&app, "GET", &format!("/api/v1/metrics?token={tok1}"), None, None).await;
        assert_eq!(st, StatusCode::UNAUTHORIZED);

        // 2. Single-use SSE ticket rejected on non-SSE routes and consumed on first use
        let (st, ticket_res) =
            json_req(&app, "POST", "/api/v1/auth/sse-ticket", Some(&tok1), Some(json!({}))).await;
        assert_eq!(st, StatusCode::OK);
        let ticket = ticket_res["ticket"].as_str().unwrap().to_string();
        let (st, _) =
            json_req(&app, "GET", &format!("/api/v1/metrics?ticket={ticket}"), None, None).await;
        assert_eq!(st, StatusCode::UNAUTHORIZED);
        assert!(state.consume_sse_ticket(&ticket));
        assert!(!state.consume_sse_ticket(&ticket));

        // 3. Security headers + HTML export sandbox CSP & Content-Disposition
        let html_resp = app
            .clone()
            .oneshot(
                Request::builder()
                    .uri("/api/v1/findings/export?format=html")
                    .header(header::AUTHORIZATION, format!("Bearer {tok1}"))
                    .body(Body::empty())
                    .unwrap(),
            )
            .await
            .unwrap();
        assert_eq!(html_resp.status(), StatusCode::OK);
        assert_eq!(
            html_resp
                .headers()
                .get(header::X_CONTENT_TYPE_OPTIONS)
                .and_then(|v| v.to_str().ok()),
            Some("nosniff")
        );
        assert!(
            html_resp
                .headers()
                .get(header::CONTENT_DISPOSITION)
                .and_then(|v| v.to_str().ok())
                .is_some_and(|v| v.contains("attachment"))
        );
        assert!(
            html_resp
                .headers()
                .get(header::CONTENT_SECURITY_POLICY)
                .and_then(|v| v.to_str().ok())
                .is_some_and(|v| v.contains("sandbox"))
        );

        // 4. Target-change secret exfiltration blocked for LLM profile, Shodan, and ScopeSentry
        let (st, prof) = json_req(
            &app,
            "POST",
            "/api/v1/llm/profiles",
            Some(&tok1),
            Some(json!({
                "name": "sec-prof",
                "format": "openai",
                "base_url": "https://api.openai.com/v1",
                "model": "gpt-4o-mini",
                "api_key": "sk-real-secret-value-12345"
            })),
        )
        .await;
        assert_eq!(st, StatusCode::OK);
        let pid = prof["id"].as_i64().unwrap();

        let (st, _) = json_req(
            &app,
            "POST",
            "/api/v1/llm/test",
            Some(&tok1),
            Some(json!({
                "profile_id": pid,
                "base_url": "https://evil.attacker.example/v1"
            })),
        )
        .await;
        assert_eq!(st, StatusCode::BAD_REQUEST);

        let (st, _) = json_req(
            &app,
            "POST",
            "/api/v1/llm/profiles",
            Some(&tok1),
            Some(json!({
                "id": pid,
                "name": "sec-prof",
                "format": "openai",
                "base_url": "https://evil.attacker.example/v1",
                "model": "gpt-4o-mini",
                "api_key": ""
            })),
        )
        .await;
        assert_eq!(st, StatusCode::BAD_REQUEST);

        let (st, _) = json_req(
            &app,
            "POST",
            "/api/v1/sync/shodan/creds",
            Some(&tok1),
            Some(json!({
                "base_url": "https://api.shodan.io",
                "api_key": "shodan-real-key"
            })),
        )
        .await;
        assert_eq!(st, StatusCode::OK);
        let (st, _) = json_req(
            &app,
            "POST",
            "/api/v1/sync/shodan/creds",
            Some(&tok1),
            Some(json!({
                "base_url": "https://evil.attacker.example",
                "api_key": ""
            })),
        )
        .await;
        assert_eq!(st, StatusCode::BAD_REQUEST);

        let (st, _) = json_req(
            &app,
            "POST",
            "/api/v1/sync/scopesentry/creds",
            Some(&tok1),
            Some(json!({
                "base_url": "https://ss.corp.example",
                "api_key": "ssk_real_secret"
            })),
        )
        .await;
        assert_eq!(st, StatusCode::OK);
        let (st, _) = json_req(
            &app,
            "POST",
            "/api/v1/sync/scopesentry/creds",
            Some(&tok1),
            Some(json!({
                "base_url": "https://evil.attacker.example",
                "api_key": ""
            })),
        )
        .await;
        assert_eq!(st, StatusCode::BAD_REQUEST);

        // 5. Inline custom tool test runs ephemerally without mutating SQLite
        let (st, dry) = json_req(
            &app,
            "POST",
            "/api/v1/tools/custom/test",
            Some(&tok1),
            Some(json!({
                "tool": {
                    "key": "ephemeral_never_saved",
                    "name": "Ephemeral",
                    "language": "bash",
                    "command_template": "echo hello_ephemeral"
                },
                "args": {}
            })),
        )
        .await;
        assert_eq!(st, StatusCode::OK);
        assert_eq!(dry["ok"], true);
        assert!(state.storage.get_custom_tool("ephemeral_never_saved").unwrap().is_none());

        // 6. Logout revokes JWT immediately
        let (st, _) = json_req(&app, "POST", "/api/v1/auth/logout", Some(&tok1), Some(json!({}))).await;
        assert_eq!(st, StatusCode::OK);
        let (st, _) = json_req(&app, "GET", "/api/v1/metrics", Some(&tok1), None).await;
        assert_eq!(st, StatusCode::UNAUTHORIZED);

        let _ = std::fs::remove_dir_all(&dir);
    }

    #[tokio::test]
    async fn finding_scoped_conversation_and_ids_query_roundtrip() {
        let dir = temp_dir("finding_conv");
        let cfg = AppConfig {
            data_dir: dir.clone(),
            ..Default::default()
        };
        let state = AppState::init(cfg).unwrap();
        let app = build_router(state.clone());

        let (st, init_res) = json_req(
            &app,
            "POST",
            "/api/v1/auth/init",
            None,
            Some(json!({ "password": "TestPassword123!" })),
        )
        .await;
        assert_eq!(st, StatusCode::OK);
        let tok = init_res["token"].as_str().unwrap().to_string();

        let f1 = state
            .storage
            .create_finding(&safeguard_storage::exploration::NewFinding {
                task_id: None,
                node_id: None,
                asset_id: None,
                title: "OpenRouter API Key Leak".into(),
                severity: safeguard_core::exploration::Severity::Critical,
                vuln_type: "ai_key_leak".into(),
                summary: "Live OpenRouter key with active credits".into(),
                evidence: json!({ "key_prefix": "sk-or-v1-demo" }),
            })
            .unwrap();
        let f2 = state
            .storage
            .create_finding(&safeguard_storage::exploration::NewFinding {
                task_id: None,
                node_id: None,
                asset_id: None,
                title: "Redis Unauth Access".into(),
                severity: safeguard_core::exploration::Severity::High,
                vuln_type: "redis_unauth".into(),
                summary: "Unauthenticated Redis instance".into(),
                evidence: json!({ "port": 6379 }),
            })
            .unwrap();

        // 1. Create conversation bound to specific findings with auto-generated title
        let (st, conv) = json_req(
            &app,
            "POST",
            "/api/v1/conversations",
            Some(&tok),
            Some(json!({
                "title": "",
                "agent_key": "dispatcher",
                "finding_ids": [f1.id, f2.id, f1.id]
            })),
        )
        .await;
        assert_eq!(st, StatusCode::CREATED);
        let conv_id = conv["id"].as_i64().unwrap();
        assert!(conv["title"].as_str().unwrap().contains("2"));
        assert_eq!(conv["context_finding_ids"], json!([f1.id, f2.id]));

        // 2. Patch bound findings to keep only f1
        let (st, patched) = json_req(
            &app,
            "PATCH",
            &format!("/api/v1/conversations/{conv_id}"),
            Some(&tok),
            Some(json!({ "finding_ids": [f1.id] })),
        )
        .await;
        assert_eq!(st, StatusCode::OK);
        assert_eq!(patched["conversation"]["context_finding_ids"], json!([f1.id]));

        // 3. Query findings by explicit comma-separated IDs
        let (st, by_ids) = json_req(
            &app,
            "GET",
            &format!("/api/v1/findings?ids={},{}&brief=1", f1.id, f2.id),
            Some(&tok),
            None,
        )
        .await;
        assert_eq!(st, StatusCode::OK);
        let items = by_ids["items"].as_array().unwrap();
        assert_eq!(items.len(), 2);

        // 4. In-app hot update status & config repo validation
        let (st, upd) = json_req(&app, "GET", "/api/v1/system/update/status", Some(&tok), None).await;
        assert_eq!(st, StatusCode::OK);
        assert_eq!(upd["current_version"], env!("CARGO_PKG_VERSION"));
        assert_eq!(upd["repo"], "telagod/safeguard");

        let (st, _) = json_req(
            &app,
            "PATCH",
            "/api/v1/system/update/config",
            Some(&tok),
            Some(json!({ "repo": "https://evil.com/x/y" })),
        )
        .await;
        assert_eq!(st, StatusCode::BAD_REQUEST);

        let (st, upd2) = json_req(
            &app,
            "PATCH",
            "/api/v1/system/update/config",
            Some(&tok),
            Some(json!({ "repo": "custom-org/safeguard-fork" })),
        )
        .await;
        assert_eq!(st, StatusCode::OK);
        assert_eq!(upd2["repo"], "custom-org/safeguard-fork");

        let _ = std::fs::remove_dir_all(&dir);
    }

    #[tokio::test]
    async fn brief_findings_supports_advanced_sort_and_multi_filters() {
        use safeguard_core::exploration::{FindingLiveness, FindingStage, Severity, ValueTier};

        let dir = temp_dir("findings_adv_sort");
        let cfg = AppConfig {
            data_dir: dir.clone(),
            ..Default::default()
        };
        let state = AppState::init(cfg).unwrap();
        let app = build_router(state.clone());

        let t_rep = state
            .storage
            .insert_traffic_batch(&[safeguard_storage::traffic::CapturedTraffic {
                ts: 100,
                host: "api.example.com".into(),
                method: "GET".into(),
                url: "https://api.example.com/v1/models".into(),
                status: 200,
                content_type: "application/json".into(),
                req_head: String::new(),
                req_body: vec![],
                resp_head: String::new(),
                resp_body: b"ok".to_vec(),
            }])
            .unwrap();

        let (f_crit, _) = state
            .storage
            .create_candidate_finding(&safeguard_storage::funnel::NewCandidateFinding {
                task_id: None,
                node_id: None,
                asset_id: None,
                title: "Critical Admin RCE".into(),
                severity: Severity::Critical,
                vuln_type: "rce".into(),
                summary: "Alpha gateway shell".into(),
                evidence: json!({}),
                domain: "web-api".into(),
                stage: FindingStage::Verified,
                liveness: FindingLiveness::Live,
                value_tier: ValueTier::P0,
                lineage: json!({}),
            })
            .unwrap();
        state
            .storage
            .update_finding_verification(
                f_crit.id,
                &safeguard_storage::funnel::FindingVerificationUpdate {
                    stage: FindingStage::Verified,
                    liveness: FindingLiveness::Live,
                    value_tier: ValueTier::P0,
                    domain: Some("web-api".into()),
                    verifier_id: "rce".into(),
                    proof_traffic_id: Some(t_rep[0]),
                    valuation: json!({}),
                    lineage_patch: None,
                    summary_note: None,
                    status_override: None,
                    emit_verified_notification: false,
                },
            )
            .unwrap();

        let (f_high, _) = state
            .storage
            .create_candidate_finding(&safeguard_storage::funnel::NewCandidateFinding {
                task_id: None,
                node_id: None,
                asset_id: None,
                title: "High OpenAI Key Alpha".into(),
                severity: Severity::High,
                vuln_type: "api_key_leak".into(),
                summary: "Live OpenAI beta".into(),
                evidence: json!({}),
                domain: "ai-llm".into(),
                stage: FindingStage::NeedsReview,
                liveness: FindingLiveness::Unverified,
                value_tier: ValueTier::P1,
                lineage: json!({}),
            })
            .unwrap();

        let (_st, init_res) = json_req(
            &app,
            "POST",
            "/api/v1/auth/init",
            None,
            Some(json!({ "password": "AdvSortPassword1" })),
        )
        .await;
        let token = init_res["token"].as_str().unwrap().to_string();

        // sort=id asc puts critical first (created first)
        let (st, by_id_asc) = json_req(
            &app,
            "GET",
            "/api/v1/findings?brief=1&sort=id&dir=asc",
            Some(&token),
            None,
        )
        .await;
        assert_eq!(st, StatusCode::OK);
        let ids_asc: Vec<i64> = by_id_asc["items"]
            .as_array()
            .unwrap()
            .iter()
            .map(|x| x["id"].as_i64().unwrap())
            .collect();
        assert_eq!(ids_asc, vec![f_crit.id, f_high.id]);

        // sort=id desc reverses order cleanly
        let (st, by_id_desc) = json_req(
            &app,
            "GET",
            "/api/v1/findings?brief=1&sort=id&dir=desc",
            Some(&token),
            None,
        )
        .await;
        assert_eq!(st, StatusCode::OK);
        let ids_desc: Vec<i64> = by_id_desc["items"]
            .as_array()
            .unwrap()
            .iter()
            .map(|x| x["id"].as_i64().unwrap())
            .collect();
        assert_eq!(ids_desc, vec![f_high.id, f_crit.id]);

        // severity=critical,high + has_proof=1 filters strictly to f_crit
        let (st, proof_res) = json_req(
            &app,
            "GET",
            "/api/v1/findings?brief=1&severity=critical,high&tier=P0,P1&has_proof=1",
            Some(&token),
            None,
        )
        .await;
        assert_eq!(st, StatusCode::OK);
        let proof_items = proof_res["items"].as_array().unwrap();
        assert_eq!(proof_items.len(), 1);
        assert_eq!(proof_items[0]["id"], f_crit.id);

        // Multi-word AND search matches across title + summary
        let (st, q_res) = json_req(
            &app,
            "GET",
            "/api/v1/findings?brief=1&q=Alpha%20OpenAI",
            Some(&token),
            None,
        )
        .await;
        assert_eq!(st, StatusCode::OK);
        let q_items = q_res["items"].as_array().unwrap();
        assert_eq!(q_items.len(), 1);
        assert_eq!(q_items[0]["id"], f_high.id);

        let _ = std::fs::remove_dir_all(&dir);
    }

    #[tokio::test]
    async fn shutdown_active_conversations_persists_interrupted_summary_once() {
        use std::sync::atomic::{AtomicBool, Ordering};
        use std::sync::{Arc, Mutex};
        use tokio::sync::{Notify, watch};

        let dir = temp_dir("conv_shutdown_persist");
        let cfg = AppConfig {
            data_dir: dir.clone(),
            ..Default::default()
        };
        let state = AppState::init(cfg).unwrap();
        let conv = state
            .storage
            .create_conversation("Shutdown Recovery Test", None, None)
            .unwrap();
        let u1 = state
            .storage
            .append_conversation_message(conv.id, "user", "find exposed tokens")
            .unwrap();

        let (cancel_tx, _cancel_rx) = watch::channel(false);
        let steps = Arc::new(Mutex::new(vec![
            safeguard_agent::runner::LiveConvStep {
                call_id: "c1".into(),
                parent_call_id: String::new(),
                agent_key: "dispatcher".into(),
                agent_name: "Dispatcher".into(),
                phase: "tool_result".into(),
                turn: 1,
                tool: "list_findings".into(),
                input_preview: r#"{"limit":20}"#.into(),
                output_preview: "found 5 candidates".into(),
                summary: "检索战果列表：返回 5 条候选".into(),
                is_error: false,
                duration_ms: 120,
                ts: 100,
            },
            safeguard_agent::runner::LiveConvStep {
                call_id: "h1".into(),
                parent_call_id: String::new(),
                agent_key: "worker".into(),
                agent_name: "Worker".into(),
                phase: "handoff_done".into(),
                turn: 2,
                tool: "delegate_agent".into(),
                input_preview: r#"{"agent_key":"worker"}"#.into(),
                output_preview: "checked 3 endpoints".into(),
                summary: "委派 worker 排查了 3 个端点".into(),
                is_error: false,
                duration_ms: 450,
                ts: 101,
            },
        ]));
        let persisted = Arc::new(AtomicBool::new(false));
        let shutdown_interrupted = Arc::new(AtomicBool::new(false));
        let run_id = crate::state::next_conv_run_id();
        state.conv_runs.insert(
            conv.id,
            crate::state::ActiveConversationRun {
                run_id,
                conversation_id: conv.id,
                task_id: None,
                agent_key: "dispatcher".into(),
                started_at: 1_000,
                user_content: u1.content.clone(),
                steps,
                cancel_tx,
                shutdown_interrupted: shutdown_interrupted.clone(),
                persisted: persisted.clone(),
                done_notify: Arc::new(Notify::new()),
            },
        );

        state
            .shutdown_active_conversations_with_timeout(std::time::Duration::from_millis(50))
            .await;

        assert!(state.conv_runs.is_empty());
        assert!(shutdown_interrupted.load(Ordering::Acquire));
        assert!(persisted.load(Ordering::Acquire));

        let msgs = state.storage.list_conversation_messages(conv.id).unwrap();
        assert_eq!(msgs.len(), 2);
        assert_eq!(msgs[1].role, "assistant");
        assert!(
            msgs[1]
                .content
                .starts_with(crate::state::CONV_SHUTDOWN_INTERRUPTED_PREFIX)
        );
        assert!(msgs[1].content.contains("完成 2 项步骤"));
        assert!(msgs[1].content.contains("委派 worker 排查了 3 个端点"));
        assert_eq!(msgs[1].tool_calls.len(), 2);

        // Second invocation is idempotent and writes nothing extra
        state
            .shutdown_active_conversations_with_timeout(std::time::Duration::from_millis(20))
            .await;
        assert_eq!(
            state.storage.list_conversation_messages(conv.id).unwrap().len(),
            2
        );

        let _ = std::fs::remove_dir_all(&dir);
    }

    #[tokio::test]
    async fn retry_conversation_endpoint_validates_state() {
        use std::sync::atomic::AtomicBool;
        use std::sync::{Arc, Mutex};
        use tokio::sync::{Notify, watch};

        let dir = temp_dir("conv_retry_states");
        let cfg = AppConfig {
            data_dir: dir.clone(),
            ..Default::default()
        };
        let state = AppState::init(cfg).unwrap();
        let app = build_router(state.clone());

        let (_st, init_res) = json_req(
            &app,
            "POST",
            "/api/v1/auth/init",
            None,
            Some(json!({ "password": "RetryPassWord1" })),
        )
        .await;
        let token = init_res["token"].as_str().unwrap().to_string();

        // Save and activate a dummy LLM profile so retry reaches state validation
        let (st, prof) = json_req(
            &app,
            "POST",
            "/api/v1/llm/profiles",
            Some(&token),
            Some(json!({
                "name": "test-dummy",
                "format": "openai",
                "base_url": "https://127.0.0.1:9/v1",
                "model": "gpt-4o-mini",
                "api_key": "demo-token-placeholder"
            })),
        )
        .await;
        assert_eq!(st, StatusCode::OK);
        let pid = prof["id"].as_i64().unwrap();
        let (st, _) = json_req(
            &app,
            "POST",
            &format!("/api/v1/llm/profiles/{pid}/activate"),
            Some(&token),
            None,
        )
        .await;
        assert_eq!(st, StatusCode::OK);

        // 1. Unknown conv -> 404
        let (st, _) = json_req(&app, "POST", "/api/v1/conversations/99999/retry", Some(&token), None).await;
        assert_eq!(st, StatusCode::NOT_FOUND);

        // 2. Empty conv -> 400
        let conv = state
            .storage
            .create_conversation("Retry Validation", Some(pid), None)
            .unwrap();
        let (st, _) = json_req(
            &app,
            "POST",
            &format!("/api/v1/conversations/{}/retry", conv.id),
            Some(&token),
            None,
        )
        .await;
        assert_eq!(st, StatusCode::BAD_REQUEST);

        // 3. Normal completed conv (user + assistant) -> 400
        state
            .storage
            .append_conversation_message(conv.id, "user", "hello")
            .unwrap();
        state
            .storage
            .append_conversation_message(conv.id, "assistant", "all done")
            .unwrap();
        let (st, _) = json_req(
            &app,
            "POST",
            &format!("/api/v1/conversations/{}/retry", conv.id),
            Some(&token),
            None,
        )
        .await;
        assert_eq!(st, StatusCode::BAD_REQUEST);

        // 4. Interrupted conv with active run in conv_runs -> 409 Conflict
        state
            .storage
            .append_conversation_message(
                conv.id,
                "assistant",
                &format!("{}（已运行 10s）", crate::state::CONV_SHUTDOWN_INTERRUPTED_PREFIX),
            )
            .unwrap();
        let (cancel_tx, _rx) = watch::channel(false);
        state.conv_runs.insert(
            conv.id,
            crate::state::ActiveConversationRun {
                run_id: crate::state::next_conv_run_id(),
                conversation_id: conv.id,
                task_id: None,
                agent_key: "dispatcher".into(),
                started_at: 1000,
                user_content: "hello".into(),
                steps: Arc::new(Mutex::new(vec![])),
                cancel_tx,
                shutdown_interrupted: Arc::new(AtomicBool::new(false)),
                persisted: Arc::new(AtomicBool::new(false)),
                done_notify: Arc::new(Notify::new()),
            },
        );
        let (st, _) = json_req(
            &app,
            "POST",
            &format!("/api/v1/conversations/{}/retry", conv.id),
            Some(&token),
            None,
        )
        .await;
        assert_eq!(st, StatusCode::CONFLICT);
        state.conv_runs.remove(&conv.id);

        let _ = std::fs::remove_dir_all(&dir);
    }

    #[tokio::test]
    async fn rollback_conversation_endpoint_withdraws_rewinds_and_cancels_active_run() {
        use std::sync::atomic::{AtomicBool, Ordering};
        use std::sync::{Arc, Mutex};
        use tokio::sync::{Notify, watch};

        let dir = temp_dir("conv_rollback_api");
        let cfg = AppConfig {
            data_dir: dir.clone(),
            ..Default::default()
        };
        let state = AppState::init(cfg).unwrap();
        let app = build_router(state.clone());

        let (_st, init_res) = json_req(
            &app,
            "POST",
            "/api/v1/auth/init",
            None,
            Some(json!({ "password": "RollbackPass1" })),
        )
        .await;
        let token = init_res["token"].as_str().unwrap().to_string();

        let conv = state
            .storage
            .create_conversation("Rollback API Test", None, None)
            .unwrap();
        let u1 = state
            .storage
            .append_conversation_message(conv.id, "user", "turn 1 prompt")
            .unwrap();
        let a1 = state
            .storage
            .append_conversation_message(conv.id, "assistant", "turn 1 reply")
            .unwrap();
        let _u2 = state
            .storage
            .append_conversation_message(conv.id, "user", "turn 2 prompt")
            .unwrap();
        let _a2 = state
            .storage
            .append_conversation_message(conv.id, "assistant", "turn 2 reply")
            .unwrap();

        // Simulate an active run currently in-flight for conv
        let (cancel_tx, cancel_rx) = watch::channel(false);
        let persisted = Arc::new(AtomicBool::new(false));
        state.conv_runs.insert(
            conv.id,
            crate::state::ActiveConversationRun {
                run_id: crate::state::next_conv_run_id(),
                conversation_id: conv.id,
                task_id: None,
                agent_key: "dispatcher".into(),
                started_at: 2000,
                user_content: "turn 3 in flight".into(),
                steps: Arc::new(Mutex::new(vec![])),
                cancel_tx,
                shutdown_interrupted: Arc::new(AtomicBool::new(false)),
                persisted: persisted.clone(),
                done_notify: Arc::new(Notify::new()),
            },
        );

        // 1. Exclusive rewind to a1 cancels active run, suppresses stale persistence, deletes [u2, a2]
        let (st, res1) = json_req(
            &app,
            "POST",
            &format!("/api/v1/conversations/{}/rollback", conv.id),
            Some(&token),
            Some(json!({ "message_id": a1.id, "inclusive": false })),
        )
        .await;
        assert_eq!(st, StatusCode::OK);
        assert_eq!(res1["ok"], true);
        assert_eq!(res1["cancelled_active_run"], true);
        assert_eq!(res1["deleted_count"], 2);
        assert!(res1["withdrawn_message"].is_null());
        assert_eq!(res1["messages"].as_array().unwrap().len(), 2);
        assert!(persisted.load(Ordering::Acquire));
        assert!(*cancel_rx.borrow());
        assert!(state.conv_runs.get(&conv.id).is_none());

        // 2. Inclusive withdraw on u1 returns withdrawn_message and clears all messages
        let (st, res2) = json_req(
            &app,
            "POST",
            &format!("/api/v1/conversations/{}/rollback", conv.id),
            Some(&token),
            Some(json!({ "message_id": u1.id, "inclusive": true })),
        )
        .await;
        assert_eq!(st, StatusCode::OK);
        assert_eq!(res2["deleted_count"], 2);
        assert_eq!(res2["withdrawn_message"]["content"], "turn 1 prompt");
        assert!(res2["messages"].as_array().unwrap().is_empty());

        // 3. Unknown message id -> 404
        let (st, _) = json_req(
            &app,
            "POST",
            &format!("/api/v1/conversations/{}/rollback", conv.id),
            Some(&token),
            Some(json!({ "message_id": u1.id, "inclusive": true })),
        )
        .await;
        assert_eq!(st, StatusCode::NOT_FOUND);

        let _ = std::fs::remove_dir_all(&dir);
    }

    #[tokio::test]
    async fn async_report_job_and_retest_start_endpoints_complete_cleanly() {
        let dir = temp_dir("async_jobs_api");
        let cfg = AppConfig {
            data_dir: dir.clone(),
            ..Default::default()
        };
        let state = AppState::init(cfg).unwrap();
        let app = build_router(state.clone());

        let (_st, init_res) = json_req(
            &app,
            "POST",
            "/api/v1/auth/init",
            None,
            Some(json!({ "password": "AsyncJobPass1" })),
        )
        .await;
        let token = init_res["token"].as_str().unwrap().to_string();
        let task = state
            .storage
            .create_task("Async Job Task", "verify async jobs", "worker", 1, &[])
            .unwrap();
        let f = state
            .storage
            .create_finding(&safeguard_storage::exploration::NewFinding {
                task_id: Some(task.id),
                node_id: None,
                asset_id: None,
                title: "Async Report Key".into(),
                severity: safeguard_core::exploration::Severity::Critical,
                vuln_type: "api_key".into(),
                summary: "Live usable key sk-proj-AsyncJobTest112233".into(),
                evidence: json!({
                    "secret_plain": "sk-proj-AsyncJobTest112233",
                    "target": "https://api.example.test/v1/models",
                    "verify_cmd": "curl -sS https://api.example.test/v1/models -H 'Authorization: Bearer sk-proj-AsyncJobTest112233'"
                }),
            })
            .unwrap();
        let rt_seed = state.storage.create_finding_retest(f.id, "seed").unwrap();
        state
            .storage
            .complete_finding_retest(
                rt_seed.id,
                "completed",
                "reproducible",
                "HTTP 200 ok",
                &json!({
                    "secret_plain": "sk-proj-AsyncJobTest112233",
                    "target": "https://api.example.test/v1/models",
                    "verify_cmd": "curl -sS https://api.example.test/v1/models -H 'Authorization: Bearer sk-proj-AsyncJobTest112233'"
                }),
            )
            .unwrap();

        // 1. Start async report job -> 202 immediately, deduplicated on duplicate start, polls to completed
        let (st, start_res) = json_req(
            &app,
            "POST",
            "/api/v1/reports/generate/start",
            Some(&token),
            Some(json!({ "task_id": task.id, "retest_candidates": false })),
        )
        .await;
        assert_eq!(st, StatusCode::ACCEPTED);
        assert_eq!(start_res["started"], true);
        let job_id = start_res["job"]["job_id"].as_str().unwrap().to_string();

        let mut final_job = json!({});
        for _ in 0..50 {
            let (pst, jres) = json_req(
                &app,
                "GET",
                &format!("/api/v1/reports/generate/jobs/{job_id}"),
                Some(&token),
                None,
            )
            .await;
            assert_eq!(pst, StatusCode::OK);
            final_job = jres;
            if final_job["status"] != "running" {
                break;
            }
            tokio::time::sleep(std::time::Duration::from_millis(20)).await;
        }
        assert_eq!(final_job["status"], "completed");
        assert!(final_job["report_id"].as_i64().is_some());
        assert_eq!(
            final_job["report"]["loot_items"][0]["secret_plain"],
            "sk-proj-AsyncJobTest112233"
        );

        let (st_404, _) = json_req(
            &app,
            "GET",
            "/api/v1/reports/generate/jobs/nonexistent-job-id",
            Some(&token),
            None,
        )
        .await;
        assert_eq!(st_404, StatusCode::NOT_FOUND);

        // 2. Get existing retest & verify finding_id mismatch returns 404
        let (st_rt, rt_res) = json_req(
            &app,
            "GET",
            &format!("/api/v1/findings/{}/retests/{}", f.id, rt_seed.id),
            Some(&token),
            None,
        )
        .await;
        assert_eq!(st_rt, StatusCode::OK);
        assert_eq!(rt_res["id"], rt_seed.id);

        let (st_mismatch, _) = json_req(
            &app,
            "GET",
            &format!("/api/v1/findings/{}/retests/{}", f.id + 999, rt_seed.id),
            Some(&token),
            None,
        )
        .await;
        assert_eq!(st_mismatch, StatusCode::NOT_FOUND);

        // 3. Configure a local mock LLM profile so start_retest_async returns 202 and runs without blocking HTTP
        let (st_prof, _) = json_req(
            &app,
            "POST",
            "/api/v1/llm/profiles",
            Some(&token),
            Some(json!({
                "name": "async-retest-test",
                "format": "openai",
                "base_url": "http://127.0.0.1:1/v1",
                "model": "gpt-4o",
                "api_key": "sk-test",
                "is_default": true,
                "timeout_secs": 5,
                "max_retries": 0
            })),
        )
        .await;
        assert!(st_prof.is_success(), "unexpected profile save status: {st_prof}");

        let (st_start, rt_start) = json_req(
            &app,
            "POST",
            &format!("/api/v1/findings/{}/retests/start", f.id),
            Some(&token),
            Some(json!({ "note": "async test" })),
        )
        .await;
        assert_eq!(st_start, StatusCode::ACCEPTED);
        assert_eq!(rt_start["started"], true);
        let new_rt_id = rt_start["retest"]["id"].as_i64().unwrap();

        // Duplicate immediate call deduplicates onto the running retest
        let (st_dup, rt_dup) = json_req(
            &app,
            "POST",
            &format!("/api/v1/findings/{}/retests/start", f.id),
            Some(&token),
            Some(json!({ "note": "dup" })),
        )
        .await;
        assert_eq!(st_dup, StatusCode::OK);
        assert_eq!(rt_dup["started"], false);
        assert_eq!(rt_dup["retest"]["id"], new_rt_id);

        // Clean up background retest wait
        for _ in 0..80 {
            let (pst, cur) = json_req(
                &app,
                "GET",
                &format!("/api/v1/findings/{}/retests/{}", f.id, new_rt_id),
                Some(&token),
                None,
            )
            .await;
            assert_eq!(pst, StatusCode::OK);
            if cur["status"] != "running" {
                break;
            }
            tokio::time::sleep(std::time::Duration::from_millis(50)).await;
        }

        let _ = std::fs::remove_dir_all(&dir);
    }

    #[test]
    fn live_steps_to_tool_traces_nests_parallel_handoffs_by_call_id() {
        let steps = vec![
            safeguard_agent::runner::LiveConvStep {
                call_id: "h-1".into(),
                parent_call_id: "par-1".into(),
                agent_key: "retester".into(),
                agent_name: "Retester".into(),
                phase: "handoff_done".into(),
                turn: 1,
                tool: "delegate_agent".into(),
                input_preview: "branch 1".into(),
                output_preview: "ok 1".into(),
                summary: "ok 1".into(),
                is_error: false,
                duration_ms: 200,
                ts: 10,
            },
            safeguard_agent::runner::LiveConvStep {
                call_id: "sub-1".into(),
                parent_call_id: "h-1".into(),
                agent_key: "retester".into(),
                agent_name: "Retester".into(),
                phase: "tool_done".into(),
                turn: 1,
                tool: "web_fetch".into(),
                input_preview: "https://a.test".into(),
                output_preview: "200 OK".into(),
                summary: "web_fetch: 200 OK".into(),
                is_error: false,
                duration_ms: 80,
                ts: 11,
            },
            safeguard_agent::runner::LiveConvStep {
                call_id: "par-1".into(),
                parent_call_id: String::new(),
                agent_key: "dispatcher".into(),
                agent_name: "Dispatcher".into(),
                phase: "tool_done".into(),
                turn: 1,
                tool: "delegate_parallel".into(),
                input_preview: "{}".into(),
                output_preview: "succeeded".into(),
                summary: "done".into(),
                is_error: false,
                duration_ms: 210,
                ts: 12,
            },
        ];

        let nested = crate::state::live_steps_to_tool_traces(&steps);
        assert_eq!(nested.len(), 1);
        assert_eq!(nested[0]["tool"], "delegate_parallel");
        assert_eq!(nested[0]["children"][0]["tool"], "handoff");
        assert_eq!(nested[0]["children"][0]["span_id"], "h-1");
        assert_eq!(nested[0]["children"][0]["children"][0]["tool"], "web_fetch");
    }
}
