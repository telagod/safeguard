// Package observability provides a lightweight, dependency-free span recorder
// for SAFEGUARD. It is off by default; enable it with SAFEGUARD_TRACE=1 (ring
// buffer + optional JSONL file) and/or SAFEGUARD_OTEL_ENDPOINT (OTLP/HTTP JSON).
package observability

import (
	"bytes"
	"context"
	"crypto/rand"
	"encoding/hex"
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"os"
	"strconv"
	"strings"
	"sync"
	"time"
)

// Span is one recorded operation. TraceID/SpanID are 32/16 hex characters.
type Span struct {
	TraceID      string         `json:"trace_id"`
	SpanID       string         `json:"span_id"`
	ParentSpanID string         `json:"parent_span_id,omitempty"`
	Name         string         `json:"name"`
	Service      string         `json:"service"`
	StartTime    time.Time      `json:"start_time"`
	EndTime      time.Time      `json:"end_time"`
	DurationMS   int64          `json:"duration_ms"`
	Status       string         `json:"status"`
	Attributes   map[string]any `json:"attributes,omitempty"`
}

// Config controls a Recorder. Zero values disable recording.
type Config struct {
	Enabled     bool
	Endpoint    string
	FilePath    string
	MaxSpans    int
	ServiceName string
}

// Recorder stores recent spans and optionally exports them.
type Recorder struct {
	cfg    Config
	mu     sync.Mutex
	spans  []Span
	next   int
	client *http.Client
	file   *os.File
}

type spanCtxKey struct{}

type spanContext struct {
	traceID string
	spanID  string
}

var (
	defaultOnce sync.Once
	defaultMu   sync.RWMutex
	defaultRec  *Recorder
)

// Default returns the process-wide recorder configured from the environment.
func Default() *Recorder {
	defaultMu.RLock()
	r := defaultRec
	defaultMu.RUnlock()
	if r != nil {
		return r
	}
	defaultOnce.Do(func() {
		cfg := Config{
			Enabled:     envBool("SAFEGUARD_TRACE"),
			Endpoint:    strings.TrimSpace(os.Getenv("SAFEGUARD_OTEL_ENDPOINT")),
			FilePath:    strings.TrimSpace(os.Getenv("SAFEGUARD_TRACE_FILE")),
			MaxSpans:    1000,
			ServiceName: "safeguard",
		}
		if cfg.Endpoint != "" {
			cfg.Enabled = true
		}
		if cfg.FilePath != "" {
			cfg.Enabled = true
		}
		r = NewRecorder(cfg)
		defaultMu.Lock()
		defaultRec = r
		defaultMu.Unlock()
	})
	defaultMu.RLock()
	defer defaultMu.RUnlock()
	return defaultRec
}

// SetDefault replaces the process-wide recorder (used by tests and embedders).
func SetDefault(r *Recorder) {
	defaultMu.Lock()
	defaultRec = r
	defaultMu.Unlock()
}

// ResetDefaultForTest clears the cached default so the next Default() re-reads
// the environment.
func ResetDefaultForTest() {
	defaultMu.Lock()
	defaultRec = nil
	defaultMu.Unlock()
	defaultOnce = sync.Once{}
}

func envBool(key string) bool {
	switch strings.ToLower(strings.TrimSpace(os.Getenv(key))) {
	case "1", "true", "on", "yes":
		return true
	}
	return false
}

// NewRecorder builds a recorder. MaxSpans defaults to 1000.
func NewRecorder(cfg Config) *Recorder {
	if cfg.MaxSpans <= 0 {
		cfg.MaxSpans = 1000
	}
	if cfg.ServiceName == "" {
		cfg.ServiceName = "safeguard"
	}
	r := &Recorder{cfg: cfg, client: &http.Client{Timeout: 5 * time.Second}}
	if cfg.Enabled && cfg.FilePath != "" {
		if f, err := os.OpenFile(cfg.FilePath, os.O_CREATE|os.O_APPEND|os.O_WRONLY, 0o600); err == nil {
			r.file = f
		}
	}
	return r
}

// Close releases the optional JSONL file.
func (r *Recorder) Close() {
	if r == nil {
		return
	}
	r.mu.Lock()
	defer r.mu.Unlock()
	if r.file != nil {
		_ = r.file.Close()
		r.file = nil
	}
}

// Enabled reports whether spans are recorded.
func (r *Recorder) Enabled() bool {
	return r != nil && r.cfg.Enabled
}

// StartSpan starts a span and returns a context carrying it for child spans.
// When the recorder is disabled it returns the original context and nil.
func (r *Recorder) StartSpan(ctx context.Context, name string, attrs map[string]any) (context.Context, *Span) {
	if !r.Enabled() {
		return ctx, nil
	}
	if ctx == nil {
		ctx = context.Background()
	}
	parent, _ := ctx.Value(spanCtxKey{}).(spanContext)
	traceID := parent.traceID
	if traceID == "" {
		traceID = randomHex(16)
	}
	span := &Span{
		TraceID:      traceID,
		SpanID:       randomHex(8),
		ParentSpanID: parent.spanID,
		Name:         name,
		Service:      r.cfg.ServiceName,
		StartTime:    time.Now().UTC(),
		Status:       "ok",
	}
	if len(attrs) > 0 {
		span.Attributes = make(map[string]any, len(attrs))
		for k, v := range attrs {
			span.Attributes[k] = v
		}
	}
	child := context.WithValue(ctx, spanCtxKey{}, spanContext{traceID: traceID, spanID: span.SpanID})
	return child, span
}

