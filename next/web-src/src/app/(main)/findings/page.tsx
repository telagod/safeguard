"use client";

import * as React from "react";

import Link from "next/link";

import {
  CheckIcon,
  ChevronDownIcon,
  ChevronRightIcon,
  DownloadIcon,
  ExternalLinkIcon,
  RefreshCwIcon,
  SearchIcon,
  Settings2Icon,
  ShieldAlertIcon,
  SlidersHorizontalIcon,
} from "lucide-react";
import { toast } from "sonner";

import {
  categoryLabel,
  SEVERITIES,
  SeverityBadge,
  severityBadgeClass,
  severityLabel,
} from "@/components/findings-meta";
import { LootPlaintextBlocks } from "@/components/loot-plaintext-blocks";
import { DataToolbar } from "@/components/data/data-toolbar";
import { PageHeader } from "@/components/shell/app-shell";
import { Badge } from "@/components/ui/badge";
import { Button } from "@/components/ui/button";
import { Card, CardContent } from "@/components/ui/card";
import { Empty, EmptyDescription, EmptyHeader, EmptyMedia, EmptyTitle } from "@/components/ui/empty";
import { Input } from "@/components/ui/input";
import { Select, SelectContent, SelectItem, SelectTrigger, SelectValue } from "@/components/ui/select";
import { Skeleton } from "@/components/ui/skeleton";
import { useQueryState } from "@/hooks/use-query-state";
import { useSnapshot } from "@/hooks/use-snapshot";
import { t } from "@/i18n";
import { api } from "@/lib/api";
import { formatRelativeTime } from "@/lib/time";
import type { Loot } from "@/lib/types";
import { cn } from "@/lib/utils";

const ALL = "__all__";
const VERDICT_FILTERS = ["verified", "all", "unverified", "sealed", "rejected"] as const;

function verdictText(v: string) {
  switch (v) {
    case "verified":
      return t("已验证");
    case "unverified":
      return t("待验证");
    case "sealed":
      return t("已封存");
    case "rejected":
      return t("已排除");
    default:
      return v;
  }
}

function FindingCard({
  item,
  policy,
  onUpdated,
}: {
  item: Loot;
  policy?: import("@/lib/types").FindingsPolicy | null;
  onUpdated: () => void;
}) {
  const [expanded, setExpanded] = React.useState(false);
  const [savingSev, setSavingSev] = React.useState(false);
  const [savingCat, setSavingCat] = React.useState(false);

  async function changeSeverity(sev: string) {
    setSavingSev(true);
    try {
      await api.patchLoot(item.id, { severity: sev });
      toast.success(`已将评级改为「${severityLabel(sev, policy)}」（手动指定）`);
      onUpdated();
    } catch (e) {
      toast.error((e as Error).message);
    } finally {
      setSavingSev(false);
    }
  }

  async function changeCategory(cat: string) {
    setSavingCat(true);
    try {
      await api.patchLoot(item.id, { category: cat });
      toast.success("已更新漏洞分类（手动指定）");
      onUpdated();
    } catch (e) {
      toast.error((e as Error).message);
    } finally {
      setSavingCat(false);
    }
  }

  return (
    <Card size="sm" className="shadow-none">
      <CardContent className="grid gap-2.5 px-4 py-3.5">
        <div className="flex flex-wrap items-center justify-between gap-2">
          <div className="flex flex-wrap items-center gap-2">
            <SeverityBadge severity={item.severity || "medium"} policy={policy} />
            <span className="font-medium text-sm">{item.title || categoryLabel(item.category, item.kind, policy)}</span>
            {item.severity_source === "manual" && (
              <Badge variant="secondary" className="text-[10px]">
                手动评级
              </Badge>
            )}
            <Badge variant="outline" className="text-[10px] font-normal">
              {categoryLabel(item.category, item.kind, policy)}
            </Badge>
            <Badge
              variant="outline"
              className={cn(
                "text-[10px]",
                item.verdict === "verified"
                  ? "border-emerald-500/30 bg-emerald-500/10 text-emerald-700 dark:text-emerald-300"
                  : "text-muted-foreground",
              )}
            >
              {verdictText(item.verdict)}
            </Badge>
          </div>
          <span className="text-muted-foreground text-[11px]">{formatRelativeTime(item.updated_at)}</span>
        </div>

        <p className="text-muted-foreground text-xs leading-relaxed whitespace-pre-wrap">{item.plain}</p>

        <LootPlaintextBlocks item={item} />

        <div className="flex flex-wrap items-center justify-between gap-2 pt-1 text-xs">
          <div className="flex flex-wrap items-center gap-2">
            <Link
                            href={`/runs/detail?id=${encodeURIComponent(item.run_id)}`}
              className="text-primary inline-flex items-center gap-1 font-mono text-xs hover:underline"
            >
              {item.target || item.run_id}
              <ExternalLinkIcon className="size-3" />
            </Link>
          </div>
          <div className="flex flex-wrap items-center gap-1.5">
            <Select
              value={item.severity || "medium"}
              onValueChange={(v) => void changeSeverity(v)}
              disabled={savingSev}
            >
              <SelectTrigger className="h-7 w-24 text-xs">
                <SelectValue />
              </SelectTrigger>
              <SelectContent>
                {SEVERITIES.map((s) => (
                  <SelectItem key={s} value={s} className="text-xs">
                    {severityLabel(s, policy)}
                  </SelectItem>
                ))}
              </SelectContent>
            </Select>
            <Select value={item.category || "other"} onValueChange={(v) => void changeCategory(v)} disabled={savingCat}>
              <SelectTrigger className="h-7 w-36 text-xs">
                <SelectValue />
              </SelectTrigger>
              <SelectContent>
                {(policy?.categories ?? []).map((c) => (
                  <SelectItem key={c.key} value={c.key} className="text-xs">
                    {c.label}
                  </SelectItem>
                ))}
                {item.category && !policy?.categories.some((c) => c.key === item.category) && (
                  <SelectItem value={item.category} className="text-xs">
                    {item.category}
                  </SelectItem>
                )}
              </SelectContent>
            </Select>
            <Button
              type="button"
              variant="ghost"
              size="sm"
              className="h-7 text-xs"
              onClick={() => setExpanded((v) => !v)}
            >
              {expanded ? <ChevronDownIcon /> : <ChevronRightIcon />}
              详情与证据
            </Button>
          </div>
        </div>

        {expanded && (
          <div className="bg-muted/40 mt-1 grid gap-2.5 rounded-md border p-3 text-xs">
            {item.evidence && (
              <div>
                <p className="text-muted-foreground mb-1 font-medium">验证证据</p>
                <pre className="max-h-64 overflow-auto font-mono text-[11px] leading-relaxed break-all whitespace-pre-wrap">
                  {item.evidence}
                </pre>
              </div>
            )}
            {item.fix && (
              <div>
                <p className="text-muted-foreground mb-1 font-medium">修复建议</p>
                <p className="leading-relaxed">{item.fix}</p>
              </div>
            )}
            <div className="text-muted-foreground flex flex-wrap gap-x-4 gap-y-1 text-[11px]">
              {item.vuln_class && <span>原始 vuln_class: {item.vuln_class}</span>}
              {item.disposition && item.disposition !== "open" && <span>处置状态: {item.disposition}</span>}
              <span>记录 ID: #{item.id}</span>
            </div>
          </div>
        )}
      </CardContent>
    </Card>
  );
}

