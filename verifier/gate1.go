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
	"your_", "-your-", "invalid-key", "bogus",
}

type secretPattern struct {
	kind     string
	category string
	re       *regexp.Regexp
}

var secretPatterns = []secretPattern{
	// --- Official AI / LLM vendor credentials ---
	{kind: "anthropic", category: "ai-llm", re: regexp.MustCompile(`sk-ant-(?:admin01-|api\d+-)?[A-Za-z0-9_\-]{20,}`)},
	{kind: "openrouter", category: "ai-llm", re: regexp.MustCompile(`sk-or-v1-[A-Za-z0-9]{20,}`)},
	{kind: "deepseek", category: "ai-llm", re: regexp.MustCompile(`(?i)deepseek[^\n]{0,80}?(sk-[A-Za-z0-9_\-]{20,})`)},
	{kind: "dashscope", category: "ai-llm", re: regexp.MustCompile(`(?i)(?:dashscope|aliyun|qwen|tongyi|bailian)[^\n]{0,80}?(sk-[A-Za-z0-9_\-]{20,})`)},
	{kind: "openai", category: "ai-llm", re: regexp.MustCompile(`\bsk-(?:proj-|svcacct-|admin-)?[A-Za-z0-9_\-]{20,}`)},
	{kind: "groq", category: "ai-llm", re: regexp.MustCompile(`gsk_[A-Za-z0-9]{24,}`)},
	{kind: "xai", category: "ai-llm", re: regexp.MustCompile(`xai-[A-Za-z0-9_\-]{24,}`)},
	{kind: "huggingface", category: "ai-llm", re: regexp.MustCompile(`(?:hf_[A-Za-z0-9]{24,}|api_org_[A-Za-z0-9]{24,})`)},
	{kind: "vertex_express", category: "ai-llm", re: regexp.MustCompile(`\b(AQ\.[A-Za-z0-9_\-]{20,})`)},
	{kind: "gemini", category: "ai-llm", re: regexp.MustCompile(`AIza[A-Za-z0-9_\-]{25,}`)},
	{kind: "perplexity", category: "ai-llm", re: regexp.MustCompile(`\bpplx-[A-Za-z0-9]{20,}`)},
	{kind: "cerebras", category: "ai-llm", re: regexp.MustCompile(`\bcsk[-_][A-Za-z0-9_\-]{20,}`)},
	{kind: "nvidia", category: "ai-llm", re: regexp.MustCompile(`\bnvapi-[A-Za-z0-9_\-]{20,}`)},
	{kind: "replicate", category: "ai-llm", re: regexp.MustCompile(`\br8_[A-Za-z0-9]{20,}`)},
	{kind: "tavily", category: "ai-llm", re: regexp.MustCompile(`\btvly-[A-Za-z0-9_\-]{20,}`)},
	{kind: "pinecone", category: "ai-llm", re: regexp.MustCompile(`\bpcsk_[A-Za-z0-9_\-]{20,}`)},
	{kind: "qianfan", category: "ai-llm", re: regexp.MustCompile(`\bbce-v3/ALTAK-[A-Za-z0-9_\-/]{16,}`)},
	// Label-anchored provider keys (official vendors without a stable public prefix).
	{kind: "mistral", category: "ai-llm", re: regexp.MustCompile(`(?i)\bMISTRAL_API_KEY\s*[:=]\s*['"]?([A-Za-z0-9_\-]{20,})`)},
	{kind: "cohere", category: "ai-llm", re: regexp.MustCompile(`(?i)\b(?:COHERE_API_KEY|CO_API_KEY|COHERE_KEY)\s*[:=]\s*['"]?([A-Za-z0-9_\-]{20,})`)},
	{kind: "together", category: "ai-llm", re: regexp.MustCompile(`(?i)\bTOGETHER_API_KEY\s*[:=]\s*['"]?([A-Za-z0-9_\-]{20,})`)},
	{kind: "fireworks", category: "ai-llm", re: regexp.MustCompile(`(?i)\b(?:FIREWORKS_API_KEY|FIREWORKS_AI_API_KEY)\s*[:=]\s*['"]?([A-Za-z0-9_\-]{20,})`)},
	{kind: "deepinfra", category: "ai-llm", re: regexp.MustCompile(`(?i)\bDEEPINFRA_API_KEY\s*[:=]\s*['"]?([A-Za-z0-9_\-]{20,})`)},
	{kind: "cerebras", category: "ai-llm", re: regexp.MustCompile(`(?i)\bCEREBRAS_API_KEY\s*[:=]\s*['"]?([A-Za-z0-9_\-]{20,})`)},
	{kind: "sambanova", category: "ai-llm", re: regexp.MustCompile(`(?i)\bSAMBANOVA_API_KEY\s*[:=]\s*['"]?([A-Za-z0-9_\-]{20,})`)},
	{kind: "nvidia", category: "ai-llm", re: regexp.MustCompile(`(?i)\b(?:NVIDIA_API_KEY|NVIDIA_NIM_API_KEY)\s*[:=]\s*['"]?([A-Za-z0-9_\-]{20,})`)},
	{kind: "replicate", category: "ai-llm", re: regexp.MustCompile(`(?i)\bREPLICATE_API_TOKEN\s*[:=]\s*['"]?([A-Za-z0-9_\-]{20,})`)},
	{kind: "tavily", category: "ai-llm", re: regexp.MustCompile(`(?i)\bTAVILY_API_KEY\s*[:=]\s*['"]?([A-Za-z0-9_\-]{20,})`)},
	{kind: "pinecone", category: "ai-llm", re: regexp.MustCompile(`(?i)\bPINECONE_API_KEY\s*[:=]\s*['"]?([A-Za-z0-9_\-]{20,})`)},
	{kind: "perplexity", category: "ai-llm", re: regexp.MustCompile(`(?i)\b(?:PERPLEXITY_API_KEY|PPLX_API_KEY)\s*[:=]\s*['"]?([A-Za-z0-9_\-]{20,})`)},
	{kind: "moonshot", category: "ai-llm", re: regexp.MustCompile(`(?i)\b(?:MOONSHOT_API_KEY|KIMI_API_KEY)\s*[:=]\s*['"]?([A-Za-z0-9_\-]{20,})`)},
	{kind: "zhipu", category: "ai-llm", re: regexp.MustCompile(`(?i)\b(?:ZHIPU(?:AI)?_API_KEY|BIGMODEL_API_KEY)\s*[:=]\s*['"]?([A-Za-z0-9._\-]{20,})`)},
	{kind: "siliconflow", category: "ai-llm", re: regexp.MustCompile(`(?i)\bSILICONFLOW_API_KEY\s*[:=]\s*['"]?([A-Za-z0-9_\-]{20,})`)},
	{kind: "volcengine", category: "ai-llm", re: regexp.MustCompile(`(?i)\b(?:VOLCENGINE_API_KEY|VOLC_ACCESSKEY|ARK_API_KEY|DOUBAO_API_KEY)\s*[:=]\s*['"]?([A-Za-z0-9_\-]{20,})`)},
	{kind: "qianfan", category: "ai-llm", re: regexp.MustCompile(`(?i)\b(?:QIANFAN_API_KEY|BAIDU_API_KEY|BAIDU_QIANFAN_API_KEY)\s*[:=]\s*['"]?([A-Za-z0-9_\-/]{20,})`)},
	{kind: "minimax", category: "ai-llm", re: regexp.MustCompile(`(?i)\bMINIMAX_API_KEY\s*[:=]\s*['"]?([A-Za-z0-9_\-]{20,})`)},
	{kind: "gemini", category: "ai-llm", re: regexp.MustCompile(`(?i)\b(?:GEMINI_API_KEY|GEMINI_KEY|GOOGLE_GENAI_API_KEY|GOOGLE_AI_STUDIO_API_KEY|GOOGLE_API_KEY|GOOGLE_GENERATIVE_AI_API_KEY)\s*[:=]\s*['"]?([A-Za-z0-9_\-.]{20,})`)},
	{kind: "vertex_express", category: "ai-llm", re: regexp.MustCompile(`(?i)\b(?:VERTEX_API_KEY|VERTEX_AI_API_KEY|GOOGLE_VERTEX_API_KEY)\s*[:=]\s*['"]?([A-Za-z0-9_\-.]{20,})`)},
	{kind: "aws_bedrock_api_key", category: "ai-llm", re: regexp.MustCompile(`(?i)\b(?:AWS_BEARER_TOKEN_BEDROCK|BEDROCK_API_KEY|BEDROCK_BEARER_TOKEN)\s*[:=]\s*['"]?([A-Za-z0-9_\-+/=.:]{16,})`)},
	{kind: "dify", category: "ai-llm", re: regexp.MustCompile(`(?i)\bDIFY_(?:API_|APP_)?KEY\s*[:=]\s*['"]?(app-[A-Za-z0-9]{16,})`)},
	// --- AWS / cloud / VCS / SaaS credentials ---
	{kind: "aws_access_key", category: "cloud-iam", re: regexp.MustCompile(`(?:(?:AKIA|ASIA|ABIA|ACCA|A3T[A-Z0-9]|AGPA|AIDA|AROA|AIPA|ANPA|ANVA)[0-9A-Z]{16})`)},
	{kind: "aws_secret_access_key", category: "cloud-iam", re: regexp.MustCompile(`(?i)\b(?:AWS_SECRET_ACCESS_KEY|AWS_SECRET_KEY|SECRET_ACCESS_KEY)\s*[:=]\s*['"]?([A-Za-z0-9/+=]{40})['"]?`)},
	{kind: "aws_session_token", category: "cloud-iam", re: regexp.MustCompile(`(?i)\b(?:AWS_SESSION_TOKEN|AWSSessionToken|X-Amz-Security-Token)\s*[:=]\s*['"]?([A-Za-z0-9/+=._\-]{20,})['"]?`)},
	{kind: "aws_bedrock_api_key", category: "ai-llm", re: regexp.MustCompile(`\bABSK[A-Za-z0-9+/]{16,}={0,2}`)},
	{kind: "aws_bedrock_api_key", category: "ai-llm", re: regexp.MustCompile(`\bbedrock-api-key-[A-Za-z0-9+/=]{24,}(?:&Version=[0-9]+)?`)},
	{kind: "google_access_token", category: "cloud-iam", re: regexp.MustCompile(`\bya29\.[A-Za-z0-9_.\-]{20,}`)},
	{kind: "google_refresh_token", category: "cloud-iam", re: regexp.MustCompile(`\b1//[0-9A-Za-z_\-]{24,}`)},
	{kind: "google_client_secret", category: "cloud-iam", re: regexp.MustCompile(`\bGOCSPX-[A-Za-z0-9_\-]{20,}`)},
	{kind: "github_pat", category: "cloud-iam", re: regexp.MustCompile(`(?:gh[pousr]_[A-Za-z0-9]{30,}|github_pat_[A-Za-z0-9_]{30,})`)},
	{kind: "gitlab_pat", category: "cloud-iam", re: regexp.MustCompile(`(?:glpat-[A-Za-z0-9_\-]{18,}|glrt-[A-Za-z0-9_\-]{18,}|gldt-[A-Za-z0-9_\-]{18,}|glcbt-[A-Za-z0-9_\-]{18,}|gloas-[A-Za-z0-9_\-]{18,})`)},
	{kind: "slack_token", category: "cloud-iam", re: regexp.MustCompile(`(?:xox[baprs]-[0-9A-Za-z\-]{16,}|xapp-\d-[A-Z0-9]+-\d+-[a-z0-9]+)`)},
	{kind: "stripe_key", category: "cloud-iam", re: regexp.MustCompile(`(?:sk|rk)_(?:live|prod)_[0-9A-Za-z]{16,}`)},
	{kind: "cloudflare_token", category: "cloud-iam", re: regexp.MustCompile(`(?i)\b(?:CLOUDFLARE_API_TOKEN|CF_API_TOKEN|CLOUDFLARE_API_KEY|CLOUDFLARE_GLOBAL_API_KEY)\s*[:=]\s*['"]?([A-Za-z0-9_\-]{20,})['"]?`)},
	{kind: "digitalocean_token", category: "cloud-iam", re: regexp.MustCompile(`\b(?:dop_v1_|doo_v1_|dor_v1_)[a-f0-9]{32,}`)},
	{kind: "digitalocean_token", category: "cloud-iam", re: regexp.MustCompile(`(?i)\b(?:DIGITALOCEAN_ACCESS_TOKEN|DIGITALOCEAN_TOKEN|DO_API_TOKEN)\s*[:=]\s*['"]?([A-Za-z0-9_\-]{20,})['"]?`)},
	{kind: "alibaba_access_key", category: "cloud-iam", re: regexp.MustCompile(`\bLTAI[A-Za-z0-9]{12,24}\b`)},
	{kind: "alibaba_secret_key", category: "cloud-iam", re: regexp.MustCompile(`(?i)\b(?:ALIBABA_ACCESS_KEY_SECRET|ALIYUN_ACCESS_KEY_SECRET|ALIBABA_CLOUD_ACCESS_KEY_SECRET|ALIBABA_SECRET_KEY)\s*[:=]\s*['"]?([A-Za-z0-9]{24,})['"]?`)},
	{kind: "sendgrid_key", category: "cloud-iam", re: regexp.MustCompile(`\bSG\.[A-Za-z0-9_\-\.]{32,}\.[A-Za-z0-9_\-\.]{8,}`)},
	{kind: "datadog_api_key", category: "cloud-iam", re: regexp.MustCompile(`(?i)\b(?:DD_API_KEY|DATADOG_API_KEY)\s*[:=]\s*['"]?([a-f0-9]{32})['"]?`)},
	{kind: "datadog_app_key", category: "cloud-iam", re: regexp.MustCompile(`(?i)\b(?:DD_APP_KEY|DATADOG_APP_KEY)\s*[:=]\s*['"]?([a-f0-9]{40})['"]?`)},
	{kind: "sentry_token", category: "cloud-iam", re: regexp.MustCompile(`\b(?:sntryu_[a-f0-9]{32,}|sntrys_[A-Za-z0-9+/=_\-]{40,})`)},
	{kind: "npm_token", category: "cloud-iam", re: regexp.MustCompile(`\bnpm_[A-Za-z0-9]{24,}\b`)},
	{kind: "pypi_token", category: "cloud-iam", re: regexp.MustCompile(`pypi-AgEIcHlwaS5vcmc[\w-]{30,1000}`)},
	{kind: "azure_ad_client_secret", category: "cloud-iam", re: regexp.MustCompile(`\b[A-Za-z0-9_~.]{3}\dQ~[A-Za-z0-9_~.\-]{31,34}\b`)},
	{kind: "twilio_api_key", category: "cloud-iam", re: regexp.MustCompile(`(?i)\bTWILIO_(?:API_KEY|API_KEY_SID|AUTH_TOKEN)\s*[:=]\s*['"]?([A-Za-z0-9]{20,})['"]?`)},
}

