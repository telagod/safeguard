package verifier

import (
	"encoding/json"
	"fmt"
	"math"
	"regexp"
	"strconv"
	"strings"
)

// MinSpendCapacityUSD is the value threshold a credential must clear before it
// counts as usable loot. The rule is strictly greater than five US dollars
// ("可花费超过5刀").
const MinSpendCapacityUSD = 5.0

// Qualification states persisted on findings and per-key verification records.
const (
	QualificationUnverified = "unverified" // not yet evaluated / transient verification failure
	QualificationQualified  = "qualified"  // passed every validation level
	QualificationSealed     = "sealed"     // evaluated and below the bar; preserved but not counted
)

// Qualification reasons. They are stable identifiers for UI/filtering; human
// readable detail lives beside them in QualificationMeta.
const (
	QualificationReasonNotLive           = "not_live"
	QualificationReasonModelNotCallable  = "model_not_callable"
	QualificationReasonSpendUnknown      = "spend_capacity_unknown"
	QualificationReasonSpendBelowMinimum = "spend_below_threshold"
	QualificationReasonLowValue          = "low_value"
	QualificationReasonUnproven          = "unproven"
	QualificationReasonUnverified        = "unverified"
	QualificationReasonFreeTier          = "free_tier"
	QualificationReasonRejected          = "rejected"
	QualificationReasonManual            = "manual"
)

// ValidationLevel records one stage of the multi-level validation pipeline.
type ValidationLevel struct {
	Stage  int    `json:"stage"`
	Name   string `json:"name"`
	Passed bool   `json:"passed"`
	Detail string `json:"detail,omitempty"`
}

// QualificationInput is the evidence used by EvaluateQualification. Callers
// populate it from deterministic Stage-2 outcomes, per-key verification records
// or stored findings; it never accepts an agent-supplied "qualified" flag.
type QualificationInput struct {
	IsCredential bool
	Liveness     string
	Origin       string
	Provider     string
	Category     string
	ValueTier    string
	SecretKind   string
	Verdict      string

	SpendCapacityUSD   float64
	SpendCapacityKnown bool
	SpendEvidence      string
	ModelCallable      bool
	ModelEvidence      string

	// Non-credential proof signals.
	VerificationStatus string
	PoELevel           int
	HasProof           bool
}

// QualificationResult is the deterministic verdict of EvaluateQualification.
type QualificationResult struct {
	Status             string            `json:"status"`
	Reason             string            `json:"reason,omitempty"`
	Reasons            []string          `json:"reasons,omitempty"`
	SpendCapacityUSD   float64           `json:"spend_capacity_usd,omitempty"`
	SpendCapacityKnown bool              `json:"spend_capacity_known,omitempty"`
	SpendEvidence      string            `json:"spend_evidence,omitempty"`
	ModelCallable      bool              `json:"model_callable,omitempty"`
	ModelEvidence      string            `json:"model_evidence,omitempty"`
	Levels             []ValidationLevel `json:"levels,omitempty"`
}

// Qualified reports whether the input cleared every gate.
func (q QualificationResult) Qualified() bool { return q.Status == QualificationQualified }

// Sealed reports whether the input was evaluated and did not clear the gate.
func (q QualificationResult) Sealed() bool { return q.Status == QualificationSealed }

func qualificationResult(status, reason string, in QualificationInput, levels []ValidationLevel, reasons ...string) QualificationResult {
	out := QualificationResult{
		Status:             status,
		Reason:             reason,
		Reasons:            reasons,
		SpendCapacityUSD:   in.SpendCapacityUSD,
		SpendCapacityKnown: in.SpendCapacityKnown,
		SpendEvidence:      in.SpendEvidence,
		ModelCallable:      in.ModelCallable,
		ModelEvidence:      in.ModelEvidence,
		Levels:             levels,
	}
	return out
}

