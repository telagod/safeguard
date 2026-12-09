use std::collections::{HashMap, HashSet};
use std::path::Path;

use safeguard_core::skills::{SkillMeta, load_skills};
use safeguard_llm::ToolDef;
use safeguard_storage::Storage;
use safeguard_storage::orchestration_ext::AgentRecord;
use serde::Serialize;
use serde_json::{Value, json};

use crate::retester::retest_tool_defs;
use crate::tools::{main_agent_tool_defs, planner_tool_defs, worker_tool_defs};

#[derive(Debug, Clone, Serialize)]
pub struct CapabilityGroupMeta {
    pub key: &'static str,
    pub label: &'static str,
    pub description: &'static str,
    pub tools: &'static [&'static str],
}

pub const CAPABILITY_GROUPS: &[CapabilityGroupMeta] = &[
    CapabilityGroupMeta {
        key: "shell",
        label: "受控沙箱命令行",
        description: "在 cgroup v2 沙箱与任务工作区中执行短命令、长连接交互 Shell 与读写工作区文件。",
        tools: &[
            "Bash",
            "shell_open",
            "shell_send",
            "shell_read",
            "shell_close",
            "workspace_list",
            "workspace_read",
            "workspace_write",
        ],
    },
    CapabilityGroupMeta {
        key: "web",
        label: "HTTP、静态测绘与端口探测",
        description: "发起 HTTP/HTTPS 请求、纯 Rust JS/MPA/路由测绘（零 Python）、确定性验活与并发端口探测。",
        tools: &[
            "web_fetch",
            "js_harvest",
            "mpa_spider",
            "route_extract",
            "run_verifier",
            "tcp_probe",
            "shodan_host_lookup",
            "wayback_cdx",
            "compute_totp",
        ],
    },
    CapabilityGroupMeta {
        key: "assets",
        label: "资产管理与分类归属",
        description: "按 8 大专业分类检索资产、写入新资产、标注处置状态与管理企业归属范围。",
        tools: &[
            "query_assets",
            "insert_assets",
            "update_asset_triage",
            "list_companies",
            "add_company_scope",
            "add_task_scope",
            "list_untested_assets",
        ],
    },
    CapabilityGroupMeta {
        key: "explore_plan",
        label: "自主规划与调度图",
        description: "读取探索态势、维护共享 Todo、派发去重意图、纠偏/终止 Worker 并证明目标。",
        tools: &[
            "graph_overview",
            "list_goals",
            "node_detail",
            "expand_digest",
            "spawn_intent",
            "prove_goal",
            "list_running_workers",
            "steer_worker",
            "kill_worker",
            "todo_read",
            "todo_write",
            "set_goals",
            "set_constraints",
            "add_hint",
        ],
    },
    CapabilityGroupMeta {
        key: "explore_work",
        label: "发现上报与轨迹协作",
        description: "沉淀经工具验证的事实、上报高可信漏洞、委派专家复验并检索同类 Worker 执行轨迹。",
        tools: &[
            "record_fact",
            "report_finding",
            "get_finding",
            "update_finding_intel",
            "run_verifier",
            "lookup_secret_provenance",
            "wayback_cdx",
            "compute_totp",
            "report_capability_gap",
            "search_worker_traces",
            "get_worker_trace",
            "delegate_agent",
        ],
    },
    CapabilityGroupMeta {
        key: "traffic",
        label: "代理流量检视与留痕",
        description: "检索 MITM 代理录制流量、分段读取大正文、反查关联战果并将关键请求钉选到漏洞。",
        tools: &[
            "traffic_search",
            "traffic_get",
            "traffic_blob",
            "bind_finding_traffic",
            "get_finding",
            "lookup_secret_provenance",
        ],
    },
    CapabilityGroupMeta {
        key: "dispatch",
        label: "任务调度与协同",
        description: "查看任务列表、指派指定 Agent 处理资产/目标、联动协作专家，并支持继续/唤醒、暂停/恢复/停止任务及触发复测。",
        tools: &[
            "list_tasks",
            "dispatch_task",
            "continue_task",
            "control_task",
            "list_agents",
            "get_finding",
            "retest_finding",
            "update_finding_intel",
            "sync_task_briefing",
            "delegate_agent",
            "delegate_parallel",
        ],
    },
    CapabilityGroupMeta {
        key: "scripts",
        label: "脚本库复用与沉淀",
        description: "检索复用脚本库并把跑通的高效脚本自动沉淀为可复用的标准工具。",
        tools: &["list_scripts", "save_reusable_script"],
    },
    CapabilityGroupMeta {
        key: "skills",
        label: "Skill 手册读写",
        description: "读取安全测试 Skill 指南，或在发现能力缺口时自动创建/完善 Skill 文档。",
        tools: &["list_skills", "read_skill", "save_skill"],
    },
    CapabilityGroupMeta {
        key: "report",
        label: "人话简报与漏洞汇总",
        description: "查看已确认漏洞与资产，触发单漏洞实测复验，委派专家核验并生成含完整明文战利品的大白话行动简报。",
        tools: &[
            "list_reports",
            "generate_action_report",
            "sync_task_briefing",
            "list_findings",
            "get_finding",
            "lookup_secret_provenance",
            "retest_finding",
            "update_finding_intel",
            "delegate_agent",
        ],
    },
    CapabilityGroupMeta {
        key: "collaboration",
        label: "多 Agent 协同联动",
        description: "查询团队专家名录，按需串行或并行委派子任务给其他专业 Agent 并回收结构化结论。",
        tools: &["list_agents", "delegate_agent", "delegate_parallel"],
    },
    CapabilityGroupMeta {
        key: "evolution",
        label: "系统自我进化",
        description: "复盘工具失败率、高频命令与缺失 Skill，提交提示词、脚本或流程进化提案。",
        tools: &["analyze_evolution", "propose_evolution", "report_capability_gap"],
    },
    CapabilityGroupMeta {
        key: "retest",
        label: "漏洞复测裁决",
        description: "独立复现验证漏洞/战利品当前可用性并提交 reproducible / fixed / inconclusive 结论。",
        tools: &["submit_retest_verdict", "get_finding", "lookup_secret_provenance", "retest_finding", "run_verifier", "compute_totp", "list_skills", "read_skill", "report_capability_gap"],
    },
];

