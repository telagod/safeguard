import { ApiError, api } from "@/lib/api";

import {
  behaviorOf,
  changedRunLimits,
  policyReceiptMatches,
  reviewedPolicy,
  triggerCount,
  validPolicySnapshot,
} from "./agent-triggers-tab.reducer.ts";
import assert from "node:assert/strict";
import test from "node:test";

const saved = {
  id: "9007199254740999",
  key: "test / one",
  revision: "9007199254740999:5:serial:all:3",
  trigger_run_mode: "serial",
  trigger_merge_mode: "all",
  trigger_max_parallel: 3,
};
const requested = { trigger_run_mode: "parallel", trigger_merge_mode: "by_task", trigger_max_parallel: 0 };
const receipt = { ...saved, ...requested, revision: "9007199254740999:6:parallel:by_task:0" };

test("incomplete intervals and limits never become one second or unlimited", () => {
  const previous = { max_turns: 12, run_seconds: 600 };
  for (const raw of [
    "",
    " ",
    " 0",
    "0 ",
    "-0",
    "-1",
    ".",
    "1.25",
    "1e2",
    "0x0",
    "NaN",
    "2147483648",
    "9007199254740993",
  ]) {
    assert.equal(triggerCount(raw, 0), undefined);
    assert.equal(triggerCount(raw, 1), undefined);
    assert.equal(changedRunLimits(raw, "0", previous), undefined);
    assert.equal(changedRunLimits("0", raw, previous), undefined);
    assert.equal(reviewedPolicy({ ...behaviorOf(saved), maxParallel: raw }, saved.revision, saved), undefined);
  }
  assert.equal(triggerCount("0", 1), undefined);
  assert.equal(triggerCount("1", 1), 1);
  assert.equal(triggerCount("0", 0), 0);
  assert.equal(triggerCount("2147483647", 0), 2147483647);
  assert.equal(changedRunLimits("0", "0", undefined), undefined);
  assert.deepEqual(changedRunLimits("0", "600", previous), { max_turns: 0 });
  assert.deepEqual(changedRunLimits("12", "0", previous), { run_seconds: 0 });
  assert.deepEqual(changedRunLimits("0", "0", previous), { max_turns: 0, run_seconds: 0 });
  assert.deepEqual(changedRunLimits("0", "000", { max_turns: 0, run_seconds: 0 }), {});
});

test("the policy draft stays bound to the reviewed row and all three saved values", () => {
  assert.ok(validPolicySnapshot(saved, saved.key, saved.id));
  assert.ok(!validPolicySnapshot(saved, saved.key));
  assert.ok(!validPolicySnapshot(saved, saved.key, "different"));
  assert.equal(behaviorOf(saved).mergeMode, "by_task");
  const draft = { ...behaviorOf(saved), runMode: "parallel", maxParallel: "0" };
  assert.deepEqual(reviewedPolicy(draft, saved.revision, saved), requested);
  for (const current of [undefined, receipt]) assert.equal(reviewedPolicy(draft, saved.revision, current), undefined);
  assert.equal(reviewedPolicy(draft, undefined, saved), undefined);
  assert.equal(draft.maxParallel, "0");
  assert.ok(policyReceiptMatches(saved, requested, receipt));
  for (const invalid of [
    undefined,
    {},
    { revision: "" },
    { id: "different" },
    { key: "different" },
    { revision: saved.revision },
    { trigger_run_mode: "serial" },
    { trigger_merge_mode: "none" },
    { trigger_max_parallel: 3 },
    { trigger_max_parallel: null },
  ]) {
    const result = invalid && Object.keys(invalid).length ? { ...receipt, ...invalid } : invalid;
    assert.ok(!policyReceiptMatches(saved, requested, result));
  }
});

test("one conditional policy save needs separate unlimited consent, with no fallback on stale or lost replies", async (ctx) => {
  const calls = [];
  const signal = new AbortController().signal;
  ctx.mock.method(globalThis, "fetch", async (path, init) => {
    calls.push([path, init]);
    if (calls.length === 1) return Response.json(saved);
    if (calls.length === 2) return Response.json(receipt);
    if (calls.length === 3) return Response.json({ error: "changed" }, { status: 412 });
    throw new Error("lost after write");
  });
  const policy = await api.agentTriggerPolicy(saved.key, signal);
  assert.deepEqual(policy, saved);
  assert.equal(calls[0][0], "/api/agents/test%20%2F%20one?trigger_policy=1");
  assert.equal(calls[0][1].signal, signal);
  for (const version of [undefined, null, "", 123])
    assert.throws(() => api.saveAgentTriggerPolicy(saved.key, version, requested, true));
  assert.throws(() => api.saveAgentTriggerPolicy(saved.key, saved.revision, requested));
  assert.equal(calls.length, 1);
  const save = () => api.saveAgentTriggerPolicy(saved.key, saved.revision, requested, true);
  assert.deepEqual(await save(), receipt);
  assert.equal(calls[1][0], "/api/agents/test%20%2F%20one/config");
  assert.equal(calls[1][1].method, "PUT");
  assert.equal(calls[1][1].headers["If-Match"], JSON.stringify(saved.revision));
  assert.deepEqual(JSON.parse(calls[1][1].body), { ...requested, confirm_unlimited: true });
  await assert.rejects(save(), (err) => err instanceof ApiError && err.status === 412);
  await assert.rejects(save());
  assert.equal(calls.length, 4);
});
