---
x-native-next: true
name: nuclei-scan
description: "在沙箱中用内置 nuclei（v3.11.1 + 本地 1 万+ 离线模板）做精确组件指纹与定点 CVE 模板验证：先用指纹模板识别精确版本，再用 ./.orch-bin/orch-cve 匹配该版本真实受影响的 CVE，只跑命中的少量模板并用 curl/python PoC 独立复现，最后通过 CLAIM 提交宿主独立重放验证。"
---

# nuclei-scan（next 沙箱版：精确版本驱动，拒绝全库盲扫）

沙箱已预装 `nuclei`（`/usr/local/bin/nuclei`，模板目录 `/opt/nuclei-templates`，环境变量 `$NUCLEI_TEMPLATES_DIR`）以及辅助桥接脚本：
- `./.orch-bin/orch-cve`：查询 OSV.dev / GitHub Advisory / CISA KEV / EPSS / Exploit-DB，拉取 PoC 自动落盘 `pocs/`（由宿主代理执行，不受沙箱直连外网限制）。
- `./.orch-bin/orch-platform http <METHOD> <URL>`：发 HTTP 请求并自动把完整报文录制进宿主流量库（可后续 `traffic_search` / `traffic_get` 检索）。
- `./.orch-bin/orch-check`：提交 `CLAIM` 前在本地预检 PoC 脚本命中特征与基线对照。

**本平台沙箱里没有** `ingest_scan_output`、`emit_lead`、`report_finding`、`record_fact` 这些旧工具，不要调用它们。扫描结果用 `jq` 摘要读取，战果用 `CLAIM: {...}` 文本块提交宿主验证器。

## 核心纪律：先精确指纹，再定点打 CVE

不要一上来跑 `-severity critical,high,medium` 扫全库 1 万+ 模板——慢、误报多（大量 info 和 version-only 模板），还容易触发 WAF。

### 第 1 步：精确指纹探测（快、轻）
```bash
# 1) httpx 技术栈 + 标题 + 版本 banner（自动继承环境代理与 CA）
httpx -u https://target -tech-detect -status-code -title -web-server -json -silent | jq .

# 2) nuclei 仅跑指纹类模板（数量少、准确）
nuclei -u https://target -tags tech,favicon,detect,waf -duc -ni -rl 40 -timeout 8 -jsonl -o nuclei-fp.jsonl -silent
jq -r '[.["template-id"], (.info.name // ""), (.info.severity // ""), (.["matched-at"] // ""), (.["extracted-results"]|tostring)] | @tsv' nuclei-fp.jsonl | head -40
```

从 Header（`Server`、`X-Powered-By`）、`httpx` 输出的 tech 列表、favicon mmh3 hash、页面底部/footer 版本号、`/version`、`/api/version`、`/health`、`/actuator/info`、`package.json` / `static/js/*.js` 注释与 hash 中交叉确认 **精确产品名 + 精确版本号**。只拿到产品名但拿不到版本时，用 `httpx`/nuclei `version` 检测模板或公开源码 commit 特征继续缩小。

### 第 2 步：用 orch-cve 精确匹配该版本命中的 CVE
```bash
./.orch-bin/orch-cve search "litellm" --version 1.40.0 --eco PyPI
./.orch-bin/orch-cve search "open-webui" --version 0.3.0
./.orch-bin/orch-cve detail CVE-2024-XXXX --version 1.40.0
```
优先挑选返回结果中满足以下条件的 CVE：
1. `kev: true`（CISA 在野利用，优先级最高）或 `priority_score` 高；
2. `affected: true`（代码级区间比对确认当前版本受影响）；
3. `has_nuclei_template: true`（本地有精确验证模板）或 `exploitdb` 非空 / `poc_links` 有公开 PoC。

### 第 3 步：只跑命中的少量模板 + 拉取 PoC 源码改造
- 只跑已锁定的 CVE 模板 ID（不要把 `$NUCLEI_TEMPLATES_DIR` 全库跑一遍）：
  ```bash
  nuclei -u https://target -id CVE-2024-XXXX,CVE-2024-YYYY -duc -ni -rl 20 -c 5 -timeout 10 -jsonl -o nuclei-targeted.jsonl
  jq -r '[.["template-id"], .info.name, .info.severity, .["matched-at"], (.curl-command // "")] | @tsv' nuclei-targeted.jsonl
  ```
  也可以直接用本地模板路径：`-t $NUCLEI_TEMPLATES_DIR/http/cves/2024/CVE-2024-XXXX.yaml`。
  **所有 nuclei 调用必须带 `-duc`**（禁止联网检查更新模板，沙箱里不许 `-update-templates`）。盲注/OAST 类模板保持 `-ni`（公网第三方 interactsh 在沙箱里既不稳定也不该泄露目标）。

- 用 `./.orch-bin/orch-cve poc CVE-2024-XXXX` 把公开 PoC 下载到 `./pocs/CVE-2024-XXXX/` 目录，**先 `cat` 阅读源码**：
  - 看它是单请求还是多请求链（例如先登录/先拿 CSRF token 再触发漏洞）；
  - 把脚本里写死的域名/URL 改成真实目标（脚本若含未知外带地址，改为当前目标或删去无关回传逻辑）；
  - nuclei 模板 YAML 里也有完整的 `http` 请求块与 `matchers`，可以直接照抄手工构造 `curl -s -i` 或 Python `requests` 脚本验证（注意 `-ni` 下 OAST matcher 不会触发，要把盲打改成有回显或时间差/报错差分的证明方式）。

## 提交 CLAIM（通过宿主独立重放才算战果）
nuclei 命中或一条 curl 有回显只是线索，**必须**写成可重复执行的自包含脚本 `poc_<name>.py`（或 `.sh`），自己先用 bash 跑一次确认回显包含特征，再用 `./.orch-bin/orch-check` 预检，最后发 `CLAIM`：

1. 先写 `poc_x.py`：用 `requests` 或 `subprocess` 对目标发真实请求，并 `print` 响应状态码/头/关键响应体（宿主重放时靠 `expect_contains` 或 `expect_regex` 匹配输出）。
2. 未授权访问/认证绕过/IDOR 类：同时写 `baseline_x.py`（不带 Cookie/Token 或换普通身份请求同一资源），证明基线响应不含敏感标记。
3. 预检：
   ```bash
   python3 poc_x.py
   ./.orch-bin/orch-check --poc ./poc_x.py --expect "uid=0" --baseline ./baseline_x.py
   # 动态特征（如随机 token 长度）用 --expect-regex
   ./.orch-bin/orch-check --poc ./poc_x.py --expect-regex 'uid=\d+\('
   ```
4. 预检 `"ok": true` 后输出（`vuln_class` 带 cve 与漏洞类型便于正确评级归类）：
```
CLAIM: {"kind":"vuln","target":"https://target","vuln_class":"cve_rce","severity":"critical","location":"CVE-2024-XXXX /api/run","title":"LiteLLM 1.40.0 远程命令执行 (CVE-2024-XXXX)","plain":"目标运行特定版本组件，通过该 CVE 的公开利用链实现了命令执行并拿到命令回显","fix":"升级组件到官方修复版本并限制公网暴露","poc_script":"poc_x.py","expect_contains":"uid=0"}
```
注意：脚本里绝不能自己 `echo` 打印标记字符串（宿主会判伪造拒绝）；`expect_contains` 不能写 `200`/`OK`/`success` 这种弱标记。
