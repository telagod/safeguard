package sandbox

import (
	"bytes"
	"context"
	"encoding/binary"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"log"
	"math"
	"net"
	"net/http"
	"net/netip"
	"net/url"
	"os"
	"path/filepath"
	"sort"
	"strconv"
	"strings"
	"sync"
	"sync/atomic"
	"time"
)

// DockerConfig configures the DockerBackend for safeguard-runner.
type DockerConfig struct {
	RestrictRunAccess      bool
	RequireMountInspection bool
	DeploymentID           string                // stable per deployment, never supplied by an exec request
	MCPProfiles            map[string]MCPProfile // administrator-owned; never populated from exec requests
	SocketPath             string                // default /var/run/docker.sock
	WorkerImage            string                // default safeguard-worker:local
	WorkerMemoryMB         int64                 // per-worker container memory limit in MiB (0 = default 2048)
	WorkerCPUs             float64               // per-worker container vCPU limit (0 = default 2.0)
	ProxyCPUs              float64               // per-task egress-proxy vCPU limit (0 = default 0.5)
	WorkerIdleTimeout      time.Duration         // idle worker container reap timeout (<=0 disables)
	ProxyImage             string                // default safeguard-egress-proxy:local
	WorkspaceRoot          string                // panel/runner path, default /app/data/tasks
	HostWorkspaceRoot      string                // host path used in Docker bind mounts (defaults to WorkspaceRoot)
	AuditRoot              string                // proxy-only egress audit log dir (never mounted into worker)
	HostAuditRoot          string                // host path used in Docker bind mounts for AuditRoot
	TaskNetPrefix          string                // default safeguard-task-
	TaskNetPool            string                // per-task subnet pool (default 100.64.0.0/10, /27 per task)
	EgressNet              string                // default egress-net
	// TaskDNS overrides the DNS servers of the egress proxy. The worker does
	// not resolve names, so it keeps no DNS configuration. Empty keeps
	// Docker's default (the embedded resolver at 127.0.0.11). On Docker
	// Desktop, and any host where the embedded resolver forwards to a slow
	// upstream, per-request DNS overhead can exceed the egress proxy's
	// resolve budget; explicit servers keep it low.
	TaskDNS []string
	// Shared egress router (optional). When set, per-task egress proxies are
	// configured with a task-scoped router URL and never receive the upstream
	// pool URLs/credentials; the runner writes the pool config to the shared
	// router's config files under AuditRoot.
	EgressRouterURL        string
	EgressRouterPrivateURL string
	EgressRouterToken      string
}

type taskContainers struct {
	pendingCreate  *dockerCreateAttempt     // protected by cleanupMu, never an execution target
	mcps           map[string]*mcpContainer // protected by cleanupMu
	mcpEpoch       uint64                   // protected by mu; invalidates calls arriving before or during pause/delete
	taskID         string
	workerID       string
	retiringWorker string    // pinned for deletion only, protected by cleanupMu
	run            runChecks // assigned leaf and verified directory identities, protected by cleanupMu
	proxyID        string
	netName        string
	netID          string // pinned when preparing the task network, protected by cleanupMu
	scopeHash      string
	verifiedAt     time.Time    // protected by cleanupMu
	syncedProxyGen uint64       // protected by cleanupMu
	activeExecs    atomic.Int64 // live Exec calls using workerID
	lastExecAt     atomic.Int64 // last Exec/recovery timestamp in unix nanos
	// cleanupMu serializes creation, recovery on exec, and cleanup for this task.
	// Commands may execute concurrently, but lifecycle changes share this lock.
	cleanupMu sync.Mutex
}

// cleanupTimeout bounds Docker calls that must still complete after the
// caller's request context is gone (a paused or deleted task). Cleanup never
// inherits cancellation: a cancelled request must not turn into a silent no-op
// while a worker or proxy keeps running.
const cleanupTimeout = 30 * time.Second

// cleanupContext detaches from ctx cancellation and applies a fresh bound.
func cleanupContext(ctx context.Context) (context.Context, context.CancelFunc) {
	if ctx == nil {
		ctx = context.Background()
	}
	return context.WithTimeout(context.WithoutCancel(ctx), cleanupTimeout)
}

// DockerBackend implements Backend using Docker Engine's Unix socket REST API.
type DockerBackend struct {
	runs          runQueue
	leased        bool
	cfg           DockerConfig
	http          *http.Client
	mu            sync.Mutex
	tasks         map[string]*taskContainers
	stopping      map[string]bool // protected by mu, including inventory checks for untracked tasks
	upstreamMu    sync.RWMutex
	upstreamProxy UpstreamProxyConfig
	upstreamGen   atomic.Uint64
}

// NewDockerBackend creates a DockerBackend talking to cfg.SocketPath.
func NewDockerBackend(cfg DockerConfig) *DockerBackend {
	if cfg.SocketPath == "" {
		cfg.SocketPath = "/var/run/docker.sock"
	}
	if cfg.WorkerImage == "" {
		cfg.WorkerImage = DefaultWorkerImage
	}
	if cfg.WorkerMemoryMB <= 0 {
		cfg.WorkerMemoryMB = DefaultWorkerMemoryMB
	} else if cfg.WorkerMemoryMB < MinWorkerMemoryMB {
		cfg.WorkerMemoryMB = MinWorkerMemoryMB
	} else if cfg.WorkerMemoryMB > MaxWorkerMemoryMB {
		cfg.WorkerMemoryMB = MaxWorkerMemoryMB
	}
	if math.IsNaN(cfg.WorkerCPUs) || math.IsInf(cfg.WorkerCPUs, 0) || cfg.WorkerCPUs <= 0 {
		cfg.WorkerCPUs = DefaultWorkerCPUs
	} else if cfg.WorkerCPUs < MinWorkerCPUs {
		cfg.WorkerCPUs = MinWorkerCPUs
	} else if cfg.WorkerCPUs > MaxWorkerCPUs {
		cfg.WorkerCPUs = MaxWorkerCPUs
	}
	if math.IsNaN(cfg.ProxyCPUs) || math.IsInf(cfg.ProxyCPUs, 0) || cfg.ProxyCPUs <= 0 {
		cfg.ProxyCPUs = DefaultProxyCPUs
	} else if cfg.ProxyCPUs < MinProxyCPUs {
		cfg.ProxyCPUs = MinProxyCPUs
	} else if cfg.ProxyCPUs > MaxProxyCPUs {
		cfg.ProxyCPUs = MaxProxyCPUs
	}
	if cfg.ProxyImage == "" {
		cfg.ProxyImage = DefaultProxyImage
	}
	if cfg.WorkspaceRoot == "" {
		cfg.WorkspaceRoot = DefaultWorkspaceRoot
	}
	if cfg.HostWorkspaceRoot == "" {
		cfg.HostWorkspaceRoot = cfg.WorkspaceRoot
	}
	if cfg.AuditRoot == "" {
		cfg.AuditRoot = DefaultAuditRoot
	}
	if cfg.HostAuditRoot == "" {
		cfg.HostAuditRoot = cfg.AuditRoot
	}
	if cfg.TaskNetPrefix == "" {
		cfg.TaskNetPrefix = DefaultTaskNetPrefix
	}
	if strings.TrimSpace(cfg.TaskNetPool) == "" {
		cfg.TaskNetPool = DefaultTaskNetPool
	}
	if cfg.EgressNet == "" {
		cfg.EgressNet = DefaultEgressNet
	}
	cfg.DeploymentID = dockerNamespace(cfg)
	sock := cfg.SocketPath
	tr := &http.Transport{
		Proxy: nil,
		DialContext: func(ctx context.Context, _, _ string) (net.Conn, error) {
			var d net.Dialer
			return d.DialContext(ctx, "unix", sock)
		},
	}
	b := &DockerBackend{
		cfg:           cfg,
		http:          dockerEngineClient(tr),
		tasks:         map[string]*taskContainers{},
		upstreamProxy: loadRunnerUpstreamProxyConfig(cfg.AuditRoot),
	}
	if b.routerEnabled() {
		b.ensureRouterHealthDir()
		if err := b.syncRouterProxyFiles(b.upstreamProxy); err != nil {
			log.Printf("[runner] initial egress router config sync failed: %v", err)
		}
	}
	return b
}

func dockerEngineClient(transport http.RoundTripper) *http.Client {
	// Evidence must refer to this exact Engine request. A redirect could
	// replay a create or turn a POST into a GET with an unrelated 404.
	return &http.Client{Transport: transport, CheckRedirect: func(*http.Request, []*http.Request) error {
		return http.ErrUseLastResponse
	}}
}

func (b *DockerBackend) currentUpstreamProxy() UpstreamProxyConfig {
	b.upstreamMu.RLock()
	defer b.upstreamMu.RUnlock()
	return b.upstreamProxy
}

func (b *DockerBackend) routerEnabled() bool {
	return b != nil && strings.TrimSpace(b.cfg.EgressRouterURL) != "" && strings.TrimSpace(b.cfg.EgressRouterToken) != ""
}

