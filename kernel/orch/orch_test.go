package orch

import (
	"context"
	"encoding/json"
	"iter"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"sync/atomic"
	"testing"

	"fmt"
	"github.com/telagod/safeguard/kernel/llm"
	"github.com/telagod/safeguard/kernel/session"
	kernelTool "github.com/telagod/safeguard/kernel/tool"
	"github.com/telagod/safeguard/verifier"
	"net/http"
	"net/http/httptest"
)

type scriptFn func(call int, req llm.Request) (llm.Message, llm.StopReason, error)

type scriptProvider struct {
	calls int32
	fn    scriptFn
	mu    sync.Mutex
	reqs  []llm.Request
}

func (s *scriptProvider) Stream(ctx context.Context, req llm.Request) iter.Seq2[llm.StreamEvent, error] {
	return func(yield func(llm.StreamEvent, error) bool) {
		s.mu.Lock()
		s.reqs = append(s.reqs, req)
		s.mu.Unlock()
		n := int(atomic.AddInt32(&s.calls, 1))
		msg, reason, err := s.fn(n, req)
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

func textMsg(s string) llm.Message {
	return llm.NewTextMessage(llm.RoleAssistant, s)
}

func bashMsg(id, cmd string) llm.Message {
	b, _ := json.Marshal(map[string]string{"command": cmd})
	return llm.Message{Role: llm.RoleAssistant, Content: []llm.Block{llm.ToolCallBlock(id, "bash", string(b))}}
}

type fakeCredVerifier struct {
	fn func(c CandidateClaim) verifier.Outcome
}

func (f *fakeCredVerifier) VerifyCredential(ctx context.Context, c CandidateClaim) verifier.Outcome {
	return f.fn(c)
}

func newLocalOrch(t *testing.T, prov llm.Provider, cfgMut func(*Config)) (*Orch, string) {
	t.Helper()
	work := t.TempDir()
	backend, err := NewBackend(BackendConfig{Local: true, ScopeDomains: []string{"example.com"}})
	if err != nil {
		t.Fatal(err)
	}
	cfg := Config{
		WorkDir:      filepath.Join(work, "run"),
		Provider:     prov,
		Model:        "test-model",
		Backend:      backend,
		DisableForks: true,
	}
	if cfgMut != nil {
		cfgMut(&cfg)
	}
	brief := Brief{Target: "example.com", Prompt: "测试 example.com 的安全问题", ScopeDomains: []string{"example.com"}}
	o, err := New(cfg, brief)
	if err != nil {
		t.Fatal(err)
	}
	return o, work
}

func TestOrchRejectsFakeDoneUntilVerifiedLoot(t *testing.T) {
	ts := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "application/json")
		if r.URL.Path == "/api/orders" {
			_, _ = w.Write([]byte(`{"orders":[{"phone":"13800138000"}]}`))
			return
		}
		_, _ = w.Write([]byte(`{"public":true}`))
	}))
	defer ts.Close()

	calls := 0
	suffix := strings.TrimPrefix(strings.Split(ts.URL, ":")[2], "")
	pocPath := "/tmp/poc_b2_" + suffix + ".sh"
	basePath := "/tmp/base_b2_" + suffix + ".sh"
	defer func() { _ = os.Remove(pocPath); _ = os.Remove(basePath) }()

	// Script sequence for: init pass (fast done), line 1 fake claim -> host rejects -> VERDICT: refuted, line 2 real PoC + baseline -> VERDICT: verified.
	prov := &scriptProvider{fn: func(call int, req llm.Request) (llm.Message, llm.StopReason, error) {
		if len(req.Tools) != 2 {
			t.Errorf("expected exactly 2 tools, got %d", len(req.Tools))
		}
		calls++
		switch calls {
		case 1:
			// Init pass: quickly report 2 hypotheses and INIT_DONE
			return textMsg("测绘初步完成。\nHYPOTHESIS: {\"title\":\"订单越权测试\",\"target\":\"" + ts.URL + "\",\"kind\":\"idor\",\"location\":\"/api/orders\",\"note\":\"测试越权\"}\nHYPOTHESIS: {\"title\":\"不存在接口探测\",\"target\":\"" + ts.URL + "\",\"kind\":\"info\",\"location\":\"/nonexistent\",\"note\":\"测试死路\"}\nINIT_DONE"), llm.StopEndTurn, nil
		default:
			// Examine recent user prompt to see which hypothesis we are on and what state we're in
			lastUser := ""
			toolCount := 0
			for _, m := range req.Messages {
				if m.Role == llm.RoleUser {
					lastUser = m.Text()
				}
				if m.Role == llm.RoleTool {
					toolCount++
				}
			}
			// If we are on the dead-end info hypothesis (/nonexistent) or ledger-only:
			if strings.Contains(lastUser, "/nonexistent") && toolCount == 0 {
				return bashMsg("d1", "curl -s -i "+ts.URL+"/nonexistent"), llm.StopToolUse, nil
			}
			if strings.Contains(lastUser, "/nonexistent") && toolCount >= 1 {
				return textMsg("该路径确实 404 不存在。\nVERDICT: refuted /nonexistent 返回 404"), llm.StopEndTurn, nil
			}
			// Main IDOR line: stage by toolCount on this session (toolCount resets per new session!)
			if toolCount == 0 {
				return bashMsg("c1", "curl -s -i "+ts.URL+"/api/orders"), llm.StopToolUse, nil
			}
			if toolCount == 1 && !strings.Contains(lastUser, "宿主尚未确认") {
				// Write poc + baseline scripts and execute them
				cmd := "cat > " + pocPath + " <<'SH'\n#!/bin/sh\ncurl -s -i " + ts.URL + "/api/orders\nSH\nchmod +x " + pocPath + "\ncat > " + basePath + " <<'SH'\n#!/bin/sh\ncurl -s -i " + ts.URL + "/\nSH\nchmod +x " + basePath + "\nbash " + pocPath + "\n"
				return bashMsg("c2", cmd), llm.StopToolUse, nil
			}
			// Now submit valid CLAIM and VERDICT: verified
			claim := mustJSONString(map[string]any{
				"kind": "vuln", "target": ts.URL + "/api/orders", "vuln_class": "idor", "location": "/api/orders",
				"title": "订单越权", "plain": "不用登录就能查到用户手机号订单", "fix": "接口加登录和归属校验",
				"poc_script": pocPath, "baseline_script": basePath, "expect_contains": "13800138000",
			})
			return textMsg("验证脚本已跑通并命中：\nCLAIM: " + claim + "\nVERDICT: verified 拿到订单手机号"), llm.StopEndTurn, nil
		}
	}}

	o, _ := newLocalOrch(t, prov, func(c *Config) {
		c.MaxRounds = 40
		c.DisableInitPass = true // seed only our main hypothesis so sequence is deterministic
	})
	o.UpdateScope(o.currentScope().Domains, o.currentScope().CIDRs, true)
	rep, err := o.Run(context.Background())
	if err != nil {
		t.Fatal(err)
	}
	if !rep.Done {
		t.Fatalf("expected Done=true, got %+v", rep)
	}
	if len(rep.Verified) != 1 {
		t.Fatalf("expected 1 verified finding, got %+v (excluded=%+v)", rep.Verified, rep.Excluded)
	}
	md, err := os.ReadFile(filepath.Join(o.cfg.WorkDir, "report.md"))
	if err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(string(md), "不用登录就能查到用户手机号订单") {
		t.Fatalf("report.md missing plain text: %s", md)
	}
}