var (
	reURL           = regexp.MustCompile(`https?://[A-Za-z0-9.\-:_@]+(?::\d+)?(?:/[^\s'"\)\],}<>]*)?`)
	reHostPort      = regexp.MustCompile(`\b((?:[a-zA-Z0-9\-]+\.)+[a-zA-Z]{2,}|\d{1,3}(?:\.\d{1,3}){3}):(\d{2,5})\b`)
	reAWSSecretKey  = regexp.MustCompile(`(?i)(?:aws_secret_access_key|aws_secret_key|secret_access_key|secretkey|secret_key)\s*[:=]\s*['"]?([A-Za-z0-9/+=]{40})['"]?`)
	reAWSSecretOnly = regexp.MustCompile(`(?i)(?:aws_secret_access_key|aws_secret_key|secret_access_key)\s*[:=]\s*['"]?([A-Za-z0-9/+=]{40})['"]?`)
	reAWSSessionTok = regexp.MustCompile(`(?i)(?:aws_session_token|session_token|x-amz-security-token)\s*[:=]\s*['"]?([A-Za-z0-9/+=._\-]{20,})['"]?`)
	reGCPPrivate    = regexp.MustCompile(`"type"\s*:\s*"service_account"`)
	reGoogleOAuth   = regexp.MustCompile(`"type"\s*:\s*"authorized_user"`)
	reGoogleExtAcct = regexp.MustCompile(`"type"\s*:\s*"external_account"`)
	reAzureEndpoint = regexp.MustCompile(`(?i)https?://[A-Za-z0-9\-]+\.(?:openai\.azure\.com|cognitiveservices\.azure\.com)(?::\d+)?`)
	reAzureInline   = regexp.MustCompile(`(?i)(?:openai\.azure\.com|cognitiveservices\.azure\.com|azure[_-]?openai)[^\n]{0,200}?(?:api[-_]?key|subscription[-_]?key|key|token)\s*[:=]\s*['"]?([0-9a-f]{32})['"]?`)
	reAzureHexKey   = regexp.MustCompile(`(?i)(?:api[-_]?key|azure[_-]?openai[_-]?(?:api[_-]?)?key|subscription[-_]?key|x-api-key|key)\s*[:=]\s*['"]?([0-9a-f]{32})['"]?`)
	rePlaceholderD  = regexp.MustCompile(`(?i)\b(?:example\.(?:com|org|net)|localhost\.invalid)\b`)
	reMaskedToken   = regexp.MustCompile("(?:sk-[A-Za-z0-9_\\-]{0,16}|ghp_|github_pat_|glpat-|xox[baprs]-|AKIA|ASIA|AIza|xai-|hf_|AQ\\.|ABSK|ya29\\.|pplx-|sk-or-v1-|sk_(?:live|test)_|GOCSPX-)[^\\s'\"]*(?:\\*\\*\\*|\\.\\.\\.|••)")
	rePEMBlock      = regexp.MustCompile(`(?s)-----BEGIN [A-Z0-9 ]*PRIVATE KEY-----.*?-----END [A-Z0-9 ]*PRIVATE KEY-----`)
	reAlibabaSecret = regexp.MustCompile(`(?i)\b(?:ALIBABA_ACCESS_KEY_SECRET|ALIYUN_ACCESS_KEY_SECRET|ALIBABA_CLOUD_ACCESS_KEY_SECRET|ALIBABA_SECRET_KEY)\s*[:=]\s*['"]?([A-Za-z0-9]{24,})['"]?`)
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
	case "gcp_service_account", "google_oauth", "google_external_account", "google_access_token", "google_refresh_token",
		"github_pat", "gitlab_pat", "slack_token", "stripe_key", "aws_access_key", "aws_secret_access_key", "aws_session_token",
		"cloudflare_token", "digitalocean_token", "alibaba_access_key", "alibaba_cloud_aksk", "alibaba_secret_key", "sendgrid_key",
		"datadog_api_key", "datadog_app_key", "sentry_token", "npm_token", "pypi_token", "twilio_api_key",
		"azure_ad_client_secret", "private_key", "google_client_secret",
		"github", "gitlab", "stripe", "slack", "aws_iam", "gcp_iam":
		return "cloud-iam"
	case "anthropic", "claude", "openrouter", "openai", "azure_openai", "deepseek", "groq", "xai", "huggingface",
		"dashscope", "vertex_express", "vertex_ai", "gemini", "aistudio", "mistral", "cohere", "together", "perplexity",
		"fireworks", "deepinfra", "cerebras", "sambanova", "moonshot", "zhipu", "siliconflow", "volcengine", "qianfan", "minimax",
		"nvidia", "replicate", "tavily", "pinecone", "aws_bedrock_api_key",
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
	if reGoogleExtAcct.MatchString(rawText) && strings.Contains(rawText, "external_account") {
		for _, obj := range extractAllJSONObjectsContaining(rawText, `"external_account"`) {
			if strings.Contains(obj, "credential_source") || strings.Contains(obj, "subject_token_type") {
				cand := SecretCandidate{Secret: obj, SecretKind: "google_external_account"}
				ApplyClassification(&cand, ClassifySecret(cand.Secret, cand.SecretKind, "", rawText))
				addCand(cand)
			}
		}
	}
	// Capture a bare PEM private key block when it is not already embedded in a
	// structured JSON credential (e.g. a GCP service account key file).
	for _, m := range rePEMBlock.FindAllString(rawText, 4) {
		if len(m) < 64 || seen[m] {
			continue
		}
		embedded := false
		for _, existing := range out {
			if strings.Contains(existing.Secret, m) {
				embedded = true
				break
			}
		}
		if embedded {
			continue
		}
		cand := SecretCandidate{Secret: m, SecretKind: "private_key"}
		ApplyClassification(&cand, ClassifySecret(cand.Secret, cand.SecretKind, "", rawText))
		addCand(cand)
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

	// Pair AWS AccessKeyId candidates with nearby companion SecretAccessKey and
	// optional X-Amz-Security-Token for ASIA/STS temporary credentials.
	awsSecretMatches := reAWSSecretKey.FindAllStringSubmatchIndex(rawText, -1)
	awsSessionMatches := reAWSSessionTok.FindAllStringSubmatchIndex(rawText, -1)
	if len(awsSecretMatches) > 0 || len(awsSessionMatches) > 0 {
		nearbyValue := func(spans [][]int, idx, window int) string {
			if len(spans) == 0 {
				return ""
			}
			best := ""
			bestDist := 1 << 30
			for _, span := range spans {
				dist := span[0] - idx
				if dist < 0 {
					dist = -dist
				}
				if dist < window && dist < bestDist {
					bestDist = dist
					best = strings.TrimSpace(rawText[span[2]:span[3]])
				}
			}
			return best
		}
		fallbackSec := ""
		if len(awsSecretMatches) > 0 {
			fallbackSec = strings.TrimSpace(rawText[awsSecretMatches[0][2]:awsSecretMatches[0][3]])
		}
		for i := range out {
			if out[i].SecretKind != "aws_access_key" {
				continue
			}
			idx := strings.Index(rawText, out[i].Secret)
			if idx < 0 {
				continue
			}
			if sec := nearbyValue(awsSecretMatches, idx, 600); sec != "" {
				out[i].Secondary = sec
			} else if fallbackSec != "" && len(awsSecretMatches) == 1 {
				out[i].Secondary = fallbackSec
			}
			if tok := nearbyValue(awsSessionMatches, idx, 800); tok != "" {
				out[i].SessionToken = tok
			}
		}
	}

	// Pair an Alibaba Cloud AccessKeyId with a nearby companion AccessKeySecret.
	alibabaSecretMatches := reAlibabaSecret.FindAllStringSubmatchIndex(rawText, -1)
	if len(alibabaSecretMatches) > 0 {
		for i := range out {
			if out[i].SecretKind != "alibaba_access_key" || out[i].Secondary != "" {
				continue
			}
			idx := strings.Index(rawText, out[i].Secret)
			if idx < 0 {
				continue
			}
			best := ""
			bestDist := 1 << 30
			for _, span := range alibabaSecretMatches {
				dist := span[0] - idx
				if dist < 0 {
					dist = -dist
				}
				if dist < 600 && dist < bestDist {
					bestDist = dist
					best = strings.TrimSpace(rawText[span[2]:span[3]])
				}
			}
			if best != "" {
				out[i].Secondary = best
				out[i].SecretKind = "alibaba_cloud_aksk"
			}
		}
		pairedAlibaba := make(map[string]bool)
		for _, c := range out {
			if c.SecretKind == "alibaba_cloud_aksk" && c.Secondary != "" {
				pairedAlibaba[c.Secondary] = true
			}
		}
		if len(pairedAlibaba) > 0 {
			filtered := out[:0]
			for _, c := range out {
				if c.SecretKind == "alibaba_secret_key" && pairedAlibaba[c.Secret] {
					continue
				}
				filtered = append(filtered, c)
			}
			out = filtered
		}
	}
	// Remove standalone SecretAccessKey/SessionToken candidates already paired
	// with an AccessKeyId so loot does not show duplicate rows for one credential.
	if hasKind(out, "aws_access_key") {
		paired := make(map[string]bool)
		for _, c := range out {
			if c.SecretKind == "aws_access_key" {
				if c.Secondary != "" {
					paired[c.Secondary] = true
				}
				if c.SessionToken != "" {
					paired[c.SessionToken] = true
				}
			}
		}
		if len(paired) > 0 {
			filtered := out[:0]
			for _, c := range out {
				if (c.SecretKind == "aws_secret_access_key" || c.SecretKind == "aws_session_token") && paired[c.Secret] {
					continue
				}
				filtered = append(filtered, c)
			}
			out = filtered
		}
	}
	// A standalone AWS SecretAccessKey without an AccessKeyId is still a credential;
	// keep it as an unverified cloud_iam candidate so it is shown in loot.
	if !hasKind(out, "aws_access_key") {
		for _, m := range reAWSSecretOnly.FindAllStringSubmatch(rawText, -1) {
			if len(m) < 2 || IsPlaceholderSecret(m[1]) {
				continue
			}
			c := SecretCandidate{Secret: m[1], SecretKind: "aws_secret_access_key"}
			ApplyClassification(&c, ClassifySecret(c.Secret, c.SecretKind, "", rawText))
			addCand(c)
		}
	}
	// Capture an AccessKeyId referenced only via key_id/access_key field when the
	// pair label exists alongside a 40-char secret (rare wrappers such as JSON
	// {"access_key_id":"AKIA..."} are already caught by the prefix regex).

	return out, sawPlaceholder
}

func hasKind(cands []SecretCandidate, kind string) bool {
	for _, c := range cands {
		if c.SecretKind == kind {
			return true
		}
	}
	return false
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
		ctx.SessionToken = secrets[0].SessionToken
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
