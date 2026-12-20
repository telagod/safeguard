package db

import (
	"context"
	"fmt"
	"sort"
	"strings"
	"time"
	"unicode"
	"unicode/utf8"
)

// Coverage ledger (modeled on Strix strix/report/coverage.py, skill_coverage_gaps).
// Two layers: agent_reported = the entries workers write with record_coverage;
// machine_observed = execution facts (asset coverage from TaskCoverageWithSources,
// findings). The ledger adds the risk-class dimension and the negative results; it
// never recomputes tested assets. A risk class with no entry is unexamined, never
// clean, and a no_issue_found is never derived from the absence of a finding.

// Ledger outcomes.
const (
	OutcomeReported      = "reported"
	OutcomeNoIssueFound  = "no_issue_found"
	OutcomeRuledOut      = "ruled_out"
	OutcomeNotApplicable = "not_applicable"
	OutcomeNeedsFollowUp = "needs_follow_up"
)

// Gap kinds.
const (
	GapNeedsFollowUp       = "needs_follow_up"
	GapUnrecordedRiskClass = "unrecorded_risk_class"
	GapFrontierLimit       = "frontier_limit_reached"
	GapMissingEvidence     = "missing_evidence"
	GapMissingReason       = "missing_reason"
)

// EndReasonBudget is the tasks.end_reason of a run settled by the run-budget
// wrap-up (server/engine_timeout.go); completeness reads it back. The column is
// per run: a revive to running clears it (ApplyTaskAdmission, SetStatus).
const EndReasonBudget = "budget"

// Ledger field limits (characters, after normalisation). Over a limit the write
// is refused, never truncated.
const (
	MaxCoverageSurface  = 200
	MaxCoverageRiskArea = 64
	MaxCoverageVector   = 64
	MaxCoverageEvidence = 500
	MaxCoverageReason   = 500
	// MaxCoverageRowsPerTask caps the current rows of one task: a new key beyond
	// it is refused, an update of an existing key is always allowed. The history
	// is append-only and not capped.
	MaxCoverageRowsPerTask = 2000
)

// ValidCoverageOutcome reports whether o is one of the five ledger outcomes.
func ValidCoverageOutcome(o string) bool {
	switch o {
	case OutcomeReported, OutcomeNoIssueFound, OutcomeRuledOut, OutcomeNotApplicable, OutcomeNeedsFollowUp:
		return true
	}
	return false
}

// CoverageEntry is one agent_reported row: surface + risk_area + vector + outcome + evidence + reason.
// Vector is the entry vector for a surface (for example http, deeplink or
// exported_activity); it is empty for the historical single-vector web cells.
type CoverageEntry struct {
	// SourceStatus is populated only by the read-only assessment, never by the submitter.
	SourceStatus  string `json:"source_status,omitempty"`
	missingIntent bool
	Surface       string    `json:"surface"`
	RiskArea      string    `json:"risk_area"`
	Vector        string    `json:"vector,omitempty"`
	Actor         string    `json:"actor,omitempty"`
	Outcome       string    `json:"outcome"`
	Evidence      string    `json:"evidence"`
	Reason        string    `json:"reason"`
	Worker        string    `json:"worker,omitempty"`
	IntentID      int64     `json:"intent_id,omitempty"`
	UpdatedAt     time.Time `json:"updated_at"`
}

// CoverageGap is one open item: a follow-up, an unrecorded mandatory class, or an
// entry missing its required evidence/reason.
type CoverageGap struct {
	Kind     string `json:"kind"`
	Surface  string `json:"surface,omitempty"`
	RiskArea string `json:"risk_area"`
	Vector   string `json:"vector,omitempty"`
	Actor    string `json:"actor,omitempty"`
}

func (g CoverageGap) String() string {
	var base string
	if g.Surface == "" {
		base = g.Kind + " " + g.RiskArea
	} else {
		base = g.Kind + " " + g.Surface + " " + g.RiskArea
	}
	if g.Actor != "" {
		base += " [actor=" + g.Actor + "]"
	}
	if g.Vector != "" {
		base += " [vector=" + g.Vector + "]"
	}
	return base
}

// CoverageCompleteness reports run termination, independently of coverage gaps. Caveat is
// always set: an incomplete run is never reported silently.
type CoverageCompleteness struct {
	Complete bool   `json:"complete"`
	State    string `json:"state"` // complete | in_progress | paused | timeout | budget | aborted
	Caveat   string `json:"caveat"`
}

