import { FormEvent, useCallback, useEffect, useMemo, useRef, useState } from "react";
import {
  Building2,
  Check,
  CheckSquare,
  CloudDownload,
  Copy,
  FileText,
  Flame,
  FolderKanban,
  Layers,
  Play,
  Plus,
  RefreshCw,
  Search,
  Sparkles,
  Trash2,
} from "lucide-react";
import { Drawer, Modal } from "../components/Modal";
import { ConfirmDialog } from "../components/ui/ConfirmDialog";
import { SkeletonTable } from "../components/ui/Skeleton";
import { api } from "../lib/api";
import { CATEGORY_LABELS, formatNumber, formatTimeAgo, TRIAGE_LABELS } from "../lib/format";
import {
  assessAssetPriority,
  fetchHighPriorityAssets,
  formatAssetTarget,
  HIGH_PRIORITY_CATEGORIES,
  httpStatusBadgeClass,
  P0_CATEGORIES,
  P1_CATEGORIES,
  PRIORITY_BADGE,
} from "../lib/priority";
import {
  AgentRecord,
  Asset,
  AssetCategorySummary,
  PageId,
  Task,
} from "../types";

const HIGH_CAT_SET = new Set<string>(HIGH_PRIORITY_CATEGORIES);

interface Company {
  id: number;
  name: string;
}

interface Collection {
  id: number;
  name: string;
  source: string;
  asset_count: number;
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
  const [taxonomy, setTaxonomy] = useState<AssetCategorySummary[]>([]);
  const [selectedCat, setSelectedCat] = useState<string>(initialCategory || "all");
  const [priorityMode, setPriorityMode] = useState<"all" | "high" | "p0">(
    initialHighPriority ? "high" : "high"
  );
  const [sortBy, setSortBy] = useState<"priority" | "recent">("priority");
  const [triageFilter, setTriageFilter] = useState<string>("all");
  const [kindFilter, setKindFilter] = useState<string>("all");
  const [collectionFilter, setCollectionFilter] = useState<string>("");
  const [search, setSearch] = useState<string>("");
  const [debouncedSearch, setDebouncedSearch] = useState<string>("");

  const [assets, setAssets] = useState<Asset[]>([]);
  const [hasMore, setHasMore] = useState(false);
  const [loading, setLoading] = useState(false);
  const [loadingMore, setLoadingMore] = useState(false);
  const [selectedIds, setSelectedIds] = useState<number[]>([]);
  const [copiedId, setCopiedId] = useState<number | null>(null);
  const [quickDispatchId, setQuickDispatchId] = useState<number | null>(null);
  const [confirmDeleteOpen, setConfirmDeleteOpen] = useState(false);
  const [confirmDeleteCol, setConfirmDeleteCol] = useState<Collection | null>(null);
  const fetchAbortRef = useRef<AbortController | null>(null);
  const [agents, setAgents] = useState<AgentRecord[]>([]);
  const [collections, setCollections] = useState<Collection[]>([]);
  const [companies, setCompanies] = useState<Company[]>([]);

  // Detail & Modals
  const [detailAsset, setDetailAsset] = useState<Asset | null>(null);
  const [dispatchOpen, setDispatchOpen] = useState(false);
  const [dispatchAgent, setDispatchAgent] = useState("worker");
  const [dispatchGoal, setDispatchGoal] = useState("对选定资产进行深度安全排查与漏洞验证");

  const [importOpen, setImportOpen] = useState(false);
  const [importTab, setImportTab] = useState<"manual" | "fofa" | "shodan" | "scopesentry">("manual");
  const [manualKind, setManualKind] = useState("service");
  const [manualText, setManualText] = useState("");
  const [syncQuery, setSyncQuery] = useState("");
  const [syncColName, setSyncColName] = useState("");
  const [syncBusy, setSyncBusy] = useState(false);

  const [orgDrawerOpen, setOrgDrawerOpen] = useState(false);
  const [newCompanyName, setNewCompanyName] = useState("");
  const [scopeCompanyId, setScopeCompanyId] = useState("");
  const [scopeKind, setScopeKind] = useState("domain");
  const [scopeVal, setScopeVal] = useState("");

  useEffect(() => {
    if (initialCategory) {
      setSelectedCat(initialCategory);
      setPriorityMode("all");
      onClearInitialCategory?.();
    }
  }, [initialCategory, onClearInitialCategory]);

  useEffect(() => {
    if (initialHighPriority) {
      setSelectedCat("all");
      setPriorityMode("high");
      setSortBy("priority");
      onClearInitialHighPriority?.();
    }
  }, [initialHighPriority, onClearInitialHighPriority]);

  const loadMeta = useCallback(async () => {
    try {
      const [taxRes, agRes, colRes, compRes] = await Promise.all([
        api.get<{ categories: AssetCategorySummary[] }>("/assets/taxonomy"),
        api.get<{ items: AgentRecord[] }>("/agents"),
        api.get<{ items: Collection[] }>("/collections"),
        api.get<{ items: Company[] }>("/companies"),
      ]);
      setTaxonomy(taxRes.categories || []);
      setAgents((agRes.items || []).filter((a) => a.enabled));
      setCollections(colRes.items || []);
      setCompanies(compRes.items || []);
    } catch {
      // ignore
    }
  }, []);

  useEffect(() => {
    const t = window.setTimeout(() => setDebouncedSearch(search), 250);
    return () => window.clearTimeout(t);
  }, [search]);

  // Clear stale selection whenever filters or search change
  useEffect(() => {
    setSelectedIds([]);
  }, [selectedCat, priorityMode, triageFilter, kindFilter, collectionFilter, debouncedSearch]);

  const useCrossCategoryHighPriority =
    priorityMode !== "all" &&
    selectedCat === "all" &&
    !collectionFilter &&
    kindFilter === "all" &&
    !debouncedSearch.trim();

