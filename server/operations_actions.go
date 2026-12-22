package server

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"strconv"
	"strings"
	"time"

	"github.com/telagod/safeguard/db"
	"github.com/telagod/safeguard/sidequestion"
)

func opBool(params map[string]any, key string) bool {
	v, ok := params[key]
	if !ok {
		return false
	}
	switch t := v.(type) {
	case bool:
		return t
	case string:
		return t == "1" || strings.EqualFold(t, "true")
	case float64:
		return t != 0
	}
	return false
}

func opString(params map[string]any, key string) string {
	v, ok := params[key]
	if !ok || v == nil {
		return ""
	}
	if s, ok := v.(string); ok {
		return strings.TrimSpace(s)
	}
	return fmt.Sprint(v)
}

func opStringSlice(params map[string]any, key string) []string {
	v, ok := params[key]
	if !ok || v == nil {
		return nil
	}
	switch t := v.(type) {
	case []string:
		return t
	case []any:
		out := make([]string, 0, len(t))
		for _, item := range t {
			if s, ok := item.(string); ok && strings.TrimSpace(s) != "" {
				out = append(out, strings.TrimSpace(s))
			}
		}
		return out
	case string:
		if strings.TrimSpace(t) == "" {
			return nil
		}
		parts := strings.Split(t, ",")
		out := make([]string, 0, len(parts))
		for _, p := range parts {
			if s := strings.TrimSpace(p); s != "" {
				out = append(out, s)
			}
		}
		return out
	}
	return nil
}

func opInt64Slice(params map[string]any, key string) []int64 {
	v, ok := params[key]
	if !ok || v == nil {
		return nil
	}
	arr, ok := v.([]any)
	if !ok {
		if raw, ok := v.([]int64); ok {
			return raw
		}
		return nil
	}
	out := make([]int64, 0, len(arr))
	for _, item := range arr {
		if n, ok := filterInt64Param(item); ok {
			out = append(out, n)
		}
	}
	return out
}

func opInt64Ptr(params map[string]any, key string) *int64 {
	v, ok := params[key]
	if !ok || v == nil {
		return nil
	}
	if n, ok := filterInt64Param(v); ok {
		return &n
	}
	return nil
}

func opBoolPtr(params map[string]any, key string) *bool {
	v, ok := params[key]
	if !ok || v == nil {
		return nil
	}
	if b, ok := v.(bool); ok {
		return &b
	}
	return nil
}

func intentLabelFromNode(n *db.Node) string {
	if n == nil {
		return ""
	}
	var p map[string]any
	if json.Unmarshal(n.Payload, &p) == nil {
		for _, key := range []string{"objective", "summary", "title", "description"} {
			if s, ok := p[key].(string); ok && strings.TrimSpace(s) != "" {
				return strings.TrimSpace(s)
			}
		}
	}
	return fmt.Sprintf("Intent #%d", n.ID)
}

