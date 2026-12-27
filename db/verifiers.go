package db

import (
	"database/sql"
	"encoding/json"
	"errors"
	"io/fs"
	"strconv"
	"strings"
	"time"

	"github.com/telagod/safeguard/verifier"
)

type VerifierRow struct {
	ID          int64     `json:"id"`
	Key         string    `json:"key"`
	Name        string    `json:"name"`
	Category    string    `json:"category"`
	Kind        string    `json:"kind"` // builtin | yaml
	YAMLBody    string    `json:"yaml_body,omitempty"`
	Enabled     bool      `json:"enabled"`
	Builtin     bool      `json:"builtin"`
	TimeoutMS   int       `json:"timeout_ms"`
	Description string    `json:"description"`
	CreatedAt   time.Time `json:"created_at"`
	UpdatedAt   time.Time `json:"updated_at"`
}

type VerificationRun struct {
	ID                 int64          `json:"id"`
	FindingID          *int64         `json:"finding_id,omitempty"`
	TaskID             *int64         `json:"task_id,omitempty"`
	VerifierKey        string         `json:"verifier_key"`
	GateStage          int            `json:"gate_stage"`
	Verdict            string         `json:"verdict"`
	Liveness           string         `json:"liveness"`
	ValueTier          string         `json:"value_tier"`
	Provider           string         `json:"provider"`
	Reason             string         `json:"reason"`
	RequestSummary     string         `json:"request_summary"`
	ResponseStatus     int            `json:"response_status"`
	ResponseExcerpt    string         `json:"response_excerpt"`
	EvidenceSnapshotID *string        `json:"evidence_snapshot_id,omitempty"`
	DurationMS         int            `json:"duration_ms"`
	Metadata           map[string]any `json:"metadata,omitempty"`
	CreatedAt          time.Time      `json:"created_at"`
}

type FunnelStats struct {
	Total        int `json:"total"`
	Unverified   int `json:"unverified"`
	Gate1Passed  int `json:"gate1_passed"`
	Confirmed    int `json:"confirmed"`
	Rejected     int `json:"rejected"`
	Inconclusive int `json:"inconclusive"`
	Errors       int `json:"errors"`
	P0           int `json:"p0"`
	P1           int `json:"p1"`
	P2           int `json:"p2"`
	P3           int `json:"p3"`
	RunsTotal    int `json:"runs_total"`
}

// SeedVerifiers idempotently upserts built-in Go verifiers and embedded YAML packs.
func (d *DB) SeedVerifiers() error {
	for _, b := range verifier.BuiltinVerifiers {
		if _, err := d.Exec(`
INSERT INTO verifiers(key, name, category, kind, yaml_body, enabled, builtin, timeout_ms, description)
VALUES ($1, $2, $3, 'builtin', '', true, true, $4, $5)
ON CONFLICT (key) DO UPDATE SET
    name = EXCLUDED.name,
    category = EXCLUDED.category,
    kind = 'builtin',
    builtin = true,
    timeout_ms = EXCLUDED.timeout_ms,
    description = EXCLUDED.description`,
			b.Key, b.Name, b.Category, b.TimeoutMS, b.Description); err != nil {
			return err
		}
	}
	entries, err := fs.ReadDir(verifier.EmbeddedPacksFS, "packs")
	if err != nil {
		return nil
	}
	for _, ent := range entries {
		raw, rerr := verifier.EmbeddedPacksFS.ReadFile("packs/" + ent.Name())
		if rerr != nil {
			continue
		}
		sp, perr := verifier.ParseAndValidateYAMLVerifier(string(raw))
		if perr != nil {
			continue
		}
		if _, err := d.Exec(`
INSERT INTO verifiers(key, name, category, kind, yaml_body, enabled, builtin, timeout_ms, description)
VALUES ($1, $2, $3, 'yaml', $4, true, true, 10000, $5)
ON CONFLICT (key) DO UPDATE SET
    name = CASE WHEN verifiers.builtin THEN EXCLUDED.name ELSE verifiers.name END,
    category = CASE WHEN verifiers.builtin THEN EXCLUDED.category ELSE verifiers.category END,
    yaml_body = CASE WHEN verifiers.builtin THEN EXCLUDED.yaml_body ELSE verifiers.yaml_body END,
    description = CASE WHEN verifiers.builtin THEN EXCLUDED.description ELSE verifiers.description END`,
			sp.ID, sp.Name, sp.Domain, string(raw), sp.Description); err != nil {
			return err
		}
	}
	return nil
}

