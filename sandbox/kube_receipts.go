package sandbox

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"maps"
	"net/http"
	"net/url"
	"os"
	"path/filepath"
	"reflect"
	"strings"
)

// A completely empty receipt is a write-ahead creation intent. If the
// process loses the response, the next process must see a named 404 before
// it can forget that intent. A version without a UID permits only cleanup
// after an independent observation of the unchanged object and its UID.
type kubeReceipt struct {
	UID     string `json:"uid"`
	Version string `json:"version,omitempty"`
}

type kubeReceipts map[string]kubeReceipt // resource kind + "/" + name

type kubeJournal struct {
	Task      string       `json:"task"`
	Namespace string       `json:"namespace"`
	Objects   kubeReceipts `json:"objects"`
}

const kubeJournalLimit = 1 << 20

const kubeInitialized = ".initialized"

// Only a genuinely new installation may adopt a legacy inventory. Preserve
// that first snapshot across an interruption before all task files are
// published. Steady state stores only the namespace, even with no tasks.
type kubeMigration struct {
	Namespace string                  `json:"namespace"`
	Pending   map[string]kubeReceipts `json:"pending,omitempty"`
}

func (r kubeReceipts) matches(kind string, m kubeObjectMeta) bool {
	ref, ok := r[kind+"/"+m.Name]
	return ok && m.UID != "" && (ref.UID == m.UID ||
		ref.UID == "" && ref.Version != "" && ref.Version == m.ResourceVersion)
}

func (r kubeReceipts) pending() bool {
	for _, ref := range r {
		if ref.UID == "" {
			return true
		}
	}
	return false
}

func validKubeRecord(id, key string, ref kubeReceipt) bool {
	kind, name, _ := strings.Cut(key, "/")
	hash := kubeTaskHash(id)
	if len(ref.UID) > 256 || len(ref.Version) > 256 || ref.UID != "" && ref.Version != "" {
		return false
	}
	switch kind {
	case "pods":
		match := kubePodNameRE.FindStringSubmatch(name)
		return match != nil && match[2] == hash
	case "services":
		return name == "safeguard-p-"+hash
	case "networkpolicies":
		return name == "safeguard-p-"+hash || name == "safeguard-w-"+hash
	}
	return false
}

// The runner exclusively owns this directory, outside every task bind.
// Only the leased backend uses it. Never repair an unexpected path in place.
func (b *KubernetesBackend) journalDir() (string, error) {
	root := b.cfg.AuditRoot
	if !separatedRoots(b.cfg.WorkspaceRoot, root) {
		return "", errors.New("invalid Kubernetes audit root")
	}
	if err := os.MkdirAll(root, 0750); err != nil {
		return "", err
	}
	base, err := trustedDirectory(root)
	if err != nil {
		return "", err
	}
	// Recovery can run before prepareTaskDirectories. A parent symlink or
	// a second mount of the same root must not place the journal under a task.
	if workspace, err := os.Stat(b.cfg.WorkspaceRoot); err == nil {
		ws, wsErr := filepath.EvalSymlinks(b.cfg.WorkspaceRoot)
		audit, auditErr := filepath.EvalSymlinks(root)
		if wsErr != nil || auditErr != nil || os.SameFile(base, workspace) || !separatedRoots(ws, audit) {
			return "", errors.New("workspace overlaps the Kubernetes journal")
		}
	} else if !errors.Is(err, os.ErrNotExist) {
		return "", err
	}
	dir := filepath.Join(root, ".runner-kube")
	if err := os.Mkdir(dir, 0700); err == nil {
		if err := syncFenceDirectory(root); err != nil {
			return "", err
		}
	} else if !errors.Is(err, os.ErrExist) {
		return "", err
	}
	meta, err := trustedDirectory(dir)
	if err != nil || meta.Mode().Perm() != 0700 || !safeRunEntry(base, meta) {
		return "", errors.New("use a private directory for the Kubernetes journal")
	}
	return dir, nil
}

func (b *KubernetesBackend) readPrivateRecord(id string, limit int64) ([]byte, error) {
	dir, err := b.journalDir()
	if err != nil {
		return nil, err
	}
	name := filepath.Join(dir, id)
	st, err := os.Lstat(name)
	if errors.Is(err, os.ErrNotExist) {
		return nil, nil
	}
	if err != nil {
		return nil, err
	}
	parent, err := trustedDirectory(dir)
	if err != nil || !st.Mode().IsRegular() || !safeRunEntry(parent, st) || !trustedOwner(st) ||
		st.Mode().Perm() != 0600 || st.Size() > limit {
		return nil, errors.New("untrusted Kubernetes journal entry")
	}
	file, err := os.Open(name)
	if err != nil {
		return nil, err
	}
	defer file.Close()
	if actual, err := file.Stat(); err != nil || !os.SameFile(st, actual) {
		return nil, errors.New("unexpected change to the Kubernetes journal")
	}
	raw, err := io.ReadAll(io.LimitReader(file, limit+1))
	if err != nil || int64(len(raw)) > limit || int64(len(raw)) != st.Size() {
		return nil, errors.New("incomplete Kubernetes journal entry")
	}
	return raw, nil
}

