use std::collections::{HashMap, HashSet};
use std::sync::Arc;

use safeguard_core::asset::{Asset, AssetFilter};
use safeguard_core::exploration::{Finding, Severity};
use safeguard_core::text::truncate_utf8;
use safeguard_llm::{DynProvider, LlmRequest, Message};
use safeguard_storage::Storage;
use safeguard_storage::exploration::FindingRetest;
use safeguard_storage::reports_evolution::{
    ActionReport, NewActionReport, VerifiedLootItem, dedup_and_group_loot_items,
};
use serde_json::{Value, json};

pub fn is_negative_conclusion_finding(f: &Finding) -> bool {
    if !matches!(f.severity, Severity::Info | Severity::Low) {
        return false;
    }
    let hay = format!("{} {}", f.title, f.summary).to_ascii_lowercase();
    let neg_markers = [
        "全部失效",
        "攻击面不存在",
        "均需鉴权",
        "无泄露",
        "无明文",
        "仍空白",
        "无可用",
        "无当前可用",
        "占位符模板",
        "仅泄露非机密",
        "封死性结论",
        "非漏洞",
        "排除性结论",
        "0 硬编码",
        "未发现明文",
        "纯样例仓无",
        "线判死",
        "全部受阻",
        "二进制面证伪",
    ];
    neg_markers.iter().any(|m| hay.contains(m))
}

