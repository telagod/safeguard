package orch

import (
	"context"
	"fmt"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/telagod/safeguard/kernel/llm"
	"github.com/telagod/safeguard/kernel/session"
	"github.com/telagod/safeguard/verifier"
)

func startLocalMarkerServer(t *testing.T, marker string) string {
	t.Helper()
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		fmt.Fprint(w, "body:"+marker)
	}))
	t.Cleanup(srv.Close)
	return srv.URL
}

// TestInitPassVerifiesClaims: a CLAIM emitted during the initial recon pass
// must be verified (the cursor used to advance before verification, skipping it).
func TestInitPassVerifiesClaims(t *testing.T) {
	secret := "sk-InitPassClaim1234567890abcdef"
	credCalled := int32(0)
	cred := &fakeCredVerifier{fn: func(c CandidateClaim) verifier.Outcome {
		credCalled++
		return verifier.Outcome{
			Matched: true, VerifierKey: "openai", Category: "ai-llm", Verdict: verifier.VerdictConfirmed,
			Liveness: verifier.LivenessLive, Provider: "openai", ValueTier: "P1",
			Metadata: map[string]any{"model_callable": true, "spend_capacity_usd": 20.0}, ResponseStatus: 200,
		}
	}}
	prov := &scriptProvider{fn: func(call int, req llm.Request) (llm.Message, llm.StopReason, error) {
		if isInitPassReq(req) {
			claim := `CLAIM: {"kind":"credential","target":"openai","provider":"openai","secret":"` + secret + `","plain":"初始化阶段发现一把可用的 OpenAI 密钥","fix":"吊销并轮换"}`
			return textMsg("发现泄露密钥。\n" + claim + "\nINIT_DONE"), llm.StopEndTurn, nil
		}
		return textMsg("VERDICT: refuted 无其他发现"), llm.StopEndTurn, nil
	}}
	o, _ := newLocalOrch(t, prov, func(c *Config) {
		c.MaxRounds = 6
		c.CredentialVerifier = cred
	})
	rep, err := o.Run(context.Background())
	if err != nil {
		t.Fatal(err)
	}
	if len(rep.Verified) != 1 || rep.Verified[0].Status != VerdictVerified {
		t.Fatalf("init-pass credential claim was not verified: verified=%+v excluded=%+v stop=%s", rep.Verified, rep.Excluded, rep.StopReason)
	}
	if credCalled == 0 {
		t.Fatal("credential verifier was never called for the init-pass CLAIM")
	}
}

// TestReopenActiveHypothesesOnRestart: a crashed run leaves a hypothesis
// "active"; restarting must put it back to "open" so the scheduler can pick it.
func TestReopenActiveHypothesesOnRestart(t *testing.T) {
	dir := t.TempDir()
	l, err := LoadOrCreateLedger(dir)
	if err != nil {
		t.Fatal(err)
	}
	h, _ := l.AddHypothesis("卡在中途的战线", "http://a.test/x", "sqli", "/x", "")
	l.Mutate(h.ID, func(h *Hypothesis) { h.Status = HypActive })
	l2, err := LoadOrCreateLedger(dir)
	if err != nil {
		t.Fatal(err)
	}
	if got := l2.Get(h.ID); got == nil || got.Status != HypActive {
		t.Fatalf("expected persisted active status before reopen, got %+v", got)
	}
	n := l2.ReopenActive()
	if n != 1 {
		t.Fatalf("expected 1 reopened hypothesis, got %d", n)
	}
	if next := l2.NextOpen(3); next == nil || next.ID != h.ID {
		t.Fatalf("expected reopened hypothesis to be selectable by NextOpen, got %+v", next)
	}
}

// TestResumeRoundKeepsMaxRoundsBudget: replaying a journal must carry the
// highest round number forward so a restarted run does not reset its budget.
func TestResumeRoundKeepsMaxRoundsBudget(t *testing.T) {
	dir := t.TempDir()
	jpath := filepath.Join(dir, "run.jsonl")
	j, err := OpenJournal(jpath)
	if err != nil {
		t.Fatal(err)
	}
	for r := 1; r <= 7; r++ {
		_, _ = j.Append(JRoundStart, roundStartData{Round: r})
		_, _ = j.Append(JRoundEnd, roundStartData{Round: r})
	}
	_ = j.Close()

	backend, _ := NewBackend(BackendConfig{Local: true})
	prov := &scriptProvider{fn: func(call int, req llm.Request) (llm.Message, llm.StopReason, error) {
		return textMsg("VERDICT: refuted 红线"), llm.StopEndTurn, nil
	}}
	o, err := New(Config{
		WorkDir: dir, Provider: prov, Model: "m", Backend: backend,
		DisableInitPass: true, DisableForks: true, MaxRounds: 10,
	}, Brief{Target: "example.com"})
	if err != nil {
		t.Fatal(err)
	}
	defer o.Close()
	if o.resumeRound != 7 {
		t.Fatalf("expected resumeRound=7 from journal replay, got %d", o.resumeRound)
	}
	// Run can only spend 3 more rounds (10 - 7) before stopping on max_rounds.
	rep, err := o.Run(context.Background())
	if err != nil {
		t.Fatal(err)
	}
	if rep.Rounds > 10 {
		t.Fatalf("resumed run exceeded MaxRounds=10: rounds=%d stop=%s", rep.Rounds, rep.StopReason)
	}
}

