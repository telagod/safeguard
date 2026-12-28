package sandbox

import (
	"context"
	"encoding/json"
	"fmt"
	"strings"
	"time"

	kernelTool "github.com/telagod/safeguard/kernel/tool"
)

// RunnerBashConfig configures a sandboxed persistent bash tool backed by
// safeguard-runner. Every command executes inside a fresh sandboxed process
// with strict network policy; shell state (cwd and exported environment) is
// persisted in a private, randomly named 0700 state directory that is created
// on the first command and never lives in the user-visible working tree.
type RunnerBashConfig struct {
	Client *RunnerClient
	// StateDir is the sandbox-internal directory holding this tool instance's
	// private state (mode 0700). By default it is
	// "${TMPDIR:-/tmp}/.kernel-bash-<32 hex>" created with 0700 permissions and
	// claimed by a per-instance nonce; if set explicitly it must be an
	// absolute path that does not already exist.
	StateDir string
	// StateFile is retained only for API compatibility. State is always kept
	// inside StateDir and never written to an arbitrary caller-provided path
	// inside the workspace (which would clobber user files).
	StateFile      string
	// Workdir is the initial working directory inside the sandbox for this
	// instance's shell (before the model runs any cd). Empty means the
	// runner's default workdir. Distinct agents sharing a RunDir should each
	// pass a distinct Workdir so their shells start isolated.
	Workdir string
	// KillOnCancel kills the ENTIRE sandbox task (via Kill) when a bash call
	// is cancelled. Default false: never kill a shared task just to stop one
	// command (the exec TimeoutMS and context cancellation handle the call).
	KillOnCancel   bool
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

// bashStateName is the basename of the persisted shell state inside the
// private state directory.
const bashStateName = "state.sh"

// bashMkdirFailedExit is the dedicated exit status used when the state
// directory could not be created as a fresh 0700 directory (for example the
// random name already existed). The client retries with a new random name.
const bashMkdirFailedExit = 97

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
	// st.cwd starts at cfg.Workdir (when set): the first call runs there and
	// the shell reports $PWD back so later calls restore it. When empty, the
	// runner's default working directory applies.
	st := &runnerBashState{cwd: cfg.Workdir}
	mu := make(chan struct{}, 1)

	exec := func(ctx context.Context, raw json.RawMessage) (string, error) {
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

		if st.nonce == "" {
			nonce, rerr := randomStateID()
			if rerr != nil {
				return "", fmt.Errorf("generate state nonce: %w", rerr)
			}
			st.nonce = nonce
		}

		timeoutMS := int(cfg.Timeout.Milliseconds())
		if timeoutMS <= 0 {
			timeoutMS = 300_000
		}

		var res *ExecResponse
		var err error
		accepted := false
		for attempt := 0; attempt < bashMkdirRetries && !accepted; attempt++ {
			dir := st.dir
			createDir := false
			if dir == "" {
				if cfg.StateDir != "" {
					dir, err = shellStateDir(cfg.StateDir)
					if err != nil {
						return "", err
					}
					dir = shellSingleQuote(dir)
				} else {
					// Default: "$TMPDIR/.kernel-bash-<nonce>". The shell script
					// resolves TMPDIR inside the sandbox because the runner sets
					// TMPDIR to the writable run directory in strict run
					// isolation mode (where /tmp is read-only under Landlock).
					dir = shellDefaultStateDirExpr(st.nonce)
				}
				createDir = true
			}
			wrapped := buildStateWrappedCommand(dir, st.cwd, st.nonce, args.Command, createDir)
			res, err = cfg.Client.Exec(ctx, ExecRequest{
				Argv:      []string{"bash", "--noprofile", "--norc", "-c", wrapped},
				Workdir:   cfg.Workdir,
				TimeoutMS: timeoutMS,
			})
			if err != nil {
				if cfg.KillOnCancel && ctx.Err() != nil {
					_ = cfg.Client.Kill(context.Background())
				}
				return "", err
			}
			if res.ExitCode == bashMkdirFailedExit {
				if st.dir == "" {
					if cfg.StateDir != "" {
						// An explicit StateDir that already exists (or is not a
						// private 0700 dir owned by us) is never adopted.
						return "", &stateDirError{what: "StateDir", dir: dir, reason: "already exists, is not a private 0700 directory owned by this sandbox user, or is not owned by this tool instance"}
					}
					// Random name collided with a pre-planted path; retry with a
					// fresh random name instead of adopting the existing one.
					continue
				}
				// We previously used this dir, but it is gone or was tampered
				// with (e.g. the first call timed out before creating it).
				// Forget it and retry with a fresh nonce-derived name for the
				// default layout; an explicit StateDir is retried as-is and
				// fails loudly if it still cannot be created.
				st.dir = ""
				if cfg.StateDir == "" {
					if nonce, rerr := randomStateID(); rerr == nil {
						st.nonce = nonce
					}
				}
				continue
			}
			st.dir = dir
			accepted = true
		}
		if !accepted {
			return "", fmt.Errorf("sandbox bash: could not create a private state directory after %d attempts", bashMkdirRetries)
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
	}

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
		Execute: exec,
	}
}

