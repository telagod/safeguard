"use client";

import * as React from "react";

import { ChevronDownIcon, ChevronRightIcon, RadioIcon, RefreshCwIcon, TerminalIcon } from "lucide-react";

import { CopyButton } from "@/components/copy-button";
import type { StreamConnectionMode } from "@/components/runs/detail/use-run-events";
import { Alert, AlertDescription } from "@/components/ui/alert";
import { Badge } from "@/components/ui/badge";
import { Button } from "@/components/ui/button";
import { Card, CardContent, CardHeader, CardTitle } from "@/components/ui/card";
import { Empty, EmptyDescription, EmptyHeader, EmptyMedia, EmptyTitle } from "@/components/ui/empty";
import { Label } from "@/components/ui/label";
import { Skeleton } from "@/components/ui/skeleton";
import { Switch } from "@/components/ui/switch";
import { t } from "@/i18n";
import { formatShortDateTime } from "@/lib/format";
import { type Tone, toneClasses } from "@/lib/status";
import type { RunEvent } from "@/lib/types";
import { cn } from "@/lib/utils";

const KIND_FILTERS = ["all", "command", "output", "log", "loot", "status", "egress", "error"] as const;

function kindTone(kind: string): Tone {
  switch (kind) {
    case "command":
      return "blue";
    case "output":
      return "slate";
    case "loot":
      return "green";
    case "status":
    case "round_start":
    case "restart":
      return "violet";
    case "egress":
      return "amber";
    case "error":
      return "red";
    default:
      return "neutral";
  }
}

function connectionBadge(mode: StreamConnectionMode) {
  if (mode === "sse") {
    return (
      <Badge
        variant="outline"
        className="border-emerald-500/30 bg-emerald-500/10 text-xs text-emerald-700 dark:text-emerald-300"
      >
        <span className="size-1.5 animate-pulse rounded-full bg-emerald-500" />
        {t("SSE live")}
      </Badge>
    );
  }
  if (mode === "connecting") {
    return (
      <Badge variant="outline" className="border-blue-500/30 bg-blue-500/10 text-xs text-blue-700 dark:text-blue-300">
        <RadioIcon className="size-3 animate-pulse" aria-hidden="true" />
        {t("Connecting…")}
      </Badge>
    );
  }
  return (
    <Badge variant="outline" className="border-amber-500/30 bg-amber-500/10 text-xs text-amber-700 dark:text-amber-300">
      {t("REST polling")}
    </Badge>
  );
}

