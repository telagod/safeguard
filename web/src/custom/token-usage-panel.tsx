"use client";

import * as React from "react";

import Link from "next/link";

import { ActivityIcon, ArrowUpRightIcon, ClockIcon, CoinsIcon, LayersIcon, ZapIcon } from "lucide-react";
import { Bar, BarChart, CartesianGrid, XAxis, YAxis } from "recharts";

import { Badge } from "@/components/ui/badge";
import { Card } from "@/components/ui/card";
import { type ChartConfig, ChartContainer, ChartTooltip } from "@/components/ui/chart";
import { Progress } from "@/components/ui/progress";
import { Tabs, TabsContent, TabsList, TabsTrigger } from "@/components/ui/tabs";
import { t } from "@/i18n";
import { api } from "@/lib/api";
import { setVisibleInterval } from "@/lib/polling";
import type {
  LLMProfile,
  TokenUsageBucket,
  TokenUsageDimension,
  TokenUsageOverview,
  TokenUsageRange,
  TokenUsageSummary,
} from "@/lib/types";
import { cn } from "@/lib/utils";

import {
  buildProfileFilterOptions,
  formatBucketAxisLabel,
  formatBucketTooltipLabel,
  formatCompactCount,
  formatCompactTokens,
  formatEur,
  formatLatencyMs,
  profileToFilterParam,
  safePct,
} from "./token-usage-helpers";

const tokenTrendChartConfig = {
  uncached_input: { label: t("Uncached input"), color: "hsl(217 91% 60%)" },
  cache_write_tokens: { label: t("Cache write"), color: "hsl(38 92% 50%)" },
  cache_read_tokens: { label: t("Cache read"), color: "hsl(160 60% 45%)" },
  output_tokens: { label: t("Output"), color: "hsl(263 70% 60%)" },
} satisfies ChartConfig;

const RANGE_OPTIONS: ReadonlyArray<{ value: TokenUsageRange; label: string }> = [
  { value: "24h", label: t("24h") },
  { value: "7d", label: t("7d") },
  { value: "30d", label: t("30d") },
  { value: "90d", label: t("3mo") },
  { value: "365d", label: t("1y") },
  { value: "all", label: t("All") },
];

const EMPTY_SUMMARY: TokenUsageSummary = {
  total_tokens: 0,
  input_tokens: 0,
  uncached_input: 0,
  output_tokens: 0,
  cache_read_tokens: 0,
  cache_write_tokens: 0,
  cache_hit_rate: 0,
  calls: 0,
  error_calls: 0,
  tasks: 0,
  avg_latency_ms: 0,
};

function roleLabel(role: string): string {
  switch (role) {
    case "worker":
      return t("Worker");
    case "planner":
      return t("Planner");
    case "judge":
      return t("Judge");
    case "compactor":
      return t("Compactor");
    case "goals":
      return t("Goals");
    case "main":
    case "mainagent":
      return t("Main agent");
    case "other":
    case "":
      return t("Other");
    default:
      return role;
  }
}

function roleBadgeClass(role: string): string {
  switch (role) {
    case "worker":
      return "border-blue-500/20 bg-blue-500/10 text-blue-400";
    case "planner":
      return "border-violet-500/20 bg-violet-500/10 text-violet-400";
    case "judge":
      return "border-amber-500/20 bg-amber-500/10 text-amber-400";
    case "compactor":
      return "border-emerald-500/20 bg-emerald-500/10 text-emerald-400";
    case "goals":
      return "border-indigo-500/20 bg-indigo-500/10 text-indigo-400";
    case "main":
    case "mainagent":
      return "border-cyan-500/20 bg-cyan-500/10 text-cyan-400";
    default:
      return "border-border bg-muted/40 text-muted-foreground";
  }
}

function roleBarClass(role: string): string {
  switch (role) {
    case "planner":
      return "bg-violet-500";
    case "judge":
      return "bg-amber-500";
    case "compactor":
      return "bg-emerald-500";
    case "main":
    case "mainagent":
      return "bg-cyan-500";
    default:
      return "bg-blue-500";
  }
}