// buildStateWrappedCommand builds the shell script run inside the sandbox:
//  1. creates this instance's private state directory with `mkdir -m 0700`
//     and verifies it is a real 0700 directory owned by us (not a symlink, not
//     pre-existing); failure exits with 97 so the client retries with another
//     random name,
//  2. sources the previous state only if the state file is a regular file in
//     that private directory (not a symlink),
//  3. restores the tracked cwd and runs the user command,
//  4. atomically rewrites state (temp file in the same 0700 dir, renamed with
//     mv which replaces a symlink rather than following it) containing `cd`
//     plus every exported variable except secret-looking names,
//  5. prints the cwd marker.
func buildStateWrappedCommand(stateDirExpr, cwd, nonce, cmd string, createDir bool) string {
	// stateDirExpr must already be a shell word: see shellLiteralStateDir or
	// shellDefaultStateDirExpr. It is resolved once into __kernel_dir before
	// the state file is sourced, so a persisted TMPDIR change cannot redirect
	// where the state is written.
	dirQ := stateDirExpr
	nonceQ := shellSingleQuote(nonce)
	persist := strings.NewReplacer("__DIR__", `"$__kernel_dir"`, "__SF__", `"$__kernel_dir"/state.sh`).Replace(bashPersistStateScript)
	steps := []string{
		`set +e`,
		`__kernel_dir=` + dirQ,
	}
	// Validate/claim the private state directory.
	if createDir {
		// A freshly created 0700 directory (mkdir fails if the path exists,
		// including a pre-planted symlink or dir), stamped with our nonce so
		// later calls can verify it is ours even if the first call timed out.
		steps = append(steps,
			`(umask 077; mkdir -m 0700 -- "$__kernel_dir" 2>/dev/null) || { [ -d "$__kernel_dir" ] && [ ! -L "$__kernel_dir" ] && [ -O "$__kernel_dir" ] && [ "$(stat -c %a -- "$__kernel_dir" 2>/dev/null)" = 700 ] && [ -f "$__kernel_dir/`+bashOwnerName+`" ] && [ ! -L "$__kernel_dir/`+bashOwnerName+`" ] && [ "$(cat -- "$__kernel_dir/`+bashOwnerName+`" 2>/dev/null)" = `+nonceQ+` ] || exit 97; }`,
		)
	} else {
		steps = append(steps,
			`[ -d "$__kernel_dir" ] && [ ! -L "$__kernel_dir" ] && [ -O "$__kernel_dir" ] && [ "$(stat -c %a -- "$__kernel_dir" 2>/dev/null)" = 700 ] || exit 97`,
			`[ -f "$__kernel_dir/`+bashOwnerName+`" ] && [ ! -L "$__kernel_dir/`+bashOwnerName+`" ] && [ "$(cat -- "$__kernel_dir/`+bashOwnerName+`" 2>/dev/null)" = `+nonceQ+` ] || exit 97`,
		)
	}
	steps = append(steps,
		// Claim ownership (idempotent; only the matching nonce is accepted).
		`[ -f "$__kernel_dir/`+bashOwnerName+`" ] && [ "$(cat -- "$__kernel_dir/`+bashOwnerName+`" 2>/dev/null)" = `+nonceQ+` ] || printf '%s\n' `+nonceQ+` > "$__kernel_dir/`+bashOwnerName+`" 2>/dev/null || exit 97`,
		`if [ -f "$__kernel_dir/state.sh" ] && [ ! -L "$__kernel_dir/state.sh" ]; then . "$__kernel_dir/state.sh" >/dev/null 2>&1 || true; fi`,
		`[ -n `+shellSingleQuote(cwd)+` ] && cd `+shellSingleQuote(cwd)+` 2>/dev/null || true`,
		`eval -- `+shellSingleQuote(cmd)+`; __kernel_rc=$?`,
		persist,
		`printf '\n__KERNEL_PWD_BEGIN__%s__KERNEL_PWD_END__\n' "$PWD"`,
		`exit $__kernel_rc`,
	)
	return strings.Join(steps, "\n")
}

// bashPersistStateScript writes cwd and exported variables into the private
// state file atomically, dropping secret-looking names.
const bashPersistStateScript = `__kernel_safe_state_name() {
  case "$1" in ''|*[!A-Za-z0-9_]*|[0-9]*) return 1 ;; esac
  local __u=${1^^}
  case "$__u" in
    SAFEGUARD_*|ANTHROPIC_*|OPENAI_*|RUNNER_TOKEN*) return 1 ;;
    *SECRET*|*TOKEN*|*PASSWORD*|*API_KEY*|*ACCESS_KEY*|*PRIVATE_KEY*) return 1 ;;
  esac
  return 0
}
if [ -d __DIR__ ] && [ ! -L __DIR__ ] && [ -O __DIR__ ] && [ "$(stat -c %a -- __DIR__ 2>/dev/null)" = 700 ]; then
  __tmp=__SF__.tmp.$$
  { printf 'cd %q\n' "$PWD"; while IFS= read -r __k; do if __kernel_safe_state_name "$__k"; then declare -px "$__k" 2>/dev/null; fi; done < <(compgen -e); } > "$__tmp" 2>/dev/null && { chmod 600 "$__tmp" 2>/dev/null; mv -f "$__tmp" __SF__ 2>/dev/null; } || rm -f "$__tmp" 2>/dev/null
fi`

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

type runnerBashState struct {
	cwd   string
	dir   string
	nonce string
}
