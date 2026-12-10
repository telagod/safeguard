package server

import (
	"context"
	"strings"
	"testing"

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
