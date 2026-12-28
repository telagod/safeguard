"use client";

import { ActivityIcon } from "lucide-react";

import { Alert, AlertDescription } from "@/components/ui/alert";
import { Badge } from "@/components/ui/badge";
import { Card, CardContent, CardHeader, CardTitle } from "@/components/ui/card";
import { Empty, EmptyDescription, EmptyHeader, EmptyMedia, EmptyTitle } from "@/components/ui/empty";
import { Skeleton } from "@/components/ui/skeleton";
import { Table, TableBody, TableCell, TableHead, TableHeader, TableRow } from "@/components/ui/table";
import { useSnapshot } from "@/hooks/use-snapshot";
import { t } from "@/i18n";
import { api } from "@/lib/api";
import { formatEur, formatLatencyMs } from "@/lib/download";
import { formatShortDateTime, formatTokens } from "@/lib/format";
import { cn } from "@/lib/utils";

export function UsageTab({ runId }: { runId: string }) {
  const snap = useSnapshot(`run:usage:${runId}`, (signal) => api.runUsage(runId, 200, signal), 10_000);
  const totals = snap.value?.totals;
  const items = snap.value?.items ?? [];

  if (!snap.value && snap.refreshing) {
    return (
      <div className="grid gap-3">
        <div className="grid grid-cols-2 gap-3 lg:grid-cols-5">
          <Skeleton className="h-20 rounded-xl" />
          <Skeleton className="h-20 rounded-xl" />
          <Skeleton className="h-20 rounded-xl" />
          <Skeleton className="h-20 rounded-xl" />
          <Skeleton className="h-20 rounded-xl" />
        </div>
        <Skeleton className="h-56 rounded-xl" />
      </div>
    );
  }

  return (
    <div className="grid gap-4">
      {snap.error && (
        <Alert variant="destructive">
          <AlertDescription>{snap.error.message}</AlertDescription>
        </Alert>
      )}

      {totals && (
        <div className="grid grid-cols-2 gap-3 lg:grid-cols-5">
          <Card size="sm">
            <CardContent>
              <p className="text-muted-foreground text-xs">{t("Calls")}</p>
              <p className="mt-1 text-xl font-semibold tabular-nums">{totals.calls}</p>
              {totals.errors > 0 && (
                <p className="text-xs text-red-600 dark:text-red-400">
                  {t("{count} errors", { count: totals.errors })}
                </p>
              )}
            </CardContent>
          </Card>
          <Card size="sm">
            <CardContent>
              <p className="text-muted-foreground text-xs">{t("Input / Output")}</p>
              <p className="mt-1 font-mono text-base font-semibold tabular-nums">
                {formatTokens(totals.input_tokens)} / {formatTokens(totals.output_tokens)}
              </p>
            </CardContent>
          </Card>
          <Card size="sm">
            <CardContent>
              <p className="text-muted-foreground text-xs">{t("Cache read / write")}</p>
              <p className="mt-1 font-mono text-base font-semibold tabular-nums">
                {formatTokens(totals.cache_read_tokens)} / {formatTokens(totals.cache_write_tokens)}
              </p>
            </CardContent>
          </Card>
          <Card size="sm">
            <CardContent>
              <p className="text-muted-foreground text-xs">{t("Estimated cost")}</p>
              <p className="mt-1 font-mono text-xl font-semibold tabular-nums">{formatEur(totals.cost_eur)}</p>
            </CardContent>
          </Card>
          <Card size="sm" className="col-span-2 lg:col-span-1">
            <CardContent>
              <p className="text-muted-foreground text-xs">{t("Avg latency")}</p>
              <p className="mt-1 font-mono text-xl font-semibold tabular-nums">
                {formatLatencyMs(totals.avg_latency_ms)}
              </p>
            </CardContent>
          </Card>
        </div>
      )}

      <Card>
        <CardHeader>
          <CardTitle className="text-base">{t("LLM call history")}</CardTitle>
        </CardHeader>
        <CardContent>
          {items.length === 0 ? (
            <Empty className="border py-10">
              <EmptyHeader>
                <EmptyMedia variant="icon">
                  <ActivityIcon />
                </EmptyMedia>
                <EmptyTitle>{t("No LLM calls recorded")}</EmptyTitle>
                <EmptyDescription>{t("Model invocations made during this run will appear here.")}</EmptyDescription>
              </EmptyHeader>
            </Empty>
          ) : (
            <div className="overflow-x-auto rounded-lg border">
              <Table>
                <TableHeader>
                  <TableRow>
                    <TableHead className="w-36">{t("Time")}</TableHead>
                    <TableHead className="w-24">{t("Purpose")}</TableHead>
                    <TableHead>{t("Profile / Model")}</TableHead>
                    <TableHead className="text-right">{t("Input")}</TableHead>
                    <TableHead className="text-right">{t("Output")}</TableHead>
                    <TableHead className="text-right">{t("Cache R/W")}</TableHead>
                    <TableHead className="text-right">{t("Latency")}</TableHead>
                    <TableHead className="w-28">{t("Status")}</TableHead>
                  </TableRow>
                </TableHeader>
                <TableBody>
                  {items.map((u) => (
                    <TableRow key={u.id}>
                      <TableCell className="font-mono text-xs whitespace-nowrap">
                        {formatShortDateTime(u.created_at)}
                      </TableCell>
                      <TableCell>
                        <Badge variant="outline" className="font-mono text-[11px]">
                          {u.purpose || "main"}
                        </Badge>
                      </TableCell>
                      <TableCell>
                        <div className="grid gap-0.5 text-xs">
                          <span className="font-medium">{u.profile_name || `#${u.profile_id ?? "-"}`}</span>
                          {u.model && <span className="text-muted-foreground font-mono text-[11px]">{u.model}</span>}
                        </div>
                      </TableCell>
                      <TableCell className="text-right font-mono text-xs tabular-nums">
                        {formatTokens(u.input_tokens)}
                      </TableCell>
                      <TableCell className="text-right font-mono text-xs tabular-nums">
                        {formatTokens(u.output_tokens)}
                      </TableCell>
                      <TableCell className="text-right font-mono text-xs tabular-nums">
                        {formatTokens(u.cache_read_tokens ?? 0)} / {formatTokens(u.cache_write_tokens ?? 0)}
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
                  ))}
                </TableBody>
              </Table>
            </div>
          )}
        </CardContent>
      </Card>
    </div>
  );
}
