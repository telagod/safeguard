"use client";

import * as React from "react";

import Link from "next/link";
import { usePathname } from "next/navigation";

import {
  CheckSquareIcon,
  ClockIcon,
  Code2Icon,
  DownloadIcon,
  FilterIcon,
  KeyRoundIcon,
  Loader2Icon,
  RefreshCwIcon,
  RotateCcwIcon,
  SearchIcon,
  Settings2Icon,
  ShieldAlertIcon,
  SlidersHorizontalIcon,
  SparklesIcon,
  XIcon,
} from "lucide-react";
import { toast } from "sonner";

import { DataToolbar } from "@/components/data/data-toolbar";
import { ListEmpty, ListError, ListSkeleton } from "@/components/data/list-state";
import { FindingCard } from "@/components/findings/finding-card";
import { FindingsPagination, PAGE_SIZES } from "@/components/findings/findings-pagination";
import { type MultiSelectOption, MultiSelectPopover } from "@/components/findings/multi-select-popover";
import {
  categoryLabel,
  DISPOSITIONS,
  dispositionLabel,
  SEVERITIES,
  severityBadgeClass,
  severityLabel,
  VERDICTS,
  verdictLabel,
} from "@/components/findings-meta";
import { PageHeader } from "@/components/shell/app-shell";
import { Badge } from "@/components/ui/badge";
import { Button } from "@/components/ui/button";
import { Checkbox } from "@/components/ui/checkbox";
import { Collapsible, CollapsibleContent, CollapsibleTrigger } from "@/components/ui/collapsible";
import { Input } from "@/components/ui/input";
import { Label } from "@/components/ui/label";
import { Select, SelectContent, SelectItem, SelectTrigger, SelectValue } from "@/components/ui/select";
import { Switch } from "@/components/ui/switch";
import { useSnapshot } from "@/hooks/use-snapshot";
import { t } from "@/i18n";
import { api } from "@/lib/api";
import { downloadAuthorizedFile } from "@/lib/download";
import { NAVIGATION_EVENT, updateQuery } from "@/lib/navigation";
import type { Loot, LootDisposition, LootQueryParams, LootScope, LootSort } from "@/lib/types";
import { cn } from "@/lib/utils";

const DEFAULT_SCOPE: LootScope = "vuln";
const DEFAULT_VERDICT = "verified";
const DEFAULT_SORT: LootSort = "default";
const DEFAULT_PAGE_SIZE = 30;
const SCOPES: readonly LootScope[] = ["vuln", "credential", "all"];
const SORTS: readonly LootSort[] = ["default", "recent", "severity", "target"];
const DAY_OPTIONS = ["", "1", "7", "30", "90"] as const;

function subscribeSearch(notify: () => void) {
  window.addEventListener("popstate", notify);
  window.addEventListener(NAVIGATION_EVENT, notify);
  return () => {
    window.removeEventListener("popstate", notify);
    window.removeEventListener(NAVIGATION_EVENT, notify);
  };
}

const getSearchSnapshot = () => window.location.search;
const getServerSearchSnapshot = () => "";

function parseCsv(raw: string | null): string[] {
  if (!raw) return [];
  const out: string[] = [];
  const seen = new Set<string>();
  for (const part of raw.split(",")) {
    const trimmed = part.trim();
    if (trimmed && !seen.has(trimmed)) {
      seen.add(trimmed);
      out.push(trimmed);
    }
  }
  return out;
}

function formatCsv(values: string[]): string | null {
  return values.length > 0 ? values.join(",") : null;
}

function parsePositiveInt(raw: string | null, fallback: number): number {
  if (!raw) return fallback;
  const n = Number.parseInt(raw, 10);
  return Number.isFinite(n) && n > 0 ? n : fallback;
}

function parsePageSize(raw: string | null): number {
  const n = parsePositiveInt(raw, DEFAULT_PAGE_SIZE);
  return (PAGE_SIZES as readonly number[]).includes(n) ? n : DEFAULT_PAGE_SIZE;
}

function sortLabel(s: LootSort): string {
  switch (s) {
    case "recent":
      return t("Most recent");
    case "severity":
      return t("Severity first");
    case "target":
      return t("Target A–Z");
    default:
      return t("Priority (default)");
  }
}

function scopeLabel(s: LootScope): string {
  switch (s) {
    case "credential":
      return t("Credentials");
    case "all":
      return t("All records");
    default:
      return t("Vulnerabilities");
  }
}

function daysLabel(days: string): string {
  switch (days) {
    case "1":
      return t("Last 24h");
    case "7":
      return t("Last 7 days");
    case "30":
      return t("Last 30 days");
    case "90":
      return t("Last 90 days");
    default:
      return t("Any time");
  }
}

