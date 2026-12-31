package verifier

import (
	"net"
	"net/url"
	"regexp"
	"strings"
)

// Key origin values distinguish first-party vendor credentials from self-hosted
// gateways, agent platforms, cloud credentials, and unclassified tokens. This is
// the authoritative origin vocabulary used by the funnel, briefings, and UI.
const (
	KeyOriginOfficial       = "official"
	KeyOriginGateway        = "gateway"
	KeyOriginAgentPlatform  = "agent_platform"
	KeyOriginCloudIAM       = "cloud_iam"
	KeyOriginCredential     = "credential"
	KeyOriginInfrastructure = "infrastructure"
	KeyOriginUnknown        = "unknown"
)

// SecretClassification is the deterministic, offline classification of one
// credential candidate. No network calls are performed here.
type SecretClassification struct {
	Provider string // canonical provider id (openai, claude, aistudio, litellm, new_api, ...)
	Kind     string // secret kind used by verifier selection (openai, gemini, litellm, ...)
	Origin   string // official | gateway | agent_platform | cloud_iam | credential | unknown
	Category string // verifier domain: ai-llm, cloud-iam, data-infra, general
	Reason   string // why this classification was chosen (for auditing)
}

type officialVendorHost struct {
	provider string
	kind     string
	suffixes []string
	exact    []string
}

// Official first-party vendor API hosts. Suffixes are matched after a dot so
// example.test can never spoof api.openai.com.
var officialVendorHosts = []officialVendorHost{
	{provider: "openai", kind: "openai", exact: []string{"api.openai.com"}, suffixes: []string{"openai.com"}},
	{provider: "claude", kind: "anthropic", exact: []string{"api.anthropic.com"}, suffixes: []string{"anthropic.com"}},
	{provider: "aistudio", kind: "gemini", exact: []string{"generativelanguage.googleapis.com", "aistudio.google.com", "makersuite.google.com"}},
	{provider: "vertex_ai", kind: "vertex_express", exact: []string{"aiplatform.googleapis.com", "vertexai.googleapis.com"}},
	{provider: "aws_bedrock", kind: "aws_bedrock_api_key", exact: []string{"bedrock.amazonaws.com", "bedrock-runtime.amazonaws.com"}},
	{provider: "azure_openai", kind: "azure_openai", suffixes: []string{"openai.azure.com", "cognitiveservices.azure.com", "services.ai.azure.com"}},
	{provider: "openrouter", kind: "openrouter", exact: []string{"openrouter.ai", "api.openrouter.ai"}, suffixes: []string{"openrouter.ai"}},
	{provider: "deepseek", kind: "deepseek", exact: []string{"api.deepseek.com"}, suffixes: []string{"deepseek.com"}},
	{provider: "groq", kind: "groq", exact: []string{"api.groq.com"}, suffixes: []string{"groq.com"}},
	{provider: "xai", kind: "xai", exact: []string{"api.x.ai", "x.ai"}, suffixes: []string{"x.ai"}},
	{provider: "huggingface", kind: "huggingface", exact: []string{"huggingface.co", "hf.co"}, suffixes: []string{"huggingface.co"}},
	{provider: "dashscope", kind: "dashscope", exact: []string{"dashscope.aliyuncs.com", "dashscope-intl.aliyuncs.com"}},
	{provider: "mistral", kind: "mistral", exact: []string{"api.mistral.ai"}, suffixes: []string{"mistral.ai"}},
	{provider: "cohere", kind: "cohere", exact: []string{"api.cohere.com", "api.cohere.ai"}, suffixes: []string{"cohere.com"}},
	{provider: "together", kind: "together", exact: []string{"api.together.xyz", "api.together.ai"}, suffixes: []string{"together.xyz"}},
	{provider: "perplexity", kind: "perplexity", exact: []string{"api.perplexity.ai"}, suffixes: []string{"perplexity.ai"}},
	{provider: "fireworks", kind: "fireworks", exact: []string{"api.fireworks.ai"}, suffixes: []string{"fireworks.ai"}},
	{provider: "deepinfra", kind: "deepinfra", exact: []string{"api.deepinfra.com"}, suffixes: []string{"deepinfra.com"}},
	{provider: "cerebras", kind: "cerebras", exact: []string{"api.cerebras.ai"}, suffixes: []string{"cerebras.ai"}},
	{provider: "sambanova", kind: "sambanova", exact: []string{"api.sambanova.ai"}, suffixes: []string{"sambanova.ai"}},
	{provider: "moonshot", kind: "moonshot", exact: []string{"api.moonshot.cn"}, suffixes: []string{"moonshot.cn"}},
	{provider: "zhipu", kind: "zhipu", exact: []string{"open.bigmodel.cn", "api.z.ai"}},
	{provider: "siliconflow", kind: "siliconflow", exact: []string{"api.siliconflow.cn"}, suffixes: []string{"siliconflow.cn"}},
	{provider: "volcengine", kind: "volcengine", exact: []string{"ark.cn-beijing.volces.com"}},
	{provider: "qianfan", kind: "qianfan", exact: []string{"aip.baidubce.com", "qianfan.baidubce.com"}},
	{provider: "minimax", kind: "minimax", exact: []string{"api.minimax.chat", "api.minimaxi.com"}},
	{provider: "nvidia", kind: "nvidia", exact: []string{"integrate.api.nvidia.com"}, suffixes: []string{"nvidia.com"}},
	{provider: "replicate", kind: "replicate", exact: []string{"api.replicate.com"}, suffixes: []string{"replicate.com"}},
	{provider: "tavily", kind: "tavily", exact: []string{"api.tavily.com"}, suffixes: []string{"tavily.com"}},
	{provider: "pinecone", kind: "pinecone", exact: []string{"api.pinecone.io"}, suffixes: []string{"pinecone.io"}},
	{provider: "github", kind: "github_pat", exact: []string{"api.github.com"}, suffixes: []string{"github.com"}},
	{provider: "gitlab", kind: "gitlab_pat", exact: []string{"gitlab.com"}},
	{provider: "stripe", kind: "stripe_key", exact: []string{"api.stripe.com"}},
	{provider: "slack", kind: "slack_token", exact: []string{"slack.com"}},
	{provider: "cloudflare", kind: "cloudflare_token", exact: []string{"api.cloudflare.com"}, suffixes: []string{"cloudflare.com"}},
	{provider: "digitalocean", kind: "digitalocean_token", exact: []string{"api.digitalocean.com"}, suffixes: []string{"digitalocean.com"}},
	{provider: "alibaba_cloud", kind: "alibaba_access_key", exact: []string{"dashscope.aliyuncs.com"}, suffixes: []string{"aliyuncs.com"}},
}

type gatewayMarker struct {
	marker   string
	provider string
	origin   string
}

// Gateway and agent-platform host/keyword markers. Order matters: more specific
// products are checked before generic proxy/gateway wording.
var gatewayMarkers = []gatewayMarker{
	{"litellm", "litellm", KeyOriginGateway},
	{"new-api", "new_api", KeyOriginGateway},
	{"new_api", "new_api", KeyOriginGateway},
	{"newapi", "new_api", KeyOriginGateway},
	{"one-api", "one_api", KeyOriginGateway},
	{"one_api", "one_api", KeyOriginGateway},
	{"oneapi", "one_api", KeyOriginGateway},
	{"open-webui", "open_webui", KeyOriginAgentPlatform},
	{"open_webui", "open_webui", KeyOriginAgentPlatform},
	{"openwebui", "open_webui", KeyOriginAgentPlatform},
	{"open webui", "open_webui", KeyOriginAgentPlatform},
	{"dify", "dify", KeyOriginAgentPlatform},
	{"fastgpt", "fastgpt", KeyOriginAgentPlatform},
	{"langflow", "langflow", KeyOriginAgentPlatform},
	{"flowise", "flowise", KeyOriginAgentPlatform},
	{"n8n", "n8n", KeyOriginAgentPlatform},
	{"lobechat", "lobechat", KeyOriginAgentPlatform},
	{"lobe-chat", "lobechat", KeyOriginAgentPlatform},
	{"lobe chat", "lobechat", KeyOriginAgentPlatform},
	{"librechat", "librechat", KeyOriginAgentPlatform},
	{"anythingllm", "anythingllm", KeyOriginAgentPlatform},
	{"anything llm", "anythingllm", KeyOriginAgentPlatform},
	{"agentgoat", "agentgoat", KeyOriginAgentPlatform},
	{"chatnio", "chatnio", KeyOriginAgentPlatform},
	{"coze", "coze", KeyOriginAgentPlatform},
	{"comfyui", "comfyui", KeyOriginAgentPlatform},
	{"gradio", "gradio", KeyOriginAgentPlatform},
	{"localai", "localai", KeyOriginGateway},
	{"lmstudio", "lmstudio", KeyOriginGateway},
	{"lm studio", "lmstudio", KeyOriginGateway},
	{"fastchat", "fastchat", KeyOriginGateway},
	{"ollama", "ollama", KeyOriginGateway},
	{"vllm", "vllm", KeyOriginGateway},
	{"llama.cpp", "llamacpp", KeyOriginGateway},
	{"llamacpp", "llamacpp", KeyOriginGateway},
}

type keyLabelPattern struct {
	re       *regexp.Regexp
	provider string
	kind     string
}

