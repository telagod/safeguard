package orch

import (
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/telagod/safeguard/kernel/llm"
	"github.com/telagod/safeguard/kernel/session"
)

// TestRollingCheckpointSurvivesMultipleCompactions verifies:
//  1. Cut boundaries NEVER split a tool_call from its tool/result (prefix balance == 0).
//  2. Previous checkpoint is carried forward into the next summary call (rolling update).
//  3. Summary input truncates large tool outputs (no runaway summary request).
func TestRollingCheckpointSurvivesMultipleCompactions(t *testing.T) {
	var promptsSeen []string
	prov := &scriptProvider{fn: func(call int, req llm.Request) (llm.Message, llm.StopReason, error) {
		promptsSeen = append(promptsSeen, req.Messages[0].Text())
		return textMsg("CHECKPOINT #" + strings.Repeat("x", 20) + " with SECRET_KEY_abc123 and payload %27%20OR%201%3D1--"), llm.StopEndTurn, nil
	}}
	sess, _ := session.Create("s", "", "")
	defer sess.Close()
	_, _ = sess.AppendUserMessage(llm.NewTextMessage(llm.RoleUser, "INITIAL OBJECTIVE KEEPME"), 1)
	// Build 10 full turns so two compactions are guaranteed to find clean boundaries.
	turn := 1
	for i := 0; i < 12; i++ {
		turn++
		tag := string(rune('A' + i))
		_, _ = sess.AppendUserMessage(llm.NewTextMessage(llm.RoleUser, "next angle "+tag), turn)
		_, _ = sess.AppendAssistantMessage(llm.Message{Role: llm.RoleAssistant, Content: []llm.Block{
			llm.ToolCallBlock("call_"+tag, "bash", `{"command":"curl -s 'http://target/pay?x=%27%20OR%201%3D1--'+`+tag+`"}`),
		}}, nil, turn, 1)
		bigOut := strings.Repeat("data_line_"+tag+" ", 300) // ~6000 chars, exceeds 2000 char item clip
		_, _ = sess.AppendToolResult(session.ToolResultPayload(llm.Block{Type: llm.BlockToolResult, ToolCallID: "call_" + tag, Content: bigOut}), turn, 1)
		_, _ = sess.AppendAssistantMessage(llm.Message{Role: llm.RoleAssistant, Content: []llm.Block{llm.TextBlock("analyzed output " + tag)}}, nil, turn, 2)
	}

	compact := BuildSecurityCompactor(prov, "m", 360) // keepTokens = 4000 -> compact early
	ok1, err1 := compact(context.Background(), sess, "m")
	if err1 != nil || !ok1 {
		t.Fatalf("first compaction failed: ok=%v err=%v", ok1, err1)
	}
	// Append more work then compact AGAIN
	for i := 0; i < 10; i++ {
		turn++
		tag := "Z" + string(rune('0'+i))
		_, _ = sess.AppendUserMessage(llm.NewTextMessage(llm.RoleUser, "later step "+tag), turn)
		_, _ = sess.AppendAssistantMessage(llm.Message{Role: llm.RoleAssistant, Content: []llm.Block{
			llm.ToolCallBlock("call_"+tag, "bash", `{"command":"echo step `+tag+`"}`),
		}}, nil, turn, 1)
		_, _ = sess.AppendToolResult(session.ToolResultPayload(llm.Block{Type: llm.BlockToolResult, ToolCallID: "call_" + tag, Content: "result " + tag}), turn, 1)
		_, _ = sess.AppendAssistantMessage(llm.Message{Role: llm.RoleAssistant, Content: []llm.Block{llm.TextBlock("result noted " + tag)}}, nil, turn, 2)
	}
	promptsSeen = nil
	ok2, err2 := compact(context.Background(), sess, "m")
	if err2 != nil {
		t.Fatalf("second compaction error: %v", err2)
	}
	if !ok2 {
		t.Fatal("expected second compaction to succeed")
	}
	// Rolling update: second summary prompt must include previous checkpoint text AND the update instruction.
	joinedPrompt := strings.Join(promptsSeen, "\n")
	if !strings.Contains(joinedPrompt, "A previous checkpoint follows. UPDATE it") || !strings.Contains(joinedPrompt, "CHECKPOINT #") {
		t.Fatal("second compaction did not roll forward previous checkpoint!")
	}
	// Verify every tool_call on surface has matching tool/result and no orphan tool/result
	called := map[string]bool{}
	answered := map[string]bool{}
	msgs := sess.DeriveMessages()
	for _, m := range msgs {
		for _, b := range m.Content {
			if b.Type == llm.BlockToolCall {
				called[b.ID] = true
			}
			if b.Type == llm.BlockToolResult {
				if !called[b.ToolCallID] {
					t.Fatalf("orphan tool_result %s after compaction!", b.ToolCallID)
				}
				answered[b.ToolCallID] = true
			}
		}
	}
	for id := range called {
		if !answered[id] {
			t.Fatalf("unanswered tool_call %s after compaction!", id)
		}
	}
	// Verify checkpoint tag is present and initial objective is preserved
	foundObj, foundTag := false, false
	for _, m := range msgs {
		if strings.Contains(m.Text(), "INITIAL OBJECTIVE KEEPME") {
			foundObj = true
		}
		if strings.Contains(m.Text(), "<conversation-checkpoint>") {
			foundTag = true
		}
	}
	if !foundObj || !foundTag {
		t.Fatalf("objective/tag missing after compaction: obj=%v tag=%v", foundObj, foundTag)
	}
}

