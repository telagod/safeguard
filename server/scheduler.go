package server

import (
	"context"
	"encoding/json"
	"fmt"
	"log"
	"slices"
	"strconv"
	"strings"
	"time"

	"github.com/telagod/safeguard/agent"
	"github.com/telagod/safeguard/db"
)

// Scheduler checks interval and event subscriptions. Each newly admitted
// event is committed alongside its cursor before a single best-effort handoff.
// Neither restart nor subsequent polling dispatches stored delivery history.
type Scheduler struct {
	ctx       context.Context
	s         *Server
	pg        *db.DB
	tick      time.Duration
	startedAt time.Time
	ready     bool
	recovered bool
}

const (
	schedKeyLastFinding    = "last_finding_id"     // watermark: max finding node id fired for
	schedKeyFiredGoals     = "fired_goals"         // JSON array of goal node ids already fired
	schedKeyFiredTimeouts  = "fired_timeouts"      // JSON array of task ids already fired for task timeout
	schedKeyLastToolCall   = "last_toolcall_id"    // watermark: max activity id fired for tool call
	schedKeyLastTaskCreate = "last_taskcreate_id"  // watermark: max task id fired for task create
	schedKeyLastAssetDrift = "last_asset_drift_id" // watermark: max asset_drift_events id fired for on_asset_drift
)

func newScheduler(s *Server) *Scheduler {
	return &Scheduler{s: s, pg: s.m.pg, tick: 5 * time.Second}
}

// Run loops until ctx is done, ticking the scheduler. Started once from server New.
func (sc *Scheduler) Run(ctx context.Context) {
	if sc.pg == nil || ctx.Err() != nil {
		return
	}
	sc.ctx = ctx
	sc.init()
	t := time.NewTicker(sc.tick)
	defer t.Stop()
	for {
		select {
		case <-ctx.Done():
			return
		case <-t.C:
			if ctx.Err() != nil || !sc.s.ownsDispatch() {
				return
			}
			sc.s.reconcileConcurrency() // concurrency cap: start queued tasks as free slots appear
			sc.step()
		}
	}
}

// A database opened by the panel also enforces ownership inside the write
// transaction. Embedded readers and unit fixtures have no active lease.
func (s *Server) ownsDispatch() bool {
	return s == nil || s.engine == nil || s.engine.dispatchAllowed()
}

func (sc *Scheduler) runContext() context.Context {
	if sc.ctx != nil {
		return sc.ctx
	}
	if sc.s != nil && sc.s.ctx != nil {
		return sc.s.ctx
	}
	return context.Background()
}

// A fresh process establishes a DB-clock cutoff. Existing watermarks survive
// restarts, but downtime and failed scans never authorize a backlog replay.
func (sc *Scheduler) init() {
	ctx := sc.runContext()
	sc.ready = false
	if ctx.Err() != nil || !sc.s.ownsDispatch() {
		return
	}
	cutoff, err := sc.pg.InitializeScheduler(ctx, !sc.recovered)
	if err != nil {
		sc.scanFailed("initialize")
		return
	}
	sc.recovered = true
	sc.startedAt = cutoff
	sc.ready = true
}

func (sc *Scheduler) scanFailed(kind string) {
	sc.ready = false
	log.Printf("[scheduler] %s unavailable, trigger dispatch suspended until a new cutoff is established", kind)
}

func (sc *Scheduler) step() {
	if sc.runContext().Err() != nil {
		return
	}
	if !sc.ready {
		sc.init()
		if !sc.ready {
			return
		}
	}
	sc.runDueScheduledJobs()
	triggers, err := sc.pg.ListEnabledTriggers()
	if err != nil {
		sc.scanFailed("subscriptions")
		return
	}
	sc.fireIntervals(triggers)
	// Consume every event family even when no subscription is enabled.
	for _, scan := range []func([]*db.AgentTrigger){sc.fireFindings, sc.fireGoals, sc.fireTaskTimeouts, sc.fireToolCalls, sc.fireTaskCreates, sc.fireAssetDrifts} {
		if !sc.ready || sc.runContext().Err() != nil {
			return
		}
		scan(triggers)
	}
	if sc.ready && sc.runContext().Err() == nil {
		if _, err := sc.pg.ReconcileTriggerSources(sc.runContext()); err != nil {
			sc.scanFailed("audit source references")
		}
	}
}

type scheduledDelivery struct {
	record   db.TriggerDelivery
	run      triggeredRun
	reporter int64
}

