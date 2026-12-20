package db

import (
	"context"
	"database/sql"
	"regexp"
	"strings"
)

// CoverageAssessment is computed for operator views only. It is never fed back
// to planning or used to certify a result. Counts do not infer unregistered assets.
type CoverageAssessment struct {
	Assets CoverageAssetBasis   `json:"assets"`
	Ledger CoverageSourceCounts `json:"ledger"`
	Cells  CoverageCellBasis    `json:"cells"`
}

type CoverageAssetBasis struct {
	ApprovedLocal        int  `json:"approved_local"`
	ApprovedSourceOnly   int  `json:"approved_source_only"`
	UnapprovedOnly       int  `json:"unapproved_only"`
	FactOnly             int  `json:"fact_only"`
	LocalFactsInApproved int  `json:"local_facts_in_approved"`
	WithoutCell          int  `json:"without_cell"`
	DirectSources        int  `json:"direct_sources"`
	UnavailableSources   int  `json:"unavailable_sources"`
	MissingExploration   bool `json:"missing_exploration"`
}

type CoverageCellBasis struct {
	UnmatchedResults int `json:"unmatched_results"`
	MissingAssets    int `json:"missing_assets"`
	LinkedResults    int `json:"linked_results"`
}

type CoverageSourceCounts struct {
	TaskLinked  int `json:"task_linked"`
	Missing     int `json:"missing"`
	Unavailable int `json:"unavailable"`
	TextOnly    int `json:"text_only"`
	None        int `json:"none"`
}

type coverageReader interface {
	QueryContext(context.Context, string, ...any) (*sql.Rows, error)
	QueryRowContext(context.Context, string, ...any) *sql.Row
}

// CoverageCitations checks existing task ownership in bulk. A present false
// value denotes unattributed data. An absent key includes foreign references.
type CoverageCitations func(context.Context, int64, []string) (map[string]bool, error)

// CoverageSnapshot takes a single read-only snapshot of scope, source links,
// current ledger, run status and frontier. The capture index is independent
// of PostgreSQL. Oversized legacy ledgers are checked in batches, without
// acquiring a second PostgreSQL connection or reading any capture bodies.
func (s *AssetStore) CoverageSnapshot(ctx context.Context, taskID int64, topN int, check CoverageCitations) (*Coverage, error) {
	tx, err := s.db.BeginTx(ctx, &sql.TxOptions{ReadOnly: true, Isolation: sql.LevelRepeatableRead})
	if err != nil {
		return nil, err
	}
	defer tx.Rollback()
	mode, profile, classes, err := readCoverageConfig(ctx, tx, taskID)
	if err != nil {
		return nil, err
	}
	cells, err := readFrontierCells(ctx, tx, taskID, true)
	if err != nil {
		return nil, err
	}
	preview := newCoveragePreview(cells, check)
	ledger, err := readCoverageLedger(ctx, tx, taskID, preview)
	if err != nil {
		return nil, err
	}
	ledger.Assessment = &preview.assessment
	cov := &Coverage{Enabled: true, ByType: []CoverageByType{}, CoverageLedger: ledger}
	if err = readAssetBasis(ctx, tx, taskID, cov); err != nil {
		return nil, err
	}
	if err = tx.Commit(); err != nil {
		return nil, err
	}
	frontier := BuildFrontierSummary(mode, profile, classes, cells, topN)
	if mode == TaskModeCoverage {
		cov.Frontier = frontier
	}
	counts := frontier.CountsByState
	ledger.applyDisposition(FrontierDisposition{
		Total: len(cells), Waived: counts[FrontierStateWaived], OutOfScope: counts[FrontierStateOutOfScope],
		ReportedClean: counts[FrontierStateReportedClean], OpenStatic: frontier.StaticOpenCount, OpenDevice: frontier.DeviceOpenCount,
	})
	preview.finish(ctx, taskID, ledger)
	if err = ctx.Err(); err != nil {
		return nil, err
	}
	return cov, nil
}

