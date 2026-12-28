package orch

import (
	"context"
	"encoding/json"
	"iter"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"github.com/telagod/safeguard/kernel/llm"
)

func TestLedgerHypothesisAndVerdictParsing(t *testing.T) {
	text := `
Some thinking here...
HYPOTHESIS: {"title":"后台登录绕过","target":"https://t.example.com/login","kind":"auth_bypass","location":"/login","note":"返回过调试信息"}
HYPOTHESIS: {"title":"无关外站目标","target":"https://evil-other.org/","kind":"rce"}
` + "```hypothesis\n{\"title\":\"JSON 接口越权\",\"target\":\"https://api.example.com/u/1\",\"kind\":\"idor\",\"location\":\"/u/1\"}\n```\n"

	hyps := ParseHypothesisMarkers(text)
	if len(hyps) != 3 {
		t.Fatalf("expected 3 hypotheses parsed, got %d (%+v)", len(hyps), hyps)
	}
	// Garbage line ignored
	if len(ParseHypothesisMarkers("HYPOTHESIS: {not valid json")) != 0 {
		t.Fatal("invalid JSON must be ignored")
	}

	// Verdict parsing
	if vd := ParseVerdictDirective("我先分析一下情况，接下来试试 POST。"); vd != nil {
		t.Fatal("plain reasoning must NOT trigger a verdict")
	}
	if vd := ParseVerdictDirective("反复测试都返回 403。\nVERDICT: refuted 被 WAF 拦截且换编码无效"); vd == nil || vd.Kind != "refuted" {
		t.Fatalf("expected refuted verdict, got %+v", vd)
	}
	if vd := ParseVerdictDirective("VERDICT: verified 拿到未授权订单"); vd == nil || vd.Kind != "verified" {
		t.Fatalf("expected verified verdict, got %+v", vd)
	}
	if vd := ParseVerdictDirective("VERDICT: blocked 沙箱网络完全不可达"); vd == nil || vd.Kind != "blocked" {
		t.Fatalf("expected blocked verdict, got %+v", vd)
	}
}

func TestLedgerPriorityDedupAndPersistence(t *testing.T) {
	dir := t.TempDir()
	l, err := LoadOrCreateLedger(dir)
	if err != nil {
		t.Fatal(err)
	}
	l.AddHypothesis("信息页面爬取", "http://a.test", "info", "/", "")
	hRce, added := l.AddHypothesis("命令注入点", "http://a.test/ping", "rce", "host", "回显可疑")
	if !added {
		t.Fatal("expected new hypothesis")
	}
	// Duplicate same target/kind/location merges instead of adding a second row
	_, added2 := l.AddHypothesis("命令注入点（重名）", "http://a.test/ping", "rce", "host", "再次发现")
	if added2 {
		t.Fatal("duplicate hypothesis should merge")
	}
	next := l.NextOpen(3)
	if next == nil || next.ID != hRce.ID {
		t.Fatalf("rce hypothesis should win over info: got %+v", next)
	}
	l.RecordDeadEnd("http://a.test/info: 404")
	l.RecordDeadEnd("http://a.test/info: 404")
	_, dead := l.Snapshot()
	if len(dead) != 1 {
		t.Fatalf("expected deduplicated dead end, got %v", dead)
	}

	// Reload from disk -> survives restart
	l2, err := LoadOrCreateLedger(dir)
	if err != nil {
		t.Fatal(err)
	}
	all, _ := l2.Snapshot()
	if len(all) != 2 {
		t.Fatalf("expected 2 persisted hypotheses, got %d", len(all))
	}
}

// scriptProgrammer lets tests program fake LLM responses by inspecting messages.
type scriptedLLM struct {
	fn        func(req llm.Request) (llm.Message, llm.StopReason, error)
	usageFunc func(req llm.Request) llm.Usage
}

func (p *scriptedLLM) Stream(ctx context.Context, req llm.Request) iter.Seq2[llm.StreamEvent, error] {
	return func(yield func(llm.StreamEvent, error) bool) {
		msg, reason, err := p.fn(req)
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
		u := llm.Usage{InputTokens: 100, OutputTokens: 20}
		if p.usageFunc != nil {
			u = p.usageFunc(req)
		}
		yield(llm.StreamEvent{Kind: llm.EventUsage, Usage: &u}, nil)
		yield(llm.StreamEvent{Kind: llm.EventStop, StopReason: reason, Message: msg, Usage: &u}, nil)
	}
}

