package sandbox

import (
	"context"
	"crypto/rand"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"net/url"
	"os"
	"path/filepath"
	"regexp"
	"strings"
)

const LabelDeployment = "safeguard.deployment"
const deploymentFile = ".safeguard-deployment"

var deploymentIDPattern = regexp.MustCompile(`^[a-z0-9][a-z0-9-]{0,31}$`)

// DockerDeploymentID persists a non-secret identity outside all per-task bind
// mounts. Atomic publication prevents two startup processes from choosing
// different owners. Do not silently switch owners on an existing volume.
func DockerDeploymentID(auditRoot, configured string) (string, error) {
	configured = strings.TrimSpace(configured)
	if configured != "" && !deploymentIDPattern.MatchString(configured) {
		return "", errors.New("invalid SAFEGUARD_DEPLOYMENT_ID (use 1-32 lowercase letters, digits or hyphens)")
	}
	if err := os.MkdirAll(auditRoot, 0750); err != nil {
		return "", err
	}
	p := filepath.Join(auditRoot, deploymentFile)
	read := func() (string, error) {
		id, err := readDockerDeploymentID(auditRoot)
		if err == nil && configured != "" && configured != id {
			return "", errors.New("configured deployment identity differs from this audit volume")
		}
		return id, err
	}
	if id, err := read(); !errors.Is(err, os.ErrNotExist) {
		return id, err
	}
	id := configured
	if id == "" {
		var raw [12]byte
		if _, err := rand.Read(raw[:]); err != nil {
			return "", err
		}
		id = hex.EncodeToString(raw[:])
	}
	f, err := os.CreateTemp(auditRoot, ".owner-")
	if err != nil {
		return "", err
	}
	defer os.Remove(f.Name())
	if _, err = f.WriteString(id + "\n"); err == nil {
		err = f.Sync()
	}
	if err = errors.Join(err, f.Close()); err != nil {
		return "", err
	}
	if err = os.Link(f.Name(), p); err != nil && !errors.Is(err, os.ErrExist) {
		return "", err
	}
	return read()
}

func readDockerDeploymentID(root string) (string, error) {
	if _, err := trustedDirectory(root); err != nil {
		return "", err
	}
	p := filepath.Join(root, deploymentFile)
	st, err := os.Lstat(p)
	if err != nil {
		return "", err
	}
	if !st.Mode().IsRegular() || !trustedOwner(st) || st.Size() > 64 || st.Mode().Perm()&0022 != 0 {
		return "", errors.New("invalid deployment identity file")
	}
	data, err := os.ReadFile(p)
	if err != nil {
		return "", err
	}
	id := strings.TrimSpace(string(data))
	if !deploymentIDPattern.MatchString(id) {
		return "", errors.New("invalid stored deployment identity")
	}
	return id, nil
}

// TaskProxyHost derives a single DNS name from a runner-owned volume. A task's
// proxy can write its audit leaf, so its endpoint file must never grant rights.
func TaskProxyHost(auditRoot, taskID string) string {
	if ValidateTaskID(taskID) != nil || auditRoot == "" {
		return ""
	}
	id, err := readDockerDeploymentID(auditRoot)
	if err != nil {
		return ""
	}
	return dockerResourceName(id, "safeguard-egress-", taskID)
}

// Embedded instances that don't use the runner's persisted owner still need a
// stable namespace. Only explicit, valid owner IDs can be used in resource names.
func dockerNamespace(cfg DockerConfig) string {
	if deploymentIDPattern.MatchString(cfg.DeploymentID) {
		return cfg.DeploymentID
	}
	seed := strings.Join([]string{cfg.DeploymentID, filepath.Clean(cfg.HostWorkspaceRoot), filepath.Clean(cfg.HostAuditRoot)}, "\x00")
	sum := sha256.Sum256([]byte(seed))
	return hex.EncodeToString(sum[:12])
}

func (b *DockerBackend) resourceName(prefix, taskID string) string {
	return dockerResourceName(b.cfg.DeploymentID, prefix, taskID)
}

func dockerResourceName(owner, prefix, taskID string) string {
	name := prefix + owner + "-" + taskID
	// Docker's DNS names are limited to one label for a task endpoint. Use
	// an unambiguous suffix even when the owner or task is long.
	if len(name) > 63 || strings.Contains(taskID, "-") || strings.Contains(owner, "-") {
		sum := sha256.Sum256([]byte(owner + "\x00" + taskID))
		return prefix + hex.EncodeToString(sum[:16])
	}
	return name
}

func (b *DockerBackend) owns(labels map[string]string) bool {
	return b.cfg.DeploymentID != "" && labels[LabelManagedBy] == ManagedByRunner && labels[LabelDeployment] == b.cfg.DeploymentID
}

