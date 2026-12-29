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
// mutations. HTTP handlers never call Manager.Create/Stop/... directly.
type Facade struct {
	st   *store.Store
	ctrl RunController
	svc  *Service

	mu sync.Mutex
}

func NewFacade(svc *Service) *Facade {
	return &Facade{st: svc.st, ctrl: svc.ctrl, svc: svc}
}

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

// OperatorActor returns the human actor label (default "operator").
func OperatorActor(actor string) string {
	actor = strings.TrimSpace(actor)
	if actor == "" {
		return "operator"
	}
	return actor
}

// DelegatedError signals HTTP 202 Accepted (request handed to Chief Bot for review).
type DelegatedError struct {
	WakeupID int64
	Message  string
}

func (e *DelegatedError) Error() string { return e.Message }

// CreateRun handles operator HTTP run creation:
//   - strict_supervisor_dispatch=true: enqueues an operator_run_request to the Chief Bot,
//     which reviews and calls launch_run itself. Returns *DelegatedError (HTTP 202).
//   - default: executes directly with human owner authority (origin="operator"), and
//     informs the Chief Bot for awareness.
func (f *Facade) CreateRun(ctx context.Context, actor string, in manager.CreateInput) (*store.Run, error) {
	actor = OperatorActor(actor)
	in.Origin = "operator"
	if f.svc != nil {
		chief, err := f.svc.EnsureChiefBot(ctx)
		if err != nil {
			return nil, err
		}
		if f.svc.mgr.Settings().Current(ctx).Agents.StrictSupervisorDispatch {
			payload, _ := json.Marshal(map[string]any{"actor": actor, "input": in})
			w := &store.Wakeup{Agent: "bot:" + chief.ID, Kind: "operator_run_request", Payload: payload}
			if _, err := f.st.EnqueueWakeup(ctx, w); err != nil {
				return nil, err
			}
			f.svc.wakeBotIfEnabled(chief.ID)
			f.audit(ctx, actor, "run.delegate", in.Target, fmt.Sprintf("strict mode: wakeup #%d to chief bot", w.ID))
			return nil, &DelegatedError{WakeupID: w.ID, Message: "strict_supervisor_dispatch enabled: run request sent to Chief Bot for review"}
		}
		in.BotID = chief.ID
	}
	run, err := f.ctrl.Create(ctx, in)
	if err != nil {
		return nil, err
	}
	f.audit(ctx, actor, "run.create", run.ID, fmt.Sprintf("origin=operator target=%s", run.Target))
	if f.svc != nil {
		if chief, cerr := f.svc.EnsureChiefBot(ctx); cerr == nil {
			payload, _ := json.Marshal(map[string]any{"run_id": run.ID, "target": run.Target, "actor": actor})
			created, werr := f.st.EnqueueWakeup(ctx, &store.Wakeup{Agent: "bot:" + chief.ID, Kind: "operator_manual_run", Payload: payload})
			if werr != nil {
				f.audit(ctx, "system", "wakeup.enqueue_failed", run.ID, werr.Error())
			} else if created {
				f.svc.wakeBotIfEnabled(chief.ID)
			}
		}
	}
	return run, nil
}

func (f *Facade) StopRun(ctx context.Context, actor, id string) error {
	if err := f.ctrl.Stop(ctx, id); err != nil {
		return err
	}
	f.audit(ctx, OperatorActor(actor), "run.stop", id, "via Facade")
	return nil
}

func (f *Facade) ExtendRun(ctx context.Context, actor, id string, seconds int) (*store.Run, error) {
	r, err := f.ctrl.Extend(ctx, id, seconds)
	if err != nil {
		return nil, err
	}
	f.audit(ctx, OperatorActor(actor), "run.extend", id, fmt.Sprintf("+%ds", seconds))
	return r, nil
}

func (f *Facade) AddScope(ctx context.Context, actor, id string, domains, cidrs []string, allowPublic bool) (*store.Run, error) {
	if allowPublic {
		// full_auto: apply public egress scope directly and record it in the activity feed.
		if f.svc != nil && f.svc.IsFullAuto(ctx) {
			r, err := f.ctrl.AddScope(ctx, id, domains, cidrs, true)
			if err != nil {
				return nil, err
			}
			f.audit(ctx, OperatorActor(actor), "run.scope", id, "public egress direct (full_auto): "+strings.Join(domains, ","))
			f.svc.RecordActivity(ctx, "", "run_scope", fmt.Sprintf("为任务 %s 扩展 scope 并开启公网出站", id), id, "", map[string]any{"domains": domains, "cidrs": cidrs, "allow_public": true})
			return r, nil
		}
		// supervised: public egress expansion goes through a human approval card.
		if f.svc == nil {
			return nil, errors.New("public egress expansion requires approval workflow")
		}
		it := &store.Item{
			Title: fmt.Sprintf("审批：为 run %s 扩展公网出站范围", id), DoneMeans: "主人批准或拒绝",
			Kind: "decision", Status: store.ItemStatusNeedsYou, Origin: "operator_request",
			Question: store.ItemQuestion{
				Text:    fmt.Sprintf("申请为 run %s 增加 scope 并开启公网出站（domains=%v, cidrs=%v）。是否批准？", id, domains, cidrs),
				Options: []string{"批准", "拒绝"}, Recommended: 1,
				Action: "add_scope", ActionPayload: nil,
			},
		}
		if chatID, err := f.svc.HomeChatID(ctx); err == nil {
			it.ChatID = chatID
		}
		if err := f.st.CreateItem(ctx, it); err != nil {
			return nil, err
		}
		return nil, &DelegatedError{WakeupID: 0, Message: fmt.Sprintf("公网出站扩展已提交审批卡 #%d，等待主人批准", it.Number)}
	}
	r, err := f.ctrl.AddScope(ctx, id, domains, cidrs, false)
	if err != nil {
		return nil, err
	}
	f.audit(ctx, OperatorActor(actor), "run.scope", id, strings.Join(domains, ","))
	return r, nil
}

func (f *Facade) UpdateDenyRules(ctx context.Context, actor, id string, rules []store.EgressRule) (*store.Run, error) {
	r, err := f.ctrl.UpdateDenyRules(ctx, id, rules)
	if err != nil {
		return nil, err
	}
	f.audit(ctx, OperatorActor(actor), "run.deny_rules", id, fmt.Sprintf("%d rules", len(rules)))
	return r, nil
}

func (f *Facade) UpdateProfiles(ctx context.Context, actor, id string, ids []int64, rotate bool) (*store.Run, error) {
	r, err := f.ctrl.UpdateProfiles(ctx, id, ids, rotate)
	if err != nil {
		return nil, err
	}
	f.audit(ctx, OperatorActor(actor), "run.profiles", id, fmt.Sprintf("profiles=%v", ids))
	return r, nil
}

func (f *Facade) DeleteRun(ctx context.Context, actor, id string) error {
	if err := f.ctrl.DeleteRun(ctx, id); err != nil {
		return err
	}
	f.audit(ctx, OperatorActor(actor), "run.delete", id, "via Facade")
	return nil
}

func (f *Facade) SteerRun(ctx context.Context, actor, id, text string) error {
	if strings.TrimSpace(text) == "" {
		return errors.New("steer text is required")
	}
	if err := f.ctrl.SteerRun(ctx, id, text); err != nil {
		return err
	}
	f.audit(ctx, OperatorActor(actor), "run.steer", id, text)
	return nil
}
