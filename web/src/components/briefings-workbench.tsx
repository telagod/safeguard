"use client";

import * as React from "react";

import Link from "next/link";
import { useRouter, useSearchParams } from "next/navigation";

import {
  ActivityIcon,
  ArrowUpRightIcon,
  BotIcon,
  ChevronDownIcon,
  ChevronUpIcon,
  DownloadIcon,
  EyeIcon,
  EyeOffIcon,
  FlaskConicalIcon,
  GaugeIcon,
  Loader2Icon,
  MessageSquareIcon,
  PlayIcon,
  RefreshCwIcon,
  SearchIcon,
  ShieldCheckIcon,
  TerminalIcon,
  WalletIcon,
  XIcon,
} from "lucide-react";
import { toast } from "sonner";

import { CopyButton } from "@/components/copy-button";
import { FindingDeepenDialog, type FindingDeepenTarget } from "@/components/finding-deepen-dialog";
import { PlaintextNotice } from "@/components/plaintext-notice";
import { Badge } from "@/components/ui/badge";
import { Button } from "@/components/ui/button";
import { Card } from "@/components/ui/card";
import { Input } from "@/components/ui/input";
import { Select, SelectContent, SelectItem, SelectTrigger, SelectValue } from "@/components/ui/select";
import { t } from "@/i18n";
import { api } from "@/lib/api";
import { findingCategoryMeta, priorityTierClass } from "@/lib/finding-taxonomy-meta";
import { lootLivenessBadge, lootOriginBadge, normalizeLootTier } from "@/lib/loot-meta";
import { lootProviderMeta } from "@/lib/loot-providers";
import type { LootCategoryBucket, LootFunnelItem, LootFunnelResponse, LootProviderBucket, Task } from "@/lib/types";
import { cn } from "@/lib/utils";

type FunnelStage = "usable" | "live" | "unverified" | "rejected" | "all";

