# Safeguard (Rust)

Safeguard 是基于自主安全探索与纵深防御架构完全用 **Rust + React/TypeScript** 构建的轻量级、高性能安全协同平台。

全栈以 **9 个高内聚 Cargo Workspace Crate + 嵌入式 SQLite (WAL) + Zstd 内容寻址存储 + 内嵌静态分块控制台** 编译为单个零外部数据库依赖的原生可执行文件 `safeguard`，同时在**资产存储占用、吞吐量、分页检索、安全隔离纵深、人工审批闭环与开箱即用体验**上实现生产级加固。

---

## 核心架构与 Crate 职责

```
crates/
├── safeguard-core      # 核心模型、资产规范化与 16B BLAKE3 去重键、无锁 ScopeIndex/AssetBlacklistIndex/TaskScopeIndex、Skill 解析
├── safeguard-storage   # SQLite WAL (1写+4读池+mmap)、Zstd 内容寻址 BlobStore (带解压炸弹上限)、FTS5 流量检索、.sgarch.zst 归档
├── safeguard-llm       # OpenAI / Anthropic / Responses 统一客户端、禁止重定向密钥泄露、令牌桶限速、熔断器与有界 SSE 解析
├── safeguard-guard     # RegexSet 单遍引擎 (带超限回退)、全局规则不可降级、全字段递归 JSON 审计、fail-closed LLM 安全裁判与异步审批门
├── safeguard-notify    # 钉钉/飞书/企微/Telegram/Webhook/STARTTLS 邮件推送、DNS 钉选防 Rebinding SSRF、凭据脱敏与改址防绕过
├── safeguard-traffic   # hyper + rustls + rcgen 约束型 MITM 代理、并发连接/Body 有界限制、DNS 黑名单硬拦截与优雅刷盘停机
├── safeguard-agent     # Planner/Worker/MainAgent/Retester 异步引擎、Linux bwrap + cgroup v2 沙箱、严格工具白名单执行门、资产补全与报告导出
├── safeguard-server    # Axum /api/v1/* 模块化路由、内嵌 React/Vite 控制台 (/)、Argon2id + 可吊销 Epoch JWT + 一次性 SSE Ticket
└── safeguard-cli       # 统一 CLI (serve / asset / fofa / shodan / task / report / guard / auth / bench)
web/                    # React 18 + TypeScript + Vite + Tailwind + TanStack Query + Zustand 控制台（由 node web/build.mjs 打包内嵌）
skills/                 # 可插拔安全操作指南与辅助侦察脚本模板
```

---

## 关键能力与纵深安全加固

1. **紧凑资产库与内容寻址去重存储**
   - IP 二进制 (`4/16B`)、16 字节 BLAKE3 去重键、冷属性 Zstd 压缩、`ArcSwap` 无锁内存企业归属 (`ScopeIndex`)，支持 `(kind, id DESC)` 覆盖 Keyset 游标分页。
   - **Zstd 内容寻址仓库 (`BlobStore`)**：大流量体（`>4 KiB`）与长活动（`>2 KiB`）全局引用计数去重落盘，内置 32 MiB/64 MiB 解压上限防御 Zstd 解压炸弹；漏洞钉选 (`finding_traffic_links`) 免疫配额回收。
2. **开箱即用的内嵌 Web 控制台（React + TypeScript + Vite + Bun）**
   - `web/` 使用 React 18 + TypeScript + Vite + Tailwind CSS + TanStack Query + Zustand 构建，通过 `node web/build.mjs` 编译分块资产并自动生成 `crates/safeguard-server/src/console_assets.rs` 嵌入二进制。
   - 6 大工作台：**指挥中心**（统一对话与任务线程、定向 Worker 纠偏、实时轨迹流与战利品面板）、**数据大屏**、**Agent 与进化**（可插拔能力编排、复用脚本库、Skills 编辑器、自进化建议）、**资产中心**（8 大专业分类、游标分页、FOFA/Shodan/ScopeSentry 同步与批量派发）、**人话简报区**（明文战利品复测、SARIF/HTML/Markdown/JSON 导出）、**系统设置**（大模型池、Guard 规则与全局黑名单、MCP、通知渠道与定时巡检）。
   - **全局高危审批闭环**：后端触发 `intercept_pending` SSE 事件后，控制台顶部告警角标与全局审批弹窗即时弹出，展示完整未截断工具参数供人工放行/拒绝。
