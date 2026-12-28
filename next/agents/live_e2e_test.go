package agents_test

import (
	"bytes"
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"net/http/httptest"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"
	"time"
)

// TestLiveSupervisorChatToSandboxE2E runs a REAL compiled safeguard-next
// binary connected to a REAL strict runner (run_isolation=required, protocol 3)
// and real PostgreSQL. A local OpenAI-compatible SSE server simulates:
//   - main chat LLM: delegates to supervisor via delegate_to_supervisor
//   - supervisor LLM: calls launch_run on instruction, replies on run_finished wakeups
//   - run task LLM: executes a bash command in the sandbox, then DONE
//
// Enable via:
//
//	LIVE_E2E=1 NEXT_TEST_PG_DSN=... E2E_RUNNER_URL=http://127.0.0.1:18789 \
//	E2E_RUNNER_TOKEN=... E2E_WS_ROOT=/abs/ws E2E_AU_ROOT=/abs/au \
//	E2E_PLATFORM_ROOT=/tmp/plat go test ./next/agents -run TestLiveSupervisorChatToSandboxE2E -v
func TestLiveSupervisorChatToSandboxE2E(t *testing.T) {
	if os.Getenv("LIVE_E2E") != "1" {
		t.Skip("set LIVE_E2E=1 to run live strict-runner supervisor/chat E2E")
	}
	dsn := os.Getenv("NEXT_TEST_PG_DSN")
	runnerURL := os.Getenv("E2E_RUNNER_URL")
	runnerToken := os.Getenv("E2E_RUNNER_TOKEN")
	wsRoot := os.Getenv("E2E_WS_ROOT")
	auRoot := os.Getenv("E2E_AU_ROOT")
	platRoot := os.Getenv("E2E_PLATFORM_ROOT")
	dataSubdir := "/plat/run-" + fmt.Sprint(time.Now().UnixNano())

	// Build fresh static binary of the current worktree into platRoot.
	buildCmd := exec.Command("go", "build", "-o", filepath.Join(platRoot, "safeguard-next"), "../../cmd/safeguard-next")
	buildCmd.Env = append(os.Environ(), "CGO_ENABLED=0")
	if out, err := buildCmd.CombinedOutput(); err != nil {
		t.Fatalf("build safeguard-next: %v (%s)", err, out)
	}
	_ = os.Chmod(filepath.Join(platRoot, "safeguard-next"), 0o755)

	ts := httptest.NewServer(http.HandlerFunc(llmHandler))
	defer ts.Close()

	dbName := "sge2e_" + fmt.Sprint(time.Now().UnixNano()%100000000)
	out, err := exec.Command("docker", "exec", "sg-next-pg-test", "psql", "-U", "postgres", "-c", "CREATE DATABASE "+dbName).CombinedOutput()
	if err != nil {
		t.Fatalf("create test db: %v (%s)", err, out)
	}
	defer exec.Command("docker", "exec", "sg-next-pg-test", "psql", "-U", "postgres", "-c", "DROP DATABASE IF EXISTS "+dbName+" WITH (FORCE)").Run()
	testDSN := strings.Replace(dsn, "/nexttest?", "/"+dbName+"?", 1)

	// Run safeguard-next inside a root container on host network (matches production).
	containerName := "sg-e2e-panel-" + fmt.Sprint(time.Now().UnixNano()%100000)
	_ = exec.Command("docker", "rm", "-f", containerName).Run()
	defer exec.Command("docker", "rm", "-f", containerName).Run()
	cmd := exec.Command("docker", "run", "--rm", "--name", containerName, "--network", "host",
		"-v", platRoot+":/plat",
		"-v", wsRoot+":"+wsRoot,
		"-v", auRoot+":"+auRoot,
		"-w", "/plat",
		"-e", "OPENAI_BASE_URL="+ts.URL+"/v1", "-e", "OPENAI_API_KEY=sk-live-e2e-test", "-e", "LLM_MODEL=live-e2e-model",
		"-e", "SAFEGUARD_NEXT_PRIVATE_ENDPOINTS="+strings.TrimPrefix(ts.URL, "http://"),
		"alpine:latest", "sh", "-c", "exec /plat/safeguard-next "+
			"-addr 127.0.0.1:18901 "+
			"-dsn '"+testDSN+"' "+
			"-runner "+runnerURL+" "+
			"-runner-token "+runnerToken+" "+
			"-run-isolation required "+
			"-data-dir "+dataSubdir+" "+
			"-workspace-root "+wsRoot+" "+
			"-audit-root "+auRoot,
	)
	var stderr bytes.Buffer
	cmd.Stderr = &stderr
	cmd.Stdout = io.Discard
	if err := cmd.Start(); err != nil {
		t.Fatal(err)
	}
	defer func() {
		_ = cmd.Process.Kill()
		_ = cmd.Wait()
	}()

	base := "http://127.0.0.1:18901"
	client := &http.Client{Timeout: 10 * time.Second}
	deadline := time.Now().Add(30 * time.Second)
	healthy := false
	for time.Now().Before(deadline) {
		r, err := client.Get(base + "/api/health")
		if err == nil {
			r.Body.Close()
			if r.StatusCode == 200 {
				healthy = true
				break
			}
		}
		time.Sleep(300 * time.Millisecond)
	}
	if !healthy {
		t.Fatalf("platform never became healthy; stderr=%s", stderr.String())
	}
	t.Cleanup(func() {
		if t.Failed() {
			t.Logf("safeguard-next stderr:\n%s", stderr.String())
		}
	})

	// Init admin password using printed setup token, then login.
	var setupToken string
	for _, line := range strings.Split(stderr.String(), "\n") {
		if i := strings.Index(line, "Setup token for POST /api/auth/init: "); i >= 0 {
			setupToken = strings.TrimSpace(line[i+len("Setup token for POST /api/auth/init: "):])
		}
	}
	if setupToken != "" {
		ir, ierr := client.Post(base+"/api/auth/init", "application/json", strings.NewReader(fmt.Sprintf(`{"password":"E2eTestPass123!","setup_token":%q}`, setupToken)))
		if ierr == nil {
			ir.Body.Close()
		}
	}
	lr, err := client.Post(base+"/api/auth/login", "application/json", strings.NewReader(`{"username":"admin","password":"E2eTestPass123!"}`))
	if err != nil {
		t.Fatal(err)
	}
	lb, _ := io.ReadAll(lr.Body)
	lr.Body.Close()
	var loginResp struct {
		Token string `json:"token"`
	}
	_ = json.Unmarshal(lb, &loginResp)
	if loginResp.Token == "" {
		t.Fatalf("login failed: %s", string(lb))
	}
	authedGet := func(url string) (*http.Response, error) {
		req, _ := http.NewRequest("GET", url, nil)
		req.Header.Set("Authorization", "Bearer "+loginResp.Token)
		return client.Do(req)
	}

	r, err := authedGet(base + "/api/chats")
	if err != nil {
		t.Fatal(err)
	}
	cb, _ := io.ReadAll(r.Body)
	r.Body.Close()
	var chats struct {
		HomeChatID string `json:"home_chat_id"`
	}
	_ = json.Unmarshal(cb, &chats)
	if chats.HomeChatID == "" {
		t.Fatalf("no home chat: %s", string(cb))
	}

	req, _ := http.NewRequest("POST", base+"/api/chats/"+chats.HomeChatID+"/messages", strings.NewReader(`{"text":"请派一个任务探测 example.com 是否可达"}`))
	req.Header.Set("Authorization", "Bearer "+loginResp.Token)
	req.Header.Set("Content-Type", "application/json")
	resp2, err := client.Do(req)
	if err != nil {
		t.Fatal(err)
	}
	resp2.Body.Close()
	if resp2.StatusCode != 202 {
		t.Fatalf("chat message expected 202, got %d", resp2.StatusCode)
	}

	// Wait for terminal run created by supervisor.
	var finalRun map[string]any
	deadline = time.Now().Add(90 * time.Second)
	for time.Now().Before(deadline) {
		rr, err := authedGet(base + "/api/runs")
		if err == nil {
			bb, _ := io.ReadAll(rr.Body)
			rr.Body.Close()
			var list struct {
				Items []map[string]any `json:"items"`
			}
			_ = json.Unmarshal(bb, &list)
			if len(list.Items) > 0 {
				r0 := list.Items[0]
				st, _ := r0["status"].(string)
				if st == "done" || st == "stopped" || st == "error" || st == "interrupted" {
					finalRun = r0
					break
				}
			}
		}
		time.Sleep(500 * time.Millisecond)
	}
	if finalRun == nil {
		rr, _ := authedGet(base + "/api/runs")
		bb, _ := io.ReadAll(rr.Body)
		rr.Body.Close()
		rr2, _ := authedGet(base + "/api/chats/" + chats.HomeChatID)
		cb2, _ := io.ReadAll(rr2.Body)
		rr2.Body.Close()
		sr, _ := authedGet(base + "/api/supervisor")
		sb, _ := io.ReadAll(sr.Body)
		sr.Body.Close()
		t.Fatalf("no terminal run produced within deadline.\nruns=%s\nsupervisor=%s\nchat=%s\nstderr:\n%s", truncStr(string(bb), 1000), truncStr(string(sb), 2500), truncStr(string(cb2), 1500), stderr.String())
	}
	t.Logf("final run: status=%v origin=%v rounds=%v summary=%v", finalRun["status"], finalRun["origin"], finalRun["rounds"], finalRun["summary"])
	if finalRun["origin"] != "supervisor" {
		t.Fatalf("run origin expected supervisor, got %v", finalRun["origin"])
	}
	if finalRun["status"] != "done" {
		rr, _ := authedGet(base + "/api/runs/" + finalRun["id"].(string) + "/events")
		eb, _ := io.ReadAll(rr.Body)
		rr.Body.Close()
		t.Fatalf("expected run done, got %v (%v).\nlast events:\n%s", finalRun["status"], finalRun["summary"], lastChars(string(eb), 3000))
	}

	// Verify sandbox command output marker in run events.
	rr, _ := authedGet(base + "/api/runs/" + finalRun["id"].(string) + "/events")
	eb, _ := io.ReadAll(rr.Body)
	rr.Body.Close()
	if !strings.Contains(string(eb), "LIVE_E2E_SANDBOX_OK") {
		t.Fatalf("expected sandbox command output marker in run events:\n%s", truncStr(string(eb), 2000))
	}

	// Verify run_finished wakeup triggers supervisor follow-up turn (turns_total >= 2).
	supOK := false
	deadline = time.Now().Add(30 * time.Second)
	for time.Now().Before(deadline) {
		sr, _ := authedGet(base + "/api/supervisor")
		sb, _ := io.ReadAll(sr.Body)
		sr.Body.Close()
		var st struct {
			Supervisor struct {
				TurnsTotal int `json:"turns_total"`
			} `json:"supervisor"`
		}
		_ = json.Unmarshal(sb, &st)
		if st.Supervisor.TurnsTotal >= 2 {
			supOK = true
			break
		}
		time.Sleep(500 * time.Millisecond)
	}
	if !supOK {
		t.Fatalf("supervisor did not process run_finished wakeup after run completion")
	}
	t.Log("E2E closed loop verified: chat -> supervisor launch -> strict-runner sandbox command -> run done -> supervisor wake-up")
}

