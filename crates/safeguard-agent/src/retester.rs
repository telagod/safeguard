use std::sync::Arc;
use std::time::Duration;

use safeguard_core::exploration::Finding;
use safeguard_guard::GuardEngine;
use safeguard_llm::{DynProvider, ToolDef};
use safeguard_storage::Storage;
use safeguard_storage::exploration::FindingRetest;
use serde_json::{Value, json};
use tokio::sync::{Notify, watch};

use crate::process::ProcessSupervisor;
use crate::runner::{RunOptions, run_agent_loop};
use crate::tools::{RunCounters, ToolContext};

pub fn retest_tool_defs() -> Vec<ToolDef> {
    vec![
        ToolDef {
            name: "Bash".into(),
            description: "执行无害验证命令复测目标漏洞是否仍可复现。".into(),
            parameters: json!({
                "type": "object",
                "required": ["command"],
                "properties": { "command": { "type": "string" } }
            }),
        },
        ToolDef {
            name: "web_fetch".into(),
            description: "发送 HTTP/HTTPS 请求验证修复结果。".into(),
            parameters: json!({
                "type": "object",
                "required": ["url"],
                "properties": { "url": { "type": "string" }, "method": { "type": "string" } }
            }),
        },
        ToolDef {
            name: "submit_retest_verdict".into(),
            description: "提交漏洞复测最终结论（reproducible / fixed / inconclusive）。".into(),
            parameters: json!({
                "type": "object",
                "required": ["verdict", "summary"],
                "properties": {
                    "verdict": { "type": "string", "enum": ["reproducible", "fixed", "inconclusive"] },
                    "summary": { "type": "string" },
                    "evidence": { "type": "object" }
                }
            }),
        },
    ]
}

#[allow(clippy::too_many_arguments)]
pub async fn run_finding_retest(
    storage: Arc<Storage>,
    guard: Arc<GuardEngine>,
    processes: Arc<ProcessSupervisor>,
    http_client: reqwest::Client,
    provider: DynProvider,
    finding: Finding,
    note: String,
    proxy_addr: Option<String>,
    ca_pem_path: Option<std::path::PathBuf>,
    skill_dir: std::path::PathBuf,
) -> Result<FindingRetest, String> {
    let retest = storage
        .create_finding_retest(finding.id, &note)
        .map_err(|e| e.to_string())?;

    let system = "你是 Safeguard 独立漏洞复测专家（Retester）。\n\
                  请针对给定漏洞与修复说明进行真实、无害的复现验证；\n\
                  验证完成后务必调用 submit_retest_verdict 提交 verdict（reproducible | fixed | inconclusive）及简短证据。";
    let prompt = format!(
        "漏洞 #{}: {} (severity={}, type={})\n原摘要: {}\n原证据: {}\n修复备注: {}",
        finding.id,
        finding.title,
        finding.severity.as_str(),
        finding.vuln_type,
        finding.summary,
        finding.evidence,
        note
    );

    let task_id = finding.task_id.unwrap_or(0);
    let shells = Arc::new(crate::shell::ShellManager::with_processes(processes.clone()));
    let (_c_tx, c_rx) = watch::channel(false);
    let ctx = Arc::new(ToolContext {
        storage: storage.clone(),
        guard,
        shells: shells.clone(),
        processes,
        http_client,
        task_id,
        owner_node_id: finding.node_id,
        worker_name: format!("retester-{}", retest.id),
        data_dir: std::env::temp_dir().join("safeguard-retest"),
        proxy_addr,
        ca_pem_path,
        skill_dir,
        todolist: Arc::new(std::sync::Mutex::new(Vec::new())),
        planner_wake: Arc::new(Notify::new()),
        enrich_tx: None,
        events: None,
        counters: std::sync::Mutex::new(RunCounters::default()),
        retest_id: Some(retest.id),
        engine_ctrl: None,
        read_cache: None,
        token_opt: None,
        token_stats: None,
        cancel_rx: c_rx.clone(),
    });

    let res = run_agent_loop(
        provider,
        system.to_string(),
        prompt,
        retest_tool_defs(),
        ctx,
        RunOptions {
            max_turns: 8,
            timeout: Duration::from_secs(120),
            session_id: format!("retest-{}", retest.id),
            ..Default::default()
        },
        None,
        c_rx,
    )
    .await;
    shells.close_all().await;

    let updated = storage
        .list_finding_retests(finding.id)
        .map_err(|e| e.to_string())?
        .into_iter()
        .find(|r| r.id == retest.id);

    match (res, updated) {
        (Ok(_), Some(r)) if r.status == "completed" => Ok(r),
        (Ok(rep), _) => storage
            .complete_finding_retest(
                retest.id,
                "completed",
                "inconclusive",
                &rep.final_text,
                &Value::Null,
            )
            .map_err(|e| e.to_string())?
            .ok_or_else(|| "retest missing".into()),
        (Err(e), _) => storage
            .complete_finding_retest(retest.id, "failed", "inconclusive", &e.to_string(), &Value::Null)
            .map_err(|er| er.to_string())?
            .ok_or_else(|| "retest missing".into()),
    }
}
