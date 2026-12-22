package agent

import (
	"context"
	"encoding/json"
	"strings"

	actool "github.com/Autumn-27/norma/tool"
	"github.com/telagod/safeguard/db"
)

// recordAttackEdge records an evidence-aware kill-chain edge between two graph
// entities. It complements the lineage edges (derived_from/yields/proves) with
// explicit "A enables B" / "B requires A" semantics that the planner and UI can
// traverse as attack paths.
func (t *ToolSet) recordAttackEdge() actool.CoreTool {
	schema := obj(map[string]any{
		"from_kind": map[string]any{"type": "string", "enum": []string{"fact", "finding", "intent", "goal", "asset"}, "description": "kind of the source node"},
		"from_id":   idp("source node id (exploration node id, or asset id when from_kind=asset)"),
		"to_kind":   map[string]any{"type": "string", "enum": []string{"fact", "finding", "intent", "goal", "asset"}, "description": "kind of the target node"},
		"to_id":     idp("target node id (exploration node id, or asset id when to_kind=asset)"),
		"relation":  map[string]any{"type": "string", "enum": []string{"enables", "requires", "proves", "leads_to"}, "description": "how the source relates to the target"},
		"evidence_refs": map[string]any{
			"type":        "array",
			"items":       str("evidence reference, e.g. traffic:<id>, fact:<id>, finding:<id>, asset:<id>"),
			"description": "required for status=evidence_backed; cite the fact/finding/traffic that supports this edge",
		},
		"confidence": map[string]any{"type": "string", "enum": []string{"observed", "inferred"}, "description": "observed (directly seen) or inferred (reasoned)"},
		"status":     map[string]any{"type": "string", "enum": []string{"hypothesis", "evidence_backed", "refuted"}, "description": "hypothesis by default; evidence_backed requires evidence_refs; refuted requires note"},
		"note":       str("why this edge holds, or why it was refuted"),
	}, "from_kind", "from_id", "to_kind", "to_id", "relation")
	return t.writeExpTool("record_attack_edge",
		"Record an evidence-aware attack-path edge between two graph entities (fact/finding/intent/goal/asset). Use enables/requires/leads_to to capture how one capability or finding unlocks the next step, and proves for evidence that establishes a node. Evidence-backed edges require evidence_refs; unverified guesses stay status=hypothesis. This is separate from lineage edges (derived_from/yields) and does not replace record_fact/report_finding.",
		schema, func(_ context.Context, in json.RawMessage) (actool.Result, error) {
			var a struct {
				FromKind     string   `json:"from_kind"`
				FromID       int64    `json:"from_id"`
				ToKind       string   `json:"to_kind"`
				ToID         int64    `json:"to_id"`
				Relation     string   `json:"relation"`
				EvidenceRefs []string `json:"evidence_refs"`
				Confidence   string   `json:"confidence"`
				Status       string   `json:"status"`
				Note         string   `json:"note"`
			}
			if err := json.Unmarshal(in, &a); err != nil {
				return actool.Errorf("invalid input: " + err.Error()), nil
			}
			edge, err := t.ts.AddAttackPathEdge(db.AttackPathEdgeInput{
				FromKind:     strings.TrimSpace(a.FromKind),
				FromID:       a.FromID,
				ToKind:       strings.TrimSpace(a.ToKind),
				ToID:         a.ToID,
				Relation:     strings.TrimSpace(a.Relation),
				EvidenceRefs: a.EvidenceRefs,
				Confidence:   a.Confidence,
				Status:       a.Status,
				Note:         a.Note,
				CreatedBy:    t.worker,
			})
			if err != nil {
				return actool.Errorf("record_attack_edge: " + err.Error()), nil
			}
			return jsonResult(edge)
		})
}

// listAttackPaths returns the derived attack-path graph for this task.
func (t *ToolSet) listAttackPaths() actool.CoreTool {
	schema := obj(map[string]any{
		"limit": intp("maximum number of derived paths to return (default 20, max 100)"),
	})
	return t.readExpTool("list_attack_paths",
		"Read the task's evidence-aware attack-path graph: recorded edges and derived chains (up to 4 edges). Use it to see which multi-step chains are evidence-backed versus still hypotheses, and to choose the next step that unlocks the goal. Edges are written with record_attack_edge; lineage edges remain in graph_overview.",
		schema, func(_ context.Context, in json.RawMessage) (actool.Result, error) {
			var a struct {
				Limit int `json:"limit"`
			}
			if len(in) > 0 {
				_ = json.Unmarshal(in, &a)
			}
			g, err := t.ts.BuildAttackPaths(a.Limit)
			if err != nil {
				return actool.Errorf("list_attack_paths: " + err.Error()), nil
			}
			return jsonResult(g)
		})
}
