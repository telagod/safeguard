const PlatformView = (() => {
  let state = {
    tab: "approvals",
    approvals: [],
    rules: [],
    judge: { enabled: false, calls: 0, input_tokens: 0, output_tokens: 0 },
    llmProfiles: [],
    llmHealth: [],
    globalErrorRules: [],
    mcpServers: [],
    mcpTools: [],
    channels: [],
    deliveries: [],
    skills: [],
    missingSkills: [],
    agents: [],
    customTools: [],
    blacklist: [],
    llmRecords: [],
    dailyTokens: [],
    modelTokens: [],
    tokenBudget: { daily_token_budget: 0, today_total: 0 },
    commands: [],
    toolStats: [],
    logs: [],
    logStreamOn: false,
    metrics: null,
    settings: null,
    proxyTestOut: "",
  };

  const VALID_TABS = ["approvals", "llm", "settings", "integrations", "system"];
  let currentRoot = null;
  let logEs = null;
  let logRaf = 0;

  function stopLogStream() {
    if (logEs) {
      logEs.close();
      logEs = null;
    }
    if (logRaf) {
      cancelAnimationFrame(logRaf);
      logRaf = 0;
    }
    state.logStreamOn = false;
  }

  function switchHtml(id, checked, extraAttrs = "") {
    return `<label class="sg-switch"><input type="checkbox" id="${UI.esc(id)}" ${checked ? "checked" : ""} ${extraAttrs}><span class="sg-switch-track"></span></label>`;
  }

  async function patchSetting(patch, { rerender = false, okMsg = "设置已更新" } = {}) {
    const res = await Api.put("/settings", patch);
    state.settings = res;
    UI.toast(okMsg, "ok");
    if (rerender) renderActiveTabBody();
    return res;
  }

  function openNewRuleModal() {
    UI.openModal({
      title: "新增全局 Guard 风控规则",
      bodyHtml: `
        <div class="form-grid">
          <label class="field">规则名称<input id="gr-name" placeholder="如：禁止生产删库"></label>
          <label class="field">优先级 (高先匹配)<input id="gr-pri" type="number" value="100"></label>
          <label class="field">匹配字段<select id="gr-target"><option value="tool_input">tool_input</option><option value="shell_command">shell_command (仅命令执行)</option><option value="tool_name">tool_name</option></select></label>
          <label class="field">匹配模式<select id="gr-type"><option value="regex">regex</option><option value="string">string</option></select></label>
          <label class="field">处置动作<select id="gr-act"><option value="deny">deny (阻断)</option><option value="ask">ask (人工审批)</option><option value="allow">allow (放行)</option></select></label>
          <label class="field">审批超时 (秒)<input id="gr-to-sec" type="number" min="5" max="3600" value="60"></label>
          <label class="field">超时兜底动作<select id="gr-to-act"><option value="deny">deny (默认拒绝)</option><option value="allow">allow (超时放行)</option></select></label>
        </div>
        <label class="field" style="margin-top:10px">匹配表达式<input id="gr-pat" placeholder="如 (?i)drop\\s+table"></label>
        <label class="field" style="margin-top:10px">拦截提示信息<input id="gr-msg" placeholder="命中风控规则"></label>
        <div class="toolbar" style="margin-top:10px;margin-bottom:0">
          <label class="check-row"><input type="checkbox" id="gr-en" checked> 立即启用规则</label>
          <label class="check-row"><input type="checkbox" id="gr-to-en" checked> 启用 ask 超时兜底</label>
        </div>
      `,
      actionsHtml: `<button class="btn" id="gr-cancel">取消</button><button class="btn primary" id="gr-save">保存规则</button>`,
      onMount: (root) => {
        root.querySelector("#gr-cancel")?.addEventListener("click", UI.closeOverlay);
        root.querySelector("#gr-save")?.addEventListener("click", async () => {
          const timeoutSec = Math.max(5, Number(root.querySelector("#gr-to-sec").value || 60));
          const body = {
            name: root.querySelector("#gr-name").value.trim(),
            enabled: root.querySelector("#gr-en").checked,
            priority: Number(root.querySelector("#gr-pri").value || 0),
            match_target: root.querySelector("#gr-target").value,
            match_type: root.querySelector("#gr-type").value,
            action: root.querySelector("#gr-act").value,
            pattern: root.querySelector("#gr-pat").value.trim(),
            message: root.querySelector("#gr-msg").value.trim(),
            timeout_enabled: root.querySelector("#gr-to-en").checked,
            timeout_seconds: timeoutSec,
            timeout_action: root.querySelector("#gr-to-act").value,
          };
          if (!body.name || !body.pattern) return UI.toast("请填写名称和表达式", "err");
          try {
            await Api.post("/guard/rules", body);
            UI.closeOverlay();
            UI.toast("Guard 规则已创建并编译热加载", "ok");
            loadTab("approvals");
          } catch (e) {
            UI.toast(e.message, "err");
          }
        });
      },
    });
  }

  function openNewLlmModal(existing = null) {
    const p = existing && existing.id ? existing : null;
    let formattedRules = p ? p.error_rules_json || "[]" : "[]";
    try {
      formattedRules = JSON.stringify(JSON.parse(formattedRules), null, 2);
    } catch {
      // preserve raw string
    }
    const keyHint = p && p.api_key_hint ? `已配置 (${p.api_key_hint})，留空保留原 Key` : "sk-...";

    UI.openModal({
      title: p ? `编辑 LLM 模型配置 #${p.id}` : "添加 LLM 模型配置",
      bodyHtml: `
        <div class="form-grid">
          <label class="field">配置名称<input id="lm-name" value="${UI.esc(p ? p.name : "")}" placeholder="如 primary-gpt"></label>
          <label class="field">协议格式<select id="lm-fmt">
            <option value="openai" ${!p || p.format === "openai" ? "selected" : ""}>openai</option>
            <option value="anthropic" ${p && p.format === "anthropic" ? "selected" : ""}>anthropic</option>
            <option value="openai-responses" ${p && p.format === "openai-responses" ? "selected" : ""}>openai-responses</option>
          </select></label>
          <label class="field">Model<input id="lm-model" value="${UI.esc(p ? p.model : "")}" placeholder="如 gpt-4o / claude-sonnet-4-20250514"></label>
          <label class="field">优先级 (高优先)<input id="lm-pri" type="number" value="${p ? Number(p.priority || 0) : 100}"></label>
        </div>
        <label class="field" style="margin-top:10px">Base URL<input id="lm-url" value="${UI.esc(p ? p.base_url || "" : "")}" placeholder="如 https://api.openai.com/v1"></label>
        <div class="form-grid" style="margin-top:10px">
          <label class="field">API Key<input id="lm-key" type="password" autocomplete="new-password" placeholder="${UI.esc(keyHint)}"></label>
          <label class="field">模型专用代理 (Proxy)<input id="lm-proxy" value="${UI.esc(p ? p.proxy || "" : "")}" placeholder="可选模型专用代理，留空直连 (如 socks5://127.0.0.1:1080)"></label>
        </div>
        <div class="toolbar" style="margin-top:10px">
          <button class="btn sm" id="lm-fetch-models">拉取远程模型</button>
          <select id="lm-model-pick" class="field-grow hidden"></select>
        </div>
        <div class="form-grid" style="margin-top:6px">
          <label class="field">RPS 限速 (次/秒, 0=不限)<input id="lm-rps" type="number" min="0" step="0.5" value="${p ? Number(p.rate_per_second || 0) : 0}"></label>
          <label class="field">RPM 限速 (次/分, 0=不限)<input id="lm-rpm" type="number" min="0" step="1" value="${p ? Number(p.rate_per_minute || 0) : 0}"></label>
          <label class="field">上下文窗口 (K)<input id="lm-ctx" type="number" min="4" value="${p ? Number(p.context_window_k || 128) : 128}"></label>
          <label class="field">Max Tokens (0=默认)<input id="lm-mtok" type="number" min="0" value="${p ? Number(p.max_tokens || 0) : 0}"></label>
          <label class="field">Token 字段名<select id="lm-mtokf">
            <option value="" ${!p || !p.max_tokens_field ? "selected" : ""}>自动判断</option>
            <option value="max_tokens" ${p && p.max_tokens_field === "max_tokens" ? "selected" : ""}>max_tokens</option>
            <option value="max_completion_tokens" ${p && p.max_tokens_field === "max_completion_tokens" ? "selected" : ""}>max_completion_tokens</option>
          </select></label>
          <label class="field">Session Header Key<input id="lm-shdr" value="${UI.esc(p ? p.session_header_key || "" : "")}" placeholder="如 X-Session-Id (可选)"></label>
        </div>
        <div class="toolbar" style="margin-top:10px;margin-bottom:8px">
          <label class="check-row"><input type="checkbox" id="lm-def" ${p ? (p.is_default ? "checked" : "") : "checked"}> 设为默认</label>
          <label class="check-row"><input type="checkbox" id="lm-stream" ${p ? (p.streaming !== false ? "checked" : "") : "checked"}> 启用流式</label>
          <label class="check-row"><input type="checkbox" id="lm-exc" ${p && p.pool_exclude ? "checked" : ""}> 排除出故障转移池</label>
        </div>
        <label class="field">模型级错误重试策略 JSON<textarea id="lm-erules" style="min-height:86px">${UI.esc(formattedRules)}</textarea></label>
      `,
      actionsHtml: `<button class="btn" id="lm-cancel">取消</button><button class="btn primary" id="lm-save">保存配置</button>`,
      onMount: (root) => {
        root.querySelector("#lm-cancel")?.addEventListener("click", UI.closeOverlay);
        root.querySelector("#lm-fetch-models")?.addEventListener("click", async () => {
          try {
            const payload = {
              format: root.querySelector("#lm-fmt").value,
              base_url: root.querySelector("#lm-url").value.trim(),
              proxy: root.querySelector("#lm-proxy").value.trim(),
              api_key: root.querySelector("#lm-key").value.trim(),
            };
            if (p) payload.profile_id = p.id;
            const res = await Api.post("/llm/models", payload);
            const models = (res && res.models) || [];
            const sel = root.querySelector("#lm-model-pick");
            sel.classList.remove("hidden");
            sel.innerHTML = models.length
              ? `<option value="">-- 选择已拉取模型 (${models.length}) --</option>` +
                models.map((m) => `<option value="${UI.esc(m)}">${UI.esc(UI.clip(m, 34))}</option>`).join("")
              : `<option value="">未返回模型</option>`;
            sel.onchange = () => {
              if (sel.value) root.querySelector("#lm-model").value = sel.value;
            };
          } catch (e) {
            UI.toast(e.message, "err");
          }
        });
        root.querySelector("#lm-save")?.addEventListener("click", async () => {
          const rulesRaw = root.querySelector("#lm-erules").value.trim() || "[]";
          try {
            JSON.parse(rulesRaw);
          } catch (e) {
            return UI.toast(`错误策略 JSON 无效: ${e.message}`, "err");
          }
          const body = {
            id: p ? p.id : null,
            name: root.querySelector("#lm-name").value.trim(),
            format: root.querySelector("#lm-fmt").value,
            model: root.querySelector("#lm-model").value.trim(),
            priority: Number(root.querySelector("#lm-pri").value || 0),
            base_url: root.querySelector("#lm-url").value.trim(),
            proxy: root.querySelector("#lm-proxy").value.trim(),
            api_key: root.querySelector("#lm-key").value.trim(),
            rate_per_second: Number(root.querySelector("#lm-rps").value || 0),
            rate_per_minute: Number(root.querySelector("#lm-rpm").value || 0),
            context_window_k: Math.max(4, Number(root.querySelector("#lm-ctx").value || 128)),
            max_tokens: Math.max(0, Number(root.querySelector("#lm-mtok").value || 0)),
            max_tokens_field: root.querySelector("#lm-mtokf").value,
            session_header_key: root.querySelector("#lm-shdr").value.trim(),
            is_default: root.querySelector("#lm-def").checked,
            streaming: root.querySelector("#lm-stream").checked,
            pool_exclude: root.querySelector("#lm-exc").checked,
            error_rules_json: rulesRaw,
          };
          if (!body.name || !body.model) return UI.toast("请填写配置名称和 Model", "err");
          try {
            await Api.post("/llm/profiles", body);
            UI.closeOverlay();
            UI.toast("LLM 配置已保存并重编译故障转移池", "ok");
            loadTab("llm");
          } catch (e) {
            UI.toast(e.message, "err");
          }
        });
      },
    });
  }

  function openMcpModal(existing = null) {
    const s = existing && existing.id ? existing : null;
    let hdrStr = s ? s.headers_json || "{}" : "{}";
    try {
      hdrStr = JSON.stringify(JSON.parse(hdrStr), null, 2);
    } catch {
      // keep raw
    }
    UI.openModal({
      title: s ? `编辑 MCP 工具服务器 #${s.id}` : "添加 MCP 工具服务器",
      bodyHtml: `
        <div class="form-grid">
          <label class="field">服务名称 (唯一标识)<input id="mc-m-name" value="${UI.esc(s ? s.name : "")}" ${s ? "readonly" : ""} placeholder="如 nuclei-mcp"></label>
          <label class="field">传输协议<select id="mc-m-tr">
            <option value="http" ${!s || s.transport === "http" ? "selected" : ""}>http (Streamable HTTP)</option>
            <option value="sse" ${s && s.transport === "sse" ? "selected" : ""}>sse</option>
          </select></label>
        </div>
        <label class="field" style="margin-top:10px">端点 URL<input id="mc-m-url" value="${UI.esc(s ? s.url : "")}" placeholder="https://mcp.example.com/mcp"></label>
        <label class="field" style="margin-top:10px">自定义请求头 JSON (headers_json)<textarea id="mc-m-hdrs" style="min-height:92px">${UI.esc(hdrStr)}</textarea></label>
        <div class="toolbar" style="margin-top:8px;margin-bottom:0">
          <label class="check-row"><input type="checkbox" id="mc-m-en" ${!s || s.enabled !== false ? "checked" : ""}> 启用此 MCP 服务器</label>
        </div>
      `,
      actionsHtml: `<button class="btn" id="mc-m-cancel">取消</button><button class="btn primary" id="mc-m-save">保存配置</button>`,
      onMount: (root) => {
        root.querySelector("#mc-m-cancel")?.addEventListener("click", UI.closeOverlay);
        root.querySelector("#mc-m-save")?.addEventListener("click", async () => {
          const name = root.querySelector("#mc-m-name").value.trim();
          const transport = root.querySelector("#mc-m-tr").value;
          const url = root.querySelector("#mc-m-url").value.trim();
          const headersRaw = root.querySelector("#mc-m-hdrs").value.trim() || "{}";
          const enabled = root.querySelector("#mc-m-en").checked;
          if (!name || !url) return UI.toast("请填写 MCP 名称与 URL", "err");
          try {
            const parsed = JSON.parse(headersRaw);
            if (!parsed || typeof parsed !== "object" || Array.isArray(parsed)) {
              return UI.toast("请求头必须是 JSON 对象", "err");
            }
          } catch (e) {
            return UI.toast(`请求头 JSON 无效: ${e.message}`, "err");
          }
          try {
            await Api.post("/mcp/servers", { name, transport, url, headers_json: headersRaw, enabled });
            UI.closeOverlay();
            UI.toast("MCP 服务器配置已保存", "ok");
            loadTab("integrations");
          } catch (e) {
            UI.toast(e.message, "err");
          }
        });
      },
    });
  }

  function channelCfgFieldsHtml(kind, cfg) {
    const isMasked = (v) => typeof v === "string" && v.includes("****");
    const ph = (val, fallback) => (isMasked(val) ? `已配置 (${val})，留空保留原值` : fallback);
    if (kind === "webhook") {
      const hdrMasked = isMasked(cfg.headers);
      return `
        <label class="field">Webhook URL<input id="chc-url" value="${isMasked(cfg.webhook_url) ? "" : UI.esc(cfg.webhook_url || "")}" placeholder="${UI.esc(ph(cfg.webhook_url, "https://hooks.example.com/..."))}"></label>
        <label class="field" style="margin-top:8px">自定义 HTTP Headers JSON (可选)<textarea id="chc-hdrs" style="min-height:74px" placeholder="${UI.esc(hdrMasked ? "已配置请求头，留空保留原值" : '{"Authorization":"Bearer ..."}')}">${!hdrMasked && cfg.headers ? UI.esc(JSON.stringify(cfg.headers, null, 2)) : ""}</textarea></label>`;
    }
    if (kind === "dingtalk" || kind === "feishu") {
      return `
        <label class="field">Webhook URL<input id="chc-url" value="${isMasked(cfg.webhook_url) ? "" : UI.esc(cfg.webhook_url || "")}" placeholder="${UI.esc(ph(cfg.webhook_url, "https://oapi.dingtalk.com/robot/send?access_token=..."))}"></label>
        <label class="field" style="margin-top:8px">加签密钥 Secret (可选)<input id="chc-sec" type="password" autocomplete="new-password" placeholder="${UI.esc(ph(cfg.secret, "SEC... (修改 Webhook 地址时请重新输入)"))}"></label>`;
    }
    if (kind === "wecom") {
      return `
        <label class="field">企业微信机器人 Webhook URL<input id="chc-url" value="${isMasked(cfg.webhook_url) ? "" : UI.esc(cfg.webhook_url || "")}" placeholder="${UI.esc(ph(cfg.webhook_url, "https://qyapi.weixin.qq.com/cgi-bin/webhook/send?key=..."))}"></label>`;
    }
    if (kind === "telegram") {
      return `
        <div class="form-grid">
          <label class="field">Chat ID<input id="chc-chat" value="${UI.esc(cfg.chat_id || "")}" placeholder="-1001234567890"></label>
          <label class="field">Bot Token<input id="chc-tok" type="password" autocomplete="new-password" placeholder="${UI.esc(ph(cfg.bot_token, "123456:ABC-DEF..."))}"></label>
        </div>
        <label class="field" style="margin-top:8px">API Base (可选)<input id="chc-api" value="${UI.esc(cfg.api_base || "")}" placeholder="默认 https://api.telegram.org"></label>`;
    }
    return `
      <div class="form-grid">
        <label class="field">SMTP 主机<input id="chc-host" value="${UI.esc(cfg.smtp_host || "")}" placeholder="smtp.example.com"></label>
        <label class="field">SMTP 端口<input id="chc-port" type="number" value="${Number(cfg.smtp_port || 587)}"></label>
        <label class="field">SMTP 用户名<input id="chc-user" value="${UI.esc(cfg.smtp_user || "")}" placeholder="user@example.com"></label>
        <label class="field">SMTP 密码<input id="chc-pass" type="password" autocomplete="new-password" placeholder="${UI.esc(ph(cfg.smtp_pass, "授权码 / 密码"))}"></label>
        <label class="field">发件人 (From)<input id="chc-from" value="${UI.esc(cfg.from || "")}" placeholder="safeguard@example.com"></label>
        <label class="field">收件人 (To)<input id="chc-to" value="${UI.esc(cfg.to || "")}" placeholder="sec@example.com"></label>
      </div>
      <div class="toolbar" style="margin-top:8px;margin-bottom:0">
        <label class="check-row"><input type="checkbox" id="chc-tls" ${cfg.starttls !== false ? "checked" : ""}> 启用 STARTTLS</label>
      </div>`;
  }

  function openNotifyChannelModal(existing = null) {
    const c = existing && existing.id ? existing : null;
    const cfg = (c && c.config) || {};
    UI.openModal({
      title: c ? `编辑告警渠道 #${c.id}` : "新建告警通知渠道",
      bodyHtml: `
        <div class="form-grid">
          <label class="field">渠道名称<input id="chm-name" value="${UI.esc(c ? c.name : "")}" placeholder="如 安全应急群"></label>
          <label class="field">渠道类型<select id="chm-kind" ${c ? "disabled" : ""}>
            ${["webhook", "dingtalk", "feishu", "wecom", "telegram", "email"]
              .map((k) => `<option value="${k}" ${(c ? c.kind : "webhook") === k ? "selected" : ""}>${k}</option>`)
              .join("")}
          </select></label>
          <label class="field">推送模式<select id="chm-mode">
            <option value="realtime" ${!c || c.mode === "realtime" ? "selected" : ""}>realtime (实时)</option>
            <option value="digest" ${c && c.mode === "digest" ? "selected" : ""}>digest (定时汇总)</option>
          </select></label>
          <label class="field">最低触发等级<select id="chm-sev">
            ${["info", "low", "medium", "high", "critical"]
              .map((s) => `<option value="${s}" ${(c ? c.min_severity : "medium") === s ? "selected" : ""}>${s}</option>`)
              .join("")}
          </select></label>
          <label class="field">限流 (条/分钟)<input id="chm-rate" type="number" min="1" max="600" value="${c ? Number(c.rate_per_min || 20) : 20}"></label>
        </div>
        <div class="form-grid" style="margin-top:8px">
          <label class="field">包含关键词过滤 (逗号分隔)<input id="chm-inc" value="${UI.esc(c ? c.include_kw || "" : "")}" placeholder="如 SQLi,RCE (留空不过滤)"></label>
          <label class="field">排除关键词过滤 (逗号分隔)<input id="chm-exc" value="${UI.esc(c ? c.exclude_kw || "" : "")}" placeholder="如 info,test (可选)"></label>
        </div>
        <div class="toolbar" style="margin-top:8px;margin-bottom:8px">
          <label class="check-row"><input type="checkbox" id="chm-en" ${!c || c.enabled !== false ? "checked" : ""}> 启用此渠道</label>
          <label class="check-row"><input type="checkbox" id="chm-chg" ${c && c.on_status_change ? "checked" : ""}> 状态变更时推送通知</label>
        </div>
        <div id="chm-cfg-box">${channelCfgFieldsHtml(c ? c.kind : "webhook", cfg)}</div>
      `,
      actionsHtml: `<button class="btn" id="chm-cancel">取消</button><button class="btn primary" id="chm-save">保存渠道</button>`,
      onMount: (root) => {
        const kindSel = root.querySelector("#chm-kind");
        const cfgBox = root.querySelector("#chm-cfg-box");
        kindSel?.addEventListener("change", () => {
          cfgBox.innerHTML = channelCfgFieldsHtml(kindSel.value, {});
        });
        root.querySelector("#chm-cancel")?.addEventListener("click", UI.closeOverlay);
        root.querySelector("#chm-save")?.addEventListener("click", async () => {
          const kind = kindSel.value;
          const name = root.querySelector("#chm-name").value.trim();
          if (!name) return UI.toast("请填写渠道名称", "err");
          const outCfg = {};
          if (kind === "webhook" || kind === "dingtalk" || kind === "feishu" || kind === "wecom") {
            const url = root.querySelector("#chc-url")?.value.trim() || "";
            if (!c && !url) return UI.toast("请填写 Webhook URL", "err");
            if (url) outCfg.webhook_url = url;
            if (kind === "webhook") {
              const hdrRaw = root.querySelector("#chc-hdrs")?.value.trim() || "";
              if (hdrRaw) {
                try {
                  const parsed = JSON.parse(hdrRaw);
                  if (!parsed || typeof parsed !== "object" || Array.isArray(parsed)) {
                    return UI.toast("Headers 必须是 JSON 对象", "err");
                  }
                  outCfg.headers = parsed;
                } catch (e) {
                  return UI.toast(`Headers JSON 无效: ${e.message}`, "err");
                }
              }
            } else if (kind === "dingtalk" || kind === "feishu") {
              const sec = root.querySelector("#chc-sec")?.value.trim() || "";
              if (sec) outCfg.secret = sec;
            }
          } else if (kind === "telegram") {
            const chat_id = root.querySelector("#chc-chat")?.value.trim() || "";
            const bot_token = root.querySelector("#chc-tok")?.value.trim() || "";
            const api_base = root.querySelector("#chc-api")?.value.trim() || "";
            if (!chat_id || (!c && !bot_token)) return UI.toast("请填写 Chat ID 与 Bot Token", "err");
            outCfg.chat_id = chat_id;
            if (bot_token) outCfg.bot_token = bot_token;
            if (api_base) outCfg.api_base = api_base;
          } else if (kind === "email") {
            const smtp_host = root.querySelector("#chc-host")?.value.trim() || "";
            const smtp_port = Number(root.querySelector("#chc-port")?.value || 587);
            const smtp_user = root.querySelector("#chc-user")?.value.trim() || "";
            const smtp_pass = root.querySelector("#chc-pass")?.value || "";
            const from = root.querySelector("#chc-from")?.value.trim() || "";
            const to = root.querySelector("#chc-to")?.value.trim() || "";
            const starttls = !!root.querySelector("#chc-tls")?.checked;
            if (!smtp_host || !to) return UI.toast("请填写 SMTP 主机与收件人", "err");
            outCfg.smtp_host = smtp_host;
            outCfg.smtp_port = smtp_port;
            if (smtp_user) outCfg.smtp_user = smtp_user;
            if (smtp_pass) outCfg.smtp_pass = smtp_pass;
            if (from) outCfg.from = from;
            outCfg.to = to;
            outCfg.starttls = starttls;
          }

          const body = {
            name,
            kind,
            enabled: root.querySelector("#chm-en").checked,
            mode: root.querySelector("#chm-mode").value,
            min_severity: root.querySelector("#chm-sev").value,
            rate_per_min: Math.max(1, Number(root.querySelector("#chm-rate").value || 20)),
            include_kw: root.querySelector("#chm-inc").value.trim(),
            exclude_kw: root.querySelector("#chm-exc").value.trim(),
            on_status_change: root.querySelector("#chm-chg").checked,
            config_json: JSON.stringify(outCfg),
          };
          try {
            if (c) {
              await Api.put(`/notify/channels/${c.id}`, body);
              UI.toast("告警渠道已更新", "ok");
            } else {
              await Api.post("/notify/channels", body);
              UI.toast("告警渠道已创建", "ok");
            }
            UI.closeOverlay();
            loadTab("integrations");
          } catch (e) {
            UI.toast(e.message, "err");
          }
        });
      },
    });
  }

  function renderTabsShell() {
    if (!currentRoot) return;
    const pendCnt = state.approvals.filter((a) => a.status === "pending").length;
    currentRoot.innerHTML = `
      <div class="section-bar">
        <div class="seg" id="pl-seg">
          ${[
            ["approvals", `审批与风控${pendCnt ? ` (${pendCnt})` : ""}`],
            ["llm", "模型池与预算"],
            ["settings", "代理与运行设置"],
            ["integrations", "集成与告警"],
            ["system", "技能与系统安全"],
          ]
            .map(([k, lbl]) => `<button class="${state.tab === k ? "active" : ""}" data-ptab="${k}">${lbl}</button>`)
            .join("")}
        </div>
        <div class="pills">
          <button class="btn sm" id="pl-refresh-tab">${UI.icon("refresh", 13)} 刷新当前页</button>
        </div>
      </div>
      <div id="pl-body">${UI.skeleton(6)}</div>`;

    currentRoot.querySelector("#pl-seg")?.addEventListener("click", (ev) => {
      const btn = ev.target.closest("[data-ptab]");
      if (!btn) return;
      if (state.tab !== btn.dataset.ptab && state.logStreamOn) stopLogStream();
      state.tab = btn.dataset.ptab;
      currentRoot.querySelectorAll("[data-ptab]").forEach((b) => b.classList.toggle("active", b === btn));
      const bd = currentRoot.querySelector("#pl-body");
      if (bd) bd.innerHTML = UI.skeleton(6);
      loadTab(state.tab);
    });
    currentRoot.querySelector("#pl-refresh-tab")?.addEventListener("click", () => loadTab(state.tab));
  }

  function renderActiveTabBody() {
    if (!currentRoot) return;
    const bd = currentRoot.querySelector("#pl-body");
    if (!bd) return;
    if (state.tab === "approvals") renderApprovals(bd);
    else if (state.tab === "llm") renderLlm(bd);
    else if (state.tab === "settings") renderSettings(bd);
    else if (state.tab === "integrations") renderIntegrations(bd);
    else renderSystem(bd);
  }

  function renderApprovals(bd) {
    bd.innerHTML = `
      <div class="card" style="margin-bottom:14px">
        <div class="card-hd">
          <div class="card-title">人工审批队列 (${state.approvals.length})</div>
          <div class="pills">
            ${UI.badge(`LLM 兜底: ${state.judge.enabled ? "开启" : "关闭"}`, state.judge.enabled ? "st-ok" : "st-muted")}
            <span class="muted tnum" style="font-size:12px">调用 ${state.judge.calls || 0} 次 · ${UI.fmtNum((state.judge.input_tokens || 0) + (state.judge.output_tokens || 0))} tok</span>
            <button class="btn sm ${state.judge.enabled ? "" : "primary"}" id="gd-toggle-judge">${state.judge.enabled ? "关闭兜底" : "开启兜底"}</button>
          </div>
        </div>
        ${
          state.approvals.length
            ? `<div class="table-wrap"><table class="data-table" style="min-width:820px">
                <colgroup><col style="width:66px"><col style="width:94px"><col style="width:110px"><col style="width:120px"><col><col style="width:88px"><col style="width:124px"></colgroup>
                <thead><tr><th>ID</th><th>来源</th><th>Agent</th><th>工具</th><th>参数摘要 / 原因</th><th>状态</th><th>操作</th></tr></thead>
                <tbody>
                  ${state.approvals
                    .map((a) => {
                      const detail = `${a.reason || ""} · ${JSON.stringify(a.tool_input || {})}`;
                      return `<tr>
                        <td class="mono tnum">#${a.id}</td>
                        <td>${UI.badge(a.decision_source || "-", "st-muted", a.decision_source)}</td>
                        <td><span class="cell-clip mono" title="${UI.esc(a.agent_name)}">${UI.esc(a.agent_name)}</span></td>
                        <td><span class="cell-clip mono" title="${UI.esc(a.tool_name)}">${UI.esc(a.tool_name)}</span></td>
                        <td><span class="cell-clip mono" title="${UI.esc(detail)}">${UI.esc(detail)}</span></td>
                        <td>${UI.statusBadge(a.status)}</td>
                        <td>${
                          a.status === "pending"
                            ? `<div class="row-actions"><button class="btn xs ok" data-dec="${a.id}" data-ok="1">放行</button><button class="btn xs danger" data-dec="${a.id}" data-ok="0">拒绝</button></div>`
                            : `<span class="muted">-</span>`
                        }</td>
                      </tr>`;
                    })
                    .join("")}
                </tbody>
              </table></div>`
            : `<div class="empty">暂无审批记录</div>`
        }
      </div>

      <div class="card" style="margin-bottom:14px">
        <div class="card-hd"><div class="card-title">风控规则在线演练 (Dry-Run)</div></div>
        <div class="toolbar" style="margin-bottom:8px">
          <input id="dry-tool" class="field-sm" value="Bash" placeholder="工具名">
          <input id="dry-cmd" class="field-grow" value="curl http://target/api/user/delete?id=1" placeholder="测试参数/命令">
          <button class="btn primary sm" id="dry-run">执行演练</button>
        </div>
        <pre id="dry-out" class="codebox hidden"></pre>
      </div>

      <div class="card" style="margin-bottom:14px">
        <div class="card-hd">
          <div class="card-title">全局 RegexSet 规则 (${state.rules.length})</div>
          <button class="btn sm primary" id="gd-new-rule">${UI.icon("plus", 13)} 新增规则</button>
        </div>
        <div class="table-wrap"><table class="data-table" style="min-width:860px">
          <colgroup><col style="width:66px"><col style="width:70px"><col style="width:165px"><col><col style="width:140px"><col style="width:94px"><col style="width:80px"></colgroup>
          <thead><tr><th>ID</th><th>优先级</th><th>名称</th><th>模式</th><th>动作 / 超时</th><th>启用</th><th>操作</th></tr></thead>
          <tbody>
            ${state.rules
              .map((r) => {
                const pat = `${r.match_target}:${r.match_type} → ${r.pattern}`;
                const toHint =
                  r.action === "ask" && r.timeout_enabled
                    ? ` <span class="muted mono tnum" style="font-size:11px">${r.timeout_seconds}s→${UI.esc(r.timeout_action)}</span>`
                    : "";
                return `<tr>
                  <td class="mono tnum">#${r.id}</td>
                  <td class="tnum">${r.priority}</td>
                  <td><span class="cell-clip" title="${UI.esc(r.name)}">${UI.esc(r.name)}</span></td>
                  <td><span class="cell-clip mono" title="${UI.esc(pat)}">${UI.esc(pat)}</span></td>
                  <td><div class="row-actions">${UI.statusBadge(r.action)}${toHint}</div></td>
                  <td><button class="btn xs ${r.enabled ? "ok" : ""}" data-tog-r="${r.id}" data-en="${r.enabled ? 0 : 1}">${r.enabled ? "已启用" : "已停用"}</button></td>
                  <td><div class="row-actions"><button class="btn xs danger" data-del-r="${r.id}">删除</button></div></td>
                </tr>`;
              })
              .join("")}
          </tbody>
        </table></div>
      </div>

      <div class="card">
        <div class="card-hd">
          <div class="card-title">全局资产黑名单 — Guard + MITM 代理双层硬拦截 (${state.blacklist.length})</div>
        </div>
        <div class="form-grid" style="margin-bottom:10px">
          <input id="bl-name" placeholder="规则名 (如 block-prod)">
          <select id="bl-kind"><option value="domain">domain</option><option value="cidr">cidr</option><option value="ip">ip</option><option value="url">url</option></select>
          <input id="bl-pat" placeholder="目标模式 (如 prod.internal 或 10.0.0.0/8)">
          <input id="bl-reason" placeholder="拦截理由 (可选)">
          <button class="btn primary" id="bl-add">添加黑名单</button>
        </div>
        <div class="toolbar">
          <input id="bl-test-host" class="field-grow" placeholder="验证目标域名 / IP / URL 是否会被双层阻断...">
          <button class="btn sm" id="bl-test-btn">校验黑名单</button>
        </div>
        <pre id="bl-test-out" class="codebox hidden" style="margin-bottom:10px"></pre>
        ${
          state.blacklist.length
            ? `<div class="table-wrap"><table class="data-table" style="min-width:780px">
                <colgroup><col style="width:64px"><col style="width:140px"><col style="width:86px"><col><col style="width:160px"><col style="width:90px"><col style="width:76px"></colgroup>
                <thead><tr><th>ID</th><th>名称</th><th>类型</th><th>模式</th><th>理由</th><th>状态</th><th>操作</th></tr></thead>
                <tbody>
                  ${state.blacklist
                    .map(
                      (b) => `<tr>
                        <td class="mono tnum">#${b.id}</td>
                        <td><span class="cell-clip" title="${UI.esc(b.name)}">${UI.esc(b.name)}</span></td>
                        <td>${UI.badge(b.kind, "st-muted mono")}</td>
                        <td><span class="cell-clip mono" title="${UI.esc(b.pattern)}">${UI.esc(b.pattern)}</span></td>
                        <td><span class="cell-clip muted" title="${UI.esc(b.reason || "-")}">${UI.esc(b.reason || "-")}</span></td>
                        <td><button class="btn xs ${b.enabled ? "ok" : ""}" data-tog-bl="${b.id}" data-en="${b.enabled ? 0 : 1}">${b.enabled ? "已启用" : "已停用"}</button></td>
                        <td><div class="row-actions"><button class="btn xs danger" data-del-bl="${b.id}">删除</button></div></td>
                      </tr>`
                    )
                    .join("")}
                </tbody>
              </table></div>`
            : `<div class="empty">暂无全局资产黑名单规则</div>`
        }
      </div>`;

    bd.querySelector("#gd-new-rule")?.addEventListener("click", openNewRuleModal);
    bd.querySelector("#gd-toggle-judge")?.addEventListener("click", async () => {
      try {
        await Api.post("/guard/judge", { enabled: !state.judge.enabled });
        UI.toast("LLM 兜底审批状态已切换", "ok");
        loadTab("approvals");
      } catch (e) {
        UI.toast(e.message, "err");
      }
    });
    bd.querySelectorAll("[data-dec]").forEach((b) => {
      b.addEventListener("click", async () => {
        try {
          await Api.post(`/guard/approvals/${b.dataset.dec}/decide`, { allow: b.dataset.ok === "1" });
          UI.toast("审批裁决已提交", "ok");
          loadTab("approvals");
        } catch (e) {
          UI.toast(e.message, "err");
        }
      });
    });
    bd.querySelectorAll("[data-tog-r]").forEach((b) => {
      b.addEventListener("click", async () => {
        try {
          await Api.post(`/guard/rules/${b.dataset.togR}/toggle`, { enabled: b.dataset.en === "1" });
          loadTab("approvals");
        } catch (e) {
          UI.toast(e.message, "err");
        }
      });
    });
    bd.querySelectorAll("[data-del-r]").forEach((b) => {
      b.addEventListener("click", async () => {
        try {
          await Api.del(`/guard/rules/${b.dataset.delR}`);
          UI.toast("规则已删除", "ok");
          loadTab("approvals");
        } catch (e) {
          UI.toast(e.message, "err");
        }
      });
    });
    bd.querySelector("#bl-add")?.addEventListener("click", async () => {
      const name = bd.querySelector("#bl-name").value.trim();
      const kind = bd.querySelector("#bl-kind").value;
      const pattern = bd.querySelector("#bl-pat").value.trim();
      const reason = bd.querySelector("#bl-reason").value.trim();
      if (!name || !pattern) return UI.toast("请填写规则名称与模式", "err");
      try {
        await Api.post("/asset-blacklist", { name, kind, pattern, reason, enabled: true });
        UI.toast("黑名单规则已热更新至 Guard 与 Proxy", "ok");
        loadTab("approvals");
      } catch (e) {
        UI.toast(e.message, "err");
      }
    });
    bd.querySelector("#bl-test-btn")?.addEventListener("click", async () => {
      const target = bd.querySelector("#bl-test-host").value.trim();
      const out = bd.querySelector("#bl-test-out");
      out.classList.remove("hidden");
      try {
        const res = await Api.post("/asset-blacklist/test", { host: target, url: target, text: target });
        out.textContent = JSON.stringify(res, null, 2);
      } catch (e) {
        out.textContent = e.message;
      }
    });
    bd.querySelectorAll("[data-tog-bl]").forEach((b) => {
      b.addEventListener("click", async () => {
        try {
          await Api.post(`/asset-blacklist/${b.dataset.togBl}/toggle`, { enabled: b.dataset.en === "1" });
          loadTab("approvals");
        } catch (e) {
          UI.toast(e.message, "err");
        }
      });
    });
    bd.querySelectorAll("[data-del-bl]").forEach((b) => {
      b.addEventListener("click", async () => {
        try {
          await Api.del(`/asset-blacklist/${b.dataset.delBl}`);
          loadTab("approvals");
        } catch (e) {
          UI.toast(e.message, "err");
        }
      });
    });
    bd.querySelector("#dry-run")?.addEventListener("click", async () => {
      const tool_name = bd.querySelector("#dry-tool").value.trim() || "Bash";
      const cmd = bd.querySelector("#dry-cmd").value;
      const out = bd.querySelector("#dry-out");
      out.classList.remove("hidden");
      try {
        const res = await Api.post("/guard/test", { tool_name, tool_input: { command: cmd } });
        out.textContent = JSON.stringify(res, null, 2);
      } catch (e) {
        out.textContent = e.message;
      }
    });
  }

  function renderLlm(bd) {
    const hMap = new Map(state.llmHealth || []);
    const s = state.settings || {};
    bd.innerHTML = `
      <div class="card" style="margin-bottom:14px">
        <div class="card-hd">
          <div class="card-title">模型配置与阶梯熔断状态 (${state.llmProfiles.length})</div>
          <div class="pills">
            <button class="btn sm" id="lm-reset-h">重置全部熔断器</button>
            <button class="btn sm primary" id="lm-new">${UI.icon("plus", 13)} 添加模型</button>
          </div>
        </div>
        <div class="setting-list" style="margin-bottom:12px">
          <div class="setting-row">
            <div class="setting-info">
              <div class="setting-title">启用多模型故障转移池 (llm_pool_enabled)</div>
              <div class="setting-desc">开启后按优先级自动路由与故障切换；关闭时仅使用默认模型。</div>
            </div>
            ${switchHtml("lm-pool-en", s.llm_pool_enabled !== false)}
          </div>
          <div class="setting-row">
            <div class="setting-info">
              <div class="setting-title">绑定同格式降级回退 (llm_pool_bind_fallback)</div>
              <div class="setting-desc">异常降级时优先或限定切换至相同 API 协议格式的备用模型。</div>
            </div>
            ${switchHtml("lm-pool-bind", !!s.llm_pool_bind_fallback)}
          </div>
          <div class="setting-row">
            <div class="setting-info">
              <div class="setting-title">审计落库全部 LLM 请求 (llm_record)</div>
              <div class="setting-desc">开启后将每次调用的完整请求与响应 Payload 记录到审计表。</div>
            </div>
            ${switchHtml("lm-rec-en", !!s.llm_record)}
          </div>
        </div>
        ${
          state.llmProfiles.length
            ? `<div class="table-wrap"><table class="data-table" style="min-width:940px">
                <colgroup><col style="width:58px"><col style="width:170px"><col style="width:185px"><col><col style="width:118px"><col style="width:104px"><col style="width:225px"></colgroup>
                <thead><tr><th>ID</th><th>名称</th><th>格式 / Model</th><th>Base URL / 专用代理</th><th>优先级 · 限速</th><th>熔断健康度</th><th>操作</th></tr></thead>
                <tbody>
                  ${state.llmProfiles
                    .map((p) => {
                      const h = hMap.get(p.id);
                      const tripped = h && h.open_until > Math.floor(Date.now() / 1000);
                      const fmtModel = `${p.format} · ${p.model}`;
                      const urlProxy = `${p.base_url || "(default)"}${p.proxy ? ` · via ${p.proxy}` : ""}`;
                      const rps = p.rate_per_second > 0 ? `${p.rate_per_second}/s` : "不限速";
                      return `<tr>
                        <td class="mono tnum">#${p.id}</td>
                        <td><div style="display:flex;align-items:center;gap:5px;min-width:0"><strong class="truncate" title="${UI.esc(p.name)}">${UI.esc(p.name)}</strong>${p.is_default ? UI.badge("默认", "st-ok") : ""}${p.pool_exclude ? UI.badge("隔离", "st-muted") : ""}</div></td>
                        <td><span class="cell-clip mono" title="${UI.esc(fmtModel)}">${UI.esc(fmtModel)}</span></td>
                        <td><span class="cell-clip mono muted" title="${UI.esc(urlProxy)}">${UI.esc(urlProxy)}</span></td>
                        <td class="mono tnum nowrap">P${Number(p.priority || 0)} · ${rps}</td>
                        <td>${
                          tripped
                            ? UI.badge(`熔断 (${h.fails})`, "st-danger")
                            : h && h.fails
                            ? UI.badge(`失败 ${h.fails} 次`, "st-warn")
                            : UI.badge("健康", "st-ok")
                        }</td>
                        <td><div class="row-actions">
                          <button class="btn xs" data-edit-lm="${p.id}">编辑</button>
                          <button class="btn xs" data-test-lm="${p.id}">连通</button>
                          ${p.is_default ? "" : `<button class="btn xs primary" data-act-lm="${p.id}">设默认</button>`}
                          <button class="btn xs danger" data-del-lm="${p.id}">删除</button>
                        </div></td>
                      </tr>`;
                    })
                    .join("")}
                </tbody>
              </table></div>`
            : `<div class="empty">尚未配置模型。点击「添加模型」接入 OpenAI / Anthropic / Responses 端点。</div>`
        }
      </div>

      <div class="card" style="margin-bottom:14px">
        <div class="card-hd"><div class="card-title">全局状态码重试 / 熔断策略 (如 413 强制 reject)</div></div>
        <textarea id="lm-err-json" style="min-height:105px">${UI.esc(JSON.stringify(state.globalErrorRules || [], null, 2))}</textarea>
        <div class="toolbar" style="margin-top:8px;margin-bottom:0">
          <div class="spacer"></div>
          <button class="btn sm primary" id="lm-save-erules">保存策略</button>
        </div>
      </div>

      <div class="card" style="margin-bottom:14px">
        <div class="card-hd">
          <div class="card-title">Token 预算管控与消耗分析</div>
          ${UI.badge(`今日已用: ${UI.fmtNum((state.tokenBudget && state.tokenBudget.today_total) || 0)}`, "st-accent tnum")}
        </div>
        <div class="toolbar">
          <span class="muted nowrap" style="font-size:12px">全局日预算 (0=不限)</span>
          <input id="tb-limit" type="number" min="0" value="${Number((state.tokenBudget && state.tokenBudget.daily_token_budget) || 0)}" style="width:140px">
          <button class="btn sm primary" id="tb-save">保存预算</button>
        </div>
        <div class="two-col-eq">
          <div>
            <div class="muted" style="font-size:12px;margin-bottom:6px">按日消耗 (近14日)</div>
            ${
              state.dailyTokens.length
                ? `<div class="table-wrap"><table class="data-table" style="min-width:360px"><colgroup><col><col style="width:72px"><col style="width:92px"><col style="width:92px"></colgroup><thead><tr><th>日期</th><th>调用</th><th>Input</th><th>Output</th></tr></thead><tbody>${state.dailyTokens
                    .slice(0, 7)
                    .map((d) => `<tr><td class="mono nowrap">${UI.esc(d.day)}</td><td class="tnum">${d.calls}</td><td class="tnum">${UI.fmtNum(d.input_tokens)}</td><td class="tnum">${UI.fmtNum(d.output_tokens)}</td></tr>`)
                    .join("")}</tbody></table></div>`
                : `<div class="muted">暂无按日统计</div>`
            }
          </div>
          <div>
            <div class="muted" style="font-size:12px;margin-bottom:6px">按模型分布</div>
            ${
              state.modelTokens.length
                ? `<div class="table-wrap"><table class="data-table" style="min-width:340px"><colgroup><col><col style="width:72px"><col style="width:110px"></colgroup><thead><tr><th>模型</th><th>调用</th><th>总 Token</th></tr></thead><tbody>${state.modelTokens
                    .slice(0, 7)
                    .map((m) => `<tr><td><span class="cell-clip mono" title="${UI.esc(m.model)}">${UI.esc(m.model)}</span></td><td class="tnum">${m.calls}</td><td class="tnum">${UI.fmtNum(m.input_tokens + m.output_tokens)}</td></tr>`)
                    .join("")}</tbody></table></div>`
                : `<div class="muted">暂无模型统计</div>`
            }
          </div>
        </div>
      </div>

      <div class="card">
        <div class="card-hd">
          <div class="card-title">LLM 调用记录审计 (${state.llmRecords.length})</div>
          <button class="btn sm danger" id="rec-clear">清空记录</button>
        </div>
        ${
          state.llmRecords.length
            ? `<div class="table-wrap"><table class="data-table" style="min-width:760px">
                <colgroup><col style="width:66px"><col style="width:72px"><col><col style="width:84px"><col style="width:130px"><col style="width:90px"><col style="width:124px"></colgroup>
                <thead><tr><th>ID</th><th>任务</th><th>模型</th><th>耗时</th><th>Token (In/Out)</th><th>状态</th><th>时间</th></tr></thead>
                <tbody>
                  ${state.llmRecords
                    .map((r) => {
                      const mdl = r.model || r.profile_name || "-";
                      return `<tr class="clickable" data-rec-id="${r.id}">
                        <td class="mono tnum">#${r.id}</td>
                        <td class="mono tnum">${r.task_id ? `#${r.task_id}` : "-"}</td>
                        <td><span class="cell-clip mono" title="${UI.esc(mdl)}">${UI.esc(mdl)}</span></td>
                        <td class="tnum nowrap">${r.latency_ms}ms</td>
                        <td class="tnum mono nowrap">${r.input_tokens} / ${r.output_tokens}</td>
                        <td>${UI.statusBadge(r.status)}</td>
                        <td class="muted tnum nowrap">${UI.fmtTime(r.created_at)}</td>
                      </tr>`;
                    })
                    .join("")}
                </tbody>
              </table></div>`
            : `<div class="empty">暂无 LLM 请求审计记录</div>`
        }
      </div>`;

    for (const [sel, key, label] of [
      ["#lm-pool-en", "llm_pool_enabled", "故障转移池状态已更新"],
      ["#lm-pool-bind", "llm_pool_bind_fallback", "同格式降级策略已更新"],
      ["#lm-rec-en", "llm_record", "LLM 调用审计开关已更新"],
    ]) {
      bd.querySelector(sel)?.addEventListener("change", async (ev) => {
        const checked = ev.target.checked;
        try {
          await patchSetting({ [key]: checked }, { okMsg: label });
        } catch (e) {
          ev.target.checked = !checked;
          UI.toast(e.message, "err");
        }
      });
    }

    bd.querySelector("#lm-new")?.addEventListener("click", () => openNewLlmModal(null));
    bd.querySelectorAll("[data-edit-lm]").forEach((b) => {
      b.addEventListener("click", () => {
        const prof = state.llmProfiles.find((x) => String(x.id) === String(b.dataset.editLm));
        if (prof) openNewLlmModal(prof);
      });
    });
    bd.querySelector("#lm-reset-h")?.addEventListener("click", async () => {
      try {
        await Api.post("/llm/health/reset", {});
        UI.toast("所有模型熔断状态已重置", "ok");
        loadTab("llm");
      } catch (e) {
        UI.toast(e.message, "err");
      }
    });
    bd.querySelectorAll("[data-test-lm]").forEach((b) => {
      b.addEventListener("click", async () => {
        try {
          const r = await Api.post("/llm/test", { profile_id: Number(b.dataset.testLm) });
          UI.toast(`连通成功 (${r.latency_ms}ms): ${String(r.reply || "OK").slice(0, 40)}`, "ok");
        } catch (e) {
          UI.toast(`连通失败: ${e.message}`, "err");
        }
      });
    });
    bd.querySelector("#tb-save")?.addEventListener("click", async () => {
      const daily_token_budget = Number(bd.querySelector("#tb-limit").value || 0);
      try {
        await Api.post("/tokens/budget", { daily_token_budget });
        UI.toast("全局日 Token 预算已更新", "ok");
        loadTab("llm");
      } catch (e) {
        UI.toast(e.message, "err");
      }
    });
    bd.querySelector("#rec-clear")?.addEventListener("click", async () => {
      if (!window.confirm("确认清空所有 LLM 调用审计记录？")) return;
      try {
        await Api.del("/llm/records");
        UI.toast("调用记录已清空", "ok");
        loadTab("llm");
      } catch (e) {
        UI.toast(e.message, "err");
      }
    });
    bd.querySelectorAll("[data-rec-id]").forEach((row) => {
      row.addEventListener("click", async () => {
        try {
          const d = await Api.get(`/llm/records/${row.dataset.recId}`);
          UI.openModal({
            title: `LLM 调用详情 #${row.dataset.recId}`,
            bodyHtml: `
              <div class="muted" style="margin-bottom:6px">Request JSON</div>
              <pre class="codebox" style="margin-bottom:10px">${UI.esc(d.req_json || "(empty)")}</pre>
              <div class="muted" style="margin-bottom:6px">Response JSON</div>
              <pre class="codebox">${UI.esc(d.resp_json || d.record?.error || "(empty)")}</pre>
            `,
          });
        } catch (e) {
          UI.toast(e.message, "err");
        }
      });
    });
    bd.querySelectorAll("[data-act-lm]").forEach((b) => {
      b.addEventListener("click", async () => {
        try {
          await Api.post(`/llm/profiles/${b.dataset.actLm}/activate`, {});
          UI.toast("已切换默认模型", "ok");
          loadTab("llm");
        } catch (e) {
          UI.toast(e.message, "err");
        }
      });
    });
    bd.querySelectorAll("[data-del-lm]").forEach((b) => {
      b.addEventListener("click", async () => {
        try {
          await Api.del(`/llm/profiles/${b.dataset.delLm}`);
          UI.toast("模型已删除", "ok");
          loadTab("llm");
        } catch (e) {
          UI.toast(e.message, "err");
        }
      });
    });
    bd.querySelector("#lm-save-erules")?.addEventListener("click", async () => {
      try {
        const rules = JSON.parse(bd.querySelector("#lm-err-json").value || "[]");
        await Api.post("/llm/error-rules", { rules });
        UI.toast("全局错误策略已更新", "ok");
        loadTab("llm");
      } catch (e) {
        UI.toast(e.message, "err");
      }
    });
  }

  function renderSettings(bd) {
    const s = state.settings || {};
    const chatMode = (() => {
      try {
        return localStorage.getItem("sg_chat_send_mode") || "enter";
      } catch {
        return "enter";
      }
    })();

    bd.innerHTML = `
      <div class="card" style="margin-bottom:14px">
        <div class="card-hd">
          <div class="card-title">网络出口代理与 MITM 录痕代理</div>
          <div class="pills">
            ${s.global_proxy ? UI.badge(`出口: ${UI.clip(s.global_proxy, 26)}`, "st-ok mono", s.global_proxy) : UI.badge("直连模式 (无全局代理)", "st-muted")}
            ${s.proxy_addr ? UI.badge(`MITM ${s.proxy_addr}`, "st-accent mono", s.proxy_addr) : UI.badge("MITM 未监听", "st-warn")}
          </div>
        </div>
        <label class="field">全局出口代理 URL (支持 http:// / https:// / socks5://，用于工具探测与出站默认上游)
          <input id="set-gproxy" value="${UI.esc(s.global_proxy || "")}" placeholder="如 http://127.0.0.1:7890 或 socks5://127.0.0.1:1080">
        </label>
        <div class="toolbar" style="margin-top:8px">
          <input id="set-proxy-tgt" class="field-grow" value="https://cp.cloudflare.com/generate_204" placeholder="代理连通性测试 URL">
          <button class="btn sm primary" id="set-gproxy-save">保存代理</button>
          <button class="btn sm" id="set-gproxy-test">测试连通</button>
          <button class="btn sm" id="set-gproxy-clear">清空直连</button>
        </div>
        <pre id="set-proxy-res" class="codebox ${state.proxyTestOut ? "" : "hidden"}" style="margin-bottom:10px">${UI.esc(state.proxyTestOut || "")}</pre>
        <div class="setting-list">
          <div class="setting-row">
            <div class="setting-info">
              <div class="setting-title">内置 MITM 流量录痕代理 · ${UI.esc(s.proxy_addr || "未启用")}</div>
              <div class="setting-desc">安装根证书可解密审计 Agent 发起的 HTTPS 请求，并实时与全局资产黑名单联动阻断。</div>
            </div>
            <button class="btn sm" id="set-dl-ca" ${s.proxy_ca_available ? "" : "disabled"}>${UI.icon("download", 13)} 下载 CA 证书</button>
          </div>
          <div class="setting-row">
            <div class="setting-info">
              <div class="setting-title">HTTP 流量实时录痕入库 (traffic_capture)</div>
              <div class="setting-desc">开启后 MITM 代理捕获的请求/响应实时落库并推送到「攻击面与流量」控制台。</div>
            </div>
            ${switchHtml("set-tcap", s.traffic_capture !== false)}
          </div>
          <div class="setting-row">
            <div class="setting-info">
              <div class="setting-title">强制绑定 Agent 工具流量出口 (agent_traffic_binding)</div>
              <div class="setting-desc">沙箱命令强制注入 HTTP_PROXY / HTTPS_PROXY 指向 MITM 代理，确保工具与手工请求不绕过录痕。</div>
            </div>
            ${switchHtml("set-atb", !!s.agent_traffic_binding)}
          </div>
        </div>
      </div>

      <div class="card" style="margin-bottom:14px">
        <div class="card-hd"><div class="card-title">并发调度、范围约束注入与执行环境</div></div>
        <div class="form-grid" style="margin-bottom:8px">
          <label class="field">并发 Worker 数 (1-64)<input id="set-workers" type="number" min="1" max="64" value="${Number(s.workers || 4)}"></label>
          <label class="field">多任务全局并发上限 (1-64)<input id="set-tlim" type="number" min="1" max="64" value="${Number(s.task_concurrency_limit || 5)}"></label>
        </div>
        <div class="toolbar" style="margin-bottom:10px">
          <input id="set-py" class="field-grow mono" value="${UI.esc(s.python_interpreter || "")}" placeholder="Python 解释器路径 (如 /usr/bin/python3，留空自动选择)">
          <button class="btn sm" id="set-py-detect">自动检测</button>
          <button class="btn sm primary" id="set-runtime-save">保存并发与环境</button>
        </div>
        <div class="setting-list">
          <div class="setting-row">
            <div class="setting-info">
              <div class="setting-title">启用全局多任务并发限流 (task_concurrency_enabled)</div>
              <div class="setting-desc">限制同时运行的渗透任务数量，超额任务自动排队等待空位释放。</div>
            </div>
            ${switchHtml("set-tconc", !!s.task_concurrency_enabled)}
          </div>
          <div class="setting-row">
            <div class="setting-info">
              <div class="setting-title">向 Planner 注入任务范围与约束 (constraints_inject_planner)</div>
              <div class="setting-desc">规划阶段自动提示授权目标范围与禁止测试资产清单。</div>
            </div>
            ${switchHtml("set-cplan", s.constraints_inject_planner !== false)}
          </div>
          <div class="setting-row">
            <div class="setting-info">
              <div class="setting-title">向 Worker 注入任务范围与约束 (constraints_inject_worker)</div>
              <div class="setting-desc">执行阶段将资产约束注入每个 Worker 上下文，降低越界风险。</div>
            </div>
            ${switchHtml("set-cwork", s.constraints_inject_worker !== false)}
          </div>
        </div>
      </div>

      <div class="two-col-eq">
        <div class="card">
          <div class="card-hd">
            <div class="card-title">Web 搜索集成</div>
            <div class="pills">
              ${UI.badge(`Brave: ${s.brave_key_set ? "已配置" : "未配置"}`, s.brave_key_set ? "st-ok" : "st-muted")}
              ${UI.badge(`Tavily: ${s.tavily_key_set ? "已配置" : "未配置"}`, s.tavily_key_set ? "st-ok" : "st-muted")}
            </div>
          </div>
          <div class="setting-list" style="margin-bottom:10px">
            <div class="setting-row">
              <div class="setting-info">
                <div class="setting-title">启用 Web 搜索工具 (web_search_enabled)</div>
                <div class="setting-desc">允许 Agent 查询公开漏洞公告、POC 参考与组件版本号。</div>
              </div>
              ${switchHtml("set-ws-en", !!s.web_search_enabled)}
            </div>
          </div>
          <div class="form-grid" style="margin-bottom:10px">
            <label class="field">搜索引擎后端<select id="set-ws-bk">
              <option value="ddgs" ${!s.web_search_backend || s.web_search_backend === "ddgs" ? "selected" : ""}>ddgs (DuckDuckGo 免 Key)</option>
              <option value="brave" ${s.web_search_backend === "brave" ? "selected" : ""}>brave (Brave Search)</option>
              <option value="tavily" ${s.web_search_backend === "tavily" ? "selected" : ""}>tavily (Tavily AI)</option>
            </select></label>
            <label class="field">搜索专用代理 (可选)<input id="set-ws-proxy" value="${UI.esc(s.web_search_proxy || "")}" placeholder="留空沿用全局出口代理"></label>
            <label class="field">Brave API Key<input id="set-ws-brave" type="password" autocomplete="new-password" placeholder="${s.brave_key_set ? "已配置（留空保留）" : "BSA..."}"></label>
            <label class="field">Tavily API Key<input id="set-ws-tavily" type="password" autocomplete="new-password" placeholder="${s.tavily_key_set ? "已配置（留空保留）" : "tvly-..."}"></label>
          </div>
          <div class="toolbar" style="margin-bottom:0">
            <div class="spacer"></div>
            <button class="btn sm primary" id="set-ws-save">保存搜索设置</button>
          </div>
        </div>

        <div class="card">
          <div class="card-hd"><div class="card-title">全局告警策略与控制台偏好</div></div>
          <div class="setting-list" style="margin-bottom:10px">
            <div class="setting-row">
              <div class="setting-info">
                <div class="setting-title">启用异步告警投递引擎 (notify_enabled)</div>
                <div class="setting-desc">关闭后暂停向外部渠道发送漏洞及任务状态通知。</div>
              </div>
              ${switchHtml("set-nf-en", s.notify_enabled !== false)}
            </div>
          </div>
          <div class="form-grid" style="margin-bottom:10px">
            <label class="field">外部访问基地址 (Public Base URL)<input id="set-nf-base" value="${UI.esc(s.notify_public_base_url || "")}" placeholder="如 https://safeguard.example.com"></label>
            <label class="field">Digest 汇总周期 (分钟)<input id="set-nf-min" type="number" min="1" max="1440" value="${Number(s.notify_digest_interval_min || 15)}"></label>
            <label class="field">对话发送快捷键 (本机)<select id="set-chat-key">
              <option value="enter" ${chatMode === "enter" ? "selected" : ""}>Enter 发送 / Shift+Enter 换行</option>
              <option value="ctrl_enter" ${chatMode === "ctrl_enter" ? "selected" : ""}>Ctrl+Enter (Cmd+Enter) 发送</option>
            </select></label>
          </div>
          <div class="toolbar" style="margin-bottom:0">
            <div class="spacer"></div>
            <button class="btn sm primary" id="set-nf-save">保存告警与偏好</button>
          </div>
        </div>
      </div>`;

    for (const [sel, key, label] of [
      ["#set-tcap", "traffic_capture", "HTTP 流量实时录痕已切换"],
      ["#set-atb", "agent_traffic_binding", "Agent 代理强制绑定已切换"],
      ["#set-tconc", "task_concurrency_enabled", "多任务并发限流已切换"],
      ["#set-cplan", "constraints_inject_planner", "Planner 约束注入已切换"],
      ["#set-cwork", "constraints_inject_worker", "Worker 约束注入已切换"],
      ["#set-ws-en", "web_search_enabled", "Web 搜索开关已更新"],
      ["#set-nf-en", "notify_enabled", "告警投递总开关已更新"],
    ]) {
      bd.querySelector(sel)?.addEventListener("change", async (ev) => {
        const checked = ev.target.checked;
        try {
          await patchSetting({ [key]: checked }, { okMsg: label });
        } catch (e) {
          ev.target.checked = !checked;
          UI.toast(e.message, "err");
        }
      });
    }

    bd.querySelector("#set-gproxy-save")?.addEventListener("click", async () => {
      try {
        await patchSetting(
          { global_proxy: bd.querySelector("#set-gproxy").value.trim() },
          { rerender: true, okMsg: "全局出口代理已保存并热生效" }
        );
      } catch (e) {
        UI.toast(e.message, "err");
      }
    });

    bd.querySelector("#set-gproxy-clear")?.addEventListener("click", async () => {
      try {
        state.proxyTestOut = "";
        await patchSetting({ global_proxy: "" }, { rerender: true, okMsg: "已清空全局代理，切换为直连模式" });
      } catch (e) {
        UI.toast(e.message, "err");
      }
    });

    bd.querySelector("#set-gproxy-test")?.addEventListener("click", async () => {
      const box = bd.querySelector("#set-proxy-res");
      box.classList.remove("hidden");
      box.textContent = "正在探测代理连通性...";
      try {
        const res = await Api.post("/settings/proxy-test", {
          proxy_url: bd.querySelector("#set-gproxy").value.trim(),
          target_url: bd.querySelector("#set-proxy-tgt").value.trim(),
        });
        state.proxyTestOut = JSON.stringify(res, null, 2);
        box.textContent = state.proxyTestOut;
        UI.toast(`探测成功 (${res.latency_ms}ms)`, "ok");
      } catch (e) {
        state.proxyTestOut = JSON.stringify(e.data || { ok: false, error: e.message }, null, 2);
        box.textContent = state.proxyTestOut;
        UI.toast(e.message, "err");
      }
    });

    bd.querySelector("#set-dl-ca")?.addEventListener("click", async () => {
      try {
        await Api.download("/proxy/ca.pem", "safeguard-ca.pem");
        UI.toast("正在下载 MITM 根证书 safeguard-ca.pem", "ok");
      } catch (e) {
        UI.toast(e.message, "err");
      }
    });

    bd.querySelector("#set-py-detect")?.addEventListener("click", async () => {
      try {
        const r = await Api.post("/settings/detect-python", {});
        const inp = bd.querySelector("#set-py");
        if (inp) inp.value = r.python_interpreter || "";
        if (state.settings) state.settings.python_interpreter = r.python_interpreter || "";
        UI.toast(`已检测到解释器: ${r.python_interpreter}`, "ok");
      } catch (e) {
        UI.toast(e.message, "err");
      }
    });

    bd.querySelector("#set-runtime-save")?.addEventListener("click", async () => {
      const workers = Number(bd.querySelector("#set-workers").value || 0);
      const task_concurrency_limit = Number(bd.querySelector("#set-tlim").value || 0);
      const python_interpreter = bd.querySelector("#set-py").value.trim();
      try {
        await patchSetting(
          { workers, task_concurrency_limit, python_interpreter },
          { rerender: true, okMsg: "并发参数与 Python 环境已更新" }
        );
      } catch (e) {
        UI.toast(e.message, "err");
      }
    });

    bd.querySelector("#set-ws-save")?.addEventListener("click", async () => {
      const patch = {
        web_search_backend: bd.querySelector("#set-ws-bk").value,
        web_search_proxy: bd.querySelector("#set-ws-proxy").value.trim(),
      };
      const brave = bd.querySelector("#set-ws-brave").value.trim();
      const tavily = bd.querySelector("#set-ws-tavily").value.trim();
      if (brave) patch.brave_search_api_key = brave;
      if (tavily) patch.tavily_search_api_key = tavily;
      try {
        await patchSetting(patch, { rerender: true, okMsg: "Web 搜索配置已保存" });
      } catch (e) {
        UI.toast(e.message, "err");
      }
    });

    bd.querySelector("#set-nf-save")?.addEventListener("click", async () => {
      const notify_public_base_url = bd.querySelector("#set-nf-base").value.trim();
      const notify_digest_interval_min = Number(bd.querySelector("#set-nf-min").value || 15);
      const sendMode = bd.querySelector("#set-chat-key").value;
      try {
        localStorage.setItem("sg_chat_send_mode", sendMode);
      } catch {
        // ignore storage restrictions
      }
      try {
        await patchSetting(
          { notify_public_base_url, notify_digest_interval_min },
          { rerender: true, okMsg: "告警策略与界面偏好已保存" }
        );
      } catch (e) {
        UI.toast(e.message, "err");
      }
    });
  }

  function renderIntegrations(bd) {
    bd.innerHTML = `
      <div class="two-col-eq">
        <div class="card">
          <div class="card-hd">
            <div class="card-title">MCP 工具服务器 (${state.mcpServers.length})</div>
            <button class="btn sm primary" id="mc-new">${UI.icon("plus", 13)} 添加 MCP</button>
          </div>
          <div class="feed-list">
            ${
              state.mcpServers.length
                ? state.mcpServers
                    .map(
                      (s) => `
                  <div class="feed-item">
                    <div class="feed-item-hd">
                      <div class="feed-item-meta">
                        <strong class="truncate">${UI.esc(s.name)}</strong>
                        ${UI.badge(s.transport, "st-muted mono")}
                        ${s.enabled === false ? UI.badge("停用", "st-muted") : UI.badge("启用", "st-ok")}
                      </div>
                      <div class="row-actions">
                        <button class="btn xs" data-edit-mcp="${s.id}">编辑</button>
                        <button class="btn xs" data-disc-mcp="${s.id}">探测工具</button>
                        <button class="btn xs danger" data-del-mcp="${s.id}">删除</button>
                      </div>
                    </div>
                    <div class="mono muted truncate" title="${UI.esc(s.url)}">${UI.esc(s.url)}</div>
                  </div>`
                    )
                    .join("")
                : `<div class="empty">暂无外部 MCP Server，点击「添加 MCP」接入自定义 HTTP/SSE 工具源</div>`
            }
          </div>
          ${
            state.mcpTools.length
              ? `<div style="margin-top:10px" class="pills">${state.mcpTools.map((t) => UI.badge(`${t.server_name}__${t.name}`, "st-muted mono", `${t.server_name}__${t.name}`)).join("")}</div>`
              : ""
          }
        </div>

        <div class="card">
          <div class="card-hd">
            <div class="card-title">告警通知渠道 (${state.channels.length})</div>
            <button class="btn sm primary" id="ch-new">${UI.icon("plus", 13)} 新建渠道</button>
          </div>
          <div class="feed-list">
            ${
              state.channels.length
                ? state.channels
                    .map(
                      (c) => `
                  <div class="feed-item">
                    <div class="feed-item-hd">
                      <div class="feed-item-meta">
                        <strong class="truncate">${UI.esc(c.name)}</strong>
                        ${UI.badge(c.kind, "st-accent")}
                        ${c.enabled === false ? UI.badge("停用", "st-muted") : UI.badge(c.mode === "digest" ? "汇总" : "实时", "st-ok")}
                        ${UI.badge(`>=${c.min_severity || "medium"}`, "st-muted")}
                      </div>
                      <div class="row-actions">
                        <button class="btn xs" data-edit-ch="${c.id}">编辑</button>
                        <button class="btn xs" data-test-ch="${c.id}">测试</button>
                        <button class="btn xs danger" data-del-ch="${c.id}">删除</button>
                      </div>
                    </div>
                    <div class="mono muted truncate" title="${UI.esc(JSON.stringify(c.config || {}))}">${UI.esc(JSON.stringify(c.config || {}))}</div>
                  </div>`
                    )
                    .join("")
                : `<div class="empty">暂无通知渠道（内置 SSRF 拨号拦截与改址凭据保护）</div>`
            }
          </div>
          ${
            state.deliveries.length
              ? `<div class="card-title" style="margin:12px 0 6px">最近投递记录</div>
                 <div class="feed-list">${state.deliveries
                   .slice(0, 12)
                   .map(
                     (d) => `<div class="feed-item">
                       <div class="feed-item-hd" style="margin:0">
                         <div class="feed-item-meta">
                           ${UI.statusBadge(d.status)}
                           <span class="truncate">${UI.esc(d.channel_name)}</span>
                         </div>
                         ${d.status !== "delivered" ? `<button class="btn xs" data-retry-dlv="${d.id}">重试</button>` : ""}
                       </div>
                       ${d.last_error ? `<div class="muted truncate" style="font-size:11px;margin-top:3px">${UI.esc(d.last_error)}</div>` : ""}
                     </div>`
                   )
                   .join("")}</div>`
              : ""
          }
        </div>
      </div>

      <div class="card" style="margin-top:14px">
        <div class="card-hd">
          <div class="card-title">自定义安全工具 Custom Tools (${state.customTools.length})</div>
          <span class="muted" style="font-size:12px">参数经单引号安全转义并受 Guard + 黑名单双重阻断</span>
        </div>
        <div class="form-grid" style="margin-bottom:10px">
          <input id="ct-key" placeholder="工具标识 (如 httpx_probe)">
          <input id="ct-name" placeholder="展示名称">
          <input id="ct-tpl" placeholder="命令模板，如 echo TARGET={{target}}">
          <input id="ct-desc" placeholder="工具说明 (可选)">
          <button class="btn primary" id="ct-save">保存自定义工具</button>
        </div>
        ${
          state.customTools.length
            ? `<div class="table-wrap"><table class="data-table" style="min-width:720px">
                <colgroup><col style="width:160px"><col style="width:150px"><col><col style="width:76px"><col style="width:128px"></colgroup>
                <thead><tr><th>Key</th><th>名称</th><th>命令模板</th><th>超时</th><th>操作</th></tr></thead>
                <tbody>
                  ${state.customTools
                    .map(
                      (t) => `<tr>
                        <td><span class="cell-clip mono" title="custom__${UI.esc(t.key)}">custom__${UI.esc(t.key)}</span></td>
                        <td><span class="cell-clip" title="${UI.esc(t.name)}">${UI.esc(t.name)}</span></td>
                        <td><span class="cell-clip mono" title="${UI.esc(t.command_template)}">${UI.esc(t.command_template)}</span></td>
                        <td class="tnum">${t.timeout_seconds}s</td>
                        <td><div class="row-actions">
                          <button class="btn xs ok" data-test-ct="${UI.esc(t.key)}">测试</button>
                          <button class="btn xs danger" data-del-ct="${UI.esc(t.key)}">删除</button>
                        </div></td>
                      </tr>`
                    )
                    .join("")}
                </tbody>
              </table></div>`
            : `<div class="empty">暂无自定义工具</div>`
        }
      </div>`;

    bd.querySelector("#ct-save")?.addEventListener("click", async () => {
      const key = bd.querySelector("#ct-key").value.trim();
      const name = bd.querySelector("#ct-name").value.trim() || key;
      const command_template = bd.querySelector("#ct-tpl").value.trim();
      const description = bd.querySelector("#ct-desc").value.trim();
      if (!key || !command_template) return UI.toast("请填写工具标识和命令模板", "err");
      try {
        await Api.post("/tools/custom", { key, name, description, command_template, enabled: true });
        UI.toast("自定义工具已保存并暴露给 Worker", "ok");
        loadTab("integrations");
      } catch (e) {
        UI.toast(e.message, "err");
      }
    });
    bd.querySelectorAll("[data-test-ct]").forEach((b) => {
      b.addEventListener("click", () => {
        const key = b.dataset.testCt;
        UI.openModal({
          title: `测试自定义工具 custom__${key}`,
          bodyHtml: `
            <label class="field">JSON 参数<textarea id="ctt-args">{"target":"example.com"}</textarea></label>
            <pre id="ctt-out" class="codebox hidden" style="margin-top:10px"></pre>
          `,
          actionsHtml: `<button class="btn primary" id="ctt-run">执行演练</button>`,
          onMount: (root) => {
            root.querySelector("#ctt-run")?.addEventListener("click", async () => {
              const out = root.querySelector("#ctt-out");
              out.classList.remove("hidden");
              try {
                const args = JSON.parse(root.querySelector("#ctt-args").value || "{}");
                const r = await Api.post("/tools/custom/test", { key, args });
                out.textContent = JSON.stringify(r, null, 2);
              } catch (e) {
                out.textContent = e.message;
              }
            });
          },
        });
      });
    });
    bd.querySelectorAll("[data-del-ct]").forEach((b) => {
      b.addEventListener("click", async () => {
        try {
          await Api.del(`/tools/custom/${encodeURIComponent(b.dataset.delCt)}`);
          loadTab("integrations");
        } catch (e) {
          UI.toast(e.message, "err");
        }
      });
    });

    bd.querySelector("#mc-new")?.addEventListener("click", () => openMcpModal(null));
    bd.querySelectorAll("[data-edit-mcp]").forEach((b) => {
      b.addEventListener("click", () => {
        const srv = state.mcpServers.find((x) => String(x.id) === String(b.dataset.editMcp));
        if (srv) openMcpModal(srv);
      });
    });
    bd.querySelectorAll("[data-disc-mcp]").forEach((b) => {
      b.addEventListener("click", async () => {
        try {
          const r = await Api.post(`/mcp/servers/${b.dataset.discMcp}/discover`, {});
          UI.toast(`发现 ${r.discovered || 0} 个远端工具`, "ok");
          loadTab("integrations");
        } catch (e) {
          UI.toast(e.message, "err");
        }
      });
    });
    bd.querySelectorAll("[data-del-mcp]").forEach((b) => {
      b.addEventListener("click", async () => {
        try {
          await Api.del(`/mcp/servers/${b.dataset.delMcp}`);
          loadTab("integrations");
        } catch (e) {
          UI.toast(e.message, "err");
        }
      });
    });

    bd.querySelector("#ch-new")?.addEventListener("click", () => openNotifyChannelModal(null));
    bd.querySelectorAll("[data-edit-ch]").forEach((b) => {
      b.addEventListener("click", () => {
        const ch = state.channels.find((x) => String(x.id) === String(b.dataset.editCh));
        if (ch) openNotifyChannelModal(ch);
      });
    });
    bd.querySelectorAll("[data-test-ch]").forEach((b) => {
      b.addEventListener("click", async () => {
        try {
          await Api.post(`/notify/channels/${b.dataset.testCh}/test`, {});
          UI.toast("测试通知发送成功", "ok");
          loadTab("integrations");
        } catch (e) {
          UI.toast(e.message, "err");
        }
      });
    });
    bd.querySelectorAll("[data-del-ch]").forEach((b) => {
      b.addEventListener("click", async () => {
        try {
          await Api.del(`/notify/channels/${b.dataset.delCh}`);
          loadTab("integrations");
        } catch (e) {
          UI.toast(e.message, "err");
        }
      });
    });
    bd.querySelectorAll("[data-retry-dlv]").forEach((b) => {
      b.addEventListener("click", async () => {
        try {
          await Api.post(`/notify/deliveries/${b.dataset.retryDlv}/retry`, {});
          UI.toast("已触发重投递", "ok");
          loadTab("integrations");
        } catch (e) {
          UI.toast(e.message, "err");
        }
      });
    });
  }

  function openAgentPromptModal(agent) {
    UI.openModal({
      title: `编排 Agent 提示词: ${agent.key}`,
      bodyHtml: `
        <div class="muted wrap-any" style="margin-bottom:8px">${UI.esc(agent.title)} · ${UI.esc(agent.default_description)}</div>
        <label class="field">前置系统提示词覆盖 (留空即仅使用内置)<textarea id="ag-sys" style="min-height:110px">${UI.esc(agent.system_prompt || "")}</textarea></label>
        <label class="field" style="margin-top:8px">收尾提示词补充<textarea id="ag-wrap" style="min-height:64px">${UI.esc(agent.wrapup_prompt || "")}</textarea></label>
        <label class="field" style="margin-top:8px">变更备注<input id="ag-note" placeholder="如：强化鉴权旁路测试检查"></label>
        <div class="card" style="margin-top:10px">
          <div class="card-title" style="margin-bottom:6px">历史版本记录</div>
          <div id="ag-vers" class="feed-list" style="max-height:140px"><span class="muted">加载中...</span></div>
        </div>
      `,
      actionsHtml: `<button class="btn danger" id="ag-reset">恢复内置默认</button><button class="btn primary" id="ag-save">保存新版本</button>`,
      onMount: async (root) => {
        try {
          const vRes = await Api.get(`/agents/${agent.key}/versions`);
          const vs = (vRes && vRes.items) || [];
          root.querySelector("#ag-vers").innerHTML = vs.length
            ? vs.map((v) => `<div class="feed-item"><span class="muted tnum">${UI.fmtTime(v.created_at)}</span> · <strong>${UI.esc(v.note || "(无备注)")}</strong></div>`).join("")
            : `<span class="muted">暂无历史修改记录</span>`;
        } catch {
          // ignore
        }
        root.querySelector("#ag-save")?.addEventListener("click", async () => {
          try {
            await Api.put(`/agents/${agent.key}/prompt`, {
              system_prompt: root.querySelector("#ag-sys").value,
              wrapup_prompt: root.querySelector("#ag-wrap").value,
              note: root.querySelector("#ag-note").value.trim(),
            });
            UI.closeOverlay();
            UI.toast("Agent 提示词版本已保存", "ok");
            loadTab("system");
          } catch (e) {
            UI.toast(e.message, "err");
          }
        });
        root.querySelector("#ag-reset")?.addEventListener("click", async () => {
          try {
            await Api.post(`/agents/${agent.key}/prompt/reset`, {});
            UI.closeOverlay();
            UI.toast("已恢复默认提示词", "ok");
            loadTab("system");
          } catch (e) {
            UI.toast(e.message, "err");
          }
        });
      },
    });
  }

  async function openSkillEditorModal(skillName) {
    let activeFile = "SKILL.md";
    UI.openModal({
      title: `技能在线编辑器: ${skillName}`,
      bodyHtml: UI.skeleton(4),
      onMount: async (root) => {
        const draw = async () => {
          const fRes = await Api.get(`/skills/${encodeURIComponent(skillName)}/files`);
          const files = (fRes && fRes.files) || [];
          if (!files.includes(activeFile) && files.length) activeFile = files[0];
          let content = "";
          if (activeFile) {
            try {
              const g = await Api.get(`/skills/${encodeURIComponent(skillName)}/files/${activeFile}`);
              content = g.content || "";
            } catch {
              content = "";
            }
          }
          const bd = root.querySelector("#sg-overlay-body");
          if (!bd) return;
          bd.innerHTML = `
            <div class="toolbar">
              <select id="sk-file-sel" class="field-grow">
                ${files.map((f) => `<option value="${UI.esc(f)}" ${f === activeFile ? "selected" : ""}>${UI.esc(UI.clip(f, 36))}</option>`).join("")}
              </select>
              <button class="btn sm" id="sk-new-file">+ 新建子文件</button>
              <button class="btn sm danger" id="sk-del-dir">删除此技能</button>
            </div>
            <textarea id="sk-file-body" style="min-height:220px">${UI.esc(content)}</textarea>
            <div class="toolbar" style="margin-top:8px;margin-bottom:0">
              <div class="spacer"></div>
              <button class="btn sm primary" id="sk-save-file">保存当前文件</button>
            </div>`;

          bd.querySelector("#sk-file-sel")?.addEventListener("change", (ev) => {
            activeFile = ev.target.value;
            draw();
          });
          bd.querySelector("#sk-save-file")?.addEventListener("click", async () => {
            try {
              await Api.put(`/skills/${encodeURIComponent(skillName)}/files/${activeFile}`, {
                content: bd.querySelector("#sk-file-body").value,
              });
              UI.toast("技能文件已保存", "ok");
              Api.invalidate("skills");
            } catch (e) {
              UI.toast(e.message, "err");
            }
          });
          bd.querySelector("#sk-new-file")?.addEventListener("click", async () => {
            const rel = window.prompt("新文件相对路径 (如 refs/checklist.md)", "refs/checklist.md");
            if (!rel || !rel.trim()) return;
            try {
              await Api.put(`/skills/${encodeURIComponent(skillName)}/files/${rel.trim()}`, {
                content: "# Notes\n",
              });
              activeFile = rel.trim();
              await draw();
            } catch (e) {
              UI.toast(e.message, "err");
            }
          });
          bd.querySelector("#sk-del-dir")?.addEventListener("click", async () => {
            if (!window.confirm(`确认删除技能 '${skillName}'？`)) return;
            try {
              await Api.del(`/skills/${encodeURIComponent(skillName)}`);
              UI.closeOverlay();
              Api.invalidate("skills");
              UI.toast("技能已删除", "ok");
              loadTab("system");
            } catch (e) {
              UI.toast(e.message, "err");
            }
          });
        };
        await draw();
      },
    });
  }

  function renderSystem(bd) {
    const st = (state.metrics && state.metrics.storage) || {};
    const sb = (state.metrics && state.metrics.sandbox) || {};
    const sbMode = sb.cgroup_v2_active ? "cgroup v2 内核强隔离" : "PGID + /proc 回收";
    bd.innerHTML = `
      <div class="card" style="margin-bottom:14px">
        <div class="card-hd"><div class="card-title">Agent 提示词工程与版本管理 (${state.agents.length})</div></div>
        <div class="table-wrap"><table class="data-table" style="min-width:620px">
          <colgroup><col style="width:100px"><col><col style="width:94px"><col style="width:118px"><col style="width:98px"></colgroup>
          <thead><tr><th>Key</th><th>角色与职责</th><th>覆盖状态</th><th>更新时间</th><th>操作</th></tr></thead>
          <tbody>
            ${state.agents
              .map(
                (a) => `<tr>
                  <td class="mono">${UI.esc(a.key)}</td>
                  <td>
                    <div class="truncate" style="font-weight:600" title="${UI.esc(a.title)}">${UI.esc(a.title)}</div>
                    <div class="muted truncate" style="font-size:11.5px" title="${UI.esc(a.default_description)}">${UI.esc(a.default_description)}</div>
                  </td>
                  <td>${a.has_override ? UI.badge("已自定义", "st-warn") : UI.badge("默认内置", "st-muted")}</td>
                  <td class="muted tnum nowrap">${UI.fmtTime(a.updated_at)}</td>
                  <td><div class="row-actions"><button class="btn xs primary" data-edit-ag="${UI.esc(a.key)}">编辑 / 版本</button></div></td>
                </tr>`
              )
              .join("")}
          </tbody>
        </table></div>
      </div>

      <div class="two-col-eq" style="margin-bottom:14px">
        <div class="card">
          <div class="card-hd">
            <div class="card-title">专家技能库编辑器 (${state.skills.length})</div>
            <button class="btn sm primary" id="sk-create-btn">${UI.icon("plus", 13)} 新建技能</button>
          </div>
          ${
            state.missingSkills.length
              ? `<div class="banner warn" style="margin-bottom:8px;padding:7px 10px">
                  <div style="font-size:12px">缺失技能命中 Top: ${state.missingSkills.slice(0, 5).map((m) => `<code class="mono">${UI.esc(m.name)}(${m.hit_count})</code>`).join(" ")}</div>
                </div>`
              : ""
          }
          <div class="feed-list" style="max-height:360px">
            ${
              state.skills.length
                ? state.skills
                    .map(
                      (s) => `
                  <div class="feed-item">
                    <div class="feed-item-hd">
                      <div class="feed-item-meta">
                        <strong class="mono truncate">${UI.esc(s.name)}</strong>
                      </div>
                      <button class="btn xs" data-edit-sk="${UI.esc(s.name)}">编辑文件</button>
                    </div>
                    <div class="muted truncate" title="${UI.esc(s.description || s.path)}">${UI.esc(s.description || s.path)}</div>
                  </div>`
                    )
                    .join("")
                : `<div class="empty">未检测到技能目录</div>`
            }
          </div>
        </div>

        <div class="card">
          <div class="card-hd"><div class="card-title">存储引擎与账号安全</div></div>
          <div class="feed-list" style="margin-bottom:14px">
            <div class="feed-item tnum">SQLite DB: <strong>${UI.fmtBytes(st.db_bytes)}</strong> · WAL: <strong>${UI.fmtBytes(st.wal_bytes)}</strong></div>
            <div class="feed-item tnum">Zstd BlobStore: <strong>${st.blob_objects || 0}</strong> 对象 (${UI.fmtBytes(st.blob_bytes)}) · FTS5: <strong>${st.fts_enabled ? "已开启" : "未开启"}</strong></div>
            <div class="feed-item tnum">进程 RSS 内存: <strong>${UI.fmtBytes(state.metrics && state.metrics.rss_bytes)}</strong></div>
            <div class="feed-item tnum">进程沙箱: <strong>${sbMode}</strong> · 活跃命令/Shell <strong>${sb.active_execs || 0}/${sb.active_shells || 0}</strong> · 已回收 <strong>${sb.total_reaped || 0}</strong> · 截杀脱管 <strong>${sb.total_escaped_killed || 0}</strong></div>
          </div>

          <div class="card-title" style="margin-bottom:8px">修改控制台账号与密码 (Argon2id)</div>
          <div class="form-grid">
            <input id="pw-user" autocomplete="username" placeholder="新用户名 (可选，留空不变)">
            <input id="pw-old" type="password" autocomplete="current-password" placeholder="当前密码">
            <input id="pw-new" type="password" autocomplete="new-password" placeholder="新密码 (至少8位，留空不变)">
          </div>
          <div class="toolbar" style="margin-top:10px;margin-bottom:0">
            <button class="btn primary sm" id="pw-save">更新账号凭据</button>
            <div class="spacer"></div>
            <button class="btn danger sm" id="sys-logout">退出登录</button>
          </div>
        </div>
      </div>

      <div class="two-col-eq">
        <div class="card">
          <div class="card-hd">
            <div class="card-title">跨任务工具调用审计 (${state.commands.length})</div>
          </div>
          ${
            state.toolStats.length
              ? `<div class="pills" style="margin-bottom:8px">${state.toolStats.slice(0, 8).map((ts) => UI.badge(`${ts.tool} (${ts.total_calls}/${ts.error_calls}err)`, "st-muted mono", `${ts.tool}: ${ts.total_calls} calls, ${ts.error_calls} errors`)).join("")}</div>`
              : ""
          }
          ${
            state.commands.length
              ? `<div class="table-wrap" style="max-height:280px"><table class="data-table" style="min-width:540px">
                  <colgroup><col style="width:62px"><col style="width:110px"><col style="width:110px"><col></colgroup>
                  <thead><tr><th>任务</th><th>Worker</th><th>工具</th><th>摘要</th></tr></thead>
                  <tbody>${state.commands
                    .slice(0, 40)
                    .map(
                      (c) => `<tr>
                        <td class="mono tnum">#${c.task_id}</td>
                        <td><span class="cell-clip mono" title="${UI.esc(c.worker)}">${UI.esc(c.worker)}</span></td>
                        <td><span class="cell-clip mono" title="${UI.esc(c.tool)}">${UI.esc(c.tool)}</span></td>
                        <td><span class="cell-clip" title="${UI.esc(c.summary)}">${UI.esc(c.summary)}</span></td>
                      </tr>`
                    )
                    .join("")}</tbody>
                </table></div>`
              : `<div class="empty">暂无工具执行审计记录</div>`
          }
        </div>

        <div class="card">
          <div class="card-hd">
            <div class="card-title">实时服务运行日志 (${state.logs.length})</div>
            <div class="pills">
              <button class="btn sm ${state.logStreamOn ? "ok" : ""}" id="log-tog-sse">${state.logStreamOn ? "实时推送中" : "开启 SSE 流"}</button>
              <button class="btn sm" id="log-ref">刷新</button>
            </div>
          </div>
          <div class="feed-list" id="sys-logs-list" style="max-height:280px">
            ${renderServerLogsHtml(state.logs)}
          </div>
        </div>
      </div>`;

    bd.querySelectorAll("[data-edit-ag]").forEach((b) => {
      b.addEventListener("click", () => {
        const ag = state.agents.find((x) => x.key === b.dataset.editAg);
        if (ag) openAgentPromptModal(ag);
      });
    });

    bd.querySelector("#sk-create-btn")?.addEventListener("click", () => {
      UI.openModal({
        title: "新建专家技能",
        bodyHtml: `
          <label class="field">技能标识 ([a-zA-Z0-9_-])<input id="skn-name" placeholder="如 jwt-audit"></label>
          <label class="field" style="margin-top:8px">SKILL.md 初始内容<textarea id="skn-body" style="min-height:150px">---
name: jwt-audit
description: JWT signing and claim bypass checks
---
# Check steps
</textarea></label>
        `,
        actionsHtml: `<button class="btn primary" id="skn-save">创建</button>`,
        onMount: (root) => {
          root.querySelector("#skn-save")?.addEventListener("click", async () => {
            const name = root.querySelector("#skn-name").value.trim();
            const content = root.querySelector("#skn-body").value;
            if (!name) return UI.toast("请填写技能标识", "err");
            try {
              await Api.post("/skills", { name, content });
              UI.closeOverlay();
              Api.invalidate("skills");
              UI.toast("技能已创建", "ok");
              loadTab("system");
            } catch (e) {
              UI.toast(e.message, "err");
            }
          });
        },
      });
    });

    bd.querySelectorAll("[data-edit-sk]").forEach((b) => {
      b.addEventListener("click", () => openSkillEditorModal(b.dataset.editSk));
    });

    bd.querySelector("#log-ref")?.addEventListener("click", async () => {
      try {
        const r = await Api.get("/logs?limit=120");
        state.logs = (r && r.items) || [];
        const box = bd.querySelector("#sys-logs-list");
        if (box) box.innerHTML = renderServerLogsHtml(state.logs);
      } catch (e) {
        UI.toast(e.message, "err");
      }
    });

    bd.querySelector("#log-tog-sse")?.addEventListener("click", () => {
      if (state.logStreamOn) {
        stopLogStream();
        renderActiveTabBody();
        return;
      }
      const tok = Api.getToken();
      if (!tok) return;
      logEs = new EventSource(`/api/v1/logs/stream?token=${encodeURIComponent(tok)}`);
      state.logStreamOn = true;
      logEs.onmessage = (ev) => {
        try {
          const item = JSON.parse(ev.data);
          state.logs.unshift(item);
          if (state.logs.length > 200) state.logs.length = 200;
          if (!logRaf) {
            logRaf = requestAnimationFrame(() => {
              logRaf = 0;
              const box = document.getElementById("sys-logs-list");
              if (box) box.innerHTML = renderServerLogsHtml(state.logs);
            });
          }
        } catch {
          // ignore
        }
      };
      logEs.onerror = () => {
        stopLogStream();
      };
      renderActiveTabBody();
    });

    bd.querySelector("#pw-save")?.addEventListener("click", async () => {
      const old_password = bd.querySelector("#pw-old").value;
      const new_password = bd.querySelector("#pw-new").value;
      const new_username = bd.querySelector("#pw-user")?.value.trim() || "";
      const body = { old_password, new_password };
      if (new_username) body.new_username = new_username;
      try {
        await Api.post("/auth/change-password", body);
        UI.toast("账号凭据已更新，请牢记新凭据", "ok");
        if (bd.querySelector("#pw-user")) bd.querySelector("#pw-user").value = "";
        bd.querySelector("#pw-old").value = "";
        bd.querySelector("#pw-new").value = "";
      } catch (e) {
        UI.toast(e.message, "err");
      }
    });

    bd.querySelector("#sys-logout")?.addEventListener("click", () => {
      Api.clearToken();
      Api.sse.close();
      window.location.reload();
    });
  }

  function renderServerLogsHtml(items) {
    if (!items.length) return `<div class="empty">暂无运行日志</div>`;
    return items
      .slice(0, 80)
      .map(
        (l) => `<div class="feed-item">
          <div class="feed-item-hd">
            <div class="feed-item-meta">
              ${UI.badge(l.level, l.level === "warn" || l.level === "error" ? "st-warn mono" : "st-muted mono")}
              <span class="mono muted truncate" title="${UI.esc(l.target)}">${UI.esc(l.target)}</span>
            </div>
            <span class="muted tnum nowrap" style="font-size:11.5px">${UI.fmtTime(l.ts)}</span>
          </div>
          <div class="wrap-any">${UI.esc(l.message)}</div>
        </div>`
      )
      .join("");
  }

  async function loadTab(tab = state.tab) {
    if (!currentRoot) return;
    try {
      if (tab === "approvals") {
        const [ap, ru, jd, bl] = await Promise.all([
          Api.get("/guard/approvals?limit=80", { abortKey: "pl_ap" }),
          Api.get("/guard/rules", { abortKey: "pl_ru" }),
          Api.get("/guard/judge", { abortKey: "pl_jd" }),
          Api.get("/asset-blacklist", { abortKey: "pl_bl" }),
        ]);
        state.approvals = (ap && ap.items) || [];
        state.rules = (ru && ru.items) || [];
        state.judge = jd || state.judge;
        state.blacklist = (bl && bl.items) || [];
        if (typeof App !== "undefined" && App.refreshPendingCount) App.refreshPendingCount();
      } else if (tab === "llm") {
        const [lm, rec, dayTok, modTok, bud, st] = await Promise.all([
          Api.get("/llm/profiles", { abortKey: "pl_lm" }),
          Api.get("/llm/records?limit=50", { abortKey: "pl_rec" }),
          Api.get("/tokens/daily?days=14", { abortKey: "pl_dt" }),
          Api.get("/tokens/by-model", { abortKey: "pl_mtk" }),
          Api.get("/tokens/budget", { abortKey: "pl_bud" }),
          Api.get("/settings", { abortKey: "pl_set" }),
        ]);
        state.llmProfiles = (lm && lm.items) || [];
        state.llmHealth = (lm && lm.health) || [];
        state.globalErrorRules = (lm && lm.global_error_rules) || [];
        state.llmRecords = (rec && rec.items) || [];
        state.dailyTokens = (dayTok && dayTok.items) || [];
        state.modelTokens = (modTok && modTok.items) || [];
        state.tokenBudget = bud || state.tokenBudget;
        state.settings = st || state.settings;
      } else if (tab === "settings") {
        const st = await Api.get("/settings", { abortKey: "pl_set" });
        state.settings = st || {};
      } else if (tab === "integrations") {
        const [mc, mt, ct, ch, dl] = await Promise.all([
          Api.get("/mcp/servers", { abortKey: "pl_mc" }),
          Api.get("/mcp/tools", { abortKey: "pl_mt" }),
          Api.get("/tools/custom", { abortKey: "pl_ct" }),
          Api.get("/notify/channels", { abortKey: "pl_ch" }),
          Api.get("/notify/deliveries?limit=30", { abortKey: "pl_dl" }),
        ]);
        state.mcpServers = (mc && mc.items) || [];
        state.mcpTools = (mt && mt.items) || [];
        state.customTools = (ct && ct.items) || [];
        state.channels = (ch && ch.items) || [];
        state.deliveries = (dl && dl.items) || [];
      } else {
        const [sk, missSk, ag, cmd, cmdSt, lg, mx] = await Promise.all([
          Api.swr("skills", () => Api.get("/skills"), 20000),
          Api.get("/skills/missing", { abortKey: "pl_msk" }),
          Api.get("/agents", { abortKey: "pl_ag" }),
          Api.get("/commands?limit=50", { abortKey: "pl_cmd" }),
          Api.get("/commands/stats", { abortKey: "pl_cmds" }),
          Api.get("/logs?limit=120", { abortKey: "pl_lg" }),
          Api.get("/metrics", { abortKey: "pl_mx" }),
        ]);
        state.skills = (sk && sk.items) || [];
        state.missingSkills = (missSk && missSk.items) || [];
        state.agents = (ag && ag.items) || [];
        state.commands = (cmd && cmd.items) || [];
        state.toolStats = (cmdSt && cmdSt.items) || [];
        state.logs = (lg && lg.items) || [];
        state.metrics = mx;
      }

      if (tab === state.tab) {
        const pendCnt = state.approvals.filter((a) => a.status === "pending").length;
        const apTabBtn = currentRoot?.querySelector('[data-ptab="approvals"]');
        if (apTabBtn && tab === "approvals") {
          apTabBtn.textContent = `审批与风控${pendCnt ? ` (${pendCnt})` : ""}`;
        }
        renderActiveTabBody();
      }
    } catch (e) {
      if (e.name !== "AbortError") UI.toast(e.message, "err");
    }
  }

  function mount(root, params) {
    currentRoot = root;
    const reqTab = params && params.get("tab");
    if (reqTab && VALID_TABS.includes(reqTab)) {
      state.tab = reqTab;
    }
    renderTabsShell();
    loadTab(state.tab);
    return () => {
      stopLogStream();
      currentRoot = null;
    };
  }

  return { mount, openNewRuleModal, openNewLlmModal, refresh: () => loadTab(state.tab) };
})();
