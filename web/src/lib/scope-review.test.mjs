import { ApiError, api, PendingRevocationError } from "@/lib/api";
import { matchesScopeSelection, pendingScopeApprovals } from "@/lib/scope-approval";
import { detailMatchesReview, sameReview, scopeReasonBytes } from "@/lib/scope-review";

import assert from "node:assert/strict";
import test from "node:test";

const revision = "9223372036854775806";
const row = {
  task_id: 4,
  id: 11,
  source: "manual",
  kind: "company",
  company_id: 6,
  approved_by_operator: false,
  expanded: true,
  pending_operator_review: true,
  review_hint: "legacy_public",
  review_revision: revision,
};
const frozen = {
  task_id: 4,
  company_id: 6,
  kind: "domain",
  value: "synthetic.test",
  created_at: "2025-01-02T01:01:01Z",
};
const detail = {
  review_revision: revision,
  review_hint: row.review_hint,
  original: { ...row, approved_by_operator: true, expanded: false },
  frozen: [frozen],
};

test("historical and rejected targets stay separate from ordinary approvals, including inherited duplicates", () => {
  for (const change of [{}, { pending_operator_review: false, review_rejected: true }]) {
    const owner = { ...row, ...change };
    const pending = {
      task_id: 8,
      id: 22,
      source: "agent",
      kind: "company",
      company_id: 6,
      approved_by_operator: false,
    };
    assert.deepEqual(pendingScopeApprovals([pending, owner], "4"), []);
    assert.deepEqual(
      pendingScopeApprovals(
        [
          { ...owner, kind: "ip", net: "192.0.2.12" },
          { ...pending, kind: "cidr", net: "192.0.2.12/32" },
        ],
        "4",
      ),
      [],
    );
    assert.deepEqual(
      pendingScopeApprovals(
        [
          { ...owner, kind: "subdomain", domain: "site.test" },
          { ...pending, kind: "root_domain", domain: "SITE.TEST." },
        ],
        "4",
      ),
      [],
    );
    assert.equal(pendingScopeApprovals([owner, { ...pending, company_id: 7 }], "4")[0].rowId, 22);
  }
});

test("review blocks stale revisions, changed targets and frozen rows from other owners", () => {
  assert.ok(sameReview("4", row, { ...row }));
  assert.equal(sameReview("8", row, row), false);
  for (const change of [
    { review_revision: "41" },
    { kind: "collection" },
    { company_id: 7 },
    { task_id: 7 },
    { id: 44 },
    { pending_operator_review: false },
    { approved_by_operator: true },
  ]) {
    assert.equal(sameReview("4", row, { ...row, ...change }), false);
  }
  assert.ok(detailMatchesReview(row, detail));
  assert.ok(detailMatchesReview(row, { ...detail, frozen: [] }));
  for (const change of [
    { original: { ...row, id: 10 } },
    { review_revision: "3" },
    { review_hint: "legacy_model" },
    { frozen: undefined },
    { frozen: [{ ...frozen, company_id: 5 }] },
    { frozen: [{ ...frozen, task_id: 1 }] },
  ]) {
    assert.equal(detailMatchesReview(row, { ...detail, ...change }), false);
  }
  const domain = { ...row, kind: "root_domain", domain: "synthetic.test" };
  assert.equal(detailMatchesReview(domain, { ...detail, original: domain }), false);
  assert.ok(detailMatchesReview(domain, { ...detail, original: domain, frozen: [] }));
});

test("review and subsequent new grants bind one exact revision and count UTF-8 bytes before sending", async (ctx) => {
  const calls = [];
  ctx.mock.method(globalThis, "fetch", async (url, init) => {
    calls.push({ url, init });
    return Response.json({ ok: true });
  });
  const note = "核".repeat(666) + "ab";
  assert.equal(scopeReasonBytes(" " + note + " "), 2000);
  for (const bad of ["", "   ", note + "c"]) {
    assert.throws(() => api.decideTaskScopeReview("4", 11, revision, "approve", bad));
    assert.throws(() => api.grantAfterScopeRejection("4", "company", "6", revision, bad));
  }
  for (const invalid of ["", 0, "0", "01", " 1", 1])
    assert.throws(() => api.decideTaskScopeReview("4", 11, invalid, "reject", "valid"));
  assert.equal(calls.length, 0);
  await api.taskScopeReview("4", 11);
  await api.decideTaskScopeReview("4", 11, revision, "reject", " " + note + " ");
  await api.grantAfterScopeRejection("4", "company", "6", revision, "new decision");
  assert.equal(calls[0].url, "/api/tasks/4/scope/11/review");
  assert.equal(calls[1].url, calls[0].url);
  assert.equal(calls[2].url, "/api/tasks/4/scope");
  for (const call of calls.slice(1)) assert.equal(call.init.headers["If-Match"], JSON.stringify(revision));
  assert.deepEqual(JSON.parse(calls[1].init.body), { decision: "reject", reason: note });
  assert.deepEqual(JSON.parse(calls[2].init.body), {
    kind: "company",
    value: "6",
    grant_after_rejection: true,
    reason: "new decision",
  });
});

test("a saved scope awaiting revocation and an empty frozen intersection are distinct 409 responses", async (ctx) => {
  const stub = ctx.mock.method(globalThis, "fetch", async () =>
    Response.json({ saved: true, revocation_pending: true }, { status: 409 }),
  );
  const submit = () => api.decideTaskScopeReview("4", 11, revision, "approve", "scope inspected");
  await assert.rejects(submit(), PendingRevocationError);
  stub.mock.mockImplementation(async () => Response.json({ error: "empty" }, { status: 409 }));
  await assert.rejects(
    submit(),
    (e) => e instanceof ApiError && !(e instanceof PendingRevocationError) && e.status === 409,
  );
});

test("a newly replaced or relabeled ordinary scope row requires another confirmation", () => {
  const selected = pendingScopeApprovals(
    [
      {
        id: 1,
        kind: "company",
        task_id: 4,
        company_id: 9,
        source: "agent",
        approved_by_operator: false,
        company_name: "Example",
      },
    ],
    "4",
  );
  assert.equal(selected.length, 1);
  assert.ok(matchesScopeSelection(selected, selected));
  for (const changed of [{ rowId: 2 }, { label: "Updated" }, { sourceTaskId: 99 }, { value: "1" }]) {
    assert.equal(matchesScopeSelection(selected, [{ ...selected[0], ...changed }]), false);
  }
  assert.equal(matchesScopeSelection(selected, []), false);
});