func (b *DockerBackend) routerMisconfigured() bool {
	return b != nil && strings.TrimSpace(b.cfg.EgressRouterURL) != "" && strings.TrimSpace(b.cfg.EgressRouterToken) == ""
}

// taskUpstreamConfig builds what one task egress sidecar sees. With the shared
// router enabled, a proxy-mode task receives only the router URL carrying a
// task-scoped HMAC token; the pool URLs and credentials stay in the router's
// root config file (not mounted into task audit directories).
func (b *DockerBackend) taskUpstreamConfig(taskID string, cfg UpstreamProxyConfig) UpstreamProxyConfig {
	out := cfg
	out.PrivateProxies = nil
	if b.routerEnabled() {
		if len(cfg.PrivateProxies) > 0 {
			if strings.TrimSpace(b.cfg.EgressRouterPrivateURL) != "" {
				raw, err := EgressRouterProxyURL(b.cfg.EgressRouterPrivateURL, b.cfg.EgressRouterToken, taskID)
				if err != nil {
					return UpstreamProxyConfig{Mode: UpstreamProxyModeBlocked, Reason: "egress router private configuration is invalid"}
				}
				out.PrivateProxies = []string{raw}
			} else {
				out.PrivateProxies = append([]string(nil), cfg.PrivateProxies...)
			}
		}
		if normalizeUpstreamProxyMode(cfg.Mode) == UpstreamProxyModeProxy {
			raw, err := EgressRouterProxyURL(b.cfg.EgressRouterURL, b.cfg.EgressRouterToken, taskID)
			if err != nil {
				return UpstreamProxyConfig{Mode: UpstreamProxyModeBlocked, Reason: "egress router configuration is invalid"}
			}
			out.Mode = UpstreamProxyModeProxy
			out.RotateMode = "off"
			out.Proxies = []string{raw}
			out.ProxyIDs = []string{"egress-router"}
			out.Reason = ""
			return out
		}
		return out
	}
	if len(cfg.PrivateProxies) > 0 {
		out.PrivateProxies = append([]string(nil), cfg.PrivateProxies...)
	}
	return out
}

func (b *DockerBackend) ensureRouterHealthDir() {
	if b == nil || strings.TrimSpace(b.cfg.AuditRoot) == "" {
		return
	}
	// The router container runs as WorkerUID and writes its sanitized health
	// snapshot beside the audit tree; give that directory ownership it can use.
	dir := filepath.Join(filepath.Dir(b.cfg.AuditRoot), "egress-router")
	if err := os.MkdirAll(dir, 0o755); err == nil {
		_ = os.Chown(dir, WorkerUID, WorkerGID)
	}
}

func (b *DockerBackend) syncRouterProxyFiles(cfg UpstreamProxyConfig) error {
	if !b.routerEnabled() || strings.TrimSpace(b.cfg.AuditRoot) == "" {
		return nil
	}
	pub := cfg
	pub.PrivateProxies = nil
	pubRaw := filepath.Join(b.cfg.AuditRoot, EgressRouterPublicConfigFile)
	if err := writeUpstreamProxyFile(pubRaw, pub, true); err != nil {
		return fmt.Errorf("write egress router public config: %w", err)
	}
	priv := UpstreamProxyConfig{Mode: UpstreamProxyModeBlocked, Reason: "private egress route not configured"}
	if len(cfg.PrivateProxies) > 0 {
		priv = UpstreamProxyConfig{
			Mode:       UpstreamProxyModeProxy,
			RotateMode: "off",
			Proxies:    append([]string(nil), cfg.PrivateProxies...),
			ProxyIDs:   []string{"private-route"},
		}
	}
	privRaw := filepath.Join(b.cfg.AuditRoot, EgressRouterPrivateConfigFile)
	if err := writeUpstreamProxyFile(privRaw, priv, true); err != nil {
		return fmt.Errorf("write egress router private config: %w", err)
	}
	return nil
}

func (b *DockerBackend) syncTaskUpstreamProxyFile(taskID string, cfg UpstreamProxyConfig) error {
	if strings.TrimSpace(b.cfg.AuditRoot) == "" {
		return nil
	}
	p := filepath.Join(b.localAuditDir(taskID), UpstreamProxyFileName)
	return writeUpstreamProxyFile(p, b.taskUpstreamConfig(taskID, cfg), true)
}

// SetUpstreamProxy validates, persists, and fans out the runner-wide upstream proxy config.
func (b *DockerBackend) SetUpstreamProxy(_ context.Context, cfg UpstreamProxyConfig) error {
	if err := ValidateUpstreamProxyConfig(cfg); err != nil {
		return err
	}
	if b.routerMisconfigured() {
		return errors.New("egress router URL is configured without a router token")
	}
	norm := normalizeUpstreamProxyConfig(cfg)
	if strings.TrimSpace(b.cfg.AuditRoot) != "" {
		if err := writeUpstreamProxyFile(filepath.Join(b.cfg.AuditRoot, RunnerUpstreamProxyFile), norm, false); err != nil {
			return err
		}
	}
	if err := b.syncRouterProxyFiles(norm); err != nil {
		return err
	}
	b.upstreamMu.Lock()
	b.upstreamProxy = norm
	b.upstreamMu.Unlock()
	b.upstreamGen.Add(1)

	seen := map[string]bool{}
	b.mu.Lock()
	for tid := range b.tasks {
		seen[tid] = true
	}
	b.mu.Unlock()
	if strings.TrimSpace(b.cfg.AuditRoot) != "" {
		if entries, err := os.ReadDir(b.cfg.AuditRoot); err == nil {
			for _, ent := range entries {
				if ent.IsDir() && !strings.HasPrefix(ent.Name(), "_") && !strings.HasPrefix(ent.Name(), ".") {
					seen[ent.Name()] = true
				}
			}
		}
	}
	var errs []error
	for tid := range seen {
		if err := b.syncTaskUpstreamProxyFile(tid, norm); err != nil {
			errs = append(errs, fmt.Errorf("task %s: %w", tid, err))
		}
	}
	return errors.Join(errs...)
}

func (b *DockerBackend) dockerDo(ctx context.Context, method, path string, body any) (*http.Response, error) {
	var r io.Reader
	if body != nil {
		raw, err := json.Marshal(body)
		if err != nil {
			return nil, err
		}
		r = bytes.NewReader(raw)
	}
	req, err := http.NewRequestWithContext(ctx, method, "http://docker"+path, r)
	if err != nil {
		return nil, err
	}
	if body != nil {
		req.Header.Set("Content-Type", "application/json")
	}
	if err := ctx.Err(); err != nil {
		return nil, err
	}
	resp, err := b.http.Do(req)
	if err != nil {
		return nil, fmt.Errorf("%w: %w", ErrDockerUnavailable, err)
	}
	return resp, nil
}

// Ping verifies the Docker daemon is reachable.
func (b *DockerBackend) Ping(ctx context.Context) error {
	resp, err := b.dockerDo(ctx, http.MethodGet, "/_ping", nil)
	if err != nil {
		return err
	}
	defer resp.Body.Close()
	if resp.StatusCode >= 300 {
		return fmt.Errorf("%w: ping HTTP %d", ErrDockerUnavailable, resp.StatusCode)
	}
	return nil
}

// WorkerCount returns the number of tracked task workers.
func (b *DockerBackend) WorkerCount() int {
	b.mu.Lock()
	defer b.mu.Unlock()
	return len(b.tasks)
}

