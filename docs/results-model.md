# Unified Results model

One result record is one `findings` row. Classification happens at agent report
time, not in the AI briefing curator; `briefing_cards` is kept for the legacy
briefing views but is no longer the source of truth for kind or state.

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
`finding_id` / `finding_node_id` on a hit. `force_register` bypasses the check.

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
| `status=risk_accepted` | `accepted` |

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
`title` falls back to `vulnclass`; `target`/`provider` come from a
confirmed/limited briefing card, else `result_meta`, else empty — never
fabricated. `tags` is always an array. `updated_at` uses `findings.created_at`
(no new timestamp column).

## Report contract

`report_finding` classifies at report time and stores one row per result; the
agent binds traffic (`bind_finding_traffic` / `traffic_refs`) and writes one
`update_finding_report` report. Reports do not carry curator fields such as
`value` or `confidence`.