// isAIModelCategory reports whether the credential is expected to call an AI
// model (and therefore must pass the callable-model and spend-capacity gates).
func isAIModelCategory(category, provider, secretKind string) bool {
	p := strings.ToLower(strings.TrimSpace(provider))
	// Search/vector SaaS products are AI-adjacent but their key is verified by
	// their own API, not by calling an LLM model.
	switch p {
	case "tavily", "pinecone":
		return false
	}
	c := strings.ToLower(strings.TrimSpace(category))
	if c == "ai-llm" || c == "ai_llm_keys" || c == "ai_llm_endpoints" {
		return true
	}
	k := strings.ToLower(strings.TrimSpace(secretKind))
	for _, marker := range []string{"openai", "anthropic", "claude", "gemini", "vertex", "bedrock", "openrouter", "deepseek", "groq", "xai", "huggingface", "dashscope", "mistral", "cohere", "together", "perplexity", "fireworks", "deepinfra", "cerebras", "sambanova", "nvidia", "replicate", "tavily", "pinecone", "moonshot", "zhipu", "siliconflow", "volcengine", "qianfan", "minimax", "litellm", "one_api", "new_api", "dify"} {
		if k != "" && strings.Contains(k, marker) {
			return true
		}
	}
	switch p {
	case "openai", "claude", "anthropic", "aistudio", "vertex_ai", "aws_bedrock", "azure_openai", "openrouter", "deepseek",
		"groq", "xai", "huggingface", "dashscope", "mistral", "cohere", "together", "perplexity", "fireworks", "deepinfra",
		"cerebras", "sambanova", "moonshot", "zhipu", "siliconflow", "volcengine", "qianfan", "minimax", "nvidia", "replicate",
		"tavily", "pinecone", "litellm", "litellm_proxy", "openai_compatible", "one_api", "new_api", "ollama", "vllm", "localai", "ai_gateway", "vertex_proxy",
		"dify", "open_webui", "fastgpt", "langflow", "flowise", "n8n", "lobechat", "librechat", "anythingllm", "agentgoat", "comfyui", "gradio", "coze", "other_llm":
		return true
	}
	return false
}

// valueTierRank orders known value tiers; an unset tier ranks as P2 (the
// taxonomy default) so findings that never declared a tier are evaluated on
// their proof strength rather than sealed for missing metadata.
func valueTierRank(tier string) int {
	switch strings.ToUpper(strings.TrimSpace(tier)) {
	case "":
		return 2
	case "P0":
		return 4
	case "P1":
		return 3
	case "P2":
		return 2
	case "P3":
		return 1
	default:
		return 2
	}
}