// The four disjoint groups use the strongest available attribution of each
// registered asset. "tested" retains its historical meaning (any fact link).
// The narrower local numerator excludes origin and dismissed facts.
func readAssetBasis(ctx context.Context, tx *sql.Tx, taskID int64, cov *Coverage) error {
	b := &cov.Assessment.Assets
	if err := tx.QueryRowContext(ctx, `WITH `+directTaskContextCTE+`
 SELECT (SELECT count(*) FROM task_scope ts JOIN context_tasks ctx ON ctx.task_id=ts.task_id),
        NOT EXISTS (SELECT 1 FROM tasks t JOIN explorations e ON e.id=t.exploration_id WHERE t.id=$1),
        count(*),count(*) FILTER (WHERE t.deleted_at IS NOT NULL OR t.archived_at IS NOT NULL OR e.id IS NULL)
 FROM task_relations r LEFT JOIN tasks t ON t.id=r.source_task_id
 LEFT JOIN explorations e ON e.id=t.exploration_id
 WHERE r.task_id=$1`, taskID).Scan(&cov.ScopeRows, &b.MissingExploration, &b.DirectSources, &b.UnavailableSources); err != nil {
		return err
	}
	rows, err := tx.QueryContext(ctx, `WITH `+contextCompanyCTE+`,
 membership AS (
   SELECT a.id,a.type,1 AS scoped,
          CASE WHEN NOT ts.approved_by_operator THEN 0 WHEN ts.task_id=$1 THEN 2 ELSE 1 END AS approval,
          0 AS fact
   `+coverageScopeJoin+`
   WHERE `+declaredScopeFilter+` AND `+contextCompanyFilter+`
   UNION ALL
   -- The registered asset list also matches an IP literal stored only
   -- in the host field. Keep this extension local to the audit snapshot.
   -- The grouping below counts assets matching both fields just once.
   SELECT a.id,a.type,1,
          CASE WHEN NOT ts.approved_by_operator THEN 0 WHEN ts.task_id=$1 THEN 2 ELSE 1 END,
          0
   FROM context_tasks ctx JOIN task_scope ts ON ts.task_id=ctx.task_id
   -- Skip ordinary DNS names before attempting an inet conversion.
   JOIN assets a ON a.domain IS DISTINCT FROM a.ip
                 AND a.domain ~ '^[[:xdigit:]:./[:space:]]+$'
                 AND ts.net >>= try_inet(a.domain)
   WHERE ts.kind IN ('ip','cidr') AND `+declaredScopeFilter+` AND `+contextCompanyFilter+`
   UNION ALL
   SELECT a.id,a.type,0,0,
          CASE WHEN ctx.task_id<>$1 THEN 1 WHEN n.state='confirmed' THEN 3 ELSE 2 END
   FROM context_tasks ctx
   JOIN exploration_nodes n ON n.exploration_id=ctx.exploration_id AND n.kind='fact'
   JOIN exploration_anchors ea ON ea.node_id=n.id
   JOIN assets a ON a.id=ea.asset_id
   WHERE `+contextCompanyFilter+`
 ), registered AS (
   SELECT id,type,max(scoped) AS scoped,max(approval) AS approval,max(fact) AS fact
   FROM membership GROUP BY id,type
 ), tracked AS (
   SELECT DISTINCT asset_id FROM coverage_frontier WHERE task_id=$1 AND asset_id IS NOT NULL
 )
 SELECT r.type,count(*),count(*) FILTER (WHERE fact>0),count(*) FILTER (WHERE fact>1),
        count(*) FILTER (WHERE approval=2), count(*) FILTER (WHERE approval=1),
        count(*) FILTER (WHERE scoped=1 AND approval=0),count(*) FILTER (WHERE scoped=0),
        count(*) FILTER (WHERE approval=2 AND fact=3),
        count(*) FILTER (WHERE approval=2 AND t.asset_id IS NULL)
 FROM registered r LEFT JOIN tracked t ON t.asset_id=r.id
 GROUP BY r.type ORDER BY r.type`, taskID)
	if err != nil {
		return err
	}
	defer rows.Close()
	for rows.Next() {
		var ty CoverageByType
		var local, approved, source, unapproved, factOnly, active, untracked int
		if err = rows.Scan(&ty.Type, &ty.Total, &ty.Tested, &local, &approved, &source, &unapproved, &factOnly, &active, &untracked); err != nil {
			return err
		}
		cov.ByType = append(cov.ByType, ty)
		cov.Denominator += ty.Total
		cov.Tested += ty.Tested
		cov.LocalFactAssets += local
		cov.InheritedFactAssets += ty.Tested - local
		b.ApprovedLocal += approved
		b.ApprovedSourceOnly += source
		b.UnapprovedOnly += unapproved
		b.FactOnly += factOnly
		b.LocalFactsInApproved += active
		b.WithoutCell += untracked
	}
	if err = rows.Err(); err != nil {
		return err
	}
	if cov.Denominator > 0 {
		pct := float64(cov.Tested) / float64(cov.Denominator)
		cov.Pct = &pct
	}
	return nil
}

// Same ID shape as historical record_coverage, including evidence generated
// from compact summaries. A textual occurrence only counts as a citation.
var coverageCitationPattern = regexp.MustCompile(`\b[0-9]{10}-[0-9]{4}\b`)

const coveragePreviewBatch = 256

// Retain only a bounded window per gap type. The final merge preserves the
// original order: disposition, mandatory classes, row gaps, citation gaps.
type coverageGapPreview struct {
	rows  []CoverageGap
	total int
}

func (g *coverageGapPreview) add(rows ...CoverageGap) {
	g.total += len(rows)
	g.rows = append(g.rows, rows[:min(len(rows), MaxCoverageRowsPerTask-len(g.rows))]...)
}

