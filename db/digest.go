package db

// cold-digest §1/§2.3/§5: persistence for cold-node compression — the round
// counter, cold_since_round stamps, content versions, digest nodes and the
// covers edges that are the source of truth for "which digest folds node X".

import (
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"fmt"
	"maps"
	"slices"
	"strings"
)

// BumpRound advances this exploration's planner-round counter and returns the
// new value (§2.3). Called once per planner wake-up.
func (s *ExplorationStore) BumpRound() (int64, error) {
	var r int64
	err := s.db.QueryRow(`UPDATE explorations SET round_no = round_no + 1 WHERE id=$1 RETURNING round_no`, s.expID).Scan(&r)
	return r, err
}

// RoundNo returns the current planner-round counter.
func (s *ExplorationStore) RoundNo() (int64, error) {
	var r int64
	err := s.db.QueryRow(`SELECT round_no FROM explorations WHERE id=$1`, s.expID).Scan(&r)
	return r, err
}

// ColdStamps returns cold_since_round for every foldable node (intent/fact):
// id → *round (nil when the node is hot / unstamped). Used to compute the ≥R
// debounce and to know which stamps to set/clear this round.
func (s *ExplorationStore) ColdStamps() (map[int64]*int64, error) {
	rows, err := s.db.Query(`SELECT id, cold_since_round FROM exploration_nodes
		WHERE exploration_id=$1 AND kind IN ('intent','fact')`, s.expID)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	out := map[int64]*int64{}
	for rows.Next() {
		var id int64
		var cs sql.NullInt64
		if err := rows.Scan(&id, &cs); err != nil {
			return nil, err
		}
		if cs.Valid {
			v := cs.Int64
			out[id] = &v
		} else {
			out[id] = nil
		}
	}
	return out, rows.Err()
}

// StampOp is one cold_since_round change: Set stamps Round; !Set clears it.
type StampOp struct {
	ID    int64
	Set   bool
	Round int64
}

// ApplyStampOps writes a batch of cold_since_round changes in one transaction.
func (s *ExplorationStore) ApplyStampOps(ops []StampOp) error {
	if len(ops) == 0 {
		return nil
	}
	tx, err := s.db.Begin()
	if err != nil {
		return err
	}
	defer tx.Rollback()
	for _, o := range ops {
		if o.Set {
			if _, err := tx.Exec(`UPDATE exploration_nodes SET cold_since_round=$1 WHERE id=$2 AND exploration_id=$3`, o.Round, o.ID, s.expID); err != nil {
				return err
			}
		} else {
			if _, err := tx.Exec(`UPDATE exploration_nodes SET cold_since_round=NULL WHERE id=$1 AND exploration_id=$2`, o.ID, s.expID); err != nil {
				return err
			}
		}
	}
	return tx.Commit()
}

// ContentVersions returns id → content_version for all nodes (§5.3 signature).
func (s *ExplorationStore) ContentVersions() (map[int64]int, error) {
	rows, err := s.db.Query(`SELECT id, content_version FROM exploration_nodes WHERE exploration_id=$1`, s.expID)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	out := map[int64]int{}
	for rows.Next() {
		var id int64
		var v int
		if err := rows.Scan(&id, &v); err != nil {
			return nil, err
		}
		out[id] = v
	}
	return out, rows.Err()
}