func (sc *Scheduler) candidate(tr *db.AgentTrigger, kind string, e db.TaskEvent, title, message string) scheduledDelivery {
	record := db.TriggerDelivery{TriggerID: tr.ID, AgentKey: tr.AgentKey, Revision: tr.SubscriptionRevision,
		EventKind: kind, EventID: e.NodeID, TaskID: e.TaskID, Outcome: "unknown", Reason: "unconfirmed"}
	if e.OccurredAt.IsZero() || !e.OccurredAt.After(sc.startedAt) {
		record.Outcome, record.Reason = "skipped", "before_scan_cutoff"
	} else if !e.OccurredAt.After(tr.ActiveSince) {
		record.Outcome, record.Reason = "skipped", "before_subscription"
	}
	if kind == "task_timeout" {
		record.EventVersion = e.OccurredAt.UnixMicro()
	}
	return scheduledDelivery{record: record, run: triggeredRun{agentKey: tr.AgentKey, title: title, message: message,
		taskID: e.TaskID, taskDesc: e.TaskDesc, taskGoal: e.TaskGoal, mergeable: e.TaskID > 0}}
}

// Nothing is enqueued unless the cursor and every delivery record committed.
// A lost acknowledgement never permits automatic replay. A pre-input
// interruption is closed on the next cold start.
func (sc *Scheduler) advance(key, prior, next string, items []scheduledDelivery) bool {
	records := make([]db.TriggerDelivery, len(items))
	for i := range items {
		records[i] = items[i].record
	}
	ids, won, err := sc.pg.AdvanceTriggerCursor(key, prior, next, records)
	if err != nil {
		sc.scanFailed(key)
		return false
	}
	if !won {
		return false
	}
	for i, id := range ids {
		if id == 0 {
			continue
		}
		item := items[i]
		item.run.deliveryIDs = []int64{id}
		if item.reporter > 0 {
			sc.s.triggerReporterForDelivery(item.reporter, item.run.taskID, "tool_call", item.run.deliveryIDs)
			continue
		}
		sc.s.enqueueTriggeredRun(item.run)
	}
	return true
}

func (sc *Scheduler) fireIntervals(triggers []*db.AgentTrigger) {
	now := time.Now()
	for _, tr := range triggers {
		if tr.IntervalSec <= 0 || (tr.LastFire != nil && now.Sub(*tr.LastFire) < time.Duration(tr.IntervalSec)*time.Second) {
			continue
		}
		id, err := sc.pg.ReserveTriggerInterval(tr, sc.startedAt)
		if err != nil {
			sc.scanFailed("interval")
			return
		}
		if id == 0 {
			continue
		}
		suffix := "\n\n[This run was triggered by the schedule]" + now.Format(" 2006-01-02 15:04:05 MST")
		sc.s.enqueueTriggeredRun(triggeredRun{agentKey: tr.AgentKey, title: fmt.Sprintf("Scheduled trigger · %s", now.Format("15:04")), message: tr.IntervalMessage + suffix, deliveryIDs: []int64{id}})
	}
}

func (sc *Scheduler) readCursor(key string) (string, int64, bool) {
	raw, err := sc.pg.GetSchedState(key)
	id, parseErr := strconv.ParseInt(raw, 10, 64)
	if err != nil || parseErr != nil || id < 0 {
		sc.scanFailed(key)
		return "", 0, false
	}
	return raw, id, true
}

func (sc *Scheduler) scanAbove(key string, read func(int64) ([]db.TaskEvent, error), collect func(db.TaskEvent) []scheduledDelivery) {
	raw, last, ok := sc.readCursor(key)
	if !ok {
		return
	}
	events, err := read(last)
	if err != nil {
		sc.scanFailed(key)
		return
	}
	var items []scheduledDelivery
	high := last
	for _, e := range events {
		high = max(high, e.NodeID)
		items = append(items, collect(e)...)
	}
	if high > last {
		sc.advance(key, raw, strconv.FormatInt(high, 10), items)
	}
}

func (sc *Scheduler) fireFindings(triggers []*db.AgentTrigger) {
	sc.scanAbove(schedKeyLastFinding, sc.pg.NewFindingsSince, func(e db.TaskEvent) []scheduledDelivery {
		var items []scheduledDelivery
		for _, tr := range triggers {
			if tr.OnFinding {
				items = append(items, sc.candidate(tr, "finding", e, fmt.Sprintf("Finding trigger · task#%d", e.TaskID), tr.FindingMessage+findingTriggerContext(e)))
			}
		}
		return items
	})
}

