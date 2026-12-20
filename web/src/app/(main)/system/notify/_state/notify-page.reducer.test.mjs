import { initNotifyPageState, notifyPageReducer, validDecimal, validGlobalLimits } from "./notify-page.reducer.ts";
import assert from "node:assert/strict";
import test from "node:test";

const form = (kind) => ({
  name: "",
  kind,
  mode: "realtime",
  enabled: true,
  ratePerMin: "",
  config: {},
  minSeverity: "",
  includeText: "",
  excludeText: "",
  taskIDsText: "",
  assetIDsText: "",
  onStatusChange: false,
});
const initial = initNotifyPageState(form("dingtalk"));
const reduce = (actions, state = initial) => actions.reduce(notifyPageReducer, state);

const meta = {
  enabled: false,
  public_base_url: "https://x",
  digest_interval_min: "15",
  summary_max_runes: 120,
  assets_max_shown: 3,
  settings_revision: "a",
  kinds: [],
  stats: {},
};

test("meta loads all notification fields from one revision", () => {
  const s = reduce([
    { type: "globalsChanged", patch: { baseURL: "typed", summaryMax: "9" } },
    { type: "metaLoaded", meta },
  ]);
  assert.equal(s.meta, meta);
  assert.deepEqual(s.globals, { baseURL: "https://x", digestMin: "15", summaryMax: "120", assetsMax: "3" });
});

test("push toggle updates meta only once it is loaded", () => {
  assert.equal(notifyPageReducer(initial, { type: "pushToggled", enabled: true }), initial);
  const s = reduce([
    { type: "metaLoaded", meta },
    { type: "pushToggled", enabled: true },
  ]);
  assert.equal(s.meta.enabled, true);
});

test("config fields merge into the form config", () => {
  const s = reduce([
    { type: "formConfigChanged", key: "a", value: 1 },
    { type: "formConfigChanged", key: "b", value: true },
  ]);
  assert.deepEqual(s.editor.form.config, { a: 1, b: true });
});

test("notification edits remain bound to the reviewed version until explicitly discarded", () => {
  const draft = reduce([
    { type: "metaLoaded", meta },
    { type: "globalsChanged", patch: { summaryMax: "30" } },
  ]);
  const same = reduce([{ type: "metaLoaded", meta: { ...meta, stats: { pending: 2 } } }], draft);
  assert.equal(same.globals.summaryMax, "30");
  const changed = reduce(
    [{ type: "metaLoaded", meta: { ...meta, summary_max_runes: 8, settings_revision: "b" } }],
    same,
  );
  assert.equal(changed.draftRevision, "a");
  assert.equal(changed.meta.settings_revision, "b");
  assert.equal(changed.globals.summaryMax, "30");
  const reset = reduce([{ type: "resetGlobals" }], changed);
  assert.equal(reset.draftRevision, undefined);
  assert.equal(reset.globals.summaryMax, "8");
  const saved = reduce(
    [{ type: "metaLoaded", meta: { ...meta, summary_max_runes: 30, settings_revision: "b" }, accepted: "save" }],
    draft,
  );
  assert.equal(saved.draftRevision, undefined);
  assert.equal(saved.globals.summaryMax, "30");
});

test("an acknowledged master switch may only advance a draft if the edited values still match", () => {
  const draft = reduce([
    { type: "metaLoaded", meta },
    { type: "globalsChanged", patch: { digestMin: "55" } },
  ]);
  const toggled = reduce(
    [{ type: "metaLoaded", meta: { ...meta, enabled: true, settings_revision: "b" }, accepted: "toggle" }],
    draft,
  );
  assert.equal(toggled.draftRevision, "b");
  assert.equal(toggled.globals.digestMin, "55");
  const conflict = reduce(
    [{ type: "metaLoaded", meta: { ...meta, summary_max_runes: 20, settings_revision: "c" }, accepted: "toggle" }],
    toggled,
  );
  assert.equal(conflict.draftRevision, "b");
  assert.equal(conflict.globals.summaryMax, "120");
});

test("stale channel response blocks save and test even when the following read fails", () => {
  const ch = { id: 1, updated_at: "one", config: {}, filter: {}, name: "Stored" };
  const stale = reduce([
    { type: "editChannelOpened", channel: ch },
    { type: "formFieldChanged", patch: { name: "draft" } },
    { type: "invalidateChannel", channel: ch },
  ]);
  assert.equal(stale.editor.invalidated, true);
  assert.equal(stale.editor.form.name, "draft");
  const opened = reduce(
    [
      { type: "editChannelOpened", channel: { ...ch, updated_at: "two" } },
      { type: "invalidateChannel", channel: ch },
    ],
    stale,
  );
  assert.equal(opened.editor.invalidated, undefined);
  assert.equal(opened.editor.form.name, "Stored");
});

test("notification fields reject implicit zero, decimals and overflow, with literal zero only where allowed", () => {
  for (const s of ["", " ", "-1", "1.0", "0x10", "1e2", "+1", "1 ", "2147483648"])
    assert.equal(validDecimal(s, 0, 2147483647), false);
  for (const s of ["0", "10", "2147483647"]) assert.equal(validDecimal(s, 0, 2147483647), true);
  for (const fields of [
    { digestMin: "1440", summaryMax: "4000", assetsMax: "50" },
    { digestMin: "1", summaryMax: "0", assetsMax: "0" },
  ]) {
    assert(Object.values(validGlobalLimits(fields)).every(Boolean));
  }
  for (const fields of [
    { digestMin: "0", summaryMax: "4001", assetsMax: "51" },
    { digestMin: "1441", summaryMax: "", assetsMax: "-1" },
  ]) {
    assert(Object.values(validGlobalLimits(fields)).every((v) => !v));
  }
});
