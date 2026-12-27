package server

import (
	"archive/zip"
	"bytes"
	"context"
	"encoding/json"
	"io"
	"net/http"
	"net/http/httptest"
	"path/filepath"
	"strconv"
	"strings"
	"testing"

	"github.com/telagod/safeguard/egress"
	"github.com/telagod/safeguard/lang"
	"github.com/telagod/safeguard/traffic"
	"github.com/telagod/safeguard/verifier"
)

func TestOutputLanguageSettingsAndOverridesHTTP(t *testing.T) {
	skipWithoutDSN(t)
	prevNoise := egress.CurrentProfile()
	t.Cleanup(func() {
		egress.SetProfile(prevNoise)
		lang.Reset()
	})

	// Clear env first to verify unconfigured baseline.
	t.Setenv(envOutputLanguage, "")
	t.Setenv(envReportLanguage, "")

	m, err := NewManager(t.TempDir(), "")
	if err != nil {
		t.Fatal(err)
	}
	defer m.Close()

	clearSettings := func() {
		_, _ = m.pg.Exec(`DELETE FROM settings WHERE key IN ($1,$2,$3)`, settingOutputLanguage, settingReportLanguage, settingNoiseProfile)
	}
	clearSettings()
	defer clearSettings()

	// 1. Startup precedence: unset DB + unset env -> en / follow (unconfigured).
	out, rep, cfg := startupLanguages(m.pg)
	if out != lang.EN || rep != lang.Follow || cfg {
		t.Fatalf("empty startupLanguages = (%q, %q, %v), want (en, follow, false)", out, rep, cfg)
	}

	// Valid env overrides unset DB.
	t.Setenv(envOutputLanguage, "zh-CN")
	t.Setenv(envReportLanguage, "ja")
	mEnv, err := NewManager(t.TempDir(), "")
	if err != nil {
		t.Fatal(err)
	}
	mEnv.Close()
	if mEnv.OutputLanguage() != lang.ZhCN || mEnv.ReportLanguage() != lang.JA || mEnv.EffectiveReportLanguage() != lang.JA || !lang.Configured() {
		t.Fatalf("env startup mismatch: out=%q rep=%q eff=%q cfg=%v", mEnv.OutputLanguage(), mEnv.ReportLanguage(), mEnv.EffectiveReportLanguage(), lang.Configured())
	}

	// Valid DB overrides env; invalid DB falls back to env.
	if err := m.pg.SetSetting(settingOutputLanguage, "fr"); err != nil {
		t.Fatal(err)
	}
	if err := m.pg.SetSetting(settingReportLanguage, "follow"); err != nil {
		t.Fatal(err)
	}
	if gotOut, gotRep, gotCfg := startupLanguages(m.pg); gotOut != lang.FR || gotRep != lang.Follow || !gotCfg {
		t.Fatalf("DB override startupLanguages = (%q, %q, %v), want (fr, follow, true)", gotOut, gotRep, gotCfg)
	}
	if err := m.pg.SetSetting(settingOutputLanguage, "xx-INVALID"); err != nil {
		t.Fatal(err)
	}
	if gotOut, _, _ := startupLanguages(m.pg); gotOut != lang.ZhCN {
		t.Fatalf("invalid DB setting should fall back to env zh-CN, got %q", gotOut)
	}

	clearSettings()
	t.Setenv(envOutputLanguage, "")
	t.Setenv(envReportLanguage, "")
	applyStartupLanguages(m.pg)

	ctx, cancel := context.WithCancel(context.Background())
	s := New(ctx, m, t.TempDir(), t.TempDir(), t.TempDir())
	defer stopTestServer(t, s, cancel)
	m.traffic, err = traffic.Open(filepath.Join(m.dir, "traffic"), ":0")
	if err != nil {
		t.Fatal(err)
	}

	token, err := signJWT(s.jwtKey)
	if err != nil {
		t.Fatal(err)
	}
	do := func(method, path, body string) *httptest.ResponseRecorder {
		t.Helper()
		req := httptest.NewRequest(method, path, strings.NewReader(body))
		req.Header.Set("Authorization", "Bearer "+token)
		req.Header.Set("Content-Type", "application/json")
		rec := httptest.NewRecorder()
		s.Handler().ServeHTTP(rec, req)
		return rec
	}

	// 2. GET /api/settings exposes output_language, report_language, effective_report_language.
	wGet := do(http.MethodGet, "/api/settings", "")
	if wGet.Code != 200 {
		t.Fatalf("GET /api/settings = %d %s", wGet.Code, wGet.Body.String())
	}
	var got map[string]any
	_ = json.Unmarshal(wGet.Body.Bytes(), &got)
	if got["output_language"] != lang.EN || got["report_language"] != lang.Follow || got["effective_report_language"] != lang.EN {
		t.Fatalf("unexpected initial GET /api/settings language fields: %v", got)
	}

	// PUT valid process + follow report language.
	wPut1 := do(http.MethodPut, "/api/settings", `{"output_language":"zh-CN","report_language":"follow"}`)
	if wPut1.Code != 200 {
		t.Fatalf("PUT zh-CN/follow = %d %s", wPut1.Code, wPut1.Body.String())
	}
	_ = json.Unmarshal(wPut1.Body.Bytes(), &got)
	if got["output_language"] != lang.ZhCN || got["report_language"] != lang.Follow || got["effective_report_language"] != lang.ZhCN {
		t.Fatalf("PUT zh-CN/follow payload = %v", got)
	}
	if lang.CurrentProcess() != lang.ZhCN || lang.CurrentReport() != lang.ZhCN {
		t.Fatalf("runtime lang state mismatch: proc=%q rep=%q", lang.CurrentProcess(), lang.CurrentReport())
	}

	// PUT explicit report language override (ja).
	wPut2 := do(http.MethodPut, "/api/settings", `{"report_language":"ja"}`)
	if wPut2.Code != 200 {
		t.Fatalf("PUT report_language=ja = %d %s", wPut2.Code, wPut2.Body.String())
	}
	_ = json.Unmarshal(wPut2.Body.Bytes(), &got)
	if got["output_language"] != lang.ZhCN || got["report_language"] != lang.JA || got["effective_report_language"] != lang.JA {
		t.Fatalf("PUT report_language=ja payload = %v", got)
	}
	if lang.CurrentProcess() != lang.ZhCN || lang.CurrentReport() != lang.JA {
		t.Fatalf("runtime lang state mismatch after ja override: proc=%q rep=%q", lang.CurrentProcess(), lang.CurrentReport())
	}

	// Bad PUT payloads return 400 and leave prior state + noise_profile untouched.
	for _, bad := range []string{
		`{"output_language":""}`,
		`{"output_language":"follow"}`,
		`{"output_language":"de","noise_profile":"aggressive"}`,
		`{"report_language":""}`,
		`{"report_language":"de"}`,
		`{"output_language":123}`,
	} {
		if wBad := do(http.MethodPut, "/api/settings", bad); wBad.Code != 400 {
			t.Errorf("PUT %s = %d, want 400", bad, wBad.Code)
		}
	}
	if m.OutputLanguage() != lang.ZhCN || m.ReportLanguage() != lang.JA || egress.CurrentProfile().Name == "aggressive" {
		t.Fatalf("invalid PUT mutated state: out=%q rep=%q noise=%q", m.OutputLanguage(), m.ReportLanguage(), egress.CurrentProfile().Name)
	}

	// Null PUT preserves current values.
	if wNull := do(http.MethodPut, "/api/settings", `{"output_language":null,"report_language":null}`); wNull.Code != 200 {
		t.Fatalf("PUT null = %d %s", wNull.Code, wNull.Body.String())
	}

	// 3. Task + finding fixture to test reports, exports, action reports, and briefings.
	task, err := m.CreateTask("output language task", "verify report localization", nil, 0, 0)
	if err != nil {
		t.Fatal(err)
	}
	tid, _ := strconv.ParseInt(task.ID, 10, 64)
	t.Cleanup(func() {
		_, _ = m.pg.Exec(`DELETE FROM action_reports WHERE task_id=$1`, tid)
		_, _ = m.pg.Exec(`DELETE FROM verification_runs WHERE task_id=$1`, tid)
		_, _ = m.pg.DeleteFindingsByTask(tid)
		_ = m.pg.DeleteTask(tid)
	})

	// Record a funnel-verified official key directly (no live network probe in
	// this localization test) so the briefing loot section is present.
	fid, err := m.pg.AddFinding(tid, 0, "api-key-leak", "t-lang Exposed Key", "high",
		"Exposed API key in public JS",
		"https://api.example.test/app.js -> sk-proj-V4xK9mP2qR8wN7bZ5cY1nT6hJ3fD0sW", "worker-test", nil)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := m.pg.RecordVerificationOutcome(fid, tid, verifier.Outcome{
		VerifierKey: "openai_key", GateStage: 2, Verdict: verifier.VerdictConfirmed,
		Liveness: verifier.LivenessLive, ValueTier: "P1", Provider: "openai",
		Summary:         "Live OpenAI key confirmed",
		RequestSummary:  "POST https://api.openai.com/v1/chat/completions -> HTTP 200",
		ResponseExcerpt: "HTTP 200 gpt-4o-mini OK",
		Metadata:        map[string]any{"spend_capacity_usd": 50.0, "spend_capacity_known": true, "model_callable": true, "model_evidence": "chat 200"},
	}, ""); err != nil {
		t.Fatal(err)
	}

	// Task assessment report (/api/report) defaults to ja, overrides with ?lang=zh-CN, rejects invalid ?lang=.
	if wRep := do(http.MethodGet, "/api/report?task="+task.ID, ""); wRep.Code != 200 || !strings.Contains(wRep.Body.String(), "# 評価レポート — ") {
		t.Fatalf("GET /api/report (ja) unexpected: %d %s", wRep.Code, wRep.Body.String())
	}
	if wRepZH := do(http.MethodGet, "/api/report?task="+task.ID+"&lang=zh-CN", ""); wRepZH.Code != 200 || !strings.Contains(wRepZH.Body.String(), "# 评估报告 — ") {
		t.Fatalf("GET /api/report?lang=zh-CN unexpected: %d %s", wRepZH.Code, wRepZH.Body.String())
	}
	if wRepBad := do(http.MethodGet, "/api/report?task="+task.ID+"&lang=xx", ""); wRepBad.Code != 400 {
		t.Fatalf("GET /api/report?lang=xx = %d, want 400", wRepBad.Code)
	}

	// Findings export (/api/exploration/findings/export) honors global ja and ?lang= override across md-single, md-zip, csv.
	fidStr := strconv.FormatInt(fid, 10)
	if wExpMD := do(http.MethodGet, "/api/exploration/findings/export?scope=selected&format=md-single&ids="+fidStr, ""); wExpMD.Code != 200 || !strings.Contains(wExpMD.Body.String(), "# 脆弱性検出サマリーレポート") {
		t.Fatalf("export md-single (ja) unexpected: %d %s", wExpMD.Code, wExpMD.Body.String())
	}
	if wExpFR := do(http.MethodGet, "/api/exploration/findings/export?scope=selected&format=md-single&ids="+fidStr+"&lang=fr", ""); wExpFR.Code != 200 || !strings.Contains(wExpFR.Body.String(), "# Rapport de synthèse des vulnérabilités") {
		t.Fatalf("export md-single?lang=fr unexpected: %d %s", wExpFR.Code, wExpFR.Body.String())
	}
	if wExpCSV := do(http.MethodGet, "/api/exploration/findings/export?scope=selected&format=csv&ids="+fidStr+"&lang=zh-CN", ""); wExpCSV.Code != 200 || !strings.Contains(wExpCSV.Body.String(), "严重程度") {
		t.Fatalf("export csv?lang=zh-CN unexpected: %d %s", wExpCSV.Code, wExpCSV.Body.String())
	}
	wExpZip := do(http.MethodGet, "/api/exploration/findings/export?scope=selected&format=md-zip&ids="+fidStr+"&lang=zh-CN", "")
	if wExpZip.Code != 200 {
		t.Fatalf("export md-zip?lang=zh-CN failed: %d %s", wExpZip.Code, wExpZip.Body.String())
	}
	zr, zerr := zip.NewReader(bytes.NewReader(wExpZip.Body.Bytes()), int64(wExpZip.Body.Len()))
	if zerr != nil || len(zr.File) != 1 {
		t.Fatalf("export md-zip reader failed: err=%v files=%d", zerr, len(zr.File))
	}
	rc, _ := zr.File[0].Open()
	zipContent, _ := io.ReadAll(rc)
	_ = rc.Close()
	if !strings.Contains(string(zipContent), "## 证据") || !strings.Contains(string(zipContent), "- **严重程度**:") {
		t.Fatalf("export md-zip entry not localized in zh-CN:\n%s", string(zipContent))
	}
	if wExpBad := do(http.MethodGet, "/api/exploration/findings/export?scope=selected&format=md-single&ids="+fidStr+"&lang=bogus", ""); wExpBad.Code != 400 {
		t.Fatalf("export ?lang=bogus = %d, want 400", wExpBad.Code)
	}

	// Single-finding POE action report honors global ja and per-request language override.
	if wAR := do(http.MethodPost, "/api/findings/"+fidStr+"/action-report", `{"audience":"blue_team"}`); wAR.Code != 201 || !strings.Contains(wAR.Body.String(), "再現手順と POE") {
		t.Fatalf("POST action-report (ja) unexpected: %d %s", wAR.Code, wAR.Body.String())
	}
	if wARZH := do(http.MethodPost, "/api/findings/"+fidStr+"/action-report", `{"audience":"blue_team","language":"zh-CN"}`); wARZH.Code != 201 || !strings.Contains(wARZH.Body.String(), "复现步骤与 POE 证据") {
		t.Fatalf("POST action-report (zh-CN) unexpected: %d %s", wARZH.Code, wARZH.Body.String())
	}
	if wARBad := do(http.MethodPost, "/api/findings/"+fidStr+"/action-report", `{"audience":"blue_team","language":"bad"}`); wARBad.Code != 400 {
		t.Fatalf("POST action-report bad lang = %d, want 400", wARBad.Code)
	}

	// Living Action Briefing honors global ja and per-request language override.
	if wBr := do(http.MethodPost, "/api/action-reports/generate", `{"task_id":`+task.ID+`,"use_llm":false}`); wBr.Code != 201 || !strings.Contains(wBr.Body.String(), "有効な成果物（平文）") {
		t.Fatalf("POST briefing (ja) unexpected: %d %s", wBr.Code, wBr.Body.String())
	}
	if wBrZH := do(http.MethodPost, "/api/action-reports/generate", `{"task_id":`+task.ID+`,"use_llm":false,"language":"zh-CN"}`); wBrZH.Code != 201 || !strings.Contains(wBrZH.Body.String(), "可用战利品（明文直出）") {
		t.Fatalf("POST briefing (zh-CN) unexpected: %d %s", wBrZH.Code, wBrZH.Body.String())
	}
	if wBrBad := do(http.MethodPost, "/api/action-reports/generate", `{"task_id":`+task.ID+`,"use_llm":false,"language":"invalid"}`); wBrBad.Code != 400 {
		t.Fatalf("POST briefing bad lang = %d, want 400", wBrBad.Code)
	}

	// Host tools generate_action_report and sync_task_briefing validate and apply language override.
	if res, terr := s.toolGenerateActionReport().Call(ctx, json.RawMessage(`{"task_id":`+task.ID+`,"use_llm":false,"language":"tr"}`), nil); terr != nil || res.IsError || !strings.Contains(res.Flatten(), "Kullanılabilir Ganimet") {
		t.Fatalf("toolGenerateActionReport (tr) unexpected: err=%v out=%s", terr, res.Flatten())
	}
	if res, terr := s.toolSyncTaskBriefing().Call(ctx, json.RawMessage(`{"task_id":`+task.ID+`,"language":"bad"}`), nil); terr != nil || !res.IsError {
		t.Fatalf("toolSyncTaskBriefing invalid language should return tool error: err=%v out=%s", terr, res.Flatten())
	}
}
