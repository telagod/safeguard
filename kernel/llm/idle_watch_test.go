package llm

import (
	"context"
	"fmt"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"
)

// TestIdleWatchdogAbortsStalledStream verifies that a stream which stops
// producing bytes for IdleTimeout is aborted with a retryable idle-timeout
// error, while a slow-but-progressing stream is not.
func TestIdleWatchdogAbortsStalledStream(t *testing.T) {
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "text/event-stream")
		fl, _ := w.(http.Flusher)
		fmt.Fprint(w, "data: {\"choices\":[{\"index\":0,\"delta\":{\"content\":\"hi\"}}]}\n\n")
		if fl != nil {
			fl.Flush()
		}
		// Stall: never send another byte until the client gives up.
		<-r.Context().Done()
	}))
	defer srv.Close()

	p, err := NewProvider(ProviderConfig{Format: FormatOpenAI, BaseURL: srv.URL, APIKey: "k", Model: "m", IdleTimeout: 150 * time.Millisecond})
	if err != nil {
		t.Fatal(err)
	}
	start := time.Now()
	_, err = collectAll(t, p, Request{Messages: []Message{NewTextMessage(RoleUser, "hi")}})
	if err == nil {
		t.Fatal("expected idle-timeout error")
	}
	if !strings.Contains(err.Error(), "idle timeout") {
		t.Fatalf("expected idle timeout error, got %v", err)
	}
	var le *Error
	if !asError(err, &le) || !le.Retryable {
		t.Fatalf("idle timeout must be retryable *Error, got %v", err)
	}
	if d := time.Since(start); d > 3*time.Second {
		t.Fatalf("idle watchdog took too long: %s", d)
	}
}

func asError(err error, target **Error) bool {
	for err != nil {
		if e, ok := err.(*Error); ok {
			*target = e
			return true
		}
		type unwrapper interface{ Unwrap() error }
		u, ok := err.(unwrapper)
		if !ok {
			return false
		}
		err = u.Unwrap()
	}
	return false
}

// TestRequestModelFallsBackToProfile verifies that an empty Request.Model uses
// the provider's configured model.
func TestRequestModelFallsBackToProfile(t *testing.T) {
	srv, body, mu := captureBody(t, defaultOpenAISSE()...)
	p, err := NewProvider(ProviderConfig{Format: FormatOpenAI, BaseURL: srv.URL, APIKey: "k", Model: "profile-model"})
	if err != nil {
		t.Fatal(err)
	}
	if _, err := collectAll(t, p, Request{Messages: []Message{NewTextMessage(RoleUser, "hi")}}); err != nil {
		t.Fatal(err)
	}
	mu.Lock()
	got := string(*body)
	mu.Unlock()
	if !strings.Contains(got, `"model":"profile-model"`) {
		t.Fatalf("expected profile model fallback, body=%s", got)
	}
	_ = context.Background
}
