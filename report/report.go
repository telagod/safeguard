// Package report renders a deliverable Markdown report from the exploration
// graph, keeping triage separate from inclusion and evidence checks.
package report

import (
	"encoding/json"
	"fmt"
	"sort"
	"strings"
	"time"

	"github.com/telagod/safeguard/db"
)

// Input bundles what the report needs.
type Input struct {
	Title              string
	Goal               string
	Lang               string
	GeneratedAt        time.Time
	GoalsPendingReview int
	AssetCounts        map[string]int
	Findings           []*db.Node
	Coverage           *db.CoverageLedger // nil when the task's coverage feature is off

	// Quality carries the standalone findings-row data (poe level, verification
	// state, the two attestations, both evidence versions and the reporter-written
	// body) keyed by finding node id, from the report's single quality lookup. The
	// exploration node payload has none of it; without this map every finding would
	// render as an unqualified claim.
	//
	// Three states, deliberately distinct: an empty but non-nil map means the task
	// has no standalone rows (nothing was assessed); a nil map means the lookup
	// failed, which says nothing about the findings themselves; an entry means the
	// row exists. Collapsing failure into absence would turn a database error into a
	// statement about the finding.
	Quality map[int64]db.FindingQuality
}

// reportMaxGaps caps the coverage gap list of the report; the rest is counted.
const reportMaxGaps = 200

type findingView struct {
	VulnClass string
	Name      string
	Severity  string
	Summary   string
	PoC       string
	Status    string  // triage label mirrored onto the node ("" when never triaged)
	Q         Quality // proof-strength fields grafted from the standalone row
}

func parseFinding(n *db.Node) findingView {
	var p struct {
		VulnClass string `json:"vulnclass"`
		Name      string `json:"name"`
		Severity  string `json:"severity"`
		Summary   string `json:"summary"`
		Status    string `json:"status"`
		Evidence  struct {
			PoC string `json:"poc"`
		} `json:"evidence"`
	}
	_ = json.Unmarshal(n.Payload, &p)
	return findingView{VulnClass: p.VulnClass, Name: p.Name, Severity: p.Severity, Summary: p.Summary, PoC: p.Evidence.PoC, Status: p.Status}
}

var sevRank = map[string]int{"critical": 0, "high": 1, "medium": 2, "low": 3}

// severityRank orders a severity for the report and the exports: critical
// first, then high, medium and low. Anything else (empty, "info", a free-text
// label the model wrote) goes after low, as the findings list orders it in SQL.
func severityRank(s string) int {
	if r, ok := sevRank[strings.ToLower(strings.TrimSpace(s))]; ok {
		return r
	}
	return len(sevRank)
}

