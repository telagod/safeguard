package verifier

import (
	"context"
	"crypto/hmac"
	"crypto/sha1"
	"encoding/base64"
	"encoding/json"
	"fmt"
	"net/http"
	"net/url"
	"regexp"
	"strings"
	"time"
)

func alibabaHMACSHA1(key, data string) string {
	mac := hmac.New(sha1.New, []byte(key))
	mac.Write([]byte(data))
	return base64.StdEncoding.EncodeToString(mac.Sum(nil))
}

var reBedrockRegion = regexp.MustCompile(`(?i)bedrock(?:-runtime)?(?:-fips)?\.([a-z0-9-]+)\.amazonaws\.com`)

// bedrockRegionFromCandidate extracts an AWS region from candidate URL/text.
func bedrockRegionFromCandidate(cand CandidateContext) string {
	for _, hay := range []string{cand.BaseURL, cand.RawText} {
		if m := reBedrockRegion.FindStringSubmatch(hay); len(m) == 2 {
			region := strings.ToLower(strings.TrimSpace(m[1]))
			if region != "" {
				return region
			}
		}
	}
	return ""
}

func isLoopbackCandidate(cand CandidateContext) bool {
	low := strings.ToLower(cand.BaseURL)
	return strings.Contains(low, "127.0.0.1") || strings.Contains(low, "localhost")
}

var reBedrockTokenRegion = regexp.MustCompile(`(?i)(?:%2F|/)([a-z]{2}-[a-z]+-\d)(?:%2F|/)bedrock`)

// bedrockRegionFromToken decodes the base64 payload of a short-lived
// bedrock-api-key- token (a presigned bedrock.amazonaws.com URL) and extracts
// the SigV4 credential-scope region when present.
func bedrockRegionFromToken(token string) string {
	raw := strings.TrimPrefix(strings.TrimSpace(token), "bedrock-api-key-")
	raw = strings.TrimSuffix(raw, "&Version=1")
	for _, enc := range []*base64.Encoding{base64.StdEncoding, base64.RawStdEncoding, base64.URLEncoding, base64.RawURLEncoding} {
		if dec, err := enc.DecodeString(raw); err == nil {
			if m := reBedrockTokenRegion.FindStringSubmatch(string(dec)); len(m) == 2 {
				return strings.ToLower(m[1])
			}
			break
		}
	}
	return ""
}

func verifyVertexAIKey(ctx context.Context, cand CandidateContext, clientFn HTTPClientProvider, allowLoopback bool) Outcome {
	started := time.Now()
	if strings.TrimSpace(cand.Secret) == "" {
		return Outcome{}
	}
	base := "https://aiplatform.googleapis.com"
	if cand.BaseURL != "" {
		low := strings.ToLower(cand.BaseURL)
		if strings.Contains(low, "aiplatform") || (allowLoopback && isLoopbackCandidate(cand)) {
			base = strings.TrimRight(strings.TrimSpace(cand.BaseURL), "/")
		}
	}
	model := "gemini-2.5-flash"
	vURL := base + "/v1/publishers/google/models/" + model + ":generateContent"
	hdrs := map[string]string{"x-goog-api-key": cand.Secret}
	payload := []byte(`{"contents":[{"parts":[{"text":"hi"}]}],"generationConfig":{"maxOutputTokens":1}}`)
	st, body, _, proof, err := executeHTTPProbe(ctx, clientFn, http.MethodPost, vURL, hdrs, payload, "application/json", 10000, allowLoopback)
	if err != nil {
		return makeBuiltinOutcome(started, "vertex_ai_key", "ai-llm", "vertex_ai", LivenessUnreachable, "P2", "Vertex AI unreachable: "+err.Error(), "POST "+vURL, 0, redactSecretsInText(err.Error(), cand.Secret), nil, nil)
	}
	excerpt := redactSecretsInText(truncateExcerpt(body, 400), cand.Secret)
	low := strings.ToLower(body)
	if st == 200 {
		return makeBuiltinOutcome(started, "vertex_ai_key", "ai-llm", "vertex_ai", LivenessLive, "P0", fmt.Sprintf("Live Google Vertex AI API key (%s generateContent 200)", model), "POST "+vURL, st, excerpt, proof, map[string]any{"probe_model": model, "quota_note": "Vertex AI · live"})
	}
	if st == 429 {
		return makeBuiltinOutcome(started, "vertex_ai_key", "ai-llm", "vertex_ai", LivenessLimited, "P2", "Vertex AI API key valid but quota-limited (HTTP 429)", "POST "+vURL, st, excerpt, proof, map[string]any{"quota_note": "429 quota-locked", "billing_tier": "Quota-limited (HTTP 429)"})
	}
	if st == 401 || st == 403 || st == 400 {
		if strings.Contains(low, "api key not valid") || strings.Contains(low, "api_key_invalid") ||
			strings.Contains(low, "api key expired") || strings.Contains(low, "access_token_type_unsupported") ||
			strings.Contains(low, "credentials_missing") || strings.Contains(low, "api keys are not supported") {
			return makeBuiltinOutcome(started, "vertex_ai_key", "ai-llm", "vertex_ai", LivenessRevoked, "P3", fmt.Sprintf("Vertex AI API key invalid/unsupported (HTTP %d)", st), "POST "+vURL, st, excerpt, nil, nil)
		}
		if st == 403 && (strings.Contains(low, "service_disabled") || strings.Contains(low, "has not been used") || strings.Contains(low, "api_key_service_blocked") || strings.Contains(low, "api not enabled") || strings.Contains(low, "not enabled")) {
			// AQ. keys are issued for BOTH AI Studio and Vertex Express. A 403
			// "API not enabled / blocked" on aiplatform means this key is bound to
			// the Gemini API (AI Studio) surface: probe the Studio endpoint.
			if fb, ok := fallbackToAIStudio(ctx, cand, clientFn, allowLoopback, "Vertex AI 403 service-disabled → 该 AQ. key 绑定的是 Gemini API (AI Studio)，已改测 AI Studio 端点"); ok {
				return fb
			}
			return makeBuiltinOutcome(started, "vertex_ai_key", "ai-llm", "vertex_ai", LivenessLimited, "P2", "Vertex AI key authenticated but API/permission restricted (HTTP 403)", "POST "+vURL, st, excerpt, proof, map[string]any{"quota_note": "403 restricted"})
		}
		if st == 403 {
			return makeBuiltinOutcome(started, "vertex_ai_key", "ai-llm", "vertex_ai", LivenessLimited, "P2", "Vertex AI key authenticated but API/permission restricted (HTTP 403)", "POST "+vURL, st, excerpt, proof, map[string]any{"quota_note": "403 restricted"})
		}
		return makeBuiltinOutcome(started, "vertex_ai_key", "ai-llm", "vertex_ai", LivenessRevoked, "P3", fmt.Sprintf("Vertex AI API key rejected (HTTP %d)", st), "POST "+vURL, st, excerpt, nil, nil)
	}
	if st == 404 {
		// The default probe model may not be available in this region/project;
		// fall back to an older universally available model.
		altModel := "gemini-2.0-flash"
		altURL := base + "/v1/publishers/google/models/" + altModel + ":generateContent"
		ast, abody, _, aproof, aerr := executeHTTPProbe(ctx, clientFn, http.MethodPost, altURL, hdrs, payload, "application/json", 10000, allowLoopback)
		if aerr == nil {
			aexcerpt := redactSecretsInText(truncateExcerpt(abody, 400), cand.Secret)
			alow := strings.ToLower(abody)
			switch {
			case ast == 200:
				return makeBuiltinOutcome(started, "vertex_ai_key", "ai-llm", "vertex_ai", LivenessLive, "P0", fmt.Sprintf("Live Google Vertex AI API key (%s generateContent 200)", altModel), "POST "+altURL, ast, aexcerpt, aproof, map[string]any{"probe_model": altModel, "quota_note": "Vertex AI · live"})
			case ast == 429:
				return makeBuiltinOutcome(started, "vertex_ai_key", "ai-llm", "vertex_ai", LivenessLimited, "P2", "Vertex AI API key valid but quota-limited (HTTP 429)", "POST "+altURL, ast, aexcerpt, aproof, map[string]any{"quota_note": "429 quota-locked", "billing_tier": "Quota-limited (HTTP 429)"})
			case ast == 401 || ast == 403 || ast == 400:
				if strings.Contains(alow, "api key not valid") || strings.Contains(alow, "api_key_invalid") ||
					strings.Contains(alow, "api key expired") || strings.Contains(alow, "access_token_type_unsupported") ||
					strings.Contains(alow, "credentials_missing") {
					return makeBuiltinOutcome(started, "vertex_ai_key", "ai-llm", "vertex_ai", LivenessRevoked, "P3", fmt.Sprintf("Vertex AI API key invalid/unsupported (HTTP %d)", ast), "POST "+altURL, ast, aexcerpt, nil, nil)
				}
			}
		}
	}
	return makeBuiltinOutcome(started, "vertex_ai_key", "ai-llm", "vertex_ai", LivenessUnverified, "P2", fmt.Sprintf("Unexpected Vertex AI status HTTP %d", st), "POST "+vURL, st, excerpt, nil, nil)
}

