"use client";

import * as React from "react";

import Link from "next/link";

import { DownloadIcon, ExternalLinkIcon, PlusIcon, RefreshCwIcon, SearchIcon, ServerIcon, Trash2Icon } from "lucide-react";
import { toast } from "sonner";

import { PageHeader } from "@/components/shell/app-shell";
import { Badge } from "@/components/ui/badge";
import { Button } from "@/components/ui/button";
import { Card, CardContent } from "@/components/ui/card";
import { Dialog, DialogContent, DialogFooter, DialogHeader, DialogTitle } from "@/components/ui/dialog";
import { Empty, EmptyDescription, EmptyHeader, EmptyMedia, EmptyTitle } from "@/components/ui/empty";
import { Input } from "@/components/ui/input";
import { Label } from "@/components/ui/label";
import { Select, SelectContent, SelectItem, SelectTrigger, SelectValue } from "@/components/ui/select";
import { Skeleton } from "@/components/ui/skeleton";
import { Table, TableBody, TableCell, TableHead, TableHeader, TableRow } from "@/components/ui/table";
import { Textarea } from "@/components/ui/textarea";
import { useQueryState } from "@/hooks/use-query-state";
import { useSnapshot } from "@/hooks/use-snapshot";
import { t } from "@/i18n";
import { api } from "@/lib/api";
import { formatRelativeTime } from "@/lib/time";
import type { AssetItem } from "@/lib/types";
import { cn } from "@/lib/utils";

const TYPES = ["root_domain", "subdomain", "ip", "service", "endpoint", "app"] as const;
const TYPE_LABELS: Record<string, string> = {
  root_domain: "根域名",
  subdomain: "子域名",
  ip: "IP 地址",
  service: "服务",
  endpoint: "Web 接口",
  app: "应用",
};

