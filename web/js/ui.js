const UI = (() => {
  const ICONS = {
    shield: `<path d="M12 2.5 20 6v5.8c0 5-3.4 9.3-8 10.7-4.6-1.4-8-5.7-8-10.7V6l8-3.5Z"/><path d="m9.5 12.2 1.8 1.8 3.6-3.8"/>`,
    award: `<path d="M12 2 9.5 7 4 7.8l4 3.9-.9 5.5L12 14.6l4.9 2.6-.9-5.5 4-3.9L14.5 7 12 2Z"/>`,
    crosshair: `<circle cx="12" cy="12" r="8"/><path d="M12 2v4M12 18v4M2 12h4M18 12h4"/><circle cx="12" cy="12" r="2.5"/>`,
    radar: `<circle cx="12" cy="12" r="9"/><circle cx="12" cy="12" r="4.5"/><path d="M12 12 18.5 5.5"/>`,
    sliders: `<path d="M4 6h16M4 12h16M4 18h16"/><circle cx="8" cy="6" r="2" fill="var(--surface)"/><circle cx="15" cy="12" r="2" fill="var(--surface)"/><circle cx="10" cy="18" r="2" fill="var(--surface)"/>`,
    sun: `<circle cx="12" cy="12" r="4"/><path d="M12 2v2M12 20v2M4.9 4.9l1.4 1.4M17.7 17.7l1.4 1.4M2 12h2M20 12h2M4.9 19.1l1.4-1.4M17.7 6.3l1.4-1.4"/>`,
    moon: `<path d="M20.2 14.5A8.5 8.5 0 0 1 9.5 3.8a8.5 8.5 0 1 0 10.7 10.7Z"/>`,
    plus: `<path d="M12 5v14M5 12h14"/>`,
    refresh: `<path d="M20 11a8 8 0 0 0-14.5-3.3M4 4v4h4M4 13a8 8 0 0 0 14.5 3.3M20 20v-4h-4"/>`,
    terminal: `<path d="m4 17 6-5-6-5M12 19h8"/>`,
    folder: `<path d="M3 7a2 2 0 0 1 2-2h4l2 2h8a2 2 0 0 1 2 2v8a2 2 0 0 1-2 2H5a2 2 0 0 1-2-2V7Z"/>`,
    file: `<path d="M14 2H6a2 2 0 0 0-2 2v16a2 2 0 0 0 2 2h12a2 2 0 0 0 2-2V8l-6-6Z"/><path d="M14 2v6h6"/>`,
    download: `<path d="M12 3v12m0 0-4-4m4 4 4-4M4 17v2a2 2 0 0 0 2 2h12a2 2 0 0 0 2-2v-2"/>`,
    play: `<polygon points="6 4 20 12 6 20 6 4"/>`,
    pause: `<rect x="6" y="4" width="4" height="16"/><rect x="14" y="4" width="4" height="16"/>`,
    square: `<rect x="5" y="5" width="14" height="14" rx="2"/>`,
    search: `<circle cx="11" cy="11" r="7"/><path d="m20 20-3.5-3.5"/>`,
    x: `<path d="M18 6 6 18M6 6l12 12"/>`,
    alert: `<path d="m12 3 9 16H3L12 3Z"/><path d="M12 9v4M12 16.5h.01"/>`,
    cpu: `<rect x="6" y="6" width="12" height="12" rx="2"/><path d="M9 2v4M15 2v4M9 18v4M15 18v4M2 9h4M2 15h4M18 9h4M18 15h4"/>`,
    layers: `<path d="m12 2 9 4.5-9 4.5-9-4.5L12 2Z"/><path d="m3 12 9 4.5 9-4.5M3 16.5 12 21l9-4.5"/>`,
  };

  function icon(name, size = 15) {
    const d = ICONS[name] || ICONS.shield;
    return `<svg class="icon-svg" width="${size}" height="${size}" viewBox="0 0 24 24" fill="none" stroke="currentColor" stroke-width="1.85" stroke-linecap="round" stroke-linejoin="round" aria-hidden="true">${d}</svg>`;
  }

  function esc(v) {
    return String(v ?? "")
      .replace(/&/g, "&amp;")
      .replace(/</g, "&lt;")
      .replace(/>/g, "&gt;")
      .replace(/"/g, "&quot;")
      .replace(/'/g, "&#39;");
  }

  function clip(v, maxLen = 36) {
    const s = String(v ?? "").trim();
    if (s.length <= maxLen) return s;
    return `${s.slice(0, Math.max(1, maxLen - 1))}…`;
  }

  function fmtTime(sec) {
    if (!sec) return "-";
    const d = new Date(sec * 1000);
    if (Number.isNaN(d.getTime())) return "-";
    const mm = String(d.getMonth() + 1).padStart(2, "0");
    const dd = String(d.getDate()).padStart(2, "0");
    const hh = String(d.getHours()).padStart(2, "0");
    const mi = String(d.getMinutes()).padStart(2, "0");
    const ss = String(d.getSeconds()).padStart(2, "0");
    return `${mm}-${dd} ${hh}:${mi}:${ss}`;
  }

  function fmtBytes(bytes) {
    const n = Number(bytes || 0);
    if (n < 1024) return `${n} B`;
    if (n < 1024 * 1024) return `${(n / 1024).toFixed(1)} KiB`;
    if (n < 1024 * 1024 * 1024) return `${(n / 1048576).toFixed(2)} MiB`;
    return `${(n / 1073741824).toFixed(2)} GiB`;
  }

  function fmtNum(n) {
    return Number(n || 0).toLocaleString("en-US");
  }

  function debounce(fn, ms = 220) {
    let timer = null;
    return (...args) => {
      clearTimeout(timer);
      timer = setTimeout(() => fn(...args), ms);
    };
  }

  function badge(text, cls = "st-muted", title = "", dot = false) {
    const t = String(title || text || "");
    return `<span class="badge ${cls}" title="${esc(t)}">${dot ? `<span class="badge-dot"></span>` : ""}<span class="badge-lbl">${esc(text || "-")}</span></span>`;
  }

  function sevBadge(sev) {
    const s = String(sev || "info").toLowerCase();
    const cls = ["critical", "high", "medium", "low"].includes(s) ? `sev-${s}` : "sev-info";
    const labels = { critical: "严重", high: "高危", medium: "中危", low: "低危", info: "信息" };
    return badge(labels[s] || s, cls, s);
  }

  const STATUS_LABELS = {
    running: "运行中",
    settling: "收敛中",
    paused: "已暂停",
    queued: "排队中",
    created: "待启动",
    completed: "已完成",
    done: "已完成",
    failed: "失败",
    timeout: "超时",
    open: "未修复",
    confirmed: "已确认",
    fixed: "已修复",
    false_positive: "误报",
    ignored: "已忽略",
    pending: "待审批",
    approved: "已放行",
    denied: "已拒绝",
    deny: "拦截",
    allow: "放行",
    ask: "待审",
    ok: "正常",
    active: "启用",
    delivered: "已投递",
    proved: "已证实",
    retrying: "重试中",
    blocked: "已阻塞",
    tripped: "已熔断",
  };

  function statusBadge(st) {
    const s = String(st || "").toLowerCase();
    let cls = "st-muted";
    let dot = false;
    if (["running", "confirmed", "ok", "delivered", "done", "proved", "active", "allow", "approved"].includes(s)) {
      cls = "st-ok";
      dot = s === "running" || s === "active";
    } else if (["settling", "paused", "queued", "pending", "open", "ask", "retrying"].includes(s)) {
      cls = "st-warn";
      dot = s === "settling" || s === "pending";
    } else if (["failed", "timeout", "denied", "deny", "blocked", "tripped"].includes(s)) {
      cls = "st-danger";
    } else if (["completed", "fixed"].includes(s)) {
      cls = "st-accent";
    }
    return badge(STATUS_LABELS[s] || (s || "-"), cls, s, dot);
  }

  function skeleton(lines = 4) {
    const widths = ["88%", "64%", "94%", "72%", "82%", "58%"];
    return `<div class="skeleton-stack">${Array.from({ length: lines }, (_, i) => `<div class="skeleton" style="width:${widths[i % widths.length]}"></div>`).join("")}</div>`;
  }

  function formatInlineMd(escapedLine) {
    return escapedLine
      .replace(/`([^`]+)`/g, "<code>$1</code>")
      .replace(/\*\*([^*]+)\*\*/g, "<strong>$1</strong>");
  }

  function renderMarkdownSafe(raw) {
    const text = String(raw || "");
    if (!text.trim()) return `<div class="empty">暂无内容</div>`;
    const blocks = text.split("```");
    const out = [];
    for (let i = 0; i < blocks.length; i++) {
      if (i % 2 === 1) {
        const idx = blocks[i].indexOf("\n");
        const code = idx >= 0 ? blocks[i].slice(idx + 1) : blocks[i];
        out.push(`<pre class="codebox">${esc(code.trimEnd())}</pre>`);
        continue;
      }
      const lines = blocks[i].split("\n");
      let inUl = false;
      for (const line of lines) {
        const trimmed = line.trim();
        if (!trimmed) {
          if (inUl) {
            out.push("</ul>");
            inUl = false;
          }
          continue;
        }
        if (trimmed.startsWith("- ") || trimmed.startsWith("* ")) {
          if (!inUl) {
            out.push("<ul>");
            inUl = true;
          }
          out.push(`<li>${formatInlineMd(esc(trimmed.slice(2)))}</li>`);
          continue;
        }
        if (inUl) {
          out.push("</ul>");
          inUl = false;
        }
        if (trimmed.startsWith("### ")) out.push(`<h3>${formatInlineMd(esc(trimmed.slice(4)))}</h3>`);
        else if (trimmed.startsWith("## ")) out.push(`<h2>${formatInlineMd(esc(trimmed.slice(3)))}</h2>`);
        else if (trimmed.startsWith("# ")) out.push(`<h1>${formatInlineMd(esc(trimmed.slice(2)))}</h1>`);
        else out.push(`<p style="margin:5px 0">${formatInlineMd(esc(trimmed))}</p>`);
      }
      if (inUl) out.push("</ul>");
    }
    return `<div class="md-view">${out.join("")}</div>`;
  }

  function toast(message, kind = "info") {
    const root = document.getElementById("toast-root");
    if (!root) return;
    const el = document.createElement("div");
    el.className = `toast ${kind === "ok" ? "ok" : kind === "err" ? "err" : ""}`;
    el.textContent = String(message || "");
    root.appendChild(el);
    setTimeout(() => el.remove(), 3500);
  }

  function closeOverlay() {
    const root = document.getElementById("overlay-root");
    if (root) root.innerHTML = "";
    document.body.style.overflow = "";
  }

  function openDrawer({ title, subtitle = "", bodyHtml = "", actionsHtml = "", onMount }) {
    const root = document.getElementById("overlay-root");
    if (!root) return;
    document.body.style.overflow = "hidden";
    root.innerHTML = `
      <div class="backdrop" data-close-overlay="1">
        <aside class="drawer" role="dialog" aria-modal="true">
          <div class="drawer-hd">
            <div>
              <div class="card-title wrap-any">${esc(title)}</div>
              ${subtitle ? `<div class="muted wrap-any" style="font-size:12px;margin-top:3px">${esc(subtitle)}</div>` : ""}
            </div>
            <button class="btn sm" id="sg-overlay-x" aria-label="关闭">${icon("x", 14)} 关闭</button>
          </div>
          <div class="drawer-bd" id="sg-overlay-body">${bodyHtml}</div>
          ${actionsHtml ? `<div class="drawer-ft">${actionsHtml}</div>` : ""}
        </aside>
      </div>`;
    wireOverlayClose(root);
    if (onMount) onMount(root);
  }

  function openModal({ title, bodyHtml = "", actionsHtml = "", onMount }) {
    const root = document.getElementById("overlay-root");
    if (!root) return;
    document.body.style.overflow = "hidden";
    root.innerHTML = `
      <div class="modal-wrap" data-close-overlay="1">
        <div class="modal-card" role="dialog" aria-modal="true">
          <div class="modal-hd">
            <div class="card-title wrap-any">${esc(title)}</div>
            <button class="btn sm" id="sg-overlay-x" aria-label="关闭">${icon("x", 14)} 关闭</button>
          </div>
          <div class="modal-bd" id="sg-overlay-body">${bodyHtml}</div>
          ${actionsHtml ? `<div class="modal-ft">${actionsHtml}</div>` : ""}
        </div>
      </div>`;
    wireOverlayClose(root);
    if (onMount) onMount(root);
  }

  function wireOverlayClose(root) {
    const xBtn = root.querySelector("#sg-overlay-x");
    if (xBtn) xBtn.addEventListener("click", closeOverlay);
    root.firstElementChild?.addEventListener("click", (ev) => {
      if (ev.target && ev.target.dataset && ev.target.dataset.closeOverlay === "1") {
        closeOverlay();
      }
    });
  }

  function openCommandPalette(commands) {
    openModal({
      title: "快捷命令面板 (⌘K / Ctrl+K)",
      bodyHtml: `
        <input id="cmdk-input" placeholder="输入页面、操作或关键词..." style="width:100%" autofocus>
        <div class="cmdk-list" id="cmdk-list"></div>
      `,
      onMount: (root) => {
        const input = root.querySelector("#cmdk-input");
        const list = root.querySelector("#cmdk-list");
        let idx = 0;
        let filtered = commands.slice();

        const draw = () => {
          list.innerHTML = filtered.length
            ? filtered
                .map(
                  (c, i) => `
                  <button class="cmdk-item ${i === idx ? "active" : ""}" data-cmd-idx="${i}">
                    <span class="truncate">${esc(c.label)}</span>
                    <span class="muted mono nowrap" style="font-size:11px">${esc(c.hint || "")}</span>
                  </button>`
                )
                .join("")
            : `<div class="empty">无匹配命令</div>`;
          list.querySelectorAll("[data-cmd-idx]").forEach((btn) => {
            btn.addEventListener("click", () => {
              const item = filtered[Number(btn.dataset.cmdIdx)];
              closeOverlay();
              if (item && item.run) item.run();
            });
          });
        };

        input.addEventListener("input", () => {
          const q = input.value.trim().toLowerCase();
          filtered = commands.filter(
            (c) => c.label.toLowerCase().includes(q) || (c.hint || "").toLowerCase().includes(q)
          );
          idx = 0;
          draw();
        });

        input.addEventListener("keydown", (ev) => {
          if (ev.key === "ArrowDown") {
            ev.preventDefault();
            if (filtered.length) idx = (idx + 1) % filtered.length;
            draw();
          } else if (ev.key === "ArrowUp") {
            ev.preventDefault();
            if (filtered.length) idx = (idx - 1 + filtered.length) % filtered.length;
            draw();
          } else if (ev.key === "Enter") {
            ev.preventDefault();
            const item = filtered[idx];
            closeOverlay();
            if (item && item.run) item.run();
          }
        });

        draw();
        setTimeout(() => input.focus(), 10);
      },
    });
  }

  return {
    icon,
    esc,
    clip,
    fmtTime,
    fmtBytes,
    fmtNum,
    debounce,
    badge,
    sevBadge,
    statusBadge,
    skeleton,
    renderMarkdownSafe,
    toast,
    closeOverlay,
    openDrawer,
    openModal,
    openCommandPalette,
  };
})();
