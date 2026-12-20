import { fmtRel, lastActivity, summarizeTasks } from "./workbench.ts";
import assert from "node:assert/strict";
import test from "node:test";

test("recent tasks are stable, limited to five, and never reorder the shared snapshot", () => {
  const input = Object.freeze(
    [6, 4, 7, 3, 8, 1, 5, 2, 7].map((created_unix, index) =>
      Object.freeze({ id: index, created_unix, status: "running" }),
    ),
  );
  const result = summarizeTasks(input);
  assert.deepEqual(
    result.recent.map((task) => task.id),
    [4, 2, 8, 0, 6],
  );
  assert.deepEqual(result.count, { running: 9, paused: 0, done: 0 });
  assert.deepEqual(result.attention, []);
  assert.deepEqual(summarizeTasks([]).recent, []);
});

test("an unconfirmed stop outranks a stalled or queued run, even if it is older", () => {
  const tasks = [
    { id: 1, status: "queued", created_unix: 50 },
    { id: 2, status: "running", engine_mode: "stalled", created_unix: 35 },
    { id: 3, status: "paused", settlement_requires_review: true, created_unix: 5 },
    { id: 4, status: "stopping", created_unix: 100 },
    { id: 5, status: "stop_unconfirmed", created_unix: 1, stalled: true },
    { id: 6, status: "paused", initialization_requires_review: true, created_unix: 8 },
    { id: 7, status: "done", created_unix: 60, last_activity_unix: 180 },
  ];
  const { attention, recent, count } = summarizeTasks(tasks);
  assert.deepEqual(
    attention.map((task) => task.id),
    [5, 6, 3, 2, 4, 1],
  );
  assert.deepEqual(
    recent.map((task) => task.id),
    [7, 4, 1, 2, 6],
  );
  assert.deepEqual(count, { running: 1, paused: 2, done: 1 });
});

test("missing timestamps do not display invented dates or negative ages", () => {
  assert.equal(lastActivity({ last_activity_unix: 0, created_unix: 2, last_activity: "1970-01-01T00:00:05Z" }), 5);
  assert.equal(lastActivity({ last_activity: "invalid", created_at: "1970-01-01T00:00:07Z" }), 7);
  assert.equal(fmtRel(0), "—");
  assert.equal(fmtRel("bad"), "—");
  assert.equal(fmtRel(Date.now() / 1000 + 90), "0s ago");
});
