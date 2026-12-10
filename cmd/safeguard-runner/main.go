package main

import (
	"context"
	"fmt"
	"log"
	"net"
	"net/http"
	"os"
	"os/signal"
	"strconv"
	"strings"
	"syscall"
	"time"
	"unicode"

	"github.com/telagod/safeguard/sandbox"
)

var version = "dev"

func envOr(k, def string) string {
	if v := strings.TrimSpace(os.Getenv(k)); v != "" {
		return v
	}
	return def
}

// parseDNSList splits SAFEGUARD_TASK_DNS (comma, space, tab or newline separated
// IPv4/IPv6 addresses) into the DockerConfig.TaskDNS slice. Invalid entries
// are dropped with a warning rather than failing the runner: DNS placement
// is a performance tuning knob, not a security control.
func parseDNSList(v string) []string {
	var out []string
	for _, f := range strings.FieldsFunc(v, func(r rune) bool { return r == ',' || unicode.IsSpace(r) }) {
		f = strings.TrimSpace(f)
		if f == "" {
			continue
		}
		if net.ParseIP(f) == nil {
			log.Printf("[runner] SAFEGUARD_TASK_DNS: ignoring invalid address %q", f)
			continue
		}
		out = append(out, f)
	}
	return out
}

// parseWorkerMemoryMB parses SAFEGUARD_WORKER_MEMORY_MB (in MiB). Empty returns 0
// so NewDockerBackend falls back to sandbox.DefaultWorkerMemoryMB; invalid or
// out-of-range values log a warning and also return 0 rather than failing startup.
func parseWorkerMemoryMB(v string) int64 {
	s := strings.TrimSpace(v)
	if s == "" {
		return 0
	}
	n, err := strconv.ParseInt(s, 10, 64)
	if err != nil {
		log.Printf("[runner] %s: ignoring invalid integer %q", sandbox.EnvWorkerMemoryMB, v)
		return 0
	}
	if n < sandbox.MinWorkerMemoryMB || n > sandbox.MaxWorkerMemoryMB {
		log.Printf("[runner] %s=%d out of range [%d..%d]; using default %d", sandbox.EnvWorkerMemoryMB, n, sandbox.MinWorkerMemoryMB, sandbox.MaxWorkerMemoryMB, sandbox.DefaultWorkerMemoryMB)
		return 0
	}
	return n
}

// buildBackend selects the container backend from SAFEGUARD_RUNNER_BACKEND
// ("docker", the default, or "kubernetes").
func buildBackend() (sandbox.Backend, error) {
	wsRoot := envOr(sandbox.EnvWorkspaceRoot, sandbox.DefaultWorkspaceRoot)
	auditRoot := envOr(sandbox.EnvAuditRoot, sandbox.DefaultAuditRoot)
	workerImage := envOr(sandbox.EnvWorkerImage, sandbox.DefaultWorkerImage)
	proxyImage := envOr(sandbox.EnvProxyImage, sandbox.DefaultProxyImage)

	switch kind := strings.ToLower(envOr(sandbox.EnvRunnerBackend, sandbox.BackendDocker)); kind {
	case sandbox.BackendDocker:
		profiles, err := sandbox.LoadMCPProfiles(os.Getenv("SAFEGUARD_MCP_PROFILES_FILE"))
		if err != nil {
			return nil, fmt.Errorf("load MCP profiles: %w", err)
		}
		sock := envOr("DOCKER_SOCK", "/var/run/docker.sock")
		if dh := strings.TrimSpace(os.Getenv("DOCKER_HOST")); strings.HasPrefix(dh, "unix://") {
			sock = strings.TrimPrefix(dh, "unix://")
		}
		workerMemMB := parseWorkerMemoryMB(os.Getenv(sandbox.EnvWorkerMemoryMB))
		effectiveMemMB := workerMemMB
		if effectiveMemMB <= 0 {
			effectiveMemMB = sandbox.DefaultWorkerMemoryMB
		}
		log.Printf("[runner] backend=docker socket=%s worker_memory_mb=%d", sock, effectiveMemMB)
		return sandbox.NewDockerBackend(sandbox.DockerConfig{
			SocketPath:        sock,
			MCPProfiles:       profiles,
			WorkerImage:       workerImage,
			WorkerMemoryMB:    workerMemMB,
			ProxyImage:        proxyImage,
			WorkspaceRoot:     wsRoot,
			HostWorkspaceRoot: envOr("SAFEGUARD_HOST_WORKSPACE_ROOT", wsRoot),
			AuditRoot:         auditRoot,
			HostAuditRoot:     envOr("SAFEGUARD_HOST_AUDIT_ROOT", auditRoot),
			TaskNetPrefix:     envOr(sandbox.EnvTaskNetPrefix, sandbox.DefaultTaskNetPrefix),
			EgressNet:         envOr(sandbox.EnvEgressNet, sandbox.DefaultEgressNet),
			TaskDNS:           parseDNSList(os.Getenv("SAFEGUARD_TASK_DNS")),
		}), nil
	case sandbox.BackendKubernetes:
		cfg, err := sandbox.KubeConfigFromEnv()
		if err != nil {
			return nil, err
		}
		cfg.WorkerImage, cfg.ProxyImage = workerImage, proxyImage
		cfg.WorkspaceRoot, cfg.AuditRoot = wsRoot, auditRoot
		b, err := sandbox.NewKubernetesBackend(cfg)
		if err != nil {
			return nil, err
		}
		log.Printf("[runner] backend=kubernetes namespace=%s claim=%s", b.Namespace(), cfg.DataClaim)
		return b, nil
	default:
		return nil, fmt.Errorf("invalid %s=%q (want %q or %q)", sandbox.EnvRunnerBackend, kind, sandbox.BackendDocker, sandbox.BackendKubernetes)
	}
}

func main() {
	token := strings.TrimSpace(os.Getenv(sandbox.EnvRunnerToken))
	if token == "" {
		log.Fatalf("[runner] %s is required (refusing to start unauthenticated)", sandbox.EnvRunnerToken)
	}
	addr := envOr("SAFEGUARD_RUNNER_ADDR", sandbox.DefaultRunnerAddr)
	backend, err := buildBackend()
	if err != nil {
		log.Fatalf("[runner] %v", err)
	}

	ctx, stop := signal.NotifyContext(context.Background(), os.Interrupt, syscall.SIGTERM)
	defer stop()

	if n, err := backend.Recover(ctx); err != nil {
		log.Printf("[runner] startup container recovery warning: %v", err)
	} else {
		log.Printf("[runner] recovered %d managed task container(s) by label", n)
	}

	rs, err := sandbox.NewRunnerServer(token, version, backend)
	if err != nil {
		log.Fatalf("[runner] init failed: %v", err)
	}
	srv := &http.Server{
		Addr:              addr,
		Handler:           rs.Handler(),
		ReadHeaderTimeout: 10 * time.Second,
	}
	go func() {
		log.Printf("[runner] listening on %s (version=%s)", addr, version)
		if err := srv.ListenAndServe(); err != nil && err != http.ErrServerClosed {
			log.Fatalf("[runner] serve failed: %v", err)
		}
	}()

	<-ctx.Done()
	log.Printf("[runner] shutting down")
	sctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
	defer cancel()
	_ = srv.Shutdown(sctx)
}
