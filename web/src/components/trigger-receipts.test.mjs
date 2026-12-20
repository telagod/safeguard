import { createElement } from "react";

import { renderToStaticMarkup } from "react-dom/server";

import { t } from "@/i18n";

import { TriggerReceipts } from "./trigger-receipts.tsx";
import assert from "node:assert/strict";
import test from "node:test";

const action = () => undefined;
const render = (props) =>
  renderToStaticMarkup(
    createElement(TriggerReceipts, {
      refresh: action,
      label: "history sample",
      loading: false,
      failed: false,
      ...props,
    }),
  );
const disabled = (html, text) => {
  const button = [...html.matchAll(/<button\b([^>]*)>([\s\S]*?)<\/button>/g)].find(([, , content]) =>
    content.includes(text),
  );
  assert.ok(button, text);
  return /(?:^|\s)disabled(?:=|\s|$)/.test(button[1]);
};

test("history pages allow movement only in available directions and freeze while reading", () => {
  for (const [previous, next, loading, failed, backDisabled, nextDisabled] of [
    [undefined, action, false, false, true, false],
    [action, action, false, false, false, false],
    [action, undefined, false, false, false, true],
    [action, action, true, false, true, true],
    [action, action, false, true, false, true],
  ]) {
    const html = render({ rows: [], previous, next, loading, failed });
    assert.equal(disabled(html, t("Previous")), backDisabled);
    assert.equal(disabled(html, t("Next")), nextDisabled);
    assert.equal(disabled(html, t("Refresh")), loading);
    if (failed) assert.ok(!html.includes(t("No trigger history")));
  }
});

test("failed history reads retain the last receipt, distinguish unknown from saved input and show no replay action", () => {
  const sample = {
    id: 31,
    trigger_id: 20,
    event_kind: "interval",
    event_id: 0,
    task_id: 0,
    subscription_revision: 4,
    created_at: "2026-01-04T03:02:01Z",
  };
  const html = render({
    failed: true,
    rows: [
      { ...sample, outcome: "recorded", reason: "conversation_input_recorded" },
      { ...sample, id: 32, outcome: "unknown", reason: "unconfirmed" },
    ],
  });
  assert.ok(html.includes("history sample"));
  assert.ok(html.includes(t("Input recorded")));
  assert.ok(html.includes(t("Unconfirmed")));
  assert.ok(!html.includes(t("No trigger history")));
  assert.equal(disabled(html, t("Refresh")), false);
  assert.equal([...html.matchAll(/<button\b/g)].length, 1);
});