// EndSpan finishes a span and records it. It is nil-safe.
func (r *Recorder) EndSpan(span *Span, status string, err error) {
	if r == nil || span == nil {
		return
	}
	span.EndTime = time.Now().UTC()
	span.DurationMS = span.EndTime.Sub(span.StartTime).Milliseconds()
	if status == "" {
		status = "ok"
	}
	if err != nil {
		status = "error"
		if span.Attributes == nil {
			span.Attributes = map[string]any{}
		}
		span.Attributes["error"] = err.Error()
	}
	span.Status = status
	r.record(span)
}

func (r *Recorder) record(span *Span) {
	if !r.Enabled() {
		return
	}
	r.mu.Lock()
	if len(r.spans) < r.cfg.MaxSpans {
		r.spans = append(r.spans, *span)
	} else {
		r.spans[r.next] = *span
		r.next = (r.next + 1) % r.cfg.MaxSpans
	}
	if r.file != nil {
		if raw, err := json.Marshal(span); err == nil {
			_, _ = r.file.Write(append(raw, '\n'))
		}
	}
	r.mu.Unlock()
	if r.cfg.Endpoint != "" {
		go r.exportOTLP(span)
	}
}

// Recent returns up to limit spans, newest first.
func (r *Recorder) Recent(limit int) []Span {
	if r == nil || !r.Enabled() {
		return []Span{}
	}
	if limit <= 0 || limit > 500 {
		limit = 100
	}
	r.mu.Lock()
	defer r.mu.Unlock()
	n := len(r.spans)
	if n == 0 {
		return []Span{}
	}
	if limit > n {
		limit = n
	}
	out := make([]Span, 0, limit)
	// The ring buffer is chronological until it wraps; reconstruct the newest
	// order by scanning backwards from the most recent slot.
	start := r.next - 1
	if len(r.spans) < r.cfg.MaxSpans {
		start = len(r.spans) - 1
	}
	for i := 0; i < limit; i++ {
		idx := start - i
		if idx < 0 {
			idx += len(r.spans)
		}
		if idx < 0 || idx >= len(r.spans) {
			break
		}
		out = append(out, r.spans[idx])
	}
	return out
}

func randomHex(n int) string {
	b := make([]byte, n)
	if _, err := rand.Read(b); err != nil {
		// Extremely unlikely; fall back to a time-derived value rather than panic.
		return fmt.Sprintf("%0*x", n*2, time.Now().UnixNano())
	}
	return hex.EncodeToString(b)
}

func (r *Recorder) otlpURL() string {
	u := strings.TrimRight(r.cfg.Endpoint, "/")
	if u == "" {
		return ""
	}
	if strings.HasSuffix(u, "/v1/traces") {
		return u
	}
	return u + "/v1/traces"
}

func (r *Recorder) exportOTLP(span *Span) {
	endpoint := r.otlpURL()
	if endpoint == "" {
		return
	}
	payload := map[string]any{
		"resourceSpans": []any{
			map[string]any{
				"resource": map[string]any{
					"attributes": []any{
						otlpAttr("service.name", r.cfg.ServiceName),
					},
				},
				"scopeSpans": []any{
					map[string]any{
						"scope": map[string]any{"name": "safeguard"},
						"spans": []any{otlpSpan(span)},
					},
				},
			},
		},
	}
	raw, err := json.Marshal(payload)
	if err != nil {
		return
	}
	req, err := http.NewRequest(http.MethodPost, endpoint, bytes.NewReader(raw))
	if err != nil {
		return
	}
	req.Header.Set("Content-Type", "application/json")
	resp, err := r.client.Do(req)
	if err != nil {
		return
	}
	_, _ = io.Copy(io.Discard, resp.Body)
	_ = resp.Body.Close()
}

func otlpSpan(s *Span) map[string]any {
	attrs := make([]any, 0, len(s.Attributes))
	for k, v := range s.Attributes {
		attrs = append(attrs, otlpAttr(k, v))
	}
	code := 1
	if s.Status == "error" {
		code = 2
	}
	out := map[string]any{
		"traceId":           s.TraceID,
		"spanId":            s.SpanID,
		"name":              s.Name,
		"kind":              1,
		"startTimeUnixNano": strconv.FormatInt(s.StartTime.UnixNano(), 10),
		"endTimeUnixNano":   strconv.FormatInt(s.EndTime.UnixNano(), 10),
		"attributes":        attrs,
		"status":            map[string]any{"code": code},
	}
	if s.ParentSpanID != "" {
		out["parentSpanId"] = s.ParentSpanID
	}
	return out
}

func otlpAttr(key string, value any) map[string]any {
	var v map[string]any
	switch x := value.(type) {
	case string:
		v = map[string]any{"stringValue": x}
	case bool:
		v = map[string]any{"boolValue": x}
	case int:
		v = map[string]any{"intValue": strconv.Itoa(x)}
	case int64:
		v = map[string]any{"intValue": strconv.FormatInt(x, 10)}
	case float64:
		v = map[string]any{"doubleValue": x}
	default:
		v = map[string]any{"stringValue": fmt.Sprint(x)}
	}
	return map[string]any{"key": key, "value": v}
}
