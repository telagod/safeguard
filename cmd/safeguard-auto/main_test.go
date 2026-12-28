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
		n := calls
		mu.Unlock()
		w.Header().Set("Content-Type", "text/event-stream")
		if n == 1 {
			verifyCmd := "curl -s -i " + targetSrv.URL + "/api/orders"
			// Note: only tool calls in assistant turn 1 -> tool runs and output comes back in turn 2.
			args, _ := json.Marshal(map[string]string{"command": verifyCmd})
			_, _ = fmt.Fprintf(w, "data: {\"choices\":[{\"index\":0,\"delta\":{\"tool_calls\":[{\"index\":0,\"id\":\"call_1\",\"type\":\"function\",\"function\":{\"name\":\"bash\",\"arguments\":%s}}]}}]}\n\n", mustJSON(string(args)))
			_, _ = fmt.Fprint(w, "data: {\"choices\":[{\"index\":0,\"delta\":{},\"finish_reason\":\"tool_calls\"}]}\n\ndata: [DONE]\n\n")
			return
		}
		if n == 2 {
			verifyCmd := "curl -s -i " + targetSrv.URL + "/api/orders"
			claim := fmt.Sprintf(`CLAIM: {"kind":"vuln","target":%q,"vuln_class":"unauth_api","location":"/api/orders","title":"订单接口未授权","plain":"不用登录就能查到订单号和手机号","fix":"给接口加登录鉴权","verify_cmd":%q,"expect_status":200,"expect_contains":"13912345678"}`, targetSrv.URL+"/api/orders", verifyCmd)
			bodyText := "已确认未授权读取：\n" + claim
			b, _ := json.Marshal(bodyText)
			_, _ = fmt.Fprintf(w, "data: {\"choices\":[{\"index\":0,\"delta\":{\"content\":%s},\"finish_reason\":\"stop\"}]}\n\ndata: [DONE]\n\n", string(b))
			return
		}
		b, _ := json.Marshal("战果已获宿主独立验证。DONE: 找到一个订单接口未授权泄露问题")
		_, _ = fmt.Fprintf(w, "data: {\"choices\":[{\"index\":0,\"delta\":{\"content\":%s},\"finish_reason\":\"stop\"}]}\n\ndata: [DONE]\n\n", string(b))
	}))
	defer llmSrv.Close()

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
		t.Fatalf("expected verified loot in report.md:\n%s", md)
	}
	if strings.Contains(string(out), "dummy-test-key") {
		t.Fatalf("LLM API key leaked into CLI output")
	}
}

func mustJSON(s string) string {
	b, _ := json.Marshal(s)
	return string(b)
}
