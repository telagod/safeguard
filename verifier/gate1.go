package verifier

import (
	"math"
	"net/url"
	"regexp"
	"strconv"
	"strings"
)

var placeholderMarkers = []string{
	"your_api_key", "your-api-key", "your_key_here", "example_key", "example-key",
	"placeholder", "changeme", "replace_me", "replace-with", "dummy_key",
	"fake_key", "test_api_key", "sk-test-1234", "sk-xxxx", "sk-0000",
	"sk-1234567890", "ghp_000000", "aizasy000000", "xxxxxxxx", "00000000",
	"11111111", "abcdefghij", "<api_key>", "<your_key>", "${api_key}", "{{api_key}}",
}

type secretPattern struct {
	kind     string
	category string
	re       *regexp.Regexp
}

var secretPatterns = []secretPattern{
	{kind: "anthropic", category: "ai-llm", re: regexp.MustCompile(`sk-ant-[A-Za-z0-9_\-]{20,}`)},
	{kind: "openrouter", category: "ai-llm", re: regexp.MustCompile(`sk-or-v1-[A-Za-z0-9]{20,}`)},
	{kind: "deepseek", category: "ai-llm", re: regexp.MustCompile(`(?i)deepseek[^\n]{0,80}?(sk-[A-Za-z0-9_\-]{20,})`)},
	{kind: "dashscope", category: "ai-llm", re: regexp.MustCompile(`(?i)(?:dashscope|aliyun|qwen|tongyi|bailian)[^\n]{0,80}?(sk-[A-Za-z0-9_\-]{20,})`)},
	{kind: "openai", category: "ai-llm", re: regexp.MustCompile(`sk-(?:proj-|svcacct-)?[A-Za-z0-9_\-]{20,}`)},
	{kind: "groq", category: "ai-llm", re: regexp.MustCompile(`gsk_[A-Za-z0-9]{24,}`)},
	{kind: "xai", category: "ai-llm", re: regexp.MustCompile(`xai-[A-Za-z0-9_\-]{24,}`)},
	{kind: "huggingface", category: "ai-llm", re: regexp.MustCompile(`hf_[A-Za-z0-9]{24,}`)},
	{kind: "vertex_express", category: "ai-llm", re: regexp.MustCompile(`\b(AQ\.[A-Za-z0-9_\-]{24,})`)},
	{kind: "gemini", category: "ai-llm", re: regexp.MustCompile(`AIzaSy[A-Za-z0-9_\-]{25,}`)},
	{kind: "github_pat", category: "cloud-iam", re: regexp.MustCompile(`(?:ghp_[A-Za-z0-9]{30,}|github_pat_[A-Za-z0-9_]{30,}|gho_[A-Za-z0-9]{30,})`)},
	{kind: "gitlab_pat", category: "cloud-iam", re: regexp.MustCompile(`glpat-[A-Za-z0-9_\-]{18,}`)},
	{kind: "slack_token", category: "cloud-iam", re: regexp.MustCompile(`xox[baprs]-[0-9A-Za-z\-]{16,}`)},
	{kind: "stripe_key", category: "cloud-iam", re: regexp.MustCompile(`(?:sk_live|rk_live)_[0-9A-Za-z]{20,}`)},
	{kind: "aws_access_key", category: "cloud-iam", re: regexp.MustCompile(`(?:AKIA|ASIA)[0-9A-Z]{16}`)},
	{kind: "perplexity", category: "ai-llm", re: regexp.MustCompile(`\bpplx-[A-Za-z0-9]{20,}`)},
	{kind: "mistral", category: "ai-llm", re: regexp.MustCompile(`(?i)\bMISTRAL_API_KEY\s*[:=]\s*['"]?([A-Za-z0-9]{20,})`)},
	{kind: "cohere", category: "ai-llm", re: regexp.MustCompile(`(?i)\bCOHERE_API_KEY\s*[:=]\s*['"]?([A-Za-z0-9_-]{20,})`)},
	{kind: "together", category: "ai-llm", re: regexp.MustCompile(`(?i)\bTOGETHER_API_KEY\s*[:=]\s*['"]?([A-Za-z0-9_-]{20,})`)},
	{kind: "fireworks", category: "ai-llm", re: regexp.MustCompile(`(?i)\bFIREWORKS_API_KEY\s*[:=]\s*['"]?([A-Za-z0-9_-]{20,})`)},
	{kind: "deepinfra", category: "ai-llm", re: regexp.MustCompile(`(?i)\bDEEPINFRA_API_KEY\s*[:=]\s*['"]?([A-Za-z0-9_-]{20,})`)},
	{kind: "cerebras", category: "ai-llm", re: regexp.MustCompile(`(?i)\bCEREBRAS_API_KEY\s*[:=]\s*['"]?([A-Za-z0-9_-]{20,})`)},
	{kind: "sambanova", category: "ai-llm", re: regexp.MustCompile(`(?i)\bSAMBANOVA_API_KEY\s*[:=]\s*['"]?([A-Za-z0-9_-]{20,})`)},
	{kind: "dify", category: "ai-llm", re: regexp.MustCompile(`(?i)\bDIFY_(?:API_|APP_)?KEY\s*[:=]\s*['"]?(app-[A-Za-z0-9]{16,})`)},
}

