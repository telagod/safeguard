package db

import (
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"fmt"
	"strings"
	"time"
)

// Unified Results model: one result record is one findings row.
//
// result_kind classifies what the result is at agent report time. The result
// state is derived from the existing findings columns: evidence_state from
// verification_status, disposition from status/report_state. Human marking
// (note, tags, disposition) writes back to those existing columns; status and
// report_state semantics are unchanged.

const (
	ResultKindCredential    = "credential"
	ResultKindAccess        = "access"
	ResultKindData          = "data"
	ResultKindVulnerability = "vulnerability"
)

// Result dispositions are the human-facing state derived from findings.status
// and findings.report_state.
const (
	ResultDispositionOpen      = "open"
	ResultDispositionConfirmed = "confirmed"
	ResultDispositionReported  = "reported"
	ResultDispositionAccepted  = "accepted"
	ResultDispositionRejected  = "rejected"
	ResultDispositionFixed     = "fixed"
	ResultDispositionIgnored   = "ignored"
	ResultDispositionDuplicate = "duplicate"
)

// Result evidence states are derived from findings.verification_status.
const (
	ResultEvidenceVerified   = "verified"
	ResultEvidenceUnverified = "unverified"
	ResultEvidenceDisproven  = "disproven"
)

var (
	ErrInvalidResultKind        = errors.New("invalid result kind")
	ErrInvalidResultState       = errors.New("invalid result state")
	ErrInvalidResultDisposition = errors.New("invalid result disposition")
	ErrResultEmptyPatch         = errors.New("nothing to update: provide disposition, note or tags")
)

// ValidResultKind reports whether k is one of the unified result kinds (or the
// empty, unclassified value).
func ValidResultKind(k string) bool {
	switch strings.ToLower(strings.TrimSpace(k)) {
	case "", ResultKindCredential, ResultKindAccess, ResultKindData, ResultKindVulnerability:
		return true
	}
	return false
}

// ValidResultDisposition reports whether d is a known unified disposition.
func ValidResultDisposition(d string) bool {
	switch strings.ToLower(strings.TrimSpace(d)) {
	case ResultDispositionOpen, ResultDispositionConfirmed, ResultDispositionReported,
		ResultDispositionAccepted, ResultDispositionRejected, ResultDispositionFixed,
		ResultDispositionIgnored, ResultDispositionDuplicate:
		return true
	}
	return false
}

// ValidResultState reports whether s is a known list filter state.
func ValidResultState(s string) bool {
	switch strings.ToLower(strings.TrimSpace(s)) {
	case "", "all", "open", "confirmed", "reported", "closed":
		return true
	}
	return false
}

// DeriveResultKind deterministically classifies a finding from its mechanical
// taxonomy when a reporting path did not classify it explicitly. It mirrors the
// fallback backfill in migration 0068 and returns "" when nothing matches.
func DeriveResultKind(vulnclass, findingCategory string) string {
	vc := strings.ToLower(strings.TrimSpace(vulnclass))
	fc := strings.ToLower(strings.TrimSpace(findingCategory))
	for _, token := range []string{vc, fc} {
		switch token {
		case "credential_exposure", "ai_key_leak", "secrets_config_leak", "ai_llm_keys":
			return ResultKindCredential
		}
	}
	switch vc {
	case "rce", "idor", "ssrf", "sqli", "xss", "path_traversal", "file_upload", "xxe",
		"open_redirect", "rate_limit_dos", "csrf", "cors":
		return ResultKindVulnerability
	case "storage_misconfig", "info_disclosure":
		return ResultKindData
	case "data_infra_unauth", "ai_llm_endpoints", "ai_endpoint_exposure", "cloud_iam_vcs",
		"cloud_iam_leak", "misconfiguration", "unauth_access", "auth_bypass",
		"broken_access_control", "network_other":
		return ResultKindAccess
	}
	switch fc {
	case "rce", "idor", "ssrf", "sqli", "xss", "path_traversal", "file_upload", "xxe",
		"open_redirect", "rate_limit_dos", "csrf", "cors":
		return ResultKindVulnerability
	case "storage_misconfig", "info_disclosure":
		return ResultKindData
	case "data_infra_unauth", "ai_llm_endpoints", "ai_endpoint_exposure", "cloud_iam_vcs",
		"cloud_iam_leak", "misconfiguration", "unauth_access", "auth_bypass",
		"broken_access_control", "network_other":
		return ResultKindAccess
	}
	return ""
}

