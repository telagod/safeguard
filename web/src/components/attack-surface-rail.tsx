"use client";

import * as React from "react";

import { FlameIcon, LayersIcon, RefreshCwIcon, SearchIcon } from "lucide-react";
import { toast } from "sonner";

import { Badge } from "@/components/ui/badge";
import { Button } from "@/components/ui/button";
import { Card } from "@/components/ui/card";
import { Input } from "@/components/ui/input";
import { Select, SelectContent, SelectItem, SelectTrigger, SelectValue } from "@/components/ui/select";
import { Table, TableBody, TableCell, TableHead, TableHeader, TableRow } from "@/components/ui/table";
import { t } from "@/i18n";
import { api } from "@/lib/api";
import {
  priorityTierClass,
  priorityTierForScore,
  SURFACE_CATEGORIES,
  surfaceCategoryMeta,
} from "@/lib/asset-triage-meta";
import type { Asset, AssetCategoriesResponse } from "@/lib/types";
import { cn } from "@/lib/utils";

const PAGE_SIZE = 50;

export function AttackSurfaceWorkbench({ companyId }: { companyId?: number }) {
  const [overview, setOverview] = React.useState<AssetCategoriesResponse | null>(null);
  const [selectedCategory, setSelectedCategory] = React.useState<string>("all");
  const [priority, setPriority] = React.useState<string>(() => {
    if (typeof window !== "undefined") {
      const p = new URLSearchParams(window.location.search).get("priority");
      if (p) return p;
    }
    return "high";
  });
  const [triageStatus, setTriageStatus] = React.useState<string>("all");
  const [search, setSearch] = React.useState("");
  const [page, setPage] = React.useState(0);
  const [rows, setRows] = React.useState<Asset[]>([]);
  const [total, setTotal] = React.useState(0);
  const [loading, setLoading] = React.useState(false);
  const [reclassifying, setReclassifying] = React.useState(false);

  const loadCategories = React.useCallback(() => {
    api
      .assetCategories(companyId)
      .then(setOverview)
      .catch(() => setOverview(null));
  }, [companyId]);

  const loadRows = React.useCallback(() => {
    setLoading(true);
    api
      .surfaceAssets({
        type: "surface",
        category: selectedCategory,
        priority,
        triage_status: triageStatus,
        q: search.trim() || undefined,
        company_id: companyId,
        limit: PAGE_SIZE,
        offset: page * PAGE_SIZE,
      })
      .then((res) => {
        setRows(res.assets);
        setTotal(res.total);
      })
      .catch((e) => toast.error((e as Error).message))
      .finally(() => setLoading(false));
  }, [companyId, page, priority, search, selectedCategory, triageStatus]);

  React.useEffect(() => {
    loadCategories();
  }, [loadCategories]);

  React.useEffect(() => {
    const tid = setTimeout(loadRows, search ? 250 : 0);
    return () => clearTimeout(tid);
  }, [loadRows, search]);

  async function reclassify() {
    setReclassifying(true);
    try {
      const res = await api.batchTriageAssets({ company_id: companyId, include_overridden: false, limit: 3000 });
      toast.success(t("Triaged {count} assets", { count: res.triaged }));
      loadCategories();
      loadRows();
    } catch (e) {
      toast.error((e as Error).message);
    } finally {
      setReclassifying(false);
    }
  }

  async function updateCategory(assetId: number, category: string) {
    try {
      await api.updateAssetTriage(assetId, { triage_category: category });
      toast.success(t("Category updated"));
      loadCategories();
      loadRows();
    } catch (e) {
      toast.error((e as Error).message);
    }
  }

  async function updateStatus(assetId: number, nextStatus: "unprocessed" | "processing" | "done" | "ignored") {
    try {
      await api.updateAssetTriage(assetId, { triage_status: nextStatus });
      loadCategories();
      loadRows();
    } catch (e) {
      toast.error((e as Error).message);
    }
  }

  const pageCount = Math.max(1, Math.ceil(total / PAGE_SIZE));

  return (
    <div className="flex min-h-0 flex-1 flex-col gap-4 lg:flex-row">
      {/* Left Attack-Surface Rail */}
      <Card className="flex shrink-0 flex-col gap-1 p-3 lg:w-64">
        <div className="mb-1 flex items-center justify-between px-1">
          <span className="flex items-center gap-1.5 text-xs font-semibold uppercase tracking-wide text-muted-foreground">
            <LayersIcon className="size-3.5" />
            {t("Attack surface")}
          </span>
          <Button
            size="sm"
            variant="ghost"
            className="h-6 px-2 text-xs"
            disabled={reclassifying}
            onClick={() => void reclassify()}
          >
            <RefreshCwIcon className={cn("mr-1 size-3", reclassifying && "animate-spin")} />
            {t("Reclassify")}
          </Button>
        </div>

        <button
          type="button"
          onClick={() => {
            setSelectedCategory("all");
            setPriority("high");
            setPage(0);
          }}
          className={cn(
            "flex items-center justify-between rounded-md px-2.5 py-2 text-left text-xs transition-colors",
            selectedCategory === "all" && priority === "high"
              ? "border border-rose-500/35 bg-rose-500/12 font-semibold text-rose-600 dark:text-rose-300"
              : "hover:bg-muted",
          )}
        >
          <span className="flex items-center gap-1.5">
            <FlameIcon className="size-3.5 text-rose-500" />
            {t("High-priority focus (P0/P1)")}
          </span>
          <span className="font-mono text-[11px] tabular-nums">{overview?.high_priority_count ?? 0}</span>
        </button>

        <button
          type="button"
          onClick={() => {
            setSelectedCategory("all");
            setPriority("all");
            setPage(0);
          }}
          className={cn(
            "flex items-center justify-between rounded-md px-2.5 py-2 text-left text-xs transition-colors",
            selectedCategory === "all" && priority === "all" ? "bg-muted font-semibold" : "hover:bg-muted/70",
          )}
        >
          <span>{t("All classified assets")}</span>
          <span className="font-mono text-[11px] tabular-nums">{overview?.total_all ?? 0}</span>
        </button>

        <div className="my-1 border-t pt-1">
          {SURFACE_CATEGORIES.map((def) => {
            const sum = overview?.categories.find((c) => c.category === def.key);
            const active = selectedCategory === def.key;
            return (
              <button
                key={def.key}
                type="button"
                onClick={() => {
                  setSelectedCategory(def.key);
                  setPriority("all");
                  setPage(0);
                }}
                title={def.description}
                className={cn(
                  "flex w-full items-center justify-between rounded-md px-2.5 py-1.5 text-left text-xs transition-colors",
                  active ? "bg-primary/10 font-semibold text-primary" : "hover:bg-muted/70",
                )}
              >
                <span className="flex min-w-0 items-center gap-1.5">
                  <Badge
                    variant="outline"
                    className={cn("shrink-0 px-1 py-0 font-mono text-[9px]", priorityTierClass(def.tier))}
                  >
                    {def.tier}
                  </Badge>
                  <span className="truncate">{def.label}</span>
                </span>
                <span className="ml-2 shrink-0 font-mono text-[11px] tabular-nums text-muted-foreground">
                  {sum?.total ?? 0}
                </span>
              </button>
            );
          })}
        </div>
      </Card>

      {/* Right Classified Table */}
      <div className="flex min-w-0 flex-1 flex-col gap-3">
        <div className="flex flex-wrap items-center gap-2">
          <div className="relative min-w-48 flex-1">
            <SearchIcon className="text-muted-foreground absolute top-1/2 left-2.5 size-3.5 -translate-y-1/2" />
            <Input
              className="h-8 pl-8 text-xs"
              placeholder={t("Filter host, URL, IP, title, technology…")}
              value={search}
              onChange={(e) => {
                setSearch(e.target.value);
                setPage(0);
              }}
            />
          </div>
          <Select
            value={priority}
            onValueChange={(v) => {
              setPriority(v);
              setPage(0);
            }}
          >
            <SelectTrigger className="h-8 w-36 text-xs">
              <SelectValue />
            </SelectTrigger>
            <SelectContent>
              <SelectItem value="all">{t("All tiers")}</SelectItem>
              <SelectItem value="high">{t("High (P0/P1)")}</SelectItem>
              <SelectItem value="p0">P0</SelectItem>
              <SelectItem value="p1">P1</SelectItem>
              <SelectItem value="p2">P2</SelectItem>
              <SelectItem value="p3">P3</SelectItem>
            </SelectContent>
          </Select>
          <Select
            value={triageStatus}
            onValueChange={(v) => {
              setTriageStatus(v);
              setPage(0);
            }}
          >
            <SelectTrigger className="h-8 w-36 text-xs">
              <SelectValue />
            </SelectTrigger>
            <SelectContent>
              <SelectItem value="all">{t("All triage states")}</SelectItem>
              <SelectItem value="unprocessed">{t("Unprocessed")}</SelectItem>
              <SelectItem value="processing">{t("In progress")}</SelectItem>
              <SelectItem value="done">{t("Done")}</SelectItem>
              <SelectItem value="ignored">{t("Ignored")}</SelectItem>
            </SelectContent>
          </Select>
        </div>

        <Card className="flex min-h-0 flex-1 flex-col overflow-hidden py-0">
          <div className="min-h-0 flex-1 overflow-auto">
            <Table>
              <TableHeader className="sticky top-0 z-10 bg-card">
                <TableRow>
                  <TableHead className="w-20">{t("Priority")}</TableHead>
                  <TableHead className="w-44">{t("Surface category")}</TableHead>
                  <TableHead>{t("Target")}</TableHead>
                  <TableHead className="w-16">{t("Status")}</TableHead>
                  <TableHead>{t("Title & Reason")}</TableHead>
                  <TableHead className="w-32">{t("Triage")}</TableHead>
                </TableRow>
              </TableHeader>
              <TableBody>
                {loading && rows.length === 0 ? (
                  <TableRow>
                    <TableCell colSpan={6} className="text-muted-foreground py-8 text-center text-xs">
                      {t("Loading…")}
                    </TableCell>
                  </TableRow>
                ) : rows.length === 0 ? (
                  <TableRow>
                    <TableCell colSpan={6} className="text-muted-foreground py-8 text-center text-xs">
                      {t("No assets match the selected attack surface filter")}
                    </TableCell>
                  </TableRow>
                ) : (
                  rows.map((a) => {
                    const tier = priorityTierForScore(a.priority_tier, a.triage_score);
                    const cat = surfaceCategoryMeta(a.triage_category);
                    const target = a.url || a.domain || a.ip || a.app_name || `#${a.id}`;
                    return (
                      <TableRow key={a.id}>
                        <TableCell>
                          <Badge variant="outline" className={cn("font-mono text-[10px]", priorityTierClass(tier))}>
                            {tier} · {a.triage_score ?? 0}
                          </Badge>
                        </TableCell>
                        <TableCell>
                          <Select value={cat.key} onValueChange={(v) => void updateCategory(a.id, v)}>
                            <SelectTrigger className="h-7 text-xs">
                              <SelectValue />
                            </SelectTrigger>
                            <SelectContent>
                              {SURFACE_CATEGORIES.map((opt) => (
                                <SelectItem key={opt.key} value={opt.key}>
                                  {opt.label}
                                </SelectItem>
                              ))}
                            </SelectContent>
                          </Select>
                        </TableCell>
                        <TableCell className="max-w-xs font-mono text-xs">
                          <div className="truncate font-medium" title={target}>
                            {target}
                          </div>
                          <div className="text-muted-foreground text-[10px]">{a.type}</div>
                        </TableCell>
                        <TableCell className="font-mono text-xs">{a.status_code ?? "—"}</TableCell>
                        <TableCell className="max-w-sm text-xs">
                          {a.page_title && <div className="truncate font-medium">{a.page_title}</div>}
                          {a.triage_reason && (
                            <div className="text-muted-foreground truncate text-[11px]" title={a.triage_reason}>
                              {a.triage_reason}
                            </div>
                          )}
                        </TableCell>
                        <TableCell>
                          <Select
                            value={a.triage_status ?? "unprocessed"}
                            onValueChange={(v) =>
                              void updateStatus(a.id, v as "unprocessed" | "processing" | "done" | "ignored")
                            }
                          >
                            <SelectTrigger className="h-7 text-xs">
                              <SelectValue />
                            </SelectTrigger>
                            <SelectContent>
                              <SelectItem value="unprocessed">{t("Unprocessed")}</SelectItem>
                              <SelectItem value="processing">{t("In progress")}</SelectItem>
                              <SelectItem value="done">{t("Done")}</SelectItem>
                              <SelectItem value="ignored">{t("Ignored")}</SelectItem>
                            </SelectContent>
                          </Select>
                        </TableCell>
                      </TableRow>
                    );
                  })
                )}
              </TableBody>
            </Table>
          </div>

          <div className="flex items-center justify-between border-t px-3 py-2 text-xs text-muted-foreground">
            <span>{t("{count} matching assets", { count: total })}</span>
            <div className="flex items-center gap-2">
              <Button
                size="sm"
                variant="outline"
                className="h-7 px-2"
                disabled={page <= 0}
                onClick={() => setPage((p) => p - 1)}
              >
                {t("Previous")}
              </Button>
              <span className="tabular-nums">
                {page + 1} / {pageCount}
              </span>
              <Button
                size="sm"
                variant="outline"
                className="h-7 px-2"
                disabled={page + 1 >= pageCount}
                onClick={() => setPage((p) => p + 1)}
              >
                {t("Next")}
              </Button>
            </div>
          </div>
        </Card>
      </div>
    </div>
  );
}
