// One reader per resource and scope. Manual refresh, timer ticks and focus
// events share a read. Only a mutation invalidates an in-flight read.
export type Snapshot<T> = { value?: T; error?: Error; updatedAt?: number; refreshing: boolean };

// Fast recursive structural equality avoids allocating two full JSON strings on
// every polling tick while preserving stable object references for React memo.
function deepEqual(a: unknown, b: unknown, depth = 0): boolean {
  if (Object.is(a, b)) return true;
  if (depth > 8 || a === null || b === null || typeof a !== "object" || typeof b !== "object") return false;
  if (Array.isArray(a)) {
    if (!Array.isArray(b) || a.length !== b.length) return false;
    for (let i = 0; i < a.length; i++) {
      if (!deepEqual(a[i], b[i], depth + 1)) return false;
    }
    return true;
  }
  if (Array.isArray(b)) return false;
  const keysA = Object.keys(a as Record<string, unknown>);
  const keysB = Object.keys(b as Record<string, unknown>);
  if (keysA.length !== keysB.length) return false;
  for (let i = 0; i < keysA.length; i++) {
    const key = keysA[i];
    if (!Object.hasOwn(b, key)) return false;
    if (!deepEqual((a as Record<string, unknown>)[key], (b as Record<string, unknown>)[key], depth + 1)) return false;
  }
  return true;
}

export function snapshotReader<T>(
  read: (signal: AbortSignal) => Promise<T>,
  publish: (snapshot: Snapshot<T>) => void,
  timeoutMs = 15_000,
) {
  let state: Snapshot<T> = { refreshing: false };
  let active: { controller: AbortController; done: Promise<void> } | undefined;
  let disposed = false;
  const refresh = (invalidate = false): Promise<void> => {
    if (disposed) return Promise.resolve();
    if (active && !invalidate) return active.done;
    active?.controller.abort();
    const hadValue = state.value !== undefined;
    const controller = new AbortController();
    const { signal } = controller;
    const timer = setTimeout(() => controller.abort(new Error("Timeout")), timeoutMs);
    const cancelled = new Promise<never>((_, reject) => {
      signal.addEventListener("abort", () => reject(signal.reason), { once: true });
    });
    // Only surface the "refreshing" spinner on the first load (or an explicit
    // invalidate); a background poll returning identical data must not re-render
    // the whole page, so nothing is published before the read completes.
    if (!hadValue || invalidate) publish({ ...state, refreshing: true });
    const done = Promise.race([cancelled, Promise.resolve().then(() => read(signal))])
      .then((value) => {
        if (disposed || active?.controller !== controller) return;
        // Keep unchanged snapshots stable across clock updates without JSON.stringify churn.
        const same = state.value !== undefined && deepEqual(state.value, value);
        state = {
          value: same ? state.value : value,
          updatedAt: same ? state.updatedAt : Date.now(),
          refreshing: false,
        };
      })
      .catch((error) => {
        if (disposed || active?.controller !== controller) return;
        state = { ...state, error: error instanceof Error ? error : new Error(String(error)), refreshing: false };
      })
      .finally(() => {
        clearTimeout(timer);
        if (disposed || active?.controller !== controller) return;
        active = undefined;
        publish(state);
      });
    active = { controller, done };
    return done;
  };
  return {
    refresh,
    dispose() {
      disposed = true;
      active?.controller.abort();
    },
  };
}