pub fn score_finding_for_report(f: &Finding, retest: Option<&FindingRetest>) -> i32 {
    if matches!(f.status.as_str(), "fixed" | "false_positive" | "ignored") {
        return -1000;
    }
    if f.stage == "archived_dead"
        || matches!(f.liveness.as_str(), "revoked" | "exhausted")
    {
        return -1000;
    }
    if let Some(rt) = retest
        && rt.status == "completed"
        && rt.verdict == "fixed"
    {
        return -1000;
    }
    let mut score: i32 = match f.severity {
        Severity::Critical => 200,
        Severity::High => 120,
        Severity::Medium => 40,
        Severity::Low => 10,
        Severity::Info => 0,
    };
    if f.liveness == "live" {
        score += match f.value_tier.as_str() {
            "P0" => 1500,
            "P1" => 1100,
            "P2" => 700,
            _ => 300,
        };
    } else if f.liveness == "limited" {
        score += match f.value_tier.as_str() {
            "P0" => 900,
            "P1" => 650,
            "P2" => 400,
            _ => 200,
        };
    }
    if f.status == "confirmed" {
        score += 300;
    }
    if let Some(rt) = retest {
        match rt.verdict.as_str() {
            "reproducible" => score += 1000,
            "inconclusive" => score += 20,
            _ => {}
        }
    }
    let hay = format!("{} {} {}", f.title, f.vuln_type, f.summary).to_ascii_lowercase();
    let loot_markers = [
        "key",
        "token",
        "secret",
        "password",
        "cookie",
        "sqli",
        "sql 注入",
        "union",
        "提权",
        "未授权",
        "vault",
        "aiza",
        "sk-",
        "litellm",
        "admin",
    ];
    if loot_markers.iter().any(|m| hay.contains(m)) {
        score += 50;
    }
    if is_negative_conclusion_finding(f) {
        score -= 300;
    }
    score
}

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

    let mut findings: Vec<Finding> = if let Some(tid) = task_id {
        storage
            .list_findings(Some(tid), 500)
            .map_err(|e| e.to_string())?
    } else if !assets.is_empty() {
        let aid_set: HashSet<i64> = assets.iter().map(|a| a.id).collect();
        storage
            .list_findings(None, 500)
            .map_err(|e| e.to_string())?
            .into_iter()
            .filter(|f| f.asset_id.is_some_and(|id| aid_set.contains(&id)))
            .collect()
    } else {
        Vec::new()
    };

    let latest_retests = storage
        .list_latest_retests_map(task_id)
        .unwrap_or_default();

    findings.sort_by(|a, b| {
        let sa = score_finding_for_report(a, latest_retests.get(&a.id));
        let sb = score_finding_for_report(b, latest_retests.get(&b.id));
        sb.cmp(&sa).then_with(|| b.id.cmp(&a.id))
    });

    let active_findings: Vec<&Finding> = findings
        .iter()
        .filter(|f| !matches!(f.status.as_str(), "false_positive" | "ignored"))
        .filter(|f| {
            f.stage != "archived_dead"
                && !matches!(f.liveness.as_str(), "revoked" | "exhausted")
        })
        .filter(|f| {
            latest_retests
                .get(&f.id)
                .is_none_or(|rt| rt.verdict != "fixed")
        })
        .collect();

    let facts_summary: Vec<String> = if let Some(tid) = task_id
        && let Ok(ov) = storage.graph_overview(tid)
    {
        ov.facts
            .into_iter()
            .rev()
            .take(15)
            .map(|n| n.summary)
            .collect()
    } else {
        Vec::new()
    };

    if assets.is_empty() && !findings.is_empty() {
        let f_aids: Vec<i64> = findings.iter().filter_map(|f| f.asset_id).take(80).collect();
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
                .map(|t| format!("{} · 战利品与结果简报", t.title))
        })
        .unwrap_or_else(|| {
            if let Some(first) = assets.first() {
                format!("{} 等 {} 项资产战利品简报", first.host, assets.len())
            } else {
                "可用战利品与成果简报".to_string()
            }
        });

    let fallback_loot = extract_deterministic_loot_items(&active_findings, &latest_retests);

    let llm_parsed = if let Some(prov) = provider {
        try_llm_plain_report(
            prov,
            &default_title,
            task_opt.as_ref().map(|t| t.goal.as_str()).unwrap_or(""),
            &assets,
            &active_findings,
            &latest_retests,
            &facts_summary,
        )
        .await
    } else {
        None
    };

    let used_llm = llm_parsed.is_some();
    let (title, risk_level, mut loot_items, what_is_it, what_can_it_do, how_to_use, next_steps) =
        llm_parsed.unwrap_or_else(|| {
            build_deterministic_plain_report(
                &default_title,
                max_risk,
                &assets,
                &active_findings,
                &fallback_loot,
                &facts_summary,
            )
        });

    if loot_items.is_empty() && !fallback_loot.is_empty() {
        loot_items = fallback_loot.clone();
    } else {
        // Guard against any accidental masking by restoring exact plaintext from deterministic evidence.
        let by_fid: HashMap<i64, &VerifiedLootItem> = fallback_loot
            .iter()
            .filter_map(|item| item.finding_id.map(|fid| (fid, item)))
            .collect();
        for item in &mut loot_items {
            if item.retested_at.is_none()
                && let Some(fid) = item.finding_id
                && let Some(rt) = latest_retests.get(&fid)
            {
                item.retested_at = rt.completed_at.or(Some(rt.created_at));
            }
            if let Some(fid) = item.finding_id
                && let Some(det) = by_fid.get(&fid)
            {
                if (item.secret_plain.trim().is_empty() || is_masked_secret(&item.secret_plain))
                    && !det.secret_plain.trim().is_empty()
                {
                    item.secret_plain = det.secret_plain.clone();
                }
                if (item.verify_cmd.trim().is_empty() || is_masked_secret(&item.verify_cmd))
                    && !det.verify_cmd.trim().is_empty()
                {
                    item.verify_cmd = det.verify_cmd.clone();
                }
                if item.liveness.is_empty() {
                    item.liveness = det.liveness.clone();
                }
                if item.value_tier.is_empty() {
                    item.value_tier = det.value_tier.clone();
                }
                if item.domain.is_empty() {
                    item.domain = det.domain.clone();
                }
                if item.verifier_id.is_empty() {
                    item.verifier_id = det.verifier_id.clone();
                }
                if item.proof_traffic_id.is_none() {
                    item.proof_traffic_id = det.proof_traffic_id;
                }
                if item.valuation.is_null() {
                    item.valuation = det.valuation.clone();
                }
                if item.lineage.is_null() {
                    item.lineage = det.lineage.clone();
                }
            }
        }
        let mut seen_fids: HashSet<i64> =
            loot_items.iter().filter_map(|i| i.finding_id).collect();
        for det in &fallback_loot {
            let is_verified = matches!(det.liveness.as_str(), "live" | "limited")
                || det.verify_status == "retest_verified";
            if is_verified
                && let Some(fid) = det.finding_id
                && seen_fids.insert(fid)
            {
                loot_items.push(det.clone());
            }
        }
    }

    let loot_items = dedup_and_group_loot_items(&loot_items);

    let markdown = render_plain_markdown(
        &title,
        &risk_level,
        &loot_items,
        &what_is_it,
        &what_can_it_do,
        &how_to_use,
        &next_steps,
    );

    storage
        .upsert_action_report(
            &NewActionReport {
                task_id,
                title,
                risk_level,
                asset_count: assets.len() as i64,
                finding_count: findings.len() as i64,
                asset_ids,
                loot_items,
                what_is_it,
                what_can_it_do,
                how_to_use,
                next_steps,
                markdown,
                generated_by: if used_llm {
                    "reporter-llm".into()
                } else {
                    "reporter-auto".into()
                },
            },
            None,
            None,
        )
        .map_err(|e| e.to_string())
}