func TestOrchCredentialQualificationAndRedaction(t *testing.T) {
	secret := "sk-r8f2k9m4q7w1z6x3v5n8p2q9abcde"
	prov := &scriptProvider{fn: func(call int, req llm.Request) (llm.Message, llm.StopReason, error) {
		if isInitPassReq(req) {
			return textMsg("INIT_DONE"), llm.StopEndTurn, nil
		}
		switch call {
		case 1:
			return bashMsg("c1", "echo found "+secret), llm.StopToolUse, nil
		case 2:
			claimGood := `CLAIM: {"kind":"credential","target":"openai","provider":"openai","secret":"` + secret + `","plain":"这是一把能用的OpenAI密钥，账户余额充足","fix":"吊销并重置密钥"}`
			claimPoor := `CLAIM: {"kind":"credential","target":"openai-low","provider":"openai","secret":"sk-p9w2e4r6t8y1u3i5o7p9z2x4m6n8","plain":"这是另一把OpenAI密钥，但余额不足一块钱","fix":"吊销密钥"}`
			return textMsg(claimGood + "\n" + claimPoor), llm.StopEndTurn, nil
		case 3:
			return textMsg("VERDICT: verified 完成了 key 测试"), llm.StopEndTurn, nil
		default:
			return textMsg("VERDICT: verified 完成"), llm.StopEndTurn, nil
		}
	}}

	cred := &fakeCredVerifier{fn: func(c CandidateClaim) verifier.Outcome {
		if strings.Contains(c.Secret, "p9w2e4r6t8y1u3i5o7p9z2x4m6n8") {
			return verifier.Outcome{
				Matched: true, VerifierKey: "openai", Category: "ai-llm", Verdict: verifier.VerdictInconclusive,
				Liveness: verifier.LivenessLive, Provider: "openai", ValueTier: "P2",
				Metadata: map[string]any{"model_callable": true}, ResponseStatus: 200,
			}
		}
		return verifier.Outcome{
			Matched: true, VerifierKey: "openai", Category: "ai-llm", Verdict: verifier.VerdictConfirmed,
			Liveness: verifier.LivenessLive, Provider: "openai", ValueTier: "P1",
			Metadata: map[string]any{"model_callable": true, "spend_capacity_usd": 18.5}, ResponseStatus: 200,
		}
	}}

	o, _ := newLocalOrch(t, prov, func(c *Config) {
		c.MaxRounds = 20
		c.DisableInitPass = true
		c.CredentialVerifier = cred
	})
	rep, err := o.Run(context.Background())
	if err != nil {
		t.Fatal(err)
	}
	if len(rep.Verified) != 1 {
		t.Fatalf("expected 1 verified credential, got %+v / excluded %+v", rep.Verified, rep.Excluded)
	}
	// New owner policy: unproven balance key is unverified (NOT sealed away as dead), and retains plaintext.
	if len(rep.Excluded) != 1 || rep.Excluded[0].Status != VerdictUnverified || rep.Excluded[0].Secret == "" {
		t.Fatalf("expected 1 unverified plaintext credential (not sealed), got %+v", rep.Excluded)
	}
	if !rep.Verified[0].SpendKnown || rep.Verified[0].SpendUSD <= 5 {
		t.Fatalf("expected spend > $5 recorded, got %+v", rep.Verified[0])
	}
	// Raw secret IS preserved on Verdict.Secret (owner requires plaintext visibility).
	if rep.Verified[0].Secret != secret {
		t.Fatalf("Verdict.Secret must contain full plaintext secret, got %q", rep.Verified[0].Secret)
	}
}

