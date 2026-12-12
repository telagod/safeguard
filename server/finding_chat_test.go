package server

import (
	"bytes"
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"path/filepath"
	"strconv"
	"strings"
	"testing"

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
