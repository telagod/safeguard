---
name: sourcegraph-anon-key-search
description: sourcegraph-anon-key-search
---

# Sourcegraph 匿名通道检索 Gemini/AOAI key（复核方法论）

## 结论先行（2025 复核，fact #296）
- `GET https://sourcegraph.com/.api/search/stream?q=...`（Accept: text/event-stream）**匿名可达、无鉴权、无限流**，#263 的"载体封死"结论对可达性不成立。
- 但公开仓硬编码的 AIzaSy key 生态以 **google-services.json（Android/Firebase）、Maps、urlshortener、customsearch、Tenor** 类服务 key 为主；Generative Language API key 在公开仓泄露稀少。
- 验证响应指纹：
  - `403 PERMISSION_DENIED "Permission denied on the service"` = key 格式合法，但未启用 Generative Language API 或仅限其它 Google 服务（可另立意图在 Firebase/Maps 场景验证）。
  - `400 API_KEY_INVALID "API key not valid"` = key 已失效/撤销。

## 操作步骤
1. 搜索：`curl 'https://sourcegraph.com/.api/search/stream?q=content:AIzaSy count:30' -H 'Accept: text/event-stream'`
2. 解析：过滤 `data: [` 开头的 JSON 行，取 match 对象的 `repository`/`path`/`lineMatches[0].line`。
3. 排除占位符：YOUR_KEY、EXAMPLE、AIzaSyTestKey、`_abcdefghijklmnop` 后缀样本、test fixtures、README 截断值（"AIzaSyA..."）。
4. 每枚 key 仅 1 次最小验证：`GET https://generativelanguage.googleapis.com/v1beta/models?pageSize=2&key=…`
5. 熔断规则：3 连败即停，不强行绕限。

## AOAI 方向经验
`content:"openai.azure.com" content:"api-key"` 公开仓命中几乎全是文档/占位（example.openai.azure.com、your-resource.openai.azure.com），真实硬编码 AOAI key 极少，优先用正则搜 32 位十六进制 `content:[0-9a-f]{32}.*openai.azure.com` 类查询再验证。

## 红线
禁暴力猜测、每 key ≤1 次验证、禁 .cn/国内企业及其海外子域。