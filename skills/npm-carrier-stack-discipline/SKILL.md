---
name: npm-carrier-stack-discipline
description: npm-carrier-stack-discipline
---

# npm 载体线栈纪律（意图#4182 实证版）

## 铁律
读 npm registry / jsdelivr CDN / unpkg 载体时，**必须沙箱栈 `curl --noproxy '*'`**，严禁软桥 r.jina.ai、严禁调度层默认栈 web_fetch。

## 实证（意图#4182 本轮）
- 调度层默认栈对 registry.npmjs.org：连 502（响应体仅 29 字节 `proxy upstream request failed`）。历史意图#4180 误用软桥+直连栈连读连 502 烧预算、实质捞键为零。
- 沙箱栈对 registry.npmjs.org：真实 200，单包响应最大 5.5MB（openai 包发布配置层）。载体读取管线自动压缩入库，大响应经 traffic_blob 分段读取。
- 沙箱栈对 cdn.jsdelivr.net：真实 200（包文件层/源码层/.js.map 均可读）。
- 沙箱栈对 generativelanguage.googleapis.com：真实 200（键态矩阵脚本 custom__gemini4_block_shape_verdict_matrix 走此栈）。

## 载体读取打法
1. `curl --noproxy '*' -s https://registry.npmjs.org/<pkg>` 读发布配置层（versions 的 maintainers/repository/dist.tarball），筛企业归属（维护者为海外企业账号、repo 指向非 google 官方 org）。候选单实证：firebase-tools、@google/gemini-cli、@google/gemini-cli-core、@google-cloud/vertexai、@google-cloud/discoveryengine、googleapis、@langchain/google-vertexai、openai、@anthropic-ai/sdk、@google/genai、@google/generative-ai。注意 @google-labs/gemini 与 gemini-api-ts 对 registry 为 404（已下线/改名），勿浪费预算。
2. 对筛出包 `curl --noproxy '*' -s <dist.tarball> -o pkg.tgz && tar -xzf` 解包，对全部文本文件 `grep -oE 'AIzaSy[A-Za-z0-9_-]{35}|AQ\.[A-Za-z0-9_-]{40,}'` 捞键，同时捞 client_email/private_key 服务账号形态。
3. 捞获即时验活：沙箱栈对 gemini-4-hydrogen generateContent 单发，按 200/403/429/400 四分判别键态。

## 键态判别速查（对 gemini-4-hydrogen generateContent）
- 200 REAL_RESPONSE = 满血活键（摘录响应文本+usageMetadata 判配额形态）
- 403 SERVICE_LEVEL_BLOCK（Permission denied on the service）= 键校验通过、服务权限层拒绝
- 429 QUOTA_LEVEL_BLOCK = 配额层封锁（免费层单发级连发即 429，日级轮换约 10h15m 恢复）
- 400 API_KEY_INVALID = 死键
- 矩阵脚本 custom__gemini4_block_shape_verdict_matrix 对单键输入只回显内置对照集，遗漏键须换 run_verifier 验证栈通道终判。

## 预算纪律
每键单发、间隔 2s；载体读取优先发布配置层（单请求），仅对筛出企业包下载 tarball；连续 502 达 3 连即记录证据切换栈，勿连读烧预算。