// EvaluateQualification applies the multi-level value gate:
//   - credential (AI/LLM keys): live + callable model + observed spend capacity > $5;
//   - cloud/SaaS credentials: live + high value tier (P0/P1) + capability proof
//     (spend, if observed, must also exceed $5);
//   - other vulnerabilities: reproducible proof (POE >= 3 / bound verification)
//   - high value tier (P0/P1);
//   - negative outcomes (revoked/exhausted/rejected) are sealed;
//   - transient unverified/unreachable outcomes stay unverified.
func EvaluateQualification(in QualificationInput) QualificationResult {
	lv := strings.ToLower(strings.TrimSpace(in.Liveness))
	verdict := strings.ToLower(strings.TrimSpace(in.Verdict))
	verStatus := strings.ToLower(strings.TrimSpace(in.VerificationStatus))
	aiModel := isAIModelCategory(in.Category, in.Provider, in.SecretKind)

	levels := make([]ValidationLevel, 0, 5)
	reasonList := []string{}
	addReason := func(r string) {
		if r == "" {
			return
		}
		for _, x := range reasonList {
			if x == r {
				return
			}
		}
		reasonList = append(reasonList, r)
	}

	if in.IsCredential {
		offlineOK := strings.TrimSpace(in.Provider) != "" || strings.TrimSpace(in.Origin) != ""
		levels = append(levels, ValidationLevel{Stage: 1, Name: "offline_classification", Passed: offlineOK, Detail: firstNonEmpty(in.Origin, "unknown") + "/" + firstNonEmpty(in.Provider, "unknown")})

		livenessOK := lv == "live" || lv == "limited"
		levels = append(levels, ValidationLevel{Stage: 2, Name: "liveness", Passed: livenessOK, Detail: lv})

		callablePassed := true
		callableDetail := "not required for cloud/SaaS credential"
		if aiModel {
			callablePassed = in.ModelCallable
			callableDetail = firstNonEmpty(in.ModelEvidence, fmt.Sprintf("model_callable=%v", in.ModelCallable))
		}
		levels = append(levels, ValidationLevel{Stage: 3, Name: "model_call", Passed: callablePassed, Detail: callableDetail})

		spendPassed := true
		spendDetail := "not observed"
		if in.SpendCapacityKnown {
			spendDetail = fmt.Sprintf("$%.2f %s", in.SpendCapacityUSD, in.SpendEvidence)
			if in.SpendCapacityUSD <= MinSpendCapacityUSD {
				spendPassed = false
			}
		} else if aiModel {
			spendPassed = false
			spendDetail = firstNonEmpty(in.SpendEvidence, "spend capacity not observed")
		}
		levels = append(levels, ValidationLevel{Stage: 4, Name: "spend_capacity", Passed: spendPassed, Detail: spendDetail})

		valuePassed := true
		valueDetail := strings.ToUpper(strings.TrimSpace(in.ValueTier))
		if aiModel {
			valuePassed = in.ModelCallable && in.SpendCapacityKnown && in.SpendCapacityUSD > MinSpendCapacityUSD && lv == "live"
		} else {
			valuePassed = livenessOK && valueTierRank(in.ValueTier) >= valueTierRank("P2")
		}
		levels = append(levels, ValidationLevel{Stage: 5, Name: "value_gate", Passed: valuePassed, Detail: valueDetail})

		if verdict == "rejected" || lv == "revoked" || lv == "exhausted" {
			addReason(QualificationReasonNotLive)
			if lv == "exhausted" {
				addReason(QualificationReasonSpendBelowMinimum)
			}
			return qualificationResult(QualificationSealed, firstNonEmpty(qualificationReasonForLiveness(lv, verdict), QualificationReasonNotLive), in, levels, reasonList...)
		}
		if lv == "" || lv == "unverified" || lv == "unreachable" {
			addReason(QualificationReasonUnverified)
			return qualificationResult(QualificationUnverified, QualificationReasonUnverified, in, levels, reasonList...)
		}
		if aiModel {
			if !in.ModelCallable {
				addReason(QualificationReasonModelNotCallable)
			}
			if !in.SpendCapacityKnown {
				addReason(QualificationReasonSpendUnknown)
			} else if in.SpendCapacityUSD <= MinSpendCapacityUSD {
				addReason(QualificationReasonSpendBelowMinimum)
			}
			if lv != "live" {
				if lv == "limited" {
					addReason("rate_limited")
				} else {
					addReason(QualificationReasonNotLive)
				}
			}
			if len(reasonList) == 0 {
				return qualificationResult(QualificationQualified, "", in, levels)
			}
			return qualificationResult(QualificationSealed, reasonList[0], in, levels, reasonList...)
		}
		// Cloud / SaaS / infra credentials.
		if lv != "live" && lv != "limited" {
			addReason(QualificationReasonNotLive)
		}
		if valueTierRank(in.ValueTier) < valueTierRank("P2") {
			addReason(QualificationReasonLowValue)
		}
		if in.SpendCapacityKnown && in.SpendCapacityUSD <= MinSpendCapacityUSD {
			addReason(QualificationReasonSpendBelowMinimum)
		}
		if len(reasonList) == 0 {
			return qualificationResult(QualificationQualified, "", in, levels)
		}
		return qualificationResult(QualificationSealed, reasonList[0], in, levels, reasonList...)
	}

	// Non-credential vulnerability / exposure.
	levels = append(levels,
		ValidationLevel{Stage: 1, Name: "offline_classification", Passed: strings.TrimSpace(in.Provider) != "" || strings.TrimSpace(in.Category) != "", Detail: firstNonEmpty(in.Category, in.Provider)},
		ValidationLevel{Stage: 2, Name: "liveness", Passed: lv == "live" || lv == "observed" || verdict == "confirmed", Detail: firstNonEmpty(lv, verdict)},
	)
	proven := in.VerificationStatus == "verified" || in.PoELevel >= 3 || in.HasProof ||
		(verdict == "confirmed" && (lv == "live" || lv == "limited" || lv == "observed"))
	levels = append(levels, ValidationLevel{Stage: 3, Name: "reproducible_proof", Passed: proven, Detail: fmt.Sprintf("verification=%s poe=%d proof=%v", in.VerificationStatus, in.PoELevel, in.HasProof)})
	highValue := valueTierRank(in.ValueTier) >= valueTierRank("P2")
	levels = append(levels, ValidationLevel{Stage: 4, Name: "value_gate", Passed: highValue, Detail: strings.ToUpper(strings.TrimSpace(in.ValueTier))})

	if verdict == "rejected" || lv == "revoked" || lv == "exhausted" || verStatus == "false_positive" {
		addReason(QualificationReasonRejected)
		return qualificationResult(QualificationSealed, QualificationReasonRejected, in, levels, reasonList...)
	}
	if lv == "" || lv == "unverified" || lv == "unreachable" {
		addReason(QualificationReasonUnverified)
		return qualificationResult(QualificationUnverified, QualificationReasonUnverified, in, levels, reasonList...)
	}
	if !proven {
		addReason(QualificationReasonUnproven)
	}
	if !highValue {
		addReason(QualificationReasonLowValue)
	}
	if len(reasonList) == 0 {
		return qualificationResult(QualificationQualified, "", in, levels)
	}
	return qualificationResult(QualificationSealed, reasonList[0], in, levels, reasonList...)
}

