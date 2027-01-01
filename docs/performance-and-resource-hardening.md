# safeguard-next 性能、资源与模型调用深度治理手册

本文档记录 2026-12-31 在 `feat/infra-rewrite` 分支上完成并部署到生产（red142，7 vCPU / 8GB RAM / 144GB 磁盘）的四轮性能、磁盘、并发、模型调用链与 Web 前后端交互治理。
涵盖**根因分析、修复机制、不可破坏的安全/合规不变量、配置参数、快速部署流水线与回滚方式**，供后续开发与线上排障参考。

相关核心提交（按时间顺序）：

| 阶段 | 代表提交 | 主题 |
| --- | --- | --- |
| 凭据细分与强制代理沙箱 | `f3e8eb6b` / `52dd5406` | `platform-egress` 代理沙箱统一出口；`status_class` + `http_status` 细分；取消 300 条上限；`AQ.`/`AIza` 严格归为 AI Studio |
| 磁盘与 CPU 基线治理 | `4c700b7b` / `7e5c9de4` / `58e057cc` | 修复 `session.load` O(N²) bug；Bot 会话缓存池；AIMD 稳态并发窗口；存储守护 L3/归档/会话压缩修复 |
| Batch 1+2 模型与运行时深度优化 | `e12fffa6` | `max_tokens` 省略、重试收敛与 `Retry-After`、Provider 连接池复用、Anthropic 缓存断点、inotify 并发桥接、DeepLoop 退避休眠、超时免毁容器、审计批量入库与轮转修复 |
| 构建缓存与快速部署 | `8a80dd8a` / `30ee990e` | Dockerfile BuildKit Go 缓存挂载、容器日志轮转与内存限额、`Dockerfile.next.prebuilt` + `scripts/deploy-red142.sh` |
| 桥接并发原子认领与 API/前端性能减负 | `635b180c` / `f3992bf9` / `f334be1c` | 目录桥接 `os.Rename` 原子认领防重放；`/api/runs` 简报批量查询与账本摘要缓存；凭据服务端分页与明文检索分页；Bot/群批量统计；`/api/chat/bootstrap`；JSON gzip 中间件；前端按 tab/按需拉取与 SSE 退避 |
| 凭据深度分类 v2 与折叠显示 | `7a7e4331` / `c88956ba` | 16 类 `status_class` 分 3 组 + `category`/`identity_hint`；修正 `model_callable` 污染与合规拦截分类；本地版本化回填；`group`/`category`/`http_status` 筛选与 `group_counts`；分组折叠紧凑卡 UI |
| Bot↔Worker 消息闭环、深度与前端响应式重写 | `ff9b6a9f` / `c874b614` | 跨段回执游标修复；池化会话 `KeepSessionOpen` 防磁盘停写；任务收尾同步 flush 回执；`bot_to_run` 原子认领防重；stale-claim 排除运行中 Bot；wrap_up 一等状态与即时唤醒；深度退避缩短+策略轮换+停滞回执；Bot prompt 移出 SystemPrompt+按角色精简工具+`get_run_depth`；模型链按近期健康度排序；排队公平与软 AIMD 放行验证任务；前端 `ResponsiveDataTable`/`Dialog`/`Sheet`/`MasterDetail`/`FormGrid` 组件体系 |

---

## 1. 线上基线对比（治理前 → 治理后）

| 指标 | 治理前 | 治理后实测 |
| --- | --- | --- |
| 根分区磁盘占用 | 70%（可用 44GB），Docker 构建缓存/孤儿快照积压约 30GB | 47%–48%（可用 76GB），runner 自动保养防止再堆积 |
| 系统负载（load avg 1m） | 峰值 74，长期 18–35 | 常态 4–10 |
| 主进程 `safeguard-next` CPU | 约 300%（3 核跑满） | 约 17%–40%（冷启动恢复期约 100%，数分钟内回落） |
| Worker 单容器资源配额 | 2 vCPU、2GB 内存（另加 ~832MB tmpfs），22 并发理论预算超 44GB RAM / 44 vCPU | 默认 1 vCPU、1GB 内存，容器日志 `5m × 2` 轮转 |
| 单条战线模型卡死时的最坏请求放大 | 5 次/渠道 × 16 次外层 ≈ 80 倍全上下文 POST，且每次重试向 session 追加重复 user 消息 | 单一层级重试：内层 1 次、外层最多 6 次并遵守 `Retry-After`；原地重跑不追加重复消息 |
| `max_tokens=0`（用户留空）实际行为 | 仍强制发送 `8192`，长脚本/PoC 被截断触发续写 | OpenAI 兼容渠道**彻底省略字段**；Anthropic 兜底 `64000` |
| 单次代码增量部署耗时 | 5–10 分钟（含前端在 BuildKit 内冷构建 5–6 分钟） | `scripts/deploy-red142.sh` 全流程 **约 80 秒**（本地 6s 前端 + 远端 Go 缓存增量编译） |
| `GET /api/credentials`（默认分页） | 默认一次拉全库（4098 条），逐行 AES-GCM 解密：**370ms / 3.65MB** | 服务端分页（默认 limit=200）：**22ms / 47KB（gzip 前）**；带 `status_class` 筛选 10ms / 31KB |
| `GET /api/runs` | 每次轮询 200 次单条 brief DB 查询 + 逐个完整解析 `ledger.json`：**200ms / 331KB** | 单次 `WHERE key = ANY(...)` 批量取 brief + 内存账本/文件 mtime 缓存摘要：**79ms（gzip 后 77KB）** |
| `GET /api/chat/bootstrap`（新增） | 聊天首屏分散串行/并发请求多个重接口 | 单次批量查询（bot 计数 + 群预览 140 字）一次返回：**14ms** |

---

## 2. 模型请求参数与缓存策略

### 2.1 `max_tokens` 语义（主人规则：一般不设置，模型原生至少 64k/128k/300k+）

代码链路：`models.Config.MaxTokens` → `manager` 写入 `orch.Config.ModelMaxTokens` → `orch.modelMaxTokens()` → `llm.Request.MaxTokens` → `ProviderConfig.MaxTokens` / `sdk_*`。

- **OpenAI / OpenAI-Compatible（含 DeepSeek、OpenRouter 兼容网关等）**：
  - `req.MaxTokens == 0` 且 `cfg.MaxTokens == 0` 时，**不写入 `params.MaxTokens`，也不写入 `params.MaxCompletionTokens`**（见 `kernel/llm/sdk_openai.go` 与回归测试 `TestOpenAIBuildParamsOmitsMaxTokensWhenZero`）。
  - 显式配置 `MaxTokens > 0` 时严格按用户设置发送。
- **Anthropic Messages API**：协议强制要求 `max_tokens` 字段必填。未配置时兜底为 `64000`（避免低值截断长输出）；用户显式配置优先。
- **维护约束**：不要在 `kernel/orch/orch.go`、`loop.go` 或 `next/agents/runtime.go` 重新引入 8192 硬编码默认值。Bot 运行时 `MaxTokens: 0` 同样走上述省略逻辑（仅用于控制 compaction budget 的估算逻辑与 max_tokens 解耦）。

### 2.2 重试单一所有者原则与 `Retry-After`

历史上三层重试叠加导致 429/5xx 时请求量放大 80 倍并打挂网关。现行规则：

1. **Provider 内层 `llm.WithRetry`**（`next/llmcfg/llmcfg.go` `retryConfig`）：
   - 默认 `MaxRetries = 1`，退避 800ms–15s；用户在 profile 的 `connect` 重试规则中显式配置时仍以用户值为准。
   - 只在尚未发出任何流式文本/工具事件时重试，保证不重复吐字。
2. **LLM 连接池 `llmpool`**：负责按 `Rank`/`Priority` 在多个渠道间故障切换（`bind_fallback=true` 时绑定渠道也可回退到池）。池耗尽时返回 `fmt.Errorf("%w: %w", ErrExhausted, lastErr)` **双 unwrap**，保留原始 `*llm.Error` 的 `StatusCode` / `RetryAfter` / `IsContextExceeded` 语义；若最终错误为上下文超限，包装 `poolExhaustedContextErr` 使 `llm.IsContextExceeded(err)` 返回 `true`，交给上层 compaction 而不是盲重试。
3. **Orch 外层战线重试**（`kernel/orch/loop.go`）：
   - 仅对 `isRecoverableModelError` 判定的可恢复错误（429、5xx、传输层 EOF/timeout/reset 等）重试，上限 **6 次**（init pass 4 次）；401/403/400（非上下文超限）不重试。
   - 退避取 `max(modelRetryBackoff(attempt), llm.RetryAfterFor(err))`。`kernel/llm/sdk_openai.go` 从响应头解析 `Retry-After` 填入 `Error.RetryAfter`；`retry.go` 内部退避同样尊重 `Retry-After`（封顶 2 分钟）。
   - **关键**：重试前设置 `emptyRetry = true`，使下一轮调用 `ag.Prompt("")`。`kernel/agent/agent.go` 在 `text == ""` 时不会向 inbox/session 追加新 user 消息，而是基于已有上下文原地重跑驱动循环——既避免重复追加 hypothesisPrompt 撑爆上下文，也保护前缀 prompt cache。
   - 严禁在传输层重试分支写 `sess.AppendUserMessage(...)` 伪造系统提示。

### 2.3 Prompt Cache 亲和与 `chainProvider` 缓存

- **连接池与 Provider 复用**：`chainProvider`（`next/llmcfg/llmcfg.go`）以前每次 `Stream` 都 `resolveMembers` → `BuildProvider` → 新建 `http.Transport`（空连接池），并新建 `llmpool`（轮询计数器 `rr` 归零）。现通过 `chainProvCache`（按成员 ID/Model/Priority 签名 + 15 秒时间桶作 key）缓存 `members` 与 `pool`：
  - profile 编辑最多 15 秒内生效，同时同一 `chainProvider` 跨请求复用底层 `http.Client` 连接池。
  - LLM 默认出口代理 Transport 由 `proxyhttp.CachedTransportForProxy(proxyURL)` 按代理地址全局复用，配置 `MaxIdleConns=256`、`MaxIdleConnsPerHost=64`、`ForceAttemptHTTP2=true`，`DialContext` 仍严格限制只能拨向代理地址（杜绝绕过沙箱直连目标）。
