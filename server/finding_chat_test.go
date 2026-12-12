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
	"testing"

	actool "github.com/Autumn-27/norma/tool"
	"github.com/telagod/safeguard/db"
	"github.com/telagod/safeguard/traffic"
	"github.com/telagod/safeguard/verifier"
)

func TestFindingChatEndpointsReuseIsolationAndContextAppendix(t *testing.T) {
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

	task, err := m.CreateTask("finding chat test", "discuss single finding", nil, 0, 0)
	if err != nil {
		t.Fatal(err)
	}
	tid, _ := strconv.ParseInt(task.ID, 10, 64)

	key1 := "sk-proj-T4xK9mP2qR8wN7bZ5cY1nT6hJ3fD0sP"
	key2 := "sk-ant-api03-T4xK9mP2qR8wN7bZ5cY1nT6hJ3fD"
	sha1 := verifier.SecretSHA16(key1)
	sha2 := verifier.SecretSHA16(key2)

	fid, err := m.pg.AddFinding(
		tid, 0, "ai_key_leak", "Multi-provider config leak", "high",
		"Exposed OpenAI and Anthropic keys",
		"OPENAI_API_KEY="+key1+"\nANTHROPIC_API_KEY="+key2+"\nhttps://api.example.test/.env",
		"w-chat-test", nil,
	)
	if err != nil {
		t.Fatal(err)
	}

	if _, err := m.pg.RecordLootKeyVerification(fid, db.KeyVerificationRecord{
		KeyID:             sha1,
		Provider:          "openai",
		Category:          db.FindingCatAILLMKeys,
		Liveness:          "live",
		ValueTier:         "P0",
		BillingTier:       "Pay-as-you-go · Tier 2 ($50 credit)",
		ActualConcurrency: "5/5 OK · avg 160ms",
		ActualRequest:     "POST https://api.openai.com/v1/chat/completions -> HTTP 200",
		ActualResponse:    "HTTP 200 · gpt-4o OK",
		VerifyCmd:         "curl -sS https://api.openai.com/v1/models -H 'Authorization: Bearer " + verifier.MaskSecret(key1) + "'",
	}); err != nil {
		t.Fatal(err)
	}
	if _, err := m.pg.RecordLootKeyVerification(fid, db.KeyVerificationRecord{
		KeyID:             sha2,
		Provider:          "claude",
		Category:          db.FindingCatAILLMKeys,
		Liveness:          "revoked",
		ValueTier:         "P3",
		BillingTier:       "Revoked (HTTP 401)",
		ActualConcurrency: "0/0 (revoked)",
		ActualRequest:     "POST https://api.anthropic.com/v1/messages -> HTTP 401",
	}); err != nil {
		t.Fatal(err)
	}

	var createdConvIDs []int64
	t.Cleanup(func() {
		if len(createdConvIDs) > 0 {
			_, _ = m.pg.DeleteConversations(createdConvIDs)
		}
		_, _ = m.pg.Exec(`DELETE FROM exploration_leads WHERE task_id=$1`, tid)
		_, _ = m.pg.Exec(`DELETE FROM capability_handles WHERE task_id=$1 OR source_finding_id=$2`, tid, fid)
		_, _ = m.pg.Exec(`DELETE FROM verification_runs WHERE task_id=$1 OR finding_id=$2`, tid, fid)
		_, _ = m.pg.DeleteFindingsByTask(tid)
		_ = m.pg.DeleteTask(tid)
	})

	ctx, cancel := context.WithCancel(context.Background())
	t.Cleanup(cancel)
	s := New(ctx, m, t.TempDir(), t.TempDir(), t.TempDir())
	token, err := signJWT(s.jwtKey)
	if err != nil {
		t.Fatal(err)
	}

	doReq := func(method, urlPath string, body any) *httptest.ResponseRecorder {
		var reader *bytes.Reader
		if body != nil {
			b, _ := json.Marshal(body)
			reader = bytes.NewReader(b)
		} else {
			reader = bytes.NewReader(nil)
		}
		req := httptest.NewRequest(method, urlPath, reader)
		req.Header.Set("Authorization", "Bearer "+token)
		if body != nil {
			req.Header.Set("Content-Type", "application/json")
		}
		w := httptest.NewRecorder()
		s.Handler().ServeHTTP(w, req)
		return w
	}

	type startResp struct {
		Conversation db.Conversation `json:"conversation"`
		Reused       bool            `json:"reused"`
		Started      bool            `json:"started"`
	}

	// 1. Bad ID and non-existent finding errors.
	if w := doReq(http.MethodPost, "/api/findings/not-a-num/chat", map[string]any{}); w.Code != 400 {
		t.Fatalf("expected 400 for bad id, got %d", w.Code)
	}
	if w := doReq(http.MethodPost, "/api/findings/99999999/chat", map[string]any{}); w.Code != 404 {
		t.Fatalf("expected 404 for missing finding, got %d", w.Code)
	}

	// 2. General finding conversation create & reuse.
	wGen1 := doReq(http.MethodPost, "/api/findings/"+strconv.FormatInt(fid, 10)+"/chat", map[string]any{})
	if wGen1.Code != 200 {
		t.Fatalf("POST finding chat code=%d body=%s", wGen1.Code, wGen1.Body.String())
	}
	var resGen1 startResp
	if err := json.Unmarshal(wGen1.Body.Bytes(), &resGen1); err != nil {
		t.Fatal(err)
	}
	createdConvIDs = append(createdConvIDs, resGen1.Conversation.ID)
	if resGen1.Reused || resGen1.Started || resGen1.Conversation.FindingID == nil || *resGen1.Conversation.FindingID != fid || resGen1.Conversation.FindingContextKey != "" {
		t.Fatalf("unexpected general chat response: %+v", resGen1)
	}

	wGenReuse := doReq(http.MethodPost, "/api/findings/"+strconv.FormatInt(fid, 10)+"/chat", map[string]any{})
	if wGenReuse.Code != 200 {
		t.Fatalf("reuse POST code=%d body=%s", wGenReuse.Code, wGenReuse.Body.String())
	}
	var resGenReuse startResp
	_ = json.Unmarshal(wGenReuse.Body.Bytes(), &resGenReuse)
	if !resGenReuse.Reused || resGenReuse.Conversation.ID != resGen1.Conversation.ID {
		t.Fatalf("expected reuse of conv %d, got %+v", resGen1.Conversation.ID, resGenReuse)
	}

	// 3. Key-scoped conversation isolation (sha1 via secret_sha16, reused via dedup_key="sec:"+sha1; sha2 separate).
	wKey1 := doReq(http.MethodPost, "/api/findings/"+strconv.FormatInt(fid, 10)+"/chat", map[string]any{
		"secret_sha16": sha1,
	})
	if wKey1.Code != 200 {
		t.Fatalf("POST sha1 chat code=%d body=%s", wKey1.Code, wKey1.Body.String())
	}
	var resKey1 startResp
	_ = json.Unmarshal(wKey1.Body.Bytes(), &resKey1)
	createdConvIDs = append(createdConvIDs, resKey1.Conversation.ID)
	if resKey1.Reused || resKey1.Conversation.ID == resGen1.Conversation.ID || resKey1.Conversation.FindingContextKey != sha1 {
		t.Fatalf("expected separate conv for sha1=%s, got %+v", sha1, resKey1)
	}

	wKey1DedupReuse := doReq(http.MethodPost, "/api/findings/"+strconv.FormatInt(fid, 10)+"/chat", map[string]any{
		"dedup_key": "sec:" + sha1,
	})
	if wKey1DedupReuse.Code != 200 {
		t.Fatalf("reuse via dedup_key code=%d", wKey1DedupReuse.Code)
	}
	var resKey1Reuse startResp
	_ = json.Unmarshal(wKey1DedupReuse.Body.Bytes(), &resKey1Reuse)
	if !resKey1Reuse.Reused || resKey1Reuse.Conversation.ID != resKey1.Conversation.ID {
		t.Fatalf("expected reuse of sha1 conv %d via dedup_key, got %+v", resKey1.Conversation.ID, resKey1Reuse)
	}

	wKey2 := doReq(http.MethodPost, "/api/findings/"+strconv.FormatInt(fid, 10)+"/chat", map[string]any{
		"secret_sha16": sha2,
	})
	if wKey2.Code != 200 {
		t.Fatalf("POST sha2 chat code=%d", wKey2.Code)
	}
	var resKey2 startResp
	_ = json.Unmarshal(wKey2.Body.Bytes(), &resKey2)
	createdConvIDs = append(createdConvIDs, resKey2.Conversation.ID)
	if resKey2.Reused || resKey2.Conversation.ID == resKey1.Conversation.ID || resKey2.Conversation.FindingContextKey != sha2 {
		t.Fatalf("expected separate conv for sha2, got %+v", resKey2)
	}

	// 4. force_new creates a brand new thread for sha1.
	wForceNew := doReq(http.MethodPost, "/api/findings/"+strconv.FormatInt(fid, 10)+"/chat", map[string]any{
		"secret_sha16": sha1,
		"force_new":    true,
	})
	if wForceNew.Code != 200 {
		t.Fatalf("force_new code=%d", wForceNew.Code)
	}
	var resForceNew startResp
	_ = json.Unmarshal(wForceNew.Body.Bytes(), &resForceNew)
	createdConvIDs = append(createdConvIDs, resForceNew.Conversation.ID)
	if resForceNew.Reused || resForceNew.Conversation.ID == resKey1.Conversation.ID {
		t.Fatalf("expected fresh conv with force_new=true, got %+v", resForceNew)
	}

	// 5. initial_message without LLM configured returns 503 cleanly.
	wInit503 := doReq(http.MethodPost, "/api/findings/"+strconv.FormatInt(fid, 10)+"/chat", map[string]any{
		"initial_message": "Summarize exploitability",
	})
	if wInit503.Code != 503 {
		t.Fatalf("expected 503 when initial_message provided without LLM, got %d body=%s", wInit503.Code, wInit503.Body.String())
	}

	// 6. GET /api/findings/{id}/chats lists all 4 conversations.
	wList := doReq(http.MethodGet, "/api/findings/"+strconv.FormatInt(fid, 10)+"/chats", nil)
	if wList.Code != 200 {
		t.Fatalf("GET /chats code=%d body=%s", wList.Code, wList.Body.String())
	}
	var listResp struct {
		Conversations []conversationListItem `json:"conversations"`
	}
	if err := json.Unmarshal(wList.Body.Bytes(), &listResp); err != nil {
		t.Fatal(err)
	}
	if len(listResp.Conversations) != 4 {
		t.Fatalf("expected 4 linked conversations, got %d", len(listResp.Conversations))
	}

	// 7. Verify dynamic context appendix mounts Finding Capsule + focused sha1 loot key details without mixing sha2.
	appendix, srcTID := s.buildFindingChatSystemAppendix(ctx, &resKey1.Conversation)
	if srcTID != tid {
		t.Fatalf("expected sourceTaskID=%d, got %d", tid, srcTID)
	}
	for _, want := range []string{
		"[Linked Finding Context Capsule]",
		"[Finding Capsule JSON]",
		"[Focused Briefing / Loot Key Item]",
		"Pay-as-you-go · Tier 2 ($50 credit)",
		"5/5 OK · avg 160ms",
		"POST https://api.openai.com/v1/chat/completions -> HTTP 200",
		key1,
	} {
		if !strings.Contains(appendix, want) {
			t.Fatalf("missing %q in finding chat appendix:\n%s", want, appendix)
		}
	}
	focusedSection := appendix[strings.Index(appendix, "[Focused Briefing / Loot Key Item]"):]
	if strings.Contains(focusedSection, "Revoked (HTTP 401)") {
		t.Fatalf("sha2 revoked tier leaked into focused sha1 section: %s", focusedSection)
	}
}

