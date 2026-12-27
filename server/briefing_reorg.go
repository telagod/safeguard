package server

import (
	"log"
	"strconv"
	"strings"

	"github.com/telagod/safeguard/db"
)

// reorganizeLivingBriefingsOnce is a one-time startup migration that reconciles
// existing stored briefings with the current origin-aware funnel:
//   - briefings whose scope still resolves (active task, company, finding, or
//     global findings) are rebuilt deterministically from the funnel;
//   - historical briefings whose source scope was deleted have their stored loot
//     re-classified/filtered and their body/counters regenerated in place.
//
// It is guarded by a settings flag so it runs exactly once per database.
func (s *Server) reorganizeLivingBriefingsOnce() {
	if s == nil || s.m == nil || s.m.pg == nil {
		return
	}
	const flag = "living_briefings_reorg_v4"
	if v, _, _ := s.m.pg.GetSetting(flag); v == "true" {
		return
	}
	reports, err := s.m.pg.ListActionReportsFiltered(0, 0, "", "", 200)
	if err != nil {
		log.Printf("[briefing-reorg] list action reports: %v", err)
		return
	}
	if len(reports) == 0 {
		_ = s.m.pg.SetSetting(flag, "true")
		return
	}
	langCode := s.m.EffectiveReportLanguage()
	rebuilt, reconciled, skipped := 0, 0, 0
	for _, rep := range reports {
		if rep == nil || rep.ScopeKey == "" || rep.IsFindingReport() || strings.EqualFold(strings.TrimSpace(rep.Status), "archived") {
			continue
		}
		deterministic, ok := s.rebuildBriefingFromScope(rep, langCode)
		if ok && deterministic != nil {
			if _, uerr := s.m.pg.UpsertLivingActionReportLang(deterministic, langCode); uerr != nil {
				log.Printf("[briefing-reorg] rebuild report #%d (%s): %v", rep.ID, rep.ScopeKey, uerr)
				skipped++
				continue
			}
			rebuilt++
			continue
		}
		out := db.ReorganizeStoredActionReport(rep, langCode)
		if out == nil {
			skipped++
			continue
		}
		if err := s.m.pg.SaveReorganizedActionReport(out); err != nil {
			log.Printf("[briefing-reorg] reconcile report #%d (%s): %v", rep.ID, rep.ScopeKey, err)
			skipped++
			continue
		}
		reconciled++
	}
	if err := s.m.pg.SetSetting(flag, "true"); err != nil {
		log.Printf("[briefing-reorg] persist flag: %v", err)
		return
	}
	log.Printf("[briefing-reorg] reorganized %d briefing(s): %d rebuilt from funnel, %d reconciled, %d skipped", len(reports), rebuilt, reconciled, skipped)
}

// rebuildBriefingFromScope returns a deterministic briefing when the stored
// report's scope still resolves to findings. Historical scopes whose task /
// company / finding no longer exists return ok=false so the caller reconciles
// the stored loot instead.
func (s *Server) rebuildBriefingFromScope(rep *db.ActionReport, langCode string) (*db.ActionReport, bool) {
	if rep == nil {
		return nil, false
	}
	scope := strings.TrimSpace(rep.ScopeKey)
	var taskID, companyID int64
	var findingIDs []int64
	switch {
	case strings.HasPrefix(scope, "finding:"):
		id, err := strconv.ParseInt(strings.TrimPrefix(scope, "finding:"), 10, 64)
		if err != nil || id <= 0 {
			return nil, false
		}
		f, ferr := s.m.pg.GetFinding(id)
		if ferr != nil || f == nil {
			return nil, false
		}
		findingIDs = []int64{id}
	case strings.HasPrefix(scope, "task:"):
		id, err := strconv.ParseInt(strings.TrimPrefix(scope, "task:"), 10, 64)
		if err != nil || id <= 0 {
			return nil, false
		}
		t, terr := s.m.pg.GetTask(id)
		if terr != nil || t == nil {
			return nil, false
		}
		taskID = id
	case strings.HasPrefix(scope, "company:"):
		id, err := strconv.ParseInt(strings.TrimPrefix(scope, "company:"), 10, 64)
		if err != nil || id <= 0 {
			return nil, false
		}
		companyID = id
	case scope == "global":
		// Only explicit global scope resolves all active findings.
	case scope == "" || strings.HasPrefix(scope, "selection:"):
		// The exact selection is represented by a digest. Never fall back to
		// every finding in its task when rebuilding from stored material.
		return nil, false
	default:
		if rep.FindingID != nil && *rep.FindingID > 0 {
			findingIDs = []int64{*rep.FindingID}
		} else if rep.TaskID != nil && *rep.TaskID > 0 {
			if t, terr := s.m.pg.GetTask(*rep.TaskID); terr == nil && t != nil {
				taskID = *rep.TaskID
			}
		} else {
			return nil, false
		}
	}
	in, err := s.m.pg.AssembleLivingBriefingInputsLang(taskID, companyID, findingIDs, rep.Title, langCode)
	if err != nil || in == nil {
		return nil, false
	}
	if len(in.Findings) == 0 {
		return nil, false
	}
	built := db.BuildDeterministicLivingBriefingLang(in, rep.Audience, langCode)
	if built == nil {
		return nil, false
	}
	if scope != "" {
		built.ScopeKey = scope
	}
	if strings.TrimSpace(built.Title) == "" {
		built.Title = rep.Title
	}
	return built, true
}
