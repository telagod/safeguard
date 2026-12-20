import { createElement } from "react";

import { renderToStaticMarkup } from "react-dom/server";

import { t } from "@/i18n";

import { TaskReviewGuidance, TaskWorkRevision } from "./task-work-status.tsx";
import assert from "node:assert/strict";
import test from "node:test";

test("detail shows work revision zero and omits the field on legacy snapshots", () => {
  const render = (revision) => renderToStaticMarkup(createElement(TaskWorkRevision, { revision }));
  assert.equal(render(undefined), "");
  assert.ok(render("0").includes(t("Work revision {revision}", { revision: "0" })));
  assert.match(render("9223372036854775807"), /9223372036854775807/);
});

test("a partial initialization and unconfirmed settlement surface both review routes", () => {
  const render = (task) => renderToStaticMarkup(createElement(TaskReviewGuidance, { task, onReview: () => undefined }));
  assert.equal(render({}), "");
  const html = render({
    initialization_pending: true,
    initialization_requires_review: true,
    settlement_requires_review: true,
  });
  assert.match(html, /id="task-review-guidance"/);
  assert.ok(html.includes(t("Review goals")));
  assert.ok(html.includes(t("Review sessions")));
  assert.ok(html.includes(t("Initialization stopped after some goals were saved. Resume is blocked.")));
  assert.ok(html.includes(t("Task closure is unconfirmed. Resume is blocked. Treat prior drafts as provisional.")));
  assert.equal(html.includes(t("Initialization pending. Wait for the goal list to be confirmed.")), false);
  assert.doesNotMatch(html, /truncate|line-clamp/);
});
