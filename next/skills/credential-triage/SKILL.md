---
name: credential-triage
x-native-next: true
description: "当在源码、.env、JS、配置文件、接口响应或报错栈中发现 API Key、Token、密码、私钥或数据库连接串时使用：完整明文保留与提交 CLAIM，由宿主凭据库自动收录明文并判活，绝不掩码。"
---

# 凭据提取与验证（明文保留原则）

当你在目标源码、`.env`、JS bundle、接口响应、`actuator/env`、配置文件、报错栈里看到 Key / Token / 密码 / 私钥 / 数据库连接串：

1. **完整明文保留**：把 Key 原文记录到当前工作目录 `NOTES.md` 或 `found_creds.txt`（防止上下文丢失）。**不要打码、不要只写哈希、不要只存 `.secrets` 文件而不上报**。
   - 主人明确要求看到完整明文凭据，宿主凭据库已升级为加密存储 + 明文展示，任何上报的 Key 都会自动进入「凭据库」并明文显示给主人。
   - 先排除明显的占位符（如 `your-api-key`、`xxxx`、`<填入>`、`sk_test_123` 文档示例）。注意不要仅凭字符串长度猜真假，以实际接口响应判活为准。
2. **提交凭据 CLAIM 交给宿主**：
   - 格式（一行 JSON）：
     - 官方厂商 Key：`CLAIM: {"kind":"credential","target":"openai","provider":"openai","secret":"完整明文Key原文","base_url":"","plain":"目标 .env.production 泄露的 OpenAI API Key","fix":"立即吊销该 Key 并改用环境变量注入"}`
     - 自建网关 Key（LiteLLM 等）或云服务私钥：`CLAIM: {"kind":"credential","target":"litellm","provider":"litellm","base_url":"https://网关地址","secret":"完整Key或完整SA JSON原文","plain":"泄露的大模型网关密钥/服务账号私钥","fix":"吊销凭据并收紧网关与仓库权限"}`
   - 宿主会自动把明文 Key 收进凭据库、并在后台做存活判活（官方原生探针 + 网关只读接口）。只要判活结果证明 Key 存活可用，就算拿不到美元余额（如 GCP SA、数据库密码、免费额度 Key）也会标记为 `verified`，不会被「封存」。
3. **对凭据做权限与纵深验证（鼓励，但交给沙箱任务执行）**：
   - 目标是公网 SaaS/云 API（Gemini、Vertex、OpenAI、AWS 等）时：宿主凭据验证器会自动做安全只读判活。Worker 也可在沙箱任务授权范围内通过 `verify_in_sandbox` 或主任务 `curl`/python 对该凭据对应的云接口做只读权限探测（例如列出模型列表、查询项目元数据、读取公开/授权可读配置），以证明实际影响。
   - 目标在 scope 内的服务（如目标的 MySQL/Postgres/Redis/MongoDB 端口或目标自身的管理后台）：直接在沙箱里用客户端或 python 连接验证连通性和权限（如 `SELECT current_database(), current_user`、`INFO`、只读查看表名），把真实返回的证据放进漏洞 `CLAIM`（`vuln_class` 用 `unauth`/`credential`）。
4. **向 Bot 汇报（REPLY_TO_BOT）**：引用凭据时同样给完整明文原文（不要省略号截断），并附上判活 HTTP 状态码与可用权限结论，让负责 Bot 能立刻判断价值并继续派单深入。
