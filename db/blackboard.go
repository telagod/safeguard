package db

import (
	"encoding/json"
	"errors"
	"fmt"
	"net/url"
	"sort"
	"strings"
	"time"
)

// CapabilityHandle represents an unlocked, usable credential or exploit primitive
// registered on the task intelligence blackboard. secret_plain is encrypted at rest
// using colCapHandleSecret (db/secrets.go).
type CapabilityHandle struct {
	ID              int64          `json:"id"`
	TaskID          *int64         `json:"task_id,omitempty"`
	SourceFindingID *int64         `json:"source_finding_id,omitempty"`
	Kind            string         `json:"kind"`
	Label           string         `json:"label"`
	TargetScope     string         `json:"target_scope"`
	SecretPlain     string         `json:"secret_plain,omitempty"`
	SecretMasked    string         `json:"secret_masked,omitempty"`
	Capabilities    map[string]any `json:"capabilities,omitempty"`
	Liveness        string         `json:"liveness"`
	CreatedAt       time.Time      `json:"created_at"`
	UpdatedAt       time.Time      `json:"updated_at"`
}

type CapabilityHandleInput struct {
	TaskID          *int64
	SourceFindingID *int64
	Kind            string
	Label           string
	TargetScope     string
	SecretPlain     string
	Capabilities    map[string]any
	Liveness        string
}

func ValidCapabilityKind(kind string) string {
	switch strings.ToLower(strings.TrimSpace(kind)) {
	case "api_key", "cookie", "jwt", "sa_json", "ssrf_primitive", "ssh_key", "session", "other":
		return strings.ToLower(strings.TrimSpace(kind))
	default:
		return "api_key"
	}
}

func ValidCapabilityLiveness(liveness string) string {
	switch strings.ToLower(strings.TrimSpace(liveness)) {
	case "verified_live", "quota_limited", "observed_usable", "unverified", "revoked":
		return strings.ToLower(strings.TrimSpace(liveness))
	default:
		return "unverified"
	}
}

// MaskSecretValue returns the plaintext secret unchanged; output masking is
// disabled so operators can inspect full credentials.
func MaskSecretValue(plain string) string {
	return strings.TrimSpace(plain)
}

func scanCapabilityHandle(row interface{ Scan(...any) error }) (*CapabilityHandle, error) {
	var h CapabilityHandle
	var capsRaw string
	var sealedSecret string
	if err := row.Scan(
		&h.ID, &h.TaskID, &h.SourceFindingID, &h.Kind, &h.Label, &h.TargetScope,
		&sealedSecret, &capsRaw, &h.Liveness, &h.CreatedAt, &h.UpdatedAt,
	); err != nil {
		return nil, err
	}
	if sealedSecret != "" {
		plain, err := openSecret(colCapHandleSecret, sealedSecret)
		if err != nil {
			return nil, err
		}
		h.SecretPlain = plain
		h.SecretMasked = MaskSecretValue(plain)
	}
	if capsRaw != "" {
		_ = json.Unmarshal([]byte(capsRaw), &h.Capabilities)
	}
	if h.Capabilities == nil {
		h.Capabilities = map[string]any{}
	}
	return &h, nil
}

const capabilityHandleCols = `id, task_id, source_finding_id, kind, label, target_scope, secret_plain, capabilities, liveness, created_at, updated_at`