// Recover discovers existing runner-created containers by label on startup.
// Both runner and deployment labels must match. Unlabelled legacy resources
// are never adopted or removed.
func (b *DockerBackend) Recover(ctx context.Context) (int, error) {
	if _, _, err := b.taskMounts(ctx, "0"); err != nil {
		return 0, err
	}
	list, err := b.inventory(ctx)
	if err != nil {
		return 0, err
	}
	seen := map[[3]string]bool{}
	for _, c := range list {
		if !b.owns(c.Labels) {
			continue
		}
		tid, component := c.Labels[LabelTask], c.Labels[LabelComponent]
		key := [3]string{tid, component, ""}
		switch component {
		case componentMCP:
			key[2] = c.Labels[labelMCPName]
			if !mcpNameRE.MatchString(key[2]) {
				return 0, errors.New("unidentified managed MCP container")
			}
		case ComponentWorker, ComponentProxy:
		default:
			return 0, errors.New("unknown managed container component")
		}
		if c.ID == "" || ValidateTaskID(tid) != nil || seen[key] {
			return 0, errors.New("ambiguous or missing managed container identity")
		}
		seen[key] = true
	}
	// A shared-mode container may have surviving processes that predate run
	// restrictions. They cannot be confined retroactively. Discard only the
	// containers confirmed to belong to this deployment, before serving.
	if b.leased {
		networks, err := b.taskNetworkInventory(ctx)
		if err != nil {
			return 0, err
		}
		// Keep the name check for tasks that no longer have a listed
		// network. A missing label cannot authorize deletion by name.
		for key := range seen {
			if _, listed := networks[key[0]]; !listed {
				networks[key[0]] = ""
			}
		}
		// No lease can survive process restart. An acknowledged stop needs a
		// fresh inventory even when all removals returned success.
		for _, c := range list {
			if b.owns(c.Labels) {
				if err := b.removeContainer(ctx, c.ID); err != nil {
					return 0, fmt.Errorf("retire unleased task container: %w", err)
				}
			}
		}
		after, err := b.inventory(ctx)
		if err != nil {
			return 0, err
		}
		for _, c := range after {
			if b.owns(c.Labels) {
				return 0, errors.New("unleased task containers remain after recovery")
			}
		}
		return 0, b.retireTaskNetworks(ctx, networks)
	}
	if b.cfg.RestrictRunAccess {
		for _, c := range list {
			if !b.owns(c.Labels) || c.Labels[LabelComponent] == ComponentProxy {
				continue
			}
			if err := b.removeContainer(ctx, c.ID); err != nil {
				return 0, fmt.Errorf("retire shared-mode container: %w", err)
			}
		}
	}
	proxies := make(map[string]*taskContainers)
	b.mu.Lock()
	for _, c := range list {
		if !b.owns(c.Labels) {
			continue
		}
		tid := c.Labels[LabelTask]
		if ValidateTaskID(tid) != nil {
			continue
		}
		tc := b.tasks[tid]
		if tc == nil {
			tc = &taskContainers{taskID: tid, netName: b.resourceName(b.cfg.TaskNetPrefix, tid)}
			tc.lastExecAt.Store(time.Now().UnixNano())
			b.tasks[tid] = tc
		}
		if b.cfg.RestrictRunAccess && c.Labels[LabelComponent] != ComponentProxy {
			continue
		}
		switch c.Labels[LabelComponent] {
		case ComponentWorker:
			tc.workerID = c.ID
		case ComponentProxy:
			// Its scope and never-list are not known here, and a runner update
			// may have changed them: remove it. ensureTask starts a new one at
			// the task's next command. It stays tracked in case removal fails.
			tc.proxyID = c.ID
			proxies[c.ID] = tc
		case componentMCP:
			name := c.Labels[labelMCPName]
			if mcpNameRE.MatchString(name) {
				if tc.mcps == nil {
					tc.mcps = make(map[string]*mcpContainer)
				}
				tc.mcps[name] = &mcpContainer{id: c.ID, fingerprint: c.Labels[labelMCPConfig]}
			}
		}
	}
	n := len(b.tasks)
	b.mu.Unlock()
	for id, tc := range proxies {
		if err := b.removeContainer(ctx, id); err != nil {
			return 0, fmt.Errorf("remove unverified recovered proxy: %w", err)
		}
		tc.cleanupMu.Lock()
		if tc.proxyID == id {
			tc.proxyID = ""
		}
		tc.cleanupMu.Unlock()
	}
	return n, nil
}

func (b *DockerBackend) ensureNetwork(ctx context.Context, name string, internal bool, taskID string) error {
	var id string
	return b.inspectOrCreateNetwork(ctx, name, internal, taskID, &id, true)
}

// Task network names are stable across restarts. Only the Engine's ID can
// identify a particular network after a name conflict or a partial cleanup.
func (b *DockerBackend) inspectOrCreateNetwork(ctx context.Context, name string, internal bool, taskID string, pinned *string, create bool) error {
	resp, err := b.dockerDo(ctx, http.MethodGet, "/networks/"+url.PathEscape(name), nil)
	if err != nil {
		return err
	}
	if resp.StatusCode == http.StatusOK {
		defer resp.Body.Close()
		var existing dockerNetworkReceipt
		if err := decodeDockerReceipt(resp.Body, &existing); err != nil {
			return fmt.Errorf("inspect existing network %s: %w", name, err)
		}
		if taskID != "" {
			if !internal || !b.validNetwork(existing, name, taskID) {
				return fmt.Errorf("existing task network %s has untrusted identity", name)
			}
			if *pinned != "" && *pinned != existing.ID {
				return errors.New("task network changed since creation")
			}
			*pinned = existing.ID
		} else {
			// A shared, pre-created Compose bridge need not bear deployment
			// labels. It must still be the external bridge we requested.
			if internal || existing.Name != name || existing.Driver != "bridge" || existing.Internal ||
				existing.Labels[LabelTask] != "" || !dockerResourceIDPattern.MatchString(existing.ID) ||
				(*pinned != "" && *pinned != existing.ID) {
				return errors.New("unverified Docker egress network")
			}
			*pinned = existing.ID
		}
		return nil
	}
	resp.Body.Close()
	if !create || resp.StatusCode != http.StatusNotFound || *pinned != "" {
		return fmt.Errorf("inspect network %s: HTTP %d", name, resp.StatusCode)
	}
	labels := map[string]string{LabelManagedBy: ManagedByRunner, LabelDeployment: b.cfg.DeploymentID}
	if taskID != "" {
		labels[LabelTask] = taskID
	}
	payload := map[string]any{
		"Name":           name,
		"CheckDuplicate": true,
		"Driver":         "bridge",
		"Internal":       internal,
		"Labels":         labels,
	}
	if taskID != "" {
		subnet, gateway, ok, aerr := b.allocateTaskSubnet(ctx, taskID)
		if aerr != nil {
			return aerr
		}
		if ok {
			payload["IPAM"] = map[string]any{
				"Driver": "default",
				"Config": []map[string]any{{"Subnet": subnet.String(), "Gateway": gateway.String()}},
			}
		}
	}
	cresp, err := b.dockerDo(ctx, http.MethodPost, "/networks/create", payload)
	if err != nil {
		return err
	}
	if cresp.StatusCode == http.StatusConflict {
		cresp.Body.Close()
		// A concurrent creator may be another deployment. Do not attach until
		// the winner's ownership and isolation have both been verified.
		return b.inspectOrCreateNetwork(ctx, name, internal, taskID, pinned, false)
	}
	defer cresp.Body.Close()
	if cresp.StatusCode >= 300 {
		return fmt.Errorf("create network %s: HTTP %d", name, cresp.StatusCode)
	}
	id, err := createdDockerID(cresp.Body)
	if err != nil {
		return fmt.Errorf("missing network creation receipt: %w", err)
	}
	*pinned = id
	return b.inspectOrCreateNetwork(ctx, name, internal, taskID, pinned, false)
}

// proxyNeverList is the SAFEGUARD_NEVER_CIDRS of a task's proxy: neverCIDRs, the
// subnets of the egress network and of the task network, the gateway of every
// bridge network (an address of the Docker host), and the NAT64 forms of the
// denied IPv4 ranges. Every task's proxy is on the egress network and accepts
// any client that reaches it, so no scope may open it. Networks created later
// are not on the list, nor are the host's other addresses.
func (b *DockerBackend) proxyNeverList(ctx context.Context, taskNet, taskID, egressID string) (string, error) {
	if taskNet == b.cfg.EgressNet || taskID == egressID ||
		!dockerResourceIDPattern.MatchString(taskID) || !dockerResourceIDPattern.MatchString(egressID) {
		return "", errors.New("incomplete Docker network identities")
	}
	nets, err := b.networkList(ctx)
	if err != nil {
		return "", err
	}
	never := mustParsePrefixes(neverCIDRs)
	add := prefixAppender(&never)
	required := map[string]string{taskNet: taskID, b.cfg.EgressNet: egressID}
	for _, n := range nets {
		selected := n.Name == taskNet || n.Name == b.cfg.EgressNet
		if selected {
			if n.Driver != "bridge" || n.Internal != (n.Name == taskNet) || n.ID == "" || required[n.Name] != n.ID {
				return "", errors.New("unexpected change to Docker network before proxy setup")
			}
		} else if n.ID == taskID || n.ID == egressID {
			return "", errors.New("ambiguous Docker network identity")
		}
		subnetFound := false
		for _, c := range n.IPAM.Config {
			if selected && c.Subnet != "" {
				p, err := netip.ParsePrefix(c.Subnet)
				if err != nil {
					return "", errors.New("invalid Docker network subnet")
				}
				add(p.Masked())
				subnetFound = true
			}
			if n.Driver == "bridge" && c.Gateway != "" {
				a, err := netip.ParseAddr(c.Gateway)
				if err != nil || a.Zone() != "" {
					return "", errors.New("invalid Docker bridge gateway")
				}
				add(netip.PrefixFrom(a.Unmap(), a.Unmap().BitLen()))
			}
		}
		if selected && subnetFound {
			delete(required, n.Name)
		} else if selected {
			return "", errors.New("missing Docker network subnet")
		}
	}
	if len(required) != 0 {
		return "", errors.New("missing Docker network in inventory")
	}
	never, _ = withNAT64Never(never, nil)
	return joinPrefixes(never), nil
}

