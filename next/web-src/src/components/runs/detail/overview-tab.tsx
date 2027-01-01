"use client";

import * as React from "react";

import { ArrowRightIcon, ChevronDownIcon, ChevronUpIcon, ShieldAlertIcon, ShieldCheckIcon } from "lucide-react";

import { BriefCard } from "@/components/runs/brief-card";
import { Badge } from "@/components/ui/badge";
import { Button } from "@/components/ui/button";
import { Card, CardAction, CardContent, CardDescription, CardHeader, CardTitle } from "@/components/ui/card";
import { t } from "@/i18n";
import { formatRunElapsed } from "@/lib/download";
import { formatDurationMs, formatShortDateTime, formatTokens } from "@/lib/format";
import { isGracefulStop, stopReasonLabel } from "@/lib/status";
import type { BriefCardData, LLMProfile, Loot, Run, RunDepth } from "@/lib/types";

const DENY_RULES_COLLAPSE_THRESHOLD = 12;
const DENY_RULES_PREVIEW_COUNT = 6;

export function OverviewTab({
  run,
  brief,
  depth,
  verified,
  excluded,
  profiles,
  onOpenLoot,
  onOpenDepth,
}: {
  run: Run;
  brief?: BriefCardData;
  depth?: RunDepth;
  verified: Loot[];
  excluded: Loot[];
  profiles: LLMProfile[];
  onOpenLoot: () => void;
  onOpenDepth?: () => void;
}) {
  const effectiveBrief = brief ?? run.brief;
  const [showAllDenyRules, setShowAllDenyRules] = React.useState(false);
  const denyRules = run.deny_rules ?? [];
  const shouldCollapseDenyRules = denyRules.length > DENY_RULES_COLLAPSE_THRESHOLD;
  const visibleDenyRules =
    shouldCollapseDenyRules && !showAllDenyRules ? denyRules.slice(0, DENY_RULES_PREVIEW_COUNT) : denyRules;
  const profileMap = new Map(profiles.map((p) => [p.id, p]));
  const boundProfiles = (run.profile_ids ?? [])
    .map((id) => profileMap.get(id))
    .filter((p): p is LLMProfile => Boolean(p));
  const fallbackModel = run.model_config_id ? profileMap.get(run.model_config_id) : undefined;

  return (
    <div className="grid min-w-0 grid-cols-1 gap-4 lg:grid-cols-3 [&>*]:min-w-0">
      {/* Left 2 columns: summary, compact brief, scope & policy */}
      <div className="grid min-w-0 grid-cols-1 gap-4 lg:col-span-2 [&>*]:min-w-0">
        {run.summary && (
          <Card>
            <CardHeader>
              <CardTitle className="text-base">{t("Summary")}</CardTitle>
            </CardHeader>
            <CardContent className="text-sm">
              <p className="leading-relaxed break-words whitespace-pre-wrap">{run.summary}</p>
            </CardContent>
          </Card>
        )}

        {(Boolean(effectiveBrief) || Boolean(run.objective?.trim())) && (
          <BriefCard brief={effectiveBrief} objective={run.objective} target={run.target} compact />
        )}

        <Card>
          <CardHeader>
            <CardTitle className="text-base">{t("Scope & egress policy")}</CardTitle>
            <CardDescription>{t("Policy revision {rev}", { rev: run.policy_revision })}</CardDescription>
          </CardHeader>
          <CardContent className="grid gap-4 text-sm">
            <div className="grid gap-3 sm:grid-cols-2">
              <div>
                <p className="text-muted-foreground mb-1.5 text-xs font-medium">{t("Scope domains")}</p>
                {run.scope_domains && run.scope_domains.length > 0 ? (
                  <div className="flex flex-wrap gap-1.5">
                    {run.scope_domains.map((d) => (
                      <Badge key={d} variant="secondary" className="font-mono text-xs">
                        {d}
                      </Badge>
                    ))}
                  </div>
                ) : (
                  <p className="text-muted-foreground text-xs">{t("(none)")}</p>
                )}
              </div>
              <div>
                <p className="text-muted-foreground mb-1.5 text-xs font-medium">{t("Scope CIDRs")}</p>
                {run.scope_cidrs && run.scope_cidrs.length > 0 ? (
                  <div className="flex flex-wrap gap-1.5">
                    {run.scope_cidrs.map((c) => (
                      <Badge key={c} variant="secondary" className="font-mono text-xs">
                        {c}
                      </Badge>
                    ))}
                  </div>
                ) : (
                  <p className="text-muted-foreground text-xs">{t("(none)")}</p>
                )}
              </div>
            </div>

            <div className="grid gap-3 border-t pt-3 sm:grid-cols-2">
              <div className="space-y-2">
                <div className="flex flex-wrap items-center gap-1.5">
                  <p className="text-muted-foreground text-xs font-medium">{t("Deny rules")}</p>
                  {denyRules.length > 0 && (
                    <Badge variant="secondary" className="font-mono text-[10px]">
                      {t("{count} rules (incl. compliance blocklist)", { count: denyRules.length })}
                    </Badge>
                  )}
                </div>
                {denyRules.length > 0 ? (
                  <div className="space-y-2">
                    <div className="flex flex-wrap gap-1.5">
                      {visibleDenyRules.map((r) => (
                        <Badge
                          key={`${r.kind}:${r.pattern}`}
                          variant="outline"
                          className="border-red-500/30 bg-red-500/10 font-mono text-xs text-red-700 dark:text-red-300"
                        >
                          {`${r.kind}: ${r.pattern}`}
                        </Badge>
                      ))}
                    </div>
                    {shouldCollapseDenyRules && (
                      <Button
                        type="button"
                        variant="ghost"
                        size="xs"
                        className="text-muted-foreground h-6 gap-1 px-2 text-xs"
                        onClick={() => setShowAllDenyRules((prev) => !prev)}
                      >
                        {showAllDenyRules ? (
                          <>
                            <ChevronUpIcon className="size-3.5" aria-hidden="true" />
                            {t("Show fewer rules")}
                          </>
                        ) : (
                          <>
                            <ChevronDownIcon className="size-3.5" aria-hidden="true" />
                            {t("Show all {count} rules", { count: denyRules.length })}
                          </>
                        )}
                      </Button>
                    )}
                  </div>
                ) : (
                  <p className="text-muted-foreground text-xs">{t("No egress deny rules added.")}</p>
                )}
              </div>
              <div className="grid gap-2 text-xs">
                <div className="flex items-center justify-between gap-2">
                  <span className="text-muted-foreground">{t("Public egress")}</span>
                  <Badge variant={run.allow_public_egress ? "default" : "secondary"}>
                    {run.allow_public_egress ? t("Allowed") : t("Scoped only")}
                  </Badge>
                </div>
                <div className="flex items-center justify-between gap-2">
                  <span className="text-muted-foreground">{t("External intelligence")}</span>
                  <Badge variant={run.enable_intel ? "default" : "secondary"}>
                    {run.enable_intel ? t("Enabled") : t("Disabled")}
                  </Badge>
                </div>
              </div>
            </div>
          </CardContent>
        </Card>

        {/* Verified loot preview */}
        <Card>
          <CardHeader>
            <CardTitle className="flex items-center gap-2 text-base">
              <ShieldCheckIcon className="size-4 text-emerald-500" aria-hidden="true" />
              {t("Verified loot ({count})", { count: verified.length })}
            </CardTitle>
            <CardDescription>
              {t("{verified} verified · {excluded} excluded", {
                verified: verified.length,
                excluded: excluded.length,
              })}
            </CardDescription>
            <CardAction>
              <Button type="button" size="sm" variant="outline" onClick={onOpenLoot}>
                {t("Inspect all")}
                <ArrowRightIcon className="size-3.5" aria-hidden="true" />
              </Button>
            </CardAction>
          </CardHeader>
          <CardContent>
            {verified.length === 0 ? (
              <p className="text-muted-foreground py-4 text-center text-xs">{t("No verified loot recorded yet.")}</p>
            ) : (
              <div className="divide-y rounded-lg border">
                {verified.slice(0, 4).map((item) => (
                  <div key={item.id} className="grid gap-1 px-3.5 py-2.5">
                    <div className="flex flex-wrap items-center justify-between gap-2">
                      <div className="flex min-w-0 items-center gap-2">
                        <Badge variant="outline" className="text-[11px]">
                          {item.kind}
                        </Badge>
                        {item.vuln_class && <span className="truncate text-sm font-medium">{item.vuln_class}</span>}
                      </div>
                      <Badge
                        variant="outline"
                        className="border-emerald-500/30 bg-emerald-500/10 text-[11px] text-emerald-700 dark:text-emerald-300"
                      >
                        {item.disposition ?? "open"}
                      </Badge>
                    </div>
                    <p className="text-muted-foreground truncate font-mono text-xs">{item.target}</p>
                    <p className="line-clamp-2 text-xs">{item.plain}</p>
                  </div>
                ))}
              </div>
            )}
          </CardContent>
        </Card>
      </div>

      {/* Right column: budgets, models, timestamps */}
      <div className="grid min-w-0 grid-cols-1 content-start gap-4 [&>*]:min-w-0">
        <Card>
          <CardHeader>
            <CardTitle className="text-base">{t("Execution & budgets")}</CardTitle>
          </CardHeader>
          <CardContent className="grid gap-2.5 text-xs">
            <div className="flex items-center justify-between gap-2">
              <span className="text-muted-foreground">{t("Run ID")}</span>
              <span className="max-w-[180px] truncate font-mono" title={run.id}>
                {run.id}
              </span>
            </div>
            <div className="flex items-center justify-between gap-2">
              <span className="text-muted-foreground">{t("Rounds")}</span>
              <span className="font-mono">
                {run.rounds} / {run.max_rounds > 0 ? run.max_rounds : "∞"}
              </span>
            </div>
            <div className="flex items-center justify-between gap-2">
              <span className="text-muted-foreground">{t("Duration budget")}</span>
              <span className="font-mono">
                {run.max_duration_sec > 0 ? formatDurationMs(run.max_duration_sec * 1000) : "∞"}
              </span>
            </div>
            <div className="flex items-center justify-between gap-2">
              <span className="text-muted-foreground">{t("Elapsed")}</span>
              <span className="font-mono">{formatRunElapsed(run.started_at, run.ended_at)}</span>
            </div>
            <div className="flex items-center justify-between gap-2">
              <span className="text-muted-foreground">{t("Tokens used")}</span>
              <span className="font-mono">{formatTokens(run.tokens_used)}</span>
            </div>
            <div className="flex items-center justify-between gap-2">
              <span className="text-muted-foreground">{t("Restarts")}</span>
              <span className="font-mono">{run.restarts}</span>
            </div>
            {run.stop_reason && (
              <div className="flex items-center justify-between gap-2">
                <span className="text-muted-foreground">{t("Stop reason")}</span>
                <Badge variant="outline" className="text-[11px]" title={run.stop_reason}>
                  {stopReasonLabel(run.stop_reason)}
                </Badge>
              </div>
            )}
            {depth && (
              <div className="mt-1 space-y-1.5 border-t pt-2.5">
                <div className="flex items-center justify-between gap-2">
                  <span className="text-muted-foreground">{t("Hypotheses")}</span>
                  <span className="font-mono tabular-nums">
                    {t("{verified}/{total} verified", {
                      verified: depth.counts.hypotheses_verified,
                      total: depth.counts.hypotheses_total,
                    })}
                  </span>
                </div>
                {(depth.current_hypothesis_title || depth.current_hypothesis) && (
                  <div className="flex items-center justify-between gap-2">
                    <span className="text-muted-foreground shrink-0">{t("Active hypothesis")}</span>
                    <span
                      className="truncate text-right font-medium"
                      title={depth.current_hypothesis_title || depth.current_hypothesis}
                    >
                      {depth.current_hypothesis_title || depth.current_hypothesis}
                    </span>
                  </div>
                )}
                {onOpenDepth && (
                  <div className="pt-1">
                    <Button type="button" size="xs" variant="outline" className="w-full" onClick={onOpenDepth}>
                      {t("Open depth board")}
                      <ArrowRightIcon className="size-3" aria-hidden="true" />
                    </Button>
                  </div>
                )}
              </div>
            )}
          </CardContent>
        </Card>

        <Card>
          <CardHeader>
            <CardTitle className="text-base">{t("Model profiles")}</CardTitle>
          </CardHeader>
          <CardContent className="grid gap-2 text-xs">
            {boundProfiles.length > 0 && (
              <div className="grid gap-1.5">
                {boundProfiles.map((p) => (
                  <div key={p.id} className="flex items-center justify-between gap-2 rounded-md border px-2.5 py-1.5">
                    <span className="truncate font-medium">{p.name}</span>
                    <span className="text-muted-foreground truncate font-mono text-[11px]">{p.model}</span>
                  </div>
                ))}
              </div>
            )}
            {boundProfiles.length === 0 && fallbackModel && (
              <div className="flex items-center justify-between gap-2 rounded-md border px-2.5 py-1.5">
                <span className="truncate font-medium">{fallbackModel.name}</span>
                <span className="text-muted-foreground truncate font-mono text-[11px]">{fallbackModel.model}</span>
              </div>
            )}
            {boundProfiles.length === 0 && !fallbackModel && (
              <p className="text-muted-foreground">{t("Auto (active profile + failover pool)")}</p>
            )}
            <div className="flex items-center justify-between gap-2 pt-1">
              <span className="text-muted-foreground">{t("Pool failover")}</span>
              <Badge variant="secondary">{run.rotate ? t("Enabled") : t("Disabled")}</Badge>
            </div>
          </CardContent>
        </Card>

        <Card>
          <CardHeader>
            <CardTitle className="text-base">{t("Timeline")}</CardTitle>
          </CardHeader>
          <CardContent className="grid gap-2 text-xs">
            <div className="flex items-center justify-between gap-2">
              <span className="text-muted-foreground">{t("Created")}</span>
              <span className="font-mono">{formatShortDateTime(run.created_at, { empty: "—" })}</span>
            </div>
            <div className="flex items-center justify-between gap-2">
              <span className="text-muted-foreground">{t("Started")}</span>
              <span className="font-mono">{formatShortDateTime(run.started_at, { empty: "—" })}</span>
            </div>
            <div className="flex items-center justify-between gap-2">
              <span className="text-muted-foreground">{t("Ended")}</span>
              <span className="font-mono">{formatShortDateTime(run.ended_at, { empty: "—" })}</span>
            </div>
            {run.error &&
              (isGracefulStop(run.status, run.stop_reason) ? (
                <div className="mt-1 rounded-md border border-amber-500/30 bg-amber-500/10 p-2 text-amber-800 dark:text-amber-300">
                  <div className="mb-0.5 flex items-center gap-1 font-medium">
                    <ShieldAlertIcon className="size-3.5" aria-hidden="true" />
                    {t("Stop note")}
                  </div>
                  <p className="text-[11px] break-words">{run.error}</p>
                </div>
              ) : (
                <div className="mt-1 rounded-md border border-red-500/30 bg-red-500/10 p-2 text-red-700 dark:text-red-300">
                  <div className="mb-0.5 flex items-center gap-1 font-medium">
                    <ShieldAlertIcon className="size-3.5" aria-hidden="true" />
                    {t("Error")}
                  </div>
                  <p className="font-mono text-[11px] break-words">{run.error}</p>
                </div>
              ))}
          </CardContent>
        </Card>
      </div>
    </div>
  );
}
