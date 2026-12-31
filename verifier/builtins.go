package verifier

import (
	"bufio"
	"bytes"
	"context"
	"encoding/json"
	"fmt"
	"net"
	"net/http"
	"net/url"
	"strconv"
	"strings"
	"time"
)

// BuiltinVerifiers enumerates all native Go Stage-2 verifiers.
var BuiltinVerifiers = []BuiltinMeta{
	{Key: "openai_key", Name: "OpenAI API Key (Models + Quota)", Category: "ai-llm", TimeoutMS: 10000, Description: "Verifies OpenAI sk-/sk-proj- keys via /v1/models and 1-token chat completion probe to distinguish live vs exhausted quota vs revoked."},
	{Key: "anthropic_key", Name: "Anthropic Claude API Key", Category: "ai-llm", TimeoutMS: 10000, Description: "Verifies sk-ant- keys via /v1/models and 1-token /v1/messages probe, distinguishing live credit vs exhausted vs revoked."},
	{Key: "gemini_key", Name: "Google AI Studio / Gemini API Key", Category: "ai-llm", TimeoutMS: 10000, Description: "Verifies AIza Gemini keys via /v1beta/models + 1-token generateContent quota probe to distinguish live vs 429 quota-locked vs dead."},
	{Key: "vertex_ai_key", Name: "Google Vertex AI API Key (Express / Standard)", Category: "ai-llm", TimeoutMS: 10000, Description: "Verifies AQ. Vertex Express / API keys via aiplatform.googleapis.com model access and 1-token generateContent probe."},
	{Key: "bedrock_api_key", Name: "AWS Bedrock API Key (Bearer)", Category: "ai-llm", TimeoutMS: 10000, Description: "Verifies ABSK / bedrock-api-key- Bedrock bearer keys via bedrock foundation-models and bedrock-runtime converse probe."},
	{Key: "azure_openai_key", Name: "Azure OpenAI API Key", Category: "ai-llm", TimeoutMS: 10000, Description: "Verifies Azure OpenAI keys paired with *.openai.azure.com or cognitiveservices endpoints via /openai/models."},
	{Key: "openrouter_key", Name: "OpenRouter Key (Exact Credits & Limit)", Category: "ai-llm", TimeoutMS: 10000, Description: "Verifies sk-or-v1- keys via /api/v1/auth/key to extract remaining credit, usage, and tier."},
	{Key: "deepseek_key", Name: "DeepSeek API Key (Exact Balance)", Category: "ai-llm", TimeoutMS: 10000, Description: "Verifies DeepSeek keys via /user/balance to extract total_balance, granted_balance, and topped_up_balance."},
	{Key: "groq_key", Name: "Groq API Key", Category: "ai-llm", TimeoutMS: 10000, Description: "Verifies gsk_ Groq keys via api.groq.com/openai/v1/models."},
	{Key: "xai_key", Name: "xAI (Grok) API Key", Category: "ai-llm", TimeoutMS: 10000, Description: "Verifies xai- keys via api.x.ai/v1/models."},
	{Key: "huggingface_token", Name: "HuggingFace Access Token", Category: "ai-llm", TimeoutMS: 10000, Description: "Verifies hf_ tokens via huggingface.co/api/whoami-v2."},
	{Key: "dashscope_key", Name: "Alibaba DashScope (Qwen) Key", Category: "ai-llm", TimeoutMS: 10000, Description: "Verifies DashScope keys via dashscope.aliyuncs.com/compatible-mode/v1/models."},
	{Key: "mistral_key", Name: "Mistral API Key", Category: "ai-llm", TimeoutMS: 10000, Description: "Verifies Mistral official keys via api.mistral.ai/v1/models."},
	{Key: "cohere_key", Name: "Cohere API Key", Category: "ai-llm", TimeoutMS: 10000, Description: "Verifies Cohere official keys via api.cohere.com/v1/models."},
	{Key: "together_key", Name: "Together AI API Key", Category: "ai-llm", TimeoutMS: 10000, Description: "Verifies Together AI official keys via api.together.xyz/v1/models."},
	{Key: "perplexity_key", Name: "Perplexity API Key", Category: "ai-llm", TimeoutMS: 10000, Description: "Verifies pplx- keys via api.perplexity.ai/v1/models and a 1-token chat completion probe."},
	{Key: "fireworks_key", Name: "Fireworks AI API Key", Category: "ai-llm", TimeoutMS: 10000, Description: "Verifies Fireworks keys via api.fireworks.ai/inference/v1/models."},
	{Key: "deepinfra_key", Name: "DeepInfra API Key", Category: "ai-llm", TimeoutMS: 10000, Description: "Verifies DeepInfra keys via api.deepinfra.com/v1/openai/models."},
	{Key: "cerebras_key", Name: "Cerebras API Key", Category: "ai-llm", TimeoutMS: 10000, Description: "Verifies csk- Cerebras keys via api.cerebras.ai/v1/models."},
	{Key: "sambanova_key", Name: "SambaNova API Key", Category: "ai-llm", TimeoutMS: 10000, Description: "Verifies SambaNova keys via api.sambanova.ai/v1/models and a 1-token chat completion probe."},
	{Key: "moonshot_key", Name: "Moonshot / Kimi API Key", Category: "ai-llm", TimeoutMS: 10000, Description: "Verifies Moonshot keys via api.moonshot.cn/v1/models."},
	{Key: "zhipu_key", Name: "Zhipu AI / BigModel API Key", Category: "ai-llm", TimeoutMS: 10000, Description: "Verifies Zhipu keys via open.bigmodel.cn/api/paas/v4/models."},
	{Key: "siliconflow_key", Name: "SiliconFlow API Key", Category: "ai-llm", TimeoutMS: 10000, Description: "Verifies SiliconFlow keys via api.siliconflow.cn/v1/models."},
	{Key: "volcengine_key", Name: "Volcengine Ark (Doubao) API Key", Category: "ai-llm", TimeoutMS: 10000, Description: "Verifies Volcengine Ark keys via ark.cn-beijing.volces.com/api/v3/models."},
	{Key: "qianfan_key", Name: "Baidu Qianfan API Key", Category: "ai-llm", TimeoutMS: 10000, Description: "Verifies bce-v3/ALTAK- Qianfan keys via qianfan.baidubce.com/v2/models."},
	{Key: "minimax_key", Name: "MiniMax API Key", Category: "ai-llm", TimeoutMS: 10000, Description: "Verifies MiniMax keys via api.minimax.chat/v1/models and a 1-token chat completion probe."},
	{Key: "nvidia_key", Name: "NVIDIA NIM API Key", Category: "ai-llm", TimeoutMS: 10000, Description: "Verifies nvapi- NVIDIA NIM keys via integrate.api.nvidia.com/v1/models and a 1-token chat completion probe."},
	{Key: "replicate_token", Name: "Replicate API Token", Category: "ai-llm", TimeoutMS: 10000, Description: "Verifies r8_ Replicate tokens via api.replicate.com/v1/account."},
	{Key: "tavily_key", Name: "Tavily API Key", Category: "ai-llm", TimeoutMS: 10000, Description: "Verifies tvly- Tavily keys via api.tavily.com/usage."},
	{Key: "pinecone_key", Name: "Pinecone API Key", Category: "ai-llm", TimeoutMS: 10000, Description: "Verifies pcsk_ Pinecone keys via api.pinecone.io/indexes."},
	{Key: "github_pat", Name: "GitHub PAT / OAuth Token (Identity & Scopes)", Category: "cloud-iam", TimeoutMS: 10000, Description: "Verifies ghp_/github_pat_/gho_ tokens via api.github.com/user, extracting login and X-OAuth-Scopes."},
	{Key: "gitlab_pat", Name: "GitLab Personal Access Token", Category: "cloud-iam", TimeoutMS: 10000, Description: "Verifies glpat- tokens via /api/v4/user."},
	{Key: "stripe_key", Name: "Stripe Secret / Restricted Live Key", Category: "cloud-iam", TimeoutMS: 10000, Description: "Verifies sk_live_/rk_live_ keys via api.stripe.com/v1/account."},
	{Key: "aws_sts_identity", Name: "AWS AccessKeyId / STS + Bedrock Probe", Category: "cloud-iam", TimeoutMS: 10000, Description: "Verifies AKIA/ASIA AWS keys via SigV4 sts:GetCallerIdentity and probes AWS Bedrock model access."},
	{Key: "gcp_service_account", Name: "GCP Service Account + Vertex AI Probe", Category: "cloud-iam", TimeoutMS: 10000, Description: "Signs RS256 JWT assertion at oauth2.googleapis.com/token and probes Vertex AI endpoints."},
	{Key: "google_oauth_token", Name: "Google OAuth authorized_user + Vertex Probe", Category: "cloud-iam", TimeoutMS: 10000, Description: "Refreshes leaked Google OAuth authorized_user bundles via oauth2.googleapis.com/token and checks Vertex AI access."},
	{Key: "google_access_token", Name: "Google OAuth Access / Refresh Token", Category: "cloud-iam", TimeoutMS: 10000, Description: "Verifies ya29. Google OAuth access tokens via oauth2.googleapis.com/tokeninfo and 1// refresh tokens via the OAuth token endpoint."},
	{Key: "cloudflare_token", Name: "Cloudflare API Token", Category: "cloud-iam", TimeoutMS: 10000, Description: "Verifies Cloudflare API tokens via /client/v4/user/tokens/verify."},
	{Key: "digitalocean_token", Name: "DigitalOcean API Token", Category: "cloud-iam", TimeoutMS: 10000, Description: "Verifies DigitalOcean tokens via api.digitalocean.com/v2/account."},
	{Key: "alibaba_cloud_key", Name: "Alibaba Cloud AccessKey", Category: "cloud-iam", TimeoutMS: 10000, Description: "Verifies LTAI AccessKey IDs via Alibaba Cloud RAM/STS GetCallerIdentity."},
	{Key: "sendgrid_key", Name: "SendGrid API Key", Category: "cloud-iam", TimeoutMS: 10000, Description: "Verifies SG. SendGrid keys via api.sendgrid.com/v3/scopes."},
	{Key: "sentry_token", Name: "Sentry Auth Token", Category: "cloud-iam", TimeoutMS: 10000, Description: "Verifies sntryu_/sntrys_ Sentry tokens via sentry.io/api/0/."},
	{Key: "npm_token", Name: "npm Access Token", Category: "cloud-iam", TimeoutMS: 10000, Description: "Verifies npm_ tokens via registry.npmjs.org/-/whoami."},
	{Key: "redis_unauth", Name: "Redis Unauthenticated TCP Probe", Category: "data-infra", TimeoutMS: 5000, Description: "Pure Go TCP probe sending INFO server to verify unauthenticated Redis exposure."},
	{Key: "elasticsearch_unauth", Name: "Elasticsearch Unauthenticated Cluster Probe", Category: "data-infra", TimeoutMS: 8000, Description: "Verifies unauthenticated Elasticsearch HTTP API, extracting cluster name and version."},
}

