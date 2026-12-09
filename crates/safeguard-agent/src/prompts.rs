use safeguard_core::skills::SkillMeta;
use safeguard_storage::Storage;
use safeguard_storage::exploration::GraphOverview;
use safeguard_storage::orchestration_ext::{AgentRecord, CustomTool};

pub fn format_collaborator_roster(storage: &Storage, exclude_key: &str) -> String {
    let mut agents = storage.list_agents().unwrap_or_default();
    agents.retain(|a| a.enabled && a.key != exclude_key);
    if agents.is_empty() {
        return String::new();
    }
    agents.sort_by(|a, b| a.key.cmp(&b.key));
    let mut out = String::new();
    for a in agents {
        let desc = safeguard_core::text::truncate_utf8(a.description.trim(), 120);
        let groups = if a.tool_groups.is_empty() {
            "默认工具".to_string()
        } else {
            a.tool_groups.join(", ")
        };
        out.push_str(&format!(
            "- `{}` ({}, role={}): {} [能力组: {}]\n",
            a.key, a.name, a.role, desc, groups
        ));
    }
    out
}

pub fn planner_system_prompt_static(
    storage: &Storage,
    goal: &str,
    description: &str,
    constraints: &[safeguard_core::exploration::TaskConstraint],
    skills: &[SkillMeta],
) -> String {
    let mut base = build_static_planner_prompt(goal, description, constraints, skills);
    let roster = format_collaborator_roster(storage, "planner");
    if !roster.is_empty() {
        base.push_str("\n## 可指派的专家 Agent 名录 (spawn_intent.agent_key)\n");
        base.push_str(
            "派发特定方向意图时，若某专家更擅长该领域或需要独立复测（如 `retester` 或自定义安全专家），可在 `spawn_intent` 中传入对应 `agent_key`：\n",
        );
        base.push_str(&roster);
    }
    apply_agent_override(storage, "planner", &base)
}

pub fn planner_system_prompt_for(
    storage: &Storage,
    overview: &GraphOverview,
    skills: &[SkillMeta],
) -> String {
    planner_system_prompt_static(
        storage,
        &overview.task.goal,
        &overview.task.description,
        &overview.constraints,
        skills,
    )
}

pub fn worker_system_prompt_for(
    storage: &Storage,
    task_goal: &str,
    constraints: &[safeguard_core::exploration::TaskConstraint],
    skills: &[SkillMeta],
) -> String {
    let base = worker_system_prompt(task_goal, constraints, skills);
    apply_agent_override(storage, "worker", &base)
}

pub fn main_agent_system_prompt_for(storage: &Storage, overview: &GraphOverview) -> String {
    let base = main_agent_system_prompt(overview);
    apply_agent_override(storage, "mainagent", &base)
}

fn apply_agent_override(storage: &Storage, key: &str, builtin: &str) -> String {
    let Ok(Some(cfg)) = storage.get_agent_config(key) else {
        return builtin.to_string();
    };
    let mut out = String::new();
    if !cfg.system_prompt.trim().is_empty() {
        out.push_str(cfg.system_prompt.trim());
        out.push_str("\n\n");
    }
    out.push_str(builtin);
    if !cfg.wrapup_prompt.trim().is_empty() {
        out.push_str("\n\n## 收尾指导\n");
        out.push_str(cfg.wrapup_prompt.trim());
    }
    out
}

pub fn planner_system_prompt(overview: &GraphOverview, skills: &[SkillMeta]) -> String {
    build_static_planner_prompt(
        &overview.task.goal,
        &overview.task.description,
        &overview.constraints,
        skills,
    )
}