func newBatch2Orch(t *testing.T, prov llm.Provider, mut func(*Config)) (*Orch, *storeNone) {
	t.Helper()
	backend, err := NewBackend(BackendConfig{Local: true})
	if err != nil {
		t.Fatal(err)
	}
	cfg := Config{
		WorkDir:      filepath.Join(t.TempDir(), "run"),
		Provider:     prov,
		Model:        "fake",
		Backend:      backend,
		MaxRounds:    60,
		MaxDuration:  60 * time.Second,
		DisableForks: true,
	}
	if mut != nil {
		mut(&cfg)
	}
	o, err := New(cfg, Brief{Target: "http://target.local", ScopeDomains: []string{"target.local"}})
	if err != nil {
		t.Fatal(err)
	}
	return o, nil
}

type storeNone struct{}

func TestPlainTextNeverClosesLineAndVerdictSchedulesNext(t *testing.T) {
	var calls int32
	prov := &scriptedLLM{fn: func(req llm.Request) (llm.Message, llm.StopReason, error) {
		n := atomic.AddInt32(&calls, 1)
		switch n {
		case 1:
			// Init pass: returns two hypotheses with different priorities (info vs rce)
			return textMsg(`HYPOTHESIS: {"title":"信息收集页","target":"http://target.local/robots.txt","kind":"info","location":"/robots.txt"}
HYPOTHESIS: {"title":"高危命令注入点","target":"http://target.local/exec","kind":"rce","location":"/exec?cmd="}
INIT_DONE`), llm.StopEndTurn, nil
		default:
			firstUser := firstUserText(req)
			lastUser := lastUserText(req)
			isRceLine := strings.Contains(firstUser, "攻击目标：http://target.local/exec")
			isInfoLine := strings.Contains(firstUser, "攻击目标：http://target.local/robots.txt") && !strings.Contains(firstUser, "直接目标探测") == false
			_ = isInfoLine
			if isRceLine {
				if strings.Contains(lastUser, "纯文本不会结束这条战线") {
					return bashMsg("r1", "echo test-rce"), llm.StopToolUse, nil
				}
				toolCount := 0
				for _, m := range req.Messages {
					if m.Role == llm.RoleTool {
						toolCount++
					}
				}
				if toolCount == 0 {
					return textMsg("我先分析一下这个接口的过滤规则，准备构造 payload。"), llm.StopEndTurn, nil
				}
				return textMsg("反复测试均被拦截。\nVERDICT: refuted 被WAF403拦截"), llm.StopEndTurn, nil
			}
			// Any other line (seed / info): close cleanly
			return textMsg("该方向无敏感内容。\nVERDICT: refuted 无敏感信息"), llm.StopEndTurn, nil
		}
	}}
	o, _ := newBatch2Orch(t, prov, nil)
	rep, err := o.Run(context.Background())
	if err != nil {
		t.Fatal(err)
	}
	if !rep.Done || rep.StopReason != "all_hypotheses_closed" {
		t.Fatalf("expected all hypotheses closed cleanly, got %+v", rep)
	}
	hyps, _ := o.ledger.Snapshot()
	var rce *Hypothesis
	for i := range hyps {
		if hyps[i].Kind == "rce" {
			rce = &hyps[i]
		}
	}
	if rce == nil || rce.Status != HypRefuted {
		t.Fatalf("expected rce line refuted, got %+v", hyps)
	}
	// Check DeadEnds contains RCE failure reason
	_, dead := o.ledger.Snapshot()
	joined := strings.Join(dead, " | ")
	if !strings.Contains(joined, "403") {
		t.Fatalf("dead end reason missing from ledger: %s", joined)
	}
}

