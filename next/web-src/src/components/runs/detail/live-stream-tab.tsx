"use client";

import * as React from "react";

import {
  AlertTriangleIcon,
  BanIcon,
  CheckCircle2Icon,
  ChevronDownIcon,
  ChevronRightIcon,
  CrosshairIcon,
  GitBranchIcon,
  PlusCircleIcon,
  RadioIcon,
  RefreshCwIcon,
  ShieldAlertIcon,
  ShieldCheckIcon,
  TerminalIcon,
  XCircleIcon,
} from "lucide-react";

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
import { stopReasonLabel, type Tone, toneClasses } from "@/lib/status";
import type { RunDepth, RunEvent } from "@/lib/types";
import { cn } from "@/lib/utils";

const KIND_FILTERS = [
  "all",
  "hypothesis",
  "verify",
  "fork",
  "loot",
  "command",
  "output",
  "log",
  "status",
  "egress",
  "error",
] as const;

type KindFilter = (typeof KIND_FILTERS)[number];

const HYPOTHESIS_KINDS = new Set(["hypothesis", "hypothesis_new", "hypothesis_done", "hypothesis_closed"]);
const FORK_KINDS = new Set(["fork_start", "fork_end"]);

function isRoutineRoundHeartbeat(ev: RunEvent): boolean {
  if (ev.kind !== "status") return false;
  const txt = ev.text.trim();
  return /^第\s*\d+\s*轮开始[。.!]?$/.test(txt) || /^round\s+\d+\s+started\.?$/i.test(txt);
}

function matchesKindFilter(ev: RunEvent, filter: KindFilter): boolean {
  if (filter === "all") return true;
  if (filter === "hypothesis") return HYPOTHESIS_KINDS.has(ev.kind);
  if (filter === "fork") return FORK_KINDS.has(ev.kind);
  return ev.kind === filter;
}

function readStringField(data: Record<string, unknown> | undefined, key: string): string | undefined {
  if (!data) return undefined;
  const val = data[key];
  if (typeof val === "string" && val.trim() !== "") return val.trim();
  if (typeof val === "number" && Number.isFinite(val)) return String(val);
  return undefined;
}

function eventVisual(ev: RunEvent): { tone: Tone; label: string; icon?: React.ReactNode } {
  const data = ev.data;
  switch (ev.kind) {
    case "hypothesis":
      return {
        tone: "blue",
        label: t("Hypothesis"),
        icon: <CrosshairIcon className="size-3" aria-hidden="true" />,
      };
    case "hypothesis_new":
      return {
        tone: "violet",
        label: t("New hypothesis"),
        icon: <PlusCircleIcon className="size-3" aria-hidden="true" />,
      };
    case "hypothesis_done":
      return {
        tone: "green",
        label: t("Hypothesis verified"),
        icon: <CheckCircle2Icon className="size-3" aria-hidden="true" />,
      };
    case "hypothesis_closed": {
      const outcome = readStringField(data, "outcome")?.toLowerCase();
      if (outcome === "blocked") {
        return {
          tone: "amber",
          label: t("Hypothesis blocked"),
          icon: <AlertTriangleIcon className="size-3" aria-hidden="true" />,
        };
      }
      if (outcome === "exhausted") {
        return {
          tone: "slate",
          label: t("Hypothesis exhausted"),
          icon: <BanIcon className="size-3" aria-hidden="true" />,
        };
      }
      return {
        tone: "slate",
        label: t("Hypothesis closed"),
        icon: <XCircleIcon className="size-3" aria-hidden="true" />,
      };
    }
    case "fork_start":
      return {
        tone: "blue",
        label: t("Fork started"),
        icon: <GitBranchIcon className="size-3" aria-hidden="true" />,
      };
    case "fork_end":
      return {
        tone: "green",
        label: t("Fork finished"),
        icon: <GitBranchIcon className="size-3" aria-hidden="true" />,
      };
    case "verify": {
      const verdict = readStringField(data, "verdict_status")?.toLowerCase();
      if (verdict === "verified") {
        return {
          tone: "green",
          label: t("Verify: verified"),
          icon: <ShieldCheckIcon className="size-3" aria-hidden="true" />,
        };
      }
      if (verdict === "rejected") {
        return {
          tone: "red",
          label: t("Verify: rejected"),
          icon: <ShieldAlertIcon className="size-3" aria-hidden="true" />,
        };
      }
      return {
        tone: "amber",
        label: verdict ? t("Verify: {status}", { status: verdict }) : t("Verify"),
        icon: <ShieldAlertIcon className="size-3" aria-hidden="true" />,
      };
    }
    case "command":
      return { tone: "blue", label: "command" };
    case "output":
      return { tone: "slate", label: "output" };
    case "loot":
      return { tone: "green", label: "loot" };
    case "status":
    case "round_start":
    case "restart":
      return { tone: "violet", label: ev.kind };
    case "egress":
      return { tone: "amber", label: "egress" };
    case "error":
      return { tone: "red", label: "error" };
    default:
      return { tone: "neutral", label: ev.kind || "event" };
  }
}

