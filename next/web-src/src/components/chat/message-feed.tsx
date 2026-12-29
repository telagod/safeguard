"use client";

import * as React from "react";

import Link from "next/link";

import {
  AlertCircleIcon,
  CheckCircle2Icon,
  ChevronDownIcon,
  ExternalLinkIcon,
  Loader2Icon,
  MessageSquareIcon,
  WrenchIcon,
} from "lucide-react";

import { botRoleBadgeClass, botRoleIcon, botRoleIconColorClass } from "@/components/chat/bot-meta";
import type { LiveToolStep, OptimisticMessage, StreamingDraft } from "@/components/chat/use-chat-stream";
import { Markdown } from "@/components/markdown";
import { Badge } from "@/components/ui/badge";
import { Bubble, BubbleContent } from "@/components/ui/bubble";
import { Collapsible, CollapsibleContent, CollapsibleTrigger } from "@/components/ui/collapsible";
import { Empty, EmptyDescription, EmptyHeader, EmptyMedia, EmptyTitle } from "@/components/ui/empty";
import { Message, MessageContent, MessageFooter, MessageHeader } from "@/components/ui/message";
import { Skeleton } from "@/components/ui/skeleton";
import { t } from "@/i18n";
import { formatShortDateTime } from "@/lib/format";
import type { BotInfo, ChatMessage, ChatToolCall } from "@/lib/types";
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

function extractRunIds(text: string): string[] {
  const matches = text.match(/\br_[a-zA-Z0-9_-]{6,}\b/g);
  if (!matches) return [];
  return [...new Set(matches)];
}

function ToolCallsDisclosure({ calls }: { calls: ChatToolCall[] }) {
  const [open, setOpen] = React.useState(false);
  if (calls.length === 0) return null;
  return (
    <Collapsible open={open} onOpenChange={setOpen} className="mb-1.5">
      <CollapsibleTrigger asChild>
        <button
          type="button"
          className="text-muted-foreground hover:text-foreground bg-muted/40 inline-flex items-center gap-1.5 rounded-md border px-2 py-1 text-[11px] font-medium transition-colors"
        >
          <WrenchIcon className="size-3" aria-hidden="true" />
          <span>{t("Called {count} tools", { count: calls.length })}</span>
          <ChevronDownIcon className={cn("size-3 transition-transform", open && "rotate-180")} />
        </button>
      </CollapsibleTrigger>
      <CollapsibleContent className="mt-1.5 grid gap-1.5">
        {calls.map((c) => (
          <div
            key={`${c.name}:${c.arguments ?? ""}`}
            className="bg-muted/40 rounded-md border px-2.5 py-1.5 text-[11px]"
          >
            <div className="font-mono font-medium">{c.name}</div>
            {c.arguments && (
              <pre className="text-muted-foreground mt-1 max-h-28 overflow-auto font-mono text-[10px] break-all whitespace-pre-wrap">
                {c.arguments}
              </pre>
            )}
          </div>
        ))}
      </CollapsibleContent>
    </Collapsible>
  );
}

function LiveToolsDisclosure({ tools }: { tools: LiveToolStep[] }) {
  const [open, setOpen] = React.useState(false);
  if (tools.length === 0) return null;
  const running = tools.some((step) => !step.done);
  return (
    <Collapsible open={open} onOpenChange={setOpen} className="mb-1.5">
      <CollapsibleTrigger asChild>
        <button
          type="button"
          className="text-muted-foreground hover:text-foreground bg-muted/40 inline-flex items-center gap-1.5 rounded-md border px-2 py-1 text-[11px] font-medium transition-colors"
        >
          {running ? (
            <Loader2Icon className="text-primary size-3 animate-spin" aria-hidden="true" />
          ) : (
            <WrenchIcon className="size-3" aria-hidden="true" />
          )}
          <span>{t("Tool steps ({count})", { count: tools.length })}</span>
          <ChevronDownIcon className={cn("size-3 transition-transform", open && "rotate-180")} />
        </button>
      </CollapsibleTrigger>
      <CollapsibleContent className="mt-1.5 grid gap-1.5">
        {tools.map((step) => (
          <div key={step.id} className="bg-muted/40 rounded-md border px-2.5 py-1.5 text-[11px]">
            <div className="flex items-center gap-1.5 font-mono font-medium">
              {!step.done && <Loader2Icon className="text-primary size-3 animate-spin" />}
              {step.done && step.isError && <AlertCircleIcon className="size-3 text-red-500" />}
              {step.done && !step.isError && <CheckCircle2Icon className="size-3 text-emerald-500" />}
              <span>{step.name}</span>
            </div>
            {step.arguments && (
              <pre className="text-muted-foreground mt-1 max-h-24 overflow-auto font-mono text-[10px] break-all whitespace-pre-wrap">
                {step.arguments}
              </pre>
            )}
            {step.preview && (
              <pre className="text-muted-foreground mt-1 max-h-24 overflow-auto border-t pt-1 font-mono text-[10px] break-all whitespace-pre-wrap">
                {step.preview}
              </pre>
            )}
          </div>
        ))}
      </CollapsibleContent>
    </Collapsible>
  );
}

