use std::collections::HashSet;
use std::sync::Arc;

use safeguard_core::asset::{Asset, AssetFilter};
use safeguard_core::exploration::{Finding, Severity};
use safeguard_llm::{DynProvider, LlmRequest, Message};
use safeguard_storage::Storage;
use safeguard_storage::reports_evolution::{ActionReport, NewActionReport};
use serde_json::{Value, json};

pub async fn generate_plain_report(
    storage: &Arc<Storage>,
    provider: Option<&DynProvider>,
    task_id: Option<i64>,
    explicit_asset_ids: Option<&[i64]>,
    custom_title: Option<&str>,
) -> Result<ActionReport, String> {
    let task_opt = match task_id {
        Some(tid) => storage.get_task(tid).map_err(|e| e.to_string())?,
        None => None,
    };

    let mut assets: Vec<Asset> = if let Some(ids) = explicit_asset_ids
        && !ids.is_empty()
    {
        storage.get_assets_by_ids(ids).map_err(|e| e.to_string())?
    } else if let Some(tid) = task_id {
        storage
            .list_assets(&AssetFilter {
                task_id: Some(tid),
                limit: Some(120),
                ..Default::default()
            })
            .map_err(|e| e.to_string())?
    } else {
        storage
            .list_assets(&AssetFilter {
                limit: Some(60),
                ..Default::default()
            })
            .map_err(|e| e.to_string())?
    };

    let findings: Vec<Finding> = if let Some(tid) = task_id {
        storage
            .list_findings(Some(tid), 100)
            .map_err(|e| e.to_string())?
    } else if !assets.is_empty() {
        let aid_set: HashSet<i64> = assets.iter().map(|a| a.id).collect();
        storage
            .list_findings(None, 200)
            .map_err(|e| e.to_string())?
            .into_iter()
            .filter(|f| f.asset_id.is_some_and(|id| aid_set.contains(&id)))
            .collect()
    } else {
        Vec::new()
    };

    let facts_summary: Vec<String> = if let Some(tid) = task_id
        && let Ok(ov) = storage.graph_overview(tid)
    {
        ov.facts
            .into_iter()
            .take(15)
            .map(|n| n.summary)
            .collect()
    } else {
        Vec::new()
    };

    if assets.is_empty() && !findings.is_empty() {
        let f_aids: Vec<i64> = findings.iter().filter_map(|f| f.asset_id).collect();
        if !f_aids.is_empty() {
            assets = storage.get_assets_by_ids(&f_aids).unwrap_or_default();
        }
    }

    let asset_ids: Vec<i64> = assets.iter().map(|a| a.id).collect();
    let max_risk = max_severity(&findings, &assets);
    let default_title = custom_title
        .map(str::trim)
        .filter(|s| !s.is_empty())
        .map(str::to_string)
        .or_else(|| {
            task_opt
                .as_ref()
                .map(|t| format!("{} · 结果简报", t.title))
        })
        .unwrap_or_else(|| {
            if let Some(first) = assets.first() {
                format!("{} 等 {} 项资产分析简报", first.host, assets.len())
            } else {
                "资产安全分析简报".to_string()
            }
        });

    let llm_parsed = if let Some(prov) = provider {
        try_llm_plain_report(
            prov,
            &default_title,
            task_opt.as_ref().map(|t| t.goal.as_str()).unwrap_or(""),
            &assets,
            &findings,
            &facts_summary,
        )
        .await
    } else {
        None
    };

    let (title, risk_level, what_is_it, what_can_it_do, how_to_use, next_steps) =
        llm_parsed.unwrap_or_else(|| {
            build_deterministic_plain_report(
                &default_title,
                max_risk,
                &assets,
                &findings,
                &facts_summary,
            )
        });

    let markdown = render_plain_markdown(
        &title,
        &risk_level,
        &what_is_it,
        &what_can_it_do,
        &how_to_use,
        &next_steps,
    );

    storage
        .create_action_report(&NewActionReport {
            task_id,
            title,
            risk_level,
            asset_count: assets.len() as i64,
            finding_count: findings.len() as i64,
            asset_ids,
            what_is_it,
            what_can_it_do,
            how_to_use,
            next_steps,
            markdown,
            generated_by: if provider.is_some() {
                "reporter-llm".into()
            } else {
                "reporter-auto".into()
            },
        })
        .map_err(|e| e.to_string())
}

pub fn render_plain_markdown(
    title: &str,
    risk_level: &str,
    what_is_it: &str,
    what_can_it_do: &str,
    how_to_use: &str,
    next_steps: &str,
) -> String {
    format!(
        "# {title}（风险：{risk_level}）\n\n\
         ## 这是什么\n{what_is_it}\n\n\
         ## 能做什么\n{what_can_it_do}\n\n\
         ## 怎么用\n{how_to_use}\n\n\
         ## 下一步\n{next_steps}\n"
    )
}

