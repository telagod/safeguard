package db

import (
	"database/sql"
	"encoding/json"
	"fmt"
	"net/url"
	"regexp"
	"slices"
	"sort"
	"strconv"
	"strings"
	"time"

	"github.com/telagod/safeguard/verifier"
)

// LootVerifierAgentKey identifies the editable LLM agent that verifies loot items
// for billing tier, actual concurrency, and reproducible requests.
const LootVerifierAgentKey = "loot_verifier"

// KeyVerificationRecord stores per-key verification annotations inside
// findings.intel_meta["key_verifications"][key_id] without requiring schema migrations.
type KeyVerificationRecord struct {
	KeyID             string `json:"key_id"` // secret_sha16 or "default"
	Provider          string `json:"provider,omitempty"`
	Category          string `json:"category,omitempty"`
	Origin            string `json:"origin,omitempty"`             // official | gateway | agent_platform | cloud_iam | unknown
	Liveness          string `json:"liveness,omitempty"`           // live | limited | exhausted | revoked | unreachable | unverified
	ValueTier         string `json:"value_tier,omitempty"`         // P0 | P1 | P2 | P3
	BillingTier       string `json:"billing_tier,omitempty"`       // e.g. "Pay-as-you-go Tier 2", "Credits $42.50"
	ActualConcurrency string `json:"actual_concurrency,omitempty"` // e.g. "5/5 OK · 260ms (RPM=500)"
	ActualRequest     string `json:"actual_request,omitempty"`     // e.g. "POST https://... -> HTTP 200"
	ActualResponse    string `json:"actual_response,omitempty"`    // concise response status/headers/excerpt
	VerifyCmd         string `json:"verify_cmd,omitempty"`
	ModelsSummary     string `json:"models_summary,omitempty"`
	VerifiedBy        string `json:"verified_by,omitempty"` // agent | builtin
	VerifierKey       string `json:"verifier_key,omitempty"`
	ConversationID    int64  `json:"conversation_id,omitempty"`
	VerifiedAt        string `json:"verified_at,omitempty"`
	// Multi-level qualification evidence. The server derives Qualification
	// deterministically from liveness + model call + observed spend capacity;
	// callers cannot force a qualified verdict.
	SpendCapacityUSD    float64                    `json:"spend_capacity_usd,omitempty"`
	SpendCapacityKnown  bool                       `json:"spend_capacity_known,omitempty"`
	SpendEvidence       string                     `json:"spend_evidence,omitempty"`
	ModelCallable       bool                       `json:"model_callable,omitempty"`
	ModelEvidence       string                     `json:"model_evidence,omitempty"`
	Qualification       string                     `json:"qualification,omitempty"`
	QualificationReason string                     `json:"qualification_reason,omitempty"`
	QualificationDetail map[string]any             `json:"qualification_detail,omitempty"`
	ValidationLevels    []verifier.ValidationLevel `json:"validation_levels,omitempty"`
	// EvidenceSnapshotID is only used when inserting the audit verification run;
	// it is not persisted inside intel_meta key_verifications.
	EvidenceSnapshotID string `json:"-"`
}

// LootAgentQueueStatus reports live background progress of loot_verifier jobs.
type LootAgentQueueStatus struct {
	Running    int      `json:"running"`
	Queued     int      `json:"queued"`
	ActiveKeys []string `json:"active_keys,omitempty"`
}

type LootFunnelFilter struct {
	TaskID    int64
	FindingID int64
	Stage     string // usable | live | unverified | rejected | all
	Category  string
	Provider  string
	Origin    string // official | gateway | agent_platform | cloud_iam | infrastructure | unknown
	Query     string
}

type LootFunnelSummary struct {
	TotalFindings   int `json:"total_findings"`
	ExcludedNoise   int `json:"excluded_noise"`
	UniqueItems     int `json:"unique_items"`
	UsableTotal     int `json:"usable_total"`
	VerifiedLive    int `json:"verified_live"`
	VerifiedLimited int `json:"verified_limited"`
	Observed        int `json:"observed"`
	Unverified      int `json:"unverified"`
	RejectedDead    int `json:"rejected_dead"`
	WithPOE         int `json:"with_poe"`
	OfficialKeys    int `json:"official_keys"`
	GatewayKeys     int `json:"gateway_keys"`
	OfficialLive    int `json:"official_live"`
	Qualified       int `json:"qualified"`
	Sealed          int `json:"sealed"`
}

type LootProviderBucket struct {
	Provider   string `json:"provider"`
	Total      int    `json:"total"`
	Usable     int    `json:"usable"`
	Live       int    `json:"live"`
	Limited    int    `json:"limited"`
	Observed   int    `json:"observed"`
	Unverified int    `json:"unverified"`
	Rejected   int    `json:"rejected"`
}

type LootCategoryBucket struct {
	Category   string               `json:"category"`
	Total      int                  `json:"total"`
	Usable     int                  `json:"usable"`
	Live       int                  `json:"live"`
	Limited    int                  `json:"limited"`
	Observed   int                  `json:"observed"`
	Unverified int                  `json:"unverified"`
	Rejected   int                  `json:"rejected"`
	Providers  []LootProviderBucket `json:"providers"`
}

type LootFunnelItem struct {
	DedupKey            string  `json:"dedup_key"`
	SecretSHA16         string  `json:"secret_sha16,omitempty"`
	Category            string  `json:"category"`
	Provider            string  `json:"provider"`
	Origin              string  `json:"origin,omitempty"`
	VulnClass           string  `json:"vulnclass"`
	ValueTier           string  `json:"value_tier"`
	Liveness            string  `json:"liveness"`
	Stage               string  `json:"stage"`
	Metric              string  `json:"metric"`
	BillingTier         string  `json:"billing_tier,omitempty"`
	ActualConcurrency   string  `json:"actual_concurrency,omitempty"`
	ActualRequest       string  `json:"actual_request,omitempty"`
	ActualResponse      string  `json:"actual_response,omitempty"`
	VerifiedBy          string  `json:"verified_by,omitempty"`
	AgentConvID         int64   `json:"agent_conv_id,omitempty"`
	Verifying           bool    `json:"verifying,omitempty"`
	Target              string  `json:"target"`
	SecretPlain         string  `json:"secret_plain,omitempty"`
	SecretMasked        string  `json:"secret_masked,omitempty"`
	SecretKind          string  `json:"secret_kind,omitempty"`
	VerifyCmd           string  `json:"verify_cmd,omitempty"`
	VerifierKey         string  `json:"verifier_key,omitempty"`
	POECount            int     `json:"poe_count"`
	FindingID           int64   `json:"finding_id"`
	FindingIDs          []int64 `json:"finding_ids"`
	TaskID              *int64  `json:"task_id,omitempty"`
	FindingName         string  `json:"finding_name"`
	UpdatedAt           string  `json:"updated_at"`
	Qualification       string  `json:"qualification,omitempty"`
	QualificationReason string  `json:"qualification_reason,omitempty"`
	SealReason          string  `json:"seal_reason,omitempty"`
	SpendCapacityUSD    float64 `json:"spend_capacity_usd,omitempty"`
	SpendCapacityKnown  bool    `json:"spend_capacity_known,omitempty"`
	SpendEvidence       string  `json:"spend_evidence,omitempty"`
	ModelCallable       bool    `json:"model_callable,omitempty"`
}

type LootFunnelResponse struct {
	Summary    LootFunnelSummary     `json:"summary"`
	Categories []LootCategoryBucket  `json:"categories"`
	Items      []LootFunnelItem      `json:"items"`
	TotalItems int                   `json:"total_items"`
	AgentQueue *LootAgentQueueStatus `json:"agent_queue,omitempty"`
}

var lootHostPortRe = regexp.MustCompile(`\b(?:[a-zA-Z0-9\-]+\.)+[a-zA-Z]{2,}(?::\d{2,5})?\b`)

// NormalizeLootProvider maps raw verifier providers, verifier keys, and secret kinds
// into canonical UI/funnel provider keys and optional top-level category overrides.
func NormalizeLootProvider(rawProvider, verifierKey, secretKind, hay string) (categoryOverride, provider string) {
	c, p, _ := NormalizeLootProviderDetailed(rawProvider, verifierKey, secretKind, hay)
	return c, p
}