pub fn refresh_action_report_markdown(
    storage: &Arc<Storage>,
    report_id: i64,
) -> Result<Option<ActionReport>, String> {
    let Some(rpt) = storage
        .get_action_report(report_id)
        .map_err(|e| e.to_string())?
    else {
        return Ok(None);
    };
    let md = render_plain_markdown(
        &rpt.title,
        &rpt.risk_level,
        &rpt.loot_items,
        &rpt.what_is_it,
        &rpt.what_can_it_do,
        &rpt.how_to_use,
        &rpt.next_steps,
    );
    storage
        .save_action_report_markdown(report_id, &md)
        .map_err(|e| e.to_string())?;
    storage
        .get_action_report(report_id)
        .map_err(|e| e.to_string())
}

fn push_loot_md(out: &mut String, idx: usize, item: &VerifiedLootItem) {
    let status_zh = match item.verify_status.as_str() {
        "retest_verified" => "已复测可用",
        "limited_usable" => "可用·配额受限",
        "observed_usable" => "实测可用",
        "invalid" => "已失效",
        _ => "待复测",
    };
    out.push_str(&format!(
        "### {}. [{}] {}\n",
        idx + 1,
        status_zh,
        item.title
    ));
    if !item.target.trim().is_empty() {
        out.push_str(&format!("- **目标**: `{}`\n", item.target.trim()));
    }
    if !item.quota_note.trim().is_empty() {
        out.push_str(&format!("- **配额 / 额度边界**: {}\n", item.quota_note.trim()));
    }
    if !item.related_targets.is_empty() {
        let preview: Vec<&str> = item.related_targets.iter().take(6).map(String::as_str).collect();
        out.push_str(&format!(
            "- **关联资源 ({})**: {}\n",
            item.related_targets.len(),
            preview.join(", ")
        ));
    }
    if !item.secret_plain.trim().is_empty() {
        out.push_str(&format!(
            "- **完整明文凭据/内容**:\n```text\n{}\n```\n",
            item.secret_plain.trim()
        ));
    }
    if !item.capability.trim().is_empty() {
        out.push_str(&format!("- **实际能力**: {}\n", item.capability.trim()));
    }
    if !item.verify_proof.trim().is_empty() {
        out.push_str(&format!("- **验证证据**: {}\n", item.verify_proof.trim()));
    }
    if !item.verify_cmd.trim().is_empty() {
        out.push_str(&format!(
            "- **验证/使用命令**:\n```bash\n{}\n```\n",
            item.verify_cmd.trim()
        ));
    }
    out.push('\n');
}

