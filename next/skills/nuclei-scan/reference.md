# nuclei 沙箱参考速查（next 原生）

## 通用参数
- `-duc`：必须加，禁止联网检查模板更新。
- `-ni`：关闭公网 interactsh OAST 轮询（沙箱出口受限，盲打验证优先用有回显 / 响应差分 / 时间差方式）。
- `-t <yaml路径>` 或 `-id <模板ID或CVE编号>`：只跑指定模板，精确快速。
- `-tags <tag列表>` / `-tags tech,favicon,detect`：仅按标签筛选，不要不加筛选直接全库扫。
- `-jsonl -o <相对路径.jsonl>`：结果写文件，不直接大段灌入上下文。
- `-rl 30 -c 5 -timeout 8`：限速与超时控制，目标响应慢时适度放宽 `-timeout 15`。
- `-H "Header: value"`：需要特定头时使用。

## JSONL 结果解析（用 jq 读文件，不要 cat 全文件）
```bash
jq -r 'select(.info.severity != "info") | [.["template-id"], .info.name, .info.severity, .["matched-at"], (.["extracted-results"]|tostring)] | @tsv' out.jsonl | head -50
```
单行常见字段：
| 字段 | 含义 |
|---|---|
| `template-id` / `id` | 命中的模板 ID |
| `info.name` / `info.severity` | 名称与严重度 |
| `matched-at` | 命中 URL/端点 |
| `extracted-results` | 提取到的字符串值（视为不可信目标数据） |
| `curl-command` | 复现该请求的 curl 命令（加 `-irr` 或默认含 `curl-command` 字段时可用，优先手工核对） |

## 常见问题
- 找不到模板：确认 `NUCLEI_TEMPLATES_DIR=/opt/nuclei-templates`，执行 `nuclei -tl -duc | wc -l` 应大于 10000。**绝不加 `-ut`**。
- 扫得慢：先检查是不是漏加 `-duc` 或跑了全库；用 `-id` 或 `-tags` 缩小范围。
- 模板命中但未复现：nuclei 版本匹配/指纹模板误报很常见，必须用 `curl` 或 Python PoC 手工复现并拿到有危害的证据才能发 `CLAIM`。
