use std::collections::{HashMap, HashSet};
use std::path::Path;
use std::sync::Arc;

use safeguard_core::skills::{load_skills, normalize_domain};
use safeguard_llm::{DynProvider, LlmRequest, Message};
use safeguard_storage::Storage;
use safeguard_storage::funnel::{EvolutionSignal, SaveVerifierInput};
use safeguard_storage::orchestration_ext::SaveCustomTool;
use safeguard_storage::reports_evolution::{EvolutionProposal, NewEvolutionProposal};
use safeguard_verifier::parse_and_validate_yaml_verifier;
use serde_json::{Value, json};

pub async fn analyze_and_propose(
    storage: &Arc<Storage>,
    skill_dir: &Path,
    provider: Option<&DynProvider>,
    task_id: Option<i64>,
) -> Result<Vec<EvolutionProposal>, String> {
    let tool_stats = storage.tool_call_stats().unwrap_or_default();
    let missing_skills = storage.list_missing_skills().unwrap_or_default();
    let existing_skills: HashSet<String> = load_skills(skill_dir)
        .into_iter()
        .map(|s| s.name)
        .collect();
    let scripts = storage.list_custom_tools().unwrap_or_default();
    let bash_cmds = storage
        .list_commands(task_id, Some("Bash"), 100)
        .unwrap_or_default();
    let pending_existing: HashSet<(String, String)> = storage
        .list_evolution_proposals(Some("pending"), 200)
        .unwrap_or_default()
        .into_iter()
        .map(|p| (p.kind, p.target_key))
        .collect();

    let mut candidates: Vec<(NewEvolutionProposal, Option<i64>)> = Vec::new();

    // 0. In-Loop Evolution Radar top open signals -> linked Verifier / Skill / Prompt proposals
    let open_signals = storage
        .list_evolution_signals(None, Some("open"), 20)
        .unwrap_or_default();
    for sig in open_signals.iter().take(4) {
        if let Ok(prop_input) = build_proposal_for_signal(storage, skill_dir, provider, sig).await {
            candidates.push((prop_input, Some(sig.id)));
        }
    }

    // 1. Missing skills frequently requested by Agents -> skill_create
    for ms in missing_skills.iter().take(5) {
        let clean_name = sanitize_key(&ms.name);
        if clean_name.is_empty() || existing_skills.contains(&clean_name) {
            continue;
        }
        candidates.push((
            NewEvolutionProposal {
                kind: "skill_create".into(),
                target_key: clean_name.clone(),
                title: format!("补充高频缺失 Skill：{clean_name}"),
                rationale: format!(
                    "Agent 在任务中尝试读取 Skill `{}` 共 {} 次但不存在，补充标准指南可减少盲目试错。",
                    ms.name, ms.hit_count
                ),
                evidence: json!({ "missing_skill": ms.name, "hit_count": ms.hit_count }),
                before_text: String::new(),
                after_text: format!(
                    "---\nname: {clean_name}\ndescription: 针对 {clean_name} 场景的标准化探测、验证与处置清单\n---\n\n\
                     # {clean_name} 执行规范\n\n\
                     1. **优先复用脚本库**：先调用 `list_scripts` 检查是否有现成探测脚本。\n\
                     2. **验证步骤**：使用短超时、有界命令采集真实响应证据，再上报 `record_fact` / `report_finding`。\n\
                     3. **沉淀输出**：若总结出通用探测模板，调用 `save_reusable_script` 沉淀进脚本库。\n"
                ),
                payload: json!({ "name": clean_name }),
                source_task_id: task_id,
            },
            None,
        ));
    }

    // 2. Repeated Bash command prefixes -> script_create
    let mut cmd_counts: HashMap<String, (usize, String)> = HashMap::new();
    for row in &bash_cmds {
        if row.is_error {
            continue;
        }
        if let Ok(v) = serde_json::from_str::<Value>(&row.detail)
            && let Some(cmd) = v.get("command").and_then(|x| x.as_str())
        {
            let trimmed = cmd.trim();
            if trimmed.len() >= 18 && trimmed.len() <= 240 {
                let first_bin = trimmed
                    .split_whitespace()
                    .next()
                    .unwrap_or("")
                    .to_ascii_lowercase();
                if matches!(
                    first_bin.as_str(),
                    "curl" | "nmap" | "nuclei" | "ffuf" | "httpx" | "python3" | "openssl"
                ) {
                    let entry = cmd_counts
                        .entry(first_bin)
                        .or_insert_with(|| (0, trimmed.to_string()));
                    entry.0 += 1;
                }
            }
        }
    }
    let existing_script_keys: HashSet<String> = scripts.iter().map(|s| s.key.clone()).collect();
    for (bin, (cnt, sample_cmd)) in cmd_counts {
        if cnt >= 3 {
            let key = format!("auto_{}_template", sanitize_key(&bin));
            if !existing_script_keys.contains(&key) {
                candidates.push((
                    NewEvolutionProposal {
                        kind: "script_create".into(),
                        target_key: key.clone(),
                        title: format!("沉淀高频 `{bin}` 命令为复用脚本 `{key}`"),
                        rationale: format!(
                            "历史轨迹中 `{bin}` 命令被重复执行了 {cnt} 次，封装为参数化脚本可显著降低出错率与 Token 消耗。"
                        ),
                        evidence: json!({ "binary": bin, "count": cnt, "sample": sample_cmd }),
                        before_text: sample_cmd.clone(),
                        after_text: format!(
                            "# 自动沉淀自高频命令 ({cnt} 次)\ntarget=\"$SG_ARG_TARGET\"\n{sample_cmd}"
                        ),
                        payload: json!({
                            "key": key,
                            "name": format!("{bin} 标准化复用脚本"),
                            "description": format!("封装高频 {bin} 探测流程"),
                            "category": "general",
                            "language": "bash",
                            "timeout_seconds": 45
                        }),
                        source_task_id: task_id,
                    },
                    None,
                ));
            }
        }
    }

    // 3. High error-rate tool or script -> prompt_improve / script_improve
    for st in &tool_stats {
        if st.total_calls >= 4 && st.error_calls * 2 >= st.total_calls {
            if let Some(script_key) = st.tool.strip_prefix("custom__") {
                if let Some(cur) = scripts.iter().find(|s| s.key == script_key) {
                    let improved_body = if cur.script_body.is_empty() {
                        format!("set -euo pipefail\n{}", cur.command_template)
                    } else {
                        format!(
                            "set -o pipefail\n{}\n# 进化建议：增加超时与空参数兜底",
                            cur.script_body
                        )
                    };
                    candidates.push((
                        NewEvolutionProposal {
                            kind: "script_improve".into(),
                            target_key: script_key.to_string(),
                            title: format!("加固高失败率脚本 `{script_key}`"),
                            rationale: format!(
                                "脚本 `{script_key}` 最近 {} 次调用失败 {} 次，建议增加参数校验与容错退出码。",
                                st.total_calls, st.error_calls
                            ),
                            evidence: json!({ "total": st.total_calls, "errors": st.error_calls }),
                            before_text: if cur.script_body.is_empty() {
                                cur.command_template.clone()
                            } else {
                                cur.script_body.clone()
                            },
                            after_text: improved_body,
                            payload: json!({ "key": script_key }),
                            source_task_id: task_id,
                        },
                        None,
                    ));
                }
            } else if st.tool == "Bash" {
                let cur_prompt = storage
                    .get_agent("worker")
                    .ok()
                    .flatten()
                    .map(|a| a.system_prompt)
                    .unwrap_or_default();
                let addendum = "执行 Bash 前务必先检查 `list_scripts` 是否已有复用脚本；所有网络命令必须带 `--max-time` / `-m` 超时保护。";
                if !cur_prompt.contains("list_scripts") {
                    let next_prompt = if cur_prompt.trim().is_empty() {
                        addendum.to_string()
                    } else {
                        format!("{}\n\n{}", cur_prompt.trim(), addendum)
                    };
                    candidates.push((
                        NewEvolutionProposal {
                            kind: "prompt_improve".into(),
                            target_key: "worker".into(),
                            title: "优化 Worker 提示词：优先复用脚本与强制命令超时".into(),
                            rationale: format!(
                                "Bash 工具近期失败率偏高（{}/{} 次失败），在 Worker 提示词中强调优先复用脚本库与超时护栏可减少超时和语法错误。",
                                st.error_calls, st.total_calls
                            ),
                            evidence: json!({ "tool": "Bash", "total": st.total_calls, "errors": st.error_calls }),
                            before_text: cur_prompt,
                            after_text: next_prompt,
                            payload: json!({ "agent_key": "worker" }),
                            source_task_id: task_id,
                        },
                        None,
                    ));
                }
            }
        }
    }

    // 4. Optional LLM-assisted synthesis for higher-level workflow/prompt proposals
    if let Some(prov) = provider
        && candidates.len() < 4
        && let Some(llm_props) =
            try_llm_evolution_proposals(prov, &tool_stats, &missing_skills, &scripts, task_id).await
    {
        for p in llm_props {
            candidates.push((p, None));
        }
    }

    let mut created = Vec::new();
    let mut seen = pending_existing;
    for (cand, source_sig_id) in candidates {
        let pair = (cand.kind.clone(), cand.target_key.clone());
        if !seen.insert(pair) {
            continue;
        }
        if let Ok(p) = storage.create_evolution_proposal(&cand) {
            if let Some(sid) = source_sig_id {
                let _ = storage.update_evolution_signal_status(sid, "proposed", Some(p.id));
            }
            created.push(p);
        }
        if created.len() >= 8 {
            break;
        }
    }
    Ok(created)
}

