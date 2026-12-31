"use client";

import * as React from "react";

import Link from "next/link";

import { ArrowRightLeftIcon, SearchIcon } from "lucide-react";

import { DataToolbar } from "@/components/data/data-toolbar";
import { ListError } from "@/components/data/list-state";
import { type ColumnDef, ResponsiveDataTable } from "@/components/data/responsive-data-table";
import { PageHeader } from "@/components/shell/app-shell";
import { Badge } from "@/components/ui/badge";
import { Button } from "@/components/ui/button";
import { Card, CardContent } from "@/components/ui/card";
import { Dialog, DialogBody, DialogContent, DialogFooter, DialogHeader, DialogTitle } from "@/components/ui/dialog";
import { Input } from "@/components/ui/input";
import { useSnapshot } from "@/hooks/use-snapshot";
import { t } from "@/i18n";
import { api } from "@/lib/api";
import { formatRelativeTime } from "@/lib/time";
import type { HttpRecord } from "@/lib/types";
import { cn } from "@/lib/utils";

function statusClass(s: number) {
  if (s >= 200 && s < 300) return "text-emerald-600 dark:text-emerald-400";
  if (s >= 300 && s < 400) return "text-blue-500";
  if (s >= 400 && s < 500) return "text-amber-500";
  if (s >= 500) return "text-red-500";
  return "text-muted-foreground";
}

export default function TrafficPage() {
  const [qInput, setQInput] = React.useState("");
  const [q, setQ] = React.useState("");
  const [selected, setSelected] = React.useState<HttpRecord | null>(null);

  React.useEffect(() => {
    const tmr = setTimeout(() => setQ(qInput.trim()), 250);
    return () => clearTimeout(tmr);
  }, [qInput]);

  const snap = useSnapshot(
    `traffic:list:${q}`,
    (signal) => api.traffic({ q, limit: 200 }, signal),
    15_000,
  );
  const items = snap.value?.items ?? [];

  const columns = React.useMemo<ColumnDef<HttpRecord>[]>(
    () => [
      {
        key: "request",
        header: "方法 / URL",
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
        header: "状态",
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
        header: "耗时",
        mobile: "secondary",
        render: (r) => <span className="font-mono text-xs tabular-nums">{r.duration_ms}ms</span>,
      },
      {
        key: "bytes_in",
        header: "大小",
        mobile: "meta",
        render: (r) => <span className="font-mono text-xs tabular-nums">{r.bytes_in} B</span>,
      },
      {
        key: "run_id",
        header: "来源任务",
        mobile: "meta",
        render: (r) =>
          r.run_id ? (
            <Link
              href={`/runs/detail?id=${encodeURIComponent(r.run_id)}`}
              className="text-primary font-mono text-[11px] hover:underline"
              onClick={(e) => e.stopPropagation()}
            >
              {r.run_id.slice(0, 12)}
            </Link>
          ) : (
            <span className="text-muted-foreground font-mono text-[11px]">—</span>
          ),
      },
      {
        key: "ts",
        header: "时间",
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
        title="HTTP 流量库"
        description="任务中通过 ./.orch-bin/orch-platform http 发起的请求会自动在此记录完整请求与响应；Bot 也可以用 traffic_search / traffic_get 检索回放。"
      />

      <DataToolbar
        search={
          <div className="relative">
            <SearchIcon className="text-muted-foreground pointer-events-none absolute top-1/2 left-2.5 size-4 -translate-y-1/2" />
            <Input
              value={qInput}
              onChange={(e) => setQInput(e.target.value)}
              placeholder="搜索 URL、请求体或响应内容…"
              className="h-9 pl-8 text-xs"
            />
          </div>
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
              title: "还没有 HTTP 流量记录",
              description: "当任务使用 ./.orch-bin/orch-platform http 发起请求后会自动出现在这里。",
            }}
          />
        </CardContent>
      </Card>

      <Dialog open={selected !== null} onOpenChange={(o) => !o && setSelected(null)}>
        <DialogContent size="xl">
          <DialogHeader>
            <DialogTitle className="flex flex-wrap items-center gap-2 font-mono text-xs break-all">
              {selected && (
                <Badge variant="outline" className="shrink-0 font-mono text-[10px]">
                  {selected.method}
                </Badge>
              )}
              <span>{selected?.url}</span>
            </DialogTitle>
          </DialogHeader>
          <DialogBody>
            {selected && (
              <div className="grid min-w-0 gap-3 text-xs md:grid-cols-2">
                <div className="min-w-0">
                  <p className="mb-1.5 font-medium">请求头 / 请求体</p>
                  <pre className="bg-muted/50 max-h-80 overflow-auto rounded-lg border p-2.5 font-mono text-[11px] break-all whitespace-pre-wrap">
                    {selected.req_headers || ""}
                    {"\n"}
                    {selected.req_body || ""}
                  </pre>
                </div>
                <div className="min-w-0">
                  <p className="mb-1.5 font-medium">
                    响应（HTTP {selected.status_code} · {selected.duration_ms}ms · {selected.bytes_in} B）
                  </p>
                  <pre className="bg-muted/50 max-h-80 overflow-auto rounded-lg border p-2.5 font-mono text-[11px] break-all whitespace-pre-wrap">
                    {selected.resp_headers || ""}
                    {"\n\n"}
                    {selected.resp_body || ""}
                    {selected.resp_body_truncated ? "\n…[body truncated in list view]" : ""}
                  </pre>
                </div>
              </div>
            )}
          </DialogBody>
          <DialogFooter className="sm:items-center sm:justify-between">
            <div className="text-muted-foreground flex flex-wrap items-center gap-2 font-mono text-[11px]">
              {selected?.run_id && (
                <Link
                  href={`/runs/detail?id=${encodeURIComponent(selected.run_id)}`}
                  className="text-primary hover:underline"
                >
                  {t("Open run")} ({selected.run_id.slice(0, 14)})
                </Link>
              )}
              {selected?.ts && <span>{formatRelativeTime(selected.ts)}</span>}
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