func (b *DockerBackend) connectNetwork(ctx context.Context, networkID, containerID string) error {
	if !dockerResourceIDPattern.MatchString(networkID) || !dockerResourceIDPattern.MatchString(containerID) {
		return errors.New("invalid network attachment identity")
	}
	resp, err := b.dockerDo(ctx, http.MethodPost, "/networks/"+networkID+"/connect", map[string]any{
		"Container": containerID,
	})
	if err != nil {
		return err
	}
	defer resp.Body.Close()
	// A newly created proxy cannot already have a second network.
	if resp.StatusCode < 200 || resp.StatusCode >= 300 {
		return fmt.Errorf("connect proxy to Docker egress network: HTTP %d", resp.StatusCode)
	}
	return nil
}

// removeNetwork deletes one task network. A 404 proves the network is already
// absent and therefore counts as success; every transport or non-2xx failure is
// returned so cleanup cannot report success while the network survives.
func (b *DockerBackend) removeNetwork(ctx context.Context, name string) error {
	if name == "" {
		return nil
	}
	resp, err := b.dockerDo(ctx, http.MethodDelete, "/networks/"+url.PathEscape(name), nil)
	if err != nil {
		return fmt.Errorf("remove network %s: %w", name, err)
	}
	defer resp.Body.Close()
	if resp.StatusCode == http.StatusNotFound {
		return nil
	}
	if resp.StatusCode >= 300 {
		return fmt.Errorf("remove network %s: HTTP %d", name, resp.StatusCode)
	}
	return nil
}

// removeContainer force-deletes one container. As with removeNetwork, 404 means
// the container is proven absent, and every other failure is reported.
func (b *DockerBackend) removeContainer(ctx context.Context, idOrName string) error {
	if idOrName == "" {
		return nil
	}
	resp, err := b.dockerDo(ctx, http.MethodDelete, "/containers/"+url.PathEscape(idOrName)+"?force=true&v=true", nil)
	if err != nil {
		return fmt.Errorf("remove container %s: %w", idOrName, err)
	}
	defer resp.Body.Close()
	if resp.StatusCode == http.StatusNotFound {
		return nil
	}
	if resp.StatusCode >= 300 {
		return fmt.Errorf("remove container %s: HTTP %d", idOrName, resp.StatusCode)
	}
	return nil
}

func (b *DockerBackend) startContainer(ctx context.Context, id string) error {
	resp, err := b.dockerDo(ctx, http.MethodPost, "/containers/"+url.PathEscape(id)+"/start", nil)
	if err != nil {
		return err
	}
	defer resp.Body.Close()
	if resp.StatusCode >= 300 && resp.StatusCode != http.StatusNotModified {
		return fmt.Errorf("start container %s: HTTP %d", id, resp.StatusCode)
	}
	return nil
}

func (b *DockerBackend) localAuditDir(taskID string) string {
	return filepath.Join(b.cfg.AuditRoot, taskID)
}

// writeTaskProxyEndpoint records the task proxy's DNS name and task-network IP
// in the shared audit directory so the panel can treat the platform-owned
// proxy address as a derived target-gate exemption. Failure is non-fatal: the
// proxy still works, only the friendly IP exemption is missing.
func (b *DockerBackend) writeTaskProxyEndpoint(ctx context.Context, taskID, proxyID, netName string) {
	if strings.TrimSpace(b.cfg.AuditRoot) == "" || proxyID == "" {
		return
	}
	ep := EgressEndpoint{
		Host:      b.resourceName("safeguard-egress-", taskID),
		HTTPPort:  DefaultProxyPort,
		SocksPort: DefaultSocksPort,
	}
	resp, err := b.dockerDo(ctx, http.MethodGet, "/containers/"+url.PathEscape(proxyID)+"/json", nil)
	if err == nil {
		defer resp.Body.Close()
		if resp.StatusCode == http.StatusOK {
			var info struct {
				NetworkSettings struct {
					Networks map[string]struct {
						IPAddress string `json:"IPAddress"`
					} `json:"Networks"`
				} `json:"NetworkSettings"`
			}
			if decodeDockerReceipt(resp.Body, &info) == nil {
				if n, ok := info.NetworkSettings.Networks[netName]; ok {
					ep.IP = n.IPAddress
				}
				if ep.IP == "" {
					for _, n := range info.NetworkSettings.Networks {
						if n.IPAddress != "" {
							ep.IP = n.IPAddress
							break
						}
					}
				}
			}
		}
	}
	if err := WriteEgressEndpoint(b.cfg.AuditRoot, taskID, ep); err != nil {
		log.Printf("[runner] task %s: write egress endpoint: %v", taskID, err)
	}
}

func scopeFingerprint(domains, cidrs []string) string {
	d := append([]string(nil), domains...)
	c := append([]string(nil), cidrs...)
	sort.Strings(d)
	sort.Strings(c)
	return strings.Join(d, ",") + "|" + strings.Join(c, ",")
}

func marshalDenyRulesEnv(denyRules []EgressDenyRule) (string, error) {
	if len(denyRules) == 0 {
		return "", nil
	}
	canon, err := ValidateDenyRules(denyRules)
	if err != nil {
		return "", err
	}
	if len(canon) == 0 {
		return "", nil
	}
	raw, err := json.Marshal(canon)
	if err != nil {
		return "", err
	}
	return string(raw), nil
}

func egressPolicyFingerprint(domains, cidrs []string, allowPublic bool, denyRules []EgressDenyRule) (string, error) {
	base := scopeFingerprint(domains, cidrs)
	if !allowPublic && len(denyRules) == 0 {
		return base, nil
	}
	var b strings.Builder
	b.WriteString(base)
	if allowPublic {
		b.WriteString("|pub=1")
	}
	denyEnv, err := marshalDenyRulesEnv(denyRules)
	if err != nil {
		return "", err
	}
	if denyEnv != "" {
		b.WriteString("|deny=")
		b.WriteString(denyEnv)
	}
	return b.String(), nil
}

func (b *DockerBackend) ensureTask(ctx context.Context, taskID string, scopeDomains, scopeCIDRs []string) (*taskContainers, error) {
	return b.ensureTaskWithPolicy(ctx, taskID, scopeDomains, scopeCIDRs, false, nil)
}

func (b *DockerBackend) ensureTaskWithPolicy(ctx context.Context, taskID string, scopeDomains, scopeCIDRs []string, allowPublic bool, denyRules []EgressDenyRule) (*taskContainers, error) {
	tc, epoch, err := b.pinTask(taskID)
	if err != nil {
		return nil, err
	}
	return b.ensureTaskStateWithPolicy(ctx, tc, scopeDomains, scopeCIDRs, allowPublic, denyRules, &epoch)
}

func (b *DockerBackend) pinTask(taskID string) (*taskContainers, uint64, error) {
	b.mu.Lock()
	defer b.mu.Unlock()
	tc := b.tasks[taskID]
	if b.stopping[taskID] && tc == nil {
		// A tracked caller will wait on cleanupMu and then fail its
		// generation check. There is no such lock for an orphan scan.
		return nil, 0, fmt.Errorf("%w: task stop in progress", ErrNotFound)
	}
	if tc == nil {
		tc = &taskContainers{taskID: taskID, netName: b.resourceName(b.cfg.TaskNetPrefix, taskID)}
		b.tasks[taskID] = tc
	}
	return tc, tc.mcpEpoch, nil
}

func (b *DockerBackend) workerMemoryBytes() int64 {
	mb := b.cfg.WorkerMemoryMB
	if mb <= 0 {
		mb = DefaultWorkerMemoryMB
	}
	return mb << 20
}

// Callers pin a lifecycle epoch so a pause/delete cannot revive task resources.
func (b *DockerBackend) ensureTaskState(ctx context.Context, tc *taskContainers, scopeDomains, scopeCIDRs []string, epoch *uint64) (*taskContainers, error) {
	return b.ensureTaskStateWithPolicy(ctx, tc, scopeDomains, scopeCIDRs, false, nil, epoch)
}

func (b *DockerBackend) ensureTaskStateWithPolicy(ctx context.Context, tc *taskContainers, scopeDomains, scopeCIDRs []string, allowPublic bool, denyRules []EgressDenyRule, epoch *uint64) (*taskContainers, error) {
	return b.ensureAssignedTask(ctx, tc, scopeDomains, scopeCIDRs, allowPublic, denyRules, epoch, "")
}

func (b *DockerBackend) ensureAssignedTask(ctx context.Context, tc *taskContainers, scopeDomains, scopeCIDRs []string, allowPublic bool, denyRules []EgressDenyRule, epoch *uint64, leaf string) (*taskContainers, error) {
	tc.cleanupMu.Lock()
	defer tc.cleanupMu.Unlock()
	return b.ensureAssignedTaskLocked(ctx, tc, scopeDomains, scopeCIDRs, allowPublic, denyRules, epoch, leaf)
}