var (
	reURL           = regexp.MustCompile(`https?://[A-Za-z0-9.\-:_@]+(?::\d+)?(?:/[^\s'"\)\],}<>]*)?`)
	reHostPort      = regexp.MustCompile(`\b((?:[a-zA-Z0-9\-]+\.)+[a-zA-Z]{2,}|\d{1,3}(?:\.\d{1,3}){3}):(\d{2,5})\b`)
	reAWSSecretKey  = regexp.MustCompile(`(?i)(?:aws_secret_access_key|secret_access_key|secretkey|secret_key)\s*[:=]\s*['"]?([A-Za-z0-9/+=]{40})['"]?`)
	reGCPPrivate    = regexp.MustCompile(`"type"\s*:\s*"service_account"`)
	reGoogleOAuth   = regexp.MustCompile(`"type"\s*:\s*"authorized_user"`)
	reAzureEndpoint = regexp.MustCompile(`(?i)https?://[A-Za-z0-9\-]+\.(?:openai\.azure\.com|cognitiveservices\.azure\.com)(?::\d+)?`)
	reAzureInline   = regexp.MustCompile(`(?i)(?:openai\.azure\.com|cognitiveservices\.azure\.com|azure[_-]?openai)[^\n]{0,200}?(?:api[-_]?key|subscription[-_]?key|key|token)\s*[:=]\s*['"]?([0-9a-f]{32})['"]?`)
	reAzureHexKey   = regexp.MustCompile(`(?i)(?:api[-_]?key|azure[_-]?openai[_-]?(?:api[_-]?)?key|subscription[-_]?key|x-api-key|key)\s*[:=]\s*['"]?([0-9a-f]{32})['"]?`)
	rePlaceholderD  = regexp.MustCompile(`(?i)\b(?:example\.(?:com|org|net)|localhost\.invalid)\b`)
	reMaskedToken   = regexp.MustCompile("(?:sk-[A-Za-z0-9_\\-]{0,16}|ghp_|github_pat_|glpat-|xox[baprs]-|AKIA|ASIA|AIzaSy|xai-|hf_)[^\\s'\"]*(?:\\*\\*\\*|\\.\\.\\.|••)")
)

// ShannonEntropy returns Shannon entropy in bits per byte.
func ShannonEntropy(s string) float64 {
	if len(s) == 0 {
		return 0
	}
	var counts [256]int
	for i := 0; i < len(s); i++ {
		counts[s[i]]++
	}
	n := float64(len(s))
	var entropy float64
	for _, c := range counts {
		if c > 0 {
			p := float64(c) / n
			entropy -= p * math.Log2(p)
		}
	}
	return entropy
}

// IsPlaceholderSecret detects obvious example/masked/low-entropy tokens.
func IsPlaceholderSecret(secret string) bool {
	trimmed := strings.TrimSpace(secret)
	if len(trimmed) < 12 {
		return true
	}
	lower := strings.ToLower(trimmed)
	for _, m := range placeholderMarkers {
		if strings.Contains(lower, m) {
			return true
		}
	}
	if strings.Contains(trimmed, "***") || strings.Contains(trimmed, "...") || strings.Contains(trimmed, "••") {
		return true
	}
	payload := trimmed
	if _, after, ok := strings.Cut(trimmed, "-"); ok {
		payload = after
	} else if _, after, ok := strings.Cut(trimmed, "_"); ok {
		payload = after
	}
	return len(payload) >= 10 && ShannonEntropy(payload) < 2.2
}

