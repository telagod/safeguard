package agent

import (
	"context"
	"encoding/json"
	"errors"
	"iter"
	"strings"
	"testing"
	"time"

	"github.com/Autumn-27/norma/llm"
	"github.com/telagod/safeguard/db"
)

// Uses the real Planner and tool handlers; only the provider response is scripted.
type progressProbeProvider struct {
	calls    int
	response func(int, llm.CompletionRequest) (llm.Message, string, error)
}

func (p *progressProbeProvider) Complete(ctx context.Context, req llm.CompletionRequest) (llm.Message, string, llm.Usage, error) {
	p.calls++
	m, stop, err := p.response(p.calls, req)
	return m, stop, llm.Usage{}, err
}
func (p *progressProbeProvider) Stream(ctx context.Context, req llm.CompletionRequest) iter.Seq2[llm.StreamEvent, error] {
	return func(yield func(llm.StreamEvent, error) bool) { yield(llm.StreamEvent{}, context.Canceled) }
}
func progressText(s string) llm.Message {
	return llm.Message{Role: llm.RoleAssistant, Content: []llm.ContentBlock{{Type: llm.BlockText, Text: s}}}
}
func progressTool(name string, input any) llm.Message {
	raw, _ := json.Marshal(input)
	return llm.Message{Role: llm.RoleAssistant, Content: []llm.ContentBlock{{Type: llm.BlockToolUse, ID: "progress-call", Name: name, Input: raw}}}
}
func progressFixture(t *testing.T, provider *progressProbeProvider) (*Planner, *db.ExplorationStore, int64) {
	t.Helper()
	d := testDB(t)
	t.Cleanup(func() { d.Close() })
	task, err := d.CreateTask("Offline planning regression: use only supplied fixture facts; no network or command execution.", "Produce the missing comparison from supplied fixture facts", nil, 0, 0)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = d.DeleteTask(task.ID) })
	s := d.Exploration(task.ExplorationID)
	if _, err = s.AddGoal(map[string]any{"text": "Produce the missing comparison from supplied fixture facts"}, "fixture"); err != nil {
		t.Fatal(err)
	}
	p := NewPlanner(provider, "fixture", t.TempDir(), nil, 100000, 4)
	p.SetNonStreaming(func() bool { return true })
	return p, s, task.ID
}

func TestPlannerProgressRejectsSilentEmptyRound(t *testing.T) {
	provider := &progressProbeProvider{response: func(int, llm.CompletionRequest) (llm.Message, string, error) {
		return progressText("I have planned the next steps."), "end_turn", nil
	}}
	p, s, id := progressFixture(t, provider)
	met, _, err := p.Plan(t.Context(), id, nil, s, "Produce the missing comparison from supplied fixture facts", nil, nil, nil)
	active, queryErr := s.HasRunnableOrRunningIntent()
	if queryErr != nil {
		t.Fatal(queryErr)
	}
	t.Logf("observed: met=%v active=%v provider_calls=%d error=%v", met, active, provider.calls, err)
	if met || active || err == nil {
		t.Fatal("unmet goal and empty queue must not be reported as a successful planning round")
	}
}

func TestPlannerProgressRecoversAndPersistsRealIntent(t *testing.T) {
	sawRecovery := false
	provider := &progressProbeProvider{response: func(call int, req llm.CompletionRequest) (llm.Message, string, error) {
		if call == 1 {
			return progressText("I will handle it later."), "end_turn", nil
		}
		if call == 2 {
			raw, _ := json.Marshal(req)
			sawRecovery = strings.Contains(string(raw), "previous round left no executable work")
			return progressTool("add_intent", map[string]any{"summary": "Compare the two supplied fixture observations and record missing fields"}), "tool_use", nil
		}
		return progressText("The comparison is queued."), "end_turn", nil
	}}
	p, s, id := progressFixture(t, provider)
	met, _, err := p.Plan(t.Context(), id, nil, s, "Produce the missing comparison", nil, nil, nil)
	if err != nil || met || !sawRecovery {
		t.Fatalf("met=%v recovery=%v err=%v", met, sawRecovery, err)
	}
	ready, err := s.ReadyFrontier(10)
	if err != nil || len(ready) != 1 {
		t.Fatalf("ready=%v err=%v", ready, err)
	}
	if won, err := s.ClaimIntent(ready[0].ID, "regression-worker"); err != nil || !won {
		t.Fatalf("claim=%v err=%v", won, err)
	}
	if err := s.SetIntentState(ready[0].ID, "done"); err != nil {
		t.Fatal(err)
	}
	open, err := s.HasOpenGoal()
	if err != nil || !open {
		t.Fatal("dispatch must not complete the goal", err)
	}
	state, err := s.PlanningProgress(t.Context())
	if err != nil || state.State != "active" {
		t.Fatal(state, err)
	}
}

