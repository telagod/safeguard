# Unified Results model

One result record is one `findings` row. Classification happens at agent report
time on the finding itself. The legacy AI-curated `briefing_cards` table and
curator are retired (migration 0069 drops the table).

## Classification (`findings.result_kind`)

| kind | agent proof | key-specific fields |
|---|---|---|
| `credential` | provider + secret (or exact secret in evidence), origin if known | `provider`, `secret` |
| `access` | target/resource + privilege | `resource`, `privilege` |
| `data` | target + data_type + scope | `resource`, `data_type`, `scope` |
| `vulnerability` | vulnclass + severity + reproducible PoC | `vulnclass`, `severity`, `evidence` |

`result_kind` is stored at report time by `report_finding` (validated against
`credential|access|data|vulnerability`, derived deterministically from
`vulnclass`/`finding_category`/secret extraction when omitted). Legacy
`AddFinding` / `RecordFindingTx` paths derive it with `db.DeriveResultKind`.

Kind-specific extras are stored in `findings.result_meta` (for example `target`,
`provider`, `origin`, `secret_sha16`, `privilege`, `resource`, `data_type`,
`scope`). `result_note`, `result_tags`, `result_marked_by` and `result_marked_at`
hold operator annotations; they are never set by the agent.

## Dedup (`findings.result_key`)

- `credential`: `cred:` + `verifier.SecretSHA16(secret)` when a secret is given
  or extracted from evidence.
- `access`: `access:` + hash of canonical asset ids and/or normalized target
  host+path.
- `data`: `data:` + hash of canonical asset ids/target + `data_type`.
- `vulnerability`: the deterministic `FindingFingerprint`, when non-empty.
- Fallback: `finding:<id>` assigned after insert.

`report_finding` checks live non-deleted findings with the same non-empty key
(skipping dismissed statuses) before inserting, and returns the existing
`finding_id` / `finding_node_id` on a hit. On a duplicate hit the new
observation is merged into that canonical finding instead of being dropped:
`findings.sources` appends a normalized source entry (repeat observations of the
same source bump `seen_count` / `last_seen_at`), `findings.occurrence_count`
increments, new evidence is appended with an observation header (bumping
`evidence_version`), severity can escalate, additional assets are merged, and a
fixed/resolved finding is reopened. The response keeps `duplicate_not_registered`
and adds `aggregated`, `occurrence_count`, `sources`, `evidence_changed` and
`reopened`. `force_register` bypasses the check and inserts a separate row.

## Qualification (`findings.qualification`)

Every finding carries a deterministic multi-level validation verdict:

| qualification | meaning |
|---|---|
| `unverified` | not yet evaluated or a transient verification error |
| `qualified` | passed every gate and counts as usable/confirmed |
| `sealed` | evaluated and below the bar; preserved but excluded from usable loot, briefings, active counts and goal proof |

Credential gate (strict): live (`live`/`limited`) **and** a real callable model
probe (`model_callable: true` from a 1-token chat/generateContent/converse/messages
200, not `/models` alone) **and** observed spend capacity strictly greater than
$5 USD (`spend_capacity_usd`, parsed only from currency-marked observed
balance/credit/limit fields; unknown spend seals with `spend_capacity_unknown`).
Cloud/SaaS credentials require liveness and value tier `P0`/`P1`. Non-credential
findings require reproducible proof (`verification_status=verified`, POE ≥ 3,
bound proof traffic or a deterministic confirmed live probe) and value tier
`P0`/`P1`/`P2`. Revoked/exhausted/rejected outcomes are sealed; transient
unverified/unreachable outcomes stay `unverified`. Sealed live findings receive
`status=sealed`; rejected findings keep `false_positive`. Both `status=sealed`
and `qualification=sealed` are treated as noise/closed everywhere.

The verdict is computed server-side by `verifier.EvaluateQualification` from
observed evidence only — agents pass `spend_capacity_usd`, `spend_evidence`,
`model_callable` and `model_evidence` to `record_loot_verification`, and the
server re-evaluates. Per-key records store `qualification`,
`qualification_reason` and `validation_levels`; `verification_runs.metadata`
carries the same payload.

## State mapping

Evidence state derives from `findings.verification_status`:

| verification_status | evidence_state |
|---|---|
| `verified` | `verified` |
| `false_positive` | `disproven` |
| anything else | `unverified` |

Disposition derives from `(findings.status, findings.report_state)`:

| condition | disposition |
|---|---|
| `report_state=submitted` | `reported` |
| `report_state=accepted` | `accepted` |
| `report_state=rejected` | `rejected` |
| `report_state=duplicate` | `duplicate` |
| `status=pending`/`in_progress` | `open` |
| `status=confirmed` | `confirmed` |
| `status=fixed`/`resolved` | `fixed` |
| `status=false_positive`/`ignored` | `ignored` |
| `status=duplicate` | `duplicate` |
| `status=sealed` | `sealed` (closed) |
| `status=risk_accepted` | `accepted` |

`sources` and `occurrence_count` are returned on each finding row; the list of
findings supports a `qualification` filter (`unverified|qualified|sealed`), and a
sealed row is hidden from the default findings view like other closed noise.

Human PATCH mappings back onto the existing columns (status/report_state
semantics are unchanged). "(kept)" means the current column value is preserved:

| PATCH disposition | status | report_state |
|---|---|---|
| `open` | `pending` | `none` |
| `confirmed` | `confirmed` | `none` |
| `reported` | (kept) | `submitted` |
| `accepted` | (kept) | `accepted` |
| `rejected` | (kept) | `rejected` |
| `fixed` | `fixed` | `none` |
| `ignored` | `ignored` | `none` |
| `duplicate` | `duplicate` | `none` |

Non-report dispositions reset `report_state` to `none` because `report_state`
takes precedence in the derivation; otherwise marking a reported row fixed would
still show as reported.

## API contract

`GET /api/results` (authenticated) accepts `kind`, `state`
(`open|confirmed|reported|closed`), `q`, `task_id`, `include_closed`. It returns
`{"summary":{open,confirmed,reported,closed,total},"results":[...]}`. Summary
counts the requested scope (kind/query/task); state/include_closed only narrow
`results`. Closed states are `accepted`, `rejected`, `fixed`, `ignored`,
`duplicate`; they are hidden unless `include_closed=true` or `state` is set.

`PATCH /api/results/{id}` (authenticated) accepts
`{"disposition","note","tags"}`; every field is optional and omitted fields are
preserved. `marked_by` is the authenticated session subject, or `operator`.

Each result row has exactly these JSON fields: `id`, `finding_id`, `task_id`,
`kind`, `title`, `target`, `provider`, `severity`, `evidence_state`,
`disposition`, `note`, `tags`, `has_report`, `report_updated`, `updated_at`.
`title` falls back to `vulnclass`; `target`/`provider` come from `result_meta`,
else empty — never fabricated. `tags` is always an array. `updated_at` uses `findings.created_at`
(no new timestamp column).

## Report contract

`report_finding` classifies at report time and stores one row per result; the
agent binds traffic (`bind_finding_traffic` / `traffic_refs`) and writes one
`update_finding_report` report.
