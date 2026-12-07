use std::sync::Arc;

use safeguard_core::text::truncate_utf8;
use safeguard_llm::{DynProvider, LlmRequest, Message};
use safeguard_storage::Storage;

/// Read-only analytical Q&A over a task's current exploration graph, findings, and activity.
/// Never mutates the graph or blocks active Planner/Worker loops.
pub async fn ask_side_question(
    storage: &Arc<Storage>,
    provider: &DynProvider,
    task_id: i64,
    question: &str,
) -> Result<String, String> {
    let q = question.trim();
    if q.is_empty() {
        return Err("question is empty".into());
    }
    let ov = storage
        .graph_overview(task_id)
        .map_err(|e| e.to_string())?;
    let findings = storage
        .list_findings(Some(task_id), 20)
        .map_err(|e| e.to_string())?;
    let activity = storage
        .list_activity(task_id, 20)
        .map_err(|e| e.to_string())?;

    let context_json = serde_json::json!({
        "task": ov.task,
        "coverage": ov.coverage,
        "goals": ov.goals.iter().map(|g| (&g.id, &g.state, &g.summary)).collect::<Vec<_>>(),
        "intents_count": ov.intents.len(),
        "facts": ov.facts.iter().rev().take(15).map(|f| (&f.id, &f.summary)).collect::<Vec<_>>(),
        "findings": findings.iter().map(|f| (&f.id, f.severity.as_str(), &f.title, &f.status)).collect::<Vec<_>>(),
        "recent_activity": activity.iter().map(|a| (&a.worker, &a.tool, &a.summary)).collect::<Vec<_>>(),
    })
    .to_string();
    let bounded_ctx = truncate_utf8(&context_json, 24_000);

    let req = LlmRequest {
        system: "你是 Safeguard 旁路只读分析助手。只依据提供的任务态势回答用户问题，简明准确，不臆造未发生的结果。".into(),
        messages: vec![Message::user(format!("## 任务态势快照\n{bounded_ctx}\n\n## 用户问题\n{q}"))],
        tools: vec![],
        max_tokens: Some(1024),
        session_id: Some(format!("sideq-t{task_id}")),
    };
    let resp = provider.complete(&req).await.map_err(|e| e.to_string())?;
    Ok(resp.message.text())
}
