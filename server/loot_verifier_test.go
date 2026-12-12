package server

import (
	"bytes"
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"path/filepath"
	"slices"
	"strconv"
	"strings"
	"sync/atomic"
	"testing"

	"github.com/telagod/safeguard/agent"
	"github.com/telagod/safeguard/db"
	"github.com/telagod/safeguard/traffic"
	"github.com/telagod/safeguard/verifier"
)

func TestLootVerifierSeedToolsAndHandlers(t *testing.T) {
	skipWithoutDSN(t)
	m, err := NewManager(t.TempDir(), "")
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { m.Close() })
	m.traffic, err = traffic.Open(filepath.Join(m.dir, "traffic"), ":0")
	if err != nil {
		t.Fatal(err)
	}

	ctx, cancel := context.WithCancel(context.Background())
	t.Cleanup(cancel)
	s := New(ctx, m, t.TempDir(), t.TempDir(), t.TempDir())
	s.allowVerifierLoopback = true

	// 1. Verify seedLootVerifierAgent seeded enabled loot_verifier agent, prompt, and tools.
	ag, err := s.m.pg.GetAgentByKey(db.LootVerifierAgentKey)
	if err != nil {
		t.Fatalf("GetAgentByKey(%s): %v", db.LootVerifierAgentKey, err)
	}
	if ag == nil || !ag.Enabled || ag.Builtin || ag.MaxTurns != 12 || ag.RunSecs != 180 {
		t.Fatalf("unexpected seeded loot_verifier agent: %+v", ag)
	}
	var seededPrompt string
	if err := s.m.pg.QueryRow(`SELECT p.template_text FROM agent_prompts p JOIN agents a ON a.current_prompt_id=p.id WHERE a.key=$1`, ag.Key).Scan(&seededPrompt); err != nil || strings.TrimSpace(seededPrompt) == "" {
		t.Fatalf("expected current prompt for %s: err=%v prompt=%q", ag.Key, err, seededPrompt)
	}
	for _, toolKey := range []string{"list_finding_loot", "probe_loot_http", "record_loot_verification"} {
		tl, terr := s.m.pg.GetTool(toolKey)
		if terr != nil || tl == nil || !tl.Enabled || !slices.Contains(tl.Agents, db.LootVerifierAgentKey) {
			t.Fatalf("expected seeded tool %s bound to %s, got %+v err=%v", toolKey, db.LootVerifierAgentKey, tl, terr)
		}
	}

	// Re-running seedLootVerifierAgent must be idempotent and preserve user prompt edits.
	t.Cleanup(func() {
		_, _ = s.m.pg.SavePrompt(ag.ID, agent.LootVerifierDefaultPrompt, "restore", "test")
	})
	if _, err := s.m.pg.SavePrompt(ag.ID, "custom loot verifier prompt", "test", "test"); err != nil {
		t.Fatal(err)
	}
	if err := s.seedLootVerifierAgent(); err != nil {
		t.Fatalf("re-run seedLootVerifierAgent: %v", err)
	}
	var promptAfter string
	if err := s.m.pg.QueryRow(`SELECT p.template_text FROM agent_prompts p JOIN agents a ON a.current_prompt_id=p.id WHERE a.key=$1`, ag.Key).Scan(&promptAfter); err != nil || promptAfter != "custom loot verifier prompt" {
		t.Fatalf("seed overwrote custom prompt: err=%v got=%q", err, promptAfter)
	}
	_, _ = s.m.pg.SavePrompt(ag.ID, agent.LootVerifierDefaultPrompt, "restore", "test")

	// Locate tool instances for direct invocation tests.
	tools := s.lootVerifierTools()
	toolMap := map[string]int{}
	for i, tl := range tools {
		toolMap[tl.Name()] = i
	}
	probeTool := tools[toolMap["probe_loot_http"]]
	recordTool := tools[toolMap["record_loot_verification"]]

	// 2. Test probe_loot_http bounded concurrency (clamping 99 -> 5), rate-limit headers, and secret redaction.
	const fakeSecret = "sk-test-secret-1234567890"
	var hits atomic.Int32
	ts := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		n := hits.Add(1)
		w.Header().Set("Content-Type", "application/json")
		w.Header().Set("X-RateLimit-Limit-Requests", "500")
		if n <= 3 {
			w.WriteHeader(http.StatusOK)
			_, _ = w.Write([]byte(`{"ok":true,"echo":"` + fakeSecret + `"}`))
			return
		}
		w.WriteHeader(http.StatusTooManyRequests)
		_, _ = w.Write([]byte(`{"error":"rate limit for ` + fakeSecret + `"}`))
	}))
	defer ts.Close()

	probeArgs, _ := json.Marshal(map[string]any{
		"method":      "POST",
		"url":         ts.URL + "/v1/chat/completions",
		"concurrency": 99,
		"headers": map[string]string{
			"Authorization": "Bearer " + fakeSecret,
		},
		"body": `{"model":"gpt-4o-mini","max_tokens":1}`,
	})
	probeRes, err := probeTool.Call(ctx, probeArgs, nil)
	if err != nil || probeRes.IsError {
		t.Fatalf("probe_loot_http failed: err=%v res=%s", err, probeRes.Flatten())
	}
	if gotHits := hits.Load(); gotHits != 5 {
		t.Fatalf("expected concurrency clamped to 5 hits, got %d", gotHits)
	}
	var probeOut struct {
		ConcurrencyRequested int               `json:"concurrency_requested"`
		Succeeded            int               `json:"succeeded"`
		RateLimited429       int               `json:"rate_limited_429"`
		RateLimitHeaders     map[string]string `json:"rate_limit_headers"`
		SampleBodyExcerpt    string            `json:"sample_body_excerpt"`
		RequestSummary       string            `json:"request_summary"`
	}
	if err := json.Unmarshal([]byte(probeRes.Flatten()), &probeOut); err != nil {
		t.Fatalf("decode probe output: %v (%s)", err, probeRes.Flatten())
	}
	if probeOut.ConcurrencyRequested != 5 || probeOut.Succeeded != 3 || probeOut.RateLimited429 != 2 {
		t.Fatalf("unexpected probe concurrency counts: %+v", probeOut)
	}
	if probeOut.RateLimitHeaders["x-ratelimit-limit-requests"] != "500" {
		t.Fatalf("missing x-ratelimit-limit-requests header: %+v", probeOut.RateLimitHeaders)
	}
	if strings.Contains(probeOut.SampleBodyExcerpt, fakeSecret) || strings.Contains(probeRes.Flatten(), fakeSecret) {
		t.Fatalf("secret leaked unredacted in probe output: %s", probeRes.Flatten())
	}

	// Disallowed method must return an error tool result without hitting upstream.
	badMethodRes, err := probeTool.Call(ctx, json.RawMessage(`{"method":"DELETE","url":"`+ts.URL+`"}`), nil)
	if err != nil || !badMethodRes.IsError {
		t.Fatalf("expected DELETE method to be rejected: err=%v res=%s", err, badMethodRes.Flatten())
	}

	// 3. Test record_loot_verification persistence, CapabilityHandle creation, and GET /api/loot/funnel.
	task, err := m.CreateTask("server loot verifier test", "verify keys with agent", nil, 0, 0)
	if err != nil {
		t.Fatal(err)
	}
	tid, _ := strconv.ParseInt(task.ID, 10, 64)
	t.Cleanup(func() {
		_, _ = m.pg.Exec(`DELETE FROM exploration_leads WHERE task_id=$1`, tid)
		_, _ = m.pg.Exec(`DELETE FROM dead_ends WHERE task_id=$1`, tid)
		_, _ = m.pg.Exec(`DELETE FROM capability_handles WHERE task_id=$1 OR source_finding_id IN (SELECT id FROM findings WHERE task_id=$1)`, tid)
		_, _ = m.pg.Exec(`DELETE FROM verification_runs WHERE task_id=$1 OR finding_id IN (SELECT id FROM findings WHERE task_id=$1)`, tid)
		_, _ = m.pg.DeleteFindingsByTask(tid)
		_ = m.pg.DeleteTask(tid)
	})

	liveKey := "sk-proj-V4xK9mP2qR8wN7bZ5cY1nT6hJ3fD0sW"
	liveSHA := verifier.SecretSHA16(liveKey)
	fidLive, err := m.pg.AddFinding(tid, 0, "ai_key_leak", "Exposed OpenAI key", "high", "OpenAI key in bundle", "OPENAI_API_KEY="+liveKey, "w-test", nil)
	if err != nil {
		t.Fatal(err)
	}

	recArgs, _ := json.Marshal(map[string]any{
		"finding_id":         fidLive,
		"secret_sha16":       liveSHA,
		"provider":           "openai",
		"category":           db.FindingCatAILLMKeys,
		"liveness":           "live",
		"value_tier":         "P0",
		"billing_tier":       "Pay-as-you-go · Tier 3 ($120 credit)",
		"actual_concurrency": "5/5 OK · avg 140ms (RPM=500)",
		"actual_request":     "POST https://api.openai.com/v1/chat/completions -> HTTP 200",
		"actual_response":    "HTTP 200 · gpt-4o-mini OK",
		"verify_cmd":         "curl -sS https://api.openai.com/v1/models -H 'Authorization: Bearer " + verifier.MaskSecret(liveKey) + "'",
		"models_summary":     "gpt-4o + o3",
		"secret_plain":       liveKey,
		"target_scope":       "https://api.openai.com",
	})
	recRes, err := recordTool.Call(ctx, recArgs, nil)
	if err != nil || recRes.IsError {
		t.Fatalf("record_loot_verification failed: err=%v res=%s", err, recRes.Flatten())
	}

	handles, err := m.pg.ListCapabilityHandlesByFinding(fidLive)
	if err != nil || len(handles) == 0 || handles[0].Liveness != "verified_live" {
		t.Fatalf("expected verified_live CapabilityHandle for finding %d, got %+v err=%v", fidLive, handles, err)
	}

	token, err := signJWT(s.jwtKey)
	if err != nil {
		t.Fatal(err)
	}
	doReq := func(method, urlPath string, body any) *httptest.ResponseRecorder {
		var rBody *bytes.Reader
		if body != nil {
			b, _ := json.Marshal(body)
			rBody = bytes.NewReader(b)
		} else {
			rBody = bytes.NewReader(nil)
		}
		req := httptest.NewRequest(method, urlPath, rBody)
		req.Header.Set("Authorization", "Bearer "+token)
		if body != nil {
			req.Header.Set("Content-Type", "application/json")
		}
		w := httptest.NewRecorder()
		s.Handler().ServeHTTP(w, req)
		return w
	}

	wFunnel := doReq(http.MethodGet, "/api/loot/funnel?task_id="+task.ID+"&stage=usable", nil)
	if wFunnel.Code != 200 {
		t.Fatalf("GET /api/loot/funnel code=%d body=%s", wFunnel.Code, wFunnel.Body.String())
	}
	var funnelResp db.LootFunnelResponse
	if err := json.Unmarshal(wFunnel.Body.Bytes(), &funnelResp); err != nil {
		t.Fatal(err)
	}
	if funnelResp.AgentQueue == nil || funnelResp.AgentQueue.Running != 0 || funnelResp.AgentQueue.Queued != 0 {
		t.Fatalf("expected initialized zero agent_queue, got %+v", funnelResp.AgentQueue)
	}
	if len(funnelResp.Items) != 1 {
		t.Fatalf("expected 1 usable funnel item, got %+v", funnelResp.Items)
	}
	gotIt := funnelResp.Items[0]
	if gotIt.BillingTier != "Pay-as-you-go · Tier 3 ($120 credit)" ||
		gotIt.ActualConcurrency != "5/5 OK · avg 140ms (RPM=500)" ||
		gotIt.ActualRequest != "POST https://api.openai.com/v1/chat/completions -> HTTP 200" ||
		gotIt.ActualResponse != "HTTP 200 · gpt-4o-mini OK" ||
		gotIt.VerifiedBy != "agent" {
		t.Fatalf("unexpected agent annotations in funnel item: %+v", gotIt)
	}

	// 4. Test POST /api/loot/verify and POST /api/loot/sweep endpoints.
	fidFast, err := m.pg.AddFinding(tid, 0, "sqli", "Potential SQLi", "medium", "short summary", "id=1", "w-test", nil)
	if err != nil {
		t.Fatal(err)
	}

	// Agent mode without active LLM profile must return 503 cleanly.
	wAgent503 := doReq(http.MethodPost, "/api/loot/verify", map[string]any{
		"finding_id": fidFast,
	})
	if wAgent503.Code != 503 {
		t.Fatalf("expected 503 for POST /api/loot/verify without LLM, got %d body=%s", wAgent503.Code, wAgent503.Body.String())
	}

	// Fast mode completes deterministically on Gate 1 insufficient context without outbound network.
	wFast200 := doReq(http.MethodPost, "/api/loot/verify", map[string]any{
		"finding_id": fidFast,
		"mode":       "fast",
	})
	if wFast200.Code != 200 {
		t.Fatalf("expected 200 for POST /api/loot/verify mode=fast, got %d body=%s", wFast200.Code, wFast200.Body.String())
	}
	var fastResp map[string]any
	if err := json.Unmarshal(wFast200.Body.Bytes(), &fastResp); err != nil {
		t.Fatal(err)
	}
	if fastResp["status"] != "completed" || fastResp["mode"] != "fast" {
		t.Fatalf("unexpected fast verify response: %+v", fastResp)
	}

	// Sweep on stage=usable skips the already agent-verified item (candidates=0, queued=0).
	wSweepSkip := doReq(http.MethodPost, "/api/loot/sweep", map[string]any{
		"task_id": tid,
		"stage":   "usable",
	})
	if wSweepSkip.Code != 202 {
		t.Fatalf("expected 202 for POST /api/loot/sweep skipping verified items, got %d body=%s", wSweepSkip.Code, wSweepSkip.Body.String())
	}
	var sweepOut struct {
		Queued        int                      `json:"queued"`
		AlreadyActive int                      `json:"already_active"`
		Candidates    int                      `json:"candidates"`
		AgentQueue    *db.LootAgentQueueStatus `json:"agent_queue"`
	}
	if err := json.Unmarshal(wSweepSkip.Body.Bytes(), &sweepOut); err != nil {
		t.Fatal(err)
	}
	if sweepOut.Candidates != 0 || sweepOut.Queued != 0 || sweepOut.AgentQueue == nil {
		t.Fatalf("expected sweep to skip agent-verified item, got %+v", sweepOut)
	}

	// Sweep with include_reverify=true attempts to enqueue and returns 503 cleanly when no LLM is configured.
	wSweepReverify := doReq(http.MethodPost, "/api/loot/sweep", map[string]any{
		"task_id":          tid,
		"stage":            "usable",
		"include_reverify": true,
	})
	if wSweepReverify.Code != 503 {
		t.Fatalf("expected 503 for POST /api/loot/sweep include_reverify without LLM, got %d body=%s", wSweepReverify.Code, wSweepReverify.Body.String())
	}

	// 5. Verify ActiveConvID and overlayLootQueueState report live conversation IDs for queued/running keys.
	q := newLootVerifyQueue(s)
	q.running["sec:run1"] = 411
	q.queued["sec:queue1"] = &lootVerifyJob{Conv: &db.Conversation{ID: 412}}
	if got := q.ActiveConvID("sec:run1"); got != 411 {
		t.Fatalf("expected ActiveConvID(sec:run1)=411, got %d", got)
	}
	if got := q.ActiveConvID("sec:queue1"); got != 412 {
		t.Fatalf("expected ActiveConvID(sec:queue1)=412, got %d", got)
	}
	if got := q.ActiveConvID("sec:missing"); got != 0 {
		t.Fatalf("expected ActiveConvID(sec:missing)=0, got %d", got)
	}
	origQueue := s.lootVerify
	s.lootVerify = q
	t.Cleanup(func() { s.lootVerify = origQueue })
	items := []db.LootFunnelItem{
		{DedupKey: "sec:run1"},
		{DedupKey: "sec:queue1", AgentConvID: 99},
	}
	s.overlayLootQueueState(items)
	if !items[0].Verifying || items[0].AgentConvID != 411 {
		t.Fatalf("expected overlay on running item, got %+v", items[0])
	}
	if !items[1].Verifying || items[1].AgentConvID != 99 {
		t.Fatalf("expected overlay to preserve existing AgentConvID, got %+v", items[1])
	}
}