func scanVerifierRow(sc interface{ Scan(...any) error }) (*VerifierRow, error) {
	var r VerifierRow
	if err := sc.Scan(&r.ID, &r.Key, &r.Name, &r.Category, &r.Kind, &r.YAMLBody, &r.Enabled, &r.Builtin, &r.TimeoutMS, &r.Description, &r.CreatedAt, &r.UpdatedAt); err != nil {
		return nil, err
	}
	if !r.Builtin && r.YAMLBody != "" {
		plain, err := openSecret(colVerifierYAML, r.YAMLBody)
		if err != nil {
			return nil, err
		}
		r.YAMLBody = plain
	}
	return &r, nil
}

func (d *DB) ListVerifiers(category string, enabledOnly bool) ([]*VerifierRow, error) {
	q := `SELECT id, key, name, category, kind, COALESCE(yaml_body,''), enabled, builtin, timeout_ms, COALESCE(description,''), created_at, updated_at FROM verifiers WHERE 1=1`
	var args []any
	if category = strings.TrimSpace(category); category != "" {
		args = append(args, category)
		q += ` AND category=$` + strconv.Itoa(len(args))
	}
	if enabledOnly {
		q += ` AND enabled=true`
	}
	q += ` ORDER BY builtin DESC, category ASC, key ASC`
	rows, err := d.Query(q, args...)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	out := []*VerifierRow{}
	for rows.Next() {
		r, err := scanVerifierRow(rows)
		if err != nil {
			return nil, err
		}
		out = append(out, r)
	}
	return out, rows.Err()
}

func (d *DB) GetVerifier(key string) (*VerifierRow, error) {
	row := d.QueryRow(`SELECT id, key, name, category, kind, COALESCE(yaml_body,''), enabled, builtin, timeout_ms, COALESCE(description,''), created_at, updated_at FROM verifiers WHERE key=$1`, key)
	r, err := scanVerifierRow(row)
	if errors.Is(err, sql.ErrNoRows) {
		return nil, nil
	}
	return r, err
}

func (d *DB) SaveCustomVerifier(r *VerifierRow) error {
	if r == nil {
		return errors.New("nil verifier")
	}
	r.Key = strings.ToLower(strings.TrimSpace(r.Key))
	if r.Kind == "" {
		r.Kind = "yaml"
	}
	if r.TimeoutMS <= 0 {
		r.TimeoutMS = 10000
	}
	existing, err := d.GetVerifier(r.Key)
	if err != nil {
		return err
	}
	if existing != nil && existing.Builtin {
		_, err := d.Exec(`UPDATE verifiers SET enabled=$2, timeout_ms=$3 WHERE key=$1`, r.Key, r.Enabled, r.TimeoutMS)
		return err
	}
	sealedYAML := r.YAMLBody
	if sealedYAML != "" {
		sealedYAML, err = sealSecret(colVerifierYAML, r.YAMLBody)
		if err != nil {
			return err
		}
	}
	return d.QueryRow(`
INSERT INTO verifiers(key, name, category, kind, yaml_body, enabled, builtin, timeout_ms, description)
VALUES ($1,$2,$3,$4,$5,$6,false,$7,$8)
ON CONFLICT (key) DO UPDATE SET
    name = EXCLUDED.name,
    category = EXCLUDED.category,
    kind = EXCLUDED.kind,
    yaml_body = EXCLUDED.yaml_body,
    enabled = EXCLUDED.enabled,
    timeout_ms = EXCLUDED.timeout_ms,
    description = EXCLUDED.description
RETURNING id, created_at, updated_at`,
		r.Key, r.Name, r.Category, r.Kind, sealedYAML, r.Enabled, r.TimeoutMS, r.Description).Scan(&r.ID, &r.CreatedAt, &r.UpdatedAt)
}

func (d *DB) DeleteCustomVerifier(key string) error {
	res, err := d.Exec(`DELETE FROM verifiers WHERE key=$1 AND builtin=false`, key)
	if err != nil {
		return err
	}
	if n, _ := res.RowsAffected(); n == 0 {
		existing, _ := d.GetVerifier(key)
		if existing != nil && existing.Builtin {
			return errors.New("builtin verifiers cannot be deleted; disable them instead")
		}
	}
	return nil
}

