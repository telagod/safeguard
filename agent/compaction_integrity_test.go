package agent

import (
	"context"
	"encoding/json"
	"strings"
	"testing"
	"time"

	"github.com/Autumn-27/norma/llm"
	"github.com/telagod/safeguard/db"
)

// A local callback permits a deterministic change between rendering the source
// material and receiving the generated body. No request leaves the test.
type digestFixtureProvider struct {
	llm.Provider
	during func(context.Context)
}

func (p *digestFixtureProvider) Complete(ctx context.Context, _ llm.CompletionRequest) (llm.Message, string, llm.Usage, error) {
	p.during(ctx)
	return llm.UserText("synthetic-third-detail"), "end_turn", llm.Usage{}, nil
}

func digestFixtureBlock(t *testing.T) (*db.ExplorationStore, block) {
	t.Helper()
	ts := guardTaskStore(t)
	anchor, err := ts.AddGoal(map[string]any{"text": "sample parent"}, "fixture")
	if err != nil {
		t.Fatal(err)
	}
	b := block{Anchors: []int64{anchor}}
	for _, summary := range []string{"first", "second", "synthetic-third-detail"} {
		id, err := ts.AddNode(db.KindFact, map[string]any{"summary": summary}, 0, "confirmed", "fixture", nil)
		if err != nil {
			t.Fatal(err)
		}
		if err := ts.Link(anchor, "yields", id); err != nil {
			t.Fatal(err)
		}
		b.Members = append(b.Members, id)
	}
	return ts, b
}

// A draft is bound to the exact inputs it was rendered from: replacing the
// stale digests in one transaction re-validates the stamps, so any change made
// while the model was running discards the whole draft.
func TestDigestIntegrityChangesDiscardWholeDraft(t *testing.T) {
	for _, change := range []string{"unchanged", "revived", "member-version", "anchor-content", "relationship"} {
		t.Run(change, func(t *testing.T) {
			ts, b := digestFixtureBlock(t)
			g, nodes, err := loadColdGraph(ts)
			if err != nil {
				t.Fatal(err)
			}
			cv, err := ts.ContentVersions()
			if err != nil {
				t.Fatal(err)
			}
			calls := 0
			provider := &digestFixtureProvider{during: func(context.Context) {
				calls++
				switch change {
				case "revived":
					live, e := ts.AddIntent(map[string]any{"summary": "active"}, 0, nil, "fixture")
					if e != nil {
						t.Fatal(e)
					}
					err = ts.Link(b.Members[2], "spawns", live)
				case "member-version":
					// The rendered sentence is identical, but the stored version changes.
					err = ts.UpdateNodePayload(b.Members[2], nodes[b.Members[2]].Payload)
				case "anchor-content":
					err = ts.UpdateNodePayload(b.Anchors[0], json.RawMessage(`{"text":"updated"}`))
				case "relationship":
					err = ts.Link(b.Members[0], "derived_from", b.Members[1])
				}
				if err != nil {
					t.Fatal(err)
				}
			}}
			c := NewCompactor(provider, "fixture")
			p, failure := c.prepareBlock(t.Context(), ts, g, b, nodes, cv, 1)
			if failure != nil {
				t.Fatalf("prepareBlock: %v", failure.err)
			}
			replaceBatch(t.Context(), ts, nodes, nil, []db.PreparedDigest{p})
			if calls != 1 {
				t.Fatalf("generations=%d", calls)
			}
			stored, err := ts.Nodes(100)
			if err != nil {
				t.Fatal(err)
			}
			var digest int64
			for _, n := range stored {
				if n.Kind == db.KindDigest {
					digest = n.ID
				}
			}
			if change != "unchanged" {
				if digest != 0 {
					t.Fatal("stale draft should never have been published")
				}
				return
			}
			shown, _ := coldDigestsRecent(ts, 10)
			if digest == 0 || len(shown) != 1 || shown[0]["member_count"] != 3 {
				t.Fatalf("expected three-member digest, got %v", shown)
			}
			if err := ts.UpdateNodePayload(b.Anchors[0], json.RawMessage(`{"text":"updated later"}`)); err != nil {
				t.Fatal(err)
			}
			if active, err := ts.ActiveDigests(); err != nil || len(active) != 0 {
				t.Fatalf("invalidated digest still active: %v %v", active, err)
			}
			if covered, err := ts.CoveredMembers(); err != nil || len(covered) != 0 {
				t.Fatalf("invalidated body still hides members: %v %v", covered, err)
			}
			if d, err := ts.GetNode(digest); err != nil || d.State != db.StateDigestSuperseded || strings.Contains(string(d.Payload), "synthetic-third-detail") {
				t.Fatal("stale body visible in node detail", err)
			}
			if d, _, _ := NewToolSet(ts, "planner").resolveDigest(digest); d != nil {
				t.Fatal("stale digest remained expandable")
			}
		})
	}
}

// Compaction runs in a detached goroutine with its own deadline, so a planner
// round that ends (or is cancelled) while the model is still streaming does not
// abort a nearly finished digest — and a change made meanwhile still discards it.
func TestDigestIntegrityDetachedCompaction(t *testing.T) {
	for _, change := range []string{"publish", "member-version"} {
		t.Run(change, func(t *testing.T) {
			ts, b := digestFixtureBlock(t)
			_, nodes, err := loadColdGraph(ts)
			if err != nil {
				t.Fatal(err)
			}
			started := make(chan struct{})
			release := make(chan struct{})
			provider := &digestFixtureProvider{during: func(ctx context.Context) {
				close(started)
				<-release
				if change == "member-version" {
					if err := ts.UpdateNodePayload(b.Members[2], nodes[b.Members[2]].Payload); err != nil {
						t.Error(err)
					}
				}
			}}
			c := NewCompactor(provider, "fixture")
			c.n = 1
			c.params.R = 0
			ctx, cancel := context.WithCancel(t.Context())
			c.OnPlannerRound(ctx, ts)
			select {
			case <-started:
			case <-time.After(3 * time.Second):
				t.Fatal("background draft did not start")
			}
			cancel() // planner round ends while the provider is still running
			close(release)
			deadline := time.Now().Add(5 * time.Second)
			for {
				c.mu.Lock()
				running := c.running[ts.ID()]
				c.mu.Unlock()
				if !running {
					break
				}
				if time.Now().After(deadline) {
					t.Fatal("background compaction not released")
				}
				time.Sleep(20 * time.Millisecond)
			}
			active, err := ts.ActiveDigests()
			if err != nil {
				t.Fatal(err)
			}
			if change == "publish" {
				if len(active) != 1 {
					t.Fatalf("detached compaction did not publish after planner cancel: %v", active)
				}
			} else if len(active) != 0 {
				t.Fatalf("stale draft published after member change: %v", active)
			}
		})
	}
}
