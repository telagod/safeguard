package server

import (
	"context"
	"crypto/sha256"
	"encoding/csv"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"log"
	"net/http"
	"strconv"
	"strings"
	"time"

	"github.com/telagod/safeguard/db"
)

const (
	maxOperationItems         = 10000
	operationUndoWindow       = 24 * time.Hour
	conversationTrashRetain   = 30 * 24 * time.Hour
	findingTrashRetain        = 30 * 24 * time.Hour
	operationPreviewDetailCap = 400
)

// operationScope selects targets either by explicit ids or by a server-side
// filter (the "select all matching" mode).
type operationScope struct {
	Mode     string          `json:"mode"`
	IDs      []string        `json:"ids,omitempty"`
	Filter   json.RawMessage `json:"filter,omitempty"`
	Excluded []string        `json:"excluded,omitempty"`
}

type operationRequest struct {
	Entity         string         `json:"entity"`
	Action         string         `json:"action"`
	Scope          operationScope `json:"scope"`
	Params         map[string]any `json:"params,omitempty"`
	IdempotencyKey string         `json:"idempotency_key,omitempty"`
	DryRun         bool           `json:"dry_run,omitempty"`
	PlanToken      string         `json:"plan_token,omitempty"`
}

type operationTarget struct {
	ID    string `json:"id"`
	Label string `json:"label"`
}

type operationSkip struct {
	ID     string `json:"id"`
	Label  string `json:"label"`
	Reason string `json:"reason"`
}

type operationSample struct {
	ID     string `json:"id"`
	Label  string `json:"label"`
	Before any    `json:"before,omitempty"`
	After  any    `json:"after,omitempty"`
}

type operationPreview struct {
	Entity      string            `json:"entity"`
	Action      string            `json:"action"`
	Label       string            `json:"label"`
	Matched     int               `json:"matched"`
	Eligible    int               `json:"eligible"`
	Skipped     []operationSkip   `json:"skipped"`
	Impact      map[string]any    `json:"impact"`
	Sample      []operationSample `json:"sample"`
	Warnings    []string          `json:"warnings"`
	Risk        string            `json:"risk"`
	Reversible  bool              `json:"reversible"`
	Destructive bool              `json:"destructive"`
	ScopeHash   string            `json:"scope_hash"`
	Sampled     bool              `json:"sampled,omitempty"`
}

type operationOutcome struct {
	Status  string         `json:"status"` // succeeded | failed | skipped
	Error   string         `json:"error,omitempty"`
	Before  any            `json:"before,omitempty"`
	After   any            `json:"after,omitempty"`
	Receipt map[string]any `json:"receipt,omitempty"`
}

type operationDef struct {
	Entity      string
	Action      string
	Label       string
	Risk        string
	Reversible  bool
	Destructive bool
	Resolve     func(ctx context.Context, scope operationScope, params map[string]any) ([]operationTarget, error)
	Check       func(ctx context.Context, target operationTarget, params map[string]any) (skip string, before any, after any)
	Run         func(ctx context.Context, target operationTarget, params map[string]any) operationOutcome
	Undo        func(ctx context.Context, item *db.BatchOperationItem) error
	Impact      func(ctx context.Context, targets []operationTarget, params map[string]any) map[string]any
}

func operationKey(entity, action string) string { return entity + "." + action }

func (s *Server) operationDefs() map[string]operationDef {
	defs := map[string]operationDef{}
	for _, def := range s.operationDefList() {
		defs[operationKey(def.Entity, def.Action)] = def
	}
	return defs
}

func (s *Server) operationDef(entity, action string) (operationDef, bool) {
	def, ok := s.operationDefs()[operationKey(entity, action)]
	return def, ok
}

func operationScopeHash(req operationRequest) string {
	raw, _ := json.Marshal(struct {
		Entity string         `json:"entity"`
		Action string         `json:"action"`
		Scope  operationScope `json:"scope"`
		Params map[string]any `json:"params"`
	}{req.Entity, req.Action, req.Scope, req.Params})
	sum := sha256.Sum256(raw)
	return hex.EncodeToString(sum[:])
}

func jsonRaw(v any) json.RawMessage {
	if v == nil {
		return nil
	}
	raw, err := json.Marshal(v)
	if err != nil {
		return nil
	}
	return raw
}