// Markdown renders the report.
func Markdown(in Input) string {
	d := dictFor(in.Lang)
	var b strings.Builder
	fmt.Fprintf(&b, d.AssessmentReportTitle, nz(in.Title, d.UnnamedTask))
	fmt.Fprintf(&b, d.TaskGoalLabel, nz(in.Goal, d.UnspecifiedGoal))
	fmt.Fprintf(&b, d.GeneratedAtLabel, in.GeneratedAt.Format("2006-01-02 15:04:05"))

	// A finding triaged as false positive, duplicate or ignored is not a
	// weakness of this task (the same rule as findings_total and goal
	// proof), so the deliverable neither counts nor lists it.
	fs := make([]findingView, 0, len(in.Findings))
	excluded, confirmed, pending := 0, 0, 0
	for _, n := range in.Findings {
		v := parseFinding(n)
		v.Q = qualityFromRows(n.ID, in.Quality)
		status := v.Status
		if row, ok := in.Quality[n.ID]; ok && strings.TrimSpace(row.Status) != "" {
			status = row.Status
		}
		if db.FindingStatusInvalidatesGoal(status) {
			excluded++
			continue
		}
		v.Status = strings.ToLower(strings.TrimSpace(status))
		// Keep this disposition split aligned with db.TaskOutcome.
		switch v.Status {
		case db.FindingConfirmed, db.FindingResolved, db.FindingFixed:
			confirmed++
		case db.FindingPending, db.FindingInProgress:
			pending++
		}
		fs = append(fs, v)
	}

	// summary
	b.WriteString(d.SummaryHeading)
	if in.GoalsPendingReview > 0 {
		fmt.Fprintf(&b, d.PendingGoalReviewLine, in.GoalsPendingReview)
	}
	fmt.Fprintf(&b, d.FindingCountsLine, len(fs), pending, len(fs)-confirmed-pending)
	fmt.Fprintf(&b, d.ConfirmedFindingsLine, confirmed)
	if excluded > 0 {
		fmt.Fprintf(&b, d.ExcludedTriageLine, excluded)
	}
	b.WriteString(d.AssetsLinePrefix)
	var types []string
	for t := range in.AssetCounts {
		types = append(types, t)
	}
	sort.Strings(types)
	for i, t := range types {
		if i > 0 {
			b.WriteString(", ")
		}
		fmt.Fprintf(&b, "%s %d", t, in.AssetCounts[t])
	}
	b.WriteString("\n\n")

	// findings
	b.WriteString(d.FindingsHeading)
	if len(fs) == 0 {
		b.WriteString(d.NoWeaknessesConfirmed)
	} else {
		sort.SliceStable(fs, func(i, j int) bool { return severityRank(fs[i].Severity) < severityRank(fs[j].Severity) })
		for i, f := range fs {
			fmt.Fprintf(&b, "### %d. [%s] %s\n\n", i+1, strings.ToUpper(nz(f.Severity, "info")), nz(f.Name, nz(f.VulnClass, d.Uncategorized)))
			fmt.Fprintf(&b, "%s\n\n", nz(f.Summary, ""))
			if f.Status != "" {
				fmt.Fprintf(&b, d.StatusLabel, oneLine(f.Status))
			}
			b.WriteString(qualityBulletsLang(f.Q, true, d)) // honest proof strength, including its gaps
			if f.PoC != "" {
				fmt.Fprintf(&b, "%s\n\n%s\n", d.PoCEvidenceLabel, fencedBlock(f.PoC))
			}
			b.WriteString(qualityNarrativeLang(f.Q, d)) // why it holds / what failed, only when written
			// The same warning, from the same helper, that the findings export prints: a
			// report written against older evidence is stale on both surfaces or on neither.
			b.WriteString(staleReportNoticeLang(f.Q.ReportStale(), d))
			b.WriteString(detailedReportLang(f.Q.Report, d.DetailedReportLabel, d))
		}
	}

	if c := in.Coverage; c != nil {
		b.WriteString(d.CoverageGapsHeading)
		if c.Completeness != nil {
			fmt.Fprintf(&b, d.CompletenessLine, c.Completeness.State, c.Completeness.Caveat)
		}
		if a := c.Assessment; a != nil {
			basis := a.Assets
			registered := basis.ApprovedLocal + basis.ApprovedSourceOnly + basis.UnapprovedOnly + basis.FactOnly
			fmt.Fprintf(&b, d.CoverageBasisLine, registered, basis.ApprovedLocal, basis.ApprovedSourceOnly, basis.UnapprovedOnly, basis.FactOnly, basis.LocalFactsInApproved, basis.WithoutCell, basis.DirectSources, basis.UnavailableSources)
			if basis.MissingExploration {
				b.WriteString(d.MissingExplorationLine)
			}
			fmt.Fprintf(&b, d.CoverageSourceLine, a.Ledger.TaskLinked, a.Ledger.Missing, a.Ledger.Unavailable, a.Ledger.TextOnly, a.Ledger.None)
			fmt.Fprintf(&b, d.CoverageCellLine, a.Cells.LinkedResults, a.Cells.UnmatchedResults, a.Cells.MissingAssets)
		}
		if s := c.Disposition; s != nil {
			fmt.Fprintf(&b, d.FrontierDispositionLine, s.Total, s.Waived, s.OutOfScope, s.ReportedClean, s.OpenStatic, s.OpenDevice)
			if s.Total >= db.MaxFrontierCellsPerTask {
				b.WriteString(d.FrontierLimitLine)
			}
		}
		fmt.Fprintf(&b, d.LedgerEntriesLine, len(c.Entries)+c.EntriesOmitted, len(c.Gaps)+c.GapsOmitted)
		if c.EntriesOmitted > 0 || c.GapsOmitted > 0 {
			fmt.Fprintf(&b, d.CoveragePreviewLine, c.EntriesOmitted, c.GapsOmitted)
		}
		for i, g := range c.Gaps {
			if i == reportMaxGaps {
				fmt.Fprintf(&b, d.MoreGapsLine, len(c.Gaps)-reportMaxGaps)
				break
			}
			fmt.Fprintf(&b, "- %s\n", g)
		}
		b.WriteString("\n")
	}

	return b.String()
}

func nz(s, d string) string {
	if strings.TrimSpace(s) == "" {
		return d
	}
	return s
}
