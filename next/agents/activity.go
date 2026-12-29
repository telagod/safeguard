package agents

import (
	"context"
	"encoding/json"
	"fmt"

	"github.com/telagod/safeguard/next/store"
)

// activitySSEChannel is the internal pub-sub key for global activity events.
const activitySSEChannel = "__activity__"

// AutonomyMode returns the effective autonomy mode ("full_auto" or "supervised").
func (s *Service) AutonomyMode(ctx context.Context) string {
	mode := s.mgr.Settings().Current(ctx).Agents.AutonomyMode
	if mode == "" {
		return "full_auto"
	}
	return mode
}

// IsFullAuto reports whether bots act immediately without human approval cards.
func (s *Service) IsFullAuto(ctx context.Context) bool {
	return s.AutonomyMode(ctx) == "full_auto"
}

// RecordActivity persists an observable action and pushes it to activity SSE subscribers + audit log.
func (s *Service) RecordActivity(ctx context.Context, botID, kind, summary, runID, itemID string, detail any) *store.Activity {
	botName := ""
	if botID != "" {
		if b, err := s.st.GetBot(context.Background(), botID); err == nil {
			botName = b.Title
		}
	}
	detailJSON, _ := json.Marshal(detail)
	if len(detailJSON) == 0 || string(detailJSON) == "null" {
		detailJSON = []byte("{}")
	}
	// Cap detail size to keep SSE frames lean.
	const maxDetail = 4000
	detailStr := string(detailJSON)
	if len(detailStr) > maxDetail {
		detailStr = detailStr[:maxDetail] + "..."
	}
	a := &store.Activity{
		BotID: botID, BotName: botName, Kind: kind,
		Summary: truncRunes(summary, 600), Detail: detailStr, RunID: runID, ItemID: itemID,
	}
	if err := s.st.InsertActivity(context.Background(), a); err != nil {
		// Non-fatal for the action itself, but surface in audit.
		_ = s.st.InsertAudit(context.Background(), "system", "activity.persist_failed", botID, err.Error())
	}
	s.publishActivitySSE(a)
	// Mirror into immutable audit trail for compliance.
	auditDetail := a.Summary
	if botID != "" {
		auditDetail = fmt.Sprintf("bot=%s %s", botID, auditDetail)
	}
	s.auditAgent(ctx, "bot:"+botName, "autonomy."+kind, firstNonEmptyStr(runID, itemID, botID), auditDetail)
	return a
}

func (s *Service) publishActivitySSE(a *store.Activity) {
	cs := s.chatStateFor(activitySSEChannel)
	ev := map[string]any{"type": "activity", "activity": a}
	cs.mu.Lock()
	for ch := range cs.subs {
		select {
		case ch <- ev:
		default:
		}
	}
	cs.mu.Unlock()
}

func firstNonEmptyStr(vals ...string) string {
	for _, v := range vals {
		if v != "" {
			return v
		}
	}
	return ""
}

// ActivitySubs exposes the global activity pub-sub (for HTTP SSE).
type ActivitySubs struct {
	svc *Service
}

func (a *ActivitySubs) Subscribe(ch chan map[string]any) {
	cs := a.svc.chatStateFor(activitySSEChannel)
	cs.mu.Lock()
	cs.subs[ch] = struct{}{}
	cs.mu.Unlock()
}

func (a *ActivitySubs) Unsubscribe(ch chan map[string]any) {
	cs := a.svc.chatStateFor(activitySSEChannel)
	cs.mu.Lock()
	delete(cs.subs, ch)
	cs.mu.Unlock()
}

// ActivityState returns a handle for activity SSE subscriptions.
func (s *Service) ActivityState() *ActivitySubs { return &ActivitySubs{svc: s} }

// ServeActivitySSE streams activity events (snapshot + live) for HTTP clients.
func (s *Service) ServeActivitySSE(ctx context.Context, sub *ActivitySubs, ch chan map[string]any, write func(map[string]any) error) error {
	sub.Subscribe(ch)
	defer sub.Unsubscribe(ch)
	for {
		select {
		case <-ctx.Done():
			return nil
		case ev := <-ch:
			if err := write(ev); err != nil {
				return err
			}
		}
	}
}
