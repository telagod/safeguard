pub mod builtins;
pub mod crypto_primitives;
pub mod dispatcher;
pub mod gate1;
pub mod yaml_engine;

pub use builtins::{
    BUILTIN_RUST_VERIFIERS, EMBEDDED_YAML_PACKS, load_enabled_yaml_verifiers,
    seed_builtin_verifiers,
};
pub use dispatcher::{DeepRetestRequest, VerificationDispatcher, VerificationJob};
pub use gate1::{
    CandidateContext, Gate1Decision, evaluate_gate1, extract_candidate_context,
    infer_finding_domain, initial_tier_from_severity, is_placeholder_secret, shannon_entropy,
};
pub use yaml_engine::{
    VerificationOutcome, YamlClassifyRule, YamlExtractRule, YamlMatcher, YamlProbeStep,
    YamlVerifierSpec, parse_and_validate_yaml_verifier, run_yaml_verifier,
};

#[cfg(test)]
mod tests {
    use super::*;
    use safeguard_core::asset::{AssetInput, AssetKind};
    use safeguard_core::exploration::{
        FindingLiveness, FindingStage, Severity, TaskStatus, ValueTier,
    };
    use safeguard_storage::Storage;
    use safeguard_storage::assets::BatchUpsertOptions;
    use safeguard_storage::funnel::NewCandidateFinding;
    use std::sync::Arc;
    use std::time::{SystemTime, UNIX_EPOCH};
    use tokio::io::{AsyncReadExt, AsyncWriteExt};
    use tokio::net::TcpListener;

    fn temp_dir(tag: &str) -> std::path::PathBuf {
        let nanos = SystemTime::now()
            .duration_since(UNIX_EPOCH)
            .unwrap()
            .as_nanos();
        let dir = std::env::temp_dir().join(format!("safeguard_verif_{tag}_{nanos}"));
        let _ = std::fs::remove_dir_all(&dir);
        dir
    }

    #[test]
    fn all_embedded_yaml_packs_parse_and_validate() {
        for (key, yaml) in EMBEDDED_YAML_PACKS {
            let spec = parse_and_validate_yaml_verifier(yaml)
                .unwrap_or_else(|e| panic!("embedded YAML pack '{key}' invalid: {e}"));
            assert_eq!(spec.id, *key);
            assert!(!spec.steps.is_empty());
            assert!(!spec.classify.is_empty());
        }
    }