func TestPlannerProgressExistingWorkDoesNotDuplicate(t *testing.T) {
	for _, state := range []string{"open", "running"} {
		t.Run(state, func(t *testing.T) {
			provider := &progressProbeProvider{response: func(int, llm.CompletionRequest) (llm.Message, string, error) {
				return progressText("Existing work is advancing the goal."), "end_turn", nil
			}}
			p, s, id := progressFixture(t, provider)
			intent, err := s.AddIntent(map[string]any{"summary": "existing comparison"}, 0, nil, "fixture")
			if err != nil {
				t.Fatal(err)
			}
			if state == "running" {
				if _, err = s.ClaimIntent(intent, "existing-worker"); err != nil {
					t.Fatal(err)
				}
			}
			met, _, err := p.Plan(t.Context(), id, nil, s, "comparison", nil, nil, nil)
			if err != nil || met || provider.calls != 1 {
				t.Fatalf("met=%v calls=%d err=%v", met, provider.calls, err)
			}
		})
	}
}

func TestPlannerProgressWaitReferencesAndRecovery(t *testing.T) {
	for _, kind := range []string{"future", "paused", "blocked_fact", "invented", "exhausted", "malformed_schedule"} {
		t.Run(kind, func(t *testing.T) {
			var ref int64
			provider := &progressProbeProvider{response: func(call int, _ llm.CompletionRequest) (llm.Message, string, error) {
				if call == 1 {
					return progressTool("report_planning_wait", map[string]any{"prerequisite_ids": []int64{ref}, "reason": "All remaining comparison work needs this existing prerequisite"}), "tool_use", nil
				}
				return progressText("Waiting for that prerequisite."), "end_turn", nil
			}}
			p, s, id := progressFixture(t, provider)
			var err error
			switch kind {
			case "future":
				ref, err = s.AddIntent(map[string]any{"summary": "scheduled fixture observation", "not_before": time.Now().Add(time.Hour).Format(time.RFC3339)}, 0, nil, "fixture")
			case "paused", "exhausted":
				ref, err = s.AddIntent(map[string]any{"summary": "existing fixture"}, 0, nil, "fixture")
				if err == nil {
					err = s.SetIntentState(ref, kind)
				}
			case "blocked_fact":
				ref, err = s.AddNode("fact", map[string]any{"summary": "Fixture B unavailable", "outcome": "blocked", "evidence": "fixture log: no B supplied", "revisit_condition": "operator provides fixture B"}, 0, "confirmed", "fixture", nil)
			case "invented":
				ref = 9223372036854770000
			case "malformed_schedule":
				ref, err = s.AddIntent(map[string]any{"summary": "bad imported schedule", "not_before": time.Now().Add(time.Hour).Format(time.RFC3339)}, 0, nil, "fixture")
				if err == nil {
					d := testDB(t)
					_, err = d.Exec(`UPDATE exploration_nodes SET payload=payload||'{"not_before":"bad","not_before_unix":"bad"}'::jsonb WHERE id=$1`, ref)
					d.Close()
				}
			}
			if err != nil {
				t.Fatal(err)
			}
			met, _, err := p.Plan(t.Context(), id, nil, s, "comparison", nil, nil, nil)
			valid := kind == "future" || kind == "paused" || kind == "blocked_fact"
			progress, queryErr := s.PlanningProgress(t.Context())
			if queryErr != nil {
				t.Fatal(queryErr)
			}
			if met || (valid && (err != nil || progress.State != "waiting" || provider.calls != 2)) || (!valid && (err == nil || progress.State != "stalled")) {
				t.Fatalf("met=%v calls=%d state=%+v err=%v", met, provider.calls, progress, err)
			}
			if valid {
				allowed, err := s.PlanningAllowed(t.Context(), time.Now())
				if err != nil || allowed {
					t.Fatalf("wait was not held: %v %v", allowed, err)
				}
			}
		})
	}
}

