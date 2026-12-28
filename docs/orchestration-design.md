# 编排设计：单一深度主链 + 宿主派生隔离支线（零审批、可复现验证、说人话报告）

本设计经过三方案并行提案（单主线 + 宿主支线 / SQLite 黑板 + 三专家池 / 目标 DAG 树 + 证明叶子）、三视角评委打分（克制简洁、深度与证据、工程与沙箱隔离）全票选定，并结合生产 `safeguard-runner` 的真实约束修正。

## 一句话概括

让一个**很单纯但很深的 `minimal` 主 agent** 用 `bash` 和 `str_replace_editor` 两个工具从头打到尾，会话上下文持续不断；并行只由**宿主 Go 编排器**在后台派生少量一次性“采集支线”去做旁路事实收集；安全 100% 交给 `safeguard-runner` 沙箱与网络白名单；战果必须由宿主验证器独立复现后才写进报告。

## 一、为什么否决另外两套方案

- **否决「SQLite 黑板 + 三专家池（recon / exploit / validator）」**：
  模型可见工具从 2 个膨胀到 5 个（加了 `blackboard`、`claim_lease`、`release_lease`），模型还要学一套租约/JSON 协议；把一条深链拆成一句一句的 SQL 任务让不同 worker 接手，本质上还是原版 `main` “worker 每句意图换会话忘上下文”的毛病换了个 SQL 外壳。
- **否决「目标 DAG 树 + 证明叶子」**：
  每个目标起一个全新 leaf 会话，把一条需要 60+ 步连续推理的提权链切成短命碎片，并重新引入了 Planner 分解器（硬编码战术表 + LLM 分解）。

它们值得借鉴的零件只有四个，我们吸收进来：**同源合并去重、宿主侧独立重放验证、append-only 事件日志崩溃恢复、未验证线索清单**。

## 二、生产 runner 的真实约束（决定架构的 4 条硬规则）

这些是用源码核实过的生产规则，任何编排设计都必须服从：

1. **必须走协议 3 租约客户端（`sandbox.Client`）**：`run_isolation=required` 下 runner 拒绝裸 `/v1/tasks/{id}/exec`，必须走 `/v2/...` 一次性租约 ticket，且每次 `Exec` 必须带合法 `PolicyRevision` 与合法 `RunDir` 叶目录（`main` 或 `i<N>`）。因此 `kernel/sandbox` 里那个直连 HTTP `/v1/exec` 的简单 `RunnerClient` **只用于本地/非 strict 测试**，生产接入必须包一层基于 `sandbox.Client` 的 `ExecBackend`。
2. **一个任务同一时刻只有一个活跃 worker 分配**：并发 `Exec` 只有在**同一 `RunDir` + 同一策略**下才能在同一 worker 内并行执行。若并行子 agent 使用不同 `RunDir`（如 `fork-1`、`main`），runner 会不停退休旧 worker、排队等新 worker，把并行退化成“杀容器重启”。
   - **正确做法**：主链和并发支线**共用 `RunDir`（例如 `main`）**，但每个 agent 实例在容器内有**各自独立的工作子目录**（`workdir=/workspace/main/a/<agent-id>`，`NOTES.md`、payload 文件都在各自目录下），`RunnerBash` 的状态文件目录已经是每实例随机 `0700` 目录，互不覆盖 `cwd`/环境变量。
3. **严禁对共享 `TaskID` 调 `Kill` 来取消单个支线**：`/kill` 是任务级的，会把主线正在跑的命令一起杀掉。支线超时只取消该支线自己的 `context`，或者在该命令内部用 `timeout <sec> <cmd>` 包裹由沙箱 `ExecRequest.TimeoutMS` 自行终止。
4. **`Scope` 由服务端 policy 权威控制**：生产 runner 的 egress 白名单来自服务端已批准的任务策略（`task_scope`）。要做到“默认无审批”但网络边界强，必须在**创建任务时一次性由 host 把目标域名/子域/CIDR 以 host 权限写入任务 scope**（`approved_by_operator=true` 由 host 系统自动落库），让模型从头到尾在沙箱里自由行动。模型不能自己改 scope，runner 代理硬拒元数据 `169.254.169.254`、回环、非目标私网地址。