function cacheRateTone(pct: number): string {
  if (pct >= 60) return "text-emerald-400";
  if (pct >= 30) return "text-blue-400";
  return "text-amber-400";
}

function cacheProgressTone(pct: number): string {
  if (pct >= 60) return "[&_[data-slot=progress-indicator]]:bg-emerald-500";
  if (pct >= 30) return "[&_[data-slot=progress-indicator]]:bg-blue-500";
  return "[&_[data-slot=progress-indicator]]:bg-amber-500";
}

interface TokenTooltipProps {
  active?: boolean;
  payload?: ReadonlyArray<{ payload?: TokenUsageBucket }>;
  granularity: "hour" | "day";
  hasCacheWrite: boolean;
  chartMode: "total" | "billable";
}

function TokenChartTooltip({ active, payload, granularity, hasCacheWrite, chartMode }: TokenTooltipProps) {
  const bucket = active && payload && payload.length > 0 ? payload[0]?.payload : undefined;
  if (!bucket) return null;

  const billable = bucket.uncached_input + bucket.cache_write_tokens + bucket.output_tokens;
  const totalInput = bucket.uncached_input + bucket.cache_read_tokens + bucket.cache_write_tokens;
  const hitPct = safePct(bucket.cache_read_tokens, totalInput);

  return (
    <div className="min-w-44 rounded-lg border border-border/60 bg-background/95 px-3 py-2 text-[11px] shadow-xl backdrop-blur-sm">
      <div className="mb-1.5 flex items-center justify-between gap-4 border-border/50 border-b pb-1 font-mono text-[10px]">
        <span className="font-semibold text-foreground">{formatBucketTooltipLabel(bucket.ts, granularity)}</span>
        <span className="text-muted-foreground">{t("{count} calls", { count: bucket.calls })}</span>
      </div>
      <div className="flex flex-col gap-1">
        <div className="flex items-center justify-between gap-4">
          <span className="text-muted-foreground">{chartMode === "billable" ? t("Active tokens") : t("Total")}</span>
          <span className="font-mono font-semibold tabular-nums">
            {formatCompactTokens(chartMode === "billable" ? billable : bucket.total_tokens)}
          </span>
        </div>
        <div className="flex items-center justify-between gap-4">
          <span className="flex items-center gap-1.5 text-muted-foreground">
            <span
              className="inline-block size-2 rounded-sm"
              style={{ background: tokenTrendChartConfig.uncached_input.color }}
            />
            {t("Uncached input")}
          </span>
          <span className="font-mono text-blue-400 tabular-nums">{formatCompactTokens(bucket.uncached_input)}</span>
        </div>
        <div className="flex items-center justify-between gap-4">
          <span className="flex items-center gap-1.5 text-muted-foreground">
            <span
              className="inline-block size-2 rounded-sm"
              style={{ background: tokenTrendChartConfig.cache_read_tokens.color }}
            />
            {t("Cache read")}
          </span>
          <span className="font-mono text-emerald-400 tabular-nums">
            {formatCompactTokens(bucket.cache_read_tokens)} ({hitPct.toFixed(0)}%)
          </span>
        </div>
        {hasCacheWrite && (
          <div className="flex items-center justify-between gap-4">
            <span className="flex items-center gap-1.5 text-muted-foreground">
              <span
                className="inline-block size-2 rounded-sm"
                style={{ background: tokenTrendChartConfig.cache_write_tokens.color }}
              />
              {t("Cache write")}
            </span>
            <span className="font-mono text-amber-400 tabular-nums">
              {formatCompactTokens(bucket.cache_write_tokens)}
            </span>
          </div>
        )}
        <div className="flex items-center justify-between gap-4">
          <span className="flex items-center gap-1.5 text-muted-foreground">
            <span
              className="inline-block size-2 rounded-sm"
              style={{ background: tokenTrendChartConfig.output_tokens.color }}
            />
            {t("Output")}
          </span>
          <span className="font-mono text-violet-400 tabular-nums">{formatCompactTokens(bucket.output_tokens)}</span>
        </div>
        {bucket.error_calls > 0 && (
          <div className="mt-0.5 flex items-center justify-between gap-4 border-border/40 border-t pt-1 text-[10px]">
            <span className="text-muted-foreground">{t("Errors")}</span>
            <span className="font-mono font-semibold text-amber-400 tabular-nums">{bucket.error_calls}</span>
          </div>
        )}
      </div>
    </div>
  );
}

