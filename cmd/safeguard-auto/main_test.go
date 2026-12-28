package main

import (
	"bytes"
	"crypto/sha256"
	"encoding/json"
	"fmt"
	"net/http"
	"net/http/httptest"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"sync"
	"sync/atomic"
	"testing"

	prodsandbox "github.com/telagod/safeguard/sandbox"
)

func TestSafeguardAutoBinaryEndToEndVerifiedReport(t *testing.T) {
	// 1. Fake target: open API leaking a phone number.
	targetSrv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path == "/api/orders" {
			w.WriteHeader(200)
			_, _ = w.Write([]byte(`{"order_id":"A-1001","phone":"13912345678"}`))
			return
		}
		_, _ = w.Write([]byte("ok"))
	}))
	defer targetSrv.Close()

	// 2. Fake LLM (OpenAI SSE): calls curl on target, then emits CLAIM + DONE.
	llmSrv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "text/event-stream")
		var body map[string]any
		_ = json.NewDecoder(r.Body).Decode(&body)
		firstUser := ""
		toolCount := 0
		for _, m := range body["messages"].([]any) {
			mm := m.(map[string]any)
			if mm["role"] == "user" && firstUser == "" {
				firstUser, _ = mm["content"].(string)
			}
			if mm["role"] == "tool" {
				toolCount++
			}
		}
		isInit := strings.Contains(firstUser, "初始化测绘")
		pyPath := "cli_e2e_poc.py"
		if isInit {
			sendText(w, "已完成初步测绘。\nHYPOTHESIS: {\"title\":\"订单未授权\",\"target\":"+jsonStr(targetSrv.URL+"/api/orders")+",\"kind\":\"unauth\",\"location\":\"/api/orders\"}\nINIT_DONE")
			return
		}
		if toolCount == 0 {
			sendBash(w, "curl -s -i "+targetSrv.URL+"/api/orders", "call_1")
			return
		}
		if toolCount == 1 {
			basePath := pyPath + "_base.py"
			pyCode := "import urllib.request\nprint(urllib.request.urlopen('" + targetSrv.URL + "/api/orders').read().decode())\n"
			baseCode := "import urllib.request\nprint(urllib.request.urlopen('" + targetSrv.URL + "/').read().decode())\n"
			script := "cat > " + pyPath + " <<'EOF'\n" + pyCode + "EOF\ncat > " + basePath + " <<'EOF'\n" + baseCode + "EOF\npython3 " + pyPath + "\npython3 " + basePath
			sendBash(w, script, "call_2")
			return
		}
		claim := map[string]any{
			"kind": "vuln", "target": targetSrv.URL + "/api/orders", "vuln_class": "unauth_api", "location": "/api/orders",
			"title": "订单接口未授权", "plain": "不用登录就能查到订单号和手机号", "fix": "给接口加登录鉴权",
			"poc_script": pyPath, "baseline_script": pyPath + "_base.py", "expect_contains": "13912345678",
		}
		sendText(w, "已写好 PoC 并复现成功。\nCLAIM: "+jsonStrMap(claim)+"\nVERDICT: verified 确认订单接口未授权泄露手机号")
	}))
	defer llmSrv.Close()
	runner := newTestRunner(t)
	defer runner.Close()
	bin := buildCLI(t)
	runDir := filepath.Join(t.TempDir(), "out")
	cmd := exec.Command(bin,
		"-target", targetSrv.URL,
		"-runner", runner.URL, "-runner-token", "tok", "-task-id", "42", "-strict",
		"-format", "openai", "-base-url", llmSrv.URL+"/v1", "-key", "dummy-test-key", "-model", "fake-model",
		"-workdir", runDir, "-max-rounds", "8", "-max-duration", "30s",
	)
	out, err := cmd.CombinedOutput()
	if err != nil {
		t.Fatalf("safeguard-auto failed: %v\n%s", err, out)
	}
	md, err := os.ReadFile(filepath.Join(runDir, "report.md"))
	if err != nil {
		t.Fatalf("report.md not written: %v\nstdout/stderr:\n%s", err, out)
	}
	if !strings.Contains(string(md), "不用登录就能查到订单号和手机号") {
		leads, _ := os.ReadFile(filepath.Join(runDir, "open_leads.md"))
		t.Fatalf("expected verified loot in report.md:\n%s\nOPEN_LEADS:\n%s\nSTDOUT:\n%s", md, leads, out)
	}
	if strings.Contains(string(out), "dummy-test-key") {
		t.Fatalf("LLM API key leaked into CLI output")
	}
}