async fn try_llm_plain_report(
    provider: &DynProvider,
    default_title: &str,
    goal: &str,
    assets: &[Asset],
    findings: &[Finding],
    facts: &[String],
) -> Option<(String, String, String, String, String, String)> {
    let sys = "你是「人话简报官」。用户刚处理完一批资产，你需要写一份极简大白话报告。\n\
               铁律：\n\
               1. 说人话！严禁冗长官话套话、严禁“经过综合安全评估发现…”、“建议建立长效安全机制”等废话。\n\
               2. 只输出 4 个核心段落：\n\
                  - what_is_it：这是什么（几句话讲清这批资产/漏洞的本质）\n\
                  - what_can_it_do：能做什么（实际能干嘛、有多大价值或危害，直说）\n\
                  - how_to_use：怎么用（直接给可复制命令、URL、验证/利用/访问步骤，不要空泛理论）\n\
                  - next_steps：下一步（1~3 条最短可执行动作）\n\
               3. 严格只返回 JSON 对象：{\"title\":\"...\",\"risk_level\":\"critical|high|medium|low|info\",\"what_is_it\":\"...\",\"what_can_it_do\":\"...\",\"how_to_use\":\"...\",\"next_steps\":\"...\"}";

    let asset_brief: Vec<Value> = assets
        .iter()
        .take(25)
        .map(|a| {
            json!({
                "id": a.id,
                "category": a.category.label_zh(),
                "host": a.host,
                "port": a.port,
                "proto": a.proto_or_method,
                "path": a.path,
                "status": a.status_code,
                "title": a.title,
                "tech": a.props.technologies,
            })
        })
        .collect();

    let finding_brief: Vec<Value> = findings
        .iter()
        .take(20)
        .map(|f| {
            json!({
                "id": f.id,
                "severity": f.severity.as_str(),
                "title": f.title,
                "vuln_type": f.vuln_type,
                "summary": f.summary,
                "evidence": f.evidence,
            })
        })
        .collect();

    let user = format!(
        "参考标题：{default_title}\n任务目标：{goal}\n资产数量：{}\n资产样本：{}\n漏洞数量：{}\n漏洞详情：{}\n关键事实：{}",
        assets.len(),
        serde_json::to_string(&asset_brief).unwrap_or_default(),
        findings.len(),
        serde_json::to_string(&finding_brief).unwrap_or_default(),
        facts.join(" | ")
    );

    let req = LlmRequest {
        system: sys.to_string(),
        messages: vec![Message::user(user)],
        tools: Vec::new(),
        max_tokens: Some(1500),
        session_id: Some("plain-reporter".into()),
    };

    let resp = provider.complete(&req).await.ok()?;
    let raw = resp.message.text();
    let v = extract_json_object(&raw)?;
    let title = v
        .get("title")
        .and_then(|x| x.as_str())
        .map(str::trim)
        .filter(|s| !s.is_empty())
        .unwrap_or(default_title)
        .to_string();
    let risk_level = v
        .get("risk_level")
        .and_then(|x| x.as_str())
        .unwrap_or("info")
        .to_ascii_lowercase();
    let what_is_it = v.get("what_is_it")?.as_str()?.trim().to_string();
    let what_can_it_do = v.get("what_can_it_do")?.as_str()?.trim().to_string();
    let how_to_use = v.get("how_to_use")?.as_str()?.trim().to_string();
    let next_steps = v
        .get("next_steps")
        .and_then(|x| x.as_str())
        .unwrap_or("按上述方式验证后，对高风险项及时封堵或收敛权限。")
        .trim()
        .to_string();
    if what_is_it.is_empty() || how_to_use.is_empty() {
        return None;
    }
    Some((
        title,
        risk_level,
        what_is_it,
        what_can_it_do,
        how_to_use,
        next_steps,
    ))
}

