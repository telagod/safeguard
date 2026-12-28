package manager

import (
	"context"
	"encoding/json"
	"iter"
	"os"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"github.com/telagod/safeguard/kernel/llm"
	"github.com/telagod/safeguard/kernel/orch"
	"github.com/telagod/safeguard/next/workspace"
	prodsandbox "github.com/telagod/safeguard/sandbox"
)

type fakeE2ELLM struct {
	targetURL string
	calls     int32
}

func (p *fakeE2ELLM) Stream(ctx context.Context, req llm.Request) iter.Seq2[llm.StreamEvent, error] {
	return func(yield func(llm.StreamEvent, error) bool) {
		n := atomic.AddInt32(&p.calls, 1)
		switch n {
		case 1:
			vurl := p.targetURL + "/"
			cmd := `curl -s -i ` + vurl
			b, _ := json.Marshal(map[string]string{"command": cmd})
			msg := llm.Message{Role: llm.RoleAssistant, Content: []llm.Block{
				llm.ToolCallBlock("b1", "bash", string(b)),
			}}
			yield(llm.StreamEvent{Kind: llm.EventToolCallStart, ID: "b1", Name: "bash"}, nil)
			yield(llm.StreamEvent{Kind: llm.EventStop, StopReason: llm.StopToolUse, Message: msg}, nil)
		case 2:
			vurl := p.targetURL + "/"
			claim := `CLAIM: {"kind":"vuln","target":` + jsonQuote(vurl) + `,"vuln_class":"test_poc_verify","location":"/","title":"沙箱重放测试","plain":"沙箱成功请求公网页面并拿到页面特征内容","fix":"无需修复（测试项）","verify_cmd":` + jsonQuote("curl -s -i "+vurl) + `,"expect_status":200,"expect_contains":"Example Domain"}`
			msg := llm.Message{Role: llm.RoleAssistant, Content: []llm.Block{
				llm.TextBlock("已完成复现和验证：\n" + claim),
			}}
			yield(llm.StreamEvent{Kind: llm.EventTextDelta, Text: msg.Text()}, nil)
			yield(llm.StreamEvent{Kind: llm.EventStop, StopReason: llm.StopEndTurn, Message: msg}, nil)
		default:
			msg := llm.Message{Role: llm.RoleAssistant, Content: []llm.Block{llm.TextBlock("DONE: 战果已确认")}}
			yield(llm.StreamEvent{Kind: llm.EventStop, StopReason: llm.StopEndTurn, Message: msg}, nil)
		}
	}
}

func jsonQuote(s string) string {
	b, _ := json.Marshal(s)
	return string(b)
}

func TestStrictRunnerFullOrchEndToEnd(t *testing.T) {
	runnerURL := os.Getenv("NEXT_SANDBOX_URL")
	if runnerURL == "" {
		t.Skip("NEXT_SANDBOX_URL not set")
	}
	targetURL := os.Getenv("NEXT_E2E_TARGET_URL")
	if targetURL == "" {
		t.Skip("NEXT_E2E_TARGET_URL not set")
	}
	wsRoot := os.Getenv("NEXT_SANDBOX_WS_ROOT")
	auRoot := os.Getenv("NEXT_SANDBOX_AU_ROOT")
	token := os.Getenv("NEXT_SANDBOX_TOKEN")
	leaf := os.Getenv("E2E_LEAF")
	if leaf == "" {
		leaf = "i201"
	}

	// 1. Prepare host dirs & skills-ro (permissions strictly root:10001 02770)
	if err := workspace.PrepareTaskRun(wsRoot, auRoot, "e2eorchtest", leaf); err != nil {
		t.Fatal(err)
	}
	skillsTmp, _ := os.MkdirTemp("", "skills-")
	_ = os.WriteFile(skillsTmp+"/SKILL.md", []byte("test skill"), 0o644)
	if _, err := workspace.EnsureSkills(wsRoot+"/e2eorchtest/"+leaf, skillsTmp); err != nil {
		t.Fatal(err)
	}
	defer os.RemoveAll(skillsTmp)

	prodCli, err := prodsandbox.NewPolicyClient(prodsandbox.PanelConfig{
		RunnerURL: runnerURL, RunnerToken: token, RunIsolation: prodsandbox.ModeRequired,
	}, func(ctx context.Context, id string, rev int64) error { return nil })
	if err != nil {
		t.Fatal(err)
	}

	// 2. Target URL must be in sandbox scope. Parse host from targetURL.
	scopeHost := strings.TrimPrefix(strings.TrimPrefix(targetURL, "http://"), "https://")
	if i := strings.IndexByte(scopeHost, '/'); i >= 0 {
		scopeHost = scopeHost[:i]
	}
	scopeCIDRs := []string{}
	if strings.HasPrefix(scopeHost, "127.0.0.1") {
		scopeCIDRs = append(scopeCIDRs, "127.0.0.1/32")
	}
	if strings.Contains(scopeHost, ".") && !strings.HasPrefix(scopeHost, "127.") {
		// host.docker.internal or IP
		parts := strings.Split(scopeHost, ":")
		_ = parts
	}

	b, err := orch.NewBackend(orch.BackendConfig{
		TaskID: "e2eorchtest", RunDir: leaf, RootDir: "/workspace/" + leaf,
		ProdClient: prodCli, PolicyRevision: 1,
		ScopeDomains:      []string{scopeHost, "host.docker.internal"},
		ScopeCIDRs:        scopeCIDRs,
		AllowPublicEgress: true, // For this local test, target runs on host via host.docker.internal or bridge IP
	})
	if err != nil {
		t.Fatal(err)
	}
	ctx, cancel := context.WithTimeout(context.Background(), 2*time.Minute)
	defer cancel()
	// Ensure work subdir exists by running mkdir via RootDir first
	if _, err := b.Exec(ctx, orch.ExecRequest{Argv: []string{"mkdir", "-p", "work"}, Workdir: "/workspace/" + leaf, TimeoutMS: 15000}); err != nil {
		t.Fatalf("precreate work dir: %v", err)
	}

	o, err := orch.New(orch.Config{
		WorkDir: t.TempDir(), Provider: &fakeE2ELLM{targetURL: targetURL}, Model: "fake",
		Backend: b, MaxRounds: 6, MaxDuration: 90 * time.Second, DisableForks: true,
	}, orch.Brief{
		Target: targetURL, ScopeDomains: []string{"host.docker.internal"}, AllowPublicEgress: boolPtr(true),
	})
	if err != nil {
		t.Fatal(err)
	}
	rep, err := o.Run(ctx)
	if err != nil {
		t.Fatal(err)
	}
	t.Logf("Report: done=%v stop=%s rounds=%d verified=%d", rep.Done, rep.StopReason, rep.Rounds, len(rep.Verified))
	for _, ex := range rep.Excluded {
		t.Logf("  Excluded: %s (%s) reason=%s", ex.Target, ex.Status, ex.Reason)
	}
	if len(rep.Verified) != 1 {
		t.Fatalf("expected 1 verified loot from sandbox replay, got %d (rep=%+v)", len(rep.Verified), rep)
	}
}

func boolPtr(b bool) *bool { return &b }
