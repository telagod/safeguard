// Package server implements the minimal REST + SSE HTTP API for safeguard-next
// using only the Go standard library.
package server

import (
	"context"
	"encoding/json"
	"errors"
	"io"
	"net/http"
	"strconv"
	"strings"
	"time"

	"github.com/telagod/safeguard/kernel/orch"
	"github.com/telagod/safeguard/next/manager"
	"github.com/telagod/safeguard/next/models"
	"github.com/telagod/safeguard/next/store"
)

// Server holds the HTTP handler dependencies.
type Server struct {
	Store   *store.Store
	Models  *models.Manager
	Manager *manager.Manager
	// StaticFS serves the embedded SPA (optional; if nil, API-only mode).
	StaticFS http.FileSystem
}

// New builds the http.Handler with all routes registered.
func New(s *Server) http.Handler {
	mux := http.NewServeMux()

	// Health
	mux.HandleFunc("GET /api/health", s.handleHealth)

	// Models
	mux.HandleFunc("GET /api/models", s.handleListModels)
	mux.HandleFunc("POST /api/models", s.handleCreateModel)
	mux.HandleFunc("POST /api/models/{id}/default", s.handleSetDefaultModel)
	mux.HandleFunc("DELETE /api/models/{id}", s.handleDeleteModel)

	// Runs
	mux.HandleFunc("GET /api/runs", s.handleListRuns)
	mux.HandleFunc("POST /api/runs", s.handleCreateRun)
	mux.HandleFunc("GET /api/runs/{id}", s.handleGetRun)
	mux.HandleFunc("POST /api/runs/{id}/stop", s.handleStopRun)
	mux.HandleFunc("POST /api/runs/{id}/scope", s.handleAddScope)
	mux.HandleFunc("GET /api/runs/{id}/loot", s.handleRunLoot)
	mux.HandleFunc("GET /api/runs/{id}/report", s.handleRunReport)
	mux.HandleFunc("GET /api/runs/{id}/events", s.handleRunEvents)
	mux.HandleFunc("GET /api/runs/{id}/stream", s.handleRunStream)

	// SPA static files (everything not under /api/)
	if s.StaticFS != nil {
		mux.Handle("/", spaHandler(s.StaticFS))
	}
	return corsJSON(mux)
}

func corsJSON(next http.Handler) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Access-Control-Allow-Origin", "*")
		w.Header().Set("Access-Control-Allow-Headers", "Content-Type, Authorization")
		w.Header().Set("Access-Control-Allow-Methods", "GET, POST, DELETE, OPTIONS")
		if r.Method == http.MethodOptions {
			w.WriteHeader(http.StatusNoContent)
			return
		}
		next.ServeHTTP(w, r)
	})
}

func spaHandler(fsys http.FileSystem) http.Handler {
	fileServer := http.FileServer(fsys)
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		p := strings.TrimPrefix(r.URL.Path, "/")
		if p != "" {
			f, err := fsys.Open(p)
			if err == nil {
				_ = f.Close()
				fileServer.ServeHTTP(w, r)
				return
			}
		}
		// SPA fallback to index.html
		r2 := r.Clone(r.Context())
		r2.URL.Path = "/"
		fileServer.ServeHTTP(w, r2)
	})
}

func writeJSON(w http.ResponseWriter, status int, v any) {
	w.Header().Set("Content-Type", "application/json; charset=utf-8")
	w.WriteHeader(status)
	_ = json.NewEncoder(w).Encode(v)
}

func writeErr(w http.ResponseWriter, status int, msg string) {
	writeJSON(w, status, map[string]any{"error": msg})
}

func decodeJSON(r *http.Request, dst any) error {
	defer r.Body.Close()
	b, err := io.ReadAll(io.LimitReader(r.Body, 2<<20))
	if err != nil {
		return err
	}
	if len(b) == 0 {
		return nil
	}
	return json.Unmarshal(b, dst)
}

// --- Handlers ---

func (s *Server) handleHealth(w http.ResponseWriter, r *http.Request) {
	out := map[string]any{"ok": true, "service": "safeguard-next", "time": time.Now().UTC()}
	ctx, cancel := context.WithTimeout(r.Context(), 3*time.Second)
	defer cancel()
	if rh, err := s.Manager.RunnerHealth(ctx); err == nil {
		out["runner"] = rh
	} else {
		out["runner_error"] = err.Error()
	}
	writeJSON(w, http.StatusOK, out)
}