func verifyBedrockAPIKey(ctx context.Context, cand CandidateContext, clientFn HTTPClientProvider, allowLoopback bool) Outcome {
	started := time.Now()
	secret := strings.TrimSpace(cand.Secret)
	if secret == "" {
		return Outcome{}
	}
	regions := []string{}
	if r := bedrockRegionFromCandidate(cand); r != "" {
		regions = append(regions, r)
	}
	// Short-lived bedrock-api-key- tokens embed a presigned URL whose decoded
	// credential scope names the generating region; prefer it when present.
	if strings.HasPrefix(secret, "bedrock-api-key-") {
		if r := bedrockRegionFromToken(secret); r != "" {
			if !containsString(regions, r) {
				regions = append(regions, r)
			}
		}
	}
	for _, r := range []string{"us-east-1", "us-west-2", "eu-west-1"} {
		if !containsString(regions, r) {
			regions = append(regions, r)
		}
	}
	if len(regions) > 3 {
		regions = regions[:3]
	}
	var lastStatus int
	var lastBody, lastReq string
	var lastProof *ProofCapture
	var lastErr error
	explicitLoop := allowLoopback && isLoopbackCandidate(cand)
	for i, region := range regions {
		base := "https://bedrock." + region + ".amazonaws.com"
		if explicitLoop {
			base = strings.TrimRight(strings.TrimSpace(cand.BaseURL), "/")
		}
		u := base + "/foundation-models"
		hdrs := map[string]string{"Authorization": "Bearer " + secret, "Accept": "application/json"}
		st, body, _, proof, err := executeHTTPProbe(ctx, clientFn, http.MethodGet, u, hdrs, nil, "", 5000, allowLoopback)
		if err != nil {
			lastErr, lastReq = err, "GET "+u
			if explicitLoop {
				break
			}
			continue
		}
		lastStatus, lastBody, lastReq, lastProof = st, body, "GET "+u, proof
		excerpt := redactSecretsInText(truncateExcerpt(body, 400), secret)
		low := strings.ToLower(body)
		if st == 200 && strings.Contains(body, "modelSummaries") {
			var br struct {
				ModelSummaries []json.RawMessage `json:"modelSummaries"`
			}
			_ = json.Unmarshal([]byte(body), &br)
			mc := len(br.ModelSummaries)
			return makeBuiltinOutcome(started, "bedrock_api_key", "ai-llm", "aws_bedrock", LivenessLive, "P0", fmt.Sprintf("Live AWS Bedrock API key (%d foundation models, region=%s)", mc, region), "GET "+u, st, excerpt, proof, map[string]any{"bedrock_models": mc, "region": region, "quota_note": fmt.Sprintf("Bedrock · %d models", mc)})
		}
		if st == 429 {
			return makeBuiltinOutcome(started, "bedrock_api_key", "ai-llm", "aws_bedrock", LivenessLimited, "P2", "AWS Bedrock API key rate/quota limited (HTTP 429)", "GET "+u, st, excerpt, proof, map[string]any{"region": region, "quota_note": "429 quota-limited", "billing_tier": "Rate-limited (HTTP 429)"})
		}
		if st == 401 || st == 403 {
			if strings.Contains(low, "must start with pre-defined prefix") || strings.Contains(low, "delimiter") || strings.Contains(low, "invalid api key format") {
				return makeBuiltinOutcome(started, "bedrock_api_key", "ai-llm", "aws_bedrock", LivenessRevoked, "P3", fmt.Sprintf("AWS Bedrock API key format invalid (HTTP %d)", st), "GET "+u, st, excerpt, nil, map[string]any{"region": region})
			}
			if strings.Contains(low, "accessdeniedexception") || strings.Contains(low, "access denied") || strings.Contains(low, "not authorized") {
				// Key authenticated; fall through to a runtime converse probe.
				if out, ok := verifyBedrockRuntimeConverse(ctx, started, secret, region, base, clientFn, allowLoopback); ok {
					return out
				}
				return makeBuiltinOutcome(started, "bedrock_api_key", "ai-llm", "aws_bedrock", LivenessLimited, "P2", fmt.Sprintf("AWS Bedrock API key authenticated but permission-restricted (region=%s)", region), "GET "+u, st, excerpt, proof, map[string]any{"region": region, "quota_note": "AccessDenied on foundation-models"})
			}
			// Short-term keys are region-bound: try the next candidate region before
			// concluding the key is invalid.
			if i < len(regions)-1 && !explicitLoop {
				continue
			}
			return makeBuiltinOutcome(started, "bedrock_api_key", "ai-llm", "aws_bedrock", LivenessRevoked, "P3", fmt.Sprintf("AWS Bedrock API key invalid/revoked (HTTP %d)", st), "GET "+u, st, excerpt, nil, map[string]any{"region": region})
		}
		return makeBuiltinOutcome(started, "bedrock_api_key", "ai-llm", "aws_bedrock", LivenessUnverified, "P2", fmt.Sprintf("Unexpected AWS Bedrock status HTTP %d (region=%s)", st, region), "GET "+u, st, excerpt, nil, nil)
	}
	if lastErr != nil {
		return makeBuiltinOutcome(started, "bedrock_api_key", "ai-llm", "aws_bedrock", LivenessUnreachable, "P2", "AWS Bedrock unreachable: "+lastErr.Error(), lastReq, 0, redactSecretsInText(lastErr.Error(), secret), nil, nil)
	}
	excerpt := redactSecretsInText(truncateExcerpt(lastBody, 400), secret)
	return makeBuiltinOutcome(started, "bedrock_api_key", "ai-llm", "aws_bedrock", LivenessUnverified, "P2", fmt.Sprintf("Unexpected AWS Bedrock status HTTP %d", lastStatus), lastReq, lastStatus, excerpt, lastProof, nil)
}

