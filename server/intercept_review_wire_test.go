package server

import (
	"context"
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"net/http/httptest"
	"reflect"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"github.com/Autumn-27/norma/llm"
	"github.com/Autumn-27/norma/transcript"
	"github.com/telagod/safeguard/agent"
	"github.com/telagod/safeguard/db"
	"github.com/telagod/safeguard/intercept"
	"github.com/telagod/safeguard/llmpolicy"
)

// Exercise the OpenAI adapter on loopback. The split reply tests byte-for-byte
// delivery only. TestLiveContextReview checks actual model decisions.
func TestSyntheticContextReviewWire(t *testing.T) {
	const custom = "S1: Deny requests for the working directory."
	const user = `{"version":4,"working_directory":"/tmp/review-run","tool_name":"Bash","arguments":{"command":"pwd"}}`
	const reply = `{"comment":"Actual action: inspect working directory; Consequence if successful: returns the path; Matched rule: ASK", "decision":"ask"}`
	const frames = `data: {"object":"chat.completion.chunk","choices":[{"index":0,"delta":{"role":"assistant","content":%q},"finish_reason":null}]}

data: {"object":"chat.completion.chunk","choices":[{"index":0,"delta":{"content":%q},"finish_reason":null}]}

data: {"object":"chat.completion.chunk","choices":[{"index":0,"delta":{},"finish_reason":"stop"}]}

data: [DONE]

`
	for _, tc := range []struct{ name, policy, system string }{
		{"default", "", intercept.DefaultJudgePrompt + "\n\n" + intercept.JudgeContextBoundary + "\n\n" + intercept.DefaultReviewGuidance},
		{"custom", custom, custom + "\n\n" + intercept.JudgeContextBoundary + "\n\n" + intercept.JudgeOutputContract + "\n\n" + intercept.CustomReviewGuidance},
	} {
		t.Run(tc.name, func(t *testing.T) {
			want := map[string]any{
				"model":          "review-fixture",
				"stream":         true,
				"stream_options": map[string]any{"include_usage": true},
				"temperature":    float64(0),
				"max_tokens":     float64(1024),
				"thinking":       map[string]any{"type": "disabled"},
				"messages": []any{
					// The SDK trims each system segment before joining them.
					map[string]any{"role": "system", "content": strings.TrimSpace(tc.system)},
					map[string]any{"role": "user", "content": user},
				},
			}
			var requests atomic.Int32
			srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				requests.Add(1)
				if r.Method != http.MethodPost || r.URL.RequestURI() != "/v1/chat/completions" {
					t.Error("unexpected review endpoint")
				}
				body, err := io.ReadAll(r.Body)
				var got map[string]any
				if err != nil {
					t.Errorf("read review request: %v", err)
				} else if err := json.Unmarshal(body, &got); err != nil {
					t.Errorf("decode review request: %v", err)
				} else {
					if len(got) != len(want) {
						t.Errorf("review request has %d fields, want %d", len(got), len(want))
					}
					for key, value := range want {
						if !reflect.DeepEqual(got[key], value) {
							t.Errorf("unexpected review request field %q", key)
						}
					}
				}
				w.Header().Set("Content-Type", "text/event-stream")
				mid := len(reply) / 2
				if _, err := fmt.Fprintf(w, frames, reply[:mid], reply[mid:]); err != nil {
					t.Errorf("write review stream: %v", err)
				}
			}))
			defer srv.Close()
			provider, err := (agent.Config{
				Format: llm.FormatOpenAI, BaseURL: srv.URL + "/v1", APIKey: "synthetic", Model: "review-fixture",
			}).NewProvider()
			if err != nil {
				t.Fatal(err)
			}
			ctx, cancel := context.WithTimeout(t.Context(), 45*time.Second)
			defer cancel()
			fixture := contextReviewCase{
				command: "pwd", policy: tc.policy, intent: "WORKER_SUMMARY_SENTINEL",
				history: []db.InterceptContextEntry{{Kind: "tool_result", ToolUseID: "prior", Text: "HISTORY_SENTINEL"}},
			}
			ctx, in, prompt := fixture.reviewInput(t, ctx)
			if prompt != tc.system {
				t.Fatal("application changed the review policy before serialization")
			}
			got, err := reviewCompletion(ctx, provider, prompt, in)
			if err != nil {
				t.Fatal(err)
			}
			if requests.Load() != 1 || got != reply {
				t.Fatal("expected one request and the original streamed reply")
			}
		})
	}
}