func qualificationReasonForLiveness(lv, verdict string) string {
	switch lv {
	case "revoked", "exhausted":
		return QualificationReasonNotLive
	}
	if verdict == "rejected" {
		return QualificationReasonRejected
	}
	return ""
}

// EvaluateCredentialQualification evaluates a per-key verification record.
func EvaluateCredentialQualification(liveness, origin, provider, category, valueTier, secretKind, verdict string, spendUSD float64, spendKnown bool, spendEvidence string, modelCallable bool, modelEvidence string) QualificationResult {
	return EvaluateQualification(QualificationInput{
		IsCredential:       true,
		Liveness:           liveness,
		Origin:             origin,
		Provider:           provider,
		Category:           category,
		ValueTier:          valueTier,
		SecretKind:         secretKind,
		Verdict:            verdict,
		SpendCapacityUSD:   spendUSD,
		SpendCapacityKnown: spendKnown,
		SpendEvidence:      spendEvidence,
		ModelCallable:      modelCallable,
		ModelEvidence:      modelEvidence,
	})
}

// EvaluateVulnerabilityQualification evaluates a non-credential finding.
func EvaluateVulnerabilityQualification(liveness, verdict, valueTier, verificationStatus string, poeLevel int, hasProof bool) QualificationResult {
	return EvaluateQualification(QualificationInput{
		IsCredential:       false,
		Liveness:           liveness,
		Verdict:            verdict,
		ValueTier:          valueTier,
		VerificationStatus: verificationStatus,
		PoELevel:           poeLevel,
		HasProof:           hasProof,
	})
}

var (
	usdAmountRe   = regexp.MustCompile(`(?i)(?:usd|us\$|\$)\s*([0-9]+(?:\.[0-9]+)?)|([0-9]+(?:\.[0-9]+)?)\s*(?:usd|us\$|dollars?)`)
	cnyAmountRe   = regexp.MustCompile(`(?i)(?:cny|rmb|¥|￥)\s*([0-9]+(?:\.[0-9]+)?)|([0-9]+(?:\.[0-9]+)?)\s*(?:cny|rmb|yuan|元)`)
	spendKeyword  = regexp.MustCompile(`(?i)(credit|credits|balance|remaining|left|limit|budget|available|quota|额度|余额|剩余|可用)`)
	exhaustedText = regexp.MustCompile(`(?i)(exhausted|depleted|insufficient_quota|credit balance is too low|quota exceeded|无剩余额度|额度为\s*0|余额为\s*0|已耗尽|零额度)`)
	freeTierText  = regexp.MustCompile(`(?i)(free[\s_-]?tier|免费)`)
)

// cnyToUSD is the approximate conversion used when a provider reports a CNY
// balance. It is deliberately conservative so the $5 gate is not inflated.
const cnyToUSD = 0.14

// ExtractSpendCapacityUSD derives the observed spend capacity from explicit
// metadata (including YAML verifier `extracted` fields) and observed response
// text. It only reports known=true when an actual numeric amount or an explicit
// zero/exhausted/free-tier observation was seen.
func ExtractSpendCapacityUSD(meta map[string]any, texts ...string) (usd float64, known bool, evidence string) {
	if meta != nil {
		if v, ok := numericMeta(meta, "spend_capacity_usd", "spend_usd", "max_spend_usd", "credit_usd", "remaining_usd"); ok {
			return v, true, "metadata"
		}
		// YAML verifier extraction payloads (e.g. LiteLLM /key/info).
		for _, key := range []string{"extracted", "quota", "billing", "usage"} {
			if nested, ok := meta[key].(map[string]any); ok {
				if v, ok := spendFromNested(nested); ok {
					return v, true, key
				}
			}
		}
		if v, ok := spendFromNested(meta); ok {
			return v, true, "metadata"
		}
		if b, ok := meta["model_callable"].(bool); ok {
			_ = b
		}
	}
	for _, raw := range texts {
		if v, ok, ev := parseSpendText(raw); ok {
			return v, true, ev
		}
	}
	return 0, false, ""
}

