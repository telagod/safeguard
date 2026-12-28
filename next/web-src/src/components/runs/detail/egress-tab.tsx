"use client";

import * as React from "react";

import { DownloadIcon, GlobeIcon, RefreshCwIcon, SearchIcon } from "lucide-react";
import { toast } from "sonner";

import { Alert, AlertDescription } from "@/components/ui/alert";
import { Badge } from "@/components/ui/badge";
import { Button } from "@/components/ui/button";
import { Card, CardContent, CardHeader, CardTitle } from "@/components/ui/card";
import { Empty, EmptyDescription, EmptyHeader, EmptyMedia, EmptyTitle } from "@/components/ui/empty";
import { Input } from "@/components/ui/input";
import { Label } from "@/components/ui/label";
import { Skeleton } from "@/components/ui/skeleton";
import { Switch } from "@/components/ui/switch";
import { Table, TableBody, TableCell, TableHead, TableHeader, TableRow } from "@/components/ui/table";
import { t } from "@/i18n";
import { api } from "@/lib/api";
import { downloadBlob } from "@/lib/download";
import { formatBytes, formatShortDateTime } from "@/lib/format";
import { setVisibleInterval } from "@/lib/polling";
import { httpStatusTone } from "@/lib/status";
import type { RunEgressEvent } from "@/lib/types";
import { cn } from "@/lib/utils";

