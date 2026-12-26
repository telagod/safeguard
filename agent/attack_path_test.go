package agent

import (
	"encoding/json"
	"strings"
	"testing"

	actool "github.com/Autumn-27/norma/tool"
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

func TestPocRunValidatesInputAndRunsLocallyWhenSandboxOff(t *testing.T) {
	ts := guardTaskStore(t)
	tsx := NewToolSet(ts, "worker")
	res := callGuardTool(t, tsx.pocRun(), `{}`)
	if !res.IsError || !strings.Contains(res.Flatten(), "script is required") {
		t.Fatalf("empty script: %s", res.Flatten())
	}
	// With no sandbox (SAFEGUARD_SANDBOX=off) poc_run falls back to local
	// execution through the same Bash path the agent uses, so a PoC still runs
	// when the deployment has no runner.
	previous := CurrentSandboxExecutor()
	SetSandboxExecutor(nil)
	t.Cleanup(func() { SetSandboxExecutor(previous) })
	in, _ := json.Marshal(map[string]any{"script": "print(2+2)"})
	res, err := tsx.pocRun().Call(t.Context(), in, &actool.ToolContext{WorkingDir: t.TempDir()})
	if err != nil || res.IsError {
		t.Fatalf("off-mode poc_run failed: %v %s", err, res.Flatten())
	}
	var out struct {
		OK       bool   `json:"ok"`
		ExitCode int    `json:"exit_code"`
		Stdout   string `json:"stdout"`
		Stderr   string `json:"stderr"`
	}
	if err := json.Unmarshal([]byte(res.Flatten()), &out); err != nil || !out.OK || out.ExitCode != 0 || strings.TrimSpace(out.Stdout) != "4" {
		t.Fatalf("off-mode poc_run output = %s", res.Flatten())
	}
	// A failing script must keep the real exit code and separate streams.
	in, _ = json.Marshal(map[string]any{"script": "import sys; sys.stderr.write('boom\\n'); sys.exit(3)"})
	res, err = tsx.pocRun().Call(t.Context(), in, &actool.ToolContext{WorkingDir: t.TempDir()})
	if err != nil || res.IsError {
		t.Fatalf("off-mode failing poc_run: %v %s", err, res.Flatten())
	}
	out = struct {
		OK       bool   `json:"ok"`
		ExitCode int    `json:"exit_code"`
		Stdout   string `json:"stdout"`
		Stderr   string `json:"stderr"`
	}{}
	if err := json.Unmarshal([]byte(res.Flatten()), &out); err != nil || out.OK || out.ExitCode != 3 || !strings.Contains(out.Stderr, "boom") || strings.Contains(out.Stdout, "boom") {
		t.Fatalf("off-mode failing poc_run output = %s", res.Flatten())
	}
}