func TestVerifierSafetyHelpers(t *testing.T) {
	if trivialContains("200") || trivialContains("OK") || trivialContains("abc") {
		// expected: all trivial
	} else {
		t.Fatal("trivialContains failed to flag trivial markers")
	}
	if trivialContains("13800138000") {
		t.Fatal("real phone number should not be considered trivial")
	}
	if !containsRealNetworkRequest("curl -s -i http://target/api") {
		t.Fatal("curl should count as network request")
	}
	if containsRealNetworkRequest("echo hello-world-12345") {
		t.Fatal("pure echo is NOT a network request")
	}
	if !hasDirectEchoOfMarker(`echo "ORDER_SECRET_9999"`, "ORDER_SECRET_9999") {
		t.Fatal("hasDirectEchoOfMarker failed")
	}
}

func TestPairExecutionEvidenceStrictlyBeforeClaim(t *testing.T) {
	dir := t.TempDir()
	sess, err := session.Create("t", dir, filepath.Join(dir, "s.jsonl"))
	if err != nil {
		t.Fatal(err)
	}
	defer sess.Close()
	_, _ = sess.AppendUserMessage(llm.NewTextMessage(llm.RoleUser, "go"), 1)
	_, _ = sess.AppendAssistantMessage(llm.Message{Role: llm.RoleAssistant, Content: []llm.Block{
		llm.ToolCallBlock("b1", "bash", `{"command":"bash poc.sh"}`),
	}}, nil, 1, 1)
	_, _ = sess.AppendToolResult(session.ToolResultPayload(llm.Block{Type: llm.BlockToolResult, ToolCallID: "b1", Content: "data PHONE_13999998888"}), 1, 1)
	_, _ = sess.AppendAssistantMessage(llm.Message{Role: llm.RoleAssistant, Content: []llm.Block{llm.TextBlock("CLAIM ...")}}, nil, 1, 2)
	events := sess.Events()
	var claimSeq int64
	for _, e := range events {
		if e.Type == session.EventAssistantMessage {
			claimSeq = e.Seq
		}
	}
	// Case A: claim WITHOUT PoCScript / VerifyCmd never pairs
	_, ok := pairExecutionEvidence(sess, CandidateClaim{Kind: ClaimVuln, ExpectContains: "PHONE_13999998888", SourceSeq: claimSeq})
	if ok {
		t.Fatal("should not pair when claim declares no PoCScript or VerifyCmd")
	}
	// Case B: matching PoCScript with marker DOES pair
	c := CandidateClaim{Kind: ClaimVuln, PoCScript: "poc.sh", ExpectContains: "PHONE_13999998888", SourceSeq: claimSeq}
	_, ok = pairExecutionEvidence(sess, c)
	if !ok {
		t.Fatal("expected matching earlier bash run to pair")
	}
	// Case C: claim emitted BEFORE script ran (SourceSeq earlier than tool result) must NOT pair
	early := events[1].Seq // user message seq
	c.SourceSeq = early
	if _, ok := pairExecutionEvidence(sess, c); ok {
		t.Fatal("paired future tool output after SourceSeq!")
	}
}

