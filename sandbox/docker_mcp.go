package sandbox

import (
	"context"
	"crypto/sha256"
	"encoding/base64"
	"encoding/json"
	"errors"
	"fmt"
	"time"
)

type mcpContainer struct {
	id, fingerprint string
	gate            chan struct{} // one in-flight call per stateful MCP session
}

func (b *DockerBackend) MCP(ctx context.Context, taskID string, req MCPRequest) (out MCPResponse, err error) {
	if err := ValidateTaskID(taskID); err != nil {
		return out, err
	}
	if b.cfg.RestrictRunAccess {
		return out, fmt.Errorf("%w: task-wide stdio MCP is unavailable with run isolation", ErrBadRequest)
	}
	profile, ok := b.cfg.MCPProfiles[req.Server]
	if !ok {
		return out, fmt.Errorf("%w: stdio MCP %q has no administrator runtime profile", ErrBadRequest, req.Server)
	}
	// Bound setup and queueing as well as execution. A queued timeout must not
	// reset the session currently owned by another request.
	ctx, cancel := context.WithTimeout(ctx, time.Duration(req.TimeoutMS)*time.Millisecond)
	defer cancel()
	defer func() {
		if err != nil && ctx.Err() != nil {
			err = errors.Join(ctx.Err(), err)
		}
	}()
	// Capture the lifecycle before setup. A pause between ensureTask and
	// session registration must also invalidate this call.
	tc, epoch, err := b.pinTask(taskID)
	if err != nil {
		return out, err
	}
	policy := ExecRequest{Argv: []string{"true"}, ScopeDomains: req.ScopeDomains, ScopeCIDRs: req.ScopeCIDRs, AllowPublicEgress: req.AllowPublicEgress, DenyRules: req.DenyRules}
	if err := ValidateExecRequest(&policy); err != nil {
		return out, err
	}
	req.ScopeDomains, req.ScopeCIDRs, req.DenyRules = policy.ScopeDomains, policy.ScopeCIDRs, policy.DenyRules
	release, err := b.runs.acquire(ctx, taskID, policy)
	if err != nil {
		return out, err
	}
	defer release()
	if _, err := b.ensureTaskStateWithPolicy(ctx, tc, req.ScopeDomains, req.ScopeCIDRs, req.AllowPublicEgress, req.DenyRules, &epoch); err != nil {
		return out, err
	}
	tc.cleanupMu.Lock()
	if tc.mcps == nil {
		tc.mcps = make(map[string]*mcpContainer)
	}
	m := tc.mcps[req.Server]
	if m == nil {
		m = &mcpContainer{}
		tc.mcps[req.Server] = m
	}
	if m.gate == nil {
		m.gate = make(chan struct{}, 1)
	}
	tc.cleanupMu.Unlock()
	select {
	case m.gate <- struct{}{}:
	case <-ctx.Done():
		return out, ctx.Err()
	}
	defer func() { <-m.gate }()
	id, err := b.ensureMCP(ctx, tc, req.Server, m, profile, epoch)
	if err != nil {
		return out, err
	}
	cleanup := func(ctx context.Context) error {
		tc.cleanupMu.Lock()
		defer tc.cleanupMu.Unlock()
		return b.removeMCP(ctx, m, id)
	}
	raw, _ := json.Marshal(req)
	res, err := b.execContainer(ctx, id, ExecRequest{
		Argv:    append([]string{MCPBridge, "--call-v2"}, mcpPayloadArgs(raw)...),
		leased:  b.leased,
		Workdir: "/workspace", TimeoutMS: req.TimeoutMS + 10000,
	}, cleanup)
	if err != nil {
		cleanupErr := cleanup(ctx)
		out.Reset = cleanupErr == nil
		return out, errors.Join(err, cleanupErr)
	}
	if res.ExitCode != 0 || res.TimedOut || res.Truncated || len(res.Stdout) > MCPMaxBytes || json.Unmarshal([]byte(res.Stdout), &out) != nil {
		out = MCPResponse{Error: fmt.Sprintf("MCP session failed (exit=%d, timeout=%v, truncated=%v); session was reset", res.ExitCode, res.TimedOut, res.Truncated), Reset: true}
	}
	if out.Reset {
		if err := cleanup(ctx); err != nil {
			return MCPResponse{}, err
		}
	}
	return out, nil
}

