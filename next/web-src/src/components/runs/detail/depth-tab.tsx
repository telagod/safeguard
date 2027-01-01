"use client";

import * as React from "react";

import {
  AlertTriangleIcon,
  ArrowRightIcon,
  BanIcon,
  CheckCircle2Icon,
  ChevronDownIcon,
  ChevronRightIcon,
  ClockIcon,
  CompassIcon,
  CrosshairIcon,
  GitBranchIcon,
  KeyRoundIcon,
  LayersIcon,
  SearchIcon,
  ShieldAlertIcon,
  ShieldCheckIcon,
  SparklesIcon,
  TargetIcon,
  XIcon,
} from "lucide-react";

import { Alert, AlertDescription, AlertTitle } from "@/components/ui/alert";
import { Badge } from "@/components/ui/badge";
import { Button } from "@/components/ui/button";
import { Card, CardAction, CardContent, CardDescription, CardHeader, CardTitle } from "@/components/ui/card";
import { Empty, EmptyDescription, EmptyHeader, EmptyMedia, EmptyTitle } from "@/components/ui/empty";
import { Input } from "@/components/ui/input";
import { Label } from "@/components/ui/label";
import { Skeleton } from "@/components/ui/skeleton";
import { Switch } from "@/components/ui/switch";
import { t } from "@/i18n";
import { formatShortDateTime } from "@/lib/format";
import { stopReasonLabel, type Tone, toneClasses, toneDot } from "@/lib/status";
import { formatRelativeTime } from "@/lib/time";
import type { ForkItem, HypothesisItem, HypothesisStatus, Run, RunDepth } from "@/lib/types";
import { cn } from "@/lib/utils";

const HYP_STATUS_FILTERS = ["all", "active", "verified", "open", "refuted", "exhausted"] as const;
type HypFilter = (typeof HYP_STATUS_FILTERS)[number];

const CVE_PATTERN = /CVE-\d{4}-\d+/gi;

function extractCveIds(...fields: Array<string | undefined>): string[] {
  const seen = new Set<string>();
  const out: string[] = [];
  for (const text of fields) {
    if (!text) continue;
    const matches = text.match(CVE_PATTERN);
    if (!matches) continue;
    for (const m of matches) {
      const upper = m.toUpperCase();
      if (!seen.has(upper)) {
        seen.add(upper);
        out.push(upper);
      }
    }
  }
  return out;
}

function isCveHypothesis(h: HypothesisItem): boolean {
  if (h.kind.toLowerCase() === "cve") return true;
  return extractCveIds(h.title, h.location).length > 0;
}

function defaultPhaseForStatus(status: Run["status"]): string {
  if (status === "queued") return "queued";
  if (status === "done") return "done";
  return "init";
}

function idleBannerText(status: Run["status"], queueBlockedReason?: string): string {
  if (status === "queued") {
    return queueBlockedReason?.trim() ? queueBlockedReason : t("Waiting in queue for an available worker slot.");
  }
  if (status === "running") {
    return t("Initializing attack surface mapping…");
  }
  return t("No active hypothesis in progress.");
}

function emptyHypothesesCopy(
  hasAnyHypotheses: boolean,
  status: Run["status"],
  queueBlockedReason?: string,
): { title: string; description: string } {
  if (hasAnyHypotheses) {
    return {
      title: t("No matching hypotheses"),
      description: t("Try clearing the status filter, search query, or CVE-only switch."),
    };
  }
  if (status === "queued") {
    return {
      title: t("Run is queued"),
      description: queueBlockedReason?.trim()
        ? queueBlockedReason
        : t("Waiting in queue for an available worker slot."),
    };
  }
  if (status === "running") {
    return {
      title: t("Initializing attack surface mapping…"),
      description: t("Hypotheses will appear here as soon as reconnaissance identifies candidate attack paths."),
    };
  }
  return {
    title: t("No hypotheses recorded yet"),
    description: t("No depth hypothesis ledger entries were recorded for this run."),
  };
}

