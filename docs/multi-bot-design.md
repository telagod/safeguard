# safeguard-next 多 Bot 架构设计（第一期）

状态：已获主人确认（2026-12-29），第一期实施中。

## 1. 目标与定位

参考 Orca 的 Bot 模型（bot.json / SOUL / MEMORY / Home Chat / Items / worker / mail / 主人审批），把 safeguard-next 的「主对话 Agent + 单一主管 Agent」双层角色演进为：

- **取消独立的主对话 Agent**。每个 **Bot** 都是统一的角色：既能直接和主人对话（SSE 流式回复），也能在后台被生命周期事件唤醒、推进名下 Item、创建/调度/纠偏沙箱任务 run。
- **扁平二层结构**：
  - **总管 Bot（Chief Bot，默认且初始唯一启用）**：拥有全局视角，唯一能通过 `create_bot` 工具申请创建专家 Bot（默认需主人审批一次），可给其它 Bot 分派 Item / handoff。
  - **专家 Bot（Expert Bots）**：按专业模板或自定义 SOUL 工作（如侦察、Web 漏洞验证、凭据与情报、报告复盘）。**不能创建其它 Bot**，只能把任务 handoff 给其它 Bot 或向总管请求增援。
- **Worker 仍是 strict runner 沙箱 run**：后台执行单元完全复用现有 `next/manager.Manager`（协议 3 租约、`run_isolation=required`、独立网络与出口审计、`kernel/orch` 自治循环、独立验证器），不引入宿主机无沙箱的后台 agent。

## 2. Orca 概念映射

| Orca 概念 | safeguard-next 实现 |
|---|---|
| bot.json / SOUL.md | `v2_bots` 表（name、role_template、soul、model_profile_id、autonomy、max_concurrent_runs 等）；SOUL 支持主人编辑，代码强制的安全底线不可被 SOUL 覆盖 |
| MEMORY.md | 复用 `v2_agent_memory`（`agent` 键为 `bot:<bot_id>`）；工具 `memory_add` / `memory_forget` / `memory_list` 读写；服务端强制：单行、≤300 字、禁存明文密钥（匹配 `sk-` 等模式拒绝）、每 bot 最多 200 条 |
| Home Chat / 话题 chat | `v2_chats.bot_id` 关联归属 Bot；每个 Bot 创建时自动生成一个 `kind='home'` 的 Home Chat；前端 `/chat` 左侧按 Bot 分组切换对话 |
| Items | `v2_items.bot_id`（负责推进该目标的 Bot）与 `origin_bot`（发起审批/任务来源 Bot）、`handoff_count`（防踢皮球计数） |
| 后台持续推进 | `v2_wakeups.agent` 存 `bot:<bot_id>`；事件触发（run 终态、loot、bot 邮件、审批解决、主人指令）唤醒对应 Bot；同一 Bot 的聊天 turn 与后台 wakeup turn 共用一把互斥锁，保证不并发写同一 session |
| 跨 bot mail / handoff | 新表 `v2_bot_messages`（from_bot、to_bot、kind: handoff/question/reply/report、item_id、body、refs、hops、requires_action、status） |

## 3. 调度与安全边界（全部代码强制，不靠 LLM 自觉）

1. **繁殖权收敛**：`create_bot` 工具只出现在总管 Bot 的工具表里。调用后生成 `needs_you` Item（`question.action="create_bot"`，参数存 `action_payload`），主人批准后由后端 `ExecuteApprovedAction` **确定性**创建 Bot 行、Home Chat、初始 SOUL，并通知总管。专家 Bot 工具列表中没有 `create_bot`。
2. **唯一执行闸门**：所有 Bot 对 run 的变更操作（`launch_run` / `stop_run` / `extend_run` / `add_scope` / `steer_run` / `update_deny_rules` / `update_profiles`）只能经 `Facade` → 策略检查 → `Manager`。HTTP 层不直接调用 `Manager.Create/Stop/...`（AST 测试持续强制）。手动在 HTTP 界面点「创建」时，受全局 `strict_supervisor_dispatch` 控制：关闭则主人直接授权创建（归属总管 Bot 审计），开启则作为 `operator_instruction` 交给总管 Bot 评审。
3. **每 Bot 自主闸门（bounded 默认）**：Bot 自主 `launch_run` 时，满足任一条件则转 `needs_you` 主人审批，否则直接创建：
   - 需要公网出站（`allow_public_egress=true`）且该 Bot `public_launch_requires_approval=true`（默认 true）；
   - 该 Bot 当前正在运行（`running`/`queued`）的 run 数达到其 `max_concurrent_runs`（专家默认 2，总管默认取全局 `max_concurrent_runs`）；
