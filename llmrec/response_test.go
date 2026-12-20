package llmrec

import (
	"context"
	"encoding/json"
	"io"
	"iter"
	"os"
	"slices"
	"strconv"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"unicode/utf8"

	"github.com/Autumn-27/norma/llm"
	"github.com/Autumn-27/norma/transcript"
	"github.com/google/uuid"
	"github.com/telagod/safeguard/db"
)

func TestCaptureRequestConcurrentRetries(t *testing.T) {
	_, capt := NewCapture(t.Context())
	capt.CaptureRequest(func() string { return "" }) // an unavailable snapshot is retryable
	var calls atomic.Int32
	var wg sync.WaitGroup
	for range 24 {
		wg.Go(func() {
			capt.CaptureRequest(func() string {
				calls.Add(1)
				_ = capt.RawRequest() // callback must not hold the capture lock
				return "first"
			})
		})
	}
	wg.Wait()
	if calls.Load() != 1 || capt.RawRequest() != "first" {
		t.Fatal("concurrent retry recorded more than one request")
	}
}

func TestTraceFieldLimits(t *testing.T) {
	want := strings.Repeat("s", maxAttemptBody-1)
	var trace responseTrace
	trace.answer.append(want + "\xe5")
	trace.answer.append("\xa5\xbd")
	trace.thinking.append("note")
	detail := map[string]any{}
	trace.describe(detail, nil)
	if detail["text"] != want || detail["thinking"] != "note" || !slices.Equal(detail["trace_truncated"].([]string), []string{"text"}) {
		t.Fatal("partial scalar or incorrect trace flags")
	}
	var full responseTrace
	full.answer.append(strings.Repeat("x", maxAttemptBody))
	full.answer.append("")
	if full.answer.truncated || len(full.answer.text()) != maxAttemptBody {
		t.Fatal("exactly full trace marked as incomplete")
	}
	var repaired []string
	for _, s := range []string{"{\"ok\":true}\n", "文本\n", ""} {
		if traceWireText(s, "raw_response", &repaired) != s || len(repaired) != 0 {
			t.Error("altered a valid raw body")
		}
	}
	v := traceWireText("A\x00B\xea", "raw_response", &repaired)
	if !utf8.ValidString(v) || strings.ContainsRune(v, 0) || !slices.Equal(repaired, []string{"raw_response"}) {
		t.Fatal("invalid wire string not repaired or marked")
	}
}

type traceTestProvider struct{ payload string }

func (p traceTestProvider) Stream(ctx context.Context, _ llm.CompletionRequest) iter.Seq2[llm.StreamEvent, error] {
	return func(yield func(llm.StreamEvent, error) bool) {
		p.capture(ctx)
		for _, event := range []llm.StreamEvent{
			{Type: llm.SEThinkingDelta, Text: p.payload},
			{Type: llm.SETextDelta, Text: p.payload},
			{Type: llm.SEMessageDelta, StopReason: "stop", Usage: llm.Usage{OutputTokens: 27}},
			{Type: llm.SEMessageStop},
		} {
			if !yield(event, nil) {
				return
			}
		}
	}
}
func (p traceTestProvider) Complete(ctx context.Context, _ llm.CompletionRequest) (llm.Message, string, llm.Usage, error) {
	p.capture(ctx)
	return llm.Message{Content: []llm.ContentBlock{{Type: llm.BlockThinking, Thinking: p.payload}, llm.TextBlock(p.payload)}}, "stop", llm.Usage{OutputTokens: 27}, nil
}
func (p traceTestProvider) capture(ctx context.Context) {
	c := CaptureFrom(ctx)
	c.SetRequest("synthetic\x00wire")
	for i := 0; i < maxCaptureAttempts+1; i++ {
		s := "retry"
		if i == 0 {
			s = p.payload
		}
		body := c.TeeResponse(200, io.NopCloser(strings.NewReader(s)))
		_, _ = io.Copy(io.Discard, body)
		_ = body.Close()
	}
}

func TestRecorderNoStoreStillForwardsResponse(t *testing.T) {
	r := Wrap(completeProvider{}, nil, "fixture", "", "", "", nil)
	msg, _, _, err := r.Complete(t.Context(), llm.CompletionRequest{})
	if err != nil || msg.Text() != "answer" {
		t.Fatalf("unavailable recorder affected completion: %v", err)
	}
}

func withTraceDB(t *testing.T) *db.DB {
	t.Helper()
	dsn := os.Getenv("SAFEGUARD_PG_DSN")
	if dsn == "" {
		t.Skip("requires isolated SAFEGUARD_PG_DSN")
	}
	pg, err := db.Open(dsn)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { pg.Close() })
	return pg
}

