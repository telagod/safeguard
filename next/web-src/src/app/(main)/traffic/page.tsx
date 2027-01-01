"use client";

import * as React from "react";

import Link from "next/link";

import { ArrowRightLeftIcon, Loader2Icon, SearchIcon, XIcon } from "lucide-react";

import { CopyButton } from "@/components/copy-button";
import { DataToolbar } from "@/components/data/data-toolbar";
import { ListError } from "@/components/data/list-state";
import { type ColumnDef, ResponsiveDataTable } from "@/components/data/responsive-data-table";
import { PageHeader } from "@/components/shell/app-shell";
import { Badge } from "@/components/ui/badge";
import { Button } from "@/components/ui/button";
import { Card, CardContent } from "@/components/ui/card";
import { Dialog, DialogBody, DialogContent, DialogFooter, DialogHeader, DialogTitle } from "@/components/ui/dialog";
import { Input } from "@/components/ui/input";
import { Select, SelectContent, SelectItem, SelectTrigger, SelectValue } from "@/components/ui/select";
import { Skeleton } from "@/components/ui/skeleton";
import { useSnapshot } from "@/hooks/use-snapshot";
import { t } from "@/i18n";
import { api } from "@/lib/api";
import { formatRelativeTime } from "@/lib/time";
import type { HttpRecord } from "@/lib/types";
import { cn } from "@/lib/utils";

const HTTP_METHODS = ["all", "GET", "POST", "PUT", "DELETE", "PATCH", "HEAD", "OPTIONS"] as const;

function statusClass(s: number) {
  if (s >= 200 && s < 300) return "text-emerald-600 dark:text-emerald-400";
  if (s >= 300 && s < 400) return "text-blue-500";
  if (s >= 400 && s < 500) return "text-amber-500";
  if (s >= 500) return "text-red-500";
  return "text-muted-foreground";
}

