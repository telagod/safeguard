---
name: spa-roster-anon-enumeration
description: spa-roster-anon-enumeration
---

# SPA-only 名单数据匿名重建方法（VirusTotal partners 型目标）

## 适用场景
目标 Web 页面为纯 SPA（shell HTML 恒定字节数、无 JS chunk 引用、DOM 需登录态/JS 渲染），需重建页面承载的名单/数据集合，且预算受限、禁止渗透。

## 核心认知（已验证）
1. **SPA shell 不含数据线索**：VT /gui/partners shell 恒 7106 字节，grep src/href 只有 gtm.js/favicon/manifest.json/opensearch.xml——零数据端点、零 chunk 引用。不要浪费预算找数据 JSON。
2. **robots.txt / sitemap.xml 通常无线索**：VT robots 仅 Baiduspider 规则（256 字节），sitemap.xml 404（GCS）。但值得花 1 次请求确认（robots 有 `Disallow: /?*apikey*` 暗示 key 类参数存在）。
3. **manifest.json 只含 PWA 元数据**（图标+版本号，如 version 1.689.4），无数据。
4. **Wayback 对新 SPA 页面常零快照**：availability API 返回 archived_snapshots={}，CDX 可能整体 "Temporarily Offline"。
5. **CommonCrawl index 可能 504**：CC-MAIN-2025-32-index 不可用时需换索引或熔断。
6. **Bing/DDG 匿名搜索对 site: 查询常无结果**（DDG html 端点返回挑战页）。
7. **官方 GitHub org 公开 repo** 是替代通道，但 SDK 类 org（如 VirusTotal）只有客户端库，无名单数据。

## 推荐流程（预算 ≤10 请求）
1. robots.txt（1 次）→ 若有 Sitemap 行则拉 sitemap；无则继续。
2. 目标 shell 页 1 次，grep `<script src` / `href=` 找 chunk 或数据 JSON 引用。
3. manifest.json 或已知静态数据文件（1-2 次）。
4. Wayback availability API（1 次）→ 若空快照即放弃 Wayback 通道。
5. CommonCrawl index（1 次）→ 504 即熔断。
6. Bing site: 查询（1 次）→ 无结果即熔断。
7. 全部失败 → 熔断记 fact：名单属登录态 API 独占，后续圈定靶标改走官方文档/新闻稿或登录态通道。

## 关键结论模板
「名单为 VT 登录态 API 独占数据（与 SPA shell 零数据线索一致），公开被动面零暴露；后续意图圈定靶标只能依赖已有 fact/官方合作文档或登录态，不能再指望匿名通道。」