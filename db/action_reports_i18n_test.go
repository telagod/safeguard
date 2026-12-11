package db

import (
	"strings"
	"testing"

	"github.com/telagod/safeguard/lang"
)

func TestActionReportAndBriefingI18n(t *testing.T) {
	t.Cleanup(lang.Reset)

	f := &DBFinding{
		ID:            42,
		VulnClass:     "api-key-leak",
		Name:          "Exposed OpenAI Key",
		Severity:      "high",
		Status:        FindingConfirmed,
		FunnelVerdict: "confirmed",
		ValueTier:     "P0",
		Summary:       "Found sk-proj-secret1234567890abcdef in JS bundle",
		Evidence:      "https://api.example.test/app.js -> sk-proj-secret1234567890abcdef",
		PoELevel:      3,
	}

	enRep := BuildActionReportFromFindingLang(f, nil, nil, "blue_team", lang.EN)
	if !strings.Contains(enRep.BodyMD, "## Reproduction & POE") || !strings.Contains(enRep.ImpactMD, "SOC/Blue-Team triage priority") {
		t.Fatalf("unexpected EN action report:\n%s", enRep.BodyMD)
	}

	zhRep := BuildActionReportFromFindingLang(f, nil, nil, "blue_team", lang.ZhCN)
	if !strings.Contains(zhRep.BodyMD, "## 复现步骤与 POE 证据") || !strings.Contains(zhRep.ImpactMD, "SOC/蓝队分诊优先级") {
		t.Fatalf("unexpected zh-CN action report:\n%s", zhRep.BodyMD)
	}

	jaRep := BuildActionReportFromFindingLang(f, nil, nil, "executive", lang.JA)
	if !strings.Contains(jaRep.BodyMD, "## 再現手順と POE") || !strings.Contains(jaRep.BodyMD, "## 対策") {
		t.Fatalf("unexpected JA action report:\n%s", jaRep.BodyMD)
	}

	in := &BriefingInputs{
		ScopeKey:     "global",
		DefaultTitle: actionReportDictFor(lang.EN).GlobalBriefingTitle,
		RiskLevel:    "high",
		Findings:     []*DBFinding{f},
		Runs:         map[int64]*VerificationRun{},
		Bindings:     map[int64][]FindingTrafficBinding{},
	}
	briefEN := BuildDeterministicLivingBriefingLang(in, "bug_bounty", lang.EN)
	if !strings.Contains(briefEN.BodyMD, "## Usable Loot (Plaintext)") || !strings.Contains(briefEN.BodyMD, "## What Is It") {
		t.Fatalf("unexpected EN briefing markdown:\n%s", briefEN.BodyMD)
	}
	if len(briefEN.LootItems) != 1 || briefEN.LootItems[0].SecretPlain != "sk-proj-secret1234567890abcdef" {
		t.Fatalf("expected plaintext secret preserved in EN briefing, got: %+v", briefEN.LootItems)
	}

	inZH := &BriefingInputs{
		ScopeKey:     "global",
		DefaultTitle: actionReportDictFor(lang.ZhCN).GlobalBriefingTitle,
		RiskLevel:    "high",
		Findings:     []*DBFinding{f},
		Runs:         map[int64]*VerificationRun{},
		Bindings:     map[int64][]FindingTrafficBinding{},
	}
	briefZH := BuildDeterministicLivingBriefingLang(inZH, "bug_bounty", lang.ZhCN)
	if !strings.Contains(briefZH.BodyMD, "## 可用战利品（明文直出）") || !strings.Contains(briefZH.BodyMD, "## 这是什么") {
		t.Fatalf("unexpected zh-CN briefing markdown:\n%s", briefZH.BodyMD)
	}

	// Verify runtime lang.CurrentReport() fallback when langCode is empty.
	lang.Set(lang.FR, lang.Follow)
	briefFR := BuildDeterministicLivingBriefing(in, "executive")
	if !strings.Contains(briefFR.BodyMD, "## Butin exploitable (en clair)") || !strings.Contains(briefFR.BodyMD, "## Ce que c'est") {
		t.Fatalf("expected runtime fallback to FR briefing, got:\n%s", briefFR.BodyMD)
	}
}

