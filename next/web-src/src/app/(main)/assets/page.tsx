"use client";

import * as React from "react";

import {
  DownloadIcon,
  ExternalLinkIcon,
  Loader2Icon,
  PlusIcon,
  SearchIcon,
  ServerIcon,
  Trash2Icon,
  XIcon,
} from "lucide-react";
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
import { Select, SelectContent, SelectItem, SelectTrigger, SelectValue } from "@/components/ui/select";
import { Textarea } from "@/components/ui/textarea";
import { useQueryState } from "@/hooks/use-query-state";
import { useSnapshot } from "@/hooks/use-snapshot";
import { t } from "@/i18n";
import { api } from "@/lib/api";
import { downloadAuthorizedFile } from "@/lib/download";
import { formatRelativeTime } from "@/lib/time";
import type { AssetItem } from "@/lib/types";
import { cn } from "@/lib/utils";

const PAGE_SIZE = 50;
const TYPES = ["root_domain", "subdomain", "ip", "service", "endpoint", "app"] as const;
const TYPE_LABELS: Record<string, () => string> = {
  root_domain: () => t("Root domain"),
  subdomain: () => t("Subdomain"),
  ip: () => t("IP address"),
  service: () => t("Service"),
  endpoint: () => t("Web endpoint"),
  app: () => t("Application"),
};

const TRIAGE_CATEGORIES: { value: string; label: () => string }[] = [
  { value: "data_storage", label: () => t("Data storage / cache / search") },
  { value: "admin_panel", label: () => t("Admin panel / login") },
  { value: "api_endpoint", label: () => t("API / Web endpoint") },
  { value: "nonstandard_service", label: () => t("Non-standard port service") },
  { value: "subdomain", label: () => t("Subdomain") },
  { value: "infrastructure", label: () => t("Infrastructure / domain") },
];

const MIN_SCORE_OPTIONS = ["0", "40", "60", "70", "85", "90"] as const;

const IPV4_RE = /^(?:\d{1,3}\.){3}\d{1,3}$/;

function parseAssetLine(rawLine: string): Record<string, string | number | undefined> {
  const line = rawLine.trim();
  if (/^https?:\/\//i.test(line)) {
    try {
      const u = new URL(line);
      const host = u.hostname;
      const port = u.port ? Number.parseInt(u.port, 10) : undefined;
      const isIp = IPV4_RE.test(host);
      const hasPath = Boolean(u.pathname && u.pathname !== "/");
      return {
        type: hasPath ? "endpoint" : "service",
        url: line,
        ...(isIp ? { ip: host } : { domain: host }),
        ...(port && Number.isFinite(port) && port > 0 ? { port } : {}),
      };
    } catch {
      return { type: "service", url: line };
    }
  }

  // host:port or ip:port
  const colonIdx = line.lastIndexOf(":");
  if (colonIdx > 0 && !line.includes("/")) {
    const hostPart = line.slice(0, colonIdx).trim();
    const portPart = Number.parseInt(line.slice(colonIdx + 1).trim(), 10);
    if (Number.isFinite(portPart) && portPart > 0 && portPart <= 65535) {
      if (IPV4_RE.test(hostPart)) {
        return { type: "service", ip: hostPart, port: portPart };
      }
      return { type: "service", domain: hostPart, port: portPart };
    }
  }

  if (IPV4_RE.test(line)) {
    return { type: "ip", ip: line };
  }

  const parts = line.split(".").filter(Boolean);
  return {
    type: parts.length > 2 ? "subdomain" : "root_domain",
    domain: line,
  };
}