- **会话头稳定化**：`SessionHeaderMode=custom` 时值为 `"safeguard-profile-" + c.ID`（原来是 `UnixNano()` 每步变一次，导致网关 sticky session 永远失效）；`SessionHeaderMode=auto` 时发送 `X-Session-Id: safeguard-profile-<id>`。
- **`prompt_cache_key_mode`**：当设置为 `session` 或 `auto` 且格式为 OpenAI 兼容时，`ProviderConfig.PromptCacheKey = "safeguard-sess-<id>"` → `openai.ChatCompletionNewParams.PromptCacheKey`。
- **Anthropic `cache_control` 断点**：`kernel/llm/sdk_anthropic.go` 在 3 处设置 `anthropic.NewCacheControlEphemeralParam()`（协议上限 4 处）：System 最后一个 block、Tools 最后一个 `ToolUnionParam`、最后一条 Message 的最后一个 `ContentBlockParamUnion`。

---

## 3. 上下文加载与会话文件压实

### 3.1 `session.load` O(N²) 根因修复

`kernel/session/session.go` 原先在 `for i, ln := range splitLines(raw)` 循环内执行 `len(splitLines(raw))`——每一行都重新遍历并分配整个 15MB 文件的切片数组，导致单次 Open 接近数十亿次操作（主进程 300% CPU 的主因）。

- 现改为打开时只 `splitLines(raw)` 一次并预分配容量；非末行终止判断用 `raw[committedBytes+len(ln)] == '\n'` O(1) 检查。
- 回归测试 `TestSessionLoadLinearOnLargeLog`：8000 行日志 Open 必须 < 3s（实测 ~0.13s）。

### 3.2 Bot 会话缓存池与 LRU（`next/agents/session_cache.go`）

- `botSessionCache` 以路径缓存 `*session.Session` 句柄（内部 `s.mu` 互斥保护并发 Append），避免每轮对话重放十几 MB JSONL。
- **LRU 上限 64 个**：超限时关闭最久未使用句柄并移出 map，避免历史群聊的 `events` 原始切片（含全量工具输出 JSON）无限占用 RSS 与文件描述符。
- **写安全约束**：任何重写 `.jsonl` 磁盘文件的操作（如启动后台 `shrinkFile`、超过 8MB 触发的 `session.CompactLogFile`）都必须持有缓存锁、先 `Close` 并删除池中旧句柄再原子 `os.Rename`——否则旧句柄会写进已 unlink 的旧 inode 导致日志丢失。
- `CompactLogFile`（`kernel/session/compact_file.go`）按完整用户消息边界折叠早期历史，保留尾部 `keepSurface` 条 surface 消息，不会切断 assistant tool_call 与 tool/result 配对。

---

## 4. 沙箱桥接与宿主 HTTP 工具

### 4.1 inotify 事件驱动 + 有界并发（`next/manager/bridge_watch.go`）

取代原先每个运行任务各跑 3 个 `250ms / 300ms / 400ms` 固定 `os.ReadDir` 空轮询（22 个任务每秒约 216 次空目录系统调用）：

- `watchBridgeDir(ctx, reqDir, resDir, concurrency, handle)`：
  - 用标准库 `syscall.InotifyInit1` / `InotifyAddWatch`（mask：`IN_CLOSE_WRITE | IN_MOVED_TO`，无新增第三方依赖）监听请求文件落盘事件，非阻塞读事件流通知 dispatch；inotify 不可用时回退 1s 轮询。
  - 保留 **3s 安全兜底 ticker**，防止极端情况下丢事件导致请求滞留。
  - 每个 bridge 使用固定容量信号量限制并发（平台桥 16、CVE 桥 6、Intel 桥 6），慢 HTTP 请求不再阻塞整任务的其它 bridge 操作；队列满时文件留在磁盘等下一事件/兜底 tick 拾取，不丢请求。
  - 每 30s 清理 `resDir` 中超过 **5 分钟**未被客户端取走的孤儿 `.json` 响应文件，防 inode 与磁盘泄漏。
- **领取竞争安全（原子认领，绝不重复执行）**：每个处理 goroutine 第一件事是调用 `claimBridgeRequest`——通过同目录 `os.Rename(reqDir/<id>.json, reqDir/.<id>.json.processing)` 原子改名认领（`watchBridgeDir` 派发器只匹配 `.json` 后缀，`.processing` 天然不可见）。**只有 Rename 成功的唯一胜者**才读取文件并执行请求（杜绝并发 goroutine 同时 `ReadFile` 成功后把同一个沙箱 HTTP/Intel 请求执行两遍的问题），完成后 `defer os.Remove(claimed)` 删除临时文件。若进程异常退出遗留 `.processing` 文件，后台每 30s sweep 会把超过 **2 分钟**未完成的 `.processing` 恢复原名 `.json` 重新排队（不打扰正在执行的请求）。所有响应写入采用 `.tmp` → `Rename` 原子替换，权限 `0666`（沙箱 uid 10001 可读）。并发唯一性由回归测试 `TestClaimBridgeRequestNeverDeliversTwice` 保护（20 个并发 goroutine 抢同一文件断言仅 1 人成功）。
- **Python 客户端行为**：3 个 helper（`orch-platform`、`orch-cve`、`orch-intel`）读到响应后**立即 `os.remove(res_path)`**；平台桥客户端轮询间隔从固定 200ms 改为 **15ms 起、×1.4 退避到 120ms 封顶**，降低单次工具调用延迟。

### 4.2 平台 HTTP 客户端共享 Transport

`next/platformtools/tools.go` `ExecuteHTTPRequest`：

- 不再每次 `proxyhttp.NewTransport(true)`（Clone 出来的是空连接池，导致每次重新 TCP+CONNECT 握手并遗留 60s 空闲连接）。改用 `proxyhttp.SharedInsecureTransport()`（进程级单例、允许目标自签名证书、但所有流量仍强制经 `platform-egress` 代理沙箱出口）。
- 超时通过请求级 `context.WithTimeout` 控制（不修改共享 `http.Client.Timeout`）；读完前 256KB 正文后多 drain 4KB 并 `Close`，让连接归还 keep-alive 池。
- `ScopeCheck`、`checkHostSafe`、重定向上限 5 次以及强制国内合规拒绝规则均保持不变。

### 4.3 外部情报与 CVE 缓存

- `next/intel`：`WebSearch`、`ShodanSearch`、`ShodanHost`、`FofaSearch` 外层包装 15 分钟 TTL 缓存 + **singleflight**（同 key 并发请求合并为一次上游调用），Key 包含查询词与条数（不含 API Key 明文），失败或空结果不缓存；条目超 2048 时顺带清理过期项。
- `next/cve`：
  - `Search` 先用本地 KEV/EDB/CVSS 算优先级排序并**截断到 `limit`**，再做 EPSS 网络富化（避免为一个 limit=12 的查询拉几百个 CVE 的 EPSS）。`epss:last` 缓存读写用 `epssCacheMu` 串行化，但网络请求在锁外执行；`need` 为空时不重复 UPSERT Postgres 缓存行。
  - `FetchPoC` 的 nuclei YAML 与 Exploit-DB PoC 内容缓存 7 天（对应 commit/EDB ID 内容不可变）。

---

## 5. 账本同步、沙箱生命周期与审计

### 5.1 账本同步免容器 exec

`syncLedgerToSandbox` 原先把账本 base64 切成 4KB 环境变量，再 `backend.Exec(python3 -c ...)` 写 `<sandbox>/.orch_ledger.json`（每战线一次 `docker exec` + Python 解释器冷启动）。

- 现通过 `orch.Config.HostSyncLedger` 回调由 `manager` 注入：在宿主机直接将 JSON 写入 `<WorkspaceRoot>/<runID>/<leaf>/work/.orch_ledger.json`（临时文件 `.tmp` + `os.Rename` 原子替换，`0644`）。
- 路径严格校验：`filepath.Clean` 后拒绝 `..` 或绝对路径越界，且必须落在当前 run 的 `WorkspaceRoot/<runID>` 前缀内；不满足条件时回退到原有沙箱 exec 路径。

### 5.2 命令超时不再销毁整台 Worker 容器

- `sandbox/docker.go` 原先遇到命令超时（`exit 124` 且耗时达标）或上下文取消时直接 `removeExecWorker` 删除容器，导致同任务并行执行的其他命令一起失败、后续执行冷启动重建容器。
- 现优先调用已有的 `killWorkerByProcScan`（在容器内以 uid=10001 身份执行 `safeguard-exec-wrap --kill-uid`），按 UID 清除包括 `setsid`/双 fork 在内的所有残留进程；**只有扫描失败时才回退销毁容器**。这样既能清除沙箱内逃逸进程，又保留挂载与容器实例。

### 5.3 Egress 审计 Tailer（`next/audit/audit.go`）

- **文件轮转恢复**：跟踪 `fileIno`。当文件 inode 变化或 `st.Size() < off`（10MB 日志轮转为 `.1` 并重建空文件）时，先从旧偏移量把 `.1` 的剩余完整行读完，再从 offset 0 读取新 `egress.jsonl`。数据库唯一约束 `(run_id, ts, host, port, decision, resolved_ip)` 保证跨界重复行 `ON CONFLICT DO NOTHING` 去重，不会重复触发 `onEvent`（避免 `v2_events` 再次膨胀）。
- **批量入库与偏移安全**：每次积攒最多 200 行批量调 `Store.InsertEgressEventsBatch`（`unnest` 多行 `INSERT ... RETURNING`，单次往返）。数据库写入失败时**不推进 offset**，下轮 1.5s 重试，不再静默丢审计数据。
- **生命周期清理**：`loop` 退出时（ctx 取消或 `Stop`），在 `defer` 中删除 `t.tails[runID]`（仅当 map 中仍指向本实例）和 `t.offsets[runID]`。`Manager.execute` 结束 `defer` 中也调用 `m.audit.Stop(runID)`，确保任务结束后无残留 goroutine 和内存条目。

---

## 6. DeepLoop 无限自治的防空转收敛

普通非验证任务的设定为 `MaxRounds=-1`、`MaxHypothesisAttempts=-1`、`DeepLoop=true`（无限轮次不退出）。为避免账本打空后无限重打已知死线索，新增以下约束（`kernel/orch/loop.go`）：

1. **死线索重开上限与分数保留**：`reopenExhaustedForDeepCycle` 不再把负的 `PriorityScore` 清零；每个耗尽假设在 run 生命周期内最多被重开 **2 次**（`o.deepReopenCounts` 记录）。
2. **连续零战果深度周期退避休眠**：进入新深度周期前调用 `deepCycleBackoff(ctx)`，对比全账本去重后的已验证战果键总数 `totalVerifiedKeyCount()`：
   - 有新增战果 → 空闲计数清零，立即全速推进。
   - 连续零新增战果第 2–3 个周期 → 休眠 **15 分钟**；第 4–5 个周期 → 休眠 **30 分钟**；第 6 个周期起 → 每次休眠 **60 分钟**。
   - 休眠通过 `sleepCtx` 执行（可被停止/取消立即唤醒），休眠前发出 `deep_cycle` 事件说明退避原因。**任务依然保持运行状态，不会自动 `done` 或 `error`**。