pub fn render_plain_markdown(
    title: &str,
    risk_level: &str,
    loot_items: &[VerifiedLootItem],
    what_is_it: &str,
    what_can_it_do: &str,
    how_to_use: &str,
    next_steps: &str,
) -> String {
    let mut out = format!("# {title}（风险：{risk_level}）\n\n");
    let (invalid_loot, active_loot): (Vec<&VerifiedLootItem>, Vec<&VerifiedLootItem>) =
        loot_items.iter().partition(|it| it.verify_status == "invalid");
    if !active_loot.is_empty() {
        out.push_str("## 可用战利品（明文直出）\n");
        for (idx, item) in active_loot.iter().enumerate() {
            push_loot_md(&mut out, idx, item);
        }
    }
    if !invalid_loot.is_empty() {
        out.push_str("## 已失效 / 额度耗尽归档\n");
        for (idx, item) in invalid_loot.iter().enumerate() {
            push_loot_md(&mut out, idx, item);
        }
    }
    out.push_str(&format!(
        "## 这是什么\n{what_is_it}\n\n\
         ## 能做什么\n{what_can_it_do}\n\n"
    ));
    if !how_to_use.trim().is_empty() {
        out.push_str(&format!("## 怎么用\n{}\n\n", how_to_use.trim()));
    }
    out.push_str(&format!("## 下一步\n{next_steps}\n"));
    out
}

async fn try_llm_plain_report(
    provider: &DynProvider,
    default_title: &str,
    goal: &str,
    assets: &[Asset],
    findings: &[&Finding],
    latest_retests: &HashMap<i64, FindingRetest>,
    facts: &[String],
) -> Option<(
    String,
    String,
    Vec<VerifiedLootItem>,
    String,
    String,
    String,
    String,
)> {
    let sys = "你是「Safeguard 实战战利品与人话简报官」。用户刚完成或复测了一轮渗透验证，你要直接汇报【可用战利品 + 大白话结论】。\n\
               铁律：\n\
               1. 先报战利品！将所有已复测可用或高可信实测可用的战利品放入 `loot_items` 数组，按可利用价值从高到低排列；已失效、无效候选、纯否定结论不要充数放进 `loot_items`。\n\
               2. 【绝对明文直出】`secret_plain` 和 `verify_cmd` 必须原原本本输出输入证据中的**完整明文**（API Key、Token、账号密码、Cookie、连接串、注入参数、后台 URL）——严禁打码（如 `****`、`***`）、严禁截断（`...`）、严禁输出 `<REDACTED>`、严禁脱敏或加密！\n\
               3. 说人话、只写关键、不要过程且严禁重复！`loot_items` 已经集中展示逐条战利品的明文、能力与验证命令；因此 `what_is_it` 仅概括宏观资产范围与活体/受限/失效比例，`what_can_it_do` 仅归纳整体配额边界与横向关联资源面，`how_to_use` 只写跨条目通用注意事项或留空字符串 `\"\"`（严禁在正文里再次复述上方战利品列表或粘贴相同 `verify_cmd` 代码块）！\n\
               4. 严格只返回 JSON 对象：\n\
               {\"title\":\"...\",\"risk_level\":\"critical|high|medium|low|info\",\
               \"loot_items\":[{\"finding_id\":123,\"kind\":\"api_key|credential|token|endpoint|database|admin_access|other\",\"title\":\"一句话战利品名称\",\"target\":\"端点或目标\",\"secret_plain\":\"完整未打码明文\",\"capability\":\"拿到后能干嘛\",\"verify_cmd\":\"可直接复制执行的完整明文命令\",\"verify_status\":\"retest_verified|observed_usable|unverified\",\"verify_proof\":\"实测返回证据\"}],\
               \"what_is_it\":\"...\",\"what_can_it_do\":\"...\",\"how_to_use\":\"...\",\"next_steps\":\"...\"}";

    let asset_brief: Vec<Value> = assets
        .iter()
        .take(20)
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
            })
        })
        .collect();

    let finding_brief: Vec<Value> = findings
        .iter()
        .take(25)
        .map(|f| {
            let rt_val = latest_retests.get(&f.id).map(|rt| {
                json!({
                    "verdict": rt.verdict,
                    "status": rt.status,
                    "summary": truncate_utf8(&rt.summary, 1200),
                    "evidence": rt.evidence,
                    "completed_at": rt.completed_at,
                })
            });
            json!({
                "id": f.id,
                "severity": f.severity.as_str(),
                "status": f.status,
                "title": f.title,
                "vuln_type": f.vuln_type,
                "summary": truncate_utf8(&f.summary, 1500),
                "evidence": f.evidence,
                "retest": rt_val,
            })
        })
        .collect();

    let user = format!(
        "参考标题：{default_title}\n任务目标：{goal}\n资产数量：{}\n资产样本：{}\n候选高优发现数量：{}\n高优发现与复测明细：{}\n近期核心事实：{}",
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
        max_tokens: Some(4096),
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
    let loot_items = parse_llm_loot_items(&v);
    let what_is_it = v.get("what_is_it")?.as_str()?.trim().to_string();
    let what_can_it_do = v.get("what_can_it_do")?.as_str()?.trim().to_string();
    let how_to_use = v.get("how_to_use")?.as_str()?.trim().to_string();
    let next_steps = v
        .get("next_steps")
        .and_then(|x| x.as_str())
        .unwrap_or("针对已复测可用战利品按验证命令直接利用或及时止损收敛权限。")
        .trim()
        .to_string();
    if what_is_it.is_empty() || (how_to_use.is_empty() && loot_items.is_empty()) {
        return None;
    }
    Some((
        title,
        risk_level,
        loot_items,
        what_is_it,
        what_can_it_do,
        how_to_use,
        next_steps,
    ))
}