func (d *DB) RecordVerificationOutcome(findingID, taskID int64, out verifier.Outcome, evidenceSnapshotID string) (*VerificationRun, error) {
	var fid, tid *int64
	if findingID > 0 {
		fid = &findingID
	}
	if taskID > 0 {
		tid = &taskID
	}
	var snapID *string
	if strings.TrimSpace(evidenceSnapshotID) != "" {
		snapID = &evidenceSnapshotID
	}
	verdict := string(out.Verdict)
	if verdict == "" {
		verdict = "inconclusive"
	}
	tx, err := d.Begin()
	if err != nil {
		return nil, err
	}
	defer tx.Rollback()

	// Multi-level qualification gate: compute BEFORE persisting the audit run so
	// verification_runs.metadata carries the same deterministic verdict as the
	// finding row. Only observed evidence is used.
	qual := verifier.QualificationUnverified
	qualReason := ""
	qualDetail := verifier.QualificationResult{Status: qual}.DetailMap()
	var disposition, currentVerification, currentTier, currentCategory string
	var poe int
	var gate1Code string
	if out.Metadata != nil {
		if c, ok := out.Metadata["gate1_code"].(string); ok {
			gate1Code = c
		}
	}
	if findingID > 0 {
		if err := tx.QueryRow(`SELECT COALESCE(status,'pending'), COALESCE(verification_status,'unverified'), COALESCE(poe_level,0),
       COALESCE(value_tier,''), COALESCE(finding_category,'')
FROM findings WHERE id=$1 FOR UPDATE`, findingID).Scan(&disposition, &currentVerification, &poe, &currentTier, &currentCategory); err != nil {
			if errors.Is(err, sql.ErrNoRows) {
				return nil, ErrFindingNotFound
			}
			return nil, err
		}
		tierForGate := out.ValueTier
		if strings.TrimSpace(tierForGate) == "" {
			tierForGate = currentTier
		}
		categoryForGate := out.Category
		if strings.TrimSpace(categoryForGate) == "" {
			categoryForGate = currentCategory
		}
		provider := out.Provider
		isCred := verifier.IsCredentialCategory(categoryForGate, provider, "")
		if isCred {
			spend, known, spendEv := verifier.ExtractSpendCapacityUSD(out.Metadata, stringMetaAny(out.Metadata, "billing_tier"), stringMetaAny(out.Metadata, "quota_note"), out.ResponseExcerpt)
			if f, ok := metaFloat(out.Metadata, "spend_capacity_usd"); ok {
				spend, known = f, true
				spendEv = firstNonEmptyLootStr(stringMetaAny(out.Metadata, "spend_evidence"), "reported")
			}
			modelCallable, modelEv := verifier.DeriveModelCallable(verifier.ModelCallableFromMetadata(out.Metadata), out.RequestSummary, out.ResponseExcerpt)
			if ev := stringMetaAny(out.Metadata, "model_evidence"); ev != "" {
				modelEv = ev
			}
			q := verifier.EvaluateCredentialQualification(string(out.Liveness), "", provider, categoryForGate, tierForGate, "", verdict, spend, known, spendEv, modelCallable, modelEv)
			qual, qualReason, qualDetail = q.Status, q.Reason, q.DetailMap()
		} else {
			hasProof := evidenceSnapshotID != "" || out.Proof != nil
			q := verifier.EvaluateVulnerabilityQualification(string(out.Liveness), verdict, tierForGate, currentVerification, poe, hasProof)
			qual, qualReason, qualDetail = q.Status, q.Reason, q.DetailMap()
		}
		if out.Metadata == nil {
			out.Metadata = map[string]any{}
		}
		out.Metadata["qualification"] = qual
		if qualReason != "" {
			out.Metadata["qualification_reason"] = qualReason
		}
		out.Metadata["qualification_detail"] = json.RawMessage(qualDetail)
		// Persist the observed gate evidence top-level so loot funnel readers
		// can re-derive and display the same numbers.
		if detail, ok := out.Metadata["qualification_detail"].(json.RawMessage); ok && len(detail) > 0 {
			var d struct {
				SpendCapacityUSD   float64 `json:"spend_capacity_usd"`
				SpendCapacityKnown bool    `json:"spend_capacity_known"`
				SpendEvidence      string  `json:"spend_evidence"`
				ModelCallable      bool    `json:"model_callable"`
				ModelEvidence      string  `json:"model_evidence"`
			}
			if json.Unmarshal(detail, &d) == nil {
				out.Metadata["spend_capacity_known"] = d.SpendCapacityKnown
				if d.SpendCapacityKnown {
					out.Metadata["spend_capacity_usd"] = d.SpendCapacityUSD
				}
				if d.SpendEvidence != "" {
					out.Metadata["spend_evidence"] = d.SpendEvidence
				}
				out.Metadata["model_callable"] = d.ModelCallable
				if d.ModelEvidence != "" {
					out.Metadata["model_evidence"] = d.ModelEvidence
				}
			}
		}
	}
	metaJSON := "{}"
	if len(out.Metadata) > 0 {
		if b, err := json.Marshal(out.Metadata); err == nil {
			metaJSON = string(b)
		}
	}

	var run VerificationRun
	var rawMeta []byte
	err = tx.QueryRow(`
INSERT INTO verification_runs(
    finding_id, task_id, verifier_key, gate_stage, verdict, liveness, value_tier,
    provider, reason, request_summary, response_status, response_excerpt,
    evidence_snapshot_id, duration_ms, metadata
) VALUES ($1,$2,$3,$4,$5,$6,$7,$8,$9,$10,$11,$12,$13,$14,$15::jsonb)
RETURNING id, finding_id, task_id, verifier_key, gate_stage, verdict, liveness, value_tier,
          provider, reason, request_summary, response_status, response_excerpt,
          evidence_snapshot_id, duration_ms, metadata, created_at`,
		fid, tid, out.VerifierKey, out.GateStage, verdict, string(out.Liveness), out.ValueTier,
		out.Provider, out.Summary, out.RequestSummary, out.ResponseStatus, out.ResponseExcerpt,
		snapID, int(out.DurationMS), metaJSON,
	).Scan(
		&run.ID, &run.FindingID, &run.TaskID, &run.VerifierKey, &run.GateStage, &run.Verdict,
		&run.Liveness, &run.ValueTier, &run.Provider, &run.Reason, &run.RequestSummary,
		&run.ResponseStatus, &run.ResponseExcerpt, &run.EvidenceSnapshotID, &run.DurationMS,
		&rawMeta, &run.CreatedAt,
	)
	if err != nil {
		return nil, err
	}
	if len(rawMeta) > 0 {
		_ = json.Unmarshal(rawMeta, &run.Metadata)
	}
	if findingID > 0 {
		stage := out.GateStage
		switch out.Verdict {
		case verifier.VerdictConfirmed:
			stage = 3
		case verifier.VerdictRejected:
			stage = -1
		}
		if disposition == FindingPending {
			switch {
			case verdict == "confirmed":
				disposition = FindingConfirmed
			case verdict == "rejected" && out.VerifierKey == "gate1" && gate1Code != "insufficient_context":
				disposition = FindingFalsePositive
			}
		}
		if _, err := tx.Exec(`
UPDATE findings SET
    funnel_stage = $2,
    funnel_verdict = $3,
    funnel_reason = $4,
    verifier_key = $5,
    value_tier = CASE WHEN $6 <> '' THEN $6 ELSE value_tier END,
    qualification = $7,
    qualification_reason = $8,
    qualification_detail = $9::jsonb,
    verified_at = now()
WHERE id = $1`, findingID, stage, verdict, out.Summary, out.VerifierKey, out.ValueTier, qual, qualReason, string(qualDetail)); err != nil {
			return nil, err
		}
		// Auto-seal live findings that failed the value/validation gate. Rejected
		// findings keep the existing false_positive disposition (dead, not low-value).
		if qual == verifier.QualificationSealed && verdict != "rejected" && out.Liveness != verifier.LivenessRevoked && out.Liveness != verifier.LivenessExhausted {
			switch strings.ToLower(strings.TrimSpace(disposition)) {
			case FindingPending, FindingConfirmed, FindingInProgress:
				disposition = FindingSealed
			}
		}
		var assessment string
		switch {
		case verdict == "confirmed":
			assessment = VerificationVerified
			if evidenceSnapshotID != "" && poe < 3 {
				poe = 3
			}
		case verdict == "rejected" && currentVerification == VerificationUnverified && gate1Code != "insufficient_context":
			assessment = VerificationFalsePositive
		}
		if assessment != "" {
			if _, err := recordVerificationTx(tx, findingID, verificationRecord{Source: "verifier", Claim: verdict, Status: assessment, Note: out.Summary, POE: &poe, Reference: run.ID}); err != nil {
				return nil, err
			}
		}
		if err := applyAutomatedDispositionTx(tx, findingID, disposition); err != nil {
			return nil, err
		}
	}
	if err := tx.Commit(); err != nil {
		return nil, err
	}
	d.InvalidateLootFunnelCache()
	return &run, nil
}