func decodeRawObject(raw json.RawMessage, out any) error {
	if len(raw) == 0 {
		return nil
	}
	return json.Unmarshal(raw, out)
}

func parseOperationIDs(ids []string) ([]int64, error) {
	out := make([]int64, 0, len(ids))
	seen := map[int64]bool{}
	for _, raw := range ids {
		n, err := strconv.ParseInt(strings.TrimSpace(raw), 10, 64)
		if err != nil || n <= 0 {
			return nil, fmt.Errorf("invalid id %q", raw)
		}
		if !seen[n] {
			seen[n] = true
			out = append(out, n)
		}
	}
	return out, nil
}

func (s *Server) resolveOperationTargets(ctx context.Context, entity string, scope operationScope, params map[string]any) ([]operationTarget, error) {
	mode := scope.Mode
	if mode == "" {
		if len(scope.IDs) > 0 {
			mode = "ids"
		} else {
			mode = "filter"
		}
	}
	var targets []operationTarget
	var err error
	if mode == "ids" {
		targets, err = s.resolveOperationTargetsByIDs(ctx, entity, scope.IDs, params)
	} else {
		targets, err = s.resolveOperationTargetsByFilter(ctx, entity, scope.Filter, params)
	}
	if err != nil {
		return nil, err
	}
	if len(scope.Excluded) > 0 {
		excluded := map[string]bool{}
		for _, id := range scope.Excluded {
			excluded[strings.TrimSpace(id)] = true
		}
		filtered := targets[:0]
		for _, t := range targets {
			if !excluded[t.ID] {
				filtered = append(filtered, t)
			}
		}
		targets = filtered
	}
	if len(targets) > maxOperationItems {
		return nil, fmt.Errorf("selection has %d items; narrow the filter to at most %d", len(targets), maxOperationItems)
	}
	return targets, nil
}

func (s *Server) resolveOperationTargetsByIDs(ctx context.Context, entity string, ids []string, params map[string]any) ([]operationTarget, error) {
	numeric, err := parseOperationIDs(ids)
	if err != nil {
		return nil, err
	}
	if len(numeric) == 0 {
		return nil, errors.New("no ids selected")
	}
	switch entity {
	case "tasks":
		tasks, err := s.m.pg.ListTasks()
		if err != nil {
			return nil, err
		}
		byID := map[int64]*db.Task{}
		for _, t := range tasks {
			byID[t.ID] = t
		}
		out := make([]operationTarget, 0, len(numeric))
		for _, id := range numeric {
			label := fmt.Sprintf("#%d", id)
			if t := byID[id]; t != nil {
				label = taskOperationLabel(t)
			}
			out = append(out, operationTarget{ID: strconv.FormatInt(id, 10), Label: label})
		}
		return out, nil
	case "findings":
		rows, err := s.m.pg.GetFindingsByIDs(numeric, true)
		if err != nil {
			return nil, err
		}
		byID := map[int64]*db.DBFinding{}
		for _, f := range rows {
			byID[f.ID] = f
		}
		out := make([]operationTarget, 0, len(numeric))
		for _, id := range numeric {
			label := fmt.Sprintf("#%d", id)
			if f := byID[id]; f != nil {
				label = findingOperationLabel(f)
			}
			out = append(out, operationTarget{ID: strconv.FormatInt(id, 10), Label: label})
		}
		return out, nil
	case "assets":
		rows, err := s.m.Assets().GetByIDs(numeric)
		if err != nil {
			return nil, err
		}
		byID := map[int64]*db.Asset{}
		for _, a := range rows {
			byID[a.ID] = a
		}
		out := make([]operationTarget, 0, len(numeric))
		for _, id := range numeric {
			label := fmt.Sprintf("#%d", id)
			if a := byID[id]; a != nil {
				label = assetOperationLabel(a)
			}
			out = append(out, operationTarget{ID: strconv.FormatInt(id, 10), Label: label})
		}
		return out, nil
	case "conversations":
		rows, err := s.m.pg.GetConversationsByIDs(numeric)
		if err != nil {
			return nil, err
		}
		byID := map[int64]*db.Conversation{}
		for _, c := range rows {
			byID[c.ID] = c
		}
		out := make([]operationTarget, 0, len(numeric))
		for _, id := range numeric {
			label := fmt.Sprintf("#%d", id)
			if c := byID[id]; c != nil {
				label = conversationOperationLabel(c)
			}
			out = append(out, operationTarget{ID: strconv.FormatInt(id, 10), Label: label})
		}
		return out, nil
	case "archives":
		out := make([]operationTarget, 0, len(numeric))
		for _, id := range numeric {
			label := fmt.Sprintf("Archive #%d", id)
			if a, err := s.m.pg.GetTaskArchive(id); err == nil && a != nil {
				label = fmt.Sprintf("%s (#%d)", firstNonEmptyStr(a.TaskName, a.TaskDescription, strconv.FormatInt(a.TaskID, 10)), a.TaskID)
			}
			out = append(out, operationTarget{ID: strconv.FormatInt(id, 10), Label: label})
		}
		return out, nil
	case "intents":
		taskID, _ := filterInt64Param(params["task_id"])
		t, ok := s.m.Task(strconv.FormatInt(taskID, 10))
		if !ok {
			return nil, errors.New("task not found")
		}
		out := make([]operationTarget, 0, len(numeric))
		for _, id := range numeric {
			label := fmt.Sprintf("Intent #%d", id)
			if node, err := t.Store.GetNode(id); err == nil && node != nil {
				label = firstNonEmptyStr(intentLabelFromNode(node), label)
			}
			out = append(out, operationTarget{ID: strconv.FormatInt(id, 10), Label: label})
		}
		return out, nil
	default:
		return nil, fmt.Errorf("unsupported entity %q", entity)
	}
}

