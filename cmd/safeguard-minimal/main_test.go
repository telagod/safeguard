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

func TestMinimalCLIEndToEndWithRealBinary(t *testing.T) {
	if testing.Short() {
		t.Skip("short mode")
	}
	var mu sync.Mutex
	calls := 0
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		mu.Lock()
		calls++
		n := calls
		mu.Unlock()
		w.Header().Set("Content-Type", "text/event-stream")
		if n == 1 {
			_, _ = fmt.Fprintf(w, "data: {\"choices\":[{\"index\":0,\"delta\":{\"tool_calls\":[{\"index\":0,\"id\":\"call_cli_1\",\"type\":\"function\",\"function\":{\"name\":\"bash\",\"arguments\":%s}}]}}]}\n\n",
				mustJSON(`{"command":"echo CLI_E2E_OK > marker.txt && cat marker.txt"}`))
			_, _ = fmt.Fprint(w, "data: {\"choices\":[{\"index\":0,\"delta\":{},\"finish_reason\":\"tool_calls\"}]}\n\ndata: [DONE]\n\n")
			return
		}
		var body map[string]any
		_ = json.NewDecoder(r.Body).Decode(&body)
		foundResult := false
		for _, m := range body["messages"].([]any) {
			if m.(map[string]any)["role"] == "tool" && strings.Contains(m.(map[string]any)["content"].(string), "CLI_E2E_OK") {
				foundResult = true
			}
		}
		if !foundResult {
			t.Errorf("model request did not include bash output CLI_E2E_OK: %v", body["messages"])
		}
		_, _ = fmt.Fprint(w, "data: {\"choices\":[{\"index\":0,\"delta\":{\"content\":\"已完成测试。\"},\"finish_reason\":\"stop\"}]}\n\ndata: [DONE]\n\n")
	}))
	defer srv.Close()

	work := t.TempDir()
	bin := filepath.Join(work, "safeguard-minimal")
	build := exec.Command("go", "build", "-o", bin, ".")
	if out, err := build.CombinedOutput(); err != nil {
		t.Fatalf("build binary: %v\n%s", err, out)
	}

	cmd := exec.Command(bin,
		"-preset", "minimal",
		"-format", "openai", "-base-url", srv.URL+"/v1", "-key", "dummy", "-model", "test-model",
		"-cwd", work, "-session-dir", filepath.Join(work, "sessions"),
		"-prompt", "把结果写进 marker.txt 再读出来", "-max-duration", "30s",
	)
	out, err := cmd.CombinedOutput()
	if err != nil {
		t.Fatalf("binary failed: %v\n%s", err, out)
	}
	if !strings.Contains(string(out), "已完成测试。") {
		t.Fatalf("stdout missing final answer: %s", out)
	}
	b, err := os.ReadFile(filepath.Join(work, "marker.txt"))
	if err != nil || strings.TrimSpace(string(b)) != "CLI_E2E_OK" {
		t.Fatalf("bash side effect missing on disk: %q err=%v", b, err)
	}
	// Verify session JSONL was persisted.
	entries, _ := os.ReadDir(filepath.Join(work, "sessions"))
	if len(entries) != 1 {
		t.Fatalf("expected 1 session log file, got %d", len(entries))
	}
}

func mustJSON(s string) string {
	b, _ := json.Marshal(s)
	return string(b)
}

func TestMinimalCLIAutoModeContinuesUntilDone(t *testing.T) {
	var mu sync.Mutex
	calls := 0
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		mu.Lock()
		calls++
		n := calls
		mu.Unlock()
		var body map[string]any
		_ = json.NewDecoder(r.Body).Decode(&body)
		tools := body["tools"].([]any)
		if len(tools) != 2 {
			t.Errorf("auto mode must still expose exactly 2 tools, got %d", len(tools))
		}
		w.Header().Set("Content-Type", "text/event-stream")
		switch n {
		case 1:
			// Premature stop without any tool call.
			_, _ = fmt.Fprint(w, "data: {\"choices\":[{\"index\":0,\"delta\":{\"content\":\"我先看看目标情况。\"},\"finish_reason\":\"stop\"}]}\n\ndata: [DONE]\n\n")
		case 2:
			// After nudge: run bash.
			_, _ = fmt.Fprintf(w, "data: {\"choices\":[{\"index\":0,\"delta\":{\"tool_calls\":[{\"index\":0,\"id\":\"call_a1\",\"type\":\"function\",\"function\":{\"name\":\"bash\",\"arguments\":%s}}]}}]}\n\n",
				mustJSON(`{"command":"echo AUTO_VERIFIED"}`))
			_, _ = fmt.Fprint(w, "data: {\"choices\":[{\"index\":0,\"delta\":{},\"finish_reason\":\"tool_calls\"}]}\n\ndata: [DONE]\n\n")
		case 3:
			// Stop with tool work but no DONE -> verify continuation.
			_, _ = fmt.Fprint(w, "data: {\"choices\":[{\"index\":0,\"delta\":{\"content\":\"看到输出 AUTO_VERIFIED 了。\"},\"finish_reason\":\"stop\"}]}\n\ndata: [DONE]\n\n")
		default:
			_, _ = fmt.Fprint(w, "data: {\"choices\":[{\"index\":0,\"delta\":{\"content\":\"验证通过，目标正常返回 AUTO_VERIFIED。\\nDONE: 目标可用\"},\"finish_reason\":\"stop\"}]}\n\ndata: [DONE]\n\n")
		}
	}))
	defer srv.Close()

	work := t.TempDir()
	bin := filepath.Join(work, "safeguard-minimal")
	if out, err := exec.Command("go", "build", "-o", bin, ".").CombinedOutput(); err != nil {
		t.Fatalf("build: %v\n%s", err, out)
	}
	cmd := exec.Command(bin,
		"-auto", "-preset", "minimal", "-format", "openai", "-base-url", srv.URL+"/v1", "-key", "dummy", "-model", "m",
		"-cwd", work, "-prompt", "检查目标并给出结果", "-max-duration", "20s",
	)
	out, err := cmd.CombinedOutput()
	if err != nil {
		t.Fatalf("auto CLI failed: %v\n%s", err, out)
	}
	if !strings.Contains(string(out), "DONE: 目标可用") || !strings.Contains(string(out), "done=true") {
		t.Fatalf("expected DONE result, got:\n%s", out)
	}
}
