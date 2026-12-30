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

  const mainSnap = useSnapshot(
    tab === "notifications" || tab === "severity" ? null : "settings:main",
    async (signal) => {
      const [settingsRes, me, sandbox, proxyPool, queue, profilesRes] = await Promise.all([
        api.settings(signal),
        api.me(signal).catch(() => undefined),
        api.systemSandbox(signal).catch(() => undefined),
        api.proxyPool(signal).catch(() => ({ items: [], status: { pushed: false } })),
        api.systemQueue(signal).catch(() => undefined),
        api.llmProfiles(signal).catch(() => ({ profiles: [], items: [] })),
      ]);
      return {
        settingsRes,
        me,
        sandbox,
        proxyPool,
        queue,
        profiles: profilesRes.profiles ?? profilesRes.items ?? [],
      };
    },
    10_000,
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

  const data = mainSnap.value;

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
            <Button
              type="button"
              variant="outline"
              size="sm"
              onClick={() => {
                void mainSnap.refresh(true);
                if (tab === "traffic") void auditSnap.refresh(true);
              }}
            >
              <RefreshCwIcon className={mainSnap.refreshing ? "animate-spin" : undefined} />
              {t("Refresh")}
            </Button>
          )
        }
      />

      {mainSnap.error && (
        <Alert variant="destructive">
          <AlertDescription>{mainSnap.error.message}</AlertDescription>
        </Alert>
      )}

      <div className="grid gap-6 md:grid-cols-[210px_minmax(0,1fr)]">
        {/* Category nav: horizontal scroll on mobile, sticky vertical rail on desktop */}
        <nav aria-label={t("Settings sections")} className="min-w-0">
          <div className="flex gap-1 overflow-x-auto pb-1 md:sticky md:top-16 md:flex-col md:overflow-visible md:pb-0">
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
                    "focus-visible:outline-ring inline-flex shrink-0 items-center gap-2 rounded-lg px-3 py-2 text-left text-sm font-medium transition-colors focus-visible:outline-2 md:w-full",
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
          {tab !== "notifications" && tab !== "severity" && !data && (
            <div className="grid gap-4">
              <Skeleton className="h-44 w-full rounded-xl" />
              <Skeleton className="h-44 w-full rounded-xl" />
            </div>
          )}
          {tab !== "notifications" && tab !== "severity" && data && (
            <>
              {tab === "overview" && (
                <OverviewSection
                  settings={data.settingsRes.settings}
                  me={data.me}
                  sandbox={data.sandbox}
                  proxyNodes={data.proxyPool.items}
                />
              )}
              {tab === "agents" && (
                <AgentsSection
                  agents={data.settingsRes.settings.agents}
                  profiles={data.profiles}
                  onSaved={() => mainSnap.refresh(true)}
                />
              )}
              {tab === "network" && (
                <NetworkSection
                  egress={data.settingsRes.settings.egress}
                  egressStatus={data.settingsRes.egress}
                  proxyNodes={data.proxyPool.items}
                  proxyStatus={data.proxyPool.status}
                  onSaved={() => mainSnap.refresh(true)}
                  onProxyChanged={() => mainSnap.refresh(true)}
                />
              )}
              {tab === "traffic" && (
                <TrafficSection
                  retention={data.settingsRes.settings.retention}
                  auditEntries={auditSnap.value?.items ?? []}
                  onSaved={() => mainSnap.refresh(true)}
                  onAuditRefresh={() => auditSnap.refresh(true)}
                />
              )}
              {tab === "storage" && (
                <StorageSection
                  retention={data.settingsRes.settings.retention}
                  onSaved={() => mainSnap.refresh(true)}
                />
              )}
              {tab === "intel" && (
                <IntelSection intel={data.settingsRes.settings.intel} onSaved={() => mainSnap.refresh(true)} />
              )}
              {tab === "automation" && (
                <AutomationSection
                  autoscale={data.settingsRes.settings.autoscale}
                  defaults={data.settingsRes.settings.defaults}
                  queue={data.queue}
                  sandbox={data.sandbox}
                  metrics={metricsSnap.value}
                  onSaved={() => mainSnap.refresh(true)}
                />
              )}
              {tab === "account" && <AccountSection me={data.me} />}
            </>
          )}
        </div>
      </div>
    </div>
  );
}