  const loadAssets = useCallback(
    async (cursorId?: number) => {
      const PAGE_SIZE = 200;
      const isAppend = typeof cursorId === "number";
      if (!isAppend) {
        fetchAbortRef.current?.abort();
        const ac = new AbortController();
        fetchAbortRef.current = ac;
        setLoading(true);
        try {
          if (useCrossCategoryHighPriority) {
            const scored = await fetchHighPriorityAssets({
              onlyUnprocessed: triageFilter === "unprocessed",
              perCategoryLimit: 45,
              signal: ac.signal,
            });
            if (ac.signal.aborted) return;
            const filtered = scored
              .map((s) => s.asset)
              .filter((a) => {
                if (triageFilter !== "all" && a.triage_status !== triageFilter) return false;
                return true;
              });
            setAssets(filtered);
            setHasMore(false);
          } else {
            const params = new URLSearchParams();
            params.set("limit", String(PAGE_SIZE));
            if (selectedCat !== "all") params.set("category", selectedCat);
            if (triageFilter !== "all") params.set("triage_status", triageFilter);
            if (kindFilter !== "all") params.set("kind", kindFilter);
            if (collectionFilter) params.set("collection_id", collectionFilter);
            if (debouncedSearch.trim()) params.set("q", debouncedSearch.trim());
            const res = await api.get<{ items: Asset[] }>(
              `/assets?${params.toString()}`,
              ac.signal
            );
            if (ac.signal.aborted) return;
            const items = res.items || [];
            setAssets(items);
            setHasMore(items.length >= PAGE_SIZE);
          }
        } catch (err) {
          if (ac.signal.aborted) return;
          notify("error", err instanceof Error ? err.message : "加载资产列表失败");
        } finally {
          if (!ac.signal.aborted) setLoading(false);
        }
      } else {
        setLoadingMore(true);
        try {
          const params = new URLSearchParams();
          params.set("limit", String(PAGE_SIZE));
          params.set("cursor_id", String(cursorId));
          if (selectedCat !== "all") params.set("category", selectedCat);
          if (triageFilter !== "all") params.set("triage_status", triageFilter);
          if (kindFilter !== "all") params.set("kind", kindFilter);
          if (collectionFilter) params.set("collection_id", collectionFilter);
          if (debouncedSearch.trim()) params.set("q", debouncedSearch.trim());
          const res = await api.get<{ items: Asset[] }>(`/assets?${params.toString()}`);
          const nextItems = res.items || [];
          setAssets((prev) => {
            const seen = new Set(prev.map((a) => a.id));
            return [...prev, ...nextItems.filter((a) => !seen.has(a.id))];
          });
          setHasMore(nextItems.length >= PAGE_SIZE);
        } catch (err) {
          notify("error", err instanceof Error ? err.message : "加载更多资产失败");
        } finally {
          setLoadingMore(false);
        }
      }
    },
    [
      useCrossCategoryHighPriority,
      selectedCat,
      triageFilter,
      kindFilter,
      collectionFilter,
      debouncedSearch,
      notify,
    ]
  );

  useEffect(() => {
    loadMeta();
  }, [loadMeta]);

  useEffect(() => {
    void loadAssets();
    return () => {
      fetchAbortRef.current?.abort();
    };
  }, [loadAssets]);

  const toggleSelect = (id: number) => {
    setSelectedIds((prev) =>
      prev.includes(id) ? prev.filter((x) => x !== id) : [...prev, id]
    );
  };

  const scoredAssets = useMemo(() => {
    const scored = assets.map((asset) => ({
      asset,
      priority: assessAssetPriority(asset),
    }));
    const filtered = scored.filter(({ priority }) => {
      if (priorityMode === "p0") return priority.tier === "P0";
      if (priorityMode === "high") return priority.tier === "P0" || priority.tier === "P1";
      return true;
    });
    if (sortBy === "priority") {
      filtered.sort(
        (a, b) =>
          b.priority.score - a.priority.score ||
          (b.asset.last_seen || 0) - (a.asset.last_seen || 0)
      );
    } else {
      filtered.sort((a, b) => (b.asset.last_seen || 0) - (a.asset.last_seen || 0));
    }
    return filtered;
  }, [assets, priorityMode, sortBy]);

  const taxonomySorted = useMemo(() => {
    const weight = (cat: string) =>
      P0_CATEGORIES.has(cat) ? 0 : P1_CATEGORIES.has(cat) ? 1 : 2;
    return [...taxonomy].sort((a, b) => {
      const wa = weight(a.category);
      const wb = weight(b.category);
      if (wa !== wb) return wa - wb;
      return b.unprocessed - a.unprocessed || b.total - a.total;
    });
  }, [taxonomy]);

  const toggleAllVisible = () => {
    if (selectedIds.length === scoredAssets.length && scoredAssets.length > 0) {
      setSelectedIds([]);
    } else {
      setSelectedIds(scoredAssets.map((s) => s.asset.id));
    }
  };

  const handleCopyTarget = async (a: Asset) => {
    const txt = formatAssetTarget(a);
    try {
      await navigator.clipboard.writeText(txt);
      setCopiedId(a.id);
      setTimeout(() => setCopiedId((prev) => (prev === a.id ? null : prev)), 1500);
    } catch {
      notify("error", "复制失败");
    }
  };

  const handleQuickDispatchSingle = async (a: Asset) => {
    setQuickDispatchId(a.id);
    const target = formatAssetTarget(a);
    try {
      const res = await api.post<Task>("/tasks", {
        title: `资产排查 · ${target.slice(0, 48)}`,
        goal: `针对资产 ${target} 进行深度安全排查、权限绕过验证与可利用漏洞复现`,
        asset_ids: [a.id],
        agent_key: "worker",
      });
      notify("success", `已派发任务 #${res.id}（${target}）`);
      onRefreshGlobal();
      onJumpTask?.(res.id);
    } catch (err) {
      notify("error", err instanceof Error ? err.message : "派发任务失败");
    } finally {
      setQuickDispatchId(null);
    }
  };

  const handleBatchTriage = async (opts: {
    category?: string;
    triage_status?: string;
    ids?: number[];
  }): Promise<boolean> => {
    const ids = opts.ids ?? selectedIds;
    if (ids.length === 0) return false;
    try {
      await api.patch("/assets/triage", {
        asset_ids: ids,
        category: opts.category,
        triage_status: opts.triage_status,
      });
      notify("success", `已更新 ${ids.length} 项资产`);
      if (!opts.ids) setSelectedIds([]);
      await Promise.all([loadMeta(), loadAssets()]);
      onRefreshGlobal();
      return true;
    } catch (err) {
      notify("error", err instanceof Error ? err.message : "批量更新失败");
      return false;
    }
  };

  const handleDeleteSelectedConfirmed = async () => {
    if (selectedIds.length === 0) return;
    try {
      await api.del("/assets", { ids: selectedIds });
      notify("success", `已删除 ${selectedIds.length} 项资产`);
      setSelectedIds([]);
      setConfirmDeleteOpen(false);
      await Promise.all([loadMeta(), loadAssets()]);
      onRefreshGlobal();
    } catch (err) {
      notify("error", err instanceof Error ? err.message : "删除失败");
    }
  };

