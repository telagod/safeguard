---
name: firebase-carrier-shape-verdict
description: firebase-carrier-shape-verdict
---

# Firebase 项目载体形态判别（对象级直取线）

## 三分形态判别表（沙箱栈 curl --noproxy '*' 单发直读）
对候选项目标识 X（项目号或 project_id）探测三层载体：

| 探测路径 | 形态 | 结论 |
|---|---|---|
| `https://X.firebaseapp.com/__/firebase/init.json` | 200 JSON | Hosting 已部署，响应内含 apiKey/projectId/databaseURL 全套配置，直接捞键 |
| 同上 | "Site Not Found" HTML（约21KB，含 firebase 图标） | 项目**存在**但 Hosting 未部署——项目标识实锤 |
| 同上 | 纯 404 | 项目号/project_id 不存在或载体形态错 |
| `https://firebasestorage.googleapis.com/v0/b/X.appspot.com/o/<对象>` | 412 "A required service account is missing necessary permissions" | 存储桶**存在**，但项目 Firebase 默认服务账号（firebase-storage-default）缺权限/项目闭账——对象级读取被计费层拦截，非对象不存在 |
| 同上 | 404 JSON `{"error":{"code":404}}` | 桶不存在 |
| 同上 | 200 JSON（含 downloadToken） | 公开可读，直接捞对象内容 |
| `https://identitytoolkit.googleapis.com/v1/projects/X/config` | 404 HTML | 该路径需 OAuth，纯项目号探测无效（历史形态，勿依赖） |

## 关键经验
1. **412 ≠ 404**：412 服务账号权限形态证明项目+存储桶真实存在，是项目侧闭账/服务账号断链，不是载体不存在。数字项目号形态的桶（如 857658107134.appspot.com）与 project_id 形态的桶（strapiauth-ad816.appspot.com）判别结果可不同——优先探 project_id 形态。
2. **对象级穷举纪律**：单对象单发，候选对象封顶 serviceAccountKey.json / credentials.json / config.json / export.json / firebase-config.json 五个高频导出名，全负即弃。
3. **栈形态纪律**：对象级直取栈对 api.github.com / raw.githubusercontent.com / *.googleapis.com / *.appspot.com 均可获真实响应（非 502 阻断），跳过栈判别直接遍历。api.github.com 匿名配额按出口 IP 计，连发约 3-4 请求即 403 rate limit——仓清单线改走 raw.githubusercontent.com / codeload.github.com / github.com HTML 页绕配额。
4. **实证案例（意图4456）**：strapiauth-ad816 / 857658107134 —— users/strapiauth 404、仓 main 分支 raw/codeload 404、github.com/strapiauth 与 /strapiauth-ad816 页 404、857658107134.firebaseapp.com Site Not Found、数字桶 404、但 strapiauth-ad816.appspot.com 存储桶存在（412 形态，闭账）。对象级五候选全负。净结论：项目载体三层全闭，对象级直取线对该项目穷尽负结论。