package server

import (
	"context"
	"encoding/json"
	"net/http"
	"slices"
	"strconv"
	"strings"
	"time"

	"github.com/telagod/safeguard/db"
)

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
	resp, err := s.m.pg.BuildLootFunnel(db.LootFunnelFilter{
		TaskID:   taskID,
		Stage:    strings.TrimSpace(q.Get("stage")),
		Category: strings.TrimSpace(q.Get("category")),
		Provider: strings.TrimSpace(q.Get("provider")),
		Query:    strings.TrimSpace(q.Get("q")),
	})
	if err != nil {
		writeErr(w, 500, err.Error())
		return
	}
	if s.lootVerify != nil {
		snap := s.lootVerify.Snapshot()
		resp.AgentQueue = &snap
		for i := range resp.Items {
			resp.Items[i].Verifying = s.lootVerify.IsVerifying(resp.Items[i].DedupKey)
		}
	}
	writeJSON(w, 200, resp)
}

func (s *Server) lootVerifyHandler(w http.ResponseWriter, r *http.Request) {
	if s.m == nil || s.m.pg == nil {
		writeErr(w, 503, "database unavailable")
		return
	}
	var req struct {
		FindingID   int64  `json:"finding_id"`
		SecretSHA16 string `json:"secret_sha16"`
		DedupKey    string `json:"dedup_key"`
		Mode        string `json:"mode"` // "agent" (default) | "fast"
	}
	if err := json.NewDecoder(r.Body).Decode(&req); err != nil {
		writeErr(w, 400, "invalid JSON request body")
		return
	}
	if req.FindingID <= 0 {
		writeErr(w, 400, "finding_id must be positive")
		return
	}
	f, err := s.m.pg.GetFinding(req.FindingID)
	if err != nil {
		writeErr(w, 500, err.Error())
		return
	}
	if f == nil {
		writeErr(w, 404, "finding not found")
		return
	}

	if strings.EqualFold(strings.TrimSpace(req.Mode), "fast") {
		ctx, cancel := context.WithTimeout(r.Context(), 25*time.Second)
		defer cancel()
		run, updated, verr := s.verifyFindingByID(ctx, req.FindingID, "")
		if verr != nil {
			writeErr(w, 500, verr.Error())
			return
		}
		var fDTO *FindingDTO
		if updated != nil {
			assets := s.resolveFindingAssets([]*db.DBFinding{updated})
			d := findingFromDB(updated, assets)
			fDTO = &d
		}
		writeJSON(w, 200, map[string]any{
			"status":  "completed",
			"mode":    "fast",
			"run":     run,
			"finding": fDTO,
		})
		return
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
	var taskIDFilter int64
	if f.TaskID != nil {
		taskIDFilter = *f.TaskID
	}
	if resp, ferr := s.m.pg.BuildLootFunnel(db.LootFunnelFilter{TaskID: taskIDFilter, Stage: "all"}); ferr == nil && resp != nil {
		for _, it := range resp.Items {
			matchesFinding := it.FindingID == req.FindingID || slices.Contains(it.FindingIDs, req.FindingID)
			if !matchesFinding {
				continue
			}
			if req.DedupKey != "" && it.DedupKey == req.DedupKey {
				targetItem = it
				break
			}
			if req.SecretSHA16 != "" && it.SecretSHA16 == req.SecretSHA16 {
				targetItem = it
				break
			}
			targetItem = it
		}
	}

	st, convID, qerr := s.lootVerify.Enqueue(targetItem, f)
	if qerr != nil {
		msg := qerr.Error()
		switch {
		case strings.Contains(msg, "disabled") || strings.Contains(msg, "missing"):
			writeErr(w, 409, msg)
		case strings.Contains(msg, "LLM") || strings.Contains(msg, "unavailable") || strings.Contains(msg, "provider") || strings.Contains(msg, "shutting down"):
			writeErr(w, 503, msg)
		default:
			writeErr(w, 500, msg)
		}
		return
	}

	snap := s.lootVerify.Snapshot()
	writeJSON(w, 202, map[string]any{
		"status":          st,
		"mode":            "agent",
		"dedup_key":       targetItem.DedupKey,
		"conversation_id": convID,
		"agent_queue":     snap,
	})
}

func (s *Server) lootSweepHandler(w http.ResponseWriter, r *http.Request) {
	if s.m == nil || s.m.pg == nil {
		writeErr(w, 503, "database unavailable")
		return
	}
	var req struct {
		TaskID          int64  `json:"task_id"`
		Stage           string `json:"stage"`
		Category        string `json:"category"`
		Provider        string `json:"provider"`
		Limit           int    `json:"limit"`
		IncludeReverify bool   `json:"include_reverify"`
	}
	_ = json.NewDecoder(r.Body).Decode(&req)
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
		writeErr(w, 500, err.Error())
		return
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
		if !req.IncludeReverify && it.VerifiedBy == "agent" && it.ActualRequest != "" {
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
				msg := qerr.Error()
				switch {
				case strings.Contains(msg, "disabled") || strings.Contains(msg, "missing"):
					writeErr(w, 409, msg)
				case strings.Contains(msg, "LLM") || strings.Contains(msg, "unavailable") || strings.Contains(msg, "provider") || strings.Contains(msg, "shutting down"):
					writeErr(w, 503, msg)
				default:
					writeErr(w, 500, msg)
				}
				return
			}
			break
		}
		queued++
	}

	snap := s.lootVerify.Snapshot()
	writeJSON(w, 202, map[string]any{
		"queued":         queued,
		"already_active": alreadyActive,
		"candidates":     candidates,
		"agent_queue":    snap,
	})
}
