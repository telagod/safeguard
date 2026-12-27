package sandbox

import (
	"context"
	"encoding/json"
	"fmt"
	"path/filepath"
	"strings"
	"sync"
	"time"

	kernelTool "github.com/telagod/safeguard/kernel/tool"
)

// RunnerBashConfig configures a sandboxed persistent bash tool backed by
// safeguard-runner. Every command executes inside a fresh sandboxed process
// with strict network policy; shell state (cwd and exported environment) is
// persisted via a dot-state file inside the run directory, giving the model
// DSH's persistent bash semantics without a long-lived privileged PTY.
type RunnerBashConfig struct {
	Client         *RunnerClient
	StateFile      string        // default ".kernel_bash_state.sh" relative to run cwd
	Timeout        time.Duration // default 300s
	MaxOutputChars int           // default 16000
	Description    string
}

const defaultSandboxBashDescription = `Run commands in a persistent bash shell inside an isolated sandbox
* When invoking this tool, the contents of the "command" parameter does NOT need to be XML-escaped.
* Working directory and exported environment variables persist across command calls.
* Network access is controlled by the sandbox network policy.
* To inspect a particular line range of a file, e.g. lines 10-25, try 'sed -n 10,25p /path/to/the/file'.
* Please avoid commands that may produce a very large amount of output.
* Please run long lived commands in the background (redirect output to a file, e.g. 'nohup cmd > out.log 2>&1 &').`

// NewRunnerBashTool builds the model-facing `bash` tool executing in the sandbox.
// Each tool instance serializes its own calls and tracks cwd across calls so
// shell semantics stay persistent even across runner worker restarts.
func NewRunnerBashTool(cfg RunnerBashConfig) *kernelTool.Tool {
	if cfg.Timeout <= 0 {
		cfg.Timeout = 300 * time.Second
	}
	if cfg.MaxOutputChars <= 0 {
		cfg.MaxOutputChars = 16000
	}
	if cfg.Description == "" {
		cfg.Description = defaultSandboxBashDescription
	}
	baseDir := cfg.Client.Workdir
	if baseDir == "" {
		baseDir = "/workspace"
	}
	stFile := cfg.StateFile
	if stFile == "" {
		stFile = ".kernel_bash_state.sh"
	}
	if !filepath.IsAbs(stFile) {
		stFile = filepath.Join(baseDir, stFile)
	}
	envBaseFile := stFile + ".base_env"

	// Per-instance serialized state.
	st := &runnerBashState{cwd: baseDir}
	mu := make(chan struct{}, 1)
	var envInit sync.Once

	return &kernelTool.Tool{
		Name:            "bash",
		Description:     cfg.Description,
		ConcurrencySafe: false,
		Parameters: map[string]any{
			"type": "object",
			"properties": map[string]any{
				"command": map[string]any{
					"type":        "string",
					"description": "The bash command to run. Relative path is preferred in the command.",
				},
			},
			"required": []string{"command"},
		},
		Execute: func(ctx context.Context, raw json.RawMessage) (string, error) {
			var args struct {
				Command string `json:"command"`
			}
			if err := json.Unmarshal(raw, &args); err != nil {
				return "", fmt.Errorf("invalid arguments: %w", err)
			}
			if strings.TrimSpace(args.Command) == "" {
				return "", fmt.Errorf("command must be a non-empty string")
			}
			select {
			case mu <- struct{}{}:
				defer func() { <-mu }()
			case <-ctx.Done():
				return "", ctx.Err()
			}

			// Record initial environment variable names once (never persisted in
			// state files so host/sandbox-injected secrets cannot leak to disk).
			envInit.Do(func() {
				snapshot := `compgen -e | sort > ` + shellSingleQuote(envBaseFile) + ` 2>/dev/null || true`
				_, _ = cfg.Client.Exec(ctx, ExecRequest{
					Argv:      []string{"bash", "--noprofile", "--norc", "-c", snapshot},
					TimeoutMS: 15_000,
				})
			})

			wrapped := buildStateWrappedCommand(stFile, envBaseFile, st.cwd, args.Command)
			timeoutMS := int(cfg.Timeout.Milliseconds())

			res, err := cfg.Client.Exec(ctx, ExecRequest{
				Argv:      []string{"bash", "--noprofile", "--norc", "-c", wrapped},
				TimeoutMS: timeoutMS,
			})
			if err != nil {
				if ctx.Err() != nil {
					_ = cfg.Client.Kill(context.Background())
				}
				return "", err
			}
			out, newCWD := parseStateOutput(res.Stdout)
			if newCWD != "" {
				st.cwd = newCWD
			}
			if res.Stderr != "" {
				if out != "" {
					out += "\n"
				}
				out += res.Stderr
			}
			if res.TimedOut {
				return fmt.Sprintf("Your command timed out after %d seconds. Below is partial output:\n%s\nThe persistent bash shell state was preserved.",
					int(cfg.Timeout/time.Second), clipRunes(out, cfg.MaxOutputChars)), nil
			}
			rendered := clipRunes(out, cfg.MaxOutputChars)
			if res.ExitCode != 0 {
				if rendered != "" {
					rendered += fmt.Sprintf("\n[exit code: %d]", res.ExitCode)
				} else {
					rendered = fmt.Sprintf("[exit code: %d]", res.ExitCode)
				}
			}
			if rendered == "" {
				rendered = "(no output)"
			}
			return rendered, nil
		},
	}
}

func buildStateWrappedCommand(stateFile, envBaseFile, cwd, cmd string) string {
	sfQ := shellSingleQuote(stateFile)
	baseQ := shellSingleQuote(envBaseFile)
	return strings.Join([]string{
		`if [ -f ` + sfQ + ` ]; then . ` + sfQ + ` >/dev/null 2>&1 || true; fi`,
		`cd ` + shellSingleQuote(cwd) + ` 2>/dev/null || true`,
		`eval -- ` + shellSingleQuote(cmd) + `; __kernel_rc=$?`,
		// Persist cwd plus ONLY variables introduced after initial environment
		// snapshot (prevents sandbox/runner secrets from being written to state file).
		`{ printf 'cd %s\n' "$PWD"; comm -13 ` + baseQ + ` <(compgen -e | sort) 2>/dev/null | while read -r __k; do declare -px "$__k" 2>/dev/null; done; } > ` + sfQ + ` 2>/dev/null || true`,
		`printf '\n__KERNEL_PWD_BEGIN__%s__KERNEL_PWD_END__\n' "$PWD"`,
		`exit $__kernel_rc`,
	}, "\n")
}

func parseStateOutput(stdout string) (body, cwd string) {
	start := strings.LastIndex(stdout, "__KERNEL_PWD_BEGIN__")
	if start < 0 {
		return stdout, ""
	}
	end := strings.Index(stdout[start:], "__KERNEL_PWD_END__")
	if end < 0 {
		return stdout, ""
	}
	cwd = stdout[start+len("__KERNEL_PWD_BEGIN__") : start+end]
	body = strings.TrimSuffix(stdout[:start], "\n")
	return body, cwd
}

func shellSingleQuote(s string) string {
	return `'` + strings.ReplaceAll(s, `'`, `'\''`) + `'`
}

func clipRunes(s string, maxChars int) string {
	r := []rune(s)
	if len(r) <= maxChars {
		return s
	}
	return string(r[:maxChars]) + "\n<response clipped>"
}

type runnerBashState struct{ cwd string }

// encode/quote helpers for robust persistence of cwd.
func shellSingleQuoteSafe(s string) string { return shellSingleQuote(s) }
