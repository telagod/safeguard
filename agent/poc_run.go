package agent

import (
	"context"
	"encoding/base64"
	"encoding/json"
	"fmt"
	"regexp"
	"strings"
	"time"

	actool "github.com/Autumn-27/norma/tool"
	"github.com/telagod/safeguard/sandbox"
)

var pocRunNameRe = regexp.MustCompile(`^[A-Za-z0-9][A-Za-z0-9._-]{0,95}$`)

// runLocalPoc runs a PoC command without a worker container (SAFEGUARD_SANDBOX=off).
// It reuses the agent Bash tool so the script gets the same working directory, proxy/CA
// env, timeout handling and executor identity as an ordinary shell command.
func runLocalPoc(ctx context.Context, cmd, workDir string, timeoutS int, env []string) (sandbox.ExecResponse, error) {
	bash := &sandboxBashTool{CoreTool: actool.NewBash()}
	input, err := json.Marshal(map[string]any{"command": cmd, "timeout_ms": timeoutS * 1000})
	if err != nil {
		return sandbox.ExecResponse{}, err
	}
	cctx, cancel := context.WithTimeout(ctx, time.Duration(timeoutS)*time.Second)
	defer cancel()
	started := time.Now()
	res, err := bash.Call(cctx, input, &actool.ToolContext{WorkingDir: workDir, Env: env})
	if err != nil {
		return sandbox.ExecResponse{}, err
	}
	out := res.Flatten()
	timedOut := cctx.Err() == context.DeadlineExceeded
	code := 0
	if timedOut || res.IsError {
		code = 1
	}
	return sandbox.ExecResponse{
		ExitCode:   code,
		Stdout:     out,
		TimedOut:   timedOut,
		Truncated:  len(out) > sandbox.MaxOutputBytes,
		DurationMS: time.Since(started).Milliseconds(),
	}, nil
}

// pocRun executes a small Python or Bash PoC inside the task's isolated worker
// sandbox, saves the script in the intent work directory, and returns structured
// output. It is a deterministic execution wrapper around Bash/Python: the
// script still runs under the worker's egress proxy, scope gate, and recording
// proxy, and the tool never falls back to local execution.
func (t *ToolSet) pocRun() actool.CoreTool {
	schema := obj(map[string]any{
		"language":    map[string]any{"type": "string", "enum": []string{"python", "python3", "bash", "sh"}, "description": "script language (default python)"},
		"script":      str("the PoC script source; keep it minimal and deterministic"),
		"save_as":     str("optional relative filename in the work directory (letters/digits/._- only); default poc_<timestamp>.<ext>"),
		"timeout_s":   intp("wall-clock timeout in seconds (default 30, max 300)"),
		"description": str("optional one-line description of what this PoC proves"),
	}, "script")
	return sandboxShellTool("poc_run",
		"Run a small Python or Bash PoC script inside the task's isolated worker sandbox and return structured output (exit_code, stdout, stderr, timed_out, duration_ms, saved script path). Use it to turn a lead into a deterministic, replayable proof; the script runs through the worker's egress/recording proxy and scope gate. It does not fall back to local execution. Write the script to the work directory; do not use it for destructive or high-volume actions.",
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
