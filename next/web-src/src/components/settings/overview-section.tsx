"use client";

import Link from "next/link";

import {
  ActivityIcon,
  ArrowUpRightIcon,
  BellIcon,
  BoxIcon,
  CpuIcon,
  GaugeIcon,
  GlobeIcon,
  RadarIcon,
  ShieldCheckIcon,
  SlidersHorizontalIcon,
} from "lucide-react";

import { Badge } from "@/components/ui/badge";
import { Button } from "@/components/ui/button";
import { Card, CardContent, CardDescription, CardHeader, CardTitle } from "@/components/ui/card";
import { t } from "@/i18n";
import { formatShortDateTime } from "@/lib/format";
import { toneClasses } from "@/lib/status";
import { formatRelativeTime } from "@/lib/time";
import type { AuthMe, ProxyEntry, PublicSettings, SandboxResponse } from "@/lib/types";
import { cn } from "@/lib/utils";

function StatusPill({ active, onLabel, offLabel }: { active: boolean; onLabel?: string; offLabel?: string }) {
  return (
    <span
      className={cn(
        "inline-flex rounded-md border px-2 py-0.5 text-xs font-medium",
        active ? toneClasses.green : toneClasses.neutral,
      )}
    >
      {active ? (onLabel ?? t("Configured")) : (offLabel ?? t("Not configured"))}
    </span>
  );
}