func (s *Server) resolveOperationTargetsByFilter(ctx context.Context, entity string, raw json.RawMessage, params map[string]any) ([]operationTarget, error) {
	switch entity {
	case "tasks":
		var f struct {
			Status     string   `json:"status"`
			CategoryID *int64   `json:"category_id"`
			CompanyID  *int64   `json:"company_id"`
			Query      string   `json:"query"`
			Pinned     *bool    `json:"pinned"`
			Queued     *bool    `json:"queued"`
			IDs        []string `json:"ids"`
		}
		if err := decodeRawObject(raw, &f); err != nil {
			return nil, err
		}
		tasks, err := s.m.pg.ListTasks()
		if err != nil {
			return nil, err
		}
		q := strings.ToLower(strings.TrimSpace(f.Query))
		out := []operationTarget{}
		for _, t := range tasks {
			if f.Status != "" && f.Status != "all" && t.Status != f.Status {
				continue
			}
			if f.CategoryID != nil && (t.CategoryID == nil || *t.CategoryID != *f.CategoryID) {
				continue
			}
			if f.CompanyID != nil {
				found := false
				for _, cid := range t.CompanyIDs {
					if cid == *f.CompanyID {
						found = true
						break
					}
				}
				if !found {
					continue
				}
			}
			if f.Pinned != nil && t.Pinned != *f.Pinned {
				continue
			}
			if f.Queued != nil && t.Queued != *f.Queued {
				continue
			}
			if q != "" && !strings.Contains(strings.ToLower(t.Name+" "+t.Description+" "+t.Goal+" "+strconv.FormatInt(t.ID, 10)), q) {
				continue
			}
			out = append(out, operationTarget{ID: strconv.FormatInt(t.ID, 10), Label: taskOperationLabel(t)})
		}
		return out, nil
	case "findings":
		var f db.FindingFilter
		if err := decodeRawObject(raw, &f); err != nil {
			return nil, err
		}
		rows, err := s.m.pg.ListFindingsFiltered(f, maxOperationItems+1)
		if err != nil {
			return nil, err
		}
		out := make([]operationTarget, 0, len(rows))
		for _, row := range rows {
			out = append(out, operationTarget{ID: strconv.FormatInt(row.ID, 10), Label: findingOperationLabel(row)})
		}
		return out, nil
	case "assets":
		var f map[string]any
		if err := decodeRawObject(raw, &f); err != nil {
			return nil, err
		}
		ids, err := s.m.Assets().ResolveIDs(f, maxOperationItems+1)
		if err != nil {
			return nil, err
		}
		return s.resolveOperationTargetsByIDs(ctx, "assets", int64Strings(ids), params)
	case "conversations":
		var f db.ConversationFilter
		if err := decodeRawObject(raw, &f); err != nil {
			return nil, err
		}
		if f.View == "" {
			f.View = "active"
		}
		ids, err := s.m.pg.ListConversationIDs(f, maxOperationItems+1)
		if err != nil {
			return nil, err
		}
		return s.resolveOperationTargetsByIDs(ctx, "conversations", int64Strings(ids), params)
	case "intents":
		taskID, _ := filterInt64Param(params["task_id"])
		t, ok := s.m.Task(strconv.FormatInt(taskID, 10))
		if !ok {
			return nil, errors.New("task not found")
		}
		var f struct {
			State string `json:"state"`
		}
		if err := decodeRawObject(raw, &f); err != nil {
			return nil, err
		}
		nodes, err := t.Store.ListByKind(db.KindIntent, maxOperationItems+1)
		if err != nil {
			return nil, err
		}
		out := []operationTarget{}
		for _, n := range nodes {
			if f.State != "" && f.State != "all" && n.State != f.State {
				continue
			}
			out = append(out, operationTarget{ID: strconv.FormatInt(n.ID, 10), Label: intentLabelFromNode(n)})
		}
		return out, nil
	default:
		return nil, fmt.Errorf("filter mode is not supported for %q; pass ids", entity)
	}
}

