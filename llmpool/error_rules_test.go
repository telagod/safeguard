package llmpool

import (
	"context"
	"errors"
	"iter"
	"strings"
	"testing"
	"time"

	"github.com/Autumn-27/norma/llm"
	"github.com/telagod/safeguard/llmerrors"
)

type scriptedProv struct {
	errs  []error
	calls int
}

func (s *scriptedProv) Stream(_ context.Context, _ llm.CompletionRequest) iter.Seq2[llm.StreamEvent, error] {
	return func(yield func(llm.StreamEvent, error) bool) {
		idx := s.calls
		s.calls++
		if idx < len(s.errs) && s.errs[idx] != nil {
			yield(llm.StreamEvent{}, s.errs[idx])
			return
		}
		yield(llm.StreamEvent{Type: llm.SETextDelta, Text: "ok"}, nil)
		yield(llm.StreamEvent{Type: llm.SEMessageStop}, nil)
	}
}

func (s *scriptedProv) Complete(_ context.Context, _ llm.CompletionRequest) (llm.Message, string, llm.Usage, error) {
	idx := s.calls
	s.calls++
	if idx < len(s.errs) && s.errs[idx] != nil {
		return llm.Message{}, "", llm.Usage{}, s.errs[idx]
	}
	return llm.Message{Content: []llm.ContentBlock{{Type: "text", Text: "ok"}}}, "stop", llm.Usage{}, nil
}

func TestPoolWithCustomErrorRules(t *testing.T) {
	p1 := &scriptedProv{errs: []error{errors.New("status 402: transient balance check"), nil}}
	p2 := &scriptedProv{}
	reg := NewRegistry(nil, nil)
	pool := NewWithPolicy([]*Member{
		{
			ID: 1, Name: "primary", Model: "m1", Rank: RankActive,
			Prov:          p1,
			RetryAttempts: 2,
			RetryInterval: time.Millisecond,
			Rules:         []llmerrors.Rule{{Status: "402", Action: llmerrors.ActionRetry}},
		},
		{
			ID: 2, Name: "backup", Model: "m2", Rank: 10,
			Prov: p2,
		},
	}, reg, []llmerrors.Rule{{Status: "5xx", Action: llmerrors.ActionFailover}})

	msg, _, _, err := pool.Complete(context.Background(), llm.CompletionRequest{})
	if err != nil {
		t.Fatalf("Complete unexpected err: %v", err)
	}
	if len(msg.Content) == 0 || msg.Content[0].Text != "ok" {
		t.Fatalf("unexpected msg: %+v", msg)
	}
	if p1.calls != 2 || p2.calls != 0 {
		t.Fatalf("expected primary retried once without failover, p1=%d p2=%d", p1.calls, p2.calls)
	}

	// Reject rule must abort immediately without failing over or tripping breaker.
	pReject := &scriptedProv{errs: []error{errors.New("status 429: custom hard reject")}}
	pBackup := &scriptedProv{}
	pool2 := NewWithPolicy([]*Member{
		{ID: 3, Name: "rejector", Model: "m3", Rank: RankActive, Prov: pReject},
		{ID: 4, Name: "backup2", Model: "m4", Rank: 10, Prov: pBackup},
	}, reg, []llmerrors.Rule{{Status: "429", Action: llmerrors.ActionReject}})
	_, _, _, err = pool2.Complete(context.Background(), llm.CompletionRequest{})
	if err == nil || !strings.Contains(err.Error(), "custom hard reject") {
		t.Fatalf("expected reject error to surface immediately, got %v", err)
	}
	if pBackup.calls != 0 {
		t.Fatalf("backup must not be called on reject, got %d calls", pBackup.calls)
	}
	if reg.IsOpen(3) {
		t.Fatal("reject action should not trip breaker")
	}
}