// The input rows supply a digest ID (0 when preparing a new digest) and sorted
// member IDs. Recompute context from the graph in the same SQL snapshot as
// membership, reachability and content. "hot" mirrors agent.coldGraph.hotSet:
// active intents, their ancestors and immediate children, ignoring covers.
// UNION (distinct) also makes a cyclic graph terminate.
const digestStampsSQL = `
, live(id) AS (
    SELECT id FROM exploration_nodes
    WHERE exploration_id=$1 AND kind='intent' AND state IN ('open','running','paused')
), ancestors(id) AS (
    SELECT id FROM live
    UNION
    SELECT e.src_id FROM exploration_edges e JOIN ancestors h ON e.dst_id=h.id
    WHERE e.exploration_id=$1 AND e.rel<>'covers'
), hot(id) AS (
    SELECT id FROM ancestors
    UNION
    SELECT e.dst_id FROM exploration_edges e JOIN live h ON e.src_id=h.id
    WHERE e.exploration_id=$1 AND e.rel<>'covers'
), blocks AS (
    SELECT i.*, ARRAY(
        SELECT DISTINCT e.src_id FROM exploration_edges e
        JOIN exploration_nodes p ON p.id=e.src_id AND p.exploration_id=e.exploration_id
        WHERE e.exploration_id=$1 AND e.rel<>'covers' AND p.kind<>'digest'
          AND e.dst_id=ANY(i.members) AND NOT(e.src_id=ANY(i.members))
        ORDER BY e.src_id
    ) AS anchors
    FROM inputs i
    WHERE cardinality(i.members)>0
      AND NOT EXISTS (SELECT 1 FROM hot h WHERE h.id=ANY(i.members))
), valid AS (
    SELECT b.*, encode(sha256(convert_to(jsonb_build_array(
        b.members, b.anchors, src.records,
        (SELECT jsonb_agg(jsonb_build_array(e.src_id,e.rel,e.dst_id) ORDER BY e.src_id,e.rel,e.dst_id)
         FROM exploration_edges e WHERE e.exploration_id=$1 AND e.rel<>'covers'
           AND (e.src_id=ANY(b.members) OR e.dst_id=ANY(b.members)))
    )::text,'UTF8')),'hex') AS stamp
    FROM blocks b
    CROSS JOIN LATERAL (
        SELECT count(*) AS n, jsonb_agg(jsonb_build_array(
            s.id,s.kind,s.state,s.origin,s.content_version,s.cold_since_round,s.payload
        ) ORDER BY s.id) AS records
        FROM exploration_nodes s
        WHERE s.exploration_id=$1 AND s.id=ANY(b.members || b.anchors)
          AND (s.kind IN ('intent','fact') OR s.id=ANY(b.anchors))
    ) src
    WHERE src.n=cardinality(b.members)+cardinality(b.anchors)
)
`

// DigestInputStamp returns "" if the specified block is no longer current.
// Reuse the same check before generation, under the commit lock and on reads.
func (s *ExplorationStore) DigestInputStamp(ctx context.Context, members, anchors []int64) (string, error) {
	return s.digestInputStamp(ctx, s.db, members, anchors)
}

// pgInt8Array renders ids as a Postgres array literal. Passing the literal as
// text with an explicit ::bigint[] cast keeps the query usable through any
// database/sql driver (including test fakes) instead of requiring the driver
// to decode Go slices.
func pgInt8Array(ids []int64) string {
	if len(ids) == 0 {
		return "{}"
	}
	parts := make([]string, len(ids))
	for i, id := range ids {
		parts[i] = fmt.Sprint(id)
	}
	return "{" + strings.Join(parts, ",") + "}"
}

func (s *ExplorationStore) digestInputStamp(ctx context.Context, q sqlExecQuerier, members, anchors []int64) (string, error) {
	var stamp string
	err := q.QueryRowContext(ctx, `WITH RECURSIVE inputs(did,members) AS (VALUES(0::bigint,$2::text::bigint[]))`+
		digestStampsSQL+`SELECT stamp FROM valid WHERE anchors=COALESCE($3::text::bigint[], '{}'::bigint[])`,
		s.expID, pgInt8Array(members), pgInt8Array(anchors)).Scan(&stamp)
	if err == sql.ErrNoRows {
		return "", nil
	}
	return stamp, err
}

// ActiveDigests returns only bodies whose stored snapshot still matches their
// covers edges and source records. Legacy bodies without a stamp stay in history
// but cannot conceal source nodes or be reused as current.
func (s *ExplorationStore) ActiveDigests() ([]*Node, error) {
	return s.activeDigests(context.Background())
}