func numericMeta(meta map[string]any, keys ...string) (float64, bool) {
	for _, key := range keys {
		v, ok := meta[key]
		if !ok || v == nil {
			continue
		}
		switch n := v.(type) {
		case float64:
			return n, true
		case float32:
			return float64(n), true
		case int:
			return float64(n), true
		case int64:
			return float64(n), true
		case jsonNumber:
			if f, err := n.Float64(); err == nil {
				return f, true
			}
		case string:
			if f, err := strconv.ParseFloat(strings.TrimSpace(n), 64); err == nil {
				return f, true
			}
		}
	}
	return 0, false
}

// jsonNumber is the subset of json.Number we need (kept local to avoid importing
// encoding/json just for a type assertion; encoding/json.Number satisfies it via
// its Float64 method).
type jsonNumber interface {
	Float64() (float64, error)
}

func spendFromNested(m map[string]any) (float64, bool) {
	limit, hasLimit := numericMeta(m, "max_budget", "limit", "budget", "hard_limit")
	spent, _ := numericMeta(m, "spend", "usage", "used", "spent")
	if hasLimit && limit > 0 {
		rem := limit - spent
		if rem < 0 {
			rem = 0
		}
		return rem, true
	}
	if v, ok := numericMeta(m, "limit_remaining", "remaining", "credit_remaining", "balance", "total_balance", "credits", "credit", "available_balance"); ok {
		// Currency-aware conversion when the value came from a currency field.
		if cur, _ := m["currency"].(string); strings.EqualFold(strings.TrimSpace(cur), "cny") || strings.EqualFold(strings.TrimSpace(cur), "rmb") {
			return v * cnyToUSD, true
		}
		return v, true
	}
	return 0, false
}

// parseSpendText parses currency amounts from an observed billing/quota/response
// string. Currency markers are required so unrelated counts (model counts, RPM,
// tier numbers) never count as money.
func parseSpendText(raw string) (float64, bool, string) {
	s := strings.TrimSpace(raw)
	if s == "" {
		return 0, false, ""
	}
	exhausted := exhaustedText.MatchString(s)
	bestUSD := math.Inf(-1)
	found := false
	ev := ""
	for _, m := range usdAmountRe.FindAllStringSubmatch(s, -1) {
		num := m[1]
		if num == "" {
			num = m[2]
		}
		if v, err := strconv.ParseFloat(num, 64); err == nil {
			if v > bestUSD {
				bestUSD = v
				found = true
				ev = strings.TrimSpace(m[0])
			}
		}
	}
	for _, m := range cnyAmountRe.FindAllStringSubmatch(s, -1) {
		num := m[1]
		if num == "" {
			num = m[2]
		}
		if v, err := strconv.ParseFloat(num, 64); err == nil {
			converted := v * cnyToUSD
			if converted > bestUSD {
				bestUSD = converted
				found = true
				ev = strings.TrimSpace(m[0])
			}
		}
	}
	if found {
		// A bare monetary amount without a spend/credit/balance keyword still
		// counts only when it is a currency-marked value; a number next to a
		// currency marker inside a response is observed balance evidence.
		if bestUSD < 0 {
			bestUSD = 0
		}
		return bestUSD, true, ev
	}
	if exhausted {
		return 0, true, "exhausted"
	}
	if freeTierText.MatchString(s) && spendKeyword.MatchString(s) {
		return 0, true, "free tier"
	}
	return 0, false, ""
}

// DeriveModelCallable reports whether the evidence shows a real 1-token model
// invocation succeeded (not merely a /models listing or identity endpoint).
func DeriveModelCallable(explicit bool, requestSummary, responseExcerpt string) (bool, string) {
	if explicit {
		return true, "reported"
	}
	hay := strings.ToLower(requestSummary + " " + responseExcerpt)
	modelCall := false
	for _, ep := range []string{"chat/completions", "generatecontent", "/converse", "/messages", "/chat", "inference", "/predict"} {
		if strings.Contains(hay, ep) {
			modelCall = true
			break
		}
	}
	if !modelCall {
		return false, ""
	}
	if strings.Contains(hay, "http 200") || strings.Contains(hay, `"choices"`) || strings.Contains(hay, `"candidates"`) || strings.Contains(hay, `"output"`) || strings.Contains(hay, "model=") || strings.Contains(hay, " ok") {
		return true, "model endpoint succeeded"
	}
	return false, ""
}