// SelectBuiltinVerifier selects the best matching native Go builtin key for cand.
// Gateway and agent-platform tokens are intentionally excluded here and handled
// by YAML gateway packs so a self-hosted LiteLLM/New-API key is never verified
// against an official vendor endpoint.
func SelectBuiltinVerifier(cand CandidateContext, enabled map[string]bool) string {
	isOn := func(key string) bool {
		if len(enabled) == 0 {
			return true
		}
		v, exists := enabled[key]
		return !exists || v
	}
	cls := ClassifySecret(cand.Secret, cand.SecretKind, cand.BaseURL, cand.RawText)
	provider := cls.Provider
	if provider == "" {
		provider = strings.ToLower(strings.TrimSpace(cand.Provider))
	}
	origin := cls.Origin
	if origin == "" {
		origin = strings.TrimSpace(cand.Origin)
	}
	kind := cls.Kind
	if kind == "" {
		kind = strings.ToLower(strings.TrimSpace(cand.SecretKind))
	}

	chosen := ""
	if origin != KeyOriginGateway && origin != KeyOriginAgentPlatform {
		// Structured cloud credentials are selected by their extraction kind so
		// GCP SA/OAuth and AWS identity checks always map to their native probes.
		switch kind {
		case "gcp_service_account":
			chosen = "gcp_service_account"
		case "google_oauth":
			chosen = "google_oauth_token"
		case "google_access_token", "google_refresh_token":
			chosen = "google_access_token"
		case "google_client_secret":
			chosen = "" // GOCSPX- secrets are OAuth client secrets, not bearer tokens
		case "aws_access_key":
			chosen = "aws_sts_identity"
		case "aws_bedrock_api_key":
			chosen = "bedrock_api_key"
		case "alibaba_access_key":
			chosen = "alibaba_cloud_key"
		case "cloudflare_token":
			chosen = "cloudflare_token"
		case "digitalocean_token":
			chosen = "digitalocean_token"
		case "sendgrid_key":
			chosen = "sendgrid_key"
		case "sentry_token":
			chosen = "sentry_token"
		case "npm_token":
			chosen = "npm_token"
		case "github_pat":
			chosen = "github_pat"
		case "gitlab_pat":
			chosen = "gitlab_pat"
		case "stripe_key":
			chosen = "stripe_key"
		case "slack_token":
			chosen = "slack_token" // no builtin; YAML pack
		}
		if chosen == "" {
			switch provider {
			case "openai":
				chosen = "openai_key"
			case "claude", "anthropic":
				chosen = "anthropic_key"
			case "aistudio":
				chosen = "gemini_key"
			case "vertex_ai":
				chosen = "vertex_ai_key"
			case "aws_bedrock":
				switch {
				case kind == "aws_access_key" || strings.HasPrefix(strings.TrimSpace(cand.Secret), "AKIA") || strings.HasPrefix(strings.TrimSpace(cand.Secret), "ASIA"):
					chosen = "aws_sts_identity"
				case kind == "aws_secret_access_key" || kind == "aws_session_token":
					chosen = ""
				case strings.HasPrefix(strings.TrimSpace(cand.Secret), "ABSK") || strings.HasPrefix(strings.TrimSpace(cand.Secret), "bedrock-api-key-"):
					chosen = "bedrock_api_key"
				default:
					chosen = "bedrock_api_key"
				}
			case "azure_openai":
				chosen = "azure_openai_key"
			case "openrouter":
				chosen = "openrouter_key"
			case "deepseek":
				chosen = "deepseek_key"
			case "groq":
				chosen = "groq_key"
			case "xai":
				chosen = "xai_key"
			case "huggingface":
				chosen = "huggingface_token"
			case "dashscope":
				chosen = "dashscope_key"
			case "mistral":
				chosen = "mistral_key"
			case "cohere":
				chosen = "cohere_key"
			case "together":
				chosen = "together_key"
			case "perplexity":
				chosen = "perplexity_key"
			case "fireworks":
				chosen = "fireworks_key"
			case "deepinfra":
				chosen = "deepinfra_key"
			case "cerebras":
				chosen = "cerebras_key"
			case "sambanova":
				chosen = "sambanova_key"
			case "moonshot":
				chosen = "moonshot_key"
			case "zhipu":
				chosen = "zhipu_key"
			case "siliconflow":
				chosen = "siliconflow_key"
			case "volcengine":
				chosen = "volcengine_key"
			case "qianfan":
				chosen = "qianfan_key"
			case "minimax":
				chosen = "minimax_key"
			case "nvidia":
				chosen = "nvidia_key"
			case "replicate":
				chosen = "replicate_token"
			case "tavily":
				chosen = "tavily_key"
			case "pinecone":
				chosen = "pinecone_key"
			case "github":
				chosen = "github_pat"
			case "gitlab":
				chosen = "gitlab_pat"
			case "stripe":
				chosen = "stripe_key"
			case "cloudflare":
				chosen = "cloudflare_token"
			case "digitalocean":
				chosen = "digitalocean_token"
			case "alibaba_cloud":
				chosen = "alibaba_cloud_key"
			case "aws_iam":
				if kind == "aws_secret_access_key" || kind == "aws_session_token" {
					chosen = ""
				} else {
					chosen = "aws_sts_identity"
				}
			case "gcp_iam":
				chosen = "gcp_service_account"
			case "google_oauth":
				if kind != "google_client_secret" {
					chosen = "google_oauth_token"
				}
			}
		}
		// Data-infra endpoint probes have no secret and are matched by context.
		if chosen == "" && strings.TrimSpace(cand.Secret) == "" {
			hay := strings.ToLower(cand.RawText)
			if (strings.Contains(hay, "redis") || cand.TargetPort == 6379) && cand.TargetHost != "" {
				chosen = "redis_unauth"
			} else if (strings.Contains(hay, "elasticsearch") || strings.Contains(hay, "9200") || cand.TargetPort == 9200) && cand.BaseURL != "" {
				chosen = "elasticsearch_unauth"
			}
		}
	}
	if chosen != "" && isOn(chosen) {
		return chosen
	}
	return ""
}

// RunBuiltinVerifier executes a native Go Stage-2 probe.
func RunBuiltinVerifier(ctx context.Context, key string, cand CandidateContext, clientFn HTTPClientProvider, allowLoopback, proxyIsolationActive bool) Outcome {
	switch key {
	case "openai_key":
		return verifyOpenAIKey(ctx, cand, clientFn, allowLoopback)
	case "anthropic_key":
		return verifyAnthropicKey(ctx, cand, clientFn, allowLoopback)
	case "openrouter_key":
		return verifyOpenRouterKey(ctx, cand, clientFn, allowLoopback)
	case "deepseek_key":
		return verifyDeepSeekKey(ctx, cand, clientFn, allowLoopback)
	case "groq_key":
		return verifyGroqKey(ctx, cand, clientFn, allowLoopback)
	case "xai_key":
		return verifyXAIKey(ctx, cand, clientFn, allowLoopback)
	case "huggingface_token":
		return verifyHuggingFaceToken(ctx, cand, clientFn, allowLoopback)
	case "dashscope_key":
		return verifyDashScopeKey(ctx, cand, clientFn, allowLoopback)
	case "mistral_key":
		return verifyMistralKey(ctx, cand, clientFn, allowLoopback)
	case "cohere_key":
		return verifyCohereKey(ctx, cand, clientFn, allowLoopback)
	case "together_key":
		return verifyTogetherKey(ctx, cand, clientFn, allowLoopback)
	case "azure_openai_key":
		return verifyAzureOpenAIKey(ctx, cand, clientFn, allowLoopback)
	case "gemini_key":
		return verifyGeminiKey(ctx, cand, clientFn, allowLoopback)
	case "vertex_ai_key":
		return verifyVertexAIKey(ctx, cand, clientFn, allowLoopback)
	case "bedrock_api_key":
		return verifyBedrockAPIKey(ctx, cand, clientFn, allowLoopback)
	case "perplexity_key":
		return verifyPerplexityKey(ctx, cand, clientFn, allowLoopback)
	case "fireworks_key":
		return verifyFireworksKey(ctx, cand, clientFn, allowLoopback)
	case "deepinfra_key":
		return verifyDeepInfraKey(ctx, cand, clientFn, allowLoopback)
	case "cerebras_key":
		return verifyCerebrasKey(ctx, cand, clientFn, allowLoopback)
	case "sambanova_key":
		return verifySambaNovaKey(ctx, cand, clientFn, allowLoopback)
	case "moonshot_key":
		return verifyMoonshotKey(ctx, cand, clientFn, allowLoopback)
	case "zhipu_key":
		return verifyZhipuKey(ctx, cand, clientFn, allowLoopback)
	case "siliconflow_key":
		return verifySiliconFlowKey(ctx, cand, clientFn, allowLoopback)
	case "volcengine_key":
		return verifyVolcengineKey(ctx, cand, clientFn, allowLoopback)
	case "qianfan_key":
		return verifyQianfanKey(ctx, cand, clientFn, allowLoopback)
	case "minimax_key":
		return verifyMiniMaxKey(ctx, cand, clientFn, allowLoopback)
	case "nvidia_key":
		return verifyNVIDIAKey(ctx, cand, clientFn, allowLoopback)
	case "replicate_token":
		return verifyReplicateToken(ctx, cand, clientFn, allowLoopback)
	case "tavily_key":
		return verifyTavilyKey(ctx, cand, clientFn, allowLoopback)
	case "pinecone_key":
		return verifyPineconeKey(ctx, cand, clientFn, allowLoopback)
	case "github_pat":
		return verifyGitHubPAT(ctx, cand, clientFn, allowLoopback)
	case "gitlab_pat":
		return verifyGitLabPAT(ctx, cand, clientFn, allowLoopback)
	case "stripe_key":
		return verifyStripeKey(ctx, cand, clientFn, allowLoopback)
	case "google_access_token":
		return verifyGoogleAccessToken(ctx, cand, clientFn, allowLoopback)
	case "cloudflare_token":
		return verifyCloudflareToken(ctx, cand, clientFn, allowLoopback)
	case "digitalocean_token":
		return verifyDigitalOceanToken(ctx, cand, clientFn, allowLoopback)
	case "alibaba_cloud_key":
		return verifyAlibabaCloudKey(ctx, cand, clientFn, allowLoopback)
	case "sendgrid_key":
		return verifySendGridKey(ctx, cand, clientFn, allowLoopback)
	case "sentry_token":
		return verifySentryToken(ctx, cand, clientFn, allowLoopback)
	case "npm_token":
		return verifyNPMToken(ctx, cand, clientFn, allowLoopback)
	case "aws_sts_identity", "aws_aksk":
		return verifyAWSSTSIdentity(ctx, cand, clientFn, allowLoopback)
	case "gcp_service_account":
		return verifyGCPServiceAccount(ctx, cand, clientFn, allowLoopback)
	case "google_oauth_token":
		return verifyGoogleOAuthToken(ctx, cand, clientFn, allowLoopback)
	case "redis_unauth":
		return verifyRedisUnauth(ctx, cand, allowLoopback, proxyIsolationActive)
	case "elasticsearch_unauth":
		return verifyElasticsearchUnauth(ctx, cand, clientFn, allowLoopback)
	default:
		return Outcome{Matched: false}
	}
}

func selectEndpointBase(candBase, mustContain, fallback string) string {
	b := strings.TrimRight(strings.TrimSpace(candBase), "/")
	low := strings.ToLower(b)
	if b != "" && (strings.Contains(low, mustContain) || strings.Contains(low, "127.0.0.1") || strings.Contains(low, "localhost")) {
		return b
	}
	return fallback
}