func (s *ExplorationStore) activeDigests(ctx context.Context) ([]*Node, error) {
	rows, err := s.db.QueryContext(ctx, `
WITH RECURSIVE inputs(did,members) AS (
    SELECT d.id, array_agg(e.dst_id ORDER BY e.dst_id)
    FROM exploration_nodes d JOIN exploration_edges e
      ON e.src_id=d.id AND e.exploration_id=d.exploration_id AND e.rel='covers'
    WHERE d.exploration_id=$1 AND d.kind='digest' AND d.state='active'
      AND d.payload ? 'input_stamp'
    GROUP BY d.id
)`+digestStampsSQL+`
SELECT `+nodeCols+` FROM exploration_nodes d JOIN valid v ON v.did=d.id
WHERE d.payload->>'input_stamp'=v.stamp
  AND d.payload->'snapshot_members'=to_jsonb(v.members)
  AND d.payload->'anchor_ids'=to_jsonb(v.anchors)
ORDER BY d.id`, s.expID)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	return scanNodes(rows)
}

// DigestMemberIDs is the immutable member list checked by ActiveDigests. A
// second read of covers could pair a body with a newer, different set of IDs.
func (n *Node) DigestMemberIDs() []int64 {
	var payload struct {
		Members []int64 `json:"snapshot_members"`
	}
	if n == nil || n.Kind != KindDigest || json.Unmarshal(n.Payload, &payload) != nil {
		return nil
	}
	return payload.Members
}

// Filter graph/detail results as well as the digest-specific overview. Raw
// records are retained for historical inspection and archive round trips.
func (s *ExplorationStore) filterDigestBodies(ctx context.Context, nodes []*Node) error {
	if !slices.ContainsFunc(nodes, func(n *Node) bool { return n != nil && n.Kind == KindDigest }) {
		return nil
	}
	active, err := s.activeDigests(ctx)
	if err != nil {
		return err
	}
	byID := map[int64]*Node{}
	for _, d := range active {
		byID[d.ID] = d
	}
	for _, n := range nodes {
		if n == nil || n.Kind != KindDigest {
			continue
		}
		if d := byID[n.ID]; d != nil {
			n.Payload, n.State = d.Payload, d.State
		} else {
			n.State = StateDigestSuperseded
			n.Payload = json.RawMessage(`{"stale":true}`)
		}
	}
	return nil
}

// AddDigest stores a directly authored body in a single synchronous operation.
// Background generation must use AddCurrentDigest with its original stamp.
func (s *ExplorationStore) AddDigest(payload map[string]any, memberIDs []int64) (int64, error) {
	ctx := context.Background()
	members := slices.Clone(memberIDs)
	slices.Sort(members)
	anchors, _ := payload["anchor_ids"].([]int64)
	stamp, err := s.DigestInputStamp(ctx, members, anchors)
	if err != nil {
		return 0, err
	}
	return s.AddCurrentDigest(ctx, payload, members, anchors, stamp)
}

var ErrDigestStale = errors.New("digest input changed")

// PreparedDigest is a digest ready to write: the payload (body + member_ids +
// generation + signature, cold-digest §1), the members its covers edges point
// at, and the context anchors used for the input stamp. When ExpectedStamp is
// set, ReplaceDigestsContext validates it in the commit transaction and rejects
// the whole batch with ErrDigestStale if any source changed.
type PreparedDigest struct {
	Payload       map[string]any
	MemberIDs     []int64
	Anchors       []int64
	ExpectedStamp string
}

