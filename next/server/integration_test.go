package server

import (
	"bufio"
	"bytes"
	"context"
	"encoding/json"
	"fmt"
	"io"
	"iter"
	"net/http"
	"net/http/httptest"
	"os"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"github.com/telagod/safeguard/kernel/llm"
	"github.com/telagod/safeguard/kernel/orch"
	"github.com/telagod/safeguard/next/manager"
	"github.com/telagod/safeguard/next/models"
	"github.com/telagod/safeguard/next/store"
	prodsandbox "github.com/telagod/safeguard/sandbox"
)

type testProvider struct{ calls int32 }

func (p *testProvider) Stream(ctx context.Context, req llm.Request) iter.Seq2[llm.StreamEvent, error] {
	return func(yield func(llm.StreamEvent, error) bool) {
		n := atomic.AddInt32(&p.calls, 1)
		if n == 1 {
			msg := llm.Message{Role: llm.RoleAssistant, Content: []llm.Block{
				llm.ToolCallBlock("tc1", "bash", `{"command":"echo hello-from-target && id -u"}`),
			}}
			yield(llm.StreamEvent{Kind: llm.EventToolCallStart, ID: "tc1", Name: "bash"}, nil)
			yield(llm.StreamEvent{Kind: llm.EventStop, StopReason: llm.StopToolUse, Message: msg}, nil)
			return
		}
		if n == 2 {
			claim := `CLAIM: {"kind":"vuln","target":"example.com","vuln_class":"test_probe","location":"/probe","title":"测试","plain":"沙箱内成功执行命令拿到了回显证明","fix":"保持监控","verify_cmd":"curl -s -i http://127.0.0.1:1/never"}`
			_ = claim
			// For non-credential verify replay, use a local HTTP server? Simpler: skip claims in unit integration
			// and test verified persistence via OnVerdict using a credential fake verifier? Let's emit a DONE after tool work.
			msg := llm.Message{Role: llm.RoleAssistant, Content: []llm.Block{llm.TextBlock("完成探测。DONE: 测试流程跑通")}}
			yield(llm.StreamEvent{Kind: llm.EventTextDelta, Text: msg.Text()}, nil)
			yield(llm.StreamEvent{Kind: llm.EventStop, StopReason: llm.StopEndTurn, Message: msg}, nil)
			return
		}
		msg := llm.Message{Role: llm.RoleAssistant, Content: []llm.Block{llm.TextBlock("继续验证。DONE: 已完成")}}
		yield(llm.StreamEvent{Kind: llm.EventStop, StopReason: llm.StopEndTurn, Message: msg}, nil)
	}
}

