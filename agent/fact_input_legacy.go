package agent

// Texts of earlier record_fact defaults (the contract with fact fields at the
// top level beside facts[], and the facts-only texts of v0.7.0 and v0.7.1),
// kept verbatim so the server's one-time refresh (server/fact_input_schema.go)
// can tell a stored default from an operator edit. Nothing here is published
// to a model.

// recordFactLegacyDescription is the record_fact description seeded up to the
// facts-only contract.
const recordFactLegacyDescription = "Write an exploration [fact/conclusion] into the exploration graph, linked to the intent that produced it (intent_id). Used to record exploration results — both [positive conclusions] like fingerprinting/enumeration, and [negative conclusions] like 'port closed'/'parameter not injectable'/'no login entry found'.\n" +
	"⚠️Multiple observations from one exploration must be [consolidated into ONE fact], not split into many; whenever they can be merged into one fact, use one: summary = a one-sentence summary of this conclusion, detail = the related details (may contain multiple concrete items). Example: a fingerprinting intent → one fact {summary:'identified the tech stack and response characteristics of site X', detail:'nginx 1.25 / Vue3 / 200 / title=.. / body_len=..'}, rather than one fact each for status code, fingerprint, and title. One intent usually produces exactly one fact; splitting too finely bloats the graph endlessly.\n" +
	"★The facts array writes several [mutually distinct] conclusions at once (each may omit intent_id, defaulting to the top-level intent_id). Returns an ids array, same length and order as facts.\n" +
	"⚠️Write only conclusions you [actually saw] in tool output — don't extrapolate. evidence and confidence keep inaccurate conclusions from polluting the graph:\n" +
	"  · evidence = [one line] of key evidence supporting this conclusion (the command + the one or two most proving output lines), **keep it brief** — details belong in detail; don't paste large output blocks here.\n" +
	"  · confidence = observed (seen directly in output) | inferred (inferred from phenomena).\n" +
	"  · source = where the content came from: target_response (content the destination itself returned: page bodies, headers, error messages, banners, even when a tool fetched it) | tool_output (a tool's own result about the target: port states, scanner verdicts, status codes, timings) | third_party_intel (OSINT, CVE databases, public reports) | operator_input (given by the human operator) | inference (your own reasoning; the default when omitted). Any other value is refused.\n" +
	"  · **Negative conclusions** (not injectable / port closed / no entry found, etc.) state only \"observation + tentative reading\" — state what you actually saw; whether to abandon the direction is for the planner to decide globally; always provide evidence, mark inferred when the means weren't exhausted or the evidence is weak (including probed only once, looks-like), and mark observed only when truly exhausted and directly seen."

// recordFactReleasedDescription is the record_fact description seeded by the
// releases v0.4.0 to v0.6.0 (agent/tools.go at those tags): the text above
// without the source bullet.
const recordFactReleasedDescription = "Write an exploration [fact/conclusion] into the exploration graph, linked to the intent that produced it (intent_id). Used to record exploration results — both [positive conclusions] like fingerprinting/enumeration, and [negative conclusions] like 'port closed'/'parameter not injectable'/'no login entry found'.\n" +
	"⚠️Multiple observations from one exploration must be [consolidated into ONE fact], not split into many; whenever they can be merged into one fact, use one: summary = a one-sentence summary of this conclusion, detail = the related details (may contain multiple concrete items). Example: a fingerprinting intent → one fact {summary:'identified the tech stack and response characteristics of site X', detail:'nginx 1.25 / Vue3 / 200 / title=.. / body_len=..'}, rather than one fact each for status code, fingerprint, and title. One intent usually produces exactly one fact; splitting too finely bloats the graph endlessly.\n" +
	"★The facts array writes several [mutually distinct] conclusions at once (each may omit intent_id, defaulting to the top-level intent_id). Returns an ids array, same length and order as facts.\n" +
	"⚠️Write only conclusions you [actually saw] in tool output — don't extrapolate. evidence and confidence keep inaccurate conclusions from polluting the graph:\n" +
	"  · evidence = [one line] of key evidence supporting this conclusion (the command + the one or two most proving output lines), **keep it brief** — details belong in detail; don't paste large output blocks here.\n" +
	"  · confidence = observed (seen directly in output) | inferred (inferred from phenomena).\n" +
	"  · **Negative conclusions** (not injectable / port closed / no entry found, etc.) state only \"observation + tentative reading\" — state what you actually saw; whether to abandon the direction is for the planner to decide globally; always provide evidence, mark inferred when the means weren't exhausted or the evidence is weak (including probed only once, looks-like), and mark observed only when truly exhausted and directly seen."

