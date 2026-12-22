import type { MentionKind } from "@/lib/chat-mentions";
import type { NewAssetType } from "@/lib/types";

// A static export may append a slash. Match whole path segments and prefer
// the longest match, e.g. approvals wins over the interception rules page.
export function activeLink<T extends { url: string }>(items: readonly T[], pathname: string): T | undefined {
  let path = pathname;
  try {
    path = decodeURIComponent(pathname);
  } catch {
    // A malformed escape should not prevent the rest of the sidebar rendering.
  }
  let match: T | undefined;
  for (const item of items) {
    if (path !== item.url && !path.startsWith(`${item.url}/`)) continue;
    if (!match || item.url.length > match.url.length) match = item;
  }
  return match;
}

const assetTabs: string[] = ["root_domain", "subdomain", "ip", "service", "endpoint", "app"];

export function isAssetTab(tab: string): tab is NewAssetType {
  return assetTabs.includes(tab);
}

export function isAssetID(id: string) {
  return /^[1-9]\d*$/.test(id) && Number.isSafeInteger(Number(id));
}

export interface NavigationHit {
  kind: "task" | "finding" | "asset" | "conversation";
  id: string;
  label: string;
  asset_type?: NewAssetType;
}

// The server only supplies identifiers. Never navigate to a URL from a result.
// Tests and demo fixtures also use string IDs for tasks and findings.
export function hitHref(item: NavigationHit): string | null {
  if (typeof item.id !== "string" || !/^[\w-]{1,80}$/.test(item.id)) return null;
  if (item.kind === "task") return `/function/tasks/detail?id=${item.id}`;
  if (item.kind === "finding") return `/function/findings/detail?id=${item.id}`;
  if (item.kind === "conversation") return `/chat?c=${item.id}`;
  if (item.kind === "asset" && item.asset_type && isAssetTab(item.asset_type) && isAssetID(item.id)) {
    return `/function/assets?tab=${item.asset_type}&asset_id=${item.id}`;
  }
  return null;
}

// Labels come from user text and can themselves look like paths or URLs.
// Only a known record kind and a valid numeric identifier determine the link.
export function mentionHref({ kind, id }: { kind?: MentionKind; id: string }): string | null {
  if (!isAssetID(id) || !kind) return null;
  if (kind === "finding") return `/function/findings/detail?id=${id}`;
  if (kind === "company") return `/function/assets?tab=company&company_ref=${id}`;
  if (isAssetTab(kind)) return `/function/assets?tab=${kind}&asset_id=${id}`;
  return null;
}

export function searchPath(query: string, company: number | null) {
  const q = query.trim();
  const length = Array.from(q).length;
  if (length < 2 || length > 80) return null;
  const params = new URLSearchParams({ q });
  if (company !== null) {
    if (!Number.isSafeInteger(company) || company <= 0) return null;
    params.set("company", String(company));
  }
  return `/navigation/search?${params}`;
}

export function isSearchShortcut(event: KeyboardEvent) {
  return (
    !event.defaultPrevented &&
    !event.repeat &&
    !event.isComposing &&
    !event.altKey &&
    !event.shiftKey &&
    event.ctrlKey !== event.metaKey &&
    ["j", "k"].includes(event.key.toLowerCase())
  );
}
