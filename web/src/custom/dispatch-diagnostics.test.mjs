import { createElement } from "react";

import { renderToStaticMarkup } from "react-dom/server";

import { t } from "@/i18n";

import { BudgetDiagnostics, DispatchStatus } from "./dispatch-diagnostics.tsx";
import assert from "node:assert/strict";
import test from "node:test";

const budget = {
  unavailable: false,
  in_flight: 1,
  spent_tokens: 11,
  spent_turns: 1,
  reserved_tokens: 50,
  reserved_turns: 0,
  available_tokens: 847,
  available_turns: 693,
  wrapup_tokens: 5,
  wrapup_turns: 1,
  estimate_excess_tokens: 9,
  estimate_excess_turns: 0,
  estimate_exceeded_runs: 2,
  over_budget_tokens: 0,
  over_budget_turns: 0,
};
const renderBudget = (data, stale = false) =>
  renderToStaticMarkup(createElement(BudgetDiagnostics, { budget: data, stale }));

test("protection reports actual held slots during a stop and preserves all seven dispatch reasons", () => {
  const render = (auto, stale = false) => renderToStaticMarkup(createElement(DispatchStatus, { auto, stale }));
  for (const dispatch_block_reason of [
    "telemetry_missing",
    "telemetry_stale",
    "telemetry_incomplete",
    "telemetry_invalid",
    "host_critical",
    "host_recovering",
    "host_capacity",
  ]) {
    const html = render({ dispatch_block_reason, dispatch_limit: 0, dispatch_held: 2 });
    assert.ok(html.includes(dispatch_block_reason));
    assert.ok(html.includes(t("New dispatch blocked")));
    assert.ok(html.includes(t("Previously admitted work can still finish.")));
    assert.doesNotMatch(html, /2 \/ 0/);
    assert.ok(html.includes(t("Dispatch slots in use")));
    assert.ok(html.includes(t("Dispatch limit")));
    assert.match(html, /<dd[^>]*>2<\/dd>/);
    assert.match(html, /<dd[^>]*>0<\/dd>/);
    assert.match(html, /<details class="[^"]*"><summary[^>]*>[^<]+<\/summary><code[^>]*>/);
  }
  assert.ok(render({}).includes(t("Current dispatch status unknown")));
  assert.ok(render({ dispatch_limit: 3, dispatch_held: 3 }).includes(t("All dispatch slots occupied")));
  assert.ok(render({ dispatch_limit: 4, dispatch_held: 2 }, true).includes(t("Current dispatch status unknown")));
});

test("budget recovery, stale and unavailable states do not expose a balance", () => {
  for (const blocked_reason of [
    "history_loading",
    "history_unavailable",
    "checkpoint_write_unconfirmed",
    "reservation_unconfirmed",
    "final_settlement_unconfirmed",
    "unexpected",
  ]) {
    const html = renderBudget({ ...budget, blocked_reason, unavailable: true });
    assert.ok(html.includes(blocked_reason));
    assert.ok(html.includes(t("Budget admission blocked")));
    assert.doesNotMatch(html, /847|693/);
    if (blocked_reason.startsWith("history_")) assert.doesNotMatch(html, /<table/);
  }
  assert.doesNotMatch(renderBudget(budget, true), /847|693/);
  assert.ok(renderBudget(undefined).includes(t("No budget snapshot")));
});
test("per-run excess is displayed separately from actual task overrun and missing limits", () => {
  const html = renderBudget(budget);
  assert.ok(html.includes(t("Above estimates")));
  assert.ok(html.includes(t("Over budget")));
  assert.match(html, /847/);
  assert.doesNotMatch(html, /text-destructive/);
  assert.match(renderBudget({ ...budget, over_budget_tokens: 4 }), /text-destructive/);
  assert.match(renderBudget({ ...budget, available_turns: undefined }), /—/);
});

test("costs keep micro-unit precision and never expose stale balances", () => {
  const priced = {
    ...budget,
    cost_tracked: true,
    spent_cost_micros: 1234567,
    available_cost_micros: 9876543,
    over_budget_cost_micros: 1,
  };
  const html = renderBudget(priced);
  assert.ok(html.includes(t("Cost")));
  assert.match(html, /1[.,]234567/);
  assert.match(html, /9[.,]876543/);
  assert.match(html, /0[.,]000001/);
  assert.match(html, /text-destructive/);
  assert.doesNotMatch(renderBudget(priced, true), /9[.,]876543/);
  assert.doesNotMatch(renderBudget({ ...priced, unavailable: true }), /9[.,]876543/);
  assert.ok(!renderBudget(budget).includes(t("Cost")));
});
