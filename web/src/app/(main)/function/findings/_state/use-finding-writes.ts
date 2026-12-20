"use client";

import { useCallback, useRef, useState } from "react";

// A bulk submission and a row control can target the same finding. Claim
// all IDs together before starting a request, regardless of the current page.
export function reserveFindings(active: Set<string>, ids: readonly string[]) {
  if (!ids.length || ids.some((id) => active.has(id))) return false;
  for (const id of ids) active.add(id);
  return true;
}

export function useFindingWrites() {
  const active = useRef(new Set<string>());
  const [pendingIds, setPendingIds] = useState<ReadonlySet<string>>(() => new Set<string>());
  const beginWrite = useCallback((ids: readonly string[]) => {
    const pending = active.current;
    if (!reserveFindings(pending, ids)) return;
    setPendingIds(new Set(pending));
    return () => {
      for (const id of ids) pending.delete(id);
      setPendingIds(new Set(pending));
    };
  }, []);
  return { pendingIds, beginWrite };
}