---

## 7. 存储守护与磁盘治理（L0–L3）

文件：`next/manager/storage_guard.go`；周期检查：每 2 分钟一次。

### 7.1 存储分级与绝对不可触碰项

- **L0（永不清理）**：凭据（`v2_credentials` 密文 + 明文 API 展示）、漏洞战果与 PoC 原文（`v2_loot.poc_content`）、数据库中的关键证据。
- **L1（永不删除，只做压缩归档）**：
  - 文件维度：`.secrets/`、`NOTES.md` / `notes*.md`、`report.md`、`open_leads.md`、`ledger.json`、会话 `.jsonl` 与压缩归档 `sessions.tar.gz`。
  - `archiveL1ReportsToPG` 将报告/笔记/账本快照写入 `v2_settings`（`l1_doc:` 前缀）。现在 `NOTES.md` 也做内容与既有归档比对，未变化跳过写库（消除多 MB blob 反复 UPSERT 造成的死元组和 WAL）。
- **L2（默认保留）**：PoC 脚本、`.py/.sh/.go/.js/.json/.txt` 等文本代码（>512KB 非文本仍按 L3 规则判断）。

### 7.2 L3 清理规则与阈值

- **默认软阈值 62%、硬阈值 72%**（原 75%/85% 导致 70% 时永不清理；线上 `platform_settings.retention` 已写入 62/72）。配置校验范围 `50..95`。
- **清理模式**（每 2 分钟自动巡检触发）：
  - `usedPct >= hard` → `hard`（额外清理孤儿任务目录 `cleanOrphanTaskDirs`）；
  - `usedPct >= soft` → `compress`；
  - `usedPct >= soft - 10`（即默认 ≥52%） → `light`（轻量增量：非运行任务 L3 清理 + 4h 旧压缩包清理 + 缓存哈希去重）；
  - 更低时 → 每 10 个 tick（约 20 分钟）跑一次 `light`。
- **非运行任务（不在 `m.active` 且非 queued/running）**：`cleanL3LargeFiles` 在所有模式下清理其 `L3` 文件（`.apk/.ipa/.zip/.tar/.tgz` 等下载包、`.git` 对象目录、>1MB 大文件等），写 `.cleaned.json` 标记来源与大小；`cleanL3LargeFiles` 对 `liveRuns` 目录直接 `filepath.SkipDir` 不深入扫描。
- **运行中任务的旧原始下载压缩包**（`cleanStaleArchivesInLiveRuns`，在 `light`/`compress`/`hard` 均执行）：
  - 只删 **>64MB、超过 4 小时未修改、mtime 满足截止线**且 `classifyRunFile` 为 `L3 + kind=download` 的原始下载压缩包（不删 `other_large` 二进制或源码文件）。
  - 源码目录、脚本、笔记、PoC、凭据完全不动，并写 `.cleaned.json` 标记。
- **跨任务去重（`dedupLargeFiles`）**：
  - 只处理非运行任务的 ≥8MB 文件；用 `size` 分桶后做首尾各 1MB 采样哈希，且以 `path|size|mtime` 缓存哈希值避免每轮重读大文件。
  - 直接硬链接到同任务组另一现存文件 inode（`tmpLink` + `Rename` 原子替换）。**严禁再建独立 `blob-pool` 永久硬链接目录**——否则删原文件时 inode 引用计数不归零，磁盘根本释放不出来。
- **会话压缩（`compressOldSessionDirs` / `mergeAndPackSessions`）**：
  - 只对非运行任务目录操作；按**单文件**空闲时间筛选（满足 `minAgeDays` 或同目录多文件且空闲 ≥4h），不再因目录里有一个新文件就放弃整目录。
  - 打包前先把已有 `sessions.tar.gz` 的成员读入内存合并，写临时文件后**重新解压逐字节比对每个成员内容**，全部一致才 `os.Rename` 替换并删除源 `.jsonl`——分批打包不会覆盖丢失旧会话。

### 7.3 数据库日志清理

`cleanLowValueDBLogs`（只在非 `light` 模式或每 5 个 tick）：

- `v2_http_records`、`v2_egress_events` 按索引列（`ts` / `created_at`）每次 `LIMIT 10000` 分批 DELETE（最多 10 批/轮），避免全表扫与大事务锁表。保留天数取 `min(3 天, HTTPKeepDays)`，磁盘超过软阈值时缩至 **1 天**。
- `v2_egress_events(created_at)` 与 `v2_events(created_at)` 均已建索引。
- `StorageStats` 接口加 **2 分钟缓存**（`computeStorageStats` 全量遍历几十 GB 目录开销大），缓存命中时直接返回；`RunStorageGuard` 执行完主动失效缓存。

---

## 8. CPU 调度：AIMD 自适应稳态并发窗口

文件：`next/manager/manager.go` `scheduleOnce`（每 3s tick 或收到 `schedSignal` 触发）。

### 8.1 设计思想

传统「超过阈值就暂停、低于阈值就瞬间放开所有槽位」会造成负载锯齿振荡。现采用 **AIMD（加性增、乘性/步长减）+ 滞回恢复**：

- **只控制新任务出队（admission）**，**绝不杀死正在运行的任务**——已有沙箱跑完自然腾出位置。
- 维护稳态目标窗口 `dynTargetRuns`（初始值 `defaultSteadyConcurrent()`：≤4 核→4，≤8 核→8，≤16 核→12，更高→16；且不超过硬上限 `max_concurrent_runs`）：
  - `pressure_aware` 模式下：
    - CPU ≥ `pressure_cpu_high`（默认 85）连续 ≥3 次采样（strikes）：窗口 `-2`（最低不小于 `minSteadyConcurrent()`，通常 3）；内存 ≥ `pressure_mem_high`（默认 85%）或磁盘 ≥ `pressure_disk_high`：窗口乘 `0.75` 并立即进入压力暂停。
    - 连续 3s tick 检查且 CPU 低于 `cpuHigh - 15`（即 <70%）、内存低于 `memHigh - 10`：每 **30 秒最多加 1**（`lastGrowTime` 限速，`schedSignal` 频繁唤醒也不会加速猛涨），最高不超过硬上限。
  - **滞回恢复**：因主机压力暂停后，即使 `pressureStrikes` 归零，也必须连续满足 `recoverTicks`（CPU < `cpuHigh - 8`）达 6 次（约 18s）才解除压力暂停。
  - **窗口闸门**：`running >= dynTargetRuns` 时设置暂停原因 `CPU 自适应稳态并发控制（运行 X / 稳态目标 Y…）`（`m.paused=true` 但属于正常配额节流而非硬故障）。`SchedulerState` 与 `scheduleOnce` 共用一致状态，不再出现 API 显示与实际调度不一致的闪烁。
- 当所有渠道冷却或到达硬上限 `maxC` 时原有保护逻辑继续生效。排队候选排序上 `Origin == "verification"` 的 Bot 交互验证任务始终优先插队。

### 8.2 单沙箱 CPU 配额

- `DefaultWorkerCPUs` 从 `2.0` 改为 `1.0`（`MinWorkerCPUs` 0.5、`MaxWorkerCPUs` 32 不变）。
- `docker-compose.next.yml` 支持 `SAFEGUARD_WORKER_CPUS`（默认 1.0）、`SAFEGUARD_PROXY_CPUS`（默认 0.5）、`SAFEGUARD_WORKER_MEMORY_MB`（默认 1024 MiB）环境变量覆盖。
- **注意**：参数只影响新创建的容器。旧版以 2 vCPU 启动的存量 Worker 会沿用旧 `NanoCpus` 直到容器销毁重建或任务自然结束。

---

## 9. 构建缓存、容器资源配额与日志轮转

### 9.1 Docker 镜像构建缓存

- 所有 Go Dockerfile（`Dockerfile.next`、`Dockerfile.next.prebuilt`、`Dockerfile.runner`、`Dockerfile.egress-proxy`、`Dockerfile.egress-router`、`Dockerfile.worker`）统一加入：
  ```dockerfile
  COPY go.mod go.sum ./
  RUN --mount=type=cache,destination=/go/pkg/mod go mod download
  # ... 拷贝源码 ...
  RUN --mount=type=cache,destination=/go/pkg/mod --mount=type=cache,destination=/root/.cache/go-build CGO_ENABLED=0 ... go build ...
  ```
  改一行业务 Go 代码不再重新下载依赖，也不再冷编译 `anthropic-sdk-go` 等大型第三方库。
- `.dockerignore` 修复了第 26 行 `wordlists/seclistsnext/web-src/node_modules` 粘连错误（拆成 `wordlists/seclists` 与 `next/web-src/node_modules` 两行），并显式加 `!next/web/dist` 豁免（因为预构建 Dockerfile 需要从上下文直接 `COPY next/web/dist/`；标准 `Dockerfile.next` 内嵌的 `web` 阶段走 `COPY --from=web` 不受影响）。
- `Dockerfile.next` 的 Go build 阶段改为**精确拷贝各 Go 包目录**（而非 `COPY next/ ./next/`），避免把 `next/web-src` 扫进 Go 编译缓存 key，并单独保留 `COPY next/web/web.go ./next/web/web.go`（`go:embed` 入口）与 `COPY next/skills/`。

### 9.2 Runner 自动 Docker 保养（`sandbox/docker_maintenance.go`）

runner 是唯一挂载 `docker.sock` 的容器，启动 `db.StartDockerMaintenance(context.Background())`：

- 启动 5 分钟后首次执行，此后每 **20 分钟**一次：
  - `POST /v1.44/build/prune?keep-storage=4294967296`（4GB LRU 缓存上限，超出部分自动回收）；
  - `POST /v1.44/images/prune`（`filters={"dangling":["true"]}`，只清悬空镜像层）。
- **绝不触碰**运行中容器的镜像、tagged 业务镜像、数据卷或任务目录。Docker API 版本固定用 `v1.44`（red142 Engine API 1.52 拒绝低于 1.44 的客户端版本）。

### 9.3 日志与内存上限

- `docker-compose.next.yml` 所有服务挂 `logging: *default-logging`（`json-file`，`max-size: "10m"`，`max-file: "3"`），并设置 `mem_limit`：`postgres-next` 1536m、`safeguard-next` 1536m、`safeguard-next-runner` 768m、`platform-egress` 384m。
- `sandbox/docker.go` 给每个任务新创建的 Worker 和 Egress 代理容器 `HostConfig.LogConfig` 写入 `max-size: "5m", max-file: "2"`，防止子容器 stdout 日志无限增长。