func int64Strings(ids []int64) []string {
	out := make([]string, len(ids))
	for i, id := range ids {
		out[i] = strconv.FormatInt(id, 10)
	}
	return out
}

func filterInt64Param(v any) (int64, bool) {
	switch t := v.(type) {
	case float64:
		return int64(t), true
	case int64:
		return t, true
	case int:
		return int64(t), true
	case json.Number:
		n, err := t.Int64()
		return n, err == nil
	case string:
		n, err := strconv.ParseInt(strings.TrimSpace(t), 10, 64)
		return n, err == nil
	}
	return 0, false
}

func taskOperationLabel(t *db.Task) string {
	return firstNonEmptyStr(t.Name, t.Description, fmt.Sprintf("#%d", t.ID))
}

func findingOperationLabel(f *db.DBFinding) string {
	return firstNonEmptyStr(f.Name, f.VulnClass, fmt.Sprintf("Finding #%d", f.ID))
}

func assetOperationLabel(a *db.Asset) string {
	return firstNonEmptyStr(a.URL, a.Domain, a.IP, a.AppName, fmt.Sprintf("Asset #%d", a.ID))
}

func conversationOperationLabel(c *db.Conversation) string {
	return firstNonEmptyStr(c.Title, fmt.Sprintf("Conversation #%d", c.ID))
}

func (s *Server) buildOperationPreview(ctx context.Context, req operationRequest) (*operationPreview, error) {
	def, ok := s.operationDef(req.Entity, req.Action)
	if !ok {
		return nil, fmt.Errorf("unknown operation %s.%s", req.Entity, req.Action)
	}
	targets, err := s.resolveOperationTargets(ctx, req.Entity, req.Scope, req.Params)
	if err != nil {
		return nil, err
	}
	preview := &operationPreview{
		Entity:      req.Entity,
		Action:      req.Action,
		Label:       def.Label,
		Matched:     len(targets),
		Skipped:     []operationSkip{},
		Impact:      map[string]any{},
		Sample:      []operationSample{},
		Warnings:    []string{},
		Risk:        def.Risk,
		Reversible:  def.Reversible,
		Destructive: def.Destructive,
		ScopeHash:   operationScopeHash(req),
	}
	detailTargets := targets
	if len(detailTargets) > operationPreviewDetailCap {
		preview.Sampled = true
		preview.Warnings = append(preview.Warnings, fmt.Sprintf("preview sampled the first %d of %d items; execution re-checks every item", operationPreviewDetailCap, len(detailTargets)))
		detailTargets = detailTargets[:operationPreviewDetailCap]
	}
	for _, t := range detailTargets {
		if def.Check == nil {
			preview.Eligible++
			if len(preview.Sample) < 8 {
				preview.Sample = append(preview.Sample, operationSample{ID: t.ID, Label: t.Label})
			}
			continue
		}
		skip, before, after := def.Check(ctx, t, req.Params)
		if skip != "" {
			preview.Skipped = append(preview.Skipped, operationSkip{ID: t.ID, Label: t.Label, Reason: skip})
			continue
		}
		preview.Eligible++
		if len(preview.Sample) < 8 {
			preview.Sample = append(preview.Sample, operationSample{ID: t.ID, Label: t.Label, Before: before, After: after})
		}
	}
	if preview.Sampled {
		preview.Eligible = len(targets) - len(preview.Skipped)
	}
	if def.Impact != nil {
		preview.Impact = def.Impact(ctx, targets, req.Params)
	}
	return preview, nil
}