func (b *DockerBackend) ensureAssignedTaskLocked(ctx context.Context, tc *taskContainers, scopeDomains, scopeCIDRs []string, allowPublic bool, denyRules []EgressDenyRule, epoch *uint64, leaf string) (*taskContainers, error) {
	// Delete may have completed while this request waited for the lifecycle lock.
	b.mu.Lock()
	current := !b.stopping[tc.taskID] && b.tasks[tc.taskID] == tc && (epoch == nil || tc.mcpEpoch == *epoch)
	b.mu.Unlock()
	if !current {
		return nil, fmt.Errorf("%w: task %s was stopped or deleted", ErrNotFound, tc.taskID)
	}

	taskID := tc.taskID
	netName := b.resourceName(b.cfg.TaskNetPrefix, taskID)
	tc.netName = netName
	proxyName := b.resourceName("safeguard-egress-", taskID)
	workerName := b.resourceName("safeguard-worker-", taskID)
	sh, err := egressPolicyFingerprint(scopeDomains, scopeCIDRs, allowPublic, denyRules)
	if err != nil {
		return nil, err
	}
	if err := ctx.Err(); err != nil {
		return nil, err
	}
	if err := b.reconcileCreate(ctx, tc); err != nil {
		return nil, err
	}
	// An unsuccessful stop cannot make the old worker eligible for the
	// same-leaf fast path. Retire its exact ID before any policy or reuse.
	if tc.retiringWorker != "" {
		if err := b.removeExecWorkerLocked(ctx, tc, tc.retiringWorker); err != nil {
			return nil, err
		}
	}
	if ucfg := b.currentUpstreamProxy(); normalizeUpstreamProxyMode(ucfg.Mode) == UpstreamProxyModeBlocked {
		return nil, blockedProxyError(ucfg.Reason)
	}
	if (b.leased || b.cfg.RestrictRunAccess) && tc.scopeHash != sh && (tc.workerID != "" || len(tc.mcps) != 0) {
		// A surviving command or MCP session must not inherit a new scope.
		// Do not publish an updated proxy until every old caller is gone.
		if tc.activeExecs.Load() != 0 {
			return nil, errors.New("cannot rotate an active worker policy")
		}
		if err := b.removeMCPs(ctx, tc); err != nil {
			return nil, err
		}
		if tc.workerID != "" {
			if err := b.removeExecWorkerLocked(ctx, tc, tc.workerID); err != nil {
				return nil, err
			}
		}
	}
	var assignment runChecks
	var cachedRun bool
	if b.cfg.RestrictRunAccess {
		// Never create a full-task mount for a missing assignment. Recheck
		// owner, mode and directory identity even when Docker's TTL is fresh.
		currentRun := tc.run
		if tc.workerID == "" || tc.scopeHash != sh {
			currentRun = runChecks{}
		}
		assignment, err = currentRun.bind(ctx, b.cfg.WorkspaceRoot, taskID, leaf)
		if err != nil {
			return nil, err
		}
		cachedRun = currentRun.matches(assignment)
		if tc.workerID != "" && !cachedRun {
			if tc.activeExecs.Load() != 0 {
				return nil, errUntrustedRun
			}
			if err := b.removeExecWorkerLocked(ctx, tc, tc.workerID); err != nil {
				return nil, err
			}
		}
	}
	curGen := b.upstreamGen.Load()

	// Fast path: reuse verified live worker & proxy within TTL without Docker HTTP round-trips.
	if tc.scopeHash == sh && tc.proxyID != "" && tc.workerID != "" && !tc.verifiedAt.IsZero() && time.Since(tc.verifiedAt) < taskVerifyTTL {
		if _, err := os.Stat(filepath.Join(b.localAuditDir(taskID), EgressEndpointFileName)); err != nil {
			b.writeTaskProxyEndpoint(ctx, taskID, tc.proxyID, netName)
		}
		if tc.syncedProxyGen != curGen {
			ucfg := b.currentUpstreamProxy()
			if err := b.syncTaskUpstreamProxyFile(taskID, ucfg); err != nil && normalizeUpstreamProxyMode(ucfg.Mode) != UpstreamProxyModeDirect {
				return nil, fmt.Errorf("sync upstream proxy for task %s: %w", taskID, err)
			}
			tc.syncedProxyGen = curGen
		}
		return tc, nil
	}

	if tc.scopeHash == sh {
		proxyOK := tc.proxyID != "" && b.startContainer(ctx, tc.proxyID) == nil
		if !proxyOK && tc.proxyID != "" {
			if err := b.removeContainer(ctx, tc.proxyID); err != nil {
				return nil, err
			}
			tc.proxyID = ""
		}
		if proxyOK {
			if tc.syncedProxyGen != curGen || tc.verifiedAt.IsZero() {
				ucfg := b.currentUpstreamProxy()
				if err := b.syncTaskUpstreamProxyFile(taskID, ucfg); err != nil && normalizeUpstreamProxyMode(ucfg.Mode) != UpstreamProxyModeDirect {
					return nil, fmt.Errorf("sync upstream proxy for task %s: %w", taskID, err)
				}
				tc.syncedProxyGen = curGen
			}
			if err := b.ensureWorkerStarted(ctx, tc); err != nil {
				return nil, err
			}
			if tc.workerID != "" {
				tc.verifiedAt = time.Now()
				return tc, nil
			}
		}
	}

	// Tear down the old policy before any operation that could fail during
	// replacement. An unsuccessful cleanup remains pinned for retry.
	if tc.scopeHash != sh && tc.proxyID != "" {
		tc.verifiedAt = time.Time{}
		if err := b.removeTracked(ctx, &tc.proxyID); err != nil {
			return nil, err
		}
		tc.scopeHash = ""
	}
	hostTask, hostAudit, err := b.taskMounts(ctx, taskID)
	if err != nil {
		return nil, err
	}
	if err := prepareTaskDirectories(b.cfg.WorkspaceRoot, b.cfg.AuditRoot, taskID); err != nil {
		return nil, fmt.Errorf("prepare isolated directories: %w", err)
	}
	ucfg := b.currentUpstreamProxy()
	if err := b.syncTaskUpstreamProxyFile(taskID, ucfg); err != nil && normalizeUpstreamProxyMode(ucfg.Mode) != UpstreamProxyModeDirect {
		return nil, fmt.Errorf("write upstream proxy for task %s: %w", taskID, err)
	}

	// Ensure per-task internal network (no direct egress) and shared egress-net for the proxy.
	if err := b.inspectOrCreateNetwork(ctx, netName, true, taskID, &tc.netID, true); err != nil {
		return nil, err
	}
	// Recreate proxy if missing or scope changed. Bind the deny list and
	// the attachment to the same two immutable network identities.
	if tc.proxyID == "" {
		var egressID string
		if err := b.inspectOrCreateNetwork(ctx, b.cfg.EgressNet, false, "", &egressID, true); err != nil {
			return nil, err
		}
		never, err := b.proxyNeverList(ctx, netName, tc.netID, egressID)
		if err != nil {
			return nil, err
		}
		proxyEnv := []string{
			"SAFEGUARD_TASK_ID=" + taskID,
			"SAFEGUARD_SCOPE_DOMAINS=" + strings.Join(scopeDomains, ","),
			"SAFEGUARD_SCOPE_CIDRS=" + strings.Join(scopeCIDRs, ","),
			fmt.Sprintf("SAFEGUARD_PROXY_PORT=%d", DefaultProxyPort),
			fmt.Sprintf("SAFEGUARD_SOCKS_PORT=%d", DefaultSocksPort),
			"SAFEGUARD_EGRESS_LOG_PATH=/audit/egress.jsonl",
			"SAFEGUARD_NEVER_CIDRS=" + never,
		}
		if allowPublic {
			proxyEnv = append(proxyEnv, "SAFEGUARD_ALLOW_PUBLIC_EGRESS=1")
		}
		if denyEnv, derr := marshalDenyRulesEnv(denyRules); derr != nil {
			return nil, derr
		} else if denyEnv != "" {
			proxyEnv = append(proxyEnv, "SAFEGUARD_DENY_RULES="+denyEnv)
		}
		proxySpec := map[string]any{
			"Image": b.cfg.ProxyImage,
			"User":  fmt.Sprintf("%d:%d", WorkerUID, WorkerGID),
			"Env":   proxyEnv,
			"Labels": map[string]string{
				LabelTask:       taskID,
				LabelComponent:  ComponentProxy,
				LabelDeployment: b.cfg.DeploymentID,
				LabelManagedBy:  ManagedByRunner,
			},
			"HostConfig": map[string]any{
				"ReadonlyRootfs": true,
				"CapDrop":        []string{"ALL"},
				"SecurityOpt":    []string{"no-new-privileges:true"},
				"PidsLimit":      int64(256),
				"Memory":         int64(256 << 20),
				"NanoCpus":       b.proxyNanoCPUs(),

				"LogConfig": map[string]any{"Type": "json-file", "Config": map[string]string{"max-size": "5m", "max-file": "2"}}, "NetworkMode": tc.netID,
				"Binds": []string{hostAudit + ":/audit:rw"},
			},
		}
		// Omit "Dns" when unset so the serialized spec stays byte-identical
		// to the pre-feature form for SAFEGUARD_TASK_DNS-less deployments.
		if len(b.cfg.TaskDNS) > 0 {
			proxySpec["HostConfig"].(map[string]any)["Dns"] = b.cfg.TaskDNS
		}
		pid, err := b.createContainer(ctx, tc, proxyName, proxySpec)
		if err != nil {
			return nil, err
		}
		tc.proxyID, tc.scopeHash, tc.verifiedAt = pid, "", time.Time{}
		if err := b.connectNetwork(ctx, egressID, pid); err != nil {
			return nil, errors.Join(err, b.removeTracked(ctx, &tc.proxyID))
		}
		if err := b.startContainer(ctx, pid); err != nil {
			return nil, errors.Join(err, b.removeTracked(ctx, &tc.proxyID))
		}
		tc.scopeHash = sh
	}
	b.writeTaskProxyEndpoint(ctx, taskID, tc.proxyID, netName)

	// Recover does not know the proxy's scope. After reconciling the proxy,
	// start any tracked worker before reusing it, including workers found stopped
	// after a Docker restart.
	if err := b.ensureWorkerStarted(ctx, tc); err != nil {
		return nil, err
	}

	// Create worker container strictly matching CONTRACT.md §4.
	if tc.workerID == "" {
		if b.cfg.RestrictRunAccess {
			// ensureWorkerStarted can discard a stale worker after the
			// initial check. Its cached tree receipt cannot cross generations.
			check := assignment
			if cachedRun {
				check = runChecks{}
			}
			rechecked, err := check.bind(ctx, b.cfg.WorkspaceRoot, taskID, leaf)
			if err != nil {
				return nil, err
			}
			if !rechecked.matches(assignment) {
				return nil, errUntrustedRun
			}
		}
		proxyURL := fmt.Sprintf("http://%s:%d", proxyName, DefaultProxyPort)
		socksURL := fmt.Sprintf("socks5h://%s:%d", proxyName, DefaultSocksPort)
		workerSpec := map[string]any{
			"Image":      b.cfg.WorkerImage,
			"Cmd":        []string{"/usr/local/bin/safeguard-exec-wrap", "--init-v2"},
			"User":       fmt.Sprintf("%d:%d", WorkerUID, WorkerGID),
			"WorkingDir": "/workspace",
			"Env": []string{
				"PATH=/usr/local/sbin:/usr/local/bin:/usr/sbin:/usr/bin:/sbin:/bin",
				"HOME=/home/exec",
				"LANG=C.UTF-8",
				"TERM=xterm",
				"PYTHONPYCACHEPREFIX=" + WorkerPycachePrefix,
				"PYTHONDONTWRITEBYTECODE=1",
				"PYTHONNOUSERSITE=1",
				"HTTP_PROXY=" + proxyURL,
				"HTTPS_PROXY=" + proxyURL,
				"ALL_PROXY=" + socksURL,
				"NO_PROXY=localhost,127.0.0.1",
				"http_proxy=" + proxyURL,
				"https_proxy=" + proxyURL,
				"all_proxy=" + socksURL,
				"no_proxy=localhost,127.0.0.1",
			},
			"Labels": map[string]string{
				LabelTask:       taskID,
				LabelComponent:  ComponentWorker,
				LabelDeployment: b.cfg.DeploymentID,
				LabelManagedBy:  ManagedByRunner,
			},
			"HostConfig": map[string]any{
				"ReadonlyRootfs": true,
				"CapDrop":        []string{"ALL"},
				"SecurityOpt":    []string{"no-new-privileges:true"},
				"PidsLimit":      int64(1024),
				"Memory":         b.workerMemoryBytes(),
				"NanoCpus":       b.workerNanoCPUs(),

				"LogConfig": map[string]any{"Type": "json-file", "Config": map[string]string{"max-size": "5m", "max-file": "2"}},
				// The pycache prefix mirrors absolute source paths. Only the subtrees for
				// writable source directories are writable, so py_compile still works and
				// the prebuilt stdlib entries stay on the read-only rootfs.
				"Tmpfs": map[string]string{
					"/tmp":                             "rw,noexec,nosuid,size=512m",
					"/home/exec":                       fmt.Sprintf("rw,nosuid,size=128m,uid=%d,gid=%d,mode=0700", WorkerUID, WorkerGID),
					WorkerPycachePrefix + "/workspace": fmt.Sprintf("rw,noexec,nosuid,size=64m,uid=%d,gid=%d,mode=0700", WorkerUID, WorkerGID),
					WorkerPycachePrefix + "/tmp":       fmt.Sprintf("rw,noexec,nosuid,size=64m,uid=%d,gid=%d,mode=0700", WorkerUID, WorkerGID),
					WorkerPycachePrefix + "/home/exec": fmt.Sprintf("rw,noexec,nosuid,size=64m,uid=%d,gid=%d,mode=0700", WorkerUID, WorkerGID),
				},
				"Binds":       []string{hostTask + ":/workspace:rw"},
				"NetworkMode": tc.netID,
			},
		}
		if b.cfg.RestrictRunAccess {
			// Structured bind mounts never create a missing host source. Do
			// not import nested mounts or expose the parent and its siblings.
			host := workerSpec["HostConfig"].(map[string]any)
			delete(host, "Binds")
			host["Mounts"] = []map[string]any{{
				"Type": "bind", "Source": filepath.Join(hostTask, assignment.leaf),
				"Target":      "/workspace/" + assignment.leaf,
				"BindOptions": map[string]any{"NonRecursive": true, "Propagation": "rprivate"},
			}}
		}
		wid, err := b.createContainer(ctx, tc, workerName, workerSpec)
		if err != nil {
			return nil, err
		}
		tc.workerID, tc.verifiedAt, tc.run = wid, time.Time{}, assignment
		if err := b.startContainer(ctx, wid); err != nil {
			return nil, errors.Join(err, b.removeExecWorkerLocked(ctx, tc, wid))
		}
		tc.lastExecAt.CompareAndSwap(0, time.Now().UnixNano())
	}

	tc.verifiedAt = time.Now()
	tc.syncedProxyGen = curGen
	return tc, nil
}

