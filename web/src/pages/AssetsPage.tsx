import { FormEvent, useCallback, useEffect, useRef, useState } from "react";
import {
  Building2,
  CheckSquare,
  CloudDownload,
  FileText,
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
import { api } from "../lib/api";
import { CATEGORY_LABELS, formatTimeAgo, TRIAGE_LABELS } from "../lib/format";
import {
  AgentRecord,
  Asset,
  AssetCategorySummary,
  PageId,
} from "../types";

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
  onClearInitialCategory,
  onNavigate,
  onRefreshGlobal,
  notify,
}: {
  initialCategory?: string | null;
  onClearInitialCategory?: () => void;
  onNavigate: (p: PageId) => void;
  onRefreshGlobal: () => void;
  notify: (kind: "success" | "error" | "info", msg: string) => void;
}) {
  const [taxonomy, setTaxonomy] = useState<AssetCategorySummary[]>([]);
  const [selectedCat, setSelectedCat] = useState<string>(initialCategory || "all");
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
      onClearInitialCategory?.();
    }
  }, [initialCategory, onClearInitialCategory]);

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
  }, [selectedCat, triageFilter, kindFilter, collectionFilter, debouncedSearch]);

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
    [selectedCat, triageFilter, kindFilter, collectionFilter, debouncedSearch, notify]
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

  const toggleAllVisible = () => {
    if (selectedIds.length === assets.length && assets.length > 0) {
      setSelectedIds([]);
    } else {
      setSelectedIds(assets.map((a) => a.id));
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

  const handleDeleteSelected = async () => {
    if (selectedIds.length === 0) return;
    if (!window.confirm(`确认永久删除选中的 ${selectedIds.length} 项资产？`)) return;
    try {
      await api.del("/assets", { ids: selectedIds });
      notify("success", `已删除 ${selectedIds.length} 项资产`);
      setSelectedIds([]);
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

  return (
    <div className="grid grid-cols-1 lg:grid-cols-12 gap-4 items-start">
      {/* Left: 8-Category Taxonomy Tree */}
      <aside className="lg:col-span-3 sg-card p-3 space-y-1.5">
        <div className="px-2 py-1.5 flex items-center justify-between">
          <span className="text-xs font-semibold text-slate-500 dark:text-slate-400 flex items-center gap-1.5">
            <Layers className="w-3.5 h-3.5 text-slate-700 dark:text-slate-200" />
            专业资产分类
          </span>
          <button
            onClick={handleReclassify}
            className="text-[11px] text-slate-700 dark:text-slate-300 hover:underline"
            title="根据最新规则重新归类未锁定资产"
          >
            重算分类
          </button>
        </div>

        <button
          onClick={() => setSelectedCat("all")}
          className={`w-full px-3 py-2 rounded-xl text-left flex items-center justify-between text-xs transition-colors ${
            selectedCat === "all"
              ? "bg-[#1A1917] text-[#FAF8F4] dark:bg-[#F3EFE6] dark:text-[#141311] border border-[#1A1917] dark:border-[#F3EFE6] font-semibold"
              : "hover:bg-slate-100 dark:hover:bg-slate-800/60 border border-transparent"
          }`}
        >
          <span>全部资产</span>
          <span className="tabular-nums font-mono">
            {totalAll}
            {totalUnprocessed > 0 && (
              <span className="ml-1.5 text-[10px] text-amber-500">
                (待{totalUnprocessed})
              </span>
            )}
          </span>
        </button>

        {taxonomy.map((cat) => {
          const active = selectedCat === cat.category;
          return (
            <button
              key={cat.category}
              onClick={() => setSelectedCat(cat.category)}
              title={cat.description}
              className={`w-full px-3 py-2 rounded-xl text-left flex items-center justify-between gap-2 text-xs transition-colors ${
                active
                  ? "bg-[#1A1917] text-[#FAF8F4] dark:bg-[#F3EFE6] dark:text-[#141311] border border-[#1A1917] dark:border-[#F3EFE6] font-semibold"
                  : "hover:bg-slate-100 dark:hover:bg-slate-800/60 border border-transparent"
              }`}
            >
              <span className="truncate">{cat.label}</span>
              <span className="shrink-0 tabular-nums font-mono">
                {cat.total}
                {cat.unprocessed > 0 && (
                  <span className="ml-1 text-[10px] text-amber-500">
                    ({cat.unprocessed})
                  </span>
                )}
              </span>
            </button>
          );
        })}

        <div className="pt-2 mt-2 border-t border-slate-100 dark:border-slate-800 space-y-1">
          <button
            onClick={() => setOrgDrawerOpen(true)}
            className="w-full sg-btn-secondary text-xs justify-start"
          >
            <Building2 className="w-3.5 h-3.5" />
            <span>企业范围与合集管理</span>
          </button>
        </div>
      </aside>

      {/* Right: Filter Bar + Table */}
      <div className="lg:col-span-9 space-y-3 min-w-0">
        <div className="sg-card p-3.5 flex flex-wrap items-center gap-2.5">
          <div className="relative flex-1 min-w-[200px]">
            <Search className="w-4 h-4 text-slate-400 absolute left-3 top-2.5" />
            <input
              className="sg-input pl-9 text-xs"
              placeholder="搜索主机、IP、路径或页面标题..."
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
            <option value="all">全部底层类型</option>
            <option value="root_domain">主域名</option>
            <option value="subdomain">子域名</option>
            <option value="ip">IP</option>
            <option value="service">服务/站点</option>
            <option value="endpoint">API/端点</option>
            <option value="app">App/终端</option>
          </select>
          <select
            className="sg-input w-auto text-xs max-w-[160px]"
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

          <button onClick={() => setImportOpen(true)} className="sg-btn-primary text-xs">
            <Plus className="w-3.5 h-3.5" />
            <span>录入 / 同步</span>
          </button>
          <button onClick={handleEnrich} className="sg-btn-secondary text-xs">
            <RefreshCw className="w-3.5 h-3.5" />
            <span>补全</span>
          </button>
        </div>

        {/* Batch Selection Action Bar */}
        {selectedIds.length > 0 && (
          <div className="sg-card p-3 border-slate-400 dark:border-slate-600 bg-[#EFECE4]/70 dark:bg-[#22201D] flex flex-wrap items-center justify-between gap-2">
            <div className="text-xs font-medium flex items-center gap-2">
              <CheckSquare className="w-4 h-4 text-slate-900 dark:text-slate-100" />
              <span>已选中 {selectedIds.length} 项资产</span>
            </div>
            <div className="flex flex-wrap items-center gap-2">
              <button
                onClick={() => setDispatchOpen(true)}
                className="sg-btn-primary text-xs py-1"
              >
                <Play className="w-3.5 h-3.5" />
                <span>派发给 Agent</span>
              </button>
              <button
                onClick={handleGeneratePlainReportForSelected}
                className="sg-btn-secondary text-xs py-1"
              >
                <FileText className="w-3.5 h-3.5" />
                <span>生成人话简报</span>
              </button>
              <select
                className="sg-input w-auto py-1 text-xs"
                value=""
                onChange={(e) => {
                  if (e.target.value) {
                    handleBatchTriage({ category: e.target.value });
                  }
                }}
              >
                <option value="">调整专业分类...</option>
                {Object.entries(CATEGORY_LABELS).map(([k, lbl]) => (
                  <option key={k} value={k}>
                    归入 {lbl}
                  </option>
                ))}
              </select>
              <button
                onClick={() => handleBatchTriage({ triage_status: "done" })}
                className="sg-btn-secondary text-xs py-1"
              >
                标为已处理
              </button>
              <button
                onClick={() => handleBatchTriage({ triage_status: "ignored" })}
                className="sg-btn-secondary text-xs py-1"
              >
                忽略
              </button>
              <button
                onClick={handleDeleteSelected}
                className="sg-btn-danger text-xs py-1"
              >
                <Trash2 className="w-3.5 h-3.5" />
              </button>
            </div>
          </div>
        )}

        {/* Asset Table */}
        <div className="sg-card overflow-hidden">
          <div className="overflow-x-auto">
            <table className="w-full text-left text-xs">
              <thead className="bg-slate-50 dark:bg-[#151412] border-b border-slate-200 dark:border-slate-800 text-slate-500 dark:text-slate-400">
                <tr>
                  <th className="p-3 w-9">
                    <input
                      type="checkbox"
                      checked={assets.length > 0 && selectedIds.length === assets.length}
                      onChange={toggleAllVisible}
                    />
                  </th>
                  <th className="p-3 font-medium">目标 / 端口 / 路径</th>
                  <th className="p-3 font-medium">专业分类</th>
                  <th className="p-3 font-medium hidden md:table-cell">标题 / 指纹</th>
                  <th className="p-3 font-medium">状态</th>
                  <th className="p-3 font-medium hidden sm:table-cell">发现时间</th>
                </tr>
              </thead>
              <tbody className="divide-y divide-slate-100 dark:divide-slate-800/80">
                {loading && assets.length === 0 && (
                  <tr>
                    <td colSpan={6} className="p-8 text-center text-slate-400">
                      正在加载资产...
                    </td>
                  </tr>
                )}
                {!loading && assets.length === 0 && (
                  <tr>
                    <td colSpan={6} className="p-8 text-center text-slate-400">
                      暂无匹配资产，点击右上角「录入 / 同步」导入目标。
                    </td>
                  </tr>
                )}
                {assets.map((a) => {
                  const tri = TRIAGE_LABELS[a.triage_status] || TRIAGE_LABELS.unprocessed;
                  const targetLabel =
                    a.port > 0
                      ? `${a.host}${a.port ? `:${a.port}` : ""}${a.path && a.path !== "/" ? a.path : ""}`
                      : a.host || a.ip || `#${a.id}`;
                  return (
                    <tr
                      key={a.id}
                      className="hover:bg-slate-50 dark:hover:bg-slate-800/40 transition-colors"
                    >
                      <td className="p-3">
                        <input
                          type="checkbox"
                          checked={selectedIds.includes(a.id)}
                          onChange={() => toggleSelect(a.id)}
                        />
                      </td>
                      <td className="p-3 max-w-[260px]">
                        <button
                          onClick={() => setDetailAsset(a)}
                          className="font-mono font-medium text-slate-900 dark:text-slate-100 hover:underline truncate block max-w-full text-left"
                        >
                          {targetLabel}
                        </button>
                        <div className="text-[11px] text-slate-400 flex items-center gap-1.5 mt-0.5">
                          <span>{a.kind}</span>
                          {a.proto_or_method && <span>· {a.proto_or_method}</span>}
                          {a.status_code > 0 && (
                            <span className="font-mono">· HTTP {a.status_code}</span>
                          )}
                        </div>
                      </td>
                      <td className="p-3 whitespace-nowrap">
                        <span className="px-2 py-0.5 rounded-md bg-slate-100 dark:bg-slate-800 text-slate-700 dark:text-slate-300 border border-slate-200 dark:border-slate-700">
                          {CATEGORY_LABELS[a.category] || a.category}
                        </span>
                      </td>
                      <td className="p-3 hidden md:table-cell max-w-[220px]">
                        <div className="truncate text-slate-700 dark:text-slate-300">
                          {a.title || "—"}
                        </div>
                        {a.props?.technologies && a.props.technologies.length > 0 && (
                          <div className="flex flex-wrap gap-1 mt-1">
                            {a.props.technologies.slice(0, 3).map((t) => (
                              <span
                                key={t}
                                className="text-[10px] px-1.5 py-0.2 rounded bg-slate-100 dark:bg-slate-800 text-slate-700 dark:text-slate-200"
                              >
                                {t}
                              </span>
                            ))}
                          </div>
                        )}
                      </td>
                      <td className="p-3 whitespace-nowrap">
                        <span className={`px-2 py-0.5 rounded-full border text-[11px] ${tri.tone}`}>
                          {tri.label}
                        </span>
                      </td>
                      <td className="p-3 hidden sm:table-cell text-slate-400 whitespace-nowrap tabular-nums">
                        {formatTimeAgo(a.last_seen)}
                      </td>
                    </tr>
                  );
                })}
              </tbody>
            </table>
          </div>
          {hasMore && assets.length > 0 && (
            <div className="p-3 border-t border-slate-100 dark:border-slate-800 flex justify-center">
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
                    onClick={async () => {
                      if (!window.confirm(`确认删除资产合集「${c.name}」？`)) return;
                      try {
                        await api.del(`/collections/${c.id}`);
                        notify("success", `已删除合集「${c.name}」`);
                        loadMeta();
                      } catch (err) {
                        notify("error", err instanceof Error ? err.message : "删除合集失败");
                      }
                    }}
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
    </div>
  );
}