func (s *Server) operationsPreview(w http.ResponseWriter, r *http.Request) {
	var req operationRequest
	if err := decode(w, r, &req); err != nil {
		writeErr(w, 400, err.Error())
		return
	}
	preview, err := s.buildOperationPreview(r.Context(), req)
	if err != nil {
		writeErr(w, 400, err.Error())
		return
	}
	writeJSON(w, 200, preview)
}

func (s *Server) operationsCreate(w http.ResponseWriter, r *http.Request) {
	var req operationRequest
	if err := decode(w, r, &req); err != nil {
		writeErr(w, 400, err.Error())
		return
	}
	if req.DryRun {
		preview, err := s.buildOperationPreview(r.Context(), req)
		if err != nil {
			writeErr(w, 400, err.Error())
			return
		}
		writeJSON(w, 200, preview)
		return
	}
	op, err := s.createOperation(r.Context(), s.approver(r), req)
	if err != nil {
		writeErr(w, 400, err.Error())
		return
	}
	writeJSON(w, http.StatusAccepted, map[string]any{"operation": op})
}

func (s *Server) createOperation(ctx context.Context, actor string, req operationRequest) (*db.BatchOperation, error) {
	def, ok := s.operationDef(req.Entity, req.Action)
	if !ok {
		return nil, fmt.Errorf("unknown operation %s.%s", req.Entity, req.Action)
	}
	if actor == "" {
		actor = "operator"
	}
	if req.Params == nil {
		req.Params = map[string]any{}
	}
	if _, ok := req.Params["_actor"]; !ok {
		req.Params["_actor"] = actor
	}
	if req.IdempotencyKey != "" {
		if existing, err := s.m.pg.GetBatchOperationByIdempotency(actor, req.IdempotencyKey); err == nil && existing != nil {
			return existing, nil
		}
	}
	targets, err := s.resolveOperationTargets(ctx, req.Entity, req.Scope, req.Params)
	if err != nil {
		return nil, err
	}
	if len(targets) == 0 {
		return nil, errors.New("no targets matched the selection")
	}
	scopeRaw, _ := json.Marshal(req.Scope)
	paramsRaw, _ := json.Marshal(req.Params)
	op, err := s.m.pg.CreateBatchOperation(&db.BatchOperation{
		Actor:          actor,
		Entity:         req.Entity,
		Action:         req.Action,
		Scope:          scopeRaw,
		Params:         paramsRaw,
		IdempotencyKey: req.IdempotencyKey,
		Total:          len(targets),
		Undoable:       def.Reversible,
	})
	if err != nil {
		return nil, err
	}
	if op.Status != "queued" {
		return op, nil // idempotent replay of an existing operation
	}
	items := make([]db.BatchOperationItem, len(targets))
	for i, t := range targets {
		items[i] = db.BatchOperationItem{EntityID: t.ID, EntityLabel: t.Label}
	}
	if err := s.m.pg.AddBatchOperationItems(op.ID, items); err != nil {
		return nil, err
	}
	s.startOperation(op.ID)
	return op, nil
}

func (s *Server) startOperation(opID int64) {
	ctx, cancel := context.WithCancel(s.ctx)
	s.opMu.Lock()
	if s.opCancel == nil {
		s.opCancel = map[int64]context.CancelFunc{}
	}
	s.opCancel[opID] = cancel
	s.opMu.Unlock()
	s.opWG.Add(1)
	go func() {
		defer s.opWG.Done()
		defer func() {
			cancel()
			s.opMu.Lock()
			delete(s.opCancel, opID)
			s.opMu.Unlock()
		}()
		s.runOperation(ctx, opID)
	}()
}

