"use client";

import * as React from "react";

import {
  ActivityIcon,
  BuildingIcon,
  ChevronLeftIcon,
  ChevronRightIcon,
  ClockIcon,
  FlameIcon,
  GlobeIcon,
  KeyRoundIcon,
  LayoutTemplateIcon,
  LinkIcon,
  type LucideIcon,
  NetworkIcon,
  RefreshCwIcon,
  SmartphoneIcon,
  Trash2Icon,
} from "lucide-react";
import { toast } from "sonner";

import { AssetDriftPanel, ScheduledSweepsPanel } from "@/components/asset-drift-schedules-panel";
import { AssetDslSearch } from "@/components/asset-dsl-search";
import { AttackSurfaceWorkbench } from "@/components/attack-surface-rail";
import { ScopeTextEditor } from "@/components/scope-text-editor";
import {
  AlertDialog,
  AlertDialogAction,
  AlertDialogCancel,
  AlertDialogContent,
  AlertDialogDescription,
  AlertDialogFooter,
  AlertDialogHeader,
  AlertDialogTitle,
} from "@/components/ui/alert-dialog";
import { Avatar, AvatarFallback, AvatarImage } from "@/components/ui/avatar";
import { Badge } from "@/components/ui/badge";
import { Button } from "@/components/ui/button";
import { Card } from "@/components/ui/card";
import { Checkbox } from "@/components/ui/checkbox";
import {
  Dialog,
  DialogContent,
  DialogDescription,
  DialogFooter,
  DialogHeader,
  DialogTitle,
  DialogTrigger,
} from "@/components/ui/dialog";
import { Field, FieldGroup, FieldLabel } from "@/components/ui/field";
import { Input } from "@/components/ui/input";
import { Select, SelectContent, SelectGroup, SelectItem, SelectTrigger, SelectValue } from "@/components/ui/select";
import {
  Sheet,
  SheetContent,
  SheetDescription,
  SheetFooter,
  SheetHeader,
  SheetTitle,
  SheetTrigger,
} from "@/components/ui/sheet";
import { Table, TableBody, TableCell, TableHead, TableHeader, TableRow } from "@/components/ui/table";
import { Tabs, TabsContent, TabsList, TabsTrigger } from "@/components/ui/tabs";
import { useQueryState } from "@/hooks/use-query-state";
import { snapshotLabel, useSnapshot } from "@/hooks/use-snapshot";
import { t } from "@/i18n";
import { ApiError, api } from "@/lib/api";
import { parseCompanyScopeText } from "@/lib/company-scope";
import { priorityTierClass, priorityTierForScore, surfaceCategoryMeta } from "@/lib/finding-taxonomy-meta";
import { httpHref } from "@/lib/http-href";
import { updateQuery } from "@/lib/navigation";
import { httpStatusTone } from "@/lib/status";
import type { Asset, Company, CompanyScopeRule } from "@/lib/types";
import { cn, mapOccurrences } from "@/lib/utils";
import { isAssetID, isAssetTab } from "@/navigation/sidebar/links";
import { useActiveCompanyID, useCompanyStore } from "@/stores/company/company-store";

import { assetsPageReducer, initialAssetsPageState } from "./_state/assets-page.reducer";

const METHOD_COLOR: Record<string, string> = {
  GET: "bg-emerald-100 text-emerald-700",
  POST: "bg-blue-100 text-blue-700",
  PUT: "bg-amber-100 text-amber-700",
  PATCH: "bg-orange-100 text-orange-700",
  DELETE: "bg-red-100 text-red-700",
  HEAD: "bg-purple-100 text-purple-700",
  OPTIONS: "bg-slate-100 text-slate-600",
};

function MethodBadge({ method }: { method: string }) {
  const m = method.toUpperCase();
  return (
    <span
      className={cn(
        "inline-block rounded px-1.5 py-0.5 font-mono font-semibold text-[10px] leading-none",
        METHOD_COLOR[m] ?? "bg-muted text-muted-foreground",
      )}
    >
      {m || "—"}
    </span>
  );
}

const PAGE_SIZES = [25, 50, 100, 200];

const TABS: { key: string; label: string; icon: LucideIcon }[] = [
  { key: "company", label: t("Companies"), icon: BuildingIcon },
  { key: "surface", label: t("Attack surface"), icon: FlameIcon },
  { key: "root_domain", label: t("Root domains"), icon: GlobeIcon },
  { key: "ip", label: "IP", icon: NetworkIcon },
  { key: "subdomain", label: t("Subdomains"), icon: GlobeIcon },
  { key: "app", label: t("Apps"), icon: SmartphoneIcon },
  { key: "service", label: t("Services"), icon: LayoutTemplateIcon },
  { key: "endpoint", label: t("Endpoints"), icon: LinkIcon },
  { key: "drift", label: t("Drift"), icon: ActivityIcon },
  { key: "schedules", label: t("Schedules"), icon: ClockIcon },
];
const TAB_KEYS = TABS.map((item) => item.key);

export default function AssetsPage() {
  // The sidebar's company switcher narrows the data tabs to that company.
  const companyId = useActiveCompanyID();
  React.useEffect(
    () =>
      useCompanyStore.subscribe((next, previous) => {
        if (next.companyId !== previous.companyId) updateQuery({ asset_id: null, company_ref: null }, "replace");
      }),
    [],
  );
  return <CompanyAssets key={companyId ?? "all"} companyId={companyId} />;
}