func TestExtractDeterministicLootFiltersDeadAndLocalizesProof(t *testing.T) {
	t.Cleanup(lang.Reset)

	liveFinding := &DBFinding{
		ID:                 101,
		VulnClass:          "api-key-leak",
		Name:               "Exposed Gemini Key",
		Severity:           "low",
		Status:             FindingConfirmed,
		FunnelVerdict:      "confirmed",
		VerificationStatus: "verified",
		ValueTier:          "P1",
		Summary:            "Live free-tier Gemini key https://generativelanguage.googleapis.com/v1beta/models",
		Evidence:           "AIzaSyTestLiveKey1234567890abcdefghijk",
		VerificationNote:   "Live Google Gemini API key confirmed",
		PoELevel:           3,
	}
	noTrafficFinding := &DBFinding{
		ID:               102,
		VulnClass:        "credential-leak",
		Name:             "Exposed Admin Key",
		Severity:         "high",
		Status:           FindingPending,
		FunnelVerdict:    "unverified",
		VerificationNote: "no proof traffic bound",
		Summary:          "Leaked token in app bundle",
		Evidence:         "sk-proj-notraffic1234567890abcdef",
	}
	deadTitleFinding := &DBFinding{
		ID:            103,
		VulnClass:     "api-key-leak",
		Name:          "PyPI channel: four dead legacy Google AIza keys",
		Severity:      "low",
		Status:        FindingPending,
		FunnelVerdict: "unverified",
		PoELevel:      2,
		Summary:       "All keys tested dead in probe",
		Evidence:      "AIzaSyDeadKey1234567890abcdefghijklmno",
	}
	negativeRegister := &DBFinding{
		ID:            104,
		VulnClass:     "audit-note",
		Name:          "Fact-only verdict register: registry channels closed credential-negative",
		Severity:      "medium",
		Status:        FindingPending,
		FunnelVerdict: "unverified",
		PoELevel:      1,
		Summary:       "Closed negative",
	}
	autoBlocked := &DBFinding{
		ID:            105,
		VulnClass:     "api-key-leak",
		Name:          "PyPI insta-bot leaks a Google AI Studio key auto-blocked as leaked",
		Severity:      "low",
		Status:        FindingPending,
		FunnelVerdict: "unverified",
		PoELevel:      2,
		Evidence:      "AIzaSyBlockedKey1234567890abcdefghij",
	}
	revokedRunFinding := &DBFinding{
		ID:            106,
		VulnClass:     "api-key-leak",
		Name:          "Old OpenAI Key",
		Severity:      "high",
		Status:        FindingPending,
		FunnelVerdict: "inconclusive",
	}

	runs := map[int64]*VerificationRun{
		106: {
			FindingID: &revokedRunFinding.ID,
			Liveness:  "revoked",
			Reason:    "401 invalid_api_key",
		},
	}

	loot := ExtractDeterministicLootLang(
		[]*DBFinding{liveFinding, noTrafficFinding, deadTitleFinding, negativeRegister, autoBlocked, revokedRunFinding},
		runs,
		map[int64][]FindingTrafficBinding{},
		lang.ZhCN,
	)
	if len(loot) != 2 {
		t.Fatalf("expected exactly 2 usable loot items (liveFinding + noTrafficFinding), got %d: %+v", len(loot), loot)
	}
	if loot[0].VerifyProof != "已实测确认有效：Google Gemini API key" {
		t.Fatalf("expected localized live verify proof, got %q", loot[0].VerifyProof)
	}
	if loot[1].VerifyProof != "未绑定流量证据" {
		t.Fatalf("expected localized no-traffic proof, got %q", loot[1].VerifyProof)
	}

	rep := BuildDeterministicLivingBriefingLang(&BriefingInputs{
		ScopeKey:     "global",
		DefaultTitle: actionReportDictFor(lang.ZhCN).GlobalBriefingTitle,
		RiskLevel:    "high",
		Findings:     []*DBFinding{liveFinding, noTrafficFinding},
		Runs:         map[int64]*VerificationRun{},
		Bindings:     map[int64][]FindingTrafficBinding{},
	}, "bug_bounty", lang.ZhCN)
	if !strings.Contains(rep.BodyMD, "[已复测可用]") {
		t.Fatalf("expected localized verify status badge in zh-CN markdown:\n%s", rep.BodyMD)
	}
}
