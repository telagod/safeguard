# Safeguard

[![CI](https://github.com/telagod/safeguard/actions/workflows/ci.yml/badge.svg)](https://github.com/telagod/safeguard/actions/workflows/ci.yml)
[![Release](https://github.com/telagod/safeguard/actions/workflows/release.yml/badge.svg)](https://github.com/telagod/safeguard/actions/workflows/release.yml)
[![License: AGPL-3.0](https://img.shields.io/badge/License-AGPL%203.0-blue.svg)](LICENSE)

**Safeguard** 是基于 **Rust + React/TypeScript** 构建的自主安全探索与纵深防御平台。整套后端、嵌入式 SQLite (WAL) 存储、MITM 流量代理与 Web 控制台编译为**单个零外部数据库依赖的可执行文件**。

## 核心能力

- **多 Agent 自主编排与指挥中心**：Planner + 并行 Worker 泳道协作、实时定向纠偏、持久化 Agent 会话与战果专项对话。
- **V2 确定性验活漏斗**：Gate 1 静态过滤 → Stage 2 纯 Rust / 声明式 YAML 领域验证器（零 LLM 消耗验活与查额度）→ Stage 3 领域复测与明文战利品简报。
- **精细化资产与战果管理**：8 大资产分类与 8 大战果分类、FOFA / Shodan / ScopeSentry 同步、SARIF / HTML / Markdown 导出。
- **纵深安全与人工审批**：Linux `bwrap` + `cgroup v2` 沙箱、不可降级 Guard 规则、全局资产黑名单、高危动作人工审批门。
- **应用内热更新**：支持在控制台「系统设置 → 版本与热更新」或 CLI 检查 GitHub Releases、校验 `SHA256SUMS`、自检并原子热重启升级。

---

## 快速开始

### 方式一：Docker Compose（推荐）

```bash
docker compose up -d
```

服务启动后访问 `http://127.0.0.1:8787`（HTTP 控制台）与 `:8788`（MITM 代理）。  
数据与技能持久化在 `safeguard_data` (`/data`) 和 `safeguard_skills` (`/skills`) 卷中；镜像自动发布于 `ghcr.io/telagod/safeguard`（支持 `linux/amd64`、`linux/arm64`）。

```bash
# 容器升级
docker compose pull && docker compose up -d
```

### 方式二：下载预编译二进制

从 [GitHub Releases](https://github.com/telagod/safeguard/releases) 下载对应平台压缩包（`linux-amd64` / `linux-arm64` / `darwin-arm64` / `windows-amd64`）：

```bash
tar -xzf safeguard-linux-amd64.tar.gz
cd safeguard-linux-amd64
./safeguard serve
```

原生二进制部署后支持**应用内一键热更新**或 CLI 热更新：

```bash
./safeguard update check
./safeguard update apply
```

### 方式三：源码构建

需要 Rust (Edition 2024)、Bun 与 Node.js 22+：

```bash
# 1. 构建并内嵌 Web 控制台
cd web && bun install --frozen-lockfile && bun run typecheck && cd ..
node web/build.mjs

# 2. 编译并启动
cargo build --release --bin safeguard
./target/release/safeguard serve
```

---

## 常用配置与 CLI

常用环境变量（可覆盖 `safeguard.json`）：

| 变量 | 默认值 | 说明 |
| --- | --- | --- |
| `SAFEGUARD_ADDR` | `127.0.0.1:8787` | HTTP API 与 Web 控制台监听地址 |
| `SAFEGUARD_PROXY_ADDR` | `127.0.0.1:8788` | MITM 流量代理地址（留空关闭） |
| `SAFEGUARD_DATA_DIR` | `./data` | SQLite 数据库、Blob 与 CA 目录 |
| `SAFEGUARD_SKILL_DIR` | `./skills` | 可插拔安全技能手册目录 |
| `SAFEGUARD_INIT_TOKEN` | 自动生成 | 非回环首次初始化管理员密码引导令牌 |
| `SAFEGUARD_UPDATE_REPO` | `telagod/safeguard` | 热更新 GitHub Releases 仓库 |

```bash
# 导入资产并补全指纹
safeguard asset import --file targets.txt --kind service --collection scope-a
safeguard asset enrich --limit 200 --concurrency 64

# 查看漏斗统计 / 自动整理复测 / 领域验证器
safeguard funnel stats
safeguard funnel sweep
safeguard verifier list

# 离线重置管理员密码并吊销历史会话
SAFEGUARD_NEW_PASSWORD='StrongPassword123' safeguard auth reset-password
```

---

## CI/CD 与发布流程

- **CI（`.github/workflows/ci.yml`）**：`main` 分支与 PR 自动执行前端 Typecheck/构建、Rust `clippy -D warnings`、全量单测与 Docker 镜像构建验证。
- **Release（`.github/workflows/release.yml`）**：推送 `v*` 标签（如 `git tag v0.2.0 && git push origin v0.2.0`）自动构建四平台二进制 + `SHA256SUMS` 发布至 GitHub Releases，并推送多架构容器镜像至 GHCR。

## 许可证

基于 [AGPL-3.0-only](LICENSE) 开源，仅限个人学习、代码研究及授权隔离环境下的安全验证。
