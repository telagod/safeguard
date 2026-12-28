"use client";

import * as React from "react";

import { toast } from "sonner";

import { t } from "@/i18n";
import { api, chatStreamUrl, streamToken, streamUnauthorized } from "@/lib/api";
import { SSEStream } from "@/lib/sse";
import type { AgentItem, ChatMessage } from "@/lib/types";

export interface LiveToolStep {
  id: string;
  name: string;
  arguments?: string;
  preview?: string;
  isError?: boolean;
  done: boolean;
}

export interface StreamingDraft {
  turnId: string;
  text: string;
  tools: LiveToolStep[];
  startedAt: number;
}

export interface OptimisticMessage {
  clientId: string;
  turnId?: string;
  text: string;
  createdAt: string;
}

export type ChatStreamState = "connecting" | "live" | "reconnecting";

const CHAT_SSE_EVENTS = [
  "ready",
  "chat_message",
  "chat_delta",
  "chat_tool",
  "turn_start",
  "chat_error",
  "item_updated",
  "message",
] as const;

function upsertMessage(list: ChatMessage[], incoming: ChatMessage): ChatMessage[] {
  const idx = list.findIndex((m) => m.id === incoming.id);
  if (idx >= 0) {
    const next = [...list];
    next[idx] = incoming;
    return next;
  }
  return [...list, incoming].sort((a, b) => a.id - b.id);
}

