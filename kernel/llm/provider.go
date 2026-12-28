package llm

import (
	"bufio"
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"iter"
	"net/http"
	"strings"
	"time"
)

// Format selects the HTTP wire protocol spoken to the model endpoint.
type Format string

const (
	FormatOpenAI    Format = "openai"
	FormatAnthropic Format = "anthropic"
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
	MaxTokens   int           // default max_tokens if Request.MaxTokens is 0
	Temperature *float64
	// ReasoningEffort, ThinkingType, ThinkingBudget and MaxTokensField are
	// request defaults applied when the caller leaves them empty.
	ReasoningEffort string
	ThinkingType    string
	ThinkingBudget  int
	MaxTokensField  string
	// MaxRetries applies transport/5xx/429 retries at the provider level.
	// Default 0 (caller / retry wrapper owns retry policy).
	MaxRetries     int
	IdleTimeoutSec float64 // alternative to IdleTimeout for external config
}

// NewProvider builds a streaming Provider for cfg.Format.
func NewProvider(cfg ProviderConfig) (Provider, error) {
	switch cfg.Format {
	case FormatOpenAI, FormatAnthropic:
	default:
		return nil, fmt.Errorf("unsupported llm format %q", cfg.Format)
	}
	if strings.TrimSpace(cfg.Model) == "" {
		return nil, errors.New("llm model is required")
	}
	base := strings.TrimRight(strings.TrimSpace(cfg.BaseURL), "/")
	switch cfg.Format {
	case FormatOpenAI:
		// Tolerate callers passing the full .../chat/completions URL.
		base = strings.TrimSuffix(base, "/chat/completions")
		if base == "" {
			base = "https://api.openai.com/v1"
		}
	case FormatAnthropic:
		base = strings.TrimSuffix(base, "/v1/messages")
		if base == "" {
			base = "https://api.anthropic.com"
		}
	}
	cfg.BaseURL = base
	if cfg.IdleTimeout <= 0 {
		if cfg.IdleTimeoutSec > 0 {
			cfg.IdleTimeout = time.Duration(cfg.IdleTimeoutSec * float64(time.Second))
		} else {
			cfg.IdleTimeout = 120 * time.Second
		}
	}
	hc := HTTPClient(cfg.HTTPClient)
	return &provider{cfg: cfg, hc: hc}, nil
}

type provider struct {
	cfg ProviderConfig
	hc  *http.Client
}

func (p *provider) Stream(ctx context.Context, req Request) iter.Seq2[StreamEvent, error] {
	return func(yield func(StreamEvent, error) bool) {
		if req.Model == "" {
			req.Model = p.cfg.Model
		}
		if req.MaxTokens == 0 {
			req.MaxTokens = p.cfg.MaxTokens
		}
		if req.MaxTokens == 0 {
			req.MaxTokens = 8192
		}
		if req.Temperature == nil {
			req.Temperature = p.cfg.Temperature
		}
		if req.ReasoningEffort == "" {
			req.ReasoningEffort = p.cfg.ReasoningEffort
		}
		if req.ThinkingType == "" {
			req.ThinkingType = p.cfg.ThinkingType
		}
		if req.ThinkingBudget == 0 {
			req.ThinkingBudget = p.cfg.ThinkingBudget
		}
		if req.MaxTokensField == "" {
			req.MaxTokensField = p.cfg.MaxTokensField
		}
		var (
			body []byte
			u    string
			err  error
		)
		switch p.cfg.Format {
		case FormatOpenAI:
			body, err = buildOpenAIRequest(req)
			u = p.cfg.BaseURL + "/chat/completions"
		default:
			body, err = buildAnthropicRequest(req)
			u = p.cfg.BaseURL + "/v1/messages"
		}
		if err != nil {
			yield(StreamEvent{}, &Error{Message: "encode request: " + err.Error(), Err: err})
			return
		}
		p.doStream(ctx, u, body, yield)
	}
}

