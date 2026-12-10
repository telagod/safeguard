---
name: reddit-anon-access
description: reddit-anon-access
---

# Reddit 公开渠道匿名访问现状（实测 2025）

对无 cookie 的匿名 datacenter 出口 IP：
- `old.reddit.com/search.json` → 302 重定向到 "Welcome to Reddit" HTML（不返回 JSON）
- `www.reddit.com/search.json` → 403 block 页（约 190KB HTML）
- `api.reddit.com/search` → 同样 403 block

结论：Reddit search.json 渠道对匿名爬虫不可用，除非有会话 cookie 或 OAuth（client_id/secret + 应用 token）。做"论坛正文载体面 key 扫描"时，Reddit 不应计入预算主力；优先 Stack Exchange API（api.stackexchange.com/2.3/search/advanced，filter=!nNPvSNdWme 带正文，配额充足 ~300/天）。

替代 Reddit 路径：
1. OAuth 应用 token：先 POST https://www.reddit.com/api/v1/access_token（需注册应用），再带 Bearer 访问 old.reddit.com/search.json。
2. 第三方镜像/存档（如 pullpush.io API）查历史帖子正文。
3. Google/Bing site:reddit.com 检索后抓单帖页面（仍可能 403）。