var officialLabelPatterns = []keyLabelPattern{
	{regexp.MustCompile(`(?i)\bANTHROPIC_(?:API_)?KEY\b|\bCLAUDE_API_KEY\b`), "claude", "anthropic"},
	{regexp.MustCompile(`(?i)\bOPENAI_(?:API_)?KEY\b|\bOPENAI_PROJECT_KEY\b`), "openai", "openai"},
	{regexp.MustCompile(`(?i)\b(?:GEMINI|GOOGLE_AI_STUDIO|GOOGLE_GENAI|GOOGLE_GENERATIVE_AI|GOOGLE_API)(?:_API)?_KEY\b`), "aistudio", "gemini"},
	{regexp.MustCompile(`(?i)\b(?:VERTEX|VERTEX_AI|GOOGLE_VERTEX)_(?:API_)?KEY\b`), "vertex_ai", "vertex_express"},
	{regexp.MustCompile(`(?i)\b(?:AWS_BEARER_TOKEN_BEDROCK|BEDROCK_API_KEY|BEDROCK_BEARER_TOKEN)\b`), "aws_bedrock", "aws_bedrock_api_key"},
	{regexp.MustCompile(`(?i)\bDEEPSEEK_(?:API_)?KEY\b`), "deepseek", "deepseek"},
	{regexp.MustCompile(`(?i)\bDASHSCOPE_(?:API_)?KEY\b|\bQWEN_API_KEY\b|\bBAILIAN_API_KEY\b`), "dashscope", "dashscope"},
	{regexp.MustCompile(`(?i)\bOPENROUTER_(?:API_)?KEY\b`), "openrouter", "openrouter"},
	{regexp.MustCompile(`(?i)\bGROQ_(?:API_)?KEY\b`), "groq", "groq"},
	{regexp.MustCompile(`(?i)\bXAI_(?:API_)?KEY\b`), "xai", "xai"},
	{regexp.MustCompile(`(?i)\b(?:HUGGINGFACE|HF)_(?:HUB_)?(?:API_)?TOKEN\b`), "huggingface", "huggingface"},
	{regexp.MustCompile(`(?i)\bMISTRAL_(?:API_)?KEY\b`), "mistral", "mistral"},
	{regexp.MustCompile(`(?i)\b(?:COHERE_API_KEY|CO_API_KEY|COHERE_KEY)\b`), "cohere", "cohere"},
	{regexp.MustCompile(`(?i)\bTOGETHER_(?:API_)?KEY\b`), "together", "together"},
	{regexp.MustCompile(`(?i)\b(?:PERPLEXITY|PPLX)_(?:API_)?KEY\b`), "perplexity", "perplexity"},
	{regexp.MustCompile(`(?i)\b(?:FIREWORKS|FIREWORKS_AI)_(?:API_)?KEY\b`), "fireworks", "fireworks"},
	{regexp.MustCompile(`(?i)\bDEEPINFRA_(?:API_)?KEY\b`), "deepinfra", "deepinfra"},
	{regexp.MustCompile(`(?i)\bCEREBRAS_(?:API_)?KEY\b`), "cerebras", "cerebras"},
	{regexp.MustCompile(`(?i)\bSAMBANOVA_(?:API_)?KEY\b`), "sambanova", "sambanova"},
	{regexp.MustCompile(`(?i)\b(?:NVIDIA_NIM|NVIDIA)_(?:API_)?KEY\b`), "nvidia", "nvidia"},
	{regexp.MustCompile(`(?i)\bREPLICATE_API_TOKEN\b`), "replicate", "replicate"},
	{regexp.MustCompile(`(?i)\bTAVILY_API_KEY\b`), "tavily", "tavily"},
	{regexp.MustCompile(`(?i)\bPINECONE_API_KEY\b`), "pinecone", "pinecone"},
	{regexp.MustCompile(`(?i)\b(?:MOONSHOT|KIMI)_(?:API_)?KEY\b`), "moonshot", "moonshot"},
	{regexp.MustCompile(`(?i)\b(?:ZHIPU(?:AI)?|BIGMODEL)_(?:API_)?KEY\b`), "zhipu", "zhipu"},
	{regexp.MustCompile(`(?i)\bSILICONFLOW_(?:API_)?KEY\b`), "siliconflow", "siliconflow"},
	{regexp.MustCompile(`(?i)\b(?:VOLCENGINE|VOLC|ARK|DOUBAO)_(?:API_)?KEY\b|\bVOLC_ACCESSKEY\b`), "volcengine", "volcengine"},
	{regexp.MustCompile(`(?i)\b(?:QIANFAN|BAIDU|BAIDU_QIANFAN)_(?:API_)?KEY\b`), "qianfan", "qianfan"},
	{regexp.MustCompile(`(?i)\bMINIMAX_(?:API_)?KEY\b`), "minimax", "minimax"},
	{regexp.MustCompile(`(?i)\bAZURE_OPENAI_(?:API_)?KEY\b`), "azure_openai", "azure_openai"},
	{regexp.MustCompile(`(?i)\bGITHUB_(?:PAT|TOKEN|API_KEY)\b|\bGH_TOKEN\b`), "github", "github_pat"},
	{regexp.MustCompile(`(?i)\bGITLAB_(?:PAT|TOKEN|API_KEY)\b`), "gitlab", "gitlab_pat"},
	{regexp.MustCompile(`(?i)\bSTRIPE_(?:API_|SECRET_)?KEY\b`), "stripe", "stripe_key"},
	{regexp.MustCompile(`(?i)\bSLACK_(?:BOT_|API_)?TOKEN\b`), "slack", "slack_token"},
	{regexp.MustCompile(`(?i)\b(?:CLOUDFLARE_API_TOKEN|CF_API_TOKEN|CLOUDFLARE_API_KEY|CLOUDFLARE_GLOBAL_API_KEY)\b`), "cloudflare", "cloudflare_token"},
	{regexp.MustCompile(`(?i)\b(?:DIGITALOCEAN_ACCESS_TOKEN|DIGITALOCEAN_TOKEN|DO_API_TOKEN)\b`), "digitalocean", "digitalocean_token"},
	{regexp.MustCompile(`(?i)\b(?:ALIBABA|ALIYUN)_ACCESS_KEY_SECRET\b|\bALIBABA_SECRET_KEY\b`), "alibaba_cloud", "alibaba_secret_key"},
	{regexp.MustCompile(`(?i)\b(?:DD_API_KEY|DATADOG_API_KEY)\b`), "datadog", "datadog_api_key"},
	{regexp.MustCompile(`(?i)\b(?:DD_APP_KEY|DATADOG_APP_KEY)\b`), "datadog", "datadog_app_key"},
	{regexp.MustCompile(`(?i)\bTWILIO_(?:API_KEY|API_KEY_SID|AUTH_TOKEN)\b`), "twilio", "twilio_api_key"},
	{regexp.MustCompile(`(?i)\bAWS_SECRET_ACCESS_KEY\b|\bAWS_SECRET_KEY\b`), "aws_iam", "aws_secret_access_key"},
	{regexp.MustCompile(`(?i)\bAWS_SESSION_TOKEN\b`), "aws_iam", "aws_session_token"},
}

var gatewayLabelPatterns = []keyLabelPattern{
	{regexp.MustCompile(`(?i)\bLITELLM_(?:MASTER_|API_|PROXY_)?KEY\b|\bLITELLM_KEY\b`), "litellm", "litellm"},
	{regexp.MustCompile(`(?i)\bNEW_?API_(?:KEY|TOKEN)\b|\bNEWAPI_(?:KEY|TOKEN)\b`), "new_api", "new_api"},
	{regexp.MustCompile(`(?i)\bONE_?API_(?:KEY|TOKEN)\b|\bONEAPI_(?:KEY|TOKEN)\b`), "one_api", "one_api"},
	{regexp.MustCompile(`(?i)\bDIFY_(?:API_|APP_|DATASET_)?KEY\b`), "dify", "dify"},
	{regexp.MustCompile(`(?i)\bOPEN_?WEBUI_(?:API_)?KEY\b`), "open_webui", "open_webui"},
	{regexp.MustCompile(`(?i)\bLANGFLOW_(?:API_)?KEY\b`), "langflow", "langflow"},
	{regexp.MustCompile(`(?i)\bFLOWISE_(?:API_)?KEY\b`), "flowise", "flowise"},
	{regexp.MustCompile(`(?i)\bN8N_API_KEY\b`), "n8n", "n8n"},
	{regexp.MustCompile(`(?i)\bFASTGPT_(?:API_)?KEY\b`), "fastgpt", "fastgpt"},
	{regexp.MustCompile(`(?i)\bAGENTGOAT\w*\b`), "agentgoat", "agentgoat"},
}

type officialPrefixRule struct {
	prefixes []string
	provider string
	kind     string
	origin   string
	category string
}

