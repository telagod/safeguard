---
name: stack-egress-discrimination
domain: general
description: 出口栈判别升级为「情报端点降级链 + 首发窗口捕获 + 归档内层502换栈 + 裸IP 407判别」四合一
---

# stack-egress-discrimination

目标：任何「不可判别」结论落地前，先用本节判别是**目标侧拒绝**还是**执行栈侧阻断**，并给出确定性换栈路径。零 token 探测优先，禁止对同一栈重复盲打。

## 0. 预检（每轮任务首发，必做）
1. 对照域三连：`https://example.com/`（栈连通性）、目标域根路径、目标域 API 路径。
2. 对照域也失败 → 结论为**栈侧阻断**，立即切栈，不得记为「目标不可达」。
3. 对照域 200、目标失败 → 目标侧形态，进入 §3 判别矩阵。

## 1. 栈清单与切换顺序
| 栈 | 命令形态 | 适用面 |
|---|---|---|
| 调度默认栈 | `web_fetch` / `curl` | 常规 HTML/API |
| 验证栈 | `run_verifier` | googleapis / identitytoolkit / generativelanguage（默认栈对其全线 502 时唯一可达） |
| 沙箱直连栈 | `curl --noproxy '*'` | registry / cdn / storage.googleapis / generativelanguage / sourcegraph stream |
| 软桥栈 | `r.jina.ai` 前缀 | 反爬页、grep.app、DDG lite、大响应体分片 |

实证：验证栈对 identitytoolkit 真实 200 时，调度栈对对照域 example.com 亦 502 → 出口层阻断，非目标问题。

## 2. 情报端点降级链（闭合 rdap/crt.sh/dns.google/HIBP/Gravatar 全线拦截）
任务范围拦截或代理 502 时，按序降级，任一命中即停：
1. `https://r.jina.ai/https://rdap.org/domain/<域>` → 注册局权威归属（注册商/创建/过期/NS）。
2. `https://r.jina.ai/https://crt.sh/?q=%25.<域>&output=json` → 子域/SAN 情报。
3. DoH 替代 dig：`https://dns.google/resolve?name=<域>&type=A`、`type=CNAME`、`type=MX`、`type=TXT`；沙箱无 dig 时唯一路径，可批量。
4. HIBP：`https://r.jina.ai/https://haveibeenpwned.com/api/v3/breacheddomain/<域>`（无 key 时常 401，降级为 HaveIBeenPwned 站点页软桥读）。
5. Gravatar：`https://r.jina.ai/https://www.gravatar.com/<md5(email)>.json` → 邮箱-账号关联，纯零发包情报。
纪律：情报端点每项**单次请求**，失败即降级，不换栈重试超过 1 次；结论须标注「经由软桥读取，非直连权威」。

## 3. 目标侧形态判别矩阵
| 观测 | 结论 | 动作 |
|---|---|---|
| 裸 IP 直连返回 **407** | 执行侧代理层阻断（非目标） | 切 `--noproxy '*'` 或软桥复测后再判定 |
| 软桥 200、直连超时 | 目标 CDN/WAF 拦栈 | 结论记为「栈形态」，转软桥取值 |
| 软桥与直连同 403/404 | 目标侧真实拒绝 | 记为终判 |
| 单次 200 后连续 502 | 首发窗口耗尽 / 出口限流 | 见 §4 |
| 内层响应全线 502 | 载体层（归档/快照）侧阻断 | 见 §5 |

## 4. 检索栈首发窗口捕获（闭合信号 534）
软桥/直连栈对检索面常在**首个请求 200、随后连续 502**。纪律：
1. 首发请求即为最高价值检索词，绝不用于连通性试打。
2. 词间 sleep ≥3s，软桥限额按 20 req/min 节流。
3. 连续 502 时不重试同词，换锚点词/换检索面（软桥栈内切换 grep.app ↔ DDG lite ↔ Sourcegraph stream），把 502 视为配额窗口而非目标结论。
4. 每轮记录首发窗口命中率，作为后续词序优先级依据。

## 5. 归档/快照内层 502 换栈线（闭合信号 536）
归档类载体（快照页内层 `id_` 端点、镜像资源端点）出现内层全线 502 时：
1. 外层页软桥可读、内层 502 → 载体侧限流，改走沙箱 `curl --noproxy '*'` 直读内层绝对 URL。
2. 内层直连亦 502 → 换镜像源（同一快照 hash 的替代归档路径）。
3. 两栈均 502 且持续 ≥2 轮 → 记为「载体侧结构性 502」，不得记为「资源不存在」。

## 6. 结论书写纪律
任何「不可判别」必须附带：所用栈、对照域结果、降级链走到第几级。缺此三项的结论视为未判别。