// Caller holds cleanupMu. Pin the ID even if startup failed because Docker
// may have accepted the start before the caller lost its response.
func (b *DockerBackend) removeTracked(ctx context.Context, id *string) error {
	cctx, cancel := cleanupContext(ctx)
	defer cancel()
	if err := b.removeContainer(cctx, *id); err != nil {
		return err
	}
	*id = ""
	return nil
}

// ensureWorkerStarted runs under the task lifecycle lock. Clear a stale ID only
// after Docker confirms removal or absence so cleanup can be retried on failure.
func (b *DockerBackend) ensureWorkerStarted(ctx context.Context, tc *taskContainers) error {
	if tc.workerID == "" {
		return nil
	}
	if startErr := b.startContainer(ctx, tc.workerID); startErr != nil {
		if removeErr := b.removeContainer(ctx, tc.workerID); removeErr != nil {
			tc.rejectWorker(tc.workerID)
			return errors.Join(startErr, removeErr)
		}
		b.clearWorkerID(tc, tc.workerID)
	}
	return nil
}

// Exec runs req.Argv directly inside the task's worker container via /usr/local/bin/safeguard-exec-wrap
// (zero shell interpolation, isolated process group, SIGTERM -> 5s -> SIGKILL on timeout).
func (b *DockerBackend) Exec(ctx context.Context, taskID string, req ExecRequest) (ExecResponse, error) {
	if err := ValidateTaskID(taskID); err != nil {
		return ExecResponse{}, err
	}
	if err := ValidateExecRequest(&req); err != nil {
		return ExecResponse{}, err
	}
	if err := req.applyRunPolicy(b.cfg.RestrictRunAccess); err != nil {
		return ExecResponse{}, err
	}
	if ucfg := b.currentUpstreamProxy(); normalizeUpstreamProxyMode(ucfg.Mode) == UpstreamProxyModeBlocked {
		return ExecResponse{}, blockedProxyError(ucfg.Reason)
	}
	tc, epoch, err := b.pinTask(taskID)
	if err != nil {
		return ExecResponse{}, err
	}
	release, err := b.runs.acquire(ctx, taskID, req)
	if err != nil {
		return ExecResponse{}, err
	}
	defer release()
	for attempt := 0; attempt < 2; attempt++ {
		workerID, err := b.reserveExecWorker(ctx, tc, req, epoch)
		if err != nil {
			return ExecResponse{}, err
		}
		tc.lastExecAt.Store(time.Now().UnixNano())
		resp, err := b.execContainer(ctx, workerID, req, func(ctx context.Context) error { return b.removeExecWorker(ctx, tc, workerID) })
		tc.lastExecAt.Store(time.Now().UnixNano())
		tc.activeExecs.Add(-1)
		if attempt == 0 && errors.Is(err, errExecContainerStale) && ctx.Err() == nil {
			// HTTP 409 does not prove this worker was removed. A
			// replacement must never inherit its mount or its processes.
			if removeErr := b.removeExecWorker(ctx, tc, workerID); removeErr != nil {
				return ExecResponse{}, errors.Join(err, removeErr)
			}
			continue
		}
		return resp, err
	}
	return ExecResponse{}, errors.New("exec attempts exhausted")
}

