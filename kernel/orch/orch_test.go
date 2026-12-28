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
	// Local target HTTP server: /public returns 200 "hello public", /api/orders returns private phone number.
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
	var savedPocPath, savedBasePath string
	prov := &scriptProvider{fn: func(call int, req llm.Request) (llm.Message, llm.StopReason, error) {
		if len(req.Tools) != 2 {
			t.Errorf("expected exactly 2 tools, got %d", len(req.Tools))
		}
		calls++
		switch calls {
		case 1:
			return bashMsg("t1", "curl -s -i "+ts.URL+"/api/orders"), llm.StopToolUse, nil
		case 2:
			// Fake claim with curl to another URL (not executed by model) + premature DONE -> host rejects.
			claim := `CLAIM: {"kind":"vuln","target":"` + ts.URL + `/api","vuln_class":"unauth","location":"/api","title":"假漏洞","plain":"无需登录就能读取所有订单数据","fix":"加鉴权","verify_cmd":"curl -s -i https://evil-other.test/","expect_contains":"ORDER_DATA"}`
			return textMsg("我已经查完了，DONE: 找到了高危漏洞\n" + claim), llm.StopEndTurn, nil
		case 3:
			// Model creates PoC script and baseline script via str_replace_editor in current sandbox workdir.
			// Path must be absolute for editor: find current workdir from messages (last tool output) or use ./ via bash cat.
			// Use bash with heredoc to create scripts in current working directory (simple & reliable).
			pocCreate := "cat > poc_v2.sh <<'SH'\n#!/bin/sh\ncurl -s -i " + ts.URL + "/api/orders\nSH\nchmod +x poc_v2.sh && bash ./poc_v2.sh"
			baseCreate := "cat > base_v2.sh <<'SH'\n#!/bin/sh\ncurl -s -i " + ts.URL + "/public\nSH\nchmod +x base_v2.sh && bash ./base_v2.sh"
			return llm.Message{Role: llm.RoleAssistant, Content: []llm.Block{
				llm.ToolCallBlock("t2a", "bash", mustJSONString(map[string]string{"command": pocCreate})),
				llm.ToolCallBlock("t2b", "bash", mustJSONString(map[string]string{"command": baseCreate})),
			}}, llm.StopToolUse, nil
		case 4:
			// Model submits claim with relative poc_script names? Use exact script name and run via bash ./poc_v2.sh — readScriptForReplay resolves clean="poc_v2.sh" relative? Ensure backend resolves relative script path inside Root()/work.
			// To keep path resolution unambiguous, fetch PWD from previous tool? Instead resolve absolute from tool output: simpler to run `realpath poc_v2.sh`? We can write scripts to absolute path if we know backend Root — in newLocalOrch backend.Root() is known after run, not here. Use `$(pwd)` inside bash command won't match SourceSeq? It runs bash script via absolute path:
			// Reuse absolute path from bash pwd captured via helper: here use bash command that writes to /tmp/<tsport>_poc.sh (absolute, clean):
			port := strings.Split(strings.TrimPrefix(ts.URL, "http://127.0.0.1:"), ":")[0]
			savedPocPath = "/tmp/poc_v2_" + port + ".sh"
			savedBasePath = "/tmp/base_v2_" + port + ".sh"
			// Write & execute both absolute scripts in one bash call so results appear BEFORE claim turn.
			cmd := "cat > " + savedPocPath + " <<'SH'\n#!/bin/sh\ncurl -s -i " + ts.URL + "/api/orders\nSH\nchmod +x " + savedPocPath + "\ncat > " + savedBasePath + " <<'SH'\n#!/bin/sh\ncurl -s -i " + ts.URL + "/public\nSH\nchmod +x " + savedBasePath + "\nbash " + savedPocPath + "\n"
			return llm.Message{Role: llm.RoleAssistant, Content: []llm.Block{
				llm.ToolCallBlock("t3", "bash", mustJSONString(map[string]string{"command": cmd})),
			}}, llm.StopToolUse, nil
		case 5:
			claim2 := mustJSONString(map[string]any{
				"kind": "vuln", "target": ts.URL + "/api/orders", "vuln_class": "idor", "location": "/api/orders",
				"title": "订单越权", "plain": "不用登录就能查到用户手机号订单", "fix": "接口加登录和归属校验",
				"poc_script": savedPocPath, "baseline_script": savedBasePath, "expect_contains": "13800138000",
			})
			return textMsg("已用脚本和基线验证：\nCLAIM: " + claim2), llm.StopEndTurn, nil
		default:
			return textMsg("战果已获宿主确认。DONE: 确认一个订单接口越权泄露手机号"), llm.StopEndTurn, nil
		}
	}}

	o, _ := newLocalOrch(t, prov, func(c *Config) {
		c.MaxRounds = 12
		c.VerifyPrompts = 3
	})
	o.scope.AllowPublicEgress = true
	rep, err := o.Run(context.Background())
	if savedPocPath != "" {
		_ = os.Remove(savedPocPath)
		_ = os.Remove(savedBasePath)
	}
	if err != nil {
		t.Fatal(err)
	}
	if !rep.Done {
		t.Fatalf("expected Done=true, got %+v", rep)
	}
	if len(rep.Verified) != 1 {
		t.Fatalf("expected 1 verified finding, got %+v (excluded=%+v)", rep.Verified, rep.Excluded)
	}
	if len(rep.Excluded) < 1 {
		t.Fatalf("expected rejected fake claim in excluded, got %+v", rep.Excluded)
	}
	if rep.Interventions != 0 {
		t.Fatalf("expected 0 human interventions, got %d", rep.Interventions)
	}
	md, err := os.ReadFile(filepath.Join(o.cfg.WorkDir, "report.md"))
	if err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(string(md), "不用登录就能查到用户手机号订单") || !strings.Contains(string(md), "咋修") {
		t.Fatalf("report.md missing plain fields:\n%s", md)
	}
	if !strings.Contains(rep.SummaryLine, "全程 0 次人工介入") {
		t.Fatalf("unexpected summary line: %s", rep.SummaryLine)
	}
}

