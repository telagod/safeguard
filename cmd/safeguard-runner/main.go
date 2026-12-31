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

func parseFloatRange(envName, raw string, minVal, maxVal, defVal float64) float64 {
	s := strings.TrimSpace(raw)
	if s == "" {
		return defVal
	}
	v, err := strconv.ParseFloat(s, 64)
	if err != nil {
		log.Printf("[runner] %s: ignoring invalid float %q", envName, raw)
		return defVal
	}
	if v < minVal || v > maxVal {
		log.Printf("[runner] %s=%g out of range [%g..%g]; using default %g", envName, v, minVal, maxVal, defVal)
		return defVal
	}
	return v
}

func parseIdleSec(raw string, defSec int) int {
	s := strings.TrimSpace(raw)
	if s == "" {
		return defSec
	}
	n, err := strconv.Atoi(s)
	if err != nil || n < 0 {
		log.Printf("[runner] %s: ignoring invalid integer %q; using default %d", sandbox.EnvWorkerIdleSec, raw, defSec)
		return defSec
	}
	return n
}

// buildBackend selects the container backend from SAFEGUARD_RUNNER_BACKEND
// ("docker", the default, or "kubernetes").
func buildBackend() (sandbox.Backend, error) {
	isolation, err := sandbox.RunIsolationFromEnv()
	if err != nil {
		return nil, err
	}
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
		workerCPUs := parseFloatRange(sandbox.EnvWorkerCPUs, os.Getenv(sandbox.EnvWorkerCPUs), sandbox.MinWorkerCPUs, sandbox.MaxWorkerCPUs, sandbox.DefaultWorkerCPUs)
		proxyCPUs := parseFloatRange(sandbox.EnvProxyCPUs, os.Getenv(sandbox.EnvProxyCPUs), sandbox.MinProxyCPUs, sandbox.MaxProxyCPUs, sandbox.DefaultProxyCPUs)
		idleSec := parseIdleSec(os.Getenv(sandbox.EnvWorkerIdleSec), sandbox.DefaultWorkerIdleSec)
		routerURL := strings.TrimSpace(os.Getenv(sandbox.EnvEgressRouterURL))
		routerPrivateURL := strings.TrimSpace(os.Getenv(sandbox.EnvEgressRouterPrivateURL))
		routerToken := strings.TrimSpace(os.Getenv(sandbox.EnvEgressRouterToken))
		if routerToken == "" {
			routerToken = strings.TrimSpace(os.Getenv(sandbox.EnvRunnerToken))
		}
		taskNetPool := envOr(sandbox.EnvTaskNetPool, sandbox.DefaultTaskNetPool)
		log.Printf("[runner] backend=docker socket=%s worker_memory_mb=%d worker_cpus=%.2f proxy_cpus=%.2f idle_sec=%d task_net_pool=%s router=%v",
			sock, effectiveMemMB, workerCPUs, proxyCPUs, idleSec, taskNetPool, routerURL != "")
		inspect, err := strconv.ParseBool(envOr("SAFEGUARD_REQUIRE_MOUNT_INSPECTION", "false"))
		if err != nil {
			return nil, fmt.Errorf("invalid SAFEGUARD_REQUIRE_MOUNT_INSPECTION")
		}
		owner, err := sandbox.DockerDeploymentID(auditRoot, os.Getenv("SAFEGUARD_DEPLOYMENT_ID"))
		if err != nil {
			return nil, fmt.Errorf("docker deployment identity: %w", err)
		}
		db := sandbox.NewDockerBackend(sandbox.DockerConfig{
			DeploymentID: owner, RequireMountInspection: inspect, RestrictRunAccess: isolation == "required",
			SocketPath:             sock,
			MCPProfiles:            profiles,
			WorkerImage:            workerImage,
			WorkerMemoryMB:         workerMemMB,
			WorkerCPUs:             workerCPUs,
			ProxyCPUs:              proxyCPUs,
			WorkerIdleTimeout:      time.Duration(idleSec) * time.Second,
			ProxyImage:             proxyImage,
			WorkspaceRoot:          wsRoot,
			HostWorkspaceRoot:      envOr("SAFEGUARD_HOST_WORKSPACE_ROOT", wsRoot),
			AuditRoot:              auditRoot,
			HostAuditRoot:          envOr("SAFEGUARD_HOST_AUDIT_ROOT", auditRoot),
			TaskNetPrefix:          envOr(sandbox.EnvTaskNetPrefix, sandbox.DefaultTaskNetPrefix),
			TaskNetPool:            taskNetPool,
			EgressNet:              envOr(sandbox.EnvEgressNet, sandbox.DefaultEgressNet),
			TaskDNS:                parseDNSList(os.Getenv("SAFEGUARD_TASK_DNS")),
			EgressRouterURL:        routerURL,
			EgressRouterPrivateURL: routerPrivateURL,
			EgressRouterToken:      routerToken,
		})
		db.StartDockerMaintenance(context.Background())
		return db, nil
	case sandbox.BackendKubernetes:
		cfg, err := sandbox.KubeConfigFromEnv()
		if err != nil {
			return nil, err
		}
		cfg.RestrictRunAccess = isolation == "required"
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
	ctx, stop := signal.NotifyContext(context.Background(), os.Interrupt, syscall.SIGTERM)
	defer stop()

	rs, err := sandbox.OpenActiveRunner(ctx, envOr(sandbox.EnvAuditRoot, sandbox.DefaultAuditRoot), token, version, buildBackend)
	if err != nil {
		log.Fatalf("[runner] exclusive startup failed: %v", err)
	}
	defer rs.Close()

	srv := &http.Server{
		Addr:              addr,
		Handler:           rs,
		ReadHeaderTimeout: 10 * time.Second,
		ReadTimeout:       30 * time.Second,
		IdleTimeout:       90 * time.Second,
		MaxHeaderBytes:    32 << 10,
	}
	go func() {
		log.Printf("[runner] listening on %s (version=%s)", addr, version)
		if err := srv.ListenAndServe(); err != nil && err != http.ErrServerClosed {
			log.Fatalf("[runner] serve failed: %v", err)
		}
	}()

	if err := rs.Watch(ctx); err != nil {
		_ = srv.Close()
		log.Fatalf("[runner] stopping: %v", err)
	}
	log.Printf("[runner] shutting down")
	sctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
	defer cancel()
	_ = srv.Shutdown(sctx)
}