export default function FindingsPage() {
  usePathname();
  const search = React.useSyncExternalStore(subscribeSearch, getSearchSnapshot, getServerSearchSnapshot);

  // Derive all filter state directly from URL query params (shareable & survives refresh).
  const parsed = React.useMemo(() => {
    const sp = new URLSearchParams(search);
    const rawScope = sp.get("scope") as LootScope | null;
    const scope: LootScope = rawScope && SCOPES.includes(rawScope) ? rawScope : DEFAULT_SCOPE;

    const rawVerdict = sp.get("verdict")?.trim() || DEFAULT_VERDICT;
    const verdictAll = rawVerdict === "all" || rawVerdict === "*";
    const verdicts = verdictAll ? [] : parseCsv(rawVerdict);

    const severities = parseCsv(sp.get("severity")).filter((s) => (SEVERITIES as readonly string[]).includes(s));
    const categories = parseCsv(sp.get("category"));
    const dispositions = parseCsv(sp.get("disposition"));

    const rawSort = sp.get("sort") as LootSort | null;
    const sort: LootSort = rawSort && SORTS.includes(rawSort) ? rawSort : DEFAULT_SORT;

    const q = sp.get("q")?.trim() ?? "";
    const target = sp.get("target")?.trim() ?? "";
    const manual = sp.get("manual") === "true";
    const rawHasPoc = sp.get("has_poc");
    const hasPoc: "" | "true" | "false" = rawHasPoc === "true" || rawHasPoc === "false" ? rawHasPoc : "";
    const rawHasSecret = sp.get("has_secret");
    const hasSecret: "" | "true" | "false" = rawHasSecret === "true" || rawHasSecret === "false" ? rawHasSecret : "";
    const rawDays = sp.get("days")?.trim() ?? "";
    const daysNum = Number.parseInt(rawDays, 10);
    const days = Number.isFinite(daysNum) && daysNum > 0 ? String(daysNum) : "";

    const page = parsePositiveInt(sp.get("page"), 1);
    const pageSize = parsePageSize(sp.get("pageSize"));

    return {
      scope,
      rawVerdict,
      verdictAll,
      verdicts,
      severities,
      categories,
      dispositions,
      sort,
      q,
      target,
      manual,
      hasPoc,
      hasSecret,
      days,
      page,
      pageSize,
    };
  }, [search]);

  const setParams = React.useCallback(
    (patch: Record<string, string | null>, options?: { resetPage?: boolean; mode?: "push" | "replace" }) => {
      const next: Record<string, string | null> = { ...patch };
      if (options?.resetPage !== false) {
        next.page = null;
      }
      updateQuery(next, options?.mode ?? "push");
    },
    [],
  );

  // Debounced search & target inputs synced with URL state.
  const [searchInput, setSearchInput] = React.useState(parsed.q);
  const [targetInput, setTargetInput] = React.useState(parsed.target);
  const [moreOpen, setMoreOpen] = React.useState(false);

  React.useEffect(() => {
    setSearchInput(parsed.q);
  }, [parsed.q]);

  React.useEffect(() => {
    setTargetInput(parsed.target);
  }, [parsed.target]);

  React.useEffect(() => {
    const trimmed = searchInput.trim();
    if (trimmed === parsed.q) return;
    const tmr = setTimeout(() => {
      setParams({ q: trimmed || null }, { mode: "replace" });
    }, 350);
    return () => clearTimeout(tmr);
  }, [searchInput, parsed.q, setParams]);

  React.useEffect(() => {
    const trimmed = targetInput.trim();
    if (trimmed === parsed.target) return;
    const tmr = setTimeout(() => {
      setParams({ target: trimmed || null }, { mode: "replace" });
    }, 350);
    return () => clearTimeout(tmr);
  }, [targetInput, parsed.target, setParams]);

  // Auto-open "More filters" if URL already carries an advanced filter on initial load.
  React.useEffect(() => {
    const sp = new URLSearchParams(window.location.search);
    const d = sp.get("days")?.trim() ?? "";
    if (
      sp.get("disposition")?.trim() ||
      sp.get("target")?.trim() ||
      (d !== "" && d !== "7") ||
      sp.get("has_poc") === "false" ||
      sp.get("has_secret") === "false"
    ) {
      setMoreOpen(true);
    }
  }, []);

  // Build API params (without pagination for export).
  const filterParams = React.useMemo<Omit<LootQueryParams, "limit" | "offset">>(
    () => ({
      scope: parsed.scope,
      verdict: parsed.verdictAll ? "all" : parsed.verdicts.join(","),
      severity: parsed.severities.join(","),
      category: parsed.categories.join(","),
      disposition: parsed.dispositions.join(","),
      target: parsed.target,
      q: parsed.q,
      manual: parsed.manual ? "true" : "",
      has_poc: parsed.hasPoc,
      has_secret: parsed.hasSecret,
      days: parsed.days ? Number.parseInt(parsed.days, 10) : undefined,
      sort: parsed.sort,
    }),
    [parsed],
  );

  const queryScopeKey = React.useMemo(
    () => JSON.stringify({ ...filterParams, page: parsed.page, pageSize: parsed.pageSize }),
    [filterParams, parsed.page, parsed.pageSize],
  );

  const policySnap = useSnapshot("findings:policy", (signal) => api.findingsPolicy(signal), 60_000);
  const policy = policySnap.value?.policy;

  const lootSnap = useSnapshot(
    `findings:v2:${queryScopeKey}`,
    (signal) =>
      api.loot(
        {
          ...filterParams,
          limit: parsed.pageSize,
          offset: (parsed.page - 1) * parsed.pageSize,
        },
        signal,
      ),
    15_000,
  );

  const items = lootSnap.value?.items ?? [];
  const total = lootSnap.value?.total ?? 0;
  const facets = lootSnap.value?.facets;
  const severityCounts = facets?.severity ?? lootSnap.value?.severity_counts;

  // Clamp stale page if total shrunk after filtering/batch edits.
  React.useEffect(() => {
    if (!lootSnap.value) return;
    const maxPage = Math.max(1, Math.ceil(lootSnap.value.total / parsed.pageSize));
    if (parsed.page > maxPage) {
      setParams({ page: maxPage <= 1 ? null : String(maxPage) }, { resetPage: false, mode: "replace" });
    }
  }, [lootSnap.value, parsed.page, parsed.pageSize, setParams]);

  // Lazy-loaded full detail cache (keyed by loot id).
  const [detailCache, setDetailCache] = React.useState<Record<number, Loot>>({});
  const [detailLoading, setDetailLoading] = React.useState<Record<number, boolean>>({});
  const [detailErrors, setDetailErrors] = React.useState<Record<number, string>>({});
  const detailControllersRef = React.useRef<Map<number, AbortController>>(new Map());

  React.useEffect(() => {
    const controllers = detailControllersRef.current;
    return () => {
      for (const ctl of controllers.values()) ctl.abort();
      controllers.clear();
    };
  }, []);

  const handleRequestDetail = React.useCallback((id: number, force = false) => {
    if (!force && detailControllersRef.current.has(id)) return;
    detailControllersRef.current.get(id)?.abort();
    const ctl = new AbortController();
    detailControllersRef.current.set(id, ctl);
    setDetailLoading((prev) => ({ ...prev, [id]: true }));
    setDetailErrors((prev) => {
      if (!(id in prev)) return prev;
      const next = { ...prev };
      delete next[id];
      return next;
    });
    api
      .getLoot(id, ctl.signal)
      .then((full) => {
        if (ctl.signal.aborted) return;
        setDetailCache((prev) => ({ ...prev, [id]: full }));
      })
      .catch((err) => {
        if (ctl.signal.aborted) return;
        setDetailErrors((prev) => ({ ...prev, [id]: err instanceof Error ? err.message : String(err) }));
      })
      .finally(() => {
        if (detailControllersRef.current.get(id) === ctl) {
          detailControllersRef.current.delete(id);
        }
        if (!ctl.signal.aborted) {
          setDetailLoading((prev) => {
            if (!prev[id]) return prev;
            const next = { ...prev };
            delete next[id];
            return next;
          });
        }
      });
  }, []);

  const handleItemUpdated = React.useCallback(
    (updated: Loot) => {
      setDetailCache((prev) => ({ ...prev, [updated.id]: updated }));
      void lootSnap.refresh(true);
    },
    [lootSnap.refresh],
  );

  // Batch selection (cleared on filter/page change).
  const [selectedIds, setSelectedIds] = React.useState<Set<number>>(() => new Set());
  const [batchDisp, setBatchDisp] = React.useState<LootDisposition>("confirmed");
  const [batchSaving, setBatchSaving] = React.useState(false);

  // biome-ignore lint/correctness/useExhaustiveDependencies: reset selection whenever query key changes
  React.useEffect(() => {
    setSelectedIds(new Set());
  }, [queryScopeKey]);

  const handleToggleSelect = React.useCallback((id: number) => {
    setSelectedIds((prev) => {
      const next = new Set(prev);
      if (next.has(id)) next.delete(id);
      else next.add(id);
      return next;
    });
  }, []);

  const allPageSelected = items.length > 0 && items.every((item) => selectedIds.has(item.id));
  const somePageSelected = !allPageSelected && items.some((item) => selectedIds.has(item.id));
  let selectAllChecked: boolean | "indeterminate" = false;
  if (allPageSelected) selectAllChecked = true;
  else if (somePageSelected) selectAllChecked = "indeterminate";

  function handleToggleSelectAll() {
    if (allPageSelected) {
      setSelectedIds(new Set());
    } else {
      setSelectedIds(new Set(items.map((item) => item.id)));
    }
  }

  async function handleBatchApply() {
    const ids = [...selectedIds];
    if (ids.length === 0) return;
    setBatchSaving(true);
    try {
      const res = await api.batchPatchLoot({ ids, disposition: batchDisp });
      toast.success(
        t("Updated {count} findings to {disposition}", {
          count: res.updated,
          disposition: dispositionLabel(batchDisp),
        }),
      );
      setDetailCache((prev) => {
        const next = { ...prev };
        for (const id of ids) delete next[id];
        return next;
      });
      setSelectedIds(new Set());
      void lootSnap.refresh(true);
    } catch (e) {
      toast.error((e as Error).message);
    } finally {
      setBatchSaving(false);
    }
  }

  // Export Markdown via authenticated blob download (no pagination truncation).
  const [exporting, setExporting] = React.useState(false);
  async function handleExportMarkdown() {
    setExporting(true);
    try {
      const filename = `safeguard-findings-${new Date().toISOString().slice(0, 10)}.md`;
      await downloadAuthorizedFile(api.lootExportUrl(filterParams), filename);
      toast.success(t("Exported Markdown report"));
    } catch (e) {
      toast.error((e as Error).message);
    } finally {
      setExporting(false);
    }
  }

  // Merged category list (policy categories + any non-empty category appearing in facets).
  const categoryOptions = React.useMemo(() => {
    const map = new Map<string, string>();
    for (const c of policy?.categories ?? []) {
      map.set(c.key, c.label);
    }
    if (facets?.category) {
      for (const key of Object.keys(facets.category)) {
        if (key && !map.has(key)) {
          map.set(key, categoryLabel(key, key, policy));
        }
      }
    }
    for (const key of parsed.categories) {
      if (key && !map.has(key)) {
        map.set(key, categoryLabel(key, key, policy));
      }
    }
    return [...map.entries()].map(([key, label]) => ({ key, label }));
  }, [policy, facets?.category, parsed.categories]);

  const categoryFilterOptions = React.useMemo<MultiSelectOption[]>(
    () =>
      categoryOptions.map((c) => ({
        value: c.key,
        label: c.label,
        count: facets?.category?.[c.key],
      })),
    [categoryOptions, facets?.category],
  );

  const verdictFilterOptions = React.useMemo<MultiSelectOption[]>(
    () =>
      VERDICTS.map((v) => ({
        value: v,
        label: verdictLabel(v),
        count: facets?.verdict?.[v],
      })),
    [facets?.verdict],
  );

  const dispositionFilterOptions = React.useMemo<MultiSelectOption[]>(
    () => DISPOSITIONS.map((d) => ({ value: d, label: dispositionLabel(d) })),
    [],
  );

  function toggleSeverity(sev: string) {
    const next = new Set(parsed.severities);
    if (next.has(sev)) next.delete(sev);
    else next.add(sev);
    setParams({ severity: formatCsv([...next]) });
  }

  function resetAllFilters() {
    setSearchInput("");
    setTargetInput("");
    setParams({
      verdict: null,
      severity: null,
      category: null,
      disposition: null,
      target: null,
      q: null,
      manual: null,
      has_poc: null,
      has_secret: null,
      days: null,
      sort: null,
      page: null,
    });
  }

  // Active non-default filter chips.
  const chips = React.useMemo(() => {
    const list: Array<{ id: string; label: string; onRemove: () => void }> = [];
    if (parsed.verdictAll) {
      list.push({
        id: "verdict-all",
        label: `${t("Verdict")}: ${t("All")}`,
        onRemove: () => setParams({ verdict: null }),
      });
    } else if (parsed.verdicts.join(",") !== DEFAULT_VERDICT) {
      list.push({
        id: "verdict",
        label: `${t("Verdict")}: ${parsed.verdicts.map(verdictLabel).join(", ")}`,
        onRemove: () => setParams({ verdict: null }),
      });
    }
    for (const s of parsed.severities) {
      list.push({
        id: `sev-${s}`,
        label: `${t("Severity")}: ${severityLabel(s, policy)}`,
        onRemove: () => setParams({ severity: formatCsv(parsed.severities.filter((v) => v !== s)) }),
      });
    }
    for (const c of parsed.categories) {
      const opt = categoryOptions.find((o) => o.key === c);
      list.push({
        id: `cat-${c}`,
        label: `${t("Category")}: ${opt?.label ?? c}`,
        onRemove: () => setParams({ category: formatCsv(parsed.categories.filter((v) => v !== c)) }),
      });
    }
    for (const d of parsed.dispositions) {
      list.push({
        id: `disp-${d}`,
        label: `${t("Disposition")}: ${dispositionLabel(d)}`,
        onRemove: () => setParams({ disposition: formatCsv(parsed.dispositions.filter((v) => v !== d)) }),
      });
    }
    if (parsed.q) {
      list.push({
        id: "q",
        label: `${t("Keyword")}: ${parsed.q}`,
        onRemove: () => {
          setSearchInput("");
          setParams({ q: null });
        },
      });
    }
    if (parsed.target) {
      list.push({
        id: "target",
        label: `${t("Target")}: ${parsed.target}`,
        onRemove: () => {
          setTargetInput("");
          setParams({ target: null });
        },
      });
    }
    if (parsed.hasPoc) {
      list.push({
        id: "has_poc",
        label: parsed.hasPoc === "true" ? t("Has PoC") : t("No PoC"),
        onRemove: () => setParams({ has_poc: null }),
      });
    }
    if (parsed.hasSecret) {
      list.push({
        id: "has_secret",
        label: parsed.hasSecret === "true" ? t("Has secret") : t("No secret"),
        onRemove: () => setParams({ has_secret: null }),
      });
    }
    if (parsed.manual) {
      list.push({
        id: "manual",
        label: t("Manual rating"),
        onRemove: () => setParams({ manual: null }),
      });
    }
    if (parsed.days) {
      list.push({
        id: "days",
        label: daysLabel(parsed.days),
        onRemove: () => setParams({ days: null }),
      });
    }
    if (parsed.sort !== DEFAULT_SORT) {
      list.push({
        id: "sort",
        label: `${t("Sort")}: ${sortLabel(parsed.sort)}`,
        onRemove: () => setParams({ sort: null }),
      });
    }
    return list;
  }, [parsed, policy, categoryOptions, setParams]);

  const advancedCount =
    parsed.dispositions.length +
    (parsed.target ? 1 : 0) +
    (parsed.days ? 1 : 0) +
    (parsed.hasPoc ? 1 : 0) +
    (parsed.hasSecret ? 1 : 0) +
    (parsed.manual ? 1 : 0);

  const scopeCounts: Record<LootScope, number | undefined> = {
    vuln: facets?.vuln_total,
    credential: facets?.credential_total,
    all: facets ? (facets.vuln_total ?? 0) + (facets.credential_total ?? 0) : undefined,
  };

  return (
    <div className="grid gap-4">
      <PageHeader
        title={t("Findings")}
        description={t(
          "Server-paginated findings across all runs. Switch between verified vulnerabilities and credentials, filter precisely, and triage in bulk.",
        )}
        actions={
          <>
            <Button asChild variant="outline" size="sm">
              <Link href="/settings?tab=severity">
                <Settings2Icon />
                {t("Rating & category policy")}
              </Link>
            </Button>
            <Button
              type="button"
              variant="outline"
              size="sm"
              onClick={() => void handleExportMarkdown()}
              disabled={exporting || total === 0}
            >
              {exporting ? <Loader2Icon className="animate-spin" /> : <DownloadIcon />}
              {t("Export Markdown")}
            </Button>
            <Button
              type="button"
              variant="outline"
              size="sm"
              onClick={() => void lootSnap.refresh(true)}
              disabled={lootSnap.refreshing}
            >
              <RefreshCwIcon className={cn(lootSnap.refreshing && "animate-spin")} />
              {t("Refresh")}
            </Button>
          </>
        }
      />

      {/* Primary scope switcher: vuln (default) / credential / all */}
      <div className="flex flex-wrap items-center justify-between gap-2">
        <div
          role="tablist"
          aria-label={t("Findings scope")}
          className="bg-muted/40 inline-flex flex-wrap items-center gap-1 rounded-lg border p-1"
        >
          {SCOPES.map((s) => {
            const active = parsed.scope === s;
            const cnt = scopeCounts[s];
            return (
              <button
                key={s}
                role="tab"
                type="button"
                aria-selected={active}
                onClick={() => setParams({ scope: s === DEFAULT_SCOPE ? null : s })}
                className={cn(
                  "inline-flex items-center gap-1.5 rounded-md px-3 py-1.5 text-xs font-medium whitespace-nowrap transition-colors",
                  active
                    ? "bg-background text-foreground ring-border shadow-xs ring-1"
                    : "text-muted-foreground hover:text-foreground",
                )}
              >
                <span>{scopeLabel(s)}</span>
                <span className="font-mono text-[11px] tabular-nums opacity-75">{cnt !== undefined ? cnt : "—"}</span>
              </button>
            );
          })}
        </div>
        <span className="text-muted-foreground text-xs tabular-nums">{t("{total} matching", { total })}</span>
      </div>

      {/* Multi-select severity cards */}
      <div className="grid grid-cols-2 gap-2.5 sm:grid-cols-3 lg:grid-cols-5">
        {SEVERITIES.map((sev) => {
          const active = parsed.severities.includes(sev);
          const cnt = severityCounts?.[sev];
          return (
            <button
              key={sev}
              type="button"
              aria-pressed={active}
              onClick={() => toggleSeverity(sev)}
              className={cn(
                "flex items-center justify-between rounded-lg border px-3 py-2.5 text-left transition-all",
                active
                  ? "border-primary bg-primary/5 ring-primary/30 ring-1"
                  : "hover:border-muted-foreground/30 hover:bg-muted/30",
              )}
            >
              <div className="min-w-0">
                <p className="text-muted-foreground truncate text-xs">{severityLabel(sev, policy)}</p>
                <p className="mt-0.5 text-xl font-semibold tabular-nums sm:text-2xl">{cnt !== undefined ? cnt : "—"}</p>
              </div>
              <Badge variant="outline" className={cn("shrink-0 text-[10px]", severityBadgeClass[sev])}>
                {sev.slice(0, 3).toUpperCase()}
              </Badge>
            </button>
          );
        })}
      </div>

      {/* Filter toolbar + collapsible advanced panel */}
      <Collapsible open={moreOpen} onOpenChange={setMoreOpen} className="grid gap-2.5">
        <DataToolbar
          search={
            <div className="relative">
              <SearchIcon className="text-muted-foreground pointer-events-none absolute top-1/2 left-2.5 size-4 -translate-y-1/2" />
              <Input
                value={searchInput}
                onChange={(e) => setSearchInput(e.target.value)}
                placeholder={t("Search title, description, target, class…")}
                className="h-9 pr-8 pl-8 text-xs"
              />
              {searchInput && (
                <button
                  type="button"
                  aria-label={t("Clear search")}
                  onClick={() => {
                    setSearchInput("");
                    setParams({ q: null });
                  }}
                  className="text-muted-foreground hover:text-foreground absolute top-1/2 right-2 -translate-y-1/2"
                >
                  <XIcon className="size-3.5" />
                </button>
              )}
            </div>
          }
          filters={
            <>
              <MultiSelectPopover
                label={t("Verdict")}
                options={verdictFilterOptions}
                selected={parsed.verdicts}
                allMode={parsed.verdictAll}
                allModeLabel={t("All verdicts")}
                onSelectAllMode={() => setParams({ verdict: "all" })}
                onChange={(next) => {
                  if (next.length === 0) {
                    setParams({ verdict: "all" });
                  } else if (next.length === 1 && next[0] === DEFAULT_VERDICT) {
                    setParams({ verdict: null });
                  } else {
                    setParams({ verdict: formatCsv(next) });
                  }
                }}
              />
              <MultiSelectPopover
                label={t("Category")}
                options={categoryFilterOptions}
                selected={parsed.categories}
                onChange={(next) => setParams({ category: formatCsv(next) })}
              />
              <Select value={parsed.sort} onValueChange={(v) => setParams({ sort: v === DEFAULT_SORT ? null : v })}>
                <SelectTrigger className="h-9 w-36 shrink-0 text-xs" aria-label={t("Sort")}>
                  <SelectValue />
                </SelectTrigger>
                <SelectContent>
                  {SORTS.map((s) => (
                    <SelectItem key={s} value={s} className="text-xs">
                      {sortLabel(s)}
                    </SelectItem>
                  ))}
                </SelectContent>
              </Select>
              <CollapsibleTrigger asChild>
                <Button
                  type="button"
                  variant={moreOpen || advancedCount > 0 ? "secondary" : "outline"}
                  size="sm"
                  className="h-9 shrink-0 gap-1.5 text-xs"
                >
                  <SlidersHorizontalIcon className="size-3.5" />
                  {t("More filters")}
                  {advancedCount > 0 && (
                    <Badge variant="default" className="h-4.5 rounded-sm px-1.5 font-mono text-[10px] tabular-nums">
                      {advancedCount}
                    </Badge>
                  )}
                </Button>
              </CollapsibleTrigger>
            </>
          }
        />

        {/* Quick toggle pills */}
        <div className="flex flex-wrap items-center gap-1.5">
          <Button
            type="button"
            variant={parsed.hasPoc === "true" ? "secondary" : "outline"}
            size="xs"
            className={cn(
              "h-7 gap-1 rounded-full px-2.5 text-[11px]",
              parsed.hasPoc === "true" &&
                "border-emerald-500/40 bg-emerald-500/10 text-emerald-700 dark:text-emerald-300",
            )}
            onClick={() => setParams({ has_poc: parsed.hasPoc === "true" ? null : "true" })}
          >
            <Code2Icon className="size-3" />
            {t("Has PoC")}
          </Button>
          <Button
            type="button"
            variant={parsed.hasSecret === "true" ? "secondary" : "outline"}
            size="xs"
            className={cn(
              "h-7 gap-1 rounded-full px-2.5 text-[11px]",
              parsed.hasSecret === "true" && "border-amber-500/40 bg-amber-500/10 text-amber-700 dark:text-amber-300",
            )}
            onClick={() => setParams({ has_secret: parsed.hasSecret === "true" ? null : "true" })}
          >
            <KeyRoundIcon className="size-3" />
            {t("Has plaintext secret")}
          </Button>
          <Button
            type="button"
            variant={parsed.manual ? "secondary" : "outline"}
            size="xs"
            className={cn(
              "h-7 gap-1 rounded-full px-2.5 text-[11px]",
              parsed.manual && "border-primary/40 bg-primary/10 text-primary",
            )}
            onClick={() => setParams({ manual: parsed.manual ? null : "true" })}
          >
            <SparklesIcon className="size-3" />
            {t("Manual rating")}
          </Button>
          <Button
            type="button"
            variant={parsed.days === "7" ? "secondary" : "outline"}
            size="xs"
            className={cn(
              "h-7 gap-1 rounded-full px-2.5 text-[11px]",
              parsed.days === "7" && "border-sky-500/40 bg-sky-500/10 text-sky-700 dark:text-sky-300",
            )}
            onClick={() => setParams({ days: parsed.days === "7" ? null : "7" })}
          >
            <ClockIcon className="size-3" />
            {t("Last 7 days")}
          </Button>
        </div>

        {/* Collapsible advanced filter panel */}
        <CollapsibleContent>
          <div className="bg-muted/25 grid gap-3 rounded-lg border p-3.5 sm:grid-cols-2 lg:grid-cols-4">
            <div className="grid gap-1.5">
              <Label className="text-muted-foreground text-[11px]">{t("Disposition")}</Label>
              <MultiSelectPopover
                label={t("All dispositions")}
                options={dispositionFilterOptions}
                selected={parsed.dispositions}
                onChange={(next) => setParams({ disposition: formatCsv(next) })}
                className="w-full justify-between"
              />
            </div>

            <div className="grid gap-1.5">
              <Label htmlFor="findings-target-filter" className="text-muted-foreground text-[11px]">
                {t("Target host / substring")}
              </Label>
              <Input
                id="findings-target-filter"
                value={targetInput}
                onChange={(e) => setTargetInput(e.target.value)}
                placeholder="api.example.com"
                className="h-9 font-mono text-xs"
              />
            </div>

            <div className="grid gap-1.5">
              <Label className="text-muted-foreground text-[11px]">{t("Time range")}</Label>
              <Select
                value={parsed.days || "__any__"}
                onValueChange={(v) => setParams({ days: v === "__any__" ? null : v })}
              >
                <SelectTrigger className="h-9 w-full text-xs">
                  <SelectValue />
                </SelectTrigger>
                <SelectContent>
                  {DAY_OPTIONS.map((d) => (
                    <SelectItem key={d || "any"} value={d || "__any__"} className="text-xs">
                      {daysLabel(d)}
                    </SelectItem>
                  ))}
                </SelectContent>
              </Select>
            </div>

            <div className="grid gap-2">
              <Label className="text-muted-foreground text-[11px]">{t("Evidence flags")}</Label>
              <div className="grid gap-2">
                <div className="flex items-center justify-between gap-2 text-xs">
                  <span>{t("PoC filter")}</span>
                  <Select
                    value={parsed.hasPoc || "__any__"}
                    onValueChange={(v) => setParams({ has_poc: v === "__any__" ? null : v })}
                  >
                    <SelectTrigger className="h-7 w-28 text-xs">
                      <SelectValue />
                    </SelectTrigger>
                    <SelectContent>
                      <SelectItem value="__any__" className="text-xs">
                        {t("Any")}
                      </SelectItem>
                      <SelectItem value="true" className="text-xs">
                        {t("Has PoC")}
                      </SelectItem>
                      <SelectItem value="false" className="text-xs">
                        {t("No PoC")}
                      </SelectItem>
                    </SelectContent>
                  </Select>
                </div>
                <div className="flex items-center justify-between gap-2 text-xs">
                  <span>{t("Secret filter")}</span>
                  <Select
                    value={parsed.hasSecret || "__any__"}
                    onValueChange={(v) => setParams({ has_secret: v === "__any__" ? null : v })}
                  >
                    <SelectTrigger className="h-7 w-28 text-xs">
                      <SelectValue />
                    </SelectTrigger>
                    <SelectContent>
                      <SelectItem value="__any__" className="text-xs">
                        {t("Any")}
                      </SelectItem>
                      <SelectItem value="true" className="text-xs">
                        {t("Has secret")}
                      </SelectItem>
                      <SelectItem value="false" className="text-xs">
                        {t("No secret")}
                      </SelectItem>
                    </SelectContent>
                  </Select>
                </div>
                <div className="flex items-center justify-between gap-2 text-xs">
                  <Label htmlFor="findings-manual-switch" className="cursor-pointer font-normal">
                    {t("Manual rating only")}
                  </Label>
                  <Switch
                    id="findings-manual-switch"
                    checked={parsed.manual}
                    onCheckedChange={(checked) => setParams({ manual: checked ? "true" : null })}
                  />
                </div>
              </div>
            </div>
          </div>
        </CollapsibleContent>
      </Collapsible>

      {/* Active filter chips */}
      {chips.length > 0 && (
        <div className="flex flex-wrap items-center gap-1.5">
          <FilterIcon className="text-muted-foreground mr-0.5 size-3.5" />
          {chips.map((chip) => (
            <Badge key={chip.id} variant="secondary" className="gap-1 py-0.5 pr-1 pl-2 text-[11px] font-normal">
              <span className="max-w-48 truncate">{chip.label}</span>
              <button
                type="button"
                aria-label={t("Remove filter {label}", { label: chip.label })}
                onClick={chip.onRemove}
                className="hover:bg-foreground/10 rounded-sm p-0.5 transition-colors"
              >
                <XIcon className="size-3" />
              </button>
            </Badge>
          ))}
          <Button
            type="button"
            variant="ghost"
            size="xs"
            className="text-muted-foreground h-6 gap-1 text-[11px]"
            onClick={resetAllFilters}
          >
            <RotateCcwIcon className="size-3" />
            {t("Reset all filters")}
          </Button>
        </div>
      )}

      {/* Batch selection / sticky triage bar */}
      {items.length > 0 && (
        <div
          className={cn(
            "flex flex-wrap items-center justify-between gap-2 rounded-lg border px-3 py-2 text-xs transition-colors",
            selectedIds.size > 0
              ? "border-primary/40 bg-background/95 sticky top-2 z-20 shadow-sm backdrop-blur"
              : "bg-muted/20",
          )}
        >
          <div className="flex items-center gap-2.5">
            <Checkbox
              id="findings-select-page"
              checked={selectAllChecked}
              onCheckedChange={handleToggleSelectAll}
              aria-label={t("Select all on this page")}
            />
            <Label htmlFor="findings-select-page" className="cursor-pointer font-normal">
              {selectedIds.size > 0 ? (
                <span className="font-medium tabular-nums">{t("{count} selected", { count: selectedIds.size })}</span>
              ) : (
                <span className="text-muted-foreground">
                  {t("Select all on page ({count})", { count: items.length })}
                </span>
              )}
            </Label>
          </div>

          {selectedIds.size > 0 && (
            <div className="flex flex-wrap items-center gap-2">
              <span className="text-muted-foreground">{t("Set disposition to")}</span>
              <Select
                value={batchDisp}
                onValueChange={(v) => setBatchDisp(v as LootDisposition)}
                disabled={batchSaving}
              >
                <SelectTrigger className="h-7 w-32 text-xs" aria-label={t("Disposition")}>
                  <SelectValue />
                </SelectTrigger>
                <SelectContent>
                  {DISPOSITIONS.map((d) => (
                    <SelectItem key={d} value={d} className="text-xs">
                      {dispositionLabel(d)}
                    </SelectItem>
                  ))}
                </SelectContent>
              </Select>
              <Button type="button" size="xs" onClick={() => void handleBatchApply()} disabled={batchSaving}>
                {batchSaving ? <Loader2Icon className="animate-spin" /> : <CheckSquareIcon />}
                {t("Apply")}
              </Button>
              <Button
                type="button"
                variant="ghost"
                size="xs"
                onClick={() => setSelectedIds(new Set())}
                disabled={batchSaving}
              >
                {t("Clear")}
              </Button>
            </div>
          )}
        </div>
      )}

      {/* List state */}
      {lootSnap.error && !lootSnap.value && (
        <ListError error={lootSnap.error} onRetry={() => void lootSnap.refresh(true)} />
      )}
      {!lootSnap.value && lootSnap.refreshing && <ListSkeleton rows={6} />}
      {lootSnap.value && items.length === 0 && (
        <ListEmpty
          icon={<ShieldAlertIcon />}
          title={t("No matching findings")}
          description={
            chips.length > 0
              ? t("Try removing some filters or switching verdict to All verdicts.")
              : t("Findings discovered by your runs will appear here automatically.")
          }
          action={
            chips.length > 0 ? (
              <Button type="button" variant="outline" size="sm" onClick={resetAllFilters}>
                <RotateCcwIcon />
                {t("Reset all filters")}
              </Button>
            ) : undefined
          }
        />
      )}
      {items.length > 0 && (
        <div className="grid gap-2.5">
          {lootSnap.error && <ListError error={lootSnap.error} onRetry={() => void lootSnap.refresh(true)} />}
          {items.map((item) => (
            <FindingCard
              key={item.id}
              item={item}
              scope={parsed.scope}
              policy={policy}
              categoryOptions={categoryOptions}
              selected={selectedIds.has(item.id)}
              detail={detailCache[item.id]}
              detailLoading={Boolean(detailLoading[item.id])}
              detailError={detailErrors[item.id]}
              onToggleSelect={handleToggleSelect}
              onRequestDetail={handleRequestDetail}
              onUpdated={handleItemUpdated}
            />
          ))}
        </div>
      )}

      {/* Server-side pagination */}
      {(total > 0 || parsed.page > 1) && (
        <FindingsPagination
          page={parsed.page}
          pageSize={parsed.pageSize}
          total={total}
          onPageChange={(nextPage) => {
            setParams({ page: nextPage <= 1 ? null : String(nextPage) }, { resetPage: false });
            window.scrollTo({ top: 0, behavior: "smooth" });
          }}
          onPageSizeChange={(nextSize) => {
            setParams({ pageSize: nextSize === DEFAULT_PAGE_SIZE ? null : String(nextSize) });
          }}
        />
      )}
    </div>
  );
}