// UpsertCapabilityHandle registers or updates a capability handle on the blackboard.
// secret_plain is encrypted at rest via colCapHandleSecret.
func (d *DB) UpsertCapabilityHandle(in CapabilityHandleInput) (*CapabilityHandle, error) {
	if d == nil || d.DB == nil {
		return nil, errors.New("database unavailable")
	}
	kind := ValidCapabilityKind(in.Kind)
	liveness := ValidCapabilityLiveness(in.Liveness)
	label := strings.TrimSpace(in.Label)
	scope := strings.TrimSpace(in.TargetScope)
	plain := strings.TrimSpace(in.SecretPlain)
	if label == "" {
		label = kind
		if scope != "" {
			label += " (" + scope + ")"
		}
	}
	caps := in.Capabilities
	if caps == nil {
		caps = map[string]any{}
	}
	capsBytes, err := json.Marshal(caps)
	if err != nil {
		return nil, err
	}
	sealed, err := sealSecret(colCapHandleSecret, plain)
	if err != nil {
		return nil, err
	}

	// Dedup by (task_id, source_finding_id) when source_finding_id is set.
	if in.SourceFindingID != nil && *in.SourceFindingID > 0 {
		var existingID int64
		var q string
		var args []any
		if in.TaskID != nil && *in.TaskID > 0 {
			q = `SELECT id FROM capability_handles WHERE task_id=$1 AND source_finding_id=$2 ORDER BY id DESC LIMIT 1`
			args = []any{*in.TaskID, *in.SourceFindingID}
		} else {
			q = `SELECT id FROM capability_handles WHERE task_id IS NULL AND source_finding_id=$1 ORDER BY id DESC LIMIT 1`
			args = []any{*in.SourceFindingID}
		}
		if err := d.QueryRow(q, args...).Scan(&existingID); err == nil && existingID > 0 {
			// Merge capabilities and preserve existing secret if incoming secret is empty.
			var prevSealed, prevCapsRaw string
			_ = d.QueryRow(`SELECT secret_plain, capabilities FROM capability_handles WHERE id=$1`, existingID).Scan(&prevSealed, &prevCapsRaw)
			if sealed == "" && prevSealed != "" {
				sealed = prevSealed
			}
			mergedCaps := map[string]any{}
			if prevCapsRaw != "" {
				_ = json.Unmarshal([]byte(prevCapsRaw), &mergedCaps)
			}
			for k, v := range caps {
				mergedCaps[k] = v
			}
			capsBytes, _ = json.Marshal(mergedCaps)
			return scanCapabilityHandle(d.QueryRow(`
UPDATE capability_handles
   SET kind=$2,
       label=CASE WHEN $3<>'' THEN $3 ELSE label END,
       target_scope=CASE WHEN $4<>'' THEN $4 ELSE target_scope END,
       secret_plain=$5,
       capabilities=$6,
       liveness=$7
 WHERE id=$1
RETURNING `+capabilityHandleCols, existingID, kind, label, scope, sealed, string(capsBytes), liveness))
		}
	}

	// Dedup by matching decrypted secret_plain on the same task.
	if plain != "" && in.TaskID != nil && *in.TaskID > 0 {
		existing, _ := d.ListCapabilityHandles(*in.TaskID, false)
		for _, ex := range existing {
			if ex.SecretPlain == plain && ex.Kind == kind {
				mergedCaps := map[string]any{}
				for k, v := range ex.Capabilities {
					mergedCaps[k] = v
				}
				for k, v := range caps {
					mergedCaps[k] = v
				}
				capsBytes, _ = json.Marshal(mergedCaps)
				return scanCapabilityHandle(d.QueryRow(`
UPDATE capability_handles
   SET label=CASE WHEN $2<>'' THEN $2 ELSE label END,
       target_scope=CASE WHEN $3<>'' THEN $3 ELSE target_scope END,
       capabilities=$4,
       liveness=$5,
       source_finding_id=COALESCE($6, source_finding_id)
 WHERE id=$1
RETURNING `+capabilityHandleCols, ex.ID, label, scope, string(capsBytes), liveness, in.SourceFindingID))
			}
		}
	}

	return scanCapabilityHandle(d.QueryRow(`
INSERT INTO capability_handles(task_id, source_finding_id, kind, label, target_scope, secret_plain, capabilities, liveness)
VALUES ($1,$2,$3,$4,$5,$6,$7,$8)
RETURNING `+capabilityHandleCols, in.TaskID, in.SourceFindingID, kind, label, scope, sealed, string(capsBytes), liveness))
}