fn tool_def(name: &str, description: &str, parameters: Value) -> ToolDef {
    ToolDef {
        name: name.to_string(),
        description: description.to_string(),
        parameters,
    }
}

pub fn extra_platform_tool_defs() -> Vec<ToolDef> {
    vec![
        tool_def(
            "list_tasks",
            "列出近期扫描与分析任务及其状态、轮次和绑定 Agent。",
            json!({"type":"object","properties":{"limit":{"type":"integer"}}}),
        ),
        tool_def(
            "dispatch_task",
            "新建并启动任务，指派给特定 Agent 处理指定资产 ID、专业分类或目标描述。",
            json!({
                "type":"object",
                "required":["goal"],
                "properties":{
                    "title":{"type":"string"},
                    "goal":{"type":"string"},
                    "agent_key":{"type":"string"},
                    "asset_ids":{"type":"array","items":{"type":"integer"}},
                    "category":{"type":"string"},
                    "only_unprocessed":{"type":"boolean"},
                    "collection_ids":{"type":"array","items":{"type":"integer"}},
                    "max_workers":{"type":"integer"}
                }
            }),
        ),
        tool_def(
            "continue_task",
            "唤醒并继续执行任意任务（支持 paused/stopped/completed/failed/timeout/running 状态）：向任务追加目标/战略提示，清理过期超时线并立即启动 Planner 与 Workers。",
            json!({
                "type":"object",
                "properties":{
                    "task_id":{"type":"integer","description":"目标任务 ID，对话已绑定任务时可省略"},
                    "instruction":{"type":"string","description":"需要补充或纠偏的新指令、新目标或下一步验证方向"},
                    "max_workers":{"type":"integer","description":"可选调整该任务的并发 Worker 数 (1-64)"}
                }
            }),
        ),
        tool_def(
            "get_finding",
            "按 finding_id 读取单条漏洞/战利品的完整详情（含未打码 evidence、report_md、proof_traffic_id、关联流量列表与最新复测结论）。",
            json!({
                "type":"object",
                "required":["finding_id"],
                "properties":{
                    "finding_id":{"type":"integer","description":"战果/漏洞 ID"}
                }
            }),
        ),
        tool_def(
            "retest_finding",
            "对指定漏洞/战利品执行实时无害复测，核验当前是否真实可用并返回完整明文证据（reproducible/fixed/inconclusive）。",
            json!({
                "type":"object",
                "required":["finding_id"],
                "properties":{
                    "finding_id":{"type":"integer"},
                    "note":{"type":"string","description":"可选复测要点或指定验证方式"}
                }
            }),
        ),
        tool_def(
            "control_task",
            "控制指定任务的运行状态（pause / resume / stop）。",
            json!({
                "type":"object",
                "required":["task_id","action"],
                "properties":{
                    "task_id":{"type":"integer"},
                    "action":{"type":"string","enum":["pause","resume","stop"]}
                }
            }),
        ),
        tool_def(
            "list_agents",
            "列出系统内所有已注册 Agent 及其角色、启用状态与能力组合。",
            json!({"type":"object","properties":{}}),
        ),
        tool_def(
            "delegate_agent",
            "在当前会话/任务中同步委派子任务给另一个专业 Agent（如 retester / worker / reporter / 自定义专家）执行，并等待其返回完整实测结果；支持附带上下文与特定战果 finding_ids。",
            json!({
                "type":"object",
                "required":["agent_key","task"],
                "properties":{
                    "agent_key":{"type":"string","description":"目标协作 Agent 的 key（不可与当前自身相同）"},
                    "task":{"type":"string","description":"交给目标 Agent 执行的具体子任务说明"},
                    "context":{"type":"string","description":"可选补充上下文、约束或已有关键线索"},
                    "finding_ids":{"type":"array","items":{"type":"integer"},"description":"可选需重点聚焦的战果 ID 列表"},
                    "max_turns":{"type":"integer","description":"可选限制该委派子任务最大轮次 (2-20，交互对话内默认≤12轮、上限14轮)"}
                }
            }),
        ),
        tool_def(
            "delegate_parallel",
            "并行委派 1~6 个互相独立的子任务给多位专家 Agent 同时执行，并汇总全部返回结论（部分失败不影响其他分支结果）。",
            json!({
                "type":"object",
                "required":["tasks"],
                "properties":{
                    "tasks":{
                        "type":"array",
                        "minItems":1,
                        "maxItems":6,
                        "items":{
                            "type":"object",
                            "required":["agent_key","task"],
                            "properties":{
                                "agent_key":{"type":"string"},
                                "task":{"type":"string"},
                                "context":{"type":"string"},
                                "finding_ids":{"type":"array","items":{"type":"integer"}},
                                "max_turns":{"type":"integer","description":"可选限制该委派子任务最大轮次 (2-20，交互对话内默认≤12轮、上限14轮)"}
                            }
                        }
                    }
                }
            }),
        ),
        tool_def(
            "list_scripts",
            "检索可复用脚本库，优先查找现有脚本复用而非每次手写新命令。",
            json!({"type":"object","properties":{"category":{"type":"string"},"query":{"type":"string"}}}),
        ),
        tool_def(
            "save_reusable_script",
            "将已验证有效的脚本沉淀进复用脚本库，供后续任务与所有 Agent 直接调用。",
            json!({
                "type":"object",
                "required":["key","name","script_body"],
                "properties":{
                    "key":{"type":"string","description":"唯一英文 key（不要带 custom__ 前缀，系统会自动添加）"},
                    "name":{"type":"string"},
                    "description":{"type":"string"},
                    "category":{"type":"string"},
                    "language":{"type":"string","enum":["bash","python","sh"]},
                    "script_body":{"type":"string"},
                    "command_template":{"type":"string"},
                    "params_schema_json":{"type":"string"},
                    "timeout_seconds":{"type":"integer"},
                    "tags":{"type":"array","items":{"type":"string"}}
                }
            }),
        ),
        tool_def(
            "save_skill",
            "创建或更新内置 Skill 指导手册（SKILL.md），沉淀方法论与排查流程。",
            json!({
                "type":"object",
                "required":["name","content"],
                "properties":{
                    "name":{"type":"string"},
                    "content":{"type":"string"}
                }
            }),
        ),
        tool_def(
            "update_asset_triage",
            "批量更新资产的专业分类、处置状态（unprocessed/processing/done/ignored）或标签。",
            json!({
                "type":"object",
                "required":["asset_ids"],
                "properties":{
                    "asset_ids":{"type":"array","items":{"type":"integer"}},
                    "category":{"type":"string"},
                    "triage_status":{"type":"string","enum":["unprocessed","processing","done","ignored"]},
                    "tags":{"type":"array","items":{"type":"string"}}
                }
            }),
        ),
        tool_def(
            "list_reports",
            "列出近期生成的「人话行动简报」，支持按状态（unread/read/archived）筛选。",
            json!({"type":"object","properties":{"status":{"type":"string"},"limit":{"type":"integer"}}}),
        ),
        tool_def(
            "generate_action_report",
            "为指定任务或一组资产生成大白话战利品简报（优先汇报已复测可用的完整明文战利品，禁止打码脱敏；若只传 task_id 且省略正文段落，会自动拉取全部高优发现并生成简报）。",
            json!({
                "type":"object",
                "properties":{
                    "task_id":{"type":"integer"},
                    "asset_ids":{"type":"array","items":{"type":"integer"}},
                    "title":{"type":"string"},
                    "risk_level":{"type":"string","enum":["critical","high","medium","low","info"]},
                    "retest_candidates":{"type":"boolean","description":"生成前是否自动先实测复验 Top 候选战利品"},
                    "what_is_it":{"type":"string"},
                    "what_can_it_do":{"type":"string"},
                    "how_to_use":{"type":"string"},
                    "next_steps":{"type":"string"}
                }
            }),
        ),
        tool_def(
            "update_finding_intel",
            "回写战果/漏洞的最新实测状态、配额/限流边界、实际能力说明与横向筛出的关联资源清单，并默认同步更新所属任务的活体主简报（revision + 1）。",
            json!({
                "type":"object",
                "required":["finding_id"],
                "properties":{
                    "finding_id":{"type":"integer","description":"待更新的战果/漏洞 ID"},
                    "liveness":{"type":"string","enum":["live","limited","exhausted","revoked","unreachable","unverified"],"description":"最新存活与可用性状态：live=满血可用，limited=可用但低配额/限流/区域受限，exhausted=额度耗尽，revoked=已吊销/失效"},
                    "value_tier":{"type":"string","enum":["P0","P1","P2","P3"],"description":"调整后的实战价值分级"},
                    "status":{"type":"string","enum":["open","confirmed","fixed","false_positive","ignored"]},
                    "quota_summary":{"type":"string","description":"一句话配额与限流结论（例如：部署级低配额，仅限区域调用或已近上限）"},
                    "capability_note":{"type":"string","description":"更新后的实际权限与能力说明"},
                    "verify_proof":{"type":"string","description":"实测返回证据摘要"},
                    "verify_cmd":{"type":"string","description":"更新后的可直接执行验证命令"},
                    "related_resources":{"type":"array","items":{"type":"string"},"description":"同订阅/同租户/关联面筛选出的资源账号或端点列表"},
                    "sync_briefing":{"type":"boolean","description":"是否立即增量同步关联主简报（默认 true）"},
                    "change_summary":{"type":"string","description":"本轮同步到简报的变更说明"}
                }
            }),
        ),
        tool_def(
            "sync_task_briefing",
            "增量更新当前任务或指定战果所属的唯一活体主简报（revision + 1），同步本轮对话确认的边界变化、能力修正或验证命令，不新建重复简报。",
            json!({
                "type":"object",
                "properties":{
                    "report_id":{"type":"integer"},
                    "task_id":{"type":"integer"},
                    "finding_id":{"type":"integer"},
                    "change_summary":{"type":"string","description":"一句话描述本版相对上一版的核心变更"},
                    "capability_override":{"type":"string"},
                    "verify_proof_override":{"type":"string"},
                    "verify_cmd_override":{"type":"string"}
                }
            }),
        ),
        tool_def(
            "analyze_evolution",
            "检查工具错误热点、高频命令与缺失 Skill 统计，识别自我优化机会。",
            json!({"type":"object","properties":{"task_id":{"type":"integer"}}}),
        ),
        tool_def(
            "propose_evolution",
            "向自我进化队列提交一条提示词优化、脚本沉淀或 Skill 补充提案。",
            json!({
                "type":"object",
                "required":["kind","target_key","title","rationale"],
                "properties":{
                    "kind":{"type":"string","enum":["prompt_improve","script_create","script_improve","skill_create","skill_improve","workflow_tune"]},
                    "target_key":{"type":"string"},
                    "title":{"type":"string"},
                    "rationale":{"type":"string"},
                    "before_text":{"type":"string"},
                    "after_text":{"type":"string"},
                    "payload":{"type":"object"}
                }
            }),
        ),
    ]
}