export default function AssetsPage() {
  const [typeFilter, setTypeFilter] = useQueryState("type", "all");
  const [qInput, setQInput] = React.useState("");
  const [q, setQ] = React.useState("");
  const [minScore, setMinScore] = React.useState("0");
  const [triageCategory, setTriageCategory] = React.useState("all");
  const [triageStatusInput, setTriageStatusInput] = React.useState("");
  const [triageStatus, setTriageStatus] = React.useState("");
  const [page, setPage] = React.useState(0);

  const [selected, setSelected] = React.useState<AssetItem | null>(null);
  const [noteText, setNoteText] = React.useState("");
  const [addOpen, setAddOpen] = React.useState(false);
  const [rawAdd, setRawAdd] = React.useState("");
  const [saving, setSaving] = React.useState(false);
  const [exporting, setExporting] = React.useState(false);

  React.useEffect(() => {
    const tmr = setTimeout(() => {
      setQ(qInput.trim());
      setPage(0);
    }, 250);
    return () => clearTimeout(tmr);
  }, [qInput]);

  React.useEffect(() => {
    const tmr = setTimeout(() => {
      setTriageStatus(triageStatusInput.trim());
      setPage(0);
    }, 250);
    return () => clearTimeout(tmr);
  }, [triageStatusInput]);

  const minScoreNum = Number(minScore) || 0;
  const offset = page * PAGE_SIZE;

  const queryParams = React.useMemo(
    () => ({
      type: typeFilter === "all" ? undefined : typeFilter,
      q: q || undefined,
      min_score: minScoreNum > 0 ? minScoreNum : undefined,
      triage_category: triageCategory === "all" ? undefined : triageCategory,
      triage_status: triageStatus || undefined,
    }),
    [typeFilter, q, minScoreNum, triageCategory, triageStatus],
  );

  const snap = useSnapshot(
    `assets:list:${typeFilter}:${q}:${minScoreNum}:${triageCategory}:${triageStatus}:${page}:${PAGE_SIZE}`,
    (signal) => api.assets({ ...queryParams, limit: PAGE_SIZE, offset }, signal),
    15_000,
  );

  const items = snap.value?.items ?? [];
  const total = snap.value?.total ?? items.length;
  const counts = snap.value?.type_counts ?? {};
  const pageCount = Math.max(1, Math.ceil(total / PAGE_SIZE));
  const rangeStart = total === 0 ? 0 : offset + 1;
  const rangeEnd = total === 0 ? 0 : Math.min(offset + items.length, total);

  const extraCategories = React.useMemo(() => {
    const known = new Set(TRIAGE_CATEGORIES.map((c) => c.value));
    const extras = new Set<string>();
    for (const item of items) {
      if (item.triage_category && !known.has(item.triage_category)) {
        extras.add(item.triage_category);
      }
    }
    return [...extras].sort();
  }, [items]);

  const hasActiveFilter =
    typeFilter !== "all" || Boolean(q) || minScoreNum > 0 || triageCategory !== "all" || Boolean(triageStatus);

  function clearFilters() {
    setTypeFilter("all");
    setQInput("");
    setQ("");
    setMinScore("0");
    setTriageCategory("all");
    setTriageStatusInput("");
    setTriageStatus("");
    setPage(0);
  }

  async function handleExportCsv() {
    setExporting(true);
    try {
      await downloadAuthorizedFile(api.assetsExportUrl(queryParams), "assets.csv");
      toast.success(t("Exported CSV"));
    } catch (err) {
      toast.error((err as Error).message);
    } finally {
      setExporting(false);
    }
  }

  const columns = React.useMemo<ColumnDef<AssetItem>[]>(
    () => [
      {
        key: "value",
        header: t("Asset identifier"),
        mobile: "primary",
        headerClassName: "pl-4",
        className: "pl-4 font-mono text-xs break-all",
        render: (a) => (
          <div className="flex min-w-0 flex-wrap items-center gap-1.5">
            <Badge variant="secondary" className="shrink-0 text-[10px]">
              {TYPE_LABELS[a.type]?.() || a.type}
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
        header: t("Score"),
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
        header: t("Title / Service"),
        mobile: "secondary",
        className: "max-w-56 truncate text-xs",
        render: (a) => a.page_title || a.service_name || "—",
      },
      {
        key: "tech",
        header: t("Fingerprints / Tags"),
        mobile: "meta",
        className: "text-muted-foreground max-w-44 truncate text-[11px]",
        render: (a) => (a.technologies ?? []).slice(0, 3).join(", ") || "—",
      },
      {
        key: "status_code",
        header: t("Status"),
        mobile: "meta",
        render: (a) => (
          <span className="font-mono text-xs tabular-nums">{(a.status_code ?? 0) > 0 ? a.status_code : "—"}</span>
        ),
      },
      {
        key: "last_seen",
        header: t("Last seen"),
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
        title={t("Assets")}
        description={t(
          "Clean asset ledger populated automatically by run Agents, Bots, and HTTP traffic, or imported manually.",
        )}
        actions={
          <>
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
            <Button type="button" variant="outline" size="sm" onClick={() => setAddOpen(true)}>
              <PlusIcon />
              {t("Add assets")}
            </Button>
          </>
        }
      />

      <div className="grid grid-cols-2 gap-2.5 sm:grid-cols-3 md:grid-cols-6">
        {TYPES.map((tKey) => (
          <button
            key={tKey}
            type="button"
            onClick={() => {
              setTypeFilter(typeFilter === tKey ? "all" : tKey);
              setPage(0);
            }}
            className={cn(
              "rounded-lg border p-3 text-left transition-colors",
              typeFilter === tKey ? "border-primary bg-primary/5" : "hover:bg-muted/40",
            )}
          >
            <p className="text-muted-foreground text-xs">{TYPE_LABELS[tKey]()}</p>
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
              placeholder={t("Search domain, IP, URL, title…")}
              className="h-9 pl-8 text-xs"
            />
          </div>
        }
        filters={
          <>
            <Select
              value={minScore}
              onValueChange={(v) => {
                setMinScore(v);
                setPage(0);
              }}
            >
              <SelectTrigger className="h-9 w-28 shrink-0 text-xs" aria-label={t("Min score")}>
                <SelectValue />
              </SelectTrigger>
              <SelectContent>
                {MIN_SCORE_OPTIONS.map((s) => (
                  <SelectItem key={s} value={s} className="text-xs">
                    {s === "0" ? t("All scores") : `≥ ${s}`}
                  </SelectItem>
                ))}
              </SelectContent>
            </Select>

            <Select
              value={triageCategory}
              onValueChange={(v) => {
                setTriageCategory(v);
                setPage(0);
              }}
            >
              <SelectTrigger className="h-9 w-44 shrink-0 text-xs" aria-label={t("Triage category")}>
                <SelectValue />
              </SelectTrigger>
              <SelectContent>
                <SelectItem value="all" className="text-xs">
                  {t("All categories")}
                </SelectItem>
                {TRIAGE_CATEGORIES.map((c) => (
                  <SelectItem key={c.value} value={c.value} className="text-xs">
                    {c.label()}
                  </SelectItem>
                ))}
                {extraCategories.map((c) => (
                  <SelectItem key={c} value={c} className="font-mono text-xs">
                    {c}
                  </SelectItem>
                ))}
              </SelectContent>
            </Select>

            <Input
              value={triageStatusInput}
              onChange={(e) => setTriageStatusInput(e.target.value)}
              placeholder={t("Triage status…")}
              aria-label={t("Triage status")}
              className="h-9 w-32 shrink-0 text-xs"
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
              title: t("No assets yet"),
              description: t(
                "Give the Chief Bot a target on Home to begin reconnaissance; discovered domains, IPs, and services appear here automatically.",
              ),
            }}
          />
        </CardContent>
      </Card>

      {total > 0 && (
        <div className="flex flex-wrap items-center justify-between gap-2 text-xs">
          <p className="text-muted-foreground tabular-nums">
            {t("Showing {from}–{to} of {total}", {
              from: rangeStart,
              to: rangeEnd,
              total,
            })}
          </p>
          <div className="flex items-center gap-2">
            <Button
              type="button"
              variant="outline"
              size="sm"
              disabled={page <= 0 || snap.refreshing}
              onClick={() => setPage((p) => Math.max(0, p - 1))}
            >
              {t("Previous")}
            </Button>
            <span className="text-muted-foreground font-mono text-xs tabular-nums">
              {page + 1} / {pageCount}
            </span>
            <Button
              type="button"
              variant="outline"
              size="sm"
              disabled={page + 1 >= pageCount || snap.refreshing}
              onClick={() => setPage((p) => p + 1)}
            >
              {t("Next")}
            </Button>
          </div>
        </div>
      )}

      {/* Asset detail dialog */}
      <Dialog open={selected !== null} onOpenChange={(o) => !o && setSelected(null)}>
        <DialogContent size="lg">
          <DialogHeader>
            <DialogTitle className="font-mono text-sm break-all">
              {selected ? selected.domain || selected.ip || selected.url : ""}
            </DialogTitle>
          </DialogHeader>
          <DialogBody>
            {selected && (
              <div className="space-y-3 text-xs">
                <div className="rounded-lg border p-3">
                  <KeyValueGrid cols={2}>
                    <KeyValueItem label={t("Type")} value={TYPE_LABELS[selected.type]?.() || selected.type} />
                    <KeyValueItem label={t("Score")} value={selected.triage_score} mono />
                    {selected.ip && <KeyValueItem label="IP" value={selected.ip} mono />}
                    {(selected.port ?? 0) > 0 && <KeyValueItem label={t("Port")} value={selected.port} mono />}
                    {selected.triage_category && (
                      <KeyValueItem label={t("Triage category")} value={selected.triage_category} mono />
                    )}
                    {selected.triage_status && (
                      <KeyValueItem label={t("Triage status")} value={selected.triage_status} mono />
                    )}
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
                  <Label className="text-xs">{t("Notes (readable by Bots via list_assets)")}</Label>
                  <Textarea
                    rows={3}
                    value={noteText}
                    onChange={(e) => setNoteText(e.target.value)}
                    className="text-xs"
                  />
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
                void api
                  .deleteAsset(selected.id)
                  .then(() => {
                    toast.success(t("Asset deleted"));
                    setSelected(null);
                    void snap.refresh(true);
                  })
                  .catch((err) => toast.error((err as Error).message));
              }}
            >
              <Trash2Icon className="size-3.5" />
              {t("Delete")}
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
                      toast.success(t("Notes saved"));
                      setSelected(null);
                      void snap.refresh(true);
                    })
                    .catch((err) => toast.error((err as Error).message))
                    .finally(() => setSaving(false));
                }}
              >
                {t("Save notes")}
              </Button>
            </div>
          </DialogFooter>
        </DialogContent>
      </Dialog>

      {/* Manual add */}
      <Dialog open={addOpen} onOpenChange={setAddOpen}>
        <DialogContent size="lg">
          <DialogHeader>
            <DialogTitle>{t("Add assets")}</DialogTitle>
          </DialogHeader>
          <DialogBody>
            <div className="space-y-2 text-xs">
              <p className="text-muted-foreground">
                {t(
                  "One target per line (domain, URL, domain:port, or IP:port); types and ports are parsed automatically.",
                )}
              </p>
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
              disabled={!rawAdd.trim()}
              onClick={() => {
                const lines = rawAdd
                  .split("\n")
                  .map((l) => l.trim())
                  .filter(Boolean);
                if (lines.length === 0) return;
                const inputs = lines.map(parseAssetLine);
                void api
                  .createAssets(inputs)
                  .then(() => {
                    toast.success(t("Imported {count} assets", { count: lines.length }));
                    setAddOpen(false);
                    setRawAdd("");
                    void snap.refresh(true);
                  })
                  .catch((err) => toast.error((err as Error).message));
              }}
            >
              {t("Import")}
            </Button>
          </DialogFooter>
        </DialogContent>
      </Dialog>
    </div>
  );
}
