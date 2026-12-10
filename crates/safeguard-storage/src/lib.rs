pub mod archive;
pub mod assets;
pub mod blob;
pub mod db;
pub mod error;
pub mod exploration;
pub mod funnel;
pub mod guard;
pub mod llm;
pub mod mcp;
pub mod notify;
pub mod orchestration_ext;
pub mod platform_ext;
pub mod reports_evolution;
pub mod traffic;
pub mod workflow_ext;

pub use db::{Storage, StorageStats};
pub use error::{Result, StorageError};

#[cfg(test)]
mod tests {
    use super::*;
    use safeguard_core::asset::{AssetFilter, AssetInput, AssetKind, AssetProps, ScopeKind};
    use safeguard_core::exploration::{EdgeRel, NodeKind, Severity};
    use std::time::{SystemTime, UNIX_EPOCH};

    fn temp_dir(tag: &str) -> std::path::PathBuf {
        let nanos = SystemTime::now()
            .duration_since(UNIX_EPOCH)
            .unwrap()
            .as_nanos();
        let dir = std::env::temp_dir().join(format!("safeguard_test_{tag}_{nanos}"));
        let _ = std::fs::remove_dir_all(&dir);
        dir
    }

    #[test]
    fn bulk_asset_dedup_scope_and_compact_storage() {
        let dir = temp_dir("assets");
        let st = Storage::open(&dir, 32, 64).unwrap();

        let company = st.create_company("Acme Corp").unwrap();
        st.add_company_scope(company.id, ScopeKind::Domain, "acme.example")
            .unwrap();
        st.add_company_scope(company.id, ScopeKind::Cidr, "10.99.0.0/16")
            .unwrap();

        let mut inputs = Vec::with_capacity(5000);
        for i in 0..5000 {
            inputs.push(AssetInput {
                kind: AssetKind::Service,
                host: format!("svc-{}.acme.example", i % 2500),
                ip: format!("10.99.{}.{}", (i / 250) % 255, i % 250),
                port: 443,
                proto_or_method: "https".into(),
                path: "/".into(),
                status_code: 200,
                title: "Acme Portal".into(),
                company_id: None,
                props: AssetProps::default(),
                ..Default::default()
            });
        }

        let col = st.ensure_collection("fofa-acme", "fofa", "domain=acme.example").unwrap();
        let report = st
            .upsert_assets_batch(
                &inputs,
                &assets::BatchUpsertOptions {
                    collection_id: Some(col.id),
                    link_parents: true,
                    ..Default::default()
                },
            )
            .unwrap();

        assert_eq!(report.inserted, 2500);
        assert_eq!(report.updated, 2500);

        let counts = st.asset_counts(Some(company.id)).unwrap();
        assert_eq!(counts.service, 2500);
        assert_eq!(counts.root_domain, 1);

        let page = st
            .list_assets(&AssetFilter {
                collection_id: Some(col.id),
                limit: Some(10),
                ..Default::default()
            })
            .unwrap();
        assert_eq!(page.len(), 10);

        st.checkpoint_wal().unwrap();
        let stats = st.stats().unwrap();
        assert!(stats.db_bytes < 1_500_000, "unexpectedly large db: {}", stats.db_bytes);

        let _ = std::fs::remove_dir_all(&dir);
    }

