const App = (() => {
  const ROUTES = {
    outcomes: { title: "成果交付", label: "成果", icon: "◆", view: OutcomesView },
    missions: { title: "任务作战室", label: "作战", icon: "◈", view: MissionsView },
    surface: { title: "攻击面与流量", label: "资产", icon: "◎", view: SurfaceView },
    platform: { title: "安全管控与平台", label: "管控", icon: "⛨", view: PlatformView },
  };

  let cleanupView = null;
  let initialized = true;
  let pendingBadgeCount = 0;

  function applyTheme(theme) {
    const t = theme === "light" ? "light" : "dark";
    if (t === "light") document.documentElement.setAttribute("data-theme", "light");
    else document.documentElement.removeAttribute("data-theme");
    try {
      localStorage.setItem("sg_theme", t);
    } catch {
      // ignore storage error
    }
    const btn = document.getElementById("theme-toggle");
    if (btn) btn.textContent = t === "light" ? "深色主题" : "浅色主题";
    const mobBtn = document.getElementById("top-theme");
    if (mobBtn) mobBtn.textContent = t === "light" ? "深色" : "浅色";
  }

  function toggleTheme() {
    const cur = document.documentElement.getAttribute("data-theme") === "light" ? "light" : "dark";
    applyTheme(cur === "light" ? "dark" : "light");
  }

  function parseRoute() {
    const raw = (window.location.hash || "#/outcomes").replace(/^#\/?/, "");
    const [pathPart, queryPart] = raw.split("?");
    const key = ROUTES[pathPart] ? pathPart : "outcomes";
    const params = new URLSearchParams(queryPart || "");
    return { key, params };
  }

  function renderAuthGate() {
    if (cleanupView) {
      cleanupView();
      cleanupView = null;
    }
    Api.sse.close();
    const root = document.getElementById("app");
    root.innerHTML = `
      <div class="auth-gate">
        <div class="auth-card">
          <div class="brand" style="border:0;padding:0 0 16px">
            <div class="brand-mark">S</div>
            <div>
              <div class="brand-title" style="font-size:16px">Safeguard 指挥台</div>
              <div class="brand-sub">${initialized ? "请输入控制台密码登录" : "首次部署 · 设置管理员密码 (至少 8 位)"}</div>
            </div>
          </div>
          ${
            initialized
              ? `<label class="field" style="margin-bottom:10px">用户名<input id="auth-user" value="SAFEGUARD"></label>`
              : ""
          }
          <label class="field" style="margin-bottom:14px">密码<input id="auth-pass" type="password" placeholder="••••••••" autofocus></label>
          <div id="auth-err" class="muted" style="color:var(--danger);margin-bottom:10px;min-height:18px;font-size:12.5px"></div>
          <button class="btn primary" id="auth-submit" style="width:100%;padding:9px">${initialized ? "登录进入控制台" : "初始化并进入"}</button>
        </div>
      </div>`;

    const submit = async () => {
      const password = root.querySelector("#auth-pass").value;
      const errBox = root.querySelector("#auth-err");
      errBox.textContent = "";
      try {
        const res = initialized
          ? await Api.post("/auth/login", {
              username: root.querySelector("#auth-user")?.value.trim() || "SAFEGUARD",
              password,
            }, { auth: false })
          : await Api.post("/auth/init", { password }, { auth: false });
        Api.setToken(res.token);
        initialized = true;
        renderShell();
      } catch (e) {
        errBox.textContent = e.message;
      }
    };

    root.querySelector("#auth-submit")?.addEventListener("click", submit);
    root.querySelector("#auth-pass")?.addEventListener("keydown", (ev) => {
      if (ev.key === "Enter") submit();
    });
  }

  function updatePendingBadge(n) {
    pendingBadgeCount = n;
    document.querySelectorAll("[data-badge-platform]").forEach((el) => {
      if (pendingBadgeCount > 0) {
        el.textContent = String(pendingBadgeCount);
        el.classList.remove("hidden");
      } else {
        el.classList.add("hidden");
      }
    });
  }

  function renderShell() {
    const root = document.getElementById("app");
    const routeKeys = Object.keys(ROUTES);
    root.innerHTML = `
      <div class="app-shell">
        <aside class="nav-rail">
          <div class="brand">
            <div class="brand-mark">S</div>
            <div class="brand-copy">
              <div class="brand-title">Safeguard</div>
              <div class="brand-sub">Rust 自主安全引擎</div>
            </div>
          </div>
          <nav class="rail-nav">
            ${routeKeys
              .map((k) => {
                const r = ROUTES[k];
                return `<button class="rail-btn" data-nav="${k}" title="${r.title}">
                  <span class="rail-icon">${r.icon}</span>
                  <span class="rail-label">${r.title}</span>
                  ${k === "platform" ? `<span class="rail-badge hidden" data-badge-platform>0</span>` : ""}
                </button>`;
              })
              .join("")}
          </nav>
          <div class="rail-foot">
            <button class="btn sm" id="theme-toggle">浅色主题</button>
            <button class="btn sm" id="cmdk-open"><span class="btn-label">快捷命令</span> <span class="mono">⌘K</span></button>
          </div>
        </aside>

        <div class="main-col">
          <header class="topbar">
            <div class="topbar-left">
              <span class="topbar-title" id="topbar-title">成果交付</span>
            </div>
            <div class="topbar-actions">
              <button class="btn sm show-mobile" id="top-theme" title="切换主题">浅色</button>
              <button class="btn sm show-mobile" id="top-cmdk" title="快捷命令">⌘K</button>
              <button class="btn sm" id="top-new-task">+ <span class="hide-mobile">新建</span>任务</button>
              <button class="btn sm primary" id="top-refresh">刷新</button>
            </div>
          </header>
          <main class="view-root" id="view-root"></main>
        </div>
      </div>

      <nav class="mobile-bar">
        ${routeKeys
          .map((k) => {
            const r = ROUTES[k];
            return `<button class="mobile-tab" data-nav="${k}">
              <span>${r.icon}</span>
              <span>${r.label}</span>
              ${k === "platform" ? `<span class="rail-badge hidden" data-badge-platform>0</span>` : ""}
            </button>`;
          })
          .join("")}
      </nav>`;

    applyTheme(localStorage.getItem("sg_theme") || "dark");

    root.querySelectorAll("[data-nav]").forEach((b) => {
      b.addEventListener("click", () => {
        window.location.hash = `#/${b.dataset.nav}`;
      });
    });
    root.querySelector("#theme-toggle")?.addEventListener("click", toggleTheme);
    root.querySelector("#top-theme")?.addEventListener("click", toggleTheme);
    root.querySelector("#cmdk-open")?.addEventListener("click", showCommandPalette);
    root.querySelector("#top-cmdk")?.addEventListener("click", showCommandPalette);
    root.querySelector("#top-new-task")?.addEventListener("click", () => {
      window.location.hash = "#/missions";
      setTimeout(() => {
        MissionsView.openNewTaskModal((id) => {
          window.location.hash = `#/missions?task=${id}`;
        });
      }, 40);
    });
    root.querySelector("#top-refresh")?.addEventListener("click", navigate);

    Api.sse.connect();
    Api.sse.subscribe((events) => {
      if (events.length && events[0].type === "intercept_pending") {
        refreshPendingCount();
      }
    });
    refreshPendingCount();
    navigate();
  }

  async function refreshPendingCount() {
    if (!Api.isAuthed()) return;
    try {
      const res = await Api.get("/guard/approvals?status=pending&limit=50");
      updatePendingBadge((res && res.items && res.items.length) || 0);
    } catch {
      // ignore background poll error
    }
  }

  function navigate() {
    if (!Api.isAuthed()) return;
    const viewRoot = document.getElementById("view-root");
    if (!viewRoot) return;
    const { key, params } = parseRoute();
    const route = ROUTES[key];
    document.getElementById("topbar-title").textContent = route.title;
    document.querySelectorAll("[data-nav]").forEach((el) => {
      el.classList.toggle("active", el.dataset.nav === key);
    });
    if (cleanupView) {
      cleanupView();
      cleanupView = null;
    }
    cleanupView = route.view.mount(viewRoot, params) || null;
  }

  function showCommandPalette() {
    UI.openCommandPalette([
      { label: "前往：成果交付台 (漏洞与报告)", hint: "#/outcomes", run: () => (location.hash = "#/outcomes") },
      { label: "前往：任务作战室 (DAG / 轨迹 / 工作区)", hint: "#/missions", run: () => (location.hash = "#/missions") },
      { label: "前往：攻击面与流量 (资产 / FOFA / FTS5)", hint: "#/surface", run: () => (location.hash = "#/surface") },
      { label: "前往：安全管控与平台 (Guard / LLM / MCP / 告警)", hint: "#/platform", run: () => (location.hash = "#/platform") },
      {
        label: "动作：新建安全探索任务",
        hint: "Task",
        run: () => {
          location.hash = "#/missions";
          setTimeout(() => MissionsView.openNewTaskModal((id) => (location.hash = `#/missions?task=${id}`)), 40);
        },
      },
      {
        label: "动作：批量导入目标资产",
        hint: "Assets",
        run: () => {
          location.hash = "#/surface";
          setTimeout(() => SurfaceView.openImportModal(), 40);
        },
      },
      {
        label: "动作：打开 FOFA 测绘同步",
        hint: "FOFA",
        run: () => {
          location.hash = "#/surface";
          setTimeout(() => SurfaceView.openFofaDrawer(), 40);
        },
      },
      {
        label: "动作：打开 Shodan 测绘同步",
        hint: "Shodan",
        run: () => {
          location.hash = "#/surface";
          setTimeout(() => SurfaceView.openShodanDrawer(), 40);
        },
      },
      {
        label: "动作：新增全局 Guard 规则",
        hint: "Guard",
        run: () => {
          location.hash = "#/platform";
          setTimeout(() => PlatformView.openNewRuleModal(), 40);
        },
      },
      {
        label: "动作：配置 / 切换 LLM 模型",
        hint: "LLM",
        run: () => {
          location.hash = "#/platform";
          setTimeout(() => PlatformView.openNewLlmModal(), 40);
        },
      },
      { label: "切换深色 / 浅色主题", hint: "Theme", run: toggleTheme },
    ]);
  }

  async function boot() {
    applyTheme((() => {
      try {
        return localStorage.getItem("sg_theme") || "dark";
      } catch {
        return "dark";
      }
    })());

    Api.onUnauthorized(() => renderAuthGate());
    window.addEventListener("hashchange", navigate);
    window.addEventListener("keydown", (ev) => {
      if ((ev.metaKey || ev.ctrlKey) && ev.key.toLowerCase() === "k") {
        ev.preventDefault();
        if (Api.isAuthed()) showCommandPalette();
      } else if (ev.key === "Escape") {
        UI.closeOverlay();
      }
    });

    try {
      const st = await Api.get("/auth/status", { auth: false });
      initialized = Boolean(st && st.initialized);
    } catch {
      initialized = true;
    }

    if (Api.isAuthed()) renderShell();
    else renderAuthGate();
  }

  boot();
  return { boot };
})();
