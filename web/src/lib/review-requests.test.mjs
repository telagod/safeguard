import { ApiError, api } from "./api.ts";
import { canReviewDelivery, reviewReason, validDeliveryRevision } from "./delivery-review.ts";
import { snapshotReader } from "./snapshot.ts";
import assert from "node:assert/strict";
import test from "node:test";

test("the agent history request escapes the agent key, follows the server cursor and passes through cancellation", async (ctx) => {
  const calls = [];
  const signal = new AbortController().signal;
  const page = { triggers: [{ id: 1, subscription_revision: 23 }], deliveries: [{ id: 125 }], before_delivery_id: 125 };
  ctx.mock.method(globalThis, "fetch", async (path, init) => {
    calls.push([path, init.signal]);
    return Response.json(calls.length === 1 ? page : { triggers: null, deliveries: null });
  });
  const first = await api.agentTriggers("sample / one", 0, signal);
  assert.deepEqual(first, { triggers: page.triggers, deliveries: page.deliveries, before: 125 });
  const last = await api.agentTriggers("sample / one", first.before, signal);
  assert.deepEqual(last, { triggers: [], deliveries: [], before: 0 });
  assert.deepEqual(calls, [
    ["/api/agents/sample%20%2F%20one/triggers", signal],
    ["/api/agents/sample%20%2F%20one/triggers?before_delivery_id=125", signal],
  ]);
});

test("trigger updates and deletions use one strong tag and refuse unknown or rounded versions before fetch", async (ctx) => {
  const calls = [];
  ctx.mock.method(globalThis, "fetch", async (path, init) => {
    calls.push([path, init.method, init.headers["If-Match"]]);
    return Response.json({ error: "review again" }, { status: 412 });
  });
  for (const revision of [undefined, null, 0, -1, "3", 1.5, Number.MAX_SAFE_INTEGER + 1]) {
    assert.throws(() => api.updateTrigger(2, { enabled: false }, revision));
    assert.throws(() => api.deleteTrigger(2, revision));
  }
  assert.equal(calls.length, 0);
  const stale = (error) => error instanceof ApiError && error.status === 412;
  await assert.rejects(api.updateTrigger(2, { enabled: false }, 15), stale);
  await assert.rejects(api.deleteTrigger(2, 15), stale);
  assert.deepEqual(calls, [
    ["/api/triggers/2", "PATCH", '"15"'],
    ["/api/triggers/2", "DELETE", '"15"'],
  ]);
});

const held = { id: 9, held: true, review_revision: "0", unconfirmed: true };
test("only an unreviewed held delivery can be closed, and only an uncertain receipt can be confirmed", () => {
  assert.ok(canReviewDelivery(held, "closed", false));
  assert.ok(canReviewDelivery(held, "received", false));
  const changedAudience = { ...held, unconfirmed: false };
  assert.ok(canReviewDelivery(changedAudience, "closed", false));
  assert.equal(canReviewDelivery(changedAudience, "received", false), false);
  for (const patch of [
    { held: false },
    { reviewed_at: "2026-01-01T00:00:00Z" },
    { review_decision: "closed" },
    { review_revision: undefined },
  ]) {
    for (const decision of ["closed", "received"])
      assert.equal(canReviewDelivery({ ...held, ...patch }, decision, false), false);
  }
  for (const decision of ["closed", "received"]) assert.equal(canReviewDelivery(held, decision, true), false);
});

test("notification reasons use trimmed UTF-8 bytes; the header preserves zero and the full signed int64 range", async (ctx) => {
  const calls = [];
  ctx.mock.method(globalThis, "fetch", async (path, init) => {
    calls.push([path, init.method, init.headers["If-Match"], JSON.parse(init.body)]);
    return Response.json({ ok: true });
  });
  const max = "核".repeat(666) + "ok";
  assert.deepEqual(reviewReason(" " + max + " "), { text: max, bytes: 2000, valid: true });
  assert.equal(reviewReason("🙂".repeat(500)).bytes, 2000);
  for (const invalid of ["", " \n\t", max + "x", "🙂".repeat(501)]) {
    assert.equal(reviewReason(invalid).valid, false);
    assert.throws(() => api.notifyReviewDelivery(9, "0", "closed", invalid));
  }
  for (const invalid of [undefined, null, 0, "-1", "01", "1.0", " 1", '"2"', 'W/"1"', "*", "9223372036854775808"]) {
    assert.equal(validDeliveryRevision(invalid), false);
    assert.throws(() => api.notifyReviewDelivery(9, invalid, "closed", "reason"));
  }
  assert.equal(calls.length, 0);
  await api.notifyReviewDelivery(9, "0", "closed", " " + max + " ");
  await api.notifyReviewDelivery(9, "9223372036854775807", "received", " verified ");
  assert.deepEqual(calls, [
    ["/api/notify/deliveries/9/review", "POST", '"0"', { decision: "closed", reason: max }],
    ["/api/notify/deliveries/9/review", "POST", '"9223372036854775807"', { decision: "received", reason: "verified" }],
  ]);
});