func makeBuiltinOutcome(started time.Time, key, cat, provider string, lv Liveness, tier, summary, reqSum string, status int, excerpt string, proof *ProofCapture, meta map[string]any) Outcome {
	verdict := outcomeVerdict(lv)
	if verdict != VerdictConfirmed {
		proof = nil
	}
	return Outcome{
		Matched:         true,
		VerifierKey:     key,
		Category:        cat,
		GateStage:       2,
		Verdict:         verdict,
		Liveness:        lv,
		ValueTier:       tier,
		Provider:        provider,
		Summary:         summary,
		RequestSummary:  reqSum,
		ResponseStatus:  status,
		ResponseExcerpt: excerpt,
		DurationMS:      time.Since(started).Milliseconds(),
		Metadata:        meta,
		Proof:           proof,
	}
}

func verifyOpenAIKey(ctx context.Context, cand CandidateContext, clientFn HTTPClientProvider, allowLoopback bool) Outcome {
	started := time.Now()
	if strings.TrimSpace(cand.Secret) == "" {
		return Outcome{}
	}
	base := selectEndpointBase(cand.BaseURL, "openai", "https://api.openai.com")
	hdrs := map[string]string{"Authorization": "Bearer " + cand.Secret}
	reqURL := base + "/v1/models"
	reqSum := "GET " + reqURL

	st, body, _, proof, err := executeHTTPProbe(ctx, clientFn, http.MethodGet, reqURL, hdrs, nil, "", 10000, allowLoopback)
	if err != nil {
		return makeBuiltinOutcome(started, "openai_key", "ai-llm", "openai", LivenessUnreachable, "P2", "OpenAI endpoint unreachable: "+err.Error(), reqSum, 0, redactSecretsInText(err.Error(), cand.Secret), nil, nil)
	}
	excerpt := redactSecretsInText(truncateExcerpt(body, 400), cand.Secret)
	if st == 401 || st == 403 {
		return makeBuiltinOutcome(started, "openai_key", "ai-llm", "openai", LivenessRevoked, "P3", fmt.Sprintf("OpenAI API key invalid or revoked (HTTP %d)", st), reqSum, st, excerpt, nil, nil)
	}

	var parsed struct {
		Data []struct {
			ID string `json:"id"`
		} `json:"data"`
	}
	_ = json.Unmarshal([]byte(body), &parsed)
	hasFlagship := false
	probeModel := "gpt-4o-mini"
	for _, m := range parsed.Data {
		if strings.HasPrefix(m.ID, "gpt-4") || strings.HasPrefix(m.ID, "gpt-5") || strings.HasPrefix(m.ID, "o1") || strings.HasPrefix(m.ID, "o3") {
			hasFlagship = true
		}
		if m.ID == "gpt-4o-mini" {
			probeModel = m.ID
		}
	}

	chatURL := base + "/v1/chat/completions"
	chatReq, _ := json.Marshal(map[string]any{
		"model":      probeModel,
		"max_tokens": 1,
		"messages":   []map[string]string{{"role": "user", "content": "hi"}},
	})
	cst, cbody, _, cproof, cerr := executeHTTPProbe(ctx, clientFn, http.MethodPost, chatURL, hdrs, chatReq, "application/json", 10000, allowLoopback)
	if cerr == nil {
		cexcerpt := redactSecretsInText(truncateExcerpt(cbody, 400), cand.Secret)
		if cproof != nil {
			proof = cproof
		}
		low := strings.ToLower(cbody)
		if cst == 200 {
			tier := "P1"
			qnote := fmt.Sprintf("%d models", len(parsed.Data))
			if hasFlagship {
				tier = "P0"
				qnote += " · flagship"
			}
			return makeBuiltinOutcome(started, "openai_key", "ai-llm", "openai", LivenessLive, tier, fmt.Sprintf("Live OpenAI key (%d models accessible, flagship=%v)", len(parsed.Data), hasFlagship), "POST "+chatURL, cst, cexcerpt, proof, map[string]any{"model_count": len(parsed.Data), "flagship": hasFlagship, "quota_note": qnote, "model_callable": true, "model_evidence": "openai chat completions 200"})
		}
		if cst == 429 && (strings.Contains(low, "insufficient_quota") || strings.Contains(low, "exceeded your current quota") || strings.Contains(low, "billing")) {
			return makeBuiltinOutcome(started, "openai_key", "ai-llm", "openai", LivenessExhausted, "P3", "OpenAI API key quota exhausted", "POST "+chatURL, cst, cexcerpt, nil, map[string]any{"quota_note": "quota exhausted"})
		}
		if cst == 402 || strings.Contains(low, "quota") {
			return makeBuiltinOutcome(started, "openai_key", "ai-llm", "openai", LivenessExhausted, "P3", "OpenAI API key billing quota depleted", "POST "+chatURL, cst, cexcerpt, nil, map[string]any{"quota_note": "billing depleted", "billing_tier": "Billing depleted (HTTP 402)"})
		}
	}
	if st == 200 {
		return makeBuiltinOutcome(started, "openai_key", "ai-llm", "openai", LivenessLimited, "P1", fmt.Sprintf("OpenAI /v1/models succeeded (%d models)", len(parsed.Data)), reqSum, st, excerpt, proof, map[string]any{"model_count": len(parsed.Data), "quota_note": fmt.Sprintf("%d models · limited", len(parsed.Data))})
	}
	return makeBuiltinOutcome(started, "openai_key", "ai-llm", "openai", LivenessUnverified, "P2", fmt.Sprintf("Unexpected OpenAI status HTTP %d", st), reqSum, st, excerpt, nil, nil)
}

func verifyAnthropicKey(ctx context.Context, cand CandidateContext, clientFn HTTPClientProvider, allowLoopback bool) Outcome {
	started := time.Now()
	if strings.TrimSpace(cand.Secret) == "" {
		return Outcome{}
	}
	base := selectEndpointBase(cand.BaseURL, "anthropic", "https://api.anthropic.com")
	hdrs := map[string]string{
		"x-api-key":         cand.Secret,
		"anthropic-version": "2023-06-01",
	}
	msgURL := base + "/v1/messages"
	payload, _ := json.Marshal(map[string]any{
		"model":      "claude-3-5-haiku-latest",
		"max_tokens": 1,
		"messages":   []map[string]string{{"role": "user", "content": "hi"}},
	})
	st, body, _, proof, err := executeHTTPProbe(ctx, clientFn, http.MethodPost, msgURL, hdrs, payload, "application/json", 10000, allowLoopback)
	if err != nil {
		return makeBuiltinOutcome(started, "anthropic_key", "ai-llm", "anthropic", LivenessUnreachable, "P2", "Anthropic endpoint unreachable: "+err.Error(), "POST "+msgURL, 0, redactSecretsInText(err.Error(), cand.Secret), nil, nil)
	}
	excerpt := redactSecretsInText(truncateExcerpt(body, 400), cand.Secret)
	low := strings.ToLower(body)
	switch {
	case st == 200:
		return makeBuiltinOutcome(started, "anthropic_key", "ai-llm", "anthropic", LivenessLive, "P0", "Live Anthropic Claude key confirmed via /v1/messages", "POST "+msgURL, st, excerpt, proof, map[string]any{"quota_note": "messages live", "model_callable": true, "model_evidence": "anthropic messages 200"})
	case st == 401 || st == 403:
		return makeBuiltinOutcome(started, "anthropic_key", "ai-llm", "anthropic", LivenessRevoked, "P3", fmt.Sprintf("Anthropic API key invalid/revoked (HTTP %d)", st), "POST "+msgURL, st, excerpt, nil, nil)
	case st == 400 && (strings.Contains(low, "credit balance is too low") || strings.Contains(low, "billing")):
		return makeBuiltinOutcome(started, "anthropic_key", "ai-llm", "anthropic", LivenessExhausted, "P3", "Anthropic API key credit balance depleted", "POST "+msgURL, st, excerpt, nil, map[string]any{"quota_note": "credit depleted"})
	case st == 429:
		return makeBuiltinOutcome(started, "anthropic_key", "ai-llm", "anthropic", LivenessLimited, "P1", "Live Anthropic API key (rate limited HTTP 429)", "POST "+msgURL, st, excerpt, proof, map[string]any{"quota_note": "429 rate-limited"})
	default:
		return makeBuiltinOutcome(started, "anthropic_key", "ai-llm", "anthropic", LivenessUnverified, "P2", fmt.Sprintf("Unexpected Anthropic status HTTP %d", st), "POST "+msgURL, st, excerpt, nil, nil)
	}
}

func verifyOpenRouterKey(ctx context.Context, cand CandidateContext, clientFn HTTPClientProvider, allowLoopback bool) Outcome {
	started := time.Now()
	if strings.TrimSpace(cand.Secret) == "" {
		return Outcome{}
	}
	base := selectEndpointBase(cand.BaseURL, "openrouter", "https://openrouter.ai")
	u := base + "/api/v1/auth/key"
	hdrs := map[string]string{"Authorization": "Bearer " + cand.Secret}
	st, body, _, proof, err := executeHTTPProbe(ctx, clientFn, http.MethodGet, u, hdrs, nil, "", 10000, allowLoopback)
	if err != nil {
		return makeBuiltinOutcome(started, "openrouter_key", "ai-llm", "openrouter", LivenessUnreachable, "P2", "OpenRouter unreachable: "+err.Error(), "GET "+u, 0, redactSecretsInText(err.Error(), cand.Secret), nil, nil)
	}
	excerpt := redactSecretsInText(truncateExcerpt(body, 400), cand.Secret)
	if st == 401 || st == 403 {
		return makeBuiltinOutcome(started, "openrouter_key", "ai-llm", "openrouter", LivenessRevoked, "P3", fmt.Sprintf("OpenRouter key invalid/revoked (HTTP %d)", st), "GET "+u, st, excerpt, nil, nil)
	}
	if st == 200 {
		var resp struct {
			Data struct {
				Limit          *float64 `json:"limit"`
				Usage          float64  `json:"usage"`
				LimitRemaining *float64 `json:"limit_remaining"`
				IsFreeTier     bool     `json:"is_free_tier"`
				Label          string   `json:"label"`
			} `json:"data"`
		}
		if json.Unmarshal([]byte(body), &resp) == nil {
			rem := resp.Data.LimitRemaining
			if rem == nil && resp.Data.Limit != nil {
				v := *resp.Data.Limit - resp.Data.Usage
				if v < 0 {
					v = 0
				}
				rem = &v
			}
			if rem != nil && *rem <= 0.001 && !resp.Data.IsFreeTier {
				return makeBuiltinOutcome(started, "openrouter_key", "ai-llm", "openrouter", LivenessExhausted, "P3", fmt.Sprintf("OpenRouter key exhausted (remaining=$%.2f)", *rem), "GET "+u, st, excerpt, nil, map[string]any{"usage": resp.Data.Usage, "quota_note": "$0.00 remaining", "billing_tier": "Exhausted prepaid credits"})
			}
			tier := "P1"
			qnote := fmt.Sprintf("usage=$%.2f", resp.Data.Usage)
			if rem != nil {
				qnote = fmt.Sprintf("$%.2f left", *rem)
			} else if resp.Data.IsFreeTier {
				qnote = "free tier"
			}
			if (rem != nil && *rem >= 20) || (rem == nil && !resp.Data.IsFreeTier) {
				tier = "P0"
			} else if resp.Data.IsFreeTier {
				tier = "P2"
			}
			billing := "Pay-as-you-go"
			if resp.Data.IsFreeTier {
				billing = "Free Tier"
			}
			meta := map[string]any{"usage": resp.Data.Usage, "free_tier": resp.Data.IsFreeTier, "quota_note": qnote, "billing_tier": billing}
			if rem != nil {
				meta["spend_capacity_usd"] = *rem
				meta["spend_capacity_known"] = true
				meta["spend_evidence"] = fmt.Sprintf("$%.2f remaining", *rem)
			}
			chatReq, _ := json.Marshal(map[string]any{
				"model":      "openai/gpt-4o-mini",
				"max_tokens": 1,
				"messages":   []map[string]string{{"role": "user", "content": "hi"}},
			})
			chatURL := base + "/api/v1/chat/completions"
			cst, cbody, _, cproof, cerr := executeHTTPProbe(ctx, clientFn, http.MethodPost, chatURL, hdrs, chatReq, "application/json", 10000, allowLoopback)
			if cerr == nil && cst == 200 {
				if cproof != nil {
					proof = cproof
				}
				meta["model_callable"] = true
				meta["model_evidence"] = "openrouter chat completions 200"
				return makeBuiltinOutcome(started, "openrouter_key", "ai-llm", "openrouter", LivenessLive, tier, fmt.Sprintf("Live OpenRouter key (label=%q, usage=$%.2f)", resp.Data.Label, resp.Data.Usage), "POST "+chatURL, cst, redactSecretsInText(truncateExcerpt(cbody, 400), cand.Secret), proof, meta)
			}
			if cerr == nil && (cst == 402 || strings.Contains(strings.ToLower(cbody), "insufficient") || strings.Contains(strings.ToLower(cbody), "credit")) {
				meta["spend_capacity_usd"] = 0.0
				meta["spend_capacity_known"] = true
				return makeBuiltinOutcome(started, "openrouter_key", "ai-llm", "openrouter", LivenessExhausted, "P3", "OpenRouter key has no usable credit for chat", "POST "+chatURL, cst, redactSecretsInText(truncateExcerpt(cbody, 400), cand.Secret), nil, meta)
			}
			return makeBuiltinOutcome(started, "openrouter_key", "ai-llm", "openrouter", LivenessLive, tier, fmt.Sprintf("Live OpenRouter key (label=%q, usage=$%.2f, model probe HTTP %d)", resp.Data.Label, resp.Data.Usage, cst), "GET "+u, st, excerpt, proof, meta)
		}
	}
	return makeBuiltinOutcome(started, "openrouter_key", "ai-llm", "openrouter", LivenessUnverified, "P2", fmt.Sprintf("Unexpected OpenRouter status HTTP %d", st), "GET "+u, st, excerpt, nil, nil)
}

