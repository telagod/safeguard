package agent

import (
	"bytes"
	"context"
	"encoding/base64"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"os/exec"
	"regexp"
	"strings"
	"time"

	actool "github.com/Autumn-27/norma/tool"
	"github.com/telagod/safeguard/sandbox"
)

var pocRunNameRe = regexp.MustCompile(`^[A-Za-z0-9][A-Za-z0-9._-]{0,95}$`)

// runLocalPoc runs a PoC command without a worker container (SAFEGUARD_SANDBOX=off).
// It spawns the same `bash -c` the agent Bash tool uses (so the installed exec
// shim, the working directory and the task env apply), keeps stdout and stderr
// apart and reports the real exit code, like the worker path.
func runLocalPoc(ctx context.Context, cmd, workDir string, timeoutS int, env []string) (sandbox.ExecResponse, error) {
	if err := CheckProxyIsolation(ctx); err != nil {
		return sandbox.ExecResponse{}, err
	}
	if workDir == "" {
		// Never drop the generated PoC script into the panel's own cwd.
		workDir = os.TempDir()
	}
	cctx, cancel := context.WithTimeout(ctx, time.Duration(timeoutS)*time.Second)
	defer cancel()
	started := time.Now()
	c := exec.CommandContext(cctx, "bash", "-c", cmd)
	c.Dir = workDir
	c.Env = mergeEnv(os.Environ(), env)
	var stdout, stderr bytes.Buffer
	c.Stdout, c.Stderr = &stdout, &stderr
	err := c.Run()
	resp := sandbox.ExecResponse{
		Stdout:     stdout.String(),
		Stderr:     stderr.String(),
		TimedOut:   cctx.Err() == context.DeadlineExceeded,
		DurationMS: time.Since(started).Milliseconds(),
	}
	switch {
	case resp.TimedOut:
		resp.ExitCode = 124
	case err != nil:
		var ee *exec.ExitError
		if errors.As(err, &ee) {
			resp.ExitCode = ee.ExitCode()
		} else {
			return sandbox.ExecResponse{}, err
		}
	}
	if len(resp.Stdout) > sandbox.MaxOutputBytes {
		resp.Stdout, resp.Truncated = resp.Stdout[:sandbox.MaxOutputBytes], true
	}
	if len(resp.Stderr) > sandbox.MaxOutputBytes {
		resp.Stderr, resp.Truncated = resp.Stderr[:sandbox.MaxOutputBytes], true
	}
	return resp, nil
}

// mergeEnv layers extra KEY=VALUE overrides over the process environment,
// dropping earlier entries for the same key (last-wins for child processes).
func mergeEnv(base, extra []string) []string {
	override := make(map[string]bool, len(extra))
	for _, kv := range extra {
		if i := strings.IndexByte(kv, '='); i > 0 {
			override[kv[:i]] = true
		}
	}
	out := make([]string, 0, len(base)+len(extra))
	for _, kv := range base {
		if i := strings.IndexByte(kv, '='); i > 0 && override[kv[:i]] {
			continue
		}
		out = append(out, kv)
	}
	return append(out, extra...)
}