function resolveSenderBot(
  botId: string | undefined,
  author: string,
  botLookup: Map<string, BotInfo>,
  activeBot: BotInfo | null,
  chiefBot: BotInfo | null,
): { title: string; handle?: string; roleTemplate: string } {
  if (botId) {
    const found = botLookup.get(botId);
    if (found) {
      return { title: found.title, handle: found.name, roleTemplate: found.role_template };
    }
  }
  if (author === "supervisor" && chiefBot) {
    return { title: chiefBot.title, handle: chiefBot.name, roleTemplate: chiefBot.role_template };
  }
  if (activeBot) {
    return { title: activeBot.title, handle: activeBot.name, roleTemplate: activeBot.role_template };
  }
  return { title: t("Bot"), roleTemplate: "custom" };
}

export function MessageFeed({
  messages,
  optimistic,
  drafts,
  loading,
  bots,
  activeBot,
}: {
  messages: ChatMessage[];
  optimistic: OptimisticMessage[];
  drafts: StreamingDraft[];
  loading: boolean;
  bots: BotInfo[];
  activeBot: BotInfo | null;
}) {
  const bottomRef = React.useRef<HTMLDivElement | null>(null);
  // Structural tail key: only new messages/optimistic rows/draft begin clear the
  // user's scroll position and deserve a smooth scroll. Text growth while a
  // draft streams is tracked separately so every token does not restart the
  // smooth-scroll animation.
  const tailKey = `${messages.length}:${optimistic.length}:${drafts.map((d) => `${d.turnId}:${d.tools.length}`).join(",")}`;
  const streamKey = drafts.map((d) => `${d.turnId}:${d.text.length}`).join(",");

  const botLookup = React.useMemo(() => {
    const map = new Map<string, BotInfo>();
    for (const b of bots) {
      map.set(b.id, b);
      map.set(b.name, b);
    }
    return map;
  }, [bots]);

  const chiefBot = React.useMemo(() => bots.find((b) => b.is_chief) ?? null, [bots]);

  // biome-ignore lint/correctness/useExhaustiveDependencies: scroll when the conversation tail changes
  React.useEffect(() => {
    bottomRef.current?.scrollIntoView({ behavior: "smooth", block: "end" });
  }, [tailKey]);

  // Streamed text growth: keep the view pinned to the bottom without restarting
  // a smooth animation on every delta.
  React.useEffect(() => {
    if (!streamKey) return;
    // Only auto-follow while the user is already reading the bottom; never yank
    // them back if they scrolled up to read history.
    let el: HTMLElement | null = bottomRef.current?.parentElement ?? null;
    while (el && el.scrollHeight <= el.clientHeight) el = el.parentElement;
    const target = el ?? document.documentElement;
    const nearBottom = target.scrollHeight - target.scrollTop - target.clientHeight < 160;
    if (nearBottom) bottomRef.current?.scrollIntoView({ behavior: "auto", block: "end" });
  }, [streamKey]);

  if (loading && messages.length === 0) {
    return (
      <div className="grid gap-3 p-4">
        <Skeleton className="h-16 w-2/3 rounded-xl" />
        <Skeleton className="ml-auto h-12 w-1/2 rounded-xl" />
        <Skeleton className="h-24 w-3/4 rounded-xl" />
      </div>
    );
  }

  if (messages.length === 0 && optimistic.length === 0 && drafts.length === 0) {
    return (
      <div className="flex flex-1 items-center justify-center p-6">
        <Empty className="max-w-md border py-10">
          <EmptyHeader>
            <EmptyMedia variant="icon">
              <MessageSquareIcon />
            </EmptyMedia>
            <EmptyTitle>{activeBot ? activeBot.title : t("Start a conversation")}</EmptyTitle>
            <EmptyDescription>
              {t("Send a goal, inspect findings, or mention @botname to route a task to another Bot.")}
            </EmptyDescription>
          </EmptyHeader>
        </Empty>
      </div>
    );
  }

  return (
    <div className="flex min-w-0 flex-1 flex-col gap-4 p-4">
      {messages.map((msg) => {
        if (msg.author === "operator" || msg.role === "user") {
          return (
            <Message key={msg.id} align="end">
              <MessageContent>
                <Bubble variant="default" align="end">
                  <BubbleContent className="whitespace-pre-wrap">{msg.text}</BubbleContent>
                </Bubble>
                <MessageFooter className="font-mono text-[11px]">
                  {formatShortDateTime(msg.created_at, { seconds: false })}
                </MessageFooter>
              </MessageContent>
            </Message>
          );
        }

        const sender = resolveSenderBot(msg.bot_id, msg.author, botLookup, activeBot, chiefBot);
        const RoleIcon = botRoleIcon(sender.roleTemplate);
        const calls = parseToolCalls(msg.tool_calls);
        const runIds = extractRunIds(msg.text);

        return (
          <Message key={msg.id} align="start">
            <MessageContent>
              <MessageHeader className="gap-1.5">
                <RoleIcon className={cn("size-3.5 shrink-0", botRoleIconColorClass(sender.roleTemplate))} />
                <span className="text-foreground font-semibold">{sender.title}</span>
                {sender.handle && (
                  <Badge
                    variant="outline"
                    className={cn("font-mono text-[10px]", botRoleBadgeClass(sender.roleTemplate))}
                  >
                    @{sender.handle}
                  </Badge>
                )}
              </MessageHeader>
              <div className="max-w-[92%] min-w-0 sm:max-w-[85%]">
                <ToolCallsDisclosure calls={calls} />
                <Bubble variant="muted" align="start" className="max-w-full">
                  <BubbleContent>
                    <Markdown text={msg.text} />
                    {runIds.length > 0 && (
                      <div className="mt-2 flex flex-wrap gap-1.5 border-t pt-2">
                        {runIds.map((rid) => (
                          <Link
                            key={rid}
                            prefetch={false}
                            href={`/runs/detail?id=${encodeURIComponent(rid)}`}
                            className="bg-background hover:bg-muted inline-flex items-center gap-1 rounded-md border px-2 py-0.5 font-mono text-[11px] font-medium transition-colors"
                          >
                            <span>{rid.slice(0, 18)}</span>
                            <ExternalLinkIcon className="size-3" aria-hidden="true" />
                          </Link>
                        ))}
                      </div>
                    )}
                  </BubbleContent>
                </Bubble>
              </div>
              <MessageFooter className="font-mono text-[11px]">
                {formatShortDateTime(msg.created_at, { seconds: false })}
              </MessageFooter>
            </MessageContent>
          </Message>
        );
      })}

      {/* Optimistic user bubbles while waiting for SSE echo */}
      {optimistic.map((opt) => (
        <Message key={opt.clientId} align="end">
          <MessageContent>
            <Bubble variant="default" align="end" className="opacity-80">
              <BubbleContent className="whitespace-pre-wrap">{opt.text}</BubbleContent>
            </Bubble>
            <MessageFooter className="font-mono text-[11px]">{t("Sending…")}</MessageFooter>
          </MessageContent>
        </Message>
      ))}

      {/* Active streaming assistant drafts */}
      {drafts.map((draft) => {
        const sender = resolveSenderBot(draft.botId, "bot", botLookup, activeBot, chiefBot);
        const RoleIcon = botRoleIcon(sender.roleTemplate);
        return (
          <Message key={draft.turnId} align="start">
            <MessageContent>
              <MessageHeader className="gap-1.5">
                <RoleIcon
                  className={cn("size-3.5 shrink-0 animate-pulse", botRoleIconColorClass(sender.roleTemplate))}
                />
                <span className="text-foreground font-semibold">{sender.title}</span>
                {sender.handle && (
                  <Badge
                    variant="outline"
                    className={cn("font-mono text-[10px]", botRoleBadgeClass(sender.roleTemplate))}
                  >
                    @{sender.handle}
                  </Badge>
                )}
              </MessageHeader>
              <div className="max-w-[92%] min-w-0 sm:max-w-[85%]">
                <LiveToolsDisclosure tools={draft.tools} />
                <Bubble variant="muted" align="start" className="max-w-full">
                  <BubbleContent>
                    {draft.text ? (
                      <Markdown text={draft.text} />
                    ) : (
                      <span className="text-muted-foreground inline-flex items-center gap-2 text-xs">
                        <Loader2Icon className="size-3.5 animate-spin" aria-hidden="true" />
                        <span className="animate-pulse">{t("Thinking…")}</span>
                      </span>
                    )}
                  </BubbleContent>
                </Bubble>
              </div>
            </MessageContent>
          </Message>
        );
      })}

      <div ref={bottomRef} />
    </div>
  );
}