func (g *coverageGapPreview) merge(extra coverageGapPreview) {
	g.add(extra.rows...)
	g.total += extra.total - len(extra.rows)
}

type coveragePreview struct {
	check                   CoverageCitations
	assessment              CoverageAssessment
	results                 map[FrontierKey]FrontierCell
	entriesOmitted          int
	extraGaps, extraSources coverageGapPreview
}

func newCoveragePreview(cells []FrontierCell, check CoverageCitations) *coveragePreview {
	p := &coveragePreview{check: check, results: make(map[FrontierKey]FrontierCell)}
	for _, c := range cells {
		if c.missingAsset {
			p.assessment.Cells.MissingAssets++
		}
		switch c.State {
		case FrontierStateVerifiedClean, FrontierStateReportedClean, FrontierStateVulnerable, FrontierStateOutOfScope:
			p.results[FrontierKey{Surface: c.Surface, RiskArea: c.RiskArea, Vector: c.Vector, Actor: c.Actor}] = c
		}
	}
	return p
}

// Every overflow batch reduces the outstanding mandatory classes. Discard
// its provisional class gaps. Only the final pass can declare those missing.
func (p *coveragePreview) consumeOverflow(ctx context.Context, taskID int64, entries []CoverageEntry, mandatory []string) []string {
	l := BuildCoverageLedger(entries, mandatory, CoverageCompleteness{})
	p.entriesOmitted += len(entries)
	p.extraGaps.add(l.Gaps[len(l.Unexamined):]...)
	p.assessSources(ctx, taskID, entries, &p.extraSources)
	return l.Unexamined
}

func (p *coveragePreview) finish(ctx context.Context, taskID int64, l *CoverageLedger) {
	var gaps coverageGapPreview
	gaps.add(l.Gaps...)
	gaps.merge(p.extraGaps)
	p.assessSources(ctx, taskID, l.Entries, &gaps)
	gaps.merge(p.extraSources)
	l.Gaps = gaps.rows
	if l.Gaps == nil {
		l.Gaps = []CoverageGap{}
	}
	l.EntriesOmitted = p.entriesOmitted
	l.GapsOmitted = gaps.total - len(l.Gaps)
	if l.EntriesOmitted > 0 || l.GapsOmitted > 0 {
		l.OmissionReason = "preview_limit"
	}
	p.assessment.Cells.UnmatchedResults = len(p.results)
}

func (p *coveragePreview) assessSources(ctx context.Context, taskID int64, entries []CoverageEntry, gaps *coverageGapPreview) {
	citations := make([][]string, len(entries))
	var ids []string
	seen := make(map[string]bool)
	for i := range entries {
		e := &entries[i]
		citations[i] = coverageCitationPattern.FindAllString(e.Evidence, -1)
		for _, id := range citations[i] {
			if !seen[id] {
				ids = append(ids, id)
				seen[id] = true
			}
		}
	}
	var owners map[string]bool
	if len(ids) > 0 && p.check != nil {
		var err error
		owners, err = p.check(ctx, taskID, ids)
		if err != nil {
			owners = nil
		}
	}
	for i, refs := range citations {
		e := &entries[i]
		e.SourceStatus = p.assessment.Ledger.classify(e, refs, owners)
		if e.SourceStatus == "missing" || e.SourceStatus == "unavailable" {
			gaps.add(CoverageGap{Surface: e.Surface, RiskArea: e.RiskArea, Vector: e.Vector, Actor: e.Actor, Kind: "source_" + e.SourceStatus})
		}
		key := FrontierKey{Surface: e.Surface, RiskArea: e.RiskArea, Vector: e.Vector, Actor: e.Actor}
		c, ok := p.results[key]
		// A generic cell promoted by a different actor cannot be attributed by
		// guessing. Only an exact current row with matching evidence qualifies.
		if !ok || FrontierStateForOutcome(*e) != c.State || c.Evidence != e.Evidence || c.IntentID != e.IntentID {
			continue
		}
		delete(p.results, key)
		if !c.missingAsset && c.State != FrontierStateOutOfScope && e.SourceStatus == "task_linked" {
			p.assessment.Cells.LinkedResults++
		}
	}
}

func (b *CoverageSourceCounts) classify(e *CoverageEntry, refs []string, owners map[string]bool) string {
	missing, unavailable := e.missingIntent, false
	for _, id := range refs {
		if owners == nil {
			unavailable = true
			break
		}
		owned, ok := owners[id]
		if !ok {
			missing = true
			break
		}
		if !owned {
			unavailable = true
		}
	}
	switch {
	case missing:
		b.Missing++
		return "missing"
	case unavailable:
		b.Unavailable++
		return "unavailable"
	case len(refs) > 0:
		b.TaskLinked++
		return "task_linked"
	case strings.TrimSpace(e.Evidence) != "":
		b.TextOnly++
		return "text_only"
	default:
		b.None++
		return "none"
	}
}