// ResultEvidenceStateForVerification maps findings.verification_status onto the
// three-state evidence model: verified, disproven, or unverified.
func ResultEvidenceStateForVerification(verificationStatus string) string {
	switch strings.ToLower(strings.TrimSpace(verificationStatus)) {
	case "verified":
		return ResultEvidenceVerified
	case "false_positive":
		return ResultEvidenceDisproven
	default:
		return ResultEvidenceUnverified
	}
}

// ResultDispositionFor maps findings.status and findings.report_state onto the
// unified disposition. report_state (report workflow) takes precedence over
// status (triage).
func ResultDispositionFor(status, reportState string) string {
	switch strings.ToLower(strings.TrimSpace(reportState)) {
	case FindingReportSubmitted:
		return ResultDispositionReported
	case FindingReportAccepted:
		return ResultDispositionAccepted
	case FindingReportRejected:
		return ResultDispositionRejected
	case FindingReportDuplicate:
		return ResultDispositionDuplicate
	}
	switch strings.ToLower(strings.TrimSpace(status)) {
	case FindingFixed, FindingResolved:
		return ResultDispositionFixed
	case FindingFalsePositive, FindingIgnored:
		return ResultDispositionIgnored
	case FindingDuplicate:
		return ResultDispositionDuplicate
	case FindingRiskAccepted:
		return ResultDispositionAccepted
	case FindingConfirmed:
		return ResultDispositionConfirmed
	default:
		return ResultDispositionOpen
	}
}

// ResultDispositionToColumns maps a human PATCH disposition back onto the
// existing (status, report_state) columns. An empty status means "keep the
// current status" (report-workflow transitions do not rewrite triage).
//
// Non-report dispositions reset report_state to none because report_state takes
// precedence when deriving the disposition; without the reset, marking a
// reported/accepted row confirmed, fixed, ignored or duplicate would keep
// showing the old report stage.
func ResultDispositionToColumns(disposition string) (status, reportState string, ok bool) {
	switch strings.ToLower(strings.TrimSpace(disposition)) {
	case ResultDispositionOpen:
		return FindingPending, FindingReportNone, true
	case ResultDispositionConfirmed:
		return FindingConfirmed, FindingReportNone, true
	case ResultDispositionReported:
		return "", FindingReportSubmitted, true
	case ResultDispositionAccepted:
		return "", FindingReportAccepted, true
	case ResultDispositionRejected:
		return "", FindingReportRejected, true
	case ResultDispositionFixed:
		return FindingFixed, FindingReportNone, true
	case ResultDispositionIgnored:
		return FindingIgnored, FindingReportNone, true
	case ResultDispositionDuplicate:
		return FindingDuplicate, FindingReportNone, true
	}
	return "", "", false
}

// ResultRow is one unified result. Its JSON shape matches the frontend contract
// exactly.
type ResultRow struct {
	ID            int64    `json:"id"`
	FindingID     int64    `json:"finding_id"`
	TaskID        *int64   `json:"task_id"`
	Kind          string   `json:"kind"`
	Title         string   `json:"title"`
	Target        string   `json:"target"`
	Provider      string   `json:"provider"`
	Severity      string   `json:"severity"`
	EvidenceState string   `json:"evidence_state"`
	Disposition   string   `json:"disposition"`
	Note          string   `json:"note"`
	Tags          []string `json:"tags"`
	HasReport     bool     `json:"has_report"`
	ReportUpdated string   `json:"report_updated"`
	UpdatedAt     string   `json:"updated_at"`
}

// ResultsSummary counts the dispositions in the requested scope (kind/query/task)
// regardless of the state/include_closed filters.
type ResultsSummary struct {
	Open      int `json:"open"`
	Confirmed int `json:"confirmed"`
	Reported  int `json:"reported"`
	Closed    int `json:"closed"`
	Total     int `json:"total"`
}

// ResultsResponse is the GET /api/results payload.
type ResultsResponse struct {
	Summary ResultsSummary `json:"summary"`
	Results []ResultRow    `json:"results"`
}

