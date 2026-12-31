package llm

import "testing"

func TestOpenAIBuildParamsOmitsMaxTokensWhenZero(t *testing.T) {
	p := &openaiProvider{cfg: ProviderConfig{MaxTokens: 0, Model: "deepseek-v4"}}
	params, _, err := p.buildParams(Request{Model: "deepseek-v4", Messages: []Message{NewTextMessage(RoleUser, "hi")}})
	if err != nil {
		t.Fatal(err)
	}
	if params.MaxTokens.Valid() || params.MaxCompletionTokens.Valid() {
		t.Fatalf("expected max_tokens omitted when unset (0), got %v / %v", params.MaxTokens, params.MaxCompletionTokens)
	}
	p2 := &openaiProvider{cfg: ProviderConfig{MaxTokens: 128000, Model: "m"}}
	p2Params, _, _ := p2.buildParams(Request{Model: "m", Messages: []Message{NewTextMessage(RoleUser, "hi")}})
	if !p2Params.MaxTokens.Valid() {
		t.Fatal("explicit MaxTokens=128000 must still be sent")
	}
}

func TestParseHTTPErrorRetryAfter(t *testing.T) {
	e := parseHTTPError(429, []byte(`{"error":{"message":"rate limited","type":"rate_limit_error"}}`), "37")
	if e.RetryAfter.Seconds() != 37 {
		t.Fatalf("expected RetryAfter 37s, got %v", e.RetryAfter)
	}
	if !e.Retryable {
		t.Fatal("429 must be retryable")
	}
}