export default function AssetsPage() {
  const [typeFilter, setTypeFilter] = useQueryState("type", "all");
  const [qInput, setQInput] = React.useState("");
  const [q, setQ] = React.useState("");
  const [selected, setSelected] = React.useState<AssetItem | null>(null);
  const [noteText, setNoteText] = React.useState("");
  const [addOpen, setAddOpen] = React.useState(false);
  const [rawAdd, setRawAdd] = React.useState("");
  const [saving, setSaving] = React.useState(false);

  React.useEffect(() => {
    const tmr = setTimeout(() => setQ(qInput.trim()), 250);
    return () => clearTimeout(tmr);
  }, [qInput]);

  const snap = useSnapshot(
    `assets:list:${typeFilter}:${q}`,
    (signal) => api.assets({ type: typeFilter === "all" ? "" : typeFilter, q, limit: 300 }, signal),
    10_000,
  );

  const items = snap.value?.items ?? [];
  const counts = snap.value?.type_counts ?? {};

  function exportCsv() {
    const a = document.createElement("a");
    a.href = `/api/assets?format=csv&type=${typeFilter === "all" ? "" : encodeURIComponent(typeFilter)}&q=${encodeURIComponent(q)}`;
    a.download = "assets.csv";
    a.click();
  }

  return (
    <div className="grid gap-5">
      <PageHeader
        title="资产库"
        description="干净的新资产台账：由任务 Agent 与 Bot 自动沉淀、HTTP 流量自动提取，也可以手动批量导入。"
        actions={
          <>
            <Button type="button" variant="outline" size="sm" onClick={exportCsv}>
              <DownloadIcon />
              导出 CSV
            </Button>
            <Button type="button" variant="outline" size="sm" onClick={() => setAddOpen(true)}>
              <PlusIcon />
              手动添加资产
            </Button>
            <Button type="button" variant="outline" size="sm" onClick={() => void snap.refresh(true)}>
              <RefreshCwIcon className={cn(snap.refreshing && "animate-spin")} />
              {t("Refresh")}
            </Button>
          </>
        }
      />

      <div className="grid grid-cols-3 gap-3 md:grid-cols-6">
        {TYPES.map((tKey) => (
          <button
            key={tKey}
            type="button"
            onClick={() => setTypeFilter(typeFilter === tKey ? "all" : tKey)}
            className={cn(
              "rounded-lg border p-3 text-left transition-colors",
              typeFilter === tKey ? "border-primary bg-primary/5" : "hover:bg-muted/40",
            )}
          >
            <p className="text-muted-foreground text-xs">{TYPE_LABELS[tKey]}</p>
            <p className="mt-1 text-xl font-semibold tabular-nums">{counts[tKey] ?? 0}</p>
          </button>
        ))}
      </div>

      <div className="relative max-w-md">
        <SearchIcon className="text-muted-foreground absolute top-2.5 left-2.5 size-4" />
        <Input value={qInput} onChange={(e) => setQInput(e.target.value)} placeholder="搜索域名、IP、URL、标题…" className="h-9 pl-8 text-xs" />
      </div>

      <Card className="shadow-none">
        <CardContent className="p-0">
          {!snap.value && snap.refreshing ? (
            <div className="space-y-2 p-4">
              <Skeleton className="h-10 w-full" />
              <Skeleton className="h-10 w-full" />
            </div>
          ) : items.length === 0 ? (
            <Empty className="py-14">
              <EmptyHeader>
                <EmptyMedia variant="icon">
                  <ServerIcon />
                </EmptyMedia>
                <EmptyTitle>还没有资产</EmptyTitle>
                <EmptyDescription>在「作战态势」里给总管 Bot 一个目标开始侦察，发现的域名、IP、服务会自动汇总到这里。</EmptyDescription>
              </EmptyHeader>
            </Empty>
          ) : (
            <div className="overflow-x-auto">
              <Table>
                <TableHeader>
                  <TableRow className="bg-muted/30 hover:bg-muted/30">
                    <TableHead className="pl-4">类型 / 价值分</TableHead>
                    <TableHead>资产标识</TableHead>
                    <TableHead>标题 / 服务</TableHead>
                    <TableHead>指纹 / 标签</TableHead>
                    <TableHead>状态</TableHead>
                    <TableHead className="pr-4 text-right">最后发现</TableHead>
                  </TableRow>
                </TableHeader>
                <TableBody>
                  {items.map((a) => (
                    <TableRow
                      key={a.id}
                      className="cursor-pointer"
                      onClick={() => {
                        setSelected(a);
                        setNoteText(a.notes || "");
                      }}
                    >
                      <TableCell className="pl-4">
                        <div className="flex items-center gap-1.5">
                          <Badge variant="secondary" className="text-[10px]">
                            {TYPE_LABELS[a.type] || a.type}
                          </Badge>
                          <span
                            className={cn(
                              "font-mono text-xs font-semibold",
                              a.triage_score >= 80 ? "text-red-500" : a.triage_score >= 60 ? "text-amber-500" : "text-muted-foreground",
                            )}
                          >
                            {a.triage_score}
                          </span>
                        </div>
                      </TableCell>
                      <TableCell className="font-mono text-xs">
                        <span>{a.domain || a.ip || a.url || a.app_name}</span>
                        {(a.port ?? 0) > 0 && !a.url && <span className="text-muted-foreground">:{a.port}</span>}
                        {a.url && a.domain && <span className="text-muted-foreground ml-1">:{a.port}</span>}
                      </TableCell>
                      <TableCell className="max-w-56 truncate text-xs">{a.page_title || a.service_name || "—"}</TableCell>
                      <TableCell className="text-muted-foreground max-w-40 truncate text-[11px]">
                        {(a.technologies ?? []).slice(0, 3).join(", ") || "—"}
                      </TableCell>
                      <TableCell className="font-mono text-xs">{(a.status_code ?? 0) > 0 ? a.status_code : "—"}</TableCell>
                      <TableCell className="text-muted-foreground pr-4 text-right text-xs">{formatRelativeTime(a.last_seen)}</TableCell>
                    </TableRow>
                  ))}
                </TableBody>
              </Table>
            </div>
          )}
        </CardContent>
      </Card>

      {/* Asset detail dialog */}
      <Dialog open={selected !== null} onOpenChange={(o) => !o && setSelected(null)}>
        <DialogContent className="sm:max-w-lg">
          <DialogHeader>
            <DialogTitle className="font-mono text-sm">{selected?.domain || selected?.ip || selected?.url}</DialogTitle>
          </DialogHeader>
          {selected && (
            <div className="space-y-3 text-xs">
              <div className="grid grid-cols-2 gap-2 rounded-md border p-3">
                <div>
                  <span className="text-muted-foreground">类型：</span>
                  {TYPE_LABELS[selected.type] || selected.type}
                </div>
                <div>
                  <span className="text-muted-foreground">价值分：</span>
                  {selected.triage_score}
                </div>
                {selected.ip && (
                  <div>
                    <span className="text-muted-foreground">IP：</span>
                    <span className="font-mono">{selected.ip}</span>
                  </div>
                )}
                {(selected.port ?? 0) > 0 && (
                  <div>
                    <span className="text-muted-foreground">端口：</span>
                    <span className="font-mono">{selected.port}</span>
                  </div>
                )}
                {selected.triage_reason && <div className="col-span-2 text-muted-foreground">{selected.triage_reason}</div>}
              </div>
              {selected.url && (
                <a href={selected.url} target="_blank" rel="noreferrer" className="text-primary inline-flex items-center gap-1 font-mono text-xs hover:underline">
                  {selected.url}
                  <ExternalLinkIcon className="size-3" />
                </a>
              )}
              <div className="grid gap-1.5">
                <Label className="text-xs">备注（Bot 可通过 list_assets 读到）</Label>
                <Textarea rows={3} value={noteText} onChange={(e) => setNoteText(e.target.value)} className="text-xs" />
              </div>
            </div>
          )}
          <DialogFooter className="justify-between sm:justify-between">
            <Button
              type="button"
              variant="ghost"
              size="sm"
              className="text-destructive"
              onClick={() => {
                if (!selected) return;
                void api.deleteAsset(selected.id).then(() => {
                  toast.success("已删除该资产");
                  setSelected(null);
                  void snap.refresh(true);
                });
              }}
            >
              <Trash2Icon className="size-3.5" />
              删除
            </Button>
            <div className="flex gap-2">
              <Button type="button" variant="outline" size="sm" onClick={() => setSelected(null)}>
                关闭
              </Button>
              <Button
                type="button"
                size="sm"
                disabled={saving}
                onClick={() => {
                  if (!selected) return;
                  setSaving(true);
                  void api
                    .patchAsset(selected.id, { notes: noteText })
                    .then(() => {
                      toast.success("备注已保存");
                      setSelected(null);
                      void snap.refresh(true);
                    })
                    .finally(() => setSaving(false));
                }}
              >
                保存备注
              </Button>
            </div>
          </DialogFooter>
        </DialogContent>
      </Dialog>

      {/* Manual add */}
      <Dialog open={addOpen} onOpenChange={setAddOpen}>
        <DialogContent className="sm:max-w-lg">
          <DialogHeader>
            <DialogTitle>手动添加资产</DialogTitle>
          </DialogHeader>
          <div className="space-y-2 text-xs">
            <p className="text-muted-foreground">每行一个目标（域名、URL 或 IP:端口），自动识别类型并入库。</p>
            <Textarea
              rows={6}
              value={rawAdd}
              onChange={(e) => setRawAdd(e.target.value)}
              placeholder={"example.com\nhttps://admin.example.com/login\n203.0.113.10:8080"}
              className="font-mono text-xs"
            />
          </div>
          <DialogFooter>
            <Button type="button" variant="outline" onClick={() => setAddOpen(false)}>
              取消
            </Button>
            <Button
              type="button"
              onClick={() => {
                const lines = rawAdd
                  .split("\n")
                  .map((l) => l.trim())
                  .filter(Boolean);
                const inputs = lines.map((l) =>
                  l.startsWith("http") ? { type: "service", url: l } : { domain: l, type: l.includes(".") ? "root_domain" : "ip" },
                );
                void api.createAssets(inputs).then(() => {
                  toast.success(`已导入 ${lines.length} 个资产`);
                  setAddOpen(false);
                  setRawAdd("");
                  void snap.refresh(true);
                });
              }}
            >
              导入
            </Button>
          </DialogFooter>
        </DialogContent>
      </Dialog>
    </div>
  );
}