    #[test]
    fn blob_dedup_fts5_search_and_quota_eviction() {
        let dir = temp_dir("traffic");
        let st = Storage::open(&dir, 16, 1).unwrap();
        assert!(st.fts_enabled(), "SQLite FTS5 should be enabled in bundled build");

        let large_body = vec![b'A'; 32 * 1024];
        let mut batch = Vec::new();
        for i in 0..8 {
            batch.push(traffic::CapturedTraffic {
                ts: 1_700_000_000 + i,
                host: "api.target.local".into(),
                method: "POST".into(),
                url: format!("http://api.target.local/v1/login/{i}"),
                status: 200,
                content_type: "application/json".into(),
                req_head: "Content-Type: application/json\r\n".into(),
                req_body: format!(r#"{{"token":"secret_marker_{i}"}}"#).into_bytes(),
                resp_head: "HTTP/1.1 200 OK\r\n".into(),
                resp_body: large_body.clone(),
            });
        }
        let ids = st.insert_traffic_batch(&batch).unwrap();
        assert_eq!(ids.len(), 8);

        // Identical large_body across 8 exchanges must deduplicate to 1 physical blob object!
        let stats = st.stats().unwrap();
        assert_eq!(stats.blob_objects, 1);

        let hits = st
            .list_traffic(&traffic::TrafficFilter {
                query: Some("secret_marker_5".into()),
                ..Default::default()
            })
            .unwrap();
        assert_eq!(hits.len(), 1);
        assert_eq!(hits[0].url, "http://api.target.local/v1/login/5");

        let detail = st.get_traffic_detail(hits[0].id).unwrap().unwrap();
        assert_eq!(detail.resp_body.len(), 32 * 1024);

        // Force eviction down to 0 byte cap (override 1 byte)
        let evicted = st.prune_traffic_to_quota(Some(1)).unwrap();
        assert_eq!(evicted, 8);
        assert_eq!(st.stats().unwrap().blob_objects, 0);

        let _ = std::fs::remove_dir_all(&dir);
    }

    #[test]
    fn dual_graph_atomic_claim_and_activity_blob_spill() {
        let dir = temp_dir("graph");
        let st = Storage::open(&dir, 16, 16).unwrap();

        let task = st.create_task("Test", "Find SQLi", "Target scope", 2, &[]).unwrap();
        let begin_id = st.begin_node_id(task.id).unwrap().unwrap();

        let a_rep = st
            .upsert_assets_batch(
                &[AssetInput {
                    kind: AssetKind::Service,
                    host: "app.test.local".into(),
                    ip: String::new(),
                    port: 8080,
                    proto_or_method: "http".into(),
                    path: "/".into(),
                    status_code: 200,
                    title: "App".into(),
                    company_id: None,
                    props: AssetProps::default(),
                    ..Default::default()
                }],
                &assets::BatchUpsertOptions {
                    task_id: Some(task.id),
                    ..Default::default()
                },
            )
            .unwrap();

        let intent = st
            .add_exploration_node(
                task.id,
                NodeKind::Intent,
                "open",
                50,
                "Test login endpoint",
                &serde_json::json!({"summary":"Test login endpoint"}),
                "planner",
                &[begin_id],
                EdgeRel::Spawns,
                &a_rep.asset_ids,
            )
            .unwrap();

        let claimed = st.claim_next_intent(task.id, "worker-1").unwrap().unwrap();
        assert_eq!(claimed.id, intent.id);
        assert!(st.claim_next_intent(task.id, "worker-2").unwrap().is_none());

        // Coverage should reflect the anchored asset
        let cov = st.task_coverage(task.id).unwrap();
        assert_eq!(cov.scoped_total, 1);
        assert_eq!(cov.tested_total, 1);

        // Activity larger than 2 KiB spills automatically into BlobStore
        let big_detail = "X".repeat(8192);
        let ev = st
            .record_activity(&exploration::NewActivity {
                task_id: task.id,
                node_id: Some(intent.id),
                worker: "worker-1".into(),
                kind: "tool_result".into(),
                tool: "Bash".into(),
                is_error: false,
                summary: "Ran sqlmap".into(),
                detail: big_detail.clone(),
                input_tokens: 100,
                output_tokens: 50,
                cache_read_tokens: 20,
                ..Default::default()
            })
            .unwrap();
        assert_eq!(ev.detail, big_detail);

        let traces = st
            .search_worker_traces(task.id, None, "sqlmap", 10)
            .unwrap();
        assert_eq!(traces.len(), 1);
        assert_eq!(traces[0].detail.len(), 8192);

        let f = st
            .create_finding(&exploration::NewFinding {
                task_id: Some(task.id),
                node_id: Some(intent.id),
                asset_id: Some(a_rep.asset_ids[0]),
                title: "SQL Injection in /login".into(),
                severity: Severity::Critical,
                vuln_type: "sqli".into(),
                summary: "Boolean blind SQLi".into(),
                evidence: serde_json::json!({"param":"user"}),
            })
            .unwrap();
        assert_eq!(f.severity, Severity::Critical);

        let _ = std::fs::remove_dir_all(&dir);
    }

    #[test]
    fn pinned_traffic_immune_lineage_retest_cold_digest_and_archive() {
        let dir = temp_dir("phase2");
        let st = Storage::open(&dir, 16, 1).unwrap();

        let task = st
            .create_task("Phase2", "Audit Auth", "Desc", 2, &[])
            .unwrap();
        let begin_id = st.begin_node_id(task.id).unwrap().unwrap();
        let intent = st
            .add_exploration_node(
                task.id,
                NodeKind::Intent,
                "open",
                50,
                "Check auth",
                &serde_json::json!({}),
                "planner",
                &[begin_id],
                EdgeRel::Spawns,
                &[],
            )
            .unwrap();

        // Create 6 completed fact/intent nodes to exercise cold compaction
        for i in 0..6 {
            let n = st
                .add_exploration_node(
                    task.id,
                    NodeKind::Fact,
                    "confirmed",
                    0,
                    &format!("Observed header #{i}"),
                    &serde_json::json!({"i": i}),
                    "worker-1",
                    &[intent.id],
                    EdgeRel::Yields,
                    &[],
                )
                .unwrap();
            let _ = n;
        }
        // Round 1 marks nodes with cold_since_round = 1 (stale_rounds=0 -> cutoff 1 so none compacted yet)
        assert_eq!(st.compact_cold_nodes(task.id, 1, 3).unwrap(), 0);
        // Round 4 is >= 1 + 3 (cutoff = 4 - 3 = 1 >= cold_since_round 1), so all 6 compact
        assert_eq!(st.compact_cold_nodes(task.id, 4, 3).unwrap(), 6);
        let ov = st.graph_overview(task.id).unwrap();
        assert_eq!(ov.digests.len(), 1);

        // Digest expansion
        assert_eq!(st.expand_digest(task.id, ov.digests[0].id).unwrap().len(), 6);

        // Large traffic (32 KiB each): exchange 1 is pinned to finding, exchange 2 is unpinned
        let big = vec![b'P'; 32 * 1024];
        let mut t2 = big.clone();
        t2[0] = b'Q';
        let tids = st
            .insert_traffic_batch(&[
                traffic::CapturedTraffic {
                    ts: 100,
                    host: "h1".into(),
                    method: "GET".into(),
                    url: "http://h1/1".into(),
                    status: 200,
                    content_type: "text/plain".into(),
                    req_head: String::new(),
                    req_body: vec![],
                    resp_head: String::new(),
                    resp_body: big,
                },
                traffic::CapturedTraffic {
                    ts: 101,
                    host: "h1".into(),
                    method: "GET".into(),
                    url: "http://h1/2".into(),
                    status: 200,
                    content_type: "text/plain".into(),
                    req_head: String::new(),
                    req_body: vec![],
                    resp_head: String::new(),
                    resp_body: t2,
                },
            ])
            .unwrap();

        let td = st.get_traffic_detail(tids[0]).unwrap().unwrap();
        let hex = td.resp_blob_hex.unwrap();
        let (chunk1, total, has_more) = st.read_traffic_blob_slice(&hex, 0, 8192).unwrap();
        assert_eq!(total, 32 * 1024);
        assert_eq!(chunk1.len(), 8192);
        assert!(has_more);

        let f = st
            .create_finding(&exploration::NewFinding {
                task_id: Some(task.id),
                node_id: Some(intent.id),
                asset_id: None,
                title: "Auth Bypass".into(),
                severity: Severity::High,
                vuln_type: "auth".into(),
                summary: "Admin accessible".into(),
                evidence: serde_json::json!({"proof": true}),
            })
            .unwrap();
        // Duplicate finding creation merges instead of duplicating rows
        let f_dup = st
            .create_finding(&exploration::NewFinding {
                task_id: Some(task.id),
                node_id: Some(intent.id),
                asset_id: None,
                title: "Auth Bypass".into(),
                severity: Severity::High,
                vuln_type: "auth".into(),
                summary: "Admin accessible with extra details".into(),
                evidence: serde_json::json!({"proof": true}),
            })
            .unwrap();
        assert_eq!(f.id, f_dup.id);
        assert_eq!(st.list_findings(Some(task.id), 10).unwrap().len(), 1);
        st.pin_finding_traffic(f.id, tids[0]).unwrap();

        // Force quota pruning: unpinned tids[1] evicted, pinned tids[0] preserved!
        let evicted = st.prune_traffic_to_quota(Some(1)).unwrap();
        assert_eq!(evicted, 1);
        let lineage = st.finding_lineage(f.id).unwrap().unwrap();
        assert_eq!(lineage.pinned_traffic.len(), 1);
        assert_eq!(lineage.pinned_traffic[0].id, tids[0]);
        assert!(lineage.nodes.len() >= 2);

        // Retest -> verdict 'fixed' transitions finding status automatically
        let rt = st.create_finding_retest(f.id, "Applied patch").unwrap();
        let done = st
            .complete_finding_retest(
                rt.id,
                "completed",
                "fixed",
                "Verified 403",
                &serde_json::json!({"status": 403}),
            )
            .unwrap()
            .unwrap();
        assert_eq!(done.verdict, "fixed");
        assert_eq!(st.get_finding(f.id).unwrap().unwrap().status, "fixed");

        // Multi-goal proof & revival
        let g2 = st.add_task_goal(task.id, "Check SSRF", "ssrf", true).unwrap();
        let goals = st.list_goals(task.id).unwrap();
        assert_eq!(goals.len(), 2);
        assert!(!st.prove_goal_by_id(task.id, Some(goals[0].id), &[intent.id], "First done").unwrap());
        assert!(st.prove_goal_by_id(task.id, Some(g2.id), &[intent.id], "All done").unwrap());
        assert_eq!(st.get_task(task.id).unwrap().unwrap().status, safeguard_core::exploration::TaskStatus::Completed);
        // Adding a goal to completed task revives it to running
        st.add_task_goal(task.id, "Post-exploit check", "rce", true).unwrap();
        assert_eq!(st.get_task(task.id).unwrap().unwrap().status, safeguard_core::exploration::TaskStatus::Running);

        // Blocked intent rerun
        st.update_node_state(intent.id, "blocked").unwrap();
        assert_eq!(st.rerun_blocked_intents(task.id).unwrap(), 1);

        // Zstd archive export & restore round-trip
        let bundle = st.export_task_archive_zst(task.id).unwrap();
        let restored = st.restore_task_archive_zst(&bundle).unwrap();
        assert_ne!(restored.id, task.id);
        assert_eq!(st.list_findings(Some(restored.id), 10).unwrap().len(), 1);

        let _ = std::fs::remove_dir_all(&dir);
    }

    #[test]
    fn phase4_blacklist_drift_records_workflows_conversations_and_orchestration() {
        let dir = temp_dir("phase4");
        let st = Storage::open(&dir, 8, 8).unwrap();

        // 1. Asset Blacklist CRUD + ArcSwap index refresh
        let rule = st
            .create_asset_block_rule(&platform_ext::SaveAssetBlockRule {
                name: "prod-cidr".into(),
                enabled: true,
                kind: "cidr".into(),
                pattern: "172.16.0.0/16".into(),
                reason: "production".into(),
            })
            .unwrap();
        assert!(st.blacklist_index().check_target("172.16.1.10", None).is_some());
        assert!(st.toggle_asset_block_rule(rule.id, false).unwrap());
        assert!(st.blacklist_index().check_target("172.16.1.10", None).is_none());

        // 2. Asset Drift SQL trigger fires when status/title changes cleanly
        st.upsert_assets_batch(
            &[AssetInput {
                kind: AssetKind::Service,
                host: "drift.example.com".into(),
                ip: String::new(),
                port: 443,
                proto_or_method: "https".into(),
                path: "/".into(),
                status_code: 200,
                title: "Old Title".into(),
                company_id: None,
                props: AssetProps::default(),
                ..Default::default()
            }],
            &crate::assets::BatchUpsertOptions::default(),
        )
        .unwrap();
        st.upsert_assets_batch(
            &[AssetInput {
                kind: AssetKind::Service,
                host: "drift.example.com".into(),
                ip: String::new(),
                port: 443,
                proto_or_method: "https".into(),
                path: "/".into(),
                status_code: 403,
                title: "Blocked WAF".into(),
                company_id: None,
                props: AssetProps::default(),
                ..Default::default()
            }],
            &crate::assets::BatchUpsertOptions::default(),
        )
        .unwrap();
        let drifts = st.list_asset_drifts(10).unwrap();
        assert_eq!(drifts.len(), 2);

        // 3. Categories, Templates, Task Update, Managed Archives, Scheduled Jobs + Finding Diff
        let cat = st.create_task_category("Production").unwrap();
        let tpl = st
            .create_task_template(&workflow_ext::SaveTaskTemplate {
                name: "QuickAuth".into(),
                title: "Auth Check".into(),
                goal: "Check auth bypass".into(),
                description: String::new(),
                max_workers: 2,
                timeout_seconds: 120,
                token_budget: 50_000,
            })
            .unwrap();
        assert_eq!(tpl.token_budget, 50_000);

        let t1 = st.create_task("PrevScan", "Audit", "", 1, &[]).unwrap();
        let t2 = st.create_task("CurScan", "Audit", "", 1, &[]).unwrap();
        assert_eq!(st.set_tasks_category_batch(&[t1.id, t2.id], Some(cat.id)).unwrap(), 2);
        assert!(st.update_task_metadata(t2.id, None, None, None, None, Some(300), Some(99_000), None).unwrap());
        assert_eq!(st.get_task(t2.id).unwrap().unwrap().token_budget, 99_000);

        st.create_finding(&exploration::NewFinding {
            task_id: Some(t1.id),
            node_id: None,
            asset_id: None,
            title: "Known Bug".into(),
            severity: Severity::Low,
            vuln_type: "info".into(),
            summary: "Known".into(),
            evidence: serde_json::json!({}),
        })
        .unwrap();
        st.create_finding(&exploration::NewFinding {
            task_id: Some(t2.id),
            node_id: None,
            asset_id: None,
            title: "Known Bug".into(),
            severity: Severity::Low,
            vuln_type: "info".into(),
            summary: "Known".into(),
            evidence: serde_json::json!({}),
        })
        .unwrap();
        st.create_finding(&exploration::NewFinding {
            task_id: Some(t2.id),
            node_id: None,
            asset_id: None,
            title: "Brand New RCE".into(),
            severity: Severity::Critical,
            vuln_type: "rce".into(),
            summary: "New".into(),
            evidence: serde_json::json!({}),
        })
        .unwrap();

        let diff = st.compute_finding_diff(t2.id, Some(t1.id)).unwrap();
        assert_eq!(diff.new_findings_count, 1);
        assert!(diff.new_titles[0].contains("Brand New RCE"));

        let groups = st.list_finding_groups(Some(t2.id)).unwrap();
        assert_eq!(groups.len(), 2);

        let arch = st.save_managed_archive(t2.id).unwrap();
        let restored = st.restore_managed_archive(arch.id).unwrap();
        assert_ne!(restored.id, t2.id);

        // 4. LLM Call Records & Token Analytics
        let rec_id = st
            .insert_llm_call_record(&platform_ext::NewLlmCallRecord {
                task_id: Some(t2.id),
                session_id: "sess-1".into(),
                profile_id: None,
                profile_name: "default".into(),
                model: "gpt-4o".into(),
                input_tokens: 1200,
                output_tokens: 300,
                cache_read_tokens: 0,
                latency_ms: 420,
                status: "ok".into(),
                error: String::new(),
                req_json: r#"{"model":"gpt-4o"}"#.into(),
                resp_json: r#"{"ok":true}"#.into(),
            })
            .unwrap();
        assert_eq!(st.list_llm_call_records(Some(t2.id), 10).unwrap().len(), 1);
        assert!(st.get_llm_call_record(rec_id).unwrap().unwrap().req_json.contains("gpt-4o"));
        assert!(!st.token_stats_by_model(Some(t2.id)).unwrap().is_empty());
        assert!(!st.daily_token_stats(7).unwrap().is_empty());

        // Backdate an old LLM call record and verify payload stripping keeps token aggregates intact
        let old_ts = Storage::now_ts() - 5 * 86400;
        st.with_writer(|conn| {
            conn.execute(
                "UPDATE llm_call_records SET created_at = ?1 WHERE id = ?2",
                rusqlite::params![old_ts, rec_id],
            )?;
            Ok(())
        })
        .unwrap();
        let (stripped, deleted) = st
            .prune_llm_call_records_retention(3 * 86400, 30 * 86400, 100)
            .unwrap();
        assert_eq!(stripped, 1);
        assert_eq!(deleted, 0);
        let stripped_rec = st.get_llm_call_record(rec_id).unwrap().unwrap();
        assert_eq!(stripped_rec.req_json, "");
        assert_eq!(stripped_rec.resp_json, "");
        assert_eq!(st.task_total_tokens(t2.id).unwrap(), 1500);

        // 5. Conversations, Prompts, Custom Tools, Missing Skills
        let conv = st.create_conversation("Sec Review", None, Some(t2.id)).unwrap();
        st.append_conversation_message(conv.id, "user", "Check RCE").unwrap();
        assert_eq!(st.list_conversation_messages(conv.id).unwrap().len(), 1);

        st.save_agent_prompt("worker", "Custom worker prompt", "", "v1").unwrap();
        assert_eq!(st.list_prompt_versions("worker", 10).unwrap().len(), 1);

        st.save_custom_tool(&orchestration_ext::SaveCustomTool {
            key: "echo_probe".into(),
            name: "Echo Probe".into(),
            description: "Echo target".into(),
            command_template: "echo {{host}}".into(),
            params_schema_json: r#"{"type":"object","properties":{"host":{"type":"string"}}}"#.into(),
            enabled: true,
            timeout_seconds: 10,
            ..Default::default()
        })
        .unwrap();
        assert_eq!(st.list_custom_tools().unwrap().len(), 5);

        st.record_missing_skill("nonexistent-skill").unwrap();
        assert_eq!(st.list_missing_skills().unwrap()[0].hit_count, 1);

        let _ = std::fs::remove_dir_all(&dir);
    }

    #[test]
    fn overhaul_agents_taxonomy_reports_and_evolution() {
        let dir = temp_dir("overhaul_storage");
        let st = Storage::open(&dir, 8, 8).unwrap();

        // 1. 5 builtin agents seeded without spurious prompt versions
        let agents = st.list_agents().unwrap();
        assert_eq!(agents.len(), 5);
        assert!(agents.iter().any(|a| a.key == "dispatcher" && a.is_builtin));
        assert!(st.list_prompt_versions("worker", 10).unwrap().is_empty());
        assert!(st.delete_agent("worker").is_err());

        let custom = st
            .save_agent(&orchestration_ext::SaveAgentInput {
                key: "api_hunter".into(),
                name: "API 专项猎手".into(),
                role: "specialist".into(),
                description: "专注 Swagger/GraphQL/API 越权排查".into(),
                tool_groups: vec!["web".into(), "scripts".into()],
                scripts: vec!["api_spec_probe".into()],
                skills: vec!["api-recon".into()],
                note: "init".into(),
                ..Default::default()
            })
            .unwrap();
        assert_eq!(custom.key, "api_hunter");
        assert!(!custom.is_builtin);
        assert!(st.delete_agent("api_hunter").unwrap());

        // 2. 8-category asset classification, triage & locked reclassification
        let rep = st
            .upsert_assets_batch(
                &[
                    AssetInput {
                        kind: AssetKind::Service,
                        host: "portal.corp.example".into(),
                        port: 443,
                        proto_or_method: "https".into(),
                        title: "Portal".into(),
                        ..Default::default()
                    },
                    AssetInput {
                        kind: AssetKind::Service,
                        host: "10.0.0.10".into(),
                        port: 6379,
                        proto_or_method: "redis".into(),
                        ..Default::default()
                    },
                ],
                &assets::BatchUpsertOptions::default(),
            )
            .unwrap();
        assert_eq!(rep.asset_ids.len(), 2);
        let summary = st.asset_taxonomy_summary(None).unwrap();
        assert_eq!(summary.len(), 8);
        assert_eq!(
            summary
                .iter()
                .find(|s| s.category == "database_cache")
                .unwrap()
                .total,
            1
        );

        let updated = st
            .batch_update_assets_triage(
                &[rep.asset_ids[0]],
                Some(safeguard_core::asset::AssetCategory::ApiService),
                Some("done"),
                Some(&["vip".into()]),
            )
            .unwrap();
        assert_eq!(updated, 1);
        let a0 = st.get_asset(rep.asset_ids[0]).unwrap().unwrap();
        assert_eq!(a0.category, safeguard_core::asset::AssetCategory::ApiService);
        assert!(a0.category_locked);
        assert_eq!(a0.triage_status, "done");
        assert_eq!(a0.tags, vec!["vip"]);

        let _ = st.reclassify_unlocked_assets().unwrap();
        assert_eq!(
            st.get_asset(rep.asset_ids[0]).unwrap().unwrap().category,
            safeguard_core::asset::AssetCategory::ApiService
        );

        // 3. Action reports & evolution proposals
        let rpt = st
            .create_action_report(&reports_evolution::NewActionReport {
                task_id: None,
                title: "Redis 未授权暴露简报".into(),
                risk_level: "high".into(),
                asset_count: 1,
                finding_count: 1,
                asset_ids: vec![rep.asset_ids[1]],
                loot_items: vec![],
                what_is_it: "10.0.0.10 的 6379 端口直接裸露 Redis，没有密码。".into(),
                what_can_it_do: "可直接连上去读写缓存数据甚至写 SSH 公钥。".into(),
                how_to_use: "redis-cli -h 10.0.0.10 -p 6379 INFO".into(),
                next_steps: "绑定内网网卡并配置密码。".into(),
                markdown: "# Redis 未授权".into(),
                generated_by: "reporter".into(),
            })
            .unwrap();
        assert_eq!(rpt.status, "unread");
        assert_eq!(st.action_report_counts().unwrap().unread, 1);
        st.update_action_report_status(rpt.id, "read").unwrap();
        assert_eq!(st.action_report_counts().unwrap().read, 1);

        let prop = st
            .create_evolution_proposal(&reports_evolution::NewEvolutionProposal {
                kind: "script_create".into(),
                target_key: "redis_check".into(),
                title: "沉淀 Redis 未授权检测脚本".into(),
                rationale: "多次手动运行 redis-cli".into(),
                evidence: serde_json::json!({"hits": 3}),
                before_text: String::new(),
                after_text: "redis-cli -h $SG_ARG_HOST ping".into(),
                payload: serde_json::json!({"key": "redis_check"}),
                source_task_id: None,
            })
            .unwrap();
        assert_eq!(prop.status, "pending");
        st.mark_evolution_proposal_status(prop.id, "applied").unwrap();
        assert_eq!(st.list_evolution_proposals(Some("applied"), 10).unwrap().len(), 1);

        st.record_script_run("http_fingerprint", true, 120).unwrap();
        let sc = st.get_custom_tool("http_fingerprint").unwrap().unwrap();
        assert_eq!(sc.use_count, 1);
        assert_eq!(sc.success_count, 1);

        let _ = std::fs::remove_dir_all(&dir);
    }

    #[test]
    fn migrates_legacy_pre_overhaul_database_and_backfills_categories() {
        let dir = temp_dir("legacy_mig");
        std::fs::create_dir_all(&dir).unwrap();
        {
            let db_path = dir.join("safeguard.db");
            let raw = rusqlite::Connection::open(&db_path).unwrap();
            raw.execute_batch(
                "CREATE TABLE assets (
                    id INTEGER PRIMARY KEY,
                    kind INTEGER NOT NULL,
                    dedup_hash BLOB NOT NULL,
                    company_id INTEGER,
                    company_src INTEGER NOT NULL DEFAULT 0,
                    parent_id INTEGER,
                    host TEXT NOT NULL DEFAULT '',
                    ip_bytes BLOB,
                    port INTEGER NOT NULL DEFAULT 0,
                    proto_or_method TEXT NOT NULL DEFAULT '',
                    path TEXT NOT NULL DEFAULT '',
                    status_code INTEGER NOT NULL DEFAULT 0,
                    title TEXT NOT NULL DEFAULT '',
                    props_zstd BLOB,
                    first_seen INTEGER NOT NULL,
                    last_seen INTEGER NOT NULL
                );
                INSERT INTO assets(kind, dedup_hash, host, port, proto_or_method, path, status_code, title, first_seen, last_seen)
                VALUES (4, X'0102030405060708090a0b0c0d0e0f10', 'api.legacy.example', 443, 'https', '/api/v1/info', 200, 'Swagger UI', 1700000000, 1700000000);
                CREATE TABLE tasks (
                    id INTEGER PRIMARY KEY,
                    title TEXT NOT NULL,
                    goal TEXT NOT NULL,
                    description TEXT NOT NULL DEFAULT '',
                    status TEXT NOT NULL DEFAULT 'paused',
                    round_no INTEGER NOT NULL DEFAULT 1,
                    max_workers INTEGER NOT NULL DEFAULT 3,
                    timeout_seconds INTEGER NOT NULL DEFAULT 0,
                    deadline_at INTEGER,
                    category_id INTEGER,
                    llm_profile_id INTEGER,
                    token_budget INTEGER NOT NULL DEFAULT 0,
                    agent_key TEXT NOT NULL DEFAULT 'worker',
                    created_at INTEGER NOT NULL,
                    updated_at INTEGER NOT NULL
                );
                INSERT INTO tasks(id, title, goal, status, created_at, updated_at)
                VALUES (42, 'legacy-task', 'legacy goal', 'paused', 1700000000, 1700000000);
                CREATE TABLE activity (
                    id INTEGER PRIMARY KEY,
                    task_id INTEGER NOT NULL,
                    node_id INTEGER,
                    worker TEXT NOT NULL DEFAULT '',
                    kind TEXT NOT NULL,
                    tool TEXT NOT NULL DEFAULT '',
                    is_error INTEGER NOT NULL DEFAULT 0,
                    summary TEXT NOT NULL DEFAULT '',
                    detail_inline TEXT,
                    detail_blob BLOB,
                    input_tokens INTEGER NOT NULL DEFAULT 0,
                    output_tokens INTEGER NOT NULL DEFAULT 0,
                    cache_read_tokens INTEGER NOT NULL DEFAULT 0,
                    created_at INTEGER NOT NULL
                );
                INSERT INTO activity(task_id, worker, kind, summary, created_at)
                VALUES (42, 'worker-1', 'tool_use', 'legacy act', 1700000500);
                CREATE TABLE conversations (
                    id INTEGER PRIMARY KEY,
                    title TEXT NOT NULL DEFAULT '新对话',
                    profile_id INTEGER,
                    task_id INTEGER,
                    agent_key TEXT NOT NULL DEFAULT 'dispatcher',
                    created_at INTEGER NOT NULL,
                    updated_at INTEGER NOT NULL
                );
                INSERT INTO conversations(id, title, task_id, agent_key, created_at, updated_at)
                VALUES (7, 'legacy-conv', NULL, 'dispatcher', 1700000100, 1700000200);",
            )
            .unwrap();
        }
        let st = Storage::open(&dir, 8, 8).unwrap();
        let all = st.list_assets(&AssetFilter::default()).unwrap();
        assert_eq!(all.len(), 1);
        assert_eq!(all[0].category, safeguard_core::asset::AssetCategory::ApiService);
        assert_eq!(all[0].triage_status, "unprocessed");

        let legacy_tasks = st.list_tasks().unwrap();
        assert_eq!(legacy_tasks.len(), 1);
        assert_eq!(legacy_tasks[0].id, 42);
        assert!(!legacy_tasks[0].archived);
        assert_eq!(legacy_tasks[0].last_active_at, 1700000500);

        let legacy_convs = st.list_conversations_scoped(None, None, true).unwrap();
        assert_eq!(legacy_convs.len(), 1);
        assert_eq!(legacy_convs[0].id, 7);
        assert!(!legacy_convs[0].archived);

        // Also test compact_graph_digest, planner_state_snapshot, findings_open_count & legacy cleanups
        st.with_writer(|conn| {
            conn.execute(
                "UPDATE agents SET system_prompt = '旧提示 {{.Goal}} add_intent' WHERE key = 'dispatcher'",
                [],
            )?;
            conn.execute("DELETE FROM settings WHERE key = 'dispatcher_prompt_clean_v1'", [])?;
            conn.execute("DELETE FROM settings WHERE key = 'backfill_completed_task_assets_v1'", [])?;
            Ok(())
        })
        .unwrap();
        let t_done = st
            .create_task_full("done-t", "g", "", 3, &[], &[all[0].id], 0, "worker")
            .unwrap();
        st.update_task_status(t_done.id, safeguard_core::exploration::TaskStatus::Completed)
            .unwrap();
        let st2 = Storage::open(&dir, 8, 8).unwrap();
        assert_eq!(
            st2.get_agent("dispatcher").unwrap().unwrap().system_prompt,
            ""
        );
        assert_eq!(st2.get_asset(all[0].id).unwrap().unwrap().triage_status, "done");

        let snap1 = st2.planner_state_snapshot(t_done.id).unwrap();
        let digest = st2.compact_graph_digest(t_done.id).unwrap();
        assert_eq!(digest["task_id"], t_done.id);
        assert_eq!(st2.findings_open_count(None).unwrap(), 0);
        let _ = st2
            .create_finding(&exploration::NewFinding {
                task_id: Some(t_done.id),
                node_id: None,
                asset_id: Some(all[0].id),
                title: "Open issue".into(),
                severity: safeguard_core::exploration::Severity::High,
                vuln_type: "idor".into(),
                summary: "sum".into(),
                evidence: serde_json::json!({}),
            })
            .unwrap();
        assert_eq!(st2.findings_open_count(None).unwrap(), 1);
        let snap2 = st2.planner_state_snapshot(t_done.id).unwrap();
        assert_ne!(snap1.fingerprint, snap2.fingerprint);

        // 6. Extended LlmProfile fields validation & persistence
        let prof = st2
            .save_llm_profile(&llm::SaveLlmProfile {
                id: None,
                name: "ext-model".into(),
                format: "anthropic".into(),
                base_url: "https://api.anthropic.com".into(),
                proxy: String::new(),
                model: "claude-sonnet-4-20250514".into(),
                api_key: "sk-ant-test-key".into(),
                rate_per_second: 2.0,
                rate_per_minute: 30.0,
                context_window_k: 200,
                max_tokens: 8192,
                max_tokens_field: "max_tokens".into(),
                session_header_key: "X-Session-Id".into(),
                priority: 20,
                pool_exclude: false,
                is_default: true,
                streaming: true,
                error_rules_json: r#"[{"status":"429","action":"retry_same","hard_failure":false}]"#.into(),
                timeout_secs: 240,
                temperature: Some(0.25),
                reasoning_effort: "medium".into(),
                prompt_cache_mode: "on".into(),
                extra_headers_json: r#"{"X-Tenant":"sec-lab"}"#.into(),
                extra_body_json: r#"{"top_p":0.9}"#.into(),
                input_modalities_json: r#"["text","image"]"#.into(),
                reasoning_efforts_json: r#"{"off":null,"low":"low","medium":"medium","high":"max"}"#.into(),
            })
            .unwrap();
        let fetched = st2.get_llm_profile(prof.id).unwrap().unwrap();
        assert_eq!(fetched.timeout_secs, 240);
        assert_eq!(fetched.temperature, Some(0.25));
        assert_eq!(fetched.reasoning_effort, "medium");
        assert_eq!(fetched.prompt_cache_mode, "on");
        assert_eq!(fetched.rate_per_minute, 30.0);
        assert_eq!(fetched.session_header_key, "X-Session-Id");
        assert!(fetched.extra_headers_json.contains("X-Tenant"));
        assert!(fetched.extra_body_json.contains("top_p"));
        assert_eq!(fetched.input_modalities_json, r#"["text","image"]"#);
        assert!(fetched.reasoning_efforts_json.contains("medium"));

        assert!(
            st2.save_llm_profile(&llm::SaveLlmProfile {
                id: None,
                name: "bad-hdr".into(),
                format: "openai".into(),
                base_url: String::new(),
                proxy: String::new(),
                model: "gpt-4o".into(),
                api_key: String::new(),
                rate_per_second: 0.0,
                rate_per_minute: 0.0,
                context_window_k: 128,
                max_tokens: 0,
                max_tokens_field: String::new(),
                session_header_key: String::new(),
                priority: 0,
                pool_exclude: false,
                is_default: false,
                streaming: true,
                error_rules_json: "[]".into(),
                timeout_secs: 180,
                temperature: None,
                reasoning_effort: String::new(),
                prompt_cache_mode: "auto".into(),
                extra_headers_json: r#"{"X-Bad":123}"#.into(),
                extra_body_json: "{}".into(),
                input_modalities_json: r#"["text"]"#.into(),
                reasoning_efforts_json: String::new(),
            })
            .is_err()
        );
        assert!(
            st2.save_llm_profile(&llm::SaveLlmProfile {
                id: None,
                name: "bad-temp".into(),
                format: "openai".into(),
                base_url: String::new(),
                proxy: String::new(),
                model: "gpt-4o".into(),
                api_key: String::new(),
                rate_per_second: 0.0,
                rate_per_minute: 0.0,
                context_window_k: 128,
                max_tokens: 0,
                max_tokens_field: String::new(),
                session_header_key: String::new(),
                priority: 0,
                pool_exclude: false,
                is_default: false,
                streaming: true,
                error_rules_json: "[]".into(),
                timeout_secs: 180,
                temperature: Some(3.5),
                reasoning_effort: String::new(),
                prompt_cache_mode: "auto".into(),
                extra_headers_json: "{}".into(),
                extra_body_json: "{}".into(),
                input_modalities_json: r#"[]"#.into(),
                reasoning_efforts_json: String::new(),
            })
            .is_err()
        );
        assert!(
            st2.save_llm_profile(&llm::SaveLlmProfile {
                id: None,
                name: "off-only-efforts".into(),
                format: "openai".into(),
                base_url: String::new(),
                proxy: String::new(),
                model: "gpt-4o".into(),
                api_key: String::new(),
                rate_per_second: 0.0,
                rate_per_minute: 0.0,
                context_window_k: 128,
                max_tokens: 0,
                max_tokens_field: String::new(),
                session_header_key: String::new(),
                priority: 0,
                pool_exclude: false,
                is_default: false,
                streaming: true,
                error_rules_json: "[]".into(),
                timeout_secs: 180,
                temperature: None,
                reasoning_effort: String::new(),
                prompt_cache_mode: "auto".into(),
                extra_headers_json: "{}".into(),
                extra_body_json: "{}".into(),
                input_modalities_json: r#"["text"]"#.into(),
                reasoning_efforts_json: r#"{"off":null}"#.into(),
            })
            .is_err()
        );

        // 7. Reopen/revive paused task goal, reproducible retest confirmed status, task conversations & loot_items persistence
        let t_paused = st2
            .create_task_full("paused-t", "paused goal", "", 2, &[], &[], 0, "worker")
            .unwrap();
        st2.update_task_status(t_paused.id, safeguard_core::exploration::TaskStatus::Paused)
            .unwrap();
        let added_g = st2
            .add_task_goal(t_paused.id, "continue paused task", "", true)
            .unwrap();
        assert_eq!(added_g.state, "open");
        assert_eq!(
            st2.get_task(t_paused.id).unwrap().unwrap().status,
            safeguard_core::exploration::TaskStatus::Running
        );

        st2.prove_goal_by_id(t_done.id, None, &[], "met once").unwrap();
        assert_eq!(st2.count_open_goals(t_done.id).unwrap(), 0);
        let reopened = st2
            .reopen_latest_goal_or_create(t_done.id, "fallback goal")
            .unwrap();
        assert_eq!(reopened.state, "open");
        assert_eq!(st2.count_open_goals(t_done.id).unwrap(), 1);

        let f_retest = st2
            .create_finding(&exploration::NewFinding {
                task_id: Some(t_paused.id),
                node_id: None,
                asset_id: None,
                title: "Usable key".into(),
                severity: safeguard_core::exploration::Severity::Critical,
                vuln_type: "api_key".into(),
                summary: "AIzaSyTestPlainKeyValue".into(),
                evidence: serde_json::json!({"secret_plain": "AIzaSyTestPlainKeyValue"}),
            })
            .unwrap();
        let rt = st2.create_finding_retest(f_retest.id, "verify").unwrap();
        st2.complete_finding_retest(
            rt.id,
            "completed",
            "reproducible",
            "live verified AIzaSyTestPlainKeyValue",
            &serde_json::json!({"secret_plain": "AIzaSyTestPlainKeyValue"}),
        )
        .unwrap();
        assert_eq!(st2.get_finding(f_retest.id).unwrap().unwrap().status, "confirmed");
        let latest_rt = st2.list_latest_retests_map(Some(t_paused.id)).unwrap();
        assert_eq!(latest_rt.get(&f_retest.id).unwrap().verdict, "reproducible");
        let counts_map = st2.task_finding_counts_map().unwrap();
        assert_eq!(counts_map.get(&t_paused.id), Some(&(1, 1)));

        let rpt = st2
            .create_action_report(&reports_evolution::NewActionReport {
                task_id: Some(t_paused.id),
                title: "Plaintext Loot Report".into(),
                risk_level: "critical".into(),
                asset_count: 1,
                finding_count: 1,
                asset_ids: vec![],
                loot_items: vec![reports_evolution::VerifiedLootItem {
                    finding_id: Some(f_retest.id),
                    kind: "api_key".into(),
                    title: "Gemini Key".into(),
                    target: "https://generativelanguage.googleapis.com".into(),
                    secret_plain: "AIzaSyTestPlainKeyValue".into(),
                    capability: "Direct Gemini call".into(),
                    verify_cmd: "curl 'https://example.com?key=AIzaSyTestPlainKeyValue'".into(),
                    verify_status: "retest_verified".into(),
                    verify_proof: "HTTP 200".into(),
                    retested_at: Some(1_700_000_000),
                    ..Default::default()
                }],
                what_is_it: "test".into(),
                what_can_it_do: "test".into(),
                how_to_use: "test".into(),
                next_steps: "test".into(),
                markdown: "md".into(),
                generated_by: "reporter-auto".into(),
            })
            .unwrap();
        assert_eq!(rpt.loot_items.len(), 1);
        assert_eq!(rpt.loot_items[0].secret_plain, "AIzaSyTestPlainKeyValue");

        let tc1 = st2
            .get_or_create_task_conversation(t_paused.id, "Task chat", "dispatcher")
            .unwrap();
        let tc2 = st2
            .get_or_create_task_conversation(t_paused.id, "Ignored title", "dispatcher")
            .unwrap();
        assert_eq!(tc1.id, tc2.id);
        let global_c = st2.create_conversation("Global chat", None, None).unwrap();
        assert!(global_c.task_id.is_none());
        assert_eq!(
            st2.list_conversations_scoped(None, Some(t_paused.id), false)
                .unwrap()
                .len(),
            1
        );
        assert!(
            st2.list_conversations_scoped(None, None, true)
                .unwrap()
                .iter()
                .all(|c| c.task_id.is_none())
        );

        // 8. add_exploration_node ignores invalid/foreign parent_ids without FK errors, and fail_stale_running_retests clears stuck running retests
        let node_with_bad_parents = st2
            .add_exploration_node(
                t_paused.id,
                safeguard_core::exploration::NodeKind::Intent,
                "open",
                10,
                "ignore bogus parent",
                &serde_json::json!({}),
                "planner",
                &[999_999, added_g.id],
                safeguard_core::exploration::EdgeRel::Spawns,
                &[],
            )
            .unwrap();
        assert_eq!(node_with_bad_parents.summary, "ignore bogus parent");

        let stuck_rt = st2.create_finding_retest(f_retest.id, "stuck").unwrap();
        assert_eq!(stuck_rt.status, "running");
        let cleaned = st2
            .fail_stale_running_retests(Some(&[f_retest.id]), 0, "自动复测超时未完成")
            .unwrap();
        assert_eq!(cleaned, 1);
        let retests_after = st2.list_finding_retests(f_retest.id).unwrap();
        assert_eq!(retests_after[0].status, "failed");
        assert_eq!(retests_after[0].verdict, "inconclusive");
        assert!(retests_after[0].completed_at.is_some());

        drop(st2);
        drop(st);
        let _ = std::fs::remove_dir_all(&dir);
    }

    #[test]
    fn compact_graph_digest_bounds_summaries_and_delta_digest_tracks_changes() {
        let dir = temp_dir("digest_delta");
        let st = Storage::open(&dir, 4, 4).unwrap();
        let task = st
            .create_task_full("t-digest", "g", "", 2, &[], &[], 0, "worker")
            .unwrap();

        let long_fact_1 = format!("fact1-{}", "A".repeat(1200));
        let long_fact_2 = format!("fact2-{}", "B".repeat(1200));
        let i1 = st
            .add_exploration_node(
                task.id,
                safeguard_core::exploration::NodeKind::Intent,
                "open",
                50,
                &format!("intent1-{}", "I".repeat(900)),
                &serde_json::json!({}),
                "",
                &[],
                safeguard_core::exploration::EdgeRel::Spawns,
                &[],
            )
            .unwrap();
        let i2 = st
            .add_exploration_node(
                task.id,
                safeguard_core::exploration::NodeKind::Intent,
                "open",
                40,
                "intent2 short",
                &serde_json::json!({}),
                "",
                &[],
                safeguard_core::exploration::EdgeRel::Spawns,
                &[],
            )
            .unwrap();
        let _f1 = st
            .add_exploration_node(
                task.id,
                safeguard_core::exploration::NodeKind::Fact,
                "confirmed",
                10,
                &long_fact_1,
                &serde_json::json!({}),
                "worker-1",
                &[],
                safeguard_core::exploration::EdgeRel::Yields,
                &[],
            )
            .unwrap();
        let _f2 = st
            .add_exploration_node(
                task.id,
                safeguard_core::exploration::NodeKind::Fact,
                "confirmed",
                10,
                &long_fact_2,
                &serde_json::json!({}),
                "worker-1",
                &[],
                safeguard_core::exploration::EdgeRel::Yields,
                &[],
            )
            .unwrap();

        let digest = st.compact_graph_digest(task.id).unwrap();
        let open = digest["open_intents"].as_array().unwrap();
        assert_eq!(open.len(), 2);
        assert!(open[0]["id"].as_i64().unwrap() < open[1]["id"].as_i64().unwrap());
        assert!(open[0]["summary"].as_str().unwrap().len() <= 360);

        let facts = digest["recent_facts"].as_array().unwrap();
        assert_eq!(facts.len(), 2);
        assert!(facts[0]["id"].as_i64().unwrap() < facts[1]["id"].as_i64().unwrap());
        assert!(facts[0]["summary"].as_str().unwrap().len() <= 260);

        let max_nid = digest["max_node_id"].as_i64().unwrap();
        let max_fid = digest["max_finding_id"].as_i64().unwrap();
        let prev_intents = st.task_intent_states(task.id).unwrap();

        // Advance graph: i1 -> done, new fact f3, new finding
        st.update_node_state(i1.id, "done").unwrap();
        let _f3 = st
            .add_exploration_node(
                task.id,
                safeguard_core::exploration::NodeKind::Fact,
                "confirmed",
                10,
                "new-fact-3",
                &serde_json::json!({}),
                "worker-1",
                &[],
                safeguard_core::exploration::EdgeRel::Yields,
                &[],
            )
            .unwrap();
        let _finding = st
            .create_finding(&exploration::NewFinding {
                task_id: Some(task.id),
                node_id: Some(i1.id),
                asset_id: None,
                title: "Found token".into(),
                severity: safeguard_core::exploration::Severity::High,
                vuln_type: "secret".into(),
                summary: "plain".into(),
                evidence: serde_json::json!({}),
            })
            .unwrap();

        let delta = st
            .planner_delta_digest(task.id, max_nid, max_fid, &prev_intents)
            .unwrap();
        assert_eq!(delta.payload["new_facts"].as_array().unwrap().len(), 1);
        assert_eq!(delta.payload["new_facts"][0]["summary"], "new-fact-3");
        assert_eq!(delta.payload["new_findings"].as_array().unwrap().len(), 1);
        assert_eq!(delta.payload["new_findings"][0]["title"], "Found token");
        assert_eq!(delta.payload["changed_intents"].as_array().unwrap().len(), 1);
        assert_eq!(delta.payload["changed_intents"][0]["id"], i1.id);
        assert_eq!(delta.payload["changed_intents"][0]["state"], "done");
        assert_eq!(delta.payload["open_intent_ids"], serde_json::json!([i2.id]));

        drop(st);
        let _ = std::fs::remove_dir_all(&dir);
    }

    #[test]
    fn task_coverage_rewrite_matches_anchored_subset() {
        let dir = temp_dir("cov_rewrite");
        let st = Storage::open(&dir, 4, 4).unwrap();
        let task = st
            .create_task_full("t-cov", "g", "", 2, &[], &[], 0, "worker")
            .unwrap();

        let inputs: Vec<AssetInput> = (0..200)
            .map(|i| AssetInput {
                kind: AssetKind::Service,
                host: format!("svc-{i}.cov.local"),
                ip: String::new(),
                port: 443,
                proto_or_method: "https".into(),
                path: "/".into(),
                status_code: 200,
                title: "Svc".into(),
                company_id: None,
                props: AssetProps::default(),
                ..Default::default()
            })
            .collect();
        let rep = st
            .upsert_assets_batch(
                &inputs,
                &assets::BatchUpsertOptions {
                    task_id: Some(task.id),
                    ..Default::default()
                },
            )
            .unwrap();
        assert_eq!(rep.asset_ids.len(), 200);

        // Anchor 1 asset to intent, 1 to fact, 1 to finding, and 1 to goal (goal must NOT count as tested).
        let _ = st
            .add_exploration_node(
                task.id,
                NodeKind::Intent,
                "open",
                50,
                "intent-a",
                &serde_json::json!({}),
                "planner",
                &[],
                EdgeRel::Spawns,
                &[rep.asset_ids[0]],
            )
            .unwrap();
        let _ = st
            .add_exploration_node(
                task.id,
                NodeKind::Fact,
                "confirmed",
                10,
                "fact-b",
                &serde_json::json!({}),
                "worker-1",
                &[],
                EdgeRel::Yields,
                &[rep.asset_ids[1]],
            )
            .unwrap();
        let _ = st
            .add_exploration_node(
                task.id,
                NodeKind::Finding,
                "confirmed",
                10,
                "finding-c",
                &serde_json::json!({}),
                "worker-2",
                &[],
                EdgeRel::Yields,
                &[rep.asset_ids[2]],
            )
            .unwrap();
        let _ = st
            .add_exploration_node(
                task.id,
                NodeKind::Goal,
                "open",
                100,
                "goal-ignored",
                &serde_json::json!({}),
                "operator",
                &[],
                EdgeRel::Spawns,
                &[rep.asset_ids[3]],
            )
            .unwrap();

        let cov = st.task_coverage(task.id).unwrap();
        assert_eq!(cov.scoped_total, 200);
        assert_eq!(cov.tested_total, 3);

        drop(st);
        let _ = std::fs::remove_dir_all(&dir);
    }

    #[test]
    fn asset_counts_and_taxonomy_matches_separate_queries() {
        let dir = temp_dir("single_pass_assets");
        let st = Storage::open(&dir, 4, 4).unwrap();
        let inputs = vec![
            AssetInput {
                kind: AssetKind::Service,
                host: "api.example.com".into(),
                ip: String::new(),
                port: 443,
                proto_or_method: "https".into(),
                path: "/v1/users".into(),
                status_code: 200,
                title: "API".into(),
                company_id: None,
                props: AssetProps::default(),
                ..Default::default()
            },
            AssetInput {
                kind: AssetKind::Endpoint,
                host: "auth.example.com".into(),
                ip: String::new(),
                port: 443,
                proto_or_method: "https".into(),
                path: "/oauth/token".into(),
                status_code: 200,
                title: "Login".into(),
                company_id: None,
                props: AssetProps::default(),
                ..Default::default()
            },
            AssetInput {
                kind: AssetKind::RootDomain,
                host: "example.com".into(),
                ip: String::new(),
                port: 0,
                proto_or_method: String::new(),
                path: String::new(),
                status_code: 0,
                title: String::new(),
                company_id: None,
                props: AssetProps::default(),
                ..Default::default()
            },
        ];
        let rep = st
            .upsert_assets_batch(&inputs, &assets::BatchUpsertOptions::default())
            .unwrap();
        st.batch_update_assets_triage(&[rep.asset_ids[0]], None, Some("done"), None)
            .unwrap();

        let sep_counts = st.asset_counts(None).unwrap();
        let sep_tax = st.asset_taxonomy_summary(None).unwrap();
        let (comb_counts, comb_tax) = st.asset_counts_and_taxonomy(None).unwrap();

        assert_eq!(comb_counts.total, sep_counts.total);
        assert_eq!(comb_counts.root_domain, sep_counts.root_domain);
        assert_eq!(comb_counts.service, sep_counts.service);
        assert_eq!(comb_counts.endpoint, sep_counts.endpoint);
        assert_eq!(comb_counts.by_category, sep_counts.by_category);
        assert_eq!(comb_counts.by_triage, sep_counts.by_triage);
        assert_eq!(comb_tax.len(), sep_tax.len());
        for (a, b) in comb_tax.iter().zip(sep_tax.iter()) {
            assert_eq!(a.category, b.category);
            assert_eq!(a.total, b.total);
            assert_eq!(a.unprocessed, b.unprocessed);
            assert_eq!(a.done, b.done);
        }

        drop(st);
        let _ = std::fs::remove_dir_all(&dir);
    }

    #[test]
    fn list_activity_by_node_and_worker_brief_filters_cleanly() {
        let dir = temp_dir("act_filters");
        let st = Storage::open(&dir, 4, 4).unwrap();
        let task = st.create_task("act", "g", "", 2, &[]).unwrap();
        let n1 = st
            .add_exploration_node(
                task.id,
                NodeKind::Intent,
                "open",
                50,
                "intent-n1",
                &serde_json::json!({}),
                "worker-1",
                &[],
                EdgeRel::Spawns,
                &[],
            )
            .unwrap();
        let n2 = st
            .add_exploration_node(
                task.id,
                NodeKind::Intent,
                "open",
                50,
                "intent-n2",
                &serde_json::json!({}),
                "worker-2",
                &[],
                EdgeRel::Spawns,
                &[],
            )
            .unwrap();
        for (nid, w, msg) in [
            (Some(n1.id), "worker-1", "w1-a"),
            (Some(n2.id), "worker-2", "w2-a"),
            (Some(n1.id), "worker-1", "w1-b"),
            (None, "planner", "plan-a"),
        ] {
            st.record_activity(&exploration::NewActivity {
                task_id: task.id,
                node_id: nid,
                worker: w.into(),
                kind: "tool_use".into(),
                tool: "Bash".into(),
                is_error: false,
                summary: msg.into(),
                detail: msg.into(),
                input_tokens: 1,
                output_tokens: 1,
                cache_read_tokens: 0,
                ..Default::default()
            })
            .unwrap();
        }
        let by_node = st.list_activity_by_node_brief(task.id, n1.id, 20).unwrap();
        assert_eq!(by_node.len(), 2);
        assert!(by_node.iter().all(|a| a.node_id == Some(n1.id)));

        let by_worker = st.list_activity_by_worker_brief(task.id, "planner", 20).unwrap();
        assert_eq!(by_worker.len(), 1);
        assert_eq!(by_worker[0].summary, "plan-a");

        drop(st);
        let _ = std::fs::remove_dir_all(&dir);
    }

    #[test]
    fn tasks_and_conversations_sort_by_recent_work_and_archive_cleanly() {
        let dir = temp_dir("sort_and_archive");
        let st = Storage::open(&dir, 4, 4).unwrap();
        let t1 = st.create_task("older-id", "g1", "", 2, &[]).unwrap();
        let t2 = st.create_task("newer-id", "g2", "", 2, &[]).unwrap();
        st.with_writer(|conn| {
            conn.execute(
                "UPDATE tasks SET created_at = 100, updated_at = 100, last_active_at = 100 WHERE id = ?1",
                [t1.id],
            )?;
            conn.execute(
                "UPDATE tasks SET created_at = 200, updated_at = 200, last_active_at = 200 WHERE id = ?1",
                [t2.id],
            )?;
            Ok(())
        })
        .unwrap();

        let listed = st.list_tasks().unwrap();
        assert_eq!(listed.iter().map(|t| t.id).collect::<Vec<_>>(), vec![t2.id, t1.id]);

        // Activity on older-id task bumps its last_active_at above t2
        st.record_activity(&exploration::NewActivity {
            task_id: t1.id,
            node_id: None,
            worker: "worker-1".into(),
            kind: "tool_use".into(),
            tool: "Bash".into(),
            is_error: false,
            summary: "recent work".into(),
            detail: "recent work".into(),
            input_tokens: 1,
            output_tokens: 1,
            cache_read_tokens: 0,
            ..Default::default()
        })
        .unwrap();
        let listed_after_act = st.list_tasks().unwrap();
        assert_eq!(
            listed_after_act.iter().map(|t| t.id).collect::<Vec<_>>(),
            vec![t1.id, t2.id]
        );

        // Pure archive must not bump updated_at or last_active_at
        st.with_writer(|conn| {
            conn.execute(
                "UPDATE tasks SET updated_at = 300, last_active_at = 300 WHERE id = ?1",
                [t1.id],
            )?;
            Ok(())
        })
        .unwrap();
        assert!(st.set_task_archived(t1.id, true).unwrap());
        let t1_arch = st.get_task(t1.id).unwrap().unwrap();
        assert!(t1_arch.archived);
        assert!(t1_arch.archived_at.is_some());
        assert_eq!(t1_arch.updated_at, 300);
        assert_eq!(t1_arch.last_active_at, 300);

        // Global conversation archive & scoped filtering + message auto-unarchive
        let c1 = st.create_conversation("conv-1", None, None).unwrap();
        let c2 = st.create_conversation("conv-2", None, None).unwrap();
        st.with_writer(|conn| {
            conn.execute("UPDATE conversations SET updated_at = 300 WHERE id = ?1", [c1.id])?;
            conn.execute("UPDATE conversations SET updated_at = 400 WHERE id = ?1", [c2.id])?;
            Ok(())
        })
        .unwrap();
        assert!(st.set_conversation_archived(c1.id, true).unwrap());
        let c1_arch = st.get_conversation(c1.id).unwrap().unwrap();
        assert!(c1_arch.archived);
        assert!(c1_arch.archived_at.is_some());
        assert_eq!(c1_arch.updated_at, 300);

        let active_globals = st.list_conversations_scoped_ex(None, None, true, Some(false)).unwrap();
        assert_eq!(active_globals.iter().map(|c| c.id).collect::<Vec<_>>(), vec![c2.id]);
        let arch_globals = st.list_conversations_scoped_ex(None, None, true, Some(true)).unwrap();
        assert_eq!(arch_globals.iter().map(|c| c.id).collect::<Vec<_>>(), vec![c1.id]);

        st.append_conversation_message(c1.id, "user", "wake global conv").unwrap();
        let c1_woken = st.get_conversation(c1.id).unwrap().unwrap();
        assert!(!c1_woken.archived);
        assert!(c1_woken.archived_at.is_none());
        assert!(c1_woken.updated_at > 400);

        let globals_reordered = st.list_conversations_scoped(None, None, true).unwrap();
        assert_eq!(
            globals_reordered.iter().map(|c| c.id).collect::<Vec<_>>(),
            vec![c1.id, c2.id]
        );

        // Task-bound conversation message auto-unarchives both conversation and task
        let tc1 = st
            .get_or_create_task_conversation(t1.id, "task chat", "dispatcher")
            .unwrap();
        st.append_conversation_message(tc1.id, "user", "wake archived task")
            .unwrap();
        let t1_woken = st.get_task(t1.id).unwrap().unwrap();
        assert!(!t1_woken.archived);
        assert!(t1_woken.archived_at.is_none());
        assert!(t1_woken.last_active_at > 300);

        // Pausing stays archived, whereas running or add_task_goal(revive=true) auto-unarchives
        assert!(st.set_task_archived(t2.id, true).unwrap());
        assert!(st.update_task_status(t2.id, safeguard_core::exploration::TaskStatus::Paused).unwrap());
        assert!(st.get_task(t2.id).unwrap().unwrap().archived);

        assert!(st.update_task_status(t2.id, safeguard_core::exploration::TaskStatus::Running).unwrap());
        assert!(!st.get_task(t2.id).unwrap().unwrap().archived);

        assert!(st.set_task_archived(t2.id, true).unwrap());
        st.add_task_goal(t2.id, "follow up goal", "", true).unwrap();
        assert!(!st.get_task(t2.id).unwrap().unwrap().archived);

        drop(st);
        let _ = std::fs::remove_dir_all(&dir);
    }

    #[test]
    fn security_regressions_zstd_bomb_token_ledger_and_legacy_dedup_hash() {
        // 1. Zstd decompression bomb rejection
        let huge = vec![b'A'; 4 * 1024 * 1024];
        let compressed = zstd::bulk::compress(&huge, 3).unwrap();
        assert!(blob::decompress_inline_capped(&compressed, 1024 * 1024).is_err());
        assert_eq!(
            blob::decompress_inline_capped(&compressed, 5 * 1024 * 1024)
                .unwrap()
                .len(),
            huge.len()
        );

        // 2. Legacy DB without findings.dedup_hash migrates cleanly on open
        let dir_leg = temp_dir("legacy_findings");
        std::fs::create_dir_all(&dir_leg).unwrap();
        {
            let conn = rusqlite::Connection::open(dir_leg.join("safeguard.db")).unwrap();
            conn.execute_batch(
                "CREATE TABLE findings (
                    id INTEGER PRIMARY KEY,
                    task_id INTEGER,
                    node_id INTEGER,
                    asset_id INTEGER,
                    title TEXT NOT NULL,
                    severity TEXT NOT NULL,
                    vuln_type TEXT NOT NULL DEFAULT '',
                    summary TEXT NOT NULL DEFAULT '',
                    evidence_zstd BLOB,
                    report_md TEXT NOT NULL DEFAULT '',
                    status TEXT NOT NULL DEFAULT 'open',
                    created_at INTEGER NOT NULL,
                    updated_at INTEGER NOT NULL
                );",
            )
            .unwrap();
        }
        let st_leg = Storage::open(&dir_leg, 16, 16).unwrap();
        assert!(st_leg.list_findings(None, 10).unwrap().is_empty());
        drop(st_leg);
        let _ = std::fs::remove_dir_all(&dir_leg);

        // 3. today_total_tokens survives delete_task and delete_task releases detail_blob refcounts
        let dir = temp_dir("sec_ledger");
        let st = Storage::open(&dir, 16, 16).unwrap();
        let task = st.create_task("T", "G", "", 2, &[]).unwrap();
        let big_detail = "Z".repeat(8192);
        st.record_activity(&exploration::NewActivity {
            task_id: task.id,
            node_id: None,
            worker: "worker-1".into(),
            kind: "tool".into(),
            tool: "Bash".into(),
            is_error: false,
            summary: "big".into(),
            detail: big_detail,
            input_tokens: 100,
            output_tokens: 50,
            cache_read_tokens: 0,
            ..Default::default()
        })
        .unwrap();
        st.insert_llm_call_record(&platform_ext::NewLlmCallRecord {
            task_id: Some(task.id),
            session_id: "sess-1".into(),
            profile_id: None,
            profile_name: "default".into(),
            model: "test-model".into(),
            latency_ms: 10,
            input_tokens: 500,
            output_tokens: 250,
            cache_read_tokens: 0,
            status: "ok".into(),
            error: String::new(),
            req_json: "{}".into(),
            resp_json: "{}".into(),
        })
        .unwrap();
        let before_blobs = st.stats().unwrap().blob_objects;
        assert!(before_blobs >= 1);
        assert!(st.delete_task(task.id).unwrap());
        // Detail blob was dereferenced & unlinked on task deletion
        assert_eq!(st.stats().unwrap().blob_objects, 0);
        // Daily spend ledger preserved despite task deletion
        assert!(st.today_total_tokens().unwrap() >= 750);

        drop(st);
        let _ = std::fs::remove_dir_all(&dir);
    }

