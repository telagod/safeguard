"use client";

import * as React from "react";

import Link from "next/link";

import { ArrowRightIcon, CheckIcon, InfoIcon, RefreshCwIcon, ShieldAlertIcon } from "lucide-react";
import { toast } from "sonner";

import { Badge } from "@/components/ui/badge";
import { Button } from "@/components/ui/button";
import { Card } from "@/components/ui/card";
import { Popover, PopoverContent, PopoverTrigger } from "@/components/ui/popover";
import { snapshotLabel } from "@/hooks/use-snapshot";
import { t } from "@/i18n";
import { api } from "@/lib/api";
import { priorityTierClass, priorityTierForScore, surfaceCategoryMeta } from "@/lib/asset-triage-meta";
import type { Snapshot } from "@/lib/snapshot";
import type { AssetPrioritySummary } from "@/lib/types";
import { cn } from "@/lib/utils";
import { hitHref } from "@/navigation/sidebar/links";

export function HighPriorityAssetsPanel({
  read,
}: {
  read: Snapshot<AssetPrioritySummary> & { refresh: (invalidate?: boolean) => Promise<void> };
}) {
  const { value: data, refreshing: loading } = read;
  const [busyId, setBusyId] = React.useState<number | null>(null);

  async function markDone(id: number) {
    setBusyId(id);
    try {
      await api.updateAssetTriage(id, { triage_status: "done" });
      toast.success(t("Marked asset done"));
      await read.refresh(true);
    } catch (e) {
      toast.error((e as Error).message);
    } finally {
      setBusyId(null);
    }
  }

  const assets = data?.high_priority_assets ?? [];
  const counts = [
    { tier: "P0", count: data?.p0_count ?? 0 },
    { tier: "P1", count: data?.p1_count ?? 0 },
  ] as const;
  const scoring = t("How priorities are calculated");

  function renderAssets() {
    if (read.error)
      return (
        <div role="alert" className="flex items-center justify-between gap-2 text-destructive text-xs">
          {snapshotLabel(read)}
          <Button size="xs" variant="outline" disabled={loading} onClick={() => void read.refresh()}>
            {t("Retry")}
          </Button>
        </div>
      );
    if (!data) return <div className="py-6 text-center text-muted-foreground text-xs">{t("Loading…")}</div>;
    if (assets.length === 0)
      return (
        <div className="flex flex-col items-center gap-1 py-6 text-center text-muted-foreground text-xs">
          <ShieldAlertIcon className="size-5 opacity-40" />
          <span>{t("No pending P0/P1 exposure surfaces")}</span>
        </div>
      );
    return (
      <div className="divide-y divide-border/50 overflow-hidden rounded-lg border border-border/50">
        {assets.slice(0, 6).map((a) => {
          const tier = priorityTierForScore(a.priority_tier, a.triage_score);
          const cat = surfaceCategoryMeta(a.triage_category);
          const target = a.target || `#${a.id}`;
          return (
            <div key={a.id} className="flex flex-wrap items-center justify-between gap-2 px-3 py-2 text-xs">
              <div className="flex min-w-0 flex-1 basis-64 flex-wrap items-center gap-2">
                <Badge variant="outline" className={cn("shrink-0 font-mono text-[10px]", priorityTierClass(tier))}>
                  {tier} · {a.triage_score ?? 0}
                </Badge>
                <Badge variant="secondary" className="shrink-0 text-[10px]">
                  {cat.label}
                </Badge>
                <Link
                  prefetch={false}
                  className="min-w-0 max-w-full flex-1 basis-24 truncate font-medium font-mono underline-offset-4 hover:underline"
                  title={target}
                  href={
                    hitHref({ kind: "asset", id: String(a.id), asset_type: a.type, label: target }) ??
                    "/function/assets"
                  }
                >
                  {target}
                </Link>
              </div>
              <div className="flex shrink-0 items-center gap-2">
                {a.status_code != null && (
                  <Badge variant="outline" className="font-mono text-[10px]">
                    {a.status_code}
                  </Badge>
                )}
                <Button
                  size="sm"
                  variant="ghost"
                  className="h-6 px-2 text-[11px]"
                  disabled={busyId !== null || loading}
                  onClick={() => void markDone(a.id)}
                >
                  <CheckIcon className="mr-1 size-3" />
                  {t("Done")}
                </Button>
              </div>
            </div>
          );
        })}
      </div>
    );
  }

  return (
    <Card className="min-w-0 gap-2 rounded-xl border border-border/60 bg-card p-3 shadow-xs">
      <div className="flex flex-wrap items-center justify-between gap-2">
        <div className="flex min-w-0 flex-wrap items-center gap-1.5">
          <span className="flex size-7 shrink-0 items-center justify-center rounded-lg bg-amber-500/10 text-amber-600 ring-1 ring-amber-500/20 dark:text-amber-400">
            <ShieldAlertIcon className="size-4" />
          </span>
          <h2 className="font-semibold text-[13px]">{t("High-priority assets to inspect")}</h2>
          <Popover>
            <PopoverTrigger asChild>
              <Button
                size="icon-xs"
                variant="ghost"
                className="text-muted-foreground"
                aria-label={scoring}
                title={scoring}
              >
                <InfoIcon className="size-3.5" />
              </Button>
            </PopoverTrigger>
            <PopoverContent aria-label={scoring} className="max-w-[90vw] text-xs leading-5">
              {t("Scored automatically across AI/LLM gateways, admin planes, datastores, auth portals, and APIs.")}
            </PopoverContent>
          </Popover>
          {!read.error &&
            counts.map(
              ({ tier, count }) =>
                count > 0 && (
                  <Badge key={tier} variant="outline" className={cn("font-mono text-[11px]", priorityTierClass(tier))}>
                    {tier} · {count}
                  </Badge>
                ),
            )}
        </div>
        <div className="flex items-center gap-2">
          <Button
            aria-label={t("Refresh")}
            title={snapshotLabel(read)}
            size="icon-sm"
            variant="ghost"
            onClick={() => void read.refresh()}
            disabled={loading}
          >
            <RefreshCwIcon className={cn("size-3.5", loading && "animate-spin")} />
          </Button>
          <Button asChild size="sm" variant="outline">
            <Link prefetch={false} href="/function/assets?tab=surface&priority=high">
              {t("All high-priority")}
              <ArrowRightIcon className="ml-1 size-3.5" />
            </Link>
          </Button>
        </div>
      </div>

      {renderAssets()}
    </Card>
  );
}
