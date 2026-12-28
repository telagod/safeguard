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
			args := `{"instruction":"测试 example.com"}`
			msg := llm.Message{Role: llm.RoleAssistant, Content: []llm.Block{llm.ToolCallBlock("tc1", "delegate_to_supervisor", args)}}
			yield(llm.StreamEvent{Kind: llm.EventToolCallStart, ID: "tc1", Name: "delegate_to_supervisor"}, nil)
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
		InjectProvider: func(ctx context.Context, role string) (llm.Provider, string, error) {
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
							if strings.Contains(payload, `"chat_message"`) && strings.Contains(payload, `"author":"chat"`) {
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
