const UI = (() => {
  function esc(v) {
    return String(v ?? "")
      .replace(/&/g, "&amp;")
      .replace(/</g, "&lt;")
      .replace(/>/g, "&gt;")
      .replace(/"/g, "&quot;")
      .replace(/'/g, "&#39;");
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

  function sevBadge(sev) {
    const s = String(sev || "info").toLowerCase();
    const cls = ["critical", "high", "medium", "low"].includes(s) ? `sev-${s}` : "sev-info";
    const labels = { critical: "严重", high: "高危", medium: "中危", low: "低危", info: "信息" };
    return `<span class="badge ${cls}">${esc(labels[s] || s)}</span>`;
  }

  function statusBadge(st) {
    const s = String(st || "").toLowerCase();
    let cls = "st-muted";
    if (["running", "confirmed", "ok", "delivered", "done", "proved", "active", "allow"].includes(s)) cls = "st-ok";
    else if (["settling", "paused", "queued", "pending", "open", "ask", "retrying"].includes(s)) cls = "st-warn";
    else if (["failed", "timeout", "denied", "deny", "blocked", "tripped"].includes(s)) cls = "st-danger";
    else if (["completed", "fixed"].includes(s)) cls = "st-accent";
    return `<span class="badge ${cls}">${esc(s || "-")}</span>`;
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
  }

  function openDrawer({ title, subtitle = "", bodyHtml = "", actionsHtml = "", onMount }) {
    const root = document.getElementById("overlay-root");
    if (!root) return;
    root.innerHTML = `
      <div class="backdrop" data-close-overlay="1">
        <aside class="drawer" role="dialog" aria-modal="true">
          <div class="drawer-hd">
            <div style="min-width:0">
              <div class="card-title">${esc(title)}</div>
              ${subtitle ? `<div class="muted" style="font-size:12px;margin-top:2px">${esc(subtitle)}</div>` : ""}
            </div>
            <button class="btn sm" id="sg-overlay-x">关闭</button>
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
    root.innerHTML = `
      <div class="modal-wrap" data-close-overlay="1">
        <div class="modal-card" role="dialog" aria-modal="true">
          <div class="modal-hd">
            <div class="card-title">${esc(title)}</div>
            <button class="btn sm" id="sg-overlay-x">关闭</button>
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
                    <span>${esc(c.label)}</span>
                    <span class="muted mono" style="font-size:11px">${esc(c.hint || "")}</span>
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
    esc,
    fmtTime,
    fmtBytes,
    fmtNum,
    debounce,
    sevBadge,
    statusBadge,
    renderMarkdownSafe,
    toast,
    closeOverlay,
    openDrawer,
    openModal,
    openCommandPalette,
  };
})();