    #[test]
    fn v2_funnel_verifiers_signals_and_asset_feedback() {
        use safeguard_core::exploration::{FindingLiveness, FindingStage, ValueTier};
        let dir = temp_dir("v2_funnel");
        let st = Storage::open(&dir, 16, 16).unwrap();

        let v = st
            .upsert_verifier(&funnel::SaveVerifierInput {
                id: "openai_key".into(),
                name: "OpenAI Key Verifier".into(),
                domain: "ai-llm".into(),
                description: "Checks OpenAI key liveness & models".into(),
                kind: "builtin".into(),
                enabled: true,
                yaml_body: String::new(),
                source: "builtin".into(),
            })
            .unwrap();
        assert_eq!(v.domain, "ai-llm");
        st.record_verifier_run("openai_key", FindingLiveness::Live, 180)
            .unwrap();
        let v2 = st.get_verifier("openai_key").unwrap().unwrap();
        assert_eq!(v2.run_count, 1);
        assert_eq!(v2.live_count, 1);
        assert_eq!(v2.avg_latency_ms, 180);

        let a_rep = st
            .upsert_assets_batch(
                &[AssetInput {
                    kind: AssetKind::Service,
                    host: "ai.corp.example".into(),
                    port: 443,
                    proto_or_method: "https".into(),
                    status_code: 200,
                    title: "AI Portal".into(),
                    ..Default::default()
                }],
                &assets::BatchUpsertOptions::default(),
            )
            .unwrap();
        let asset_id = a_rep.asset_ids[0];
        let task = st.create_task("FunnelTest", "Verify keys", "", 2, &[]).unwrap();

        let (cand, created) = st
            .create_candidate_finding(&funnel::NewCandidateFinding {
                task_id: Some(task.id),
                node_id: None,
                asset_id: Some(asset_id),
                title: "Leaked OpenAI API Key".into(),
                severity: Severity::High,
                vuln_type: "api_key_leak".into(),
                summary: "Found sk-proj in app.js".into(),
                evidence: serde_json::json!({"secret": "sk-proj-test1234567890abcdef"}),
                domain: "ai-llm".into(),
                stage: FindingStage::Candidate,
                liveness: FindingLiveness::Unverified,
                value_tier: ValueTier::P2,
                lineage: serde_json::json!({"source_asset_id": asset_id, "source_kind": "js"}),
            })
            .unwrap();
        assert!(created);
        assert_eq!(cand.stage, "candidate");
        assert_eq!(cand.liveness, "unverified");

        let updated = st
            .update_finding_verification(
                cand.id,
                &funnel::FindingVerificationUpdate {
                    stage: FindingStage::Verified,
                    liveness: FindingLiveness::Live,
                    value_tier: ValueTier::P0,
                    domain: Some("ai-llm".into()),
                    verifier_id: "openai_key".into(),
                    proof_traffic_id: None,
                    valuation: serde_json::json!({"provider": "openai", "models": ["gpt-4o"]}),
                    lineage_patch: Some(serde_json::json!({"http_status": 200})),
                    summary_note: Some("Verified live with gpt-4o access".into()),
                    status_override: None,
                    emit_verified_notification: true,
                },
            )
            .unwrap()
            .unwrap();
        assert_eq!(updated.stage, "verified");
        assert_eq!(updated.liveness, "live");
        assert_eq!(updated.value_tier, "P0");
        assert_eq!(updated.status, "confirmed");

        // Asset priority feedback must be updated atomically
        let asset = st.get_asset(asset_id).unwrap().unwrap();
        assert_eq!(asset.verified_tier, "P0");
        assert_eq!(asset.live_findings_count, 1);
        assert_eq!(asset.dead_findings_count, 0);

        let stats = st.funnel_stats(Some(task.id)).unwrap();
        assert_eq!(stats.total, 1);
        assert_eq!(stats.verified, 1);
        assert_eq!(stats.live, 1);
        assert_eq!(stats.p0, 1);

        // Evolution signals deduplicate and aggregate hits
        st.record_evolution_signal(&funnel::NewEvolutionSignal {
            domain: "ai-llm".into(),
            signal_kind: "unmatched_verifier".into(),
            signature: "prefix:sk-custom".into(),
            title: "Unmatched sk-custom key format".into(),
            detail: "Seen on gateway".into(),
            suggested_direction: "Add YAML verifier for sk-custom".into(),
            sample_task_id: Some(task.id),
            sample_finding_id: Some(cand.id),
            evidence: serde_json::json!({"host": "ai.corp.example"}),
            est_tokens_savable: 4000,
            linked_proposal_id: None,
        })
        .unwrap();
        st.record_evolution_signal(&funnel::NewEvolutionSignal {
            domain: "ai-llm".into(),
            signal_kind: "unmatched_verifier".into(),
            signature: "prefix:sk-custom".into(),
            title: "Unmatched sk-custom key format".into(),
            detail: "Seen again".into(),
            suggested_direction: "Add YAML verifier for sk-custom".into(),
            sample_task_id: Some(task.id),
            sample_finding_id: Some(cand.id),
            evidence: serde_json::json!({"host": "ai2.corp.example"}),
            est_tokens_savable: 4000,
            linked_proposal_id: None,
        })
        .unwrap();
        let radar = st.evolution_radar_summary().unwrap();
        assert_eq!(radar.open_signals, 1);
        assert_eq!(radar.total_hits, 2);
        assert_eq!(radar.total_savable_tokens, 8000);

        drop(st);
        let _ = std::fs::remove_dir_all(&dir);
    }

