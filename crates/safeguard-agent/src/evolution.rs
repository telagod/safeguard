use std::collections::HashSet;
use std::path::Path;
use std::sync::Arc;
use std::time::Duration;

use safeguard_core::skills::{SkillMeta, load_skills, normalize_domain, read_skill_body};
use safeguard_llm::{DynProvider, LlmRequest, Message};
use safeguard_storage::Storage;
use safeguard_storage::funnel::{EvolutionSignal, SaveVerifierInput};
use safeguard_storage::orchestration_ext::SaveCustomTool;
use safeguard_storage::reports_evolution::{EvolutionProposal, NewEvolutionProposal};
use safeguard_verifier::parse_and_validate_yaml_verifier;
use serde::Serialize;
use serde_json::{Value, json};

const PROTECTED_CORE_SKILLS: &[&str] = &[
    "api-recon",
    "ai-key-valuation",
    "artex-auth-rce",
    "iot-protocols",
    "mqtt-iov",
    "playwright-cli",
    "satcom-recon",
    "scopesentry",
];

#[derive(Debug, Clone, Serialize)]
pub struct BatchApplyResult {
    pub applied: Vec<EvolutionProposal>,
    pub failed: Vec<BatchApplyFailure>,
}

#[derive(Debug, Clone, Serialize)]
pub struct BatchApplyFailure {
    pub id: i64,
    pub error: String,
}

#[derive(Debug, Clone, Serialize)]
pub struct HygieneReport {
    pub noisy_signals_pruned: usize,
    pub bloat_proposals_created: usize,
    pub skills_total: usize,
    pub hollow_skills_detected: usize,
    pub zombie_scripts_detected: usize,
}

const YAML_VERIFIER_SCHEMA_HINT: &str = "\
`after_text` 为 YAML 验证器时必须严格符合以下 Schema（【YAML 语法硬要求】所有正则表达式必须用单引号 '...' 包裹，严禁在双引号内写 \\d、\\w、\\b 等反斜杠导致 YAML 转义报错；`classify:` 为必填数组且至少包含 1 条规则）：\n\
```yaml\n\
id: unique_snake_case_id\n\
name: Human Readable Name\n\
domain: ai-llm|cloud-iam|web-api|data-infra|net-iot|general\n\
description: One-line summary\n\
match:\n\
  secret_regex: 'optional-regex' # 或 target_regex / vuln_types / keywords\n\
  requires_secret: true\n\
  requires_base_url: false\n\
steps:\n\
  - id: probe\n\
    method: GET # 仅 GET|POST|HEAD|OPTIONS\n\
    url: \"https://api.example.com/v1/auth\" # 或 \"{{base_url}}/path\"\n\
    headers:\n\
      Authorization: \"Bearer {{secret}}\"\n\
    timeout_secs: 8\n\
classify:\n\
  - when: \"steps.probe.status == 401\"\n\
    liveness: revoked\n\
    value_tier: P3\n\
    summary: \"Invalid or revoked token\"\n\
  - when: \"steps.probe.status == 200\"\n\
    liveness: live\n\
    value_tier: P1\n\
    summary: \"Active verified credential or endpoint\"\n\
```";

fn strip_leading_pipefail_lines(body: &str) -> (usize, &str) {
    let mut rest = body;
    let mut removed = 0usize;
    loop {
        let trimmed_line = rest.lines().next().map(str::trim).unwrap_or("");
        if matches!(trimmed_line, "set -o pipefail" | "set -euo pipefail")
            && let Some(idx) = rest.find('\n')
        {
            rest = &rest[idx + 1..];
            removed += 1;
            continue;
        }
        break;
    }
    (removed, rest)
}

pub fn effective_shebang(body: &str) -> Option<&str> {
    let (_, after) = strip_leading_pipefail_lines(body);
    let first = after.trim_start().lines().next()?;
    first.starts_with("#!").then_some(first)
}

pub fn is_python_script(language: &str, body: &str) -> bool {
    let lang = language.trim();
    lang.eq_ignore_ascii_case("python")
        || lang.eq_ignore_ascii_case("py")
        || effective_shebang(body).is_some_and(|s| s.to_ascii_lowercase().contains("python"))
}

pub fn repair_corrupted_pipefail_shebang(body: &str) -> Option<String> {
    let (removed, rest) = strip_leading_pipefail_lines(body);
    let trimmed_rest = rest.trim_start();
    if trimmed_rest.starts_with("#!") && removed > 0 {
        let mut lines = trimmed_rest.lines();
        let shebang = lines.next().unwrap_or_default();
        let tail = lines.collect::<Vec<_>>().join("\n");
        let is_bash = shebang.to_ascii_lowercase().contains("bash");
        let has_pipefail_after = trimmed_rest
            .lines()
            .skip(1)
            .take(5)
            .any(|l| matches!(l.trim(), "set -o pipefail" | "set -euo pipefail"));
        let mut out = if is_bash && !has_pipefail_after {
            if tail.is_empty() {
                format!("{shebang}\nset -o pipefail")
            } else {
                format!("{shebang}\nset -o pipefail\n{tail}")
            }
        } else if tail.is_empty() {
            shebang.to_string()
        } else {
            format!("{shebang}\n{tail}")
        };
        if body.ends_with('\n') && !out.ends_with('\n') {
            out.push('\n');
        }
        return Some(out);
    }
    if removed >= 2 {
        let mut out = format!("set -o pipefail\n{rest}");
        if body.ends_with('\n') && !out.ends_with('\n') {
            out.push('\n');
        }
        return Some(out);
    }
    None
}

pub fn harden_shell_script(body: &str, language: &str) -> Option<String> {
    let repaired = repair_corrupted_pipefail_shebang(body);
    let working = repaired.as_deref().unwrap_or(body);
    if is_python_script(language, working) {
        return repaired;
    }
    let lang = language.trim();
    if lang.eq_ignore_ascii_case("sh")
        || effective_shebang(working)
            .is_some_and(|s| s.ends_with("/sh") || s.split_whitespace().last() == Some("sh"))
    {
        return repaired;
    }
    if working
        .lines()
        .take(8)
        .any(|l| l.trim().contains("pipefail") || l.trim().starts_with("set -euo pipefail"))
    {
        return repaired;
    }
    let trimmed = working.trim_start();
    let mut out = if trimmed.starts_with("#!") {
        let mut lines = trimmed.lines();
        let shebang = lines.next().unwrap_or_default();
        let tail = lines.collect::<Vec<_>>().join("\n");
        if tail.is_empty() {
            format!("{shebang}\nset -o pipefail")
        } else {
            format!("{shebang}\nset -o pipefail\n{tail}")
        }
    } else {
        format!("set -o pipefail\n{working}")
    };
    if body.ends_with('\n') && !out.ends_with('\n') {
        out.push('\n');
    }
    Some(out)
}

