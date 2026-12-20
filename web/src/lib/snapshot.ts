// One reader per resource and scope. Manual refresh, timer ticks and focus
// events share a read. Only a mutation invalidates an in-flight read.
export type Snapshot<T> = { value?: T; error?: Error; updatedAt?: number; refreshing: boolean };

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
    const controller = new AbortController();
    const { signal } = controller;
    const timer = setTimeout(() => controller.abort(new Error("Timeout")), timeoutMs);
    const cancelled = new Promise<never>((_, reject) => {
      signal.addEventListener("abort", () => reject(signal.reason), { once: true });
    });
    const done = Promise.race([cancelled, Promise.resolve().then(() => read(signal))])
      .then((value) => {
        if (disposed || active?.controller !== controller) return;
        // Keep unchanged arrays stable across clock updates.
        const same = state.value !== undefined && JSON.stringify(state.value) === JSON.stringify(value);
        state = { value: same ? state.value : value, updatedAt: Date.now(), refreshing: false };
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
    publish({ ...state, refreshing: true });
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