func (s *Server) handleListModels(w http.ResponseWriter, r *http.Request) {
	list, err := s.Models.List(r.Context())
	if err != nil {
		writeErr(w, 500, err.Error())
		return
	}
	writeJSON(w, 200, map[string]any{"items": list})
}

func (s *Server) handleCreateModel(w http.ResponseWriter, r *http.Request) {
	var in models.Input
	if err := decodeJSON(r, &in); err != nil {
		writeErr(w, 400, "invalid json: "+err.Error())
		return
	}
	c, err := s.Models.Create(r.Context(), in)
	if err != nil {
		writeErr(w, 400, err.Error())
		return
	}
	writeJSON(w, 201, c.View())
}

func (s *Server) handleSetDefaultModel(w http.ResponseWriter, r *http.Request) {
	id, _ := strconv.ParseInt(r.PathValue("id"), 10, 64)
	if id <= 0 {
		writeErr(w, 400, "invalid id")
		return
	}
	if err := s.Models.SetDefault(r.Context(), id); err != nil {
		writeErr(w, 400, err.Error())
		return
	}
	writeJSON(w, 200, map[string]bool{"ok": true})
}

func (s *Server) handleDeleteModel(w http.ResponseWriter, r *http.Request) {
	id, _ := strconv.ParseInt(r.PathValue("id"), 10, 64)
	if err := s.Models.Delete(r.Context(), id); err != nil {
		writeErr(w, 500, err.Error())
		return
	}
	writeJSON(w, 200, map[string]bool{"ok": true})
}

func (s *Server) handleListRuns(w http.ResponseWriter, r *http.Request) {
	list, err := s.Store.ListRuns(r.Context(), 50)
	if err != nil {
		writeErr(w, 500, err.Error())
		return
	}
	if list == nil {
		list = []*store.Run{}
	}
	// Attach verified loot counts for cards on the list view.
	type runCard struct {
		*store.Run
		VerifiedCount int `json:"verified_count"`
	}
	cards := make([]runCard, 0, len(list))
	for _, run := range list {
		loot, _ := s.Store.ListLoot(r.Context(), run.ID)
		vc := 0
		for _, l := range loot {
			if l.Verdict == string(orch.VerdictVerified) {
				vc++
			}
		}
		cards = append(cards, runCard{run, vc})
	}
	writeJSON(w, 200, map[string]any{"items": cards})
}

func (s *Server) handleCreateRun(w http.ResponseWriter, r *http.Request) {
	var in manager.CreateInput
	if err := decodeJSON(r, &in); err != nil {
		writeErr(w, 400, "invalid json: "+err.Error())
		return
	}
	run, err := s.Manager.Create(r.Context(), in)
	if err != nil {
		code := 400
		if strings.Contains(err.Error(), "model not configured") {
			code = 400
		}
		writeErr(w, code, err.Error())
		return
	}
	writeJSON(w, 201, run)
}

func (s *Server) handleGetRun(w http.ResponseWriter, r *http.Request) {
	id := r.PathValue("id")
	run, err := s.Store.GetRun(r.Context(), id)
	if err != nil {
		if errors.Is(err, store.ErrNotFound) {
			writeErr(w, 404, "run not found")
			return
		}
		writeErr(w, 500, err.Error())
		return
	}
	loot, _ := s.Store.ListLoot(r.Context(), run.ID)
	var verified []*store.Loot
	var excluded []*store.Loot
	for _, l := range loot {
		if l.Verdict == string(orch.VerdictVerified) {
			verified = append(verified, l)
		} else {
			excluded = append(excluded, l)
		}
	}
	writeJSON(w, 200, map[string]any{
		"run":      run,
		"verified": nonNil(verified),
		"excluded": nonNil(excluded),
	})
}

func nonNil(in []*store.Loot) []*store.Loot {
	if in == nil {
		return []*store.Loot{}
	}
	return in
}

func (s *Server) handleStopRun(w http.ResponseWriter, r *http.Request) {
	id := r.PathValue("id")
	if err := s.Manager.Stop(r.Context(), id); err != nil {
		writeErr(w, 400, err.Error())
		return
	}
	writeJSON(w, 200, map[string]bool{"ok": true})
}