function phaseMeta(phase: string, expansionCycle: number): { label: string; tone: Tone; icon: React.ReactNode } {
  switch (phase) {
    case "init":
      return {
        label: t("Initial mapping"),
        tone: "slate",
        icon: <CompassIcon className="size-3.5" aria-hidden="true" />,
      };
    case "exploit":
      return {
        label: t("Hypothesis deep-dive"),
        tone: "blue",
        icon: <CrosshairIcon className="size-3.5" aria-hidden="true" />,
      };
    case "expansion":
      return {
        label: t("Deep expansion · Cycle {cycle}", { cycle: Math.max(1, expansionCycle) }),
        tone: "violet",
        icon: <LayersIcon className="size-3.5" aria-hidden="true" />,
      };
    case "queued":
      return {
        label: t("Queued"),
        tone: "amber",
        icon: <ClockIcon className="size-3.5" aria-hidden="true" />,
      };
    case "done":
      return {
        label: t("Completed"),
        tone: "green",
        icon: <CheckCircle2Icon className="size-3.5" aria-hidden="true" />,
      };
    default:
      return {
        label: phase ? t(phase) : t("Unknown"),
        tone: "neutral",
        icon: <TargetIcon className="size-3.5" aria-hidden="true" />,
      };
  }
}

function hypStatusLabel(status: HypFilter): string {
  switch (status) {
    case "all":
      return t("All");
    case "active":
      return t("Active");
    case "verified":
      return t("Verified");
    case "open":
      return t("Open");
    case "refuted":
      return t("Refuted");
    case "exhausted":
      return t("Exhausted");
  }
}

function hypStatusTone(status: HypothesisStatus): Tone {
  switch (status) {
    case "verified":
      return "green";
    case "active":
      return "blue";
    case "open":
      return "amber";
    case "refuted":
      return "slate";
    case "exhausted":
      return "neutral";
  }
}

function hypAccentBarClass(status: HypothesisStatus): string {
  switch (status) {
    case "verified":
      return "bg-emerald-500";
    case "active":
      return "bg-blue-500 animate-pulse";
    case "open":
      return "bg-amber-500";
    case "refuted":
      return "bg-slate-400 dark:bg-slate-600";
    case "exhausted":
      return "bg-zinc-400 dark:bg-zinc-600";
  }
}

function HypothesisCard({ item, isCurrent }: { item: HypothesisItem; isCurrent: boolean }) {
  const [showEvidence, setShowEvidence] = React.useState(false);
  const cveIds = React.useMemo(() => extractCveIds(item.title, item.location), [item.title, item.location]);
  const tone = hypStatusTone(item.status);
  const verifiedKeyCount = item.verified_keys?.length ?? 0;

  return (
    <div
      className={cn(
        "bg-card relative overflow-hidden rounded-lg border transition-colors",
        isCurrent && "border-blue-500/40 ring-1 ring-blue-500/20",
      )}
    >
      <span aria-hidden="true" className={cn("absolute inset-y-0 left-0 w-1", hypAccentBarClass(item.status))} />
      <div className="grid gap-2 py-3 pr-3.5 pl-4">
        {/* Header row */}
        <div className="flex flex-col gap-2 sm:flex-row sm:items-start sm:justify-between">
          <div className="flex min-w-0 flex-wrap items-center gap-1.5">
            <span
              className={cn(
                "inline-flex shrink-0 items-center gap-1.5 rounded-md border px-1.5 py-0.5 text-[11px] font-medium",
                toneClasses[tone],
              )}
            >
              <span
                className={cn("size-1.5 rounded-full", toneDot[tone], item.status === "active" && "animate-pulse")}
              />
              {hypStatusLabel(item.status)}
            </span>
            <h3 className="min-w-0 text-sm leading-snug font-medium break-words">{item.title}</h3>
            {item.kind && (
              <Badge variant="secondary" className="shrink-0 font-mono text-[10px] uppercase">
                {item.kind}
              </Badge>
            )}
            {cveIds.map((cve) => (
              <Badge
                key={cve}
                variant="outline"
                className="shrink-0 border-violet-500/35 bg-violet-500/10 font-mono text-[10px] text-violet-700 dark:text-violet-300"
              >
                {cve}
              </Badge>
            ))}
          </div>

          <div className="text-muted-foreground flex shrink-0 flex-wrap items-center gap-2 font-mono text-[11px] tabular-nums">
            {verifiedKeyCount > 0 && (
              <Badge
                variant="outline"
                className="gap-1 border-emerald-500/35 bg-emerald-500/10 font-mono text-[10px] text-emerald-700 dark:text-emerald-300"
              >
                <KeyRoundIcon className="size-2.5" aria-hidden="true" />
                {t("{count} verified keys", { count: verifiedKeyCount })}
              </Badge>
            )}
            <span>{t("{count} attempts", { count: item.attempts })}</span>
            <span aria-hidden="true">·</span>
            <span title={t("Priority score")}>{t("P{score}", { score: Math.round(item.priority_score) })}</span>
            <span aria-hidden="true">·</span>
            <span title={formatShortDateTime(item.updated_at)}>{formatRelativeTime(item.updated_at)}</span>
          </div>
        </div>

        {/* Target & location */}
        {(item.target || item.location) && (
          <div className="text-muted-foreground flex min-w-0 flex-wrap items-center gap-x-2 gap-y-0.5 font-mono text-xs">
            {item.target && (
              <span className="max-w-full truncate" title={item.target}>
                {item.target}
              </span>
            )}
            {item.target && item.location && <span aria-hidden="true">·</span>}
            {item.location && (
              <span className="text-foreground/80 max-w-full truncate" title={item.location}>
                {item.location}
              </span>
            )}
          </div>
        )}

        {/* Best signal */}
        {item.best_signal && (
          <div className="rounded-md border border-emerald-500/25 bg-emerald-500/8 px-2.5 py-2 text-xs text-emerald-800 dark:text-emerald-300">
            <div className="mb-0.5 flex items-center gap-1.5 text-[11px] font-medium">
              <SparklesIcon className="size-3 shrink-0" aria-hidden="true" />
              <span>{t("Closest signal")}</span>
            </div>
            <p className="leading-relaxed break-words whitespace-pre-wrap">{item.best_signal}</p>
          </div>
        )}

        {/* Last error / rejection reason */}
        {item.last_error && (
          <div className="rounded-md border border-orange-500/30 bg-orange-500/10 px-2.5 py-2 text-xs text-orange-800 dark:text-orange-300">
            <div className="mb-0.5 flex items-center gap-1.5 text-[11px] font-medium">
              <AlertTriangleIcon className="size-3 shrink-0" aria-hidden="true" />
              <span>{t("Last rejection / blocker")}</span>
            </div>
            <p className="font-mono text-[11px] leading-relaxed break-words whitespace-pre-wrap">{item.last_error}</p>
          </div>
        )}

        {/* Optional collapsible evidence */}
        {item.evidence && (
          <div>
            <button
              type="button"
              onClick={() => setShowEvidence((v) => !v)}
              className="text-muted-foreground hover:text-foreground inline-flex items-center gap-1 text-[11px] font-medium transition-colors"
            >
              {showEvidence ? <ChevronDownIcon className="size-3" /> : <ChevronRightIcon className="size-3" />}
              {showEvidence ? t("Hide evidence") : t("Show evidence")}
            </button>
            {showEvidence && (
              <pre className="bg-muted/50 mt-1.5 max-h-48 overflow-auto rounded-md border p-2.5 font-mono text-[11px] leading-relaxed break-all whitespace-pre-wrap">
                {item.evidence}
              </pre>
            )}
          </div>
        )}
      </div>
    </div>
  );
}

