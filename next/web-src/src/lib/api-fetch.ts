import { t } from "@/i18n";
import { auth, clearSession, isCurrentSession } from "@/lib/auth";

export function getToken(): string | null {
  const token = auth.getToken();
  if (!token) throw new Error(t("Unauthorized"));
  return token;
}

// ApiError is what http() throws for a non-2xx response: the message is the
// server's {error} (or "METHOD path: status"), and status lets callers tell
// failures apart.
export class ApiError extends Error {
  status: number;
  constructor(message: string, status: number) {
    super(message);
    this.name = "ApiError";
    this.status = status;
  }
}

export class ForbiddenError extends ApiError {
  constructor(message: string) {
    super(message, 403);
    this.name = "ForbiddenError";
  }
}

// errorMessage returns the server's {error} text, or fallback for an empty or
// non-JSON error response.
export async function errorMessage(r: Response, fallback: string): Promise<string> {
  try {
    const payload = (await r.json()) as { error?: unknown };
    if (typeof payload.error === "string" && payload.error.trim()) return payload.error.trim();
  } catch {
    // Keep the fallback.
  }
  return fallback;
}

// apiFetch sends a request to /api<path> with the session token. Every API
// call goes through it, so 401/403 are handled in one place:
//   - 401: the session is gone. clearSession() sends the browser to /login
//     and the call throws. Public auth endpoints (status/init/login) pass their
//     own handling instead (see publicFetch).
//   - 403: throws ForbiddenError with the server's message.
// Any other response is returned for the caller to read.
export async function apiFetch(path: string, init?: RequestInit): Promise<Response> {
  const token = getToken();
  const r = await fetch(`/api${path}`, {
    ...init,
    credentials: "same-origin",
    redirect: "error",
    headers: {
      ...(token ? { Authorization: `Bearer ${token}` } : {}),
      ...(init?.headers as Record<string, string> | undefined),
    },
  });
  // Ignore a stale response, including a 401 that belongs to an older login.
  if (token !== getToken()) throw new Error(t("Unauthorized"));
  if (r.status === 401) {
    clearSession(token);
    throw new Error(t("Unauthorized"));
  }
  if (r.status === 403) {
    throw new ForbiddenError(await errorMessage(r, `${init?.method ?? "GET"} ${path}: ${r.status}`));
  }
  return r;
}

// publicFetch calls a public /api endpoint (auth status/init/login) without the
// session token and without the 401 → redirect behavior.
export async function publicFetch(path: string, init?: RequestInit): Promise<Response> {
  return fetch(`/api${path}`, {
    ...init,
    credentials: "same-origin",
    redirect: "error",
    headers: {
      ...(init?.body ? { "Content-Type": "application/json" } : {}),
      ...(init?.headers as Record<string, string> | undefined),
    },
  });
}

// signOut revokes the server session (POST /api/auth/logout), then drops the
// token and the route-guard cookie and goes to /login.
const SIGN_OUT_TIMEOUT_MS = 5000;

export async function signOut(): Promise<void> {
  const token = auth.getToken();
  if (token) {
    const ctl = new AbortController();
    const timer = setTimeout(() => ctl.abort(), SIGN_OUT_TIMEOUT_MS);
    try {
      await fetch("/api/auth/logout", {
        method: "POST",
        headers: { Authorization: `Bearer ${token}` },
        credentials: "same-origin",
        signal: ctl.signal,
      });
    } catch {
      // Ignored: the token leaves this browser either way.
    } finally {
      clearTimeout(timer);
    }
  }
  clearSession(token);
}

export { isCurrentSession };
