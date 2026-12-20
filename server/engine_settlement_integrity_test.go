package server

import (
	"context"
	"errors"
	"fmt"
	"strings"
	"testing"
	"time"

	"github.com/Autumn-27/norma/llm"
	"github.com/telagod/safeguard/agent"
)

func TestBudgetWorkerMeterLivesOnlyForItsOwnRound(t *testing.T) {
	setSyntheticDispatchBudget(t, "200000")
	e := NewEngine(nil)
	task := &Task{ID: "87"}
	type scopeKey struct{}
	parent, cancel := context.WithTimeout(context.WithValue(t.Context(), scopeKey{}, "fixture"), time.Minute)
	defer cancel()
	parent, stop := context.WithCancelCause(parent)
	defer stop(nil)
	for range 2 {
		worker, finish, err := e.reserveWorker(parent, task.ID)
		if err != nil {
			t.Fatal(err)
		}
		ctx := e.execContextFor(worker, task.ID)
		meter := agent.IntentBudgetMeter(ctx)
		if meter == nil || meter != agent.IntentBudgetMeter(worker) || !agent.BudgetAllowsCall(ctx) {
			t.Fatal("worker lost its current reservation")
		}
		meter.Record(llm.Usage{InputTokens: 17})
		finish()
		if agent.BudgetAllowsCall(ctx) {
			t.Fatal("finished reservation still permitted calls")
		}
	}
	base := e.execContextFor(parent, task.ID)
	want, _ := parent.Deadline()
	if got, ok := base.Deadline(); !ok || !got.Equal(want) || base.Value(scopeKey{}) != "fixture" || agent.IntentBudgetMeter(base) != nil {
		t.Fatal("cached task context changed scope or deadline, or retained a worker meter")
	}
	ctx, round, ok := e.reservePlannerRound(base, task, false, false)
	if !ok || !agent.BudgetAllowsCall(ctx) {
		t.Fatal("finished worker leaked into planner")
	}
	round.Record(llm.Usage{OutputTokens: 11})
	round.Finish()
	if st := e.budgetFor(task.ID).State(); st.Spent != (agent.Spend{Tokens: 45, Turns: 3}) || st.InFlight != 0 {
		t.Fatalf("usage or reservations crossed rounds: %+v", st)
	}
	cause := errors.New("fixture cancellation")
	stop(cause)
	if !errors.Is(context.Cause(ctx), cause) {
		t.Fatal("parent cancellation no longer reaches the task")
	}
}

// The only provider in these tests returns plain fixture text. No worker
// loops run. The callback can change the database during the final decision.
func syntheticFinalPlanner(t *testing.T, e *Engine, first func()) *planningLoopProvider {
	t.Helper()
	provider := &planningLoopProvider{response: func(call int, _ llm.CompletionRequest) (llm.Message, string, error) {
		if call == 1 && first != nil {
			first()
		}
		return planningText("The fixture comparison is incomplete."), "end_turn", nil
	}}
	p := agent.NewPlanner(provider, "fixture", t.TempDir(), nil, 100000, 1)
	p.SetNonStreaming(func() bool { return true })
	e.SetAuthoritativeAgentResolver(func(*Task) (*agent.Planner, *agent.Worker) { return p, nil })
	return provider
}

