package orch

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"net/http/httptest"
	"os/exec"
	"path/filepath"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"github.com/telagod/safeguard/kernel/llm"
	kernSandbox "github.com/telagod/safeguard/kernel/sandbox"
	prodsandbox "github.com/telagod/safeguard/sandbox"
)

// TestBackendProtocol3LeaseExec runs real production sandbox.Client
// (NewPolicyClient, RunIsolation=required) against an in-process HTTP server
// enforcing protocol-3 tickets, and verifies RunDir="main" and zero /kill calls.
func TestBackendProtocol3LeaseExec(t *testing.T) {
	var mu sync.Mutex
	seq := 0
	var seenRunDirs []string
	var killCount int32

	mux := http.NewServeMux()
	grants := map[string]map[string]any{}
	mux.HandleFunc("POST /v2/tasks/{id}/lease", func(w http.ResponseWriter, r *http.Request) {
		var g map[string]any
		_ = json.NewDecoder(r.Body).Decode(&g)
		if g["protocol"].(float64) != 3 || g["isolation"] != prodsandbox.ModeRequired {
			w.WriteHeader(400)
			_ = json.NewEncoder(w).Encode(map[string]string{"error": "bad protocol/isolation"})
			return
		}
		mu.Lock()
		out := map[string]any{}
		for k, v := range g {
			out[k] = v
		}
		seq++
		tk := fmt.Sprintf("ticket-%d", seq)
		out["ticket"] = tk
		stored := map[string]any{}
		for k, v := range out {
			stored[k] = v
		}
		grants[tk] = stored
		mu.Unlock()
		_ = json.NewEncoder(w).Encode(out)
	})
	mux.HandleFunc("POST /v2/tasks/{id}/exec", func(w http.ResponseWriter, r *http.Request) {
		tk := r.Header.Get("X-Safeguard-Execution-Ticket")
		mu.Lock()
		_, ok := grants[tk]
		mu.Unlock()
		if !ok {
			w.WriteHeader(http.StatusConflict)
			_ = json.NewEncoder(w).Encode(map[string]string{"error": "bad ticket"})
			return
		}
		var req prodsandbox.ExecRequest
		_ = json.NewDecoder(r.Body).Decode(&req)
		mu.Lock()
		seenRunDirs = append(seenRunDirs, req.RunDir)
		mu.Unlock()
		if req.RunDir != "main" || req.PolicyRevision != 7 {
			w.WriteHeader(400)
			_ = json.NewEncoder(w).Encode(map[string]string{"error": "invalid run_dir/revision"})
			return
		}
		cmd := exec.CommandContext(r.Context(), req.Argv[0], req.Argv[1:]...)
		cmd.Dir = t.TempDir() // simulate container
		out, err := cmd.CombinedOutput()
		exit := 0
		if err != nil {
			exit = 1
		}
		_ = json.NewEncoder(w).Encode(prodsandbox.ExecResponse{ExitCode: exit, Stdout: string(out)})
	})
	mux.HandleFunc("POST /v1/tasks/{id}/exec", func(w http.ResponseWriter, r *http.Request) {
		t.Errorf("client fell back to /v1 exec (would be rejected by strict runner)")
		w.WriteHeader(400)
	})
	mux.HandleFunc("POST /v1/tasks/{id}/kill", func(w http.ResponseWriter, r *http.Request) {
		atomic.AddInt32(&killCount, 1)
		_ = json.NewEncoder(w).Encode(map[string]any{"killed": true})
	})

	srv := httptest.NewServer(mux)
	defer srv.Close()

	prodClient, err := prodsandbox.NewPolicyClient(prodsandbox.PanelConfig{
		RunnerURL: srv.URL, RunnerToken: "tok", RunIsolation: prodsandbox.ModeRequired,
	}, func(ctx context.Context, id string, rev int64) error {
		if rev != 7 {
			return errors.New("stale revision")
		}
		return nil
	})
	if err != nil {
		t.Fatal(err)
	}

	b, err := NewBackend(BackendConfig{
		TaskID: "42", RunDir: "main", RootDir: "/workspace/main",
		ProdClient: prodClient, PolicyRevision: 7, ScopeDomains: []string{"example.com"},
	})
	if err != nil {
		t.Fatal(err)
	}
	res, err := b.Exec(context.Background(), ExecRequest{
		Argv: []string{"echo", "hello-protocol3"}, Workdir: "/workspace/main/work", TimeoutMS: 5000,
	})
	if err != nil {
		t.Fatalf("protocol-3 Exec failed: %v", err)
	}
	if res.ExitCode != 0 || !strings.Contains(res.Stdout, "hello-protocol3") {
		t.Fatalf("unexpected exec result: %+v", res)
	}
	mu.Lock()
	for _, rd := range seenRunDirs {
		if rd != "main" {
			t.Errorf("non-main RunDir used: %s", rd)
		}
	}
	mu.Unlock()
	if atomic.LoadInt32(&killCount) != 0 {
		t.Fatal("backend called task-wide /kill")
	}
}

