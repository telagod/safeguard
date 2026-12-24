import { isDispatchSnapshot } from "@/lib/dispatch-settings";
import {
  normalizeOutputLanguage,
  normalizeReportLanguage,
  type OutputLanguageCode,
  type ReportLanguageSetting,
} from "@/lib/output-languages";
import {
  createRequests,
  isRequestAction,
  type RequestAction,
  type Requests,
  requestReducer,
} from "@/lib/reducers/request";
import { mergePatch, setSlice } from "@/lib/reducers/slice";
import type { ProxyIsolationStatus, ProxyPoolRotateMode, Settings } from "@/lib/types";

/** On/off switches that save immediately (optimistic, reverted on failure). */
export type SettingsSwitches = {
  trafficCapture: boolean;
  agentTrafficBinding: boolean;
  /** Operation constraint injection scope (both on by default). */
  injectPlanner: boolean;
  injectWorker: boolean;
  /** Experimental: noa context compaction (off by default). */
  noaCompaction: boolean;
};

export type SettingsSwitch = keyof SettingsSwitches;

export type WebSearchSettings = {
  enabled: boolean;
  backend: string;
  proxy: string;
};

export type ShodanSettings = {
  enabled: boolean;
  proxy: string;
  proxySet: boolean;
};

export type ApiKeyProvider = "brave" | "tavily" | "keenable" | "shodan";

/** A write-only search API key: whether one is stored, and what is typed into the input. */
export type ApiKeyField = { set: boolean; input: string };

export type RuntimeSettings = {
  dispatchAvailable: boolean;
  pythonInterpreter: string;
  workers: string;
  workerScaleMode: "auto" | "fixed";
  workerAutoMin: string;
  workerAutoMax: string;
  workerAutoCpuHigh: string;
  workerAutoMemHigh: string;
};

export type ProxyRotationSettings = {
  mode: ProxyPoolRotateMode;
  intervalSec: string;
  skipUnhealthy: boolean;
};

/**
 * "save" covers the shared busy flag (traffic switches, web search, Python interpreter);
 * the rest each guard their own input.
 */
export type SettingsRequest =
  | "save"
  | "braveKey"
  | "tavilyKey"
  | "keenableKey"
  | "shodanSave"
  | "shodanKey"
  | "shodanProxy"
  | "shodanTest"
  | "proxy"
  | "globalProxy"
  | "globalProxyTest"
  | "privateEgress"
  | "proxyRotation"
  | "language"
  | "test";

export type SystemSettingsPageState = {
  /** True once the first settings fetch settled (success or not). */
  loaded: boolean;
  switches: SettingsSwitches;
  webSearch: WebSearchSettings;
  shodan: ShodanSettings;
  apiKeys: Record<ApiKeyProvider, ApiKeyField>;
  globalProxy: string;
  globalProxySet: boolean;
  globalProxyPoolEntry: { id: number; label: string } | null;
  privateEgressProxy: string;
  privateEgressProxySet: boolean;
  proxyRotation: ProxyRotationSettings;
  proxyIsolationStatus: ProxyIsolationStatus;
  proxyIsolationError: string;
  runtime: RuntimeSettings;
  outputLanguage: OutputLanguageCode;
  reportLanguage: ReportLanguageSetting;
  requests: Requests<SettingsRequest>;
};

export type SystemSettingsPageAction =
  | RequestAction<SettingsRequest>
  | { type: "settingsLoaded"; settings: Settings }
  | { type: "loadFinished" }
  | { type: "switchChanged"; key: SettingsSwitch; value: boolean }
  | { type: "webSearchChanged"; patch: Partial<WebSearchSettings> }
  | { type: "shodanChanged"; patch: Partial<ShodanSettings> }
  | { type: "apiKeyInputChanged"; provider: ApiKeyProvider; input: string }
  | { type: "apiKeySaved"; provider: ApiKeyProvider; settings: Settings }
  | { type: "globalProxyChanged"; value: string }
  | { type: "privateEgressProxyChanged"; value: string }
  | { type: "proxyRotationChanged"; patch: Partial<ProxyRotationSettings> }
  | { type: "runtimeChanged"; patch: Partial<RuntimeSettings> }
  | { type: "languageChanged"; patch: { outputLanguage?: OutputLanguageCode; reportLanguage?: ReportLanguageSetting } };

