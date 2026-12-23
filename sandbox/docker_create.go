package sandbox

import (
	"context"
	"crypto/rand"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"maps"
	"net"
	"net/http"
	"net/url"
	"time"
)

// A deterministic name and deployment labels identify a role, not the
// particular request that created a holder. Register one fresh marker per
// POST under cleanupMu. Only that local record can authorize reconciliation.
// Keep neither the environment nor the rest of the container spec.
const labelDockerCreate = "safeguard.create_id"

type dockerCreateAttempt struct {
	name     string
	labels   map[string]string
	observed string // negative constraint only, including a damaged receipt
	id       string // immutable once verified, never used to start a container
	late     bool   // no definitive response, so a first 404 may precede creation
	lateAt   time.Time
}

// A delayed create is fenced until the daemon either publishes the container
// or a full inventory proves it absent. Docker create is synchronous; after
// this grace period an absent container can no longer wedge stop/delete.
const lateCreateGrace = 2 * time.Minute

var (
	errDockerCreatePending = errors.New("container creation unconfirmed, cleanup pending")
	errForeignNameHolder   = errors.New("container name or identity does not match the pending creation")
)

// Keep the first complete ID even on a duplicate field or malformed suffix.
// It can disqualify a replacement, but cannot authorize cleanup on its own.
type dockerReceiptID string

func (id *dockerReceiptID) UnmarshalJSON(raw []byte) error {
	var value string
	if *id != "" || json.Unmarshal(raw, &value) != nil || !dockerResourceIDPattern.MatchString(value) {
		return errors.New("invalid or ambiguous resource identity returned by Docker")
	}
	*id = dockerReceiptID(value)
	return nil
}

type dockerCreationReceipt struct {
	ID dockerReceiptID `json:"Id"`
}

func (r *dockerCreationReceipt) read(body io.Reader) (string, error) {
	if err := decodeDockerReceipt(body, r); err != nil {
		return "", err
	}
	if r.ID == "" {
		return "", errors.New("incomplete resource identity returned by Docker")
	}
	return string(r.ID), nil
}

func createdDockerID(body io.Reader) (string, error) {
	return new(dockerCreationReceipt).read(body)
}

func (b *DockerBackend) validCreateTarget(tc *taskContainers, name string, labels map[string]string) bool {
	task := tc.taskID
	b.mu.Lock()
	registered := b.tasks[task] == tc
	b.mu.Unlock()
	if !registered || !b.owns(labels) || labels[LabelTask] != task || ValidateTaskID(task) != nil {
		return false
	}
	switch labels[LabelComponent] {
	case ComponentWorker:
		return name == b.resourceName("safeguard-worker-", task)
	case ComponentProxy:
		return name == b.resourceName("safeguard-egress-", task)
	case componentMCP:
		server := labels[labelMCPName]
		return mcpNameRE.MatchString(server) && dockerResourceIDPattern.MatchString(labels[labelMCPConfig]) &&
			name == mcpContainerName(b.cfg.DeploymentID+"\x00"+task, server)
	}
	return false
}

// Caller holds cleanupMu. Never start a holder found by inspection: labels
// cannot prove its mounts, capabilities, user, network or policy settings.
func (b *DockerBackend) createContainer(ctx context.Context, tc *taskContainers, name string, spec map[string]any) (string, error) {
	labels, _ := spec["Labels"].(map[string]string)
	if _, supplied := labels[labelDockerCreate]; supplied || !b.validCreateTarget(tc, name, labels) {
		return "", errors.New("invalid container creation identity")
	}
	if tc.pendingCreate != nil {
		return "", errDockerCreatePending
	}
	body := maps.Clone(spec)
	for attempt := 0; ; attempt++ {
		if err := ctx.Err(); err != nil {
			return "", err
		}
		p := &dockerCreateAttempt{name: name, labels: maps.Clone(labels)}
		p.labels[labelDockerCreate] = rand.Text()
		body["Labels"] = p.labels
		tc.pendingCreate = p
		resp, err := b.dockerDo(ctx, http.MethodPost, "/containers/create?name="+url.QueryEscape(name), body)
		if err != nil {
			// Serialization, validation and a failed dial cannot have sent
			// this POST. A timeout on an established connection can.
			var op *net.OpError
			if !errors.Is(err, ErrDockerUnavailable) || errors.As(err, &op) && op.Op == "dial" {
				tc.pendingCreate = nil
				return "", err
			}
			p.late = true
			p.lateAt = time.Now()
			return "", b.lostCreate(ctx, p, errors.Join(ErrDockerUnavailable, ctx.Err()))
		}
		code := resp.StatusCode
		if code == http.StatusCreated || code == http.StatusOK {
			var receipt dockerCreationReceipt
			id, receiptErr := receipt.read(resp.Body)
			resp.Body.Close()
			if receiptErr != nil {
				p.observed = string(receipt.ID)
				p.late = ctx.Err() != nil || errors.Is(receiptErr, context.DeadlineExceeded)
				if p.late {
					p.lateAt = time.Now()
				}
				return "", b.lostCreate(ctx, p, errors.New("invalid Docker create receipt"))
			}
			tc.pendingCreate = nil
			return id, nil
		}
		resp.Body.Close()
		if code < 400 || code >= 500 || code == http.StatusRequestTimeout {
			p.late = true
			p.lateAt = time.Now()
			return "", b.lostCreate(ctx, p, fmt.Errorf("HTTP %d", code))
		}
		// A rejected request confers no rights over an existing holder,
		// even one with matching labels. Retry once only if a conflicting
		// name is already free, with a different marker for the new POST.
		tc.pendingCreate = nil
		rejection := fmt.Errorf("create %s container: HTTP %d", labels[LabelComponent], code)
		if code != http.StatusConflict || attempt != 0 {
			return "", rejection
		}
		if id, err := b.inspectCreate(ctx, p, name); err != nil {
			return "", errors.Join(rejection, err)
		} else if id != "" {
			return "", errors.Join(rejection, errForeignNameHolder)
		}
	}
}