func lastChars(s string, n int) string {
	if len(s) <= n {
		return s
	}
	return s[len(s)-n:]
}

func truncStr(s string, n int) string {
	if len(s) <= n {
		return s
	}
	return s[:n] + "…"
}

func llmHandler(w http.ResponseWriter, r *http.Request) {
	if !strings.HasSuffix(r.URL.Path, "/chat/completions") {
		http.NotFound(w, r)
		return
	}
	rawBytes, _ := io.ReadAll(r.Body)
	var parsed struct {
		Messages []struct {
			Role    string `json:"role"`
			Content any    `json:"content"`
		} `json:"messages"`
	}
	_ = json.Unmarshal(rawBytes, &parsed)
	lastIsTool := false
	if n := len(parsed.Messages); n > 0 && parsed.Messages[n-1].Role == "tool" {
		lastIsTool = true
	}
	lastUserText := ""
	for i := len(parsed.Messages) - 1; i >= 0; i-- {
		if parsed.Messages[i].Role == "user" {
			if str, ok := parsed.Messages[i].Content.(string); ok {
				lastUserText = str
			}
			break
		}
	}
	sysText := ""
	if len(parsed.Messages) > 0 && parsed.Messages[0].Role == "system" {
		if str, ok := parsed.Messages[0].Content.(string); ok {
			sysText = str
		}
	}

	toolName, toolArgs, text := "", "", ""
	switch {
	case strings.Contains(sysText, "Main Agent"):
		if !lastIsTool {
			toolName = "delegate_to_supervisor"
			toolArgs = `{"instruction":"探测 https://example.com 的连通性并验证结果"}`
		} else {
			text = "已转交主管 Agent 处理，请稍候查看主管的执行汇报。"
		}
	case strings.Contains(sysText, "Supervisor"):
		// First supervisor turn (operator instruction): launch a run.
		// Second supervisor turn (run_finished wakeup): reply summary without tools.
		if strings.Contains(lastUserText, "kind=run_finished") {
			text = "主管汇报：刚才启动的 example.com 探测任务已完成，沙箱内连通性测试通过。"
		} else if !lastIsTool {
			toolName = "launch_run"
			toolArgs = `{"target":"https://example.com","objective":"探测 https://example.com 连通性","scope_domains":["example.com"],"max_rounds":20,"max_duration_sec":45,"max_tokens":200000,"reason":"主人通过对话要求探测 example.com"}`
		} else {
			text = "主管已创建 1 个针对 https://example.com 的测试任务，等待沙箱执行结果。"
		}
	default:
		// Task agent inside orch: on first user prompt run bash; on tool result close with VERDICT.
		if lastIsTool {
			text = "Sandbox probe completed.\nVERDICT: refuted target reachable with HTTP 200, no vulnerability found"
		} else {
			toolName = "bash"
			toolArgs = `{"command":"echo LIVE_E2E_SANDBOX_OK && curl -s -o /dev/null -w 'http=%{http_code}\\n' https://example.com/ || true"}`
		}
	}

	w.Header().Set("Content-Type", "text/event-stream")
	if toolName != "" {
		fn := map[string]any{"name": toolName, "arguments": toolArgs}
		toolCall := map[string]any{"index": 0, "id": "call_live_1", "type": "function", "function": fn}
		chunk := map[string]any{"choices": []any{map[string]any{"index": 0, "delta": map[string]any{"tool_calls": []any{toolCall}}}}}
		b, _ := json.Marshal(chunk)
		fmt.Fprintf(w, "data: %s\n\n", b)
		stop := map[string]any{"choices": []any{map[string]any{"index": 0, "delta": map[string]any{}, "finish_reason": "tool_calls"}}}
		b, _ = json.Marshal(stop)
		fmt.Fprintf(w, "data: %s\n\n", b)
		fmt.Fprint(w, "data: [DONE]\n\n")
		return
	}
	chunk := map[string]any{"choices": []any{map[string]any{"index": 0, "delta": map[string]any{"content": text}}}}
	b, _ := json.Marshal(chunk)
	fmt.Fprintf(w, "data: %s\n\ndata: {\"choices\":[{\"index\":0,\"delta\":{},\"finish_reason\":\"stop\"}]}\n\ndata: [DONE]\n\n", b)
}