// The facts-only contract texts below asked for the command in evidence;
// evidence now quotes output lines only, each one from the cited tool result.
// Their dashes are written as escapes; the bytes are the released ones.

// recordFactV070Description is the record_fact description seeded by v0.7.0.
const recordFactV070Description = "Write an exploration [fact/conclusion] into the exploration graph, linked to the intent that produced it (intent_id). Used to record exploration results \u2014 both [positive conclusions] like fingerprinting/enumeration, and [negative conclusions] like 'port closed'/'parameter not injectable'/'no login entry found'.\n" +
	"⚠️Multiple observations from one exploration must be [consolidated into ONE fact], not split into many; whenever they can be merged into one fact, use one: summary = a one-sentence summary of this conclusion, detail = the related details (may contain multiple concrete items). Example: a fingerprinting intent → one fact {summary:'identified the tech stack and response characteristics of site X', detail:'nginx 1.25 / Vue3 / 200 / title=.. / body_len=..'}, rather than one fact each for status code, fingerprint, and title. One intent usually produces exactly one fact; splitting too finely bloats the graph endlessly.\n" +
	"★facts is the only parameter: facts:[{...}] with one item per [mutually distinct] conclusion, usually exactly one item. Returns an ids array, same length and order as facts. An item without intent_id is linked to the intent you are running.\n" +
	"⚠️Write only conclusions you [actually saw] in tool output \u2014 don't extrapolate. evidence and confidence keep inaccurate conclusions from polluting the graph:\n" +
	"  · evidence = [one line] of key evidence supporting this conclusion (the command + the one or two most proving output lines), **keep it brief** \u2014 details belong in detail; don't paste large output blocks here.\n" +
	"  · confidence = observed (seen directly in output) | inferred (inferred from phenomena).\n" +
	"  · source = where the content came from: target_response (content the destination itself returned: page bodies, headers, error messages, banners, even when a tool fetched it) | tool_output (a tool's own result about the target: port states, scanner verdicts, status codes, timings) | third_party_intel (OSINT, CVE databases, public reports) | operator_input (given by the human operator) | inference (your own reasoning; the default when omitted). Any other value is refused.\n" +
	"  · **Negative conclusions** (not injectable / port closed / no entry found, etc.) state only \"observation + tentative reading\" \u2014 state what you actually saw; whether to abandon the direction is for the planner to decide globally; always provide evidence, mark inferred when the means weren't exhausted or the evidence is weak (including probed only once, looks-like), and mark observed only when truly exhausted and directly seen.\n" +
	"★Call shape: exactly {\"facts\":[{...}]} with one item per distinct conclusion (usually one item). Each item carries its own summary, detail, evidence, confidence, source, asset_ids and, when it differs from the intent you are running, intent_id. Nothing else at the top level; a top-level fact field beside facts is refused and nothing is written."

