import { createElement } from "react";

import { renderToStaticMarkup } from "react-dom/server";

import { t } from "@/i18n";
import { assetBasis, evidenceSource } from "@/lib/coverage-evidence";

import { CoverageEvidence } from "./coverage-evidence.tsx";
import { HistoricalScopeSummary } from "./scope-review-dialog.tsx";
import assert from "node:assert/strict";
import test from "node:test";

const assets = {
  approved_local: 5,
  approved_source_only: 2,
  unapproved_only: 2,
  fact_only: 1,
  local_facts_in_approved: 3,
  without_cell: 4,
  missing_exploration: false,
  direct_sources: 1,
  unavailable_sources: 0,
};
const sample = {
  enabled: true,
  scope_rows: 1,
  denominator: 10,
  tested: 10,
  pct: 1,
  local_fact_assets: 4,
  inherited_fact_assets: 6,
  by_type: [],
  gaps: [
    {
      kind: "source_missing",
      surface: "sample.test",
      risk_area: "sample",
      actor: "observer_1",
      vector: "sample-vector",
    },
  ],
  entries: [
    {
      surface: "sample.test",
      risk_area: "sample",
      outcome: "no_issue_found",
      source_status: "missing",
      evidence: "synthetic quote",
    },
  ],
  assessment: {
    assets,
    ledger: { task_linked: 0, missing: 1, unavailable: 0, text_only: 0, none: 0 },
    cells: { unmatched_results: 1, missing_assets: 1, linked_results: 0 },
  },
  completeness: { complete: true },
};

const render = (coverage) => renderToStaticMarkup(createElement(CoverageEvidence, { coverage }));

test("approved local evidence and all registered fact links use separate denominators", () => {
  const html = render(sample);
  assert.match(html, /3 \/ 5/);
  assert.match(html, /10 \/ 10/);
  assert.doesNotMatch(html, /100%/);
  for (const value of [
    t("Run completed. Coverage may be partial."),
    t("Reported clean · not independently verified"),
    t("Approved assets without a tracking cell"),
    t("Results without a matching record"),
    t("Cells with missing assets"),
    evidenceSource("missing"),
    "observer_1",
    "sample-vector",
    "synthetic quote",
  ])
    assert.ok(html.includes(value), value);
  assert.equal(render({ ...sample, enabled: false }), "");
});

test("inconsistent or missing denominator data does not imply zero, and unavailable sources remain visible", () => {
  assert.equal(assetBasis({ ...sample, denominator: 9 }), undefined);
  assert.equal(assetBasis({ ...sample, assessment: undefined }), undefined);
  assert.equal(assetBasis({ ...sample, assessment: { assets: { ...assets, local_facts_in_approved: 6 } } }), undefined);
  const incomplete = render({
    ...sample,
    assessment: { assets: { ...assets, missing_exploration: true, unavailable_sources: 1 } },
  });
  assert.doesNotMatch(incomplete, /3 \/ 5/);
  assert.ok(incomplete.includes(t("Task or source data is missing. Counts may be incomplete.")));
  for (const key of ["task_linked", "text_only", "missing", "unavailable", "none"])
    assert.notEqual(evidenceSource(key), t("Unknown"));
});

test("preview limits disclose omitted evidence and keep full gap and ledger totals", () => {
  const note =
    "The preview limit hides {entries} evidence records and {gaps} gaps. Totals include them. Filters apply only to the preview.";
  const html = render({ ...sample, entries_omitted: 544, gaps_omitted: 782, omission_reason: "preview_limit" });
  assert.ok(html.includes(t(note, { entries: 544, gaps: 782 })));
  assert.ok(html.includes(t("Coverage gaps: {count}", { count: 783 })));
  assert.ok(html.includes(`${t("Evidence records")} · 545`));
  const onlyGaps = render({ ...sample, gaps_omitted: 3, omission_reason: "preview_limit" });
  assert.ok(onlyGaps.includes(t(note, { entries: 0, gaps: 3 })));
  assert.ok(!render(sample).includes(t(note, { entries: 0, gaps: 0 })));
});

test("large evidence lists and frozen snapshots render at most one page", () => {
  const entries = Array.from({ length: 2000 }, (_, n) => ({ ...sample.entries[0], surface: "sample-" + n + ".test" }));
  const html = render({ ...sample, entries });
  assert.match(html, /sample-11\.test/);
  assert.doesNotMatch(html, /sample-12\.test/);
  assert.match(html, /1–12 \/ 2000/);
  const frozen = entries.map((row) => ({ kind: "domain", value: row.surface, created_at: "2020-08-01" }));
  const review = renderToStaticMarkup(
    createElement(HistoricalScopeSummary, {
      row: { kind: "collection" },
      detail: { original: { reason: "original decision" }, frozen },
    }),
  );
  assert.match(review, /original decision/);
  assert.match(review, /sample-11\.test/);
  assert.doesNotMatch(review, /sample-12\.test/);
});
