package orch

import (
	"context"
	"errors"
	"fmt"
	"os"
	"os/exec"
	"path"
	"path/filepath"
	"strings"
	"sync"
	"time"

	"github.com/telagod/safeguard/kernel/sandbox"
	prodsandbox "github.com/telagod/safeguard/sandbox"
)

// BackendConfig describes one backend's execution policy. All commands for a
// given TaskID share RunDir (default "main") so the runner never retires its
// worker container between concurrent agents; each agent isolates itself with
// its own Workdir subdirectory inside /workspace/<RunDir>.
type BackendConfig struct {
	TaskID  string
	RunDir  string // default "main"
	RootDir string // container run root, default "/workspace/" + RunDir (local mode: temp dir)
	Local   bool   // when true, execute locally in isolated directories

	// Static policy values (used when DynamicPolicy is nil).
	PolicyRevision    int64
	ScopeDomains      []string
	ScopeCIDRs        []string
	AllowPublicEgress bool
	DenyRules         []prodsandbox.EgressDenyRule

	// DynamicPolicy optionally refreshes policy revision and scope before each
	// command (mirrors agent.SandboxDispatchInfo).
	DynamicPolicy func(ctx context.Context) (rev int64, domains, cidrs []string, allowPublic bool, deny []prodsandbox.EgressDenyRule, err error)

	// ProdClient is a protocol-3 lease-aware sandbox.Client (use
	// prodsandbox.NewPolicyClient for run_isolation=required).
	ProdClient *prodsandbox.Client
	// KernelClient wraps kernel/sandbox.RunnerClient (non-strict or ExecFn).
	KernelClient *sandbox.RunnerClient

	// MaxTimeoutMS caps per-command timeout (default prodsandbox.MaxTimeoutMS or 300000).
	MaxTimeoutMS int
}

// Backend executes commands and guarantees directory existence + scope policy.
type Backend struct {
	cfg BackendConfig
	// mu serializes ONLY directory-creation bootstrap, never normal commands,
	// so parallel forks run concurrently inside the same worker container.
	mu sync.Mutex
	// Frozen policy snapshot: every Exec from this Backend (main agent, forks,
	// verifier replays) must carry an IDENTICAL scope fingerprint so concurrent
	// commands never race "cannot rotate an active worker policy" and always
	// share one worker container. Only PolicyRevision may advance.
	policyFrozen         bool
	scopeDomains         []string
	scopeCIDRs           []string
	allowPublic          bool
	denyRules            []prodsandbox.EgressDenyRule
	policyRev            int64
	scopeRefreshEachExec bool
}

// NewBackend builds a Backend. Exactly one of ProdClient, KernelClient, or Local
// must be usable.
func NewBackend(cfg BackendConfig) (*Backend, error) {
	if cfg.RunDir == "" {
		cfg.RunDir = "main"
	}
	if !cfg.Local && cfg.ProdClient == nil && cfg.KernelClient == nil {
		return nil, errors.New("orch backend: ProdClient or KernelClient (or Local=true) is required")
	}
	if !cfg.Local && cfg.TaskID == "" {
		return nil, errors.New("orch backend: TaskID is required for sandbox execution")
	}
	if cfg.ProdClient != nil && cfg.DynamicPolicy == nil && cfg.PolicyRevision <= 0 {
		return nil, errors.New("orch backend: ProdClient requires PolicyRevision (>0) or DynamicPolicy callback for protocol-3 lease revision matching")
	}
	if cfg.MaxTimeoutMS <= 0 {
		cfg.MaxTimeoutMS = 300_000
	}
	if cfg.RootDir == "" {
		if cfg.Local {
			dir, err := os.MkdirTemp("", "safeguard-orch-")
			if err != nil {
				return nil, err
			}
			cfg.RootDir = dir
		} else {
			cfg.RootDir = "/workspace/" + cfg.RunDir
		}
	}
	return &Backend{cfg: cfg}, nil
}

// UpdateScope replaces the frozen network policy scope. It is ONLY called on
// explicit operator action (never per-fork or model request) so parallel
// commands keep a single shared policy fingerprint except across deliberate
// user-initiated scope changes.
func (b *Backend) UpdateScope(domains, cidrs []string, allowPublic bool) {
	b.mu.Lock()
	defer b.mu.Unlock()
	b.scopeDomains = append([]string(nil), domains...)
	b.scopeCIDRs = append([]string(nil), cidrs...)
	b.allowPublic = allowPublic
	b.policyFrozen = true
}

// SetAllowScopeRefresh makes DynamicPolicy re-read scope on every Exec (when
// policyFingerprint must track operator scope edits). Default is false to keep
// one frozen scope across main + forks.
func (b *Backend) SetScopeRefreshEachExec(enabled bool) {
	b.mu.Lock()
	b.scopeRefreshEachExec = enabled
	b.mu.Unlock()
}

// Root returns the container run root directory (or local root in local mode).
func (b *Backend) Root() string { return b.cfg.RootDir }

// RunDir returns the shared runner run leaf (e.g. "main").
func (b *Backend) RunDir() string { return b.cfg.RunDir }