func verifyBedrockRuntimeConverse(ctx context.Context, started time.Time, secret, region, controlBase string, clientFn HTTPClientProvider, allowLoopback bool) (Outcome, bool) {
	base := "https://bedrock-runtime." + region + ".amazonaws.com"
	if strings.Contains(strings.ToLower(controlBase), "127.0.0.1") || strings.Contains(strings.ToLower(controlBase), "localhost") {
		base = strings.TrimRight(controlBase, "/")
	}
	u := base + "/model/amazon.nova-micro-v1:0/converse"
	payload := []byte(`{"messages":[{"role":"user","content":[{"text":"hi"}]}],"inferenceConfig":{"maxTokens":1}}`)
	hdrs := map[string]string{"Authorization": "Bearer " + secret, "Content-Type": "application/json"}
	st, body, _, proof, err := executeHTTPProbe(ctx, clientFn, http.MethodPost, u, hdrs, payload, "application/json", 10000, allowLoopback)
	if err != nil {
		return Outcome{}, false
	}
	excerpt := redactSecretsInText(truncateExcerpt(body, 400), secret)
	if st == 200 {
		return makeBuiltinOutcome(started, "bedrock_api_key", "ai-llm", "aws_bedrock", LivenessLive, "P0", fmt.Sprintf("Live AWS Bedrock API key (runtime converse 200, region=%s)", region), "POST "+u, st, excerpt, proof, map[string]any{"region": region, "probe_model": "amazon.nova-micro-v1:0", "quota_note": "Bedrock runtime live"}), true
	}
	if st == 429 {
		return makeBuiltinOutcome(started, "bedrock_api_key", "ai-llm", "aws_bedrock", LivenessLimited, "P2", fmt.Sprintf("AWS Bedrock runtime quota-limited (HTTP 429, region=%s)", region), "POST "+u, st, excerpt, proof, map[string]any{"region": region, "quota_note": "429 quota-limited"}), true
	}
	return Outcome{}, false
}

func containsString(list []string, v string) bool {
	for _, s := range list {
		if s == v {
			return true
		}
	}
	return false
}

// verifyOpenAICompatKey verifies an OpenAI-compatible provider key with a
// /models catalog probe followed by a minimal 1-token chat completion probe.
func verifyOpenAICompatKey(ctx context.Context, started time.Time, verifierKey, provider, label, modelsURL, chatURL, secret, preferredModel string, clientFn HTTPClientProvider, allowLoopback bool) Outcome {
	hdrs := map[string]string{"Authorization": "Bearer " + secret}
	st, body, _, proof, err := executeHTTPProbe(ctx, clientFn, http.MethodGet, modelsURL, hdrs, nil, "", 10000, allowLoopback)
	if err != nil {
		return makeBuiltinOutcome(started, verifierKey, "ai-llm", provider, LivenessUnreachable, "P2", label+" unreachable: "+err.Error(), "GET "+modelsURL, 0, redactSecretsInText(err.Error(), secret), nil, nil)
	}
	excerpt := redactSecretsInText(truncateExcerpt(body, 400), secret)
	if st == 401 || st == 403 {
		return makeBuiltinOutcome(started, verifierKey, "ai-llm", provider, LivenessRevoked, "P3", fmt.Sprintf("%s key invalid/revoked (HTTP %d)", label, st), "GET "+modelsURL, st, excerpt, nil, nil)
	}
	if st == 429 {
		return makeBuiltinOutcome(started, verifierKey, "ai-llm", provider, LivenessLimited, "P2", fmt.Sprintf("%s key rate/quota limited (HTTP 429)", label), "GET "+modelsURL, st, excerpt, nil, map[string]any{"quota_note": "429 quota-locked", "billing_tier": "Rate-limited (HTTP 429)"})
	}
	if st != 200 {
		return makeBuiltinOutcome(started, verifierKey, "ai-llm", provider, LivenessUnverified, "P2", fmt.Sprintf("Unexpected %s status HTTP %d", label, st), "GET "+modelsURL, st, excerpt, nil, nil)
	}

	var parsed struct {
		Data []struct {
			ID string `json:"id"`
		} `json:"data"`
		Models []struct {
			ID string `json:"id"`
		} `json:"models"`
	}
	_ = json.Unmarshal([]byte(body), &parsed)
	var ids []string
	for _, m := range parsed.Data {
		if strings.TrimSpace(m.ID) != "" {
			ids = append(ids, strings.TrimSpace(m.ID))
		}
	}
	for _, m := range parsed.Models {
		if strings.TrimSpace(m.ID) != "" {
			ids = append(ids, strings.TrimSpace(m.ID))
		}
	}
	modelCount := len(ids)
	qnote := fmt.Sprintf("%d models · live", modelCount)
	if modelCount == 0 {
		qnote = "models live"
	}

	probeModel := ""
	if preferredModel != "" {
		for _, id := range ids {
			if strings.EqualFold(id, preferredModel) {
				probeModel = id
				break
			}
		}
	}
	if probeModel == "" {
		for _, id := range ids {
			low := strings.ToLower(id)
			if strings.Contains(low, "embed") || strings.Contains(low, "rerank") || strings.Contains(low, "whisper") ||
				strings.Contains(low, "tts") || strings.Contains(low, "moderation") || strings.Contains(low, "guard") ||
				strings.Contains(low, "detector") || strings.Contains(low, "video") || strings.Contains(low, "cosmos") ||
				strings.Contains(low, "calibration") || strings.Contains(low, "nemoretriever") || strings.Contains(low, "ocr") ||
				strings.Contains(low, "parse") || strings.Contains(low, "transcrib") || strings.Contains(low, "image") {
				continue
			}
			probeModel = id
			break
		}
	}
	if probeModel == "" && preferredModel != "" && modelCount == 0 {
		probeModel = preferredModel
	}
	if modelCount > 0 && probeModel == "" && chatURL == "" {
		return makeBuiltinOutcome(started, verifierKey, "ai-llm", provider, LivenessLive, "P1", fmt.Sprintf("Live %s key confirmed (%d models)", label, modelCount), "GET "+modelsURL, st, excerpt, proof, map[string]any{"model_count": modelCount, "quota_note": qnote})
	}
	if chatURL == "" || probeModel == "" {
		return makeBuiltinOutcome(started, verifierKey, "ai-llm", provider, LivenessLive, "P1", fmt.Sprintf("Live %s key confirmed (%d models)", label, modelCount), "GET "+modelsURL, st, excerpt, proof, map[string]any{"model_count": modelCount, "quota_note": qnote})
	}

	chatReq, _ := json.Marshal(map[string]any{
		"model":      probeModel,
		"max_tokens": 1,
		"messages":   []map[string]string{{"role": "user", "content": "hi"}},
	})
	cst, cbody, _, cproof, cerr := executeHTTPProbe(ctx, clientFn, http.MethodPost, chatURL, hdrs, chatReq, "application/json", 10000, allowLoopback)
	if cerr != nil {
		return makeBuiltinOutcome(started, verifierKey, "ai-llm", provider, LivenessUnverified, "P2", fmt.Sprintf("%s models accepted (%d models) but chat probe failed: %s", label, modelCount, cerr.Error()), "POST "+chatURL, 0, redactSecretsInText(cerr.Error(), secret), nil, nil)
	}
	cexcerpt := redactSecretsInText(truncateExcerpt(cbody, 400), secret)
	clow := strings.ToLower(cbody)
	switch {
	case cst == 200:
		if cproof != nil {
			proof = cproof
		}
		return makeBuiltinOutcome(started, verifierKey, "ai-llm", provider, LivenessLive, "P1", fmt.Sprintf("Live %s key confirmed (%d models, %s chat 200)", label, modelCount, probeModel), "POST "+chatURL, cst, cexcerpt, proof, map[string]any{"model_count": modelCount, "probe_model": probeModel, "quota_note": qnote})
	case cst == 429:
		return makeBuiltinOutcome(started, verifierKey, "ai-llm", provider, LivenessLimited, "P2", fmt.Sprintf("%s key valid but rate/quota limited (HTTP 429)", label), "POST "+chatURL, cst, cexcerpt, proof, map[string]any{"model_count": modelCount, "probe_model": probeModel, "quota_note": "429 quota-locked", "billing_tier": "Rate-limited (HTTP 429)"})
	case cst == 402 || (cst == 403 && (strings.Contains(clow, "quota") || strings.Contains(clow, "billing") || strings.Contains(clow, "credit"))) ||
		strings.Contains(clow, "insufficient_quota") || strings.Contains(clow, "credit balance") || strings.Contains(clow, "quota exceeded"):
		return makeBuiltinOutcome(started, verifierKey, "ai-llm", provider, LivenessExhausted, "P3", fmt.Sprintf("%s key quota/credit exhausted", label), "POST "+chatURL, cst, cexcerpt, nil, map[string]any{"probe_model": probeModel, "quota_note": "quota exhausted", "billing_tier": "Quota exhausted"})
	case cst == 401 || cst == 403 || strings.Contains(clow, "invalid api key") || strings.Contains(clow, "incorrect api key") ||
		strings.Contains(clow, "api key not valid") || strings.Contains(clow, "authentication failed") || strings.Contains(clow, "invalid_api_key"):
		return makeBuiltinOutcome(started, verifierKey, "ai-llm", provider, LivenessRevoked, "P3", fmt.Sprintf("%s key rejected on chat probe (HTTP %d)", label, cst), "POST "+chatURL, cst, cexcerpt, nil, nil)
	case cst == 404 || (cst == 400 && (strings.Contains(clow, "model") || strings.Contains(clow, "not found"))):
		return makeBuiltinOutcome(started, verifierKey, "ai-llm", provider, LivenessLive, "P1", fmt.Sprintf("Live %s key confirmed (%d models; probe model unavailable)", label, modelCount), "GET "+modelsURL, st, excerpt, proof, map[string]any{"model_count": modelCount, "quota_note": qnote})
	}
	return makeBuiltinOutcome(started, verifierKey, "ai-llm", provider, LivenessUnverified, "P2", fmt.Sprintf("Unexpected %s chat status HTTP %d", label, cst), "POST "+chatURL, cst, cexcerpt, nil, map[string]any{"model_count": modelCount, "probe_model": probeModel})
}

