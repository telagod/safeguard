---
name: ai-key-valuation
domain: ai-llm
tags: [openai, anthropic, deepseek, openrouter, gemini, litellm, quota, valuation]
description: 验证泄漏的 AI/LLM API Key 或推理网关（OpenAI/Anthropic/DeepSeek/OpenRouter/Gemini/Azure/LiteLLM/Ollama）的活体状态、真实额度/余额与可用模型等级，区分高价值活体（P0/P1）与无额/已吊销废弃凭据（P3）。
---

# AI/LLM 凭据验活与价值评估手册（Domain: `ai-llm`）

## 第一步：零 Token 确定性验证（首选）
发现任何 AI Key 或网关端点后，**优先调用 `run_verifier`**（或在 `report_finding` 的 `evidence` 中完整填写 `secret` 与 `base_url` 自动触发 Stage 2 纯 Rust/YAML 验证器），不要手写冗长 curl/Python 脚本：
- **OpenRouter (`sk-or-v1-...`)**：自动查询 `/api/v1/auth/key`，直接返回精确 USD 余额、已用额度与免费/付费档位。
- **DeepSeek (`sk-...` + deepseek)**：自动查询 `/user/balance`，返回精确 `total_balance` / `is_available`。
- **OpenAI / Anthropic / Gemini / Azure OpenAI**：自动区分 `live`（有额度可推理）vs `exhausted`（402 / `insufficient_quota` / `credit balance is too low`）vs `revoked`（401）。
- **LiteLLM / One-API / New-API 网关**：自动检查 `/key/info` 的 `max_budget`、`spend` 与 `/v1/models`。

## 第二步：复杂私有网关与自进化沉淀
如果目标属于私有中转站或未知协议导致 Stage 2 未命中：
1. 使用 `web_fetch` 探测 `/v1/models`、`/key/info`、`/api/user/self` 等无害只读端点，严禁大额刷 Token。
2. 明确判定 `liveness`（`live | exhausted | revoked`）与 `value_tier`（`P0` 高额/旗舰模型/管理员，`P1` 有效可用，`P2` 仅只读/免费，`P3` 余额为 0 或 401 吊销）。
3. 摸清通用验证步骤后，在 `submit_retest_verdict` 中附带 `verifier_yaml_draft`，或调用 `report_capability_gap(domain="ai-llm", ...)` 上报进化雷达，沉淀为下次 0-Token 自动验证器。
