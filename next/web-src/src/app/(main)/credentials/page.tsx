"use client";

import * as React from "react";

import {
  ChevronsDownUpIcon,
  ChevronsUpDownIcon,
  FilterIcon,
  KeyRoundIcon,
  LayoutGridIcon,
  ListIcon,
  Loader2Icon,
  PlusIcon,
  RefreshCwIcon,
  SearchIcon,
  ShieldCheckIcon,
  XIcon,
} from "lucide-react";
import { toast } from "sonner";

import { CredentialGroupSection } from "@/components/credentials/credential-group-section";
import {
  CATEGORY_TABS,
  classToneStyle,
  GROUP_META,
  GROUP_ORDER,
  HTTP_STATUS_CHIPS,
  STATUS_CLASS_META,
  STATUS_CLASS_ORDER,
  statusLabel,
} from "@/components/credentials/credential-meta";
import { CredentialRow } from "@/components/credentials/credential-row";
import { PageHeader } from "@/components/shell/app-shell";
import { Alert, AlertDescription } from "@/components/ui/alert";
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
import { Badge } from "@/components/ui/badge";
import { Button } from "@/components/ui/button";
import {
  Dialog,
  DialogBody,
  DialogContent,
  DialogDescription,
  DialogFooter,
  DialogHeader,
  DialogTitle,
} from "@/components/ui/dialog";
import { Empty, EmptyDescription, EmptyHeader, EmptyMedia, EmptyTitle } from "@/components/ui/empty";
import { Input } from "@/components/ui/input";
import { Label } from "@/components/ui/label";
import { Select, SelectContent, SelectItem, SelectTrigger, SelectValue } from "@/components/ui/select";
import { Skeleton } from "@/components/ui/skeleton";
import { Textarea } from "@/components/ui/textarea";
import { useSnapshot } from "@/hooks/use-snapshot";
import { t } from "@/i18n";
import { api } from "@/lib/api";
import type { CredentialGroup, CredentialGroupCounts, CredentialItem, CredentialsResponse } from "@/lib/types";
import { cn } from "@/lib/utils";

type ViewMode = "grouped" | "flat";

const VIEW_MODE_KEY = "cred-view-mode";
const FLAT_PAGE_SIZE = 50;

interface GlobalCredMeta {
  counts?: Record<string, number>;
  classCounts: Record<string, number>;
  groupCounts?: CredentialGroupCounts;
  categoryCounts: Record<string, number>;
  providerCounts: Record<string, number>;
}

function sameNumberMap(a?: Record<string, number>, b?: Record<string, number>): boolean {
  if (a === b) return true;
  if (!a || !b) return false;
  const ka = Object.keys(a);
  const kb = Object.keys(b);
  if (ka.length !== kb.length) return false;
  for (const k of ka) {
    if (a[k] !== b[k]) return false;
  }
  return true;
}

function sameGroupCounts(a?: CredentialGroupCounts, b?: CredentialGroupCounts): boolean {
  if (a === b) return true;
  if (!a || !b) return false;
  return a.available === b.available && a.pending === b.pending && a.dead === b.dead;
}

