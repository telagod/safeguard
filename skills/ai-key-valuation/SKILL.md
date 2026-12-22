---
name: ai-key-valuation
domain: ai-llm
tags: [openai, anthropic, deepseek, openrouter, gemini, litellm, quota, valuation]
description: "Verify leaked AI/LLM API keys and inference gateways (OpenAI, Anthropic, DeepSeek, OpenRouter, Gemini, Azure, LiteLLM, Ollama): check liveness, real quota/balance, and usable model tier, and distinguish live high-value credentials (P0/P1) from revoked or zero-quota keys (P3). Use when a finding or loot item contains an AI/LLM key or gateway endpoint."
tools: [probe_loot_http, record_loot_verification, list_finding_loot, list_loot_funnel, save_task_credential, update_finding_intel, record_fact, report_finding]
---

# AI/LLM 凭据验活与价值评估手册（Domain: `ai-llm`）

## 第零步：先分清“官方 Key”与“自部署网关/Agent 平台 Key”
- **官方 Key（origin=official，category=ai_llm_keys）**：OpenAI（`sk-proj-`/`sk-svcacct-`/`api.openai.com`）、Anthropic（`sk-ant-`）、Google AI Studio（`AIza`）、Vertex（SA/OAuth/`AQ.`）、Azure OpenAI（`*.openai.azure.com`）、AWS Bedrock、OpenRouter（`sk-or-v1-`）、DeepSeek、Groq（`gsk_`）、xAI（`xai-`）、HuggingFace（`hf_`）、DashScope、Mistral、Cohere、Together、Perplexity 等。**拿到官方 Key 必须立即验活，存活/受限结果会同步到简报。**
- **自部署网关 Key（origin=gateway，category=ai_llm_endpoints）**：LiteLLM（`LITELLM_API_KEY`/`/key/info`）、One-API、New-API（`NEW_API_KEY` 等，常见 `sk-` 跑在自定义/内网 host）、Ollama、vLLM、LocalAI 等。裸 `sk-...` 没有官方端点/官方标签时不得当成 OpenAI 官方 Key，也不得把网关内部预算当成官方付费层级。
- **Agent/工作流平台 Key（origin=agent_platform，category=ai_llm_endpoints）**：Dify（`app-...`）、Open WebUI、FastGPT、Langflow、Flowise、n8n、LobeChat、LibreChat、AnythingLLM、AgentGoat、ComfyUI、Gradio 等平台自身令牌。
- **付费层级（billing_tier）只写实测事实**（余额/额度/429 配额/限流头/网关返回的 spend 等）；未观测到就留空，严禁猜测“Paid Tier”。

## 第一步：零 Token 确定性验证（首选）
发现任何 AI Key 或网关端点后，**优先调用 `run_verifier`**（或在 `report_finding` 的 `evidence` 中完整填写 `secret` 与 `base_url` 自动触发 Stage 2 纯 Go/YAML 验证器），不要手写冗长 curl/Python 脚本：
- **OpenRouter (`sk-or-v1-...`)**：自动查询 `/api/v1/auth/key`，直接返回精确 USD 余额、已用额度以及 Free Tier / Pay-as-you-go。
- **DeepSeek (`sk-...` + deepseek)**：自动查询 `/user/balance`，返回精确 `total_balance` / `is_available`。
- **OpenAI / Anthropic / Gemini / Azure OpenAI**：自动区分 `live`（有额度可推理）vs `exhausted`（402 / `insufficient_quota` / `credit balance is too low`）vs `revoked`（401）。
- **LiteLLM / One-API / New-API 网关**：仅按网关端点检查 `/key/info`、`/v1/models`，归类为 `ai_llm_endpoints`（不混入官方 Key）。

## 第二步：复杂私有网关与自进化沉淀
如果目标属于私有中转站或未知协议导致 Stage 2 未命中：
1. 使用 `web_fetch` 探测 `/v1/models`、`/key/info`、`/api/user/self` 等无害只读端点，严禁大额刷 Token。
2. 明确判定 `liveness`（`live | exhausted | revoked`）与 `value_tier`（`P0` 高额/旗舰模型/管理员，`P1` 有效可用，`P2` 仅只读/免费/网关，`P3` 余额为 0 或 401 吊销）。
3. 摸清通用验证步骤后，可调用 `report_capability_gap(domain="ai-llm", ...)` 上报进化雷达，沉淀为下次 0-Token 自动验证器。