    #[test]
    fn findings_reverse_lookup_by_traffic_and_compressed_evidence_query() {
        use safeguard_core::exploration::{FindingLiveness, FindingStage, ValueTier};
        let dir = temp_dir("finding_search_reverse");
        let st = Storage::open(&dir, 8, 8).unwrap();
        let tids = st
            .insert_traffic_batch(&[
                traffic::CapturedTraffic {
                    ts: 100,
                    host: "api.openai.com".into(),
                    method: "POST".into(),
                    url: "https://api.openai.com/v1/chat/completions".into(),
                    status: 200,
                    content_type: "application/json".into(),
                    req_head: "Authorization: Bearer sk-...xxgA".into(),
                    req_body: vec![],
                    resp_head: "HTTP/1.1 200 OK".into(),
                    resp_body: b"ok".to_vec(),
                },
                traffic::CapturedTraffic {
                    ts: 101,
                    host: "api.example.com".into(),
                    method: "GET".into(),
                    url: "https://api.example.com/v1/me".into(),
                    status: 200,
                    content_type: "application/json".into(),
                    req_head: String::new(),
                    req_body: vec![],
                    resp_head: String::new(),
                    resp_body: vec![],
                },
            ])
            .unwrap();

        let (f_proof, _) = st
            .create_candidate_finding(&funnel::NewCandidateFinding {
                task_id: None,
                node_id: None,
                asset_id: None,
                title: "Web App appsettings plaintext OpenAI key".into(),
                severity: Severity::Medium,
                vuln_type: "api_key_leak".into(),
                summary: "Appsettings exposes org OpenAI key".into(),
                evidence: serde_json::json!({
                    "raw": "OPENAI_API_KEY=sk-proj-ExactSuffixNeedle_xxgA_9988"
                }),
                domain: "ai-llm".into(),
                stage: FindingStage::Verified,
                liveness: FindingLiveness::Live,
                value_tier: ValueTier::P1,
                lineage: serde_json::json!({}),
            })
            .unwrap();
        st.update_finding_verification(
            f_proof.id,
            &funnel::FindingVerificationUpdate {
                stage: FindingStage::Verified,
                liveness: FindingLiveness::Live,
                value_tier: ValueTier::P1,
                domain: Some("ai-llm".into()),
                verifier_id: "openai_key".into(),
                proof_traffic_id: Some(tids[0]),
                valuation: serde_json::json!({}),
                lineage_patch: None,
                summary_note: None,
                status_override: None,
                emit_verified_notification: false,
            },
        )
        .unwrap();

        let (f_pinned, _) = st
            .create_candidate_finding(&funnel::NewCandidateFinding {
                task_id: None,
                node_id: None,
                asset_id: None,
                title: "Secondary finding pinned to second traffic".into(),
                severity: Severity::Low,
                vuln_type: "config_leak".into(),
                summary: "Summary without key fragment".into(),
                evidence: serde_json::json!({"note": "unique_compressed_marker_zstd"}),
                domain: "web-api".into(),
                stage: FindingStage::Candidate,
                liveness: FindingLiveness::Unverified,
                value_tier: ValueTier::P2,
                lineage: serde_json::json!({}),
            })
            .unwrap();
        st.pin_finding_traffic(f_pinned.id, tids[1]).unwrap();

        // Reverse lookup via proof_traffic_id
        let via_proof = st.list_findings_by_traffic_id(tids[0]).unwrap();
        assert_eq!(via_proof.len(), 1);
        assert_eq!(via_proof[0].id, f_proof.id);

        // Reverse lookup via finding_traffic_links
        let via_link = st.list_findings_by_traffic_id(tids[1]).unwrap();
        assert_eq!(via_link.len(), 1);
        assert_eq!(via_link[0].id, f_pinned.id);

        // Pass 2 search_findings matches text stored ONLY inside compressed evidence_zstd
        let by_ev_xxga = st
            .search_findings(None, None, Some("xxgA"), None, 20)
            .unwrap();
        assert_eq!(by_ev_xxga.len(), 1);
        assert_eq!(by_ev_xxga[0].id, f_proof.id);

        let by_ev_marker = st
            .search_findings(None, None, Some("unique_compressed_marker_zstd"), None, 20)
            .unwrap();
        assert_eq!(by_ev_marker.len(), 1);
        assert_eq!(by_ev_marker[0].id, f_pinned.id);

        // Filter by proof_traffic_id inside search_findings
        let by_tid = st
            .search_findings(None, None, None, Some(tids[0]), 20)
            .unwrap();
        assert_eq!(by_tid.len(), 1);
        assert_eq!(by_tid[0].id, f_proof.id);

        drop(st);
        let _ = std::fs::remove_dir_all(&dir);
    }

