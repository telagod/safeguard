import { setClientSessionMarker } from "@/lib/cookie.client";

const TOKEN_KEY = "safeguard_token";

// A protected document is tied to the session that opened it. A different
// tab can replace localStorage in between two asynchronous review steps.
// Do not let the old document inherit the replacement session.
let documentSession: string | undefined;
export function bindSession(token: string): void {
  documentSession ??= token;
}

export function isCurrentSession(token: string | null): boolean {
  return documentSession === undefined || documentSession === token;
}

export interface CurrentUser {
  id: string;
  name: string;
  username: string;
  email: string;
  avatar: string;
  role: string;
}

// clearSession ends the session after the API answered 401: it drops the
// stored token and the route-guard cookie and sends the browser to /login.
export function clearSession(expected?: string | null): void {
  if (typeof window === "undefined") return;
  const current = auth.getToken();
  if (!isCurrentSession(current) || (expected !== undefined && expected !== current)) return;
  localStorage.removeItem(TOKEN_KEY);
  setClientSessionMarker(TOKEN_KEY, false);
  window.location.href = "/login";
}

export const auth = {
  getToken(): string | null {
    if (typeof window === "undefined") return null;
    // Mock demo: no real login; return a fake token so the route guard allows going straight into the main UI.
    return localStorage.getItem(TOKEN_KEY) ?? (process.env.NEXT_PUBLIC_MOCK === "1" ? "mock-demo" : null);
  },

  setToken(token: string): void {
    localStorage.setItem(TOKEN_KEY, token);
    setClientSessionMarker(TOKEN_KEY, true);
  },

  clearToken(): void {
    localStorage.removeItem(TOKEN_KEY);
    setClientSessionMarker(TOKEN_KEY, false);
  },

  // Parse the current user from the JWT payload's sub field; display only, no signature verification.
  getCurrentUser(): CurrentUser | null {
    const token = this.getToken();
    if (!token) return null;
    try {
      const parts = token.split(".");
      if (parts.length !== 3) return null;
      // base64url → base64
      const payload = JSON.parse(atob(parts[1].replace(/-/g, "+").replace(/_/g, "/")));
      const username: string = payload.sub ?? "SAFEGUARD";
      return { id: "1", name: username, username, email: "", avatar: "", role: "operator" };
    } catch {
      return null;
    }
  },
};
