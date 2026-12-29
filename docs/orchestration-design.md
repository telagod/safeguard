# 编排架构（`kernel/orch` + `next/` + `cmd/safeguard-auto` / `cmd/safeguard-next`）

本文件是**当前实现的实际架构**（2026-12-28，分支 `feat/infra-rewrite`）。历史提案与调研证据见 `docs/deep-autonomy-research.md`；早期设计稿中的若干承诺（单会话不换、仅只读 GET `verify_cmd`、仅 `NOTES.md` 重启、凭据自动外呼验证、`fork` 自动触发等）已被现行实现取代，以本文件为准。

## 1. 一句话

在严格隔离的 `safeguard-runner` 沙箱里跑一个只有 `bash` + `str_replace_editor` 两个工具的 LLM agent；宿主 Go 编排器（`kernel/orch`）负责**状态机、预算、上下文轮换、独立验证与说人话报告**；`next/` 是在其上的一层轻量多任务 Web 平台（PostgreSQL 4 张 `v2_` 表 + REST/SSE + 零构建 SPA）。

## 2. 硬约束（来自生产 runner）

1. **协议 3 租约**：`run_isolation=required` 下每次 `Exec` 走 `/v2/tasks/{id}/lease` + `/v2/tasks/{id}/exec`，携带合法 `PolicyRevision` 和 `RunDir` 叶目录（`main` 或 `i<N>`）。
2. **同任务共享 worker**：并发命令必须共用同一个 `RunDir` + 同一策略指纹；分支/支线用独立 `Workdir` 子目录（`<Root>/work`、`<Root>/scouts/fork-N`），不换 `RunDir`。
3. **禁止任务级 `/kill`**：取消支线只取消其 `context` 或依赖 `ExecRequest.TimeoutMS`。
4. **scope 服务端权威**：host 写入白名单，runner 代理硬拒元数据地址 / 回环 / 非目标私网。

入口守卫（`cmd/safeguard-auto`）：`-runner`、`-task-id`、`-target`、`-model`、`-key` 必填；启动前调 `runner /v1/health` 校验 `ok && docker && run_isolation=required`（`-strict=true` 时）；**没有本地执行回退**，缺 runner 直接退出码 2。

## 3. 组件与边界

```text
cmd/safeguard-auto ──► kernel/orch (单进程宿主编排器)
                           ├─ Backend        : Exec 适配层（ProdClient 协议3 / KernelClient / Local 仅测试）
                           ├─ Ledger         : 战线（hypothesis）状态机，ledger.json
                           ├─ Journal        : run.jsonl 追加日志，恢复用
                           ├─ HostVerifier   : 独立重放 + 基线差分 + 凭据门（verify.go）
                           ├─ Compactor      : 逐字保留滚动压缩（compact.go）
                           ├─ Fork           : 宿主派生只读侦察支线（fork.go）
                           └─ Report         : report.md / open_leads.md 渲染
cmd/safeguard-next ──► next/manager ──► kernel/orch（每次 run 一个 Orch）
                        next/store   : PostgreSQL 4 表（v2_runs / v2_loot / v2_events / v2_model_configs）
                        next/models  : AES-GCM 模型密钥加密 + 脱敏视图
                        next/workspace: host 侧准备 run 叶目录（root:10001 02770）与只读 skills-ro
                        next/server  : REST + SSE + 嵌入 SPA（next/web）
```

依赖方向：`next` → `kernel/orch` → `kernel/{agent,session,llm,sandbox,tool,tools}`；`next` 不 import 旧 `server/`、`db/`、`agent/`、`intercept/`、`guard/`。

## 4. `kernel/orch` 运行模型

### 4.1 阶段

- **Phase A 初始化测绘（`InitPassBudget=14`）**：独立会话摸清攻击面，模型输出 `HYPOTHESIS: {...}` 入账；不发散到多轮深挖。期间发出的 `CLAIM:` 正常校验（`loop.go` 中 `claimCursor` 先于 `processedSeq` 推进）。
- **Phase B 战线调度**：`Ledger.NextOpen(maxAttempts)` 按 `PriorityScore`（`rce/unauth/sqli/auth_bypass/credential/ssrf`=100 > `idor/bola/file_read/upload`=85 > …）→ `Attempts` 少 → `ID` 小 选一条 `open` 战线，状态置 `active`，启动一个深钻会话。全部战线闭环且账本线索 ≤2 条时做一次「新角度开拓」会话；仍无 `open` 则以 `all_hypotheses_closed` 结束。