4. **Manager 出队层硬配额与目标租约**（在 `Manager.scheduleOnce` 强制执行，对任何来源都生效）：
   - **目标主机租约**：一个 queued run 的目标 host（或 scope 里的 host）与任何正在 `running` 的 run 的目标 host 重叠时，本轮跳过不调度（保持 queued 等下一次 tick），防止多个 Bot 同时打同一目标导致 WAF 封禁或基线互相污染。
   - **每 Bot 并发上限**：出队时检查 `bot_id` 对应 Bot 当前 `running` 数是否已达其 `max_concurrent_runs`，达到则跳过该 Bot 的排队任务。
   - 总并发、主机压力、LLM 池冷却背压沿用原有逻辑。
5. **Handoff 防循环**：
   - `handoff_to_bot` 必须关联 Item（可现场创建新 Item）；每次 handoff 使该 Item 的 `handoff_count + 1`；超过 **8** 次自动把 Item 置为 `needs_you` 请求主人裁决，不再投递邮件。
   - `reply_bot` 默认 `requires_action=false`（纯汇报/回执**不触发**对方 LLM 醒来，只落库并在聊天/通知可见）；只有 `requires_action=true` 的提问/追加任务才唤醒接收方，且 `hops` 超过 **6** 跳后拒绝再自动唤醒（提示联系主人）。
   - 邮件内容作为不可信输入经 nonce 信封包裹后才进入接收方上下文。
6. **思考并发**：Bot 轮次内 `PreStep` 限制最大步数（`agents.bot_max_steps`，默认 40 步）。平台**不做 Token 预算闸门**（全自动模式下不限制 LLM 花费；成本仅作为 `v2_llm_usage` 指标观测）。资源约束只针对主机：并发上限、CPU/内存/磁盘压力、目标租约。
7. **SSRF / 沙箱 / 密钥**：`netguard` 校验模型 base_url；沙箱仅 strict runner；情报 key 只留宿主；`model.Get` 只暴露 key hint；`memory_add` 拒绝疑似密钥字符串。

## 4. 官方模板与默认启用

启动迁移时：如果 `v2_bots` 没有任何 `is_chief=true` 的记录，自动创建 **总管 Bot**（`name="chief"`、`title="总管 Bot"`、`role_template="chief"`、`is_chief=true`、`max_concurrent_runs=0` 表示跟随全局并发、SOUL 为总管准则），接管原主管 Bot 的 Home Chat（没有则新建）并把旧 `agent='supervisor'` 的未完成 wakeup 迁移到 `bot:<chief_id>`。

预置模板（在「新建 Bot」与总管 `create_bot` 中可用）：
- `recon`（侦察 Bot）：子域/端口/指纹/攻击面测绘，产出假设与结构化线索，交给漏洞验证 Bot。
- `vuln`（Web 漏洞验证 Bot）：对分配的目标/假设做 PoC 与基线验证、产出已确认战果与证据。
- `intel`（凭据与情报 Bot）：Shodan/FOFA/Web Search 情报收集（宿主侧工具/设置开关控制）与凭据线索整理（默认不外呼验证）。
- `report`（报告与复盘 Bot）：汇总已确认战果、编写/校对报告、归纳经验教训到自身记忆。

## 5. 数据模型变更（全部幂等）

新表：
- `v2_bots`：`id`、`name`(unique)、`title`、`role_template`、`soul`、`model_profile_id`、`is_chief`、`enabled`、`autonomy`、`max_concurrent_runs`、`public_launch_requires_approval`、`state`、`last_summary`、`last_error`、`turns_total`、`created_by`、`created_at`、`updated_at`。
- `v2_bot_messages`：`id`、`from_bot`、`to_bot`、`kind`、`item_id`、`body`、`refs` JSONB、`hops`、`requires_action`、`status`、`created_at`、`done_at`。

加列（`ALTER TABLE ... ADD COLUMN IF NOT EXISTS`）：
- `v2_chats.bot_id TEXT NOT NULL DEFAULT ''`
- `v2_chat_messages.bot_id TEXT NOT NULL DEFAULT ''`（`author` 统一为 `operator` | `bot`，历史 `chat`/`supervisor` 兼容显示）
- `v2_items.bot_id TEXT NOT NULL DEFAULT ''`、`origin_bot TEXT NOT NULL DEFAULT ''`、`handoff_count INT NOT NULL DEFAULT 0`
- `v2_runs.bot_id TEXT NOT NULL DEFAULT ''`

## 6. API 契约（第一期）

