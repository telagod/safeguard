package sandbox

import (
	"context"
	"crypto/rand"
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"fmt"
	"log"
	"maps"
	"net"
	"net/http"
	"net/netip"
	"net/url"
	"os"
	"path"
	"regexp"
	"slices"
	"sort"
	"strconv"
	"strings"
	"sync"
	"time"
)

// Kubernetes-specific labels and annotations. Task IDs may contain characters or
// lengths that Kubernetes names and label values reject, so objects are keyed by a
// short hash of the task ID (LabelTaskHash) and carry the real ID in an annotation.
const (
	LabelTaskHash      = "safeguard.task_hash"
	AnnotationTaskID   = "safeguard.task"
	AnnotationScope    = "safeguard.scope_hash"
	kubeSATokenPath    = "/var/run/secrets/kubernetes.io/serviceaccount/token"
	kubeSACAPath       = "/var/run/secrets/kubernetes.io/serviceaccount/ca.crt"
	kubeSANSPath       = "/var/run/secrets/kubernetes.io/serviceaccount/namespace"
	kubeDefaultTimeout = 2 * time.Minute
)

// KubeConfig configures the KubernetesBackend for safeguard-runner.
type KubeConfig struct {
	RestrictRunAccess bool
	APIServer         string // default https://$KUBERNETES_SERVICE_HOST:$KUBERNETES_SERVICE_PORT
	TokenPath         string // default service-account token path (re-read on every request: bound tokens rotate)
	CAPath            string // default service-account CA path
	Namespace         string // default: the runner's own namespace

	WorkerImage      string
	ProxyImage       string
	ImagePullPolicy  string // IfNotPresent by default
	RuntimeClassName string // optional, e.g. gvisor or kata
	ServiceAccount   string // service account for worker/proxy pods (token is never mounted)

	// DataClaim is the PersistentVolumeClaim shared with the panel and the runner.
	// Strict workers mount only the assigned leaf below /workspace. Shared
	// workers mount <TasksSubPath>/<task id> at /workspace. Proxies mount
	// <AuditSubPath>/<task id> at /audit.
	DataClaim    string
	TasksSubPath string // default "tasks"
	AuditSubPath string // default "egress-audit"

	// WorkspaceRoot and AuditRoot are where the runner itself mounts the same two
	// directories, so it can create and chown per-task directories before a pod
	// mounts them (kubelet would otherwise create them root:root 0755).
	WorkspaceRoot string
	AuditRoot     string

	// ProxyDeniedCIDRs are added to DefaultProxyDeniedCIDRs, the egress "except"
	// list on the proxy's per-task NetworkPolicy (defence in depth below the proxy's
	// own allowlist). Scope CIDRs of the task are added back as explicit allow rules.
	ProxyDeniedCIDRs []string
	// DNSNamespace/DNSPodLabels select the cluster DNS pods the proxy may query.
	// Empty labels fall back to k8s-app=kube-dns (never every pod in the namespace).
	DNSNamespace string
	DNSPodLabels map[string]string
	// ClusterCIDRs are the cluster's pod, service and node CIDRs. No task scope
	// can open them (NetworkPolicy except + proxy deny). Without them, scope
	// CIDRs that overlap private, loopback or link-local ranges are refused.
	// Where the API server endpoints (default/kubernetes) lie outside them, as
	// on managed clusters, list their addresses too: only the Service IP is added.
	ClusterCIDRs []string

	PodReadyTimeout time.Duration

	// PinNode, when set, schedules task pods onto that node (nodeAffinity on
	// metadata.name). Needed when DataClaim is ReadWriteOnce: every pod mounting it
	// must share a node.
	PinNode string

	// Worker resources; defaults mirror DockerBackend (2 CPU, 2Gi).
	WorkerCPULimit    string
	WorkerMemoryLimit string

	// allowPlainHTTP lets tests use an http:// fake API server. Never set in
	// production: the service-account token would travel in clear.
	allowPlainHTTP bool
}

// kubeTask is never modified once stored in KubernetesBackend.tasks: updates
// store a new copy under mu, so readers holding a pointer never race.
type kubeTask struct {
	run            runChecks // immutable with this worker UID
	taskID         string
	hash           string
	scopeHash      string
	workerPod      string // pod names are unique per generation (kubePodName)
	workerUID      string
	workerRetiring bool // cleanup failed, so this UID must never run another command
	proxyPod       string
	proxyUID       string
	proxyIP        string // ClusterIP of the per-task proxy Service
	serviceUID     string // identity of the Service observed with this worker
	// If POST did not return a trustworthy UID, only the unchanged object
	// version from that response may be cleaned up. No version requires 404.
	servicePending bool
	serviceVersion string
	records        kubeReceipts
	// A failed leased recovery may be retried only against its original
	// inventory. Several old generations can exist for the same task.
	recovery bool
	// verified is set once this process has applied the task's policies and
	// probed its network; adopted tasks (Recover) are re-checked on first use.
	verified bool
}

type kubeTaskLock struct {
	sync.Mutex
	refs    int
	deletes int // Deletes done under this lock, so a queued exec does not resurrect the task
}

// KubernetesBackend implements Backend by creating per-task worker and egress-proxy
// pods through the Kubernetes API. It needs no container runtime socket: isolation
// comes from pod security settings and per-task NetworkPolicies.
type KubernetesBackend struct {
	runs   runQueue
	leased bool
	*kubeClient
	cfg   KubeConfig
	mu    sync.Mutex
	tasks map[string]*kubeTask
	// locks serialises ensureTask, Kill and Delete per task so they never race to
	// delete and recreate each other's pods. Entries are reference counted and
	// removed when unused.
	locks map[string]*kubeTaskLock
	// never: prefixes no task scope may open (neverCIDRs, ClusterCIDRs, API
	// server, NAT64 forms of ProxyDeniedCIDRs).
	never []netip.Prefix
}

// DefaultProxyDeniedCIDRs mirrors the proxy's default-denied IPv4 prefixes that a
// NetworkPolicy ipBlock can express inside 0.0.0.0/0.
var DefaultProxyDeniedCIDRs = []string{
	"0.0.0.0/8", "10.0.0.0/8", "100.64.0.0/10", "100.100.100.200/32", "127.0.0.0/8",
	"168.63.129.16/32", "169.254.0.0/16", "172.16.0.0/12", "192.168.0.0/16",
	"224.0.0.0/4", "240.0.0.0/4",
}

// kubeProbePublicAddr is dialled from the worker to prove it has no direct egress.
// A deny probe passes only when it prints kubeProbeBlocked.
const (
	kubeProbePublicAddr = "1.1.1.1/443"
	kubeProbeBlocked    = "safeguard-probe:blocked"
)

// NewKubernetesBackend builds a backend from cfg, filling defaults from the
// in-cluster environment.
//
// Deployment requirements the runner cannot enforce through the pod API:
//   - kubelet podPidsLimit: pods have no per-pod PID limit field, so a fork bomb
//     in a worker is bounded only by the node setting.
//   - a dedicated task namespace with Pod Security Admission "restricted".
//   - ResourceQuota/LimitRange and a cap on concurrent tasks for that namespace.
//   - /tmp and the writable pycache subtrees in the worker are memory emptyDirs
//     without noexec.
//   - the shared data volume has no per-task quota: one task can fill it.
//   - commands of one task run concurrently in one worker and share Kill.
func NewKubernetesBackend(cfg KubeConfig) (*KubernetesBackend, error) {
	if cfg.APIServer == "" {
		host, port := os.Getenv("KUBERNETES_SERVICE_HOST"), os.Getenv("KUBERNETES_SERVICE_PORT")
		if host == "" || port == "" {
			return nil, errors.New("kubernetes backend: KUBERNETES_SERVICE_HOST/PORT unset and no API server configured")
		}
		cfg.APIServer = "https://" + net.JoinHostPort(host, port)
	}
	cfg.APIServer = strings.TrimRight(cfg.APIServer, "/")
	if cfg.TokenPath == "" {
		cfg.TokenPath = kubeSATokenPath
	}
	if cfg.CAPath == "" {
		cfg.CAPath = kubeSACAPath
	}
	if cfg.Namespace == "" {
		raw, err := os.ReadFile(kubeSANSPath)
		if err != nil {
			return nil, fmt.Errorf("kubernetes backend: namespace not set and %s unreadable: %w", kubeSANSPath, err)
		}
		cfg.Namespace = strings.TrimSpace(string(raw))
	}
	if cfg.WorkerImage == "" {
		cfg.WorkerImage = DefaultWorkerImage
	}
	if cfg.ProxyImage == "" {
		cfg.ProxyImage = DefaultProxyImage
	}
	if cfg.ImagePullPolicy == "" {
		cfg.ImagePullPolicy = "IfNotPresent"
	}
	if cfg.DataClaim == "" {
		return nil, errors.New("kubernetes backend: data PersistentVolumeClaim name is required")
	}
	if cfg.TasksSubPath == "" {
		cfg.TasksSubPath = "tasks"
	}
	if cfg.AuditSubPath == "" {
		cfg.AuditSubPath = "egress-audit"
	}
	// Workers mount <tasks>/<id>, proxies <audit>/<id>: the two trees must be
	// distinct and not nested, or a task ID could name the other tree.
	sub := []string{path.Clean(cfg.TasksSubPath), path.Clean(cfg.AuditSubPath)}
	for _, p := range sub {
		if path.IsAbs(p) || p == "." || p == ".." || strings.HasPrefix(p, "../") {
			return nil, fmt.Errorf("kubernetes backend: sub path %q must be a relative directory without '..' components", p)
		}
	}
	if strings.HasPrefix(sub[0]+"/", sub[1]+"/") || strings.HasPrefix(sub[1]+"/", sub[0]+"/") {
		return nil, fmt.Errorf("kubernetes backend: tasks sub path %q and audit sub path %q overlap", sub[0], sub[1])
	}
	cfg.TasksSubPath, cfg.AuditSubPath = sub[0], sub[1]
	if cfg.WorkspaceRoot == "" {
		cfg.WorkspaceRoot = DefaultWorkspaceRoot
	}
	if cfg.AuditRoot == "" {
		cfg.AuditRoot = DefaultAuditRoot
	}
	never := mustParsePrefixes(neverCIDRs)
	for _, c := range cfg.ClusterCIDRs {
		p, err := configPrefix(c)
		if err != nil {
			return nil, fmt.Errorf("kubernetes backend: cluster CIDR %q: %v", c, err)
		}
		never = append(never, p.Masked())
	}
	apiURL, err := url.Parse(cfg.APIServer)
	if err != nil {
		return nil, fmt.Errorf("kubernetes backend: API server %q: %v", cfg.APIServer, err)
	}
	for _, h := range []string{os.Getenv("KUBERNETES_SERVICE_HOST"), apiURL.Hostname()} {
		if a, err := netip.ParseAddr(h); err == nil && !slices.ContainsFunc(never, func(p netip.Prefix) bool { return p.Contains(a.Unmap()) }) {
			never = append(never, netip.PrefixFrom(a.Unmap(), a.Unmap().BitLen()))
		}
	}
	// The proxy's public rule excepts the defaults, the configured extras and the
	// IPv4 never-reachable ranges, skipping any already covered.
	var extra []netip.Prefix
	for _, c := range cfg.ProxyDeniedCIDRs {
		p, err := configPrefix(c)
		if err != nil || !p.Addr().Is4() {
			return nil, fmt.Errorf("kubernetes backend: denied CIDR %q is not an IPv4 CIDR", c)
		}
		extra = append(extra, p.Masked())
	}
	never, denied := withNAT64Never(never, extra)
	cfg.ProxyDeniedCIDRs = nil
	for _, p := range denied {
		cfg.ProxyDeniedCIDRs = append(cfg.ProxyDeniedCIDRs, p.String())
	}
	if cfg.DNSNamespace == "" {
		cfg.DNSNamespace = "kube-system"
	}
	if len(cfg.DNSPodLabels) == 0 {
		cfg.DNSPodLabels = map[string]string{"k8s-app": "kube-dns"}
	}
	if cfg.WorkerCPULimit == "" {
		cfg.WorkerCPULimit = "2"
	}
	if cfg.WorkerMemoryLimit == "" {
		cfg.WorkerMemoryLimit = "2Gi"
	}
	if cfg.PodReadyTimeout <= 0 {
		cfg.PodReadyTimeout = kubeDefaultTimeout
	}

	client, err := newKubeClient(cfg.APIServer, cfg.TokenPath, cfg.CAPath, cfg.Namespace, cfg.allowPlainHTTP)
	if err != nil {
		return nil, err
	}
	return &KubernetesBackend{
		kubeClient: client,
		cfg:        cfg,
		tasks:      map[string]*kubeTask{},
		locks:      map[string]*kubeTaskLock{},
		never:      never,
	}, nil
}