// ListCapabilityHandles returns handles belonging to taskID (and direct source tasks if includeSources).
func (d *DB) ListCapabilityHandles(taskID int64, includeSources bool) ([]*CapabilityHandle, error) {
	if d == nil || d.DB == nil || taskID <= 0 {
		return nil, nil
	}
	var q string
	if includeSources {
		q = `SELECT ` + capabilityHandleCols + ` FROM capability_handles
WHERE task_id = $1
   OR task_id IN (SELECT source_task_id FROM task_relations WHERE task_id=$1)
ORDER BY CASE liveness WHEN 'verified_live' THEN 0 WHEN 'quota_limited' THEN 1 WHEN 'observed_usable' THEN 2 WHEN 'unverified' THEN 3 ELSE 4 END, id DESC LIMIT 100`
	} else {
		q = `SELECT ` + capabilityHandleCols + ` FROM capability_handles
WHERE task_id = $1
ORDER BY CASE liveness WHEN 'verified_live' THEN 0 WHEN 'quota_limited' THEN 1 WHEN 'observed_usable' THEN 2 WHEN 'unverified' THEN 3 ELSE 4 END, id DESC LIMIT 100`
	}
	rows, err := d.Query(q, taskID)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var out []*CapabilityHandle
	for rows.Next() {
		h, err := scanCapabilityHandle(rows)
		if err != nil {
			return nil, err
		}
		out = append(out, h)
	}
	return out, rows.Err()
}

// GetCapabilityHandlesByIDs loads specific handles (with decrypted SecretPlain).
func (d *DB) GetCapabilityHandlesByIDs(ids []int64) ([]*CapabilityHandle, error) {
	if d == nil || d.DB == nil || len(ids) == 0 {
		return nil, nil
	}
	rows, err := d.Query(`SELECT `+capabilityHandleCols+` FROM capability_handles WHERE id = ANY($1::bigint[]) ORDER BY id ASC`, ids)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var out []*CapabilityHandle
	for rows.Next() {
		h, err := scanCapabilityHandle(rows)
		if err != nil {
			return nil, err
		}
		out = append(out, h)
	}
	return out, rows.Err()
}

// ListCapabilityHandlesByFinding returns handles created from a finding (even if taskID is nil/deleted).
func (d *DB) ListCapabilityHandlesByFinding(findingID int64) ([]*CapabilityHandle, error) {
	if d == nil || d.DB == nil || findingID <= 0 {
		return nil, nil
	}
	rows, err := d.Query(`SELECT `+capabilityHandleCols+` FROM capability_handles WHERE source_finding_id=$1 ORDER BY id DESC LIMIT 20`, findingID)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var out []*CapabilityHandle
	for rows.Next() {
		h, err := scanCapabilityHandle(rows)
		if err != nil {
			return nil, err
		}
		out = append(out, h)
	}
	return out, rows.Err()
}

// ExplorationLead is an EV-scored candidate entry point or pivot hypothesis.
type ExplorationLead struct {
	ID                 int64     `json:"id"`
	TaskID             int64     `json:"task_id"`
	AssetID            *int64    `json:"asset_id,omitempty"`
	TargetURL          string    `json:"target_url"`
	SurfaceCategory    string    `json:"surface_category"`
	FindingCategory    string    `json:"finding_category"`
	VulnClass          string    `json:"vulnclass"`
	Hypothesis         string    `json:"hypothesis"`
	EVScore            int       `json:"ev_score"`
	UnlockHandleID     *int64    `json:"unlock_handle_id,omitempty"`
	SourceIntentID     *int64    `json:"source_intent_id,omitempty"`
	DispatchedIntentID *int64    `json:"dispatched_intent_id,omitempty"`
	State              string    `json:"state"`
	CreatedAt          time.Time `json:"created_at"`
	UpdatedAt          time.Time `json:"updated_at"`
}