---

## 10. 快速部署流水线（`scripts/deploy-red142.sh`）

### 10.1 为什么需要它

在负载较高的 7 核生产机上用 `Dockerfile.next` 从头在 BuildKit 内跑 Next.js（Turbopack + React Compiler + tsc 多 worker）需要 4–6 分钟，并与 22 个沙箱争抢 CPU，经常导致跳板 SSH 超时断开、构建客户端被 kill。

### 10.2 工作原理

文件：`scripts/deploy-red142.sh` + `Dockerfile.next.prebuilt`。

1. **本地预构建前端**：在开发工作站执行 `cd next/web-src && npm run build:static`（有 `.next/cache` 热缓存约 **6 秒**），产物输出到 `next/web/dist`（约 4.2MB）。
2. **快速静态检查**：默认先跑 `go test ./kernel/session/ ./kernel/llm/ ./next/llmcfg/`，不过则中止（设 `SKIP_LOCAL_TESTS=1` 可跳过）。
3. **干净源码打包传输**：
   - 把本地目标 `git_ref` 通过 `git archive` 解压到临时目录（**绝不会把本地未提交的脏文件部署上去**），再覆盖入本地刚构建的 `next/web/dist`。
   - 通过 SSH 跳板（默认 `root@100.82.172.12` 转发到 `red142`）传 `tar.gz` 到 `/opt/safeguard-next/repo` 解压。
   - **重要设计决策**：**远端绝不执行 `git reset --hard`**！远端 `.git` 目录历史停在旧 commit 且没有拉取 GitHub 最新 commit 的鉴权/网络保证，执行 `reset` 会把刚覆盖的新源码回退成旧版本。干净 tar 解压后的文件本身就是权威源码；脚本仅对 `.git` 做 `chown 0:0` 避免 git `dubious ownership` 告警。
4. **远端增量构建与重启**：
   - 写一个 `/tmp/compose.prebuilt.yml` override 将 `safeguard-next` 的 build dockerfile 指向 `Dockerfile.next.prebuilt`（跳过 Node 构建阶段，直接 `COPY next/web/dist/` 进 Go 编译层）。
   - 通过 `nohup docker compose ... up -d --build --no-deps ...` **脱离 SSH 会话后台执行**，日志写入 `/tmp/deploy-red142-<commit>.log`。
5. **轮询等待与健康检查**：每 3 秒检查 `rc=` 完成标记，成功后轮询 `http://127.0.0.1:18787/api/health` 直到 `"ok":true`，失败自动打印构建尾部 50 行日志并返回非零退出码。

### 10.3 常用命令

```bash
cd /home/telagod/project/safeguard

# 标准部署：当前 HEAD，更新 runner + 主服务（默认不重启 Postgres / platform-egress）
bash scripts/deploy-red142.sh

# 部署指定分支或 commit，仅更新主服务
bash scripts/deploy-red142.sh origin/feat/infra-rewrite safeguard-next

# 需要连同 Postgres 或平台代理配置一起重建时（会短暂中断数据库连接，慎用于高负载时段）
bash scripts/deploy-red142.sh HEAD postgres-next platform-egress safeguard-next-runner safeguard-next
```

首次完整走 CI 流程（不在本地预构建前端、直接远端全量自包含构建）仍可使用 `Dockerfile.next`（`docker compose ... up -d --build safeguard-next`）。

### 10.4 运维 SSH 注意事项

直连 `ssh red142` 偶发卡 banner，稳定方式走跳板：
```bash
ssh -o 'ProxyCommand=ssh -o StrictHostKeyChecking=no -o UserKnownHostsFile=/dev/null -W %h:%p root@100.82.172.12' red142
```
脚本已内置该 `ProxyCommand`。远端手动长构建务必用 `(nohup ... > log 2>&1 < /dev/null &)` 脱离会话，不要依赖 SSH 前台连接。

---

## 11. 凭据库与强制代理出口（前序治理回顾）

- **强制出口代理**：所有宿主侧外部 HTTP（凭据判活、Bot 搜索/Shodan/FOFA、CVE 情报、`orch-platform` HTTP 桥接、`llmcfg` 模型默认请求）统一走 `platform-egress` 沙箱代理。`proxyhttp` 的自定义 `DialContext` 只允许拨向代理地址；`platform-egress` 开启 `SAFEGUARD_REQUIRE_upstream=1`（无上游代理池可用时 fail-closed 返回 503，绝不直连宿主机网络），并加载 352 条国内合规封禁规则（`.cn`/政府/国内云与金融品牌等优先于 AllowPublicEgress 拒绝）。
- **Google Key 分类**：`AQ.` 与 `AIza`（含 `AIzaSy`）**一律为 Google AI Studio**（`provider=aistudio`, `kind=gemini`），只打 `generativelanguage.googleapis.com/v1beta`，绝不自动降级/回退到 Vertex（绑定 GCP 项目号不改变其 AI Studio 属性）。AI Studio `/models` 返回 HTTP 400 `location is not supported` 或 429 均判为 `LivenessLimited`（Key 有效但出口区域受限/限流）而非失效；临时 `unreachable`/`unverified` 不进 10 分钟判活缓存。
- **细分状态与分页**：`v2_credentials` 新增 `status_class` 与 `http_status` 列，保留原 `status` 粗分类兼容。列表 API 从最初的无上限（导致 4098 条全量解密返回 3.65MB）演进为**服务端分页（默认 limit=200）**，兼顾速度、全库徽标计数与明文凭据一键复制。
- **深度分类 v2 与折叠显示（`7a7e4331` + `c88956ba`，已上线）**：
  - **16 类 `status_class` 分为 3 组**（`available` 可用与受限：`live_callable`/`live`/`region_blocked`/`rate_limited`/`quota_limited`/`permission_403`；`pending` 待判活与通道异常：`unverified`/`network_error`/`proxy_blocked`/`server_error`；`dead` 失效与不可判活：`revoked`/`oauth_revoked`/`billing_depleted`/`malformed_secret`/`incomplete_pair`/`unsupported_verifier`）。`ClassifyByFields` 按「通道/合规/5xx → 残缺形态 → 明确语义（location/Maps-only/服务未启用等）→ 计费/配额/限流 → revoked 证据 → HTTP 码语义 → 正向证据」的确定性优先序裁决，修掉 AI Studio 403 `Maps-only` 被误落 `permission_403`、`region_blocked`/限流与配额混淆、OAuth 吊销混入 revoked 等失真。
  - **正交身份维度**：新增 `category`（`llm_key`/`cloud_iam`/`oauth_identity`/`dev_platform`/`app_saas`/`other`）与 `identity_hint`（GCP SA 为 `client_email · project_id`，普通 key 为尾 6 位指纹，**绝不含私钥/完整密钥体**）；入库 `Ingest` 统一经 `NormalizeCredentialIdentity`（`verifier.ClassifySecret`）把占位 `credential` 归一化，`AQ.`/`AIza` 强制归 `aistudio/gemini`。
  - **修复 `model_callable` 污染**：`ProbeValue` 在 `ApplyQualificationMetadata` 前保存内置验证器原始 `model_callable`（后者此前用资格评估结果覆盖，导致 524 条已吊销 + 1118 条未验证凭据被误标 true），只有 `status_class == live_callable` 才持久化 true。
  - **合规拦截显式分类**：`ProbeValue` 命中合规封禁时改走 `SetCredentialClassAndStatus(..., ClassProxyBlocked, ...)`。
  - **一次性本地回填**：`credvault.RunTaxonomyBackfillIfNeeded` 以 `v2_settings.credential_taxonomy_version` 做版本闸门，启动 20s 后后台执行、纯本地重算（不做任何网络判活，不触碰外呼出口规则），线上实测 4369 行 8.5s 完成；误标 `model_callable` 从 1873 清零到 4（仅真实模型可调 key）。
  - **API**：`GET /api/credentials` 新增 `group`、`category`、`http_status` 筛选参数，响应新增 `group_counts` 与 `category_counts`（10s 缓存），`q` 同时匹配 `identity_hint`。
  - **前端折叠显示**：`/credentials` 改为「大类 Tab（模型 Key/云与 IAM/OAuth/开发者平台/应用平台）+ HTTP 状态码胶囊 + 三大分组折叠块（可用与受限、待判活默认展开；失效与不可判活默认收起且不请求列表，仅显示 `group_counts`） + 单行紧凑折叠卡（状态徽标 + provider + 身份摘要 + 单行明文 secret + 一键复制 + 判活 + 展开）+ 就地展开完整明文/JSON 格式化切换/判活详情/来源/关联 Run；支持分组视图与平铺列表切换（localStorage 记忆）和全部展开/收起」。
  - **线上回填后分布**：available 293（`live` 240、`live_callable` 4、`permission_403` 41、`rate_limited` 4、`quota_limited` 4、`billing_depleted` 2）、pending 47、dead 4029（`revoked` 2010、`unsupported_verifier` 1383、`oauth_revoked` 430、`malformed_secret` 171、`incomplete_pair` 33）。
  - **测试**：`next/store/credential_status_test.go` 覆盖 20 条分类用例、16 类分组全覆盖不重不漏、身份摘要不泄露私钥、类别映射与分组计数。

---

## 12. Web 前后端加载性能与 API 治理（`f3992bf9` / `f334be1c`，已上线）

### 12.1 问题画像：静态资源不慢，慢在首屏 API 和反复全量轮询

静态 SPA 构建产物总大小约 4.2MB，首页首屏加载 13 个 content-hashed JS chunk（原始合计 ~940KB、gzip 后 **~294KB**），`/_next/static/` 已由源站返回 `Cache-Control: public, max-age=31536000, immutable` 并由 Cloudflare 边缘缓存。真正的加载瓶颈在数据接口与请求瀑布：

1. 凭据页无参请求一次拉 4098 条、逐行 AES-GCM 解密并返回 3.65MB JSON，本机耗时 370ms；
2. `/api/runs` 每次请求 200 条 run 时，在循环里逐条调用 `GetSetting("run_brief_v1:"+id)`（200 次串行 DB 往返）并逐个完整 `os.ReadFile` + `json.Unmarshal` 磁盘 `ledger.json` 只为统计各状态战线数量；
3. `/api/bots` 对每个 bot 执行 `CountPendingWakeups` + `CountBotActiveRuns` + `ListItemsByBot(50)` + `GetChat`（N+1 查询）；`/api/groups` 对每个群单独拉最后一条消息（连带 SELECT `tool_calls`/`refs` 大 JSONB 字段再截断 140 字）；
4. 前端 `/chat` 首屏同时启动 6 个常驻轮询（含只为 `@` 提及弹窗服务的全量 `/api/runs`、每 20s 一次的全量 `/api/items`），且必须等 `/api/bots` 返回 `home_chat_id` 后才开始拉消息历史；SSE 固定 3s 重连且每次连上都重新拉历史；
5. `/settings` 除通知/评级外的所有 tab 每 10s 并发拉 6 个接口；`writeJSON` 不压缩 JSON 响应（依赖公网 Caddy `encode` 兜底，直连后端端口时传输全量原文）。

