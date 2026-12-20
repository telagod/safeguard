import { selectedMentions } from "@/lib/chat-mentions";

import { activeLink, hitHref, isAssetID, isSearchShortcut, mentionHref, searchPath } from "./links.ts";
import assert from "node:assert/strict";
import test from "node:test";

test("the sidebar selects the deepest complete route, including static export detail links", () => {
  const items = [
    { url: "/function/tasks" },
    { url: "/system/intercept" },
    { url: "/system/intercept/approvals" },
    { url: "/system/intercept/assets" },
    { url: "/system/agents" },
    { url: "/系统" },
  ];
  assert.equal(activeLink(items, "/function/tasks/detail/"), items[0]);
  assert.equal(activeLink(items, "/system/intercept/approvals/"), items[2]);
  assert.equal(activeLink(items, "/system/intercept/assets"), items[3]);
  assert.equal(activeLink(items, "/system/agents/detail"), items[4]);
  assert.equal(activeLink(items, "/function/tasks-archived"), undefined);
  assert.equal(activeLink(items, encodeURI("/系统/")), items[5]);
  assert.equal(activeLink(items, "/%zz"), undefined);
});

test("short input stays local, and a bad company never broadens a search", () => {
  for (const q of ["", " ", " a ", "🧭", "a".repeat(81)]) assert.equal(searchPath(q, 1), null);
  assert.equal(searchPath("  任务 ", null), "/navigation/search?q=%E4%BB%BB%E5%8A%A1");
  assert.equal(searchPath("#7", 12), "/navigation/search?q=%237&company=12");
  assert.equal(searchPath("a&company=5", 12), "/navigation/search?q=a%26company%3D5&company=12");
  for (const company of [0, -3, NaN, 2.5, Number.MAX_SAFE_INTEGER + 1, "1"]) {
    assert.equal(searchPath("ok", company), null);
  }
});

test("results only link to known pages and asset types, even with malformed server metadata", () => {
  assert.equal(hitHref({ kind: "task", id: "18" }), "/function/tasks/detail?id=18");
  assert.equal(hitHref({ kind: "finding", id: "f-1" }), "/function/findings/detail?id=f-1");
  const asset = { kind: "asset", id: "5", asset_type: "endpoint" };
  assert.equal(hitHref(asset), "/function/assets?tab=endpoint&asset_id=5");
  for (const asset_type of ["company", "", "endpoint&tab=ip", undefined]) {
    assert.equal(hitHref({ ...asset, asset_type }), null);
  }
  for (const id of ["001", "-1", "1.2", "0", "1 OR asset_id=2", "9999999999999999999999"]) {
    assert.equal(isAssetID(id), false);
    assert.equal(hitHref({ ...asset, id }), null);
  }
  assert.equal(hitHref({ kind: "finding", id: "1&from_task=2" }), null);
  assert.equal(hitHref({ kind: "url", id: "1", url: "https://example.invalid" }), null);
});

test("both shortcuts work without hijacking composition, modified chords or consumed browser events", () => {
  const key = { key: "k", ctrlKey: true, metaKey: false };
  assert.equal(isSearchShortcut(key), true);
  assert.equal(isSearchShortcut({ ...key, key: "J", metaKey: true, ctrlKey: false }), true);
  for (const event of [
    { key: "b" },
    { key: "Enter" },
    { ctrlKey: false },
    { metaKey: true },
    { shiftKey: true },
    { altKey: true },
    { isComposing: true },
    { repeat: true },
    { defaultPrevented: true },
  ]) {
    assert.equal(isSearchShortcut({ ...key, ...event }), false);
  }
});

test("chat links depend only on the typed id and never turn an untrusted label into a destination", () => {
  const text =
    "see @[finding#12 https://example.invalid/other] and @[domain#2 target] @[company#5 team] @[IP#4 example]";
  const mentions = selectedMentions(text);
  assert.deepEqual(mentions.map(mentionHref), [
    "/function/findings/detail?id=12",
    "/function/assets?tab=root_domain&asset_id=2",
    "/function/assets?tab=company&company_ref=5",
    "/function/assets?tab=ip&asset_id=4",
  ]);
  for (const id of ["0", "01", "javascript:alert()", "-1", "1&redirect=outside", "99999999999999999999"]) {
    assert.equal(mentionHref({ kind: "finding", id }), null);
  }
  assert.equal(mentionHref({ kind: "asset", id: "21" }), null);
});
