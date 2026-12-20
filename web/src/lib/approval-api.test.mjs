import { t } from "@/i18n";

import { api, PendingRevocationError } from "./api.ts";
import assert from "node:assert/strict";
import test from "node:test";

test("a saved edit awaiting revocation is distinct from a rejected edit", async (ctx) => {
  const stub = ctx.mock.method(globalThis, "fetch", async () =>
    Response.json({ saved: true, revocation_pending: true, status: "stop_unconfirmed" }, { status: 409 }),
  );
  await assert.rejects(
    api.deleteTaskScope("11", 1),
    (err) =>
      err instanceof PendingRevocationError &&
      err.status === 409 &&
      err.message === t("Scope saved. Stop unconfirmed. Retry pause before resuming."),
  );
  stub.mock.mockImplementation(async () => Response.json({ error: "unsupported" }, { status: 409 }));
  await assert.rejects(
    api.deleteTaskScope("11", 1),
    (err) => !(err instanceof PendingRevocationError) && err.message === "unsupported",
  );
});

test("approval decisions carry the reviewed version for each request", async (ctx) => {
  const calls = [];
  ctx.mock.method(globalThis, "fetch", async (_path, init) => {
    calls.push(init);
    return Response.json({ ok: true });
  });
  await api.interceptDecide(11, "denied", "7");
  await api.interceptBatchDecide([11, 12], "denied", { 11: "7", 12: "8" });
  await api.interceptAlwaysAllow(11, "7");
  assert.equal(JSON.parse(calls[0].body).review_revision, "7");
  assert.deepEqual(JSON.parse(calls[1].body).review_revisions, { 11: "7", 12: "8" });
  assert.equal(calls[2].headers["If-Match"], JSON.stringify("7"));
});