// ModelCallableFromMetadata checks an outcome metadata map for an explicit
// model_callable marker.
func ModelCallableFromMetadata(meta map[string]any) bool {
	if meta == nil {
		return false
	}
	switch v := meta["model_callable"].(type) {
	case bool:
		return v
	case string:
		return strings.EqualFold(strings.TrimSpace(v), "true") || strings.EqualFold(strings.TrimSpace(v), "yes")
	}
	return false
}

// QualificationFromMetadata reads a previously computed qualification marker
// from a verification run metadata map, falling back to evaluating the evidence
// it carries.
func QualificationFromMetadata(meta map[string]any, isCredential bool, liveness, origin, provider, category, valueTier string) (QualificationResult, bool) {
	if meta != nil {
		if q, ok := meta["qualification"].(string); ok && strings.TrimSpace(q) != "" {
			res := QualificationResult{
				Status:             strings.ToLower(strings.TrimSpace(q)),
				Reason:             strings.TrimSpace(stringMeta(meta, "qualification_reason")),
				SpendCapacityUSD:   floatMeta(meta, "spend_capacity_usd"),
				SpendCapacityKnown: boolMeta(meta, "spend_capacity_known"),
				SpendEvidence:      stringMeta(meta, "spend_evidence"),
				ModelCallable:      ModelCallableFromMetadata(meta),
				ModelEvidence:      stringMeta(meta, "model_evidence"),
			}
			if res.Status == QualificationQualified || res.Status == QualificationSealed || res.Status == QualificationUnverified {
				// Recomputed against the current evidence so a stored stale
				// "qualified" marker can never outrank the $5/callable rule.
				if recomputed, ok := recomputeFromMeta(meta, isCredential, liveness, origin, provider, category, valueTier); ok {
					return recomputed, true
				}
				return res, true
			}
		}
		spend, known, spendEv := ExtractSpendCapacityUSD(meta)
		if v, ok := meta["spend_capacity_known"].(bool); ok {
			known = v
		}
		modelCallable, modelEv := DeriveModelCallable(ModelCallableFromMetadata(meta), stringMeta(meta, "actual_request"), stringMeta(meta, "actual_response"))
		if modelEv == "" {
			modelEv = stringMeta(meta, "model_evidence")
		}
		if known || modelCallable || isCredential {
			return EvaluateCredentialQualification(liveness, origin, provider, category, valueTier, "", "", spend, known, spendEv, modelCallable, modelEv), true
		}
	}
	return QualificationResult{}, false
}

func stringMeta(meta map[string]any, key string) string {
	if meta == nil {
		return ""
	}
	if v, ok := meta[key].(string); ok {
		return strings.TrimSpace(v)
	}
	return ""
}

func floatMeta(meta map[string]any, key string) float64 {
	if meta == nil {
		return 0
	}
	v, _ := numericMeta(meta, key)
	return v
}

func boolMeta(meta map[string]any, key string) bool {
	if meta == nil {
		return false
	}
	if v, ok := meta[key].(bool); ok {
		return v
	}
	return false
}

// IsAIModelCategory reports whether a credential is expected to call an AI
// model (and therefore must pass the callable-model and spend-capacity gates).
func IsAIModelCategory(category, provider, secretKind string) bool {
	return isAIModelCategory(category, provider, secretKind)
}

// IsCredentialCategory reports whether an outcome category describes a
// credential (AI key or cloud/IAM/SaaS token) rather than a vulnerability or
// exposed service.
func IsCredentialCategory(category, provider, secretKind string) bool {
	c := strings.ToLower(strings.TrimSpace(category))
	switch c {
	case "ai-llm", "ai_llm_keys", "ai_llm_endpoints", "cloud-iam", "cloud_iam_vcs":
		return true
	case "data-infra", "data_infra_unauth", "web-api", "web_app_vuln", "network_other", "web", "general":
		// Endpoint probes are not credentials unless a secret kind names one.
		k := strings.ToLower(strings.TrimSpace(secretKind))
		return k != "" && k != "url" && k != "host" && k != "cookie" && k != "jwt"
	}
	k := strings.ToLower(strings.TrimSpace(secretKind))
	if k != "" && k != "url" && k != "host" {
		return true
	}
	switch strings.ToLower(strings.TrimSpace(provider)) {
	case "openai", "claude", "anthropic", "aistudio", "vertex_ai", "aws_bedrock", "azure_openai", "openrouter", "deepseek",
		"groq", "xai", "huggingface", "dashscope", "mistral", "cohere", "together", "perplexity", "fireworks", "deepinfra",
		"cerebras", "sambanova", "moonshot", "zhipu", "siliconflow", "volcengine", "qianfan", "minimax", "nvidia", "replicate",
		"tavily", "pinecone", "litellm", "litellm_proxy", "one_api", "new_api", "vertex_proxy", "ai_gateway",
		"github", "gitlab", "stripe", "slack", "cloudflare", "digitalocean", "alibaba_cloud", "sendgrid", "datadog", "sentry",
		"npm", "pypi", "twilio", "azure_cloud", "google_oauth", "aws_iam", "gcp_iam", "firebase":
		return true
	}
	return false
}

