const OutcomesView = (() => {
  const PAGE_SIZE = 50;
  let state = {
    sev: "all",
    status: "all",
    taskId: "",
    q: "",
    viewMode: "list",
    page: 1,
    findings: [],
    findingsTotal: 0,
    sevCounts: { critical: 0, high: 0, medium: 0, low: 0, info: 0 },
    groups: [],
    assetTree: [],
    tasks: [],
    metrics: null,
    budget: { daily_token_budget: 0, today_total: 0 },
    health: null,
    approvals: [],
    judge: null,
  };

  let currentRoot = null;
  let unsubSse = null;

  async function openFindingDrawer(fid) {
    const baseFinding = state.findings.find((f) => f.id === fid) || {};
    UI.openDrawer({
      title: baseFinding.title || `漏洞 #${fid}`,
      subtitle: `ID #${fid} · ${baseFinding.vuln_type || "-"} · 任务 ${baseFinding.task_id ? `#${baseFinding.task_id}` : "-"}`,
      bodyHtml: UI.skeleton(6),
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
          ${UI.badge(f.vuln_type || "-", "st-muted mono", f.vuln_type)}
          <div class="spacer"></div>
          <select id="fd-status" class="sel-sm" aria-label="状态">
            ${["open", "confirmed", "fixed", "false_positive"]
              .map((s) => `<option value="${s}" ${f.status === s ? "selected" : ""}>${s}</option>`)
              .join("")}
          </select>
          <button class="btn sm primary" id="fd-save-status">更新状态</button>
        </div>

        <div class="card" style="margin-bottom:12px">
          <div class="card-title" style="margin-bottom:6px">漏洞摘要</div>
          <div class="wrap-any">${UI.esc(f.summary || "-")}</div>
          <div style="margin-top:8px;font-size:12px" class="muted tnum">更新时间: ${UI.fmtTime(f.updated_at)}</div>
        </div>

        <div class="toolbar">
          <button class="btn sm ok" id="fd-deepen">深化挖掘</button>
          <button class="btn sm primary" id="fd-retest">发起复测</button>
          <button class="btn sm" id="fd-poc-curl">生成 cURL PoC</button>
          <button class="btn sm" id="fd-poc-py">生成 Python PoC</button>
          <button class="btn sm" id="fd-report">生成 / 刷新报告</button>
          ${f.task_id ? `<button class="btn sm" id="fd-goto-task">查看任务 #${f.task_id}</button>` : ""}
          <button class="btn sm danger" id="fd-del">删除漏洞</button>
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
          <div class="muted" style="margin-bottom:8px;font-size:12px">关联节点 (${nodes.length}) · 关联资产 (${assets.length}) · 钉选流量 (${pinned.length})</div>
          ${
            assets.length
              ? `<div class="pills" style="margin-bottom:8px">${assets
                  .map((a) => UI.badge(`${a.proto_or_method ? `${a.proto_or_method} ` : ""}${a.host}:${a.port}${a.path || ""}`, "st-muted mono", `${a.host}:${a.port}${a.path || ""}`))
                  .join("")}</div>`
              : ""
          }
          ${
            pinned.length
              ? `<div class="feed-list" style="margin-bottom:8px">${pinned
                  .map(
                    (t) => `
                  <div class="feed-item">
                    <div class="feed-item-hd">
                      <div class="feed-item-meta">
                        <span class="badge st-accent mono"><span class="badge-lbl">${UI.esc(t.method)} ${t.status}</span></span>
                        <span class="mono truncate" title="${UI.esc(t.url)}">${UI.esc(t.url)}</span>
                      </div>
                      <span class="muted tnum nowrap" style="font-size:11.5px">${UI.fmtBytes(t.resp_len)}</span>
                      <button class="btn xs danger" data-pt-unpin="${t.id}">取消</button>
                    </div>
                    <div class="toolbar" style="margin-bottom:0">
                      <input class="field-grow" data-pt-note="${t.id}" placeholder="添加流量说明备注...">
                      <button class="btn sm" data-pt-save="${t.id}">保存</button>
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
                    <div class="feed-item-hd">
                      ${UI.statusBadge(r.verdict || r.status)}
                      <span class="muted tnum" style="font-size:11.5px">${UI.fmtTime(r.created_at)}</span>
                    </div>
                    <div class="wrap-any">${UI.esc(r.summary || r.note || "-")}</div>
                  </div>`
                  )
                  .join("")
              : `<div class="muted">暂无复测记录</div>`
          }
        </div>

        <div class="card">
          <div class="card-hd"><div class="card-title">分析报告预览</div></div>
          <div id="fd-report-box">${f.report_md ? UI.renderMarkdownSafe(f.report_md) : `<div class="muted">点击上方「生成 / 刷新报告」即时生成结构化 Markdown 报告</div>`}</div>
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

      drawerBody.querySelector("#fd-del")?.addEventListener("click", async () => {
        if (!window.confirm(`确认永久删除漏洞 #${fid}？`)) return;
        try {
          await Api.del(`/findings/${fid}`);
          UI.closeOverlay();
          UI.toast(`漏洞 #${fid} 已删除`, "ok");
          Api.invalidate("outcomes");
          load();
        } catch (e) {
          UI.toast(e.message, "err");
        }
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
    const sc = state.sevCounts;
    const totalF = state.findingsTotal || state.findings.length;
    const totF = Math.max(totalF, 1);

    const runningCnt = state.tasks.filter((t) => ["running", "settling"].includes(t.status)).length;
    const completedCnt = state.tasks.filter((t) => t.status === "completed").length;
    const bPerAsset = st.asset_count ? (st.db_bytes / st.asset_count).toFixed(1) : "0";
    const totalTokens = (tok.input_tokens || 0) + (tok.output_tokens || 0);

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
          <button class="btn sm" data-goto-platform="1">全部审批</button>
        </div>
      </div>`
      : "";

    const llmWarn =
      state.health && !state.health.llm_configured
        ? `
      <div class="banner info">
        <div><strong>尚未配置可用的 LLM 模型</strong> <span class="muted">— Agent 自主探索、旁路问答与 AI 报告需要先接入至少一个模型配置。</span></div>
        <button class="btn sm primary" data-goto-platform="1">立即配置模型</button>
      </div>`
        : "";

    root.innerHTML = `
      ${pendingHtml}
      ${llmWarn}
      <div class="kpi-grid">
        <div class="kpi-card">
          <div class="kpi-label"><span>${UI.icon("award", 14)} 成果交付 (漏洞总计)</span><span class="tnum">${UI.fmtNum(sc.critical || 0)} 严重 · ${UI.fmtNum(sc.high || 0)} 高危</span></div>
          <div class="kpi-val-row">
            <span class="kpi-val tnum">${UI.fmtNum(totalF)}</span>
            ${state.findings.length < totalF ? `<span class="kpi-val-meta tnum">已载入最新 ${state.findings.length} 条</span>` : ""}
          </div>
          <div class="sev-bar">
            <div class="sev-seg-critical" style="width:${((sc.critical || 0) / totF) * 100}%"></div>
            <div class="sev-seg-high" style="width:${((sc.high || 0) / totF) * 100}%"></div>
            <div class="sev-seg-medium" style="width:${((sc.medium || 0) / totF) * 100}%"></div>
            <div class="sev-seg-low" style="width:${((sc.low || 0) / totF) * 100}%"></div>
          </div>
        </div>
        <div class="kpi-card">
          <div class="kpi-label"><span>${UI.icon("crosshair", 14)} 作战任务状态</span><span class="tnum">总计 ${state.tasks.length}</span></div>
          <div class="kpi-val-row">
            <span class="kpi-val tnum">${runningCnt}</span>
            <span class="kpi-val-meta tnum">运行中 · ${completedCnt} 已完成</span>
          </div>
          <div class="kpi-sub">支持预算收敛 (settling) 与原子恢复</div>
        </div>
        <div class="kpi-card">
          <div class="kpi-label"><span>${UI.icon("radar", 14)} 攻击面与存储效率</span><span class="tnum">${bPerAsset} B/资产</span></div>
          <div class="kpi-val-row">
            <span class="kpi-val tnum">${UI.fmtNum(st.asset_count || 0)}</span>
            <span class="kpi-val-meta tnum">RSS ${UI.fmtBytes(m.rss_bytes)}</span>
          </div>
          <div class="kpi-sub tnum">DB ${UI.fmtBytes(st.db_bytes)} · Blob ${UI.fmtBytes(st.blob_bytes)} · 流量 ${UI.fmtNum(st.traffic_count || 0)}</div>
        </div>
        <div class="kpi-card">
          <div class="kpi-label"><span>${UI.icon("cpu", 14)} 安全管控与模型开销</span><span class="tnum">${gd.compiled_rules || 0} 规则</span></div>
          <div class="kpi-val-row">
            <span class="kpi-val tnum">${UI.fmtNum(totalTokens)}</span>
            <span class="kpi-val-meta">Tokens</span>
          </div>
          <div class="kpi-sub tnum">今日 ${UI.fmtNum((state.budget && state.budget.today_total) || 0)}${state.budget && state.budget.daily_token_budget ? ` / ${UI.fmtNum(state.budget.daily_token_budget)}` : ""} · 兜底审批 ${state.judge && state.judge.enabled ? "开" : "关"}</div>
        </div>
      </div>

      <div class="card" style="margin-bottom:14px">
        <div class="card-hd">
          <div class="toolbar" style="margin:0">
            <div class="card-title">漏洞成果交付台</div>
            <div class="seg" id="out-mode-seg">
              ${[
                ["list", "明细列表"],
                ["groups", "漏洞分组"],
                ["tree", "资产视角"],
              ]
                .map(([mKey, lbl]) => `<button class="${state.viewMode === mKey ? "active" : ""}" data-fmode="${mKey}">${lbl}</button>`)
                .join("")}
            </div>
          </div>
          <div class="pills">
            <button class="btn sm" data-export="sarif">${UI.icon("download", 13)} SARIF</button>
            <button class="btn sm" data-export="html">${UI.icon("download", 13)} HTML</button>
            <button class="btn sm" data-export="markdown">${UI.icon("download", 13)} Markdown</button>
            <button class="btn sm" data-export="json">${UI.icon("download", 13)} JSON</button>
          </div>
        </div>

        <div class="toolbar">
          <div class="pills" id="out-sev-pills">
            ${[
              ["all", "全部级别"],
              ["critical", "严重"],
              ["high", "高危"],
              ["medium", "中危"],
              ["low", "低危"],
            ]
              .map(([s, lbl]) => `<button class="pill ${state.sev === s ? "active" : ""}" data-sev="${s}">${lbl}</button>`)
              .join("")}
          </div>
          <select id="out-status-sel" class="sel-sm" aria-label="状态筛选">
            <option value="all" ${state.status === "all" ? "selected" : ""}>全部状态</option>
            <option value="open" ${state.status === "open" ? "selected" : ""}>未修复 (open)</option>
            <option value="confirmed" ${state.status === "confirmed" ? "selected" : ""}>已确认 (confirmed)</option>
            <option value="fixed" ${state.status === "fixed" ? "selected" : ""}>已修复 (fixed)</option>
            <option value="false_positive" ${state.status === "false_positive" ? "selected" : ""}>误报</option>
          </select>
          <select id="out-task-sel" class="sel-md" aria-label="任务筛选">
            <option value="">全部任务</option>
            ${state.tasks
              .map((t) => `<option value="${t.id}" ${state.taskId === String(t.id) ? "selected" : ""}>#${t.id} ${UI.esc(UI.clip(t.title, 22))}</option>`)
              .join("")}
          </select>
          <input id="out-q" class="field-grow" placeholder="搜索漏洞标题 / 类型 / 摘要..." value="${UI.esc(state.q)}">
        </div>

        <div id="out-table-host"></div>
      </div>

      <div class="two-col">
        <div class="card">
          <div class="card-hd">
            <div class="card-title">最近任务进展</div>
            <button class="btn sm" id="out-goto-missions">进入任务作战室</button>
          </div>
          ${
            activeTasks.length
              ? `<div class="feed-list">${activeTasks
                  .map(
                    (t) => `
                  <div class="feed-item clickable" data-goto-task="${t.id}">
                    <div class="feed-item-hd">
                      <div class="feed-item-meta">
                        <strong class="truncate" title="${UI.esc(t.title)}">#${t.id} ${UI.esc(t.title)}</strong>
                      </div>
                      <span class="muted mono tnum nowrap" style="font-size:11.5px">R${t.round_no}</span>
                      ${UI.statusBadge(t.status)}
                    </div>
                    <div class="muted truncate" title="${UI.esc(t.goal)}">${UI.esc(t.goal)}</div>
                  </div>`
                  )
                  .join("")}</div>`
              : `<div class="empty">暂无任务</div>`
          }
        </div>

        <div class="card">
          <div class="card-hd">
            <div class="card-title">实时运行事件流 (SSE)</div>
            <span class="badge st-ok"><span class="badge-dot"></span><span class="badge-lbl">实时订阅</span></span>
          </div>
          <div class="feed-list" id="out-sse-feed">
            ${renderSseFeed(recentEvents)}
          </div>
        </div>
      </div>`;

    renderTableHost();
    wireEvents(root);
  }

  function renderTableHost() {
    if (!currentRoot) return;
    const host = currentRoot.querySelector("#out-table-host");
    if (!host) return;

    if (state.viewMode === "groups") {
      if (!state.groups.length) {
        host.innerHTML = `<div class="empty">暂无漏洞分组统计</div>`;
        return;
      }
      host.innerHTML = `<div class="table-wrap"><table class="data-table" style="min-width:680px">
        <colgroup><col><col style="width:92px"><col style="width:90px"><col style="width:90px"><col style="width:130px"></colgroup>
        <thead><tr><th>漏洞类型</th><th>最高级别</th><th>总计</th><th>未修复</th><th>最近发现</th></tr></thead>
        <tbody>
          ${state.groups
            .map(
              (g) => `<tr class="clickable" data-grp-type="${UI.esc(g.vuln_type)}">
                <td><span class="cell-clip mono" style="font-weight:600" title="${UI.esc(g.vuln_type || "-")}">${UI.esc(g.vuln_type || "-")}</span></td>
                <td>${UI.sevBadge(g.max_severity)}</td>
                <td class="tnum">${UI.fmtNum(g.count)}</td>
                <td class="tnum">${UI.fmtNum(g.open_count)}</td>
                <td class="muted tnum nowrap">${UI.fmtTime(g.latest_at)}</td>
              </tr>`
            )
            .join("")}
        </tbody>
      </table></div>`;
      return;
    }

    if (state.viewMode === "tree") {
      if (!state.assetTree.length) {
        host.innerHTML = `<div class="empty">暂无资产维度的漏洞分布数据</div>`;
        return;
      }
      host.innerHTML = `<div class="table-wrap"><table class="data-table" style="min-width:680px">
        <colgroup><col><col style="width:96px"><col style="width:96px"><col style="width:104px"><col style="width:130px"></colgroup>
        <thead><tr><th>受影响主机</th><th>资产 ID</th><th>漏洞数量</th><th>严重/高危</th><th>最近更新</th></tr></thead>
        <tbody>
          ${state.assetTree
            .map(
              (a) => `<tr class="clickable" data-tree-host="${UI.esc(a.host)}">
                <td><span class="cell-clip mono" style="font-weight:600" title="${UI.esc(a.host)}">${UI.esc(a.host)}</span></td>
                <td class="mono tnum">${a.asset_id ? `#${a.asset_id}` : "-"}</td>
                <td class="tnum">${UI.fmtNum(a.count)}</td>
                <td class="tnum">${UI.badge(String(a.critical_high), a.critical_high ? "sev-high" : "st-muted")}</td>
                <td class="muted tnum nowrap">${UI.fmtTime(a.latest_at)}</td>
              </tr>`
            )
            .join("")}
        </tbody>
      </table></div>`;
      return;
    }

    const list = filteredFindings();
    if (!list.length) {
      host.innerHTML = `<div class="empty">暂无匹配漏洞记录。点击右上角「新建任务」或在「任务作战」启动探索后，结果将汇聚至此。</div>`;
      return;
    }

    const totalPages = Math.max(1, Math.ceil(list.length / PAGE_SIZE));
    if (state.page > totalPages) state.page = totalPages;
    if (state.page < 1) state.page = 1;
    const startIdx = (state.page - 1) * PAGE_SIZE;
    const pageItems = list.slice(startIdx, startIdx + PAGE_SIZE);

    host.innerHTML = `
      <div class="table-wrap">
        <table class="data-table" style="min-width:820px">
          <colgroup>
            <col style="width:70px">
            <col style="width:80px">
            <col>
            <col style="width:184px">
            <col style="width:102px">
            <col style="width:76px">
            <col style="width:124px">
          </colgroup>
          <thead>
            <tr><th>ID</th><th>级别</th><th>标题</th><th>类型</th><th>状态</th><th>任务</th><th>更新时间</th></tr>
          </thead>
          <tbody>
            ${pageItems
              .map(
                (f) => `
              <tr class="clickable" data-fid="${f.id}">
                <td class="mono tnum">#${f.id}</td>
                <td>${UI.sevBadge(f.severity)}</td>
                <td><span class="cell-clip" style="font-weight:600;color:var(--text-strong)" title="${UI.esc(f.title)}">${UI.esc(f.title)}</span></td>
                <td>${UI.badge(f.vuln_type || "-", "st-muted mono", f.vuln_type || "-")}</td>
                <td>${UI.statusBadge(f.status)}</td>
                <td class="mono tnum">${f.task_id ? `#${f.task_id}` : "-"}</td>
                <td class="muted tnum nowrap">${UI.fmtTime(f.updated_at)}</td>
              </tr>`
              )
              .join("")}
          </tbody>
        </table>
      </div>
      <div class="toolbar" style="margin-top:10px;margin-bottom:0">
        <span class="muted tnum" style="font-size:12px">显示第 ${startIdx + 1}-${startIdx + pageItems.length} 条，匹配 ${UI.fmtNum(list.length)} 条</span>
        <div class="spacer"></div>
        <button class="btn sm" data-out-page="${state.page - 1}" ${state.page <= 1 ? "disabled" : ""}>上一页</button>
        <span class="mono tnum muted" style="font-size:12px">${state.page} / ${totalPages}</span>
        <button class="btn sm primary" data-out-page="${state.page + 1}" ${state.page >= totalPages ? "disabled" : ""}>下一页</button>
      </div>`;
  }

  function renderSseFeed(items) {
    if (!items.length) return `<div class="empty">等待探索引擎产生实时活动事件...</div>`;
    return items
      .map((ev) => {
        const typ = ev.type || "event";
        const msg = ev.summary || ev.title || ev.reason || ev.status || JSON.stringify(ev);
        return `
          <div class="feed-item">
            <div class="feed-item-hd">
              <div class="feed-item-meta">
                ${UI.badge(typ, "st-muted mono", typ)}
                ${ev.task_id ? `<span class="mono muted nowrap">T#${ev.task_id}</span>` : ""}
                ${ev.worker ? `<span class="mono muted truncate">${UI.esc(ev.worker)}</span>` : ""}
              </div>
              <span class="muted tnum nowrap" style="font-size:11.5px">${UI.fmtTime(ev.ts)}</span>
            </div>
            <div class="truncate" title="${UI.esc(msg)}">${UI.esc(msg)}</div>
          </div>`;
      })
      .join("");
  }

  function wireEvents(root) {
    root.querySelectorAll("[data-goto-platform]").forEach((btn) => {
      btn.addEventListener("click", () => (location.hash = "#/platform"));
    });
    root.querySelector("#out-goto-missions")?.addEventListener("click", () => {
      location.hash = "#/missions";
    });

    root.querySelectorAll("[data-fmode]").forEach((btn) => {
      btn.addEventListener("click", () => {
        state.viewMode = btn.dataset.fmode;
        root.querySelectorAll("[data-fmode]").forEach((b) => b.classList.toggle("active", b === btn));
        renderTableHost();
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
        state.page = 1;
        root.querySelectorAll("[data-sev]").forEach((b) => b.classList.toggle("active", b === btn));
        renderTableHost();
      });
    });

    root.querySelector("#out-status-sel")?.addEventListener("change", (ev) => {
      state.status = ev.target.value;
      state.page = 1;
      renderTableHost();
    });
    root.querySelector("#out-task-sel")?.addEventListener("change", (ev) => {
      state.taskId = ev.target.value;
      state.page = 1;
      load();
    });
    root.querySelector("#out-q")?.addEventListener(
      "input",
      UI.debounce((ev) => {
        state.q = ev.target.value;
        state.page = 1;
        renderTableHost();
      }, 150)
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

    const host = root.querySelector("#out-table-host");
    host?.addEventListener("click", (ev) => {
      const pageBtn = ev.target.closest("[data-out-page]");
      if (pageBtn && !pageBtn.disabled) {
        state.page = Number(pageBtn.dataset.outPage);
        renderTableHost();
        return;
      }
      const fRow = ev.target.closest("tr[data-fid]");
      if (fRow) {
        openFindingDrawer(Number(fRow.dataset.fid));
        return;
      }
      const grpRow = ev.target.closest("tr[data-grp-type]");
      if (grpRow) {
        state.q = grpRow.dataset.grpType || "";
        state.viewMode = "list";
        state.page = 1;
        const qInp = root.querySelector("#out-q");
        if (qInp) qInp.value = state.q;
        root.querySelectorAll("[data-fmode]").forEach((b) => b.classList.toggle("active", b.dataset.fmode === "list"));
        renderTableHost();
        return;
      }
      const treeRow = ev.target.closest("tr[data-tree-host]");
      if (treeRow) {
        const h = treeRow.dataset.treeHost || "";
        state.q = h === "unlinked" ? "" : h;
        state.viewMode = "list";
        state.page = 1;
        const qInp = root.querySelector("#out-q");
        if (qInp) qInp.value = state.q;
        root.querySelectorAll("[data-fmode]").forEach((b) => b.classList.toggle("active", b.dataset.fmode === "list"));
        renderTableHost();
      }
    });

    root.querySelectorAll("[data-goto-task]").forEach((el) => {
      el.addEventListener("click", () => {
        window.location.hash = `#/missions?task=${el.dataset.gotoTask}`;
      });
    });
  }

  async function load() {
    if (!currentRoot) return;
    try {
      const taskQs = state.taskId ? `?task_id=${encodeURIComponent(state.taskId)}` : "";
      const fTaskQs = state.taskId ? `&task_id=${encodeURIComponent(state.taskId)}` : "";
      const [health, metrics, fRes, tRes, apRes, judge, budgetRes, grpRes, treeRes] = await Promise.all([
        Api.get("/health", { auth: false }),
        Api.get("/metrics", { abortKey: "out_metrics" }),
        Api.get(`/findings?brief=true&limit=500${fTaskQs}`, { abortKey: "out_findings" }),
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
      state.findingsTotal = Number((fRes && fRes.total) ?? state.findings.length);
      state.sevCounts = (fRes && fRes.severity_counts) || {
        critical: state.findings.filter((f) => String(f.severity).toLowerCase() === "critical").length,
        high: state.findings.filter((f) => String(f.severity).toLowerCase() === "high").length,
        medium: state.findings.filter((f) => String(f.severity).toLowerCase() === "medium").length,
        low: state.findings.filter((f) => String(f.severity).toLowerCase() === "low").length,
        info: state.findings.filter((f) => String(f.severity).toLowerCase() === "info").length,
      };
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
    root.innerHTML = `<div class="card">${UI.skeleton(5)}</div>`;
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