export default function TrafficPage() {
  const [qInput, setQInput] = React.useState("");
  const [hostInput, setHostInput] = React.useState("");
  const [statusInput, setStatusInput] = React.useState("");
  const [runIdInput, setRunIdInput] = React.useState("");
  const [method, setMethod] = React.useState("all");

  const [q, setQ] = React.useState("");
  const [host, setHost] = React.useState("");
  const [statusCode, setStatusCode] = React.useState<number | undefined>(undefined);
  const [runId, setRunId] = React.useState("");

  const [selected, setSelected] = React.useState<HttpRecord | null>(null);
  const [fullRecord, setFullRecord] = React.useState<HttpRecord | null>(null);
  const [loadingDetail, setLoadingDetail] = React.useState(false);

  React.useEffect(() => {
    const tmr = setTimeout(() => {
      setQ(qInput.trim());
      setHost(hostInput.trim());
      setRunId(runIdInput.trim());
      const st = Number.parseInt(statusInput.trim(), 10);
      setStatusCode(Number.isFinite(st) && st > 0 ? st : undefined);
    }, 250);
    return () => clearTimeout(tmr);
  }, [qInput, hostInput, statusInput, runIdInput]);

  React.useEffect(() => {
    if (!selected) {
      setFullRecord(null);
      setLoadingDetail(false);
      return;
    }
    const ac = new AbortController();
    setFullRecord(null);
    setLoadingDetail(true);
    void api
      .trafficRecord(selected.id, ac.signal)
      .then((rec) => {
        if (!ac.signal.aborted) setFullRecord(rec);
      })
      .catch(() => {
        // Keep list record fallback if detail request fails
      })
      .finally(() => {
        if (!ac.signal.aborted) setLoadingDetail(false);
      });
    return () => ac.abort();
  }, [selected]);

  const snap = useSnapshot(
    `traffic:list:${q}:${host}:${method}:${statusCode ?? ""}:${runId}`,
    (signal) =>
      api.traffic(
        {
          q: q || undefined,
          host: host || undefined,
          method: method === "all" ? undefined : method,
          status: statusCode,
          run_id: runId || undefined,
          limit: 200,
        },
        signal,
      ),
    15_000,
  );
  const items = snap.value?.items ?? [];

  const hasActiveFilter = Boolean(q || host || runId || statusCode !== undefined || method !== "all");
  function clearFilters() {
    setQInput("");
    setHostInput("");
    setStatusInput("");
    setRunIdInput("");
    setMethod("all");
    setQ("");
    setHost("");
    setStatusCode(undefined);
    setRunId("");
  }

  const activeRecord = fullRecord ?? selected;

  const columns = React.useMemo<ColumnDef<HttpRecord>[]>(
    () => [
      {
        key: "request",
        header: t("Method / URL"),
        mobile: "primary",
        headerClassName: "pl-4",
        className: "max-w-md pl-4",
        render: (r) => (
          <div className="flex min-w-0 items-center gap-2">
            <Badge variant="outline" className="shrink-0 font-mono text-[10px]">
              {r.method}
            </Badge>
            <span className="min-w-0 truncate font-mono text-xs" title={r.url}>
              {r.url}
            </span>
          </div>
        ),
      },
      {
        key: "status_code",
        header: t("Status"),
        mobile: "secondary",
        render: (r) => (
          <span className={cn("font-mono text-xs font-semibold tabular-nums", statusClass(r.status_code))}>
            {r.status_code || "ERR"}
          </span>
        ),
      },
      {
        key: "content_type",
        header: "Content-Type",
        mobile: "hidden",
        className: "text-muted-foreground max-w-36 truncate text-[11px]",
        render: (r) => r.content_type || "—",
      },
      {
        key: "duration_ms",
        header: t("Latency"),
        mobile: "secondary",
        render: (r) => <span className="font-mono text-xs tabular-nums">{r.duration_ms}ms</span>,
      },
      {
        key: "bytes_in",
        header: t("Size"),
        mobile: "meta",
        render: (r) => <span className="font-mono text-xs tabular-nums">{r.bytes_in} B</span>,
      },
      {
        key: "run_id",
        header: t("Source run"),
        mobile: "meta",
        render: (r) =>
          r.run_id ? (
            <Link
              href={`/runs/detail?id=${encodeURIComponent(r.run_id)}`}
              className="text-primary font-mono text-[11px] hover:underline"
              onClick={(e) => e.stopPropagation()}
            >
              {r.run_id.slice(0, 14)}
            </Link>
          ) : (
            <span className="text-muted-foreground font-mono text-[11px]">—</span>
          ),
      },
      {
        key: "ts",
        header: t("Time"),
        mobile: "meta",
        headerClassName: "pr-4 text-right",
        className: "text-muted-foreground pr-4 text-right text-xs whitespace-nowrap",
        render: (r) => formatRelativeTime(r.ts),
      },
    ],
    [],
  );

  return (
    <div className="grid min-w-0 gap-4 [&>*]:min-w-0">
      <PageHeader
        title={t("HTTP Traffic")}
        description={t(
          "Full HTTP requests and responses captured by run tools; Bots can also search and replay records via traffic_search / traffic_get.",
        )}
      />

      <DataToolbar
        search={
          <div className="relative">
            <SearchIcon className="text-muted-foreground pointer-events-none absolute top-1/2 left-2.5 size-4 -translate-y-1/2" />
            <Input
              value={qInput}
              onChange={(e) => setQInput(e.target.value)}
              placeholder={t("Search URL, request body, or response body…")}
              className="h-9 pl-8 text-xs"
            />
          </div>
        }
        filters={
          <>
            <Select value={method} onValueChange={setMethod}>
              <SelectTrigger className="h-9 w-28 shrink-0 font-mono text-xs" aria-label={t("HTTP method")}>
                <SelectValue />
              </SelectTrigger>
              <SelectContent>
                {HTTP_METHODS.map((m) => (
                  <SelectItem key={m} value={m} className="font-mono text-xs">
                    {m === "all" ? t("All methods") : m}
                  </SelectItem>
                ))}
              </SelectContent>
            </Select>
            <Input
              value={hostInput}
              onChange={(e) => setHostInput(e.target.value)}
              placeholder={t("Host…")}
              aria-label={t("Host")}
              className="h-9 w-36 shrink-0 font-mono text-xs"
            />
            <Input
              value={statusInput}
              onChange={(e) => setStatusInput(e.target.value)}
              placeholder={t("Status (e.g. 200)")}
              aria-label={t("HTTP status")}
              inputMode="numeric"
              className="h-9 w-28 shrink-0 font-mono text-xs"
            />
            <Input
              value={runIdInput}
              onChange={(e) => setRunIdInput(e.target.value)}
              placeholder={t("Run ID…")}
              aria-label={t("Run ID")}
              className="h-9 w-36 shrink-0 font-mono text-xs"
            />
            {hasActiveFilter && (
              <Button type="button" variant="ghost" size="sm" className="h-9 shrink-0 text-xs" onClick={clearFilters}>
                <XIcon className="size-3.5" />
                {t("Clear")}
              </Button>
            )}
          </>
        }
        onRefresh={() => void snap.refresh(true)}
        refreshing={snap.refreshing}
      />

      {snap.error && <ListError error={snap.error} onRetry={() => void snap.refresh(true)} />}

      <Card className="min-w-0 overflow-hidden shadow-none lg:shadow-none max-lg:border-0 max-lg:bg-transparent">
        <CardContent className="p-0">
          <ResponsiveDataTable
            columns={columns}
            rows={items}
            getRowKey={(r) => String(r.id)}
            onRowClick={(r) => setSelected(r)}
            loading={!snap.value && snap.refreshing}
            minTableWidth="min-w-[760px]"
            empty={{
              icon: <ArrowRightLeftIcon />,
              title: t("No HTTP traffic records yet"),
              description: t("Requests issued during runs will appear here automatically."),
            }}
          />
        </CardContent>
      </Card>

      <Dialog open={selected !== null} onOpenChange={(o) => !o && setSelected(null)}>
        <DialogContent size="xl">
          <DialogHeader>
            <DialogTitle className="flex flex-wrap items-center gap-2 font-mono text-xs break-all">
              {activeRecord && (
                <Badge variant="outline" className="shrink-0 font-mono text-[10px]">
                  {activeRecord.method}
                </Badge>
              )}
              <span>{activeRecord?.url}</span>
              {loadingDetail && <Loader2Icon className="text-muted-foreground size-3.5 shrink-0 animate-spin" />}
            </DialogTitle>
          </DialogHeader>
          <DialogBody>
            {activeRecord && (
              <div className="grid min-w-0 gap-3 text-xs md:grid-cols-2">
                <div className="min-w-0">
                  <div className="mb-1.5 flex items-center justify-between gap-2">
                    <p className="font-medium">{t("Request headers / body")}</p>
                    <CopyButton
                      text={`${activeRecord.req_headers ?? ""}\n\n${activeRecord.req_body ?? ""}`.trim()}
                      size="xs"
                      variant="ghost"
                    />
                  </div>
                  {loadingDetail && !fullRecord && !activeRecord.req_headers && !activeRecord.req_body ? (
                    <Skeleton className="h-44 w-full rounded-lg" />
                  ) : (
                    <pre className="bg-muted/50 max-h-96 overflow-auto rounded-lg border p-2.5 font-mono text-[11px] break-all whitespace-pre-wrap select-all">
                      {activeRecord.req_headers ?? ""}
                      {activeRecord.req_body ? `\n\n${activeRecord.req_body}` : ""}
                    </pre>
                  )}
                </div>
                <div className="min-w-0">
                  <div className="mb-1.5 flex items-center justify-between gap-2">
                    <p className="font-medium">
                      {t("Response (HTTP {status} · {ms}ms · {bytes} B)", {
                        status: activeRecord.status_code,
                        ms: activeRecord.duration_ms,
                        bytes: activeRecord.bytes_in,
                      })}
                    </p>
                    <CopyButton
                      text={`${activeRecord.resp_headers ?? ""}\n\n${activeRecord.resp_body ?? ""}`.trim()}
                      size="xs"
                      variant="ghost"
                    />
                  </div>
                  {loadingDetail && !fullRecord && activeRecord.resp_body_truncated ? (
                    <Skeleton className="h-44 w-full rounded-lg" />
                  ) : (
                    <pre className="bg-muted/50 max-h-96 overflow-auto rounded-lg border p-2.5 font-mono text-[11px] break-all whitespace-pre-wrap select-all">
                      {activeRecord.resp_headers ?? ""}
                      {"\n\n"}
                      {activeRecord.resp_body ?? ""}
                    </pre>
                  )}
                </div>
              </div>
            )}
          </DialogBody>
          <DialogFooter className="sm:items-center sm:justify-between">
            <div className="text-muted-foreground flex flex-wrap items-center gap-2 font-mono text-[11px]">
              {activeRecord?.run_id && (
                <Link
                  href={`/runs/detail?id=${encodeURIComponent(activeRecord.run_id)}`}
                  className="text-primary hover:underline"
                >
                  {t("Open run")} ({activeRecord.run_id.slice(0, 14)})
                </Link>
              )}
              {activeRecord?.ts && <span>{formatRelativeTime(activeRecord.ts)}</span>}
            </div>
            <Button type="button" variant="outline" size="sm" onClick={() => setSelected(null)}>
              {t("Close")}
            </Button>
          </DialogFooter>
        </DialogContent>
      </Dialog>
    </div>
  );
}
