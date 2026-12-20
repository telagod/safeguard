import {
  dispatchDraft,
  dispatchKeys,
  dispatchPatch,
  dispatchReceiptMatches,
  dispatchRepairCandidate,
  dispatchRepairMatches,
  isDispatchRepair,
  isDispatchSnapshot,
} from "./dispatch-settings.ts";
import assert from "node:assert/strict";
import test from "node:test";

const revision = "b".repeat(64);
const saved = {
  dispatch_revision: revision,
  workers: 4,
  worker_scale_mode: "auto",
  worker_auto_min: 2,
  worker_auto_max: 9,
  worker_auto_cpu_high: 80,
  worker_auto_mem_high: 85,
  task_concurrency_enabled: true,
  task_concurrency_limit: 12,
};
const draft = dispatchDraft(saved);

test("missing or damaged limits cannot be replaced with editable defaults", () => {
  assert(isDispatchSnapshot(saved));
  for (const key of [...dispatchKeys, "dispatch_revision"]) {
    assert(!isDispatchSnapshot({ ...saved, [key]: undefined }), key);
  }
  for (const bad of [
    { worker_auto_min: 11 },
    { worker_auto_max: 129 },
    { workers: 0 },
    { workers: 129 },
    { worker_auto_cpu_high: 39 },
    { task_concurrency_limit: 2147483648 },
    { task_concurrency_enabled: 1 },
    { worker_scale_mode: "" },
    { dispatch_revision: " " },
  ]) {
    assert(!isDispatchSnapshot({ ...saved, ...bad }));
  }
});

test("task and worker edits reject stale versions, implicit fallback and integer coercion", () => {
  for (const key of ["tasks", "workers"])
    assert.equal(dispatchPatch(key, { ...draft, revision: "x", limit: "10", max: "10" }, saved), undefined);
  for (const v of ["", "0", " ", "-8", "1.1", "3e1", "0x10", "1 ", "2147483648"]) {
    assert.equal(dispatchPatch("tasks", { ...draft, limit: v }, saved), undefined, v);
    assert.equal(dispatchPatch("workers", { ...draft, mode: "fixed", workers: v }, saved), undefined, v);
  }
  for (const invalid of [
    { min: "10" },
    { max: "1" },
    { max: "129" },
    { cpu: "99" },
    { memory: "39" },
    { cpu: "4e1" },
  ]) {
    assert.equal(dispatchPatch("workers", { ...draft, ...invalid }, saved), undefined);
  }
  assert.equal(dispatchPatch("tasks", draft, saved), undefined);
  assert.equal(dispatchPatch("workers", draft, saved), undefined);
});

test("disabling preserves the stored cap and hidden mode fields never enter the patch", () => {
  assert.deepEqual(dispatchPatch("tasks", { ...draft, enabled: false, limit: "" }, saved), {
    task_concurrency_enabled: false,
    dispatch_revision: revision,
  });
  assert.deepEqual(dispatchPatch("tasks", { ...draft, limit: "2147483647" }, saved), {
    task_concurrency_enabled: true,
    task_concurrency_limit: 2147483647,
    dispatch_revision: revision,
  });
  assert.deepEqual(dispatchPatch("workers", { ...draft, mode: "fixed", workers: "128", max: "" }, saved), {
    worker_scale_mode: "fixed",
    workers: 128,
    dispatch_revision: revision,
  });
  const auto = dispatchPatch(
    "workers",
    { ...draft, min: "1", max: "128", cpu: "40", memory: "98", workers: "" },
    saved,
  );
  assert.deepEqual(auto, {
    worker_scale_mode: "auto",
    worker_auto_min: 1,
    worker_auto_max: 128,
    worker_auto_cpu_high: 40,
    worker_auto_mem_high: 98,
    dispatch_revision: revision,
  });
});

