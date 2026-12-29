package server

import (
	"bytes"
	"context"
	"encoding/json"
	"io"
	"iter"
	"net/http"
	"net/http/httptest"
	"os"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/jackc/pgx/v5/pgxpool"
	"github.com/telagod/safeguard/kernel/llm"
	"github.com/telagod/safeguard/next/agents"
	"github.com/telagod/safeguard/next/manager"
	"github.com/telagod/safeguard/next/models"
	"github.com/telagod/safeguard/next/settings"
	"github.com/telagod/safeguard/next/store"
)

type httpScriptProvider struct {
	mu    sync.Mutex
	calls int
}

func (p *httpScriptProvider) Stream(ctx context.Context, req llm.Request) iter.Seq2[llm.StreamEvent, error] {
	p.mu.Lock()
	p.calls++
	n := p.calls
	p.mu.Unlock()
	return func(yield func(llm.StreamEvent, error) bool) {
		if n == 1 {
			args := `{"title":"探测 example.com","done_means":"确认首页状态"}`
			msg := llm.Message{Role: llm.RoleAssistant, Content: []llm.Block{llm.ToolCallBlock("tc1", "propose_item", args)}}
			yield(llm.StreamEvent{Kind: llm.EventToolCallStart, ID: "tc1", Name: "propose_item"}, nil)
			yield(llm.StreamEvent{Kind: llm.EventStop, StopReason: llm.StopToolUse, Message: msg}, nil)
			return
		}
		msg := llm.Message{Role: llm.RoleAssistant, Content: []llm.Block{llm.TextBlock("已经为你转交主管处理。")}}
		yield(llm.StreamEvent{Kind: llm.EventTextDelta, Text: msg.Text()}, nil)
		yield(llm.StreamEvent{Kind: llm.EventStop, StopReason: llm.StopEndTurn, Message: msg}, nil)
	}
}