func TestNextStackRealPGAndHTTP(t *testing.T) {
	dsn := os.Getenv("NEXT_TEST_PG_DSN")
	if dsn == "" {
		t.Skip("set NEXT_TEST_PG_DSN to run real PostgreSQL integration test")
	}
	ctx := context.Background()
	pool, err := store.NewPool(ctx, dsn)
	if err != nil {
		t.Fatal(err)
	}
	defer pool.Close()
	st := store.New(pool)
	if err := st.Migrate(ctx); err != nil {
		t.Fatal(err)
	}
	// Verify v2_ tables exist.
	var cnt int
	if err := pool.QueryRow(ctx, `SELECT count(*) FROM information_schema.tables WHERE table_schema = current_schema() AND table_name LIKE 'v2_%'`).Scan(&cnt); err != nil || cnt < 19 {
		t.Fatalf("expected at least 19 v2_ tables in current schema, got %d (err=%v)", cnt, err)
	}

	dataDir := t.TempDir()
	box, err := models.NewSecretBox(dataDir)
	if err != nil {
		t.Fatal(err)
	}
	mm := models.NewManager(st, box)
	secretKey := "sk-super-secret-key-for-testing-1234"
	mc, err := mm.Create(ctx, models.Input{
		Name: "test-llm", Format: "openai", BaseURL: "http://127.0.0.1:1/v1",
		Model: "fake-model", APIKey: secretKey, IsDefault: true,
	})
	if err != nil {
		t.Fatal(err)
	}

	// Verify API list does NOT leak raw key.
	var storedEnc string
	_ = pool.QueryRow(ctx, `SELECT api_key_enc FROM v2_model_configs WHERE id=$1`, mc.ID).Scan(&storedEnc)
	if strings.Contains(storedEnc, secretKey) || storedEnc == secretKey {
		t.Fatal("model API key stored in plaintext in DB!")
	}

	// Use InjectBackend with proper signature:
	mgr, err := manager.New(manager.Config{
		DataDir:       dataDir,
		MaxConcurrent: 3,
		InjectBackend: func(r *store.Run, dyn func(context.Context) (int64, []string, []string, bool, []prodsandbox.EgressDenyRule, error)) (*orch.Backend, error) {
			return orch.NewBackend(orch.BackendConfig{Local: true, RunDir: fmt.Sprintf("i%d", r.RunSeq)})
		},
		InjectLLM: func(mc *models.Config) (llm.Provider, string, error) {
			return &testProvider{}, "fake-model", nil
		},
	}, st, mm)
	if err != nil {
		t.Fatal(err)
	}
	if err := mgr.Recover(ctx); err != nil {
		t.Fatal(err)
	}

	h := New(&Server{Store: st, Models: mm, Manager: mgr})
	srv := httptest.NewServer(h)
	defer srv.Close()

	// Check GET /api/models has no raw key
	resp, _ := http.Get(srv.URL + "/api/models")
	b, _ := io.ReadAll(resp.Body)
	resp.Body.Close()
	if bytes.Contains(b, []byte(secretKey)) {
		t.Fatalf("API key leaked in GET /api/models: %s", b)
	}

	// Create run via POST /api/runs
	body := `{"target":"example.com","objective":"测试集成"}`
	resp, err = http.Post(srv.URL+"/api/runs", "application/json", strings.NewReader(body))
	if err != nil {
		t.Fatal(err)
	}
	b, _ = io.ReadAll(resp.Body)
	resp.Body.Close()
	if resp.StatusCode != 201 {
		t.Fatalf("create run status=%d body=%s", resp.StatusCode, b)
	}
	var run store.Run
	_ = json.Unmarshal(b, &run)
	if run.ID == "" || run.RunSeq == 0 {
		t.Fatalf("run missing id/seq: %+v", run)
	}

	// Open SSE stream concurrently.
	streamResp, err := http.Get(srv.URL + "/api/runs/" + run.ID + "/stream")
	if err != nil {
		t.Fatal(err)
	}
	defer streamResp.Body.Close()

	// Poll until run finishes.
	deadline := time.Now().Add(15 * time.Second)
	var final store.Run
	for time.Now().Before(deadline) {
		r2, _ := http.Get(srv.URL + "/api/runs/" + run.ID)
		rb, _ := io.ReadAll(r2.Body)
		r2.Body.Close()
		var detail struct {
			Run store.Run `json:"run"`
		}
		_ = json.Unmarshal(rb, &detail)
		final = detail.Run
		if final.Status == store.RunStatusDone || final.Status == store.RunStatusError || final.Status == store.RunStatusStopped {
			break
		}
		time.Sleep(100 * time.Millisecond)
	}
	if final.Status != store.RunStatusDone {
		t.Fatalf("expected run done, got status=%s stop_reason=%s err=%s", final.Status, final.StopReason, final.Error)
	}
	if final.Rounds == 0 || !strings.Contains(final.Summary, "人工介入") {
		t.Fatalf("unexpected final run: %+v", final)
	}

	// Read a few SSE events from stream to verify SSE framing works.
	sc := bufio.NewScanner(streamResp.Body)
	gotEvent := false
	for i := 0; i < 50 && sc.Scan(); i++ {
		line := sc.Text()
		if strings.HasPrefix(line, "data:") {
			gotEvent = true
			break
		}
	}
	if !gotEvent {
		t.Fatal("SSE stream did not emit any data events")
	}

	// Test report endpoint
	repResp, _ := http.Get(srv.URL + "/api/runs/" + run.ID + "/report")
	repBytes, _ := io.ReadAll(repResp.Body)
	repResp.Body.Close()
	if !strings.Contains(string(repBytes), "战果报告") {
		t.Fatalf("report endpoint output invalid: %s", repBytes)
	}

	// Test Recover: insert orphan running row and call Recover.
	_ = st.DeleteRun(ctx, "r_orphan_test")
	orphan := &store.Run{ID: "r_orphan_test", Target: "example.org", Status: store.RunStatusRunning, PolicyRevision: 1, MaxRounds: 10, MaxDurationSec: 60}
	if err := st.InsertRun(ctx, orphan); err != nil {
		t.Fatal(err)
	}
	if err := mgr.Recover(ctx); err != nil {
		t.Fatal(err)
	}
	gotOrphan, _ := st.GetRun(ctx, orphan.ID)
	if gotOrphan.Status != store.RunStatusInterrupted {
		t.Fatalf("expected orphan interrupted, got %s", gotOrphan.Status)
	}
}
