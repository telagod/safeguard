package agent

import (
	"context"
	"encoding/json"
	"errors"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync/atomic"
	"testing"

	"github.com/telagod/safeguard/sandbox"
	actool "github.com/Autumn-27/norma/tool"
)

func TestCustomProxyIsolationWebFetchAndSandboxFailClosed(t *testing.T) {
	var targetHits atomic.Int32
	target := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		targetHits.Add(1)
		_, _ = w.Write([]byte("DIRECT_LEAK_BODY"))
	}))
	defer target.Close()

	// Dead proxy port (connection refused). Without ProxyIsolationRequired() + DisableDirectRetry,
	// Norma would retry directly and hit target!
	deadProxy := "http://127.0.0.1:1"

	var guardPausedTask string
	SetProxyIsolationGuard(&ProxyIsolationGuard{
		IsConfigured: func() bool { return true },
		Check:        func(context.Context) error { return nil },
		OnUnavailable: func(taskID string, _ error) {
			guardPausedTask = taskID
		},
	})
	t.Cleanup(func() { SetProxyIsolationGuard(nil) })

	// 1. Even if Check() allows (e.g., proxy died right at connect), DisableDirectRetry=true
	// prevents WebFetch from falling back to direct target.
	tools := withWebFetch(context.Background(), nil, deadProxy, "")
	rawInput, _ := json.Marshal(map[string]any{"url": target.URL})
	res, err := tools[0].Call(context.Background(), rawInput, &actool.ToolContext{})
	if err != nil {
		t.Fatalf("WebFetch Call unexpected err: %v", err)
	}
	if !res.IsError || targetHits.Load() != 0 {
		t.Fatalf("WebFetch leaked directly after proxy failure: isError=%v hits=%d out=%q", res.IsError, targetHits.Load(), res.Flatten())
	}

	// 2. When Check() reports all proxies unavailable, WebFetch refuses immediately AND triggers OnUnavailable.
	SetProxyIsolationGuard(&ProxyIsolationGuard{
		IsConfigured: func() bool { return true },
		Check:        func(context.Context) error { return errors.New("proxy authentication failed (407)") },
		OnUnavailable: func(taskID string, _ error) {
			guardPausedTask = taskID
		},
	})
	ctxTask := WithSandboxRunInfo(context.Background(), SandboxRunInfo{TaskID: "99", ScopeCIDRs: []string{"127.0.0.1/32"}})
	res2, err := tools[0].Call(ctxTask, rawInput, &actool.ToolContext{})
	if err != nil {
		t.Fatalf("WebFetch blocked Call unexpected err: %v", err)
	}
	if !res2.IsError || !strings.Contains(res2.Flatten(), "proxy isolation blocked WebFetch") || guardPausedTask != "99" || targetHits.Load() != 0 {
		t.Fatalf("blocked WebFetch unexpected: res=%+v paused=%q hits=%d", res2, guardPausedTask, targetHits.Load())
	}

	// 3. ExecInSandbox also fails closed before contacting runner.
	prevEx := CurrentSandboxExecutor()
	SetSandboxExecutor(&SandboxExecutor{Mode: sandbox.ModeRequired})
	t.Cleanup(func() { SetSandboxExecutor(prevEx) })
	guardPausedTask = ""
	if _, execErr := ExecInSandbox(ctxTask, []string{"true"}, "", 1000, nil); execErr == nil || !strings.Contains(execErr.Error(), "407") || guardPausedTask != "99" {
		t.Fatalf("ExecInSandbox blocked unexpected: err=%v paused=%q", execErr, guardPausedTask)
	}
}