pub fn all_builtin_tool_defs() -> Vec<ToolDef> {
    let mut seen = HashSet::new();
    let mut out = Vec::new();
    for def in worker_tool_defs()
        .into_iter()
        .chain(planner_tool_defs())
        .chain(main_agent_tool_defs())
        .chain(retest_tool_defs())
        .chain(extra_platform_tool_defs())
    {
        if seen.insert(def.name.clone()) {
            out.push(def);
        }
    }
    out
}

pub fn capability_groups_catalog() -> Value {
    let all_defs: HashMap<String, ToolDef> = all_builtin_tool_defs()
        .into_iter()
        .map(|d| (d.name.clone(), d))
        .collect();
    let groups: Vec<Value> = CAPABILITY_GROUPS
        .iter()
        .map(|g| {
            let tool_details: Vec<Value> = g
                .tools
                .iter()
                .map(|t| {
                    let desc = all_defs
                        .get(*t)
                        .map(|d| d.description.as_str())
                        .unwrap_or("");
                    json!({ "name": t, "description": desc })
                })
                .collect();
            json!({
                "key": g.key,
                "label": g.label,
                "description": g.description,
                "tools": g.tools,
                "tool_details": tool_details,
            })
        })
        .collect();
    Value::Array(groups)
}

pub fn sanitize_tool_part(s: &str) -> String {
    s.chars()
        .map(|c| {
            if c.is_ascii_alphanumeric() || c == '_' || c == '-' {
                c
            } else {
                '_'
            }
        })
        .collect()
}