func compatBase(cand CandidateContext, mustContain, fallback string) string {
	return selectEndpointBase(cand.BaseURL, mustContain, fallback)
}

func verifyPerplexityKey(ctx context.Context, cand CandidateContext, clientFn HTTPClientProvider, allowLoopback bool) Outcome {
	started := time.Now()
	if strings.TrimSpace(cand.Secret) == "" {
		return Outcome{}
	}
	base := compatBase(cand, "perplexity", "https://api.perplexity.ai")
	return verifyOpenAICompatKey(ctx, started, "perplexity_key", "perplexity", "Perplexity", base+"/v1/models", base+"/chat/completions", cand.Secret, "sonar", clientFn, allowLoopback)
}

func verifyFireworksKey(ctx context.Context, cand CandidateContext, clientFn HTTPClientProvider, allowLoopback bool) Outcome {
	started := time.Now()
	if strings.TrimSpace(cand.Secret) == "" {
		return Outcome{}
	}
	base := compatBase(cand, "fireworks", "https://api.fireworks.ai")
	return verifyOpenAICompatKey(ctx, started, "fireworks_key", "fireworks", "Fireworks AI", base+"/inference/v1/models", base+"/inference/v1/chat/completions", cand.Secret, "", clientFn, allowLoopback)
}

func verifyDeepInfraKey(ctx context.Context, cand CandidateContext, clientFn HTTPClientProvider, allowLoopback bool) Outcome {
	started := time.Now()
	if strings.TrimSpace(cand.Secret) == "" {
		return Outcome{}
	}
	base := compatBase(cand, "deepinfra", "https://api.deepinfra.com")
	return verifyOpenAICompatKey(ctx, started, "deepinfra_key", "deepinfra", "DeepInfra", base+"/v1/openai/models", base+"/v1/openai/chat/completions", cand.Secret, "", clientFn, allowLoopback)
}

func verifyCerebrasKey(ctx context.Context, cand CandidateContext, clientFn HTTPClientProvider, allowLoopback bool) Outcome {
	started := time.Now()
	if strings.TrimSpace(cand.Secret) == "" {
		return Outcome{}
	}
	base := compatBase(cand, "cerebras", "https://api.cerebras.ai")
	return verifyOpenAICompatKey(ctx, started, "cerebras_key", "cerebras", "Cerebras", base+"/v1/models", base+"/v1/chat/completions", cand.Secret, "", clientFn, allowLoopback)
}

func verifySambaNovaKey(ctx context.Context, cand CandidateContext, clientFn HTTPClientProvider, allowLoopback bool) Outcome {
	started := time.Now()
	if strings.TrimSpace(cand.Secret) == "" {
		return Outcome{}
	}
	base := compatBase(cand, "sambanova", "https://api.sambanova.ai")
	return verifyOpenAICompatKey(ctx, started, "sambanova_key", "sambanova", "SambaNova", base+"/v1/models", base+"/v1/chat/completions", cand.Secret, "Meta-Llama-3.3-70B-Instruct", clientFn, allowLoopback)
}

func verifyMoonshotKey(ctx context.Context, cand CandidateContext, clientFn HTTPClientProvider, allowLoopback bool) Outcome {
	started := time.Now()
	if strings.TrimSpace(cand.Secret) == "" {
		return Outcome{}
	}
	base := compatBase(cand, "moonshot", "https://api.moonshot.cn")
	return verifyOpenAICompatKey(ctx, started, "moonshot_key", "moonshot", "Moonshot", base+"/v1/models", base+"/v1/chat/completions", cand.Secret, "", clientFn, allowLoopback)
}

func verifyZhipuKey(ctx context.Context, cand CandidateContext, clientFn HTTPClientProvider, allowLoopback bool) Outcome {
	started := time.Now()
	if strings.TrimSpace(cand.Secret) == "" {
		return Outcome{}
	}
	base := compatBase(cand, "bigmodel", "https://open.bigmodel.cn")
	return verifyOpenAICompatKey(ctx, started, "zhipu_key", "zhipu", "Zhipu AI", base+"/api/paas/v4/models", base+"/api/paas/v4/chat/completions", cand.Secret, "", clientFn, allowLoopback)
}