### 12.2 后端改造机制与不变量

| 接口 / 层 | 改造后行为 | 不变量与注意点 |
| --- | --- | --- |
| `GET /api/runs` | 先定 `limit`（默认 200，最大 200）；`Manager.BriefsForBatch` 一次查询 `v2_settings WHERE key = ANY($1)`；`Refiner.Resolve` 复用缓存判定与异步精炼触发；`RunCardDepthsBatch` 优先读 `m.active[id]` 的内存 `LedgerHandle().SnapshotAll()`，未在本进程运行的读磁盘 `ledgerSummaryDisk`（按 `path+size+mtime` 缓存解析结果） | `Refiner.Resolve` 未命中 LLM 缓存时仍保留后台单次单飞异步精炼；`ledgerSummary` 缓存内容对调用方只读 |
| `GET /api/credentials` | 默认 `limit=200`（无参时），显式传 `limit` 最高允许 5000；`status`/`status_class` 下推 SQL；`q` 支持明文 secret 及元数据搜索（`Store.listCredentialsSearch` 单次流式扫描解密过滤，只取 `[offset, offset+limit)` 的 id 再批量查回这页明文，结果严格保持 SQL 排序）；`counts` 与 `class_counts` 始终返回**全库**聚合值（`class_counts` 10s 进程内缓存） | `items[].secret` 依旧为**完整明文**（不掩码）；`total` 为当前筛选条件下的精确总数；`offset >= total` 返回空 `items` 与正确 `total` |
| `GET /api/bots` / `GET /api/bots?lite=1` | `ListBotsInfo` 与 `ListBotsInfoLite` 均改用 `Store.BotRuntimeCountsBatch` 一次性计算全部 bot 的 `[pending_wakeups, active_runs, needs_you_items]`（`active_runs` 只统计 `running`，不计 `queued`）；`lite=1` 走 `ListBotsInfoLite` 跳过非必要的 home chat 重复校验 | `home_chat_id`、Soul 等原字段完整返回；JSON 结构 `{items, chief_id}` 不变 |
| `GET /api/groups` | `Store.LastTextsByChatBatch` 用 `SELECT DISTINCT ON (chat_id) ... left(text,140)` 一条查询取所有群最后消息预览；成员查询只 JOIN 未关闭的 `kind='group'` 会话 | 群列表返回字段与排序（`last_activity_at DESC`）不变 |
| `GET /api/items?ids=1,2,3` | 新增 `Store.ListItemsByNumbers`（最多 200 个编号，`ANY($1)`），返回 `{items}`（不带 events） | 不传 `ids` 时保持原有 `status`/`bot_id`/`limit` 过滤行为 |
| `GET /api/chat/bootstrap` | 一次返回 `{bots, groups, chief_id}`：`bots` 用批量计数（不带 `lite=1` 时也使用轻量计数），`groups` 用 `listGroupViews` 批量预览 | 前端对非 404 网络错误直接报错，对 404 自动降级为并发 `api.bots({lite:true}) + api.groups()`，便于旧后端灰度兼容 |
| `gzipAPI` 中间件 | 挂在路由最外层内侧（`withAuth(corsJSON(gzipAPI(mux)))`），客户端 `Accept-Encoding` 含 `gzip` 且路径在 `/api/` 下时，对 `application/json` 与 `text/plain` 用 `gzip.BestSpeed` + `sync.Pool` 压缩，设置 `Content-Encoding: gzip`、合并 `Vary: Accept-Encoding` 并删除旧 `Content-Length` | **严格跳过**路径以 `/stream`、`/export-zip`、`/download` 结尾及 `/api/uploads/`；`HEAD`、204 与非压缩类型直通；`gzipResponseWriter` 实现 `Flush()` 与 `Unwrap()`，即使被流式接口使用也不破坏 `http.Flusher`/`ResponseController` |

### 12.3 前端减负规则（前端 worker `gemini-helium` 实现，commit `f3992bf9`）

1. **聊天页 `/chat`**：
   - 挂载时统一通过 `bootstrapSnap` 拉 `/api/chat/bootstrap` 填充侧栏 bots、groups、chief_id；`activeChatId` 一旦从 `bots` 中解析出 `home_chat_id` 即触发历史加载。
   - **移除常驻全量轮询**：runs 列表仅在用户打开 `@` 任务提及弹窗时通过 `api.runs(signal, 200)` 拉取；消息中的 `#N` 事项编号维护本地缓存 + 已请求集合（`requestedItemNumsRef`），按缺失的 number 调 `api.itemsByIds` 批量补拉；深链 `?item=<n>` 只按编号拉单条详情。
   - **SSE 重连**：`lib/sse.ts` 引入指数退避 + ±20% 抖动（3s 起步，翻倍至封顶 30s，连接稳定或收到消息后重置）；`use-chat-stream.ts` 区分「首次 live」与「断线后重连 live」，首次不额外拉历史，重连时 2s 防抖合并 `refreshHistory`。
2. **凭据页 `/credentials`**：全部筛选（`status`、`status_class`、`q` 200ms 防抖）和翻页（`PAGE_SIZE = 100`，`page`/`offset`）交给服务端，轮询间隔 15s；翻页/筛选期间用 `lastDataRef` 保留上一页数据避免骨架屏闪烁；徽标计数优先使用后端 `counts`/`class_counts`（不再用当前页 `items` 重算）；删除最后一条且非首页时自动回退一页。
3. **设置页 `/settings`**：`settings` 主体仅进入/保存后拉（30s 低频兜底）；`proxyPool`、`llmProfiles`、`systemSandbox`、`systemQueue` 等附属请求通过 `scope = tabMatches ? 'key' : null` 仅在对应 tab 激活时挂载与轮询。
4. **其它页面**：首页将重复的 loot 查询合并并放宽轮询至 15–20s；`/runs` 轮询 8s（有 running 时 5s）；`/usage` 中用于标签映射的 runs 列表不再随 usage 每 30s 刷新；`/findings`、`/assets`、`/traffic` 轮询放宽到 15s。

### 12.4 实测数据与排障提示

- 优化后服务器回环（`curl --compressed`）实测：`/api/runs` 79ms（gzip 后 77KB）；`/api/bots` 6ms；`/api/chat/bootstrap` 14ms；`/api/credentials?limit=100` 22ms（47KB）；`/api/credentials?limit=100&status_class=live_callable` 10ms（31KB）；`/api/credentials` 明文搜索 `q=sk-` 约 105ms（仍是对 4098 行做一次解密流扫描的正常量级）。
- 若怀疑前端加载慢，先区分「源站慢 / Caddy 或 Cloudflare 链路 RTT / 首屏 N+1 请求」：直接到 red142 上用 `curl --compressed -w '%{time_total} %{size_download}' http://127.0.0.1:18787/...`（带 Bearer token）量回环耗时；若本机 <30ms 而浏览器慢，检查公网 RTT 与是否触发了全量无 `limit` 的 `/api/credentials`。
- 不要给 `/api/credentials` 默认改回全量；如果脚本类工具确实需要遍历全库，使用显式分页循环（`limit<=1000&offset=N`）拉取，避免一次性 3.65MB 大响应。

---

## 13. Bot↔Worker 消息闭环、任务深度与前端响应式体系（`ff9b6a9f` / `c874b614`，已上线）

### 13.1 审计发现的存量重大 bug 与修复

| 问题 | 根因与后果 | 修复与测试 |
| --- | --- | --- |
| 跨段任务回执静默丢失 | `lastBotMsgSeq` 是 Orch 全局游标，但每个新 segment 的 session `Seq` 从 1 重排；第一段推进游标后后续所有 segment 的 `REPLY_TO_BOT`/`ASK_BOT` 都因 `Seq <= 游标` 被丢弃 | `Orch` 增加 `lastBotMsgSessKey`（取 `sess.ID()`），会话切换时游标清零；同会话内仍去重。测试 `TestFlushNewBotMessagesAcrossFreshSessions` |
| Bot 会话缓存句柄被 `ag.Close()` 关闭 | `kagent.Agent.Close()` 会调用 `sess.Close()`（`writer=nil`、`file=nil`），而 Bot `botSessionCache` 复用同一句柄；之后 `Append` 只写内存、**不再落盘**，重启后对话丢失 | `kagent.Options` 新增 `KeepSessionOpen`（`Close` 仅 `sess.Sync()`），Bot `executeTurn` 开启。测试 `TestAgentCloseWithKeepSessionOpenPreservesWriter` |
| 收尾时最后一条回执丢失 | worker 最后一条 `REPLY_TO_BOT` 进入 12s `runMsgBatch` 定时器；run 若在定时器触发前结束，`execute` defer 直接 `timer.Stop()` 丢弃 | defer 中取出 `leftover` 批次同步调用 `flushMessagesToBot`；批量窗口改为**从首条消息锚定 12s**（原来每来一条都重置计时器，事件不断则 Bot 永远收不到） |
| `bot_to_run` 重复投递竞态 | 立即推送与 2s 轮询并发 `SELECT` 同一批 `pending` 行，各自推进 `steerCh` 后才标 `delivered` | `ClaimPendingBotToRunMulti`（`FOR UPDATE SKIP LOCKED` 把 `pending -> injecting`），推送成功后标 `delivered`，渠道满剩余 ID `RequeueBotMessages` 回 `pending` |
| 长跑 Bot turn 的唤醒被重复领取 | `recoveryLoop` 每 30s 把 `claimed_at < now()-2m` 的 wakeup 放回 `pending`，而线上 `bot_turn_timeout_sec=1800`（30m）——Bot 还在跑 turn，已 claim 的 wakeup 每 2 分钟被重投一遍 | 新增 `activeTurns` 内存计数（`executeTurn` 统一 `MarkTurnStart/End`）与 `RequeueStaleWakeupsExcept`，超时上限 `max(bot_turn_timeout_sec+5m, 10m)`，并清扫不在进程内运行的孤儿 `thinking` 状态 |
| 邮件失败永久丢件与死循环 | `MarkBotMailProcessed` 在 turn 执行**前**调用，turn 三次失败重试时邮件已是 processed 不再触发；无 `item_id` 的 `reply_bot(requires_action=true)` 绕过 `maxMailHops`；自我 `handoff_to_bot` 先建 Item 再被拒留下孤儿 Item | 邮件改为 turn 成功后才 `MarkBotMailProcessed`；跳数统计不再限定 `itemID != ""`；`handleHandoff` 开头拦截 `ob.ID == from.ID`；wakeup 重试次数差一修正（`maxAttempts=2`） |
| `wrap_up` 只是普通文本、DeepLoop 睡 60m 不响应 | Bot 发 `mode="wrap_up"` 仅往文本里加「请收尾」，DeepLoop 退避睡眠期间 `sleepCtx` 不读 `steerCh`，醒来继续开新假设 | 新增 `Orch.RequestWrapUp`/`WrapUpRequested` 标志 + `steerWake` 边沿通知 channel，`Steer` 入队即唤醒退避睡眠；DeepLoop 顶部与每段结束检查 `WrapUpRequested` 以 `stopReason="bot_wrap_up"` 干净退出 |

