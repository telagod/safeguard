import { t } from "@/i18n";

import { parseInterval, scheduleComparison } from "./schedule-review.ts";
import {
  controlMessage,
  initializationMessage,
  receiptHeading,
  reviewBlocksControl,
  workRevision,
} from "./task-control.ts";
import assert from "node:assert/strict";
import test from "node:test";

test("queued receipts remain queued even if an older status says running", () => {
  const queued = controlMessage({ id: "42", status: "running", queued: true });
  assert.ok(queued.text.includes(t("Queued")));
  assert.equal(queued.text.includes(t("Running")), false);
  for (const status of ["stop_unconfirmed", "stopping", "unexpected", undefined]) {
    assert.equal(controlMessage({ id: "42", status }).warning, true);
  }
  assert.equal(controlMessage({ id: "42", status: "paused", stop_error: "timeout" }).warning, true);
  assert.equal(controlMessage({ id: "42", status: "paused" }).warning, false);
});

test("legacy and incomparable runs cannot assert fixes, and missing observations stay separate", () => {
  const run = {
    status: "completed",
    new_findings: 1,
    persisting_findings: 2,
    resolved_findings: 3,
    no_longer_observed: 4,
  };
  for (const comparison_status of [undefined, "pending", "baseline", "incomparable", "error"]) {
    assert.equal(scheduleComparison({ ...run, comparison_status }), undefined);
  }
  for (const status of ["launched", "running", "error", "incomparable"]) {
    assert.equal(scheduleComparison({ ...run, status, comparison_status: "compared" }), undefined);
  }
  assert.deepEqual(scheduleComparison({ ...run, comparison_status: "compared" }), {
    added: 1,
    persisting: 2,
    fixed: 3,
    missing: 4,
  });
});

test("only integer schedule intervals from one minute to one year are accepted", () => {
  assert.equal(parseInterval("1"), 1);
  assert.equal(parseInterval("525600"), 525600);
  for (const minutes of ["", "0", "1.5", "-1", "525601", "1e3", "0 */6 * * *"])
    assert.equal(parseInterval(minutes), undefined);
});

test("work revisions preserve decimal strings and are never inferred from a receipt or a run count", () => {
  for (const revision of ["0", "1", "9223372036854775807"]) {
    assert.equal(workRevision({ work_revision: revision }), revision);
  }
  for (const revision of [0, 1, undefined, null, "", "1.5", "-1", "1e3", " 1"]) {
    assert.equal(workRevision({ work_revision: revision, goals_total: 123 }), undefined);
  }
  const receipt = { submittedRevision: "0", text: "Previous request" };
  assert.equal(receiptHeading(receipt, "0"), t("Last receipt"));
  assert.equal(receiptHeading(receipt, "1"), t("Earlier control request"));
  assert.equal(receiptHeading({ text: "No revision in old reply" }, "1"), t("Earlier control request"));
});

test("only explicit review flags block recovery and never block pause or a stop retry", () => {
  const pending = { initialization_pending: true, status: "paused", paused: true };
  for (const item of [{}, pending, { initialization_requires_review: "true" }, { settlement_requires_review: 1 }]) {
    for (const action of ["pause", "resume", "resume_planning"]) {
      assert.equal(reviewBlocksControl(item, action), false);
    }
  }
  assert.notEqual(
    initializationMessage(pending),
    initializationMessage({ initialization_pending: true, status: "queued" }),
  );
  for (const flag of ["initialization_requires_review", "settlement_requires_review"]) {
    const review = { ...pending, [flag]: true };
    assert.equal(reviewBlocksControl(review, "resume"), true);
    assert.equal(reviewBlocksControl(review, "resume_planning"), true);
    assert.equal(reviewBlocksControl(review, "pause"), false);
    assert.equal(reviewBlocksControl({ ...review, status: "stop_unconfirmed" }, "pause"), false);
  }
});