## 三、整体拓扑

```text
 用户一句话 + 目标域名/IP            唯一输入，直接开跑
        │
        ▼
┌─────────────────────────────────────────────────────────────┐
│ HOST 编排器（kernel/orch，单 Go 进程，无 LLM Planner）          │
│                                                             │
│ 1. Intake & Scope: 一次性把目标域名(含子域)/CIDR 写入任务网络白名单│
│    零 target_gate、零 approved_by_operator 等待、零 ask 挂起      │
│                                                             │
│ 2. Journal (run.jsonl): host 侧 append-only + fsync           │
│    记录每轮开始/结束、证据 sha256、战果候选/已验证/驳回、支线结果    │
│    崩溃重开 --resume 时重放，把未闭合轮标 interrupted 后继续         │
│                                                             │
│ 3. PRIMARY 主 agent（唯一长期记忆载体）                          │
│    工具：bash + str_replace_editor（永远只有 2 个）               │
│    会话：固定同一个 *session.Session（跨轮复用，不每次新建！）       │
│    工作目录：RunDir "main" 下的独立主目录                        │
│    循环：Prompt 一轮 -> 模型停下 -> 外环判断要不要继续/验证/重启      │
│         ▲                                                  │
│         │ 轮次边界（主 agent 不跑模型时）注入本轮成果简报 / 反驳理由 │
│         │                                                  │
│ 4. 确定性纠偏（不额外花 LLM token）：                            │
│    - 只说不做（无工具调用）→ 推它马上用 bash 执行                 │
│    - 干活了但没写 DONE: → 要求用命令验证后再收工                  │
│    - 同一命令连续重复 3 次 → 工具结果末尾附一句 <hint>            │
│    - 上下文压缩超过 4 次 → 新开干净会话 + 读回沙箱内 NOTES.md       │
│         │                                                  │
│ 5. 宿主并行支线（Forks，可选，无 delegate 工具）                   │
│    触发：主线重复打转 / 发现新子域需要基础侦察                      │
│    上限：最多 2 个并发、每个 ≤8 轮、≤5 分钟、depth=1 不可再生支线     │
│    隔离：共享 RunDir "main"（不触发 worker 退休！），独立 workdir   │
│    结果：写成一段简短摘要，在主线轮次边界注入                      │
│    取消：绝不调 Kill，只 cancel 自己的 ctx                        │
│         │                                                  │
│ 6. 战果验证器（Host Verifier，唯一有权确认战果的组件）              │
│    证据来源：只从 session JSONL 的 bash tool/call + tool/result 配对  │
│    提取，模型散文不算证据。                                      │
│    - 非凭证漏洞：执行声明的只读/幂等复现命令（新独立 workdir），校验  │
│      期望信号/退出码匹配（允许动态字段规范化，允许幂等命令重放）        │
│    - AI/LLM Key：过现有 verifier.EvaluateQualification          │
│      （存活 + 真实模型调用 200 + 可花费余额 > $5，否则 sealed）      │
│    - 同源合并：dedup_key = host:port + vuln_class + 根因位置        │
│         │                                                  │
│ 7. 报告（说人话）：report.md（只含已验证战果）+ open_leads.md        │
│    （未验证/已排除/预算内没跑完的线索清单，0 战果也清楚交代）          │
└─────────────────────────────────────────────────────────────┘
```

## 四、战果汇报格式（说人话）