func (s *Server) operationDefList() []operationDef {
	defs := []operationDef{}

	// ---- tasks ----
	defs = append(defs,
		operationDef{
			Entity: "tasks", Action: "pause", Label: "Pause tasks", Risk: "low", Reversible: true,
			Check: func(ctx context.Context, t operationTarget, params map[string]any) (string, any, any) {
				task, ok := s.m.Task(t.ID)
				if !ok {
					return "task not found", nil, nil
				}
				st := task.lifecycleSnapshot()
				before := map[string]any{"status": st.Status, "paused": st.Paused, "queued": st.Queued}
				if s.engine.IsDeleting(task.ID) {
					return "task is being deleted", before, nil
				}
				if isTerminalStatus(st.Status) {
					return "task is already in a terminal state", before, nil
				}
				if st.Paused && !s.engine.StopUnconfirmed(task.ID) {
					return "task is already paused", before, nil
				}
				return "", before, map[string]any{"status": "paused", "paused": true}
			},
			Run: func(ctx context.Context, t operationTarget, params map[string]any) operationOutcome {
				task, ok := s.m.Task(t.ID)
				if !ok {
					return operationOutcome{Status: "failed", Error: "task not found"}
				}
				res, err := s.applyTaskControl(task, "pause")
				if err != nil {
					return operationOutcome{Status: "failed", Error: err.Error(), Receipt: map[string]any{"status": res.Status}}
				}
				return operationOutcome{Status: "succeeded", After: map[string]any{"status": res.Status, "paused": res.Paused, "queued": res.Queued}, Receipt: map[string]any{"status": res.Status}}
			},
			Undo: func(ctx context.Context, item *db.BatchOperationItem) error {
				task, ok := s.m.Task(item.EntityID)
				if !ok {
					return errors.New("task not found")
				}
				_, err := s.applyTaskControl(task, "resume")
				return err
			},
		},
		operationDef{
			Entity: "tasks", Action: "resume", Label: "Resume tasks", Risk: "low", Reversible: true,
			Check: func(ctx context.Context, t operationTarget, params map[string]any) (string, any, any) {
				task, ok := s.m.Task(t.ID)
				if !ok {
					return "task not found", nil, nil
				}
				st := task.lifecycleSnapshot()
				before := map[string]any{"status": st.Status, "paused": st.Paused, "queued": st.Queued}
				if s.engine.IsDeleting(task.ID) {
					return "task is being deleted", before, nil
				}
				if !st.Paused && !st.Queued {
					return "task is not paused", before, nil
				}
				return "", before, map[string]any{"status": "running", "paused": false}
			},
			Run: func(ctx context.Context, t operationTarget, params map[string]any) operationOutcome {
				task, ok := s.m.Task(t.ID)
				if !ok {
					return operationOutcome{Status: "failed", Error: "task not found"}
				}
				res, err := s.applyTaskControl(task, "resume")
				if err != nil {
					return operationOutcome{Status: "failed", Error: err.Error(), Receipt: map[string]any{"status": res.Status}}
				}
				return operationOutcome{Status: "succeeded", After: map[string]any{"status": res.Status, "paused": res.Paused, "queued": res.Queued}, Receipt: map[string]any{"status": res.Status}}
			},
			Undo: func(ctx context.Context, item *db.BatchOperationItem) error {
				task, ok := s.m.Task(item.EntityID)
				if !ok {
					return errors.New("task not found")
				}
				_, err := s.applyTaskControl(task, "pause")
				return err
			},
		},
		operationDef{
			Entity: "tasks", Action: "archive", Label: "Archive tasks", Risk: "medium", Reversible: true,
			Check: func(ctx context.Context, t operationTarget, params map[string]any) (string, any, any) {
				task, ok := s.m.Task(t.ID)
				if !ok {
					return "task not found", nil, nil
				}
				st := task.lifecycleSnapshot()
				before := map[string]any{"status": st.Status, "paused": st.Paused, "queued": st.Queued}
				if st.Queued {
					return "queued tasks must be paused first", before, nil
				}
				if !st.Paused && !isTerminalStatus(st.Status) {
					return "running or unfinished tasks must be paused first", before, nil
				}
				if blocker, err := s.m.pg.TaskArchiveBlocker(taskIDInt(task.ID)); err == nil && blocker > 0 {
					return fmt.Sprintf("blocked by dependent task #%d", blocker), before, nil
				}
				return "", before, map[string]any{"archived": true}
			},
			Run: func(ctx context.Context, t operationTarget, params map[string]any) operationOutcome {
				archive, err := s.m.pg.QueueTaskArchive(taskIDInt(t.ID))
				if err != nil {
					return operationOutcome{Status: "failed", Error: err.Error()}
				}
				s.notifyTaskArchiveWorker()
				return operationOutcome{Status: "succeeded", After: map[string]any{"archive_id": archive.ID, "state": archive.State}, Receipt: map[string]any{"archive_id": archive.ID}}
			},
			Undo: func(ctx context.Context, item *db.BatchOperationItem) error {
				var receipt struct {
					ArchiveID int64 `json:"archive_id"`
				}
				if err := json.Unmarshal(item.Receipt, &receipt); err != nil || receipt.ArchiveID <= 0 {
					return errors.New("archive receipt is missing")
				}
				if _, err := s.m.pg.QueueTaskArchiveRestore(receipt.ArchiveID); err != nil {
					return err
				}
				s.notifyTaskArchiveWorker()
				return nil
			},
		},
		operationDef{
			Entity: "tasks", Action: "delete", Label: "Delete tasks permanently", Risk: "high", Destructive: true,
			Check: func(ctx context.Context, t operationTarget, params map[string]any) (string, any, any) {
				task, ok := s.m.Task(t.ID)
				if !ok {
					return "task not found", nil, nil
				}
				if s.engine.IsDeleting(task.ID) {
					return "task is already being deleted", nil, nil
				}
				st := task.lifecycleSnapshot()
				return "", map[string]any{"status": st.Status, "name": task.Name, "description": task.Description}, map[string]any{"deleted": true}
			},
			Run: func(ctx context.Context, t operationTarget, params map[string]any) operationOutcome {
				opts := DeleteTaskOptions{
					DeleteAssets:     opBool(params, "delete_assets"),
					DeleteTraffic:    opBool(params, "delete_traffic"),
					DeleteFiles:      opBool(params, "delete_files"),
					DeleteFindings:   opBool(params, "delete_findings"),
					DeleteLLMRecords: opBool(params, "delete_llm_records"),
				}
				res, err := s.deleteTaskCore(ctx, t.ID, opts)
				if err != nil {
					return operationOutcome{Status: "failed", Error: err.Error()}
				}
				return operationOutcome{Status: "succeeded", After: map[string]any{"deleted": true}, Receipt: map[string]any{
					"assets_deleted": res.AssetsDeleted, "assets_detached": res.AssetsDetached,
					"findings_deleted": res.FindingsDeleted, "llm_records_deleted": res.LLMRecordsDeleted,
					"files_deleted": res.FilesDeleted, "cleanup_warning": res.CleanupWarning,
				}}
			},
			Impact: func(ctx context.Context, targets []operationTarget, params map[string]any) map[string]any {
				assets, findings := 0, 0
				for _, t := range targets {
					id := taskIDInt(t.ID)
					var a, f int
					_ = s.m.pg.QueryRow(`SELECT count(*) FROM assets WHERE $1 = ANY(task_ids)`, id).Scan(&a)
					_ = s.m.pg.QueryRow(`SELECT count(*) FROM findings WHERE task_id=$1 AND deleted_at IS NULL`, id).Scan(&f)
					assets += a
					findings += f
				}
				return map[string]any{"tasks": len(targets), "linked_assets": assets, "findings": findings}
			},
		},
		operationDef{
			Entity: "tasks", Action: "category", Label: "Move tasks to category", Risk: "low", Reversible: true,
			Check: func(ctx context.Context, t operationTarget, params map[string]any) (string, any, any) {
				task, ok := s.m.Task(t.ID)
				if !ok {
					return "task not found", nil, nil
				}
				before := task.CategoryID
				return "", map[string]any{"category_id": before}, map[string]any{"category_id": opInt64Ptr(params, "category_id")}
			},
			Run: func(ctx context.Context, t operationTarget, params map[string]any) operationOutcome {
				categoryID := opInt64Ptr(params, "category_id")
				updated, _, err := s.m.SetTasksCategory([]string{t.ID}, categoryID)
				if err != nil {
					return operationOutcome{Status: "failed", Error: err.Error()}
				}
				if !updated[t.ID] {
					return operationOutcome{Status: "failed", Error: "task not found"}
				}
				return operationOutcome{Status: "succeeded", After: map[string]any{"category_id": categoryID}}
			},
			Undo: func(ctx context.Context, item *db.BatchOperationItem) error {
				var before struct {
					CategoryID *int64 `json:"category_id"`
				}
				if err := json.Unmarshal(item.Before, &before); err != nil {
					return err
				}
				updated, _, err := s.m.SetTasksCategory([]string{item.EntityID}, before.CategoryID)
				if err != nil {
					return err
				}
				if !updated[item.EntityID] {
					return errors.New("task not found")
				}
				return nil
			},
		},
		operationDef{
			Entity: "tasks", Action: "pin", Label: "Pin tasks", Risk: "low", Reversible: true,
			Check: func(ctx context.Context, t operationTarget, params map[string]any) (string, any, any) {
				task, ok := s.m.Task(t.ID)
				if !ok {
					return "task not found", nil, nil
				}
				if task.PinnedAt > 0 {
					return "task is already pinned", map[string]any{"pinned": true}, nil
				}
				return "", map[string]any{"pinned": false}, map[string]any{"pinned": true}
			},
			Run: func(ctx context.Context, t operationTarget, params map[string]any) operationOutcome {
				pinned := true
				if _, err := s.m.pg.UpdateTask(taskIDInt(t.ID), db.TaskPatch{Pinned: &pinned}); err != nil {
					return operationOutcome{Status: "failed", Error: err.Error()}
				}
				return operationOutcome{Status: "succeeded", After: map[string]any{"pinned": true}}
			},
			Undo: func(ctx context.Context, item *db.BatchOperationItem) error {
				pinned := false
				_, err := s.m.pg.UpdateTask(taskIDInt(item.EntityID), db.TaskPatch{Pinned: &pinned})
				return err
			},
		},
		operationDef{
			Entity: "tasks", Action: "unpin", Label: "Unpin tasks", Risk: "low", Reversible: true,
			Check: func(ctx context.Context, t operationTarget, params map[string]any) (string, any, any) {
				task, ok := s.m.Task(t.ID)
				if !ok {
					return "task not found", nil, nil
				}
				if task.PinnedAt == 0 {
					return "task is not pinned", map[string]any{"pinned": false}, nil
				}
				return "", map[string]any{"pinned": true}, map[string]any{"pinned": false}
			},
			Run: func(ctx context.Context, t operationTarget, params map[string]any) operationOutcome {
				pinned := false
				if _, err := s.m.pg.UpdateTask(taskIDInt(t.ID), db.TaskPatch{Pinned: &pinned}); err != nil {
					return operationOutcome{Status: "failed", Error: err.Error()}
				}
				return operationOutcome{Status: "succeeded", After: map[string]any{"pinned": false}}
			},
			Undo: func(ctx context.Context, item *db.BatchOperationItem) error {
				pinned := true
				_, err := s.m.pg.UpdateTask(taskIDInt(item.EntityID), db.TaskPatch{Pinned: &pinned})
				return err
			},
		},
		operationDef{
			Entity: "tasks", Action: "set_llm_profile", Label: "Set task LLM profiles", Risk: "medium", Reversible: true,
			Check: func(ctx context.Context, t operationTarget, params map[string]any) (string, any, any) {
				task, ok := s.m.Task(t.ID)
				if !ok {
					return "task not found", nil, nil
				}
				st := task.llmStateSnapshot()
				return "", map[string]any{"llm_profile_ids": st.ProfileIDs, "active_llm_profile_id": st.ActiveID, "llm_rotate": st.Rotate},
					map[string]any{"llm_profile_ids": opInt64Slice(params, "llm_profile_ids"), "active_llm_profile_id": opInt64Ptr(params, "active_llm_profile_id"), "llm_rotate": opBoolPtr(params, "llm_rotate")}
			},
			Run: func(ctx context.Context, t operationTarget, params map[string]any) operationOutcome {
				ids := opInt64Slice(params, "llm_profile_ids")
				active := int64(0)
				if p := opInt64Ptr(params, "active_llm_profile_id"); p != nil {
					active = *p
				}
				rotate := opBoolPtr(params, "llm_rotate")
				if _, err := s.m.ReplaceTaskLLMProfiles(t.ID, ids, active, rotate); err != nil {
					return operationOutcome{Status: "failed", Error: err.Error()}
				}
				return operationOutcome{Status: "succeeded", After: map[string]any{"llm_profile_ids": ids, "active_llm_profile_id": active}}
			},
			Undo: func(ctx context.Context, item *db.BatchOperationItem) error {
				var before struct {
					ProfileIDs []int64 `json:"llm_profile_ids"`
					ActiveID   *int64  `json:"active_llm_profile_id"`
					Rotate     bool    `json:"llm_rotate"`
				}
				if err := json.Unmarshal(item.Before, &before); err != nil {
					return err
				}
				active := int64(0)
				if before.ActiveID != nil {
					active = *before.ActiveID
				}
				rotate := before.Rotate
				_, err := s.m.ReplaceTaskLLMProfiles(item.EntityID, before.ProfileIDs, active, &rotate)
				return err
			},
		},
	)

	// ---- findings ----
	defs = append(defs,
		operationDef{
			Entity: "findings", Action: "status", Label: "Set finding status", Risk: "low", Reversible: true,
			Check: func(ctx context.Context, t operationTarget, params map[string]any) (string, any, any) {
				status := opString(params, "status")
				if !db.ValidFindingStatus(status) {
					return "invalid status " + status, nil, nil
				}
				f, err := s.m.pg.GetFinding(taskIDInt(t.ID))
				if err != nil || f == nil {
					return "finding not found or in Trash", nil, nil
				}
				if f.Status == status {
					return "status is already " + status, map[string]any{"status": f.Status}, nil
				}
				return "", map[string]any{"status": f.Status}, map[string]any{"status": status}
			},
			Run: func(ctx context.Context, t operationTarget, params map[string]any) operationOutcome {
				status := opString(params, "status")
				from, found, _, err := s.m.pg.SetFindingStatusWithNotify(ctx, taskIDInt(t.ID), status)
				if err != nil {
					return operationOutcome{Status: "failed", Error: err.Error()}
				}
				if !found {
					return operationOutcome{Status: "failed", Error: "finding not found"}
				}
				return operationOutcome{Status: "succeeded", After: map[string]any{"status": status}, Receipt: map[string]any{"from": from}}
			},
			Undo: func(ctx context.Context, item *db.BatchOperationItem) error {
				var before struct {
					Status string `json:"status"`
				}
				if err := json.Unmarshal(item.Before, &before); err != nil || before.Status == "" {
					return errors.New("missing previous status")
				}
				_, _, _, err := s.m.pg.SetFindingStatusWithNotify(ctx, taskIDInt(item.EntityID), before.Status)
				return err
			},
		},
		operationDef{
			Entity: "findings", Action: "report_state", Label: "Set finding report stage", Risk: "low", Reversible: true,
			Check: func(ctx context.Context, t operationTarget, params map[string]any) (string, any, any) {
				state := opString(params, "report_state")
				if !db.ValidFindingReportState(state) {
					return "invalid report_state " + state, nil, nil
				}
				f, err := s.m.pg.GetFinding(taskIDInt(t.ID))
				if err != nil || f == nil {
					return "finding not found or in Trash", nil, nil
				}
				if f.ReportState == state {
					return "report stage is already " + state, map[string]any{"report_state": f.ReportState}, nil
				}
				return "", map[string]any{"report_state": f.ReportState}, map[string]any{"report_state": state}
			},
			Run: func(ctx context.Context, t operationTarget, params map[string]any) operationOutcome {
				state := opString(params, "report_state")
				res, err := s.m.pg.SetFindingReportStates(ctx, []int64{taskIDInt(t.ID)}, state)
				if err != nil {
					return operationOutcome{Status: "failed", Error: err.Error()}
				}
				if len(res) == 0 || !res[0].Found {
					return operationOutcome{Status: "failed", Error: "finding not found"}
				}
				return operationOutcome{Status: "succeeded", After: map[string]any{"report_state": state}}
			},
			Undo: func(ctx context.Context, item *db.BatchOperationItem) error {
				var before struct {
					ReportState string `json:"report_state"`
				}
				if err := json.Unmarshal(item.Before, &before); err != nil || before.ReportState == "" {
					return errors.New("missing previous report stage")
				}
				_, err := s.m.pg.SetFindingReportStates(ctx, []int64{taskIDInt(item.EntityID)}, before.ReportState)
				return err
			},
		},
		operationDef{
			Entity: "findings", Action: "severity", Label: "Set finding severity", Risk: "low", Reversible: true,
			Check: func(ctx context.Context, t operationTarget, params map[string]any) (string, any, any) {
				sev := strings.ToLower(opString(params, "severity"))
				if !db.ValidSeverity(sev) {
					return "invalid severity " + sev, nil, nil
				}
				f, err := s.m.pg.GetFinding(taskIDInt(t.ID))
				if err != nil || f == nil {
					return "finding not found or in Trash", nil, nil
				}
				if f.Severity == sev {
					return "severity is already " + sev, map[string]any{"severity": f.Severity}, nil
				}
				return "", map[string]any{"severity": f.Severity}, map[string]any{"severity": sev}
			},
			Run: func(ctx context.Context, t operationTarget, params map[string]any) operationOutcome {
				sev := strings.ToLower(opString(params, "severity"))
				n, err := s.m.pg.SetFindingSeverity(taskIDInt(t.ID), sev)
				if err != nil {
					return operationOutcome{Status: "failed", Error: err.Error()}
				}
				if n == 0 {
					return operationOutcome{Status: "failed", Error: "finding not found"}
				}
				return operationOutcome{Status: "succeeded", After: map[string]any{"severity": sev}}
			},
			Undo: func(ctx context.Context, item *db.BatchOperationItem) error {
				var before struct {
					Severity string `json:"severity"`
				}
				if err := json.Unmarshal(item.Before, &before); err != nil || before.Severity == "" {
					return errors.New("missing previous severity")
				}
				_, err := s.m.pg.SetFindingSeverity(taskIDInt(item.EntityID), before.Severity)
				return err
			},
		},
		operationDef{
			Entity: "findings", Action: "delete", Label: "Move findings to Trash", Risk: "medium", Reversible: true,
			Check: func(ctx context.Context, t operationTarget, params map[string]any) (string, any, any) {
				f, err := s.m.pg.GetFinding(taskIDInt(t.ID))
				if err != nil || f == nil {
					return "finding not found or already in Trash", nil, nil
				}
				if active, _ := s.m.pg.FindingActiveRetest(taskIDInt(t.ID)); active {
					return "finding has an active retest", map[string]any{"status": f.Status}, nil
				}
				return "", map[string]any{"status": f.Status, "name": f.Name}, map[string]any{"deleted": true}
			},
			Run: func(ctx context.Context, t operationTarget, params map[string]any) operationOutcome {
				actor := opString(params, "_actor")
				ids, err := s.m.pg.SoftDeleteFindings([]int64{taskIDInt(t.ID)}, actor, time.Now().Add(findingTrashRetain))
				if err != nil {
					return operationOutcome{Status: "failed", Error: err.Error()}
				}
				if len(ids) == 0 {
					return operationOutcome{Status: "failed", Error: "finding not found"}
				}
				return operationOutcome{Status: "succeeded", After: map[string]any{"deleted": true}}
			},
			Undo: func(ctx context.Context, item *db.BatchOperationItem) error {
				_, err := s.m.pg.RestoreFindings([]int64{taskIDInt(item.EntityID)})
				return err
			},
		},
		operationDef{
			Entity: "findings", Action: "restore", Label: "Restore findings from Trash", Risk: "low", Reversible: true,
			Check: func(ctx context.Context, t operationTarget, params map[string]any) (string, any, any) {
				deleted, err := s.m.pg.FindingDeleted(taskIDInt(t.ID))
				if err != nil {
					return "finding not found", nil, nil
				}
				if !deleted {
					return "finding is not in Trash", nil, nil
				}
				return "", map[string]any{"deleted": true}, map[string]any{"deleted": false}
			},
			Run: func(ctx context.Context, t operationTarget, params map[string]any) operationOutcome {
				ids, err := s.m.pg.RestoreFindings([]int64{taskIDInt(t.ID)})
				if err != nil {
					return operationOutcome{Status: "failed", Error: err.Error()}
				}
				if len(ids) == 0 {
					return operationOutcome{Status: "failed", Error: "finding not found"}
				}
				return operationOutcome{Status: "succeeded", After: map[string]any{"deleted": false}}
			},
			Undo: func(ctx context.Context, item *db.BatchOperationItem) error {
				_, err := s.m.pg.SoftDeleteFindings([]int64{taskIDInt(item.EntityID)}, "undo", time.Now().Add(findingTrashRetain))
				return err
			},
		},
		operationDef{
			Entity: "findings", Action: "retest", Label: "Start finding retests", Risk: "medium",
			Check: func(ctx context.Context, t operationTarget, params map[string]any) (string, any, any) {
				f, err := s.m.pg.GetFinding(taskIDInt(t.ID))
				if err != nil || f == nil {
					return "finding not found or in Trash", nil, nil
				}
				if active, _ := s.m.pg.FindingActiveRetest(taskIDInt(t.ID)); active {
					return "finding already has an active retest", nil, nil
				}
				return "", map[string]any{"status": f.Status}, map[string]any{"retest": "started"}
			},
			Run: func(ctx context.Context, t operationTarget, params map[string]any) operationOutcome {
				notes := opString(params, "notes")
				retest, conv, created, err := s.m.pg.CreateFindingRetest(ctx, taskIDInt(t.ID), notes)
				if err != nil {
					return operationOutcome{Status: "failed", Error: err.Error()}
				}
				if created && conv != nil {
					busyKey := s.convBusyKey(conv.ID)
					s.chatMu.Lock()
					s.chatBusy[busyKey] = true
					s.chatMu.Unlock()
					s.runConversation(conv, retest.InitialMessage(), busyKey)
				}
				return operationOutcome{Status: "succeeded", Receipt: map[string]any{"retest_id": retest.ID, "conversation_id": conv.ID, "created": created}}
			},
		},
		operationDef{
			Entity: "findings", Action: "verify", Label: "Verify findings", Risk: "medium",
			Check: func(ctx context.Context, t operationTarget, params map[string]any) (string, any, any) {
				f, err := s.m.pg.GetFinding(taskIDInt(t.ID))
				if err != nil || f == nil {
					return "finding not found or in Trash", nil, nil
				}
				return "", map[string]any{"verification_status": f.VerificationStatus}, map[string]any{"verification_status": "verified"}
			},
			Run: func(ctx context.Context, t operationTarget, params map[string]any) operationOutcome {
				run, f, err := s.verifyFindingByID(ctx, taskIDInt(t.ID), opString(params, "force_key"))
				if err != nil {
					return operationOutcome{Status: "failed", Error: err.Error()}
				}
				receipt := map[string]any{}
				if run != nil {
					receipt["verdict"] = run.Verdict
					receipt["value_tier"] = run.ValueTier
				}
				after := map[string]any{}
				if f != nil {
					after["verification_status"] = f.VerificationStatus
				}
				return operationOutcome{Status: "succeeded", After: after, Receipt: receipt}
			},
		},
	)

	// ---- assets ----
	defs = append(defs,
		operationDef{
			Entity: "assets", Action: "delete", Label: "Delete assets", Risk: "high", Destructive: true,
			Check: func(ctx context.Context, t operationTarget, params map[string]any) (string, any, any) {
				rows, err := s.m.Assets().GetByIDs([]int64{taskIDInt(t.ID)})
				if err != nil || len(rows) == 0 {
					return "asset not found", nil, nil
				}
				a := rows[0]
				return "", map[string]any{"label": assetOperationLabel(a), "type": a.Type}, map[string]any{"deleted": true}
			},
			Run: func(ctx context.Context, t operationTarget, params map[string]any) operationOutcome {
				n, err := s.m.Assets().DeleteByIDs([]int64{taskIDInt(t.ID)})
				if err != nil {
					return operationOutcome{Status: "failed", Error: err.Error()}
				}
				if n == 0 {
					return operationOutcome{Status: "failed", Error: "asset not found"}
				}
				return operationOutcome{Status: "succeeded", After: map[string]any{"deleted": true}}
			},
		},
		operationDef{
			Entity: "assets", Action: "triage", Label: "Update asset triage", Risk: "low", Reversible: true,
			Check: func(ctx context.Context, t operationTarget, params map[string]any) (string, any, any) {
				before, err := s.m.pg.GetAssetTriage(taskIDInt(t.ID))
				if err != nil {
					return "asset not found", nil, nil
				}
				return "", map[string]any{"triage_status": before.Status, "triage_category": before.Category},
					map[string]any{"triage_status": opString(params, "triage_status"), "triage_category": opString(params, "triage_category")}
			},
			Run: func(ctx context.Context, t operationTarget, params map[string]any) operationOutcome {
				var cat, reason, status *string
				var score *int
				if v := opString(params, "triage_category"); v != "" {
					cat = &v
				}
				if v := opString(params, "triage_reason"); v != "" {
					reason = &v
				}
				if v := opString(params, "triage_status"); v != "" {
					status = &v
				}
				if v, ok := params["triage_score"]; ok {
					if n, ok := filterInt64Param(v); ok {
						i := int(n)
						score = &i
					}
				}
				if err := s.m.pg.UpdateAssetTriage(taskIDInt(t.ID), cat, score, reason, status); err != nil {
					return operationOutcome{Status: "failed", Error: err.Error()}
				}
				return operationOutcome{Status: "succeeded", After: map[string]any{"triage_status": opString(params, "triage_status"), "triage_category": opString(params, "triage_category")}}
			},
			Undo: func(ctx context.Context, item *db.BatchOperationItem) error {
				var before struct {
					Status   string `json:"triage_status"`
					Category string `json:"triage_category"`
				}
				if err := json.Unmarshal(item.Before, &before); err != nil {
					return err
				}
				status := before.Status
				if status == "" {
					status = "unprocessed"
				}
				return s.m.pg.UpdateAssetTriage(taskIDInt(item.EntityID), nil, nil, nil, &status)
			},
		},
		operationDef{
			Entity: "task_assets", Action: "detach", Label: "Detach assets from task", Risk: "low", Reversible: true,
			Check: func(ctx context.Context, t operationTarget, params map[string]any) (string, any, any) {
				taskID, _ := filterInt64Param(params["task_id"])
				if taskID <= 0 {
					return "task_id is required", nil, nil
				}
				rows, err := s.m.Assets().GetByIDs([]int64{taskIDInt(t.ID)})
				if err != nil || len(rows) == 0 {
					return "asset not found", nil, nil
				}
				linked := false
				for _, id := range rows[0].TaskIDs {
					if id == taskID {
						linked = true
						break
					}
				}
				if !linked {
					return "asset is not linked to this task", nil, nil
				}
				return "", map[string]any{"task_id": taskID, "linked": true}, map[string]any{"task_id": taskID, "linked": false}
			},
			Run: func(ctx context.Context, t operationTarget, params map[string]any) operationOutcome {
				taskID, _ := filterInt64Param(params["task_id"])
				detached, err := s.m.Assets().DetachAssetFromTask(taskID, taskIDInt(t.ID))
				if err != nil {
					return operationOutcome{Status: "failed", Error: err.Error()}
				}
				if !detached {
					return operationOutcome{Status: "failed", Error: "asset is not linked to this task"}
				}
				return operationOutcome{Status: "succeeded", After: map[string]any{"task_id": taskID, "linked": false}}
			},
			Undo: func(ctx context.Context, item *db.BatchOperationItem) error {
				var before struct {
					TaskID int64 `json:"task_id"`
				}
				if err := json.Unmarshal(item.Before, &before); err != nil || before.TaskID <= 0 {
					return errors.New("missing task id")
				}
				_, err := s.m.Assets().AttachAssetsToTask(before.TaskID, []int64{taskIDInt(item.EntityID)}, "undo detach")
				return err
			},
		},
	)

	// ---- conversations ----
	convAction := func(action, label, risk string, reversible bool, check func(c *db.Conversation) (string, any, any), run func(c *db.Conversation) (any, map[string]any, error), undo func(item *db.BatchOperationItem) error) operationDef {
		return operationDef{
			Entity: "conversations", Action: action, Label: label, Risk: risk, Reversible: reversible,
			Check: func(ctx context.Context, t operationTarget, params map[string]any) (string, any, any) {
				c, err := s.m.pg.GetConversation(taskIDInt(t.ID))
				if err != nil || c == nil {
					return "conversation not found", nil, nil
				}
				skip, before, after := check(c)
				return skip, before, after
			},
			Run: func(ctx context.Context, t operationTarget, params map[string]any) operationOutcome {
				c, err := s.m.pg.GetConversation(taskIDInt(t.ID))
				if err != nil || c == nil {
					return operationOutcome{Status: "failed", Error: "conversation not found"}
				}
				after, receipt, err := run(c)
				if err != nil {
					return operationOutcome{Status: "failed", Error: err.Error()}
				}
				return operationOutcome{Status: "succeeded", After: after, Receipt: receipt}
			},
			Undo: func(ctx context.Context, item *db.BatchOperationItem) error {
				if undo == nil {
					return errors.New("undo is not available")
				}
				return undo(item)
			},
		}
	}
	defs = append(defs,
		convAction("archive", "Archive conversations", "low", true,
			func(c *db.Conversation) (string, any, any) {
				if c.DeletedAt != nil {
					return "conversation is in Trash", nil, nil
				}
				if c.ArchivedAt != nil {
					return "conversation is already archived", map[string]any{"archived": true}, nil
				}
				return "", map[string]any{"archived": false}, map[string]any{"archived": true}
			},
			func(c *db.Conversation) (any, map[string]any, error) {
				ids, err := s.m.pg.ArchiveConversations([]int64{c.ID}, true)
				if err != nil {
					return nil, nil, err
				}
				if len(ids) == 0 {
					return nil, nil, errors.New("conversation not found")
				}
				return map[string]any{"archived": true}, nil, nil
			},
			func(item *db.BatchOperationItem) error {
				_, err := s.m.pg.ArchiveConversations([]int64{taskIDInt(item.EntityID)}, false)
				return err
			}),
		convAction("unarchive", "Unarchive conversations", "low", true,
			func(c *db.Conversation) (string, any, any) {
				if c.ArchivedAt == nil {
					return "conversation is not archived", map[string]any{"archived": false}, nil
				}
				return "", map[string]any{"archived": true}, map[string]any{"archived": false}
			},
			func(c *db.Conversation) (any, map[string]any, error) {
				ids, err := s.m.pg.ArchiveConversations([]int64{c.ID}, false)
				if err != nil {
					return nil, nil, err
				}
				if len(ids) == 0 {
					return nil, nil, errors.New("conversation not found")
				}
				return map[string]any{"archived": false}, nil, nil
			},
			func(item *db.BatchOperationItem) error {
				_, err := s.m.pg.ArchiveConversations([]int64{taskIDInt(item.EntityID)}, true)
				return err
			}),
		convAction("trash", "Move conversations to Trash", "medium", true,
			func(c *db.Conversation) (string, any, any) {
				if c.DeletedAt != nil {
					return "conversation is already in Trash", nil, nil
				}
				return "", map[string]any{"deleted": false, "title": c.Title}, map[string]any{"deleted": true}
			},
			func(c *db.Conversation) (any, map[string]any, error) {
				s.cancelConversation(c.ID)
				s.cancelSideWhere(func(p sidequestion.Parent) bool { return p.ConversationID == c.ID })
				ids, err := s.m.pg.SoftDeleteConversations([]int64{c.ID}, "operation", time.Now().Add(conversationTrashRetain))
				if err != nil {
					return nil, nil, err
				}
				if len(ids) == 0 {
					return nil, nil, errors.New("conversation not found")
				}
				return map[string]any{"deleted": true}, nil, nil
			},
			func(item *db.BatchOperationItem) error {
				_, err := s.m.pg.RestoreConversations([]int64{taskIDInt(item.EntityID)})
				return err
			}),
		convAction("restore", "Restore conversations from Trash", "low", true,
			func(c *db.Conversation) (string, any, any) {
				if c.DeletedAt == nil {
					return "conversation is not in Trash", nil, nil
				}
				return "", map[string]any{"deleted": true}, map[string]any{"deleted": false}
			},
			func(c *db.Conversation) (any, map[string]any, error) {
				ids, err := s.m.pg.RestoreConversations([]int64{c.ID})
				if err != nil {
					return nil, nil, err
				}
				if len(ids) == 0 {
					return nil, nil, errors.New("conversation not found")
				}
				return map[string]any{"deleted": false}, nil, nil
			},
			func(item *db.BatchOperationItem) error {
				_, err := s.m.pg.SoftDeleteConversations([]int64{taskIDInt(item.EntityID)}, "undo", time.Now().Add(conversationTrashRetain))
				return err
			}),
		convAction("purge", "Delete conversations permanently", "high", false,
			func(c *db.Conversation) (string, any, any) {
				if c.DeletedAt == nil {
					return "conversation must be in Trash before permanent deletion", nil, nil
				}
				return "", map[string]any{"deleted": true, "title": c.Title}, map[string]any{"purged": true}
			},
			func(c *db.Conversation) (any, map[string]any, error) {
				ids, err := s.m.pg.PurgeConversations([]int64{c.ID})
				if err != nil {
					return nil, nil, err
				}
				if len(ids) == 0 {
					return nil, nil, errors.New("conversation not found")
				}
				s.removeConversationSpill(c.ID)
				return map[string]any{"purged": true}, nil, nil
			},
			nil),
		convAction("pin", "Pin conversations", "low", true,
			func(c *db.Conversation) (string, any, any) {
				if c.Pinned {
					return "conversation is already pinned", map[string]any{"pinned": true}, nil
				}
				return "", map[string]any{"pinned": false}, map[string]any{"pinned": true}
			},
			func(c *db.Conversation) (any, map[string]any, error) {
				ids, err := s.m.pg.PinConversations([]int64{c.ID}, true)
				if err != nil {
					return nil, nil, err
				}
				if len(ids) == 0 {
					return nil, nil, errors.New("conversation not found")
				}
				return map[string]any{"pinned": true}, nil, nil
			},
			func(item *db.BatchOperationItem) error {
				_, err := s.m.pg.PinConversations([]int64{taskIDInt(item.EntityID)}, false)
				return err
			}),
		convAction("unpin", "Unpin conversations", "low", true,
			func(c *db.Conversation) (string, any, any) {
				if !c.Pinned {
					return "conversation is not pinned", map[string]any{"pinned": false}, nil
				}
				return "", map[string]any{"pinned": true}, map[string]any{"pinned": false}
			},
			func(c *db.Conversation) (any, map[string]any, error) {
				ids, err := s.m.pg.PinConversations([]int64{c.ID}, false)
				if err != nil {
					return nil, nil, err
				}
				if len(ids) == 0 {
					return nil, nil, errors.New("conversation not found")
				}
				return map[string]any{"pinned": false}, nil, nil
			},
			func(item *db.BatchOperationItem) error {
				_, err := s.m.pg.PinConversations([]int64{taskIDInt(item.EntityID)}, true)
				return err
			}),
	)

	// Conversation tag / outcome / profile / target gate need params, so they are
	// defined with closures over params.
	defs = append(defs,
		operationDef{
			Entity: "conversations", Action: "tag", Label: "Tag conversations", Risk: "low", Reversible: true,
			Check: func(ctx context.Context, t operationTarget, params map[string]any) (string, any, any) {
				c, err := s.m.pg.GetConversation(taskIDInt(t.ID))
				if err != nil || c == nil {
					return "conversation not found", nil, nil
				}
				next := mergeTags(c.OutcomeTags, opStringSlice(params, "tags"), opStringSlice(params, "add"), opStringSlice(params, "remove"))
				return "", map[string]any{"tags": c.OutcomeTags}, map[string]any{"tags": next}
			},
			Run: func(ctx context.Context, t operationTarget, params map[string]any) operationOutcome {
				c, err := s.m.pg.GetConversation(taskIDInt(t.ID))
				if err != nil || c == nil {
					return operationOutcome{Status: "failed", Error: "conversation not found"}
				}
				next := mergeTags(c.OutcomeTags, opStringSlice(params, "tags"), opStringSlice(params, "add"), opStringSlice(params, "remove"))
				if err := s.m.pg.SetConversationTags(c.ID, next); err != nil {
					return operationOutcome{Status: "failed", Error: err.Error()}
				}
				return operationOutcome{Status: "succeeded", After: map[string]any{"tags": next}}
			},
			Undo: func(ctx context.Context, item *db.BatchOperationItem) error {
				var before struct {
					Tags []string `json:"tags"`
				}
				if err := json.Unmarshal(item.Before, &before); err != nil {
					return err
				}
				return s.m.pg.SetConversationTags(taskIDInt(item.EntityID), before.Tags)
			},
		},
		operationDef{
			Entity: "conversations", Action: "outcome", Label: "Set conversation outcome", Risk: "low", Reversible: true,
			Check: func(ctx context.Context, t operationTarget, params map[string]any) (string, any, any) {
				c, err := s.m.pg.GetConversation(taskIDInt(t.ID))
				if err != nil || c == nil {
					return "conversation not found", nil, nil
				}
				return "", map[string]any{"outcome": c.Outcome, "outcome_summary": c.OutcomeSummary, "outcome_next_steps": c.OutcomeNextSteps},
					map[string]any{"outcome": opString(params, "outcome"), "outcome_summary": opString(params, "outcome_summary"), "outcome_next_steps": opString(params, "outcome_next_steps")}
			},
			Run: func(ctx context.Context, t operationTarget, params map[string]any) operationOutcome {
				outcome := opString(params, "outcome")
				summary := opString(params, "outcome_summary")
				next := opString(params, "outcome_next_steps")
				if _, err := s.m.pg.UpdateConversation(taskIDInt(t.ID), db.ConversationPatch{Outcome: &outcome, OutcomeSummary: &summary, OutcomeNextSteps: &next}); err != nil {
					return operationOutcome{Status: "failed", Error: err.Error()}
				}
				return operationOutcome{Status: "succeeded", After: map[string]any{"outcome": outcome}}
			},
			Undo: func(ctx context.Context, item *db.BatchOperationItem) error {
				var before struct {
					Outcome   string `json:"outcome"`
					Summary   string `json:"outcome_summary"`
					NextSteps string `json:"outcome_next_steps"`
				}
				if err := json.Unmarshal(item.Before, &before); err != nil {
					return err
				}
				_, err := s.m.pg.UpdateConversation(taskIDInt(item.EntityID), db.ConversationPatch{Outcome: &before.Outcome, OutcomeSummary: &before.Summary, OutcomeNextSteps: &before.NextSteps})
				return err
			},
		},
		operationDef{
			Entity: "conversations", Action: "profile", Label: "Set conversation LLM profile", Risk: "low", Reversible: true,
			Check: func(ctx context.Context, t operationTarget, params map[string]any) (string, any, any) {
				c, err := s.m.pg.GetConversation(taskIDInt(t.ID))
				if err != nil || c == nil {
					return "conversation not found", nil, nil
				}
				return "", map[string]any{"llm_profile_id": c.LLMProfileID}, map[string]any{"llm_profile_id": opInt64Ptr(params, "llm_profile_id")}
			},
			Run: func(ctx context.Context, t operationTarget, params map[string]any) operationOutcome {
				pid := opInt64Ptr(params, "llm_profile_id")
				if err := s.m.pg.UpdateConversationProfile(taskIDInt(t.ID), pid); err != nil {
					return operationOutcome{Status: "failed", Error: err.Error()}
				}
				return operationOutcome{Status: "succeeded", After: map[string]any{"llm_profile_id": pid}}
			},
			Undo: func(ctx context.Context, item *db.BatchOperationItem) error {
				var before struct {
					LLMProfileID *int64 `json:"llm_profile_id"`
				}
				if err := json.Unmarshal(item.Before, &before); err != nil {
					return err
				}
				return s.m.pg.UpdateConversationProfile(taskIDInt(item.EntityID), before.LLMProfileID)
			},
		},
		operationDef{
			Entity: "conversations", Action: "target_gate", Label: "Set conversation approval gate", Risk: "low", Reversible: true,
			Check: func(ctx context.Context, t operationTarget, params map[string]any) (string, any, any) {
				c, err := s.m.pg.GetConversation(taskIDInt(t.ID))
				if err != nil || c == nil {
					return "conversation not found", nil, nil
				}
				want := opBool(params, "target_gate")
				if c.TargetGate == want {
					return "approval gate is already set to that value", map[string]any{"target_gate": c.TargetGate}, nil
				}
				return "", map[string]any{"target_gate": c.TargetGate}, map[string]any{"target_gate": want}
			},
			Run: func(ctx context.Context, t operationTarget, params map[string]any) operationOutcome {
				want := opBool(params, "target_gate")
				if _, err := s.m.pg.UpdateConversation(taskIDInt(t.ID), db.ConversationPatch{TargetGate: &want}); err != nil {
					return operationOutcome{Status: "failed", Error: err.Error()}
				}
				return operationOutcome{Status: "succeeded", After: map[string]any{"target_gate": want}}
			},
			Undo: func(ctx context.Context, item *db.BatchOperationItem) error {
				var before struct {
					TargetGate bool `json:"target_gate"`
				}
				if err := json.Unmarshal(item.Before, &before); err != nil {
					return err
				}
				_, err := s.m.pg.UpdateConversation(taskIDInt(item.EntityID), db.ConversationPatch{TargetGate: &before.TargetGate})
				return err
			},
		},
	)

	// ---- archives ----
	defs = append(defs,
		operationDef{
			Entity: "archives", Action: "restore", Label: "Restore task archives", Risk: "medium",
			Check: func(ctx context.Context, t operationTarget, params map[string]any) (string, any, any) {
				a, err := s.m.pg.GetTaskArchive(taskIDInt(t.ID))
				if err != nil || a == nil {
					return "archive not found", nil, nil
				}
				if a.State != "completed" {
					return "archive is not ready to restore (state " + a.State + ")", nil, nil
				}
				return "", map[string]any{"state": a.State}, map[string]any{"state": "restoring"}
			},
			Run: func(ctx context.Context, t operationTarget, params map[string]any) operationOutcome {
				a, err := s.m.pg.QueueTaskArchiveRestore(taskIDInt(t.ID))
				if err != nil {
					return operationOutcome{Status: "failed", Error: err.Error()}
				}
				s.notifyTaskArchiveWorker()
				return operationOutcome{Status: "succeeded", After: map[string]any{"state": a.State}, Receipt: map[string]any{"archive_id": a.ID}}
			},
		},
		operationDef{
			Entity: "archives", Action: "delete", Label: "Delete task archives", Risk: "high", Destructive: true,
			Check: func(ctx context.Context, t operationTarget, params map[string]any) (string, any, any) {
				a, err := s.m.pg.GetTaskArchive(taskIDInt(t.ID))
				if err != nil || a == nil {
					return "archive not found", nil, nil
				}
				return "", map[string]any{"state": a.State, "task_name": a.TaskName}, map[string]any{"deleted": true}
			},
			Run: func(ctx context.Context, t operationTarget, params map[string]any) operationOutcome {
				a, err := s.m.pg.QueueTaskArchiveDelete(taskIDInt(t.ID))
				if err != nil {
					return operationOutcome{Status: "failed", Error: err.Error()}
				}
				s.notifyTaskArchiveWorker()
				return operationOutcome{Status: "succeeded", After: map[string]any{"deleted": true}, Receipt: map[string]any{"archive_id": a.ID}}
			},
		},
	)

	// ---- intents (worker sessions) ----
	intentAction := func(action, label, risk string, reversible bool, check func(node *db.Node) (string, any, any), run func(t *Task, node *db.Node, params map[string]any) (any, map[string]any, error), undo func(item *db.BatchOperationItem) error) operationDef {
		return operationDef{
			Entity: "intents", Action: action, Label: label, Risk: risk, Reversible: reversible,
			Check: func(ctx context.Context, t operationTarget, params map[string]any) (string, any, any) {
				taskID, _ := filterInt64Param(params["task_id"])
				task, ok := s.m.Task(strconv.FormatInt(taskID, 10))
				if !ok {
					return "task not found", nil, nil
				}
				node, err := task.Store.GetNode(taskIDInt(t.ID))
				if err != nil || node == nil {
					return "intent not found", nil, nil
				}
				skip, before, after := check(node)
				if m, ok := before.(map[string]any); ok {
					m["task_id"] = taskID
				}
				return skip, before, after
			},
			Run: func(ctx context.Context, t operationTarget, params map[string]any) operationOutcome {
				taskID, _ := filterInt64Param(params["task_id"])
				task, ok := s.m.Task(strconv.FormatInt(taskID, 10))
				if !ok {
					return operationOutcome{Status: "failed", Error: "task not found"}
				}
				node, err := task.Store.GetNode(taskIDInt(t.ID))
				if err != nil || node == nil {
					return operationOutcome{Status: "failed", Error: "intent not found"}
				}
				after, receipt, err := run(task, node, params)
				if err != nil {
					return operationOutcome{Status: "failed", Error: err.Error()}
				}
				return operationOutcome{Status: "succeeded", After: after, Receipt: receipt}
			},
			Undo: func(ctx context.Context, item *db.BatchOperationItem) error {
				if undo == nil {
					return errors.New("undo is not available")
				}
				return undo(item)
			},
		}
	}
	defs = append(defs,
		intentAction("pause", "Pause worker sessions", "low", true,
			func(n *db.Node) (string, any, any) {
				if n.State != "running" {
					return "only running intents can be paused", map[string]any{"state": n.State}, nil
				}
				return "", map[string]any{"state": n.State}, map[string]any{"state": "paused"}
			},
			func(t *Task, n *db.Node, params map[string]any) (any, map[string]any, error) {
				res, err := s.applyIntentControl(context.Background(), t, n.ID, "pause", "", "")
				if err != nil {
					return nil, nil, err
				}
				return map[string]any{"state": res.State}, map[string]any{"state": res.State}, nil
			},
			func(item *db.BatchOperationItem) error {
				var before struct {
					TaskID int64 `json:"task_id"`
				}
				_ = json.Unmarshal(item.Before, &before)
				t, ok := s.m.Task(strconv.FormatInt(before.TaskID, 10))
				if !ok {
					return errors.New("task not found")
				}
				_, err := s.applyIntentControl(context.Background(), t, taskIDInt(item.EntityID), "resume", "", "")
				return err
			}),
		intentAction("resume", "Resume worker sessions", "low", true,
			func(n *db.Node) (string, any, any) {
				if n.State != "paused" {
					return "only paused intents can be resumed", map[string]any{"state": n.State}, nil
				}
				return "", map[string]any{"state": n.State}, map[string]any{"state": "open"}
			},
			func(t *Task, n *db.Node, params map[string]any) (any, map[string]any, error) {
				res, err := s.applyIntentControl(context.Background(), t, n.ID, "resume", "", "")
				if err != nil {
					return nil, nil, err
				}
				return map[string]any{"state": res.State}, map[string]any{"state": res.State}, nil
			},
			func(item *db.BatchOperationItem) error {
				var before struct {
					TaskID int64 `json:"task_id"`
				}
				_ = json.Unmarshal(item.Before, &before)
				t, ok := s.m.Task(strconv.FormatInt(before.TaskID, 10))
				if !ok {
					return errors.New("task not found")
				}
				_, err := s.applyIntentControl(context.Background(), t, taskIDInt(item.EntityID), "pause", "", "")
				return err
			}),
		intentAction("cancel", "Delete worker sessions", "medium", false,
			func(n *db.Node) (string, any, any) {
				if n.State != "open" && n.State != "running" && n.State != "paused" {
					return "only open/running/paused intents can be deleted", map[string]any{"state": n.State}, nil
				}
				return "", map[string]any{"state": n.State}, map[string]any{"state": "deleted"}
			},
			func(t *Task, n *db.Node, params map[string]any) (any, map[string]any, error) {
				reason := opString(params, "reason")
				if reason == "" {
					reason = "deleted from batch operation"
				}
				mode := opString(params, "mode")
				res, err := s.applyIntentControl(context.Background(), t, n.ID, "cancel", reason, mode)
				if err != nil {
					return nil, nil, err
				}
				return map[string]any{"state": res.State}, map[string]any{"state": res.State}, nil
			},
			nil),
		intentAction("rerun", "Rerun worker sessions", "low", false,
			func(n *db.Node) (string, any, any) {
				if n.State != "blocked" && n.State != "exhausted" && n.State != "stopped" {
					return "only blocked/exhausted/stopped intents can be rerun", map[string]any{"state": n.State}, nil
				}
				return "", map[string]any{"state": n.State}, map[string]any{"state": "open"}
			},
			func(t *Task, n *db.Node, params map[string]any) (any, map[string]any, error) {
				reopened, err := t.Store.ReopenIntent(n.ID)
				if err != nil {
					return nil, nil, err
				}
				if !reopened {
					return nil, nil, errors.New("intent is not rerunnable")
				}
				queued, err := s.admitTask(t, "resume")
				if err != nil {
					return nil, nil, err
				}
				return map[string]any{"state": "open"}, map[string]any{"queued": queued}, nil
			},
			nil),
	)

	return defs
}

func taskIDInt(id string) int64 {
	n, _ := strconv.ParseInt(strings.TrimSpace(id), 10, 64)
	return n
}

func mergeTags(current, replace, add, remove []string) []string {
	seen := map[string]bool{}
	out := []string{}
	appendTag := func(tag string) {
		tag = strings.TrimSpace(tag)
		if tag == "" || seen[tag] {
			return
		}
		seen[tag] = true
		out = append(out, tag)
	}
	if replace != nil {
		for _, tag := range replace {
			appendTag(tag)
		}
		return out
	}
	for _, tag := range current {
		appendTag(tag)
	}
	for _, tag := range add {
		appendTag(tag)
	}
	if len(remove) > 0 {
		rm := map[string]bool{}
		for _, tag := range remove {
			rm[strings.TrimSpace(tag)] = true
		}
		filtered := out[:0]
		for _, tag := range out {
			if !rm[tag] {
				filtered = append(filtered, tag)
			}
		}
		out = filtered
	}
	return out
}