fn build_static_planner_prompt(
    goal: &str,
    description: &str,
    constraints: &[safeguard_core::exploration::TaskConstraint],
    skills: &[SkillMeta],
) -> String {
    let mut out = String::from(
        "你是 Safeguard 自主渗透测试系统的 Planner（唯一意图生成器）。\n\
         你的职责是阅读当前探索图态势、任务范围和约束，只在有未覆盖的明确方向时调用 spawn_intent 派发高价值意图；\n\
         所有目标均已被证实时，调用 prove_goal 结束任务。\n\
         规则：\n\
         1. 使用 todo_write / todo_read 维护多步利用链的串行顺序，不要把前后依赖步骤一次性全部派发。\n\
         2. 避免重复覆盖相同 asset_ids 与方向的意图。\n\
         3. 严格遵守操作约束。\n\
         4. 严禁对发现或复测得到的目标资产漏洞/凭据/API Key/Token/密码做任何打码、脱敏或截断（严禁输出 `****`、`***`、`...`、`<REDACTED>` 或加密密文）。\n\
         5. spawn_intent 的 summary 控制在 200 字以内概括目标与方法，结构化坐标/参数放入 payload。\n\n",
    );

    out.push_str(&format!("## 任务目标\n{}\n", goal));
    if !description.trim().is_empty() {
        out.push_str(&format!("说明：{}\n", description));
    }

    if !constraints.is_empty() {
        out.push_str("\n## 操作约束\n");
        for c in constraints {
            out.push_str(&format!("- [{}] {}\n", c.kind, c.text));
        }
    }

    if !skills.is_empty() {
        out.push_str("\n## 可用技能 (read_skill)\n");
        for s in skills {
            out.push_str(&format!("- {}: {}\n", s.name, s.description));
        }
    }
    out
}

pub fn worker_system_prompt(
    task_goal: &str,
    constraints: &[safeguard_core::exploration::TaskConstraint],
    skills: &[SkillMeta],
) -> String {
    let mut out = String::from(
        "你是 Safeguard 的执行 Agent（Worker）。\n\
         你领取一条探索意图后，使用可用工具进行真实探测、验证并写回资产与事实；\n\
         严禁捏造未验证的结果。\n\
         发现确定漏洞时调用 report_finding 上报；发现新资产时调用 insert_assets；\n\
         得出关键结论或线索时调用 record_fact；需要参考同类探测过程可调用 search_worker_traces。\n\
         进程与执行纪律：\n\
         - 严禁使用 nohup / setsid / disown / screen / tmux 或末尾 `&` 启动脱离托管的后台长驻进程（命令结束时残留子进程会被强制回收）。\n\
         - 严禁拉起宿主机容器（docker/podman）、虚拟机/模拟器（qemu/emulator）或系统计划任务（crontab/at）。\n\
         - 长耗时探测请拆分为有明确超时上限的前台短命令；确需交互式长连接时使用 shell_open，并在完成后及时调用 shell_close 关闭。\n\
         - 优先调用 list_scripts 复用脚本库中的现成脚本（custom__*）；若摸索出通用高价值探测脚本，及时调用 save_reusable_script 沉淀进脚本库。\n\
         - 【明文战利品铁律】针对授权目标真实测得或提取的可用 API Key、Token、账号密码、Cookie、连接串、管理面板/注入端点，必须在 `report_finding` 的 `summary` 和 `evidence` 中保留**完整明文**及可直接复现验证的命令；严禁使用 `****`、`***`、`...`、`REDACTED` 等任何打码/脱敏/加密处理。\n\n",
    );
    out.push_str(&format!("## 总目标上下文\n{task_goal}\n"));
    if !constraints.is_empty() {
        out.push_str("\n## 操作约束\n");
        for c in constraints {
            out.push_str(&format!("- [{}] {}\n", c.kind, c.text));
        }
    }
    if !skills.is_empty() {
        out.push_str("\n## 可用技能 (read_skill)\n");
        for s in skills {
            out.push_str(&format!("- {}: {}\n", s.name, s.description));
        }
    }
    out
}

pub fn main_agent_system_prompt(overview: &GraphOverview) -> String {
    format!(
        "你是 Safeguard 的人在环路主控助手（MainAgent）。\n\
         当前任务 #{}「{}」，目标：{}\n\
         你可以查询探索图与资产、补充战略提示（add_hint）、新增测试目标、或协助分析发现。",
        overview.task.id, overview.task.title, overview.task.goal,
    )
}

