"use client";

import * as React from "react";

import Link from "next/link";

import { ActivityIcon, ArrowUpRightIcon, NetworkIcon, ShieldCheckIcon, ZapIcon } from "lucide-react";

import { Badge } from "@/components/ui/badge";
import { Card, CardContent, CardHeader } from "@/components/ui/card";
import { ServerPerfPanel } from "@/custom/server-perf-panel";
import { formatCompactTokens } from "@/custom/token-usage-helpers";
import { TokenUsagePanel } from "@/custom/token-usage-panel";
import { snapshotLabel, useSnapshot } from "@/hooks/use-snapshot";
import { t } from "@/i18n";
import { api } from "@/lib/api";
import type { Activity, TokenUsageSummary } from "@/lib/types";
import { cn } from "@/lib/utils";

import { fmtRel } from "./workbench";

const ASSET_TYPE_LABELS: Record<string, string> = {
  root_domain: t("Root domain"),
  ip: "IP",
  subdomain: t("Subdomain"),
  app: t("App"),
  service: t("Service"),
  endpoint: t("Endpoint"),
};

const ASSET_COLORS: Record<string, string> = {
  root_domain: "bg-blue-500",
  ip: "bg-indigo-400",
  subdomain: "bg-violet-500",
  app: "bg-orange-400",
  service: "bg-cyan-500",
  endpoint: "bg-emerald-500",
};

function statusColor(code: number): string {
  if (code < 300) return "text-emerald-500";
  if (code < 400) return "text-blue-700 dark:text-blue-300";
  if (code < 500) return "text-amber-400";
  return "text-red-700 dark:text-red-300";
}

function statusBg(code: number): string {
  if (code < 300) return "bg-emerald-500";
  if (code < 400) return "bg-blue-400";
  if (code < 500) return "bg-amber-400";
  return "bg-red-400";
}

// ── sub-components ────────────────────────────────────────────────────────────

function LiveDot({ className }: { className?: string }) {
  return <span className={cn("inline-block size-1.5 shrink-0 animate-pulse rounded-full bg-blue-400", className)} />;
}

function SectionTitle({
  icon: Icon,
  children,
  sub,
}: {
  icon: React.ElementType;
  children: React.ReactNode;
  sub?: React.ReactNode;
}) {
  return (
    <div className="mb-2 flex flex-wrap items-center justify-between gap-2">
      <div className="flex items-center gap-1.5 font-semibold text-xs">
        <Icon className="size-3.5 text-muted-foreground" />
        {children}
      </div>
      {sub && <span className="text-muted-foreground text-xs">{sub}</span>}
    </div>
  );
}

