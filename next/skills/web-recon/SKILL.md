# 测绘与工具链速查（纯命令行，无需其他工具）

沙箱内预装工具（直接用 bash 调用）：
- `httpx`：批量探活与指纹。`httpx -u https://target -tech-detect -title -status-code -json -o httpx.json`
- `ffuf`：目录/参数爆破（词表在 `/opt/wordlists/`）。`ffuf -u https://target/FUZZ -w /opt/wordlists/common.txt -mc 200,301,302,403 -t 40 -o ffuf.json -of json`（先用 `-fs <默认长度>` 或 `-fc 403` 过滤泛解析/全 403 噪音，注意控制速率）。
- `katana`：爬取 JS 和链接。`katana -u https://target -d 2 -jc -o links.txt`
- `nuclei`：已知漏洞与暴露模板。`nuclei -u https://target -t /opt/nuclei-templates/http/exposures -s medium,high,critical -duc`（只做线索提示，命中后必须手动 curl 复现才算战果）。
- `nmap`：受限端口探测（走沙箱代理 TCP connect）。
- `python3`（带 requests）：写脚本批量处理 `ffuf`/`httpx`/`katana` 输出最顺手，把大输出写进文件，只打印摘要。

## 快速抓攻击面
1. 响应头与指纹：`curl -s -i https://target/ | head -n 30`
2. JS 里的隐藏 API 与硬编码密钥：
   `curl -s https://target/static/app.js | grep -oE '["'\''](/api|/v[0-9]|https?://)[^"'\'' ]{3,120}' | sort -u | head -n 60`
   密钥模式：`AKIA[0-9A-Z]{16}`、`sk-[A-Za-z0-9_-]{20,}`、`AIza[0-9A-Za-z_-]{35}`、`ghp_[A-Za-z0-9]{36}`、`glpat-`。
3. 高价值敏感路径（逐个 curl -s -i 实测，不要只看状态码，要看响应体）：
   - `/.git/HEAD`、`/.git/config`（若 200 且含 `ref:`，用 git-dumper 思路或下载 objects 恢复源码，用 python 写脚本）
   - `/.env`、`/.env.bak`、`/backup.zip`、`/www.zip`、`/config.json`
   - `/actuator/env`、`/actuator/heapdump`、`/actuator/mappings`（Spring 泄露数据库口令与 Key）
   - `/swagger.json`、`/openapi.json`、`/api-docs`、`/v2/api-docs`、`/graphql`（发现接口清单后逐个测越权）
   - `/nacos/v1/cs/configs?dataId=application.yml&group=DEFAULT_GROUP`、`/console/`、`/jenkins/`、`/harbor/`

## 常见 Web 漏洞验证要点（必须证实危害）
- 未授权接口：去掉 Cookie/Authorization 请求，对比带凭据与不带凭据的响应差异，确认返回了非公开业务数据（不是登录页 HTML，也不是全站统一 200）。
- IDOR 越权：改 `id=`、`userId=`、`orderId=` 等数字或 UUID，确认拿到的是**别人的**数据。
- SQL 注入：先手动测试布尔差异（`' AND 1=1-- ` vs `' AND 1=2-- `）或单引号报错，确认有注入特征后再用 `sqlmap -u "URL" --batch --level=2 --risk=1 --threads=4` 限制跑。禁止 `--dump-all` 拉全库，只需 `--current-db` 或 `LIMIT 5` 证明可读。
- SSTI / 模板注入：`{{7*7}}`、`${7*7}`，确认回显 `49` 而非 `7*7`。
