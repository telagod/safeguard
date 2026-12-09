import { formatHttpErrorMessage } from "./errorFormat";

const TOKEN_KEY = "safeguard_jwt";

let unauthorizedHandler: (() => void) | null = null;

export function setUnauthorizedHandler(fn: () => void) {
  unauthorizedHandler = fn;
}

export function getToken(): string | null {
  try {
    return localStorage.getItem(TOKEN_KEY);
  } catch {
    return null;
  }
}

export function setToken(token: string | null) {
  try {
    if (token) {
      localStorage.setItem(TOKEN_KEY, token);
    } else {
      localStorage.removeItem(TOKEN_KEY);
    }
  } catch {
    // ignore storage quota errors
  }
  if (!token || token !== sharedEsToken) {
    closeSharedEventSource();
  }
}

export class ApiError extends Error {
  status: number;
  constructor(status: number, message: string) {
    super(message);
    this.status = status;
  }
}

async function request<T>(
  method: string,
  path: string,
  body?: unknown,
  opts?: { signal?: AbortSignal; skipAuthRedirect?: boolean }
): Promise<T> {
  const url = path.startsWith("/api/") ? path : `/api/v1${path}`;
  const headers: Record<string, string> = {};
  const tok = getToken();
  if (tok) {
    headers["Authorization"] = `Bearer ${tok}`;
  }
  if (body !== undefined) {
    headers["Content-Type"] = "application/json";
  }

  const resp = await fetch(url, {
    method,
    headers,
    body: body !== undefined ? JSON.stringify(body) : undefined,
    signal: opts?.signal,
  });

  if (resp.status === 401 && !opts?.skipAuthRedirect) {
    setToken(null);
    unauthorizedHandler?.();
  }

  const text = await resp.text();
  let parsed: Record<string, unknown> | null = null;
  try {
    parsed = text ? (JSON.parse(text) as Record<string, unknown>) : null;
  } catch {
    parsed = null;
  }

  if (!resp.ok) {
    const errMsg = formatHttpErrorMessage(
      resp.status,
      text,
      parsed,
      resp.headers.get("content-type")
    );
    throw new ApiError(resp.status, errMsg);
  }

  return (parsed ?? (text as unknown)) as T;
}

export async function downloadBlob(path: string, filename: string): Promise<void> {
  const url = path.startsWith("/api/") ? path : `/api/v1${path}`;
  const tok = getToken();
  const resp = await fetch(url, {
    headers: tok ? { Authorization: `Bearer ${tok}` } : {},
  });
  if (resp.status === 401) {
    setToken(null);
    unauthorizedHandler?.();
    throw new ApiError(401, "会话已过期，请重新登录");
  }
  if (!resp.ok) {
    const text = await resp.text().catch(() => "");
    let parsed: Record<string, unknown> | null = null;
    try {
      parsed = text ? (JSON.parse(text) as Record<string, unknown>) : null;
    } catch {
      parsed = null;
    }
    const errMsg = formatHttpErrorMessage(
      resp.status,
      text,
      parsed,
      resp.headers.get("content-type")
    );
    throw new ApiError(resp.status, errMsg);
  }
  const blob = await resp.blob();
  const objUrl = URL.createObjectURL(blob);
  const a = document.createElement("a");
  a.href = objUrl;
  a.download = filename;
  document.body.appendChild(a);
  a.click();
  a.remove();
  URL.revokeObjectURL(objUrl);
}

export const api = {
  get: <T>(path: string, signal?: AbortSignal) => request<T>("GET", path, undefined, { signal }),
  post: <T>(
    path: string,
    body?: unknown,
    opts?: { skipAuthRedirect?: boolean; signal?: AbortSignal }
  ) => request<T>("POST", path, body ?? {}, opts),
  put: <T>(path: string, body?: unknown) => request<T>("PUT", path, body ?? {}),
  patch: <T>(path: string, body?: unknown) => request<T>("PATCH", path, body ?? {}),
  del: <T>(path: string, body?: unknown) => request<T>("DELETE", path, body),
};

const sseListeners = new Set<(ev: Record<string, unknown>) => void>();
const sseStatusListeners = new Set<(online: boolean) => void>();
let sharedEs: EventSource | null = null;
let sharedEsToken: string | null = null;
let sseOnlineState = false;
let sseConnectInFlight = false;
let sseReconnectTimer: number | null = null;
let sseBackoffMs = 1500;
let sseEpoch = 0;