type ExplorationLeadInput struct {
	TaskID          int64
	AssetID         *int64
	TargetURL       string
	SurfaceCategory string
	FindingCategory string
	VulnClass       string
	Hypothesis      string
	EVScore         int
	UnlockHandleID  *int64
	SourceIntentID  *int64
}

const explorationLeadCols = `id, task_id, asset_id, target_url, surface_category, finding_category, vulnclass, hypothesis, ev_score, unlock_handle_id, source_intent_id, dispatched_intent_id, state, created_at, updated_at`

func scanExplorationLead(row interface{ Scan(...any) error }) (*ExplorationLead, error) {
	var l ExplorationLead
	if err := row.Scan(
		&l.ID, &l.TaskID, &l.AssetID, &l.TargetURL, &l.SurfaceCategory, &l.FindingCategory,
		&l.VulnClass, &l.Hypothesis, &l.EVScore, &l.UnlockHandleID, &l.SourceIntentID,
		&l.DispatchedIntentID, &l.State, &l.CreatedAt, &l.UpdatedAt,
	); err != nil {
		return nil, err
	}
	return &l, nil
}

// InsertExplorationLead appends an EV-scored lead, deduping identical open leads on the same task.
func (d *DB) InsertExplorationLead(in ExplorationLeadInput) (*ExplorationLead, error) {
	if d == nil || d.DB == nil || in.TaskID <= 0 {
		return nil, errors.New("valid task_id is required")
	}
	hyp := strings.TrimSpace(in.Hypothesis)
	if hyp == "" {
		return nil, errors.New("hypothesis is required")
	}
	ev := in.EVScore
	if ev <= 0 {
		ev = 70
	} else if ev > 100 {
		ev = 100
	}
	targetURL := strings.TrimSpace(in.TargetURL)
	surfCat := NormalizeTriageCategory(in.SurfaceCategory)
	vc := ""
	if strings.TrimSpace(in.VulnClass) != "" {
		vc = CanonicalVulnClassOrLower(in.VulnClass)
	}
	fCat := strings.TrimSpace(strings.ToLower(in.FindingCategory))
	if fCat != "" && !ValidFindingCategory(fCat) {
		fCat = DeriveFindingCategory(vc, hyp, targetURL)
	} else if fCat == "" && vc != "" {
		fCat = DeriveFindingCategory(vc, hyp, targetURL)
	}

	var existingID int64
	var aid int64
	if in.AssetID != nil {
		aid = *in.AssetID
	}
	err := d.QueryRow(`
SELECT id FROM exploration_leads
WHERE task_id=$1 AND state='open'
  AND COALESCE(asset_id,0)=$2
  AND lower(target_url)=lower($3)
  AND vulnclass=$4
  AND lower(hypothesis)=lower($5)
ORDER BY id DESC LIMIT 1`, in.TaskID, aid, targetURL, vc, hyp).Scan(&existingID)
	if err == nil && existingID > 0 {
		return scanExplorationLead(d.QueryRow(`
UPDATE exploration_leads
   SET ev_score = GREATEST(ev_score, $2),
       unlock_handle_id = COALESCE($3, unlock_handle_id)
 WHERE id=$1
RETURNING `+explorationLeadCols, existingID, ev, in.UnlockHandleID))
	}

	return scanExplorationLead(d.QueryRow(`
INSERT INTO exploration_leads(task_id, asset_id, target_url, surface_category, finding_category, vulnclass, hypothesis, ev_score, unlock_handle_id, source_intent_id)
VALUES ($1,$2,$3,$4,$5,$6,$7,$8,$9,$10)
RETURNING `+explorationLeadCols, in.TaskID, in.AssetID, targetURL, surfCat, fCat, vc, hyp, ev, in.UnlockHandleID, in.SourceIntentID))
}