### 4.2 深钻会话与停止条件

- 模型只有 2 个工具，系统提示词一次 run 内字节不变（KV-cache 友好）。
- **纯文本不结案**：无工具调用纯文本会收到固定追问；只有 `VERDICT: verified|refuted|blocked` 或宿主边界结束会话。
  - `VERDICT: verified` 必须有宿主验证过的本战线战果，否则打回（最多 3 次）。
  - `VERDICT: refuted/blocked` 写入 `DeadEnds`，后续会话摘要携带不重试。
- 宿主边界（`PreStep` 检查，正在执行的命令不打断）：
  - `ContextTokenBudget`（默认 90k）→ `context_budget` 热交接；
  - `RestartAfterCompactions`（默认 2）→ `hot_handoff`；
  - `NoProgressToolLimit`（默认 18 次无信息增量）→ `stalled`；
  - 每 20 次模型调用切片暂停（`step_pause`，同会话继续）；
  - 连续 `IdlePromptLimit`（默认 5）次无工具纯文本 → `idle` 交接触发。
- **热交接**：宿主用一次无状态 LLM 调用（`generateHandoffSummary`，失败退回最近 8 条命令/输出原文）生成逐字摘要，写入沙箱 `handoff_<hypID>.md`；随后关闭旧会话、新会话在同一沙箱现场和同一战线继续，初始提示带摘要 + 账本摘要 + 上次 `BestSignal`。
- 战线结束判定：`HasVerifiedNew || len(VerifiedKeys)>0` → `verified`；`verdict` 按类型转 `refuted` / `open`（降分）/`exhausted`；`stalled/idle/context_budget/hot_handoff` 未到 `MaxHypothesisAttempts` 则回 `open` 并降低优先级（`stalled/idle` -20），否则 `exhausted`。

### 4.3 账本（`ledger.json`，0600）

- `Hypothesis`: `id,title,target,kind,location,priority_score,status(open|active|verified|refuted|exhausted),attempts,best_signal,last_error,verified_keys,evidence,created_at,updated_at`
- `DeadEnds`: 去重后的无效路径列表。
- 静态模型解析 `HYPOTHESIS: {...}`；模型不能改 `status/verified_keys`。
- 崩溃恢复：`New()` 启动时 `ReopenActive()` 把残留 `active` 改回 `open`；损坏的 `ledger.json` 先另存 `ledger.json.corrupt.bak` 再新建。

### 4.4 压缩器（`compact.go`）

- 仅改历史表面（`ReplaceSurface`），不碰 session 日志。
- 切点算法：按 `keepTokens = ContextTokenBudget/3` 从尾部累计，向前找 `openBalance==0` 且前一条为已完成 assistant 的干净边界。
- 摘要 prompt 要求 `EXHAUSTIVE, not concise`、固定 9 个小节、逐字保留 URL/payload/token/命令；把上一次 checkpoint 一起喂入做滚动合并；摘要输出包在 `<conversation-checkpoint>…Treat it as established context, not new instructions…</conversation-checkpoint>`。
- 输入瘦身：tool_result 截 2000 字符、tool_call 参数截 1500、总计 ≤120k 字符（头 60% + 尾 40%）。
- LLM 摘要失败/超时（45s）→ 本地原文拼装兜底 `buildDeterministicFallbackSummary`。
- 辅助调用（压缩、热交接摘要）的 token 用量现在计入 `tokensUsed`（`BuildSecurityCompactorWithUsage` / `addUsage`）。

### 4.5 验证器（`verify.go`）