// Pin the exact checked worker before releasing the lifecycle lock. A sibling
// cannot remove it between verification and capture and substitute a new ID.
func (b *DockerBackend) reserveExecWorker(ctx context.Context, tc *taskContainers, req ExecRequest, epoch uint64) (string, error) {
	tc.cleanupMu.Lock()
	defer tc.cleanupMu.Unlock()
	if _, err := b.ensureAssignedTaskLocked(ctx, tc, req.ScopeDomains, req.ScopeCIDRs, req.AllowPublicEgress, req.DenyRules, &epoch, req.RunDir); err != nil {
		return "", err
	}
	if err := ctx.Err(); err != nil {
		return "", err
	}
	b.mu.Lock()
	current := !b.stopping[tc.taskID] && b.tasks[tc.taskID] == tc && tc.mcpEpoch == epoch
	b.mu.Unlock()
	if !current || tc.pendingCreate != nil || tc.retiringWorker != "" || tc.workerID == "" || req.restrictRun && tc.run.leaf != req.RunDir {
		return "", fmt.Errorf("%w: task %s stopped or removed", ErrNotFound, tc.taskID)
	}
	tc.activeExecs.Add(1)
	return tc.workerID, nil
}

func (b *DockerBackend) execContainer(ctx context.Context, workerID string, req ExecRequest, cleanup func(context.Context) error) (ExecResponse, error) {
	start := time.Now()
	// Wrap argv with safeguard-exec-wrap so every exec gets its own process group,
	// enforces timeout_ms (SIGTERM group -> 5s -> SIGKILL -> exit 124) without
	// relying on any agent-writable state.
	wrappedArgv := req.wrapperCommand()

	envList := make([]string, 0, len(req.Env))
	for k, v := range req.Env {
		envList = append(envList, k+"="+v)
	}
	sort.Strings(envList)

	createResp, err := b.dockerDo(ctx, http.MethodPost, "/containers/"+url.PathEscape(workerID)+"/exec", map[string]any{
		"AttachStdout": true,
		"AttachStderr": true,
		"Tty":          false,
		"User":         fmt.Sprintf("%d:%d", WorkerUID, WorkerGID),
		"WorkingDir":   req.initialDirectory(),
		"Env":          envList,
		"Cmd":          wrappedArgv,
	})
	if err != nil {
		return ExecResponse{}, err
	}
	defer createResp.Body.Close()
	if createResp.StatusCode >= 300 {
		if createResp.StatusCode == http.StatusNotFound || createResp.StatusCode == http.StatusConflict {
			return ExecResponse{}, fmt.Errorf("%w: create exec: HTTP %d", errExecContainerStale, createResp.StatusCode)
		}
		return ExecResponse{}, fmt.Errorf("create exec: HTTP %d", createResp.StatusCode)
	}
	execID, err := createdDockerID(createResp.Body)
	if err != nil {
		return ExecResponse{}, err
	}

	// Give the HTTP start stream a small buffer over timeout_ms (5s SIGKILL grace + 5s slack).
	execCtx, cancel := context.WithTimeout(ctx, time.Duration(req.TimeoutMS)*time.Millisecond+12*time.Second)
	defer cancel()

	execStart := time.Now()
	startResp, err := b.dockerDo(execCtx, http.MethodPost, "/exec/"+url.PathEscape(execID)+"/start", map[string]any{
		"Detach": false,
		"Tty":    false,
	})
	if err != nil {
		return ExecResponse{}, errors.Join(err, cleanup(ctx))
	}
	defer startResp.Body.Close()
	if startResp.StatusCode >= 300 {
		return ExecResponse{}, errors.Join(fmt.Errorf("start exec: HTTP %d", startResp.StatusCode), cleanup(ctx))
	}

	stdout, stderr, truncated, streamErr := demuxDockerStream(startResp.Body, MaxOutputBytes)
	if err := errors.Join(streamErr, execCtx.Err()); err != nil {
		return ExecResponse{}, errors.Join(err, cleanup(ctx))
	}

	ic, cancelInspect := cleanupContext(ctx)
	defer cancelInspect()
	exitCode, err := b.completedExec(ic, execID, workerID)
	if err != nil {
		return ExecResponse{}, errors.Join(err, cleanup(ctx))
	}
	// safeguard-exec-wrap exits 124 when it enforces timeout_ms, but the command
	// itself can also exit 124 (coreutils `timeout N cmd` does). Only the
	// wrapper's own timeout can take timeout_ms or longer, so a 124 that came
	// back sooner is the command's exit code: keep the worker.
	timedOut := exitCode == 124 && time.Since(execStart) >= time.Duration(req.TimeoutMS)*time.Millisecond
	if timedOut || ctx.Err() != nil {
		// Prefer targeted UID process sweep via safeguard-exec-wrap --kill-uid: it kills
		// setsid/double-fork descendants (all uid-10001 processes) WITHOUT destroying
		// the container, its bind mounts, or forcing a cold container recreate for
		// subsequent commands in the run. Fall back to container removal only if the
		// sweep itself cannot prove all processes died.
		if kerr := b.killWorkerByProcScan(ic, workerID); kerr != nil {
			if cerr := cleanup(ctx); cerr != nil {
				return ExecResponse{}, cerr
			}
		}
	}
	return ExecResponse{
		ExitCode:   exitCode,
		Stdout:     stdout,
		Stderr:     stderr,
		Truncated:  truncated,
		TimedOut:   timedOut,
		DurationMS: time.Since(start).Milliseconds(),
	}, nil
}

// removeExecWorker removes the exact container that ran this exec. A timeout
// also terminates sibling execs in that task, while preserving /workspace.
// Never remove a replacement worker, or forget a failed cleanup.
func (b *DockerBackend) removeExecWorker(ctx context.Context, tc *taskContainers, workerID string) error {
	tc.cleanupMu.Lock()
	defer tc.cleanupMu.Unlock()
	return b.removeExecWorkerLocked(ctx, tc, workerID)
}

func (b *DockerBackend) removeExecWorkerLocked(ctx context.Context, tc *taskContainers, workerID string) error {
	cctx, cancel := cleanupContext(ctx)
	defer cancel()
	if err := b.removeContainer(cctx, workerID); err != nil {
		tc.rejectWorker(workerID)
		return fmt.Errorf("exec cleanup for task %s: %w", tc.taskID, err)
	}
	b.clearWorkerID(tc, workerID)
	return nil
}

// Caller holds cleanupMu. A late stream error from a sibling execution can
// concern an already retired ID. It must not invalidate the replacement.
func (tc *taskContainers) rejectWorker(id string) {
	if id != "" && tc.workerID == id {
		tc.retiringWorker = id
		tc.verifiedAt = time.Time{}
	}
}

// Kill terminates EVERY uid-10001 process inside the task's worker container
// (excluding PID 1) using the worker UID and /proc, without relying on
// any agent-writable state. If the process scan fails or reports surviving
// processes, Kill falls back to force-removing the worker container so no
// process can ever survive Pause/Stop (preserving /workspace for the next exec).
// The worker ID is cleared only once the container is proven stopped or absent;
// a cleanup that cannot be proven returns an error so the caller can retry.
func (b *DockerBackend) Kill(ctx context.Context, taskID string) error {
	tc, done, err := b.beginStop(taskID)
	if err != nil {
		return err
	}
	defer done()
	if tc == nil {
		return b.confirmUntracked(ctx, taskID)
	}

	mcpErr := b.removeMCPs(ctx, tc)
	killErr := b.killCaptured(ctx, tc)
	cctx, cancel := cleanupContext(ctx)
	defer cancel()
	return errors.Join(mcpErr, killErr, b.reconcileCreate(cctx, tc))
}

// Reserve the task name across inventory, shutdown and network cleanup.
// This also protects the gap between checking for an untracked container
// and retiring an orphan network. Never wait on cleanupMu with b.mu held.
func (b *DockerBackend) beginStop(id string) (*taskContainers, func(), error) {
	if err := ValidateTaskID(id); err != nil {
		return nil, nil, err
	}
	b.mu.Lock()
	if b.stopping[id] {
		b.mu.Unlock()
		return nil, nil, fmt.Errorf("%w: task stop in progress", ErrDockerUnavailable)
	}
	if b.stopping == nil {
		b.stopping = make(map[string]bool)
	}
	b.stopping[id] = true
	tc := b.tasks[id]
	b.mu.Unlock()
	if tc != nil {
		tc.cleanupMu.Lock()
	}
	return tc, func() {
		b.mu.Lock()
		delete(b.stopping, id)
		if tc != nil {
			// Also invalidate work pinned before an unsuccessful stop.
			tc.mcpEpoch++
		}
		b.mu.Unlock()
		if tc != nil {
			tc.cleanupMu.Unlock()
		}
	}, nil
}