func (d *DB) ListVerificationRuns(taskID, findingID int64, verdict string, limit int) ([]*VerificationRun, error) {
	if limit <= 0 || limit > 500 {
		limit = 100
	}
	q := `SELECT id, finding_id, task_id, verifier_key, gate_stage, verdict, liveness, value_tier, provider, reason, request_summary, response_status, response_excerpt, evidence_snapshot_id, duration_ms, metadata, created_at FROM verification_runs WHERE 1=1`
	var args []any
	if taskID > 0 {
		args = append(args, taskID)
		q += ` AND task_id=$` + strconv.Itoa(len(args))
	}
	if findingID > 0 {
		args = append(args, findingID)
		q += ` AND finding_id=$` + strconv.Itoa(len(args))
	}
	if verdict != "" {
		args = append(args, verdict)
		q += ` AND verdict=$` + strconv.Itoa(len(args))
	}
	args = append(args, limit)
	q += ` ORDER BY id DESC LIMIT $` + strconv.Itoa(len(args))
	rows, err := d.Query(q, args...)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	out := []*VerificationRun{}
	for rows.Next() {
		var r VerificationRun
		var rawMeta []byte
		if err := rows.Scan(&r.ID, &r.FindingID, &r.TaskID, &r.VerifierKey, &r.GateStage, &r.Verdict, &r.Liveness, &r.ValueTier, &r.Provider, &r.Reason, &r.RequestSummary, &r.ResponseStatus, &r.ResponseExcerpt, &r.EvidenceSnapshotID, &r.DurationMS, &rawMeta, &r.CreatedAt); err != nil {
			return nil, err
		}
		if len(rawMeta) > 0 {
			_ = json.Unmarshal(rawMeta, &r.Metadata)
		}
		out = append(out, &r)
	}
	return out, rows.Err()
}