function CompanyAssets({ companyId }: { companyId: number | null }) {
  const [tab] = useQueryState("tab", "company", TAB_KEYS);
  const [assetID] = useQueryState("asset_id", "");
  const [companyRef] = useQueryState("company_ref", "");
  const linked = assetID !== "";
  const invalidLink = linked && (!isAssetID(assetID) || !isAssetTab(tab));
  // Treat a deep link as its own list so same-tab navigation and Back/Forward
  // reset the page and selection without ever showing another record.
  const listKey = linked ? `${tab}#${assetID}` : tab;
  const [state, dispatch] = React.useReducer(assetsPageReducer, listKey, (initialTab) => ({
    ...initialAssetsPageState,
    filters: { ...initialAssetsPageState.filters, tab: initialTab },
  }));
  React.useEffect(() => {
    dispatch({ type: "tabChanged", tab: listKey });
  }, [listKey]);
  function assetQuery() {
    if (linked) {
      return `asset_id=${assetID}`;
    }
    if (state.filters.tab === listKey) {
      return state.filters.query;
    }
    return "";
  }
  const query = assetQuery();
  const page = state.filters.tab === listKey ? state.pagination.page : 0;
  const { size } = state.pagination;
  const { items: rows, loading } = state.list;
  const { rowsTab, dslError, refreshKey } = state.listInfo;
  const loaded = rowsTab === listKey && state.list.loaded;
  const total = loaded ? state.list.total : 0;
  const companyRead = useSnapshot("companies", api.companies, 0);
  const countRead = useSnapshot(String(companyId), (signal) => api.assetCounts("", signal, companyId), 0);
  const companies = companyRead.value ?? [];
  const visibleCompanies = companyRef ? companies.filter((company) => String(company.id) === companyRef) : companies;
  const counts = countRead.value ?? {};
  const refreshCompanies = companyRead.refresh;
  const refreshCounts = countRead.refresh;
  const assetsRequestRef = React.useRef(0);

  // asset selection & delete
  const selected = state.selection;
  const { ids: deleteIds, open: deleteOpen, deleting } = state.assetDelete;

  // company delete
  const {
    target: companyDeleteTarget,
    deleteAssets: companyDeleteAssets,
    deleting: companyDeleting,
  } = state.companyDelete;

  // Stable callbacks with the setter signatures the children expect.
  const setQuery = React.useCallback(
    (q: string) => {
      if (assetID) {
        updateQuery({ asset_id: null }, "replace");
        dispatch({ type: "tabChanged", tab });
      }
      dispatch({ type: "queryChanged", query: q });
    },
    [assetID, tab],
  );
  const setPage = React.useCallback(
    (p: React.SetStateAction<number>) => dispatch({ type: "pageChanged", page: p }),
    [],
  );
  const setSize = React.useCallback(
    (n: React.SetStateAction<number>) => dispatch({ type: "pageSizeChanged", size: n }),
    [],
  );

  const refresh = React.useCallback(() => {
    void refreshCompanies(true);
    void refreshCounts(true);
    dispatch({ type: "refreshRequested" });
  }, [refreshCompanies, refreshCounts]);

  const toggleSelect = (id: number) => {
    dispatch({ type: "selection/toggled", id });
  };

  const toggleSelectAll = (ids: number[]) => {
    dispatch({ type: "pageRowsToggled", ids });
  };

  const openDelete = (ids: number[]) => {
    dispatch({ type: "assetDeleteChanged", patch: { ids, open: true } });
  };

  const confirmDelete = async () => {
    dispatch({ type: "assetDeleteStarted" });
    try {
      const res = await api.deleteAssets(deleteIds);
      toast.success(t("Deleted {count} assets", { count: res.deleted }));
      dispatch({ type: "selection/cleared" });
      refresh();
    } catch (e) {
      toast.error(t("Delete failed: {error}", { error: String((e as Error)?.message ?? e) }));
    } finally {
      dispatch({ type: "assetDeleteFinished" });
    }
  };

  const confirmDeleteCompany = async () => {
    if (!companyDeleteTarget) return;
    dispatch({ type: "companyDeleteStarted" });
    try {
      const res = await api.deleteCompany(companyDeleteTarget.id, companyDeleteAssets);
      const msg =
        companyDeleteAssets && res.assets_deleted > 0
          ? t("Company deleted, along with {count} assets", { count: res.assets_deleted })
          : t("Company deleted");
      toast.success(msg);
      refresh();
    } catch (e) {
      toast.error(t("Delete failed: {error}", { error: String((e as Error)?.message ?? e) }));
    } finally {
      dispatch({ type: "companyDeleteFinished" });
    }
  };

  const dslMode = query.trim() !== "";

  // Server-side paginated page loader for the active data tab (company tab excluded).
  // biome-ignore lint/correctness/useExhaustiveDependencies: refreshKey is an explicit manual-reload trigger.
  React.useEffect(() => {
    if (invalidLink || !isAssetTab(tab)) return;
    const request = ++assetsRequestRef.current;
    const dsl = query.trim();
    dispatch({ type: "list/loadStarted" });
    const offset = page * size;
    const run = async () => {
      try {
        const r = dsl
          ? await api.searchAssets(dsl, tab, linked ? 1 : size, offset, companyId)
          : await api.assets(tab, size, offset, companyId);
        if (assetsRequestRef.current !== request) return;
        if (linked) {
          const hit = r.assets.find(
            (a) => String(a.id) === assetID && a.type === tab && (companyId === null || a.company_id === companyId),
          );
          dispatch({ type: "listLoaded", tab: listKey, rows: hit ? [hit] : [], total: hit ? 1 : 0 });
        } else {
          dispatch({ type: "listLoaded", tab: listKey, rows: r.assets, total: r.total });
        }
      } catch (e) {
        if (assetsRequestRef.current !== request) return;
        let error = String((e as Error)?.message ?? e);
        if (linked) {
          error = t("Failed to load");
          if (e instanceof ApiError && e.status === 403) error = t("You do not have permission to view this asset.");
          if (e instanceof ApiError && e.status === 404) error = t("Asset not found in the current company view.");
        }
        dispatch({ type: "listLoadFailed", tab: listKey, error });
      } finally {
        if (assetsRequestRef.current === request) {
          dispatch({ type: "list/loadFinished" });
        }
      }
    };
    const tid = setTimeout(run, dsl && !linked ? 400 : 0);
    return () => {
      clearTimeout(tid);
      if (assetsRequestRef.current === request) assetsRequestRef.current++;
    };
  }, [tab, page, size, query, refreshKey, companyId, assetID, listKey, linked, invalidLink]);

  React.useEffect(() => {
    if (!isAssetTab(tab)) return;
    const lastPage = Math.max(0, Math.ceil(total / size) - 1);
    if (page > lastPage) setPage(lastPage);
  }, [page, size, tab, total, setPage]);

  const companyById = React.useMemo(() => {
    const m = new Map<number, string>();
    for (const c of companies) m.set(c.id, c.name);
    return m;
  }, [companies]);

  const companyName = (id?: number) => (id ? (companyById.get(id) ?? "") : "");

  const tabCounts: Record<string, number> = countRead.error ? {} : { ...counts };
  if (!companyRead.error && companyRead.value) tabCounts.company = visibleCompanies.length;
  const totalAssets = Object.values(counts).reduce((a, b) => a + b, 0);

  // rows are already the current server-side page.
  const tabData = (type: string): Asset[] => (tab === type && rowsTab === listKey ? rows : []);
  const currentRows = tabData(tab);
  const slice = <T,>(list: T[]) => list;

  if (invalidLink) {
    return (
      <div className="flex items-center gap-3">
        <p role="alert" className="text-destructive text-sm">
          {t("Invalid asset ID")}
        </p>
        <Button variant="outline" size="sm" onClick={() => setQuery("")}>
          {t("Clear filters")}
        </Button>
      </div>
    );
  }

  const searchBox = (
    <div className="flex items-start gap-2">
      <div className="min-w-0 max-w-lg flex-1">
        <AssetDslSearch
          query={query}
          onChange={setQuery}
          loading={loading || (linked && !loaded)}
          error={loaded ? dslError || (linked && !total ? t("Asset not found in the current company view.") : "") : ""}
          count={dslMode ? total : undefined}
        />
      </div>
      {linked && (
        <Button variant="ghost" size="sm" onClick={() => setQuery("")}>
          {t("Clear filters")}
        </Button>
      )}
    </div>
  );

  function companyEmptyLabel() {
    if (!companyRead.value) {
      return t("Loading…");
    }
    if (companyRef) {
      return t("No company found");
    }
    return t(
      'No companies yet. Click "Add company" in the top-right corner and fill in the asset scope; the system will automatically claim matching assets.',
    );
  }

  return (
    <div data-viewport-lock="true" className="flex h-full min-h-0 flex-1 flex-col gap-2.5">
      <div className="flex shrink-0 flex-wrap items-center justify-between gap-2">
        <div className="flex min-w-0 items-center gap-2.5">
          <h1 className="font-semibold text-[15px] tracking-tight">{t("Assets")}</h1>
          <span className="rounded border border-border/70 bg-muted/40 px-1.5 py-0.5 text-[11px] text-muted-foreground tabular-nums">
            {countRead.error || !countRead.value
              ? snapshotLabel(countRead)
              : t("{count} assets in total", { count: totalAssets })}
          </span>
        </div>
        <div className="flex flex-wrap items-center gap-1.5">
          {selected.size > 0 && (
            <Button variant="destructive" size="sm" onClick={() => openDelete(Array.from(selected) as number[])}>
              <Trash2Icon className="size-3.5" /> {t("Delete selected ({count})", { count: selected.size })}
            </Button>
          )}
          <Button variant="outline" size="sm" onClick={refresh} disabled={loading}>
            <RefreshCwIcon className={cn("size-3.5", loading && "animate-spin")} /> {t("Refresh")}
          </Button>
          <CompanyDialog onSaved={refresh} />
        </div>
      </div>

      <Tabs
        value={tab}
        onValueChange={(v) => {
          updateQuery({ tab: v, asset_id: null, company_ref: null });
          dispatch({ type: "tabChanged", tab: v });
        }}
        className="flex min-h-0 flex-1 flex-col gap-2.5"
      >
        <div className="overflow-x-auto overflow-y-hidden">
          <TabsList variant="default">
            {TABS.map((t) => (
              <TabsTrigger key={t.key} value={t.key}>
                <t.icon className="size-3.5" />
                {t.label}
                {tabCounts[t.key] != null && (
                  <span className="ml-1 text-muted-foreground tabular-nums">{tabCounts[t.key]}</span>
                )}
              </TabsTrigger>
            ))}
          </TabsList>
        </div>

        {/* Companies */}
        <TabsContent value="company" className="mt-0 flex min-h-0 flex-1 flex-col">
          {companyRef && (
            <div className="flex flex-wrap items-center justify-between gap-2 text-sm">
              {isAssetID(companyRef) ? t("Company #{id}", { id: companyRef }) : t("No company found")}
              <Button variant="ghost" size="sm" onClick={() => updateQuery({ company_ref: null })}>
                {t("Clear filters")}
              </Button>
            </div>
          )}
          {companyRead.error && (
            <div role="alert" className="flex items-center justify-between gap-2 text-destructive text-sm">
              {t("Failed to load companies")} · {snapshotLabel(companyRead)}
              <Button variant="outline" size="sm" disabled={companyRead.refreshing} onClick={refresh}>
                {t("Retry")}
              </Button>
            </div>
          )}
          <Card className="flex min-h-0 flex-1 flex-col overflow-hidden py-0">
            <div className="min-h-0 flex-1 overflow-auto">
              <Table>
                <TableHeader className="sticky top-0 z-10 bg-muted/90 backdrop-blur-xs">
                  <TableRow>
                    <TableHead>{t("Company")}</TableHead>
                    <TableHead className="w-24 text-right">{t("Assets")}</TableHead>
                    <TableHead>{t("Asset scope")}</TableHead>
                    <TableHead className="w-36 text-right">{t("Actions")}</TableHead>
                  </TableRow>
                </TableHeader>
                <TableBody>
                  {visibleCompanies.map((c) => (
                    <TableRow key={c.id}>
                      <TableCell>
                        <div className="flex items-center gap-2">
                          <CompanyAvatar name={c.name} logo={c.logo} />
                          <span className="font-medium">{c.name}</span>
                        </div>
                      </TableCell>
                      <TableCell className="text-right text-sm tabular-nums">{c.asset_count}</TableCell>
                      <TableCell>
                        {c.scope?.length ? (
                          <div className="flex flex-wrap gap-1">
                            {mapOccurrences(
                              c.scope,
                              (scope) => scope.raw,
                              (s, key) => (
                                <Badge key={key} variant="secondary" className="font-mono text-[11px]">
                                  {s.raw}
                                </Badge>
                              ),
                            )}
                          </div>
                        ) : (
                          <span className="text-muted-foreground text-xs">{t("No scope set")}</span>
                        )}
                      </TableCell>
                      <TableCell className="text-right">
                        <div className="flex items-center justify-end gap-1.5">
                          <EditScopeDialog company={c} onSaved={refresh} />
                          <AppendScopeDialog company={c} onSaved={refresh} />
                          <Button
                            variant="ghost"
                            size="icon"
                            className="size-7 text-muted-foreground hover:text-destructive"
                            onClick={() => {
                              dispatch({ type: "companyDeleteRequested", company: c });
                            }}
                            aria-label={t("Delete company {name}", { name: c.name })}
                          >
                            <Trash2Icon className="size-3.5" />
                          </Button>
                        </div>
                      </TableCell>
                    </TableRow>
                  ))}
                  {!companyRead.error && visibleCompanies.length === 0 && (
                    <TableRow>
                      <TableCell colSpan={4} className="py-10 text-center text-muted-foreground text-sm">
                        {companyEmptyLabel()}
                      </TableCell>
                    </TableRow>
                  )}
                </TableBody>
              </Table>
            </div>
          </Card>
        </TabsContent>

        {/* Root domains */}
        <TabsContent value="root_domain" className="mt-0 flex min-h-0 flex-1 flex-col gap-2">
          {searchBox}
          <AssetCard
            cols={["", "Domain", "ICP filing", "Company", ""]}
            loaded={loaded}
            total={total}
            page={page}
            size={size}
            onSize={setSize}
            onPage={setPage}
            rows={currentRows}
            selected={selected}
            onToggleAll={(ids) => toggleSelectAll(ids)}
          >
            {slice(tabData("root_domain")).map((a) => (
              <TableRow key={a.id} className={selected.has(a.id) ? "bg-muted/40" : undefined}>
                <TableCell className="w-8 pr-0">
                  <Checkbox checked={selected.has(a.id)} onCheckedChange={() => toggleSelect(a.id)} />
                </TableCell>
                <TableCell className="font-medium font-mono text-xs">{a.domain}</TableCell>
                <TableCell className="text-xs">{a.icp || "—"}</TableCell>
                <TableCell className="text-xs">
                  {companyName(a.company_id) || <span className="text-muted-foreground">{t("Unassigned")}</span>}
                </TableCell>
                <TableCell className="w-8 pl-0">
                  <Button
                    variant="ghost"
                    size="icon"
                    className="size-7 text-muted-foreground hover:text-destructive"
                    onClick={() => openDelete([a.id])}
                    aria-label={t("Delete asset {name}", { name: a.domain || a.id })}
                  >
                    <Trash2Icon className="size-3.5" />
                  </Button>
                </TableCell>
              </TableRow>
            ))}
          </AssetCard>
        </TabsContent>

        {/* IP */}
        <TabsContent value="ip" className="mt-0 flex min-h-0 flex-1 flex-col gap-2">
          {searchBox}
          <AssetCard
            cols={["", "IP", "C-segment", "Bound domains", "Open ports", ""]}
            loaded={loaded}
            total={total}
            page={page}
            size={size}
            onSize={setSize}
            onPage={setPage}
            rows={currentRows}
            selected={selected}
            onToggleAll={(ids) => toggleSelectAll(ids)}
          >
            {slice(tabData("ip")).map((a) => (
              <TableRow key={a.id} className={selected.has(a.id) ? "bg-muted/40" : undefined}>
                <TableCell className="w-8 pr-0">
                  <Checkbox checked={selected.has(a.id)} onCheckedChange={() => toggleSelect(a.id)} />
                </TableCell>
                <TableCell className="font-medium font-mono text-xs">{a.ip}</TableCell>
                <TableCell className="font-mono text-xs">{a.c_segment || "—"}</TableCell>
                <TableCell>
                  <Chips items={a.bound_domains ?? []} mono />
                </TableCell>
                <TableCell>
                  <Chips
                    items={(a.open_ports ?? []).map((p) => (p.service ? `${p.port}/${p.service}` : String(p.port)))}
                    mono
                  />
                </TableCell>
                <TableCell className="w-8 pl-0">
                  <Button
                    variant="ghost"
                    size="icon"
                    className="size-7 text-muted-foreground hover:text-destructive"
                    onClick={() => openDelete([a.id])}
                    aria-label={t("Delete asset {name}", { name: a.ip || a.id })}
                  >
                    <Trash2Icon className="size-3.5" />
                  </Button>
                </TableCell>
              </TableRow>
            ))}
          </AssetCard>
        </TabsContent>

        {/* Subdomains */}
        <TabsContent value="subdomain" className="mt-0 flex min-h-0 flex-1 flex-col gap-2">
          {searchBox}
          <AssetCard
            cols={["", "Domain", "Root domain", "Record type", "Record value", ""]}
            loaded={loaded}
            total={total}
            page={page}
            size={size}
            onSize={setSize}
            onPage={setPage}
            rows={currentRows}
            selected={selected}
            onToggleAll={(ids) => toggleSelectAll(ids)}
          >
            {slice(tabData("subdomain")).map((a) => (
              <TableRow key={a.id} className={selected.has(a.id) ? "bg-muted/40" : undefined}>
                <TableCell className="w-8 pr-0">
                  <Checkbox checked={selected.has(a.id)} onCheckedChange={() => toggleSelect(a.id)} />
                </TableCell>
                <TableCell className="font-medium font-mono text-xs">{a.domain}</TableCell>
                <TableCell className="font-mono text-xs">{a.root_domain || "—"}</TableCell>
                <TableCell className="text-xs">{a.record_type || "—"}</TableCell>
                <TableCell className="max-w-xs truncate font-mono text-xs">
                  {(Array.isArray(a.record_value) ? a.record_value.join(", ") : a.record_value) || "—"}
                </TableCell>
                <TableCell className="w-8 pl-0">
                  <Button
                    variant="ghost"
                    size="icon"
                    className="size-7 text-muted-foreground hover:text-destructive"
                    onClick={() => openDelete([a.id])}
                    aria-label={t("Delete asset {name}", { name: a.domain || a.id })}
                  >
                    <Trash2Icon className="size-3.5" />
                  </Button>
                </TableCell>
              </TableRow>
            ))}
          </AssetCard>
        </TabsContent>

        {/* Apps */}
        <TabsContent value="app" className="mt-0 flex min-h-0 flex-1 flex-col gap-2">
          {searchBox}
          <AssetCard
            cols={["", "App name", "Bundle ID", "Category", "ICP filing", ""]}
            loaded={loaded}
            total={total}
            page={page}
            size={size}
            onSize={setSize}
            onPage={setPage}
            rows={currentRows}
            selected={selected}
            onToggleAll={(ids) => toggleSelectAll(ids)}
          >
            {slice(tabData("app")).map((a) => (
              <TableRow key={a.id} className={selected.has(a.id) ? "bg-muted/40" : undefined}>
                <TableCell className="w-8 pr-0">
                  <Checkbox checked={selected.has(a.id)} onCheckedChange={() => toggleSelect(a.id)} />
                </TableCell>
                <TableCell className="font-medium text-xs">{a.app_name || "—"}</TableCell>
                <TableCell className="font-mono text-xs">{a.bundle_id || "—"}</TableCell>
                <TableCell className="text-xs">{a.category || "—"}</TableCell>
                <TableCell className="text-xs">{a.app_icp || "—"}</TableCell>
                <TableCell className="w-8 pl-0">
                  <Button
                    variant="ghost"
                    size="icon"
                    className="size-7 text-muted-foreground hover:text-destructive"
                    onClick={() => openDelete([a.id])}
                    aria-label={t("Delete asset {name}", { name: a.app_name || a.id })}
                  >
                    <Trash2Icon className="size-3.5" />
                  </Button>
                </TableCell>
              </TableRow>
            ))}
          </AssetCard>
        </TabsContent>

        {/* Services */}
        <TabsContent value="service" className="mt-0 flex min-h-0 flex-1 flex-col gap-2">
          {searchBox}
          <AssetCard
            cols={["", "Service", "Domain", "IP", "Port", "Status", "Title", "Fingerprint", "Auth", ""]}
            loaded={loaded}
            total={total}
            page={page}
            size={size}
            onSize={setSize}
            onPage={setPage}
            rows={currentRows}
            selected={selected}
            onToggleAll={(ids) => toggleSelectAll(ids)}
          >
            {slice(tabData("service")).map((a) => {
              const isHttp = a.service_type === "http";
              const svc = a.service_name || (isHttp ? "http" : "") || a.service_type || "";
              let domainCell: React.ReactNode = "—";
              const href = isHttp ? httpHref(a.url) : undefined;
              if (href) {
                domainCell = (
                  <a
                    href={href}
                    target="_blank"
                    rel="noreferrer"
                    className="text-blue-600 hover:underline dark:text-blue-400"
                  >
                    {a.domain || a.url}
                  </a>
                );
              } else if (a.domain || a.url) {
                domainCell = a.domain || a.url;
              }
              return (
                <TableRow key={a.id} className={selected.has(a.id) ? "bg-muted/40" : undefined}>
                  <TableCell className="w-8 pr-0">
                    <Checkbox checked={selected.has(a.id)} onCheckedChange={() => toggleSelect(a.id)} />
                  </TableCell>
                  <TableCell className="text-xs">
                    <div className="flex flex-wrap items-center gap-1">
                      <Badge variant={isHttp ? "default" : "secondary"} className="font-mono text-[10px]">
                        {svc || "—"}
                      </Badge>
                      {a.triage_category && (
                        <Badge variant="outline" className="text-[10px]">
                          {surfaceCategoryMeta(a.triage_category).label}
                        </Badge>
                      )}
                      {(a.priority_tier || typeof a.triage_score === "number") && (
                        <Badge
                          variant="outline"
                          className={cn(
                            "font-mono text-[10px]",
                            priorityTierClass(priorityTierForScore(a.priority_tier, a.triage_score)),
                          )}
                        >
                          {priorityTierForScore(a.priority_tier, a.triage_score)}
                        </Badge>
                      )}
                    </div>
                  </TableCell>
                  <TableCell className="max-w-[14rem] truncate font-mono text-xs" title={a.domain || a.url}>
                    {domainCell}
                  </TableCell>
                  <TableCell className="font-mono text-xs">{a.ip || "—"}</TableCell>
                  <TableCell className="font-mono text-xs tabular-nums">{a.port || "—"}</TableCell>
                  <TableCell>
                    {a.status_code != null ? (
                      <span
                        className={cn("font-mono font-semibold text-xs tabular-nums", httpStatusTone(a.status_code))}
                      >
                        {a.status_code}
                      </span>
                    ) : (
                      "—"
                    )}
                  </TableCell>
                  <TableCell className="max-w-[12rem] truncate text-xs" title={a.page_title}>
                    {a.page_title || "—"}
                  </TableCell>
                  <TableCell>
                    <Chips items={a.technologies ?? []} />
                  </TableCell>
                  <TableCell>
                    {(a.auth ?? []).length === 0 ? (
                      <span className="text-muted-foreground text-xs">—</span>
                    ) : (
                      mapOccurrences(
                        a.auth ?? [],
                        (item) => JSON.stringify([item.type, item.username]),
                        (item, key) => {
                          const type = typeof item.type === "string" ? item.type : "";
                          const username = typeof item.username === "string" ? item.username : "";
                          const label = type || username || t("Auth");
                          return (
                            <span key={key} className="inline-flex items-center gap-1 text-[11px]">
                              <KeyRoundIcon className="size-3 text-muted-foreground" />
                              <span className="font-mono">{label}</span>
                            </span>
                          );
                        },
                      )
                    )}
                  </TableCell>
                  <TableCell className="w-8 pl-0">
                    <Button
                      variant="ghost"
                      size="icon"
                      className="size-7 text-muted-foreground hover:text-destructive"
                      onClick={() => openDelete([a.id])}
                      aria-label={t("Delete asset {name}", { name: a.url || a.id })}
                    >
                      <Trash2Icon className="size-3.5" />
                    </Button>
                  </TableCell>
                </TableRow>
              );
            })}
          </AssetCard>
        </TabsContent>

        {/* Endpoints */}
        <TabsContent value="endpoint" className="mt-0 flex min-h-0 flex-1 flex-col gap-2">
          {searchBox}
          <AssetCard
            cols={["", "Method", "Full URL", "Params", ""]}
            loaded={loaded}
            total={total}
            page={page}
            size={size}
            onSize={setSize}
            onPage={setPage}
            rows={currentRows}
            selected={selected}
            onToggleAll={(ids) => toggleSelectAll(ids)}
          >
            {slice(tabData("endpoint")).map((a) => (
              <TableRow key={a.id} className={selected.has(a.id) ? "bg-muted/40" : undefined}>
                <TableCell className="w-8 pr-0">
                  <Checkbox checked={selected.has(a.id)} onCheckedChange={() => toggleSelect(a.id)} />
                </TableCell>
                <TableCell className="w-16">
                  <MethodBadge method={a.method || ""} />
                </TableCell>
                <TableCell className="max-w-sm truncate font-mono text-xs" title={a.url}>
                  {a.url || "—"}
                </TableCell>
                <TableCell>
                  <Chips
                    items={(a.params ?? []).map((p) => {
                      const item = p as Record<string, string>;
                      return item.name ? `${item.name}(${item.location || "?"})` : "?";
                    })}
                    mono
                  />
                </TableCell>
                <TableCell className="w-8 pl-0">
                  <Button
                    variant="ghost"
                    size="icon"
                    className="size-7 text-muted-foreground hover:text-destructive"
                    onClick={() => openDelete([a.id])}
                    aria-label={t("Delete asset {name}", { name: a.url || a.id })}
                  >
                    <Trash2Icon className="size-3.5" />
                  </Button>
                </TableCell>
              </TableRow>
            ))}
          </AssetCard>
        </TabsContent>

        <TabsContent value="drift" className="mt-0 flex min-h-0 flex-1 flex-col overflow-auto">
          <AssetDriftPanel key={companyId ?? "all"} companyId={companyId ?? undefined} />
        </TabsContent>

        <TabsContent value="schedules" className="mt-0 flex min-h-0 flex-1 flex-col overflow-auto">
          <ScheduledSweepsPanel key={companyId ?? "all"} companyId={companyId ?? undefined} />
        </TabsContent>

        <TabsContent value="surface" className="mt-0 flex min-h-0 flex-1 flex-col overflow-hidden">
          <AttackSurfaceWorkbench companyId={companyId ?? undefined} />
        </TabsContent>
      </Tabs>

      <AlertDialog open={deleteOpen} onOpenChange={(open) => dispatch({ type: "assetDeleteChanged", patch: { open } })}>
        <AlertDialogContent>
          <AlertDialogHeader>
            <AlertDialogTitle>{t("Confirm delete")}</AlertDialogTitle>
            <AlertDialogDescription>
              {t("This will permanently delete {count} asset records. This action cannot be undone.", {
                count: deleteIds.length,
              })}
            </AlertDialogDescription>
          </AlertDialogHeader>
          <AlertDialogFooter>
            <AlertDialogCancel disabled={deleting}>{t("Cancel")}</AlertDialogCancel>
            <AlertDialogAction
              onClick={(e) => {
                e.preventDefault();
                void confirmDelete();
              }}
              disabled={deleting}
              className="bg-destructive text-destructive-foreground hover:bg-destructive/90"
            >
              {deleting ? t("Deleting…") : t("Confirm delete")}
            </AlertDialogAction>
          </AlertDialogFooter>
        </AlertDialogContent>
      </AlertDialog>

      <AlertDialog
        open={!!companyDeleteTarget}
        onOpenChange={(o) => {
          if (!o) {
            dispatch({ type: "companyDeleteDismissed" });
          }
        }}
      >
        <AlertDialogContent>
          <AlertDialogHeader>
            <AlertDialogTitle>
              {t("Delete company · {name}", { name: companyDeleteTarget?.name ?? "" })}
            </AlertDialogTitle>
            <AlertDialogDescription asChild>
              <div className="space-y-3">
                <p>
                  {t(
                    "This will permanently delete the company and its asset scope configuration. This action cannot be undone.",
                  )}
                </p>
                <label
                  htmlFor="delete-assets-opt"
                  className="flex cursor-pointer items-center gap-2.5 rounded-md border p-3 hover:bg-muted/50"
                >
                  <Checkbox
                    id="delete-assets-opt"
                    checked={companyDeleteAssets}
                    onCheckedChange={(v) => dispatch({ type: "companyDeleteAssetsChanged", deleteAssets: !!v })}
                  />
                  <span className="text-sm leading-snug">
                    {t("Also delete all assets under this company")}
                    <span className="block text-muted-foreground text-xs">
                      {t("Leave unchecked to keep the assets and only remove the ownership")}
                    </span>
                  </span>
                </label>
              </div>
            </AlertDialogDescription>
          </AlertDialogHeader>
          <AlertDialogFooter>
            <AlertDialogCancel disabled={companyDeleting}>{t("Cancel")}</AlertDialogCancel>
            <AlertDialogAction
              onClick={(e) => {
                e.preventDefault();
                void confirmDeleteCompany();
              }}
              disabled={companyDeleting}
              className="bg-destructive text-destructive-foreground hover:bg-destructive/90"
            >
              {companyDeleting ? t("Deleting…") : t("Confirm delete")}
            </AlertDialogAction>
          </AlertDialogFooter>
        </AlertDialogContent>
      </AlertDialog>
    </div>
  );
}