func (b *KubernetesBackend) readJournal(id string) (kubeReceipts, error) {
	if kubeTaskID(id) != nil {
		return nil, errors.New("invalid Kubernetes journal name")
	}
	raw, err := b.readPrivateRecord(id, kubeJournalLimit)
	if err != nil || raw == nil {
		return nil, err
	}
	var rec kubeJournal
	if json.Unmarshal(raw, &rec) != nil ||
		!validRunnerFields(raw, reflect.TypeFor[kubeJournal]()) ||
		rec.Task != id || rec.Namespace != b.cfg.Namespace || len(rec.Objects) == 0 {
		return nil, errors.New("invalid Kubernetes journal entry")
	}
	for key, ref := range rec.Objects {
		if !validKubeRecord(id, key, ref) {
			return nil, errors.New("invalid Kubernetes object receipt")
		}
	}
	return rec.Objects, nil
}

func (b *KubernetesBackend) loadJournals() (map[string]kubeReceipts, error) {
	dir, err := b.journalDir()
	if err != nil {
		return nil, err
	}
	entries, err := os.ReadDir(dir)
	if err != nil {
		return nil, err
	}
	saved := make(map[string]kubeReceipts)
	for _, entry := range entries {
		id := entry.Name()
		if id == kubeInitialized || strings.HasPrefix(id, ".tmp-") {
			continue // Interrupted before publication.
		}
		items, err := b.readJournal(id)
		if err != nil {
			return nil, err
		}
		if items == nil {
			return nil, errors.New("missing Kubernetes journal during recovery")
		}
		saved[id] = items
	}
	return saved, nil
}

func (b *KubernetesBackend) saveJournal(id string, receipts kubeReceipts) error {
	if kubeTaskID(id) != nil || len(receipts) == 0 {
		return errors.New("invalid Kubernetes journal task")
	}
	for key, ref := range receipts {
		if !validKubeRecord(id, key, ref) {
			return errors.New("invalid Kubernetes object receipt")
		}
	}
	raw, err := json.Marshal(kubeJournal{Task: id, Namespace: b.cfg.Namespace, Objects: receipts})
	if err != nil || len(raw) > kubeJournalLimit {
		return errors.New("oversized Kubernetes journal entry")
	}
	return b.publishRecord(id, raw)
}

func (b *KubernetesBackend) publishRecord(id string, raw []byte) error {
	dir, err := b.journalDir()
	if err != nil {
		return err
	}
	tmp, err := os.CreateTemp(dir, ".tmp-")
	if err != nil {
		return err
	}
	defer os.Remove(tmp.Name())
	if _, err = tmp.Write(raw); err == nil {
		err = tmp.Sync()
	}
	if err = errors.Join(err, tmp.Close()); err != nil {
		return err
	}
	if err := os.Rename(tmp.Name(), filepath.Join(dir, id)); err != nil {
		return err
	}
	return syncFenceDirectory(dir)
}

func (b *KubernetesBackend) readMigration() (*kubeMigration, error) {
	raw, err := b.readPrivateRecord(kubeInitialized, kubeMaxListBytes)
	if err != nil || raw == nil {
		return nil, err
	}
	var m kubeMigration
	if json.Unmarshal(raw, &m) != nil || !validRunnerFields(raw, reflect.TypeFor[kubeMigration]()) ||
		m.Namespace != b.cfg.Namespace {
		return nil, errors.New("invalid Kubernetes migration record")
	}
	for id, objects := range m.Pending {
		if kubeTaskID(id) != nil || len(objects) == 0 {
			return nil, errors.New("invalid Kubernetes migration task")
		}
		for key, ref := range objects {
			if ref.UID == "" || !validKubeRecord(id, key, ref) {
				return nil, errors.New("invalid Kubernetes migration receipt")
			}
		}
	}
	return &m, nil
}