func (d *DB) FunnelStats(taskID int64) (*FunnelStats, error) {
	var st FunnelStats
	var args []any
	where := ""
	runWhere := ""
	if taskID > 0 {
		args = append(args, taskID)
		where = " WHERE task_id=$1"
		runWhere = " WHERE task_id=$1"
	}
	err := d.QueryRow(`
SELECT
    COUNT(*),
    COUNT(*) FILTER (WHERE COALESCE(funnel_verdict,'unverified') = 'unverified'),
    COUNT(*) FILTER (WHERE COALESCE(funnel_stage,0) >= 1),
    COUNT(*) FILTER (WHERE COALESCE(funnel_verdict,'') = 'confirmed'),
    COUNT(*) FILTER (WHERE COALESCE(funnel_verdict,'') = 'rejected'),
    COUNT(*) FILTER (WHERE COALESCE(funnel_verdict,'') = 'inconclusive'),
    COUNT(*) FILTER (WHERE COALESCE(funnel_verdict,'') = 'error'),
    COUNT(*) FILTER (WHERE value_tier = 'P0'),
    COUNT(*) FILTER (WHERE value_tier = 'P1'),
    COUNT(*) FILTER (WHERE value_tier = 'P2'),
    COUNT(*) FILTER (WHERE value_tier = 'P3')
FROM findings`+where, args...).Scan(
		&st.Total, &st.Unverified, &st.Gate1Passed, &st.Confirmed, &st.Rejected, &st.Inconclusive, &st.Errors,
		&st.P0, &st.P1, &st.P2, &st.P3,
	)
	if err != nil {
		return nil, err
	}
	_ = d.QueryRow(`SELECT COUNT(*) FROM verification_runs`+runWhere, args...).Scan(&st.RunsTotal)
	return &st, nil
}

// ListSweepCandidateFindingIDs returns finding IDs needing Gate-2 funnel sweep.
func (d *DB) ListSweepCandidateFindingIDs(taskID int64, includeInconclusive bool, limit int) ([]int64, error) {
	if limit <= 0 || limit > 1000 {
		limit = 200
	}
	q := `SELECT id FROM findings WHERE COALESCE(status,'pending') NOT IN ('ignored','false_positive','duplicate','resolved','fixed') AND (COALESCE(funnel_verdict,'unverified') = 'unverified'`
	if includeInconclusive {
		q += ` OR COALESCE(funnel_verdict,'') IN ('inconclusive','error')`
	}
	q += `)`
	var args []any
	if taskID > 0 {
		args = append(args, taskID)
		q += ` AND task_id=$1`
	}
	args = append(args, limit)
	q += ` ORDER BY id DESC LIMIT $` + strconv.Itoa(len(args))
	rows, err := d.Query(q, args...)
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
	return ids, rows.Err()
}
