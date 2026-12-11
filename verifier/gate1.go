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
	{kind: "openai", category: "ai-llm", re: regexp.MustCompile(`sk-(?:proj-|svcacct-)?[A-Za-z0-9_\-]{20,}`)},
	{kind: "deepseek", category: "ai-llm", re: regexp.MustCompile(`(?i)deepseek[^\n]{0,40}?(sk-[A-Za-z0-9]{20,})`)},
	{kind: "groq", category: "ai-llm", re: regexp.MustCompile(`gsk_[A-Za-z0-9]{24,}`)},
	{kind: "gemini", category: "ai-llm", re: regexp.MustCompile(`AIzaSy[A-Za-z0-9_\-]{25,}`)},
	{kind: "github_pat", category: "cloud-iam", re: regexp.MustCompile(`(?:ghp_[A-Za-z0-9]{30,}|github_pat_[A-Za-z0-9_]{30,}|gho_[A-Za-z0-9]{30,})`)},
	{kind: "gitlab_pat", category: "cloud-iam", re: regexp.MustCompile(`glpat-[A-Za-z0-9_\-]{18,}`)},
	{kind: "slack_token", category: "cloud-iam", re: regexp.MustCompile(`xox[baprs]-[0-9A-Za-z\-]{16,}`)},
	{kind: "stripe_key", category: "cloud-iam", re: regexp.MustCompile(`(?:sk_live|rk_live)_[0-9A-Za-z]{20,}`)},
	{kind: "aws_access_key", category: "cloud-iam", re: regexp.MustCompile(`(?:AKIA|ASIA)[0-9A-Z]{16}`)},
}

var (
	reURL          = regexp.MustCompile(`https?://[A-Za-z0-9.\-:_@]+(?::\d+)?(?:/[^\s'"\)\],}<>]*)?`)
	reHostPort     = regexp.MustCompile(`\b((?:[a-zA-Z0-9\-]+\.)+[a-zA-Z]{2,}|\d{1,3}(?:\.\d{1,3}){3}):(\d{2,5})\b`)
	reAWSSecretKey = regexp.MustCompile(`(?i)(?:aws_secret_access_key|secret_access_key|secretkey|secret_key)\s*[:=]\s*['"]?([A-Za-z0-9/+=]{40})['"]?`)
	reGCPPrivate   = regexp.MustCompile(`"type"\s*:\s*"service_account"`)
	rePlaceholderD = regexp.MustCompile(`(?i)\b(?:example\.(?:com|org|net)|localhost\.invalid)\b`)
	reMaskedToken  = regexp.MustCompile("(?:sk-[A-Za-z0-9_\\-]{0,16}|ghp_|github_pat_|glpat-|xox[baprs]-|AKIA|ASIA|AIzaSy)[^\\s'\"]*(?:\\*\\*\\*|\\.\\.\\.|••)")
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
	case "gcp_service_account", "github_pat", "gitlab_pat", "slack_token", "stripe_key", "aws_access_key":
		return "cloud-iam"
	case "anthropic", "openrouter", "openai", "deepseek", "groq", "gemini":
		return "ai-llm"
	}
	hay := strings.ToLower(title + " " + vulnType + " " + summary)
	for _, k := range []string{"openai", "anthropic", "claude", "gemini", "deepseek", "groq", "openrouter", "litellm", "ollama", "vllm", "dify", "one-api", "new-api", "llm", "ai_key"} {
		if strings.Contains(hay, k) {
			return "ai-llm"
		}
	}
	for _, k := range []string{"github", "gitlab", "aws", "s3", "harbor", "registry", "slack", "stripe", "iam", "cloud"} {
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

	// GCP Service Account JSON detection takes precedence over flat regex patterns.
	if reGCPPrivate.MatchString(rawText) && strings.Contains(rawText, "PRIVATE KEY") {
		ctx.Secret = extractJSONObjectContaining(rawText, `"service_account"`)
		ctx.SecretKind = "gcp_service_account"
	} else {
		if m := reMaskedToken.FindString(rawText); m != "" {
			return Gate1Decision{Pass: false, Code: "placeholder_secret", Reason: "Gate 1 rejected: matched candidate appears to be a placeholder or masked token", Context: ctx}
		}
		for _, p := range secretPatterns {
			m := p.re.FindStringSubmatch(rawText)
			if len(m) == 0 {
				continue
			}
			cand := m[0]
			if len(m) > 1 && m[1] != "" {
				cand = m[1]
			}
			if IsPlaceholderSecret(cand) {
				return Gate1Decision{Pass: false, Code: "placeholder_secret", Reason: "Gate 1 rejected: matched candidate appears to be a placeholder or low-entropy token", Context: ctx}
			}
			ctx.Secret = cand
			ctx.SecretKind = p.kind
			break
		}
	}

	if ctx.SecretKind == "aws_access_key" {
		if sm := reAWSSecretKey.FindStringSubmatch(rawText); len(sm) > 1 {
			ctx.Secondary = strings.TrimSpace(sm[1])
		}
	}

	// Resolve base URL and target host/port.
	uStr := strings.TrimSpace(targetURL)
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

	ctx.Domain = InferCategory(title, vulnType, summary, ctx.SecretKind)
	return Gate1Decision{Pass: true, Code: "pass", Reason: "Gate 1 passed", Context: ctx}
}

func extractJSONObjectContaining(text, marker string) string {
	idx := strings.Index(text, marker)
	if idx < 0 {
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