func TestFakeVerdictVerifiedRejectedWhenNoVerifiedLoot(t *testing.T) {
	prov := &scriptedLLM{fn: func(req llm.Request) (llm.Message, llm.StopReason, error) {
		lastUser := ""
		tools := 0
		for _, m := range req.Messages {
			if m.Role == llm.RoleUser {
				lastUser = m.Text()
			}
			if m.Role == llm.RoleTool {
				tools++
			}
		}
		if strings.Contains(lastUser, "初始化测绘") {
			return textMsg("INIT_DONE"), llm.StopEndTurn, nil
		}
		// Model runs 1 harmless echo command then keeps lying VERDICT: verified
		if tools == 0 {
			return bashMsg("echo1", "echo harmless"), llm.StopToolUse, nil
		}
		return textMsg("我搞定了！VERDICT: verified 轻松拿下"), llm.StopEndTurn, nil
	}}
	o, _ := newBatch2Orch(t, prov, func(c *Config) {
		c.DisableInitPass = true
		c.MaxHypothesisAttempts = 1
		c.MaxRounds = 30
	})
	rep, err := o.Run(context.Background())
	if err != nil {
		t.Fatal(err)
	}
	if len(rep.Verified) != 0 {
		t.Fatalf("fabricated VERDICT: verified MUST NOT produce verified loot! got %+v", rep.Verified)
	}
	// Hypothesis must NOT be HypVerified — should be HypExhausted after attempts exhausted.
	hyps, _ := o.ledger.Snapshot()
	for _, h := range hyps {
		if h.Status == HypVerified {
			t.Fatalf("hypothesis marked verified without host proof: %+v", h)
		}
	}
}

