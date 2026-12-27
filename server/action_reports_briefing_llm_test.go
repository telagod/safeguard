package server

import (
	"context"
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"net/http/httptest"
	"path/filepath"
	"strconv"
	"strings"
	"sync"
	"testing"

	"github.com/Autumn-27/norma/llm"
	"github.com/telagod/safeguard/agent"
	"github.com/telagod/safeguard/db"
	"github.com/telagod/safeguard/egress"
	"github.com/telagod/safeguard/lang"
	"github.com/telagod/safeguard/traffic"
)

func TestOpenAIResponsesBriefingAndActionReportZhCN(t *testing.T) {
	skipWithoutDSN(t)
	prevNoise := egress.CurrentProfile()
	t.Cleanup(func() {
		egress.SetProfile(prevNoise)
		lang.Reset()
	})
	t.Setenv(envOutputLanguage, "")
	t.Setenv(envReportLanguage, "")

	var (
		mu          sync.Mutex
		sawTemp     bool
		systemTexts []string
		userTexts   []string
	)
	mockLLM := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		raw, _ := io.ReadAll(r.Body)
		var req map[string]any
		_ = json.Unmarshal(raw, &req)

		mu.Lock()
		if _, hasTemp := req["temperature"]; hasTemp {
			sawTemp = true
		}
		if inst, ok := req["instructions"].(string); ok {
			systemTexts = append(systemTexts, inst)
		}
		if inp, ok := req["input"].([]any); ok && len(inp) > 0 {
			if m0, ok := inp[0].(map[string]any); ok {
				if c, ok := m0["content"].(string); ok {
					userTexts = append(userTexts, c)
				}
			}
		}
		mu.Unlock()

		// OpenAI Responses API reasoning models reject requests carrying temperature.
		if _, hasTemp := req["temperature"]; hasTemp {
			w.Header().Set("Content-Type", "application/json")
			w.WriteHeader(http.StatusBadRequest)
			_, _ = w.Write([]byte(`{"error":{"message":"Unsupported parameter: 'temperature' is not supported with this model."}}`))
			return
		}

		var outJSON string
		if len(req["instructions"].(string)) > 0 && strings.Contains(req["instructions"].(string), "single-finding POE action report") {
			outJSON = `{"title":"已暴露的可活跃 Google Gemini API 密钥","summary":"在公开代码中检测到真实有效的 Google Gemini API 密钥 AIzaSyMockLiveGeminiKey1234567890ab，可调用 generativelanguage 接口。","impact":"攻击者可直接使用该密钥消耗配额或调用生成式模型。","remediation":"1. 立即吊销并轮换密钥。\n2. 为 API Key 配置来源与接口白名单限制。"}`
		} else {
			outJSON = `{"title":"全局可用战利品与实战简报","risk_level":"high","loot_items":[{"finding_id":` + extractFirstFindingID(req) + `,"kind":"api_key","title":"可用 Google Gemini API 密钥","target":"https://generativelanguage.googleapis.com/v1beta/models","secret_plain":"AIzaSyMockLiveGeminiKey1234567890ab","capability":"可直接访问 Gemini 模型接口，存在付费配额滥用风险","verify_cmd":"curl -isk -X GET \"https://generativelanguage.googleapis.com/v1beta/models?key=AIzaSyMockLiveGeminiKey1234567890ab\"","verify_status":"retest_verified","verify_proof":"已实测确认密钥处于活跃可用状态"}],"what_is_it":"本次共纳管 1 项真实有效战利品，排除死链/失效凭据噪音。","what_can_it_do":"可直接调用线上 Gemini 模型接口并造成配额损耗。","how_to_use":"使用卡片中的完整密钥与验证命令直接复测确认。","next_steps":"1. 立即吊销暴露密钥。\n2. 排查历史泄露提交并轮换凭据。"}`
		}

		// Emit reasoning delta + inline <think> regex with braces before JSON to verify robust extraction.
		w.Header().Set("Content-Type", "text/event-stream")
		payload := "<think>check AIzaSy[0-9A-Za-z_-]{20,60} regex match</think>\n" + outJSON
		deltaFrame, _ := json.Marshal(map[string]any{"type": "response.output_text.delta", "delta": payload})
		reasonFrame, _ := json.Marshal(map[string]any{"type": "response.reasoning_text.delta", "delta": "thinking in zh-CN"})
		doneFrame, _ := json.Marshal(map[string]any{"type": "response.completed", "response": map[string]any{"status": "completed"}})
		fmt.Fprintf(w, "event: response.reasoning_text.delta\ndata: %s\n\n", reasonFrame)
		fmt.Fprintf(w, "event: response.output_text.delta\ndata: %s\n\n", deltaFrame)
		fmt.Fprintf(w, "event: response.completed\ndata: %s\n\n", doneFrame)
	}))
	defer mockLLM.Close()

	m, err := NewManager(t.TempDir(), "")
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { m.Close() })

	_, _ = m.pg.Exec(`DELETE FROM settings WHERE key IN ($1,$2)`, settingOutputLanguage, settingReportLanguage)
	t.Cleanup(func() {
		_, _ = m.pg.Exec(`DELETE FROM settings WHERE key IN ($1,$2)`, settingOutputLanguage, settingReportLanguage)
	})

	ctx, cancel := context.WithCancel(context.Background())
	s := New(ctx, m, t.TempDir(), t.TempDir(), t.TempDir())
	defer stopTestServer(t, s, cancel)
	m.traffic, err = traffic.Open(filepath.Join(m.dir, "traffic"), ":0")
	if err != nil {
		t.Fatal(err)
	}

	// Simulate red142 profile: openai-responses + reasoning_effort=high + max_tokens=64000 + streaming=true.
	prov, err := llm.NewProvider(llm.Config{
		Format:          llm.FormatOpenAIResponses,
		BaseURL:         mockLLM.URL,
		APIKey:          "test-key",
		Model:           "qwen4",
		ReasoningEffort: "high",
	})
	if err != nil {
		t.Fatal(err)
	}
	s.cfgMu.Lock()
	s.llmOn = true
	s.llmProv = prov
	s.llmCfg = agent.Config{
		Format:          llm.FormatOpenAIResponses,
		BaseURL:         mockLLM.URL,
		APIKey:          "test-key",
		Model:           "qwen4",
		ReasoningEffort: "high",
		MaxTokens:       64000,
		Stream:          true,
	}
	s.cfgMu.Unlock()

	if err := m.SetOutputLanguage(lang.EN); err != nil {
		t.Fatal(err)
	}
	if err := m.SetReportLanguage(lang.ZhCN); err != nil {
		t.Fatal(err)
	}

	task, err := m.CreateTask("t-briefing-zh-test", "test briefing zh-CN synthesis", nil, 0, 0)
	if err != nil {
		t.Fatal(err)
	}
	tid, _ := strconv.ParseInt(task.ID, 10, 64)
	t.Cleanup(func() {
		_, _ = m.pg.Exec(`DELETE FROM action_reports WHERE task_id=$1`, tid)
		_, _ = m.pg.DeleteFindingsByTask(tid)
		_ = m.pg.DeleteTask(tid)
	})

	// Record one confirmed live key finding in English + one dead finding that must be filtered out.
	// This exercises rendering against an offline fixture. Do not enqueue
	// asynchronous verification that could overwrite the synthetic result.
	fixtures := s.evidenceStore()
	fixtures.OnFindingRecorded = nil
	recLive, err := fixtures.Record(ctx, db.RecordFindingInput{
		TaskID:        tid,
		ExplorationID: task.ExpID,
		VulnClass:     "api-key-leak",
		Name:          "Exposed Google Gemini API key",
		Severity:      "high",
		Summary:       "A live Google Gemini key AIzaSyMockLiveGeminiKey1234567890ab grants generativelanguage access.",
		Evidence:      "https://generativelanguage.googleapis.com/v1beta/models -> AIzaSyMockLiveGeminiKey1234567890ab",
		Worker:        "worker-test",
	}, nil)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := m.pg.Exec(`UPDATE findings SET status='confirmed', funnel_verdict='confirmed', verification_status='verified', verification_note='Live Google Gemini API key confirmed', value_tier='P1', qualification='qualified', qualification_reason='' WHERE id=$1`, recLive.FindingID); err != nil {
		t.Fatal(err)
	}

	// A disposition label alone is not verification provenance. Attach an
	// entirely synthetic historical result scoped to this single test record.
	if _, err := m.pg.Exec(`INSERT INTO verification_runs(task_id,finding_id,verifier_key,verdict,liveness,value_tier,provider,reason,metadata)
 VALUES($1,$2,'fixture','confirmed','live','P1','google','offline fixture','{"spend_capacity_usd":50,"spend_capacity_known":true,"model_callable":true}')`, tid, recLive.FindingID); err != nil {
		t.Fatal(err)
	}

	_, err = fixtures.Record(ctx, db.RecordFindingInput{
		TaskID:        tid,
		ExplorationID: task.ExpID,
		VulnClass:     "api-key-leak",
		Name:          "PyPI channel: two dead legacy AIza keys",
		Severity:      "low",
		Summary:       "All keys tested dead in probe.",
		Evidence:      "AIzaSyDeadMockKey1234567890abcdefghij",
		Worker:        "worker-test",
	}, nil)
	if err != nil {
		t.Fatal(err)
	}

	token, err := signJWT(s.jwtKey)
	if err != nil {
		t.Fatal(err)
	}
	do := func(method, path, body string) *httptest.ResponseRecorder {
		t.Helper()
		r := httptest.NewRequest(method, path, strings.NewReader(body))
		r.Header.Set("Authorization", "Bearer "+token)
		r.Header.Set("Content-Type", "application/json")
		w := httptest.NewRecorder()
		s.Handler().ServeHTTP(w, r)
		return w
	}

	// A configured global model is not a standing grant. Both automatic
	// refresh and an omitted choice must leave the provider untouched.
	local, err := s.refreshBriefingLocally(ctx, tid)
	if err != nil || local == nil || local.GeneratedBy == "briefing-llm" {
		t.Fatalf("local refresh failed: %v", err)
	}
	onePath := "/api/findings/" + strconv.FormatInt(recLive.FindingID, 10) + "/action-report"
	for _, body := range []string{`{"audience":"bug_bounty","language":"zh-CN"}`, `{"audience":"bug_bounty","language":"zh-CN","use_llm":false}`} {
		w := do(http.MethodPost, onePath, body)
		var report db.ActionReport
		if w.Code != 201 || json.Unmarshal(w.Body.Bytes(), &report) != nil || report.GeneratedBy == "finding-llm" || len(report.LootItems) == 0 || report.LootItems[0].SecretPlain == "" {
			t.Fatalf("local report failed or dropped plaintext: %d", w.Code)
		}
	}
	for _, raw := range []string{`{"task_id":` + task.ID + `,"use_llm":true}`, `{"task_id":` + task.ID + `,"task_id":0}`} {
		if res, err := s.toolGenerateActionReport().Call(ctx, json.RawMessage(raw), nil); err != nil || !res.IsError {
			t.Fatalf("agent side request was accepted: %v", err)
		}
	}
	mu.Lock()
	unexpected := len(userTexts)
	mu.Unlock()
	if unexpected != 0 {
		t.Fatalf("unexpected provider request count: %d", unexpected)
	}

	// 1. Living Briefing should use briefing-llm in zh-CN even when underlying findings are in English.
	wGen := do(http.MethodPost, "/api/action-reports/generate", `{"task_id":`+task.ID+`,"use_llm":true}`)
	if wGen.Code != 201 {
		t.Fatalf("POST /api/action-reports/generate failed: %d %s", wGen.Code, wGen.Body.String())
	}
	var rep db.ActionReport
	if err := json.Unmarshal(wGen.Body.Bytes(), &rep); err != nil {
		t.Fatal(err)
	}
	if rep.GeneratedBy != "briefing-llm" {
		t.Fatalf("expected generated_by=briefing-llm, got %q (note=%q body=%s)", rep.GeneratedBy, rep.SynthesisNote, rep.BodyMD)
	}
	if len(rep.LootItems) != 1 || rep.LootItems[0].Title != "可用 Google Gemini API 密钥" {
		t.Fatalf("localized item missing or mismatched (items=%d findings=%d)", len(rep.LootItems), rep.FindingCount)
	}
	if rep.LootItems[0].SecretPlain != "AIzaSyMockLiveGeminiKey1234567890ab" {
		t.Fatalf("expected plaintext secret from deterministic loot, got %q", rep.LootItems[0].SecretPlain)
	}
	if !strings.Contains(rep.LootItems[0].Capability, "可直接访问 Gemini 模型接口") {
		t.Fatalf("expected zh-CN capability, got %q", rep.LootItems[0].Capability)
	}
	if strings.Contains(rep.BodyMD, "Exposed Google Gemini API key") {
		t.Fatalf("did not expect untranslated English title in BodyMD:\n%s", rep.BodyMD)
	}

	// 2. Single-finding POE action report with language=zh-CN should localize via finding-llm.
	wSingle := do(http.MethodPost, onePath, `{"audience":"bug_bounty","language":"zh-CN","use_llm":true}`)
	if wSingle.Code != 201 {
		t.Fatalf("POST /api/findings/{id}/action-report failed: %d %s", wSingle.Code, wSingle.Body.String())
	}
	var single db.ActionReport
	_ = json.Unmarshal(wSingle.Body.Bytes(), &single)
	if single.GeneratedBy != "finding-llm" {
		t.Fatalf("expected generated_by=finding-llm, got %q (note=%q)", single.GeneratedBy, single.SynthesisNote)
	}
	if single.Title != "已暴露的可活跃 Google Gemini API 密钥" {
		t.Fatalf("expected zh-CN single finding title, got %q", single.Title)
	}
	if !strings.Contains(single.BodyMD, "AIzaSyMockLiveGeminiKey1234567890ab") || !strings.Contains(single.BodyMD, "## 复现步骤与 POE 证据") {
		t.Fatalf("expected preserved evidence + zh-CN sections in BodyMD:\n%s", single.BodyMD)
	}

	mu.Lock()
	defer mu.Unlock()
	if sawTemp {
		t.Fatal("completeBriefingLLM must not send temperature field to openai-responses reasoning models")
	}
	if len(userTexts) < 2 {
		t.Fatalf("expected briefing + single-finding LLM payloads, userTexts=%v", userTexts)
	}
	sawSynthesis := false
	for _, ut := range userTexts {
		if !strings.Contains(ut, `"det_loot"`) {
			continue
		}
		sawSynthesis = true
		if strings.Contains(ut, "two dead legacy") {
			t.Fatalf("expected dead legacy finding filtered from det_loot before LLM payload, userTexts=%v", userTexts)
		}
	}
	if !sawSynthesis {
		t.Fatalf("expected a briefing synthesis payload with det_loot, userTexts=%v", userTexts)
	}
}

func extractFirstFindingID(req map[string]any) string {
	inp, _ := req["input"].([]any)
	if len(inp) == 0 {
		return "0"
	}
	m0, _ := inp[0].(map[string]any)
	content, _ := m0["content"].(string)
	var payload struct {
		DetLoot []struct {
			FindingID int64 `json:"finding_id"`
		} `json:"det_loot"`
	}
	if json.Unmarshal([]byte(content), &payload) == nil && len(payload.DetLoot) > 0 {
		return strconv.FormatInt(payload.DetLoot[0].FindingID, 10)
	}
	return "0"
}
