"use client";

import * as React from "react";

import Link from "next/link";

import {
  CpuIcon,
  ExternalLinkIcon,
  FlaskConicalIcon,
  GlobeIcon,
  KeyboardIcon,
  RadarIcon,
  RadioTowerIcon,
  SearchIcon,
  ShieldAlertIcon,
  SlidersHorizontalIcon,
} from "lucide-react";
import { toast } from "sonner";

import { SystemUpdateCard } from "@/components/system-update-card";
import { Badge } from "@/components/ui/badge";
import { Button } from "@/components/ui/button";
import { Card, CardContent, CardDescription, CardHeader, CardTitle } from "@/components/ui/card";
import { Input } from "@/components/ui/input";
import { Label } from "@/components/ui/label";
import { Select, SelectContent, SelectItem, SelectTrigger, SelectValue } from "@/components/ui/select";
import { Switch } from "@/components/ui/switch";
import { locale, t } from "@/i18n";
import { api } from "@/lib/api";
import { CHAT_SEND_MODE_OPTIONS, type ChatSendMode, setChatSendMode, useChatSendMode } from "@/lib/chat-send-mode";
import { OUTPUT_LANGUAGE_OPTIONS, type OutputLanguageCode, type ReportLanguageSetting } from "@/lib/output-languages";
import type { Settings } from "@/lib/types";
import { cn } from "@/lib/utils";

import {
  initialSystemSettingsPageState,
  type SettingsSwitch,
  systemSettingsPageReducer,
} from "./_state/system-settings-page.reducer";
import { NoiseProfileCard } from "./noise-profile-card";
import { ProxyNetworkSection, type SettingsCategoryKey } from "./proxy-network-section";

// Renders a translated string, turning <b>…</b> and <code>…</code> spans into elements, so a sentence with emphasis stays one key.
function rich(s: string): React.ReactNode[] {
  return s.split(/(<b>.*?<\/b>|<code>.*?<\/code>)/).map((part, i) => {
    const b = /^<b>(.*)<\/b>$/.exec(part);
    if (b) return <b key={i}>{b[1]}</b>;
    const c = /^<code>(.*)<\/code>$/.exec(part);
    if (c) return <code key={i}>{c[1]}</code>;
    return part;
  });
}