    #[test]
    fn rollback_conversation_messages_inclusive_and_exclusive() {
        let dir = temp_dir("conv_rollback");
        let st = Storage::open(&dir, 8, 8).unwrap();
        let conv = st.create_conversation("Rollback Test", None, None).unwrap();
        let other = st.create_conversation("Other Conv", None, None).unwrap();

        let u1 = st.append_conversation_message(conv.id, "user", "first prompt").unwrap();
        let a1 = st
            .append_conversation_message(conv.id, "assistant", "first reply")
            .unwrap();
        let _u2 = st
            .append_conversation_message(conv.id, "user", "second prompt")
            .unwrap();
        let _a2 = st
            .append_conversation_message(conv.id, "assistant", "second reply")
            .unwrap();
        let other_msg = st
            .append_conversation_message(other.id, "user", "untouched")
            .unwrap();

        // Wrong conv_id or nonexistent message_id returns None cleanly
        assert!(st
            .rollback_conversation_messages(other.id, a1.id, false)
            .unwrap()
            .is_none());
        assert!(st
            .rollback_conversation_messages(conv.id, 999_999, true)
            .unwrap()
            .is_none());

        // Exclusive rewind to a1 keeps [u1, a1] and deletes [u2, a2]
        let (del_excl, target_excl, rem_excl) = st
            .rollback_conversation_messages(conv.id, a1.id, false)
            .unwrap()
            .expect("rollback exclusive");
        assert_eq!(del_excl, 2);
        assert_eq!(target_excl.id, a1.id);
        assert_eq!(
            rem_excl.iter().map(|m| m.id).collect::<Vec<_>>(),
            vec![u1.id, a1.id]
        );

        // Inclusive withdraw on u1 removes [u1, a1] and leaves empty
        let (del_incl, target_incl, rem_incl) = st
            .rollback_conversation_messages(conv.id, u1.id, true)
            .unwrap()
            .expect("rollback inclusive");
        assert_eq!(del_incl, 2);
        assert_eq!(target_incl.content, "first prompt");
        assert!(rem_incl.is_empty());

        // Other conversation remains intact
        assert_eq!(
            st.list_conversation_messages(other.id).unwrap()[0].id,
            other_msg.id
        );

        drop(st);
        let _ = std::fs::remove_dir_all(&dir);
    }

