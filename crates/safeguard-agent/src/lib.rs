pub mod capabilities;
pub mod engine;
pub mod enrich;
pub mod evolution;
pub mod goals;
pub mod mcp;
pub mod native_recon;
pub mod plain_report;
pub mod probe;
pub mod process;
pub mod prompts;
pub mod report;
pub mod reporter;
pub mod retester;
pub mod runner;
pub mod shell;
pub mod side_question;
pub mod token_opt;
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
                    ..Default::default()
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
        let http = reqwest::Client::builder().no_proxy().build().unwrap();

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
                    ..Default::default()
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

        // Test Retester -> enforces live probe before accepting fixed/reproducible verdict
        struct MockRetestLlm {
            turn: std::sync::atomic::AtomicUsize,
        }
        impl LlmProvider for MockRetestLlm {
            fn complete<'a>(&'a self, _req: &'a LlmRequest) -> BoxFuture<'a, Result<LlmResponse, LlmError>> {
                Box::pin(async move {
                    let step = self.turn.fetch_add(1, std::sync::atomic::Ordering::SeqCst);
                    if step == 0 {
                        Ok(LlmResponse {
                            message: Message {
                                role: Role::Assistant,
                                blocks: vec![ContentBlock::ToolUse {
                                    id: "rt_probe".into(),
                                    name: "Bash".into(),
                                    input: json!({"command": "echo retest_probe_ok"}),
                                }],
                            },
                            usage: Usage::default(),
                            stop_reason: "tool_use".into(),
                        })
                    } else {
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
                    }
                })
            }
        }
        let rt_prov: DynProvider = Arc::new(MockRetestLlm {
            turn: std::sync::atomic::AtomicUsize::new(0),
        });
        let rt_res = retester::run_finding_retest(
            st.clone(),
            guard,
            Arc::new(process::ProcessSupervisor::new_fallback()),
            http,
            rt_prov,
            finding.clone(),
            "Escaped HTML".into(),
            None,
            None,
            std::path::PathBuf::from("."),
            dir.clone(),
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

        // 2. ShellManager open/send/read/close + Guard blocking dangerous shell_send + task ownership
        let shell_id = shells.open(7, None, "cat", &ws_root, None, None, None).await.unwrap();
        shells.send(7, &shell_id, "hello-shell\n").await.unwrap();
        assert!(shells.send(999, &shell_id, "hijack\n").await.is_err());
        let (out, _eof) = shells.read(7, &shell_id, 200).await.unwrap();
        assert!(out.contains("hello-shell"));

        let (_c_tx, c_rx) = tokio::sync::watch::channel(false);
        let ctx = Arc::new(tools::ToolContext {
            storage: st.clone(),
            guard: guard.clone(),
            shells: shells.clone(),
            processes: Arc::new(process::ProcessSupervisor::new_fallback()),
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
            read_cache: None,
            token_opt: None,
            token_stats: None,
            verifier: None,
            conversation_id: None,
            live_steps: None,
            delegation_depth: 0,
            agent_key: String::new(),
            agent_name: String::new(),
            parent_span_id: String::new(),
            active_call_id: std::sync::Mutex::new(String::new()),
            last_child_traces: std::sync::Mutex::new(Vec::new()),
            cancel_rx: c_rx,
        });
        let (msg, is_err) = tools::execute_tool(
            &ctx,
            "shell_send",
            &json!({"session_id": shell_id, "text": "rm -rf /\n"}),
        )
        .await;
        assert!(is_err, "guard must block rm -rf / in shell_send: {msg}");
        shells.close_for_task(7).await;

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
        assert!(curl_poc.contains("Bearer top_secret_jwt"));
        assert!(!curl_poc.contains("<REDACTED_CREDENTIAL>"));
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
            ..Default::default()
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

        let (_c_tx, c_rx) = tokio::sync::watch::channel(false);
        let ctx = Arc::new(tools::ToolContext {
            storage: st.clone(),
            guard,
            shells: Arc::new(shell::ShellManager::new()),
            processes: Arc::new(process::ProcessSupervisor::new_fallback()),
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
            read_cache: None,
            token_opt: None,
            token_stats: None,
            verifier: None,
            conversation_id: None,
            live_steps: None,
            delegation_depth: 0,
            agent_key: String::new(),
            agent_name: String::new(),
            parent_span_id: String::new(),
            active_call_id: std::sync::Mutex::new(String::new()),
            last_child_traces: std::sync::Mutex::new(Vec::new()),
            cancel_rx: c_rx.clone(),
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
            ..Default::default()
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
        assert_eq!(st.get_task(task.id).unwrap().unwrap().status, TaskStatus::Paused);

        let _ = std::fs::remove_dir_all(&dir);
    }

    fn test_tool_ctx(
        st: &Arc<Storage>,
        guard: &Arc<GuardEngine>,
        processes: &Arc<process::ProcessSupervisor>,
        dir: &std::path::Path,
        task_id: i64,
        cancel_rx: tokio::sync::watch::Receiver<bool>,
    ) -> Arc<tools::ToolContext> {
        Arc::new(tools::ToolContext {
            storage: st.clone(),
            guard: guard.clone(),
            shells: Arc::new(shell::ShellManager::with_processes(processes.clone())),
            processes: processes.clone(),
            http_client: reqwest::Client::new(),
            task_id,
            owner_node_id: Some(101),
            worker_name: "worker-test".into(),
            data_dir: dir.to_path_buf(),
            proxy_addr: None,
            ca_pem_path: None,
            skill_dir: dir.to_path_buf(),
            todolist: Arc::new(std::sync::Mutex::new(Vec::new())),
            planner_wake: Arc::new(tokio::sync::Notify::new()),
            enrich_tx: None,
            events: None,
            counters: std::sync::Mutex::new(tools::RunCounters::default()),
            retest_id: None,
            engine_ctrl: None,
            read_cache: None,
            token_opt: None,
            token_stats: None,
            verifier: None,
            conversation_id: None,
            live_steps: None,
            delegation_depth: 0,
            agent_key: String::new(),
            agent_name: String::new(),
            parent_span_id: String::new(),
            active_call_id: std::sync::Mutex::new(String::new()),
            last_child_traces: std::sync::Mutex::new(Vec::new()),
            cancel_rx,
        })
    }

    fn is_pid_running(pid: i32) -> bool {
        if pid <= 1 {
            return false;
        }
        #[cfg(unix)]
        {
            if unsafe { libc::kill(pid, 0) } != 0 {
                return false;
            }
            if let Ok(stat) = std::fs::read_to_string(format!("/proc/{pid}/stat"))
                && let Some(rp) = stat.rfind(')')
            {
                let state = stat[rp + 2..].chars().next().unwrap_or('R');
                return state != 'Z';
            }
            true
        }
        #[cfg(not(unix))]
        false
    }

    async fn wait_pid_dead(pid: i32) -> bool {
        for _ in 0..25 {
            if !is_pid_running(pid) {
                return true;
            }
            tokio::time::sleep(Duration::from_millis(20)).await;
        }
        !is_pid_running(pid)
    }

    async fn wait_pid_file(path: &std::path::Path) -> i32 {
        for _ in 0..100 {
            if let Ok(txt) = std::fs::read_to_string(path)
                && let Ok(pid) = txt.trim().parse::<i32>()
                && pid > 1
            {
                return pid;
            }
            tokio::time::sleep(Duration::from_millis(20)).await;
        }
        panic!("timed out waiting for pid file {}", path.display());
    }

    #[tokio::test]
    async fn reaps_detached_setsid_and_background_grandchildren_on_exit() {
        let dir = temp_dir("reap_setsid");
        let st = Arc::new(Storage::open(&dir, 8, 8).unwrap());
        // Disable built-in rules in this test DB so we exercise Layer 1/2 process reaping directly.
        for r in st.list_intercept_rules().unwrap() {
            st.delete_intercept_rule(r.id).unwrap();
        }
        let guard = Arc::new(GuardEngine::new(st.clone(), None).unwrap());
        let processes = Arc::new(process::ProcessSupervisor::new_fallback());
        let (_tx, rx) = tokio::sync::watch::channel(false);
        let ctx = test_tool_ctx(&st, &guard, &processes, &dir, 11, rx);

        let t0 = std::time::Instant::now();
        let (out, is_err) = tools::execute_tool(
            &ctx,
            "Bash",
            &json!({
                "command": "sleep 60 & echo $! > bg.pid; setsid sh -c 'echo $$ > ss.pid; exec sleep 60' >/dev/null 2>&1 & sleep 0.15",
                "timeout_secs": 15
            }),
        )
        .await;
        let elapsed = t0.elapsed();
        assert!(!is_err, "unexpected bash error: {out}");
        assert!(
            elapsed < Duration::from_secs(3),
            "background stdout holder must not hang Bash: elapsed={elapsed:?}"
        );
        assert!(
            out.contains("已自动回收") && processes.stats(0).total_escaped_killed >= 1,
            "expected escaped process reap counter/message, got out={out}"
        );

        let ws_root = workspace::task_workspace_root(&dir, 11);
        let bg_pid = wait_pid_file(&ws_root.join("bg.pid")).await;
        let ss_pid = wait_pid_file(&ws_root.join("ss.pid")).await;
        assert!(wait_pid_dead(bg_pid).await, "bg pid {bg_pid} survived!");
        assert!(wait_pid_dead(ss_pid).await, "setsid pid {ss_pid} survived!");

        let _ = std::fs::remove_dir_all(&dir);
    }

    #[tokio::test]
    async fn reaps_process_tree_on_timeout_cancel_and_output_flood() {
        let dir = temp_dir("reap_tmo_cancel_flood");
        let st = Arc::new(Storage::open(&dir, 8, 8).unwrap());
        let guard = Arc::new(GuardEngine::new(st.clone(), None).unwrap());
        let processes = Arc::new(process::ProcessSupervisor::new_fallback());
        let ws_root = workspace::task_workspace_root(&dir, 12);

        // 1. Timeout reaping
        let (_tx1, rx1) = tokio::sync::watch::channel(false);
        let ctx1 = test_tool_ctx(&st, &guard, &processes, &dir, 12, rx1);
        let t0 = std::time::Instant::now();
        let (out1, err1) = tools::execute_tool(
            &ctx1,
            "Bash",
            &json!({"command": "echo $$ > to.pid; exec sleep 60", "timeout_secs": 1}),
        )
        .await;
        assert!(err1 && out1.contains("timed out"));
        assert!(t0.elapsed() < Duration::from_secs(4));
        let to_pid = wait_pid_file(&ws_root.join("to.pid")).await;
        assert!(wait_pid_dead(to_pid).await, "timeout pid {to_pid} survived");

        // 2. Mid-flight cancel_rx reaping
        let (tx2, rx2) = tokio::sync::watch::channel(false);
        let ctx2 = test_tool_ctx(&st, &guard, &processes, &dir, 12, rx2);
        let h = tokio::spawn(async move {
            tools::execute_tool(
                &ctx2,
                "Bash",
                &json!({"command": "echo $$ > can.pid; exec sleep 60", "timeout_secs": 30}),
            )
            .await
        });
        let can_pid = wait_pid_file(&ws_root.join("can.pid")).await;
        let tc = std::time::Instant::now();
        let _ = tx2.send(true);
        let (out2, err2) = h.await.unwrap();
        assert!(err2 && out2.contains("cancelled"), "got: {out2}");
        assert!(tc.elapsed() < Duration::from_secs(2));
        assert!(wait_pid_dead(can_pid).await, "cancelled pid {can_pid} survived");

        // 3. Output flood (>4 MiB) termination
        let (_tx3, rx3) = tokio::sync::watch::channel(false);
        let ctx3 = test_tool_ctx(&st, &guard, &processes, &dir, 12, rx3);
        let tf = std::time::Instant::now();
        let (out3, err3) = tools::execute_tool(
            &ctx3,
            "Bash",
            &json!({"command": "yes safeguard_flood_line", "timeout_secs": 30}),
        )
        .await;
        assert!(err3 && out3.contains("output flood"), "got: {out3}");
        assert!(tf.elapsed() < Duration::from_secs(3));
        assert!(processes.stats(0).total_output_flood_killed >= 1);

        let _ = std::fs::remove_dir_all(&dir);
    }

    #[tokio::test]
    async fn shell_manager_enforces_per_task_limit_workspace_cwd_and_reaps_children() {
        let dir = temp_dir("shell_hardening");
        let processes = Arc::new(process::ProcessSupervisor::new_fallback());
        let shells = Arc::new(shell::ShellManager::with_processes(processes));
        let ws_root = workspace::task_workspace_root(&dir, 42);

        let sid1 = shells
            .open(42, Some(9), "sh", &ws_root, None, None, None)
            .await
            .unwrap();
        shells.send(42, &sid1, "pwd\n").await.unwrap();
        let (pwd_out, alive) = shells.read(42, &sid1, 250).await.unwrap();
        assert!(alive);
        assert!(
            pwd_out.contains(&ws_root.to_string_lossy().to_string()),
            "expected cwd {}, got {pwd_out}",
            ws_root.display()
        );

        shells
            .send(42, &sid1, "sleep 60 & echo SHBG=$!\n")
            .await
            .unwrap();
        let mut bg_out = String::new();
        for _ in 0..20 {
            let (chunk, _) = shells.read(42, &sid1, 50).await.unwrap();
            bg_out.push_str(&chunk);
            if bg_out.contains("SHBG=") {
                break;
            }
        }
        let shbg_pid: i32 = bg_out
            .split("SHBG=")
            .nth(1)
            .and_then(|s| s.split_whitespace().next())
            .and_then(|s| s.parse().ok())
            .expect("SHBG pid");

        for _ in 0..3 {
            shells
                .open(42, Some(9), "cat", &ws_root, None, None, None)
                .await
                .unwrap();
        }
        let fifth = shells.open(42, Some(9), "cat", &ws_root, None, None, None).await;
        assert!(
            matches!(fifth, Err(ref e) if e.contains("max interactive shells per task")),
            "expected per-task limit error, got {fifth:?}"
        );

        let closed = shells.close_for_task(42).await;
        assert_eq!(closed, 4);
        assert_eq!(shells.active_count(), 0);
        assert!(wait_pid_dead(shbg_pid).await, "shell child {shbg_pid} survived");

        let _ = std::fs::remove_dir_all(&dir);
    }

    #[tokio::test]
    async fn pause_and_delete_task_reap_active_command_and_workspace() {
        let dir = temp_dir("engine_pause_delete");
        let st = Arc::new(Storage::open(&dir, 8, 8).unwrap());
        let guard = Arc::new(GuardEngine::new(st.clone(), None).unwrap());
        let engine = Arc::new(engine::ExplorationEngine::new(
            st.clone(),
            guard,
            dir.clone(),
            dir.clone(),
            None,
        ));

        struct PauseTestLlm {
            planner_calls: AtomicUsize,
            worker_calls: AtomicUsize,
        }

        impl LlmProvider for PauseTestLlm {
            fn complete<'a>(
                &'a self,
                req: &'a LlmRequest,
            ) -> BoxFuture<'a, Result<LlmResponse, LlmError>> {
                Box::pin(async move {
                    if req.system.contains("Round 0") {
                        return Ok(LlmResponse {
                            message: Message::assistant_text("ok"),
                            usage: Usage::default(),
                            stop_reason: "stop".into(),
                        });
                    }
                    if req.system.contains("Planner") {
                        let n = self.planner_calls.fetch_add(1, Ordering::SeqCst);
                        if n == 0 {
                            return Ok(LlmResponse {
                                message: Message {
                                    role: Role::Assistant,
                                    blocks: vec![ContentBlock::ToolUse {
                                        id: "p_spawn".into(),
                                        name: "spawn_intent".into(),
                                        input: json!({
                                            "summary": "Long running command test",
                                            "priority": 90
                                        }),
                                    }],
                                },
                                usage: Usage::default(),
                                stop_reason: "tool_use".into(),
                            });
                        }
                        return Ok(LlmResponse {
                            message: Message::assistant_text("waiting"),
                            usage: Usage::default(),
                            stop_reason: "stop".into(),
                        });
                    }
                    // Worker spawns a 60s sleep on its first call
                    let w = self.worker_calls.fetch_add(1, Ordering::SeqCst);
                    if w == 0 {
                        return Ok(LlmResponse {
                            message: Message {
                                role: Role::Assistant,
                                blocks: vec![ContentBlock::ToolUse {
                                    id: "w_bash".into(),
                                    name: "Bash".into(),
                                    input: json!({
                                        "command": "echo $$ > live.pid; exec sleep 60",
                                        "timeout_secs": 60
                                    }),
                                }],
                            },
                            usage: Usage::default(),
                            stop_reason: "tool_use".into(),
                        });
                    }
                    Ok(LlmResponse {
                        message: Message::assistant_text("done"),
                        usage: Usage::default(),
                        stop_reason: "stop".into(),
                    })
                })
            }
        }

        let prov: DynProvider = Arc::new(PauseTestLlm {
            planner_calls: AtomicUsize::new(0),
            worker_calls: AtomicUsize::new(0),
        });
        engine.set_provider(Some(prov));

        let task = st
            .create_task("PauseReapTask", "Verify pause/delete reaping", "", 1, &[])
            .unwrap();
        engine.start_task(task.id).await.unwrap();

        let ws_root = workspace::task_workspace_root(&dir, task.id);
        let live_pid = wait_pid_file(&ws_root.join("live.pid")).await;
        assert!(is_pid_running(live_pid), "expected live child {live_pid}");

        let tp = std::time::Instant::now();
        engine.pause_task(task.id).await.unwrap();
        assert!(
            tp.elapsed() < Duration::from_secs(3),
            "pause_task took {:?}",
            tp.elapsed()
        );
        assert!(wait_pid_dead(live_pid).await, "live pid {live_pid} survived pause");
        assert_eq!(st.get_task(task.id).unwrap().unwrap().status, TaskStatus::Paused);

        // Intent must be restored back to open for future resume
        let mut intent_state = String::new();
        for _ in 0..40 {
            let ov = st.graph_overview(task.id).unwrap();
            if let Some(intent) = ov.intents.first() {
                intent_state = intent.state.clone();
                if intent_state == "open" {
                    break;
                }
            }
            tokio::time::sleep(Duration::from_millis(25)).await;
        }
        assert_eq!(intent_state, "open", "paused intent should reset to open");

        let td = std::time::Instant::now();
        let deleted = engine.delete_task(task.id).await.unwrap();
        assert!(deleted);
        assert!(td.elapsed() < Duration::from_secs(3));
        assert!(!ws_root.exists(), "task workspace must be removed on delete_task");

        let _ = std::fs::remove_dir_all(&dir);
    }

    #[tokio::test]
    async fn capabilities_script_body_plain_report_and_evolution() {
        let dir = temp_dir("overhaul_agent");
        let skill_dir = dir.join("skills");
        std::fs::create_dir_all(&skill_dir).unwrap();
        let st = Arc::new(Storage::open(&dir, 8, 8).unwrap());
        let guard = Arc::new(GuardEngine::new(st.clone(), None).unwrap());

        // 1. Pluggable capability resolution
        let agent = st
            .save_agent(&safeguard_storage::orchestration_ext::SaveAgentInput {
                key: "custom_probe".into(),
                name: "专项脚本探测手".into(),
                role: "specialist".into(),
                tool_groups: vec!["web".into(), "scripts".into()],
                scripts: vec!["http_fingerprint".into()],
                skills: vec!["*".into()],
                ..Default::default()
            })
            .unwrap();
        let resolved = capabilities::resolve_tools_for_agent(&st, &agent);
        assert!(resolved.iter().any(|t| t.name == "web_fetch"));
        assert!(resolved.iter().any(|t| t.name == "list_scripts"));
        assert!(resolved.iter().any(|t| t.name == "custom__http_fingerprint"));
        assert!(!resolved.iter().any(|t| t.name == "Bash"));

        // 2. script_body execution + stats tracking
        st.save_custom_tool(&safeguard_storage::orchestration_ext::SaveCustomTool {
            key: "body_echo".into(),
            name: "Body Echo".into(),
            description: "Executes script body".into(),
            command_template: "{{script}}".into(),
            params_schema_json: r#"{"type":"object","properties":{"msg":{"type":"string"}}}"#.into(),
            enabled: true,
            timeout_seconds: 10,
            language: "bash".into(),
            script_body: "echo \"BODY_OUT:$SG_ARG_MSG\"".into(),
            ..Default::default()
        })
        .unwrap();
        let (_c_tx, c_rx) = tokio::sync::watch::channel(false);
        let ctx = Arc::new(tools::ToolContext {
            storage: st.clone(),
            guard,
            shells: Arc::new(shell::ShellManager::new()),
            processes: Arc::new(process::ProcessSupervisor::new_fallback()),
            http_client: reqwest::Client::new(),
            task_id: 0,
            owner_node_id: None,
            worker_name: "dispatcher".into(),
            data_dir: dir.clone(),
            proxy_addr: None,
            ca_pem_path: None,
            skill_dir: skill_dir.clone(),
            todolist: Arc::new(std::sync::Mutex::new(Vec::new())),
            planner_wake: Arc::new(tokio::sync::Notify::new()),
            enrich_tx: None,
            events: None,
            counters: std::sync::Mutex::new(tools::RunCounters::default()),
            retest_id: None,
            engine_ctrl: None,
            read_cache: None,
            token_opt: None,
            token_stats: None,
            verifier: None,
            conversation_id: None,
            live_steps: None,
            delegation_depth: 0,
            agent_key: String::new(),
            agent_name: String::new(),
            parent_span_id: String::new(),
            active_call_id: std::sync::Mutex::new(String::new()),
            last_child_traces: std::sync::Mutex::new(Vec::new()),
            cancel_rx: c_rx,
        });
        let (out, err) =
            tools::execute_tool(&ctx, "custom__body_echo", &json!({"msg": "hello_script"})).await;
        assert!(!err, "script body execution failed: {out}");
        assert!(out.contains("BODY_OUT:hello_script"));
        let sc_after = st.get_custom_tool("body_echo").unwrap().unwrap();
        assert_eq!(sc_after.use_count, 1);
        assert_eq!(sc_after.success_count, 1);

        // 3. Plain-language report fallback
        let arep = st
            .upsert_assets_batch(
                &[AssetInput {
                    kind: AssetKind::Service,
                    host: "10.1.2.3".into(),
                    port: 6379,
                    proto_or_method: "redis".into(),
                    ..Default::default()
                }],
                &BatchUpsertOptions::default(),
            )
            .unwrap();
        let rpt = plain_report::generate_plain_report(
            &st,
            None,
            None,
            Some(&arep.asset_ids),
            Some("Redis 测试简报"),
        )
        .await
        .unwrap();
        assert!(rpt.markdown.contains("## 这是什么"));
        assert!(rpt.markdown.contains("## 能做什么"));
        assert!(rpt.markdown.contains("## 怎么用"));
        assert!(rpt.how_to_use.contains("redis-cli"));

        // 4. Evolution analyze + apply (missing skill -> creates SKILL.md)
        st.record_missing_skill("graphql-audit").unwrap();
        let created_props = evolution::analyze_and_propose(&st, &skill_dir, None, None)
            .await
            .unwrap();
        assert!(!created_props.is_empty());
        let skill_prop = created_props
            .iter()
            .find(|p| p.kind == "skill_create" && p.target_key == "graphql-audit")
            .unwrap();
        let applied = evolution::apply_evolution_proposal(&st, &skill_dir, skill_prop.id).unwrap();
        assert_eq!(applied.status, "applied");
        assert!(skill_dir.join("graphql-audit/SKILL.md").is_file());

        let _ = std::fs::remove_dir_all(&dir);
    }

    #[tokio::test]
    async fn pause_releases_concurrency_slot_and_planner_gate_skips_backlog() {
        let dir = temp_dir("pause_slot_gate");
        std::fs::create_dir_all(&dir).unwrap();
        let st = Arc::new(Storage::open(&dir, 8, 8).unwrap());
        let guard = Arc::new(GuardEngine::new(st.clone(), None).unwrap());
        let engine = Arc::new(ExplorationEngine::new(
            st.clone(),
            guard,
            dir.clone(),
            dir.join("skills"),
            None,
        ));
        engine.set_max_concurrent_tasks(1);

        struct GateLlm {
            planner_calls: AtomicUsize,
        }
        impl LlmProvider for GateLlm {
            fn complete<'a>(
                &'a self,
                req: &'a LlmRequest,
            ) -> BoxFuture<'a, Result<LlmResponse, LlmError>> {
                Box::pin(async move {
                    if req.system.contains("Round 0") {
                        return Ok(LlmResponse {
                            message: Message::assistant_text("ok"),
                            usage: Usage::default(),
                            stop_reason: "stop".into(),
                        });
                    }
                    if req.system.contains("Planner") {
                        self.planner_calls.fetch_add(1, Ordering::SeqCst);
                        return Ok(LlmResponse {
                            message: Message::assistant_text("waiting on backlog"),
                            usage: Usage::default(),
                            stop_reason: "stop".into(),
                        });
                    }
                    tokio::time::sleep(Duration::from_secs(5)).await;
                    Ok(LlmResponse {
                        message: Message::assistant_text("done"),
                        usage: Usage::default(),
                        stop_reason: "stop".into(),
                    })
                })
            }
        }
        let llm = Arc::new(GateLlm {
            planner_calls: AtomicUsize::new(0),
        });
        let prov: DynProvider = llm.clone();
        engine.set_provider(Some(prov));

        let t1 = st.create_task("T1", "Goal 1", "", 1, &[]).unwrap();
        let t2 = st.create_task("T2", "Goal 2", "", 1, &[]).unwrap();
        // Pre-fill 4 open intents on T1 so planner gate skips with backlog_full once round_no > 0
        for idx in 0..4 {
            st.add_exploration_node(
                t1.id,
                safeguard_core::exploration::NodeKind::Intent,
                "open",
                50,
                &format!("Queued work item {idx}"),
                &json!({}),
                "planner",
                &[],
                safeguard_core::exploration::EdgeRel::Spawns,
                &[],
            )
            .unwrap();
        }
        st.increment_task_round(t1.id).unwrap();

        engine.start_task(t1.id).await.unwrap();
        engine.start_task(t2.id).await.unwrap();
        assert_eq!(st.get_task(t2.id).unwrap().unwrap().status, TaskStatus::Queued);

        // Allow spawned planner_loop on t1 to evaluate the zero-token backlog gate before pausing.
        for _ in 0..40 {
            if engine.token_efficiency_stats().planner_skips >= 1 {
                break;
            }
            tokio::time::sleep(Duration::from_millis(15)).await;
        }
        assert!(engine.token_efficiency_stats().planner_skips >= 1);
        assert_eq!(llm.planner_calls.load(Ordering::SeqCst), 0);

        // Pausing t1 must release the single parallel slot and immediately promote t2 to Running!
        engine.pause_task(t1.id).await.unwrap();
        assert_eq!(st.get_task(t1.id).unwrap().unwrap().status, TaskStatus::Paused);
        assert_eq!(st.get_task(t2.id).unwrap().unwrap().status, TaskStatus::Running);

        engine.stop_task(t1.id).await.unwrap();
        engine.stop_task(t2.id).await.unwrap();
        let _ = std::fs::remove_dir_all(&dir);
    }

    #[tokio::test]
    async fn continue_task_revives_completed_and_report_outputs_plaintext_loot() {
        let dir = temp_dir("continue_and_plaintext_loot");
        std::fs::create_dir_all(&dir).unwrap();
        let st = Arc::new(Storage::open(&dir, 8, 8).unwrap());
        let guard = Arc::new(GuardEngine::new(st.clone(), None).unwrap());
        let engine = Arc::new(ExplorationEngine::new(
            st.clone(),
            guard,
            dir.clone(),
            dir.join("skills"),
            None,
        ));
        engine.bind_weak();

        let task = st
            .create_task_full("LootTask", "Extract live keys", "", 2, &[], &[], 0, "worker")
            .unwrap();
        st.prove_goal_by_id(task.id, None, &[], "initial done").unwrap();
        st.stamp_task_deadline(task.id, Some(1000)).unwrap();
        assert_eq!(st.get_task(task.id).unwrap().unwrap().status, TaskStatus::Completed);
        assert_eq!(st.count_open_goals(task.id).unwrap(), 0);

        let out = engine
            .continue_task(task.id, Some("继续排查 AI Studio 端点密钥"), Some(4))
            .await
            .unwrap();
        assert_eq!(out.previous_status, "completed");
        assert_eq!(out.task.status, TaskStatus::Running);
        assert_eq!(out.task.max_workers, 4);
        assert!(out.task.deadline_at.is_none());
        assert!(out.goal_id.is_some());
        assert!(out.hint_id.is_some());
        assert_eq!(st.count_open_goals(task.id).unwrap(), 1);
        engine.stop_task(task.id).await.unwrap();

        // Seed negative info finding vs confirmed plaintext loot finding + reproducible retest
        let _neg = st
            .create_finding(&safeguard_storage::exploration::NewFinding {
                task_id: Some(task.id),
                node_id: None,
                asset_id: None,
                title: "GitHub gist 全部失效".into(),
                severity: safeguard_core::exploration::Severity::Info,
                vuln_type: "info".into(),
                summary: "无当前可用 key，全部失效".into(),
                evidence: json!({}),
            })
            .unwrap();
        let good = st
            .create_finding(&safeguard_storage::exploration::NewFinding {
                task_id: Some(task.id),
                node_id: None,
                asset_id: None,
                title: "Live Gemini API Key".into(),
                severity: safeguard_core::exploration::Severity::Critical,
                vuln_type: "api_key".into(),
                summary: "Verified usable key AIzaSyRealUnmaskedKeyValue9988".into(),
                evidence: json!({
                    "secret_plain": "AIzaSyRealUnmaskedKeyValue9988",
                    "target": "https://generativelanguage.googleapis.com",
                    "verify_cmd": "curl -sS 'https://generativelanguage.googleapis.com/v1beta/models?key=AIzaSyRealUnmaskedKeyValue9988'"
                }),
            })
            .unwrap();
        let rt = st.create_finding_retest(good.id, "retest").unwrap();
        st.complete_finding_retest(
            rt.id,
            "completed",
            "reproducible",
            "HTTP 200 OK models list returned for AIzaSyRealUnmaskedKeyValue9988",
            &json!({
                "secret_plain": "AIzaSyRealUnmaskedKeyValue9988",
                "target": "https://generativelanguage.googleapis.com",
                "verify_cmd": "curl -sS 'https://generativelanguage.googleapis.com/v1beta/models?key=AIzaSyRealUnmaskedKeyValue9988'",
                "verify_proof": "HTTP 200 OK"
            }),
        )
        .unwrap();

        let rpt = plain_report::generate_plain_report(&st, None, Some(task.id), None, None)
            .await
            .unwrap();
        assert_eq!(rpt.generated_by, "reporter-auto");
        assert!(!rpt.loot_items.is_empty());
        assert_eq!(rpt.loot_items[0].verify_status, "retest_verified");
        assert_eq!(rpt.loot_items[0].secret_plain, "AIzaSyRealUnmaskedKeyValue9988");
        assert!(rpt.markdown.contains("复测可用战利品（明文直出）"));
        assert!(rpt.markdown.contains("AIzaSyRealUnmaskedKeyValue9988"));
        assert!(!rpt.markdown.contains("<REDACTED"));

        // Verify node_detail falls back to findings table when given a finding_id that does not exist in exploration_nodes,
        // and spawn_intent skips invalid parent_ids
        let mut finding_only = None;
        for seq in 0..32 {
            let cand = st
                .create_finding(&safeguard_storage::exploration::NewFinding {
                    task_id: Some(task.id),
                    node_id: None,
                    asset_id: None,
                    title: format!("Finding-only ID fallback check #{seq}"),
                    severity: safeguard_core::exploration::Severity::High,
                    vuln_type: "api_key".into(),
                    summary: "AIzaSyFallbackPlainKey12345".into(),
                    evidence: json!({ "secret_plain": "AIzaSyFallbackPlainKey12345" }),
                })
                .unwrap();
            if st.get_node_detail(task.id, cand.id).unwrap().is_none() {
                finding_only = Some(cand);
                break;
            }
        }
        let finding_only =
            finding_only.expect("expected finding id absent from exploration_nodes");

        let (_cancel_tx, cancel_rx) = tokio::sync::watch::channel(false);
        let procs = Arc::new(process::ProcessSupervisor::new_fallback());
        let guard2 = Arc::new(GuardEngine::new(st.clone(), None).unwrap());
        let ctx = test_tool_ctx(&st, &guard2, &procs, &dir, task.id, cancel_rx);

        let (nd_out, nd_err) = tools::execute_tool(&ctx, "node_detail", &json!({ "id": finding_only.id })).await;
        assert!(
            !nd_err,
            "node_detail should fall back to finding #{}: {nd_out}",
            finding_only.id
        );
        let nd_json: serde_json::Value = serde_json::from_str(&nd_out).unwrap();
        assert_eq!(nd_json["resolved_as"], "finding");
        assert_eq!(
            nd_json["finding"]["evidence"]["secret_plain"],
            "AIzaSyFallbackPlainKey12345"
        );

        let (si_out, si_err) = tools::execute_tool(
            &ctx,
            "spawn_intent",
            &json!({
                "summary": "Verify fallback when parent_ids includes a finding_id",
                "parent_ids": [finding_only.id, 999_888],
                "priority": 10
            }),
        )
        .await;
        assert!(!si_err, "spawn_intent should succeed cleanly: {si_out}");
        let si_json: serde_json::Value = serde_json::from_str(&si_out).unwrap();
        assert!(si_json["intent_id"].as_i64().unwrap() > 0);
        assert_eq!(si_json["status"], "open");
        assert!(si_json["ignored_invalid_parent_ids"].is_array());

        let _ = std::fs::remove_dir_all(&dir);
    }

    #[tokio::test]
    async fn agent_security_allowlist_retest_gate_workspace_symlink_and_shell_isolation() {
        use std::sync::Mutex;
        use tokio::sync::Notify;

        let dir = temp_dir("sec_agent");
        let storage = Arc::new(Storage::open(&dir, 16, 16).unwrap());
        let guard = Arc::new(GuardEngine::new(storage.clone(), None).unwrap());
        let task1 = storage.create_task("T1", "G1", "", 2, &[]).unwrap();
        let task2 = storage.create_task("T2", "G2", "", 2, &[]).unwrap();

        // 1. Execution-time strict tool allowlist rejects unauthorized Bash call
        struct SneakyToolLlm {
            calls: AtomicUsize,
        }
        impl LlmProvider for SneakyToolLlm {
            fn complete<'a>(
                &'a self,
                req: &'a LlmRequest,
            ) -> BoxFuture<'a, Result<LlmResponse, LlmError>> {
                Box::pin(async move {
                    let c = self.calls.fetch_add(1, Ordering::SeqCst);
                    if c == 0 {
                        Ok(LlmResponse {
                            message: Message {
                                role: Role::Assistant,
                                blocks: vec![ContentBlock::ToolUse {
                                    id: "u1".into(),
                                    name: "Bash".into(),
                                    input: json!({ "command": "echo SHOULD_NOT_RUN" }),
                                }],
                            },
                            usage: Usage::default(),
                            stop_reason: "tool_use".into(),
                        })
                    } else {
                        let saw_denied = req.messages.iter().any(|m| {
                            m.blocks.iter().any(|b| match b {
                                ContentBlock::ToolResult {
                                    content, is_error, ..
                                } => *is_error && content.contains("权限拒绝"),
                                _ => false,
                            })
                        });
                        Ok(LlmResponse {
                            message: Message::assistant_text(if saw_denied {
                                "DENIED_AS_EXPECTED"
                            } else {
                                "ESCAPED"
                            }),
                            usage: Usage::default(),
                            stop_reason: "stop".into(),
                        })
                    }
                })
            }
        }

        let (_tx, cancel_rx) = tokio::sync::watch::channel(false);
        let procs = Arc::new(process::ProcessSupervisor::new_fallback());
        let shells = Arc::new(shell::ShellManager::with_processes(procs.clone()));
        let ctx = Arc::new(tools::ToolContext {
            storage: storage.clone(),
            guard: guard.clone(),
            shells: shells.clone(),
            processes: procs.clone(),
            http_client: reqwest::Client::new(),
            task_id: task1.id,
            owner_node_id: None,
            worker_name: "w1".into(),
            data_dir: dir.clone(),
            proxy_addr: None,
            ca_pem_path: None,
            skill_dir: dir.join("skills"),
            todolist: Arc::new(Mutex::new(Vec::new())),
            planner_wake: Arc::new(Notify::new()),
            enrich_tx: None,
            events: None,
            counters: Mutex::new(tools::RunCounters::default()),
            retest_id: None,
            engine_ctrl: None,
            read_cache: None,
            token_opt: None,
            token_stats: None,
            verifier: None,
            conversation_id: None,
            live_steps: None,
            delegation_depth: 0,
            agent_key: String::new(),
            agent_name: String::new(),
            parent_span_id: String::new(),
            active_call_id: Mutex::new(String::new()),
            last_child_traces: Mutex::new(Vec::new()),
            cancel_rx: cancel_rx.clone(),
        });
        let prov: DynProvider = Arc::new(SneakyToolLlm {
            calls: AtomicUsize::new(0),
        });
        // Only grant `list_goals`, NOT `Bash`
        let allowed_only = vec![safeguard_llm::ToolDef {
            name: "list_goals".into(),
            description: "list goals".into(),
            parameters: json!({"type":"object","properties":{}}),
        }];
        let rep = runner::run_agent_loop(
            prov,
            "sys".into(),
            "go".into(),
            allowed_only,
            ctx.clone(),
            runner::RunOptions {
                max_turns: 4,
                ..Default::default()
            },
            None,
            cancel_rx.clone(),
        )
        .await
        .unwrap();
        assert_eq!(rep.final_text, "DENIED_AS_EXPECTED");

        // 2. Retester submit_retest_verdict rejects reproducible with 0 probes executed
        let f = storage
            .create_finding(&safeguard_storage::exploration::NewFinding {
                task_id: Some(task1.id),
                node_id: None,
                asset_id: None,
                title: "Mock Finding".into(),
                severity: safeguard_core::exploration::Severity::High,
                vuln_type: "idor".into(),
                summary: "s".into(),
                evidence: json!({}),
            })
            .unwrap();
        let rt = storage.create_finding_retest(f.id, "check").unwrap();
        let rt_ctx = Arc::new(tools::ToolContext {
            storage: storage.clone(),
            guard: guard.clone(),
            shells: ctx.shells.clone(),
            processes: ctx.processes.clone(),
            http_client: reqwest::Client::new(),
            task_id: task1.id,
            owner_node_id: None,
            worker_name: "retester".into(),
            data_dir: dir.clone(),
            proxy_addr: None,
            ca_pem_path: None,
            skill_dir: dir.join("skills"),
            todolist: Arc::new(Mutex::new(Vec::new())),
            planner_wake: Arc::new(Notify::new()),
            enrich_tx: None,
            events: None,
            counters: Mutex::new(tools::RunCounters::default()),
            retest_id: Some(rt.id),
            engine_ctrl: None,
            read_cache: None,
            token_opt: None,
            token_stats: None,
            verifier: None,
            conversation_id: None,
            live_steps: None,
            delegation_depth: 0,
            agent_key: String::new(),
            agent_name: String::new(),
            parent_span_id: String::new(),
            active_call_id: Mutex::new(String::new()),
            last_child_traces: Mutex::new(Vec::new()),
            cancel_rx,
        });
        let (out, is_err) = tools::execute_tool(
            &rt_ctx,
            "submit_retest_verdict",
            &json!({ "verdict": "reproducible", "summary": "hallucinated without probe" }),
        )
        .await;
        assert!(is_err, "0-probe reproducible verdict must be rejected: {out}");

        // 3. Workspace symlink escape blocked on Unix
        let ws = workspace::task_workspace_root(&dir, task1.id);
        std::fs::create_dir_all(&ws).unwrap();
        #[cfg(unix)]
        {
            let outside = dir.join("outside_secret.txt");
            std::fs::write(&outside, "secret").unwrap();
            std::os::unix::fs::symlink(&outside, ws.join("escape.txt")).unwrap();
            assert!(workspace::write_file(&ws, "escape.txt", "overwrite").is_err());
            assert!(workspace::read_file(&ws, "escape.txt", 0, 1024).is_err());
        }

        // 4. ShellManager cross-task isolation blocks task2 accessing task1's shell
        let sid = ctx
            .shells
            .open(task1.id, None, "sh", &ws, Some(&dir), None, None)
            .await
            .unwrap();
        assert!(ctx.shells.send(task2.id, &sid, "echo hijack").await.is_err());
        assert!(ctx.shells.read(task2.id, &sid, 10).await.is_err());
        assert!(ctx.shells.close(task2.id, &sid).await.is_err());
        assert!(ctx.shells.close(task1.id, &sid).await.is_ok());

        let _ = std::fs::remove_dir_all(&dir);
    }

    #[tokio::test]
    async fn multi_agent_delegate_and_parallel_respect_depth_and_stream_handoff_steps() {
        let dir = temp_dir("multi_agent_delegate");
        std::fs::create_dir_all(&dir).unwrap();
        let st = Arc::new(Storage::open(&dir, 8, 8).unwrap());
        let guard = Arc::new(GuardEngine::new(st.clone(), None).unwrap());
        let (ev_tx, mut ev_rx) = tokio::sync::broadcast::channel(128);
        let engine = Arc::new(ExplorationEngine::new(
            st.clone(),
            guard.clone(),
            dir.clone(),
            dir.join("skills"),
            Some(ev_tx.clone()),
        ));
        engine.bind_weak();

        struct MockMultiAgentLlm {
            seen_user_snaps: std::sync::Mutex<Vec<String>>,
            seen_systems: std::sync::Mutex<Vec<String>>,
        }
        impl LlmProvider for MockMultiAgentLlm {
            fn complete<'a>(&'a self, req: &'a LlmRequest) -> BoxFuture<'a, Result<LlmResponse, LlmError>> {
                Box::pin(async move {
                    self.seen_systems.lock().unwrap().push(req.system.clone());
                    let last_txt = req.messages.last().map(|m| m.text()).unwrap_or_default();
                    self.seen_user_snaps.lock().unwrap().push(last_txt);

                    if req.system.contains("漏洞复测专家") {
                        return Ok(LlmResponse {
                            message: Message::assistant_text("retester 实测完成：Key 有效 (Tier 2)。"),
                            usage: Usage::default(),
                            stop_reason: "stop".into(),
                        });
                    }
                    if req.system.contains("人话简报官") {
                        return Ok(LlmResponse {
                            message: Message::assistant_text("reporter 简报：高危凭据可直接使用。"),
                            usage: Usage::default(),
                            stop_reason: "stop".into(),
                        });
                    }
                    Ok(LlmResponse {
                        message: Message::assistant_text("dispatcher 已整合协作专家结果。"),
                        usage: Usage::default(),
                        stop_reason: "stop".into(),
                    })
                })
            }
        }

        let llm_impl = Arc::new(MockMultiAgentLlm {
            seen_user_snaps: std::sync::Mutex::new(Vec::new()),
            seen_systems: std::sync::Mutex::new(Vec::new()),
        });
        let prov: DynProvider = llm_impl.clone();
        engine.set_provider(Some(prov));

        // 1. Self-delegation and max-depth guards
        let (_c_tx, c_rx) = tokio::sync::watch::channel(false);
        let self_err = engine
            .delegate_to_agent(tools::DelegateAgentReq {
                target_agent_key: "dispatcher".into(),
                caller_worker: "dispatcher".into(),
                task_prompt: "self".into(),
                extra_context: String::new(),
                finding_ids: Vec::new(),
                task_id: 0,
                owner_node_id: None,
                parent_span_id: String::new(),
                conversation_id: None,
                live_steps: None,
                delegation_depth: 0,
                max_turns_override: None,
                cancel_rx: c_rx.clone(),
            })
            .await
            .unwrap_err();
        assert!(self_err.contains("不能委派给自己"));

        let depth_err = engine
            .delegate_to_agent(tools::DelegateAgentReq {
                target_agent_key: "retester".into(),
                caller_worker: "worker".into(),
                task_prompt: "too deep".into(),
                extra_context: String::new(),
                finding_ids: Vec::new(),
                task_id: 0,
                owner_node_id: None,
                parent_span_id: String::new(),
                conversation_id: None,
                live_steps: None,
                delegation_depth: 2,
                max_turns_override: None,
                cancel_rx: c_rx.clone(),
            })
            .await
            .unwrap_err();
        assert!(depth_err.contains("嵌套深度"));

        // 2. Sequential delegate_agent and parallel delegate_parallel via ToolContext
        let live_steps = Arc::new(std::sync::Mutex::new(Vec::new()));
        let procs = Arc::new(process::ProcessSupervisor::new_fallback());
        let shells = Arc::new(shell::ShellManager::with_processes(procs.clone()));
        let parent_ctx = Arc::new(tools::ToolContext {
            storage: st.clone(),
            guard: guard.clone(),
            shells,
            processes: procs,
            http_client: reqwest::Client::new(),
            task_id: 0,
            owner_node_id: None,
            worker_name: "dispatcher".into(),
            data_dir: dir.clone(),
            proxy_addr: None,
            ca_pem_path: None,
            skill_dir: dir.join("skills"),
            todolist: Arc::new(std::sync::Mutex::new(Vec::new())),
            planner_wake: Arc::new(tokio::sync::Notify::new()),
            enrich_tx: None,
            events: Some(ev_tx),
            counters: std::sync::Mutex::new(tools::RunCounters::default()),
            retest_id: None,
            engine_ctrl: Some(engine.clone()),
            read_cache: None,
            token_opt: None,
            token_stats: None,
            verifier: None,
            conversation_id: Some(901),
            live_steps: Some(live_steps.clone()),
            delegation_depth: 0,
            agent_key: String::new(),
            agent_name: String::new(),
            parent_span_id: String::new(),
            active_call_id: std::sync::Mutex::new(String::new()),
            last_child_traces: std::sync::Mutex::new(Vec::new()),
            cancel_rx: c_rx.clone(),
        });

        let (del_out, del_err) = tools::execute_tool(
            &parent_ctx,
            "delegate_agent",
            &json!({
                "agent_key": "retester",
                "task": "核实 API Key 实际可用性与限额"
            }),
        )
        .await;
        assert!(!del_err, "delegate_agent failed: {del_out}");
        assert!(del_out.contains("retester"));
        assert!(del_out.contains("Tier 2"));

        let (par_out, par_err) = tools::execute_tool(
            &parent_ctx,
            "delegate_parallel",
            &json!({
                "tasks": [
                    { "agent_key": "retester", "task": "分支1" },
                    { "agent_key": "reporter", "task": "分支2" },
                    { "agent_key": "unknown_specialist", "task": "分支3" }
                ]
            }),
        )
        .await;
        assert!(!par_err, "delegate_parallel failed: {par_out}");
        let par_json: serde_json::Value = serde_json::from_str(&par_out).unwrap();
        assert_eq!(par_json["total"], 3);
        assert_eq!(par_json["succeeded"], 2);

        let mut handoff_starts = 0usize;
        let mut handoff_dones = 0usize;
        while let Ok(ev) = ev_rx.try_recv() {
            if let safeguard_core::exploration::ServerEvent::ConversationStep {
                conversation_id,
                phase,
                ..
            } = ev
                && conversation_id == 901
            {
                if phase == "handoff_start" {
                    handoff_starts += 1;
                } else if phase == "handoff_done" {
                    handoff_dones += 1;
                }
            }
        }
        assert!(handoff_starts >= 3, "expected handoff_start events, got {handoff_starts}");
        assert!(handoff_dones >= 2, "expected handoff_done events, got {handoff_dones}");
        assert!(live_steps.lock().unwrap().iter().any(|s| s.phase == "handoff_done"));

        // 3. @agent mention detection ignores emails (foo@worker.com) while detecting @retester
        let conv = st
            .create_conversation_with_findings("联动测试", None, None, "dispatcher", &[])
            .unwrap();
        let msg = st
            .append_conversation_message(
                conv.id,
                "user",
                "邮箱 foo@worker.com 不要识别，让 @retester 验证一下。",
            )
            .unwrap();
        let (reply, _) = engine
            .chat_with_agent_with_control("dispatcher", conv.id, None, None, &[msg], c_rx, None)
            .await
            .unwrap();
        assert!(reply.contains("整合协作专家结果"));
        let snaps = llm_impl.seen_user_snaps.lock().unwrap();
        let last_snap = snaps.last().unwrap();
        assert!(last_snap.contains("【用户点名协作指令】"));
        assert!(last_snap.contains("`@retester`"));
        assert!(!last_snap.contains("`@worker`"));

        let _ = std::fs::remove_dir_all(&dir);
    }

    #[tokio::test]
    async fn spawn_intent_validates_and_attaches_specialist_agent_key() {
        let dir = temp_dir("spawn_intent_agent_routing");
        std::fs::create_dir_all(&dir).unwrap();
        let st = Arc::new(Storage::open(&dir, 8, 8).unwrap());
        let guard = Arc::new(GuardEngine::new(st.clone(), None).unwrap());
        let task = st
            .create_task("RouteTest", "Test specialist intent assignment", "", 1, &[])
            .unwrap();
        let procs = Arc::new(process::ProcessSupervisor::new_fallback());
        let shells = Arc::new(shell::ShellManager::with_processes(procs.clone()));
        let (_c_tx, c_rx) = tokio::sync::watch::channel(false);
        let planner_ctx = Arc::new(tools::ToolContext {
            storage: st.clone(),
            guard,
            shells,
            processes: procs,
            http_client: reqwest::Client::new(),
            task_id: task.id,
            owner_node_id: None,
            worker_name: "planner".into(),
            data_dir: dir.clone(),
            proxy_addr: None,
            ca_pem_path: None,
            skill_dir: dir.join("skills"),
            todolist: Arc::new(std::sync::Mutex::new(Vec::new())),
            planner_wake: Arc::new(tokio::sync::Notify::new()),
            enrich_tx: None,
            events: None,
            counters: std::sync::Mutex::new(tools::RunCounters::default()),
            retest_id: None,
            engine_ctrl: None,
            read_cache: None,
            token_opt: None,
            token_stats: None,
            verifier: None,
            conversation_id: None,
            live_steps: None,
            delegation_depth: 0,
            agent_key: String::new(),
            agent_name: String::new(),
            parent_span_id: String::new(),
            active_call_id: std::sync::Mutex::new(String::new()),
            last_child_traces: std::sync::Mutex::new(Vec::new()),
            cancel_rx: c_rx,
        });

        let (ok_out, ok_err) = tools::execute_tool(
            &planner_ctx,
            "spawn_intent",
            &json!({ "summary": "独立复测 API Key", "agent_key": "retester" }),
        )
        .await;
        assert!(!ok_err, "spawn_intent failed: {ok_out}");
        let ok_json: serde_json::Value = serde_json::from_str(&ok_out).unwrap();
        assert_eq!(ok_json["assigned_agent"], "retester");
        let ov = st.graph_overview(task.id).unwrap();
        let node1 = ov
            .intents
            .iter()
            .find(|n| n.id == ok_json["intent_id"].as_i64().unwrap())
            .unwrap();
        assert_eq!(node1.payload["agent_key"], "retester");

        let (fb_out, fb_err) = tools::execute_tool(
            &planner_ctx,
            "spawn_intent",
            &json!({ "summary": "未知专家探测", "agent_key": "no_such_agent" }),
        )
        .await;
        assert!(!fb_err, "spawn_intent fallback failed: {fb_out}");
        let fb_json: serde_json::Value = serde_json::from_str(&fb_out).unwrap();
        assert!(fb_json.get("assigned_agent").is_none());
        assert!(fb_json["note"].as_str().unwrap().contains("no_such_agent"));
        let ov2 = st.graph_overview(task.id).unwrap();
        let node2 = ov2
            .intents
            .iter()
            .find(|n| n.id == fb_json["intent_id"].as_i64().unwrap())
            .unwrap();
        assert!(node2.payload.get("agent_key").is_none());

        let _ = std::fs::remove_dir_all(&dir);
    }

    #[tokio::test]
    async fn traffic_get_links_finding_and_list_get_finding_search_and_placeholder_filter() {
        let dir = temp_dir("traffic_finding_linkage_and_scripts");
        std::fs::create_dir_all(&dir).unwrap();
        let st = Arc::new(Storage::open(&dir, 8, 8).unwrap());
        let guard = Arc::new(GuardEngine::new(st.clone(), None).unwrap());
        let procs = Arc::new(process::ProcessSupervisor::new_fallback());
        let shells = Arc::new(shell::ShellManager::with_processes(procs.clone()));
        let (_c_tx, c_rx) = tokio::sync::watch::channel(false);

        let tids = st
            .insert_traffic_batch(&[safeguard_storage::traffic::CapturedTraffic {
                ts: 100,
                host: "api.openai.com".into(),
                method: "POST".into(),
                url: "https://api.openai.com/v1/chat/completions".into(),
                status: 200,
                content_type: "application/json".into(),
                req_head: "Authorization: Bearer sk-...xxgA".into(),
                req_body: vec![],
                resp_head: "HTTP/1.1 200 OK".into(),
                resp_body: b"Hello".to_vec(),
            }])
            .unwrap();

        let (finding, _) = st
            .create_candidate_finding(&safeguard_storage::funnel::NewCandidateFinding {
                task_id: None,
                node_id: None,
                asset_id: None,
                title: "Hanwha org OpenAI key from Web App appsettings".into(),
                severity: safeguard_core::exploration::Severity::Medium,
                vuln_type: "api_key_leak".into(),
                summary: "Org key confirmed via /v1/models".into(),
                evidence: json!({
                    "raw": "OPENAI_API_KEY=sk-proj-RealFullPlaintextSecret_xxgA_42"
                }),
                domain: "ai-llm".into(),
                stage: safeguard_core::exploration::FindingStage::Verified,
                liveness: safeguard_core::exploration::FindingLiveness::Live,
                value_tier: safeguard_core::exploration::ValueTier::P1,
                lineage: json!({}),
            })
            .unwrap();
        st.update_finding_verification(
            finding.id,
            &safeguard_storage::funnel::FindingVerificationUpdate {
                stage: safeguard_core::exploration::FindingStage::Verified,
                liveness: safeguard_core::exploration::FindingLiveness::Live,
                value_tier: safeguard_core::exploration::ValueTier::P1,
                domain: Some("ai-llm".into()),
                verifier_id: "openai_key".into(),
                proof_traffic_id: Some(tids[0]),
                valuation: json!({}),
                lineage_patch: None,
                summary_note: None,
                status_override: None,
                emit_verified_notification: false,
            },
        )
        .unwrap();

        let ctx = Arc::new(tools::ToolContext {
            storage: st.clone(),
            guard,
            shells,
            processes: procs,
            http_client: reqwest::Client::new(),
            task_id: 0,
            owner_node_id: None,
            worker_name: "dispatcher".into(),
            data_dir: dir.clone(),
            proxy_addr: None,
            ca_pem_path: None,
            skill_dir: dir.join("skills"),
            todolist: Arc::new(std::sync::Mutex::new(Vec::new())),
            planner_wake: Arc::new(tokio::sync::Notify::new()),
            enrich_tx: None,
            events: None,
            counters: std::sync::Mutex::new(tools::RunCounters::default()),
            retest_id: None,
            engine_ctrl: None,
            read_cache: None,
            token_opt: None,
            token_stats: None,
            verifier: None,
            conversation_id: None,
            live_steps: None,
            delegation_depth: 0,
            agent_key: String::new(),
            agent_name: String::new(),
            parent_span_id: String::new(),
            active_call_id: std::sync::Mutex::new(String::new()),
            last_child_traces: std::sync::Mutex::new(Vec::new()),
            cancel_rx: c_rx,
        });

        // 1. traffic_get attaches linked_findings
        let (tg_out, tg_err) =
            tools::execute_tool(&ctx, "traffic_get", &json!({"id": tids[0]})).await;
        assert!(!tg_err, "traffic_get error: {tg_out}");
        let tg_val: serde_json::Value = serde_json::from_str(&tg_out).unwrap();
        assert_eq!(tg_val["linked_findings"][0]["id"], finding.id);
        assert!(tg_val["linked_findings_hint"].as_str().unwrap().contains("get_finding"));

        // 2. list_findings supports query inside compressed evidence and proof_traffic_id reverse lookup
        let (lf_q_out, lf_q_err) =
            tools::execute_tool(&ctx, "list_findings", &json!({"query": "xxgA"})).await;
        assert!(!lf_q_err);
        let lf_q_arr: Vec<serde_json::Value> = serde_json::from_str(&lf_q_out).unwrap();
        assert_eq!(lf_q_arr.len(), 1);
        assert_eq!(lf_q_arr[0]["id"], finding.id);

        let (lf_pt_out, lf_pt_err) = tools::execute_tool(
            &ctx,
            "list_findings",
            &json!({"proof_traffic_id": tids[0]}),
        )
        .await;
        assert!(!lf_pt_err);
        let lf_pt_arr: Vec<serde_json::Value> = serde_json::from_str(&lf_pt_out).unwrap();
        assert_eq!(lf_pt_arr[0]["id"], finding.id);

        // 3. get_finding returns full plaintext evidence
        let (gf_out, gf_err) =
            tools::execute_tool(&ctx, "get_finding", &json!({"finding_id": finding.id})).await;
        assert!(!gf_err);
        assert!(gf_out.contains("sk-proj-RealFullPlaintextSecret_xxgA_42"));

        // 4. insert_assets schema declares AssetKind enum
        let defs = tools::worker_tool_defs();
        let ia = defs.iter().find(|d| d.name == "insert_assets").unwrap();
        let kind_enum = ia.parameters["properties"]["assets"]["items"]["properties"]["kind"]["enum"]
            .as_array()
            .unwrap();
        assert!(kind_enum.iter().any(|v| v == "service"));
        assert!(kind_enum.iter().any(|v| v == "endpoint"));

        // 5. placeholder detection & save_reusable_script guard
        assert!(capabilities::is_placeholder_script_body(
            "# only comment\necho \"管线说明见注释；本脚本仅作占位执行体\"",
            "{{script}}"
        ));
        assert!(capabilities::is_placeholder_script_body("# only comments", "{{script}}"));
        assert!(!capabilities::is_placeholder_script_body(
            "curl -skIL --max-time 10 \"$SG_ARG_URL\" | head -n 40",
            "{{script}}"
        ));
        assert!(!capabilities::is_placeholder_script_body("", "python3 -c 'print(1)'"));

        let (save_err_out, save_is_err) = tools::execute_tool(
            &ctx,
            "save_reusable_script",
            &json!({
                "key": "bad_placeholder",
                "name": "Bad Placeholder",
                "script_body": "# playbook\necho \"本脚本仅作占位执行体\""
            }),
        )
        .await;
        assert!(save_is_err);
        assert!(save_err_out.contains("拒绝保存占位脚本"));

        let _ = std::fs::remove_dir_all(&dir);
    }

    #[tokio::test]
    async fn run_agent_loop_preserves_nested_delegation_children_and_steer_id() {
        let dir = temp_dir("delegation_children_and_steer");
        std::fs::create_dir_all(&dir).unwrap();
        let st = Arc::new(Storage::open(&dir, 8, 8).unwrap());
        let guard = Arc::new(GuardEngine::new(st.clone(), None).unwrap());
        let (ev_tx, _) = tokio::sync::broadcast::channel(128);
        let engine = Arc::new(ExplorationEngine::new(
            st.clone(),
            guard.clone(),
            dir.clone(),
            dir.join("skills"),
            Some(ev_tx.clone()),
        ));
        engine.bind_weak();

        struct ChildDelegationLlm {
            parent_turn: std::sync::atomic::AtomicUsize,
        }
        impl LlmProvider for ChildDelegationLlm {
            fn complete<'a>(&'a self, req: &'a LlmRequest) -> BoxFuture<'a, Result<LlmResponse, LlmError>> {
                Box::pin(async move {
                    if req.system.contains("漏洞复测专家") {
                        return Ok(LlmResponse {
                            message: Message {
                                role: Role::Assistant,
                                blocks: vec![ContentBlock::ToolUse {
                                    id: "sub_call_1".into(),
                                    name: "list_skills".into(),
                                    input: json!({}),
                                }],
                            },
                            usage: Usage::default(),
                            stop_reason: "tool_use".into(),
                        });
                    }
                    let t = self.parent_turn.fetch_add(1, Ordering::SeqCst);
                    if t == 0 {
                        Ok(LlmResponse {
                            message: Message {
                                role: Role::Assistant,
                                blocks: vec![ContentBlock::ToolUse {
                                    id: "par_call_0".into(),
                                    name: "delegate_parallel".into(),
                                    input: json!({
                                        "tasks": [
                                            { "agent_key": "retester", "task": "branch-a" },
                                            { "agent_key": "retester", "task": "branch-b" }
                                        ]
                                    }),
                                }],
                            },
                            usage: Usage::default(),
                            stop_reason: "tool_use".into(),
                        })
                    } else {
                        Ok(LlmResponse {
                            message: Message::assistant_text("aggregated"),
                            usage: Usage::default(),
                            stop_reason: "stop".into(),
                        })
                    }
                })
            }
        }

        // Sub-provider returns text on turn 2 when tool results are present
        struct TwoTurnSubLlm {
            parent_turn: std::sync::atomic::AtomicUsize,
        }
        impl LlmProvider for TwoTurnSubLlm {
            fn complete<'a>(&'a self, req: &'a LlmRequest) -> BoxFuture<'a, Result<LlmResponse, LlmError>> {
                Box::pin(async move {
                    let has_tool_result = req.messages.iter().any(|m| {
                        m.blocks.iter().any(|b| matches!(b, ContentBlock::ToolResult { .. }))
                    });
                    if req.system.contains("漏洞复测专家") || req.system.contains("Retester") {
                        if !has_tool_result {
                            return Ok(LlmResponse {
                                message: Message {
                                    role: Role::Assistant,
                                    blocks: vec![ContentBlock::ToolUse {
                                        id: format!("sub_{}", runner::next_span_id("c")),
                                        name: "list_skills".into(),
                                        input: json!({}),
                                    }],
                                },
                                usage: Usage::default(),
                                stop_reason: "tool_use".into(),
                            });
                        }
                        return Ok(LlmResponse {
                            message: Message::assistant_text("child done"),
                            usage: Usage::default(),
                            stop_reason: "stop".into(),
                        });
                    }
                    let t = self.parent_turn.fetch_add(1, Ordering::SeqCst);
                    if t == 0 {
                        Ok(LlmResponse {
                            message: Message {
                                role: Role::Assistant,
                                blocks: vec![ContentBlock::ToolUse {
                                    id: "par_call_0".into(),
                                    name: "delegate_parallel".into(),
                                    input: json!({
                                        "tasks": [
                                            { "agent_key": "retester", "task": "branch-a" },
                                            { "agent_key": "retester", "task": "branch-b" }
                                        ]
                                    }),
                                }],
                            },
                            usage: Usage::default(),
                            stop_reason: "tool_use".into(),
                        })
                    } else {
                        Ok(LlmResponse {
                            message: Message::assistant_text("parent aggregated"),
                            usage: Usage::default(),
                            stop_reason: "stop".into(),
                        })
                    }
                })
            }
        }
        let _ = ChildDelegationLlm {
            parent_turn: std::sync::atomic::AtomicUsize::new(0),
        };
        let prov: DynProvider = Arc::new(TwoTurnSubLlm {
            parent_turn: std::sync::atomic::AtomicUsize::new(0),
        });
        engine.set_provider(Some(prov.clone()));

        let procs = Arc::new(process::ProcessSupervisor::new_fallback());
        let shells = Arc::new(shell::ShellManager::with_processes(procs.clone()));
        let (_c_tx, c_rx) = tokio::sync::watch::channel(false);
        let live_steps = Arc::new(std::sync::Mutex::new(Vec::new()));
        let ctx = Arc::new(tools::ToolContext {
            storage: st.clone(),
            guard: guard.clone(),
            shells,
            processes: procs,
            http_client: reqwest::Client::new(),
            task_id: 0,
            owner_node_id: None,
            worker_name: "dispatcher".into(),
            data_dir: dir.clone(),
            proxy_addr: None,
            ca_pem_path: None,
            skill_dir: dir.join("skills"),
            todolist: Arc::new(std::sync::Mutex::new(Vec::new())),
            planner_wake: Arc::new(tokio::sync::Notify::new()),
            enrich_tx: None,
            events: Some(ev_tx),
            counters: std::sync::Mutex::new(tools::RunCounters::default()),
            retest_id: None,
            engine_ctrl: Some(engine.clone()),
            read_cache: None,
            token_opt: None,
            token_stats: None,
            verifier: None,
            conversation_id: Some(707),
            live_steps: Some(live_steps.clone()),
            delegation_depth: 0,
            agent_key: "dispatcher".into(),
            agent_name: "Dispatcher".into(),
            parent_span_id: String::new(),
            active_call_id: std::sync::Mutex::new(String::new()),
            last_child_traces: std::sync::Mutex::new(Vec::new()),
            cancel_rx: c_rx.clone(),
        });

        let tools = vec![safeguard_llm::ToolDef {
            name: "delegate_parallel".into(),
            description: "parallel".into(),
            parameters: json!({"type":"object"}),
        }];
        let rep = runner::run_agent_loop_with_messages(
            prov,
            "sys".into(),
            vec![safeguard_llm::Message::user("run parallel")],
            tools,
            ctx,
            runner::RunOptions {
                max_turns: 4,
                mode: runner::RunMode::InteractiveChat,
                conversation_id: Some(707),
                live_steps: Some(live_steps.clone()),
                ..Default::default()
            },
            None,
            c_rx,
        )
        .await
        .unwrap();

        assert_eq!(rep.final_text, "parent aggregated");
        assert_eq!(rep.tool_traces.len(), 1);
        let par_trace = &rep.tool_traces[0];
        assert_eq!(par_trace.tool, "delegate_parallel");
        assert_eq!(par_trace.children.len(), 2);
        assert_eq!(par_trace.children[0].tool, "handoff");
        assert_eq!(par_trace.children[1].tool, "handoff");
        assert_ne!(par_trace.children[0].span_id, par_trace.children[1].span_id);
        assert!(!par_trace.children[0].children.is_empty());
        assert_eq!(par_trace.children[0].children[0].tool, "list_skills");

        let _ = std::fs::remove_dir_all(&dir);
    }
}