func verifyDeepSeekKey(ctx context.Context, cand CandidateContext, clientFn HTTPClientProvider, allowLoopback bool) Outcome {
	started := time.Now()
	if strings.TrimSpace(cand.Secret) == "" {
		return Outcome{}
	}
	base := selectEndpointBase(cand.BaseURL, "deepseek", "https://api.deepseek.com")
	u := base + "/user/balance"
	hdrs := map[string]string{"Authorization": "Bearer " + cand.Secret}
	st, body, _, proof, err := executeHTTPProbe(ctx, clientFn, http.MethodGet, u, hdrs, nil, "", 10000, allowLoopback)
	if err != nil {
		return makeBuiltinOutcome(started, "deepseek_key", "ai-llm", "deepseek", LivenessUnreachable, "P2", "DeepSeek unreachable: "+err.Error(), "GET "+u, 0, redactSecretsInText(err.Error(), cand.Secret), nil, nil)
	}
	excerpt := redactSecretsInText(truncateExcerpt(body, 400), cand.Secret)
	if st == 401 || st == 403 {
		return makeBuiltinOutcome(started, "deepseek_key", "ai-llm", "deepseek", LivenessRevoked, "P3", fmt.Sprintf("DeepSeek key revoked (HTTP %d)", st), "GET "+u, st, excerpt, nil, nil)
	}
	if st == 200 {
		var resp struct {
			IsAvailable  bool `json:"is_available"`
			BalanceInfos []struct {
				Currency     string `json:"currency"`
				TotalBalance string `json:"total_balance"`
			} `json:"balance_infos"`
		}
		if json.Unmarshal([]byte(body), &resp) == nil {
			bal := ""
			if len(resp.BalanceInfos) > 0 {
				bal = resp.BalanceInfos[0].TotalBalance + " " + resp.BalanceInfos[0].Currency
			}
			meta := map[string]any{"balance": bal, "quota_note": firstNonEmpty(bal, "live"), "billing_tier": "Prepaid balance"}
			if len(resp.BalanceInfos) > 0 {
				if v, perr := strconv.ParseFloat(strings.TrimSpace(resp.BalanceInfos[0].TotalBalance), 64); perr == nil {
					if strings.EqualFold(strings.TrimSpace(resp.BalanceInfos[0].Currency), "cny") || strings.EqualFold(strings.TrimSpace(resp.BalanceInfos[0].Currency), "rmb") {
						v *= 0.14
					}
					meta["spend_capacity_usd"] = v
					meta["spend_capacity_known"] = true
					meta["spend_evidence"] = bal
				}
			}
			if !resp.IsAvailable {
				return makeBuiltinOutcome(started, "deepseek_key", "ai-llm", "deepseek", LivenessExhausted, "P3", "DeepSeek key balance exhausted ("+bal+")", "GET "+u, st, excerpt, nil, meta)
			}
			chatReq, _ := json.Marshal(map[string]any{
				"model":      "deepseek-chat",
				"max_tokens": 1,
				"messages":   []map[string]string{{"role": "user", "content": "hi"}},
			})
			chatURL := base + "/chat/completions"
			cst, cbody, _, cproof, cerr := executeHTTPProbe(ctx, clientFn, http.MethodPost, chatURL, hdrs, chatReq, "application/json", 10000, allowLoopback)
			if cerr == nil && cst == 200 {
				if cproof != nil {
					proof = cproof
				}
				meta["model_callable"] = true
				meta["model_evidence"] = "deepseek chat completions 200"
				return makeBuiltinOutcome(started, "deepseek_key", "ai-llm", "deepseek", LivenessLive, "P1", "Live DeepSeek key confirmed (balance="+bal+")", "POST "+chatURL, cst, redactSecretsInText(truncateExcerpt(cbody, 400), cand.Secret), proof, meta)
			}
			return makeBuiltinOutcome(started, "deepseek_key", "ai-llm", "deepseek", LivenessLive, "P1", "Live DeepSeek key confirmed (balance="+bal+")", "GET "+u, st, excerpt, proof, meta)
		}
	}
	return makeBuiltinOutcome(started, "deepseek_key", "ai-llm", "deepseek", LivenessUnverified, "P2", fmt.Sprintf("Unexpected DeepSeek status HTTP %d", st), "GET "+u, st, excerpt, nil, nil)
}

func verifyOpenAIModelsEndpoint(ctx context.Context, started time.Time, verifierKey, provider, label, reqURL, secret string, clientFn HTTPClientProvider, allowLoopback bool) Outcome {
	return verifyOpenAIModelsEndpointWithChat(ctx, started, verifierKey, provider, label, reqURL, "", secret, "", clientFn, allowLoopback)
}

func verifyOpenAIModelsEndpointWithChat(ctx context.Context, started time.Time, verifierKey, provider, label, reqURL, chatURL, secret, preferredModel string, clientFn HTTPClientProvider, allowLoopback bool) Outcome {
	hdrs := map[string]string{"Authorization": "Bearer " + secret}
	st, body, _, proof, err := executeHTTPProbe(ctx, clientFn, http.MethodGet, reqURL, hdrs, nil, "", 10000, allowLoopback)
	if err != nil {
		return makeBuiltinOutcome(started, verifierKey, "ai-llm", provider, LivenessUnreachable, "P2", label+" unreachable: "+err.Error(), "GET "+reqURL, 0, redactSecretsInText(err.Error(), secret), nil, nil)
	}
	excerpt := redactSecretsInText(truncateExcerpt(body, 400), secret)
	if st == 401 || st == 403 {
		return makeBuiltinOutcome(started, verifierKey, "ai-llm", provider, LivenessRevoked, "P3", fmt.Sprintf("%s key invalid/revoked (HTTP %d)", label, st), "GET "+reqURL, st, excerpt, nil, nil)
	}
	if st == 429 {
		return makeBuiltinOutcome(started, verifierKey, "ai-llm", provider, LivenessLimited, "P2", fmt.Sprintf("%s key rate/quota limited (HTTP 429)", label), "GET "+reqURL, st, excerpt, nil, map[string]any{"quota_note": "429 quota-locked", "billing_tier": "Rate-limited (HTTP 429)"})
	}
	if st == 200 {
		var parsed struct {
			Data []json.RawMessage `json:"data"`
		}
		_ = json.Unmarshal([]byte(body), &parsed)
		mc := len(parsed.Data)
		qnote := fmt.Sprintf("%d models · live", mc)
		if mc == 0 {
			qnote = "models live"
		}
		meta := map[string]any{"model_count": mc, "quota_note": qnote}
		if chatURL != "" {
			probeModel := preferredModel
			if probeModel == "" {
				var parsedChat struct {
					Data []struct {
						ID string `json:"id"`
					} `json:"data"`
				}
				_ = json.Unmarshal([]byte(body), &parsedChat)
				for _, m := range parsedChat.Data {
					id := strings.TrimSpace(m.ID)
					if id == "" {
						continue
					}
					low := strings.ToLower(id)
					if strings.Contains(low, "embed") || strings.Contains(low, "rerank") || strings.Contains(low, "whisper") || strings.Contains(low, "tts") || strings.Contains(low, "moderation") || strings.Contains(low, "guard") || strings.Contains(low, "video") {
						continue
					}
					probeModel = id
					break
				}
			}
			if probeModel != "" {
				chatReq, _ := json.Marshal(map[string]any{
					"model":      probeModel,
					"max_tokens": 1,
					"messages":   []map[string]string{{"role": "user", "content": "hi"}},
				})
				cst, cbody, _, cproof, cerr := executeHTTPProbe(ctx, clientFn, http.MethodPost, chatURL, map[string]string{"Authorization": "Bearer " + secret}, chatReq, "application/json", 10000, allowLoopback)
				if cerr == nil && cst == 200 {
					if cproof != nil {
						proof = cproof
					}
					meta["model_callable"] = true
					meta["model_evidence"] = label + " chat completions 200"
					meta["probe_model"] = probeModel
					return makeBuiltinOutcome(started, verifierKey, "ai-llm", provider, LivenessLive, "P1", fmt.Sprintf("Live %s key confirmed (%d models, %s chat 200)", label, mc, probeModel), "POST "+chatURL, cst, redactSecretsInText(truncateExcerpt(cbody, 400), secret), proof, meta)
				}
			}
		}
		return makeBuiltinOutcome(started, verifierKey, "ai-llm", provider, LivenessLive, "P1", fmt.Sprintf("Live %s key confirmed (%d models)", label, mc), "GET "+reqURL, st, excerpt, proof, meta)
	}
	return makeBuiltinOutcome(started, verifierKey, "ai-llm", provider, LivenessUnverified, "P2", fmt.Sprintf("Unexpected %s status HTTP %d", label, st), "GET "+reqURL, st, excerpt, nil, nil)
}