export function EgressTab({ runId }: { runId: string }) {
  const [items, setItems] = React.useState<RunEgressEvent[]>([]);
  const [loading, setLoading] = React.useState(true);
  const [error, setError] = React.useState<string | null>(null);
  const [deniedOnly, setDeniedOnly] = React.useState(false);
  const [query, setQuery] = React.useState("");
  const lastIdRef = React.useRef(0);

  const fetchIncremental = React.useCallback(
    async (reset = false, signal?: AbortSignal) => {
      try {
        const after = reset ? 0 : lastIdRef.current;
        const res = await api.runEgress(runId, after, 500, signal);
        const incoming = res.items;
        if (reset) {
          let maxId = 0;
          for (const e of incoming) if (e.id > maxId) maxId = e.id;
          lastIdRef.current = maxId;
          setItems(incoming);
        } else if (incoming.length > 0) {
          setItems((prev) => {
            const map = new Map<number, RunEgressEvent>();
            for (const e of prev) map.set(e.id, e);
            for (const e of incoming) {
              map.set(e.id, e);
              if (e.id > lastIdRef.current) lastIdRef.current = e.id;
            }
            return [...map.values()].sort((a, b) => b.id - a.id);
          });
        }
        setError(null);
      } catch (err) {
        if (signal?.aborted) return;
        setError((err as Error).message);
      } finally {
        if (!signal?.aborted) setLoading(false);
      }
    },
    [runId],
  );

  React.useEffect(() => {
    lastIdRef.current = 0;
    setItems([]);
    setLoading(true);
    const ac = new AbortController();
    void fetchIncremental(true, ac.signal);
    const stop = setVisibleInterval(() => fetchIncremental(false, ac.signal), 5_000);
    return () => {
      ac.abort();
      stop();
    };
  }, [fetchIncremental]);

  const filtered = React.useMemo(() => {
    const q = query.trim().toLowerCase();
    return items.filter((e) => {
      if (deniedOnly && e.decision.toLowerCase() === "allow") return false;
      if (!q) return true;
      return (
        e.host.toLowerCase().includes(q) ||
        (e.resolved_ip ?? "").toLowerCase().includes(q) ||
        (e.upstream_id ?? "").toLowerCase().includes(q) ||
        (e.error_code ?? "").toLowerCase().includes(q)
      );
    });
  }, [items, deniedOnly, query]);

  function handleExportJson() {
    downloadBlob(JSON.stringify(filtered, null, 2), `egress-${runId}.json`, "application/json;charset=utf-8");
    toast.success(t("Exported {count} egress events", { count: filtered.length }));
  }

  return (
    <Card>
      <CardHeader className="gap-3">
        <div className="flex flex-wrap items-center justify-between gap-2">
          <div className="flex items-center gap-2">
            <CardTitle className="text-base">{t("Network egress log")}</CardTitle>
            <Badge variant="secondary" className="font-mono text-xs">
              {filtered.length}
            </Badge>
          </div>
          <div className="flex flex-wrap items-center gap-2">
            <div className="flex items-center gap-2 text-xs">
              <Switch id="egress-denied-only" checked={deniedOnly} onCheckedChange={setDeniedOnly} />
              <Label htmlFor="egress-denied-only" className="text-muted-foreground cursor-pointer font-normal">
                {t("Denied only")}
              </Label>
            </div>
            <Button type="button" size="sm" variant="outline" onClick={() => void fetchIncremental(true)}>
              <RefreshCwIcon className="size-3.5" />
              {t("Refresh")}
            </Button>
            <Button
              type="button"
              size="sm"
              variant="outline"
              disabled={filtered.length === 0}
              onClick={handleExportJson}
            >
              <DownloadIcon className="size-3.5" />
              {t("Export JSON")}
            </Button>
          </div>
        </div>
        <div className="relative max-w-sm">
          <SearchIcon
            className="text-muted-foreground pointer-events-none absolute top-1/2 left-2.5 size-3.5 -translate-y-1/2"
            aria-hidden="true"
          />
          <Input
            value={query}
            onChange={(e) => setQuery(e.target.value)}
            placeholder={t("Filter by host, IP, upstream, or reason…")}
            className="h-8 pl-8 text-xs"
          />
        </div>
      </CardHeader>
      <CardContent className="grid gap-3">
        {error && (
          <Alert variant="destructive">
            <AlertDescription>{error}</AlertDescription>
          </Alert>
        )}

        {loading && items.length === 0 && (
          <div className="grid gap-2">
            <Skeleton className="h-10 w-full" />
            <Skeleton className="h-10 w-full" />
          </div>
        )}
        {(!loading || items.length > 0) && filtered.length === 0 && (
          <Empty className="border py-10">
            <EmptyHeader>
              <EmptyMedia variant="icon">
                <GlobeIcon />
              </EmptyMedia>
              <EmptyTitle>{t("No egress events")}</EmptyTitle>
              <EmptyDescription>
                {deniedOnly
                  ? t("No denied outbound connections recorded for this run.")
                  : t("Outbound sandbox connections will be logged here as the run progresses.")}
              </EmptyDescription>
            </EmptyHeader>
          </Empty>
        )}
        {filtered.length > 0 && (
          <div className="overflow-x-auto rounded-lg border">
            <Table>
              <TableHeader>
                <TableRow>
                  <TableHead className="w-36">{t("Time")}</TableHead>
                  <TableHead>{t("Host")}</TableHead>
                  <TableHead className="w-24">{t("Protocol")}</TableHead>
                  <TableHead className="w-24">{t("Decision")}</TableHead>
                  <TableHead className="w-24 text-right">{t("Bytes")}</TableHead>
                  <TableHead>{t("Source / Reason")}</TableHead>
                </TableRow>
              </TableHeader>
              <TableBody>
                {filtered.map((ev) => {
                  const isAllow = ev.decision.toLowerCase() === "allow";
                  return (
                    <TableRow key={ev.id}>
                      <TableCell className="font-mono text-xs whitespace-nowrap">
                        {formatShortDateTime(ev.ts || ev.created_at)}
                      </TableCell>
                      <TableCell>
                        <div className="grid gap-0.5">
                          <span className="font-mono text-xs font-medium">
                            {ev.host}:{ev.port}
                          </span>
                          {ev.resolved_ip && (
                            <span className="text-muted-foreground font-mono text-[11px]">{ev.resolved_ip}</span>
                          )}
                        </div>
                      </TableCell>
                      <TableCell className="font-mono text-xs">
                        <div className="flex items-center gap-1.5">
                          <span>{ev.protocol || "tcp"}</span>
                          {ev.status_code ? (
                            <span className={cn("font-semibold", httpStatusTone(ev.status_code))}>
                              {ev.status_code}
                            </span>
                          ) : null}
                        </div>
                      </TableCell>
                      <TableCell>
                        <Badge
                          variant="outline"
                          className={cn(
                            "text-[11px]",
                            isAllow
                              ? "border-emerald-500/30 bg-emerald-500/10 text-emerald-700 dark:text-emerald-300"
                              : "border-red-500/30 bg-red-500/10 text-red-700 dark:text-red-300",
                          )}
                        >
                          {ev.decision}
                        </Badge>
                      </TableCell>
                      <TableCell className="text-right font-mono text-xs tabular-nums">
                        {formatBytes(ev.bytes)}
                      </TableCell>
                      <TableCell className="font-mono text-xs">
                        {ev.error_code ? (
                          <span className="text-red-600 dark:text-red-400">{ev.error_code}</span>
                        ) : (
                          <span className="text-muted-foreground">{ev.upstream_id || "—"}</span>
                        )}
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
  );
}
