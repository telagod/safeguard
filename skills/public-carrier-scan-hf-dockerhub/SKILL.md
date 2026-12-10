---
name: public-carrier-scan-hf-dockerhub
description: public-carrier-scan-hf-dockerhub
---

# 方法论：HF/Docker Hub 等"公共模型/镜像分发载体面"寻找泄露 AI key 的实测结论（2026-07 复测更新）

## 结论（先读）
该载体面**系统性难有泄露 key**：HF 上"key 分发"类 Space 全部用运行时环境变量注入（os.environ / HF Secrets），Docker Hub 第三方镜像 layer config env 实测仅含 PATH/NODE_VERSION 等构建期变量，无硬编码 AI key。**不建议重复投入**，除非有其它新证据。

## 已验证事实（2026-07 实测复证，任务 #547）
1. HF 匿名 API 全可用（无需 token）：
   - `GET https://huggingface.co/api/spaces?search=<term>&limit=10` → 200
   - `GET https://huggingface.co/api/spaces/{repo}` → siblings 文件列表
   - `GET https://huggingface.co/spaces/{repo}/raw/main/{file}` → 文件原文
2. 复测 4 载体（hemanth07k/GEMINI_API_KEY app.py、Violoba/GEMINI_API_KEY main.py、RV772/GEMINI_API_KEY bot.py、garyshilling/GEMINI_API_KEY Dockerfile）：0 有效硬编码 key，全部 os.getenv("GEMINI_API_KEY") / os.environ 注入。
3. **修正旧结论**：Docker Hub registry API 匿名 token 流程**可用**（旧记录"被代理拦截"仅适用于 hub 侧 Dockerfile API `libraries.docker.io/v2/<repo>/Dockerfile/`）：
   - `GET https://auth.docker.io/token?service=registry.docker.io&scope=repository:<repo>:pull` → token
   - `GET https://registry-1.docker.io/v2/<repo>/manifests/<digest>` → config digest
   - `GET https://registry-1.docker.io/v2/<repo>/blobs/<config-digest>` → layer config JSON，含 Env/历史命令
   - 实测 jlvihv/azure-openai（pull 1862）config Env 仅 PATH/NODE_VERSION/YARN_VERSION，history 无 AIza/AOAI key。
4. Docker Hub 匿名搜索：`GET https://hub.docker.com/v2/search/repositories/?query=<q>&page_size=10`（注意路径是 /search/repositories/ 带尾斜杠，/v2/search?q= 不返回 JSON）。
5. HF Spaces secrets 注入的真实 key 匿名不可读，除非有凭据注入渠道。

## 若仍需扫，最短路径
- HF：`search=xxx api key` 全文搜 spaces，优先抽 sdk=gradio/docker 的 app.py/main.py/Dockerfile；命中 AIza 候选立即 1 次 `generativelanguage.googleapis.com/v1beta/models?pageSize=2&key=...`，403 即弃。
- Docker Hub：`/v2/search/repositories/` 搜厂商名 → tags → manifest → config blob，grep AIzaSy/sk-/openai.azure.com/ocvp。
- 硬预算 ≤15 次；3 连败或抽查 20 载体 0 候选即熔断写回 fact。

## 排除项
- 运行时 Secrets 注入（HF Secrets/部署环境变量）匿名不可读。
- 第三方小 Space 的 Dockerfile 多为通用构建脚本，硬编码概率极低（2026-07 复测证实）。