/// Convert a single Evolution Radar signal directly into a linked EvolutionProposal.
pub async fn propose_from_signal(
    storage: &Arc<Storage>,
    skill_dir: &Path,
    provider: Option<&DynProvider>,
    signal_id: i64,
) -> Result<(EvolutionProposal, EvolutionSignal), String> {
    let sig = storage
        .get_evolution_signal(signal_id)
        .map_err(|e| e.to_string())?
        .ok_or_else(|| format!("evolution signal #{signal_id} not found"))?;

    if let Some(pid) = sig.linked_proposal_id
        && let Ok(Some(existing)) = storage.get_evolution_proposal(pid)
        && existing.status == "pending"
    {
        return Ok((existing, sig));
    }

    let input = build_proposal_for_signal(storage, skill_dir, provider, &sig).await?;
    let prop = storage
        .create_evolution_proposal(&input)
        .map_err(|e| e.to_string())?;
    let _ = storage.update_evolution_signal_status(sig.id, "proposed", Some(prop.id));
    let updated_sig = storage
        .get_evolution_signal(sig.id)
        .map_err(|e| e.to_string())?
        .unwrap_or(sig);
    Ok((prop, updated_sig))
}

async fn build_proposal_for_signal(
    storage: &Arc<Storage>,
    _skill_dir: &Path,
    provider: Option<&DynProvider>,
    sig: &EvolutionSignal,
) -> Result<NewEvolutionProposal, String> {
    let domain = normalize_domain(&sig.domain);
    let slug = sanitize_key(&sig.signature);
    let safe_slug = if slug.is_empty() {
        format!("sig-{}", sig.id)
    } else {
        slug
    };
    let sample_finding = sig
        .sample_finding_id
        .and_then(|fid| storage.get_finding(fid).ok().flatten());

    // 1. High-noise detector -> tighten Worker/Domain extraction guidance (prompt_improve or skill_create)
    if sig.signal_kind == "high_noise_detector" {
        let skill_name = format!("{domain}-noise-guard");
        let after_md = format!(
            "---\nname: {skill_name}\ndomain: {domain}\ntags: [noise-filter, gate1, {domain}]\ndescription: 收紧 {domain} 领域高死链率规则，过滤历史废弃样例与无效凭据\n---\n\n\
             # {domain} 高死链率收敛规范\n\n\
             触发依据：{}\n\n\
             1. **先用 `run_verifier` 验活**：在提交 `report_finding` 前，优先调用 `run_verifier` 验证凭据/端点真实活体与额度，禁止批量上报已知失效或余额为 0 的历史 Key。\n\
             2. **过滤静态样例与测试文件**：忽略 `.example`、docs、mock、test fixture、以及低熵或打码字符串。\n\
             3. **记录真实来源**：保留来源资产 ID 与 URL 路径，便于 Gate 1/2 血缘溯源。\n",
            sig.detail
        );
        return Ok(NewEvolutionProposal {
            kind: "skill_create".into(),
            target_key: skill_name.clone(),
            title: format!("沉淀降噪规范 Skill：{skill_name}（来自雷达 #{}）", sig.id),
            rationale: format!(
                "进化雷达信号 #{} 命中 {} 次（{}），建议通过领域 Skill 收敛无效候选产出。",
                sig.id, sig.hit_count, sig.title
            ),
            evidence: json!({
                "source_signal_id": sig.id,
                "signal_kind": sig.signal_kind,
                "hit_count": sig.hit_count,
                "domain": domain,
            }),
            before_text: String::new(),
            after_text: after_md,
            payload: json!({
                "name": skill_name,
                "domain": domain,
                "source_signal_id": sig.id,
            }),
            source_task_id: sig.sample_task_id,
        });
    }

    // 2. Unmatched verifier / capability gap -> try LLM YAML Verifier synthesis first, validate strictly
    if matches!(
        sig.signal_kind.as_str(),
        "unmatched_verifier" | "retest_to_verifier" | "agent_capability_gap" | "repeated_manual_probe"
    ) {
        if let Some(prov) = provider
            && let Some((yaml_text, spec)) =
                try_llm_yaml_verifier_for_signal(prov, sig, sample_finding.as_ref()).await
        {
            return Ok(NewEvolutionProposal {
                kind: "verifier_create".into(),
                target_key: spec.id.clone(),
                title: format!(
                    "新增确定性 YAML 验证器：{} [{}]（来自雷达 #{}）",
                    spec.name, spec.domain, sig.id
                ),
                rationale: format!(
                    "进化雷达信号 #{}（{}）已命中 {} 次，预计可节省 ~{} Token。采纳后将立即注册进 Stage 2 纯 Rust/YAML 引擎，后续同类目标 0 Token 自动验活定级。",
                    sig.id, sig.title, sig.hit_count, sig.est_tokens_savable
                ),
                evidence: json!({
                    "source_signal_id": sig.id,
                    "signal_kind": sig.signal_kind,
                    "signature": sig.signature,
                    "hit_count": sig.hit_count,
                    "est_tokens_savable": sig.est_tokens_savable,
                }),
                before_text: String::new(),
                after_text: yaml_text,
                payload: json!({
                    "id": spec.id,
                    "name": spec.name,
                    "domain": spec.domain,
                    "source_signal_id": sig.id,
                }),
                source_task_id: sig.sample_task_id,
            });
        }

        // Deterministic fallback: if signal is secret/HTTP verifiable, craft a valid YAML template; otherwise a domain Skill playbook
        let verifier_id = format!("radar_{}", safe_slug.replace('-', "_"))
            .chars()
            .take(48)
            .collect::<String>();
        let keyword = sig
            .signature
            .split_once(':')
            .map(|(_, v)| v)
            .unwrap_or(&sig.signature)
            .replace(['"', '\''], "");
        let skill_name = format!("{domain}-{safe_slug}")
            .chars()
            .take(44)
            .collect::<String>();

        let is_http_or_secret = sig.signature.starts_with("secret:")
            || sig.signature.contains("key")
            || sig.signature.contains("token")
            || sig.signature.contains("exposure")
            || sig.signature.contains("disclosure")
            || sig.signature.contains("actuator");

        if is_http_or_secret && !keyword.is_empty() {
            let yaml_fallback = format!(
                "id: {verifier_id}\n\
                 name: \"{}\"\n\
                 domain: {domain}\n\
                 description: \"Auto-drafted from Evolution Radar signal #{} ({})\"\n\
                 match:\n\
                 \x20\x20keywords: [\"{keyword}\"]\n\
                 \x20\x20requires_secret: false\n\
                 \x20\x20requires_base_url: true\n\
                 steps:\n\
                 \x20\x20- id: probe\n\
                 \x20\x20\x20\x20method: GET\n\
                 \x20\x20\x20\x20url: \"{{{{base_url}}}}/\"\n\
                 \x20\x20\x20\x20timeout_secs: 8\n\
                 classify:\n\
                 \x20\x20- when: \"steps.probe.status == 200\"\n\
                 \x20\x20\x20\x20liveness: live\n\
                 \x20\x20\x20\x20value_tier: P1\n\
                 \x20\x20\x20\x20provider: {domain}\n\
                 \x20\x20\x20\x20summary: \"Target responded HTTP 200 during deterministic probe\"\n\
                 \x20\x20- when: \"steps.probe.status == 401 || steps.probe.status == 403 || steps.probe.status == 404\"\n\
                 \x20\x20\x20\x20liveness: revoked\n\
                 \x20\x20\x20\x20value_tier: P3\n\
                 \x20\x20\x20\x20provider: {domain}\n\
                 \x20\x20\x20\x20summary: \"Endpoint blocked or unavailable\"\n",
                sig.title.replace('"', "'"),
                sig.id,
                sig.signature.replace('"', "'")
            );
            if parse_and_validate_yaml_verifier(&yaml_fallback).is_ok() {
                return Ok(NewEvolutionProposal {
                    kind: "verifier_create".into(),
                    target_key: verifier_id.clone(),
                    title: format!("新增 YAML 验证器草案：{verifier_id}（来自雷达 #{}）", sig.id),
                    rationale: format!(
                        "来自进化雷达 #{}（命中 {} 次，可省 ~{} Token）。审批前可在 YAML 中微调探测路径与判定条件，采纳即刻注册进 Stage 2。",
                        sig.id, sig.hit_count, sig.est_tokens_savable
                    ),
                    evidence: json!({
                        "source_signal_id": sig.id,
                        "signal_kind": sig.signal_kind,
                        "signature": sig.signature,
                        "hit_count": sig.hit_count,
                    }),
                    before_text: String::new(),
                    after_text: yaml_fallback,
                    payload: json!({
                        "id": verifier_id,
                        "domain": domain,
                        "source_signal_id": sig.id,
                    }),
                    source_task_id: sig.sample_task_id,
                });
            }
        }

        let after_md = format!(
            "---\nname: {skill_name}\ndomain: {domain}\ntags: [{domain}, radar]\ndescription: {}\n---\n\n\
             # {} 领域验证与处置手册\n\n\
             - **来源信号**：进化雷达 #{}（命中 {} 次，预计可省 ~{} Token）\n\
             - **演进方向**：{}\n\n\
             ## 标准验证流程\n\
             1. 优先调用 `run_verifier` 尝试确定性验证，若无匹配则执行最小无害只读请求采集响应证据。\n\
             2. 明确判定 `liveness`（live / exhausted / revoked）与 `value_tier`（P0-P3），并记录真实 `proof_traffic_id`。\n\
             3. 若总结出可复用 HTTP 探测链路，在 `submit_retest_verdict` 中附带 `verifier_yaml_draft` 固化为 Stage 2 验证器。\n",
            sig.title, sig.title, sig.id, sig.hit_count, sig.est_tokens_savable, sig.suggested_direction
        );
        return Ok(NewEvolutionProposal {
            kind: "skill_create".into(),
            target_key: skill_name.clone(),
            title: format!("沉淀领域实战 Skill：{skill_name}（来自雷达 #{}）", sig.id),
            rationale: format!(
                "进化雷达信号 #{} 命中 {} 次（{}），沉淀为 `{domain}` 领域 Skill 供 Worker 与 Stage 3 Retester 按域精准复用。",
                sig.id, sig.hit_count, sig.suggested_direction
            ),
            evidence: json!({
                "source_signal_id": sig.id,
                "signal_kind": sig.signal_kind,
                "signature": sig.signature,
                "hit_count": sig.hit_count,
            }),
            before_text: String::new(),
            after_text: after_md,
            payload: json!({
                "name": skill_name,
                "domain": domain,
                "source_signal_id": sig.id,
            }),
            source_task_id: sig.sample_task_id,
        });
    }

    Err(format!("unsupported signal kind: {}", sig.signal_kind))
}

