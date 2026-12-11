package report

import (
	"encoding/json"
	"fmt"
	"strings"
	"time"

	"github.com/telagod/safeguard/db"
)

type sarifLog struct {
	Schema  string     `json:"$schema"`
	Version string     `json:"version"`
	Runs    []sarifRun `json:"runs"`
}

type sarifRun struct {
	Tool    sarifTool     `json:"tool"`
	Results []sarifResult `json:"results"`
}

type sarifTool struct {
	Driver sarifDriver `json:"driver"`
}

type sarifDriver struct {
	Name    string      `json:"name"`
	Version string      `json:"version"`
	Rules   []sarifRule `json:"rules"`
}

type sarifRule struct {
	ID               string           `json:"id"`
	Name             string           `json:"name"`
	ShortDescription sarifMessage     `json:"shortDescription"`
	Properties       map[string]any   `json:"properties,omitempty"`
}

type sarifMessage struct {
	Text string `json:"text"`
}

type sarifLocation struct {
	PhysicalLocation sarifPhysicalLocation `json:"physicalLocation"`
}

type sarifPhysicalLocation struct {
	ArtifactLocation sarifArtifactLocation `json:"artifactLocation"`
}

type sarifArtifactLocation struct {
	URI string `json:"uri"`
}

type sarifResult struct {
	RuleID     string          `json:"ruleId"`
	Level      string          `json:"level"`
	Message    sarifMessage    `json:"message"`
	Locations  []sarifLocation `json:"locations,omitempty"`
	Properties map[string]any  `json:"properties,omitempty"`
}

func sarifLevel(severity string) string {
	switch strings.ToLower(strings.TrimSpace(severity)) {
	case "critical", "high":
		return "error"
	case "medium":
		return "warning"
	default:
		return "note"
	}
}

func sarifRuleID(vulnClass string) string {
	v := strings.ToLower(strings.TrimSpace(vulnClass))
	if v == "" {
		return "safeguard/finding"
	}
	v = strings.ReplaceAll(v, " ", "-")
	return "safeguard/" + v
}

// FindingsSARIF serializes findings into an OASIS SARIF 2.1.0 document, carrying
// V2 funnel verdict, value tier, POE level, and bound traffic snapshot IDs.
func FindingsSARIF(fs []*db.DBFinding, version string, generatedAt time.Time) ([]byte, error) {
	items := append([]*db.DBFinding(nil), fs...)
	sortFindingsForExport(items)

	if strings.TrimSpace(version) == "" {
		version = "dev"
	}
	ruleIdx := map[string]struct{}{}
	rules := make([]sarifRule, 0)
	results := make([]sarifResult, 0, len(items))

	for _, f := range items {
		rid := sarifRuleID(f.VulnClass)
		if _, ok := ruleIdx[rid]; !ok {
			ruleIdx[rid] = struct{}{}
			rules = append(rules, sarifRule{
				ID:               rid,
				Name:             nz(f.VulnClass, "Finding"),
				ShortDescription: sarifMessage{Text: findingTitle(f)},
			})
		}

		snapIDs := make([]string, 0, len(f.TrafficBindings))
		var locs []sarifLocation
		seenURI := map[string]struct{}{}
		for _, b := range f.TrafficBindings {
			if b.SnapshotID != "" {
				snapIDs = append(snapIDs, b.SnapshotID)
			}
			if u := strings.TrimSpace(b.Snapshot.URL); u != "" {
				if _, ok := seenURI[u]; !ok {
					seenURI[u] = struct{}{}
					locs = append(locs, sarifLocation{
						PhysicalLocation: sarifPhysicalLocation{
							ArtifactLocation: sarifArtifactLocation{URI: u},
						},
					})
				}
			}
		}

		msg := strings.TrimSpace(findingTitle(f))
		if s := strings.TrimSpace(f.Summary); s != "" && s != msg {
			msg = fmt.Sprintf("%s: %s", msg, s)
		}
		props := map[string]any{
			"finding_id":    f.ID,
			"severity":      nz(f.Severity, "info"),
			"status":        nz(f.Status, "pending"),
			"poe_level":     f.PoELevel,
			"funnel_stage":  f.FunnelStage,
			"funnel_verdict": nz(f.FunnelVerdict, "unverified"),
			"generated_at":  generatedAt.UTC().Format(time.RFC3339),
		}
		if f.ValueTier != "" {
			props["value_tier"] = f.ValueTier
		}
		if f.VerifierKey != "" {
			props["verifier_key"] = f.VerifierKey
		}
		if len(snapIDs) > 0 {
			props["evidence_snapshot_ids"] = snapIDs
		}

		results = append(results, sarifResult{
			RuleID:     rid,
			Level:      sarifLevel(f.Severity),
			Message:    sarifMessage{Text: msg},
			Locations:  locs,
			Properties: props,
		})
	}

	doc := sarifLog{
		Schema:  "https://json.schemastore.org/sarif-2.1.0.json",
		Version: "2.1.0",
		Runs: []sarifRun{{
			Tool: sarifTool{
				Driver: sarifDriver{
					Name:    "SAFEGUARD",
					Version: version,
					Rules:   rules,
				},
			},
			Results: results,
		}},
	}
	return json.MarshalIndent(doc, "", "  ")
}