var officialPrefixRules = []officialPrefixRule{
	{[]string{"sk-ant-"}, "claude", "anthropic", KeyOriginOfficial, "ai-llm"},
	{[]string{"sk-or-v1-"}, "openrouter", "openrouter", KeyOriginOfficial, "ai-llm"},
	{[]string{"sk-proj-", "sk-svcacct-", "sk-admin-"}, "openai", "openai", KeyOriginOfficial, "ai-llm"},
	{[]string{"gsk_"}, "groq", "groq", KeyOriginOfficial, "ai-llm"},
	{[]string{"xai-"}, "xai", "xai", KeyOriginOfficial, "ai-llm"},
	{[]string{"hf_", "api_org_"}, "huggingface", "huggingface", KeyOriginOfficial, "ai-llm"},
	{[]string{"pplx-"}, "perplexity", "perplexity", KeyOriginOfficial, "ai-llm"},
	{[]string{"csk-", "csk_"}, "cerebras", "cerebras", KeyOriginOfficial, "ai-llm"},
	{[]string{"nvapi-"}, "nvidia", "nvidia", KeyOriginOfficial, "ai-llm"},
	{[]string{"r8_"}, "replicate", "replicate", KeyOriginOfficial, "ai-llm"},
	{[]string{"tvly-"}, "tavily", "tavily", KeyOriginOfficial, "ai-llm"},
	{[]string{"pcsk_"}, "pinecone", "pinecone", KeyOriginOfficial, "ai-llm"},
	{[]string{"bce-v3/ALTAK-"}, "qianfan", "qianfan", KeyOriginOfficial, "ai-llm"},
	{[]string{"AIza"}, "aistudio", "gemini", KeyOriginOfficial, "ai-llm"},
	{[]string{"AQ."}, "aistudio", "gemini", KeyOriginOfficial, "ai-llm"},
	{[]string{"ABSK", "bedrock-api-key-"}, "aws_bedrock", "aws_bedrock_api_key", KeyOriginOfficial, "ai-llm"},
	{[]string{"ghp_", "github_pat_", "gho_", "ghs_", "ghr_", "ghu_"}, "github", "github_pat", KeyOriginCloudIAM, "cloud-iam"},
	{[]string{"glpat-", "glrt-", "gldt-", "glcbt-", "gloas-", "glptt-", "glsoat-", "glft-", "glffct-", "glimt-"}, "gitlab", "gitlab_pat", KeyOriginCloudIAM, "cloud-iam"},
	{[]string{"xoxb-", "xoxp-", "xoxa-", "xoxr-", "xoxs-", "xapp-"}, "slack", "slack_token", KeyOriginCloudIAM, "cloud-iam"},
	{[]string{"sk_live_", "rk_live_", "sk_prod_", "rk_prod_", "sk_test_", "rk_test_"}, "stripe", "stripe_key", KeyOriginCloudIAM, "cloud-iam"},
	{[]string{"AKIA", "ASIA", "ABIA", "ACCA", "A3T", "AGPA", "AIDA", "AROA", "AIPA", "ANPA", "ANVA"}, "aws_iam", "aws_access_key", KeyOriginCloudIAM, "cloud-iam"},
	{[]string{"ya29."}, "google_oauth", "google_access_token", KeyOriginCloudIAM, "cloud-iam"},
	{[]string{"1//"}, "google_oauth", "google_refresh_token", KeyOriginCloudIAM, "cloud-iam"},
	{[]string{"GOCSPX-"}, "google_oauth", "google_client_secret", KeyOriginCloudIAM, "cloud-iam"},
	{[]string{"dop_v1_", "doo_v1_", "dor_v1_"}, "digitalocean", "digitalocean_token", KeyOriginCloudIAM, "cloud-iam"},
	{[]string{"LTAI"}, "alibaba_cloud", "alibaba_access_key", KeyOriginCloudIAM, "cloud-iam"},
	{[]string{"SG."}, "sendgrid", "sendgrid_key", KeyOriginCloudIAM, "cloud-iam"},
	{[]string{"sntryu_", "sntrys_"}, "sentry", "sentry_token", KeyOriginCloudIAM, "cloud-iam"},
	{[]string{"npm_"}, "npm", "npm_token", KeyOriginCloudIAM, "cloud-iam"},
	{[]string{"pypi-"}, "pypi", "pypi_token", KeyOriginCloudIAM, "cloud-iam"},
	{[]string{"glsa_"}, "grafana", "grafana_token", KeyOriginCloudIAM, "cloud-iam"},
}

var (
	reURLForClassify = regexp.MustCompile(`https?://[^\s"'` + "`" + `<>)\]]+`)
	reDifyAppKey     = regexp.MustCompile(`\bapp-[A-Za-z0-9]{16,}\b`)
	reDifyDatasetKey = regexp.MustCompile(`\bdataset-[A-Za-z0-9]{16,}\b`)
)