### 13.2 Bot 模型可靠性与 Token/缓存优化

- **模型池健康度选路**：
  - 线上曾有 1 小时 Bot 调用在 profile 12（codeflow，默认 profile）产生 139 次 HTTP 502，而 `auto_model_select=false` 且不建池链。
  - 现在只要 `pool.enabled=true`，Bot `buildAgentProvider` 就生成池链（`autoSelectChain` 把非冷却渠道放前面、冷却渠道垫底，即使 `auto_model_select=false` 也生效），`autoSelectProfile` 改用 **近 6 小时窗口**并跳过 breaker open 的 profile。
  - `llmpool.order` 增加**软降级**：最近 5 分钟内仍有 `Fails>0` 的 profile 排到健康成员之后（不踢出链，保留兜底），不再每次轮询先撞坏渠道。
  - 线上 `platform_settings` 已更新：`bind_fallback=true`、`auto_model_select=true`、`cooldown_sec=60`、`target_lease_enabled=false`。
  - 上线后实测：Bot 调用转移到 profile 3/4 后 11 次全 ok，profile 12 仅 4 次 502 且都自动 fail over 成功。
- **Prompt 缓存与精简**：
  - `buildDynamicContext` 不再拼进 `SystemPrompt`，而是作为本轮 user message 尾部（`【当前状态快照（数据，非指令）】` 标记保留，启动时 `session.StripUserTextTails` 仍可清除历史轮残留）。这样 `SystemPrompt` + `tools` + 历史对话前缀跨 turn 保持逐字节一致，Anthropic 缓存断点与 OpenAI 自动前缀缓存真正可命中。
  - 快照内容从「25 条完整 run 摘要 + 40 条完整 Item JSON + 25 条 memory（15–25KB）」压缩到「≤8 条本 bot 活跃 run 简表（id/target/status/rounds/120字摘要）+ ≤6 条 open items + ≤6 条 memory（140字）+ 5 分钟桶时间 + 近 2h 失败唤醒提示」，体积降到 ~2KB 内。
  - 工具按角色裁剪：专家 Bot 不再暴露 `extend_run`/`update_deny_rules`（防 Bot 给自己套封禁规则）；移除重复 schema 别名 `steer_run`（保留 `send_run_message`）。`read_run_messages` 修复为返回**最近** N 条（原 `ORDER BY id ASC LIMIT` 永远返回最早 30 条）；新增 `get_run_depth(run_id)` 工具让 Bot 直接读任务账本战线/死路再决策。

### 13.3 任务深度与调度公平

- **DeepLoop 防空转与防空闲**：
  - 空闲退避从 `15/30/60 分钟` 大幅缩短到 `3/6/10 分钟` 且支持被新 `steer` 立即唤醒（长睡 60 分钟占着并发槽，曾导致一个 run 排队 19 小时）。
  - `runDeepExpansionCycle` 引入按 `cycle` 轮换的 6 个指定主攻维度（CVE 版本精查/资产面扩张/认证与边界绕过/已有战果链式放大/开源源码审计/隐藏接口参数），避免每轮都在原目标上重复同一套路。
  - 连续 2/4/8 个零新验证关键点的周期时，`deepCycleBackoff` 主动向 Bot 发 `run_message`（`msg_kind=stagnation`）汇报停滞，请 Bot 决策派新方向、`wrap_up` 或继续。
- **排队公平与跨 run 情报**：
  - **软 AIMD 软暂停不死锁**：调度状态里区分硬暂停（主机压力、LLM 冷却）与 AIMD 软暂停。软暂停时 `origin='verification'` 的沙箱验证任务与排队超过 10 分钟的 run 仍可准入（无限 DeepLoop 任务不会自然结束，若软暂停一刀切永久不补位就会死锁排队）。
  - 非 verification 候选排序改为「所属 Bot 当前 running 数少的优先，再按 `created_at` FIFO」，避免某一个高产 Bot 占满所有槽位。
  - `Manager.Create` 去重从原始 URL 字符串改为 **canonical host:port**（如 `/geoserver/wfs?...` 与裸域名不再各开重复 run，`verification` 除外）；同一 `ItemID` 下新建 run 时把兄弟任务的摘要注入 objective 提示，避免从零重复探测。
  - `/api/runs` 列表项新增 `last_progress_at`（最近业务进展事件时间）与 `stagnant`（运行中且 30 分钟无进展事件）。

### 13.4 前端响应式组件系统重写（`c874b614`，worker `gemini-helium` 实现）

- **统一组件**：新增 `ResponsiveDataTable`（`lg+` 渲染表格、`<lg` 按 `mobile` 优先级 `primary/secondary/meta/hidden` 自动或自定义渲染卡片，删除 `TableCell` 全局 `whitespace-nowrap`）；`ListSkeleton`/`ListEmpty`/`ListError`；`DataToolbar`；`MasterDetailLayout`；`FormGrid`/`KeyValueGrid`。
- **Dialog / Sheet 规范化**：`DialogContent` 与 `SheetContent` 增加 `size` 档位并支持 `DialogBody`/`SheetBody` 三段式滚动（Header/Body/Footer 固定区 + 滚动区，`DialogFooter` 去除负 margin）；修复 `bot-detail-sheet.tsx` 在 Sheet 内嵌 `AlertDialog` 的同 z-50 抢焦点问题（改为内联确认或协调打开）。
- **全页面迁移**：`traffic`、`assets`、`usage`（3 张表）、`system`、`failover-pool` 全部迁移到 `ResponsiveDataTable`；`skills` 三栏固定像素布局改为 `MasterDetailLayout`；`settings` 侧边 tab 在窄屏改横向滚动/下拉并清理固定 `grid-cols-[...px]`；`runs` 手写双套列表合并进 `ResponsiveDataTable`；`chat` 窄屏侧栏/弹层固定宽适配；验收 `npm run typecheck`、`test:i18n:strict`（0 缺失）通过。

## 14. 跨 run 假设/死路注册表、主人消息优先级插队与渠道 failover 兜底（`2d8fa03a`）

本节落地上一轮遗留的三项深度优化：

### 14.1 跨 run 共享假设与死路注册表

- **问题**：上一轮只在同一 `ItemID` 的兄弟任务之间传递摘要，且只在无 `running` 兄弟时才带历史已结束任务；不同 Item 或 Bot 在不同时间针对同一目标主机新开任务时，仍会重复提出并验证早已证伪的假设，跨进程重启也会丢失账本上下文。
- **存储**：新增 `v2_hypothesis_registry` 表（`PRIMARY KEY (target_key, signature)`，`source_runs text[]` 记录观测来源 run，记录 `kind/title/status/outcome_note/updated_at`）。签名对 `kind + title` 做小写化、去空白与标点后的 SHA1 前 12 位归一，使不同措辞的同一假设合并到同一行；终态（`refuted`/`exhausted`/`verified`）不会被其它旧快照的 `open`/`active` 回退。
- **采集器**：`startHypothesisRegistryCollector` 每 45s 增量读取运行中任务的内存 `LedgerHandle().SnapshotAll()`（回退到磁盘 `ledger.json` 经 mtime 缓存的 `readLedgerDisk`），按 canonical `host[:port]`（剥离默认 80/443 端口）upsert 假设与 `DeadEnds`。全程后台执行，不阻塞 Orch 热路径锁。
- **新任务注入**：`Manager.Create` 对所有非 `verification` 任务调用 `sharedHypothesisBrief`，注入 ≤2.6KB 分桶简报：「已证伪/多次未突破方向（附原因）」「兄弟任务正在探索的方向（避免撞车）」「已出成果的方向（优先利用立足点纵深）」，并提示若有强新证据可在 `HYPOTHESIS` 中写明差异点再推翻重测。

### 14.2 主人消息优先级插队（抢占后台唤醒 turn）

- **问题**：`drainOnce`（后台 wakeup turn）与 `runChatTurnAsync`（主人私聊）串行竞争同一把 `rt.mu`，且 `bot_turn_timeout_sec` 可达 30 分钟——后台 turn 一旦跑长 LLM 循环或工具链，主人发消息只能干等。
- **实现**：`BotRuntime` 新增 `bgCancel/bgPreempted/pendingIDs`（由 `stMu` 保护）。`drainOnce` 的后台 turn 使用独立可取消 `turnCtx`；主人私聊 `runChatTurnAsync`、`runRichChatTurnAsync` 及群聊 `runGroupRound` 在获取 `rt.mu` **之前**先调用 `rt.preemptBackgroundTurn()`（只取消后台 wakeup turn，绝不取消主人对话自身）。
- **无损退回**：被抢占后 `drainOnce` 从 `takeBackgroundOutcome` 取出本次已 claim 的 wakeup IDs，调用 `RequeueWakeupIDs` **原样退回 `pending`（不增加 `attempts`、不延迟 `run_at`）**，避免主人一句话把任务结案/邮件唤醒事件消耗掉。
- **会话表面完整性**：取消可能发生在模型已发出 tool_use 而工具结果尚未落盘的瞬间；由于 Session 句柄在 `sessCache` 中复用（不会重新走 Open 时的崩溃修复），取消后主动调用 `closeInterruptedToolPairs` 扫描 `DeriveMessages()` 中未配对的 `tool_use` 补写 `is_error=true` 的中断说明 `tool_result` 并 `Sync()`，保证下一轮主人对话发给模型 API 绝不会触发孤儿 tool_call 400 错误。前端收到 `chat_error{silent:true}` 清掉被掐断的后台半截流式气泡。

### 14.3 429/5xx 自定义规则的 failover 兜底

