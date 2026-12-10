package server

import (
	"context"
	"strings"
	"testing"
)

func TestScopeAIReviewEnabled(t *testing.T) {
	cases := []struct {
		val  string
		want bool
	}{
		{"", false},
		{"0", false},
		{"false", false},
		{"no", false},
		{"off", false},
		{"1", true},
		{"true", true},
		{"YES", true},
		{" on ", true},
	}
	for _, tc := range cases {
		t.Setenv(envScopeAIReview, tc.val)
		if got := scopeAIReviewEnabled(); got != tc.want {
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
	t.Setenv(envScopeAIReview, "")
	s := &Server{}
	dec := s.reviewNetworkAccessScope(context.Background(), 7, "subdomain", "github.com", "search public repos", nil, nil)
	if dec.Action != "ask" || dec.Reason != "" {
		t.Fatalf("disabled env should return plain ask without provider, got %+v", dec)
	}
}
