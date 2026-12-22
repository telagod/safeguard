package db

import (
	"database/sql"
	"encoding/json"
	"errors"
	"fmt"
	"sort"
	"strings"
	"time"
)

// AttackPathEdge is one evidence-aware kill-chain edge between two graph
// entities. It is deliberately separate from exploration_edges (which records
// lineage): an attack-path edge says "A enables B" or "B requires A", with the
// evidence that supports or refutes the claim.
type AttackPathEdge struct {
	ID            int64     `json:"id"`
	TaskID        int64     `json:"task_id"`
	ExplorationID int64     `json:"exploration_id"`
	FromKind      string    `json:"from_kind"`
	FromID        int64     `json:"from_id"`
	ToKind        string    `json:"to_kind"`
	ToID          int64     `json:"to_id"`
	Relation      string    `json:"relation"`
	EvidenceRefs  []string  `json:"evidence_refs"`
	Confidence    string    `json:"confidence"`
	Status        string    `json:"status"`
	Note          string    `json:"note,omitempty"`
	CreatedBy     string    `json:"created_by,omitempty"`
	CreatedAt     time.Time `json:"created_at"`
	UpdatedAt     time.Time `json:"updated_at"`
}

// AttackPathEdgeInput is the write shape for AddAttackPathEdge.
type AttackPathEdgeInput struct {
	ExplorationID int64
	FromKind      string
	FromID        int64
	ToKind        string
	ToID          int64
	Relation      string
	EvidenceRefs  []string
	Confidence    string
	Status        string
	Note          string
	CreatedBy     string
}

// AttackPathNode is one node in a derived attack path.
type AttackPathNode struct {
	Kind     string `json:"kind"`
	ID       int64  `json:"id"`
	Label    string `json:"label,omitempty"`
	State    string `json:"state,omitempty"`
	NodeKind string `json:"node_kind,omitempty"`
}

// AttackPath is a derived chain of edges. EvidenceBacked is true only when every
// edge in the chain is evidence_backed.
type AttackPath struct {
	Nodes          []AttackPathNode  `json:"nodes"`
	Edges          []*AttackPathEdge `json:"edges"`
	EvidenceBacked bool              `json:"evidence_backed"`
	Score          int               `json:"score"`
}

// AttackPathGraph is the read model returned by BuildAttackPaths.
type AttackPathGraph struct {
	ExplorationID int64             `json:"exploration_id"`
	Edges         []*AttackPathEdge `json:"edges"`
	Paths         []AttackPath      `json:"paths"`
	Counts        map[string]int    `json:"counts"`
}

var validAttackPathKinds = map[string]bool{
	"fact": true, "finding": true, "intent": true, "goal": true, "asset": true,
}

var validAttackPathRelations = map[string]bool{
	"enables": true, "requires": true, "proves": true, "leads_to": true,
}

func normalizeAttackPathKind(kind string) string {
	return strings.ToLower(strings.TrimSpace(kind))
}

func normalizeAttackPathRelation(rel string) string {
	return strings.ToLower(strings.TrimSpace(rel))
}

func normalizeAttackPathConfidence(v string) string {
	switch strings.ToLower(strings.TrimSpace(v)) {
	case "observed":
		return "observed"
	default:
		return "inferred"
	}
}

func normalizeAttackPathStatus(v string) string {
	switch strings.ToLower(strings.TrimSpace(v)) {
	case "evidence_backed", "evidence-backed", "confirmed":
		return "evidence_backed"
	case "refuted":
		return "refuted"
	default:
		return "hypothesis"
	}
}

func cleanEvidenceRefs(refs []string) []string {
	seen := map[string]bool{}
	out := make([]string, 0, len(refs))
	for _, ref := range refs {
		ref = strings.TrimSpace(ref)
		if ref == "" || seen[ref] {
			continue
		}
		seen[ref] = true
		out = append(out, ref)
	}
	return out
}

func scanAttackPathEdge(sc interface{ Scan(...any) error }) (*AttackPathEdge, error) {
	var e AttackPathEdge
	var refsRaw string
	if err := sc.Scan(
		&e.ID, &e.TaskID, &e.ExplorationID, &e.FromKind, &e.FromID,
		&e.ToKind, &e.ToID, &e.Relation, &refsRaw, &e.Confidence,
		&e.Status, &e.Note, &e.CreatedBy, &e.CreatedAt, &e.UpdatedAt,
	); err != nil {
		return nil, err
	}
	if refsRaw != "" {
		_ = json.Unmarshal([]byte(refsRaw), &e.EvidenceRefs)
	}
	if e.EvidenceRefs == nil {
		e.EvidenceRefs = []string{}
	}
	return &e, nil
}

const attackPathEdgeCols = `id, task_id, exploration_id, from_kind, from_id, to_kind, to_id, relation, evidence_refs, confidence, status, note, created_by, created_at, updated_at`