3. **多层纵深防御（Defense-in-Depth）**
   - **沙箱与文件系统隔离**：Linux 环境下自动启用 `bwrap` 只读根文件系统 + 隐藏 `data_dir` 数据库/密钥目录 + 仅任务工作区可写 + 环境变量白名单 + cgroup v2 / 进程组强回收；任务工作区与 Skill 编辑器均执行逐级父目录符号链接检测与 `O_NOFOLLOW` 写入。
   - **执行期工具白名单与黑名单/范围门控**：`run_agent_loop` 在执行前严格校验每个模型发起的 `tool_call` 是否在当前 Agent 的允许工具集合内；`AssetBlacklistIndex` 支持大小写协议、userinfo 剥离、多进制/IPv4-mapped IPv6 与 URL 归一化，`web_fetch`/`tcp_probe`/MITM 代理同步强制执行黑名单与 `TaskScopeIndex` 范围拦截。
   - **Guard 不可降级与防绕过**：全局 `deny`/`ask` 规则不可被任务级 `allow` 降级；JSON 载荷全叶子字符串提取防御键名遮蔽；AI 安全裁判 fail-closed 且独立计费。
   - **认证、会话吊销与 SSRF 防护**：OS CSPRNG 生成 `jwt.key` 与盐值；JWT 校验 `alg=HS256` 与服务端 `token_epoch`，改密/退出/离线 `safeguard auth reset-password` 立即吊销历史 Token；SSE 使用 `POST /api/v1/auth/sse-ticket` 签发的 60s 一次性 Ticket，避免长效 JWT 出现在 URL；Notify/代理探测均启用 `SsrfSafeResolver` DNS 钉选防 Rebinding，LLM/Shodan/ScopeSentry/Notify 均禁止在复用已保存密钥时更改目标地址。
   - **安全响应头与下载隔离**：全局输出 `X-Content-Type-Options: nosniff`、`X-Frame-Options: DENY`、`Referrer-Policy: no-referrer` 与 CSP；HTML 漏洞报告导出强制 `Content-Disposition: attachment` + `sandbox` CSP。

---

## 快速构建与运行

### 1. 构建并内嵌 Web 控制台

```bash
cd web && bun install && bun run typecheck && cd ..
node web/build.mjs
```

### 2. 运行测试、静态检查与编译

```bash
# 运行全部 Rust 单元测试与集成测试（屏蔽环境代理避免环回测试走外部代理）
NO_PROXY=127.0.0.1,localhost no_proxy=127.0.0.1,localhost cargo test --workspace

# 静态检查（零警告）
cargo clippy --workspace --all-targets -- -D warnings

# 编译 Release 单二进制
cargo build --release

# 启动服务（HTTP API + Web 控制台默认 :8787，MITM 代理 :8788）
./target/release/safeguard serve
```

### 3. 常用 CLI 示例

```bash
# 批量导入并自动 DNS/HTTP/Favicon MMH3 异步补全
./target/release/safeguard asset import --file targets.txt --kind service --collection scope-a
./target/release/safeguard asset enrich --limit 200 --concurrency 64

# 创建任务（支持并发数、执行 Agent 与超时）
./target/release/safeguard task create --title "API Audit" --goal "Audit auth endpoints" --max-workers 4 --agent-key worker --timeout-seconds 1800

# 导出 SARIF 2.1.0 或 HTML 报告
./target/release/safeguard report export --format sarif --output findings.sarif.json
./target/release/safeguard report export --format html --output report.html

# 导出/恢复带 BLAKE3 校验的任务 Zstd 归档
./target/release/safeguard task archive --id 1 --output task1.sgarch.zst
./target/release/safeguard task restore --file task1.sgarch.zst

# 离线重置管理员密码并吊销所有历史 JWT 会话
SAFEGUARD_NEW_PASSWORD='NewStrongPassword123' ./target/release/safeguard auth reset-password

# 运行 10 万资产入库 + Keyset 分页 + Zstd 去重 + Guard 基准测试
./target/release/safeguard bench --assets 100000
```

---

## 许可证

沿用 [LICENSE](LICENSE) 中的 **AGPL-3.0-only** 开源协议，仅限个人学习、代码研究及授权隔离环境下的安全验证。