func (sc *Scheduler) fireTaskCreates(triggers []*db.AgentTrigger) {
	sc.scanAbove(schedKeyLastTaskCreate, sc.pg.NewTasksSince, func(e db.TaskEvent) []scheduledDelivery {
		var items []scheduledDelivery
		for _, tr := range triggers {
			if tr.OnTaskCreate {
				items = append(items, sc.candidate(tr, "task_create", e, fmt.Sprintf("Task-create trigger · task#%d", e.TaskID), tr.TaskCreateMessage+"\n\n[This run was triggered by task creation]"))
			}
		}
		return items
	})
}

func (sc *Scheduler) fireGoals(triggers []*db.AgentTrigger) {
	sc.scanSet(schedKeyFiredGoals, triggers, false)
}

func (sc *Scheduler) fireTaskTimeouts(triggers []*db.AgentTrigger) {
	sc.scanSet(schedKeyFiredTimeouts, triggers, true)
}

func (sc *Scheduler) newTaskTimeouts() []db.TaskEvent {
	if !sc.ready {
		sc.init()
		if !sc.ready {
			return nil
		}
	}
	return sc.scanSet(schedKeyFiredTimeouts, nil, true)
}

// Timeout membership resets after an operator revival, as before. Goals are
// consumed permanently. Persist a sorted set for deterministic CAS comparison.
func (sc *Scheduler) scanSet(key string, triggers []*db.AgentTrigger, timeouts bool) []db.TaskEvent {
	raw, err := sc.pg.GetSchedState(key)
	var ids []int64
	if err != nil || json.Unmarshal([]byte(raw), &ids) != nil || ids == nil {
		sc.scanFailed(key)
		return nil
	}
	var fired map[int64]bool
	if timeouts {
		fired = make(map[int64]bool, len(ids))
	}
	for _, id := range ids {
		if id <= 0 {
			sc.scanFailed(key)
			return nil
		}
		if timeouts {
			fired[id] = true
		}
	}
	var events []db.TaskEvent
	if timeouts {
		events, err = sc.pg.TimeoutMembership(ids)
		ids = make([]int64, 0, len(events))
	} else {
		events, err = sc.pg.UnseenMetGoals(ids)
		if err == nil && len(events) == 0 {
			return nil
		}
	}
	if err != nil {
		sc.scanFailed(key)
		return nil
	}
	var out []db.TaskEvent
	var items []scheduledDelivery
	for _, e := range events {
		ids = append(ids, e.NodeID)
		if fired[e.NodeID] {
			continue
		}
		out = append(out, e)
		for _, tr := range triggers {
			if timeouts && tr.OnTaskTimeout {
				items = append(items, sc.candidate(tr, "task_timeout", e, fmt.Sprintf("Timeout trigger · task#%d", e.TaskID), tr.TaskTimeoutMessage+"\n\n[This run was triggered by a task timeout]"))
			} else if !timeouts && tr.OnGoalMet {
				items = append(items, sc.candidate(tr, "goal_met", e, fmt.Sprintf("Goal trigger · task#%d", e.TaskID), tr.GoalMessage+goalTriggerContext(e)))
			}
		}
	}
	slices.Sort(ids)
	next, _ := json.Marshal(ids)
	if raw == string(next) || !sc.advance(key, raw, string(next), items) {
		return nil
	}
	return out
}

func (sc *Scheduler) fireToolCalls(triggers []*db.AgentTrigger) {
	sc.scanAbove(schedKeyLastToolCall, sc.pg.NewToolCallsSince, func(e db.TaskEvent) []scheduledDelivery {
		if e.ToolIsErr && e.Tool == "report_finding" {
			return nil
		}
		var items []scheduledDelivery
		for _, tr := range triggers {
			if !tr.OnToolCall || !containsFold(tr.ToolNames, e.Tool) {
				continue
			}
			item := sc.candidate(tr, "tool_call", e, fmt.Sprintf("Tool trigger · %s · task#%d", e.Tool, e.TaskID), tr.ToolCallMessage+toolCallTriggerContext(e))
			if item.record.Outcome == "unknown" && tr.AgentKey == db.ReporterAgentKey && e.Tool == "report_finding" && sc.s != nil {
				findingID, nodeID := extractReportFindingIDs(e.ToolOutput)
				if findingID == 0 && nodeID > 0 {
					var err error
					findingID, err = sc.pg.FindingIDByNodeID(nodeID)
					if err != nil {
						item.record.Outcome, item.record.Reason = "failed", "finding_unavailable"
					}
				}
				item.run.findingID = findingID
				if findingID > 0 && sc.s.verifierDispatcher != nil {
					f, err := sc.pg.GetFinding(findingID)
					switch {
					case err != nil || f == nil:
						item.record.Outcome, item.record.Reason = "failed", "finding_unavailable"
					case f.FunnelVerdict == "rejected" || strings.TrimSpace(f.Report) != "" ||
						f.FunnelVerdict == "" || f.FunnelVerdict == "stage0" || f.FunnelVerdict == "unverified":
						item.record.Outcome, item.record.Reason = "skipped", "report_not_due"
					default:
						item.reporter = findingID
					}
				}
			}
			items = append(items, item)
		}
		return items
	})
}

