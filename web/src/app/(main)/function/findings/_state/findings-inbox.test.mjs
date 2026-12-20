import { findingEvidenceChanged, inboxDestination, inboxIndex, reviewStep } from "./findings-inbox.ts";
import {
  createInitialFindingsPageState,
  FINDING_VIEWS,
  findingsPageReducer,
  linkedFilterChanges,
} from "./findings-page.reducer.ts";
import { reserveFindings } from "./use-finding-writes.ts";
import assert from "node:assert/strict";
import test from "node:test";

const reduce = (...actions) => actions.reduce(findingsPageReducer, createInitialFindingsPageState());
const inbox = { type: "viewChanged", view: "inbox" };
const item = { id: "n1", finding_id: "f1", status: "pending" };
const loaded = [
  { type: "list/loadStarted" },
  { type: "list/loaded", items: [item], total: 23 },
  { type: "list/loadFinished" },
];

test("selection follows stable row IDs on poll and stays near a removed item", () => {
  const selected = { key: "finding:b", index: 1 };
  assert.equal(inboxIndex(["finding:a", "finding:b"], null), 0);
  assert.equal(inboxIndex(["finding:b", "finding:a"], selected), 0);
  assert.equal(inboxIndex(["finding:a", "finding:c"], selected), 1);
  assert.equal(inboxIndex(["finding:a"], selected), 0);
  assert.equal(inboxIndex([], selected), -1);
});

test("triage and quotation matching alone cannot establish independent verification", () => {
  const verified = { ...item, verification_status: "verified" };
  assert.equal(reviewStep(verified), "triage");
  assert.equal(reviewStep({ ...item, status: "confirmed" }), "confirmed");
  assert.equal(reviewStep({ ...item, status: "confirmed", verification_status: "unverified" }), "confirmed");
  assert.equal(reviewStep({ ...verified, status: "confirmed", verification_claim: "quotes_matched" }), "confirmed");
  assert.equal(reviewStep({ ...verified, status: "confirmed" }), "triage");
  assert.equal(reviewStep({ ...item, verification_status: "not_assessed" }), "unassessed");
  assert.equal(reviewStep({ ...item, verification_status: "unverified" }), "review");
  assert.equal(reviewStep(item), "unassessed");
  assert.equal(reviewStep({ ...item, verification_status: "blocked" }), "review");
  assert.equal(reviewStep({ ...verified, verification_claim: "quotes_matched" }), "review");
  assert.equal(reviewStep({ ...verified, verification_claim: "quotes_unconfirmed" }), "review");
  assert.equal(reviewStep({ ...verified, verification_claim: "evidence_changed" }), "changed");
  assert.equal(reviewStep({ ...verified, evidence_version: 3, verification_evidence_version: 2 }), "changed");
  assert.equal(reviewStep({ ...verified, status: "fixed" }), "closed");
});

test("the inbox and table share the page and filters, but never borrow a scoped asset snapshot", () => {
  assert.deepEqual(new Set(FINDING_VIEWS), new Set(["inbox", "flat", "grouped", "asset"]));
  const table = reduce(
    inbox,
    { type: "filterChanged", patch: { status: "pending" } },
    { type: "pagination/pageChanged", page: 2 },
    ...loaded,
    { type: "viewChanged", view: "flat" },
  );
  assert.equal(table.filters.status, "pending");
  assert.equal(table.pagination.page, 2);
  assert.deepEqual(table.flat.items, [item]);
  const asset = findingsPageReducer(table, { type: "viewChanged", view: "asset" });
  const scoped = findingsPageReducer(asset, { type: "assetScopeSelected", scope: "a:7" });
  assert.equal(scoped.flat.loaded, false);
  const back = [...loaded, inbox].reduce(findingsPageReducer, scoped);
  assert.equal(back.flat.loaded, false);
  assert.deepEqual(back.flat.items, []);
});

test("paging hides old results immediately without clearing bulk selection", () => {
  const paged = reduce(
    inbox,
    ...loaded,
    { type: "selectionToggled", ids: ["f1"], checked: true },
    { type: "pagination/pageChanged", page: 2 },
  );
  assert.equal(paged.flat.loaded, false);
  assert.deepEqual(paged.flat.items, []);
  assert.deepEqual([...paged.selection], ["f1"]);
});

