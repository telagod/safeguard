package db

import (
	"database/sql"
	"encoding/json"
	"errors"
	"fmt"
	"strings"
	"time"
)

type ActionReport struct {
	ID             int64     `json:"id"`
	FindingID      *int64    `json:"finding_id,omitempty"`
	TaskID         *int64    `json:"task_id,omitempty"`
	Title          string    `json:"title"`
	Audience       string    `json:"audience"` // bug_bounty | blue_team | executive
	Severity       string    `json:"severity"`
	CVSSVector     string    `json:"cvss_vector"`
	CVSSScore      float64   `json:"cvss_score"`
	ReproductionMD string    `json:"reproduction_md"`
	ImpactMD       string    `json:"impact_md"`
	RemediationMD  string    `json:"remediation_md"`
	BodyMD         string    `json:"body_md"`
	POESnapshotIDs []string  `json:"poe_snapshot_ids"`
	Status         string    `json:"status"`
	CreatedAt      time.Time `json:"created_at"`
	UpdatedAt      time.Time `json:"updated_at"`
}

func validReportAudience(a string) string {
	switch strings.ToLower(strings.TrimSpace(a)) {
	case "blue_team", "executive":
		return strings.ToLower(strings.TrimSpace(a))
	default:
		return "bug_bounty"
	}
}

func defaultCVSSForSeverity(sev, tier string) (string, float64) {
	switch strings.ToLower(strings.TrimSpace(sev)) {
	case "critical":
		return "CVSS:3.1/AV:N/AC:L/PR:N/UI:N/S:C/C:H/I:H/A:N", 9.8
	case "high":
		if tier == "P0" {
			return "CVSS:3.1/AV:N/AC:L/PR:N/UI:N/S:U/C:H/I:H/A:N", 9.1
		}
		return "CVSS:3.1/AV:N/AC:L/PR:N/UI:N/S:U/C:H/I:L/A:N", 8.2
	case "medium":
		return "CVSS:3.1/AV:N/AC:L/PR:L/UI:N/S:U/C:L/I:L/A:N", 5.4
	default:
		return "CVSS:3.1/AV:N/AC:H/PR:L/UI:R/S:U/C:L/I:N/A:N", 3.1
	}
}

// BuildActionReportFromFinding deterministically renders a structured POE-backed
// report tailored to audience (bug_bounty | blue_team | executive).
func BuildActionReportFromFinding(f *DBFinding, bindings []FindingTrafficBinding, latestRun *VerificationRun, audience string) *ActionReport {
	aud := validReportAudience(audience)
	title := strings.TrimSpace(f.Name)
	if title == "" {
		title = strings.TrimSpace(f.VulnClass)
	}
	if title == "" {
		title = fmt.Sprintf("Finding #%d", f.ID)
	}
	cvssVec, cvssScore := defaultCVSSForSeverity(f.Severity, f.ValueTier)

	var poeIDs []string
	var repro strings.Builder
	if f.Summary != "" {
		repro.WriteString("### Summary\n\n" + f.Summary + "\n\n")
	}
	if f.Evidence != "" {
		repro.WriteString("### Raw Evidence\n\n```\n" + f.Evidence + "\n```\n\n")
	}
	if latestRun != nil {
		fmt.Fprintf(&repro, "### Automated Verification (V2 Funnel)\n\n- **Verifier**: `%s` (`stage=%d`, `verdict=%s`, `liveness=%s`, `tier=%s`)\n- **Request**: `%s`\n- **Response Status**: `%d`\n- **Outcome**: %s\n\n",
			latestRun.VerifierKey, latestRun.GateStage, latestRun.Verdict, latestRun.Liveness, latestRun.ValueTier,
			latestRun.RequestSummary, latestRun.ResponseStatus, latestRun.Reason)
	}
	if len(bindings) > 0 {
		repro.WriteString("### Proof-of-Execution (POE) Traffic Snapshots\n\n")
		for _, b := range bindings {
			poeIDs = append(poeIDs, b.SnapshotID)
			fmt.Fprintf(&repro, "- `%s` (%s): `%s %s` -> HTTP %d\n", b.SnapshotID, b.Role, b.Snapshot.Method, b.Snapshot.URL, b.Snapshot.Status)
		}
		repro.WriteString("\n")
	}

	var impact strings.Builder
	switch aud {
	case "executive":
		fmt.Fprintf(&impact, "Severity **%s** (CVSS %.1f, Tier %s). Confirmed exposure risks direct unauthorized access, credential/quota abuse, or data exfiltration across internet-facing infrastructure.", strings.ToUpper(f.Severity), cvssScore, f.ValueTier)
	case "blue_team":
		fmt.Fprintf(&impact, "SOC/Blue-Team triage priority **%s** (CVSS `%s`, %.1f). Search WAF, API gateway, and provider audit logs for anomalous calls matching bound POE endpoints above and rotate impacted secrets immediately.", strings.ToUpper(f.Severity), cvssVec, cvssScore)
	default:
		fmt.Fprintf(&impact, "**Severity**: %s (`%s`, score %.1f) · **PoE Level**: %d\n\n%s", strings.ToUpper(f.Severity), cvssVec, cvssScore, f.PoELevel, f.Summary)
	}

	remediation := "- Restrict network access / enforce strong authentication and authorization checks at the boundary.\n- Rotate and revoke any exposed credentials or tokens immediately and audit downstream provider logs.\n- Re-run verification via the SAFEGUARD V2 Funnel (`POST /api/findings/" + fmt.Sprintf("%d", f.ID) + "/verify`) to confirm remediation."
	if aud == "blue_team" {
		remediation += "\n- Add SIEM detection rules for the offending request signatures and verify no persistence backdoors remain."
	}

	body := fmt.Sprintf("# %s\n\n- **Audience**: %s\n- **Severity**: %s (%.1f `%s`)\n- **Funnel Verdict**: %s\n\n## Reproduction & POE\n\n%s## Impact\n\n%s\n\n## Remediation\n\n%s\n",
		title, aud, strings.ToUpper(f.Severity), cvssScore, cvssVec, f.FunnelVerdict, repro.String(), impact.String(), remediation)

	fid := f.ID
	return &ActionReport{
		FindingID:      &fid,
		TaskID:         f.TaskID,
		Title:          title,
		Audience:       aud,
		Severity:       strings.ToLower(strings.TrimSpace(f.Severity)),
		CVSSVector:     cvssVec,
		CVSSScore:      cvssScore,
		ReproductionMD: repro.String(),
		ImpactMD:       impact.String(),
		RemediationMD:  remediation,
		BodyMD:         body,
		POESnapshotIDs: poeIDs,
		Status:         "final",
	}
}

