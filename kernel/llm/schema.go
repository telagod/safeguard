package llm

import "strings"

// nonEmptyJSON returns "{}" for empty tool-call arguments so the wire always
// carries a JSON object.
func nonEmptyJSON(s string) string {
	if strings.TrimSpace(s) == "" {
		return "{}"
	}
	return s
}

// normalizeOpenAIStop maps OpenAI finish_reason values (and common aliases)
// onto this package's StopReason.
func normalizeOpenAIStop(r string) StopReason {
	switch r {
	case "tool_calls", "function_call":
		return StopToolUse
	case "length", "max_tokens":
		return StopMaxTokens
	case "stop", "end_turn":
		return StopEndTurn
	default:
		return StopOther
	}
}

// sanitizeAnthropicSchema strips root-level JSON-Schema combinators that the
// Anthropic Messages API rejects and ensures the schema looks like an object.
func sanitizeAnthropicSchema(schema map[string]any) map[string]any {
	if schema == nil {
		return nil
	}
	out := make(map[string]any, len(schema))
	for k, v := range schema {
		switch k {
		case "oneOf", "anyOf", "allOf":
			continue
		}
		out[k] = v
	}
	if _, hasType := out["type"]; !hasType {
		out["type"] = "object"
	}
	if _, hasProps := out["properties"]; !hasProps {
		out["properties"] = map[string]any{}
	}
	return out
}