// ResultFilter narrows ListResults.
type ResultFilter struct {
	Kind          string
	State         string // "", "all", "open", "confirmed", "reported", "closed"
	Query         string
	TaskID        int64
	IncludeClosed bool
	Limit         int
}

// ResultPatch is a partial operator update. Omitted (nil) fields are preserved.
type ResultPatch struct {
	Disposition *string   `json:"disposition"`
	Note        *string   `json:"note"`
	Tags        *[]string `json:"tags"`
}

const resultDispositionExpr = `CASE
	WHEN COALESCE(f.report_state,'none') = 'submitted' THEN 'reported'
	WHEN COALESCE(f.report_state,'none') = 'accepted' THEN 'accepted'
	WHEN COALESCE(f.report_state,'none') = 'rejected' THEN 'rejected'
	WHEN COALESCE(f.report_state,'none') = 'duplicate' THEN 'duplicate'
	WHEN COALESCE(f.status,'pending') IN ('fixed','resolved') THEN 'fixed'
	WHEN COALESCE(f.status,'pending') IN ('false_positive','ignored') THEN 'ignored'
	WHEN COALESCE(f.status,'pending') = 'duplicate' THEN 'duplicate'
	WHEN COALESCE(f.status,'pending') = 'risk_accepted' THEN 'accepted'
	WHEN COALESCE(f.status,'pending') = 'confirmed' THEN 'confirmed'
	ELSE 'open' END`

// resultSelectCols must stay in sync with scanResultRow. Card target/provider
// are preferred (confirmed/limited cards first); result_meta is the fallback; a
// missing value stays empty (never fabricated).
const resultSelectCols = `f.id, f.task_id, COALESCE(f.result_kind,''),
	COALESCE(NULLIF(f.name,''), f.vulnclass, ''),
	COALESCE(
		(SELECT NULLIF(b.target,'') FROM briefing_cards b
		  WHERE b.finding_id = f.id AND b.target <> ''
		  ORDER BY CASE WHEN b.verdict IN ('confirmed','limited') THEN 0 ELSE 1 END, b.id
		  LIMIT 1),
		NULLIF(f.result_meta->>'target',''), ''),
	COALESCE(
		(SELECT NULLIF(b.provider,'') FROM briefing_cards b
		  WHERE b.finding_id = f.id AND b.provider <> ''
		  ORDER BY CASE WHEN b.verdict IN ('confirmed','limited') THEN 0 ELSE 1 END, b.id
		  LIMIT 1),
		NULLIF(f.result_meta->>'provider',''), ''),
	COALESCE(f.severity,''), COALESCE(f.verification_status,'unverified'),
	` + resultDispositionExpr + `,
	COALESCE(f.result_note,''), COALESCE(f.result_tags,'[]'::jsonb),
	(COALESCE(f.report,'') <> ''), f.created_at`

type rowScanner interface {
	Scan(...any) error
}

func scanResultRow(sc rowScanner) (*ResultRow, error) {
	var row ResultRow
	var taskID sql.NullInt64
	var verificationStatus, tagsRaw string
	var createdAt time.Time
	if err := sc.Scan(
		&row.ID, &taskID, &row.Kind, &row.Title, &row.Target, &row.Provider,
		&row.Severity, &verificationStatus, &row.Disposition, &row.Note,
		&tagsRaw, &row.HasReport, &createdAt,
	); err != nil {
		return nil, err
	}
	row.FindingID = row.ID
	if taskID.Valid {
		v := taskID.Int64
		row.TaskID = &v
	}
	row.EvidenceState = ResultEvidenceStateForVerification(verificationStatus)
	row.Tags = parseResultTags(tagsRaw)
	// No report timestamp column exists; the contract allows an empty string.
	row.ReportUpdated = ""
	row.UpdatedAt = createdAt.UTC().Format(time.RFC3339)
	return &row, nil
}

func parseResultTags(raw string) []string {
	out := []string{}
	if strings.TrimSpace(raw) == "" {
		return out
	}
	_ = json.Unmarshal([]byte(raw), &out)
	if out == nil {
		return []string{}
	}
	return out
}

// normalizeResultTags trims, drops blanks, and deduplicates while preserving
// order.
func normalizeResultTags(in []string) []string {
	out := make([]string, 0, len(in))
	seen := make(map[string]bool, len(in))
	for _, tag := range in {
		tag = strings.TrimSpace(tag)
		if tag == "" || seen[tag] {
			continue
		}
		seen[tag] = true
		out = append(out, tag)
	}
	return out
}

