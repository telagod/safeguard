# Safeguard (Rust Rewrite)

Safeguard 是基于 ARTEX 架构思路完全用 **Rust** 重写的轻量级、超高性能自主安全探索引擎（`rust-rewrite` 分支）。

相比原 6.4 万行 Go + 外部 PostgreSQL 架构，本版本以 **9 个高内聚 Cargo Workspace Crate + 嵌入式 SQLite (WAL) + Zstd 内容寻址存储** 编译为单个零外部数据库依赖的原生可执行文件 `safeguard`，同时在**资产存储占用、吞吐量、分页检索、工具拦截速度、安全加固与开箱即用体验**上全面超越原版。

---

## 核心架构与 Crate 职责

```
crates/
├── safeguard-core      # 核心模型、资产规范化与 16B BLAKE3 去重键、无锁 ScopeIndex、Skill 解析
├── safeguard-storage   # SQLite WAL (1写+4读池+mmap)、Zstd 内容寻址 BlobStore、FTS5 流量检索、.sgarch.zst 归档、冷图压缩
├── safeguard-llm       # OpenAI / Anthropic / Responses 统一客户端、令牌桶限速、阶梯熔断器与状态码覆盖规则
├── safeguard-guard     # RegexSet 单遍规则引擎、任务级规则合并、LLM 兜底安全审批、异步人工审批门
├── safeguard-notify    # 钉钉/飞书/企微/Telegram/Webhook/STARTTLS 邮件推送、SSRF 拨号防护、凭据脱敏与改址防绕过
├── safeguard-traffic   # hyper + rustls + rcgen MITM 录痕代理、有界通道批量落库、漏洞钉选免疫配额回收
├── safeguard-agent     # Planner/Worker/MainAgent/Retester 异步引擎、FIFO 准入、MCP (HTTP/SSE)、异步资产补全、SARIF/HTML 导出
├── safeguard-server    # Axum /api/v1/* REST + SSE 服务、内嵌零依赖 Ops Console (/)、Argon2id + HS256 JWT、FOFA 集合同步
└── safeguard-cli       # 统一 CLI (serve / asset / fofa / task / report / guard / bench)
```

---

## 全面超越原版的关键特性

1. **极致紧凑的资产存储与百倍级性能**
   - 原 PG 32 列宽表 + 19 个索引精简为核心 15 列 + 4 个索引（含 `(kind, id DESC)` 覆盖 Keyset 分页）。
   - IP 二进制 (`4/16B`)、16 字节 BLAKE3 去重键、冷属性 Zstd 压缩、`ArcSwap` 无锁内存企业归属 (`ScopeIndex`)，彻底消灭全局 DB 锁与全表扫描。
   - **Zstd 内容寻址分片仓库 (`BlobStore`)**：大流量体（`>4 KiB`）与长活动（`>2 KiB`）全局引用计数去重落盘，漏洞钉选 (`finding_traffic_links`) 免疫配额清理，配合 `PRAGMA incremental_vacuum` 防止磁盘膨胀。
2. **开箱即用、零外部依赖（重写高响应结果导向 Web 控制台）**
   - `web/` 采用**零外部运行时依赖的原生 ES 模块与设计令牌**完全重写（无 `node_modules` / 无 React / 无 Next.js），通过 `node web/build.mjs` 在毫秒级打包为单文件嵌入 `safeguard` 二进制：
     - **4 大结果导向工作台**：`成果交付 (#/outcomes)`（漏洞分级交付台、Lineage 证据链抽屉、SARIF/HTML/Markdown/JSON 鉴权导出）、`任务作战室 (#/missions)`（零依赖可拖拽缩放 SVG DAG、目标/约束、实时轨迹、旁路只读提问/主控指挥、沙箱工作区、任务级 Guard 规则、`.sgarch.zst` 导入导出）、`攻击面与流量 (#/surface)`（Keyset 游标分页、企业范围归属、FOFA 同步、FTS5 录痕与 Zstd Blob 分片查看/钉选）、`安全管控与平台 (#/platform)`（人工审批、LLM 兜底开关、规则演练、模型池熔断状态、MCP/通知渠道、技能与改密）。
     - **全端自适应响应式布局 + `⌘K` 全局命令面板**：桌面侧边栏 / 平板图标栏 / 移动端底部导航栏自适应，深浅双主题即时切换与 `rAF` 批处理 SSE 实时订阅。
3. **更严谨的安全纵深防御**
   - **Guard 拦截层**：`RegexSet` 单遍扫描 + 任务级动态规则 + 可选 LLM 兜底审批（独立 token 计量）。
   - **Notify 推送层**：拨号前 DNS/IP 级 SSRF 防护（拦截环回与 `169.254.169.254`）、目标地址变更强制重填凭据防掩码绕过、Markdown/Telegram HTML 实体截断安全转义、错误消息 Bot Token 自动脱敏。