func TestBackendPolicyFenceNeverResends(t *testing.T) {
	for name, fenceAt := range map[string]int32{"ensureDir": 1, "command": 2} {
		// Exec first creates the working directory, then submits the command.
		t.Run(name, func(t *testing.T) {
			var execs atomic.Int32
			mux := http.NewServeMux()
			mux.HandleFunc("POST /v2/tasks/42/lease", func(w http.ResponseWriter, r *http.Request) {
				var grant map[string]any
				if err := json.NewDecoder(r.Body).Decode(&grant); err != nil {
					t.Error(err)
					w.WriteHeader(http.StatusBadRequest)
					return
				}
				grant["ticket"] = "ticket"
				_ = json.NewEncoder(w).Encode(grant)
			})
			mux.HandleFunc("POST /v2/tasks/42/exec", func(w http.ResponseWriter, r *http.Request) {
				if execs.Add(1) < fenceAt {
					fmt.Fprint(w, `{"exit_code":0}`)
					return
				}
				w.WriteHeader(http.StatusConflict)
				fmt.Fprint(w, `{"code":"policy_fenced","error":"policy changed"}`)
			})
			srv := httptest.NewServer(mux)
			defer srv.Close()
			client, err := prodsandbox.NewPolicyClient(prodsandbox.PanelConfig{
				RunnerURL: srv.URL, RunnerToken: "tok", RunIsolation: prodsandbox.ModeRequired,
			}, func(ctx context.Context, _ string, _ int64) error { return ctx.Err() })
			if err != nil {
				t.Fatal(err)
			}
			var reads int32
			b, err := NewBackend(BackendConfig{
				TaskID: "42", ProdClient: client,
				DynamicPolicy: func(context.Context) (int64, []string, []string, bool, []prodsandbox.EgressDenyRule, error) {
					reads++
					return int64(reads), nil, nil, false, nil, nil
				},
			})
			if err != nil {
				t.Fatal(err)
			}
			_, err = b.Exec(context.Background(), ExecRequest{Argv: []string{"true"}})
			if !errors.Is(err, prodsandbox.ErrPolicyFenced) || !strings.Contains(err.Error(), "result unknown") {
				t.Errorf("expected fenced execution with unknown result, got %v", err)
			}
			if execs.Load() != fenceAt || reads != fenceAt {
				t.Fatalf("expected %d requests and policy reads, got %d requests and %d reads", fenceAt, execs.Load(), reads)
			}
		})
	}
}

func TestJournalCrashRecoveryMarksInterruptedRounds(t *testing.T) {
	dir := t.TempDir()
	jpath := filepath.Join(dir, "run.jsonl")
	j, err := OpenJournal(jpath)
	if err != nil {
		t.Fatal(err)
	}
	_, _ = j.Append(JRoundStart, roundStartData{Round: 1})
	_, _ = j.Append(JRoundEnd, roundStartData{Round: 1})
	_, _ = j.Append(JRoundStart, roundStartData{Round: 2}) // never closed -> crash
	_ = j.f.Close()                                        // simulate abrupt close

	prov := &scriptProvider{fn: func(call int, req llm.Request) (llm.Message, llm.StopReason, error) {
		return textMsg("DONE: ok"), llm.StopEndTurn, nil
	}}
	backend, _ := NewBackend(BackendConfig{Local: true})
	o, err := New(Config{WorkDir: dir, Provider: prov, Model: "m", Backend: backend, DisableForks: true}, Brief{Target: "example.com"})
	if err != nil {
		t.Fatal(err)
	}
	defer o.Close()

	events, err := ReadJournal(jpath)
	if err != nil {
		t.Fatal(err)
	}
	foundInterrupted := false
	for _, ev := range events {
		if ev.Type == JRoundInterrupted {
			var rd roundStartData
			if json.Unmarshal(ev.Data, &rd) == nil && rd.Round == 2 {
				foundInterrupted = true
			}
		}
	}
	if !foundInterrupted {
		t.Fatalf("expected round 2 marked interrupted, got %+v", events)
	}
}