export default function FindingsPage() {
  const [severityFilter, setSeverityFilter] = useQueryState("severity", "all");
  const [verdictFilter, setVerdictFilter] = useQueryState("verdict", "verified", VERDICT_FILTERS);
  const [categoryFilter, setCategoryFilter] = useQueryState("category", "all");
  const [searchInput, setSearchInput] = React.useState("");
  const [query, setQuery] = React.useState("");

  React.useEffect(() => {
    const tmr = setTimeout(() => setQuery(searchInput.trim()), 250);
    return () => clearTimeout(tmr);
  }, [searchInput]);

  const policySnap = useSnapshot("findings:policy", (signal) => api.findingsPolicy(signal), 60_000);
  const policy = policySnap.value?.policy;

  const lootSnap = useSnapshot(
    `findings:list:${verdictFilter}:${severityFilter}:${categoryFilter}:${query}`,
    (signal) =>
      api.loot(
        {
          verdict: verdictFilter === "all" ? "all" : verdictFilter,
          severity: severityFilter === "all" ? "" : severityFilter,
          category: categoryFilter === "all" ? "" : categoryFilter,
          q: query,
          limit: 500,
        },
        signal,
      ),
    15_000,
  );

  const items = lootSnap.value?.items ?? [];
  const allCounts = lootSnap.value?.severity_counts;

  function exportMarkdown() {
    const lines = ["# 漏洞发现汇总报告", ""];
    for (const f of items) {
      lines.push(`## [${severityLabel(f.severity || "medium", policy)}] ${f.title || f.plain.slice(0, 40)}`);
      lines.push(`- 分类：${categoryLabel(f.category, f.kind, policy)}`);
      lines.push(`- 目标：${f.target}`);
      lines.push(`- 状态：${verdictText(f.verdict)}`);
      lines.push(`- 描述：${f.plain}`);
      if (f.fix) lines.push(`- 修复建议：${f.fix}`);
      if (f.evidence) lines.push(`\n\`\`\`\n${f.evidence}\n\`\`\``);
      lines.push("");
    }
    const blob = new Blob([lines.join("\n")], { type: "text/markdown;charset=utf-8" });
    const url = URL.createObjectURL(blob);
    const a = document.createElement("a");
    a.href = url;
    a.download = `safeguard-findings-${new Date().toISOString().slice(0, 10)}.md`;
    a.click();
    URL.revokeObjectURL(url);
  }

  return (
    <div className="grid gap-5">
      <PageHeader
        title={t("Findings")}
        description={t("跨任务实时汇总所有发现；按严重等级与分类筛选，可随时手动修正评级与分类。")}
        actions={
          <>
            <Button asChild variant="outline" size="sm">
              <Link href="/settings?tab=severity">
                <Settings2Icon />
                评级与分类标准
              </Link>
            </Button>
            <Button type="button" variant="outline" size="sm" onClick={exportMarkdown} disabled={items.length === 0}>
              <DownloadIcon />
              导出报告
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

      {/* Severity filter cards */}
      <div className="grid grid-cols-2 gap-3 sm:grid-cols-3 lg:grid-cols-5">
        {SEVERITIES.map((sev) => {
          const active = severityFilter === sev;
          const cnt = allCounts?.[sev];
          return (
            <button
              key={sev}
              type="button"
              onClick={() => setSeverityFilter(sev === severityFilter ? "all" : sev)}
              className={cn(
                "flex items-center justify-between rounded-lg border px-3.5 py-3 text-left transition-all",
                active
                  ? "border-primary bg-primary/5 ring-1 ring-primary/30"
                  : "hover:border-muted-foreground/30 hover:bg-muted/30",
              )}
            >
              <div>
                <p className="text-muted-foreground text-xs">{severityLabel(sev, policy)}</p>
                <p className="mt-0.5 text-2xl font-semibold tabular-nums">{cnt !== undefined ? cnt : "—"}</p>
              </div>
              <Badge variant="outline" className={cn("text-[10px]", severityBadgeClass[sev])}>
                {sev.slice(0, 3).toUpperCase()}
              </Badge>
            </button>
          );
        })}
      </div>

      <DataToolbar
        search={
          <div className="relative">
            <SearchIcon className="text-muted-foreground pointer-events-none absolute top-1/2 left-2.5 size-4 -translate-y-1/2" />
            <Input
              value={searchInput}
              onChange={(e) => setSearchInput(e.target.value)}
              placeholder={t("搜索目标、漏洞描述、原始分类…")}
              className="h-9 pl-8 text-xs"
            />
          </div>
        }
        filters={
          <>
            <div className="flex shrink-0 items-center gap-1 rounded-lg border p-0.5">
              {VERDICT_FILTERS.map((v) => (
                <button
                  key={v}
                  type="button"
                  onClick={() => setVerdictFilter(v)}
                  className={cn(
                    "rounded-md px-2.5 py-1 text-xs font-medium whitespace-nowrap transition-colors",
                    verdictFilter === v
                      ? "bg-primary text-primary-foreground"
                      : "text-muted-foreground hover:text-foreground",
                  )}
                >
                  {v === "all" ? t("全部") : verdictText(v)}
                </button>
              ))}
            </div>
            <Select value={categoryFilter} onValueChange={setCategoryFilter}>
              <SelectTrigger className="h-9 w-40 shrink-0 text-xs">
                <SelectValue placeholder={t("全部分类")} />
              </SelectTrigger>
              <SelectContent>
                <SelectItem value="all">全部分类</SelectItem>
                {(policy?.categories ?? []).map((c) => (
                  <SelectItem key={c.key} value={c.key} className="text-xs">
                    {c.label}
                  </SelectItem>
                ))}
              </SelectContent>
            </Select>
          </>
        }
      />

      {/* List */}
      {!lootSnap.value && lootSnap.refreshing ? (
        <div className="grid gap-2.5">
          {[1, 2, 3].map((i) => (
            <Skeleton key={i} className="h-28 w-full rounded-lg" />
          ))}
        </div>
      ) : items.length === 0 ? (
        <Empty className="border py-14">
          <EmptyHeader>
            <EmptyMedia variant="icon">
              <ShieldAlertIcon />
            </EmptyMedia>
            <EmptyTitle>{t("暂无符合条件的发现")}</EmptyTitle>
            <EmptyDescription>
              {verdictFilter !== "all"
                ? "可切换到「全部」查看待验证或已封存的线索，或在对话中让 Bot 继续深挖。"
                : "Bot 运行发现战果后会自动出现在这里。"}
            </EmptyDescription>
          </EmptyHeader>
        </Empty>
      ) : (
        <div className="grid gap-2.5">
          {items.map((item) => (
            <FindingCard key={item.id} item={item} policy={policy} onUpdated={() => void lootSnap.refresh(true)} />
          ))}
        </div>
      )}
    </div>
  );
}