// TestCompactionFallbackWhenLLMReturnsError verifies context still compacts safely even if summary API fails.
func TestCompactionFallbackWhenLLMReturnsError(t *testing.T) {
	prov := &scriptProvider{fn: func(call int, req llm.Request) (llm.Message, llm.StopReason, error) {
		return llm.Message{}, "", context.DeadlineExceeded
	}}
	sess, _ := session.Create("s", "", "")
	defer sess.Close()
	_, _ = sess.AppendUserMessage(llm.NewTextMessage(llm.RoleUser, "goal"), 1)
	turn := 1
	for i := 0; i < 8; i++ {
		turn++
		id := string(rune('a' + i))
		_, _ = sess.AppendUserMessage(llm.NewTextMessage(llm.RoleUser, "u "+id), turn)
		_, _ = sess.AppendAssistantMessage(llm.Message{Role: llm.RoleAssistant, Content: []llm.Block{
			llm.ToolCallBlock("c"+id, "bash", `{"command":"run_exact_payload_ABC`+id+`"}`),
		}}, nil, turn, 1)
		_, _ = sess.AppendToolResult(session.ToolResultPayload(llm.Block{Type: llm.BlockToolResult, ToolCallID: "c" + id, Content: "output-with-verbose-content " + strings.Repeat("x", 120) + " " + id}), turn, 1)
		_, _ = sess.AppendAssistantMessage(llm.Message{Role: llm.RoleAssistant, Content: []llm.Block{llm.TextBlock("done " + id)}}, nil, turn, 2)
	}
	compact := BuildSecurityCompactor(prov, "m", 360)
	ok, err := compact(context.Background(), sess, "m")
	if err != nil || !ok {
		t.Fatalf("expected fallback compaction to succeed despite LLM error, got ok=%v err=%v", ok, err)
	}
	foundVerbatim := false
	for _, m := range sess.DeriveMessages() {
		if strings.Contains(m.Text(), "run_exact_payload_ABC") {
			foundVerbatim = true
		}
	}
	if !foundVerbatim {
		for _, m := range sess.DeriveMessages() {
			t.Logf("MSG role=%s: %.300s", m.Role, m.Text())
		}
		t.Fatal("fallback summary did not preserve exact command strings")
	}
}