function setSseOnlineState(online: boolean) {
  if (sseOnlineState === online) return;
  sseOnlineState = online;
  for (const cb of sseStatusListeners) {
    try {
      cb(online);
    } catch {
      // isolate subscriber errors
    }
  }
}

function dispatchSseEvent(parsed: Record<string, unknown>) {
  for (const cb of sseListeners) {
    try {
      cb(parsed);
    } catch {
      // isolate subscriber errors so one broken handler never blocks others
    }
  }
}

function closeSharedEventSource() {
  sseEpoch += 1;
  if (sseReconnectTimer !== null) {
    window.clearTimeout(sseReconnectTimer);
    sseReconnectTimer = null;
  }
  if (sharedEs) {
    sharedEs.close();
    sharedEs = null;
  }
  sharedEsToken = null;
  sseConnectInFlight = false;
  setSseOnlineState(false);
}

function scheduleReconnect(expectedEpoch: number) {
  if (sseReconnectTimer !== null || sseListeners.size === 0 || !getToken()) return;
  const delay = sseBackoffMs;
  sseBackoffMs = Math.min(20_000, Math.round(sseBackoffMs * 1.7));
  sseReconnectTimer = window.setTimeout(() => {
    sseReconnectTimer = null;
    if (expectedEpoch !== sseEpoch || sseListeners.size === 0 || !getToken()) return;
    void ensureSharedEventSource();
  }, delay);
}

async function ensureSharedEventSource() {
  const tok = getToken();
  if (!tok || sseListeners.size === 0) {
    closeSharedEventSource();
    return;
  }
  if (
    sharedEs &&
    sharedEsToken === tok &&
    sharedEs.readyState !== EventSource.CLOSED
  ) {
    return;
  }
  if (sseConnectInFlight) return;

  const myEpoch = ++sseEpoch;
  if (sharedEs) {
    sharedEs.close();
    sharedEs = null;
  }
  sharedEsToken = tok;
  sseConnectInFlight = true;

  try {
    const ticketRes = await api.post<{ ticket: string }>("/auth/sse-ticket", {});
    if (myEpoch !== sseEpoch || sseListeners.size === 0 || getToken() !== tok) {
      return;
    }
    const es = new EventSource(
      `/api/v1/events/stream?ticket=${encodeURIComponent(ticketRes.ticket)}`
    );
    sharedEs = es;

    es.onopen = () => {
      if (myEpoch !== sseEpoch) return;
      sseBackoffMs = 1500;
      setSseOnlineState(true);
    };

    es.onmessage = (e) => {
      if (myEpoch !== sseEpoch) return;
      try {
        const parsed = JSON.parse(e.data) as Record<string, unknown>;
        dispatchSseEvent(parsed);
      } catch {
        // ignore keepalives
      }
    };

    es.addEventListener("resync", (e) => {
      if (myEpoch !== sseEpoch) return;
      try {
        const raw = (e as MessageEvent).data;
        const parsed = raw ? (JSON.parse(raw) as Record<string, unknown>) : { type: "resync" };
        dispatchSseEvent({ type: "resync", ...parsed });
      } catch {
        dispatchSseEvent({ type: "resync" });
      }
    });

    es.onerror = () => {
      if (myEpoch !== sseEpoch) return;
      setSseOnlineState(false);
      // Tickets are single-use, so close and re-issue a fresh ticket with backoff on drop.
      es.close();
      if (sharedEs === es) sharedEs = null;
      scheduleReconnect(myEpoch);
    };
  } catch (err) {
    if (myEpoch !== sseEpoch) return;
    setSseOnlineState(false);
    if (err instanceof ApiError && err.status === 401) {
      return;
    }
    scheduleReconnect(myEpoch);
  } finally {
    if (myEpoch === sseEpoch) {
      sseConnectInFlight = false;
    }
  }
}

export function subscribeEvents(onEvent: (ev: Record<string, unknown>) => void): () => void {
  sseListeners.add(onEvent);
  void ensureSharedEventSource();
  return () => {
    sseListeners.delete(onEvent);
    if (sseListeners.size === 0) {
      closeSharedEventSource();
    }
  };
}

export function subscribeSseStatus(onStatus: (online: boolean) => void): () => void {
  sseStatusListeners.add(onStatus);
  onStatus(sseOnlineState);
  return () => {
    sseStatusListeners.delete(onStatus);
  };
}