test("a rejected review refreshes a pending-only list without letting the older response restore a stale delivery", async (ctx) => {
  const requests = [];
  let finishFirst;
  const firstReply = new Promise((resolve) => {
    finishFirst = resolve;
  });
  ctx.mock.method(globalThis, "fetch", async (path, init) => {
    requests.push({ path, signal: init.signal });
    if (requests.length === 1) return firstReply;
    if (init.method === "POST") return Response.json({ error: "delivery changed" }, { status: 412 });
    return Response.json({ total: 0, deliveries: null });
  });
  const states = [];
  const reader = snapshotReader(
    (signal) => api.notifyDeliveries({ channelId: 3, state: "pending_review", page: 2, pageSize: 10 }, signal),
    (snapshot) => states.push(snapshot),
  );
  ctx.after(() => reader.dispose());
  const old = reader.refresh();
  await Promise.resolve();
  await assert.rejects(
    api.notifyReviewDelivery(9, "0", "received", "confirmed"),
    (e) => e instanceof ApiError && e.status === 412,
  );
  await reader.refresh(true);
  assert.equal(requests[0].signal.aborted, true);
  finishFirst(Response.json({ total: 1, deliveries: [held] }));
  await old;
  assert.deepEqual(states.at(-1).value, { total: 0, deliveries: [] });
  assert.equal(
    states.some((s) => s.value?.deliveries.length),
    false,
  );
  const list = "/api/notify/deliveries?channel_id=3&pending_review=true&page=2&page_size=10";
  assert.deepEqual(
    requests.map((r) => r.path),
    [list, "/api/notify/deliveries/9/review", list],
  );
});

test("channel edits, deletion and saved-recipient tests require the version the operator saw", async (ctx) => {
  const calls = [];
  ctx.mock.method(globalThis, "fetch", async (url, init) => {
    calls.push([url, init.method, init.headers["If-Match"], init.body]);
    return Response.json({ ok: true, id: 37, latency_ms: 10 });
  });
  const revision = "2026-12-12T19:02:15.003014+08:00";
  for (const invalid of [undefined, "", "1", "invalid", "2026-02-30T10:00:00Z"]) {
    assert.throws(() => api.notifyUpdateChannel(37, { enabled: false }, invalid));
    assert.throws(() => api.notifyDeleteChannel(37, invalid));
    assert.throws(() => api.notifyTestChannel(37, invalid));
  }
  await api.notifyUpdateChannel(37, { enabled: false }, revision);
  await api.notifyTestChannel(37, revision);
  await api.notifyDeleteChannel(37, revision);
  const tag = JSON.stringify(revision);
  const path = "/api/notify/channels/37";
  assert.deepEqual(calls, [
    [path, "PATCH", tag, JSON.stringify({ enabled: false })],
    [path + "/test", "POST", tag, undefined],
    [path, "DELETE", tag, undefined],
  ]);
});

test("repair uses a dedicated dispatch query and quotes only a reviewed version", async (ctx) => {
  const version = "a".repeat(64);
  const calls = [];
  const signal = new AbortController().signal;
  ctx.mock.method(globalThis, "fetch", async (path, init) => {
    calls.push([path, init.method ?? "GET", init.signal, init.headers?.["If-Match"], init.body]);
    return init.method === "PUT" ? Response.json({ error: "changed" }, { status: 412 }) : Response.json({});
  });
  const fields = { workers: 6 };
  await api.inspectDispatch(signal);
  await assert.rejects(api.repairDispatch("", fields));
  await assert.rejects(api.repairDispatch(version + " ", fields));
  await assert.rejects(api.repairDispatch(version, fields), (e) => e instanceof ApiError && e.status === 412);
  assert.deepEqual(calls, [
    ["/api/settings?dispatch=repair", "GET", signal, undefined, undefined],
    ["/api/settings?dispatch=repair", "PUT", undefined, JSON.stringify(version), JSON.stringify(fields)],
  ]);
});