// NormalizeLootProviderDetailed resolves category, provider, and key origin.
// Origin is one of official | gateway | agent_platform | cloud_iam | infrastructure | unknown.
func NormalizeLootProviderDetailed(rawProvider, verifierKey, secretKind, hay string) (categoryOverride, provider, origin string) {
	h := strings.ToLower(hay)
	try := func(raw string) (string, string, string, bool) {
		norm := strings.ToLower(strings.TrimSpace(raw))
		if norm == "" {
			return "", "", "", false
		}
		norm = strings.NewReplacer("-", "_", " ", "_").Replace(norm)
		switch norm {
		// ---- Official AI vendors ----
		case "aistudio", "google_ai_studio", "gemini", "gemini_key", "google_gemini", "google_genai", "gemini_api_key":
			return FindingCatAILLMKeys, "aistudio", verifier.KeyOriginOfficial, true
		case "vertex_ai", "vertex", "vertex_express", "gcp_vertex", "vertex_ai_key", "vertex_express_api_key", "vertex_api_key", "google_vertex":
			return FindingCatAILLMKeys, "vertex_ai", verifier.KeyOriginOfficial, true
		case "claude", "anthropic", "anthropic_key", "claude_key":
			return FindingCatAILLMKeys, "claude", verifier.KeyOriginOfficial, true
		case "openai", "openai_key", "openai_project_key":
			return FindingCatAILLMKeys, "openai", verifier.KeyOriginOfficial, true
		case "azure_openai", "azure_openai_key":
			return FindingCatAILLMKeys, "azure_openai", verifier.KeyOriginOfficial, true
		case "aws_bedrock", "bedrock", "bedrock_key", "bedrock_api_key", "aws_bedrock_api_key", "bedrock_bearer", "aws_bedrock_bearer":
			return FindingCatAILLMKeys, "aws_bedrock", verifier.KeyOriginOfficial, true
		case "openrouter", "openrouter_key":
			return FindingCatAILLMKeys, "openrouter", verifier.KeyOriginOfficial, true
		case "deepseek", "deepseek_key":
			return FindingCatAILLMKeys, "deepseek", verifier.KeyOriginOfficial, true
		case "groq", "groq_key":
			return FindingCatAILLMKeys, "groq", verifier.KeyOriginOfficial, true
		case "xai", "xai_key":
			return FindingCatAILLMKeys, "xai", verifier.KeyOriginOfficial, true
		case "huggingface", "huggingface_token", "hf":
			return FindingCatAILLMKeys, "huggingface", verifier.KeyOriginOfficial, true
		case "dashscope", "dashscope_key":
			return FindingCatAILLMKeys, "dashscope", verifier.KeyOriginOfficial, true
		case "mistral", "mistral_key":
			return FindingCatAILLMKeys, "mistral", verifier.KeyOriginOfficial, true
		case "cohere", "cohere_key":
			return FindingCatAILLMKeys, "cohere", verifier.KeyOriginOfficial, true
		case "together", "together_key", "together_ai":
			return FindingCatAILLMKeys, "together", verifier.KeyOriginOfficial, true
		case "perplexity", "perplexity_key":
			return FindingCatAILLMKeys, "perplexity", verifier.KeyOriginOfficial, true
		case "fireworks", "fireworks_key", "fireworks_ai", "fireworks_token":
			return FindingCatAILLMKeys, "fireworks", verifier.KeyOriginOfficial, true
		case "deepinfra", "deepinfra_key":
			return FindingCatAILLMKeys, "deepinfra", verifier.KeyOriginOfficial, true
		case "cerebras", "cerebras_key":
			return FindingCatAILLMKeys, "cerebras", verifier.KeyOriginOfficial, true
		case "sambanova", "sambanova_key":
			return FindingCatAILLMKeys, "sambanova", verifier.KeyOriginOfficial, true
		case "nvidia", "nvidia_key", "nvidia_nim", "nim", "nvidia_nim_key":
			return FindingCatAILLMKeys, "nvidia", verifier.KeyOriginOfficial, true
		case "replicate", "replicate_token", "replicate_api_token":
			return FindingCatAILLMKeys, "replicate", verifier.KeyOriginOfficial, true
		case "tavily", "tavily_key", "tavily_api_key":
			return FindingCatAILLMKeys, "tavily", verifier.KeyOriginOfficial, true
		case "pinecone", "pinecone_key", "pinecone_api_key":
			return FindingCatAILLMKeys, "pinecone", verifier.KeyOriginOfficial, true
		case "moonshot", "moonshot_key", "kimi":
			return FindingCatAILLMKeys, "moonshot", verifier.KeyOriginOfficial, true
		case "zhipu", "zhipu_key", "zhipuai", "bigmodel", "bigmodel_key":
			return FindingCatAILLMKeys, "zhipu", verifier.KeyOriginOfficial, true
		case "siliconflow", "siliconflow_key":
			return FindingCatAILLMKeys, "siliconflow", verifier.KeyOriginOfficial, true
		case "volcengine", "volcengine_key", "volcengine_ark", "volc_ark", "ark":
			return FindingCatAILLMKeys, "volcengine", verifier.KeyOriginOfficial, true
		case "qianfan", "qianfan_key", "baidu_qianfan":
			return FindingCatAILLMKeys, "qianfan", verifier.KeyOriginOfficial, true
		case "minimax", "minimax_key", "minimaxi":
			return FindingCatAILLMKeys, "minimax", verifier.KeyOriginOfficial, true
		case "other_llm":
			return FindingCatAILLMKeys, "other_llm", verifier.KeyOriginUnknown, true
		// ---- Self-hosted gateways ----
		case "litellm", "litellm_proxy", "litellm_proxy_key":
			return FindingCatAILLMEndpoints, "litellm", verifier.KeyOriginGateway, true
		case "one_api", "oneapi", "one_api_key", "one_api_proxy":
			return FindingCatAILLMEndpoints, "one_api", verifier.KeyOriginGateway, true
		case "new_api", "newapi", "new_api_key", "new_api_proxy":
			return FindingCatAILLMEndpoints, "new_api", verifier.KeyOriginGateway, true
		case "ai_gateway", "proxy_gateway":
			return FindingCatAILLMEndpoints, "ai_gateway", verifier.KeyOriginGateway, true
		case "openai_compatible", "openai_compatible_gateway":
			return FindingCatAILLMKeys, "other_llm", verifier.KeyOriginUnknown, true
		case "ollama", "ollama_vllm_unauth", "ollama_key":
			if strings.Contains(h, "vllm") {
				return FindingCatAILLMEndpoints, "vllm", verifier.KeyOriginGateway, true
			}
			return FindingCatAILLMEndpoints, "ollama", verifier.KeyOriginGateway, true
		case "vllm", "localai", "lmstudio", "fastchat", "llamacpp":
			return FindingCatAILLMEndpoints, norm, verifier.KeyOriginGateway, true
		case "vertex_proxy":
			return FindingCatAILLMEndpoints, "vertex_proxy", verifier.KeyOriginGateway, true
		// ---- Agent / workflow platforms ----
		case "open_webui", "open_webui_key", "openwebui":
			return FindingCatAILLMEndpoints, "open_webui", verifier.KeyOriginAgentPlatform, true
		case "dify", "dify_api", "dify_key":
			return FindingCatAILLMEndpoints, "dify", verifier.KeyOriginAgentPlatform, true
		case "fastgpt", "langflow", "flowise", "n8n", "coze", "lobechat", "librechat", "anythingllm", "agentgoat", "chatnio", "comfyui", "gradio":
			return FindingCatAILLMEndpoints, norm, verifier.KeyOriginAgentPlatform, true
		// ---- Cloud / VCS / IAM ----
		case "aws_iam", "aws", "aws_access_key", "aws_aksk", "aws_sts_identity", "aws_secret_access_key", "aws_session_token":
			if strings.Contains(h, "bedrock") || norm == "aws_bedrock" {
				return FindingCatAILLMKeys, "aws_bedrock", verifier.KeyOriginOfficial, true
			}
			return FindingCatCloudIAMVCS, "aws_iam", verifier.KeyOriginCloudIAM, true
		case "gcp_iam", "gcp", "gcp_service_account":
			if strings.Contains(h, "vertex") || strings.Contains(h, "aiplatform") {
				return FindingCatAILLMKeys, "vertex_ai", verifier.KeyOriginOfficial, true
			}
			return FindingCatCloudIAMVCS, "gcp_iam", verifier.KeyOriginCloudIAM, true
		case "google_oauth", "google_oauth_token", "google_access_token", "google_refresh_token", "google_external_account", "google_client_secret":
			if strings.Contains(h, "vertex") || strings.Contains(h, "aiplatform") {
				return FindingCatAILLMKeys, "vertex_ai", verifier.KeyOriginOfficial, true
			}
			return FindingCatCloudIAMVCS, "google_oauth", verifier.KeyOriginCloudIAM, true
		case "github", "github_pat":
			return FindingCatCloudIAMVCS, "github", verifier.KeyOriginCloudIAM, true
		case "gitlab", "gitlab_pat":
			return FindingCatCloudIAMVCS, "gitlab", verifier.KeyOriginCloudIAM, true
		case "stripe", "stripe_key":
			return FindingCatCloudIAMVCS, "stripe", verifier.KeyOriginCloudIAM, true
		case "slack", "slack_token", "slack_token_liveness":
			return FindingCatCloudIAMVCS, "slack", verifier.KeyOriginCloudIAM, true
		case "twilio", "twilio_api_key", "firebase", "azure_cloud", "azure_ad_client_secret":
			if norm == "twilio_api_key" {
				return FindingCatCloudIAMVCS, "twilio", verifier.KeyOriginCloudIAM, true
			}
			if norm == "azure_ad_client_secret" {
				return FindingCatCloudIAMVCS, "azure_cloud", verifier.KeyOriginCloudIAM, true
			}
			return FindingCatCloudIAMVCS, norm, verifier.KeyOriginCloudIAM, true
		case "cloudflare", "cloudflare_token", "cf_api_token":
			return FindingCatCloudIAMVCS, "cloudflare", verifier.KeyOriginCloudIAM, true
		case "digitalocean", "digitalocean_token", "digitalocean_pat":
			return FindingCatCloudIAMVCS, "digitalocean", verifier.KeyOriginCloudIAM, true
		case "alibaba_cloud", "alibaba_access_key", "alibaba_secret_key", "alibaba_cloud_aksk", "aliyun", "aliyun_access_key":
			return FindingCatCloudIAMVCS, "alibaba_cloud", verifier.KeyOriginCloudIAM, true
		case "sendgrid", "sendgrid_key", "sendgrid_api_key":
			return FindingCatCloudIAMVCS, "sendgrid", verifier.KeyOriginCloudIAM, true
		case "datadog", "datadog_api_key", "datadog_app_key":
			return FindingCatCloudIAMVCS, "datadog", verifier.KeyOriginCloudIAM, true
		case "sentry", "sentry_token":
			return FindingCatCloudIAMVCS, "sentry", verifier.KeyOriginCloudIAM, true
		case "npm", "npm_token":
			return FindingCatCloudIAMVCS, "npm", verifier.KeyOriginCloudIAM, true
		case "pypi", "pypi_token":
			return FindingCatCloudIAMVCS, "pypi", verifier.KeyOriginCloudIAM, true
		case "grafana", "grafana_token":
			return FindingCatCloudIAMVCS, "grafana", verifier.KeyOriginCloudIAM, true
		case "private_key":
			return FindingCatCloudIAMVCS, "cloud_other", verifier.KeyOriginCloudIAM, true
		case "cloud_other":
			return FindingCatCloudIAMVCS, "cloud_other", verifier.KeyOriginCloudIAM, true
		// ---- Data / infra ----
		case "redis", "redis_unauth":
			return FindingCatDataInfraUnauth, "redis", verifier.KeyOriginInfrastructure, true
		case "elasticsearch", "elasticsearch_unauth":
			return FindingCatDataInfraUnauth, "elasticsearch", verifier.KeyOriginInfrastructure, true
		case "mongodb", "postgresql", "mysql", "firestore", "minio_s3", "k8s_docker",
			"k8s_kubelet_unauth", "docker_registry_unauth", "grafana_prom", "prometheus_grafana_unauth", "infra_other":
			return FindingCatDataInfraUnauth, canonicalInfraProvider(norm), verifier.KeyOriginInfrastructure, true
		}
		return "", "", "", false
	}
	if c, p, o, ok := try(rawProvider); ok {
		return c, p, o
	}
	if c, p, o, ok := try(verifierKey); ok {
		return c, p, o
	}
	if secretKind != "" {
		if c, p, o, ok := try(secretKind); ok {
			return c, p, o
		}
	}
	return "", "", ""
}

// ResolveLootVerificationClass combines deterministic secret-classification hints
// with the verifier outcome provider. Self-hosted gateway/agent-platform tokens
// can never be promoted to official vendor keys.
func ResolveLootVerificationClass(outProvider, verifierKey, secretKind, hay, originHint, providerHint string) (category, provider, origin string) {
	originHint = strings.ToLower(strings.TrimSpace(originHint))
	if originHint == verifier.KeyOriginGateway || originHint == verifier.KeyOriginAgentPlatform {
		gp := strings.ToLower(strings.TrimSpace(providerHint))
		if gp == "" || isOfficialLootAIProvider(gp) || gp == "other_llm" {
			if c, p, o := NormalizeLootProviderDetailed(outProvider, verifierKey, secretKind, hay); p != "" &&
				(o == originHint || o == verifier.KeyOriginGateway || o == verifier.KeyOriginAgentPlatform) && !isOfficialLootAIProvider(p) {
				_ = c
				gp = p
			}
		}
		if gp == "" || isOfficialLootAIProvider(gp) || gp == "other_llm" {
			if p, _ := verifier.DetectGatewayContext(hay); p != "" {
				gp = p
			} else {
				gp = "ai_gateway"
			}
		}
		return FindingCatAILLMEndpoints, gp, originHint
	}
	c, p, o := NormalizeLootProviderDetailed(outProvider, verifierKey, secretKind, hay)
	if originHint == verifier.KeyOriginOfficial || originHint == verifier.KeyOriginCloudIAM {
		if p == "" || o == verifier.KeyOriginGateway || o == verifier.KeyOriginAgentPlatform {
			p = strings.ToLower(strings.TrimSpace(providerHint))
			o = originHint
			c = ""
			if p == "" {
				p = "other_llm"
			}
		}
	}
	if p == "" {
		p = strings.ToLower(strings.TrimSpace(providerHint))
		if o == "" {
			o = originHint
		}
	}
	if originHint != "" && o == "" {
		o = originHint
	}
	return normalizeLootOriginCategory(c, p, o, hay)
}

func canonicalInfraProvider(norm string) string {
	switch norm {
	case "k8s_kubelet_unauth", "docker_registry_unauth", "k8s_docker":
		return "k8s_docker"
	case "prometheus_grafana_unauth", "grafana_prom":
		return "grafana_prom"
	default:
		return norm
	}
}

func isOfficialLootAIProvider(p string) bool {
	switch strings.ToLower(strings.TrimSpace(p)) {
	case "aistudio", "vertex_ai", "claude", "openai", "azure_openai", "aws_bedrock", "openrouter", "deepseek",
		"groq", "xai", "huggingface", "dashscope", "mistral", "cohere", "together", "perplexity",
		"fireworks", "deepinfra", "cerebras", "sambanova", "moonshot", "zhipu", "siliconflow", "volcengine", "qianfan", "minimax",
		"nvidia", "replicate", "tavily", "pinecone":
		return true
	}
	return false
}

func isGatewayLootProvider(p string) (origin string) {
	_, _, o := normalizeLootProviderQuick(p)
	if o == verifier.KeyOriginGateway || o == verifier.KeyOriginAgentPlatform {
		return o
	}
	return ""
}

func normalizeLootProviderQuick(p string) (cat, prov, origin string) {
	return NormalizeLootProviderDetailed(p, "", "", "")
}

// normalizeLootOriginCategory enforces the separation between official vendor
// keys (ai_llm_keys), self-hosted gateways / agent platforms (ai_llm_endpoints),
// and cloud/infra credentials.
func normalizeLootOriginCategory(cat, prov, origin, hay string) (string, string, string) {
	prov = strings.ToLower(strings.TrimSpace(prov))
	origin = strings.ToLower(strings.TrimSpace(origin))
	if origin == verifier.KeyOriginGateway || origin == verifier.KeyOriginAgentPlatform {
		cat = FindingCatAILLMEndpoints
		if prov == "" || isOfficialLootAIProvider(prov) || prov == "other_llm" {
			if gp, goOrigin := verifier.DetectGatewayContext(hay); gp != "" {
				prov = gp
				if origin == "" {
					origin = goOrigin
				}
			}
			if prov == "" || isOfficialLootAIProvider(prov) || prov == "other_llm" {
				prov = "ai_gateway"
			}
		}
		if origin == "" {
			if o := isGatewayLootProvider(prov); o != "" {
				origin = o
			} else {
				origin = verifier.KeyOriginGateway
			}
		}
		return cat, prov, origin
	}
	if isOfficialLootAIProvider(prov) {
		if origin == verifier.KeyOriginCloudIAM && (prov == "vertex_ai" || prov == "aws_bedrock") {
			origin = verifier.KeyOriginOfficial
		}
		if origin == "" {
			origin = verifier.KeyOriginOfficial
		}
		if cat == FindingCatAILLMEndpoints {
			cat = FindingCatAILLMKeys
		}
		if cat == "" {
			cat = FindingCatAILLMKeys
		}
		return cat, prov, origin
	}
	if isGatewayOrigin := isGatewayLootProvider(prov); isGatewayOrigin != "" {
		cat = FindingCatAILLMEndpoints
		if origin == "" {
			origin = isGatewayOrigin
		}
		return cat, prov, origin
	}
	if origin == "" {
		_, _, o := NormalizeLootProviderDetailed(prov, "", "", hay)
		origin = o
	}
	return cat, prov, origin
}

// ClassifyLootProviderAndCategory resolves the two-level (category, provider)
// pair for a finding + optional verification run + optional extracted candidate.
func ClassifyLootProviderAndCategory(f *DBFinding, latestRun *VerificationRun, sec *verifier.SecretCandidate, target string) (string, string) {
	c, p, _ := ClassifyLootProviderAndCategoryDetailed(f, latestRun, sec, target)
	return c, p
}

func runProviderShouldOverride(cls verifier.SecretClassification, runCat, runProv, runOrigin string, runMatches bool, hay string) bool {
	if runProv == "" {
		return false
	}
	if cls.Origin == verifier.KeyOriginGateway || cls.Origin == verifier.KeyOriginAgentPlatform {
		return runOrigin == verifier.KeyOriginGateway || runOrigin == verifier.KeyOriginAgentPlatform || runCat == FindingCatAILLMEndpoints
	}
	if runOrigin == verifier.KeyOriginGateway || runOrigin == verifier.KeyOriginAgentPlatform {
		return cls.Origin == "" || cls.Origin == verifier.KeyOriginUnknown
	}
	if runProv == "aws_bedrock" || runProv == "vertex_ai" {
		return true
	}
	if cls.Origin == verifier.KeyOriginOfficial || cls.Origin == verifier.KeyOriginCloudIAM {
		return runMatches || runOrigin == cls.Origin || runOrigin == verifier.KeyOriginOfficial || runOrigin == verifier.KeyOriginCloudIAM
	}
	return runMatches || cls.Origin == "" || cls.Origin == verifier.KeyOriginUnknown
}

