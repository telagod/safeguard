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
    const errMsg =
      (parsed && typeof parsed.error === "string" && parsed.error) ||
      text ||
      `HTTP ${resp.status}`;
    throw new ApiError(resp.status, errMsg);
  }

  return (parsed ?? (text as unknown)) as T;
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
let sharedEs: EventSource | null = null;
let sharedEsToken: string | null = null;

function closeSharedEventSource() {
  if (sharedEs) {
    sharedEs.close();
    sharedEs = null;
  }
  sharedEsToken = null;
}

function ensureSharedEventSource() {
  const tok = getToken();
  if (!tok || sseListeners.size === 0) {
    closeSharedEventSource();
    return;
  }
  if (sharedEs && sharedEsToken === tok && sharedEs.readyState !== EventSource.CLOSED) {
    return;
  }
  closeSharedEventSource();
  sharedEsToken = tok;
  sharedEs = new EventSource(`/api/v1/events/stream?token=${encodeURIComponent(tok)}`);
  sharedEs.onmessage = (e) => {
    try {
      const parsed = JSON.parse(e.data) as Record<string, unknown>;
      for (const cb of sseListeners) {
        cb(parsed);
      }
    } catch {
      // ignore keepalives
    }
  };
}

export function subscribeEvents(onEvent: (ev: Record<string, unknown>) => void): () => void {
  sseListeners.add(onEvent);
  ensureSharedEventSource();
  return () => {
    sseListeners.delete(onEvent);
    if (sseListeners.size === 0) {
      closeSharedEventSource();
    }
  };
}