    #[test]
    fn normalize_and_migrate_prefixed_custom_tools() {
        assert_eq!(
            orchestration_ext::normalize_custom_tool_key("custom__foo"),
            "foo"
        );
        assert_eq!(
            orchestration_ext::normalize_custom_tool_key("custom__custom__bar_baz"),
            "bar_baz"
        );
        assert_eq!(
            orchestration_ext::normalize_custom_tool_key("CUSTOM__CamelProbe"),
            "CamelProbe"
        );

        let dir = temp_dir("migrate_custom_tools");
        let st = Storage::open(&dir, 8, 8).unwrap();

        // Saving with redundant custom__ prefix normalizes key before inserting
        let saved = st
            .save_custom_tool(&orchestration_ext::SaveCustomTool {
                key: "custom__custom__clean_key".into(),
                name: "Clean".into(),
                description: "desc".into(),
                command_template: "{{script}}".into(),
                params_schema_json: "{}".into(),
                enabled: true,
                timeout_seconds: 15,
                language: "bash".into(),
                script_body: "echo clean".into(),
                ..Default::default()
            })
            .unwrap();
        assert_eq!(saved.key, "clean_key");

        // Simulate legacy raw DB rows with custom__ prefix (one standalone, one duplicate merge)
        st.save_custom_tool(&orchestration_ext::SaveCustomTool {
            key: "dup_probe".into(),
            name: "Dup".into(),
            description: "dup".into(),
            command_template: "{{script}}".into(),
            params_schema_json: "{}".into(),
            enabled: true,
            timeout_seconds: 15,
            language: "bash".into(),
            script_body: "echo dup".into(),
            ..Default::default()
        })
        .unwrap();
        st.with_writer(|conn| {
            conn.execute(
                "INSERT INTO custom_tools(key, name, description, command_template, params_schema_json, enabled, timeout_seconds, category, language, script_body, tags_json, use_count, success_count, avg_duration_ms, last_used_at, source, updated_at)
                 VALUES ('custom__legacy_probe', 'Legacy', 'd', '{{script}}', '{}', 1, 15, 'general', 'bash', 'echo leg', '[]', 11, 2, 0, 0, 'agent', 1)",
                [],
            )?;
            conn.execute(
                "INSERT INTO custom_tools(key, name, description, command_template, params_schema_json, enabled, timeout_seconds, category, language, script_body, tags_json, use_count, success_count, avg_duration_ms, last_used_at, source, updated_at)
                 VALUES ('custom__dup_probe', 'DupPref', 'd', '{{script}}', '{}', 1, 15, 'general', 'bash', 'echo dup', '[]', 7, 3, 0, 0, 'agent', 1)",
                [],
            )?;
            Ok(())
        })
        .unwrap();

        let migrated = st.migrate_prefixed_custom_tools().unwrap();
        assert_eq!(migrated, 2);
        assert!(st.get_custom_tool("custom__legacy_probe").unwrap().is_none());
        let leg = st.get_custom_tool("legacy_probe").unwrap().unwrap();
        assert_eq!(leg.use_count, 11);
        assert_eq!(leg.success_count, 2);

        assert!(st.get_custom_tool("custom__dup_probe").unwrap().is_none());
        let dup = st.get_custom_tool("dup_probe").unwrap().unwrap();
        assert_eq!(dup.use_count, 7);
        assert_eq!(dup.success_count, 3);

        drop(st);
        let _ = std::fs::remove_dir_all(&dir);
    }