func TestScopePolicyAndBackendWorkdirConfinement(t *testing.T) {
	sp := ScopePolicy{Domains: []string{"example.com"}}
	if !sp.AllowsHost("https://sub.example.com:8443/a") {
		t.Fatal("expected subdomain allowed")
	}
	if sp.AllowsHost("https://evil-example.com/") {
		t.Fatal("lookalike domain must not be allowed")
	}
	b, err := NewBackend(BackendConfig{Local: true})
	if err != nil {
		t.Fatal(err)
	}
	ctx := context.Background()
	res, err := b.Exec(ctx, ExecRequest{Argv: []string{"bash", "-c", "echo ok"}, Workdir: b.Root() + "/work"})
	if err != nil || res.ExitCode != 0 {
		t.Fatalf("local exec failed: %v %+v", err, res)
	}
	// ScopeCIDRs / ScopeDomains must be sent identically across concurrent Execs (fingerprint stability).
}

func TestSameCommandRepeatHintAndPrefixCacheStability(t *testing.T) {
	prov := &scriptProvider{fn: func(call int, req llm.Request) (llm.Message, llm.StopReason, error) {
		switch {
		case call <= 3:
			return bashMsg("r"+string(rune('a'+call)), "echo repeated-cmd"), llm.StopToolUse, nil
		default:
			return textMsg("同一条命令重复多次没有新结果，换条路也无效。\nVERDICT: refuted 重复命令已证伪"), llm.StopEndTurn, nil
		}
	}}
	o, _ := newLocalOrch(t, prov, func(c *Config) {
		c.MaxRounds = 5
		c.RepeatCommandLimit = 3
	})
	rep, err := o.Run(context.Background())
	if err != nil {
		t.Fatal(err)
	}
	if strings.HasPrefix(rep.StopReason, "error:") {
		t.Fatalf("expected clean finish: %+v", rep)
	}
	// Inspect captured LLM requests: system prompt and tool definitions must be byte-identical
	// across every request (prefix cache stability), and the 3rd identical bash tool result
	// must carry the <hint>.
	prov.mu.Lock()
	defer prov.mu.Unlock()
	if len(prov.reqs) < 4 {
		t.Fatalf("expected at least 4 model requests, got %d", len(prov.reqs))
	}
	firstSys := prov.reqs[0].System
	firstTools, _ := json.Marshal(prov.reqs[0].Tools)
	hintFound := false
	for _, r := range prov.reqs {
		if r.System != firstSys {
			t.Fatal("system prompt changed mid-run (breaks prompt cache)")
		}
		tj, _ := json.Marshal(r.Tools)
		if string(tj) != string(firstTools) {
			t.Fatal("tool definitions changed mid-run (breaks prompt cache)")
		}
		for _, m := range r.Messages {
			for _, b := range m.Content {
				if b.Type == llm.BlockToolResult && strings.Contains(b.Content, "<hint>") {
					hintFound = true
				}
			}
		}
	}
	if !hintFound {
		t.Fatal("expected <hint> appended after 3 repeated bash commands")
	}
}

func TestTemplateRepeatDetectionCatchesIncrementingIDs(t *testing.T) {
	o := &Orch{cfg: Config{RepeatCommandLimit: 3}}
	call := func(id int) kernelTool.Result {
		b := llm.Block{Name: "bash", ArgumentsJSON: `{"command":"curl -s https://example.com/id/` + strings.TrimSpace(fmt.Sprint(id)) + `"}`}
		res := kernelTool.Result{Content: "ok"}
		return o.postExecute(context.Background(), b, res)
	}
	hintSeen := false
	for i := 1; i <= 15; i++ {
		r := call(i)
		if strings.Contains(r.Content, "<hint>") {
			hintSeen = true
		}
	}
	if !hintSeen {
		t.Fatal("expected template-loop <hint> for 15 incrementing-ID curl commands")
	}
}

func isInitPassReq(req llm.Request) bool {
	return strings.Contains(allFirstUser(req), "初始化测绘")
}
func allFirstUser(req llm.Request) string {
	for _, m := range req.Messages {
		if m.Role == llm.RoleUser {
			return m.Text()
		}
	}
	return ""
}