test("failed first loads, stale snapshots, and successful empty results are distinct", () => {
  const failed = { type: "list/loadFailed" };
  const first = reduce(inbox, { type: "list/loadStarted" }, failed);
  assert.equal(first.flat.loaded, false);
  assert.equal(first.flatFailed, true);
  const poll = reduce(inbox, ...loaded, failed);
  assert.deepEqual(poll.flat.items, [item]);
  assert.equal(poll.flatFailed, true);
  const empty = reduce(inbox, failed, { type: "list/loaded", items: [], total: 0 }, { type: "list/loadFinished" });
  assert.equal(empty.flatFailed, false);
  assert.equal(empty.flat.loaded, true);
  assert.deepEqual(empty.flat.items, []);
  const grouped = reduce({ type: "groupsLoadFailed" }, { type: "assetTreeLoadFailed" });
  assert.equal(grouped.grouped.loaded, false);
  assert.equal(grouped.grouped.failed, true);
  assert.equal(grouped.asset.tree.loaded, false);
  assert.equal(grouped.asset.tree.failed, true);
});

test("filter changes invalidate group headers, counts, and prior failures", () => {
  const state = reduce(
    { type: "groupsLoaded", groups: [{ task_id: "1" }], groupTotal: 1, findingTotal: 6 },
    { type: "groupsLoadFailed" },
    { type: "filterChanged", patch: { task: "2" } },
  );
  assert.deepEqual(state.grouped.groups, []);
  assert.equal(state.grouped.loaded, false);
  assert.equal(state.grouped.failed, false);
  assert.equal(state.grouped.findingTotal, 0);
});

test("changing company clears all finding data and pending controls", () => {
  const switched = reduce(
    inbox,
    ...loaded,
    { type: "selectionToggled", ids: ["f1"], checked: true },
    { type: "exportOpened" },
    { type: "statsLoaded", stats: { total: 23 } },
    { type: "groupsLoaded", groups: [{ task_id: "1" }], groupTotal: 1, findingTotal: 23 },
    { type: "reportLoaded", key: "finding:f1", text: "report" },
    { type: "retestTargetChanged", finding: item },
    { type: "deepenOpened", finding: item },
    { type: "request/started", key: "bulkUpdate" },
    { type: "companyChanged", company: "2" },
  );
  assert.deepEqual(switched, { ...createInitialFindingsPageState(), view: "inbox", company: "2" });
});

test("saving an older edit cannot close a new edit on the same row", () => {
  const edit = { name: "first", severity: "low", vulnclass: "" };
  const key = "finding:f1";
  const opened = { type: "rowExpanded", key, edit };
  const saved = { type: "editSaved", key, edit };
  assert.equal(reduce(inbox, opened, saved).expandedRow.key, null);
  const pending = reduce(inbox, opened, { type: "editChanged", edit: { ...edit, name: "new" } }, saved);
  assert.equal(pending.expandedRow.edit.name, "new");
});

test("turning a group page hides the old rows, while a poll failure retains them with a warning", () => {
  const group = { type: "groupLoaded", key: "7", items: [item], total: 11, page: 1, pageSize: 10 };
  const next = reduce(group, { type: "groupLoadStarted", key: "7", page: 2, pageSize: 10, replacePage: true });
  assert.deepEqual(next.grouped.findings["7"].items, []);
  assert.equal(next.grouped.findings["7"].loaded, false);
  const failed = reduce(group, { type: "groupLoadFailed", key: "7", page: 1, pageSize: 10 });
  assert.equal(failed.grouped.findings["7"].refreshFailed, true);
  assert.deepEqual(failed.grouped.findings["7"].items, [item]);
});

test("history removes only the task, status or sort that disappeared from the link", () => {
  const empty = { task: "", status: "", sort: "" };
  const linked = { task: "7", status: "pending", sort: "time" };
  assert.deepEqual(linkedFilterChanges(empty, linked), linked);
  assert.equal(linkedFilterChanges(linked, { ...linked }), null);
  assert.deepEqual(linkedFilterChanges(linked, empty), { task: "all", status: "all", sort: "severity" });
  const patch = linkedFilterChanges(linked, { ...linked, task: "" });
  const back = reduce(inbox, { type: "filterChanged", patch: { ...linked, severity: "high" } }, ...loaded, {
    type: "filterChanged",
    patch,
  });
  assert.equal(back.filters.task, "all");
  assert.equal(back.filters.status, "pending");
  assert.equal(back.filters.sort, "time");
  assert.equal(back.filters.severity, "high");
  assert.equal(back.flat.loaded, false);
});

