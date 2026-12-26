package sandbox

import (
	"errors"
	"fmt"
	"os"
	"strings"

	"github.com/telagod/safeguard/sandbox/leasepolicy"
)

// Pinned environment variables, defaults, limits, and labels from CONTRACT.md.
const (
	ModeRequired    = "required"
	ModeOff         = "off"
	IsolationShared = "shared"
	EnvRunIsolation = "SAFEGUARD_RUN_ISOLATION"

	EnvSandboxMode    = "SAFEGUARD_SANDBOX"
	EnvRunnerURL      = "SAFEGUARD_RUNNER_URL"
	EnvRunnerToken    = "SAFEGUARD_RUNNER_TOKEN"
	EnvWorkerImage    = "SAFEGUARD_WORKER_IMAGE"
	EnvWorkerMemoryMB = "SAFEGUARD_WORKER_MEMORY_MB"
	EnvWorkerCPUs     = "SAFEGUARD_WORKER_CPUS"
	EnvProxyCPUs      = "SAFEGUARD_PROXY_CPUS"
	EnvWorkerIdleSec  = "SAFEGUARD_WORKER_IDLE_SEC"
	EnvProxyImage     = "SAFEGUARD_EGRESS_PROXY_IMAGE"

	DefaultWorkerMemoryMB = int64(2048)
	MinWorkerMemoryMB     = int64(256)
	MaxWorkerMemoryMB     = int64(65536)
	DefaultWorkerCPUs     = 2.0
	MinWorkerCPUs         = 0.5
	MaxWorkerCPUs         = 32.0
	DefaultProxyCPUs      = 0.5
	MinProxyCPUs          = 0.25
	MaxProxyCPUs          = 8.0
	DefaultWorkerIdleSec  = 600
	EnvWorkspaceRoot      = "SAFEGUARD_WORKSPACE_ROOT"
	EnvAuditRoot          = "SAFEGUARD_AUDIT_ROOT"
	EnvTaskNetPrefix      = "SAFEGUARD_TASK_NET_PREFIX"
	EnvTaskNetPool        = "SAFEGUARD_TASK_NET_POOL"
	EnvEgressNet          = "SAFEGUARD_EGRESS_NET"
	EnvRunnerBackend      = "SAFEGUARD_RUNNER_BACKEND"

	BackendDocker     = "docker"
	BackendKubernetes = "kubernetes"

	DefaultRunnerURL     = "http://safeguard-runner:8789"
	DefaultRunnerAddr    = ":8789"
	DefaultWorkerImage   = "safeguard-worker:local"
	DefaultProxyImage    = "safeguard-egress-proxy:local"
	DefaultWorkspaceRoot = "/app/data/tasks"
	DefaultAuditRoot     = "/app/data/egress-audit"
	DefaultTaskNetPrefix = "safeguard-task-"
	DefaultTaskNetPool   = "100.64.0.0/10"
	DefaultEgressNet     = "egress-net"

	DefaultProxyPort = 3128
	DefaultSocksPort = 1080

	DefaultTimeoutMS = 600000
	MaxTimeoutMS     = leasepolicy.MaxTimeoutMS
	MaxOutputBytes   = 1 << 20 // 1 MiB per stream
	MaxEnvValueBytes = 8192

	LabelTask      = "safeguard.task"
	LabelComponent = "safeguard.component"
	LabelManagedBy = "safeguard.managed_by"

	ComponentWorker = "worker"
	ComponentProxy  = "egress-proxy"
	ManagedByRunner = "safeguard-runner"

	WorkerUID = 10001
	WorkerGID = 10001

	// WorkerPycachePrefix is prebuilt by Dockerfile.worker on the read-only rootfs.
	WorkerPycachePrefix = "/usr/local/lib/safeguard-pycache"
)

// Typed client / runner errors.
var (
	ErrRunnerUnavailable = errors.New("sandbox runner unavailable")
	ErrUnauthorized      = errors.New("sandbox runner unauthorized")
	ErrBadRequest        = errors.New("sandbox runner invalid request")
	ErrNotFound          = errors.New("sandbox task not found")
	ErrDockerUnavailable = errors.New("sandbox runner cannot reach docker")
	// ErrPolicyFenced marks a request rejected by the runner's policy fence
	// (stale revision, pending revocation, expired ticket). It is not a runner
	// or Docker outage and must never pause a task as sandbox_unavailable.
	ErrPolicyFenced   = errors.New("sandbox policy fenced")
	errRunDirRejected = errors.New("sandbox run directory verification failed")
	// ErrMissingSandboxContext marks a call that never reached the runner: the
	// context carries no task sandbox run info (e.g. a standalone chat agent,
	// #805). It is deliberately not runner-unavailable: the runner may be
	// healthy, and IsUnavailable must not send operators debugging it.
	ErrMissingSandboxContext = errors.New("missing sandbox execution context")
)