const VALID_FUNNEL_STAGES = new Set<FunnelStage>(["usable", "live", "unverified", "rejected", "all"]);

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
  const router = useRouter();
  const searchParams = useSearchParams();
  const rawFindingParam = searchParams.get("finding_id") ?? "";
  const rawTaskParam = searchParams.get("task_id") ?? "";
  const rawStageParam = searchParams.get("stage") ?? "";
  const rawCategoryParam = searchParams.get("category") ?? "";
  const rawProviderParam = searchParams.get("provider") ?? "";
  const rawOriginParam = searchParams.get("origin") ?? "";
  const rawQueryParam = searchParams.get("q") ?? "";
  const initFindingId = /^\d+$/.test(rawFindingParam) && Number(rawFindingParam) > 0 ? rawFindingParam : "";
  const initTaskId = /^\d+$/.test(rawTaskParam) ? rawTaskParam : "all";
  const initStage: FunnelStage = VALID_FUNNEL_STAGES.has(rawStageParam as FunnelStage)
    ? (rawStageParam as FunnelStage)
    : initFindingId
      ? "all"
      : "usable";

  const [data, setData] = React.useState<LootFunnelResponse | null>(null);
  const [tasks, setTasks] = React.useState<Task[]>([]);
  const [findingIdFilter, setFindingIdFilter] = React.useState<string>(initFindingId);
  const [taskIdFilter, setTaskIdFilter] = React.useState<string>(initTaskId);
  const [stage, setStage] = React.useState<FunnelStage>(initStage);
  const [selectedCategory, setSelectedCategory] = React.useState<string>(rawCategoryParam || "all");
  const [selectedProvider, setSelectedProvider] = React.useState<string>(rawProviderParam || "all");
  const [selectedOrigin, setSelectedOrigin] = React.useState<string>(rawOriginParam || "all");
  const [searchInput, setSearchInput] = React.useState(rawQueryParam);
  const [debouncedQuery, setDebouncedQuery] = React.useState(rawQueryParam.trim());
  const [loading, setLoading] = React.useState(true);
  const [sweeping, setSweeping] = React.useState(false);
  const [chattingKey, setChattingKey] = React.useState<string | null>(null);
  const [pendingKeys, setPendingKeys] = React.useState<Set<string>>(() => new Set());
  const [revealedKeys, setRevealedKeys] = React.useState<Set<string>>(() => new Set());
  const [expandedProofs, setExpandedProofs] = React.useState<Set<string>>(() => new Set());
  const [deepenTarget, setDeepenTarget] = React.useState<FindingDeepenTarget | null>(null);

  const stageTouchedRef = React.useRef(Boolean(rawStageParam || initFindingId));
  const searchKey = searchParams.toString();
  const prevSearchKeyRef = React.useRef(searchKey);

  React.useEffect(() => {
    if (prevSearchKeyRef.current === searchKey) return;
    prevSearchKeyRef.current = searchKey;
    const fRaw = searchParams.get("finding_id") ?? "";
    const fNext = /^\d+$/.test(fRaw) && Number(fRaw) > 0 ? fRaw : "";
    const tRaw = searchParams.get("task_id") ?? "";
    const tNext = /^\d+$/.test(tRaw) ? tRaw : "all";
    const sRaw = searchParams.get("stage") ?? "";
    const cRaw = searchParams.get("category") ?? "";
    const pRaw = searchParams.get("provider") ?? "";
    const oRaw = searchParams.get("origin") ?? "";
    const qRaw = searchParams.get("q") ?? "";
    setFindingIdFilter(fNext);
    setTaskIdFilter(tNext);
    if (VALID_FUNNEL_STAGES.has(sRaw as FunnelStage)) {
      stageTouchedRef.current = true;
      setStage(sRaw as FunnelStage);
    } else if (fNext) {
      stageTouchedRef.current = true;
      setStage("all");
    }
    setSelectedCategory(cRaw || "all");
    setSelectedProvider(pRaw || "all");
    setSelectedOrigin(oRaw || "all");
    setSearchInput(qRaw);
    setDebouncedQuery(qRaw.trim());
  }, [searchKey, searchParams]);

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

  const load = React.useCallback(
    (silent = false) => {
      if (!silent) setLoading(true);
      api
        .lootFunnel({
          task_id: taskIdFilter !== "all" ? Number(taskIdFilter) : undefined,
          finding_id: findingIdFilter ? Number(findingIdFilter) : undefined,
          stage,
          category: selectedCategory !== "all" ? selectedCategory : undefined,
          provider: selectedProvider !== "all" ? selectedProvider : undefined,
          origin: selectedOrigin !== "all" ? selectedOrigin : undefined,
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
        .finally(() => {
          if (!silent) setLoading(false);
        });
    },
    [taskIdFilter, findingIdFilter, stage, selectedCategory, selectedProvider, selectedOrigin, debouncedQuery],
  );

  React.useEffect(() => {
    load(false);
  }, [load]);

  const queueTotal = (data?.agent_queue?.running ?? 0) + (data?.agent_queue?.queued ?? 0);
  React.useEffect(() => {
    if (queueTotal <= 0 && pendingKeys.size === 0) return;
    const timer = setInterval(() => {
      load(true);
    }, 3500);
    return () => clearInterval(timer);
  }, [queueTotal, pendingKeys.size, load]);

  function selectStage(next: FunnelStage) {
    stageTouchedRef.current = true;
    setStage(next);
    setSelectedProvider("all");
  }

  function selectCategory(cat: string) {
    setSelectedCategory(cat);
    setSelectedProvider("all");
  }

  function selectOrigin(origin: string) {
    setSelectedOrigin(origin);
    setSelectedProvider("all");
  }

  async function runAgentSweep() {
    setSweeping(true);
    try {
      const tid = taskIdFilter !== "all" ? Number(taskIdFilter) : undefined;
      const res = await api.sweepLootWithAgent({
        task_id: tid,
        stage,
        category: selectedCategory !== "all" ? selectedCategory : undefined,
        provider: selectedProvider !== "all" ? selectedProvider : undefined,
        limit: 30,
      });
      toast.success(
        t("Agent verification queued {queued} of {candidates} candidates", {
          queued: res.queued ?? 0,
          candidates: res.candidates ?? 0,
        }),
      );
      load(true);
    } catch (e) {
      toast.error((e as Error).message);
    } finally {
      setSweeping(false);
    }
  }

  async function verifyWithAgent(it: LootFunnelItem) {
    setPendingKeys((prev) => {
      const next = new Set(prev);
      next.add(it.dedup_key);
      return next;
    });
    try {
      const res = await api.verifyLootItem({
        finding_id: it.finding_id,
        secret_sha16: it.secret_sha16 ? it.secret_sha16 : undefined,
        dedup_key: it.dedup_key,
        mode: "agent",
      });
      toast.success(
        t("Agent verification {status}", {
          status: res.status || "queued",
        }),
        res.conversation_id
          ? {
              action: {
                label: t("View session"),
                onClick: () => router.push(`/chat?c=${res.conversation_id}`),
              },
            }
          : undefined,
      );
      load(true);
    } catch (e) {
      toast.error((e as Error).message);
    } finally {
      setPendingKeys((prev) => {
        const next = new Set(prev);
        next.delete(it.dedup_key);
        return next;
      });
    }
  }

  async function openFindingChat(it: LootFunnelItem) {
    setChattingKey(it.dedup_key);
    try {
      const res = await api.startFindingChat(it.finding_id, {
        secret_sha16: it.secret_sha16 ? it.secret_sha16 : undefined,
        dedup_key: it.dedup_key,
      });
      router.push(`/chat?c=${res.conversation.id}`);
    } catch (e) {
      toast.error((e as Error).message);
    } finally {
      setChattingKey((prev) => (prev === it.dedup_key ? null : prev));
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

  function toggleProof(key: string) {
    setExpandedProofs((prev) => {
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
        origin: it.origin || undefined,
        value_tier: it.value_tier,
        liveness: it.liveness,
        billing_tier: it.billing_tier || undefined,
        actual_concurrency: it.actual_concurrency || undefined,
        actual_request: it.actual_request || undefined,
        actual_response: it.actual_response || undefined,
        secret: it.secret_plain || undefined,
        target: it.target || undefined,
        metric: it.metric || undefined,
        verify_cmd: it.verify_cmd || undefined,
        verified_by: it.verified_by || undefined,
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
          const metaPart = [
            it.value_tier,
            it.liveness,
            it.billing_tier || it.metric,
            it.actual_concurrency,
            it.actual_request,
          ]
            .filter(Boolean)
            .join(" | ");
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
          <div className="flex flex-wrap items-center gap-2">
            <h1 className="flex items-center gap-2 font-semibold text-xl">
              <ShieldCheckIcon className="size-5 text-emerald-500" />
              {t("Verified Loot Funnel")}
            </h1>
            {queueTotal > 0 && (
              <Badge
                variant="outline"
                className="gap-1.5 border-sky-500/40 bg-sky-500/10 text-sky-600 text-xs dark:text-sky-300"
              >
                <Loader2Icon className="size-3 animate-spin" />
                {t("Agent verifying: {running} running · {queued} queued", {
                  running: data?.agent_queue?.running ?? 0,
                  queued: data?.agent_queue?.queued ?? 0,
                })}
              </Badge>
            )}
          </div>
          <p className="mt-0.5 text-muted-foreground text-xs">
            {summary
              ? t("{total} findings → {usable} usable · {pending} pending · {filtered} dead or noise filtered", {
                  total: summary.total_findings,
                  usable: summary.usable_total,
                  pending: summary.unverified,
                  filtered: summary.rejected_dead + summary.excluded_noise,
                })
              : t(
                  "Agent-verified credentials and surfaces tagged with billing tier, concurrency, and real request proofs",
                )}
          </p>
          {summary && (
            <p className="mt-0.5 text-[11px] text-muted-foreground">
              {t("{official} official keys · {gateway} gateway/platform keys", {
                official: summary.official_keys ?? 0,
                gateway: summary.gateway_keys ?? 0,
              })}
            </p>
          )}
        </div>

        <div className="flex flex-wrap items-center gap-2">
          {findingIdFilter && (
            <Badge variant="secondary" className="h-8 gap-1.5 px-2.5 text-xs">
              <span>{t("Finding #{id}", { id: findingIdFilter })}</span>
              <button
                type="button"
                onClick={() => setFindingIdFilter("")}
                className="rounded-sm opacity-70 hover:opacity-100"
                aria-label={t("Clear finding filter")}
              >
                <XIcon className="size-3" />
              </button>
            </Badge>
          )}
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

          <Button size="sm" onClick={runAgentSweep} disabled={sweeping}>
            {sweeping ? <Loader2Icon className="size-3.5 animate-spin" /> : <PlayIcon className="size-3.5" />}
            {t("Agent Verify Sweep")}
          </Button>

          <Button size="sm" variant="outline" onClick={() => exportClean("txt")}>
            <DownloadIcon className="size-3.5" />
            TXT
          </Button>
          <Button size="sm" variant="outline" onClick={() => exportClean("json")}>
            <DownloadIcon className="size-3.5" />
            JSON
          </Button>

          <Button size="sm" variant="ghost" onClick={() => load(false)} disabled={loading} title={t("Refresh")}>
            <RefreshCwIcon className={cn("size-3.5", loading && "animate-spin")} />
          </Button>
        </div>
      </div>

      <PlaintextNotice />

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

      {/* Origin Separation: official vendor keys vs self-hosted gateways/platforms */}
      <div className="flex flex-wrap items-center gap-1.5">
        {["all", "official", "gateway", "agent_platform", "cloud_iam"].map((origin) => {
          const active = selectedOrigin === origin;
          const label = origin === "all" ? t("All Origins") : lootOriginBadge(origin).label();
          const tone =
            origin === "all"
              ? active
                ? "border-primary bg-primary text-primary-foreground"
                : "border-border bg-card text-muted-foreground hover:bg-muted/60"
              : active
                ? `${lootOriginBadge(origin).badgeClass} ring-1 ring-current/30`
                : "border-border bg-card text-muted-foreground hover:bg-muted/60";
          return (
            <button
              key={origin}
              type="button"
              onClick={() => selectOrigin(origin)}
              className={cn("rounded-md border px-2.5 py-1 text-xs font-medium transition-colors", tone)}
            >
              {label}
            </button>
          );
        })}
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
          {t("No matching items in this funnel stage. Try switching stage filters or running Agent Verify Sweep.")}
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
                            const lv = lootLivenessBadge(it.liveness);
                            const isSecret = Boolean(it.secret_plain);
                            const revealed = revealedKeys.has(it.dedup_key);
                            const displayValue = isSecret
                              ? revealed
                                ? it.secret_plain
                                : it.secret_masked || it.secret_plain
                              : it.target || it.finding_name;
                            const isVerifying = Boolean(it.verifying) || pendingKeys.has(it.dedup_key);
                            const proofExpanded = expandedProofs.has(it.dedup_key);
                            const billingText = it.billing_tier || it.metric;
                            const billingLabel = it.billing_tier ? t("Billing Tier") : t("Metric");
                            return (
                              <div key={it.dedup_key} className="space-y-1.5 px-3 py-2.5 text-xs">
                                {/* Line 1: Tier, Liveness, Secret/Target, Actions */}
                                <div className="flex flex-col gap-2 md:flex-row md:items-center md:justify-between">
                                  <div className="flex min-w-0 flex-1 flex-wrap items-center gap-2">
                                    <Badge
                                      variant="outline"
                                      className={cn(
                                        "shrink-0 font-mono text-[10px]",
                                        priorityTierClass(normalizeLootTier(it.value_tier)),
                                      )}
                                    >
                                      {normalizeLootTier(it.value_tier)}
                                    </Badge>
                                    <Badge variant="outline" className={cn("shrink-0 text-[10px]", lv.badgeClass)}>
                                      {lv.label()}
                                    </Badge>
                                    {it.origin &&
                                      (() => {
                                        const om = lootOriginBadge(it.origin);
                                        return (
                                          <Badge
                                            variant="outline"
                                            className={cn("shrink-0 text-[10px]", om.badgeClass)}
                                            title={t("Key origin")}
                                          >
                                            {om.label()}
                                          </Badge>
                                        );
                                      })()}
                                    {it.agent_conv_id && it.agent_conv_id > 0 ? (
                                      <Link
                                        href={`/chat?c=${it.agent_conv_id}`}
                                        className="inline-flex items-center gap-1 rounded border border-violet-500/35 bg-violet-500/10 px-1.5 py-0.5 text-[10px] font-medium text-violet-600 hover:underline dark:text-violet-300"
                                        title={t("View verification session")}
                                      >
                                        {isVerifying ? (
                                          <Loader2Icon className="size-2.5 animate-spin" />
                                        ) : (
                                          <BotIcon className="size-2.5" />
                                        )}
                                        Agent
                                      </Link>
                                    ) : it.verified_by === "agent" ? (
                                      <Badge
                                        variant="outline"
                                        className="gap-1 border-violet-500/35 bg-violet-500/10 text-[10px] text-violet-600 dark:text-violet-300"
                                      >
                                        <BotIcon className="size-2.5" />
                                        Agent
                                      </Badge>
                                    ) : null}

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
                                          {revealed ? (
                                            <EyeOffIcon className="size-3" />
                                          ) : (
                                            <EyeIcon className="size-3" />
                                          )}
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
                                      variant="secondary"
                                      className="h-6 px-2 text-[11px]"
                                      disabled={isVerifying}
                                      onClick={() => verifyWithAgent(it)}
                                    >
                                      {isVerifying ? (
                                        <Loader2Icon className="size-3 animate-spin" />
                                      ) : (
                                        <BotIcon className="size-3" />
                                      )}
                                      {isVerifying ? t("Verifying...") : t("Agent Verify")}
                                    </Button>
                                    <Button
                                      size="sm"
                                      variant="ghost"
                                      className="h-6 px-2 text-[11px]"
                                      disabled={chattingKey === it.dedup_key}
                                      onClick={() => openFindingChat(it)}
                                    >
                                      {chattingKey === it.dedup_key ? (
                                        <Loader2Icon className="size-3 animate-spin" />
                                      ) : (
                                        <MessageSquareIcon className="size-3" />
                                      )}
                                      {t("Chat")}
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

                                {/* Line 2: Structured Per-Key Annotations — Billing Tier · Actual Concurrency · Actual Request */}
                                <div className="grid gap-1.5 rounded-md bg-muted/30 px-2.5 py-1.5 text-[11px] lg:grid-cols-3">
                                  <div className="flex min-w-0 items-center gap-1.5">
                                    <WalletIcon className="size-3 shrink-0 text-amber-500" />
                                    <span className="shrink-0 text-muted-foreground">{billingLabel}:</span>
                                    <span className="truncate font-medium" title={billingText || undefined}>
                                      {billingText || "—"}
                                    </span>
                                  </div>

                                  <div className="flex min-w-0 items-center gap-1.5">
                                    <GaugeIcon className="size-3 shrink-0 text-sky-500" />
                                    <span className="shrink-0 text-muted-foreground">{t("Concurrency")}:</span>
                                    <span className="truncate font-mono" title={it.actual_concurrency || undefined}>
                                      {it.actual_concurrency || "—"}
                                    </span>
                                  </div>

                                  <div className="flex min-w-0 items-center justify-between gap-1.5">
                                    <div className="flex min-w-0 items-center gap-1.5">
                                      <TerminalIcon className="size-3 shrink-0 text-emerald-500" />
                                      <span className="shrink-0 text-muted-foreground">{t("Actual Request")}:</span>
                                      <span className="truncate font-mono" title={it.actual_request || undefined}>
                                        {it.actual_request || "—"}
                                      </span>
                                    </div>
                                    {it.actual_response && (
                                      <button
                                        type="button"
                                        onClick={() => toggleProof(it.dedup_key)}
                                        className="inline-flex shrink-0 items-center gap-0.5 text-[10px] text-primary hover:underline"
                                      >
                                        <ActivityIcon className="size-2.5" />
                                        {t("Proof")}
                                        {proofExpanded ? (
                                          <ChevronUpIcon className="size-2.5" />
                                        ) : (
                                          <ChevronDownIcon className="size-2.5" />
                                        )}
                                      </button>
                                    )}
                                  </div>
                                </div>

                                {proofExpanded && it.actual_response && (
                                  <pre className="max-h-36 overflow-auto rounded border bg-muted/40 p-2 font-mono text-[10px] whitespace-pre-wrap break-all text-muted-foreground">
                                    {it.actual_response}
                                  </pre>
                                )}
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
        onSuccess={() => load(true)}
      />
    </div>
  );
}