fn parse_llm_loot_items(v: &Value) -> Vec<VerifiedLootItem> {
    let Some(arr) = v.get("loot_items").and_then(|x| x.as_array()) else {
        return Vec::new();
    };
    let mut out = Vec::new();
    for item in arr.iter().take(20) {
        let Some(obj) = item.as_object() else {
            continue;
        };
        let s = |k: &str| {
            obj.get(k)
                .and_then(|x| match x {
                    Value::String(st) => Some(st.trim().to_string()),
                    Value::Number(n) => Some(n.to_string()),
                    _ => None,
                })
                .unwrap_or_default()
        };
        let title = s("title");
        let secret_plain = s("secret_plain");
        let verify_cmd = s("verify_cmd");
        let target = s("target");
        if title.is_empty() && secret_plain.is_empty() && target.is_empty() {
            continue;
        }
        let status_raw = s("verify_status").to_ascii_lowercase();
        let verify_status = match status_raw.as_str() {
            "retest_verified" | "observed_usable" | "unverified" | "invalid" => status_raw,
            _ => "observed_usable".to_string(),
        };
        out.push(VerifiedLootItem {
            finding_id: obj.get("finding_id").and_then(|x| x.as_i64()),
            kind: {
                let k = s("kind");
                if k.is_empty() { "other".into() } else { k }
            },
            title: if title.is_empty() { target.clone() } else { title },
            target,
            secret_plain,
            capability: s("capability"),
            verify_cmd,
            verify_status,
            verify_proof: s("verify_proof"),
            retested_at: obj.get("retested_at").and_then(|x| x.as_i64()),
            ..Default::default()
        });
    }
    out
}

fn is_masked_secret(s: &str) -> bool {
    let t = s.trim();
    t.contains("****") || t.contains("<REDACTED") || t.contains("***")
}

fn val_to_plain_string(v: &Value) -> Option<String> {
    match v {
        Value::String(s) => {
            let trimmed = s.trim();
            if trimmed.is_empty() || is_masked_secret(trimmed) || trimmed.contains("YOUR_API_KEY") {
                None
            } else {
                Some(trimmed.to_string())
            }
        }
        Value::Array(arr) => {
            let parts: Vec<String> = arr
                .iter()
                .filter_map(|x| match x {
                    Value::String(s) => {
                        let t = s.trim();
                        if !t.is_empty() && !is_masked_secret(t) && !t.contains("YOUR_API_KEY") {
                            Some(t.to_string())
                        } else {
                            None
                        }
                    }
                    _ => None,
                })
                .take(12)
                .collect();
            (!parts.is_empty()).then(|| parts.join("\n"))
        }
        Value::Object(map) => {
            let s = serde_json::to_string_pretty(map).ok()?;
            if is_masked_secret(&s) { None } else { Some(s) }
        }
        _ => None,
    }
}

