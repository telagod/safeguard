import { ApiError, api } from "./api.ts";
import {
  parseInterval,
  scheduleComparison,
  scheduleControls,
  scheduledWindow,
  validScheduleRevision,
} from "./schedule-review.ts";
import assert from "node:assert/strict";
import test from "node:test";

test("the schedule form accepts whole minutes from one through 365 days", () => {
  for (const value of ["1", "0060", "360", "525600"]) assert.equal(parseInterval(value), Number(value));
  for (const value of ["", "0", "-1", "+4", " 1", "1 ", "0.1", "1.0", "1e2", "525601", "99999999999999999999"]) {
    assert.equal(parseInterval(value), undefined);
  }
});

test("the preview keeps the database phase across a UTC offset change and reports a later throttle separately", () => {
  const next = "2026-11-01T01:30:00.123456789-04:00";
  const slots = ["2026-11-01T05:30:00.123Z", "2026-11-01T06:30:00.123Z", "2026-11-01T07:30:00.123Z"];
  for (const throttle of [undefined, "2026-11-01T04:00:00Z", "2026-11-01T05:30:00.123456789Z"]) {
    assert.deepEqual(scheduledWindow(next, 60, throttle), { slots, earliest: undefined });
  }
  for (const throttle of ["2026-11-01T01:31:00-05:00", "2026-11-01T05:30:00.12345679Z"]) {
    assert.deepEqual(scheduledWindow(next, 60, throttle), { slots, earliest: throttle });
  }
  for (const minutes of [undefined, 0, -5, 2.8, 525601, Number.NaN]) {
    assert.equal(scheduledWindow(next, minutes), undefined);
  }
});

test("partial dates, rollover dates and weak or malformed tags block both preview and schedule writes", (ctx) => {
  const fetch = ctx.mock.method(globalThis, "fetch", () => assert.fail("unexpected request"));
  const next = "2024-02-29T01:30:00Z";
  for (const value of [
    1,
    "1",
    "*",
    '"2024-02-29T01:30:00Z"',
    'W/"2024-02-29T01:30:00Z"',
    "2024-02-29",
    "2024-02-29T01:30:00",
    "2026-02-29T01:30:00Z",
    "2024-04-31T01:30:00Z",
    "2024-01-01T24:00:00Z",
    "2024-01-01T01:00:00+25:00",
    "2024-01-01T01:00:00.1234567890Z",
  ]) {
    assert.equal(validScheduleRevision(value), false);
    assert.equal(scheduledWindow(value, 1), undefined);
    assert.equal(scheduledWindow(next, 1, value), undefined);
    assert.throws(() => api.runScheduleNow(14, value));
  }
  assert.equal(fetch.mock.callCount(), 0);
});

test("Go timestamps remain exact strong tags and a stale schedule never retries against a new version", async (ctx) => {
  const calls = [];
  ctx.mock.method(globalThis, "fetch", async (url, init) => {
    calls.push([url, init.headers["If-Match"]]);
    return Response.json({ error: "review again" }, { status: 412 });
  });
  for (const value of ["2024-02-29T01:30:00Z", "2026-12-31T23:59:59.9+05:30", "2026-01-01T05:06:07.123456789-03:30"]) {
    await assert.rejects(api.runScheduleNow(14, value), (e) => e instanceof ApiError && e.status === 412);
    assert.deepEqual(calls.splice(0), [["/api/schedules/14/run", JSON.stringify(value)]]);
  }
});

test("in-flight and incompatible schedules keep their controls distinct, and only comparable receipts show differences", () => {
  for (const last_status of ["claimed", "launched", "running"]) {
    assert.deepEqual(scheduleControls({ last_status, enabled: true }), {
      canRun: false,
      canDelete: false,
      canToggle: true,
    });
  }
  for (const last_status of ["scope_lost", "invalid_interval", "unsupported_policy"]) {
    assert.deepEqual(scheduleControls({ last_status, enabled: false }), {
      canRun: false,
      canDelete: true,
      canToggle: false,
    });
    assert.equal(scheduleControls({ last_status, enabled: true }).canToggle, true);
  }
  const receipt = {
    status: "completed",
    new_findings: 3,
    persisting_findings: 4,
    no_longer_observed: 5,
    resolved_findings: 1,
  };
  for (const comparison_status of [undefined, "error", "baseline", "pending", "incomparable"]) {
    assert.equal(scheduleComparison({ ...receipt, comparison_status }), undefined);
  }
  assert.equal(scheduleComparison({ ...receipt, status: "running", comparison_status: "compared" }), undefined);
  assert.deepEqual(scheduleComparison({ ...receipt, comparison_status: "compared" }), {
    added: 3,
    persisting: 4,
    missing: 5,
    fixed: 1,
  });
});
