# RSI lesson history and withdrawal

A lesson records an earlier disposition, its cue, the derived action and at least
one source. A finding or retest can change after extraction. Each read checks
the current source before counting it as support. A support count alone cannot
establish that the conclusion is correct.

The evidence requirement follows the harness2 Library (Google Research,
Apache-2.0, arXiv 2610.14224). The wider taxonomy of gains comes from the
awesome-rsi list (lobehub).

## Modes

The task runtime checks `SAFEGUARD_RSI_LESSONS` on each request attempt,
including retries that reuse a cached task bundle.

| Value | Behavior |
| --- | --- |
| unset or `off` | Skip new selection and usage logging. Historical filtering remains active. |
| `shadow` | Select candidates and record the selection for review. |
| `inject` | Record candidates, recheck the selected rows, and append the resulting block to the current planner or worker request only if it still matches. |

Selection, recording or recheck failures suppress the new block. A failed
history check blocks the outgoing request when previous generated material
needs review. The distinction matters because omitting a new block would
still leave earlier copies in the request.

## Extraction and withdrawal

Extraction runs when a task reaches `done`, `failed` or `timeout`, after
a disposition change (including bulk changes), and after a completed
retest. The existing backfill endpoint is
`POST /api/tasks/{id}/lessons/extract`.

| Source | Kind | Text derived from the source |
| --- | --- | --- |
| Finding marked `confirmed`, `resolved` or `fixed` | positive | Recorded class and finding summary |
| Latest completed retest with verdict `reproduced` for such a finding | positive | Retest outcome, class and summary |
| Finding marked `false_positive`, `duplicate`, `ignored` or `risk_accepted` | negative | Finding summary and prior disposition |
| Latest completed retest with verdict `fixed` or `inconclusive` for a positive finding | caution | Retest outcome and class |

Only completed retests carrying a verdict qualify. Pending and in-progress
findings yield no new support. Their former disposition no longer matches
during selection. The action is limited to 320 Unicode characters. Negative
actions reserve space for the disposition suffix.

Each live `(lesson_id, source_kind, source_id)` is unique. Repeating an
unchanged extraction leaves the support count unchanged. A changed binding
preserves the earlier evidence row with `withdrawn_at` set. The new row
records a digest of the source revision, derived content, evidence detail,
category and company. Migration 0049 leaves legacy rows without that digest
in history until extraction can check the current source.

A reversed disposition withdraws support from the opposite kind. A negative
disposition also withdraws positive retests and cautions. A different negative
disposition replaces the previous negative wording. The latest withdrawal is
tracked separately for each source and lesson kind. A later negative row
cannot clear a manual withdrawal of a positive row, and the same rule
applies in reverse.

Only a withdrawal recorded as a disposition change permits a later reversal
to create fresh support automatically. Unknown and manual withdrawals remain
in force. Reconfirmation leaves the original withdrawal timestamp intact.
A lesson retires when withdrawal removes its last live support. A retired
lesson with live evidence stays retired. Support from other valid sources
continues to count independently.

## Scope and selection

The source and target tasks must still be present and outside the archive.
The source category, current approved company, finding revision and latest
completed retest are checked when selecting each support. Changing scope
cannot turn a company-specific source into a generic one.

- A generic support requires a source with no company scope rows at all.
  A pending or revoked company row on that source blocks generic reuse.
- A company-specific support requires one approved source company and a
  matching approved target company. Multiple approved companies on the
  source prevent new support. Withdrawal processing still runs.
- A target with no approved company can see only generic lessons. A target
  with approved companies can see only lessons of those companies.
- Category-specific lessons must match the target category. Results favor
  matching scopes, then positive, negative and caution lessons, then higher
  support and newer lesson IDs.

`GET /api/tasks/{id}/lessons` returns up to 50 visible lessons and a preview
of the rendered block. Each lesson contains up to 24 valid details in
`evidence`. The full number of currently valid supports is in `support`.
`evidence_omitted` counts additional valid details and is absent when zero.
The response count covers the returned page.

The block uses up to eight candidates, up to four details per candidate,
and a combined limit of 1,800 Unicode characters. Whole entries that do not
fit are left out. Derived text is enclosed in a system-generated data frame
and is treated as prior evidence requiring review.

## Outgoing history and audit

The runtime filters a copy of each outgoing request. It removes recognizable
lesson frames and legacy sections in every mode. It checks generated history,
including the compactor's internally generated summaries, for verbatim actions
previously recorded in `inject` mode for this task. The history check reads
all prior actions in batches of up to 256. A failed batch stops delivery,
including failures after earlier batches succeeded. Retired lessons remain
part of this check. Shadow-only observations do not add actions to it.

Stored messages, evidence history and existing exports retain their original
text. Ordinary direct operator input is preserved. Copies of recognizable
system frames are handled as frames. Already dispatched requests, paraphrases,
unattributed copies and changes after the final recheck fall outside the
withdrawal guarantee.

`rsi_lesson_usage` records preparation once per task, lesson and mode.
It cannot establish transmission, receipt, adoption or a causal effect on
a task outcome.
