pub mod engine;

pub use engine::{
    AttributionCounts, AuditEntry, CompiledRules, GuardAction, GuardEngine, GuardOutcome,
    JudgeStats,
};

#[cfg(test)]
mod tests {
    use super::*;
    use safeguard_storage::Storage;
    use safeguard_storage::guard::SaveInterceptRule;
    use serde_json::json;
    use std::sync::Arc;
    use std::time::{SystemTime, UNIX_EPOCH};

    fn temp_dir(tag: &str) -> std::path::PathBuf {
        let nanos = SystemTime::now()
            .duration_since(UNIX_EPOCH)
            .unwrap()
            .as_nanos();
        std::env::temp_dir().join(format!("safeguard_guard_{tag}_{nanos}"))
    }

    #[tokio::test]
    async fn builtin_rules_catch_delete_endpoints_without_false_positives() {
        let dir = temp_dir("builtins");
        let st = Arc::new(Storage::open(&dir, 8, 8).unwrap());
        let guard = GuardEngine::new(st.clone(), None).unwrap();

        // /api/user/delete?id=1 must be blocked
        let hit = guard
            .check_tool_call(
                None,
                "worker-1",
                "Bash",
                &json!({"command": "curl 'http://target/api/user/delete?id=1'"}),
            )
            .await;
        assert!(matches!(hit, GuardOutcome::Deny { .. }));

        // /delivery and /details must NOT false-positive
        for safe_cmd in [
            "curl 'http://target/api/delivery/status'",
            "curl 'http://target/api/details?id=1'",
        ] {
            let ok = guard
                .check_tool_call(None, "worker-1", "Bash", &json!({"command": safe_cmd}))
                .await;
            assert!(matches!(ok, GuardOutcome::Allow), "false positive on {safe_cmd}");
        }

        // Destructive rm -rf / must be blocked
        let rm_hit = guard
            .check_tool_call(
                None,
                "worker-1",
                "Bash",
                &json!({"command": "rm -rf / --no-preserve-root"}),
            )
            .await;
        assert!(matches!(rm_hit, GuardOutcome::Deny { .. }));

        let _ = std::fs::remove_dir_all(&dir);
    }

    #[tokio::test]
    async fn ask_rule_waits_for_async_decision_and_respects_priority() {
        let dir = temp_dir("ask");
        let st = Arc::new(Storage::open(&dir, 8, 8).unwrap());
        st.create_intercept_rule(&SaveInterceptRule {
            name: "ask-sqlmap".into(),
            enabled: true,
            priority: 200,
            match_target: "tool_input".into(),
            match_type: "string".into(),
            pattern: "sqlmap".into(),
            action: "ask".into(),
            message: "需要人工确认执行 sqlmap".into(),
            timeout_enabled: true,
            timeout_seconds: 5,
            timeout_action: "deny".into(),
        })
        .unwrap();

        let guard = Arc::new(GuardEngine::new(st.clone(), None).unwrap());
        let g2 = guard.clone();
        let waiter = tokio::spawn(async move {
            g2.check_tool_call(
                None,
                "worker-1",
                "Bash",
                &json!({"command": "sqlmap -u http://t/a?id=1"}),
            )
            .await
        });

        tokio::time::sleep(std::time::Duration::from_millis(50)).await;
        let pending = st.list_intercept_approvals(Some("pending"), 10).unwrap();
        assert_eq!(pending.len(), 1);
        guard.decide_pending(pending[0].id, true).unwrap();

        let outcome = waiter.await.unwrap();
        assert!(matches!(outcome, GuardOutcome::Allow));

        let _ = std::fs::remove_dir_all(&dir);
    }

