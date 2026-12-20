package notify

import (
	"context"
	"net/http"
	"net/http/httptest"
	"strconv"
	"strings"
	"testing"
)

// This file covers doJSON's HTTP-layer error classification.
//
// Why test it separately: each channel adapter only handles its own platform's
// business error codes (DingTalk errcode, Feishu code, Telegram ok field), while
// the **HTTP-layer** classification is done uniformly by doJSON — two independent
// lines of defense. A relay returning 503 may already have forwarded the
// message. Only an explicit rate limit permits retrying an HTTP response.

func replyServer(t *testing.T, status int, body string) *httptest.Server {
	t.Helper()
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		w.Header().Set("Content-Type", "application/json")
		w.WriteHeader(status)
		_, _ = w.Write([]byte(body))
	}))
	t.Cleanup(srv.Close)
	return srv
}

func TestDoJSONClassifiesHTTPStatus(t *testing.T) {
	cases := []struct {
		name      string
		status    int
		permanent bool
	}{
		{"200 success is not an error", 200, false},
		{"429 rate limit is retryable", 429, false},
		{"300 with no location is unknown", 300, false},
		{"302 with no location is unknown", 302, false},
		{"304 with no location is unknown", 304, false},
		{"307 with no location is unknown", 307, false},
		{"308 with no location is unknown", 308, false},
		{"408 request timeout is unknown", 408, false},
		{"500 server error is unknown", 500, false},
		{"502 gateway error is unknown", 502, false},
		{"503 service unavailable is unknown", 503, false},
		{"400 bad parameters is permanent", 400, true},
		{"401 auth failure is permanent", 401, true},
		{"403 forbidden is permanent", 403, true},
		{"404 not found is permanent", 404, true},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			srv := replyServer(t, tc.status, `{"detail":"`+leakProbeToken+`"}`)
			_, err := doJSON(context.Background(), "POST", srv.URL, nil, "message")
			if tc.status < 300 {
				if err != nil {
					t.Fatalf("2xx should not error: %v", err)
				}
				return
			}
			if err == nil {
				t.Fatal("non-2xx should error")
			}
			assertNoSecret(t, err.Error(), leakProbeToken)
			if SafeToRetry(err) != (tc.status == http.StatusTooManyRequests) {
				t.Fatalf("HTTP %d retry classification wrong", tc.status)
			}
			if got := IsPermanent(err); got != tc.permanent {
				t.Fatalf("HTTP %d permanent classification wrong: want %v got %v (%v)",
					tc.status, tc.permanent, got, err)
			}
			// The status code must appear in the error, otherwise the user cannot
			// tell their own misconfiguration from a peer outage. Assert the
			// number rather than Go's English StatusText: the wording of this
			// package's messages may change, while the number is the
			// language-independent, stable part to assert on.
			if !strings.Contains(err.Error(), strconv.Itoa(tc.status)) {
				t.Errorf("error message should carry HTTP status code %d, got %v", tc.status, err)
			}
		})
	}
}

func TestDoJSONExcludesPeerTextFromErrors(t *testing.T) {
	srv := replyServer(t, 400, leakProbeToken+"\nline2\r\n\tline3 "+strings.Repeat("x", 5000))
	_, err := doJSON(context.Background(), "GET", srv.URL, nil, nil)
	if err == nil {
		t.Fatal("should error")
	}
	msg := err.Error()
	assertNoSecret(t, msg, leakProbeToken)
	if !strings.Contains(msg, "400") || strings.ContainsAny(msg, "\r\n\t") || len(msg) > 100 {
		t.Error("expected a short, single-line error containing the status code")
	}
}

// Truncating a success-shaped prefix would discard the rest of the reply.
func TestDoJSONRejectsOversizedResponse(t *testing.T) {
	huge := `{"errcode":0}` + strings.Repeat(" ", respBodyLimit) + leakProbeToken
	srv := replyServer(t, 200, huge)
	_, err := doJSON(context.Background(), "GET", srv.URL, nil, nil)
	if err == nil || IsPermanent(err) || SafeToRetry(err) {
		t.Fatal("incomplete response should leave delivery unconfirmed")
	}
	assertNoSecret(t, err.Error(), leakProbeToken)
}