  const handleDispatchSelected = async (e: FormEvent) => {
    e.preventDefault();
    if (selectedIds.length === 0) return;
    try {
      const res = await api.post<{ task: { id: number }; attached_assets: number }>(
        "/assets/dispatch",
        {
          asset_ids: selectedIds,
          goal: dispatchGoal.trim(),
          agent_key: dispatchAgent,
        }
      );
      notify(
        "success",
        `已创建任务 #${res.task.id} 并指派给 ${dispatchAgent}`
      );
      setDispatchOpen(false);
      setSelectedIds([]);
      loadMeta();
      loadAssets();
      onRefreshGlobal();
    } catch (err) {
      notify("error", err instanceof Error ? err.message : "派发失败");
    }
  };

  const handleGeneratePlainReportForSelected = async () => {
    if (selectedIds.length === 0) return;
    try {
      await api.post("/reports/generate", {
        asset_ids: selectedIds,
      });
      notify("success", "人话简报已生成，可在简报区查看");
      onRefreshGlobal();
      onNavigate("reports");
    } catch (err) {
      notify("error", err instanceof Error ? err.message : "生成简报失败");
    }
  };

  const handleReclassify = async () => {
    try {
      const res = await api.post<{ reclassified: number }>("/assets/reclassify", {});
      notify("success", `已重新智能归类 ${res.reclassified} 项未锁定资产`);
      await Promise.all([loadMeta(), loadAssets()]);
    } catch (err) {
      notify("error", err instanceof Error ? err.message : "重分类失败");
    }
  };

  const handleEnrich = async () => {
    try {
      const res = await api.post<{ updated_assets?: number; probed?: number }>("/assets/enrich", {
        asset_ids: selectedIds.length > 0 ? selectedIds : undefined,
        limit: 100,
      });
      notify("success", `已完成 ${res.updated_assets ?? res.probed ?? 0} 项资产探测补全`);
      void loadAssets();
    } catch (err) {
      notify("error", err instanceof Error ? err.message : "补全失败");
    }
  };

  const handleImportSubmit = async (e: FormEvent) => {
    e.preventDefault();
    setSyncBusy(true);
    try {
      if (importTab === "manual") {
        const lines = manualText
          .split(/\r?\n/)
          .map((s) => s.trim())
          .filter(Boolean);
        if (lines.length === 0) {
          notify("error", "请输入至少一行目标");
          setSyncBusy(false);
          return;
        }
        const inputs = lines.map((line) => {
          let host = line;
          let port = 0;
          let proto = "";
          let path = "/";
          if (line.startsWith("http://") || line.startsWith("https://")) {
            try {
              const u = new URL(line);
              host = u.hostname;
              proto = u.protocol.replace(":", "");
              port = u.port ? Number(u.port) : proto === "https" ? 443 : 80;
              path = `${u.pathname || "/"}${u.search || ""}`;
            } catch {
              // ignore
            }
          }
          return {
            kind: manualKind,
            host,
            ip: manualKind === "ip" ? host : "",
            port,
            proto_or_method: proto,
            path,
          };
        });
        const res = await api.post<{ inserted: number; updated: number }>(
          "/assets/batch",
          { assets: inputs, link_parents: true }
        );
        notify("success", `导入完成：新增 ${res.inserted}，更新 ${res.updated}`);
      } else if (importTab === "fofa") {
        await api.post("/sync/fofa/sync", {
          query: syncQuery,
          collection_name: syncColName || `fofa-${Date.now()}`,
          max_results: 200,
        });
        notify("success", "FOFA 资产同步完成");
      } else if (importTab === "shodan") {
        await api.post("/sync/shodan/sync", {
          query: syncQuery,
          collection_name: syncColName || `shodan-${Date.now()}`,
          max_results: 100,
        });
        notify("success", "Shodan 资产同步完成");
      } else {
        await api.post("/sync/scopesentry/sync", {
          project_id: syncQuery,
          collection_name: syncColName || `ss-${Date.now()}`,
        });
        notify("success", "ScopeSentry 资产同步完成");
      }
      setImportOpen(false);
      setManualText("");
      await Promise.all([loadMeta(), loadAssets()]);
      onRefreshGlobal();
    } catch (err) {
      notify("error", err instanceof Error ? err.message : "导入/同步失败");
    } finally {
      setSyncBusy(false);
    }
  };

  const totalAll = taxonomy.reduce((acc, c) => acc + c.total, 0);
  const totalUnprocessed = taxonomy.reduce((acc, c) => acc + c.unprocessed, 0);
  const highPriorityUnprocessed = taxonomy
    .filter((c) => HIGH_CAT_SET.has(c.category))
    .reduce((acc, c) => acc + c.unprocessed, 0);