function AssetCard({
  cols,
  loaded,
  total,
  page,
  size,
  onSize,
  onPage,
  rows: dataRows,
  selected,
  onToggleAll,
  children,
}: {
  cols: string[];
  loaded: boolean;
  total: number;
  page: number;
  size: number;
  onSize: React.Dispatch<React.SetStateAction<number>>;
  onPage: React.Dispatch<React.SetStateAction<number>>;
  rows?: Asset[];
  selected?: Set<number>;
  onToggleAll?: (ids: number[]) => void;
  children: React.ReactNode;
}) {
  const childRows = React.Children.toArray(children);
  const pageCount = Math.max(1, Math.ceil(total / size));
  const start = total === 0 ? 0 : page * size + 1;
  const end = page * size + childRows.length;

  const pageIds = dataRows == null ? [] : dataRows.map((r) => r.id);
  const allSelected = pageIds.length > 0 && selected != null && pageIds.every((id) => selected.has(id));
  const someSelected = selected != null && pageIds.some((id) => selected.has(id));
  function selectionState() {
    if (allSelected) return true;
    return someSelected ? "indeterminate" : false;
  }

  return (
    <Card className="flex min-h-0 flex-1 flex-col overflow-hidden py-0">
      <div className="scrollbar-thin scrollbar-track-transparent min-h-0 flex-1 overflow-auto">
        <Table>
          <TableHeader className="sticky top-0 z-10 bg-card">
            <TableRow>
              {mapOccurrences(
                cols,
                (column) => column,
                (c, key, i) =>
                  c === "" && i === 0 && onToggleAll ? (
                    <TableHead key={key} className="w-8 pr-0">
                      <Checkbox checked={selectionState()} onCheckedChange={() => onToggleAll(pageIds)} />
                    </TableHead>
                  ) : (
                    <TableHead key={key}>{c && t(c)}</TableHead>
                  ),
              )}
            </TableRow>
          </TableHeader>
          <TableBody>
            {childRows.length > 0 ? (
              childRows
            ) : (
              <TableRow>
                <TableCell colSpan={cols.length} className="py-12 text-center text-muted-foreground text-sm">
                  {loaded ? t("No data.") : t("Loading…")}
                </TableCell>
              </TableRow>
            )}
          </TableBody>
        </Table>
      </div>
      {total > 0 && (
        <div className="flex shrink-0 items-center gap-2 border-t px-3 py-1.5 text-muted-foreground text-xs">
          <Select value={String(size)} onValueChange={(v) => onSize(Number(v))}>
            <SelectTrigger size="sm" className="h-7 w-24">
              <SelectValue />
            </SelectTrigger>
            <SelectContent>
              <SelectGroup>
                {PAGE_SIZES.map((n) => (
                  <SelectItem key={n} value={String(n)}>
                    {t("{count} / page", { count: n })}
                  </SelectItem>
                ))}
              </SelectGroup>
            </SelectContent>
          </Select>
          <span className="tabular-nums">
            {start}–{end} / {total}
          </span>
          {pageCount > 1 && (
            <div className="flex items-center gap-2">
              <Button
                variant="outline"
                size="icon"
                className="size-7"
                disabled={page <= 0}
                onClick={() => onPage((p) => Math.max(0, p - 1))}
              >
                <ChevronLeftIcon />
              </Button>
              <span className="tabular-nums">
                {page + 1} / {pageCount}
              </span>
              <Button
                variant="outline"
                size="icon"
                className="size-7"
                disabled={page + 1 >= pageCount}
                onClick={() => onPage((p) => Math.min(pageCount - 1, p + 1))}
              >
                <ChevronRightIcon />
              </Button>
            </div>
          )}
        </div>
      )}
    </Card>
  );
}

