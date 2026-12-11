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
	"strings"
	"time"
)

// BuiltinVerifiers enumerates all native Go Stage-2 verifiers.
var BuiltinVerifiers = []BuiltinMeta{
	{Key: "openai_key", Name: "OpenAI API Key (Models + Quota)", Category: "ai-llm", TimeoutMS: 10000, Description: "Verifies OpenAI sk-/sk-proj- keys via /v1/models and 1-token chat completion probe to distinguish live vs exhausted quota vs revoked."},
	{Key: "anthropic_key", Name: "Anthropic Claude API Key", Category: "ai-llm", TimeoutMS: 10000, Description: "Verifies sk-ant- keys via /v1/models and 1-token /v1/messages probe, distinguishing live credit vs exhausted vs revoked."},
	{Key: "gemini_key", Name: "Google Gemini API Key", Category: "ai-llm", TimeoutMS: 10000, Description: "Verifies AIzaSy Gemini keys via generativelanguage.googleapis.com/v1beta/models and enumerates accessible models."},
	{Key: "openrouter_key", Name: "OpenRouter Key (Exact Credits & Limit)", Category: "ai-llm", TimeoutMS: 10000, Description: "Verifies sk-or-v1- keys via /api/v1/auth/key to extract remaining credit, usage, and tier."},
	{Key: "deepseek_key", Name: "DeepSeek API Key (Exact Balance)", Category: "ai-llm", TimeoutMS: 10000, Description: "Verifies DeepSeek keys via /user/balance to extract total_balance, granted_balance, and topped_up_balance."},
	{Key: "groq_key", Name: "Groq API Key", Category: "ai-llm", TimeoutMS: 10000, Description: "Verifies gsk_ Groq keys via api.groq.com/openai/v1/models."},
	{Key: "github_pat", Name: "GitHub PAT / OAuth Token (Identity & Scopes)", Category: "cloud-iam", TimeoutMS: 10000, Description: "Verifies ghp_/github_pat_/gho_ tokens via api.github.com/user, extracting login and X-OAuth-Scopes."},
	{Key: "gitlab_pat", Name: "GitLab Personal Access Token", Category: "cloud-iam", TimeoutMS: 10000, Description: "Verifies glpat- tokens via /api/v4/user."},
	{Key: "stripe_key", Name: "Stripe Secret / Restricted Live Key", Category: "cloud-iam", TimeoutMS: 10000, Description: "Verifies sk_live_/rk_live_ keys via api.stripe.com/v1/account."},
	{Key: "aws_sts_identity", Name: "AWS AccessKeyId / STS SigV4 Identity Oracle", Category: "cloud-iam", TimeoutMS: 10000, Description: "Verifies AKIA/ASIA AWS keys with companion SecretAccessKey via SigV4 sts:GetCallerIdentity."},
	{Key: "gcp_service_account", Name: "GCP Service Account RS256 OAuth2 Key", Category: "cloud-iam", TimeoutMS: 10000, Description: "Signs an RS256 JWT assertion from leaked GCP service account JSON private_key and exchanges it at oauth2.googleapis.com/token."},
	{Key: "redis_unauth", Name: "Redis Unauthenticated TCP Probe", Category: "data-infra", TimeoutMS: 5000, Description: "Pure Go TCP probe sending INFO server to verify unauthenticated Redis exposure."},
	{Key: "elasticsearch_unauth", Name: "Elasticsearch Unauthenticated Cluster Probe", Category: "data-infra", TimeoutMS: 8000, Description: "Verifies unauthenticated Elasticsearch HTTP API, extracting cluster name and version."},
}

