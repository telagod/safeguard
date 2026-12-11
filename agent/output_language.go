package agent

import (
	"strings"

	"github.com/telagod/safeguard/db"
	"github.com/telagod/safeguard/lang"
)

const outputLanguageHeader = "[Output language policy: "

func isReportRole(agentKey string) bool {
	return agentKey == "reporter" || agentKey == db.FindingRetestAgentKey || agentKey == db.LootVerifierAgentKey
}

func effectiveAgentLanguage(agentKey string) string {
	if isReportRole(agentKey) {
		return lang.CurrentReport()
	}
	return lang.CurrentProcess()
}

// outputLanguageBlock returns the code-owned output-language directive appended
// to an agent's system prompt. When runtime language configuration has not been
// applied (!lang.Configured()), it returns "" so existing prompt tests remain
// byte-identical.
func outputLanguageBlock(agentKey string) string {
	if !lang.Configured() {
		return ""
	}
	code := effectiveAgentLanguage(agentKey)
	label := lang.PromptName(code)

	var b strings.Builder
	b.WriteString("\n\n")
	b.WriteString(outputLanguageHeader)
	b.WriteString(label)
	b.WriteString(`. Operator setting — overrides any earlier language instruction (such as "Write in English" or "Reply concisely in English") in this prompt.]`)
	b.WriteByte('\n')

	switch agentKey {
	case "reporter":
		b.WriteString("Write the complete detailed Markdown report passed to update_finding_report and your final confirmation reply in ")
		b.WriteString(label)
		b.WriteString(".\n")
		if code == lang.ZhCN {
			b.WriteString("Use localized Markdown section headings matching the report template: ## 漏洞概述, ## 危害影响, ## 量化影响, ## 影响范围, ## 复现步骤, ## 证据链, ## PoC, ## 根因分析, ## 修复建议 (keeping all mandatory sections intact).\n")
		} else if code != lang.EN {
			b.WriteString("Translate the 9 standard Markdown section headings (Overview, Impact, Measured impact, Affected scope, Reproduction steps, Evidence, PoC, Root cause analysis, Remediation) naturally into ")
			b.WriteString(label)
			b.WriteString(" while keeping all mandatory sections intact.\n")
		}
		b.WriteString("Keep raw HTTP requests/responses, command lines, payloads, code blocks, URLs, credentials/tokens, CVE/CWE IDs, and traffic binding IDs strictly verbatim.")
	case db.FindingRetestAgentKey:
		b.WriteString(`Keep the verdict parameter passed to record_finding_retest_result strictly one of "reproduced", "fixed", or "inconclusive".` + "\n")
		b.WriteString("Write the summary, Markdown evidence narrative, and all conversation replies in ")
		b.WriteString(label)
		b.WriteString(". Keep raw commands, HTTP messages, payloads, and URLs strictly verbatim.")
	case db.LootVerifierAgentKey:
		b.WriteString(`Keep enum/identifier arguments passed to record_loot_verification strictly exact (liveness, value_tier, provider, category, secret_sha16). Keep actual_request, verify_cmd, HTTP status codes, header names, and measured metrics verbatim, and write descriptive billing_tier / notes and your final reply in `)
		b.WriteString(label)
		b.WriteString(".")
	case "compactor":
		b.WriteString("Write the consolidated digest body in ")
		b.WriteString(label)
		b.WriteString(". Keep source node ID citations (e.g. (#12,#28)), endpoints, parameters, and technical identifiers exact.")
	default:
		b.WriteString("Write all natural-language reasoning and progress text, TodoWrite items, decomposed goal and constraint text (set_goals, set_constraints), intent summary strings (add_intent), exploration fact summaries and narrative details (record_fact), asset descriptions (insert_assets), finding name/summary/confidence_rationale/counterevidence fields (report_finding), wrap-up summaries, and user replies in ")
		b.WriteString(label)
		b.WriteString(".\n")
		b.WriteString("Keep tool names, JSON keys, enum literals (severity, source, type, proof_basis, etc.), shell commands, URLs, hostnames, parameter names, payloads, plaintext secrets/tokens, and raw target output excerpts strictly verbatim.")
	}
	return b.String()
}