// EgressDenyRule is a host/IP/CIDR operator block rule pushed to the task
// egress proxy so explicit block policies still hold even when public egress is
// allowed without prior per-host approval.
type EgressDenyRule struct {
	Kind    string `json:"kind"`
	Pattern string `json:"pattern"`
}

// ExecRequest is the request body for POST /v1/tasks/{id}/exec.
type ExecRequest struct {
	// RunDir is the scheduler-assigned run leaf, independent of Workdir.
	RunDir            string `json:"run_dir,omitempty"`
	restrictRun       bool   // set by runner policy, never from JSON
	leased            bool
	PolicyRevision    int64             `json:"policy_revision,omitempty"`
	Argv              []string          `json:"argv"`
	Workdir           string            `json:"workdir,omitempty"`
	TimeoutMS         int               `json:"timeout_ms,omitempty"`
	Env               map[string]string `json:"env,omitempty"`
	ScopeDomains      []string          `json:"scope_domains,omitempty"`
	ScopeCIDRs        []string          `json:"scope_cidrs,omitempty"`
	AllowPublicEgress bool              `json:"allow_public_egress,omitempty"`
	DenyRules         []EgressDenyRule  `json:"deny_rules,omitempty"`

	// Keep only a count. Invalid entries can include private input.
	droppedScope int
}

// ExecResponse is the response body for POST /v1/tasks/{id}/exec.
type ExecResponse struct {
	ExitCode   int    `json:"exit_code"`
	Stdout     string `json:"stdout"`
	Stderr     string `json:"stderr"`
	Truncated  bool   `json:"truncated"`
	TimedOut   bool   `json:"timed_out"`
	DurationMS int64  `json:"duration_ms"`
}

// KillResponse is the response body for POST /v1/tasks/{id}/kill.
type KillResponse struct {
	Killed   bool   `json:"killed"`
	Consumer string `json:"consumer,omitempty"`
}

// DeleteResponse is the response body for DELETE /v1/tasks/{id}.
type DeleteResponse struct {
	Deleted  bool   `json:"deleted"`
	Consumer string `json:"consumer,omitempty"`
}

// HealthResponse is the response body for GET /v1/health.
type HealthResponse struct {
	RunIsolation  string `json:"run_isolation,omitempty"`
	LeaseProtocol int    `json:"lease_protocol,omitempty"`
	OK            bool   `json:"ok"`
	Docker        bool   `json:"docker"`
	Workers       int    `json:"workers"`
	Version       string `json:"version"`
}

// PanelConfig holds panel-side sandbox configuration parsed from env.
type PanelConfig struct {
	Mode         string
	RunIsolation string
	RunnerURL    string
	RunnerToken  string
}

// RunIsolationFromEnv is shared by the panel and runner. Compatibility
// requires an explicit opt-in on both sides.
func RunIsolationFromEnv() (string, error) {
	switch strings.ToLower(strings.TrimSpace(os.Getenv(EnvRunIsolation))) {
	case "", ModeRequired:
		return ModeRequired, nil
	case IsolationShared:
		return IsolationShared, nil
	default:
		return "", fmt.Errorf("invalid %s (use required or shared)", EnvRunIsolation)
	}
}

// ModeFromEnv reads SAFEGUARD_SANDBOX. Unset/empty defaults to "required".
func ModeFromEnv() (string, error) {
	raw := strings.ToLower(strings.TrimSpace(os.Getenv(EnvSandboxMode)))
	switch raw {
	case "", ModeRequired:
		return ModeRequired, nil
	case ModeOff:
		return ModeOff, nil
	default:
		return "", fmt.Errorf("invalid %s=%q (want %q or %q)", EnvSandboxMode, raw, ModeRequired, ModeOff)
	}
}

// PanelConfigFromEnv parses panel sandbox env vars (SAFEGUARD_SANDBOX, SAFEGUARD_RUNNER_URL, SAFEGUARD_RUNNER_TOKEN).
func PanelConfigFromEnv() (PanelConfig, error) {
	mode, err := ModeFromEnv()
	if err != nil {
		return PanelConfig{}, err
	}
	isolation, err := RunIsolationFromEnv()
	if err != nil {
		return PanelConfig{}, err
	}
	u := strings.TrimSpace(os.Getenv(EnvRunnerURL))
	if u == "" {
		u = DefaultRunnerURL
	}
	return PanelConfig{
		Mode:         mode,
		RunIsolation: isolation,
		RunnerURL:    strings.TrimRight(u, "/"),
		RunnerToken:  strings.TrimSpace(os.Getenv(EnvRunnerToken)),
	}, nil
}

// IsUnavailable reports runner, Docker or workspace isolation failures that
// require pausing the task.
func IsUnavailable(err error) bool {
	return errors.Is(err, ErrRunnerUnavailable) || errors.Is(err, ErrDockerUnavailable) || errors.Is(err, errRunDirRejected)
}
