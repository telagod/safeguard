"use client";

import type * as React from "react";

import {
  ActivityIcon,
  BellIcon,
  BotIcon,
  GlobeIcon,
  HardDriveIcon,
  LayoutDashboardIcon,
  RadarIcon,
  RefreshCwIcon,
  ShieldAlertIcon,
  SlidersHorizontalIcon,
  UserRoundIcon,
} from "lucide-react";

import { AccountSection } from "@/components/settings/account-section";
import { AgentsSection } from "@/components/settings/agents-section";
import { AutomationSection } from "@/components/settings/automation-section";
import { IntelSection } from "@/components/settings/intel-section";
import { NetworkSection } from "@/components/settings/network-section";
import { NotificationsSection } from "@/components/settings/notifications-section";
import { OverviewSection } from "@/components/settings/overview-section";
import { SeverityPolicySection } from "@/components/settings/severity-policy-section";
import { StorageSection } from "@/components/settings/storage-section";
import { TrafficSection } from "@/components/settings/traffic-section";
import { PageHeader } from "@/components/shell/app-shell";
import { Alert, AlertDescription } from "@/components/ui/alert";
import { Button } from "@/components/ui/button";
import { Select, SelectContent, SelectItem, SelectTrigger, SelectValue } from "@/components/ui/select";
import { Skeleton } from "@/components/ui/skeleton";
import { useQueryState } from "@/hooks/use-query-state";
import { useSnapshot } from "@/hooks/use-snapshot";
import { t } from "@/i18n";
import { api } from "@/lib/api";
import { cn } from "@/lib/utils";

const SETTINGS_TABS = [
  "overview",
  "agents",
  "network",
  "traffic",
  "storage",
  "intel",
  "automation",
  "severity",
  "notifications",
  "account",
] as const;
type SettingsTab = (typeof SETTINGS_TABS)[number];