function Chips({ items, mono }: { items: string[]; mono?: boolean }) {
  const clean = items.filter(Boolean);
  if (clean.length === 0) return <span className="text-muted-foreground text-xs">—</span>;
  return (
    <div className="flex flex-wrap gap-1">
      {mapOccurrences(
        clean,
        (item) => item,
        (s, key) => (
          <Badge key={key} variant="outline" className={cn("text-[10px]", mono && "font-mono")}>
            {s}
          </Badge>
        ),
      )}
    </div>
  );
}

function CompanyAvatar({ name, logo }: { name: string; logo?: string }) {
  const initial = (name.trim()[0] ?? "?").toUpperCase();
  return (
    <Avatar className="size-7 shrink-0">
      {logo ? <AvatarImage src={logo} alt={name} /> : null}
      <AvatarFallback className="text-xs">{initial}</AvatarFallback>
    </Avatar>
  );
}

// Warnings from the backend describe pre-existing data problems (not errors in the submitted lines); the save itself
// already succeeded. Show them longer because the user must fix specific assets — a glance at the title is not enough.
function showScopeWarnings(warnings?: string[]) {
  for (const warning of warnings ?? []) {
    toast.warning(warning, { duration: 15000 });
  }
}

function savedScopeRules(company: Company): CompanyScopeRule[] {
  return (company.scope ?? [])
    .map((scope) => ({ kind: scope.kind, value: scope.raw.trim() }))
    .filter((scope) => scope.value);
}