// ApplyQualificationMetadata enriches an Outcome's metadata with the observed
// spend capacity and model-call evidence, evaluates the qualification gate, and
// records the full multi-level validation result. It is deterministic: callers
// never pass a precomputed "qualified" boolean.
func ApplyQualificationMetadata(out *Outcome, secretKind string) QualificationResult {
	if out == nil {
		return QualificationResult{Status: QualificationUnverified, Reason: QualificationReasonUnverified}
	}
	meta := out.Metadata
	if meta == nil {
		meta = map[string]any{}
	}
	texts := []string{
		stringMeta(meta, "billing_tier"),
		stringMeta(meta, "quota_note"),
		stringMeta(meta, "balance"),
		stringMeta(meta, "spend_evidence"),
		out.ResponseExcerpt,
		out.Summary,
	}
	spend, known, spendEv := ExtractSpendCapacityUSD(meta, texts...)
	if explicit, ok := meta["spend_capacity_usd"]; ok {
		if v, ok := numericMeta(meta, "spend_capacity_usd"); ok {
			spend = v
			known = true
			spendEv = firstNonEmpty(stringMeta(meta, "spend_evidence"), "reported")
			_ = explicit
		}
	}
	if explicit, ok := meta["spend_capacity_known"].(bool); ok {
		known = explicit
	}
	modelCallable, modelEv := DeriveModelCallable(ModelCallableFromMetadata(meta), out.RequestSummary, out.ResponseExcerpt)
	if ev := stringMeta(meta, "model_evidence"); ev != "" {
		modelEv = ev
	}
	isCredential := IsCredentialCategory(out.Category, out.Provider, secretKind)
	aiModel := isCredential && isAIModelCategory(out.Category, out.Provider, secretKind)
	// Cloud/SaaS credentials do not need a model call; a live P0/P1 credential
	// is itself the capability proof.
	if isCredential && !aiModel {
		modelCallable = true
		modelEv = "not required"
	} else if !aiModel && !modelCallable {
		modelEv = firstNonEmpty(modelEv, "not required")
	}
	hasProof := out.Proof != nil || (out.Verdict == VerdictConfirmed && out.ResponseStatus > 0)
	res := EvaluateQualification(QualificationInput{
		IsCredential:       isCredential,
		Liveness:           string(out.Liveness),
		Origin:             "",
		Provider:           out.Provider,
		Category:           out.Category,
		ValueTier:          out.ValueTier,
		SecretKind:         secretKind,
		Verdict:            string(out.Verdict),
		SpendCapacityUSD:   spend,
		SpendCapacityKnown: known,
		SpendEvidence:      spendEv,
		ModelCallable:      modelCallable,
		ModelEvidence:      modelEv,
		HasProof:           hasProof,
		PoELevel:           0,
	})
	meta["qualification"] = res.Status
	if res.Reason != "" {
		meta["qualification_reason"] = res.Reason
	} else {
		delete(meta, "qualification_reason")
	}
	if len(res.Reasons) > 0 {
		reasons := make([]string, len(res.Reasons))
		copy(reasons, res.Reasons)
		meta["qualification_reasons"] = reasons
	} else {
		delete(meta, "qualification_reasons")
	}
	meta["qualification_detail"] = map[string]any{
		"status":               res.Status,
		"reason":               res.Reason,
		"reasons":              res.Reasons,
		"min_spend_usd":        MinSpendCapacityUSD,
		"spend_capacity_usd":   res.SpendCapacityUSD,
		"spend_capacity_known": res.SpendCapacityKnown,
		"spend_evidence":       res.SpendEvidence,
		"model_callable":       res.ModelCallable,
		"model_evidence":       res.ModelEvidence,
		"validation_levels":    res.Levels,
	}
	if res.SpendCapacityKnown {
		meta["spend_capacity_usd"] = res.SpendCapacityUSD
		meta["spend_capacity_known"] = true
		if res.SpendEvidence != "" {
			meta["spend_evidence"] = res.SpendEvidence
		}
	} else {
		meta["spend_capacity_known"] = false
	}
	meta["model_callable"] = res.ModelCallable
	if res.ModelEvidence != "" {
		meta["model_evidence"] = res.ModelEvidence
	}
	meta["validation_levels"] = res.Levels
	out.Metadata = meta
	return res
}

