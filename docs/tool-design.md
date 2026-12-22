# Tool design and skill coordination

This document records the design rules for SAFEGUARD's agent tools and how they
cooperate with skills. It is based on Anthropic's published guidance:

- [Writing effective tools for agents](https://www.anthropic.com/engineering/writing-tools-for-agents)
- [Equipping agents for the real world with Agent Skills](https://www.anthropic.com/engineering/equipping-agents-for-the-real-world-with-agent-skills)
- [Skill authoring best practices](https://platform.claude.com/docs/en/agents-and-tools/agent-skills/best-practices)

## Core model

- **Tools are capabilities.** A tool is a deterministic action or data access
  (query assets, read traffic, record a fact, run a verifier). Its name, schema,
  and handler live in code; the DB `tools` table only edits the model-facing
  description/schema and per-agent bindings.
- **Skills are procedures.** A skill is a `SKILL.md` (plus optional references
  and scripts) that teaches *when* and *how* to use tools for a class of work:
  API recon, nuclei scans, Ghidra analysis, finding evidence, etc.
- **Skills coordinate tools.** A skill declares the tools it orchestrates in
  frontmatter; loading the skill unlocks the tools it gates and injects the
  declared tool list into the skill guidance message.

## Principles applied

### 1. Progressive disclosure

Only the core tool schemas are sent on every turn. Specialized tools stay bound
to the agent but are **schema-deferred**: their names are withheld from the
model's tool list until the matching skill loads. The model discovers a deferred
tool's schema with `SearchExtraTools` and invokes it with `ExecuteExtraTool`.

Skill-gated tools are declared in the skill's frontmatter:

```yaml
---
name: ghidra
description: "Static reverse engineering ... Use when a task has a compiled artifact ..."
tools: [ghidra]
gated-tools: [ghidra]
---
```

- `tools:` — every catalog tool the skill orchestrates (documentation + the
  `## Tools for this skill` block in the guidance message).
- `gated-tools:` — the subset whose schemas are withheld until the skill loads.
  Must be a subset of `tools:`. Each gated tool has a default agent binding in
  `server/skill_tools.go` (`skillGatedToolDefaultAgents`); the one-time
  `bindSkillGatedToolsV1` migration applies it to existing DBs.

Current gated tools:

| Skill | Gated tools |
|---|---|
| `ghidra` | `ghidra` (action=status\|analyze\|job\|functions\|decompile\|strings\|attack_surface) |
| `bbot-recon` | `ingest_scan_output` |
| `nuclei-scan` | `ingest_scan_output` |
| `api-recon` | `js_harvest`, `wayback_cdx`, `mpa_spider`, `route_extract`, `traffic_blob` |
| `finding-evidence` | `traffic_blob` |
| `gsc-sast` | `mcp_status` |
| `rea` | `mcp_status` |

MCP tools use the same mechanism through the skill's `mcps:` field.

### 2. Skill visibility

- Worker and pentest see the shipped playbooks (they execute them).
- Planner sees the 13 core planning playbooks (finding-evidence, deep-penetration,
  post-exploit-getshell, lateral-movement, business-logic-exploit, api-recon,
  api-security, ai-app-security, ai-key-valuation, bbot-recon, nuclei-scan,
  codeaudit, ghidra) so it can route workers and load one itself; niche
  playbooks stay visible to the executors (worker/pentest).
- Reporter sees `finding-evidence` because it writes finding reports;
  mainagent no longer does (its record/report tools were trimmed).
- `playwright-cli` and `scopesentry` remain opt-in (they need a browser/MCP
  setup).

Defaults are seeded by `builtinSkillVisibility` in `db/db.go` with
`ON CONFLICT DO NOTHING`, so a user's explicit toggle-off is never resurrected.

### 3. Tool descriptions: routing and skill pointers

`agent/tool_hints.go` appends code-owned guidance to the model-facing
description at assembly time (it does not touch DB-edited descriptions):

- **Routing** for overlapping tools, e.g. `record_fact` vs `report_finding` vs
  `emit_lead`, `list_assets` vs `list_untested_assets`, `get_worker_trace` vs
  `search_all_worker_traces` vs `get_worker_output`.
- **Skill pointers** for tools that belong to a procedure. The skill line is
  appended only when the skill is visible to the calling agent, so an agent is
  never told to load a skill it cannot see.

### 4. One skill listing surface

The skill list is rendered once, in the system prompt (`SkillRoutingBlock`,
budget 8000 chars, descriptions clipped at 220 runes). The `Skill` meta-tool's
own description is kept short and no longer repeats the listing, avoiding
paying for the same metadata twice.

### 5. Tool RAG counts visible tools

`applyToolRAG`'s auto threshold counts only tools whose schemas are actually
loaded (deferred tools excluded). A lean catalog with a few deferred tools is
not projected.

### 6. Default bindings stay lean

`agent.DefaultToolBindingTrim()` removes specialized or zero-usage tools from
default bindings (they remain in the catalog and can be bound manually in the
UI). Skill-gated tools are intentionally *not* trimmed: they stay bound and are
deferred until their skill loads.

## Adding a tool or skill

Checklist:

1. **Tool**: define it in code with a name that says what it does and a
   description that includes when to use it and when to use a neighbour instead.
   Seed it into the `tools` table. Add a routing/skill hint in
   `agent/tool_hints.go` if it overlaps another tool or belongs to a skill.
2. **Skill**: write `SKILL.md` with a third-person description that states
   *what it does and when to use it* (concrete trigger terms). Add `tools:` for
   the tools it orchestrates. If a tool is specialized and only useful through
   the skill, add it to `gated-tools:` and to `skillGatedToolDefaultAgents`.
3. **Bindings**: add the gated tool to the default agents in
   `agent/toolcatalog.go` (built-in) or `seedOrchestrationTools` (host tool),
   and to `skillGatedToolDefaultAgents`.
4. **Tests**: `server/skill_tools_test.go` validates that shipped skills only
   reference real tools and that every gated tool has a default binding;
   `server/skill_gating_test.go` covers deferral and unlock.

## Audit snapshot (production, 30 days before this change)

- 103 catalog tools; 53 built-in domain tools, 50 host tools.
- Default bindings after the trim pass: worker 34, planner 31, auto 26,
  mainagent 23, pentest 14, reporter 14, loot_verifier 4, goals 2, retester 2.
- Skill calls: 438 total; `ai-key-valuation` 238 and `api-recon` 189 dominated;
  `finding-evidence` was called once despite being the core evidence contract.
- Planner had no skills visible; reporter had none.
- Several tools with zero or near-zero calls remained bound (e.g. `ghidra_*`,
  `ingest_*`, `js_harvest`, `mpa_spider`, `route_extract`).

## Platform tool consolidation

The six create/update platform tools were consolidated into three action-enum
tools (fewer, higher-level tools; one tool per workflow):

| Old tools | New tool | Actions |
|---|---|---|
| `create_skill`, `update_skill_file` | `manage_skill` | `create`, `write_file` |
| `create_custom_tool`, `update_custom_tool` | `manage_custom_tool` | `create`, `update` |
| `create_mcp`, `update_mcp` | `manage_mcp` | `create`, `update` |
| `delegate_agent`, `delegate_parallel` | `delegate` | `tasks` array (1-4; 2+ run in parallel) |
| `ghidra_status`, `ghidra_analyze`, `ghidra_job`, `ghidra_functions`, `ghidra_decompile`, `ghidra_strings`, `ghidra_attack_surface` | `ghidra` | `status`, `analyze`, `job`, `functions`, `decompile`, `strings`, `attack_surface` |
| `traffic_signals`, `traffic_ai_surface` | `traffic_analyze` | `mode: signals\|ai_surface` |
| `list_loot_funnel`, `list_finding_loot` | `list_loot` | optional `finding_id` / `secret_sha16` |
| `ingest_bbot`, `ingest_scan_output` | `ingest_scan_output` | `format: nmap-xml\|nuclei-jsonl\|httpx-jsonl\|ffuf-json\|bbot-jsonl` |

- `consolidatePlatformToolsV1`, `consolidateDelegateToolsV1`,
  `consolidateGhidraToolsV1`, `consolidateTrafficToolsV1`,
  `consolidateLootToolsV1`, and `consolidateIngestToolsV1` (server migrations) copy bindings from the old rows
  to the new tools and delete the old rows; new rows are seeded by
  `seedOrchestrationTools` / `BuiltinToolSeeds` / `seedLootVerifierAgent` with
  their default bindings.
- The persistence approval rules (`intercept/persistence.go`,
  `db/intercept_persistence_seed.go`) cover the new `manage_*` names and keep
  the legacy names listed so a re-enabled/aliased old tool still needs approval.
  `seedPersistenceApprovalRulesV2` widens existing built-in rules only when
  their pattern is still the V1 default (operator edits survive).
- `manage_skill` is in `intercept.noTargetTools` (like the old skill tools);
  `manage_custom_tool` / `manage_mcp` remain target-scanned.
- The Auto prompt is refreshed once via `builtin_prompt_refresh_v6`.

## Naming convention

New tools use a resource/verb prefix and an explicit `action` enum when one
workflow has several modes:

- `manage_<resource>` for platform administration (`manage_skill`,
  `manage_custom_tool`, `manage_mcp`).
- `traffic_*`, `ghidra_*`, `loot_*` for existing namespaced families.
- Prefer one tool per workflow over thin create/update/list wrappers; existing
  heavily-used keys are not renamed to avoid breaking prompts, skills, and
  historical `tool_usage` rows.

## Evaluation and guardrails

- `tool_usage` and `skill_usage` ledgers record every call (agent, task,
  intent, tool/skill) without arguments or output. `tool_usage.is_error`
  (migration 0060) records whether the call returned an error result or
  failed/panicked; `tool_usage.error_kind` (migration 0062) adds a coarse
  category (validation / permission / network / internal / timeout / canceled /
  tool), so audits can report error rates and causes without storing content.
- `GET /api/tools/audit?days=30` returns the tool-design baseline: per-agent
  bound/visible/deferred counts, unused visible/deferred tools in the window,
  per-tool calls/errors/error rate/error kinds, skill usage, and missing-skill
  gaps. The Tools page renders a compact version of this audit.
- `GET /api/tasks/{id}/tool-audit` returns the task-level tool selection view:
  per tool/agent calls, errors, error kinds, and totals for one task.
- Tools carry code-owned `category` metadata (`asset`, `finding`, `graph`,
  `traffic`, `loot`, `credential`, `recon`, `analysis`, `platform`, `lease`,
  `custom`, `other`); the Tools page shows category badges and a category
  filter.
- `/api/tools` and `/api/skills` expose the all-time call aggregates.
- `server/tool_design_test.go` enforces catalog invariants: action enums +
  descriptions on consolidated tools, unique host tool keys, non-empty
  descriptions.
- `server/skill_tools_test.go` enforces that shipped skills only reference real
  tools and that every gated tool has a default binding.
- `server/skill_gating_test.go` covers deferral, unlock, and the declared-tools
  guidance block.
- `db/intercept_persistence_seed_test.go` covers the V2 approval-rule upgrade
  and preserves operator edits.

## Mainagent / pentest trim

- **mainagent** (human interface): 23 → 17 bound (all visible). Removed
  write/asset/OSINT tools it does not use (`record_fact`, `report_finding`,
  `insert_assets`, `list_agents`, `network_access`, `add_task_scope`,
  `list_untested_assets`, `emit_lead`, `update_finding_intel`); bound the
  `get_task_blackboard`, `list_loot`, and `trigger_loot_verify` tools its prompt
  references; disabled `finding-evidence` for mainagent because the tools that
  skill orchestrates are no longer bound.
- **pentest** (solo assessment): 18 → 13 bound (visible 11 → 7). Removed
  `list_companies`, `list_task_credentials`, `run_verifier`, `shodan_query`;
  kept the skill-gated tools (`ghidra`, `ingest_scan_output`, `js_harvest`,
  `mpa_spider`, `route_extract`, `wayback_cdx`) because they are
  schema-deferred and unlocked by the skills pentest can see.
- One-shot migration: `trimMainPentestToolsV1` (applies the same trim map to
  existing DBs, adds the mainagent loot/blackboard bindings, disables
  `finding-evidence` for mainagent).

## Worker trim

- **worker**: visible schemas 31 → 29 by moving `traffic_blob` (0 calls in
  30 days; behind `finding-evidence` / `api-recon`) and `mcp_status` (13 calls;
  behind `gsc-sast` / `rea`) to skill-gated deferred tools. Both stay bound and
  are unlocked by loading the matching skill. After the `ingest_bbot`
  consolidation worker has 37 bound tools (29 visible + 8 deferred). All other
  worker tools are either actively used or are skill-gated deferred tools, so no
  further safe removal was found.

## Other agents trim

- **auto** (orchestrator): 22 → 19 bound. Removed `generate_action_report`,
  `list_agents`, and `get_finding_traffic` (not referenced by its prompt; the
  delegation tool is unbound). The auto prompt was aligned with the actual
  bindings: removed stale references to `get_task_worker_trace`, `list_assets`,
  `insert_assets`, `add_company_scope`, and `delete_assets_by_host`.
- **reporter**: 14 → 13 bound. Removed `generate_action_report` (0 calls; the
  briefing is generated through the API/UI, not by the report agent).
- **planner**: 30 → 29 bound. Removed `wait_for_lease` (1 call; the planner has
  `lease_status`/`kill_work`, the worker keeps `wait_for_lease`).
- **worker / loot_verifier / goals / retester**: no safe trim — every bound
  tool is used or is one of the skill-gated/deferred tools.
- One-shot migration: `trimOtherAgentsV1`; prompt refresh bumped to
  `builtin_prompt_refresh_v6`.
- Planner skill visibility was narrowed to the 13 core planning playbooks
  (`trimPlannerSkillsV1`), reducing its routing block; niche playbooks remain
  visible to worker/pentest.
- Low-frequency defaults trimmed (`trimLowFreqToolsV1`): planner
  `record_capability` / `add_task_scope`, auto `list_llm_profiles`; `kill_work`
  stays because the planner prompt depends on it for stopping off-track work.

## Context and prompt optimizations

- **record_fact compact contract**: the pre-compaction description/schema item
  descriptions (including the production legacy description) are replaced once
  by `refreshRecordFactCompact` (`tool_schema_refresh_record_fact_compact_v1`);
  operator edits survive. This cuts the largest worker tool from ~7.4k to
  ~4.5k characters.
- **Tool RAG short-circuit**: `projectTools` returns the full catalog without
  BM25 scoring when every non-core tool already fits in `k`, so auto mode is a
  cheap no-op on lean catalogs.
- **Skill guidance filtering**: `## Tools for this skill` only lists tools
  actually bound to the calling agent (DB binding check), so a skill never
  points the model at a tool it cannot call.
- **Prompt alignment**: worker and pentest prompts no longer reference
  unbound tools; `traffic_blob` is described as skill-gated and
  `traffic_messages` as opt-in.

## Deploy resilience

- `tasks.pause_cause` (migration 0061) records why a task was paused
  (`paused_by_user`, `paused_by_orchestrator`, `sandbox_unavailable`,
  `proxy_unavailable`, ...). `ApplyTaskPauseWithCause` persists it; resume
  clears it.
- On startup `autoResumeInterruptedTasks` resumes only tasks paused by
  `sandbox_unavailable` / `proxy_unavailable` after the platform health checks
  pass. Operator pauses are never auto-resumed.

## Evaluation baseline (production, 30 days)

The audit endpoint is the baseline for future tool-design changes. A snapshot
is recorded after each deploy; compare the same window (or a longer one) before
and after a change:

- `agents[].visible` vs `agents[].bound`: how many schemas each agent actually
  loads after skill-gating.
- `agents[].unused_bound`: bound tools with zero calls in the window — trim or
  gate candidates.
- `tools[].error_rate`: highest-error tools — description/schema/error-message
  candidates.
- `skills` / `missing_skills`: which playbooks are used and which names agents
  wished existed.

Snapshot after the consolidation deploy (`0.7.1-701-gb09923c7`, 30-day window;
`is_error` was added in this deploy, so historical rows read as 0 errors and
error rates become meaningful from the next calls onward):

| Agent | Bound | Unused in 30d |
|---|---:|---:|
| worker | 38 | 5 |
| planner | 30 | 1 |
| auto | 22 | 5 |
| mainagent | 23 | 20 |
| pentest | 18 | 12 |
| reporter | 14 | 2 |
| loot_verifier | 3 | 1 |

Top tools by calls: `submit_intent_handoff` 15,026; `record_coverage` 14,656;
`traffic_search` 12,659; `shodan_query` 9,780; `list_assets` 4,701;
`get_task_worker_trace` 4,437; `network_access` 4,339; `record_fact` 4,036.

Skills: `ai-key-valuation` 238, `api-recon` 189; the remaining eight used
skills were called 1–3 times each. `mainagent` and `pentest` have the largest
unused-bound sets — the next trim candidates.

## Capability depth (2026-12)

### Worker toolchain parity

`Dockerfile.worker` now carries the pinned web-scanner toolchain that the
skills and prompts already referenced: `nuclei` (with the baked template set at
`/opt/nuclei-templates`), `sqlmap`, `katana`, `dalfox`, `subfinder`, `httpx`,
`ffuf`, and the bundled wordlists at `/opt/wordlists`. Versions and SHA-256
digests are pinned in the Dockerfile and smoke-tested at build time. The worker
still runs as uid 10001 with a read-only rootfs, dropped capabilities, and the
per-task egress proxy; `bbot`, Node/npm, `playwright-cli`, Impacket, Hashcat,
Hydra, and John remain outside the stock worker and are called out in the
skills that need them.

### Specialist skills

Eight new skills extend domain depth and are bound to worker/pentest/planner
where appropriate:

| Skill | Focus |
|---|---|
| `active-directory` | Kerberos, LDAP/SMB, ADCS, delegation, ACL paths, credential reuse |
| `cloud-security` | AWS/Azure/GCP metadata, key verification, IAM mapping, storage exposure |
| `kubernetes-container` | API/RBAC, kubelet/etcd, service-account tokens, container escape triage |
| `browser-exploitation` | DOM/reflected/stored XSS, CSRF, clickjacking, postMessage, CORS, OAuth |
| `mobile-security` | APK/IPA/HAP unpacking, manifest/plist review, secrets, deep links, WebView |
| `exploit-dev` | Deterministic PoC development, filter/WAF bypass, crash triage |
| `c2-pivoting` | Persistent sessions, listeners, SSH/SOCKS pivots, cleanup |
| `ci-cd-supply-chain` | CI/CD workflow injection, secret exposure, dependency/artifact integrity |

`code-informed-pentest` adds a source-map workflow: the bundled
`scripts/build_source_map.py` extracts routes, sinks, auth middleware, secrets,
and dependency manifests, then the agent turns them into hypotheses, verifies
them live, and reconciles static vs dynamic results.

### Evidence-backed attack paths

Migration `0063_attack_path_edges.sql` adds `attack_path_edges` (task,
exploration, from/to kind+id, relation `enables|requires|proves|leads_to`,
evidence refs, confidence, status `hypothesis|evidence_backed|refuted`).
`record_attack_edge` writes edges; `list_attack_paths` and the task
`GET /api/tasks/{id}/attack-paths` endpoint derive chains up to four edges and
mark a chain `evidence_backed` only when every edge is evidence-backed.
`graph_overview` includes the top derived paths. Task archives include the new
table.

### PoC runtime and cross-task memory

- `poc_run` runs a small Python/Bash PoC inside the isolated worker sandbox,
  saves the script in the intent work directory, and returns structured output
  (`exit_code`, `stdout`, `stderr`, `timed_out`, `duration_ms`). It requires
  `SAFEGUARD_SANDBOX=required` and never falls back to local execution.
- Migration `0064_task_memories.sql` adds `task_memories` with PostgreSQL
  full-text search. `memory_search` and `memory_record` are scoped to the
  task's companies plus generic memories; multi-company tasks must pass
  `company_id`. Provenance ids are stored without task/finding FKs so archive
  compaction never rewrites cross-task memory.
- `scripts/ci/safeguard_ci.py` runs a task through the existing API, waits,
  exports SARIF, and exits 1 when findings at or above the severity gate exist.
  `--verified-only` restricts the gate to confirmed/verified findings.

### Observability and benchmark metrics

- `observability` records spans for `planner.round`, `worker.intent`,
  `tool.*`, and `llm.stream`/`llm.complete`. Enable with `SAFEGUARD_TRACE=1`
  (in-process ring buffer, `GET /api/system/traces`), `SAFEGUARD_TRACE_FILE`
  (JSONL), and/or `SAFEGUARD_OTEL_ENDPOINT` (OTLP/HTTP JSON).
- The L3 benchmark runner now reports EthiBench-style `recall`, `precision`,
  `f1`, `f0_5`, `severity_score`, `cwe_coverage`, and detected/missed
  ground-truth IDs alongside the existing gate scores.

## Future work

- Add a task-level evaluation harness that records tool-selection accuracy per
  agent on representative tasks, so description/hint changes are measured
  rather than guessed.
- Consider consolidating the remaining specialized families after usage data
  justifies it (e.g. `traffic_messages` into `traffic_get`), always with a
  binding-copy migration and legacy approval coverage.
- Add a dedicated UI view for attack paths and cross-task memory; the APIs and
  agent tools are in place.
- Optional full-worker image (`Dockerfile.worker-full`, `safeguard-worker-full`)
  is available for bbot, Impacket, Hashcat/Hydra/John, and Node/Playwright; see
  `docs/SANDBOX.md`.