// InferCategory maps finding metadata and secret kind into one of the verifier categories.
func InferCategory(title, vulnType, summary, secretKind string) string {
	switch secretKind {
	case "gcp_service_account", "google_oauth", "github_pat", "gitlab_pat", "slack_token", "stripe_key", "aws_access_key",
		"github", "gitlab", "stripe", "slack", "aws_iam", "gcp_iam":
		return "cloud-iam"
	case "anthropic", "claude", "openrouter", "openai", "azure_openai", "deepseek", "groq", "xai", "huggingface",
		"dashscope", "vertex_express", "vertex_ai", "gemini", "aistudio", "mistral", "cohere", "together", "perplexity",
		"fireworks", "deepinfra", "cerebras", "sambanova", "moonshot", "zhipu", "siliconflow", "volcengine", "qianfan", "minimax",
		"openai_compatible", "litellm", "litellm_proxy", "new_api", "one_api", "dify", "open_webui", "fastgpt",
		"langflow", "flowise", "n8n", "lobechat", "librechat", "anythingllm", "agentgoat", "coze", "comfyui", "gradio",
		"ollama", "vllm", "localai", "ai_gateway", "aws_bedrock":
		return "ai-llm"
	}
	hay := strings.ToLower(title + " " + vulnType + " " + summary)
	for _, k := range []string{"openai", "azure openai", "anthropic", "claude", "gemini", "vertex", "aiplatform", "bedrock", "deepseek", "groq", "xai", "grok", "huggingface", "dashscope", "qwen", "openrouter", "litellm", "ollama", "vllm", "dify", "one-api", "new-api", "llm", "ai_key"} {
		if strings.Contains(hay, k) {
			return "ai-llm"
		}
	}
	for _, k := range []string{"github", "gitlab", "aws", "s3", "harbor", "registry", "slack", "stripe", "iam", "cloud", "oauth"} {
		if strings.Contains(hay, k) {
			return "cloud-iam"
		}
	}
	for _, k := range []string{"redis", "elasticsearch", "elastic", "kubernetes", "k8s", "kubelet", "grafana", "prometheus"} {
		if strings.Contains(hay, k) {
			return "data-infra"
		}
	}
	for _, k := range []string{"swagger", "openapi", "graphql", "actuator", "sqli", "xss", "ssrf", "idor", "api", "http"} {
		if strings.Contains(hay, k) {
			return "web-api"
		}
	}
	return "general"
}

// ExtractAllSecrets extracts up to 32 unique, non-placeholder credentials/secrets from rawText.
func ExtractAllSecrets(rawText string) []SecretCandidate {
	secrets, _ := extractSecretsDetailed(rawText)
	return secrets
}