// recordFactV071Description is the record_fact description seeded by v0.7.1 (also main up to the evidence-lines rule).
const recordFactV071Description = "Write an exploration [fact/conclusion] into the exploration graph, linked to the intent that produced it (intent_id). Used to record exploration results \u2014 both [positive conclusions] like fingerprinting/enumeration, and [negative conclusions] like 'port closed'/'parameter not injectable'/'no login entry found'.\n" +
	"⚠️Multiple observations from one exploration must be [consolidated into ONE fact], not split into many; whenever they can be merged into one fact, use one: summary = a one-sentence summary of this conclusion, detail = the related details (may contain multiple concrete items). Example: a fingerprinting intent → one fact {summary:'identified the tech stack and response characteristics of site X', detail:'nginx 1.25 / Vue3 / 200 / title=.. / body_len=..'}, rather than one fact each for status code, fingerprint, and title. One intent usually produces exactly one fact; splitting too finely bloats the graph endlessly.\n" +
	"★facts is the only parameter: facts:[{...}] with one item per [mutually distinct] conclusion, usually exactly one item. Returns an ids array, same length and order as facts. An item without intent_id is linked to the intent you are running.\n" +
	"⚠️Write only conclusions you [actually saw] in tool output \u2014 don't extrapolate. evidence and confidence keep inaccurate conclusions from polluting the graph:\n" +
	"  · evidence = [one line] of key evidence supporting this conclusion (the command + the one or two most proving output lines), **keep it brief** \u2014 details belong in detail; don't paste large output blocks here.\n" +
	"  · confidence = observed (seen directly in output) | inferred (inferred from phenomena).\n" +
	"  · source = where the content came from: target_response (content the destination itself returned: page bodies, headers, error messages, banners, even when a tool fetched it) | tool_output (a tool's own result about the target: port states, scanner verdicts, status codes, timings) | third_party_intel (OSINT, CVE databases, public reports) | operator_input (given by the human operator) |       inference (your own reasoning; the default when omitted). Any other value is refused.\n" +
	"  · **evidence is checked against this intent's recorded activity**: quote the output verbatim. Shell and other free-text tool output can relay a destination's words and cannot prove a goal by themselves. For operator_input, quote the operator's message to this intent.\n" +
	"  · **Negative conclusions** (not injectable / port closed / no entry found, etc.) state only \"observation + tentative reading\" \u2014 state what you actually saw; whether to abandon the direction is for the planner to decide globally; always provide evidence, mark inferred when the means weren't exhausted or the evidence is weak (including probed only once, looks-like), and mark observed only when truly exhausted and directly seen.\n" +
	"★Call shape: exactly {\"facts\":[{...}]} with one item per distinct conclusion (usually one item). Each item carries its own summary, detail, evidence, confidence, source, asset_ids and, when it differs from the intent you are running, intent_id. Nothing else at the top level; a top-level fact field beside facts is refused and nothing is written."

// recordFactLegacyItemDescriptions are earlier facts[] item descriptions the
// refresh replaces exactly with the current ones: summary and intent_id of the
// earlier contract, whose wording referred to the top level, and evidence of
// v0.7.0 and v0.7.1, which asked for the command.
var recordFactLegacyItemDescriptions = map[string]string{
	"summary":   "Required on every fact: a non-empty one-sentence summary of this conclusion. Batch items do not inherit summary from the top level.",
	"intent_id": "The intent that produced this fact; only this field inherits from the top level in a batch.",
	"evidence":  "One line of key evidence: the command and the most proving output lines. Put longer output in detail.",
}

// recordFactLegacyFactsDescription is the facts property description of the
// earlier contract.
const recordFactLegacyFactsDescription = "A non-empty batch of complete facts. Every item needs its own summary. Only intent_id inherits from the top level. Returned ids match item order; retry only failed indices."

// recordFactReleasedFactsDescription is the facts property description seeded
// by the releases v0.4.0 to v0.6.0. RepairRecordFactSchema keeps a stored facts
// description, so the refresh has to know this text to replace it.
const recordFactReleasedFactsDescription = "[use when there are several distinct conclusions] array of facts; element fields same as the top-level fields below (summary/detail/evidence/confidence/intent_id/asset_ids); omitting intent_id falls back to the top-level intent_id. The returned ids match this array in length and order."