```
战果（已验证）：
1. 目标：app.example.com
   拿到啥：不用登录就能读到后台订单接口，里面有真实用户手机号和收货地址。
   证据：curl -s 'https://app.example.com/api/orders?page=1' 返回 HTTP 200 和 20 条订单记录。
   咋修：给 /api/orders 加上登录鉴权，并且只允许本人查自己的订单。

2. 目标：内嵌在 target 仓库里的 GEMINI_API_KEY
   拿到啥：这是一把 Google AI Studio 官方 Key，实测能正常调用 Gemini 模型，账户剩余额度约 18.5 美元（超过 5 美元门槛）。
   证据：调用 gemini-2.5-flash generateContent 返回 200，模型正常回复；账单接口返回可用额度 $18.50。
   咋修：立刻去 Google AI Studio 吊销这把 Key 并换新的，以后别硬编码进代码。

未确认与已排除线索（未计入战果）：
- api.example.com:8080 疑似目录穿越：换了 6 种编码均被 403 拦截，已排除。
- 另一把 OpenAI Key：实测模型调用返回 429 / 余额不足，已封存（sealed），不算数。
```
（注：上述内容为格式示例，非真实测试结果。）

最后附一行摘要：`本次确认 2 条战果，排除 3 条线索，共跑 41 轮，全程 0 次人工介入。`

## 五、代码落地映射（`kernel/orch`）

不动 `kernel/agent`、`kernel/session` 已稳定的内核，新增 `kernel/orch` 包：

| 文件 | 职责 | 关键接口 |
|---|---|---|
| `orch.go` | 入口、目标参数、run 目录与主循环 | `Brief{Target, Domains, CIDRs, Prompt}`、`Orch.Run(ctx) (Report, error)` |
| `backend.go` | 生产 `sandbox.Client`（协议 3）与本地执行的统一 `ExecBackend` 接口；所有命令共用 `RunDir="main"` 但独立 `workdir` 子目录 | `Exec(ctx, req) (Result, error)` |
| `journal.go` | 只追加 JSONL 日志（fsync）、重放恢复、`interrupted` 轮次修复 | `Append(type, payload)`、`Load(path)` |
| `loop.go` | 主链外循环：固定同一个 `session.Session` 跨轮复用、轮次边界注入简报与验证器反驳、重复命令 `<hint>`、干净上下文重启（从沙箱内读 `NOTES.md`） | `runPrimary(ctx)` |
| `verify.go` | 独立战果验证：证据配对提取、非凭证只读命令复现校验、凭证 >$5 + 模型调用资格门、同源合并与 `plain` 非空校验 | `Verify(ctx, claims) []Verdict` |
| `report.go` | 纯模板渲染说人话报告 + `open_leads.md` | `Render(Report) (string, string)` |

### 默认参数（全部有合理默认值，用户只需给目标）

- `max_rounds`: 80，`max_duration`: 2h
- `restart_after_compactions`: 4，`verify_prompts`: 3，`idle_prompt_limit`: 3，`repeat_command_limit`: 3
- `forks`: 默认开启、最多 2 并发、每个最多 6 轮 / 3 分钟（简单侦察类任务，如“列出这些子域名的开放 HTTP 服务标题”）
- 预算耗尽或超时：立即停止开新轮，已产生的候选战果照常验证一次，输出 `report.md` 和 `open_leads.md` 并写明停止原因。

---

## 六、落地实现补充（2026-12-28，`kernel/orch` + `cmd/safeguard-auto`）

结合 Anthropic《Effective context engineering》、Cognition《Don't Build Multi-Agents》、Manus 上下文工程、Strix / ARTEX 原版 solo agent 的实战经验，实现时在原设计基础上做了以下收敛与强化：

1. **默认严格 IP 隔离（`AllowPublicEgress=false`）**：沙箱默认只放行目标域名（含所有子域名）与目标 IP 的 `/32`、`/128`（自动从 Target 推导），不放开公网。
   - 凭据（Key）验证**由宿主验证器直接调用生产探针发起**，不需要沙箱访问 `api.openai.com` 等官方接口，因此无需为测 Key 放开公网，也避免了沙箱内越界测试。模型在沙箱里发现的 Key 直接发 `CLAIM` 给宿主验证即可。
   - 宿主验证器自带 SSRF 防护：拒绝请求 `BaseURL` 指向 loopback / 内网 / 云元数据地址。