4. **全栈单密码学/TLS 栈**
   - 全 Workspace 统一使用 `rustls 0.23 + ring`，无 OpenSSL、无 `aws-lc-rs`。
5. **完整闭环流程、优先级漏斗与边缘容错（Phase 3）**
   - **Round-0 最小范围拆解与预算收尾**：首次执行自动从目标提取最小作用域与操作约束；配置 `timeout_seconds` 的任务到期后经历 `settling`（停派发+宽限）→ 末轮汇总 → `timeout` 超时状态机收敛。
   - **状态化长驻进程与沙箱工作区**：支持 `shell_open/send/read/close`（均受 Guard 审计拦截与任务退出回收）、异步高并发 `tcp_probe` Banner 识别与自动入库、`canonicalize` 防逃逸/防符号链接绕过的任务工作区 (`/tasks/{id}/workspace`)。
   - **优先级漏斗与自适应环路控制**：按攻击面评分 (`score_asset_priority`) 优先调度未测资产；3 次重复相同工具调用触发硬死循环熔断，连续目标 WAF/429 拦截注入策略切换提示；Worker 零有效产出自动标为 `exhausted`，开放同名意图防重复派发。
   - **旁路只读提问与漏洞深化报告**：支持在不打断 ExplorationEngine 的情况下通过 `/tasks/{id}/ask` 读取图谱快照进行只读问答；支持 `/findings/{id}/deepen` 高优先级派生深挖与 `/findings/{id}/report` 生成结构化 Markdown 报告，以及代理 `SAFEGUARD_PROXY_BYPASS`、非 TLS 首字节探测直通与握手失败学习降级。
6. **全能力对齐并超越原版（Phase 4）**
   - **双层全局资产黑名单 (`AssetBlacklistIndex`)**：Guard 规则拦截 + MITM HTTP/CONNECT 代理建连前 `403` 硬拦截双重防御，无锁 `ArcSwap` 热更新。
   - **Token 预算护栏与 LLM 调用全量审计**：单任务 `token_budget` 与全局日预算 (`llm.daily_token_budget`) 硬熔断保护，自动记录 Zstd 压缩的每次请求/响应、按日/按模型聚合、连通测试及远程模型拉取。
   - **定时持续巡检与零开销暴露面漂移**：后台调度器自动周期触发任务、基于上次基线计算新增漏洞 Diff 并入队告警；SQLite 触发器以零额外查询开销实时捕获资产 `status_code` / `title` 漂移事件；支持 **Shodan**（含 0 积分计数、单 IP 端口/CVE 画像、`safeguard shodan` CLI 与 Worker 被动查询工具 `shodan_host_lookup`）、ScopeSentry 与 FOFA 多引擎同步、集合管理与批量任务编排（分类/模板/托管归档）。
   - **持久多会话 AI 对话、Prompt 版本控制与 Custom Tools / Skill 编辑器**：支持持久化对话（`@` 引用检索 + 沙箱上传）、Agent Prompt 在线编辑/版本回滚、Shell 安全单引号转义 Custom Tools（受 Guard 与黑名单约束）、跨任务工具审计与服务实时日志流（SSE）、漏洞分组/资产树视图及脱敏 `cURL` / `Python` PoC 一键生成。

---

## 快速构建与运行

```bash
# 运行全部单元测试与集成测试
cargo test --workspace

# 静态检查（零警告）
cargo clippy --workspace --all-targets -- -D warnings

# 编译 Release 单二进制
cargo build --release

# 启动服务（HTTP API + Ops Console 默认 :8787，MITM 代理 :8788）
./target/release/safeguard serve
```

常用 CLI 示例：

```bash
# 批量导入并自动 DNS/HTTP/Favicon MMH3 异步补全
./target/release/safeguard asset import --file targets.txt --kind service --collection scope-a
./target/release/safeguard asset enrich --limit 200 --concurrency 64

# 导出 SARIF 2.1.0 或 HTML 报告
./target/release/safeguard report export --format sarif --output findings.sarif.json
./target/release/safeguard report export --format html --output report.html

# 导出/恢复带 BLAKE3 校验的任务 Zstd 归档
./target/release/safeguard task archive --id 1 --output task1.sgarch.zst
./target/release/safeguard task restore --file task1.sgarch.zst

# 运行 10 万资产入库 + Keyset 分页 + Zstd 去重 + Guard 基准测试
./target/release/safeguard bench --assets 100000
```

---

## 许可证

沿用 [LICENSE](LICENSE) 中的 **AGPL-3.0-only** 开源协议，仅限个人学习、代码研究及授权本地隔离环境下的安全验证。