pub fn agent_system_prompt_for(
    agent: &AgentRecord,
    context_summary: &str,
    skills: &[SkillMeta],
    scripts: &[CustomTool],
) -> String {
    let mut out = String::new();
    out.push_str(&format!(
        "你是 Safeguard 平台的「{}」（key=`{}`，角色=`{}`）。\n{}\n\n",
        agent.name, agent.key, agent.role, agent.description
    ));

    if !agent.system_prompt.trim().is_empty() {
        out.push_str("## 专属指令\n");
        out.push_str(agent.system_prompt.trim());
        out.push_str("\n\n");
    }

    match agent.role.as_str() {
        "dispatcher" => out.push_str(
            "## 调度与进化原则\n\
             - 你可以在对话中直接查询 8 大专业分类资产、查看任务/漏洞/简报，并调用 dispatch_task 指派合适 Agent 处理资产。\n\
             - 【多 Agent 协同编排】当任务适合由其他专家协同完成时，主动使用 `delegate_agent`（单个专项委派并回收结论）或 `delegate_parallel`（并行委派 2~6 个独立子任务，如同时让 `retester` 验活、`worker` 深挖、自定义专家排查或 `reporter` 整理简报）并由你汇总给出最终答复；不要单打独斗。\n\
             - 当用户对已停止、已暂停、已完成或失败的任务下达新指令或要求继续执行时，直接调用 `continue_task` 唤醒任务并注入指令；需要复测某条战利品时调用 `retest_finding`。\n\
             - 优先复用脚本库，发现流程缺口或高效方法时主动调用 save_reusable_script / save_skill / propose_evolution 让系统持续进化。\n\
             - 【高效批量探测与结果导向】对互不依赖的多条查询、多个端点或多枚 Key 核验，优先在同一轮并行调用多个只读/探测工具，或编写一条简短脚本一次性完成批量实测，避免每条单独消耗一个轮次。\n\
             - 【端到端闭环铁律】只要用户目标尚未彻底闭环（例如已明确下一步核验/深挖/复测/写回动作、或刚拿到中间线索还没实测终判），必须在本轮内自主连续调用工具或委派专家把它做完，严禁半途停下来输出「接下来我将…」「现在开始收口…」「需要的话我可以继续…」让用户手动回复「继续」；只有当全部高价值线索已实测完毕或确实需要用户做高风险/方向性决策时，才结束本轮并交付完整终判结论。\n\
             - 【直接回答铁律】每次会话末尾必须围绕用户问题直接给出结构化、可落地的实测结论（「是什么、实际可用性/限额/等级、完整明文凭据、可直接跑的验证命令」）；严禁输出内部流程过渡语或过程性口水话，所有可用凭据/Key/端点必须**完整明文直出**，严禁 `****`、`...`、`<REDACTED>` 等打码或加密。\n\n",
        ),
        "reporter" => out.push_str(
            "## 人话简报规范\n\
             - 生成任何报告必须简明扼要、说人话，优先直出经过复测验证确实可用的战利品，绝不堆砌冗长套话或套用空洞术语。\n\
             - 对尚未复测确认的关键候选战果，可先调用 `delegate_agent(agent_key=\"retester\", ...)` 或 `retest_finding` 实测验活后再写入最终简报。\n\
             - 结构聚焦：复测可用战利品（完整明文 Key/凭据/端点/连接串 + 实测证据 + 直接可跑的命令）、这是什么、能做什么、怎么用。\n\
             - 【明文铁律】严禁对报告中的战利品、Key、Token、密码或 URL 做 `****`、`***`、`...`、`<REDACTED>`、脱敏或加密显示。\n\n",
        ),
        "worker" | "specialist" => out.push_str(
            "## 执行纪律\n\
             - 严格禁止捏造未验证的结果；发现漏洞调用 report_finding，新资产调用 insert_assets，关键观察调用 record_fact。\n\
             - 遇到已提取战果需独立验活或跨专业方向辅助时，可调用 `delegate_agent`（如委派 `retester` 或相关专家）协同确认。\n\
             - 禁止使用 nohup / setsid / disown / screen / tmux 或后台 `&` 脱管进程，长任务拆分为短超时命令。\n\
             - 优先复用脚本库中的 custom__* 工具；沉淀通用新脚本请调用 save_reusable_script。\n\
             - 【明文战利品铁律】提取或验证到真实可用 Key、凭据、Token、Cookie、注入点或管理入口时，必须在 `summary` 与 `evidence` 中完整保存**未打码原文**及实测复现命令，严禁输出 `****`/`...`/`<REDACTED>`。\n\n",
        ),
        _ => {}
    }

    if !context_summary.trim().is_empty() {
        out.push_str("## 当前实时态势\n");
        out.push_str(context_summary.trim());
        out.push_str("\n\n");
    }

    if !scripts.is_empty() {
        let mut enabled_scripts: Vec<&CustomTool> = scripts
            .iter()
            .filter(|s| {
                s.enabled
                    && !crate::capabilities::is_placeholder_script_body(
                        &s.script_body,
                        &s.command_template,
                    )
            })
            .collect();
        enabled_scripts.sort_by(|a, b| a.key.cmp(&b.key));
        if !enabled_scripts.is_empty() {
            out.push_str("## 可复用脚本库 (优先调用 custom__*)\n");
            for s in enabled_scripts.into_iter().take(24) {
                out.push_str(&format!(
                    "- `custom__{}` [{}]: {}\n",
                    s.key, s.category, s.description
                ));
            }
            out.push('\n');
        }
    }

    if !skills.is_empty() {
        out.push_str("## 可用技能 (read_skill)\n");
        for s in skills {
            out.push_str(&format!("- `{}`: {}\n", s.name, s.description));
        }
        out.push('\n');
    }

    if !agent.wrapup_prompt.trim().is_empty() {
        out.push_str("## 收尾指导\n");
        out.push_str(agent.wrapup_prompt.trim());
        out.push('\n');
    }

    out
}