func (s *Server) runOperation(ctx context.Context, opID int64) {
	op, err := s.m.pg.GetBatchOperation(opID)
	if err != nil || op == nil {
		return
	}
	def, ok := s.operationDef(op.Entity, op.Action)
	if !ok {
		_ = s.m.pg.FinishBatchOperation(opID, "failed", "unknown operation", nil, false, nil)
		return
	}
	var params map[string]any
	_ = decodeRawObject(op.Params, &params)
	_ = s.m.pg.MarkBatchOperationRunning(opID)
	items, err := s.m.pg.ListBatchOperationItems(opID, "", 0, maxOperationItems)
	if err != nil {
		_ = s.m.pg.FinishBatchOperation(opID, "failed", err.Error(), nil, false, nil)
		return
	}
	done, succeeded, failed, skipped := 0, 0, 0, 0
	for _, item := range items {
		if item.Status != "pending" {
			done++
			switch item.Status {
			case "succeeded":
				succeeded++
			case "failed":
				failed++
			case "skipped":
				skipped++
			}
			continue
		}
		if ctx.Err() != nil {
			_ = s.m.pg.UpdateBatchOperationProgress(opID, done, succeeded, failed, skipped)
			_ = s.m.pg.FinishBatchOperation(opID, "cancelled", "cancelled by operator", nil, false, nil)
			return
		}
		target := operationTarget{ID: item.EntityID, Label: item.EntityLabel}
		var outcome operationOutcome
		var checkBefore, checkAfter any
		if def.Check != nil {
			skip, before, after := def.Check(ctx, target, params)
			checkBefore, checkAfter = before, after
			if skip != "" {
				outcome = operationOutcome{Status: "skipped", Error: skip, Before: before, After: after}
			}
		}
		if outcome.Status == "" {
			if def.Run == nil {
				outcome = operationOutcome{Status: "failed", Error: "action is not executable"}
			} else {
				outcome = def.Run(ctx, target, params)
				if outcome.Before == nil {
					outcome.Before = checkBefore
				}
				if outcome.After == nil {
					outcome.After = checkAfter
				}
			}
		}
		_ = s.m.pg.UpdateBatchOperationItem(item.ID, outcome.Status, outcome.Error, jsonRaw(outcome.Before), jsonRaw(outcome.After), jsonRaw(outcome.Receipt))
		done++
		switch outcome.Status {
		case "succeeded":
			succeeded++
		case "failed":
			failed++
		case "skipped":
			skipped++
		}
		if done%10 == 0 || done == len(items) {
			_ = s.m.pg.UpdateBatchOperationProgress(opID, done, succeeded, failed, skipped)
		}
	}
	status := "completed"
	if failed > 0 && succeeded > 0 {
		status = "partial"
	} else if failed > 0 && succeeded == 0 {
		status = "failed"
	}
	summary, _ := json.Marshal(map[string]any{
		"total": len(items), "succeeded": succeeded, "failed": failed, "skipped": skipped,
	})
	var undoDeadline *time.Time
	if def.Reversible && succeeded > 0 {
		t := time.Now().Add(operationUndoWindow)
		undoDeadline = &t
	}
	_ = s.m.pg.FinishBatchOperation(opID, status, "", summary, def.Reversible && succeeded > 0, undoDeadline)
}

func (s *Server) operationsList(w http.ResponseWriter, r *http.Request) {
	limit := atoiDefault(r.URL.Query().Get("limit"), 30)
	before := int64(atoiDefault(r.URL.Query().Get("before"), 0))
	ops, err := s.m.pg.ListBatchOperations(limit, before)
	if err != nil {
		writeErr(w, 500, err.Error())
		return
	}
	writeJSON(w, 200, map[string]any{"items": ops})
}

func (s *Server) operationGet(w http.ResponseWriter, r *http.Request) {
	id, ok := pathInt(r, "id")
	if !ok {
		writeErr(w, 400, "bad operation id")
		return
	}
	op, err := s.m.pg.GetBatchOperation(id)
	if err != nil {
		writeErr(w, 500, err.Error())
		return
	}
	if op == nil {
		writeErr(w, 404, "operation not found")
		return
	}
	writeJSON(w, 200, op)
}

