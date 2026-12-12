package agent

import (
	"encoding/json"
	"fmt"
	"strings"
	"testing"
	"time"

	"github.com/telagod/safeguard/db"
)

func TestRenderIntentTaskStripsEmbeddedFindingCapsule(t *testing.T) {
	payload, _ := json.Marshal(map[string]any{
		"summary":           "Verify boundary",
		"source_finding_id": 77,
		"finding_capsule": map[string]any{
			"finding_id": 77,
			"evidence":   strings.Repeat("heavy-evidence-", 100),
		},
	})
	rendered := renderIntentTask(&db.Node{ID: 15, Payload: payload})
	if strings.Contains(rendered, "heavy-evidence-") {
		t.Fatalf("renderIntentTask still includes bulky finding_capsule in system[1]")
	}
	if !strings.Contains(rendered, `"finding_capsule_mounted":true`) || !strings.Contains(rendered, `"source_finding_id":77`) {
		t.Fatalf("renderIntentTask missing mounted marker or source_finding_id: %s", rendered)
	}
}

func TestRenderGraphOverviewBoundsColdDigestsWithoutMutatingInput(t *testing.T) {
	longBody := strings.Repeat("digest-line-", 40)
	orig := []map[string]any{{"id": int64(9), "body": longBody, "member_count": 5}}
	data := map[string]any{"cold_digests": orig}
	env := newDataEnvelope()

	out := renderGraphOverview(data, env)
	if strings.Contains(out, longBody) {
		t.Fatalf("expected planner cold_digests preview to be bounded under 300 runes")
	}
	if !strings.Contains(out, `"body_truncated":true`) || !strings.Contains(out, "expand_digest") {
		t.Fatalf("expected truncated marker and expand_digest hint, got %s", out)
	}
	if orig[0]["body"] != longBody {
		t.Fatalf("renderGraphOverview mutated caller cold_digests slice")
	}
}

func TestFactOnlyBlockCapsDisplayedEntries(t *testing.T) {
	store := guardTaskStore(t)
	for i := 0; i < 16; i++ {
		id := addGuardNode(t, store, db.KindIntent, map[string]any{"summary": fmt.Sprintf("Done intent %d", i)}, "done")
		fid := addGuardNode(t, store, db.KindFact, map[string]any{"summary": fmt.Sprintf("Fact %d", i)}, "confirmed")
		_ = store.Link(id, db.RelYields, fid)
	}
	env := newDataEnvelope()
	block := factOnlyBlock(store, env)
	if !strings.Contains(block, "16 finished intent(s)") || !strings.Contains(block, "showing newest 12 of 16") {
		t.Fatalf("unexpected factOnlyBlock header: %s", block)
	}
	if count := strings.Count(block, "fact(s)):"); count != 12 {
		t.Fatalf("expected 12 capped entries in factOnlyBlock, got %d:\n%s", count, block)
	}
}

func TestPlannerRoundInputWithClockPlacesClockAtEnd(t *testing.T) {
	now := time.Unix(1_800_000_000, 0)
	tc := TaskClock{DeadlineUnix: now.Add(300 * time.Second).Unix(), BudgetSeconds: 1000}
	out := plannerRoundInputWithClock("LEAD", "\n[OVERVIEW]", "", "GOAL", "", tc)
	ovIdx := strings.Index(out, "[OVERVIEW]")
	goalIdx := strings.Index(out, "Task goal: GOAL")
	clkIdx := strings.Index(out, "remaining_seconds=")
	if ovIdx < 0 || goalIdx <= ovIdx || clkIdx <= goalIdx {
		t.Fatalf("expected volatile clock at end after overview+goal, indices ov=%d goal=%d clk=%d", ovIdx, goalIdx, clkIdx)
	}
}

func TestPlannerHasWorkerProgressExcludesOriginFact(t *testing.T) {
	if plannerHasWorkerProgress(1, map[string]any{"facts": 1, "done_intents_total": 0}) {
		t.Fatalf("turn-0 origin fact alone must not drop planner Bash/WebFetch")
	}
	if !plannerHasWorkerProgress(1, map[string]any{"facts": 2, "done_intents_total": 0}) {
		t.Fatalf("expected worker fact beyond origin to mark progress")
	}
	if !plannerHasWorkerProgress(1, map[string]any{"facts": 1, "done_intents_total": 1}) {
		t.Fatalf("expected finished intent to mark progress")
	}
	if !plannerHasWorkerProgress(0, map[string]any{"facts": 1, "done_intents_total": 0}) {
		t.Fatalf("expected non-origin fact when origin=0 to mark progress")
	}
}