func TestPlannerProgressBoundedAcrossRoundsAndNewEvidence(t *testing.T) {
	provider := &progressProbeProvider{response: func(int, llm.CompletionRequest) (llm.Message, string, error) {
		return progressText("No concrete next step."), "end_turn", nil
	}}
	p, s, id := progressFixture(t, provider)
	for range 3 {
		if _, _, err := p.Plan(t.Context(), id, nil, s, "comparison", nil, nil, nil); err == nil {
			t.Fatal("accepted empty round")
		}
	}
	state, err := s.PlanningProgress(t.Context())
	if err != nil || state.State != "needs_attention" || state.Failures != 3 || provider.calls != 6 {
		t.Fatal(state, provider.calls, err)
	}
	allowed, err := s.PlanningAllowed(t.Context(), time.Now().Add(24*time.Hour))
	if err != nil || allowed {
		t.Fatal("unchanged empty rounds must stop consuming model calls", allowed, err)
	}
	if _, err = s.AddNode("hint", map[string]any{"text": "Compare newly supplied fixture C"}, 0, "active", "user", nil); err != nil {
		t.Fatal(err)
	}
	allowed, err = s.PlanningAllowed(t.Context(), time.Now())
	if err != nil || !allowed {
		t.Fatal("new user input must restore planning", allowed, err)
	}
	if err = s.ResetPlanningProgress(t.Context()); err != nil {
		t.Fatal(err)
	}
	state, err = s.PlanningProgress(t.Context())
	if err != nil || state.State != "" {
		t.Fatal(state, err)
	}
}

func TestPlannerProgressRefusalNotRetried(t *testing.T) {
	provider := &progressProbeProvider{response: func(int, llm.CompletionRequest) (llm.Message, string, error) {
		return progressText("Request refused."), "content_filter", nil
	}}
	p, s, id := progressFixture(t, provider)
	_, _, err := p.Plan(t.Context(), id, nil, s, "comparison", nil, nil, nil)
	if err == nil || provider.calls != 1 {
		t.Fatal("provider refusal retried", provider.calls, err)
	}
	state, e := s.PlanningProgress(t.Context())
	if e != nil || state.State != "needs_attention" {
		t.Fatal(state, e)
	}
}

func TestPlannerProgressCancellationDoesNotRetryOrBlock(t *testing.T) {
	provider := &progressProbeProvider{response: func(int, llm.CompletionRequest) (llm.Message, string, error) {
		return llm.Message{}, "", context.Canceled
	}}
	p, s, id := progressFixture(t, provider)
	ctx, cancel := context.WithCancel(t.Context())
	cancel()
	_, _, err := p.Plan(ctx, id, nil, s, "comparison", nil, nil, nil)
	if !errors.Is(err, context.Canceled) || provider.calls != 0 {
		t.Fatal(provider.calls, err)
	}
	state, e := s.PlanningProgress(t.Context())
	if e != nil || state.State != "" {
		t.Fatal(state, e)
	}
}

type progressDeadlineProvider struct{ calls int }

func (p *progressDeadlineProvider) Complete(ctx context.Context, _ llm.CompletionRequest) (llm.Message, string, llm.Usage, error) {
	p.calls++
	<-ctx.Done()
	return llm.Message{}, "", llm.Usage{}, ctx.Err()
}
func (p *progressDeadlineProvider) Stream(context.Context, llm.CompletionRequest) iter.Seq2[llm.StreamEvent, error] {
	return func(y func(llm.StreamEvent, error) bool) { y(llm.StreamEvent{}, context.Canceled) }
}
func TestPlannerProgressRoundTimeoutSchedulesRecovery(t *testing.T) {
	stub := &progressProbeProvider{response: func(int, llm.CompletionRequest) (llm.Message, string, error) {
		return progressText("unused"), "end_turn", nil
	}}
	p, s, id := progressFixture(t, stub)
	deadlineProvider := &progressDeadlineProvider{}
	p.prov = deadlineProvider
	p.SetRunTimeout(100 * time.Millisecond)
	p.settlementGrace = 50 * time.Millisecond
	_, _, err := p.Plan(t.Context(), id, nil, s, "comparison", nil, nil, nil)
	if !errors.Is(err, context.DeadlineExceeded) || deadlineProvider.calls != 1 {
		t.Fatal(deadlineProvider.calls, err)
	}
	state, err := s.PlanningProgress(t.Context())
	if err != nil || state.State != "retrying" || state.NextCheck == nil {
		t.Fatal(state, err)
	}
}