function savedScopeText(company: Company): string {
  return savedScopeRules(company)
    .map((scope) => scope.value)
    .join("\n");
}

// Creating a company uses the same right-side drawer as tasks and LLM editing.
function CompanyDialog({ onSaved }: { onSaved: () => void }) {
  const [open, setOpen] = React.useState(false);
  const [name, setName] = React.useState("");
  const [scopeText, setScopeText] = React.useState("");
  const [busy, setBusy] = React.useState(false);
  const parsedScope = React.useMemo(() => parseCompanyScopeText(scopeText), [scopeText]);

  React.useEffect(() => {
    if (!open) return;
    setName("");
    setScopeText("");
  }, [open]);

  const submit = async () => {
    if (!name.trim()) {
      toast.error(t("Please enter a company name"));
      return;
    }
    if (parsedScope.errors.length > 0) {
      toast.error(t("Please fix the invalid asset scope"));
      return;
    }
    setBusy(true);
    try {
      const res = await api.createCompany(name.trim(), parsedScope.rules);
      const added = res.scope_added ?? 0;
      const invalid = res.scope_invalid ?? 0;
      if (invalid > 0)
        toast.warning(t("Company created, {added} scopes added; {invalid} invalid lines", { added, invalid }));
      else toast.success(t("Company created, {added} scopes added", { added }));
      setOpen(false);
      onSaved();
    } catch (e) {
      const msg = String((e as Error)?.message ?? e);
      if (/:\s*409$/.test(msg)) toast.error(t("Company already exists; try a different name"));
      else toast.error(t("Save failed: {error}", { error: msg }));
    } finally {
      setBusy(false);
    }
  };

  return (
    <Sheet open={open} onOpenChange={setOpen}>
      <SheetTrigger asChild>
        <Button size="sm">
          <BuildingIcon data-icon="inline-start" /> {t("Add company")}
        </Button>
      </SheetTrigger>
      <SheetContent className="w-full! max-w-none! gap-0 p-0 sm:w-[520px]! sm:max-w-[520px]!">
        <SheetHeader className="border-b p-6">
          <SheetTitle>{t("Add company")}</SheetTitle>
          <SheetDescription>
            {t(
              "Configure the company and its asset scope. Keywords only serve as agent hints and do not automatically assign assets.",
            )}
          </SheetDescription>
        </SheetHeader>
        <div className="flex-1 overflow-y-auto p-6">
          <FieldGroup>
            <Field>
              <FieldLabel htmlFor="cn-name">{t("Company name")}</FieldLabel>
              <Input
                id="cn-name"
                placeholder={t("e.g. Acme Corp (name must be unique)")}
                value={name}
                onChange={(e) => setName(e.target.value)}
              />
            </Field>
            <ScopeTextEditor id="cn-scope" value={scopeText} onValueChange={setScopeText} parsed={parsedScope} />
          </FieldGroup>
        </div>
        <SheetFooter className="flex-row justify-end gap-2 border-t p-4">
          <Button variant="outline" onClick={() => setOpen(false)} disabled={busy}>
            {t("Cancel")}
          </Button>
          <Button onClick={submit} disabled={busy || !name.trim() || parsedScope.errors.length > 0}>
            {busy ? t("Saving…") : t("Save")}
          </Button>
        </SheetFooter>
      </SheetContent>
    </Sheet>
  );
}