interface DimensionListProps {
  items: TokenUsageDimension[];
  mode: "role" | "model" | "profile";
  grandTotal: number;
  selectedProfile?: string;
  onSelectProfile?: (profileParam: string) => void;
}

function DimensionList({ items, mode, grandTotal, selectedProfile, onSelectProfile }: DimensionListProps) {
  if (items.length === 0) {
    return (
      <div className="flex h-[212px] items-center justify-center rounded-md border border-dashed text-muted-foreground text-xs">
        {t("No data")}
      </div>
    );
  }

  const maxTokens = Math.max(...items.map((item) => item.total_tokens), 1);

  return (
    <div className="flex max-h-[212px] flex-col gap-2 overflow-y-auto pr-1">
      {items.map((item) => {
        const barPct = safePct(item.total_tokens, maxTokens);
        const sharePct = safePct(item.total_tokens, grandTotal);
        const costLabel = formatEur(item.cost_eur);
        const profileParam = mode === "profile" ? profileToFilterParam(item.key) : undefined;
        const isSelected = mode === "profile" && selectedProfile !== undefined && selectedProfile === profileParam;

        const rowInner = (
          <>
            <div className="flex items-center justify-between gap-2 text-[11px]">
              <div className="flex min-w-0 items-center gap-1.5">
                {mode === "role" ? (
                  <span
                    className={cn("shrink-0 rounded border px-1.5 py-0 font-mono text-[9px]", roleBadgeClass(item.key))}
                  >
                    {roleLabel(item.key)}
                  </span>
                ) : (
                  <span className="truncate font-medium font-mono" title={item.key || t("Unassigned")}>
                    {item.key === "" ? t("Unassigned") : item.key}
                  </span>
                )}
                {costLabel && (
                  <Badge variant="outline" className="shrink-0 px-1 py-0 font-mono text-[9px] text-emerald-400">
                    {costLabel}
                  </Badge>
                )}
              </div>
              <div className="flex shrink-0 items-center gap-1.5 font-mono text-[10px] tabular-nums">
                <span className="text-muted-foreground">{sharePct.toFixed(sharePct >= 10 ? 0 : 1)}%</span>
                <span className="font-semibold text-foreground" title={item.total_tokens.toLocaleString()}>
                  {formatCompactTokens(item.total_tokens)}
                </span>
              </div>
            </div>

            <div className="my-1.5 h-1.5 overflow-hidden rounded-full bg-muted">
              <div
                className={cn(
                  "h-full rounded-full transition-all duration-300",
                  mode === "role" ? roleBarClass(item.key) : "bg-blue-500",
                )}
                style={{ width: `${barPct}%` }}
              />
            </div>

            <div className="flex flex-wrap items-center justify-between gap-2 text-[10px] text-muted-foreground tabular-nums">
              <span>
                {t("{count} calls", { count: formatCompactCount(item.calls) })} ·{" "}
                <span className={cacheRateTone(item.cache_hit_rate)}>
                  {t("Cache {pct}%", { pct: item.cache_hit_rate.toFixed(0) })}
                </span>
              </span>
              <span className="font-mono">
                {t("Out {output}", { output: formatCompactTokens(item.output_tokens) })} ·{" "}
                {formatLatencyMs(item.avg_latency_ms)}
                {item.error_calls > 0 ? (
                  <span className="ml-1 text-amber-400">· {t("{count} errors", { count: item.error_calls })}</span>
                ) : null}
              </span>
            </div>
          </>
        );

        if (mode === "profile" && onSelectProfile && profileParam !== undefined) {
          return (
            <button
              type="button"
              key={`profile-${item.key}`}
              onClick={() => onSelectProfile(selectedProfile === profileParam ? "" : profileParam)}
              className={cn(
                "w-full rounded-md border px-2.5 py-2 text-left transition-colors",
                isSelected ? "border-foreground/40 bg-muted/40" : "bg-background/60 hover:bg-muted/35",
              )}
            >
              {rowInner}
            </button>
          );
        }

        return (
          <div key={`${mode}-${item.key}`} className="rounded-md border bg-background/60 px-2.5 py-2">
            {rowInner}
          </div>
        );
      })}
    </div>
  );
}