// ClassifySecret deterministically classifies a credential candidate using secret
// shape, nearby credential labels, endpoint host, and finding text. It performs no
// network I/O and never reports self-hosted gateway / agent-platform tokens as
// official vendor keys.
func ClassifySecret(secret, secretKind, baseURL, rawText string) SecretClassification {
	sec := strings.TrimSpace(secret)
	kind := strings.ToLower(strings.TrimSpace(secretKind))
	hay := strings.ToLower(rawText)
	window := strings.ToLower(secretContextWindows(rawText, sec, 140, 90))
	directLabel := directSecretLabel(rawText, sec)
	host := hostOfURL(baseURL)
	if host == "" {
		// Only trust a URL near the secret itself, never an unrelated URL elsewhere
		// in a multi-key finding dump.
		if m := reURLForClassify.FindString(window); m != "" {
			host = hostOfURL(m)
		}
	}

	// 1. Direct gateway/agent-platform credential labels win over generic sk- shape:
	// a bare sk-* value labeled LITELLM_API_KEY / NEW_API_KEY is a gateway token.
	// Only the label directly assigning THIS secret is used so sibling keys in the
	// same env/config dump never contaminate each other.
	if directLabel != "" {
		if p, k := matchLabel(directLabel, gatewayLabelPatterns); p != "" {
			origin := gatewayOriginForProvider(p)
			return SecretClassification{Provider: p, Kind: k, Origin: origin, Category: "ai-llm", Reason: "gateway/platform credential label " + directLabel}
		}
	}

	// 2. Distinctive official first-party key prefixes.
	if sec != "" {
		for _, r := range officialPrefixRules {
			for _, pf := range r.prefixes {
				if strings.HasPrefix(sec, pf) {
					provider, k := r.provider, r.kind
					if provider == "aws_iam" && strings.Contains(hay, "bedrock") {
						provider = "aws_bedrock"
					}
					// Google AQ. keys are issued for BOTH AI Studio (auth keys) and
					// Vertex AI Express; the prefix alone cannot distinguish them.
					// Default to AI Studio; explicit Vertex labels/context/endpoint
					// override to vertex_ai.
					if pf == "AQ." && aqHasVertexContext(hay, window, directLabel, host) {
						provider, k = "vertex_ai", "vertex_express"
					}
					return SecretClassification{Provider: provider, Kind: k, Origin: r.origin, Category: r.category, Reason: "official key prefix " + pf}
				}
			}
		}
	}

	// 3. Structured JSON cloud credentials.
	structKey := strings.TrimSpace(sec)
	hasSAJSON := strings.Contains(structKey, `"type"`) && strings.Contains(structKey, `"service_account"`) && strings.Contains(structKey, "PRIVATE KEY")
	hasOAuthJSON := strings.Contains(structKey, `"type"`) && strings.Contains(structKey, `"authorized_user"`) && strings.Contains(structKey, `"refresh_token"`)
	hasExtJSON := strings.Contains(structKey, `"type"`) && strings.Contains(structKey, `"external_account"`)
	if hasSAJSON || hasOAuthJSON || hasExtJSON {
		// Structured cloud credentials are unambiguous regardless of the
		// caller-supplied secretKind (which may already be normalized).
		if hasSAJSON {
			if strings.Contains(hay, "vertex") || strings.Contains(hay, "aiplatform") {
				return SecretClassification{Provider: "vertex_ai", Kind: "gcp_service_account", Origin: KeyOriginCloudIAM, Category: "ai-llm", Reason: "GCP service account JSON with Vertex context"}
			}
			return SecretClassification{Provider: "gcp_iam", Kind: "gcp_service_account", Origin: KeyOriginCloudIAM, Category: "cloud-iam", Reason: "GCP service account JSON"}
		}
		if hasOAuthJSON {
			if strings.Contains(hay, "vertex") || strings.Contains(hay, "aiplatform") {
				return SecretClassification{Provider: "vertex_ai", Kind: "google_oauth", Origin: KeyOriginCloudIAM, Category: "ai-llm", Reason: "Google OAuth authorized_user JSON with Vertex context"}
			}
			return SecretClassification{Provider: "google_oauth", Kind: "google_oauth", Origin: KeyOriginCloudIAM, Category: "cloud-iam", Reason: "Google OAuth authorized_user JSON"}
		}
		return SecretClassification{Provider: "google_oauth", Kind: "google_external_account", Origin: KeyOriginCloudIAM, Category: "cloud-iam", Reason: "Google external_account workload identity JSON"}
	}

	// 4. Dify / platform-specific token shapes.
	if sec != "" && (reDifyAppKey.MatchString(sec) || reDifyDatasetKey.MatchString(sec) || kind == "dify") {
		return SecretClassification{Provider: "dify", Kind: "dify", Origin: KeyOriginAgentPlatform, Category: "ai-llm", Reason: "Dify platform token shape"}
	}

	gwProvider, gwOrigin := gatewayProviderFromContext(hay, window, host)

	// 5a. Cloud/IAM kinds are unambiguous and never become self-hosted gateways.
	switch kind {
	case "github_pat", "github":
		return SecretClassification{Provider: "github", Kind: "github_pat", Origin: KeyOriginCloudIAM, Category: "cloud-iam", Reason: "GitHub token kind"}
	case "gitlab_pat", "gitlab":
		return SecretClassification{Provider: "gitlab", Kind: "gitlab_pat", Origin: KeyOriginCloudIAM, Category: "cloud-iam", Reason: "GitLab token kind"}
	case "stripe_key", "stripe":
		return SecretClassification{Provider: "stripe", Kind: "stripe_key", Origin: KeyOriginCloudIAM, Category: "cloud-iam", Reason: "Stripe key kind"}
	case "slack_token", "slack":
		return SecretClassification{Provider: "slack", Kind: "slack_token", Origin: KeyOriginCloudIAM, Category: "cloud-iam", Reason: "Slack token kind"}
	case "aws_access_key", "aws_aksk", "aws_iam", "aws":
		if strings.Contains(hay, "bedrock") {
			return SecretClassification{Provider: "aws_bedrock", Kind: "aws_access_key", Origin: KeyOriginCloudIAM, Category: "cloud-iam", Reason: "AWS credentials with Bedrock context"}
		}
		return SecretClassification{Provider: "aws_iam", Kind: "aws_access_key", Origin: KeyOriginCloudIAM, Category: "cloud-iam", Reason: "AWS access key kind"}
	case "aws_secret_access_key":
		if strings.Contains(hay, "bedrock") {
			return SecretClassification{Provider: "aws_bedrock", Kind: "aws_secret_access_key", Origin: KeyOriginCloudIAM, Category: "ai-llm", Reason: "AWS SecretAccessKey with Bedrock context"}
		}
		return SecretClassification{Provider: "aws_iam", Kind: "aws_secret_access_key", Origin: KeyOriginCloudIAM, Category: "cloud-iam", Reason: "AWS SecretAccessKey"}
	case "aws_session_token":
		return SecretClassification{Provider: "aws_iam", Kind: "aws_session_token", Origin: KeyOriginCloudIAM, Category: "cloud-iam", Reason: "AWS session token"}
	case "aws_bedrock_api_key", "bedrock_key", "bedrock_bearer", "bedrock":
		return SecretClassification{Provider: "aws_bedrock", Kind: "aws_bedrock_api_key", Origin: KeyOriginOfficial, Category: "ai-llm", Reason: "Amazon Bedrock API bearer key"}
	case "gcp_service_account":
		if strings.Contains(hay, "vertex") || strings.Contains(hay, "aiplatform") {
			return SecretClassification{Provider: "vertex_ai", Kind: "gcp_service_account", Origin: KeyOriginCloudIAM, Category: "ai-llm", Reason: "GCP service account with Vertex context"}
		}
		return SecretClassification{Provider: "gcp_iam", Kind: "gcp_service_account", Origin: KeyOriginCloudIAM, Category: "cloud-iam", Reason: "GCP service account JSON"}
	case "google_oauth":
		if strings.Contains(hay, "vertex") || strings.Contains(hay, "aiplatform") {
			return SecretClassification{Provider: "vertex_ai", Kind: "google_oauth", Origin: KeyOriginCloudIAM, Category: "ai-llm", Reason: "Google OAuth authorized_user with Vertex context"}
		}
		return SecretClassification{Provider: "google_oauth", Kind: "google_oauth", Origin: KeyOriginCloudIAM, Category: "cloud-iam", Reason: "Google OAuth credential"}
	case "google_access_token", "google_refresh_token", "google_client_secret":
		return SecretClassification{Provider: "google_oauth", Kind: kind, Origin: KeyOriginCloudIAM, Category: "cloud-iam", Reason: "Google OAuth token"}
	case "google_external_account":
		return SecretClassification{Provider: "google_oauth", Kind: "google_external_account", Origin: KeyOriginCloudIAM, Category: "cloud-iam", Reason: "Google external_account JSON"}
	}

	// 5b. Explicit AI vendor kinds from the extractor (patterns/contextual
	// labels) are official unless gateway/agent-platform evidence is present.
	if gwProvider == "" && kind != "openai" && kind != "openai_compatible" && kind != "" {
		switch kind {
		case "anthropic", "claude":
			return SecretClassification{Provider: "claude", Kind: "anthropic", Origin: KeyOriginOfficial, Category: "ai-llm", Reason: "Anthropic key kind"}
		case "gemini", "aistudio", "gemini_api":
			return SecretClassification{Provider: "aistudio", Kind: "gemini", Origin: KeyOriginOfficial, Category: "ai-llm", Reason: "Gemini/AI Studio key kind"}
		case "vertex_express", "vertex_ai", "vertex":
			return SecretClassification{Provider: "vertex_ai", Kind: "vertex_express", Origin: KeyOriginOfficial, Category: "ai-llm", Reason: "Vertex key kind"}
		case "aws_bedrock_api_key", "bedrock_key", "bedrock_bearer", "bedrock":
			return SecretClassification{Provider: "aws_bedrock", Kind: "aws_bedrock_api_key", Origin: KeyOriginOfficial, Category: "ai-llm", Reason: "Amazon Bedrock API bearer key"}
		case "openrouter":
			return SecretClassification{Provider: "openrouter", Kind: "openrouter", Origin: KeyOriginOfficial, Category: "ai-llm", Reason: "OpenRouter key kind"}
		case "groq":
			return SecretClassification{Provider: "groq", Kind: "groq", Origin: KeyOriginOfficial, Category: "ai-llm", Reason: "Groq key kind"}
		case "xai":
			return SecretClassification{Provider: "xai", Kind: "xai", Origin: KeyOriginOfficial, Category: "ai-llm", Reason: "xAI key kind"}
		case "huggingface":
			return SecretClassification{Provider: "huggingface", Kind: "huggingface", Origin: KeyOriginOfficial, Category: "ai-llm", Reason: "HuggingFace token kind"}
		case "deepseek":
			if gwProvider == "" {
				return SecretClassification{Provider: "deepseek", Kind: "deepseek", Origin: KeyOriginOfficial, Category: "ai-llm", Reason: "DeepSeek contextual key"}
			}
		case "dashscope":
			if gwProvider == "" {
				return SecretClassification{Provider: "dashscope", Kind: "dashscope", Origin: KeyOriginOfficial, Category: "ai-llm", Reason: "DashScope contextual key"}
			}
		case "azure_openai":
			return SecretClassification{Provider: "azure_openai", Kind: "azure_openai", Origin: KeyOriginOfficial, Category: "ai-llm", Reason: "Azure OpenAI key kind"}
		case "mistral":
			return SecretClassification{Provider: "mistral", Kind: "mistral", Origin: KeyOriginOfficial, Category: "ai-llm", Reason: "Mistral key kind"}
		case "cohere":
			return SecretClassification{Provider: "cohere", Kind: "cohere", Origin: KeyOriginOfficial, Category: "ai-llm", Reason: "Cohere key kind"}
		case "together":
			return SecretClassification{Provider: "together", Kind: "together", Origin: KeyOriginOfficial, Category: "ai-llm", Reason: "Together key kind"}
		case "perplexity":
			return SecretClassification{Provider: "perplexity", Kind: "perplexity", Origin: KeyOriginOfficial, Category: "ai-llm", Reason: "Perplexity key kind"}
		case "fireworks":
			return SecretClassification{Provider: "fireworks", Kind: "fireworks", Origin: KeyOriginOfficial, Category: "ai-llm", Reason: "Fireworks key kind"}
		case "deepinfra":
			return SecretClassification{Provider: "deepinfra", Kind: "deepinfra", Origin: KeyOriginOfficial, Category: "ai-llm", Reason: "DeepInfra key kind"}
		case "cerebras":
			return SecretClassification{Provider: "cerebras", Kind: "cerebras", Origin: KeyOriginOfficial, Category: "ai-llm", Reason: "Cerebras key kind"}
		case "sambanova":
			return SecretClassification{Provider: "sambanova", Kind: "sambanova", Origin: KeyOriginOfficial, Category: "ai-llm", Reason: "SambaNova key kind"}
		case "dify":
			return SecretClassification{Provider: "dify", Kind: "dify", Origin: KeyOriginAgentPlatform, Category: "ai-llm", Reason: "Dify platform key kind"}
		case "moonshot":
			return SecretClassification{Provider: "moonshot", Kind: "moonshot", Origin: KeyOriginOfficial, Category: "ai-llm", Reason: "Moonshot key kind"}
		case "zhipu":
			return SecretClassification{Provider: "zhipu", Kind: "zhipu", Origin: KeyOriginOfficial, Category: "ai-llm", Reason: "Zhipu key kind"}
		case "siliconflow":
			return SecretClassification{Provider: "siliconflow", Kind: "siliconflow", Origin: KeyOriginOfficial, Category: "ai-llm", Reason: "SiliconFlow key kind"}
		case "volcengine":
			return SecretClassification{Provider: "volcengine", Kind: "volcengine", Origin: KeyOriginOfficial, Category: "ai-llm", Reason: "Volcengine Ark key kind"}
		case "qianfan":
			return SecretClassification{Provider: "qianfan", Kind: "qianfan", Origin: KeyOriginOfficial, Category: "ai-llm", Reason: "Qianfan key kind"}
		case "minimax":
			return SecretClassification{Provider: "minimax", Kind: "minimax", Origin: KeyOriginOfficial, Category: "ai-llm", Reason: "MiniMax key kind"}
		case "nvidia":
			return SecretClassification{Provider: "nvidia", Kind: "nvidia", Origin: KeyOriginOfficial, Category: "ai-llm", Reason: "NVIDIA NIM key kind"}
		case "replicate":
			return SecretClassification{Provider: "replicate", Kind: "replicate", Origin: KeyOriginOfficial, Category: "ai-llm", Reason: "Replicate token kind"}
		case "tavily":
			return SecretClassification{Provider: "tavily", Kind: "tavily", Origin: KeyOriginOfficial, Category: "ai-llm", Reason: "Tavily key kind"}
		case "pinecone":
			return SecretClassification{Provider: "pinecone", Kind: "pinecone", Origin: KeyOriginOfficial, Category: "ai-llm", Reason: "Pinecone key kind"}
		case "cloudflare_token":
			return SecretClassification{Provider: "cloudflare", Kind: "cloudflare_token", Origin: KeyOriginCloudIAM, Category: "cloud-iam", Reason: "Cloudflare API token"}
		case "digitalocean_token":
			return SecretClassification{Provider: "digitalocean", Kind: "digitalocean_token", Origin: KeyOriginCloudIAM, Category: "cloud-iam", Reason: "DigitalOcean token"}
		case "alibaba_access_key":
			return SecretClassification{Provider: "alibaba_cloud", Kind: "alibaba_access_key", Origin: KeyOriginCloudIAM, Category: "cloud-iam", Reason: "Alibaba Cloud AccessKey ID"}
		case "alibaba_cloud_aksk":
			return SecretClassification{Provider: "alibaba_cloud", Kind: "alibaba_access_key", Origin: KeyOriginCloudIAM, Category: "cloud-iam", Reason: "Alibaba Cloud AccessKey pair"}
		case "alibaba_secret_key":
			return SecretClassification{Provider: "alibaba_cloud", Kind: "alibaba_secret_key", Origin: KeyOriginCloudIAM, Category: "cloud-iam", Reason: "Alibaba Cloud AccessKey Secret"}
		case "sendgrid_key":
			return SecretClassification{Provider: "sendgrid", Kind: "sendgrid_key", Origin: KeyOriginCloudIAM, Category: "cloud-iam", Reason: "SendGrid API key"}
		case "datadog_api_key":
			return SecretClassification{Provider: "datadog", Kind: "datadog_api_key", Origin: KeyOriginCloudIAM, Category: "cloud-iam", Reason: "Datadog API key"}
		case "datadog_app_key":
			return SecretClassification{Provider: "datadog", Kind: "datadog_app_key", Origin: KeyOriginCloudIAM, Category: "cloud-iam", Reason: "Datadog application key"}
		case "sentry_token":
			return SecretClassification{Provider: "sentry", Kind: "sentry_token", Origin: KeyOriginCloudIAM, Category: "cloud-iam", Reason: "Sentry token"}
		case "npm_token":
			return SecretClassification{Provider: "npm", Kind: "npm_token", Origin: KeyOriginCloudIAM, Category: "cloud-iam", Reason: "npm access token"}
		case "pypi_token":
			return SecretClassification{Provider: "pypi", Kind: "pypi_token", Origin: KeyOriginCloudIAM, Category: "cloud-iam", Reason: "PyPI upload token"}
		case "twilio_api_key":
			return SecretClassification{Provider: "twilio", Kind: "twilio_api_key", Origin: KeyOriginCloudIAM, Category: "cloud-iam", Reason: "Twilio credential"}
		case "azure_ad_client_secret":
			return SecretClassification{Provider: "azure_cloud", Kind: "azure_ad_client_secret", Origin: KeyOriginCloudIAM, Category: "cloud-iam", Reason: "Azure AD client secret"}
		case "private_key":
			return SecretClassification{Provider: "", Kind: "private_key", Origin: KeyOriginCloudIAM, Category: "cloud-iam", Reason: "PEM private key"}
		}
	}

	// 6. Official vendor hostname (only when the candidate itself is a key-like
	// token or explicitly labeled as a vendor credential).
	if host != "" && gwProvider == "" {
		if provider, k := officialProviderForHost(host); provider != "" {
			if sec == "" || looksLikeSecretValue(sec) || kind != "" {
				return SecretClassification{Provider: provider, Kind: k, Origin: KeyOriginOfficial, Category: "ai-llm", Reason: "official vendor endpoint host " + host}
			}
		}
	}

	// 6. Official credential labels directly assigning this secret.
	if sec != "" && directLabel != "" {
		if p, k := matchLabel(directLabel, officialLabelPatterns); p != "" {
			if origin := originForProvider(p); origin != "" {
				return SecretClassification{Provider: p, Kind: k, Origin: origin, Category: categoryForProvider(p), Reason: "official credential label " + directLabel}
			}
		}
	}

	// 7. Bare sk- / openai-compatible shaped tokens need endpoint or context proof.
	skLike := strings.HasPrefix(sec, "sk-") || kind == "openai" || kind == "deepseek" || kind == "dashscope" ||
		kind == "openai_compatible" || kind == "litellm" || kind == "one_api" || kind == "new_api" || kind == "ai_gateway"
	if skLike {
		// Gateway/agent-platform markers in the local window, host, or finding
		// text must be resolved before generic vendor wording (a LiteLLM key in
		// an "OpenAI-compatible" gateway is still a gateway key).
		if gwProvider != "" {
			return SecretClassification{Provider: gwProvider, Kind: gwProvider, Origin: gwOrigin, Category: "ai-llm", Reason: "self-hosted gateway / agent platform context"}
		}

		// Legacy bare sk- keys with explicit official provider context and no
		// gateway evidence. OpenAI mentions must be unambiguous (not "compatible").
		if p, k := matchVendorText(window); p != "" {
			keywords := []string{"api.openai.com", "openai_api_key", "openai api key", "openai 官方", "official openai"}
			if p != "openai" || containsAnySub(hay, keywords...) {
				return SecretClassification{Provider: p, Kind: k, Origin: KeyOriginOfficial, Category: "ai-llm", Reason: "official vendor context in local window"}
			}
		}
		if p, k := matchVendorText(hay); p != "" {
			if p != "openai" || containsAnySub(hay, "api.openai.com", "openai_api_key", "openai api key", "openai 官方", "official openai") {
				return SecretClassification{Provider: p, Kind: k, Origin: KeyOriginOfficial, Category: "ai-llm", Reason: "official vendor context"}
			}
		}

		// Known contextual kinds from the extractor (deepseek/dashscope) remain
		// official unless gateway evidence was found above.
		if kind == "deepseek" {
			return SecretClassification{Provider: "deepseek", Kind: "deepseek", Origin: KeyOriginOfficial, Category: "ai-llm", Reason: "DeepSeek contextual key"}
		}
		if kind == "dashscope" {
			return SecretClassification{Provider: "dashscope", Kind: "dashscope", Origin: KeyOriginOfficial, Category: "ai-llm", Reason: "DashScope contextual key"}
		}

		// Ambiguous bare sk- token: do NOT mark it as an official OpenAI key.
		return SecretClassification{Provider: "", Kind: "openai_compatible", Origin: KeyOriginUnknown, Category: "ai-llm", Reason: "ambiguous sk- token without official vendor endpoint or gateway label"}
	}

	// 8. Known non-AI cloud/IAM and generic kinds.
	switch kind {
	case "anthropic", "claude":
		return SecretClassification{Provider: "claude", Kind: "anthropic", Origin: KeyOriginOfficial, Category: "ai-llm", Reason: "Anthropic key kind"}
	case "gemini", "aistudio":
		return SecretClassification{Provider: "aistudio", Kind: "gemini", Origin: KeyOriginOfficial, Category: "ai-llm", Reason: "Gemini/AI Studio key kind"}
	case "vertex_express", "vertex_ai":
		return SecretClassification{Provider: "vertex_ai", Kind: "vertex_express", Origin: KeyOriginOfficial, Category: "ai-llm", Reason: "Vertex key kind"}
	case "openrouter":
		return SecretClassification{Provider: "openrouter", Kind: "openrouter", Origin: KeyOriginOfficial, Category: "ai-llm", Reason: "OpenRouter key kind"}
	case "groq":
		return SecretClassification{Provider: "groq", Kind: "groq", Origin: KeyOriginOfficial, Category: "ai-llm", Reason: "Groq key kind"}
	case "xai":
		return SecretClassification{Provider: "xai", Kind: "xai", Origin: KeyOriginOfficial, Category: "ai-llm", Reason: "xAI key kind"}
	case "huggingface":
		return SecretClassification{Provider: "huggingface", Kind: "huggingface", Origin: KeyOriginOfficial, Category: "ai-llm", Reason: "HuggingFace token kind"}
	case "gemini_api":
		return SecretClassification{Provider: "aistudio", Kind: "gemini", Origin: KeyOriginOfficial, Category: "ai-llm", Reason: "Gemini key kind"}
	case "azure_openai":
		return SecretClassification{Provider: "azure_openai", Kind: "azure_openai", Origin: KeyOriginOfficial, Category: "ai-llm", Reason: "Azure OpenAI key kind"}
	case "github_pat", "github":
		return SecretClassification{Provider: "github", Kind: "github_pat", Origin: KeyOriginCloudIAM, Category: "cloud-iam", Reason: "GitHub token kind"}
	case "gitlab_pat", "gitlab":
		return SecretClassification{Provider: "gitlab", Kind: "gitlab_pat", Origin: KeyOriginCloudIAM, Category: "cloud-iam", Reason: "GitLab token kind"}
	case "stripe_key", "stripe":
		return SecretClassification{Provider: "stripe", Kind: "stripe_key", Origin: KeyOriginCloudIAM, Category: "cloud-iam", Reason: "Stripe key kind"}
	case "slack_token", "slack":
		return SecretClassification{Provider: "slack", Kind: "slack_token", Origin: KeyOriginCloudIAM, Category: "cloud-iam", Reason: "Slack token kind"}
	case "aws_access_key", "aws_aksk", "aws_iam", "aws":
		if strings.Contains(hay, "bedrock") {
			return SecretClassification{Provider: "aws_bedrock", Kind: "aws_access_key", Origin: KeyOriginCloudIAM, Category: "cloud-iam", Reason: "AWS credentials with Bedrock context"}
		}
		return SecretClassification{Provider: "aws_iam", Kind: "aws_access_key", Origin: KeyOriginCloudIAM, Category: "cloud-iam", Reason: "AWS access key kind"}
	case "aws_secret_access_key":
		if strings.Contains(hay, "bedrock") {
			return SecretClassification{Provider: "aws_bedrock", Kind: "aws_secret_access_key", Origin: KeyOriginCloudIAM, Category: "ai-llm", Reason: "AWS SecretAccessKey with Bedrock context"}
		}
		return SecretClassification{Provider: "aws_iam", Kind: "aws_secret_access_key", Origin: KeyOriginCloudIAM, Category: "cloud-iam", Reason: "AWS SecretAccessKey"}
	case "aws_session_token":
		return SecretClassification{Provider: "aws_iam", Kind: "aws_session_token", Origin: KeyOriginCloudIAM, Category: "cloud-iam", Reason: "AWS session token"}
	case "aws_bedrock_api_key", "bedrock_key", "bedrock_bearer", "bedrock":
		return SecretClassification{Provider: "aws_bedrock", Kind: "aws_bedrock_api_key", Origin: KeyOriginOfficial, Category: "ai-llm", Reason: "Amazon Bedrock API bearer key"}
	case "gcp_service_account":
		if strings.Contains(hay, "vertex") || strings.Contains(hay, "aiplatform") {
			return SecretClassification{Provider: "vertex_ai", Kind: "gcp_service_account", Origin: KeyOriginCloudIAM, Category: "ai-llm", Reason: "GCP service account with Vertex context"}
		}
		return SecretClassification{Provider: "gcp_iam", Kind: "gcp_service_account", Origin: KeyOriginCloudIAM, Category: "cloud-iam", Reason: "GCP service account JSON"}
	case "google_oauth":
		if strings.Contains(hay, "vertex") || strings.Contains(hay, "aiplatform") {
			return SecretClassification{Provider: "vertex_ai", Kind: "google_oauth", Origin: KeyOriginCloudIAM, Category: "ai-llm", Reason: "Google OAuth authorized_user with Vertex context"}
		}
		return SecretClassification{Provider: "google_oauth", Kind: "google_oauth", Origin: KeyOriginCloudIAM, Category: "cloud-iam", Reason: "Google OAuth credential"}
	case "google_access_token", "google_refresh_token", "google_client_secret":
		return SecretClassification{Provider: "google_oauth", Kind: kind, Origin: KeyOriginCloudIAM, Category: "cloud-iam", Reason: "Google OAuth token"}
	case "google_external_account":
		return SecretClassification{Provider: "google_oauth", Kind: "google_external_account", Origin: KeyOriginCloudIAM, Category: "cloud-iam", Reason: "Google external_account JSON"}
	case "cloudflare_token":
		return SecretClassification{Provider: "cloudflare", Kind: "cloudflare_token", Origin: KeyOriginCloudIAM, Category: "cloud-iam", Reason: "Cloudflare API token"}
	case "digitalocean_token":
		return SecretClassification{Provider: "digitalocean", Kind: "digitalocean_token", Origin: KeyOriginCloudIAM, Category: "cloud-iam", Reason: "DigitalOcean token"}
	case "alibaba_access_key":
		return SecretClassification{Provider: "alibaba_cloud", Kind: "alibaba_access_key", Origin: KeyOriginCloudIAM, Category: "cloud-iam", Reason: "Alibaba Cloud AccessKey ID"}
	case "alibaba_cloud_aksk":
		return SecretClassification{Provider: "alibaba_cloud", Kind: "alibaba_access_key", Origin: KeyOriginCloudIAM, Category: "cloud-iam", Reason: "Alibaba Cloud AccessKey pair"}
	case "alibaba_secret_key":
		return SecretClassification{Provider: "alibaba_cloud", Kind: "alibaba_secret_key", Origin: KeyOriginCloudIAM, Category: "cloud-iam", Reason: "Alibaba Cloud AccessKey Secret"}
	case "sendgrid_key":
		return SecretClassification{Provider: "sendgrid", Kind: "sendgrid_key", Origin: KeyOriginCloudIAM, Category: "cloud-iam", Reason: "SendGrid API key"}
	case "datadog_api_key":
		return SecretClassification{Provider: "datadog", Kind: "datadog_api_key", Origin: KeyOriginCloudIAM, Category: "cloud-iam", Reason: "Datadog API key"}
	case "datadog_app_key":
		return SecretClassification{Provider: "datadog", Kind: "datadog_app_key", Origin: KeyOriginCloudIAM, Category: "cloud-iam", Reason: "Datadog application key"}
	case "sentry_token":
		return SecretClassification{Provider: "sentry", Kind: "sentry_token", Origin: KeyOriginCloudIAM, Category: "cloud-iam", Reason: "Sentry token"}
	case "npm_token":
		return SecretClassification{Provider: "npm", Kind: "npm_token", Origin: KeyOriginCloudIAM, Category: "cloud-iam", Reason: "npm access token"}
	case "pypi_token":
		return SecretClassification{Provider: "pypi", Kind: "pypi_token", Origin: KeyOriginCloudIAM, Category: "cloud-iam", Reason: "PyPI upload token"}
	case "twilio_api_key":
		return SecretClassification{Provider: "twilio", Kind: "twilio_api_key", Origin: KeyOriginCloudIAM, Category: "cloud-iam", Reason: "Twilio credential"}
	case "azure_ad_client_secret":
		return SecretClassification{Provider: "azure_cloud", Kind: "azure_ad_client_secret", Origin: KeyOriginCloudIAM, Category: "cloud-iam", Reason: "Azure AD client secret"}
	case "private_key":
		return SecretClassification{Provider: "", Kind: "private_key", Origin: KeyOriginCloudIAM, Category: "cloud-iam", Reason: "PEM private key"}
	case "vertex":
		return SecretClassification{Provider: "vertex_ai", Kind: "vertex_express", Origin: KeyOriginOfficial, Category: "ai-llm", Reason: "Vertex key kind"}
	case "moonshot":
		return SecretClassification{Provider: "moonshot", Kind: "moonshot", Origin: KeyOriginOfficial, Category: "ai-llm", Reason: "Moonshot key kind"}
	case "zhipu":
		return SecretClassification{Provider: "zhipu", Kind: "zhipu", Origin: KeyOriginOfficial, Category: "ai-llm", Reason: "Zhipu key kind"}
	case "siliconflow":
		return SecretClassification{Provider: "siliconflow", Kind: "siliconflow", Origin: KeyOriginOfficial, Category: "ai-llm", Reason: "SiliconFlow key kind"}
	case "volcengine":
		return SecretClassification{Provider: "volcengine", Kind: "volcengine", Origin: KeyOriginOfficial, Category: "ai-llm", Reason: "Volcengine Ark key kind"}
	case "qianfan":
		return SecretClassification{Provider: "qianfan", Kind: "qianfan", Origin: KeyOriginOfficial, Category: "ai-llm", Reason: "Qianfan key kind"}
	case "minimax":
		return SecretClassification{Provider: "minimax", Kind: "minimax", Origin: KeyOriginOfficial, Category: "ai-llm", Reason: "MiniMax key kind"}
	case "nvidia":
		return SecretClassification{Provider: "nvidia", Kind: "nvidia", Origin: KeyOriginOfficial, Category: "ai-llm", Reason: "NVIDIA NIM key kind"}
	case "replicate":
		return SecretClassification{Provider: "replicate", Kind: "replicate", Origin: KeyOriginOfficial, Category: "ai-llm", Reason: "Replicate token kind"}
	case "tavily":
		return SecretClassification{Provider: "tavily", Kind: "tavily", Origin: KeyOriginOfficial, Category: "ai-llm", Reason: "Tavily key kind"}
	case "pinecone":
		return SecretClassification{Provider: "pinecone", Kind: "pinecone", Origin: KeyOriginOfficial, Category: "ai-llm", Reason: "Pinecone key kind"}
	case "":
		// no secret: fall through to empty classification
	}

	// 9. Placeholder / unknown.
	return SecretClassification{Provider: "", Kind: kind, Origin: KeyOriginUnknown, Category: "general", Reason: "unclassified secret shape"}
}

