import { useCallback, useEffect, useMemo, useState } from "react";
import {
  Building2,
  FileText,
  Play,
  Plus,
  Radar,
  RefreshCw,
  Search,
  Trash2,
  X,
} from "lucide-react";
import { useQuery } from "@tanstack/react-query";
import { ConfirmDialog } from "../components/ui/ConfirmDialog";
import { SegmentedControl } from "../components/ui/SegmentedControl";
import { AssetImportModal } from "../features/assets/AssetImportModal";
import {
  AssetDetailDrawer,
  AssetDispatchModal,
} from "../features/assets/AssetModals";
import { AssetsTable } from "../features/assets/AssetsTable";
import {
  AssetCollection,
  AssetCompany,
  PriorityMode,
  SortByMode,
} from "../features/assets/assetsTypes";
import { AttackSurfaceRail } from "../features/assets/AttackSurfaceRail";
import { OrgCollectionsDrawer } from "../features/assets/OrgCollectionsDrawer";
import { api } from "../lib/api";
import { generateReportAsync } from "../lib/asyncJobs";
import { CATEGORY_LABELS, formatNumber } from "../lib/format";
import {
  assessAssetPriority,
  fetchHighPriorityAssets,
  HIGH_PRIORITY_CATEGORIES,
  ScoredAsset,
} from "../lib/priority";
import { qk, queryClient } from "../lib/queryClient";
import { useRoute } from "../lib/router";
import {
  AgentRecord,
  Asset,
  AssetCategorySummary,
  PageId,
  Task,
} from "../types";

const PAGE_LIMIT = 150;
const VALID_PRIORITY_MODES = new Set<PriorityMode>(["high", "p0", "all"]);
const HIGH_PRIORITY_CAT_SET = new Set<string>(HIGH_PRIORITY_CATEGORIES);

interface AssetsMetaPayload {
  taxonomy: AssetCategorySummary[];
  agents: AgentRecord[];
  collections: AssetCollection[];
  companies: AssetCompany[];
}