func verifyGroqKey(ctx context.Context, cand CandidateContext, clientFn HTTPClientProvider, allowLoopback bool) Outcome {
	started := time.Now()
	if strings.TrimSpace(cand.Secret) == "" {
		return Outcome{}
	}
	base := selectEndpointBase(cand.BaseURL, "groq", "https://api.groq.com")
	return verifyOpenAIModelsEndpointWithChat(ctx, started, "groq_key", "groq", "Groq", base+"/openai/v1/models", base+"/openai/v1/chat/completions", cand.Secret, "", clientFn, allowLoopback)
}

func verifyXAIKey(ctx context.Context, cand CandidateContext, clientFn HTTPClientProvider, allowLoopback bool) Outcome {
	started := time.Now()
	if strings.TrimSpace(cand.Secret) == "" {
		return Outcome{}
	}
	base := selectEndpointBase(cand.BaseURL, "x.ai", "https://api.x.ai")
	return verifyOpenAIModelsEndpointWithChat(ctx, started, "xai_key", "xai", "xAI", base+"/v1/models", base+"/v1/chat/completions", cand.Secret, "", clientFn, allowLoopback)
}

func verifyDashScopeKey(ctx context.Context, cand CandidateContext, clientFn HTTPClientProvider, allowLoopback bool) Outcome {
	started := time.Now()
	if strings.TrimSpace(cand.Secret) == "" {
		return Outcome{}
	}
	base := selectEndpointBase(cand.BaseURL, "dashscope", "https://dashscope.aliyuncs.com")
	return verifyOpenAIModelsEndpointWithChat(ctx, started, "dashscope_key", "dashscope", "DashScope", base+"/compatible-mode/v1/models", base+"/compatible-mode/v1/chat/completions", cand.Secret, "qwen-plus", clientFn, allowLoopback)
}

func verifyMistralKey(ctx context.Context, cand CandidateContext, clientFn HTTPClientProvider, allowLoopback bool) Outcome {
	started := time.Now()
	if strings.TrimSpace(cand.Secret) == "" {
		return Outcome{}
	}
	base := selectEndpointBase(cand.BaseURL, "mistral", "https://api.mistral.ai")
	return verifyOpenAIModelsEndpointWithChat(ctx, started, "mistral_key", "mistral", "Mistral", base+"/v1/models", base+"/v1/chat/completions", cand.Secret, "", clientFn, allowLoopback)
}

func verifyCohereKey(ctx context.Context, cand CandidateContext, clientFn HTTPClientProvider, allowLoopback bool) Outcome {
	started := time.Now()
	if strings.TrimSpace(cand.Secret) == "" {
		return Outcome{}
	}
	base := selectEndpointBase(cand.BaseURL, "cohere", "https://api.cohere.com")
	return verifyOpenAIModelsEndpointWithChat(ctx, started, "cohere_key", "cohere", "Cohere", base+"/v1/models", base+"/v2/chat", cand.Secret, "", clientFn, allowLoopback)
}

func verifyTogetherKey(ctx context.Context, cand CandidateContext, clientFn HTTPClientProvider, allowLoopback bool) Outcome {
	started := time.Now()
	if strings.TrimSpace(cand.Secret) == "" {
		return Outcome{}
	}
	base := selectEndpointBase(cand.BaseURL, "together", "https://api.together.xyz")
	return verifyOpenAIModelsEndpointWithChat(ctx, started, "together_key", "together", "Together AI", base+"/v1/models", base+"/v1/chat/completions", cand.Secret, "", clientFn, allowLoopback)
}

func verifyHuggingFaceToken(ctx context.Context, cand CandidateContext, clientFn HTTPClientProvider, allowLoopback bool) Outcome {
	started := time.Now()
	if strings.TrimSpace(cand.Secret) == "" {
		return Outcome{}
	}
	base := selectEndpointBase(cand.BaseURL, "huggingface", "https://huggingface.co")
	u := base + "/api/whoami-v2"
	hdrs := map[string]string{"Authorization": "Bearer " + cand.Secret}
	st, body, _, proof, err := executeHTTPProbe(ctx, clientFn, http.MethodGet, u, hdrs, nil, "", 10000, allowLoopback)
	if err != nil {
		return makeBuiltinOutcome(started, "huggingface_token", "ai-llm", "huggingface", LivenessUnreachable, "P2", "HuggingFace unreachable: "+err.Error(), "GET "+u, 0, redactSecretsInText(err.Error(), cand.Secret), nil, nil)
	}
	excerpt := redactSecretsInText(truncateExcerpt(body, 400), cand.Secret)
	if st == 401 || st == 403 {
		return makeBuiltinOutcome(started, "huggingface_token", "ai-llm", "huggingface", LivenessRevoked, "P3", fmt.Sprintf("HuggingFace token invalid/revoked (HTTP %d)", st), "GET "+u, st, excerpt, nil, nil)
	}
	if st == 200 {
		var resp struct {
			Name string `json:"name"`
			Auth struct {
				AccessToken struct {
					Role string `json:"role"`
				} `json:"accessToken"`
			} `json:"auth"`
		}
		_ = json.Unmarshal([]byte(body), &resp)
		role := strings.TrimSpace(resp.Auth.AccessToken.Role)
		tier := "P1"
		if role == "write" || role == "admin" {
			tier = "P0"
		}
		qnote := strings.TrimSpace(resp.Name)
		if role != "" {
			if qnote != "" {
				qnote += " (" + role + ")"
			} else {
				qnote = role
			}
		}
		return makeBuiltinOutcome(started, "huggingface_token", "ai-llm", "huggingface", LivenessLive, tier, fmt.Sprintf("Live HuggingFace token for %q (role=%q)", resp.Name, role), "GET "+u, st, excerpt, proof, map[string]any{"user": resp.Name, "role": role, "quota_note": firstNonEmpty(qnote, "live")})
	}
	return makeBuiltinOutcome(started, "huggingface_token", "ai-llm", "huggingface", LivenessUnverified, "P2", fmt.Sprintf("Unexpected HuggingFace status HTTP %d", st), "GET "+u, st, excerpt, nil, nil)
}

func selectAzureOpenAIBase(candBase, rawText string) string {
	b := strings.TrimRight(strings.TrimSpace(candBase), "/")
	low := strings.ToLower(b)
	if b != "" && (strings.Contains(low, "openai.azure.com") || strings.Contains(low, "cognitiveservices.azure.com") || strings.Contains(low, "127.0.0.1") || strings.Contains(low, "localhost")) {
		return b
	}
	if m := reAzureEndpoint.FindString(rawText); m != "" {
		return strings.TrimRight(m, "/")
	}
	return ""
}

func verifyAzureOpenAIKey(ctx context.Context, cand CandidateContext, clientFn HTTPClientProvider, allowLoopback bool) Outcome {
	started := time.Now()
	if strings.TrimSpace(cand.Secret) == "" {
		return Outcome{}
	}
	base := selectAzureOpenAIBase(cand.BaseURL, cand.RawText)
	if base == "" {
		return makeBuiltinOutcome(started, "azure_openai_key", "ai-llm", "azure_openai", LivenessUnverified, "P2", "Azure OpenAI key found without resource endpoint (*.openai.azure.com)", "Azure /openai/models", 0, "", nil, nil)
	}
	u := base + "/openai/models?api-version=2024-10-21"
	hdrs := map[string]string{"api-key": cand.Secret}
	st, body, _, proof, err := executeHTTPProbe(ctx, clientFn, http.MethodGet, u, hdrs, nil, "", 10000, allowLoopback)
	if err != nil {
		return makeBuiltinOutcome(started, "azure_openai_key", "ai-llm", "azure_openai", LivenessUnreachable, "P2", "Azure OpenAI unreachable: "+err.Error(), "GET "+u, 0, redactSecretsInText(err.Error(), cand.Secret), nil, nil)
	}
	excerpt := redactSecretsInText(truncateExcerpt(body, 400), cand.Secret)
	if st == 401 || st == 403 {
		return makeBuiltinOutcome(started, "azure_openai_key", "ai-llm", "azure_openai", LivenessRevoked, "P3", fmt.Sprintf("Azure OpenAI key invalid/revoked (HTTP %d)", st), "GET "+u, st, excerpt, nil, nil)
	}
	if st == 429 {
		return makeBuiltinOutcome(started, "azure_openai_key", "ai-llm", "azure_openai", LivenessLimited, "P1", "Azure OpenAI key authenticated (HTTP 429 quota-limited)", "GET "+u, st, excerpt, proof, map[string]any{"quota_note": "429 quota-locked", "billing_tier": "Quota-limited (HTTP 429)"})
	}
	if st == 200 {
		var parsed struct {
			Data []struct {
				ID string `json:"id"`
			} `json:"data"`
		}
		_ = json.Unmarshal([]byte(body), &parsed)
		mc := len(parsed.Data)
		meta := map[string]any{"model_count": mc, "quota_note": fmt.Sprintf("%d models · Azure", mc)}
		probeModel := "gpt-4o"
		for _, m := range parsed.Data {
			id := strings.TrimSpace(m.ID)
			if id == "" {
				continue
			}
			low := strings.ToLower(id)
			if strings.Contains(low, "embed") || strings.Contains(low, "tts") || strings.Contains(low, "whisper") || strings.Contains(low, "dall") {
				continue
			}
			probeModel = id
			break
		}
		if mc > 0 {
			chatURL := base + "/openai/deployments/" + url.PathEscape(probeModel) + "/chat/completions?api-version=2024-10-21"
			chatReq, _ := json.Marshal(map[string]any{
				"max_tokens": 1,
				"messages":   []map[string]string{{"role": "user", "content": "hi"}},
			})
			if cst, cbody, _, cproof, cerr := executeHTTPProbe(ctx, clientFn, http.MethodPost, chatURL, hdrs, chatReq, "application/json", 10000, allowLoopback); cerr == nil && cst == 200 {
				if cproof != nil {
					proof = cproof
				}
				meta["model_callable"] = true
				meta["model_evidence"] = "azure chat completions 200"
				meta["probe_model"] = probeModel
				return makeBuiltinOutcome(started, "azure_openai_key", "ai-llm", "azure_openai", LivenessLive, "P0", fmt.Sprintf("Live Azure OpenAI key confirmed (%d models, %s chat 200)", mc, probeModel), "POST "+chatURL, cst, redactSecretsInText(truncateExcerpt(cbody, 400), cand.Secret), proof, meta)
			}
		}
		return makeBuiltinOutcome(started, "azure_openai_key", "ai-llm", "azure_openai", LivenessLive, "P0", fmt.Sprintf("Live Azure OpenAI key confirmed (%d models)", mc), "GET "+u, st, excerpt, proof, meta)
	}
	return makeBuiltinOutcome(started, "azure_openai_key", "ai-llm", "azure_openai", LivenessUnverified, "P2", fmt.Sprintf("Unexpected Azure OpenAI status HTTP %d", st), "GET "+u, st, excerpt, nil, nil)
}