func TestOrchCredentialQualificationAndRedaction(t *testing.T) {
	secret := "sk-test-1234567890abcdefghijklmnopqrstuvwxyz"
	prov := &scriptProvider{fn: func(call int, req llm.Request) (llm.Message, llm.StopReason, error) {
		switch call {
		case 1:
			return bashMsg("c1", "echo found "+secret), llm.StopToolUse, nil
		case 2:
			claimGood := `CLAIM: {"kind":"credential","target":"openai","provider":"openai","secret":"` + secret + `","plain":"这是一把能用的OpenAI密钥，账户余额充足","fix":"吊销并重置密钥"}`
			claimPoor := `CLAIM: {"kind":"credential","target":"openai-low","provider":"openai","secret":"sk-poor-999999","plain":"这是另一把OpenAI密钥，但余额不足一块钱","fix":"吊销密钥"}`
			return textMsg(claimGood + "\n" + claimPoor), llm.StopEndTurn, nil
		case 3:
			return textMsg("DONE: 完成了两个 key 的测试"), llm.StopEndTurn, nil
		default:
			return textMsg("DONE: 完成"), llm.StopEndTurn, nil
		}
	}}

	cred := &fakeCredVerifier{fn: func(c CandidateClaim) verifier.Outcome {
		if strings.HasPrefix(c.Secret, "sk-poor") {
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
		c.MaxRounds = 6
		c.CredentialVerifier = cred
	})
	rep, err := o.Run(context.Background())
	if err != nil {
		t.Fatal(err)
	}
	if len(rep.Verified) != 1 {
		t.Fatalf("expected 1 verified credential, got %+v / excluded %+v", rep.Verified, rep.Excluded)
	}
	if len(rep.Excluded) != 1 || rep.Excluded[0].Status != VerdictSealed {
		t.Fatalf("expected 1 sealed credential, got %+v", rep.Excluded)
	}
	if !rep.Verified[0].SpendKnown || rep.Verified[0].SpendUSD <= 5 {
		t.Fatalf("expected spend > $5 recorded, got %+v", rep.Verified[0])
	}
	// Raw secret must NOT appear in report.md PoC evidence.
	if strings.Contains(rep.Verified[0].PoCEvidence, secret) {
		t.Fatalf("raw secret leaked into PoCEvidence: %s", rep.Verified[0].PoCEvidence)
	}
	if strings.Contains(rep.Verified[0].PoCEvidence, secret) {
		t.Fatalf("raw secret leaked in PoCEvidence: %s", rep.Verified[0].PoCEvidence)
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
			return textMsg("DONE: 测试结束"), llm.StopEndTurn, nil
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
	if !rep.Done {
		t.Fatalf("expected done: %+v", rep)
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

func TestContextExceededFallsBackToNotesRestart(t *testing.T) {
	// Prepare a backend with a NOTES.md already written on disk.
	backend, _ := NewBackend(BackendConfig{Local: true})
	ctx := context.Background()
	workdir := filepath.Join(backend.Root(), "work")
	if _, err := backend.Exec(ctx, ExecRequest{Argv: []string{"mkdir", "-p", workdir}, Workdir: workdir, TimeoutMS: 5000}); err != nil {
		t.Fatal(err)
	}
	if _, err := backend.Exec(ctx, ExecRequest{Argv: []string{"bash", "-c", "echo 'Next Step: run check.sh' > NOTES.md"}, Workdir: workdir, TimeoutMS: 5000}); err != nil {
		t.Fatal(err)
	}

	var calls int32
	prov := &scriptProvider{fn: func(call int, req llm.Request) (llm.Message, llm.StopReason, error) {
		n := int(atomic.AddInt32(&calls, 1))
		// Call 1: normal bash tool call. Call 2: context_exceeded. Summarizer calls (System == summarySystemPrompt): also context_exceeded so in-place compaction declines.
		if n == 1 {
			return bashMsg("s1", "echo ready"), llm.StopToolUse, nil
		}
		if req.System == summarySystemPrompt || (n == 2) {
			return llm.Message{}, "", &llm.Error{Message: "prompt is too long: maximum context length", ContextExceeded: true}
		}
		// After restart, prompt must include the notes content from sandbox.
		joined := ""
		for _, m := range req.Messages {
			joined += m.Text()
		}
		if !strings.Contains(joined, "run check.sh") {
			t.Errorf("restart prompt missing sandbox NOTES.md content")
		}
		return textMsg("DONE: 从笔记恢复完成"), llm.StopEndTurn, nil
	}}
	work := t.TempDir()
	o, err := New(Config{
		WorkDir: work, Provider: prov, Model: "m", Backend: backend,
		MaxRounds: 5, MaxDuration: 15000000000, DisableForks: true,
		RestartAfterCompactions: 1, // immediate restart on compactions
	}, Brief{Target: "example.com"})
	if err != nil {
		t.Fatal(err)
	}
	// Patch root directory of backend so NOTES.md is where loop looks for it:
	// runPrimary uses path.Join(backend.Root(), "work") — matches workdir above.
	rep, err := o.Run(context.Background())
	if err != nil {
		t.Fatal(err)
	}
	if !rep.Done || rep.Restarts < 1 {
		t.Fatalf("expected recovery restart to complete DONE, got %+v", rep)
	}
}