// Namespace returns the namespace task pods are created in.
func (b *KubernetesBackend) Namespace() string { return b.cfg.Namespace }

// KubeConfigFromEnv reads the Kubernetes backend settings:
//
//	SAFEGUARD_KUBE_NAMESPACE            namespace for task pods (default: the runner's own)
//	SAFEGUARD_KUBE_DATA_CLAIM           shared data PersistentVolumeClaim (required)
//	SAFEGUARD_KUBE_TASKS_SUBPATH        default "tasks"
//	SAFEGUARD_KUBE_AUDIT_SUBPATH        default "egress-audit"
//	SAFEGUARD_KUBE_IMAGE_PULL_POLICY    default IfNotPresent
//	SAFEGUARD_KUBE_RUNTIME_CLASS        optional RuntimeClass (gvisor, kata, ...)
//	SAFEGUARD_KUBE_SERVICE_ACCOUNT      service account for task pods (token never mounted)
//	SAFEGUARD_KUBE_PROXY_DENIED_CIDRS   comma list added to DefaultProxyDeniedCIDRs
//	SAFEGUARD_KUBE_CLUSTER_CIDRS        pod, service and node CIDRs no scope may open, and
//	                                the API server endpoint addresses when outside them
//	SAFEGUARD_KUBE_DNS_NAMESPACE        default kube-system
//	SAFEGUARD_KUBE_DNS_LABELS           comma list of k=v; default k8s-app=kube-dns
//	SAFEGUARD_KUBE_POD_READY_TIMEOUT    Go duration; default 2m
//	SAFEGUARD_KUBE_PIN_NODE             node name task pods must run on (ReadWriteOnce data volume)
//	SAFEGUARD_KUBE_WORKER_CPU_LIMIT     default "2"
//	SAFEGUARD_KUBE_WORKER_MEMORY_LIMIT  default "2Gi"
func KubeConfigFromEnv() (KubeConfig, error) {
	get := func(k string) string { return strings.TrimSpace(os.Getenv(k)) }
	cfg := KubeConfig{
		Namespace:        get("SAFEGUARD_KUBE_NAMESPACE"),
		DataClaim:        get("SAFEGUARD_KUBE_DATA_CLAIM"),
		TasksSubPath:     get("SAFEGUARD_KUBE_TASKS_SUBPATH"),
		AuditSubPath:     get("SAFEGUARD_KUBE_AUDIT_SUBPATH"),
		ImagePullPolicy:  get("SAFEGUARD_KUBE_IMAGE_PULL_POLICY"),
		RuntimeClassName: get("SAFEGUARD_KUBE_RUNTIME_CLASS"),
		ServiceAccount:   get("SAFEGUARD_KUBE_SERVICE_ACCOUNT"),
		DNSNamespace:     get("SAFEGUARD_KUBE_DNS_NAMESPACE"),
		PinNode:          get("SAFEGUARD_KUBE_PIN_NODE"),
		ClusterCIDRs:     ParseCSV(get("SAFEGUARD_KUBE_CLUSTER_CIDRS")),

		WorkerCPULimit:    get("SAFEGUARD_KUBE_WORKER_CPU_LIMIT"),
		WorkerMemoryLimit: get("SAFEGUARD_KUBE_WORKER_MEMORY_LIMIT"),
	}
	if v := get("SAFEGUARD_KUBE_PROXY_DENIED_CIDRS"); v != "" {
		for _, c := range ParseCSV(v) {
			p, err := netip.ParsePrefix(c)
			if err != nil || !p.Addr().Is4() {
				return KubeConfig{}, fmt.Errorf("SAFEGUARD_KUBE_PROXY_DENIED_CIDRS: %q is not an IPv4 CIDR", c)
			}
			cfg.ProxyDeniedCIDRs = append(cfg.ProxyDeniedCIDRs, p.Masked().String())
		}
	}
	if v := get("SAFEGUARD_KUBE_DNS_LABELS"); v != "" {
		cfg.DNSPodLabels = map[string]string{}
		for _, kv := range ParseCSV(v) {
			k, val, ok := strings.Cut(kv, "=")
			if !ok || k == "" {
				return KubeConfig{}, fmt.Errorf("SAFEGUARD_KUBE_DNS_LABELS: %q is not key=value", kv)
			}
			cfg.DNSPodLabels[k] = val
		}
	}
	if v := get("SAFEGUARD_KUBE_POD_READY_TIMEOUT"); v != "" {
		d, err := time.ParseDuration(v)
		if err != nil || d <= 0 {
			return KubeConfig{}, fmt.Errorf("SAFEGUARD_KUBE_POD_READY_TIMEOUT: %q is not a positive duration", v)
		}
		cfg.PodReadyTimeout = d
	}
	switch cfg.ImagePullPolicy {
	case "", "Always", "IfNotPresent", "Never":
	default:
		return KubeConfig{}, fmt.Errorf("SAFEGUARD_KUBE_IMAGE_PULL_POLICY: %q (want Always, IfNotPresent or Never)", cfg.ImagePullPolicy)
	}
	return cfg, nil
}

func sha256Hex(s string) string {
	sum := sha256.Sum256([]byte(s))
	return hex.EncodeToString(sum[:])
}

// kubeTaskHash keys a task's objects: 128 bits, short enough for names and labels.
func kubeTaskHash(taskID string) string { return sha256Hex(taskID)[:32] }

// Keep the raw task ID identical in labels, directories and annotations.
func kubeTaskID(id string) error {
	if id != strings.TrimSpace(id) {
		return fmt.Errorf("%w: task id has surrounding whitespace", ErrBadRequest)
	}
	return ValidateTaskID(id)
}

// kubePodNameRE matches task pod names: safeguard-<w|p>-<task hash>-<generation>.
var kubePodNameRE = regexp.MustCompile(`^safeguard-([wp])-([0-9a-f]{32})-[0-9a-f]{6}$`)

// kubePodName returns a new pod name for the task, never old. Each pod gets a
// fresh name, so an exec still on its way to a replaced pod fails (404) instead
// of landing in its replacement before that one is verified.
func kubePodName(prefix, hash, old string) string {
	for {
		var r [3]byte
		_, _ = rand.Read(r[:])
		if n := prefix + hash + "-" + hex.EncodeToString(r[:]); n != old {
			return n
		}
	}
}

func taskSelector(hash string) string {
	return "?labelSelector=" + url.QueryEscape(LabelManagedBy+"="+ManagedByRunner+","+LabelTaskHash+"="+hash)
}

// owned reports whether an object carries the runner's labels for this task.
func owned(m kubeObjectMeta, hash string) bool {
	return len(m.OwnerReferences) == 0 && m.Labels[LabelManagedBy] == ManagedByRunner && m.Labels[LabelTaskHash] == hash
}

func (b *KubernetesBackend) matchesNamespace(m kubeObjectMeta) bool {
	return m.Namespace == "" || m.Namespace == b.cfg.Namespace
}

// Ping verifies the API server is reachable and the runner may list pods.
func (b *KubernetesBackend) Ping(ctx context.Context) error {
	err := b.do(ctx, http.MethodGet, b.nsPath("pods")+"?limit=1&labelSelector="+url.QueryEscape(LabelManagedBy+"="+ManagedByRunner), nil, nil)
	if err != nil && !errors.Is(err, ErrDockerUnavailable) {
		return fmt.Errorf("%w: %v", ErrDockerUnavailable, err)
	}
	return err
}

// WorkerCount returns the number of tracked tasks.
func (b *KubernetesBackend) WorkerCount() int {
	b.mu.Lock()
	defer b.mu.Unlock()
	return len(b.tasks)
}

// A restart invalidates every lease. Before any mutation, collect all three
// inventories, including orphan policies and Services without a surviving pod.
func (b *KubernetesBackend) cleanupInventory(ctx context.Context, task string) (map[string]kubeReceipts, error) {
	byTask := make(map[string]kubeReceipts)
	sel := "?labelSelector=" + url.QueryEscape(LabelManagedBy+"="+ManagedByRunner)
	if task != "" {
		sel = taskSelector(kubeTaskHash(task))
	}
	for _, kind := range []string{"pods", "services", "networkpolicies"} {
		var list kubeInventory[kubeMetadataOnly]
		if err := b.do(ctx, http.MethodGet, b.nsPath(kind)+sel, nil, &list); err != nil {
			return nil, err
		}
		if !list.complete() {
			return nil, fmt.Errorf("missing %s inventory during recovery", kind)
		}
		for _, object := range list.Items {
			m := object.Metadata
			id := m.Annotations[AnnotationTaskID]
			if !b.matchesNamespace(m) || !verifiedKubeObject(m, kind, m.Labels[LabelTaskHash]) || task != "" && id != task {
				return nil, fmt.Errorf("unverified %s during recovery", kind)
			}
			if byTask[id] == nil {
				byTask[id] = make(kubeReceipts)
			}
			key := kind + "/" + m.Name
			if _, seen := byTask[id][key]; seen {
				return nil, fmt.Errorf("duplicate %s name during recovery", kind)
			}
			byTask[id][key] = kubeReceipt{UID: m.UID}
		}
	}
	return byTask, nil
}