// ClassifyLootProviderAndCategoryDetailed is the origin-aware variant.
func ClassifyLootProviderAndCategoryDetailed(f *DBFinding, latestRun *VerificationRun, sec *verifier.SecretCandidate, target string) (cat, prov, origin string) {
	if f == nil {
		return FindingCatNetworkOther, VulnMisconfiguration, ""
	}
	hay := strings.ToLower(strings.Join([]string{f.Name, f.VulnClass, f.Summary, f.Evidence, target}, " "))
	// Always derive the base category from the canonical vulnclass/evidence text
	// so stale keyword-derived categories (e.g. a config finding whose summary
	// merely says "未命中官方 LLM key") do not leak into ai_llm_keys.
	baseCat := DeriveFindingCategory(f.VulnClass, f.Name, f.Summary)
	if !ValidFindingCategory(baseCat) {
		baseCat = strings.TrimSpace(f.FindingCategory)
	}
	if sec != nil {
		baseURL := strings.TrimSpace(sec.BaseURL)
		if baseURL == "" {
			baseURL = target
		}
		cls := verifier.ClassifySecret(sec.Secret, sec.SecretKind, baseURL, hay)
		// A target URL may be more specific than the candidate's own base URL
		// (e.g., a gateway endpoint discovered in a finding asset).
		if target != "" && baseURL != target && cls.Origin != verifier.KeyOriginGateway && cls.Origin != verifier.KeyOriginAgentPlatform {
			alt := verifier.ClassifySecret(sec.Secret, sec.SecretKind, target, hay)
			if alt.Origin == verifier.KeyOriginGateway || alt.Origin == verifier.KeyOriginAgentPlatform {
				cls = alt
			}
		}
		if latestRun != nil && strings.TrimSpace(latestRun.Provider) != "" {
			verifiedSHA, _ := latestRun.Metadata["verified_secret_sha16"].(string)
			sha := verifier.SecretSHA16(sec.Secret)
			runMatches := verifiedSHA != "" && verifiedSHA == sha
			cloudKind := sec.SecretKind == "gcp_service_account" || sec.SecretKind == "google_oauth" || sec.SecretKind == "aws_access_key" ||
				sec.SecretKind == "google_access_token" || sec.SecretKind == "google_refresh_token" || sec.SecretKind == "aws_secret_access_key" ||
				sec.SecretKind == "aws_bedrock_api_key" || sec.SecretKind == "alibaba_access_key" || sec.SecretKind == "alibaba_cloud_aksk"
			if runMatches || verifiedSHA == "" || cloudKind {
				if rc, rp, ro := NormalizeLootProviderDetailed(latestRun.Provider, latestRun.VerifierKey, "", hay); rp != "" {
					if runProviderShouldOverride(cls, rc, rp, ro, runMatches, hay) {
						return normalizeLootOriginCategory(rc, rp, ro, hay)
					}
				}
			}
		}
		// Deterministic classification from the candidate's shape/label/host.
		if cls.Provider != "" || cls.Origin == verifier.KeyOriginGateway || cls.Origin == verifier.KeyOriginAgentPlatform {
			switch cls.Origin {
			case verifier.KeyOriginGateway, verifier.KeyOriginAgentPlatform:
				gp := cls.Provider
				if gp == "" {
					gp = "ai_gateway"
				}
				return FindingCatAILLMEndpoints, gp, cls.Origin
			case verifier.KeyOriginOfficial:
				if cls.Provider == "" {
					return FindingCatAILLMKeys, "other_llm", verifier.KeyOriginOfficial
				}
				cat = FindingCatAILLMKeys
				if !isOfficialLootAIProvider(cls.Provider) {
					if c, p, o := NormalizeLootProviderDetailed(cls.Provider, "", "", hay); p != "" {
						return normalizeLootOriginCategory(c, p, o, hay)
					}
				}
				return cat, cls.Provider, verifier.KeyOriginOfficial
			case verifier.KeyOriginCloudIAM:
				if cls.Provider == "vertex_ai" || cls.Provider == "aws_bedrock" {
					return FindingCatAILLMKeys, cls.Provider, verifier.KeyOriginOfficial
				}
				if c, p, o := NormalizeLootProviderDetailed(cls.Provider, "", "", hay); p != "" {
					return normalizeLootOriginCategory(c, p, o, hay)
				}
			case verifier.KeyOriginUnknown:
				if cls.Provider == "" {
					return FindingCatAILLMKeys, "other_llm", verifier.KeyOriginUnknown
				}
				if c, p, o := NormalizeLootProviderDetailed(cls.Provider, "", "", hay); p != "" {
					return normalizeLootOriginCategory(c, p, o, hay)
				}
			}
		}
		if c, p, o := NormalizeLootProviderDetailed("", "", sec.SecretKind, hay); p != "" {
			return normalizeLootOriginCategory(c, p, o, hay)
		}
	}

	if latestRun != nil {
		if c, p, o := NormalizeLootProviderDetailed(latestRun.Provider, latestRun.VerifierKey, "", hay); p != "" {
			// Do not let a key-probe verifier run reclassify an unrelated web/auth
			// finding (e.g. an auth-bypass test that submitted a fake key) into an
			// AI-key bucket. Cloud/IAM/AI/secret findings may be upgraded by runs
			// such as aws_sts_identity -> aws_bedrock or gcp_service_account -> vertex_ai.
			allowRunOverride := c == baseCat ||
				baseCat == FindingCatAILLMKeys || baseCat == FindingCatAILLMEndpoints ||
				baseCat == FindingCatCloudIAMVCS || baseCat == FindingCatSecretsConfigLeak ||
				baseCat == FindingCatDataInfraUnauth || baseCat == FindingCatNetworkOther
			if allowRunOverride {
				return normalizeLootOriginCategory(c, p, o, hay)
			}
		}
	}
	if f.VerifierKey != "" {
		if c, p, o := NormalizeLootProviderDetailed("", f.VerifierKey, "", hay); p != "" {
			return normalizeLootOriginCategory(c, p, o, hay)
		}
	}

	// Keyword inference for findings without an extracted secret.
	switch {
	case strings.Contains(hay, "firestore"):
		return FindingCatDataInfraUnauth, "firestore", verifier.KeyOriginInfrastructure
	case containsAnySub(hay, "vertex ai", "aiplatform", "vertex express", "vertex_ai"):
		if baseCat == FindingCatAILLMEndpoints || containsAnySub(hay, "proxy", "gateway", "cloud run", "endpoint") {
			return FindingCatAILLMEndpoints, "vertex_proxy", verifier.KeyOriginGateway
		}
		return FindingCatAILLMKeys, "vertex_ai", verifier.KeyOriginOfficial
	case containsAnySub(hay, "aws bedrock", "bedrock-runtime", "bedrock", "absk", "bedrock-api-key"):
		return FindingCatAILLMKeys, "aws_bedrock", verifier.KeyOriginOfficial
	case containsAnySub(hay, "azure openai", "openai.azure.com", "cognitiveservices.azure.com"):
		return FindingCatAILLMKeys, "azure_openai", verifier.KeyOriginOfficial
	case containsAnySub(hay, "ai studio", "aistudio", "generativelanguage.googleapis.com", "gemini"):
		if !containsAnySub(hay, "proxy", "gateway", "endpoint") || baseCat == FindingCatAILLMKeys {
			return FindingCatAILLMKeys, "aistudio", verifier.KeyOriginOfficial
		}
	case containsAnySub(hay, "integrate.api.nvidia.com", "nvidia nim", "nvapi-"):
		return FindingCatAILLMKeys, "nvidia", verifier.KeyOriginOfficial
	case containsAnySub(hay, "replicate.com", "r8_"):
		return FindingCatAILLMKeys, "replicate", verifier.KeyOriginOfficial
	case containsAnySub(hay, "tavily", "tvly-"):
		return FindingCatAILLMKeys, "tavily", verifier.KeyOriginOfficial
	case containsAnySub(hay, "pinecone", "pcsk_"):
		return FindingCatAILLMKeys, "pinecone", verifier.KeyOriginOfficial
	}

	if baseCat == FindingCatAILLMKeys {
		switch {
		case containsAnySub(hay, "anthropic", "claude"):
			return baseCat, "claude", verifier.KeyOriginOfficial
		case containsAnySub(hay, "openrouter"):
			return baseCat, "openrouter", verifier.KeyOriginOfficial
		case containsAnySub(hay, "openai"):
			return baseCat, "openai", verifier.KeyOriginOfficial
		case containsAnySub(hay, "deepseek"):
			return baseCat, "deepseek", verifier.KeyOriginOfficial
		case containsAnySub(hay, "groq"):
			return baseCat, "groq", verifier.KeyOriginOfficial
		case containsAnySub(hay, "xai", "grok"):
			return baseCat, "xai", verifier.KeyOriginOfficial
		case containsAnySub(hay, "huggingface", "hf_"):
			return baseCat, "huggingface", verifier.KeyOriginOfficial
		case containsAnySub(hay, "dashscope", "qwen", "bailian"):
			return baseCat, "dashscope", verifier.KeyOriginOfficial
		case containsAnySub(hay, "mistral"):
			return baseCat, "mistral", verifier.KeyOriginOfficial
		case containsAnySub(hay, "cohere"):
			return baseCat, "cohere", verifier.KeyOriginOfficial
		case containsAnySub(hay, "together"):
			return baseCat, "together", verifier.KeyOriginOfficial
		case containsAnySub(hay, "perplexity"):
			return baseCat, "perplexity", verifier.KeyOriginOfficial
		case containsAnySub(hay, "fireworks"):
			return baseCat, "fireworks", verifier.KeyOriginOfficial
		case containsAnySub(hay, "deepinfra"):
			return baseCat, "deepinfra", verifier.KeyOriginOfficial
		case containsAnySub(hay, "cerebras", "csk-", "csk_"):
			return baseCat, "cerebras", verifier.KeyOriginOfficial
		case containsAnySub(hay, "sambanova"):
			return baseCat, "sambanova", verifier.KeyOriginOfficial
		case containsAnySub(hay, "moonshot", "kimi"):
			return baseCat, "moonshot", verifier.KeyOriginOfficial
		case containsAnySub(hay, "zhipu", "bigmodel"):
			return baseCat, "zhipu", verifier.KeyOriginOfficial
		case containsAnySub(hay, "siliconflow"):
			return baseCat, "siliconflow", verifier.KeyOriginOfficial
		case containsAnySub(hay, "volcengine", "volces", "doubao"):
			return baseCat, "volcengine", verifier.KeyOriginOfficial
		case containsAnySub(hay, "qianfan", "baidubce", "bce-v3/altak"):
			return baseCat, "qianfan", verifier.KeyOriginOfficial
		case containsAnySub(hay, "minimax"):
			return baseCat, "minimax", verifier.KeyOriginOfficial
		case containsAnySub(hay, "nvidia", "nvapi-"):
			return baseCat, "nvidia", verifier.KeyOriginOfficial
		case containsAnySub(hay, "replicate", "r8_"):
			return baseCat, "replicate", verifier.KeyOriginOfficial
		case containsAnySub(hay, "tavily", "tvly-"):
			return baseCat, "tavily", verifier.KeyOriginOfficial
		case containsAnySub(hay, "pinecone", "pcsk_"):
			return baseCat, "pinecone", verifier.KeyOriginOfficial
		default:
			return baseCat, "other_llm", verifier.KeyOriginUnknown
		}
	}
	if baseCat == FindingCatAILLMEndpoints {
		if gp, goOrigin := verifier.DetectGatewayContext(hay); gp != "" {
			return baseCat, gp, goOrigin
		}
		switch {
		case containsAnySub(hay, "ollama", "11434"):
			return baseCat, "ollama", verifier.KeyOriginGateway
		case containsAnySub(hay, "vllm"):
			return baseCat, "vllm", verifier.KeyOriginGateway
		case containsAnySub(hay, "litellm"):
			return baseCat, "litellm", verifier.KeyOriginGateway
		case containsAnySub(hay, "one-api", "one_api", "oneapi"):
			return baseCat, "one_api", verifier.KeyOriginGateway
		case containsAnySub(hay, "new-api", "new_api", "newapi"):
			return baseCat, "new_api", verifier.KeyOriginGateway
		case containsAnySub(hay, "dify"):
			return baseCat, "dify", verifier.KeyOriginAgentPlatform
		case containsAnySub(hay, "open-webui", "open_webui", "webui"):
			return baseCat, "open_webui", verifier.KeyOriginAgentPlatform
		case containsAnySub(hay, "comfyui"):
			return baseCat, "comfyui", verifier.KeyOriginAgentPlatform
		case containsAnySub(hay, "gradio"):
			return baseCat, "gradio", verifier.KeyOriginAgentPlatform
		case containsAnySub(hay, "vertex"):
			return baseCat, "vertex_proxy", verifier.KeyOriginGateway
		default:
			return baseCat, "ai_gateway", verifier.KeyOriginGateway
		}
	}
	if baseCat == FindingCatCloudIAMVCS {
		switch {
		case containsAnySub(hay, "oauth", "authorized_user", "ya29.", "gocspx-"):
			return baseCat, "google_oauth", verifier.KeyOriginCloudIAM
		case containsAnySub(hay, "gcp", "service_account", "google cloud"):
			return baseCat, "gcp_iam", verifier.KeyOriginCloudIAM
		case containsAnySub(hay, "aws", "iam", "sts", "s3://"):
			return baseCat, "aws_iam", verifier.KeyOriginCloudIAM
		case containsAnySub(hay, "cloudflare", "cf_api_token"):
			return baseCat, "cloudflare", verifier.KeyOriginCloudIAM
		case containsAnySub(hay, "digitalocean", "dop_v1_", "doo_v1_", "dor_v1_"):
			return baseCat, "digitalocean", verifier.KeyOriginCloudIAM
		case containsAnySub(hay, "alibaba cloud", "aliyun", "ltai"):
			return baseCat, "alibaba_cloud", verifier.KeyOriginCloudIAM
		case containsAnySub(hay, "sendgrid", "sg."):
			return baseCat, "sendgrid", verifier.KeyOriginCloudIAM
		case containsAnySub(hay, "datadog", "dd_api_key", "dd_app_key"):
			return baseCat, "datadog", verifier.KeyOriginCloudIAM
		case containsAnySub(hay, "sentry", "sntryu_", "sntrys_"):
			return baseCat, "sentry", verifier.KeyOriginCloudIAM
		case containsAnySub(hay, "npm_", "npm token", "npm registry"):
			return baseCat, "npm", verifier.KeyOriginCloudIAM
		case containsAnySub(hay, "pypi-ageichlwas5vcmc", "pypi token", "pypi.org"):
			return baseCat, "pypi", verifier.KeyOriginCloudIAM
		case containsAnySub(hay, "azure"):
			return baseCat, "azure_cloud", verifier.KeyOriginCloudIAM
		case containsAnySub(hay, "github", "ghp_", "gho_"):
			return baseCat, "github", verifier.KeyOriginCloudIAM
		case containsAnySub(hay, "gitlab", "glpat-", "glrt-", "gldt-"):
			return baseCat, "gitlab", verifier.KeyOriginCloudIAM
		case containsAnySub(hay, "stripe"):
			return baseCat, "stripe", verifier.KeyOriginCloudIAM
		case containsAnySub(hay, "slack", "xoxb"):
			return baseCat, "slack", verifier.KeyOriginCloudIAM
		case containsAnySub(hay, "twilio"):
			return baseCat, "twilio", verifier.KeyOriginCloudIAM
		case containsAnySub(hay, "firebase"):
			return baseCat, "firebase", verifier.KeyOriginCloudIAM
		case containsAnySub(hay, "kubernetes", "k8s", "kubelet", "docker"):
			return baseCat, "k8s_docker", verifier.KeyOriginInfrastructure
		default:
			return baseCat, "cloud_other", verifier.KeyOriginCloudIAM
		}
	}
	if baseCat == FindingCatDataInfraUnauth {
		switch {
		case containsAnySub(hay, "redis", "6379"):
			return baseCat, "redis", verifier.KeyOriginInfrastructure
		case containsAnySub(hay, "elastic", "9200", "kibana"):
			return baseCat, "elasticsearch", verifier.KeyOriginInfrastructure
		case containsAnySub(hay, "mongo", "27017"):
			return baseCat, "mongodb", verifier.KeyOriginInfrastructure
		case containsAnySub(hay, "postgres", "5432"):
			return baseCat, "postgresql", verifier.KeyOriginInfrastructure
		case containsAnySub(hay, "mysql", "mariadb", "3306"):
			return baseCat, "mysql", verifier.KeyOriginInfrastructure
		case containsAnySub(hay, "minio", "s3", "oss"):
			return baseCat, "minio_s3", verifier.KeyOriginInfrastructure
		case containsAnySub(hay, "kubernetes", "k8s", "kubelet", "docker"):
			return baseCat, "k8s_docker", verifier.KeyOriginInfrastructure
		case containsAnySub(hay, "grafana", "prometheus"):
			return baseCat, "grafana_prom", verifier.KeyOriginInfrastructure
		default:
			return baseCat, "infra_other", verifier.KeyOriginInfrastructure
		}
	}
	canon := DeriveCanonicalVulnClass(f.VulnClass, f.Name, f.Summary)
	if canon == "" {
		canon = VulnMisconfiguration
	}
	return baseCat, canon, ""
}