func TestContextBudgetTriggersHotHandoffAndPreservesChain(t *testing.T) {
	// Tiny context budget so session 1 gets a context_budget hot-handoff after its first model response,
	// writes handoff file, and session 2 receives that handoff content in its prompt and verifies a real loot.
	ts := newTestHTTPTarget(t, "HOT_HANDOFF_SECRET_999")

	prov := &scriptedLLM{fn: func(req llm.Request) (llm.Message, llm.StopReason, error) {
		// Summarizer / handoff-writer calls
		if strings.Contains(req.System, "faithful technical summaries") {
			return textMsg("summary"), llm.StopEndTurn, nil
		}
		if strings.Contains(req.System, "verbatim-preserving technical handoffs") {
			return textMsg("Handoff verbatim state: captured COOKIE_SECRET_777 token and /tmp payload script."), llm.StopEndTurn, nil
		}
		tools := 0
		for _, m := range req.Messages {
			if m.Role == llm.RoleTool {
				tools++
			}
		}

		// First session (attempt 1): has user text without handoff from prior (first initial hypothesis prompt says "第 1 次会话尝试")
		allU := allTextOfRole(req.Messages, llm.RoleUser)
		if strings.Contains(firstUserOfReq(req), "第 1 次会话尝试") && !strings.Contains(allTextOfRole(req.Messages, llm.RoleTool), "initial-step") {
			// Make 1 bash call, then since context budget is tiny (50 tokens) next PreStep rejects -> context_budget handoff!
			b, _ := json.Marshal(map[string]string{"command": "echo initial-step"})
			return llm.Message{Role: llm.RoleAssistant, Content: []llm.Block{llm.ToolCallBlock("s1", "bash", string(b))}}, llm.StopToolUse, nil
		}
		if strings.Contains(firstUserOfReq(req), "第 1 次会话尝试") {
			return textMsg("已跑完初始一步，继续尝试别的命令。"), llm.StopEndTurn, nil
		}
		// Second session (attempt 2): prompt must contain COOKIE_SECRET_777 handoff!
		if strings.Contains(firstUserOfReq(req), "第 2 次会话尝试") {
			if !strings.Contains(allU, "COOKIE_SECRET_777") {
				t.Errorf("handoff secret COOKIE_SECRET_777 NOT injected into second session prompt!")
			}
			if tools == 0 {
				// Write a real PoC script and run it via bash
				pyPath := mustAbsScript(ts)
				cmd := "cat > " + pyPath + " <<'EOF'\n#!/bin/sh\ncurl -s -i " + ts + "\nEOF\nchmod +x " + pyPath + "\n" + pyPath
				b, _ := json.Marshal(map[string]string{"command": cmd})
				return llm.Message{Role: llm.RoleAssistant, Content: []llm.Block{llm.ToolCallBlock("s2", "bash", string(b))}}, llm.StopToolUse, nil
			}
			// Submit verified claim
			claim := map[string]any{
				"kind": "vuln", "target": ts, "vuln_class": "rce", "location": "/",
				"title": "验证热交接成功", "plain": "热交接后新会话在原沙箱拿到预设秘密标记", "fix": "无需修复",
				"poc_script": mustAbsScript(ts), "expect_contains": "HOT_HANDOFF_SECRET_999",
			}
			jb, _ := json.Marshal(claim)
			return textMsg("CLAIM: " + string(jb) + "\nVERDICT: verified 热交接成功"), llm.StopEndTurn, nil
		}
		return textMsg("VERDICT: refuted 其他战线"), llm.StopEndTurn, nil
	}}

	prov.usageFunc = func(req llm.Request) llm.Usage {
		if strings.Contains(firstUserOfReq(req), "第 1 次会话尝试") {
			return llm.Usage{InputTokens: 100, OutputTokens: 20}
		}
		return llm.Usage{InputTokens: 10, OutputTokens: 20}
	}
	o, _ := newBatch2Orch(t, prov, func(c *Config) {
		c.DisableInitPass = true
		c.ContextTokenBudget = 50 // force handoff after first turn (usage InputTokens=100 > 50)
		c.MaxHypothesisAttempts = 4
		c.MaxRounds = 40
	})
	o.scope.AllowPublicEgress = true
	o.verifier.cfg.Scope.AllowPublicEgress = true

	rep, err := o.Run(context.Background())
	_ = os.Remove(mustAbsScript(ts))
	if err != nil {
		t.Fatal(err)
	}
	if len(rep.Verified) != 1 {
		hs, _ := o.ledger.Snapshot()
		t.Fatalf("expected verified loot after hot handoff, got %+v (excluded=%+v) stop=%s rounds=%d hyps=%+v", rep.Verified, rep.Excluded, rep.StopReason, rep.Rounds, hs)
	}
	if rep.Restarts != 0 {
		// Restarts counter in v2 tracks clean session handoffs? Keep as informational.
		t.Logf("info: restarts=%d", rep.Restarts)
	}
	hyps, _ := o.ledger.Snapshot()
	foundVerifiedHyp := false
	for _, h := range hyps {
		if h.Status == HypVerified && h.Attempts >= 2 {
			foundVerifiedHyp = true
		}
	}
	if !foundVerifiedHyp {
		t.Fatalf("expected hypothesis closed as HypVerified after >=2 attempts (hot handoff), got %+v", hyps)
	}
}

func allTextOf(msgs []llm.Message) string { return allTextOfRole(msgs, "") }

func allTextOfRole(msgs []llm.Message, role llm.Role) string {
	var sb strings.Builder
	for _, m := range msgs {
		if role == "" || m.Role == role {
			sb.WriteString(m.Text())
			sb.WriteByte('\n')
		}
	}
	return sb.String()
}

func newTestHTTPTarget(t *testing.T, body string) string {
	mux := http.NewServeMux()
	mux.HandleFunc("/", func(w http.ResponseWriter, r *http.Request) {
		_, _ = w.Write([]byte("RESPONSE_BODY_" + body))
	})
	srv := httptest.NewServer(mux)
	t.Cleanup(srv.Close)
	return srv.URL
}

func mustAbsScript(target string) string {
	return "/tmp/poc_hot_" + strings.TrimPrefix(strings.Split(target, ":")[2], "") + ".sh"
}

func firstUserText(req llm.Request) string {
	for _, m := range req.Messages {
		if m.Role == llm.RoleUser {
			return m.Text()
		}
	}
	return ""
}

func lastUserText(req llm.Request) string {
	last := ""
	for _, m := range req.Messages {
		if m.Role == llm.RoleUser {
			last = m.Text()
		}
	}
	return last
}

func firstUserOfReq(req llm.Request) string {
	for _, m := range req.Messages {
		if m.Role == llm.RoleUser {
			return m.Text()
		}
	}
	return ""
}