// AddAttackPathEdge validates and upserts one edge. Evidence-backed edges require
// at least one evidence reference; refuted edges require a note explaining why.
func (d *DB) AddAttackPathEdge(in AttackPathEdgeInput) (*AttackPathEdge, error) {
	if d == nil || d.DB == nil {
		return nil, errors.New("database unavailable")
	}
	if in.ExplorationID <= 0 {
		return nil, errors.New("exploration_id is required")
	}
	fromKind := normalizeAttackPathKind(in.FromKind)
	toKind := normalizeAttackPathKind(in.ToKind)
	if !validAttackPathKinds[fromKind] || !validAttackPathKinds[toKind] {
		return nil, fmt.Errorf("kind must be one of fact, finding, intent, goal, asset")
	}
	if in.FromID <= 0 || in.ToID <= 0 {
		return nil, errors.New("from_id and to_id are required")
	}
	if fromKind == toKind && in.FromID == in.ToID {
		return nil, errors.New("an attack-path edge cannot connect a node to itself")
	}
	rel := normalizeAttackPathRelation(in.Relation)
	if !validAttackPathRelations[rel] {
		return nil, fmt.Errorf("relation must be one of enables, requires, proves, leads_to")
	}
	confidence := normalizeAttackPathConfidence(in.Confidence)
	status := normalizeAttackPathStatus(in.Status)
	refs := cleanEvidenceRefs(in.EvidenceRefs)
	note := strings.TrimSpace(in.Note)
	if status == "evidence_backed" && len(refs) == 0 {
		return nil, errors.New("evidence_backed edges require at least one evidence_refs entry")
	}
	if status == "refuted" && note == "" {
		return nil, errors.New("refuted edges require a note")
	}

	var taskID int64
	if err := d.QueryRow(`SELECT id FROM tasks WHERE exploration_id=$1 AND deleted_at IS NULL`, in.ExplorationID).Scan(&taskID); err != nil {
		if errors.Is(err, sql.ErrNoRows) {
			return nil, errors.New("task not found for exploration")
		}
		return nil, err
	}
	if err := d.validateAttackPathEndpoint(in.ExplorationID, fromKind, in.FromID); err != nil {
		return nil, fmt.Errorf("from endpoint: %w", err)
	}
	if err := d.validateAttackPathEndpoint(in.ExplorationID, toKind, in.ToID); err != nil {
		return nil, fmt.Errorf("to endpoint: %w", err)
	}
	refsJSON, _ := json.Marshal(refs)
	createdBy := strings.TrimSpace(in.CreatedBy)
	if createdBy == "" {
		createdBy = "agent"
	}
	row := d.QueryRow(`
INSERT INTO attack_path_edges
  (task_id, exploration_id, from_kind, from_id, to_kind, to_id, relation,
   evidence_refs, confidence, status, note, created_by)
VALUES ($1,$2,$3,$4,$5,$6,$7,$8::jsonb,$9,$10,$11,$12)
ON CONFLICT (exploration_id, from_kind, from_id, to_kind, to_id, relation)
DO UPDATE SET
  evidence_refs = EXCLUDED.evidence_refs,
  confidence = EXCLUDED.confidence,
  status = EXCLUDED.status,
  note = EXCLUDED.note,
  created_by = EXCLUDED.created_by,
  updated_at = now()
RETURNING `+attackPathEdgeCols,
		taskID, in.ExplorationID, fromKind, in.FromID, toKind, in.ToID, rel,
		string(refsJSON), confidence, status, note, createdBy)
	return scanAttackPathEdge(row)
}

func (d *DB) validateAttackPathEndpoint(explorationID int64, kind string, id int64) error {
	switch kind {
	case "asset":
		var exists bool
		if err := d.QueryRow(`SELECT EXISTS(SELECT 1 FROM assets WHERE id=$1)`, id).Scan(&exists); err != nil {
			return err
		}
		if !exists {
			return fmt.Errorf("asset %d not found", id)
		}
		return nil
	default:
		var exists bool
		if err := d.QueryRow(`SELECT EXISTS(SELECT 1 FROM exploration_nodes WHERE id=$1 AND exploration_id=$2)`, id, explorationID).Scan(&exists); err != nil {
			return err
		}
		if !exists {
			return fmt.Errorf("%s node %d not found in this exploration", kind, id)
		}
		return nil
	}
}

// AddAttackPathEdge binds the exploration id and writes one edge.
func (s *ExplorationStore) AddAttackPathEdge(in AttackPathEdgeInput) (*AttackPathEdge, error) {
	if s == nil || s.db == nil {
		return nil, errors.New("exploration store unavailable")
	}
	in.ExplorationID = s.expID
	return s.db.AddAttackPathEdge(in)
}

