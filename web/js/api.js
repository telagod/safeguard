const Api = (() => {
  const TOK_KEY = "sg_tok";
  const cache = new Map();
  const inflight = new Map();
  let unauthorizedCb = null;

  function getToken() {
    try {
      return sessionStorage.getItem(TOK_KEY) || "";
    } catch {
      return "";
    }
  }

  function setToken(tok) {
    try {
      if (tok) sessionStorage.setItem(TOK_KEY, tok);
      else sessionStorage.removeItem(TOK_KEY);
    } catch {
      // ignore storage failure
    }
  }

  function clearToken() {
    setToken("");
    cache.clear();
  }

  function isAuthed() {
    return getToken().length > 0;
  }

  function onUnauthorized(fn) {
    unauthorizedCb = fn;
  }

  function invalidate(prefix = "") {
    if (!prefix) {
      cache.clear();
      return;
    }
    for (const k of cache.keys()) {
      if (k.startsWith(prefix)) cache.delete(k);
    }
  }

  async function request(path, opt = {}) {
    const {
      method = "GET",
      body,
      headers = {},
      rawBody = false,
      abortKey = null,
      auth = true,
    } = opt;

    let controller = null;
    if (abortKey) {
      const prev = inflight.get(abortKey);
      if (prev) prev.abort();
      controller = new AbortController();
      inflight.set(abortKey, controller);
    }

    const reqHeaders = { ...headers };
    if (auth) {
      const tok = getToken();
      if (tok) reqHeaders["Authorization"] = `Bearer ${tok}`;
    }
    let payload = body;
    if (body !== undefined && !rawBody && typeof body !== "string" && !(body instanceof Uint8Array)) {
      reqHeaders["Content-Type"] = reqHeaders["Content-Type"] || "application/json";
      payload = JSON.stringify(body);
    }

    try {
      const resp = await fetch(`/api/v1${path}`, {
        method,
        headers: reqHeaders,
        body: payload,
        signal: controller ? controller.signal : undefined,
      });

      const ct = resp.headers.get("content-type") || "";
      const text = await resp.text();
      let data = null;
      if (text) {
        if (ct.includes("application/json") || text.startsWith("{") || text.startsWith("[")) {
          try {
            data = JSON.parse(text);
          } catch {
            data = text;
          }
        } else {
          data = text;
        }
      }

      if (resp.status === 401 && auth) {
        clearToken();
        if (unauthorizedCb) unauthorizedCb();
        const err = new Error((data && data.error) || "会话已过期，请重新登录");
        err.status = 401;
        throw err;
      }

      if (!resp.ok) {
        const msg = (data && typeof data === "object" && data.error) || text || `HTTP ${resp.status}`;
        const err = new Error(msg);
        err.status = resp.status;
        err.data = data;
        throw err;
      }
      return data;
    } finally {
      if (abortKey && controller && inflight.get(abortKey) === controller) {
        inflight.delete(abortKey);
      }
    }
  }

  async function swr(key, fetcher, ttlMs = 3000) {
    const hit = cache.get(key);
    const now = Date.now();
    if (hit && now - hit.ts < ttlMs) {
      return hit.val;
    }
    const val = await fetcher();
    cache.set(key, { ts: Date.now(), val });
    return val;
  }

  async function download(path, filename, opt = {}) {
    const tok = getToken();
    const headers = { ...(opt.headers || {}) };
    if (tok) headers["Authorization"] = `Bearer ${tok}`;
    const resp = await fetch(`/api/v1${path}`, {
      method: opt.method || "GET",
      headers,
      body: opt.body,
    });
    if (resp.status === 401) {
      clearToken();
      if (unauthorizedCb) unauthorizedCb();
      throw new Error("未授权或登录已过期");
    }
    if (!resp.ok) {
      throw new Error((await resp.text()) || `下载失败 (${resp.status})`);
    }
    const blob = await resp.blob();
    const url = URL.createObjectURL(blob);
    const a = document.createElement("a");
    a.href = url;
    a.download = filename;
    document.body.appendChild(a);
    a.click();
    a.remove();
    setTimeout(() => URL.revokeObjectURL(url), 1500);
  }

  const sse = (() => {
    let es = null;
    let reconnectTimer = null;
    let retryMs = 1000;
    let rafId = 0;
    let dirty = false;
    const recent = [];
    const listeners = new Set();

    function notifyScheduled() {
      if (rafId || !dirty) return;
      rafId = requestAnimationFrame(() => {
        rafId = 0;
        if (!dirty) return;
        dirty = false;
        const snapshot = recent.slice();
        for (const fn of listeners) {
          try {
            fn(snapshot);
          } catch {
            // keep stream healthy
          }
        }
      });
    }

    function connect() {
      const tok = getToken();
      if (!tok || es) return;
      clearTimeout(reconnectTimer);
      es = new EventSource(`/api/v1/events/stream?token=${encodeURIComponent(tok)}`);
      es.onopen = () => {
        retryMs = 1000;
      };
      es.onmessage = (ev) => {
        if (!ev.data) return;
        try {
          const parsed = JSON.parse(ev.data);
          recent.unshift(parsed);
          if (recent.length > 60) recent.length = 60;
          dirty = true;
          notifyScheduled();
        } catch {
          // ignore keepalive/malformed event
        }
      };
      es.onerror = () => {
        close(false);
        if (isAuthed()) {
          reconnectTimer = setTimeout(() => {
            retryMs = Math.min(retryMs * 2, 15000);
            connect();
          }, retryMs);
        }
      };
    }

    function close(resetEvents = true) {
      clearTimeout(reconnectTimer);
      reconnectTimer = null;
      if (es) {
        es.close();
        es = null;
      }
      if (resetEvents) recent.length = 0;
    }

    function subscribe(fn) {
      listeners.add(fn);
      return () => listeners.delete(fn);
    }

    function getRecent() {
      return recent.slice();
    }

    return { connect, close, subscribe, getRecent };
  })();

  return {
    getToken,
    setToken,
    clearToken,
    isAuthed,
    onUnauthorized,
    invalidate,
    get: (p, opt = {}) => request(p, { ...opt, method: "GET" }),
    post: (p, body, opt = {}) => request(p, { ...opt, method: "POST", body }),
    put: (p, body, opt = {}) => request(p, { ...opt, method: "PUT", body }),
    patch: (p, body, opt = {}) => request(p, { ...opt, method: "PATCH", body }),
    del: (p, body, opt = {}) => request(p, { ...opt, method: "DELETE", body }),
    swr,
    download,
    sse,
  };
})();