func (b *KubernetesBackend) migrateJournals(observed, saved map[string]kubeReceipts) error {
	m, err := b.readMigration()
	if err != nil {
		return err
	}
	publish := func() error {
		raw, err := json.Marshal(m)
		if err != nil || len(raw) > kubeMaxListBytes {
			return errors.New("oversized Kubernetes migration record")
		}
		return b.publishRecord(kubeInitialized, raw)
	}
	if m == nil {
		m = &kubeMigration{Namespace: b.cfg.Namespace, Pending: make(map[string]kubeReceipts)}
		for id, items := range observed {
			if saved[id] == nil {
				if len(saved) != 0 {
					return errors.New("missing migration marker for an existing Kubernetes journal")
				}
				m.Pending[id] = items
			}
		}
		if err := publish(); err != nil {
			return err
		}
	}
	for id, items := range m.Pending {
		if existing := saved[id]; existing != nil {
			if !maps.Equal(items, existing) {
				return errors.New("inconsistent Kubernetes migration receipt")
			}
			continue
		}
		if err := b.saveJournal(id, items); err != nil {
			return err
		}
		saved[id] = items
	}
	if len(m.Pending) != 0 {
		m.Pending = nil
		if err := publish(); err != nil {
			return err
		}
	}
	for id, objects := range observed {
		for key, current := range objects {
			original, ok := saved[id][key]
			if !ok || original.UID != "" && original.UID != current.UID {
				return errors.New("unrecorded or replaced Kubernetes object after migration")
			}
		}
	}
	return nil
}

func (b *KubernetesBackend) forgetJournal(id string) error {
	dir, err := b.journalDir()
	if err != nil {
		return err
	}
	if err := os.Remove(filepath.Join(dir, id)); err != nil && !errors.Is(err, os.ErrNotExist) {
		return err
	}
	return syncFenceDirectory(dir)
}

// Every managed create has an intent durable before POST and an immutable
// receipt durable before another object or command depends on its result.
func (b *KubernetesBackend) createManaged(ctx context.Context, kt *kubeTask, kind string, obj map[string]any, out any, meta *kubeObjectMeta) error {
	if !b.leased {
		return b.create(ctx, kind, obj, out)
	}
	name := obj["metadata"].(map[string]any)["name"].(string)
	key := kind + "/" + name
	if kt.records == nil {
		kt.records = make(kubeReceipts)
	}
	kt.records[key] = kubeReceipt{}
	if err := b.saveJournal(kt.taskID, kt.records); err != nil {
		return err
	}
	if err := b.create(ctx, kind, obj, out); err != nil {
		if isKubeStatus(err, http.StatusConflict) {
			return fmt.Errorf("unrecorded Kubernetes %s already exists", kind)
		}
		return err
	}
	if meta.Name != name || !b.matchesNamespace(*meta) || meta.Deletion != nil || !owned(*meta, kt.hash) ||
		meta.Annotations[AnnotationTaskID] != kt.taskID ||
		meta.Labels[LabelComponent] != obj["metadata"].(map[string]any)["labels"].(map[string]string)[LabelComponent] {
		return errors.New("invalid Kubernetes creation receipt")
	}
	ref := kubeReceipt{UID: meta.UID}
	if ref.UID == "" {
		ref.Version = meta.ResourceVersion
	}
	kt.records[key] = ref
	return b.saveJournal(kt.taskID, kt.records)
}

func (b *KubernetesBackend) applyTaskPolicy(ctx context.Context, kt *kubeTask, obj map[string]any) error {
	if !b.leased {
		return b.applyPolicy(ctx, obj)
	}
	const kind = "networkpolicies"
	meta := obj["metadata"].(map[string]any)
	name := meta["name"].(string)
	key := kind + "/" + name
	var result kubeMetadataOnly
	if _, known := kt.records[key]; known {
		apiPath := b.nsPath(kind) + "/" + url.PathEscape(name)
		var cur kubeMetadataOnly
		err := b.do(ctx, http.MethodGet, apiPath, nil, &cur)
		if err == nil {
			m := cur.Metadata
			if m.Name != name || !b.matchesNamespace(m) || !verifiedKubeObject(m, kind, kt.hash) ||
				!kt.records.matches(kind, m) || m.ResourceVersion == "" || m.Deletion != nil {
				return errors.New("unverified Kubernetes policy update")
			}
			meta["resourceVersion"] = m.ResourceVersion
			if err := b.do(ctx, http.MethodPut, apiPath, obj, &result); err != nil {
				return err
			}
			if result.Metadata.UID != m.UID || result.Metadata.Name != m.Name ||
				!b.matchesNamespace(result.Metadata) || !verifiedKubeObject(result.Metadata, kind, kt.hash) {
				return errors.New("unexpected change to Kubernetes policy during update")
			}
			return nil
		}
		if !isKubeStatus(err, http.StatusNotFound) {
			return err
		}
	}
	if err := b.createManaged(ctx, kt, kind, obj, &result, &result.Metadata); err != nil {
		return err
	}
	if result.Metadata.UID == "" {
		return errors.New("missing Kubernetes policy UID")
	}
	return nil
}
