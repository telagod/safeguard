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
  botId?: string;
  text: string;
  tools: LiveToolStep[];
  startedAt: number;
}

export interface OptimisticMessage {
  clientId: string;
  turnId?: string;
  text: string;
  refs?: unknown;
  createdAt: string;
}

export interface BotHandoffEvent {
  from_bot: string;
  from_title: string;
  to_bot: string;
  to_title: string;
  item_id?: string;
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
  "bot_handoff",
  "message",
] as const;

function upsertMessage(list: ChatMessage[], incoming: ChatMessage): ChatMessage[] {
  const idx = list.findIndex((m) => m.id === incoming.id);
  if (idx >= 0) {
    const next = [...list];
    next[idx] = incoming;
    return next;
  }
  if (list.length === 0 || incoming.id >= list[list.length - 1].id) {
    return [...list, incoming];
  }
  return [...list, incoming].sort((a, b) => a.id - b.id);
}

export function useChatStream(
  chatId: string | null,
  callbacks: {
    onItemUpdated: (item: AgentItem) => void;
    onBotHandoff?: (handoff: BotHandoffEvent) => void;
    onBotMessage?: (msg: ChatMessage) => void;
  },
) {
  const [messages, setMessages] = React.useState<ChatMessage[]>([]);
  const [optimistic, setOptimistic] = React.useState<OptimisticMessage[]>([]);
  const [drafts, setDrafts] = React.useState<Record<string, StreamingDraft>>({});
  const [loading, setLoading] = React.useState(Boolean(chatId));
  const [loadingEarlier, setLoadingEarlier] = React.useState(false);
  const [hasMore, setHasMore] = React.useState(false);
  const hasMoreRef = React.useRef(false);
  React.useEffect(() => {
    hasMoreRef.current = hasMore;
  }, [hasMore]);
  const [streamState, setStreamState] = React.useState<ChatStreamState>("connecting");
  const [streamError, setStreamError] = React.useState<string | null>(null);

  const callbacksRef = React.useRef(callbacks);
  callbacksRef.current = callbacks;

  const toolSeqRef = React.useRef(1);

  // Streamed deltas arrive token-by-token (~hundreds per turn). Accumulate them
  // per turn and flush once per animation frame so the growing Markdown is
  // re-parsed at most ~60/s instead of once per token.
  const deltaBufRef = React.useRef<Map<string, { botId: string; text: string }>>(new Map());
  const deltaFrameRef = React.useRef<number | null>(null);
  const flushDeltas = React.useCallback(() => {
    deltaFrameRef.current = null;
    const buf = deltaBufRef.current;
    if (buf.size === 0) return;
    const batch = new Map(buf);
    buf.clear();
    setDrafts((prev) => {
      const next = { ...prev };
      for (const [turnId, add] of batch) {
        const cur = next[turnId] ?? { turnId, botId: add.botId, text: "", tools: [], startedAt: Date.now() };
        next[turnId] = { ...cur, botId: cur.botId || add.botId, text: cur.text + add.text };
      }
      return next;
    });
  }, []);
  React.useEffect(
    () => () => {
      if (deltaFrameRef.current !== null) cancelAnimationFrame(deltaFrameRef.current);
      deltaFrameRef.current = null;
    },
    [],
  );
  // Note: flushDeltas references deltaBufRef so the cleanup above stays valid.

  const reqSeqRef = React.useRef(0);

  const loadHistory = React.useCallback(async (id: string, signal?: AbortSignal) => {
    const seq = ++reqSeqRef.current;
    const timeout = AbortSignal.timeout(12000);
    const combined =
      typeof AbortSignal.any === "function" ? AbortSignal.any([...(signal ? [signal] : []), timeout]) : timeout;
    try {
      // Load ONLY the latest 30 messages on entry (fast, small payload, newest shown immediately).
      const res = await api.chat(id, 0, 30, combined);
      if (seq !== reqSeqRef.current || signal?.aborted) return;
      setMessages(res.messages);
      setHasMore(Boolean(res.has_more) || res.messages.length >= 30);
      const serverUserTexts = new Set(res.messages.filter((m) => m.author === "operator").map((m) => m.text.trim()));
      setOptimistic((prev) =>
        prev.filter((o) => {
          const ageMs = Date.now() - Date.parse(o.createdAt);
          return ageMs < 15000 || !serverUserTexts.has(o.text.trim());
        }),
      );
      setStreamError(null);
      setLoading(false);
    } catch (err) {
      if (seq !== reqSeqRef.current || signal?.aborted) return;
      setStreamError((err as Error).message || t("加载聊天记录失败"));
      setLoading(false);
    }
  }, []);

  const loadEarlier = React.useCallback(async () => {
    const targetChat = chatIdRef.current;
    if (!targetChat || !hasMoreRef.current) return;
    const first = messagesRef.current[0];
    if (!first) return;
    setLoadingEarlier(true);
    try {
      const res = await api.chat(targetChat, 0, 30, undefined, first.id);
      if (chatIdRef.current !== targetChat) return;
      setMessages((prev) => {
        const seen = new Set(prev.map((m) => m.id));
        const merged = [...res.messages.filter((m) => !seen.has(m.id)), ...prev];
        return merged.sort((a, b) => a.id - b.id);
      });
      setHasMore(Boolean(res.has_more) || res.messages.length >= 30);
    } catch (err) {
      toast.error((err as Error).message);
    } finally {
      setLoadingEarlier(false);
    }
  }, []);

  const messagesRef = React.useRef<ChatMessage[]>(messages);
  messagesRef.current = messages;
  const chatIdRef = React.useRef<string | null>(chatId);
  chatIdRef.current = chatId;

  const addOptimisticUserMessage = React.useCallback((text: string, refs?: unknown): string => {
    const clientId = `opt-${Date.now()}-${Math.random().toString(16).slice(2, 6)}`;
    setOptimistic((prev) => [...prev, { clientId, text, refs, createdAt: new Date().toISOString() }]);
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
    setHasMore(false);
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
      const botId = typeof parsed.bot_id === "string" ? parsed.bot_id : undefined;

      if (evType === "ready") {
        setStreamState("live");
        return;
      }

      if (evType === "turn_start" && turnId) {
        setDrafts((prev) => {
          if (prev[turnId]) return prev;
          return {
            ...prev,
            [turnId]: { turnId, botId, text: "", tools: [], startedAt: Date.now() },
          };
        });
        return;
      }

      if (evType === "chat_delta" && turnId) {
        const delta = typeof parsed.delta === "string" ? parsed.delta : "";
        if (!delta) return;
        const pending = deltaBufRef.current.get(turnId);
        deltaBufRef.current.set(turnId, {
          botId: pending?.botId ?? botId ?? "",
          text: (pending?.text ?? "") + delta,
        });
        deltaFrameRef.current ??= requestAnimationFrame(flushDeltas);
        return;
      }

      if (evType === "chat_tool" && turnId) {
        const phase = typeof parsed.phase === "string" ? parsed.phase : "call";
        const name = typeof parsed.name === "string" ? parsed.name : "tool";
        const args = typeof parsed.arguments === "string" ? parsed.arguments : undefined;
        const preview = typeof parsed.preview === "string" ? parsed.preview : undefined;
        const isError = parsed.is_error === true;

        setDrafts((prev) => {
          const cur = prev[turnId] ?? { turnId, botId, text: "", tools: [], startedAt: Date.now() };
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
          return { ...prev, [turnId]: { ...cur, botId: cur.botId ?? botId, tools } };
        });
        return;
      }

      if (evType === "chat_message" && parsed.message && typeof parsed.message === "object") {
        const rawMsg = parsed.message as ChatMessage;
        const msg: ChatMessage = botId && !rawMsg.bot_id ? { ...rawMsg, bot_id: botId } : rawMsg;
        setMessages((prev) => upsertMessage(prev, msg));
        if (msg.author === "operator") {
          setOptimistic((prev) => {
            if (prev.length === 0) return prev;
            // Echo may arrive before POST /messages resolves (turnId not bound yet),
            // or after an item-update triggered history reload. Match by turnId first,
            // then fall back to matching text on the most recent pending bubble.
            if (msg.turn_id) {
              const filtered = prev.filter((o) => o.turnId !== msg.turn_id);
              if (filtered.length !== prev.length) return filtered;
            }
            for (let i = prev.length - 1; i >= 0; i--) {
              if (prev[i]?.text.trim() === msg.text.trim()) {
                return [...prev.slice(0, i), ...prev.slice(i + 1)];
              }
            }
            return prev;
          });
        } else {
          const clearId = turnId ? turnId : (msg.turn_id ?? "");
          if (clearId) {
            deltaBufRef.current.delete(clearId);
            setDrafts((prev) => {
              if (!prev[clearId]) return prev;
              const next = { ...prev };
              delete next[clearId];
              return next;
            });
          } else {
            // Non-turn message (e.g. group report or mail summary): clear drafts from this bot whose text already matches.
            setDrafts((prev) => {
              const next = { ...prev };
              let changed = false;
              for (const [k, d] of Object.entries(next)) {
                if (msg.bot_id && d.botId !== msg.bot_id) continue;
                const trimmedDraft = d.text.trim();
                if (trimmedDraft && msg.text.trim().startsWith(trimmedDraft.slice(0, 40))) {
                  deltaBufRef.current.delete(k);
                  delete next[k];
                  changed = true;
                }
              }
              return changed ? next : prev;
            });
          }
          callbacksRef.current.onBotMessage?.(msg);
        }
        return;
      }

      if (evType === "chat_error") {
        if (parsed.silent === true) {
          // Silent completion without a persisted message (e.g. NO_REPLY): just clear the streaming draft.
          if (turnId) {
            deltaBufRef.current.delete(turnId);
            setDrafts((prev) => {
              if (!prev[turnId]) return prev;
              const next = { ...prev };
              delete next[turnId];
              return next;
            });
          }
          return;
        }
        const errMsg = typeof parsed.error === "string" ? parsed.error : t("Chat turn failed");
        if (turnId) {
          deltaBufRef.current.delete(turnId);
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
        callbacksRef.current.onItemUpdated(item);
        if (item.status === "needs_you") {
          toast.info(t("Item #{num} needs attention: {title}", { num: item.number, title: item.title }));
        }
        return;
      }

      if (evType === "bot_handoff") {
        const handoff: BotHandoffEvent = {
          from_bot: typeof parsed.from_bot === "string" ? parsed.from_bot : "",
          from_title: typeof parsed.from_title === "string" ? parsed.from_title : t("Bot"),
          to_bot: typeof parsed.to_bot === "string" ? parsed.to_bot : "",
          to_title: typeof parsed.to_title === "string" ? parsed.to_title : t("Bot"),
          item_id: typeof parsed.item_id === "string" ? parsed.item_id : undefined,
        };
        toast.info(t("{from} handed off a task to {to}", { from: handoff.from_title, to: handoff.to_title }));
        callbacksRef.current.onBotHandoff?.(handoff);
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
  }, [chatId, loadHistory, flushDeltas]);

  const refreshHistory = React.useCallback(async () => {
    const id = chatIdRef.current;
    if (!id) return Promise.resolve();
    const last = messagesRef.current[messagesRef.current.length - 1];
    try {
      if (!last) {
        return loadHistory(id);
      }
      const res = await api.chat(id, last.id, 100, undefined);
      if (chatIdRef.current !== id) return;
      if (res.messages.length > 0) {
        setMessages((prev) => {
          const next = [...prev];
          for (const m of res.messages) next.push(m);
          const dedup = new Map<number, ChatMessage>();
          for (const m of next) dedup.set(m.id, m);
          return [...dedup.values()].sort((a, b) => a.id - b.id);
        });
      }
      setStreamError(null);
    } catch {
      // ignore incremental errors
    }
  }, [loadHistory]);

  const activeDrafts = React.useMemo(() => Object.values(drafts).sort((a, b) => a.startedAt - b.startedAt), [drafts]);

  return {
    messages,
    optimistic,
    activeDrafts,
    loading,
    hasMore,
    loadingEarlier,
    loadEarlier,
    streamState,
    streamError,
    clearError: () => setStreamError(null),
    addOptimisticUserMessage,
    bindOptimisticTurn,
    removeOptimistic,
    refreshHistory,
  };
}
