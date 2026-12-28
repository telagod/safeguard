"use client";

import { useCallback, useEffect, useRef, useState } from "react";

import { t } from "@/i18n";
import { formatShortDateTime } from "@/lib/format";
import { setVisibleInterval } from "@/lib/polling";
import { type Snapshot, snapshotReader } from "@/lib/snapshot";

// Scope must include every input to the query, including the page and filters.
// A new scope hides the old result during render, before effect cleanup.
// A null scope disables reads, polling, and focus listeners.
export function useSnapshot<T>(scope: string | null, read: (signal: AbortSignal) => Promise<T>, interval = 5000) {
  const [result, setResult] = useState<{ scope: string; snapshot: Snapshot<T> }>();
  const reader = useRef<ReturnType<typeof snapshotReader<T>> | null>(null);
  const refresh = useCallback((invalidate = false) => reader.current?.refresh(invalidate) ?? Promise.resolve(), []);
  // biome-ignore lint/correctness/useExhaustiveDependencies: scope captures all inputs to read.
  useEffect(() => {
    if (scope === null) return;
    const current = snapshotReader(read, (snapshot) => setResult({ scope, snapshot }));
    reader.current = current;
    const poll = () => current.refresh();
    void poll();
    const stop = interval > 0 ? setVisibleInterval(poll, interval) : undefined;
    if (interval > 0) window.addEventListener("focus", poll);
    return () => {
      current.dispose();
      reader.current = null;
      stop?.();
      window.removeEventListener("focus", poll);
    };
  }, [scope, interval]);
  const snapshot: Snapshot<T> = result?.scope === scope ? result.snapshot : { refreshing: scope !== null };
  return { ...snapshot, refresh };
}

export function snapshotLabel({ error, updatedAt }: Snapshot<unknown>) {
  if (!updatedAt) return error ? t("Unavailable") : t("Loading…");
  const time = formatShortDateTime(new Date(updatedAt).toISOString());
  return error ? t("Refresh failed · last updated {time}", { time }) : t("Updated {time}", { time });
}
