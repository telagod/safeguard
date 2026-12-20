import { createElement } from "react";

import { renderToStaticMarkup } from "react-dom/server";

import { t } from "@/i18n";

import { ApprovalSummary, approvedAction, DecisionSession, receiptLabel } from "./approval-summary.tsx";
import assert from "node:assert/strict";
import test from "node:test";

const pending = {
  id: 31,
  task_id: "11",
  agent_name: "example operator",
  tool_name: "sample",
  status: "pending",
  decision_source: "target",
  timeout_action: "deny",
  targets: [{ host: "one.example.test", port: 443, resolved_ips: ["192.0.2.1"] }],
};

test("the compact approval keeps origin, actor, lifetime, timeout and destination visible at the base breakpoint", () => {
  const rows = [pending, { ...pending, id: 32, task_id: "12", targets: [{ host: "two.example.test", port: 0 }] }];
  for (const row of rows) {
    const html = renderToStaticMarkup(createElement(ApprovalSummary, { row, compact: true }));
    for (const value of [
      "#" + row.id,
      t("Task #{id}", { id: row.task_id }),
      row.agent_name,
      row.targets[0].host,
      row.targets[0].port || t("All ports"),
      t("This task · until revoked"),
      t("Auto-deny"),
      t("Deadline unknown"),
    ])
      assert.ok(html.includes(String(value)));
    assert.match(html, /overflow-wrap:anywhere/);
    assert.doesNotMatch(html, /hidden|truncate|line-clamp/);
  }
});

test("expanded destination review exposes both addresses, the proxy caveat and merged tool approval", () => {
  const row = {
    ...pending,
    task_id: null,
    conversation_id: 7,
    merged_ask: true,
    targets: [
      {
        ...pending.targets[0],
        pinned_ips: ["192.0.2.7"],
        name_only_effective: true,
      },
    ],
  };
  const html = renderToStaticMarkup(createElement(ApprovalSummary, { row }));
  for (const value of [
    t("This conversation · until revoked"),
    t("Also decides this tool request."),
    t("The proxy chooses the address. Only the name is bound."),
    "192.0.2.7",
    "192.0.2.1",
  ])
    assert.ok(html.includes(value));
});

test("timed out decisions show the recorded effect or unknown, independently from the receipt", () => {
  const timeout = { ...pending, status: "timeout" };
  assert.equal(approvedAction(timeout), t("Unknown"));
  assert.equal(approvedAction({ ...timeout, effective_action: "allow" }), t("Allow"));
  assert.equal(approvedAction({ ...timeout, audit: { effective_action: "deny" } }), t("Deny"));
  assert.notEqual(receiptLabel({ id: 1, outcome: "unknown" }), receiptLabel({ id: 1, outcome: "unsent" }));
});

test("the decision session is optional and never presented as a person's identity", () => {
  for (const session of [undefined, "", "  "]) {
    assert.equal(renderToStaticMarkup(createElement(DecisionSession, { session })), "");
  }
  const page = renderToStaticMarkup(createElement(DecisionSession, { session: "login-81" }));
  assert.ok(page.includes("login-81"));
  assert.ok(page.includes(t("Login session")));
  assert.ok(
    page.includes(t("The session ID distinguishes logins. It cannot identify the person who made this decision.")),
  );
});
