pub mod engine;
pub mod enrich;
pub mod goals;
pub mod mcp;
pub mod probe;
pub mod prompts;
pub mod report;
pub mod reporter;
pub mod retester;
pub mod runner;
pub mod shell;
pub mod side_question;
pub mod tools;
pub mod workspace;

pub use engine::ExplorationEngine;

#[cfg(test)]
mod tests {
    use super::*;
    use safeguard_core::asset::{AssetInput, AssetKind, AssetProps};
    use safeguard_core::exploration::TaskStatus;
    use safeguard_guard::GuardEngine;
    use safeguard_llm::client::BoxFuture;
    use safeguard_llm::{
        ContentBlock, DynProvider, LlmError, LlmProvider, LlmRequest, LlmResponse, Message, Role,
        Usage,
    };
    use safeguard_storage::Storage;
    use safeguard_storage::assets::BatchUpsertOptions;
    use serde_json::json;
    use std::sync::Arc;
    use std::sync::atomic::{AtomicUsize, Ordering};
    use std::time::{Duration, SystemTime, UNIX_EPOCH};

    fn temp_dir(tag: &str) -> std::path::PathBuf {
        let nanos = SystemTime::now()
            .duration_since(UNIX_EPOCH)
            .unwrap()
            .as_nanos();
        std::env::temp_dir().join(format!("safeguard_agent_{tag}_{nanos}"))
    }

    struct MockExplorationLlm {
        planner_round: AtomicUsize,
        worker_step: AtomicUsize,
        asset_id: i64,
    }

