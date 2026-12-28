// Minimal vanilla JS controller for safeguard-next. Zero external deps.
const $ = (id) => document.getElementById(id);
let currentRunId = null;
let es = null;
let streamAutoScroll = true;

function esc(s) {
  return String(s == null ? '' : s)
    .replace(/&/g, '&amp;').replace(/</g, '&lt;').replace(/>/g, '&gt;').replace(/"/g, '&quot;');
}

function fmtTime(iso) {
  if (!iso) return '';
  const d = new Date(iso);
  return d.toLocaleTimeString('zh-CN', { hour12: false });
}

function statusLabel(s) {
  const map = { running: '运行中', done: '已完成', stopped: '已停止', interrupted: '已中断', error: '出错', queued: '排队中' };
  return map[s] || s;
}

async function api(path, opts = {}) {
  const r = await fetch(path, {
    ...opts,
    headers: { 'Content-Type': 'application/json', ...(opts.headers || {}) },
  });
  if (!r.ok) {
    let msg = r.statusText;
    try { const j = await r.json(); if (j.error) msg = j.error; } catch (_) {}
    throw new Error(msg);
  }
  return r.json();
}

// --- Model config ---
async function refreshModels() {
  try {
    const data = await api('/api/models');
    const items = data.items || [];
    const def = items.find(m => m.is_default) || items[0];
    if (def) {
      $('model-pill').textContent = def.name + ' · ' + def.model;
      $('model-pill').className = 'pill';
    } else {
      $('model-pill').textContent = '未配置模型（点击设置）';
      $('model-pill').className = 'pill pill-muted';
    }
    renderModelList(items);
  } catch (e) {
    $('model-pill').textContent = '后端连接失败';
  }
}

function renderModelList(items) {
  const box = $('model-list');
  if (!items.length) {
    box.innerHTML = '<div class="empty muted">还没有模型配置，在下方添加一个即可开始。</div>';
    return;
  }
  box.innerHTML = items.map(m => `
    <div class="model-item">
      <div>
        <strong>${esc(m.name)}</strong> ${m.is_default ? '<span class="pill">默认</span>' : ''}
        <div class="muted">${esc(m.format)} · ${esc(m.model)} · ${esc(m.base_url)} ${m.has_key ? '· 已存 Key' : '· 未设 Key'}</div>
      </div>
      <div>
        ${!m.is_default ? `<button class="btn btn-ghost btn-sm" onclick="setDefaultModel(${m.id})">设为默认</button>` : ''}
        <button class="btn btn-danger btn-sm" onclick="deleteModel(${m.id})">删除</button>
      </div>
    </div>`).join('');
}

function openModelModal() { $('model-modal').hidden = false; refreshModels(); }
function closeModelModal() { $('model-modal').hidden = true; }

async function setDefaultModel(id) {
  await api(`/api/models/${id}/default`, { method: 'POST' });
  refreshModels();
}
async function deleteModel(id) {
  await api(`/api/models/${id}`, { method: 'DELETE' });
  refreshModels();
}

async function submitModel(e) {
  e.preventDefault();
  const fd = new FormData(e.target);
  try {
    await api('/api/models', {
      method: 'POST',
      body: JSON.stringify({
        name: fd.get('name'), format: fd.get('format'), base_url: fd.get('base_url'),
        model: fd.get('model'), api_key: fd.get('api_key'), is_default: true,
      }),
    });
    e.target.reset();
    refreshModels();
  } catch (err) {
    alert('保存失败：' + err.message);
  }
  return false;
}

// --- Runs list ---
async function loadRuns() {
  try {
    const data = await api('/api/runs');
    const items = data.items || [];
    const box = $('runs-list');
    if (!items.length) {
      box.innerHTML = '<div class="empty">暂无任务，在上方输入目标开始第一次自动测试。</div>';
      return;
    }
    box.innerHTML = items.map(r => `
      <div class="run-card" onclick="location.hash='${esc(r.id)}'">
        <div>
          <div class="run-card-target">${esc(r.target)}</div>
          <div class="run-card-meta">#${r.run_seq} · ${fmtTime(r.created_at)} · 跑了 ${r.rounds} 轮${r.restarts ? ' · 重启 ' + r.restarts + ' 次' : ''}</div>
        </div>
        <div class="run-card-right">
          <span class="badge badge-${esc(r.status)}">${statusLabel(r.status)}</span>
          <span class="loot-count">战果 ${r.verified_count || 0}</span>
        </div>
      </div>`).join('');
  } catch (err) {
    console.error(err);
  }
}

$('run-form').addEventListener('submit', async (e) => {
  e.preventDefault();
  const errBox = $('form-error');
  errBox.hidden = true;
  const btn = $('run-submit');
  btn.disabled = true;
  try {
    const run = await api('/api/runs', {
      method: 'POST',
      body: JSON.stringify({
        target: $('target-input').value,
        objective: $('objective-input').value,
        allow_public_egress: $('allow-public').checked,
      }),
    });
    location.hash = run.id;
  } catch (err) {
    errBox.textContent = '启动失败：' + err.message;
    errBox.hidden = false;
  } finally {
    btn.disabled = false;
  }
});

// --- Detail view ---
async function openDetail(id) {
  currentRunId = id;
  if (es) { es.close(); es = null; }
  $('home-view').hidden = true;
  $('detail-view').hidden = false;
  $('live-stream').innerHTML = '';
  $('loot-list').innerHTML = '';
  $('excluded-list').innerHTML = '';
  $('loot-count').textContent = '0';
  $('excluded-count').textContent = '0';

  const d = await api(`/api/runs/${id}`);
  renderRunDetail(d);
  const url = new URL(location.href);
  url.pathname = `/api/runs/${id}/stream`;
  es = new EventSource(url.toString());
  es.onmessage = (ev) => {
    try {
      const e = JSON.parse(ev.data);
      appendStreamEvent(e);
      if (e.kind === 'loot' || (e.kind === 'status' && (e.text || '').startsWith('任务结束'))) {
        refreshLootAndDetail(id);
      }
    } catch (_) {}
  };
  es.onerror = () => {
    // EventSource auto-reconnects with Last-Event-ID.
  };
}

function renderRunDetail(d) {
  const r = d.run;
  $('d-target').textContent = r.target;
  $('d-status').textContent = statusLabel(r.status);
  $('d-status').className = 'badge badge-' + r.status;
  $('d-report-link').href = `/api/runs/${r.id}/report`;
  $('d-stop-btn').style.display = r.status === 'running' ? '' : 'none';
  $('stream-meta').textContent = `${r.rounds} 轮 · ${r.restarts} 次重启 · ${(r.tokens_used / 10000).toFixed(1)}万 tokens`;

  const sumBox = $('d-summary');
  if (r.status !== 'running' && r.summary) {
    sumBox.textContent = r.summary + (r.error ? '（' + r.error + '）' : '');
    sumBox.hidden = false;
  } else {
    sumBox.hidden = true;
  }

  const tags = [];
  (r.scope_domains || []).forEach(x => tags.push(`<span class="scope-tag">${esc(x)}（含子域）</span>`));
  (r.scope_cidrs || []).forEach(x => tags.push(`<span class="scope-tag">${esc(x)}</span>`));
  if (r.allow_public_egress) tags.push('<span class="scope-tag">公网已放开</span>');
  if (!tags.length) tags.push('<span class="muted">（无域名/IP 白名单）</span>');
  $('scope-info').innerHTML = tags.join('');

  renderLoot(d.verified || [], d.excluded || []);
}

function renderLoot(verified, excluded) {
  const lb = $('loot-list');
  $('loot-count').textContent = verified.length;
  if (!verified.length) {
    lb.innerHTML = '<div class="empty muted">正在深挖，确认后的战果会实时出现在这里。<br>（目前尚无通过宿主独立复现的战果）</div>';
  } else {
    lb.innerHTML = verified.map(v => `
      <div class="loot-card">
        <h4>✓ ${esc(v.vuln_class || '已验证战果')}</h4>
        <div class="l-target">${esc(v.target)}</div>
        <div class="loot-row"><strong>拿到啥：</strong>${esc(v.plain)}</div>
        ${v.evidence ? `<div class="loot-row"><strong>证据：</strong><div class="loot-ev">${esc(v.evidence)}</div></div>` : ''}
        ${v.fix ? `<div class="loot-row"><strong>咋修：</strong>${esc(v.fix)}</div>` : ''}
      </div>`).join('');
  }

  $('excluded-count').textContent = excluded.length;
  const eb = $('excluded-list');
  if (excluded.length) {
    eb.innerHTML = excluded.map(v => `
      <div class="excluded-item">
        <strong>[${esc(v.verdict)}]</strong> ${esc(v.target)}：${esc(v.plain)}<br>
        <span class="muted">原因：${esc(v.reason || '未通过验证')}</span>
      </div>`).join('');
  } else {
    eb.innerHTML = '<div class="muted">暂无排除记录</div>';
  }
}

function appendStreamEvent(e) {
  const box = $('live-stream');
  const div = document.createElement('div');
  const cls = e.kind === 'command' ? 'stream-command' : (e.kind === 'loot' ? 'stream-loot' : (e.kind === 'error' ? 'stream-error' : (e.kind === 'status' ? 'stream-status' : '')));
  div.className = 'stream-item ' + cls;
  const t = e.created_at ? '[' + fmtTime(e.created_at) + '] ' : '';
  div.textContent = t + (e.text || '');
  box.appendChild(div);
  // Keep DOM bounded for very long runs.
  while (box.children.length > 800) box.removeChild(box.firstChild);
  box.scrollTop = box.scrollHeight;
}

let refreshTimer = null;
function refreshLootAndDetail(id) {
  if (refreshTimer) clearTimeout(refreshTimer);
  refreshTimer = setTimeout(async () => {
    if (currentRunId !== id) return;
    try {
      const d = await api(`/api/runs/${id}`);
      renderRunDetail(d);
    } catch (_) {}
  }, 300);
}

async function stopCurrentRun() {
  if (!currentRunId) return;
  try {
    await api(`/api/runs/${currentRunId}/stop`, { method: 'POST' });
    refreshLootAndDetail(currentRunId);
  } catch (e) {
    alert(e.message);
  }
}

async function addScope(e) {
  e.preventDefault();
  const v = $('scope-add-input').value.trim();
  if (!v || !currentRunId) return false;
  const body = v.match(/^\d+\.\d+\.\d+\.\d+(\/\d+)?$/) ? { cidrs: [v.includes('/') ? v : v + '/32'] } : { domains: [v] };
  try {
    await api(`/api/runs/${currentRunId}/scope`, { method: 'POST', body: JSON.stringify(body) });
    $('scope-add-input').value = '';
    refreshLootAndDetail(currentRunId);
  } catch (err) {
    alert('追加失败：' + err.message);
  }
  return false;
}

// Router
function route() {
  const hash = (location.hash || '').replace(/^#/, '');
  if (hash) {
    openDetail(hash).catch(err => {
      alert('加载任务失败：' + err.message);
      location.hash = '';
    });
  } else {
    if (es) { es.close(); es = null; }
    currentRunId = null;
    $('detail-view').hidden = true;
    $('home-view').hidden = false;
    loadRuns();
  }
}
window.addEventListener('hashchange', route);

// Initial boot
refreshModels().then(route);
setInterval(() => { if (!location.hash) loadRuns(); }, 5000);