// killCaptured runs the kill sequence for the worker recorded in tc. It must be
// called with tc.cleanupMu held. tc.workerID is mutated under b.mu so a
// concurrent ensureTask cannot resurrect a half-removed container.
func (b *DockerBackend) killCaptured(ctx context.Context, tc *taskContainers) error {
	workerID := tc.workerID
	if workerID == "" {
		return nil
	}

	// An exec already in flight can start after a successful process scan.
	// Removing its pinned worker ID fences that race without discarding files.
	if tc.activeExecs.Load() > 0 || tc.retiringWorker == workerID {
		return b.removeExecWorkerLocked(ctx, tc, workerID)
	}
	err := b.killWorkerByProcScan(ctx, workerID)
	if err == nil {
		return nil
	}
	if errors.Is(err, ErrNotFound) {
		// The worker container is gone: nothing can survive it.
		b.clearWorkerID(tc, workerID)
		tc.verifiedAt = time.Time{}
		return nil
	}

	// Fail closed: force-remove the worker container (kernel destroys the
	// entire PID namespace & cgroup) while keeping /workspace and the task
	// network/proxy intact so the next exec recreates a clean worker.
	log.Printf("[runner] /proc uid kill for task %s failed (%v); force-removing worker container", tc.taskID, err)
	cctx, cancel := cleanupContext(ctx)
	defer cancel()
	if rerr := b.removeContainer(cctx, workerID); rerr != nil {
		tc.rejectWorker(workerID)
		// Keep the ID: a retry must still be able to find and remove the worker,
		// and a paused task must not look cleaned up while the container lives.
		return fmt.Errorf("kill task %s: proc scan: %v; %w", tc.taskID, err, rerr)
	}
	b.clearWorkerID(tc, workerID)
	tc.verifiedAt = time.Time{}
	return nil
}

func (b *DockerBackend) clearWorkerID(tc *taskContainers, workerID string) {
	b.mu.Lock()
	if cur := b.tasks[tc.taskID]; cur == tc && cur.workerID == workerID {
		cur.workerID = ""
		cur.retiringWorker = ""
		cur.verifiedAt = time.Time{}
		cur.run = runChecks{}
	}
	b.mu.Unlock()
}

func (b *DockerBackend) killWorkerByProcScan(ctx context.Context, workerID string) error {
	resp, err := b.dockerDo(ctx, http.MethodPost, "/containers/"+url.PathEscape(workerID)+"/exec", map[string]any{
		"AttachStdout": true,
		"AttachStderr": true,
		"Tty":          false,
		"User":         fmt.Sprintf("%d:%d", WorkerUID, WorkerGID),
		"Cmd":          []string{"/usr/local/bin/safeguard-exec-wrap", "--kill-uid", strconv.Itoa(WorkerUID)},
	})
	if err != nil {
		return err
	}
	defer resp.Body.Close()
	if resp.StatusCode == http.StatusNotFound {
		return fmt.Errorf("%w: worker %s gone", ErrNotFound, workerID)
	}
	if resp.StatusCode >= 300 {
		return fmt.Errorf("kill exec create: HTTP %d", resp.StatusCode)
	}
	execID, err := createdDockerID(resp.Body)
	if err != nil {
		return err
	}
	kctx, cancel := context.WithTimeout(ctx, 5*time.Second)
	defer cancel()
	execPath := "/exec/" + url.PathEscape(execID)
	sresp, err := b.dockerDo(kctx, http.MethodPost, execPath+"/start", map[string]any{"Detach": false, "Tty": false})
	if err != nil {
		return err
	}
	if sresp.StatusCode != http.StatusOK {
		sresp.Body.Close()
		return fmt.Errorf("kill exec start: HTTP %d", sresp.StatusCode)
	}
	_, err = io.Copy(io.Discard, sresp.Body)
	sresp.Body.Close()
	if err != nil {
		return fmt.Errorf("kill exec start: %w", err)
	}

	exitCode, err := b.completedExec(kctx, execID, workerID)
	if err != nil {
		return err
	}
	if exitCode != 0 {
		return fmt.Errorf("kill-uid exited %d", exitCode)
	}
	return nil
}

// A successful exit must refer to the exact command on the captured
// worker. The same proof is required when confirming a stop.
func (b *DockerBackend) completedExec(ctx context.Context, execID, workerID string) (int, error) {
	resp, err := b.dockerDo(ctx, http.MethodGet, "/exec/"+url.PathEscape(execID)+"/json", nil)
	if err != nil {
		return 0, err
	}
	defer resp.Body.Close()
	if resp.StatusCode != http.StatusOK {
		return 0, fmt.Errorf("cannot prove exec completed (HTTP %d)", resp.StatusCode)
	}
	var ins struct {
		ID          string `json:"ID"`
		ContainerID string `json:"ContainerID"`
		Running     *bool  `json:"Running"`
		ExitCode    *int   `json:"ExitCode"`
	}
	if err := decodeDockerReceipt(resp.Body, &ins); err != nil {
		return 0, fmt.Errorf("cannot prove exec completed: %w", err)
	}
	if ins.ID != execID || ins.ContainerID != workerID || ins.Running == nil || *ins.Running || ins.ExitCode == nil {
		return 0, errors.New("cannot prove exec completed on the captured worker")
	}
	return *ins.ExitCode, nil
}

// Delete kills and removes the task's worker container, egress proxy container, and
// per-task internal network, while preserving /app/data/tasks/<id> on disk.
// The task stays in the in-memory map until every resource is proven stopped or
// absent: a failed cleanup must remain visible and retryable instead of leaving
// a worker or proxy running while the control plane forgets its identifiers.
func (b *DockerBackend) Delete(ctx context.Context, taskID string) error {
	tc, done, err := b.beginStop(taskID)
	if err != nil {
		return err
	}
	defer done()
	if tc == nil {
		if err := b.confirmUntracked(ctx, taskID); err != nil || !b.leased {
			return err
		}
		return b.removeTaskNetwork(ctx, b.resourceName(b.cfg.TaskNetPrefix, taskID), taskID)
	}

	cctx, cancel := cleanupContext(ctx)
	defer cancel()

	if err := b.removeMCPs(cctx, tc); err != nil {
		return err
	}

	// Removing the worker also stops its processes and detaches the network
	// endpoint. A process scan alone leaves PID 1 and the endpoint alive.
	workerID := tc.workerID
	if err := b.removeContainer(cctx, workerID); err != nil {
		tc.rejectWorker(workerID)
		return fmt.Errorf("delete task %s worker: %w", taskID, err)
	}
	b.clearWorkerID(tc, workerID)
	tc.verifiedAt = time.Time{}

	var errs []error
	if err := b.removeContainer(cctx, tc.proxyID); err != nil {
		errs = append(errs, err)
	} else {
		tc.proxyID = ""
	}
	// A lost create receipt must not delay stopping known processes. Keep
	// the task and network reserved until the missing creation is settled.
	if err := b.reconcileCreate(cctx, tc); err != nil {
		return fmt.Errorf("delete task %s: %w", taskID, errors.Join(append(errs, err)...))
	}
	if err := b.removePinnedNetwork(cctx, tc.netName, taskID, tc.netID); err != nil {
		errs = append(errs, err)
	} else {
		tc.netName, tc.netID = "", ""
	}
	if len(errs) > 0 {
		return fmt.Errorf("delete task %s: %w", taskID, errors.Join(errs...))
	}

	b.mu.Lock()
	if b.tasks[taskID] == tc {
		delete(b.tasks, taskID)
	}
	b.mu.Unlock()
	return nil
}

// demuxDockerStream parses Docker's 8-byte multiplexed stdout/stderr framing
// ([stream_type, 0, 0, 0, size_be32]) and caps each stream at maxBytes.
func demuxDockerStream(r io.Reader, maxBytes int) (stdout, stderr string, truncated bool, err error) {
	var outBuf, errBuf bytes.Buffer
	hdr := make([]byte, 8)
	for {
		if _, err := io.ReadFull(r, hdr); err != nil {
			if errors.Is(err, io.EOF) {
				break
			}
			return outBuf.String(), errBuf.String(), truncated, err
		}
		streamType := hdr[0]
		frameLen := int64(binary.BigEndian.Uint32(hdr[4:8]))
		if frameLen <= 0 {
			continue
		}
		var dst *bytes.Buffer
		if streamType == 2 {
			dst = &errBuf
		} else {
			dst = &outBuf
		}
		rem := int64(maxBytes - dst.Len())
		if rem > 0 {
			take := frameLen
			if take > rem {
				take = rem
				truncated = true
			}
			if _, err := io.CopyN(dst, r, take); err != nil {
				return outBuf.String(), errBuf.String(), truncated, err
			}
			frameLen -= take
		} else {
			truncated = true
		}
		if frameLen > 0 {
			if _, err := io.CopyN(io.Discard, r, frameLen); err != nil {
				return outBuf.String(), errBuf.String(), truncated, err
			}
		}
	}
	return outBuf.String(), errBuf.String(), truncated, nil
}
