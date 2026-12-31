"use client";

import * as React from "react";

import Link from "next/link";
import { useRouter } from "next/navigation";

import { ActivityIcon, DownloadIcon, Loader2Icon, RefreshCwIcon } from "lucide-react";
import { toast } from "sonner";

import { DataToolbar } from "@/components/data/data-toolbar";
import { ListError } from "@/components/data/list-state";
import { type ColumnDef, ResponsiveDataTable } from "@/components/data/responsive-data-table";
import { PageHeader } from "@/components/shell/app-shell";
import { Badge } from "@/components/ui/badge";
import { Button } from "@/components/ui/button";
import { Card, CardContent } from "@/components/ui/card";
import { Skeleton } from "@/components/ui/skeleton";
import { Tabs, TabsContent, TabsList, TabsTrigger } from "@/components/ui/tabs";
import { DailyTrendChart } from "@/components/usage/daily-trend-chart";
import { useQueryState } from "@/hooks/use-query-state";
import { useSnapshot } from "@/hooks/use-snapshot";
import { t } from "@/i18n";
import { api } from "@/lib/api";
import { downloadAuthorizedFile, formatEur, formatLatencyMs } from "@/lib/download";
import { formatShortDateTime, formatTokens } from "@/lib/format";
import type { LLMUsage, UsageSummary } from "@/lib/types";
import { cn } from "@/lib/utils";

const DAY_OPTIONS = ["7", "30", "90"] as const;
const USAGE_TABS = ["by-profile", "by-run", "recent"] as const;

function resolveRunId(row: UsageSummary): string {
  const extended = row as UsageSummary & { run_id?: string };
  if (typeof extended.run_id === "string" && extended.run_id) return extended.run_id;
  if (typeof row.profile_id === "string" && row.profile_id) return row.profile_id;
  if (row.profile_name) return row.profile_name;
  return "";
}

