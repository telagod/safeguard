package agent

import (
	"encoding/json"
	"fmt"
	"testing"

	"github.com/telagod/safeguard/db"
)

func TestHistoricalDigestRemainsReadableAndRevealsRevivedMembers(t *testing.T) {
	ts := guardTaskStore(t)
	id, err := ts.AddNode(db.KindFact, map[string]any{"summary": "historical fact"}, 0, "confirmed", "worker", nil)
	if err != nil {
		t.Fatal(err)
	}
	digest, err := ts.AddDigest(map[string]any{"body": "historical summary"}, []int64{id})
	if err != nil {
		t.Fatal(err)
	}
	shown, _ := coldDigestsRecent(ts, 10)
	if len(shown) != 1 || shown[0]["body"] != "historical summary" || !hiddenMembersFor(ts)(id) {
		t.Fatalf("historical digest not retained: %v", shown)
	}
	tools := NewToolSet(ts, "planner")
	out := callReadJSON(t, tools.expandDigest(), fmt.Sprintf(`{"id":%d}`, digest)).(map[string]any)
	if out["body"] != "historical summary" || len(out["members"].([]any)) != 1 {
		t.Fatalf("historical evidence cannot be expanded: %v", out)
	}
	live, err := ts.AddIntent(map[string]any{"summary": "follow up historical fact"}, 0, nil, "planner")
	if err != nil {
		t.Fatal(err)
	}
	if err := ts.Link(id, db.RelDerivedFrom, live); err != nil {
		t.Fatal(err)
	}
	if hiddenMembersFor(ts)(id) {
		t.Fatal("revived member remains hidden")
	}
	if err := ts.UpdateNodePayload(id, json.RawMessage(`{"summary":"updated fact"}`)); err != nil {
		t.Fatal(err)
	}
	if shown, _ := coldDigestsRecent(ts, 10); len(shown) != 0 {
		t.Fatalf("stale historical summary remains visible: %v", shown)
	}
}