// SelectBuiltinVerifier selects the best matching native Go builtin key for cand.
func SelectBuiltinVerifier(cand CandidateContext, enabled map[string]bool) string {
	isOn := func(key string) bool {
		if len(enabled) == 0 {
			return true
		}
		v, exists := enabled[key]
		return !exists || v
	}
	hay := strings.ToLower(cand.RawText)
	var chosen string
	switch cand.SecretKind {
	case "anthropic":
		chosen = "anthropic_key"
	case "openrouter":
		chosen = "openrouter_key"
	case "deepseek":
		chosen = "deepseek_key"
	case "groq":
		chosen = "groq_key"
	case "gemini":
		chosen = "gemini_key"
	case "github_pat":
		chosen = "github_pat"
	case "gitlab_pat":
		chosen = "gitlab_pat"
	case "stripe_key":
		chosen = "stripe_key"
	case "aws_access_key":
		chosen = "aws_sts_identity"
	case "gcp_service_account":
		chosen = "gcp_service_account"
	case "openai":
		low := strings.ToLower(cand.BaseURL)
		if low != "" && !strings.Contains(low, "openai") &&
			(strings.Contains(hay, "litellm") || strings.Contains(hay, "one-api") || strings.Contains(hay, "new-api") || strings.Contains(hay, "proxy") || strings.Contains(hay, "gateway")) {
			chosen = ""
		} else {
			chosen = "openai_key"
		}
	default:
		if (strings.Contains(hay, "redis") || cand.TargetPort == 6379) && cand.TargetHost != "" {
			chosen = "redis_unauth"
		} else if (strings.Contains(hay, "elasticsearch") || strings.Contains(hay, "9200") || cand.TargetPort == 9200) && cand.BaseURL != "" {
			chosen = "elasticsearch_unauth"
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
	case "gemini_key":
		return verifyGeminiKey(ctx, cand, clientFn, allowLoopback)
	case "github_pat":
		return verifyGitHubPAT(ctx, cand, clientFn, allowLoopback)
	case "gitlab_pat":
		return verifyGitLabPAT(ctx, cand, clientFn, allowLoopback)
	case "stripe_key":
		return verifyStripeKey(ctx, cand, clientFn, allowLoopback)
	case "aws_sts_identity", "aws_aksk":
		return verifyAWSSTSIdentity(ctx, cand, clientFn, allowLoopback)
	case "gcp_service_account":
		return verifyGCPServiceAccount(ctx, cand, clientFn, allowLoopback)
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
			if hasFlagship {
				tier = "P0"
			}
			return makeBuiltinOutcome(started, "openai_key", "ai-llm", "openai", LivenessLive, tier, fmt.Sprintf("Live OpenAI key (%d models accessible, flagship=%v)", len(parsed.Data), hasFlagship), "POST "+chatURL, cst, cexcerpt, proof, map[string]any{"model_count": len(parsed.Data), "flagship": hasFlagship})
		}
		if cst == 429 && (strings.Contains(low, "insufficient_quota") || strings.Contains(low, "exceeded your current quota") || strings.Contains(low, "billing")) {
			return makeBuiltinOutcome(started, "openai_key", "ai-llm", "openai", LivenessExhausted, "P3", "OpenAI API key quota exhausted", "POST "+chatURL, cst, cexcerpt, nil, nil)
		}
		if cst == 402 || strings.Contains(low, "quota") {
			return makeBuiltinOutcome(started, "openai_key", "ai-llm", "openai", LivenessExhausted, "P3", "OpenAI API key billing quota depleted", "POST "+chatURL, cst, cexcerpt, nil, nil)
		}
	}
	if st == 200 {
		return makeBuiltinOutcome(started, "openai_key", "ai-llm", "openai", LivenessLimited, "P1", fmt.Sprintf("OpenAI /v1/models succeeded (%d models)", len(parsed.Data)), reqSum, st, excerpt, proof, map[string]any{"model_count": len(parsed.Data)})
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
		return makeBuiltinOutcome(started, "anthropic_key", "ai-llm", "anthropic", LivenessLive, "P0", "Live Anthropic Claude key confirmed via /v1/messages", "POST "+msgURL, st, excerpt, proof, nil)
	case st == 401 || st == 403:
		return makeBuiltinOutcome(started, "anthropic_key", "ai-llm", "anthropic", LivenessRevoked, "P3", fmt.Sprintf("Anthropic API key invalid/revoked (HTTP %d)", st), "POST "+msgURL, st, excerpt, nil, nil)
	case st == 400 && (strings.Contains(low, "credit balance is too low") || strings.Contains(low, "billing")):
		return makeBuiltinOutcome(started, "anthropic_key", "ai-llm", "anthropic", LivenessExhausted, "P3", "Anthropic API key credit balance depleted", "POST "+msgURL, st, excerpt, nil, nil)
	case st == 429:
		return makeBuiltinOutcome(started, "anthropic_key", "ai-llm", "anthropic", LivenessLive, "P1", "Live Anthropic API key (rate limited HTTP 429)", "POST "+msgURL, st, excerpt, proof, nil)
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
				return makeBuiltinOutcome(started, "openrouter_key", "ai-llm", "openrouter", LivenessExhausted, "P3", fmt.Sprintf("OpenRouter key exhausted (remaining=$%.2f)", *rem), "GET "+u, st, excerpt, nil, map[string]any{"usage": resp.Data.Usage})
			}
			tier := "P1"
			if (rem != nil && *rem >= 20) || (rem == nil && !resp.Data.IsFreeTier) {
				tier = "P0"
			} else if resp.Data.IsFreeTier {
				tier = "P2"
			}
			return makeBuiltinOutcome(started, "openrouter_key", "ai-llm", "openrouter", LivenessLive, tier, fmt.Sprintf("Live OpenRouter key (label=%q, usage=$%.2f)", resp.Data.Label, resp.Data.Usage), "GET "+u, st, excerpt, proof, map[string]any{"usage": resp.Data.Usage, "free_tier": resp.Data.IsFreeTier})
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
			if !resp.IsAvailable {
				return makeBuiltinOutcome(started, "deepseek_key", "ai-llm", "deepseek", LivenessExhausted, "P3", "DeepSeek key balance exhausted ("+bal+")", "GET "+u, st, excerpt, nil, nil)
			}
			return makeBuiltinOutcome(started, "deepseek_key", "ai-llm", "deepseek", LivenessLive, "P1", "Live DeepSeek key confirmed (balance="+bal+")", "GET "+u, st, excerpt, proof, map[string]any{"balance": bal})
		}
	}
	return makeBuiltinOutcome(started, "deepseek_key", "ai-llm", "deepseek", LivenessUnverified, "P2", fmt.Sprintf("Unexpected DeepSeek status HTTP %d", st), "GET "+u, st, excerpt, nil, nil)
}

