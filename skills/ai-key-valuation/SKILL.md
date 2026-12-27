---
name: ai-key-valuation
domain: ai-llm
tags: [openai, anthropic, deepseek, openrouter, gemini, litellm, quota, valuation]
description: "Verify leaked AI/LLM API keys and inference gateways (OpenAI, Anthropic, DeepSeek, OpenRouter, Gemini, Azure, LiteLLM, Ollama): check liveness, real quota/balance, and usable model tier, and distinguish live high-value credentials (P0/P1) from revoked or zero-quota keys (P3). Use when a finding or loot item contains an AI/LLM key or gateway endpoint."
tools: [probe_loot_http, record_loot_verification, list_loot, save_task_credential, update_finding_intel, record_fact, report_finding]
---

# AI/LLM 凭据验活与价值评估手册（Domain: `ai-llm`）

## 第零步：先分清“官方 Key”与“自部署网关/Agent 平台 Key”
> **资格门槛（严格）**：只有同时满足 ① 存活、② 实测可调用模型（1-token chat/generateContent/converse/messages 200，不是仅 `/models`）、③ 可观测到剩余额度/余额明确超过 5 美元 的密钥才“算数”；否则一律封存（sealed），不计入可用战利品与简报。未观测到余额字段时不得猜测，按封存处理（`spend_capacity_unknown`）。
- **官方 Key（origin=official，category=ai_llm_keys）**：OpenAI（`sk-proj-`/`sk-svcacct-`/`api.openai.com`）、Anthropic（`sk-ant-`）、Google AI Studio（`AIza`）、Vertex（SA / OAuth / `AQ.` Express）、Azure OpenAI（`*.openai.azure.com`）、AWS Bedrock（STS 或 `ABSK`/`bedrock-api-key-` Bearer Key）、OpenRouter（`sk-or-v1-`）、DeepSeek、Groq（`gsk_`）、xAI（`xai-`）、HuggingFace（`hf_`）、DashScope、Mistral、Cohere、Together、Perplexity（`pplx-`）、Fireworks、DeepInfra、Cerebras（`csk-`）、SambaNova、NVIDIA NIM（`nvapi-`）、Replicate（`r8_`）、Tavily（`tvly-`）、Pinecone（`pcsk_`）、Moonshot、Zhipu、SiliconFlow、Volcengine、Qianfan（`bce-v3/ALTAK-`）、MiniMax 等。**拿到官方 Key 必须立即验活，存活/受限结果会同步到简报。**
- **自部署网关 Key（origin=gateway，category=ai_llm_endpoints）**：LiteLLM（`LITELLM_API_KEY`/`/key/info`）、One-API、New-API（`NEW_API_KEY` 等，常见 `sk-` 跑在自定义/内网 host）、Ollama、vLLM、LocalAI 等。裸 `sk-...` 没有官方端点/官方标签时不得当成 OpenAI 官方 Key，也不得把网关内部预算当成官方付费层级。
- **Agent/工作流平台 Key（origin=agent_platform，category=ai_llm_endpoints）**：Dify（`app-...`）、Open WebUI、FastGPT、Langflow、Flowise、n8n、LobeChat、LibreChat、AnythingLLM、AgentGoat、ComfyUI、Gradio 等平台自身令牌。
- **付费层级（billing_tier）只写实测事实**（余额/额度/429 配额/限流头/网关返回的 spend 等）；未观测到就留空，严禁猜测“Paid Tier”。

## 第一步：零 Token 确定性验证（首选）
发现任何 AI Key 或网关端点后，**优先调用 `run_verifier`**（或在 `report_finding` 的 `evidence` 中完整填写 `secret` 与 `base_url` 自动触发 Stage 2 纯 Go/YAML 验证器），不要手写冗长 curl/Python 脚本：
- **OpenRouter (`sk-or-v1-...`)**：自动查询 `/api/v1/auth/key`，直接返回精确 USD 余额、已用额度以及 Free Tier / Pay-as-you-go。
- **DeepSeek (`sk-...` + deepseek)**：自动查询 `/user/balance`，返回精确 `total_balance` / `is_available`。
- **OpenAI / Anthropic / Gemini / Vertex / AWS Bedrock / Azure OpenAI**：自动区分 `live`（有额度可推理）vs `exhausted`（402 / `insufficient_quota` / `credit balance is too low`）vs `revoked`（401）；`AQ.` Vertex 与 `ABSK`/`bedrock-api-key-` Bedrock Bearer Key 走各自官方推理端点。
- **Perplexity / Fireworks / DeepInfra / Cerebras / SambaNova / NVIDIA NIM / Replicate / Tavily / Pinecone 等**：走 `/v1/models` / 官方只读端点加 1-token 推理探针。
- **Cloudflare / DigitalOcean / Alibaba Cloud / SendGrid / Sentry / npm / Google OAuth (`ya29.`/`1//`)**：走各自身份验证端点，阿里云 AccessKey 会配对 Secret 用 STS 签名验证。
- **LiteLLM / One-API / New-API 网关**：仅按网关端点检查 `/key/info`、`/v1/models`，归类为 `ai_llm_endpoints`（不混入官方 Key）。

## 第二步：复杂私有网关与自进化沉淀
如果目标属于私有中转站或未知协议导致 Stage 2 未命中：
1. 使用 `web_fetch` 探测 `/v1/models`、`/key/info`、`/api/user/self` 等无害只读端点，严禁大额刷 Token。
2. 明确判定 `liveness`（`live | exhausted | revoked`）与 `value_tier`（`P0` 高额/旗舰模型/管理员，`P1` 有效可用，`P2` 仅只读/免费/网关，`P3` 余额为 0 或 401 吊销）。
3. 记录时务必填写 `spend_capacity_usd`、`spend_evidence`、`model_callable=true`、`model_evidence`；数值只能来自实际响应字段。
4. 摸清通用验证步骤后，可调用 `report_capability_gap(domain="ai-llm", ...)` 上报进化雷达，沉淀为下次 0-Token 自动验证器。