// Edit (overwrite) asset scope dialog
function EditScopeDialog({ company, onSaved }: { company: Company; onSaved: () => void }) {
  const [open, setOpen] = React.useState(false);
  const [scopeText, setScopeText] = React.useState("");
  const [reason, setReason] = React.useState("");
  const [busy, setBusy] = React.useState(false);
  const preservedScopeRules = React.useMemo(() => savedScopeRules(company), [company]);
  const parsedScope = React.useMemo(
    () => parseCompanyScopeText(scopeText, { preservedRules: preservedScopeRules }),
    [preservedScopeRules, scopeText],
  );

  React.useEffect(() => {
    if (!open) return;
    setScopeText(savedScopeText(company));
    setReason("");
  }, [open, company]);

  const submit = async () => {
    if (parsedScope.errors.length > 0) {
      toast.error(t("Please fix the invalid asset scope"));
      return;
    }
    setBusy(true);
    try {
      const res = await api.updateCompanyScope(company.id, parsedScope.rules, reason);
      const errCount = res.invalid ?? 0;
      if (errCount > 0) toast.warning(t("Saved; {count} invalid lines", { count: errCount }));
      else toast.success(t("Scope updated, {count} entries in total", { count: res.added }));
      showScopeWarnings(res.warnings);
      setOpen(false);
      onSaved();
    } catch (e) {
      toast.error(t("Save failed: {error}", { error: String((e as Error)?.message ?? e) }));
    } finally {
      setBusy(false);
    }
  };

  return (
    <Dialog open={open} onOpenChange={setOpen}>
      <DialogTrigger asChild>
        <Button variant="outline" size="sm" className="h-7">
          {t("Edit")}
        </Button>
      </DialogTrigger>
      <DialogContent>
        <DialogHeader>
          <DialogTitle>{t("Edit asset scope · {name}", { name: company.name })}</DialogTitle>
          <DialogDescription>
            {t(
              "Saving replaces all existing scopes. ICP matches assets exactly; company keywords only serve as agent hints.",
            )}
          </DialogDescription>
        </DialogHeader>
        <FieldGroup className="py-2">
          <ScopeTextEditor
            id={`edit-company-scope-${company.id}`}
            value={scopeText}
            onValueChange={setScopeText}
            parsed={parsedScope}
          />
          <Field>
            <FieldLabel htmlFor="es-reason">{t("Attribution basis (optional)")}</FieldLabel>
            <Input
              id="es-reason"
              placeholder={t("e.g. certificate / whois / ASN evidence")}
              value={reason}
              onChange={(e) => setReason(e.target.value)}
            />
          </Field>
        </FieldGroup>
        <DialogFooter>
          <Button variant="outline" onClick={() => setOpen(false)} disabled={busy}>
            {t("Cancel")}
          </Button>
          <Button onClick={submit} disabled={busy || parsedScope.errors.length > 0}>
            {busy ? t("Saving…") : t("Overwrite save")}
          </Button>
        </DialogFooter>
      </DialogContent>
    </Dialog>
  );
}

