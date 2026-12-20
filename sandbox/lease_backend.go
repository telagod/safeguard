package sandbox

import (
	"context"
	"fmt"
	"net/http"
)

func (b *DockerBackend) enableLeases() string {
	b.leased = true
	if b.cfg.RestrictRunAccess {
		// The tree inspected by the runner must be the tree Docker binds
		// into the worker, even when a legacy absolute host path is set.
		b.cfg.RequireMountInspection = true
		return ModeRequired
	}
	return IsolationShared
}

func (b *DockerBackend) confirmStopped(ctx context.Context, id string) error {
	if err := b.confirmUntracked(ctx, id); err != nil {
		return err
	}
	network, err := b.taskNetworkID(ctx, b.resourceName(b.cfg.TaskNetPrefix, id), id)
	if err != nil {
		return err
	}
	if network != "" {
		return fmt.Errorf("task network still present for %s", id)
	}
	return nil
}

func (b *KubernetesBackend) enableLeases() string {
	b.leased = true
	if b.cfg.RestrictRunAccess {
		return ModeRequired
	}
	return IsolationShared
}

func (b *KubernetesBackend) confirmStopped(ctx context.Context, id string) error {
	if err := kubeTaskID(id); err != nil {
		return err
	}
	for _, kind := range []string{"pods", "services", "networkpolicies"} {
		if err := b.checkTaskEmpty(ctx, kind, kubeTaskHash(id)); err != nil {
			return err
		}
	}
	return nil
}

func (b *KubernetesBackend) checkTaskEmpty(ctx context.Context, kind, hash string) error {
	var list kubeInventory[struct{}]
	if err := b.do(ctx, http.MethodGet, b.nsPath(kind)+taskSelector(hash), nil, &list); err != nil {
		return err
	}
	if !list.complete() || len(list.Items) != 0 {
		return fmt.Errorf("missing or nonempty task %s inventory", kind)
	}
	return nil
}

func verifiedKubeObject(m kubeObjectMeta, kind, hash string) bool {
	id := m.Annotations[AnnotationTaskID]
	if kubeTaskID(id) != nil || kubeTaskHash(id) != hash || !owned(m, hash) || m.UID == "" {
		return false
	}
	switch kind {
	case "pods":
		return verifiedKubePod(m)
	case "services":
		return m.Name == "safeguard-p-"+hash && m.Labels[LabelComponent] == ComponentProxy
	case "networkpolicies":
		return m.Name == "safeguard-p-"+hash && m.Labels[LabelComponent] == ComponentProxy ||
			m.Name == "safeguard-w-"+hash && m.Labels[LabelComponent] == ComponentWorker
	}
	return false
}
