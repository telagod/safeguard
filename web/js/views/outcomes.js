const OutcomesView = (() => {
  let state = {
    sev: "all",
    status: "all",
    taskId: "",
    q: "",
    viewMode: "list",
    findings: [],
    groups: [],
    assetTree: [],
    tasks: [],
    metrics: null,
    budget: { daily_token_budget: 0, today_total: 0 },
    health: null,
    approvals: [],
    judge: null,
  };

  async function openFindingDrawer(fid) {
    const baseFinding = state.findings.find((f) => f.id === fid) || {};
    UI.openDrawer({
      title: baseFinding.title || `漏洞 #${fid}`,
      subtitle: `ID #${fid} · ${baseFinding.vuln_type || ""} · 任务 ${baseFinding.task_id || "-"}`,
      bodyHtml: `<div class="muted">正在加载完整证据链与复测历史...</div>`,
    });

    try {
      const [linRes, retRes] = await Promise.all([
        Api.get(`/findings/${fid}/lineage`),
        Api.get(`/findings/${fid}/retests`),
      ]);
      const f = (linRes && linRes.finding) || baseFinding;
      const nodes = (linRes && linRes.nodes) || [];
      const assets = (linRes && linRes.assets) || [];
      const pinned = (linRes && linRes.pinned_traffic) || [];
      const retests = (retRes && retRes.items) || [];

      const drawerBody = document.getElementById("sg-overlay-body");
      if (!drawerBody) return;

      drawerBody.innerHTML = `
        <div class="toolbar">
          ${UI.sevBadge(f.severity)}
          ${UI.statusBadge(f.status)}
          <span class="badge st-muted mono">${UI.esc(f.vuln_type)}</span>
          <div class="spacer"></div>
          <select id="fd-status" aria-label="状态">
            ${["open", "confirmed", "fixed", "false_positive"]
              .map((s) => `<option value="${s}" ${f.status === s ? "selected" : ""}>${s}</option>`)
              .join("")}
          </select>
          <button class="btn sm primary" id="fd-save-status">更新状态</button>
        </div>

        <div class="card" style="margin-bottom:12px">
          <div class="card-title" style="margin-bottom:6px">漏洞摘要</div>
          <div>${UI.esc(f.summary || "-")}</div>
          <div style="margin-top:8px" class="muted">更新时间: ${UI.fmtTime(f.updated_at)}</div>
        </div>

        <div class="toolbar">
          <button class="btn sm ok" id="fd-deepen">深化挖掘</button>
          <button class="btn sm primary" id="fd-retest">发起复测</button>
          <button class="btn sm" id="fd-poc-curl">生成 cURL PoC</button>
          <button class="btn sm" id="fd-poc-py">生成 Python PoC</button>
          <button class="btn sm" id="fd-report">生成 / 刷新 Markdown 报告</button>
          ${f.task_id ? `<button class="btn sm" id="fd-goto-task">打开所属任务 #${f.task_id}</button>` : ""}
        </div>

        <div class="card hidden" id="fd-poc-wrap" style="margin-bottom:12px">
          <div class="card-hd">
            <div class="card-title" id="fd-poc-title">脱敏复现 PoC</div>
            <button class="btn sm" id="fd-poc-copy">复制脚本</button>
          </div>
          <pre class="codebox" id="fd-poc-box"></pre>
        </div>

        <div class="card" style="margin-bottom:12px">
          <div class="card-hd"><div class="card-title">证据链 (Lineage)</div></div>
          <div class="muted" style="margin-bottom:6px">关联节点 (${nodes.length}) · 关联资产 (${assets.length}) · 钉选流量 (${pinned.length})</div>
          ${
            assets.length
              ? `<div style="margin-bottom:8px">${assets
                  .map(
                    (a) =>
                      `<span class="badge st-muted mono" style="margin:2px">${UI.esc(a.proto_or_method)} ${UI.esc(a.host)}:${a.port}${UI.esc(a.path || "")}</span>`
                  )
                  .join("")}</div>`
              : ""
          }
          ${
            pinned.length
              ? `<div class="feed-list" style="margin-bottom:8px">${pinned
                  .map(
                    (t) => `
                  <div class="feed-item">
                    <div class="toolbar" style="margin-bottom:4px">
                      <span class="badge st-accent mono">${UI.esc(t.method)} ${t.status}</span>
                      <span class="mono" style="word-break:break-all">${UI.esc(t.url)}</span>
                      <span class="muted tnum">(${UI.fmtBytes(t.resp_len)})</span>
                      <div class="spacer"></div>
                      <button class="btn sm danger" data-pt-unpin="${t.id}">取消关联</button>
                    </div>
                    <div class="toolbar" style="margin-bottom:0">
                      <input class="field-grow" data-pt-note="${t.id}" placeholder="添加流量说明备注...">
                      <button class="btn sm" data-pt-save="${t.id}">保存备注</button>
                    </div>
                  </div>`
                  )
                  .join("")}</div>`
              : ""
          }
          <pre class="codebox">${UI.esc(JSON.stringify(f.evidence || {}, null, 2))}</pre>
        </div>

        <div class="card" style="margin-bottom:12px">
          <div class="card-hd"><div class="card-title">复测记录 (${retests.length})</div></div>
          ${
            retests.length
              ? retests
                  .map(
                    (r) => `
                  <div class="feed-item" style="margin-bottom:6px">
                    <div class="toolbar" style="margin-bottom:4px">
                      ${UI.statusBadge(r.verdict || r.status)}
                      <span class="muted">${UI.fmtTime(r.created_at)}</span>
                    </div>
                    <div>${UI.esc(r.summary || r.note || "-")}</div>
                  </div>`
                  )
                  .join("")
              : `<div class="muted">暂无复测记录</div>`
          }
        </div>

        <div class="card">
          <div class="card-hd"><div class="card-title">分析报告预览</div></div>
          <div id="fd-report-box">${f.report_md ? UI.renderMarkdownSafe(f.report_md) : `<div class="muted">点击上方「生成 / 刷新 Markdown 报告」即时生成结构化报告</div>`}</div>
        </div>
      `;

      drawerBody.querySelector("#fd-save-status")?.addEventListener("click", async () => {
        const nextSt = drawerBody.querySelector("#fd-status").value;
        try {
          await Api.patch(`/findings/${fid}`, { status: nextSt });
          UI.toast("漏洞状态已更新", "ok");
          Api.invalidate("outcomes");
          openFindingDrawer(fid);
          load();
        } catch (e) {
          UI.toast(e.message, "err");
        }
      });

      drawerBody.querySelector("#fd-deepen")?.addEventListener("click", async () => {
        try {
          const node = await Api.post(`/findings/${fid}/deepen`, { note: "指挥台一键深化挖掘" });
          UI.toast(`已派生高优先级深挖意图 #${node.id}`, "ok");
        } catch (e) {
          UI.toast(e.message, "err");
        }
      });

      drawerBody.querySelector("#fd-retest")?.addEventListener("click", async () => {
        try {
          const rt = await Api.post(`/findings/${fid}/retests`, { note: "指挥台触发复测验证" });
          UI.toast(`复测已触发 (状态: ${rt.verdict || rt.status})`, "ok");
          openFindingDrawer(fid);
          load();
        } catch (e) {
          UI.toast(e.message, "err");
        }
      });

      drawerBody.querySelector("#fd-report")?.addEventListener("click", async () => {
        const box = drawerBody.querySelector("#fd-report-box");
        box.innerHTML = `<div class="muted">正在生成报告...</div>`;
        try {
          const res = await Api.post(`/findings/${fid}/report`, {});
          box.innerHTML = UI.renderMarkdownSafe(res.report_md || "");
          UI.toast("报告已生成并持久化", "ok");
        } catch (e) {
          box.innerHTML = `<div class="muted">${UI.esc(e.message)}</div>`;
          UI.toast(e.message, "err");
        }
      });

      const loadPoc = async (lang) => {
        const wrap = drawerBody.querySelector("#fd-poc-wrap");
        const box = drawerBody.querySelector("#fd-poc-box");
        const ttl = drawerBody.querySelector("#fd-poc-title");
        wrap.classList.remove("hidden");
        ttl.textContent = `脱敏复现 PoC (${lang})`;
        box.textContent = "正在生成...";
        try {
          const res = await Api.get(`/findings/${fid}/poc?lang=${encodeURIComponent(lang)}`);
          box.textContent = res.script || "";
        } catch (e) {
          box.textContent = e.message;
        }
      };
      drawerBody.querySelector("#fd-poc-curl")?.addEventListener("click", () => loadPoc("curl"));
      drawerBody.querySelector("#fd-poc-py")?.addEventListener("click", () => loadPoc("python"));
      drawerBody.querySelector("#fd-poc-copy")?.addEventListener("click", async () => {
        const txt = drawerBody.querySelector("#fd-poc-box")?.textContent || "";
        if (!txt) return;
        try {
          await navigator.clipboard.writeText(txt);
          UI.toast("PoC 已复制", "ok");
        } catch {
          UI.toast("复制失败，请手动选中复制", "err");
        }
      });

      drawerBody.querySelectorAll("[data-pt-save]").forEach((btn) => {
        btn.addEventListener("click", async () => {
          const tid = Number(btn.dataset.ptSave);
          const note = drawerBody.querySelector(`[data-pt-note="${tid}"]`)?.value || "";
          try {
            await Api.patch(`/findings/${fid}/traffic/${tid}`, { note });
            UI.toast("流量备注已保存", "ok");
          } catch (e) {
            UI.toast(e.message, "err");
          }
        });
      });

      drawerBody.querySelectorAll("[data-pt-unpin]").forEach((btn) => {
        btn.addEventListener("click", async () => {
          const tid = Number(btn.dataset.ptUnpin);
          try {
            await Api.del(`/findings/${fid}/traffic/${tid}`);
            UI.toast("已取消流量关联", "ok");
            openFindingDrawer(fid);
          } catch (e) {
            UI.toast(e.message, "err");
          }
        });
      });

      drawerBody.querySelector("#fd-goto-task")?.addEventListener("click", () => {
        UI.closeOverlay();
        window.location.hash = `#/missions?task=${f.task_id}`;
      });
    } catch (e) {
      const drawerBody = document.getElementById("sg-overlay-body");
      if (drawerBody) drawerBody.innerHTML = `<div class="empty">${UI.esc(e.message)}</div>`;
    }
  }

  function filteredFindings() {
    const q = state.q.trim().toLowerCase();
    return state.findings.filter((f) => {
      if (state.sev !== "all" && String(f.severity || "").toLowerCase() !== state.sev) return false;
      if (state.status !== "all" && String(f.status || "").toLowerCase() !== state.status) return false;
      if (state.taskId && String(f.task_id || "") !== state.taskId) return false;
      if (q) {
        const hay = `${f.title || ""} ${f.vuln_type || ""} ${f.summary || ""}`.toLowerCase();
        if (!hay.includes(q)) return false;
      }
      return true;
    });
  }

  function renderBody(root) {
    const m = state.metrics || {};
    const st = m.storage || {};
    const tok = m.tokens || {};
    const gd = m.guard || {};
    const fs = state.findings;

    const sevCounts = { critical: 0, high: 0, medium: 0, low: 0, info: 0 };
    for (const f of fs) {
      const k = String(f.severity || "info").toLowerCase();
      sevCounts[k] = (sevCounts[k] || 0) + 1;
    }
    const totF = Math.max(fs.length, 1);

    const runningCnt = state.tasks.filter((t) => ["running", "settling"].includes(t.status)).length;
    const completedCnt = state.tasks.filter((t) => t.status === "completed").length;
    const bPerAsset = st.asset_count ? (st.db_bytes / st.asset_count).toFixed(1) : "0";
    const totalTokens = (tok.input_tokens || 0) + (tok.output_tokens || 0);

    const list = filteredFindings();
    const recentEvents = Api.sse.getRecent().slice(0, 14);
    const activeTasks = state.tasks.slice(0, 8);

    const pendingHtml = state.approvals.length
      ? `
      <div class="banner warn">
        <div>
          <strong>待人工审批动作 (${state.approvals.length})</strong>
          <span class="muted" style="margin-left:8px">${UI.esc(state.approvals[0].agent_name)} 请求执行 <code class="mono">${UI.esc(state.approvals[0].tool_name)}</code> (${UI.esc(state.approvals[0].reason || "-")})</span>
        </div>
        <div class="pills">
          <button class="btn sm ok" data-decide-id="${state.approvals[0].id}" data-allow="1">放行首条</button>
          <button class="btn sm danger" data-decide-id="${state.approvals[0].id}" data-allow="0">拒绝首条</button>
          <button class="btn sm" onclick="location.hash='#/platform'">全部审批</button>
        </div>
      </div>`
      : "";

    const llmWarn =
      state.health && !state.health.llm_configured
        ? `
      <div class="banner info">
        <div><strong>尚未配置可用的 LLM 模型</strong> <span class="muted">— Agent 自主探索、旁路问答与 AI 报告需要先接入至少一个模型配置。</span></div>
        <button class="btn sm primary" onclick="location.hash='#/platform'">立即配置模型</button>
      </div>`
        : "";

    root.innerHTML = `
      ${pendingHtml}
      ${llmWarn}
      <div class="kpi-grid">
        <div class="kpi-card">
          <div class="kpi-label"><span>成果交付 (漏洞总数)</span><span class="tnum">${sevCounts.critical} 严重 / ${sevCounts.high} 高危</span></div>
          <div class="kpi-val tnum">${UI.fmtNum(fs.length)}</div>
          <div class="sev-bar">
            <div class="sev-seg-critical" style="width:${(sevCounts.critical / totF) * 100}%"></div>
            <div class="sev-seg-high" style="width:${(sevCounts.high / totF) * 100}%"></div>
            <div class="sev-seg-medium" style="width:${(sevCounts.medium / totF) * 100}%"></div>
            <div class="sev-seg-low" style="width:${(sevCounts.low / totF) * 100}%"></div>
          </div>
        </div>
        <div class="kpi-card">
          <div class="kpi-label"><span>作战任务状态</span><span>总计 ${state.tasks.length}</span></div>
          <div class="kpi-val tnum">${runningCnt} <span class="muted" style="font-size:13px;font-weight:500">运行中 · ${completedCnt} 已完成</span></div>
          <div class="kpi-sub">支持预算收敛 (settling) 与原子重启</div>
        </div>
        <div class="kpi-card">
          <div class="kpi-label"><span>攻击面规模与存储效率</span><span class="tnum">${bPerAsset} B/资产</span></div>
          <div class="kpi-val tnum">${UI.fmtNum(st.asset_count || 0)}</div>
          <div class="kpi-sub tnum">DB ${UI.fmtBytes(st.db_bytes)} · Blob ${UI.fmtBytes(st.blob_bytes)} · RSS ${UI.fmtBytes(m.rss_bytes)}</div>
        </div>
        <div class="kpi-card">
          <div class="kpi-label"><span>安全管控与模型开销</span><span>${gd.compiled_rules || 0} 条规则</span></div>
          <div class="kpi-val tnum">${UI.fmtNum(totalTokens)} <span class="muted" style="font-size:13px;font-weight:500">Tokens</span></div>
          <div class="kpi-sub tnum">今日 ${UI.fmtNum((state.budget && state.budget.today_total) || 0)}${state.budget && state.budget.daily_token_budget ? ` / ${UI.fmtNum(state.budget.daily_token_budget)}` : ""} · 兜底 ${state.judge && state.judge.enabled ? "开" : "关"} · 流量 ${UI.fmtNum(st.traffic_count || 0)}</div>
        </div>
      </div>

      <div class="card" style="margin-bottom:14px">
        <div class="card-hd">
          <div class="toolbar" style="margin:0">
            <div class="card-title">漏洞成果交付台</div>
            <div class="seg">
              ${[
                ["list", "列表"],
                ["groups", "漏洞分组"],
                ["tree", "资产树"],
              ]
                .map(([m, lbl]) => `<button class="${state.viewMode === m ? "active" : ""}" data-fmode="${m}">${lbl}</button>`)
                .join("")}
            </div>
          </div>
          <div class="pills">
            <button class="btn sm" data-export="sarif">导出 SARIF 2.1.0</button>
            <button class="btn sm" data-export="html">导出 HTML 报告</button>
            <button class="btn sm" data-export="markdown">导出 Markdown</button>
            <button class="btn sm" data-export="json">导出 JSON</button>
          </div>
        </div>

        <div class="toolbar">
          <div class="pills" id="out-sev-pills">
            ${["all", "critical", "high", "medium", "low"]
              .map((s) => `<button class="pill ${state.sev === s ? "active" : ""}" data-sev="${s}">${s === "all" ? "全部级别" : s}</button>`)
              .join("")}
          </div>
          <select id="out-status-sel">
            <option value="all" ${state.status === "all" ? "selected" : ""}>全部状态</option>
            <option value="open" ${state.status === "open" ? "selected" : ""}>open</option>
            <option value="confirmed" ${state.status === "confirmed" ? "selected" : ""}>confirmed</option>
            <option value="fixed" ${state.status === "fixed" ? "selected" : ""}>fixed</option>
            <option value="false_positive" ${state.status === "false_positive" ? "selected" : ""}>false_positive</option>
          </select>
          <select id="out-task-sel">
            <option value="">全部任务</option>
            ${state.tasks
              .map((t) => `<option value="${t.id}" ${state.taskId === String(t.id) ? "selected" : ""}>#${t.id} ${UI.esc(t.title)}</option>`)
              .join("")}
          </select>
          <input id="out-q" class="field-grow" placeholder="搜索漏洞标题 / 类型 / 摘要" value="${UI.esc(state.q)}">
        </div>

        ${renderFindingsBody(list)}
      </div>

      <div class="two-col">
        <div class="card">
          <div class="card-hd">
            <div class="card-title">最近任务进展</div>
            <button class="btn sm" onclick="location.hash='#/missions'">进入任务作战室</button>
          </div>
          ${
            activeTasks.length
              ? `<div class="feed-list">${activeTasks
                  .map(
                    (t) => `
                  <div class="feed-item clickable" style="cursor:pointer" data-goto-task="${t.id}">
                    <div class="toolbar" style="margin-bottom:3px">
                      <strong class="truncate">#${t.id} ${UI.esc(t.title)}</strong>
                      <div class="spacer"></div>
                      ${UI.statusBadge(t.status)}
                      <span class="muted mono tnum">R${t.round_no}</span>
                    </div>
                    <div class="muted truncate">${UI.esc(t.goal)}</div>
                  </div>`
                  )
                  .join("")}</div>`
              : `<div class="empty">暂无任务</div>`
          }
        </div>

        <div class="card">
          <div class="card-hd">
            <div class="card-title">实时运行事件流 (SSE)</div>
            <span class="badge st-ok"><span class="dot ok"></span> 实时订阅</span>
          </div>
          <div class="feed-list" id="out-sse-feed">
            ${renderSseFeed(recentEvents)}
          </div>
        </div>
      </div>`;

    wireEvents(root);
  }

  function renderFindingsBody(list) {
    if (state.viewMode === "groups") {
      if (!state.groups.length) return `<div class="empty">暂无漏洞分组统计</div>`;
      return `<div class="table-wrap"><table>
        <thead><tr><th>漏洞类型</th><th>最高级别</th><th>总计</th><th>未修复</th><th>最近发现</th></tr></thead>
        <tbody>
          ${state.groups
            .map(
              (g) => `<tr class="clickable" data-grp-type="${UI.esc(g.vuln_type)}">
                <td class="mono" style="font-weight:600">${UI.esc(g.vuln_type || "-")}</td>
                <td>${UI.sevBadge(g.max_severity)}</td>
                <td class="tnum">${g.count}</td>
                <td class="tnum">${g.open_count}</td>
                <td class="muted tnum">${UI.fmtTime(g.latest_at)}</td>
              </tr>`
            )
            .join("")}
        </tbody>
      </table></div>`;
    }

    if (state.viewMode === "tree") {
      if (!state.assetTree.length) return `<div class="empty">暂无资产维度的漏洞分布数据</div>`;
      return `<div class="table-wrap"><table>
        <thead><tr><th>受影响主机</th><th>资产 ID</th><th>漏洞数量</th><th>严重/高危</th><th>最近更新</th></tr></thead>
        <tbody>
          ${state.assetTree
            .map(
              (a) => `<tr class="clickable" data-tree-host="${UI.esc(a.host)}">
                <td class="mono" style="font-weight:600">${UI.esc(a.host)}</td>
                <td class="mono tnum">${a.asset_id ? `#${a.asset_id}` : "-"}</td>
                <td class="tnum">${a.count}</td>
                <td class="tnum"><span class="badge ${a.critical_high ? "sev-high" : "st-muted"}">${a.critical_high}</span></td>
                <td class="muted tnum">${UI.fmtTime(a.latest_at)}</td>
              </tr>`
            )
            .join("")}
        </tbody>
      </table></div>`;
    }

    return list.length
      ? `<div class="table-wrap">
          <table>
            <thead>
              <tr><th>ID</th><th>级别</th><th>标题</th><th>类型</th><th>状态</th><th>任务</th><th>更新时间</th></tr>
            </thead>
            <tbody>
              ${list
                .map(
                  (f) => `
                <tr class="clickable" data-fid="${f.id}">
                  <td class="mono tnum">#${f.id}</td>
                  <td>${UI.sevBadge(f.severity)}</td>
                  <td style="font-weight:600;color:var(--text-strong)">${UI.esc(f.title)}</td>
                  <td class="mono muted">${UI.esc(f.vuln_type || "-")}</td>
                  <td>${UI.statusBadge(f.status)}</td>
                  <td class="mono">${f.task_id ? `#${f.task_id}` : "-"}</td>
                  <td class="muted tnum">${UI.fmtTime(f.updated_at)}</td>
                </tr>`
                )
                .join("")}
            </tbody>
          </table>
        </div>`
      : `<div class="empty">暂无匹配漏洞记录。点击左侧「任务作战」创建或启动探索任务后，高可信结果将汇聚至此。</div>`;
  }

  function renderSseFeed(items) {
    if (!items.length) return `<div class="empty">等待探索引擎产生实时活动事件...</div>`;
    return items
      .map((ev) => {
        const typ = ev.type || "event";
        const msg = ev.summary || ev.title || ev.reason || ev.status || JSON.stringify(ev);
        return `
          <div class="feed-item">
            <div class="toolbar" style="margin-bottom:2px">
              <span class="badge st-muted mono">${UI.esc(typ)}</span>
              ${ev.task_id ? `<span class="mono muted">T#${ev.task_id}</span>` : ""}
              ${ev.worker ? `<span class="mono muted">${UI.esc(ev.worker)}</span>` : ""}
              <div class="spacer"></div>
              <span class="muted tnum">${UI.fmtTime(ev.ts)}</span>
            </div>
            <div class="truncate">${UI.esc(msg)}</div>
          </div>`;
      })
      .join("");
  }

  function wireEvents(root) {
    root.querySelectorAll("[data-fmode]").forEach((btn) => {
      btn.addEventListener("click", () => {
        state.viewMode = btn.dataset.fmode;
        renderBody(root);
      });
    });

    root.querySelectorAll("[data-grp-type]").forEach((row) => {
      row.addEventListener("click", () => {
        state.q = row.dataset.grpType || "";
        state.viewMode = "list";
        renderBody(root);
      });
    });

    root.querySelectorAll("[data-tree-host]").forEach((row) => {
      row.addEventListener("click", () => {
        const h = row.dataset.treeHost || "";
        state.q = h === "unlinked" ? "" : h;
        state.viewMode = "list";
        renderBody(root);
      });
    });

    root.querySelectorAll("[data-decide-id]").forEach((btn) => {
      btn.addEventListener("click", async () => {
        const id = Number(btn.dataset.decideId);
        const allow = btn.dataset.allow === "1";
        try {
          await Api.post(`/guard/approvals/${id}/decide`, { allow });
          UI.toast(allow ? "已放行高危动作" : "已拒绝高危动作", "ok");
          load();
        } catch (e) {
          UI.toast(e.message, "err");
        }
      });
    });

    root.querySelectorAll("[data-sev]").forEach((btn) => {
      btn.addEventListener("click", () => {
        state.sev = btn.dataset.sev;
        renderBody(root);
      });
    });

    root.querySelector("#out-status-sel")?.addEventListener("change", (ev) => {
      state.status = ev.target.value;
      renderBody(root);
    });
    root.querySelector("#out-task-sel")?.addEventListener("change", (ev) => {
      state.taskId = ev.target.value;
      renderBody(root);
    });
    root.querySelector("#out-q")?.addEventListener(
      "input",
      UI.debounce((ev) => {
        state.q = ev.target.value;
        renderBody(root);
      }, 160)
    );

    root.querySelectorAll("[data-export]").forEach((btn) => {
      btn.addEventListener("click", async () => {
        const fmt = btn.dataset.export;
        const ext = fmt === "sarif" ? "sarif.json" : fmt === "markdown" ? "md" : fmt;
        const q = state.taskId ? `&task_id=${encodeURIComponent(state.taskId)}` : "";
        try {
          await Api.download(`/findings/export?format=${fmt}${q}`, `safeguard-findings.${ext}`);
          UI.toast(`已导出 ${fmt.toUpperCase()} 报告`, "ok");
        } catch (e) {
          UI.toast(e.message, "err");
        }
      });
    });

    root.querySelectorAll("tr[data-fid]").forEach((row) => {
      row.addEventListener("click", () => openFindingDrawer(Number(row.dataset.fid)));
    });

    root.querySelectorAll("[data-goto-task]").forEach((el) => {
      el.addEventListener("click", () => {
        window.location.hash = `#/missions?task=${el.dataset.gotoTask}`;
      });
    });
  }

  let currentRoot = null;
  let unsubSse = null;

  async function load() {
    if (!currentRoot) return;
    try {
      const taskQs = state.taskId ? `?task_id=${encodeURIComponent(state.taskId)}` : "";
      const [health, metrics, fRes, tRes, apRes, judge, budgetRes, grpRes, treeRes] = await Promise.all([
        Api.get("/health", { auth: false }),
        Api.get("/metrics", { abortKey: "out_metrics" }),
        Api.get("/findings?limit=200", { abortKey: "out_findings" }),
        Api.get("/tasks", { abortKey: "out_tasks" }),
        Api.get("/guard/approvals?status=pending&limit=20", { abortKey: "out_approvals" }),
        Api.get("/guard/judge", { abortKey: "out_judge" }),
        Api.get("/tokens/budget", { abortKey: "out_budget" }),
        Api.get(`/findings/groups${taskQs}`, { abortKey: "out_groups" }),
        Api.get(`/findings/asset-tree${taskQs}`, { abortKey: "out_tree" }),
      ]);
      state.health = health;
      state.metrics = metrics;
      state.findings = (fRes && fRes.items) || [];
      state.tasks = (tRes && tRes.items) || [];
      state.approvals = (apRes && apRes.items) || [];
      state.judge = judge;
      state.budget = budgetRes || state.budget;
      state.groups = (grpRes && grpRes.items) || [];
      state.assetTree = (treeRes && treeRes.items) || [];
      renderBody(currentRoot);
    } catch (e) {
      if (e.name !== "AbortError") UI.toast(e.message, "err");
    }
  }

  function mount(root) {
    currentRoot = root;
    root.innerHTML = `<div class="card"><span class="muted">正在加载成果交付面板...</span></div>`;
    load();
    if (unsubSse) unsubSse();
    unsubSse = Api.sse.subscribe((events) => {
      const box = document.getElementById("out-sse-feed");
      if (box) box.innerHTML = renderSseFeed(events.slice(0, 14));
    });
    return () => {
      if (unsubSse) unsubSse();
      unsubSse = null;
      currentRoot = null;
    };
  }

  return { mount, refresh: load, openFindingDrawer };
})();
