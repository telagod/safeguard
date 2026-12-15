import {
  createTaskSheetReducer,
  inferCredentialDomainHint,
  initialCreateTaskSheetState,
  mergeRawCredentials,
} from "./create-task-sheet.reducer.ts";
import assert from "node:assert/strict";
import test from "node:test";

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
