package report

import (
	"encoding/json"
	"strings"
	"testing"
	"time"

	"github.com/telagod/safeguard/db"
)

func TestFindingsSARIFExport(t *testing.T) {
	fs := []*db.DBFinding{
		{
			ID:            101,
			VulnClass:     "ai-key-exposure",
			Name:          "Live OpenAI Project Key",
			Severity:      "critical",
			Summary:       "Production OpenAI key leaked in bundle.js",
			Status:        "confirmed",
			PoELevel:      3,
			FunnelStage:   3,
			FunnelVerdict: "confirmed",
			ValueTier:     "P0",
			VerifierKey:   "openai_key",
			CreatedAt:     time.Date(2026, 12, 11, 10, 0, 0, 0, time.UTC),
			TrafficBindings: []db.FindingTrafficBinding{
				{
					SnapshotID: "snap-abc-123",
					Snapshot:   db.TrafficEvidenceSnapshot{URL: "https://api.openai.com/v1/models", Method: "GET", Status: 200},
				},
			},
		},
		{
			ID:            102,
			VulnClass:     "xss",
			Name:          "Reflected XSS",
			Severity:      "medium",
			Summary:       "Reflected parameter q",
			Status:        "pending",
			FunnelVerdict: "inconclusive",
			CreatedAt:     time.Date(2026, 12, 11, 9, 0, 0, 0, time.UTC),
		},
	}

	raw, err := FindingsSARIF(fs, "2.5.0", time.Date(2026, 12, 11, 12, 0, 0, 0, time.UTC))
	if err != nil {
		t.Fatalf("FindingsSARIF: %v", err)
	}
	var parsed map[string]any
	if err := json.Unmarshal(raw, &parsed); err != nil {
		t.Fatalf("invalid SARIF JSON: %v", err)
	}
	if parsed["version"] != "2.1.0" {
		t.Fatalf("unexpected SARIF version: %v", parsed["version"])
	}
	text := string(raw)
	for _, want := range []string{
		`"ruleId": "safeguard/ai-key-exposure"`,
		`"level": "error"`,
		`"level": "warning"`,
		`"value_tier": "P0"`,
		`"snap-abc-123"`,
		`https://api.openai.com/v1/models`,
	} {
		if !strings.Contains(text, want) {
			t.Fatalf("SARIF missing %s:\n%s", want, text)
		}
	}
}
