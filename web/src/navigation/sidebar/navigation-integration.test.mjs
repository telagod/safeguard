import { hitHref, searchPath } from "./links.ts";
import assert from "node:assert/strict";
import test from "node:test";

process.env.NEXT_PUBLIC_MOCK = "1";
globalThis.window = {
  localStorage: { getItem: () => null },
  navigator: { languages: ["en"], language: "en" },
};

const { api, http } = await import("../../lib/api.ts");
const { auditItems, primaryItems, settingsItems, sidebarItems } = await import("./sidebar-items.ts");

test("all original destinations remain available once in the palette", () => {
  assert.deepEqual(
    primaryItems.map(({ id }) => id),
    ["dashboard", "tasks", "findings", "assets", "approvals", "chat"],
  );
  assert.equal(auditItems[0].url, "/function/traffic");
  assert.equal(settingsItems[0].url, "/system/settings");
  assert.equal(sidebarItems.length, 25);
  assert.deepEqual(
    new Set(sidebarItems.map(({ url }) => url)),
    new Set([
      "/dashboard",
      "/chat",
      "/function/tasks",
      "/function/findings",
      "/function/briefings",
      "/function/assets",
      "/function/sync",
      "/function/workspace",
      "/function/operations",
      "/function/traffic",
      "/function/browser",
      "/function/commands",
      "/function/llm-records",
      "/system/llm",
      "/system/agents",
      "/system/skills",
      "/system/tools",
      "/system/mcp",
      "/system/intercept",
      "/system/intercept/assets",
      "/system/intercept/approvals",
      "/system/notify",
      "/system/chat-bridge",
      "/system/logs",
      "/system/settings",
    ]),
  );
});

test("mock searches resolve to real records, including scoped pagination and asset links", async () => {
  const [{ items }, { items: findings }, { tasks }] = await Promise.all([
    http(searchPath("acme", 1)),
    http(searchPath("injection", 1)),
    api.tasks(1),
  ]);
  assert.ok(items.length <= 12);
  assert.ok(items.filter((item) => item.kind === "asset").length <= 4);
  for (const item of [...items, ...findings]) {
    assert.ok(hitHref(item));
    for (const key of Object.keys(item)) assert.ok(["id", "label", "kind", "asset_type"].includes(key));
  }
  const task = items.find((hit) => hit.kind === "task" && hit.id === "t-acme-web");
  assert.ok(task && tasks.some((item) => item.id === task.id));
  const page = await api.findingsPage({ task: task.id, company: "1", page: 1, pageSize: 5 });
  assert.ok(page.total > 0 && page.items.every((item) => item.task_id === task.id));
  assert.ok(findings.some((hit) => hit.kind === "finding" && hit.id === "f-1"));

  const asset = items.find((hit) => hit.kind === "asset");
  assert.ok(asset);
  const exact = await api.searchAssets(`asset_id=${asset.id}`, asset.asset_type, 1, 0, 1);
  assert.deepEqual(
    exact.assets.map((item) => String(item.id)),
    [asset.id],
  );
  const other = 999999;
  const [results, missing, empty, stats] = await Promise.all([
    http(searchPath("acme", other)),
    api.searchAssets(`asset_id=${asset.id}`, asset.asset_type, 1, 0, other),
    api.findingsPage({ company: String(other), page: 1, pageSize: 10 }),
    api.findingStats(String(other)),
  ]);
  assert.deepEqual(results.items, []);
  assert.deepEqual(missing.assets, []);
  assert.equal(empty.total, 0);
  assert.equal(stats.total, 0);
  const counts = await api.assetCounts("", undefined, 1);
  assert.ok(counts[asset.asset_type] > 0);
  assert.deepEqual(await api.assetCounts("", undefined, other), {});
  assert.equal((await api.assetCategories(other)).total_all, 0);
});

test("workbench reads keep the active company and omit task configuration and finding evidence", async () => {
  for (const company of [undefined, "1", "999999"]) {
    const [preview, full, recent, page] = await Promise.all([
      api.taskPreview(company),
      api.tasks(company ? Number(company) : null),
      api.findingPreview(company),
      api.findingsPage({ company, page: 1, pageSize: 8, sort: "time" }),
    ]);
    assert.deepEqual(
      preview.tasks.map((task) => task.id),
      full.tasks.map((task) => task.id),
    );
    assert.deepEqual(
      recent.items.map((row) => row.finding_id),
      page.items.map((row) => row.finding_id),
    );
    assert.ok(preview.tasks.every((row) => !("goal" in row) && !("llm_profile_ids" in row)));
    assert.ok(recent.items.every((row) => !("evidence" in row) && !("counterevidence" in row) && !("report" in row)));
  }
});

test("mock sidebar and task summaries agree without including the approval body", async () => {
  const [pending, summary, other] = await Promise.all([
    api.interceptPending(),
    api.interceptTaskPendingSummary("t-acme-web"),
    api.interceptTaskPendingSummary("t-acme-api"),
  ]);
  const rows = pending.filter((row) => row.task_id === "t-acme-web");
  assert.ok(rows.length);
  assert.deepEqual(await api.interceptPending(undefined, "t-acme-web"), rows);
  assert.deepEqual(await api.interceptPending(undefined, "t-acme-api"), []);
  await assert.rejects(api.interceptPending(undefined, ""));
  assert.equal(summary.total, rows.length);
  assert.equal(
    summary.agents.reduce((total, agent) => total + agent.count, 0),
    rows.length,
  );
  assert.ok(summary.agents.every((agent) => Object.keys(agent).sort().join() === "agent_name,count"));
  assert.deepEqual(other, { total: 0, agents: [] });
  const focused = await api.interceptGetOne(rows[0].id);
  assert.equal(focused.id, rows[0].id);
});

test("the navigation badge never receives a request body, and the workbench has a capped queue", async () => {
  const count = await http("/intercept/pending-summary");
  const preview = await api.pendingOverview(true);
  const rows = await api.interceptPending();
  assert.deepEqual(count, { total: rows.length });
  assert.equal(preview.total, rows.length);
  assert.deepEqual(
    preview.pending.map((row) => row.id),
    rows.slice(0, 3).map((row) => row.id),
  );
  for (const row of preview.pending) {
    assert.equal(row.status, "pending");
    for (const key of ["tool_input", "reason", "review_revision", "targets", "audit"]) {
      assert.ok(!(key in row), key);
    }
  }
});