export const initialSystemSettingsPageState: SystemSettingsPageState = {
  loaded: false,
  switches: {
    trafficCapture: false,
    agentTrafficBinding: false,
    injectPlanner: true,
    injectWorker: true,
    noaCompaction: false,
  },
  webSearch: { enabled: false, backend: "ddgs", proxy: "" },
  shodan: { enabled: false, proxy: "", proxySet: false },
  apiKeys: {
    brave: { set: false, input: "" },
    tavily: { set: false, input: "" },
    keenable: { set: false, input: "" },
    shodan: { set: false, input: "" },
  },
  globalProxy: "",
  globalProxySet: false,
  globalProxyPoolEntry: null,
  privateEgressProxy: "",
  privateEgressProxySet: false,
  proxyRotation: {
    mode: "off",
    intervalSec: "300",
    skipUnhealthy: true,
  },
  proxyIsolationStatus: "direct",
  proxyIsolationError: "",
  runtime: {
    pythonInterpreter: "",
    dispatchAvailable: false,
    workers: "3",
    workerScaleMode: "auto",
    workerAutoMin: "1",
    workerAutoMax: "8",
    workerAutoCpuHigh: "80",
    workerAutoMemHigh: "85",
  },
  outputLanguage: "en",
  reportLanguage: "follow",
  requests: createRequests<SettingsRequest>([
    "save",
    "braveKey",
    "tavilyKey",
    "keenableKey",
    "shodanSave",
    "shodanKey",
    "shodanProxy",
    "shodanTest",
    "proxy",
    "globalProxy",
    "globalProxyTest",
    "privateEgress",
    "proxyRotation",
    "language",
    "test",
  ]),
};

function setApiKey(state: SystemSettingsPageState, provider: ApiKeyProvider, patch: Partial<ApiKeyField>) {
  const next = mergePatch(state.apiKeys[provider], patch);
  return next === state.apiKeys[provider] ? state : { ...state, apiKeys: { ...state.apiKeys, [provider]: next } };
}

