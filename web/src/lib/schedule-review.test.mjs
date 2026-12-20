import { api } from "./api.ts";
import assert from "node:assert/strict";
import test from "node:test";

test("schedule controls preserve the reviewed timestamp, including sub-millisecond changes", async (ctx) => {
  const version = "2026-05-01T00:00:01.003004Z";
  const calls = [];
  ctx.mock.method(globalThis, "fetch", async (_, init) => {
    calls.push(init);
    return Response.json({ ok: true });
  });
  await api.updateSchedule(37, { enabled: false }, version);
  await api.runScheduleNow(37, version);
  await api.deleteSchedule(37, version);
  assert.deepEqual(
    calls.map((c) => c.method),
    ["PUT", "POST", "DELETE"],
  );
  for (const call of calls) assert.equal(call.headers["If-Match"], JSON.stringify(version));
  assert.throws(() => api.updateSchedule(37, { enabled: true }, undefined));
  assert.throws(() => api.runScheduleNow(37, "bad"));
  assert.throws(() => api.deleteSchedule(37, ""));
  assert.equal(calls.length, 3);
});
