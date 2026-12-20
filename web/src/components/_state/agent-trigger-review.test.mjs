import { agentTriggersTabReducer, createAgentTriggersTabState, reviewedTrigger } from "./agent-triggers-tab.reducer.ts";
import assert from "node:assert/strict";
import test from "node:test";

const trigger = {
  id: 12,
  subscription_revision: 7,
  enabled: false,
  interval_sec: 0,
  on_finding: true,
  finding_message: "original",
  on_tool_call: true,
  tool_names: null,
};
const start = (row = trigger) =>
  agentTriggersTabReducer(createAgentTriggersTabState(), { type: "editStarted", trigger: row });
const change = (state, text) =>
  agentTriggersTabReducer(state, { type: "formFieldChanged", patch: { findingMsg: text } });
const snapshot = (...triggers) => ({ refreshing: false, value: { triggers } });

test("the draft retains the exact reviewed trigger version through field, tool and policy changes", () => {
  const initial = start();
  const edited = [
    { type: "toolNameToggled", key: "sample" },
    { type: "behaviorSynced", policy: { trigger_run_mode: "parallel" } },
    { type: "request/started", key: "save" },
    { type: "request/finished", key: "save" },
  ].reduce(agentTriggersTabReducer, change(initial, "operator draft"));
  assert.equal(edited.editor.revision, 7);
  assert.equal(edited.editor.editingId, 12);
  assert.equal(edited.editor.form.findingMsg, "operator draft");
  assert.deepEqual(edited.editor.form.toolNames, ["sample"]);
  assert.deepEqual(initial.editor.form.toolNames, []);
  const current = reviewedTrigger(edited.editor, snapshot({ ...trigger, id: 8 }, trigger));
  assert.equal(current, trigger);
  assert.equal(current.enabled, false);

  const next = { ...trigger, subscription_revision: 8, finding_message: "other edit" };
  for (const history of [
    { refreshing: true },
    { ...snapshot(trigger), refreshing: true },
    { ...snapshot(trigger), error: new Error("stale") },
    snapshot(),
    snapshot({ ...trigger, id: 8 }),
    snapshot(next),
  ]) {
    assert.equal(reviewedTrigger(edited.editor, history), undefined);
  }
  assert.equal(edited.editor.revision, 7);
  assert.equal(edited.editor.form.findingMsg, "operator draft");
  const reopened = agentTriggersTabReducer(edited, { type: "editStarted", trigger: next });
  assert.equal(reviewedTrigger(reopened.editor, snapshot(next)), next);
  assert.equal(reopened.editor.form.findingMsg, "other edit");
});

test("equal but missing, non-integral, or rounded versions cannot authorize edits", () => {
  for (const revision of [undefined, null, 0, -1, 0.5, "7", Number.MAX_SAFE_INTEGER + 1]) {
    const invalid = { ...trigger, subscription_revision: revision };
    assert.equal(reviewedTrigger(start(invalid).editor, snapshot(invalid)), undefined);
  }
});

test("a late save or delete resets only its own unchanged draft", () => {
  const sent = change(start(), "first submission");
  const done = { type: "formReset", submitted: sent.editor };
  for (const active of [
    change(sent, "new text"),
    agentTriggersTabReducer(sent, { type: "editStarted", trigger: { ...trigger, id: 99 } }),
    agentTriggersTabReducer(sent, { type: "editStarted", trigger }),
  ]) {
    assert.equal(agentTriggersTabReducer(active, done), active);
  }
  const cleared = agentTriggersTabReducer(sent, done);
  assert.equal(cleared.editor.editingId, null);
  assert.equal(cleared.editor.revision, undefined);
  assert.equal(cleared.editor.form.findingMsg, "");

  const pendingCreate = change(createAgentTriggersTabState(), "create");
  const nextCreate = change(pendingCreate, "begin next");
  assert.equal(agentTriggersTabReducer(nextCreate, { type: "formReset", submitted: pendingCreate.editor }), nextCreate);
});