// The Engine accepts names and short ID prefixes wherever a resource ID
// is accepted. Only a complete container or bridge ID pins the object.
var dockerResourceIDPattern = regexp.MustCompile(`^[0-9a-f]{64}$`)

const (
	dockerReceiptBytes   = 4 << 20
	dockerInventoryBytes = 32 << 20
	dockerInventoryItems = 16384
)

func decodeDockerReceipt(body io.Reader, out any) error {
	r := &io.LimitedReader{R: body, N: dockerReceiptBytes + 1}
	d := json.NewDecoder(r)
	if err := d.Decode(out); err != nil {
		return err
	}
	if d.Decode(new(struct{})) != io.EOF || r.N == 0 {
		return errors.New("incomplete or ambiguous Docker receipt")
	}
	return nil
}

// The byte limit alone still allows millions of tiny objects to inflate
// into a large typed slice. Publish the list only after a complete array
// and EOF, never a prefix when the Engine or transport fails mid-response.
func decodeDockerList[T any](body io.Reader, out *[]T) error {
	r := &io.LimitedReader{R: body, N: dockerInventoryBytes + 1}
	d := json.NewDecoder(r)
	if tok, err := d.Token(); err != nil || tok != json.Delim('[') {
		return errors.New("missing Docker inventory")
	}
	items := make([]T, 0)
	var raw json.RawMessage
	for d.More() {
		if len(items) >= dockerInventoryItems {
			return errors.New("too many Docker inventory entries")
		}
		if err := d.Decode(&raw); err != nil || len(raw) == 0 || len(raw) > dockerReceiptBytes || raw[0] != '{' {
			return errors.New("invalid Docker inventory entry")
		}
		var item T
		if err := json.Unmarshal(raw, &item); err != nil {
			return errors.New("invalid Docker inventory fields")
		}
		items = append(items, item)
	}
	if tok, err := d.Token(); err != nil || tok != json.Delim(']') || d.Decode(new(struct{})) != io.EOF || r.N == 0 {
		return errors.New("incomplete or ambiguous Docker inventory")
	}
	*out = items
	return nil
}

type dockerInventoryItem struct {
	ID     string            `json:"Id"`
	Labels map[string]string `json:"Labels"`
}

func (b *DockerBackend) inventory(ctx context.Context) ([]dockerInventoryItem, error) {
	filters, _ := json.Marshal(map[string][]string{"label": {LabelManagedBy + "=" + ManagedByRunner}})
	resp, err := b.dockerDo(ctx, http.MethodGet, "/containers/json?all=true&filters="+url.QueryEscape(string(filters)), nil)
	if err != nil {
		return nil, err
	}
	defer resp.Body.Close()
	if resp.StatusCode != http.StatusOK {
		return nil, fmt.Errorf("%w: list containers HTTP %d", ErrDockerUnavailable, resp.StatusCode)
	}
	var items []dockerInventoryItem
	if err := decodeDockerList(resp.Body, &items); err != nil {
		return nil, err
	}
	ids := make(map[string]bool, len(items))
	for _, c := range items {
		if !dockerResourceIDPattern.MatchString(c.ID) || ids[c.ID] || c.Labels[LabelManagedBy] != ManagedByRunner {
			return nil, errors.New("incomplete or ambiguous container inventory")
		}
		if (b.owns(c.Labels) || c.Labels[LabelDeployment] == "") && ValidateTaskID(c.Labels[LabelTask]) != nil {
			return nil, errors.New("missing or invalid task in container inventory")
		}
		ids[c.ID] = true
	}
	return items, nil
}

// An empty in-memory registry is not proof that a runner task stopped. In
// particular, after a crash or lost create response, an orphan may still run.
func (b *DockerBackend) confirmUntracked(ctx context.Context, taskID string) error {
	if err := ValidateTaskID(taskID); err != nil {
		return err
	}
	items, err := b.inventory(ctx)
	if err != nil {
		return err
	}
	for _, c := range items {
		if c.Labels[LabelManagedBy] != ManagedByRunner || c.Labels[LabelTask] != taskID {
			continue
		}
		if c.Labels[LabelDeployment] == "" || b.owns(c.Labels) {
			return fmt.Errorf("untracked or unowned resources for task %s require reconciliation", taskID)
		}
	}
	b.mu.Lock()
	defer b.mu.Unlock()
	if b.tasks[taskID] != nil {
		return fmt.Errorf("task %s changed during stop confirmation", taskID)
	}
	return nil
}

type dockerNetworkReceipt struct {
	dockerInventoryItem
	Name     string
	Driver   string
	Internal bool
}