func TestLootChatLinkageToolsCapsuleAndVerifierConvLink(t *testing.T) {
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

	task, err := m.CreateTask("loot linkage test", "loot chat linkage", nil, 0, 0)
	if err != nil {
		t.Fatal(err)
	}
	tid, _ := strconv.ParseInt(task.ID, 10, 64)

	key1 := "sk-proj-L1nkT4xK9mP2qR8wN7bZ5cY1nT6hJ3fD0sP"
	sha1 := verifier.SecretSHA16(key1)

	fid, err := m.pg.AddFinding(
		tid, 0, "ai_key_leak", "Linked loot chat finding", "high",
		"Exposed OpenAI key with verification history",
		"OPENAI_API_KEY="+key1+"\nhttps://api.example.test/.env",
		"w-loot-link-test", nil,
	)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := m.pg.RecordLootKeyVerification(fid, db.KeyVerificationRecord{
		KeyID:             sha1,
		Provider:          "openai",
		Category:          db.FindingCatAILLMKeys,
		Liveness:          "live",
		ValueTier:         "P0",
		BillingTier:       "Pay-as-you-go · Tier 1 ($5 credit)",
		ActualConcurrency: "3/3 OK · avg 120ms",
		ActualRequest:     "POST https://api.openai.com/v1/chat/completions -> HTTP 200",
	}); err != nil {
		t.Fatal(err)
	}

	var createdConvIDs []int64
	t.Cleanup(func() {
		if len(createdConvIDs) > 0 {
			_, _ = m.pg.DeleteConversations(createdConvIDs)
		}
		_, _ = m.pg.Exec(`DELETE FROM exploration_leads WHERE task_id=$1`, tid)
		_, _ = m.pg.Exec(`DELETE FROM capability_handles WHERE task_id=$1 OR source_finding_id=$2`, tid, fid)
		_, _ = m.pg.Exec(`DELETE FROM verification_runs WHERE task_id=$1 OR finding_id=$2`, tid, fid)
		_, _ = m.pg.DeleteFindingsByTask(tid)
		_ = m.pg.DeleteTask(tid)
	})

	ctx, cancel := context.WithCancel(context.Background())
	t.Cleanup(cancel)
	s := New(ctx, m, t.TempDir(), t.TempDir(), t.TempDir())

	// 1. Verify role-scoped loot tool bindings (orchestrators never receive execution tools).
	wantBindings := map[string]struct {
		want []string
		deny []string
	}{
		"list_loot_funnel":         {want: []string{"auto", "pentest", "mainagent", "planner", db.LootVerifierAgentKey}},
		"list_finding_loot":        {want: []string{"auto", "pentest", "mainagent", "planner", db.LootVerifierAgentKey}},
		"trigger_loot_verify":      {want: []string{"auto", "pentest", "mainagent", "planner"}},
		"probe_loot_http":          {want: []string{db.LootVerifierAgentKey, "pentest"}, deny: []string{"auto", "mainagent"}},
		"record_loot_verification": {want: []string{db.LootVerifierAgentKey, "pentest"}, deny: []string{"auto", "mainagent"}},
	}
	for toolKey, rule := range wantBindings {
		tl, terr := m.pg.GetTool(toolKey)
		if terr != nil || tl == nil || !tl.Enabled {
			t.Fatalf("expected enabled tool %s, got %+v err=%v", toolKey, tl, terr)
		}
		for _, ak := range rule.want {
			if !slices.Contains(tl.Agents, ak) {
				t.Fatalf("expected tool %s bound to %s, got agents=%v", toolKey, ak, tl.Agents)
			}
		}
		for _, ak := range rule.deny {
			if slices.Contains(tl.Agents, ak) {
				t.Fatalf("tool %s must NOT be bound to orchestrator %s, got agents=%v", toolKey, ak, tl.Agents)
			}
		}
	}

	// 2. list_finding_loot returns the recorded key for the finding, and narrows by secret_sha16.
	tools := s.lootVerifierTools()
	toolByName := map[string]actool.CoreTool{}
	for _, tl := range tools {
		toolByName[tl.Name()] = tl
	}
	listTool := toolByName["list_finding_loot"]
	funnelTool := toolByName["list_loot_funnel"]
	triggerTool := toolByName["trigger_loot_verify"]
	if listTool == nil || funnelTool == nil || triggerTool == nil {
		t.Fatalf("missing expected loot tools in %v", toolByName)
	}
	res, err := listTool.Call(ctx, json.RawMessage(`{"finding_id":`+strconv.FormatInt(fid, 10)+`}`), nil)
	if err != nil || res.IsError {
		t.Fatalf("list_finding_loot failed: err=%v res=%s", err, res.Flatten())
	}
	var listOut struct {
		Count int              `json:"count"`
		Items []map[string]any `json:"items"`
	}
	if err := json.Unmarshal([]byte(res.Flatten()), &listOut); err != nil {
		t.Fatalf("decode list output: %v (raw=%s)", err, res.Flatten())
	}
	if listOut.Count != 1 || len(listOut.Items) != 1 {
		t.Fatalf("expected 1 loot item, got %+v", listOut)
	}
	if listOut.Items[0]["provider"] != "openai" || listOut.Items[0]["secret_sha16"] != sha1 {
		t.Fatalf("unexpected loot item: %+v", listOut.Items[0])
	}
	resFiltered, err := listTool.Call(ctx, json.RawMessage(`{"finding_id":`+strconv.FormatInt(fid, 10)+`,"secret_sha16":"deadbeef"}`), nil)
	if err != nil || resFiltered.IsError {
		t.Fatalf("list_finding_loot filtered failed: err=%v res=%s", err, resFiltered.Flatten())
	}
	var filteredOut struct {
		Count int `json:"count"`
	}
	_ = json.Unmarshal([]byte(resFiltered.Flatten()), &filteredOut)
	if filteredOut.Count != 0 {
		t.Fatalf("expected 0 items for non-matching sha16, got %+v", filteredOut)
	}

	// 2b. list_loot_funnel masks secret_plain by default and returns it when include_secrets=true.
	funnelMaskedRes, err := funnelTool.Call(ctx, json.RawMessage(`{"finding_id":`+strconv.FormatInt(fid, 10)+`,"stage":"usable","provider":"openai"}`), nil)
	if err != nil || funnelMaskedRes.IsError {
		t.Fatalf("list_loot_funnel masked failed: err=%v res=%s", err, funnelMaskedRes.Flatten())
	}
	var funnelOut struct {
		Summary    db.LootFunnelSummary    `json:"summary"`
		Categories []db.LootCategoryBucket `json:"categories"`
		TotalItems int                     `json:"total_items"`
		Returned   int                     `json:"returned"`
		Items      []map[string]any        `json:"items"`
	}
	if err := json.Unmarshal([]byte(funnelMaskedRes.Flatten()), &funnelOut); err != nil {
		t.Fatalf("decode list_loot_funnel output: %v", err)
	}
	if funnelOut.Returned != 1 || len(funnelOut.Items) != 1 || funnelOut.Summary.VerifiedLive != 1 {
		t.Fatalf("unexpected list_loot_funnel output: %+v", funnelOut)
	}
	if _, hasPlain := funnelOut.Items[0]["secret_plain"]; hasPlain {
		t.Fatalf("list_loot_funnel should redact secret_plain by default: %+v", funnelOut.Items[0])
	}
	funnelPlainRes, err := funnelTool.Call(ctx, json.RawMessage(`{"finding_id":`+strconv.FormatInt(fid, 10)+`,"stage":"usable","include_secrets":true}`), nil)
	if err != nil || funnelPlainRes.IsError {
		t.Fatalf("list_loot_funnel include_secrets failed: err=%v res=%s", err, funnelPlainRes.Flatten())
	}
	var funnelPlainOut struct {
		Items []map[string]any `json:"items"`
	}
	_ = json.Unmarshal([]byte(funnelPlainRes.Flatten()), &funnelPlainOut)
	if len(funnelPlainOut.Items) != 1 || funnelPlainOut.Items[0]["secret_plain"] != key1 {
		t.Fatalf("expected secret_plain=%q when include_secrets=true, got %+v", key1, funnelPlainOut)
	}

	// 2c. trigger_loot_verify rejects empty input, runs fast mode, and handles sweep cleanly.
	if badTrig, err := triggerTool.Call(ctx, json.RawMessage(`{}`), nil); err != nil || !badTrig.IsError {
		t.Fatalf("expected error on empty trigger_loot_verify input, got err=%v res=%s", err, badTrig.Flatten())
	}
	fidFast, err := m.pg.AddFinding(tid, 0, "sqli", "Potential SQLi", "medium", "short summary", "id=1", "w-loot-link-test", nil)
	if err != nil {
		t.Fatal(err)
	}
	fastTrigRes, err := triggerTool.Call(ctx, json.RawMessage(`{"finding_id":`+strconv.FormatInt(fidFast, 10)+`,"mode":"fast"}`), nil)
	if err != nil || fastTrigRes.IsError || !strings.Contains(fastTrigRes.Flatten(), `"mode":"fast"`) {
		t.Fatalf("trigger_loot_verify mode=fast failed: err=%v res=%s", err, fastTrigRes.Flatten())
	}
	sweepTrigRes, err := triggerTool.Call(ctx, json.RawMessage(`{"sweep":true,"task_id":`+strconv.FormatInt(tid, 10)+`,"stage":"usable"}`), nil)
	if err != nil || sweepTrigRes.IsError || !strings.Contains(sweepTrigRes.Flatten(), `"candidates":0`) {
		t.Fatalf("trigger_loot_verify sweep failed: err=%v res=%s", err, sweepTrigRes.Flatten())
	}

	// 2d. HTTP GET /api/loot/funnel supports finding_id filtering and rejects invalid finding_id.
	token, err := signJWT(s.jwtKey)
	if err != nil {
		t.Fatal(err)
	}
	getLoot := func(urlPath string) *httptest.ResponseRecorder {
		req := httptest.NewRequest(http.MethodGet, urlPath, nil)
		req.Header.Set("Authorization", "Bearer "+token)
		w := httptest.NewRecorder()
		s.Handler().ServeHTTP(w, req)
		return w
	}
	if wBad := getLoot("/api/loot/funnel?finding_id=bad"); wBad.Code != 400 {
		t.Fatalf("expected 400 for invalid finding_id, got %d", wBad.Code)
	}
	wByFinding := getLoot("/api/loot/funnel?finding_id=" + strconv.FormatInt(fid, 10) + "&stage=all")
	if wByFinding.Code != 200 {
		t.Fatalf("GET /api/loot/funnel?finding_id code=%d body=%s", wByFinding.Code, wByFinding.Body.String())
	}
	var byFindingResp db.LootFunnelResponse
	if err := json.Unmarshal(wByFinding.Body.Bytes(), &byFindingResp); err != nil {
		t.Fatal(err)
	}
	if len(byFindingResp.Items) != 1 || byFindingResp.Items[0].SecretSHA16 != sha1 {
		t.Fatalf("expected 1 item for finding_id=%d, got %+v", fid, byFindingResp.Items)
	}

	// 2e. loadChatMention for a finding includes redacted loot_keys.
	mentionData, err := loadChatMention(m.pg, chatMentionRef{Kind: "finding", ID: fid, Name: "finding"})
	if err != nil || mentionData == nil {
		t.Fatalf("loadChatMention failed: err=%v data=%+v", err, mentionData)
	}
	mentionMap, _ := mentionData.(map[string]any)
	mentionLoot, _ := mentionMap["loot_keys"].([]map[string]any)
	if len(mentionLoot) != 1 || mentionLoot[0]["provider"] != "openai" || mentionLoot[0]["secret_sha16"] != sha1 || mentionLoot[0]["billing_tier"] != "Pay-as-you-go · Tier 1 ($5 credit)" {
		t.Fatalf("unexpected loot_keys in finding mention: %+v", mentionMap["loot_keys"])
	}
	if _, hasPlain := mentionLoot[0]["secret_plain"]; hasPlain {
		t.Fatalf("chat mention loot_keys must not include secret_plain: %+v", mentionLoot[0])
	}

	// 3. The finding context capsule carries the full loot_keys section.
	capsule, _, err := s.BuildFindingContextCapsule(ctx, fid, "", "")
	if err != nil {
		t.Fatal(err)
	}
	lootKeys, ok := capsule["loot_keys"].([]map[string]any)
	if !ok || len(lootKeys) != 1 {
		t.Fatalf("expected capsule loot_keys with 1 item, got %+v", capsule["loot_keys"])
	}
	if lootKeys[0]["provider"] != "openai" || lootKeys[0]["billing_tier"] != "Pay-as-you-go · Tier 1 ($5 credit)" {
		t.Fatalf("unexpected capsule loot item: %+v", lootKeys[0])
	}

	// 4. A loot_verifier conversation linked to the finding surfaces in the chat list,
	//    stays excluded from interactive reuse, but is reachable via explicit agent key.
	conv, err := m.pg.CreateConversationGated(db.LootVerifierAgentKey, "Verify openai · #"+strconv.FormatInt(fid, 10), nil, false)
	if err != nil {
		t.Fatal(err)
	}
	createdConvIDs = append(createdConvIDs, conv.ID)
	if err := m.pg.LinkConversationFinding(conv.ID, fid, sha1); err != nil {
		t.Fatal(err)
	}
	linked, err := m.pg.FindLatestFindingConversation(fid, sha1, "")
	if err != nil || linked != nil {
		t.Fatalf("automated conv must be excluded from interactive reuse, got %+v err=%v", linked, err)
	}
	linkedExplicit, err := m.pg.FindLatestFindingConversation(fid, sha1, db.LootVerifierAgentKey)
	if err != nil || linkedExplicit == nil || linkedExplicit.ID != conv.ID {
		t.Fatalf("explicit agent lookup failed: %+v err=%v", linkedExplicit, err)
	}
	listed, err := m.pg.ListFindingConversations(fid, 10)
	if err != nil || len(listed) != 1 || listed[0].ID != conv.ID {
		t.Fatalf("expected linked conv in finding list, got %+v err=%v", listed, err)
	}

	// 5. The appendix for a key-scoped chat now also sees the capsule loot_keys section.
	appendix, _ := s.buildFindingChatSystemAppendix(ctx, &db.Conversation{ID: conv.ID, FindingID: &fid, FindingContextKey: sha1})
	if !strings.Contains(appendix, "\"loot_keys\"") || !strings.Contains(appendix, "Pay-as-you-go · Tier 1 ($5 credit)") {
		t.Fatalf("appendix missing loot_keys section:\n%s", appendix)
	}
	if strings.Contains(appendix, "\n  \"finding_id\"") {
		t.Fatalf("expected compact JSON without pretty-print indent in appendix:\n%s", appendix)
	}
}