func (b *KubernetesBackend) recoverLeased(ctx context.Context) error {
	observed, err := b.cleanupInventory(ctx, "")
	if err != nil {
		return err
	}
	saved, err := b.loadJournals()
	if err != nil {
		return err
	}
	if err := b.migrateJournals(observed, saved); err != nil {
		return err
	}
	for id, items := range saved {
		if err := b.deleteTask(ctx, id, items); err != nil {
			return err
		}
	}
	return nil
}

// Recover retires expired tasks on leased runners. Otherwise it rebuilds
// task state from pods carrying safeguard.managed_by=safeguard-runner.
// Only pods named by kubePodName, a valid task annotation whose hash matches
// their label, and services with a real ClusterIP are adopted. Adopted tasks are
// unverified: their first exec re-applies the policies and re-runs the probes.
func (b *KubernetesBackend) Recover(ctx context.Context) (int, error) {
	if b.leased {
		return 0, b.recoverLeased(ctx)
	}
	var list kubeInventory[kubeMetadataOnly]
	sel := url.QueryEscape(LabelManagedBy + "=" + ManagedByRunner)
	if err := b.do(ctx, http.MethodGet, b.nsPath("pods")+"?labelSelector="+sel, nil, &list); err != nil {
		return 0, err
	}
	if !list.complete() {
		return 0, errors.New("missing pod inventory during recovery")
	}
	if b.cfg.RestrictRunAccess {
		for _, p := range list.Items {
			meta := p.Metadata
			if meta.Labels[LabelComponent] == ComponentProxy {
				continue
			}
			if !b.matchesNamespace(meta) || !verifiedKubePod(meta) || meta.UID == "" {
				return 0, errors.New("cannot establish worker identity during isolated recovery")
			}
			if _, err := b.deletePodAndWait(ctx, meta.Name, meta.UID); err != nil {
				return 0, err
			}
		}
	}
	var svcs kubeInventory[struct {
		Metadata kubeObjectMeta `json:"metadata"`
		Spec     struct {
			ClusterIP string `json:"clusterIP"`
		} `json:"spec"`
	}]
	if err := b.do(ctx, http.MethodGet, b.nsPath("services")+"?labelSelector="+sel, nil, &svcs); err != nil {
		return 0, err
	}
	type endpoint struct{ ip, uid string }
	services := make(map[string]endpoint)
	for _, s := range svcs.Items {
		h := s.Metadata.Labels[LabelTaskHash]
		if b.matchesNamespace(s.Metadata) && verifiedKubeObject(s.Metadata, "services", h) && s.Metadata.Deletion == nil && net.ParseIP(s.Spec.ClusterIP) != nil {
			services[h] = endpoint{s.Spec.ClusterIP, s.Metadata.UID}
		}
	}
	b.mu.Lock()
	defer b.mu.Unlock()
	for _, p := range list.Items {
		if p.Metadata.Deletion != nil || !b.matchesNamespace(p.Metadata) || !verifiedKubePod(p.Metadata) || (b.cfg.RestrictRunAccess && p.Metadata.Labels[LabelComponent] == ComponentWorker) {
			continue
		}
		tid := p.Metadata.Annotations[AnnotationTaskID]
		hash := kubeTaskHash(tid)
		kt := &kubeTask{taskID: tid, hash: hash, proxyIP: services[hash].ip, serviceUID: services[hash].uid}
		if cur := b.tasks[tid]; cur != nil {
			cp := *cur
			kt = &cp
		}
		b.tasks[tid] = kt
		switch p.Metadata.Labels[LabelComponent] {
		case ComponentWorker:
			kt.workerPod, kt.workerUID = p.Metadata.Name, p.Metadata.UID
		case ComponentProxy:
			kt.proxyPod, kt.proxyUID = p.Metadata.Name, p.Metadata.UID
			kt.scopeHash = p.Metadata.Annotations[AnnotationScope]
		}
	}
	return len(b.tasks), nil
}

func verifiedKubePod(meta kubeObjectMeta) bool {
	tid := meta.Annotations[AnnotationTaskID]
	m := kubePodNameRE.FindStringSubmatch(meta.Name)
	return kubeTaskID(tid) == nil && m != nil && m[2] == kubeTaskHash(tid) && owned(meta, m[2]) && map[string]string{"w": ComponentWorker, "p": ComponentProxy}[m[1]] == meta.Labels[LabelComponent]
}

func (b *KubernetesBackend) taskLabels(kt *kubeTask, component string) map[string]string {
	return map[string]string{
		LabelManagedBy: ManagedByRunner,
		LabelTaskHash:  kt.hash,
		LabelComponent: component,
	}
}

func (b *KubernetesBackend) meta(name string, kt *kubeTask, component string, extra map[string]string) map[string]any {
	ann := map[string]string{AnnotationTaskID: kt.taskID}
	for k, v := range extra {
		ann[k] = v
	}
	m := map[string]any{"name": name, "annotations": ann}
	labels := map[string]string{LabelManagedBy: ManagedByRunner, LabelTaskHash: kt.hash}
	if component != "" {
		labels[LabelComponent] = component
	}
	m["labels"] = labels
	return m
}

func (b *KubernetesBackend) podSecurity() (map[string]any, map[string]any) {
	pod := map[string]any{
		"runAsUser":    WorkerUID,
		"runAsGroup":   WorkerGID,
		"runAsNonRoot": true,
		"seccompProfile": map[string]any{
			"type": "RuntimeDefault",
		},
	}
	ctr := map[string]any{
		"allowPrivilegeEscalation": false,
		"readOnlyRootFilesystem":   true,
		"privileged":               false,
		"capabilities":             map[string]any{"drop": []string{"ALL"}},
	}
	return pod, ctr
}

func (b *KubernetesBackend) basePodSpec() map[string]any {
	podSec, _ := b.podSecurity()
	spec := map[string]any{
		"restartPolicy":                 "Always",
		"automountServiceAccountToken":  false,
		"enableServiceLinks":            false,
		"hostNetwork":                   false,
		"hostPID":                       false,
		"hostIPC":                       false,
		"shareProcessNamespace":         false,
		"terminationGracePeriodSeconds": 5,
		"securityContext":               podSec,
	}
	if b.cfg.ServiceAccount != "" {
		spec["serviceAccountName"] = b.cfg.ServiceAccount
	}
	if b.cfg.RuntimeClassName != "" {
		spec["runtimeClassName"] = b.cfg.RuntimeClassName
	}
	if b.cfg.PinNode != "" {
		spec["affinity"] = map[string]any{"nodeAffinity": map[string]any{
			"requiredDuringSchedulingIgnoredDuringExecution": map[string]any{
				"nodeSelectorTerms": []any{map[string]any{"matchFields": []any{map[string]any{
					"key": "metadata.name", "operator": "In", "values": []string{b.cfg.PinNode},
				}}}},
			},
		}}
	}
	return spec
}

func (b *KubernetesBackend) neverList() string { return joinPrefixes(b.never) }

func (b *KubernetesBackend) proxyPodObj(name string, kt *kubeTask, scopeDomains, scopeCIDRs []string, allowPublic bool, denyEnv string) map[string]any {
	_, ctrSec := b.podSecurity()
	spec := b.basePodSpec()
	// ndots 1: scope names are looked up as given, not first as *.svc.cluster.local.
	spec["dnsConfig"] = map[string]any{"options": []any{map[string]any{"name": "ndots", "value": "1"}}}
	proxyEnv := []any{
		map[string]any{"name": "SAFEGUARD_TASK_ID", "value": kt.taskID},
		map[string]any{"name": "SAFEGUARD_SCOPE_DOMAINS", "value": strings.Join(scopeDomains, ",")},
		map[string]any{"name": "SAFEGUARD_SCOPE_CIDRS", "value": strings.Join(scopeCIDRs, ",")},
		map[string]any{"name": "SAFEGUARD_PROXY_PORT", "value": strconv.Itoa(DefaultProxyPort)},
		map[string]any{"name": "SAFEGUARD_SOCKS_PORT", "value": strconv.Itoa(DefaultSocksPort)},
		map[string]any{"name": "SAFEGUARD_EGRESS_LOG_PATH", "value": "/audit/egress.jsonl"},
		map[string]any{"name": "SAFEGUARD_NEVER_CIDRS", "value": b.neverList()},
	}
	if allowPublic {
		proxyEnv = append(proxyEnv, map[string]any{"name": "SAFEGUARD_ALLOW_PUBLIC_EGRESS", "value": "1"})
	}
	if denyEnv != "" {
		proxyEnv = append(proxyEnv, map[string]any{"name": "SAFEGUARD_DENY_RULES", "value": denyEnv})
	}
	spec["containers"] = []any{map[string]any{
		"name":            kubeProxyName,
		"image":           b.cfg.ProxyImage,
		"imagePullPolicy": b.cfg.ImagePullPolicy,
		"env":             proxyEnv,
		"ports": []any{
			map[string]any{"name": "http-proxy", "containerPort": DefaultProxyPort, "protocol": "TCP"},
			map[string]any{"name": "socks", "containerPort": DefaultSocksPort, "protocol": "TCP"},
		},
		"readinessProbe": map[string]any{
			"tcpSocket":     map[string]any{"port": DefaultProxyPort},
			"periodSeconds": 2,
		},
		"securityContext": ctrSec,
		"resources": map[string]any{
			"requests": map[string]string{"cpu": "50m", "memory": "32Mi"},
			"limits":   map[string]string{"cpu": "500m", "memory": "256Mi"},
		},
		"volumeMounts": []any{map[string]any{
			"name": "data", "mountPath": "/audit", "subPath": path.Join(b.cfg.AuditSubPath, kt.taskID),
		}},
	}}
	spec["volumes"] = []any{map[string]any{
		"name": "data", "persistentVolumeClaim": map[string]any{"claimName": b.cfg.DataClaim},
	}}
	return map[string]any{
		"apiVersion": "v1",
		"kind":       "Pod",
		"metadata":   b.meta(name, kt, ComponentProxy, map[string]string{AnnotationScope: kt.scopeHash}),
		"spec":       spec,
	}
}