func (s *Server) operationItems(w http.ResponseWriter, r *http.Request) {
	id, ok := pathInt(r, "id")
	if !ok {
		writeErr(w, 400, "bad operation id")
		return
	}
	q := r.URL.Query()
	limit := atoiDefault(q.Get("limit"), 100)
	before := int64(atoiDefault(q.Get("before"), 0))
	items, err := s.m.pg.ListBatchOperationItems(id, q.Get("status"), before, limit)
	if err != nil {
		writeErr(w, 500, err.Error())
		return
	}
	writeJSON(w, 200, map[string]any{"items": items})
}

func (s *Server) operationRetryFailed(w http.ResponseWriter, r *http.Request) {
	id, ok := pathInt(r, "id")
	if !ok {
		writeErr(w, 400, "bad operation id")
		return
	}
	op, err := s.m.pg.GetBatchOperation(id)
	if err != nil || op == nil {
		writeErr(w, 404, "operation not found")
		return
	}
	if op.Status == "running" || op.Status == "queued" {
		writeErr(w, 409, "operation is still running")
		return
	}
	n, err := s.m.pg.ResetFailedBatchOperationItems(id)
	if err != nil {
		writeErr(w, 500, err.Error())
		return
	}
	if n == 0 {
		writeJSON(w, 200, map[string]any{"retried": 0, "operation": op})
		return
	}
	if err := s.m.pg.ResetBatchOperationForRetry(id, int(n)); err != nil {
		writeErr(w, 500, err.Error())
		return
	}
	s.startOperation(id)
	updated, _ := s.m.pg.GetBatchOperation(id)
	writeJSON(w, 202, map[string]any{"retried": n, "operation": updated})
}

func (s *Server) operationCancel(w http.ResponseWriter, r *http.Request) {
	id, ok := pathInt(r, "id")
	if !ok {
		writeErr(w, 400, "bad operation id")
		return
	}
	s.opMu.Lock()
	cancel := s.opCancel[id]
	s.opMu.Unlock()
	if cancel == nil {
		writeJSON(w, 200, map[string]any{"status": "not_running"})
		return
	}
	cancel()
	writeJSON(w, 200, map[string]any{"status": "cancelling"})
}

func (s *Server) operationUndo(w http.ResponseWriter, r *http.Request) {
	id, ok := pathInt(r, "id")
	if !ok {
		writeErr(w, 400, "bad operation id")
		return
	}
	op, err := s.m.pg.GetBatchOperation(id)
	if err != nil {
		writeErr(w, 500, err.Error())
		return
	}
	if op == nil {
		writeErr(w, 404, "operation not found")
		return
	}
	if !op.Undoable {
		writeErr(w, 409, "this operation cannot be undone")
		return
	}
	if op.UndoneAt != nil {
		writeErr(w, 409, "operation was already undone")
		return
	}
	if op.UndoDeadline != nil && time.Now().After(*op.UndoDeadline) {
		writeErr(w, 409, "undo window has expired")
		return
	}
	def, ok := s.operationDef(op.Entity, op.Action)
	if !ok || def.Undo == nil {
		writeErr(w, 409, "undo is not available for this action")
		return
	}
	items, err := s.m.pg.ListBatchOperationItems(id, "succeeded", 0, maxOperationItems)
	if err != nil {
		writeErr(w, 500, err.Error())
		return
	}
	undone, failed := 0, 0
	var failures []string
	for _, item := range items {
		if err := def.Undo(r.Context(), item); err != nil {
			failed++
			if len(failures) < 5 {
				failures = append(failures, fmt.Sprintf("#%s: %v", item.EntityID, err))
			}
			continue
		}
		undone++
	}
	if failed == 0 {
		_ = s.m.pg.MarkBatchOperationItemsUndone(id)
		_ = s.m.pg.MarkBatchOperationUndone(id)
	}
	writeJSON(w, 200, map[string]any{"undone": undone, "failed": failed, "errors": failures})
}