func verifyGeminiKey(ctx context.Context, cand CandidateContext, clientFn HTTPClientProvider, allowLoopback bool) Outcome {
	started := time.Now()
	if strings.TrimSpace(cand.Secret) == "" {
		return Outcome{}
	}
	base := selectEndpointBase(cand.BaseURL, "googleapis", "https://generativelanguage.googleapis.com")
	u := base + "/v1beta/models"
	hdrs := map[string]string{"X-Goog-Api-Key": cand.Secret}
	st, body, _, proof, err := executeHTTPProbe(ctx, clientFn, http.MethodGet, u, hdrs, nil, "", 10000, allowLoopback)
	if err != nil {
		return makeBuiltinOutcome(started, "gemini_key", "ai-llm", "aistudio", LivenessUnreachable, "P2", "Google AI Studio unreachable: "+err.Error(), "GET "+u, 0, redactSecretsInText(err.Error(), cand.Secret), nil, nil)
	}
	excerpt := redactSecretsInText(truncateExcerpt(body, 400), cand.Secret)
	lowBody := strings.ToLower(body)
	if st == 400 && (strings.Contains(lowBody, "location is not supported") || strings.Contains(lowBody, "failed_precondition")) {
		// Auth passed; only this egress region is blocked from calling the Gemini API.
		return makeBuiltinOutcome(started, "gemini_key", "ai-llm", "aistudio", LivenessLimited, "P2", "Google AI Studio key accepted but this egress region is not supported (HTTP 400 FAILED_PRECONDITION)", "GET "+u, st, excerpt, nil, map[string]any{"quota_note": "region blocked (egress location unsupported)"})
	}
	if st == 400 || st == 401 || st == 403 {
		// AQ. keys are issued for both AI Studio and Vertex Express. If the Studio
		// endpoint rejects an AQ. key, it may be a Vertex-Express-bound key: try the
		// Vertex surface before declaring it revoked.
		if strings.HasPrefix(strings.TrimSpace(cand.Secret), "AQ.") {
			if fb, ok := fallbackToVertexExpress(ctx, cand, clientFn, allowLoopback); ok {
				return fb
			}
		}
		return makeBuiltinOutcome(started, "gemini_key", "ai-llm", "aistudio", LivenessRevoked, "P3", fmt.Sprintf("Google AI Studio key invalid/Maps-only/rejected (HTTP %d)", st), "GET "+u, st, excerpt, nil, map[string]any{"quota_note": fmt.Sprintf("HTTP %d revoked", st)})
	}
	if st == 200 && strings.Contains(body, `"models"`) {
		var parsed struct {
			Models []struct {
				Name                       string   `json:"name"`
				SupportedGenerationMethods []string `json:"supportedGenerationMethods"`
			} `json:"models"`
		}
		_ = json.Unmarshal([]byte(body), &parsed)
		modelCount := len(parsed.Models)
		hasModern := false
		probeModel := ""
		pickFlash := func(substr string) string {
			for _, m := range parsed.Models {
				if strings.Contains(m.Name, substr) {
					return m.Name
				}
			}
			return ""
		}
		for _, m := range parsed.Models {
			if strings.Contains(m.Name, "gemini-2.") || strings.Contains(m.Name, "gemini-3.") {
				hasModern = true
			}
		}
		for _, pref := range []string{"gemini-2.5-flash", "gemini-2.0-flash", "gemini-1.5-flash"} {
			if probeModel == "" {
				probeModel = pickFlash(pref)
			}
		}
		if probeModel == "" {
			for _, m := range parsed.Models {
				for _, meth := range m.SupportedGenerationMethods {
					if meth == "generateContent" {
						probeModel = m.Name
						break
					}
				}
				if probeModel != "" {
					break
				}
			}
		}
		if probeModel == "" {
			probeModel = "models/gemini-2.0-flash"
		}
		if !strings.HasPrefix(probeModel, "models/") {
			probeModel = "models/" + probeModel
		}

		genURL := base + "/v1beta/" + probeModel + ":generateContent"
		genReq, _ := json.Marshal(map[string]any{
			"contents":         []map[string]any{{"parts": []map[string]string{{"text": "hi"}}}},
			"generationConfig": map[string]int{"maxOutputTokens": 1},
		})
		cst, cbody, _, cproof, cerr := executeHTTPProbe(ctx, clientFn, http.MethodPost, genURL, hdrs, genReq, "application/json", 10000, allowLoopback)
		if cerr == nil {
			cexcerpt := redactSecretsInText(truncateExcerpt(cbody, 400), cand.Secret)
			switch cst {
			case 200:
				tier := "P1"
				if hasModern {
					tier = "P0"
				}
				if cproof != nil {
					proof = cproof
				}
				qnote := fmt.Sprintf("%d models · live", modelCount)
				return makeBuiltinOutcome(started, "gemini_key", "ai-llm", "aistudio", LivenessLive, tier, fmt.Sprintf("Live Google AI Studio key (%d models, %s generateContent 200)", modelCount, probeModel), "POST "+genURL, cst, cexcerpt, proof, map[string]any{"model_count": modelCount, "probe_model": probeModel, "quota_note": qnote, "model_callable": true, "model_evidence": "generateContent 200"})
			case 429:
				qnote := fmt.Sprintf("%d models · 429 quota-locked", modelCount)
				return makeBuiltinOutcome(started, "gemini_key", "ai-llm", "aistudio", LivenessLimited, "P2", fmt.Sprintf("Google AI Studio key valid (%d models) but quota-locked (HTTP 429)", modelCount), "POST "+genURL, cst, cexcerpt, proof, map[string]any{"model_count": modelCount, "probe_model": probeModel, "quota_note": qnote, "billing_tier": "Quota-limited (HTTP 429)"})
			case 403:
				return makeBuiltinOutcome(started, "gemini_key", "ai-llm", "aistudio", LivenessRevoked, "P3", "Google AI Studio key denied on generateContent (HTTP 403)", "POST "+genURL, cst, cexcerpt, nil, map[string]any{"quota_note": "403 denied"})
			case 404:
				qnote := fmt.Sprintf("%d models", modelCount)
				return makeBuiltinOutcome(started, "gemini_key", "ai-llm", "aistudio", LivenessLive, "P1", fmt.Sprintf("Live Google AI Studio key (%d models accessible)", modelCount), "GET "+u, st, excerpt, proof, map[string]any{"model_count": modelCount, "quota_note": qnote})
			}
		}
		return makeBuiltinOutcome(started, "gemini_key", "ai-llm", "aistudio", LivenessLimited, "P1", fmt.Sprintf("Google AI Studio /models succeeded (%d models; quota probe HTTP %d)", modelCount, cst), "GET "+u, st, excerpt, proof, map[string]any{"model_count": modelCount, "quota_note": fmt.Sprintf("%d models · models-only", modelCount)})
	}
	return makeBuiltinOutcome(started, "gemini_key", "ai-llm", "aistudio", LivenessUnverified, "P2", fmt.Sprintf("Unexpected Google AI Studio status HTTP %d", st), "GET "+u, st, excerpt, nil, nil)
}

func verifyGitHubPAT(ctx context.Context, cand CandidateContext, clientFn HTTPClientProvider, allowLoopback bool) Outcome {
	started := time.Now()
	if strings.TrimSpace(cand.Secret) == "" {
		return Outcome{}
	}
	base := selectEndpointBase(cand.BaseURL, "github", "https://api.github.com")
	u := base + "/user"
	hdrs := map[string]string{
		"Authorization":        "Bearer " + cand.Secret,
		"Accept":               "application/vnd.github+json",
		"X-GitHub-Api-Version": "2022-11-28",
	}
	st, body, rhdrs, proof, err := executeHTTPProbe(ctx, clientFn, http.MethodGet, u, hdrs, nil, "", 10000, allowLoopback)
	if err != nil {
		return makeBuiltinOutcome(started, "github_pat", "cloud-iam", "github", LivenessUnreachable, "P2", "GitHub unreachable: "+err.Error(), "GET "+u, 0, redactSecretsInText(err.Error(), cand.Secret), nil, nil)
	}
	excerpt := redactSecretsInText(truncateExcerpt(body, 400), cand.Secret)
	if st == 401 || st == 403 {
		return makeBuiltinOutcome(started, "github_pat", "cloud-iam", "github", LivenessRevoked, "P3", fmt.Sprintf("GitHub token revoked/invalid (HTTP %d)", st), "GET "+u, st, excerpt, nil, nil)
	}
	if st == 200 {
		var user struct {
			Login     string `json:"login"`
			SiteAdmin bool   `json:"site_admin"`
		}
		_ = json.Unmarshal([]byte(body), &user)
		scopes := rhdrs["x-oauth-scopes"]
		tier := "P1"
		if user.SiteAdmin || strings.Contains(scopes, "admin:") || strings.Contains(scopes, "repo") {
			tier = "P0"
		}
		qnote := "@" + firstNonEmpty(user.Login, "github")
		if scopes != "" {
			qnote += " (" + scopes + ")"
		}
		return makeBuiltinOutcome(started, "github_pat", "cloud-iam", "github", LivenessLive, tier, fmt.Sprintf("Live GitHub token for %q (scopes=%q)", user.Login, scopes), "GET "+u, st, excerpt, proof, map[string]any{"login": user.Login, "scopes": scopes, "quota_note": qnote})
	}
	return makeBuiltinOutcome(started, "github_pat", "cloud-iam", "github", LivenessUnverified, "P2", fmt.Sprintf("Unexpected GitHub status HTTP %d", st), "GET "+u, st, excerpt, nil, nil)
}

func verifyGitLabPAT(ctx context.Context, cand CandidateContext, clientFn HTTPClientProvider, allowLoopback bool) Outcome {
	started := time.Now()
	if strings.TrimSpace(cand.Secret) == "" {
		return Outcome{}
	}
	base := strings.TrimRight(strings.TrimSpace(cand.BaseURL), "/")
	if base == "" {
		base = "https://gitlab.com"
	}
	u := base + "/api/v4/user"
	hdrs := map[string]string{"PRIVATE-TOKEN": cand.Secret}
	st, body, _, proof, err := executeHTTPProbe(ctx, clientFn, http.MethodGet, u, hdrs, nil, "", 10000, allowLoopback)
	if err != nil {
		return makeBuiltinOutcome(started, "gitlab_pat", "cloud-iam", "gitlab", LivenessUnreachable, "P2", "GitLab unreachable: "+err.Error(), "GET "+u, 0, redactSecretsInText(err.Error(), cand.Secret), nil, nil)
	}
	excerpt := redactSecretsInText(truncateExcerpt(body, 400), cand.Secret)
	if st == 401 || st == 403 {
		return makeBuiltinOutcome(started, "gitlab_pat", "cloud-iam", "gitlab", LivenessRevoked, "P3", fmt.Sprintf("GitLab token revoked/invalid (HTTP %d)", st), "GET "+u, st, excerpt, nil, nil)
	}
	if st == 200 {
		var user struct {
			Username string `json:"username"`
			IsAdmin  bool   `json:"is_admin"`
		}
		_ = json.Unmarshal([]byte(body), &user)
		tier := "P1"
		if user.IsAdmin {
			tier = "P0"
		}
		qnote := "@" + firstNonEmpty(user.Username, "gitlab")
		if user.IsAdmin {
			qnote += " (admin)"
		}
		return makeBuiltinOutcome(started, "gitlab_pat", "cloud-iam", "gitlab", LivenessLive, tier, fmt.Sprintf("Live GitLab token for %q (admin=%v)", user.Username, user.IsAdmin), "GET "+u, st, excerpt, proof, map[string]any{"username": user.Username, "is_admin": user.IsAdmin, "quota_note": qnote})
	}
	return makeBuiltinOutcome(started, "gitlab_pat", "cloud-iam", "gitlab", LivenessUnverified, "P2", fmt.Sprintf("Unexpected GitLab status HTTP %d", st), "GET "+u, st, excerpt, nil, nil)
}