type trafficSummaryRow struct {
	Count  int
	URL    string
	Method string
}

func (d *DB) loadLootTrafficMap(taskID int64) map[int64]trafficSummaryRow {
	out := map[int64]trafficSummaryRow{}
	q := `
SELECT DISTINCT ON (b.finding_id)
    b.finding_id,
    COUNT(*) OVER (PARTITION BY b.finding_id) AS cnt,
    COALESCE(s.url, ''),
    COALESCE(s.method, 'GET')
FROM finding_traffic_bindings b
JOIN traffic_evidence_snapshots s ON s.id = b.snapshot_id
JOIN findings f ON f.id = b.finding_id`
	var args []any
	if taskID > 0 {
		q += ` WHERE f.task_id = $1`
		args = append(args, taskID)
	}
	q += ` ORDER BY b.finding_id, b.position ASC, b.id ASC`
	rows, err := d.Query(q, args...)
	if err != nil {
		return out
	}
	defer rows.Close()
	for rows.Next() {
		var fid int64
		var tr trafficSummaryRow
		if rows.Scan(&fid, &tr.Count, &tr.URL, &tr.Method) == nil && fid > 0 {
			out[fid] = tr
		}
	}
	return out
}

func (d *DB) loadLatestVerificationRunMap(taskID int64) map[int64]*VerificationRun {
	out := map[int64]*VerificationRun{}
	q := `
SELECT DISTINCT ON (vr.finding_id)
    vr.id, vr.finding_id, vr.task_id, vr.verifier_key, vr.gate_stage, vr.verdict, vr.liveness, vr.value_tier,
    vr.provider, vr.reason, vr.request_summary, vr.response_status, vr.response_excerpt,
    vr.evidence_snapshot_id, vr.duration_ms, vr.metadata, vr.created_at
FROM verification_runs vr
JOIN findings f ON f.id = vr.finding_id
WHERE vr.finding_id IS NOT NULL`
	var args []any
	if taskID > 0 {
		q += ` AND f.task_id = $1`
		args = append(args, taskID)
	}
	q += ` ORDER BY vr.finding_id, vr.id DESC`
	rows, err := d.Query(q, args...)
	if err != nil {
		return out
	}
	defer rows.Close()
	for rows.Next() {
		var r VerificationRun
		var rawMeta []byte
		if rows.Scan(
			&r.ID, &r.FindingID, &r.TaskID, &r.VerifierKey, &r.GateStage, &r.Verdict,
			&r.Liveness, &r.ValueTier, &r.Provider, &r.Reason, &r.RequestSummary,
			&r.ResponseStatus, &r.ResponseExcerpt, &r.EvidenceSnapshotID, &r.DurationMS,
			&rawMeta, &r.CreatedAt,
		) != nil || r.FindingID == nil {
			continue
		}
		if len(rawMeta) > 0 {
			_ = json.Unmarshal(rawMeta, &r.Metadata)
		}
		out[*r.FindingID] = &r
	}
	return out
}

func (d *DB) loadLootAssetURLMap(findings []*DBFinding) map[int64]string {
	idSet := map[int64]bool{}
	for _, f := range findings {
		if f == nil {
			continue
		}
		for _, aid := range f.AssetIDs {
			if aid > 0 {
				idSet[aid] = true
			}
		}
	}
	if len(idSet) == 0 {
		return nil
	}
	ids := make([]int64, 0, len(idSet))
	for aid := range idSet {
		ids = append(ids, aid)
	}
	assets, err := d.Assets().GetByIDs(ids)
	if err != nil {
		return nil
	}
	m := make(map[int64]string, len(assets))
	for _, a := range assets {
		if a == nil {
			continue
		}
		u := strings.TrimSpace(a.URL)
		if u == "" && strings.TrimSpace(a.Domain) != "" {
			if a.Port != nil && *a.Port == 443 {
				u = "https://" + strings.TrimSpace(a.Domain)
			} else if a.Port != nil && *a.Port > 0 && *a.Port != 80 {
				u = fmt.Sprintf("http://%s:%d", strings.TrimSpace(a.Domain), *a.Port)
			} else {
				u = "http://" + strings.TrimSpace(a.Domain)
			}
		} else if u == "" && strings.TrimSpace(a.IP) != "" {
			if a.Port != nil && *a.Port > 0 {
				u = fmt.Sprintf("http://%s:%d", strings.TrimSpace(a.IP), *a.Port)
			} else {
				u = strings.TrimSpace(a.IP)
			}
		}
		if u != "" {
			m[a.ID] = u
		}
	}
	return m
}

func resolveLootTarget(f *DBFinding, tr trafficSummaryRow, assetURLs map[int64]string, sec *verifier.SecretCandidate) string {
	if sec != nil && strings.TrimSpace(sec.BaseURL) != "" {
		return strings.TrimSpace(sec.BaseURL)
	}
	if strings.TrimSpace(tr.URL) != "" {
		return strings.TrimSpace(tr.URL)
	}
	for _, aid := range f.AssetIDs {
		if u := assetURLs[aid]; u != "" {
			return u
		}
	}
	if m := urlInTextRe.FindString(f.Evidence + " " + f.Summary); m != "" {
		return strings.TrimRight(m, ".,;\"'")
	}
	if m := lootHostPortRe.FindString(f.Name + " " + f.Summary); m != "" {
		return m
	}
	return ""
}

func buildConciseMetric(f *DBFinding, run *VerificationRun, poeCount int) string {
	if run != nil {
		if run.Metadata != nil {
			if q, ok := run.Metadata["quota_note"].(string); ok && strings.TrimSpace(q) != "" {
				return truncateStr(strings.TrimSpace(q), 68)
			}
			if mc, ok := run.Metadata["model_count"].(float64); ok && mc > 0 {
				return fmt.Sprintf("%d models", int(mc))
			}
			if bal, ok := run.Metadata["balance"].(string); ok && strings.TrimSpace(bal) != "" {
				return truncateStr(bal, 64)
			}
		}
		if strings.TrimSpace(run.Reason) != "" {
			return truncateStr(strings.TrimSpace(run.Reason), 68)
		}
		if run.ResponseStatus > 0 {
			return fmt.Sprintf("HTTP %d · %s", run.ResponseStatus, run.Liveness)
		}
	}
	if f != nil && f.IntelMeta != nil {
		if q, ok := f.IntelMeta["quota_note"].(string); ok && strings.TrimSpace(q) != "" {
			return truncateStr(q, 68)
		}
		if q, ok := f.IntelMeta["summary_1line"].(string); ok && strings.TrimSpace(q) != "" {
			return truncateStr(q, 68)
		}
	}
	if f != nil && strings.TrimSpace(f.VerificationNote) != "" && !strings.EqualFold(strings.TrimSpace(f.VerificationNote), "no proof traffic bound") {
		return truncateStr(f.VerificationNote, 68)
	}
	if poeCount > 0 {
		return fmt.Sprintf("POE ×%d", poeCount)
	}
	if f != nil && f.PoELevel > 0 {
		return fmt.Sprintf("PoE L%d", f.PoELevel)
	}
	if f != nil {
		return fmt.Sprintf("%s · %s", strings.ToUpper(strings.TrimSpace(f.Severity)), strings.TrimSpace(f.Status))
	}
	return ""
}

func buildDeterministicVerifyCmd(provider, secret, target string, tr trafficSummaryRow) string {
	sec := strings.TrimSpace(secret)
	if sec != "" && !strings.HasPrefix(sec, "{") {
		switch provider {
		case "aistudio":
			return fmt.Sprintf("curl -sS https://generativelanguage.googleapis.com/v1beta/models -H %q", "x-goog-api-key: "+sec)
		case "vertex_ai":
			return fmt.Sprintf("curl -sS -X POST https://aiplatform.googleapis.com/v1/publishers/google/models/gemini-2.5-flash:generateContent -H %q -H 'Content-Type: application/json' -d '{\"contents\":[{\"parts\":[{\"text\":\"hi\"}]}],\"generationConfig\":{\"maxOutputTokens\":1}}'", "x-goog-api-key: "+sec)
		case "aws_bedrock":
			if strings.HasPrefix(sec, "AKIA") || strings.HasPrefix(sec, "ASIA") {
				return "aws sts get-caller-identity --output json"
			}
			return fmt.Sprintf("curl -sS https://bedrock.us-east-1.amazonaws.com/foundation-models -H %q", "Authorization: Bearer "+sec)
		case "openai":
			return fmt.Sprintf("curl -sS https://api.openai.com/v1/models -H %q", "Authorization: Bearer "+sec)
		case "claude":
			return fmt.Sprintf("curl -sS https://api.anthropic.com/v1/models -H %q -H 'anthropic-version: 2023-06-01'", "x-api-key: "+sec)
		case "openrouter":
			return fmt.Sprintf("curl -sS https://openrouter.ai/api/v1/auth/key -H %q", "Authorization: Bearer "+sec)
		case "deepseek":
			return fmt.Sprintf("curl -sS https://api.deepseek.com/user/balance -H %q", "Authorization: Bearer "+sec)
		case "groq":
			return fmt.Sprintf("curl -sS https://api.groq.com/openai/v1/models -H %q", "Authorization: Bearer "+sec)
		case "xai":
			return fmt.Sprintf("curl -sS https://api.x.ai/v1/models -H %q", "Authorization: Bearer "+sec)
		case "huggingface":
			return fmt.Sprintf("curl -sS https://huggingface.co/api/whoami-v2 -H %q", "Authorization: Bearer "+sec)
		case "dashscope":
			return fmt.Sprintf("curl -sS https://dashscope.aliyuncs.com/compatible-mode/v1/models -H %q", "Authorization: Bearer "+sec)
		case "azure_openai":
			if strings.HasPrefix(target, "http") {
				return fmt.Sprintf("curl -sS %q -H %q", strings.TrimRight(target, "/")+"/openai/models?api-version=2024-10-21", "api-key: "+sec)
			}
		case "github":
			return fmt.Sprintf("curl -sS https://api.github.com/user -H %q", "Authorization: Bearer "+sec)
		case "gitlab":
			return fmt.Sprintf("curl -sS https://gitlab.com/api/v4/user -H %q", "PRIVATE-TOKEN: "+sec)
		case "stripe":
			return fmt.Sprintf("curl -sS https://api.stripe.com/v1/account -H %q", "Authorization: Bearer "+sec)
		case "slack":
			return fmt.Sprintf("curl -sS -X POST https://slack.com/api/auth.test -H %q", "Authorization: Bearer "+sec)
		case "perplexity":
			return fmt.Sprintf("curl -sS https://api.perplexity.ai/v1/models -H %q", "Authorization: Bearer "+sec)
		case "fireworks":
			return fmt.Sprintf("curl -sS https://api.fireworks.ai/inference/v1/models -H %q", "Authorization: Bearer "+sec)
		case "deepinfra":
			return fmt.Sprintf("curl -sS https://api.deepinfra.com/v1/openai/models -H %q", "Authorization: Bearer "+sec)
		case "cerebras":
			return fmt.Sprintf("curl -sS https://api.cerebras.ai/v1/models -H %q", "Authorization: Bearer "+sec)
		case "sambanova":
			return fmt.Sprintf("curl -sS https://api.sambanova.ai/v1/models -H %q", "Authorization: Bearer "+sec)
		case "moonshot":
			return fmt.Sprintf("curl -sS https://api.moonshot.cn/v1/models -H %q", "Authorization: Bearer "+sec)
		case "zhipu":
			return fmt.Sprintf("curl -sS https://open.bigmodel.cn/api/paas/v4/models -H %q", "Authorization: Bearer "+sec)
		case "siliconflow":
			return fmt.Sprintf("curl -sS https://api.siliconflow.cn/v1/models -H %q", "Authorization: Bearer "+sec)
		case "volcengine":
			return fmt.Sprintf("curl -sS https://ark.cn-beijing.volces.com/api/v3/models -H %q", "Authorization: Bearer "+sec)
		case "qianfan":
			return fmt.Sprintf("curl -sS https://qianfan.baidubce.com/v2/models -H %q", "Authorization: Bearer "+sec)
		case "minimax":
			return fmt.Sprintf("curl -sS https://api.minimax.chat/v1/models -H %q", "Authorization: Bearer "+sec)
		case "nvidia":
			return fmt.Sprintf("curl -sS https://integrate.api.nvidia.com/v1/models -H %q", "Authorization: Bearer "+sec)
		case "replicate":
			return fmt.Sprintf("curl -sS https://api.replicate.com/v1/account -H %q", "Authorization: Bearer "+sec)
		case "tavily":
			return fmt.Sprintf("curl -sS https://api.tavily.com/usage -H %q", "Authorization: Bearer "+sec)
		case "pinecone":
			return fmt.Sprintf("curl -sS https://api.pinecone.io/indexes -H %q", "Authorization: Bearer "+sec)
		case "cloudflare":
			return fmt.Sprintf("curl -sS https://api.cloudflare.com/client/v4/user/tokens/verify -H %q", "Authorization: Bearer "+sec)
		case "digitalocean":
			return fmt.Sprintf("curl -sS https://api.digitalocean.com/v2/account -H %q", "Authorization: Bearer "+sec)
		case "sendgrid":
			return fmt.Sprintf("curl -sS https://api.sendgrid.com/v3/scopes -H %q", "Authorization: Bearer "+sec)
		case "sentry":
			return fmt.Sprintf("curl -sS https://sentry.io/api/0/ -H %q", "Authorization: Bearer "+sec)
		case "npm":
			return fmt.Sprintf("curl -sS https://registry.npmjs.org/-/whoami -H %q", "Authorization: Bearer "+sec)
		case "google_oauth":
			if strings.HasPrefix(sec, "ya29.") {
				return fmt.Sprintf("curl -sS %q", "https://oauth2.googleapis.com/tokeninfo?access_token="+sec)
			}
		}
	}
	if strings.TrimSpace(tr.URL) != "" {
		m := strings.ToUpper(strings.TrimSpace(tr.Method))
		if m == "" {
			m = "GET"
		}
		return fmt.Sprintf("curl -isk -X %s %q", m, tr.URL)
	}
	if strings.HasPrefix(target, "http://") || strings.HasPrefix(target, "https://") {
		return fmt.Sprintf("curl -isk %q", target)
	}
	return ""
}

