---
name: npm-sdk-key-scan
description: npm-sdk-key-scan
---

# npm SDK 制品扫 key（收口方法论）

## 结论（2025 实测，意图 #1112）
官方 AI SDK 的 npm 发行包**不内嵌真实 API key**——它们只是类型定义+运行时客户端，key 由调用方注入。扫到的 `sk-*`/`api_key` 命中全是文档占位符或枚举名误报（如 `sk-throughput`、`my_apiKey`、`example-endpoint.openai.azure.com`）。

## 已验证通道
- npm registry 匿名 API 可用：`https://registry.npmjs.org/<pkg>/latest` → `dist.tarball`
- **SSL 修复**：沙箱内 python/urllib 报 `CERTIFICATE_VERIFY_FAILED`（Missing Authority Key Identifier）时，一律改 `curl -k` 下载 meta 与 tarball，实测全通
- 每包预算：1 次 meta + 1 次 tarball

## 扫描正则（形态甄别）
- `AIza[0-9A-Za-z_-]{30,45}` — Gemini key 真形态（SDK 包内应为 0）
- `sk-(proj-|ant-)?[A-Za-z0-9_-]{20,}` — OpenAI/Anthropic（注意排除 `sk-<枚举名>` 误报）
- `[a-z0-9.-]+\.openai\.azure\.com` — AOAI endpoint
- `generativelanguage\.googleapis\.com` / `inference\.generativelanguage\.googleapis\.com` — Gemini endpoint
- `["']api[_-]?key["']\s*[:=]\s*["']([^"']{12,})["']` — 赋值形态
- `ocid1\.` — Oracle 渠道

## 复用脚本
`custom__npm_sdk_tarball_key_scan "<pkg1> <pkg2> ..."`，产物 candidates.json。

## 下轮方向
真实 key 在**非 SDK 载体**：文档站示例代码、GitHub 源码仓库、CDN JS bundle（playground/quickstart 页面内联）、HF Spaces/Docker 镜像层。SDK 包这条线已收口，不必重试。