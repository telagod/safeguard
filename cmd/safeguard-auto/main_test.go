package main

import (
	"encoding/json"
	"fmt"
	"net/http"
	"net/http/httptest"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"sync"
	"testing"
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
	var mu sync.Mutex
	calls := 0
	llmSrv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		mu.Lock()
		calls++
		mu.Unlock()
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
		pyPath := "/tmp/cli_e2e_poc_" + strings.TrimPrefix(strings.Split(targetSrv.URL, ":")[2], "") + ".py"
		defer func() {}()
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
	work := t.TempDir()
	bin := filepath.Join(work, "safeguard-auto")
	build := exec.Command("go", "build", "-o", bin, ".")
	if out, err := build.CombinedOutput(); err != nil {
		t.Fatalf("build binary: %v\n%s", err, out)
	}
	runDir := filepath.Join(work, "out")
	cmd := exec.Command(bin,
		"-target", targetSrv.URL,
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