// FrontierDisposition breaks down the stored coverage cells. A closed cell
// can be a waiver, an exclusion or a self-reported result.
type FrontierDisposition struct {
	Total         int `json:"total"`
	Waived        int `json:"waived"`
	OutOfScope    int `json:"out_of_scope"`
	ReportedClean int `json:"reported_clean"`
	OpenStatic    int `json:"open_static"`
	OpenDevice    int `json:"open_device"`
}

// CoverageLedger is the ledger document of one task.
type CoverageLedger struct {
	Assessment      *CoverageAssessment   `json:"assessment,omitempty"`
	Disposition     *FrontierDisposition  `json:"frontier_disposition,omitempty"`
	EntriesOmitted  int                   `json:"entries_omitted,omitempty"`
	GapsOmitted     int                   `json:"gaps_omitted,omitempty"`
	OmissionReason  string                `json:"omission_reason,omitempty"`
	Entries         []CoverageEntry       `json:"entries"`
	Gaps            []CoverageGap         `json:"gaps"`
	Unexamined      []string              `json:"unexamined"`        // mandatory classes with no entry
	FindingsByClass map[string]int        `json:"findings_by_class"` // machine_observed
	Completeness    *CoverageCompleteness `json:"completeness"`
}

func normRiskArea(s string) string { return strings.ToLower(NormalizeCoverageField(s)) }

// normCoverageVector folds an entry vector to one lower-case line so the same
// vector written by two paths matches the seeded frontier cell.
func normCoverageVector(s string) string { return strings.ToLower(NormalizeCoverageField(s)) }

// NormalizeCoverageField folds an agent-reported ledger field to one line: every
// control character (C0, DEL, C1) and the Unicode line/paragraph separators become
// a space, runs of whitespace collapse to one space, and the ends are trimmed. The
// fields reach the planner prompt and the report, so they must not carry newlines.
func NormalizeCoverageField(s string) string {
	s = strings.Map(func(r rune) rune {
		if unicode.IsControl(r) || r == ' ' || r == ' ' {
			return ' '
		}
		return r
	}, s)
	return strings.Join(strings.Fields(s), " ")
}

// normalizeCoverageEntries normalises the agent-reported fields of e, expands
// any reviewed risk-area alias into its canonical risk class(es), and checks
// required fields, the outcome, and all length limits.
func normalizeCoverageEntries(e CoverageEntry) ([]CoverageEntry, error) {
	e.Surface = NormalizeCoverageField(e.Surface)
	e.Vector = normCoverageVector(e.Vector)
	e.Evidence, e.Reason = NormalizeCoverageField(e.Evidence), NormalizeCoverageField(e.Reason)
	actor, err := normCoverageActor(e.Actor)
	if err != nil {
		return nil, err
	}
	e.Actor = actor
	riskAreas := CanonicalCoverageRiskAreas(e.RiskArea)
	if e.Surface == "" || len(riskAreas) == 0 {
		return nil, fmt.Errorf("task, surface and risk_area are required")
	}
	if !ValidCoverageOutcome(e.Outcome) {
		return nil, fmt.Errorf("outcome must be one of reported, no_issue_found, ruled_out, not_applicable, needs_follow_up")
	}
	for _, f := range []struct {
		name, v string
		max     int
	}{{"surface", e.Surface, MaxCoverageSurface},
		{"vector", e.Vector, MaxCoverageVector},
		{"evidence", e.Evidence, MaxCoverageEvidence}, {"reason", e.Reason, MaxCoverageReason}} {
		if utf8.RuneCountInString(f.v) > f.max {
			return nil, fmt.Errorf("%s too long (max %d)", f.name, f.max)
		}
	}
	entries := make([]CoverageEntry, 0, len(riskAreas))
	seen := make(map[string]struct{}, len(riskAreas))
	for _, ra := range riskAreas {
		if utf8.RuneCountInString(ra) > MaxCoverageRiskArea {
			return nil, fmt.Errorf("risk_area too long (max %d)", MaxCoverageRiskArea)
		}
		if _, dup := seen[ra]; dup {
			continue
		}
		seen[ra] = struct{}{}
		entry := e
		entry.RiskArea = ra
		entries = append(entries, entry)
	}
	return entries, nil
}