func resolveLootLivenessAndTier(f *DBFinding, run *VerificationRun, unprobedSibling bool, poeCount int) (liveness, tier, verifierKey string) {
	tier = strings.ToUpper(strings.TrimSpace(f.ValueTier))
	if tier == "" {
		switch strings.ToLower(strings.TrimSpace(f.Severity)) {
		case "critical":
			tier = "P0"
		case "high":
			tier = "P1"
		case "medium":
			tier = "P2"
		default:
			tier = "P3"
		}
	}
	if unprobedSibling {
		return "unverified", tier, f.VerifierKey
	}
	if run != nil {
		verifierKey = run.VerifierKey
		if run.ValueTier != "" {
			tier = strings.ToUpper(strings.TrimSpace(run.ValueTier))
		}
		lv := strings.ToLower(strings.TrimSpace(run.Liveness))
		switch lv {
		case "live", "limited", "revoked", "exhausted", "unreachable":
			return lv, tier, verifierKey
		}
		switch strings.ToLower(strings.TrimSpace(run.Verdict)) {
		case "confirmed":
			return "live", tier, verifierKey
		case "rejected":
			return "revoked", tier, verifierKey
		}
	}

	st := strings.ToLower(strings.TrimSpace(f.Status))
	fv := strings.ToLower(strings.TrimSpace(f.FunnelVerdict))
	vs := strings.ToLower(strings.TrimSpace(f.VerificationStatus))
	if st == FindingFalsePositive || vs == "false_positive" || fv == "rejected" {
		return "revoked", "P3", f.VerifierKey
	}
	if fv == "confirmed" || vs == "verified" {
		return "live", tier, f.VerifierKey
	}
	if st == FindingConfirmed || f.PoELevel >= 3 || poeCount > 0 {
		return "observed", tier, f.VerifierKey
	}
	return "unverified", tier, f.VerifierKey
}

func lootStageForLiveness(lv string) string {
	switch lv {
	case "live", "limited", "observed":
		return "usable"
	case "revoked", "exhausted":
		return "rejected"
	default:
		return "unverified"
	}
}

// lootStageForQualification maps a qualification verdict onto the funnel stage.
// Only a qualified item counts as usable; a sealed item is preserved but not
// counted; unqualified items fall back to their liveness stage.
func lootStageForQualification(lv, qualification string) string {
	if base := lootStageForLiveness(lv); base == "rejected" {
		return "rejected"
	}
	switch strings.ToLower(strings.TrimSpace(qualification)) {
	case "sealed":
		return "sealed"
	case "qualified":
		return "usable"
	default:
		// Only an explicit qualified verdict counts as usable loot. A missing
		// or unverified qualification stays unverified so it cannot be mistaken
		// for confirmed value.
		return "unverified"
	}
}

func livenessRank(lv string) int {
	switch lv {
	case "live":
		return 6
	case "limited":
		return 5
	case "observed":
		return 4
	case "unverified":
		return 3
	case "unreachable":
		return 2
	case "exhausted":
		return 1
	case "revoked":
		return 0
	default:
		return 2
	}
}

func qualificationRank(q string) int {
	switch strings.ToLower(strings.TrimSpace(q)) {
	case "qualified":
		return 3
	case "sealed":
		return 1
	default:
		return 2
	}
}

func valueTierRank(tier string) int {
	switch strings.ToUpper(strings.TrimSpace(tier)) {
	case "P0":
		return 4
	case "P1":
		return 3
	case "P2":
		return 2
	default:
		return 1
	}
}

func normalizeDedupTarget(target string) string {
	u, err := url.Parse(strings.TrimSpace(target))
	if err == nil && u.Host != "" {
		return strings.ToLower(u.Scheme + "://" + u.Host + strings.TrimRight(u.Path, "/"))
	}
	return strings.ToLower(strings.TrimSpace(target))
}

func runVerdictFor(f *DBFinding, run *VerificationRun) string {
	if run != nil && strings.TrimSpace(run.Verdict) != "" {
		return run.Verdict
	}
	if f != nil {
		return f.FunnelVerdict
	}
	return ""
}

// effectiveLootQualification resolves the deterministic qualification for one
// loot item from its per-key record, run metadata or derived evidence.
func effectiveLootQualification(f *DBFinding, run *VerificationRun, kv *KeyVerificationRecord, liveness, verdict, tier, category, provider, origin, secretKind string, hasProof bool, poe int) (string, string, map[string]any, float64, bool, string, bool) {
	if kv != nil {
		if q := strings.ToLower(strings.TrimSpace(kv.Qualification)); q == "qualified" || q == "sealed" || q == "unverified" {
			return q, kv.QualificationReason, kv.QualificationDetail, kv.SpendCapacityUSD, kv.SpendCapacityKnown, kv.SpendEvidence, kv.ModelCallable
		}
	}
	if run != nil {
		if q, ok := verifier.QualificationFromMetadata(run.Metadata, verifier.IsCredentialCategory(category, provider, secretKind), liveness, origin, provider, category, tier); ok {
			return q.Status, q.Reason, qualificationDetailMap(q), q.SpendCapacityUSD, q.SpendCapacityKnown, q.SpendEvidence, q.ModelCallable
		}
	}
	if f != nil {
		if q := strings.ToLower(strings.TrimSpace(f.Qualification)); q == "qualified" || q == "sealed" {
			return q, f.QualificationReason, f.QualificationDetail, 0, false, "", false
		}
	}
	isCred := verifier.IsCredentialCategory(category, provider, secretKind)
	var res verifier.QualificationResult
	if isCred {
		spend, known, spendEv := 0.0, false, ""
		modelCallable, modelEv := false, ""
		if run != nil {
			spend, known, spendEv = verifier.ExtractSpendCapacityUSD(run.Metadata, stringMetaAny(run.Metadata, "billing_tier"), stringMetaAny(run.Metadata, "quota_note"), run.ResponseExcerpt)
			modelCallable, modelEv = verifier.DeriveModelCallable(verifier.ModelCallableFromMetadata(run.Metadata), run.RequestSummary, run.ResponseExcerpt)
		}
		res = verifier.EvaluateCredentialQualification(liveness, origin, provider, category, tier, secretKind, verdict, spend, known, spendEv, modelCallable, modelEv)
	} else {
		verStatus := ""
		if f != nil {
			verStatus = f.VerificationStatus
		}
		res = verifier.EvaluateVulnerabilityQualification(liveness, verdict, tier, verStatus, poe, hasProof)
	}
	return res.Status, res.Reason, qualificationDetailMap(res), res.SpendCapacityUSD, res.SpendCapacityKnown, res.SpendEvidence, res.ModelCallable
}

func qualificationDetailMap(q verifier.QualificationResult) map[string]any {
	var out map[string]any
	if len(q.DetailMap()) == 0 {
		return nil
	}
	_ = json.Unmarshal(q.DetailMap(), &out)
	return out
}