// workerBaseEnv is the environment every worker command runs with, matching the
// DockerBackend worker container.
func workerBaseEnv(proxyIP string) [][2]string {
	proxyURL := "http://" + net.JoinHostPort(proxyIP, strconv.Itoa(DefaultProxyPort))
	socksURL := "socks5h://" + net.JoinHostPort(proxyIP, strconv.Itoa(DefaultSocksPort))
	return [][2]string{
		{"PATH", "/usr/local/sbin:/usr/local/bin:/usr/sbin:/usr/bin:/sbin:/bin"},
		{"HOME", "/home/exec"}, {"LANG", "C.UTF-8"}, {"TERM", "xterm"},
		{"PYTHONPYCACHEPREFIX", WorkerPycachePrefix}, {"PYTHONDONTWRITEBYTECODE", "1"}, {"PYTHONNOUSERSITE", "1"},
		{"HTTP_PROXY", proxyURL}, {"HTTPS_PROXY", proxyURL}, {"ALL_PROXY", socksURL}, {"NO_PROXY", "localhost,127.0.0.1"},
		{"http_proxy", proxyURL}, {"https_proxy", proxyURL}, {"all_proxy", socksURL}, {"no_proxy", "localhost,127.0.0.1"},
	}
}

func (b *KubernetesBackend) workerPodObj(name string, kt *kubeTask) map[string]any {
	_, ctrSec := b.podSecurity()
	env := []any{}
	for _, kv := range workerBaseEnv(kt.proxyIP) {
		env = append(env, map[string]any{"name": kv[0], "value": kv[1]})
	}
	spec := b.basePodSpec()
	// The worker never talks to cluster DNS (its NetworkPolicy only reaches the
	// proxy ClusterIP); a resolver pointing nowhere keeps lookups from leaking.
	spec["restartPolicy"] = "Never"
	spec["activeDeadlineSeconds"] = int64(containerLifetime / time.Second)
	spec["dnsPolicy"] = "None"
	spec["dnsConfig"] = map[string]any{"nameservers": []string{"127.0.0.1"}}
	workspace, source := "/workspace", path.Join(b.cfg.TasksSubPath, kt.taskID)
	if b.cfg.RestrictRunAccess {
		workspace, source = workspace+"/"+kt.run.leaf, source+"/"+kt.run.leaf
	}
	spec["containers"] = []any{map[string]any{
		"name":            kubeWorkerName,
		"image":           b.cfg.WorkerImage,
		"imagePullPolicy": b.cfg.ImagePullPolicy,
		"command":         []string{"/usr/local/bin/safeguard-exec-wrap", "--init-v2"},
		"workingDir":      "/workspace",
		"env":             env,
		"securityContext": ctrSec,
		"resources": map[string]any{
			"requests": map[string]string{"cpu": "100m", "memory": "128Mi"},
			"limits":   map[string]string{"cpu": b.cfg.WorkerCPULimit, "memory": b.cfg.WorkerMemoryLimit, "ephemeral-storage": "1Gi"},
		},
		"volumeMounts": []any{
			map[string]any{"name": "data", "mountPath": workspace, "subPath": source},
			map[string]any{"name": "tmp", "mountPath": "/tmp"},
			map[string]any{"name": "home", "mountPath": "/home/exec"},
			// Only the pycache subtrees for writable source directories are
			// writable, as in DockerBackend; the prebuilt stdlib entries stay on
			// the read-only rootfs.
			map[string]any{"name": "pycache-workspace", "mountPath": WorkerPycachePrefix + "/workspace"},
			map[string]any{"name": "pycache-tmp", "mountPath": WorkerPycachePrefix + "/tmp"},
			map[string]any{"name": "pycache-home", "mountPath": WorkerPycachePrefix + "/home/exec"},
		},
	}}
	spec["volumes"] = []any{
		map[string]any{"name": "data", "persistentVolumeClaim": map[string]any{"claimName": b.cfg.DataClaim}},
		map[string]any{"name": "tmp", "emptyDir": map[string]any{"medium": "Memory", "sizeLimit": "512Mi"}},
		map[string]any{"name": "home", "emptyDir": map[string]any{"medium": "Memory", "sizeLimit": "128Mi"}},
		map[string]any{"name": "pycache-workspace", "emptyDir": map[string]any{"medium": "Memory", "sizeLimit": "64Mi"}},
		map[string]any{"name": "pycache-tmp", "emptyDir": map[string]any{"medium": "Memory", "sizeLimit": "64Mi"}},
		map[string]any{"name": "pycache-home", "emptyDir": map[string]any{"medium": "Memory", "sizeLimit": "64Mi"}},
	}
	return map[string]any{
		"apiVersion": "v1",
		"kind":       "Pod",
		"metadata":   b.meta(name, kt, ComponentWorker, nil),
		"spec":       spec,
	}
}

// Check the admitted Pod, including changes a mutating admission controller
// may have made. The wrapper can see the mount point but cannot identify the
// backing PVC or subPath. A nil task denotes a proxy readiness check.
func (b *KubernetesBackend) workerMountMatches(kt *kubeTask, pod *kubePod) bool {
	if !b.cfg.RestrictRunAccess || kt == nil {
		return true
	}
	s := pod.Spec
	if !validRunLeaf(kt.run.leaf) || len(s.Containers) != 1 || s.Containers[0].Name != kubeWorkerName ||
		len(s.InitContainers) != 0 || len(s.EphemeralContainers) != 0 {
		return false
	}
	claim := false
	for _, v := range s.Volumes {
		if v.Name == "data" || v.Claim != nil {
			if claim || v.Name != "data" || v.EmptyDir != nil || v.Claim == nil || v.Claim.Name != b.cfg.DataClaim {
				return false
			}
			claim = true
		} else if v.EmptyDir == nil || v.EmptyDir.Medium != "Memory" {
			return false
		}
	}
	mounted := false
	for _, m := range s.Containers[0].VolumeMounts {
		if m.Path != path.Clean(m.Path) || !path.IsAbs(m.Path) || m.Path == "/" {
			return false
		}
		if m.Name == "data" || m.Path == "/workspace" || strings.HasPrefix(m.Path, "/workspace/") {
			if mounted || m.Name != "data" || m.Path != "/workspace/"+kt.run.leaf || m.Expr != "" ||
				m.SubPath != path.Join(b.cfg.TasksSubPath, kt.taskID, kt.run.leaf) {
				return false
			}
			mounted = true
		}
	}
	return claim && mounted
}

func (b *KubernetesBackend) recheckRun(ctx context.Context, kt *kubeTask) error {
	if !b.cfg.RestrictRunAccess {
		return nil
	}
	run, err := kt.run.bind(ctx, b.cfg.WorkspaceRoot, kt.taskID, kt.run.leaf)
	if err != nil {
		return err
	}
	if !run.matches(kt.run) {
		return errUntrustedRun
	}
	return nil
}

func (b *KubernetesBackend) proxyServiceObj(name string, kt *kubeTask) map[string]any {
	return map[string]any{
		"apiVersion": "v1",
		"kind":       "Service",
		"metadata":   b.meta(name, kt, ComponentProxy, nil),
		"spec": map[string]any{
			"type":     "ClusterIP",
			"selector": b.taskLabels(kt, ComponentProxy),
			"ports": []any{
				map[string]any{"name": "http-proxy", "port": DefaultProxyPort, "targetPort": DefaultProxyPort, "protocol": "TCP"},
				map[string]any{"name": "socks", "port": DefaultSocksPort, "targetPort": DefaultSocksPort, "protocol": "TCP"},
			},
		},
	}
}

// An endpoint is part of a worker's execution environment. The same DNS
// name or even the same IP can be assigned to a different Service later.
type kubeProxyService struct {
	Metadata kubeObjectMeta `json:"metadata"`
	Spec     struct {
		ClusterIP   string            `json:"clusterIP"`
		Type        string            `json:"type"`
		Selector    map[string]string `json:"selector"`
		ExternalIPs []string          `json:"externalIPs"`
		Ports       []struct {
			Port     int    `json:"port"`
			Target   int    `json:"targetPort"`
			Protocol string `json:"protocol"`
		} `json:"ports"`
	} `json:"spec"`
}

func (b *KubernetesBackend) checkProxyService(ctx context.Context, kt *kubeTask) error {
	name := "safeguard-p-" + kt.hash
	var svc kubeProxyService
	if err := b.do(ctx, http.MethodGet, b.nsPath("services")+"/"+url.PathEscape(name), nil, &svc); err != nil {
		return fmt.Errorf("proxy service: %w", err)
	}
	return b.verifyProxyService(kt, svc)
}

func (b *KubernetesBackend) verifyProxyService(kt *kubeTask, svc kubeProxyService) error {
	name := "safeguard-p-" + kt.hash
	m, s := svc.Metadata, svc.Spec
	if !b.matchesNamespace(m) || !verifiedKubeObject(m, "services", kt.hash) || m.Deletion != nil ||
		m.Annotations[AnnotationTaskID] != kt.taskID || kt.serviceUID != "" && kt.serviceUID != m.UID {
		return fmt.Errorf("existing service %s has untrusted labels or identity (refusing to route worker through it)", name)
	}
	// Retain a valid creation receipt even if the route is unusable.
	kt.serviceUID = m.UID
	kt.servicePending, kt.serviceVersion = false, ""
	if s.Type != "ClusterIP" || len(s.ExternalIPs) != 0 || !maps.Equal(s.Selector, b.taskLabels(kt, ComponentProxy)) {
		return fmt.Errorf("proxy service %s has an unexpected type or selector", name)
	}
	if ip := net.ParseIP(s.ClusterIP); ip == nil || ip.IsUnspecified() || ip.IsMulticast() ||
		kt.proxyIP != "" && s.ClusterIP != kt.proxyIP {
		return fmt.Errorf("proxy service %s has no stable ClusterIP", name)
	}
	ports := map[int]bool{DefaultProxyPort: true, DefaultSocksPort: true}
	for _, port := range s.Ports {
		if !ports[port.Port] || port.Protocol != "TCP" || port.Target != port.Port {
			return errors.New("unexpected proxy service port")
		}
		delete(ports, port.Port)
	}
	if len(ports) != 0 {
		return errors.New("missing proxy service port")
	}
	kt.proxyIP = s.ClusterIP
	return nil
}

func proxyPorts() []any {
	return []any{
		map[string]any{"protocol": "TCP", "port": DefaultProxyPort},
		map[string]any{"protocol": "TCP", "port": DefaultSocksPort},
	}
}