const actionReportCols = `id, finding_id, task_id, title, audience, severity, cvss_vector, cvss_score::float8, reproduction_md, impact_md, remediation_md, body_md, poe_snapshot_ids, status, created_at, updated_at`

func scanActionReport(sc interface{ Scan(...any) error }) (*ActionReport, error) {
	var r ActionReport
	var fid, tid sql.NullInt64
	var snapsRaw []byte
	if err := sc.Scan(&r.ID, &fid, &tid, &r.Title, &r.Audience, &r.Severity, &r.CVSSVector, &r.CVSSScore, &r.ReproductionMD, &r.ImpactMD, &r.RemediationMD, &r.BodyMD, &snapsRaw, &r.Status, &r.CreatedAt, &r.UpdatedAt); err != nil {
		return nil, err
	}
	if fid.Valid {
		v := fid.Int64
		r.FindingID = &v
	}
	if tid.Valid {
		v := tid.Int64
		r.TaskID = &v
	}
	r.POESnapshotIDs = []string{}
	if len(snapsRaw) > 0 {
		_ = json.Unmarshal(snapsRaw, &r.POESnapshotIDs)
	}
	return &r, nil
}

func (d *DB) CreateActionReport(r *ActionReport) (*ActionReport, error) {
	if r == nil || strings.TrimSpace(r.Title) == "" {
		return nil, errors.New("title is required")
	}
	snapsJSON := "[]"
	if len(r.POESnapshotIDs) > 0 {
		if b, err := json.Marshal(r.POESnapshotIDs); err == nil {
			snapsJSON = string(b)
		}
	}
	row := d.QueryRow(`
INSERT INTO action_reports(finding_id, task_id, title, audience, severity, cvss_vector, cvss_score, reproduction_md, impact_md, remediation_md, body_md, poe_snapshot_ids, status)
VALUES ($1,$2,$3,$4,$5,$6,$7,$8,$9,$10,$11,$12::jsonb,$13)
RETURNING `+actionReportCols,
		r.FindingID, r.TaskID, strings.TrimSpace(r.Title), validReportAudience(r.Audience),
		strings.ToLower(strings.TrimSpace(r.Severity)), r.CVSSVector, r.CVSSScore,
		r.ReproductionMD, r.ImpactMD, r.RemediationMD, r.BodyMD, snapsJSON,
		func() string {
			if strings.TrimSpace(r.Status) == "" {
				return "draft"
			}
			return r.Status
		}(),
	)
	return scanActionReport(row)
}

func (d *DB) ListActionReports(findingID int64, limit int) ([]*ActionReport, error) {
	if limit <= 0 || limit > 200 {
		limit = 50
	}
	q := `SELECT ` + actionReportCols + ` FROM action_reports`
	var args []any
	if findingID > 0 {
		args = append(args, findingID)
		q += ` WHERE finding_id=$1`
	}
	args = append(args, limit)
	q += fmt.Sprintf(` ORDER BY id DESC LIMIT $%d`, len(args))
	rows, err := d.Query(q, args...)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	out := []*ActionReport{}
	for rows.Next() {
		r, err := scanActionReport(rows)
		if err != nil {
			return nil, err
		}
		out = append(out, r)
	}
	return out, rows.Err()
}

func (d *DB) GetActionReport(id int64) (*ActionReport, error) {
	r, err := scanActionReport(d.QueryRow(`SELECT `+actionReportCols+` FROM action_reports WHERE id=$1`, id))
	if errors.Is(err, sql.ErrNoRows) {
		return nil, nil
	}
	return r, err
}

func (d *DB) UpdateActionReport(r *ActionReport) (*ActionReport, error) {
	if r == nil || r.ID <= 0 {
		return nil, errors.New("invalid report id")
	}
	row := d.QueryRow(`
UPDATE action_reports SET title=$2, audience=$3, severity=$4, cvss_vector=$5, cvss_score=$6,
    reproduction_md=$7, impact_md=$8, remediation_md=$9, body_md=$10, status=$11
WHERE id=$1 RETURNING `+actionReportCols,
		r.ID, r.Title, validReportAudience(r.Audience), r.Severity, r.CVSSVector, r.CVSSScore,
		r.ReproductionMD, r.ImpactMD, r.RemediationMD, r.BodyMD, r.Status,
	)
	res, err := scanActionReport(row)
	if errors.Is(err, sql.ErrNoRows) {
		return nil, nil
	}
	return res, err
}

func (d *DB) DeleteActionReport(id int64) error {
	_, err := d.Exec(`DELETE FROM action_reports WHERE id=$1`, id)
	return err
}