func verifyStripeKey(ctx context.Context, cand CandidateContext, clientFn HTTPClientProvider, allowLoopback bool) Outcome {
	started := time.Now()
	if strings.TrimSpace(cand.Secret) == "" {
		return Outcome{}
	}
	base := selectEndpointBase(cand.BaseURL, "stripe", "https://api.stripe.com")
	u := base + "/v1/account"
	hdrs := map[string]string{"Authorization": "Bearer " + cand.Secret}
	st, body, _, proof, err := executeHTTPProbe(ctx, clientFn, http.MethodGet, u, hdrs, nil, "", 10000, allowLoopback)
	if err != nil {
		return makeBuiltinOutcome(started, "stripe_key", "cloud-iam", "stripe", LivenessUnreachable, "P2", "Stripe unreachable: "+err.Error(), "GET "+u, 0, redactSecretsInText(err.Error(), cand.Secret), nil, nil)
	}
	excerpt := redactSecretsInText(truncateExcerpt(body, 400), cand.Secret)
	if st == 401 {
		return makeBuiltinOutcome(started, "stripe_key", "cloud-iam", "stripe", LivenessRevoked, "P3", "Stripe key invalid/revoked (HTTP 401)", "GET "+u, st, excerpt, nil, nil)
	}
	if st == 200 {
		return makeBuiltinOutcome(started, "stripe_key", "cloud-iam", "stripe", LivenessLive, "P0", "Live Stripe key confirmed via /v1/account", "GET "+u, st, excerpt, proof, map[string]any{"quota_note": "account live"})
	}
	if st == 403 && strings.Contains(strings.ToLower(body), "permission") {
		return makeBuiltinOutcome(started, "stripe_key", "cloud-iam", "stripe", LivenessLimited, "P1", "Restricted Stripe key authenticated cleanly (HTTP 403 scope error)", "GET "+u, st, excerpt, proof, map[string]any{"quota_note": "restricted scope"})
	}
	return makeBuiltinOutcome(started, "stripe_key", "cloud-iam", "stripe", LivenessUnverified, "P2", fmt.Sprintf("Unexpected Stripe status HTTP %d", st), "GET "+u, st, excerpt, nil, nil)
}

func extractXMLTag(body, tag string) string {
	openTag := "<" + tag + ">"
	closeTag := "</" + tag + ">"
	i := strings.Index(body, openTag)
	if i < 0 {
		return ""
	}
	rest := body[i+len(openTag):]
	j := strings.Index(rest, closeTag)
	if j < 0 {
		return ""
	}
	return strings.TrimSpace(rest[:j])
}

func verifyAWSSTSIdentity(ctx context.Context, cand CandidateContext, clientFn HTTPClientProvider, allowLoopback bool) Outcome {
	started := time.Now()
	if strings.TrimSpace(cand.Secret) == "" || strings.TrimSpace(cand.Secondary) == "" {
		return makeBuiltinOutcome(started, "aws_sts_identity", "cloud-iam", "aws_iam", LivenessUnverified, "P2", "AWS AccessKeyId found without companion SecretAccessKey; cannot verify STS signature", "STS GetCallerIdentity", 0, "", nil, nil)
	}
	base := selectEndpointBase(cand.BaseURL, "amazonaws.com", "https://sts.amazonaws.com")
	u := base + "/?Action=GetCallerIdentity&Version=2011-06-15"
	hdrs := SignAWSSigV4STSHeaders(cand.Secret, cand.Secondary, cand.SessionToken, time.Now())
	st, body, _, proof, err := executeHTTPProbe(ctx, clientFn, http.MethodGet, u, hdrs, nil, "", 10000, allowLoopback)
	if err != nil {
		return makeBuiltinOutcome(started, "aws_sts_identity", "cloud-iam", "aws_iam", LivenessUnreachable, "P2", "AWS STS unreachable: "+err.Error(), "GET "+u, 0, redactSecretsInText(err.Error(), cand.Secret, cand.Secondary), nil, nil)
	}
	excerpt := redactSecretsInText(truncateExcerpt(body, 400), cand.Secret, cand.Secondary)
	if st == 200 && strings.Contains(body, "GetCallerIdentityResult") {
		account := extractXMLTag(body, "Account")
		arn := extractXMLTag(body, "Arn")
		meta := map[string]any{"account": account, "arn": arn}

		// Secondary read-only check: test whether IAM credential unlocks AWS Bedrock foundation models.
		bedrockRegion := firstNonEmpty(bedrockRegionFromCandidate(cand), "us-east-1")
		bedrockBase := "https://bedrock." + bedrockRegion + ".amazonaws.com"
		if allowLoopback && (strings.Contains(strings.ToLower(cand.BaseURL), "127.0.0.1") || strings.Contains(strings.ToLower(cand.BaseURL), "localhost")) {
			bedrockBase = strings.TrimRight(cand.BaseURL, "/")
		}
		bedrockHost := "bedrock." + bedrockRegion + ".amazonaws.com"
		if pu, perr := url.Parse(bedrockBase); perr == nil && pu.Host != "" {
			bedrockHost = pu.Host
		}
		bhdrs := SignAWSSigV4Request("GET", "bedrock", bedrockRegion, bedrockHost, "/foundation-models", "", cand.Secret, cand.Secondary, cand.SessionToken, time.Now())
		bURL := bedrockBase + "/foundation-models"
		if bst, bbody, _, bproof, berr := executeHTTPProbe(ctx, clientFn, http.MethodGet, bURL, bhdrs, nil, "", 8000, allowLoopback); berr == nil && bst == 200 && strings.Contains(bbody, "modelSummaries") {
			var br struct {
				ModelSummaries []json.RawMessage `json:"modelSummaries"`
			}
			_ = json.Unmarshal([]byte(bbody), &br)
			mc := len(br.ModelSummaries)
			meta["bedrock_models"] = mc
			meta["quota_note"] = fmt.Sprintf("Bedrock · %d models", mc)
			if bproof != nil {
				proof = bproof
			}
			return makeBuiltinOutcome(started, "aws_sts_identity", "ai-llm", "aws_bedrock", LivenessLive, "P0", fmt.Sprintf("Live AWS Bedrock access confirmed (%d foundation models, account=%s)", mc, firstNonEmpty(account, "unknown")), "GET "+bURL, bst, redactSecretsInText(truncateExcerpt(bbody, 400), cand.Secret, cand.Secondary), proof, meta)
		}

		meta["quota_note"] = firstNonEmpty(account, arn, "STS live")
		return makeBuiltinOutcome(started, "aws_sts_identity", "cloud-iam", "aws_iam", LivenessLive, "P0", fmt.Sprintf("Live AWS IAM credential confirmed via STS (%s)", firstNonEmpty(arn, account, "valid")), "GET "+u, st, excerpt, proof, meta)
	}
	if st == 403 && (strings.Contains(body, "InvalidClientTokenId") || strings.Contains(body, "SignatureDoesNotMatch") || strings.Contains(body, "ExpiredToken")) {
		return makeBuiltinOutcome(started, "aws_sts_identity", "cloud-iam", "aws_iam", LivenessRevoked, "P3", "AWS credentials rejected by STS ("+truncateExcerpt(body, 120)+")", "GET "+u, st, excerpt, nil, nil)
	}
	return makeBuiltinOutcome(started, "aws_sts_identity", "cloud-iam", "aws_iam", LivenessUnverified, "P2", fmt.Sprintf("Unexpected AWS STS status HTTP %d", st), "GET "+u, st, excerpt, nil, nil)
}

func probeGCPVertexAI(ctx context.Context, clientFn HTTPClientProvider, accessToken, projectID, candBaseURL string, allowLoopback bool) (bool, *ProofCapture) {
	if strings.TrimSpace(accessToken) == "" || strings.TrimSpace(projectID) == "" {
		return false, nil
	}
	vertexBase := "https://us-central1-aiplatform.googleapis.com"
	if allowLoopback && (strings.Contains(strings.ToLower(candBaseURL), "127.0.0.1") || strings.Contains(strings.ToLower(candBaseURL), "localhost")) {
		vertexBase = strings.TrimRight(candBaseURL, "/")
	}
	vURL := vertexBase + "/v1/projects/" + url.PathEscape(projectID) + "/locations/us-central1/endpoints"
	st, _, _, proof, err := executeHTTPProbe(ctx, clientFn, http.MethodGet, vURL, map[string]string{"Authorization": "Bearer " + accessToken}, nil, "", 8000, allowLoopback)
	if err == nil && st == 200 {
		return true, proof
	}
	return false, nil
}

func verifyGCPServiceAccount(ctx context.Context, cand CandidateContext, clientFn HTTPClientProvider, allowLoopback bool) Outcome {
	started := time.Now()
	assertion, err := BuildGCPServiceAccountJWTAssertion(cand.Secret, "", time.Now())
	if err != nil {
		return makeBuiltinOutcome(started, "gcp_service_account", "cloud-iam", "gcp_iam", LivenessUnverified, "P2", "Failed to parse GCP service account JSON: "+err.Error(), "JWT assertion", 0, "", nil, nil)
	}
	tokenURL := assertion.TokenURI
	if strings.Contains(strings.ToLower(cand.BaseURL), "127.0.0.1") || strings.Contains(strings.ToLower(cand.BaseURL), "localhost") {
		tokenURL = strings.TrimRight(cand.BaseURL, "/") + "/token"
	}
	form := url.Values{}
	form.Set("grant_type", "urn:ietf:params:oauth:grant-type:jwt-bearer")
	form.Set("assertion", assertion.JWT)
	st, body, _, proof, perr := executeHTTPProbe(ctx, clientFn, http.MethodPost, tokenURL, map[string]string{}, []byte(form.Encode()), "application/x-www-form-urlencoded", 10000, allowLoopback)
	if perr != nil {
		return makeBuiltinOutcome(started, "gcp_service_account", "cloud-iam", "gcp_iam", LivenessUnreachable, "P2", "GCP token exchange failed: "+perr.Error(), "POST "+tokenURL, 0, perr.Error(), nil, nil)
	}
	excerpt := truncateExcerpt(body, 400)
	if st == 200 && strings.Contains(body, `"access_token"`) {
		var tok struct {
			AccessToken string `json:"access_token"`
		}
		_ = json.Unmarshal([]byte(body), &tok)
		meta := map[string]any{"client_email": assertion.ClientEmail, "project_id": assertion.ProjectID}
		if vertexOK, vproof := probeGCPVertexAI(ctx, clientFn, tok.AccessToken, assertion.ProjectID, cand.BaseURL, allowLoopback); vertexOK {
			if vproof != nil {
				proof = vproof
			}
			meta["vertex_enabled"] = true
			meta["quota_note"] = "Vertex AI · " + firstNonEmpty(assertion.ProjectID, assertion.ClientEmail)
			return makeBuiltinOutcome(started, "gcp_service_account", "ai-llm", "vertex_ai", LivenessLive, "P0", fmt.Sprintf("Live GCP Vertex AI SA %q (project=%s)", assertion.ClientEmail, assertion.ProjectID), "POST "+tokenURL, st, excerpt, proof, meta)
		}
		meta["vertex_enabled"] = false
		meta["quota_note"] = firstNonEmpty(assertion.ProjectID, assertion.ClientEmail)
		return makeBuiltinOutcome(started, "gcp_service_account", "cloud-iam", "gcp_iam", LivenessLive, "P0", fmt.Sprintf("Live GCP service account %q verified via OAuth2 RS256 exchange", assertion.ClientEmail), "POST "+tokenURL, st, excerpt, proof, meta)
	}
	if st == 400 || st == 401 || st == 403 {
		return makeBuiltinOutcome(started, "gcp_service_account", "cloud-iam", "gcp_iam", LivenessRevoked, "P3", fmt.Sprintf("GCP service account %q revoked/invalid (HTTP %d)", assertion.ClientEmail, st), "POST "+tokenURL, st, excerpt, nil, nil)
	}
	return makeBuiltinOutcome(started, "gcp_service_account", "cloud-iam", "gcp_iam", LivenessUnverified, "P2", fmt.Sprintf("Unexpected GCP OAuth status HTTP %d", st), "POST "+tokenURL, st, excerpt, nil, nil)
}