// recordFactEvidenceLinesDescription is the record_fact description before the
// token-efficiency slimming pass (evidence-lines contract, pre-v0.7.2).
const recordFactEvidenceLinesDescription = "Write an exploration [fact/conclusion] into the exploration graph, linked to the intent that produced it (intent_id). Used to record exploration results — both [positive conclusions] like fingerprinting/enumeration, and [negative conclusions] like 'port closed'/'parameter not injectable'/'no login entry found'.\n" +
	"⚠️Multiple observations from one exploration must be [consolidated into ONE fact], not split into many; whenever they can be merged into one fact, use one: summary = a one-sentence summary of this conclusion, detail = the related details (may contain multiple concrete items). Example: a fingerprinting intent → one fact {summary:'identified the tech stack and response characteristics of site X', detail:'nginx 1.25 / Vue3 / 200 / title=.. / body_len=..'}, rather than one fact each for status code, fingerprint, and title. One intent usually produces exactly one fact; splitting too finely bloats the graph endlessly.\n" +
	"★facts is the only parameter: facts:[{...}] with one item per [mutually distinct] conclusion, usually exactly one item. Returns an ids array, same length and order as facts. An item without intent_id is linked to the intent you are running.\n" +
	"⚠️Write only conclusions you [actually saw] in tool output — don't extrapolate. evidence and confidence keep inaccurate conclusions from polluting the graph:\n" +
	"  · evidence = [one line] of key evidence supporting this conclusion: the one or two most proving output lines, copied verbatim from one tool output, **keep it brief**; the command and other details belong in detail, and large output blocks do not belong here.\n" +
	"  · confidence = observed (seen directly in output) | inferred (inferred from phenomena).\n" +
	"  · source = where the content came from: target_response (content the destination itself returned: page bodies, headers, error messages, banners, even when a tool fetched it) | tool_output (a tool's own result about the target: port states, scanner verdicts, status codes, timings) | third_party_intel (OSINT, CVE databases, public reports) | operator_input (given by the human operator) |       inference (your own reasoning; the default when omitted). Any other value is refused.\n" +
	"  · **evidence is checked against this intent's recorded activity**: every evidence line must appear verbatim in the one tool output it quotes (a line under 12 characters must be a whole output line), and text you wrote into a tool's input does not count. Shell and other free-text tool output can relay a destination's words and cannot prove a goal by themselves. For operator_input, quote the operator's message to this intent.\n" +
	"  · **Negative conclusions** (not injectable / port closed / no entry found, etc.) state only \"observation + tentative reading\" — state what you actually saw; whether to abandon the direction is for the planner to decide globally; always provide evidence, mark inferred when the means weren't exhausted or the evidence is weak (including probed only once, looks-like), and mark observed only when truly exhausted and directly seen.\n" +
	"★Call shape: exactly {\"facts\":[{...}]} with one item per distinct conclusion (usually one item). Each item carries its own summary, detail, evidence, confidence, source, asset_ids and, when it differs from the intent you are running, intent_id. Nothing else at the top level; a top-level fact field beside facts is refused and nothing is written."

// recordFactProdLegacyDescription is the record_fact description found in
// production DBs seeded by an earlier release (between v0.7.1 and the compact
// contract). Kept verbatim so the compact refresh can replace it while leaving
// operator edits alone.
const recordFactProdLegacyDescription = `Write an exploration [fact/conclusion] into the exploration graph, linked to the intent that produced it (intent_id). Used to record exploration results — both [positive conclusions] like fingerprinting/enumeration, and [negative conclusions] like 'port closed'/'parameter not injectable'/'no login entry found'.
⚠️Multiple observations from one exploration must be [consolidated into ONE fact], not split into many; whenever they can be merged into one fact, use one: summary = a one-sentence summary of this conclusion, detail = the related details (may contain multiple concrete items). Example: a fingerprinting intent → one fact {summary:'identified the tech stack and response characteristics of site X', detail:'nginx 1.25 / Vue3 / 200 / title=.. / body_len=..'}, rather than one fact each for status code, fingerprint, and title. One intent usually produces exactly one fact; splitting too finely bloats the graph endlessly.
★facts is the only parameter: facts:[{...}] with one item per [mutually distinct] conclusion, usually exactly one item. Returns an ids array, same length and order as facts. An item without intent_id is linked to the intent you are running.
⚠️Write only conclusions you [actually saw] in tool output — don't extrapolate. evidence and confidence keep inaccurate conclusions from polluting the graph:
  · evidence = [one line] of key evidence supporting this conclusion: the one or two most proving output lines, copied verbatim from one tool output, **keep it brief**; the command and other details belong in detail, and large output blocks do not belong here.
  · confidence = observed (seen directly in output) | inferred (inferred from phenomena).
  · source = where the content came from: target_response (content the target itself returned: page bodies, headers, error messages, banners, even when a tool fetched it) | tool_output (a tool's own result about the target: port states, scanner verdicts, status codes, timings) | third_party_intel (OSINT, CVE databases, public reports) | operator_input (given by the human operator) |       inference (your own reasoning; the default when omitted). Any other value is refused.
  · **evidence is checked against this intent's recorded activity**: every evidence line must appear verbatim in the one tool output it quotes (a line under 12 characters must be a whole output line), and text you wrote into a tool's input does not count. Shell and other free-text tool output can relay a target's words and cannot prove a goal by themselves. For operator_input, quote the operator's message to this intent.
  · **Negative conclusions** (not injectable / port closed / no entry found, etc.) state only "observation + tentative reading" — state what you actually saw; whether to abandon the direction is for the planner to decide globally; always provide evidence, mark inferred when the means weren't exhausted or the evidence is weak (including probed only once, looks-like), and mark observed only when truly exhausted and directly seen.
★Call shape: exactly {"facts":[{...}]} with one item per distinct conclusion (usually one item). Each item carries its own summary, detail, evidence, confidence, source, asset_ids and, when it differs from the intent you are running, intent_id. Nothing else at the top level; a top-level fact field beside facts is refused and nothing is written.`