func verifySiliconFlowKey(ctx context.Context, cand CandidateContext, clientFn HTTPClientProvider, allowLoopback bool) Outcome {
	started := time.Now()
	if strings.TrimSpace(cand.Secret) == "" {
		return Outcome{}
	}
	base := compatBase(cand, "siliconflow", "https://api.siliconflow.cn")
	return verifyOpenAICompatKey(ctx, started, "siliconflow_key", "siliconflow", "SiliconFlow", base+"/v1/models", base+"/v1/chat/completions", cand.Secret, "", clientFn, allowLoopback)
}

func verifyVolcengineKey(ctx context.Context, cand CandidateContext, clientFn HTTPClientProvider, allowLoopback bool) Outcome {
	started := time.Now()
	if strings.TrimSpace(cand.Secret) == "" {
		return Outcome{}
	}
	base := compatBase(cand, "volces", "https://ark.cn-beijing.volces.com")
	return verifyOpenAICompatKey(ctx, started, "volcengine_key", "volcengine", "Volcengine Ark", base+"/api/v3/models", base+"/api/v3/chat/completions", cand.Secret, "", clientFn, allowLoopback)
}

func verifyQianfanKey(ctx context.Context, cand CandidateContext, clientFn HTTPClientProvider, allowLoopback bool) Outcome {
	started := time.Now()
	if strings.TrimSpace(cand.Secret) == "" {
		return Outcome{}
	}
	base := compatBase(cand, "baidubce", "https://qianfan.baidubce.com")
	return verifyOpenAICompatKey(ctx, started, "qianfan_key", "qianfan", "Baidu Qianfan", base+"/v2/models", base+"/v2/chat/completions", cand.Secret, "", clientFn, allowLoopback)
}

func verifyMiniMaxKey(ctx context.Context, cand CandidateContext, clientFn HTTPClientProvider, allowLoopback bool) Outcome {
	started := time.Now()
	if strings.TrimSpace(cand.Secret) == "" {
		return Outcome{}
	}
	base := compatBase(cand, "minimax", "https://api.minimax.chat")
	return verifyOpenAICompatKey(ctx, started, "minimax_key", "minimax", "MiniMax", base+"/v1/models", base+"/v1/chat/completions", cand.Secret, "", clientFn, allowLoopback)
}

func verifyNVIDIAKey(ctx context.Context, cand CandidateContext, clientFn HTTPClientProvider, allowLoopback bool) Outcome {
	started := time.Now()
	if strings.TrimSpace(cand.Secret) == "" {
		return Outcome{}
	}
	base := compatBase(cand, "nvidia", "https://integrate.api.nvidia.com")
	return verifyOpenAICompatKey(ctx, started, "nvidia_key", "nvidia", "NVIDIA NIM", base+"/v1/models", base+"/v1/chat/completions", cand.Secret, "", clientFn, allowLoopback)
}

func verifyReplicateToken(ctx context.Context, cand CandidateContext, clientFn HTTPClientProvider, allowLoopback bool) Outcome {
	started := time.Now()
	if strings.TrimSpace(cand.Secret) == "" {
		return Outcome{}
	}
	base := selectEndpointBase(cand.BaseURL, "replicate", "https://api.replicate.com")
	u := base + "/v1/account"
	hdrs := map[string]string{"Authorization": "Bearer " + cand.Secret}
	st, body, _, proof, err := executeHTTPProbe(ctx, clientFn, http.MethodGet, u, hdrs, nil, "", 10000, allowLoopback)
	if err != nil {
		return makeBuiltinOutcome(started, "replicate_token", "ai-llm", "replicate", LivenessUnreachable, "P2", "Replicate unreachable: "+err.Error(), "GET "+u, 0, redactSecretsInText(err.Error(), cand.Secret), nil, nil)
	}
	excerpt := redactSecretsInText(truncateExcerpt(body, 400), cand.Secret)
	if st == 401 || st == 403 {
		return makeBuiltinOutcome(started, "replicate_token", "ai-llm", "replicate", LivenessRevoked, "P3", fmt.Sprintf("Replicate token invalid/revoked (HTTP %d)", st), "GET "+u, st, excerpt, nil, nil)
	}
	if st == 200 {
		var acct struct {
			Username string `json:"username"`
			Type     string `json:"type"`
		}
		_ = json.Unmarshal([]byte(body), &acct)
		qnote := firstNonEmpty(acct.Username, acct.Type, "live")
		return makeBuiltinOutcome(started, "replicate_token", "ai-llm", "replicate", LivenessLive, "P1", fmt.Sprintf("Live Replicate token (%s)", qnote), "GET "+u, st, excerpt, proof, map[string]any{"username": acct.Username, "quota_note": qnote})
	}
	return makeBuiltinOutcome(started, "replicate_token", "ai-llm", "replicate", LivenessUnverified, "P2", fmt.Sprintf("Unexpected Replicate status HTTP %d", st), "GET "+u, st, excerpt, nil, nil)
}

func verifyTavilyKey(ctx context.Context, cand CandidateContext, clientFn HTTPClientProvider, allowLoopback bool) Outcome {
	started := time.Now()
	if strings.TrimSpace(cand.Secret) == "" {
		return Outcome{}
	}
	base := selectEndpointBase(cand.BaseURL, "tavily", "https://api.tavily.com")
	u := base + "/usage"
	hdrs := map[string]string{"Authorization": "Bearer " + cand.Secret}
	st, body, _, proof, err := executeHTTPProbe(ctx, clientFn, http.MethodGet, u, hdrs, nil, "", 10000, allowLoopback)
	if err != nil {
		return makeBuiltinOutcome(started, "tavily_key", "ai-llm", "tavily", LivenessUnreachable, "P2", "Tavily unreachable: "+err.Error(), "GET "+u, 0, redactSecretsInText(err.Error(), cand.Secret), nil, nil)
	}
	excerpt := redactSecretsInText(truncateExcerpt(body, 400), cand.Secret)
	if st == 401 || st == 403 {
		return makeBuiltinOutcome(started, "tavily_key", "ai-llm", "tavily", LivenessRevoked, "P3", fmt.Sprintf("Tavily key invalid/revoked (HTTP %d)", st), "GET "+u, st, excerpt, nil, nil)
	}
	if st == 200 {
		return makeBuiltinOutcome(started, "tavily_key", "ai-llm", "tavily", LivenessLive, "P1", "Live Tavily API key confirmed via /usage", "GET "+u, st, excerpt, proof, map[string]any{"quota_note": "Tavily · live"})
	}
	return makeBuiltinOutcome(started, "tavily_key", "ai-llm", "tavily", LivenessUnverified, "P2", fmt.Sprintf("Unexpected Tavily status HTTP %d", st), "GET "+u, st, excerpt, nil, nil)
}