    #[test]
    fn activity_telemetry_columns_pagination_and_brief_graph_summaries() {
        let dir = temp_dir("telemetry_graph");
        let st = Storage::open(&dir, 8, 8).unwrap();

        let rep = st
            .upsert_assets_batch(
                &[safeguard_core::asset::AssetInput {
                    kind: safeguard_core::asset::AssetKind::Endpoint,
                    host: "api.target.test".into(),
                    port: 443,
                    proto_or_method: "https".into(),
                    path: "/v1/login".into(),
                    ..Default::default()
                }],
                &crate::assets::BatchUpsertOptions::default(),
            )
            .unwrap();
        let aid = rep.asset_ids[0];
        let task = st
            .create_task_full("Tel", "Check API", "", 2, &[], &[aid], 0, "worker")
            .unwrap();
        let goal_id = st.graph_overview(task.id).unwrap().goals[0].id;
        let intent = st
            .add_exploration_node(
                task.id,
                NodeKind::Intent,
                "open",
                90,
                "Probe /v1/login",
                &serde_json::json!({ "agent_key": "api_auditor" }),
                "planner",
                &[goal_id],
                EdgeRel::Spawns,
                &[aid],
            )
            .unwrap();
        let fact = st
            .add_exploration_node(
                task.id,
                NodeKind::Fact,
                "valid",
                50,
                "JWT endpoint allows alg=none",
                &serde_json::json!({}),
                "worker-1@api_auditor",
                &[intent.id],
                EdgeRel::Yields,
                &[aid],
            )
            .unwrap();

        let a1 = st
            .record_activity(&exploration::NewActivity {
                task_id: task.id,
                node_id: Some(intent.id),
                worker: "worker-1@api_auditor".into(),
                kind: "tool_use".into(),
                tool: "web_fetch".into(),
                summary: "call web_fetch".into(),
                detail: "{\"url\":\"https://api.target.test/v1/login\"}".into(),
                span_id: "call_1".into(),
                agent_key: "api_auditor".into(),
                ..Default::default()
            })
            .unwrap();
        let a2 = st
            .record_activity(&exploration::NewActivity {
                task_id: task.id,
                node_id: Some(intent.id),
                worker: "worker-1@api_auditor".into(),
                kind: "tool_result".into(),
                tool: "web_fetch".into(),
                summary: "web_fetch: 200 OK".into(),
                detail: "OK".into(),
                input_tokens: 120,
                output_tokens: 30,
                span_id: "call_1".into(),
                agent_key: "api_auditor".into(),
                duration_ms: 412,
                meta: serde_json::json!({ "status": 200 }),
                ..Default::default()
            })
            .unwrap();
        assert_eq!(a1.span_id, "call_1");
        assert_eq!(a2.duration_ms, 412);
        assert_eq!(a2.agent_key, "api_auditor");

        // Record planner idle anomaly via meta_json
        st.record_activity(&exploration::NewActivity {
            task_id: task.id,
            worker: "planner".into(),
            kind: "assistant".into(),
            summary: "No further intents needed".into(),
            meta: serde_json::json!({ "anomaly": "planner_idle" }),
            ..Default::default()
        })
        .unwrap();

        // Cursor pagination via before_id
        let page1 = st
            .list_activity_brief_window(task.id, None, None, 2)
            .unwrap();
        assert_eq!(page1.len(), 2);
        let oldest_on_page1 = page1.last().unwrap().id;
        let page2 = st
            .list_activity_brief_window(task.id, None, Some(oldest_on_page1), 2)
            .unwrap();
        assert_eq!(page2.len(), 1);
        assert_eq!(page2[0].id, a1.id);

        // graph_overview_brief exposes full edges, facts, anchors, and canonical worker_summaries
        let brief = st.graph_overview_brief(task.id, 50).unwrap();
        assert!(brief.facts.iter().any(|n| n.id == fact.id));
        assert!(
            brief
                .edges
                .iter()
                .any(|e| e.src_id == intent.id && e.dst_id == fact.id && e.rel == "yields")
        );
        assert!(
            brief
                .anchors
                .iter()
                .any(|an| an.node_id == intent.id && an.host == "api.target.test")
        );
        let w1 = brief
            .worker_summaries
            .iter()
            .find(|w| w.worker == "worker-1")
            .expect("canonical worker-1 summary");
        assert_eq!(w1.agent_key, "api_auditor");
        assert_eq!(w1.step_count, 1); // paired tool_use + tool_result = 1 step
        assert_eq!(w1.total_duration_ms, 412);
        assert_eq!(w1.input_tokens, 120);

        let pl = brief
            .worker_summaries
            .iter()
            .find(|w| w.worker == "planner")
            .expect("planner summary");
        assert!(pl.has_anomaly);

        // Worker brief activity query by canonical slot matches worker-1@api_auditor rows
        let by_slot = st
            .list_activity_by_worker_brief(task.id, "worker-1", 20)
            .unwrap();
        assert_eq!(by_slot.len(), 2);

        drop(st);
        let _ = std::fs::remove_dir_all(&dir);
    }

