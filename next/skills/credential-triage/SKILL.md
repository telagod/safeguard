# 凭据与 Key 分级处理（不要浪费时间在沙箱里调官方 API）

当你在源码、`.env`、JS、`actuator/env`、配置文件、报错栈里看到 Key/Token/密码：

1. **立刻保存到当前工作目录的 `found_creds.txt`**（防止上下文丢失），并核实它是不是占位符（如 `your-api-key`、`xxxx`、`${ENV_VAR}`、全 0、文档示例 `sk_test_123`）。`verifier` 自带占位符过滤，假 Key 报了也会被封存，别浪费时间反复测同一把。
2. **不要从沙箱里 curl api.openai.com / generativelanguage.googleapis.com**：
   - 沙箱网络默认只放行目标 scope（严格白名单），连公网官方 API 大概率会被 403 policy_denied 拦截。
   - 正确做法：**直接发 `CLAIM` 给宿主验证器**，宿主不在沙箱里，它有自己的网络与生产级厂商探针库，会自动测：
     - 官方厂商 Key（OpenAI / Anthropic / Gemini / DeepSeek / Groq / Bedrock / Vertex `AQ.` / 阿里云 DashScope / 火山 / Moonshot 等 40+ 种）：走原生探针，测存活、真实模型调用、可用额度 > $5。
     - OpenAI 兼容网关 Key（LiteLLM / OneAPI / NewAPI）：把网关地址 `base_url` 填上，宿主会查 `/key/info` 和 `/v1/models` 并实测 1-token 对话。
3. **凭据 CLAIM 格式**（一行一条）：
   - 官方 Key：
     `CLAIM: {"kind":"credential","target":"openai","provider":"openai","secret":"sk-完整原文","plain":"泄露了一把 OpenAI 官方 Key，账户有可用额度能白嫖模型","fix":"立刻吊销该 Key 并从代码中移除，改用环境变量注入"}`
   - 自建网关 Key（带 base_url）：
     `CLAIM: {"kind":"credential","target":"litellm","provider":"litellm","base_url":"https://llm-gateway.example.com","secret":"sk-完整原文","plain":"拿到内网大模型网关的密钥，能免费调用模型","fix":"吊销泄露密钥并收紧网关认证"}`
4. **数据库/内网中间件口令**：如果目标本身在 scope 内（如目标的 Redis 6379、Postgres 5432、Nacos），可以用 bash 在沙箱内用客户端或 python socket 连目标实测（这是验证目标自身弱点，不是测外网 Key）。连得上后只读验证（如 `INFO`、`SELECT current_database(), current_user`），把证据贴进 vuln CLAIM。