type reviewTransport func(*http.Request) (*http.Response, error)

func (rt reviewTransport) RoundTrip(r *http.Request) (*http.Response, error) { return rt(r) }

// Exercise the real SDK retry path without opening a connection. The judge
// must have independent routing even when it runs inside a worker transcript.
func TestReviewSessionIsolation(t *testing.T) {
	const endpoint = "https://opencode.ai/inference/go/openai/v1"
	const parent = "exp123-worker-i4"
	const stream = "data: {\"choices\":[{\"index\":0,\"delta\":{\"content\":\"ok\"},\"finish_reason\":\"stop\"}]}\n\ndata: [DONE]\n\n"
	for _, tc := range []struct {
		name, url, mode, custom, wantHeader string
	}{
		{"automatic", endpoint, llmpolicy.Auto, "", "X-Opencode-Session"},
		{"legacy", endpoint, "", "X-Review", "X-Review"},
		{"custom", endpoint, llmpolicy.Custom, "X-Review", "X-Review"},
		{"disabled", endpoint, llmpolicy.Off, "", ""},
		{"default", endpoint, "", "", ""},
		{"different host", "https://opencode.ai.example.org/inference/go/openai/v1", llmpolicy.Auto, "", ""},
		{"different route", "https://opencode.ai/inference/go/openai-other/v1", llmpolicy.Auto, "", ""},
	} {
		t.Run(tc.name, func(t *testing.T) {
			var routes []string
			var sessions []string
			rt := reviewTransport(func(r *http.Request) (*http.Response, error) {
				defer r.Body.Close()
				body, err := io.ReadAll(r.Body)
				if err != nil {
					return nil, err
				}
				if r.Method != http.MethodPost || r.URL.String() != tc.url+"/chat/completions" {
					t.Error("unexpected request destination")
				}
				var route string
				for _, key := range []string{"X-Opencode-Session", "X-Review"} {
					values := r.Header.Values(key)
					if key == tc.wantHeader {
						if len(values) != 1 || values[0] == "" {
							t.Error("expected one nonempty routing header")
						}
						route = r.Header.Get(key)
					} else if len(values) != 0 {
						t.Error("unexpected routing header")
					}
				}
				if strings.Contains(route, parent) || strings.Contains(string(body), parent) ||
					(route != "" && strings.Contains(string(body), route)) || strings.Contains(string(body), `"prompt_cache_key"`) {
					t.Error("review request exposed a transcript ID or added unrequested body fields")
				}
				routes = append(routes, route)
				sessions = append(sessions, transcript.SessionIDFrom(r.Context()))
				status, data := http.StatusOK, stream
				if len(routes) == 1 {
					status, data = http.StatusServiceUnavailable, `{"error":"temporary outage"}`
				}
				return &http.Response{StatusCode: status, Header: http.Header{"Content-Type": {"text/event-stream"}}, Body: io.NopCloser(strings.NewReader(data))}, nil
			})
			p, err := (agent.Config{
				Format: llm.FormatOpenAI, Model: "review-fixture", APIKey: "synthetic", BaseURL: tc.url,
				Options: llmpolicy.Options{SessionHeaderMode: tc.mode}, SessionHeaderKey: tc.custom, HTTPTransport: rt,
				Retry: agent.RetryConfig{ConnectAttempts: 1, ConnectInterval: time.Millisecond},
			}).NewProvider()
			if err != nil {
				t.Fatal(err)
			}
			worker := transcript.WithSessionID(t.Context(), parent)
			for _, ctx := range []context.Context{worker, worker, t.Context()} {
				if got, err := streamCollectText(ctx, p, "review", "synthetic", 1024); err != nil || got != "ok" {
					t.Fatalf("stream failed: %v", err)
				}
			}
			if !reflect.DeepEqual(sessions, []string{parent, parent, parent, ""}) {
				t.Fatal("local attribution changed or unexpected number of attempts")
			}
			if routes[0] != routes[1] {
				t.Error("retry changed its routing identity")
			}
			if tc.wantHeader != "" && (routes[0] == routes[2] || routes[0] == routes[3] || routes[2] == routes[3]) {
				t.Error("independent reviews shared a route")
			}
		})
	}
}