// ListAttackPathEdges lists the exploration's attack-path edges.
func (s *ExplorationStore) ListAttackPathEdges(limit int) ([]*AttackPathEdge, error) {
	if s == nil || s.db == nil {
		return nil, errors.New("exploration store unavailable")
	}
	return s.db.ListAttackPathEdges(s.expID, limit)
}

// BuildAttackPaths derives the exploration's attack-path graph.
func (s *ExplorationStore) BuildAttackPaths(limit int) (*AttackPathGraph, error) {
	if s == nil || s.db == nil {
		return nil, errors.New("exploration store unavailable")
	}
	return s.db.BuildAttackPaths(s.expID, limit)
}

// ListAttackPathEdges returns the edges of one exploration in stable order.
func (d *DB) ListAttackPathEdges(explorationID int64, limit int) ([]*AttackPathEdge, error) {
	if d == nil || d.DB == nil {
		return nil, errors.New("database unavailable")
	}
	if limit <= 0 || limit > 2000 {
		limit = 500
	}
	rows, err := d.Query(`SELECT `+attackPathEdgeCols+`
FROM attack_path_edges WHERE exploration_id=$1
ORDER BY status='evidence_backed' DESC, id ASC LIMIT $2`, explorationID, limit)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	out := make([]*AttackPathEdge, 0)
	for rows.Next() {
		e, err := scanAttackPathEdge(rows)
		if err != nil {
			return nil, err
		}
		out = append(out, e)
	}
	return out, rows.Err()
}

// BuildAttackPaths derives simple chains (up to 4 edges) from the stored edges.
// It is read-only and never invents edges: a path's EvidenceBacked flag is true
// only when every edge in the chain is evidence_backed.
func (d *DB) BuildAttackPaths(explorationID int64, limit int) (*AttackPathGraph, error) {
	edges, err := d.ListAttackPathEdges(explorationID, 2000)
	if err != nil {
		return nil, err
	}
	if limit <= 0 || limit > 100 {
		limit = 20
	}
	g := &AttackPathGraph{
		ExplorationID: explorationID,
		Edges:         edges,
		Paths:         []AttackPath{},
		Counts:        map[string]int{},
	}
	for _, e := range edges {
		g.Counts[e.Status]++
	}
	if len(edges) == 0 {
		return g, nil
	}

	nodeKey := func(kind string, id int64) string {
		return kind + ":" + fmt.Sprintf("%d", id)
	}
	adj := map[string][]*AttackPathEdge{}
	indeg := map[string]int{}
	nodes := map[string]AttackPathNode{}
	addNode := func(kind string, id int64) {
		k := nodeKey(kind, id)
		if _, ok := nodes[k]; !ok {
			nodes[k] = AttackPathNode{Kind: kind, ID: id}
		}
	}
	for _, e := range edges {
		if e.Status == "refuted" {
			continue
		}
		from := nodeKey(e.FromKind, e.FromID)
		to := nodeKey(e.ToKind, e.ToID)
		addNode(e.FromKind, e.FromID)
		addNode(e.ToKind, e.ToID)
		adj[from] = append(adj[from], e)
		indeg[to]++
	}
	// Sort adjacency deterministically: evidence-backed first, then id.
	for k := range adj {
		sort.SliceStable(adj[k], func(i, j int) bool {
			a, b := adj[k][i], adj[k][j]
			if (a.Status == "evidence_backed") != (b.Status == "evidence_backed") {
				return a.Status == "evidence_backed"
			}
			return a.ID < b.ID
		})
	}
	var starts []string
	for k := range nodes {
		if indeg[k] == 0 {
			starts = append(starts, k)
		}
	}
	sort.Strings(starts)
	if len(starts) == 0 {
		// Cycle-only graph: start from every node deterministically.
		for k := range nodes {
			starts = append(starts, k)
		}
		sort.Strings(starts)
	}

	var paths []AttackPath
	var dfs func(cur string, visited map[string]bool, chain []*AttackPathEdge)
	dfs = func(cur string, visited map[string]bool, chain []*AttackPathEdge) {
		if len(paths) >= limit*4 {
			return
		}
		if len(chain) > 0 {
			path := AttackPath{Edges: append([]*AttackPathEdge(nil), chain...)}
			path.EvidenceBacked = true
			path.Score = 0
			seenNodes := map[string]bool{}
			for _, e := range chain {
				fk := nodeKey(e.FromKind, e.FromID)
				tk := nodeKey(e.ToKind, e.ToID)
				if !seenNodes[fk] {
					seenNodes[fk] = true
					path.Nodes = append(path.Nodes, nodes[fk])
				}
				if !seenNodes[tk] {
					seenNodes[tk] = true
					path.Nodes = append(path.Nodes, nodes[tk])
				}
				if e.Status == "evidence_backed" {
					path.Score += 10
				} else {
					path.EvidenceBacked = false
					path.Score += 2
				}
			}
			path.Score += len(chain)
			paths = append(paths, path)
		}
		if len(chain) >= 4 {
			return
		}
		for _, e := range adj[cur] {
			next := nodeKey(e.ToKind, e.ToID)
			if visited[next] {
				continue
			}
			visited[next] = true
			dfs(next, visited, append(chain, e))
			delete(visited, next)
		}
	}
	for _, start := range starts {
		visited := map[string]bool{start: true}
		dfs(start, visited, nil)
	}
	sort.SliceStable(paths, func(i, j int) bool {
		if paths[i].EvidenceBacked != paths[j].EvidenceBacked {
			return paths[i].EvidenceBacked
		}
		if paths[i].Score != paths[j].Score {
			return paths[i].Score > paths[j].Score
		}
		if len(paths[i].Edges) != len(paths[j].Edges) {
			return len(paths[i].Edges) > len(paths[j].Edges)
		}
		return paths[i].Edges[0].ID < paths[j].Edges[0].ID
	})
	if len(paths) > limit {
		paths = paths[:limit]
	}
	g.Paths = paths
	if err := d.enrichAttackPathNodes(g); err != nil {
		return nil, err
	}
	return g, nil
}