func verifyGroqKey(ctx context.Context, cand CandidateContext, clientFn HTTPClientProvider, allowLoopback bool) Outcome {
	started := time.Now()
	if strings.TrimSpace(cand.Secret) == "" {
		return Outcome{}
	}
	base := selectEndpointBase(cand.BaseURL, "groq", "https://api.groq.com")
	u := base + "/openai/v1/models"
	hdrs := map[string]string{"Authorization": "Bearer " + cand.Secret}
	st, body, _, proof, err := executeHTTPProbe(ctx, clientFn, http.MethodGet, u, hdrs, nil, "", 10000, allowLoopback)
	if err != nil {
		return makeBuiltinOutcome(started, "groq_key", "ai-llm", "groq", LivenessUnreachable, "P2", "Groq unreachable: "+err.Error(), "GET "+u, 0, redactSecretsInText(err.Error(), cand.Secret), nil, nil)
	}
	excerpt := redactSecretsInText(truncateExcerpt(body, 400), cand.Secret)
	if st == 200 {
		return makeBuiltinOutcome(started, "groq_key", "ai-llm", "groq", LivenessLive, "P1", "Live Groq key confirmed via /openai/v1/models", "GET "+u, st, excerpt, proof, nil)
	}
	if st == 401 || st == 403 {
		return makeBuiltinOutcome(started, "groq_key", "ai-llm", "groq", LivenessRevoked, "P3", fmt.Sprintf("Groq key invalid/revoked (HTTP %d)", st), "GET "+u, st, excerpt, nil, nil)
	}
	return makeBuiltinOutcome(started, "groq_key", "ai-llm", "groq", LivenessUnverified, "P2", fmt.Sprintf("Unexpected Groq status HTTP %d", st), "GET "+u, st, excerpt, nil, nil)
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
		return makeBuiltinOutcome(started, "gemini_key", "ai-llm", "gemini", LivenessUnreachable, "P2", "Gemini unreachable: "+err.Error(), "GET "+u, 0, redactSecretsInText(err.Error(), cand.Secret), nil, nil)
	}
	excerpt := redactSecretsInText(truncateExcerpt(body, 400), cand.Secret)
	if st == 200 && strings.Contains(body, `"models"`) {
		return makeBuiltinOutcome(started, "gemini_key", "ai-llm", "gemini", LivenessLive, "P1", "Live Google Gemini API key confirmed", "GET "+u, st, excerpt, proof, nil)
	}
	if st == 400 || st == 401 || st == 403 {
		return makeBuiltinOutcome(started, "gemini_key", "ai-llm", "gemini", LivenessRevoked, "P3", fmt.Sprintf("Gemini key invalid/rejected (HTTP %d)", st), "GET "+u, st, excerpt, nil, nil)
	}
	return makeBuiltinOutcome(started, "gemini_key", "ai-llm", "gemini", LivenessUnverified, "P2", fmt.Sprintf("Unexpected Gemini status HTTP %d", st), "GET "+u, st, excerpt, nil, nil)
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
		return makeBuiltinOutcome(started, "github_pat", "cloud-iam", "github", LivenessLive, tier, fmt.Sprintf("Live GitHub token for %q (scopes=%q)", user.Login, scopes), "GET "+u, st, excerpt, proof, map[string]any{"login": user.Login, "scopes": scopes})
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
		return makeBuiltinOutcome(started, "gitlab_pat", "cloud-iam", "gitlab", LivenessLive, tier, fmt.Sprintf("Live GitLab token for %q (admin=%v)", user.Username, user.IsAdmin), "GET "+u, st, excerpt, proof, map[string]any{"username": user.Username, "is_admin": user.IsAdmin})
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
		return makeBuiltinOutcome(started, "stripe_key", "cloud-iam", "stripe", LivenessLive, "P0", "Live Stripe key confirmed via /v1/account", "GET "+u, st, excerpt, proof, nil)
	}
	if st == 403 && strings.Contains(strings.ToLower(body), "permission") {
		return makeBuiltinOutcome(started, "stripe_key", "cloud-iam", "stripe", LivenessLimited, "P1", "Restricted Stripe key authenticated cleanly (HTTP 403 scope error)", "GET "+u, st, excerpt, proof, nil)
	}
	return makeBuiltinOutcome(started, "stripe_key", "cloud-iam", "stripe", LivenessUnverified, "P2", fmt.Sprintf("Unexpected Stripe status HTTP %d", st), "GET "+u, st, excerpt, nil, nil)
}

