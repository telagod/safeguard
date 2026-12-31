package llm

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"strings"
	"time"
)

// Format selects the HTTP wire protocol spoken to the model endpoint.
type Format string

const (
	FormatOpenAI          Format = "openai"
	FormatAnthropic       Format = "anthropic"
	FormatOpenAIResponses Format = "openai-responses"
)

// ProviderConfig configures an OpenAI-compatible or Anthropic Messages provider.
type ProviderConfig struct {
	Format      Format
	BaseURL     string // base URL, e.g. https://api.deepseek.com/v1 or https://api.anthropic.com
	APIKey      string
	Model       string
	Headers     map[string]string // extra static headers (e.g. OpenRouter HTTP-Referer)
	HTTPClient  *http.Client
	IdleTimeout time.Duration // max time between streamed events; default 120s
	MaxTokens   int           // default max_tokens if Request.MaxTokens is 0 (0 = omit field for OpenAI; Anthropic fallback only)
	Temperature *float64
	// ReasoningEffort, ThinkingType, ThinkingBudget and MaxTokensField are
	// request defaults applied when the caller leaves them empty.
	ReasoningEffort string
	ThinkingType    string
	ThinkingBudget  int
	MaxTokensField  string
	// PromptCacheKey is an optional sticky routing / prompt-cache hint for OpenAI-compatible gateways.
	PromptCacheKey string
	// SessionHeaderKey/SessionHeaderValue pin a stable per-run session header.
	SessionHeaderKey   string
	SessionHeaderValue string
	// MaxRetries applies transport/5xx/429 retries at the provider level.
	// Default 0 (caller / retry wrapper owns retry policy).
	MaxRetries     int
	IdleTimeoutSec float64 // alternative to IdleTimeout for external config
}

// NewProvider builds a streaming Provider for cfg.Format, backed by the
// official OpenAI (openai-go) and Anthropic (anthropic-sdk-go) SDKs.
func NewProvider(cfg ProviderConfig) (Provider, error) {
	if cfg.IdleTimeout <= 0 {
		if cfg.IdleTimeoutSec > 0 {
			cfg.IdleTimeout = time.Duration(cfg.IdleTimeoutSec * float64(time.Second))
		} else {
			cfg.IdleTimeout = 120 * time.Second
		}
	}
	switch cfg.Format {
	case FormatOpenAI, FormatOpenAIResponses:
		if strings.TrimSpace(cfg.Model) == "" {
			return nil, errors.New("llm model is required")
		}
		base := strings.TrimRight(strings.TrimSpace(cfg.BaseURL), "/")
		// Tolerate callers passing the full .../chat/completions URL.
		base = strings.TrimSuffix(base, "/chat/completions")
		base = strings.TrimSuffix(base, "/responses")
		if base == "" {
			base = "https://api.openai.com/v1"
		}
		cfg.BaseURL = base
		cfg.HTTPClient = HTTPClient(cfg.HTTPClient)
		if cfg.Format == FormatOpenAIResponses {
			return newOpenAIResponsesProvider(cfg)
		}
		return newOpenAIProvider(cfg)
	case FormatAnthropic:
		if strings.TrimSpace(cfg.Model) == "" {
			return nil, errors.New("llm model is required")
		}
		base := strings.TrimRight(strings.TrimSpace(cfg.BaseURL), "/")
		base = strings.TrimSuffix(base, "/v1/messages")
		if base == "" {
			base = "https://api.anthropic.com"
		}
		cfg.BaseURL = base
		cfg.HTTPClient = HTTPClient(cfg.HTTPClient)
		return newAnthropicProvider(cfg)
	default:
		return nil, fmt.Errorf("unsupported llm format %q", cfg.Format)
	}
}

func isRetryableTransport(err error) bool {
	if errors.Is(err, context.Canceled) {
		return false
	}
	return true // deadline exceeded, EOF, reset -> retryable transport failure
}

func parseHTTPError(status int, raw []byte, retryAfter string) *Error {
	msg := strings.TrimSpace(string(raw))
	typ := ""
	var payload struct {
		Error struct {
			Message string `json:"message"`
			Type    string `json:"type"`
			Code    any    `json:"code"`
		} `json:"error"`
	}
	if json.Unmarshal(raw, &payload) == nil && payload.Error.Message != "" {
		msg = payload.Error.Message
		typ = payload.Error.Type
	} else {
		var aerr struct {
			Message string `json:"message"`
			Type    string `json:"type"`
		}
		if json.Unmarshal(raw, &aerr) == nil && aerr.Message != "" {
			msg = aerr.Message
			typ = aerr.Type
		}
	}
	lower := strings.ToLower(string(raw))
	ctxExceeded := strings.Contains(lower, "context length") ||
		strings.Contains(lower, "maximum context") ||
		strings.Contains(lower, "context_length_exceeded") ||
		strings.Contains(lower, "context window") ||
		strings.Contains(lower, "prompt is too long") ||
		strings.Contains(lower, "input is too long") ||
		(status == 413)
	retryable := status == 408 || status == 409 || status == 429 || status >= 500
	return &Error{
		Type:            typ,
		StatusCode:      status,
		Message:         fmt.Sprintf("HTTP %d: %s", status, msg),
		Body:            string(raw),
		Retryable:       retryable,
		ContextExceeded: ctxExceeded,
		RetryAfter:      RetryAfterFromHeader(retryAfter),
	}
}

// RetryAfterFromHeader parses a numeric or HTTP-date Retry-After header.
func RetryAfterFromHeader(raw string) time.Duration {
	raw = strings.TrimSpace(raw)
	if raw == "" {
		return 0
	}
	if secs := parseIntHeader(raw); secs >= 0 {
		return time.Duration(secs) * time.Second
	}
	if t, err := http.ParseTime(raw); err == nil {
		d := time.Until(t)
		if d > 0 {
			return d
		}
	}
	return 0
}

func parseIntHeader(s string) int {
	n := 0
	if s == "" {
		return -1
	}
	for _, r := range s {
		if r < '0' || r > '9' {
			return -1
		}
		n = n*10 + int(r-'0')
	}
	return n
}

// RetryAfterFor returns the server-requested Retry-After delay from err if present (0 = none).
func RetryAfterFor(err error) time.Duration {
	var le *Error
	if errors.As(err, &le) {
		return le.RetryAfter
	}
	return 0
}