/** Copies server settings into the form, including plaintext API keys when the server returns them. */
function applySettings(state: SystemSettingsPageState, s: Settings): SystemSettingsPageState {
  let next = setSlice(
    state,
    "switches",
    mergePatch(state.switches, {
      trafficCapture: !!s.traffic_capture,
      agentTrafficBinding: !!s.agent_traffic_binding,
      injectPlanner: s.constraints_inject_planner !== false,
      injectWorker: s.constraints_inject_worker !== false,
      noaCompaction: !!s.noa_compaction,
    }),
  );
  next = setSlice(
    next,
    "webSearch",
    mergePatch(next.webSearch, {
      enabled: !!s.web_search_enabled,
      backend: s.web_search_backend || "ddgs",
      proxy: s.web_search_proxy ?? "",
    }),
  );
  next = setSlice(
    next,
    "shodan",
    mergePatch(next.shodan, {
      enabled: !!s.shodan_enabled,
      proxy: s.shodan_proxy ?? "",
      proxySet: s.shodan_proxy_set !== undefined ? !!s.shodan_proxy_set : Boolean(s.shodan_proxy?.trim()),
    }),
  );
  next = setApiKey(next, "brave", {
    set: !!s.brave_key_set,
    ...(s.brave_search_api_key !== undefined ? { input: s.brave_search_api_key } : {}),
  });
  next = setApiKey(next, "tavily", {
    set: !!s.tavily_key_set,
    ...(s.tavily_search_api_key !== undefined ? { input: s.tavily_search_api_key } : {}),
  });
  next = setApiKey(next, "keenable", {
    set: !!s.keenable_key_set,
    ...(s.keenable_search_api_key !== undefined ? { input: s.keenable_search_api_key } : {}),
  });
  next = setApiKey(next, "shodan", {
    set: !!s.shodan_key_set,
    ...(s.shodan_api_key !== undefined ? { input: s.shodan_api_key } : {}),
  });
  next = setSlice(next, "globalProxy", s.global_proxy ?? "");
  next = setSlice(
    next,
    "globalProxySet",
    s.global_proxy_set !== undefined ? !!s.global_proxy_set : Boolean(s.global_proxy?.trim()),
  );
  const incomingEntry = s.global_proxy_pool_entry ?? null;
  let nextPoolEntry = null;
  if (incomingEntry) {
    if (
      next.globalProxyPoolEntry &&
      next.globalProxyPoolEntry.id === incomingEntry.id &&
      next.globalProxyPoolEntry.label === incomingEntry.label
    ) {
      nextPoolEntry = next.globalProxyPoolEntry;
    } else {
      nextPoolEntry = { id: incomingEntry.id, label: incomingEntry.label };
    }
  }
  next = setSlice(next, "globalProxyPoolEntry", nextPoolEntry);
  next = setSlice(next, "privateEgressProxy", s.private_egress_proxy ?? "");
  next = setSlice(
    next,
    "privateEgressProxySet",
    s.private_egress_proxy_set !== undefined ? !!s.private_egress_proxy_set : Boolean(s.private_egress_proxy?.trim()),
  );
  const rotMode: ProxyPoolRotateMode =
    s.proxy_pool_rotate_mode === "interval" ||
    s.proxy_pool_rotate_mode === "per_request" ||
    s.proxy_pool_rotate_mode === "sticky"
      ? s.proxy_pool_rotate_mode
      : "off";
  next = setSlice(
    next,
    "proxyRotation",
    mergePatch(next.proxyRotation, {
      mode: rotMode,
      intervalSec: String(s.proxy_pool_rotate_interval_sec ?? 300),
      skipUnhealthy: s.proxy_pool_skip_unhealthy !== false,
    }),
  );
  const isoStatus: ProxyIsolationStatus =
    s.proxy_isolation_status === "healthy" ||
    s.proxy_isolation_status === "unverified" ||
    s.proxy_isolation_status === "unavailable"
      ? s.proxy_isolation_status
      : "direct";
  next = setSlice(next, "proxyIsolationStatus", isoStatus);
  next = setSlice(next, "proxyIsolationError", s.proxy_isolation_error ?? "");
  next = setSlice(next, "outputLanguage", normalizeOutputLanguage(s.output_language));
  next = setSlice(next, "reportLanguage", normalizeReportLanguage(s.report_language));
  return setSlice(
    next,
    "runtime",
    mergePatch(next.runtime, {
      pythonInterpreter: s.python_interpreter ?? "",
      dispatchAvailable: isDispatchSnapshot(s),
      workers: String(s.workers ?? 3),
      workerScaleMode: s.worker_scale_mode === "fixed" ? "fixed" : "auto",
      workerAutoMin: String(s.worker_auto_min ?? 1),
      workerAutoMax: String(s.worker_auto_max ?? 8),
      workerAutoCpuHigh: String(s.worker_auto_cpu_high ?? 80),
      workerAutoMemHigh: String(s.worker_auto_mem_high ?? 85),
    }),
  );
}

export function systemSettingsPageReducer(
  state: SystemSettingsPageState,
  action: SystemSettingsPageAction,
): SystemSettingsPageState {
  if (isRequestAction<SettingsRequest>(action)) {
    return setSlice(state, "requests", requestReducer(state.requests, action));
  }
  switch (action.type) {
    case "settingsLoaded":
      return applySettings(state, action.settings);
    case "loadFinished":
      return setSlice(state, "loaded", true);
    case "switchChanged":
      return setSlice(state, "switches", mergePatch(state.switches, { [action.key]: action.value }));
    case "webSearchChanged":
      return setSlice(state, "webSearch", mergePatch(state.webSearch, action.patch));
    case "shodanChanged":
      return setSlice(state, "shodan", mergePatch(state.shodan, action.patch));
    case "apiKeyInputChanged":
      return setApiKey(state, action.provider, { input: action.input });
    case "apiKeySaved":
      return applySettings(state, action.settings);
    case "globalProxyChanged":
      return setSlice(state, "globalProxy", action.value);
    case "privateEgressProxyChanged":
      return setSlice(state, "privateEgressProxy", action.value);
    case "proxyRotationChanged":
      return setSlice(state, "proxyRotation", mergePatch(state.proxyRotation, action.patch));
    case "runtimeChanged":
      return setSlice(state, "runtime", mergePatch(state.runtime, action.patch));
    case "languageChanged": {
      let next = state;
      if (action.patch.outputLanguage !== undefined) {
        next = setSlice(next, "outputLanguage", action.patch.outputLanguage);
      }
      if (action.patch.reportLanguage !== undefined) {
        next = setSlice(next, "reportLanguage", action.patch.reportLanguage);
      }
      return next;
    }
  }
}