// pocRun executes a small Python or Bash PoC inside the task's isolated worker
// sandbox, saves the script in the intent work directory, and returns structured
// output. It is a deterministic execution wrapper around Bash/Python: the
// script still runs under the worker's egress proxy, scope gate, and recording
// proxy. With SAFEGUARD_SANDBOX=off there is no worker, so it runs locally in
// the panel process (same bash, cwd and env as the agent Bash tool).
func (t *ToolSet) pocRun() actool.CoreTool {
	schema := obj(map[string]any{
		"language":    map[string]any{"type": "string", "enum": []string{"python", "python3", "bash", "sh"}, "description": "script language (default python)"},
		"script":      str("the PoC script source; keep it minimal and deterministic"),
		"save_as":     str("optional relative filename in the work directory (letters/digits/._- only); default poc_<timestamp>.<ext>"),
		"timeout_s":   intp("wall-clock timeout in seconds (default 30, max 300)"),
		"description": str("optional one-line description of what this PoC proves"),
	}, "script")
	return sandboxShellTool("poc_run",
		"Run a small Python or Bash PoC script inside the task's isolated worker sandbox and return structured output (exit_code, stdout, stderr, timed_out, duration_ms, saved script path). Use it to turn a lead into a deterministic, replayable proof; the script runs through the worker's egress/recording proxy and scope gate (with SAFEGUARD_SANDBOX=off it runs in the panel process's own container). Write the script to the work directory; do not use it for destructive or high-volume actions.",
		schema, false, func(ctx context.Context, in json.RawMessage, tc *actool.ToolContext) (actool.Result, error) {
			var a struct {
				Language    string `json:"language"`
				Script      string `json:"script"`
				SaveAs      string `json:"save_as"`
				TimeoutS    int    `json:"timeout_s"`
				Description string `json:"description"`
			}
			if err := json.Unmarshal(in, &a); err != nil {
				return actool.Errorf("invalid input: " + err.Error()), nil
			}
			script := strings.TrimSpace(a.Script)
			if script == "" {
				return actool.Errorf("script is required"), nil
			}
			if len(script) > 256<<10 {
				return actool.Errorf("script is too large (max 256 KiB)"), nil
			}
			lang := strings.ToLower(strings.TrimSpace(a.Language))
			if lang == "" {
				lang = "python"
			}
			var interp, ext string
			switch lang {
			case "python", "python3":
				interp, ext = "python3", ".py"
			case "bash", "sh":
				interp, ext = "bash", ".sh"
			default:
				return actool.Errorf("language must be python, python3, bash, or sh"), nil
			}
			name := strings.TrimSpace(a.SaveAs)
			if name == "" {
				name = fmt.Sprintf("poc_%d%s", time.Now().UnixNano(), ext)
			} else if !pocRunNameRe.MatchString(name) || strings.Contains(name, "..") {
				return actool.Errorf("save_as must be a simple relative filename (letters/digits/._- only)"), nil
			}
			timeoutS := a.TimeoutS
			if timeoutS <= 0 {
				timeoutS = 30
			}
			if timeoutS > 300 {
				timeoutS = 300
			}
			b64 := base64.StdEncoding.EncodeToString([]byte(script))
			cmd := fmt.Sprintf("printf '%%s' '%s' | base64 -d > '%s' && %s '%s'", b64, name, interp, name)
			workDir := ""
			var env []string
			if tc != nil {
				workDir = tc.WorkingDir
				env = tc.Env
			}
			var resp sandbox.ExecResponse
			if SandboxRequired() {
				var err error
				resp, err = ExecInSandbox(ctx, []string{"bash", "-c", cmd}, workDir, timeoutS*1000, env)
				if err != nil {
					return actool.Errorf("poc_run: sandbox execution failed: " + err.Error()), nil
				}
			} else {
				// SAFEGUARD_SANDBOX=off: no worker container exists, so run the
				// script through the same local Bash path the agent's Bash tool
				// uses (working dir, proxy/CA env, executor drop).
				var err error
				resp, err = runLocalPoc(ctx, cmd, workDir, timeoutS, env)
				if err != nil {
					return actool.Errorf("poc_run: local execution failed: " + err.Error()), nil
				}
			}
			out := map[string]any{
				"ok":          resp.ExitCode == 0 && !resp.TimedOut,
				"exit_code":   resp.ExitCode,
				"timed_out":   resp.TimedOut,
				"truncated":   resp.Truncated,
				"duration_ms": resp.DurationMS,
				"language":    lang,
				"script":      name,
				"stdout":      resp.Stdout,
				"stderr":      resp.Stderr,
			}
			if strings.TrimSpace(a.Description) != "" {
				out["description"] = strings.TrimSpace(a.Description)
			}
			return jsonResult(out)
		})
}
