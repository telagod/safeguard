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
