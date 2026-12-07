const App = (() => {
  const ROUTES = {
    outcomes: { title: "成果交付", label: "成果", sub: "漏洞交付 · 证据链 · 自动化报告", icon: "award", view: OutcomesView },
    missions: { title: "任务作战室", label: "作战", sub: "DAG 编排 · 实时轨迹 · 沙箱工作区", icon: "crosshair", view: MissionsView },
    surface: { title: "攻击面与流量", label: "资产", sub: "全局资产 · FOFA / Shodan · FTS5", icon: "radar", view: SurfaceView },
    platform: { title: "安全管控与平台", label: "管控", sub: "Guard · LLM 容灾池 · MCP 与告警", icon: "sliders", view: PlatformView },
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
    const ico = UI.icon(t === "light" ? "moon" : "sun", 14);
    const btn = document.getElementById("theme-toggle");
    if (btn) btn.innerHTML = `${ico}<span class="btn-label">${t === "light" ? "深色主题" : "浅色主题"}</span>`;
    const mobBtn = document.getElementById("top-theme");
    if (mobBtn) mobBtn.innerHTML = `${ico}<span>${t === "light" ? "深色" : "浅色"}</span>`;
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
        <form class="auth-card" id="auth-form" autocomplete="on">
          <div class="brand" style="border:0;padding:0 0 18px">
            <div class="brand-mark">${UI.icon("shield", 18)}</div>
            <div class="brand-copy">
              <div class="brand-title" style="font-size:16px">Safeguard 安全指挥台</div>
              <div class="brand-sub">${initialized ? "请输入管理员用户名与密码登录" : "首次初始化 · 设置管理员用户名与密码 (密码至少 8 位)"}</div>
            </div>
          </div>
          <label class="field" style="margin-bottom:10px">用户名<input id="auth-user" name="username" autocomplete="username" value="" placeholder="${initialized ? "输入管理员用户名" : "设置管理员用户名 (2-64位，如 admin)"}" autofocus></label>
          <label class="field" style="margin-bottom:10px">${initialized ? "密码" : "设置密码"}<input id="auth-pass" name="password" type="password" autocomplete="${initialized ? "current-password" : "new-password"}" placeholder="${initialized ? "••••••••" : "设置强密码 (至少 8 位)"}"></label>
          ${
            initialized
              ? ""
              : `<label class="field" style="margin-bottom:14px">确认密码<input id="auth-pass2" name="password_confirm" type="password" autocomplete="new-password" placeholder="再次输入密码确认"></label>`
          }
          <div id="auth-err" class="wrap-any" style="color:var(--danger);margin-bottom:10px;min-height:18px;font-size:12px"></div>
          <button class="btn primary" id="auth-submit" type="submit" style="width:100%;height:36px">${initialized ? "登录控制台" : "初始化并进入"}</button>
        </form>
      </div>`;

    root.querySelector("#auth-form")?.addEventListener("submit", async (ev) => {
      ev.preventDefault();
      const username = root.querySelector("#auth-user")?.value.trim() || "";
      const password = root.querySelector("#auth-pass").value;
      const errBox = root.querySelector("#auth-err");
      const btn = root.querySelector("#auth-submit");
      errBox.textContent = "";
      if (!username) {
        errBox.textContent = "请输入用户名";
        return;
      }
      if (!initialized) {
        const pass2 = root.querySelector("#auth-pass2")?.value || "";
        if (password.length < 8) {
          errBox.textContent = "密码长度至少 8 位";
          return;
        }
        if (password !== pass2) {
          errBox.textContent = "两次输入的密码不一致";
          return;
        }
      } else if (!password) {
        errBox.textContent = "请输入密码";
        return;
      }
      btn.disabled = true;
      try {
        const res = initialized
          ? await Api.post("/auth/login", { username, password }, { auth: false })
          : await Api.post("/auth/init", { username, password }, { auth: false });
        Api.setToken(res.token);
        initialized = true;
        renderShell();
      } catch (e) {
        errBox.textContent = e.message;
        btn.disabled = false;
      }
    });
  }

  function updatePendingBadge(n) {
    pendingBadgeCount = n;
    document.querySelectorAll("[data-badge-platform]").forEach((el) => {
      if (pendingBadgeCount > 0) {
        el.textContent = pendingBadgeCount > 99 ? "99+" : String(pendingBadgeCount);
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
            <div class="brand-mark">${UI.icon("shield", 17)}</div>
            <div class="brand-copy">
              <div class="brand-title">Safeguard</div>
              <div class="brand-sub">自主安全指挥台</div>
            </div>
          </div>
          <nav class="rail-nav" aria-label="主导航">
            ${routeKeys
              .map((k) => {
                const r = ROUTES[k];
                return `<button class="rail-btn" data-nav="${k}" title="${r.title}">
                  <span class="rail-icon">${UI.icon(r.icon, 16)}</span>
                  <span class="rail-label">${r.title}</span>
                  ${k === "platform" ? `<span class="rail-badge hidden" data-badge-platform>0</span>` : ""}
                </button>`;
              })
              .join("")}
          </nav>
          <div class="rail-foot">
            <div class="rail-status" title="实时事件总线 SSE 已连接">
              <span class="dot ok"></span>
              <span class="rail-status-label truncate">SSE 实时总线在线</span>
            </div>
            <button class="btn sm" id="theme-toggle">${UI.icon("sun", 14)}<span class="btn-label">浅色主题</span></button>
            <button class="btn sm" id="cmdk-open">${UI.icon("terminal", 14)}<span class="btn-label">快捷命令</span><span class="mono subtle">⌘K</span></button>
          </div>
        </aside>

        <div class="main-col">
          <header class="topbar">
            <div class="topbar-left">
              <span class="topbar-title" id="topbar-title">成果交付</span>
              <span class="topbar-sub" id="topbar-sub"></span>
            </div>
            <div class="topbar-actions">
              <button class="btn sm show-mobile" id="top-theme" title="切换主题">${UI.icon("sun", 14)}</button>
              <button class="btn sm show-mobile" id="top-cmdk" title="快捷命令">${UI.icon("terminal", 14)}</button>
              <button class="btn sm" id="top-new-task">${UI.icon("plus", 14)}<span><span class="hide-mobile">新建</span>任务</span></button>
              <button class="btn sm primary" id="top-refresh">${UI.icon("refresh", 14)}<span>刷新</span></button>
            </div>
          </header>
          <main class="view-root" id="view-root"></main>
        </div>
      </div>

      <nav class="mobile-bar" aria-label="移动端导航">
        ${routeKeys
          .map((k) => {
            const r = ROUTES[k];
            return `<button class="mobile-tab" data-nav="${k}">
              ${UI.icon(r.icon, 17)}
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
    const subEl = document.getElementById("topbar-sub");
    if (subEl) subEl.textContent = route.sub || "";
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
      { label: "前往：攻击面与流量 (资产 / FOFA / Shodan / FTS5)", hint: "#/surface", run: () => (location.hash = "#/surface") },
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
        label: "动作：配置全局出口代理与 MITM 抓包设置",
        hint: "Proxy / Settings",
        run: () => (location.hash = "#/platform?tab=settings"),
      },
      {
        label: "动作：配置 / 切换 LLM 模型与模型代理",
        hint: "LLM",
        run: () => (location.hash = "#/platform?tab=llm"),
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
  return { boot, refreshPendingCount };
})();