// Isolation does not depend on any NetworkPolicy outside this file. Each task pod
// is selected by its own per-task policy covering both Ingress and Egress, so
// everything not listed is denied for it. The runner creates both policies
// before any pod, removes them only once the pods are gone (Delete,
// cleanupTask), re-applies them for adopted tasks, and waitNetworkReady proves
// the worker's egress deny is in effect before the first command runs. A
// namespace default-deny (the Helm chart ships one) is extra defence in depth.
//
// workerPolicyObj lets the task's worker reach only its own proxy.
func (b *KubernetesBackend) workerPolicyObj(name string, kt *kubeTask) map[string]any {
	return map[string]any{
		"apiVersion": "networking.k8s.io/v1",
		"kind":       "NetworkPolicy",
		"metadata":   b.meta(name, kt, ComponentWorker, nil),
		"spec": map[string]any{
			"podSelector": map[string]any{"matchLabels": b.taskLabels(kt, ComponentWorker)},
			"policyTypes": []string{"Ingress", "Egress"},
			"ingress":     []any{},
			"egress": []any{map[string]any{
				"to":    []any{map[string]any{"podSelector": map[string]any{"matchLabels": b.taskLabels(kt, ComponentProxy)}}},
				"ports": proxyPorts(),
			}},
		},
	}
}

// proxyPolicyObj admits only the task's worker and lets the proxy reach cluster DNS,
// public addresses, and the task's scope CIDRs.
func (b *KubernetesBackend) proxyPolicyObj(name string, kt *kubeTask, scopeCIDRs []string) map[string]any {
	egress := []any{
		map[string]any{
			"to": []any{map[string]any{
				"namespaceSelector": map[string]any{"matchLabels": map[string]string{"kubernetes.io/metadata.name": b.cfg.DNSNamespace}},
				"podSelector":       map[string]any{"matchLabels": b.cfg.DNSPodLabels},
			}},
			"ports": []any{
				map[string]any{"protocol": "UDP", "port": 53},
				map[string]any{"protocol": "TCP", "port": 53},
			},
		},
		map[string]any{"to": []any{map[string]any{"ipBlock": map[string]any{"cidr": "0.0.0.0/0", "except": b.cfg.ProxyDeniedCIDRs}}}},
	}
	// NetworkPolicy rules add up, so each scope block carries the never-reachable
	// prefixes inside it as except, and a block inside one of them is dropped.
	var scopeBlocks []any
scope:
	for _, sp := range scopePrefixes(scopeCIDRs) {
		blk := map[string]any{"cidr": sp.String()}
		var except []string
		for _, n := range b.never {
			if n.Bits() <= sp.Bits() && n.Contains(sp.Addr()) {
				continue scope
			}
			// The API server rejects an IPv4-mapped except (::ffff:0:0/96) under
			// an IPv6 block ("must be a strict subset of cidr"). Mapped
			// addresses leave the pod as IPv4, where the IPv4 rules apply, and
			// the proxy unmaps them before its checks.
			if sp.Bits() < n.Bits() && sp.Contains(n.Addr()) && !n.Addr().Is4In6() {
				except = append(except, n.String())
			}
		}
		if len(except) > 0 {
			blk["except"] = except
		}
		scopeBlocks = append(scopeBlocks, map[string]any{"ipBlock": blk})
	}
	if len(scopeBlocks) > 0 {
		egress = append(egress, map[string]any{"to": scopeBlocks})
	}
	return map[string]any{
		"apiVersion": "networking.k8s.io/v1",
		"kind":       "NetworkPolicy",
		"metadata":   b.meta(name, kt, ComponentProxy, nil),
		"spec": map[string]any{
			"podSelector": map[string]any{"matchLabels": b.taskLabels(kt, ComponentProxy)},
			"policyTypes": []string{"Ingress", "Egress"},
			"ingress": []any{map[string]any{
				"from":  []any{map[string]any{"podSelector": map[string]any{"matchLabels": b.taskLabels(kt, ComponentWorker)}}},
				"ports": proxyPorts(),
			}},
			"egress": egress,
		},
	}
}

// configPrefix parses a configured CIDR. A /0 would make an except equal to its
// block, which the API server rejects; an IPv4-mapped prefix would never match.
func configPrefix(c string) (netip.Prefix, error) {
	p, err := netip.ParsePrefix(strings.TrimSpace(c))
	if err != nil {
		return p, err
	}
	if p.Bits() == 0 || p.Addr().Is4In6() {
		return p, fmt.Errorf("must not be /0 or IPv4-mapped")
	}
	return p.Masked(), nil
}

// scopePrefixes parses scope CIDRs and IPs; ValidateExecRequest
// (sandbox/validate.go) checks and canonicalizes entries.
// An IPv4-mapped prefix is read as the IPv4 range it maps, so the private-range
// filter and the never-reachable excepts apply to it.
func scopePrefixes(cidrs []string) []netip.Prefix {
	var out []netip.Prefix
	for _, c := range cidrs {
		if p, err := netip.ParsePrefix(c); err == nil {
			if p.Addr().Is4In6() && p.Bits() >= 96 {
				p = netip.PrefixFrom(p.Addr().Unmap(), p.Bits()-96)
			}
			out = append(out, p.Masked())
		} else if a, err := netip.ParseAddr(c); err == nil {
			out = append(out, netip.PrefixFrom(a.Unmap(), a.Unmap().BitLen()))
		}
	}
	return out
}

// scopeForCluster drops, when ClusterCIDRs is not configured, scope CIDRs that
// overlap private, loopback or link-local ranges: they could cover the cluster's
// own pods, services or nodes. Like the invalid entries ValidateExecRequest
// (sandbox/validate.go) drops, they are dropped rather than failing every
// command: the narrower scope fails closed.
func (b *KubernetesBackend) scopeForCluster(cidrs []string) []string {
	if len(b.cfg.ClusterCIDRs) > 0 {
		return cidrs
	}
	out := cidrs[:0:0]
	for _, c := range cidrs {
		if ps := scopePrefixes([]string{c}); len(ps) == 1 && !slices.ContainsFunc(defaultDeniedPrefixes, ps[0].Overlaps) {
			out = append(out, c)
		}
	}
	if n := len(cidrs) - len(out); n > 0 {
		log.Printf("[runner] dropped %d scope CIDRs overlapping private ranges (set SAFEGUARD_KUBE_CLUSTER_CIDRS to allow them)", n)
	}
	return out
}

// applyPolicy creates a NetworkPolicy or replaces an existing one carrying the
// runner's labels for the same task (with its resourceVersion, as the API server
// requires). A policy someone else created under that name is never overwritten.
func (b *KubernetesBackend) applyPolicy(ctx context.Context, obj map[string]any) error {
	meta := obj["metadata"].(map[string]any)
	name, hash := meta["name"].(string), meta["labels"].(map[string]string)[LabelTaskHash]
	err := b.create(ctx, "networkpolicies", obj, nil)
	if !isKubeStatus(err, http.StatusConflict) {
		return err
	}
	p := b.nsPath("networkpolicies") + "/" + url.PathEscape(name)
	var cur struct {
		Metadata kubeObjectMeta `json:"metadata"`
	}
	if err := b.do(ctx, http.MethodGet, p, nil, &cur); err != nil {
		return err
	}
	if !b.matchesNamespace(cur.Metadata) || !verifiedKubeObject(cur.Metadata, "networkpolicies", hash) || cur.Metadata.Name != name ||
		cur.Metadata.ResourceVersion == "" || cur.Metadata.Deletion != nil {
		return fmt.Errorf("existing network policy %s is not managed by the runner for this task (refusing to replace it)", name)
	}
	meta["resourceVersion"] = cur.Metadata.ResourceVersion
	return b.do(ctx, http.MethodPut, p, obj, nil)
}

// waitPodReady polls until every container of the pod is ready. It fails fast on
// image pull and container creation errors, crash loops and exited containers.
func (b *KubernetesBackend) waitPodReady(ctx context.Context, name, uid string) error {
	return b.waitAssignedPod(ctx, name, uid, nil)
}

func (b *KubernetesBackend) waitAssignedPod(ctx context.Context, name, uid string, worker *kubeTask) error {
	ctx, cancel := context.WithTimeout(ctx, b.cfg.PodReadyTimeout)
	defer cancel()
	for {
		p, err := b.getPod(ctx, name)
		if err != nil && !isKubeStatus(err, http.StatusNotFound) {
			return err
		}
		if p != nil {
			if uid == "" || p.Metadata.UID != uid || p.Metadata.Name != name || p.Metadata.Deletion != nil ||
				!b.matchesNamespace(p.Metadata) || !verifiedKubePod(p.Metadata) || !b.workerMountMatches(worker, p) {
				return errors.New("task pod identity changed before readiness")
			}
			if p.Status.Phase == "Failed" || p.Status.Phase == "Succeeded" {
				return fmt.Errorf("pod %s ended in phase %s", name, p.Status.Phase)
			}
			ready := p.Status.Phase == "Running" && len(p.Status.ContainerStatuses) > 0
			for _, cs := range p.Status.ContainerStatuses {
				if w := cs.State.Waiting; w != nil {
					switch w.Reason {
					case "ErrImagePull", "ImagePullBackOff", "InvalidImageName", "CreateContainerConfigError", "CreateContainerError", "CrashLoopBackOff":
						log.Printf("[runner] pod %s: %s", name, w.Reason)
						return fmt.Errorf("pod %s: %s", name, w.Reason)
					}
				}
				if t := cs.State.Terminated; t != nil {
					return fmt.Errorf("pod %s: container exited (%.64s)", name, t.Reason)
				}
				if !cs.Ready {
					ready = false
				}
			}
			if ready {
				return nil
			}
		}
		select {
		case <-ctx.Done():
			return fmt.Errorf("pod %s not ready after %s: %w", name, b.cfg.PodReadyTimeout, ctx.Err())
		case <-time.After(500 * time.Millisecond):
		}
	}
}

// podAlive reports whether the pod is running and ready and, when uid is set, is
// still the exact pod the runner created. Any other API error (a cancelled
// request too) is returned: it says nothing about the pod.
func (b *KubernetesBackend) podAlive(ctx context.Context, name, uid string, worker *kubeTask) (bool, error) {
	if name == "" {
		return false, nil
	}
	if uid == "" {
		return false, errors.New("worker identity not verified")
	}
	p, err := b.getPod(ctx, name)
	if err != nil {
		if isKubeStatus(err, http.StatusNotFound) {
			err = nil
		}
		return false, err
	}
	if p.Metadata.UID != uid || p.Metadata.Name != name || !b.matchesNamespace(p.Metadata) ||
		!verifiedKubePod(p.Metadata) || !b.workerMountMatches(worker, p) {
		return false, errors.New("task pod identity changed during use")
	}
	if p.Metadata.Deletion != nil || p.Status.Phase != "Running" || len(p.Status.ContainerStatuses) == 0 {
		return false, nil
	}
	for _, cs := range p.Status.ContainerStatuses {
		if !cs.Ready {
			return false, nil
		}
	}
	return true, nil
}

