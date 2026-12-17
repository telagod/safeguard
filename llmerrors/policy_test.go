package llmerrors

import (
	"errors"
	"testing"
)

func TestNormalizeAndDecide(t *testing.T) {
	rules, err := Normalize([]Rule{
		{Status: "5XX", Action: ActionFailover},
		{Status: "502", Action: ActionRetry, Hard: true},
	})
	if err != nil {
		t.Fatal(err)
	}
	if got := Decide(rules, errors.New("openai: status 502: unavailable")); !got.Found || got.Action != ActionRetry || !got.Hard {
		t.Fatalf("exact decision=%+v", got)
	}
	if got := Decide(rules, errors.New("anthropic: status 503: overloaded")); !got.Found || got.Action != ActionFailover {
		t.Fatalf("family decision=%+v", got)
	}
	if got := Decide(rules, errors.New("openai: status 413: payload too large")); !got.Found || got.Action != ActionReject {
		t.Fatalf("413 decision=%+v", got)
	}
}

func TestDecideKeepsGatewayTooLongRetryable(t *testing.T) {
	// Cloudflare 524 includes "origin took too long to respond"; it is a
	// network timeout, not a context-window overflow and must not become a
	// hard reject when no rule matches it.
	err := errors.New(`openai-responses: status 524: {"title":"Error 524: A timeout occurred","detail":"The origin web server did not return a complete response within the 120-second Proxy Read Timeout window. ... The origin took too long to respond."}`)
	if got := Decide(nil, err); got.Found {
		t.Fatalf("524 body classified as %+v, want no context-length reject", got)
	}
	if IsContextLengthError(err) {
		t.Fatalf("524 body misclassified as context-length error: %v", err)
	}
	for _, msg := range []string{
		"context_length_exceeded",
		"context length exceeded",
		"maximum context length exceeded",
		"prompt is too long: 210000 tokens > 200000 maximum",
		"input too long",
		"status 413: payload too large",
	} {
		if !IsContextLengthError(errors.New(msg)) {
			t.Errorf("%q should be a context-length error", msg)
		}
	}
	if !IsContextLengthError(errors.New("prompt is too long: 210000 tokens")) {
		t.Error("prompt is too long should be context-length")
	}
}

func TestNormalizeRejectsInvalidAndDuplicateRules(t *testing.T) {
	for _, rules := range [][]Rule{
		{{Status: "99", Action: ActionRetry}},
		{{Status: "9xx", Action: ActionRetry}},
		{{Status: "413", Action: ActionFailover}},
		{{Status: "402", Action: "again"}},
		{{Status: "402", Action: ActionRetry}, {Status: "402", Action: ActionReject}},
	} {
		if _, err := Normalize(rules); err == nil {
			t.Fatalf("rules %+v should have been rejected", rules)
		}
	}
}

func TestResolveOverlaysProfileOnGlobal(t *testing.T) {
	global := []Rule{
		{Status: "402", Action: ActionFailover, Hard: true},
		{Status: "5xx", Action: ActionFailover},
	}
	if got := Resolve(nil, global); len(got) != 2 {
		t.Fatalf("empty profile should inherit global, got %+v", got)
	}
	profile := []Rule{{Status: "402", Action: ActionRetry, Hard: false}}
	got := Resolve(profile, global)
	d := Decide(got, errors.New("status 402: no credit on this key"))
	if !d.Found || d.Action != ActionRetry || d.Hard {
		t.Fatalf("profile 402 should override global: %+v", d)
	}
	if d := Decide(got, errors.New("status 503: overloaded")); !d.Found || d.Action != ActionFailover {
		t.Fatalf("untouched global 5xx should survive overlay: %+v", d)
	}
}
