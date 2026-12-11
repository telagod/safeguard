"use client";

import * as React from "react";

import Link from "next/link";

import {
  ArrowUpRightIcon,
  DownloadIcon,
  EyeIcon,
  EyeOffIcon,
  FlaskConicalIcon,
  Loader2Icon,
  PlayIcon,
  RefreshCwIcon,
  SearchIcon,
  ShieldCheckIcon,
} from "lucide-react";
import { toast } from "sonner";

import { CopyButton } from "@/components/copy-button";
import { FindingDeepenDialog, type FindingDeepenTarget } from "@/components/finding-deepen-dialog";
import { Badge } from "@/components/ui/badge";
import { Button } from "@/components/ui/button";
import { Card } from "@/components/ui/card";
import { Input } from "@/components/ui/input";
import { Select, SelectContent, SelectItem, SelectTrigger, SelectValue } from "@/components/ui/select";
import { t } from "@/i18n";
import { api } from "@/lib/api";
import { findingCategoryMeta, priorityTierClass } from "@/lib/finding-taxonomy-meta";
import { lootProviderMeta } from "@/lib/loot-providers";
import type { LootCategoryBucket, LootFunnelItem, LootFunnelResponse, LootProviderBucket, Task } from "@/lib/types";
import { cn } from "@/lib/utils";

type FunnelStage = "usable" | "live" | "unverified" | "rejected" | "all";

const LIVENESS_META = new Map<string, { label: () => string; badgeClass: string }>([
  [
    "live",
    {
      label: () => t("Live"),
      badgeClass: "border-emerald-500/40 bg-emerald-500/12 text-emerald-600 dark:text-emerald-300",
    },
  ],
  [
    "limited",
    {
      label: () => t("Quota limited"),
      badgeClass: "border-amber-500/40 bg-amber-500/12 text-amber-600 dark:text-amber-300",
    },
  ],
  [
    "observed",
    {
      label: () => t("Observed usable"),
      badgeClass: "border-sky-500/40 bg-sky-500/12 text-sky-600 dark:text-sky-300",
    },
  ],
  [
    "unverified",
    {
      label: () => t("Unverified"),
      badgeClass: "border-border bg-muted text-muted-foreground",
    },
  ],
  [
    "unreachable",
    {
      label: () => t("Unreachable"),
      badgeClass: "border-zinc-500/40 bg-zinc-500/10 text-zinc-600 dark:text-zinc-300",
    },
  ],
  [
    "exhausted",
    {
      label: () => t("Quota exhausted"),
      badgeClass: "border-orange-500/40 bg-orange-500/10 text-orange-600 dark:text-orange-300",
    },
  ],
  [
    "revoked",
    {
      label: () => t("Revoked / Dead"),
      badgeClass: "border-rose-500/40 bg-rose-500/10 text-rose-600 dark:text-rose-300",
    },
  ],
]);

function normalizeTier(tier?: string): "P0" | "P1" | "P2" | "P3" {
  switch ((tier ?? "").toUpperCase()) {
    case "P0":
      return "P0";
    case "P1":
      return "P1";
    case "P3":
      return "P3";
    default:
      return "P2";
  }
}

function livenessBadge(lv: string) {
  return (
    LIVENESS_META.get(lv.toLowerCase()) ?? {
      label: () => lv || t("Unverified"),
      badgeClass: "border-border bg-muted text-muted-foreground",
    }
  );
}

function stageCount(
  b: { usable: number; live: number; limited: number; unverified: number; rejected: number; total: number },
  stage: FunnelStage,
): number {
  switch (stage) {
    case "usable":
      return b.usable;
    case "live":
      return b.live + b.limited;
    case "unverified":
      return b.unverified;
    case "rejected":
      return b.rejected;
    default:
      return b.total;
  }
}

function triggerFileDownload(filename: string, content: string, mime: string) {
  const blob = new Blob([content], { type: mime });
  const url = URL.createObjectURL(blob);
  const a = document.createElement("a");
  a.href = url;
  a.download = filename;
  document.body.appendChild(a);
  a.click();
  a.remove();
  URL.revokeObjectURL(url);
}