func verifyPineconeKey(ctx context.Context, cand CandidateContext, clientFn HTTPClientProvider, allowLoopback bool) Outcome {
	started := time.Now()
	if strings.TrimSpace(cand.Secret) == "" {
		return Outcome{}
	}
	base := selectEndpointBase(cand.BaseURL, "pinecone", "https://api.pinecone.io")
	u := base + "/indexes"
	hdrs := map[string]string{"Authorization": "Bearer " + cand.Secret, "X-Pinecone-API-Version": "2025-04"}
	st, body, _, proof, err := executeHTTPProbe(ctx, clientFn, http.MethodGet, u, hdrs, nil, "", 10000, allowLoopback)
	if err != nil {
		return makeBuiltinOutcome(started, "pinecone_key", "ai-llm", "pinecone", LivenessUnreachable, "P2", "Pinecone unreachable: "+err.Error(), "GET "+u, 0, redactSecretsInText(err.Error(), cand.Secret), nil, nil)
	}
	excerpt := redactSecretsInText(truncateExcerpt(body, 400), cand.Secret)
	if st == 401 || st == 403 {
		return makeBuiltinOutcome(started, "pinecone_key", "ai-llm", "pinecone", LivenessRevoked, "P3", fmt.Sprintf("Pinecone key invalid/revoked (HTTP %d)", st), "GET "+u, st, excerpt, nil, nil)
	}
	if st == 200 {
		var parsed struct {
			Indexes []json.RawMessage `json:"indexes"`
		}
		_ = json.Unmarshal([]byte(body), &parsed)
		return makeBuiltinOutcome(started, "pinecone_key", "ai-llm", "pinecone", LivenessLive, "P1", fmt.Sprintf("Live Pinecone API key (%d indexes)", len(parsed.Indexes)), "GET "+u, st, excerpt, proof, map[string]any{"index_count": len(parsed.Indexes), "quota_note": fmt.Sprintf("%d indexes", len(parsed.Indexes))})
	}
	return makeBuiltinOutcome(started, "pinecone_key", "ai-llm", "pinecone", LivenessUnverified, "P2", fmt.Sprintf("Unexpected Pinecone status HTTP %d", st), "GET "+u, st, excerpt, nil, nil)
}

func verifyGoogleAccessToken(ctx context.Context, cand CandidateContext, clientFn HTTPClientProvider, allowLoopback bool) Outcome {
	started := time.Now()
	secret := strings.TrimSpace(cand.Secret)
	if secret == "" {
		return Outcome{}
	}
	base := selectEndpointBase(cand.BaseURL, "googleapis", "https://oauth2.googleapis.com")
	if strings.HasPrefix(secret, "1//") {
		tokenURL := base + "/token"
		form := url.Values{}
		form.Set("grant_type", "refresh_token")
		form.Set("refresh_token", secret)
		st, body, _, proof, err := executeHTTPProbe(ctx, clientFn, http.MethodPost, tokenURL, map[string]string{}, []byte(form.Encode()), "application/x-www-form-urlencoded", 10000, allowLoopback)
		if err != nil {
			return makeBuiltinOutcome(started, "google_access_token", "cloud-iam", "google_oauth", LivenessUnreachable, "P2", "Google token refresh failed: "+err.Error(), "POST "+tokenURL, 0, redactSecretsInText(err.Error(), secret), nil, nil)
		}
		excerpt := redactSecretsInText(truncateExcerpt(body, 400), secret)
		if st == 200 && strings.Contains(body, `"access_token"`) {
			return makeBuiltinOutcome(started, "google_access_token", "cloud-iam", "google_oauth", LivenessLive, "P1", "Live Google OAuth refresh token confirmed", "POST "+tokenURL, st, excerpt, proof, map[string]any{"quota_note": "OAuth token live"})
		}
		if st == 400 || st == 401 || st == 403 {
			return makeBuiltinOutcome(started, "google_access_token", "cloud-iam", "google_oauth", LivenessRevoked, "P3", fmt.Sprintf("Google OAuth refresh token invalid/revoked (HTTP %d)", st), "POST "+tokenURL, st, excerpt, nil, nil)
		}
		return makeBuiltinOutcome(started, "google_access_token", "cloud-iam", "google_oauth", LivenessUnverified, "P2", fmt.Sprintf("Unexpected Google OAuth status HTTP %d", st), "POST "+tokenURL, st, excerpt, nil, nil)
	}
	tokenURL := base + "/tokeninfo?access_token=" + url.QueryEscape(secret)
	st, body, _, proof, err := executeHTTPProbe(ctx, clientFn, http.MethodGet, tokenURL, nil, nil, "", 10000, allowLoopback)
	if err != nil {
		return makeBuiltinOutcome(started, "google_access_token", "cloud-iam", "google_oauth", LivenessUnreachable, "P2", "Google tokeninfo unreachable: "+err.Error(), "GET "+tokenURL, 0, redactSecretsInText(err.Error(), secret), nil, nil)
	}
	excerpt := redactSecretsInText(truncateExcerpt(body, 400), secret)
	if st == 200 {
		var info struct {
			ExpiresIn json.Number `json:"expires_in"`
			Scope     string      `json:"scope"`
			Audience  string      `json:"aud"`
		}
		_ = json.Unmarshal([]byte(body), &info)
		qnote := firstNonEmpty(info.Scope, info.Audience, "token info valid")
		return makeBuiltinOutcome(started, "google_access_token", "cloud-iam", "google_oauth", LivenessLive, "P1", "Live Google OAuth access token confirmed via tokeninfo", "GET "+tokenURL, st, excerpt, proof, map[string]any{"scope": info.Scope, "audience": info.Audience, "quota_note": qnote})
	}
	if st == 400 || st == 401 || st == 403 {
		return makeBuiltinOutcome(started, "google_access_token", "cloud-iam", "google_oauth", LivenessRevoked, "P3", fmt.Sprintf("Google OAuth access token invalid/expired (HTTP %d)", st), "GET "+tokenURL, st, excerpt, nil, nil)
	}
	return makeBuiltinOutcome(started, "google_access_token", "cloud-iam", "google_oauth", LivenessUnverified, "P2", fmt.Sprintf("Unexpected Google tokeninfo status HTTP %d", st), "GET "+tokenURL, st, excerpt, nil, nil)
}

func verifyCloudflareToken(ctx context.Context, cand CandidateContext, clientFn HTTPClientProvider, allowLoopback bool) Outcome {
	started := time.Now()
	if strings.TrimSpace(cand.Secret) == "" {
		return Outcome{}
	}
	base := selectEndpointBase(cand.BaseURL, "cloudflare", "https://api.cloudflare.com")
	u := base + "/client/v4/user/tokens/verify"
	hdrs := map[string]string{"Authorization": "Bearer " + cand.Secret}
	st, body, _, proof, err := executeHTTPProbe(ctx, clientFn, http.MethodGet, u, hdrs, nil, "", 10000, allowLoopback)
	if err != nil {
		return makeBuiltinOutcome(started, "cloudflare_token", "cloud-iam", "cloudflare", LivenessUnreachable, "P2", "Cloudflare unreachable: "+err.Error(), "GET "+u, 0, redactSecretsInText(err.Error(), cand.Secret), nil, nil)
	}
	excerpt := redactSecretsInText(truncateExcerpt(body, 400), cand.Secret)
	if st == 200 && strings.Contains(body, `"success":true`) {
		return makeBuiltinOutcome(started, "cloudflare_token", "cloud-iam", "cloudflare", LivenessLive, "P1", "Live Cloudflare API token confirmed", "GET "+u, st, excerpt, proof, map[string]any{"quota_note": "Cloudflare token active"})
	}
	if st == 401 || st == 403 || (st == 400 && strings.Contains(strings.ToLower(body), "invalid api token")) {
		return makeBuiltinOutcome(started, "cloudflare_token", "cloud-iam", "cloudflare", LivenessRevoked, "P3", fmt.Sprintf("Cloudflare API token invalid/revoked (HTTP %d)", st), "GET "+u, st, excerpt, nil, nil)
	}
	return makeBuiltinOutcome(started, "cloudflare_token", "cloud-iam", "cloudflare", LivenessUnverified, "P2", fmt.Sprintf("Unexpected Cloudflare status HTTP %d", st), "GET "+u, st, excerpt, nil, nil)
}