func TestPlannerProgressToolFailureIsNotDispatch(t *testing.T) {
	sawFailure := false
	provider := &progressProbeProvider{response: func(call int, r llm.CompletionRequest) (llm.Message, string, error) {
		if call == 1 {
			return progressTool("add_intent", map[string]any{"intents": []any{map[string]any{"summary": ""}}}), "tool_use", nil
		}
		if call == 3 {
			raw, _ := json.Marshal(r)
			sawFailure = strings.Contains(string(raw), "summary must not be empty")
			return progressTool("add_intent", map[string]any{"summary": "Compare supplied records and record the missing evidence fields"}), "tool_use", nil
		}
		return progressText("Planning response ended."), "end_turn", nil
	}}
	p, s, id := progressFixture(t, provider)
	met, _, err := p.Plan(t.Context(), id, nil, s, "comparison", nil, nil, nil)
	n, e := s.CountReadyIntents()
	if err != nil || e != nil || met || n != 1 || !sawFailure {
		t.Fatal(met, n, sawFailure, err, e)
	}
}

func TestPlannerProgressPausedWorkVisibleBeyondRecentWindow(t *testing.T) {
	provider := &progressProbeProvider{response: func(int, llm.CompletionRequest) (llm.Message, string, error) {
		return progressText("unused"), "end_turn", nil
	}}
	_, s, _ := progressFixture(t, provider)
	paused, err := s.AddIntent(map[string]any{"summary": "human-paused direction"}, 0, nil, "fixture")
	if err != nil {
		t.Fatal(err)
	}
	if err = s.SetIntentState(paused, "paused"); err != nil {
		t.Fatal(err)
	}
	for range 305 {
		id, err := s.AddIntent(map[string]any{"summary": "unrelated terminal direction"}, 0, nil, "fixture")
		if err != nil {
			t.Fatal(err)
		}
		if err = s.SetIntentState(id, "done"); err != nil {
			t.Fatal(err)
		}
	}
	overview := NewToolSet(s, "planner").graphOverviewData()
	data, err := json.Marshal(overview["paused_intents"])
	if err != nil {
		t.Fatal(err)
	}
	if overview["paused_intents_total"] != 1 || !strings.Contains(string(data), "human-paused direction") {
		t.Fatalf("paused work hidden: %v", overview["paused_intents"])
	}
}

// Proof-gate tests deliberately leave rejected goals with no work. The new
// scheduling error is expected, while all their evidence assertions still apply.
func isEmptyPlanningRound(err error) bool {
	var empty *PlanningNoProgressError
	return errors.As(err, &empty)
}

func TestPlannerProgressAutoWaitsOnFutureIntent(t *testing.T) {
	provider := &progressProbeProvider{response: func(call int, _ llm.CompletionRequest) (llm.Message, string, error) {
		if call == 1 {
			return progressTool("add_intent", map[string]any{
				"summary":    "Scheduled fixture observation",
				"not_before": time.Now().Add(time.Hour).Format(time.RFC3339),
			}), "tool_use", nil
		}
		return progressText("Waiting for the scheduled observation."), "end_turn", nil
	}}
	p, s, id := progressFixture(t, provider)
	met, _, err := p.Plan(t.Context(), id, nil, s, "comparison", nil, nil, nil)
	if err != nil || met {
		t.Fatalf("met=%v err=%v", met, err)
	}
	progress, err := s.PlanningProgress(t.Context())
	if err != nil || progress.State != "waiting" {
		t.Fatalf("progress=%+v err=%v", progress, err)
	}
	allowed, err := s.PlanningAllowed(t.Context(), time.Now().Add(2*time.Hour))
	if err != nil || !allowed {
		t.Fatalf("scheduled wait did not wake planning: allowed=%v err=%v", allowed, err)
	}
}

