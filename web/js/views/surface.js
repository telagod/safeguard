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
    proxySettings: null,
  };

  let currentRoot = null;

  function openAssetDrawer(a) {
    const props = a.props || {};
    const tech = Array.isArray(props.technologies) ? props.technologies : [];
    const mmh3 = props.favicon_mmh3 || "";
    const fullUrl = `${a.proto_or_method ? `${a.proto_or_method}://` : ""}${a.host || ""}${a.path || ""}`;
    UI.openDrawer({
      title: `资产详情 #${a.id}`,
      subtitle: `${a.kind} · ${fullUrl}`,
      bodyHtml: `
        <div class="toolbar">
          ${UI.badge(a.kind, "st-muted mono")}
          ${a.status_code ? UI.badge(`HTTP ${a.status_code}`, a.status_code < 400 ? "st-ok tnum" : "st-warn tnum") : ""}
          ${a.ip ? UI.badge(`${a.ip}${a.port ? `:${a.port}` : ""}`, "st-accent mono tnum") : ""}
          ${mmh3 ? UI.badge(`MMH3 ${mmh3}`, "st-muted mono") : ""}
        </div>
        <div class="card" style="margin-bottom:12px">
          <div class="card-title" style="margin-bottom:6px">完整地址与标题</div>
          <div class="mono wrap-any" style="font-size:12.5px;margin-bottom:6px">${UI.esc(fullUrl || "-")}</div>
          <div class="muted wrap-any">${UI.esc(a.title || "无页面标题")}</div>
        </div>
        ${
          tech.length
            ? `<div class="card" style="margin-bottom:12px">
                <div class="card-title" style="margin-bottom:8px">识别指纹 (${tech.length})</div>
                <div class="pills">${tech.map((t) => UI.badge(t, "st-accent mono", t)).join("")}</div>
              </div>`
            : ""
        }
        <div class="card">
          <div class="card-title" style="margin-bottom:6px">扩展属性 JSON</div>
          <pre class="codebox">${UI.esc(JSON.stringify(props, null, 2))}</pre>
        </div>
      `,
    });
  }

  function openImportModal() {
    UI.openModal({
      title: "批量导入资产",
      bodyHtml: `
        <div class="muted" style="margin-bottom:8px">支持每行一个 URL / 域名 / IP（自动识别协议与类型），或直接粘贴 JSON 数组。</div>
        <div class="form-grid" style="margin-bottom:10px">
          <label class="field">关联集合 (可选)<select id="imp-col"><option value="">无</option>${state.collections
            .map((c) => `<option value="${c.id}">${UI.esc(UI.clip(c.name, 28))}</option>`)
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

  function openCompanyModal() {
    const drawModal = (root) => {
      root.querySelector("#sg-overlay-body").innerHTML = `
        <div class="toolbar">
          <input id="cmp-new-name" class="field-grow" placeholder="新增企业/组织名称">
          <button class="btn primary sm" id="cmp-add-btn">创建企业</button>
          <button class="btn sm" id="cmp-reattrib">重算资产归属</button>
        </div>
        <div class="card" style="margin-bottom:12px">
          <div class="card-title" style="margin-bottom:8px">为企业绑定资产归属规则 (ScopeIndex 无锁热更新)</div>
          <div class="form-grid">
            <select id="sc-cid">${state.companies
              .map((c) => `<option value="${c.id}">${UI.esc(UI.clip(c.name, 26))}</option>`)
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
                    (c) => `<div class="feed-item"><strong class="wrap-any">#${c.id} ${UI.esc(c.name)}</strong> <span class="muted mono">${UI.esc(c.nkey)}</span></div>`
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
          Api.invalidate("companies");
          const cRes = await Api.get("/companies");
          state.companies = cRes.items || [];
          drawModal(root);
          renderAssetsShellAndTable();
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
      bodyHtml: UI.skeleton(5),
      onMount: async (root) => {
        let st = { configured: false, reachable: false, email: "" };
        try {
          st = await Api.get("/sync/fofa/status");
        } catch {
          // keep default
        }
        const bd = root.querySelector("#sg-overlay-body");
        if (!bd) return;
        bd.innerHTML = `
          <div class="banner ${st.reachable ? "info" : "warn"}">
            <div>状态: ${st.configured ? (st.reachable ? "已连接" : "已保存凭据但不可达") : "未配置 Key"}</div>
            <span class="mono truncate">${UI.esc(st.email || "")}</span>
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
            bd.querySelector("#ff-out").innerHTML = `<pre class="codebox">${UI.esc(JSON.stringify(res, null, 2))}</pre>`;
            UI.toast("FOFA 资产同步完成", "ok");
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
      bodyHtml: UI.skeleton(5),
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
            <div>状态: ${st.configured ? (st.reachable ? `已连接 (${UI.esc(st.plan || "active")})` : "已保存 Key 但不可达") : "未配置 API Key"}</div>
            <span class="mono tnum nowrap">Query ${st.query_credits || 0} · Scan ${st.scan_credits || 0}</span>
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
      bodyHtml: UI.skeleton(5),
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
            <div>状态: ${st.configured ? "已配置凭据" : "未配置凭据"}</div>
            <span class="mono truncate">${UI.esc(st.base_url || "")}</span>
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
                    ? projects.map((p) => `<option value="${UI.esc(p.id)}">${UI.esc(UI.clip(`${p.name} (${p.id})`, 28))}</option>`).join("")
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
              ? items.map((p) => `<option value="${UI.esc(p.id)}">${UI.esc(UI.clip(`${p.name} (${p.id})`, 28))}</option>`).join("")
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

  async function openTrafficDrawer(tid) {
    UI.openDrawer({
      title: `流量明细 #${tid}`,
      subtitle: "完整请求/响应头与 Zstd 内容寻址大载荷切片",
      bodyHtml: UI.skeleton(6),
      onMount: async (root) => {
        try {
          const [d, fRes] = await Promise.all([
            Api.get(`/traffic/${tid}`),
            Api.get("/findings?brief=true&limit=50"),
          ]);
          const findings = (fRes && fRes.items) || [];
          const bd = root.querySelector("#sg-overlay-body");
          bd.innerHTML = `
            <div class="toolbar">
              ${UI.badge(`${d.method} ${d.status}`, "st-accent mono")}
              <span class="mono wrap-any" style="flex:1;font-size:12.5px">${UI.esc(d.url)}</span>
            </div>
            ${
              findings.length
                ? `<div class="toolbar">
                    <select id="tr-pin-fid" class="field-grow">${findings
                      .map((f) => `<option value="${f.id}">#${f.id} ${UI.esc(UI.clip(f.title, 36))}</option>`)
                      .join("")}</select>
                    <button class="btn sm primary" id="tr-pin-btn">钉选到该漏洞</button>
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

  function renderTopBar() {
    if (!currentRoot) return;
    const c = state.counts || {};
    currentRoot.innerHTML = `
      <div class="section-bar">
        <div class="seg" id="sf-mode-seg">
          <button class="${state.mode === "assets" ? "active" : ""}" data-smode="assets">资产与范围 (<span id="sf-total-lbl">${UI.fmtNum(c.total || 0)}</span>)</button>
          <button class="${state.mode === "traffic" ? "active" : ""}" data-smode="traffic">录痕流量 (FTS5)</button>
          <button class="${state.mode === "drifts" ? "active" : ""}" data-smode="drifts">暴露面漂移 (<span id="sf-drift-lbl">${state.drifts.length}</span>)</button>
        </div>
        <div class="pills" id="sf-top-actions"></div>
      </div>
      <div id="sf-panel-host"></div>`;

    currentRoot.querySelector("#sf-mode-seg")?.addEventListener("click", (ev) => {
      const btn = ev.target.closest("[data-smode]");
      if (!btn) return;
      state.mode = btn.dataset.smode;
      currentRoot.querySelectorAll("[data-smode]").forEach((b) => b.classList.toggle("active", b === btn));
      renderPanelShell();
      if (state.mode === "traffic") loadTraffic();
      else if (state.mode === "drifts") loadDrifts();
      else loadAssets(false);
    });

    renderPanelShell();
  }

  function renderPanelShell() {
    if (!currentRoot) return;
    const actions = currentRoot.querySelector("#sf-top-actions");
    const host = currentRoot.querySelector("#sf-panel-host");
    if (!actions || !host) return;

    if (state.mode === "assets") {
      actions.innerHTML = `
        <button class="btn sm primary" id="sf-import">${UI.icon("plus", 13)} 导入资产</button>
        <button class="btn sm" id="sf-enrich">补全 DNS/HTTP</button>
        <button class="btn sm" id="sf-companies">企业与范围</button>
        <button class="btn sm" id="sf-fofa">FOFA</button>
        <button class="btn sm" id="sf-shodan">Shodan</button>
        <button class="btn sm" id="sf-scopesentry">ScopeSentry</button>`;
      host.innerHTML = `
        <div class="card">
          <div class="toolbar">
            <div class="pills" id="sf-kind-pills"></div>
          </div>
          <div class="toolbar">
            <select id="sf-cmp" class="sel-md" aria-label="按企业筛选"></select>
            <select id="sf-col" class="sel-md" aria-label="按集合筛选"></select>
            <span id="sf-del-col-wrap"></span>
            <input id="sf-q" class="field-grow" placeholder="搜索主机 / URL / 标题..." value="${UI.esc(state.q)}">
            <span id="sf-sel-bar"></span>
          </div>
          <div id="sf-table-host">${UI.skeleton(6)}</div>
        </div>`;
      wireAssetsShell(actions, host);
      renderAssetsMetaAndTable();
    } else if (state.mode === "traffic") {
      actions.innerHTML = `
        <button class="btn sm" id="tr-ca-dl">${UI.icon("download", 13)} 下载 CA 证书</button>
        <button class="btn sm" id="tr-proxy-cfg">${UI.icon("sliders", 13)} 代理设置</button>
        <button class="btn sm danger" id="tr-prune">按配额清理流量</button>`;
      host.innerHTML = `
        <div class="banner info" id="tr-proxy-bar" style="margin-bottom:12px"></div>
        <div class="card">
          <div class="toolbar">
            <input id="tr-q" class="field-grow" placeholder="FTS5 trigram 全文检索 (>=3字符)..." value="${UI.esc(state.trQ)}">
            <input id="tr-host" class="field-sm" placeholder="Host 过滤" value="${UI.esc(state.trHost)}">
            <input id="tr-method" class="field-xs" placeholder="Method" value="${UI.esc(state.trMethod)}">
            <input id="tr-status" class="field-xs" placeholder="状态码" value="${UI.esc(state.trStatus)}">
            <button class="btn primary sm" id="tr-search-btn">${UI.icon("search", 13)} 检索</button>
          </div>
          <div id="tr-table-host">${UI.skeleton(5)}</div>
        </div>`;
      wireTrafficShell(actions, host);
      renderTrafficProxyBar();
      renderTrafficTable();
    } else {
      actions.innerHTML = `<button class="btn sm" id="dr-refresh">${UI.icon("refresh", 13)} 刷新漂移事件</button>`;
      host.innerHTML = `<div id="dr-table-host">${UI.skeleton(5)}</div>`;
      actions.querySelector("#dr-refresh")?.addEventListener("click", loadDrifts);
      renderDriftsTable();
    }
  }

  function renderAssetsMetaAndTable() {
    if (!currentRoot || state.mode !== "assets") return;
    const c = state.counts || {};
    const totLbl = currentRoot.querySelector("#sf-total-lbl");
    if (totLbl) totLbl.textContent = UI.fmtNum(c.total || 0);

    const kindsBox = currentRoot.querySelector("#sf-kind-pills");
    if (kindsBox) {
      const kinds = [
        ["all", `全部 (${UI.fmtNum(c.total || 0)})`],
        ["root_domain", `根域 (${UI.fmtNum(c.root_domain || 0)})`],
        ["subdomain", `子域 (${UI.fmtNum(c.subdomain || 0)})`],
        ["ip", `IP (${UI.fmtNum(c.ip || 0)})`],
        ["service", `服务 (${UI.fmtNum(c.service || 0)})`],
        ["endpoint", `接口 (${UI.fmtNum(c.endpoint || 0)})`],
        ["app", `应用 (${UI.fmtNum(c.app || 0)})`],
      ];
      kindsBox.innerHTML = kinds
        .map(([k, lbl]) => `<button class="pill ${state.kind === k ? "active" : ""}" data-kind="${k}">${lbl}</button>`)
        .join("");
    }

    const cmpSel = currentRoot.querySelector("#sf-cmp");
    if (cmpSel) {
      cmpSel.innerHTML = `<option value="">全部企业</option>` +
        state.companies
          .map((cm) => `<option value="${cm.id}" ${state.companyId === String(cm.id) ? "selected" : ""}>${UI.esc(UI.clip(cm.name, 22))}</option>`)
          .join("");
    }
    const colSel = currentRoot.querySelector("#sf-col");
    if (colSel) {
      colSel.innerHTML = `<option value="">全部集合</option>` +
        state.collections
          .map((cl) => `<option value="${cl.id}" ${state.collectionId === String(cl.id) ? "selected" : ""}>${UI.esc(UI.clip(cl.name, 18))} (${cl.asset_count})</option>`)
          .join("");
    }
    const delColWrap = currentRoot.querySelector("#sf-del-col-wrap");
    if (delColWrap) {
      delColWrap.innerHTML = state.collectionId ? `<button class="btn sm danger" id="sf-del-col">删此合集</button>` : "";
    }
    updateSelectionBar();

    const tableHost = currentRoot.querySelector("#sf-table-host");
    if (!tableHost) return;
    if (!state.assets.length) {
      tableHost.innerHTML = `<div class="empty">暂无匹配资产，点击「导入资产」或通过 FOFA / Shodan 同步引入目标资产</div>`;
      return;
    }

    const lastId = state.assets[state.assets.length - 1].id;
    tableHost.innerHTML = `
      <div class="table-wrap"><table class="data-table" style="min-width:880px">
        <colgroup>
          <col style="width:36px">
          <col style="width:74px">
          <col style="width:104px">
          <col>
          <col style="width:152px">
          <col style="width:210px">
          <col style="width:160px">
        </colgroup>
        <thead><tr><th><input type="checkbox" id="sf-chk-all" aria-label="全选"></th><th>ID</th><th>类型</th><th>主机 / 路径</th><th>IP:端口</th><th>状态 / 标题</th><th>指纹 / MMH3</th></tr></thead>
        <tbody>
          ${state.assets
            .map((a) => {
              const tech = (a.props && a.props.technologies) || [];
              const mmh3 = (a.props && a.props.favicon_mmh3) || "";
              const fullHost = `${a.proto_or_method ? `${a.proto_or_method}://` : ""}${a.host || ""}${a.path || ""}`;
              const ipPort = `${a.ip || "-"}${a.port ? `:${a.port}` : ""}`;
              const fpText = `${tech.join(", ")}${mmh3 ? ` · ${mmh3}` : ""}` || "-";
              return `<tr class="clickable" data-aid="${a.id}">
                <td onclick="event.stopPropagation()"><input type="checkbox" class="sf-chk" value="${a.id}" ${state.selectedIds.has(a.id) ? "checked" : ""} aria-label="选择资产 #${a.id}"></td>
                <td class="mono tnum">#${a.id}</td>
                <td>${UI.badge(a.kind, "st-muted mono", a.kind)}</td>
                <td><span class="cell-clip mono" title="${UI.esc(fullHost)}">${UI.esc(fullHost)}</span></td>
                <td><span class="cell-clip mono tnum" title="${UI.esc(ipPort)}">${UI.esc(ipPort)}</span></td>
                <td><span class="cell-clip" title="${UI.esc(a.title || "-")}">${a.status_code ? `<span class="badge st-muted tnum" style="margin-right:4px"><span class="badge-lbl">${a.status_code}</span></span>` : ""}${UI.esc(a.title || "-")}</span></td>
                <td><span class="cell-clip mono muted" title="${UI.esc(fpText)}">${UI.esc(fpText)}</span></td>
              </tr>`;
            })
            .join("")}
        </tbody>
      </table></div>
      <div class="toolbar" style="margin-top:10px;margin-bottom:0">
        <span class="muted" style="font-size:12px">Keyset 游标分页（每页 50 条，点击行查看完整资产信息）</span>
        <div class="spacer"></div>
        ${state.cursorStack.length ? `<button class="btn sm" id="sf-prev">上一页</button>` : ""}
        ${state.assets.length >= 50 && lastId ? `<button class="btn sm primary" id="sf-next" data-next="${lastId}">下一页</button>` : ""}
      </div>`;
  }

  function updateSelectionBar() {
    if (!currentRoot) return;
    const bar = currentRoot.querySelector("#sf-sel-bar");
    if (!bar) return;
    bar.innerHTML = state.selectedIds.size
      ? `<button class="btn sm danger" id="sf-del-sel">删除已选 (${state.selectedIds.size})</button>`
      : "";
  }

  function renderTrafficProxyBar() {
    if (!currentRoot || state.mode !== "traffic") return;
    const bar = currentRoot.querySelector("#tr-proxy-bar");
    if (!bar) return;
    const ps = state.proxySettings || {};
    const mitm = ps.proxy_addr || "未启动 (--no-proxy)";
    const upstream = ps.global_proxy || "直连 (无上游代理)";
    const cap = ps.traffic_capture !== false;
    bar.innerHTML = `
      <div class="pills" style="gap:10px">
        <span><strong>MITM 录痕监听:</strong> <code class="mono">${UI.esc(mitm)}</code></span>
        <span><strong>上游出口代理:</strong> <code class="mono">${UI.esc(upstream)}</code></span>
        ${UI.badge(cap ? "自动录痕 开启" : "自动录痕 暂停", cap ? "st-ok" : "st-warn")}
      </div>`;
  }

  function renderTrafficTable() {
    if (!currentRoot || state.mode !== "traffic") return;
    const host = currentRoot.querySelector("#tr-table-host");
    if (!host) return;
    host.innerHTML = state.traffic.length
      ? `<div class="table-wrap"><table class="data-table" style="min-width:840px">
          <colgroup>
            <col style="width:70px">
            <col style="width:82px">
            <col style="width:190px">
            <col>
            <col style="width:74px">
            <col style="width:136px">
            <col style="width:124px">
          </colgroup>
          <thead><tr><th>ID</th><th>方法</th><th>Host</th><th>URL</th><th>状态</th><th>Req / Resp</th><th>时间</th></tr></thead>
          <tbody>
            ${state.traffic
              .map(
                (t) => `<tr class="clickable" data-trid="${t.id}">
                  <td class="mono tnum">#${t.id}</td>
                  <td>${UI.badge(t.method, "st-accent mono")}</td>
                  <td><span class="cell-clip mono" title="${UI.esc(t.host)}">${UI.esc(t.host)}</span></td>
                  <td><span class="cell-clip mono" title="${UI.esc(t.url)}">${UI.esc(t.url)}</span></td>
                  <td class="tnum">${t.status}</td>
                  <td class="mono tnum muted nowrap">${UI.fmtBytes(t.req_len)} / ${UI.fmtBytes(t.resp_len)}</td>
                  <td class="muted tnum nowrap">${UI.fmtTime(t.ts)}</td>
                </tr>`
              )
              .join("")}
          </tbody>
        </table></div>`
      : `<div class="empty">暂无录痕流量（Agent 通过代理发出的 HTTP/HTTPS 请求将自动去重录痕并建 FTS5 索引）</div>`;
  }

  function renderDriftsTable() {
    if (!currentRoot || state.mode !== "drifts") return;
    const lbl = currentRoot.querySelector("#sf-drift-lbl");
    if (lbl) lbl.textContent = String(state.drifts.length);
    const host = currentRoot.querySelector("#dr-table-host");
    if (!host) return;
    host.innerHTML = `
      <div class="card">
        <div class="card-hd">
          <div class="card-title">零开销触发器实时漂移监控 (${state.drifts.length})</div>
          <span class="muted" style="font-size:12px">自动捕获资产 Status Code / Title 变更事件</span>
        </div>
        ${
          state.drifts.length
            ? `<div class="table-wrap"><table class="data-table" style="min-width:780px">
                <colgroup><col style="width:70px"><col style="width:200px"><col style="width:108px"><col><col><col style="width:124px"></colgroup>
                <thead><tr><th>ID</th><th>主机</th><th>变更字段</th><th>旧值</th><th>新值</th><th>检测时间</th></tr></thead>
                <tbody>
                  ${state.drifts
                    .map(
                      (d) => `<tr>
                        <td class="mono tnum">#${d.id}</td>
                        <td><span class="cell-clip mono" style="font-weight:600" title="${UI.esc(d.host)}">${UI.esc(d.host)}</span></td>
                        <td>${UI.badge(d.kind, "st-warn mono", d.kind)}</td>
                        <td><span class="cell-clip mono muted" title="${UI.esc(d.old_val || "-")}">${UI.esc(d.old_val || "-")}</span></td>
                        <td><span class="cell-clip mono" style="color:var(--text-strong)" title="${UI.esc(d.new_val || "-")}">${UI.esc(d.new_val || "-")}</span></td>
                        <td class="muted tnum nowrap">${UI.fmtTime(d.created_at)}</td>
                      </tr>`
                    )
                    .join("")}
                </tbody>
              </table></div>`
            : `<div class="empty">暂无资产状态/标题漂移事件（资产再次入库且状态码或页面标题变化时将自动记录）</div>`
        }
      </div>`;
  }

  function wireAssetsShell(actions, host) {
    actions.querySelector("#sf-import")?.addEventListener("click", openImportModal);
    actions.querySelector("#sf-companies")?.addEventListener("click", openCompanyModal);
    actions.querySelector("#sf-fofa")?.addEventListener("click", openFofaDrawer);
    actions.querySelector("#sf-shodan")?.addEventListener("click", openShodanDrawer);
    actions.querySelector("#sf-scopesentry")?.addEventListener("click", openScopeSentryDrawer);
    actions.querySelector("#sf-enrich")?.addEventListener("click", async () => {
      try {
        UI.toast("正在批量补全 DNS / HTTP / Favicon MMH3...", "info");
        const rep = await Api.post("/assets/enrich", { limit: 100, concurrency: 32 });
        UI.toast(`补全完成: DNS=${rep.dns_resolved || 0}, HTTP=${rep.http_probed || 0}`, "ok");
        loadAssets(false);
      } catch (e) {
        UI.toast(e.message, "err");
      }
    });

    host.querySelector("#sf-kind-pills")?.addEventListener("click", (ev) => {
      const btn = ev.target.closest("[data-kind]");
      if (!btn) return;
      state.kind = btn.dataset.kind;
      loadAssets(true);
    });
    host.querySelector("#sf-cmp")?.addEventListener("change", (ev) => {
      state.companyId = ev.target.value;
      loadAssets(true);
    });
    host.querySelector("#sf-col")?.addEventListener("change", (ev) => {
      state.collectionId = ev.target.value;
      loadAssets(true);
    });
    host.querySelector("#sf-del-col-wrap")?.addEventListener("click", async (ev) => {
      if (!ev.target.closest("#sf-del-col") || !state.collectionId) return;
      if (!window.confirm(`确认删除合集 #${state.collectionId}？`)) return;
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
    host.querySelector("#sf-q")?.addEventListener(
      "input",
      UI.debounce((ev) => {
        state.q = ev.target.value;
        loadAssets(true);
      }, 220)
    );
    host.querySelector("#sf-sel-bar")?.addEventListener("click", async (ev) => {
      if (!ev.target.closest("#sf-del-sel")) return;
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

    const th = host.querySelector("#sf-table-host");
    th?.addEventListener("change", (ev) => {
      if (ev.target.id === "sf-chk-all") {
        if (ev.target.checked) state.assets.forEach((a) => state.selectedIds.add(a.id));
        else state.selectedIds.clear();
        th.querySelectorAll(".sf-chk").forEach((c) => (c.checked = ev.target.checked));
        updateSelectionBar();
      } else if (ev.target.classList.contains("sf-chk")) {
        const id = Number(ev.target.value);
        if (ev.target.checked) state.selectedIds.add(id);
        else state.selectedIds.delete(id);
        updateSelectionBar();
      }
    });
    th?.addEventListener("click", (ev) => {
      const nextBtn = ev.target.closest("#sf-next");
      if (nextBtn) {
        state.cursorStack.push(state.cursorId);
        state.cursorId = Number(nextBtn.dataset.next);
        loadAssets(false);
        return;
      }
      if (ev.target.closest("#sf-prev")) {
        state.cursorId = state.cursorStack.pop() ?? null;
        loadAssets(false);
        return;
      }
      const row = ev.target.closest("tr[data-aid]");
      if (row) {
        const asset = state.assets.find((a) => a.id === Number(row.dataset.aid));
        if (asset) openAssetDrawer(asset);
      }
    });
  }

  function wireTrafficShell(actions, host) {
    const runTr = () => {
      state.trQ = host.querySelector("#tr-q")?.value.trim() || "";
      state.trHost = host.querySelector("#tr-host")?.value.trim() || "";
      state.trMethod = host.querySelector("#tr-method")?.value.trim() || "";
      state.trStatus = host.querySelector("#tr-status")?.value.trim() || "";
      loadTraffic();
    };
    host.querySelector("#tr-search-btn")?.addEventListener("click", runTr);
    host.querySelector("#tr-q")?.addEventListener("keydown", (ev) => {
      if (ev.key === "Enter") runTr();
    });
    actions.querySelector("#tr-ca-dl")?.addEventListener("click", async () => {
      try {
        await Api.download("/proxy/ca.pem", "safeguard-ca.pem");
        UI.toast("已下载 MITM CA 证书 (safeguard-ca.pem)", "ok");
      } catch (e) {
        UI.toast(e.message, "err");
      }
    });
    actions.querySelector("#tr-proxy-cfg")?.addEventListener("click", () => {
      location.hash = "#/platform?tab=settings";
    });
    actions.querySelector("#tr-prune")?.addEventListener("click", async () => {
      try {
        const r = await Api.post("/traffic/prune", {});
        UI.toast(`已按配额清理 ${r.evicted || 0} 条未钉选流量`, "ok");
        loadTraffic();
      } catch (e) {
        UI.toast(e.message, "err");
      }
    });
    host.querySelector("#tr-table-host")?.addEventListener("click", (ev) => {
      const row = ev.target.closest("tr[data-trid]");
      if (row) openTrafficDrawer(Number(row.dataset.trid));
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
      renderAssetsMetaAndTable();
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
      const [res, ps] = await Promise.all([
        Api.get(`/traffic?${qs.toString()}`, { abortKey: "sf_traffic" }),
        Api.swr("settings", () => Api.get("/settings"), 5000).catch(() => null),
      ]);
      state.traffic = (res && res.items) || [];
      if (ps) state.proxySettings = ps;
      renderTrafficProxyBar();
      renderTrafficTable();
    } catch (e) {
      if (e.name !== "AbortError") UI.toast(e.message, "err");
    }
  }

  async function loadDrifts() {
    if (!currentRoot) return;
    try {
      const res = await Api.get("/assets/drifts?limit=120", { abortKey: "sf_drifts" });
      state.drifts = (res && res.items) || [];
      renderDriftsTable();
    } catch (e) {
      if (e.name !== "AbortError") UI.toast(e.message, "err");
    }
  }

  function mount(root, params) {
    currentRoot = root;
    const reqMode = params && params.get("mode");
    if (["assets", "traffic", "drifts"].includes(reqMode)) {
      state.mode = reqMode;
    }
    renderTopBar();
    if (state.mode === "traffic") loadTraffic();
    else if (state.mode === "drifts") loadDrifts();
    else loadAssets(true);
    return () => {
      currentRoot = null;
    };
  }

  return { mount, openImportModal, openFofaDrawer, openShodanDrawer, openScopeSentryDrawer };
})();