fn extract_tokens_from_text(text: &str) -> Vec<String> {
    let mut found = Vec::new();
    let prefixes = ["AIza", "sk-", "ghp_", "gho_", "AKIA", "xoxb-", "xoxp-"];
    for raw_tok in text.split(|c: char| {
        c.is_whitespace()
            || matches!(
                c,
                '\'' | '"' | '`' | ',' | ';' | '(' | ')' | '[' | ']' | '{' | '}' | '<' | '>'
            )
    }) {
        let tok = raw_tok.trim();
        if tok.len() >= 18
            && !is_masked_secret(tok)
            && !tok.ends_with("...")
            && prefixes.iter().any(|p| tok.starts_with(p))
            && !found.iter().any(|existing| existing == tok)
        {
            found.push(tok.to_string());
        }
    }
    found
}

fn pick_evidence_field(ev: &Value, keys: &[&str]) -> String {
    for k in keys {
        if let Some(v) = ev.get(*k)
            && let Some(s) = val_to_plain_string(v)
        {
            return s;
        }
    }
    String::new()
}

pub fn extract_deterministic_loot_items(
    findings: &[&Finding],
    latest_retests: &HashMap<i64, FindingRetest>,
) -> Vec<VerifiedLootItem> {
    let mut out = Vec::new();
    for &f in findings {
        let rt = latest_retests.get(&f.id);
        let stage2_live = matches!(f.liveness.as_str(), "live" | "limited")
            && matches!(f.stage.as_str(), "verified" | "reported");
        let rt_ok = stage2_live
            || rt.is_some_and(|r| r.status == "completed" && r.verdict == "reproducible");
        if rt_ok {
            if out.len() >= 120 {
                break;
            }
        } else if out.len() >= 12 {
            continue;
        }
        if f.stage == "archived_dead" || matches!(f.liveness.as_str(), "revoked" | "exhausted") {
            continue;
        }
        if is_negative_conclusion_finding(f) && !rt_ok {
            continue;
        }
        if !rt_ok
            && f.status != "confirmed"
            && matches!(f.severity, Severity::Info | Severity::Low)
        {
            continue;
        }

        let rt_ev = rt.map(|r| &r.evidence).unwrap_or(&Value::Null);
        let secret_keys = [
            "secret_plain",
            "api_key",
            "key",
            "keys",
            "token",
            "tokens",
            "client_secret",
            "secret",
            "secrets",
            "password",
            "credential",
            "credentials",
            "cookie",
            "authorization",
            "connection_string",
            "payload",
        ];
        let mut secret_plain = pick_evidence_field(rt_ev, &secret_keys);
        if secret_plain.is_empty() {
            secret_plain = pick_evidence_field(&f.evidence, &secret_keys);
        }
        if secret_plain.is_empty() {
            let combined_text = format!(
                "{} {} {}",
                rt.map(|r| r.summary.as_str()).unwrap_or(""),
                f.title,
                f.summary
            );
            let toks = extract_tokens_from_text(&combined_text);
            if !toks.is_empty() {
                secret_plain = toks.join("\n");
            }
        }

        let mut target = pick_evidence_field(rt_ev, &["target", "url", "endpoint", "host"]);
        if target.is_empty() {
            target = pick_evidence_field(&f.evidence, &["target", "url", "endpoint", "host"]);
        }

        let mut verify_cmd = pick_evidence_field(rt_ev, &["verify_cmd", "command", "curl", "poc"]);
        if verify_cmd.is_empty() {
            verify_cmd = pick_evidence_field(&f.evidence, &["verify_cmd", "command", "curl", "poc"]);
        }
        if verify_cmd.is_empty() && !target.is_empty() {
            let safe_target = target.replace('\'', "'\"'\"'").replace(['\r', '\n'], "");
            verify_cmd = format!("curl -isk '{safe_target}'");
        }

        let mut capability = pick_evidence_field(rt_ev, &["capability", "impact"]);
        if capability.is_empty() {
            capability = truncate_utf8(&f.summary, 320).to_string();
        }

        let verify_proof = rt
            .map(|r| truncate_utf8(&r.summary, 320).to_string())
            .filter(|s| !s.is_empty())
            .unwrap_or_else(|| truncate_utf8(&f.summary, 280).to_string());

        let verify_status = if f.liveness == "limited" {
            "limited_usable"
        } else if rt_ok {
            "retest_verified"
        } else if f.status == "confirmed" {
            "observed_usable"
        } else {
            "unverified"
        };

        let hay = format!("{} {} {}", f.title, f.vuln_type, f.summary).to_ascii_lowercase();
        let kind = if !secret_plain.is_empty()
            && (hay.contains("api") || hay.contains("aiza") || hay.contains("sk-") || hay.contains("key"))
        {
            "api_key"
        } else if hay.contains("token") || hay.contains("jwt") {
            "token"
        } else if hay.contains("sql") || hay.contains("mysql") || hay.contains("redis") {
            "database"
        } else if hay.contains("admin") || hay.contains("提权") || hay.contains("后台") {
            "admin_access"
        } else if !secret_plain.is_empty() {
            "credential"
        } else {
            "endpoint"
        };

        out.push(VerifiedLootItem {
            finding_id: Some(f.id),
            source_finding_ids: vec![f.id],
            kind: kind.to_string(),
            title: f.title.clone(),
            target,
            secret_plain,
            capability,
            verify_cmd,
            verify_status: verify_status.to_string(),
            verify_proof,
            retested_at: f
                .verified_at
                .or_else(|| rt.and_then(|r| r.completed_at.or(Some(r.created_at)))),
            liveness: f.liveness.clone(),
            value_tier: f.value_tier.clone(),
            domain: f.domain.clone(),
            verifier_id: f.verifier_id.clone(),
            proof_traffic_id: f.proof_traffic_id,
            valuation: f.valuation.clone(),
            lineage: f.lineage.clone(),
            ..Default::default()
        });
    }
    out
}