func TestPlannerProgressAutoWaitsOnBlockedFact(t *testing.T) {
	provider := &progressProbeProvider{response: func(int, llm.CompletionRequest) (llm.Message, string, error) {
		return progressText("No executable work remains."), "end_turn", nil
	}}
	p, s, id := progressFixture(t, provider)
	if _, err := s.AddNode("fact", map[string]any{
		"summary":           "Fixture B unavailable",
		"outcome":           "blocked",
		"evidence":          "fixture log: no B supplied",
		"revisit_condition": "operator provides fixture B",
	}, 0, "confirmed", "fixture", nil); err != nil {
		t.Fatal(err)
	}
	met, _, err := p.Plan(t.Context(), id, nil, s, "comparison", nil, nil, nil)
	if err != nil || met {
		t.Fatalf("met=%v err=%v", met, err)
	}
	progress, err := s.PlanningProgress(t.Context())
	if err != nil || progress.State != "waiting" {
		t.Fatalf("progress=%+v err=%v", progress, err)
	}
}

func TestPlannerRejectsWaitPlaceholderIntent(t *testing.T) {
	for _, summary := range []string{
		"等待 operator 提供目标",
		"serves goal #1：登记阻塞等待",
		"waiting for operator input",
		"blocked on prerequisite",
	} {
		if !isWaitPlaceholderIntent(intentItem{Summary: summary}) {
			t.Fatalf("wait placeholder not detected: %q", summary)
		}
	}
	if isWaitPlaceholderIntent(intentItem{Summary: "Compare supplied records"}) {
		t.Fatal("ordinary intent classified as wait placeholder")
	}
	if isWaitPlaceholderIntent(intentItem{
		Summary:   "等待 operator 批准后执行回归核查",
		NotBefore: time.Now().Add(time.Hour).Format(time.RFC3339),
	}) {
		t.Fatal("scheduled future intent classified as wait placeholder")
	}

	provider := &progressProbeProvider{response: func(call int, _ llm.CompletionRequest) (llm.Message, string, error) {
		if call == 1 {
			return progressTool("add_intent", map[string]any{"summary": "等待 operator 提供目标"}), "tool_use", nil
		}
		return progressText("Waiting for operator input."), "end_turn", nil
	}}
	p, s, id := progressFixture(t, provider)
	if _, err := s.AddNode("fact", map[string]any{
		"summary":           "No in-scope target",
		"outcome":           "blocked",
		"evidence":          "asset count is zero",
		"revisit_condition": "operator provides a target",
	}, 0, "confirmed", "fixture", nil); err != nil {
		t.Fatal(err)
	}
	met, _, err := p.Plan(t.Context(), id, nil, s, "comparison", nil, nil, nil)
	if err != nil || met {
		t.Fatalf("met=%v err=%v", met, err)
	}
	ready, err := s.ReadyFrontier(10)
	if err != nil || len(ready) != 0 {
		t.Fatalf("wait placeholder created runnable intent: ready=%v err=%v", ready, err)
	}
	progress, err := s.PlanningProgress(t.Context())
	if err != nil || progress.State != "waiting" {
		t.Fatalf("progress=%+v err=%v", progress, err)
	}
}