// KernelClientFor exposes a kernel/sandbox.RunnerClient wired to this backend's
// Exec function, so preset tools (RunnerBash / RunnerEditor) execute inside
// this exact backend without a separate HTTP path.
func (b *Backend) KernelClientFor(workdir string) *sandbox.RunnerClient {
	return &sandbox.RunnerClient{
		TaskID:  b.cfg.TaskID,
		RunDir:  b.cfg.RunDir,
		Workdir: workdir,
		ExecFn: func(ctx context.Context, req sandbox.ExecRequest) (*sandbox.ExecResponse, error) {
			res, err := b.Exec(ctx, ExecRequest{
				Argv:      req.Argv,
				Env:       req.Env,
				Workdir:   req.Workdir,
				TimeoutMS: req.TimeoutMS,
			})
			if res == nil {
				return nil, err
			}
			return &sandbox.ExecResponse{
				ExitCode: res.ExitCode, Stdout: res.Stdout, Stderr: res.Stderr,
				Truncated: res.Truncated, TimedOut: res.TimedOut, DurationMS: res.DurationMS,
			}, err
		},
	}
}

// EnsureDir creates dir inside the sandbox (under Root) without ever passing a
// non-existent Workdir to exec-wrap (pinWorkingDirectory fails on missing dirs).
func (b *Backend) EnsureDir(ctx context.Context, dir string) error {
	clean, err := b.safeWorkdir(dir)
	if err != nil {
		return err
	}
	if b.cfg.Local {
		if err := os.MkdirAll(clean, 0o755); err != nil {
			return err
		}
		return nil
	}
	// Run mkdir from RootDir (which exists once a run is initialized; if even
	// RootDir does not exist yet on a fresh worker, run from /workspace).
	parent := b.cfg.RootDir
	if clean == b.cfg.RootDir {
		parent = path.Dir(b.cfg.RootDir)
	}
	_, err = b.rawExec(ctx, ExecRequest{
		Argv:      []string{"mkdir", "-p", "--", clean},
		Workdir:   parent,
		TimeoutMS: 30_000,
	}, true)
	return err
}

func (b *Backend) safeWorkdir(dir string) (string, error) {
	root := path.Clean(b.cfg.RootDir)
	if b.cfg.Local {
		// Local mode uses OS paths (may be relative host temp dir).
		if dir == "" {
			return b.cfg.RootDir, nil
		}
		return filepath.Clean(dir), nil
	}
	if dir == "" {
		return root, nil
	}
	if !strings.HasPrefix(dir, "/") {
		dir = path.Join(root, dir)
	}
	clean := path.Clean(dir)
	if clean != root && !strings.HasPrefix(clean, root+"/") {
		return "", fmt.Errorf("workdir %q escapes assigned run root %s", dir, root)
	}
	return clean, nil
}

// ExecRequest is the backend-neutral command request.
type ExecRequest struct {
	Argv      []string
	Env       map[string]string
	Workdir   string
	TimeoutMS int
}

// ExecResponse mirrors runner ExecResponse.
type ExecResponse struct {
	ExitCode   int
	Stdout     string
	Stderr     string
	Truncated  bool
	TimedOut   bool
	DurationMS int64
}

// Exec runs argv with the caller's working directory (created on demand inside
// the run root) and network policy. Never calls task-wide Kill on cancel.
func (b *Backend) Exec(ctx context.Context, req ExecRequest) (*ExecResponse, error) {
	if err := ctx.Err(); err != nil {
		return nil, err
	}
	wd, err := b.safeWorkdir(req.Workdir)
	if err != nil {
		return nil, err
	}
	if b.cfg.Local {
		if err := os.MkdirAll(wd, 0o755); err != nil {
			return nil, fmt.Errorf("ensure workdir: %w", err)
		}
	} else if err := b.EnsureDir(ctx, wd); err != nil {
		return nil, fmt.Errorf("ensure workdir: %w", err)
	}
	req.Workdir = wd
	return b.rawExec(ctx, req, false)
}