async fn try_llm_yaml_verifier_for_signal(
    provider: &DynProvider,
    sig: &EvolutionSignal,
    sample: Option<&safeguard_core::exploration::Finding>,
) -> Option<(String, safeguard_verifier::YamlVerifierSpec)> {
    let sys = "你是 Safeguard Stage 2 声明式 YAML Verifier 架构师。请根据进化雷达信号，直接输出一份严格合法的 YAML Verifier（不要输出 markdown 解释文字，仅输出纯 YAML）。\n\
               Schema 规范：\n\
               - id: 小写字母/数字/下划线\n\
               - name: 中文或英文简短名称\n\
               - domain: ai-llm | cloud-iam | web-api | data-infra | net-iot | general\n\
               - description: 说明验证目的\n\
               - match: { secret_regex?: string, target_regex?: string, keywords?: string[], requires_secret?: bool, requires_base_url?: bool }\n\
               - steps: 1..4 个只读探测步骤 [{ id, method (仅限 GET/POST/HEAD/OPTIONS), url (以 http://、https:// 或 {{base_url}} 开头), headers?: {}, json?: {}, timeout_secs: 8, extract?: { key: { json?: \"a.b\", regex?: \"...\" } } }]\n\
               - classify: [{ when: \"steps.<id>.status == 200 && ...\", liveness: \"live|exhausted|revoked\", value_tier: \"P0|P1|P2|P3\", provider: \"...\", summary: \"...\" }]";

    let sample_ctx = sample.map(|f| {
        json!({
            "title": f.title,
            "vuln_type": f.vuln_type,
            "summary": f.summary,
            "domain": f.domain,
        })
    });
    let prompt = json!({
        "signal_id": sig.id,
        "domain": sig.domain,
        "signal_kind": sig.signal_kind,
        "signature": sig.signature,
        "title": sig.title,
        "detail": sig.detail,
        "suggested_direction": sig.suggested_direction,
        "hit_count": sig.hit_count,
        "sample_finding": sample_ctx,
    })
    .to_string();

    let req = LlmRequest {
        system: sys.into(),
        messages: vec![Message::user(prompt)],
        tools: Vec::new(),
        max_tokens: Some(1200),
        session_id: Some(format!("evo-signal-{}", sig.id)),
    };
    let resp = provider.complete(&req).await.ok()?;
    let raw = resp.message.text();
    let cleaned = strip_yaml_fences(&raw);
    let spec = parse_and_validate_yaml_verifier(&cleaned).ok()?;
    Some((cleaned, spec))
}

