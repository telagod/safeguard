# safeguard-next 上线手册

`safeguard-next` 是与旧 `artex` 部署完全隔离的独立平台（自己的 PG、自己的 runner、自己的网络与数据目录）。
所有组件由根目录的 `docker-compose.next.yml` 编排。

## 1. 准备环境文件

```bash
cp next.env.example next.env
# 编辑 next.env：至少改 PG_PASSWORD、SAFEGUARD_NEXT_RUNNER_TOKEN
```

## 2. 准备宿主数据目录（runner 启动硬性要求）

runner 以 root 运行，会拒绝属主不可信或组/其他人可写的目录
（`runner root is linked, writable by others or has an untrusted owner`）。

```bash
sudo mkdir -p /opt/safeguard-next/data/{tasks,egress-audit,artifacts}
sudo chown -R root:root /opt/safeguard-next/data
sudo chmod 755 /opt/safeguard-next/data /opt/safeguard-next/data/{tasks,egress-audit,artifacts}
```

`next.env` 里的 `NEXT_HOST_DATA` 必须指向这个目录；compose 会把
`$NEXT_HOST_DATA/tasks` 与 `$NEXT_HOST_DATA/egress-audit` 以**同一绝对路径**同时挂进
runner 与 panel（严格隔离的 run 目录校验依赖这份一致性）。

## 2.5 日常生产更新（80 秒快速部署，推荐）

在 red142（7 核 / 8GB）上直接从零构建 `Dockerfile.next` 会在 BuildKit 内跑 Next.js 静态导出，高负载时需 4–6 分钟并与运行中的沙箱抢 CPU。
仓库提供了一键快速部署脚本 `scripts/deploy-red142.sh`（配合 `Dockerfile.next.prebuilt`）：

1. **本地工作站** 6 秒构建好前端 `next/web/dist`；
2. 通过 `git archive <ref>` 把**干净的已提交源码**（绝不包含本地未提交脏文件）+ 预构建 `dist` 流式同步到 red142 `/opt/safeguard-next/repo`；
3. 远端通过 BuildKit `/go/pkg/mod` 与 `go-build` 缓存挂载做 **Go 增量编译**，跳过前端阶段（实测全流程 **约 80 秒**，无 Go 改动时更快）。

```bash
# 本地仓库根目录执行（默认走跳板 root@100.82.172.12 连 red142）：
bash scripts/deploy-red142.sh                       # 当前 HEAD，更新 runner + 主服务
bash scripts/deploy-red142.sh HEAD safeguard-next   # 只更新主服务
bash scripts/deploy-red142.sh <commit> postgres-next platform-egress safeguard-next-runner safeguard-next
```

脚本内置：部署前核心单测（`SKIP_LOCAL_TESTS=1` 跳过）、`nohup` 脱离 SSH 会话防中断、完成后自动轮询 `/api/health`。
详细构建缓存与部署架构说明见 [`docs/performance-and-resource-hardening.md`](performance-and-resource-hardening.md)。

## 3. 首次构建并启动

worker 与 egress-proxy 镜像是 runner 运行每个任务时才实例化的（`build-only` profile），
必须在首次 `up` 前单独构建；跳过这步首个任务会因镜像缺失失败。
同时平台新增长期运行的 **`platform-egress` 外部出口代理沙箱服务**（所有凭据判活、模型渠道默认请求、
Bot 情报查询与平台 HTTP 桥接的外部访问都经它走代理池出去，不会暴露宿主机 IP），compose 会自动拉起。

```bash
docker compose --env-file next.env -f docker-compose.next.yml \
    --profile build-only build safeguard-worker safeguard-egress-proxy
docker compose --env-file next.env -f docker-compose.next.yml up -d --build
```

验证：

```bash
docker compose --env-file next.env -f docker-compose.next.yml ps   # 三者均 healthy/running
curl -s http://127.0.0.1:${SAFEGUARD_NEXT_PORT:-18787}/api/health
# 期望 "runner":{"ok":true,"docker":true,"run_isolation":"required",...}
```

## 4. 初始化管理员

首次启动日志会打印一次性 setup token：

```bash
docker compose --env-file next.env -f docker-compose.next.yml logs safeguard-next | grep "Setup token"
curl -s -X POST http://127.0.0.1:18787/api/auth/init \
  -H 'Content-Type: application/json' \
  -d '{"password":"<你的强密码>","setup_token":"<上面日志里的 token>"}'
```

之后打开 `http://127.0.0.1:18787/` 用 `admin` + 该密码登录。
默认只监听 `127.0.0.1`，公网访问请在前面加 TLS 反向代理（不要直接暴露 18787）。

## 5. 模型与自治模式

- 登录后在「模型渠道」配置至少一个模型 profile（或用 `next.env` 里的
  `OPENAI_BASE_URL/OPENAI_API_KEY/LLM_MODEL` 在空库时种子）。
- 「设置 → Bot 与调度」当前锁定为 **全自动**（`autonomy_mode=full_auto`：Bot 直接建 Bot / 派 run，不弹审批卡），
  每个动作实时写入首页「活动流」；前端不提供手动直接命令/终端入口。
- 新沙箱默认单容器 **1 vCPU / 1GB 内存**（可在 `next.env` 通过 `SAFEGUARD_WORKER_CPUS` / `SAFEGUARD_WORKER_MEMORY_MB` 调整），
  并发由 **AIMD 自适应稳态窗口**根据主机 CPU/内存压力自动扩缩（只节流新任务出队，不杀运行中的任务）。
- 模型 `max_tokens` 建议**留空（0）**：OpenAI 兼容渠道不会向 API 发送该字段，由模型使用原生输出上限（64k/128k 等），避免低值截断长脚本/PoC。
- 环境若在 fake-ip 透明代理后（域名解析到 `198.18.0.0/15`），给 `safeguard-next`
  容器加载 `SAFEGUARD_NEXT_PRIVATE_ENDPOINTS=<你的模型域名>:443` 精确放行该端点，
  不要放宽 `netguard` 的保留段规则。

## 6. 停止 / 清理

```bash
docker compose --env-file next.env -f docker-compose.next.yml down
# 连同数据卷一起清空（会删 PG 数据，谨慎）：加 -v
```
