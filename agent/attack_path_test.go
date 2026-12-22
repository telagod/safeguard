package agent

import (
	"encoding/json"
	"strings"
	"testing"

	"github.com/telagod/safeguard/db"
)

func TestRecordAndListAttackPathsTools(t *testing.T) {
	ts := guardTaskStore(t)
	tsx := NewToolSet(ts, "worker")
	factID := addGuardNode(t, ts, db.KindFact, map[string]any{"summary": "SSRF reaches metadata"}, "confirmed")
	findingID := addGuardNode(t, ts, db.KindFinding, map[string]any{"name": "Cloud role exposure", "vulnclass": "cloud_iam_leak"}, "confirmed")

	body, _ := json.Marshal(map[string]any{
		"from_kind": "fact", "from_id": factID,
		"to_kind": "finding", "to_id": findingID,
		"relation": "enables", "status": "evidence_backed",
		"evidence_refs": []string{"traffic:1700000000-0001"}, "confidence": "observed",
	})
	res := callGuardTool(t, tsx.recordAttackEdge(), string(body))
	if res.IsError {
		t.Fatalf("record_attack_edge failed: %s", res.Flatten())
	}
	var edge db.AttackPathEdge
	if err := json.Unmarshal([]byte(res.Flatten()), &edge); err != nil || edge.ID <= 0 || edge.Status != "evidence_backed" {
		t.Fatalf("edge = %+v err=%v raw=%s", edge, err, res.Flatten())
	}
	res = callGuardTool(t, tsx.listAttackPaths(), `{"limit":10}`)
	if res.IsError {
		t.Fatalf("list_attack_paths failed: %s", res.Flatten())
	}
	var graph db.AttackPathGraph
	if err := json.Unmarshal([]byte(res.Flatten()), &graph); err != nil || len(graph.Edges) != 1 || len(graph.Paths) == 0 {
		t.Fatalf("graph = %+v err=%v raw=%s", graph, err, res.Flatten())
	}
	if !graph.Paths[0].EvidenceBacked {
		t.Fatalf("path not evidence_backed: %+v", graph.Paths[0])
	}
}

func TestPocRunRequiresSandboxAndValidInput(t *testing.T) {
	ts := guardTaskStore(t)
	tsx := NewToolSet(ts, "worker")
	res := callGuardTool(t, tsx.pocRun(), `{}`)
	if !res.IsError || !strings.Contains(res.Flatten(), "script is required") {
		t.Fatalf("empty script: %s", res.Flatten())
	}
	res = callGuardTool(t, tsx.pocRun(), `{"script":"print(1)"}`)
	if !res.IsError || !strings.Contains(res.Flatten(), "SAFEGUARD_SANDBOX=required") {
		t.Fatalf("non-sandbox poc_run: %s", res.Flatten())
	}
}