func verifyDigitalOceanToken(ctx context.Context, cand CandidateContext, clientFn HTTPClientProvider, allowLoopback bool) Outcome {
	started := time.Now()
	if strings.TrimSpace(cand.Secret) == "" {
		return Outcome{}
	}
	base := selectEndpointBase(cand.BaseURL, "digitalocean", "https://api.digitalocean.com")
	u := base + "/v2/account"
	hdrs := map[string]string{"Authorization": "Bearer " + cand.Secret}
	st, body, _, proof, err := executeHTTPProbe(ctx, clientFn, http.MethodGet, u, hdrs, nil, "", 10000, allowLoopback)
	if err != nil {
		return makeBuiltinOutcome(started, "digitalocean_token", "cloud-iam", "digitalocean", LivenessUnreachable, "P2", "DigitalOcean unreachable: "+err.Error(), "GET "+u, 0, redactSecretsInText(err.Error(), cand.Secret), nil, nil)
	}
	excerpt := redactSecretsInText(truncateExcerpt(body, 400), cand.Secret)
	if st == 200 {
		var acct struct {
			Account struct {
				Email  string `json:"email"`
				Status string `json:"status"`
			} `json:"account"`
		}
		_ = json.Unmarshal([]byte(body), &acct)
		return makeBuiltinOutcome(started, "digitalocean_token", "cloud-iam", "digitalocean", LivenessLive, "P1", fmt.Sprintf("Live DigitalOcean token (%s)", firstNonEmpty(acct.Account.Email, acct.Account.Status, "account")), "GET "+u, st, excerpt, proof, map[string]any{"email": acct.Account.Email, "quota_note": firstNonEmpty(acct.Account.Email, "account live")})
	}
	if st == 401 || st == 403 {
		return makeBuiltinOutcome(started, "digitalocean_token", "cloud-iam", "digitalocean", LivenessRevoked, "P3", fmt.Sprintf("DigitalOcean token invalid/revoked (HTTP %d)", st), "GET "+u, st, excerpt, nil, nil)
	}
	return makeBuiltinOutcome(started, "digitalocean_token", "cloud-iam", "digitalocean", LivenessUnverified, "P2", fmt.Sprintf("Unexpected DigitalOcean status HTTP %d", st), "GET "+u, st, excerpt, nil, nil)
}

func verifySendGridKey(ctx context.Context, cand CandidateContext, clientFn HTTPClientProvider, allowLoopback bool) Outcome {
	started := time.Now()
	if strings.TrimSpace(cand.Secret) == "" {
		return Outcome{}
	}
	base := selectEndpointBase(cand.BaseURL, "sendgrid", "https://api.sendgrid.com")
	u := base + "/v3/scopes"
	hdrs := map[string]string{"Authorization": "Bearer " + cand.Secret}
	st, body, _, proof, err := executeHTTPProbe(ctx, clientFn, http.MethodGet, u, hdrs, nil, "", 10000, allowLoopback)
	if err != nil {
		return makeBuiltinOutcome(started, "sendgrid_key", "cloud-iam", "sendgrid", LivenessUnreachable, "P2", "SendGrid unreachable: "+err.Error(), "GET "+u, 0, redactSecretsInText(err.Error(), cand.Secret), nil, nil)
	}
	excerpt := redactSecretsInText(truncateExcerpt(body, 400), cand.Secret)
	if st == 200 {
		return makeBuiltinOutcome(started, "sendgrid_key", "cloud-iam", "sendgrid", LivenessLive, "P1", "Live SendGrid API key confirmed via /v3/scopes", "GET "+u, st, excerpt, proof, map[string]any{"quota_note": "SendGrid live"})
	}
	if st == 401 || st == 403 {
		return makeBuiltinOutcome(started, "sendgrid_key", "cloud-iam", "sendgrid", LivenessRevoked, "P3", fmt.Sprintf("SendGrid key invalid/revoked (HTTP %d)", st), "GET "+u, st, excerpt, nil, nil)
	}
	return makeBuiltinOutcome(started, "sendgrid_key", "cloud-iam", "sendgrid", LivenessUnverified, "P2", fmt.Sprintf("Unexpected SendGrid status HTTP %d", st), "GET "+u, st, excerpt, nil, nil)
}

func verifySentryToken(ctx context.Context, cand CandidateContext, clientFn HTTPClientProvider, allowLoopback bool) Outcome {
	started := time.Now()
	if strings.TrimSpace(cand.Secret) == "" {
		return Outcome{}
	}
	base := selectEndpointBase(cand.BaseURL, "sentry", "https://sentry.io")
	u := base + "/api/0/"
	hdrs := map[string]string{"Authorization": "Bearer " + cand.Secret}
	st, body, _, proof, err := executeHTTPProbe(ctx, clientFn, http.MethodGet, u, hdrs, nil, "", 10000, allowLoopback)
	if err != nil {
		return makeBuiltinOutcome(started, "sentry_token", "cloud-iam", "sentry", LivenessUnreachable, "P2", "Sentry unreachable: "+err.Error(), "GET "+u, 0, redactSecretsInText(err.Error(), cand.Secret), nil, nil)
	}
	excerpt := redactSecretsInText(truncateExcerpt(body, 400), cand.Secret)
	if st == 200 {
		return makeBuiltinOutcome(started, "sentry_token", "cloud-iam", "sentry", LivenessLive, "P1", "Live Sentry auth token confirmed via /api/0/", "GET "+u, st, excerpt, proof, map[string]any{"quota_note": "Sentry token live"})
	}
	if st == 401 || st == 403 {
		return makeBuiltinOutcome(started, "sentry_token", "cloud-iam", "sentry", LivenessRevoked, "P3", fmt.Sprintf("Sentry token invalid/revoked (HTTP %d)", st), "GET "+u, st, excerpt, nil, nil)
	}
	return makeBuiltinOutcome(started, "sentry_token", "cloud-iam", "sentry", LivenessUnverified, "P2", fmt.Sprintf("Unexpected Sentry status HTTP %d", st), "GET "+u, st, excerpt, nil, nil)
}

func verifyNPMToken(ctx context.Context, cand CandidateContext, clientFn HTTPClientProvider, allowLoopback bool) Outcome {
	started := time.Now()
	if strings.TrimSpace(cand.Secret) == "" {
		return Outcome{}
	}
	base := selectEndpointBase(cand.BaseURL, "npmjs", "https://registry.npmjs.org")
	u := base + "/-/whoami"
	hdrs := map[string]string{"Authorization": "Bearer " + cand.Secret}
	st, body, _, proof, err := executeHTTPProbe(ctx, clientFn, http.MethodGet, u, hdrs, nil, "", 10000, allowLoopback)
	if err != nil {
		return makeBuiltinOutcome(started, "npm_token", "cloud-iam", "npm", LivenessUnreachable, "P2", "npm registry unreachable: "+err.Error(), "GET "+u, 0, redactSecretsInText(err.Error(), cand.Secret), nil, nil)
	}
	excerpt := redactSecretsInText(truncateExcerpt(body, 400), cand.Secret)
	if st == 200 {
		var who struct {
			Username string `json:"username"`
		}
		_ = json.Unmarshal([]byte(body), &who)
		qnote := firstNonEmpty(who.Username, "npm token live")
		return makeBuiltinOutcome(started, "npm_token", "cloud-iam", "npm", LivenessLive, "P1", fmt.Sprintf("Live npm access token (%s)", qnote), "GET "+u, st, excerpt, proof, map[string]any{"username": who.Username, "quota_note": qnote})
	}
	if st == 401 || st == 403 {
		return makeBuiltinOutcome(started, "npm_token", "cloud-iam", "npm", LivenessRevoked, "P3", fmt.Sprintf("npm token invalid/revoked (HTTP %d)", st), "GET "+u, st, excerpt, nil, nil)
	}
	return makeBuiltinOutcome(started, "npm_token", "cloud-iam", "npm", LivenessUnverified, "P2", fmt.Sprintf("Unexpected npm status HTTP %d", st), "GET "+u, st, excerpt, nil, nil)
}

