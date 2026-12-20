package report

import (
	"fmt"
	"strings"
	"testing"

	"github.com/telagod/safeguard/db"
)

func TestCoverageAssessmentPreviewReportsFullCounts(t *testing.T) {
	c := &db.CoverageLedger{
		Entries: make([]db.CoverageEntry, db.MaxCoverageRowsPerTask), Gaps: make([]db.CoverageGap, db.MaxCoverageRowsPerTask),
		EntriesOmitted: 41, GapsOmitted: 122, OmissionReason: "preview_limit",
	}
	for code := range reportDicts {
		d := dictFor(code)
		md := Markdown(Input{Lang: code, Title: "synthetic", Coverage: c})
		if d.CoveragePreviewLine == "" || !strings.Contains(md, fmt.Sprintf(d.LedgerEntriesLine, len(c.Entries)+41, len(c.Gaps)+122)) ||
			!strings.Contains(md, fmt.Sprintf(d.CoveragePreviewLine, 41, 122)) || strings.Contains(md, "%!") {
			t.Fatalf("missing or incomplete preview totals for %s", code)
		}
	}
}

func TestCoverageAssessmentLocalizationAndCounts(t *testing.T) {
	a := &db.CoverageAssessment{
		Assets: db.CoverageAssetBasis{ApprovedLocal: 11, ApprovedSourceOnly: 12, UnapprovedOnly: 13, FactOnly: 14, LocalFactsInApproved: 15, WithoutCell: 16, DirectSources: 17, UnavailableSources: 18, MissingExploration: true},
		Ledger: db.CoverageSourceCounts{TaskLinked: 21, Missing: 22, Unavailable: 23, TextOnly: 24, None: 25},
		Cells:  db.CoverageCellBasis{LinkedResults: 31, UnmatchedResults: 32, MissingAssets: 33},
	}
	for code := range reportDicts {
		d := dictFor(code)
		md := Markdown(Input{Lang: code, Title: "synthetic", Coverage: &db.CoverageLedger{Assessment: a}})
		for _, needle := range []string{d.MissingExplorationLine, " 50", " 11", " 12", " 13", " 14", " 15", " 16", " 17", " 18", " 21", " 22", " 23", " 24", " 25", " 31", " 32", " 33"} {
			if needle == "" || !strings.Contains(md, needle) || strings.Contains(md, "%!") {
				t.Fatalf("invalid coverage summary for %s", code)
			}
		}
	}
}