func TestBudgetDeadlineAdmissionChecksActualBalance(t *testing.T) {
	for _, tc := range []struct{ name, taskTokens, intentTokens string }{
		{"worker limit only", "", "15000"},
		{"task limit", "200000", ""},
	} {
		t.Run(tc.name, func(t *testing.T) {
			setSyntheticDispatchBudget(t, tc.taskTokens)
			t.Setenv("SAFEGUARD_INTENT_BUDGET_TOKENS", tc.intentTokens)
			m, task, e := planningLoopFixture(t)
			l := e.budgetFor(task.ID)
			provider := syntheticFinalPlanner(t, e, nil)
			e.settleTask(t.Context(), task, false)
			if provider.calls.Load() == 0 || m.TaskStatus(task.ID) != "timeout" {
				t.Fatalf("deadline decision missing, calls=%d state=%s", provider.calls.Load(), m.TaskStatus(task.ID))
			}
			if !e.budgetBlocksPlan(task.ID) || !e.budgetBlocksClaim(task.ID) || e.budgetReadmissionError(task.ID, false) == nil ||
				l.StartPlannerRound(true) != nil || e.budgetReadmissionError(task.ID, true) != nil {
				t.Fatal("time limit confused with exhaustion, or the old run was unsealed")
			}
			s := &Server{m: m, engine: e, ctx: t.Context()}
			if _, err := s.admitTaskWhen(task, "resume", false, true); err == nil || !strings.Contains(err.Error(), "timed out") {
				t.Fatalf("automatic admission changed a timeout: %v", err)
			}
			if tc.taskTokens != "" {
				l.RestoreSpend(agent.Spend{Tokens: 130000})
				if e.budgetReadmissionError(task.ID, true) == nil {
					t.Fatal("explicit admission would consume the protected reserve")
				}
			} else {
				// An unavailable provider keeps the fixture in FIFO. Exercise the
				// admission transaction without starting a fresh run or any worker.
				defer restoreConcurrencySetting(t, m)()
				if err := m.SetConcurrency(true, 1); err != nil {
					t.Fatal(err)
				}
				e.SetAuthoritativeAgentResolver(func(*Task) (*agent.Planner, *agent.Worker) { return nil, nil })
				if queued, err := s.admitTask(task, "resume"); err != nil || !queued || !task.lifecycleSnapshot().Queued {
					t.Fatalf("explicit admission was denied a funded queue position: %v %v", queued, err)
				}
				return
			}
			l.MarkUnavailable()
			if !errors.Is(e.budgetReadmissionError(task.ID, true), errBudgetUnknown) || e.budgetFor(task.ID) != l {
				t.Fatal("unavailable history granted a fresh allowance")
			}
		})
	}
}