// ClassifyCandidate returns the classification of a SecretCandidate using the
// candidate's own base URL and the provided finding context.
func ClassifyCandidate(cand SecretCandidate, baseURL, rawText string) SecretClassification {
	b := strings.TrimSpace(cand.BaseURL)
	if b == "" {
		b = baseURL
	}
	return ClassifySecret(cand.Secret, cand.SecretKind, b, rawText)
}

func matchLabel(window string, patterns []keyLabelPattern) (provider, kind string) {
	if window == "" {
		return "", ""
	}
	for _, p := range patterns {
		if p.re.MatchString(window) {
			return p.provider, p.kind
		}
	}
	return "", ""
}

func matchVendorText(text string) (provider, kind string) {
	if text == "" {
		return "", ""
	}
	// Ordered most-specific first; "azure openai" and "vertex" before plain openai.
	ordered := []struct {
		provider string
		kind     string
		words    []string
	}{
		{"claude", "anthropic", []string{"anthropic", "claude"}},
		{"openrouter", "openrouter", []string{"openrouter", "sk-or-v1"}},
		{"deepseek", "deepseek", []string{"deepseek"}},
		{"dashscope", "dashscope", []string{"dashscope", "qwen", "bailian", "通义", "阿里云百炼"}},
		{"aistudio", "gemini", []string{"ai studio", "aistudio", "generativelanguage.googleapis.com", "gemini api", "gemini key"}},
		{"azure_openai", "azure_openai", []string{"azure openai", "openai.azure.com", "cognitiveservices.azure.com", "services.ai.azure.com"}},
		{"vertex_ai", "vertex_express", []string{"vertex ai", "vertexai", "aiplatform.googleapis.com", "vertex express"}},
		{"aws_bedrock", "bedrock", []string{"aws bedrock", "bedrock", "bedrock-runtime"}},
		{"nvidia", "nvidia", []string{"integrate.api.nvidia.com", "nvidia nim", "build.nvidia.com"}},
		{"replicate", "replicate", []string{"replicate.com", "replicate api"}},
		{"tavily", "tavily", []string{"tavily.com", "tavily api"}},
		{"pinecone", "pinecone", []string{"pinecone.io", "pinecone api"}},
		{"groq", "groq", []string{"groq", "gsk_"}},
		{"xai", "xai", []string{"xai", "x.ai", "grok"}},
		{"huggingface", "huggingface", []string{"huggingface", "hugging face", "hf.co"}},
		{"mistral", "mistral", []string{"mistral"}},
		{"cohere", "cohere", []string{"cohere"}},
		{"together", "together", []string{"together ai", "together.xyz"}},
		{"perplexity", "perplexity", []string{"perplexity", "pplx"}},
		{"fireworks", "fireworks", []string{"fireworks.ai"}},
		{"deepinfra", "deepinfra", []string{"deepinfra"}},
		{"cerebras", "cerebras", []string{"cerebras"}},
		{"sambanova", "sambanova", []string{"sambanova"}},
		{"moonshot", "moonshot", []string{"moonshot", "kimi"}},
		{"zhipu", "zhipu", []string{"zhipu", "bigmodel"}},
		{"siliconflow", "siliconflow", []string{"siliconflow"}},
		{"volcengine", "volcengine", []string{"volces", "volcengine", "doubao"}},
		{"qianfan", "qianfan", []string{"qianfan", "baidubce"}},
		{"minimax", "minimax", []string{"minimax"}},
		{"openai", "openai", []string{"openai"}},
	}
	for _, v := range ordered {
		for _, w := range v.words {
			if strings.Contains(text, w) {
				return v.provider, v.kind
			}
		}
	}
	return "", ""
}