func TestCleanContextRestartReadsNotesFromSandbox(t *testing.T) {
	backend, _ := NewBackend(BackendConfig{Local: true})
	ctx := context.Background()
	workdir := filepath.Join(backend.Root(), "work")
	_, err := backend.Exec(ctx, ExecRequest{
		Argv:    []string{"bash", "-c", "echo '## Next Step: run exploit.sh' > NOTES.md"},
		Workdir: workdir, TimeoutMS: 5000,
	})
	if err != nil {
		t.Fatal(err)
	}
	o := &Orch{backend: backend, cfg: Config{Provider: &scriptProvider{}, Model: "m"}, brief: Brief{Target: "example.com"}, scope: ScopePolicy{Domains: []string{"example.com"}}}
	notes := o.readSandboxHandoff(ctx, workdir, "h001", "")
	if !strings.Contains(notes, "run exploit.sh") {
		t.Fatalf("readSandboxHandoff failed: %q", notes)
	}
	rp := o.hypothesisPrompt(&Hypothesis{ID: "h001", Title: "test line", Target: "example.com", Kind: "rce", Location: "/"}, 1)
	if !strings.Contains(rp, "example.com") {
		t.Fatalf("hypothesisPrompt missing target: %s", rp)
	}
}

func TestForksRunConcurrentlyWithSharedRunDirAndInjectAtBoundary(t *testing.T) {
	var nonMainRunDir atomic.Int32

	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if strings.HasSuffix(r.URL.Path, "/kill") {
			t.Errorf("runner /kill must never be called during forks")
			w.WriteHeader(500)
			return
		}
		var req map[string]any
		_ = json.NewDecoder(r.Body).Decode(&req)
		if req["run_dir"] != "main" {
			nonMainRunDir.Add(1)
		}
		time.Sleep(15 * time.Millisecond)
		argv := req["argv"].([]any)
		script := argv[len(argv)-1].(string)
		cmd := exec.Command("bash", "-c", script)
		dir := t.TempDir()
		cmd.Dir = dir
		out, _ := cmd.CombinedOutput()
		_ = json.NewEncoder(w).Encode(map[string]any{"exit_code": 0, "stdout": string(out)})
	}))
	defer srv.Close()

	var mainCalls int32
	prov := &scriptProvider{fn: func(call int, req llm.Request) (llm.Message, llm.StopReason, error) {
		if strings.Contains(req.System, "reconnaissance scout") {
			turns := 0
			for _, m := range req.Messages {
				if m.Role == llm.RoleTool {
					turns++
				}
			}
			if turns == 0 {
				return bashMsg("scout", "echo scout-probe"), llm.StopToolUse, nil
			}
			return textMsg("子域名 api.example.com 开放 8080，标题 Admin"), llm.StopEndTurn, nil
		}
		n := int(atomic.AddInt32(&mainCalls, 1))
		switch n {
		case 1:
			return bashMsg("m1", "echo start"), llm.StopToolUse, nil
		default:
			allText := ""
			for _, m := range req.Messages {
				allText += m.Text() + "\n"
			}
			if strings.Contains(allText, "子域名 api.example.com 开放 8080") {
				return textMsg("支线情报已收到，这条线无漏洞。\nVERDICT: refuted 侦察无战果"), llm.StopEndTurn, nil
			}
			if n >= 8 {
				return textMsg("DONE: 超时退出"), llm.StopEndTurn, nil
			}
			return bashMsg(fmt.Sprintf("m%d", n), "echo working"), llm.StopToolUse, nil
		}
	}}

	b2, err := NewBackend(BackendConfig{
		TaskID: "42", RunDir: "main", RootDir: "/workspace/main",
		KernelClient:   &kernSandbox.RunnerClient{BaseURL: srv.URL, Token: "tok", TaskID: "42", RunDir: "main"},
		PolicyRevision: 1, ScopeDomains: []string{"example.com"},
	})
	if err != nil {
		t.Fatal(err)
	}

	work := t.TempDir()
	o, err := New(Config{
		WorkDir: work, Provider: prov, Model: "m", Backend: b2,
		MaxRounds: 40, MaxDuration: 20 * time.Second, ForkTimeout: 5 * time.Second, DisableInitPass: true,
	}, Brief{Target: "example.com", ScopeDomains: []string{"example.com"}})
	if err != nil {
		t.Fatal(err)
	}
	if !o.SpawnFork("探测 api.example.com 端口") {
		t.Fatal("SpawnFork returned false")
	}
	rep, err := o.Run(context.Background())
	if err != nil {
		t.Fatal(err)
	}
	deadline := time.Now().Add(5 * time.Second)
	forkFinished := false
	for time.Now().Before(deadline) {
		evs, _ := ReadJournal(o.journal.Path())
		for _, ev := range evs {
			if ev.Type == JForkEnd {
				forkFinished = true
			}
		}
		if forkFinished {
			break
		}
		time.Sleep(50 * time.Millisecond)
	}
	if !forkFinished {
		t.Fatal("fork did not finish")
	}
	if nonMainRunDir.Load() != 0 {
		t.Fatalf("some exec used RunDir != main (%d times)", nonMainRunDir.Load())
	}
	if rep.StopReason != "done" && rep.StopReason != "cancelled" && rep.StopReason != "all_hypotheses_closed" {
		t.Fatalf("unexpected stop reason: %+v", rep)
	}
}