// BuildLootFunnel aggregates findings, Stage-2 verification runs, traffic POE,
// and extracted secrets into a 2-level categorized (Category -> Vendor/Type) funnel view.
func (d *DB) BuildLootFunnel(filter LootFunnelFilter) (*LootFunnelResponse, error) {
	if cached, ok := d.getCachedLootFunnel(filter, time.Now()); ok {
		return cached, nil
	}
	q := `SELECT ` + findingSelectCols + ` FROM findings f LEFT JOIN tasks t ON f.task_id = t.id WHERE 1=1`
	var args []any
	if filter.TaskID > 0 {
		args = append(args, filter.TaskID)
		q += ` AND f.task_id = $` + strconv.Itoa(len(args))
	}
	q += ` ORDER BY f.id DESC LIMIT 2000`
	rows, err := d.Query(q, args...)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	findings, err := scanFindings(rows)
	if err != nil {
		return nil, err
	}

	runs := d.loadLatestVerificationRunMap(filter.TaskID)
	trafficMap := d.loadLootTrafficMap(filter.TaskID)
	assetURLs := d.loadLootAssetURLMap(findings)

	summary := LootFunnelSummary{TotalFindings: len(findings)}
	dedupMap := map[string]*LootFunnelItem{}
	var dedupOrder []string

	mergeItem := func(it LootFunnelItem) {
		ex, exists := dedupMap[it.DedupKey]
		if !exists {
			it.FindingIDs = []int64{it.FindingID}
			dedupMap[it.DedupKey] = &it
			dedupOrder = append(dedupOrder, it.DedupKey)
			return
		}
		foundID := false
		for _, id := range ex.FindingIDs {
			if id == it.FindingID {
				foundID = true
				break
			}
		}
		if !foundID {
			ex.FindingIDs = append(ex.FindingIDs, it.FindingID)
		}
		if it.POECount > ex.POECount {
			ex.POECount = it.POECount
		}
		if ex.Target == "" && it.Target != "" {
			ex.Target = it.Target
		}
		if ex.VerifyCmd == "" && it.VerifyCmd != "" {
			ex.VerifyCmd = it.VerifyCmd
		}
		if valueTierRank(it.ValueTier) > valueTierRank(ex.ValueTier) {
			ex.ValueTier = it.ValueTier
		}
		lrNew := livenessRank(it.Liveness)
		lrOld := livenessRank(ex.Liveness)
		takeNewer := lrNew > lrOld ||
			(lrNew == lrOld && it.VerifiedBy == "agent" && ex.VerifiedBy != "agent") ||
			(lrNew == lrOld && it.VerifiedBy == ex.VerifiedBy && it.FindingID > ex.FindingID)
		if takeNewer {
			if lrNew > lrOld || (it.VerifiedBy == "agent" && ex.VerifiedBy != "agent") {
				ex.Category = it.Category
				ex.Provider = it.Provider
				if it.VerifyCmd != "" {
					ex.VerifyCmd = it.VerifyCmd
				}
			}
			ex.Liveness = it.Liveness
			ex.Stage = it.Stage
			if it.Metric != "" {
				ex.Metric = it.Metric
			}
			if it.VerifierKey != "" {
				ex.VerifierKey = it.VerifierKey
			}
			if it.BillingTier != "" {
				ex.BillingTier = it.BillingTier
			}
			if it.ActualConcurrency != "" {
				ex.ActualConcurrency = it.ActualConcurrency
			}
			if it.ActualRequest != "" {
				ex.ActualRequest = it.ActualRequest
			}
			if it.ActualResponse != "" {
				ex.ActualResponse = it.ActualResponse
			}
			if it.VerifiedBy != "" {
				ex.VerifiedBy = it.VerifiedBy
			}
			if it.AgentConvID > 0 {
				ex.AgentConvID = it.AgentConvID
			}
			ex.Qualification = it.Qualification
			ex.QualificationReason = it.QualificationReason
			ex.SealReason = it.SealReason
			ex.SpendCapacityUSD = it.SpendCapacityUSD
			ex.SpendCapacityKnown = it.SpendCapacityKnown
			ex.SpendEvidence = it.SpendEvidence
			ex.ModelCallable = it.ModelCallable
			ex.FindingID = it.FindingID
			ex.FindingName = it.FindingName
			ex.UpdatedAt = it.UpdatedAt
		} else {
			if ex.Metric == "" && it.Metric != "" {
				ex.Metric = it.Metric
			}
			if ex.BillingTier == "" && it.BillingTier != "" {
				ex.BillingTier = it.BillingTier
			}
			if ex.ActualConcurrency == "" && it.ActualConcurrency != "" {
				ex.ActualConcurrency = it.ActualConcurrency
			}
			if ex.ActualRequest == "" && it.ActualRequest != "" {
				ex.ActualRequest = it.ActualRequest
			}
			if ex.ActualResponse == "" && it.ActualResponse != "" {
				ex.ActualResponse = it.ActualResponse
			}
			if ex.VerifiedBy == "" && it.VerifiedBy != "" {
				ex.VerifiedBy = it.VerifiedBy
			}
			if ex.AgentConvID == 0 && it.AgentConvID > 0 {
				ex.AgentConvID = it.AgentConvID
			}
			if qualificationRank(it.Qualification) > qualificationRank(ex.Qualification) {
				ex.Qualification = it.Qualification
				ex.QualificationReason = it.QualificationReason
				ex.SealReason = it.SealReason
				ex.SpendCapacityUSD = it.SpendCapacityUSD
				ex.SpendCapacityKnown = it.SpendCapacityKnown
				ex.SpendEvidence = it.SpendEvidence
				ex.ModelCallable = it.ModelCallable
				ex.Stage = it.Stage
			}
		}
	}

	queryLower := strings.ToLower(strings.TrimSpace(filter.Query))

	for _, f := range findings {
		if f == nil {
			continue
		}
		st := strings.ToLower(strings.TrimSpace(f.Status))
		if st == FindingIgnored || st == FindingDuplicate || st == FindingFixed || IsNegativeConclusionFinding(f) {
			summary.ExcludedNoise++
			continue
		}

		tr := trafficMap[f.ID]
		poeCount := max(f.TrafficCount, tr.Count)
		run := runs[f.ID]
		rawText := strings.Join([]string{f.Name, f.VulnClass, f.Summary, f.Evidence}, "\n")
		secrets := verifier.ExtractAllSecrets(rawText)

		if len(secrets) > 0 {
			verifiedSHA := ""
			if run != nil && run.Metadata != nil {
				verifiedSHA, _ = run.Metadata["verified_secret_sha16"].(string)
			}
			limit := min(25, len(secrets))
			for idx, sec := range secrets[:limit] {
				secCopy := sec
				sha16 := verifier.SecretSHA16(secCopy.Secret)
				target := resolveLootTarget(f, tr, assetURLs, &secCopy)
				cat, prov, origin := ClassifyLootProviderAndCategoryDetailed(f, run, &secCopy, target)
				kv := lookupKeyVerification(f.IntelMeta, sha16)
				hayForClass := strings.ToLower(strings.Join([]string{f.Name, f.VulnClass, f.Summary, f.Evidence, target}, " "))

				matchedRun := run != nil && (len(secrets) == 1 ||
					(verifiedSHA != "" && verifiedSHA == sha16) ||
					(verifiedSHA == "" && strings.EqualFold(run.Verdict, "rejected")) ||
					(verifiedSHA == "" && idx == 0))
				unprobedSibling := run != nil && len(secrets) > 1 && !matchedRun
				var runForItem *VerificationRun
				if matchedRun {
					runForItem = run
				}
				lv, tier, vkey := resolveLootLivenessAndTier(f, runForItem, unprobedSibling, poeCount)
				var metric string
				if unprobedSibling {
					metric = fmt.Sprintf("#%d · unprobed key", f.ID)
				} else {
					metric = buildConciseMetric(f, runForItem, poeCount)
				}
				vcmd := buildDeterministicVerifyCmd(prov, secCopy.Secret, target, tr)
				billingTier, actualReq, actualResp, verifiedBy := fallbackFieldsFromRun(runForItem)
				var agentConvID int64

				if kv != nil {
					cat, prov, origin, lv, tier, billingTier, actualReq, actualResp, vcmd, metric, verifiedBy, agentConvID = applyKeyVerificationOverride(
						kv, cat, prov, origin, lv, tier, billingTier, actualReq, actualResp, vcmd, metric, hayForClass,
					)
				}

				billingTier = sanitizeLootBillingTier(billingTier, origin)
				runVerdict := runVerdictFor(f, runForItem)
				qual, qualReason, qualDetail, spendUSD, spendKnown, spendEv, modelCallable := effectiveLootQualification(
					f, runForItem, kv, lv, runVerdict, tier, cat, prov, origin, secCopy.SecretKind, poeCount > 0, poeCount,
				)
				dedupKey := fmt.Sprintf("sec:%s", sha16)
				item := LootFunnelItem{
					DedupKey:            dedupKey,
					SecretSHA16:         sha16,
					Category:            cat,
					Provider:            prov,
					Origin:              origin,
					VulnClass:           DeriveCanonicalVulnClass(f.VulnClass, f.Name, f.Summary),
					ValueTier:           tier,
					Liveness:            lv,
					Stage:               lootStageForQualification(lv, qual),
					Metric:              metric,
					BillingTier:         billingTier,
					ActualConcurrency:   valueOrEmpty(kv, func(r *KeyVerificationRecord) string { return r.ActualConcurrency }),
					ActualRequest:       actualReq,
					ActualResponse:      actualResp,
					VerifiedBy:          verifiedBy,
					AgentConvID:         agentConvID,
					Target:              target,
					SecretPlain:         secCopy.Secret,
					SecretMasked:        secCopy.Secret,
					SecretKind:          secCopy.SecretKind,
					VerifyCmd:           vcmd,
					VerifierKey:         vkey,
					POECount:            poeCount,
					FindingID:           f.ID,
					TaskID:              f.TaskID,
					FindingName:         truncateStr(firstNonEmptyLootStr(f.Name, f.VulnClass), 80),
					UpdatedAt:           f.CreatedAt.UTC().Format("2006-01-02T15:04:05Z"),
					Qualification:       qual,
					QualificationReason: qualReason,
					SealReason:          qualReason,
					SpendCapacityUSD:    spendUSD,
					SpendCapacityKnown:  spendKnown,
					SpendEvidence:       spendEv,
					ModelCallable:       modelCallable,
				}
				_ = qualDetail
				mergeItem(item)
			}
			continue
		}

		target := resolveLootTarget(f, tr, assetURLs, nil)
		cat, prov, origin := ClassifyLootProviderAndCategoryDetailed(f, run, nil, target)
		lv, tier, vkey := resolveLootLivenessAndTier(f, run, false, poeCount)
		metric := buildConciseMetric(f, run, poeCount)
		vcmd := buildDeterministicVerifyCmd(prov, "", target, tr)
		canonVuln := DeriveCanonicalVulnClass(f.VulnClass, f.Name, f.Summary)
		dedupKey := fmt.Sprintf("surf:%s:%s:%s:%s", cat, prov, firstNonEmptyLootStr(normalizeDedupTarget(target), fmt.Sprintf("f%d", f.ID)), canonVuln)

		billingTier, actualReq, actualResp, verifiedBy := fallbackFieldsFromRun(run)
		var agentConvID int64
		kv := lookupKeyVerification(f.IntelMeta, "default")
		if kv == nil {
			kv = lookupKeyVerification(f.IntelMeta, dedupKey)
		}
		if kv != nil {
			hayForClass := strings.ToLower(strings.Join([]string{f.Name, f.VulnClass, f.Summary, f.Evidence, target}, " "))
			cat, prov, origin, lv, tier, billingTier, actualReq, actualResp, vcmd, metric, verifiedBy, agentConvID = applyKeyVerificationOverride(
				kv, cat, prov, origin, lv, tier, billingTier, actualReq, actualResp, vcmd, metric, hayForClass,
			)
		}

		billingTier = sanitizeLootBillingTier(billingTier, origin)
		runVerdict := runVerdictFor(f, run)
		qual, qualReason, _, spendUSD, spendKnown, spendEv, modelCallable := effectiveLootQualification(
			f, run, kv, lv, runVerdict, tier, cat, prov, origin, "", poeCount > 0 || f.PoELevel >= 3, poeCount,
		)
		item := LootFunnelItem{
			DedupKey:            dedupKey,
			Category:            cat,
			Provider:            prov,
			Origin:              origin,
			VulnClass:           canonVuln,
			ValueTier:           tier,
			Liveness:            lv,
			Stage:               lootStageForQualification(lv, qual),
			Metric:              metric,
			BillingTier:         billingTier,
			ActualConcurrency:   valueOrEmpty(kv, func(r *KeyVerificationRecord) string { return r.ActualConcurrency }),
			ActualRequest:       actualReq,
			ActualResponse:      actualResp,
			VerifiedBy:          verifiedBy,
			AgentConvID:         agentConvID,
			Target:              target,
			VerifyCmd:           vcmd,
			VerifierKey:         vkey,
			POECount:            poeCount,
			FindingID:           f.ID,
			TaskID:              f.TaskID,
			FindingName:         truncateStr(firstNonEmptyLootStr(f.Name, f.VulnClass), 80),
			UpdatedAt:           f.CreatedAt.UTC().Format("2006-01-02T15:04:05Z"),
			Qualification:       qual,
			QualificationReason: qualReason,
			SealReason:          qualReason,
			SpendCapacityUSD:    spendUSD,
			SpendCapacityKnown:  spendKnown,
			SpendEvidence:       spendEv,
			ModelCallable:       modelCallable,
		}
		mergeItem(item)
	}

	catMap := map[string]*LootCategoryBucket{}
	provMap := map[string]map[string]*LootProviderBucket{}

	var filtered []*LootFunnelItem
	for _, k := range dedupOrder {
		it := dedupMap[k]
		if filter.FindingID > 0 && it.FindingID != filter.FindingID && !slices.Contains(it.FindingIDs, filter.FindingID) {
			continue
		}
		sort.Slice(it.FindingIDs, func(i, j int) bool { return it.FindingIDs[i] > it.FindingIDs[j] })
		if queryLower != "" {
			qParts := []string{
				it.Category, it.Provider, it.Origin, it.VulnClass, it.Target, it.Metric,
				it.BillingTier, it.ActualConcurrency, it.ActualRequest,
				it.FindingName, it.SecretMasked, it.SecretSHA16, it.DedupKey,
				fmt.Sprintf("#%d", it.FindingID),
			}
			for _, fid := range it.FindingIDs {
				qParts = append(qParts, fmt.Sprintf("#%d", fid))
			}
			qHay := strings.ToLower(strings.Join(qParts, " "))
			if !strings.Contains(qHay, queryLower) {
				continue
			}
		}

		summary.UniqueItems++
		if it.POECount > 0 {
			summary.WithPOE++
		}
		switch it.Liveness {
		case "live":
			summary.VerifiedLive++
		case "limited":
			summary.VerifiedLimited++
		case "observed":
			summary.Observed++
		case "revoked", "exhausted":
			summary.RejectedDead++
		default:
			summary.Unverified++
		}
		if it.Stage == "usable" {
			summary.UsableTotal++
		}
		switch strings.ToLower(strings.TrimSpace(it.Qualification)) {
		case "qualified":
			summary.Qualified++
		case "sealed":
			summary.Sealed++
		}
		if it.Category == FindingCatAILLMKeys && it.Origin == verifier.KeyOriginOfficial {
			summary.OfficialKeys++
			if it.Liveness == "live" || it.Liveness == "limited" {
				summary.OfficialLive++
			}
		}
		if it.Category == FindingCatAILLMEndpoints && (it.Origin == verifier.KeyOriginGateway || it.Origin == verifier.KeyOriginAgentPlatform) {
			summary.GatewayKeys++
		}

		cb := catMap[it.Category]
		if cb == nil {
			cb = &LootCategoryBucket{Category: it.Category}
			catMap[it.Category] = cb
			provMap[it.Category] = map[string]*LootProviderBucket{}
		}
		pb := provMap[it.Category][it.Provider]
		if pb == nil {
			pb = &LootProviderBucket{Provider: it.Provider}
			provMap[it.Category][it.Provider] = pb
		}
		cb.Total++
		pb.Total++
		switch it.Liveness {
		case "live":
			cb.Live++
			pb.Live++
		case "limited":
			cb.Limited++
			pb.Limited++
		case "observed":
			cb.Observed++
			pb.Observed++
		case "revoked", "exhausted":
			cb.Rejected++
			pb.Rejected++
		default:
			cb.Unverified++
			pb.Unverified++
		}
		if it.Stage == "usable" {
			cb.Usable++
			pb.Usable++
		}

		if filter.Category != "" && filter.Category != "all" && it.Category != filter.Category {
			continue
		}
		if filter.Provider != "" && filter.Provider != "all" && it.Provider != filter.Provider {
			continue
		}
		if fo := strings.ToLower(strings.TrimSpace(filter.Origin)); fo != "" && fo != "all" && strings.ToLower(it.Origin) != fo {
			continue
		}
		stage := strings.ToLower(strings.TrimSpace(filter.Stage))
		switch stage {
		case "", "all":
		case "usable":
			if it.Stage != "usable" {
				continue
			}
		case "live":
			if it.Liveness != "live" && it.Liveness != "limited" {
				continue
			}
		case "unverified":
			if it.Stage != "unverified" {
				continue
			}
		case "rejected":
			if it.Stage != "rejected" {
				continue
			}
		case "sealed":
			if it.Stage != "sealed" && strings.ToLower(strings.TrimSpace(it.Qualification)) != "sealed" {
				continue
			}
		case "qualified":
			if strings.ToLower(strings.TrimSpace(it.Qualification)) != "qualified" {
				continue
			}
		}
		filtered = append(filtered, it)
	}

	var categories []LootCategoryBucket
	for _, catKey := range OrderedFindingCategories {
		cb := catMap[catKey]
		if cb == nil || cb.Total == 0 {
			continue
		}
		for _, pb := range provMap[catKey] {
			cb.Providers = append(cb.Providers, *pb)
		}
		sort.Slice(cb.Providers, func(i, j int) bool {
			ui := cb.Providers[i].Live*10 + cb.Providers[i].Limited*5 + cb.Providers[i].Observed
			uj := cb.Providers[j].Live*10 + cb.Providers[j].Limited*5 + cb.Providers[j].Observed
			if ui != uj {
				return ui > uj
			}
			if cb.Providers[i].Total != cb.Providers[j].Total {
				return cb.Providers[i].Total > cb.Providers[j].Total
			}
			return cb.Providers[i].Provider < cb.Providers[j].Provider
		})
		categories = append(categories, *cb)
	}

	sort.Slice(filtered, func(i, j int) bool {
		li := livenessRank(filtered[i].Liveness)
		lj := livenessRank(filtered[j].Liveness)
		if li != lj {
			return li > lj
		}
		ti := valueTierRank(filtered[i].ValueTier)
		tj := valueTierRank(filtered[j].ValueTier)
		if ti != tj {
			return ti > tj
		}
		return filtered[i].FindingID > filtered[j].FindingID
	})

	totalFiltered := len(filtered)
	if len(filtered) > 500 {
		filtered = filtered[:500]
	}
	items := make([]LootFunnelItem, len(filtered))
	for i, it := range filtered {
		items[i] = *it
	}

	resp := &LootFunnelResponse{
		Summary:    summary,
		Categories: categories,
		Items:      items,
		TotalItems: totalFiltered,
	}
	d.putCachedLootFunnel(filter, resp, time.Now())
	return cloneLootFunnelResponse(resp), nil
}

func firstNonEmptyLootStr(vals ...string) string {
	for _, v := range vals {
		if t := strings.TrimSpace(v); t != "" {
			return t
		}
	}
	return ""
}

func valueOrEmpty(kv *KeyVerificationRecord, fn func(*KeyVerificationRecord) string) string {
	if kv == nil {
		return ""
	}
	return strings.TrimSpace(fn(kv))
}

func normalizeAgentLiveness(raw string) string {
	switch strings.ToLower(strings.TrimSpace(raw)) {
	case "live", "verified_live":
		return "live"
	case "limited", "quota_limited":
		return "limited"
	case "observed", "observed_usable":
		return "observed"
	case "exhausted":
		return "exhausted"
	case "revoked":
		return "revoked"
	case "unreachable":
		return "unreachable"
	default:
		return "unverified"
	}
}

func verdictForLootLiveness(lv string) string {
	switch lv {
	case "live", "limited", "observed":
		return "confirmed"
	case "revoked", "exhausted":
		return "rejected"
	case "unreachable":
		return "error"
	default:
		return "inconclusive"
	}
}