// deletePodAndWait removes a pod immediately and waits until it is gone, so its
// processes are stopped and a pod with the same name can be created again. With
// uid set, a different pod reusing the name is left alone.
func (b *KubernetesBackend) deletePodAndWait(ctx context.Context, name, uid string) (bool, error) {
	found, err := b.deleteObj(ctx, "pods", name, uid)
	if err != nil || !found {
		return found, err
	}
	wctx, cancel := context.WithTimeout(ctx, 60*time.Second)
	defer cancel()
	for {
		p, err := b.getPod(wctx, name)
		if isKubeStatus(err, http.StatusNotFound) {
			return true, nil
		}
		if err == nil && p.Metadata.UID != uid {
			return true, errors.New("pod identity changed during deletion")
		}
		select {
		case <-wctx.Done():
			return true, fmt.Errorf("pod %s still present after delete: %w", name, wctx.Err())
		case <-time.After(300 * time.Millisecond):
		}
	}
}

// A pin spans the execution queue as well as the lifecycle lock. Deleting a
// task advances the generation before a previously queued request can enter.
type kubeTaskPin struct {
	b          *KubernetesBackend
	id         string
	lock       *kubeTaskLock
	generation int
}

func (b *KubernetesBackend) pinLifecycle(id string) kubeTaskPin {
	b.mu.Lock()
	defer b.mu.Unlock()
	l := b.locks[id]
	if l == nil {
		l = &kubeTaskLock{}
		b.locks[id] = l
	}
	l.refs++
	return kubeTaskPin{b: b, id: id, lock: l, generation: l.deletes}
}

func (p kubeTaskPin) release() {
	p.b.mu.Lock()
	if p.lock.refs--; p.lock.refs == 0 {
		delete(p.b.locks, p.id)
	}
	p.b.mu.Unlock()
}

func (p kubeTaskPin) enter() bool {
	p.lock.Lock()
	p.b.mu.Lock()
	defer p.b.mu.Unlock()
	return p.lock.deletes != p.generation
}

func (b *KubernetesBackend) lockTask(taskID string) (func(), bool) {
	pin := b.pinLifecycle(taskID)
	deleted := pin.enter()
	return func() {
		pin.lock.Unlock()
		pin.release()
	}, deleted
}

// Invalidate at the end of a stop, while still holding its task lock. Calls
// can pin the old generation both before and during an API round trip.
func (b *KubernetesBackend) advanceGeneration(taskID string) {
	b.mu.Lock()
	b.locks[taskID].deletes++
	b.mu.Unlock()
}

func (b *KubernetesBackend) getTask(taskID string) *kubeTask {
	b.mu.Lock()
	defer b.mu.Unlock()
	return b.tasks[taskID]
}

func (b *KubernetesBackend) setTask(taskID string, kt *kubeTask) {
	b.mu.Lock()
	defer b.mu.Unlock()
	if kt == nil {
		delete(b.tasks, taskID)
	} else {
		b.tasks[taskID] = kt
	}
}

// cleanupTask deletes every object labelled for the task: pods first, waiting
// until they are gone, then the service and, last, the network policies. When a
// pod cannot be removed the policies stay so it never runs without isolation.
// found reports whether anything existed. Must be called with the task lock.
func (b *KubernetesBackend) cleanupTask(ctx context.Context, kt *kubeTask) (found bool, err error) {
	hash := kt.hash
	for _, kind := range []string{"pods", "services", "networkpolicies"} {
		var list kubeInventory[kubeMetadataOnly]
		if err := b.do(ctx, http.MethodGet, b.nsPath(kind)+taskSelector(hash), nil, &list); err != nil {
			return found, err
		}
		if !list.complete() {
			return found, fmt.Errorf("missing %s inventory", kind)
		}
		var errs []error
		for _, it := range list.Items {
			m := it.Metadata
			if !b.matchesNamespace(m) || !verifiedKubeObject(m, kind, hash) || m.Annotations[AnnotationTaskID] != kt.taskID ||
				(b.leased && !kt.records.matches(kind, m)) ||
				(kind == "services" && kt.serviceUID != "" && m.UID != kt.serviceUID) ||
				(kind == "services" && kt.servicePending && (kt.serviceVersion == "" || m.ResourceVersion != kt.serviceVersion)) ||
				(kind == "pods" && ((m.Name == kt.workerPod && m.UID != kt.workerUID) || (m.Name == kt.proxyPod && m.UID != kt.proxyUID))) {
				errs = append(errs, fmt.Errorf("unverified task %s identity", kind))
				continue
			}
			var ok bool
			var err error
			if kind == "pods" {
				ok, err = b.deletePodAndWait(ctx, it.Metadata.Name, it.Metadata.UID)
			} else {
				ok, err = b.deleteObj(ctx, kind, it.Metadata.Name, it.Metadata.UID)
			}
			found = found || ok
			errs = append(errs, err)
		}
		if err := errors.Join(errs...); err != nil {
			return found, fmt.Errorf("delete task %s: %w", kind, err)
		}
		// Deletion may be asynchronous, and losing a label also removes
		// an object from the selector. A captured name needs a real 404.
		captured := make(map[string]bool)
		for key := range kt.records {
			if objectKind, name, _ := strings.Cut(key, "/"); objectKind == kind {
				captured[name] = true
			}
		}
		if kind == "services" && (kt.serviceUID != "" || kt.servicePending) {
			captured["safeguard-p-"+hash] = true
		}
		if b.leased && kind == "pods" {
			if err := b.checkTaskEmpty(ctx, kind, hash); err != nil {
				return found, err
			}
			captured[kt.workerPod], captured[kt.proxyPod] = true, true
		}
		for name := range captured {
			if name == "" {
				continue
			}
			err := b.do(ctx, http.MethodGet, b.nsPath(kind)+"/"+url.PathEscape(name), nil, nil)
			if err != nil && !isKubeStatus(err, http.StatusNotFound) {
				return found, fmt.Errorf("confirm %s deletion: %w", kind, err)
			}
			if err == nil {
				return found, fmt.Errorf("captured task %s still present", kind)
			}
		}
	}
	if b.leased && len(kt.records) != 0 {
		if err := b.confirmStopped(ctx, kt.taskID); err != nil {
			return found, err
		}
		return found, b.forgetJournal(kt.taskID)
	}
	return found, nil
}

func (b *KubernetesBackend) ensureAssignedTask(ctx context.Context, pin kubeTaskPin, scopeDomains, scopeCIDRs []string, allowPublic bool, denyRules []EgressDenyRule, leaf string) (*kubeTask, error) {
	taskID := pin.id
	deleted := pin.enter()
	defer pin.lock.Unlock()
	if err := ctx.Err(); err != nil {
		return nil, err
	}
	if deleted {
		return nil, fmt.Errorf("%w: task %s was deleted", ErrNotFound, taskID)
	}

	kt := &kubeTask{taskID: taskID, hash: kubeTaskHash(taskID)}
	if cur := b.getTask(taskID); cur != nil {
		if cur.recovery || cur.servicePending || cur.records.pending() {
			return nil, errors.New("task cleanup not confirmed")
		}
		cp := *cur
		kt = &cp
	} else if b.leased {
		if m, err := b.readMigration(); err != nil {
			return nil, err
		} else if m != nil && len(m.Pending) != 0 {
			return nil, errors.New("incomplete Kubernetes migration")
		}
		if records, err := b.readJournal(taskID); err != nil {
			return nil, err
		} else if records != nil {
			return nil, errors.New("task requires recovery before execution")
		}
	}
	fp, err := egressPolicyFingerprint(scopeDomains, scopeCIDRs, allowPublic, denyRules)
	if err != nil {
		return nil, err
	}
	denyEnv, err := marshalDenyRulesEnv(denyRules)
	if err != nil {
		return nil, err
	}
	sh := sha256Hex(fp)
	proxyOK, err := b.podAlive(ctx, kt.proxyPod, kt.proxyUID, nil)
	workerOK := false
	if err == nil {
		workerOK, err = b.podAlive(ctx, kt.workerPod, kt.workerUID, kt)
	}
	if err != nil {
		return nil, err // the pods may be fine: fail this exec only
	}
	if kt.proxyIP != "" || kt.serviceUID != "" {
		if err := b.checkProxyService(ctx, kt); err != nil {
			if !isKubeStatus(err, http.StatusNotFound) {
				return nil, err
			}
			// A partial cleanup can remove the Service while leaving
			// policies or pods. Never reuse a worker with its old route.
			kt.proxyIP, kt.serviceUID = "", ""
		}
	}
	// Run new isolation probes in a fresh worker after a proxy loss.
	workerOK = workerOK && !kt.workerRetiring && proxyOK && kt.proxyIP != ""
	if b.cfg.RestrictRunAccess {
		prev := kt.run
		if !kt.verified || kt.scopeHash != sh || !workerOK {
			prev = runChecks{}
		}
		assignment, err := prev.bind(ctx, b.cfg.WorkspaceRoot, taskID, leaf)
		if err != nil {
			return nil, err
		}
		workerOK = workerOK && prev.matches(assignment)
		kt.run = assignment
	}
	if kt.verified && kt.scopeHash == sh && kt.proxyIP != "" && proxyOK && workerOK {
		return kt, nil
	}
	kt.verified = false
	kt.records = maps.Clone(kt.records)
	// A scope change replaces both pods, so the probes run in a worker no command
	// has touched (a hostile process in a used worker could fake them).
	keep := kt.scopeHash == sh
	if err := b.setupTask(ctx, kt, sh, keep && proxyOK, keep && workerOK, scopeDomains, scopeCIDRs, allowPublic, denyEnv); err != nil {
		// Leave nothing half-built behind, even when ctx was cancelled.
		cctx, cancel := context.WithTimeout(context.WithoutCancel(ctx), 2*time.Minute)
		defer cancel()
		if _, cerr := b.cleanupTask(cctx, kt); cerr != nil {
			log.Printf("[runner] cleanup after failed setup of task %s: %v", taskID, cerr)
			err = errors.Join(err, cerr)
			b.rejectWorker(kt)
		} else {
			b.setTask(taskID, nil)
		}
		return nil, err
	}
	kt.verified, kt.workerRetiring = true, false
	b.setTask(taskID, kt)
	return kt, nil
}