2. **防战果伪造的三道硬闸门（在宿主侧，模型无法绕过）**：
   - `verify_cmd` 必须是**单条只读 `curl -s -i` 命令**（词法级拒绝管道、重定向、`;`/`&` 命令串联、`$()`、反引号、`-X/-d/-T/-o/--url` 等一切非 GET 参数），且 URL 主机必须与该 CLAIM 声明的目标主机一致（严禁 `echo 200` 或 curl 别的网站伪造战果）。
   - 独立在沙箱内重放，严格匹配 HTTP 响应状态行（`HTTP/x 200`）与非空、非泛泛的 `expect_contains` 特征串（至少 6 个字符，拒绝 `200`/`OK`/`success`）。
   - 模型说 `DONE:` 不算数：只要还有未通过验证的 `CLAIM` 线索，宿主就把驳回原因作为下一轮 user 消息怼回去要求补证据或诚实标为排除；且 `DONE:` 必须全程至少有过真实工具调用。
3. **宿主强制的“先写笔记、再压缩” + 上下文触顶兜底恢复**：
   - `PreStep` 定期提醒模型用 `str_replace_editor` 更新 `NOTES.md`（追加在尾部 user 消息，不破坏 KV-cache 前缀）。
   - 压缩器把较早历史压缩为一条 user 摘要，边界严格对齐“前一条是已完成 assistant 文本、后一条也是 assistant”，保证不会切开任何 `tool_call`/`tool_result` 对，也不会产生相邻 user 消息；同时修复了 `session.DeriveMessages` 原先忽略 `EventCompaction`（导致压缩后摘要对模型不可见）的内核 bug。
   - 压缩超过 4 次（或模型直接报 context-exceeded 且本地压缩失败）时，自动从**沙箱内** `cat NOTES.md` 读取真实笔记开启干净会话继续（若笔记为空则不重启，先催它写笔记，防止丢记忆冷启动）。
4. **防打转与缓存友好**：除完全相同命令连续重复 3 次追加 `<hint>` 外，额外检测“换汤不换药”的模板级重复（如连打递增 ID 的同类请求，最近 14 条内出现 10 次相同命令模板），在工具结果末尾提醒换攻击面。系统提示词与工具定义在一次 run 内字节级不变（已有测试断言）。
5. **真实探针复用生产 `verifier` 引擎**：Key 走 `verifier.Dispatcher.VerifyNow`（内置 Go 探针 + 内嵌 YAML 探针包）做存活检查；对只查了 `/v1/models` 没测模型调用的 OpenAI 兼容网关，宿主自动追加一次 1-token `chat/completions` 真实调用探测；最终统一由 `verifier.ApplyQualificationMetadata` 执行 `存活 + 模型可调用 + 可花费额度 > $5` 门槛，不满足一律 `sealed`，且写入报告的 PoC 证据、原因文本全部把原始 Key 替换为 `<redacted>`。
6. **代码与入口**：
   - `kernel/orch`：`orch.go`（入口/配置）、`backend.go`（生产 `sandbox.Client` 协议 3 `/v2` 租约 / `KernelClient` / 本地执行三后端）、`loop.go`（主链外循环）、`compact.go`、`verify.go`、`report.go`、`journal.go`、`fork.go`（只读侦察支线，`RunDir="main"` + 独立 `workdir`，只 cancel 不 Kill）。
   - CLI：`cmd/safeguard-auto`，一条命令即可运行：
     `safeguard-auto -target example.com -model <model> -key <key> -base-url <llm-url> [-runner http://runner:8789 -task-id <id> -strict]`