func (d *DB) ListExplorationLeads(taskID int64, state string, limit int) ([]*ExplorationLead, error) {
	if d == nil || d.DB == nil || taskID <= 0 {
		return nil, nil
	}
	if limit <= 0 || limit > 200 {
		limit = 30
	}
	q := `SELECT ` + explorationLeadCols + ` FROM exploration_leads WHERE task_id=$1`
	args := []any{taskID}
	if s := strings.TrimSpace(strings.ToLower(state)); s != "" {
		args = append(args, s)
		q += fmt.Sprintf(" AND state=$%d", len(args))
	}
	args = append(args, limit)
	q += fmt.Sprintf(" ORDER BY ev_score DESC, id DESC LIMIT $%d", len(args))
	rows, err := d.Query(q, args...)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var out []*ExplorationLead
	for rows.Next() {
		l, err := scanExplorationLead(rows)
		if err != nil {
			return nil, err
		}
		out = append(out, l)
	}
	return out, rows.Err()
}

func (d *DB) MarkLeadDispatched(leadID, intentID int64) error {
	if d == nil || d.DB == nil || leadID <= 0 || intentID <= 0 {
		return nil
	}
	_, err := d.Exec(`UPDATE exploration_leads SET state='dispatched', dispatched_intent_id=$2 WHERE id=$1 AND state='open'`, leadID, intentID)
	return err
}

func (d *DB) SettleLeadsForIntent(intentID int64, finalState string) error {
	if d == nil || d.DB == nil || intentID <= 0 {
		return nil
	}
	if finalState != "done" && finalState != "dismissed" {
		finalState = "done"
	}
	_, err := d.Exec(`UPDATE exploration_leads SET state=$2 WHERE dispatched_intent_id=$1 AND state='dispatched'`, intentID, finalState)
	return err
}

// ReleaseLeadsForIntent returns a lead to the open queue when the intent that
// carried it ended without finishing (blocked/stopped): the work never ran to
// completion, so the lead must stay schedulable instead of being parked as
// dispatched on an intent that will not resume automatically.
func (d *DB) ReleaseLeadsForIntent(intentID int64) error {
	if d == nil || d.DB == nil || intentID <= 0 {
		return nil
	}
	_, err := d.Exec(`UPDATE exploration_leads
   SET state='open', dispatched_intent_id=NULL
 WHERE dispatched_intent_id=$1 AND state='dispatched'`, intentID)
	return err
}

func (d *DB) DismissLeadsForSurface(taskID int64, surfaceKey, vulnclass string) error {
	if d == nil || d.DB == nil || taskID <= 0 || strings.TrimSpace(surfaceKey) == "" {
		return nil
	}
	sk := NormalizeSurfaceKey(surfaceKey)
	if sk == "" {
		return nil
	}
	vc := CanonicalVulnClassOrLower(vulnclass)
	_, err := d.Exec(`
UPDATE exploration_leads
   SET state='dismissed'
 WHERE task_id=$1 AND state='open'
   AND lower(target_url) LIKE '%' || $2 || '%'
   AND ($3='' OR vulnclass='' OR vulnclass=$3)`, taskID, sk, vc)
	return err
}

// DeadEnd records a cooled-off or failing (surface, vulnclass) vector for surface circuit breaking.
type DeadEnd struct {
	ID          int64     `json:"id"`
	TaskID      int64     `json:"task_id"`
	SurfaceKey  string    `json:"surface_key"`
	VulnClass   string    `json:"vulnclass"`
	BlockerKind string    `json:"blocker_kind"`
	StrikeCount int       `json:"strike_count"`
	CooledOff   bool      `json:"cooled_off"`
	ProofRef    string    `json:"proof_ref"`
	UnlockHint  string    `json:"unlock_hint"`
	CreatedAt   time.Time `json:"created_at"`
	UpdatedAt   time.Time `json:"updated_at"`
}

