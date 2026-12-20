"use client";

import * as React from "react";

import Link from "next/link";

import {
  ActivityIcon,
  ArrowRightLeftIcon,
  CheckCircle2Icon,
  ExternalLinkIcon,
  GlobeIcon,
  LayersIcon,
  PencilIcon,
  PlusIcon,
  RefreshCwIcon,
  RouteIcon,
  ServerIcon,
  ShieldCheckIcon,
  Trash2Icon,
  TriangleAlertIcon,
} from "lucide-react";
import { toast } from "sonner";

import {
  AlertDialog,
  AlertDialogAction,
  AlertDialogCancel,
  AlertDialogContent,
  AlertDialogDescription,
  AlertDialogFooter,
  AlertDialogHeader,
  AlertDialogTitle,
} from "@/components/ui/alert-dialog";
import { Badge } from "@/components/ui/badge";
import { Button } from "@/components/ui/button";
import { Card, CardContent, CardDescription, CardHeader, CardTitle } from "@/components/ui/card";
import {
  Dialog,
  DialogContent,
  DialogDescription,
  DialogFooter,
  DialogHeader,
  DialogTitle,
} from "@/components/ui/dialog";
import { Input } from "@/components/ui/input";
import { Label } from "@/components/ui/label";
import { Select, SelectContent, SelectItem, SelectTrigger, SelectValue } from "@/components/ui/select";
import { Switch } from "@/components/ui/switch";
import { Table, TableBody, TableCell, TableHead, TableHeader, TableRow } from "@/components/ui/table";
import { Tabs, TabsContent, TabsList, TabsTrigger } from "@/components/ui/tabs";
import { Textarea } from "@/components/ui/textarea";
import { intlLocale, t } from "@/i18n";
import { api } from "@/lib/api";
import type { ProxyIsolationStatus, ProxyPoolEntry, ProxyPoolRotateMode, Settings } from "@/lib/types";

import type { ProxyRotationSettings, SystemSettingsPageAction } from "./_state/system-settings-page.reducer";

export type SettingsCategoryKey = "proxy" | "traffic" | "runtime" | "search" | "agent";
type EgressMode = "direct" | "manual" | "pool";

const INTERVAL_PRESETS = [
  { label: "60s", seconds: "60" },
  { label: "5m", seconds: "300" },
  { label: "15m", seconds: "900" },
  { label: "30m", seconds: "1800" },
];

function deriveLabelFromAddress(raw: string, fallbackIndex: number): string {
  try {
    const parsed = new URL(raw.trim());
    if (parsed.host) return parsed.host;
  } catch {
    /* ignore malformed URL; caller/backend handles validation */
  }
  return `Proxy #${fallbackIndex}`;
}

function parseBatchProxyLine(line: string, index: number): { label: string; address: string } | null {
  const trimmed = line.trim();
  if (!trimmed || trimmed.startsWith("#")) return null;
  const sepIdx = trimmed.search(/\s*[|,]\s*/);
  if (sepIdx > 0) {
    const match = /^(.*?)\s*[|,]\s*(.+)$/.exec(trimmed);
    if (match && /^(https?|socks5):\/\//i.test(match[2].trim())) {
      const label = match[1].trim() || deriveLabelFromAddress(match[2], index);
      return { label, address: match[2].trim() };
    }
  }
  return {
    label: deriveLabelFromAddress(trimmed, index),
    address: trimmed,
  };
}

function formatCheckTimestamp(iso: string | null): string {
  if (!iso) return t("Never checked");
  const ms = Date.parse(iso);
  if (!Number.isFinite(ms)) return t("Never checked");
  return new Date(ms).toLocaleString(intlLocale, {
    month: "2-digit",
    day: "2-digit",
    hour: "2-digit",
    minute: "2-digit",
  });
}

function rotationSummary(mode: ProxyPoolRotateMode, intervalSec: string): string {
  if (mode === "per_request") return t("Per-request rotation (MITM)");
  if (mode === "sticky") return t("Sticky per-target rotation");
  if (mode === "interval") {
    const n = Number(intervalSec);
    if (Number.isFinite(n) && n >= 60 && n % 60 === 0) {
      return t("Every {minutes}m", { minutes: n / 60 });
    }
    return t("Every {seconds}s", { seconds: intervalSec || "300" });
  }
  return t("Manual activation");
}

function formatProxyCheckError(raw?: string): string {
  const s = (raw ?? "").trim();
  switch (s) {
    case "proxy authentication failed":
      return t("Proxy authentication failed (407)");
    case "proxy did not respond within 15s":
      return t("Proxy did not respond within 15s");
    case "proxy connection refused":
      return t("Proxy connection refused");
    case "proxy host DNS lookup failed":
      return t("Proxy host DNS lookup failed");
    case "SOCKS5 proxy handshake/auth failed":
      return t("SOCKS5 proxy handshake/auth failed");
    case "TLS handshake failed through proxy":
      return t("TLS handshake failed through proxy");
    case "could not connect through the proxy":
      return t("Could not connect through the proxy");
    case "no enabled proxy pool entries configured":
      return t("No enabled proxy pool entries configured");
    case "all enabled proxies failed health check":
      return t("All enabled proxies failed health check");
    default:
      return s;
  }
}

interface ProxyNetworkSectionProps {
  loaded: boolean;
  trafficCapture: boolean;
  webSearchEnabled: boolean;
  webSearchProxy: string;
  globalProxyInput: string;
  globalProxySet: boolean;
  globalProxyPoolEntry: { id: number; label: string } | null;
  privateEgressProxyInput: string;
  privateEgressProxySet: boolean;
  savingPrivateEgress: boolean;
  proxyRotation: ProxyRotationSettings;
  proxyIsolationStatus: ProxyIsolationStatus;
  proxyIsolationError: string;
  savingGlobalProxy: boolean;
  testingGlobalProxy: boolean;
  savingRotation: boolean;
  dispatch: React.Dispatch<SystemSettingsPageAction>;
  onApplySettings: (s: Settings) => void;
  onJumpCategory: (category: SettingsCategoryKey) => void;
  onToggleTrafficCapture: (enabled: boolean) => void;
}