// TestBaselineTimeoutIsUnverified: a baseline script that times out must NOT
// let the claim pass (previously a timed-out baseline was treated as "no marker").
func TestBaselineTimeoutIsUnverified(t *testing.T) {
	work := t.TempDir()
	backend, _ := NewBackend(BackendConfig{Local: true, RootDir: work})
	ctx := context.Background()
	// A tiny target response served by a file? Use a script that prints a marker
	// from a local HTTP fetch is heavy; reuse curl to localhost httptest-like static
	// server via python is simpler: use a bash script with curl to a data URL is not
	// network-local. Instead: PoC uses python3 http.server? Keep it simple: PoC script
	// curls a local server started by the test.
	srv := startLocalMarkerServer(t, "REAL_MARKER_XYZ")
	ap := true
	o, err := New(Config{
		WorkDir: filepath.Join(work, "run"),
		Provider: &scriptProvider{fn: func(call int, req llm.Request) (llm.Message, llm.StopReason, error) {
			return textMsg("ok"), llm.StopEndTurn, nil
		}},
		Model: "m", Backend: backend, DisableForks: true, DisableInitPass: true,
	}, Brief{Target: srv, AllowPublicEgress: &ap})
	if err != nil {
		t.Fatal(err)
	}
	defer o.Close()
	o.verifier.cfg.ReplayTimeoutMS = 1200

	sessDir := t.TempDir()
	pocPath := filepath.Join(sessDir, "poc.sh")
	pocBody := "#!/bin/bash\ncurl -s '" + srv + "/data'\n"
	_ = os.WriteFile(pocPath, []byte(pocBody), 0o755)
	basePath := filepath.Join(sessDir, "base.sh")
	_ = os.WriteFile(basePath, []byte("#!/bin/bash\nsleep 8\ncurl -s '"+srv+"/data'\n"), 0o755)

	sess, _ := session.Create("s", sessDir, filepath.Join(sessDir, "s.jsonl"))
	_, _ = sess.AppendUserMessage(llm.NewTextMessage(llm.RoleUser, "go"), 1)
	_, _ = sess.AppendAssistantMessage(llm.Message{Role: llm.RoleAssistant, Content: []llm.Block{
		llm.ToolCallBlock("c1", "bash", mustJSONString(map[string]string{"command": "bash " + pocPath})),
	}}, nil, 1, 1)
	res, _ := backend.Exec(ctx, ExecRequest{Argv: []string{"bash", pocPath}, Workdir: sessDir, TimeoutMS: 5000})
	out := ""
	if res != nil {
		out = res.Stdout
	}
	_, _ = sess.AppendToolResult(session.ToolResultPayload(llm.Block{Type: llm.BlockToolResult, ToolCallID: "c1", Content: out}), 1, 1)
	ev, _ := sess.AppendAssistantMessage(llm.Message{Role: llm.RoleAssistant, Content: []llm.Block{llm.TextBlock("claim")}}, nil, 1, 2)
	vds := o.verifier.VerifyAll(ctx, []CandidateClaim{{
		Kind: ClaimVuln, Target: srv + "/data", VulnClass: "idor", Location: "/data",
		Title: "越权读取", Plain: "不带登录态也能读到受保护数据内容",
		Fix: "加鉴权", PoCScript: pocPath, BaselineScript: basePath,
		ExpectContains: "REAL_MARKER_XYZ", SourceSeq: ev.Seq,
	}}, sess)
	if len(vds) != 1 || vds[0].Status != VerdictUnverified {
		t.Fatalf("baseline timeout must be Unverified, got %+v", vds)
	}
	if !strings.Contains(vds[0].Reason, "超时") {
		t.Fatalf("expected timeout reason, got %q", vds[0].Reason)
	}
}

// TestSummaryLineMentionsStopReason: non-done reports must state why they stopped.
func TestSummaryLineMentionsStopReason(t *testing.T) {
	line := SummaryLine(Report{StopReason: "timeout", Done: false, Rounds: 5})
	if !strings.Contains(line, "timeout") {
		t.Fatalf("expected stop reason in summary, got %q", line)
	}
	done := SummaryLine(Report{StopReason: "all_hypotheses_closed", Done: true, Rounds: 5})
	if strings.Contains(done, "all_hypotheses_closed") {
		t.Fatalf("done report should not show stop reason, got %q", done)
	}
}