// RecordCoverage upserts the current row of (task, surface, risk_area, actor, vector) and appends
// the write to the history, in one transaction. Reviewed risk-area aliases are
// canonicalised (expanding compound aliases atomically across their canonical
// classes while enforcing MaxCoverageRowsPerTask for the whole write).
func (s *AssetStore) RecordCoverage(taskID int64, e CoverageEntry) error {
	if taskID <= 0 {
		return fmt.Errorf("task, surface and risk_area are required")
	}
	entries, err := normalizeCoverageEntries(e)
	if err != nil {
		return err
	}
	tx, err := s.db.Begin()
	if err != nil {
		return err
	}
	defer tx.Rollback() //nolint:errcheck
	// Serialise the writers of one task so the row cap holds under concurrency.
	if _, err := tx.Exec(`SELECT 1 FROM tasks WHERE id=$1 FOR UPDATE`, taskID); err != nil {
		return err
	}
	var current int
	if err := tx.QueryRow(`SELECT COUNT(*) FROM coverage_ledger WHERE task_id=$1`, taskID).Scan(&current); err != nil {
		return err
	}
	newRows := 0
	for _, entry := range entries {
		var exists bool
		if err := tx.QueryRow(`SELECT EXISTS (SELECT 1 FROM coverage_ledger WHERE task_id=$1 AND surface=$2 AND risk_area=$3 AND vector=$4 AND actor=$5)`,
			taskID, entry.Surface, entry.RiskArea, entry.Vector, entry.Actor).Scan(&exists); err != nil {
			return err
		}
		if !exists {
			newRows++
		}
	}
	if newRows > 0 && current+newRows > MaxCoverageRowsPerTask {
		return fmt.Errorf("coverage ledger full for this task (max %d entries): update an existing surface and risk_area instead", MaxCoverageRowsPerTask)
	}
	for _, entry := range entries {
		args := []any{taskID, entry.Surface, entry.RiskArea, entry.Actor, entry.Vector, entry.Outcome, entry.Evidence, entry.Reason, entry.Worker, nullID(entry.IntentID)}
		if _, err := tx.Exec(`INSERT INTO coverage_ledger_history(task_id, surface, risk_area, actor, vector, outcome, evidence, reason, worker, intent_id)
VALUES ($1,$2,$3,$4,$5,$6,$7,$8,$9,$10)`, args...); err != nil {
			return err
		}
		if _, err := tx.Exec(`INSERT INTO coverage_ledger(task_id, surface, risk_area, actor, vector, outcome, evidence, reason, worker, intent_id)
VALUES ($1,$2,$3,$4,$5,$6,$7,$8,$9,$10)
ON CONFLICT (task_id, surface, risk_area, actor, vector) DO UPDATE SET outcome=EXCLUDED.outcome, evidence=EXCLUDED.evidence,
  reason=EXCLUDED.reason, worker=EXCLUDED.worker, intent_id=EXCLUDED.intent_id, updated_at=now()`, args...); err != nil {
			return err
		}
		if err := syncFrontierFromEntryTx(tx, taskID, entry); err != nil {
			return err
		}
	}
	return tx.Commit()
}

func nullID(id int64) any {
	if id <= 0 {
		return nil
	}
	return id
}

// CoverageEntryCount returns the number of current ledger rows of a task.
func (s *AssetStore) CoverageEntryCount(taskID int64) (int, error) {
	var n int
	err := s.db.QueryRow(`SELECT COUNT(*) FROM coverage_ledger WHERE task_id=$1`, taskID).Scan(&n)
	return n, err
}

// CoverageLedger loads the ledger document of a task: its entries, the mandatory
// classes (goal vulnclass), the findings per class and the task's end state.
func (s *AssetStore) CoverageLedger(taskID int64) (*CoverageLedger, error) {
	l, err := readCoverageLedger(context.Background(), s.db, taskID, nil)
	if err != nil {
		return nil, err
	}
	var scope FrontierDisposition
	if err := s.db.QueryRow(`SELECT count(*), count(*) FILTER(WHERE state='waived'),
        count(*) FILTER(WHERE state='out_of_scope'),count(*) FILTER(WHERE state='reported_clean'),
        count(*) FILTER(WHERE state IN ('untested','running') AND NOT requires_device),
        count(*) FILTER(WHERE state IN ('untested','running') AND requires_device)
        FROM coverage_frontier WHERE task_id=$1`, taskID).Scan(&scope.Total, &scope.Waived, &scope.OutOfScope,
		&scope.ReportedClean, &scope.OpenStatic, &scope.OpenDevice); err != nil {
		return nil, err
	}
	l.applyDisposition(scope)
	return l, nil
}