function parseCategoryHash(hash: string): SettingsCategoryKey | null {
  const key = hash.replace(/^#/, "").trim();
  if (key === "proxy" || key === "traffic" || key === "runtime" || key === "search" || key === "agent") {
    return key;
  }
  return null;
}

export default function SystemSettingsPage() {
  const [state, dispatch] = React.useReducer(systemSettingsPageReducer, initialSystemSettingsPageState);
  const {
    loaded,
    switches,
    webSearch: webSearchState,
    shodan: shodanState,
    apiKeys,
    globalProxy: globalProxyInput,
    globalProxySet,
    globalProxyPoolEntry,
    privateEgressProxy,
    privateEgressProxySet,
    proxyRotation,
    proxyIsolationStatus,
    proxyIsolationError,
    runtime,
    outputLanguage,
    reportLanguage,
    requests,
  } = state;
  const { trafficCapture, agentTrafficBinding, injectPlanner, injectWorker, noaCompaction } = switches;
  const { enabled: webSearch, backend, proxy: proxyInput } = webSearchState;
  const { enabled: shodanEnabled, proxy: shodanProxyInput } = shodanState;
  const { set: braveKeySet, input: braveKeyInput } = apiKeys.brave;
  const { set: tavilyKeySet, input: tavilyKeyInput } = apiKeys.tavily;
  const { set: keenableKeySet, input: keenableKeyInput } = apiKeys.keenable;
  const { set: shodanKeySet, input: shodanKeyInput } = apiKeys.shodan;
  const {
    pythonInterpreter: pyInterp,
    workers,
    workerScaleMode,
    workerAutoMin,
    workerAutoMax,
    workerAutoCpuHigh,
    workerAutoMemHigh,
  } = runtime;
  const saving = requests.save.pending;
  const savingKey = requests.braveKey.pending;
  const savingTavilyKey = requests.tavilyKey.pending;
  const savingKeenableKey = requests.keenableKey.pending;
  const savingShodan = requests.shodanSave.pending;
  const savingShodanKey = requests.shodanKey.pending;
  const savingShodanProxy = requests.shodanProxy.pending;
  const testingShodan = requests.shodanTest.pending;
  const savingProxy = requests.proxy.pending;
  const savingGlobalProxy = requests.globalProxy.pending;
  const savingPrivateEgress = requests.privateEgress.pending;
  const savingRotation = requests.proxyRotation.pending;
  const savingWorkers = requests.workers.pending;
  const savingLanguage = requests.language.pending;
  const testing = requests.test.pending;
  const testingGlobalProxy = requests.globalProxyTest.pending;
  // Pure frontend preference: bypasses /api/settings, reads and writes localStorage directly.
  const sendMode = useChatSendMode();

  const [activeCategory, setActiveCategory] = React.useState<SettingsCategoryKey>("proxy");

  React.useEffect(() => {
    const syncFromHash = () => {
      const fromHash = parseCategoryHash(window.location.hash);
      if (fromHash) setActiveCategory(fromHash);
    };
    syncFromHash();
    window.addEventListener("hashchange", syncFromHash);
    return () => window.removeEventListener("hashchange", syncFromHash);
  }, []);

  const selectCategory = React.useCallback((category: SettingsCategoryKey) => {
    setActiveCategory(category);
    if (typeof window !== "undefined") {
      window.history.replaceState(null, "", `#${category}`);
    }
  }, []);

  const apply = React.useCallback((s: Settings) => dispatch({ type: "settingsLoaded", settings: s }), []);
  const setSwitch = (key: SettingsSwitch, value: boolean) => dispatch({ type: "switchChanged", key, value });

  React.useEffect(() => {
    api
      .settings()
      .then(apply)
      .catch(() => undefined)
      .finally(() => dispatch({ type: "loadFinished" }));
  }, [apply]);

  const saveWorkers = () => {
    if (workerScaleMode === "fixed") {
      const n = Number(workers);
      if (!Number.isInteger(n) || n <= 0) {
        toast.error(t("Concurrency must be an integer greater than 0"));
        return;
      }
      dispatch({ type: "request/started", key: "workers" });
      api
        .setSettings({ worker_scale_mode: "fixed", workers: n })
        .then((s) => {
          apply(s);
          toast.success(t("Saved fixed worker concurrency (applied to live tasks)"));
        })
        .catch((e) => toast.error(t("Save failed: {error}", { error: (e as Error).message })))
        .finally(() => dispatch({ type: "request/finished", key: "workers" }));
      return;
    }
    const minW = Number(workerAutoMin);
    const maxW = Number(workerAutoMax);
    const cpuH = Number(workerAutoCpuHigh);
    const memH = Number(workerAutoMemHigh);
    if (!Number.isInteger(minW) || minW < 1 || minW > 128) {
      toast.error(t("Min workers must be an integer between 1 and 128"));
      return;
    }
    if (!Number.isInteger(maxW) || maxW < minW || maxW > 128) {
      toast.error(t("Max workers must be an integer between min workers and 128"));
      return;
    }
    if (!Number.isInteger(cpuH) || cpuH < 40 || cpuH > 98) {
      toast.error(t("CPU high threshold must be an integer between 40 and 98"));
      return;
    }
    if (!Number.isInteger(memH) || memH < 40 || memH > 98) {
      toast.error(t("Memory high threshold must be an integer between 40 and 98"));
      return;
    }
    dispatch({ type: "request/started", key: "workers" });
    api
      .setSettings({
        worker_scale_mode: "auto",
        worker_auto_min: minW,
        worker_auto_max: maxW,
        worker_auto_cpu_high: cpuH,
        worker_auto_mem_high: memH,
      })
      .then((s) => {
        apply(s);
        toast.success(t("Saved worker autoscaling settings (applied to live tasks)"));
      })
      .catch((e) => toast.error(t("Save failed: {error}", { error: (e as Error).message })))
      .finally(() => dispatch({ type: "request/finished", key: "workers" }));
  };

  const savePython = () => {
    dispatch({ type: "request/started", key: "save" });
    api
      .setSettings({ python_interpreter: pyInterp.trim() })
      .then((s) => {
        apply(s);
        toast.success(t("Saved Python interpreter config"));
      })
      .catch((e) => toast.error(t("Save failed: {error}", { error: (e as Error).message })))
      .finally(() => dispatch({ type: "request/finished", key: "save" }));
  };

  const detectPython = () => {
    dispatch({ type: "request/started", key: "save" });
    api
      .detectPython()
      .then((r) => dispatch({ type: "runtimeChanged", patch: { pythonInterpreter: r.python_interpreter } }))
      .catch(() => undefined)
      .finally(() => dispatch({ type: "request/finished", key: "save" }));
  };

  const toggleTraffic = (v: boolean) => {
    setSwitch("trafficCapture", v); // optimistic
    dispatch({ type: "request/started", key: "save" });
    api
      .setSettings({ traffic_capture: v })
      .then(apply)
      .catch(() => setSwitch("trafficCapture", !v)) // revert on failure
      .finally(() => dispatch({ type: "request/finished", key: "save" }));
  };

  const toggleInjectPlanner = (v: boolean) => {
    setSwitch("injectPlanner", v); // optimistic
    api
      .setSettings({ constraints_inject_planner: v })
      .then(apply)
      .catch(() => setSwitch("injectPlanner", !v)); // revert on failure
  };

  const toggleAgentTrafficBinding = (v: boolean) => {
    setSwitch("agentTrafficBinding", v);
    dispatch({ type: "request/started", key: "save" });
    api
      .setSettings({ agent_traffic_binding: v })
      .then((s) => {
        apply(s);
        toast.success(v ? t("Enabled automatic agent traffic binding") : t("Disabled automatic agent traffic binding"));
      })
      .catch((e) => {
        setSwitch("agentTrafficBinding", !v);
        toast.error(t("Save failed: {error}", { error: (e as Error).message }));
      })
      .finally(() => dispatch({ type: "request/finished", key: "save" }));
  };

  const toggleInjectWorker = (v: boolean) => {
    setSwitch("injectWorker", v); // optimistic
    api
      .setSettings({ constraints_inject_worker: v })
      .then(apply)
      .catch(() => setSwitch("injectWorker", !v)); // revert on failure
  };

  const toggleNoaCompaction = (v: boolean) => {
    setSwitch("noaCompaction", v); // optimistic
    api
      .setSettings({ noa_compaction: v })
      .then((s) => {
        apply(s);
        toast.success(
          v
            ? t("Enabled noa context compaction (applies to runs started afterwards)")
            : t("Disabled noa context compaction (built-in compaction restored)"),
        );
      })
      .catch((e) => {
        setSwitch("noaCompaction", !v); // revert on failure
        toast.error(t("Save failed: {error}", { error: (e as Error).message }));
      });
  };

  const saveOutputLanguage = (next: OutputLanguageCode) => {
    const prev = outputLanguage;
    dispatch({ type: "languageChanged", patch: { outputLanguage: next } });
    dispatch({ type: "request/started", key: "language" });
    api
      .setSettings({ output_language: next })
      .then((s) => {
        apply(s);
        toast.success(t("Saved process language"));
      })
      .catch((e) => {
        dispatch({ type: "languageChanged", patch: { outputLanguage: prev } });
        toast.error(t("Save failed: {error}", { error: (e as Error).message }));
      })
      .finally(() => dispatch({ type: "request/finished", key: "language" }));
  };

  const saveReportLanguage = (next: ReportLanguageSetting) => {
    const prev = reportLanguage;
    dispatch({ type: "languageChanged", patch: { reportLanguage: next } });
    dispatch({ type: "request/started", key: "language" });
    api
      .setSettings({ report_language: next })
      .then((s) => {
        apply(s);
        toast.success(t("Saved report language"));
      })
      .catch((e) => {
        dispatch({ type: "languageChanged", patch: { reportLanguage: prev } });
        toast.error(t("Save failed: {error}", { error: (e as Error).message }));
      })
      .finally(() => dispatch({ type: "request/finished", key: "language" }));
  };

  const matchUiLanguage = () => {
    const target = locale as OutputLanguageCode;
    const prevOut = outputLanguage;
    const prevRep = reportLanguage;
    dispatch({ type: "languageChanged", patch: { outputLanguage: target, reportLanguage: "follow" } });
    dispatch({ type: "request/started", key: "language" });
    api
      .setSettings({ output_language: target, report_language: "follow" })
      .then((s) => {
        apply(s);
        toast.success(t("Matched output language to current UI language"));
      })
      .catch((e) => {
        dispatch({ type: "languageChanged", patch: { outputLanguage: prevOut, reportLanguage: prevRep } });
        toast.error(t("Save failed: {error}", { error: (e as Error).message }));
      })
      .finally(() => dispatch({ type: "request/finished", key: "language" }));
  };

  // Persist a web-search patch (enable and/or backend). Optimistic with refetch.
  const saveWebSearch = (patch: Partial<Settings>) => {
    dispatch({ type: "request/started", key: "save" });
    api
      .setSettings(patch)
      .then((s) => {
        apply(s);
        toast.success(t("Saved web search config"));
      })
      .catch((e) => {
        toast.error(t("Save failed: {error}", { error: (e as Error).message }));
        api
          .settings()
          .then(apply)
          .catch(() => undefined);
      })
      .finally(() => dispatch({ type: "request/finished", key: "save" }));
  };

  const saveBraveKey = () => {
    dispatch({ type: "request/started", key: "braveKey" });
    api
      .setSettings({ brave_search_api_key: braveKeyInput })
      .then((s) => {
        dispatch({ type: "apiKeySaved", provider: "brave", settings: s });
        toast.success(t("Saved Brave API Key"));
      })
      .catch((e) => toast.error(t("Save failed: {error}", { error: (e as Error).message })))
      .finally(() => dispatch({ type: "request/finished", key: "braveKey" }));
  };

  const saveTavilyKey = () => {
    dispatch({ type: "request/started", key: "tavilyKey" });
    api
      .setSettings({ tavily_search_api_key: tavilyKeyInput })
      .then((s) => {
        dispatch({ type: "apiKeySaved", provider: "tavily", settings: s });
        toast.success(t("Saved Tavily API Key"));
      })
      .catch((e) => toast.error(t("Save failed: {error}", { error: (e as Error).message })))
      .finally(() => dispatch({ type: "request/finished", key: "tavilyKey" }));
  };

  const saveKeenableKey = () => {
    dispatch({ type: "request/started", key: "keenableKey" });
    api
      .setSettings({ keenable_search_api_key: keenableKeyInput })
      .then((s) => {
        dispatch({ type: "apiKeySaved", provider: "keenable", settings: s });
        toast.success(t("Saved Keenable API Key"));
      })
      .catch((e) => toast.error(t("Save failed: {error}", { error: (e as Error).message })))
      .finally(() => dispatch({ type: "request/finished", key: "keenableKey" }));
  };

  const saveProxy = () => {
    dispatch({ type: "request/started", key: "proxy" });
    api
      .setSettings({ web_search_proxy: proxyInput.trim() })
      .then((s) => {
        apply(s);
        toast.success(proxyInput.trim() ? t("Saved egress proxy") : t("Cleared egress proxy (direct connection)"));
      })
      .catch((e) => toast.error(t("Save failed: {error}", { error: (e as Error).message })))
      .finally(() => dispatch({ type: "request/finished", key: "proxy" }));
  };

  // Run a real "test" search ("test") against the CURRENT form values (backend +
  // proxy + entered key), falling back to saved values server-side. Toasts result.
  const runTest = () => {
    dispatch({ type: "request/started", key: "test" });
    api
      .testWebSearch({
        web_search_backend: backend,
        web_search_proxy: proxyInput.trim(),
        brave_search_api_key: braveKeyInput,
        tavily_search_api_key: tavilyKeyInput,
        keenable_search_api_key: keenableKeyInput,
      })
      .then((r) => {
        if (r.ok)
          toast.success(
            t("Search test succeeded · {backend} returned {count} results", {
              backend: r.backend ?? "",
              count: r.count ?? 0,
            }),
          );
        else toast.error(t("Search test failed: {error}", { error: r.error || t("unknown error") }));
      })
      .catch((e) => toast.error(t("Search test failed: {error}", { error: (e as Error).message })))
      .finally(() => dispatch({ type: "request/finished", key: "test" }));
  };

  const toggleShodan = (v: boolean) => {
    dispatch({ type: "shodanChanged", patch: { enabled: v } });
    dispatch({ type: "request/started", key: "shodanSave" });
    api
      .setSettings({ shodan_enabled: v })
      .then((s) => {
        apply(s);
        toast.success(t("Saved Shodan config"));
      })
      .catch((e) => {
        dispatch({ type: "shodanChanged", patch: { enabled: !v } });
        toast.error(t("Save failed: {error}", { error: (e as Error).message }));
      })
      .finally(() => dispatch({ type: "request/finished", key: "shodanSave" }));
  };

  const saveShodanKey = () => {
    dispatch({ type: "request/started", key: "shodanKey" });
    api
      .setSettings({ shodan_api_key: shodanKeyInput.trim() })
      .then((s) => {
        dispatch({ type: "apiKeySaved", provider: "shodan", settings: s });
        toast.success(t("Saved Shodan API Key"));
      })
      .catch((e) => toast.error(t("Save failed: {error}", { error: (e as Error).message })))
      .finally(() => dispatch({ type: "request/finished", key: "shodanKey" }));
  };

  const clearShodanKey = () => {
    dispatch({ type: "request/started", key: "shodanKey" });
    api
      .setSettings({ shodan_api_key: "" })
      .then((s) => {
        dispatch({ type: "apiKeySaved", provider: "shodan", settings: s });
        toast.success(t("Cleared Shodan API Key"));
      })
      .catch((e) => toast.error(t("Save failed: {error}", { error: (e as Error).message })))
      .finally(() => dispatch({ type: "request/finished", key: "shodanKey" }));
  };

  const saveShodanProxy = () => {
    dispatch({ type: "request/started", key: "shodanProxy" });
    api
      .setSettings({ shodan_proxy: shodanProxyInput.trim() })
      .then((s) => {
        apply(s);
        toast.success(
          shodanProxyInput.trim() ? t("Saved Shodan proxy") : t("Cleared Shodan proxy (uses global proxy / direct)"),
        );
      })
      .catch((e) => toast.error(t("Save failed: {error}", { error: (e as Error).message })))
      .finally(() => dispatch({ type: "request/finished", key: "shodanProxy" }));
  };

  const runShodanTest = () => {
    dispatch({ type: "request/started", key: "shodanTest" });
    api
      .testShodan({
        shodan_api_key: shodanKeyInput.trim(),
        shodan_proxy: shodanProxyInput.trim(),
      })
      .then((r) => {
        if (r.ok) {
          toast.success(
            t("Shodan connected · plan {plan} · {query} query / {scan} scan credits", {
              plan: r.plan ?? "unknown",
              query: r.query_credits ?? 0,
              scan: r.scan_credits ?? 0,
            }),
          );
        } else {
          toast.error(t("Shodan test failed: {error}", { error: r.error || t("unknown error") }));
        }
      })
      .catch((e) => toast.error(t("Shodan test failed: {error}", { error: (e as Error).message })))
      .finally(() => dispatch({ type: "request/finished", key: "shodanTest" }));
  };

  const braveNeedsKey = webSearch && backend === "brave-free" && !braveKeySet;
  const proxyBadgeLabel =
    globalProxyPoolEntry || proxyRotation.mode !== "off" ? t("Pool") : globalProxySet ? t("Single") : t("Direct");

  const categories: {
    key: SettingsCategoryKey;
    label: string;
    description: string;
    icon: React.ComponentType<{ className?: string }>;
    badge: string;
  }[] = [
    {
      key: "proxy",
      label: t("Proxy & Network"),
      description: t("Egress routing, multi-IP pool & health"),
      icon: GlobeIcon,
      badge: proxyBadgeLabel,
    },
    {
      key: "traffic",
      label: t("Traffic & Pacing"),
      description: t("MITM capture, auto-binding & noise rate"),
      icon: RadioTowerIcon,
      badge: trafficCapture ? t("On") : t("Off"),
    },
    {
      key: "runtime",
      label: t("Runtime & Scaling"),
      description: t("Worker concurrency & Python path"),
      icon: CpuIcon,
      badge: workerScaleMode === "auto" ? t("Auto") : t("Fixed"),
    },
    {
      key: "search",
      label: t("Search & Shodan"),
      description: t("Web search backend, Shodan API & proxies"),
      icon: SearchIcon,
      badge: webSearch || shodanEnabled ? t("On") : t("Off"),
    },
    {
      key: "agent",
      label: t("Agent & Preferences"),
      description: t("Constraints, experimental & key bindings"),
      icon: SlidersHorizontalIcon,
      badge: noaCompaction ? "NOA" : t("Standard"),
    },
  ];

  return (
    <div className="flex flex-1 flex-col gap-4 md:gap-6">
      <div>
        <h1 className="text-xl font-semibold tracking-tight">{t("System settings")}</h1>
        <p className="text-muted-foreground text-sm">
          {t("Manage egress proxies, traffic recording, worker autoscaling, search providers, and UI preferences.")}
        </p>
      </div>

      <div className="flex flex-col gap-6 lg:flex-row lg:items-start">
        {/* Category Navigation */}
        <nav
          aria-label={t("Settings categories")}
          className="flex gap-1.5 overflow-x-auto pb-1 lg:w-64 lg:shrink-0 lg:flex-col lg:overflow-visible lg:pb-0"
        >
          {categories.map((cat) => {
            const Icon = cat.icon;
            const active = activeCategory === cat.key;
            return (
              <button
                key={cat.key}
                type="button"
                aria-current={active ? "page" : undefined}
                onClick={() => selectCategory(cat.key)}
                className={cn(
                  "flex shrink-0 items-center justify-between gap-3 rounded-lg border px-3 py-2.5 text-left transition-colors lg:w-full",
                  active
                    ? "border-primary/40 bg-primary/10 text-foreground shadow-xs"
                    : "border-transparent text-muted-foreground hover:bg-muted/60 hover:text-foreground",
                )}
              >
                <div className="flex min-w-0 items-start gap-2.5">
                  <Icon className={cn("mt-0.5 size-4 shrink-0", active && "text-primary")} />
                  <div className="min-w-0">
                    <div className="truncate text-sm font-medium">{cat.label}</div>
                    <div className="text-muted-foreground hidden truncate text-xs lg:block">{cat.description}</div>
                  </div>
                </div>
                <Badge variant={active ? "secondary" : "outline"} className="shrink-0 text-[10px]">
                  {cat.badge}
                </Badge>
              </button>
            );
          })}
        </nav>

        {/* Category Content */}
        <div className="min-w-0 flex-1 space-y-4">
          {activeCategory === "proxy" && (
            <ProxyNetworkSection
              loaded={loaded}
              trafficCapture={trafficCapture}
              webSearchEnabled={webSearch}
              webSearchProxy={proxyInput}
              globalProxyInput={globalProxyInput}
              globalProxySet={globalProxySet}
              globalProxyPoolEntry={globalProxyPoolEntry}
              privateEgressProxyInput={privateEgressProxy}
              privateEgressProxySet={privateEgressProxySet}
              savingPrivateEgress={savingPrivateEgress}
              proxyRotation={proxyRotation}
              proxyIsolationStatus={proxyIsolationStatus}
              proxyIsolationError={proxyIsolationError}
              savingGlobalProxy={savingGlobalProxy}
              testingGlobalProxy={testingGlobalProxy}
              savingRotation={savingRotation}
              dispatch={dispatch}
              onApplySettings={apply}
              onJumpCategory={selectCategory}
              onToggleTrafficCapture={toggleTraffic}
            />
          )}

          {activeCategory === "traffic" && (
            <div className="space-y-4">
              <Card>
                <CardHeader>
                  <CardTitle className="flex items-center gap-2 text-base">
                    <RadioTowerIcon className="size-4" />
                    {t("Traffic capture")}
                  </CardTitle>
                  <CardDescription>
                    {t(
                      "When enabled, every agent's HTTP traffic is stored in full through the recording proxy, and agents are injected with the traffic_search / traffic_get tools and proxy configuration (the prompt includes proxy notes).",
                    )}
                    <br />
                    {rich(
                      t(
                        "When off (default) no traffic is recorded: the agent does <b>not</b> receive proxy configuration or traffic tools, and the prompt contains <b>no</b> proxy-related content. Agents are rebuilt immediately after switching.",
                      ),
                    )}
                  </CardDescription>
                </CardHeader>
                <CardContent className="space-y-2.5">
                  <div className="flex items-center justify-between gap-4">
                    <Label htmlFor="traffic-capture" className="text-sm font-normal text-muted-foreground">
                      {trafficCapture
                        ? t("On · recording traffic and injecting proxy")
                        : t("Off · no recording, no proxy injection")}
                    </Label>
                    <Switch
                      id="traffic-capture"
                      checked={trafficCapture}
                      disabled={!loaded || saving}
                      onCheckedChange={toggleTraffic}
                    />
                  </div>
                  {loaded && !trafficCapture && (
                    <p className="rounded-md border border-amber-500/30 bg-amber-500/10 px-3 py-2 text-xs text-amber-600 dark:text-amber-400">
                      {t(
                        "Traffic capture is off: findings stay recorded, but captured HTTP traffic is required for provable findings.",
                      )}
                    </p>
                  )}
                </CardContent>
              </Card>

              <Card>
                <CardHeader>
                  <CardTitle className="flex items-center gap-2 text-base">
                    <RadioTowerIcon className="size-4" />
                    {t("Automatic agent traffic binding")}
                  </CardTitle>
                  <CardDescription id="agent-traffic-binding-description">
                    {rich(
                      t(
                        "Off by default. When enabled, the report agent triggered on weakness creation reviews existing HTTP requests/responses and links the matching traffic before writing the report. <b>Reading packets and the extra tool calls increase token consumption.</b>",
                      ),
                    )}
                    <br />
                    {t(
                      "Reporting still works for TCP, uncaptured traffic, or when no traffic matches. This switch does not affect traffic capture, manual binding, or viewing saved evidence. It takes effect for the next round of agents; once disabled, new automatic bindings are rejected immediately.",
                    )}
                  </CardDescription>
                </CardHeader>
                <CardContent className="flex items-center justify-between gap-4">
                  <Label htmlFor="agent-traffic-binding" className="text-sm font-normal text-muted-foreground">
                    {agentTrafficBinding
                      ? t("On · increases token consumption")
                      : t("Off · manual binding still available")}
                  </Label>
                  <Switch
                    id="agent-traffic-binding"
                    aria-describedby="agent-traffic-binding-description"
                    checked={agentTrafficBinding}
                    disabled={!loaded || saving}
                    onCheckedChange={toggleAgentTrafficBinding}
                  />
                </CardContent>
              </Card>

              <NoiseProfileCard />
              <DNSLogCard />
            </div>
          )}

          {activeCategory === "runtime" && (
            <div className="space-y-4">
              <Card>
                <CardHeader>
                  <CardTitle className="flex items-center gap-2 text-base">
                    <CpuIcon className="size-4" />
                    {t("Work concurrency · worker agent scaling")}
                  </CardTitle>
                  <CardDescription>
                    {rich(
                      t(
                        "By default, worker concurrency per task scales dynamically from LLM rate limits, 429 backoff, and server CPU/memory pressure. Changes <b>apply live to running tasks</b> without killing in-flight work.",
                      ),
                    )}
                  </CardDescription>
                </CardHeader>
                <CardContent className="flex flex-col gap-3">
                  <div className="flex flex-wrap items-center justify-between gap-2">
                    <Label htmlFor="worker-scale-mode" className="text-sm font-normal text-muted-foreground">
                      {t("Scaling mode")}
                    </Label>
                    <Select
                      value={workerScaleMode}
                      disabled={!loaded || savingWorkers}
                      onValueChange={(v) =>
                        dispatch({ type: "runtimeChanged", patch: { workerScaleMode: v as "auto" | "fixed" } })
                      }
                    >
                      <SelectTrigger id="worker-scale-mode" className="w-72">
                        <SelectValue />
                      </SelectTrigger>
                      <SelectContent>
                        <SelectItem value="auto">{t("Auto (LLM rate-limit & server status)")}</SelectItem>
                        <SelectItem value="fixed">{t("Fixed count")}</SelectItem>
                      </SelectContent>
                    </Select>
                  </div>

                  {workerScaleMode === "fixed" ? (
                    <div className="flex items-center gap-2">
                      <Label htmlFor="worker-fixed-count" className="text-sm font-normal text-muted-foreground">
                        {t("Workers per task")}
                      </Label>
                      <Input
                        id="worker-fixed-count"
                        type="number"
                        min={1}
                        className="w-28 font-mono text-sm"
                        placeholder="3"
                        value={workers}
                        disabled={!loaded || savingWorkers}
                        onChange={(e) => dispatch({ type: "runtimeChanged", patch: { workers: e.target.value } })}
                      />
                      <Button onClick={saveWorkers} disabled={!loaded || savingWorkers}>
                        {t("Save")}
                      </Button>
                    </div>
                  ) : (
                    <div className="flex flex-col gap-3">
                      <div className="grid grid-cols-2 gap-3 sm:grid-cols-4">
                        <div className="flex flex-col gap-1">
                          <Label htmlFor="worker-auto-min" className="text-xs text-muted-foreground">
                            {t("Min workers")}
                          </Label>
                          <Input
                            id="worker-auto-min"
                            type="number"
                            min={1}
                            max={128}
                            className="font-mono text-sm"
                            value={workerAutoMin}
                            disabled={!loaded || savingWorkers}
                            onChange={(e) =>
                              dispatch({ type: "runtimeChanged", patch: { workerAutoMin: e.target.value } })
                            }
                          />
                        </div>
                        <div className="flex flex-col gap-1">
                          <Label htmlFor="worker-auto-max" className="text-xs text-muted-foreground">
                            {t("Max workers")}
                          </Label>
                          <Input
                            id="worker-auto-max"
                            type="number"
                            min={1}
                            max={128}
                            className="font-mono text-sm"
                            value={workerAutoMax}
                            disabled={!loaded || savingWorkers}
                            onChange={(e) =>
                              dispatch({ type: "runtimeChanged", patch: { workerAutoMax: e.target.value } })
                            }
                          />
                        </div>
                        <div className="flex flex-col gap-1">
                          <Label htmlFor="worker-auto-cpu" className="text-xs text-muted-foreground">
                            {t("CPU high (%)")}
                          </Label>
                          <Input
                            id="worker-auto-cpu"
                            type="number"
                            min={40}
                            max={98}
                            className="font-mono text-sm"
                            value={workerAutoCpuHigh}
                            disabled={!loaded || savingWorkers}
                            onChange={(e) =>
                              dispatch({ type: "runtimeChanged", patch: { workerAutoCpuHigh: e.target.value } })
                            }
                          />
                        </div>
                        <div className="flex flex-col gap-1">
                          <Label htmlFor="worker-auto-mem" className="text-xs text-muted-foreground">
                            {t("Memory high (%)")}
                          </Label>
                          <Input
                            id="worker-auto-mem"
                            type="number"
                            min={40}
                            max={98}
                            className="font-mono text-sm"
                            value={workerAutoMemHigh}
                            disabled={!loaded || savingWorkers}
                            onChange={(e) =>
                              dispatch({ type: "runtimeChanged", patch: { workerAutoMemHigh: e.target.value } })
                            }
                          />
                        </div>
                      </div>
                      <div className="flex justify-end">
                        <Button onClick={saveWorkers} disabled={!loaded || savingWorkers}>
                          {t("Save")}
                        </Button>
                      </div>
                    </div>
                  )}
                </CardContent>
              </Card>

              <Card>
                <CardHeader>
                  <CardTitle className="flex items-center gap-2 text-base">
                    <CpuIcon className="size-4" />
                    {t("Custom scripts · Python interpreter")}
                  </CardTitle>
                  <CardDescription>
                    {rich(
                      t(
                        "Custom <b>script</b> tools run Python with it. Auto-detected at startup (python3 first); you can enter an absolute path to a venv / specific version here; leave empty to auto-detect at runtime.",
                      ),
                    )}
                  </CardDescription>
                </CardHeader>
                <CardContent className="flex flex-col gap-3">
                  <div className="flex items-center gap-2">
                    <Input
                      className="font-mono text-sm"
                      placeholder={t("/usr/bin/python3 (empty = auto-detect)")}
                      value={pyInterp}
                      disabled={!loaded || saving}
                      onChange={(e) =>
                        dispatch({ type: "runtimeChanged", patch: { pythonInterpreter: e.target.value } })
                      }
                    />
                    <Button variant="outline" onClick={detectPython} disabled={!loaded || saving}>
                      {t("Re-detect")}
                    </Button>
                    <Button onClick={savePython} disabled={!loaded || saving}>
                      {t("Save")}
                    </Button>
                  </div>
                </CardContent>
              </Card>

              <SystemUpdateCard />
            </div>
          )}

          {activeCategory === "search" && (
            <div className="space-y-4">
              <Card>
                <CardHeader>
                  <CardTitle className="flex items-center gap-2 text-base">
                    <SearchIcon className="size-4" />
                    {t("Web search")}
                  </CardTitle>
                  <CardDescription>
                    {rich(
                      t(
                        "This is the web search <b>master switch + source config</b>. Only when it is enabled can <b>each agent's config</b> separately choose whether to enable <b>web_search</b> (returns only titles/links/snippets without fetching bodies; fetching is handled by WebFetch). Web search does <b>not</b> go through the recording proxy and is independent of traffic capture.",
                      ),
                    )}
                    <br />
                    {rich(
                      t(
                        "Sources: <b>DuckDuckGo (ddgs)</b> (no key needed), <b>Brave (free tier)</b> (requires a Brave API Key), <b>Tavily</b> (requires a Tavily API Key) or <b>DeepSeek</b> (reuses the current LLM config). When the master switch is off, the per-agent web search switches are unavailable.",
                      ),
                    )}
                  </CardDescription>
                </CardHeader>
                <CardContent className="flex flex-col gap-4">
                  <div className="flex items-center justify-between gap-4">
                    <Label htmlFor="web-search" className="text-sm font-normal text-muted-foreground">
                      {webSearch
                        ? t("Master switch on · can be enabled per agent config")
                        : t("Off · agents cannot enable web search")}
                    </Label>
                    <Switch
                      id="web-search"
                      checked={webSearch}
                      disabled={!loaded || saving}
                      onCheckedChange={(v) => {
                        dispatch({ type: "webSearchChanged", patch: { enabled: v } }); // optimistic
                        saveWebSearch({ web_search_enabled: v });
                      }}
                    />
                  </div>

                  {webSearch && (
                    <div className="flex items-center justify-between gap-4">
                      <Label className="text-sm font-normal text-muted-foreground">{t("Search source")}</Label>
                      <Select
                        value={backend}
                        disabled={!loaded || saving}
                        onValueChange={(v) => {
                          dispatch({ type: "webSearchChanged", patch: { backend: v } }); // optimistic
                          saveWebSearch({ web_search_backend: v });
                        }}
                      >
                        <SelectTrigger className="w-56 shrink-0">
                          <SelectValue placeholder={t("Choose a source")} />
                        </SelectTrigger>
                        <SelectContent>
                          <SelectItem value="ddgs">{t("DuckDuckGo (ddgs · free, no key)")}</SelectItem>
                          <SelectItem value="brave-free">{t("Brave (free tier · requires key)")}</SelectItem>
                          <SelectItem value="tavily">{t("Tavily (requires key)")}</SelectItem>
                          <SelectItem value="keenable">{t("Keenable (keyless, optional key)")}</SelectItem>
                          <SelectItem value="deepseek">{t("DeepSeek (official)")}</SelectItem>
                        </SelectContent>
                      </Select>
                    </div>
                  )}

                  {webSearch && backend === "deepseek" && (
                    <div className="border-border/60 bg-muted/30 flex flex-col gap-2 rounded-md border p-3">
                      <p className="text-sm font-medium">{t("DeepSeek official web search")}</p>
                      <p className="text-muted-foreground text-xs leading-relaxed">
                        {rich(
                          t(
                            "This source directly reuses the <b>currently active LLM config</b>. It therefore supports <b>official DeepSeek models only</b>, and that config <b>must use the anthropic protocol</b> — DeepSeek's OpenAI-protocol endpoint does not support server-side search. This source may stop working after switching LLM configs.",
                          ),
                        )}
                      </p>
                      <p className="text-muted-foreground text-xs leading-relaxed">
                        {rich(
                          t(
                            "Unlike other sources, the search runs <b>server-side on DeepSeek</b>: each search consumes an extra model call (incurring token costs), search requests <b>do not go through the egress proxy above</b> and are <b>not recorded as traffic</b>; results contain <b>titles and links only</b> (no snippets); use WebFetch when you need the page body.",
                          ),
                        )}
                      </p>
                      <p className="text-muted-foreground text-xs leading-relaxed">
                        {t(
                          'Verify these conditions yourself; the system does not block on them. Use the "Test search" button below to run a real search and check.',
                        )}
                      </p>
                    </div>
                  )}

                  {webSearch && backend === "brave-free" && (
                    <div className="flex flex-col gap-2">
                      <Label htmlFor="brave-key" className="text-sm font-normal text-muted-foreground">
                        Brave Search API Key
                        {braveKeySet && <span className="ml-2 text-xs text-emerald-500">{t("Configured")}</span>}
                      </Label>
                      <div className="flex items-center gap-2">
                        <Input
                          id="brave-key"
                          type="password"
                          autoComplete="off"
                          placeholder={braveKeySet ? t("Configured (leave empty to keep)") : t("Enter Brave API Key")}
                          value={braveKeyInput}
                          disabled={!loaded || savingKey}
                          onChange={(e) =>
                            dispatch({ type: "apiKeyInputChanged", provider: "brave", input: e.target.value })
                          }
                        />
                        <Button
                          type="button"
                          onClick={saveBraveKey}
                          disabled={!loaded || savingKey || braveKeyInput.trim() === ""}
                        >
                          {t("Save")}
                        </Button>
                      </div>
                      {braveNeedsKey && (
                        <p className="text-xs text-amber-500">
                          {t(
                            "Brave is selected but no key is configured — the search tool stays disabled until you save one.",
                          )}
                        </p>
                      )}
                      <p className="text-muted-foreground text-xs">
                        {t(
                          "The free tier allows about 2,000 queries/month. Get a key at https://brave.com/search/api/.",
                        )}
                      </p>
                    </div>
                  )}

                  {webSearch && backend === "tavily" && (
                    <div className="flex flex-col gap-2">
                      <Label htmlFor="tavily-key" className="text-sm font-normal text-muted-foreground">
                        Tavily Search API Key
                        {tavilyKeySet && <span className="ml-2 text-xs text-emerald-500">{t("Configured")}</span>}
                      </Label>
                      <div className="flex items-center gap-2">
                        <Input
                          id="tavily-key"
                          type="password"
                          autoComplete="off"
                          placeholder={
                            tavilyKeySet ? t("Configured (leave empty to keep)") : t("Enter Tavily API Key (tvly-…)")
                          }
                          value={tavilyKeyInput}
                          disabled={!loaded || savingTavilyKey}
                          onChange={(e) =>
                            dispatch({ type: "apiKeyInputChanged", provider: "tavily", input: e.target.value })
                          }
                        />
                        <Button
                          type="button"
                          onClick={saveTavilyKey}
                          disabled={!loaded || savingTavilyKey || tavilyKeyInput.trim() === ""}
                        >
                          {t("Save")}
                        </Button>
                      </div>
                      {webSearch && backend === "tavily" && !tavilyKeySet && (
                        <p className="text-xs text-amber-500">
                          {t(
                            "Tavily is selected but no key is configured — the search tool stays disabled until you save one.",
                          )}
                        </p>
                      )}
                      <p className="text-muted-foreground text-xs">
                        {t("Register and get an API key at https://tavily.com.")}
                      </p>
                    </div>
                  )}

                  {webSearch && backend === "keenable" && (
                    <div className="flex flex-col gap-2">
                      <Label htmlFor="keenable-key" className="text-sm font-normal text-muted-foreground">
                        {t("Keenable Search API Key (optional)")}
                        {keenableKeySet && <span className="ml-2 text-xs text-emerald-500">{t("Configured")}</span>}
                      </Label>
                      <div className="flex items-center gap-2">
                        <Input
                          id="keenable-key"
                          type="password"
                          autoComplete="off"
                          placeholder={
                            keenableKeySet
                              ? t("Configured (leave empty to keep)")
                              : t("Optional: leave empty for the keyless endpoint")
                          }
                          value={keenableKeyInput}
                          disabled={!loaded || savingKeenableKey}
                          onChange={(e) =>
                            dispatch({ type: "apiKeyInputChanged", provider: "keenable", input: e.target.value })
                          }
                        />
                        <Button
                          type="button"
                          onClick={saveKeenableKey}
                          disabled={!loaded || savingKeenableKey || keenableKeyInput.trim() === ""}
                        >
                          {t("Save")}
                        </Button>
                      </div>
                      <p className="text-muted-foreground text-xs leading-relaxed">
                        {rich(
                          t(
                            "Queries leave this instance and go to api.keenable.ai. The request carries <b>X-Keenable-Title: SAFEGUARD</b> so the provider can identify the caller. With no key, the public endpoint is rate-limited per IP; a key raises the limit, but the backend works without one.",
                          ),
                        )}
                      </p>
                    </div>
                  )}

                  {webSearch && (
                    <div className="flex flex-col gap-2 border-t pt-4">
                      <div className="flex items-center justify-between gap-2">
                        <Label htmlFor="ws-proxy" className="text-sm font-normal text-muted-foreground">
                          {t("Web search proxy (optional)")}
                        </Label>
                        <Button
                          type="button"
                          variant="ghost"
                          size="sm"
                          className="h-6 px-2 text-xs"
                          onClick={() => selectCategory("proxy")}
                        >
                          {t("Compare with Destination Proxy")}
                        </Button>
                      </div>
                      <div className="flex items-center gap-2">
                        <Input
                          id="ws-proxy"
                          autoComplete="off"
                          placeholder={t("http://host:port or socks5://host:port (empty = direct)")}
                          value={proxyInput}
                          disabled={!loaded || savingProxy}
                          onChange={(e) => dispatch({ type: "webSearchChanged", patch: { proxy: e.target.value } })}
                        />
                        <Button type="button" onClick={saveProxy} disabled={!loaded || savingProxy}>
                          {t("Save")}
                        </Button>
                      </div>
                      <p className="text-muted-foreground text-xs">
                        {t(
                          "A dedicated egress proxy used only to reach search endpoints (VPN/SOCKS etc.). Unrelated to the traffic-recording MITM proxy; use it to reach endpoints when the network is blocked.",
                        )}
                      </p>
                    </div>
                  )}

                  {webSearch && (
                    <div className="flex items-center justify-between gap-4 border-t pt-4">
                      <p className="text-muted-foreground text-xs">
                        {t(
                          'Run a real "test" search with the current config (source + proxy + key) to verify it works.',
                        )}
                      </p>
                      <Button
                        type="button"
                        variant="outline"
                        onClick={runTest}
                        disabled={!loaded || testing}
                        className="shrink-0"
                      >
                        {testing ? t("Testing…") : t("Test search")}
                      </Button>
                    </div>
                  )}
                </CardContent>
              </Card>

              <Card>
                <CardHeader className="flex flex-col gap-2 sm:flex-row sm:items-start sm:justify-between">
                  <div className="space-y-1">
                    <CardTitle className="flex items-center gap-2 text-base">
                      <RadarIcon className="size-4" />
                      Shodan
                    </CardTitle>
                    <CardDescription>
                      {rich(
                        t(
                          "Configure Shodan cyberspace intelligence. When enabled with an API key, agents receive the host-side <b>shodan_query</b> tool (host lookup, dork search, hit count, domain subdomains, DNS resolve/reverse, and InternetDB) without exposing the API key inside worker sandboxes.",
                        ),
                      )}
                    </CardDescription>
                  </div>
                  <Link
                    href="/function/sync"
                    className="text-primary inline-flex shrink-0 items-center gap-1 text-xs font-medium hover:underline"
                  >
                    {t("Open Asset Sync")}
                    <ExternalLinkIcon className="size-3" />
                  </Link>
                </CardHeader>
                <CardContent className="flex flex-col gap-4">
                  <div className="flex items-center justify-between gap-4">
                    <Label htmlFor="shodan-enabled" className="text-sm font-normal text-muted-foreground">
                      {shodanEnabled
                        ? t("Enabled · agents can call shodan_query when API key is configured")
                        : t("Off · shodan_query tool disabled for agents")}
                    </Label>
                    <Switch
                      id="shodan-enabled"
                      checked={shodanEnabled}
                      disabled={!loaded || savingShodan}
                      onCheckedChange={toggleShodan}
                    />
                  </div>

                  <div className="flex flex-col gap-2">
                    <Label htmlFor="shodan-key" className="text-sm font-normal text-muted-foreground">
                      Shodan API Key
                      {shodanKeySet && <span className="ml-2 text-xs text-emerald-500">{t("Configured")}</span>}
                    </Label>
                    <div className="flex flex-wrap items-center gap-2 sm:flex-nowrap">
                      <Input
                        id="shodan-key"
                        type="password"
                        autoComplete="off"
                        placeholder={shodanKeySet ? t("Configured (leave empty to keep)") : t("Enter Shodan API Key")}
                        value={shodanKeyInput}
                        disabled={!loaded || savingShodanKey}
                        onChange={(e) =>
                          dispatch({ type: "apiKeyInputChanged", provider: "shodan", input: e.target.value })
                        }
                      />
                      <Button
                        type="button"
                        onClick={saveShodanKey}
                        disabled={!loaded || savingShodanKey || shodanKeyInput.trim() === ""}
                      >
                        {t("Save")}
                      </Button>
                      {shodanKeySet && (
                        <Button
                          type="button"
                          variant="outline"
                          onClick={clearShodanKey}
                          disabled={!loaded || savingShodanKey}
                        >
                          {t("Clear")}
                        </Button>
                      )}
                    </div>
                    {shodanEnabled && !shodanKeySet && (
                      <p className="text-xs text-amber-500">
                        {t(
                          "Shodan is enabled but no API key is configured — shodan_query stays disabled until you save one.",
                        )}
                      </p>
                    )}
                    <p className="text-muted-foreground text-xs">
                      {t("Get your API key from https://account.shodan.io/. Key is encrypted at rest.")}
                    </p>
                  </div>

                  <div className="flex flex-col gap-2 border-t pt-4">
                    <div className="flex items-center justify-between gap-2">
                      <Label htmlFor="shodan-proxy" className="text-sm font-normal text-muted-foreground">
                        {t("Shodan proxy (optional)")}
                      </Label>
                      <Button
                        type="button"
                        variant="ghost"
                        size="sm"
                        className="h-6 px-2 text-xs"
                        onClick={() => selectCategory("proxy")}
                      >
                        {t("Compare with Destination Proxy")}
                      </Button>
                    </div>
                    <div className="flex flex-wrap items-center gap-2 sm:flex-nowrap">
                      <Input
                        id="shodan-proxy"
                        autoComplete="off"
                        placeholder={t(
                          "http://host:port or socks5://host:port (empty = inherit global proxy / direct)",
                        )}
                        value={shodanProxyInput}
                        disabled={!loaded || savingShodanProxy}
                        onChange={(e) => dispatch({ type: "shodanChanged", patch: { proxy: e.target.value } })}
                      />
                      <Button type="button" onClick={saveShodanProxy} disabled={!loaded || savingShodanProxy}>
                        {t("Save")}
                      </Button>
                    </div>
                    <p className="text-muted-foreground text-xs">
                      {t(
                        "Optional proxy used only for Shodan API requests. When empty, falls back to the global egress proxy (or direct if none).",
                      )}
                    </p>
                  </div>

                  <div className="flex flex-wrap items-center justify-between gap-4 border-t pt-4">
                    <p className="text-muted-foreground text-xs">
                      {t("Verify your Shodan API key and check remaining query/scan credits via /api-info.")}
                    </p>
                    <Button
                      type="button"
                      variant="outline"
                      onClick={runShodanTest}
                      disabled={!loaded || testingShodan}
                      className="shrink-0"
                    >
                      {testingShodan ? t("Testing…") : t("Test Shodan")}
                    </Button>
                  </div>
                </CardContent>
              </Card>

              <Card>
                <CardHeader className="flex flex-col gap-2 sm:flex-row sm:items-start sm:justify-between">
                  <div className="space-y-1">
                    <CardTitle className="flex items-center gap-2 text-base">
                      <RadarIcon className="size-4" />
                      FOFA
                    </CardTitle>
                    <CardDescription>
                      {t(
                        "Configure FOFA cyberspace search credentials, preview dork queries, and import asset collections on the Asset sync page.",
                      )}
                    </CardDescription>
                  </div>
                  <Button asChild variant="outline" size="sm" className="shrink-0">
                    <Link href="/function/sync?tab=fofa">
                      {t("Open FOFA config")}
                      <ExternalLinkIcon className="ml-1.5 size-3.5" />
                    </Link>
                  </Button>
                </CardHeader>
              </Card>
            </div>
          )}

          {activeCategory === "agent" && (
            <div className="space-y-4">
              <Card>
                <CardHeader className="flex flex-col gap-2 sm:flex-row sm:items-start sm:justify-between">
                  <div className="space-y-1">
                    <CardTitle className="flex items-center gap-2 text-base">
                      <GlobeIcon className="size-4" />
                      {t("Output language (reports & processes)")}
                    </CardTitle>
                    <CardDescription>
                      {t(
                        "Configure the natural language used for autonomous processes (planner, worker, goals, compaction, side Q&A, chat) and generated deliverables (reports, briefings, exports). Commands, URLs, payloads, and raw evidence remain verbatim.",
                      )}
                    </CardDescription>
                  </div>
                  <Button
                    type="button"
                    variant="outline"
                    size="sm"
                    className="shrink-0"
                    disabled={!loaded || savingLanguage || (outputLanguage === locale && reportLanguage === "follow")}
                    onClick={matchUiLanguage}
                  >
                    {t("Match current UI language")}
                  </Button>
                </CardHeader>
                <CardContent className="space-y-4">
                  <div className="flex flex-col gap-2 sm:flex-row sm:items-center sm:justify-between">
                    <div className="space-y-0.5">
                      <Label htmlFor="output-language-select" className="text-sm font-medium">
                        {t("Process & interaction language")}
                      </Label>
                      <p className="text-xs text-muted-foreground">
                        {t(
                          "Controls planner intents, worker observations/findings, goal decomposition, graph summaries, side Q&A, and chat replies.",
                        )}
                      </p>
                    </div>
                    <Select
                      value={outputLanguage}
                      disabled={!loaded || savingLanguage}
                      onValueChange={(v) => saveOutputLanguage(v as OutputLanguageCode)}
                    >
                      <SelectTrigger id="output-language-select" className="w-full sm:w-64">
                        <SelectValue />
                      </SelectTrigger>
                      <SelectContent>
                        {OUTPUT_LANGUAGE_OPTIONS.map((opt) => (
                          <SelectItem key={opt.code} value={opt.code}>
                            {opt.label}
                          </SelectItem>
                        ))}
                      </SelectContent>
                    </Select>
                  </div>

                  <div className="flex flex-col gap-2 sm:flex-row sm:items-center sm:justify-between">
                    <div className="space-y-0.5">
                      <Label htmlFor="report-language-select" className="text-sm font-medium">
                        {t("Report & briefing language")}
                      </Label>
                      <p className="text-xs text-muted-foreground">
                        {t(
                          "Controls detailed weakness reports, retest verdicts, task assessment reports, exports, and briefings.",
                        )}
                      </p>
                    </div>
                    <Select
                      value={reportLanguage}
                      disabled={!loaded || savingLanguage}
                      onValueChange={(v) => saveReportLanguage(v as ReportLanguageSetting)}
                    >
                      <SelectTrigger id="report-language-select" className="w-full sm:w-64">
                        <SelectValue />
                      </SelectTrigger>
                      <SelectContent>
                        <SelectItem value="follow">{t("Follow process language")}</SelectItem>
                        {OUTPUT_LANGUAGE_OPTIONS.map((opt) => (
                          <SelectItem key={opt.code} value={opt.code}>
                            {opt.label}
                          </SelectItem>
                        ))}
                      </SelectContent>
                    </Select>
                  </div>
                </CardContent>
              </Card>

              <Card>
                <CardHeader>
                  <CardTitle className="flex items-center gap-2 text-base">
                    <ShieldAlertIcon className="size-4" />
                    {t("Operation constraint injection")}
                  </CardTitle>
                  <CardDescription>
                    {rich(
                      t(
                        'When enabled, each task\'s <b>operation constraints</b> (the allow/deny entries maintained under "Operation constraints" in the task overview) are spliced into the corresponding agent\'s system prompt to bound the exploration scope (e.g. "only test the current port", "no brute forcing").',
                      ),
                    )}
                    <br />
                    {rich(
                      t(
                        "You can control injection into the <b>planner</b> and the <b>worker</b> separately; both are on by default. Switching takes effect immediately (read on the next turn) without rebuilding agents. When off, the agent no longer sees the constraints.",
                      ),
                    )}
                  </CardDescription>
                </CardHeader>
                <CardContent className="flex flex-col gap-4">
                  <div className="flex items-center justify-between gap-4">
                    <Label htmlFor="inject-planner" className="text-sm font-normal text-muted-foreground">
                      {injectPlanner ? t("Inject into planner · On") : t("Inject into planner · Off")}
                    </Label>
                    <Switch
                      id="inject-planner"
                      checked={injectPlanner}
                      disabled={!loaded}
                      onCheckedChange={toggleInjectPlanner}
                    />
                  </div>
                  <div className="flex items-center justify-between gap-4">
                    <Label htmlFor="inject-worker" className="text-sm font-normal text-muted-foreground">
                      {injectWorker ? t("Inject into worker · On") : t("Inject into worker · Off")}
                    </Label>
                    <Switch
                      id="inject-worker"
                      checked={injectWorker}
                      disabled={!loaded}
                      onCheckedChange={toggleInjectWorker}
                    />
                  </div>
                </CardContent>
              </Card>

              <Card>
                <CardHeader>
                  <CardTitle className="flex items-center gap-2 text-base">
                    <FlaskConicalIcon className="size-4" />
                    {t("Experimental features")}
                  </CardTitle>
                  <CardDescription>
                    {t(
                      "Mechanisms still being validated, off by default. They may change agent behavior or affect stability; enable only after understanding the impact.",
                    )}
                    <br />
                    {rich(
                      t(
                        "<b>noa context compaction</b>: the model actively compacts long conversation history (norma v0.4.0). When enabled, the four agent types integrated into the platform (<b>planner / worker / main agent / chat</b>) switch to noa-managed context in place of the built-in compaction, and the pre-compaction originals are archived under the task working directory for later review. Switching takes effect immediately (for runs started afterwards) without rebuilding agents; when disabled, the built-in compaction is restored immediately.",
                      ),
                    )}
                  </CardDescription>
                </CardHeader>
                <CardContent className="flex items-center justify-between gap-4">
                  <Label htmlFor="noa-compaction" className="text-sm font-normal text-muted-foreground">
                    {noaCompaction ? t("noa context compaction · On") : t("noa context compaction · Off")}
                  </Label>
                  <Switch
                    id="noa-compaction"
                    checked={noaCompaction}
                    disabled={!loaded}
                    onCheckedChange={toggleNoaCompaction}
                  />
                </CardContent>
              </Card>

              <Card>
                <CardHeader>
                  <CardTitle className="flex items-center gap-2 text-base">
                    <KeyboardIcon className="size-4" />
                    {t("Chat input send key binding")}
                  </CardTitle>
                  <CardDescription>
                    {t(
                      "Shared by the main-agent chat inputs on the chat page and task details; takes effect immediately on selection, no saving needed.",
                    )}
                    <br />
                    {rich(
                      t(
                        "This preference <b>lives only in this browser</b>, does not sync with the account, and must be set again after switching browsers or clearing site data.",
                      ),
                    )}
                  </CardDescription>
                </CardHeader>
                <CardContent className="flex items-center justify-between gap-4">
                  <Label htmlFor="chat-send-mode" className="text-sm font-normal text-muted-foreground">
                    {t("Send mode")}
                  </Label>
                  <Select value={sendMode} onValueChange={(v) => setChatSendMode(v as ChatSendMode)}>
                    <SelectTrigger id="chat-send-mode" className="w-72">
                      <SelectValue />
                    </SelectTrigger>
                    <SelectContent>
                      {CHAT_SEND_MODE_OPTIONS.map((option) => (
                        <SelectItem key={option.value} value={option.value}>
                          {option.label}
                        </SelectItem>
                      ))}
                    </SelectContent>
                  </Select>
                </CardContent>
              </Card>
            </div>
          )}
        </div>
      </div>
    </div>
  );
}

function DNSLogCard() {
  const [saved, setSaved] = React.useState<Awaited<ReturnType<typeof api.dnslogSettings>> | null>(null);
  const [form, setForm] = React.useState({ enabled: false, server: "", domain: "" });
  const [token, setToken] = React.useState<string | undefined>();
  const [busy, setBusy] = React.useState(false);
  const [error, setError] = React.useState("");
  const apply = React.useCallback((value: Awaited<ReturnType<typeof api.dnslogSettings>>) => {
    setSaved(value);
    setForm({ enabled: value.enabled, server: value.server, domain: value.domain });
    setToken(undefined);
    setError("");
  }, []);
  const load = React.useCallback(() => {
    setBusy(true);
    api
      .dnslogSettings()
      .then(apply)
      .catch((e: Error) => setError(e.message))
      .finally(() => setBusy(false));
  }, [apply]);
  React.useEffect(load, [load]);
  const dirty =
    !saved ||
    token !== undefined ||
    form.enabled !== saved.enabled ||
    form.server !== saved.server ||
    form.domain !== saved.domain;
  const save = async () => {
    setBusy(true);
    try {
      apply(await api.setDNSLogSettings({ ...form, token }));
      toast.success(t("Saved"));
    } catch (e) {
      toast.error(t("Operation failed: {error}", { error: (e as Error).message }));
    } finally {
      setBusy(false);
    }
  };
  const test = async () => {
    setBusy(true);
    try {
      await api.testDNSLog();
      toast.success(t("Success"));
    } catch (e) {
      toast.error(t("Operation failed: {error}", { error: (e as Error).message }));
    } finally {
      setBusy(false);
    }
  };
  return (
    <Card className="mb-4 break-inside-avoid md:mb-6" data-testid="dnslog-settings">
      <CardHeader>
        <CardTitle>DNSLog (Interactsh)</CardTitle>
      </CardHeader>
      <CardContent className="flex flex-col gap-4">
        {error && <p role="alert">{error}</p>}
        {!saved && (
          <Button variant="outline" disabled={busy} onClick={load}>
            {busy ? t("Loading…") : t("Reload")}
          </Button>
        )}
        <div className="flex items-center justify-between">
          <Label htmlFor="dnslog-enabled">{t("Enable")}</Label>
          <Switch
            id="dnslog-enabled"
            checked={form.enabled}
            disabled={!saved || busy}
            onCheckedChange={(enabled) => setForm({ ...form, enabled })}
          />
        </div>
        <Label htmlFor="dnslog-server">{t("URL")}</Label>
        <Input
          id="dnslog-server"
          value={form.server}
          placeholder="https://dnslog.example.com"
          disabled={!saved || busy}
          onChange={(e) => setForm({ ...form, server: e.target.value })}
        />
        <Label htmlFor="dnslog-domain">{t("Domain")}</Label>
        <Input
          id="dnslog-domain"
          value={form.domain}
          placeholder="callbacks.example.com"
          disabled={!saved || busy}
          onChange={(e) => setForm({ ...form, domain: e.target.value })}
        />
        <Label htmlFor="dnslog-token">{t("Token")}</Label>
        <div className="flex gap-2">
          <Input
            id="dnslog-token"
            type="password"
            autoComplete="new-password"
            value={token ?? ""}
            placeholder={token === undefined && saved?.token_set ? t("Configured") : ""}
            disabled={!saved || busy}
            onChange={(e) => setToken(e.target.value)}
          />
          <Button variant="outline" disabled={!saved || busy} onClick={() => setToken("")}>
            {t("Clear")}
          </Button>
        </div>
        <div className="flex flex-wrap gap-2">
          <Button disabled={!saved || busy || !dirty} onClick={() => void save()}>
            {t("Save")}
          </Button>
          <Button variant="outline" disabled={!saved?.enabled || busy || dirty} onClick={() => void test()}>
            {t("Test connection")}
          </Button>
        </div>
      </CardContent>
    </Card>
  );
}