// ListResults returns unified results matching filter plus summary counts.
func (d *DB) ListResults(filter ResultFilter) (*ResultsResponse, error) {
	kind := strings.ToLower(strings.TrimSpace(filter.Kind))
	if kind == "all" {
		kind = ""
	}
	if !ValidResultKind(kind) {
		return nil, ErrInvalidResultKind
	}
	state := strings.ToLower(strings.TrimSpace(filter.State))
	if !ValidResultState(state) {
		return nil, ErrInvalidResultState
	}
	limit := filter.Limit
	if limit <= 0 || limit > 2000 {
		limit = 1000
	}

	scope := []string{"f.deleted_at IS NULL"}
	args := []any{}
	if kind != "" {
		args = append(args, kind)
		scope = append(scope, fmt.Sprintf("f.result_kind = $%d", len(args)))
	}
	if filter.TaskID > 0 {
		args = append(args, filter.TaskID)
		scope = append(scope, fmt.Sprintf("f.task_id = $%d", len(args)))
	}
	if query := strings.TrimSpace(filter.Query); query != "" {
		escaped := strings.NewReplacer(`\`, `\\`, `%`, `\%`, `_`, `\_`).Replace(query)
		args = append(args, "%"+escaped+"%")
		p := fmt.Sprintf("$%d", len(args))
		scope = append(scope, fmt.Sprintf(`(
			COALESCE(f.name,'') ILIKE %s ESCAPE '\' OR
			COALESCE(f.vulnclass,'') ILIKE %s ESCAPE '\' OR
			COALESCE(f.summary,'') ILIKE %s ESCAPE '\' OR
			COALESCE(f.evidence,'') ILIKE %s ESCAPE '\' OR
			COALESCE(f.result_note,'') ILIKE %s ESCAPE '\' OR
			COALESCE(f.result_meta->>'target','') ILIKE %s ESCAPE '\' OR
			COALESCE(f.result_meta->>'provider','') ILIKE %s ESCAPE '\' OR
			f.id::text ILIKE %s ESCAPE '\' OR
			('#' || f.id::text) ILIKE %s ESCAPE '\' OR
			EXISTS (SELECT 1 FROM briefing_cards b WHERE b.finding_id = f.id AND (
				COALESCE(b.title,'') ILIKE %s ESCAPE '\' OR
				COALESCE(b.target,'') ILIKE %s ESCAPE '\' OR
				COALESCE(b.provider,'') ILIKE %s ESCAPE '\' OR
				COALESCE(b.kind,'') ILIKE %s ESCAPE '\'
			))
		)`, p, p, p, p, p, p, p, p, p, p, p, p, p))
	}
	scopeSQL := strings.Join(scope, " AND ")

	// Summary counts the whole scope (kind/query/task); state/include_closed
	// only narrow the returned rows.
	var response ResultsResponse
	summarySQL := `SELECT
		count(*) FILTER (WHERE d = 'open'),
		count(*) FILTER (WHERE d = 'confirmed'),
		count(*) FILTER (WHERE d = 'reported'),
		count(*) FILTER (WHERE d IN ('accepted','rejected','fixed','ignored','duplicate')),
		count(*)
	FROM (SELECT ` + resultDispositionExpr + ` AS d FROM findings f WHERE ` + scopeSQL + `) s`
	if err := d.QueryRow(summarySQL, args...).Scan(
		&response.Summary.Open, &response.Summary.Confirmed, &response.Summary.Reported,
		&response.Summary.Closed, &response.Summary.Total,
	); err != nil {
		return nil, err
	}

	resultConds := append([]string{}, scope...)
	switch state {
	case "open", "confirmed", "reported":
		resultConds = append(resultConds, resultDispositionExpr+" = '"+state+"'")
	case "closed":
		resultConds = append(resultConds, resultDispositionExpr+" IN ('accepted','rejected','fixed','ignored','duplicate')")
	default:
		if !filter.IncludeClosed {
			resultConds = append(resultConds, resultDispositionExpr+" NOT IN ('accepted','rejected','fixed','ignored','duplicate')")
		}
	}
	resultArgs := append([]any{}, args...)
	resultArgs = append(resultArgs, limit)
	query := `SELECT ` + resultSelectCols + `
	FROM findings f
	WHERE ` + strings.Join(resultConds, " AND ") + `
	ORDER BY f.created_at DESC, f.id DESC
	LIMIT $` + fmt.Sprintf("%d", len(resultArgs))
	rows, err := d.Query(query, resultArgs...)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	response.Results = []ResultRow{}
	for rows.Next() {
		row, err := scanResultRow(rows)
		if err != nil {
			return nil, err
		}
		response.Results = append(response.Results, *row)
	}
	if err := rows.Err(); err != nil {
		return nil, err
	}
	return &response, nil
}

// GetResult returns one unified result row, or nil when no live finding has id.
func (d *DB) GetResult(id int64) (*ResultRow, error) {
	if id <= 0 {
		return nil, nil
	}
	row, err := scanResultRow(d.QueryRow(`SELECT `+resultSelectCols+`
		FROM findings f WHERE f.id = $1 AND f.deleted_at IS NULL`, id))
	if errors.Is(err, sql.ErrNoRows) {
		return nil, nil
	}
	if err != nil {
		return nil, err
	}
	return row, nil
}

// MarkResult applies an operator disposition/note/tags update to one result and
// records who marked it. Omitted patch fields are preserved. The underlying
// findings.status/report_state updates reuse the existing triage paths
// (notification, node-payload mirror, goal reopening, lesson sync).
func (d *DB) MarkResult(id int64, patch ResultPatch, markedBy string) (*ResultRow, error) {
	if id <= 0 {
		return nil, ErrFindingNotFound
	}
	if patch.Disposition == nil && patch.Note == nil && patch.Tags == nil {
		return nil, ErrResultEmptyPatch
	}
	if patch.Disposition != nil {
		disp := strings.ToLower(strings.TrimSpace(*patch.Disposition))
		if !ValidResultDisposition(disp) {
			return nil, ErrInvalidResultDisposition
		}
		patch.Disposition = &disp
	}
	if patch.Tags != nil {
		clean := normalizeResultTags(*patch.Tags)
		patch.Tags = &clean
	}
	markedBy = strings.TrimSpace(markedBy)
	if markedBy == "" {
		markedBy = "operator"
	}

	ctx := context.Background()
	err := d.WithEvidenceTx(ctx, func(tx *sql.Tx) error {
		var exists bool
		if err := tx.QueryRowContext(ctx, `SELECT EXISTS(SELECT 1 FROM findings WHERE id=$1 AND deleted_at IS NULL)`, id).Scan(&exists); err != nil {
			return err
		}
		if !exists {
			return ErrFindingNotFound
		}
		statusChanged := false
		if patch.Disposition != nil {
			nextStatus, nextReportState, ok := ResultDispositionToColumns(*patch.Disposition)
			if !ok {
				return ErrInvalidResultDisposition
			}
			if nextStatus != "" {
				_, found, changed, _, err := SetFindingStatusTx(ctx, tx, id, nextStatus)
				if err != nil {
					return err
				}
				if !found {
					return ErrFindingNotFound
				}
				statusChanged = changed
			}
			if nextReportState != "" {
				if _, found, _, err := setFindingReportStateTx(ctx, tx, id, nextReportState); err != nil {
					return err
				} else if !found {
					return ErrFindingNotFound
				}
			}
		}
		sets := []string{"result_marked_by=$2", "result_marked_at=now()"}
		args := []any{id, markedBy}
		if patch.Note != nil {
			args = append(args, *patch.Note)
			sets = append(sets, fmt.Sprintf("result_note=$%d", len(args)))
		}
		if patch.Tags != nil {
			raw, _ := json.Marshal(*patch.Tags)
			args = append(args, string(raw))
			sets = append(sets, fmt.Sprintf("result_tags=$%d::jsonb", len(args)))
		}
		if _, err := tx.ExecContext(ctx, `UPDATE findings SET `+strings.Join(sets, ", ")+` WHERE id=$1`, args...); err != nil {
			return err
		}
		if statusChanged {
			if err := syncLessonsForFindingTx(ctx, tx, id); err != nil {
				return err
			}
		}
		return nil
	})
	if err != nil {
		return nil, err
	}
	d.InvalidateLootFunnelCache()
	return d.GetResult(id)
}
