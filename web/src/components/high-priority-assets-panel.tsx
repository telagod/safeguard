"use client";

import * as React from "react";

import Link from "next/link";

import { ArrowRightIcon, CheckIcon, FlameIcon, RefreshCwIcon, ShieldAlertIcon } from "lucide-react";
import { toast } from "sonner";

import { Badge } from "@/components/ui/badge";
import { Button } from "@/components/ui/button";
import { Card } from "@/components/ui/card";
import { t } from "@/i18n";
import { api } from "@/lib/api";
import { priorityTierClass, priorityTierForScore, surfaceCategoryMeta } from "@/lib/asset-triage-meta";
import type { AssetCategoriesResponse } from "@/lib/types";
import { cn } from "@/lib/utils";

export function HighPriorityAssetsPanel({ companyId }: { companyId?: number }) {
  const [data, setData] = React.useState<AssetCategoriesResponse | null>(null);
  const [loading, setLoading] = React.useState(true);
  const [busyId, setBusyId] = React.useState<number | null>(null);

  const load = React.useCallback(() => {
    api
      .assetCategories(companyId)
      .then(setData)
      .catch(() => setData(null))
      .finally(() => setLoading(false));
  }, [companyId]);

  React.useEffect(() => {
    load();
  }, [load]);

  async function markDone(id: number) {
    setBusyId(id);
    try {
      await api.updateAssetTriage(id, { triage_status: "done" });
      toast.success(t("Marked asset done"));
      load();
    } catch (e) {
      toast.error((e as Error).message);
    } finally {
      setBusyId(null);
    }
  }

  const assets = data?.high_priority_assets ?? [];
  const p0 = data?.p0_count ?? 0;
  const p1 = data?.p1_count ?? 0;

  return (
    <Card className="p-4">
      <div className="mb-3 flex flex-wrap items-center justify-between gap-2">
        <div className="flex flex-wrap items-center gap-2">
          <div className="flex size-7 items-center justify-center rounded-md border border-rose-500/30 bg-rose-500/10 text-rose-500">
            <FlameIcon className="size-4" />
          </div>
          <div>
            <div className="flex flex-wrap items-center gap-2">
              <h2 className="text-sm font-semibold">{t("High-priority assets to inspect")}</h2>
              {p0 > 0 && (
                <Badge
                  variant="outline"
                  className="border-rose-500/40 bg-rose-500/10 font-mono text-[10px] text-rose-500"
                >
                  P0 · {p0}
                </Badge>
              )}
              {p1 > 0 && (
                <Badge
                  variant="outline"
                  className="border-orange-500/40 bg-orange-500/10 font-mono text-[10px] text-orange-500"
                >
                  P1 · {p1}
                </Badge>
              )}
            </div>
            <p className="text-muted-foreground text-xs">
              {t("Scored automatically across AI/LLM gateways, admin planes, datastores, auth portals, and APIs.")}
            </p>
          </div>
        </div>
        <div className="flex items-center gap-2">
          <Button size="sm" variant="ghost" onClick={load} disabled={loading}>
            <RefreshCwIcon className={cn("size-3.5", loading && "animate-spin")} />
          </Button>
          <Button asChild size="sm" variant="outline">
            <Link href="/function/assets?tab=surface&priority=high">
              {t("All high-priority")}
              <ArrowRightIcon className="ml-1 size-3.5" />
            </Link>
          </Button>
        </div>
      </div>

      {loading && !data ? (
        <div className="text-muted-foreground py-6 text-center text-xs">{t("Loading…")}</div>
      ) : assets.length === 0 ? (
        <div className="text-muted-foreground flex flex-col items-center gap-1 py-6 text-center text-xs">
          <ShieldAlertIcon className="size-5 opacity-40" />
          <span>{t("No pending P0/P1 exposure surfaces")}</span>
        </div>
      ) : (
        <div className="divide-y rounded-md border">
          {assets.slice(0, 6).map((a) => {
            const tier = priorityTierForScore(a.priority_tier, a.triage_score);
            const cat = surfaceCategoryMeta(a.triage_category);
            const target = a.url || a.domain || a.ip || a.app_name || `#${a.id}`;
            return (
              <div key={a.id} className="flex flex-wrap items-center justify-between gap-2 px-3 py-2 text-xs">
                <div className="flex min-w-0 flex-1 items-center gap-2">
                  <Badge variant="outline" className={cn("shrink-0 font-mono text-[10px]", priorityTierClass(tier))}>
                    {tier} · {a.triage_score ?? 0}
                  </Badge>
                  <Badge variant="secondary" className="shrink-0 text-[10px]">
                    {cat.label}
                  </Badge>
                  <span className="min-w-0 truncate font-mono font-medium" title={target}>
                    {target}
                  </span>
                  {a.page_title && (
                    <span className="text-muted-foreground hidden truncate md:inline" title={a.page_title}>
                      · {a.page_title}
                    </span>
                  )}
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
                    disabled={busyId === a.id}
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
      )}
    </Card>
  );
}
