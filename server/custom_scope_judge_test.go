package server

import (
	"context"
	"strings"
	"testing"
	"time"

	"github.com/telagod/safeguard/agent"
	"github.com/telagod/safeguard/intercept"
)

func TestScopeReviewActive(t *testing.T) {
	cases := []struct {
		name               string
		env                string
		enabled            bool
		scopeReviewEnabled bool
		want               bool
	}{
		{"both off", "", false, false, false},
		{"tool judge off, scope review on", "", false, true, true},
		{"tool judge on, scope review off", "", true, false, false},
		{"both on", "", true, true, true},
		{"env kill switch overrides both on", "0", true, true, false},
		{"env kill switch overrides tool off scope on", "false", false, true, false},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			t.Setenv(envScopeAIReview, tc.env)
			got := scopeReviewActive(intercept.JudgeConfig{
				Enabled:            tc.enabled,
				ScopeReviewEnabled: tc.scopeReviewEnabled,
			})
			if got != tc.want {
				t.Fatalf("got %v, want %v", got, tc.want)
			}
		})
	}
}

func TestScopeAIReviewEnvDisabled(t *testing.T) {
	cases := []struct {
		val  string
		want bool
	}{
		{"", false},
		{"1", false},
		{"true", false},
		{"YES", false},
		{" on ", false},
		{"0", true},
		{"false", true},
		{"NO", true},
		{" off ", true},
	}
	for _, tc := range cases {
		t.Setenv(envScopeAIReview, tc.val)
		if got := scopeAIReviewEnvDisabled(); got != tc.want {
			t.Fatalf("env=%q: got %v, want %v", tc.val, got, tc.want)
		}
	}
}

func TestParseScopeJudgeVerdict(t *testing.T) {
	valid := []struct {
		in         string
		wantAction string
		wantReason string
	}{
		{
			in:         `{"decision":"allow","reason":"Official verification endpoint for task goal."}`,
			wantAction: "allow",
			wantReason: "Official verification endpoint for task goal.",
		},
		{
			in:         "```json\n{\"decision\":\"DENY\",\"reason\":\"Known webhook exfiltration host.\"}\n```",
			wantAction: "deny",
			wantReason: "Known webhook exfiltration host.",
		},
		{
			in:         "```\n{\"decision\":\" Ask \",\"reason\":\"Unfamiliar public IP needs operator confirmation.\"}\n```",
			wantAction: "ask",
			wantReason: "Unfamiliar public IP needs operator confirmation.",
		},
	}
	for _, tc := range valid {
		action, reason, ok := parseScopeJudgeVerdict(tc.in)
		if !ok || action != tc.wantAction || reason != tc.wantReason {
			t.Fatalf("input %q: got (%q, %q, %v), want (%q, %q, true)", tc.in, action, reason, ok, tc.wantAction, tc.wantReason)
		}
	}

	// Oversized reasons are cleanly truncated to 500 runes.
	longReason := strings.Repeat("字", 600)
	action, reason, ok := parseScopeJudgeVerdict(`{"decision":"allow","reason":"` + longReason + `"}`)
	if !ok || action != "allow" || len([]rune(reason)) != 500 {
		t.Fatalf("long reason truncation: ok=%v action=%q runeLen=%d", ok, action, len([]rune(reason)))
	}

	invalid := []string{
		"",
		"allow",
		`{"decision":"allow"}`,
		`{"decision":"allow","reason":""}`,
		`{"decision":"allow","reason":"   "}`,
		`{"decision":"maybe","reason":"unclear"}`,
		`{"decision":"allow","reason":123}`,
		`{"decision":"allow","reason":null}`,
		`{"decision":"allow","reason":"ok","extra":"nope"}`,
		`{"decision":"allow","reason":"ok"} trailing`,
		`{"decision":"allow","decision":"deny","reason":"dup"}`,
		`{"decision":"allow","reason":"ok\u0000suffix"}`,
		`{"decision":"allow","reason":"ok\u2028more"}`,
		`{"decision":"allow","reason":"line\nbreak"}`,
		"{\"decision\":\"allow\",\"reason\":\"\xff\"}",
		"```ignore me\n{\"decision\":\"allow\",\"reason\":\"ok\"}\n```",
		"```json commentary\n{\"decision\":\"allow\",\"reason\":\"ok\"}\n```",
	}
	for _, in := range invalid {
		if action, reason, ok := parseScopeJudgeVerdict(in); ok {
			t.Fatalf("expected invalid for %q, got (%q, %q)", in, action, reason)
		}
	}
}