// LookupKeyVerification returns the stored per-key verification record from a
// finding's intel_meta, or nil when absent.
func LookupKeyVerification(intelMeta map[string]any, keyID string) *KeyVerificationRecord {
	return lookupKeyVerification(intelMeta, keyID)
}

func lookupKeyVerification(intelMeta map[string]any, keyID string) *KeyVerificationRecord {
	if len(intelMeta) == 0 || strings.TrimSpace(keyID) == "" {
		return nil
	}
	rawKVs, ok := intelMeta["key_verifications"]
	if !ok || rawKVs == nil {
		return nil
	}
	kvMap, ok := rawKVs.(map[string]any)
	if !ok {
		return nil
	}
	entry, ok := kvMap[keyID]
	if !ok || entry == nil {
		return nil
	}
	b, err := json.Marshal(entry)
	if err != nil {
		return nil
	}
	var rec KeyVerificationRecord
	if json.Unmarshal(b, &rec) != nil {
		return nil
	}
	return &rec
}

// sanitizeLootBillingTier keeps billing_tier as an actual observed plan/credit
// label and drops prose like "未知/无计费/无鉴权/自托管..." or self-hosted gateway
// internal budgets that were previously polluting the paid-tier column.
func sanitizeLootBillingTier(raw, origin string) string {
	bt := strings.TrimSpace(raw)
	if bt == "" {
		return ""
	}
	low := strings.ToLower(bt)
	if strings.HasPrefix(low, "未知") || containsAnySub(low, "无法观测", "无法观察", "无法查看", "无法确认余额", "n/a", "unknown") {
		return ""
	}
	nonBilling := containsAnySub(low, "无计费", "无鉴权", "无认证", "aclsenabled", "aclsenabled", "自托管", "无 token", "无密钥", "无端点", "无速率限制头", "无余额概念")
	if nonBilling {
		// Keep only if the same annotation still states an explicit paid/free tier.
		if !containsAnySub(low, "pay-as-you-go", "tier", "credit", "free tier", "quota", "exhausted", "budget", "余额", "额度") {
			return ""
		}
	}
	if origin == verifier.KeyOriginGateway || origin == verifier.KeyOriginAgentPlatform {
		// Self-hosted gateway/platform keys do not have an official vendor billing tier.
		return ""
	}
	exhausted := containsAnySub(low, "无剩余额度", "额度为 0", "余额为 0", "quota exhausted", "insufficient_quota", "credit_balance_exhausted", "credit balance is too low")
	freeTier := strings.Contains(low, "free tier") || strings.Contains(low, "免费")
	switch {
	case freeTier && exhausted:
		return "Free Tier · Quota exhausted"
	case exhausted:
		return "Quota/credit exhausted"
	case freeTier:
		return "Free Tier"
	}
	if strings.Contains(low, "pay-as-you-go") || strings.Contains(low, "按量") {
		// Keep concise observed detail (e.g. tier/credit) if not overly long.
		if r := []rune(bt); len(r) > 96 {
			return string(r[:96]) + "…"
		}
		return bt
	}
	if r := []rune(bt); len(r) > 96 {
		return string(r[:96]) + "…"
	}
	return bt
}

func fallbackFieldsFromRun(run *VerificationRun) (billingTier, actualReq, actualResp, verifiedBy string) {
	if run == nil {
		return "", "", "", ""
	}
	verifiedBy = "builtin"
	if vb, ok := run.Metadata["verified_by"].(string); ok && strings.TrimSpace(vb) != "" {
		verifiedBy = strings.TrimSpace(vb)
	}
	// Billing tier is only surfaced when a verifier explicitly observed it.
	// Generic model counts / balances belong in metric/quota_note, not billing_tier.
	if bt, ok := run.Metadata["billing_tier"].(string); ok && strings.TrimSpace(bt) != "" {
		billingTier = strings.TrimSpace(bt)
	}
	if ar, ok := run.Metadata["actual_request"].(string); ok && strings.TrimSpace(ar) != "" {
		actualReq = strings.TrimSpace(ar)
	} else if strings.TrimSpace(run.RequestSummary) != "" {
		actualReq = strings.TrimSpace(run.RequestSummary)
		if run.ResponseStatus > 0 {
			actualReq += fmt.Sprintf(" -> HTTP %d", run.ResponseStatus)
		}
	}
	actualResp = strings.TrimSpace(run.ResponseExcerpt)
	return billingTier, actualReq, actualResp, verifiedBy
}

func applyKeyVerificationOverride(
	kv *KeyVerificationRecord,
	cat, prov, origin, lv, tier, billingTier, actualReq, actualResp, vcmd, metric, hay string,
) (outCat, outProv, outOrigin, outLv, outTier, outBilling, outReq, outResp, outCmd, outMetric, outVerifiedBy string, outConvID int64) {
	outCat, outProv, outOrigin, outLv, outTier = cat, prov, origin, lv, tier
	outBilling, outReq, outResp, outCmd, outMetric = billingTier, actualReq, actualResp, vcmd, metric

	mismatchOrigin := false
	providerRecognized := strings.TrimSpace(kv.Provider) == ""
	if strings.TrimSpace(kv.Provider) != "" {
		nc, np, no := NormalizeLootProviderDetailed(kv.Provider, kv.VerifierKey, "", hay)
		providerRecognized = np != ""
		kvOrigin := strings.ToLower(strings.TrimSpace(kv.Origin))
		if no != "" && kvOrigin == "" {
			kvOrigin = no
		}
		existingOrigin := strings.ToLower(strings.TrimSpace(outOrigin))
		// Never let a stale/incorrect per-key record move a self-hosted gateway
		// key into official vendor keys (or vice versa) when deterministic
		// secret/host classification already identified the origin.
		if (existingOrigin == verifier.KeyOriginGateway || existingOrigin == verifier.KeyOriginAgentPlatform) &&
			(kvOrigin == verifier.KeyOriginOfficial || kvOrigin == verifier.KeyOriginCloudIAM) {
			mismatchOrigin = true
		}
		if existingOrigin == verifier.KeyOriginOfficial &&
			(kvOrigin == verifier.KeyOriginGateway || kvOrigin == verifier.KeyOriginAgentPlatform) {
			mismatchOrigin = true
		}
		if !mismatchOrigin {
			if np != "" {
				outProv = np
				if no != "" {
					outOrigin = no
				}
				if nc != "" {
					outCat = nc
				}
			} else {
				outProv = strings.ToLower(strings.TrimSpace(kv.Provider))
			}
			if kvOrigin != "" {
				outOrigin = kvOrigin
			}
		}
	}
	if !mismatchOrigin && strings.TrimSpace(kv.Origin) != "" {
		outOrigin = strings.ToLower(strings.TrimSpace(kv.Origin))
	}
	if !mismatchOrigin && ValidFindingCategory(kv.Category) && (providerRecognized || !ValidFindingCategory(outCat)) {
		outCat = strings.ToLower(strings.TrimSpace(kv.Category))
	}
	// If the finding text clearly points at a self-hosted gateway, never let a
	// mislabeled official provider/category smuggle a gateway key into official AI keys.
	if outOrigin == "" && outProv != "" {
		if o := isGatewayLootProvider(outProv); o != "" {
			outOrigin = o
		} else if _, _, o := NormalizeLootProviderDetailed(outProv, "", "", hay); o != "" {
			outOrigin = o
		}
	}
	outCat, outProv, outOrigin = normalizeLootOriginCategory(outCat, outProv, outOrigin, hay)
	if nl := strings.TrimSpace(kv.Liveness); nl != "" {
		outLv = normalizeAgentLiveness(nl)
	}
	if nt := strings.ToUpper(strings.TrimSpace(kv.ValueTier)); nt == "P0" || nt == "P1" || nt == "P2" || nt == "P3" {
		outTier = nt
	}
	if bt := strings.TrimSpace(kv.BillingTier); bt != "" {
		outBilling = sanitizeLootBillingTier(bt, outOrigin)
	}
	if ar := strings.TrimSpace(kv.ActualRequest); ar != "" {
		outReq = ar
	}
	if resp := strings.TrimSpace(kv.ActualResponse); resp != "" {
		outResp = resp
	}
	// Legacy verifier runs stored a masked verify_cmd (<fe4893…fa09>); prefer
	// the deterministic command built from the full plaintext secret.
	if cmd := strings.TrimSpace(kv.VerifyCmd); cmd != "" && !LooksMaskedSecretText(cmd) {
		outCmd = cmd
	}
	if ms := firstNonEmptyLootStr(kv.ModelsSummary, kv.BillingTier, kv.ActualConcurrency); ms != "" {
		outMetric = truncateStr(ms, 72)
	}
	outVerifiedBy = firstNonEmptyLootStr(kv.VerifiedBy, "agent")
	outConvID = kv.ConversationID
	return
}

var httpStatusCodeRe = regexp.MustCompile(`\bHTTP\s+(\d{3})\b`)

// LooksMaskedSecretText reports whether s carries a legacy masked-credential
// marker (an abbreviated secret such as "<fe4893…fa09>", "sk-proj-…EgQA",
// "****", "__masked__" or "[REDACTED]").
func LooksMaskedSecretText(s string) bool {
	if strings.Contains(s, "****") || strings.Contains(s, "__masked__") || strings.Contains(s, "[REDACTED]") {
		return true
	}
	return maskedAbbrevRe.MatchString(s)
}

var maskedAbbrevRe = regexp.MustCompile(`<[^<>\s]+(?:…|\.\.\.)[^<>\s]+>|\b(?:sk|pk|rk|ghp|gho|ghs|ghu|ghr|github_pat|glpat|glrt|gldt|glcbt|gloas|xox[baprs]|xapp|AIza|ya29|AQ\.|ABSK|bedrock-api-key|gsk|hf_|api_org|xai|pplx|csk[-_]|nvapi|r8_|tvly|pcsk|LTAI|dop_v1|doo_v1|dor_v1|sntryu|sntrys|npm_|pypi-|SG\.|bce-v3)[A-Za-z0-9_./-]*…[A-Za-z0-9_./-]+\b|\b[0-9a-fA-F]{6,}…[0-9a-fA-F]{2,}\b`)

// RecordLootKeyVerification atomically persists per-key verification metadata
// into findings.intel_meta["key_verifications"][rec.KeyID], reconciles overall
// finding state across sibling keys, and records a matching audit row in
// verification_runs.
func (d *DB) RecordLootKeyVerification(findingID int64, rec KeyVerificationRecord) (*DBFinding, error) {
	f, _, err := d.recordLootKeyVerification(findingID, rec)
	return f, err
}

// RecordLootKeyVerificationWithRun is RecordLootKeyVerification returning the
// inserted verification run (used by automatic Stage-2 verification).
func (d *DB) RecordLootKeyVerificationWithRun(findingID int64, rec KeyVerificationRecord) (*DBFinding, *VerificationRun, error) {
	return d.recordLootKeyVerification(findingID, rec)
}