export function BriefingsWorkbench() {
  const [data, setData] = React.useState<LootFunnelResponse | null>(null);
  const [tasks, setTasks] = React.useState<Task[]>([]);
  const [taskIdFilter, setTaskIdFilter] = React.useState<string>("all");
  const [stage, setStage] = React.useState<FunnelStage>("usable");
  const [selectedCategory, setSelectedCategory] = React.useState<string>("all");
  const [selectedProvider, setSelectedProvider] = React.useState<string>("all");
  const [searchInput, setSearchInput] = React.useState("");
  const [debouncedQuery, setDebouncedQuery] = React.useState("");
  const [loading, setLoading] = React.useState(true);
  const [sweeping, setSweeping] = React.useState(false);
  const [verifyingIds, setVerifyingIds] = React.useState<Set<number>>(() => new Set());
  const [revealedKeys, setRevealedKeys] = React.useState<Set<string>>(() => new Set());
  const [deepenTarget, setDeepenTarget] = React.useState<FindingDeepenTarget | null>(null);

  const stageTouchedRef = React.useRef(false);
  const sweepTimersRef = React.useRef<ReturnType<typeof setTimeout>[]>([]);

  React.useEffect(() => {
    const id = setTimeout(() => setDebouncedQuery(searchInput.trim()), 250);
    return () => clearTimeout(id);
  }, [searchInput]);

  React.useEffect(() => {
    api
      .tasks()
      .then((r) => setTasks(r.tasks ?? []))
      .catch(() => setTasks([]));
  }, []);

  React.useEffect(() => {
    return () => {
      for (const id of sweepTimersRef.current) clearTimeout(id);
      sweepTimersRef.current = [];
    };
  }, []);

  const load = React.useCallback(() => {
    setLoading(true);
    api
      .lootFunnel({
        task_id: taskIdFilter !== "all" ? Number(taskIdFilter) : undefined,
        stage,
        category: selectedCategory !== "all" ? selectedCategory : undefined,
        provider: selectedProvider !== "all" ? selectedProvider : undefined,
        q: debouncedQuery || undefined,
      })
      .then((res) => {
        setData(res);
        if (
          !stageTouchedRef.current &&
          stage === "usable" &&
          res.summary.usable_total === 0 &&
          res.summary.unique_items > 0
        ) {
          stageTouchedRef.current = true;
          setStage("all");
        }
      })
      .catch((e) => toast.error((e as Error).message))
      .finally(() => setLoading(false));
  }, [taskIdFilter, stage, selectedCategory, selectedProvider, debouncedQuery]);

  React.useEffect(() => {
    load();
  }, [load]);

  function selectStage(next: FunnelStage) {
    stageTouchedRef.current = true;
    setStage(next);
    setSelectedProvider("all");
  }

  function selectCategory(cat: string) {
    setSelectedCategory(cat);
    setSelectedProvider("all");
  }

  async function runSweep() {
    setSweeping(true);
    try {
      const tid = taskIdFilter !== "all" ? Number(taskIdFilter) : undefined;
      const res = await api.funnelSweep({ task_id: tid, include_inconclusive: true, limit: 200 });
      toast.success(
        t("Funnel sweep queued {queued} of {candidates} candidates", {
          queued: res.queued ?? 0,
          candidates: res.candidates ?? 0,
        }),
      );
      for (const old of sweepTimersRef.current) clearTimeout(old);
      sweepTimersRef.current = [setTimeout(() => load(), 1500), setTimeout(() => load(), 4500)];
    } catch (e) {
      toast.error((e as Error).message);
    } finally {
      setSweeping(false);
    }
  }

  async function reVerify(findingId: number) {
    setVerifyingIds((prev) => {
      const next = new Set(prev);
      next.add(findingId);
      return next;
    });
    try {
      const res = await api.verifyFinding(findingId);
      const verdict = res.run?.verdict ?? res.finding?.funnel_verdict ?? "inconclusive";
      toast.success(t("Verification completed: {verdict}", { verdict }));
      load();
    } catch (e) {
      toast.error((e as Error).message);
    } finally {
      setVerifyingIds((prev) => {
        const next = new Set(prev);
        next.delete(findingId);
        return next;
      });
    }
  }

  function toggleReveal(key: string) {
    setRevealedKeys((prev) => {
      const next = new Set(prev);
      if (next.has(key)) next.delete(key);
      else next.add(key);
      return next;
    });
  }

  const visibleCategories: LootCategoryBucket[] = React.useMemo(() => {
    return (data?.categories ?? []).filter((c) => stageCount(c, stage) > 0);
  }, [data?.categories, stage]);

  const visibleProviders: { category: string; bucket: LootProviderBucket }[] = React.useMemo(() => {
    const out: { category: string; bucket: LootProviderBucket }[] = [];
    const cats =
      selectedCategory === "all" ? visibleCategories : visibleCategories.filter((c) => c.category === selectedCategory);
    for (const c of cats) {
      for (const p of c.providers ?? []) {
        if (stageCount(p, stage) > 0) {
          out.push({ category: c.category, bucket: p });
        }
      }
    }
    return out;
  }, [visibleCategories, selectedCategory, stage]);

  const groupedItems = React.useMemo(() => {
    const byCat = new Map<string, Map<string, LootFunnelItem[]>>();
    for (const it of data?.items ?? []) {
      let provMap = byCat.get(it.category);
      if (!provMap) {
        provMap = new Map<string, LootFunnelItem[]>();
        byCat.set(it.category, provMap);
      }
      const list = provMap.get(it.provider) ?? [];
      list.push(it);
      provMap.set(it.provider, list);
    }
    const result: {
      category: string;
      total: number;
      groups: { provider: string; items: LootFunnelItem[] }[];
    }[] = [];
    const orderedCats = data?.categories?.map((c) => c.category) ?? [];
    for (const ck of orderedCats) {
      const pm = byCat.get(ck);
      if (!pm || pm.size === 0) continue;
      const groups: { provider: string; items: LootFunnelItem[] }[] = [];
      let catTotal = 0;
      for (const [prov, items] of pm.entries()) {
        groups.push({ provider: prov, items });
        catTotal += items.length;
      }
      groups.sort((a, b) => {
        const oa = lootProviderMeta(a.provider, ck).order;
        const ob = lootProviderMeta(b.provider, ck).order;
        if (oa !== ob) return oa - ob;
        return b.items.length - a.items.length;
      });
      result.push({ category: ck, total: catTotal, groups });
      byCat.delete(ck);
    }
    for (const [ck, pm] of byCat.entries()) {
      const groups: { provider: string; items: LootFunnelItem[] }[] = [];
      let catTotal = 0;
      for (const [prov, items] of pm.entries()) {
        groups.push({ provider: prov, items });
        catTotal += items.length;
      }
      result.push({ category: ck, total: catTotal, groups });
    }
    return result;
  }, [data?.items, data?.categories]);

  function exportClean(format: "txt" | "json") {
    const items = data?.items ?? [];
    if (items.length === 0) {
      toast.info(t("Nothing to export in the current view"));
      return;
    }
    const stamp = new Date().toISOString().slice(0, 19).replace(/[:T]/g, "-");
    if (format === "json") {
      const payload = items.map((it) => ({
        category: it.category,
        provider: it.provider,
        value_tier: it.value_tier,
        liveness: it.liveness,
        secret: it.secret_plain || undefined,
        target: it.target || undefined,
        metric: it.metric || undefined,
        verify_cmd: it.verify_cmd || undefined,
        finding_ids: it.finding_ids,
      }));
      triggerFileDownload(`loot-funnel-${stamp}.json`, JSON.stringify(payload, null, 2), "application/json");
      return;
    }
    const lines: string[] = [];
    for (const catGroup of groupedItems) {
      const cmeta = findingCategoryMeta(catGroup.category);
      lines.push(`=== ${cmeta.label} (${catGroup.total}) ===`);
      for (const pg of catGroup.groups) {
        const pmeta = lootProviderMeta(pg.provider, catGroup.category);
        lines.push(`[${pmeta.label}]`);
        for (const it of pg.items) {
          const val = it.secret_plain || it.target || it.finding_name;
          const metaPart = [it.value_tier, it.liveness, it.metric].filter(Boolean).join(" | ");
          const refs = it.finding_ids.map((id) => `#${id}`).join(",");
          lines.push(`- ${val}  [${metaPart}]  (${refs})`);
        }
        lines.push("");
      }
    }
    triggerFileDownload(`loot-funnel-${stamp}.txt`, lines.join("\n"), "text/plain;charset=utf-8");
  }

  const summary = data?.summary;
  const stageCards: { key: FunnelStage; label: string; count: number; tone: string }[] = [
    {
      key: "usable",
      label: t("Usable Loot"),
      count: summary?.usable_total ?? 0,
      tone: "border-emerald-500/35 bg-emerald-500/8 text-emerald-700 dark:text-emerald-300",
    },
    {
      key: "live",
      label: t("Verified Live"),
      count: (summary?.verified_live ?? 0) + (summary?.verified_limited ?? 0),
      tone: "border-sky-500/35 bg-sky-500/8 text-sky-700 dark:text-sky-300",
    },
    {
      key: "unverified",
      label: t("Pending Probe"),
      count: summary?.unverified ?? 0,
      tone: "border-amber-500/35 bg-amber-500/8 text-amber-700 dark:text-amber-300",
    },
    {
      key: "rejected",
      label: t("Rejected / Dead"),
      count: summary?.rejected_dead ?? 0,
      tone: "border-rose-500/30 bg-rose-500/8 text-rose-700 dark:text-rose-300",
    },
  ];

  return (
    <div className="space-y-4 pb-8">
      {/* Compact Header & Toolbar */}
      <div className="flex flex-col gap-3 lg:flex-row lg:items-center lg:justify-between">
        <div>
          <h1 className="flex items-center gap-2 font-semibold text-xl">
            <ShieldCheckIcon className="size-5 text-emerald-500" />
            {t("Verified Loot Funnel")}
          </h1>
          <p className="mt-0.5 text-muted-foreground text-xs">
            {summary
              ? t("{total} findings → {usable} usable · {pending} pending · {filtered} dead or noise filtered", {
                  total: summary.total_findings,
                  usable: summary.usable_total,
                  pending: summary.unverified,
                  filtered: summary.rejected_dead + summary.excluded_noise,
                })
              : t("Categorized credentials, AI keys, endpoints and verified weaknesses grouped by vendor")}
          </p>
        </div>

        <div className="flex flex-wrap items-center gap-2">
          <div className="relative w-52">
            <SearchIcon className="pointer-events-none absolute top-2.5 left-2.5 size-3.5 text-muted-foreground" />
            <Input
              value={searchInput}
              onChange={(e) => setSearchInput(e.target.value)}
              placeholder={t("Filter vendor, key, host, #id...")}
              className="h-8 pl-8 text-xs"
            />
          </div>

          <Select value={taskIdFilter} onValueChange={setTaskIdFilter}>
            <SelectTrigger className="h-8 w-44 text-xs">
              <SelectValue placeholder={t("All tasks")} />
            </SelectTrigger>
            <SelectContent>
              <SelectItem value="all">{t("All tasks")}</SelectItem>
              {tasks.map((tk) => (
                <SelectItem key={tk.id} value={String(tk.id)}>
                  #{tk.id} {tk.name || tk.description}
                </SelectItem>
              ))}
            </SelectContent>
          </Select>

          <Button size="sm" onClick={runSweep} disabled={sweeping}>
            {sweeping ? <Loader2Icon className="size-3.5 animate-spin" /> : <PlayIcon className="size-3.5" />}
            {t("Run Funnel Sweep")}
          </Button>

          <Button size="sm" variant="outline" onClick={() => exportClean("txt")}>
            <DownloadIcon className="size-3.5" />
            TXT
          </Button>
          <Button size="sm" variant="outline" onClick={() => exportClean("json")}>
            <DownloadIcon className="size-3.5" />
            JSON
          </Button>

          <Button size="sm" variant="ghost" onClick={load} disabled={loading} title={t("Refresh")}>
            <RefreshCwIcon className={cn("size-3.5", loading && "animate-spin")} />
          </Button>
        </div>
      </div>

      {/* Funnel Stage Filter Bar */}
      <div className="grid grid-cols-2 gap-2.5 sm:grid-cols-5">
        {stageCards.map((sc) => {
          const active = stage === sc.key;
          return (
            <button
              key={sc.key}
              type="button"
              onClick={() => selectStage(sc.key)}
              className={cn(
                "flex items-center justify-between rounded-lg border px-3 py-2 text-left transition-all",
                active ? `${sc.tone} ring-1 ring-current/35` : "border-border bg-card hover:bg-muted/40",
              )}
            >
              <div>
                <div className="text-[11px] font-medium text-muted-foreground">{sc.label}</div>
                <div className="font-mono font-semibold text-lg leading-tight">{sc.count}</div>
              </div>
              {sc.key === "rejected" && (summary?.excluded_noise ?? 0) > 0 && (
                <span className="text-[10px] text-muted-foreground">
                  +{summary?.excluded_noise} {t("noise")}
                </span>
              )}
            </button>
          );
        })}
        <button
          type="button"
          onClick={() => selectStage("all")}
          className={cn(
            "flex items-center justify-between rounded-lg border px-3 py-2 text-left transition-all",
            stage === "all"
              ? "border-primary/45 bg-primary/10 text-primary ring-1 ring-primary/25"
              : "border-border bg-card hover:bg-muted/40",
          )}
        >
          <div>
            <div className="text-[11px] font-medium text-muted-foreground">{t("All Candidates")}</div>
            <div className="font-mono font-semibold text-lg leading-tight">{summary?.unique_items ?? 0}</div>
          </div>
          {(summary?.with_poe ?? 0) > 0 && (
            <span className="text-[10px] text-muted-foreground">POE {summary?.with_poe}</span>
          )}
        </button>
      </div>

      {/* Layer 1: Top-Level Categories */}
      <div className="flex flex-wrap items-center gap-1.5">
        <button
          type="button"
          onClick={() => selectCategory("all")}
          className={cn(
            "inline-flex items-center gap-1.5 rounded-md border px-2.5 py-1 text-xs font-medium transition-colors",
            selectedCategory === "all"
              ? "border-primary bg-primary text-primary-foreground"
              : "border-border bg-card text-muted-foreground hover:bg-muted/60",
          )}
        >
          {t("All Categories")}
          <span className="font-mono text-[11px] opacity-80">{data?.total_items ?? 0}</span>
        </button>

        {visibleCategories.map((c) => {
          const meta = findingCategoryMeta(c.category);
          const count = stageCount(c, stage);
          const active = selectedCategory === c.category;
          return (
            <button
              key={c.category}
              type="button"
              onClick={() => selectCategory(c.category)}
              className={cn(
                "inline-flex items-center gap-1.5 rounded-md border px-2.5 py-1 text-xs font-medium transition-colors",
                active ? `${meta.badgeClass} ring-1 ring-current/30` : "border-border bg-card hover:bg-muted/60",
              )}
            >
              <span>{meta.label}</span>
              <span className="font-mono text-[11px] opacity-80">{count}</span>
            </button>
          );
        })}
      </div>

      {/* Layer 2: Vendor / Provider Pills */}
      {visibleProviders.length > 0 && (
        <div className="flex flex-wrap items-center gap-1.5 rounded-md border bg-muted/20 px-2.5 py-2">
          <button
            type="button"
            onClick={() => setSelectedProvider("all")}
            className={cn(
              "rounded px-2 py-0.5 text-xs font-medium transition-colors",
              selectedProvider === "all" ? "bg-foreground text-background" : "text-muted-foreground hover:bg-muted",
            )}
          >
            {t("All Vendors")}
          </button>
          {visibleProviders.map(({ category, bucket }) => {
            const pmeta = lootProviderMeta(bucket.provider, category);
            const active = selectedProvider === bucket.provider;
            const cnt = stageCount(bucket, stage);
            return (
              <button
                key={`${category}:${bucket.provider}`}
                type="button"
                onClick={() => setSelectedProvider(active ? "all" : bucket.provider)}
                className={cn(
                  "inline-flex items-center gap-1 rounded border px-2 py-0.5 text-xs font-medium transition-colors",
                  active
                    ? `${pmeta.badgeClass} ring-1 ring-current/30`
                    : "border-border/70 bg-background hover:bg-muted/60",
                )}
              >
                <span>{pmeta.label}</span>
                <span className="font-mono text-[10px] opacity-75">{cnt}</span>
              </button>
            );
          })}
        </div>
      )}

      {/* Categorized & Vendor-Grouped Result Tables */}
      {loading && !data ? (
        <Card className="p-8 text-center text-muted-foreground text-sm">
          <Loader2Icon className="mx-auto mb-2 size-5 animate-spin" />
          {t("Loading loot funnel...")}
        </Card>
      ) : groupedItems.length === 0 ? (
        <Card className="p-8 text-center text-muted-foreground text-sm">
          {t("No matching items in this funnel stage. Try switching stage filters or running a Funnel Sweep.")}
        </Card>
      ) : (
        <div className="space-y-5">
          {groupedItems.map((catGroup) => {
            const cmeta = findingCategoryMeta(catGroup.category);
            return (
              <section key={catGroup.category} className="space-y-2.5">
                <div className="flex items-center gap-2 border-b pb-1.5">
                  <Badge variant="outline" className={cn("font-medium text-xs", cmeta.badgeClass)}>
                    {cmeta.label}
                  </Badge>
                  <span className="font-mono text-muted-foreground text-xs">{catGroup.total}</span>
                </div>

                <div className="space-y-3">
                  {catGroup.groups.map((pg) => {
                    const pmeta = lootProviderMeta(pg.provider, catGroup.category);
                    const vendorSecrets = pg.items.map((it) => it.secret_plain).filter((s): s is string => Boolean(s));
                    const liveCnt = pg.items.filter((i) => i.liveness === "live" || i.liveness === "limited").length;
                    return (
                      <Card key={`${catGroup.category}:${pg.provider}`} className="overflow-hidden">
                        <div className="flex flex-wrap items-center justify-between gap-2 border-b bg-muted/25 px-3 py-1.5">
                          <div className="flex items-center gap-2">
                            <Badge variant="outline" className={cn("font-semibold text-xs", pmeta.badgeClass)}>
                              {pmeta.label}
                            </Badge>
                            <span className="font-mono text-xs text-muted-foreground">{pg.items.length}</span>
                            {liveCnt > 0 && (
                              <span className="text-[11px] font-medium text-emerald-600 dark:text-emerald-300">
                                {liveCnt} {t("verified")}
                              </span>
                            )}
                          </div>
                          {vendorSecrets.length > 1 && (
                            <CopyButton
                              text={vendorSecrets.join("\n")}
                              label={t("Copy {count} Keys", { count: vendorSecrets.length })}
                              size="sm"
                              variant="ghost"
                              className="h-6 px-2 text-[11px]"
                            />
                          )}
                        </div>

                        <div className="divide-y">
                          {pg.items.map((it) => {
                            const lv = livenessBadge(it.liveness);
                            const isSecret = Boolean(it.secret_plain);
                            const revealed = revealedKeys.has(it.dedup_key);
                            const displayValue = isSecret
                              ? revealed
                                ? it.secret_plain
                                : it.secret_masked || it.secret_plain
                              : it.target || it.finding_name;
                            const isVerifying = verifyingIds.has(it.finding_id);
                            return (
                              <div
                                key={it.dedup_key}
                                className="flex flex-col gap-2 px-3 py-2 text-xs md:flex-row md:items-center md:justify-between"
                              >
                                <div className="flex min-w-0 flex-1 flex-wrap items-center gap-2">
                                  <Badge
                                    variant="outline"
                                    className={cn(
                                      "shrink-0 font-mono text-[10px]",
                                      priorityTierClass(normalizeTier(it.value_tier)),
                                    )}
                                  >
                                    {normalizeTier(it.value_tier)}
                                  </Badge>
                                  <Badge variant="outline" className={cn("shrink-0 text-[10px]", lv.badgeClass)}>
                                    {lv.label()}
                                  </Badge>

                                  <div className="flex min-w-0 max-w-full items-center gap-1">
                                    <code className="max-w-md truncate rounded bg-muted px-1.5 py-0.5 font-mono text-[11px] select-all">
                                      {displayValue}
                                    </code>
                                    {isSecret && (
                                      <Button
                                        type="button"
                                        size="icon-sm"
                                        variant="ghost"
                                        className="size-6 shrink-0"
                                        onClick={() => toggleReveal(it.dedup_key)}
                                        title={revealed ? t("Mask") : t("Reveal")}
                                      >
                                        {revealed ? <EyeOffIcon className="size-3" /> : <EyeIcon className="size-3" />}
                                      </Button>
                                    )}
                                    <CopyButton
                                      text={it.secret_plain || it.target || it.finding_name}
                                      label=""
                                      size="sm"
                                      variant="ghost"
                                      className="h-6 px-1.5"
                                    />
                                  </div>

                                  {isSecret && it.target && (
                                    <span className="max-w-56 truncate font-mono text-[11px] text-muted-foreground">
                                      @ {it.target}
                                    </span>
                                  )}
                                  {!isSecret && it.target && it.finding_name && it.target !== it.finding_name && (
                                    <span className="max-w-60 truncate text-[11px] text-muted-foreground">
                                      {it.finding_name}
                                    </span>
                                  )}

                                  {it.metric && (
                                    <Badge variant="secondary" className="max-w-xs truncate font-normal text-[10px]">
                                      {it.metric}
                                    </Badge>
                                  )}
                                </div>

                                <div className="flex shrink-0 flex-wrap items-center gap-1">
                                  {it.verify_cmd && (
                                    <CopyButton
                                      text={it.verify_cmd}
                                      label={t("Verify Cmd")}
                                      size="sm"
                                      variant="outline"
                                      className="h-6 px-2 text-[11px]"
                                    />
                                  )}
                                  <Button
                                    size="sm"
                                    variant="ghost"
                                    className="h-6 px-2 text-[11px]"
                                    disabled={isVerifying}
                                    onClick={() => reVerify(it.finding_id)}
                                  >
                                    {isVerifying ? (
                                      <Loader2Icon className="size-3 animate-spin" />
                                    ) : (
                                      <RefreshCwIcon className="size-3" />
                                    )}
                                    {t("Verify")}
                                  </Button>
                                  <Button
                                    size="sm"
                                    variant="ghost"
                                    className="h-6 px-2 text-[11px]"
                                    onClick={() =>
                                      setDeepenTarget({
                                        finding_id: String(it.finding_id),
                                        task_id: it.task_id ? String(it.task_id) : undefined,
                                        name: it.finding_name,
                                        vulnclass: it.vulnclass,
                                        finding_category: it.category,
                                      })
                                    }
                                  >
                                    <FlaskConicalIcon className="size-3" />
                                    {t("Deepen")}
                                  </Button>

                                  <div className="flex items-center gap-0.5 pl-1">
                                    {it.finding_ids.slice(0, 3).map((fid) => (
                                      <Link
                                        key={fid}
                                        href={`/function/findings/detail?id=${fid}`}
                                        className="inline-flex items-center gap-0.5 rounded border border-border/60 bg-muted/40 px-1.5 py-0.5 font-mono text-[10px] text-primary hover:underline"
                                      >
                                        #{fid}
                                        <ArrowUpRightIcon className="size-2.5" />
                                      </Link>
                                    ))}
                                    {it.finding_ids.length > 3 && (
                                      <span className="px-1 font-mono text-[10px] text-muted-foreground">
                                        +{it.finding_ids.length - 3}
                                      </span>
                                    )}
                                  </div>
                                </div>
                              </div>
                            );
                          })}
                        </div>
                      </Card>
                    );
                  })}
                </div>
              </section>
            );
          })}
        </div>
      )}

      <FindingDeepenDialog
        open={deepenTarget !== null}
        finding={deepenTarget}
        onOpenChange={(open) => {
          if (!open) setDeepenTarget(null);
        }}
        onSuccess={() => load()}
      />
    </div>
  );
}