export function AssetsPage({
  initialCategory,
  initialHighPriority = false,
  onClearInitialCategory,
  onClearInitialHighPriority,
  onNavigate,
  onJumpTask,
  onRefreshGlobal,
  notify,
}: {
  initialCategory?: string | null;
  initialHighPriority?: boolean;
  onClearInitialCategory?: () => void;
  onClearInitialHighPriority?: () => void;
  onNavigate: (p: PageId) => void;
  onJumpTask?: (tid: number) => void;
  onRefreshGlobal: () => void;
  notify: (kind: "success" | "error" | "info", msg: string) => void;
}) {
  const { params, setParam, setParams } = useRoute();

  // Derive canonical filter state from URL hash params (with initial* fallback)
  const urlCategory = params.get("category");
  const selectedCat = urlCategory || initialCategory || "all";

  const urlPriority = params.get("priority") as PriorityMode | null;
  const priorityMode: PriorityMode =
    urlPriority && VALID_PRIORITY_MODES.has(urlPriority)
      ? urlPriority
      : initialHighPriority
      ? "high"
      : selectedCat !== "all" && !HIGH_PRIORITY_CAT_SET.has(selectedCat)
      ? "all"
      : "high";

  const triageFilter = params.get("triage") || "all";
  const selectedKind = params.get("kind") || "all";
  const selectedCollection = params.get("collection") || "";
  const sortBy: SortByMode =
    params.get("sort") === "recent" ? "recent" : "priority";
  const urlQuery = params.get("q") || "";

  const [searchInput, setSearchInput] = useState(urlQuery);
  const [extraAssets, setExtraAssets] = useState<Asset[]>([]);
  const [hasMore, setHasMore] = useState(false);
  const [loadingMore, setLoadingMore] = useState(false);

  const [selectedIds, setSelectedIds] = useState<number[]>([]);
  const [detailAsset, setDetailAsset] = useState<Asset | null>(null);
  const [copiedId, setCopiedId] = useState<number | null>(null);
  const [quickDispatchId, setQuickDispatchId] = useState<number | null>(null);

  const [importOpen, setImportOpen] = useState(false);
  const [orgDrawerOpen, setOrgDrawerOpen] = useState(false);
  const [dispatchOpen, setDispatchOpen] = useState(false);
  const [confirmDeleteOpen, setConfirmDeleteOpen] = useState(false);
  const [enrichBusy, setEnrichBusy] = useState(false);
  const [reportBusy, setReportBusy] = useState(false);

  // Keep searchInput aligned if URL q changes externally (e.g. browser back)
  useEffect(() => {
    setSearchInput(urlQuery);
  }, [urlQuery]);

  // Debounce search input -> URL ?q=
  useEffect(() => {
    const trimmed = searchInput.trim();
    if (trimmed === urlQuery) return;
    const timer = window.setTimeout(() => {
      setParam("q", trimmed || null, { replace: true });
    }, 240);
    return () => window.clearTimeout(timer);
  }, [searchInput, urlQuery, setParam]);

  // Clear pagination & selection whenever query parameters change
  const filterSignature = `${priorityMode}|${selectedCat}|${triageFilter}|${selectedKind}|${selectedCollection}|${urlQuery}`;
  useEffect(() => {
    setExtraAssets([]);
    setSelectedIds([]);
  }, [filterSignature]);

  const useFocusedHighPriorityFetch =
    priorityMode !== "all" &&
    selectedCat === "all" &&
    selectedKind === "all" &&
    !selectedCollection &&
    !urlQuery &&
    (triageFilter === "all" || triageFilter === "unprocessed");

  const metaQuery = useQuery<AssetsMetaPayload>({
    queryKey: qk.assetsMeta,
    staleTime: 25_000,
    queryFn: async ({ signal }) => {
      const [taxRes, agRes, colRes, compRes] = await Promise.allSettled([
        api.get<{ categories: AssetCategorySummary[] }>(
          "/assets/taxonomy",
          signal
        ),
        api.get<{ items: AgentRecord[] }>("/agents", signal),
        api.get<{ items: AssetCollection[] }>("/collections", signal),
        api.get<{ items: AssetCompany[] }>("/companies", signal),
      ]);
      return {
        taxonomy:
          taxRes.status === "fulfilled" ? taxRes.value.categories || [] : [],
        agents: agRes.status === "fulfilled" ? agRes.value.items || [] : [],
        collections:
          colRes.status === "fulfilled" ? colRes.value.items || [] : [],
        companies:
          compRes.status === "fulfilled" ? compRes.value.items || [] : [],
      };
    },
  });

  const buildListPath = useCallback(
    (offset: number) => {
      const qs = new URLSearchParams();
      qs.set("limit", String(PAGE_LIMIT));
      if (offset > 0) qs.set("offset", String(offset));
      if (selectedCat !== "all") qs.set("category", selectedCat);
      if (triageFilter !== "all") qs.set("triage_status", triageFilter);
      if (selectedKind !== "all") qs.set("kind", selectedKind);
      if (selectedCollection) qs.set("collection_id", selectedCollection);
      if (urlQuery) qs.set("q", urlQuery);
      return `/assets?${qs.toString()}`;
    },
    [selectedCat, triageFilter, selectedKind, selectedCollection, urlQuery]
  );

  const listQuery = useQuery<{
    assets: Asset[];
    scoredFromFocus?: ScoredAsset[];
    more: boolean;
  }>({
    queryKey: qk.assets(
      useFocusedHighPriorityFetch
        ? `focus:${triageFilter}:${priorityMode}`
        : filterSignature
    ),
    staleTime: 15_000,
    placeholderData: (prev) => prev,
    queryFn: async ({ signal }) => {
      if (useFocusedHighPriorityFetch) {
        const items = await fetchHighPriorityAssets({
          onlyUnprocessed: triageFilter === "unprocessed",
          perCategoryLimit: 60,
          signal,
        });
        return {
          assets: items.map((s) => s.asset),
          scoredFromFocus: items,
          more: false,
        };
      }
      const res = await api.get<{ items: Asset[] }>(buildListPath(0), signal);
      const items = res.items || [];
      return {
        assets: items,
        more: items.length === PAGE_LIMIT,
      };
    },
  });

  useEffect(() => {
    setHasMore(listQuery.data?.more ?? false);
  }, [listQuery.data?.more]);

  const taxonomy = metaQuery.data?.taxonomy ?? [];
  const agents = metaQuery.data?.agents ?? [];
  const collections = metaQuery.data?.collections ?? [];
  const companies = metaQuery.data?.companies ?? [];

  const taxonomySorted = useMemo(() => {
    return [...taxonomy].sort((a, b) => {
      const ap = HIGH_PRIORITY_CAT_SET.has(a.category) ? 0 : 1;
      const bp = HIGH_PRIORITY_CAT_SET.has(b.category) ? 0 : 1;
      if (ap !== bp) return ap - bp;
      return b.unprocessed - a.unprocessed || b.total - a.total;
    });
  }, [taxonomy]);

  const { totalAll, totalUnprocessed, highPriorityUnprocessed } =
    useMemo(() => {
      let all = 0;
      let unp = 0;
      let hiUnp = 0;
      for (const c of taxonomy) {
        all += c.total;
        unp += c.unprocessed;
        if (HIGH_PRIORITY_CAT_SET.has(c.category)) {
          hiUnp += c.unprocessed;
        }
      }
      return {
        totalAll: all,
        totalUnprocessed: unp,
        highPriorityUnprocessed: hiUnp,
      };
    }, [taxonomy]);

  const rawAssets = useMemo(() => {
    const base = listQuery.data?.assets ?? [];
    if (extraAssets.length === 0) return base;
    const seen = new Set(base.map((a) => a.id));
    const merged = [...base];
    for (const a of extraAssets) {
      if (!seen.has(a.id)) {
        seen.add(a.id);
        merged.push(a);
      }
    }
    return merged;
  }, [listQuery.data?.assets, extraAssets]);

  const scoredAssets = useMemo<ScoredAsset[]>(() => {
    const baseScored: ScoredAsset[] = rawAssets.map((a) => ({
      asset: a,
      priority: assessAssetPriority(a),
    }));

    const filtered = baseScored.filter(({ priority }) => {
      if (priorityMode === "p0") return priority.tier === "P0";
      if (priorityMode === "high")
        return priority.tier === "P0" || priority.tier === "P1";
      return true;
    });

    if (sortBy === "recent") {
      return [...filtered].sort(
        (a, b) => b.asset.last_seen - a.asset.last_seen || b.asset.id - a.asset.id
      );
    }
    return [...filtered].sort(
      (a, b) => b.priority.score - a.priority.score || b.asset.id - a.asset.id
    );
  }, [rawAssets, priorityMode, sortBy]);

  const refreshAssetsAndMeta = useCallback(() => {
    void queryClient.invalidateQueries({ queryKey: qk.assetsRoot });
    void queryClient.invalidateQueries({ queryKey: qk.summaryRoot });
    onRefreshGlobal();
  }, [onRefreshGlobal]);

  const handleLoadMore = async () => {
    if (loadingMore || !hasMore || useFocusedHighPriorityFetch) return;
    setLoadingMore(true);
    try {
      const nextOffset = rawAssets.length;
      const res = await api.get<{ items: Asset[] }>(buildListPath(nextOffset));
      const items = res.items || [];
      setExtraAssets((prev) => [...prev, ...items]);
      setHasMore(items.length === PAGE_LIMIT);
    } catch (err) {
      notify("error", err instanceof Error ? err.message : String(err));
    } finally {
      setLoadingMore(false);
    }
  };

  const toggleAll = () => {
    if (selectedIds.length === scoredAssets.length && scoredAssets.length > 0) {
      setSelectedIds([]);
    } else {
      setSelectedIds(scoredAssets.map((s) => s.asset.id));
    }
  };

  const toggleSelect = (id: number) => {
    setSelectedIds((prev) =>
      prev.includes(id) ? prev.filter((x) => x !== id) : [...prev, id]
    );
  };

  const handleCopyTarget = async (asset: Asset) => {
    const target =
      asset.host && asset.path
        ? `${asset.host}${asset.path}`
        : asset.host || asset.ip || `#${asset.id}`;
    try {
      await navigator.clipboard.writeText(target);
      setCopiedId(asset.id);
      window.setTimeout(() => setCopiedId((cur) => (cur === asset.id ? null : cur)), 1400);
    } catch {
      notify("error", "复制失败，请手动复制");
    }
  };

  const handleQuickDispatch = async (asset: Asset) => {
    setQuickDispatchId(asset.id);
    try {
      const target =
        asset.host && asset.path
          ? `${asset.host}${asset.path}`
          : asset.host || asset.ip || `asset #${asset.id}`;
      const res = await api.post<{ task: Task; attached_assets: number }>(
        "/assets/dispatch",
        {
          asset_ids: [asset.id],
          title: `排查 ${target}`.slice(0, 48),
          goal: `针对资产 ${target} (${CATEGORY_LABELS[asset.category] || asset.category}) 进行全面安全排查与漏洞验证`,
          agent_key: "worker",
        }
      );
      notify("success", `已派发任务 #${res.task.id}`);
      refreshAssetsAndMeta();
      onJumpTask?.(res.task.id);
    } catch (err) {
      notify("error", err instanceof Error ? err.message : String(err));
    } finally {
      setQuickDispatchId(null);
    }
  };

  const handleTriageBatch = async (ids: number[], status: string) => {
    if (ids.length === 0) return;
    try {
      const res = await api.post<{ updated: number }>("/assets/triage", {
        asset_ids: ids,
        triage_status: status,
      });
      notify("success", `已更新 ${res.updated} 项资产状态`);
      setSelectedIds((prev) => prev.filter((id) => !ids.includes(id)));
      refreshAssetsAndMeta();
    } catch (err) {
      notify("error", err instanceof Error ? err.message : String(err));
    }
  };

  const handleUpdateAsset = async (
    id: number,
    opts: { category?: string; triage_status?: string }
  ): Promise<boolean> => {
    try {
      await api.post("/assets/triage", {
        asset_ids: [id],
        ...opts,
      });
      setDetailAsset((prev) =>
        prev && prev.id === id
          ? {
              ...prev,
              category: opts.category ?? prev.category,
              triage_status: opts.triage_status ?? prev.triage_status,
            }
          : prev
      );
      notify("success", "资产属性已更新");
      refreshAssetsAndMeta();
      return true;
    } catch (err) {
      notify("error", err instanceof Error ? err.message : String(err));
      return false;
    }
  };

  const handleBatchDispatchSubmit = async (agentKey: string, goal: string) => {
    if (selectedIds.length === 0) return;
    try {
      const res = await api.post<{ task: Task; attached_assets: number }>(
        "/assets/dispatch",
        {
          asset_ids: selectedIds,
          goal,
          agent_key: agentKey,
        }
      );
      notify(
        "success",
        `已创建任务 #${res.task.id} 并挂载 ${res.attached_assets} 项资产`
      );
      setDispatchOpen(false);
      setSelectedIds([]);
      refreshAssetsAndMeta();
      onJumpTask?.(res.task.id);
    } catch (err) {
      notify("error", err instanceof Error ? err.message : String(err));
    }
  };

  const handleDeleteSelected = async () => {
    if (selectedIds.length === 0) return;
    try {
      const res = await api.del<{ deleted: number }>("/assets", {
        ids: selectedIds,
      });
      notify("success", `已删除 ${res.deleted} 项资产`);
      setConfirmDeleteOpen(false);
      setSelectedIds([]);
      refreshAssetsAndMeta();
    } catch (err) {
      notify("error", err instanceof Error ? err.message : String(err));
    }
  };

  const handleReclassify = async () => {
    try {
      const res = await api.post<{ reclassified: number }>(
        "/assets/reclassify",
        {}
      );
      notify("success", `已重新归类 ${res.reclassified} 项未锁定资产`);
      refreshAssetsAndMeta();
    } catch (err) {
      notify("error", err instanceof Error ? err.message : String(err));
    }
  };

  const handleEnrich = async (ids?: number[]) => {
    setEnrichBusy(true);
    try {
      const res = await api.post<{
        scanned: number;
        dns_resolved: number;
        http_probed: number;
        updated_assets: number;
      }>("/assets/enrich", {
        asset_ids: ids && ids.length > 0 ? ids : undefined,
        limit: ids && ids.length > 0 ? ids.length : 100,
      });
      notify(
        "success",
        `探测完成：扫描 ${res.scanned} 项，更新 ${res.updated_assets} 项（HTTP ${res.http_probed} / DNS ${res.dns_resolved}）`
      );
      refreshAssetsAndMeta();
    } catch (err) {
      notify("error", err instanceof Error ? err.message : String(err));
    } finally {
      setEnrichBusy(false);
    }
  };

  const handleGenerateReport = async () => {
    if (selectedIds.length === 0) return;
    setReportBusy(true);
    try {
      await generateReportAsync({
        asset_ids: selectedIds,
        retest_candidates: true,
      });
      notify("success", "已生成专题报告，前往报告中心查看");
      setSelectedIds([]);
      void queryClient.invalidateQueries({ queryKey: qk.reportsRoot });
      onNavigate("reports");
    } catch (err) {
      notify("error", err instanceof Error ? err.message : String(err));
    } finally {
      setReportBusy(false);
    }
  };

  const selectPriority = (mode: PriorityMode) => {
    onClearInitialHighPriority?.();
    setParam("priority", mode, { replace: true });
  };

  const selectCategory = (cat: string) => {
    onClearInitialCategory?.();
    const updates: Record<string, string | null> = {
      category: cat === "all" ? null : cat,
    };
    if (cat !== "all" && !HIGH_PRIORITY_CAT_SET.has(cat)) {
      updates.priority = "all";
    }
    setParams(updates, { replace: true });
  };

  return (
    <div className="flex-1 min-h-0 flex flex-col overflow-hidden bg-surface">
      {/* Slim Header Bar */}
      <header className="h-12 shrink-0 border-b border-hairline bg-surface px-4 lg:px-5 flex items-center justify-between gap-3">
        <div className="flex items-center gap-2.5 min-w-0">
          <h1 className="text-[13px] font-semibold text-ink-primary truncate">
            资产测绘
          </h1>
          <span className="hidden sm:inline-flex items-center gap-1.5 px-2 py-0.5 rounded-md bg-subtle border border-hairline text-[11px] font-mono tabular-nums text-ink-secondary">
            <span>共 {formatNumber(totalAll)}</span>
            <span className="text-ink-subtle">·</span>
            <span className="text-amber-600 dark:text-amber-400">
              待处理 {formatNumber(totalUnprocessed)}
            </span>
          </span>
        </div>

        <div className="flex items-center gap-2 shrink-0">
          <button
            type="button"
            onClick={() => setOrgDrawerOpen(true)}
            className="sg-btn-secondary h-8 px-2.5 text-xs"
          >
            <Building2 className="w-3.5 h-3.5" />
            <span className="hidden sm:inline">企业与合集</span>
          </button>

          <button
            type="button"
            disabled={enrichBusy}
            onClick={() => void handleEnrich()}
            className="sg-btn-secondary h-8 px-2.5 text-xs"
            title="并发 DNS / HTTP 探测补全活跃资产指纹"
          >
            <Radar
              className={`w-3.5 h-3.5 ${enrichBusy ? "animate-spin" : ""}`}
            />
            <span className="hidden md:inline">
              {enrichBusy ? "探测中..." : "探测补全"}
            </span>
          </button>

          <button
            type="button"
            onClick={() => setImportOpen(true)}
            className="sg-btn-primary h-8 px-3 text-xs"
          >
            <Plus className="w-3.5 h-3.5" />
            <span>录入 / 同步</span>
          </button>
        </div>
      </header>

      {/* Main Split Body */}
      <div className="flex-1 min-h-0 flex overflow-hidden">
        <AttackSurfaceRail
          taxonomySorted={taxonomySorted}
          selectedCat={selectedCat}
          priorityMode={priorityMode}
          totalAll={totalAll}
          totalUnprocessed={totalUnprocessed}
          highPriorityUnprocessed={highPriorityUnprocessed}
          onSelectHighPriority={() => {
            onClearInitialCategory?.();
            setParams(
              {
                category: null,
                priority: "high",
              },
              { replace: true }
            );
          }}
          onSelectAll={() => {
            onClearInitialCategory?.();
            onClearInitialHighPriority?.();
            setParams(
              {
                category: null,
                priority: "all",
              },
              { replace: true }
            );
          }}
          onSelectCategory={selectCategory}
          onReclassify={() => void handleReclassify()}
        />

        {/* Right Table Workspace */}
        <div className="flex-1 min-w-0 min-h-0 flex flex-col overflow-hidden">
          {/* Filter Bar */}
          <div className="shrink-0 border-b border-hairline bg-subtle/25 px-3 lg:px-4 py-2 flex flex-wrap items-center gap-2">
            <SegmentedControl<PriorityMode>
              size="sm"
              value={priorityMode}
              onChange={selectPriority}
              options={[
                { value: "high", label: "高优 P0/P1" },
                { value: "p0", label: "仅 P0" },
                { value: "all", label: "全部" },
              ]}
            />

            <select
              className="lg:hidden sg-input w-auto h-7 py-0 px-2 text-xs"
              value={selectedCat}
              onChange={(e) => selectCategory(e.target.value)}
            >
              <option value="all">全部分类</option>
              {taxonomySorted.map((c) => (
                <option key={c.category} value={c.category}>
                  {c.label} ({c.total})
                </option>
              ))}
            </select>

            <select
              className="sg-input w-auto h-7 py-0 px-2 text-xs"
              value={triageFilter}
              onChange={(e) =>
                setParam(
                  "triage",
                  e.target.value === "all" ? null : e.target.value,
                  { replace: true }
                )
              }
            >
              <option value="all">全部处置状态</option>
              <option value="unprocessed">待处理</option>
              <option value="processing">处理中</option>
              <option value="done">已处理</option>
              <option value="ignored">已忽略</option>
            </select>

            <select
              className="sg-input w-auto h-7 py-0 px-2 text-xs"
              value={selectedKind}
              onChange={(e) =>
                setParam(
                  "kind",
                  e.target.value === "all" ? null : e.target.value,
                  { replace: true }
                )
              }
            >
              <option value="all">全部类型</option>
              <option value="endpoint">端点 (Endpoint)</option>
              <option value="service">服务 (Service)</option>
              <option value="domain">域名 (Domain)</option>
              <option value="ip">IP</option>
            </select>

            {collections.length > 0 && (
              <select
                className="sg-input w-auto max-w-[160px] h-7 py-0 px-2 text-xs"
                value={selectedCollection}
                onChange={(e) =>
                  setParam("collection", e.target.value || null, {
                    replace: true,
                  })
                }
              >
                <option value="">全部合集</option>
                {collections.map((c) => (
                  <option key={c.id} value={String(c.id)}>
                    {c.name} ({c.asset_count})
                  </option>
                ))}
              </select>
            )}

            <select
              className="sg-input w-auto h-7 py-0 px-2 text-xs"
              value={sortBy}
              onChange={(e) =>
                setParam(
                  "sort",
                  e.target.value === "priority" ? null : e.target.value,
                  { replace: true }
                )
              }
            >
              <option value="priority">按风险评分排序</option>
              <option value="recent">按最近更新排序</option>
            </select>

            <div className="relative flex-1 min-w-[180px] max-w-[280px]">
              <Search className="w-3.5 h-3.5 text-ink-muted absolute left-2.5 top-1/2 -translate-y-1/2 pointer-events-none" />
              <input
                type="text"
                value={searchInput}
                onChange={(e) => setSearchInput(e.target.value)}
                placeholder="搜域名 / IP / 路径 / 标题..."
                className="sg-input h-7 pl-7 pr-6 py-0 text-xs"
              />
              {searchInput && (
                <button
                  type="button"
                  onClick={() => {
                    setSearchInput("");
                    setParam("q", null, { replace: true });
                  }}
                  className="absolute right-1.5 top-1/2 -translate-y-1/2 text-ink-muted hover:text-ink-primary"
                  aria-label="清空搜索"
                >
                  <X className="w-3 h-3" />
                </button>
              )}
            </div>

            <button
              type="button"
              onClick={refreshAssetsAndMeta}
              className="sg-btn-ghost h-7 px-2 text-xs ml-auto"
              title="刷新列表"
            >
              <RefreshCw
                className={`w-3.5 h-3.5 ${
                  listQuery.isFetching ? "animate-spin" : ""
                }`}
              />
            </button>
          </div>

          <AssetsTable
            scoredAssets={scoredAssets}
            loading={listQuery.isLoading}
            loadingMore={loadingMore}
            hasMore={hasMore}
            selectedIds={selectedIds}
            copiedId={copiedId}
            quickDispatchId={quickDispatchId}
            priorityMode={priorityMode}
            onToggleAll={toggleAll}
            onToggleSelect={toggleSelect}
            onOpenDetail={setDetailAsset}
            onCopyTarget={(a) => void handleCopyTarget(a)}
            onQuickDispatch={(a) => void handleQuickDispatch(a)}
            onMarkDone={(id) => void handleTriageBatch([id], "done")}
            onLoadMore={() => void handleLoadMore()}
            onResetPriority={() => selectPriority("all")}
          />

          {/* Docked Bottom Batch Action Bar */}
          {selectedIds.length > 0 && (
            <div className="shrink-0 border-t border-edge bg-elevated px-4 py-2.5 flex items-center justify-between gap-3 flex-wrap shadow-elevation">
              <div className="flex items-center gap-2 text-xs">
                <span className="font-semibold text-ink-primary tabular-nums">
                  已选 {selectedIds.length} 项资产
                </span>
                <button
                  type="button"
                  onClick={() => setSelectedIds([])}
                  className="text-ink-muted hover:text-ink-primary underline"
                >
                  取消选择
                </button>
              </div>

              <div className="flex items-center gap-1.5 flex-wrap">
                <button
                  type="button"
                  onClick={() => setDispatchOpen(true)}
                  className="sg-btn-primary h-7 px-2.5 text-xs"
                >
                  <Play className="w-3 h-3" />
                  <span>派发 Agent</span>
                </button>
                <button
                  type="button"
                  disabled={enrichBusy}
                  onClick={() => void handleEnrich(selectedIds)}
                  className="sg-btn-secondary h-7 px-2.5 text-xs"
                >
                  <Radar className="w-3 h-3" />
                  <span>探测补全</span>
                </button>
                <button
                  type="button"
                  onClick={() => void handleTriageBatch(selectedIds, "processing")}
                  className="sg-btn-secondary h-7 px-2.5 text-xs"
                >
                  标为处理中
                </button>
                <button
                  type="button"
                  onClick={() => void handleTriageBatch(selectedIds, "done")}
                  className="sg-btn-secondary h-7 px-2.5 text-xs"
                >
                  标为已处理
                </button>
                <button
                  type="button"
                  onClick={() => void handleTriageBatch(selectedIds, "ignored")}
                  className="sg-btn-secondary h-7 px-2.5 text-xs"
                >
                  忽略
                </button>
                <button
                  type="button"
                  disabled={reportBusy}
                  onClick={() => void handleGenerateReport()}
                  className="sg-btn-secondary h-7 px-2.5 text-xs"
                >
                  <FileText className="w-3 h-3" />
                  <span>{reportBusy ? "生成中..." : "生成专题报告"}</span>
                </button>
                <button
                  type="button"
                  onClick={() => setConfirmDeleteOpen(true)}
                  className="sg-btn-danger h-7 px-2.5 text-xs"
                >
                  <Trash2 className="w-3 h-3" />
                  <span>删除</span>
                </button>
              </div>
            </div>
          )}
        </div>
      </div>

      {/* Drawers & Modals */}
      <AssetDetailDrawer
        asset={detailAsset}
        onClose={() => setDetailAsset(null)}
        onUpdateAsset={handleUpdateAsset}
        onDispatchSingle={(id) => {
          setSelectedIds([id]);
          setDetailAsset(null);
          setDispatchOpen(true);
        }}
      />

      <AssetDispatchModal
        open={dispatchOpen}
        onClose={() => setDispatchOpen(false)}
        selectedCount={selectedIds.length}
        agents={agents}
        onSubmit={handleBatchDispatchSubmit}
      />

      <AssetImportModal
        open={importOpen}
        onClose={() => setImportOpen(false)}
        onImported={refreshAssetsAndMeta}
        notify={notify}
      />

      <OrgCollectionsDrawer
        open={orgDrawerOpen}
        onClose={() => setOrgDrawerOpen(false)}
        companies={companies}
        collections={collections}
        onRefreshMeta={() => void metaQuery.refetch()}
        onRefreshAssets={refreshAssetsAndMeta}
        notify={notify}
      />

      <ConfirmDialog
        open={confirmDeleteOpen}
        onCancel={() => setConfirmDeleteOpen(false)}
        title={`删除选中的 ${selectedIds.length} 项资产`}
        description="删除后资产记录及关联元数据将从库中永久移除，此操作不可恢复。"
        confirmLabel="确认删除"
        tone="danger"
        onConfirm={() => void handleDeleteSelected()}
      />
    </div>
  );
}