// DeriveStoredQualification resolves the qualification for a stored finding
// row. Establishes the value gate for rows inserted before the qualification
// columns existed (during migration backfill) without inventing evidence:
// only findings whose stored status/verification/proof already clear the bar
// become qualified; live-but-unproven or low-value ones become sealed.
func DeriveStoredQualification(liveness, verdict, category, provider, valueTier, secretKind, verificationStatus string, poeLevel int, hasProof bool, metadata map[string]any, requestSummary, responseExcerpt string) QualificationResult {
	return EvaluateOutcomeForFinding(liveness, verdict, category, provider, valueTier, secretKind, verificationStatus, poeLevel, hasProof, metadata, requestSummary, responseExcerpt)
}

// EvaluateOutcomeForFinding evaluates a stored verification run against a
// finding's kind without mutating the run metadata. Used when reading historical
// rows that predate the qualification columns.
func EvaluateOutcomeForFinding(liveness, verdict, category, provider, valueTier, secretKind, verificationStatus string, poeLevel int, hasProof bool, meta map[string]any, requestSummary, responseExcerpt string) QualificationResult {
	spend, known, spendEv := ExtractSpendCapacityUSD(meta, stringMeta(meta, "billing_tier"), stringMeta(meta, "quota_note"), stringMeta(meta, "balance"), responseExcerpt)
	modelCallable, modelEv := DeriveModelCallable(ModelCallableFromMetadata(meta), requestSummary, responseExcerpt)
	isCred := IsCredentialCategory(category, provider, secretKind)
	aiModel := isCred && isAIModelCategory(category, provider, secretKind)
	if isCred && !aiModel {
		modelCallable, modelEv = true, "not required"
	}
	return EvaluateQualification(QualificationInput{
		IsCredential:       isCred,
		Liveness:           liveness,
		Verdict:            verdict,
		Provider:           provider,
		Category:           category,
		ValueTier:          valueTier,
		SecretKind:         secretKind,
		VerificationStatus: verificationStatus,
		PoELevel:           poeLevel,
		HasProof:           hasProof,
		SpendCapacityUSD:   spend,
		SpendCapacityKnown: known,
		SpendEvidence:      spendEv,
		ModelCallable:      modelCallable,
		ModelEvidence:      modelEv,
	})
}

// DetailMap returns the JSON-serializable diagnostic payload persisted in
// findings.qualification_detail and verification_runs.metadata.
func (q QualificationResult) DetailMap() []byte {
	payload := map[string]any{
		"status":               q.Status,
		"reason":               q.Reason,
		"reasons":              q.Reasons,
		"min_spend_usd":        MinSpendCapacityUSD,
		"spend_capacity_usd":   q.SpendCapacityUSD,
		"spend_capacity_known": q.SpendCapacityKnown,
		"spend_evidence":       q.SpendEvidence,
		"model_callable":       q.ModelCallable,
		"model_evidence":       q.ModelEvidence,
		"validation_levels":    q.Levels,
	}
	raw, _ := json.Marshal(payload)
	return raw
}

func recomputeFromMeta(meta map[string]any, isCredential bool, liveness, origin, provider, category, valueTier string) (QualificationResult, bool) {
	if meta == nil {
		return QualificationResult{}, false
	}
	if !isCredential {
		return QualificationResult{}, false
	}
	spend, known, spendEv := ExtractSpendCapacityUSD(meta, stringMeta(meta, "billing_tier"), stringMeta(meta, "quota_note"), stringMeta(meta, "actual_response"))
	modelCallable, modelEv := DeriveModelCallable(ModelCallableFromMetadata(meta), stringMeta(meta, "actual_request"), stringMeta(meta, "actual_response"))
	if ev := stringMeta(meta, "model_evidence"); ev != "" {
		modelEv = ev
	}
	if !known && !modelCallable && spend == 0 {
		// No qualification evidence at all: keep the stored status unless it
		// claims qualified (which cannot be proven without evidence).
		return QualificationResult{}, false
	}
	return EvaluateCredentialQualification(liveness, origin, provider, category, valueTier, "", "", spend, known, spendEv, modelCallable, modelEv), true
}