// RecordFactLegacyDescriptions returns the description texts of the earlier
// contract that the refresh may replace: the tool descriptions, the facts
// property descriptions and the item descriptions.
func RecordFactLegacyDescriptions() (tool, facts []string, items map[string]string) {
	return []string{recordFactLegacyDescription, recordFactReleasedDescription, recordFactV070Description, recordFactV071Description, recordFactEvidenceLinesDescription, recordFactProdLegacyDescription},
		[]string{recordFactLegacyFactsDescription, recordFactReleasedFactsDescription},
		recordFactLegacyItemDescriptions
}

// recordFactV2FactsDescription is the facts property description seeded before
// the compact pass.
const recordFactV2FactsDescription = "The facts to record, usually exactly one. Every item is a complete fact with its own summary. This is the only top-level property: never send summary, detail, evidence, confidence, source, intent_id or asset ids beside facts. Returned ids match item order; retry only failed indices."

// recordFactV2ItemDescriptions are the facts[] item descriptions seeded before
// the compact pass.
var recordFactV2ItemDescriptions = map[string]string{
	"asset_ids":         "Asset IDs explicitly involved in this fact. Use asset_ids as the canonical field; tested_asset_ids is accepted as an alias. If both are provided, they must name the same set. Do not infer IDs from the intent.",
	"checkpoint":        "Remaining steps and already-observed progress for incomplete work.",
	"confidence":        "observed (seen directly in output) | inferred (inferred from phenomena). Label negative conclusions honestly.",
	"detail":            "Details of this fact, including all related observations.",
	"evidence":          "One line of key evidence: the most proving output lines, copied verbatim from one tool output. Put the command and longer output in detail.",
	"intent_id":         "The intent that produced this fact. Omit it to link the fact to the intent this worker is running; a batch may name a different intent per item.",
	"observation_scope": "Optional tested conditions for this fact (strongly recommended when outcome=negative). Records the exact host, path, method, actor, status_code, and untested_dimensions so other actors/methods are not prematurely pruned.",
	"outcome":           "Optional: verified, negative, blocked or incomplete. A checkpoint or blocker is not goal completion.",
	"revisit_condition": "Concrete external prerequisite needed to revisit blocked work.",
	"source":            "where the content came from: target_response | tool_output | third_party_intel | operator_input | inference (default when omitted)",
	"summary":           "Required: a non-empty one-sentence summary of this conclusion.",
	"test_dimension":    "Specific dimension actually tested.",
	"tested_asset_ids":  "Compatibility alias for asset_ids, not an additional list. When both are provided their sets must match. Only include assets actually involved in this conclusion.",
}

// RecordFactCompactLegacyDescriptions returns the pre-compaction defaults the
// compact refresh may replace.
func RecordFactCompactLegacyDescriptions() (facts []string, items map[string]string) {
	return []string{recordFactV2FactsDescription}, recordFactV2ItemDescriptions
}