func containsAnySub(text string, needles ...string) bool {
	for _, n := range needles {
		if n != "" && strings.Contains(text, n) {
			return true
		}
	}
	return false
}

func containsGatewayWord(text string) bool {
	for _, w := range []string{"gateway", "proxy", "relay", "网关", "中转", "代理", "自部署", "self-hosted", "self hosted", "openai-compatible", "openai compatible"} {
		if strings.Contains(text, w) {
			return true
		}
	}
	return false
}

func gatewayProviderFromContext(hay, window, host string) (string, string) {
	// Hostname marker is the strongest signal (e.g., litellm.internal, newapi.example).
	if host != "" {
		for _, m := range gatewayMarkers {
			if strings.Contains(host, m.marker) {
				return m.provider, m.origin
			}
		}
	}
	if p, k := matchLabel(window, gatewayLabelPatterns); p != "" && k != "" {
		return p, gatewayOriginForProvider(p)
	}
	// Specific product markers in the finding body.
	for _, m := range gatewayMarkers {
		if strings.Contains(hay, m.marker) {
			return m.provider, m.origin
		}
	}
	// Generic gateway/proxy wording plus a non-official or private endpoint.
	aiContext := strings.Contains(hay, "sk-") || strings.Contains(hay, "llm") || strings.Contains(hay, "chat/completions") ||
		strings.Contains(hay, "/v1/models") || strings.Contains(hay, "/key/info") || strings.Contains(hay, "api key") || strings.Contains(hay, "api_key")
	if aiContext && containsGatewayWord(hay) && host != "" && officialProviderForHostHostOnly(host) == "" {
		if isPrivateOrLocalHost(host) || strings.Contains(hay, "http://") || strings.Contains(hay, "https://") {
			return "ai_gateway", KeyOriginGateway
		}
	}
	if host != "" && officialProviderForHostHostOnly(host) == "" && (isPrivateOrLocalHost(host) || hasNonStandardPort(hay)) {
		if aiContext && (strings.Contains(hay, "gateway") || strings.Contains(hay, "proxy") || containsGatewayWord(hay)) {
			return "ai_gateway", KeyOriginGateway
		}
	}
	return "", ""
}

