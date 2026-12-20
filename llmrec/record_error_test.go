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

type traceErrorProvider struct{ err error }

func (p traceErrorProvider) Stream(context.Context, llm.CompletionRequest) iter.Seq2[llm.StreamEvent, error] {
	return func(yield func(llm.StreamEvent, error) bool) { yield(llm.StreamEvent{}, p.err) }
}

func (p traceErrorProvider) Complete(context.Context, llm.CompletionRequest) (llm.Message, string, llm.Usage, error) {
	return llm.Message{}, "", llm.Usage{}, p.err
}

func TestTraceErrorTextRepair(t *testing.T) {
	pg := withTraceDB(t)
	for _, tc := range []struct {
		message, stored string
		repaired        []string
	}{
		{"synthetic 正常", "synthetic 正常", nil},
		{"synthetic\x00failure\xff", "synthetic\uFFFDfailure\uFFFD", []string{"error"}},
	} {
		for _, stream := range []bool{false, true} {
			profile := "trace-error-" + uuid.NewString()
			t.Cleanup(func() {
				_, _ = pg.Exec(`DELETE FROM llm_records WHERE profile_name=$1`, profile)
				_, _ = pg.Exec(`DELETE FROM llm_usage WHERE profile_name=$1`, profile)
				_, _ = pg.Exec(`DELETE FROM llm_context WHERE profile=$1`, profile)
			})
			original := errors.New(tc.message)
			r := Wrap(traceErrorProvider{original}, pg, "fixture", profile, "", "", nil)
			var got error
			if stream {
				for _, err := range r.Stream(t.Context(), llm.CompletionRequest{}) {
					got = err
				}
			} else {
				_, _, _, got = r.Complete(t.Context(), llm.CompletionRequest{})
			}
			if got != original || got.Error() != tc.message {
				t.Fatal("recording changed the provider error")
			}
			var status, message, response string
			if err := pg.QueryRow(`SELECT status,error,response_body FROM llm_records WHERE profile_name=$1`, profile).
				Scan(&status, &message, &response); err != nil {
				t.Fatal(err)
			}
			var meta struct {
				Repaired []string `json:"trace_repaired"`
			}
			if err := json.Unmarshal([]byte(response), &meta); err != nil || status != "error" ||
				message != tc.stored || !slices.Equal(meta.Repaired, tc.repaired) {
				t.Errorf("stream=%v incorrect error mirror or repair flags: %v", stream, err)
			}
		}
	}
}
