"use client";

import * as React from "react";

import Link from "next/link";
import { useRouter } from "next/navigation";

import { ActivityIcon, DownloadIcon, Loader2Icon, RefreshCwIcon } from "lucide-react";
import { toast } from "sonner";

import { PageHeader } from "@/components/shell/app-shell";
import { Alert, AlertDescription } from "@/components/ui/alert";
import { Badge } from "@/components/ui/badge";
import { Button } from "@/components/ui/button";
import { Card, CardContent } from "@/components/ui/card";
import { Empty, EmptyDescription, EmptyHeader, EmptyMedia, EmptyTitle } from "@/components/ui/empty";
import { Skeleton } from "@/components/ui/skeleton";
import { Table, TableBody, TableCell, TableHead, TableHeader, TableRow } from "@/components/ui/table";
import { Tabs, TabsContent, TabsList, TabsTrigger } from "@/components/ui/tabs";
import { DailyTrendChart } from "@/components/usage/daily-trend-chart";
import { useQueryState } from "@/hooks/use-query-state";
import { useSnapshot } from "@/hooks/use-snapshot";
import { t } from "@/i18n";
import { api } from "@/lib/api";
import { downloadAuthorizedFile, formatEur, formatLatencyMs } from "@/lib/download";
import { formatShortDateTime, formatTokens } from "@/lib/format";
import type { UsageSummary } from "@/lib/types";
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

  return (
    <div className="grid min-w-0 grid-cols-1 gap-4 [&>*]:min-w-0">
      <PageHeader
        title={t("Usage")}
        description={t("Track LLM token consumption, cache efficiency, latency, and estimated cost across runs.")}
        actions={
          <>
            <div className="flex items-center gap-1 rounded-lg border p-0.5">
              {DAY_OPTIONS.map((d) => (
                <button
                  key={d}
                  type="button"
                  onClick={() => setDaysStr(d)}
                  className={cn(
                    "rounded-md px-2.5 py-1 text-xs font-medium transition-colors",
                    daysStr === d
                      ? "bg-primary text-primary-foreground"
                      : "text-muted-foreground hover:text-foreground",
                  )}
                >
                  {t("{days}d", { days: d })}
                </button>
              ))}
            </div>
            <Button
              type="button"
              variant="outline"
              size="sm"
              onClick={() => {
                void snap.refresh(true);
                void runsSnap.refresh(true);
              }}
            >
              <RefreshCwIcon className={snap.refreshing ? "animate-spin" : undefined} />
              {t("Refresh")}
            </Button>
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
          </>
        }
      />

      {snap.error && (
        <Alert variant="destructive">
          <AlertDescription>{snap.error.message}</AlertDescription>
        </Alert>
      )}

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
          <Card className="min-w-0 overflow-hidden">
            <CardContent className="p-0">
              {!data && (
                <div className="p-4">
                  <Skeleton className="h-40 w-full" />
                </div>
              )}
              {data && data.byProfile.length === 0 && (
                <Empty className="py-10">
                  <EmptyHeader>
                    <EmptyMedia variant="icon">
                      <ActivityIcon />
                    </EmptyMedia>
                    <EmptyTitle>{t("No profile usage")}</EmptyTitle>
                    <EmptyDescription>{t("No LLM profile calls recorded in this window.")}</EmptyDescription>
                  </EmptyHeader>
                </Empty>
              )}
              {data && data.byProfile.length > 0 && (
                <div className="overflow-x-auto">
                  <Table>
                    <TableHeader>
                      <TableRow>
                        <TableHead>{t("Profile / Model")}</TableHead>
                        <TableHead className="text-right">{t("Calls")}</TableHead>
                        <TableHead className="text-right">{t("Errors")}</TableHead>
                        <TableHead className="text-right">{t("Input / Output")}</TableHead>
                        <TableHead className="text-right">{t("Cache R/W")}</TableHead>
                        <TableHead className="text-right">{t("Cost")}</TableHead>
                        <TableHead className="text-right">{t("Avg latency")}</TableHead>
                      </TableRow>
                    </TableHeader>
                    <TableBody>
                      {data.byProfile.map((row) => {
                        const pid = typeof row.profile_id === "number" ? row.profile_id : null;
                        const highlighted = pid !== null && selectedProfileId === pid;
                        return (
                          <TableRow
                            key={`${row.profile_id ?? row.profile_name}-${row.model}`}
                            onClick={() => setSelectedProfileId((prev) => (prev === pid ? null : pid))}
                            className={cn("cursor-pointer", highlighted && "bg-primary/10")}
                          >
                            <TableCell>
                              <div className="flex flex-wrap items-center gap-2">
                                <span className="text-xs font-medium">
                                  {row.profile_name || `#${row.profile_id ?? "—"}`}
                                </span>
                                {row.model && (
                                  <span className="text-muted-foreground font-mono text-[11px]">{row.model}</span>
                                )}
                                {row.format && (
                                  <Badge variant="outline" className="font-mono text-[10px]">
                                    {row.format}
                                  </Badge>
                                )}
                              </div>
                            </TableCell>
                            <TableCell className="text-right font-mono text-xs tabular-nums">{row.calls}</TableCell>
                            <TableCell className="text-right font-mono text-xs tabular-nums">{row.errors}</TableCell>
                            <TableCell className="text-right font-mono text-xs tabular-nums">
                              {formatTokens(row.input_tokens)} / {formatTokens(row.output_tokens)}
                            </TableCell>
                            <TableCell className="text-right font-mono text-xs tabular-nums">
                              {formatTokens(row.cache_read_tokens)} / {formatTokens(row.cache_write_tokens)}
                            </TableCell>
                            <TableCell className="text-right font-mono text-xs tabular-nums">
                              {formatEur(row.cost_eur)}
                            </TableCell>
                            <TableCell className="text-right font-mono text-xs tabular-nums">
                              {formatLatencyMs(row.avg_latency_ms)}
                            </TableCell>
                          </TableRow>
                        );
                      })}
                    </TableBody>
                  </Table>
                </div>
              )}
            </CardContent>
          </Card>
        </TabsContent>

        <TabsContent value="by-run" className="min-w-0">
          <Card className="min-w-0 overflow-hidden">
            <CardContent className="p-0">
              {!data && (
                <div className="p-4">
                  <Skeleton className="h-40 w-full" />
                </div>
              )}
              {data && data.byRun.length === 0 && (
                <Empty className="py-10">
                  <EmptyHeader>
                    <EmptyMedia variant="icon">
                      <ActivityIcon />
                    </EmptyMedia>
                    <EmptyTitle>{t("No per-run usage")}</EmptyTitle>
                    <EmptyDescription>
                      {t("Usage grouped by run will appear once runs make LLM calls.")}
                    </EmptyDescription>
                  </EmptyHeader>
                </Empty>
              )}
              {data && data.byRun.length > 0 && (
                <div className="overflow-x-auto">
                  <Table>
                    <TableHeader>
                      <TableRow>
                        <TableHead>{t("Run / Target")}</TableHead>
                        <TableHead className="text-right">{t("Calls")}</TableHead>
                        <TableHead className="text-right">{t("Errors")}</TableHead>
                        <TableHead className="text-right">{t("Input / Output")}</TableHead>
                        <TableHead className="text-right">{t("Cache R/W")}</TableHead>
                        <TableHead className="text-right">{t("Cost")}</TableHead>
                        <TableHead className="text-right">{t("Avg latency")}</TableHead>
                      </TableRow>
                    </TableHeader>
                    <TableBody>
                      {data.byRun.map((row) => {
                        const rid = resolveRunId(row);
                        const matchedRun = rid ? runMap.get(rid) : undefined;
                        return (
                          <TableRow
                            key={rid || `${row.calls}-${row.input_tokens}`}
                            className={rid ? "cursor-pointer" : undefined}
                            onClick={() => {
                              if (rid) router.push(`/runs/detail?id=${encodeURIComponent(rid)}`);
                            }}
                          >
                            <TableCell>
                              <div className="grid gap-0.5">
                                {matchedRun ? (
                                  <div className="flex items-center gap-1.5">
                                    <span className="font-mono text-xs font-medium">{matchedRun.target}</span>
                                    <span className="text-muted-foreground font-mono text-[11px]">
                                      #{matchedRun.run_seq}
                                    </span>
                                  </div>
                                ) : null}
                                <span className="text-muted-foreground max-w-[260px] truncate font-mono text-[11px]">
                                  {rid || "—"}
                                </span>
                              </div>
                            </TableCell>
                            <TableCell className="text-right font-mono text-xs tabular-nums">{row.calls}</TableCell>
                            <TableCell className="text-right font-mono text-xs tabular-nums">{row.errors}</TableCell>
                            <TableCell className="text-right font-mono text-xs tabular-nums">
                              {formatTokens(row.input_tokens)} / {formatTokens(row.output_tokens)}
                            </TableCell>
                            <TableCell className="text-right font-mono text-xs tabular-nums">
                              {formatTokens(row.cache_read_tokens)} / {formatTokens(row.cache_write_tokens)}
                            </TableCell>
                            <TableCell className="text-right font-mono text-xs tabular-nums">
                              {formatEur(row.cost_eur)}
                            </TableCell>
                            <TableCell className="text-right font-mono text-xs tabular-nums">
                              {formatLatencyMs(row.avg_latency_ms)}
                            </TableCell>
                          </TableRow>
                        );
                      })}
                    </TableBody>
                  </Table>
                </div>
              )}
            </CardContent>
          </Card>
        </TabsContent>

        <TabsContent value="recent" className="min-w-0">
          <Card className="min-w-0 overflow-hidden">
            <CardContent className="p-0">
              {!data && (
                <div className="p-4">
                  <Skeleton className="h-40 w-full" />
                </div>
              )}
              {data && data.recent.length === 0 && (
                <Empty className="py-10">
                  <EmptyHeader>
                    <EmptyMedia variant="icon">
                      <ActivityIcon />
                    </EmptyMedia>
                    <EmptyTitle>{t("No recent calls")}</EmptyTitle>
                    <EmptyDescription>{t("Recent LLM invocations will be listed here.")}</EmptyDescription>
                  </EmptyHeader>
                </Empty>
              )}
              {data && data.recent.length > 0 && (
                <div className="overflow-x-auto">
                  <Table>
                    <TableHeader>
                      <TableRow>
                        <TableHead className="w-36">{t("Time")}</TableHead>
                        <TableHead>{t("Run")}</TableHead>
                        <TableHead className="w-24">{t("Purpose")}</TableHead>
                        <TableHead>{t("Profile / Model")}</TableHead>
                        <TableHead className="text-right">{t("Input / Output")}</TableHead>
                        <TableHead className="text-right">{t("Latency")}</TableHead>
                        <TableHead className="w-28">{t("Status")}</TableHead>
                      </TableRow>
                    </TableHeader>
                    <TableBody>
                      {data.recent.map((u) => {
                        const matched = u.run_id ? runMap.get(u.run_id) : undefined;
                        return (
                          <TableRow key={u.id}>
                            <TableCell className="font-mono text-xs whitespace-nowrap">
                              {formatShortDateTime(u.created_at)}
                            </TableCell>
                            <TableCell className="font-mono text-xs">
                              {u.run_id ? (
                                <Link
                                                                    href={`/runs/detail?id=${encodeURIComponent(u.run_id)}`}
                                  className="text-primary hover:underline"
                                >
                                  {matched ? `${matched.target} #${matched.run_seq}` : u.run_id.slice(0, 14)}
                                </Link>
                              ) : (
                                "—"
                              )}
                            </TableCell>
                            <TableCell>
                              <Badge variant="outline" className="font-mono text-[11px]">
                                {u.purpose || "main"}
                              </Badge>
                            </TableCell>
                            <TableCell>
                              <div className="grid gap-0.5 text-xs">
                                <span className="font-medium">{u.profile_name || `#${u.profile_id ?? "-"}`}</span>
                                {u.model && (
                                  <span className="text-muted-foreground font-mono text-[11px]">{u.model}</span>
                                )}
                              </div>
                            </TableCell>
                            <TableCell className="text-right font-mono text-xs tabular-nums">
                              {formatTokens(u.input_tokens)} / {formatTokens(u.output_tokens)}
                            </TableCell>
                            <TableCell className="text-right font-mono text-xs tabular-nums">
                              {formatLatencyMs(u.latency_ms)}
                            </TableCell>
                            <TableCell>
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
                            </TableCell>
                          </TableRow>
                        );
                      })}
                    </TableBody>
                  </Table>
                </div>
              )}
            </CardContent>
          </Card>
        </TabsContent>
      </Tabs>
    </div>
  );
}