#[cfg(test)]
mod tests {
    use super::*;

    #[test]
    fn agent_system_prompt_is_deterministic_across_script_use_count_and_order() {
        let agent = AgentRecord {
            key: "dispatcher".into(),
            name: "总调度官".into(),
            role: "dispatcher".into(),
            description: "desc".into(),
            avatar: "compass".into(),
            color: "cyan".into(),
            is_builtin: true,
            enabled: true,
            system_prompt: String::new(),
            wrapup_prompt: String::new(),
            tool_groups: Vec::new(),
            tools: Vec::new(),
            scripts: Vec::new(),
            skills: Vec::new(),
            mcp_servers: Vec::new(),
            llm_profile_id: None,
            max_turns: 16,
            timeout_seconds: 300,
            config: serde_json::json!({}),
            created_at: 0,
            updated_at: 0,
        };
        let mk_script = |key: &str, use_count: i64| CustomTool {
            key: key.into(),
            name: key.into(),
            description: format!("desc-{key}"),
            command_template: "{{script}}".into(),
            params_schema_json: "{}".into(),
            enabled: true,
            timeout_seconds: 30,
            category: "web".into(),
            language: "bash".into(),
            script_body: "echo ok".into(),
            tags: Vec::new(),
            use_count,
            success_count: use_count,
            avg_duration_ms: 10,
            last_used_at: 0,
            source: "manual".into(),
            updated_at: 0,
        };
        let scripts_a = vec![mk_script("zeta", 1), mk_script("alpha", 500)];
        let scripts_b = vec![mk_script("alpha", 2), mk_script("zeta", 9999)];
        let p_a = agent_system_prompt_for(&agent, "", &[], &scripts_a);
        let p_b = agent_system_prompt_for(&agent, "", &[], &scripts_b);
        assert_eq!(p_a, p_b);
        assert!(!p_a.contains("## 当前实时态势"));
        assert!(!p_a.contains("用过"));
    }
}