func verifyGoogleOAuthToken(ctx context.Context, cand CandidateContext, clientFn HTTPClientProvider, allowLoopback bool) Outcome {
	started := time.Now()
	var creds struct {
		ClientID       string `json:"client_id"`
		ClientSecret   string `json:"client_secret"`
		RefreshToken   string `json:"refresh_token"`
		TokenURI       string `json:"token_uri"`
		QuotaProjectID string `json:"quota_project_id"`
	}
	if err := json.Unmarshal([]byte(cand.Secret), &creds); err != nil || strings.TrimSpace(creds.RefreshToken) == "" || strings.TrimSpace(creds.ClientID) == "" {
		return makeBuiltinOutcome(started, "google_oauth_token", "cloud-iam", "google_oauth", LivenessUnverified, "P2", "Invalid Google OAuth authorized_user JSON", "OAuth refresh", 0, "", nil, nil)
	}
	tokenURL := strings.TrimSpace(creds.TokenURI)
	if tokenURL == "" {
		tokenURL = "https://oauth2.googleapis.com/token"
	}
	if strings.Contains(strings.ToLower(cand.BaseURL), "127.0.0.1") || strings.Contains(strings.ToLower(cand.BaseURL), "localhost") {
		tokenURL = strings.TrimRight(cand.BaseURL, "/") + "/token"
	}
	form := url.Values{}
	form.Set("grant_type", "refresh_token")
	form.Set("client_id", creds.ClientID)
	form.Set("client_secret", creds.ClientSecret)
	form.Set("refresh_token", creds.RefreshToken)
	st, body, _, proof, perr := executeHTTPProbe(ctx, clientFn, http.MethodPost, tokenURL, map[string]string{}, []byte(form.Encode()), "application/x-www-form-urlencoded", 10000, allowLoopback)
	if perr != nil {
		return makeBuiltinOutcome(started, "google_oauth_token", "cloud-iam", "google_oauth", LivenessUnreachable, "P2", "Google OAuth refresh failed: "+perr.Error(), "POST "+tokenURL, 0, redactSecretsInText(perr.Error(), creds.RefreshToken, creds.ClientSecret), nil, nil)
	}
	excerpt := redactSecretsInText(truncateExcerpt(body, 400), creds.RefreshToken, creds.ClientSecret)
	if st == 200 && strings.Contains(body, `"access_token"`) {
		var tok struct {
			AccessToken string `json:"access_token"`
			Scope       string `json:"scope"`
		}
		_ = json.Unmarshal([]byte(body), &tok)
		meta := map[string]any{"quota_project_id": creds.QuotaProjectID, "scope": tok.Scope}
		if vertexOK, vproof := probeGCPVertexAI(ctx, clientFn, tok.AccessToken, creds.QuotaProjectID, cand.BaseURL, allowLoopback); vertexOK {
			if vproof != nil {
				proof = vproof
			}
			meta["vertex_enabled"] = true
			meta["quota_note"] = "Vertex AI · " + creds.QuotaProjectID
			return makeBuiltinOutcome(started, "google_oauth_token", "ai-llm", "vertex_ai", LivenessLive, "P0", fmt.Sprintf("Live Google OAuth token with Vertex AI access (project=%s)", creds.QuotaProjectID), "POST "+tokenURL, st, excerpt, proof, meta)
		}
		meta["quota_note"] = firstNonEmpty(creds.QuotaProjectID, tok.Scope, "OAuth token live")
		return makeBuiltinOutcome(started, "google_oauth_token", "cloud-iam", "google_oauth", LivenessLive, "P1", "Live Google OAuth refresh token confirmed", "POST "+tokenURL, st, excerpt, proof, meta)
	}
	if st == 400 || st == 401 {
		return makeBuiltinOutcome(started, "google_oauth_token", "cloud-iam", "google_oauth", LivenessRevoked, "P3", fmt.Sprintf("Google OAuth refresh token invalid/revoked (HTTP %d)", st), "POST "+tokenURL, st, excerpt, nil, nil)
	}
	return makeBuiltinOutcome(started, "google_oauth_token", "cloud-iam", "google_oauth", LivenessUnverified, "P2", fmt.Sprintf("Unexpected Google OAuth status HTTP %d", st), "POST "+tokenURL, st, excerpt, nil, nil)
}

func verifyRedisUnauth(ctx context.Context, cand CandidateContext, allowLoopback, proxyIsolationActive bool) Outcome {
	started := time.Now()
	if proxyIsolationActive {
		return makeBuiltinOutcome(started, "redis_unauth", "data-infra", "redis", LivenessUnverified, "P2", "Direct TCP probe skipped: proxy isolation is active", "", 0, "", nil, nil)
	}
	port := cand.TargetPort
	if port <= 0 {
		port = 6379
	}
	if cand.TargetHost == "" {
		return Outcome{}
	}
	if !allowLoopback {
		if cand.TargetHost == "localhost" {
			return makeBuiltinOutcome(started, "redis_unauth", "data-infra", "redis", LivenessUnverified, "P2", "Loopback Redis host blocked", "", 0, "", nil, nil)
		}
		if ip := net.ParseIP(cand.TargetHost); ip != nil && (ip.IsLoopback() || ip.IsLinkLocalUnicast() || ip.IsUnspecified()) {
			return makeBuiltinOutcome(started, "redis_unauth", "data-infra", "redis", LivenessUnverified, "P2", "Loopback/link-local Redis IP blocked", "", 0, "", nil, nil)
		}
	}
	addr := net.JoinHostPort(cand.TargetHost, fmt.Sprintf("%d", port))
	d := net.Dialer{Timeout: 5 * time.Second}
	conn, err := d.DialContext(ctx, "tcp", addr)
	if err != nil {
		return makeBuiltinOutcome(started, "redis_unauth", "data-infra", "redis", LivenessUnreachable, "P2", "Redis TCP dial failed: "+err.Error(), "TCP "+addr, 0, err.Error(), nil, nil)
	}
	defer conn.Close()
	_ = conn.SetDeadline(time.Now().Add(5 * time.Second))
	_, _ = conn.Write([]byte("INFO server\r\nQUIT\r\n"))
	br := bufio.NewReader(conn)
	var buf bytes.Buffer
	line, _ := br.ReadString('\n')
	buf.WriteString(line)
	for i := 0; i < 16; i++ {
		more, err := br.ReadString('\n')
		buf.WriteString(more)
		if err != nil {
			break
		}
	}
	resp := buf.String()
	if strings.Contains(resp, "redis_version:") {
		return makeBuiltinOutcome(started, "redis_unauth", "data-infra", "redis", LivenessLive, "P0", "Unauthenticated Redis INFO exposure confirmed on "+addr, "TCP "+addr+" (INFO server)", 200, truncateExcerpt(resp, 300), nil, nil)
	}
	if strings.Contains(resp, "-NOAUTH") || strings.Contains(resp, "-ERR Authentication required") {
		return makeBuiltinOutcome(started, "redis_unauth", "data-infra", "redis", LivenessRevoked, "P3", "Redis enforces authentication (-NOAUTH)", "TCP "+addr, 401, truncateExcerpt(resp, 200), nil, nil)
	}
	return makeBuiltinOutcome(started, "redis_unauth", "data-infra", "redis", LivenessUnverified, "P2", "Redis response did not match expected INFO/NOAUTH banner", "TCP "+addr, 0, truncateExcerpt(resp, 200), nil, nil)
}

func verifyElasticsearchUnauth(ctx context.Context, cand CandidateContext, clientFn HTTPClientProvider, allowLoopback bool) Outcome {
	started := time.Now()
	if strings.TrimSpace(cand.BaseURL) == "" {
		return Outcome{}
	}
	u := strings.TrimRight(cand.BaseURL, "/") + "/_cluster/health"
	st, body, _, proof, err := executeHTTPProbe(ctx, clientFn, http.MethodGet, u, map[string]string{}, nil, "", 8000, allowLoopback)
	if err != nil {
		return makeBuiltinOutcome(started, "elasticsearch_unauth", "data-infra", "elasticsearch", LivenessUnreachable, "P2", "Elasticsearch unreachable: "+err.Error(), "GET "+u, 0, err.Error(), nil, nil)
	}
	excerpt := truncateExcerpt(body, 400)
	if st == 200 && (strings.Contains(body, `"cluster_name"`) || strings.Contains(body, `"number_of_nodes"`)) {
		return makeBuiltinOutcome(started, "elasticsearch_unauth", "data-infra", "elasticsearch", LivenessLive, "P0", "Unauthenticated Elasticsearch cluster health API exposed", "GET "+u, st, excerpt, proof, nil)
	}
	if st == 401 || st == 403 {
		return makeBuiltinOutcome(started, "elasticsearch_unauth", "data-infra", "elasticsearch", LivenessRevoked, "P3", fmt.Sprintf("Elasticsearch enforces authentication (HTTP %d)", st), "GET "+u, st, excerpt, nil, nil)
	}
	return makeBuiltinOutcome(started, "elasticsearch_unauth", "data-infra", "elasticsearch", LivenessUnverified, "P2", fmt.Sprintf("Unexpected Elasticsearch status HTTP %d", st), "GET "+u, st, excerpt, nil, nil)
}

// fallbackToVertexExpress runs the Vertex Express probe for an AQ. key that the
// AI Studio endpoint rejected (the key is likely bound to Vertex Express).
func fallbackToVertexExpress(ctx context.Context, cand CandidateContext, clientFn HTTPClientProvider, allowLoopback bool) (Outcome, bool) {
	// Pass cand unchanged: verifyVertexAIKey maps non-aiplatform BaseURL to the
	// official aiplatform host while preserving test loopback servers.
	out := verifyVertexAIKey(ctx, cand, clientFn, allowLoopback)
	if out.Matched && (out.Liveness == LivenessLive || out.Liveness == LivenessLimited) {
		if out.Metadata == nil {
			out.Metadata = map[string]any{}
		}
		out.Metadata["adaptive_fallback"] = "AI Studio 拒绝 AQ. key → 改测 Vertex Express 成功"
		return out, true
	}
	return out, false
}
