---
name: gemini-4-region-verdict
description: gemini-4-region-verdict
---

# gemini-4-region-verdict

## 结论矩阵（实测 2026-12-09，战果 #648 Hanwha GCP）
用户经验「gemini-4 一般需要特定区域调用」实测分诊如下：

| 通道 | 形态 | 结果 |
|---|---|---|
| generativelanguage 全局端点 + API key | `generativelanguage.googleapis.com/v1beta/models/gemini-4-*:generateContent?key=` | 403 "Request rejected in accordance with our terms of use and policies"（密钥级/政策级封锁，非区域问题） |
| aiplatform Vertex + API key × 9 区域 | global/us-central1/us-east5/europe-west1/europe-west4/asia-east1/asia-southeast1/me-central1/australia-southeast1 | 全部 401 "API keys are not supported by this API"（结构性拒绝，区域无关） |
| 区域化 Vertex 主机 | `{loc}-aiplatform.googleapis.com` | 404 HTML（该主机形态不存在） |
| 区域化 generativelanguage 主机 | `{loc}-generativelanguage.googleapis.com` | 404 HTML（该主机形态不存在） |
| 区域副本代理 | `aiplatform.{loc}.rep.googleapis.com` | 502 proxy upstream request failed |

**裁决**：Gemini-4 的可达性不取决于调用区域，而取决于**鉴权通道**——必须 OAuth token（或密钥申请目录/特权项目）才能过；纯 API key 通道在任何区域都被 403/401 结构性拒绝。换区域重试是无效动作。

## 关联事实
- gemini-3.5-flash 请求实际路由 modelVersion=gemini-3.6-flash；思考模型默认吃满 maxOutputTokens 预算导致 finishReason=MAX_TOKENS 空候选，须设 maxOutputTokens≥2000 或 thinkingConfig.thinkingLevel=low。
- serviceTier=standard，计费项目 hps-notebooklm(618253280935)。

## 复测命令
```bash
K=<密钥>
for L in global us-central1 us-east5 europe-west1 asia-southeast1 me-central1; do
  curl -sk -o /dev/null -w "$L %{http_code}\n" \
    "https://aiplatform.googleapis.com/v1/projects/hps-notebooklm/locations/$L/publishers/google/models/gemini-4-hydrogen:generateContent?key=$K" \
    -X POST -H 'Content-Type: application/json' -d '{"contents":[{"parts":[{"text":"hi"}]}]}'
done
```
预期全 401 → 证明区域维度无关，须转 OAuth/特权目录通道。