- **问题**：用户若在 `Retry.ErrorRules` 给 429/5xx 配 `retry_same` 且设了很大的 `Retries`，或配 `reject`（原实现 `reject` 直接 yield 错误返回且 `recordFailure` 跳过健康统计），会导致请求卡死在故障渠道上反复重试，既不切换池内健康渠道也不触发熔断。
- **修改（`next/llmpool/llmpool.go`）**：
  - 单成员 `retry_same` 重试上限硬封顶 `retries <= 2`（最多 3 次尝试），`RetryWait` 封顶 3s，随后必定 fail over 到下一可用成员。
  - `reject` 规则仅对请求形状类 4xx 生效；遇到 `408/429/5xx` 一律按渠道故障 `failover` 处理，且 `recordFailure` 对 408/429/5xx 即使命中 `reject` 规则也照常 `health.Trip` 记入熔断与软降级统计。
  - 回归测试覆盖：429 + `Retries=20` + `retry_same` 规则下失败渠道最多调 3 次即切到健康成员一次成功；`5xx: reject` 规则下仍自动切换且失败成员健康计数增加。

### 14.4 平台默认模型渠道切换立即生效修复（`3426e8c4` / `6b205921`）

- **现象**：主人在「模型页」把默认激活渠道切换为新渠道后，平台调用量仍绝大多数打在旧默认渠道上（线上实测 30 分钟内 `a6` profile 8 被调 609 次，`super` profile 13 仅 91 次）。
- **根因（三处叠加）**：
  1. `Manager.Create` 在调用方未指定 `model_config_id`（传 0）时用 `Resolve(0)` 解析出**当时的默认渠道 ID 并永久写入 `v2_runs.model_config_id`**，导致所有在跑任务每次请求都 pinned 在创建时的旧渠道，改默认渠道对在跑任务完全无效。
  2. Bot 侧开启 `auto_model_select=true` 时，`autoSelectChain` 按近 6h 历史成功率选出的 profile 放在 `chainIDs` 头部（线上 Bot 因此一直跑 profile 3 而非新默认 13）。
  3. 存量 18 个在跑任务 `model_config_id` 已固化为 8，单纯改代码只对未来新任务生效。
- **修复**：
  - 未显式指定 `model_config_id` 时 DB 保持存 `0`（仅做存在性校验）；`chainProvider` 每次 LLM 请求都会重新 `resolveMembers` 读取 `is_default`，因此在跑 Worker 任务**下一轮 LLM 请求即切到新默认渠道**，无需重启或重排。
  - `models.Manager.SetDefault` 成功后顺带调用 `Store.UnpinImplicitActiveRuns`：把所有 `status IN ('running','queued')`、`model_config_id` 等于**旧默认渠道 ID** 且 `profile_ids` 为空/`[0]` 的任务清回 `model_config_id=0`（用户显式指定了 `profile_ids` 或多模型链的不动）。
  - 运行中的 `execute()` 在启动时捕获的 `r.ModelConfigID` 快照原本终生不变，即便事后改库/切默认渠道内存快照仍是旧 ID；为此 `chainProvider` 增加 `WithDynamicPinned` 回调，凡未显式指定 `profile_ids` 链的运行中 Worker 每次 LLM 请求前实时读 `v2_runs.model_config_id` 决定 `pinnedID`（`6b205921`）。实测上线后 30 秒内 Worker 主流量（41 次）全部切到默认 `super(13)`，仅偶发报错时触发池内兜底。
  - Bot 未单独绑定模型时（`pinned==0` 且池开启），构建 `chainIDs` 后强制把**当前健康的默认渠道放到链首**，历史 auto-select 优胜渠道退居第二顺位兜底；若默认渠道熔断打开则仍自动跳过防卡死。

### 14.5 漏洞发现页服务端分页、高级筛选与轻量化重写（`e1b57ea3` / `b9b440e4`，已上线）

- **卡顿根因**：原 `/findings` 页一次请求 `limit=500` 完整行，实测响应 **3.81MB / 174–243ms**（`v2_loot` 中 `poc_content` 单行最大 105KB、`baseline_content` 104KB 也随行下发）；前端同屏挂载 500 张未 memo 卡片（每张含 2 个 Radix Select 下拉，共 1000 个下拉实例）并平铺大段文本，每 15 秒轮询。且线上 `v2_loot` 9121 条中约 8425 条（92%）是 `credential` 类探针记录，真正的非凭据漏洞/线索仅约 699 条，被噪音淹没。
- **后端（`e1b57ea3`）**：
  - `GET /api/loot` 改为返回轻量 `LootSummary`（不含 `poc_content`/`baseline_content`/`evidence`，只给 `has_*` 标记；`plain` 截断 ≤600 字；凭据明文 `secret` 保留）+ 服务端分页（默认 50、上限 200，返回 `total/limit/offset`）+ 10s 缓存的 `facets`（severity/category/verdict 聚合与漏洞/凭据 scope 总量）。实测单页响应 **3.81MB → 34–57KB**（缩 ~99%），接口耗时 48–380ms。
  - 多维筛选：`scope`（`vuln` 默认排除凭据 / `credential` / `all`）、CSV 多值 `verdict`/`severity`/`category`/`kind`/`vuln_class`/`disposition`（`open` 同时匹配 `''`）、`target`、`q`（转义 LIKE 通配符）、`manual`、`has_poc`、`has_secret`、`days`/`from`/`to`、`sort`（`default`/`recent`/`severity`/`target`）。新增 `v2_loot` 4 个复合/单列索引迁移。
  - 新增 `GET /api/loot/{id}` 完整详情（实测 ~5ms）、`POST /api/loot/batch`（批量 disposition/note/tags，≤500 条）、`GET /api/loot/export`（服务端按当前筛选导出最多 5000 条 Markdown，`text/markdown` 绕过 gzip 包装）。
- **前端（worker `gemini-helium`，`b9b440e4`）**：
  - 一级 Scope 页签「漏洞发现（默认） / 凭据成果 / 全部」；严重度五档卡片改多选；分类、verdict、处置状态多选下拉 + 更多筛选折叠面板 + 可单条移除的筛选 Chips + URL query 全量同步（刷新/分享不丢）。
  - 服务端分页（30/50/100 页大小切换）+ 页码越界自动收敛；卡片 `React.memo` + 折叠态轻渲染，展开详情才调 `getLoot` 并缓存结果，明文凭据完整显示带一键复制。
  - 复选框多选后吸顶批量处置条批量更新；Markdown 导出通过 `downloadAuthorizedFile` 携带 Bearer Token 拉取当前筛选的全量报告。
  - 本地复核 `typecheck` 与 `test:i18n:strict`（1435 keys / 1621 entries）通过；线上实测分页第 2 页 89ms、详情 5ms、批量接口正常。

### 14.6 DeepLoop 无尽自治的优雅退出看门狗（`14493c2c`，已上线）

- **原则**：DeepLoop 保持「不设总轮次/总时长上限」的设计；只有当**持续没有任何进展信号**或**沙箱卡死**时才优雅退出，把并发槽位还给新任务，绝不无限空转霸槽。
- **进展信号（任一即重置停滞时钟）**：新假设入账、宿主验证通过的新战果、自动收割到新凭据、bash 非错误非超时且有新输出、假设被证伪结案。`postExecute` 同时统计沙箱健康：连续命令超时与连续后端错误。
- **三级升级**：
  1. 空闲 ≥45 分钟（默认）：发出 `stagnation` 事件（写入事件流并转发给负责 Bot 的消息队列），提示 Bot 立刻改方向或 `wrap_up`，每 10 分钟最多一次；任务继续跑不中断。
  2. 空闲 ≥120 分钟：`stop_reason=stagnation` 优雅退出，任务状态记 `stopped`，保留账本/证据/报告，Bot 收到 `run_finished` 可重新指派方向。
  3. 沙箱卡死：30 分钟内连续 ≥6 次命令超时，或连续 ≥8 次后端错误 → `stop_reason=sandbox_stalled` 优雅退出（PreStep 每步快速检查，不必等当前段跑完）。
- **可配置**：`settings.agents.stagnation_no_progress_min / stagnation_hard_exit_min / stagnation_nudge_min / sandbox_stall_timeouts / sandbox_stall_window_min / sandbox_error_burst`（默认 45 / 120 / 10 / 6 / 30 / 8）。
- **可观测**：`GET /api/runs/{id}/depth` 新增 `stagnation` 快照（`last_progress_at / progress_signals / idle_minutes / consec_timeouts / consec_backend_errors / exit_reason`）。
- **验证**：5 个看门狗单测 + 全量 `kernel/orch` 测试通过；部署后线上 depth API 已返回实时 `stagnation` 字段（`progress_signals: 2`），13 个运行中任务正常推进。

### 14.7 凭据噪声治理、Bot 凭据直连工具与调度饥饿修复（2027-01-01，已上线）

针对线上核查发现的三个问题（凭据库 6100+ 行 92% 为无用凭据、Bot 看不到明文/只能开 Worker 验证、Worker 排队饥饿）的根因修复：

- **凭据噪声源头过滤**（`next/credvault/filter.go` + `vault.go`）
  - `Ingest` 一律拒绝 `ya29.*` 临时 Google OAuth access token（约 1 小时过期，此前线上 660+ 行、绝大多数 `oauth_revoked`）。
  - 自动来源（`sandbox_file` / `notes` / `auto_bash` / `loot`）经 `ShouldSkipAutoIngest` 过滤：残缺的 service_account JSON、无 verifier 的 `credential` 占位符不入库；worker 显式 claim 与主人手动录入不受该过滤影响（保留人工可控性）。
  - `extractKeysFromText` 在收割阶段就跳过 `ya29.`，不再对临时 token 反复判活。
  - `probeBatch` 的 `ListCredentialsNeedingProbe` 增加冷却：永久死类（revoked/oauth_revoked/billing_depleted/malformed_secret/incomplete_pair/unsupported_verifier/proxy_blocked）不再被反复探测；`network_error` 6 小时冷却。
  - **存量一次性清理**（`RunNoisePruneIfNeeded`，幂等 setting 标记 `credential_noise_prune_version=1`）：删除 `oauth_revoked`、`malformed_secret`、`incomplete_pair`、`kind=google_access_token`、以及 `provider IN ('credential','openai_compatible') AND status_class='unsupported_verifier'` 的行。真正 revoked 的 AI Studio/OpenAI/GitHub key 仍保留为去重墓碑（避免重新入库重复探测），UI 默认折叠在 dead 组。
- **Bot 原生凭据工具**（`next/agents/credential_tools.go`，总管与专家 Bot 均可用）
  - `search_credentials`：按关键词/组/状态类/分类/provider 查凭据库，返回**完整明文 secret** + 判活状态 + 来源任务 ID，只读不探测；替代「为看明文开 Worker」。
  - `probe_credential`：宿主侧单 key 复验（`credvault.ProbeByID` / `Ingest+Probe`，经 `proxyhttp` 代理沙箱与合规门禁，几秒返回），不走 Docker Worker 队列。
  - Bot 提示词明确：查/验单个 key 必须用这两个工具，禁止为此 `launch_run` / `verify_in_sandbox`。