func TestSettlementConflictRequiresReview(t *testing.T) {
	for _, cause := range []string{"revision", "storage"} {
		t.Run(cause, func(t *testing.T) {
			setSyntheticDispatchBudget(t, "200000")
			m, task, e := planningLoopFixture(t)
			id := mustTaskID(t, task.ID)
			original := e.execContextFor(t.Context(), task.ID)
			if cause == "revision" {
				var editErr error
				provider := syntheticFinalPlanner(t, e, func() {
					_, editErr = task.Store.AddGoal(map[string]any{"text": "second fixture"}, "fixture")
				})
				e.settleTask(t.Context(), task, false)
				if provider.calls.Load() == 0 || editErr != nil {
					t.Fatalf("fixture edit failed: %v", editErr)
				}
			} else {
				name := fmt.Sprintf("test_settlement_refuse_%d", id)
				_, err := m.pg.Exec(fmt.Sprintf(`CREATE FUNCTION %s() RETURNS trigger LANGUAGE plpgsql AS $$
 BEGIN RAISE EXCEPTION 'synthetic write failure'; END $$;
 CREATE TRIGGER %s BEFORE UPDATE OF status ON tasks FOR EACH ROW WHEN (OLD.id=%d AND NEW.status='timeout') EXECUTE FUNCTION %s()`, name, name, id, name))
				if err != nil {
					t.Fatal(err)
				}
				t.Cleanup(func() { _, _ = m.pg.Exec("DROP FUNCTION IF EXISTS " + name + "() CASCADE") })
				e.budgetFor(task.ID).RestoreSpend(agent.Spend{Tokens: 240000})
				if !e.budgetStop(t.Context(), task) {
					t.Fatal("hard exhaustion failed to block")
				}
			}
			var paused, complete bool
			var status, endReason string
			if err := m.pg.QueryRow(`SELECT paused,status,completed_at IS NOT NULL,COALESCE(end_reason,'') FROM tasks WHERE id=$1`, id).Scan(&paused, &status, &complete, &endReason); err != nil {
				t.Fatal(err)
			}
			if !paused || !e.IsPaused(task.ID) || !task.lifecycleSnapshot().Paused || status != "running" || complete || endReason != "" || original.Err() == nil {
				t.Fatalf("failed decision became terminal or runnable: %s paused=%t complete=%t reason=%q", status, paused, complete, endReason)
			}
			state, err := task.Store.PlanningProgress(t.Context())
			if err != nil || state.State != "needs_attention" || state.NextCheck != nil || !strings.Contains(state.Reason, "Review required") {
				t.Fatalf("review state missing: %+v %v", state, err)
			}
			var failures, success int
			if err := m.pg.QueryRow(`SELECT count(*) FILTER(WHERE is_error AND summary LIKE '%Review required%'),
 count(*) FILTER(WHERE summary LIKE '%task stopped (final state%') FROM activity WHERE exploration_id=$1`, task.ExpID).Scan(&failures, &success); err != nil || failures != 1 || success != 0 {
				t.Fatalf("misleading activity: errors=%d success=%d err=%v", failures, success, err)
			}
			// A new Engine has neither the original marker nor the ledger.
			// Both must refuse to clear the review state on ordinary admission.
			for _, engine := range []*Engine{e, NewEngine(m)} {
				s := &Server{m: m, engine: engine, ctx: t.Context()}
				for _, manual := range []bool{false, true} {
					if _, err := s.admitTaskWhen(task, "resume", manual, false); err == nil || err.Error() != state.Reason || !task.lifecycleSnapshot().Paused {
						t.Fatalf("review was silently cleared, manual=%t err=%v", manual, err)
					}
				}
			}
		})
	}
}

func TestSettlementDoesNotReclassifyAnotherRun(t *testing.T) {
	setSyntheticDispatchBudget(t, "")
	m, task, e := planningLoopFixture(t)
	marker := &settleMarker{active: true, deadline: true}
	e.settling.Store(task.ID, &settleMarker{active: true})
	e.blockSettlement(task, marker, "stale fixture")
	if task.lifecycleSnapshot().Paused || e.IsPaused(task.ID) {
		t.Fatal("old marker stopped a newer run")
	}
	e.settling.Store(task.ID, marker)
	if err := m.EnqueueTask(task.ID, "resume"); err != nil {
		t.Fatal(err)
	}
	e.blockSettlement(task, marker, "queued fixture")
	if !task.lifecycleSnapshot().Queued || task.lifecycleSnapshot().Paused {
		t.Fatal("settlement removed a queued task")
	}
	if err := m.ApplyTaskPause(task.ID); err != nil {
		t.Fatal(err)
	}
	e.blockSettlement(task, marker, "paused fixture")
	if !task.lifecycleSnapshot().Paused || e.settlementReview(task, true) != nil {
		t.Fatal("settlement took ownership of a user pause")
	}
}

func TestSettlementPauseDuringResolutionStopsBeforeFinalReservation(t *testing.T) {
	setSyntheticDispatchBudget(t, "200000")
	m, task, e := planningLoopFixture(t)
	var pauseErr error
	e.SetAuthoritativeAgentResolver(func(*Task) (*agent.Planner, *agent.Worker) {
		pauseErr = m.ApplyTaskPause(task.ID)
		return new(agent.Planner), nil // no provider, a call would fail
	})
	e.settleTask(t.Context(), task, false)
	if pauseErr != nil || !task.lifecycleSnapshot().Paused || e.isSettling(task.ID) || !e.budgetFor(task.ID).State().Plan {
		t.Fatalf("pause lost or final reserve consumed after pause: %v", pauseErr)
	}
}
