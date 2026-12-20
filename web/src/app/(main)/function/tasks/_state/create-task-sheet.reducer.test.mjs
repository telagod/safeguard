import {
  createTaskSheetReducer,
  inferCredentialDomainHint,
  initialCreateTaskSheetState,
  mergeRawCredentials,
} from "./create-task-sheet.reducer.ts";
import assert from "node:assert/strict";
import test from "node:test";

const reduce = (actions, state = initialCreateTaskSheetState) => actions.reduce(createTaskSheetReducer, state);

test("mergeRawCredentials parses user:pass, host-prefixed, headers, cookies, and bare tokens", () => {
  const raw = [
    "# comment should be skipped",
    "",
    "admin:Pass123!",
    "https://api.example.com/v1 bob:S3cr3t",
    "staging.example.com | alice:Wonder",
    "Authorization: Bearer tok_abc",
    "Cookie: session=xyz",
    "sk-live-998877",
    "sk-live-second",
  ].join("\n");

  const structured = [{ domain: "app.example.com", username: "admin", password: "OverridePassword", note: "pinned" }];
  const merged = mergeRawCredentials(raw, structured, "app.example.com");

  assert.deepEqual(merged, [
    { domain: "app.example.com", username: "admin", password: "OverridePassword", note: "pinned" },
    { domain: "api.example.com", username: "bob", password: "S3cr3t", note: "quick paste" },
    { domain: "staging.example.com", username: "alice", password: "Wonder", note: "quick paste" },
    { domain: "app.example.com", username: "Authorization", password: "Bearer tok_abc", note: "quick paste (header)" },
    { domain: "app.example.com", username: "Cookie", password: "session=xyz", note: "quick paste (header)" },
    { domain: "app.example.com", username: "token", password: "sk-live-998877", note: "quick paste (token)" },
    { domain: "app.example.com", username: "token#2", password: "sk-live-second", note: "quick paste (token)" },
  ]);
});

test("mergeRawCredentials uses '*' fallback domain when none given", () => {
  const merged = mergeRawCredentials("demo:1234", []);
  assert.deepEqual(merged, [{ domain: "*", username: "demo", password: "1234", note: "quick paste" }]);
});

test("inferCredentialDomainHint extracts first HTTP hostname", () => {
  assert.equal(inferCredentialDomainHint("Check target https://Portal.Acme.test:8443/login"), "portal.acme.test");
  assert.equal(inferCredentialDomainHint("plain goal without url"), "");
});

test("createTaskSheetReducer resets rawCredentials on taskCreated", () => {
  const s1 = createTaskSheetReducer(initialCreateTaskSheetState, {
    type: "formFieldChanged",
    patch: { rawCredentials: "user:pass" },
  });
  assert.equal(s1.form.rawCredentials, "user:pass");
  const s2 = createTaskSheetReducer(s1, { type: "taskCreated" });
  assert.equal(s2.form.rawCredentials, "");
});

test("defaults to goal mode with web_api profile and coverage enabled", () => {
  assert.equal(initialCreateTaskSheetState.form.taskMode, "goal");
  assert.equal(initialCreateTaskSheetState.form.coverageProfile, "web_api");
  assert.equal(initialCreateTaskSheetState.form.coverageEnabled, true);
});

test("switching to coverage mode forces coverageEnabled on; disabling coverage resets mode to goal", () => {
  const s1 = reduce([
    { type: "formFieldChanged", patch: { coverageEnabled: false } },
    { type: "formFieldChanged", patch: { taskMode: "coverage", coverageProfile: "auth_access" } },
  ]);
  assert.equal(s1.form.taskMode, "coverage");
  assert.equal(s1.form.coverageEnabled, true);
  assert.equal(s1.form.coverageProfile, "auth_access");

  const s2 = reduce([{ type: "formFieldChanged", patch: { coverageEnabled: false } }], s1);
  assert.equal(s2.form.coverageEnabled, false);
  assert.equal(s2.form.taskMode, "goal");
});

test("taskCreated resets taskMode and coverageProfile to defaults", () => {
  const s = reduce([
    { type: "openChanged", open: true },
    { type: "formFieldChanged", patch: { taskMode: "coverage", coverageProfile: "recon_surface" } },
    { type: "taskCreated" },
  ]);
  assert.equal(s.open, false);
  assert.equal(s.form.taskMode, "goal");
  assert.equal(s.form.coverageProfile, "web_api");
});
test("opening suggests the active company and closing clears both draft credential fields", () => {
  const opened = reduce([{ type: "openChanged", open: true, companyId: 11 }]);
  assert.deepEqual(opened.form.companyIDs, [11]);
  const draft = createTaskSheetReducer(opened, {
    type: "formFieldChanged",
    patch: { credentials: [{}], rawCredentials: "draft" },
  });
  const closed = createTaskSheetReducer(draft, { type: "openChanged", open: false });
  assert.deepEqual(closed.form.credentials, []);
  assert.equal(closed.form.rawCredentials.length, 0);
  assert.deepEqual(reduce([{ type: "openChanged", open: true, companyId: 12 }]).form.companyIDs, [12]);
  assert.deepEqual(reduce([{ type: "openChanged", open: true, companyId: null }]).form.companyIDs, []);
});

test("identical draft rows retain independent UI keys through editing, removal and reset", () => {
  let state = createTaskSheetReducer(initialCreateTaskSheetState, { type: "openChanged", open: true });
  const apply = (action) => {
    state = createTaskSheetReducer(state, action);
    assert.equal(state.credentialKeys.length, state.form.credentials.length);
    assert.equal(new Set(state.credentialKeys).size, state.credentialKeys.length);
  };
  apply({ type: "credentialAdded" });
  apply({ type: "credentialAdded" });
  const [first, second] = state.credentialKeys;
  apply({ type: "credentialChanged", index: 1, patch: { note: "fixture" } });
  assert.deepEqual(state.credentialKeys, [first, second]);
  apply({ type: "credentialRemoved", index: 0 });
  assert.deepEqual(state.credentialKeys, [second]);
  assert.equal(state.form.credentials[0].note, "fixture");
  apply({ type: "credentialAdded" });
  assert.ok(!state.credentialKeys.includes(first));
  assert.equal(state.credentialKeys[0], second);
  const old = state.credentialKeys;
  apply({ type: "formFieldChanged", patch: { credentials: [{}, {}] } });
  assert.ok(state.credentialKeys.every((key) => !old.includes(key)));
  assert.equal(Object.hasOwn(state.form, "credentialKeys"), false);
  assert.deepEqual(state.form.credentials, [{}, {}]);
  apply({ type: "openChanged", open: false });
  assert.deepEqual(state.credentialKeys, []);
  apply({ type: "openChanged", open: true });
  apply({ type: "credentialAdded" });
  apply({ type: "taskCreated" });
  assert.deepEqual(state.credentialKeys, []);
});
