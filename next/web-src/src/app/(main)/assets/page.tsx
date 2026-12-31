"use client";

import * as React from "react";

import { DownloadIcon, ExternalLinkIcon, PlusIcon, SearchIcon, ServerIcon, Trash2Icon } from "lucide-react";
import { toast } from "sonner";

import { DataToolbar } from "@/components/data/data-toolbar";
import { ListError } from "@/components/data/list-state";
import { type ColumnDef, ResponsiveDataTable } from "@/components/data/responsive-data-table";
import { PageHeader } from "@/components/shell/app-shell";
import { Badge } from "@/components/ui/badge";
import { Button } from "@/components/ui/button";
import { Card, CardContent } from "@/components/ui/card";
import { Dialog, DialogBody, DialogContent, DialogFooter, DialogHeader, DialogTitle } from "@/components/ui/dialog";
import { KeyValueGrid, KeyValueItem } from "@/components/ui/form-grid";
import { Input } from "@/components/ui/input";
import { Label } from "@/components/ui/label";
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
    15_000,
  );

  const items = snap.value?.items ?? [];
  const counts = snap.value?.type_counts ?? {};

  function exportCsv() {
    const a = document.createElement("a");
    a.href = `/api/assets?format=csv&type=${typeFilter === "all" ? "" : encodeURIComponent(typeFilter)}&q=${encodeURIComponent(q)}`;
    a.download = "assets.csv";
    a.click();
  }

  const columns = React.useMemo<ColumnDef<AssetItem>[]>(
    () => [
      {
        key: "value",
        header: "资产标识",
        mobile: "primary",
        headerClassName: "pl-4",
        className: "pl-4 font-mono text-xs break-all",
        render: (a) => (
          <div className="flex min-w-0 flex-wrap items-center gap-1.5">
            <Badge variant="secondary" className="shrink-0 text-[10px]">
              {TYPE_LABELS[a.type] || a.type}
            </Badge>
            <span className="min-w-0 font-mono text-xs font-medium break-all">
              {a.domain || a.ip || a.url || a.app_name}
              {(a.port ?? 0) > 0 && !a.url ? `:${a.port}` : ""}
              {a.url && a.domain && (a.port ?? 0) > 0 ? `:${a.port}` : ""}
            </span>
          </div>
        ),
      },
      {
        key: "score",
        header: "价值分",
        mobile: "secondary",
        render: (a) => (
          <span
            className={cn(
              "font-mono text-xs font-semibold tabular-nums",
              a.triage_score >= 80 ? "text-red-500" : a.triage_score >= 60 ? "text-amber-500" : "text-muted-foreground",
            )}
          >
            {a.triage_score}
          </span>
        ),
      },
      {
        key: "title",
        header: "标题 / 服务",
        mobile: "secondary",
        className: "max-w-56 truncate text-xs",
        render: (a) => a.page_title || a.service_name || "—",
      },
      {
        key: "tech",
        header: "指纹 / 标签",
        mobile: "meta",
        className: "text-muted-foreground max-w-44 truncate text-[11px]",
        render: (a) => (a.technologies ?? []).slice(0, 3).join(", ") || "—",
      },
      {
        key: "status_code",
        header: "状态",
        mobile: "meta",
        render: (a) => (
          <span className="font-mono text-xs tabular-nums">{(a.status_code ?? 0) > 0 ? a.status_code : "—"}</span>
        ),
      },
      {
        key: "last_seen",
        header: "最后发现",
        mobile: "meta",
        headerClassName: "pr-4 text-right",
        className: "text-muted-foreground pr-4 text-right text-xs whitespace-nowrap",
        render: (a) => formatRelativeTime(a.last_seen),
      },
    ],
    [],
  );

  return (
    <div className="grid min-w-0 gap-4 [&>*]:min-w-0">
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
          </>
        }
      />

      <div className="grid grid-cols-2 gap-2.5 sm:grid-cols-3 md:grid-cols-6">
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

      <DataToolbar
        search={
          <div className="relative">
            <SearchIcon className="text-muted-foreground pointer-events-none absolute top-1/2 left-2.5 size-4 -translate-y-1/2" />
            <Input
              value={qInput}
              onChange={(e) => setQInput(e.target.value)}
              placeholder="搜索域名、IP、URL、标题…"
              className="h-9 pl-8 text-xs"
            />
          </div>
        }
        onRefresh={() => void snap.refresh(true)}
        refreshing={snap.refreshing}
      />

      {snap.error && <ListError error={snap.error} onRetry={() => void snap.refresh(true)} />}

      <Card className="min-w-0 overflow-hidden shadow-none max-lg:border-0 max-lg:bg-transparent">
        <CardContent className="p-0">
          <ResponsiveDataTable
            columns={columns}
            rows={items}
            getRowKey={(a) => String(a.id)}
            onRowClick={(a) => {
              setSelected(a);
              setNoteText(a.notes || "");
            }}
            loading={!snap.value && snap.refreshing}
            minTableWidth="min-w-[740px]"
            empty={{
              icon: <ServerIcon />,
              title: "还没有资产",
              description: "在「作战态势」里给总管 Bot 一个目标开始侦察，发现的域名、IP、服务会自动汇总到这里。",
            }}
          />
        </CardContent>
      </Card>

      {/* Asset detail dialog */}
      <Dialog open={selected !== null} onOpenChange={(o) => !o && setSelected(null)}>
        <DialogContent size="lg">
          <DialogHeader>
            <DialogTitle className="font-mono text-sm break-all">
              {selected?.domain || selected?.ip || selected?.url}
            </DialogTitle>
          </DialogHeader>
          <DialogBody>
            {selected && (
              <div className="space-y-3 text-xs">
                <div className="rounded-lg border p-3">
                  <KeyValueGrid cols={2}>
                    <KeyValueItem label="类型" value={TYPE_LABELS[selected.type] || selected.type} />
                    <KeyValueItem label="价值分" value={selected.triage_score} mono />
                    {selected.ip && <KeyValueItem label="IP" value={selected.ip} mono />}
                    {(selected.port ?? 0) > 0 && <KeyValueItem label="端口" value={selected.port} mono />}
                  </KeyValueGrid>
                  {selected.triage_reason && (
                    <p className="text-muted-foreground mt-2 border-t pt-2">{selected.triage_reason}</p>
                  )}
                </div>
                {selected.url && (
                  <a
                    href={selected.url}
                    target="_blank"
                    rel="noreferrer"
                    className="text-primary inline-flex max-w-full items-center gap-1 font-mono text-xs break-all hover:underline"
                  >
                    <span className="min-w-0 break-all">{selected.url}</span>
                    <ExternalLinkIcon className="size-3 shrink-0" />
                  </a>
                )}
                <div className="grid gap-1.5">
                  <Label className="text-xs">备注（Bot 可通过 list_assets 读到）</Label>
                  <Textarea rows={3} value={noteText} onChange={(e) => setNoteText(e.target.value)} className="text-xs" />
                </div>
              </div>
            )}
          </DialogBody>
          <DialogFooter className="sm:items-center sm:justify-between">
            <Button
              type="button"
              variant="ghost"
              size="sm"
              className="text-destructive justify-start"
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
            <div className="flex flex-col-reverse gap-2 sm:flex-row">
              <Button type="button" variant="outline" size="sm" onClick={() => setSelected(null)}>
                {t("Close")}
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
        <DialogContent size="lg">
          <DialogHeader>
            <DialogTitle>手动添加资产</DialogTitle>
          </DialogHeader>
          <DialogBody>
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
          </DialogBody>
          <DialogFooter>
            <Button type="button" variant="outline" onClick={() => setAddOpen(false)}>
              {t("Cancel")}
            </Button>
            <Button
              type="button"
              onClick={() => {
                const lines = rawAdd
                  .split("\n")
                  .map((l) => l.trim())
                  .filter(Boolean);
                const inputs = lines.map((l) =>
                  l.startsWith("http")
                    ? { type: "service", url: l }
                    : { domain: l, type: l.includes(".") ? "root_domain" : "ip" },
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