func buildCLI(t *testing.T) string {
	t.Helper()
	bin := filepath.Join(t.TempDir(), "safeguard-auto")
	if out, err := exec.Command("go", "build", "-o", bin, ".").CombinedOutput(); err != nil {
		t.Fatalf("build binary: %v\n%s", err, out)
	}
	return bin
}

func TestCLIRequiresHealthyRunner(t *testing.T) {
	bin := buildCLI(t)
	for _, tc := range []struct {
		name, health string
		exit         int
	}{
		{"missing runner", "", 2},
		{"missing task", "", 2},
		{"unhealthy", `{"ok":false,"docker":true,"run_isolation":"required","lease_protocol":3}`, 1},
		{"no Docker", `{"ok":true,"docker":false,"run_isolation":"required","lease_protocol":3}`, 1},
		{"wrong isolation", `{"ok":true,"docker":true,"run_isolation":"shared","lease_protocol":3}`, 1},
		{"bad protocol", `{"ok":true,"docker":true,"run_isolation":"required","lease_protocol":2}`, 1},
	} {
		t.Run(tc.name, func(t *testing.T) {
			dir := t.TempDir()
			srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				if tc.exit == 2 || r.Method != http.MethodGet || r.URL.Path != "/v1/health" {
					t.Errorf("unexpected request %s %s", r.Method, r.URL.Path)
					w.WriteHeader(http.StatusBadRequest)
					return
				}
				fmt.Fprint(w, tc.health)
			}))
			defer srv.Close()
			args := []string{"-target", "example.com", "-model", "fake", "-key", "dummy", "-base-url", srv.URL, "-runner-token", "tok", "-workdir", "out"}
			if tc.name != "missing runner" {
				args = append(args, "-runner", srv.URL)
			}
			if tc.name != "missing task" {
				args = append(args, "-task-id", "42")
			}
			cmd := exec.Command(bin, args...)
			cmd.Dir = dir
			cmd.Env = append(os.Environ(), "TMPDIR="+dir)
			var stderr bytes.Buffer
			cmd.Stderr = &stderr
			err := cmd.Run()
			if ee, ok := err.(*exec.ExitError); !ok || ee.ExitCode() != tc.exit || stderr.Len() == 0 {
				t.Errorf("expected exit %d with error, got %v, stderr=%s", tc.exit, err, stderr.String())
			}
			if files, err := os.ReadDir(dir); err != nil || len(files) != 0 {
				t.Errorf("unexpected run artifacts: %v, err=%v", files, err)
			}
		})
	}
}