func (b *DockerBackend) ensureMCP(ctx context.Context, tc *taskContainers, name string, m *mcpContainer, p MCPProfile, epoch uint64) (string, error) {
	tc.cleanupMu.Lock()
	defer tc.cleanupMu.Unlock()
	b.mu.Lock()
	current := !b.stopping[tc.taskID] && b.tasks[tc.taskID] == tc && tc.mcpEpoch == epoch
	b.mu.Unlock()
	if !current || tc.mcps[name] != m {
		return "", fmt.Errorf("%w: MCP task was stopped or deleted", ErrNotFound)
	}
	if err := ctx.Err(); err != nil {
		return "", err
	}
	if err := b.reconcileCreate(ctx, tc); err != nil {
		return "", err
	}
	config, _ := json.Marshal(p)
	fingerprint := fmt.Sprintf("%x", sha256.Sum256(config))
	if m.id != "" {
		if m.fingerprint == fingerprint && b.startContainer(ctx, m.id) == nil {
			return m.id, nil
		}
		if err := b.removeContainer(ctx, m.id); err != nil {
			return "", err
		}
		m.id = ""
	}
	if !dockerResourceIDPattern.MatchString(tc.netID) {
		return "", errors.New("MCP task network identity not verified")
	}
	proxy := b.resourceName("safeguard-egress-", tc.taskID)
	env := []string{
		"HOME=/home/exec", "LANG=C.UTF-8", "PATH=/usr/local/sbin:/usr/local/bin:/usr/sbin:/usr/bin:/sbin:/bin",
		"PYTHONPYCACHEPREFIX=" + WorkerPycachePrefix, "PYTHONDONTWRITEBYTECODE=1", "PYTHONNOUSERSITE=1",
	}
	for _, key := range []string{"HTTP_PROXY", "HTTPS_PROXY", "http_proxy", "https_proxy"} {
		env = append(env, key+"=http://"+proxy+":3128")
	}
	env = append(env, "ALL_PROXY=socks5h://"+proxy+":1080", "all_proxy=socks5h://"+proxy+":1080", "NO_PROXY=localhost,127.0.0.1", "no_proxy=localhost,127.0.0.1")
	// The bridge applies only the administrator's explicit process environment.
	hostTask, _, mountErr := b.taskMounts(ctx, tc.taskID)
	if mountErr != nil {
		return "", mountErr
	}
	containerName := mcpContainerName(b.cfg.DeploymentID+"\x00"+tc.taskID, name)
	id, err := b.createContainer(ctx, tc, containerName, map[string]any{
		"Image": p.Image, "User": "10001:10001", "WorkingDir": "/workspace", "Env": env,
		"Entrypoint": []string{MCPBridge}, "Cmd": append([]string{"--serve-v2", name}, mcpPayloadArgs(config)...),
		"Labels": map[string]string{LabelManagedBy: ManagedByRunner, LabelDeployment: b.cfg.DeploymentID, LabelTask: tc.taskID, LabelComponent: componentMCP, labelMCPName: name, labelMCPConfig: fingerprint},
		"HostConfig": map[string]any{
			"Init":           true, // reap orphaned MCP children; Docker owns container teardown
			"ReadonlyRootfs": true, "CapDrop": []string{"ALL"}, "SecurityOpt": []string{"no-new-privileges:true"},
			"PidsLimit": int64(256), "Memory": p.MemoryMiB << 20, "MemorySwap": p.MemoryMiB << 20, "NanoCpus": int64(2_000_000_000),
			"NetworkMode": tc.netID, "Binds": []string{hostTask + ":/workspace:rw"},
			"Tmpfs": map[string]string{"/tmp": "rw,noexec,nosuid,size=128m", "/home/exec": "rw,noexec,nosuid,size=128m,uid=10001,gid=10001,mode=0700"},
		},
	})
	if err != nil {
		return "", err
	}
	m.id, m.fingerprint = id, fingerprint // retain failed starts for lifecycle cleanup
	if err := b.startContainer(ctx, id); err != nil {
		return "", errors.Join(err, b.removeMCP(ctx, m, id))
	}
	return id, nil
}

// Linux limits each exec argument to 128 KiB, independently of ARG_MAX.
func mcpPayloadArgs(raw []byte) []string {
	encoded := base64.RawURLEncoding.EncodeToString(raw)
	var args []string
	for len(encoded) > 0 {
		n := min(len(encoded), 48<<10)
		args = append(args, encoded[:n])
		encoded = encoded[n:]
	}
	return args
}

// Caller holds cleanupMu. Detach cleanup from the canceled call and retain failed removals.
func (b *DockerBackend) removeMCP(ctx context.Context, m *mcpContainer, id string) error {
	cctx, cancel := cleanupContext(ctx)
	defer cancel()
	if err := b.removeContainer(cctx, id); err != nil {
		return err
	}
	if m.id == id {
		m.id = ""
	}
	return nil
}

// Caller holds cleanupMu. Never forget a container whose removal failed.
func (b *DockerBackend) removeMCPs(ctx context.Context, tc *taskContainers) error {
	cctx, cancel := cleanupContext(ctx)
	defer cancel()
	var errs []error
	for name, m := range tc.mcps {
		if err := b.removeContainer(cctx, m.id); err != nil {
			errs = append(errs, err)
		} else {
			delete(tc.mcps, name)
		}
	}
	return errors.Join(errs...)
}

func mcpContainerName(taskID, name string) string {
	raw, _ := json.Marshal([]string{taskID, name})
	sum := sha256.Sum256(raw)
	return fmt.Sprintf("safeguard-mcp-%x", sum[:16])
}