func (l *CoverageLedger) applyDisposition(scope FrontierDisposition) {
	if scope.Total > 0 {
		l.Disposition = &scope
	}
	if scope.Total >= MaxFrontierCellsPerTask {
		l.Gaps = append([]CoverageGap{{Kind: GapFrontierLimit, RiskArea: "scope"}}, l.Gaps...)
	}

}

func readCoverageLedger(ctx context.Context, q coverageReader, taskID int64, preview *coveragePreview) (*CoverageLedger, error) {
	var rawClasses []string
	if err := scanCoverageStrings(ctx, q, &rawClasses, `SELECT DISTINCT lower(btrim(n.payload->>'vulnclass')) FROM exploration_nodes n
JOIN tasks t ON t.exploration_id=n.exploration_id
WHERE t.id=$1 AND n.kind='goal' AND COALESCE(btrim(n.payload->>'vulnclass'),'')<>'' ORDER BY 1`, taskID); err != nil {
		return nil, err
	}
	classes := expandCanonicalRiskAreas(rawClasses)
	var entries, overflow []CoverageEntry
	invalidIntent := "false"
	if preview != nil {
		invalidIntent = `intent_id IS NOT NULL AND NOT EXISTS (
     SELECT 1 FROM tasks t JOIN exploration_nodes n ON n.exploration_id=t.exploration_id
     WHERE t.id=$1 AND n.kind='intent' AND n.state <> 'deleted' AND n.id=coverage_ledger.intent_id)`
	}
	rows, err := q.QueryContext(ctx, `SELECT surface, risk_area, COALESCE(vector,''), COALESCE(actor,''), outcome, evidence, reason, worker, COALESCE(intent_id,0), updated_at, `+invalidIntent+`
FROM coverage_ledger WHERE task_id=$1 ORDER BY risk_area, surface, actor, vector`, taskID)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	for rows.Next() {
		var e CoverageEntry
		if err := rows.Scan(&e.Surface, &e.RiskArea, &e.Vector, &e.Actor, &e.Outcome, &e.Evidence, &e.Reason, &e.Worker, &e.IntentID, &e.UpdatedAt, &e.missingIntent); err != nil {
			return nil, err
		}
		if preview == nil || len(entries) < MaxCoverageRowsPerTask {
			entries = append(entries, e)
			continue
		}
		// Upgrades can recover more distinct actors than today's write cap.
		// Only the preview is bounded. Keep aggregating all current rows.
		overflow = append(overflow, e)
		if len(overflow) == coveragePreviewBatch {
			classes = preview.consumeOverflow(ctx, taskID, overflow, classes)
			clear(overflow)
			overflow = overflow[:0]
		}
	}
	if err := rows.Err(); err != nil {
		return nil, err
	}
	if len(overflow) > 0 {
		classes = preview.consumeOverflow(ctx, taskID, overflow, classes)
	}
	byClass := map[string]int{}
	frows, err := q.QueryContext(ctx, `SELECT lower(btrim(vulnclass)), COUNT(*) FROM findings WHERE task_id=$1 AND btrim(vulnclass)<>'' GROUP BY 1`, taskID)
	if err != nil {
		return nil, err
	}
	defer frows.Close()
	for frows.Next() {
		var c string
		var n int
		if err := frows.Scan(&c, &n); err != nil {
			return nil, err
		}
		byClass[c] = n
	}
	if err := frows.Err(); err != nil {
		return nil, err
	}
	var status string
	var paused, budget, pastDeadline bool
	// end_reason is per run (cleared when a revive moves the task back to running),
	// so a budget wrap-up of an earlier run never marks a later one.
	if err := q.QueryRowContext(ctx, `SELECT t.status, COALESCE(t.paused,false), t.end_reason=$2,
  COALESCE(t.deadline_at IS NOT NULL AND t.completed_at IS NOT NULL AND t.completed_at >= t.deadline_at, false)
FROM tasks t WHERE t.id=$1`, taskID, EndReasonBudget).Scan(&status, &paused, &budget, &pastDeadline); err != nil {
		return nil, err
	}
	l := BuildCoverageLedger(entries, classes, CoverageCompletenessFor(status, paused, budget, pastDeadline))
	l.FindingsByClass = byClass
	return l, nil
}