func (sc *Scheduler) fireAssetDrifts(triggers []*db.AgentTrigger) {
	raw, last, ok := sc.readCursor(schedKeyLastAssetDrift)
	if !ok {
		return
	}
	events, err := sc.pg.NewAssetDriftSince(last, 50)
	if err != nil {
		sc.scanFailed(schedKeyLastAssetDrift)
		return
	}
	var items []scheduledDelivery
	var drifted []int64
	high := last
	for _, ev := range events {
		high = max(high, ev.ID)
		live := false
		for _, tr := range triggers {
			if ev.CreatedAt.After(sc.startedAt) && ev.CreatedAt.After(tr.ActiveSince) {
				live = true
			}
			if !tr.OnAssetDrift {
				continue
			}
			suffix := "\n\n[This run was triggered by attack-surface asset drift]" + agent.FrameTriggerData(
				fmt.Sprintf("Drift #%d: %s (%s): %q -> %q [severity=%s, asset_id=%d]", ev.ID, ev.DriftKind, ev.FieldName, ev.OldValue, ev.NewValue, ev.Severity, ev.AssetID))
			items = append(items, sc.candidate(tr, "asset_drift", db.TaskEvent{NodeID: ev.ID, OccurredAt: ev.CreatedAt},
				fmt.Sprintf("Asset drift · %s · asset#%d", ev.DriftKind, ev.AssetID), tr.AssetDriftMessage+suffix))
		}
		if live && ev.AssetID > 0 {
			drifted = append(drifted, ev.AssetID)
		}
	}
	if high > last && sc.advance(schedKeyLastAssetDrift, raw, strconv.FormatInt(high, 10), items) && len(drifted) > 0 {
		sc.s.onHighValueAssetsDiscovered(0, 0, drifted)
	}
}

func (sc *Scheduler) runDueScheduledJobs() {
	if sc == nil || sc.pg == nil || sc.s == nil || sc.s.m == nil {
		return
	}
	if err := sc.pg.SettleScheduledRuns(0); err != nil {
		log.Printf("[scheduler] settling completed runs: %v", err)
	}
	if err := sc.pg.ExpireScheduledClaims(sc.runContext()); err != nil {
		log.Printf("[scheduler] failed to expire interrupted claims: %v", err)
		return
	}
	jobs, err := sc.pg.ClaimDueScheduledJobs(10)
	if err != nil {
		log.Printf("[scheduler] failed to record due schedule receipts: %v", err)
		return
	}
	for _, job := range jobs {
		if sc.runContext().Err() != nil {
			return
		}
		if _, err := sc.s.executeScheduledJob(job); err != nil {
			log.Printf("[scheduler] job %d (%s) failed: %v", job.ID, job.Name, err)
		}
	}
}

func findingTriggerContext(e db.TaskEvent) string {
	return "\n\n[This run was triggered by a task finding]" +
		agent.FrameTriggerData(fmt.Sprintf("Finding: [%s/%s] %s", e.VulnClass, e.Severity, e.Summary))
}

func goalTriggerContext(e db.TaskEvent) string {
	return "\n\n[This run was triggered by a task goal completion]" +
		agent.FrameTriggerData("Goal met: "+e.Summary)
}

func toolCallTriggerContext(e db.TaskEvent) string {
	errTag := ""
	if e.ToolIsErr {
		errTag = "[error] "
	}
	return "\n\n[This run was triggered by a tool call]" + agent.FrameTriggerData(
		fmt.Sprintf("Tool: %s\nInput: %s\nOutput: %s%s", e.Tool, trunc(e.ToolInput, 1500), errTag, trunc(e.ToolOutput, 1500)))
}

// containsFold reports whether name is in set (case-insensitive).
func containsFold(set []string, name string) bool {
	for _, s := range set {
		if strings.EqualFold(s, name) {
			return true
		}
	}
	return false
}

// trunc caps s to max runes, appending an ellipsis + original length when cut.
func trunc(s string, max int) string {
	r := []rune(s)
	if len(r) <= max {
		return s
	}
	return string(r[:max]) + fmt.Sprintf("…(truncated, %d chars in total)", len(r))
}

func (sc *Scheduler) mustState(key string) string {
	v, err := sc.pg.GetSchedState(key)
	if err != nil {
		sc.scanFailed(key)
		return ""
	}
	return v
}