// insertDigestTx writes one digest node and its covers edges inside an existing
// transaction, binding the payload to the validated input stamp.
func (s *ExplorationStore) insertDigestTx(ctx context.Context, tx *sql.Tx, payload map[string]any, members, anchors []int64, stamp string) (int64, error) {
	record := maps.Clone(payload)
	if record == nil {
		return 0, errors.New("empty digest payload")
	}
	record["input_stamp"] = stamp
	record["snapshot_members"] = members
	record["anchor_ids"] = append([]int64{}, anchors...)
	raw, err := json.Marshal(record)
	if err != nil {
		return 0, err
	}
	var id int64
	if err := tx.QueryRowContext(ctx, `
INSERT INTO exploration_nodes(exploration_id,kind,payload,priority,state,origin)
VALUES ($1,$2,$3,0,$4,'compactor') RETURNING id`, s.expID, KindDigest, string(raw), StateDigestActive).Scan(&id); err != nil {
		return 0, err
	}
	for _, m := range members {
		if m == id {
			continue
		}
		if _, err := tx.ExecContext(ctx, `
INSERT INTO exploration_edges(exploration_id, src_id, rel, dst_id) VALUES ($1,$2,$3,$4)
ON CONFLICT (exploration_id, src_id, rel, dst_id) DO NOTHING`, s.expID, id, RelCovers, m); err != nil {
			return 0, err
		}
	}
	return id, nil
}

// AddCurrentDigest checks the exact input after acquiring the source rows in
// ID order. No row lock is held while generating a body. Missing, modified or
// revived sources reject the entire body, leaving their records visible.
func (s *ExplorationStore) AddCurrentDigest(ctx context.Context, payload map[string]any, members, anchors []int64, expected string) (int64, error) {
	if expected == "" {
		return 0, ErrDigestStale
	}
	tx, err := s.db.BeginTx(ctx, nil)
	if err != nil {
		return 0, err
	}
	defer tx.Rollback()
	ids := append(slices.Clone(members), anchors...)
	if _, err := tx.ExecContext(ctx, `SELECT id FROM exploration_nodes
        WHERE exploration_id=$1 AND id=ANY($2::bigint[]) ORDER BY id FOR UPDATE`, s.expID, ids); err != nil {
		return 0, err
	}
	stamp, err := s.digestInputStamp(ctx, tx, members, anchors)
	if err != nil {
		return 0, err
	}
	if stamp != expected {
		return 0, ErrDigestStale
	}
	id, err := s.insertDigestTx(ctx, tx, payload, members, anchors, stamp)
	if err != nil {
		return 0, err
	}
	return id, tx.Commit()
}

// anchorsOf returns a prepared digest's context anchors, taken from the payload
// the compactor built (digestPayload always records anchor_ids).
func anchorsOf(p PreparedDigest) []int64 {
	if len(p.Anchors) > 0 {
		return slices.Clone(p.Anchors)
	}
	var ids []int64
	switch v := p.Payload["anchor_ids"].(type) {
	case []int64:
		ids = slices.Clone(v)
	case []any:
		for _, x := range v {
			if id, ok := x.(float64); ok {
				ids = append(ids, int64(id))
			}
		}
	}
	return ids
}

// ReplaceDigestsContext supersedes the stale digests and inserts their prepared
// replacements in ONE transaction, so a major recompaction either lands whole
// or not at all. Every prepared block's input stamp is re-validated inside the
// transaction; any changed source aborts the whole batch. A source change that
// commits after this check is caught by ActiveDigests' read-time stamp check.
func (s *ExplorationStore) ReplaceDigestsContext(ctx context.Context, staleIDs []int64, prepared []PreparedDigest) error {
	if len(staleIDs) == 0 && len(prepared) == 0 {
		return nil
	}
	tx, err := s.db.BeginTx(ctx, nil)
	if err != nil {
		return err
	}
	defer tx.Rollback()
	for _, id := range staleIDs {
		if _, err := tx.ExecContext(ctx, `DELETE FROM exploration_edges
			WHERE exploration_id=$1 AND src_id=$2 AND rel=$3`, s.expID, id, RelCovers); err != nil {
			return err
		}
		if _, err := tx.ExecContext(ctx, `UPDATE exploration_nodes SET state=$1 WHERE id=$2 AND exploration_id=$3 AND kind=$4`,
			StateDigestSuperseded, id, s.expID, KindDigest); err != nil {
			return err
		}
	}
	for _, p := range prepared {
		members := slices.Clone(p.MemberIDs)
		slices.Sort(members)
		anchors := anchorsOf(p)
		slices.Sort(anchors)
		stamp, err := s.digestInputStamp(ctx, tx, members, anchors)
		if err != nil {
			return err
		}
		if stamp == "" || (p.ExpectedStamp != "" && stamp != p.ExpectedStamp) {
			return ErrDigestStale
		}
		if _, err := s.insertDigestTx(ctx, tx, p.Payload, members, anchors, stamp); err != nil {
			return err
		}
	}
	return tx.Commit()
}

