"use client";

import * as React from "react";

import Link from "next/link";

import {
  ArrowDownIcon,
  BrainIcon,
  CheckCircle2Icon,
  ChevronRightIcon,
  CircleAlertIcon,
  ExternalLinkIcon,
  Loader2Icon,
  WrenchIcon,
} from "lucide-react";

import { AttachmentBubble } from "@/components/chat/attachment-bubble";
import { botAvatarClass, botAvatarEmoji } from "@/components/chat/bot-meta";
import type { LiveToolStep, OptimisticMessage, StreamingDraft } from "@/components/chat/use-chat-stream";
import { Markdown } from "@/components/markdown";
import { Collapsible, CollapsibleContent, CollapsibleTrigger } from "@/components/ui/collapsible";
import { Skeleton } from "@/components/ui/skeleton";
import { t } from "@/i18n";
import type { AgentItem, AttachmentRef, BotInfo, ChatMessage, ChatToolCall } from "@/lib/types";
import { cn } from "@/lib/utils";

function parseToolCalls(raw: unknown): ChatToolCall[] {
  if (!Array.isArray(raw)) return [];
  const out: ChatToolCall[] = [];
  for (const item of raw) {
    if (item && typeof item === "object" && "name" in item && typeof item.name === "string") {
      out.push({
        name: item.name,
        arguments: "arguments" in item && typeof item.arguments === "string" ? item.arguments : undefined,
      });
    }
  }
  return out;
}