func newTestRunner(t *testing.T) *httptest.Server {
	t.Helper()
	root := t.TempDir()
	if err := os.Mkdir(filepath.Join(root, "main"), 0700); err != nil {
		t.Fatal(err)
	}
	var healthy atomic.Bool
	var seq atomic.Int64
	var tickets sync.Map
	mux := http.NewServeMux()
	mux.HandleFunc("GET /v1/health", func(w http.ResponseWriter, r *http.Request) {
		healthy.Store(true)
		fmt.Fprint(w, `{"ok":true,"docker":true,"run_isolation":"required","lease_protocol":3}`)
	})
	mux.HandleFunc("POST /v2/tasks/42/lease", func(w http.ResponseWriter, r *http.Request) {
		var grant map[string]any
		if err := json.NewDecoder(r.Body).Decode(&grant); err != nil {
			t.Error(err)
			w.WriteHeader(http.StatusBadRequest)
			return
		}
		digest, _ := grant["request_digest"].(string)
		if !healthy.Load() || grant["protocol"] != float64(3) || grant["isolation"] != prodsandbox.ModeRequired || digest == "" {
			t.Errorf("invalid lease grant: %v", grant)
			w.WriteHeader(http.StatusBadRequest)
			return
		}
		ticket := fmt.Sprintf("ticket-%d", seq.Add(1))
		tickets.Store(ticket, digest)
		grant["ticket"] = ticket
		_ = json.NewEncoder(w).Encode(grant)
	})
	mux.HandleFunc("POST /v2/tasks/42/exec", func(w http.ResponseWriter, r *http.Request) {
		digest, ok := tickets.LoadAndDelete(r.Header.Get("X-Safeguard-Execution-Ticket"))
		var req prodsandbox.ExecRequest
		if err := json.NewDecoder(r.Body).Decode(&req); err != nil {
			t.Error(err)
			w.WriteHeader(http.StatusBadRequest)
			return
		}
		body, _ := json.Marshal(req)
		if !ok || digest != fmt.Sprintf("%x", sha256.Sum256(body)) || req.RunDir != "main" || req.PolicyRevision != 1 || len(req.Argv) == 0 {
			t.Errorf("invalid execution assignment: ticket=%v digest=%v expected=%x run=%s rev=%d", ok, digest, sha256.Sum256(body), req.RunDir, req.PolicyRevision)
			w.WriteHeader(http.StatusConflict)
			return
		}
		// Translate the runner's absolute workspace paths into one shared temporary directory.
		for i, arg := range req.Argv {
			req.Argv[i] = strings.ReplaceAll(arg, "/workspace", root)
		}
		cmd := exec.CommandContext(r.Context(), req.Argv[0], req.Argv[1:]...)
		cmd.Dir = strings.ReplaceAll(req.Workdir, "/workspace", root)
		cmd.Env = []string{"PATH=" + os.Getenv("PATH"), "HOME=" + root, "TMPDIR=" + root}
		for k, v := range req.Env {
			cmd.Env = append(cmd.Env, k+"="+v)
		}
		var stdout, stderr bytes.Buffer
		cmd.Stdout, cmd.Stderr = &stdout, &stderr
		if err := cmd.Run(); err != nil && cmd.ProcessState == nil {
			t.Error(err)
			w.WriteHeader(http.StatusInternalServerError)
			return
		}
		_ = json.NewEncoder(w).Encode(prodsandbox.ExecResponse{
			ExitCode: cmd.ProcessState.ExitCode(), Stdout: stdout.String(), Stderr: stderr.String(),
		})
	})
	return httptest.NewServer(mux)
}

func mustJSON(s string) string {
	b, _ := json.Marshal(s)
	return string(b)
}

func jsonStr(s string) string            { b, _ := json.Marshal(s); return string(b) }
func jsonStrMap(m map[string]any) string { b, _ := json.Marshal(m); return string(b) }
func sendText(w http.ResponseWriter, txt string) {
	b, _ := json.Marshal(txt)
	_, _ = fmt.Fprintf(w, "data: {\"choices\":[{\"index\":0,\"delta\":{\"content\":%s},\"finish_reason\":\"stop\"}]}\n\ndata: [DONE]\n\n", string(b))
}
func sendBash(w http.ResponseWriter, cmd, id string) {
	args, _ := json.Marshal(map[string]string{"command": cmd})
	_, _ = fmt.Fprintf(w, "data: {\"choices\":[{\"index\":0,\"delta\":{\"tool_calls\":[{\"index\":0,\"id\":\""+id+"\",\"type\":\"function\",\"function\":{\"name\":\"bash\",\"arguments\":%s}}]}}]}\n\n", jsonStr(string(args)))
	_, _ = fmt.Fprint(w, "data: {\"choices\":[{\"index\":0,\"delta\":{},\"finish_reason\":\"tool_calls\"}]}\n\ndata: [DONE]\n\n")
}