function ForkRow({ fork }: { fork: ForkItem }) {
  const [expanded, setExpanded] = React.useState(false);
  const running = fork.status === "running";

  return (
    <div className="px-3.5 py-2.5 text-xs">
      <div className="flex items-start justify-between gap-2">
        <div className="min-w-0 flex-1 space-y-1">
          <div className="flex flex-wrap items-center gap-1.5">
            <span className="text-muted-foreground font-mono text-[11px]">#{fork.id}</span>
            <span
              className={cn(
                "inline-flex items-center gap-1 rounded border px-1.5 py-0.5 text-[10px] font-medium",
                running ? toneClasses.blue : toneClasses.green,
              )}
            >
              <span className={cn("size-1.5 rounded-full", running ? "animate-pulse bg-blue-500" : "bg-emerald-500")} />
              {running ? t("Running") : t("Completed")}
            </span>
            {fork.started_at && (
              <span
                className="text-muted-foreground font-mono text-[10px]"
                title={formatShortDateTime(fork.started_at)}
              >
                {formatRelativeTime(fork.ended_at ?? fork.started_at)}
              </span>
            )}
          </div>
          <p className="leading-snug font-medium break-words">{fork.question}</p>
        </div>
        {fork.summary && (
          <Button
            type="button"
            variant="ghost"
            size="xs"
            className="text-muted-foreground shrink-0 gap-1 text-[11px]"
            onClick={() => setExpanded((v) => !v)}
          >
            {expanded ? <ChevronDownIcon className="size-3" /> : <ChevronRightIcon className="size-3" />}
            {expanded ? t("Collapse") : t("Summary")}
          </Button>
        )}
      </div>
      {fork.summary && expanded && (
        <p className="text-muted-foreground bg-muted/40 mt-2 rounded-md border p-2.5 leading-relaxed break-words whitespace-pre-wrap">
          {fork.summary}
        </p>
      )}
    </div>
  );
}