function kindFilterLabel(k: KindFilter): string {
  switch (k) {
    case "all":
      return t("All");
    case "hypothesis":
      return t("Hypotheses");
    case "verify":
      return t("Verify");
    case "fork":
      return t("Forks");
    default:
      return k;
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
  depth,
  mode,
  loading,
  error,
  onRefresh,
}: {
  events: RunEvent[];
  depth?: RunDepth;
  mode: StreamConnectionMode;
  loading: boolean;
  error: string | null;
  onRefresh: () => void;
}) {
  const [kindFilter, setKindFilter] = React.useState<KindFilter>("all");
  const [autoScroll, setAutoScroll] = React.useState(true);
  const [hideRoundHeartbeats, setHideRoundHeartbeats] = React.useState(true);
  const [expandedSeqs, setExpandedSeqs] = React.useState<Record<number, boolean>>({});
  const listEndRef = React.useRef<HTMLDivElement | null>(null);

  const hypTitleById = React.useMemo(() => {
    const map = new Map<string, string>();
    for (const h of depth?.hypotheses ?? []) {
      map.set(h.id, h.title);
    }
    return map;
  }, [depth?.hypotheses]);

  const hiddenHeartbeatCount = React.useMemo(
    () => (hideRoundHeartbeats ? events.filter(isRoutineRoundHeartbeat).length : 0),
    [events, hideRoundHeartbeats],
  );

  const filtered = React.useMemo(() => {
    return events.filter((ev) => {
      if (hideRoundHeartbeats && isRoutineRoundHeartbeat(ev)) return false;
      return matchesKindFilter(ev, kindFilter);
    });
  }, [events, kindFilter, hideRoundHeartbeats]);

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
            <Badge variant="secondary" className="font-mono text-xs tabular-nums">
              {t("{count} events", { count: events.length })}
            </Badge>
          </div>
          <div className="flex flex-wrap items-center gap-3">
            <div className="flex items-center gap-2 text-xs">
              <Switch
                id="stream-hide-heartbeats"
                checked={hideRoundHeartbeats}
                onCheckedChange={setHideRoundHeartbeats}
              />
              <Label htmlFor="stream-hide-heartbeats" className="text-muted-foreground cursor-pointer font-normal">
                {t("Hide round heartbeats")}
                {hiddenHeartbeatCount > 0 && (
                  <span className="ml-1 font-mono text-[11px] opacity-80">(-{hiddenHeartbeatCount})</span>
                )}
              </Label>
            </div>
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
                {kindFilterLabel(k)}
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
              <EmptyTitle>{events.length > 0 ? t("No matching events") : t("No events yet")}</EmptyTitle>
              <EmptyDescription>
                {events.length > 0
                  ? t("Try switching the event filter or showing routine round heartbeats.")
                  : t("Events appear here in real time as the run executes commands and records findings.")}
              </EmptyDescription>
            </EmptyHeader>
          </Empty>
        )}
        {filtered.length > 0 && (
          <div className="max-h-[62vh] divide-y overflow-y-auto rounded-lg border">
            {filtered.map((ev) => {
              const visual = eventVisual(ev);
              const hypId = readStringField(ev.data, "hypothesis_id");
              const hypKind = readStringField(ev.data, "hyp_kind");
              const attempt = readStringField(ev.data, "attempt");
              const target = readStringField(ev.data, "target");
              const location = readStringField(ev.data, "location");
              const outcome = readStringField(ev.data, "outcome");
              const reason = readStringField(ev.data, "reason");
              const forkId = readStringField(ev.data, "fork_id");
              const verdictStatus = readStringField(ev.data, "verdict_status");
              const stopReason = readStringField(ev.data, "stop_reason");

              const hasStructuredMeta = Boolean(
                hypId ??
                  hypKind ??
                  attempt ??
                  target ??
                  location ??
                  outcome ??
                  reason ??
                  forkId ??
                  verdictStatus ??
                  stopReason,
              );
              const isDepthKind = HYPOTHESIS_KINDS.has(ev.kind) || FORK_KINDS.has(ev.kind) || ev.kind === "verify";
              const isExpandable =
                ev.kind === "command" ||
                ev.kind === "output" ||
                ev.text.includes("\n") ||
                ev.text.length > 160 ||
                Boolean(reason) ||
                Boolean(ev.data && Object.keys(ev.data).length > 0);
              const isExpanded =
                expandedSeqs[ev.seq] ??
                (ev.kind === "command" ||
                  ev.kind === "loot" ||
                  ev.kind === "hypothesis_done" ||
                  (ev.kind === "verify" && verdictStatus?.toLowerCase() === "rejected"));

              const resolvedHypTitle = hypId ? hypTitleById.get(hypId) : undefined;

              return (
                <div key={ev.seq} className="px-3.5 py-2.5 text-xs">
                  <div className="flex flex-wrap items-start gap-2">
                    <span className="text-muted-foreground w-10 shrink-0 font-mono text-[11px] tabular-nums">
                      #{ev.seq}
                    </span>
                    <span
                      className={cn(
                        "inline-flex shrink-0 items-center gap-1 rounded border px-1.5 py-0.5 font-mono text-[11px] font-medium",
                        toneClasses[visual.tone],
                      )}
                    >
                      {visual.icon}
                      {visual.label}
                    </span>

                    <div className="min-w-0 flex-1 space-y-1">
                      {hasStructuredMeta && (
                        <div className="flex flex-wrap items-center gap-1.5">
                          {hypId && (
                            <Badge
                              variant="outline"
                              className="font-mono text-[10px]"
                              title={resolvedHypTitle ?? hypId}
                            >
                              {hypId}
                            </Badge>
                          )}
                          {hypKind && (
                            <Badge variant="secondary" className="font-mono text-[10px] uppercase">
                              {hypKind}
                            </Badge>
                          )}
                          {attempt && (
                            <Badge variant="outline" className="text-muted-foreground font-mono text-[10px]">
                              {t("attempt #{num}", { num: attempt })}
                            </Badge>
                          )}
                          {forkId && (
                            <Badge variant="outline" className="font-mono text-[10px]">
                              {t("fork #{id}", { id: forkId })}
                            </Badge>
                          )}
                          {outcome && (
                            <Badge
                              variant="outline"
                              className={cn(
                                "font-mono text-[10px]",
                                outcome === "blocked" ? toneClasses.amber : toneClasses.slate,
                              )}
                            >
                              {outcome}
                            </Badge>
                          )}
                          {stopReason && (
                            <Badge variant="secondary" className="text-[10px]" title={stopReason}>
                              {stopReasonLabel(stopReason)}
                            </Badge>
                          )}
                          {target && (
                            <span
                              className="text-muted-foreground max-w-[220px] truncate font-mono text-[11px]"
                              title={target}
                            >
                              {target}
                            </span>
                          )}
                          {location && (
                            <span
                              className="text-muted-foreground max-w-[220px] truncate font-mono text-[11px]"
                              title={location}
                            >
                              {location}
                            </span>
                          )}
                        </div>
                      )}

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
                              isDepthKind && "font-medium",
                              !isExpanded && "line-clamp-1",
                            )}
                          >
                            {ev.text || resolvedHypTitle || reason || visual.label}
                          </span>
                        </button>
                      ) : (
                        <p className={cn("leading-relaxed break-words", isDepthKind && "font-medium")}>{ev.text}</p>
                      )}
                    </div>

                    <span className="text-muted-foreground shrink-0 font-mono text-[11px] whitespace-nowrap">
                      {formatShortDateTime(ev.created_at)}
                    </span>
                  </div>

                  {isExpandable && isExpanded && (
                    <div className="mt-2 ml-0 grid gap-2 sm:ml-12">
                      {reason && (
                        <div className="rounded-md border border-orange-500/30 bg-orange-500/10 px-2.5 py-2 text-xs text-orange-800 dark:text-orange-300">
                          <span className="mr-1.5 text-[11px] font-medium">{t("Reason")}:</span>
                          <span className="font-mono text-[11px] break-words whitespace-pre-wrap">{reason}</span>
                        </div>
                      )}
                      {(ev.kind === "command" ||
                        ev.kind === "output" ||
                        ev.text.includes("\n") ||
                        ev.text.length > 160) && (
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