export function extractItemNumbers(text: string): number[] {
  const nums = new Set<number>();
  for (const m of text.matchAll(/(?:Item|事项|任务)\s*#(\d{1,5})\b/gi)) {
    if (m[1]) nums.add(Number(m[1]));
  }
  for (const m of text.matchAll(/(?:^|[\s(（[【,，。:：;；])#(\d{1,5})(?![0-9a-fA-F])/g)) {
    if (m[1]) nums.add(Number(m[1]));
  }
  return [...nums].slice(0, 5);
}

function extractRunIds(text: string): string[] {
  const matches = text.match(/\br(?:\d{12}[0-9a-f]{12}|[_-][a-zA-Z0-9_-]{4,})\b/g);
  if (!matches) return [];
  return [...new Set(matches)].slice(0, 4);
}

function formatDuration(seconds: number): string {
  const s = Math.max(1, Math.round(seconds));
  if (s < 60) return t("{s} sec", { s });
  const m = Math.floor(s / 60);
  return t("{m} min {s} sec", { m, s: s % 60 });
}

function prettyToolName(name: string): string {
  return name
    .replace(/^functions\./, "")
    .replace(/_/g, " ")
    .trim();
}

interface TurnGroup {
  key: string;
  botId?: string;
  author: string;
  createdAt: string;
  texts: { id: number; text: string }[];
  calls: ChatToolCall[];
  runIds: string[];
  itemNumbers: number[];
  startedAt?: string;
  endedAt?: string;
}

type FeedEntry = ChatMessage | TurnGroup;

function isTurnGroup(x: FeedEntry): x is TurnGroup {
  return "texts" in x;
}

function groupAssistantMessages(messages: ChatMessage[]): FeedEntry[] {
  const out: FeedEntry[] = [];
  for (const msg of messages) {
    if (msg.author === "operator" || msg.role === "user") {
      out.push(msg);
      continue;
    }
    const prev = out[out.length - 1];
    if (
      prev &&
      isTurnGroup(prev) &&
      prev.author === msg.author &&
      prev.botId === msg.bot_id &&
      Math.abs(Date.parse(msg.created_at) - Date.parse(prev.endedAt ?? prev.createdAt)) < 5 * 60 * 1000
    ) {
      prev.texts.push({ id: msg.id, text: msg.text });
      prev.calls.push(...parseToolCalls(msg.tool_calls));
      for (const r of extractRunIds(msg.text)) {
        if (!prev.runIds.includes(r)) prev.runIds.push(r);
      }
      for (const n of extractItemNumbers(msg.text)) {
        if (!prev.itemNumbers.includes(n)) prev.itemNumbers.push(n);
      }
      prev.endedAt = msg.created_at;
    } else {
      out.push({
        key: `turn-${msg.id}`,
        botId: msg.bot_id,
        author: msg.author,
        createdAt: msg.created_at,
        endedAt: msg.created_at,
        texts: [{ id: msg.id, text: msg.text }],
        calls: parseToolCalls(msg.tool_calls),
        runIds: extractRunIds(msg.text),
        itemNumbers: extractItemNumbers(msg.text),
      });
    }
  }
  return out;
}

function resolveSenderBot(
  botId: string | undefined,
  author: string,
  botLookup: Map<string, BotInfo>,
  activeBot: BotInfo | null,
  chiefBot: BotInfo | null,
): BotInfo | { title: string; roleTemplate: string; role_template: string } {
  if (botId) {
    const found = botLookup.get(botId);
    if (found) return found;
  }
  if (author === "supervisor" && chiefBot) return chiefBot;
  if (activeBot) return activeBot;
  return { title: t("Bot"), roleTemplate: "custom", role_template: "custom" };
}

function BotAvatar({ roleTemplate, size = "md" }: { roleTemplate: string; size?: "sm" | "md" | "lg" }) {
  return (
    <div
      className={cn(
        "flex shrink-0 items-center justify-center rounded-full select-none",
        botAvatarClass(roleTemplate),
        size === "sm" && "size-6 text-sm",
        size === "md" && "size-7 text-base",
        size === "lg" && "size-16 text-3xl",
      )}
      aria-hidden="true"
    >
      {botAvatarEmoji(roleTemplate)}
    </div>
  );
}

function ToolSummaryRow({ calls }: { calls: ChatToolCall[] }) {
  const [open, setOpen] = React.useState(false);
  if (calls.length === 0) return null;

  const counts = new Map<string, number>();
  for (const c of calls) {
    counts.set(c.name, (counts.get(c.name) ?? 0) + 1);
  }
  const summaryNames = [...counts.entries()]
    .slice(0, 3)
    .map(([n, c]) => (c > 1 ? `${prettyToolName(n)} ×${c}` : prettyToolName(n)))
    .join("、");

  return (
    <Collapsible open={open} onOpenChange={setOpen}>
      <CollapsibleTrigger asChild>
        <button
          type="button"
          className="text-muted-foreground hover:text-foreground inline-flex max-w-full items-center gap-1.5 rounded-md py-0.5 text-left text-xs transition-colors"
        >
          <WrenchIcon className="size-3.5 shrink-0" aria-hidden="true" />
          <span className="truncate">
            {t("Ran {count} tools", { count: calls.length })} · {summaryNames}
          </span>
          <ChevronRightIcon
            className={cn("size-3 shrink-0 transition-transform", open && "rotate-90")}
            aria-hidden="true"
          />
        </button>
      </CollapsibleTrigger>
      <CollapsibleContent className="mt-2 ml-1 space-y-1.5 border-l pl-3">
        {calls.map((c) => (
          <div key={`${c.name}-${c.arguments ?? ""}`} className="text-xs">
            <div className="font-mono font-medium">{c.name}</div>
            {c.arguments && (
              <pre className="text-muted-foreground mt-0.5 max-h-24 overflow-auto font-mono text-[11px] break-all whitespace-pre-wrap">
                {c.arguments}
              </pre>
            )}
          </div>
        ))}
      </CollapsibleContent>
    </Collapsible>
  );
}

function LiveDraftBlock({
  draft,
  bot,
}: {
  draft: StreamingDraft;
  bot: BotInfo | { title: string; role_template: string };
}) {
  const [open, setOpen] = React.useState(false);
  const [elapsed, setElapsed] = React.useState(() => (Date.now() - draft.startedAt) / 1000);
  React.useEffect(() => {
    const id = setInterval(() => setElapsed((Date.now() - draft.startedAt) / 1000), 1000);
    return () => clearInterval(id);
  }, [draft.startedAt]);

  const runningCount = draft.tools.filter((x) => !x.done).length;

  return (
    <div className="space-y-2.5">
      <div className="flex items-center gap-2.5">
        <BotAvatar roleTemplate={bot.role_template} size="sm" />
        <span className="text-muted-foreground text-xs font-medium">
          {t("Working for {duration}", { duration: formatDuration(elapsed) })}
        </span>
      </div>

      {draft.tools.length > 0 && (
        <Collapsible open={open} onOpenChange={setOpen}>
          <CollapsibleTrigger asChild>
            <button
              type="button"
              className="text-muted-foreground hover:text-foreground inline-flex items-center gap-1.5 py-0.5 text-xs transition-colors"
            >
              {runningCount > 0 ? (
                <Loader2Icon className="text-primary size-3.5 animate-spin" />
              ) : (
                <CheckCircle2Icon className="size-3.5 text-emerald-500" />
              )}
              <span>
                {runningCount > 0
                  ? t("Running {count} tools", { count: draft.tools.length })
                  : t("Ran {count} tools", { count: draft.tools.length })}
              </span>
              <ChevronRightIcon className={cn("size-3 transition-transform", open && "rotate-90")} />
            </button>
          </CollapsibleTrigger>
          <CollapsibleContent className="mt-2 space-y-1.5 border-l pl-3">
            {draft.tools.map((step: LiveToolStep) => (
              <div key={step.id} className="text-xs">
                <div className="flex items-center gap-1.5 font-mono">
                  {!step.done && <Loader2Icon className="text-primary size-3 animate-spin" />}
                  {step.done && !step.isError && <CheckCircle2Icon className="size-3 text-emerald-500" />}
                  {step.done && step.isError && <CircleAlertIcon className="size-3 text-red-500" />}
                  <span>{step.name}</span>
                </div>
                {step.preview && (
                  <pre className="text-muted-foreground mt-0.5 max-h-24 overflow-auto font-mono text-[11px] break-all whitespace-pre-wrap">
                    {step.preview}
                  </pre>
                )}
              </div>
            ))}
          </CollapsibleContent>
        </Collapsible>
      )}

      {draft.text ? (
        <div className="text-[15px] leading-7">
          <Markdown text={draft.text} />
          <span className="bg-foreground/70 ml-0.5 inline-block h-4 w-1.5 animate-pulse rounded-xs align-middle" />
        </div>
      ) : (
        <div className="text-muted-foreground flex items-center gap-2 text-sm">
          <BrainIcon className="size-3.5 animate-pulse" />
          <span>{t("Thinking…")}</span>
        </div>
      )}
    </div>
  );
}

function suggestionPrompts(roleTemplate: string): string[] {
  switch (roleTemplate) {
    case "chief":
      return [
        t("Map the attack surface of example.com and check for vulnerabilities"),
        t("Summarize all verified findings sorted by severity"),
        t("Check what every Bot is working on right now and any blockers"),
      ];
    case "recon":
      return [
        t("Discover subdomains, open ports and web fingerprints for example.com"),
        t("List the top 20 highest-value entries from discovered assets"),
      ];
    case "vuln":
      return [
        t("Verify suspected high-severity vulnerabilities and provide reproducible evidence"),
        t("Search recorded HTTP traffic for unauthenticated endpoints"),
      ];
    case "intel":
      return [
        t("Collect exposure intel and leaked credential leads for target assets"),
        t("Look up recent public vulnerability intel for relevant frameworks"),
      ];
    case "report":
      return [
        t("Write a structured Chinese Markdown report of verified findings"),
        t("Review the latest run for false positives and summarize lessons"),
      ];
    default:
      return [t("Push our current goal forward and report back when done")];
  }
}

export function MessageFeed({
  messages,
  optimistic,
  drafts,
  loading,
  bots,
  activeBot,
  emptyTitle,
  onPickSuggestion,
  itemsByNumber,
  onOpenItem,
  hasMore,
  loadingEarlier,
  onLoadEarlier,
}: {
  messages: ChatMessage[];
  optimistic: OptimisticMessage[];
  drafts: StreamingDraft[];
  loading: boolean;
  bots: BotInfo[];
  activeBot: BotInfo | null;
  emptyTitle?: string;
  onPickSuggestion?: (text: string) => void;
  itemsByNumber?: Map<number, AgentItem>;
  onOpenItem?: (item: AgentItem) => void;
  hasMore?: boolean;
  loadingEarlier?: boolean;
  onLoadEarlier?: () => void;
}) {
  const bottomRef = React.useRef<HTMLDivElement | null>(null);
  const scrollContainerRef = React.useRef<HTMLDivElement | null>(null);
  const userRowRefs = React.useRef<Map<string, HTMLDivElement>>(new Map());
  const [showJumpLatest, setShowJumpLatest] = React.useState(false);
  const [activeRailKey, setActiveRailKey] = React.useState<string | null>(null);

  const firstMsgId = messages[0]?.id ?? null;
  const lastMsgId = messages[messages.length - 1]?.id ?? null;
  const prevScrollMetaRef = React.useRef<{
    firstId: number | null;
    lastId: number | null;
    optCount: number;
    draftCount: number;
    scrollHeight: number;
  }>({ firstId: null, lastId: null, optCount: 0, draftCount: 0, scrollHeight: 0 });
  const streamKey = drafts.map((d) => `${d.turnId}:${d.text.length}:${d.tools.length}`).join(",");

  const botLookup = React.useMemo(() => {
    const map = new Map<string, BotInfo>();
    for (const b of bots) {
      map.set(b.id, b);
      map.set(b.name, b);
    }
    return map;
  }, [bots]);

  const chiefBot = React.useMemo(() => bots.find((b) => b.is_chief) ?? null, [bots]);

  const items = React.useMemo(() => groupAssistantMessages(messages), [messages]);
  const userRows = React.useMemo(
    () =>
      items
        .map((item, idx) => (!isTurnGroup(item) ? { key: `m-${item.id}`, text: item.text, idx } : null))
        .filter((x): x is { key: string; text: string; idx: number } => x !== null),
    [items],
  );

  React.useLayoutEffect(() => {
    const el = scrollContainerRef.current;
    const prev = prevScrollMetaRef.current;
    if (!el) return;

    const prepended =
      prev.firstId !== null &&
      firstMsgId !== null &&
      firstMsgId < prev.firstId &&
      lastMsgId === prev.lastId;

    if (prepended) {
      const delta = el.scrollHeight - prev.scrollHeight;
      if (delta > 0) {
        el.scrollTop += delta;
      }
    } else {
      const isInitial = prev.lastId === null && (lastMsgId !== null || optimistic.length > 0 || drafts.length > 0);
      const tailGrew =
        lastMsgId !== prev.lastId ||
        optimistic.length > prev.optCount ||
        drafts.length > prev.draftCount;
      const distFromBottom = prev.scrollHeight - el.scrollTop - el.clientHeight;
      const wasNearBottom = distFromBottom < 260;

      if (isInitial) {
        el.scrollTop = el.scrollHeight;
      } else if (tailGrew && (wasNearBottom || optimistic.length > prev.optCount)) {
        el.scrollTo({ top: el.scrollHeight, behavior: "smooth" });
      }
    }

    prevScrollMetaRef.current = {
      firstId: firstMsgId,
      lastId: lastMsgId,
      optCount: optimistic.length,
      draftCount: drafts.length,
      scrollHeight: el.scrollHeight,
    };
  }, [firstMsgId, lastMsgId, messages.length, optimistic.length, drafts.length]);

  React.useEffect(() => {
    if (loading && scrollContainerRef.current) {
      scrollContainerRef.current.scrollTop = 0;
      setShowJumpLatest(false);
    }
  }, [loading]);

  React.useEffect(() => {
    if (!streamKey) return;
    const target = scrollContainerRef.current;
    if (!target) return;
    if (target.scrollHeight - target.scrollTop - target.clientHeight < 220) {
      target.scrollTop = target.scrollHeight;
    }
  }, [streamKey]);

  function handleScroll() {
    const el = scrollContainerRef.current;
    if (!el) return;
    const dist = el.scrollHeight - el.scrollTop - el.clientHeight;
    setShowJumpLatest(dist > 360);
  }

  function jumpToUserRow(key: string) {
    setActiveRailKey(key);
    const row = userRowRefs.current.get(key);
    const container = scrollContainerRef.current;
    if (row && container) {
      container.scrollTo({ top: row.offsetTop - 20, behavior: "smooth" });
    }
  }

  if (loading && messages.length === 0) {
    return (
      <div className="mx-auto w-full max-w-3xl space-y-6 p-6">
        <Skeleton className="ml-auto h-12 w-1/2 rounded-2xl" />
        <Skeleton className="h-24 w-4/5 rounded-xl" />
        <Skeleton className="ml-auto h-10 w-2/5 rounded-2xl" />
      </div>
    );
  }

  const isEmpty = messages.length === 0 && optimistic.length === 0 && drafts.length === 0;

  return (
    <div className="relative flex min-h-0 min-w-0 flex-1 flex-col overflow-hidden">
      <div
        ref={scrollContainerRef}
        onScroll={handleScroll}
        className="flex min-h-0 min-w-0 flex-1 flex-col overflow-y-auto"
      >
        {isEmpty ? (
          <div className="mx-auto flex w-full max-w-2xl flex-1 flex-col items-center justify-center px-6 py-10 text-center">
            <BotAvatar roleTemplate={activeBot?.role_template ?? "custom"} size="lg" />
            <h2 className="mt-4 text-lg font-semibold">
              {emptyTitle ?? (activeBot ? activeBot.title : t("Start a conversation"))}
            </h2>
            <p className="text-muted-foreground mt-1.5 max-w-md text-sm leading-relaxed">{emptyBotIntro(activeBot)}</p>
            {onPickSuggestion && (
              <div className="mt-6 flex w-full max-w-lg flex-col gap-2">
                {suggestionPrompts(activeBot?.role_template ?? "custom").map((prompt) => (
                  <button
                    key={prompt}
                    type="button"
                    onClick={() => onPickSuggestion(prompt)}
                    className="bg-muted/40 hover:bg-muted/80 text-foreground/85 rounded-xl border border-transparent px-4 py-2.5 text-left text-xs leading-relaxed transition-colors"
                  >
                    {prompt}
                  </button>
                ))}
              </div>
            )}
          </div>
        ) : (
          <div className="mx-auto w-full max-w-3xl flex-1 space-y-7 px-4 py-6 pr-6 sm:px-8 sm:pr-10">
            {(hasMore || messages.length > 0) && onLoadEarlier && (
              <div className="flex justify-center pb-1">
                {hasMore ? (
                  <button
                    type="button"
                    disabled={loadingEarlier}
                    onClick={onLoadEarlier}
                    className="bg-muted/60 hover:bg-muted text-muted-foreground hover:text-foreground inline-flex items-center gap-1.5 rounded-full px-3.5 py-1.5 text-xs transition-colors disabled:opacity-60"
                  >
                    {loadingEarlier && <Loader2Icon className="size-3 animate-spin" />}
                    {loadingEarlier ? t("加载更早的消息中…") : t("加载更早的消息")}
                  </button>
                ) : (
                  <span className="text-muted-foreground/60 text-[11px]">{t("已显示全部消息记录")}</span>
                )}
              </div>
            )}
            {items.map((item) => {
              if (!isTurnGroup(item)) {
                const rowKey = `m-${item.id}`;
                const meta = parseMsgMeta(item.refs);
                const atts = meta.attachments ?? [];
                const runRefs = meta.runs ?? [];
                return (
                  <div
                    key={item.id}
                    data-user-row={rowKey}
                    ref={(el) => {
                      if (el) userRowRefs.current.set(rowKey, el);
                    }}
                    className="flex flex-col items-end"
                  >
                    {atts.length > 0 && (
                      <div className="flex flex-wrap justify-end gap-2 pb-1.5">
                        {atts.map((a, _i) => (
                          <AttachmentBubble key={a.url || a.name} att={a} />
                        ))}
                      </div>
                    )}
                    {item.text && (
                      <div className="bg-muted dark:bg-muted/70 max-w-[82%] rounded-2xl px-4 py-2.5 text-[14.5px] leading-relaxed break-words whitespace-pre-wrap sm:max-w-[76%]">
                        {item.text}
                      </div>
                    )}
                    {runRefs.length > 0 && (
                      <div className="mt-1 flex flex-wrap justify-end gap-1.5">
                        {runRefs.map((rid) => (
                          <Link
                            key={rid}
                            href={`/runs/detail?id=${encodeURIComponent(rid)}`}
                            className="bg-muted/60 hover:bg-muted text-muted-foreground hover:text-foreground rounded-lg px-2 py-0.5 font-mono text-[10px] transition-colors"
                          >
                            {t("任务")} {rid.slice(0, 16)}
                          </Link>
                        ))}
                      </div>
                    )}
                  </div>
                );
              }

              const sender = resolveSenderBot(item.botId, item.author, botLookup, activeBot, chiefBot);
              const durSec =
                item.startedAt || item.endedAt
                  ? (Date.parse(item.endedAt ?? item.createdAt) - Date.parse(item.createdAt)) / 1000
                  : 0;
              const isCrossBot = Boolean(item.botId && activeBot && item.botId !== activeBot.id);

              return (
                <article key={item.key} className="space-y-2.5">
                  <div className="flex flex-wrap items-center gap-2">
                    <BotAvatar roleTemplate={sender.role_template} size="sm" />
                    {durSec >= 1 ? (
                      <span className="text-muted-foreground text-xs font-medium">
                        {t("Worked for {duration}", { duration: formatDuration(durSec) })}
                      </span>
                    ) : (
                      <span className="text-muted-foreground text-xs font-medium">{sender.title}</span>
                    )}
                    {isCrossBot && (
                      <span className="bg-primary/10 text-primary rounded-full px-2 py-0.5 text-[11px] font-medium">
                        {sender.title}
                      </span>
                    )}
                  </div>

                  <ToolSummaryRow calls={item.calls} />

                  <div className="space-y-3 text-[15px] leading-7 [&_p]:leading-7">
                    {item.texts.map((tItem) =>
                      tItem.text.trim() ? <Markdown key={tItem.id} text={tItem.text} /> : null,
                    )}
                  </div>

                  {(item.runIds.length > 0 || (item.itemNumbers.length > 0 && onOpenItem)) && (
                    <div className="flex flex-wrap gap-1.5 pt-1">
                      {item.itemNumbers.map((num) => {
                        const found = itemsByNumber?.get(num);
                        return (
                          <button
                            key={`item-${num}`}
                            type="button"
                            onClick={() => {
                              if (found) onOpenItem?.(found);
                            }}
                            disabled={!found}
                            className="bg-primary/10 text-primary hover:bg-primary/15 inline-flex items-center gap-1 rounded-lg px-2.5 py-1 text-[11px] font-medium transition-colors disabled:opacity-60"
                          >
                            {t("Item #{num}", { num })}
                          </button>
                        );
                      })}
                      {item.runIds.map((rid) => (
                        <Link
                          key={rid}
                          href={`/runs/detail?id=${encodeURIComponent(rid)}`}
                          className="bg-muted/60 hover:bg-muted text-muted-foreground hover:text-foreground inline-flex items-center gap-1.5 rounded-lg px-2.5 py-1 font-mono text-[11px] transition-colors"
                        >
                          <span>{rid.slice(0, 20)}</span>
                          <ExternalLinkIcon className="size-3" aria-hidden="true" />
                        </Link>
                      ))}
                    </div>
                  )}
                </article>
              );
            })}

            {optimistic.map((opt) => {
              const oMeta = parseMsgMeta(opt.refs);
              return (
                <div key={opt.clientId} className="flex flex-col items-end">
                  {oMeta.attachments && oMeta.attachments.length > 0 && (
                    <div className="flex flex-wrap justify-end gap-2 pb-1.5">
                      {oMeta.attachments.map((a, _i) => (
                        <AttachmentBubble key={a.url || a.name} att={a} />
                      ))}
                    </div>
                  )}
                  {opt.text && (
                    <div className="bg-muted/80 max-w-[82%] rounded-2xl px-4 py-2.5 text-[14.5px] break-words whitespace-pre-wrap opacity-80 sm:max-w-[76%]">
                      {opt.text}
                    </div>
                  )}
                  <span className="text-muted-foreground mt-1 text-[11px]">{t("Sending…")}</span>
                </div>
              );
            })}

            {drafts.map((draft) => {
              const sender = resolveSenderBot(draft.botId, "bot", botLookup, activeBot, chiefBot);
              return <LiveDraftBlock key={draft.turnId} draft={draft} bot={sender} />;
            })}
          </div>
        )}
        <div ref={bottomRef} />
      </div>

      {/* Orca-style right-edge message rail: one tick per operator message */}
      {userRows.length > 1 && (
        <nav
          className="pointer-events-auto absolute top-1/2 right-1.5 z-10 hidden max-h-[60%] -translate-y-1/2 flex-col items-end justify-center gap-1.5 overflow-hidden md:flex"
          aria-label={t("Your messages")}
        >
          {userRows.map((u, i) => {
            const active = activeRailKey === u.key;
            return (
              <button
                key={u.key}
                type="button"
                title={u.text.slice(0, 80)}
                aria-label={t("Message {index} of {total}", { index: i + 1, total: userRows.length })}
                onClick={() => jumpToUserRow(u.key)}
                className={cn(
                  "h-[3px] rounded-full transition-all",
                  active ? "bg-primary w-4" : "bg-foreground/20 hover:bg-foreground/50 w-2.5 hover:w-3.5",
                )}
              />
            );
          })}
        </nav>
      )}

      {showJumpLatest && (
        <button
          type="button"
          onClick={() => {
            const el = scrollContainerRef.current;
            if (el) el.scrollTo({ top: el.scrollHeight, behavior: "smooth" });
          }}
          className="bg-popover text-popover-foreground hover:bg-muted absolute bottom-3 left-1/2 z-10 flex -translate-x-1/2 items-center gap-1.5 rounded-full border px-3 py-1.5 text-xs font-medium shadow-md"
        >
          <ArrowDownIcon className="size-3.5" />
          {t("Jump to latest")}
        </button>
      )}
    </div>
  );
}

function emptyBotIntro(bot: BotInfo | null): string {
  if (!bot?.soul) {
    return t("Just describe what you want in plain language. The Bot will plan, dispatch and execute automatically.");
  }
  return bot.soul.length > 90 ? `${bot.soul.slice(0, 90)}…` : bot.soul;
}

export function parseMsgMeta(raw: unknown): { attachments?: AttachmentRef[]; runs?: string[] } {
  if (!raw || typeof raw !== "object") return {};
  const obj = raw as Record<string, unknown>;
  const attachments = Array.isArray(obj.attachments)
    ? obj.attachments.filter(
        (a): a is AttachmentRef =>
          Boolean(a) && typeof a === "object" && typeof (a as { url?: unknown }).url === "string",
      )
    : undefined;
  const runs = Array.isArray(obj.runs) ? obj.runs.filter((r): r is string => typeof r === "string") : undefined;
  return { attachments, runs };
}
