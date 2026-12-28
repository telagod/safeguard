"use client";

import * as React from "react";

import { api, sseUrl, streamToken, streamUnauthorized } from "@/lib/api";
import { setVisibleInterval } from "@/lib/polling";
import { SSEStream } from "@/lib/sse";
import type { RunEvent } from "@/lib/types";

export type StreamConnectionMode = "connecting" | "sse" | "polling";

function mergeEvents(existing: RunEvent[], incoming: RunEvent[]): RunEvent[] {
  if (incoming.length === 0) return existing;
  const map = new Map<number, RunEvent>();
  for (const e of existing) map.set(e.seq, e);
  let changed = false;
  for (const e of incoming) {
    if (!map.has(e.seq)) {
      map.set(e.seq, e);
      changed = true;
    }
  }
  if (!changed) return existing;
  return [...map.values()].sort((a, b) => a.seq - b.seq);
}

/**
 * Subscribe to live run events over authenticated SSE (SSEStream) with automatic
 * REST catch-up (`api.runEvents`) so reconnects never lose events and duplicates are filtered by seq.
 */
export function useRunEvents(runId: string | null, isActive: boolean) {
  const [events, setEvents] = React.useState<RunEvent[]>([]);
  const [mode, setMode] = React.useState<StreamConnectionMode>("connecting");
  const [loading, setLoading] = React.useState(Boolean(runId));
  const [error, setError] = React.useState<string | null>(null);
  const lastSeqRef = React.useRef(0);
  const modeRef = React.useRef<StreamConnectionMode>("connecting");

  const updateMode = React.useCallback((next: StreamConnectionMode) => {
    modeRef.current = next;
    setMode(next);
  }, []);

  const appendEvents = React.useCallback((incoming: RunEvent[]) => {
    if (incoming.length === 0) return;
    let maxSeq = lastSeqRef.current;
    for (const ev of incoming) {
      if (ev.seq > maxSeq) maxSeq = ev.seq;
    }
    lastSeqRef.current = maxSeq;
    setEvents((prev) => mergeEvents(prev, incoming));
  }, []);

  const catchUp = React.useCallback(
    async (id: string, signal?: AbortSignal) => {
      try {
        const res = await api.runEvents(id, lastSeqRef.current, signal);
        appendEvents(res.items);
        setError(null);
      } catch (err) {
        if (signal?.aborted) return;
        setError((err as Error).message);
      } finally {
        if (!signal?.aborted) setLoading(false);
      }
    },
    [appendEvents],
  );

  React.useEffect(() => {
    setEvents([]);
    lastSeqRef.current = 0;
    setError(null);

    if (!runId) {
      setLoading(false);
      updateMode("polling");
      return;
    }

    setLoading(true);
    updateMode("connecting");

    const ac = new AbortController();
    let stream: SSEStream | null = null;

    // Initial REST load followed by SSE stream (and fallback polling).
    void (async () => {
      await catchUp(runId, ac.signal);
      if (ac.signal.aborted) return;

      const s = new SSEStream(sseUrl(runId, lastSeqRef.current), streamToken, streamUnauthorized);
      stream = s;

      s.onopen = () => {
        updateMode("sse");
        setError(null);
        // Catch up any events emitted during reconnect gap.
        void catchUp(runId, ac.signal);
      };

      s.onmessage = (ev: MessageEvent) => {
        try {
          const parsed = JSON.parse(String(ev.data)) as Partial<RunEvent> | null;
          if (parsed && typeof parsed.seq === "number") {
            appendEvents([parsed as RunEvent]);
          }
        } catch {
          // Ignore malformed keepalive frames.
        }
      };

      s.onerror = () => {
        updateMode("polling");
      };
    })();

    const stopPoll = setVisibleInterval(() => {
      // Poll via REST as fallback when SSE is not open, or while active to guarantee zero drops.
      if (modeRef.current !== "sse" || isActive) {
        return catchUp(runId, ac.signal);
      }
      return undefined;
    }, 5_000);

    return () => {
      ac.abort();
      stopPoll();
      stream?.close();
    };
  }, [runId, isActive, catchUp, appendEvents, updateMode]);

  const refresh = React.useCallback(() => {
    if (!runId) return Promise.resolve();
    return catchUp(runId);
  }, [runId, catchUp]);

  return { events, mode, loading, error, refresh };
}