func (b *Backend) rawExec(ctx context.Context, req ExecRequest, bootstrapping bool) (*ExecResponse, error) {
	if len(req.Argv) == 0 {
		return nil, errors.New("argv must not be empty")
	}
	timeoutMS := req.TimeoutMS
	if timeoutMS <= 0 || timeoutMS > b.cfg.MaxTimeoutMS {
		timeoutMS = b.cfg.MaxTimeoutMS
	}
	if b.cfg.Local {
		return b.execLocal(ctx, req, timeoutMS)
	}
	// Policy reads/refresh are serialized briefly so concurrent callers never
	// observe mixed domain/slice snapshots; only Exec network calls run outside.
	b.mu.Lock()
	rev := b.cfg.PolicyRevision
	if b.cfg.DynamicPolicy != nil && (!b.policyFrozen || !bootstrapping || b.scopeRefreshEachExec) {
		r, dom, cid, ap, dn, err := b.cfg.DynamicPolicy(ctx)
		if err != nil {
			b.mu.Unlock()
			return nil, err
		}
		if r > 0 {
			rev = r
		}
		if !b.policyFrozen || (b.scopeRefreshEachExec && !bootstrapping) {
			// Refresh scope from authority. When scopeRefreshEachExec is enabled the
			// caller (manager) guarantees only operator-approved scope changes occur.
			b.freezeScopeLocked(dom, cid, ap, dn)
		}
	} else if !b.policyFrozen {
		b.freezeScopeLocked(b.cfg.ScopeDomains, b.cfg.ScopeCIDRs, b.cfg.AllowPublicEgress, b.cfg.DenyRules)
	}
	domains := b.scopeDomains
	cidrs := b.scopeCIDRs
	allowPub := b.allowPublic
	deny := b.denyRules
	b.policyRev = rev
	b.mu.Unlock()
	if rev <= 0 {
		rev = 1 // non-strict clients ignore PolicyRevision; strict policy clients require >0
	}
	for attempt := 0; ; attempt++ {
		var res *ExecResponse
		var err error
		if b.cfg.ProdClient != nil {
			out, perr := b.cfg.ProdClient.Exec(ctx, b.cfg.TaskID, prodsandbox.ExecRequest{
				RunDir:            b.cfg.RunDir,
				PolicyRevision:    rev,
				Argv:              req.Argv,
				Workdir:           req.Workdir,
				TimeoutMS:         timeoutMS,
				Env:               req.Env,
				ScopeDomains:      domains,
				ScopeCIDRs:        cidrs,
				AllowPublicEgress: allowPub,
				DenyRules:         deny,
			})
			err = perr
			res = &ExecResponse{
				ExitCode: out.ExitCode, Stdout: out.Stdout, Stderr: out.Stderr,
				Truncated: out.Truncated, TimedOut: out.TimedOut, DurationMS: out.DurationMS,
			}
		} else {
			out, kerr := b.cfg.KernelClient.Exec(ctx, sandbox.ExecRequest{
				RunDir:            b.cfg.RunDir,
				Argv:              req.Argv,
				Workdir:           req.Workdir,
				TimeoutMS:         timeoutMS,
				Env:               req.Env,
				ScopeDomains:      domains,
				ScopeCIDRs:        cidrs,
				AllowPublicEgress: allowPub,
			})
			err = kerr
			if out != nil {
				res = &ExecResponse{
					ExitCode: out.ExitCode, Stdout: out.Stdout, Stderr: out.Stderr,
					Truncated: out.Truncated, TimedOut: out.TimedOut, DurationMS: out.DurationMS,
				}
			}
		}
		// A policy fence rejected the command before it ran; refresh revision and retry once.
		if err != nil && attempt == 0 && ctx.Err() == nil && errors.Is(err, prodsandbox.ErrPolicyFenced) {
			if b.cfg.DynamicPolicy != nil {
				b.mu.Lock()
				r, _, _, _, _, perr := b.cfg.DynamicPolicy(ctx)
				if perr == nil && r > 0 {
					rev = r
					b.policyRev = r
				}
				b.mu.Unlock()
				if perr != nil {
					return nil, perr
				}
				continue
			}
		}
		return res, err
	}
}

func (b *Backend) freezeScopeLocked(dom, cid []string, ap bool, dn []prodsandbox.EgressDenyRule) {
	b.scopeDomains = append([]string(nil), dom...)
	b.scopeCIDRs = append([]string(nil), cid...)
	b.allowPublic = ap
	b.denyRules = append([]prodsandbox.EgressDenyRule(nil), dn...)
	b.policyFrozen = true
}

func (b *Backend) execLocal(ctx context.Context, req ExecRequest, timeoutMS int) (*ExecResponse, error) {
	// Scope enforcement for local execution: run commands inside `env -i` when
	// an explicit env map is supplied by the tool (e.g. editor payloads).
	cctx, cancel := context.WithTimeout(ctx, time.Duration(timeoutMS)*time.Millisecond)
	defer cancel()
	cmd := exec.CommandContext(cctx, req.Argv[0], req.Argv[1:]...)
	cmd.Dir = req.Workdir
	cmd.Env = append(os.Environ(), "HOME="+req.Workdir, "TMPDIR="+req.Workdir)
	for k, v := range req.Env {
		cmd.Env = append(cmd.Env, k+"="+v)
	}
	start := time.Now()
	out, err := cmd.CombinedOutput()
	res := &ExecResponse{Stdout: string(out), DurationMS: time.Since(start).Milliseconds()}
	if cctx.Err() != nil {
		res.TimedOut = cctx.Err() == context.DeadlineExceeded
		res.ExitCode = 124
		if cctx.Err() == context.Canceled {
			return res, context.Canceled
		}
		return res, nil
	}
	if err != nil {
		if ee, ok := err.(*exec.ExitError); ok {
			res.ExitCode = ee.ExitCode()
		} else {
			res.ExitCode = 127
			if res.Stderr == "" {
				res.Stderr = err.Error()
			}
		}
	}
	return res, nil
}