/// Detect auto-generated hollow/stub skills that bloat the prompt without adding real value.
fn is_hollow_or_stub_skill(skill_dir: &Path, meta: &SkillMeta) -> Option<&'static str> {
    if PROTECTED_CORE_SKILLS.contains(&meta.name.as_str()) {
        return None;
    }
    let body = read_skill_body(skill_dir, &meta.name).unwrap_or_default();
    if body.contains("领域验证与处置手册") && body.contains("来源信号") {
        return Some("自动生成的空洞模板 Stub Skill，与核心领域 Skill 重复");
    }
    if body.contains("高死链率收敛规范") && meta.name.ends_with("-noise-guard") {
        return Some("自动生成的碎片降噪 Stub Skill，应直接合并进领域核心 Skill 或 Gate 1");
    }
    if meta.name.contains("-vuln-") || meta.name.ends_with("-vuln") {
        return Some("按单条漏洞类型碎片化生成的低复用 Skill，易导致提示词膨胀");
    }
    if body.trim().len() < 180 {
        return Some("正文过短（<180 字符）的空壳 Skill");
    }
    None
}

/// Auto-repair corrupted shebangs (leading `set -o pipefail` before `#!...`) and mismatched `python` language metadata.
pub fn repair_corrupted_custom_scripts(storage: &Storage) -> usize {
    let scripts = storage.list_custom_tools().unwrap_or_default();
    let mut fixed = 0usize;
    for sc in &scripts {
        let repaired_body = repair_corrupted_pipefail_shebang(&sc.script_body);
        let working_body = repaired_body.as_deref().unwrap_or(&sc.script_body);
        let fixed_lang = if is_python_script(&sc.language, working_body)
            && !sc.language.eq_ignore_ascii_case("python")
        {
            Some("python".to_string())
        } else {
            None
        };
        if repaired_body.is_some() || fixed_lang.is_some() {
            if let Err(e) = storage.save_custom_tool(&SaveCustomTool {
                key: sc.key.clone(),
                name: sc.name.clone(),
                description: sc.description.clone(),
                command_template: sc.command_template.clone(),
                params_schema_json: sc.params_schema_json.clone(),
                enabled: sc.enabled,
                timeout_seconds: sc.timeout_seconds,
                category: sc.category.clone(),
                language: fixed_lang.unwrap_or_else(|| sc.language.clone()),
                script_body: working_body.to_string(),
                tags: sc.tags.clone(),
                source: sc.source.clone(),
            }) {
                tracing::warn!(script = %sc.key, error = %e, "failed auto-repairing custom script");
            } else {
                fixed += 1;
                tracing::info!(script = %sc.key, "auto-repaired custom script shebang/language");
            }
        }
    }
    fixed
}

/// Run anti-bloat hygiene: prune noisy `vuln:*` signals and generate `skill_prune` / `script_prune`
/// proposals for hollow stub skills and zombie unused scripts.
pub fn run_evolution_hygiene(storage: &Storage, skill_dir: &Path) -> Result<HygieneReport, String> {
    let noisy_signals_pruned = storage
        .prune_noisy_evolution_signals()
        .map_err(|e| e.to_string())?;
    let _ = repair_corrupted_custom_scripts(storage);

    let skills = load_skills(skill_dir);
    let scripts = storage.list_custom_tools().unwrap_or_default();
    let pending_existing: HashSet<(String, String)> = storage
        .list_evolution_proposals(Some("pending"), 200)
        .unwrap_or_default()
        .into_iter()
        .map(|p| (p.kind, p.target_key))
        .collect();

    let mut bloat_candidates: Vec<NewEvolutionProposal> = Vec::new();
    let mut hollow_skills = 0usize;
    for sk in &skills {
        if let Some(reason) = is_hollow_or_stub_skill(skill_dir, sk) {
            hollow_skills += 1;
            let body = read_skill_body(skill_dir, &sk.name).unwrap_or_default();
            bloat_candidates.push(NewEvolutionProposal {
                kind: "skill_prune".into(),
                target_key: sk.name.clone(),
                title: format!("清理冗余碎片 Skill：`{}` [{}]", sk.name, sk.domain),
                rationale: format!(
                    "防膨胀体检命中：{reason}。删除后可减少每轮系统提示词噪音、提升 KV Cache 命中率。"
                ),
                evidence: json!({
                    "skill_name": sk.name,
                    "domain": sk.domain,
                    "bytes": body.len(),
                    "reason": reason,
                }),
                before_text: body,
                after_text: String::new(),
                payload: json!({ "name": sk.name, "domain": sk.domain }),
                source_task_id: None,
            });
        }
    }

    let mut zombie_scripts = 0usize;
    for sc in &scripts {
        if sc.source == "evolution" && sc.use_count == 0 {
            zombie_scripts += 1;
            bloat_candidates.push(NewEvolutionProposal {
                kind: "script_prune".into(),
                target_key: sc.key.clone(),
                title: format!("清理僵尸复用脚本：`{}`（0 次调用）", sc.key),
                rationale: "该脚本由历史进化自动生成但从未被 Agent 调用过（use_count=0），清理可避免工具列表膨胀。".into(),
                evidence: json!({ "script_key": sc.key, "use_count": sc.use_count, "source": sc.source }),
                before_text: if sc.script_body.is_empty() {
                    sc.command_template.clone()
                } else {
                    sc.script_body.clone()
                },
                after_text: String::new(),
                payload: json!({ "key": sc.key }),
                source_task_id: None,
            });
        }
    }

    let mut created = 0usize;
    let mut seen = pending_existing;
    for cand in bloat_candidates {
        if seen.insert((cand.kind.clone(), cand.target_key.clone()))
            && storage.create_evolution_proposal(&cand).is_ok()
        {
            created += 1;
        }
    }

    Ok(HygieneReport {
        noisy_signals_pruned,
        bloat_proposals_created: created,
        skills_total: skills.len(),
        hollow_skills_detected: hollow_skills,
        zombie_scripts_detected: zombie_scripts,
    })
}