// Append asset scope dialog
function AppendScopeDialog({ company, onSaved }: { company: Company; onSaved: () => void }) {
  const [open, setOpen] = React.useState(false);
  const [scopeText, setScopeText] = React.useState("");
  const [reason, setReason] = React.useState("");
  const [busy, setBusy] = React.useState(false);
  const parsedScope = React.useMemo(() => parseCompanyScopeText(scopeText), [scopeText]);

  React.useEffect(() => {
    if (!open) return;
    setScopeText("");
    setReason("");
  }, [open]);

  const submit = async () => {
    if (parsedScope.rules.length === 0) {
      toast.error(t("Please enter the scopes to append"));
      return;
    }
    if (parsedScope.errors.length > 0) {
      toast.error(t("Please fix the invalid asset scope"));
      return;
    }
    setBusy(true);
    try {
      const res = await api.addCompanyScope(company.id, parsedScope.rules, reason);
      const errCount = res.invalid ?? 0;
      if (errCount > 0) toast.warning(t("Saved; {count} invalid lines", { count: errCount }));
      else toast.success(t("Appended {count} scopes", { count: res.added }));
      showScopeWarnings(res.warnings);
      setOpen(false);
      onSaved();
    } catch (e) {
      toast.error(t("Save failed: {error}", { error: String((e as Error)?.message ?? e) }));
    } finally {
      setBusy(false);
    }
  };

  return (
    <Dialog open={open} onOpenChange={setOpen}>
      <DialogTrigger asChild>
        <Button variant="outline" size="sm" className="h-7">
          {t("Append")}
        </Button>
      </DialogTrigger>
      <DialogContent>
        <DialogHeader>
          <DialogTitle>{t("Append asset scope · {name}", { name: company.name })}</DialogTitle>
          <DialogDescription>
            {t(
              "New scopes are appended to the existing ones. ICP matches assets exactly; company keywords only serve as agent hints.",
            )}
          </DialogDescription>
        </DialogHeader>
        <FieldGroup className="py-2">
          <ScopeTextEditor
            id={`append-company-scope-${company.id}`}
            value={scopeText}
            onValueChange={setScopeText}
            parsed={parsedScope}
          />
          <Field>
            <FieldLabel htmlFor="as-reason">{t("Attribution basis (optional)")}</FieldLabel>
            <Input
              id="as-reason"
              placeholder={t("e.g. certificate / whois / ASN evidence")}
              value={reason}
              onChange={(e) => setReason(e.target.value)}
            />
          </Field>
        </FieldGroup>
        <DialogFooter>
          <Button variant="outline" onClick={() => setOpen(false)} disabled={busy}>
            {t("Cancel")}
          </Button>
          <Button onClick={submit} disabled={busy || parsedScope.rules.length === 0 || parsedScope.errors.length > 0}>
            {busy ? t("Saving…") : t("Append")}
          </Button>
        </DialogFooter>
      </DialogContent>
    </Dialog>
  );
}