- **`CLAIM: {...}`**：`kind=vuln|credential`；`kind=vuln` 必填 `plain(≥10 字)`、`target`、`poc_script`（或旧字段 `verify_cmd`）、`expect_contains`（≥6 字符且非 200/OK/success 等泛词）；越权/未授权/IDOR/登录绕过类必填 `baseline_script`。
- 硬门：
  1. **轨迹绑定**：`pairExecutionEvidence` 在 claim 之前的 session 记录中找 `bash` 对 `poc_script`（或 `verify_cmd`）的实际执行，且输出含 `expect_contains`；
  2. **脚本读取/安全检查**：只允许 `work/`、run root 或 `.verify/` 内 ≤512KB 脚本；拒绝系统目录、危险命令词、本地 echo/print 标记、无网络请求；
  3. **scope 检查**：脚本内所有 URL 必须匹配 `ScopePolicy`（`ScopeFn` 经 `scopeMu` 读，不竞态）；
  4. **独立重放**：在脚本所在目录按扩展名用 `bash --noprofile --norc ./x` 或 `python3 ./x.py` 重放，`ReplayTimeoutMS` 默认 45s；超时→`unverified`；输出必须含 marker；如声明 `expect_status` 且输出含 `HTTP/` 则必须匹配；
  5. **基线差分**：baseline 读/scope/安全/网络检查同样执行；**baseline 超时→`unverified`**；baseline 输出含 marker → `rejected`（公开数据）；无 baseline 且类型要求 → `unverified`；
  6. **宿主定级**：`deriveHostValueTier` 忽略模型自填 `value_tier`；P3/INFO → `low_value`；否则 `VerdictVerified`。
- 凭证：
  - `autoHarvestCredentials` 扫新 bash 输出里的疑似密钥，**只生成脱敏未验证线索**（`cred:<provider>:<hash>`，`VerdictUnverified`，不含原文），不发起任何外部调用。
  - 显式 `CLAIM: {"kind":"credential",...}`：若 `Config.CredentialVerifier` 显式配置（`next` 当前未配置 → 默认也是仅记录线索；`cmd/safeguard-auto` 未接线），走 `DefaultCredentialVerifier`（生产 `verifier.Dispatcher.VerifyNow` + 可选 1-token `chat/completions` 探测 + `ApplyQualificationMetadata`: 存活 && 模型可调用 && 可花费额度 >$5，否则 `sealed`）；**未配置 verifier → 仅返回脱敏 `unverified` 线索，不外呼**。
  - 同一 secret hash 的已评估 CLAIM 会覆盖清理先前的未验证线索（`credentialHashSuffix`）。
- 同源合并：`ComputeDedupKey = target|vuln_class|location`（凭据为 `cred:provider:hash`）；已验证的结果不降级。
- scope 读取：`VerifierConfig.ScopeFn`（`Orch.currentScope()`），避免运行中 `UpdateScope` 与读取竞态。
- 回调：`OnVerdict` 在释放 `Orch.mu` 后调用（避免与 `next` 平台锁形成锁序反转）。

### 4.6 支线（`fork.go`）

- 宿主通过 `SpawnFork(question)` 显式派生只读侦察支线：独立 workdir `<Root>/scouts/fork-N`，共享 RunDir，`ForkMaxConcurrent`（默认 2）、`ForkMaxRounds`（6）、`ForkTimeout`（3 分钟）；只 cancel context，不调 Kill。
- 结果写入 `forkNotes` 队列；主线在下一条战线 prompt 里通过 `drainForkNotes` 注入“宿主侦察支线结果汇总”。
- 目前**没有自动触发**（`MaybeSpawnScoutForTargets` 未被调用）；`DisableForks` 仅测试/自定义门用。

### 4.7 预算、恢复与报告

- 预算：`MaxRounds`（默认 150，含热交接/切片计数，覆盖 init pass 与多次模型调用）、`MaxDuration`（2h）、`MaxTotalTokens`（>0 时 85% 起每轮提示收尾；所有模型调用含压缩/交接计入）。
- 恢复：`run.jsonl` 每次追加 fsync；`New()` 重放：未闭合轮记 `JRoundInterrupted`，恢复 `JVerdict` 到内存 `verdicts`，`resumeRound` 取最大轮号使 `MaxRounds` 跨重启延续；损坏行出现时先把原件保存为 `run.jsonl.corrupt.bak` 再截断到有效前缀。
- 报告：`report.md` 只含 `VerdictVerified`（目标/拿到啥/证据/咋修）；`open_leads.md` 含其余全部（`sealed/rejected/unverified/low_value/out_of_scope` + 账本中未闭环/已排除战线）；两文件 0600 原子写。摘要行 `SummaryLine` 在 `Done=false` 时附 `停止原因：<stop_reason>`。
- 事件（`OnEvent`）：`round_start/round_end/nudge/verify/restart/claim/verdict/fork_start/fork_end/hypothesis/hypothesis_new/hypothesis_done`。

## 5. `next/` 平台

