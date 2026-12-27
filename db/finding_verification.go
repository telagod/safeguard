package db

import (
	"context"
	"database/sql"
	"errors"
	"fmt"
	"strings"

	"github.com/telagod/safeguard/verifier"
)

// Machine-checked verification state of a finding (S1). Kept apart from
// findings.status, which is the human disposition. Values are validated here
// (server-side), not by a CHECK constraint, like the other findings columns.
const (
	VerificationVerified      = "verified"
	VerificationUnverified    = "unverified"
	VerificationBlocked       = "blocked"
	VerificationNotAssessed   = "not_assessed"
	VerificationFalsePositive = "false_positive"
)

// ValidVerificationStatus reports whether s is a known verification state.
func ValidVerificationStatus(s string) bool {
	switch s {
	case VerificationVerified, VerificationUnverified, VerificationBlocked,
		VerificationNotAssessed, VerificationFalsePositive:
		return true
	}
	return false
}

// An evidence version is set only for checks that actually depend on the
// finding's traffic bindings. A textual retest is a distinct observation.
type verificationRecord struct {
	Source, Claim, Status, Note string
	Reference                   int64 // independent retest or verification run, when present
	EvidenceVersion             *int64
	POE                         *int
}

// recordVerificationTx stores every result, including lower-priority checks.
// Keep an independent verified retest when a later report merely checks quotes.
func recordVerificationTx(tx *sql.Tx, id int64, r verificationRecord) (bool, error) {
	if !ValidVerificationStatus(r.Status) {
		return false, fmt.Errorf("invalid verification status %q", r.Status)
	}
	if r.POE != nil && (*r.POE < 0 || *r.POE > 4) {
		return false, fmt.Errorf("invalid POE level %d (want 0-4)", *r.POE)
	}
	var current, source string
	var version int64
	err := tx.QueryRow(`SELECT verification_status,COALESCE(verification_source,'legacy'),evidence_version FROM findings WHERE id=$1 FOR UPDATE`, id).Scan(&current, &source, &version)
	if errors.Is(err, sql.ErrNoRows) {
		return false, ErrFindingNotFound
	}
	if err != nil {
		return false, err
	}
	if r.EvidenceVersion != nil && *r.EvidenceVersion != version {
		return false, ErrEvidenceConflict
	}
	apply := true
	if current == VerificationVerified {
		if source == "retest" && r.Source != "retest" {
			apply = false
		}
		if source == "verifier" && r.Source == "report" {
			apply = false
		}
	}
	if current == VerificationFalsePositive && r.Source == "retest" {
		apply = false
	}
	// The same multi-level qualification rule covers non-credential findings:
	// a human/agent-verified reproducible finding (POE >= 3) with high value
	// counts; a verified but low-value or unproven one is sealed. Rejected /
	// false-positive rows keep their disposition but record the sealed flag.
	var qualStatus, qualReason string
	var qualDetail []byte = []byte("{}")
	if apply {
		var fcat, tier, funnel, curQual, curQualReason, curQualDetail string
		if qerr := tx.QueryRow(`SELECT COALESCE(finding_category,''), COALESCE(value_tier,''), COALESCE(funnel_verdict,'unverified'),
       COALESCE(qualification,'unverified'), COALESCE(qualification_reason,''), COALESCE(qualification_detail,'{}')::text
FROM findings WHERE id=$1`, id).Scan(&fcat, &tier, &funnel, &curQual, &curQualReason, &curQualDetail); qerr != nil {
			return false, qerr
		}
		// Credential findings already carry the full multi-level verdict computed
		// from observed model-call/spend evidence (RecordVerificationOutcome /
		// RecordLootKeyVerification); a plain report or retest must not overwrite
		// it with the non-credential rule.
		if verifier.IsCredentialCategory(fcat, "", "") {
			if curQual == verifier.QualificationQualified || curQual == verifier.QualificationSealed {
				qualStatus, qualReason, qualDetail = curQual, curQualReason, []byte(curQualDetail)
			} else {
				// A credential finding needs observed model-call and spend evidence;
				// a plain report does not supply it, so the strict credential gate
				// applies instead of the non-credential rule.
				liveness := "unverified"
				if r.Status == VerificationVerified {
					liveness = "live"
				}
				q := verifier.EvaluateCredentialQualification(liveness, "", "", fcat, strings.ToUpper(strings.TrimSpace(tier)), "", "", 0, false, "", false, "")
				qualStatus, qualReason, qualDetail = q.Status, q.Reason, q.DetailMap()
				if qualStatus == verifier.QualificationSealed && r.Status == VerificationVerified && r.Claim != "fixed" {
					switch strings.ToLower(strings.TrimSpace(r.Source)) {
					case "report", "assessment", "verifier", "retest":
						if _, err := tx.Exec(`UPDATE findings SET status=$2 WHERE id=$1 AND COALESCE(status,'pending') IN ('pending','in_progress','confirmed')`, id, FindingSealed); err != nil {
							return false, err
						}
					}
				}
			}
		} else {
			poeForGate := 0
			if r.POE != nil {
				poeForGate = *r.POE
			} else if r.Status == VerificationVerified {
				poeForGate = 3
			}
			hasProof := r.Status == VerificationVerified || r.Source == "retest"
			liveness := "observed"
			if r.Status == VerificationVerified {
				liveness = "live"
			}
			q := verifier.EvaluateVulnerabilityQualification(liveness, funnel, strings.ToUpper(strings.TrimSpace(tier)), r.Status, poeForGate, hasProof)
			qualStatus, qualReason, qualDetail = q.Status, q.Reason, q.DetailMap()
			// Sealing applies to verified-but-low-value findings (not retests marking fixed).
			if qualStatus == verifier.QualificationSealed && r.Status == VerificationVerified && r.Claim != "fixed" {
				switch strings.ToLower(strings.TrimSpace(r.Source)) {
				case "report", "assessment", "verifier", "retest":
					if _, err := tx.Exec(`UPDATE findings SET status=$2 WHERE id=$1 AND COALESCE(status,'pending') IN ('pending','in_progress','confirmed')`, id, FindingSealed); err != nil {
						return false, err
					}
				}
			}
		}
	}
	var updated int64
	err = tx.QueryRow(`UPDATE findings SET
        verification_history=COALESCE(verification_history,'[]'::jsonb) ||
          jsonb_build_array(jsonb_strip_nulls(jsonb_build_object(
            'source',$2::text,'claim',$3::text,'status',$4::text,'note',$5::text,
            'evidence_version',$6::bigint,'poe',$7::int,'reference_id',NULLIF($8::bigint,0),
            'recorded_at',clock_timestamp(),'applied',$9::boolean,
            'snapshots',CASE WHEN $6::bigint IS NOT NULL THEN
                (SELECT jsonb_agg(snapshot_id ORDER BY position,id) FROM finding_traffic_bindings
                  WHERE finding_id=$1 AND role IN ('proof','verification')) END))),
        verification_revision=COALESCE(verification_revision,0)+1,
        verification_source=CASE WHEN $9 THEN $2 ELSE verification_source END,
        verification_claim=CASE WHEN $9 THEN $3 ELSE verification_claim END,
        verification_status=CASE WHEN $9 THEN $4 ELSE verification_status END,
        verification_note=CASE WHEN $9 THEN $5 ELSE verification_note END,
        verification_evidence_version=CASE WHEN $9 THEN $6 ELSE verification_evidence_version END,
        poe_level=CASE WHEN $9 THEN COALESCE($7,poe_level) ELSE poe_level END,
        qualification=CASE WHEN $9 AND $10 <> '' THEN $10 ELSE qualification END,
        qualification_reason=CASE WHEN $9 AND $10 <> '' THEN $11 ELSE qualification_reason END,
        qualification_detail=CASE WHEN $9 AND $10 <> '' THEN $12::jsonb ELSE qualification_detail END
        WHERE id=$1 RETURNING id`, id, r.Source, r.Claim, r.Status, r.Note, r.EvidenceVersion, r.POE, r.Reference, apply, qualStatus, qualReason, string(qualDetail)).Scan(&updated)
	return apply, err
}