export default function SettingsPage() {
  const [tab, setTab] = useQueryState("tab", "overview", SETTINGS_TABS);

  const navItems: { id: SettingsTab; label: string; icon: React.ComponentType<{ className?: string }> }[] = [
    { id: "overview", label: t("Overview"), icon: LayoutDashboardIcon },
    { id: "agents", label: t("Bots & Scheduling"), icon: BotIcon },
    { id: "network", label: t("Network & egress"), icon: GlobeIcon },
    { id: "traffic", label: t("Traffic & forensics"), icon: ActivityIcon },
    { id: "storage", label: t("Storage & cleanup"), icon: HardDriveIcon },
    { id: "intel", label: t("External intelligence"), icon: RadarIcon },
    { id: "automation", label: t("Automation & scaling"), icon: SlidersHorizontalIcon },
    { id: "severity", label: t("评级与分类标准"), icon: ShieldAlertIcon },
    { id: "notifications", label: t("Notifications"), icon: BellIcon },
    { id: "account", label: t("Account"), icon: UserRoundIcon },
  ];

  const needsSettings = tab !== "notifications" && tab !== "severity" && tab !== "account";
  const needsMe = tab === "overview" || tab === "account";
  const needsSandbox = tab === "overview" || tab === "automation";
  const needsProxyPool = tab === "overview" || tab === "network";
  const needsQueue = tab === "automation";
  const needsProfiles = tab === "agents";

  const settingsSnap = useSnapshot(
    needsSettings ? "settings:core" : null,
    (signal) => api.settings(signal),
    30_000,
  );
  const meSnap = useSnapshot(
    needsMe ? "settings:me" : null,
    (signal) => api.me(signal).catch(() => undefined),
    0,
  );
  const sandboxSnap = useSnapshot(
    needsSandbox ? "settings:sandbox" : null,
    (signal) => api.systemSandbox(signal).catch(() => undefined),
    15_000,
  );
  const proxyPoolSnap = useSnapshot(
    needsProxyPool ? "settings:proxy-pool" : null,
    (signal) => api.proxyPool(signal).catch(() => ({ items: [], status: { pushed: false } })),
    15_000,
  );
  const queueSnap = useSnapshot(
    needsQueue ? "settings:queue" : null,
    (signal) => api.systemQueue(signal).catch(() => undefined),
    15_000,
  );
  const profilesSnap = useSnapshot(
    needsProfiles ? "settings:profiles" : null,
    async (signal) => {
      const res = await api.llmProfiles(signal).catch(() => ({ profiles: [], items: [] }));
      return res.profiles ?? res.items ?? [];
    },
    0,
  );

  const auditSnap = useSnapshot(
    tab === "traffic" ? "settings:audit" : null,
    (signal) => api.auditLog(20, signal),
    15_000,
  );

  const metricsSnap = useSnapshot(
    tab === "automation" ? "settings:metrics" : null,
    (signal) => api.systemMetrics(signal).catch(() => undefined),
    15_000,
  );

  const settingsRes = settingsSnap.value;
  const proxyPool = proxyPoolSnap.value ?? { items: [], status: { pushed: false } };
  const isRefreshing =
    settingsSnap.refreshing ||
    (needsMe && meSnap.refreshing) ||
    (needsSandbox && sandboxSnap.refreshing) ||
    (needsProxyPool && proxyPoolSnap.refreshing) ||
    (needsQueue && queueSnap.refreshing) ||
    (needsProfiles && profilesSnap.refreshing) ||
    (tab === "traffic" && auditSnap.refreshing) ||
    (tab === "automation" && metricsSnap.refreshing);

  function refreshActiveTab() {
    if (needsSettings) void settingsSnap.refresh(true);
    if (needsMe) void meSnap.refresh(true);
    if (needsSandbox) void sandboxSnap.refresh(true);
    if (needsProxyPool) void proxyPoolSnap.refresh(true);
    if (needsQueue) void queueSnap.refresh(true);
    if (needsProfiles) void profilesSnap.refresh(true);
    if (tab === "traffic") void auditSnap.refresh(true);
    if (tab === "automation") void metricsSnap.refresh(true);
  }

  return (
    <div className="grid gap-4">
      <PageHeader
        title={t("Settings")}
        description={t(
          "Configure notification channels, egress routing, external intelligence, retention, and account security.",
        )}
        actions={
          tab !== "notifications" &&
          tab !== "severity" && (
            <Button type="button" variant="outline" size="sm" onClick={refreshActiveTab}>
              <RefreshCwIcon className={isRefreshing ? "animate-spin" : undefined} />
              {t("Refresh")}
            </Button>
          )
        }
      />

      {needsSettings && settingsSnap.error && (
        <Alert variant="destructive">
          <AlertDescription>{settingsSnap.error.message}</AlertDescription>
        </Alert>
      )}

      <div className="grid min-w-0 gap-5 md:grid-cols-[minmax(190px,220px)_minmax(0,1fr)]">
        {/* Category nav: compact selector + scrollable tabs on mobile, sticky vertical rail on desktop */}
        <nav aria-label={t("Settings sections")} className="min-w-0">
          <div className="mb-2 md:hidden">
            <Select value={tab} onValueChange={(v) => setTab(v as SettingsTab)}>
              <SelectTrigger className="w-full" aria-label={t("Settings sections")}>
                <SelectValue />
              </SelectTrigger>
              <SelectContent>
                {navItems.map((item) => (
                  <SelectItem key={item.id} value={item.id}>
                    {item.label}
                  </SelectItem>
                ))}
              </SelectContent>
            </Select>
          </div>
          <div className="hidden gap-1 md:sticky md:top-16 md:flex md:flex-col">
            {navItems.map((item) => {
              const Icon = item.icon;
              const active = tab === item.id;
              return (
                <button
                  key={item.id}
                  type="button"
                  aria-current={active ? "page" : undefined}
                  onClick={() => setTab(item.id)}
                  className={cn(
                    "focus-visible:outline-ring inline-flex w-full shrink-0 items-center gap-2 rounded-lg px-3 py-2 text-left text-sm font-medium transition-colors focus-visible:outline-2",
                    active
                      ? "bg-secondary text-secondary-foreground"
                      : "text-muted-foreground hover:bg-muted/60 hover:text-foreground",
                  )}
                >
                  <Icon className="size-4 shrink-0" aria-hidden="true" />
                  <span className="truncate">{item.label}</span>
                </button>
              );
            })}
          </div>
        </nav>

        {/* Active section content */}
        <div className="min-w-0">
          {tab === "notifications" && <NotificationsSection />}
          {tab === "severity" && <SeverityPolicySection />}
          {tab === "account" &&
            (meSnap.refreshing && meSnap.value === undefined ? (
              <div className="grid gap-4">
                <Skeleton className="h-44 w-full rounded-xl" />
                <Skeleton className="h-44 w-full rounded-xl" />
              </div>
            ) : (
              <AccountSection me={meSnap.value} />
            ))}
          {needsSettings && !settingsRes && (
            <div className="grid gap-4">
              <Skeleton className="h-44 w-full rounded-xl" />
              <Skeleton className="h-44 w-full rounded-xl" />
            </div>
          )}
          {needsSettings && settingsRes && (
            <>
              {tab === "overview" && (
                <OverviewSection
                  settings={settingsRes.settings}
                  me={meSnap.value}
                  sandbox={sandboxSnap.value}
                  proxyNodes={proxyPool.items}
                />
              )}
              {tab === "agents" && (
                <AgentsSection
                  agents={settingsRes.settings.agents}
                  profiles={profilesSnap.value ?? []}
                  onSaved={() => settingsSnap.refresh(true)}
                />
              )}
              {tab === "network" && (
                <NetworkSection
                  egress={settingsRes.settings.egress}
                  egressStatus={settingsRes.egress}
                  proxyNodes={proxyPool.items}
                  proxyStatus={proxyPool.status}
                  onSaved={() => settingsSnap.refresh(true)}
                  onProxyChanged={() => proxyPoolSnap.refresh(true)}
                />
              )}
              {tab === "traffic" && (
                <TrafficSection
                  retention={settingsRes.settings.retention}
                  auditEntries={auditSnap.value?.items ?? []}
                  onSaved={() => settingsSnap.refresh(true)}
                  onAuditRefresh={() => auditSnap.refresh(true)}
                />
              )}
              {tab === "storage" && (
                <StorageSection
                  retention={settingsRes.settings.retention}
                  onSaved={() => settingsSnap.refresh(true)}
                />
              )}
              {tab === "intel" && (
                <IntelSection intel={settingsRes.settings.intel} onSaved={() => settingsSnap.refresh(true)} />
              )}
              {tab === "automation" && (
                <AutomationSection
                  autoscale={settingsRes.settings.autoscale}
                  defaults={settingsRes.settings.defaults}
                  queue={queueSnap.value}
                  sandbox={sandboxSnap.value}
                  metrics={metricsSnap.value}
                  onSaved={() => settingsSnap.refresh(true)}
                />
              )}
            </>
          )}
        </div>
      </div>
    </div>
  );
}