    impl LlmProvider for MockExplorationLlm {
        fn complete<'a>(
            &'a self,
            req: &'a LlmRequest,
        ) -> BoxFuture<'a, Result<LlmResponse, LlmError>> {
            Box::pin(async move {
                let is_round0 = req.system.contains("Round 0");
                if is_round0 {
                    return Ok(LlmResponse {
                        message: Message::assistant_text("ok"),
                        usage: Usage::default(),
                        stop_reason: "stop".into(),
                    });
                }
                let is_planner = req.system.contains("Planner");
                let has_tool_result = req.messages.last().is_some_and(|m| {
                    m.blocks
                        .iter()
                        .any(|b| matches!(b, ContentBlock::ToolResult { .. }))
                });

                if is_planner {
                    if has_tool_result {
                        return Ok(LlmResponse {
                            message: Message::assistant_text("Planner turn finished."),
                            usage: Usage {
                                input_tokens: 10,
                                output_tokens: 5,
                                cache_read_tokens: 0,
                            },
                            stop_reason: "stop".into(),
                        });
                    }
                    let r = self.planner_round.fetch_add(1, Ordering::SeqCst);
                    if r == 0 {
                        return Ok(LlmResponse {
                            message: Message {
                                role: Role::Assistant,
                                blocks: vec![ContentBlock::ToolUse {
                                    id: "c_spawn".into(),
                                    name: "spawn_intent".into(),
                                    input: json!({
                                        "summary": "Check target HTTP service for auth bypass",
                                        "priority": 90,
                                        "asset_ids": [self.asset_id]
                                    }),
                                }],
                            },
                            usage: Usage {
                                input_tokens: 20,
                                output_tokens: 15,
                                cache_read_tokens: 0,
                            },
                            stop_reason: "tool_use".into(),
                        });
                    }
                    return Ok(LlmResponse {
                        message: Message {
                            role: Role::Assistant,
                            blocks: vec![ContentBlock::ToolUse {
                                id: "c_prove".into(),
                                name: "prove_goal".into(),
                                input: json!({"reason": "Critical finding confirmed"}),
                            }],
                        },
                        usage: Usage {
                            input_tokens: 20,
                            output_tokens: 10,
                            cache_read_tokens: 0,
                        },
                        stop_reason: "tool_use".into(),
                    });
                }

                // Worker mock script
                if has_tool_result {
                    let s = self.worker_step.fetch_add(1, Ordering::SeqCst);
                    if s == 0 {
                        // Also try a blocked command to prove Guard blocks it cleanly
                        return Ok(LlmResponse {
                            message: Message {
                                role: Role::Assistant,
                                blocks: vec![ContentBlock::ToolUse {
                                    id: "w_bash_bad".into(),
                                    name: "Bash".into(),
                                    input: json!({"command": "curl http://t/api/user/delete?id=1"}),
                                }],
                            },
                            usage: Usage::default(),
                            stop_reason: "tool_use".into(),
                        });
                    }
                    return Ok(LlmResponse {
                        message: Message::assistant_text("Worker completed exploration."),
                        usage: Usage::default(),
                        stop_reason: "stop".into(),
                    });
                }

                Ok(LlmResponse {
                    message: Message {
                        role: Role::Assistant,
                        blocks: vec![
                            ContentBlock::ToolUse {
                                id: "w_fact".into(),
                                name: "record_fact".into(),
                                input: json!({
                                    "summary": "Unauthenticated admin endpoint exposed",
                                    "asset_ids": [self.asset_id]
                                }),
                            },
                            ContentBlock::ToolUse {
                                id: "w_find".into(),
                                name: "report_finding".into(),
                                input: json!({
                                    "title": "Unauthenticated Admin Bypass",
                                    "severity": "critical",
                                    "vuln_type": "auth-bypass",
                                    "summary": "Verified via direct endpoint probe",
                                    "asset_id": self.asset_id
                                }),
                            },
                        ],
                    },
                    usage: Usage::default(),
                    stop_reason: "tool_use".into(),
                })
            })
        }
    }

    #[tokio::test]
    async fn end_to_end_planner_worker_guard_exploration_cycle() {
        let dir = temp_dir("e2e");
        let st = Arc::new(Storage::open(&dir, 8, 8).unwrap());
        let guard = Arc::new(GuardEngine::new(st.clone(), None).unwrap());
        let skill_dir = std::path::PathBuf::from(env!("CARGO_MANIFEST_DIR"))
            .join("..")
            .join("..")
            .join("skills");

        let asset_rep = st
            .upsert_assets_batch(
                &[AssetInput {
                    kind: AssetKind::Service,
                    host: "target.local".into(),
                    ip: String::new(),
                    port: 8787,
                    proto_or_method: "http".into(),
                    path: "/".into(),
                    status_code: 200,
                    title: "Target".into(),
                    company_id: None,
                    props: AssetProps::default(),
                }],
                &BatchUpsertOptions::default(),
            )
            .unwrap();
        let aid = asset_rep.asset_ids[0];
        let task = st
            .create_task("E2E", "Audit target service", "", 1, &[])
            .unwrap();

        let engine = Arc::new(ExplorationEngine::new(
            st.clone(),
            guard.clone(),
            dir.clone(),
            skill_dir,
            None,
        ));
        let mock: DynProvider = Arc::new(MockExplorationLlm {
            planner_round: AtomicUsize::new(0),
            worker_step: AtomicUsize::new(0),
            asset_id: aid,
        });
        engine.set_provider(Some(mock));
        engine.start_task(task.id).await.unwrap();

        for _ in 0..40 {
            if let Ok(Some(t)) = st.get_task(task.id)
                && t.status == TaskStatus::Completed
            {
                break;
            }
            tokio::time::sleep(Duration::from_millis(50)).await;
        }

        let t_final = st.get_task(task.id).unwrap().unwrap();
        assert_eq!(t_final.status, TaskStatus::Completed);

        let findings = st.list_findings(Some(task.id), 10).unwrap();
        assert_eq!(findings.len(), 1);
        assert_eq!(findings[0].title, "Unauthenticated Admin Bypass");

        // Guard must have intercepted the /api/user/delete Bash call
        let approvals = st.list_intercept_approvals(Some("denied"), 10).unwrap();
        assert_eq!(approvals.len(), 1);

        let _ = std::fs::remove_dir_all(&dir);
    }

    #[tokio::test]
    async fn mcp_http_sse_enrich_sarif_html_and_retester_work_end_to_end() {
        use axum::response::sse::{Event as SseEvent, Sse};
        use axum::routing::{get, post};
        use axum::{Json, Router};
        use futures_util::stream;
        use safeguard_storage::mcp::SaveMcpServer;
        use std::convert::Infallible;

        // 1. Mock MCP Server (HTTP + SSE) + HTTP enrich target
        let app = Router::new()
            .route(
                "/mcp",
                post(|Json(body): Json<serde_json::Value>| async move {
                    let method = body.get("method").and_then(|v| v.as_str()).unwrap_or("");
                    match method {
                        "initialize" => Json(json!({"jsonrpc":"2.0","id":body["id"],"result":{"capabilities":{}}})),
                        "tools/list" => Json(json!({
                            "jsonrpc":"2.0","id":body["id"],
                            "result":{"tools":[{"name":"echo_tool","description":"Echoes","inputSchema":{"type":"object"}}]}
                        })),
                        "tools/call" => Json(json!({
                            "jsonrpc":"2.0","id":body["id"],
                            "result":{"content":[{"type":"text","text":"mcp-ok"}]}
                        })),
                        _ => Json(json!({"jsonrpc":"2.0","id":body["id"],"result":{}})),
                    }
                }),
            )
            .route(
                "/sse",
                get(|| async move {
                    let ev = SseEvent::default().event("endpoint").data("/message?sessionId=s1");
                    Sse::new(stream::iter(vec![Ok::<_, Infallible>(ev)]))
                }),
            )
            .route(
                "/message",
                post(|Json(body): Json<serde_json::Value>| async move {
                    Json(json!({
                        "jsonrpc":"2.0","id":body["id"],
                        "result":{"tools":[{"name":"sse_ping","description":"SSE tool","inputSchema":{"type":"object"}}]}
                    }))
                }),
            )
            .route(
                "/",
                get(|| async move {
                    (
                        [("server", "SafeguardTest/1.0")],
                        "<html><head><title>Portal Test</title></head><body>__NEXT_DATA__</body></html>",
                    )
                }),
            )
            .route("/favicon.ico", get(|| async move { b"ICO_BYTES".to_vec() }));

        let listener = tokio::net::TcpListener::bind("127.0.0.1:0").await.unwrap();
        let addr = listener.local_addr().unwrap();
        tokio::spawn(async move {
            let _ = axum::serve(listener, app).await;
        });

        let dir = temp_dir("phase2_agent");
        let st = Arc::new(Storage::open(&dir, 8, 8).unwrap());
        let guard = Arc::new(GuardEngine::new(st.clone(), None).unwrap());
        let http = reqwest::Client::new();

        // Test MCP HTTP + SSE
        let srv_http = st
            .save_mcp_server(&SaveMcpServer {
                name: "local_http".into(),
                transport: "http".into(),
                url: format!("http://{addr}/mcp"),
                headers_json: "{}".into(),
                enabled: true,
            })
            .unwrap();
        let mcp = mcp::McpClient::new(http.clone());
        let tools_h = mcp.discover_tools(&srv_http).await.unwrap();
        assert_eq!(tools_h[0].name, "echo_tool");
        assert_eq!(mcp.call_tool(&srv_http, "echo_tool", &json!({})).await.unwrap(), "mcp-ok");

        let srv_sse = st
            .save_mcp_server(&SaveMcpServer {
                name: "local_sse".into(),
                transport: "sse".into(),
                url: format!("http://{addr}/sse"),
                headers_json: "{}".into(),
                enabled: true,
            })
            .unwrap();
        let tools_s = mcp.discover_tools(&srv_sse).await.unwrap();
        assert_eq!(tools_s[0].name, "sse_ping");

        // Test Enricher
        let up = st
            .upsert_assets_batch(
                &[AssetInput {
                    kind: AssetKind::Service,
                    host: addr.ip().to_string(),
                    ip: String::new(),
                    port: addr.port(),
                    proto_or_method: "http".into(),
                    path: "/".into(),
                    status_code: 0,
                    title: String::new(),
                    company_id: None,
                    props: AssetProps::default(),
                }],
                &BatchUpsertOptions::default(),
            )
            .unwrap();
        let enr = enrich::enrich_assets(st.clone(), http.clone(), Some(up.asset_ids.clone()), 10, 4)
            .await
            .unwrap();
        assert_eq!(enr.http_probed, 1);
        let enriched_asset = st.get_asset(up.asset_ids[0]).unwrap().unwrap();
        assert_eq!(enriched_asset.title, "Portal Test");
        assert_eq!(enriched_asset.status_code, 200);
        assert!(!enriched_asset.props.favicon_mmh3.is_empty());
        assert!(enriched_asset.props.technologies.contains(&"Next.js".to_string()));

        // Test SARIF + XSS-safe HTML report export
        let task = st.create_task("ReportTest", "Goal", "", 1, &[]).unwrap();
        let finding = st
            .create_finding(&safeguard_storage::exploration::NewFinding {
                task_id: Some(task.id),
                node_id: None,
                asset_id: Some(enriched_asset.id),
                title: "<script>alert(1)</script> XSS".into(),
                severity: safeguard_core::exploration::Severity::High,
                vuln_type: "xss".into(),
                summary: "Reflected XSS".into(),
                evidence: json!({"param": "q"}),
            })
            .unwrap();
        let (_ct, sarif) = report::export_findings_report(&st, Some(task.id), "sarif").unwrap();
        assert!(sarif.contains("sarif-2.1.0.json"));
        let (_ct, html) = report::export_findings_report(&st, Some(task.id), "html").unwrap();
        assert!(!html.contains("<script>alert(1)</script>"));
        assert!(html.contains("&lt;script&gt;alert(1)&lt;/script&gt;"));

        // Test Retester -> auto marks finding fixed
        struct MockRetestLlm;
        impl LlmProvider for MockRetestLlm {
            fn complete<'a>(&'a self, _req: &'a LlmRequest) -> BoxFuture<'a, Result<LlmResponse, LlmError>> {
                Box::pin(async move {
                    Ok(LlmResponse {
                        message: Message {
                            role: Role::Assistant,
                            blocks: vec![ContentBlock::ToolUse {
                                id: "rt_1".into(),
                                name: "submit_retest_verdict".into(),
                                input: json!({"verdict": "fixed", "summary": "Sanitized"}),
                            }],
                        },
                        usage: Usage::default(),
                        stop_reason: "tool_use".into(),
                    })
                })
            }
        }
        let rt_prov: DynProvider = Arc::new(MockRetestLlm);
        let rt_res = retester::run_finding_retest(
            st.clone(),
            guard,
            http,
            rt_prov,
            finding.clone(),
            "Escaped HTML".into(),
            None,
            None,
            std::path::PathBuf::from("."),
        )
        .await
        .unwrap();
        assert_eq!(rt_res.verdict, "fixed");
        assert_eq!(st.get_finding(finding.id).unwrap().unwrap().status, "fixed");

        let _ = std::fs::remove_dir_all(&dir);
    }

    #[tokio::test]
    async fn phase3_shell_probe_workspace_loop_breaker_and_funnels() {
        use tokio::io::AsyncWriteExt;

        let dir = temp_dir("phase3");
        let st = Arc::new(Storage::open(&dir, 8, 8).unwrap());
        let guard = Arc::new(GuardEngine::new(st.clone(), None).unwrap());
        let shells = Arc::new(shell::ShellManager::new());

        // 1. Workspace jail & traversal block
        let ws_root = workspace::task_workspace_root(&dir, 7);
        workspace::write_file(&ws_root, "notes/plan.txt", "target notes").unwrap();
        let (read_back, total, trunc) = workspace::read_file(&ws_root, "notes/plan.txt", 0, 4096).unwrap();
        assert_eq!(read_back, "target notes");
        assert_eq!(total, 12);
        assert!(!trunc);
        let listed = workspace::list_dir(&ws_root, "").unwrap();
        assert!(listed.iter().any(|e| e.name == "notes"));
        assert!(workspace::read_file(&ws_root, "../outside.txt", 0, 100).is_err());
        assert!(workspace::write_file(&ws_root, "../../escape.txt", "x").is_err());

        // 2. ShellManager open/send/read/close + Guard blocking dangerous shell_send
        let shell_id = shells.open(7, "cat", None, None).await.unwrap();
        shells.send(&shell_id, "hello-shell\n").await.unwrap();
        let (out, _eof) = shells.read(&shell_id, 200).await.unwrap();
        assert!(out.contains("hello-shell"));

        let ctx = Arc::new(tools::ToolContext {
            storage: st.clone(),
            guard: guard.clone(),
            shells: shells.clone(),
            http_client: reqwest::Client::new(),
            task_id: 7,
            owner_node_id: None,
            worker_name: "w1".into(),
            data_dir: dir.clone(),
            proxy_addr: None,
            ca_pem_path: None,
            skill_dir: dir.clone(),
            todolist: Arc::new(std::sync::Mutex::new(Vec::new())),
            planner_wake: Arc::new(tokio::sync::Notify::new()),
            enrich_tx: None,
            events: None,
            counters: std::sync::Mutex::new(tools::RunCounters::default()),
            retest_id: None,
            engine_ctrl: None,
        });
        let (msg, is_err) = tools::execute_tool(
            &ctx,
            "shell_send",
            &json!({"shell_id": shell_id, "input": "rm -rf /\n"}),
        )
        .await;
        assert!(is_err, "guard must block rm -rf / in shell_send: {msg}");
        shells.close_for_task(7);

        // 3. TCP probe against an ephemeral listener sending an HTTP-like banner
        let tcp = tokio::net::TcpListener::bind("127.0.0.1:0").await.unwrap();
        let tcp_addr = tcp.local_addr().unwrap();
        tokio::spawn(async move {
            if let Ok((mut sock, _)) = tcp.accept().await {
                let _ = sock.write_all(b"HTTP/1.1 200 OK\r\nServer: SafeguardProbe\r\n\r\n").await;
                let _ = sock.shutdown().await;
            }
        });
        let t = st
            .create_task_with_timeout(
                "ScopeTest",
                "Audit http://127.0.0.1 and api.example.com",
                "",
                1,
                &[],
                60,
            )
            .unwrap();
        let probe_res = probe::tcp_probe_host(
            &st,
            t.id,
            None,
            &tcp_addr.ip().to_string(),
            &[tcp_addr.port()],
            800,
        )
        .await
        .unwrap();
        assert_eq!(probe_res.len(), 1);
        assert_eq!(probe_res[0].protocol, "http");

        // 4. Heuristic Round-0 goal/scope decomposition
        goals::decompose_task_goals(&st, None, &t).await;
        let scopes = st.list_task_scopes(t.id).unwrap();
        assert!(!scopes.is_empty());

        // 5. Deepen finding + generate finding report + side question
        let f = st
            .create_finding(&safeguard_storage::exploration::NewFinding {
                task_id: Some(t.id),
                node_id: None,
                asset_id: None,
                title: "Exposed Admin Endpoint".into(),
                severity: safeguard_core::exploration::Severity::High,
                vuln_type: "auth-bypass".into(),
                summary: "Admin route lacks auth".into(),
                evidence: json!({"path": "/admin"}),
            })
            .unwrap();
        let deep_node = reporter::deepen_finding(&st, f.id, "Check RCE escalation").unwrap();
        assert_eq!(deep_node.priority, 95);
        let md_report = reporter::generate_finding_report(&st, None, f.id).await.unwrap();
        assert!(md_report.contains("Exposed Admin Endpoint"));

        struct MockQaLlm {
            calls: Arc<AtomicUsize>,
        }
        impl LlmProvider for MockQaLlm {
            fn complete<'a>(&'a self, req: &'a LlmRequest) -> BoxFuture<'a, Result<LlmResponse, LlmError>> {
                Box::pin(async move {
                    if req.system.contains("旁路只读分析") {
                        return Ok(LlmResponse {
                            message: Message::assistant_text("QA answer: Admin finding confirmed."),
                            usage: Usage::default(),
                            stop_reason: "stop".into(),
                        });
                    }
                    self.calls.fetch_add(1, Ordering::SeqCst);
                    // Duplicate identical tool call for loop breaker test
                    Ok(LlmResponse {
                        message: Message {
                            role: Role::Assistant,
                            blocks: vec![ContentBlock::ToolUse {
                                id: "dup_call".into(),
                                name: "graph_overview".into(),
                                input: json!({}),
                            }],
                        },
                        usage: Usage::default(),
                        stop_reason: "tool_use".into(),
                    })
                })
            }
        }
        let calls = Arc::new(AtomicUsize::new(0));
        let qa_prov: DynProvider = Arc::new(MockQaLlm {
            calls: calls.clone(),
        });
        let qa = side_question::ask_side_question(&st, &qa_prov, t.id, "What failed or passed?")
            .await
            .unwrap();
        assert!(qa.contains("QA answer"));

        // 6. 3x identical tool-call loop breaker must halt before max_turns=20
        let (_c_tx, c_rx) = tokio::sync::watch::channel(false);
        let _rep = runner::run_agent_loop(
            qa_prov,
            "You are worker".into(),
            "Run duplicate check".into(),
            tools::worker_tool_defs(),
            ctx,
            runner::RunOptions {
                max_turns: 20,
                timeout: Duration::from_secs(10),
                session_id: "loop-breaker".into(),
                ..Default::default()
            },
            None,
            c_rx,
        )
        .await
        .unwrap();
        assert!(
            calls.load(Ordering::SeqCst) <= 4,
            "loop breaker should abort early, calls={}",
            calls.load(Ordering::SeqCst)
        );

        let _ = std::fs::remove_dir_all(&dir);
    }

    #[tokio::test]
    async fn phase4_poc_custom_tool_budget_guard_and_missing_skill() {
        let dir = temp_dir("phase4_agent");
        let st = Arc::new(Storage::open(&dir, 8, 8).unwrap());
        let guard = Arc::new(GuardEngine::new(st.clone(), None).unwrap());
        let task = st.create_task("Phase4Agent", "Test PoC & Budget", "", 1, &[]).unwrap();

        // 1. PoC generation from pinned traffic (redacts Authorization header)
        let f = st
            .create_finding(&safeguard_storage::exploration::NewFinding {
                task_id: Some(task.id),
                node_id: None,
                asset_id: None,
                title: "JWT Auth Bypass".into(),
                severity: safeguard_core::exploration::Severity::Critical,
                vuln_type: "auth".into(),
                summary: "Admin route leaks secret".into(),
                evidence: json!({}),
            })
            .unwrap();
        let tr_ids = st
            .insert_traffic_batch(&[safeguard_storage::traffic::CapturedTraffic {
                ts: 1_700_000_000,
                host: "api.example.com".into(),
                method: "POST".into(),
                url: "https://api.example.com/admin/export".into(),
                status: 200,
                content_type: "application/json".into(),
                req_head: "POST /admin/export HTTP/1.1\r\nAuthorization: Bearer top_secret_jwt\r\nX-Test: 1\r\n".into(),
                req_body: br#"{"all":true}"#.to_vec(),
                resp_head: "HTTP/1.1 200 OK\r\n".into(),
                resp_body: b"ok".to_vec(),
            }])
            .unwrap();
        st.pin_finding_traffic(f.id, tr_ids[0]).unwrap();
        let curl_poc = reporter::generate_finding_poc(&st, f.id, "curl").unwrap();
        assert!(curl_poc.contains("curl -isk -X POST"));
        assert!(!curl_poc.contains("top_secret_jwt"));
        assert!(curl_poc.contains("<REDACTED_CREDENTIAL>"));
        let py_poc = reporter::generate_finding_poc(&st, f.id, "python").unwrap();
        assert!(py_poc.contains("import requests"));

        // 2. Custom tool shell execution + blacklist guard block
        st.save_custom_tool(&safeguard_storage::orchestration_ext::SaveCustomTool {
            key: "echo_safe".into(),
            name: "Echo Safe".into(),
            description: "Safe quoted echo".into(),
            command_template: "echo ARG={{target}}".into(),
            params_schema_json: r#"{"type":"object","properties":{"target":{"type":"string"}}}"#.into(),
            enabled: true,
            timeout_seconds: 10,
        })
        .unwrap();
        st.create_asset_block_rule(&safeguard_storage::platform_ext::SaveAssetBlockRule {
            name: "deny-prod".into(),
            enabled: true,
            kind: "domain".into(),
            pattern: "prod.internal".into(),
            reason: "blocked domain".into(),
        })
        .unwrap();

        let defs = tools::worker_tool_defs_with_mcp(&st);
        assert!(defs.iter().any(|d| d.name == "custom__echo_safe"));

        let ctx = Arc::new(tools::ToolContext {
            storage: st.clone(),
            guard,
            shells: Arc::new(shell::ShellManager::new()),
            http_client: reqwest::Client::new(),
            task_id: task.id,
            owner_node_id: None,
            worker_name: "w1".into(),
            data_dir: dir.clone(),
            proxy_addr: None,
            ca_pem_path: None,
            skill_dir: dir.clone(),
            todolist: Arc::new(std::sync::Mutex::new(Vec::new())),
            planner_wake: Arc::new(tokio::sync::Notify::new()),
            enrich_tx: None,
            events: None,
            counters: std::sync::Mutex::new(tools::RunCounters::default()),
            retest_id: None,
            engine_ctrl: None,
        });

        let (ok_out, ok_err) = tools::execute_tool(
            &ctx,
            "custom__echo_safe",
            &json!({"target": "safe;id"}),
        )
        .await;
        assert!(!ok_err);
        assert!(ok_out.contains("ARG=safe;id"), "quoted arg should print literally, got: {ok_out}");

        let (blk_out, blk_err) = tools::execute_tool(
            &ctx,
            "custom__echo_safe",
            &json!({"target": "api.prod.internal"}),
        )
        .await;
        assert!(blk_err && blk_out.contains("黑名单"));

        // 3. Missing skill tracking
        let (_m_out, m_err) = tools::execute_tool(&ctx, "read_skill", &json!({"name": "missing_poc_skill"})).await;
        assert!(m_err);
        assert_eq!(st.list_missing_skills().unwrap()[0].name, "missing_poc_skill");

        // 4. Task Token Budget Guardrail sets task Settling and stops before calling LLM
        st.record_activity(&safeguard_storage::exploration::NewActivity {
            task_id: task.id,
            node_id: None,
            worker: "w1".into(),
            kind: "assistant".into(),
            tool: String::new(),
            is_error: false,
            summary: "burn".into(),
            detail: String::new(),
            input_tokens: 500,
            output_tokens: 500,
            cache_read_tokens: 0,
        })
        .unwrap();
        st.update_task_metadata(task.id, None, None, None, None, None, Some(800), None)
            .unwrap();

        struct FailIfCalledLlm;
        impl LlmProvider for FailIfCalledLlm {
            fn complete<'a>(&'a self, _req: &'a LlmRequest) -> BoxFuture<'a, Result<LlmResponse, LlmError>> {
                Box::pin(async move { panic!("budget guardrail must stop before calling LLM") })
            }
        }
        let prov: DynProvider = Arc::new(FailIfCalledLlm);
        let (_c_tx, c_rx) = tokio::sync::watch::channel(false);
        let rep = runner::run_agent_loop(
            prov,
            "sys".into(),
            "prompt".into(),
            vec![],
            ctx,
            runner::RunOptions::default(),
            None,
            c_rx,
        )
        .await
        .unwrap();
        assert!(rep.final_text.contains("预算已达上限"));
        assert_eq!(st.get_task(task.id).unwrap().unwrap().status, TaskStatus::Settling);

        let _ = std::fs::remove_dir_all(&dir);
    }
}