func (p *provider) doStream(ctx context.Context, u string, body []byte, yield func(StreamEvent, error) bool) {
	// Idle timeout watcher: cancel the HTTP request if no bytes arrive for IdleTimeout.
	streamCtx, cancel := context.WithCancel(ctx)
	defer cancel()

	var idleTimer *time.Timer
	if p.cfg.IdleTimeout > 0 {
		idleTimer = time.AfterFunc(p.cfg.IdleTimeout, func() { cancel() })
		defer idleTimer.Stop()
	}
	touch := func() {
		if idleTimer != nil {
			idleTimer.Reset(p.cfg.IdleTimeout)
		}
	}

	httpReq, err := http.NewRequestWithContext(streamCtx, http.MethodPost, u, bytes.NewReader(body))
	if err != nil {
		yield(StreamEvent{}, &Error{Message: err.Error(), Err: err, Retryable: false})
		return
	}
	httpReq.Header.Set("Content-Type", "application/json")
	httpReq.Header.Set("Accept", "text/event-stream")
	if p.cfg.Format == FormatOpenAI {
		if p.cfg.APIKey != "" {
			httpReq.Header.Set("Authorization", "Bearer "+p.cfg.APIKey)
		}
	} else {
		if p.cfg.APIKey != "" {
			httpReq.Header.Set("x-api-key", p.cfg.APIKey)
		}
		httpReq.Header.Set("anthropic-version", "2023-06-01")
	}
	for k, v := range p.cfg.Headers {
		httpReq.Header.Set(k, v)
	}

	resp, err := p.hc.Do(httpReq)
	if err != nil {
		if ctx.Err() != nil {
			err = ctx.Err()
		} else if streamCtx.Err() != nil {
			err = fmt.Errorf("stream idle timeout after %s", p.cfg.IdleTimeout)
		}
		yield(StreamEvent{}, &Error{Message: err.Error(), Err: err, Retryable: isRetryableTransport(err)})
		return
	}
	defer resp.Body.Close()

	if resp.StatusCode < 200 || resp.StatusCode >= 300 {
		raw, _ := io.ReadAll(io.LimitReader(resp.Body, 1<<20))
		yield(StreamEvent{}, parseHTTPError(resp.StatusCode, raw, resp.Header.Get("Retry-After")))
		return
	}

	var state streamAccumulator
	state.start(p.cfg.Format)
	reader := bufio.NewReaderSize(resp.Body, 64*1024)
	var dataLines []string
	var sawDone bool
	flush := func() (bool, error) {
		if len(dataLines) == 0 {
			return true, nil
		}
		data := strings.Join(dataLines, "\n")
		dataLines = dataLines[:0]
		touch()
		if data == "[DONE]" {
			sawDone = true
			return false, nil
		}
		events, _, err := state.feed([]byte(data))
		if err != nil {
			return false, err
		}
		for _, ev := range events {
			if !yield(ev, nil) {
				return false, context.Canceled
			}
		}
		// Do NOT stop on finish_reason: OpenAI-compatible servers send the usage
		// chunk AFTER the finish_reason chunk. Stop only on [DONE] or stream EOF.
		return true, nil
	}
	emitFinal := func() bool {
		evs, ferr := state.finalize(sawDone)
		if ferr != nil {
			yield(StreamEvent{}, ferr)
			return false
		}
		for _, ev := range evs {
			if !yield(ev, nil) {
				return false
			}
		}
		return true
	}
	for {
		line, rerr := reader.ReadString('\n')
		if rerr != nil {
			if rerr != io.EOF {
				if ctx.Err() != nil {
					yield(StreamEvent{}, ctx.Err())
					return
				}
				if streamCtx.Err() != nil {
					yield(StreamEvent{}, &Error{Message: fmt.Sprintf("stream idle timeout after %s", p.cfg.IdleTimeout), Retryable: true})
					return
				}
				yield(StreamEvent{}, &Error{Message: rerr.Error(), Err: rerr, Retryable: isRetryableTransport(rerr)})
				return
			}
			// EOF: flush trailing partial line and pending event block.
			if s := strings.TrimRight(line, "\r\n"); strings.HasPrefix(s, "data:") {
				dataLines = append(dataLines, strings.TrimSpace(strings.TrimPrefix(s, "data:")))
			}
			if _, err := flush(); err != nil {
				yield(StreamEvent{}, err)
				return
			}
			// Stream closed: finalize validates an explicit stop marker was seen.
			emitFinal()
			return
		}
		touch()
		trimmed := strings.TrimRight(line, "\r\n")
		if trimmed == "" {
			cont, err := flush()
			if err != nil {
				yield(StreamEvent{}, err)
				return
			}
			if !cont {
				emitFinal()
				return
			}
			continue
		}
		if strings.HasPrefix(trimmed, ":") {
			continue // SSE comment / keep-alive ping
		}
		if s, ok := strings.CutPrefix(trimmed, "data:"); ok {
			dataLines = append(dataLines, strings.TrimSpace(s))
		}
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
