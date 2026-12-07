use std::net::IpAddr;
use std::sync::Arc;

use safeguard_core::asset::{AssetInput, AssetKind, AssetProps};
use safeguard_core::exploration::Task;
use safeguard_llm::{DynProvider, LlmRequest, Message, ToolDef};
use safeguard_storage::Storage;
use safeguard_storage::assets::BatchUpsertOptions;
use serde_json::{Value, json};
use tracing::warn;

/// Round-0 Goals Decomposer:
/// 1. Heuristically extracts explicit URLs/hosts/IPs from goal + description with strict
///    minimal-scope rules (preserving full subdomain, never expanding to apex domain) and
///    seeds them into `task_scopes` + `task_assets`.
/// 2. If an LLM provider is ready, runs a focused single-turn decomposition to extract
///    self-contained `task_constraints` and discrete verifiable sub-goals.
pub async fn decompose_task_goals(
    storage: &Arc<Storage>,
    provider: Option<&DynProvider>,
    task: &Task,
) {
    let combined = format!("{}\n{}", task.goal, task.description);
    seed_minimal_scope_from_text(storage, task.id, &combined);

    let Some(prov) = provider else {
        return;
    };

    let sys = "你是渗透测试目标与约束拆解器（Round 0）。\n\
               只基于用户输入提取真实、明确的操作约束（禁止臆造，指代词如'当前目标'必须替换为具体主机/URL），\n\
               并将复合目标拆分为可验证的子目标（严禁将侦察/扫描步骤写成目标）。\n\
               仅调用 set_constraints / add_task_scope / set_goals，不调用任何执行工具。";
    let tools = vec![
        ToolDef {
            name: "set_constraints".into(),
            description: "登记明确的操作约束（allow/deny）".into(),
            parameters: json!({
                "type": "object",
                "required": ["items"],
                "properties": {
                    "items": {
                        "type": "array",
                        "items": {
                            "type": "object",
                            "required": ["kind", "text"],
                            "properties": {
                                "kind": { "type": "string", "enum": ["allow", "deny"] },
                                "text": { "type": "string" }
                            }
                        }
                    }
                }
            }),
        },
        ToolDef {
            name: "add_task_scope".into(),
            description: "登记最小范围原则的测试资产范围".into(),
            parameters: json!({
                "type": "object",
                "required": ["kind", "value"],
                "properties": {
                    "kind": { "type": "string", "enum": ["subdomain", "root_domain", "ip", "cidr"] },
                    "value": { "type": "string" }
                }
            }),
        },
        ToolDef {
            name: "set_goals".into(),
            description: "拆分或补充可核验子目标".into(),
            parameters: json!({
                "type": "object",
                "required": ["goals"],
                "properties": {
                    "goals": {
                        "type": "array",
                        "items": {
                            "type": "object",
                            "required": ["summary"],
                            "properties": {
                                "summary": { "type": "string" },
                                "vulnclass": { "type": "string" }
                            }
                        }
                    }
                }
            }),
        },
    ];

    let req = LlmRequest {
        system: sys.into(),
        messages: vec![Message::user(format!(
            "任务标题: {}\n任务目标: {}\n任务说明: {}",
            task.title, task.goal, task.description
        ))],
        tools,
        max_tokens: Some(1024),
        session_id: Some(format!("task-{}-goals", task.id)),
    };

    let Ok(resp) = prov.complete(&req).await else {
        warn!(task_id = task.id, "round-0 goal decomposition LLM call failed; keeping heuristic scope");
        return;
    };

    for (_, name, input) in resp.message.tool_uses() {
        match name {
            "set_constraints" => apply_constraints(storage, task.id, input),
            "add_task_scope" => apply_scope(storage, task.id, input),
            "set_goals" => apply_subgoals(storage, task.id, input),
            _ => {}
        }
    }
}

fn apply_constraints(storage: &Storage, task_id: i64, input: &Value) {
    if let Some(arr) = input.get("items").and_then(|v| v.as_array()) {
        for item in arr {
            let kind = item.get("kind").and_then(|v| v.as_str()).unwrap_or("deny");
            if let Some(text) = item.get("text").and_then(|v| v.as_str())
                && !text.trim().is_empty()
            {
                let _ = storage.add_task_constraint(task_id, kind, text);
            }
        }
    }
}

fn apply_scope(storage: &Storage, task_id: i64, input: &Value) {
    let kind = input.get("kind").and_then(|v| v.as_str()).unwrap_or("subdomain");
    if let Some(val) = input.get("value").and_then(|v| v.as_str()) {
        let _ = storage.add_task_scope(task_id, kind, val);
    }
}

fn apply_subgoals(storage: &Storage, task_id: i64, input: &Value) {
    let Some(arr) = input.get("goals").and_then(|v| v.as_array()) else {
        return;
    };
    let existing = storage.list_goals(task_id).unwrap_or_default();
    for item in arr {
        let Some(summary) = item.get("summary").and_then(|v| v.as_str()) else {
            continue;
        };
        let norm = summary.trim().to_ascii_lowercase();
        if norm.is_empty()
            || existing
                .iter()
                .any(|g| g.summary.trim().to_ascii_lowercase() == norm)
        {
            continue;
        }
        let vc = item.get("vulnclass").and_then(|v| v.as_str()).unwrap_or("");
        let _ = storage.add_task_goal(task_id, summary, vc, false);
    }
}

/// Extract explicit URLs/IPs/hostnames from text using minimal-scope rules.
pub fn seed_minimal_scope_from_text(storage: &Storage, task_id: i64, text: &str) {
    let mut assets = Vec::new();
    for raw_tok in text.split(|c: char| c.is_whitespace() || matches!(c, ',' | ';' | '"' | '\'' | '(' | ')' | '[' | ']')) {
        let tok = raw_tok.trim_end_matches(['.', '。', '，']);
        if tok.starts_with("http://") || tok.starts_with("https://") {
            if let Ok(u) = reqwest::Url::parse(tok)
                && let Some(host) = u.host_str()
            {
                let h = host.to_ascii_lowercase();
                let scope_kind = if h.parse::<IpAddr>().is_ok() { "ip" } else { "subdomain" };
                let _ = storage.add_task_scope(task_id, scope_kind, &h);
                assets.push(AssetInput {
                    kind: AssetKind::Service,
                    host: tok.to_string(),
                    ip: String::new(),
                    port: u.port_or_known_default().unwrap_or(80),
                    proto_or_method: u.scheme().to_string(),
                    path: u.path().to_string(),
                    status_code: 0,
                    title: String::new(),
                    company_id: None,
                    props: AssetProps::default(),
                    ..Default::default()
                });
            }
        } else if let Ok(ip) = tok.parse::<IpAddr>() {
            let ip_s = ip.to_string();
            let _ = storage.add_task_scope(task_id, "ip", &ip_s);
            assets.push(AssetInput {
                kind: AssetKind::Ip,
                host: String::new(),
                ip: ip_s,
                port: 0,
                proto_or_method: String::new(),
                path: String::new(),
                status_code: 0,
                title: String::new(),
                company_id: None,
                props: AssetProps::default(),
                ..Default::default()
            });
        }
    }
    if !assets.is_empty() {
        let _ = storage.upsert_assets_batch(
            &assets,
            &BatchUpsertOptions {
                task_id: Some(task_id),
                link_parents: true,
                ..Default::default()
            },
        );
    }
}
