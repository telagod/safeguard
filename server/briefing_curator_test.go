package server

import (
	"context"
	"encoding/json"
	"fmt"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"github.com/Autumn-27/norma/llm"
	"github.com/telagod/safeguard/agent"
	"github.com/telagod/safeguard/db"
)

func TestBriefingCuratorStoresOnlyConfirmedCards(t *testing.T) {
	skipWithoutDSN(t)
	g := newGateServer(t)

	tk, err := g.m.pg.CreateTaskWithOptions("briefing curator test", "verify exposed services", db.TaskCreateOptions{})
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() {
		_, _ = g.m.pg.Exec(`DELETE FROM briefing_cards WHERE finding_id IN (SELECT id FROM findings WHERE task_id=$1)`, tk.ID)
		_, _ = g.m.pg.DeleteFindingsByTask(tk.ID)
		_ = g.m.pg.DeleteTask(tk.ID)
	})

	fConfirmed, err := g.m.pg.AddFinding(tk.ID, 0, "unauth_access", "Open Elasticsearch", "high",
		"Anonymous Elasticsearch cluster", "GET / -> 200 cluster_name=prod", "w-test", nil)
	if err != nil {
		t.Fatal(err)
	}
	fRejected, err := g.m.pg.AddFinding(tk.ID, 0, "info_disclosure", "Version banner", "low",
		"Only a version banner", "Server: nginx", "w-test", nil)
	if err != nil {
		t.Fatal(err)
	}
	realSecret := "sk-real-secret-1234567890abcdef"
	fSecret, err := g.m.pg.AddFinding(tk.ID, 0, "api_key_leak", "Leaked key", "medium",
		"Key in bundle", "const key = '"+realSecret+"'", "w-test", nil)
	if err != nil {
		t.Fatal(err)
	}

	var sawSystem, sawUser string
	mockLLM := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		var req struct {
			Messages []struct {
				Role    string `json:"role"`
				Content any    `json:"content"`
			} `json:"messages"`
		}
		_ = json.NewDecoder(r.Body).Decode(&req)
		for _, m := range req.Messages {
			if m.Role == "system" {
				if s, ok := m.Content.(string); ok {
					sawSystem = s
				}
			}
			if m.Role == "user" {
				if s, ok := m.Content.(string); ok {
					sawUser = s
				}
			}
		}
		cards := map[string]any{"cards": []map[string]any{
			{
				"finding_id": fConfirmed, "verdict": "confirmed", "kind": "exposed_data",
				"category": "data_infra_unauth", "provider": "elasticsearch",
				"title": "未认证 Elasticsearch 集群", "what": "匿名可读集群元数据",
				"capability": "可读取索引数据", "evidence": "GET / -> 200 cluster_name=prod",
				"target": "http://example.test:9200", "value": "high", "value_reason": "可匿名读取业务数据",
				"confidence": "high", "next_step": "导出索引清单并评估数据影响",
			},
			{
				"finding_id": fRejected, "verdict": "rejected", "kind": "other",
				"title": "仅版本横幅", "what": "只有版本信息", "capability": "无",
				"evidence": "Server: nginx", "value": "low", "confidence": "high",
				"reason": "仅版本横幅，不构成有效战果",
			},
			{
				"finding_id": fSecret, "verdict": "confirmed", "kind": "api_key",
				"provider": "openai", "title": "泄露的 API Key", "what": "前端泄露的密钥",
				"capability": "可调用接口", "evidence": "const key = ...",
				"target":       "https://api.openai.com/v1/models",
				"secret_plain": "sk-hallucinated-secret-should-be-dropped",
				"value":        "medium", "confidence": "medium",
			},
		}}
		cardsJSON, _ := json.Marshal(cards)
		respBody, _ := json.Marshal(map[string]any{
			"choices": []map[string]any{{
				"message":       map[string]any{"role": "assistant", "content": string(cardsJSON)},
				"finish_reason": "stop",
			}},
		})
		w.Header().Set("Content-Type", "application/json")
		_, _ = w.Write(respBody)
	}))
	defer mockLLM.Close()

	prov, err := llm.NewProvider(llm.Config{Format: llm.FormatOpenAI, BaseURL: mockLLM.URL, APIKey: "test-key", Model: "mock-model"})
	if err != nil {
		t.Fatal(err)
	}
	g.s.cfgMu.Lock()
	g.s.llmOn = true
	g.s.llmProv = prov
	g.s.llmCfg = agent.Config{Format: llm.FormatOpenAI, BaseURL: mockLLM.URL, APIKey: "test-key", Model: "mock-model"}
	g.s.cfgMu.Unlock()

	curated, remaining, err := g.s.curateBriefingCardsSync(context.Background(), g.m.pg, tk.ID, 0, nil, "zh-CN", 0, nil)
	if err != nil {
		t.Fatalf("curate: %v", err)
	}
	if curated != 3 || remaining != 0 {
		t.Fatalf("curated=%d remaining=%d, want 3/0", curated, remaining)
	}
	if !strings.Contains(sawSystem, "briefing editor") || !strings.Contains(sawUser, "Open Elasticsearch") {
		t.Fatalf("prompt missing expected content: system=%q user=%q", sawSystem, sawUser)
	}

	// The GET endpoint returns only confirmed/limited cards.
	code, body := g.do(t, http.MethodGet, fmt.Sprintf("/api/briefings/cards?task_id=%d", tk.ID), "")
	if code != 200 {
		t.Fatalf("GET cards: %d %v", code, body)
	}
	raw, _ := json.Marshal(body)
	var resp struct {
		Summary db.BriefingCardSummary `json:"summary"`
		Cards   []db.BriefingCard      `json:"cards"`
	}
	_ = json.Unmarshal(raw, &resp)
	if len(resp.Cards) != 2 {
		t.Fatalf("cards = %d, want 2 (confirmed only): %+v", len(resp.Cards), resp.Cards)
	}
	if resp.Summary.Confirmed != 2 || resp.Summary.Rejected != 1 {
		t.Fatalf("summary = %+v", resp.Summary)
	}
	for _, c := range resp.Cards {
		if c.Verdict == db.BriefingVerdictRejected {
			t.Fatalf("rejected card leaked into briefing: %+v", c)
		}
		if c.FindingID == fSecret && c.SecretPlain != "" {
			t.Fatalf("hallucinated secret was stored: %q", c.SecretPlain)
		}
	}

	// Excluded cards remain available for audit.
	code, body = g.do(t, http.MethodGet, fmt.Sprintf("/api/briefings/cards?task_id=%d&include_excluded=true", tk.ID), "")
	if code != 200 {
		t.Fatalf("GET cards include_excluded: %d %v", code, body)
	}
	raw, _ = json.Marshal(body)
	_ = json.Unmarshal(raw, &resp)
	if len(resp.Cards) != 3 {
		t.Fatalf("all cards = %d, want 3", len(resp.Cards))
	}

	// POST /api/briefings/curate accepts the scope.
	code, body = g.do(t, http.MethodPost, "/api/briefings/curate", fmt.Sprintf(`{"task_id":%d}`, tk.ID))
	if code != 202 {
		t.Fatalf("POST curate: %d %v", code, body)
	}
}