  return (
    <div className="space-y-4 min-w-0">
      {/* Compact Header & Priority Focus Switcher */}
      <div className="flex flex-wrap items-end justify-between gap-3">
        <div>
          <div className="sg-kicker">ATTACK SURFACE INVENTORY</div>
          <h1 className="text-[20px] sm:text-[22px] font-semibold tracking-[-0.02em] text-slate-900 dark:text-[#F3F1EC] mt-0.5">
            资产测绘与高优目标
          </h1>
        </div>
        <div className="flex flex-wrap items-center gap-2 shrink-0">
          <button
            type="button"
            onClick={() => setOrgDrawerOpen(true)}
            className="sg-btn-secondary text-xs py-1.5 px-3"
          >
            <Building2 className="w-3.5 h-3.5" />
            <span>企业范围与合集</span>
          </button>
          <button
            type="button"
            onClick={handleEnrich}
            className="sg-btn-secondary text-xs py-1.5 px-3"
          >
            <RefreshCw className="w-3.5 h-3.5" />
            <span>探测补全</span>
          </button>
          <button
            type="button"
            onClick={() => setImportOpen(true)}
            className="sg-btn-primary text-xs py-1.5 px-3.5"
          >
            <Plus className="w-3.5 h-3.5" />
            <span>录入 / 同步</span>
          </button>
        </div>
      </div>

      <div className="grid grid-cols-1 lg:grid-cols-12 gap-5 items-start">
        {/* Left: Slim Priority-Ordered Attack Surface Rail */}
        <aside className="lg:col-span-3 sg-card p-3 space-y-1">
          <div className="px-2 py-1.5 flex items-center justify-between">
            <span className="sg-kicker flex items-center gap-1.5">
              <Layers className="w-3.5 h-3.5" />
              攻击面视图
            </span>
            <button
              type="button"
              onClick={handleReclassify}
              className="text-[11px] text-slate-500 hover:text-slate-900 dark:hover:text-slate-100 hover:underline"
              title="根据最新规则重新归类未锁定资产"
            >
              重算分类
            </button>
          </div>

          {/* High Priority Focus Shortcut */}
          <button
            type="button"
            onClick={() => {
              setSelectedCat("all");
              setPriorityMode("high");
              setSortBy("priority");
            }}
            className={`w-full px-2.5 py-2 rounded-lg text-left flex items-center justify-between text-xs transition-colors ${
              selectedCat === "all" && priorityMode !== "all"
                ? "bg-rose-500/12 text-rose-700 dark:text-rose-300 border border-rose-500/30 font-semibold"
                : "text-slate-700 dark:text-slate-300 hover:bg-[var(--bg-subtle)] border border-transparent"
            }`}
          >
            <span className="inline-flex items-center gap-1.5 truncate">
              <Flame className="w-3.5 h-3.5 text-rose-500 shrink-0" />
              <span>高优聚焦 (P0/P1)</span>
            </span>
            <span className="tabular-nums font-mono text-[11px]">
              {formatNumber(highPriorityUnprocessed)}
            </span>
          </button>

          <button
            type="button"
            onClick={() => {
              setSelectedCat("all");
              setPriorityMode("all");
            }}
            className={`w-full px-2.5 py-2 rounded-lg text-left flex items-center justify-between text-xs transition-colors ${
              selectedCat === "all" && priorityMode === "all"
                ? "bg-[var(--bg-subtle)] text-slate-900 dark:text-[#F3F1EC] font-semibold"
                : "text-slate-600 dark:text-slate-400 hover:bg-[var(--bg-subtle)]/70"
            }`}
          >
            <span>全部资产</span>
            <span className="tabular-nums font-mono text-[11px]">
              {formatNumber(totalAll)}
              {totalUnprocessed > 0 && (
                <span className="ml-1 text-[10px] text-amber-600 dark:text-amber-400">
                  待{formatNumber(totalUnprocessed)}
                </span>
              )}
            </span>
          </button>

          <div className="pt-2 mt-1 border-t border-[var(--border-hairline)] space-y-0.5">
            {taxonomySorted.map((cat) => {
              const active = selectedCat === cat.category;
              const isP0 = P0_CATEGORIES.has(cat.category);
              const isP1 = P1_CATEGORIES.has(cat.category);
              const donePct = cat.total > 0 ? Math.round((cat.done / cat.total) * 100) : 0;
              return (
                <button
                  key={cat.category}
                  type="button"
                  onClick={() => {
                    setSelectedCat(cat.category);
                    setPriorityMode("all");
                  }}
                  title={cat.description}
                  className={`w-full px-2.5 py-2 rounded-lg text-left transition-colors space-y-1 ${
                    active
                      ? "bg-[var(--bg-subtle)] text-slate-900 dark:text-[#F3F1EC] font-semibold"
                      : "text-slate-600 dark:text-slate-400 hover:bg-[var(--bg-subtle)]/70"
                  }`}
                >
                  <div className="flex items-center justify-between gap-2 text-xs">
                    <span className="inline-flex items-center gap-1.5 min-w-0 truncate">
                      <span
                        className={`w-1.5 h-1.5 rounded-full shrink-0 ${
                          isP0
                            ? "bg-rose-500"
                            : isP1
                            ? "bg-orange-500"
                            : "bg-slate-400"
                        }`}
                      />
                      <span className="truncate">{cat.label}</span>
                    </span>
                    <span className="shrink-0 tabular-nums font-mono text-[11px]">
                      {formatNumber(cat.total)}
                      {cat.unprocessed > 0 && (
                        <span className="ml-1 text-[10px] text-amber-600 dark:text-amber-400">
                          ({cat.unprocessed})
                        </span>
                      )}
                    </span>
                  </div>
                  <div className="h-[2px] rounded-full bg-[var(--bg-hover)] overflow-hidden">
                    <div
                      className="h-full bg-[#141413] dark:bg-[#F3F1EC]"
                      style={{ width: `${donePct}%` }}
                    />
                  </div>
                </button>
              );
            })}
          </div>
        </aside>

        {/* Right: Priority Filter Bar + Precision Table */}
        <div className="lg:col-span-9 space-y-3 min-w-0">
          {/* Priority Segmented Bar + Search & Filters */}
          <div className="sg-card p-3 space-y-2.5">
            <div className="flex flex-wrap items-center justify-between gap-2">
              <div className="inline-flex items-center gap-1 p-0.5 rounded-lg bg-[var(--bg-subtle)]">
                {(
                  [
                    { id: "high", label: "高优 P0/P1" },
                    { id: "p0", label: "仅 P0 关键暴露" },
                    { id: "all", label: "全部优先级" },
                  ] as const
                ).map((m) => (
                  <button
                    key={m.id}
                    type="button"
                    onClick={() => setPriorityMode(m.id)}
                    className={`px-2.5 py-1 rounded-md text-xs font-medium transition-colors ${
                      priorityMode === m.id
                        ? "bg-[var(--bg-surface)] text-slate-900 dark:text-[#F3F1EC] shadow-sm"
                        : "text-slate-500 dark:text-slate-400 hover:text-slate-900 dark:hover:text-slate-200"
                    }`}
                  >
                    {m.label}
                  </button>
                ))}
              </div>

              <div className="flex items-center gap-2 text-xs">
                <span className="text-[11px] text-slate-400 tabular-nums">
                  显示 {scoredAssets.length} 项
                </span>
                <select
                  aria-label="排序方式"
                  className="sg-input w-auto py-1 text-xs"
                  value={sortBy}
                  onChange={(e) => setSortBy(e.target.value as "priority" | "recent")}
                >
                  <option value="priority">按风险优先级排序</option>
                  <option value="recent">按最近发现排序</option>
                </select>
              </div>
            </div>

            <div className="flex flex-wrap items-center gap-2">
              <div className="relative flex-1 min-w-[200px]">
                <Search className="w-3.5 h-3.5 text-slate-400 absolute left-3 top-1/2 -translate-y-1/2 pointer-events-none" />
                <input
                  className="sg-input pl-8 text-xs"
                  placeholder="搜索主机、IP、端口路径、标题或技术指纹..."
                  value={search}
                  onChange={(e) => setSearch(e.target.value)}
                />
              </div>
              <select
                className="sg-input w-auto text-xs"
                value={triageFilter}
                onChange={(e) => setTriageFilter(e.target.value)}
              >
                <option value="all">全部处置状态</option>
                <option value="unprocessed">待处理</option>
                <option value="processing">处理中</option>
                <option value="done">已处理</option>
                <option value="ignored">已忽略</option>
              </select>
              <select
                className="sg-input w-auto text-xs"
                value={kindFilter}
                onChange={(e) => setKindFilter(e.target.value)}
              >
                <option value="all">全部类型</option>
                <option value="service">服务/站点</option>
                <option value="endpoint">API/端点</option>
                <option value="subdomain">子域名</option>
                <option value="root_domain">主域名</option>
                <option value="ip">IP</option>
                <option value="app">App/终端</option>
              </select>
              {collections.length > 0 && (
                <select
                  className="sg-input w-auto text-xs max-w-[150px]"
                  value={collectionFilter}
                  onChange={(e) => setCollectionFilter(e.target.value)}
                >
                  <option value="">全部合集</option>
                  {collections.map((c) => (
                    <option key={c.id} value={c.id}>
                      {c.name}
                    </option>
                  ))}
                </select>
              )}
            </div>
          </div>

          {/* Batch Selection Action Bar */}
          {selectedIds.length > 0 && (
            <div className="sg-card-elevated px-3.5 py-2.5 flex flex-wrap items-center justify-between gap-2">
              <div className="text-xs font-semibold flex items-center gap-2">
                <CheckSquare className="w-4 h-4" />
                <span>已选 {selectedIds.length} 项资产</span>
              </div>
              <div className="flex flex-wrap items-center gap-1.5">
                <button
                  type="button"
                  onClick={() => setDispatchOpen(true)}
                  className="sg-btn-primary text-xs py-1 px-2.5"
                >
                  <Play className="w-3 h-3" />
                  <span>派发排查</span>
                </button>
                <button
                  type="button"
                  onClick={handleGeneratePlainReportForSelected}
                  className="sg-btn-secondary text-xs py-1 px-2.5"
                >
                  <FileText className="w-3 h-3" />
                  <span>生成战果简报</span>
                </button>
                <select
                  className="sg-input w-auto py-1 text-xs"
                  value=""
                  onChange={(e) => {
                    if (e.target.value) {
                      void handleBatchTriage({ category: e.target.value });
                    }
                  }}
                >
                  <option value="">调整分类...</option>
                  {Object.entries(CATEGORY_LABELS).map(([k, lbl]) => (
                    <option key={k} value={k}>
                      归入 {lbl}
                    </option>
                  ))}
                </select>
                <button
                  type="button"
                  onClick={() => void handleBatchTriage({ triage_status: "done" })}
                  className="sg-btn-secondary text-xs py-1 px-2.5"
                >
                  标为已处理
                </button>
                <button
                  type="button"
                  onClick={() => void handleBatchTriage({ triage_status: "ignored" })}
                  className="sg-btn-secondary text-xs py-1 px-2.5"
                >
                  忽略
                </button>
                <button
                  type="button"
                  onClick={() => setConfirmDeleteOpen(true)}
                  className="sg-btn-danger text-xs py-1 px-2"
                  title="删除选中资产"
                >
                  <Trash2 className="w-3.5 h-3.5" />
                </button>
              </div>
            </div>
          )}

          {/* Asset Table */}
          <div className="sg-card overflow-hidden">
            {loading && assets.length === 0 ? (
              <SkeletonTable rows={8} cols={6} />
            ) : (
              <div className="overflow-x-auto">
                <table className="w-full text-left text-xs">
                  <thead className="bg-[var(--bg-subtle)]/70 border-b border-[var(--border-hairline)] text-[11px] font-semibold uppercase tracking-[0.04em] text-slate-500 dark:text-slate-400">
                    <tr>
                      <th className="px-3 py-2.5 w-9">
                        <input
                          type="checkbox"
                          checked={
                            scoredAssets.length > 0 &&
                            selectedIds.length === scoredAssets.length
                          }
                          onChange={toggleAllVisible}
                        />
                      </th>
                      <th className="px-2.5 py-2.5 w-16">优先级</th>
                      <th className="px-3 py-2.5">目标与命中依据</th>
                      <th className="px-3 py-2.5 hidden md:table-cell">分类 / 指纹</th>
                      <th className="px-2.5 py-2.5 w-20">状态码</th>
                      <th className="px-2.5 py-2.5 w-20">处置</th>
                      <th className="px-3 py-2.5 text-right w-32">操作</th>
                    </tr>
                  </thead>
                  <tbody className="divide-y divide-[var(--border-hairline)]">
                    {!loading && scoredAssets.length === 0 && (
                      <tr>
                        <td colSpan={7} className="p-10 text-center text-slate-400">
                          当前筛选条件下暂无资产。
                          {priorityMode !== "all" && (
                            <button
                              type="button"
                              onClick={() => setPriorityMode("all")}
                              className="ml-2 text-slate-700 dark:text-slate-200 underline"
                            >
                              切换查看全部优先级
                            </button>
                          )}
                        </td>
                      </tr>
                    )}
                    {scoredAssets.map(({ asset: a, priority }) => {
                      const tri = TRIAGE_LABELS[a.triage_status] || TRIAGE_LABELS.unprocessed;
                      const pMeta = PRIORITY_BADGE[priority.tier];
                      const targetLabel = formatAssetTarget(a);
                      return (
                        <tr
                          key={a.id}
                          className="group hover:bg-[var(--bg-subtle)]/65 transition-colors"
                        >
                          <td className="px-3 py-2.5">
                            <input
                              type="checkbox"
                              checked={selectedIds.includes(a.id)}
                              onChange={() => toggleSelect(a.id)}
                            />
                          </td>
                          <td className="px-2.5 py-2.5 whitespace-nowrap">
                            <span
                              className={`inline-flex items-center gap-1 px-1.5 py-0.5 rounded border font-mono text-[10.5px] font-semibold ${pMeta.cls}`}
                              title={`评分 ${priority.score} · ${priority.reasons.join(" / ")}`}
                            >
                              <span className={`w-1.5 h-1.5 rounded-full ${pMeta.dot}`} />
                              {pMeta.short}
                            </span>
                          </td>
                          <td className="px-3 py-2.5 max-w-[300px]">
                            <div className="flex items-center gap-1.5 min-w-0">
                              <button
                                type="button"
                                onClick={() => setDetailAsset(a)}
                                className="font-mono text-[12.5px] font-medium text-slate-900 dark:text-[#F3F1EC] hover:underline truncate text-left"
                                title={targetLabel}
                              >
                                {targetLabel}
                              </button>
                              {(a.live_findings_count ?? 0) > 0 && (
                                <span className="shrink-0 px-1.5 py-0.2 rounded text-[10px] font-mono font-semibold bg-emerald-500/15 text-emerald-700 dark:text-emerald-300 border border-emerald-500/30">
                                  LIVE {a.verified_tier || ""} ×{a.live_findings_count}
                                </span>
                              )}
                              {(a.live_findings_count ?? 0) === 0 && (a.dead_findings_count ?? 0) > 0 && (
                                <span className="shrink-0 px-1.5 py-0.2 rounded text-[10px] font-mono bg-slate-500/10 text-slate-500 dark:text-slate-400 border border-slate-500/20">
                                  已过滤死链 ×{a.dead_findings_count}
                                </span>
                              )}
                            </div>
                            <div className="text-[11px] text-slate-400 flex items-center gap-1.5 mt-0.5 truncate">
                              {priority.reasons.length > 0 && (
                                <span className="text-slate-600 dark:text-slate-300 font-medium truncate">
                                  {priority.reasons.join(" · ")}
                                </span>
                              )}
                              {a.title && (
                                <>
                                  {priority.reasons.length > 0 && <span>·</span>}
                                  <span className="truncate">{a.title}</span>
                                </>
                              )}
                              {!priority.reasons.length && !a.title && (
                                <span>
                                  {a.kind}
                                  {a.proto_or_method ? ` · ${a.proto_or_method}` : ""}
                                </span>
                              )}
                            </div>
                          </td>
                          <td className="px-3 py-2.5 hidden md:table-cell max-w-[200px]">
                            <div className="text-[11.5px] text-slate-700 dark:text-slate-300 truncate">
                              {CATEGORY_LABELS[a.category] || a.category}
                            </div>
                            {a.props?.technologies && a.props.technologies.length > 0 && (
                              <div className="flex flex-wrap gap-1 mt-1">
                                {a.props.technologies.slice(0, 2).map((t) => (
                                  <span
                                    key={t}
                                    className="text-[10px] font-mono px-1.5 py-0.2 rounded bg-[var(--bg-subtle)] text-slate-600 dark:text-slate-300"
                                  >
                                    {t}
                                  </span>
                                ))}
                              </div>
                            )}
                          </td>
                          <td className="px-2.5 py-2.5 whitespace-nowrap">
                            {a.status_code > 0 ? (
                              <span
                                className={`px-1.5 py-0.5 rounded border font-mono text-[10.5px] tabular-nums ${httpStatusBadgeClass(
                                  a.status_code
                                )}`}
                              >
                                {a.status_code}
                              </span>
                            ) : (
                              <span className="text-slate-400 font-mono">—</span>
                            )}
                          </td>
                          <td className="px-2.5 py-2.5 whitespace-nowrap">
                            <span
                              className={`px-1.5 py-0.5 rounded-md border text-[10.5px] ${tri.tone}`}
                            >
                              {tri.label}
                            </span>
                          </td>
                          <td className="px-3 py-2.5 whitespace-nowrap text-right">
                            <div className="inline-flex items-center gap-1 justify-end">
                              <span className="text-[11px] font-mono text-slate-400 tabular-nums group-hover:hidden">
                                {formatTimeAgo(a.last_seen)}
                              </span>
                              <div className="hidden group-hover:inline-flex items-center gap-1">
                                <button
                                  type="button"
                                  onClick={() => void handleCopyTarget(a)}
                                  className="p-1 rounded border border-[var(--border-hairline)] bg-[var(--bg-surface)] text-slate-500 hover:text-slate-900 dark:hover:text-slate-100"
                                  title="复制目标"
                                >
                                  {copiedId === a.id ? (
                                    <Check className="w-3 h-3 text-emerald-500" />
                                  ) : (
                                    <Copy className="w-3 h-3" />
                                  )}
                                </button>
                                <button
                                  type="button"
                                  disabled={quickDispatchId === a.id}
                                  onClick={() => void handleQuickDispatchSingle(a)}
                                  className="inline-flex items-center gap-1 px-2 py-0.5 rounded border border-[var(--border-strong)] bg-[var(--bg-surface)] hover:bg-[#141413] hover:text-[#FAF8F4] dark:hover:bg-[#F3F1EC] dark:hover:text-[#11100F] text-[11px] font-medium transition-colors"
                                  title="针对该资产一键派发排查任务"
                                >
                                  <Play className="w-3 h-3" />
                                  <span>{quickDispatchId === a.id ? "..." : "排查"}</span>
                                </button>
                                {a.triage_status !== "done" && (
                                  <button
                                    type="button"
                                    onClick={() =>
                                      void handleBatchTriage({
                                        ids: [a.id],
                                        triage_status: "done",
                                      })
                                    }
                                    className="p-1 rounded border border-[var(--border-hairline)] bg-[var(--bg-surface)] text-emerald-600 dark:text-emerald-400 hover:bg-emerald-500/10"
                                    title="标记已处理"
                                  >
                                    <Check className="w-3 h-3" />
                                  </button>
                                )}
                              </div>
                            </div>
                          </td>
                        </tr>
                      );
                    })}
                  </tbody>
                </table>
              </div>
            )}
            {hasMore && assets.length > 0 && (
              <div className="p-3 border-t border-[var(--border-hairline)] flex justify-center">
                <button
                  type="button"
                  disabled={loadingMore}
                  onClick={() => void loadAssets(assets[assets.length - 1].id)}
                  className="sg-btn-secondary text-xs px-4 py-1.5"
                >
                  {loadingMore ? "加载中..." : "加载更多资产"}
                </button>
              </div>
            )}
          </div>
        </div>
      </div>

      {/* Asset Detail Drawer */}
      <Drawer
        open={!!detailAsset}
        onClose={() => setDetailAsset(null)}
        title={detailAsset ? detailAsset.host || detailAsset.ip || `#${detailAsset.id}` : ""}
        subtitle={
          detailAsset
            ? `${CATEGORY_LABELS[detailAsset.category] || detailAsset.category} · ${detailAsset.kind}`
            : ""
        }
      >
        {detailAsset && (
          <div className="space-y-4 text-xs">
            <div className="grid grid-cols-2 gap-3 sg-card-elevated p-3.5">
              <div>
                <div className="text-slate-400">IP 地址</div>
                <div className="font-mono mt-0.5">{detailAsset.ip || "—"}</div>
              </div>
              <div>
                <div className="text-slate-400">端口 / 协议</div>
                <div className="font-mono mt-0.5">
                  {detailAsset.port || "—"} / {detailAsset.proto_or_method || "—"}
                </div>
              </div>
              <div>
                <div className="text-slate-400">路径</div>
                <div className="font-mono mt-0.5 break-all">{detailAsset.path || "/"}</div>
              </div>
              <div>
                <div className="text-slate-400">HTTP 状态码</div>
                <div className="font-mono mt-0.5">{detailAsset.status_code || "—"}</div>
              </div>
            </div>

            <div className="grid grid-cols-1 sm:grid-cols-2 gap-3">
              <div>
                <label className="block text-slate-500 mb-1">修改专业分类（自动锁定）</label>
                <select
                  className="sg-input text-xs"
                  value={detailAsset.category}
                  onChange={async (e) => {
                    const cat = e.target.value;
                    const ok = await handleBatchTriage({ ids: [detailAsset.id], category: cat });
                    if (ok) {
                      setDetailAsset({ ...detailAsset, category: cat, category_locked: true });
                    }
                  }}
                >
                  {Object.entries(CATEGORY_LABELS).map(([k, lbl]) => (
                    <option key={k} value={k}>
                      {lbl}
                    </option>
                  ))}
                </select>
              </div>
              <div>
                <label className="block text-slate-500 mb-1">处置状态</label>
                <select
                  className="sg-input text-xs"
                  value={detailAsset.triage_status}
                  onChange={async (e) => {
                    const st = e.target.value;
                    const ok = await handleBatchTriage({ ids: [detailAsset.id], triage_status: st });
                    if (ok) {
                      setDetailAsset({ ...detailAsset, triage_status: st });
                    }
                  }}
                >
                  <option value="unprocessed">待处理</option>
                  <option value="processing">处理中</option>
                  <option value="done">已处理</option>
                  <option value="ignored">已忽略</option>
                </select>
              </div>
            </div>

            <div>
              <div className="text-slate-500 mb-1">完整属性 JSON</div>
              <pre className="p-3 rounded-xl bg-slate-950 text-slate-200 font-mono text-[11px] overflow-x-auto">
                {JSON.stringify(detailAsset.props, null, 2)}
              </pre>
            </div>

            <div className="flex gap-2">
              <button
                onClick={() => {
                  setSelectedIds([detailAsset.id]);
                  setDetailAsset(null);
                  setDispatchOpen(true);
                }}
                className="sg-btn-primary text-xs"
              >
                <Play className="w-3.5 h-3.5" />
                <span>派发 Agent 处理此资产</span>
              </button>
            </div>
          </div>
        )}
      </Drawer>

      {/* Dispatch Modal */}
      <Modal
        open={dispatchOpen}
        onClose={() => setDispatchOpen(false)}
        title={`派发 ${selectedIds.length} 项资产给 Agent`}
      >
        <form onSubmit={handleDispatchSelected} className="space-y-3">
          <div>
            <label className="block text-xs text-slate-500 mb-1">选择执行 Agent</label>
            <select
              className="sg-input text-xs"
              value={dispatchAgent}
              onChange={(e) => setDispatchAgent(e.target.value)}
            >
              {agents.map((a) => (
                <option key={a.key} value={a.key}>
                  {a.name} ({a.role})
                </option>
              ))}
            </select>
          </div>
          <div>
            <label className="block text-xs text-slate-500 mb-1">任务指令</label>
            <textarea
              rows={3}
              className="sg-input text-xs"
              value={dispatchGoal}
              onChange={(e) => setDispatchGoal(e.target.value)}
              required
            />
          </div>
          <div className="flex justify-end gap-2">
            <button
              type="button"
              onClick={() => setDispatchOpen(false)}
              className="sg-btn-secondary"
            >
              取消
            </button>
            <button type="submit" className="sg-btn-primary">
              <Sparkles className="w-3.5 h-3.5" />
              <span>立即派发</span>
            </button>
          </div>
        </form>
      </Modal>

      {/* Import / Sync Modal */}
      <Modal
        open={importOpen}
        onClose={() => setImportOpen(false)}
        title="录入或从外部平台同步资产"
        subtitle="入库后系统将自动按 8 大专业分类完成归类"
      >
        <div className="space-y-4">
          <div className="flex flex-wrap gap-1.5">
            {[
              { id: "manual", label: "批量粘贴目标" },
              { id: "fofa", label: "FOFA 同步" },
              { id: "shodan", label: "Shodan 同步" },
              { id: "scopesentry", label: "ScopeSentry 同步" },
            ].map((t) => (
              <button
                key={t.id}
                type="button"
                onClick={() => setImportTab(t.id as typeof importTab)}
                className={`px-3 py-1.5 rounded-lg text-xs border ${
                  importTab === t.id
                    ? "bg-[#1A1917] text-[#FAF8F4] border-[#1A1917] dark:bg-[#F3EFE6] dark:text-[#141311] dark:border-[#F3EFE6]"
                    : "border-slate-200 dark:border-slate-700 text-slate-500"
                }`}
              >
                {t.label}
              </button>
            ))}
          </div>

          <form onSubmit={handleImportSubmit} className="space-y-3">
            {importTab === "manual" ? (
              <>
                <div>
                  <label className="block text-xs text-slate-500 mb-1">默认底层类型</label>
                  <select
                    className="sg-input text-xs"
                    value={manualKind}
                    onChange={(e) => setManualKind(e.target.value)}
                  >
                    <option value="service">服务 / Web 站点 (URL/Host)</option>
                    <option value="root_domain">主域名</option>
                    <option value="subdomain">子域名</option>
                    <option value="ip">IP 地址</option>
                    <option value="endpoint">API 端点</option>
                  </select>
                </div>
                <div>
                  <label className="block text-xs text-slate-500 mb-1">
                    每行一条目标（支持 URL / 域名 / IP）
                  </label>
                  <textarea
                    rows={6}
                    className="sg-input font-mono text-xs"
                    placeholder={"https://api.example.com\n10.0.0.15\nportal.example.com"}
                    value={manualText}
                    onChange={(e) => setManualText(e.target.value)}
                  />
                </div>
              </>
            ) : (
              <>
                <div>
                  <label className="block text-xs text-slate-500 mb-1">
                    {importTab === "scopesentry" ? "ScopeSentry 项目 ID" : "搜索语法 Query"}
                  </label>
                  <input
                    className="sg-input font-mono text-xs"
                    placeholder={
                      importTab === "fofa"
                        ? 'domain="example.com"'
                        : importTab === "shodan"
                        ? "hostname:example.com"
                        : "project_id"
                    }
                    value={syncQuery}
                    onChange={(e) => setSyncQuery(e.target.value)}
                    required
                  />
                </div>
                <div>
                  <label className="block text-xs text-slate-500 mb-1">目标合集名称</label>
                  <input
                    className="sg-input text-xs"
                    placeholder="如：example-prod-2026"
                    value={syncColName}
                    onChange={(e) => setSyncColName(e.target.value)}
                  />
                </div>
              </>
            )}

            <div className="flex justify-end gap-2">
              <button
                type="button"
                onClick={() => setImportOpen(false)}
                className="sg-btn-secondary"
              >
                取消
              </button>
              <button type="submit" disabled={syncBusy} className="sg-btn-primary">
                <CloudDownload className="w-3.5 h-3.5" />
                <span>{syncBusy ? "执行中..." : "立即导入"}</span>
              </button>
            </div>
          </form>
        </div>
      </Modal>

      {/* Companies & Collections Drawer */}
      <Drawer
        open={orgDrawerOpen}
        onClose={() => setOrgDrawerOpen(false)}
        title="企业归属与资产合集"
        subtitle="配置企业范围自动归属规则与管理合集"
      >
        <div className="space-y-6 text-xs">
          <div className="space-y-2">
            <h4 className="font-semibold flex items-center gap-1.5">
              <Building2 className="w-4 h-4 text-slate-700 dark:text-slate-200" />
              <span>企业列表 ({companies.length})</span>
            </h4>
            <div className="flex gap-2">
              <input
                className="sg-input text-xs flex-1"
                placeholder="新增企业名称"
                value={newCompanyName}
                onChange={(e) => setNewCompanyName(e.target.value)}
              />
              <button
                onClick={async () => {
                  if (!newCompanyName.trim()) return;
                  try {
                    await api.post("/companies", { name: newCompanyName.trim() });
                    setNewCompanyName("");
                    notify("success", "已添加企业");
                    loadMeta();
                  } catch (err) {
                    notify("error", err instanceof Error ? err.message : "添加企业失败");
                  }
                }}
                className="sg-btn-primary text-xs"
              >
                添加
              </button>
            </div>
            <div className="flex flex-wrap gap-1.5 pt-1">
              {companies.map((c) => (
                <span
                  key={c.id}
                  className="px-2.5 py-1 rounded-lg bg-slate-100 dark:bg-slate-800 border border-slate-200 dark:border-slate-700"
                >
                  #{c.id} {c.name}
                </span>
              ))}
            </div>
          </div>

          {companies.length > 0 && (
            <div className="space-y-2 pt-3 border-t border-slate-200 dark:border-slate-800">
              <div className="font-semibold">添加企业归属范围</div>
              <div className="grid grid-cols-1 sm:grid-cols-3 gap-2">
                <select
                  className="sg-input text-xs"
                  value={scopeCompanyId}
                  onChange={(e) => setScopeCompanyId(e.target.value)}
                >
                  <option value="">选择企业</option>
                  {companies.map((c) => (
                    <option key={c.id} value={c.id}>
                      {c.name}
                    </option>
                  ))}
                </select>
                <select
                  className="sg-input text-xs"
                  value={scopeKind}
                  onChange={(e) => setScopeKind(e.target.value)}
                >
                  <option value="domain">域名</option>
                  <option value="cidr">CIDR</option>
                  <option value="ip">IP</option>
                  <option value="icp">ICP 备案</option>
                  <option value="keyword">关键词</option>
                </select>
                <input
                  className="sg-input text-xs"
                  placeholder="规则值"
                  value={scopeVal}
                  onChange={(e) => setScopeVal(e.target.value)}
                />
              </div>
              <button
                onClick={async () => {
                  if (!scopeCompanyId || !scopeVal.trim()) return;
                  try {
                    await api.post(`/companies/${scopeCompanyId}/scope`, {
                      kind: scopeKind,
                      value: scopeVal.trim(),
                    });
                    await api.post("/companies/reattribute", {});
                    setScopeVal("");
                    notify("success", "已添加范围并重算资产归属");
                    void loadAssets();
                  } catch (err) {
                    notify("error", err instanceof Error ? err.message : "绑定范围失败");
                  }
                }}
                className="sg-btn-secondary text-xs"
              >
                绑定并重算归属
              </button>
            </div>
          )}

          <div className="space-y-2 pt-3 border-t border-slate-200 dark:border-slate-800">
            <h4 className="font-semibold flex items-center gap-1.5">
              <FolderKanban className="w-4 h-4 text-slate-700 dark:text-slate-200" />
              <span>资产合集 ({collections.length})</span>
            </h4>
            <div className="space-y-1.5">
              {collections.map((c) => (
                <div
                  key={c.id}
                  className="flex items-center justify-between p-2.5 rounded-lg border border-slate-200 dark:border-slate-800"
                >
                  <div>
                    <div className="font-medium">{c.name}</div>
                    <div className="text-[11px] text-slate-400">
                      来源 {c.source} · {c.asset_count} 项资产
                    </div>
                  </div>
                  <button
                    type="button"
                    onClick={() => setConfirmDeleteCol(c)}
                    className="sg-btn-danger text-xs py-1 px-2"
                  >
                    <Trash2 className="w-3 h-3" />
                  </button>
                </div>
              ))}
            </div>
          </div>
        </div>
      </Drawer>

      <ConfirmDialog
        open={confirmDeleteOpen}
        title="确认删除选中资产"
        description={`即将永久删除选中的 ${selectedIds.length} 项资产及其关联记录，此操作不可撤销。`}
        confirmLabel="永久删除"
        onConfirm={() => void handleDeleteSelectedConfirmed()}
        onCancel={() => setConfirmDeleteOpen(false)}
      />

      <ConfirmDialog
        open={!!confirmDeleteCol}
        title="确认删除资产合集"
        description={
          confirmDeleteCol
            ? `确认删除资产合集「${confirmDeleteCol.name}」？合集内的资产本身不会被删除。`
            : ""
        }
        confirmLabel="确认删除"
        onConfirm={async () => {
          if (!confirmDeleteCol) return;
          const target = confirmDeleteCol;
          setConfirmDeleteCol(null);
          try {
            await api.del(`/collections/${target.id}`);
            notify("success", `已删除合集「${target.name}」`);
            void loadMeta();
          } catch (err) {
            notify("error", err instanceof Error ? err.message : "删除合集失败");
          }
        }}
        onCancel={() => setConfirmDeleteCol(null)}
      />
    </div>
  );
}