#[derive(Debug, Clone, Serialize)]
pub struct EvolutionAnalyzeReport {
    pub created: Vec<EvolutionProposal>,
    pub llm_error: Option<String>,
}

fn collect_deterministic_fallback_candidates(
    tool_stats: &[safeguard_storage::platform_ext::ToolStatRow],
    scripts: &[safeguard_storage::orchestration_ext::CustomTool],
    missing_skills: &[safeguard_storage::orchestration_ext::MissingSkillRow],
    existing_skill_names: &HashSet<String>,
    already_improved_scripts: &HashSet<String>,
    task_id: Option<i64>,
) -> Vec<(NewEvolutionProposal, Option<i64>)> {
    let mut candidates = Vec::new();
    for st in tool_stats {
        if st.total_calls >= 4
            && st.error_calls * 2 >= st.total_calls
            && let Some(script_key) = st.tool.strip_prefix("custom__")
            && let Some(cur) = scripts.iter().find(|s| s.key == script_key)
        {
            if already_improved_scripts.contains(script_key) {
                if cur.use_count >= 8 && cur.success_count * 5 < cur.use_count {
                    candidates.push((
                        NewEvolutionProposal {
                            kind: "script_prune".into(),
                            target_key: script_key.to_string(),
                            title: format!("清理持续高失败率脚本 `{script_key}`"),
                            rationale: format!(
                                "脚本 `{script_key}` 此前已做过加固仍持续高失败（{} 次调用仅 {} 次成功），继续保留只会消耗预算与工具检索槽位，建议剪除。",
                                cur.use_count, cur.success_count
                            ),
                            evidence: json!({
                                "use_count": cur.use_count,
                                "success_count": cur.success_count,
                                "total_recent": st.total_calls,
                                "errors_recent": st.error_calls
                            }),
                            before_text: if cur.script_body.is_empty() {
                                cur.command_template.clone()
                            } else {
                                cur.script_body.clone()
                            },
                            after_text: String::new(),
                            payload: json!({ "key": script_key }),
                            source_task_id: task_id,
                        },
                        None,
                    ));
                }
                continue;
            }
            let improved_body = if cur.script_body.trim().is_empty() {
                format!("set -euo pipefail\n{}", cur.command_template)
            } else if let Some(hardened) = harden_shell_script(&cur.script_body, &cur.language) {
                hardened
            } else {
                continue;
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
    }
    for ms in missing_skills.iter().take(2) {
        let clean_name = sanitize_key(&ms.name);
        if clean_name.is_empty() || existing_skill_names.contains(&clean_name) {
            continue;
        }
        candidates.push((
            NewEvolutionProposal {
                kind: "skill_create".into(),
                target_key: clean_name.clone(),
                title: format!("补充高频缺失 Skill：{clean_name}"),
                rationale: format!(
                    "Agent 在任务中主动请求 `{}` 共 {} 次但不存在。",
                    ms.name, ms.hit_count
                ),
                evidence: json!({ "missing_skill": ms.name, "hit_count": ms.hit_count }),
                before_text: String::new(),
                after_text: format!(
                    "---\nname: {clean_name}\ndomain: general\ndescription: 针对 {clean_name} 场景的标准化探测与验证指南\n---\n\n\
                     # {clean_name}\n\n\
                     1. 优先调用内置纯 Rust 工具与 `run_verifier` 验证目标。\n\
                     2. 使用短超时命令采集真实响应并保留 `proof_traffic_id`。\n"
                ),
                payload: json!({ "name": clean_name }),
                source_task_id: task_id,
            },
            None,
        ));
    }
    candidates
}

/// Smart Portfolio Evolution Architect:
/// 1) Auto-cleans noisy `vuln:*` signals & detects bloated/hollow skills/scripts first.
/// 2) Feeds the COMPLETE inventory (existing skills, verifiers, scripts, tool stats, top denoised radar signals)
///    into one holistic LLM review with strict Patch-First / Anti-Bloat rules.
/// 3) Degrades gracefully to deterministic fallback on LLM failures while reporting `llm_error`.
pub async fn analyze_and_propose_report(
    storage: &Arc<Storage>,
    skill_dir: &Path,
    provider: Option<&DynProvider>,
    task_id: Option<i64>,
) -> Result<EvolutionAnalyzeReport, String> {
    let _ = storage.prune_noisy_evolution_signals();

    let tool_stats = storage.tool_call_stats().unwrap_or_default();
    let missing_skills = storage.list_missing_skills().unwrap_or_default();
    let existing_skills = load_skills(skill_dir);
    let existing_skill_names: HashSet<String> =
        existing_skills.iter().map(|s| s.name.clone()).collect();
    let scripts = storage.list_custom_tools().unwrap_or_default();
    let verifiers = storage.list_verifiers(None, false).unwrap_or_default();
    let open_signals = storage
        .list_evolution_signals(None, Some("open"), 20)
        .unwrap_or_default();
    let pending_existing: HashSet<(String, String)> = storage
        .list_evolution_proposals(Some("pending"), 200)
        .unwrap_or_default()
        .into_iter()
        .map(|p| (p.kind, p.target_key))
        .collect();
    let already_improved_scripts: HashSet<String> = storage
        .list_evolution_proposals(Some("applied"), 200)
        .unwrap_or_default()
        .into_iter()
        .filter(|p| p.kind == "script_improve")
        .map(|p| p.target_key)
        .collect();

    let mut candidates: Vec<(NewEvolutionProposal, Option<i64>)> = Vec::new();
    let mut llm_error: Option<String> = None;

    for sk in &existing_skills {
        if let Some(reason) = is_hollow_or_stub_skill(skill_dir, sk) {
            let body = read_skill_body(skill_dir, &sk.name).unwrap_or_default();
            candidates.push((
                NewEvolutionProposal {
                    kind: "skill_prune".into(),
                    target_key: sk.name.clone(),
                    title: format!("清理冗余碎片 Skill：`{}` [{}]", sk.name, sk.domain),
                    rationale: format!("防膨胀自动盘点：{reason}。"),
                    evidence: json!({ "skill_name": sk.name, "domain": sk.domain, "reason": reason }),
                    before_text: body,
                    after_text: String::new(),
                    payload: json!({ "name": sk.name }),
                    source_task_id: task_id,
                },
                None,
            ));
        }
    }

    if let Some(prov) = provider {
        match try_llm_portfolio_proposals(
            prov,
            storage,
            skill_dir,
            &existing_skills,
            &verifiers,
            &scripts,
            &tool_stats,
            &missing_skills,
            &open_signals,
            task_id,
        )
        .await
        {
            Ok(llm_props) => candidates.extend(llm_props),
            Err(err) => {
                llm_error = Some(err);
                candidates.extend(collect_deterministic_fallback_candidates(
                    &tool_stats,
                    &scripts,
                    &missing_skills,
                    &existing_skill_names,
                    &already_improved_scripts,
                    task_id,
                ));
            }
        }
    } else {
        candidates.extend(collect_deterministic_fallback_candidates(
            &tool_stats,
            &scripts,
            &missing_skills,
            &existing_skill_names,
            &already_improved_scripts,
            task_id,
        ));
    }

    let mut created = Vec::new();
    let mut seen = pending_existing;
    for (cand, source_sig_id) in candidates {
        if matches!(cand.kind.as_str(), "verifier_create" | "verifier_improve")
            && parse_and_validate_yaml_verifier(&cand.after_text).is_err()
        {
            continue;
        }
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
        if created.len() >= 6 {
            break;
        }
    }
    Ok(EvolutionAnalyzeReport { created, llm_error })
}

pub async fn analyze_and_propose(
    storage: &Arc<Storage>,
    skill_dir: &Path,
    provider: Option<&DynProvider>,
    task_id: Option<i64>,
) -> Result<Vec<EvolutionProposal>, String> {
    analyze_and_propose_report(storage, skill_dir, provider, task_id)
        .await
        .map(|r| r.created)
}

/// Convert a single Evolution Radar signal into a smart, Patch-First proposal.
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

    let existing_skills = load_skills(skill_dir);
    let existing_verifiers = storage.list_verifiers(None, false).unwrap_or_default();
    let input = build_smart_proposal_for_signal(
        storage,
        skill_dir,
        provider,
        &sig,
        &existing_skills,
        &existing_verifiers,
    )
    .await?;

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

async fn build_smart_proposal_for_signal(
    storage: &Arc<Storage>,
    skill_dir: &Path,
    provider: Option<&DynProvider>,
    sig: &EvolutionSignal,
    existing_skills: &[SkillMeta],
    existing_verifiers: &[safeguard_storage::funnel::VerifierRecord],
) -> Result<NewEvolutionProposal, String> {
    let domain = normalize_domain(&sig.domain);
    let sample_finding = sig
        .sample_finding_id
        .and_then(|fid| storage.get_finding(fid).ok().flatten());

    // Find canonical existing skill in the same domain so we prefer `skill_improve` (Patch-First!) over creating new files
    let domain_skills: Vec<&SkillMeta> = existing_skills
        .iter()
        .filter(|s| normalize_domain(&s.domain) == domain && is_hollow_or_stub_skill(skill_dir, s).is_none())
        .collect();
    let domain_verifiers: Vec<Value> = existing_verifiers
        .iter()
        .filter(|v| normalize_domain(&v.domain) == domain)
        .map(|v| {
            json!({
                "id": v.id,
                "name": v.name,
                "kind": v.kind,
                "runs": v.run_count,
                "live": v.live_count,
                "dead": v.dead_count,
            })
        })
        .collect();

    // 1. With LLM configured: let the Architect choose the smartest non-bloating action!
    let mut llm_failure: Option<String> = None;
    if let Some(prov) = provider {
        let primary_skill = domain_skills.first().copied();
        let primary_skill_body = primary_skill
            .and_then(|s| read_skill_body(skill_dir, &s.name).ok())
            .unwrap_or_default();

        let sys = format!(
            "你是 Safeguard 自我进化架构师。针对单条进化雷达信号，结合当前领域已有 Skill 与 Verifier 清单，产出**1 条最精准、零废话、防膨胀**的改进提案。\n\
             【防膨胀铁律】：\n\
             1. 若信号是具体 Key/服务形态且可用 HTTP 只读探测验活：输出 `verifier_create`（或 `verifier_improve`），`after_text` 必须是严格合法的纯 YAML Verifier。\n\
             {YAML_VERIFIER_SCHEMA_HINT}\n\
             2. 若信号是高死链率或方法论缺口，且该领域已有核心 Skill：**必须优先输出 `skill_improve`** 在现有 Skill 正文上增量补强，严禁新建重复碎片 Skill！\n\
             3. 仅返回单个 JSON 对象（不要 markdown 包裹）：\n\
                {{\"kind\":\"verifier_create|verifier_improve|skill_improve|script_create|script_improve|prompt_improve|skill_create\",\"target_key\":\"...\",\"title\":\"...\",\"rationale\":\"...\",\"after_text\":\"...\",\"payload\":{{}}}}"
        );

        let prompt = json!({
            "signal": {
                "id": sig.id,
                "domain": domain,
                "signal_kind": sig.signal_kind,
                "signature": sig.signature,
                "title": sig.title,
                "detail": sig.detail,
                "suggested_direction": sig.suggested_direction,
                "hit_count": sig.hit_count,
                "est_tokens_savable": sig.est_tokens_savable,
            },
            "sample_finding": sample_finding.as_ref().map(|f| json!({
                "title": f.title,
                "vuln_type": f.vuln_type,
                "summary": f.summary,
            })),
            "existing_domain_verifiers": domain_verifiers,
            "existing_domain_skills": domain_skills.iter().map(|s| json!({"name": s.name, "description": s.description})).collect::<Vec<_>>(),
            "primary_skill_for_patch": primary_skill.map(|s| json!({"name": s.name, "current_content": primary_skill_body.chars().take(2400).collect::<String>()})),
        })
        .to_string();

        let req = LlmRequest {
            system: sys,
            messages: vec![Message::user(prompt)],
            tools: Vec::new(),
            max_tokens: None,
            session_id: Some(format!("evo-smart-sig-{}", sig.id)),
        };

        match prov.complete(&req).await {
            Err(e) => {
                tracing::warn!(signal_id = sig.id, error = %e, "propose_from_signal LLM call failed");
                llm_failure = Some(format!("LLM 调用失败: {e}"));
            }
            Ok(resp) => {
                let raw = resp.message.text();
                let Some(obj) = extract_json_object(&raw) else {
                    let preview: String = raw.chars().take(220).collect();
                    tracing::warn!(signal_id = sig.id, preview = %preview, "propose_from_signal returned non-JSON output");
                    llm_failure = Some("LLM 未返回合法 JSON 对象".into());
                    // fall through to Patch-First fallback / explicit error
                    return finalize_or_fallback_signal(
                        skill_dir,
                        domain,
                        domain_skills.first().copied(),
                        sig,
                        llm_failure,
                    );
                };
                let kind = obj.get("kind").and_then(|v| v.as_str()).unwrap_or("");
                let title = obj.get("title").and_then(|v| v.as_str()).unwrap_or("");
                let after_raw = obj.get("after_text").and_then(|v| v.as_str()).unwrap_or("");
                if title.trim().is_empty() || after_raw.trim().is_empty() {
                    llm_failure = Some("LLM 返回提案缺少 title 或 after_text".into());
                } else if !matches!(
                    kind,
                    "verifier_create"
                        | "verifier_improve"
                        | "skill_improve"
                        | "skill_create"
                        | "script_create"
                        | "script_improve"
                        | "prompt_improve"
                ) {
                    llm_failure = Some(format!("LLM 返回不支持的提案类型: `{kind}`"));
                } else {
                    let mut after_text =
                        if matches!(kind, "verifier_create" | "verifier_improve") {
                            strip_code_fences(after_raw)
                        } else {
                            after_raw.trim().to_string()
                        };
                    let mut valid = true;
                    if matches!(kind, "verifier_create" | "verifier_improve") {
                        if let Err(yaml_err) = parse_and_validate_yaml_verifier(&after_text) {
                            // 1-shot YAML self-repair attempt
                            if let Some(repaired_yaml) =
                                try_repair_verifier_yaml(prov, sig.id, &after_text, &yaml_err).await
                            {
                                after_text = repaired_yaml;
                            } else {
                                tracing::warn!(
                                    signal_id = sig.id,
                                    error = %yaml_err,
                                    "verifier YAML validation failed even after repair"
                                );
                                llm_failure = Some(format!("YAML Verifier 校验失败: {yaml_err}"));
                                valid = false;
                            }
                        }
                    } else if after_text.len() < 40 {
                        llm_failure = Some("提案正文过短（< 40 字符）".into());
                        valid = false;
                    }

                    if valid {
                        let target_key = if matches!(kind, "verifier_create" | "verifier_improve") {
                            parse_and_validate_yaml_verifier(&after_text)
                                .map(|s| s.id)
                                .unwrap_or_else(|_| {
                                    sanitize_key(
                                        obj.get("target_key")
                                            .and_then(|v| v.as_str())
                                            .unwrap_or(""),
                                    )
                                })
                        } else {
                            sanitize_key(
                                obj.get("target_key")
                                    .and_then(|v| v.as_str())
                                    .unwrap_or(primary_skill.map(|s| s.name.as_str()).unwrap_or("")),
                            )
                        };
                        let before_text = if kind == "skill_improve" {
                            read_skill_body(skill_dir, &target_key).unwrap_or_default()
                        } else {
                            String::new()
                        };
                        let mut payload =
                            obj.get("payload").cloned().unwrap_or_else(|| json!({}));
                        if let Some(m) = payload.as_object_mut() {
                            m.insert("source_signal_id".into(), json!(sig.id));
                            m.insert("domain".into(), json!(domain));
                        }
                        return Ok(NewEvolutionProposal {
                            kind: kind.to_string(),
                            target_key,
                            title: title.trim().to_string(),
                            rationale: obj
                                .get("rationale")
                                .and_then(|v| v.as_str())
                                .unwrap_or(&sig.suggested_direction)
                                .to_string(),
                            evidence: json!({
                                "source_signal_id": sig.id,
                                "signal_kind": sig.signal_kind,
                                "signature": sig.signature,
                                "hit_count": sig.hit_count,
                                "synthesized_by": "llm_portfolio_architect",
                            }),
                            before_text,
                            after_text,
                            payload,
                            source_task_id: sig.sample_task_id,
                        });
                    }
                }
            }
        }
    }

    finalize_or_fallback_signal(
        skill_dir,
        domain,
        domain_skills.first().copied(),
        sig,
        llm_failure,
    )
}

async fn try_repair_verifier_yaml(
    prov: &DynProvider,
    signal_id: i64,
    bad_yaml: &str,
    validation_err: &str,
) -> Option<String> {
    let req = LlmRequest {
        system: format!(
            "你是 YAML Verifier 修复器。下面这份声明式 YAML Verifier 校验未通过，请仅输出修复后的纯 YAML 正文（不要 markdown 代码块或额外解释）：\n{YAML_VERIFIER_SCHEMA_HINT}"
        ),
        messages: vec![Message::user(format!(
            "校验错误信息：{validation_err}\n\n原始 YAML 草案：\n{bad_yaml}"
        ))],
        tools: Vec::new(),
        max_tokens: None,
        session_id: Some(format!("evo-yaml-repair-{signal_id}")),
    };
    let resp = prov.complete(&req).await.ok()?;
    let candidate = strip_code_fences(&resp.message.text());
    parse_and_validate_yaml_verifier(&candidate).ok()?;
    Some(candidate)
}

fn finalize_or_fallback_signal(
    skill_dir: &Path,
    domain: &str,
    target_skill: Option<&SkillMeta>,
    sig: &EvolutionSignal,
    llm_failure: Option<String>,
) -> Result<NewEvolutionProposal, String> {
    // Patch-First deterministic fallback (NO stub creation!) when an existing canonical domain skill applies
    if sig.signal_kind == "high_noise_detector"
        && let Some(target_sk) = target_skill
    {
        let cur = read_skill_body(skill_dir, &target_sk.name).unwrap_or_default();
        let addendum = format!(
            "\n\n## 降噪护栏（来自雷达 #{}）\n- {}\n- 上报候选前务必先调用 `run_verifier` 排除已知失效/零余额凭据与静态样例。\n",
            sig.id, sig.detail
        );
        if !cur.contains(&sig.detail) {
            return Ok(NewEvolutionProposal {
                kind: "skill_improve".into(),
                target_key: target_sk.name.clone(),
                title: format!(
                    "修补现有 Skill `{}`：收敛高死链噪音（来源雷达 #{}）",
                    target_sk.name, sig.id
                ),
                rationale: format!(
                    "遵循防膨胀原则，直接补强已有领域 Skill `{}` 而非新建碎片文件。",
                    target_sk.name
                ),
                evidence: json!({ "source_signal_id": sig.id, "domain": domain }),
                before_text: cur.clone(),
                after_text: format!("{}{}", cur.trim_end(), addendum),
                payload: json!({ "name": target_sk.name, "source_signal_id": sig.id }),
                source_task_id: sig.sample_task_id,
            });
        }
    }

    if let Some(reason) = llm_failure {
        Err(format!("方向 #{}（{}）合成失败：{reason}", sig.id, sig.signature))
    } else {
        Err(format!(
            "方向 #{}（{}）需要激活 LLM 模型进行智能方案合成，或该方向无须新建冗余文件（已开启防膨胀拦截）",
            sig.id, sig.signature
        ))
    }
}

#[allow(clippy::too_many_arguments)]
async fn try_llm_portfolio_proposals(
    provider: &DynProvider,
    storage: &Storage,
    skill_dir: &Path,
    existing_skills: &[SkillMeta],
    verifiers: &[safeguard_storage::funnel::VerifierRecord],
    scripts: &[safeguard_storage::orchestration_ext::CustomTool],
    tool_stats: &[safeguard_storage::platform_ext::ToolStatRow],
    missing_skills: &[safeguard_storage::orchestration_ext::MissingSkillRow],
    open_signals: &[EvolutionSignal],
    task_id: Option<i64>,
) -> Result<Vec<(NewEvolutionProposal, Option<i64>)>, String> {
    let sys = format!(
        "你是 Safeguard 首席自我进化架构师。你将审视平台当前的全部 Skills、纯 Rust/YAML Verifiers、复用脚本与进化雷达信号，给出 **0~4 条含金量最高、零废话的演进提案**（若系统已收敛可返回 `[]`）。\n\
         【核心原则（严控膨胀）】：\n\
         1. **优先修补现有资产（Patch-First）**：若某领域已有核心 Skill（如 `ai-key-valuation`、`api-recon`），优先使用 `skill_improve` 增量增强，严禁为同类问题再造碎片 Skill。\n\
         2. **主动清理冗余（Prune-First）**：若发现重复/重叠/空洞 Skill 或 0 次调用的僵尸脚本，果断输出 `skill_prune` 或 `script_prune`。\n\
         3. **优先沉淀 0-Token YAML Verifier**：对高频 `secret:*` / 明确 HTTP 探测缺口，输出严格合法的 `verifier_create`。\n\
         {YAML_VERIFIER_SCHEMA_HINT}\n\
         4. 若某提案解决了一条雷达信号，必须在 `source_signal_id` 字段填入该信号 ID 以便审批后自动闭环。\n\
         只返回 JSON 数组：[{{\"kind\":\"verifier_create|verifier_improve|skill_improve|skill_prune|script_prune|prompt_improve|skill_create|workflow_tune\",\"target_key\":\"...\",\"title\":\"...\",\"rationale\":\"...\",\"source_signal_id\":null,\"after_text\":\"...\",\"payload\":{{}}}}]"
    );

    let skills_inventory: Vec<Value> = existing_skills
        .iter()
        .map(|s| {
            let len = read_skill_body(skill_dir, &s.name).map(|b| b.len()).unwrap_or(0);
            json!({
                "name": s.name,
                "domain": s.domain,
                "bytes": len,
                "description": s.description,
            })
        })
        .collect();

    let verifiers_inventory: Vec<Value> = verifiers
        .iter()
        .map(|v| {
            json!({
                "id": v.id,
                "domain": v.domain,
                "kind": v.kind,
                "runs": v.run_count,
                "live": v.live_count,
                "dead": v.dead_count,
            })
        })
        .collect();

    let scripts_inventory: Vec<Value> = scripts
        .iter()
        .map(|s| {
            json!({
                "key": s.key,
                "source": s.source,
                "use_count": s.use_count,
                "success_count": s.success_count,
                "description": s.description,
            })
        })
        .collect();

    let signals_brief: Vec<Value> = open_signals
        .iter()
        .take(12)
        .map(|s| {
            let sample = s
                .sample_finding_id
                .and_then(|fid| storage.get_finding(fid).ok().flatten())
                .map(|f| json!({"title": f.title, "vuln_type": f.vuln_type}));
            json!({
                "id": s.id,
                "domain": s.domain,
                "kind": s.signal_kind,
                "signature": s.signature,
                "title": s.title,
                "hit_count": s.hit_count,
                "est_tokens_savable": s.est_tokens_savable,
                "sample": sample,
            })
        })
        .collect();

    let prompt = json!({
        "task_id": task_id,
        "skills_count": existing_skills.len(),
        "skills": skills_inventory,
        "verifiers": verifiers_inventory,
        "scripts": scripts_inventory,
        "top_radar_signals": signals_brief,
        "tool_stats": tool_stats.iter().take(12).collect::<Vec<_>>(),
        "missing_skills": missing_skills.iter().take(6).collect::<Vec<_>>(),
    })
    .to_string();

    let req = LlmRequest {
        system: sys,
        messages: vec![Message::user(prompt)],
        tools: Vec::new(),
        max_tokens: None,
        session_id: Some("evolution-portfolio-architect".into()),
    };
    let resp = tokio::time::timeout(Duration::from_secs(120), provider.complete(&req))
        .await
        .map_err(|_| "LLM 进化架构师调用超时（120s）".to_string())?
        .map_err(|e| {
            tracing::warn!(error = %e, "evolution portfolio architect LLM call failed");
            format!("LLM 进化架构师调用失败: {e}")
        })?;
    let raw = resp.message.text();
    let arr_val = extract_json_array(&raw).ok_or_else(|| {
        let preview: String = raw.chars().take(240).collect();
        tracing::warn!(preview = %preview, "evolution portfolio architect returned non-array response");
        "LLM 进化架构师返回格式异常（未解析到 JSON 数组）".to_string()
    })?;
    let arr = arr_val
        .as_array()
        .ok_or_else(|| "LLM 进化架构师返回值不是 JSON 数组".to_string())?;
    let mut out = Vec::new();
    for item in arr.iter().take(5) {
        let Some(kind) = item.get("kind").and_then(|v| v.as_str()) else {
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
                | "script_prune"
                | "skill_create"
                | "skill_improve"
                | "skill_prune"
                | "workflow_tune"
                | "verifier_create"
                | "verifier_improve"
        ) {
            continue;
        }
        let target_key_raw = item
            .get("target_key")
            .and_then(|v| v.as_str())
            .unwrap_or("");
        let target_key = sanitize_key(target_key_raw);
        if target_key.is_empty() && kind != "workflow_tune" {
            continue;
        }
        // Protect core skills from accidental pruning
        if kind == "skill_prune" && PROTECTED_CORE_SKILLS.contains(&target_key.as_str()) {
            continue;
        }
        let after_raw = item
            .get("after_text")
            .and_then(|v| v.as_str())
            .unwrap_or("");
        let mut after_text = if matches!(kind, "verifier_create" | "verifier_improve") {
            strip_code_fences(after_raw)
        } else {
            after_raw.trim().to_string()
        };
        if matches!(kind, "verifier_create" | "verifier_improve")
            && let Err(e) = parse_and_validate_yaml_verifier(&after_text)
        {
            if let Some(repaired) =
                repair_portfolio_verifier_yaml(provider, &target_key, &after_text, &e).await
            {
                tracing::info!(target_key = %target_key, "portfolio verifier YAML auto-repaired");
                after_text = repaired;
            } else {
                tracing::warn!(target_key = %target_key, error = %e, "portfolio verifier YAML rejected");
                continue;
            }
        }
        let source_sig_id = item.get("source_signal_id").and_then(|v| v.as_i64());
        let before_text = if matches!(kind, "skill_improve" | "skill_prune") {
            read_skill_body(skill_dir, &target_key).unwrap_or_default()
        } else {
            item.get("before_text")
                .and_then(|v| v.as_str())
                .unwrap_or("")
                .to_string()
        };
        let mut payload = item.get("payload").cloned().unwrap_or_else(|| json!({}));
        if let Some(sid) = source_sig_id
            && let Some(m) = payload.as_object_mut()
        {
            m.insert("source_signal_id".into(), json!(sid));
        }

        out.push((
            NewEvolutionProposal {
                kind: kind.to_string(),
                target_key,
                title: title.trim().to_string(),
                rationale: item
                    .get("rationale")
                    .and_then(|v| v.as_str())
                    .unwrap_or("")
                    .to_string(),
                evidence: json!({
                    "source": "llm_portfolio_architect",
                    "source_signal_id": source_sig_id,
                }),
                before_text,
                after_text,
                payload,
                source_task_id: task_id,
            },
            source_sig_id,
        ));
    }
    Ok(out)
}

async fn repair_portfolio_verifier_yaml(
    provider: &DynProvider,
    target_key: &str,
    bad_yaml: &str,
    err_msg: &str,
) -> Option<String> {
    let prompt = format!(
        "请修复下面校验失败的 Safeguard YAML 验证器定义（只输出修复后的完整纯 YAML 文本，不要输出解释或多余文本）：\n\n\
         ## 校验报错\n{err_msg}\n\n\
         ## 原始 YAML\n```yaml\n{bad_yaml}\n```\n\n\
         ## 目标 Schema\n{YAML_VERIFIER_SCHEMA_HINT}"
    );
    let req = LlmRequest {
        system: "你是 Safeguard YAML Verifier 语法与 Schema 修复器，仅输出严格合法的纯 YAML。".into(),
        messages: vec![Message::user(prompt)],
        tools: Vec::new(),
        max_tokens: None,
        session_id: Some(format!("evolution-yaml-repair-{target_key}")),
    };
    let resp = tokio::time::timeout(Duration::from_secs(45), provider.complete(&req))
        .await
        .ok()?
        .ok()?;
    let fixed = strip_code_fences(&resp.message.text());
    parse_and_validate_yaml_verifier(&fixed).ok()?;
    Some(fixed)
}

/// Apply multiple proposals (or all pending proposals when `ids` is empty & `all_pending == true`) in one click.
pub fn apply_evolution_proposals_batch(
    storage: &Storage,
    skill_dir: &Path,
    ids: &[i64],
    all_pending: bool,
) -> BatchApplyResult {
    let target_ids: Vec<i64> = if all_pending || ids.is_empty() {
        storage
            .list_evolution_proposals(Some("pending"), 100)
            .unwrap_or_default()
            .into_iter()
            .map(|p| p.id)
            .collect()
    } else {
        ids.to_vec()
    };

    let mut applied = Vec::new();
    let mut failed = Vec::new();
    for id in target_ids {
        match apply_evolution_proposal(storage, skill_dir, id) {
            Ok(prop) => applied.push(prop),
            Err(error) => failed.push(BatchApplyFailure { id, error }),
        }
    }
    BatchApplyResult { applied, failed }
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
        "script_prune" => {
            let key = sanitize_key(&prop.target_key);
            if key.is_empty() {
                return Err("提案缺少有效的脚本 key".into());
            }
            let _ = storage.delete_custom_tool(&key).map_err(|e| e.to_string())?;
        }
        "skill_create" | "skill_improve" => {
            let clean = sanitize_key(&prop.target_key);
            if clean.is_empty() {
                return Err("提案缺少有效的 Skill 名称".into());
            }
            let dir = skill_dir.join(&clean);
            std::fs::create_dir_all(&dir).map_err(|e| format!("create skill dir: {e}"))?;
            let domain = prop
                .payload
                .get("domain")
                .and_then(|v| v.as_str())
                .map(normalize_domain)
                .unwrap_or("general");
            let content = if prop.after_text.trim_start().starts_with("---") {
                prop.after_text.clone()
            } else {
                format!(
                    "---\nname: {clean}\ndomain: {domain}\ndescription: {}\n---\n\n{}",
                    prop.title, prop.after_text
                )
            };
            std::fs::write(dir.join("SKILL.md"), content)
                .map_err(|e| format!("write SKILL.md: {e}"))?;
        }
        "skill_prune" => {
            let clean = sanitize_key(&prop.target_key);
            if clean.is_empty() || PROTECTED_CORE_SKILLS.contains(&clean.as_str()) {
                return Err(format!("拒绝删除受保护核心 Skill: `{clean}`"));
            }
            let canon_root = std::fs::canonicalize(skill_dir)
                .map_err(|e| format!("canonicalize skill_dir: {e}"))?;
            let target = skill_dir.join(&clean);
            if target.exists() {
                let canon_target = std::fs::canonicalize(&target)
                    .map_err(|e| format!("canonicalize target skill: {e}"))?;
                if !canon_target.starts_with(&canon_root) || canon_target == canon_root {
                    return Err("skill prune path escape blocked".into());
                }
                std::fs::remove_dir_all(&canon_target)
                    .map_err(|e| format!("remove skill dir: {e}"))?;
            }
        }
        "verifier_create" | "verifier_improve" => {
            let spec = parse_and_validate_yaml_verifier(&prop.after_text)
                .map_err(|e| format!("YAML Verifier 校验失败: {e}"))?;
            let id = spec.id.clone();
            if safeguard_verifier::BUILTIN_RUST_VERIFIERS
                .iter()
                .any(|b| b.id == id)
            {
                return Err(format!("拒绝用 YAML 覆盖内置纯 Rust 验证器 `{id}`"));
            }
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
            if let Ok(signals) = storage.list_evolution_signals(None, None, 100) {
                for s in signals {
                    if s.linked_proposal_id == Some(prop.id)
                        || s.signature.ends_with(&format!(":{id}"))
                    {
                        let _ =
                            storage.update_evolution_signal_status(s.id, "resolved", Some(prop.id));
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

fn strip_code_fences(raw: &str) -> String {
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

fn extract_json_object(raw: &str) -> Option<Value> {
    let cleaned = strip_code_fences(raw);
    if let Ok(v) = serde_json::from_str::<Value>(cleaned.trim())
        && v.is_object()
    {
        return Some(v);
    }
    let start = cleaned.find('{')?;
    let end = cleaned.rfind('}')?;
    if end <= start {
        return None;
    }
    serde_json::from_str::<Value>(&cleaned[start..=end])
        .ok()
        .filter(|v| v.is_object())
}

fn extract_json_array(raw: &str) -> Option<Value> {
    let cleaned = strip_code_fences(raw);
    if let Ok(v) = serde_json::from_str::<Value>(cleaned.trim())
        && v.is_array()
    {
        return Some(v);
    }
    let start = cleaned.find('[')?;
    let end = cleaned.rfind(']')?;
    if end <= start {
        return None;
    }
    serde_json::from_str::<Value>(&cleaned[start..=end])
        .ok()
        .filter(|v| v.is_array())
}

#[cfg(test)]
mod tests {
    use super::*;

    #[test]
    fn repairs_corrupted_pipefail_before_shebang_and_hardens_idempotently() {
        let corrupted = "set -o pipefail\nset -o pipefail\nset -o pipefail\n#!/bin/bash\necho \"$1\"\n";
        let repaired = repair_corrupted_pipefail_shebang(corrupted).expect("should repair");
        assert_eq!(repaired, "#!/bin/bash\nset -o pipefail\necho \"$1\"\n");
        assert!(harden_shell_script(&repaired, "bash").is_none());

        let clean_bash = "#!/usr/bin/env bash\ncurl -s \"$1\"\n";
        let hardened = harden_shell_script(clean_bash, "bash").expect("should insert after shebang");
        assert_eq!(hardened, "#!/usr/bin/env bash\nset -o pipefail\ncurl -s \"$1\"\n");
        assert!(harden_shell_script(&hardened, "bash").is_none());

        let py_corrupted = "set -o pipefail\n#!/usr/bin/env python3\nimport sys\nprint(sys.argv)\n";
        let py_fixed = repair_corrupted_pipefail_shebang(py_corrupted).expect("should strip pipefail from py");
        assert_eq!(py_fixed, "#!/usr/bin/env python3\nimport sys\nprint(sys.argv)\n");
        assert!(is_python_script("bash", &py_fixed));
        assert!(harden_shell_script(&py_fixed, "bash").is_none());

        let sh_script = "#!/bin/sh\necho ok\n";
        assert!(harden_shell_script(sh_script, "sh").is_none());
    }

    #[tokio::test]
    async fn repair_portfolio_verifier_yaml_recovers_invalid_escape_and_missing_classify() {
        use futures_util::future::BoxFuture;
        use safeguard_llm::{LlmError, LlmProvider, LlmResponse, Usage};

        struct MockYamlRepairProvider {
            fixed_yaml: String,
            calls: std::sync::Arc<std::sync::Mutex<usize>>,
        }
        impl LlmProvider for MockYamlRepairProvider {
            fn complete<'a>(
                &'a self,
                req: &'a LlmRequest,
            ) -> BoxFuture<'a, Result<LlmResponse, LlmError>> {
                Box::pin(async move {
                    *self.calls.lock().unwrap() += 1;
                    assert!(req.tools.is_empty());
                    assert!(req.messages[0].text().contains("校验报错"));
                    Ok(LlmResponse {
                        message: Message::assistant_text(&self.fixed_yaml),
                        usage: Usage::default(),
                        stop_reason: "stop".into(),
                    })
                })
            }
        }

        let bad_yaml = "id: demo_key\nname: Demo\ndomain: ai-llm\ndescription: d\nmatch:\n  secret_regex: \"sk-\\d+\"\nsteps:\n  - id: probe\n    method: GET\n    url: \"https://api.example.com/v1/models\"\n";
        let err = parse_and_validate_yaml_verifier(bad_yaml).unwrap_err();
        let valid_yaml = "```yaml\nid: demo_key\nname: Demo\ndomain: ai-llm\ndescription: d\nmatch:\n  secret_regex: 'sk-[0-9]+'\n  requires_secret: true\n  requires_base_url: false\nsteps:\n  - id: probe\n    method: GET\n    url: \"https://api.example.com/v1/models\"\n    headers:\n      Authorization: \"Bearer {{secret}}\"\n    timeout_secs: 8\nclassify:\n  - when: \"steps.probe.status == 200\"\n    liveness: live\n    value_tier: P1\n    summary: \"Live credential\"\n```".to_string();

        let calls = std::sync::Arc::new(std::sync::Mutex::new(0));
        let prov: DynProvider = std::sync::Arc::new(MockYamlRepairProvider {
            fixed_yaml: valid_yaml,
            calls: calls.clone(),
        });

        let repaired = repair_portfolio_verifier_yaml(&prov, "demo_key", bad_yaml, &err)
            .await
            .expect("should repair invalid yaml");
        assert_eq!(*calls.lock().unwrap(), 1);
        assert!(parse_and_validate_yaml_verifier(&repaired).is_ok());
    }
}