// TestReportFilesArePrivate: report.md and open_leads.md must be 0600.
func TestReportFilesArePrivate(t *testing.T) {
	prov := &scriptProvider{fn: func(call int, req llm.Request) (llm.Message, llm.StopReason, error) {
		return textMsg("VERDICT: refuted 无发现"), llm.StopEndTurn, nil
	}}
	o, _ := newLocalOrch(t, prov, func(c *Config) {
		c.MaxRounds = 3
		c.DisableInitPass = true
	})
	if _, err := o.Run(context.Background()); err != nil {
		t.Fatal(err)
	}
	for _, name := range []string{"report.md", "open_leads.md"} {
		fi, err := os.Stat(filepath.Join(o.cfg.WorkDir, name))
		if err != nil {
			t.Fatalf("missing %s: %v", name, err)
		}
		if perm := fi.Mode().Perm(); perm != 0o600 {
			t.Fatalf("%s mode = %o, want 600", name, perm)
		}
	}
}

// TestForkNotesInjectedIntoNextHypothesis: results of a host-spawned scout
// must reach the model in the next hypothesis prompt.
func TestForkNotesInjectedIntoNextHypothesis(t *testing.T) {
	var seenNotes int32
	prov := &scriptProvider{fn: func(call int, req llm.Request) (llm.Message, llm.StopReason, error) {
		if strings.Contains(req.System, "reconnaissance scout") {
			turns := 0
			for _, m := range req.Messages {
				if m.Role == llm.RoleTool {
					turns++
				}
			}
			if turns == 0 {
				return bashMsg("scout1", "echo scout-ok"), llm.StopToolUse, nil
			}
			return textMsg("侦察结论：api.example.com 开放 8080，标题 Admin"), llm.StopEndTurn, nil
		}
		for _, m := range req.Messages {
			if m.Role == llm.RoleUser && strings.Contains(m.Text(), "宿主侦察支线结果汇总") && strings.Contains(m.Text(), "开放 8080") {
				seenNotes++
			}
		}
		return textMsg("VERDICT: refuted 侦察完成"), llm.StopEndTurn, nil
	}}
	o, _ := newLocalOrch(t, prov, func(c *Config) {
		c.MaxRounds = 4
		c.DisableInitPass = true
		c.DisableForks = false
		c.ForkMaxConcurrent = 2
		c.ForkTimeout = 10 * time.Second
	})
	if !o.SpawnFork("查一下 api.example.com 端口") {
		t.Fatal("SpawnFork returned false")
	}
	// Wait for the fork to finish before starting the main loop so its note is queued.
	deadline := time.Now().Add(10 * time.Second)
	finished := false
	for time.Now().Before(deadline) {
		evs, _ := ReadJournal(o.journal.Path())
		for _, ev := range evs {
			if ev.Type == JForkEnd {
				finished = true
			}
		}
		if finished {
			break
		}
		time.Sleep(50 * time.Millisecond)
	}
	if !finished {
		t.Fatal("fork did not finish")
	}
	if _, err := o.Run(context.Background()); err != nil {
		t.Fatal(err)
	}
	if seenNotes == 0 {
		t.Fatal("fork summary was never injected into the hypothesis prompt")
	}
}

// TestResumeReopensActiveHypothesisEndToEnd: restarting an Orch created
// against a ledger with an active hypothesis must resume and complete it.
func TestResumeReopensActiveHypothesisEndToEnd(t *testing.T) {
	dir := t.TempDir()
	l, _ := LoadOrCreateLedger(dir)
	h, _ := l.AddHypothesis("重启后继续的战线", "http://example.com/x", "info", "/x", "")
	l.Mutate(h.ID, func(h *Hypothesis) { h.Status = HypActive })

	prov := &scriptProvider{fn: func(call int, req llm.Request) (llm.Message, llm.StopReason, error) {
		return textMsg("VERDICT: refuted 重启后证伪"), llm.StopEndTurn, nil
	}}
	backend, _ := NewBackend(BackendConfig{Local: true})
	o, err := New(Config{
		WorkDir: dir, Provider: prov, Model: "m", Backend: backend,
		DisableInitPass: true, DisableForks: true, MaxRounds: 3,
	}, Brief{Target: "example.com"})
	if err != nil {
		t.Fatal(err)
	}
	defer o.Close()
	rep, err := o.Run(context.Background())
	if err != nil {
		t.Fatal(err)
	}
	got := o.ledger.Get(h.ID)
	if got == nil || got.Status != HypRefuted {
		t.Fatalf("expected reopened hypothesis to run and be refuted, got %+v (stop=%s verified=%d)", got, rep.StopReason, len(rep.Verified))
	}
}
