use std::sync::Arc;

use safeguard_core::exploration::{EdgeRel, NodeKind, TaskStatus};
use safeguard_llm::{DynProvider, LlmRequest, Message};
use safeguard_storage::Storage;

/// Generate and persist a structured Markdown vulnerability report for `finding_id`.
/// Uses the LLM provider when configured, or falls back to a deterministic lineage template.
pub async fn generate_finding_report(
    storage: &Arc<Storage>,
    provider: Option<&DynProvider>,
    finding_id: i64,
) -> Result<String, String> {
    let lineage = storage
        .finding_lineage(finding_id)
        .map_err(|e| e.to_string())?
        .ok_or_else(|| format!("finding {finding_id} not found"))?;
    let f = &lineage.finding;

    let report = if let Some(prov) = provider {
        let sys = "你是资深实战安全分析师，负责把单条战果整理成一份【极简、直击重点、说人话】的 Markdown 战果报告。\n\
                   铁律：\n\
                   1. 只写关键结论，绝不写排查过程！严禁出现时间戳流水账、intent 编号、\"此前未验\"、\"验证控制在 ≤1 次\"、\"本次调用 GET 返回 HTTP 200\"、\"首次入库\" 等内部操作过程废话。\n\
                   2. 凭据/Token/Key/目标 URL 必须保持原始完整明文，严禁打码或截断，严禁捏造未提供的数据。\n\
                   3. 严格按以下 4 个小节输出，语言克制直接，全文不超过 350 字（不含命令块）：\n\
                      ## 结论\n（1-2 句人话说清是什么战果、位于哪个目标、当前是否有效）\n\
                      ## 关键战果与权限\n（用短列表给出核心凭据/账号/余额/权限/影响面）\n\
                      ## 复现命令\n（仅给出 1 条可直接复制执行的最小验证命令）\n\
                      ## 处置建议\n（1-3 条直接可执行的修复动作）";
        let prompt = format!(
            "战果 #{}: {} [严重度: {} | 活体: {} | 等级: {} | 领域: {}]\n\
             类型: {}\n\
             验证器: {}\n\
             估值画像: {}\n\
             原始摘要: {}\n\
             原始证据: {}\n\
             关联资产: {}\n\
             关联流量: {}",
            f.id,
            f.title,
            f.severity.as_str(),
            f.liveness,
            f.value_tier,
            f.domain,
            f.vuln_type,
            f.verifier_id,
            serde_json::to_string(&f.valuation).unwrap_or_default(),
            f.summary,
            f.evidence,
            serde_json::to_string(&lineage.assets).unwrap_or_default(),
            serde_json::to_string(&lineage.pinned_traffic).unwrap_or_default(),
        );
        let req = LlmRequest {
            system: sys.into(),
            messages: vec![Message::user(prompt)],
            tools: vec![],
            max_tokens: Some(1536),
            session_id: Some(format!("reporter-f{}", f.id)),
        };
        match tokio::time::timeout(std::time::Duration::from_secs(75), prov.complete(&req)).await {
            Ok(Ok(resp)) if !resp.message.text().trim().is_empty() => resp.message.text(),
            _ => render_fallback_markdown(&lineage),
        }
    } else {
        render_fallback_markdown(&lineage)
    };

    storage
        .update_finding_report(f.id, &report)
        .map_err(|e| e.to_string())?;
    Ok(report)
}

fn render_fallback_markdown(lin: &safeguard_storage::exploration::FindingLineage) -> String {
    let f = &lin.finding;
    let assets_str: Vec<String> = lin
        .assets
        .iter()
        .map(|a| format!("- `{}` ({}:{})", a.host, a.proto_or_method, a.port))
        .collect();
    let val_lines: Vec<String> = f
        .valuation
        .as_object()
        .map(|obj| {
            obj.iter()
                .filter(|(k, _)| k.as_str() != "raw")
                .take(8)
                .map(|(k, v)| format!("- **{k}**: `{}`", v.to_string().trim_matches('"')))
                .collect()
        })
        .unwrap_or_default();

    format!(
        "## 结论\n**{}**（{} / {}）。{}\n\n\
         ## 关键战果与权限\n{}\n{}\n\n\
         ## 处置建议\n- 立即吊销或轮换受影响凭据 / 收紧目标接口访问控制，并在修复后执行复测确认。\n",
        f.title,
        f.severity.as_str().to_uppercase(),
        f.liveness,
        f.summary,
        if assets_str.is_empty() {
            "- 关联目标见摘要".into()
        } else {
            assets_str.join("\n")
        },
        if val_lines.is_empty() {
            String::new()
        } else {
            val_lines.join("\n")
        },
    )
}