export function OverviewSection({
  settings,
  me,
  sandbox,
  proxyNodes,
}: {
  settings: PublicSettings;
  me?: AuthMe;
  sandbox?: SandboxResponse;
  proxyNodes: ProxyEntry[];
}) {
  const enabledProxies = proxyNodes.filter((n) => n.enabled).length;
  const healthyProxies = proxyNodes.filter((n) => n.enabled && n.last_check_ok).length;
  const sandboxOk = Boolean(sandbox?.configured && sandbox.health?.ok);
  let sandboxStatusLabel = t("Not configured");
  if (sandboxOk) sandboxStatusLabel = t("Healthy");
  else if (sandbox?.configured) sandboxStatusLabel = t("Unavailable");
  const sandboxError = sandbox?.error ? sandbox.error : sandbox?.egress?.last_error;

  return (
    <div className="grid gap-4">
      <div className="grid gap-4 md:grid-cols-2">
        {/* Authentication */}
        <Card>
          <CardHeader>
            <CardTitle className="flex items-center gap-2 text-base">
              <ShieldCheckIcon className="text-muted-foreground size-4" aria-hidden="true" />
              {t("Authentication")}
            </CardTitle>
            <CardDescription>{t("Current operator session and console authentication state.")}</CardDescription>
          </CardHeader>
          <CardContent className="grid gap-2 text-sm">
            <div className="flex items-center justify-between gap-2">
              <span className="text-muted-foreground">{t("Signed-in user")}</span>
              <span className="font-mono font-medium">{me?.username ?? "admin"}</span>
            </div>
            <div className="flex items-center justify-between gap-2">
              <span className="text-muted-foreground">{t("Authentication")}</span>
              <StatusPill active={me?.auth_enabled ?? true} onLabel={t("Enabled")} offLabel={t("Disabled")} />
            </div>
            <div className="flex items-center justify-between gap-2">
              <span className="text-muted-foreground">{t("Session expires")}</span>
              <span className="font-mono text-xs">
                {me?.expires_at ? formatShortDateTime(me.expires_at, { year: true }) : "—"}
              </span>
            </div>
          </CardContent>
        </Card>

        {/* Runner sandbox */}
        <Card>
          <CardHeader>
            <CardTitle className="flex items-center gap-2 text-base">
              <BoxIcon className="text-muted-foreground size-4" aria-hidden="true" />
              {t("Runner sandbox")}
            </CardTitle>
            <CardDescription>{t("Isolated execution daemon status and egress policy sync.")}</CardDescription>
          </CardHeader>
          <CardContent className="grid gap-2 text-sm">
            <div className="flex items-center justify-between gap-2">
              <span className="text-muted-foreground">{t("Status")}</span>
              <span
                className={cn(
                  "inline-flex rounded-md border px-2 py-0.5 text-xs font-medium",
                  sandboxOk ? toneClasses.green : toneClasses.red,
                )}
              >
                {sandboxStatusLabel}
              </span>
            </div>
            <div className="flex items-center justify-between gap-2">
              <span className="text-muted-foreground">{t("Isolation / Lease")}</span>
              <span className="font-mono text-xs">
                {sandbox?.health?.run_isolation ?? "—"} · v{sandbox?.health?.lease_protocol ?? "—"}
              </span>
            </div>
            <div className="flex items-center justify-between gap-2">
              <span className="text-muted-foreground">{t("Workers / Docker")}</span>
              <span className="font-mono text-xs">
                {sandbox?.health?.workers ?? 0} · {sandbox?.health?.docker ? t("Docker OK") : t("No Docker")}
                {sandbox?.health?.version ? ` · ${sandbox.health.version}` : ""}
              </span>
            </div>
            <div className="flex items-center justify-between gap-2">
              <span className="text-muted-foreground">{t("Egress push")}</span>
              <span className="font-mono text-xs">
                {sandbox?.egress?.pushed
                  ? t("Synced ({time})", { time: formatRelativeTime(sandbox.egress.last_push_at) })
                  : t("Pending")}
              </span>
            </div>
            {sandboxError && <p className="text-destructive text-xs">{sandboxError}</p>}
          </CardContent>
        </Card>

        {/* Egress & Proxy pool */}
        <Card>
          <CardHeader>
            <CardTitle className="flex items-center gap-2 text-base">
              <GlobeIcon className="text-muted-foreground size-4" aria-hidden="true" />
              {t("Egress & proxy pool")}
            </CardTitle>
            <CardDescription>{t("Active outbound routing mode and proxy node availability.")}</CardDescription>
          </CardHeader>
          <CardContent className="grid gap-2 text-sm">
            <div className="flex items-center justify-between gap-2">
              <span className="text-muted-foreground">{t("Egress mode")}</span>
              <Badge variant="secondary" className="font-mono">
                {settings.egress.mode}
              </Badge>
            </div>
            <div className="flex items-center justify-between gap-2">
              <span className="text-muted-foreground">{t("Global proxy")}</span>
              <StatusPill active={settings.egress.global_proxy_set} />
            </div>
            <div className="flex items-center justify-between gap-2">
              <span className="text-muted-foreground">{t("Proxy pool nodes")}</span>
              <span className="font-mono text-xs">
                {t("{enabled} enabled / {total} total ({healthy} healthy)", {
                  enabled: enabledProxies,
                  total: proxyNodes.length,
                  healthy: healthyProxies,
                })}
              </span>
            </div>
          </CardContent>
        </Card>

        {/* Automation & Scaling */}
        <Card>
          <CardHeader>
            <CardTitle className="flex items-center gap-2 text-base">
              <SlidersHorizontalIcon className="text-muted-foreground size-4" aria-hidden="true" />
              {t("Automation & scaling")}
            </CardTitle>
            <CardDescription>{t("Concurrency scheduler mode and default run limits.")}</CardDescription>
          </CardHeader>
          <CardContent className="grid gap-2 text-sm">
            <div className="flex items-center justify-between gap-2">
              <span className="text-muted-foreground">{t("Autoscale mode")}</span>
              <Badge variant="secondary" className="font-mono">
                {settings.autoscale.mode}
              </Badge>
            </div>
            <div className="flex items-center justify-between gap-2">
              <span className="text-muted-foreground">{t("Max concurrent runs")}</span>
              <span className="font-mono text-xs">
                {settings.autoscale.max_concurrent_runs > 0
                  ? `${settings.autoscale.max_concurrent_runs} (cap ${settings.autoscale.max_concurrent_cap})`
                  : `${t("Unlimited")} (cap ${settings.autoscale.max_concurrent_cap})`}
              </span>
            </div>
            <div className="flex items-center justify-between gap-2">
              <span className="text-muted-foreground">{t("Default run budget")}</span>
              <span className="font-mono text-xs">
                {settings.defaults.max_rounds > 0 ? t("{count} rounds", { count: settings.defaults.max_rounds }) : "∞"}
                {" · "}
                {settings.defaults.max_duration_sec > 0
                  ? `${Math.round(settings.defaults.max_duration_sec / 60)}m`
                  : "∞"}
              </span>
            </div>
          </CardContent>
        </Card>
      </div>

      {/* Configured summary */}
      <Card>
        <CardHeader>
          <CardTitle className="flex items-center gap-2 text-base">
            <RadarIcon className="text-muted-foreground size-4" aria-hidden="true" />
            {t("Integrations summary")}
          </CardTitle>
          <CardDescription>
            {t("Quick status check of optional external intelligence and notifications.")}
          </CardDescription>
        </CardHeader>
        <CardContent className="grid gap-2.5 sm:grid-cols-2 lg:grid-cols-4">
          <div className="flex items-center justify-between gap-2 rounded-lg border px-3 py-2">
            <span className="text-xs font-medium">{t("Web search")}</span>
            <StatusPill
              active={settings.intel.web_search.enabled}
              onLabel={settings.intel.web_search.provider}
              offLabel={t("Off")}
            />
          </div>
          <div className="flex items-center justify-between gap-2 rounded-lg border px-3 py-2">
            <span className="text-xs font-medium">Shodan</span>
            <StatusPill active={settings.intel.shodan.enabled} onLabel={t("Enabled")} offLabel={t("Off")} />
          </div>
          <div className="flex items-center justify-between gap-2 rounded-lg border px-3 py-2">
            <span className="text-xs font-medium">FOFA</span>
            <StatusPill active={settings.intel.fofa.enabled} onLabel={t("Enabled")} offLabel={t("Off")} />
          </div>
          <div className="flex items-center justify-between gap-2 rounded-lg border px-3 py-2">
            <span className="text-xs font-medium">{t("Notifications")}</span>
            <StatusPill active={settings.notify.enabled} onLabel={t("Enabled")} offLabel={t("Off")} />
          </div>
        </CardContent>
      </Card>

      {/* Quick navigation */}
      <Card>
        <CardHeader>
          <CardTitle className="text-base">{t("Related consoles")}</CardTitle>
          <CardDescription>{t("Jump directly to specialized configuration and monitoring views.")}</CardDescription>
        </CardHeader>
        <CardContent className="flex flex-wrap gap-2">
          <Button asChild variant="outline" size="sm">
            <Link href="/system">
              <ActivityIcon className="size-3.5" aria-hidden="true" />
              {t("System Monitor")}
              <ArrowUpRightIcon className="size-3.5" aria-hidden="true" />
            </Link>
          </Button>
          <Button asChild variant="outline" size="sm">
            <Link href="/models">
              <CpuIcon className="size-3.5" aria-hidden="true" />
              {t("Model channels")}
              <ArrowUpRightIcon className="size-3.5" aria-hidden="true" />
            </Link>
          </Button>
          <Button asChild variant="outline" size="sm">
            <Link href="/usage">
              <GaugeIcon className="size-3.5" aria-hidden="true" />
              {t("LLM Usage")}
              <ArrowUpRightIcon className="size-3.5" aria-hidden="true" />
            </Link>
          </Button>
          <Button asChild variant="outline" size="sm">
            <Link href="/settings?tab=notifications">
              <BellIcon className="size-3.5" aria-hidden="true" />
              {t("Notifications")}
              <ArrowUpRightIcon className="size-3.5" aria-hidden="true" />
            </Link>
          </Button>
        </CardContent>
      </Card>
    </div>
  );
}