// CoveredMembers uses the same validated snapshot as the bodies, oldest first.
func (s *ExplorationStore) CoveredMembers() (map[int64]int64, error) {
	active, err := s.ActiveDigests()
	if err != nil {
		return nil, err
	}
	out := map[int64]int64{}
	for _, d := range active {
		for _, m := range d.DigestMemberIDs() {
			if _, seen := out[m]; !seen {
				out[m] = d.ID
			}
		}
	}
	return out, nil
}

// DigestMembers returns the member ids a digest covers (covers edges), sorted.
func (s *ExplorationStore) DigestMembers(digestID int64) ([]int64, error) {
	rows, err := s.db.Query(`SELECT dst_id FROM exploration_edges
		WHERE exploration_id=$1 AND src_id=$2 AND rel=$3`, s.expID, digestID, RelCovers)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var ids []int64
	for rows.Next() {
		var id int64
		if err := rows.Scan(&id); err != nil {
			return nil, err
		}
		ids = append(ids, id)
	}
	slices.Sort(ids)
	return ids, rows.Err()
}

// SupersedeDigests retires digest nodes (state→superseded) AND removes their
// covers edges, atomically, so the active-coverage set (CoveredMembers) never
// double-counts a member during a major recompaction (§5.1). The digest node
// itself is kept (node_detail can still resolve it).
func (s *ExplorationStore) SupersedeDigests(ids []int64) error {
	return s.SupersedeDigestsContext(context.Background(), ids)
}

// SupersedeDigestsContext rolls back if the owning planner stops.
func (s *ExplorationStore) SupersedeDigestsContext(ctx context.Context, ids []int64) error {
	if len(ids) == 0 {
		return nil
	}
	tx, err := s.db.BeginTx(ctx, nil)
	if err != nil {
		return err
	}
	defer tx.Rollback()
	for _, id := range ids {
		if _, err := tx.ExecContext(ctx, `DELETE FROM exploration_edges
			WHERE exploration_id=$1 AND src_id=$2 AND rel=$3`, s.expID, id, RelCovers); err != nil {
			return err
		}
		if _, err := tx.ExecContext(ctx, `UPDATE exploration_nodes SET state=$1 WHERE id=$2 AND exploration_id=$3 AND kind=$4`,
			StateDigestSuperseded, id, s.expID, KindDigest); err != nil {
			return err
		}
	}
	return tx.Commit()
}

// NodeAssets maps each of the given node ids → the asset ids it is anchored to
// (exploration_anchors). Used to group cold digests by asset (§6.2 index).
func (s *ExplorationStore) NodeAssets(ids []int64) (map[int64][]int64, error) {
	out := map[int64][]int64{}
	if len(ids) == 0 {
		return out, nil
	}
	placeholders := make([]string, len(ids))
	args := make([]any, 0, len(ids)+1)
	args = append(args, s.expID)
	for i, id := range ids {
		placeholders[i] = fmt.Sprintf("$%d", i+2)
		args = append(args, id)
	}
	rows, err := s.db.Query(`SELECT a.node_id, a.asset_id
		FROM exploration_anchors a
		JOIN exploration_nodes n ON n.id=a.node_id
		WHERE n.exploration_id=$1 AND a.node_id IN (`+strings.Join(placeholders, ",")+`)`, args...)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	for rows.Next() {
		var node, asset int64
		if err := rows.Scan(&node, &asset); err != nil {
			return nil, err
		}
		out[node] = append(out[node], asset)
	}
	return out, rows.Err()
}