/// Reject comment-only / echo-only placeholder scripts that do not perform real work.
pub fn is_placeholder_script_body(body: &str, command_template: &str) -> bool {
    let tpl = command_template.trim();
    if !tpl.is_empty() && !tpl.contains("{{script}}") {
        return false;
    }
    let non_comment: Vec<&str> = body
        .lines()
        .map(str::trim)
        .filter(|l| !l.is_empty() && !l.starts_with('#'))
        .collect();
    if non_comment.is_empty() {
        return true;
    }
    const MARKERS: &[&str] = &[
        "仅作占位",
        "方法论脚本",
        "非可执行",
        "打法清单",
        "用法见注释",
    ];
    if non_comment.len() <= 2 && MARKERS.iter().any(|m| body.contains(m)) {
        return true;
    }
    non_comment.len() <= 2
        && non_comment.iter().all(|line| {
            let has_shell_exec = line.contains('|')
                || line.contains("$(")
                || line.contains('`')
                || line.contains('>')
                || line.contains(';')
                || line.contains("&&")
                || line.contains("||");
            if has_shell_exec {
                return false;
            }
            let lower = line.to_ascii_lowercase();
            lower == "echo"
                || lower == "true"
                || lower == ":"
                || lower.starts_with("echo ")
                || lower.starts_with("printf ")
                || lower.starts_with(": ")
                || lower.starts_with("true ")
                || lower.starts_with("exit ")
                || lower.starts_with("pass")
                || lower.starts_with("return")
        })
}