/// Spawn a high-priority post-exploitation deepening intent from a confirmed finding,
/// reviving its owning task if already terminal.
pub fn deepen_finding(
    storage: &Storage,
    finding_id: i64,
    note: &str,
) -> Result<safeguard_core::exploration::ExplorationNode, String> {
    let f = storage
        .get_finding(finding_id)
        .map_err(|e| e.to_string())?
        .ok_or_else(|| format!("finding {finding_id} not found"))?;
    let task_id = f
        .task_id
        .ok_or_else(|| "finding is not associated with a task".to_string())?;

    if let Some(task) = storage.get_task(task_id).map_err(|e| e.to_string())?
        && task.status.is_terminal()
    {
        let _ = storage.update_task_status(task_id, TaskStatus::Running);
        let _ = storage.stamp_task_deadline(task_id, None);
    }

    let summary = if note.trim().is_empty() {
        format!("深入利用与影响扩展验证：基于漏洞 #{} ({})", f.id, f.title)
    } else {
        format!("深入利用漏洞 #{} ({}): {}", f.id, f.title, note.trim())
    };
    let parents: Vec<i64> = f
        .node_id
        .or_else(|| storage.begin_node_id(task_id).ok().flatten())
        .into_iter()
        .collect();
    let anchors: Vec<i64> = f.asset_id.into_iter().collect();

    storage
        .add_exploration_node(
            task_id,
            NodeKind::Intent,
            "open",
            95,
            &summary,
            &serde_json::json!({
                "summary": summary,
                "source_finding_id": f.id,
                "note": note.trim()
            }),
            "deepener",
            &parents,
            EdgeRel::DerivedFrom,
            &anchors,
        )
        .map_err(|e| e.to_string())
}

pub fn generate_finding_poc(storage: &Storage, finding_id: i64, lang: &str) -> Result<String, String> {
    let lineage = storage
        .finding_lineage(finding_id)
        .map_err(|e| e.to_string())?
        .ok_or_else(|| format!("finding {finding_id} not found"))?;
    let f = &lineage.finding;

    if let Some(tsum) = lineage.pinned_traffic.first()
        && let Ok(Some(det)) = storage.get_traffic_detail(tsum.id)
    {
        return Ok(render_poc_from_traffic(
            &det.method,
            &det.url,
            &det.req_head,
            &det.req_body,
            &f.title,
            lang,
        ));
    }

    let url = lineage
        .assets
        .first()
        .map(|a| {
            let scheme = if a.proto_or_method.eq_ignore_ascii_case("http") {
                "http"
            } else {
                "https"
            };
            format!(
                "{scheme}://{}:{}{}",
                a.host,
                a.port.max(80),
                if a.path.is_empty() { "/" } else { &a.path }
            )
        })
        .or_else(|| {
            f.evidence
                .get("url")
                .or_else(|| f.evidence.get("endpoint"))
                .and_then(|v| v.as_str())
                .map(str::to_string)
        })
        .unwrap_or_else(|| "https://target.example/".into());
    Ok(render_poc_from_traffic("GET", &url, "", "", &f.title, lang))
}

fn render_poc_from_traffic(
    method: &str,
    url: &str,
    req_head: &str,
    req_body: &str,
    title: &str,
    lang: &str,
) -> String {
    let mut headers: Vec<(String, String)> = Vec::new();
    for line in req_head.lines() {
        if let Some((k, v)) = line.split_once(':') {
            let kl = k.trim().to_ascii_lowercase();
            if matches!(
                kl.as_str(),
                "host" | "content-length" | "connection" | "accept-encoding"
            ) {
                continue;
            }
            let val = v.trim().to_string();
            headers.push((k.trim().to_string(), val));
        }
    }

    let safe_title: String = title
        .chars()
        .map(|c| if matches!(c, '\r' | '\n' | '\0') { ' ' } else { c })
        .collect();
    let safe_method: String = method
        .chars()
        .filter(|c| c.is_ascii_alphabetic())
        .collect::<String>()
        .to_ascii_uppercase();
    let safe_method = if safe_method.is_empty() {
        "GET".to_string()
    } else {
        safe_method
    };

    if lang.eq_ignore_ascii_case("python") {
        let mut out = format!("# PoC for: {safe_title}\nimport requests\n\nurl = {url:?}\n");
        if !headers.is_empty() {
            out.push_str("headers = {\n");
            for (k, v) in &headers {
                out.push_str(&format!("    {k:?}: {v:?},\n"));
            }
            out.push_str("}\n");
        } else {
            out.push_str("headers = {}\n");
        }
        if !req_body.trim().is_empty() {
            out.push_str(&format!("data = {req_body:?}\n"));
            out.push_str(&format!(
                "resp = requests.request({safe_method:?}, url, headers=headers, data=data, verify=False, timeout=15)\n"
            ));
        } else {
            out.push_str(&format!(
                "resp = requests.request({safe_method:?}, url, headers=headers, verify=False, timeout=15)\n"
            ));
        }
        out.push_str("print(resp.status_code, resp.text[:500])\n");
        return out;
    }

    let mut out = format!("# PoC for: {safe_title}\ncurl -isk -X {safe_method}");
    for (k, v) in &headers {
        let clean = format!("{k}: {v}").replace('\'', "'\"'\"'");
        out.push_str(&format!(" \\\n  -H '{clean}'"));
    }
    if !req_body.trim().is_empty() {
        let clean_body = req_body.replace('\'', "'\"'\"'");
        out.push_str(&format!(" \\\n  --data '{clean_body}'"));
    }
    let clean_url = url.replace('\'', "'\"'\"'");
    out.push_str(&format!(" \\\n  '{clean_url}'\n"));
    out
}
