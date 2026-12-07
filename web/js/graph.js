const Graph = (() => {
  const COL_BY_KIND = {
    begin: 0,
    goal: 1,
    intent: 2,
    fact: 3,
    hint: 3,
    digest: 3,
    finding: 4,
  };

  const KIND_COLORS = {
    begin: "#38bdf8",
    goal: "#6366f1",
    intent: "#0ea5e9",
    fact: "#22c55e",
    hint: "#f59e0b",
    digest: "#94a3b8",
    finding: "#ff4d6d",
  };

  function collectNodes(overview) {
    const out = [];
    const seen = new Set();
    const pushAll = (arr) => {
      if (!Array.isArray(arr)) return;
      for (const n of arr) {
        if (n && !seen.has(n.id)) {
          seen.add(n.id);
          out.push(n);
        }
      }
    };
    pushAll(overview.goals);
    pushAll(overview.intents);
    pushAll(overview.facts);
    pushAll(overview.hints);
    pushAll(overview.digests);
    pushAll(overview.findings);
    return out;
  }

  function render(container, overview, selectedId, onNodeClick) {
    const nodes = collectNodes(overview || {});
    if (!nodes.length) {
      container.innerHTML = `<div class="empty" style="margin:24px">暂无探索图节点，启动或派发任务后将实时渲染执行 DAG</div>`;
      return;
    }

    const cols = [[], [], [], [], []];
    for (const n of nodes) {
      const c = COL_BY_KIND[String(n.kind || "").toLowerCase()] ?? 2;
      cols[c].push(n);
    }

    const nodeW = 192;
    const nodeH = 54;
    const gapX = 54;
    const gapY = 18;
    const padX = 28;
    const padY = 26;

    const pos = new Map();
    let maxY = 240;
    let activeColIdx = 0;

    for (let c = 0; c < cols.length; c++) {
      const list = cols[c];
      if (!list.length) continue;
      const x = padX + activeColIdx * (nodeW + gapX);
      for (let r = 0; r < list.length; r++) {
        const y = padY + r * (nodeH + gapY);
        pos.set(list[r].id, { x, y, node: list[r] });
        if (y + nodeH + padY > maxY) maxY = y + nodeH + padY;
      }
      activeColIdx++;
    }

    const totalW = Math.max(640, padX * 2 + Math.max(activeColIdx, 1) * nodeW + Math.max(activeColIdx - 1, 0) * gapX);
    const totalH = Math.max(360, maxY);

    const edges = Array.isArray(overview.edges) ? overview.edges : [];
    const edgePaths = [];
    for (const e of edges) {
      const s = pos.get(e.src_id);
      const d = pos.get(e.dst_id);
      if (!s || !d) continue;
      const x1 = s.x + nodeW;
      const y1 = s.y + nodeH / 2;
      const x2 = d.x;
      const y2 = d.y + nodeH / 2;
      const dx = Math.max(36, Math.abs(x2 - x1) * 0.45);
      const isProves = e.rel === "proves" || e.rel === "yields";
      const stroke = isProves ? "#ff4d6d" : e.rel === "derived_from" ? "#f59e0b" : "#374a6d";
      edgePaths.push(
        `<path d="M ${x1} ${y1} C ${x1 + dx} ${y1}, ${x2 - dx} ${y2}, ${x2} ${y2}" fill="none" stroke="${stroke}" stroke-width="1.6" stroke-opacity="0.82" marker-end="url(#sg-arrow)"/>`
      );
    }

    const nodeCards = [];
    for (const { x, y, node } of pos.values()) {
      const kind = String(node.kind || "").toLowerCase();
      const color = KIND_COLORS[kind] || "#38bdf8";
      const isSel = selectedId === node.id;
      const shortSum = String(node.summary || "").slice(0, 24);
      nodeCards.push(`
        <g class="dag-node" data-nid="${node.id}" transform="translate(${x}, ${y})" style="cursor:pointer">
          <rect width="${nodeW}" height="${nodeH}" rx="8" fill="var(--surface)" stroke="${isSel ? "#ffffff" : color}" stroke-width="${isSel ? "2.2" : "1.3"}"/>
          <rect width="5" height="${nodeH}" rx="2" fill="${color}"/>
          <text x="14" y="18" fill="${color}" font-size="11" font-weight="700" font-family="var(--font-mono)">#${node.id} ${UI.esc(kind)} · ${UI.esc(node.state)}</text>
          <text x="14" y="38" fill="var(--text)" font-size="12" font-family="var(--font-sans)">${UI.esc(shortSum)}</text>
        </g>`);
    }

    container.innerHTML = `
      <div class="dag-tools">
        <button class="btn sm" data-zoom="in">+</button>
        <button class="btn sm" data-zoom="out">-</button>
        <button class="btn sm" data-zoom="fit">适应</button>
      </div>
      <div class="dag-legend">
        <span style="color:#6366f1">● Goal</span>
        <span style="color:#0ea5e9">● Intent</span>
        <span style="color:#22c55e">● Fact</span>
        <span style="color:#f59e0b">● Hint</span>
        <span style="color:#ff4d6d">● Finding</span>
      </div>
      <svg width="100%" height="100%" style="display:block;cursor:grab">
        <defs>
          <marker id="sg-arrow" viewBox="0 0 10 10" refX="8" refY="5" markerWidth="6" markerHeight="6" orient="auto-start-reverse">
            <path d="M 0 1.5 L 9 5 L 0 8.5 z" fill="#475569"/>
          </marker>
        </defs>
        <g id="dag-vp" transform="translate(0,0) scale(1)">
          ${edgePaths.join("")}
          ${nodeCards.join("")}
        </g>
      </svg>`;

    const svg = container.querySelector("svg");
    const vp = container.querySelector("#dag-vp");
    const state = { x: 10, y: 10, scale: 1, dragging: false, moved: false, sx: 0, sy: 0, ox: 0, oy: 0 };

    const applyFit = () => {
      const rect = container.getBoundingClientRect();
      const cw = Math.max(rect.width || 640, 260);
      const ch = Math.max(rect.height || 380, 220);
      const s = Math.min(1, (cw - 24) / totalW, (ch - 24) / totalH);
      state.scale = Math.max(0.35, s);
      state.x = Math.max(12, (cw - totalW * state.scale) / 2);
      state.y = Math.max(12, (ch - totalH * state.scale) / 2);
      vp.setAttribute("transform", `translate(${state.x.toFixed(1)},${state.y.toFixed(1)}) scale(${state.scale.toFixed(3)})`);
    };

    const applyTransform = () => {
      vp.setAttribute("transform", `translate(${state.x.toFixed(1)},${state.y.toFixed(1)}) scale(${state.scale.toFixed(3)})`);
    };

    applyFit();

    if (container._sgRo) {
      container._sgRo.disconnect();
      container._sgRo = null;
    }
    if (typeof ResizeObserver !== "undefined") {
      const ro = new ResizeObserver(() => {
        if (!svg.isConnected) {
          ro.disconnect();
          return;
        }
        applyFit();
      });
      ro.observe(container);
      container._sgRo = ro;
    }

    svg.addEventListener("pointerdown", (ev) => {
      state.dragging = true;
      state.moved = false;
      state.sx = ev.clientX;
      state.sy = ev.clientY;
      state.ox = state.x;
      state.oy = state.y;
      svg.style.cursor = "grabbing";
      svg.setPointerCapture?.(ev.pointerId);
    });
    svg.addEventListener("pointermove", (ev) => {
      if (!state.dragging) return;
      const dx = ev.clientX - state.sx;
      const dy = ev.clientY - state.sy;
      if (Math.abs(dx) > 4 || Math.abs(dy) > 4) state.moved = true;
      state.x = state.ox + dx;
      state.y = state.oy + dy;
      applyTransform();
    });
    const endDrag = (ev) => {
      if (!state.dragging) return;
      state.dragging = false;
      svg.style.cursor = "grab";
      if (ev && ev.pointerId !== undefined) svg.releasePointerCapture?.(ev.pointerId);
    };
    svg.addEventListener("pointerup", endDrag);
    svg.addEventListener("pointercancel", endDrag);

    svg.addEventListener(
      "wheel",
      (ev) => {
        ev.preventDefault();
        const factor = ev.deltaY < 0 ? 1.12 : 0.89;
        state.scale = Math.min(2.2, Math.max(0.3, state.scale * factor));
        applyTransform();
      },
      { passive: false }
    );

    container.querySelectorAll("[data-zoom]").forEach((btn) => {
      btn.addEventListener("click", () => {
        const mode = btn.dataset.zoom;
        if (mode === "in") state.scale = Math.min(2.2, state.scale * 1.18);
        else if (mode === "out") state.scale = Math.max(0.3, state.scale * 0.84);
        else {
          applyFit();
          return;
        }
        applyTransform();
      });
    });

    container.querySelectorAll(".dag-node").forEach((el) => {
      el.addEventListener("click", (ev) => {
        if (state.moved) return;
        ev.stopPropagation();
        const nid = Number(el.dataset.nid);
        const found = nodes.find((n) => n.id === nid);
        if (found && onNodeClick) onNodeClick(found);
      });
    });
  }

  return { render };
})();