// NormalizeSurfaceKey derives a canonical host[:port] (with optional first path segment) key.
func NormalizeSurfaceKey(raw string) string {
	s := strings.TrimSpace(strings.ToLower(raw))
	if s == "" {
		return ""
	}
	if strings.HasPrefix(s, "http://") || strings.HasPrefix(s, "https://") {
		if u, err := url.Parse(s); err == nil && u.Host != "" {
			host := strings.ToLower(u.Host)
			p := strings.Trim(u.Path, "/")
			if p == "" {
				return host
			}
			firstSeg, _, _ := strings.Cut(p, "/")
			if firstSeg != "" {
				return host + "/" + firstSeg
			}
			return host
		}
	}
	s = strings.TrimSuffix(s, "/")
	return s
}

// SurfaceKeysForCandidates expands full surface keys and their bare host fallback keys for lookup.
func SurfaceKeysForCandidates(raws []string) []string {
	seen := map[string]bool{}
	var out []string
	add := func(k string) {
		k = strings.TrimSpace(strings.ToLower(k))
		if k != "" && !seen[k] {
			seen[k] = true
			out = append(out, k)
		}
	}
	for _, r := range raws {
		sk := NormalizeSurfaceKey(r)
		if sk == "" {
			continue
		}
		add(sk)
		if host, _, ok := strings.Cut(sk, "/"); ok && host != "" {
			add(host)
		}
		if hostOnly, _, ok := strings.Cut(sk, ":"); ok && hostOnly != "" {
			add(hostOnly)
		}
	}
	sort.Strings(out)
	return out
}

func ValidBlockerKind(kind string) string {
	switch strings.ToLower(strings.TrimSpace(kind)) {
	case "dead_key", "waf", "gate_constant", "clean_verified", "zero_signal", "funnel_rejected":
		return strings.ToLower(strings.TrimSpace(kind))
	default:
		return "zero_signal"
	}
}

func immediateCoolOffBlocker(kind string) bool {
	switch kind {
	case "dead_key", "gate_constant", "clean_verified", "funnel_rejected":
		return true
	default:
		return false
	}
}

const deadEndCols = `id, task_id, surface_key, vulnclass, blocker_kind, strike_count, cooled_off, proof_ref, unlock_hint, created_at, updated_at`

func scanDeadEnd(row interface{ Scan(...any) error }) (*DeadEnd, error) {
	var de DeadEnd
	if err := row.Scan(
		&de.ID, &de.TaskID, &de.SurfaceKey, &de.VulnClass, &de.BlockerKind,
		&de.StrikeCount, &de.CooledOff, &de.ProofRef, &de.UnlockHint, &de.CreatedAt, &de.UpdatedAt,
	); err != nil {
		return nil, err
	}
	return &de, nil
}

// RecordDeadEndStrike records a negative/zero-signal observation on (taskID, surfaceKey, vulnclass)
// and trips the circuit breaker (cooled_off=true) immediately for deterministic blockers or at >=2 strikes.
func (d *DB) RecordDeadEndStrike(taskID int64, surfaceKey, vulnclass, blockerKind, proofRef, unlockHint string) (*DeadEnd, error) {
	if d == nil || d.DB == nil || taskID <= 0 {
		return nil, nil
	}
	sk := NormalizeSurfaceKey(surfaceKey)
	if sk == "" {
		return nil, nil
	}
	vc := strings.TrimSpace(vulnclass)
	if vc == "" {
		vc = "*"
	} else if vc != "*" {
		vc = CanonicalVulnClassOrLower(vc)
	}
	bk := ValidBlockerKind(blockerKind)
	imm := immediateCoolOffBlocker(bk)

	return scanDeadEnd(d.QueryRow(`
INSERT INTO dead_ends(task_id, surface_key, vulnclass, blocker_kind, strike_count, cooled_off, proof_ref, unlock_hint)
VALUES ($1,$2,$3,$4,1,$5,$6,$7)
ON CONFLICT (task_id, surface_key, vulnclass) DO UPDATE SET
    blocker_kind = CASE
        WHEN EXCLUDED.blocker_kind IN ('dead_key','gate_constant','clean_verified','funnel_rejected') THEN EXCLUDED.blocker_kind
        ELSE dead_ends.blocker_kind
    END,
    strike_count = dead_ends.strike_count + 1,
    cooled_off   = dead_ends.cooled_off OR EXCLUDED.cooled_off OR (dead_ends.strike_count + 1 >= 2),
    proof_ref    = CASE WHEN EXCLUDED.proof_ref <> '' THEN EXCLUDED.proof_ref ELSE dead_ends.proof_ref END,
    unlock_hint  = CASE WHEN EXCLUDED.unlock_hint <> '' THEN EXCLUDED.unlock_hint ELSE dead_ends.unlock_hint END
RETURNING `+deadEndCols, taskID, sk, vc, bk, imm, strings.TrimSpace(proofRef), strings.TrimSpace(unlockHint)))
}