export function LiveStreamTab({
  events,
  mode,
  loading,
  error,
  onRefresh,
}: {
  events: RunEvent[];
  mode: StreamConnectionMode;
  loading: boolean;
  error: string | null;
  onRefresh: () => void;
}) {
  const [kindFilter, setKindFilter] = React.useState<string>("all");
  const [autoScroll, setAutoScroll] = React.useState(true);
  const [expandedSeqs, setExpandedSeqs] = React.useState<Record<number, boolean>>({});
  const listEndRef = React.useRef<HTMLDivElement | null>(null);

  const filtered = React.useMemo(() => {
    if (kindFilter === "all") return events;
    return events.filter((e) => e.kind === kindFilter);
  }, [events, kindFilter]);

  const filteredCount = filtered.length;
  React.useEffect(() => {
    if (autoScroll && filteredCount > 0) {
      listEndRef.current?.scrollIntoView({ behavior: "smooth", block: "nearest" });
    }
  }, [autoScroll, filteredCount]);

  function toggleExpand(seq: number) {
    setExpandedSeqs((prev) => ({ ...prev, [seq]: !prev[seq] }));
  }

  return (
    <Card>
      <CardHeader className="gap-3">
        <div className="flex flex-wrap items-center justify-between gap-2">
          <div className="flex flex-wrap items-center gap-2">
            <CardTitle className="text-base">{t("Live event stream")}</CardTitle>
            {connectionBadge(mode)}
            <Badge variant="secondary" className="font-mono text-xs">
              {t("{count} events", { count: events.length })}
            </Badge>
          </div>
          <div className="flex flex-wrap items-center gap-3">
            <div className="flex items-center gap-2 text-xs">
              <Switch id="stream-auto-scroll" checked={autoScroll} onCheckedChange={setAutoScroll} />
              <Label htmlFor="stream-auto-scroll" className="text-muted-foreground cursor-pointer font-normal">
                {t("Auto-scroll")}
              </Label>
            </div>
            <Button type="button" size="sm" variant="outline" onClick={onRefresh}>
              <RefreshCwIcon className="size-3.5" />
              {t("Refresh")}
            </Button>
          </div>
        </div>
        <div className="flex items-center gap-1 overflow-x-auto pb-1">
          {KIND_FILTERS.map((k) => {
            const active = kindFilter === k;
            return (
              <button
                key={k}
                type="button"
                onClick={() => setKindFilter(k)}
                className={cn(
                  "focus-visible:outline-ring shrink-0 rounded-md border px-2 py-0.5 font-mono text-xs transition-colors focus-visible:outline-2",
                  active
                    ? "border-primary bg-primary text-primary-foreground"
                    : "border-border bg-background text-muted-foreground hover:bg-muted/60 hover:text-foreground",
                )}
              >
                {k === "all" ? t("All") : k}
              </button>
            );
          })}
        </div>
      </CardHeader>
      <CardContent className="grid gap-3">
        {error && (
          <Alert variant="destructive">
            <AlertDescription>{error}</AlertDescription>
          </Alert>
        )}

        {loading && events.length === 0 && (
          <div className="grid gap-2">
            <Skeleton className="h-12 w-full rounded-lg" />
            <Skeleton className="h-12 w-full rounded-lg" />
            <Skeleton className="h-12 w-full rounded-lg" />
          </div>
        )}
        {(!loading || events.length > 0) && filtered.length === 0 && (
          <Empty className="border py-10">
            <EmptyHeader>
              <EmptyMedia variant="icon">
                <TerminalIcon />
              </EmptyMedia>
              <EmptyTitle>{t("No events yet")}</EmptyTitle>
              <EmptyDescription>
                {t("Events appear here in real time as the run executes commands and records findings.")}
              </EmptyDescription>
            </EmptyHeader>
          </Empty>
        )}
        {filtered.length > 0 && (
          <div className="max-h-[62vh] divide-y overflow-y-auto rounded-lg border">
            {filtered.map((ev) => {
              const isExpandable =
                ev.kind === "command" || ev.kind === "output" || ev.text.includes("\n") || Boolean(ev.data);
              const isExpanded = expandedSeqs[ev.seq] ?? (ev.kind === "command" || ev.kind === "loot");
              return (
                <div key={ev.seq} className="px-3.5 py-2.5 text-xs">
                  <div className="flex flex-wrap items-start gap-2">
                    <span className="text-muted-foreground w-10 shrink-0 font-mono text-[11px]">#{ev.seq}</span>
                    <span
                      className={cn(
                        "inline-flex shrink-0 items-center rounded border px-1.5 py-0.5 font-mono text-[11px] font-medium",
                        toneClasses[kindTone(ev.kind)],
                      )}
                    >
                      {ev.kind}
                    </span>
                    <div className="min-w-0 flex-1">
                      {isExpandable ? (
                        <button
                          type="button"
                          onClick={() => toggleExpand(ev.seq)}
                          className="focus-visible:outline-ring flex w-full items-start gap-1.5 text-left focus-visible:outline-2"
                        >
                          {isExpanded ? (
                            <ChevronDownIcon className="text-muted-foreground mt-0.5 size-3.5 shrink-0" />
                          ) : (
                            <ChevronRightIcon className="text-muted-foreground mt-0.5 size-3.5 shrink-0" />
                          )}
                          <span
                            className={cn(
                              "min-w-0 flex-1 break-words",
                              ev.kind === "command" || ev.kind === "output" ? "font-mono" : "",
                              !isExpanded && "line-clamp-1",
                            )}
                          >
                            {ev.text}
                          </span>
                        </button>
                      ) : (
                        <p className="leading-relaxed break-words">{ev.text}</p>
                      )}
                    </div>
                    <span className="text-muted-foreground shrink-0 font-mono text-[11px] whitespace-nowrap">
                      {formatShortDateTime(ev.created_at)}
                    </span>
                  </div>

                  {isExpandable && isExpanded && (
                    <div className="mt-2 ml-0 grid gap-2 sm:ml-12">
                      {(ev.kind === "command" || ev.kind === "output" || ev.text.includes("\n")) && (
                        <div className="bg-muted/60 relative rounded-md border p-2.5">
                          <div className="mb-1 flex items-center justify-end">
                            <CopyButton text={ev.text} size="xs" variant="ghost" />
                          </div>
                          <pre className="max-h-64 overflow-auto font-mono text-[11px] leading-relaxed break-all whitespace-pre-wrap">
                            {ev.text}
                          </pre>
                        </div>
                      )}
                      {ev.data && Object.keys(ev.data).length > 0 && (
                        <pre className="bg-muted/40 max-h-40 overflow-auto rounded-md border p-2 font-mono text-[11px] break-all whitespace-pre-wrap">
                          {JSON.stringify(ev.data, null, 2)}
                        </pre>
                      )}
                    </div>
                  )}
                </div>
              );
            })}
            <div ref={listEndRef} />
          </div>
        )}
      </CardContent>
    </Card>
  );
}