export function ProxyNetworkSection({
  loaded,
  trafficCapture,
  webSearchEnabled,
  webSearchProxy,
  globalProxyInput,
  globalProxySet,
  globalProxyPoolEntry,
  privateEgressProxyInput,
  privateEgressProxySet,
  savingPrivateEgress,
  proxyRotation,
  proxyIsolationStatus,
  proxyIsolationError,
  savingGlobalProxy,
  testingGlobalProxy,
  savingRotation,
  dispatch,
  onApplySettings,
  onJumpCategory,
  onToggleTrafficCapture,
}: ProxyNetworkSectionProps) {
  const [poolEntries, setPoolEntries] = React.useState<ProxyPoolEntry[]>([]);
  const [poolLoaded, setPoolLoaded] = React.useState(false);
  const [poolBusy, setPoolBusy] = React.useState(false);
  const [rotating, setRotating] = React.useState(false);
  const [checkingAll, setCheckingAll] = React.useState(false);
  const [rowBusyId, setRowBusyId] = React.useState<number | null>(null);
  const [checkingId, setCheckingId] = React.useState<number | null>(null);
  const [switchingDirect, setSwitchingDirect] = React.useState(false);

  // Add dialog state
  const [addOpen, setAddOpen] = React.useState(false);
  const [addTab, setAddTab] = React.useState<"single" | "batch">("single");
  const [newLabel, setNewLabel] = React.useState("");
  const [newAddress, setNewAddress] = React.useState("");
  const [newEnabled, setNewEnabled] = React.useState(true);
  const [batchText, setBatchText] = React.useState("");
  const [addSubmitting, setAddSubmitting] = React.useState(false);

  // Edit dialog state
  const [editTarget, setEditTarget] = React.useState<ProxyPoolEntry | null>(null);
  const [editLabel, setEditLabel] = React.useState("");
  const [editAddress, setEditAddress] = React.useState("");
  const [editEnabled, setEditEnabled] = React.useState(true);
  const [editSubmitting, setEditSubmitting] = React.useState(false);

  // Delete dialog state
  const [deleteTarget, setDeleteTarget] = React.useState<ProxyPoolEntry | null>(null);
  const [deleteSubmitting, setDeleteSubmitting] = React.useState(false);

  const serverMode: EgressMode =
    globalProxyPoolEntry || proxyRotation.mode !== "off" ? "pool" : globalProxySet ? "manual" : "direct";
  const [selectedMode, setSelectedMode] = React.useState<EgressMode>(serverMode);
  const prevServerModeRef = React.useRef<EgressMode>(serverMode);

  React.useEffect(() => {
    if (prevServerModeRef.current !== serverMode) {
      prevServerModeRef.current = serverMode;
      setSelectedMode(serverMode);
    }
  }, [serverMode]);

  const loadPool = React.useCallback(async (quiet = false) => {
    if (!quiet) setPoolBusy(true);
    try {
      const resp = await api.proxyPool();
      setPoolEntries(Array.isArray(resp.entries) ? resp.entries : []);
    } catch (e) {
      if (!quiet) {
        toast.error(t("Failed to load proxy pool: {error}", { error: (e as Error).message }));
      }
    } finally {
      setPoolLoaded(true);
      if (!quiet) setPoolBusy(false);
    }
  }, []);

  React.useEffect(() => {
    void loadPool(false);
  }, [loadPool]);

  const refreshAll = React.useCallback(async () => {
    const [s, p] = await Promise.all([api.settings(), api.proxyPool()]);
    onApplySettings(s);
    setPoolEntries(Array.isArray(p.entries) ? p.entries : []);
  }, [onApplySettings]);

  const switchToDirect = async () => {
    setSwitchingDirect(true);
    try {
      const updated = await api.setSettings({ global_proxy: "", proxy_pool_rotate_mode: "off" });
      onApplySettings(updated);
      await loadPool(true);
      toast.success(t("Cleared global proxy (direct connection)"));
    } catch (e) {
      toast.error(t("Save failed: {error}", { error: (e as Error).message }));
    } finally {
      setSwitchingDirect(false);
    }
  };

  const saveManualProxy = async () => {
    dispatch({ type: "request/started", key: "globalProxy" });
    try {
      const s = await api.setSettings({ global_proxy: globalProxyInput.trim() });
      onApplySettings(s);
      await loadPool(true);
      toast.success(globalProxyInput.trim() ? t("Saved global proxy") : t("Cleared global proxy (direct connection)"));
    } catch (e) {
      toast.error(t("Save failed: {error}", { error: (e as Error).message }));
    } finally {
      dispatch({ type: "request/finished", key: "globalProxy" });
    }
  };

  const savePrivateEgressProxy = async () => {
    dispatch({ type: "request/started", key: "privateEgress" });
    try {
      const s = await api.setSettings({ private_egress_proxy: privateEgressProxyInput.trim() });
      onApplySettings(s);
      await refreshAll();
      toast.success(
        privateEgressProxyInput.trim() ? t("Saved private egress route") : t("Cleared private egress route"),
      );
    } catch (e) {
      toast.error(t("Save failed: {error}", { error: (e as Error).message }));
    } finally {
      dispatch({ type: "request/finished", key: "privateEgress" });
    }
  };

  const testManualProxy = async () => {
    dispatch({ type: "request/started", key: "globalProxyTest" });
    try {
      const r = await api.testGlobalProxy(globalProxyInput.trim());
      if (!r.ok) {
        toast.error(
          t("Proxy test failed: {error}", {
            error: formatProxyCheckError(r.error) || t("unknown error"),
          }),
        );
      } else if (r.ip) {
        toast.success(
          t("Proxy test succeeded · {latency} ms · egress IP {ip}", { latency: r.latency_ms ?? 0, ip: r.ip }),
        );
      } else {
        toast.success(t("Proxy test succeeded · {latency} ms", { latency: r.latency_ms ?? 0 }));
      }
      api
        .settings()
        .then(onApplySettings)
        .catch(() => undefined);
    } catch (e) {
      toast.error(t("Proxy test failed: {error}", { error: (e as Error).message }));
    } finally {
      dispatch({ type: "request/finished", key: "globalProxyTest" });
    }
  };

  const saveRotationStrategy = async () => {
    const intervalNum = Number(proxyRotation.intervalSec);
    if (
      proxyRotation.mode === "interval" &&
      (!Number.isInteger(intervalNum) || intervalNum < 30 || intervalNum > 86400)
    ) {
      toast.error(t("Rotation interval must be an integer between 30 and 86400 seconds"));
      return;
    }
    dispatch({ type: "request/started", key: "proxyRotation" });
    try {
      const updated = await api.setSettings({
        proxy_pool_rotate_mode: proxyRotation.mode,
        proxy_pool_rotate_interval_sec: Number.isInteger(intervalNum) ? intervalNum : 300,
        proxy_pool_skip_unhealthy: proxyRotation.skipUnhealthy,
      });
      onApplySettings(updated);
      await loadPool(true);
      toast.success(t("Saved proxy pool rotation strategy"));
    } catch (e) {
      toast.error(t("Save failed: {error}", { error: (e as Error).message }));
    } finally {
      dispatch({ type: "request/finished", key: "proxyRotation" });
    }
  };

  const handleRotateNow = async () => {
    setRotating(true);
    try {
      const res = await api.rotateProxyPool();
      await refreshAll();
      const ipText = res.entry.egress_ip ? ` (${res.entry.egress_ip})` : "";
      toast.success(t("Rotated active proxy to {label}", { label: `${res.entry.label}${ipText}` }));
    } catch (e) {
      toast.error(t("Proxy rotation failed: {error}", { error: (e as Error).message }));
    } finally {
      setRotating(false);
    }
  };

  const handleCheckAll = async () => {
    setCheckingAll(true);
    try {
      const res = await api.checkAllProxyPoolEntries();
      setPoolEntries(Array.isArray(res.entries) ? res.entries : []);
      api
        .settings()
        .then(onApplySettings)
        .catch(() => undefined);
      if (res.checked > 0 && res.ok_count === 0) {
        const firstReason = Object.values(res.errors ?? {})[0];
        toast.error(
          t("All {checked} nodes failed ({error}) — outbound traffic blocked", {
            checked: res.checked,
            error: formatProxyCheckError(firstReason) || t("All enabled proxies failed health check"),
          }),
        );
      } else if (res.failed_count > 0) {
        toast.warning(
          t("Checked {checked} nodes · {ok} healthy · {failed} failed", {
            checked: res.checked,
            ok: res.ok_count,
            failed: res.failed_count,
          }),
        );
      } else {
        toast.success(
          t("Checked {checked} nodes · {ok} healthy · {failed} failed", {
            checked: res.checked,
            ok: res.ok_count,
            failed: res.failed_count,
          }),
        );
      }
    } catch (e) {
      toast.error(t("Proxy pool check failed: {error}", { error: (e as Error).message }));
    } finally {
      setCheckingAll(false);
    }
  };

  const handleActivateEntry = async (entry: ProxyPoolEntry) => {
    setRowBusyId(entry.id);
    try {
      await api.activateProxyPoolEntry(entry.id);
      await refreshAll();
      toast.success(t("Activated proxy node {label}", { label: entry.label }));
    } catch (e) {
      toast.error(t("Failed to activate proxy node: {error}", { error: (e as Error).message }));
    } finally {
      setRowBusyId(null);
    }
  };

  const handleCheckEntry = async (entry: ProxyPoolEntry) => {
    setCheckingId(entry.id);
    try {
      const res = await api.checkProxyPoolEntry(entry.id);
      setPoolEntries((prev) => prev.map((item) => (item.id === entry.id ? res.entry : item)));
      api
        .settings()
        .then(onApplySettings)
        .catch(() => undefined);
      if (res.ok) {
        if (res.ip) {
          toast.success(
            t("Proxy test succeeded · {latency} ms · egress IP {ip}", {
              latency: res.latency_ms ?? 0,
              ip: res.ip,
            }),
          );
        } else {
          toast.success(t("Proxy test succeeded · {latency} ms", { latency: res.latency_ms ?? 0 }));
        }
      } else {
        toast.error(
          t("Proxy test failed: {error}", {
            error: formatProxyCheckError(res.error) || t("unknown error"),
          }),
        );
      }
    } catch (e) {
      toast.error(t("Proxy test failed: {error}", { error: (e as Error).message }));
    } finally {
      setCheckingId(null);
    }
  };

  const handleToggleEntry = async (entry: ProxyPoolEntry, enabled: boolean) => {
    setRowBusyId(entry.id);
    try {
      const updated = await api.updateProxyPoolEntry(entry.id, { enabled });
      setPoolEntries((prev) => prev.map((item) => (item.id === entry.id ? updated : item)));
    } catch (e) {
      toast.error(t("Save failed: {error}", { error: (e as Error).message }));
    } finally {
      setRowBusyId(null);
    }
  };

  const submitAddSingle = async () => {
    const addr = newAddress.trim();
    if (!addr) {
      toast.error(t("Proxy address is required"));
      return;
    }
    const label = newLabel.trim() || deriveLabelFromAddress(addr, poolEntries.length + 1);
    setAddSubmitting(true);
    try {
      await api.createProxyPoolEntry({ label, address: addr, enabled: newEnabled });
      await loadPool(true);
      setAddOpen(false);
      setNewLabel("");
      setNewAddress("");
      setNewEnabled(true);
      toast.success(t("Added proxy node {label}", { label }));
    } catch (e) {
      toast.error(t("Failed to add proxy node: {error}", { error: (e as Error).message }));
    } finally {
      setAddSubmitting(false);
    }
  };

  const submitAddBatch = async () => {
    const lines = batchText.split(/\r?\n/);
    const parsed = lines
      .map((line, i) => parseBatchProxyLine(line, poolEntries.length + i + 1))
      .filter((item): item is { label: string; address: string } => item !== null);
    if (!parsed.length) {
      toast.error(t("Paste at least one proxy URL"));
      return;
    }
    setAddSubmitting(true);
    let added = 0;
    let failed = 0;
    let firstErr = "";
    try {
      for (const item of parsed) {
        try {
          await api.createProxyPoolEntry({ label: item.label, address: item.address, enabled: true });
          added++;
        } catch (e) {
          failed++;
          if (!firstErr) firstErr = (e as Error).message;
        }
      }
      await loadPool(true);
      if (added > 0 && failed === 0) {
        setAddOpen(false);
        setBatchText("");
        toast.success(t("Imported {added} proxy nodes", { added }));
      } else if (added > 0) {
        toast.warning(t("Imported {added} nodes · {failed} failed ({error})", { added, failed, error: firstErr }));
      } else {
        toast.error(t("Batch import failed: {error}", { error: firstErr || t("unknown error") }));
      }
    } finally {
      setAddSubmitting(false);
    }
  };

  const openEdit = (entry: ProxyPoolEntry) => {
    setEditTarget(entry);
    setEditLabel(entry.label);
    setEditAddress("");
    setEditEnabled(entry.enabled);
  };

  const submitEdit = async () => {
    if (!editTarget) return;
    const label = editLabel.trim();
    if (!label) {
      toast.error(t("Label is required"));
      return;
    }
    const patch: { label: string; address?: string; enabled?: boolean } = { label };
    if (editAddress.trim()) patch.address = editAddress.trim();
    if (!editTarget.active) patch.enabled = editEnabled;
    setEditSubmitting(true);
    try {
      await api.updateProxyPoolEntry(editTarget.id, patch);
      await refreshAll();
      setEditTarget(null);
      toast.success(t("Updated proxy node {label}", { label }));
    } catch (e) {
      toast.error(t("Save failed: {error}", { error: (e as Error).message }));
    } finally {
      setEditSubmitting(false);
    }
  };

  const submitDelete = async () => {
    if (!deleteTarget) return;
    setDeleteSubmitting(true);
    try {
      await api.deleteProxyPoolEntry(deleteTarget.id);
      await loadPool(true);
      toast.success(t("Deleted proxy node {label}", { label: deleteTarget.label }));
      setDeleteTarget(null);
    } catch (e) {
      toast.error(t("Delete failed: {error}", { error: (e as Error).message }));
    } finally {
      setDeleteSubmitting(false);
    }
  };

  const activeEntry = poolEntries.find((e) => e.active) ?? null;
  const enabledCount = poolEntries.filter((e) => e.enabled).length;
  const healthyCount = poolEntries.filter((e) => e.enabled && e.last_check_ok === true).length;

  return (
    <div className="space-y-4">
      {proxyIsolationStatus === "unavailable" && (
        <div
          role="alert"
          className="border-destructive/50 bg-destructive/10 text-destructive flex items-start gap-3 rounded-lg border p-4 text-sm"
        >
          <TriangleAlertIcon className="mt-0.5 size-5 shrink-0" />
          <div className="space-y-1">
            <p className="font-semibold">{t("Proxy IP isolation enforced — outbound traffic blocked")}</p>
            <p className="text-xs leading-relaxed opacity-90">
              {t(
                "All configured egress proxies are currently unavailable. Task startup, resume, and outbound requests are refused with no direct connection fallback until at least one proxy recovers or you switch to direct connection.",
              )}
            </p>
            {proxyIsolationError && (
              <p className="font-mono text-xs">
                {t("Reason: {reason}", { reason: formatProxyCheckError(proxyIsolationError) })}
              </p>
            )}
          </div>
        </div>
      )}

      {/* Three clearly separated egress channels */}
      <Card>
        <CardHeader>
          <CardTitle className="flex items-center gap-2 text-base">
            <RouteIcon className="size-4" />
            {t("Outbound proxy scopes")}
          </CardTitle>
          <CardDescription>
            {t("SAFEGUARD keeps destination traffic, web search, and LLM APIs on independent proxy channels.")}
          </CardDescription>
        </CardHeader>
        <CardContent className="grid gap-3 md:grid-cols-3">
          <div className="bg-muted/30 flex flex-col justify-between gap-2 rounded-lg border p-3">
            <div className="flex items-center justify-between gap-2">
              <span className="text-sm font-medium">{t("Destination egress")}</span>
              {serverMode === "pool" ? (
                <Badge className="bg-emerald-500/15 text-emerald-600 dark:text-emerald-400" variant="secondary">
                  {t("Proxy pool")}
                </Badge>
              ) : serverMode === "manual" ? (
                <Badge variant="secondary">{t("Single proxy")}</Badge>
              ) : (
                <Badge variant="outline">{t("Direct")}</Badge>
              )}
            </div>
            <p className="text-muted-foreground text-xs leading-relaxed">
              {serverMode === "pool" && globalProxyPoolEntry ? (
                <>
                  {t("Active node: {label}", {
                    label: activeEntry?.egress_ip
                      ? `${globalProxyPoolEntry.label} (${activeEntry.egress_ip})`
                      : globalProxyPoolEntry.label,
                  })}
                  {" · "}
                  {rotationSummary(proxyRotation.mode, proxyRotation.intervalSec)}
                </>
              ) : serverMode === "manual" ? (
                t("All destination traffic exits through a single static upstream proxy.")
              ) : (
                t("Agents connect directly to destination endpoints without an upstream proxy.")
              )}
            </p>
          </div>

          <div className="bg-muted/30 flex flex-col justify-between gap-2 rounded-lg border p-3">
            <div className="flex items-center justify-between gap-2">
              <span className="text-sm font-medium">{t("Web search egress")}</span>
              <Badge variant={webSearchProxy.trim() ? "secondary" : "outline"}>
                {webSearchEnabled ? (webSearchProxy.trim() ? t("Dedicated proxy") : t("Direct")) : t("Disabled")}
              </Badge>
            </div>
            <div className="flex items-end justify-between gap-2">
              <p className="text-muted-foreground text-xs leading-relaxed">
                {t("Applies only to search engine API requests (DuckDuckGo / Brave / Tavily / Keenable).")}
              </p>
              <Button
                type="button"
                variant="ghost"
                size="sm"
                className="h-7 shrink-0 px-2 text-xs"
                onClick={() => onJumpCategory("search")}
              >
                {t("Configure")}
              </Button>
            </div>
          </div>

          <div className="bg-muted/30 flex flex-col justify-between gap-2 rounded-lg border p-3">
            <div className="flex items-center justify-between gap-2">
              <span className="text-sm font-medium">{t("LLM provider egress")}</span>
              <Badge variant="outline">{t("Per profile")}</Badge>
            </div>
            <div className="flex items-end justify-between gap-2">
              <p className="text-muted-foreground text-xs leading-relaxed">
                {t("Configured individually inside each LLM provider profile.")}
              </p>
              <Button asChild variant="ghost" size="sm" className="h-7 shrink-0 px-2 text-xs">
                <Link href="/system/llm" prefetch={false}>
                  {t("Open LLM")}
                  <ExternalLinkIcon className="ml-1 size-3" />
                </Link>
              </Button>
            </div>
          </div>
        </CardContent>
      </Card>

      {/* Main Destination Egress Proxy Mode Card */}
      <Card>
        <CardHeader>
          <CardTitle className="flex items-center gap-2 text-base">
            <GlobeIcon className="size-4" />
            {t("Destination egress proxy")}
          </CardTitle>
          <CardDescription>
            {t(
              "Choose how agent destination traffic routes outbound: direct connection, a single manual proxy, or an auto-rotating multi-IP proxy pool.",
            )}
          </CardDescription>
        </CardHeader>
        <CardContent className="space-y-4">
          <Tabs value={selectedMode} onValueChange={(v) => setSelectedMode(v as EgressMode)}>
            <TabsList className="grid w-full grid-cols-3">
              <TabsTrigger value="direct" className="gap-1.5">
                <ServerIcon className="size-3.5" />
                <span>{t("Direct connection")}</span>
              </TabsTrigger>
              <TabsTrigger value="manual" className="gap-1.5">
                <ShieldCheckIcon className="size-3.5" />
                <span>{t("Single proxy")}</span>
              </TabsTrigger>
              <TabsTrigger value="pool" className="gap-1.5">
                <LayersIcon className="size-3.5" />
                <span>
                  {t("Multi-IP proxy pool")} ({poolEntries.length})
                </span>
              </TabsTrigger>
            </TabsList>

            <TabsContent value="direct" className="mt-4 space-y-3">
              <div className="bg-muted/25 flex flex-col gap-3 rounded-lg border p-4 sm:flex-row sm:items-center sm:justify-between">
                <div className="space-y-1">
                  <p className="text-sm font-medium">
                    {serverMode === "direct" ? t("Currently using direct egress") : t("Switch to direct egress")}
                  </p>
                  <p className="text-muted-foreground text-xs leading-relaxed">
                    {t(
                      "Clears the active global proxy, deactivates any selected proxy pool node, and stops scheduled rotation. Existing pool nodes are preserved.",
                    )}
                  </p>
                </div>
                <Button
                  type="button"
                  variant={serverMode === "direct" ? "outline" : "default"}
                  disabled={!loaded || switchingDirect || serverMode === "direct"}
                  onClick={switchToDirect}
                  className="shrink-0"
                >
                  {serverMode === "direct" ? t("Already direct") : t("Switch to direct")}
                </Button>
              </div>
            </TabsContent>

            <TabsContent value="manual" className="mt-4 space-y-3">
              {serverMode === "pool" && globalProxyPoolEntry && (
                <div className="flex items-start gap-2 rounded-md border border-amber-500/30 bg-amber-500/10 p-3 text-xs text-amber-700 dark:text-amber-300">
                  <TriangleAlertIcon className="mt-0.5 size-4 shrink-0" />
                  <span>
                    {t(
                      "Proxy pool node {label} is currently active. Saving a single manual proxy here will deactivate the proxy pool and turn off pool rotation.",
                      { label: globalProxyPoolEntry.label },
                    )}
                  </span>
                </div>
              )}
              <div className="space-y-2 rounded-lg border p-4">
                <Label htmlFor="global-proxy" className="text-sm font-medium">
                  {t("Proxy address")}
                </Label>
                <div className="flex flex-col gap-2 sm:flex-row sm:items-center">
                  <Input
                    id="global-proxy"
                    autoComplete="off"
                    placeholder={t("socks5://user:pass@host:1080 or http://host:port (empty = direct)")}
                    value={globalProxyInput}
                    disabled={!loaded || savingGlobalProxy}
                    onChange={(e) => dispatch({ type: "globalProxyChanged", value: e.target.value })}
                  />
                  <div className="flex shrink-0 items-center gap-2">
                    <Button
                      type="button"
                      variant="outline"
                      onClick={testManualProxy}
                      disabled={!loaded || testingGlobalProxy || !globalProxyInput.trim()}
                    >
                      {testingGlobalProxy ? t("Testing…") : t("Test connection")}
                    </Button>
                    <Button type="button" onClick={saveManualProxy} disabled={!loaded || savingGlobalProxy}>
                      {t("Save")}
                    </Button>
                  </div>
                </div>
                <p className="text-muted-foreground text-xs leading-relaxed">
                  {t(
                    "Supports http://, https:// and socks5:// with optional credentials. Saving a manual proxy automatically deactivates proxy pool rotation. With traffic capture off, socks5 relies on CLI tools honoring ALL_PROXY — enable traffic capture so MITM handles socks5 uniformly.",
                  )}
                </p>
              </div>
            </TabsContent>

            <TabsContent value="pool" className="mt-4 space-y-4">
              {/* Rotation Policy */}
              <div className="bg-muted/25 space-y-3 rounded-lg border p-4">
                <div className="flex flex-col gap-2 sm:flex-row sm:items-center sm:justify-between">
                  <div>
                    <h3 className="flex items-center gap-2 text-sm font-medium">
                      <ArrowRightLeftIcon className="size-4" />
                      {t("IP rotation strategy")}
                    </h3>
                    <p className="text-muted-foreground text-xs">
                      {t("Rotate across enabled pool entries on a timer, per MITM request, or manually.")}
                    </p>
                  </div>
                  <div className="flex flex-wrap items-center gap-2">
                    <Button
                      type="button"
                      variant="outline"
                      size="sm"
                      disabled={!loaded || rotating || enabledCount === 0}
                      onClick={handleRotateNow}
                    >
                      <RefreshCwIcon className={`mr-1.5 size-3.5 ${rotating ? "animate-spin" : ""}`} />
                      {t("Rotate IP now")}
                    </Button>
                    <Button
                      type="button"
                      variant="outline"
                      size="sm"
                      disabled={!loaded || checkingAll || enabledCount === 0}
                      onClick={handleCheckAll}
                    >
                      <ActivityIcon className={`mr-1.5 size-3.5 ${checkingAll ? "animate-spin" : ""}`} />
                      {t("Check all")}
                    </Button>
                  </div>
                </div>

                <div className="grid gap-3 md:grid-cols-2">
                  <div className="space-y-1.5">
                    <Label htmlFor="proxy-rotate-mode" className="text-xs text-muted-foreground">
                      {t("Rotation mode")}
                    </Label>
                    <Select
                      value={proxyRotation.mode}
                      disabled={!loaded || savingRotation}
                      onValueChange={(v) =>
                        dispatch({
                          type: "proxyRotationChanged",
                          patch: { mode: v as ProxyPoolRotateMode },
                        })
                      }
                    >
                      <SelectTrigger id="proxy-rotate-mode">
                        <SelectValue />
                      </SelectTrigger>
                      <SelectContent>
                        <SelectItem value="off">{t("Manual selection only")}</SelectItem>
                        <SelectItem value="interval">{t("Timed interval rotation")}</SelectItem>
                        <SelectItem value="per_request">{t("Per-request rotation (via MITM proxy)")}</SelectItem>
                        <SelectItem value="sticky">{t("Sticky per-target rotation (rotate on failure)")}</SelectItem>
                      </SelectContent>
                    </Select>
                  </div>

                  {proxyRotation.mode === "interval" && (
                    <div className="space-y-1.5">
                      <Label htmlFor="proxy-rotate-interval" className="text-xs text-muted-foreground">
                        {t("Rotation interval (seconds)")}
                      </Label>
                      <div className="flex flex-wrap items-center gap-1.5">
                        <Input
                          id="proxy-rotate-interval"
                          type="number"
                          min={30}
                          max={86400}
                          className="w-28 font-mono text-sm"
                          value={proxyRotation.intervalSec}
                          disabled={!loaded || savingRotation}
                          onChange={(e) =>
                            dispatch({ type: "proxyRotationChanged", patch: { intervalSec: e.target.value } })
                          }
                        />
                        {INTERVAL_PRESETS.map((preset) => (
                          <Button
                            key={preset.seconds}
                            type="button"
                            size="sm"
                            variant={proxyRotation.intervalSec === preset.seconds ? "secondary" : "outline"}
                            className="h-8 px-2.5 text-xs"
                            disabled={!loaded || savingRotation}
                            onClick={() =>
                              dispatch({
                                type: "proxyRotationChanged",
                                patch: { intervalSec: preset.seconds },
                              })
                            }
                          >
                            {preset.label}
                          </Button>
                        ))}
                      </div>
                    </div>
                  )}
                </div>

                {proxyRotation.mode === "per_request" && !trafficCapture && (
                  <div className="flex flex-col gap-2 rounded-md border border-amber-500/30 bg-amber-500/10 p-3 text-xs text-amber-700 sm:flex-row sm:items-center sm:justify-between dark:text-amber-300">
                    <div className="flex items-start gap-2">
                      <TriangleAlertIcon className="mt-0.5 size-4 shrink-0" />
                      <span>
                        {t(
                          "Per-request upstream rotation works through the MITM recording proxy. Traffic capture is currently off, so only the active single node applies to capture-off Bash/WebFetch calls.",
                        )}
                      </span>
                    </div>
                    <Button
                      type="button"
                      size="sm"
                      variant="outline"
                      className="shrink-0"
                      onClick={() => onToggleTrafficCapture(true)}
                    >
                      {t("Enable capture")}
                    </Button>
                  </div>
                )}

                <div className="flex flex-col gap-3 border-t pt-3 sm:flex-row sm:items-center sm:justify-between">
                  <div className="flex items-center gap-2.5">
                    <Switch
                      id="proxy-skip-unhealthy"
                      checked={proxyRotation.skipUnhealthy}
                      disabled={!loaded || savingRotation}
                      onCheckedChange={(v) => dispatch({ type: "proxyRotationChanged", patch: { skipUnhealthy: v } })}
                    />
                    <Label htmlFor="proxy-skip-unhealthy" className="text-sm font-normal text-muted-foreground">
                      {t("Skip nodes whose last connectivity check failed")}
                    </Label>
                  </div>
                  <Button type="button" size="sm" onClick={saveRotationStrategy} disabled={!loaded || savingRotation}>
                    {t("Save strategy")}
                  </Button>
                </div>
              </div>

              {/* Pool Entries List */}
              <div className="space-y-3 rounded-lg border p-4">
                <div className="flex flex-col gap-2 sm:flex-row sm:items-center sm:justify-between">
                  <div>
                    <h3 className="text-sm font-medium">{t("Proxy pool nodes")}</h3>
                    <p className="text-muted-foreground text-xs">
                      {t("{total} nodes · {enabled} enabled · {healthy} verified healthy", {
                        total: poolEntries.length,
                        enabled: enabledCount,
                        healthy: healthyCount,
                      })}
                    </p>
                  </div>
                  <div className="flex items-center gap-2">
                    <Button
                      type="button"
                      variant="outline"
                      size="sm"
                      disabled={poolBusy}
                      onClick={() => void loadPool(false)}
                    >
                      <RefreshCwIcon className={`mr-1.5 size-3.5 ${poolBusy ? "animate-spin" : ""}`} />
                      {t("Refresh")}
                    </Button>
                    <Button type="button" size="sm" onClick={() => setAddOpen(true)}>
                      <PlusIcon className="mr-1.5 size-3.5" />
                      {t("Add node")}
                    </Button>
                  </div>
                </div>

                {!poolLoaded ? (
                  <p className="text-muted-foreground py-6 text-center text-sm">{t("Loading…")}</p>
                ) : poolEntries.length === 0 ? (
                  <div className="bg-muted/20 flex flex-col items-center justify-center gap-2 rounded-md border border-dashed py-8 text-center">
                    <p className="text-sm font-medium">{t("No proxy nodes yet")}</p>
                    <p className="text-muted-foreground max-w-md text-xs">
                      {t("Add one or batch-import multiple HTTP/HTTPS/SOCKS5 proxies to enable multi-IP rotation.")}
                    </p>
                    <Button type="button" size="sm" variant="outline" onClick={() => setAddOpen(true)}>
                      <PlusIcon className="mr-1.5 size-3.5" />
                      {t("Add proxy nodes")}
                    </Button>
                  </div>
                ) : (
                  <div className="overflow-x-auto">
                    <Table aria-label={t("Proxy pool nodes")}>
                      <TableHeader>
                        <TableRow>
                          <TableHead>{t("Node")}</TableHead>
                          <TableHead>{t("Status")}</TableHead>
                          <TableHead>{t("Egress IP")}</TableHead>
                          <TableHead>{t("Last checked")}</TableHead>
                          <TableHead>{t("Enabled")}</TableHead>
                          <TableHead className="text-right">{t("Actions")}</TableHead>
                        </TableRow>
                      </TableHeader>
                      <TableBody>
                        {poolEntries.map((entry) => {
                          const isBusy = rowBusyId === entry.id || checkingId === entry.id;
                          return (
                            <TableRow key={entry.id}>
                              <TableCell className="font-medium">
                                <div className="flex items-center gap-2">
                                  <span>{entry.label}</span>
                                  {entry.active && (
                                    <Badge
                                      variant="secondary"
                                      className="bg-emerald-500/15 text-emerald-600 dark:text-emerald-400"
                                    >
                                      <CheckCircle2Icon className="mr-1 size-3" />
                                      {t("Active")}
                                    </Badge>
                                  )}
                                </div>
                              </TableCell>
                              <TableCell>
                                <div className="flex flex-col items-start gap-1">
                                  {!entry.enabled ? (
                                    <Badge variant="outline">{t("Disabled")}</Badge>
                                  ) : entry.last_check_ok === true ? (
                                    <Badge
                                      variant="secondary"
                                      className="bg-emerald-500/15 text-emerald-600 dark:text-emerald-400"
                                    >
                                      {t("Healthy")}
                                    </Badge>
                                  ) : entry.last_check_ok === false ? (
                                    <>
                                      <Badge variant="destructive">{t("Failed")}</Badge>
                                      {entry.last_check_error && (
                                        <span className="text-destructive text-[11px] leading-tight">
                                          {formatProxyCheckError(entry.last_check_error)}
                                        </span>
                                      )}
                                    </>
                                  ) : (
                                    <Badge variant="outline">{t("Unchecked")}</Badge>
                                  )}
                                </div>
                              </TableCell>
                              <TableCell className="font-mono text-xs">{entry.egress_ip || "-"}</TableCell>
                              <TableCell className="text-muted-foreground text-xs">
                                {formatCheckTimestamp(entry.last_check_at)}
                              </TableCell>
                              <TableCell>
                                <Switch
                                  checked={entry.enabled}
                                  disabled={entry.active || isBusy}
                                  aria-label={t("Toggle node")}
                                  onCheckedChange={(v) => void handleToggleEntry(entry, v)}
                                />
                              </TableCell>
                              <TableCell className="text-right">
                                <div className="flex items-center justify-end gap-1">
                                  {!entry.active && entry.enabled && (
                                    <Button
                                      type="button"
                                      variant="outline"
                                      size="sm"
                                      className="h-7 px-2 text-xs"
                                      disabled={isBusy}
                                      onClick={() => void handleActivateEntry(entry)}
                                    >
                                      {t("Activate")}
                                    </Button>
                                  )}
                                  <Button
                                    type="button"
                                    variant="ghost"
                                    size="icon-sm"
                                    aria-label={t("Check connectivity")}
                                    disabled={isBusy}
                                    onClick={() => void handleCheckEntry(entry)}
                                  >
                                    <ActivityIcon
                                      className={`size-3.5 ${checkingId === entry.id ? "animate-spin" : ""}`}
                                    />
                                  </Button>
                                  <Button
                                    type="button"
                                    variant="ghost"
                                    size="icon-sm"
                                    aria-label={t("Edit node")}
                                    disabled={isBusy}
                                    onClick={() => openEdit(entry)}
                                  >
                                    <PencilIcon className="size-3.5" />
                                  </Button>
                                  <Button
                                    type="button"
                                    variant="ghost"
                                    size="icon-sm"
                                    aria-label={t("Delete node")}
                                    disabled={entry.active || isBusy}
                                    onClick={() => setDeleteTarget(entry)}
                                  >
                                    <Trash2Icon className="size-3.5" />
                                  </Button>
                                </div>
                              </TableCell>
                            </TableRow>
                          );
                        })}
                      </TableBody>
                    </Table>
                  </div>
                )}
              </div>
            </TabsContent>
          </Tabs>
        </CardContent>
      </Card>

      {/* Private / VPC egress route */}
      <Card>
        <CardHeader>
          <CardTitle className="flex items-center gap-2 text-base">
            <RouteIcon className="size-4" />
            {t("Private / VPC egress proxy")}
          </CardTitle>
          <CardDescription>
            {t(
              "Optional HTTP/HTTPS/SOCKS5 proxy inside the target VPC or a private connector. Only operator-approved private destinations use this route; public pool traffic stays on the public pool and private targets never fall back to direct connections.",
            )}
          </CardDescription>
        </CardHeader>
        <CardContent className="space-y-2">
          <div className="flex flex-col gap-2 sm:flex-row sm:items-center">
            <Input
              id="private-egress-proxy"
              autoComplete="off"
              placeholder={t("http://vpc-connector:3128 or socks5://host:1080 (empty = no private route)")}
              value={privateEgressProxyInput}
              disabled={!loaded || savingPrivateEgress}
              onChange={(e) => dispatch({ type: "privateEgressProxyChanged", value: e.target.value })}
            />
            <Button
              type="button"
              className="shrink-0"
              onClick={savePrivateEgressProxy}
              disabled={!loaded || savingPrivateEgress}
            >
              {t("Save")}
            </Button>
          </div>
          <p className="text-muted-foreground text-xs leading-relaxed">
            {privateEgressProxySet
              ? t("A private egress route is configured. The stored address is encrypted and masked in this form.")
              : t(
                  "No private egress route configured. Private destinations remain policy-blocked unless an operator adds a route.",
                )}
          </p>
        </CardContent>
      </Card>

      {/* Add single or batch proxy nodes dialog */}
      <Dialog open={addOpen} onOpenChange={setAddOpen}>
        <DialogContent className="sm:max-w-lg">
          <DialogHeader>
            <DialogTitle>{t("Add proxy pool nodes")}</DialogTitle>
            <DialogDescription>
              {t("Addresses are encrypted at rest and never returned in plain text.")}
            </DialogDescription>
          </DialogHeader>
          <Tabs value={addTab} onValueChange={(v) => setAddTab(v as "single" | "batch")}>
            <TabsList className="grid w-full grid-cols-2">
              <TabsTrigger value="single">{t("Single node")}</TabsTrigger>
              <TabsTrigger value="batch">{t("Batch import")}</TabsTrigger>
            </TabsList>

            <TabsContent value="single" className="mt-4 space-y-3">
              <div className="space-y-1.5">
                <Label htmlFor="pp-add-label">{t("Label")}</Label>
                <Input
                  id="pp-add-label"
                  placeholder={t("e.g. US-East ISP (auto-filled from host if empty)")}
                  value={newLabel}
                  onChange={(e) => setNewLabel(e.target.value)}
                />
              </div>
              <div className="space-y-1.5">
                <Label htmlFor="pp-add-address">{t("Proxy address")}</Label>
                <Input
                  id="pp-add-address"
                  autoComplete="off"
                  placeholder={t("socks5://user:pass@host:1080 or http://host:port")}
                  value={newAddress}
                  onChange={(e) => setNewAddress(e.target.value)}
                />
              </div>
              <div className="flex items-center justify-between pt-1">
                <Label htmlFor="pp-add-enabled" className="text-sm font-normal">
                  {t("Include in rotation immediately")}
                </Label>
                <Switch id="pp-add-enabled" checked={newEnabled} onCheckedChange={setNewEnabled} />
              </div>
            </TabsContent>

            <TabsContent value="batch" className="mt-4 space-y-2">
              <Label htmlFor="pp-batch-lines">{t("Proxy list (one per line)")}</Label>
              <Textarea
                id="pp-batch-lines"
                rows={7}
                className="font-mono text-xs"
                placeholder={"US-Node-1,socks5://user:pass@1.2.3.4:1080\nhttp://user:pass@5.6.7.8:3128"}
                value={batchText}
                onChange={(e) => setBatchText(e.target.value)}
              />
              <p className="text-muted-foreground text-xs">
                {t("Supports URL alone or Label,URL (or Label | URL). Blank lines and # comments are ignored.")}
              </p>
            </TabsContent>
          </Tabs>
          <DialogFooter>
            <Button type="button" variant="outline" onClick={() => setAddOpen(false)} disabled={addSubmitting}>
              {t("Cancel")}
            </Button>
            <Button
              type="button"
              disabled={addSubmitting}
              onClick={() => void (addTab === "single" ? submitAddSingle() : submitAddBatch())}
            >
              {addSubmitting ? t("Saving…") : addTab === "single" ? t("Add node") : t("Import nodes")}
            </Button>
          </DialogFooter>
        </DialogContent>
      </Dialog>

      {/* Edit node dialog */}
      <Dialog open={editTarget !== null} onOpenChange={(open) => !open && setEditTarget(null)}>
        <DialogContent className="sm:max-w-md">
          <DialogHeader>
            <DialogTitle>{t("Edit proxy node")}</DialogTitle>
            <DialogDescription>
              {t("Update the display label or supply a new proxy address to replace the stored one.")}
            </DialogDescription>
          </DialogHeader>
          <div className="space-y-3">
            <div className="space-y-1.5">
              <Label htmlFor="pp-edit-label">{t("Label")}</Label>
              <Input id="pp-edit-label" value={editLabel} onChange={(e) => setEditLabel(e.target.value)} />
            </div>
            <div className="space-y-1.5">
              <Label htmlFor="pp-edit-address">{t("New proxy address (optional)")}</Label>
              <Input
                id="pp-edit-address"
                autoComplete="off"
                placeholder={t("Leave empty to keep stored address")}
                value={editAddress}
                onChange={(e) => setEditAddress(e.target.value)}
              />
            </div>
            {editTarget && !editTarget.active && (
              <div className="flex items-center justify-between pt-1">
                <Label htmlFor="pp-edit-enabled" className="text-sm font-normal">
                  {t("Enabled")}
                </Label>
                <Switch id="pp-edit-enabled" checked={editEnabled} onCheckedChange={setEditEnabled} />
              </div>
            )}
          </div>
          <DialogFooter>
            <Button type="button" variant="outline" onClick={() => setEditTarget(null)} disabled={editSubmitting}>
              {t("Cancel")}
            </Button>
            <Button type="button" onClick={() => void submitEdit()} disabled={editSubmitting}>
              {editSubmitting ? t("Saving…") : t("Save")}
            </Button>
          </DialogFooter>
        </DialogContent>
      </Dialog>

      {/* Delete confirmation */}
      <AlertDialog open={deleteTarget !== null} onOpenChange={(open) => !open && setDeleteTarget(null)}>
        <AlertDialogContent>
          <AlertDialogHeader>
            <AlertDialogTitle>{t("Delete proxy node?")}</AlertDialogTitle>
            <AlertDialogDescription>
              {t("This removes {label} from the proxy pool.", { label: deleteTarget?.label ?? "" })}
            </AlertDialogDescription>
          </AlertDialogHeader>
          <AlertDialogFooter>
            <AlertDialogCancel disabled={deleteSubmitting}>{t("Cancel")}</AlertDialogCancel>
            <AlertDialogAction onClick={() => void submitDelete()} disabled={deleteSubmitting}>
              {t("Delete")}
            </AlertDialogAction>
          </AlertDialogFooter>
        </AlertDialogContent>
      </AlertDialog>
    </div>
  );
}
