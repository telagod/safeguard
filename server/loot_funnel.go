package server

import (
	"context"
	"encoding/json"
	"errors"
	"net/http"
	"strconv"
	"strings"
	"time"

	"github.com/telagod/safeguard/db"
)

type lootHTTPStatusError struct {
	code int
	msg  string
}

func (e *lootHTTPStatusError) Error() string { return e.msg }

func classifyLootEnqueueError(qerr error) error {
	msg := qerr.Error()
	switch {
	case strings.Contains(msg, "disabled") || strings.Contains(msg, "missing"):
		return &lootHTTPStatusError{code: 409, msg: msg}
	case strings.Contains(msg, "LLM") || strings.Contains(msg, "unavailable") || strings.Contains(msg, "provider") || strings.Contains(msg, "shutting down"):
		return &lootHTTPStatusError{code: 503, msg: msg}
	default:
		return &lootHTTPStatusError{code: 500, msg: msg}
	}
}

func writeLootErr(w http.ResponseWriter, err error) {
	var se *lootHTTPStatusError
	if errors.As(err, &se) {
		writeErr(w, se.code, se.msg)
		return
	}
	writeErr(w, 500, err.Error())
}

func (s *Server) lootFunnelHandler(w http.ResponseWriter, r *http.Request) {
	if s.m == nil || s.m.pg == nil {
		writeErr(w, 503, "database unavailable")
		return
	}
	q := r.URL.Query()
	var taskID int64
	if raw := strings.TrimSpace(q.Get("task_id")); raw != "" && raw != "all" {
		v, err := strconv.ParseInt(raw, 10, 64)
		if err != nil || v < 0 {
			writeErr(w, 400, "invalid task_id")
			return
		}
		taskID = v
	}
	var findingID int64
	if raw := strings.TrimSpace(q.Get("finding_id")); raw != "" && raw != "all" {
		v, err := strconv.ParseInt(raw, 10, 64)
		if err != nil || v <= 0 {
			writeErr(w, 400, "invalid finding_id")
			return
		}
		findingID = v
	}
	resp, err := s.m.pg.BuildLootFunnel(db.LootFunnelFilter{
		TaskID:    taskID,
		FindingID: findingID,
		Stage:     strings.TrimSpace(q.Get("stage")),
		Category:  strings.TrimSpace(q.Get("category")),
		Provider:  strings.TrimSpace(q.Get("provider")),
		Origin:    strings.TrimSpace(q.Get("origin")),
		Query:     strings.TrimSpace(q.Get("q")),
	})
	if err != nil {
		writeErr(w, 500, err.Error())
		return
	}
	if s.lootVerify != nil {
		snap := s.lootVerify.Snapshot()
		resp.AgentQueue = &snap
		s.overlayLootQueueState(resp.Items)
	}
	writeJSON(w, 200, resp)
}

type singleLootVerifyRequest struct {
	FindingID   int64  `json:"finding_id"`
	SecretSHA16 string `json:"secret_sha16"`
	DedupKey    string `json:"dedup_key"`
	Mode        string `json:"mode"` // "agent" (default) | "fast"
}

type sweepLootVerifyRequest struct {
	TaskID          int64  `json:"task_id"`
	Stage           string `json:"stage"`
	Category        string `json:"category"`
	Provider        string `json:"provider"`
	Limit           int    `json:"limit"`
	IncludeReverify bool   `json:"include_reverify"`
}