test("keyboard movement starts at the focused row without hijacking preview arrows", () => {
  assert.equal(inboxDestination("ArrowDown", 0, 2), 3);
  assert.equal(inboxDestination("ArrowUp", 4, 0), -1);
  assert.equal(inboxDestination("ArrowDown", 1), null);
  assert.equal(inboxDestination("j", 1), 2);
  assert.equal(inboxDestination("k", 3, 1), 0);
  assert.equal(inboxDestination("Enter", 3, 1), null);
});

test("verification distinguishes disagreement, missing versions and outdated evidence", () => {
  const conflicting = { ...item, status: "confirmed", verification_status: "false_positive" };
  assert.equal(reviewStep(conflicting), "conflict");
  assert.equal(findingEvidenceChanged({ evidence_version: 2 }), false);
  assert.equal(findingEvidenceChanged({ verification_evidence_version: 2 }), false);
  assert.equal(findingEvidenceChanged({ evidence_version: 2, verification_evidence_version: 2 }), false);
  assert.equal(findingEvidenceChanged({ verification_claim: "evidence_changed" }), true);
  assert.equal(reviewStep({ ...conflicting, evidence_version: 1, verification_evidence_version: 0 }), "changed");
});

test("overlapping bulk and row submissions cannot acquire a partial set of IDs", () => {
  const active = new Set();
  assert.equal(reserveFindings(active, ["f1"]), true);
  assert.equal(reserveFindings(active, ["f2", "f1"]), false);
  assert.deepEqual([...active], ["f1"]);
  assert.equal(reserveFindings(active, ["f2", "f3"]), true);
  assert.equal(reserveFindings(active, ["f3"]), false);
});

test("only submitted selections are cleared on success and none on failure", () => {
  const pending = [
    inbox,
    { type: "selectionToggled", ids: ["f1"], checked: true },
    { type: "request/started", key: "bulkUpdate" },
    { type: "pagination/pageChanged", page: 2 },
    { type: "selectionToggled", ids: ["f2"], checked: true },
  ];
  const finished = { type: "request/finished", key: "bulkUpdate" };
  assert.deepEqual([...reduce(...pending, finished).selection], ["f1", "f2"]);
  const done = reduce(...pending, { type: "selectionToggled", ids: ["f1"], checked: false }, finished);
  assert.deepEqual([...done.selection], ["f2"]);
});

test("a saved decision applies to matching snapshots and cannot double-count a removal after a poll", () => {
  const group = { type: "groupLoaded", key: "7", items: [item], total: 11, page: 1, pageSize: 10 };
  const saved = { type: "decisionSaved", ids: ["f1"], patch: { status: "confirmed" } };
  const result = reduce(inbox, ...loaded, group, saved);
  assert.equal(result.flat.items[0].status, "confirmed");
  assert.equal(result.grouped.findings["7"].items[0].status, "confirmed");
  const filter = { type: "filterChanged", patch: { status: "pending" } };
  const filtered = reduce(inbox, filter, ...loaded, group, saved);
  assert.deepEqual(filtered.flat.items, []);
  assert.equal(filtered.flat.total, 22);
  assert.equal(filtered.grouped.findings["7"].total, 10);
  const polled = { type: "list/loaded", items: [{ ...item, finding_id: "f2" }], total: 22 };
  const late = reduce(inbox, filter, ...loaded, polled, saved);
  assert.equal(late.flat.total, 22);
  assert.deepEqual(late.flat.items, polled.items);
});

test("a report update finishing after a filter change follows the new scope", () => {
  const result = reduce(inbox, ...loaded, { type: "filterChanged", patch: { reportState: "none" } }, ...loaded, {
    type: "decisionSaved",
    ids: ["f1"],
    patch: { report_state: "submitted" },
  });
  assert.equal(result.flat.total, 22);
  assert.deepEqual(result.flat.items, []);
});