fn build_deterministic_plain_report(
    default_title: &str,
    max_risk: &'static str,
    assets: &[Asset],
    findings: &[Finding],
    facts: &[String],
) -> (String, String, String, String, String, String) {
    let mut cat_counts: Vec<(String, usize)> = Vec::new();
    for a in assets {
        let lbl = a.category.label_zh().to_string();
        if let Some(item) = cat_counts.iter_mut().find(|(k, _)| *k == lbl) {
            item.1 += 1;
        } else {
            cat_counts.push((lbl, 1));
        }
    }
    let cat_desc = if cat_counts.is_empty() {
        "本次暂未关联具体资产".to_string()
    } else {
        cat_counts
            .iter()
            .map(|(k, c)| format!("{k} {c} 个"))
            .collect::<Vec<_>>()
            .join("、")
    };

    let sample_hosts: Vec<String> = assets
        .iter()
        .take(5)
        .map(|a| {
            if a.port > 0 {
                format!("{}:{}{}", a.host, a.port, a.path)
            } else {
                a.host.clone()
            }
        })
        .collect();

    let what_is_it = if findings.is_empty() {
        format!(
            "这批共整理了 {} 个资产（{}），代表目标：{}。目前暂未抓到实锤高危漏洞。",
            assets.len(),
            cat_desc,
            if sample_hosts.is_empty() {
                "暂无".to_string()
            } else {
                sample_hosts.join("、")
            }
        )
    } else {
        let top_titles: Vec<String> = findings
            .iter()
            .take(5)
            .map(|f| format!("[{}] {}", f.severity.as_str().to_uppercase(), f.title))
            .collect();
        format!(
            "在 {} 个资产（{}）里实锤发现了 {} 个问题：{}。",
            assets.len(),
            cat_desc,
            findings.len(),
            top_titles.join("；")
        )
    };

    let what_can_it_do = if findings.is_empty() {
        if facts.is_empty() {
            "这批资产已经归类建档，可直接看清开放端口、页面标题和入口结构，方便挑高价值目标继续深挖。".to_string()
        } else {
            format!(
                "已摸清关键信息：{}。可基于这些入口做进一步的鉴权测试、接口枚举或目录爆破。",
                facts.iter().take(4).cloned().collect::<Vec<_>>().join("；")
            )
        }
    } else {
        let summaries: Vec<String> = findings
            .iter()
            .take(4)
            .map(|f| format!("• {}：{}", f.title, f.summary))
            .collect();
        format!(
            "已拿到的实际利用价值如下：\n{}",
            summaries.join("\n")
        )
    };

    let mut how_lines: Vec<String> = Vec::new();
    for f in findings.iter().take(3) {
        if let Some(url) = f
            .evidence
            .get("url")
            .or_else(|| f.evidence.get("endpoint"))
            .and_then(|v| v.as_str())
        {
            how_lines.push(format!("# 复现 #{}: {}\ncurl -isk '{}'", f.id, f.title, url));
        } else if let Some(cmd) = f.evidence.get("command").and_then(|v| v.as_str()) {
            how_lines.push(format!("# 复现 #{}: {}\n{}", f.id, f.title, cmd));
        }
    }
    if how_lines.is_empty() {
        for a in assets.iter().take(4) {
            if matches!(a.proto_or_method.as_str(), "http" | "https" | "GET" | "POST")
                || matches!(a.port, 80 | 443 | 8080 | 8443)
            {
                let scheme = if a.port == 443 || a.proto_or_method.eq_ignore_ascii_case("https") {
                    "https"
                } else {
                    "http"
                };
                let p = if a.path.is_empty() { "/" } else { &a.path };
                how_lines.push(format!("curl -iskL '{}://{}:{}{}' | head -n 30", scheme, a.host, a.port.max(80), p));
            } else if a.port == 6379 {
                how_lines.push(format!("redis-cli -h {} -p {} INFO", a.host, a.port));
            } else if a.port > 0 {
                how_lines.push(format!("nc -vz {} {}", a.host, a.port));
            }
        }
    }
    let how_to_use = if how_lines.is_empty() {
        "可在「资产中心」勾选目标后直接派发 Agent 执行专项探测。".to_string()
    } else {
        how_lines.join("\n")
    };

    let next_steps = if findings.is_empty() {
        "1. 在资产中心挑出状态为「待处理」的 Web/API/管理面目标继续深挖。\n2. 如有新端点或接口文档，补充到任务范围后再跑一轮。".to_string()
    } else {
        "1. 用上面的命令直接复现确认结果。\n2. 修复完成后在漏洞详情点「复测」核验是否彻底关闭。".to_string()
    };

    (
        default_title.to_string(),
        max_risk.to_string(),
        what_is_it,
        what_can_it_do,
        how_to_use,
        next_steps,
    )
}

fn max_severity(findings: &[Finding], assets: &[Asset]) -> &'static str {
    let mut best = 0u8;
    for f in findings {
        let rank = match f.severity {
            Severity::Critical => 4,
            Severity::High => 3,
            Severity::Medium => 2,
            Severity::Low => 1,
            Severity::Info => 0,
        };
        if rank > best {
            best = rank;
        }
    }
    if best == 0
        && assets.iter().any(|a| {
            matches!(
                a.category,
                safeguard_core::asset::AssetCategory::DatabaseCache
                    | safeguard_core::asset::AssetCategory::RemoteAdmin
            )
        })
    {
        return "medium";
    }
    match best {
        4 => "critical",
        3 => "high",
        2 => "medium",
        1 => "low",
        _ => "info",
    }
}

pub fn extract_json_object(raw: &str) -> Option<Value> {
    if let Ok(v) = serde_json::from_str::<Value>(raw.trim())
        && v.is_object()
    {
        return Some(v);
    }
    let start = raw.find('{')?;
    let end = raw.rfind('}')?;
    if end <= start {
        return None;
    }
    serde_json::from_str::<Value>(&raw[start..=end])
        .ok()
        .filter(|v| v.is_object())
}