// A crash can leave just a network behind. Discover those independently of
// containers. Shared egress networks have no task label and are never retired.
func (b *DockerBackend) taskNetworkInventory(ctx context.Context) (map[string]string, error) {
	filters, _ := json.Marshal(map[string][]string{"label": {LabelManagedBy + "=" + ManagedByRunner, LabelDeployment + "=" + b.cfg.DeploymentID}})
	resp, err := b.dockerDo(ctx, http.MethodGet, "/networks?filters="+url.QueryEscape(string(filters)), nil)
	if err != nil {
		return nil, err
	}
	defer resp.Body.Close()
	if resp.StatusCode != http.StatusOK {
		return nil, fmt.Errorf("%w: list task networks HTTP %d", ErrDockerUnavailable, resp.StatusCode)
	}
	var networks []dockerNetworkReceipt
	if err := decodeDockerList(resp.Body, &networks); err != nil {
		return nil, err
	}
	tasks := make(map[string]string)
	ids := make(map[string]bool)
	for _, network := range networks {
		if network.ID == "" || network.Name == "" || ids[network.ID] {
			return nil, errors.New("incomplete or ambiguous network inventory")
		}
		ids[network.ID] = true
		if owner := network.Labels[LabelDeployment]; owner != "" && owner != b.cfg.DeploymentID {
			continue
		}
		if !b.owns(network.Labels) {
			return nil, errors.New("missing task network ownership")
		}
		id, taskNetwork := network.Labels[LabelTask]
		if !taskNetwork && !network.Internal && (network.Name == b.cfg.EgressNet || !strings.HasPrefix(network.Name, b.cfg.TaskNetPrefix)) {
			continue
		}
		if ValidateTaskID(id) != nil || tasks[id] != "" || network.Name != b.resourceName(b.cfg.TaskNetPrefix, id) ||
			network.Name == b.cfg.EgressNet || !network.Internal || network.Driver != "bridge" || !dockerResourceIDPattern.MatchString(network.ID) {
			return nil, errors.New("unverified task network during recovery")
		}
		tasks[id] = network.ID
	}
	return tasks, nil
}

// Re-inspect each name after removing the containers. Never delete a
// replacement, even when the new object carries the same task labels.
func (b *DockerBackend) retireTaskNetworks(ctx context.Context, expected map[string]string) error {
	for id, want := range expected {
		got, err := b.taskNetworkID(ctx, b.resourceName(b.cfg.TaskNetPrefix, id), id)
		if err != nil {
			return err
		}
		if got == "" {
			continue
		}
		if got != want {
			return errors.New("task network changed during recovery")
		}
		if err := b.removeNetwork(ctx, got); err != nil {
			return err
		}
	}
	after, err := b.taskNetworkInventory(ctx)
	if err != nil {
		return err
	}
	if len(after) != 0 {
		return errors.New("task networks remain after recovery")
	}
	return nil
}

// Always delete task networks by the immutable ID that was just inspected.
// A replacement taking the old name must survive the request.
func (b *DockerBackend) removeTaskNetwork(ctx context.Context, name, taskID string) error {
	return b.removePinnedNetwork(ctx, name, taskID, "")
}

func (b *DockerBackend) removePinnedNetwork(ctx context.Context, name, taskID, pinned string) error {
	id, err := b.taskNetworkID(ctx, name, taskID)
	if err != nil {
		return err
	}
	if pinned != "" && id != "" && pinned != id {
		return errors.New("task network changed before removal")
	}
	return b.removeNetwork(ctx, id)
}

func (b *DockerBackend) taskNetworkID(ctx context.Context, name, taskID string) (string, error) {
	if name == "" {
		return "", nil
	}
	resp, err := b.dockerDo(ctx, http.MethodGet, "/networks/"+url.PathEscape(name), nil)
	if err != nil {
		return "", err
	}
	defer resp.Body.Close()
	if resp.StatusCode == http.StatusNotFound {
		return "", nil
	}
	if resp.StatusCode != http.StatusOK {
		return "", fmt.Errorf("inspect task network: HTTP %d", resp.StatusCode)
	}
	var info dockerNetworkReceipt
	if err := decodeDockerReceipt(resp.Body, &info); err != nil {
		return "", err
	}
	if !b.validNetwork(info, name, taskID) {
		return "", errors.New("task network ownership unconfirmed")
	}
	return info.ID, nil
}

func (b *DockerBackend) validNetwork(info dockerNetworkReceipt, name, taskID string) bool {
	task, labelled := info.Labels[LabelTask]
	return dockerResourceIDPattern.MatchString(info.ID) && info.Name == name && info.Driver == "bridge" &&
		b.owns(info.Labels) && task == taskID && labelled == (taskID != "") && info.Internal == labelled
}