func (b *KubernetesBackend) retireReplacedPods(ctx context.Context, kt *kubeTask, keepProxy, keepWorker bool) error {
	var pods kubeInventory[kubeMetadataOnly]
	if err := b.do(ctx, http.MethodGet, b.nsPath("pods")+taskSelector(kt.hash), nil, &pods); err != nil {
		return err
	}
	if !pods.complete() {
		return errors.New("missing worker inventory")
	}
	seen := make(map[string]bool, len(pods.Items))
	for _, p := range pods.Items {
		m := p.Metadata
		if !b.matchesNamespace(m) || !verifiedKubeObject(m, "pods", kt.hash) || (b.leased && !kt.records.matches("pods", m)) || m.Annotations[AnnotationTaskID] != kt.taskID || seen[m.Name] ||
			(m.Name == kt.proxyPod && m.UID != kt.proxyUID) || (m.Name == kt.workerPod && m.UID != kt.workerUID) {
			return errors.New("unverified pod identity")
		}
		seen[m.Name] = true
	}
	// A missing label is not proof of deletion. Check captured names even
	// if the API server omitted them from the selector response.
	for _, captured := range []struct {
		name string
		keep bool
	}{{kt.proxyPod, keepProxy}, {kt.workerPod, keepWorker}} {
		if captured.name == "" || seen[captured.name] {
			continue
		}
		if captured.keep {
			return errors.New("retained task pod missing from inventory")
		}
		if _, err := b.getPod(ctx, captured.name); !isKubeStatus(err, http.StatusNotFound) {
			return errors.New("cannot confirm captured task pod absent before policy change")
		}
	}
	for _, p := range pods.Items {
		m := p.Metadata
		if (keepProxy && m.Name == kt.proxyPod) || (keepWorker && m.Name == kt.workerPod) {
			continue
		}
		if _, err := b.deletePodAndWait(ctx, m.Name, m.UID); err != nil {
			return err
		}
	}
	// A prior Kill may have cleared the live worker pointer. Keep its saved
	// identity until a named check confirms the pod is really gone.
	for key := range kt.records {
		n, pod := strings.CutPrefix(key, "pods/")
		if !pod || keepProxy && n == kt.proxyPod || keepWorker && n == kt.workerPod {
			continue
		}
		if !seen[n] && n != kt.proxyPod && n != kt.workerPod {
			if _, err := b.getPod(ctx, n); !isKubeStatus(err, http.StatusNotFound) {
				return errors.New("recorded task pod still present before policy change")
			}
		}
		delete(kt.records, key)
	}
	return nil
}

func (b *KubernetesBackend) setupTask(ctx context.Context, kt *kubeTask, sh string, keepProxy, keepWorker bool, scopeDomains, scopeCIDRs []string, allowPublic bool, denyEnv string) error {
	if err := prepareTaskDirectories(b.cfg.WorkspaceRoot, b.cfg.AuditRoot, kt.taskID); err != nil {
		return err
	}
	name := func(prefix string) string { return prefix + kt.hash }

	// Old processes must never inherit a widened policy. Retire every
	// superseded generation before changing a policy or a Service selector.
	if err := b.retireReplacedPods(ctx, kt, keepProxy, keepWorker); err != nil {
		return err
	}
	// Create replacements only after both policies are in place.
	if err := b.applyTaskPolicy(ctx, kt, b.workerPolicyObj(name("safeguard-w-"), kt)); err != nil {
		return fmt.Errorf("worker network policy: %w", err)
	}
	if err := b.applyTaskPolicy(ctx, kt, b.proxyPolicyObj(name("safeguard-p-"), kt, scopeCIDRs)); err != nil {
		return fmt.Errorf("proxy network policy: %w", err)
	}

	if kt.proxyIP == "" {
		svcName := name("safeguard-p-")
		var svc kubeProxyService
		err := b.createManaged(ctx, kt, "services", b.proxyServiceObj(svcName, kt), &svc, &svc.Metadata)
		// A conflict proves this POST created nothing. On a lost response,
		// Delete must retry the absence check without claiming a namesake.
		kt.servicePending = !isKubeStatus(err, http.StatusConflict)
		if err == nil {
			// Pin the POST receipt before any GET can see a replacement.
			m := svc.Metadata
			if m.UID == "" && m.Name == svcName && m.Deletion == nil &&
				m.Annotations[AnnotationTaskID] == kt.taskID && maps.Equal(m.Labels, b.taskLabels(kt, ComponentProxy)) {
				kt.serviceVersion = m.ResourceVersion
			}
			if err := b.verifyProxyService(kt, svc); err != nil {
				return fmt.Errorf("proxy service creation: %w", err)
			}
		} else if kt.servicePending {
			return fmt.Errorf("proxy service: %w", err)
		}
		if err := b.checkProxyService(ctx, kt); err != nil {
			return err
		}
	}

	var created kubePod
	if !keepProxy {
		kt.scopeHash = sh
		n := kubePodName("safeguard-p-", kt.hash, kt.proxyPod)
		if err := b.createManaged(ctx, kt, "pods", b.proxyPodObj(n, kt, scopeDomains, scopeCIDRs, allowPublic, denyEnv), &created, &created.Metadata); err != nil {
			return fmt.Errorf("create proxy pod: %w", err)
		}
		if created.Metadata.UID == "" || created.Metadata.Name != n || !b.matchesNamespace(created.Metadata) || !verifiedKubePod(created.Metadata) {
			return errors.New("missing proxy creation receipt")
		}
		kt.proxyPod, kt.proxyUID = n, created.Metadata.UID
	}
	if !keepWorker {
		if err := b.recheckRun(ctx, kt); err != nil {
			return err
		}
		n := kubePodName("safeguard-w-", kt.hash, kt.workerPod)
		created = kubePod{}
		if err := b.createManaged(ctx, kt, "pods", b.workerPodObj(n, kt), &created, &created.Metadata); err != nil {
			return fmt.Errorf("create worker pod: %w", err)
		}
		if created.Metadata.UID == "" || created.Metadata.Name != n || !b.matchesNamespace(created.Metadata) ||
			!verifiedKubePod(created.Metadata) || !b.workerMountMatches(kt, &created) {
			return errors.New("missing worker creation receipt")
		}
		kt.workerPod, kt.workerUID = n, created.Metadata.UID
	}
	if err := b.waitPodReady(ctx, kt.proxyPod, kt.proxyUID); err != nil {
		return err
	}
	if err := b.waitAssignedPod(ctx, kt.workerPod, kt.workerUID, kt); err != nil {
		return err
	}
	if err := b.waitNetworkReady(ctx, kt); err != nil {
		return err
	}
	// Readiness and isolation probes can take minutes. Check the worker's
	// route again before its first user command, just as we do on reuse.
	if err := b.checkProxyService(ctx, kt); err != nil {
		return err
	}
	if b.cfg.RestrictRunAccess || b.leased {
		if ok, err := b.podAlive(ctx, kt.proxyPod, kt.proxyUID, nil); err != nil || !ok {
			return errors.Join(errors.New("proxy changed during readiness probes"), err)
		}
		if ok, err := b.podAlive(ctx, kt.workerPod, kt.workerUID, kt); err != nil || !ok {
			return errors.Join(errors.New("worker changed during readiness probes"), err)
		}
		return b.recheckRun(ctx, kt)
	}
	return nil
}

// The proxy uses ndots:1. Musl treats names with dots as absolute and
// won't append the Kubernetes search suffix. Use the proxy Pod's own
// namespace search entry, including for clusters with a custom domain.
// Never fall back to the node's search domains or an external DNS name.
const kubeProxyDNSCheck = `while read -r -a fields; do
  [[ ${fields[0]-} == search ]] || continue
  for suffix in "${fields[@]:1}"; do
    [[ $suffix == \#* || $suffix == \;* ]] && break
    [[ $suffix == "$1".svc.* ]] || continue
    domain=${suffix#*.svc.}
    domain=${domain%.}
    [[ $domain =~ ^[a-zA-Z0-9-]+(\.[a-zA-Z0-9-]+)*$ ]] || exit 1
    exec getent hosts "kubernetes.default.svc.$domain."
  done
done < "$2"
exit 1`

// waitNetworkReady blocks until the task's NetworkPolicies are in effect for its
// current pods. A pod becomes Ready before the CNI has programmed policy for its
// new IP (seconds on k3s/kube-router), and until then the worker cannot reach its
// proxy and the proxy cannot reach DNS, while the denies may not hold yet. So
// probe both allowed paths, then prove the worker reaches neither the API server
// nor a public address directly, and the proxy cannot reach the API server
// (a never-reachable range). A deny probe passes only when every connection
// timed out or was refused or unroutable; it prints a token per outcome, and an
// error (no timeout binary, failed fork, ...) fails setup. The worker probes are
// trustworthy in a fresh worker (new task, dead worker, scope change); in an
// adopted one they only re-check. The proxy probe is out of the worker's reach.
func (b *KubernetesBackend) waitNetworkReady(ctx context.Context, kt *kubeTask) error {
	ctx, cancel := context.WithTimeout(ctx, b.cfg.PodReadyTimeout)
	defer cancel()
	wrap := []string{"/usr/local/bin/safeguard-exec-wrap", "8000", "--", "bash", "-c"}
	workerProbe := append(slices.Clone(wrap), fmt.Sprintf("exec 3<>/dev/tcp/%s/%d", kt.proxyIP, DefaultProxyPort))
	proxyProbe := []string{"bash", "-ec", kubeProxyDNSCheck, "cluster-dns", b.cfg.Namespace, "/etc/resolv.conf"}
	deny := func(targets string) string {
		return `[ -n "$KUBERNETES_SERVICE_HOST" ] || { echo safeguard-probe:noenv; exit; }
for t in "$KUBERNETES_SERVICE_HOST/$KUBERNETES_SERVICE_PORT" ` + targets + `; do e=$(timeout 2 bash -c "exec 3<>/dev/tcp/$t" 2>&1); case $?:$e in
124:*|1:*"Connection refused"*|1:*"No route to host"*|1:*"Network is unreachable"*) ;; 0:*) echo safeguard-probe:open; exit;; *) echo safeguard-probe:error; exit;;
esac; done; echo ` + kubeProbeBlocked
	}
	for _, p := range []struct {
		pod, container string
		argv           []string
		what           string
	}{
		{kt.workerPod, kubeWorkerName, workerProbe, "worker to proxy"},
		{kt.proxyPod, kubeProxyName, proxyProbe, "proxy to cluster DNS"},
		{kt.workerPod, kubeWorkerName, append(slices.Clone(wrap), deny(kubeProbePublicAddr)), "worker egress deny"},
		{kt.proxyPod, kubeProxyName, []string{"bash", "-c", deny("")}, "proxy deny of the API server"},
	} {
		isDeny := strings.Contains(p.what, "deny")
		for {
			pctx, pcancel := context.WithTimeout(ctx, 10*time.Second)
			out, serr, _, code, err := b.containerExec(pctx, p.pod, p.container, p.argv, 4096)
			pcancel()
			out = strings.TrimSpace(out)
			if err == nil && code == 0 && (!isDeny || out == kubeProbeBlocked) {
				break
			}
			last := fmt.Sprintf("task %s probe %s: exit %d err %v out %.64q stderr %.256q", kt.taskID, p.what, code, err, out, serr)
			if isDeny && err == nil && out != "safeguard-probe:open" {
				log.Printf("[runner] %s", last)
				return fmt.Errorf("network probe %s failed (see runner log)", p.what) // details stay out of the panel
			}
			select {
			case <-ctx.Done():
				log.Printf("[runner] %s", last)
				return fmt.Errorf("network path %s not in effect after %s (network policy not applied?)", p.what, b.cfg.PodReadyTimeout)
			case <-time.After(500 * time.Millisecond):
			}
		}
	}
	return nil
}