func TestRecorderPreservesOversizeResponseAndMarksMirror(t *testing.T) {
	pg := withTraceDB(t)
	payload := strings.Repeat("y", maxAttemptBody-1) + "好"
	for _, mode := range []string{"stream", "complete"} {
		t.Run(mode, func(t *testing.T) {
			task := "mirror-" + uuid.NewString()
			t.Cleanup(func() {
				for _, table := range []string{"llm_records", "llm_usage", "llm_context"} {
					_, _ = pg.Exec("DELETE FROM "+table+" WHERE task_id=$1", task)
				}
			})
			ctx := WithTaskID(t.Context(), task)
			r := Wrap(traceTestProvider{payload}, pg, "synthetic", "fixture", "", "", nil)
			if mode == "stream" {
				var texts int
				for ev, err := range r.Stream(ctx, llm.CompletionRequest{}) {
					if err != nil {
						t.Fatal(err)
					}
					if ev.Type == llm.SETextDelta || ev.Type == llm.SEThinkingDelta {
						if ev.Text != payload {
							t.Fatal("clipped live event")
						}
						texts++
					}
				}
				if texts != 2 {
					t.Fatal("missing event")
				}
			} else {
				msg, _, _, err := r.Complete(ctx, llm.CompletionRequest{})
				if err != nil || msg.Text() != payload || msg.Content[0].Thinking != payload {
					t.Fatal("clipped provider message", err)
				}
			}
			var response, raw, status string
			var tokens int
			if err := pg.QueryRow("SELECT response_body,raw_response,status,output_tokens FROM llm_records WHERE task_id=$1", task).Scan(&response, &raw, &status, &tokens); err != nil {
				t.Fatal(err)
			}
			var meta struct {
				Text, Thinking string
				Clipped        []string `json:"trace_truncated"`
				Repaired       []string `json:"trace_repaired"`
			}
			if err := json.Unmarshal([]byte(response), &meta); err != nil {
				t.Fatal(err)
			}
			if len(meta.Text) != maxAttemptBody-1 || meta.Text != meta.Thinking || tokens != 27 || status != "ok" || !utf8.ValidString(raw) {
				t.Fatal("incorrect trace, usage or status")
			}
			if !slices.Equal(meta.Clipped, []string{"text", "thinking", "raw_response", "http_attempts"}) || !slices.Equal(meta.Repaired, []string{"raw_request", "raw_response"}) {
				t.Fatalf("incomplete diagnostics: %v %v", meta.Clipped, meta.Repaired)
			}
		})
	}
}

// Deliberately separate the two sequences. Never assume the test database
// starts with the task and exploration counters in any particular relation.
func TestRecorderSessionAttribution(t *testing.T) {
	pg := withTraceDB(t)
	var task *db.Task
	var orphan int64
	for range 2 {
		var err error
		unowned, err := pg.CreateExploration("synthetic root", "no task")
		if err != nil {
			t.Fatal(err)
		}
		t.Cleanup(func() { _, _ = pg.Exec("DELETE FROM explorations WHERE id=$1", unowned) })
		orphan = unowned
		created, err := pg.CreateTask("recorder attribution", "synthetic fixture", nil, 0, 0)
		if err != nil {
			t.Fatal(err)
		}
		t.Cleanup(func() { _ = pg.DeleteTask(created.ID) })
		task = created
		if task.ExplorationID != task.ID {
			break
		}
	}
	if task.ExplorationID == task.ID {
		t.Fatal("fixture did not separate IDs")
	}
	owner := strconv.FormatInt(task.ID, 10)
	r := Wrap(completeProvider{}, pg, "fixture", "synthetic", "", "", nil)
	session := func(id int64) context.Context {
		return transcript.WithSessionID(t.Context(), "exp"+strconv.FormatInt(id, 10)+"-worker-i1")
	}
	for _, tc := range []struct {
		name string
		ctx  context.Context
		want string
	}{
		{"bound", session(task.ExplorationID), owner},
		{"unowned", session(orphan), ""},
		{"authoritative", WithTaskID(session(orphan), owner), owner},
		{"run", WithRunUsage(session(orphan), owner, nil, nil), owner},
		{"no-session", t.Context(), ""},
		{"noncanonical", transcript.WithSessionID(t.Context(), "exp0"+strconv.FormatInt(task.ExplorationID, 10)+"-worker-i1"), ""},
	} {
		_, got, _, _ := r.attribution(tc.ctx)
		if got != tc.want {
			t.Errorf("%s: got %q want %q", tc.name, got, tc.want)
		}
	}
	// Even a stale session inherited by another task cannot override the
	// current registry pair or become a link into the other trace.
	stale := WithTaskBinding(session(task.ExplorationID), "other", orphan)
	if sid, got, _, exp := r.attribution(stale); sid != "" || got != "other" || exp != orphan {
		t.Fatal("session replaced registry identity")
	}
	if sid, got, worker, exp := r.attribution(WithTaskID(session(task.ExplorationID), "other")); sid != "" || got != "other" || worker != "" || exp != 0 {
		t.Fatal("conflicting session or role linked to the wrong task")
	}
	if _, got, _, exp := r.attribution(WithTaskID(stale, owner)); got != owner || exp != task.ExplorationID {
		t.Fatal("nested call kept the prior task's exploration binding")
	}
	for _, stream := range []bool{false, true} {
		profile := "assignment-" + uuid.NewString()
		t.Cleanup(func() {
			_, _ = pg.Exec("DELETE FROM llm_records WHERE profile_name=$1", profile)
			_, _ = pg.Exec("DELETE FROM llm_usage WHERE profile_name=$1", profile)
			_, _ = pg.Exec("DELETE FROM llm_context WHERE profile=$1", profile)
		})
		rec := Wrap(meteredStreamProvider{}, pg, "fixture", profile, "", "", nil)
		ctx := session(task.ExplorationID)
		if stream {
			for _, err := range rec.Stream(ctx, llm.CompletionRequest{}) {
				if err != nil {
					t.Fatal(err)
				}
			}
		} else {
			if _, _, _, err := rec.Complete(ctx, llm.CompletionRequest{}); err != nil {
				t.Fatal(err)
			}
		}
		var usageOwner, recordOwner string
		var exp int64
		if err := pg.QueryRow("SELECT task_id,exploration_id FROM llm_usage WHERE profile_name=$1", profile).Scan(&usageOwner, &exp); err != nil {
			t.Fatal(err)
		}
		if err := pg.QueryRow("SELECT task_id FROM llm_records WHERE profile_name=$1", profile).Scan(&recordOwner); err != nil {
			t.Fatal(err)
		}
		if usageOwner != owner || recordOwner != owner || exp != task.ExplorationID {
			t.Fatal("trace and usage not bound to their actual owner")
		}
	}
}