func extractSecretsDetailed(rawText string) ([]SecretCandidate, bool) {
	const maxSecrets = 32
	out := make([]SecretCandidate, 0, 4)
	seen := make(map[string]bool)
	sawPlaceholder := false

	addCand := func(cand SecretCandidate) bool {
		sec := strings.TrimSpace(cand.Secret)
		if sec == "" || seen[sec] || len(out) >= maxSecrets {
			return false
		}
		seen[sec] = true
		cand.Secret = sec
		out = append(out, cand)
		return true
	}

	if reGCPPrivate.MatchString(rawText) && strings.Contains(rawText, "PRIVATE KEY") {
		for _, obj := range extractAllJSONObjectsContaining(rawText, `"service_account"`) {
			if strings.Contains(obj, "PRIVATE KEY") {
				cand := SecretCandidate{Secret: obj, SecretKind: "gcp_service_account"}
				ApplyClassification(&cand, ClassifySecret(cand.Secret, cand.SecretKind, "", rawText))
				addCand(cand)
			}
		}
	}
	if reGoogleOAuth.MatchString(rawText) && strings.Contains(rawText, "refresh_token") && strings.Contains(rawText, "client_id") {
		for _, obj := range extractAllJSONObjectsContaining(rawText, `"authorized_user"`) {
			if strings.Contains(obj, "refresh_token") && strings.Contains(obj, "client_id") {
				cand := SecretCandidate{Secret: obj, SecretKind: "google_oauth"}
				ApplyClassification(&cand, ClassifySecret(cand.Secret, cand.SecretKind, "", rawText))
				addCand(cand)
			}
		}
	}

	low := strings.ToLower(rawText)
	for _, p := range secretPatterns {
		matches := p.re.FindAllStringSubmatch(rawText, -1)
		for _, m := range matches {
			if len(m) == 0 {
				continue
			}
			cand := m[0]
			if len(m) > 1 && m[1] != "" {
				cand = m[1]
			}
			if IsPlaceholderSecret(cand) {
				sawPlaceholder = true
				continue
			}
			kind := p.kind
			if kind == "openai" && !strings.HasPrefix(cand, "sk-proj-") && !strings.HasPrefix(cand, "sk-svcacct-") {
				if strings.Contains(low, "deepseek") && !strings.Contains(low, "openai") {
					kind = "deepseek"
				} else if (strings.Contains(low, "dashscope") || strings.Contains(low, "aliyuncs") || strings.Contains(low, "bailian")) && !strings.Contains(low, "openai") {
					kind = "dashscope"
				}
			}
			c := SecretCandidate{Secret: cand, SecretKind: kind}
			ApplyClassification(&c, ClassifySecret(c.Secret, c.SecretKind, "", rawText))
			addCand(c)
		}
	}

	azureBase := strings.TrimRight(reAzureEndpoint.FindString(rawText), "/")
	for _, m := range reAzureInline.FindAllStringSubmatch(rawText, -1) {
		if len(m) > 1 {
			if IsPlaceholderSecret(m[1]) {
				sawPlaceholder = true
				continue
			}
			c := SecretCandidate{Secret: m[1], SecretKind: "azure_openai", BaseURL: azureBase}
			ApplyClassification(&c, ClassifySecret(c.Secret, c.SecretKind, c.BaseURL, rawText))
			addCand(c)
		}
	}
	if azureBase != "" || strings.Contains(low, "azure_openai") || strings.Contains(low, "azure openai") {
		for _, m := range reAzureHexKey.FindAllStringSubmatch(rawText, -1) {
			if len(m) > 1 {
				if IsPlaceholderSecret(m[1]) {
					sawPlaceholder = true
					continue
				}
				c := SecretCandidate{Secret: m[1], SecretKind: "azure_openai", BaseURL: azureBase}
				ApplyClassification(&c, ClassifySecret(c.Secret, c.SecretKind, c.BaseURL, rawText))
				addCand(c)
			}
		}
	}

	// Pair AWS AccessKeyId candidates with companion SecretAccessKey.
	awsSecretMatches := reAWSSecretKey.FindAllStringSubmatchIndex(rawText, -1)
	if len(awsSecretMatches) > 0 {
		fallbackSec := strings.TrimSpace(rawText[awsSecretMatches[0][2]:awsSecretMatches[0][3]])
		for i := range out {
			if out[i].SecretKind != "aws_access_key" {
				continue
			}
			sec := fallbackSec
			if idx := strings.Index(rawText, out[i].Secret); idx >= 0 {
				bestDist := 1 << 30
				for _, span := range awsSecretMatches {
					dist := span[0] - idx
					if dist < 0 {
						dist = -dist
					}
					if dist < 600 && dist < bestDist {
						bestDist = dist
						sec = strings.TrimSpace(rawText[span[2]:span[3]])
					}
				}
			}
			out[i].Secondary = sec
		}
	}

	return out, sawPlaceholder
}