// kubeExecArgv builds the exec argv. Kubernetes exec has no working-directory or
// environment options, so env(1) applies both before handing off to
// safeguard-exec-wrap. It starts from an empty environment (-i): kubelet injects
// KUBERNETES_SERVICE_* into every container whatever enableServiceLinks says, and
// the command must see exactly what DockerBackend gives it: the request's
// variables plus the worker base env. The base env comes last so it wins even
// if a reserved name ever got past ValidateEnv. Env names are validated by
// ValidateEnv (no '='), workdir by ValidateExecRequest (inside /workspace), and
// nothing passes through a shell.
func kubeExecArgv(req ExecRequest, proxyIP string) []string {
	envList := make([]string, 0, len(req.Env))
	for k, v := range req.Env {
		envList = append(envList, k+"="+v)
	}
	sort.Strings(envList)
	workdir := req.initialDirectory()
	out := append([]string{"/usr/bin/env", "-i", "-C", workdir}, envList...)
	for _, kv := range workerBaseEnv(proxyIP) {
		out = append(out, kv[0]+"="+kv[1])
	}
	return append(out, req.wrapperCommand()...)
}

// Exec runs req.Argv inside the task's worker pod through safeguard-exec-wrap.
func (b *KubernetesBackend) Exec(ctx context.Context, taskID string, req ExecRequest) (ExecResponse, error) {
	if err := kubeTaskID(taskID); err != nil {
		return ExecResponse{}, err
	}
	if err := ValidateExecRequest(&req); err != nil {
		return ExecResponse{}, err
	}
	if err := req.applyRunPolicy(b.cfg.RestrictRunAccess); err != nil {
		return ExecResponse{}, err
	}
	req.ScopeCIDRs = b.scopeForCluster(req.ScopeCIDRs)
	start := time.Now()
	pin := b.pinLifecycle(taskID)
	defer pin.release()
	if req.restrictRun || b.leased {
		release, err := b.runs.acquire(ctx, taskID, req)
		if err != nil {
			return ExecResponse{}, err
		}
		defer release()
	}
	kt, err := b.ensureAssignedTask(ctx, pin, req.ScopeDomains, req.ScopeCIDRs, req.AllowPublicEgress, req.DenyRules, req.RunDir)
	if err != nil {
		return ExecResponse{}, err
	}
	if req.restrictRun || b.leased {
		// A sibling stream can fail between setup and dispatch. Never
		// substitute another worker for the one this call checked.
		if err := ctx.Err(); err != nil {
			return ExecResponse{}, err
		}
		if cur := b.getTask(taskID); cur == nil || !cur.verified || cur.workerRetiring || cur.workerUID != kt.workerUID {
			return ExecResponse{}, fmt.Errorf("%w: worker retired before execution", ErrNotFound)
		}
	}
	timeout := time.Duration(req.TimeoutMS) * time.Millisecond
	execCtx, cancel := context.WithTimeout(ctx, timeout+12*time.Second)
	defer cancel()
	execStart := time.Now()
	stdout, stderr, truncated, code, err := b.podExec(execCtx, kt.workerPod, kubeExecArgv(req, kt.proxyIP), MaxOutputBytes)
	if err != nil {
		// The command may still run (cancelled, stream broken, read limit hit).
		return ExecResponse{}, errors.Join(err, b.killWorker(context.WithoutCancel(ctx), taskID, kt.workerUID))
	}
	// Same rule as DockerBackend: safeguard-exec-wrap exits 124 when it enforces
	// timeout_ms, but the command can exit 124 itself. Only the wrapper's timeout
	// takes timeout_ms or longer. Its process-group kill misses setsid and
	// double-fork descendants, so kill every worker-uid process (or the pod).
	timedOut := code == 124 && time.Since(execStart) >= timeout
	if timedOut {
		if err := b.killWorker(context.WithoutCancel(ctx), taskID, kt.workerUID); err != nil {
			return ExecResponse{}, err
		}
	}
	return ExecResponse{
		ExitCode:   code,
		Stdout:     stdout,
		Stderr:     stderr,
		Truncated:  truncated,
		TimedOut:   timedOut,
		DurationMS: time.Since(start).Milliseconds(),
	}, nil
}

// Kill terminates every worker-uid process in the task's worker pod (PID 1 excluded)
// with safeguard-exec-wrap --kill-uid. If that fails, the worker pod is deleted so no
// process survives; /workspace stays on the volume for the next exec.
func (b *KubernetesBackend) Kill(ctx context.Context, taskID string) error {
	if err := kubeTaskID(taskID); err != nil {
		return err
	}
	return b.killWorker(ctx, taskID, "")
}

// killWorker kills the task's current worker under the task lock. A non-empty
// uid limits it to that exact pod: when the worker was replaced meanwhile (an
// exec cancelled while another exec recreated the pod), it does nothing.
func (b *KubernetesBackend) killWorker(ctx context.Context, taskID, uid string) (stopErr error) {
	unlock, _ := b.lockTask(taskID)
	defer unlock()
	if uid == "" && (b.cfg.RestrictRunAccess || b.leased) {
		// A user stop also fences calls waiting for a different run.
		defer b.advanceGeneration(taskID)
	}
	kt := b.getTask(taskID)
	if kt == nil || kt.workerPod == "" {
		if uid != "" {
			return nil
		}
		var list kubeInventory[kubeMetadataOnly]
		if err := b.do(ctx, http.MethodGet, b.nsPath("pods")+taskSelector(kubeTaskHash(taskID)), nil, &list); err != nil {
			return err
		}
		if !list.complete() {
			return errors.New("missing pod inventory")
		}
		for _, pod := range list.Items {
			if pod.Metadata.Labels[LabelComponent] != ComponentProxy {
				return errors.New("untracked worker pod prevents confirming stop")
			}
		}
		return nil
	}
	if uid != "" && kt.workerUID != uid {
		return nil
	}
	defer func() {
		if stopErr != nil {
			b.rejectWorker(kt)
		}
	}()
	kctx, cancel := context.WithTimeout(ctx, 10*time.Second)
	defer cancel()
	live, err := b.getPod(kctx, kt.workerPod)
	if err != nil && !isKubeStatus(err, http.StatusNotFound) {
		return err
	}
	if err == nil && (kt.workerUID == "" || live.Metadata.Name != kt.workerPod || live.Metadata.UID != kt.workerUID ||
		!b.matchesNamespace(live.Metadata) || !verifiedKubePod(live.Metadata) || !owned(live.Metadata, kt.hash)) {
		return errors.New("worker pod identity changed before stop")
	}
	if isKubeStatus(err, http.StatusNotFound) {
		cp := *kt
		cp.workerPod, cp.workerUID = "", ""
		b.setTask(taskID, &cp)
		return nil
	}
	if !kt.workerRetiring {
		_, _, _, code, err := b.podExec(kctx, kt.workerPod, []string{"/usr/local/bin/safeguard-exec-wrap", "--kill-uid", strconv.Itoa(WorkerUID)}, 4096)
		if err == nil && code == 0 {
			return nil
		}
		log.Printf("[runner] kill-uid for task %s failed (code=%d err=%v); deleting worker pod", taskID, code, err)
	}
	dctx, dcancel := context.WithTimeout(context.WithoutCancel(ctx), 90*time.Second)
	defer dcancel()
	if _, derr := b.deletePodAndWait(dctx, kt.workerPod, kt.workerUID); derr != nil {
		// In particular a UID conflict is not proof of successful cleanup.
		// Preserve the captured identity so a retry cannot target a replacement.
		return derr
	}
	cp := *kt
	cp.workerPod, cp.workerUID = "", ""
	b.setTask(taskID, &cp)
	return nil
}

// The task lock still protects this UID. Keep all receipts for retry but
// invalidate the worker before releasing the lock to a same-leaf caller.
func (b *KubernetesBackend) rejectWorker(kt *kubeTask) {
	cp := *kt
	// A failed switch may leave the old pod in place. Its admitted mount
	// belongs to its original leaf, not the requested one.
	if old := b.getTask(kt.taskID); old != nil && old.workerUID == kt.workerUID {
		cp.run = old.run
	}
	cp.verified, cp.workerRetiring = false, cp.workerUID != ""
	b.setTask(kt.taskID, &cp)
}

// Delete removes the task's pods, proxy service and network policies, keeping the
// workspace directory on the volume. Objects are found by label, so a task this
// process does not track (failed setup, lost state) is still cleaned up. Policies
// go only after the pods are gone; on failure everything else stays for a retry.
func (b *KubernetesBackend) Delete(ctx context.Context, taskID string) error {
	return b.deleteTask(ctx, taskID, nil)
}

func (b *KubernetesBackend) deleteTask(ctx context.Context, taskID string, receipts kubeReceipts) error {
	if err := kubeTaskID(taskID); err != nil {
		return err
	}
	unlock, _ := b.lockTask(taskID)
	defer unlock()
	kt := b.getTask(taskID)
	if kt == nil {
		kt = &kubeTask{taskID: taskID, hash: kubeTaskHash(taskID)}
	}
	// Even a failed delete invalidates calls queued before it.
	defer b.advanceGeneration(taskID)
	if b.leased && kt.records == nil && receipts == nil {
		var err error
		receipts, err = b.readJournal(taskID)
		if err != nil {
			return err
		}
		if receipts == nil {
			m, err := b.readMigration()
			if err != nil {
				return err
			}
			all, err := b.cleanupInventory(ctx, taskID)
			if err != nil {
				return err
			}
			receipts = all[taskID]
			if receipts != nil {
				if m != nil {
					return errors.New("unrecorded Kubernetes task after migration")
				}
				if err := b.saveJournal(taskID, receipts); err != nil {
					return err
				}
			}
		}
	}
	if receipts != nil {
		cp := *kt
		cp.recovery, cp.records = true, receipts
		kt = &cp
	}
	_, err := b.cleanupTask(ctx, kt)
	if err != nil {
		if kt.recovery {
			b.setTask(taskID, kt)
		} else if kt.workerUID != "" {
			b.rejectWorker(kt)
		}
		return err
	}
	b.setTask(taskID, nil)
	// The label inventory was consulted even when no in-memory task existed.
	return nil
}