// verifyAlibabaCloudKey signs an Alibaba Cloud RPC GetCallerIdentity request
// with HMAC-SHA1 when both AccessKeyId and Secret are available.
func verifyAlibabaCloudKey(ctx context.Context, cand CandidateContext, clientFn HTTPClientProvider, allowLoopback bool) Outcome {
	started := time.Now()
	accessKeyID := strings.TrimSpace(cand.Secret)
	secret := strings.TrimSpace(cand.Secondary)
	if accessKeyID == "" {
		return Outcome{}
	}
	if secret == "" {
		return makeBuiltinOutcome(started, "alibaba_cloud_key", "cloud-iam", "alibaba_cloud", LivenessUnverified, "P2", "Alibaba Cloud AccessKeyId found without companion AccessKeySecret; cannot sign STS request", "STS GetCallerIdentity", 0, "", nil, nil)
	}
	base := selectEndpointBase(cand.BaseURL, "aliyuncs", "https://sts.aliyuncs.com")
	timestamp := time.Now().UTC().Format("2006-01-02T15:04:05Z")
	params := map[string]string{
		"Action":           "GetCallerIdentity",
		"Version":          "2015-04-01",
		"Format":           "JSON",
		"AccessKeyId":      accessKeyID,
		"SignatureMethod":  "HMAC-SHA1",
		"SignatureVersion": "1.0",
		"SignatureNonce":   fmt.Sprintf("%d", time.Now().UnixNano()),
		"Timestamp":        timestamp,
	}
	query := alibabaCanonicalQuery(params)
	stringToSign := "GET&%2F&" + alibabaPercentEncode(query)
	sig := alibabaHMACSHA1(secret+"&", stringToSign)
	u := base + "/?Signature=" + url.QueryEscape(sig) + "&" + query
	st, body, _, proof, err := executeHTTPProbe(ctx, clientFn, http.MethodGet, u, map[string]string{"Accept": "application/json"}, nil, "", 10000, allowLoopback)
	if err != nil {
		return makeBuiltinOutcome(started, "alibaba_cloud_key", "cloud-iam", "alibaba_cloud", LivenessUnreachable, "P2", "Alibaba Cloud STS unreachable: "+err.Error(), "GET "+base+"/?Action=GetCallerIdentity", 0, redactSecretsInText(err.Error(), accessKeyID, secret), nil, nil)
	}
	excerpt := redactSecretsInText(truncateExcerpt(body, 400), accessKeyID, secret)
	low := strings.ToLower(body)
	if st == 200 && (strings.Contains(body, "AccountId") || strings.Contains(body, "Arn") || strings.Contains(body, "RequestId")) && !strings.Contains(low, "invalidaccesskeyid") {
		var parsed struct {
			AccountID string `json:"AccountId"`
			Arn       string `json:"Arn"`
			RequestID string `json:"RequestId"`
		}
		_ = json.Unmarshal([]byte(body), &parsed)
		if parsed.Arn != "" || parsed.AccountID != "" {
			return makeBuiltinOutcome(started, "alibaba_cloud_key", "cloud-iam", "alibaba_cloud", LivenessLive, "P0", fmt.Sprintf("Live Alibaba Cloud AccessKey confirmed (%s)", firstNonEmpty(parsed.Arn, parsed.AccountID)), "GET "+base+"/?Action=GetCallerIdentity", st, excerpt, proof, map[string]any{"account_id": parsed.AccountID, "arn": parsed.Arn, "quota_note": firstNonEmpty(parsed.AccountID, "Alibaba Cloud STS live")})
		}
	}
	if st == 400 || st == 401 || st == 403 || strings.Contains(low, "invalidaccesskeyid") || strings.Contains(low, "signaturedoesnotmatch") || strings.Contains(low, "incompletesignature") {
		return makeBuiltinOutcome(started, "alibaba_cloud_key", "cloud-iam", "alibaba_cloud", LivenessRevoked, "P3", fmt.Sprintf("Alibaba Cloud AccessKey invalid/revoked (HTTP %d)", st), "GET "+base+"/?Action=GetCallerIdentity", st, excerpt, nil, nil)
	}
	return makeBuiltinOutcome(started, "alibaba_cloud_key", "cloud-iam", "alibaba_cloud", LivenessUnverified, "P2", fmt.Sprintf("Unexpected Alibaba Cloud STS status HTTP %d", st), "GET "+base+"/?Action=GetCallerIdentity", st, excerpt, nil, nil)
}

func alibabaPercentEncode(s string) string {
	enc := url.QueryEscape(s)
	enc = strings.ReplaceAll(enc, "+", "%20")
	enc = strings.ReplaceAll(enc, "*", "%2A")
	enc = strings.ReplaceAll(enc, "%7E", "~")
	return enc
}

func alibabaCanonicalQuery(params map[string]string) string {
	keys := make([]string, 0, len(params))
	for k := range params {
		keys = append(keys, k)
	}
	// Insertion sort keeps this dependency-free.
	for i := 1; i < len(keys); i++ {
		for j := i; j > 0 && keys[j] < keys[j-1]; j-- {
			keys[j], keys[j-1] = keys[j-1], keys[j]
		}
	}
	parts := make([]string, 0, len(keys))
	for _, k := range keys {
		parts = append(parts, alibabaPercentEncode(k)+"="+alibabaPercentEncode(params[k]))
	}
	return strings.Join(parts, "&")
}

// fallbackToAIStudio runs the AI Studio (Gemini API) probe for an AQ. key that
// turned out to be bound to the Gemini API rather than Vertex Express. It keeps
// the original Vertex attempt note in metadata for auditability.
func fallbackToAIStudio(ctx context.Context, cand CandidateContext, clientFn HTTPClientProvider, allowLoopback bool, note string) (Outcome, bool) {
	studio := cand
	// Force the AI Studio host unless this is a loopback test server: an
	// aiplatform BaseURL contains "googleapis" and would otherwise be reused by
	// verifyGeminiKey's host matcher.
	if !(allowLoopback && isLoopbackCandidate(cand)) {
		studio.BaseURL = ""
	}
	out := verifyGeminiKey(ctx, studio, clientFn, allowLoopback)
	if out.Matched && (out.Liveness == LivenessLive || out.Liveness == LivenessLimited || out.Liveness == LivenessUnverified) {
		if out.Metadata == nil {
			out.Metadata = map[string]any{}
		}
		out.Metadata["adaptive_fallback"] = note
		out.VerifierKey = "gemini_key"
		out.Provider = "aistudio"
		return out, true
	}
	return out, false
}