fn strip_yaml_fences(raw: &str) -> String {
    let trimmed = raw.trim();
    if let Some(rest) = trimmed.strip_prefix("```") {
        let after_lang = rest.find('\n').map(|i| &rest[i + 1..]).unwrap_or(rest);
        if let Some(end) = after_lang.rfind("```") {
            return after_lang[..end].trim().to_string();
        }
        return after_lang.trim().to_string();
    }
    trimmed.to_string()
}

async fn try_llm_evolution_proposals(
    provider: &DynProvider,
    tool_stats: &[safeguard_storage::platform_ext::ToolStatRow],
    missing_skills: &[safeguard_storage::orchestration_ext::MissingSkillRow],
    scripts: &[safeguard_storage::orchestration_ext::CustomTool],
    task_id: Option<i64>,
) -> Option<Vec<NewEvolutionProposal>> {
    let sys = "你是系统自我进化顾问。根据工具调用统计、缺失 Skill 与脚本复用数据，输出 1~2 条最能提升效率的改进提案。\n\
               只返回 JSON 数组：[{\"kind\":\"prompt_improve|script_create|skill_create|workflow_tune\",\"target_key\":\"...\",\"title\":\"...\",\"rationale\":\"...\",\"before_text\":\"...\",\"after_text\":\"...\",\"payload\":{}}]";
    let prompt = json!({
        "task_id": task_id,
        "tool_stats": tool_stats.iter().take(15).collect::<Vec<_>>(),
        "missing_skills": missing_skills.iter().take(10).collect::<Vec<_>>(),
        "scripts_count": scripts.len(),
    })
    .to_string();

    let req = LlmRequest {
        system: sys.into(),
        messages: vec![Message::user(prompt)],
        tools: Vec::new(),
        max_tokens: Some(1200),
        session_id: Some("evolution-analyzer".into()),
    };
    let resp = provider.complete(&req).await.ok()?;
    let raw = resp.message.text();
    let arr_val = extract_json_array(&raw)?;
    let arr = arr_val.as_array()?;
    let mut out = Vec::new();
    for item in arr.iter().take(3) {
        let Some(kind) = item.get("kind").and_then(|v| v.as_str()) else {
            continue;
        };
        let Some(target_key) = item.get("target_key").and_then(|v| v.as_str()) else {
            continue;
        };
        let Some(title) = item.get("title").and_then(|v| v.as_str()) else {
            continue;
        };
        if !matches!(
            kind,
            "prompt_improve"
                | "script_create"
                | "script_improve"
                | "skill_create"
                | "skill_improve"
                | "workflow_tune"
                | "verifier_create"
                | "verifier_improve"
        ) {
            continue;
        }
        out.push(NewEvolutionProposal {
            kind: kind.to_string(),
            target_key: sanitize_key(target_key),
            title: title.to_string(),
            rationale: item
                .get("rationale")
                .and_then(|v| v.as_str())
                .unwrap_or("")
                .to_string(),
            evidence: json!({ "source": "llm_review" }),
            before_text: item
                .get("before_text")
                .and_then(|v| v.as_str())
                .unwrap_or("")
                .to_string(),
            after_text: item
                .get("after_text")
                .and_then(|v| v.as_str())
                .unwrap_or("")
                .to_string(),
            payload: item.get("payload").cloned().unwrap_or_else(|| json!({})),
            source_task_id: task_id,
        });
    }
    Some(out)
}