// Expensive dashboard data is requested only while this section is open.
export function Diagnostics({ company }: { company?: string }) {
  const statsRead = useSnapshot("global", (signal) => api.stats(undefined, signal), 15000);
  const settingsRead = useSnapshot("global", api.settings, 15000);
  const assetRead = useSnapshot("global", (signal) => api.assetCounts("", signal), 15000);
  const scope = company ?? "all";
  const companyId = company ? Number(company) : undefined;
  const activityRead = useSnapshot("global", (signal) => api.activity(undefined, { limit: 30 }, signal));
  const trafficRead = useSnapshot(
    scope,
    (signal) => api.traffic(0, 50, "", "", "", { company: companyId }, signal),
    15000,
  );
  const profiles = useSnapshot("global", api.llmProfiles, 15000);
  const stats = statsRead.value;
  const settings = settingsRead.value;
  const activity = activityRead.value?.items ?? [];
  const assetCounts = assetRead.value ?? {};
  const traffic = trafficRead.value?.exchanges ?? [];
  const trafficTotal = company ? trafficRead.value?.total : trafficRead.value?.count;
  const llmProfiles = profiles.value ?? [];
  const [allTimeTokens, setAllTimeTokens] = React.useState<TokenUsageSummary | null>(null);

  const recentActivity = React.useMemo(
    () =>
      [...activity]
        .filter((a) => a.kind !== "usage")
        .sort((a, b) => b.seq - a.seq)
        .slice(0, 6),
    [activity],
  );

  const totalAssets = React.useMemo(() => Object.values(assetCounts).reduce((a, b) => a + b, 0), [assetCounts]);

  // asset type breakdown
  const assetByType = React.useMemo(() => {
    return Object.entries(assetCounts)
      .filter(([, n]) => n > 0)
      .sort(([, a], [, b]) => b - a)
      .slice(0, 8);
  }, [assetCounts]);

  const assetMax = assetByType[0]?.[1] ?? 1;

  // traffic status code breakdown
  const trafficByCodes = React.useMemo(() => {
    const m: Record<number, number> = {};
    for (const e of traffic) {
      const bucket = Math.floor(e.status / 100) * 100;
      m[bucket] = (m[bucket] ?? 0) + 1;
    }
    return Object.entries(m)
      .sort(([a], [b]) => Number(a) - Number(b))
      .map(([code, n]) => ({ code: Number(code), n }));
  }, [traffic]);

  const trafficMax = Math.max(...trafficByCodes.map((x) => x.n), 1);
  const recentTraffic = [...traffic].sort((a, b) => Date.parse(b.ts) - Date.parse(a.ts)).slice(0, 5);

  let captureNotice: React.ReactNode;
  let captureLabel: string;
  if (!settings || settingsRead.error) {
    captureNotice = snapshotLabel(settingsRead);
    captureLabel = t("Unknown");
  } else if (settings.traffic_capture) {
    captureNotice = (
      <>
        <LiveDot />
        <span>{t("Recording")}</span>
      </>
    );
    captureLabel = t("On");
  } else {
    captureNotice = (
      <Link href="/system/settings#traffic" className="text-amber-800 hover:underline dark:text-amber-300">
        {t("Capture is off · required for provable findings")}
      </Link>
    );
    captureLabel = t("Off");
  }

  let modelLabel: string;
  if (statsRead.error || !stats) modelLabel = t("Unknown");
  else modelLabel = stats.llm_configured ? t("Configured") : t("Not configured");

  const activeProfile = llmProfiles.find((p) => p.is_default);
  // activity kind label
  function kindLabel(a: Activity): string {
    if (a.kind === "tool_use") return a.tool ?? t("tool_use");
    if (a.kind === "tool_result") return t("tool_result");
    return t(a.kind);
  }

  function workerBg(w: string): string {
    if (w === "planner") return "bg-violet-500/10 text-violet-700 dark:text-violet-300 border-violet-500/20";
    if (w === "mainagent") return "bg-cyan-500/10 text-cyan-800 dark:text-cyan-300 border-cyan-500/20";
    return "bg-blue-500/10 text-blue-700 dark:text-blue-300 border-blue-500/20";
  }

  return (
    <div className="grid min-w-0 gap-4">
      <div className="grid min-w-0 grid-cols-1 gap-3 md:grid-cols-2">
        {/* Traffic exchanges */}
        <Card className="min-w-0 gap-1 rounded-lg">
          <CardHeader className="pb-0">
            <div className="flex items-center gap-1.5 text-muted-foreground text-xs">
              <ActivityIcon className="size-3" /> {t("Traffic exchanges")}
            </div>
            <div className="font-semibold text-2xl tabular-nums">{trafficTotal ?? "—"}</div>
          </CardHeader>
          <CardContent className="flex items-center gap-1.5 text-muted-foreground text-xs">
            <span>{snapshotLabel(trafficRead)}</span>
            {captureNotice}
          </CardContent>
        </Card>

        {/* LLM usage (llm_usage all-time ledger) */}
        <Card className="min-w-0 gap-1 rounded-lg">
          <CardHeader className="pb-0">
            <div className="flex items-center gap-1.5 text-muted-foreground text-xs">
              <ZapIcon className="size-3" /> {t("Token usage")} · {t("All companies")}
            </div>
            <div
              className="font-semibold text-2xl tabular-nums"
              title={allTimeTokens ? allTimeTokens.total_tokens.toLocaleString() : undefined}
            >
              {allTimeTokens ? formatCompactTokens(allTimeTokens.total_tokens) : "—"}
            </div>
          </CardHeader>
          <CardContent className="text-muted-foreground text-xs">
            {allTimeTokens
              ? t("In {input} (incl. cache {cache}) · Out {output}", {
                  input: formatCompactTokens(allTimeTokens.input_tokens),
                  cache: formatCompactTokens(allTimeTokens.cache_read_tokens),
                  output: formatCompactTokens(allTimeTokens.output_tokens),
                })
              : t("No data")}
          </CardContent>
        </Card>
      </div>
      {/* Activity feed */}
      <Card className="min-w-0 gap-2 rounded-lg p-4">
        <div className="mb-2 flex flex-wrap items-center justify-between gap-2">
          <div className="flex items-center gap-1.5 font-semibold text-xs">
            <ActivityIcon className="size-3.5 text-muted-foreground" />
            {t("Activity feed")} · {t("All companies")} · {snapshotLabel(activityRead)}
          </div>
          <div className="flex items-center gap-2">
            <span className="text-muted-foreground text-xs">
              {activityRead.value && t("{count} events", { count: activity.filter((a) => a.kind !== "usage").length })}
            </span>
            <Link
              href="/function/tasks"
              className="flex items-center gap-0.5 text-muted-foreground text-xs hover:text-foreground"
            >
              {t("View tasks")} <ArrowUpRightIcon className="size-3" />
            </Link>
          </div>
        </div>

        <div className="mb-1 flex flex-wrap gap-1.5">
          {(["tool_use", "tool_result", "text", "thinking", "result"] as const).map((kind) => {
            const count = activity.filter((a) => a.kind === kind).length;
            if (count === 0) return null;
            return (
              <span key={kind} className="rounded border bg-muted/20 px-1.5 py-0.5 text-[11px] text-muted-foreground">
                {t(kind)} <strong className="text-foreground/70">{count}</strong>
              </span>
            );
          })}
        </div>

        <div className="divide-y">
          {recentActivity.length === 0 ? (
            <div className="py-4 text-center text-muted-foreground text-xs">
              {activityRead.value && !activityRead.error ? t("No activity records") : snapshotLabel(activityRead)}
            </div>
          ) : (
            recentActivity.map((a) => (
              <div key={a.seq} className="flex gap-2.5 py-2">
                <span
                  className={cn(
                    "shrink-0 self-start rounded border px-1.5 py-0.5 font-mono text-[11px]",
                    workerBg(a.worker),
                  )}
                >
                  {a.worker}
                </span>
                <div className="min-w-0 flex-1">
                  <div className="font-medium text-[11px]">{kindLabel(a)}</div>
                  <div className="mt-0.5 truncate text-muted-foreground text-xs">{a.summary}</div>
                </div>
                <div className="shrink-0 text-right">
                  <Badge variant="outline" className="px-1.5 py-0 text-[11px] text-muted-foreground">
                    {t(a.kind)}
                  </Badge>
                  <div className="mt-0.5 text-[11px] text-muted-foreground tabular-nums">{fmtRel(a.ts)}</div>
                </div>
              </div>
            ))
          )}
        </div>
      </Card>
      <ServerPerfPanel />
      <TokenUsagePanel llmProfiles={llmProfiles} onAllTimeChange={setAllTimeTokens} />

      <div className="grid grid-cols-1 gap-3 lg:grid-cols-3">
        {/* Asset distribution */}
        <Card className="min-w-0 gap-2 rounded-lg p-4">
          <SectionTitle icon={NetworkIcon} sub={snapshotLabel(assetRead)}>
            {t("Asset distribution")} · {t("All companies")}
          </SectionTitle>

          {assetByType.length === 0 ? (
            <div className="py-6 text-center text-muted-foreground text-xs">
              {assetRead.value && !assetRead.error ? t("No asset data") : snapshotLabel(assetRead)}
            </div>
          ) : (
            <div className="flex flex-col gap-2">
              {assetByType.map(([type, count]) => (
                <div key={type} className="flex items-center gap-2 text-xs">
                  <span className="w-24 shrink-0 text-right text-muted-foreground text-xs">
                    {ASSET_TYPE_LABELS[type] ?? type}
                  </span>
                  <div className="h-1.5 flex-1 overflow-hidden rounded-full bg-muted">
                    <div
                      className={cn("h-full rounded-full", ASSET_COLORS[type] ?? "bg-slate-400")}
                      style={{ width: `${(count / assetMax) * 100}%` }}
                    />
                  </div>
                  <span className="w-4 text-right tabular-nums">{count}</span>
                </div>
              ))}
            </div>
          )}

          <div className="mt-3 border-t pt-3 text-muted-foreground text-xs">
            {assetRead.value && t("{count} nodes in total", { count: totalAssets })}
          </div>
        </Card>

        {/* Traffic status codes */}
        <Card className="min-w-0 gap-2 rounded-lg p-4">
          <SectionTitle
            icon={ActivityIcon}
            sub={
              trafficRead.value
                ? t("Sample of {count} requests", { count: traffic.length })
                : snapshotLabel(trafficRead)
            }
          >
            {t("Traffic status codes")}
          </SectionTitle>

          {/* bar chart */}
          {trafficByCodes.length === 0 ? (
            <div className="py-6 text-center text-muted-foreground text-xs">
              {trafficRead.value && !trafficRead.error ? t("No traffic data") : snapshotLabel(trafficRead)}
            </div>
          ) : (
            <>
              <div className="mb-3 flex items-end gap-2" style={{ height: 52 }}>
                {trafficByCodes.map(({ code, n }) => (
                  <div key={code} className="flex flex-1 flex-col items-center gap-1">
                    <span className="text-[11px] text-muted-foreground tabular-nums">{n}</span>
                    <div
                      className={cn("min-h-1 w-full rounded-sm", statusBg(code), "opacity-80")}
                      style={{ height: Math.max(4, (n / trafficMax) * 36) }}
                    />
                    <span className={cn("font-mono text-[11px]", statusColor(code))}>{code}</span>
                  </div>
                ))}
              </div>

              <div className="border-t pt-2.5">
                <div className="mb-1.5 text-muted-foreground text-xs">{t("Recent requests")}</div>
                <div className="flex flex-col gap-1.5">
                  {recentTraffic.map((e) => (
                    <div key={e.id} className="flex flex-wrap items-center gap-1.5 text-xs">
                      <span
                        className={cn(
                          "shrink-0 rounded border px-1 py-0 font-mono text-[11px]",
                          e.method === "GET"
                            ? "border-emerald-500/30 bg-emerald-500/10 text-emerald-700 dark:text-emerald-300"
                            : "border-blue-500/30 bg-blue-500/10 text-blue-700 dark:text-blue-300",
                        )}
                      >
                        {e.method}
                      </span>
                      <span className="min-w-0 flex-1 truncate text-muted-foreground">
                        {e.host}
                        {e.url.replace(/^https?:\/\/[^/]+/, "").substring(0, 30)}
                      </span>
                      <span className={cn("shrink-0 font-mono text-[11px]", statusColor(e.status))}>{e.status}</span>
                    </div>
                  ))}
                </div>
              </div>
            </>
          )}
        </Card>

        {/* System status & pending approvals */}
        <Card className="min-w-0 gap-2 rounded-lg p-4">
          <SectionTitle icon={ShieldCheckIcon}>
            {t("System status")} · {t("All companies")}
          </SectionTitle>

          <div className="flex flex-col gap-2">
            <div className="flex items-center justify-between rounded-lg border bg-muted/20 px-3 py-2">
              <div className="text-muted-foreground text-xs">
                {t("LLM config")} · {snapshotLabel(statsRead)}
              </div>
              <Badge
                variant="outline"
                className={cn(
                  "text-xs",
                  stats?.llm_configured
                    ? "border-emerald-500/30 bg-emerald-500/10 text-emerald-700 dark:text-emerald-300"
                    : "border-red-500/30 bg-red-500/10 text-red-700 dark:text-red-300",
                )}
              >
                {modelLabel}
              </Badge>
            </div>

            <div className="rounded-lg border bg-muted/20 px-3 py-2">
              <div className="flex items-center justify-between">
                <div className="text-muted-foreground text-xs">
                  {t("Traffic capture")} · {snapshotLabel(settingsRead)}
                </div>
                <Badge
                  variant="outline"
                  className={cn(
                    "text-xs",
                    settings?.traffic_capture
                      ? "border-violet-500/30 bg-violet-500/10 text-violet-700 dark:text-violet-300"
                      : "border-amber-500/30 bg-amber-500/10 text-amber-800 dark:text-amber-300",
                  )}
                >
                  {captureLabel}
                </Badge>
              </div>
              {settings && !settingsRead.error && !settings.traffic_capture && (
                <p className="mt-1.5 text-amber-800 text-xs leading-relaxed dark:text-amber-300">
                  {t(
                    "Traffic capture is off: findings stay recorded, but captured HTTP traffic is required for provable findings.",
                  )}{" "}
                  <Link href="/system/settings#traffic" className="underline">
                    {t("Enable in settings")}
                  </Link>
                </p>
              )}
            </div>

            {activeProfile && (
              <div className="flex items-center justify-between rounded-lg border bg-muted/20 px-3 py-2">
                <div className="text-muted-foreground text-xs">{t("Active model")}</div>
                <span className="font-mono text-xs">{activeProfile.model}</span>
              </div>
            )}
          </div>

          <span className="text-muted-foreground text-xs">
            {t("Active model")} · {snapshotLabel(profiles)}
          </span>
        </Card>
      </div>
    </div>
  );
}
