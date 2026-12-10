---
name: ai-key-valuation
domain: general
description: 并入 Gemini/AOAI 键态终判路由表，收编 13 个碎片验活脚本
---

# ai-key-valuation

## §0 强制全键捕获纪律
从载体字节层提取键时，必须捕获**完整连续串**（AIzaSy…39 字符、sk-proj-/sk-or-v1-/sk-ant- 全长、AccountKey= 全串、ocid1 全长）。禁止在换行、引号、字符串拼接处截断；命中后须回读原始字节确认尾字符。截断键验活必得 400 API_KEY_INVALID，是假死键的第一来源。

## §1 验活优先级（零 token 优先）
1. 已有声明式验证器 → `run_verifier`（gemini_key / openai_key / anthropic_key / azure_openai_key / openrouter_key / litellm_proxy_key / github_pat / gitlab_pat / slack_token_liveness / aws_sts_identity / docker_registry_unauth / huggingface_token_liveness / gemini_generate_content_verdict / firebase_*_face_verdict）。
2. 验证器不覆盖的形态 → 下表脚本，**每键单发**。
3. 全池收口才用批量脚本，池内每键仍 1 请求。

## §2 Gemini / AIzaSy 键态终判路由表（唯一选型，禁止并行试多脚本）
| 键形态 / 场景 | 唯一通道 | 判别口径 |
|---|---|---|
| 单枚 AIzaSy 快速验活 | `gemini_key_single_probe` | 200=活键；400 API_KEY_INVALID=死键；403=受限活键 |
| 单枚终判活键 vs 死键（含对照键） | `gemini_key_alive_but_restricted_verdict` | 400=校验层拒绝死键；403 ACCESS_DENIED=键通过校验的活键；404 HTML=路由层拒绝，不可判别 |
| 整池收口 | `gemini_key_pool_batch_verdict` | 输出 key|HTTP码|reason 矩阵 |
| generateContent 终判 | 验证器 `gemini_generate_content_verdict` | 200=满血；403=服务级封锁；429=配额封锁；400=死键 |
| gemini-4 封锁形态终判（须对照键） | `gemini4_block_shape_verdict_matrix` | 模型名仅 hydrogen/argon/carbon/neon |
| 多键×多模型矩阵 | `gemini_noproxy_matrix` | 沙箱 `--noproxy '*'` |
| 键归属/工作流所有权 | `gemini_workflow_key_ownership_verdict` | 仅在需归属结论时调用 |

**判别铁律**：403 ACCESS_DENIED 不是死键，是「键校验通过 + 服务权限拒绝」；404 HTML 是路由层拒绝，禁止计入死键统计。默认栈对 googleapis 全线 502 时，一切结论必须走验证栈或沙箱直连栈，否则视为未判别。

## §3 Azure OpenAI / AOAI
单枚走 `azure_openai_key_single_probe`；配对矩阵结果离线判读走 `az_matrix_offline_verdict`（403 按响应体变体分诊网络层拒绝 vs 键失效；401 为确定性拒绝）。部署级配额探测走 `aoai_deploy_ratelimit_head_probe`。

## §4 其他 Provider
OpenAI/Anthropic/OpenRouter/HF/GitHub/GitLab/Slack/AWS/Docker 一律优先 §1 验证器；验证器未覆盖时新建脚本前必须先查本表，避免再造同类碎片。

## §5 输出纪律
每次验活产出矩阵列固定为：`key_prefix|http_status|reason|tier|verdict`。键前缀 8 字符 + 后 4 字符，禁止全键回显。死键与「结构性拒绝不可判别」必须分行记录，不得合并。