func (d *DB) enrichAttackPathNodes(g *AttackPathGraph) error {
	if g == nil || len(g.Paths) == 0 {
		return nil
	}
	expID := g.ExplorationID
	expIDs := map[int64]bool{}
	assetIDs := map[int64]bool{}
	for _, p := range g.Paths {
		for _, n := range p.Nodes {
			if n.Kind == "asset" {
				assetIDs[n.ID] = true
			} else {
				expIDs[n.ID] = true
			}
		}
	}
	nodeInfo := map[string]AttackPathNode{}
	if len(expIDs) > 0 {
		ids := make([]int64, 0, len(expIDs))
		for id := range expIDs {
			ids = append(ids, id)
		}
		rows, err := d.Query(`SELECT id, kind, state, payload FROM exploration_nodes WHERE exploration_id=$1 AND id = ANY($2::bigint[])`, expID, ids)
		if err != nil {
			return err
		}
		defer rows.Close()
		for rows.Next() {
			var id int64
			var kind, state string
			var raw []byte
			if err := rows.Scan(&id, &kind, &state, &raw); err != nil {
				return err
			}
			var p map[string]any
			_ = json.Unmarshal(raw, &p)
			label := attackPathLabel(kind, p)
			nodeInfo[kind+":"+fmt.Sprintf("%d", id)] = AttackPathNode{Kind: kind, ID: id, Label: label, State: state, NodeKind: kind}
		}
		if err := rows.Err(); err != nil {
			return err
		}
	}
	if len(assetIDs) > 0 {
		ids := make([]int64, 0, len(assetIDs))
		for id := range assetIDs {
			ids = append(ids, id)
		}
		rows, err := d.Query(`SELECT id, COALESCE(NULLIF(url,''), NULLIF(domain,''), NULLIF(ip,''), NULLIF(app_name,''), '') FROM assets WHERE id = ANY($1::bigint[])`, ids)
		if err != nil {
			return err
		}
		defer rows.Close()
		for rows.Next() {
			var id int64
			var label string
			if err := rows.Scan(&id, &label); err != nil {
				return err
			}
			nodeInfo["asset:"+fmt.Sprintf("%d", id)] = AttackPathNode{Kind: "asset", ID: id, Label: label, NodeKind: "asset"}
		}
		if err := rows.Err(); err != nil {
			return err
		}
	}
	for pi := range g.Paths {
		for ni := range g.Paths[pi].Nodes {
			n := &g.Paths[pi].Nodes[ni]
			key := n.Kind + ":" + fmt.Sprintf("%d", n.ID)
			if info, ok := nodeInfo[key]; ok {
				n.Label = info.Label
				n.State = info.State
				n.NodeKind = info.NodeKind
			}
		}
	}
	return nil
}

func attackPathLabel(kind string, p map[string]any) string {
	pick := func(keys ...string) string {
		for _, k := range keys {
			if v, ok := p[k].(string); ok && strings.TrimSpace(v) != "" {
				return strings.TrimSpace(v)
			}
		}
		return ""
	}
	switch kind {
	case "finding":
		return pick("name", "vulnclass", "summary")
	case "fact":
		if subtype, _ := p["subtype"].(string); subtype == "capability" {
			holder := pick("holder")
			verb := pick("verb")
			object := pick("object")
			if holder != "" || verb != "" || object != "" {
				return strings.TrimSpace(holder + " " + verb + " " + object)
			}
		}
		return pick("summary", "hypothesis", "text")
	case "intent":
		return pick("summary", "description")
	case "goal":
		return pick("text", "summary")
	default:
		return pick("summary", "name", "text")
	}
}
