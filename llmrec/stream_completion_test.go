package llmrec

import (
	"context"
	"encoding/json"
	"errors"
	"iter"
	"slices"
	"testing"

	"github.com/Autumn-27/norma/llm"
	"github.com/google/uuid"
)

type streamEndingProvider struct {
	completeProvider
	events []llm.StreamEvent
	cancel context.CancelFunc
	err    error
}

func (p streamEndingProvider) Stream(context.Context, llm.CompletionRequest) iter.Seq2[llm.StreamEvent, error] {
	return func(yield func(llm.StreamEvent, error) bool) {
		for _, ev := range p.events {
			if !yield(ev, nil) {
				return
			}
		}
		if p.cancel != nil {
			p.cancel()
		}
		if p.err != nil {
			yield(llm.StreamEvent{}, p.err)
		}
	}
}

func TestStreamCompletionDiagnostics(t *testing.T) {
	pg := withTraceDB(t)
	t.Setenv(ContextTelemetryEnv, "1")
	providerErr := errors.New("synthetic provider failure")
	for _, tc := range []struct {
		name, reason string
		stop, cancel bool
		providerErr  error
		diagnostic   error
	}{
		{name: "silent EOF", diagnostic: errStreamUnconfirmed},
		{name: "stop event", stop: true},
		{name: "responses delta", reason: "end_turn"},
		{name: "output limit", reason: "max_tokens"},
		{name: "refusal", reason: "refusal", stop: true},
		{name: "cancelled EOF", cancel: true, diagnostic: context.Canceled},
		{name: "provider error", cancel: true, providerErr: providerErr, diagnostic: providerErr},
	} {
		t.Run(tc.name, func(t *testing.T) {
			profile := "stream-diagnostic-" + uuid.NewString()
			t.Cleanup(func() {
				_, _ = pg.Exec(`DELETE FROM llm_records WHERE profile_name=$1`, profile)
				_, _ = pg.Exec(`DELETE FROM llm_usage WHERE profile_name=$1`, profile)
				_, _ = pg.Exec(`DELETE FROM llm_context WHERE profile=$1`, profile)
			})
			ctx, cancel := context.WithCancel(t.Context())
			defer cancel()
			var stops []string
			var spent []llm.Usage
			ctx = WithStopSink(ctx, func(s string) { stops = append(stops, s) })
			ctx = WithUsageSink(ctx, func(u llm.Usage) { spent = append(spent, u) })
			usage := llm.Usage{InputTokens: 7, OutputTokens: 2}
			p := streamEndingProvider{err: tc.providerErr, events: []llm.StreamEvent{
				{Type: llm.SEMessageStart, Usage: llm.Usage{InputTokens: 7}},
				{Type: llm.SETextDelta, Text: "partial"},
				{Type: llm.SEMessageDelta, StopReason: tc.reason, Usage: usage},
			}}
			if tc.stop {
				p.events = append(p.events, llm.StreamEvent{Type: llm.SEMessageStop})
			}
			if tc.cancel {
				p.cancel = cancel
			}
			r := Wrap(p, pg, "fixture", profile, "", "", nil)
			var events []llm.StreamEvent
			var gotErr error
			for ev, err := range r.Stream(ctx, llm.CompletionRequest{}) {
				if err != nil {
					gotErr = err
					break
				}
				events = append(events, ev)
			}
			wantStops := []string{tc.reason}
			if tc.providerErr != nil {
				wantStops = nil
			}
			if gotErr != tc.providerErr || !slices.Equal(events, p.events) || !slices.Equal(stops, wantStops) ||
				!slices.Equal(spent, []llm.Usage{usage}) {
				t.Fatalf("diagnostics changed caller results: events=%v err=%v stops=%v spend=%v", events, gotErr, stops, spent)
			}
			wantStatus, wantMessage := "ok", ""
			if tc.diagnostic != nil {
				wantStatus, wantMessage = "error", tc.diagnostic.Error()
			}
			var status, message, raw string
			var exact bool
			err := pg.QueryRow(`SELECT status,COALESCE(error,''),response_body,
				input_tokens=7 AND output_tokens=2
				AND (SELECT count(*)=1 AND bool_and(status=$2 AND input_tokens=7 AND output_tokens=2) FROM llm_usage WHERE profile_name=$1)
				AND (SELECT count(*)=1 AND bool_and(status=$2 AND input_tokens=7 AND output_tokens=2) FROM llm_context WHERE profile=$1)
				FROM llm_records WHERE profile_name=$1`, profile, wantStatus).Scan(&status, &message, &raw, &exact)
			if err != nil || !exact || status != wantStatus || message != wantMessage {
				t.Fatalf("incorrect usage or diagnostic: status=%q error=%q db=%v", status, message, err)
			}
			var detail struct {
				Text        string `json:"text"`
				Stop        string `json:"stop_reason"`
				Unconfirmed *bool  `json:"stream_unconfirmed"`
			}
			if err := json.Unmarshal([]byte(raw), &detail); err != nil || detail.Text != "partial" || detail.Stop != tc.reason ||
				(detail.Unconfirmed != nil) != (tc.diagnostic == errStreamUnconfirmed) || (detail.Unconfirmed != nil && !*detail.Unconfirmed) {
				t.Fatalf("incorrect response diagnostics: %+v, %v", detail, err)
			}
		})
	}
}

func TestEmptyStreamDiagnosticsWithoutRecording(t *testing.T) {
	pg := withTraceDB(t)
	t.Setenv(ContextTelemetryEnv, "0")
	profile := "empty-stream-" + uuid.NewString()
	t.Cleanup(func() {
		_, _ = pg.Exec(`DELETE FROM llm_usage WHERE profile_name=$1`, profile)
		_, _ = pg.Exec(`DELETE FROM llm_records WHERE profile_name=$1`, profile)
	})
	r := Wrap(streamEndingProvider{}, pg, "fixture", profile, "", "", func() bool { return false })
	for range r.Stream(t.Context(), llm.CompletionRequest{}) {
		t.Fatal("recorder injected an event into an empty stream")
	}
	var ok bool
	if err := pg.QueryRow(`SELECT count(*)=1 AND bool_and(status='error' AND input_tokens=0 AND output_tokens=0)
		AND NOT EXISTS(SELECT 1 FROM llm_records WHERE profile_name=$1)
		FROM llm_usage WHERE profile_name=$1`, profile).Scan(&ok); err != nil || !ok {
		t.Fatal("expected one zero-token error and no recorded body", err)
	}
}
