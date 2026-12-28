package agents

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"strings"
	"sync"

	"github.com/telagod/safeguard/next/manager"
	"github.com/telagod/safeguard/next/store"
)

// Facade is the entry point used by HTTP handlers for operator-initiated run
// mutations. HTTP handlers never call Manager.Create/Stop/... directly — they
// always go through Facade so policy, audit attribution, and the optional
// strict_supervisor_dispatch mode apply uniformly.
type Facade struct {
	st   *store.Store
	ctrl RunController
	svc  *Service // non-nil when full supervisor subsystem is wired

	mu sync.Mutex
}

// NewFacade wires the facade to the full supervisor-backed Service.
func NewFacade(svc *Service) *Facade {
	return &Facade{st: svc.st, ctrl: svc.ctrl, svc: svc}
}

// NewOperatorFacade builds a facade that routes operator mutations directly to
// the RunController (used when supervisor subsystem is not enabled, e.g. tests).
func NewOperatorFacade(st *store.Store, ctrl RunController) *Facade {
	return &Facade{st: st, ctrl: ctrl}
}

func (f *Facade) audit(ctx context.Context, actor, action, target, detail string) {
	if f.svc != nil {
		f.svc.auditAgent(ctx, actor, action, target, detail)
		return
	}
	_ = f.st.InsertAudit(context.Background(), actor, action, target, truncRunes(detail, 1000))
}

func (f *Facade) signalSupervisor() {
	if f.svc != nil {
		f.svc.supervisor.notifySignal()
	}
}

// OperatorActor returns the human actor label (default "operator").
func OperatorActor(actor string) string {
	actor = strings.TrimSpace(actor)
	if actor == "" {
		return "operator"
	}
	return actor
}

// DelegatedError signals HTTP 202 Accepted (request handed to supervisor LLM).
type DelegatedError struct {
	WakeupID int64
	Message  string
}

func (e *DelegatedError) Error() string { return e.Message }

// CreateRun handles operator HTTP run creation:
//   - strict_supervisor_dispatch=true: enqueues to supervisor LLM, returns *DelegatedError.
//   - default: executes directly through the RunController with origin="operator"
//     (the human owner is the authority, so no extra approval card is needed) and
//     informs the supervisor if it is running.
func (f *Facade) CreateRun(ctx context.Context, actor string, in manager.CreateInput) (*store.Run, error) {
	actor = OperatorActor(actor)
	in.Origin = "operator"
	if f.svc != nil && f.svc.mgr.Settings().Current(ctx).Agents.StrictSupervisorDispatch {
		payload, _ := json.Marshal(map[string]any{"actor": actor, "input": in})
		w := &store.Wakeup{Agent: "supervisor", Kind: "operator_run_request", Payload: payload}
		if err := f.st.EnqueueWakeup(ctx, w); err != nil {
			return nil, err
		}
		f.signalSupervisor()
		f.audit(ctx, actor, "run.delegate", in.Target, fmt.Sprintf("strict mode: wakeup #%d", w.ID))
		return nil, &DelegatedError{WakeupID: w.ID, Message: "strict_supervisor_dispatch enabled: run request sent to supervisor for review"}
	}
	run, err := f.ctrl.Create(ctx, in)
	if err != nil {
		return nil, err
	}
	f.audit(ctx, actor, "run.create", run.ID, fmt.Sprintf("origin=operator target=%s", run.Target))
	if f.svc != nil {
		payload, _ := json.Marshal(map[string]any{"run_id": run.ID, "target": run.Target, "actor": actor})
		_ = f.st.EnqueueWakeup(ctx, &store.Wakeup{Agent: "supervisor", Kind: "operator_manual_run", Payload: payload})
		f.signalSupervisor()
	}
	return run, nil
}

func (f *Facade) StopRun(ctx context.Context, actor, id string) error {
	err := f.ctrl.Stop(ctx, id)
	if err == nil {
		f.audit(ctx, OperatorActor(actor), "run.stop", id, "")
	}
	return err
}

func (f *Facade) ExtendRun(ctx context.Context, actor, id string, seconds int) (*store.Run, error) {
	r, err := f.ctrl.Extend(ctx, id, seconds)
	if err == nil {
		f.audit(ctx, OperatorActor(actor), "run.extend", id, fmt.Sprintf("+%ds", seconds))
	}
	return r, err
}

func (f *Facade) AddScope(ctx context.Context, actor, id string, domains, cidrs []string, allowPublic bool) (*store.Run, error) {
	r, err := f.ctrl.AddScope(ctx, id, domains, cidrs, allowPublic)
	if err == nil {
		f.audit(ctx, OperatorActor(actor), "run.scope", id, strings.Join(domains, ",")+" "+strings.Join(cidrs, ","))
	}
	return r, err
}

func (f *Facade) UpdateDenyRules(ctx context.Context, actor, id string, rules []store.EgressRule) (*store.Run, error) {
	r, err := f.ctrl.UpdateDenyRules(ctx, id, rules)
	if err == nil {
		f.audit(ctx, OperatorActor(actor), "run.deny_rules", id, fmt.Sprintf("%d rules", len(rules)))
	}
	return r, err
}

func (f *Facade) UpdateProfiles(ctx context.Context, actor, id string, ids []int64, rotate bool) (*store.Run, error) {
	r, err := f.ctrl.UpdateProfiles(ctx, id, ids, rotate)
	if err == nil {
		f.audit(ctx, OperatorActor(actor), "run.profiles", id, fmt.Sprint(ids))
	}
	return r, err
}

func (f *Facade) DeleteRun(ctx context.Context, actor, id string) error {
	err := f.ctrl.DeleteRun(ctx, id)
	if err == nil {
		f.audit(ctx, OperatorActor(actor), "run.delete", id, "")
	}
	return err
}

func (f *Facade) SteerRun(ctx context.Context, actor, id, text string) error {
	err := f.ctrl.SteerRun(ctx, id, text)
	if err == nil {
		f.audit(ctx, OperatorActor(actor), "run.steer", id, text)
	}
	return err
}

var errForbidden = errors.New("forbidden")