pub fn apply_evolution_proposal(
    storage: &Storage,
    skill_dir: &Path,
    id: i64,
) -> Result<EvolutionProposal, String> {
    let prop = storage
        .get_evolution_proposal(id)
        .map_err(|e| e.to_string())?
        .ok_or_else(|| format!("evolution proposal {id} not found"))?;
    if prop.status != "pending" {
        return Err(format!("提案 #{id} 当前状态为 `{}`，无法重复应用", prop.status));
    }

    match prop.kind.as_str() {
        "prompt_improve" => {
            let key = if prop.target_key.trim().is_empty() {
                "worker"
            } else {
                prop.target_key.trim()
            };
            let existing_wrapup = storage
                .get_agent(key)
                .ok()
                .flatten()
                .map(|a| a.wrapup_prompt)
                .unwrap_or_default();
            storage
                .save_agent_prompt(
                    key,
                    &prop.after_text,
                    &existing_wrapup,
                    &format!("evo#{}: {}", prop.id, prop.title),
                )
                .map_err(|e| e.to_string())?;
        }
        "script_create" | "script_improve" => {
            let key = sanitize_key(&prop.target_key);
            if key.is_empty() {
                return Err("提案缺少有效的脚本 key".into());
            }
            let existing = storage.get_custom_tool(&key).map_err(|e| e.to_string())?;
            let p = &prop.payload;
            let name = p
                .get("name")
                .and_then(|v| v.as_str())
                .filter(|s| !s.trim().is_empty())
                .map(str::to_string)
                .or_else(|| existing.as_ref().map(|e| e.name.clone()))
                .unwrap_or_else(|| prop.title.clone());
            let description = p
                .get("description")
                .and_then(|v| v.as_str())
                .filter(|s| !s.trim().is_empty())
                .map(str::to_string)
                .or_else(|| existing.as_ref().map(|e| e.description.clone()))
                .unwrap_or_else(|| prop.rationale.clone());
            let category = p
                .get("category")
                .and_then(|v| v.as_str())
                .map(str::to_string)
                .or_else(|| existing.as_ref().map(|e| e.category.clone()))
                .unwrap_or_else(|| "general".into());
            let language = p
                .get("language")
                .and_then(|v| v.as_str())
                .map(str::to_string)
                .or_else(|| existing.as_ref().map(|e| e.language.clone()))
                .unwrap_or_else(|| "bash".into());
            let timeout_seconds = p
                .get("timeout_seconds")
                .and_then(|v| v.as_i64())
                .map(|n| n as i32)
                .or_else(|| existing.as_ref().map(|e| e.timeout_seconds))
                .unwrap_or(45);
            storage
                .save_custom_tool(&SaveCustomTool {
                    key,
                    name,
                    description,
                    command_template: existing
                        .as_ref()
                        .map(|e| e.command_template.clone())
                        .unwrap_or_else(|| "{{script}}".into()),
                    params_schema_json: existing
                        .as_ref()
                        .map(|e| e.params_schema_json.clone())
                        .unwrap_or_else(|| {
                            r#"{"type":"object","properties":{"target":{"type":"string"}}}"#.into()
                        }),
                    enabled: true,
                    timeout_seconds,
                    category,
                    language,
                    script_body: prop.after_text.clone(),
                    tags: vec!["evolution".into()],
                    source: "evolution".into(),
                })
                .map_err(|e| e.to_string())?;
        }
        "skill_create" | "skill_improve" => {
            let clean = sanitize_key(&prop.target_key);
            if clean.is_empty() {
                return Err("提案缺少有效的 Skill 名称".into());
            }
            let dir = skill_dir.join(&clean);
            std::fs::create_dir_all(&dir).map_err(|e| format!("create skill dir: {e}"))?;
            let content = if prop.after_text.trim_start().starts_with("---") {
                prop.after_text.clone()
            } else {
                format!(
                    "---\nname: {clean}\ndescription: {}\n---\n\n{}",
                    prop.title, prop.after_text
                )
            };
            std::fs::write(dir.join("SKILL.md"), content)
                .map_err(|e| format!("write SKILL.md: {e}"))?;
        }
        "verifier_create" | "verifier_improve" => {
            let spec = parse_and_validate_yaml_verifier(&prop.after_text)
                .map_err(|e| format!("YAML Verifier 校验失败: {e}"))?;
            let id = spec.id.clone();
            storage
                .upsert_verifier(&SaveVerifierInput {
                    id: id.clone(),
                    name: spec.name,
                    domain: normalize_domain(&spec.domain).to_string(),
                    description: spec.description,
                    kind: "yaml".into(),
                    enabled: true,
                    yaml_body: prop.after_text.clone(),
                    source: format!("evolution#{}", prop.id),
                })
                .map_err(|e| e.to_string())?;
            // Resolve any open evolution signals linked to this proposal
            if let Ok(signals) = storage.list_evolution_signals(None, None, 100) {
                for s in signals {
                    if s.linked_proposal_id == Some(prop.id)
                        || s.signature.ends_with(&format!(":{id}"))
                    {
                        let _ = storage.update_evolution_signal_status(s.id, "resolved", Some(prop.id));
                    }
                }
            }
        }
        "workflow_tune" => {
            if let Some(obj) = prop.payload.as_object() {
                for (k, v) in obj {
                    if matches!(
                        k.as_str(),
                        "workers"
                            | "sandbox_cmd_timeout_secs"
                            | "auto_plain_report"
                            | "auto_evolve"
                            | "constraints_inject_worker"
                    ) {
                        let s = match v {
                            Value::Bool(b) => {
                                if *b { "1".into() } else { "0".into() }
                            }
                            Value::String(s) => s.clone(),
                            other => other.to_string(),
                        };
                        storage.set_setting(k, &s).map_err(|e| e.to_string())?;
                    }
                }
            }
        }
        other => return Err(format!("不支持的提案类型: {other}")),
    }

    let applied = storage
        .mark_evolution_proposal_status(id, "applied")
        .map_err(|e| e.to_string())?
        .ok_or_else(|| "evolution proposal disappeared".to_string())?;
    let _ = storage.sync_signals_for_proposal(id, "resolved");
    Ok(applied)
}

fn sanitize_key(raw: &str) -> String {
    raw.trim()
        .to_ascii_lowercase()
        .chars()
        .map(|c| {
            if c.is_ascii_alphanumeric() || c == '_' || c == '-' {
                c
            } else {
                '-'
            }
        })
        .collect::<String>()
        .trim_matches('-')
        .chars()
        .take(48)
        .collect()
}

fn extract_json_array(raw: &str) -> Option<Value> {
    if let Ok(v) = serde_json::from_str::<Value>(raw.trim())
        && v.is_array()
    {
        return Some(v);
    }
    let start = raw.find('[')?;
    let end = raw.rfind(']')?;
    if end <= start {
        return None;
    }
    serde_json::from_str::<Value>(&raw[start..=end])
        .ok()
        .filter(|v| v.is_array())
}