    #[tokio::test]
    async fn end_to_end_stage2_yaml_and_deepseek_valuation_and_asset_feedback() {
        let dir = temp_dir("e2e");
        let st = Arc::new(Storage::open(&dir, 16, 16).unwrap());

        // Start a tiny local HTTP mock server implementing DeepSeek /user/balance & LiteLLM /key/info
        let listener = TcpListener::bind("127.0.0.1:0").await.unwrap();
        let addr = listener.local_addr().unwrap();
        tokio::spawn(async move {
            loop {
                let Ok((mut sock, _)) = listener.accept().await else {
                    break;
                };
                tokio::spawn(async move {
                    let mut buf = vec![0u8; 4096];
                    let n = sock.read(&mut buf).await.unwrap_or(0);
                    let req = String::from_utf8_lossy(&buf[..n]);
                    let (status_line, body) = if req.contains("GET /user/balance") {
                        if req.contains("Bearer sk-valid-deepseek-9K2mX8pQ4rT7vW1zA6bC") {
                            ("200 OK", r#"{"is_available":true,"balance_infos":[{"currency":"CNY","total_balance":"288.50"}]}"#)
                        } else {
                            ("200 OK", r#"{"is_available":false,"balance_infos":[{"currency":"CNY","total_balance":"0.00"}]}"#)
                        }
                    } else if req.contains("GET /key/info") {
                        ("200 OK", r#"{"info":{"max_budget":150,"spend":12,"key_alias":"ops"}}"#)
                    } else if req.contains("GET /v1/models") {
                        ("200 OK", r#"{"data":[{"id":"gpt-4o-mini"}]}"#)
                    } else {
                        ("404 Not Found", "")
                    };
                    let resp = format!(
                        "HTTP/1.1 {status_line}\r\nContent-Type: application/json\r\nContent-Length: {}\r\nConnection: close\r\n\r\n{body}",
                        body.len()
                    );
                    let _ = sock.write_all(resp.as_bytes()).await;
                });
            }
        });

        let dispatcher =
            VerificationDispatcher::spawn_with_opts(Arc::clone(&st), None, None, true);
        let a_rep = st
            .upsert_assets_batch(
                &[AssetInput {
                    kind: AssetKind::Service,
                    host: "127.0.0.1".into(),
                    port: addr.port(),
                    proto_or_method: "http".into(),
                    status_code: 200,
                    title: "Mock Gateway".into(),
                    ..Default::default()
                }],
                &BatchUpsertOptions::default(),
            )
            .unwrap();
        let asset_id = a_rep.asset_ids[0];
        let task = st.create_task("VerifyTest", "Test keys", "", 2, &[]).unwrap();

        // 1. Live DeepSeek key with 288.50 CNY -> P0 live + asset upgraded to P0 + proof_traffic_id captured!
        let (f1, _) = st
            .create_candidate_finding(&NewCandidateFinding {
                task_id: Some(task.id),
                node_id: None,
                asset_id: Some(asset_id),
                title: "DeepSeek API Key Exposed".into(),
                severity: Severity::High,
                vuln_type: "api_key_leak".into(),
                summary: "Found DeepSeek key in bundle.js".into(),
                evidence: serde_json::json!({
                    "secret": "sk-valid-deepseek-9K2mX8pQ4rT7vW1zA6bC",
                    "base_url": format!("http://127.0.0.1:{}", addr.port()),
                }),
                domain: "ai-llm".into(),
                stage: FindingStage::Candidate,
                liveness: FindingLiveness::Unverified,
                value_tier: ValueTier::P2,
                lineage: serde_json::json!({"source_kind": "js"}),
            })
            .unwrap();

        let (v1, out1) = dispatcher.verify_finding_now(f1.id, None).await.unwrap();
        assert_eq!(out1.verifier_id, "deepseek_key");
        assert_eq!(out1.liveness, FindingLiveness::Live);
        assert_eq!(out1.value_tier, ValueTier::P0);
        assert!(v1.proof_traffic_id.is_some());
        assert_eq!(v1.stage, "verified");
        assert_eq!(v1.valuation["total_balance"], 288.5);
        let asset = st.get_asset(asset_id).unwrap().unwrap();
        assert_eq!(asset.verified_tier, "P0");
        assert_eq!(asset.live_findings_count, 1);

        // 2. Zero-balance DeepSeek key -> archived_dead + P3
        let (f2, _) = st
            .create_candidate_finding(&NewCandidateFinding {
                task_id: Some(task.id),
                node_id: None,
                asset_id: Some(asset_id),
                title: "DeepSeek Exhausted Key".into(),
                severity: Severity::High,
                vuln_type: "api_key_leak".into(),
                summary: "Zero balance deepseek key".into(),
                evidence: serde_json::json!({
                    "secret": "sk-empty-deepseek-7X9qP2mL5nK8vB3cD4fG",
                    "base_url": format!("http://127.0.0.1:{}", addr.port()),
                }),
                domain: "ai-llm".into(),
                stage: FindingStage::Candidate,
                liveness: FindingLiveness::Unverified,
                value_tier: ValueTier::P2,
                lineage: serde_json::json!({}),
            })
            .unwrap();
        let (v2, out2) = dispatcher.verify_finding_now(f2.id, None).await.unwrap();
        assert_eq!(out2.liveness, FindingLiveness::Exhausted);
        assert_eq!(out2.value_tier, ValueTier::P3);
        assert_eq!(v2.stage, "archived_dead");

        // 3. Declarative YAML verifier (`litellm_proxy_key`) -> P0 live with max_budget=150
        let (f3, _) = st
            .create_candidate_finding(&NewCandidateFinding {
                task_id: Some(task.id),
                node_id: None,
                asset_id: Some(asset_id),
                title: "LiteLLM Proxy Key".into(),
                severity: Severity::High,
                vuln_type: "api_key_leak".into(),
                summary: "LiteLLM proxy gateway key found".into(),
                evidence: serde_json::json!({
                    "secret": "sk-proxy-9A8b7C6d5E4f3G2h1J0kLmNoPq",
                    "base_url": format!("http://127.0.0.1:{}", addr.port()),
                }),
                domain: "ai-llm".into(),
                stage: FindingStage::Candidate,
                liveness: FindingLiveness::Unverified,
                value_tier: ValueTier::P2,
                lineage: serde_json::json!({}),
            })
            .unwrap();
        let (v3, out3) = dispatcher.verify_finding_now(f3.id, None).await.unwrap();
        assert_eq!(out3.verifier_id, "litellm_proxy_key");
        assert_eq!(out3.liveness, FindingLiveness::Live);
        assert_eq!(out3.value_tier, ValueTier::P0);
        assert_eq!(v3.stage, "verified");

        // 4. Placeholder secret rejected by Gate 1 in <1ms
        let (f4, _) = st
            .create_candidate_finding(&NewCandidateFinding {
                task_id: Some(task.id),
                node_id: None,
                asset_id: Some(asset_id),
                title: "OpenAI Key".into(),
                severity: Severity::High,
                vuln_type: "api_key_leak".into(),
                summary: "Found placeholder".into(),
                evidence: serde_json::json!({"secret": "sk-proj-your_api_key_here"}),
                domain: "ai-llm".into(),
                stage: FindingStage::Candidate,
                liveness: FindingLiveness::Unverified,
                value_tier: ValueTier::P2,
                lineage: serde_json::json!({}),
            })
            .unwrap();
        let (v4, out4) = dispatcher.verify_finding_now(f4.id, None).await.unwrap();
        assert_eq!(out4.verifier_id, "gate1:placeholder_secret");
        assert_eq!(v4.stage, "archived_dead");
        assert_eq!(v4.status, "false_positive");

        drop(dispatcher);
        drop(st);
        let _ = std::fs::remove_dir_all(&dir);
    }

    #[tokio::test]
    async fn verify_finding_with_opts_and_paused_task_skip_deep_handoff() {
        let dir = temp_dir("deep_handoff_gate");
        let st = Arc::new(Storage::open(&dir, 8, 8).unwrap());
        let (deep_tx, mut deep_rx) = tokio::sync::mpsc::channel(8);
        let dispatcher =
            VerificationDispatcher::spawn_with_opts(Arc::clone(&st), None, Some(deep_tx), true);

        let t_running = st.create_task("RunningTask", "g", "", 1, &[]).unwrap();
        st.update_task_status(t_running.id, TaskStatus::Running).unwrap();
        let t_paused = st.create_task("PausedTask", "g", "", 1, &[]).unwrap();
        st.update_task_status(t_paused.id, TaskStatus::Paused).unwrap();

        let (f_run, _) = st
            .create_candidate_finding(&NewCandidateFinding {
                task_id: Some(t_running.id),
                node_id: None,
                asset_id: None,
                title: "Custom Unknown Vuln on 93.184.216.34:59999".into(),
                severity: Severity::High,
                vuln_type: "custom_unknown_xyz".into(),
                summary: "Unmatched service on 93.184.216.34:59999".into(),
                evidence: serde_json::json!({"host": "93.184.216.34", "port": 59999}),
                domain: "general".into(),
                stage: FindingStage::Candidate,
                liveness: FindingLiveness::Unverified,
                value_tier: ValueTier::P2,
                lineage: serde_json::json!({}),
            })
            .unwrap();
        let (f_paused, _) = st
            .create_candidate_finding(&NewCandidateFinding {
                task_id: Some(t_paused.id),
                node_id: None,
                asset_id: None,
                title: "Paused Unknown Vuln on 93.184.216.34:59998".into(),
                severity: Severity::High,
                vuln_type: "custom_unknown_xyz".into(),
                summary: "Paused service on 93.184.216.34:59998".into(),
                evidence: serde_json::json!({"host": "93.184.216.34", "port": 59998}),
                domain: "general".into(),
                stage: FindingStage::Candidate,
                liveness: FindingLiveness::Unverified,
                value_tier: ValueTier::P2,
                lineage: serde_json::json!({}),
            })
            .unwrap();

        // 1. Disabling allow_deep_handoff prevents handoff even on a Running task.
        dispatcher
            .verify_finding_with_opts(f_run.id, None, false)
            .await
            .unwrap();
        assert!(deep_rx.try_recv().is_err());

        // 2. Enabling allow_deep_handoff on a Paused task still skips deep handoff.
        dispatcher
            .verify_finding_with_opts(f_paused.id, None, true)
            .await
            .unwrap();
        assert!(deep_rx.try_recv().is_err());

        // 3. Enabling allow_deep_handoff on a Running task enqueues deep handoff.
        dispatcher
            .verify_finding_with_opts(f_run.id, None, true)
            .await
            .unwrap();
        let req = deep_rx.try_recv().unwrap();
        assert_eq!(req.finding_id, f_run.id);

        drop(dispatcher);
        drop(st);
        let _ = std::fs::remove_dir_all(&dir);
    }
}