func verifyAWSSTSIdentity(ctx context.Context, cand CandidateContext, clientFn HTTPClientProvider, allowLoopback bool) Outcome {
	started := time.Now()
	if strings.TrimSpace(cand.Secret) == "" || strings.TrimSpace(cand.Secondary) == "" {
		return makeBuiltinOutcome(started, "aws_sts_identity", "cloud-iam", "aws", LivenessUnverified, "P2", "AWS AccessKeyId found without companion SecretAccessKey; cannot verify STS signature", "STS GetCallerIdentity", 0, "", nil, nil)
	}
	base := selectEndpointBase(cand.BaseURL, "amazonaws.com", "https://sts.amazonaws.com")
	u := base + "/?Action=GetCallerIdentity&Version=2011-06-15"
	hdrs := SignAWSSigV4STSHeaders(cand.Secret, cand.Secondary, "", time.Now())
	st, body, _, proof, err := executeHTTPProbe(ctx, clientFn, http.MethodGet, u, hdrs, nil, "", 10000, allowLoopback)
	if err != nil {
		return makeBuiltinOutcome(started, "aws_sts_identity", "cloud-iam", "aws", LivenessUnreachable, "P2", "AWS STS unreachable: "+err.Error(), "GET "+u, 0, redactSecretsInText(err.Error(), cand.Secret, cand.Secondary), nil, nil)
	}
	excerpt := redactSecretsInText(truncateExcerpt(body, 400), cand.Secret, cand.Secondary)
	if st == 200 && strings.Contains(body, "GetCallerIdentityResult") {
		return makeBuiltinOutcome(started, "aws_sts_identity", "cloud-iam", "aws", LivenessLive, "P0", "Live AWS IAM credential confirmed via STS GetCallerIdentity", "GET "+u, st, excerpt, proof, nil)
	}
	if st == 403 && (strings.Contains(body, "InvalidClientTokenId") || strings.Contains(body, "SignatureDoesNotMatch") || strings.Contains(body, "ExpiredToken")) {
		return makeBuiltinOutcome(started, "aws_sts_identity", "cloud-iam", "aws", LivenessRevoked, "P3", "AWS credentials rejected by STS ("+truncateExcerpt(body, 120)+")", "GET "+u, st, excerpt, nil, nil)
	}
	return makeBuiltinOutcome(started, "aws_sts_identity", "cloud-iam", "aws", LivenessUnverified, "P2", fmt.Sprintf("Unexpected AWS STS status HTTP %d", st), "GET "+u, st, excerpt, nil, nil)
}