- **调度与队列修复**（`next/manager/manager.go`）
  - CPU 压力暂停时（仅 CPU 高压、非内存/磁盘硬压力、非 LLM 冷却），`origin='verification'` 的短验证 worker 仍可放行；普通排队任务继续等待。
  - 目标主机租约（`target_lease_enabled`）不再阻塞/占用 verification worker：验证 worker 本来就是要对正在深挖的同一主机做交互测试。
  - Bot 自身 `max_concurrent_runs` 配额增加饥饿逃生：排队超过 10 分钟的任务不再被 Bot 自己的配额卡死（配额只抑制突发启动）。
  - 顺带修复两处存量 bug：`scanBot` 未把 `pgx.ErrNoRows` 映射为 `ErrNotFound` 导致 `GetChiefBot`/`GetBot` 找不到记录时报原始错误；`EnqueueWakeup` 在并发插入冲突时同语句快照看不到胜出行会报 `no rows`，现增加二次读兜底。
- **测试**：`next/credvault/filter_test.go`、`next/agents/credential_tools_test.go`、`scheduler_extra_test.go`、`scheduler_pressure_test.go`（租约绕过、CPU 压力放行验证、凭据明文搜索与合规门禁短路）与全量 `next/agents` 集成测试（本地 PostgreSQL）通过。

### 14.8 前端页面全面优化与审计 57 项修复（2027-01-02，已上线）

基于 1440px/390px 截图与逐页代码审计出的 57 条问题，前端重写由 antigravity `gemini-4-neon` worker 完成（`db73a6f5`），主协调者补了 4 个后端契约修正（`d9674cee`）并审出 4 条低/中危回归后修复（`4475b235`），全部合入 `feat/infra-rewrite`（远端 HEAD `4475b235`）并部署 red142。

- **后端契约修正（`d9674cee`）**
  - `Service.ResetChat`：重置 home 会话时新会话 `kind=home`，把 `bots.home_chat_id` 指向新会话并写摘要（原先前端重置后永远停在已关闭旧分段）；非 home 会话保持 `kind=chat`。PG 测试 `next/agents/reset_chat_test.go`。
  - `Manager.Extend`：`max_duration_sec<=0`（不限时长）直接拒绝（`run has no duration cap`），不再把无限 DeepLoop 变成有限上限。
  - `Manager.SendRunMessage`：仅 `queued/running` 与存在的 run 可投递，否则返回明确 400（`run is not active` / `run not found`），不再出现「已发送」假成功。PG 测试 `next/manager/extend_send_guard_test.go`。
  - `GET /api/assets` 新增 `triage_status` 过滤。
- **前端 P0 修复（正确性/规则）**
  - 设置页：`bot_max_steps` / `bot_turn_timeout_sec` 接受 `0=不限` 且与后端范围一致（0 或 1..10000 / 30..604800），`DEFAULT_AGENTS` 改 0/0/0；新增看门狗 6 字段（`stagnation_no_progress_min/hard_exit_min/nudge_min`、`sandbox_stall_timeouts/window_min/error_burst`）与 `patrol_backoff_*` 输入；移除 full_auto 下无效的 `auto_launch_enabled` / `auto_approve_max_concurrent_runs` / `supervisor_auto_reply` 控件与 patch 字段（省略保留旧值）；修正「凭据绝不泄露/审批」等过时文案。
  - 自动化设置：范围 hint 改为 `0=不限` 或 `1–256`、cap 默认 128、阈值 40–98/99；客户端严格整数校验（杜绝 `NaN→null`）与 `min<=max`（`min>cap` 不再误拦，随后端校验）；`off` 模式说明纠正。
  - 系统页：`max_concurrent=0` 显示 `不限/∞`；队列列表补 `queue_blocked_reason`、深度计数（`hyp_verified/hyp_total`、`hyp_active`、`expansion_cycle`、`current_hypothesis`）、`stagnant` 与 `last_progress_at`（`hyp_active` 后缀 i18n 化，`4475b235`）。
  - 任务详情：`stop_reason` 本地化（`completed/cancelled/timeout/max_rounds/stagnation/sandbox_stalled`），优雅退出用琥珀色 Stop note 而非红色错误框；不限预算显示 `∞ / 不限`、不再画 0% 进度条；队列徽标仅 queued 显示并带 `∞` 与阻塞原因；`Steer` 仅活跃任务、`Extend` 仅 `max_duration_sec>0 && running`；`DenyRulesDialog` 改用 `user_deny_rules` + 规范 kind（`domain_suffix/exact_domain/fuzzy_domain/cidr/exact_ip/fuzzy_ip`），且仅在打开/切换 run 时回填，轮询刷新不再清掉未保存编辑（`4475b235`）；DepthTab/Overview 新增看门狗卡（idle_minutes、last_progress_at/last_nudge_at、progress_signals、consec_timeouts/backend_errors、exit_reason）。
  - 新建任务/列表：移除 `url_prefix`、`allowPublicEgress` 默认 `true`；轮次列显示 `n / ∞`、running 行显示 `stagnant` 琥珀提示与 `last_progress_at`。
  - 凭据页：新增 provider 过滤（`provider` 查询参数 + `provider_counts` 下拉 + 点击 badge 过滤），折叠计数不跳变（筛选/全库双计数缓存），KPI 激活态与 `groupOpen` 解耦，group KPI 激活时仍可点表头折叠（`4475b235`），移动端工具栏收紧，长 JSON 明文行 `min-w-0` 不裁切；明文完整展示与一键复制不变。
  - 漏洞发现页：Verdict Clear 恢复默认 `verified` 而非扩大到 `all`；删除重复快捷 pill、`More filters` 自动展开；加载中总数显示 `—`；未选时不再占位批量条；凭据行折叠/展开不再重复明文；处置状态 `open` 使用独立 key「待处理」；`?focus=<id>` 深链；移动端严重度条压缩。
  - 用量：导出带 `days`、`resolveRunId` 优先 `row.run_id`、每日趋势副标题与柱口径统一、零值不画 4% 柱、补齐窗口内无数据日期、明细表补 Cache write 列。
  - 资产/流量：资产加 `min_score` / `triage_category`（`scoreAsset` 的 6 类）/ `triage_status` + 服务端分页 + 鉴权 CSV 导出 + 手动添加解析 `ip:port`/`domain:port`/URL；流量加 method/host/status/run_id 筛选，行点击走 `GET /api/traffic/{id}` 拉完整未截断报文。
  - 技能/对话/首页/导航/模型：修复桌面端 Skills 详情空面板（`MasterDetailLayout` 仅在无选中时显示 emptyDetail）；重置会话立即切到 `res.id` 并在发送时使用；Bots 侧栏新增 `+` 打开 CreateBotDialog；移除 supervised / 公网审批开关、ItemDetailDialog 审批按钮与「Approval needed」toast、改为全自动只读说明；instructBot 失败保留首页输入并提示；`extractRunIds` 支持 `r`+12 位时间+12 hex 与旧 `r_` 格式、`extractItemNumbers` 扩展；`loadEarlier` 保持滚动位置；首页最新发现 `sort=recent` + 带筛选/`focus` 深链 + 队列状态展示；活动流 16 种 kind 中文化/图标/跳转；移动底栏改为 态势/对话/发现/运行；模型渠道 `max_tokens_field` 仅 openai 可选、Anthropic Base URL 可留空（默认 `https://api.anthropic.com`）。
- **视觉/主题**：Dialog/Sheet/AlertDialog 遮罩改 `bg-black/50 + backdrop-blur-sm`；Tangerine 主色 `oklch(0.55 0.17 36.44)`（白字对比 5.25:1，原 3.62:1）并抬升侧栏相对背景层次；Soft Pop 浅色 `--secondary` 改浅底深字（13.3:1，原 2.49:1）；默认浅色 `--background` 与白色卡片区分。
- **mock server**：补齐 13 类端点（loot 分页/facets/batch/export/单条、credentials provider/counts、assets 过滤/CSV/CRUD、traffic 过滤+全量详情、activity+SSE、depth+RunCard 字段、user_deny_rules、extend/steer/reset/settings 行为、skills 写接口、usage by-run `run_id`+`cost_eur`、export `days`），并补 `/chat/bootstrap`、`/runs/{id}/files`、`/storage/stats` 使所有页面 0 404。
- **验证**：`npm run typecheck`、`npm run test:i18n:strict`（1567 keys / 1780 zh-CN 条目）、`npm run build:static` 通过；Playwright（`/usr/bin/google-chrome`）17 路由 × 1440×900 / 390×844 零 404/500、零 JS 错误、零横向溢出；独立复核 12 页桌面 + 6 页移动端同样干净。7 个只读评审 agent 对 diff 复核后确认 4 条回归并已修（`4475b235`）。

## 15. 已知遗留优化候选（未在本轮实施，供后续排期）

以下项已在评审中识别，但因风险或工作量暂未在本轮落地：

1. **`platform-egress` 动态重载合规规则文件**：当前 `deny-rules.json` 更新后需重启 `platform-egress`（或 `Push` 时顺带 SIGHUP/重载信号）才能热生效。注意重启顺序：须先确保策略目录文件已生成，避免启动时 `deny_rules=0`。
2. **`v2_http_records` 正文全文检索**：默认 `QueryHTTPRecords` 已改为对 `url`/`host`/`left(resp_body, 8192)` 做 `ILIKE`，超大正文的深度全文检索建议走专门导出分析或 pg_trgm GIN 索引（需评估 1.3GB 表建索引的磁盘与写入开销）。
3. **Bot 会话 `s.events` 内存瘦身**：LRU 已限制缓存会话数 ≤64，但单个长会话在压实（`ReplaceSurface` / `CompactLogFile`）后，内存 `s.events`/`bySeq` 仍保留已被折叠的原始事件直至重新 Open。后续可在压实后重新 Open 句柄释放旧 event 切片。
4. **旧版本测试环境依赖**：本地非 root 用户（uid 1000）直接跑全量 `go test ./sandbox/` 时，`TestTaskDirectoriesRequireTrustedParents` 与 `TestDockerFailedStartRetainsContainerUntilConfirmed` 会因 `trustedOwner` 要求目录属主与运行身份严格匹配而失败（在未改动的基线提交上同样复现，CI root 环境下通过）。本地验证 sandbox 非特权相关单测时可跳过这两个属主检查用例。
