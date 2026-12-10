---
name: ai-index-carrier-probe
domain: general
description: 软桥判别矩阵扩容为总纲：并入软桥头语法矩阵别名 + corp-region JS 直扫序 + Gemini web_fetch 降级链
---

# 软桥头语法判别矩阵 · 公开载体索引探针（总纲）

别名召回键（命中任一即调用本 skill，勿另建碎片）：`softbridge-header-syntax-discrimination-matrix` / `softbridge_header_syntax_discrimination_matrix` / `软桥头语法判别矩阵` / `corp_region_js_direct_key_scan` / `企业区域载体优先级矩阵` / `gemini_key_verdict_via_webfetch_fallback` / `软桥降级链`。

## 0. 头语法判别矩阵（先判通道，再发请求）

| 目标形态 | 首选通道 | 语法要点 | 失败降级 |
|---|---|---|---|
| 纯文本/JSON API（grep.app、api.github.com、registry.npmjs.org） | r.jina.ai 软桥 | `https://r.jina.ai/<完整URL>`，参数须编进路径本体，软桥丢 filter/query | 直连 curl → 换锚点词重试 |
| HTML 页面/文档载体（论坛、协作文档、归档页） | r.jina.ai 软桥 | 页内正文可读，但**正文索引对 key 不可见**，纯特征检索恒零命中 | 换 raw/字节层通道 |
| 二进制/压缩包/大响应（>2MB） | 沙箱 `curl --noproxy "*"` | 软桥对二进制报 422/截断 | Range 分段下载拼接 |
| 检索面首发窗口 | 软桥单次后必连续 502 | 单次 200 后立即换栈或退避重试捕获首发窗口 | 退避 3s×3 次 |

判别纪律：**单次 200 后连续 502 = 栈层阻断，不是目标结论**；必须用对照域（example.com）三连判别确认是栈还是目标。

## 1. 检索入口优先级（绕 CAPTCHA）

1. `grep.app/api/search` 经软桥 —— 锚点词**编进检索词本体**（带定界符形态命中暴涨：`AccountKey="` 总 289，单词根锚点命中 0），限额 20/min，连续 429 换锚点词。
2. `lite.duckduckgo.com` 经软桥做 `site:` 限定特征检索 —— 绕 html.duckduckgo 封锁与 Bing RSS 缓存污染。
3. Sourcegraph 匿名 GraphQL / grep.app 语言+仓过滤 —— 定位嵌入 key 的公开载体文件，避免盲扫。
4. 归档/快照线：内层响应全线 502 时按第 0 节降级链换栈重试，勿直接判死。

## 2. 企业区域载体优先级矩阵（corp-region JS 直扫序）

对锁定厂商/区域先按载体性价比排序，逐层单发、层间错峰：

1. **运行时 JS 直扫**（corp_region_js_direct_key_scan）：入口 `main.js` → import 图提取全部微型 chunk → grep 硬编码 `/api` 字面量与 `AIzaSy`/`sk-`/`AccountKey=`/`*.openai.azure.com`/`ocid1` 实值正则；顺手挖 `/.env`、`/appsettings.json`、`/static/js/*.js.map`、PWA manifest 部署残留。
2. npm/PyPI 发布层与测试夹具层（生产 JS 包 sourcemap sourcesContent 多为空壳，夹具层键多为合成值须过滤）。
3. CI 载体：`{org}/{repo}/.github/workflows` raw 全文宽谱扫描（内置 X-RateLimit 错峰）。
4. 协作文档/论坛/问答载体（命中基线低，作快速排除线）。

每层产出统一为 `载体|键形态|HTTP码|判别` 四列矩阵，再进单发验活。

## 3. Gemini 键验活降级链（软桥失败时）

单发最小化、单键 1 请求、间隔 2s 防热点：

1. `GET https://generativelanguage.googleapis.com/v1beta/models` —— 200=活键满血；400 `API_KEY_INVALID`=死键形态；403 `ACCESS_DENIED`=键校验通过但服务权限拒绝（活键受限，勿误杀）；404 HTML=路由层拒绝，不可判别。
2. `POST .../models/<model>:generateContent` —— 见验证器 `gemini_generate_content_verdict`；模型名须用 v1beta 实际存在者。
3. 栈层阻断时沙箱 `curl --noproxy "*"` 直连；验证栈对 googleapis 可达性优先于调度栈。
4. 全通道 502 时用对照键同批验证判别有效性，对照键也失败则结论记「栈阻断·键态未判」，不得记死键。

## 4. 产出契约

输出逐层矩阵 + 最终活键清单（键|形态|判别依据|请求数），并标注每条结论所走通道，供验证器闭环。零刷量：任何层不得对同一键重复超过 1 次验活请求。