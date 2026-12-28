// Package sandbox provides execution backends for the minimal kernel.
//
// The core kernel never enforces interactive approvals. Safety comes from the
// execution backend: a BashBackend or FSExecutor can run every command inside
// an isolated sandbox (safeguard-runner Docker workers with network egress
// policy) while keeping shell state (cwd and exported environment) persistent
// across calls via a state file inside the sandbox workspace.
package sandbox

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"strings"
	"time"
)

// ExecRequest is the runner /v1/tasks/{id}/exec request body.
type ExecRequest struct {
	Argv              []string          `json:"argv"`
	Workdir           string            `json:"workdir,omitempty"`
	RunDir            string            `json:"run_dir,omitempty"`
	TimeoutMS         int               `json:"timeout_ms,omitempty"`
	Env               map[string]string `json:"env,omitempty"`
	ScopeDomains      []string          `json:"scope_domains,omitempty"`
	ScopeCIDRs        []string          `json:"scope_cidrs,omitempty"`
	AllowPublicEgress bool              `json:"allow_public_egress,omitempty"`
}

// ExecResponse is the runner /v1/tasks/{id}/exec response body.
type ExecResponse struct {
	ExitCode   int    `json:"exit_code"`
	Stdout     string `json:"stdout"`
	Stderr     string `json:"stderr"`
	Truncated  bool   `json:"truncated"`
	TimedOut   bool   `json:"timed_out"`
	DurationMS int64  `json:"duration_ms"`
}

// RunnerClient executes commands through a safeguard-runner instance.
type RunnerClient struct {
	BaseURL string // e.g. http://safeguard-runner:8789
	Token   string // bearer token (SAFEGUARD_RUNNER_TOKEN)
	TaskID  string // sandbox task id (numeric string or task id)
	RunDir  string // assigned run leaf, e.g. "main" or "i42" (optional)
	// Workdir is the working directory passed to runner (defaults to RunDir / workspace path).
	Workdir string
	// Network policy for spawned workers (scope domains / CIDRs / public egress).
	ScopeDomains      []string
	ScopeCIDRs        []string
	AllowPublicEgress bool
	// HTTPClient is optional; default has no total timeout (per-exec timeout applies).
	HTTPClient *http.Client
	// ExecFn, when non-nil, replaces the raw HTTP /v1/exec transport. Production
	// callers inject a protocol-3 lease adapter (wrapping sandbox.Client.Exec)
	// here so strict run_isolation=required runners accept every command while
	// tools keep using this package's RunnerBash/RunnerEditor abstractions.
	ExecFn func(ctx context.Context, req ExecRequest) (*ExecResponse, error)
}

// Exec runs one command inside the sandbox with hard sandbox + network policy.
func (c *RunnerClient) Exec(ctx context.Context, req ExecRequest) (*ExecResponse, error) {
	if req.RunDir == "" {
		req.RunDir = c.RunDir
	}
	if req.Workdir == "" {
		req.Workdir = c.Workdir
	}
	if req.ScopeDomains == nil {
		req.ScopeDomains = c.ScopeDomains
	}
	if req.ScopeCIDRs == nil {
		req.ScopeCIDRs = c.ScopeCIDRs
	}
	if !req.AllowPublicEgress {
		req.AllowPublicEgress = c.AllowPublicEgress
	}
	if c.ExecFn != nil {
		return c.ExecFn(ctx, req)
	}
	if strings.TrimSpace(c.BaseURL) == "" {
		return nil, errors.New("sandbox runner base URL is required")
	}
	if c.TaskID == "" {
		return nil, errors.New("sandbox task id is required")
	}

	body, err := json.Marshal(req)
	if err != nil {
		return nil, err
	}
	u := strings.TrimRight(c.BaseURL, "/") + "/v1/tasks/" + c.TaskID + "/exec"
	httpReq, err := http.NewRequestWithContext(ctx, http.MethodPost, u, bytes.NewReader(body))
	if err != nil {
		return nil, err
	}
	httpReq.Header.Set("Content-Type", "application/json")
	if c.Token != "" {
		httpReq.Header.Set("Authorization", "Bearer "+c.Token)
	}
	hc := c.HTTPClient
	if hc == nil {
		hc = &http.Client{Timeout: time.Duration(req.TimeoutMS+30_000) * time.Millisecond}
	}
	resp, err := hc.Do(httpReq)
	if err != nil {
		return nil, err
	}
	defer resp.Body.Close()
	raw, _ := io.ReadAll(io.LimitReader(resp.Body, 64<<20))
	if resp.StatusCode < 200 || resp.StatusCode >= 300 {
		return nil, fmt.Errorf("runner exec HTTP %d: %s", resp.StatusCode, truncateStr(string(raw), 1000))
	}
	var out ExecResponse
	if err := json.Unmarshal(raw, &out); err != nil {
		return nil, fmt.Errorf("decode runner exec response: %w", err)
	}
	return &out, nil
}

// Kill aborts all running commands in the sandbox task.
func (c *RunnerClient) Kill(ctx context.Context) error {
	u := strings.TrimRight(c.BaseURL, "/") + "/v1/tasks/" + c.TaskID + "/kill"
	httpReq, err := http.NewRequestWithContext(ctx, http.MethodPost, u, strings.NewReader("{}"))
	if err != nil {
		return err
	}
	if c.Token != "" {
		httpReq.Header.Set("Authorization", "Bearer "+c.Token)
	}
	hc := c.HTTPClient
	if hc == nil {
		hc = &http.Client{Timeout: 15 * time.Second}
	}
	resp, err := hc.Do(httpReq)
	if err != nil {
		return err
	}
	defer resp.Body.Close()
	_, _ = io.Copy(io.Discard, io.LimitReader(resp.Body, 1<<20))
	if resp.StatusCode >= 300 {
		return fmt.Errorf("runner kill HTTP %d", resp.StatusCode)
	}
	return nil
}

func truncateStr(s string, n int) string {
	if len(s) <= n {
		return s
	}
	return s[:n]
}
