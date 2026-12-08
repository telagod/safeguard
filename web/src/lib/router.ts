import { useCallback, useEffect, useState } from "react";
import { PageId } from "../types";

export interface RouteState {
  page: PageId;
  params: URLSearchParams;
}

const VALID_PAGES = new Set<PageId>([
  "command",
  "dashboard",
  "agents",
  "assets",
  "reports",
  "settings",
]);

function normalizePage(raw: string): PageId {
  const clean = raw.trim().toLowerCase();
  if (!clean || clean === "home" || clean === "command") return "command";
  if (clean === "models") return "settings";
  if (VALID_PAGES.has(clean as PageId)) return clean as PageId;
  return "command";
}

/** Parse window.location.hash into typed PageId + URLSearchParams. */
export function parseRoute(hash?: string): RouteState {
  const raw = (hash ?? (typeof window !== "undefined" ? window.location.hash : ""))
    .replace(/^#/, "")
    .trim();

  if (!raw) {
    return { page: "command", params: new URLSearchParams() };
  }

  // Legacy `#models` -> `#/settings?section=models`
  if (raw === "models") {
    return {
      page: "settings",
      params: new URLSearchParams({ section: "models" }),
    };
  }

  const withoutLeadingSlash = raw.replace(/^\/+/, "");
  const qIdx = withoutLeadingSlash.indexOf("?");
  const pagePart =
    qIdx >= 0 ? withoutLeadingSlash.slice(0, qIdx) : withoutLeadingSlash;
  const queryPart = qIdx >= 0 ? withoutLeadingSlash.slice(qIdx + 1) : "";

  return {
    page: normalizePage(pagePart),
    params: new URLSearchParams(queryPart),
  };
}

export type RouteParamValue = string | number | boolean | null | undefined;

/** Build canonical hash string `#/<page>?<params>`. */
export function buildHash(
  page: PageId,
  params?: Record<string, RouteParamValue> | URLSearchParams
): string {
  const sp =
    params instanceof URLSearchParams
      ? new URLSearchParams(params.toString())
      : new URLSearchParams();

  if (params && !(params instanceof URLSearchParams)) {
    for (const [k, v] of Object.entries(params)) {
      if (v === null || v === undefined || v === "" || v === false) continue;
      sp.set(k, v === true ? "1" : String(v));
    }
  }

  const qs = sp.toString();
  return qs ? `#/${page}?${qs}` : `#/${page}`;
}

/** Navigate to a page with optional query params via location hash. */
export function navigateTo(
  page: PageId,
  params?: Record<string, RouteParamValue> | URLSearchParams,
  opts?: { replace?: boolean }
): void {
  if (typeof window === "undefined") return;
  const nextHash = buildHash(page, params);
  if (window.location.hash === nextHash) return;
  if (opts?.replace) {
    const url = `${window.location.pathname}${window.location.search}${nextHash}`;
    window.history.replaceState(null, "", url);
    window.dispatchEvent(new HashChangeEvent("hashchange"));
  } else {
    window.location.hash = nextHash;
  }
}

/** Subscribe to structured hash routes with helpers for updating search params. */
export function useRoute() {
  const [route, setRoute] = useState<RouteState>(() => parseRoute());

  useEffect(() => {
    const sync = () => setRoute(parseRoute());
    window.addEventListener("hashchange", sync);
    return () => window.removeEventListener("hashchange", sync);
  }, []);

  const navigate = useCallback(
    (
      page: PageId,
      params?: Record<string, RouteParamValue> | URLSearchParams,
      opts?: { replace?: boolean }
    ) => {
      navigateTo(page, params, opts);
    },
    []
  );

  const setParam = useCallback(
    (
      key: string,
      value: RouteParamValue,
      opts?: { replace?: boolean }
    ) => {
      const current = parseRoute();
      const nextParams = new URLSearchParams(current.params.toString());
      if (
        value === null ||
        value === undefined ||
        value === "" ||
        value === false
      ) {
        nextParams.delete(key);
      } else {
        nextParams.set(key, value === true ? "1" : String(value));
      }
      navigateTo(current.page, nextParams, opts);
    },
    []
  );

  const setParams = useCallback(
    (
      updates: Record<string, RouteParamValue>,
      opts?: { replace?: boolean }
    ) => {
      const current = parseRoute();
      const nextParams = new URLSearchParams(current.params.toString());
      for (const [key, value] of Object.entries(updates)) {
        if (
          value === null ||
          value === undefined ||
          value === "" ||
          value === false
        ) {
          nextParams.delete(key);
        } else {
          nextParams.set(key, value === true ? "1" : String(value));
        }
      }
      navigateTo(current.page, nextParams, opts);
    },
    []
  );

  return {
    page: route.page,
    params: route.params,
    navigate,
    setParam,
    setParams,
  };
}
