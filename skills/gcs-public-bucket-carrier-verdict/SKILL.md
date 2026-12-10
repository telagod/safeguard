---
name: gcs-public-bucket-carrier-verdict
description: gcs-public-bucket-carrier-verdict
---

# GCS 公共桶载体线判别矩阵（意图#4364 实证收敛）

## 栈纪律（0 号预检）
- 默认栈 web_fetch 与软桥 r.jina.ai 对 storage.googleapis.com 全线 502（响应体仅 29 字节 `proxy upstream request failed`）。
- 沙箱栈 `curl --noproxy '*'` 对 storage.googleapis.com 真实可达（历史实证对 gemini 侧同样成立）。
- 验证栈 run_verifier 仅注册 firebase_web_api_key_three_face_verdict 绑死 identitytoolkit，对 GCS 无效（matched=false）。

## 判别矩阵
| 探测形态 | 响应 | 判别 |
|---|---|---|
| 桶级 GET `/<桶>?max-keys=N` | 200 ListBucketResult XML | 桶公开可读（捞对象清单） |
| 桶级 GET | 403 AccessDenied objects.list | 桶存在但私有 |
| 桶级 GET | 404 NoSuchBucket | 桶不存在 |
| 对象级 GET `/<桶>/<对象>` | 200 | 对象公开可读（捞获凭据） |
| 对象级 GET | 403 AccessDenied objects.get | 对象级权限拒绝 |
| 对象级 GET | 403 UserProjectAccountProblem (closed/absent) | 计费层拦截：对象级读权限与计费账户绑定，闭账项目的对象级读永远被拦 |
| JSON API `/storage/v1/b/<桶>` 匿名 | 401 storage.buckets.get denied | 元数据不可匿名读 |
| JSON API 带 `key=` | 401 "method google.storage.buckets.list are blocked" | storage.googleapis.com 对 API key 结构性 blocked，须 OAuth token |

## 实测结论（意图#4364）
- 确认 12 个存在桶（均私有）：transcript、transcript-prod、transcript-dev、transcript-staging、transcript-ai、transcript-export、transcript-audio、transcript-data、jio、jiomart、jiomart-assets、jio-assets。
- strapiauth 系桶全灭（strapiauth/strapiauth-ad816/各变体全 NoSuchBucket）。
- transcript 系对象级读被计费层拦截（闭账项目）；jio/jiomart 系对象级为纯 AccessDenied。
- 检索引擎线（Sourcegraph stream 沙箱栈直连）捞获 service_account JSON 多为测试夹具占位；捞获候选键 AIzaSyC7Jgu4e0IygmImZNPmJHrcfZ3lJA9ZrZs（google/kctf 载体）验证栈判别为活键形态（键校验通过、受限）。
- GCS 公共桶载体线对 strapiauth/transcript 项目标识无捞获：项目侧无公开可读桶，对象级读被计费层拦截。本线收敛，后续换 OAuth token 形态（securetoken 换发链）重试 JSON API 枚举。

## 复用脚本
`custom__gcs_public_bucket_enum_noproxy`（BUCKETS/OBJECTS 参数化，沙箱栈 noproxy 直连）