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

## 3. 构建并启动

worker 与 egress-proxy 镜像是 runner 运行每个任务时才实例化的（`build-only` profile），
必须在 `up` 前单独构建；跳过这步首个任务会因镜像缺失失败。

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
- 「设置 → Bot 与调度 → 自主模式」默认是 **全自动**（Bot 直接建 Bot / 派 run，不弹审批卡），
  每个动作实时写入首页「活动流」；需要人工审批时切到「监督模式」。
- 环境若在 fake-ip 透明代理后（域名解析到 `198.18.0.0/15`），给 `safeguard-next`
  容器加载 `SAFEGUARD_NEXT_PRIVATE_ENDPOINTS=<你的模型域名>:443` 精确放行该端点，
  不要放宽 `netguard` 的保留段规则。

## 6. 停止 / 清理

```bash
docker compose --env-file next.env -f docker-compose.next.yml down
# 连同数据卷一起清空（会删 PG 数据，谨慎）：加 -v
```