test("receipts have to confirm the full dispatch group and advance its version", () => {
  const patch = dispatchPatch("tasks", { ...draft, limit: "9" }, saved);
  const ok = { ...saved, ...patch, dispatch_revision: "a".repeat(64), unrelated: "allowed" };
  assert(dispatchReceiptMatches(saved, patch, ok));
  for (const bad of [
    { workers: 2 },
    { task_concurrency_limit: 1 },
    { dispatch_revision: revision },
    { worker_auto_cpu_high: undefined },
  ]) {
    assert(!dispatchReceiptMatches(saved, patch, { ...ok, ...bad }));
  }
});

const { dispatch_revision, ...values } = saved;
function broken(...invalid) {
  return {
    repair_revision: "d".repeat(64),
    invalid,
    fields: { ...values, ...Object.fromEntries(invalid.map((key) => [key, null])) },
  };
}
test("repair accepts an explicit list of missing fields and refuses incomplete or ambiguous reviews", () => {
  const view = broken("workers");
  assert(isDispatchRepair(view));
  for (const bad of [
    null,
    {},
    broken(),
    broken("unknown"),
    broken("workers", "workers"),
    { ...view, repair_revision: "  " },
    { ...view, invalid: ["task_concurrency_limit"] },
    { ...view, fields: { ...view.fields, workers: 129 } },
    { ...view, fields: { ...view.fields, worker_scale_mode: undefined } },
    { ...view, fields: { ...view.fields, unrelated: 1 } },
    { ...view, fields: { ...view.fields, worker_auto_min: 15 } },
    { ...view, fields: { ...view.fields, worker_auto_mem_high: "40" } },
  ])
    assert(!isDispatchRepair(bad));
});
test("repair requires all missing values, keeps original valid fields, and checks the returned settings", () => {
  const view = broken("workers", "task_concurrency_enabled", "worker_scale_mode");
  for (const workers of ["", "3.1", "+2", "129", "0", " 7", "1e2"]) {
    assert(
      !dispatchRepairCandidate(view, { workers, task_concurrency_enabled: "true", worker_scale_mode: "fixed" }).values,
    );
  }
  assert(!dispatchRepairCandidate(view, { workers: "3", worker_scale_mode: "fixed" }).values);
  assert(
    !dispatchRepairCandidate(view, { workers: "3", worker_scale_mode: "auto", task_concurrency_enabled: "0" }).values,
  );
  const result = dispatchRepairCandidate(view, {
    workers: "4",
    task_concurrency_enabled: "false",
    worker_scale_mode: "fixed",
    task_concurrency_limit: "7",
  });
  assert.deepEqual(result.values, { ...values, task_concurrency_enabled: false, worker_scale_mode: "fixed" });
  assert(dispatchRepairMatches(result.values, { ...result.values, dispatch_revision }));
  assert(!dispatchRepairMatches(result.values, saved));
  assert(!dispatchRepairMatches(result.values, { ...result.values, dispatch_revision: null }));
});
test("paired automatic limits are checked against each other and any valid stored counterpart", () => {
  const both = broken("worker_auto_min", "worker_auto_max");
  assert(isDispatchRepair(both));
  const swapped = dispatchRepairCandidate(both, { worker_auto_min: "8", worker_auto_max: "4" });
  assert.deepEqual([...swapped.invalid], both.invalid);
  assert.deepEqual(dispatchRepairCandidate(both, { worker_auto_min: "2", worker_auto_max: "9" }).values, values);
  assert(!dispatchRepairCandidate(broken("worker_auto_max"), { worker_auto_max: "1" }).values);
  assert(!dispatchRepairCandidate(broken("worker_auto_min"), { worker_auto_min: "12" }).values);
  const all = broken(...dispatchKeys);
  assert.equal(dispatchRepairCandidate(all, {}).invalid.size, 8);
  assert.deepEqual(
    dispatchRepairCandidate(all, Object.fromEntries(dispatchKeys.map((key) => [key, String(values[key])]))).values,
    values,
  );
});