fn build_deterministic_plain_report(
    default_title: &str,
    max_risk: &'static str,
    assets: &[Asset],
    findings: &[&Finding],
    loot_items: &[VerifiedLootItem],
    facts: &[String],
) -> (
    String,
    String,
    Vec<VerifiedLootItem>,
    String,
    String,
    String,
    String,
) {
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
        "未关联零散资产".to_string()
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
            "这批共整理了 {} 个资产（{}），代表目标：{}。目前暂未抓到实锤可用战利品。",
            assets.len(),
            cat_desc,
            if sample_hosts.is_empty() {
                "暂无".to_string()
            } else {
                sample_hosts.join("、")
            }
        )
    } else if !loot_items.is_empty() {
        let verified_cnt = loot_items
            .iter()
            .filter(|i| i.verify_status == "retest_verified")
            .count();
        let limited_cnt = loot_items
            .iter()
            .filter(|i| i.verify_status == "limited_usable")
            .count();
        let invalid_cnt = loot_items
            .iter()
            .filter(|i| i.verify_status == "invalid")
            .count();
        format!(
            "累计排查 {} 项资产（{}）及 {} 条发现，已去重归纳出 {} 项独立战利品（满血可用 {} 项、受限/低配额 {} 项、已失效 {} 项），明文凭据与实测命令见上方台账。",
            assets.len(),
            cat_desc,
            findings.len(),
            loot_items.len(),
            verified_cnt,
            limited_cnt,
            invalid_cnt
        )
    } else {
        let top_titles: Vec<String> = findings
            .iter()
            .take(5)
            .map(|f| format!("[{}] {}", f.severity.as_str().to_uppercase(), f.title))
            .collect();
        format!(
            "共筛选出 {} 项高优发现，重点包括：{}。",
            findings.len(),
            top_titles.join("；")
        )
    };

    let what_can_it_do = if findings.is_empty() {
        if facts.is_empty() {
            "这批资产已经归类建档，可直接看清开放端口、页面标题和入口结构，方便挑高价值目标继续深挖。".to_string()
        } else {
            format!(
                "已摸清关键信息：{}。可基于这些入口做进一步的鉴权测试、接口枚举或凭据提取。",
                facts.iter().take(4).cloned().collect::<Vec<_>>().join("；")
            )
        }
    } else if !loot_items.is_empty() {
        let quota_notes: Vec<String> = loot_items
            .iter()
            .filter(|it| !it.quota_note.trim().is_empty())
            .map(|it| format!("{}（{}）", truncate_utf8(&it.title, 36), it.quota_note.trim()))
            .take(4)
            .collect();
        if quota_notes.is_empty() {
            "各可用战利品的权限范围与实测响应已内嵌至上方卡片，可直接对照 `实际能力` 与 `验证证据` 使用或收敛权限。".to_string()
        } else {
            format!("配额与边界重点提示：{}。", quota_notes.join("；"))
        }
    } else {
        let summaries: Vec<String> = findings
            .iter()
            .take(5)
            .map(|f| format!("• {}：{}", f.title, truncate_utf8(&f.summary, 280)))
            .collect();
        format!("核心发现与实际影响如下：\n{}", summaries.join("\n"))
    };

    let mut how_lines: Vec<String> = Vec::new();
    if loot_items.is_empty() {
        for f in findings.iter().take(4) {
            let safe_title = f.title.replace(['\r', '\n'], " ");
            if let Some(url) = f
                .evidence
                .get("url")
                .or_else(|| f.evidence.get("endpoint"))
                .and_then(|v| v.as_str())
            {
                let safe_url = url.replace('\'', "'\"'\"'").replace(['\r', '\n'], "");
                how_lines.push(format!("# 复现 #{}: {safe_title}\ncurl -isk '{safe_url}'", f.id));
            } else if let Some(cmd) = f.evidence.get("command").and_then(|v| v.as_str()) {
                how_lines.push(format!("# 复现 #{}: {safe_title}\n{}", f.id, cmd));
            }
        }
    }
    if loot_items.is_empty() && how_lines.is_empty() {
        for a in assets.iter().take(4) {
            let safe_host = a.host.replace('\'', "'\"'\"'").replace(['\r', '\n'], "");
            if matches!(a.proto_or_method.as_str(), "http" | "https" | "GET" | "POST")
                || matches!(a.port, 80 | 443 | 8080 | 8443)
            {
                let scheme = if a.port == 443 || a.proto_or_method.eq_ignore_ascii_case("https") {
                    "https"
                } else {
                    "http"
                };
                let p = if a.path.is_empty() { "/" } else { &a.path };
                let safe_p = p.replace('\'', "'\"'\"'").replace(['\r', '\n'], "");
                how_lines.push(format!(
                    "curl -iskL '{scheme}://{safe_host}:{}{safe_p}' | head -n 30",
                    a.port.max(80),
                ));
            } else if a.port == 6379 {
                how_lines.push(format!("redis-cli -h '{safe_host}' -p {} INFO", a.port));
            } else if a.port > 0 {
                how_lines.push(format!("nc -vz '{safe_host}' {}", a.port));
            }
        }
    }
    let how_to_use = if !loot_items.is_empty() {
        String::new()
    } else if how_lines.is_empty() {
        "可在「指挥中心」选中该任务后，直接在对话框下达新指令继续提取与验证。".to_string()
    } else {
        how_lines.join("\n\n")
    };

    let next_steps = if findings.is_empty() {
        "1. 在指挥中心选中任务发送续跑指令继续深挖高价值目标。\n2. 如有新端点或凭据线索，通过对话直接注入任务继续跑。".to_string()
    } else {
        "1. 直接复制上方明文战利品与验证命令确认可用状态。\n2. 需要针对特定战利品扩充利用面时，点「回任务续跑」直接对当前任务继续发指令。".to_string()
    };

    (
        default_title.to_string(),
        max_risk.to_string(),
        loot_items.to_vec(),
        what_is_it,
        what_can_it_do,
        how_to_use,
        next_steps,
    )
}

fn max_severity(findings: &[Finding], assets: &[Asset]) -> &'static str {
    let mut best = 0u8;
    for f in findings {
        if matches!(f.status.as_str(), "fixed" | "false_positive" | "ignored") {
            continue;
        }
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
