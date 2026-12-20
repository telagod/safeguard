import { isCurrentRequest, readApprovals, requestSummary, submitApprovals } from "./approval-state.ts";
import assert from "node:assert/strict";
import test from "node:test";

const row = {
  id: 1,
  task_id: "11",
  agent_name: "reviewer",
  tool_name: "sample",
  tool_input: { path: "/example" },
  decision_source: "target",
  reason: "sample",
  status: "pending",
};

const detail = {
  ...row,
  audit: null,
  targets: [{ host: "sample.test", port: 443, resolved_ips: ["192.0.2.1"] }],
  expires_at: "2030-01-01T00:00:00Z",
  timeout_action: "deny",
};

const now = Date.parse("2029-01-01T00:00:00Z");
test("only the current pending review for this scope can be decided", () => {
  assert.equal(isCurrentRequest(row, detail, now), true);
  assert.equal(isCurrentRequest(row, undefined, now), false);
  for (const changed of [
    { status: "allowed" },
    { status: "denied" },
    { status: "timeout" },
    { status: undefined },
    { task_id: "12" },
    { conversation_id: 12 },
    { id: 42 },
    { agent_name: "other" },
    { tool_input: { path: "/different" } },
    { targets: [] },
    { targets: [{ host: "sample.test", port: 65536 }] },
    { expires_at: "invalid" },
  ]) {
    assert.equal(isCurrentRequest(row, { ...detail, ...changed }, now), false);
  }
  assert.equal(isCurrentRequest(row, detail, Date.parse(detail.expires_at)), false);
});

test("last read checks ports, resolution changes, deadlines, timeout policy and merged approvals", () => {
  for (const changed of [
    { targets: [{ ...detail.targets[0], port: 0 }] },
    { targets: [{ ...detail.targets[0], resolved_ips: ["192.0.2.2"] }] },
    { expires_at: "2031-01-01T00:00:00Z" },
    { timeout_action: "allow" },
    { merged_ask: true },
  ]) {
    assert.equal(isCurrentRequest(detail, { ...detail, ...changed }, now), false);
  }
  assert.equal(requestSummary(detail), "sample.test:443");
  assert.equal(requestSummary({ ...detail, targets: [{ host: "sample.test" }] }), "sample.test:*");
  assert.equal(
    isCurrentRequest({ ...row, decision_source: "rule" }, { ...row, decision_source: "rule", audit: null }, now),
    true,
  );
});

test("batch review omits failed and mismatched reads and bounds concurrency", async () => {
  let active = 0;
  let max = 0;
  const ids = Array.from({ length: 12 }, (_, i) => i + 1);
  const res = await readApprovals(ids, async (id) => {
    active++;
    max = Math.max(active, max);
    await Promise.resolve();
    active--;
    if (id === 2) throw new Error("offline");
    return { ...detail, id: id === 5 ? 10 : id };
  });
  assert.equal(res.size, 10);
  assert.equal(res.has(2), false);
  assert.equal(res.has(5), false);
  assert.equal(max, 4);
});

test("lost receipt reconciles the sent chunk and keeps later ids unsent", async () => {
  const ids = Array.from({ length: 201 }, (_, i) => i + 1);
  const sizes = [];
  const { receipts, sandboxNote } = await submitApprovals(
    ids,
    "allowed",
    async (chunk) => {
      sizes.push(chunk.length);
      if (chunk[0] === 101) throw new Error("lost");
      return { results: chunk.map((id) => ({ id, ok: true })), sandbox_egress_note: "review" };
    },
    async (id) => {
      if (id === 102) throw new Error("offline");
      if (id === 103) return { ...detail, id, status: "timeout", effective_action: "deny" };
      if (id === 104) return { ...detail, id, status: "allowed" };
      return { ...detail, id };
    },
  );
  assert.deepEqual(sizes, [100, 100]);
  assert.equal(receipts.length, 201);
  assert.deepEqual(
    receipts.slice(99, 104).map((r) => r.outcome),
    ["saved", "pending", "unknown", "settled", "settled"],
  );
  assert.equal(receipts[102].action, "deny");
  assert.equal(receipts[200].outcome, "unsent");
  assert.equal(sandboxNote, true);
});

test("a partial response is reconciled without resending any decision", async () => {
  const reads = [];
  const { receipts } = await submitApprovals(
    [1, 2, 3],
    "denied",
    async () => ({
      results: [
        { id: 1, ok: true },
        { id: 2, ok: false, error: "changed" },
      ],
    }),
    async (id) => {
      reads.push(id);
      return { ...detail, id, status: id === 3 ? "allowed" : "pending" };
    },
  );
  assert.deepEqual(reads, [2, 3]);
  assert.deepEqual(
    receipts.map((r) => r.outcome),
    ["saved", "pending", "settled"],
  );
  assert.equal(receipts[2].status, "allowed");
});
test("a minimal list projection permits inspection but cannot override a changed row version", () => {
  const listed = { ...row, targets: [{ host: "sample.test", port: 443 }], review_revision: "10" };
  assert.equal(isCurrentRequest(listed, { ...detail, review_revision: "10" }, now), true);
  assert.equal(isCurrentRequest(listed, { ...detail, review_revision: "11" }, now), false);
  assert.equal(
    isCurrentRequest(listed, { ...detail, review_revision: "10", targets: [{ host: "other.test", port: 443 }] }, now),
    false,
  );
});