func TestChatSupervisorHTTPAndSSE(t *testing.T) {
	dsn := os.Getenv("NEXT_TEST_PG_DSN")
	if dsn == "" {
		t.Skip("set NEXT_TEST_PG_DSN")
	}
	ctx := context.Background()
	adminPool, err := pgxpool.New(ctx, dsn)
	if err != nil {
		t.Fatal(err)
	}
	schema := "http_chat_test_" + strings.ReplaceAll(itoaTest(time.Now().UnixNano()), "-", "")
	if _, err := adminPool.Exec(ctx, `CREATE SCHEMA `+schema); err != nil {
		t.Fatal(err)
	}
	cfg, _ := pgxpool.ParseConfig(dsn)
	cfg.ConnConfig.RuntimeParams["search_path"] = schema + ",public"
	pool, err := pgxpool.NewWithConfig(ctx, cfg)
	if err != nil {
		t.Fatal(err)
	}
	defer func() {
		pool.Close()
		_, _ = adminPool.Exec(context.Background(), `DROP SCHEMA `+schema+` CASCADE`)
		adminPool.Close()
	}()
	st := store.New(pool)
	if err := st.Migrate(ctx); err != nil {
		t.Fatal(err)
	}
	box, _ := models.NewSecretBox(t.TempDir())
	mm := models.NewManager(st, box)
	if _, err := mm.Create(ctx, models.Input{Name: "m", Format: "openai", BaseURL: "http://127.0.0.1:1", Model: "m1", APIKey: "sk-test-abcdef", IsDefault: true}); err != nil {
		t.Fatal(err)
	}
	mgr, err := manager.New(manager.Config{
		DataDir: t.TempDir(), Settings: settings.NewManager(st, box), DisableScheduler: true,
		InjectLLM: func(cfg *models.Config) (llm.Provider, string, error) { return &httpScriptProvider{}, cfg.Model, nil },
	}, st, mm)
	if err != nil {
		t.Fatal(err)
	}
	defer mgr.Close()

	prov := &httpScriptProvider{}
	svc := agents.NewService(agents.Config{
		DataDir: t.TempDir(),
		InjectProvider: func(ctx context.Context, b *store.Bot) (llm.Provider, string, error) {
			return prov, "m1", nil
		},
	}, st, mgr)
	if err := svc.Start(ctx); err != nil {
		t.Fatal(err)
	}
	svcCancelTest := func() {} // svc owns its own ctx; tests stop via svc.Close() cleanup
	_ = svcCancelTest
	defer svc.Close()

	h := New(&Server{Store: st, Models: mm, Manager: mgr, Agents: svc, Facade: agents.NewFacade(svc)})
	ts := httptest.NewServer(h)
	defer ts.Close()

	// 1) List chats auto-creates Home Chat.
	resp, err := http.Get(ts.URL + "/api/chats")
	if err != nil {
		t.Fatal(err)
	}
	var chats struct {
		Items      []store.Chat `json:"items"`
		HomeChatID string       `json:"home_chat_id"`
	}
	_ = json.NewDecoder(resp.Body).Decode(&chats)
	resp.Body.Close()
	if chats.HomeChatID == "" || len(chats.Items) == 0 {
		t.Fatalf("home chat missing: %+v", chats)
	}

	// 2) Subscribe to SSE, then POST message -> 202 with turn_id, receive deltas + chat_message.
	sseReq, _ := http.NewRequest("GET", ts.URL+"/api/chats/"+chats.HomeChatID+"/stream", nil)
	sseResp, err := http.DefaultClient.Do(sseReq)
	if err != nil {
		t.Fatal(err)
	}
	defer sseResp.Body.Close()

	msgBody := `{"text":"帮我测一下 example.com"}`
	resp, err = http.Post(ts.URL+"/api/chats/"+chats.HomeChatID+"/messages", "application/json", strings.NewReader(msgBody))
	if err != nil {
		t.Fatal(err)
	}
	b, _ := io.ReadAll(resp.Body)
	resp.Body.Close()
	if resp.StatusCode != http.StatusAccepted {
		t.Fatalf("expected 202 for async chat message, got %d: %s", resp.StatusCode, string(b))
	}

	// Read SSE stream until assistant chat_message arrives (timeout via goroutine+select).
	type sseResult struct {
		sawDelta bool
		sawFinal bool
		text     string
	}
	resCh := make(chan sseResult, 1)
	go func() {
		var out sseResult
		buf := make([]byte, 4096)
		var pending strings.Builder
		deadline := time.Now().Add(10 * time.Second)
		for time.Now().Before(deadline) {
			n, rerr := sseResp.Body.Read(buf)
			if n > 0 {
				pending.Write(buf[:n])
				for {
					s := pending.String()
					idx := strings.Index(s, "\n\n")
					if idx < 0 {
						break
					}
					frame := s[:idx]
					pending.Reset()
					pending.WriteString(s[idx+2:])
					for _, line := range strings.Split(frame, "\n") {
						if strings.HasPrefix(line, "data: ") {
							payload := strings.TrimPrefix(line, "data: ")
							if strings.Contains(payload, `"chat_delta"`) {
								out.sawDelta = true
							}
							if strings.Contains(payload, `"chat_message"`) && strings.Contains(payload, `"author":"bot"`) {
								out.sawFinal = true
							}
						}
					}
					if out.sawDelta && out.sawFinal {
						resCh <- out
						return
					}
				}
			}
			if rerr != nil {
				break
			}
		}
		resCh <- out
	}()
	select {
	case res := <-resCh:
		if !res.sawDelta || !res.sawFinal {
			t.Fatalf("SSE missed chat_delta or final chat_message: %+v", res)
		}
	case <-time.After(12 * time.Second):
		t.Fatal("timed out waiting for SSE chat events")
	}

	// 3) Supervisor status endpoint works and pending wakeup exists (we did not start supervisor loop).
	resp, err = http.Get(ts.URL + "/api/supervisor")
	if err != nil {
		t.Fatal(err)
	}
	bodyBytes, _ := io.ReadAll(resp.Body)
	resp.Body.Close()
	if resp.StatusCode != 200 || !bytes.Contains(bodyBytes, []byte(`"supervisor"`)) {
		t.Fatalf("unexpected supervisor endpoint response: %d %s", resp.StatusCode, string(bodyBytes))
	}

	// 3a) Observable activity feed endpoint returns autonomy_mode + items list.
	actResp, err := http.Get(ts.URL + "/api/activity?limit=10")
	if err != nil {
		t.Fatal(err)
	}
	actBody, _ := io.ReadAll(actResp.Body)
	actResp.Body.Close()
	if actResp.StatusCode != 200 || !bytes.Contains(actBody, []byte(`"autonomy_mode"`)) || !bytes.Contains(actBody, []byte(`"items"`)) {
		t.Fatalf("unexpected activity endpoint response: %d %s", actResp.StatusCode, string(actBody))
	}
	if !bytes.Contains(actBody, []byte(`"full_auto"`)) {
		t.Fatalf("default autonomy_mode should be full_auto: %s", string(actBody))
	}

	// 3b) Multi-Bot HTTP endpoints.
	resp, err = http.Get(ts.URL + "/api/bots")
	if err != nil {
		t.Fatal(err)
	}
	bb, _ := io.ReadAll(resp.Body)
	resp.Body.Close()
	var botsList struct {
		Items   []map[string]any `json:"items"`
		ChiefID string           `json:"chief_id"`
	}
	_ = json.Unmarshal(bb, &botsList)
	if botsList.ChiefID == "" || len(botsList.Items) < 1 {
		t.Fatalf("expected chief bot in GET /api/bots: %s", string(bb))
	}
	nbResp, err := http.Post(ts.URL+"/api/bots", "application/json", strings.NewReader(`{"name":"httpbot1","title":"HTTP Bot 1","role_template":"recon"}`))
	if err != nil {
		t.Fatal(err)
	}
	nbBody, _ := io.ReadAll(nbResp.Body)
	nbResp.Body.Close()
	if nbResp.StatusCode != 201 {
		t.Fatalf("POST /api/bots failed: %d %s", nbResp.StatusCode, string(nbBody))
	}
	var createdBot map[string]any
	_ = json.Unmarshal(nbBody, &createdBot)
	bid, _ := createdBot["id"].(string)
	if bid == "" || createdBot["home_chat_id"] == "" {
		t.Fatalf("created bot missing id or home_chat_id: %s", string(nbBody))
	}
	bmResp, err := http.Post(ts.URL+"/api/bots/"+bid+"/messages", "application/json", strings.NewReader(`{"text":"你好"}`))
	if err != nil {
		t.Fatal(err)
	}
	bmBody, _ := io.ReadAll(bmResp.Body)
	bmResp.Body.Close()
	if bmResp.StatusCode != 202 {
		t.Fatalf("POST /api/bots/{id}/messages failed: %d %s", bmResp.StatusCode, string(bmBody))
	}
	preq, _ := http.NewRequest("PATCH", ts.URL+"/api/bots/"+bid, strings.NewReader(`{"enabled":false}`))
	preq.Header.Set("Content-Type", "application/json")
	presp, err := http.DefaultClient.Do(preq)
	if err != nil {
		t.Fatal(err)
	}
	presp.Body.Close()
	if presp.StatusCode != 200 {
		t.Fatalf("PATCH /api/bots/{id} failed: %d", presp.StatusCode)
	}

	// 4) HTTP POST /api/runs with Facade creates run with origin=operator; steer endpoint returns 200 (queued append).
	resp, err = http.Post(ts.URL+"/api/runs", "application/json", strings.NewReader(`{"target":"https://steer.example.com","max_tokens":100000}`))
	if err != nil {
		t.Fatal(err)
	}
	rb, _ := io.ReadAll(resp.Body)
	resp.Body.Close()
	if resp.StatusCode != 201 {
		t.Fatalf("POST /api/runs via facade failed: %d %s", resp.StatusCode, string(rb))
	}
	var createdRun store.Run
	_ = json.Unmarshal(rb, &createdRun)
	if createdRun.Origin != "operator" {
		t.Fatalf("expected origin=operator, got %q", createdRun.Origin)
	}
	resp, err = http.Post(ts.URL+"/api/runs/"+createdRun.ID+"/steer", "application/json", strings.NewReader(`{"text":"优先测试登录接口"}`))
	if err != nil {
		t.Fatal(err)
	}
	resp.Body.Close()
	if resp.StatusCode != 200 {
		t.Fatalf("POST /steer failed: %d", resp.StatusCode)
	}
}

func itoaTest(n int64) string {
	b, _ := json.Marshal(n)
	return string(b)
}
