package agent

import (
	"github.com/Autumn-27/norma/llm"
	"sync"
	"testing"
)

func TestBudgetAtomicWorkerReservations(t *testing.T) {
	for _, task := range []Budget{NewBudget(70_000, 0), NewBudget(0, 12), NewBudget(70_000, 12)} {
		l := NewBudgetLedger(task, NewBudget(0, 0))
		const n = 48
		var wg sync.WaitGroup
		gate := make(chan struct{})
		meters := make(chan *IntentMeter, n)
		for range n {
			wg.Add(1)
			go func() {
				defer wg.Done()
				<-gate
				if m := l.StartIntent(); m != nil {
					meters <- m
				}
			}()
		}
		close(gate)
		wg.Wait()
		if len(meters) != 1 {
			t.Fatalf("admitted %d concurrent runs", len(meters))
		}
		m := <-meters
		state := l.State()
		if state.InFlight != 1 || state.Dispatch || state.Plan || l.BeginBudgetSettlement() {
			t.Fatal("pending reservation reused or triggered premature settlement")
		}
		if task.Tokens != Unlimited && (state.Reserved.Tokens != 50_000 || state.Available.Tokens != 0 || m.Remaining().Tokens != 50_000) {
			t.Fatalf("bad token reservation: %+v", state)
		}
		if task.Turns != Unlimited && (state.Reserved.Turns != 10 || state.Available.Turns != 0 || m.Remaining().Turns != 10) {
			t.Fatalf("bad turn reservation: %+v", state)
		}
		m.Record(llm.Usage{InputTokens: 7_000})
		if task.Tokens != Unlimited && l.State().Reserved.Tokens != 43_000 {
			t.Fatal("reported use did not replace corresponding reservation")
		}
		m.Finish()
		m.Finish()
		state = l.State()
		if state.Reserved != (Spend{}) || state.Spent != (Spend{7_000, 1, 0}) || state.InFlight != 0 || !state.Dispatch {
			t.Fatalf("settlement duplicated or leaked capacity: %+v", state)
		}
	}
}

func TestBudgetReservationsOutOfOrderAndFinalRound(t *testing.T) {
	l := NewBudgetLedger(NewBudget(120_000, 22), NewBudget(0, 0))
	first, second := l.StartIntent(), l.StartIntent()
	if first == nil || second == nil || l.StartIntent() != nil {
		t.Fatal("admitted beyond available capacity")
	}
	second.Record(llm.Usage{OutputTokens: 10_000})
	second.Finish()
	second.Finish()
	if st := l.State(); st.Reserved != (Spend{50_000, 10, 0}) || st.Spent != (Spend{10_000, 1, 0}) {
		t.Fatalf("out-of-order settlement modified sibling: %+v", st)
	}
	first.Record(llm.Usage{InputTokens: 30_000})
	first.Finish()
	final := l.StartPlannerRound(true)
	if final == nil || l.StartPlannerRound(true) != nil || l.StartIntent() != nil {
		t.Fatal("final round not exclusive")
	}
	if final.Remaining().Tokens != 20_000 {
		t.Fatal("final round exceeded reserve")
	}
	final.Record(llm.Usage{InputTokens: 20_000})
	if !final.Exhausted() {
		t.Fatal("final round can reuse reserve")
	}
	final.Finish()
	if s := l.State(); s.Reserved != (Spend{}) || s.InFlight != 0 {
		t.Fatal("final reservation leaked")
	}
}