export default function CredentialsPage() {
  const [viewMode, setViewMode] = React.useState<ViewMode>("grouped");
  const [groupOpen, setGroupOpen] = React.useState<Record<CredentialGroup, boolean>>({
    available: true,
    pending: true,
    dead: false,
  });
  const [activeGroup, setActiveGroup] = React.useState<"all" | CredentialGroup>("all");
  const [category, setCategory] = React.useState<string>("all");
  const [provider, setProvider] = React.useState<string>("all");
  const [httpStatus, setHttpStatus] = React.useState<number | null>(null);
  const [statusClass, setStatusClass] = React.useState<string>("all");
  const [showClassBar, setShowClassBar] = React.useState(false);

  const [searchInput, setSearchInput] = React.useState("");
  const [query, setQuery] = React.useState("");
  const [flatPage, setFlatPage] = React.useState(0);

  const [expandedIds, setExpandedIds] = React.useState<Set<number>>(() => new Set());
  const [globalMeta, setGlobalMeta] = React.useState<GlobalCredMeta>({
    classCounts: {},
    categoryCounts: {},
    providerCounts: {},
  });
  const [refreshingAll, setRefreshingAll] = React.useState(false);

  const [addOpen, setAddOpen] = React.useState(false);
  const [secretInput, setSecretInput] = React.useState("");
  const [providerInput, setProviderInput] = React.useState("");
  const [baseUrlInput, setBaseUrlInput] = React.useState("");
  const [sourceUrlInput, setSourceUrlInput] = React.useState("");
  const [adding, setAdding] = React.useState(false);

  const [probingId, setProbingId] = React.useState<number | null>(null);
  const [deleteTarget, setDeleteTarget] = React.useState<{
    cred: CredentialItem;
    onAfterDelete?: () => Promise<void>;
  } | null>(null);
  const [deleting, setDeleting] = React.useState(false);

  const groupRefreshersRef = React.useRef<Partial<Record<CredentialGroup, () => Promise<void>>>>({});

  // Hydrate persisted view mode on client without risking static-export mismatch.
  React.useEffect(() => {
    try {
      const saved = window.localStorage.getItem(VIEW_MODE_KEY);
      if (saved === "flat" || saved === "grouped") {
        setViewMode(saved);
      }
    } catch {
      /* ignore storage access errors */
    }
  }, []);

  const changeViewMode = React.useCallback((next: ViewMode) => {
    setViewMode(next);
    try {
      window.localStorage.setItem(VIEW_MODE_KEY, next);
    } catch {
      /* ignore storage access errors */
    }
  }, []);

  // 200ms debounced search
  const prevQueryRef = React.useRef("");
  React.useEffect(() => {
    const next = searchInput.trim();
    if (next === prevQueryRef.current) return;
    const tmr = setTimeout(() => {
      prevQueryRef.current = next;
      setQuery(next);
      setFlatPage(0);
    }, 200);
    return () => clearTimeout(tmr);
  }, [searchInput]);

  const handleMeta = React.useCallback((res: CredentialsResponse) => {
    setGlobalMeta((prev) => {
      const nextCounts = res.counts ?? prev.counts;
      const nextClassCounts = res.class_counts ?? prev.classCounts;
      const nextGroupCounts = res.group_counts ?? prev.groupCounts;
      const nextCategoryCounts = res.category_counts ?? prev.categoryCounts;
      const nextProviderCounts = res.provider_counts ?? prev.providerCounts;
      if (
        sameNumberMap(prev.counts, nextCounts) &&
        sameNumberMap(prev.classCounts, nextClassCounts) &&
        sameGroupCounts(prev.groupCounts, nextGroupCounts) &&
        sameNumberMap(prev.categoryCounts, nextCategoryCounts) &&
        sameNumberMap(prev.providerCounts, nextProviderCounts)
      ) {
        return prev;
      }
      return {
        counts: nextCounts,
        classCounts: nextClassCounts,
        groupCounts: nextGroupCounts,
        categoryCounts: nextCategoryCounts,
        providerCounts: nextProviderCounts,
      };
    });
  }, []);

  const registerGroupRefresh = React.useCallback((group: CredentialGroup, fn: (() => Promise<void>) | null) => {
    if (fn) {
      groupRefreshersRef.current[group] = fn;
    } else {
      delete groupRefreshersRef.current[group];
    }
  }, []);

  // Flat view snapshot (disabled via scope=null when in grouped mode).
  const flatOffset = flatPage * FLAT_PAGE_SIZE;
  const flatScope =
    viewMode === "flat"
      ? `credentials:flat:${activeGroup}:${category}:${provider}:${httpStatus ?? 0}:${statusClass}:${query}:${flatPage}:${FLAT_PAGE_SIZE}`
      : null;
  const flatSnap = useSnapshot(
    flatScope,
    (signal) =>
      api.credentials(
        {
          group: activeGroup === "all" ? undefined : activeGroup,
          category,
          provider,
          httpStatus: httpStatus ?? undefined,
          statusClass,
          q: query,
          limit: FLAT_PAGE_SIZE,
          offset: flatOffset,
        },
        signal,
      ),
    15_000,
  );

  React.useEffect(() => {
    if (flatSnap.value) handleMeta(flatSnap.value);
  }, [flatSnap.value, handleMeta]);

  const refreshActive = React.useCallback(async () => {
    setRefreshingAll(true);
    try {
      if (viewMode === "flat") {
        await flatSnap.refresh(true);
        return;
      }
      const fns = Object.values(groupRefreshersRef.current).filter(
        (fn): fn is () => Promise<void> => typeof fn === "function",
      );
      if (fns.length > 0) {
        await Promise.all(fns.map((fn) => fn()));
      } else {
        const res = await api.credentials({ limit: 1 });
        handleMeta(res);
      }
    } finally {
      setRefreshingAll(false);
    }
  }, [viewMode, flatSnap.refresh, handleMeta]);

  const toggleItem = React.useCallback((id: number) => {
    setExpandedIds((prev) => {
      const next = new Set(prev);
      if (next.has(id)) next.delete(id);
      else next.add(id);
      return next;
    });
  }, []);

  const toggleGroup = React.useCallback((group: CredentialGroup) => {
    setGroupOpen((prev) => ({ ...prev, [group]: !prev[group] }));
  }, []);

  const allExpanded = GROUP_ORDER.every((g) => groupOpen[g]);
  const handleToggleAllGroups = React.useCallback(() => {
    if (allExpanded) {
      setGroupOpen({ available: false, pending: false, dead: false });
    } else {
      setGroupOpen({ available: true, pending: true, dead: true });
    }
  }, [allExpanded]);

  // Compute safe global group counts with fallbacks for older backends.
  const groupCounts = React.useMemo<CredentialGroupCounts>(() => {
    if (globalMeta.groupCounts) return globalMeta.groupCounts;
    const cc = globalMeta.classCounts;
    if (Object.keys(cc).length > 0) {
      const sum = (classes: string[]) => classes.reduce((acc, k) => acc + (cc[k] ?? 0), 0);
      return {
        available: sum(GROUP_META.available.classes),
        pending: sum(GROUP_META.pending.classes),
        dead: sum(GROUP_META.dead.classes),
      };
    }
    const c = globalMeta.counts;
    return {
      available: c?.live ?? 0,
      pending: (c?.unverified ?? 0) + (c?.error ?? 0),
      dead: c?.invalid ?? 0,
    };
  }, [globalMeta]);

  const totalCount = React.useMemo(() => {
    if (globalMeta.groupCounts) {
      return globalMeta.groupCounts.available + globalMeta.groupCounts.pending + globalMeta.groupCounts.dead;
    }
    const c = globalMeta.counts;
    if (c) {
      return (c.live ?? 0) + (c.invalid ?? 0) + (c.unverified ?? 0) + (c.error ?? 0);
    }
    return groupCounts.available + groupCounts.pending + groupCounts.dead;
  }, [globalMeta, groupCounts]);

  const hasActiveFilter =
    category !== "all" ||
    provider !== "all" ||
    httpStatus !== null ||
    statusClass !== "all" ||
    activeGroup !== "all" ||
    Boolean(query);

  const clearAllFilters = React.useCallback(() => {
    setCategory("all");
    setProvider("all");
    setHttpStatus(null);
    setStatusClass("all");
    setActiveGroup("all");
    setSearchInput("");
    prevQueryRef.current = "";
    setQuery("");
    setFlatPage(0);
  }, []);

  const handleSelectProvider = React.useCallback((nextProvider: string) => {
    const clean = nextProvider.trim();
    if (!clean) return;
    setProvider((prev) => (prev === clean ? "all" : clean));
    setFlatPage(0);
  }, []);

  const handleSelectStatusClass = React.useCallback(
    (cls: string) => {
      const next = statusClass === cls ? "all" : cls;
      setStatusClass(next);
      setFlatPage(0);
      // Auto-open the target group when drilling into a specific class in grouped mode.
      if (next !== "all" && viewMode === "grouped") {
        const meta = STATUS_CLASS_META[next];
        if (meta) {
          setGroupOpen((prev) => (prev[meta.group] ? prev : { ...prev, [meta.group]: true }));
        }
      }
    },
    [statusClass, viewMode],
  );

  const handleKpiClick = React.useCallback(
    (key: "all" | CredentialGroup) => {
      if (key === "all") {
        clearAllFilters();
        return;
      }
      setStatusClass("all");
      setHttpStatus(null);
      setFlatPage(0);
      setActiveGroup((prev) => {
        const next = prev === key ? "all" : key;
        if (next !== "all" && viewMode === "grouped") {
          setGroupOpen((g) => (g[next] ? g : { ...g, [next]: true }));
        }
        return next;
      });
    },
    [viewMode, clearAllFilters],
  );

  async function handleAdd(e: React.FormEvent) {
    e.preventDefault();
    const secret = secretInput.trim();
    if (!secret) {
      toast.error(t("Credential secret is required"));
      return;
    }
    setAdding(true);
    try {
      await api.createCredential({
        secret,
        provider: providerInput.trim() || undefined,
        base_url: baseUrlInput.trim() || undefined,
        source_url: sourceUrlInput.trim() || undefined,
      });
      toast.success(t("Credential added"));
      setAddOpen(false);
      setSecretInput("");
      setProviderInput("");
      setBaseUrlInput("");
      setSourceUrlInput("");
      await refreshActive();
    } catch (err) {
      toast.error((err as Error).message);
    } finally {
      setAdding(false);
    }
  }

  async function handleProbe(cred: CredentialItem) {
    setProbingId(cred.id);
    try {
      const res = await api.probeCredential(cred.id);
      const latest = res.item;
      const meta = latest.status_class ? STATUS_CLASS_META[latest.status_class] : undefined;
      const label = meta ? t(meta.labelKey) : statusLabel(latest.status);
      const detail = latest.status_detail ? `: ${latest.status_detail}` : "";
      if (latest.status === "live") {
        toast.success(`${label}${detail}`);
      } else if (latest.status === "invalid" || latest.status === "error") {
        toast.warning(`${label}${detail}`);
      } else {
        toast.info(`${label}${detail}`);
      }
      await refreshActive();
    } catch (err) {
      toast.error((err as Error).message);
    } finally {
      setProbingId(null);
    }
  }

  const requestDelete = React.useCallback(
    (cred: CredentialItem, _group?: CredentialGroup, onAfterDelete?: () => Promise<void>) => {
      setDeleteTarget({ cred, onAfterDelete });
    },
    [],
  );

  async function handleDelete() {
    if (!deleteTarget) return;
    setDeleting(true);
    try {
      await api.deleteCredential(deleteTarget.cred.id);
      toast.success(t("Credential deleted"));
      const afterFn = deleteTarget.onAfterDelete;
      setDeleteTarget(null);
      if (afterFn) {
        await afterFn();
      } else {
        const itemsLen = flatSnap.value?.items.length ?? 0;
        if (viewMode === "flat" && itemsLen <= 1 && flatPage > 0) {
          setFlatPage((p) => Math.max(0, p - 1));
        } else {
          await refreshActive();
        }
      }
    } catch (err) {
      toast.error((err as Error).message);
    } finally {
      setDeleting(false);
    }
  }

  const kpis: { key: "all" | CredentialGroup; label: string; count: number; accent?: string }[] = [
    { key: "all", label: t("All credentials"), count: totalCount },
    {
      key: "available",
      label: t(GROUP_META.available.labelKey),
      count: groupCounts.available,
      accent: GROUP_META.available.accentClass,
    },
    {
      key: "pending",
      label: t(GROUP_META.pending.labelKey),
      count: groupCounts.pending,
      accent: GROUP_META.pending.accentClass,
    },
    {
      key: "dead",
      label: t(GROUP_META.dead.labelKey),
      count: groupCounts.dead,
      accent: GROUP_META.dead.accentClass,
    },
  ];

  const categoryTabs = React.useMemo(() => {
    const base = [...CATEGORY_TABS];
    if ((globalMeta.categoryCounts.other ?? 0) > 0) {
      base.push({ key: "other", labelKey: "Other" });
    }
    return base;
  }, [globalMeta.categoryCounts.other]);

  const providerOptions = React.useMemo(() => {
    const entries = Object.entries(globalMeta.providerCounts).filter(([k]) => Boolean(k));
    if (provider !== "all" && !entries.some(([k]) => k === provider)) {
      entries.push([provider, 0]);
    }
    return entries.sort((a, b) => b[1] - a[1] || a[0].localeCompare(b[0]));
  }, [globalMeta.providerCounts, provider]);

  const visibleGroups = activeGroup === "all" ? GROUP_ORDER : [activeGroup];

  // Flat view pagination metadata
  const flatData = flatSnap.value;
  const flatItems = flatData?.items ?? [];
  const flatTotal = flatData?.total ?? flatItems.length;
  const flatPageCount = Math.max(1, Math.ceil(flatTotal / FLAT_PAGE_SIZE));
  const flatRangeStart = flatTotal === 0 ? 0 : flatOffset + 1;
  const flatRangeEnd = flatTotal === 0 ? 0 : Math.min(flatOffset + flatItems.length, flatTotal);

  return (
    <div className="grid gap-4">
      <PageHeader
        title={t("Credentials")}
        description={t(
          "Plaintext credentials collected and verified automatically, never masked, retained permanently.",
        )}
        actions={
          <>
            <Button type="button" size="sm" onClick={() => setAddOpen(true)}>
              <PlusIcon />
              {t("Add credential")}
            </Button>
            <Button
              type="button"
              variant="outline"
              size="sm"
              onClick={() => void refreshActive()}
              disabled={refreshingAll || (viewMode === "flat" && flatSnap.refreshing)}
            >
              <RefreshCwIcon
                className={cn((refreshingAll || (viewMode === "flat" && flatSnap.refreshing)) && "animate-spin")}
              />
              {t("Refresh")}
            </Button>
          </>
        }
      />

      {/* Top 4 KPI cards */}
      <div className="grid grid-cols-2 gap-2 sm:gap-2.5 lg:grid-cols-4">
        {kpis.map((kpi) => {
          const active = activeGroup === kpi.key;
          return (
            <button
              key={kpi.key}
              type="button"
              aria-pressed={active}
              onClick={() => handleKpiClick(kpi.key)}
              className={cn(
                "flex items-center justify-between rounded-lg border px-3 py-2 text-left transition-all sm:px-3.5 sm:py-2.5",
                active
                  ? "border-primary/50 bg-primary/5 ring-primary/20 ring-1"
                  : "hover:border-muted-foreground/30 hover:bg-muted/30",
              )}
            >
              <div className="min-w-0">
                <p className="text-muted-foreground truncate text-xs">{kpi.label}</p>
                <p className={cn("mt-0.5 text-lg font-semibold tabular-nums sm:text-xl", kpi.accent)}>{kpi.count}</p>
              </div>
              {kpi.key === "all" && (
                <ShieldCheckIcon className="size-4 shrink-0 text-emerald-600/70 dark:text-emerald-400/70" />
              )}
            </button>
          );
        })}
      </div>

      {/* Category tabs (horizontally scrollable on mobile) */}
      <div className="flex min-w-0 items-center gap-1.5 overflow-x-auto pb-0.5 [scrollbar-width:none] sm:flex-wrap sm:overflow-visible sm:pb-0 [&::-webkit-scrollbar]:hidden">
        {categoryTabs.map((tab) => {
          const active = category === tab.key;
          const count = tab.key === "all" ? totalCount : (globalMeta.categoryCounts[tab.key] ?? undefined);
          return (
            <button
              key={tab.key}
              type="button"
              onClick={() => {
                setCategory(tab.key);
                setFlatPage(0);
              }}
              className={cn(
                "inline-flex shrink-0 items-center gap-1.5 rounded-lg border px-2.5 py-1 text-xs font-medium whitespace-nowrap transition-colors",
                active
                  ? "border-primary bg-primary text-primary-foreground"
                  : "text-muted-foreground hover:bg-muted/50 hover:text-foreground",
              )}
            >
              <span>{t(tab.labelKey)}</span>
              {count !== undefined && (
                <span
                  className={cn(
                    "font-mono text-[11px] tabular-nums",
                    active ? "text-primary-foreground/80" : "text-muted-foreground",
                  )}
                >
                  {count}
                </span>
              )}
            </button>
          );
        })}
      </div>

      {/* Filter toolbar */}
      <div className="flex min-w-0 flex-col gap-2 md:flex-row md:flex-wrap md:items-center">
        <div className="relative w-full min-w-0 md:min-w-56 md:flex-1">
          <SearchIcon className="text-muted-foreground pointer-events-none absolute top-1/2 left-2.5 size-4 -translate-y-1/2" />
          <Input
            value={searchInput}
            onChange={(e) => setSearchInput(e.target.value)}
            placeholder={t("Search plaintext secret, client_email, provider, or source path…")}
            className="h-9 pl-8 text-xs"
          />
        </div>

        {/* Provider dropdown */}
        <Select
          value={provider}
          onValueChange={(v) => {
            setProvider(v);
            setFlatPage(0);
          }}
        >
          <SelectTrigger className="h-9 w-full shrink-0 text-xs sm:w-44" aria-label={t("Provider")}>
            <SelectValue placeholder={t("All providers")} />
          </SelectTrigger>
          <SelectContent>
            <SelectItem value="all" className="text-xs">
              {t("All providers")}
            </SelectItem>
            {providerOptions.map(([prov, count]) => (
              <SelectItem key={prov} value={prov} className="font-mono text-xs">
                {prov} ({count})
              </SelectItem>
            ))}
          </SelectContent>
        </Select>

        {/* HTTP status quick pills — scroll horizontally on narrow mobile */}
        <div className="flex min-w-0 items-center gap-1 overflow-x-auto rounded-lg border p-0.5 [scrollbar-width:none] [&::-webkit-scrollbar]:hidden">
          <span className="text-muted-foreground shrink-0 px-1.5 text-[11px]">{t("HTTP status")}</span>
          <button
            type="button"
            onClick={() => {
              setHttpStatus(null);
              setFlatPage(0);
            }}
            className={cn(
              "shrink-0 rounded-md px-2 py-1 text-xs font-medium whitespace-nowrap transition-colors",
              httpStatus === null
                ? "bg-primary text-primary-foreground"
                : "text-muted-foreground hover:text-foreground",
            )}
          >
            {t("All")}
          </button>
          {HTTP_STATUS_CHIPS.map((code) => {
            const active = httpStatus === code;
            return (
              <button
                key={code}
                type="button"
                onClick={() => {
                  setHttpStatus(active ? null : code);
                  setFlatPage(0);
                }}
                className={cn(
                  "shrink-0 rounded-md px-2 py-1 font-mono text-xs font-medium tabular-nums transition-colors",
                  active ? "bg-primary text-primary-foreground" : "text-muted-foreground hover:text-foreground",
                )}
              >
                {code}
              </button>
            );
          })}
        </div>

        {/* Fine-grained status class toggle + view controls row */}
        <div className="flex flex-wrap items-center gap-1.5 md:ml-auto">
          <Button
            type="button"
            variant={showClassBar || statusClass !== "all" ? "secondary" : "outline"}
            size="sm"
            className="h-9 text-xs"
            onClick={() => setShowClassBar((v) => !v)}
          >
            <FilterIcon className="size-3.5" />
            {t("Status class")}
            {statusClass !== "all" && STATUS_CLASS_META[statusClass] && (
              <Badge
                variant="outline"
                className={cn("h-4 px-1.5 text-[10px]", classToneStyle(STATUS_CLASS_META[statusClass].tone))}
              >
                {t(STATUS_CLASS_META[statusClass].shortKey)}
              </Badge>
            )}
          </Button>

          {hasActiveFilter && (
            <Button type="button" variant="ghost" size="sm" className="h-9 text-xs" onClick={clearAllFilters}>
              <XIcon className="size-3.5" />
              {t("Clear filters")}
            </Button>
          )}

          <div className="ml-auto flex items-center gap-1.5">
            <div className="flex items-center rounded-lg border p-0.5">
              <button
                type="button"
                title={t("Grouped view")}
                aria-label={t("Grouped view")}
                onClick={() => changeViewMode("grouped")}
                className={cn(
                  "inline-flex items-center gap-1 rounded-md px-2 py-1 text-xs font-medium transition-colors sm:px-2.5",
                  viewMode === "grouped"
                    ? "bg-primary text-primary-foreground"
                    : "text-muted-foreground hover:text-foreground",
                )}
              >
                <LayoutGridIcon className="size-3.5" />
                <span className="hidden sm:inline">{t("Grouped view")}</span>
              </button>
              <button
                type="button"
                title={t("Flat list")}
                aria-label={t("Flat list")}
                onClick={() => changeViewMode("flat")}
                className={cn(
                  "inline-flex items-center gap-1 rounded-md px-2 py-1 text-xs font-medium transition-colors sm:px-2.5",
                  viewMode === "flat"
                    ? "bg-primary text-primary-foreground"
                    : "text-muted-foreground hover:text-foreground",
                )}
              >
                <ListIcon className="size-3.5" />
                <span className="hidden sm:inline">{t("Flat list")}</span>
              </button>
            </div>

            {viewMode === "grouped" && activeGroup === "all" && (
              <Button
                type="button"
                variant="outline"
                size="sm"
                title={allExpanded ? t("Collapse all") : t("Expand all")}
                aria-label={allExpanded ? t("Collapse all") : t("Expand all")}
                className="h-9 px-2 text-xs sm:px-3"
                onClick={handleToggleAllGroups}
              >
                {allExpanded ? (
                  <ChevronsDownUpIcon className="size-3.5" />
                ) : (
                  <ChevronsUpDownIcon className="size-3.5" />
                )}
                <span className="hidden sm:inline">{allExpanded ? t("Collapse all") : t("Expand all")}</span>
              </Button>
            )}
          </div>
        </div>
      </div>

      {/* Collapsible fine-grained 16 status_class chips */}
      {showClassBar && (
        <div className="bg-muted/20 flex flex-wrap items-center gap-1.5 rounded-lg border px-3 py-2">
          <button
            type="button"
            onClick={() => {
              setStatusClass("all");
              setFlatPage(0);
            }}
            className={cn(
              "rounded-full border px-2.5 py-0.5 text-[11px] font-medium transition-colors",
              statusClass === "all"
                ? "border-primary bg-primary/10 text-foreground"
                : "text-muted-foreground hover:text-foreground",
            )}
          >
            {t("All status classes")}
          </button>
          {STATUS_CLASS_ORDER.map((k) => {
            const meta = STATUS_CLASS_META[k];
            const n = globalMeta.classCounts[k] ?? 0;
            return (
              <button
                key={k}
                type="button"
                onClick={() => handleSelectStatusClass(k)}
                className={cn(
                  "rounded-full border px-2.5 py-0.5 text-[11px] font-medium transition-all",
                  classToneStyle(meta.tone),
                  statusClass === k ? "ring-ring ring-2" : "opacity-85 hover:opacity-100",
                )}
              >
                {t(meta.labelKey)} ({n})
              </button>
            );
          })}
        </div>
      )}

      {/* Content: Grouped View (default) */}
      {viewMode === "grouped" ? (
        <div className="grid min-w-0 grid-cols-1 gap-3 [&>*]:min-w-0">
          {visibleGroups.map((group) => (
            <CredentialGroupSection
              key={group}
              group={group}
              expanded={activeGroup === group ? true : groupOpen[group]}
              onToggleExpand={() => {
                if (activeGroup === group) {
                  setActiveGroup("all");
                  setGroupOpen((prev) => ({ ...prev, [group]: false }));
                } else {
                  toggleGroup(group);
                }
              }}
              category={category}
              provider={provider}
              httpStatus={httpStatus}
              statusClass={statusClass}
              query={query}
              hasActiveFilter={hasActiveFilter}
              globalGroupCount={groupCounts[group]}
              classCounts={globalMeta.classCounts}
              expandedIds={expandedIds}
              onToggleItem={toggleItem}
              probingId={probingId}
              onProbe={(c) => void handleProbe(c)}
              onDelete={requestDelete}
              onSelectProvider={handleSelectProvider}
              onMeta={handleMeta}
              registerRefresh={registerGroupRefresh}
            />
          ))}
        </div>
      ) : (
        /* Content: Flat List View */
        <div className="grid gap-2">
          {flatSnap.error && (
            <Alert variant="destructive">
              <AlertDescription>{flatSnap.error.message}</AlertDescription>
            </Alert>
          )}

          {!flatData && flatSnap.refreshing && (
            <div className="grid gap-1.5">
              {[1, 2, 3, 4, 5].map((i) => (
                <Skeleton key={i} className="h-14 w-full rounded-lg" />
              ))}
            </div>
          )}
          {!(!flatData && flatSnap.refreshing) &&
            flatItems.length === 0 &&
            !hasActiveFilter &&
            activeGroup === "all" && (
              <Empty className="border py-14">
                <EmptyHeader>
                  <EmptyMedia variant="icon">
                    <KeyRoundIcon />
                  </EmptyMedia>
                  <EmptyTitle>{t("No credentials yet")}</EmptyTitle>
                  <EmptyDescription>
                    {t(
                      "Credentials are automatically collected here from sandbox files, run outputs, and CLAIM records, always displayed in plaintext.",
                    )}
                  </EmptyDescription>
                </EmptyHeader>
              </Empty>
            )}
          {!(!flatData && flatSnap.refreshing) &&
            flatItems.length === 0 &&
            (hasActiveFilter || activeGroup !== "all") && (
              <Empty className="border py-12">
                <EmptyHeader>
                  <EmptyMedia variant="icon">
                    <SearchIcon />
                  </EmptyMedia>
                  <EmptyTitle>{t("No matching credentials")}</EmptyTitle>
                  <EmptyDescription>{t("Try clearing the status filter or search query.")}</EmptyDescription>
                </EmptyHeader>
              </Empty>
            )}
          {!(!flatData && flatSnap.refreshing) && flatItems.length > 0 && (
            <>
              <div className="grid min-w-0 grid-cols-1 gap-1.5 [&>*]:min-w-0">
                {flatItems.map((cred) => (
                  <CredentialRow
                    key={cred.id}
                    cred={cred}
                    expanded={expandedIds.has(cred.id)}
                    probing={probingId === cred.id}
                    onToggle={() => toggleItem(cred.id)}
                    onProbe={(c) => void handleProbe(c)}
                    onDelete={(c) => requestDelete(c)}
                    onSelectProvider={handleSelectProvider}
                  />
                ))}
              </div>
              {flatTotal > 0 && (
                <div className="flex flex-wrap items-center justify-between gap-2 pt-2">
                  <p className="text-muted-foreground text-xs tabular-nums">
                    {t("Showing {from}–{to} of {total}", {
                      from: flatRangeStart,
                      to: flatRangeEnd,
                      total: flatTotal,
                    })}
                  </p>
                  <div className="flex items-center gap-2">
                    <Button
                      type="button"
                      variant="outline"
                      size="sm"
                      disabled={flatPage <= 0 || flatSnap.refreshing}
                      onClick={() => setFlatPage((p) => Math.max(0, p - 1))}
                    >
                      {t("Previous")}
                    </Button>
                    <span className="text-muted-foreground font-mono text-xs tabular-nums">
                      {flatPage + 1} / {flatPageCount}
                    </span>
                    <Button
                      type="button"
                      variant="outline"
                      size="sm"
                      disabled={flatPage + 1 >= flatPageCount || flatSnap.refreshing}
                      onClick={() => setFlatPage((p) => p + 1)}
                    >
                      {t("Next")}
                    </Button>
                  </div>
                </div>
              )}
            </>
          )}
        </div>
      )}

      {/* Add Credential Dialog */}
      <Dialog open={addOpen} onOpenChange={setAddOpen}>
        <DialogContent size="md">
          <DialogHeader>
            <DialogTitle>{t("Add credential")}</DialogTitle>
            <DialogDescription>
              {t("Store a plaintext API key, token, or service account credential in L0 permanent storage.")}
            </DialogDescription>
          </DialogHeader>
          <form onSubmit={(e) => void handleAdd(e)} className="flex min-h-0 flex-1 flex-col">
            <DialogBody className="grid gap-3.5">
              <div className="grid gap-1.5">
                <Label htmlFor="cred-secret">{t("Plaintext secret")}</Label>
                <Textarea
                  id="cred-secret"
                  rows={4}
                  required
                  value={secretInput}
                  disabled={adding}
                  onChange={(e) => setSecretInput(e.target.value)}
                  placeholder={t("Paste full API key, Bearer token, or JSON credential…")}
                  className="font-mono text-xs"
                />
              </div>
              <div className="grid gap-1.5">
                <Label htmlFor="cred-provider">{t("Provider (optional)")}</Label>
                <Input
                  id="cred-provider"
                  value={providerInput}
                  disabled={adding}
                  onChange={(e) => setProviderInput(e.target.value)}
                  placeholder="gemini / openai / litellm_gateway / cloud"
                  className="font-mono text-xs"
                />
              </div>
              <div className="grid gap-1.5">
                <Label htmlFor="cred-base-url">{t("Custom gateway Base URL (optional)")}</Label>
                <Input
                  id="cred-base-url"
                  value={baseUrlInput}
                  disabled={adding}
                  onChange={(e) => setBaseUrlInput(e.target.value)}
                  placeholder="https://api.example.com/v1"
                  className="font-mono text-xs"
                />
              </div>
              <div className="grid gap-1.5">
                <Label htmlFor="cred-source-url">{t("Source / probe URL (optional)")}</Label>
                <Input
                  id="cred-source-url"
                  value={sourceUrlInput}
                  disabled={adding}
                  onChange={(e) => setSourceUrlInput(e.target.value)}
                  placeholder="https://target.example.com/..."
                  className="font-mono text-xs"
                />
              </div>
            </DialogBody>
            <DialogFooter>
              <Button type="button" variant="outline" disabled={adding} onClick={() => setAddOpen(false)}>
                {t("Cancel")}
              </Button>
              <Button type="submit" disabled={adding}>
                {adding && <Loader2Icon className="animate-spin" />}
                {adding ? t("Adding…") : t("Add")}
              </Button>
            </DialogFooter>
          </form>
        </DialogContent>
      </Dialog>

      {/* Delete confirmation */}
      <AlertDialog open={Boolean(deleteTarget)} onOpenChange={(open) => !open && setDeleteTarget(null)}>
        <AlertDialogContent>
          <AlertDialogHeader>
            <AlertDialogTitle>{t("Delete this credential?")}</AlertDialogTitle>
            <AlertDialogDescription>
              {t("This permanently removes the credential record from the vault. This action cannot be undone.")}
            </AlertDialogDescription>
          </AlertDialogHeader>
          <AlertDialogFooter>
            <AlertDialogCancel disabled={deleting}>{t("Cancel")}</AlertDialogCancel>
            <AlertDialogAction
              variant="destructive"
              disabled={deleting}
              onClick={(e) => {
                e.preventDefault();
                void handleDelete();
              }}
            >
              {deleting ? t("Deleting…") : t("Delete")}
            </AlertDialogAction>
          </AlertDialogFooter>
        </AlertDialogContent>
      </AlertDialog>
    </div>
  );
}