func (s *AssetStore) scanStrings(out *[]string, q string, args ...any) error {
	return scanCoverageStrings(context.Background(), s.db, out, q, args...)
}

func scanCoverageStrings(ctx context.Context, reader coverageReader, out *[]string, q string, args ...any) error {
	rows, err := reader.QueryContext(ctx, q, args...)
	if err != nil {
		return err
	}
	defer rows.Close()
	for rows.Next() {
		var v string
		if err := rows.Scan(&v); err != nil {
			return err
		}
		*out = append(*out, v)
	}
	return rows.Err()
}

// BuildCoverageLedger derives the gaps from the entries and the mandatory classes.
// Gap sources: (a) needs_follow_up entries; (b) a mandatory class with no entry at
// all (unrecorded_risk_class, also listed as unexamined); (c) an entry missing its
// required evidence (no_issue_found) or reason (ruled_out, not_applicable). Nothing
// here reads findings: an absent finding never closes a class.
func BuildCoverageLedger(entries []CoverageEntry, mandatory []string, c CoverageCompleteness) *CoverageLedger {
	l := &CoverageLedger{Entries: entries, Gaps: []CoverageGap{}, Unexamined: []string{}, FindingsByClass: map[string]int{}, Completeness: &c}
	if l.Entries == nil {
		l.Entries = []CoverageEntry{}
	}
	seen := map[string]bool{}
	for _, e := range entries {
		seen[normRiskArea(e.RiskArea)] = true
		for _, c := range CanonicalCoverageRiskAreas(e.RiskArea) {
			seen[c] = true
		}
		switch {
		case e.Outcome == OutcomeNeedsFollowUp:
			l.Gaps = append(l.Gaps, CoverageGap{Kind: GapNeedsFollowUp, Surface: e.Surface, RiskArea: e.RiskArea, Vector: e.Vector, Actor: e.Actor})
		case e.Outcome == OutcomeNoIssueFound && strings.TrimSpace(e.Evidence) == "":
			l.Gaps = append(l.Gaps, CoverageGap{Kind: GapMissingEvidence, Surface: e.Surface, RiskArea: e.RiskArea, Vector: e.Vector, Actor: e.Actor})
		case (e.Outcome == OutcomeRuledOut || e.Outcome == OutcomeNotApplicable) && strings.TrimSpace(e.Reason) == "":
			l.Gaps = append(l.Gaps, CoverageGap{Kind: GapMissingReason, Surface: e.Surface, RiskArea: e.RiskArea, Vector: e.Vector, Actor: e.Actor})
		}
	}
	classes := map[string]bool{}
	for _, m := range mandatory {
		if m = normRiskArea(m); m != "" && !mandatoryRiskAreaSeen(seen, m) && !classes[m] {
			classes[m] = true
			l.Unexamined = append(l.Unexamined, m)
		}
	}
	sort.Strings(l.Unexamined)
	unrecorded := make([]CoverageGap, 0, len(l.Unexamined))
	for _, m := range l.Unexamined {
		unrecorded = append(unrecorded, CoverageGap{Kind: GapUnrecordedRiskClass, RiskArea: m})
	}
	l.Gaps = append(unrecorded, l.Gaps...) // the central invariant first
	return l
}

// CoverageCompletenessFor maps a task's end state to completeness. Only a task that
// reached done on its own is complete; timeout, budget wrap-up (even when the final
// round met the goals), pause, abort (failed) and a still-running task are not.
func CoverageCompletenessFor(status string, paused, budget, pastDeadline bool) CoverageCompleteness {
	state := "complete"
	switch {
	case budget:
		state = "budget"
	case status == "timeout" || (status == "done" && pastDeadline):
		state = "timeout"
	case status == "failed":
		state = "aborted"
	case paused || status == "paused":
		state = "paused"
	case status != "done":
		state = "in_progress"
	}
	if state == "complete" {
		return CoverageCompleteness{true, state, "Run ended normally. Open gaps and unexamined classes remain untested."}
	}
	return CoverageCompleteness{false, state, "Incomplete scan (" + state + "): the absence of a finding does not mean the destination is clean; unexamined classes and open gaps were not covered."}
}