Bot 管理：
- `GET /api/bots` → `{ items: BotInfo[], chief_id: string }`（BotInfo 含运行时 `state`、`pending_wakeups`、`active_runs`、配额配置）
- `POST /api/bots` `{name, title, role_template, soul?, model_profile_id?, max_concurrent_runs?, public_launch_requires_approval?, autonomy?}` → 201 `BotInfo`（主人在 UI 创建，直接生效并写审计；专家模板一键填充 SOUL 与并发默认值）
- `GET /api/bots/{id}` → `{ bot: BotInfo, memories: AgentMemory[], items: Item[] }`
- `PATCH /api/bots/{id}` → 修改 title/soul/model_profile_id/enabled/配额/autonomy → `BotInfo`（修改立即生效并写审计）
- `DELETE /api/bots/{id}` → 删除非 chief Bot（禁用chief删除；其活跃 run 不自动杀，可选先由主人停止；为安全仅允许删除没有 running run 的非 chief Bot，或将其置为 disabled 并软删——第一期实现：存在 running/queued run 时返回 409，否则删除 Bot 与消息关联）
- `GET /api/bots/templates` → `{ items: BotTemplate[] }`（4 个官方模板 + custom 的默认参数与 SOUL 预览）
- Bot 记忆：`GET /api/bots/{id}/memories`、`POST /api/bots/{id}/memories` `{fact}`、`DELETE /api/bots/{id}/memories/{memId}`
- Bot 对话：`POST /api/bots/{id}/messages` `{text, chat_id?}` → 202（复用现有 chat 机制：消息落到该 bot 的 `chat_id`（默认它的 Home Chat），立即流式回复并广播到该 chat 的 SSE；支持正文以 `@bot名` 开头路由给指定 bot）。已有 `GET /api/chats` 返回每个 chat 的 `bot_id`，`GET /api/bots/{id}/chats` 便捷返回该 bot 的会话列表。
- Bot 邮件：`GET /api/bots/{id}/messages` → `{ items: BotMail[] }`（发给该 bot 的 handoff/邮件记录）。
- 兼容保留原有 `/api/chats*`（chat 带 `bot_id`）、`/api/items*`（支持 `?bot_id=` 过滤）、`/api/supervisor`（映射到总管 Bot 状态）与 `/api/supervisor/instruct`（投递给总管 Bot）。

## 7. 前端规格（`/chat` 升级为 Bot 工作台）

- 左栏顶部为 **Bots 列表**：图标 + Bot 名/角色 + 状态点（idle/thinking/停用）+ `needs_you` 角标；底部「+ 新建 Bot」弹窗（选官方模板自动填 SOUL/参数，或自定义；选模型渠道、并发上限、预算、自主审批开关）。
- 左栏中部：当前选中 Bot 的会话列表（Home Chat 置顶）+ 当前 Bot 的 Items（或全局 `needs_you` 审批汇总）。
- 中间消息区：Bot 回复显示该 Bot 的名字与角色色标（总管=蓝、侦察=青、漏洞验证=紫、情报=琥珀、报告=绿）；输入框提示可 `@bot名` 直发指定 Bot。
- 顶部工具栏：Bot 状态与配额摘要、启用/暂停开关、「详情」按钮打开右侧/抽屉面板：编辑 SOUL、模型 profile、并发与预算、查看/新增/删除记忆、查看该 Bot 关联的 runs 和 mails。
- 审批卡支持 `action="create_bot"` 的友好展示（展示拟建 Bot 的名称、模板、模型、并发与预算，按钮「批准创建」/「拒绝」）。
- `/runs` 来源徽章：`origin="bot"` 或 `"supervisor"` 显示「Bot 创建」，若有 `bot_id` 显示具体 Bot 名。
- `/settings`「主管与对话」改为「Bot 与调度」：保留全局并发/默认审批参数，加 Bot 列表快捷启停入口。

## 8. 第二期（不在本次提交）

延迟巡检（Item 超过 N 分钟无进展自动 wakeup 并 `not_before` 退避）、跨 Bot 知识检索库、按 Bot 历史表现自动选模型。第一期先把事件驱动 + 主人指令 + handoff 的闭环跑稳。

## 设计修正（2026-12-29）：移除 Token 预算闸门

全自动模式下，平台**不做任何 LLM Token 预算管控**。以下闸门已删除（代码、设置、API、前端、DB 列）：

- `v2_bots.daily_token_budget` / `launch_token_cap`
- `agents.daily_token_budget` / `agents.auto_approve_max_budget_tokens`
- `defaults.max_tokens` / `v2_runs.max_tokens` → `orch.MaxTotalTokens`

理由：全自动的定位是持续推进，Token 花费不是约束目标；这些默认开启的闸门会在预算耗尽时暂停 Bot、把 wakeup 顺延 15 分钟、终止 run，与目标直接冲突。旧平台把 run 预算做成 opt-in 默认关闭，`next/` 硬编码默认开启属于设计反例。资源约束只保留主机维度：并发、CPU/内存/磁盘压力、目标租约、handoff 熔断。`v2_llm_usage` 仍记录用量供观测。