func hasNonStandardPort(hay string) bool {
	// Common self-hosted LLM gateway ports: 4000 (LiteLLM), 3000/3001/8000/8080/11434.
	for _, p := range []string{":4000", ":11434", ":3001", ":8080/v1", ":8000/v1"} {
		if strings.Contains(hay, p) {
			return true
		}
	}
	return false
}

func gatewayOriginForProvider(provider string) string {
	for _, m := range gatewayMarkers {
		if m.provider == provider {
			return m.origin
		}
	}
	switch provider {
	case "litellm", "new_api", "one_api", "ai_gateway":
		return KeyOriginGateway
	default:
		return KeyOriginAgentPlatform
	}
}

func officialProviderForHostHostOnly(host string) string {
	if host == "" {
		return ""
	}
	host = strings.ToLower(strings.TrimSuffix(host, "."))
	for _, v := range officialVendorHosts {
		for _, ex := range v.exact {
			if host == ex {
				return v.provider
			}
		}
		for _, suf := range v.suffixes {
			if host == suf || strings.HasSuffix(host, "."+suf) {
				// api.openai.com matches openai.com suffix too; verified above.
				return v.provider
			}
		}
	}
	if strings.HasSuffix(host, "-aiplatform.googleapis.com") {
		return "vertex_ai"
	}
	if (strings.HasPrefix(host, "bedrock.") || strings.HasPrefix(host, "bedrock-runtime.") ||
		strings.HasPrefix(host, "bedrock-fips.") || strings.HasPrefix(host, "bedrock-runtime-fips.")) &&
		strings.HasSuffix(host, ".amazonaws.com") {
		return "aws_bedrock"
	}
	return ""
}

func officialProviderForHost(host string) (string, string) {
	if host == "" {
		return "", ""
	}
	host = strings.ToLower(strings.TrimSuffix(host, "."))
	for _, v := range officialVendorHosts {
		for _, ex := range v.exact {
			if host == ex {
				return v.provider, v.kind
			}
		}
		for _, suf := range v.suffixes {
			if host == suf || strings.HasSuffix(host, "."+suf) {
				return v.provider, v.kind
			}
		}
	}
	// Regional Google Vertex AI hosts: <region>-aiplatform.googleapis.com
	// and regional AWS Bedrock hosts: bedrock[-runtime].<region>.amazonaws.com.
	if strings.HasSuffix(host, "-aiplatform.googleapis.com") {
		return "vertex_ai", "vertex_express"
	}
	if strings.HasPrefix(host, "bedrock.") || strings.HasPrefix(host, "bedrock-runtime.") {
		if strings.HasSuffix(host, ".amazonaws.com") {
			return "aws_bedrock", "aws_bedrock_api_key"
		}
	}
	if strings.HasPrefix(host, "bedrock-fips.") || strings.HasPrefix(host, "bedrock-runtime-fips.") {
		if strings.HasSuffix(host, ".amazonaws.com") {
			return "aws_bedrock", "aws_bedrock_api_key"
		}
	}
	return "", ""
}