func (s *Server) operationExport(w http.ResponseWriter, r *http.Request) {
	id, ok := pathInt(r, "id")
	if !ok {
		writeErr(w, 400, "bad operation id")
		return
	}
	op, err := s.m.pg.GetBatchOperation(id)
	if err != nil || op == nil {
		writeErr(w, 404, "operation not found")
		return
	}
	items, err := s.m.pg.ListBatchOperationItems(id, r.URL.Query().Get("status"), 0, maxOperationItems)
	if err != nil {
		writeErr(w, 500, err.Error())
		return
	}
	w.Header().Set("Content-Type", "text/csv; charset=utf-8")
	w.Header().Set("Content-Disposition", fmt.Sprintf(`attachment; filename="operation-%d.csv"`, id))
	cw := csv.NewWriter(w)
	_ = cw.Write([]string{"id", "entity_id", "label", "status", "error", "before", "after", "receipt"})
	for _, it := range items {
		_ = cw.Write([]string{
			strconv.FormatInt(it.ID, 10), it.EntityID, it.EntityLabel, it.Status, it.Error,
			string(it.Before), string(it.After), string(it.Receipt),
		})
	}
	cw.Flush()
}

func (s *Server) operationsActions(w http.ResponseWriter, r *http.Request) {
	defs := s.operationDefs()
	out := make([]map[string]any, 0, len(defs))
	for _, def := range defs {
		out = append(out, map[string]any{
			"entity": def.Entity, "action": def.Action, "key": operationKey(def.Entity, def.Action),
			"label": def.Label, "risk": def.Risk, "reversible": def.Reversible, "destructive": def.Destructive,
		})
	}
	writeJSON(w, 200, map[string]any{"actions": out})
}

func (s *Server) selectionResolve(w http.ResponseWriter, r *http.Request) {
	var req struct {
		Entity string          `json:"entity"`
		Filter json.RawMessage `json:"filter"`
		Params map[string]any  `json:"params"`
	}
	if err := decode(w, r, &req); err != nil {
		writeErr(w, 400, err.Error())
		return
	}
	targets, err := s.resolveOperationTargetsByFilter(r.Context(), req.Entity, req.Filter, req.Params)
	if err != nil {
		writeErr(w, 400, err.Error())
		return
	}
	ids := make([]string, 0, len(targets))
	for _, t := range targets {
		ids = append(ids, t.ID)
	}
	writeJSON(w, 200, map[string]any{"total": len(targets), "ids": ids, "truncated": len(targets) >= maxOperationItems})
}

// startOperationWorker recovers interrupted operations and starts the periodic
// trash purge loop. Called from New alongside the task archive worker.
func (s *Server) startOperationWorker() {
	if s.m == nil || s.m.pg == nil || s.ctx.Err() != nil || !s.ownsDispatch() {
		return
	}
	if err := s.m.pg.RecoverInterruptedBatchOperations(); err != nil {
		log.Printf("[operations] recovery failed: %v", err)
	}
	s.opWG.Add(1)
	go func() {
		defer s.opWG.Done()
		ticker := time.NewTicker(10 * time.Minute)
		defer ticker.Stop()
		s.purgeExpiredTrash()
		for {
			select {
			case <-s.ctx.Done():
				return
			case <-ticker.C:
				s.purgeExpiredTrash()
			}
		}
	}()
}

func (s *Server) purgeExpiredTrash() {
	now := time.Now()
	if ids, err := s.m.pg.PurgeExpiredConversations(now); err != nil {
		log.Printf("[trash] conversation scan: %v", err)
	} else if len(ids) > 0 {
		if purged, err := s.m.pg.PurgeConversations(ids); err != nil {
			log.Printf("[trash] conversation purge: %v", err)
		} else {
			for _, id := range purged {
				s.removeConversationSpill(id)
			}
		}
	}
	if ids, err := s.m.pg.PurgeExpiredFindings(now); err != nil {
		log.Printf("[trash] finding scan: %v", err)
	} else if len(ids) > 0 {
		if _, err := s.m.pg.PurgeFindings(ids); err != nil {
			log.Printf("[trash] finding purge: %v", err)
		}
	}
}

// waitOperations blocks until all background operation goroutines finish (tests/shutdown).
func (s *Server) waitOperations() { s.opWG.Wait() }