func (s *Server) triggerSingleLootVerify(ctx context.Context, req singleLootVerifyRequest) (int, map[string]any, error) {
	if s == nil || s.m == nil || s.m.pg == nil {
		return 0, nil, &lootHTTPStatusError{code: 503, msg: "database unavailable"}
	}
	if req.FindingID <= 0 {
		return 0, nil, &lootHTTPStatusError{code: 400, msg: "finding_id must be positive"}
	}
	f, err := s.m.pg.GetFinding(req.FindingID)
	if err != nil {
		return 0, nil, &lootHTTPStatusError{code: 500, msg: err.Error()}
	}
	if f == nil {
		return 0, nil, &lootHTTPStatusError{code: 404, msg: "finding not found"}
	}

	if strings.EqualFold(strings.TrimSpace(req.Mode), "fast") {
		vctx, cancel := context.WithTimeout(ctx, 25*time.Second)
		defer cancel()
		run, updated, verr := s.verifyFindingByID(vctx, req.FindingID, "")
		if verr != nil {
			return 0, nil, &lootHTTPStatusError{code: 500, msg: verr.Error()}
		}
		var fDTO *FindingDTO
		if updated != nil {
			assets := s.resolveFindingAssets([]*db.DBFinding{updated})
			d := findingFromDB(updated, assets)
			fDTO = &d
		}
		return 200, map[string]any{
			"status":  "completed",
			"mode":    "fast",
			"run":     run,
			"finding": fDTO,
		}, nil
	}

	if s.lootVerify == nil {
		s.lootVerify = newLootVerifyQueue(s)
	}

	targetItem := db.LootFunnelItem{
		DedupKey:    firstNonEmptyStr(req.DedupKey, "surf:f"+strconv.FormatInt(f.ID, 10)),
		SecretSHA16: strings.TrimSpace(req.SecretSHA16),
		Category:    f.FindingCategory,
		VulnClass:   f.VulnClass,
		Target:      s.resolveFindingTargetURL(f),
		FindingID:   f.ID,
		TaskID:      f.TaskID,
		FindingName: f.Name,
	}
	if resp, ferr := s.m.pg.BuildLootFunnel(db.LootFunnelFilter{FindingID: req.FindingID, Stage: "all"}); ferr == nil && resp != nil {
		for _, it := range resp.Items {
			if req.DedupKey != "" && it.DedupKey == req.DedupKey {
				targetItem = it
				break
			}
			if req.SecretSHA16 != "" && strings.EqualFold(it.SecretSHA16, req.SecretSHA16) {
				targetItem = it
				break
			}
			if targetItem.DedupKey == "surf:f"+strconv.FormatInt(f.ID, 10) {
				targetItem = it
			}
		}
	}

	st, convID, qerr := s.lootVerify.Enqueue(targetItem, f)
	if qerr != nil {
		return 0, nil, classifyLootEnqueueError(qerr)
	}

	snap := s.lootVerify.Snapshot()
	return 202, map[string]any{
		"status":          st,
		"mode":            "agent",
		"dedup_key":       targetItem.DedupKey,
		"conversation_id": convID,
		"agent_queue":     snap,
	}, nil
}

func (s *Server) triggerSweepLootVerify(req sweepLootVerifyRequest) (int, map[string]any, error) {
	if s == nil || s.m == nil || s.m.pg == nil {
		return 0, nil, &lootHTTPStatusError{code: 503, msg: "database unavailable"}
	}
	stage := strings.TrimSpace(req.Stage)
	if stage == "" {
		stage = "unverified"
	}
	limit := req.Limit
	if limit <= 0 {
		limit = 30
	} else if limit > 100 {
		limit = 100
	}

	resp, err := s.m.pg.BuildLootFunnel(db.LootFunnelFilter{
		TaskID:   req.TaskID,
		Stage:    stage,
		Category: strings.TrimSpace(req.Category),
		Provider: strings.TrimSpace(req.Provider),
	})
	if err != nil {
		return 0, nil, &lootHTTPStatusError{code: 500, msg: err.Error()}
	}
	if s.lootVerify == nil {
		s.lootVerify = newLootVerifyQueue(s)
	}

	queued := 0
	alreadyActive := 0
	candidates := 0
	findingCache := map[int64]*db.DBFinding{}

	for _, it := range resp.Items {
		if candidates >= limit {
			break
		}
		if !req.IncludeReverify && it.VerifiedBy == "agent" && it.ActualRequest != "" && it.Qualification != "sealed" {
			continue
		}
		if (stage == "all" || stage == "") && !req.IncludeReverify && it.Stage == "rejected" {
			continue
		}
		candidates++
		if s.lootVerify.IsVerifying(it.DedupKey) {
			alreadyActive++
			continue
		}
		f, cached := findingCache[it.FindingID]
		if !cached {
			loaded, ferr := s.m.pg.GetFinding(it.FindingID)
			if ferr == nil {
				f = loaded
			}
			findingCache[it.FindingID] = f
		}
		_, _, qerr := s.lootVerify.Enqueue(it, f)
		if qerr != nil {
			if queued == 0 && alreadyActive == 0 {
				return 0, nil, classifyLootEnqueueError(qerr)
			}
			break
		}
		queued++
	}

	snap := s.lootVerify.Snapshot()
	return 202, map[string]any{
		"queued":         queued,
		"already_active": alreadyActive,
		"candidates":     candidates,
		"agent_queue":    snap,
	}, nil
}

func (s *Server) lootVerifyHandler(w http.ResponseWriter, r *http.Request) {
	if s.m == nil || s.m.pg == nil {
		writeErr(w, 503, "database unavailable")
		return
	}
	var req singleLootVerifyRequest
	if err := json.NewDecoder(r.Body).Decode(&req); err != nil {
		writeErr(w, 400, "invalid JSON request body")
		return
	}
	code, payload, err := s.triggerSingleLootVerify(r.Context(), req)
	if err != nil {
		writeLootErr(w, err)
		return
	}
	writeJSON(w, code, payload)
}

func (s *Server) lootSweepHandler(w http.ResponseWriter, r *http.Request) {
	if s.m == nil || s.m.pg == nil {
		writeErr(w, 503, "database unavailable")
		return
	}
	var req sweepLootVerifyRequest
	_ = json.NewDecoder(r.Body).Decode(&req)
	code, payload, err := s.triggerSweepLootVerify(req)
	if err != nil {
		writeLootErr(w, err)
		return
	}
	writeJSON(w, code, payload)
}