func TestCustomScopeJudgeDisabledEnvSkipsProvider(t *testing.T) {
	t.Setenv(envScopeAIReview, "0")
	s := &Server{}
	dec := s.reviewNetworkAccessScope(context.Background(), 7, "subdomain", "github.com", "search public repos", nil, nil)
	if dec.Action != "ask" || dec.Reason != "" {
		t.Fatalf("disabled env kill-switch should return plain ask without provider, got %+v", dec)
	}

	t.Setenv(envScopeAIReview, "")
	dec = s.reviewNetworkAccessScope(context.Background(), 7, "subdomain", "github.com", "search public repos", nil, nil)
	if dec.Action != "ask" || dec.Reason != "" {
		t.Fatalf("nil manager/interceptor should return plain ask without provider, got %+v", dec)
	}
}

func TestScopeJudgeAllowCacheAndScopeInvalidation(t *testing.T) {
	s := &Server{}
	now := time.Unix(1_700_000_000, 0)
	d1 := computeScopeDigest([]string{"a.com", "b.com"}, []string{"1.1.1.0/24"}, 1, "en")
	d1Reordered := computeScopeDigest([]string{"b.com", "a.com"}, []string{"1.1.1.0/24"}, 1, "en")
	if d1 != d1Reordered {
		t.Fatalf("scope digest should be order-insensitive: %s vs %s", d1, d1Reordered)
	}
	dChanged := computeScopeDigest([]string{"a.com", "b.com", "c.com"}, []string{"1.1.1.0/24"}, 1, "en")
	if dChanged == d1 {
		t.Fatal("adding scope domain must change digest")
	}

	key := "12|subdomain|api.github.com|" + d1
	s.putCachedScopeAllow(key, agent.NetworkAccessDecision{Action: "allow", Reason: "public code host"}, now)
	if got, ok := s.getCachedScopeAllow(key, now.Add(time.Minute)); !ok || got.Action != "allow" {
		t.Fatalf("expected scope allow hit, got (%+v, %v)", got, ok)
	}
	if _, ok := s.getCachedScopeAllow(key, now.Add(scopeJudgeCacheTTL+time.Second)); ok {
		t.Fatal("expected TTL expiry on scope allow cache")
	}
	// Non-allow verdicts must never be cached.
	s.putCachedScopeAllow("12|subdomain|evil.site|"+d1, agent.NetworkAccessDecision{Action: "deny", Reason: "c2"}, now)
	if _, ok := s.getCachedScopeAllow("12|subdomain|evil.site|"+d1, now.Add(time.Second)); ok {
		t.Fatal("deny decision must never be cached in scope judge cache")
	}
}

func TestScopeJudgeFailDecisionHonorsFailAction(t *testing.T) {
	cases := []struct {
		failAction string
		want       string
	}{
		{"allow", "allow"},
		{"deny", "deny"},
		{"ask", "ask"},
		{"", "ask"},
		{"invalid", "ask"},
	}
	for _, tc := range cases {
		dec := scopeJudgeFailDecision(intercept.JudgeConfig{FailAction: tc.failAction}, "provider error")
		if dec.Action != tc.want || !dec.ModelFallback {
			t.Errorf("failAction=%q: got %+v, want action=%q", tc.failAction, dec, tc.want)
		}
		s := &Server{}
		s.putCachedScopeAllow("fallback", dec, time.Now())
		if _, hit := s.getCachedScopeAllow("fallback", time.Now()); hit {
			t.Fatal("a failure policy was cached as a model recommendation")
		}
	}
}