// A failed create never publishes an ID to the caller. Pin a verified ID
// immediately if possible, even when the initiating request was canceled.
// Cleanup will recheck it independently under the same lifecycle lock.
func (b *DockerBackend) lostCreate(ctx context.Context, p *dockerCreateAttempt, cause error) error {
	cctx, cancel := cleanupContext(ctx)
	defer cancel()
	id, err := b.inspectCreate(cctx, p, p.name)
	if err == nil {
		p.id = id
	}
	return fmt.Errorf("create %s: %w", p.labels[LabelComponent], errors.Join(cause, errDockerCreatePending, err))
}

// Resolve by exact name or pinned full ID. Only a 404 proves absence. Docker
// can merge additional image labels, so require every label in our request.
func (b *DockerBackend) inspectCreate(ctx context.Context, p *dockerCreateAttempt, ref string) (string, error) {
	resp, err := b.dockerDo(ctx, http.MethodGet, "/containers/"+url.PathEscape(ref)+"/json", nil)
	if err != nil {
		return "", err
	}
	defer resp.Body.Close()
	if resp.StatusCode == http.StatusNotFound {
		return "", nil
	}
	if resp.StatusCode != http.StatusOK {
		return "", fmt.Errorf("inspect pending container: HTTP %d", resp.StatusCode)
	}
	var info struct {
		ID     dockerReceiptID `json:"Id"`
		Name   string
		Config struct{ Labels map[string]string }
	}
	decodeErr := decodeDockerReceipt(resp.Body, &info)
	id := string(info.ID)
	if info.Name == "/"+p.name && p.observed == "" {
		p.observed = id
	}
	if decodeErr != nil {
		return "", errors.New("invalid Docker container inspection")
	}
	if id == "" || id != p.observed || p.id != "" && id != p.id || info.Name != "/"+p.name ||
		p.labels[labelDockerCreate] == "" || !b.owns(info.Config.Labels) {
		return "", errForeignNameHolder
	}
	for key, want := range p.labels {
		if got, ok := info.Config.Labels[key]; !ok || got != want {
			return "", errForeignNameHolder
		}
	}
	return id, nil
}

// Caller holds cleanupMu. Keep the receipt until both lookups prove absence.
// Recheck before each delete, even on retries after an ambiguous deletion.
func (b *DockerBackend) reconcileCreate(ctx context.Context, tc *taskContainers) error {
	p := tc.pendingCreate
	if p == nil {
		return nil
	}
	if !b.validCreateTarget(tc, p.name, p.labels) || p.labels[labelDockerCreate] == "" {
		return errForeignNameHolder
	}
	id, err := b.inspectCreate(ctx, p, p.name)
	if err != nil {
		return err
	}
	if id != "" {
		p.id = id
		byID, err := b.inspectCreate(ctx, p, id)
		if err != nil || byID != id {
			return errors.Join(errDockerCreatePending, err)
		}
		if err := b.removeContainer(ctx, id); err != nil {
			return err
		}
		if holder, err := b.inspectCreate(ctx, p, p.name); err != nil || holder != "" {
			return errors.Join(errDockerCreatePending, err)
		}
	}
	if p.id != "" {
		if holder, err := b.inspectCreate(ctx, p, p.id); err != nil || holder != "" {
			return errors.Join(errDockerCreatePending, err)
		}
	} else {
		if p.late && time.Since(p.lateAt) < lateCreateGrace {
			return fmt.Errorf("%w: waiting for the Docker create result", errDockerCreatePending)
		}
		// A success header with an unreadable body is terminal, but a
		// renamed container may still exist. Never delete by label alone.
		// After the grace period a full inventory can prove a late create
		// absent and release the fence instead of wedging forever.
		items, err := b.inventory(ctx)
		if err != nil {
			return err
		}
		for _, item := range items {
			if item.ID == p.observed || item.Labels[labelDockerCreate] == p.labels[labelDockerCreate] {
				if p.observed == "" {
					p.observed = item.ID
				}
				return errDockerCreatePending
			}
		}
	}
	tc.pendingCreate = nil
	return nil
}
