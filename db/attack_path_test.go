package db

import (
	"strconv"
	"strings"
	"testing"
)

func TestAttackPathEdgesValidateAndBuildEvidenceBackedChains(t *testing.T) {
	d, err := Open(testDSN(t))
	if err != nil {
		SkipPGUnavailable(t, err)
	}
	defer d.Close()

	tk, err := d.CreateTaskWithOptions("attack path test", "prove a multi-step chain", TaskCreateOptions{})
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = d.DeleteTask(tk.ID) }()
	ts := d.Exploration(tk.ExplorationID)

	factID, err := ts.AddNode(KindFact, map[string]any{"summary": "SSRF reaches metadata service"}, 0, "confirmed", "worker", nil)
	if err != nil {
		t.Fatal(err)
	}
	findingID, err := ts.AddNode(KindFinding, map[string]any{"name": "AWS role credential exposure", "vulnclass": "cloud_iam_leak"}, 0, "confirmed", "worker", nil)
	if err != nil {
		t.Fatal(err)
	}
	goalID, err := ts.AddNode(KindGoal, map[string]any{"text": "obtain cloud data"}, 0, "open", "goals", nil)
	if err != nil {
		t.Fatal(err)
	}

	// Evidence-backed edge requires evidence refs.
	if _, err := ts.AddAttackPathEdge(AttackPathEdgeInput{
		FromKind: "fact", FromID: factID, ToKind: "finding", ToID: findingID,
		Relation: "enables", Status: "evidence_backed",
	}); err == nil || !strings.Contains(err.Error(), "evidence_refs") {
		t.Fatalf("expected evidence_refs validation error, got %v", err)
	}
	// Self edge rejected.
	if _, err := ts.AddAttackPathEdge(AttackPathEdgeInput{
		FromKind: "fact", FromID: factID, ToKind: "fact", ToID: factID, Relation: "enables",
	}); err == nil {
		t.Fatal("expected self-edge rejection")
	}
	// Missing node rejected.
	if _, err := ts.AddAttackPathEdge(AttackPathEdgeInput{
		FromKind: "fact", FromID: 999999999, ToKind: "finding", ToID: findingID, Relation: "enables",
	}); err == nil {
		t.Fatal("expected missing endpoint rejection")
	}
	// Refuted edge requires a note.
	if _, err := ts.AddAttackPathEdge(AttackPathEdgeInput{
		FromKind: "fact", FromID: factID, ToKind: "finding", ToID: findingID,
		Relation: "enables", Status: "refuted",
	}); err == nil || !strings.Contains(err.Error(), "note") {
		t.Fatalf("expected refuted note validation error, got %v", err)
	}

	e1, err := ts.AddAttackPathEdge(AttackPathEdgeInput{
		FromKind: "fact", FromID: factID, ToKind: "finding", ToID: findingID,
		Relation: "enables", Status: "evidence_backed",
		EvidenceRefs: []string{"traffic:1700000000-0001", "fact:42"},
		Confidence:   "observed", Note: "metadata response proves the role", CreatedBy: "worker",
	})
	if err != nil {
		t.Fatal(err)
	}
	if e1.TaskID != tk.ID || e1.ExplorationID != tk.ExplorationID || e1.Status != "evidence_backed" {
		t.Fatalf("unexpected edge: %+v", e1)
	}
	if len(e1.EvidenceRefs) != 2 {
		t.Fatalf("evidence refs = %v", e1.EvidenceRefs)
	}

	// A hypothesis edge makes the derived chain not evidence-backed.
	e2, err := ts.AddAttackPathEdge(AttackPathEdgeInput{
		FromKind: "finding", FromID: findingID, ToKind: "goal", ToID: goalID,
		Relation: "leads_to", Status: "hypothesis", Confidence: "inferred",
		Note: "role may read the target bucket",
	})
	if err != nil {
		t.Fatal(err)
	}
	if e2.Status != "hypothesis" {
		t.Fatalf("status = %q", e2.Status)
	}
	g, err := ts.BuildAttackPaths(20)
	if err != nil {
		t.Fatal(err)
	}
	if len(g.Edges) != 2 || len(g.Paths) == 0 {
		t.Fatalf("graph edges=%d paths=%d", len(g.Edges), len(g.Paths))
	}
	var chain *AttackPath
	for i := range g.Paths {
		if len(g.Paths[i].Edges) == 2 {
			chain = &g.Paths[i]
			break
		}
	}
	if chain == nil {
		t.Fatalf("no 2-edge chain in %+v", g.Paths)
	}
	if chain.EvidenceBacked {
		t.Fatalf("chain with a hypothesis edge must not be evidence_backed: %+v", chain)
	}
	if len(chain.Nodes) != 3 {
		t.Fatalf("chain nodes = %+v", chain.Nodes)
	}
	if chain.Nodes[0].Label == "" || chain.Nodes[1].Label == "" || chain.Nodes[2].Label == "" {
		t.Fatalf("chain labels missing: %+v", chain.Nodes)
	}

	// Upgrading the second edge to evidence_backed makes the chain evidence-backed
	// and upserts the existing row instead of duplicating it.
	if _, err := ts.AddAttackPathEdge(AttackPathEdgeInput{
		FromKind: "finding", FromID: findingID, ToKind: "goal", ToID: goalID,
		Relation: "leads_to", Status: "evidence_backed",
		EvidenceRefs: []string{"finding:" + strconv.FormatInt(findingID, 10)}, Confidence: "observed",
	}); err != nil {
		t.Fatal(err)
	}
	edges, err := ts.ListAttackPathEdges(100)
	if err != nil || len(edges) != 2 {
		t.Fatalf("edges after upsert = %d err=%v", len(edges), err)
	}
	g, err = ts.BuildAttackPaths(20)
	if err != nil {
		t.Fatal(err)
	}
	foundBacked := false
	for _, p := range g.Paths {
		if len(p.Edges) == 2 && p.EvidenceBacked {
			foundBacked = true
		}
	}
	if !foundBacked {
		t.Fatalf("expected evidence-backed 2-edge chain, got %+v", g.Paths)
	}
}
