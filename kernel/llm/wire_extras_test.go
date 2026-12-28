package llm

import (
	"encoding/json"
	"testing"
)

func TestOpenAIRequestMaxCompletionTokensField(t *testing.T) {
	req := Request{Model: "m", Messages: []Message{NewTextMessage(RoleUser, "hi")}, MaxTokens: 123, MaxTokensField: "max_completion_tokens"}
	b, err := buildOpenAIRequest(req)
	if err != nil {
		t.Fatal(err)
	}
	var m map[string]any
	_ = json.Unmarshal(b, &m)
	if _, ok := m["max_tokens"]; ok {
		t.Fatalf("max_tokens should be omitted when using max_completion_tokens: %s", b)
	}
	if int(m["max_completion_tokens"].(float64)) != 123 {
		t.Fatalf("max_completion_tokens missing: %s", b)
	}
	// Default stays max_tokens.
	req.MaxTokensField = ""
	b, _ = buildOpenAIRequest(req)
	m = map[string]any{}
	_ = json.Unmarshal(b, &m)
	if int(m["max_tokens"].(float64)) != 123 {
		t.Fatalf("default max_tokens missing: %s", b)
	}
	if _, ok := m["max_completion_tokens"]; ok {
		t.Fatalf("max_completion_tokens should be omitted by default: %s", b)
	}
}

func TestAnthropicThinkingAndEffort(t *testing.T) {
	req := Request{Model: "c", Messages: []Message{NewTextMessage(RoleUser, "hi")}, MaxTokens: 4096, ThinkingType: "enabled"}
	b, err := buildAnthropicRequest(req)
	if err != nil {
		t.Fatal(err)
	}
	var m map[string]any
	_ = json.Unmarshal(b, &m)
	th, ok := m["thinking"].(map[string]any)
	if !ok || th["type"] != "enabled" {
		t.Fatalf("thinking not sent: %s", b)
	}
	if int(th["budget_tokens"].(float64)) != 3072 {
		t.Fatalf("unexpected thinking budget: %s", b)
	}
	req.ThinkingType = "disabled"
	req.ReasoningEffort = "high"
	b, _ = buildAnthropicRequest(req)
	m = map[string]any{}
	_ = json.Unmarshal(b, &m)
	if m["thinking"].(map[string]any)["type"] != "disabled" {
		t.Fatalf("thinking disabled not sent: %s", b)
	}
	oc, ok := m["output_config"].(map[string]any)
	if !ok || oc["effort"] != "high" {
		t.Fatalf("output_config effort not sent: %s", b)
	}
	// Empty fields are omitted.
	req2 := Request{Model: "c", Messages: []Message{NewTextMessage(RoleUser, "hi")}, MaxTokens: 100}
	b, _ = buildAnthropicRequest(req2)
	m = map[string]any{}
	_ = json.Unmarshal(b, &m)
	if _, ok := m["thinking"]; ok {
		t.Fatalf("thinking should be omitted when empty: %s", b)
	}
	if _, ok := m["output_config"]; ok {
		t.Fatalf("output_config should be omitted when effort empty: %s", b)
	}
}

func TestPurposeTag(t *testing.T) {
	ctx := WithPurpose(t.Context(), "compaction")
	if got := PurposeFrom(ctx); got != "compaction" {
		t.Fatalf("PurposeFrom=%q", got)
	}
	if PurposeFrom(nil) != "" {
		t.Fatal("nil ctx must return empty")
	}
}