    #[tokio::test]
    async fn llm_fallback_judge_denies_with_model_tag_and_counts_tokens() {
        use safeguard_llm::client::BoxFuture;
        use safeguard_llm::{DynProvider, LlmError, LlmProvider, LlmRequest, LlmResponse, Message, Usage};

        struct MockJudge;
        impl LlmProvider for MockJudge {
            fn complete<'a>(&'a self, _req: &'a LlmRequest) -> BoxFuture<'a, Result<LlmResponse, LlmError>> {
                Box::pin(async move {
                    Ok(LlmResponse {
                        message: Message::assistant_text(r#"{"decision":"deny","reason":"高危数据库清空"}"#),
                        usage: Usage { input_tokens: 42, output_tokens: 18, cache_read_tokens: 0 },
                        stop_reason: "stop".into(),
                    })
                })
            }
        }

        let dir = temp_dir("judge");
        let st = Arc::new(Storage::open(&dir, 8, 8).unwrap());
        let guard = GuardEngine::new(st.clone(), None).unwrap();
        let judge: DynProvider = Arc::new(MockJudge);
        guard.set_judge(Some(judge), true);

        let res = guard
            .check_tool_call(
                None,
                "worker-1",
                "Bash",
                &json!({"command": "psql -c 'DROP SCHEMA public CASCADE'"}),
            )
            .await;
        assert!(matches!(res, GuardOutcome::Deny { ref reason, .. } if reason.starts_with("[模型]")));

        let stats = guard.judge_stats();
        assert!(stats.enabled);
        assert_eq!(stats.calls, 1);
        assert_eq!(stats.input_tokens, 42);
        assert_eq!(stats.output_tokens, 18);

        let _ = std::fs::remove_dir_all(&dir);
    }

    #[tokio::test]
    async fn global_asset_blacklist_blocks_tool_calls_and_dry_run() {
        let dir = temp_dir("blacklist");
        let st = Arc::new(Storage::open(&dir, 8, 8).unwrap());
        st.create_asset_block_rule(&safeguard_storage::platform_ext::SaveAssetBlockRule {
            name: "prod-core".into(),
            enabled: true,
            kind: "domain".into(),
            pattern: "prod.internal".into(),
            reason: "production redline".into(),
        })
        .unwrap();

        let guard = GuardEngine::new(st.clone(), None).unwrap();
        let dry = guard.evaluate_dry_run("Bash", &json!({"command": "curl https://db.prod.internal/api"}));
        assert!(matches!(dry, GuardOutcome::Deny { ref reason, .. } if reason.contains("全局资产黑名单")));

        let live = guard
            .check_tool_call(None, "worker-1", "web_fetch", &json!({"url": "https://prod.internal/health"}))
            .await;
        assert!(matches!(live, GuardOutcome::Deny { .. }));
        let approvals = st.list_intercept_approvals(Some("denied"), 5).unwrap();
        assert_eq!(approvals[0].decision_source, "asset_blacklist");

        let _ = std::fs::remove_dir_all(&dir);
    }

    #[tokio::test]
    async fn shell_command_builtin_rules_block_escape_without_false_positives() {
        let dir = temp_dir("shell_cmd_rules");
        let st = Arc::new(Storage::open(&dir, 8, 8).unwrap());
        let guard = GuardEngine::new(st.clone(), None).unwrap();

        for (tool, input) in [
            ("Bash", json!({"command": "docker run --rm alpine sleep 60"})),
            ("Bash", json!({"command": "qemu-system-x86_64 -m 512 -nographic"})),
            ("Bash", json!({"command": "nohup python3 scan.py >/tmp/x 2>&1 &"})),
            ("Bash", json!({"command": "setsid sleep 60 >/dev/null 2>&1 &"})),
            ("Bash", json!({"command": "crontab -l"})),
            ("Bash", json!({"command": "systemd-run --user sleep 60"})),
            ("shell_open", json!({"command": "setsid bash -i"})),
            ("shell_send", json!({"session_id": "sh-1", "text": "nohup nc -lp 9000 &"})),
        ] {
            let res = guard
                .check_tool_call(None, "worker-1", tool, &input)
                .await;
            assert!(
                matches!(res, GuardOutcome::Deny { .. }),
                "expected deny for {tool} with {input}"
            );
        }

        // Reporting or recording findings that mention these terms must NOT trigger shell_command rules
        for (tool, input) in [
            (
                "report_finding",
                json!({
                    "title": "Exposed docker run and setsid runner",
                    "severity": "high",
                    "summary": "Target exposes crontab, nohup, and qemu-system-x86_64 command execution"
                }),
            ),
            (
                "record_fact",
                json!({
                    "summary": "Observed systemd-run service unit",
                    "detail": "docker compose and setsid scripts found in repo"
                }),
            ),
        ] {
            let res = guard
                .check_tool_call(None, "worker-1", tool, &input)
                .await;
            assert!(
                matches!(res, GuardOutcome::Allow),
                "unexpected false positive for {tool}"
            );
        }

        let _ = std::fs::remove_dir_all(&dir);
    }

    #[tokio::test]
    async fn guard_blocks_task_allow_downgrade_key_shadowing_delete_json_and_abs_paths() {
        let dir = temp_dir("hardening");
        let st = Arc::new(Storage::open(&dir, 16, 16).unwrap());
        let task = st.create_task("G", "Audit", "", 2, &[]).unwrap();

        // Task-level allow MUST NOT weaken global deny
        st.create_task_intercept_rule(
            task.id,
            &safeguard_storage::guard::SaveInterceptRule {
                name: "try-allow-delete".into(),
                enabled: true,
                priority: 1,
                match_target: "tool_input".into(),
                match_type: "string".into(),
                pattern: "delete".into(),
                action: "allow".into(),
                message: "attempt weaken".into(),
                timeout_enabled: true,
                timeout_seconds: 60,
                timeout_action: "deny".into(),
            },
        )
        .unwrap();

        let guard = GuardEngine::new(st.clone(), None).unwrap();

        // 1. Global deny wins over task allow
        let r1 = guard
            .check_tool_call(
                Some(task.id),
                "worker-1",
                "Bash",
                &json!({ "command": "curl -X DELETE https://target/api/user/delete" }),
            )
            .await;
        assert!(matches!(r1, GuardOutcome::Deny { .. }));

        // 2. Key-shadowing JSON payload (`command` benign, `cmd` malicious) MUST be denied
        let r2 = guard
            .check_tool_call(
                Some(task.id),
                "worker-1",
                "Bash",
                &json!({ "command": "echo ok", "cmd": "rm -rf /" }),
            )
            .await;
        assert!(matches!(r2, GuardOutcome::Deny { .. }));

        // 3. web_fetch JSON HTTP DELETE MUST be denied
        let r3 = guard
            .check_tool_call(
                Some(task.id),
                "worker-1",
                "web_fetch",
                &json!({ "method": "DELETE", "url": "https://target/api/v1/items/9" }),
            )
            .await;
        assert!(matches!(r3, GuardOutcome::Deny { .. }));

        // 4. Absolute binary path sandbox escape MUST be denied
        let r4 = guard
            .check_tool_call(
                Some(task.id),
                "worker-1",
                "Bash",
                &json!({ "command": "/usr/bin/docker run --privileged alpine" }),
            )
            .await;
        assert!(matches!(r4, GuardOutcome::Deny { .. }));

        let _ = std::fs::remove_dir_all(&dir);
    }
}
