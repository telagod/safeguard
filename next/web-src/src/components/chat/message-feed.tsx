"use client";

import * as React from "react";

import Link from "next/link";

import {
  AlertCircleIcon,
  BotIcon,
  CheckCircle2Icon,
  ChevronDownIcon,
  ExternalLinkIcon,
  Loader2Icon,
  MessageSquareIcon,
  ShieldCheckIcon,
  WrenchIcon,
} from "lucide-react";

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
import type { ChatMessage, ChatToolCall } from "@/lib/types";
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

export function MessageFeed({
  messages,
  optimistic,
  drafts,
  loading,
}: {
  messages: ChatMessage[];
  optimistic: OptimisticMessage[];
  drafts: StreamingDraft[];
  loading: boolean;
}) {
  const bottomRef = React.useRef<HTMLDivElement | null>(null);
  const tailKey = `${messages.length}:${optimistic.length}:${drafts.map((d) => `${d.turnId}:${d.text.length}:${d.tools.length}`).join(",")}`;

  // biome-ignore lint/correctness/useExhaustiveDependencies: scroll smoothly when new messages or deltas arrive
  React.useEffect(() => {
    bottomRef.current?.scrollIntoView({ behavior: "smooth", block: "end" });
  }, [tailKey]);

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
            <EmptyTitle>{t("Start a conversation")}</EmptyTitle>
            <EmptyDescription>
              {t(
                "Ask the Main Agent about active runs and findings, or describe a security goal to hand off to the Supervisor.",
              )}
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

        if (msg.author === "supervisor") {
          const runIds = extractRunIds(msg.text);
          return (
            <Message key={msg.id} align="start">
              <MessageContent>
                <MessageHeader className="gap-1.5">
                  <ShieldCheckIcon className="text-primary size-3.5" aria-hidden="true" />
                  <span className="text-foreground font-semibold">{t("Supervisor")}</span>
                  <Badge variant="outline" className="border-primary/30 bg-primary/10 text-primary text-[10px]">
                    {t("Supervisor report")}
                  </Badge>
                </MessageHeader>
                <div className="border-primary bg-primary/5 max-w-[92%] min-w-0 rounded-xl border border-l-4 px-3.5 py-2.5 sm:max-w-[85%]">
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
                          <span>{rid.slice(0, 16)}</span>
                          <ExternalLinkIcon className="size-3" aria-hidden="true" />
                        </Link>
                      ))}
                    </div>
                  )}
                </div>
                <MessageFooter className="font-mono text-[11px]">
                  {formatShortDateTime(msg.created_at, { seconds: false })}
                </MessageFooter>
              </MessageContent>
            </Message>
          );
        }

        const calls = parseToolCalls(msg.tool_calls);
        return (
          <Message key={msg.id} align="start">
            <MessageContent>
              <MessageHeader className="gap-1.5">
                <BotIcon className="size-3.5" aria-hidden="true" />
                <span>{t("Main Agent")}</span>
              </MessageHeader>
              <div className="max-w-[92%] min-w-0 sm:max-w-[85%]">
                <ToolCallsDisclosure calls={calls} />
                <Bubble variant="muted" align="start" className="max-w-full">
                  <BubbleContent>
                    <Markdown text={msg.text} />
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
      {drafts.map((draft) => (
        <Message key={draft.turnId} align="start">
          <MessageContent>
            <MessageHeader className="gap-1.5">
              <BotIcon className="text-primary size-3.5 animate-pulse" aria-hidden="true" />
              <span>{t("Main Agent")}</span>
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
      ))}

      <div ref={bottomRef} />
    </div>
  );
}