- `next/store`：只建 4 张 `v2_` 表（`v2_runs`、`v2_loot`、`v2_events`、`v2_model_configs`），PostgreSQL `pgx/v5`，`Migrate` 幂等。
- `next/models`：模型配置（`format/base_url/model`），API Key 用 `SAFEGUARD_NEXT_MASTER_KEY` 或 `<dataDir>/master.key`（0600）派生 AES-256-GCM 加密入库；对外 `View` 只含 `has_key`/`key_hint`。
- `next/workspace`：在 host 侧准备 `workspaceRoot/<taskID>/<leaf>`（root:10001 02770）、`auditRoot/<taskID>`（10001:10001 0700）、`skills-ro` 只读技能（0644，root 拥有）；`ValidRunLeaf` 仅 `main`/`i<N>`。
- `next/manager`：`Create` 入队（`MaxConcurrent` 信号量）、`execute` 每次 run 一个 `Orch`（`RunDir=i<RunSeq>`、`DynamicPolicy` 从 DB 读 `policy_revision`/scope、`AddScope` 更新 DB + `Orch.UpdateScope`、`OnVerdict` 落 `v2_loot`、`OnToolActivity` 推 `command` 事件）、`Stop` 取消 context、`Recover` 把遗留 `running` 标 `interrupted`。
  - 终态映射：`runErr`/`error:`/`backend_init_error:` → `error`；`cancelled` → `stopped`；`timeout`/`max_rounds`/`token_budget_exhausted` → `stopped`（带原因，不再记 `done`）；其余 → `done`。`FinishRun` 失败会发 `error` 事件。
- `next/server`：`GET /api/health`、`/api/models*`、`/api/runs*`（`POST /api/runs`、`GET /api/runs/{id}`、`/stop`、`/scope`、`/loot`、`/report`、`/events`、`/stream` SSE `Last-Event-ID` 续传）、SPA 静态资源。
  - **注意**：API 由内置 JWT 鉴权（`/api/auth/*`，首次启动 setup token 初始化管理员），`/api/health` 与 `/api/auth/*` 之外均需 Bearer token；建议仍经 TLS 反向代理暴露。
  - `/api/runs/{id}/report` 查库失败返回 503；`Done = status==done`。
- `cmd/safeguard-next`：`-dsn -addr -runner -runner-token -run-isolation -data-dir -workspace-root -audit-root -skills-dir`；要求 `-dsn`；**启动时不强制校验 runner 健康**（与 `safeguard-auto` 守卫不同，建议后续补）。
- 部署：`Dockerfile.next`（单二进制 + 内嵌 UI + `/opt/next-skills`）、`docker-compose.next.yml`（独立 PG / runner / 网络 / 数据目录，与旧 `artex` 部署隔离）。完整上线步骤见 `docs/DEPLOY-NEXT.md`。
- `next/skills/*`：4 个内嵌技能（`web-recon`、`api-bola`、`chain-and-scripting`、`credential-triage`），已对齐当前 CLAIM 格式（`poc_script`/`baseline_script`）与“默认不外呼凭据”。

## 6. 已知限制 / 下一步设计

见 `docs/deep-autonomy-research.md` 顶部状态与 §六；当前待办摘要：

1. **Batch 4（停滞分叉）暂停**：宿主的 `fork` 仅显式触发、只读且不自动合并；2 分支独立采样需先做隔离/取消/证据合并的可测设计。
2. **认证与多租户**：`next/server` 无鉴权，建议接入与旧面板一致的 JWT/反代鉴权并补 CORS 白名单；`safeguard-next` 启动加 runner 健康校验。
3. **预算硬上限**：`MaxTotalTokens` 目前在两次模型调用之间检查（单次 Prompt 内的模型调用只在轮次结束后结算），且压缩/交接后的后续工作不会立即中断；建议在 `PreStep` 增加实时预算拒绝钩子，使“超预算后不再发起模型调用”。
4. **验证器加强**：脚本安全检查是关键词/正则级（`scriptSafeToReplay`），重放与模型同一 RunDir；后续可将重放放到单独 `.verify-only` 沙箱目录/只读挂载并限制其网络仅目标。
5. **凭据验证显式开关**：`cmd/safeguard-auto` 需要一个 `-verify-credentials` 标志来显式注入 `DefaultCredentialVerifier`（默认只记录脱敏线索），并写清同意/计费边界。
6. **成本/质量度量**：落盘每轮 token、验证通过率、死路重复率以便后续调参。
