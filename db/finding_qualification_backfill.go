package db

import (
	"context"
	"database/sql"
	"encoding/json"
	"strings"

	"github.com/telagod/safeguard/verifier"
)

// backfillFindingQualification applies the deterministic qualification gate to
// existing findings once, after migration 0071 added the columns. Rows already
// evaluated keep their verdict; rows that predate the gate are classified from
// their stored liveness/verification/value evidence. Sealed live findings get
// status='sealed' so they are excluded from usable loot and briefings.
func (d *DB) backfillFindingQualification(ctx context.Context) error {
	if d == nil || d.DB == nil {
		return nil
	}
	tx, err := d.BeginTx(ctx, nil)
	if err != nil {
		return err
	}
	defer tx.Rollback()
	if _, err := tx.ExecContext(ctx, `SELECT pg_advisory_xact_lock($1)`, findingEvidenceLockKey); err != nil {
		return err
	}
	rows, err := tx.QueryContext(ctx, `SELECT id, COALESCE(status,'pending'), COALESCE(funnel_verdict,'unverified'),
       COALESCE(value_tier,''), COALESCE(finding_category,''), COALESCE(verification_status,'unverified'),
       COALESCE(poe_level,0), COALESCE(qualification,'unverified')
FROM findings
WHERE COALESCE(result_kind,'') IN ('credential','access','data','vulnerability')
  AND (qualification IS NULL OR qualification = '' OR qualification = 'unverified')
  AND id NOT IN (SELECT finding_id FROM verification_runs WHERE finding_id IS NOT NULL AND metadata ? 'qualification')
LIMIT 100000`)
	if err != nil {
		return err
	}
	type row struct {
		id            int64
		status        string
		funnel        string
		tier          string
		category      string
		verStatus     string
		poe           int
		qualification string
	}
	// Collect the latest verification-run metadata per finding for credential
	// evidence; one query avoids an N+1 scan on large databases.
	runMeta := map[int64]map[string]any{}
	runSummary := map[int64][2]string{}
	rrows, rerr := tx.QueryContext(ctx, `SELECT DISTINCT ON (finding_id) finding_id, COALESCE(metadata,'{}'::jsonb)::text,
       COALESCE(request_summary,''), COALESCE(response_excerpt,'')
FROM verification_runs WHERE finding_id IS NOT NULL ORDER BY finding_id, id DESC`)
	if rerr == nil {
		for rrows.Next() {
			var fid int64
			var raw, reqSum, respEx string
			if err := rrows.Scan(&fid, &raw, &reqSum, &respEx); err == nil {
				var m map[string]any
				_ = json.Unmarshal([]byte(raw), &m)
				runMeta[fid] = m
				runSummary[fid] = [2]string{reqSum, respEx}
			}
		}
		_ = rrows.Close()
	}
	var list []row
	for rows.Next() {
		var r row
		if err := rows.Scan(&r.id, &r.status, &r.funnel, &r.tier, &r.category, &r.verStatus, &r.poe, &r.qualification); err != nil {
			rows.Close()
			return err
		}
		list = append(list, r)
	}
	if err := rows.Close(); err != nil {
		return err
	}
	if err := rows.Err(); err != nil {
		return err
	}
	for _, r := range list {
		meta := runMeta[r.id]
		summary := runSummary[r.id]
		// Derive credential vs non-credential from the stored category. A live
		// credential row that failed the value gate is sealed; a revoked row
		// keeps its existing false_positive rejection.
		isCred := verifier.IsCredentialCategory(r.category, "", "")
		var res verifier.QualificationResult
		if isCred {
			liveness := strings.ToLower(strings.TrimSpace(r.funnel))
			switch liveness {
			case "confirmed":
				liveness = "live"
			case "rejected":
				liveness = "revoked"
			case "inconclusive", "error", "":
				liveness = "unverified"
			}
			spend, known, spendEv := verifier.ExtractSpendCapacityUSD(meta, stringMetaAny(meta, "billing_tier"), stringMetaAny(meta, "quota_note"), summary[1])
			modelCallable, modelEv := verifier.DeriveModelCallable(verifier.ModelCallableFromMetadata(meta), summary[0], summary[1])
			res = verifier.EvaluateCredentialQualification(liveness, "", "", r.category, r.tier, "", "", spend, known, spendEv, modelCallable, modelEv)
		} else {
			liveness := "unverified"
			verdict := r.funnel
			switch strings.ToLower(strings.TrimSpace(r.status)) {
			case FindingConfirmed:
				liveness = "observed"
				if strings.EqualFold(r.funnel, "confirmed") {
					liveness = "live"
				}
			case FindingFalsePositive, FindingIgnored, FindingDuplicate, FindingFixed, FindingResolved:
				if r.funnel == "" || r.funnel == "unverified" {
					verdict = "rejected"
				}
			}
			hasProof := r.poe >= 3 || strings.EqualFold(r.verStatus, "verified") || r.funnel == "confirmed"
			res = verifier.EvaluateVulnerabilityQualification(liveness, verdict, r.tier, r.verStatus, r.poe, hasProof)
		}
		qualDetail := res.DetailMap()
		nextStatus := r.status
		if res.Status == verifier.QualificationSealed && r.funnel == "confirmed" {
			switch strings.ToLower(strings.TrimSpace(r.status)) {
			case FindingConfirmed:
				nextStatus = FindingSealed
			}
		}
		if _, err := tx.ExecContext(ctx, `UPDATE findings SET qualification=$2, qualification_reason=$3,
    qualification_detail=$4::jsonb, status=$5 WHERE id=$1 AND COALESCE(qualification,'unverified')='unverified'`,
			r.id, res.Status, res.Reason, string(qualDetail), nextStatus); err != nil {
			return err
		}
	}
	return tx.Commit()
}

// BackfillFindingQualification runs the one-time qualification backfill.
func (d *DB) BackfillFindingQualification(ctx context.Context) error {
	if d == nil || d.DB == nil {
		return nil
	}
	if ctx == nil {
		ctx = context.Background()
	}
	var has bool
	if err := d.QueryRowContext(ctx, `SELECT EXISTS(SELECT 1 FROM information_schema.columns WHERE table_name='findings' AND column_name='qualification')`).Scan(&has); err != nil || !has {
		return err
	}
	var done sql.NullString
	if err := d.QueryRowContext(ctx, `SELECT value FROM settings WHERE key='qualification_backfill_v1'`).Scan(&done); err != nil && err != sql.ErrNoRows {
		return err
	}
	if done.String == "true" {
		return nil
	}
	if err := d.backfillFindingQualification(ctx); err != nil {
		return err
	}
	_, err := d.ExecContext(ctx, `INSERT INTO settings(key,value) VALUES('qualification_backfill_v1','true') ON CONFLICT(key) DO UPDATE SET value='true'`)
	if err != nil {
		return err
	}
	d.InvalidateLootFunnelCache()
	return nil
}
