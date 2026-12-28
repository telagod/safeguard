package server

import (
	"context"
	"encoding/json"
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

type concurrentFakeLLM struct {
	targetURL string
	calls     int32
}

func (p *concurrentFakeLLM) Stream(ctx context.Context, req llm.Request) iter.Seq2[llm.StreamEvent, error] {
	return func(yield func(llm.StreamEvent, error) bool) {
		n := atomic.AddInt32(&p.calls, 1)
		// Any summarizer call: return short summary
		if strings.Contains(req.System, "faithful technical summaries") {
			msg := llm.NewTextMessage(llm.RoleAssistant, "summary")
			yield(llm.StreamEvent{Kind: llm.EventStop, StopReason: llm.StopEndTurn, Message: msg}, nil)
			return
		}
		switch n {
		case 1:
			// Each run verifies against its OWN distinct target URL
			cmd := "curl -s -i " + p.targetURL
			args, _ := json.Marshal(map[string]string{"command": cmd})
			msg := llm.Message{Role: llm.RoleAssistant, Content: []llm.Block{llm.ToolCallBlock("b1", "bash", string(args))}}
			yield(llm.StreamEvent{Kind: llm.EventToolCallStart, ID: "b1", Name: "bash"}, nil)
			yield(llm.StreamEvent{Kind: llm.EventStop, StopReason: llm.StopToolUse, Message: msg}, nil)
		case 2:
			// Claim targeting its OWN server. Note scope allows 127.0.0.1 via AllowPublicEgress true on brief?
			// We create runs with AllowPublicEgress=true for local test loopback target.
			v := `CLAIM: {"kind":"vuln","target":` + jsonQuoteStr(p.targetURL) + `,"vuln_class":"unique_marker","location":"/marker-"` + `,"title":"t","plain":"专属标记战果` + p.targetURL + `","fix":"修复","verify_cmd":` + jsonQuoteStr("curl -s -i "+p.targetURL) + `,"expect_contains":"` + markerForURL(p.targetURL) + `"}`
			// Build claim cleanly via map marshal to avoid quote errors
			cm := map[string]any{
				"kind": "vuln", "target": p.targetURL, "vuln_class": "unique_marker", "location": "/",
				"title": "标记", "plain": "专属标记战果已确认 " + markerForURL(p.targetURL), "fix": "修复",
				"verify_cmd": "curl -s -i " + p.targetURL, "expect_status": 200, "expect_contains": markerForURL(p.targetURL),
			}
			jb, _ := json.Marshal(cm)
			v = "CLAIM: " + string(jb)
			msg := llm.Message{Role: llm.RoleAssistant, Content: []llm.Block{llm.TextBlock(v)}}
			yield(llm.StreamEvent{Kind: llm.EventTextDelta, Text: v}, nil)
			yield(llm.StreamEvent{Kind: llm.EventStop, StopReason: llm.StopEndTurn, Message: msg}, nil)
		default:
			// Stay alive producing harmless bash output until cancelled (tests Stop on active run).
			cmd := "sleep 1; echo still-working"
			args, _ := json.Marshal(map[string]string{"command": cmd})
			msg := llm.Message{Role: llm.RoleAssistant, Content: []llm.Block{llm.ToolCallBlock("bmore", "bash", string(args))}}
			yield(llm.StreamEvent{Kind: llm.EventToolCallStart, ID: "bmore", Name: "bash"}, nil)
			yield(llm.StreamEvent{Kind: llm.EventStop, StopReason: llm.StopToolUse, Message: msg}, nil)
		}
	}
}

func markerForURL(u string) string {
	parts := strings.Split(u, ":")
	return "MARKER_" + parts[len(parts)-1]
}

func jsonQuoteStr(s string) string {
	b, _ := json.Marshal(s)
	return string(b)
}

func TestConcurrentRunsIsolateScopeAndStopIndependently(t *testing.T) {
	dsn := os.Getenv("NEXT_TEST_PG_DSN")
	if dsn == "" {
		t.Skip("NEXT_TEST_PG_DSN not set")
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

	// Two distinct HTTP target servers with unique markers
	srvA := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		_, _ = w.Write([]byte("body-" + "MARKER_A12345"))
	}))
	defer srvA.Close()
	srvB := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		_, _ = w.Write([]byte("body-" + "MARKER_B67890"))
	}))
	defer srvB.Close()
	markerA := strings.TrimPrefix("body-", "body-") + "MARKER_A12345" // actual strings in body
	_ = markerA
	// Override marker matching to match exact body strings:
	mA := "MARKER_A12345"
	mB := "MARKER_B67890"
	_ = mB

	// Simple custom fake LLM closure mapped by per-provider instance
	type ctxKey struct{}
	_ = ctxKey{}

	mkLLM := func(url string, marker string) llm.Provider {
		var calls int32
		return llmProviderFunc(func(ctx context.Context, req llm.Request) (llm.Message, llm.StopReason, error) {
			n := atomic.AddInt32(&calls, 1)
			switch n {
			case 1:
				cmd := "curl -s -i " + url
				b, _ := json.Marshal(map[string]string{"command": cmd})
				return llm.Message{Role: llm.RoleAssistant, Content: []llm.Block{llm.ToolCallBlock("b1", "bash", string(b))}}, llm.StopToolUse, nil
			case 2:
				cm := map[string]any{
					"kind": "vuln", "target": url, "vuln_class": "marker_test", "location": "/",
					"title": "标记测试", "plain": "拿到了目标返回的专属标记 " + marker, "fix": "加鉴权",
					"verify_cmd": "curl -s -i " + url, "expect_status": 200, "expect_contains": marker,
				}
				jb, _ := json.Marshal(cm)
				return llm.Message{Role: llm.RoleAssistant, Content: []llm.Block{llm.TextBlock("CLAIM: " + string(jb))}}, llm.StopEndTurn, nil
			default:
				b, _ := json.Marshal(map[string]string{"command": "sleep 0.5; echo still-running"})
				return llm.Message{Role: llm.RoleAssistant, Content: []llm.Block{llm.ToolCallBlock("bm", "bash", string(b))}}, llm.StopToolUse, nil
			}
		})
	}

	box, _ := models.NewSecretBox(t.TempDir())
	mm := models.NewManager(st, box)
	mc, err := mm.Create(ctx, models.Input{Name: "conc-test", Format: "openai", BaseURL: "http://localhost/v1", Model: "m", APIKey: "sk-test-123456", IsDefault: true})
	if err != nil {
		t.Fatal(err)
	}
	_ = mc

	mgr, err := manager.New(manager.Config{
		DataDir: t.TempDir(), MaxConcurrent: 4,
		InjectBackend: func(r *store.Run, dyn func(context.Context) (int64, []string, []string, bool, []prodsandbox.EgressDenyRule, error)) (*orch.Backend, error) {
			return orch.NewBackend(orch.BackendConfig{Local: true, RunDir: r.ID})
		},
		InjectLLM: func(mc *models.Config) (llm.Provider, string, error) {
			// Both runs use the same model config; how to distinguish target URL?
			// Use req.Messages[0].Text() to read target from initial prompt!
			var calls int32
			return llmProviderFunc(func(ctx context.Context, req llm.Request) (llm.Message, llm.StopReason, error) {
				n := atomic.AddInt32(&calls, 1)
				p0 := req.Messages[0].Text()
				myURL := srvA.URL
				myMarker := mA
				if strings.Contains(p0, srvB.URL) {
					myURL = srvB.URL
					myMarker = "MARKER_B67890"
				}
				switch n {
				case 1:
					cmd := "curl -s -i " + myURL
					b, _ := json.Marshal(map[string]string{"command": cmd})
					return llm.Message{Role: llm.RoleAssistant, Content: []llm.Block{llm.ToolCallBlock("b1", "bash", string(b))}}, llm.StopToolUse, nil
				case 2:
					cm := map[string]any{
						"kind": "vuln", "target": myURL, "vuln_class": "marker_test", "location": "/",
						"title": "标记测试", "plain": "拿到了目标返回的专属标记 " + myMarker, "fix": "加鉴权",
						"verify_cmd": "curl -s -i " + myURL, "expect_status": 200, "expect_contains": myMarker,
					}
					jb, _ := json.Marshal(cm)
					return llm.Message{Role: llm.RoleAssistant, Content: []llm.Block{llm.TextBlock("CLAIM: " + string(jb))}}, llm.StopEndTurn, nil
				default:
					b, _ := json.Marshal(map[string]string{"command": "sleep 0.3; echo working"})
					return llm.Message{Role: llm.RoleAssistant, Content: []llm.Block{llm.ToolCallBlock("bm", "bash", string(b))}}, llm.StopToolUse, nil
				}
			}), "fake", nil
		},
	}, st, mm)
	if err != nil {
		t.Fatal(err)
	}
	_ = mkLLM

	h := New(&Server{Store: st, Models: mm, Manager: mgr})
	hs := httptest.NewServer(h)
	defer hs.Close()

	ap := true
	postRun := func(target string) string {
		body, _ := json.Marshal(manager.CreateInput{Target: target, AllowPublicEgress: &ap, MaxRounds: 50, MaxDurationSec: 20})
		resp, err := http.Post(hs.URL+"/api/runs", "application/json", strings.NewReader(string(body)))
		if err != nil {
			t.Fatal(err)
		}
		defer resp.Body.Close()
		var r store.Run
		_ = json.NewDecoder(resp.Body).Decode(&r)
		return r.ID
	}
	idA := postRun(srvA.URL)
	idB := postRun(srvB.URL)

	// Wait until BOTH runs have recorded their verified loot (real-time, while still running!)
	deadline := time.Now().Add(15 * time.Second)
	gotA, gotB := false, false
	for time.Now().Before(deadline) {
		lA, _ := st.ListLoot(ctx, idA)
		lB, _ := st.ListLoot(ctx, idB)
		for _, l := range lA {
			if l.Verdict == "verified" && strings.Contains(l.Plain, mA) && !strings.Contains(l.Plain, "MARKER_B") {
				gotA = true
			}
		}
		for _, l := range lB {
			if l.Verdict == "verified" && strings.Contains(l.Plain, "MARKER_B67890") && !strings.Contains(l.Plain, mA) {
				gotB = true
			}
		}
		if gotA && gotB {
			break
		}
		time.Sleep(100 * time.Millisecond)
	}
	if !gotA || !gotB {
		t.Fatalf("expected both verified loot in DB while running; gotA=%v gotB=%v", gotA, gotB)
	}

	// Stop ONLY A; B must keep running
	if err := mgr.Stop(ctx, idA); err != nil {
		t.Fatal(err)
	}
	deadline = time.Now().Add(8 * time.Second)
	stoppedA := false
	for time.Now().Before(deadline) {
		rA, _ := st.GetRun(ctx, idA)
		rB, _ := st.GetRun(ctx, idB)
		if rA.Status == store.RunStatusStopped && rB.Status == store.RunStatusRunning {
			stoppedA = true
			break
		}
		time.Sleep(100 * time.Millisecond)
	}
	if !stoppedA {
		t.Fatal("stopping run A did not stop A cleanly while keeping B running")
	}

	// Stop B as cleanup
	_ = mgr.Stop(ctx, idB)
}

type llmProviderFunc func(ctx context.Context, req llm.Request) (llm.Message, llm.StopReason, error)

func (f llmProviderFunc) Stream(ctx context.Context, req llm.Request) iter.Seq2[llm.StreamEvent, error] {
	return func(yield func(llm.StreamEvent, error) bool) {
		msg, reason, err := f(ctx, req)
		if err != nil {
			yield(llm.StreamEvent{}, err)
			return
		}
		for _, b := range msg.Content {
			if b.Type == llm.BlockText && b.Text != "" {
				if !yield(llm.StreamEvent{Kind: llm.EventTextDelta, Text: b.Text}, nil) {
					return
				}
			}
			if b.Type == llm.BlockToolCall {
				if !yield(llm.StreamEvent{Kind: llm.EventToolCallStart, ID: b.ID, Name: b.Name}, nil) {
					return
				}
			}
		}
		yield(llm.StreamEvent{Kind: llm.EventStop, StopReason: reason, Message: msg}, nil)
	}
}