func (d *DB) recordLootKeyVerification(findingID int64, rec KeyVerificationRecord) (*DBFinding, *VerificationRun, error) {
	if d == nil || d.DB == nil || findingID <= 0 {
		return nil, nil, ErrFindingNotFound
	}
	tx, err := d.Begin()
	if err != nil {
		return nil, nil, err
	}
	defer tx.Rollback()

	var (
		curMetaRaw, curCat, curVuln, curName, curSummary, curEvidence string
		curStatus, curVerStatus, curTier                              string
		curVerifierKey                                                string
		taskID                                                        sql.NullInt64
	)
	if err := tx.QueryRow(`
SELECT COALESCE(intel_meta,'{}'::jsonb)::text, COALESCE(finding_category,''),
       COALESCE(vulnclass,''), COALESCE(name,''), COALESCE(summary,''), COALESCE(evidence,''),
       COALESCE(status,'pending'), COALESCE(verification_status,'unverified'),
       COALESCE(value_tier,''), COALESCE(verifier_key,''), task_id
FROM findings WHERE id=$1 FOR UPDATE`, findingID).Scan(
		&curMetaRaw, &curCat, &curVuln, &curName, &curSummary, &curEvidence,
		&curStatus, &curVerStatus, &curTier, &curVerifierKey, &taskID,
	); err != nil {
		if err == sql.ErrNoRows {
			return nil, nil, ErrFindingNotFound
		}
		return nil, nil, err
	}

	rec.KeyID = firstNonEmptyLootStr(rec.KeyID, "default")
	rec.Liveness = normalizeAgentLiveness(rec.Liveness)
	rec.ValueTier = strings.ToUpper(strings.TrimSpace(rec.ValueTier))
	if rec.ValueTier != "P0" && rec.ValueTier != "P1" && rec.ValueTier != "P2" && rec.ValueTier != "P3" {
		switch rec.Liveness {
		case "live":
			rec.ValueTier = "P1"
		case "revoked", "exhausted":
			rec.ValueTier = "P3"
		default:
			rec.ValueTier = firstNonEmptyLootStr(curTier, "P2")
		}
	}
	hay := strings.ToLower(strings.Join([]string{curCat, curVuln, curName, curSummary, curEvidence, rec.ActualRequest, rec.ModelsSummary}, " "))
	rec.Origin = strings.ToLower(strings.TrimSpace(rec.Origin))
	if rec.Provider != "" {
		normCat, normProv, normOrigin := NormalizeLootProviderDetailed(rec.Provider, rec.VerifierKey, "", hay)
		if normProv != "" {
			rec.Provider = normProv
			if rec.Origin == "" && normOrigin != "" {
				rec.Origin = normOrigin
			}
			if rec.Category == "" && normCat != "" {
				rec.Category = normCat
			}
		} else {
			rec.Provider = strings.ToLower(strings.TrimSpace(rec.Provider))
		}
	}
	if rec.Origin == "" && rec.Provider != "" {
		if o := isGatewayLootProvider(rec.Provider); o != "" {
			rec.Origin = o
		} else if _, _, o := NormalizeLootProviderDetailed(rec.Provider, "", "", hay); o != "" {
			rec.Origin = o
		}
	}
	if !ValidFindingCategory(rec.Category) {
		rec.Category = firstNonEmptyLootStr(curCat, DeriveFindingCategory(curVuln, curName, curSummary))
	}
	rec.Category, rec.Provider, rec.Origin = normalizeLootOriginCategory(rec.Category, rec.Provider, rec.Origin, hay)
	if (rec.Origin == verifier.KeyOriginGateway || rec.Origin == verifier.KeyOriginAgentPlatform) && strings.TrimSpace(rec.ModelsSummary) == "" && strings.TrimSpace(rec.BillingTier) != "" {
		rec.ModelsSummary = truncateStr(strings.TrimSpace(rec.BillingTier), 140)
	}
	rec.BillingTier = sanitizeLootBillingTier(rec.BillingTier, rec.Origin)
	rec.ActualConcurrency = truncateStr(strings.TrimSpace(rec.ActualConcurrency), 140)
	rec.ActualRequest = truncateStr(strings.TrimSpace(rec.ActualRequest), 240)
	rec.ActualResponse = truncateStr(strings.TrimSpace(rec.ActualResponse), 320)
	rec.VerifyCmd = strings.TrimSpace(rec.VerifyCmd)
	rec.ModelsSummary = truncateStr(strings.TrimSpace(rec.ModelsSummary), 140)
	rec.VerifiedBy = firstNonEmptyLootStr(rec.VerifiedBy, "agent")
	rec.VerifierKey = strings.TrimSpace(rec.VerifierKey)
	rec.VerifiedAt = time.Now().UTC().Format(time.RFC3339)

	// Multi-level qualification: deterministic from observed evidence only.
	spendUSD, spendKnown, spendEv := rec.SpendCapacityUSD, rec.SpendCapacityKnown, rec.SpendEvidence
	if !spendKnown {
		spendUSD, spendKnown, spendEv = verifier.ExtractSpendCapacityUSD(nil, rec.BillingTier, rec.ModelsSummary, rec.ActualResponse, rec.ActualRequest)
	}
	if spendEv == "" {
		spendEv = rec.SpendEvidence
	}
	modelCallable, modelEv := verifier.DeriveModelCallable(rec.ModelCallable, rec.ActualRequest, rec.ActualResponse)
	if rec.ModelEvidence != "" {
		modelEv = rec.ModelEvidence
	}
	if rec.Origin == verifier.KeyOriginCloudIAM && !verifier.IsAIModelCategory(rec.Category, rec.Provider, "") {
		if strings.TrimSpace(rec.ActualRequest) != "" || rec.Liveness == "live" || rec.Liveness == "limited" {
			modelCallable, modelEv = true, firstNonEmptyLootStr(modelEv, "not required")
		}
	}
	qualRes := verifier.EvaluateCredentialQualification(rec.Liveness, rec.Origin, rec.Provider, rec.Category, rec.ValueTier, "", verdictForLootLiveness(rec.Liveness), spendUSD, spendKnown, spendEv, modelCallable, modelEv)
	if rec.Origin == verifier.KeyOriginGateway || rec.Origin == verifier.KeyOriginAgentPlatform {
		// Gateway/platform keys never count as official usable loot; seal them
		// with a stable reason so the UI shows why they are excluded.
		qualRes.Status = verifier.QualificationSealed
		qualRes.Reason = "gateway_not_official"
		qualRes.Reasons = append([]string{"gateway_not_official"}, qualRes.Reasons...)
	}
	rec.SpendCapacityUSD, rec.SpendCapacityKnown, rec.SpendEvidence = qualRes.SpendCapacityUSD, qualRes.SpendCapacityKnown, qualRes.SpendEvidence
	rec.ModelCallable, rec.ModelEvidence = qualRes.ModelCallable, qualRes.ModelEvidence
	rec.Qualification, rec.QualificationReason = qualRes.Status, qualRes.Reason
	rec.ValidationLevels = qualRes.Levels
	_ = json.Unmarshal(qualRes.DetailMap(), &rec.QualificationDetail)

	meta := map[string]any{}
	if curMetaRaw != "" {
		_ = json.Unmarshal([]byte(curMetaRaw), &meta)
	}
	kvMap, _ := meta["key_verifications"].(map[string]any)
	if kvMap == nil {
		kvMap = map[string]any{}
	}
	recJSON, _ := json.Marshal(rec)
	var recMap map[string]any
	_ = json.Unmarshal(recJSON, &recMap)
	kvMap[rec.KeyID] = recMap
	meta["key_verifications"] = kvMap

	// Recompute finding-level state across all per-key verifications before writing
	// finding-level summary fields so a dead sibling key never overwrites a live key
	// on the same finding.
	bestRank := -1
	bestTierRank := -1
	best := rec
	anyUsable := false
	anyQualified := false
	anySealed := false
	anyUnverified := false
	allRejected := len(kvMap) > 0
	for _, rawEntry := range kvMap {
		eb, merr := json.Marshal(rawEntry)
		if merr != nil {
			continue
		}
		var itemRec KeyVerificationRecord
		if json.Unmarshal(eb, &itemRec) != nil {
			continue
		}
		itemLv := normalizeAgentLiveness(itemRec.Liveness)
		itemQual := strings.ToLower(strings.TrimSpace(itemRec.Qualification))
		st := lootStageForQualification(itemLv, itemQual)
		switch itemQual {
		case "qualified":
			anyQualified = true
		case "sealed":
			anySealed = true
		case "unverified":
			anyUnverified = true
		}
		if st == "usable" {
			anyUsable = true
		}
		if itemLv != "revoked" && itemLv != "exhausted" {
			allRejected = false
		}
		lr := livenessRank(itemLv)
		tr := valueTierRank(itemRec.ValueTier)
		qr := qualificationRank(itemQual)
		br := qualificationRank(best.Qualification)
		if lr > bestRank || (lr == bestRank && tr > bestTierRank) ||
			(lr == bestRank && tr == bestTierRank && qr > br) {
			bestRank = lr
			bestTierRank = tr
			best = itemRec
		}
	}
	findingQual := verifier.QualificationUnverified
	findingQualReason := ""
	switch {
	case anyQualified:
		findingQual = verifier.QualificationQualified
	case anyUsable:
		findingQual = verifier.QualificationQualified
	case anyUnverified && !anySealed:
		findingQual = verifier.QualificationUnverified
	case anySealed:
		findingQual = verifier.QualificationSealed
		findingQualReason = best.QualificationReason
	case len(kvMap) > 0:
		findingQual = verifier.QualificationUnverified
	}

	if best.BillingTier != "" {
		meta["billing_tier"] = best.BillingTier
	}
	if best.ActualConcurrency != "" {
		meta["actual_concurrency"] = best.ActualConcurrency
	}
	if best.ActualRequest != "" {
		meta["actual_request"] = best.ActualRequest
	}
	if best.VerifyCmd != "" {
		meta["verify_cmd"] = best.VerifyCmd
	}
	meta["updated_at"] = rec.VerifiedAt
	metaBytes, _ := json.Marshal(meta)

	nextCat := curCat
	if ValidFindingCategory(best.Category) && anyUsable {
		nextCat = best.Category
	}
	nextTier := curTier
	if best.ValueTier != "" {
		nextTier = best.ValueTier
	}
	qualDetailRaw := map[string]any{}
	if len(best.QualificationDetail) > 0 {
		qualDetailRaw = best.QualificationDetail
	} else if d := (verifier.QualificationResult{Status: findingQual, Reason: findingQualReason, SpendCapacityUSD: best.SpendCapacityUSD, SpendCapacityKnown: best.SpendCapacityKnown, SpendEvidence: best.SpendEvidence, ModelCallable: best.ModelCallable, ModelEvidence: best.ModelEvidence, Levels: best.ValidationLevels}).DetailMap(); len(d) > 0 {
		_ = json.Unmarshal(d, &qualDetailRaw)
	}
	qualDetailJSON, _ := json.Marshal(qualDetailRaw)
	nextVerifier := curVerifierKey
	if bp := firstNonEmptyLootStr(best.Provider, rec.Provider); bp != "" {
		switch {
		case strings.TrimSpace(best.VerifierKey) != "" && (strings.EqualFold(best.VerifiedBy, "builtin") || !strings.Contains(strings.ToLower(best.VerifierKey), "agent:")):
			nextVerifier = strings.TrimSpace(best.VerifierKey)
		case strings.TrimSpace(best.VerifierKey) != "":
			nextVerifier = strings.TrimSpace(best.VerifierKey)
		default:
			nextVerifier = "agent:" + bp
		}
	}

	var nextFunnelVerdict string
	nextFunnelStage := 2
	nextVerStatus := curVerStatus
	nextStatus := curStatus
	if anyUsable {
		nextFunnelVerdict = "confirmed"
		nextFunnelStage = 3
		nextVerStatus = "verified"
		if strings.EqualFold(curStatus, FindingPending) || strings.EqualFold(curStatus, FindingFalsePositive) || strings.EqualFold(curStatus, FindingSealed) {
			nextStatus = FindingConfirmed
		}
	} else if allRejected {
		nextFunnelVerdict = "rejected"
		nextFunnelStage = -1
		if strings.EqualFold(curVerStatus, "unverified") {
			nextVerStatus = "false_positive"
		}
		if strings.EqualFold(curStatus, FindingPending) || strings.EqualFold(curStatus, FindingSealed) {
			nextStatus = FindingFalsePositive
		}
	} else {
		nextFunnelVerdict = verdictForLootLiveness(best.Liveness)
		if findingQual == verifier.QualificationSealed {
			// Live/limited but below the value bar: preserve as sealed instead of
			// counting it as confirmed loot.
			nextStatus = FindingSealed
			if nextFunnelVerdict == "confirmed" {
				nextFunnelStage = 2
			}
		}
	}

	if _, err := tx.Exec(`
UPDATE findings SET
    intel_meta = $2,
    finding_category = $3,
    funnel_stage = $4,
    funnel_verdict = $5,
    funnel_reason = $6,
    verifier_key = $7,
    value_tier = CASE WHEN $8 <> '' THEN $8 ELSE value_tier END,
    qualification = $9,
    qualification_reason = $10,
    qualification_detail = $11::jsonb,
    verified_at = now()
WHERE id = $1`,
		findingID, string(metaBytes), nextCat, nextFunnelStage, nextFunnelVerdict,
		firstNonEmptyLootStr(best.ModelsSummary, best.BillingTier, best.ActualRequest),
		nextVerifier, nextTier, findingQual, findingQualReason, string(qualDetailJSON),
	); err != nil {
		return nil, nil, err
	}
	if err := applyAutomatedDispositionTx(tx, findingID, nextStatus); err != nil {
		return nil, nil, err
	}

	var tidPtr *int64
	if taskID.Valid && taskID.Int64 > 0 {
		v := taskID.Int64
		tidPtr = &v
	}
	respStatus := 0
	if m := httpStatusCodeRe.FindStringSubmatch(rec.ActualRequest + " " + rec.ActualResponse); len(m) == 2 {
		respStatus, _ = strconv.Atoi(m[1])
	}
	runMeta, _ := json.Marshal(map[string]any{
		"billing_tier":          rec.BillingTier,
		"actual_concurrency":    rec.ActualConcurrency,
		"actual_request":        rec.ActualRequest,
		"actual_response":       rec.ActualResponse,
		"models_summary":        rec.ModelsSummary,
		"verified_by":           rec.VerifiedBy,
		"verified_secret_sha16": rec.KeyID,
		"conversation_id":       rec.ConversationID,
		"origin":                rec.Origin,
		"verifier_key":          rec.VerifierKey,
		"qualification":         rec.Qualification,
		"qualification_reason":  rec.QualificationReason,
		"qualification_detail":  rec.QualificationDetail,
		"spend_capacity_usd":    rec.SpendCapacityUSD,
		"spend_capacity_known":  rec.SpendCapacityKnown,
		"spend_evidence":        rec.SpendEvidence,
		"model_callable":        rec.ModelCallable,
		"model_evidence":        rec.ModelEvidence,
		"validation_levels":     rec.ValidationLevels,
	})
	reasonSummary := firstNonEmptyLootStr(
		strings.Trim(strings.Join([]string{rec.BillingTier, rec.ActualConcurrency, rec.ModelsSummary}, " · "), " ·"),
		rec.ActualRequest,
		firstNonEmptyLootStr(rec.VerifiedBy, "agent")+" verified",
	)
	runVerifierKey := firstNonEmptyLootStr(rec.VerifierKey, "agent:"+firstNonEmptyLootStr(rec.Provider, "loot"))
	var snapArg *string
	if strings.TrimSpace(rec.EvidenceSnapshotID) != "" {
		v := strings.TrimSpace(rec.EvidenceSnapshotID)
		snapArg = &v
	}
	var (
		run     VerificationRun
		rawMeta []byte
	)
	if err := tx.QueryRow(`
INSERT INTO verification_runs(
    finding_id, task_id, verifier_key, gate_stage, verdict, liveness, value_tier,
    provider, reason, request_summary, response_status, response_excerpt,
    evidence_snapshot_id, duration_ms, metadata
) VALUES ($1,$2,$3,2,$4,$5,$6,$7,$8,$9,$10,$11,$12,0,$13::jsonb)
RETURNING id, finding_id, task_id, verifier_key, gate_stage, verdict, liveness, value_tier,
          provider, reason, request_summary, response_status, response_excerpt,
          evidence_snapshot_id, duration_ms, metadata, created_at`,
		findingID, tidPtr, runVerifierKey,
		verdictForLootLiveness(rec.Liveness), rec.Liveness, rec.ValueTier,
		rec.Provider, truncateStr(reasonSummary, 220), rec.ActualRequest,
		respStatus, rec.ActualResponse, snapArg, string(runMeta),
	).Scan(
		&run.ID, &run.FindingID, &run.TaskID, &run.VerifierKey, &run.GateStage, &run.Verdict,
		&run.Liveness, &run.ValueTier, &run.Provider, &run.Reason, &run.RequestSummary,
		&run.ResponseStatus, &run.ResponseExcerpt, &run.EvidenceSnapshotID, &run.DurationMS,
		&rawMeta, &run.CreatedAt,
	); err != nil {
		return nil, nil, err
	}
	if len(rawMeta) > 0 {
		_ = json.Unmarshal(rawMeta, &run.Metadata)
	}

	if anyUsable || nextVerStatus != curVerStatus {
		if _, err := recordVerificationTx(tx, findingID, verificationRecord{Source: "verifier", Claim: nextFunnelVerdict, Status: nextVerStatus, Reference: run.ID}); err != nil {
			return nil, nil, err
		}
	}
	if err := tx.Commit(); err != nil {
		return nil, nil, err
	}
	d.InvalidateLootFunnelCache()
	updated, err := d.GetFinding(findingID)
	if err != nil {
		return nil, &run, err
	}
	return updated, &run, nil
}
