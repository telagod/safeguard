// A static export may append a slash. Match whole path segments and prefer
// the longest match (e.g. /runs/<id> stays under "runs").
export function activeLink<T extends { url: string }>(items: readonly T[], pathname: string): T | undefined {
  let path = pathname;
  try {
    path = decodeURIComponent(pathname);
  } catch {
    // A malformed escape should not prevent the rest of the sidebar rendering.
  }
  path = path.replace(/\/+$/, "") || "/";
  let match: T | undefined;
  for (const item of items) {
    if (path !== item.url && !path.startsWith(`${item.url}/`)) continue;
    if (!match || item.url.length > match.url.length) match = item;
  }
  return match;
}