func verifyGCPServiceAccount(ctx context.Context, cand CandidateContext, clientFn HTTPClientProvider, allowLoopback bool) Outcome {
	started := time.Now()
	assertion, err := BuildGCPServiceAccountJWTAssertion(cand.Secret, "", time.Now())
	if err != nil {
		return makeBuiltinOutcome(started, "gcp_service_account", "cloud-iam", "gcp", LivenessUnverified, "P2", "Failed to parse GCP service account JSON: "+err.Error(), "JWT assertion", 0, "", nil, nil)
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
		return makeBuiltinOutcome(started, "gcp_service_account", "cloud-iam", "gcp", LivenessUnreachable, "P2", "GCP token exchange failed: "+perr.Error(), "POST "+tokenURL, 0, perr.Error(), nil, nil)
	}
	excerpt := truncateExcerpt(body, 400)
	if st == 200 && strings.Contains(body, `"access_token"`) {
		return makeBuiltinOutcome(started, "gcp_service_account", "cloud-iam", "gcp", LivenessLive, "P0", fmt.Sprintf("Live GCP service account %q verified via OAuth2 RS256 exchange", assertion.ClientEmail), "POST "+tokenURL, st, excerpt, proof, map[string]any{"client_email": assertion.ClientEmail, "project_id": assertion.ProjectID})
	}
	if st == 400 || st == 401 || st == 403 {
		return makeBuiltinOutcome(started, "gcp_service_account", "cloud-iam", "gcp", LivenessRevoked, "P3", fmt.Sprintf("GCP service account %q revoked/invalid (HTTP %d)", assertion.ClientEmail, st), "POST "+tokenURL, st, excerpt, nil, nil)
	}
	return makeBuiltinOutcome(started, "gcp_service_account", "cloud-iam", "gcp", LivenessUnverified, "P2", fmt.Sprintf("Unexpected GCP OAuth status HTTP %d", st), "POST "+tokenURL, st, excerpt, nil, nil)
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
