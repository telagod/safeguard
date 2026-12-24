import assert from "node:assert/strict";
import test from "node:test";

process.env.NEXT_PUBLIC_MOCK = "1";
globalThis.window = {
  localStorage: { getItem: () => null },
  navigator: { languages: ["en"], language: "en" },
};

const { api, http, ApiError } = await import("../api.ts");

test("mock notification page reads a complete revision, and cannot overwrite a changed one", async () => {
  const settings = await api.notifyMeta();
  assert.ok(settings.settings_revision);
  assert.equal(settings.summary_max_runes, 120);
  assert.equal(settings.assets_max_shown, 3);
  await api.setSettings({ notify_revision: settings.settings_revision, notify_summary_max_runes: 7 });
  const current = await api.notifyMeta();
  assert.equal(current.summary_max_runes, 7);
  assert.notEqual(current.settings_revision, settings.settings_revision);
  await assert.rejects(
    api.setSettings({ notify_revision: settings.settings_revision, notify_summary_max_runes: 0 }),
    (e) => e instanceof ApiError && e.status === 412,
  );
  assert.equal((await api.notifyMeta()).summary_max_runes, 7);
});

test("mock trigger policy requires a matching version and preserves confirmed values", async () => {
  const list = await http("/agents");
  const agent = list.agents.find((a) => a.role === "custom");
  const prior = await api.agentTriggerPolicy(agent.key);
  assert.equal(prior.id, agent.id);
  const draft = { trigger_run_mode: "serial", trigger_merge_mode: "none", trigger_max_parallel: 2 };
  const now = await api.saveAgentTriggerPolicy(agent.key, prior.revision, draft);
  assert.notEqual(now.revision, prior.revision);
  await assert.rejects(
    api.saveAgentTriggerPolicy(agent.key, prior.revision, draft),
    (e) => e instanceof ApiError && e.status === 412,
  );
  await assert.rejects(
    http(`/agents/${agent.key}/config`, { method: "PUT", body: JSON.stringify(draft) }),
    (e) => e.status === 428,
  );
  assert.deepEqual(await api.agentTriggerPolicy(agent.key), now);
});

test("mock task and worker forms share a revision and disclose only dispatch fields", async () => {
  const prior = await api.dispatchSettings();
  assert.equal(Object.keys(prior).length, 9);
  assert.match(prior.dispatch_revision, /^[a-f0-9]{64}$/);
  assert(!("notify_public_base_url" in prior));
  await api.setSettings({
    task_concurrency_enabled: true,
    task_concurrency_limit: 11,
    dispatch_revision: prior.dispatch_revision,
  });
  const current = await api.dispatchSettings();
  await assert.rejects(
    api.setSettings({ workers: 2, dispatch_revision: prior.dispatch_revision }),
    (e) => e.status === 412,
  );
  await assert.rejects(
    api.setSettings({ workers: 129, dispatch_revision: current.dispatch_revision }),
    (e) => e.status === 400,
  );
  await api.setSettings({ task_concurrency_enabled: false, dispatch_revision: current.dispatch_revision });
  const disabled = await api.dispatchSettings();
  assert.equal(disabled.task_concurrency_enabled, false);
  assert.equal(disabled.task_concurrency_limit, 11);
  assert.equal(disabled.workers, prior.workers);
});

test("mock repair cannot override already valid settings", async () => {
  const saved = await api.dispatchSettings();
  await assert.rejects(api.inspectDispatch(), (e) => e.status === 409);
  await assert.rejects(api.repairDispatch("f".repeat(64), { workers: 4 }), (e) => e.status === 412);
  assert.deepEqual(await api.dispatchSettings(), saved);
});

test("mock settings handle missing, malformed and non-object request bodies", async () => {
  const { mockHandle } = await import("./handler.ts");
  const defaults = { enabled: false, server: "", domain: "", token: "", token_set: false };
  for (const body of [undefined, "not JSON", "null", "[]", "1", "false", '"text"']) {
    assert.deepEqual(await mockHandle("PUT", "/settings/dnslog", body), defaults);
  }
  const fixture = JSON.stringify({ enabled: true, server: "test.invalid", domain: "test.invalid", token: "fixture" });
  assert.deepEqual(await mockHandle("PUT", "/settings/dnslog", fixture), {
    enabled: true,
    server: "test.invalid",
    domain: "test.invalid",
    token: "fixture",
    token_set: true,
  });
});