export interface TokenUsagePanelProps {
  llmProfiles: LLMProfile[];
  onAllTimeChange?: (summary: TokenUsageSummary) => void;
}

export function TokenUsagePanel({ llmProfiles, onAllTimeChange }: TokenUsagePanelProps) {
  const [range, setRange] = React.useState<TokenUsageRange>("7d");
  const [profile, setProfile] = React.useState<string>("");
  const [chartMode, setChartMode] = React.useState<"total" | "billable">("total");
  const [data, setData] = React.useState<TokenUsageOverview | null>(null);
  const [error, setError] = React.useState(false);

  const onAllTimeRef = React.useRef(onAllTimeChange);
  onAllTimeRef.current = onAllTimeChange;

  React.useEffect(() => {
    let alive = true;
    let loading = false;

    const load = async () => {
      if (loading) return;
      loading = true;
      try {
        const res = await api.tokenUsageOverview(range, profile);
        if (!alive) return;
        setData(res);
        setError(false);
        if (res?.all_time) {
          onAllTimeRef.current?.(res.all_time);
        }
      } catch {
        if (alive) setError(true);
      } finally {
        loading = false;
      }
    };

    void load();
    const stop = setVisibleInterval(load, 15000);
    return () => {
      alive = false;
      stop();
    };
  }, [range, profile]);

  const summary = data?.summary ?? EMPTY_SUMMARY;
  const series = React.useMemo(() => (Array.isArray(data?.series) ? data.series : []), [data?.series]);
  const profiles = React.useMemo(() => (Array.isArray(data?.profiles) ? data.profiles : []), [data?.profiles]);
  const byModel = React.useMemo(() => (Array.isArray(data?.by_model) ? data.by_model : []), [data?.by_model]);
  const byWorker = React.useMemo(() => (Array.isArray(data?.by_worker) ? data.by_worker : []), [data?.by_worker]);

  const granularity = data?.granularity ?? (range === "24h" ? "hour" : "day");
  const profileOptions = React.useMemo(() => buildProfileFilterOptions(llmProfiles, profiles), [llmProfiles, profiles]);

  const hasCacheWrite = React.useMemo(
    () => summary.cache_write_tokens > 0 || series.some((b) => b.cache_write_tokens > 0),
    [summary.cache_write_tokens, series],
  );
  const hasSeriesData = React.useMemo(() => series.some((b) => b.total_tokens > 0), [series]);

  const activeTokens = summary.uncached_input + summary.cache_write_tokens + summary.output_tokens;
  const summaryCost = formatEur(summary.cost_eur);
  const profilesGrandTotal = React.useMemo(() => profiles.reduce((acc, p) => acc + p.total_tokens, 0), [profiles]);

  const miniSegments = React.useMemo(() => {
    const segs = [
      { key: "uncached", value: summary.uncached_input, color: tokenTrendChartConfig.uncached_input.color },
      ...(hasCacheWrite
        ? [
            {
              key: "cacheWrite",
              value: summary.cache_write_tokens,
              color: tokenTrendChartConfig.cache_write_tokens.color,
            },
          ]
        : []),
      { key: "cacheRead", value: summary.cache_read_tokens, color: tokenTrendChartConfig.cache_read_tokens.color },
      { key: "output", value: summary.output_tokens, color: tokenTrendChartConfig.output_tokens.color },
    ];
    const sum = segs.reduce((acc, s) => acc + Math.max(0, s.value), 0);
    return segs.map((s) => ({ ...s, pct: sum > 0 ? safePct(s.value, sum) : 0 }));
  }, [
    summary.uncached_input,
    summary.cache_write_tokens,
    summary.cache_read_tokens,
    summary.output_tokens,
    hasCacheWrite,
  ]);

  return (
    <Card className="p-4">
      {/* Header */}
      <div className="mb-3 flex flex-wrap items-center justify-between gap-2">
        <div className="flex flex-wrap items-center gap-2">
          <div className="flex items-center gap-1.5 font-semibold text-xs">
            <ZapIcon className="size-3.5 text-muted-foreground" />
            {t("LLM token usage")}
          </div>
          {summaryCost && (
            <Badge
              variant="outline"
              className="border-emerald-500/30 bg-emerald-500/10 font-mono text-[10px] text-emerald-400"
            >
              {summaryCost}
            </Badge>
          )}
          {summary.error_calls > 0 && (
            <Badge
              variant="outline"
              className="border-amber-500/30 bg-amber-500/10 font-mono text-[10px] text-amber-400"
            >
              {t("{count} errors", { count: summary.error_calls })}
            </Badge>
          )}
        </div>

        <div className="flex flex-wrap items-center gap-2">
          <div className="flex gap-0.5 rounded-md border bg-muted/30 p-0.5">
            {RANGE_OPTIONS.map((opt) => (
              <button
                type="button"
                key={opt.value}
                onClick={() => setRange(opt.value)}
                className={cn(
                  "rounded px-2 py-0.5 font-medium text-[10px] transition-colors",
                  range === opt.value
                    ? "bg-background text-foreground shadow-sm"
                    : "text-muted-foreground hover:text-foreground",
                )}
              >
                {opt.label}
              </button>
            ))}
          </div>

          <Link
            href="/function/llm-records"
            className="flex items-center gap-0.5 text-[10px] text-muted-foreground transition-colors hover:text-foreground"
          >
            {t("Records")}
            <ArrowUpRightIcon className="size-3" />
          </Link>
        </div>
      </div>

      {/* Profile filter strip */}
      {profileOptions.length > 0 && (
        <div className="mb-3 flex flex-wrap items-center gap-1">
          <button
            type="button"
            onClick={() => setProfile("")}
            className={cn(
              "rounded-md px-2.5 py-1 font-medium text-[10px] transition-colors",
              profile === ""
                ? "bg-foreground text-background"
                : "bg-muted/30 text-muted-foreground hover:text-foreground",
            )}
          >
            {t("All")}
          </button>
          {profileOptions.map((opt) => {
            const active = profile === opt.param;
            return (
              <button
                type="button"
                key={`filter-${opt.param}`}
                onClick={() => setProfile(active ? "" : opt.param)}
                className={cn(
                  "flex items-center gap-1 rounded-md px-2.5 py-1 font-medium text-[10px] transition-colors",
                  active ? "bg-foreground text-background" : "bg-muted/30 text-muted-foreground hover:text-foreground",
                  opt.totalTokens === 0 && !active && "opacity-55",
                )}
              >
                <span>{opt.isUnnamed ? t("Unassigned") : opt.label}</span>
                {opt.isDefault && (
                  <span
                    className={cn(
                      "rounded px-1 py-0 text-[8px]",
                      active ? "bg-background/20 text-background" : "bg-emerald-500/20 text-emerald-400",
                    )}
                  >
                    {t("Default")}
                  </span>
                )}
                {opt.isArchived && (
                  <span
                    className={cn(
                      "rounded px-1 py-0 text-[8px]",
                      active ? "bg-background/20 text-background" : "bg-muted text-muted-foreground",
                    )}
                  >
                    {t("Archived")}
                  </span>
                )}
              </button>
            );
          })}
        </div>
      )}

      {!data && error ? (
        <div className="rounded-lg border bg-muted/20 px-3 py-8 text-center text-muted-foreground text-xs">
          {t("Usage telemetry unavailable")}
        </div>
      ) : (
        <div className="flex flex-col gap-3">
          {/* Row A: 4 compact KPI tiles */}
          <div className="grid grid-cols-2 gap-3 lg:grid-cols-4">
            {/* Tile 1: Total tokens */}
            <div className="rounded-lg border bg-muted/15 p-3">
              <div className="mb-1 flex items-center justify-between text-[10px] text-muted-foreground">
                <span className="flex items-center gap-1">
                  <CoinsIcon className="size-3" />
                  {t("Total tokens")}
                </span>
                {summaryCost && <span className="font-mono text-emerald-400">{summaryCost}</span>}
              </div>
              <div
                className="font-semibold text-xl tabular-nums tracking-tight"
                title={summary.total_tokens.toLocaleString()}
              >
                {formatCompactTokens(summary.total_tokens)}
              </div>
              <div className="mt-1.5 flex h-1.5 w-full overflow-hidden rounded-full bg-muted">
                {miniSegments.map((seg) =>
                  seg.pct > 0 ? (
                    <div
                      key={seg.key}
                      className="h-full transition-all duration-300"
                      style={{ width: `${seg.pct}%`, background: seg.color }}
                    />
                  ) : null,
                )}
              </div>
              <div className="mt-1.5 flex items-center justify-between text-[10px] text-muted-foreground tabular-nums">
                <span>{t("{count} tasks", { count: formatCompactCount(summary.tasks) })}</span>
                <span className="font-mono">
                  {t("In {input}", { input: formatCompactTokens(summary.input_tokens) })}
                </span>
              </div>
            </div>

            {/* Tile 2: Active tokens (non-cached spend) */}
            <div className="rounded-lg border bg-muted/15 p-3">
              <div className="mb-1 flex items-center justify-between text-[10px] text-muted-foreground">
                <span className="flex items-center gap-1">
                  <ZapIcon className="size-3" />
                  {t("Active tokens")}
                </span>
                <span className="font-mono tabular-nums">
                  {safePct(activeTokens, summary.total_tokens).toFixed(1).replace(/\.0$/, "")}%
                </span>
              </div>
              <div className="font-semibold text-xl tabular-nums tracking-tight" title={activeTokens.toLocaleString()}>
                {formatCompactTokens(activeTokens)}
              </div>
              <div className="mt-2.5 flex items-center justify-between gap-2 truncate text-[10px] text-muted-foreground tabular-nums">
                <span>
                  {t("Uncached {uncached} · Out {output}", {
                    uncached: formatCompactTokens(summary.uncached_input),
                    output: formatCompactTokens(summary.output_tokens),
                  })}
                </span>
              </div>
            </div>

            {/* Tile 3: Prompt cache hit rate */}
            <div className="rounded-lg border bg-muted/15 p-3">
              <div className="mb-1 flex items-center justify-between text-[10px] text-muted-foreground">
                <span className="flex items-center gap-1">
                  <LayersIcon className="size-3" />
                  {t("Prompt cache")}
                </span>
                {hasCacheWrite && (
                  <span className="font-mono text-amber-400">+{formatCompactTokens(summary.cache_write_tokens)}</span>
                )}
              </div>
              <div
                className={cn(
                  "font-semibold text-xl tabular-nums tracking-tight",
                  cacheRateTone(summary.cache_hit_rate),
                )}
              >
                {summary.cache_hit_rate.toFixed(1).replace(/\.0$/, "")}%
              </div>
              <Progress
                value={summary.cache_hit_rate}
                className={cn("mt-1.5 h-1.5", cacheProgressTone(summary.cache_hit_rate))}
              />
              <div className="mt-1.5 truncate font-mono text-[10px] text-muted-foreground tabular-nums">
                {t("Cached {cache} / {input}", {
                  cache: formatCompactTokens(summary.cache_read_tokens),
                  input: formatCompactTokens(summary.input_tokens),
                })}
              </div>
            </div>

            {/* Tile 4: Calls & latency */}
            <div className="rounded-lg border bg-muted/15 p-3">
              <div className="mb-1 flex items-center justify-between text-[10px] text-muted-foreground">
                <span className="flex items-center gap-1">
                  <ClockIcon className="size-3" />
                  {t("Calls & latency")}
                </span>
                <span className="text-[10px] text-muted-foreground">{t("Calls")}</span>
              </div>
              <div className="font-semibold text-xl tabular-nums tracking-tight" title={summary.calls.toLocaleString()}>
                {formatCompactCount(summary.calls)}
              </div>
              <div className="mt-2.5 flex items-center justify-between gap-2 text-[10px] tabular-nums">
                <span className="font-mono text-muted-foreground">
                  {t("Avg {ms}", { ms: formatLatencyMs(summary.avg_latency_ms) })}
                </span>
                {summary.error_calls > 0 ? (
                  <span className="font-medium font-mono text-amber-400">
                    {t("{count} errors", { count: summary.error_calls })}
                  </span>
                ) : (
                  <span className="font-medium text-emerald-400">{t("All ok")}</span>
                )}
              </div>
            </div>
          </div>

          {/* Row B: Trend chart + Multi-dimension breakdown */}
          <div className="grid grid-cols-1 gap-3 lg:grid-cols-12">
            {/* Left: Stacked trend BarChart */}
            <div className="rounded-lg border bg-muted/10 p-3 lg:col-span-7">
              <div className="mb-2 flex flex-wrap items-center justify-between gap-2">
                <div className="flex items-center gap-1.5 font-medium text-[11px]">
                  <ActivityIcon className="size-3 text-muted-foreground" />
                  {granularity === "hour" ? t("Hourly token trend") : t("Daily token trend")}
                </div>

                <div className="flex flex-wrap items-center gap-2.5">
                  <div className="hidden items-center gap-2.5 text-[9px] text-muted-foreground sm:flex">
                    <span className="flex items-center gap-1">
                      <span
                        className="inline-block size-2 rounded-sm"
                        style={{ background: tokenTrendChartConfig.uncached_input.color }}
                      />
                      {t("Uncached input")}
                    </span>
                    {hasCacheWrite && (
                      <span className="flex items-center gap-1">
                        <span
                          className="inline-block size-2 rounded-sm"
                          style={{ background: tokenTrendChartConfig.cache_write_tokens.color }}
                        />
                        {t("Cache write")}
                      </span>
                    )}
                    {chartMode === "total" && (
                      <span className="flex items-center gap-1">
                        <span
                          className="inline-block size-2 rounded-sm"
                          style={{ background: tokenTrendChartConfig.cache_read_tokens.color }}
                        />
                        {t("Cache read")}
                      </span>
                    )}
                    <span className="flex items-center gap-1">
                      <span
                        className="inline-block size-2 rounded-sm"
                        style={{ background: tokenTrendChartConfig.output_tokens.color }}
                      />
                      {t("Output")}
                    </span>
                  </div>

                  <div className="flex gap-0.5 rounded-md border bg-muted/30 p-0.5">
                    {(
                      [
                        { mode: "total", label: t("Incl. cache") },
                        { mode: "billable", label: t("Excl. cache") },
                      ] as const
                    ).map((item) => (
                      <button
                        type="button"
                        key={item.mode}
                        onClick={() => setChartMode(item.mode)}
                        className={cn(
                          "rounded px-2 py-0.5 font-medium text-[9px] transition-colors",
                          chartMode === item.mode
                            ? "bg-background text-foreground shadow-sm"
                            : "text-muted-foreground hover:text-foreground",
                        )}
                      >
                        {item.label}
                      </button>
                    ))}
                  </div>
                </div>
              </div>

              {!hasSeriesData ? (
                <div className="flex h-[212px] items-center justify-center rounded-md border border-dashed text-muted-foreground text-xs">
                  {t("No LLM usage in this window")}
                </div>
              ) : (
                <ChartContainer config={tokenTrendChartConfig} className="h-[212px] w-full">
                  <BarChart data={series} margin={{ top: 4, right: 6, bottom: 0, left: 0 }} maxBarSize={28}>
                    <CartesianGrid vertical={false} strokeDasharray="3 3" strokeOpacity={0.2} />
                    <XAxis
                      dataKey="ts"
                      tickFormatter={(val) => formatBucketAxisLabel(String(val), granularity)}
                      tickLine={false}
                      axisLine={false}
                      tick={{ fontSize: 9 }}
                      minTickGap={18}
                      interval="preserveStartEnd"
                    />
                    <YAxis
                      tickFormatter={(val) => formatCompactTokens(Number(val))}
                      tickLine={false}
                      axisLine={false}
                      tick={{ fontSize: 9 }}
                      width={46}
                    />
                    <ChartTooltip
                      cursor={{ fill: "hsl(var(--muted))", opacity: 0.25 }}
                      content={(props) => (
                        <TokenChartTooltip
                          active={props.active}
                          payload={props.payload as ReadonlyArray<{ payload?: TokenUsageBucket }> | undefined}
                          granularity={granularity}
                          hasCacheWrite={hasCacheWrite}
                          chartMode={chartMode}
                        />
                      )}
                    />
                    <Bar
                      dataKey="uncached_input"
                      stackId="tokens"
                      fill="var(--color-uncached_input)"
                      isAnimationActive={false}
                    />
                    {hasCacheWrite && (
                      <Bar
                        dataKey="cache_write_tokens"
                        stackId="tokens"
                        fill="var(--color-cache_write_tokens)"
                        isAnimationActive={false}
                      />
                    )}
                    {chartMode === "total" && (
                      <Bar
                        dataKey="cache_read_tokens"
                        stackId="tokens"
                        fill="var(--color-cache_read_tokens)"
                        isAnimationActive={false}
                      />
                    )}
                    <Bar
                      dataKey="output_tokens"
                      stackId="tokens"
                      fill="var(--color-output_tokens)"
                      radius={[3, 3, 0, 0]}
                      isAnimationActive={false}
                    />
                  </BarChart>
                </ChartContainer>
              )}
            </div>

            {/* Right: Multi-dimension breakdown tabs */}
            <div className="rounded-lg border bg-muted/10 p-3 lg:col-span-5">
              <Tabs defaultValue="role" className="h-full">
                <div className="mb-2 flex items-center justify-between gap-2">
                  <TabsList className="h-7">
                    <TabsTrigger value="role" className="px-2.5 text-[11px]">
                      {t("By role")} ({byWorker.length})
                    </TabsTrigger>
                    <TabsTrigger value="model" className="px-2.5 text-[11px]">
                      {t("By model")} ({byModel.length})
                    </TabsTrigger>
                    <TabsTrigger value="profile" className="px-2.5 text-[11px]">
                      {t("By profile")} ({profiles.length})
                    </TabsTrigger>
                  </TabsList>
                </div>

                <TabsContent value="role" className="mt-0">
                  <DimensionList items={byWorker} mode="role" grandTotal={summary.total_tokens} />
                </TabsContent>

                <TabsContent value="model" className="mt-0">
                  <DimensionList items={byModel} mode="model" grandTotal={summary.total_tokens} />
                </TabsContent>

                <TabsContent value="profile" className="mt-0">
                  <DimensionList
                    items={profiles}
                    mode="profile"
                    grandTotal={profilesGrandTotal}
                    selectedProfile={profile}
                    onSelectProfile={setProfile}
                  />
                </TabsContent>
              </Tabs>
            </div>
          </div>
        </div>
      )}
    </Card>
  );
}