export function useChatStream(chatId: string | null, onItemUpdated: (item: AgentItem) => void) {
  const [messages, setMessages] = React.useState<ChatMessage[]>([]);
  const [optimistic, setOptimistic] = React.useState<OptimisticMessage[]>([]);
  const [drafts, setDrafts] = React.useState<Record<string, StreamingDraft>>({});
  const [loading, setLoading] = React.useState(Boolean(chatId));
  const [streamState, setStreamState] = React.useState<ChatStreamState>("connecting");
  const [streamError, setStreamError] = React.useState<string | null>(null);

  const onItemUpdatedRef = React.useRef(onItemUpdated);
  onItemUpdatedRef.current = onItemUpdated;

  const toolSeqRef = React.useRef(1);

  const loadHistory = React.useCallback(async (id: string, signal?: AbortSignal) => {
    try {
      const res = await api.chat(id, 0, 100, signal);
      if (signal?.aborted) return;
      setMessages(res.messages);
      setStreamError(null);
    } catch (err) {
      if (signal?.aborted) return;
      setStreamError((err as Error).message);
    } finally {
      if (!signal?.aborted) setLoading(false);
    }
  }, []);

  const addOptimisticUserMessage = React.useCallback((text: string): string => {
    const clientId = `opt-${Date.now()}-${Math.random().toString(16).slice(2, 6)}`;
    setOptimistic((prev) => [...prev, { clientId, text, createdAt: new Date().toISOString() }]);
    return clientId;
  }, []);

  const bindOptimisticTurn = React.useCallback((clientId: string, turnId: string) => {
    setOptimistic((prev) => prev.map((m) => (m.clientId === clientId ? { ...m, turnId } : m)));
  }, []);

  const removeOptimistic = React.useCallback((clientId: string) => {
    setOptimistic((prev) => prev.filter((m) => m.clientId !== clientId));
  }, []);

  React.useEffect(() => {
    setMessages([]);
    setOptimistic([]);
    setDrafts({});
    setStreamError(null);

    if (!chatId) {
      setLoading(false);
      setStreamState("reconnecting");
      return;
    }

    setLoading(true);
    setStreamState("connecting");

    const ac = new AbortController();
    void loadHistory(chatId, ac.signal);

    const stream = new SSEStream(chatStreamUrl(chatId), streamToken, streamUnauthorized);

    stream.onopen = () => {
      setStreamState("live");
    };

    stream.onerror = () => {
      setStreamState("reconnecting");
    };

    const handlePayload = (ev: Event) => {
      const me = ev as MessageEvent;
      if (!me.data) return;
      let parsed: Record<string, unknown>;
      try {
        parsed = JSON.parse(String(me.data)) as Record<string, unknown>;
      } catch {
        return;
      }

      const evType = typeof parsed.type === "string" ? parsed.type : me.type;
      const turnId = typeof parsed.turn_id === "string" ? parsed.turn_id : "";

      if (evType === "ready") {
        setStreamState("live");
        return;
      }

      if (evType === "turn_start" && turnId) {
        setDrafts((prev) => {
          if (prev[turnId]) return prev;
          return {
            ...prev,
            [turnId]: { turnId, text: "", tools: [], startedAt: Date.now() },
          };
        });
        return;
      }

      if (evType === "chat_delta" && turnId) {
        const delta = typeof parsed.delta === "string" ? parsed.delta : "";
        if (!delta) return;
        setDrafts((prev) => {
          const cur = prev[turnId] ?? { turnId, text: "", tools: [], startedAt: Date.now() };
          return {
            ...prev,
            [turnId]: { ...cur, text: cur.text + delta },
          };
        });
        return;
      }

      if (evType === "chat_tool" && turnId) {
        const phase = typeof parsed.phase === "string" ? parsed.phase : "call";
        const name = typeof parsed.name === "string" ? parsed.name : "tool";
        const args = typeof parsed.arguments === "string" ? parsed.arguments : undefined;
        const preview = typeof parsed.preview === "string" ? parsed.preview : undefined;
        const isError = parsed.is_error === true;

        setDrafts((prev) => {
          const cur = prev[turnId] ?? { turnId, text: "", tools: [], startedAt: Date.now() };
          const tools = [...cur.tools];
          if (phase === "result") {
            let matched = false;
            for (let i = tools.length - 1; i >= 0; i--) {
              const step = tools[i];
              if (step && step.name === name && !step.done) {
                tools[i] = { ...step, preview, isError, done: true };
                matched = true;
                break;
              }
            }
            if (!matched) {
              tools.push({
                id: `tool-${toolSeqRef.current++}`,
                name,
                preview,
                isError,
                done: true,
              });
            }
          } else {
            tools.push({
              id: `tool-${toolSeqRef.current++}`,
              name,
              arguments: args,
              done: false,
            });
          }
          return { ...prev, [turnId]: { ...cur, tools } };
        });
        return;
      }

      if (evType === "chat_message" && parsed.message && typeof parsed.message === "object") {
        const msg = parsed.message as ChatMessage;
        setMessages((prev) => upsertMessage(prev, msg));
        if (msg.author === "operator") {
          setOptimistic((prev) => {
            if (msg.turn_id) {
              const filtered = prev.filter((o) => o.turnId !== msg.turn_id);
              if (filtered.length !== prev.length) return filtered;
            }
            const idx = prev.findIndex((o) => o.text.trim() === msg.text.trim());
            if (idx >= 0) return [...prev.slice(0, idx), ...prev.slice(idx + 1)];
            return prev;
          });
        }
        if (msg.author === "chat") {
          const clearId = turnId ? turnId : (msg.turn_id ?? "");
          if (clearId) {
            setDrafts((prev) => {
              if (!prev[clearId]) return prev;
              const next = { ...prev };
              delete next[clearId];
              return next;
            });
          }
        }
        return;
      }

      if (evType === "chat_error") {
        const errMsg = typeof parsed.error === "string" ? parsed.error : t("Chat turn failed");
        if (turnId) {
          setDrafts((prev) => {
            if (!prev[turnId]) return prev;
            const next = { ...prev };
            delete next[turnId];
            return next;
          });
        }
        setStreamError(errMsg);
        toast.error(errMsg);
        return;
      }

      if (evType === "item_updated" && parsed.item && typeof parsed.item === "object") {
        const item = parsed.item as AgentItem;
        onItemUpdatedRef.current(item);
        if (item.status === "needs_you") {
          toast.info(t("Approval needed: #{num} {title}", { num: item.number, title: item.title }));
        }
      }
    };

    for (const evtName of CHAT_SSE_EVENTS) {
      stream.addEventListener(evtName, handlePayload);
    }

    return () => {
      ac.abort();
      for (const evtName of CHAT_SSE_EVENTS) {
        stream.removeEventListener(evtName, handlePayload);
      }
      stream.close();
    };
  }, [chatId, loadHistory]);

  const refreshHistory = React.useCallback(() => {
    if (!chatId) return Promise.resolve();
    return loadHistory(chatId);
  }, [chatId, loadHistory]);

  const activeDrafts = React.useMemo(() => Object.values(drafts).sort((a, b) => a.startedAt - b.startedAt), [drafts]);

  return {
    messages,
    optimistic,
    activeDrafts,
    loading,
    streamState,
    streamError,
    clearError: () => setStreamError(null),
    addOptimisticUserMessage,
    bindOptimisticTurn,
    removeOptimistic,
    refreshHistory,
  };
}
