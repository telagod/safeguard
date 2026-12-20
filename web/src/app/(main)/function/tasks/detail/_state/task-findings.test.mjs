import { canUpdateTaskFinding, taskFindingHref, taskFindingLists } from "./task-findings.ts";
import assert from "node:assert/strict";
import test from "node:test";

const own = {
  id: "9",
  finding_id: "23",
  task_id: "7",
  ts: "2026-01-02T00:00:00Z",
  severity: "critical",
  status: "confirmed",
};
const inherited = {
  ...own,
  id: "10",
  finding_id: "25",
  task_id: "8",
  source_task_id: "8",
  inherited: true,
  status: "pending",
  severity: "high",
};
const older = { ...own, id: "5", ts: "2026-01-01T00:00:00Z", severity: "low", status: "pending" };
const other = { ...own, id: "4", task_id: "8" };

test("task filters preserve inherited results, exclude other tasks, and keep time ties stable", () => {
  const source = [own, inherited, older, other];
  const desc = taskFindingLists(source, "7", "desc");
  assert.deepEqual(desc.all, [inherited, own, older]);
  assert.deepEqual(desc.pending, [inherited, older]);
  assert.deepEqual(desc.severe, [inherited, own]);
  assert.deepEqual(taskFindingLists(source, "7", "asc").all, [older, inherited, own]);
  assert.deepEqual(source, [own, inherited, older, other]);
});

test("only this task's editable records permit status changes", () => {
  assert.equal(canUpdateTaskFinding(own, "7"), true);
  assert.equal(canUpdateTaskFinding(other, "7"), false);
  assert.equal(canUpdateTaskFinding(inherited, "7"), false);
  assert.equal(canUpdateTaskFinding({ ...own, inherited: true }, "7"), false);
  assert.equal(canUpdateTaskFinding({ ...own, finding_id: undefined }, "7"), false);
});

test("an inherited finding keeps its read-only task context when opened", () => {
  assert.equal(taskFindingHref(own, "7"), "/function/findings/detail?id=23&from_task=7");
  assert.equal(taskFindingHref(inherited, "7"), "/function/findings/detail?id=25&context_task=7&from_task=7");
  assert.equal(taskFindingHref({ ...own, finding_id: undefined }, "7"), undefined);
  assert.equal(taskFindingHref(own, "7&tab=report"), "/function/findings/detail?id=23&from_task=7%26tab%3Dreport");
});