export function DepthTab({
  run,
  depth,
  loading,
  onOpenLoot,
}: {
  run: Run;
  depth?: RunDepth;
  loading?: boolean;
  onOpenLoot?: () => void;
}) {
  const [statusFilter, setStatusFilter] = React.useState<HypFilter>("all");
  const [query, setQuery] = React.useState("");
  const [cveOnly, setCveOnly] = React.useState(false);
  const [expandedDeadEnds, setExpandedDeadEnds] = React.useState<Record<number, boolean>>({});

  const hypotheses = depth?.hypotheses ?? [];
  const deadEnds = depth?.dead_ends ?? [];
  const forks = depth?.forks ?? [];
  const counts = depth?.counts;

  const statusCounts = React.useMemo(() => {
    const map: Record<HypFilter, number> = {
      all: counts?.hypotheses_total ?? hypotheses.length,
      active: counts?.hypotheses_active ?? 0,
      verified: counts?.hypotheses_verified ?? 0,
      open: counts?.hypotheses_open ?? 0,
      refuted: counts?.hypotheses_refuted ?? 0,
      exhausted: counts?.hypotheses_exhausted ?? 0,
    };
    if (!counts) {
      for (const h of hypotheses) {
        if (h.status in map) map[h.status] += 1;
      }
    }
    return map;
  }, [counts, hypotheses]);

  const filteredHypotheses = React.useMemo(() => {
    const q = query.trim().toLowerCase();
    return hypotheses.filter((h) => {
      if (statusFilter !== "all" && h.status !== statusFilter) return false;
      if (cveOnly && !isCveHypothesis(h)) return false;
      if (!q) return true;
      return (
        h.title.toLowerCase().includes(q) ||
        h.target.toLowerCase().includes(q) ||
        h.kind.toLowerCase().includes(q) ||
        (h.location ?? "").toLowerCase().includes(q) ||
        (h.best_signal ?? "").toLowerCase().includes(q) ||
        (h.last_error ?? "").toLowerCase().includes(q)
      );
    });
  }, [hypotheses, statusFilter, cveOnly, query]);

  const deadEndEntries = React.useMemo(() => {
    const seen = new Map<string, number>();
    return deadEnds.map((text) => {
      const n = (seen.get(text) ?? 0) + 1;
      seen.set(text, n);
      return { key: `${text}::${n}`, text };
    });
  }, [deadEnds]);

  if (loading && !depth) {
    return (
      <div className="grid gap-4">
        <Skeleton className="h-24 rounded-xl" />
        <div className="grid grid-cols-2 gap-3 lg:grid-cols-4">
          <Skeleton className="h-20 rounded-xl" />
          <Skeleton className="h-20 rounded-xl" />
          <Skeleton className="h-20 rounded-xl" />
          <Skeleton className="h-20 rounded-xl" />
        </div>
        <Skeleton className="h-64 rounded-xl" />
      </div>
    );
  }

  const totalHyp = counts?.hypotheses_total ?? hypotheses.length;
  const activeHyp = counts?.hypotheses_active ?? statusCounts.active;
  const verifiedHyp = counts?.hypotheses_verified ?? statusCounts.verified;
  const openHyp = counts?.hypotheses_open ?? statusCounts.open;
  const refutedHyp = counts?.hypotheses_refuted ?? statusCounts.refuted;
  const exhaustedHyp = counts?.hypotheses_exhausted ?? statusCounts.exhausted;
  const refutedRate = totalHyp > 0 ? Math.round((refutedHyp / totalHyp) * 100) : 0;

  const verifiedPct = totalHyp > 0 ? (verifiedHyp / totalHyp) * 100 : 0;
  const activePct = totalHyp > 0 ? (activeHyp / totalHyp) * 100 : 0;
  const openPct = totalHyp > 0 ? (openHyp / totalHyp) * 100 : 0;
  const closedPct = totalHyp > 0 ? ((refutedHyp + exhaustedHyp) / totalHyp) * 100 : 0;

  const phase = phaseMeta(depth?.phase ?? defaultPhaseForStatus(run.status), depth?.expansion_cycle ?? 0);
  const queueBlockedReason = depth?.queue_blocked_reason;
  const emptyHyp = emptyHypothesesCopy(hypotheses.length > 0, run.status, queueBlockedReason);

  return (
    <div className="grid min-w-0 grid-cols-1 gap-4 [&>*]:min-w-0">
      {/* Phase banner + active hypothesis */}
      <Card size="sm">
        <CardContent className="flex flex-col gap-3 sm:flex-row sm:items-center sm:justify-between">
          <div className="min-w-0 space-y-1.5">
            <div className="flex flex-wrap items-center gap-2">
              <span
                className={cn(
                  "inline-flex items-center gap-1.5 rounded-md border px-2 py-0.5 text-xs font-medium",
                  toneClasses[phase.tone],
                )}
              >
                {phase.icon}
                {phase.label}
              </span>
              {depth && depth.expansion_cycle > 0 && depth.phase !== "expansion" && (
                <Badge variant="outline" className="font-mono text-[11px]">
                  {t("Expansion cycle {cycle}", { cycle: depth.expansion_cycle })}
                </Badge>
              )}
              {depth?.is_cve_focused && (
                <Badge
                  variant="outline"
                  className="gap-1 border-violet-500/40 bg-violet-500/12 text-xs font-medium text-violet-700 dark:text-violet-300"
                >
                  <ShieldAlertIcon className="size-3" aria-hidden="true" />
                  {t("CVE-focused")}
                </Badge>
              )}
            </div>

            {(depth?.current_hypothesis_title ?? depth?.current_hypothesis) ? (
              <div className="flex min-w-0 items-center gap-2 text-xs">
                <span className="size-2 shrink-0 animate-pulse rounded-full bg-blue-500" aria-hidden="true" />
                <span className="text-muted-foreground shrink-0">{t("Currently investigating")}:</span>
                <span
                  className="truncate font-medium"
                  title={depth.current_hypothesis_title ?? depth.current_hypothesis}
                >
                  {depth.current_hypothesis_title ?? depth.current_hypothesis}
                </span>
                {depth.current_hypothesis_id && (
                  <Badge variant="secondary" className="hidden shrink-0 font-mono text-[10px] sm:inline-flex">
                    {depth.current_hypothesis_id}
                  </Badge>
                )}
              </div>
            ) : (
              <p className="text-muted-foreground text-xs">{idleBannerText(run.status, queueBlockedReason)}</p>
            )}
          </div>

          {depth?.updated_at && (
            <span
              className="text-muted-foreground shrink-0 font-mono text-[11px] whitespace-nowrap"
              title={formatShortDateTime(depth.updated_at)}
            >
              {t("Updated {time}", { time: formatRelativeTime(depth.updated_at) })}
            </span>
          )}
        </CardContent>
      </Card>

      {run.status === "queued" && queueBlockedReason && (
        <Alert className="border-amber-500/40 bg-amber-500/10 text-amber-800 dark:text-amber-300">
          <AlertTriangleIcon className="size-4" />
          <AlertTitle>{t("Queue blocked")}</AlertTitle>
          <AlertDescription className="text-xs">{queueBlockedReason}</AlertDescription>
        </Alert>
      )}

      {/* Watchdog status card */}
      {depth?.stagnation &&
        (() => {
          const st = depth.stagnation;
          const warn =
            st.idle_minutes >= 30 ||
            st.consec_timeouts >= 3 ||
            st.consec_backend_errors >= 3 ||
            Boolean(st.exit_reason);
          return (
            <Card size="sm" className={cn(warn && "border-amber-500/40 bg-amber-500/5")}>
              <CardContent className="grid gap-2.5 text-xs">
                <div className="flex flex-wrap items-center justify-between gap-2">
                  <div className="flex flex-wrap items-center gap-2">
                    <span
                      className={cn(
                        "inline-flex items-center gap-1.5 rounded-md border px-2 py-0.5 text-[11px] font-medium",
                        warn ? toneClasses.amber : toneClasses.green,
                      )}
                    >
                      <span className={cn("size-1.5 rounded-full", warn ? "bg-amber-500" : "bg-emerald-500")} />
                      {t("Watchdog")}
                      {": "}
                      {st.exit_reason
                        ? stopReasonLabel(st.exit_reason)
                        : warn
                          ? t("Nearing graceful exit")
                          : t("Progressing normally")}
                    </span>
                    <span className="text-muted-foreground font-mono">
                      {t("{min} min since last progress", { min: Math.round(st.idle_minutes) })}
                    </span>
                  </div>
                  <span className="text-muted-foreground font-mono text-[11px]">
                    {t("{count} progress signals", { count: st.progress_signals })}
                  </span>
                </div>
                <div className="grid grid-cols-2 gap-2 sm:grid-cols-4">
                  <div className="bg-background/60 rounded-md border px-2.5 py-1.5">
                    <p className="text-muted-foreground text-[11px]">{t("Last progress")}</p>
                    <p
                      className="mt-0.5 font-mono font-medium"
                      title={st.last_progress_at ? formatShortDateTime(st.last_progress_at) : undefined}
                    >
                      {st.last_progress_at ? formatRelativeTime(st.last_progress_at) : "—"}
                    </p>
                  </div>
                  <div className="bg-background/60 rounded-md border px-2.5 py-1.5">
                    <p className="text-muted-foreground text-[11px]">{t("Last nudge")}</p>
                    <p
                      className="mt-0.5 font-mono font-medium"
                      title={st.last_nudge_at ? formatShortDateTime(st.last_nudge_at) : undefined}
                    >
                      {st.last_nudge_at ? formatRelativeTime(st.last_nudge_at) : "—"}
                    </p>
                  </div>
                  <div className="bg-background/60 rounded-md border px-2.5 py-1.5">
                    <p className="text-muted-foreground text-[11px]">{t("Consecutive timeouts")}</p>
                    <p
                      className={cn(
                        "mt-0.5 font-mono font-medium tabular-nums",
                        st.consec_timeouts >= 3 && "text-amber-600 dark:text-amber-400",
                      )}
                    >
                      {st.consec_timeouts}
                    </p>
                  </div>
                  <div className="bg-background/60 rounded-md border px-2.5 py-1.5">
                    <p className="text-muted-foreground text-[11px]">{t("Consecutive backend errors")}</p>
                    <p
                      className={cn(
                        "mt-0.5 font-mono font-medium tabular-nums",
                        st.consec_backend_errors >= 3 && "text-amber-600 dark:text-amber-400",
                      )}
                    >
                      {st.consec_backend_errors}
                    </p>
                  </div>
                </div>
              </CardContent>
            </Card>
          );
        })()}

      {/* KPI cards */}
      <div className="grid grid-cols-2 gap-3 lg:grid-cols-4">
        <Card size="sm">
          <CardContent className="grid gap-2">
            <div className="flex items-center justify-between text-xs">
              <span className="text-muted-foreground">{t("Hypotheses")}</span>
              <span className="text-muted-foreground font-mono text-[11px] tabular-nums">
                {t("Refuted {rate}%", { rate: refutedRate })}
              </span>
            </div>
            <div className="flex items-baseline gap-2">
              <span className="font-mono text-xl font-semibold tabular-nums">{totalHyp}</span>
              <span className="text-muted-foreground truncate text-[11px] tabular-nums">
                {t("{verified} verified · {active} active · {open} open", {
                  verified: verifiedHyp,
                  active: activeHyp,
                  open: openHyp,
                })}
              </span>
            </div>
            <div className="bg-muted flex h-1.5 w-full overflow-hidden rounded-full">
              {verifiedPct > 0 && <div className="bg-emerald-500" style={{ width: `${verifiedPct}%` }} />}
              {activePct > 0 && <div className="bg-blue-500" style={{ width: `${activePct}%` }} />}
              {openPct > 0 && <div className="bg-amber-500" style={{ width: `${openPct}%` }} />}
              {closedPct > 0 && <div className="bg-slate-400 dark:bg-slate-600" style={{ width: `${closedPct}%` }} />}
            </div>
          </CardContent>
        </Card>

        <Card size="sm">
          <CardContent className="grid gap-1.5">
            <div className="flex items-center justify-between text-xs">
              <span className="text-muted-foreground">{t("Verified loot")}</span>
              <ShieldCheckIcon
                className={cn(
                  "size-3.5",
                  (counts?.verified_loot ?? 0) > 0 ? "text-emerald-500" : "text-muted-foreground",
                )}
                aria-hidden="true"
              />
            </div>
            <div className="flex items-baseline justify-between gap-2">
              <span
                className={cn(
                  "font-mono text-xl font-semibold tabular-nums",
                  (counts?.verified_loot ?? 0) > 0 && "text-emerald-600 dark:text-emerald-400",
                )}
              >
                {counts?.verified_loot ?? 0}
              </span>
              {onOpenLoot && (counts?.verified_loot ?? 0) > 0 && (
                <button
                  type="button"
                  onClick={onOpenLoot}
                  className="text-primary inline-flex items-center gap-0.5 text-[11px] font-medium hover:underline"
                >
                  {t("Inspect")}
                  <ArrowRightIcon className="size-3" />
                </button>
              )}
            </div>
            <p className="text-muted-foreground text-[11px] tabular-nums">
              {t("{count} CVE hypotheses", { count: counts?.cve_hypotheses ?? 0 })}
            </p>
          </CardContent>
        </Card>

        <Card size="sm">
          <CardContent className="grid gap-1.5">
            <div className="flex items-center justify-between text-xs">
              <span className="text-muted-foreground">{t("Dead ends")}</span>
              <BanIcon className="text-muted-foreground size-3.5" aria-hidden="true" />
            </div>
            <span className="font-mono text-xl font-semibold tabular-nums">{counts?.dead_ends ?? deadEnds.length}</span>
            <p className="text-muted-foreground text-[11px]">{t("Ruled out paths")}</p>
          </CardContent>
        </Card>

        <Card size="sm">
          <CardContent className="grid gap-1.5">
            <div className="flex items-center justify-between text-xs">
              <span className="text-muted-foreground">{t("Recon forks")}</span>
              <GitBranchIcon
                className={cn("size-3.5", (counts?.forks_running ?? 0) > 0 ? "text-blue-500" : "text-muted-foreground")}
                aria-hidden="true"
              />
            </div>
            <div className="flex items-baseline gap-2">
              <span className="font-mono text-xl font-semibold tabular-nums">
                {(counts?.forks_running ?? 0) + (counts?.forks_done ?? 0)}
              </span>
              {(counts?.forks_running ?? 0) > 0 && (
                <Badge
                  variant="outline"
                  className="gap-1 border-blue-500/30 bg-blue-500/10 font-mono text-[10px] text-blue-700 dark:text-blue-300"
                >
                  <span className="size-1.5 animate-pulse rounded-full bg-blue-500" />
                  {t("{count} running", { count: counts?.forks_running ?? 0 })}
                </Badge>
              )}
            </div>
            <p className="text-muted-foreground text-[11px] tabular-nums">
              {t("{done} completed", { done: counts?.forks_done ?? 0 })}
            </p>
          </CardContent>
        </Card>
      </div>

      {/* Hypothesis Board */}
      <Card>
        <CardHeader className="gap-3">
          <div className="flex flex-wrap items-center justify-between gap-2">
            <div className="flex items-center gap-2">
              <CardTitle className="text-base">{t("Hypothesis board")}</CardTitle>
              <Badge variant="secondary" className="font-mono text-xs tabular-nums">
                {filteredHypotheses.length === hypotheses.length
                  ? hypotheses.length
                  : `${filteredHypotheses.length} / ${hypotheses.length}`}
              </Badge>
            </div>
            <div className="flex items-center gap-2 text-xs">
              <Switch id="depth-cve-only" checked={cveOnly} onCheckedChange={setCveOnly} />
              <Label htmlFor="depth-cve-only" className="text-muted-foreground cursor-pointer font-normal">
                {t("CVE hypotheses only")}
              </Label>
            </div>
          </div>

          <div className="flex min-w-0 flex-col gap-2.5 sm:flex-row sm:items-center sm:justify-between">
            <div className="flex min-w-0 items-center gap-1 overflow-x-auto pb-1 sm:pb-0">
              {HYP_STATUS_FILTERS.map((st) => {
                const active = statusFilter === st;
                const count = statusCounts[st];
                return (
                  <button
                    key={st}
                    type="button"
                    onClick={() => setStatusFilter(st)}
                    className={cn(
                      "focus-visible:outline-ring inline-flex shrink-0 items-center gap-1.5 rounded-md border px-2.5 py-1 text-xs font-medium transition-colors focus-visible:outline-2",
                      active
                        ? "border-primary bg-primary text-primary-foreground"
                        : "border-border bg-background text-muted-foreground hover:bg-muted/60 hover:text-foreground",
                    )}
                  >
                    <span>{hypStatusLabel(st)}</span>
                    <span
                      className={cn(
                        "font-mono text-[11px] tabular-nums",
                        active ? "opacity-80" : "text-muted-foreground",
                      )}
                    >
                      {count}
                    </span>
                  </button>
                );
              })}
            </div>

            <div className="relative w-full sm:w-64">
              <SearchIcon
                className="text-muted-foreground pointer-events-none absolute top-1/2 left-2.5 size-3.5 -translate-y-1/2"
                aria-hidden="true"
              />
              <Input
                value={query}
                onChange={(e) => setQuery(e.target.value)}
                placeholder={t("Search hypotheses, CVE, location…")}
                aria-label={t("Search hypotheses, CVE, location…")}
                className="h-8 pr-7 pl-8 text-xs"
              />
              {query && (
                <button
                  type="button"
                  onClick={() => setQuery("")}
                  aria-label={t("Clear")}
                  className="text-muted-foreground hover:text-foreground absolute top-1/2 right-2 -translate-y-1/2"
                >
                  <XIcon className="size-3.5" />
                </button>
              )}
            </div>
          </div>
        </CardHeader>

        <CardContent>
          {filteredHypotheses.length === 0 ? (
            <Empty className="border py-10">
              <EmptyHeader>
                <EmptyMedia variant="icon">{run.status === "queued" ? <ClockIcon /> : <TargetIcon />}</EmptyMedia>
                <EmptyTitle>{emptyHyp.title}</EmptyTitle>
                <EmptyDescription>{emptyHyp.description}</EmptyDescription>
              </EmptyHeader>
              {hypotheses.length > 0 && (
                <Button
                  type="button"
                  size="sm"
                  variant="outline"
                  onClick={() => {
                    setStatusFilter("all");
                    setQuery("");
                    setCveOnly(false);
                  }}
                >
                  {t("Reset filters")}
                </Button>
              )}
            </Empty>
          ) : (
            <div className="grid gap-2.5">
              {filteredHypotheses.map((h) => (
                <HypothesisCard key={h.id} item={h} isCurrent={depth?.current_hypothesis_id === h.id} />
              ))}
            </div>
          )}
        </CardContent>
      </Card>

      {/* Bottom 2-column grid: Recon Forks & Dead Ends */}
      <div className="grid min-w-0 grid-cols-1 gap-4 lg:grid-cols-2 [&>*]:min-w-0">
        {/* Recon Forks */}
        <Card className="min-w-0">
          <CardHeader>
            <CardTitle className="flex items-center gap-2 text-base">
              <GitBranchIcon className="size-4" aria-hidden="true" />
              {t("Recon forks")}
              <Badge variant="secondary" className="font-mono text-xs tabular-nums">
                {forks.length}
              </Badge>
            </CardTitle>
            <CardDescription>{t("Parallel side-investigations dispatched by the worker.")}</CardDescription>
          </CardHeader>
          <CardContent>
            {forks.length === 0 ? (
              <p className="text-muted-foreground py-6 text-center text-xs">{t("No recon forks dispatched yet.")}</p>
            ) : (
              <div className="max-h-[420px] divide-y overflow-y-auto rounded-lg border">
                {forks.map((fork) => (
                  <ForkRow key={fork.id} fork={fork} />
                ))}
              </div>
            )}
          </CardContent>
        </Card>

        {/* Dead Ends */}
        <Card className="min-w-0">
          <CardHeader>
            <CardTitle className="flex items-center gap-2 text-base">
              <BanIcon className="size-4" aria-hidden="true" />
              {t("Dead ends")}
              <Badge variant="secondary" className="font-mono text-xs tabular-nums">
                {deadEnds.length}
              </Badge>
            </CardTitle>
            <CardDescription>{t("Ruled-out attempts and failure summaries to avoid repeated work.")}</CardDescription>
            {deadEnds.length > 0 && (
              <CardAction>
                <Button
                  type="button"
                  size="xs"
                  variant="ghost"
                  onClick={() => {
                    const anyOpen = Object.values(expandedDeadEnds).some(Boolean);
                    if (anyOpen) {
                      setExpandedDeadEnds({});
                    } else {
                      const next: Record<number, boolean> = {};
                      deadEnds.forEach((_, i) => {
                        next[i] = true;
                      });
                      setExpandedDeadEnds(next);
                    }
                  }}
                >
                  {Object.values(expandedDeadEnds).some(Boolean) ? t("Collapse all") : t("Expand all")}
                </Button>
              </CardAction>
            )}
          </CardHeader>
          <CardContent>
            {deadEnds.length === 0 ? (
              <p className="text-muted-foreground py-6 text-center text-xs">{t("No dead ends recorded yet.")}</p>
            ) : (
              <div className="max-h-[420px] divide-y overflow-y-auto rounded-lg border">
                {deadEndEntries.map((entry, idx) => {
                  const isExpanded = Boolean(expandedDeadEnds[idx]);
                  return (
                    <button
                      key={entry.key}
                      type="button"
                      onClick={() => setExpandedDeadEnds((prev) => ({ ...prev, [idx]: !prev[idx] }))}
                      className="hover:bg-muted/40 focus-visible:outline-ring flex w-full items-start gap-2 px-3 py-2 text-left text-xs transition-colors focus-visible:outline-2"
                    >
                      {isExpanded ? (
                        <ChevronDownIcon className="text-muted-foreground mt-0.5 size-3.5 shrink-0" />
                      ) : (
                        <ChevronRightIcon className="text-muted-foreground mt-0.5 size-3.5 shrink-0" />
                      )}
                      <span
                        className={cn(
                          "min-w-0 flex-1 leading-relaxed break-words",
                          !isExpanded && "text-muted-foreground line-clamp-1",
                        )}
                      >
                        {entry.text}
                      </span>
                    </button>
                  );
                })}
              </div>
            )}
          </CardContent>
        </Card>
      </div>
    </div>
  );
}
