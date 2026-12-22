package server

import (
	"strconv"
	"testing"

	"github.com/telagod/safeguard/db"
)

func TestTaskAttackPathsEndpoint(t *testing.T) {
	skipWithoutDSN(t)
	g := newGateServer(t)
	task := g.newTask(t, db.TaskCreateOptions{})
	tid, _ := strconv.ParseInt(task.ID, 10, 64)
	row, err := g.m.pg.GetTask(tid)
	if err != nil || row == nil {
		t.Fatalf("get task: %v", err)
	}
	ts := g.m.pg.Exploration(row.ExplorationID)
	factID, err := ts.AddNode(db.KindFact, map[string]any{"summary": "SSRF reaches metadata"}, 0, "confirmed", "worker", nil)
	if err != nil {
		t.Fatal(err)
	}
	findingID, err := ts.AddNode(db.KindFinding, map[string]any{"name": "Cloud role exposure", "vulnclass": "cloud_iam_leak"}, 0, "confirmed", "worker", nil)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := ts.AddAttackPathEdge(db.AttackPathEdgeInput{
		FromKind: "fact", FromID: factID, ToKind: "finding", ToID: findingID,
		Relation: "enables", Status: "evidence_backed",
		EvidenceRefs: []string{"traffic:1700000000-0001"}, Confidence: "observed",
	}); err != nil {
		t.Fatal(err)
	}

	code, out := g.do(t, "GET", "/api/tasks/"+task.ID+"/attack-paths", "")
	if code != 200 {
		t.Fatalf("GET attack-paths = %d: %v", code, out)
	}
	edges, _ := out["edges"].([]any)
	if len(edges) != 1 {
		t.Fatalf("edges = %v, want 1", out["edges"])
	}
	paths, _ := out["paths"].([]any)
	if len(paths) == 0 {
		t.Fatalf("paths missing: %v", out)
	}
	first, _ := paths[0].(map[string]any)
	if backed, _ := first["evidence_backed"].(bool); !backed {
		t.Fatalf("path not evidence_backed: %v", first)
	}
	if code, _ := g.do(t, "GET", "/api/tasks/999999999/attack-paths", ""); code != 404 {
		t.Errorf("missing task status = %d, want 404", code)
	}
}