func TestReopenIntentResumesInterruptedIntent(t *testing.T) {
	provider := &progressProbeProvider{response: func(int, llm.CompletionRequest) (llm.Message, string, error) {
		return progressText("unused"), "end_turn", nil
	}}
	_, s, _ := progressFixture(t, provider)
	ref, err := s.AddIntent(map[string]any{"summary": "interrupted direction"}, 0, nil, "planner")
	if err != nil {
		t.Fatal(err)
	}
	if err := s.SetIntentState(ref, "exhausted"); err != nil {
		t.Fatal(err)
	}
	// Any handoff describes the attempt that just ended: a reopened intent is
	// running again, so a surviving verdict would still be read as its current
	// result by the planner's graph view.
	for _, h := range []map[string]any{
		{"outcome": "clean", "summary_1line": "cut off by its run budget", "auto_generated": true},
		{"outcome": "dead_end", "summary_1line": "worker wrote this before the cutoff"},
	} {
		if err := s.MergeNodePayload(ref, map[string]any{"handoff": h}); err != nil {
			t.Fatal(err)
		}
		r, rerr := NewToolSet(s, "planner").reopenIntent().Call(t.Context(),
			json.RawMessage(`{"intent_id":`+jsonNumber(ref)+`}`), nil)
		if rerr != nil || r.IsError {
			t.Fatalf("reopen failed: err=%v res=%s", rerr, r.Flatten())
		}
		p, _ := s.GetNode(ref)
		if p == nil || p.State != "open" || strings.Contains(string(p.Payload), `"handoff"`) {
			t.Fatalf("stale handoff survived the reopen: %+v", p)
		}
		if err := s.SetIntentState(ref, "exhausted"); err != nil {
			t.Fatal(err)
		}
	}
	ts := NewToolSet(s, "planner")
	steered := int64(0)
	ts.reopenIntentSteer = func(id int64, msg string) error {
		steered = id
		return nil
	}
	res, err := ts.reopenIntent().Call(t.Context(), json.RawMessage(`{"intent_id":`+jsonNumber(ref)+`,"instruction":"continue the download"}`), nil)
	if err != nil || res.IsError {
		t.Fatalf("reopen_intent failed: err=%v res=%s", err, res.Flatten())
	}
	node, err := s.GetNode(ref)
	if err != nil || node == nil || node.State != "open" {
		t.Fatalf("intent not reopened: %+v err=%v", node, err)
	}
	if steered != ref {
		t.Fatalf("instruction was not queued for the resumed intent: %d", steered)
	}
	// A completed intent cannot be reopened (its work is not unfinished).
	doneRef, err := s.AddIntent(map[string]any{"summary": "finished direction"}, 0, nil, "planner")
	if err != nil {
		t.Fatal(err)
	}
	if err := s.SetIntentState(doneRef, "done"); err != nil {
		t.Fatal(err)
	}
	res, err = ts.reopenIntent().Call(t.Context(), json.RawMessage(`{"intent_id":`+jsonNumber(doneRef)+`}`), nil)
	if err != nil || !res.IsError {
		t.Fatalf("done intent was reopened: err=%v res=%s", err, res.Flatten())
	}
}

func TestReportFindingRejectsPlaceholderAndDerivesName(t *testing.T) {
	d := testDB(t)
	t.Cleanup(func() { d.Close() })
	task, err := d.CreateTask("placeholder findings", "fixture", nil, 0, 0)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() {
		_, _ = d.DeleteFindingsByTask(task.ID)
		_ = d.DeleteTask(task.ID)
	})
	exp := d.Exploration(task.ExplorationID)
	ts := NewToolSet(nil, "")
	ts.ts, ts.taskID = exp, task.ID

	for _, body := range []string{
		`{"vulnclass":"misconfiguration","severity":"low","summary":"本轮心跳复核：阻塞未变，无新增目标"}`,
		`{"vulnclass":"misconfiguration","severity":"low","summary":"占位"}`,
		`{"vulnclass":"misconfiguration","severity":"low","summary":"PLACEHOLDER-CHECK: no-op, do not run"}`,
	} {
		res, err := ts.addFinding().Call(t.Context(), json.RawMessage(body), nil)
		if err != nil || !res.IsError {
			t.Fatalf("placeholder finding accepted: err=%v res=%s", err, res.Flatten())
		}
	}
	// A real finding that omits name gets one derived from its summary instead
	// of storing an empty title.
	res, err := ts.addFinding().Call(t.Context(), json.RawMessage(
		`{"vulnclass":"auth_bypass","severity":"high","summary":"Unauthenticated admin API reads customer orders","evidence":"curl -s https://api.example.test/admin/orders returned 200 with 12 rows"}`), nil)
	if err != nil || res.IsError {
		t.Fatalf("real finding rejected: err=%v res=%s", err, res.Flatten())
	}
	got := res.Flatten()
	if !strings.Contains(got, "finding recorded: ") {
		t.Fatalf("unexpected result: %s", got)
	}
	var recorded db.RecordedFinding
	if err := json.Unmarshal([]byte(strings.SplitN(got, "\n", 2)[1]), &recorded); err != nil {
		t.Fatalf("unmarshal recorded finding: %v (%s)", err, got)
	}
	stored, err := d.GetFinding(recorded.FindingID)
	if err != nil || stored == nil {
		t.Fatalf("stored finding missing: %v", err)
	}
	if stored.Name != "Unauthenticated admin API reads customer orders" {
		t.Fatalf("finding name not derived from summary: %q", stored.Name)
	}
}
