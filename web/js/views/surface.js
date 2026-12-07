const SurfaceView = (() => {
  let state = {
    mode: "assets",
    counts: null,
    companies: [],
    collections: [],
    assets: [],
    kind: "all",
    companyId: "",
    collectionId: "",
    q: "",
    cursorStack: [],
    cursorId: null,
    selectedIds: new Set(),
    traffic: [],
    trQ: "",
    trHost: "",
    trMethod: "",
    trStatus: "",
    drifts: [],
  };

  let currentRoot = null;

  function openImportModal() {
    UI.openModal({
      title: "批量导入资产",
      bodyHtml: `
        <div class="muted" style="margin-bottom:8px">支持每行一个 URL / 域名 / IP（自动识别协议与类型），或直接粘贴 JSON 数组。</div>
        <div class="form-grid" style="margin-bottom:10px">
          <label class="field">关联集合 (可选)<select id="imp-col"><option value="">无</option>${state.collections
            .map((c) => `<option value="${c.id}">${UI.esc(c.name)}</option>`)
            .join("")}</select></label>
          <label class="field">默认类型 (非 URL 行)<select id="imp-kind">
            <option value="subdomain">subdomain</option>
            <option value="root_domain">root_domain</option>
            <option value="ip">ip</option>
            <option value="service">service</option>
          </select></label>
        </div>
        <textarea id="imp-lines" style="min-height:160px" placeholder="https://api.example.com&#10;admin.example.com&#10;10.0.0.1"></textarea>
      `,
      actionsHtml: `<button class="btn" id="imp-cancel">取消</button><button class="btn primary" id="imp-go">立即导入</button>`,
      onMount: (root) => {
        root.querySelector("#imp-cancel")?.addEventListener("click", UI.closeOverlay);
        root.querySelector("#imp-go")?.addEventListener("click", async () => {
          const raw = root.querySelector("#imp-lines").value.trim();
          if (!raw) return;
          const colVal = root.querySelector("#imp-col").value;
          const defKind = root.querySelector("#imp-kind").value;
          let assets = [];
          if (raw.startsWith("[")) {
            try {
              assets = JSON.parse(raw);
            } catch (e) {
              return UI.toast(`JSON 解析失败: ${e.message}`, "err");
            }
          } else {
            assets = raw
              .split(/\r?\n/)
              .map((l) => l.trim())
              .filter(Boolean)
              .map((line) => {
                if (/^https?:\/\//i.test(line)) {
                  return { kind: "service", host: line };
                }
                if (/^(\d{1,3}\.){3}\d{1,3}(:\d+)?$/.test(line)) {
                  const [ip, port] = line.split(":");
                  return port
                    ? { kind: "service", host: ip, ip, port: Number(port), proto_or_method: "tcp" }
                    : { kind: "ip", host: ip, ip };
                }
                return { kind: defKind, host: line };
              });
          }
          try {
            const rep = await Api.post("/assets/batch", {
              assets,
              collection_id: colVal ? Number(colVal) : null,
              link_parents: true,
            });
            UI.closeOverlay();
            UI.toast(`导入完成：新增 ${rep.inserted}，更新 ${rep.updated}`, "ok");
            loadAssets(true);
          } catch (e) {
            UI.toast(e.message, "err");
          }
        });
      },
    });
  }

  function openShodanDrawer() {
    UI.openDrawer({
      title: "Shodan 全球资产与漏洞画像同步",
      subtitle: "凭据积分探活 · 零积分统计 · 批量检索入库 · 单 IP 端口与 CVE 被动画像",
      bodyHtml: `<div class="muted">正在读取 Shodan 凭据状态...</div>`,
      onMount: async (root) => {
        let st = { configured: false, reachable: false, base_url: "https://api.shodan.io", api_key_hint: "", plan: "", query_credits: 0, scan_credits: 0 };
        try {
          st = await Api.get("/sync/shodan/status");
        } catch {
          // keep default
        }
        const bd = root.querySelector("#sg-overlay-body");
        if (!bd) return;
        bd.innerHTML = `
          <div class="banner ${st.reachable ? "info" : "warn"}">
            <span>状态: ${st.configured ? (st.reachable ? `已连接 (${UI.esc(st.plan || "active")})` : "已保存 Key 但不可达") : "未配置 API Key"}</span>
            <span class="mono tnum">Query ${st.query_credits || 0} · Scan ${st.scan_credits || 0}</span>
          </div>
          <div class="card" style="margin-bottom:12px">
            <div class="card-title" style="margin-bottom:8px">API 凭据配置</div>
            <div class="form-grid">
              <input id="sh-key" type="password" placeholder="Shodan API Key (${UI.esc(st.api_key_hint || "留空不改")})">
              <input id="sh-base" placeholder="https://api.shodan.io" value="${UI.esc(st.base_url || "https://api.shodan.io")}">
              <button class="btn primary" id="sh-save">保存凭据</button>
            </div>
          </div>
          <div class="card" style="margin-bottom:12px">
            <div class="card-title" style="margin-bottom:8px">查询统计、预览与批量同步</div>
            <div class="form-grid">
              <input id="sh-q" placeholder='如 hostname:example.com 或 org:"Acme" port:443'>
              <input id="sh-col" placeholder="目标合集名" value="shodan-sync">
              <input id="sh-max" type="number" value="200" min="1" max="2000" placeholder="最大条数">
            </div>
            <div class="toolbar" style="margin-top:10px;margin-bottom:0">
              <button class="btn" id="sh-count">计数 (0积分)</button>
              <button class="btn" id="sh-preview">预览 (最多20条)</button>
              <button class="btn primary" id="sh-sync">同步落库到合集</button>
            </div>
          </div>
          <div class="card" style="margin-bottom:12px">
            <div class="card-title" style="margin-bottom:8px">单 IP 深度端口 / 指纹 / CVE 画像</div>
            <div class="form-grid">
              <input id="sh-ip" placeholder="目标 IPv4/IPv6，如 1.1.1.1">
              <input id="sh-host-col" placeholder="保存集合名 (可选)">
            </div>
            <div class="toolbar" style="margin-top:10px;margin-bottom:0">
              <button class="btn" id="sh-host-lookup">查单IP画像</button>
              <button class="btn primary" id="sh-host-save">查并入库</button>
            </div>
          </div>
          <div id="sh-out"></div>`;

        bd.querySelector("#sh-save")?.addEventListener("click", async () => {
          try {
            const res = await Api.post("/sync/shodan/creds", {
              api_key: bd.querySelector("#sh-key").value.trim(),
              base_url: bd.querySelector("#sh-base").value.trim(),
            });
            UI.toast(res.reachable ? "Shodan 凭据已保存并连通" : "Shodan 凭据已保存", res.reachable ? "ok" : "info");
          } catch (e) {
            UI.toast(e.message, "err");
          }
        });
        bd.querySelector("#sh-count")?.addEventListener("click", async () => {
          const out = bd.querySelector("#sh-out");
          out.innerHTML = `<div class="muted">统计中...</div>`;
          try {
            const res = await Api.post("/sync/shodan/count", {
              query: bd.querySelector("#sh-q").value.trim(),
            });
            out.innerHTML = `<pre class="codebox">${UI.esc(JSON.stringify(res, null, 2))}</pre>`;
          } catch (e) {
            out.innerHTML = `<div class="empty">${UI.esc(e.message)}</div>`;
          }
        });
        bd.querySelector("#sh-preview")?.addEventListener("click", async () => {
          const out = bd.querySelector("#sh-out");
          out.innerHTML = `<div class="muted">检索预览中...</div>`;
          try {
            const res = await Api.post("/sync/shodan/preview", {
              query: bd.querySelector("#sh-q").value.trim(),
              limit: 20,
            });
            out.innerHTML = `<pre class="codebox">${UI.esc(JSON.stringify(res, null, 2))}</pre>`;
          } catch (e) {
            out.innerHTML = `<div class="empty">${UI.esc(e.message)}</div>`;
          }
        });
        bd.querySelector("#sh-sync")?.addEventListener("click", async () => {
          try {
            const res = await Api.post("/sync/shodan/sync", {
              query: bd.querySelector("#sh-q").value.trim(),
              collection_name: bd.querySelector("#sh-col").value.trim() || "shodan-sync",
              max_results: Number(bd.querySelector("#sh-max").value || 200),
            });
            bd.querySelector("#sh-out").innerHTML = `<pre class="codebox">${UI.esc(JSON.stringify(res, null, 2))}</pre>`;
            UI.toast("Shodan 资产同步完成", "ok");
            Api.invalidate("collections");
            loadAssets(true);
          } catch (e) {
            UI.toast(e.message, "err");
          }
        });
        const runHost = async (save) => {
          const out = bd.querySelector("#sh-out");
          const ip = bd.querySelector("#sh-ip").value.trim();
          if (!ip) return UI.toast("请填写目标 IP", "err");
          out.innerHTML = `<div class="muted">查询中...</div>`;
          try {
            const res = await Api.post("/sync/shodan/host", {
              ip,
              save,
              collection_name: bd.querySelector("#sh-host-col").value.trim(),
            });
            out.innerHTML = `<pre class="codebox">${UI.esc(JSON.stringify(res, null, 2))}</pre>`;
            if (save) {
              UI.toast(`IP ${ip} Shodan 画像已落库`, "ok");
              Api.invalidate("collections");
              loadAssets(true);
            }
          } catch (e) {
            out.innerHTML = `<div class="empty">${UI.esc(e.message)}</div>`;
          }
        };
        bd.querySelector("#sh-host-lookup")?.addEventListener("click", () => runHost(false));
        bd.querySelector("#sh-host-save")?.addEventListener("click", () => runHost(true));
      },
    });
  }

  function openCompanyModal() {
    const drawModal = (root) => {
      root.querySelector("#sg-overlay-body").innerHTML = `
        <div class="toolbar">
          <input id="cmp-new-name" placeholder="新增企业/组织名称" style="flex:1">
          <button class="btn primary sm" id="cmp-add-btn">创建企业</button>
          <button class="btn sm" id="cmp-reattrib">重算资产归属</button>
        </div>
        <div class="card" style="margin-bottom:12px">
          <div class="card-title" style="margin-bottom:8px">为企业绑定资产归属规则 (ScopeIndex 无锁热更新)</div>
          <div class="form-grid">
            <select id="sc-cid">${state.companies
              .map((c) => `<option value="${c.id}">${UI.esc(c.name)}</option>`)
              .join("")}</select>
            <select id="sc-kind">
              <option value="domain">domain</option>
              <option value="ip">ip</option>
              <option value="cidr">cidr</option>
              <option value="icp">icp</option>
              <option value="keyword">keyword</option>
            </select>
            <input id="sc-val" placeholder="如 example.com 或 10.0.0.0/24">
            <button class="btn primary" id="sc-add-btn">绑定规则</button>
          </div>
        </div>
        <div class="feed-list">
          ${
            state.companies.length
              ? state.companies
                  .map(
                    (c) => `<div class="feed-item"><strong>#${c.id} ${UI.esc(c.name)}</strong> <span class="muted mono">${UI.esc(c.nkey)}</span></div>`
                  )
                  .join("")
              : `<div class="empty">暂无企业记录</div>`
          }
        </div>`;

      root.querySelector("#cmp-add-btn")?.addEventListener("click", async () => {
        const name = root.querySelector("#cmp-new-name").value.trim();
        if (!name) return;
        try {
          await Api.post("/companies", { name });
          UI.toast("企业已创建", "ok");
          const cRes = await Api.get("/companies");
          state.companies = cRes.items || [];
          drawModal(root);
          render();
        } catch (e) {
          UI.toast(e.message, "err");
        }
      });

      root.querySelector("#sc-add-btn")?.addEventListener("click", async () => {
        const cid = root.querySelector("#sc-cid").value;
        const kind = root.querySelector("#sc-kind").value;
        const value = root.querySelector("#sc-val").value.trim();
        if (!cid || !value) return;
        try {
          await Api.post(`/companies/${cid}/scope`, { kind, value });
          UI.toast("企业范围已更新", "ok");
        } catch (e) {
          UI.toast(e.message, "err");
        }
      });

      root.querySelector("#cmp-reattrib")?.addEventListener("click", async () => {
        try {
          const r = await Api.post("/companies/reattribute", {});
          UI.toast(`已完成全量归属重算，更新 ${r.reattributed || 0} 条资产`, "ok");
          loadAssets(false);
        } catch (e) {
          UI.toast(e.message, "err");
        }
      });
    };

    UI.openModal({
      title: "企业与资产归属管理",
      bodyHtml: "",
      onMount: drawModal,
    });
  }

  function openFofaDrawer() {
    UI.openDrawer({
      title: "FOFA 资产测绘同步",
      subtitle: "凭据检验 · 结果预览 · 增量去重写入资产合集",
      bodyHtml: `<div class="muted">正在检测 FOFA 凭据状态...</div>`,
      onMount: async (root) => {
        let st = { configured: false, reachable: false, email: "" };
        try {
          st = await Api.get("/sync/fofa/status");
        } catch {
          // keep default
        }
        const bd = root.querySelector("#sg-overlay-body");
        bd.innerHTML = `
          <div class="banner ${st.reachable ? "info" : "warn"}">
            <span>状态: ${st.configured ? (st.reachable ? "已连接" : "已保存凭据但不可达") : "未配置 Key"}</span>
            <span class="mono">${UI.esc(st.email || "")}</span>
          </div>
          <div class="card" style="margin-bottom:12px">
            <div class="card-title" style="margin-bottom:8px">凭据配置</div>
            <div class="form-grid">
              <input id="ff-email" placeholder="FOFA Email" value="${UI.esc(st.email || "")}">
              <input id="ff-key" type="password" placeholder="FOFA API Key (留空不改)">
              <button class="btn primary" id="ff-save">保存凭据</button>
            </div>
          </div>
          <div class="card" style="margin-bottom:12px">
            <div class="card-title" style="margin-bottom:8px">查询与同步</div>
            <div class="form-grid">
              <input id="ff-q" placeholder='语法，如 domain="example.com"'>
              <input id="ff-col" placeholder="目标合集名" value="fofa-sync">
              <input id="ff-max" type="number" value="200" placeholder="最大条数">
            </div>
            <div class="toolbar" style="margin-top:10px;margin-bottom:0">
              <button class="btn" id="ff-preview">预览 (最多20条)</button>
              <button class="btn primary" id="ff-sync">同步落库到合集</button>
            </div>
          </div>
          <div id="ff-out"></div>`;

        bd.querySelector("#ff-save")?.addEventListener("click", async () => {
          try {
            await Api.post("/sync/fofa/creds", {
              email: bd.querySelector("#ff-email").value.trim(),
              key: bd.querySelector("#ff-key").value.trim(),
            });
            UI.toast("FOFA 凭据已保存", "ok");
          } catch (e) {
            UI.toast(e.message, "err");
          }
        });
        bd.querySelector("#ff-preview")?.addEventListener("click", async () => {
          const out = bd.querySelector("#ff-out");
          out.innerHTML = `<div class="muted">查询中...</div>`;
          try {
            const res = await Api.post("/sync/fofa/preview", {
              query: bd.querySelector("#ff-q").value.trim(),
              limit: 20,
            });
            out.innerHTML = `<pre class="codebox">${UI.esc(JSON.stringify(res.items || [], null, 2))}</pre>`;
          } catch (e) {
            out.innerHTML = `<div class="empty">${UI.esc(e.message)}</div>`;
          }
        });
        bd.querySelector("#ff-sync")?.addEventListener("click", async () => {
          try {
            const res = await Api.post("/sync/fofa/sync", {
              query: bd.querySelector("#ff-q").value.trim(),
              collection_name: bd.querySelector("#ff-col").value.trim() || "fofa-sync",
              max_results: Number(bd.querySelector("#ff-max").value || 200),
            });
            UI.toast(`FOFA 同步完成: ${JSON.stringify(res)}`, "ok");
            loadAssets(true);
          } catch (e) {
            UI.toast(e.message, "err");
          }
        });
      },
    });
  }

  function openShodanDrawer() {
    UI.openDrawer({
      title: "Shodan 全球资产与漏洞画像同步",
      subtitle: "凭据积分探活 · 零积分统计 · 批量检索入库 · 单 IP 端口与 CVE 被动画像",
      bodyHtml: `<div class="muted">正在读取 Shodan 凭据状态...</div>`,
      onMount: async (root) => {
        let st = { configured: false, reachable: false, base_url: "https://api.shodan.io", api_key_hint: "", plan: "", query_credits: 0, scan_credits: 0 };
        try {
          st = await Api.get("/sync/shodan/status");
        } catch {
          // keep default
        }
        const bd = root.querySelector("#sg-overlay-body");
        if (!bd) return;
        bd.innerHTML = `
          <div class="banner ${st.reachable ? "info" : "warn"}">
            <span>状态: ${st.configured ? (st.reachable ? `已连接 (${UI.esc(st.plan || "active")})` : "已保存 Key 但不可达") : "未配置 API Key"}</span>
            <span class="mono tnum">Query ${st.query_credits || 0} · Scan ${st.scan_credits || 0}</span>
          </div>
          <div class="card" style="margin-bottom:12px">
            <div class="card-title" style="margin-bottom:8px">API 凭据配置</div>
            <div class="form-grid">
              <input id="sh-key" type="password" placeholder="Shodan API Key (${UI.esc(st.api_key_hint || "留空不改")})">
              <input id="sh-base" placeholder="https://api.shodan.io" value="${UI.esc(st.base_url || "https://api.shodan.io")}">
              <button class="btn primary" id="sh-save">保存凭据</button>
            </div>
          </div>
          <div class="card" style="margin-bottom:12px">
            <div class="card-title" style="margin-bottom:8px">查询统计、预览与批量同步</div>
            <div class="form-grid">
              <input id="sh-q" placeholder='如 hostname:example.com 或 org:"Acme" port:443'>
              <input id="sh-col" placeholder="目标合集名" value="shodan-sync">
              <input id="sh-max" type="number" value="200" min="1" max="2000" placeholder="最大条数">
            </div>
            <div class="toolbar" style="margin-top:10px;margin-bottom:0">
              <button class="btn" id="sh-count">计数 (0积分)</button>
              <button class="btn" id="sh-preview">预览 (最多20条)</button>
              <button class="btn primary" id="sh-sync">同步落库到合集</button>
            </div>
          </div>
          <div class="card" style="margin-bottom:12px">
            <div class="card-title" style="margin-bottom:8px">单 IP 深度端口 / 指纹 / CVE 画像</div>
            <div class="form-grid">
              <input id="sh-ip" placeholder="目标 IPv4/IPv6，如 1.1.1.1">
              <input id="sh-host-col" placeholder="保存集合名 (可选)">
            </div>
            <div class="toolbar" style="margin-top:10px;margin-bottom:0">
              <button class="btn" id="sh-host-lookup">查单IP画像</button>
              <button class="btn primary" id="sh-host-save">查并入库</button>
            </div>
          </div>
          <div id="sh-out"></div>`;

        bd.querySelector("#sh-save")?.addEventListener("click", async () => {
          try {
            const res = await Api.post("/sync/shodan/creds", {
              api_key: bd.querySelector("#sh-key").value.trim(),
              base_url: bd.querySelector("#sh-base").value.trim(),
            });
            UI.toast(res.reachable ? "Shodan 凭据已保存并连通" : "Shodan 凭据已保存", res.reachable ? "ok" : "info");
          } catch (e) {
            UI.toast(e.message, "err");
          }
        });
        bd.querySelector("#sh-count")?.addEventListener("click", async () => {
          const out = bd.querySelector("#sh-out");
          out.innerHTML = `<div class="muted">统计中...</div>`;
          try {
            const res = await Api.post("/sync/shodan/count", {
              query: bd.querySelector("#sh-q").value.trim(),
            });
            out.innerHTML = `<pre class="codebox">${UI.esc(JSON.stringify(res, null, 2))}</pre>`;
          } catch (e) {
            out.innerHTML = `<div class="empty">${UI.esc(e.message)}</div>`;
          }
        });
        bd.querySelector("#sh-preview")?.addEventListener("click", async () => {
          const out = bd.querySelector("#sh-out");
          out.innerHTML = `<div class="muted">检索预览中...</div>`;
          try {
            const res = await Api.post("/sync/shodan/preview", {
              query: bd.querySelector("#sh-q").value.trim(),
              limit: 20,
            });
            out.innerHTML = `<pre class="codebox">${UI.esc(JSON.stringify(res, null, 2))}</pre>`;
          } catch (e) {
            out.innerHTML = `<div class="empty">${UI.esc(e.message)}</div>`;
          }
        });
        bd.querySelector("#sh-sync")?.addEventListener("click", async () => {
          try {
            const res = await Api.post("/sync/shodan/sync", {
              query: bd.querySelector("#sh-q").value.trim(),
              collection_name: bd.querySelector("#sh-col").value.trim() || "shodan-sync",
              max_results: Number(bd.querySelector("#sh-max").value || 200),
            });
            bd.querySelector("#sh-out").innerHTML = `<pre class="codebox">${UI.esc(JSON.stringify(res, null, 2))}</pre>`;
            UI.toast("Shodan 资产同步完成", "ok");
            Api.invalidate("collections");
            loadAssets(true);
          } catch (e) {
            UI.toast(e.message, "err");
          }
        });
        const runHost = async (save) => {
          const out = bd.querySelector("#sh-out");
          const ip = bd.querySelector("#sh-ip").value.trim();
          if (!ip) return UI.toast("请填写目标 IP", "err");
          out.innerHTML = `<div class="muted">查询中...</div>`;
          try {
            const res = await Api.post("/sync/shodan/host", {
              ip,
              save,
              collection_name: bd.querySelector("#sh-host-col").value.trim(),
            });
            out.innerHTML = `<pre class="codebox">${UI.esc(JSON.stringify(res, null, 2))}</pre>`;
            if (save) {
              UI.toast(`IP ${ip} Shodan 画像已落库`, "ok");
              Api.invalidate("collections");
              loadAssets(true);
            }
          } catch (e) {
            out.innerHTML = `<div class="empty">${UI.esc(e.message)}</div>`;
          }
        };
        bd.querySelector("#sh-host-lookup")?.addEventListener("click", () => runHost(false));
        bd.querySelector("#sh-host-save")?.addEventListener("click", () => runHost(true));
      },
    });
  }

  function openScopeSentryDrawer() {
    UI.openDrawer({
      title: "ScopeSentry 资产同步",
      subtitle: "接入外部 ScopeSentry 实例，按项目拉取增量写入资产库",
      bodyHtml: `<div class="muted">正在读取 ScopeSentry 配置...</div>`,
      onMount: async (root) => {
        let st = { configured: false, base_url: "", api_key_hint: "" };
        let projects = [];
        try {
          st = await Api.get("/sync/scopesentry/status");
          if (st.configured) {
            const pRes = await Api.get("/sync/scopesentry/projects");
            projects = (pRes && pRes.items) || [];
          }
        } catch {
          // keep default
        }
        const bd = root.querySelector("#sg-overlay-body");
        if (!bd) return;
        bd.innerHTML = `
          <div class="banner ${st.configured ? "info" : "warn"}">
            <span>状态: ${st.configured ? "已配置凭据" : "未配置凭据"}</span>
            <span class="mono">${UI.esc(st.base_url || "")}</span>
          </div>
          <div class="card" style="margin-bottom:12px">
            <div class="card-title" style="margin-bottom:8px">服务端连接凭据</div>
            <div class="form-grid">
              <input id="ss-url" placeholder="https://scopesentry.internal" value="${UI.esc(st.base_url || "")}">
              <input id="ss-key" type="password" placeholder="API Key (提示: ${UI.esc(st.api_key_hint || "未设置")})">
              <button class="btn primary" id="ss-save">保存并测试连接</button>
            </div>
          </div>
          <div class="card" style="margin-bottom:12px">
            <div class="card-hd">
              <div class="card-title">选择项目并同步</div>
              <button class="btn sm" id="ss-load-proj">刷新项目列表</button>
            </div>
            <div class="form-grid">
              <select id="ss-proj">
                ${
                  projects.length
                    ? projects.map((p) => `<option value="${UI.esc(p.id)}">${UI.esc(p.name)} (${UI.esc(p.id)})</option>`).join("")
                    : `<option value="">请先配置凭据并刷新项目</option>`
                }
              </select>
              <input id="ss-col" placeholder="目标合集名 (可选)">
              <input id="ss-max" type="number" value="500" min="1" max="2000">
              <button class="btn primary" id="ss-sync">立即同步项目资产</button>
            </div>
          </div>
          <div id="ss-out"></div>`;

        bd.querySelector("#ss-save")?.addEventListener("click", async () => {
          try {
            const res = await Api.post("/sync/scopesentry/creds", {
              base_url: bd.querySelector("#ss-url").value.trim(),
              api_key: bd.querySelector("#ss-key").value.trim(),
            });
            UI.toast(res.connected ? "凭据已保存且连通" : "凭据已保存（当前端点不可达）", res.connected ? "ok" : "info");
          } catch (e) {
            UI.toast(e.message, "err");
          }
        });

        bd.querySelector("#ss-load-proj")?.addEventListener("click", async () => {
          try {
            const pRes = await Api.get("/sync/scopesentry/projects");
            const items = (pRes && pRes.items) || [];
            const sel = bd.querySelector("#ss-proj");
            sel.innerHTML = items.length
              ? items.map((p) => `<option value="${UI.esc(p.id)}">${UI.esc(p.name)} (${UI.esc(p.id)})</option>`).join("")
              : `<option value="">未返回项目</option>`;
            UI.toast(`已拉取 ${items.length} 个项目`, "ok");
          } catch (e) {
            UI.toast(e.message, "err");
          }
        });

        bd.querySelector("#ss-sync")?.addEventListener("click", async () => {
          const project_id = bd.querySelector("#ss-proj").value.trim();
          if (!project_id) return UI.toast("请选择或配置项目", "err");
          try {
            const res = await Api.post("/sync/scopesentry/sync", {
              project_id,
              collection_name: bd.querySelector("#ss-col").value.trim(),
              max_results: Number(bd.querySelector("#ss-max").value || 500),
            });
            bd.querySelector("#ss-out").innerHTML = `<pre class="codebox">${UI.esc(JSON.stringify(res, null, 2))}</pre>`;
            UI.toast("ScopeSentry 资产同步完成", "ok");
            Api.invalidate("collections");
            loadAssets(true);
          } catch (e) {
            UI.toast(e.message, "err");
          }
        });
      },
    });
  }

  function openShodanDrawer() {
    UI.openDrawer({
      title: "Shodan 全球资产与漏洞画像同步",
      subtitle: "凭据积分探活 · 零积分统计 · 批量检索入库 · 单 IP 端口与 CVE 被动画像",
      bodyHtml: `<div class="muted">正在读取 Shodan 凭据状态...</div>`,
      onMount: async (root) => {
        let st = { configured: false, reachable: false, base_url: "https://api.shodan.io", api_key_hint: "", plan: "", query_credits: 0, scan_credits: 0 };
        try {
          st = await Api.get("/sync/shodan/status");
        } catch {
          // keep default
        }
        const bd = root.querySelector("#sg-overlay-body");
        if (!bd) return;
        bd.innerHTML = `
          <div class="banner ${st.reachable ? "info" : "warn"}">
            <span>状态: ${st.configured ? (st.reachable ? `已连接 (${UI.esc(st.plan || "active")})` : "已保存 Key 但不可达") : "未配置 API Key"}</span>
            <span class="mono tnum">Query ${st.query_credits || 0} · Scan ${st.scan_credits || 0}</span>
          </div>
          <div class="card" style="margin-bottom:12px">
            <div class="card-title" style="margin-bottom:8px">API 凭据配置</div>
            <div class="form-grid">
              <input id="sh-key" type="password" placeholder="Shodan API Key (${UI.esc(st.api_key_hint || "留空不改")})">
              <input id="sh-base" placeholder="https://api.shodan.io" value="${UI.esc(st.base_url || "https://api.shodan.io")}">
              <button class="btn primary" id="sh-save">保存凭据</button>
            </div>
          </div>
          <div class="card" style="margin-bottom:12px">
            <div class="card-title" style="margin-bottom:8px">查询统计、预览与批量同步</div>
            <div class="form-grid">
              <input id="sh-q" placeholder='如 hostname:example.com 或 org:"Acme" port:443'>
              <input id="sh-col" placeholder="目标合集名" value="shodan-sync">
              <input id="sh-max" type="number" value="200" min="1" max="2000" placeholder="最大条数">
            </div>
            <div class="toolbar" style="margin-top:10px;margin-bottom:0">
              <button class="btn" id="sh-count">计数 (0积分)</button>
              <button class="btn" id="sh-preview">预览 (最多20条)</button>
              <button class="btn primary" id="sh-sync">同步落库到合集</button>
            </div>
          </div>
          <div class="card" style="margin-bottom:12px">
            <div class="card-title" style="margin-bottom:8px">单 IP 深度端口 / 指纹 / CVE 画像</div>
            <div class="form-grid">
              <input id="sh-ip" placeholder="目标 IPv4/IPv6，如 1.1.1.1">
              <input id="sh-host-col" placeholder="保存集合名 (可选)">
            </div>
            <div class="toolbar" style="margin-top:10px;margin-bottom:0">
              <button class="btn" id="sh-host-lookup">查单IP画像</button>
              <button class="btn primary" id="sh-host-save">查并入库</button>
            </div>
          </div>
          <div id="sh-out"></div>`;

        bd.querySelector("#sh-save")?.addEventListener("click", async () => {
          try {
            const res = await Api.post("/sync/shodan/creds", {
              api_key: bd.querySelector("#sh-key").value.trim(),
              base_url: bd.querySelector("#sh-base").value.trim(),
            });
            UI.toast(res.reachable ? "Shodan 凭据已保存并连通" : "Shodan 凭据已保存", res.reachable ? "ok" : "info");
          } catch (e) {
            UI.toast(e.message, "err");
          }
        });
        bd.querySelector("#sh-count")?.addEventListener("click", async () => {
          const out = bd.querySelector("#sh-out");
          out.innerHTML = `<div class="muted">统计中...</div>`;
          try {
            const res = await Api.post("/sync/shodan/count", {
              query: bd.querySelector("#sh-q").value.trim(),
            });
            out.innerHTML = `<pre class="codebox">${UI.esc(JSON.stringify(res, null, 2))}</pre>`;
          } catch (e) {
            out.innerHTML = `<div class="empty">${UI.esc(e.message)}</div>`;
          }
        });
        bd.querySelector("#sh-preview")?.addEventListener("click", async () => {
          const out = bd.querySelector("#sh-out");
          out.innerHTML = `<div class="muted">检索预览中...</div>`;
          try {
            const res = await Api.post("/sync/shodan/preview", {
              query: bd.querySelector("#sh-q").value.trim(),
              limit: 20,
            });
            out.innerHTML = `<pre class="codebox">${UI.esc(JSON.stringify(res, null, 2))}</pre>`;
          } catch (e) {
            out.innerHTML = `<div class="empty">${UI.esc(e.message)}</div>`;
          }
        });
        bd.querySelector("#sh-sync")?.addEventListener("click", async () => {
          try {
            const res = await Api.post("/sync/shodan/sync", {
              query: bd.querySelector("#sh-q").value.trim(),
              collection_name: bd.querySelector("#sh-col").value.trim() || "shodan-sync",
              max_results: Number(bd.querySelector("#sh-max").value || 200),
            });
            bd.querySelector("#sh-out").innerHTML = `<pre class="codebox">${UI.esc(JSON.stringify(res, null, 2))}</pre>`;
            UI.toast("Shodan 资产同步完成", "ok");
            Api.invalidate("collections");
            loadAssets(true);
          } catch (e) {
            UI.toast(e.message, "err");
          }
        });
        const runHost = async (save) => {
          const out = bd.querySelector("#sh-out");
          const ip = bd.querySelector("#sh-ip").value.trim();
          if (!ip) return UI.toast("请填写目标 IP", "err");
          out.innerHTML = `<div class="muted">查询中...</div>`;
          try {
            const res = await Api.post("/sync/shodan/host", {
              ip,
              save,
              collection_name: bd.querySelector("#sh-host-col").value.trim(),
            });
            out.innerHTML = `<pre class="codebox">${UI.esc(JSON.stringify(res, null, 2))}</pre>`;
            if (save) {
              UI.toast(`IP ${ip} Shodan 画像已落库`, "ok");
              Api.invalidate("collections");
              loadAssets(true);
            }
          } catch (e) {
            out.innerHTML = `<div class="empty">${UI.esc(e.message)}</div>`;
          }
        };
        bd.querySelector("#sh-host-lookup")?.addEventListener("click", () => runHost(false));
        bd.querySelector("#sh-host-save")?.addEventListener("click", () => runHost(true));
      },
    });
  }

  async function openTrafficDrawer(tid) {
    UI.openDrawer({
      title: `流量明细 #${tid}`,
      subtitle: "完整请求/响应头与 Zstd 内容寻址大载荷切片",
      bodyHtml: `<div class="muted">加载中...</div>`,
      onMount: async (root) => {
        try {
          const [d, fRes] = await Promise.all([
            Api.get(`/traffic/${tid}`),
            Api.get("/findings?limit=50"),
          ]);
          const findings = (fRes && fRes.items) || [];
          const bd = root.querySelector("#sg-overlay-body");
          bd.innerHTML = `
            <div class="toolbar">
              <span class="badge st-accent mono">${UI.esc(d.method)} ${d.status}</span>
              <span class="mono" style="word-break:break-all">${UI.esc(d.url)}</span>
            </div>
            ${
              findings.length
                ? `<div class="toolbar">
                    <select id="tr-pin-fid">${findings
                      .map((f) => `<option value="${f.id}">#${f.id} ${UI.esc(f.title)}</option>`)
                      .join("")}</select>
                    <button class="btn sm primary" id="tr-pin-btn">钉选到该漏洞 (免疫配额回收)</button>
                  </div>`
                : ""
            }
            <div class="card" style="margin-bottom:10px">
              <div class="card-title" style="margin-bottom:6px">Request</div>
              <pre class="codebox">${UI.esc((d.req_head || "") + "\n" + (d.req_body || ""))}</pre>
              ${
                d.req_blob_hex
                  ? `<div style="margin-top:8px"><button class="btn sm" data-blob="${UI.esc(d.req_blob_hex)}" data-target="tr-req-blob">加载 Zstd Request Blob (${UI.esc(d.req_blob_hex.slice(0, 12))}...)</button><pre id="tr-req-blob" class="codebox hidden" style="margin-top:6px"></pre></div>`
                  : ""
              }
            </div>
            <div class="card">
              <div class="card-title" style="margin-bottom:6px">Response</div>
              <pre class="codebox">${UI.esc((d.resp_head || "") + "\n" + (d.resp_body || ""))}</pre>
              ${
                d.resp_blob_hex
                  ? `<div style="margin-top:8px"><button class="btn sm" data-blob="${UI.esc(d.resp_blob_hex)}" data-target="tr-resp-blob">加载 Zstd Response Blob (${UI.esc(d.resp_blob_hex.slice(0, 12))}...)</button><pre id="tr-resp-blob" class="codebox hidden" style="margin-top:6px"></pre></div>`
                  : ""
              }
            </div>`;

          bd.querySelector("#tr-pin-btn")?.addEventListener("click", async () => {
            const fid = bd.querySelector("#tr-pin-fid").value;
            try {
              await Api.post(`/findings/${fid}/traffic`, { traffic_id: tid });
              UI.toast(`流量 #${tid} 已钉选至漏洞 #${fid}`, "ok");
            } catch (e) {
              UI.toast(e.message, "err");
            }
          });

          bd.querySelectorAll("[data-blob]").forEach((btn) => {
            btn.addEventListener("click", async () => {
              const hash = btn.dataset.blob;
              const target = bd.querySelector(`#${btn.dataset.target}`);
              target.classList.remove("hidden");
              target.textContent = "加载中...";
              try {
                const res = await Api.get(`/traffic/blob/${hash}?offset=0&limit=16384`);
                target.textContent = `${res.content}${res.truncated ? `\n... [已截断，总长 ${res.total_bytes} bytes]` : ""}`;
              } catch (e) {
                target.textContent = e.message;
              }
            });
          });
        } catch (e) {
          root.querySelector("#sg-overlay-body").innerHTML = `<div class="empty">${UI.esc(e.message)}</div>`;
        }
      },
    });
  }

  function render() {
    if (!currentRoot) return;
    const c = state.counts || {};
    currentRoot.innerHTML = `
      <div class="toolbar">
        <div class="seg">
          <button class="${state.mode === "assets" ? "active" : ""}" data-smode="assets">资产与范围 (${UI.fmtNum(c.total || 0)})</button>
          <button class="${state.mode === "traffic" ? "active" : ""}" data-smode="traffic">录痕流量 (FTS5)</button>
          <button class="${state.mode === "drifts" ? "active" : ""}" data-smode="drifts">暴露面漂移 (${state.drifts.length})</button>
        </div>
        <div class="spacer"></div>
        ${
          state.mode === "assets"
            ? `<div class="pills">
                <button class="btn sm primary" id="sf-import">+ 导入资产</button>
                <button class="btn sm" id="sf-enrich">异步补全 DNS/HTTP</button>
                <button class="btn sm" id="sf-companies">企业与范围</button>
                <button class="btn sm" id="sf-fofa">FOFA 同步</button>
                <button class="btn sm" id="sf-shodan">Shodan 同步</button>
                <button class="btn sm" id="sf-scopesentry">ScopeSentry 同步</button>
              </div>`
            : state.mode === "traffic"
            ? `<button class="btn sm danger" id="tr-prune">按配额清理流量</button>`
            : `<button class="btn sm" id="dr-refresh">刷新漂移事件</button>`
        }
      </div>

      ${state.mode === "assets" ? renderAssetsPanel(c) : state.mode === "traffic" ? renderTrafficPanel() : renderDriftsPanel()}
    `;

    wireEvents();
  }

  function renderAssetsPanel(c) {
    const kinds = [
      ["all", `全部 (${c.total || 0})`],
      ["root_domain", `根域 (${c.root_domain || 0})`],
      ["subdomain", `子域 (${c.subdomain || 0})`],
      ["ip", `IP (${c.ip || 0})`],
      ["service", `服务 (${c.service || 0})`],
      ["endpoint", `接口 (${c.endpoint || 0})`],
      ["app", `应用 (${c.app || 0})`],
    ];
    const lastId = state.assets.length ? state.assets[state.assets.length - 1].id : null;

    return `
      <div class="card">
        <div class="toolbar">
          <div class="pills">
            ${kinds
              .map(([k, lbl]) => `<button class="pill ${state.kind === k ? "active" : ""}" data-kind="${k}">${lbl}</button>`)
              .join("")}
          </div>
        </div>
        <div class="toolbar">
          <select id="sf-cmp">
            <option value="">全部企业</option>
            ${state.companies
              .map((cm) => `<option value="${cm.id}" ${state.companyId === String(cm.id) ? "selected" : ""}>${UI.esc(cm.name)}</option>`)
              .join("")}
          </select>
          <select id="sf-col">
            <option value="">全部集合</option>
            ${state.collections
              .map((cl) => `<option value="${cl.id}" ${state.collectionId === String(cl.id) ? "selected" : ""}>${UI.esc(cl.name)} (${cl.asset_count})</option>`)
              .join("")}
          </select>
          ${state.collectionId ? `<button class="btn sm danger" id="sf-del-col">删此合集</button>` : ""}
          <input id="sf-q" class="field-grow" placeholder="搜索主机 / 标题..." value="${UI.esc(state.q)}">
          ${
            state.selectedIds.size
              ? `<button class="btn sm danger" id="sf-del-sel">删除已选 (${state.selectedIds.size})</button>`
              : ""
          }
        </div>
        ${
          state.assets.length
            ? `<div class="table-wrap"><table>
                <thead><tr><th style="width:28px"><input type="checkbox" id="sf-chk-all"></th><th>ID</th><th>类型</th><th>主机 / 路径</th><th>IP:端口</th><th>状态 / 标题</th><th>指纹 / MMH3</th></tr></thead>
                <tbody>
                  ${state.assets
                    .map((a) => {
                      const tech = (a.props && a.props.technologies) || [];
                      const mmh3 = (a.props && a.props.favicon_mmh3) || "";
                      return `<tr>
                        <td><input type="checkbox" class="sf-chk" value="${a.id}" ${state.selectedIds.has(a.id) ? "checked" : ""}></td>
                        <td class="mono tnum">#${a.id}</td>
                        <td><span class="badge st-muted mono">${UI.esc(a.kind)}</span></td>
                        <td class="mono" style="max-width:300px;word-break:break-all">${UI.esc(a.proto_or_method ? `${a.proto_or_method}://` : "")}${UI.esc(a.host)}${UI.esc(a.path || "")}</td>
                        <td class="mono tnum">${UI.esc(a.ip || "-")}${a.port ? `:${a.port}` : ""}</td>
                        <td>${a.status_code ? `<span class="badge st-muted tnum">${a.status_code}</span> ` : ""}${UI.esc(a.title || "-")}</td>
                        <td class="mono muted">${UI.esc(tech.join(", "))}${mmh3 ? ` · ${UI.esc(mmh3)}` : ""}</td>
                      </tr>`;
                    })
                    .join("")}
                </tbody>
              </table></div>
              <div class="toolbar" style="margin-top:10px;margin-bottom:0">
                <span class="muted">Keyset 游标分页（每页 50 条）</span>
                <div class="spacer"></div>
                ${state.cursorStack.length ? `<button class="btn sm" id="sf-prev">上一页</button>` : ""}
                ${state.assets.length >= 50 && lastId ? `<button class="btn sm primary" id="sf-next" data-next="${lastId}">下一页</button>` : ""}
              </div>`
            : `<div class="empty">暂无匹配资产，点击「+ 导入资产」或通过 FOFA 同步引入目标资产</div>`
        }
      </div>`;
  }

  function renderTrafficPanel() {
    return `
      <div class="card">
        <div class="toolbar">
          <input id="tr-q" class="field-grow" placeholder="FTS5 trigram 全文检索 (>=3字符)..." value="${UI.esc(state.trQ)}">
          <input id="tr-host" class="field-sm" placeholder="Host 过滤" value="${UI.esc(state.trHost)}">
          <input id="tr-method" class="field-xs" placeholder="Method" value="${UI.esc(state.trMethod)}">
          <input id="tr-status" class="field-xs" placeholder="状态码" value="${UI.esc(state.trStatus)}">
          <button class="btn primary sm" id="tr-search-btn">检索</button>
        </div>
        ${
          state.traffic.length
            ? `<div class="table-wrap"><table>
                <thead><tr><th>ID</th><th>方法</th><th>Host</th><th>URL</th><th>状态</th><th>Req/Resp</th><th>时间</th></tr></thead>
                <tbody>
                  ${state.traffic
                    .map(
                      (t) => `<tr class="clickable" data-trid="${t.id}">
                        <td class="mono tnum">#${t.id}</td>
                        <td><span class="badge st-accent mono">${UI.esc(t.method)}</span></td>
                        <td class="mono">${UI.esc(t.host)}</td>
                        <td class="mono truncate" style="max-width:340px">${UI.esc(t.url)}</td>
                        <td class="tnum">${t.status}</td>
                        <td class="mono tnum muted">${UI.fmtBytes(t.req_len)} / ${UI.fmtBytes(t.resp_len)}</td>
                        <td class="muted tnum">${UI.fmtTime(t.ts)}</td>
                      </tr>`
                    )
                    .join("")}
                </tbody>
              </table></div>`
            : `<div class="empty">暂无录痕流量（Agent 通过代理发出的 HTTP/HTTPS 请求将自动去重录痕并建 FTS5 索引）</div>`
        }
      </div>`;
  }

  function renderDriftsPanel() {
    return `
      <div class="card">
        <div class="card-hd">
          <div class="card-title">零开销触发器实时漂移监控 (${state.drifts.length})</div>
          <span class="muted" style="font-size:12px">自动捕获资产 Status Code / Title 变更事件</span>
        </div>
        ${
          state.drifts.length
            ? `<div class="table-wrap"><table>
                <thead><tr><th>ID</th><th>主机</th><th>变更字段</th><th>旧值</th><th>新值</th><th>检测时间</th></tr></thead>
                <tbody>
                  ${state.drifts
                    .map(
                      (d) => `<tr>
                        <td class="mono tnum">#${d.id}</td>
                        <td class="mono" style="font-weight:600">${UI.esc(d.host)}</td>
                        <td><span class="badge st-warn mono">${UI.esc(d.kind)}</span></td>
                        <td class="mono muted">${UI.esc(d.old_val || "-")}</td>
                        <td class="mono" style="color:var(--text-strong)">${UI.esc(d.new_val || "-")}</td>
                        <td class="muted tnum">${UI.fmtTime(d.created_at)}</td>
                      </tr>`
                    )
                    .join("")}
                </tbody>
              </table></div>`
            : `<div class="empty">暂无资产状态/标题漂移事件（资产再次入库且状态码或页面标题变化时将自动记录）</div>`
        }
      </div>`;
  }

  function wireEvents() {
    currentRoot.querySelectorAll("[data-smode]").forEach((btn) => {
      btn.addEventListener("click", () => {
        state.mode = btn.dataset.smode;
        if (state.mode === "traffic") loadTraffic();
        else if (state.mode === "drifts") loadDrifts();
        else loadAssets(false);
      });
    });

    currentRoot.querySelector("#sf-import")?.addEventListener("click", openImportModal);
    currentRoot.querySelector("#sf-companies")?.addEventListener("click", openCompanyModal);
    currentRoot.querySelector("#sf-fofa")?.addEventListener("click", openFofaDrawer);
    currentRoot.querySelector("#sf-shodan")?.addEventListener("click", openShodanDrawer);
    currentRoot.querySelector("#sf-scopesentry")?.addEventListener("click", openScopeSentryDrawer);
    currentRoot.querySelector("#dr-refresh")?.addEventListener("click", loadDrifts);
    currentRoot.querySelector("#sf-del-col")?.addEventListener("click", async () => {
      if (!state.collectionId || !window.confirm(`确认删除合集 #${state.collectionId}？`)) return;
      try {
        await Api.del(`/collections/${state.collectionId}`);
        state.collectionId = "";
        Api.invalidate("collections");
        UI.toast("集合已删除", "ok");
        loadAssets(true);
      } catch (e) {
        UI.toast(e.message, "err");
      }
    });
    currentRoot.querySelector("#sf-enrich")?.addEventListener("click", async () => {
      try {
        UI.toast("正在批量补全 DNS / HTTP / Favicon MMH3...", "info");
        const rep = await Api.post("/assets/enrich", { limit: 100, concurrency: 32 });
        UI.toast(`补全完成: DNS=${rep.dns_resolved || 0}, HTTP=${rep.http_probed || 0}`, "ok");
        loadAssets(false);
      } catch (e) {
        UI.toast(e.message, "err");
      }
    });

    currentRoot.querySelectorAll("[data-kind]").forEach((btn) => {
      btn.addEventListener("click", () => {
        state.kind = btn.dataset.kind;
        loadAssets(true);
      });
    });

    currentRoot.querySelector("#sf-cmp")?.addEventListener("change", (ev) => {
      state.companyId = ev.target.value;
      loadAssets(true);
    });
    currentRoot.querySelector("#sf-col")?.addEventListener("change", (ev) => {
      state.collectionId = ev.target.value;
      loadAssets(true);
    });
    currentRoot.querySelector("#sf-q")?.addEventListener(
      "input",
      UI.debounce((ev) => {
        state.q = ev.target.value;
        loadAssets(true);
      }, 220)
    );

    currentRoot.querySelector("#sf-chk-all")?.addEventListener("change", (ev) => {
      if (ev.target.checked) state.assets.forEach((a) => state.selectedIds.add(a.id));
      else state.selectedIds.clear();
      render();
    });
    currentRoot.querySelectorAll(".sf-chk").forEach((chk) => {
      chk.addEventListener("change", () => {
        const id = Number(chk.value);
        if (chk.checked) state.selectedIds.add(id);
        else state.selectedIds.delete(id);
        render();
      });
    });

    currentRoot.querySelector("#sf-del-sel")?.addEventListener("click", async () => {
      const ids = Array.from(state.selectedIds);
      if (!ids.length || !window.confirm(`确认删除选中的 ${ids.length} 条资产？`)) return;
      try {
        await Api.del("/assets", { ids });
        state.selectedIds.clear();
        UI.toast(`已删除 ${ids.length} 条资产`, "ok");
        loadAssets(true);
      } catch (e) {
        UI.toast(e.message, "err");
      }
    });

    currentRoot.querySelector("#sf-next")?.addEventListener("click", (ev) => {
      state.cursorStack.push(state.cursorId);
      state.cursorId = Number(ev.target.dataset.next);
      loadAssets(false);
    });
    currentRoot.querySelector("#sf-prev")?.addEventListener("click", () => {
      state.cursorId = state.cursorStack.pop() ?? null;
      loadAssets(false);
    });

    const runTr = () => {
      state.trQ = currentRoot.querySelector("#tr-q")?.value.trim() || "";
      state.trHost = currentRoot.querySelector("#tr-host")?.value.trim() || "";
      state.trMethod = currentRoot.querySelector("#tr-method")?.value.trim() || "";
      state.trStatus = currentRoot.querySelector("#tr-status")?.value.trim() || "";
      loadTraffic();
    };
    currentRoot.querySelector("#tr-search-btn")?.addEventListener("click", runTr);
    currentRoot.querySelector("#tr-q")?.addEventListener("keydown", (ev) => {
      if (ev.key === "Enter") runTr();
    });

    currentRoot.querySelector("#tr-prune")?.addEventListener("click", async () => {
      try {
        const r = await Api.post("/traffic/prune", {});
        UI.toast(`已按配额清理 ${r.evicted || 0} 条未钉选流量`, "ok");
        loadTraffic();
      } catch (e) {
        UI.toast(e.message, "err");
      }
    });

    currentRoot.querySelectorAll("tr[data-trid]").forEach((row) => {
      row.addEventListener("click", () => openTrafficDrawer(Number(row.dataset.trid)));
    });
  }

  async function loadAssets(resetCursor = false) {
    if (!currentRoot) return;
    if (resetCursor) {
      state.cursorStack = [];
      state.cursorId = null;
    }
    const qs = new URLSearchParams({ limit: "50" });
    if (state.kind !== "all") qs.set("kind", state.kind);
    if (state.companyId) qs.set("company_id", state.companyId);
    if (state.collectionId) qs.set("collection_id", state.collectionId);
    if (state.q.trim()) qs.set("q", state.q.trim());
    if (state.cursorId) qs.set("cursor_id", String(state.cursorId));

    try {
      const [aRes, counts, cRes, colRes] = await Promise.all([
        Api.get(`/assets?${qs.toString()}`, { abortKey: "sf_assets" }),
        Api.get("/assets/counts", { abortKey: "sf_counts" }),
        Api.swr("companies", () => Api.get("/companies"), 8000),
        Api.swr("collections", () => Api.get("/collections"), 8000),
      ]);
      state.assets = (aRes && aRes.items) || [];
      state.counts = counts;
      state.companies = (cRes && cRes.items) || [];
      state.collections = (colRes && colRes.items) || [];
      render();
    } catch (e) {
      if (e.name !== "AbortError") UI.toast(e.message, "err");
    }
  }

  async function loadTraffic() {
    if (!currentRoot) return;
    const qs = new URLSearchParams({ limit: "80" });
    if (state.trQ) qs.set("q", state.trQ);
    if (state.trHost) qs.set("host", state.trHost);
    if (state.trMethod) qs.set("method", state.trMethod.toUpperCase());
    if (state.trStatus && Number(state.trStatus)) qs.set("status", state.trStatus);
    try {
      const res = await Api.get(`/traffic?${qs.toString()}`, { abortKey: "sf_traffic" });
      state.traffic = (res && res.items) || [];
      render();
    } catch (e) {
      if (e.name !== "AbortError") UI.toast(e.message, "err");
    }
  }

  async function loadDrifts() {
    if (!currentRoot) return;
    try {
      const res = await Api.get("/assets/drifts?limit=120", { abortKey: "sf_drifts" });
      state.drifts = (res && res.items) || [];
      render();
    } catch (e) {
      if (e.name !== "AbortError") UI.toast(e.message, "err");
    }
  }

  function mount(root) {
    currentRoot = root;
    root.innerHTML = `<div class="card"><span class="muted">正在加载攻击面与流量工作台...</span></div>`;
    if (state.mode === "traffic") loadTraffic();
    else if (state.mode === "drifts") loadDrifts();
    else loadAssets(true);
    return () => {
      currentRoot = null;
    };
  }

  return { mount, openImportModal, openFofaDrawer, openShodanDrawer, openScopeSentryDrawer };
})();