    #[test]
    fn living_briefing_upsert_dedup_consolidation_and_intel_sync() {
        use safeguard_core::exploration::{FindingLiveness, ValueTier};

        let dir = temp_dir("living_briefing");
        let st = Storage::open(&dir, 8, 8).unwrap();
        let rep = st
            .upsert_assets_batch(
                &[AssetInput {
                    kind: AssetKind::Endpoint,
                    host: "llm.target.test".into(),
                    port: 443,
                    proto_or_method: "https".into(),
                    path: "/v1/chat/completions".into(),
                    ..Default::default()
                }],
                &crate::assets::BatchUpsertOptions::default(),
            )
            .unwrap();
        let aid = rep.asset_ids[0];
        let task = st
            .create_task_full("Briefing Task", "Verify keys", "", 1, &[], &[aid], 0, "worker")
            .unwrap();

        let shared_secret = "sk-live-secret-abcdef123456";
        let f1 = st
            .create_finding(&exploration::NewFinding {
                task_id: Some(task.id),
                node_id: None,
                asset_id: Some(aid),
                title: "OpenAI API Key #1".into(),
                severity: Severity::Critical,
                vuln_type: "api_key_leak".into(),
                summary: "Leaked key".into(),
                evidence: serde_json::json!({
                    "secret_plain": shared_secret,
                    "target": "https://a.target.test/v1/chat/completions",
                }),
            })
            .unwrap();
        let f2 = st
            .create_finding(&exploration::NewFinding {
                task_id: Some(task.id),
                node_id: None,
                asset_id: Some(aid),
                title: "OpenAI API Key #2".into(),
                severity: Severity::Critical,
                vuln_type: "api_key_leak".into(),
                summary: "Duplicate endpoint key".into(),
                evidence: serde_json::json!({
                    "secret_plain": shared_secret,
                    "target": "https://b.target.test/v1/models",
                }),
            })
            .unwrap();

        let req = reports_evolution::NewActionReport {
            task_id: Some(task.id),
            title: "Task Briefing".into(),
            risk_level: "critical".into(),
            asset_count: 1,
            finding_count: 2,
            asset_ids: vec![aid],
            loot_items: vec![
                reports_evolution::VerifiedLootItem {
                    finding_id: Some(f1.id),
                    kind: "api_key".into(),
                    title: "OpenAI Key".into(),
                    target: "https://a.target.test/v1/chat/completions".into(),
                    secret_plain: shared_secret.into(),
                    capability: "LLM inference".into(),
                    verify_cmd: "curl -s https://a.target.test/v1/models".into(),
                    verify_status: "verified_live".into(),
                    verify_proof: "200 OK".into(),
                    liveness: "live".into(),
                    value_tier: "P0".into(),
                    ..Default::default()
                },
                reports_evolution::VerifiedLootItem {
                    finding_id: Some(f2.id),
                    kind: "api_key".into(),
                    title: "OpenAI Key Dup".into(),
                    target: "https://b.target.test/v1/models".into(),
                    secret_plain: shared_secret.into(),
                    capability: "LLM inference".into(),
                    verify_cmd: "curl -s https://b.target.test/v1/models".into(),
                    verify_status: "verified_live".into(),
                    verify_proof: "200 OK".into(),
                    liveness: "live".into(),
                    value_tier: "P0".into(),
                    ..Default::default()
                },
            ],
            what_is_it: "API Key".into(),
            what_can_it_do: "Calls LLM".into(),
            how_to_use: "curl".into(),
            next_steps: "Rotate".into(),
            markdown: "# Initial".into(),
            generated_by: "reporter".into(),
        };

        let rpt1 = st.upsert_action_report(&req, None, Some("v1 init")).unwrap();
        assert_eq!(rpt1.scope_key, format!("task:{}", task.id));
        assert_eq!(rpt1.revision, 1);
        assert_eq!(rpt1.loot_items.len(), 1);
        assert!(rpt1.loot_items[0].source_finding_ids.contains(&f1.id));
        assert!(rpt1.loot_items[0].source_finding_ids.contains(&f2.id));
        assert!(
            rpt1.loot_items[0]
                .related_targets
                .iter()
                .any(|t| t.contains("b.target.test"))
        );

        let rpt2 = st
            .upsert_action_report(&req, None, Some("v2 refresh"))
            .unwrap();
        assert_eq!(rpt2.id, rpt1.id);
        assert_eq!(rpt2.revision, 2);
        assert_eq!(rpt2.history.len(), 1);

        // Insert a legacy duplicate row with empty scope_key and re-open Storage to trigger startup consolidation
        st.with_writer(|conn| {
            conn.execute(
                "INSERT INTO action_reports (task_id, title, risk_level, status, asset_count, finding_count, loot_items_json, scope_key, created_at, updated_at)
                 VALUES (?1, 'Legacy Dup', 'high', 'read', 1, 1, ?2, '', 100, 100)",
                rusqlite::params![
                    task.id,
                    serde_json::to_string(&req.loot_items).unwrap(),
                ],
            )?;
            Ok(())
        })
        .unwrap();
        drop(st);

        let st = Storage::open(&dir, 8, 8).unwrap();
        let reports = st
            .list_action_reports(None, None, Some(task.id), 20)
            .unwrap();
        assert_eq!(reports.len(), 1);
        let canonical_id = reports[0].id;

        let updated_finding = st
            .update_finding_intel(
                f1.id,
                &funnel::FindingIntelPatch {
                    liveness: Some(FindingLiveness::Limited),
                    value_tier: Some(ValueTier::P1),
                    quota_summary: Some("50 req/min limit; /v1/models only".into()),
                    capability_note: Some("Limited inference quota".into()),
                    verify_proof: Some("HTTP 200 /v1/models (remaining=50)".into()),
                    verify_cmd: Some("curl -s https://a.target.test/v1/models".into()),
                    related_resources: vec!["https://c.target.test/v1/embeddings".into()],
                    ..Default::default()
                },
            )
            .unwrap()
            .expect("finding updated");
        assert_eq!(updated_finding.liveness, "limited");

        let synced = st
            .sync_finding_into_action_report(
                f1.id,
                Some(canonical_id),
                Some("Chat verified limited quota"),
                None,
                None,
                None,
            )
            .unwrap()
            .expect("synced briefing");
        assert!(synced.revision > rpt2.revision);

        let fetched = st
            .get_action_report(canonical_id)
            .unwrap()
            .expect("canonical briefing exists");
        assert_eq!(fetched.loot_items.len(), 1);
        let item = &fetched.loot_items[0];
        assert_eq!(item.liveness, "limited");
        assert_eq!(item.verify_status, "limited_usable");
        assert!(item.quota_note.contains("50 req/min"));
        assert!(
            item.related_targets
                .iter()
                .any(|t| t.contains("c.target.test")),
            "expected c.target.test in related_targets: {:?}",
            item.related_targets
        );

        drop(st);
        let _ = std::fs::remove_dir_all(&dir);
    }

    #[test]
    fn historical_findings_hygiene_recovers_titles_and_rehabilitates_poisoned_rows() {
        use safeguard_core::exploration::{FindingLiveness, FindingStage, ValueTier};

        let dir = temp_dir("hist_hygiene");
        let st = Storage::open(&dir, 16, 16).unwrap();
        let task = st.create_task("HygieneTask", "Test", "", 1, &[]).unwrap();

        st.upsert_verifier(&funnel::SaveVerifierInput {
            id: "radar_vuln_information_disclosure".into(),
            name: "bogus".into(),
            domain: "web-api".into(),
            description: "bogus".into(),
            kind: "yaml".into(),
            enabled: true,
            yaml_body: "url: \"{{base_url}}/\"\nsteps.probe.status == 200".into(),
            source: "evolution#25".into(),
        })
        .unwrap();

        let (f_leg, _) = st
            .create_candidate_finding(&funnel::NewCandidateFinding {
                task_id: Some(task.id),
                node_id: None,
                asset_id: None,
                title: "Legacy Finding #1".into(),
                severity: Severity::High,
                vuln_type: "credential_exposure".into(),
                summary: "GCP Firebase Admin private key exposed。Second sentence".into(),
                evidence: serde_json::json!({}),
                domain: "cloud-iam".into(),
                stage: FindingStage::NeedsReview,
                liveness: FindingLiveness::Unverified,
                value_tier: ValueTier::P1,
                lineage: serde_json::json!({}),
            })
            .unwrap();
        st.with_writer(|conn| {
            conn.execute(
                "UPDATE findings SET report_md = '# 漏洞报告：Firebase Service Account 明文泄露', verifier_id = 'spring_actuator_env', stage = 'archived_dead', liveness = 'revoked', status = 'confirmed' WHERE id = ?1",
                rusqlite::params![f_leg.id],
            )?;
            Ok(())
        })
        .unwrap();

        let (f_rad, _) = st
            .create_candidate_finding(&funnel::NewCandidateFinding {
                task_id: Some(task.id),
                node_id: None,
                asset_id: None,
                title: "False Live Key".into(),
                severity: Severity::Medium,
                vuln_type: "information_disclosure".into(),
                summary: "Root HTTP 200".into(),
                evidence: serde_json::json!({}),
                domain: "web-api".into(),
                stage: FindingStage::NeedsReview,
                liveness: FindingLiveness::Unverified,
                value_tier: ValueTier::P2,
                lineage: serde_json::json!({}),
            })
            .unwrap();
        st.with_writer(|conn| {
            conn.execute(
                "UPDATE findings SET verifier_id = 'radar_vuln_information_disclosure', stage = 'verified', liveness = 'live', status = 'confirmed', verified_at = 12345 WHERE id = ?1",
                rusqlite::params![f_rad.id],
            )?;
            Ok(())
        })
        .unwrap();

        let (f_dead_conf, _) = st
            .create_candidate_finding(&funnel::NewCandidateFinding {
                task_id: Some(task.id),
                node_id: None,
                asset_id: None,
                title: "Dead Key With Confirmed Status".into(),
                severity: Severity::High,
                vuln_type: "api_key_leak".into(),
                summary: "Dead key".into(),
                evidence: serde_json::json!({}),
                domain: "ai-llm".into(),
                stage: FindingStage::ArchivedDead,
                liveness: FindingLiveness::Revoked,
                value_tier: ValueTier::P3,
                lineage: serde_json::json!({}),
            })
            .unwrap();
        st.with_writer(|conn| {
            conn.execute(
                "UPDATE findings SET verifier_id = 'openai_key', status = 'confirmed' WHERE id = ?1",
                rusqlite::params![f_dead_conf.id],
            )?;
            Ok(())
        })
        .unwrap();

        let stats = st.run_historical_findings_hygiene().unwrap();
        assert_eq!(stats.titles_restored, 1);
        assert_eq!(stats.radar_verifiers_removed, 1);
        assert_eq!(stats.poisoned_findings_reset, 2);
        assert_eq!(stats.status_normalized, 1);

        let updated_leg = st.get_finding(f_leg.id).unwrap().unwrap();
        assert_eq!(updated_leg.title, "Firebase Service Account 明文泄露");
        assert_eq!(updated_leg.stage, "needs_review");
        assert_eq!(updated_leg.liveness, "unverified");
        assert_eq!(updated_leg.verifier_id, "");
        assert_eq!(updated_leg.status, "open");

        let updated_dead_conf = st.get_finding(f_dead_conf.id).unwrap().unwrap();
        assert_eq!(updated_dead_conf.status, "fixed");

        let updated_rad = st.get_finding(f_rad.id).unwrap().unwrap();
        assert_eq!(updated_rad.stage, "needs_review");
        assert_eq!(updated_rad.liveness, "unverified");
        assert_eq!(updated_rad.status, "open");
        assert!(
            st.get_verifier("radar_vuln_information_disclosure")
                .unwrap()
                .is_none()
        );

        drop(st);
        let _ = std::fs::remove_dir_all(&dir);
    }
}