func originForProvider(provider string) string {
	switch provider {
	case "openai", "claude", "aistudio", "vertex_ai", "azure_openai", "openrouter", "deepseek", "groq", "xai",
		"huggingface", "dashscope", "mistral", "cohere", "together", "perplexity", "fireworks", "deepinfra",
		"cerebras", "sambanova", "moonshot", "zhipu", "siliconflow", "volcengine", "qianfan", "minimax",
		"nvidia", "replicate", "tavily", "pinecone", "aws_bedrock":
		return KeyOriginOfficial
	case "github", "gitlab", "stripe", "slack", "aws_iam", "gcp_iam", "google_oauth",
		"cloudflare", "digitalocean", "alibaba_cloud", "sendgrid", "datadog", "sentry", "npm", "pypi",
		"twilio", "azure_cloud", "firebase":
		return KeyOriginCloudIAM
	case "litellm", "one_api", "new_api", "ai_gateway", "ollama", "vllm", "localai", "lmstudio", "fastchat", "llamacpp":
		return KeyOriginGateway
	case "dify", "open_webui", "fastgpt", "langflow", "flowise", "n8n", "lobechat", "librechat", "anythingllm", "agentgoat", "chatnio", "coze", "comfyui", "gradio":
		return KeyOriginAgentPlatform
	}
	return ""
}

func categoryForProvider(provider string) string {
	switch provider {
	case "github", "gitlab", "stripe", "slack", "aws_iam", "gcp_iam", "google_oauth",
		"cloudflare", "digitalocean", "alibaba_cloud", "sendgrid", "datadog", "sentry", "npm", "pypi",
		"twilio", "azure_cloud", "firebase":
		return "cloud-iam"
	case "aws_bedrock":
		return "ai-llm"
	case "openai", "claude", "aistudio", "vertex_ai", "azure_openai", "openrouter", "deepseek", "groq", "xai",
		"huggingface", "dashscope", "mistral", "cohere", "together", "perplexity", "fireworks", "deepinfra",
		"cerebras", "sambanova", "moonshot", "zhipu", "siliconflow", "volcengine", "qianfan", "minimax",
		"nvidia", "replicate", "tavily", "pinecone":
		return "ai-llm"
	case "litellm", "one_api", "new_api", "ai_gateway", "dify", "open_webui", "fastgpt", "langflow", "flowise",
		"n8n", "lobechat", "librechat", "anythingllm", "agentgoat", "chatnio", "coze", "comfyui", "gradio",
		"ollama", "vllm", "localai", "lmstudio", "fastchat", "llamacpp":
		return "ai-llm"
	}
	return "general"
}

func looksLikeSecretValue(s string) bool {
	s = strings.TrimSpace(s)
	if len(s) < 12 {
		return false
	}
	for _, p := range []string{"sk-", "AIza", "AQ.", "gsk_", "xai-", "hf_", "api_org_", "ghp_", "github_pat_", "gho_", "ghu_", "ghs_", "ghr_", "glpat-", "glrt-", "gldt-", "glcbt-", "gloas-", "xox", "xapp-", "AKIA", "ASIA", "ABIA", "ACCA", "A3T", "AGPA", "AIDA", "AROA", "AIPA", "ANPA", "ANVA", "sk_live_", "rk_live_", "sk_prod_", "rk_prod_", "pplx-", "csk-", "csk_", "nvapi-", "r8_", "tvly-", "pcsk_", "bce-v3/ALTAK-", "ABSK", "bedrock-api-key-", "ya29.", "1//", "dop_v1_", "doo_v1_", "dor_v1_", "LTAI", "SG.", "sntryu_", "sntrys_", "npm_", "pypi-", "glsa_", "GOCSPX-"} {
		if strings.HasPrefix(s, p) {
			return true
		}
	}
	return false
}

func isPrivateOrLocalHost(host string) bool {
	host = strings.ToLower(strings.TrimSpace(host))
	if host == "" {
		return false
	}
	if host == "localhost" || strings.HasSuffix(host, ".local") || strings.HasSuffix(host, ".internal") || strings.HasSuffix(host, ".lan") {
		return true
	}
	if ip := net.ParseIP(host); ip != nil {
		return ip.IsLoopback() || ip.IsPrivate() || ip.IsLinkLocalUnicast() || ip.IsUnspecified()
	}
	return false
}

func hostOfURL(raw string) string {
	raw = strings.TrimSpace(raw)
	if raw == "" {
		return ""
	}
	if strings.Contains(raw, "://") {
		if u, err := url.Parse(raw); err == nil && u.Hostname() != "" {
			return strings.ToLower(strings.TrimSuffix(u.Hostname(), "."))
		}
	}
	// Host:port or bare host.
	if h, _, err := net.SplitHostPort(raw); err == nil {
		return strings.ToLower(strings.TrimSuffix(h, "."))
	}
	if i := strings.IndexAny(raw, "/?#"); i >= 0 {
		raw = raw[:i]
	}
	if h, _, err := net.SplitHostPort(raw); err == nil {
		return strings.ToLower(strings.TrimSuffix(h, "."))
	}
	return strings.ToLower(strings.TrimSuffix(raw, "."))
}

func hostOfFirstURL(rawText string) string {
	if rawText == "" {
		return ""
	}
	if m := reURLForClassify.FindString(rawText); m != "" {
		return hostOfURL(m)
	}
	return ""
}

var reAssignmentLabel = regexp.MustCompile(`(?i)([A-Za-z0-9_.-]{2,64})\s*[:=]\s*["']?\s*$`)

// directSecretLabel returns the variable/field name directly assigning secret
// (e.g. "OPENAI_API_KEY=sk-..." or '\"LITELLM_API_KEY\": \"sk-...\"'). It stops at
// line/statement boundaries so two keys in the same file never share labels.
func directSecretLabel(rawText, secret string) string {
	if rawText == "" || secret == "" {
		return ""
	}
	idx := 0
	for n := 0; n < 4; n++ {
		rel := strings.Index(rawText[idx:], secret)
		if rel < 0 {
			break
		}
		pos := idx + rel
		start := pos - 120
		if start < 0 {
			start = 0
		}
		seg := rawText[start:pos]
		cut := -1
		for _, ch := range []byte{'\n', ';', ',', '{', '}'} {
			if i := strings.LastIndexByte(seg, ch); i > cut {
				cut = i
			}
		}
		if cut >= 0 {
			seg = seg[cut+1:]
		}
		seg = strings.TrimSpace(seg)
		if m := reAssignmentLabel.FindStringSubmatch(seg); len(m) == 2 {
			return strings.ToLower(m[1])
		}
		idx = pos + len(secret)
	}
	return ""
}

func secretContextWindows(rawText, secret string, before, after int) string {
	if secret == "" {
		return ""
	}
	var b strings.Builder
	idx := 0
	for n := 0; n < 4; n++ {
		rel := strings.Index(rawText[idx:], secret)
		if rel < 0 {
			break
		}
		pos := idx + rel
		start := pos - before
		if start < 0 {
			start = 0
		}
		end := pos + len(secret) + after
		if end > len(rawText) {
			end = len(rawText)
		}
		if b.Len() > 0 {
			b.WriteString("\n")
		}
		b.WriteString(rawText[start:end])
		idx = pos + len(secret)
	}
	return b.String()
}

// ApplyClassification copies a SecretClassification onto a candidate.
func ApplyClassification(cand *SecretCandidate, cls SecretClassification) {
	if cand == nil {
		return
	}
	if cls.Kind != "" {
		cand.SecretKind = cls.Kind
	}
	cand.Provider = cls.Provider
	cand.Origin = cls.Origin
}

// DetectGatewayContext reports whether text indicates a self-hosted LLM gateway
// or agent platform and returns the canonical provider/origin when recognized.
func DetectGatewayContext(text string) (provider, origin string) {
	low := strings.ToLower(text)
	if low == "" {
		return "", ""
	}
	return gatewayProviderFromContext(low, low, hostOfFirstURL(low))
}

// IsOfficialVendorProvider reports whether provider is a first-party AI vendor
// (as opposed to a self-hosted gateway or agent platform).
func IsOfficialVendorProvider(provider string) bool {
	return originForProvider(strings.ToLower(strings.TrimSpace(provider))) == KeyOriginOfficial
}

// IsGatewayProvider reports whether provider is a self-hosted gateway or agent
// platform provider key.
func IsGatewayProvider(provider string) bool {
	o := originForProvider(strings.ToLower(strings.TrimSpace(provider)))
	return o == KeyOriginGateway || o == KeyOriginAgentPlatform
}

// aqHasVertexContext reports whether nearby labels/context/endpoint explicitly
// indicate a Vertex AI Express key rather than an AI Studio auth key.
func aqHasVertexContext(hay, window, directLabel, host string) bool {
	if directLabel != "" {
		if p, _ := matchLabel(directLabel, officialLabelPatterns); p == "vertex_ai" {
			return true
		}
		if p, _ := matchLabel(directLabel, gatewayLabelPatterns); p == "vertex_ai" {
			return true
		}
	}
	if host == "aiplatform.googleapis.com" || host == "vertexai.googleapis.com" || strings.HasSuffix(host, "-aiplatform.googleapis.com") {
		return true
	}
	for _, kw := range []string{"vertex_api_key", "vertex_ai_api_key", "google_vertex", "vertex ai", "vertexai", "aiplatform.googleapis.com", "vertex express", "vertex_express"} {
		if strings.Contains(window, kw) {
			return true
		}
	}
	if strings.Contains(hay, "vertex") && !strings.Contains(window, "gemini api") {
		return true
	}
	return false
}