// EvaluateGate1 extracts secrets/targets from finding content and rejects obvious
// placeholder tokens or example domains before wasting outbound probes.
func EvaluateGate1(findingID, taskID, assetID int64, vulnType, title, summary, evidence, targetURL string) Gate1Decision {
	rawText := strings.TrimSpace(strings.Join([]string{title, vulnType, summary, evidence, targetURL}, "\n"))
	ctx := CandidateContext{
		FindingID: findingID,
		TaskID:    taskID,
		AssetID:   assetID,
		VulnType:  strings.TrimSpace(vulnType),
		Title:     strings.TrimSpace(title),
		Summary:   strings.TrimSpace(summary),
		RawText:   rawText,
	}

	if len(strings.TrimSpace(summary+evidence+title)) < 8 {
		return Gate1Decision{Pass: false, Code: "insufficient_context", Reason: "Gate 1 rejected: finding has insufficient text context", Context: ctx}
	}

	secrets, sawPlaceholder := extractSecretsDetailed(rawText)
	if len(secrets) == 0 && (sawPlaceholder || reMaskedToken.MatchString(rawText)) {
		return Gate1Decision{Pass: false, Code: "placeholder_secret", Reason: "Gate 1 rejected: matched candidate appears to be a placeholder or masked token", Context: ctx}
	}
	if len(secrets) > 0 {
		ctx.Secret = secrets[0].Secret
		ctx.SecretKind = secrets[0].SecretKind
		ctx.Secondary = secrets[0].Secondary
		if secrets[0].BaseURL != "" && ctx.BaseURL == "" {
			ctx.BaseURL = secrets[0].BaseURL
		}
		if len(secrets) > 1 {
			ctx.ExtraSecrets = append(ctx.ExtraSecrets, secrets[1:]...)
		}
	}

	// Resolve base URL and target host/port.
	uStr := strings.TrimSpace(targetURL)
	if uStr == "" && len(secrets) > 0 && secrets[0].BaseURL != "" {
		uStr = secrets[0].BaseURL
	}
	if uStr == "" {
		if m := reURL.FindString(rawText); m != "" {
			uStr = m
		}
	}
	if uStr != "" {
		if parsed, err := url.Parse(strings.TrimRight(uStr, ".,;\"'")); err == nil && parsed.Host != "" {
			origin := parsed.Scheme + "://" + parsed.Host
			ctx.BaseURL = origin
			ctx.TargetHost = strings.ToLower(parsed.Hostname())
			if p, err := strconv.Atoi(parsed.Port()); err == nil {
				ctx.TargetPort = p
			} else if parsed.Scheme == "https" {
				ctx.TargetPort = 443
			} else {
				ctx.TargetPort = 80
			}
		}
	}
	if ctx.TargetHost == "" {
		if hp := reHostPort.FindStringSubmatch(rawText); len(hp) == 3 {
			ctx.TargetHost = strings.ToLower(hp[1])
			if p, err := strconv.Atoi(hp[2]); err == nil {
				ctx.TargetPort = p
				scheme := "http"
				if p == 443 || p == 8443 {
					scheme = "https"
				}
				ctx.BaseURL = scheme + "://" + hp[1] + ":" + hp[2]
			}
		}
	}

	if ctx.Secret == "" && ctx.BaseURL != "" && rePlaceholderD.MatchString(ctx.BaseURL) {
		return Gate1Decision{Pass: false, Code: "placeholder_target", Reason: "Gate 1 rejected: documentation/example destination domain", Context: ctx}
	}

	// Reclassify every extracted candidate now that the target/base URL is known.
	// This is what keeps bare sk-* gateway keys from being probed as official
	// OpenAI keys while still identifying official vendor keys by label/host.
	baseForClass := ctx.BaseURL
	if baseForClass == "" {
		baseForClass = uStr
	}
	for i := range ctx.ExtraSecrets {
		b := ctx.ExtraSecrets[i].BaseURL
		if b == "" {
			b = baseForClass
		}
		cls := ClassifySecret(ctx.ExtraSecrets[i].Secret, ctx.ExtraSecrets[i].SecretKind, b, rawText)
		ApplyClassification(&ctx.ExtraSecrets[i], cls)
	}
	if ctx.Secret != "" {
		cls := ClassifySecret(ctx.Secret, ctx.SecretKind, baseForClass, rawText)
		if cls.Kind != "" {
			ctx.SecretKind = cls.Kind
		}
		ctx.Provider = cls.Provider
		ctx.Origin = cls.Origin
	}

	ctx.Domain = InferCategory(title, vulnType, summary, ctx.SecretKind)
	return Gate1Decision{Pass: true, Code: "pass", Reason: "Gate 1 passed", Context: ctx}
}

func extractAllJSONObjectsContaining(text, marker string) []string {
	var objs []string
	offset := 0
	for offset < len(text) && len(objs) < 16 {
		rel := strings.Index(text[offset:], marker)
		if rel < 0 {
			break
		}
		abs := offset + rel
		obj := extractJSONObjectAt(text, abs)
		if obj != "" {
			objs = append(objs, obj)
			start := strings.Index(text[offset:], obj)
			if start >= 0 {
				offset = offset + start + len(obj)
				continue
			}
		}
		offset = abs + len(marker)
	}
	return objs
}

func extractJSONObjectAt(text string, idx int) string {
	if idx < 0 || idx >= len(text) {
		return ""
	}
	start := strings.LastIndexByte(text[:idx], '{')
	if start < 0 {
		return ""
	}
	depth := 0
	inStr := false
	esc := false
	for i := start; i < len(text); i++ {
		ch := text[i]
		if esc {
			esc = false
			continue
		}
		if ch == '\\' && inStr {
			esc = true
			continue
		}
		if ch == '"' {
			inStr = !inStr
			continue
		}
		if inStr {
			continue
		}
		if ch == '{' {
			depth++
		} else if ch == '}' {
			depth--
			if depth == 0 {
				return text[start : i+1]
			}
		}
	}
	return text[start:]
}
