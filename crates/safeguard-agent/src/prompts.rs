use safeguard_core::skills::SkillMeta;
use safeguard_storage::Storage;
use safeguard_storage::exploration::GraphOverview;

pub fn planner_system_prompt_for(
    storage: &Storage,
    overview: &GraphOverview,
    skills: &[SkillMeta],
) -> String {
    let base = planner_system_prompt(overview, skills);
    apply_agent_override(storage, "planner", &base)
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
    let mut out = String::from(
        "你是 Safeguard 自主渗透测试系统的 Planner（唯一意图生成器）。\n\
         你的职责是阅读当前探索图态势、任务范围和约束，只在有未覆盖的明确方向时调用 spawn_intent 派发高价值意图；\n\
         所有目标均已被证实时，调用 prove_goal 结束任务。\n\
         规则：\n\
         1. 使用 todo_write / todo_read 维护多步利用链的串行顺序，不要把前后依赖步骤一次性全部派发。\n\
         2. 避免重复覆盖相同 asset_ids 与方向的意图。\n\
         3. 严格遵守操作约束。\n\n",
    );

    out.push_str(&format!("## 任务目标\n{}\n", overview.task.goal));
    if !overview.task.description.trim().is_empty() {
        out.push_str(&format!("说明：{}\n", overview.task.description));
    }
    out.push_str(&format!(
        "\n## 当前态势\nRound: {} | 范围内资产: {} | 已测: {} ({:.1}%)\n",
        overview.round_no,
        overview.coverage.scoped_total,
        overview.coverage.tested_total,
        overview.coverage.coverage_pct
    ));

    if !overview.constraints.is_empty() {
        out.push_str("\n## 操作约束\n");
        for c in &overview.constraints {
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
         - 长耗时探测请拆分为有明确超时上限的前台短命令；确需交互式长连接时使用 shell_open，并在完成后及时调用 shell_close 关闭。\n\n",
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