// SetFindingVerification stores an assessment with no traffic dependency.
// Reports use SaveAssessedReport, which requires the exact snapshot examined.
func (d *DB) SetFindingVerification(findingID int64, status string, poe int, note string) error {
	tx, err := d.Begin()
	if err != nil {
		return err
	}
	defer tx.Rollback()
	if _, err = recordVerificationTx(tx, findingID, verificationRecord{Source: "assessment", Claim: status, Status: status, Note: note, POE: &poe}); err != nil {
		return err
	}
	return tx.Commit()
}

// SaveAssessedReport atomically attaches the report and the server's quote
// check. The client's version describes the report. The server snapshot also
// fences legacy unversioned calls and concurrent checks on the same evidence.
func (d *DB) SaveAssessedReport(ctx context.Context, before *DBFinding, report string, clientVersion *int64, status string, poe int, note string) (applied bool, err error) {
	if before == nil || before.NodeID == nil {
		return false, ErrFindingNotFound
	}
	if clientVersion != nil && *clientVersion != before.EvidenceVersion {
		return false, ErrEvidenceConflict
	}
	err = d.WithEvidenceTx(ctx, func(tx *sql.Tx) error {
		var id int64
		err := tx.QueryRowContext(ctx, `UPDATE findings SET report=$2,
          report_evidence_version=COALESCE($3::bigint,CASE WHEN evidence_version=0 THEN 0 ELSE -1 END)
          WHERE id=$1 AND node_id=$4 AND evidence_version=$5 AND COALESCE(verification_revision,0)=$6
            AND status=$7 AND vulnclass=$8 AND task_id IS NOT DISTINCT FROM $9 RETURNING id`,
			before.ID, report, clientVersion, *before.NodeID, before.EvidenceVersion, before.VerificationRevision,
			before.Status, before.VulnClass, before.TaskID).Scan(&id)
		if errors.Is(err, sql.ErrNoRows) {
			return ErrEvidenceConflict
		}
		if err != nil {
			return err
		}
		claim := "quotes_unconfirmed"
		if status == VerificationVerified {
			claim = "quotes_matched"
		}
		applied, err = recordVerificationTx(tx, id, verificationRecord{Source: "report", Claim: claim, Status: status, Note: note, EvidenceVersion: &before.EvidenceVersion, POE: &poe})
		return err
	})
	if err != nil {
		return false, err
	}
	return applied, nil
}
