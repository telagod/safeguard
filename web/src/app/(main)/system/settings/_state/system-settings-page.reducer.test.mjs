import { initialSystemSettingsPageState, systemSettingsPageReducer } from "./system-settings-page.reducer.ts";
import assert from "node:assert/strict";
import test from "node:test";

const reduce = (actions, state = initialSystemSettingsPageState) => actions.reduce(systemSettingsPageReducer, state);

const settings = {
  traffic_capture: true,
  agent_traffic_binding: false,
  web_search_enabled: true,
  web_search_backend: "tavily",
  brave_key_set: false,
  tavily_key_set: true,
  keenable_key_set: false,
  web_search_proxy: "http://proxy:8080",
  global_proxy: "",
  workers: 5,
  constraints_inject_planner: false,
};

test("settingsLoaded keeps typed keys and returns the same state when nothing changed", () => {
  const typed = reduce([
    { type: "settingsLoaded", settings },
    { type: "apiKeyInputChanged", provider: "brave", input: "secret" },
  ]);
  const again = systemSettingsPageReducer(typed, { type: "settingsLoaded", settings });
  assert.equal(again, typed);
  assert.equal(again.apiKeys.brave.input, "secret");
});

test("apiKeySaved applies settings and keeps the echoed plaintext key", () => {
  const s = reduce([
    { type: "apiKeyInputChanged", provider: "brave", input: "b" },
    { type: "apiKeyInputChanged", provider: "keenable", input: "k" },
    {
      type: "apiKeySaved",
      provider: "brave",
      settings: { ...settings, brave_key_set: true, brave_search_api_key: "b" },
    },
  ]);
  assert.deepEqual(s.apiKeys.brave, { set: true, input: "b" });
  assert.equal(s.apiKeys.keenable.input, "k");
  assert.equal(s.switches.trafficCapture, true);
});

test("settingsLoaded populates worker autoscaler fields with auto defaults and overrides", () => {
  const defaulted = reduce([{ type: "settingsLoaded", settings }]);
  assert.equal(defaulted.runtime.workerScaleMode, "auto");
  assert.equal(defaulted.runtime.workerAutoMin, "1");
  assert.equal(defaulted.runtime.workerAutoMax, "8");
  assert.equal(defaulted.runtime.workerAutoCpuHigh, "80");
  assert.equal(defaulted.runtime.workerAutoMemHigh, "85");

  const custom = reduce([
    {
      type: "settingsLoaded",
      settings: {
        ...settings,
        worker_scale_mode: "fixed",
        worker_auto_min: 2,
        worker_auto_max: 12,
        worker_auto_cpu_high: 75,
        worker_auto_mem_high: 82,
      },
    },
  ]);
  assert.equal(custom.runtime.workerScaleMode, "fixed");
  assert.equal(custom.runtime.workerAutoMin, "2");
  assert.equal(custom.runtime.workerAutoMax, "12");
  assert.equal(custom.runtime.workerAutoCpuHigh, "75");
  assert.equal(custom.runtime.workerAutoMemHigh, "82");
});

test("settingsLoaded populates proxy pool entry and rotation config with identity stability", () => {
  const withPool = reduce([
    {
      type: "settingsLoaded",
      settings: {
        ...settings,
        global_proxy: "__masked__",
        global_proxy_set: true,
        global_proxy_pool_entry: { id: 7, label: "NL - isp" },
        proxy_pool_rotate_mode: "per_request",
        proxy_pool_rotate_interval_sec: 180,
        proxy_pool_skip_unhealthy: false,
        proxy_isolation_status: "unavailable",
        proxy_isolation_error: "proxy authentication failed",
      },
    },
  ]);
  assert.equal(withPool.globalProxySet, true);
  assert.deepEqual(withPool.globalProxyPoolEntry, { id: 7, label: "NL - isp" });
  assert.deepEqual(withPool.proxyRotation, {
    mode: "per_request",
    intervalSec: "180",
    skipUnhealthy: false,
  });

  const again = systemSettingsPageReducer(withPool, {
    type: "settingsLoaded",
    settings: {
      ...settings,
      global_proxy: "__masked__",
      global_proxy_set: true,
      global_proxy_pool_entry: { id: 7, label: "NL - isp" },
      proxy_pool_rotate_mode: "per_request",
      proxy_pool_rotate_interval_sec: 180,
      proxy_pool_skip_unhealthy: false,
      proxy_isolation_status: "unavailable",
      proxy_isolation_error: "proxy authentication failed",
    },
  });
  assert.equal(again, withPool);
  assert.equal(withPool.proxyIsolationStatus, "unavailable");
  assert.equal(withPool.proxyIsolationError, "proxy authentication failed");

  const updatedRot = systemSettingsPageReducer(withPool, {
    type: "proxyRotationChanged",
    patch: { mode: "interval", intervalSec: "600" },
  });
  assert.equal(updatedRot.proxyRotation.mode, "interval");
  assert.equal(updatedRot.proxyRotation.intervalSec, "600");
});

test("settingsLoaded and actions handle Shodan settings and API key cleanly", () => {
  const loaded = reduce([
    {
      type: "settingsLoaded",
      settings: {
        ...settings,
        shodan_enabled: true,
        shodan_key_set: true,
        shodan_api_key: "old-key",
        shodan_proxy: "socks5://u:p@h:1080",
        shodan_proxy_set: true,
      },
    },
    { type: "apiKeyInputChanged", provider: "shodan", input: "shodan-secret" },
  ]);
  assert.deepEqual(loaded.shodan, { enabled: true, proxy: "socks5://u:p@h:1080", proxySet: true });
  assert.deepEqual(loaded.apiKeys.shodan, { set: true, input: "shodan-secret" });

  const saved = systemSettingsPageReducer(loaded, {
    type: "apiKeySaved",
    provider: "shodan",
    settings: {
      ...settings,
      shodan_enabled: true,
      shodan_key_set: true,
      shodan_api_key: "shodan-secret",
      shodan_proxy: "socks5://u:p@h:1080",
      shodan_proxy_set: true,
    },
  });
  assert.deepEqual(saved.apiKeys.shodan, { set: true, input: "shodan-secret" });

  const patched = systemSettingsPageReducer(saved, {
    type: "shodanChanged",
    patch: { enabled: false, proxy: "" },
  });
  assert.equal(patched.shodan.enabled, false);
  assert.equal(patched.shodan.proxy, "");
});

test("settingsLoaded and languageChanged manage output and report languages with identity stability", () => {
  const defaulted = reduce([{ type: "settingsLoaded", settings }]);
  assert.equal(defaulted.outputLanguage, "en");
  assert.equal(defaulted.reportLanguage, "follow");

  const loaded = reduce([
    { type: "settingsLoaded", settings: { ...settings, output_language: "zh-CN", report_language: "ja" } },
  ]);
  assert.equal(loaded.outputLanguage, "zh-CN");
  assert.equal(loaded.reportLanguage, "ja");

  const again = systemSettingsPageReducer(loaded, {
    type: "settingsLoaded",
    settings: { ...settings, output_language: "zh-CN", report_language: "ja" },
  });
  assert.equal(again, loaded);

  const changed = systemSettingsPageReducer(loaded, {
    type: "languageChanged",
    patch: { outputLanguage: "fr", reportLanguage: "follow" },
  });
  assert.equal(changed.outputLanguage, "fr");
  assert.equal(changed.reportLanguage, "follow");
});
