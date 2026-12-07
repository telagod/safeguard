use safeguard_core::skills::SkillMeta;
use safeguard_storage::Storage;
use safeguard_storage::exploration::GraphOverview;
use safeguard_storage::orchestration_ext::{AgentRecord, CustomTool};

pub fn planner_system_prompt_static(
    storage: &Storage,
    goal: &str,
    description: &str,
    constraints: &[safeguard_core::exploration::TaskConstraint],
    skills: &[SkillMeta],
) -> String {
    let base = build_static_planner_prompt(goal, description, constraints, skills);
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
         3. 严格遵守操作约束。\n\n",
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
         - 优先调用 list_scripts 复用脚本库中的现成脚本（custom__*）；若摸索出通用高价值探测脚本，及时调用 save_reusable_script 沉淀进脚本库。\n\n",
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
         覆盖率：{}/{} ({:.1}%)\n\
         你可以查询探索图与资产、补充战略提示（add_hint）、新增测试目标、或协助分析发现。",
        overview.task.id,
        overview.task.title,
        overview.task.goal,
        overview.coverage.tested_total,
        overview.coverage.scoped_total,
        overview.coverage.coverage_pct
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
             - 优先复用脚本库，发现流程缺口或高效方法时主动调用 save_reusable_script / save_skill / propose_evolution 让系统持续进化。\n\
             - 给用户汇报成果时坚持大白话，只讲「是什么、能做什么、怎么用」。\n\n",
        ),
        "reporter" => out.push_str(
            "## 人话简报规范\n\
             - 生成任何报告必须简明扼要、说人话，绝不堆砌冗长套话或套用空洞术语。\n\
             - 结构聚焦三件事：这是什么（本质）、能做什么（实际价值/影响）、怎么用（可复制的命令或 URL）。\n\n",
        ),
        "worker" | "specialist" => out.push_str(
            "## 执行纪律\n\
             - 严格禁止捏造未验证的结果；发现漏洞调用 report_finding，新资产调用 insert_assets，关键观察调用 record_fact。\n\
             - 禁止使用 nohup / setsid / disown / screen / tmux 或后台 `&` 脱管进程，长任务拆分为短超时命令。\n\
             - 优先复用脚本库中的 custom__* 工具；沉淀通用新脚本请调用 save_reusable_script。\n\n",
        ),
        _ => {}
    }

    if !context_summary.trim().is_empty() {
        out.push_str("## 当前实时态势\n");
        out.push_str(context_summary.trim());
        out.push_str("\n\n");
    }

    if !scripts.is_empty() {
        out.push_str("## 可复用脚本库 (优先调用 custom__*)\n");
        for s in scripts.iter().take(24) {
            if !s.enabled {
                continue;
            }
            out.push_str(&format!(
                "- `custom__{}` [{} | 用过{}次]: {}\n",
                s.key, s.category, s.use_count, s.description
            ));
        }
        out.push('\n');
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