func (s *Server) handleAddScope(w http.ResponseWriter, r *http.Request) {
	id := r.PathValue("id")
	var body struct {
		Domains           []string `json:"domains"`
		CIDRs             []string `json:"cidrs"`
		AllowPublicEgress bool     `json:"allow_public_egress"`
	}
	if err := decodeJSON(r, &body); err != nil {
		writeErr(w, 400, err.Error())
		return
	}
	run, err := s.Manager.AddScope(r.Context(), id, body.Domains, body.CIDRs, body.AllowPublicEgress)
	if err != nil {
		writeErr(w, 400, err.Error())
		return
	}
	writeJSON(w, 200, run)
}

func (s *Server) handleRunLoot(w http.ResponseWriter, r *http.Request) {
	id := r.PathValue("id")
	loot, err := s.Store.ListLoot(r.Context(), id)
	if err != nil {
		writeErr(w, 500, err.Error())
		return
	}
	writeJSON(w, 200, map[string]any{"items": nonNil(loot)})
}

func (s *Server) handleRunReport(w http.ResponseWriter, r *http.Request) {
	id := r.PathValue("id")
	run, err := s.Store.GetRun(r.Context(), id)
	if err != nil {
		writeErr(w, 404, "run not found")
		return
	}
	loot, lerr := s.Store.ListLoot(r.Context(), id)
	if lerr != nil {
		writeErr(w, 503, "loot 数据不可用："+lerr.Error())
		return
	}
	var verified, excluded []orch.Verdict
	for _, l := range loot {
		v := orch.Verdict{
			Key: l.DedupKey, Target: l.Target, VulnClass: l.VulnClass, Plain: l.Plain,
			Fix: l.Fix, PoCEvidence: l.Evidence, Reason: l.Reason, Occurrences: l.Occurrences,
			Status: orch.VerdictStatus(l.Verdict), SpendUSD: l.SpendUSD, SpendKnown: l.SpendKnown,
		}
		if l.Verdict == string(orch.VerdictVerified) {
			verified = append(verified, v)
		} else {
			excluded = append(excluded, v)
		}
	}
	rep := orch.Report{
		Target: run.Target, Done: run.Status == store.RunStatusDone, StopReason: run.StopReason,
		Rounds: run.Rounds, Restarts: run.Restarts, Interventions: 0,
		Verified: verified, Excluded: excluded,
	}
	md, leads := orch.Render(rep)
	if r.URL.Query().Get("format") == "json" {
		writeJSON(w, 200, map[string]any{"report_md": md, "open_leads_md": leads})
		return
	}
	w.Header().Set("Content-Type", "text/markdown; charset=utf-8")
	_, _ = io.WriteString(w, "# 战果报告\n\n"+strings.TrimPrefix(md, "# 战果报告\n\n")+"\n---\n\n"+leads)
}

func (s *Server) handleRunEvents(w http.ResponseWriter, r *http.Request) {
	id := r.PathValue("id")
	after, _ := strconv.ParseInt(r.URL.Query().Get("after"), 10, 64)
	evs, err := s.Store.ListEventsSince(r.Context(), id, after, 1000)
	if err != nil {
		writeErr(w, 500, err.Error())
		return
	}
	writeJSON(w, 200, map[string]any{"items": nonNilEvent(evs)})
}

func nonNilEvent(in []*store.Event) []*store.Event {
	if in == nil {
		return []*store.Event{}
	}
	return in
}

func (s *Server) handleRunStream(w http.ResponseWriter, r *http.Request) {
	id := r.PathValue("id")
	if _, err := s.Store.GetRun(r.Context(), id); err != nil {
		writeErr(w, 404, "run not found")
		return
	}
	flusher, ok := w.(http.Flusher)
	if !ok {
		writeErr(w, 500, "streaming unsupported")
		return
	}
	w.Header().Set("Content-Type", "text/event-stream")
	w.Header().Set("Cache-Control", "no-cache")
	w.Header().Set("Connection", "keep-alive")

	var after int64
	if la := r.Header.Get("Last-Event-ID"); la != "" {
		after, _ = strconv.ParseInt(la, 10, 64)
	} else if q := r.URL.Query().Get("after"); q != "" {
		after, _ = strconv.ParseInt(q, 10, 64)
	}
	s.Manager.ServeSSE(r.Context(), id, after, w, flusher.Flush)
}