pub fn resolve_tools_for_agent(storage: &Storage, agent: &AgentRecord) -> Vec<ToolDef> {
    let mut allowed: HashSet<String> = HashSet::new();
    for gk in &agent.tool_groups {
        if let Some(grp) = CAPABILITY_GROUPS.iter().find(|g| g.key == gk) {
            for &t in grp.tools {
                allowed.insert(t.to_string());
            }
        }
    }
    for t in &agent.tools {
        if !t.trim().is_empty() {
            allowed.insert(t.trim().to_string());
        }
    }

    let mut defs: Vec<ToolDef> = all_builtin_tool_defs()
        .into_iter()
        .filter(|d| allowed.contains(&d.name))
        .collect();

    // Pluggable reusable scripts
    let all_scripts = agent.scripts.iter().any(|s| s == "*");
    let script_set: HashSet<&str> = agent.scripts.iter().map(|s| s.as_str()).collect();
    if (all_scripts || !script_set.is_empty())
        && let Ok(tools) = storage.list_custom_tools()
    {
        for t in tools {
            if !t.enabled || is_placeholder_script_body(&t.script_body, &t.command_template) {
                continue;
            }
            if !all_scripts && !script_set.contains(t.key.as_str()) {
                continue;
            }
            let schema = serde_json::from_str(&t.params_schema_json)
                .unwrap_or_else(|_| json!({"type":"object","properties":{}}));
            let clean_key = safeguard_storage::orchestration_ext::normalize_custom_tool_key(&t.key);
            defs.push(ToolDef {
                name: format!("custom__{}", sanitize_tool_part(&clean_key)),
                description: format!("[复用脚本:{}] {}", t.name, t.description),
                parameters: schema,
            });
        }
    }

    // Pluggable MCP servers
    let all_mcp = agent.mcp_servers.iter().any(|s| s == "*");
    let mcp_set: HashSet<&str> = agent.mcp_servers.iter().map(|s| s.as_str()).collect();
    if (all_mcp || !mcp_set.is_empty())
        && let Ok(tools) = storage.list_mcp_tools(None)
    {
        for t in tools {
            if !all_mcp && !mcp_set.contains(t.server_name.as_str()) {
                continue;
            }
            let schema = serde_json::from_str(&t.schema_json)
                .unwrap_or_else(|_| json!({"type":"object","properties":{}}));
            defs.push(ToolDef {
                name: format!(
                    "mcp__{}__{}",
                    sanitize_tool_part(&t.server_name),
                    sanitize_tool_part(&t.name)
                ),
                description: format!("[MCP:{}] {}", t.server_name, t.description),
                parameters: schema,
            });
        }
    }

    defs
}

pub fn resolve_skills_for_agent(skill_dir: &Path, agent: &AgentRecord) -> Vec<SkillMeta> {
    let all = load_skills(skill_dir);
    if agent.skills.iter().any(|s| s == "*") {
        return all;
    }
    if agent.skills.is_empty() {
        return Vec::new();
    }
    let set: HashSet<&str> = agent.skills.iter().map(|s| s.as_str()).collect();
    all.into_iter()
        .filter(|m| set.contains(m.name.as_str()))
        .collect()
}
