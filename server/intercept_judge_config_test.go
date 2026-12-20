package server

import (
	"fmt"
	"math"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"

	"github.com/telagod/safeguard/intercept"
)

func TestJudgeConfigRejectsInvalidNumbersHTTP(t *testing.T) {
	// Invalid input must be caught before any attempt to access storage.
	s := &Server{m: &Manager{interceptor: intercept.New(nil)}}
	overflow := math.MaxInt64/int64(time.Second) + 1
	for _, tc := range []struct {
		field string
		value int64
	}{
		{"profile_id", -1},
		{"timeout_seconds", -1},
		{"timeout_seconds", overflow},
		{"ask_timeout_seconds", -1},
		{"ask_timeout_seconds", overflow},
	} {
		body := fmt.Sprintf(`{"fail_action":"ask","ask_timeout_action":"allow","%s":%d}`, tc.field, tc.value)
		r := httptest.NewRequest(http.MethodPut, "/", strings.NewReader(body))
		r.Header.Set("Content-Type", "application/json")
		w := httptest.NewRecorder()
		s.interceptSetJudgeConfig(w, r)
		if w.Code != http.StatusBadRequest || !strings.Contains(w.Body.String(), tc.field) {
			t.Fatalf("invalid %s returned status %d or an unrelated error", tc.field, w.Code)
		}
	}
	rule := interceptRuleReq{Name: "fixture", MatchTarget: "tool_name", MatchType: "string", Pattern: "Read", Action: "ask", TimeoutEnabled: true, TimeoutAction: "allow"}
	if err := validateInterceptRuleReq(rule); err != nil {
		t.Fatal("default rule timeout rejected")
	}
	rule.TimeoutSeconds = -1
	if validateInterceptRuleReq(rule) == nil {
		t.Fatal("negative rule timeout accepted")
	}
	if overflow <= int64(math.MaxInt) {
		rule.TimeoutSeconds = int(overflow)
		if validateInterceptRuleReq(rule) == nil {
			t.Fatal("unrepresentable rule timeout accepted")
		}
	}
}

func TestJudgeConfigRejectsInvalidStoredNumbersHTTP(t *testing.T) {
	s, p := scopeCacheFixture(t)
	const marker = "PRIVATE_INVALID_TIMEOUT"
	if err := s.m.pg.SetSetting("llm_judge_timeout_seconds", marker); err != nil {
		t.Fatal(err)
	}
	w := httptest.NewRecorder()
	s.interceptGetJudgeConfig(w, httptest.NewRequest(http.MethodGet, "/", nil))
	if w.Code != http.StatusServiceUnavailable || !strings.Contains(w.Body.String(), "timeout_seconds") || strings.Contains(w.Body.String(), marker) {
		t.Fatal("invalid stored configuration returned defaults or exposed the stored value")
	}
	got := s.reviewNetworkAccessScope(t.Context(), 42, "subdomain", "review.invalid", "fixture", nil, nil)
	if got.Action != "ask" || p.calls != 0 || len(s.scopeJudgeCache) != 0 {
		t.Fatal("invalid stored policy produced a scope review or cached approval")
	}
}
