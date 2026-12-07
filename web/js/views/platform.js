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
  };

  let currentRoot = null;
  let logEs = null;

  function stopLogStream() {
    if (logEs) {
      logEs.close();
      logEs = null;
    }
    state.logStreamOn = false;
  }

  function openNewRuleModal() {
    UI.openModal({
      title: "新增全局 Guard 风控规则",
      bodyHtml: `
        <div class="form-grid">
          <label class="field">规则名称<input id="gr-name" placeholder="如：禁止生产删库"></label>
          <label class="field">优先级 (高先匹配)<input id="gr-pri" type="number" value="100"></label>
          <label class="field">匹配字段<select id="gr-target"><option value="tool_input">tool_input</option><option value="tool_name">tool_name</option></select></label>
          <label class="field">匹配模式<select id="gr-type"><option value="regex">regex</option><option value="string">string</option></select></label>
          <label class="field">处置动作<select id="gr-act"><option value="deny">deny (阻断)</option><option value="ask">ask (人工审批)</option><option value="allow">allow (放行)</option></select></label>
        </div>
        <label class="field" style="margin-top:10px">匹配表达式<input id="gr-pat" placeholder="如 (?i)drop\s+table"></label>
        <label class="field" style="margin-top:10px">拦截提示信息<input id="gr-msg" placeholder="命中风控规则"></label>
      `,
      actionsHtml: `<button class="btn" id="gr-cancel">取消</button><button class="btn primary" id="gr-save">保存规则</button>`,
      onMount: (root) => {
        root.querySelector("#gr-cancel")?.addEventListener("click", UI.closeOverlay);
        root.querySelector("#gr-save")?.addEventListener("click", async () => {
          const body = {
            name: root.querySelector("#gr-name").value.trim(),
            priority: Number(root.querySelector("#gr-pri").value || 0),
            match_target: root.querySelector("#gr-target").value,
            match_type: root.querySelector("#gr-type").value,
            action: root.querySelector("#gr-act").value,
            pattern: root.querySelector("#gr-pat").value.trim(),
            message: root.querySelector("#gr-msg").value.trim(),
          };
          if (!body.name || !body.pattern) return UI.toast("请填写名称和表达式", "err");
          try {
            await Api.post("/guard/rules", body);
            UI.closeOverlay();
            UI.toast("Guard 规则已创建并编译热加载", "ok");
            load();
          } catch (e) {
            UI.toast(e.message, "err");
          }
        });
      },
    });
  }

  function openNewLlmModal() {
    UI.openModal({
      title: "添加 / 更新 LLM 模型配置",
      bodyHtml: `
        <div class="form-grid">
          <label class="field">配置名称<input id="lm-name" placeholder="如 primary-gpt"></label>
          <label class="field">协议格式<select id="lm-fmt"><option value="openai">openai</option><option value="anthropic">anthropic</option><option value="openai-responses">openai-responses</option></select></label>
          <label class="field">Model<input id="lm-model" placeholder="如 gpt-4o / claude-sonnet-4-20250514"></label>
          <label class="field">优先级<input id="lm-pri" type="number" value="100"></label>
        </div>
        <label class="field" style="margin-top:10px">Base URL<input id="lm-url" placeholder="如 https://api.openai.com/v1"></label>
        <label class="field" style="margin-top:10px">API Key<input id="lm-key" type="password" placeholder="sk-..."></label>
        <div class="toolbar" style="margin-top:10px">
          <button class="btn sm" id="lm-fetch-models">拉取远程模型</button>
          <select id="lm-model-pick" class="field-grow hidden"></select>
        </div>
        <div class="toolbar" style="margin-top:6px;margin-bottom:0">
          <label class="check-row"><input type="checkbox" id="lm-def" checked> 设为默认</label>
          <label class="check-row"><input type="checkbox" id="lm-stream" checked> 启用流式</label>
        </div>
      `,
      actionsHtml: `<button class="btn" id="lm-cancel">取消</button><button class="btn primary" id="lm-save">保存配置</button>`,
      onMount: (root) => {
        root.querySelector("#lm-cancel")?.addEventListener("click", UI.closeOverlay);
        root.querySelector("#lm-fetch-models")?.addEventListener("click", async () => {
          try {
            const res = await Api.post("/llm/models", {
              format: root.querySelector("#lm-fmt").value,
              base_url: root.querySelector("#lm-url").value.trim(),
              api_key: root.querySelector("#lm-key").value.trim(),
            });
            const models = (res && res.models) || [];
            const sel = root.querySelector("#lm-model-pick");
            sel.classList.remove("hidden");
            sel.innerHTML = models.length
              ? `<option value="">-- 选择已拉取模型 (${models.length}) --</option>` +
                models.map((m) => `<option value="${UI.esc(m)}">${UI.esc(m)}</option>`).join("")
              : `<option value="">未返回模型</option>`;
            sel.onchange = () => {
              if (sel.value) root.querySelector("#lm-model").value = sel.value;
            };
          } catch (e) {
            UI.toast(e.message, "err");
          }
        });
        root.querySelector("#lm-save")?.addEventListener("click", async () => {
          const body = {
            name: root.querySelector("#lm-name").value.trim(),
            format: root.querySelector("#lm-fmt").value,
            model: root.querySelector("#lm-model").value.trim(),
            priority: Number(root.querySelector("#lm-pri").value || 0),
            base_url: root.querySelector("#lm-url").value.trim(),
            api_key: root.querySelector("#lm-key").value.trim(),
            is_default: root.querySelector("#lm-def").checked,
            streaming: root.querySelector("#lm-stream").checked,
          };
          if (!body.name || !body.model) return UI.toast("请填写配置名称和 Model", "err");
          try {
            await Api.post("/llm/profiles", body);
            UI.closeOverlay();
            UI.toast("LLM 配置已保存并重编译故障转移池", "ok");
            load();
          } catch (e) {
            UI.toast(e.message, "err");
          }
        });
      },
    });
  }

  function render() {
    if (!currentRoot) return;
    currentRoot.innerHTML = `
      <div class="toolbar">
        <div class="seg">
          ${[
            ["approvals", `审批与风控 (${state.approvals.filter((a) => a.status === "pending").length})`],
            ["llm", `模型池与容灾 (${state.llmProfiles.length})`],
            ["integrations", "集成与告警"],
            ["system", "技能与系统安全"],
          ]
            .map(([k, lbl]) => `<button class="${state.tab === k ? "active" : ""}" data-ptab="${k}">${lbl}</button>`)
            .join("")}
        </div>
      </div>
      <div id="pl-body"></div>`;

    const bd = currentRoot.querySelector("#pl-body");
    if (state.tab === "approvals") renderApprovals(bd);
    else if (state.tab === "llm") renderLlm(bd);
    else if (state.tab === "integrations") renderIntegrations(bd);
    else renderSystem(bd);

    currentRoot.querySelectorAll("[data-ptab]").forEach((btn) => {
      btn.addEventListener("click", () => {
        state.tab = btn.dataset.ptab;
        render();
      });
    });
  }

  function renderApprovals(bd) {
    bd.innerHTML = `
      <div class="card" style="margin-bottom:14px">
        <div class="card-hd">
          <div class="card-title">人工审批队列 (${state.approvals.length})</div>
          <div class="pills">
            <span class="badge ${state.judge.enabled ? "st-ok" : "st-muted"}">LLM 兜底审批: ${state.judge.enabled ? "开启" : "关闭"}</span>
            <span class="muted tnum" style="font-size:12px">调用 ${state.judge.calls || 0} 次 · ${(state.judge.input_tokens || 0) + (state.judge.output_tokens || 0)} tok</span>
            <button class="btn sm ${state.judge.enabled ? "" : "primary"}" id="gd-toggle-judge">${state.judge.enabled ? "关闭兜底" : "开启兜底"}</button>
          </div>
        </div>
        ${
          state.approvals.length
            ? `<div class="table-wrap"><table>
                <thead><tr><th>ID</th><th>来源</th><th>Agent</th><th>工具</th><th>参数摘要 / 原因</th><th>状态</th><th>操作</th></tr></thead>
                <tbody>
                  ${state.approvals
                    .map(
                      (a) => `<tr>
                        <td class="mono tnum">#${a.id}</td>
                        <td><span class="badge st-muted">${UI.esc(a.decision_source)}</span></td>
                        <td class="mono">${UI.esc(a.agent_name)}</td>
                        <td class="mono">${UI.esc(a.tool_name)}</td>
                        <td class="mono" style="max-width:300px;word-break:break-all">${UI.esc(a.reason)} · ${UI.esc(JSON.stringify(a.tool_input || {}))}</td>
                        <td>${UI.statusBadge(a.status)}</td>
                        <td>${
                          a.status === "pending"
                            ? `<button class="btn sm ok" data-dec="${a.id}" data-ok="1">放行</button> <button class="btn sm danger" data-dec="${a.id}" data-ok="0">拒绝</button>`
                            : "-"
                        }</td>
                      </tr>`
                    )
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
          <button class="btn sm primary" id="gd-new-rule">+ 新增规则</button>
        </div>
        <div class="table-wrap"><table>
          <thead><tr><th>ID</th><th>优先级</th><th>名称</th><th>模式</th><th>动作</th><th>启用</th><th>操作</th></tr></thead>
          <tbody>
            ${state.rules
              .map(
                (r) => `<tr>
                  <td class="mono tnum">#${r.id}</td>
                  <td class="tnum">${r.priority}</td>
                  <td>${UI.esc(r.name)}</td>
                  <td class="mono" style="max-width:280px;word-break:break-all">${UI.esc(r.match_target)}:${UI.esc(r.match_type)} → ${UI.esc(r.pattern)}</td>
                  <td>${UI.statusBadge(r.action)}</td>
                  <td><button class="btn sm ${r.enabled ? "ok" : ""}" data-tog-r="${r.id}" data-en="${r.enabled ? 0 : 1}">${r.enabled ? "已启用" : "已停用"}</button></td>
                  <td><button class="btn sm danger" data-del-r="${r.id}">删除</button></td>
                </tr>`
              )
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
            ? `<div class="table-wrap"><table>
                <thead><tr><th>ID</th><th>名称</th><th>类型</th><th>模式</th><th>理由</th><th>状态</th><th>操作</th></tr></thead>
                <tbody>
                  ${state.blacklist
                    .map(
                      (b) => `<tr>
                        <td class="mono tnum">#${b.id}</td>
                        <td>${UI.esc(b.name)}</td>
                        <td><span class="badge st-muted mono">${UI.esc(b.kind)}</span></td>
                        <td class="mono">${UI.esc(b.pattern)}</td>
                        <td class="muted">${UI.esc(b.reason || "-")}</td>
                        <td><button class="btn sm ${b.enabled ? "ok" : ""}" data-tog-bl="${b.id}" data-en="${b.enabled ? 0 : 1}">${b.enabled ? "已启用" : "已停用"}</button></td>
                        <td><button class="btn sm danger" data-del-bl="${b.id}">删除</button></td>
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
        load();
      } catch (e) {
        UI.toast(e.message, "err");
      }
    });
    bd.querySelectorAll("[data-dec]").forEach((b) => {
      b.addEventListener("click", async () => {
        try {
          await Api.post(`/guard/approvals/${b.dataset.dec}/decide`, { allow: b.dataset.ok === "1" });
          UI.toast("审批裁决已提交", "ok");
          load();
        } catch (e) {
          UI.toast(e.message, "err");
        }
      });
    });
    bd.querySelectorAll("[data-tog-r]").forEach((b) => {
      b.addEventListener("click", async () => {
        try {
          await Api.post(`/guard/rules/${b.dataset.togR}/toggle`, { enabled: b.dataset.en === "1" });
          load();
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
          load();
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
        load();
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
          load();
        } catch (e) {
          UI.toast(e.message, "err");
        }
      });
    });
    bd.querySelectorAll("[data-del-bl]").forEach((b) => {
      b.addEventListener("click", async () => {
        try {
          await Api.del(`/asset-blacklist/${b.dataset.delBl}`);
          load();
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
    bd.innerHTML = `
      <div class="card" style="margin-bottom:14px">
        <div class="card-hd">
          <div class="card-title">模型配置与阶梯熔断状态</div>
          <div class="pills">
            <button class="btn sm" id="lm-reset-h">重置全部熔断器</button>
            <button class="btn sm primary" id="lm-new">+ 添加模型</button>
          </div>
        </div>
        ${
          state.llmProfiles.length
            ? `<div class="table-wrap"><table>
                <thead><tr><th>ID</th><th>名称</th><th>格式 / Model</th><th>Base URL</th><th>熔断健康度</th><th>操作</th></tr></thead>
                <tbody>
                  ${state.llmProfiles
                    .map((p) => {
                      const h = hMap.get(p.id);
                      const tripped = h && h.open_until > Math.floor(Date.now() / 1000);
                      return `<tr>
                        <td class="mono tnum">#${p.id}</td>
                        <td><strong>${UI.esc(p.name)}</strong> ${p.is_default ? `<span class="badge st-ok">默认</span>` : ""}</td>
                        <td class="mono">${UI.esc(p.format)} · ${UI.esc(p.model)}</td>
                        <td class="mono muted">${UI.esc(p.base_url || "-")}</td>
                        <td>${
                          tripped
                            ? `<span class="badge st-danger">熔断中 (fails=${h.fails})</span>`
                            : h && h.fails
                            ? `<span class="badge st-warn">失败 ${h.fails} 次</span>`
                            : `<span class="badge st-ok">健康</span>`
                        }</td>
                        <td>
                          <button class="btn sm" data-test-lm="${p.id}">连通测试</button>
                          ${p.is_default ? "" : `<button class="btn sm primary" data-act-lm="${p.id}">设为默认</button> `}
                          <button class="btn sm danger" data-del-lm="${p.id}">删除</button>
                        </td>
                      </tr>`;
                    })
                    .join("")}
                </tbody>
              </table></div>`
            : `<div class="empty">尚未配置模型。点击「+ 添加模型」接入 OpenAI / Anthropic / Responses 端点。</div>`
        }
      </div>

      <div class="card" style="margin-bottom:14px">
        <div class="card-hd"><div class="card-title">全局状态码重试/熔断策略 (如 413 强制 reject)</div></div>
        <textarea id="lm-err-json" style="min-height:110px">${UI.esc(JSON.stringify(state.globalErrorRules || [], null, 2))}</textarea>
        <div class="toolbar" style="margin-top:8px;margin-bottom:0">
          <div class="spacer"></div>
          <button class="btn sm primary" id="lm-save-erules">保存策略</button>
        </div>
      </div>

      <div class="card" style="margin-bottom:14px">
        <div class="card-hd">
          <div class="card-title">Token 预算管控与消耗分析</div>
          <span class="badge st-accent tnum">今日已用: ${UI.fmtNum((state.tokenBudget && state.tokenBudget.today_total) || 0)} tokens</span>
        </div>
        <div class="toolbar">
          <label class="field-sm" style="display:flex;flex-direction:row;align-items:center;gap:6px">
            <span class="muted">全局日预算(0=不限)</span>
          </label>
          <input id="tb-limit" type="number" min="0" value="${Number((state.tokenBudget && state.tokenBudget.daily_token_budget) || 0)}" style="width:140px">
          <button class="btn sm primary" id="tb-save">保存预算</button>
        </div>
        <div class="two-col">
          <div>
            <div class="muted" style="font-size:12px;margin-bottom:6px">按日消耗 (近14日)</div>
            ${
              state.dailyTokens.length
                ? `<div class="table-wrap"><table><thead><tr><th>日期</th><th>调用</th><th>Input</th><th>Output</th></tr></thead><tbody>${state.dailyTokens
                    .slice(0, 7)
                    .map((d) => `<tr><td class="mono">${UI.esc(d.day)}</td><td class="tnum">${d.calls}</td><td class="tnum">${UI.fmtNum(d.input_tokens)}</td><td class="tnum">${UI.fmtNum(d.output_tokens)}</td></tr>`)
                    .join("")}</tbody></table></div>`
                : `<div class="muted">暂无按日统计</div>`
            }
          </div>
          <div>
            <div class="muted" style="font-size:12px;margin-bottom:6px">按模型分布</div>
            ${
              state.modelTokens.length
                ? `<div class="table-wrap"><table><thead><tr><th>模型</th><th>调用</th><th>总 Token</th></tr></thead><tbody>${state.modelTokens
                    .slice(0, 7)
                    .map((m) => `<tr><td class="mono">${UI.esc(m.model)}</td><td class="tnum">${m.calls}</td><td class="tnum">${UI.fmtNum(m.input_tokens + m.output_tokens)}</td></tr>`)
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
            ? `<div class="table-wrap"><table>
                <thead><tr><th>ID</th><th>任务</th><th>模型</th><th>耗时</th><th>Token (In/Out)</th><th>状态</th><th>时间</th></tr></thead>
                <tbody>
                  ${state.llmRecords
                    .map(
                      (r) => `<tr class="clickable" data-rec-id="${r.id}">
                        <td class="mono tnum">#${r.id}</td>
                        <td class="mono">${r.task_id ? `#${r.task_id}` : "-"}</td>
                        <td class="mono">${UI.esc(r.model || r.profile_name || "-")}</td>
                        <td class="tnum">${r.latency_ms}ms</td>
                        <td class="tnum mono">${r.input_tokens} / ${r.output_tokens}</td>
                        <td>${UI.statusBadge(r.status)}</td>
                        <td class="muted tnum">${UI.fmtTime(r.created_at)}</td>
                      </tr>`
                    )
                    .join("")}
                </tbody>
              </table></div>`
            : `<div class="empty">暂无 LLM 请求审计记录</div>`
        }
      </div>`;

    bd.querySelector("#lm-new")?.addEventListener("click", openNewLlmModal);
    bd.querySelector("#lm-reset-h")?.addEventListener("click", async () => {
      try {
        await Api.post("/llm/health/reset", {});
        UI.toast("所有模型熔断状态已重置", "ok");
        load();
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
        load();
      } catch (e) {
        UI.toast(e.message, "err");
      }
    });
    bd.querySelector("#rec-clear")?.addEventListener("click", async () => {
      if (!window.confirm("确认清空所有 LLM 调用审计记录？")) return;
      try {
        await Api.del("/llm/records");
        UI.toast("调用记录已清空", "ok");
        load();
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
          load();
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
          load();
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
        load();
      } catch (e) {
        UI.toast(e.message, "err");
      }
    });
  }

  function renderIntegrations(bd) {
    bd.innerHTML = `
      <div class="two-col">
        <div class="card">
          <div class="card-hd"><div class="card-title">MCP 工具服务器 (${state.mcpServers.length})</div></div>
          <div class="form-grid" style="margin-bottom:10px">
            <input id="mc-name" placeholder="MCP 名称">
            <select id="mc-tr"><option value="http">http</option><option value="sse">sse</option></select>
            <input id="mc-url" placeholder="https://.../mcp">
            <button class="btn primary" id="mc-add">添加 MCP</button>
          </div>
          <div class="feed-list">
            ${
              state.mcpServers.length
                ? state.mcpServers
                    .map(
                      (s) => `
                  <div class="feed-item">
                    <div class="toolbar" style="margin-bottom:3px">
                      <strong>${UI.esc(s.name)}</strong>
                      <span class="badge st-muted mono">${UI.esc(s.transport)}</span>
                      <div class="spacer"></div>
                      <button class="btn sm" data-disc-mcp="${s.id}">探测工具</button>
                      <button class="btn sm danger" data-del-mcp="${s.id}">删</button>
                    </div>
                    <div class="mono muted truncate">${UI.esc(s.url)}</div>
                  </div>`
                    )
                    .join("")
                : `<div class="empty">暂无外部 MCP Server</div>`
            }
          </div>
          ${
            state.mcpTools.length
              ? `<div style="margin-top:10px" class="muted">已缓存工具: ${state.mcpTools.map((t) => `<span class="badge st-muted mono" style="margin:2px">${UI.esc(t.server_name)}__${UI.esc(t.name)}</span>`).join("")}</div>`
              : ""
          }
        </div>

        <div class="card">
          <div class="card-hd"><div class="card-title">告警通知渠道 (${state.channels.length})</div></div>
          <div class="form-grid" style="margin-bottom:10px">
            <input id="ch-name" placeholder="渠道名称">
            <select id="ch-kind">
              <option value="webhook">webhook</option>
              <option value="dingtalk">dingtalk</option>
              <option value="feishu">feishu</option>
              <option value="wecom">wecom</option>
              <option value="telegram">telegram</option>
              <option value="email">email</option>
            </select>
            <input id="ch-url" placeholder="Webhook URL">
            <button class="btn primary" id="ch-add">添加渠道</button>
          </div>
          <div class="feed-list">
            ${
              state.channels.length
                ? state.channels
                    .map(
                      (c) => `
                  <div class="feed-item">
                    <div class="toolbar" style="margin-bottom:3px">
                      <strong>${UI.esc(c.name)}</strong>
                      <span class="badge st-accent">${UI.esc(c.kind)}</span>
                      <div class="spacer"></div>
                      <button class="btn sm" data-test-ch="${c.id}">测试</button>
                      <button class="btn sm danger" data-del-ch="${c.id}">删</button>
                    </div>
                    <div class="mono muted truncate">${UI.esc(JSON.stringify(c.config || {}))}</div>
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
                       <div class="toolbar" style="margin:0">
                         ${UI.statusBadge(d.status)}
                         <span>${UI.esc(d.channel_name)}</span>
                         <div class="spacer"></div>
                         ${d.status !== "delivered" ? `<button class="btn sm" data-retry-dlv="${d.id}">重试</button>` : ""}
                       </div>
                       ${d.last_error ? `<div class="muted truncate" style="font-size:11px">${UI.esc(d.last_error)}</div>` : ""}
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
            ? `<div class="table-wrap"><table>
                <thead><tr><th>Key</th><th>名称</th><th>命令模板</th><th>超时</th><th>操作</th></tr></thead>
                <tbody>
                  ${state.customTools
                    .map(
                      (t) => `<tr>
                        <td class="mono">custom__${UI.esc(t.key)}</td>
                        <td>${UI.esc(t.name)}</td>
                        <td class="mono" style="max-width:260px;word-break:break-all">${UI.esc(t.command_template)}</td>
                        <td class="tnum">${t.timeout_seconds}s</td>
                        <td>
                          <button class="btn sm ok" data-test-ct="${UI.esc(t.key)}">测试</button>
                          <button class="btn sm danger" data-del-ct="${UI.esc(t.key)}">删除</button>
                        </td>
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
        load();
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
          load();
        } catch (e) {
          UI.toast(e.message, "err");
        }
      });
    });

    bd.querySelector("#mc-add")?.addEventListener("click", async () => {
      const name = bd.querySelector("#mc-name").value.trim();
      const transport = bd.querySelector("#mc-tr").value;
      const url = bd.querySelector("#mc-url").value.trim();
      if (!name || !url) return UI.toast("请填写 MCP 名称和 URL", "err");
      try {
        await Api.post("/mcp/servers", { name, transport, url });
        UI.toast("MCP 服务器已添加", "ok");
        load();
      } catch (e) {
        UI.toast(e.message, "err");
      }
    });
    bd.querySelectorAll("[data-disc-mcp]").forEach((b) => {
      b.addEventListener("click", async () => {
        try {
          const r = await Api.post(`/mcp/servers/${b.dataset.discMcp}/discover`, {});
          UI.toast(`发现 ${r.discovered || 0} 个远端工具`, "ok");
          load();
        } catch (e) {
          UI.toast(e.message, "err");
        }
      });
    });
    bd.querySelectorAll("[data-del-mcp]").forEach((b) => {
      b.addEventListener("click", async () => {
        try {
          await Api.del(`/mcp/servers/${b.dataset.delMcp}`);
          load();
        } catch (e) {
          UI.toast(e.message, "err");
        }
      });
    });

    bd.querySelector("#ch-add")?.addEventListener("click", async () => {
      const name = bd.querySelector("#ch-name").value.trim();
      const kind = bd.querySelector("#ch-kind").value;
      const webhook_url = bd.querySelector("#ch-url").value.trim();
      if (!name || !webhook_url) return UI.toast("请填写渠道名与地址", "err");
      try {
        await Api.post("/notify/channels", {
          name,
          kind,
          config_json: JSON.stringify({ webhook_url }),
        });
        UI.toast("通知渠道已创建", "ok");
        load();
      } catch (e) {
        UI.toast(e.message, "err");
      }
    });
    bd.querySelectorAll("[data-test-ch]").forEach((b) => {
      b.addEventListener("click", async () => {
        try {
          await Api.post(`/notify/channels/${b.dataset.testCh}/test`, {});
          UI.toast("测试通知发送成功", "ok");
          load();
        } catch (e) {
          UI.toast(e.message, "err");
        }
      });
    });
    bd.querySelectorAll("[data-del-ch]").forEach((b) => {
      b.addEventListener("click", async () => {
        try {
          await Api.del(`/notify/channels/${b.dataset.delCh}`);
          load();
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
          load();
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
        <div class="muted" style="margin-bottom:8px">${UI.esc(agent.title)} · ${UI.esc(agent.default_description)}</div>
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
            load();
          } catch (e) {
            UI.toast(e.message, "err");
          }
        });
        root.querySelector("#ag-reset")?.addEventListener("click", async () => {
          try {
            await Api.post(`/agents/${agent.key}/prompt/reset`, {});
            UI.closeOverlay();
            UI.toast("已恢复默认提示词", "ok");
            load();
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
      bodyHtml: `<div class="muted">加载技能文件树...</div>`,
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
                ${files.map((f) => `<option value="${UI.esc(f)}" ${f === activeFile ? "selected" : ""}>${UI.esc(f)}</option>`).join("")}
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
              load();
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
    bd.innerHTML = `
      <div class="card" style="margin-bottom:14px">
        <div class="card-hd"><div class="card-title">Agent 提示词工程与版本管理 (${state.agents.length})</div></div>
        <div class="table-wrap"><table>
          <thead><tr><th>Key</th><th>角色</th><th>覆盖状态</th><th>更新时间</th><th>操作</th></tr></thead>
          <tbody>
            ${state.agents
              .map(
                (a) => `<tr>
                  <td class="mono">${UI.esc(a.key)}</td>
                  <td><strong>${UI.esc(a.title)}</strong><div class="muted" style="font-size:11px">${UI.esc(a.default_description)}</div></td>
                  <td>${a.has_override ? `<span class="badge st-warn">已自定义</span>` : `<span class="badge st-muted">默认内置</span>`}</td>
                  <td class="muted tnum">${UI.fmtTime(a.updated_at)}</td>
                  <td><button class="btn sm primary" data-edit-ag="${UI.esc(a.key)}">编辑 / 版本</button></td>
                </tr>`
              )
              .join("")}
          </tbody>
        </table></div>
      </div>

      <div class="two-col" style="margin-bottom:14px">
        <div class="card">
          <div class="card-hd">
            <div class="card-title">专家技能库编辑器 (${state.skills.length})</div>
            <button class="btn sm primary" id="sk-create-btn">+ 新建技能</button>
          </div>
          ${
            state.missingSkills.length
              ? `<div class="banner warn" style="margin-bottom:8px;padding:6px 10px">
                  <span style="font-size:12px">缺失技能命中 Top: ${state.missingSkills.slice(0, 5).map((m) => `<code class="mono">${UI.esc(m.name)}(${m.hit_count})</code>`).join(" ")}</span>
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
                    <div class="toolbar" style="margin:0">
                      <strong class="mono">${UI.esc(s.name)}</strong>
                      <div class="spacer"></div>
                      <button class="btn sm" data-edit-sk="${UI.esc(s.name)}">编辑文件</button>
                    </div>
                    <div class="muted" style="margin-top:2px">${UI.esc(s.description || s.path)}</div>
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
          </div>

          <div class="card-title" style="margin-bottom:8px">修改控制台密码 (Argon2id)</div>
          <div class="form-grid">
            <input id="pw-old" type="password" placeholder="当前密码">
            <input id="pw-new" type="password" placeholder="新密码 (至少8位)">
          </div>
          <div class="toolbar" style="margin-top:10px;margin-bottom:0">
            <button class="btn primary sm" id="pw-save">更新密码</button>
            <div class="spacer"></div>
            <button class="btn danger sm" id="sys-logout">退出登录</button>
          </div>
        </div>
      </div>

      <div class="two-col">
        <div class="card">
          <div class="card-hd">
            <div class="card-title">跨任务工具调用审计 (${state.commands.length})</div>
          </div>
          ${
            state.toolStats.length
              ? `<div class="pills" style="margin-bottom:8px">${state.toolStats.slice(0, 8).map((ts) => `<span class="badge st-muted mono">${UI.esc(ts.tool)} (${ts.total_calls}/${ts.error_calls}err)</span>`).join("")}</div>`
              : ""
          }
          ${
            state.commands.length
              ? `<div class="table-wrap" style="max-height:280px"><table>
                  <thead><tr><th>任务</th><th>Worker</th><th>工具</th><th>摘要</th></tr></thead>
                  <tbody>${state.commands
                    .slice(0, 40)
                    .map(
                      (c) => `<tr>
                        <td class="mono tnum">#${c.task_id}</td>
                        <td class="mono">${UI.esc(c.worker)}</td>
                        <td class="mono">${UI.esc(c.tool)}</td>
                        <td class="truncate" style="max-width:240px">${UI.esc(c.summary)}</td>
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
              load();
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
        render();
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
          const box = document.getElementById("sys-logs-list");
          if (box) box.innerHTML = renderServerLogsHtml(state.logs);
        } catch {
          // ignore
        }
      };
      logEs.onerror = () => {
        stopLogStream();
      };
      render();
    });

    bd.querySelector("#pw-save")?.addEventListener("click", async () => {
      const old_password = bd.querySelector("#pw-old").value;
      const new_password = bd.querySelector("#pw-new").value;
      try {
        await Api.post("/auth/change-password", { old_password, new_password });
        UI.toast("密码已更新，请牢记新密码", "ok");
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
          <span class="badge ${l.level === "warn" || l.level === "error" ? "st-warn" : "st-muted"} mono">${UI.esc(l.level)}</span>
          <span class="mono muted">${UI.esc(l.target)}</span>
          <span class="muted tnum" style="float:right">${UI.fmtTime(l.ts)}</span>
          <div style="margin-top:2px;word-break:break-word">${UI.esc(l.message)}</div>
        </div>`
      )
      .join("");
  }

  async function load() {
    if (!currentRoot) return;
    try {
      const [ap, ru, jd, bl, lm, rec, dayTok, modTok, bud, mc, mt, ct, ch, dl, sk, missSk, ag, cmd, cmdSt, lg, mx] = await Promise.all([
        Api.get("/guard/approvals?limit=80", { abortKey: "pl_ap" }),
        Api.get("/guard/rules", { abortKey: "pl_ru" }),
        Api.get("/guard/judge", { abortKey: "pl_jd" }),
        Api.get("/asset-blacklist", { abortKey: "pl_bl" }),
        Api.get("/llm/profiles", { abortKey: "pl_lm" }),
        Api.get("/llm/records?limit=50", { abortKey: "pl_rec" }),
        Api.get("/tokens/daily?days=14", { abortKey: "pl_dt" }),
        Api.get("/tokens/by-model", { abortKey: "pl_mtk" }),
        Api.get("/tokens/budget", { abortKey: "pl_bud" }),
        Api.get("/mcp/servers", { abortKey: "pl_mc" }),
        Api.get("/mcp/tools", { abortKey: "pl_mt" }),
        Api.get("/tools/custom", { abortKey: "pl_ct" }),
        Api.get("/notify/channels", { abortKey: "pl_ch" }),
        Api.get("/notify/deliveries?limit=30", { abortKey: "pl_dl" }),
        Api.swr("skills", () => Api.get("/skills"), 20000),
        Api.get("/skills/missing", { abortKey: "pl_msk" }),
        Api.get("/agents", { abortKey: "pl_ag" }),
        Api.get("/commands?limit=50", { abortKey: "pl_cmd" }),
        Api.get("/commands/stats", { abortKey: "pl_cmds" }),
        Api.get("/logs?limit=120", { abortKey: "pl_lg" }),
        Api.get("/metrics", { abortKey: "pl_mx" }),
      ]);
      state.approvals = (ap && ap.items) || [];
      state.rules = (ru && ru.items) || [];
      state.judge = jd || state.judge;
      state.blacklist = (bl && bl.items) || [];
      state.llmProfiles = (lm && lm.items) || [];
      state.llmHealth = (lm && lm.health) || [];
      state.globalErrorRules = (lm && lm.global_error_rules) || [];
      state.llmRecords = (rec && rec.items) || [];
      state.dailyTokens = (dayTok && dayTok.items) || [];
      state.modelTokens = (modTok && modTok.items) || [];
      state.tokenBudget = bud || state.tokenBudget;
      state.mcpServers = (mc && mc.items) || [];
      state.mcpTools = (mt && mt.items) || [];
      state.customTools = (ct && ct.items) || [];
      state.channels = (ch && ch.items) || [];
      state.deliveries = (dl && dl.items) || [];
      state.skills = (sk && sk.items) || [];
      state.missingSkills = (missSk && missSk.items) || [];
      state.agents = (ag && ag.items) || [];
      state.commands = (cmd && cmd.items) || [];
      state.toolStats = (cmdSt && cmdSt.items) || [];
      state.logs = (lg && lg.items) || [];
      state.metrics = mx;
      render();
    } catch (e) {
      if (e.name !== "AbortError") UI.toast(e.message, "err");
    }
  }

  function mount(root) {
    currentRoot = root;
    root.innerHTML = `<div class="card"><span class="muted">正在加载安全管控与平台设置...</span></div>`;
    load();
    return () => {
      stopLogStream();
      currentRoot = null;
    };
  }

  return { mount, openNewRuleModal, openNewLlmModal, refresh: load };
})();