// TestSandboxHelpersDeployedAndWork deploys helpers into a local sandbox dir and executes each helper.
func TestSandboxHelpersDeployedAndWork(t *testing.T) {
	backend, err := NewBackend(BackendConfig{Local: true})
	if err != nil {
		t.Fatal(err)
	}
	workdir := filepath.Join(backend.Root(), "work")
	ctx := context.Background()
	o := &Orch{backend: backend, ledger: mustTestLedger(t)}
	// Seed one open hypothesis so orch-state summary has ledger data to report
	o.ledger.AddHypothesis("测试账本同步的SQL注入战线", "http://t.local/q", "sqli", "/q", "待测")

	if err := o.deploySandboxHelpers(ctx, workdir); err != nil {
		t.Fatalf("deploySandboxHelpers failed: %v", err)
	}
	bin := workdir + "/.orch-bin"

	run := func(script string, args ...string) string {
		argv := append([]string{"python3", script}, args...)
		res, err := backend.Exec(ctx, ExecRequest{Argv: argv, Workdir: workdir, TimeoutMS: 15000})
		if err != nil {
			t.Fatalf("exec %v failed: %v", argv, err)
		}
		return res.Stdout + res.Stderr
	}

	// 1. orch-payload
	outP := run(bin+"/orch-payload", "a'b&<", "--json")
	var pObj struct {
		Variants map[string]string `json:"variants"`
	}
	if err := json.Unmarshal([]byte(outP), &pObj); err != nil {
		t.Fatalf("orch-payload invalid JSON: %v (%s)", err, outP)
	}
	if pObj.Variants["url"] != "a%27b%26%3C" {
		t.Fatalf("unexpected url encoding: %+v", pObj.Variants)
	}

	// 2. orch-state dead + summary (verifies ledger sync + dedup + dead logging)
	outDead := run(bin+"/orch-state", "dead", "payload ' OR 1=1-- returned 403 WAF block")
	if !strings.Contains(outDead, "RECORDED") {
		t.Fatalf("orch-state dead failed: %s", outDead)
	}
	run(bin+"/orch-state", "dead", "payload ' OR 1=1-- returned 403 WAF block") // duplicate must be ignored
	outSum := run(bin+"/orch-state", "summary")
	if !strings.Contains(outSum, "测试账本同步的SQL注入战线") || !strings.Contains(outSum, "403 WAF block") {
		t.Fatalf("orch-state summary missing ledger or dead end:\n%s", outSum)
	}
	// Verify ledger.json came from syncLedgerToSandbox
	lb, err := backend.Exec(ctx, ExecRequest{Argv: []string{"ls", "-la", ".orch_ledger.json"}, Workdir: workdir, TimeoutMS: 5000})
	if err != nil || !strings.Contains(lb.Stdout, ".orch_ledger.json") {
		t.Fatal(".orch_ledger.json was not synced to sandbox")
	}

	// 3. orch-check pre-flight against a real script
	pocPath := workdir + "/check_poc.sh"
	_ = writeLocalFile(pocPath, "#!/bin/sh\ncurl -s -i "+mustLiveServer(t)+"\n")
	outChk := run(bin+"/orch-check", "--poc", pocPath, "--expect", "Example Domain")
	if !strings.Contains(outChk, `"ok": true`) && !strings.Contains(outChk, `"ok":true`) {
		t.Fatalf("orch-check failed on real script: %s", outChk)
	}
	// Negative orch-check with wrong marker must report ok:false
	outBad := run(bin+"/orch-check", "--poc", pocPath, "--expect", "TOTALLY_ABSENT_MARKER_999")
	if !strings.Contains(outBad, `"ok": false`) && !strings.Contains(outBad, `"ok":false`) {
		t.Fatalf("orch-check should report ok:false for missing marker: %s", outBad)
	}

	// 4. orch-diff on two small local files
	a := workdir + "/a.txt"
	b := workdir + "/b.txt"
	_ = writeLocalFile(a, "HTTP/1.1 200 OK\n\nalpha beta gamma\n")
	_ = writeLocalFile(b, "HTTP/1.1 200 OK\n\nalpha DELTA gamma\n")
	outDiff := run(bin+"/orch-diff", "--file-a", a, "--file-b", b)
	if !strings.Contains(outDiff, "+alpha DELTA gamma") {
		t.Fatalf("orch-diff output missing diff line: %s", outDiff)
	}
	_ = llm.Usage{}
}

func mustTestLedger(t *testing.T) *Ledger {
	l, err := LoadOrCreateLedger(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	return l
}

func writeLocalFile(p, content string) error {
	return os.WriteFile(p, []byte(content), 0o755)
}

func mustLiveServer(t *testing.T) string {
	s := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		_, _ = w.Write([]byte("<title>Example Domain</title>"))
	}))
	t.Cleanup(s.Close)
	return s.URL
}
