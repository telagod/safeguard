"use client";

import * as React from "react";

import Link from "next/link";

import { RefreshCwIcon, SearchIcon } from "lucide-react";

import { PageHeader } from "@/components/shell/app-shell";
import { Badge } from "@/components/ui/badge";
import { Button } from "@/components/ui/button";
import { Card, CardContent } from "@/components/ui/card";
import { Dialog, DialogContent, DialogHeader, DialogTitle } from "@/components/ui/dialog";
import { Input } from "@/components/ui/input";
import { Skeleton } from "@/components/ui/skeleton";
import { Table, TableBody, TableCell, TableHead, TableHeader, TableRow } from "@/components/ui/table";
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

  return (
    <div className="grid gap-5">
      <PageHeader
        title="HTTP 流量库"
        description="任务中通过 ./.orch-bin/orch-platform http 发起的请求会自动在此记录完整请求与响应；Bot 也可以用 traffic_search / traffic_get 检索回放。"
        actions={
          <Button type="button" variant="outline" size="sm" onClick={() => void snap.refresh(true)}>
            <RefreshCwIcon className={cn(snap.refreshing && "animate-spin")} />
            {t("Refresh")}
          </Button>
        }
      />

      <div className="relative max-w-md">
        <SearchIcon className="text-muted-foreground absolute top-2.5 left-2.5 size-4" />
        <Input
          value={qInput}
          onChange={(e) => setQInput(e.target.value)}
          placeholder="搜索 URL、请求体或响应内容…"
          className="h-9 pl-8 text-xs"
        />
      </div>

      <Card className="shadow-none">
        <CardContent className="p-0">
          {!snap.value && snap.refreshing ? (
            <div className="space-y-2 p-4">
              <Skeleton className="h-10 w-full" />
              <Skeleton className="h-10 w-full" />
            </div>
          ) : items.length === 0 ? (
            <div className="text-muted-foreground py-14 text-center text-xs">
              还没有 HTTP 流量记录。当任务使用 ./.orch-bin/orch-platform http 发起请求后会自动出现在这里。
            </div>
          ) : (
            <div className="overflow-x-auto">
              <Table>
                <TableHeader>
                  <TableRow className="bg-muted/30 hover:bg-muted/30">
                    <TableHead className="pl-4">状态</TableHead>
                    <TableHead>方法</TableHead>
                    <TableHead>URL</TableHead>
                    <TableHead>Content-Type</TableHead>
                    <TableHead>大小</TableHead>
                    <TableHead>耗时</TableHead>
                    <TableHead className="pr-4 text-right">时间</TableHead>
                  </TableRow>
                </TableHeader>
                <TableBody>
                  {items.map((r) => (
                    <TableRow key={r.id} className="cursor-pointer" onClick={() => setSelected(r)}>
                      <TableCell className={cn("pl-4 font-mono text-xs font-semibold", statusClass(r.status_code))}>
                        {r.status_code || "ERR"}
                      </TableCell>
                      <TableCell>
                        <Badge variant="outline" className="font-mono text-[10px]">
                          {r.method}
                        </Badge>
                      </TableCell>
                      <TableCell className="max-w-md truncate font-mono text-xs">{r.url}</TableCell>
                      <TableCell className="text-muted-foreground max-w-36 truncate text-[11px]">{r.content_type || "—"}</TableCell>
                      <TableCell className="font-mono text-xs">{r.bytes_in} B</TableCell>
                      <TableCell className="font-mono text-xs">{r.duration_ms}ms</TableCell>
                      <TableCell className="text-muted-foreground pr-4 text-right text-xs">{formatRelativeTime(r.ts)}</TableCell>
                    </TableRow>
                  ))}
                </TableBody>
              </Table>
            </div>
          )}
        </CardContent>
      </Card>

      <Dialog open={selected !== null} onOpenChange={(o) => !o && setSelected(null)}>
        <DialogContent className="max-h-[85dvh] overflow-y-auto sm:max-w-3xl">
          <DialogHeader>
            <DialogTitle className="font-mono text-xs break-all">
              {selected?.method} {selected?.url}
            </DialogTitle>
          </DialogHeader>
          {selected && (
            <div className="grid gap-3 text-xs md:grid-cols-2">
              <div>
                <p className="mb-1 font-medium">请求头 / 请求体</p>
                <pre className="bg-muted/50 max-h-64 overflow-auto rounded border p-2 font-mono text-[11px] break-all whitespace-pre-wrap">
                  {selected.req_headers || ""}
                  {"\n"}
                  {selected.req_body || ""}
                </pre>
              </div>
              <div>
                <p className="mb-1 font-medium">响应（HTTP {selected.status_code} · {selected.duration_ms}ms）</p>
                <pre className="bg-muted/50 max-h-64 overflow-auto rounded border p-2 font-mono text-[11px] break-all whitespace-pre-wrap">
                  {selected.resp_headers || ""}
                  {"\n\n"}
                  {selected.resp_body || ""}
                  {selected.resp_body_truncated ? "\n…[body truncated in list view]" : ""}
                </pre>
              </div>
            </div>
          )}
        </DialogContent>
      </Dialog>
    </div>
  );
}