// CheckSurfaceCircuitBreaker returns true if any candidate surfaceKey + vulnclass is cooled off and no unlock was supplied.
func (d *DB) CheckSurfaceCircuitBreaker(taskID int64, surfaceKeys []string, vulnclass string, hasUnlock bool) (*DeadEnd, bool) {
	if d == nil || d.DB == nil || taskID <= 0 || hasUnlock || len(surfaceKeys) == 0 {
		return nil, false
	}
	keys := SurfaceKeysForCandidates(surfaceKeys)
	if len(keys) == 0 {
		return nil, false
	}
	vc := ""
	if strings.TrimSpace(vulnclass) != "" && strings.TrimSpace(vulnclass) != "*" {
		vc = CanonicalVulnClassOrLower(vulnclass)
	}
	de, err := scanDeadEnd(d.QueryRow(`
SELECT `+deadEndCols+`
FROM dead_ends
WHERE task_id=$1
  AND cooled_off=true
  AND surface_key = ANY($2::text[])
  AND ($3='' OR vulnclass='*' OR vulnclass=$3)
ORDER BY strike_count DESC, id DESC
LIMIT 1`, taskID, keys, vc))
	if err != nil || de == nil {
		return nil, false
	}
	return de, true
}

func (d *DB) ListDeadEnds(taskID int64, onlyCooledOff bool, limit int) ([]*DeadEnd, error) {
	if d == nil || d.DB == nil || taskID <= 0 {
		return nil, nil
	}
	if limit <= 0 || limit > 200 {
		limit = 50
	}
	q := `SELECT ` + deadEndCols + ` FROM dead_ends WHERE task_id=$1`
	if onlyCooledOff {
		q += ` AND cooled_off=true`
	}
	q += ` ORDER BY cooled_off DESC, updated_at DESC, id DESC LIMIT $2`
	rows, err := d.Query(q, taskID, limit)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var out []*DeadEnd
	for rows.Next() {
		de, err := scanDeadEnd(rows)
		if err != nil {
			return nil, err
		}
		out = append(out, de)
	}
	return out, rows.Err()
}

// DB exposes the backing *DB for domain toolsets that need blackboard/finding operations.
func (s *AssetStore) DB() *DB {
	if s == nil {
		return nil
	}
	return s.db
}

// DB exposes the backing *DB for domain toolsets that need blackboard/finding operations.
func (s *ExplorationStore) DB() *DB {
	if s == nil {
		return nil
	}
	return s.db
}

// MergeNodePayload atomically merges top-level JSON fields onto an exploration node's payload.
func (s *ExplorationStore) MergeNodePayload(id int64, patch map[string]any) error {
	if s == nil || s.db == nil || id <= 0 || len(patch) == 0 {
		return nil
	}
	raw, err := json.Marshal(patch)
	if err != nil {
		return err
	}
	_, err = s.db.Exec(`UPDATE exploration_nodes SET payload = COALESCE(payload, '{}'::jsonb) || $2::jsonb WHERE id=$1 AND exploration_id=$3`, id, string(raw), s.expID)
	return err
}