export default function UsagePage() {
  const router = useRouter();
  const [daysStr, setDaysStr] = useQueryState("days", "30", DAY_OPTIONS);
  const [tab, setTab] = useQueryState("tab", "by-profile", USAGE_TABS);
  const [selectedProfileId, setSelectedProfileId] = React.useState<number | null>(null);
  const [exporting, setExporting] = React.useState(false);

  const days = Number(daysStr) || 30;

  const snap = useSnapshot(
    `usage:${days}`,
    async (signal) => {
      const [summary, byProfile, byRun, recent] = await Promise.all([
        api.usageSummary(days, signal),
        api.usageByProfile(days, signal),
        api.usageByRun(days, signal),
        api.usageRecent(100, signal),
      ]);
      return {
        totals: summary.totals,
        byDay: summary.by_day ?? [],
        byProfile: byProfile.items ?? [],
        byRun: byRun.items ?? [],
        recent: recent.items ?? [],
      };
    },
    30_000,
  );
  // Load run metadata once (no 30s polling or focus refetch) just to resolve run IDs to labels.
  const runsSnap = useSnapshot(
    "usage:runs",
    (signal) => api.runs(signal, 200).catch(() => ({ items: [] })),
    0,
  );

  const data = snap.value;
  const totals = data?.totals;

  const runMap = React.useMemo(() => {
    return new Map((runsSnap.value?.items ?? []).map((r) => [r.id, r]));
  }, [runsSnap.value?.items]);

  const cacheHitRate = React.useMemo(() => {
    if (!totals) return 0;
    const denom = totals.input_tokens + totals.cache_read_tokens;
    if (denom <= 0) return 0;
    return (totals.cache_read_tokens / denom) * 100;
  }, [totals]);

  const successRate = React.useMemo(() => {
    if (!totals || totals.calls <= 0) return 100;
    return Math.max(0, ((totals.calls - totals.errors) / totals.calls) * 100);
  }, [totals]);

  async function handleExportCsv() {
    setExporting(true);
    try {
      await downloadAuthorizedFile(api.usageExportUrl(1000), `safeguard-usage-${days}d.csv`);
      toast.success(t("Exported CSV"));
    } catch (err) {
      toast.error((err as Error).message);
    } finally {
      setExporting(false);
    }
  }

  const profileColumns = React.useMemo<ColumnDef<UsageSummary>[]>(
    () => [
      {
        key: "profile",
        header: t("Profile / Model"),
        mobile: "primary",
        render: (row) => (
          <div className="flex min-w-0 flex-wrap items-center gap-2">
            <span className="text-xs font-medium">{row.profile_name || `#${row.profile_id ?? "—"}`}</span>
            {row.model && <span className="text-muted-foreground font-mono text-[11px] break-all">{row.model}</span>}
            {row.format && (
              <Badge variant="outline" className="font-mono text-[10px]">
                {row.format}
              </Badge>
            )}
          </div>
        ),
      },
      {
        key: "calls",
        header: t("Calls"),
        mobile: "secondary",
        headerClassName: "text-right",
        className: "text-right font-mono text-xs tabular-nums",
        render: (row) => row.calls,
      },
      {
        key: "errors",
        header: t("Errors"),
        mobile: "meta",
        headerClassName: "text-right",
        className: "text-right font-mono text-xs tabular-nums",
        render: (row) => row.errors,
      },
      {
        key: "tokens",
        header: t("Input / Output"),
        mobile: "secondary",
        headerClassName: "text-right",
        className: "text-right font-mono text-xs tabular-nums",
        render: (row) => `${formatTokens(row.input_tokens)} / ${formatTokens(row.output_tokens)}`,
      },
      {
        key: "cache",
        header: t("Cache R/W"),
        mobile: "meta",
        headerClassName: "text-right",
        className: "text-right font-mono text-xs tabular-nums",
        render: (row) => `${formatTokens(row.cache_read_tokens)} / ${formatTokens(row.cache_write_tokens)}`,
      },
      {
        key: "cost",
        header: t("Cost"),
        mobile: "secondary",
        headerClassName: "text-right",
        className: "text-right font-mono text-xs tabular-nums",
        render: (row) => formatEur(row.cost_eur),
      },
      {
        key: "latency",
        header: t("Avg latency"),
        mobile: "meta",
        headerClassName: "text-right",
        className: "text-right font-mono text-xs tabular-nums",
        render: (row) => formatLatencyMs(row.avg_latency_ms),
      },
    ],
    [],
  );

  const runColumns = React.useMemo<ColumnDef<UsageSummary>[]>(
    () => [
      {
        key: "run",
        header: t("Run / Target"),
        mobile: "primary",
        render: (row) => {
          const rid = resolveRunId(row);
          const matchedRun = rid ? runMap.get(rid) : undefined;
          return (
            <div className="grid min-w-0 gap-0.5">
              {matchedRun ? (
                <div className="flex min-w-0 flex-wrap items-center gap-1.5">
                  <span className="truncate font-mono text-xs font-medium">{matchedRun.target}</span>
                  <span className="text-muted-foreground font-mono text-[11px]">#{matchedRun.run_seq}</span>
                </div>
              ) : null}
              <span className="text-muted-foreground max-w-[260px] truncate font-mono text-[11px]">{rid || "—"}</span>
            </div>
          );
        },
      },
      {
        key: "calls",
        header: t("Calls"),
        mobile: "secondary",
        headerClassName: "text-right",
        className: "text-right font-mono text-xs tabular-nums",
        render: (row) => row.calls,
      },
      {
        key: "errors",
        header: t("Errors"),
        mobile: "meta",
        headerClassName: "text-right",
        className: "text-right font-mono text-xs tabular-nums",
        render: (row) => row.errors,
      },
      {
        key: "tokens",
        header: t("Input / Output"),
        mobile: "secondary",
        headerClassName: "text-right",
        className: "text-right font-mono text-xs tabular-nums",
        render: (row) => `${formatTokens(row.input_tokens)} / ${formatTokens(row.output_tokens)}`,
      },
      {
        key: "cache",
        header: t("Cache R/W"),
        mobile: "meta",
        headerClassName: "text-right",
        className: "text-right font-mono text-xs tabular-nums",
        render: (row) => `${formatTokens(row.cache_read_tokens)} / ${formatTokens(row.cache_write_tokens)}`,
      },
      {
        key: "cost",
        header: t("Cost"),
        mobile: "secondary",
        headerClassName: "text-right",
        className: "text-right font-mono text-xs tabular-nums",
        render: (row) => formatEur(row.cost_eur),
      },
      {
        key: "latency",
        header: t("Avg latency"),
        mobile: "meta",
        headerClassName: "text-right",
        className: "text-right font-mono text-xs tabular-nums",
        render: (row) => formatLatencyMs(row.avg_latency_ms),
      },
    ],
    [runMap],
  );

  const recentColumns = React.useMemo<ColumnDef<LLMUsage>[]>(
    () => [
      {
        key: "profile",
        header: t("Profile / Model"),
        mobile: "primary",
        render: (u) => (
          <div className="grid min-w-0 gap-0.5 text-xs">
            <div className="flex flex-wrap items-center gap-1.5">
              <span className="font-medium">{u.profile_name || `#${u.profile_id ?? "-"}`}</span>
              <Badge variant="outline" className="font-mono text-[10px]">
                {u.purpose || "main"}
              </Badge>
            </div>
            {u.model && <span className="text-muted-foreground font-mono text-[11px] break-all">{u.model}</span>}
          </div>
        ),
      },
      {
        key: "status",
        header: t("Status"),
        mobile: "secondary",
        headerClassName: "w-28",
        render: (u) => (
          <Badge
            variant="outline"
            className={cn(
              "text-[11px]",
              u.status === "ok"
                ? "border-emerald-500/30 bg-emerald-500/10 text-emerald-700 dark:text-emerald-300"
                : "border-red-500/30 bg-red-500/10 text-red-700 dark:text-red-300",
            )}
          >
            {u.status === "ok" ? t("OK") : u.error_class || t("Error")}
          </Badge>
        ),
      },
      {
        key: "run",
        header: t("Run"),
        mobile: "secondary",
        className: "font-mono text-xs",
        render: (u) => {
          const matched = u.run_id ? runMap.get(u.run_id) : undefined;
          return u.run_id ? (
            <Link
              href={`/runs/detail?id=${encodeURIComponent(u.run_id)}`}
              className="text-primary hover:underline"
            >
              {matched ? `${matched.target} #${matched.run_seq}` : u.run_id.slice(0, 14)}
            </Link>
          ) : (
            "—"
          );
        },
      },
      {
        key: "tokens",
        header: t("Input / Output"),
        mobile: "meta",
        headerClassName: "text-right",
        className: "text-right font-mono text-xs tabular-nums",
        render: (u) => `${formatTokens(u.input_tokens)} / ${formatTokens(u.output_tokens)}`,
      },
      {
        key: "latency",
        header: t("Latency"),
        mobile: "meta",
        headerClassName: "text-right",
        className: "text-right font-mono text-xs tabular-nums",
        render: (u) => formatLatencyMs(u.latency_ms),
      },
      {
        key: "time",
        header: t("Time"),
        mobile: "meta",
        headerClassName: "w-36",
        className: "font-mono text-xs whitespace-nowrap",
        render: (u) => formatShortDateTime(u.created_at),
      },
    ],
    [runMap],
  );

  return (
    <div className="grid min-w-0 grid-cols-1 gap-4 [&>*]:min-w-0">
      <PageHeader
        title={t("Usage")}
        description={t("Track LLM token consumption, cache efficiency, latency, and estimated cost across runs.")}
      />

      <DataToolbar
        filters={
          <div className="flex shrink-0 items-center gap-1 rounded-lg border p-0.5">
            {DAY_OPTIONS.map((d) => (
              <button
                key={d}
                type="button"
                onClick={() => setDaysStr(d)}
                className={cn(
                  "rounded-md px-2.5 py-1 text-xs font-medium whitespace-nowrap transition-colors",
                  daysStr === d
                    ? "bg-primary text-primary-foreground"
                    : "text-muted-foreground hover:text-foreground",
                )}
              >
                {t("{days}d", { days: d })}
              </button>
            ))}
          </div>
        }
        actions={
          <Button
            type="button"
            variant="outline"
            size="sm"
            disabled={exporting}
            onClick={() => void handleExportCsv()}
          >
            {exporting ? <Loader2Icon className="animate-spin" /> : <DownloadIcon />}
            {t("Export CSV")}
          </Button>
        }
        onRefresh={() => {
          void snap.refresh(true);
          void runsSnap.refresh(true);
        }}
        refreshing={snap.refreshing}
      />

      {snap.error && <ListError error={snap.error} onRetry={() => void snap.refresh(true)} />}

      {/* KPI cards */}
      {!data && snap.refreshing ? (
        <div className="grid grid-cols-2 gap-3 lg:grid-cols-6">
          <Skeleton className="h-24 rounded-xl" />
          <Skeleton className="h-24 rounded-xl" />
          <Skeleton className="h-24 rounded-xl" />
          <Skeleton className="h-24 rounded-xl" />
          <Skeleton className="h-24 rounded-xl" />
          <Skeleton className="h-24 rounded-xl" />
        </div>
      ) : (
        totals && (
          <div className="grid grid-cols-2 gap-3 lg:grid-cols-6">
            <Card size="sm">
              <CardContent>
                <p className="text-muted-foreground text-xs">{t("Total calls")}</p>
                <p className="mt-1 text-2xl font-semibold tabular-nums">{totals.calls}</p>
                <p className="text-muted-foreground mt-0.5 text-[11px]">
                  {t("{rate}% ok · {errors} err", { rate: successRate.toFixed(1), errors: totals.errors })}
                </p>
              </CardContent>
            </Card>
            <Card size="sm">
              <CardContent>
                <p className="text-muted-foreground text-xs">{t("Input / Output")}</p>
                <p className="mt-1 font-mono text-lg font-semibold tabular-nums">
                  {formatTokens(totals.input_tokens)} / {formatTokens(totals.output_tokens)}
                </p>
                <p className="text-muted-foreground mt-0.5 text-[11px]">
                  {t("Total {tokens}", { tokens: formatTokens(totals.input_tokens + totals.output_tokens) })}
                </p>
              </CardContent>
            </Card>
            <Card size="sm">
              <CardContent>
                <p className="text-muted-foreground text-xs">{t("Cache read / write")}</p>
                <p className="mt-1 font-mono text-lg font-semibold tabular-nums">
                  {formatTokens(totals.cache_read_tokens)} / {formatTokens(totals.cache_write_tokens)}
                </p>
                <p className="text-muted-foreground mt-0.5 text-[11px]">{t("Cached tokens")}</p>
              </CardContent>
            </Card>
            <Card size="sm">
              <CardContent>
                <p className="text-muted-foreground text-xs">{t("Cache hit rate")}</p>
                <p className="mt-1 font-mono text-2xl font-semibold tabular-nums">{cacheHitRate.toFixed(1)}%</p>
                <p className="text-muted-foreground mt-0.5 text-[11px]">{t("Read / (Input + Read)")}</p>
              </CardContent>
            </Card>
            <Card size="sm">
              <CardContent>
                <p className="text-muted-foreground text-xs">{t("Estimated cost")}</p>
                <p className="mt-1 font-mono text-2xl font-semibold tabular-nums">{formatEur(totals.cost_eur)}</p>
                <p className="text-muted-foreground mt-0.5 text-[11px]">{t("Last {days} days", { days })}</p>
              </CardContent>
            </Card>
            <Card size="sm">
              <CardContent>
                <p className="text-muted-foreground text-xs">{t("Avg latency")}</p>
                <p className="mt-1 font-mono text-2xl font-semibold tabular-nums">
                  {formatLatencyMs(totals.avg_latency_ms)}
                </p>
                <p className="text-muted-foreground mt-0.5 text-[11px]">{t("Per LLM call")}</p>
              </CardContent>
            </Card>
          </div>
        )
      )}

      {/* Daily trend bar chart */}
      {data ? <DailyTrendChart rows={data.byDay} /> : <Skeleton className="h-64 rounded-xl" />}

      {/* Breakdown Tabs */}
      <Tabs value={tab} onValueChange={setTab} className="min-w-0 gap-4">
        <div className="max-w-full min-w-0 overflow-x-auto pb-1">
          <TabsList className="w-max sm:w-fit">
            <TabsTrigger value="by-profile">{t("By profile")}</TabsTrigger>
            <TabsTrigger value="by-run">{t("By run")}</TabsTrigger>
            <TabsTrigger value="recent">{t("Recent calls")}</TabsTrigger>
          </TabsList>
        </div>

        <TabsContent value="by-profile" className="min-w-0">
          <Card className="min-w-0 overflow-hidden max-lg:border-0 max-lg:bg-transparent">
            <CardContent className="p-0">
              <ResponsiveDataTable
                columns={profileColumns}
                rows={data?.byProfile ?? []}
                getRowKey={(row) => `${row.profile_id ?? row.profile_name}-${row.model}`}
                loading={!data}
                onRowClick={(row) => {
                  const pid = typeof row.profile_id === "number" ? row.profile_id : null;
                  setSelectedProfileId((prev) => (prev === pid ? null : pid));
                }}
                rowClassName={(row) => {
                  const pid = typeof row.profile_id === "number" ? row.profile_id : null;
                  return pid !== null && selectedProfileId === pid ? "bg-primary/10" : undefined;
                }}
                empty={{
                  icon: <ActivityIcon />,
                  title: t("No profile usage"),
                  description: t("No LLM profile calls recorded in this window."),
                }}
              />
            </CardContent>
          </Card>
        </TabsContent>

        <TabsContent value="by-run" className="min-w-0">
          <Card className="min-w-0 overflow-hidden max-lg:border-0 max-lg:bg-transparent">
            <CardContent className="p-0">
              <ResponsiveDataTable
                columns={runColumns}
                rows={data?.byRun ?? []}
                getRowKey={(row) => resolveRunId(row) || `${row.calls}-${row.input_tokens}`}
                loading={!data}
                onRowClick={(row) => {
                  const rid = resolveRunId(row);
                  if (rid) router.push(`/runs/detail?id=${encodeURIComponent(rid)}`);
                }}
                empty={{
                  icon: <ActivityIcon />,
                  title: t("No per-run usage"),
                  description: t("Usage grouped by run will appear once runs make LLM calls."),
                }}
              />
            </CardContent>
          </Card>
        </TabsContent>

        <TabsContent value="recent" className="min-w-0">
          <Card className="min-w-0 overflow-hidden max-lg:border-0 max-lg:bg-transparent">
            <CardContent className="p-0">
              <ResponsiveDataTable
                columns={recentColumns}
                rows={data?.recent ?? []}
                getRowKey={(u) => String(u.id)}
                loading={!data}
                empty={{
                  icon: <ActivityIcon />,
                  title: t("No recent calls"),
                  description: t("Recent LLM invocations will be listed here."),
                }}
              />
            </CardContent>
          </Card>
        </TabsContent>
      </Tabs>
    </div>
  );
}
