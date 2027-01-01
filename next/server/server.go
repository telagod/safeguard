// Package server implements the REST + SSE HTTP API for safeguard-next using
// only the Go standard library.
package server

import (
	"context"
	"encoding/json"
	"errors"
	"io"
	"net/http"
	"path"
	"strconv"
	"strings"
	"time"

	"github.com/telagod/safeguard/kernel/orch"
	"github.com/telagod/safeguard/next/agents"
	"github.com/telagod/safeguard/next/auth"
	briefpkg "github.com/telagod/safeguard/next/brief"
	"github.com/telagod/safeguard/next/compliance"
	"github.com/telagod/safeguard/next/findings"
	"github.com/telagod/safeguard/next/manager"
	"github.com/telagod/safeguard/next/models"
	"github.com/telagod/safeguard/next/netguard"
	"github.com/telagod/safeguard/next/skillsvc"
	"github.com/telagod/safeguard/next/store"
)

// Server holds the HTTP handler dependencies.
type Server struct {
	Store   *store.Store
	Models  *models.Manager
	Manager *manager.Manager
	// Auth is the admin auth service; nil disables authentication (tests / compat).
	Auth *auth.Service
	// Guard is the SSRF guard for test/check endpoints (defaults to netguard.New).
	Guard *netguard.Guard
	// AllowedOrigins lists CORS origins; empty = same-origin only (no CORS headers).
	AllowedOrigins []string
	// Version is reported by /api/health.
	Version string
	// StaticFS serves the embedded SPA (optional; if nil, API-only mode).
	StaticFS http.FileSystem
	// Agents and Facade wire the main chat agent / supervisor agent subsystem.
	// Optional: when nil, chat/supervisor routes return 503 and run handlers use Manager directly.
	Agents *agents.Service
	Facade *agents.Facade
	// Skills is the persistent skill library manager (optional).
	Skills *skillsvc.Library
}

// New builds the http.Handler with all routes registered.
func New(s *Server) http.Handler {
	if s.Store != nil {
		go func() {
			p := findings.LoadPolicy(context.Background(), s.Store)
			_, _ = s.Store.ClassifyUncategorizedLoot(context.Background(), 5000, func(l *store.Loot) (string, string, string) {
				cat, sev := p.Classify(l.Kind, l.VulnClass, l.Title, l.Plain, "")
				title := l.Title
				if title == "" {
					title = shortTitleFromPlain(l.Plain, l.VulnClass)
				}
				return cat, sev, title
			})
		}()
	}
	if s.Guard == nil {
		s.Guard = netguard.New()
		if s.Manager != nil {
			if g := s.Manager.Guard(); g != nil {
				s.Guard = g
			}
		}
	}
	if s.Facade == nil && s.Manager != nil {
		s.Facade = agents.NewOperatorFacade(s.Store, s.Manager)
	}
	mux := http.NewServeMux()

	// Health (public)
	mux.HandleFunc("GET /api/health", s.handleHealth)

	// Auth
	mux.HandleFunc("GET /api/auth/status", s.handleAuthStatus)
	mux.HandleFunc("POST /api/auth/init", s.handleAuthInit)
	mux.HandleFunc("POST /api/auth/login", s.handleAuthLogin)
	mux.HandleFunc("POST /api/auth/logout", s.handleAuthLogout)
	mux.HandleFunc("POST /api/auth/change-password", s.handleAuthChangePassword)
	mux.HandleFunc("GET /api/auth/me", s.handleAuthMe)

	// Legacy model endpoints (compat superset of /api/llm/profiles)
	mux.HandleFunc("GET /api/models", s.handleListModels)
	mux.HandleFunc("POST /api/models", s.handleCreateModel)
	mux.HandleFunc("POST /api/models/{id}/default", s.handleSetDefaultModel)
	mux.HandleFunc("DELETE /api/models/{id}", s.handleDeleteModel)

	// LLM profiles / pool / retry policy / test / model listing
	mux.HandleFunc("GET /api/llm/profiles", s.handleListModels)
	mux.HandleFunc("POST /api/llm/profiles", s.handleSaveProfile)
	mux.HandleFunc("DELETE /api/llm/profiles/{id}", s.handleDeleteModel)
	mux.HandleFunc("POST /api/llm/profiles/active", s.handleActivateProfile)
	mux.HandleFunc("POST /api/llm/test", s.handleLLMTest)
	mux.HandleFunc("POST /api/llm/models", s.handleLLMListModels)
	mux.HandleFunc("GET /api/llm/pool", s.handleLLMPool)
	mux.HandleFunc("POST /api/llm/pool/reset", s.handleLLMPoolReset)
	mux.HandleFunc("GET /api/llm/retry-policy", s.handleGetRetryPolicy)
	mux.HandleFunc("POST /api/llm/retry-policy", s.handleSaveRetryPolicy)

	// Runs
	mux.HandleFunc("GET /api/runs", s.handleListRuns)
	mux.HandleFunc("GET /api/runs/stats", s.handleRunStats)
	mux.HandleFunc("POST /api/runs", s.handleCreateRun)
	mux.HandleFunc("GET /api/runs/{id}", s.handleGetRun)
	mux.HandleFunc("GET /api/runs/{id}/depth", s.handleGetRunDepth)
	mux.HandleFunc("GET /api/runs/{id}/files", s.handleGetRunFiles)
	mux.HandleFunc("GET /api/runs/{id}/files/content", s.handleGetRunFileContent)
	mux.HandleFunc("GET /api/runs/{id}/files/download", s.handleDownloadRunFile)
	mux.HandleFunc("GET /api/runs/{id}/export-zip", s.handleExportRunZip)
	mux.HandleFunc("GET /api/runs/{id}/messages", s.handleListRunMessages)
	mux.HandleFunc("POST /api/runs/{id}/messages", s.handleSendRunMessageAPI)

	// Plaintext Credential Vault
	mux.HandleFunc("GET /api/credentials", s.handleListCredentials)
	mux.HandleFunc("POST /api/credentials", s.handleCreateCredential)
	mux.HandleFunc("POST /api/credentials/{id}/probe", s.handleProbeCredential)
	mux.HandleFunc("DELETE /api/credentials/{id}", s.handleDeleteCredential)

	// Storage tiering & guard
	mux.HandleFunc("GET /api/storage/stats", s.handleStorageStats)
	mux.HandleFunc("POST /api/storage/guard", s.handleRunStorageGuard)
	mux.HandleFunc("DELETE /api/runs/{id}", s.handleDeleteRun)
	mux.HandleFunc("POST /api/runs/{id}/stop", s.handleStopRun)
	mux.HandleFunc("POST /api/runs/{id}/extend", s.handleExtendRun)
	mux.HandleFunc("POST /api/runs/{id}/scope", s.handleAddScope)
	mux.HandleFunc("POST /api/runs/{id}/deny-rules", s.handleDenyRules)
	mux.HandleFunc("POST /api/runs/{id}/profiles", s.handleUpdateRunProfiles)
	mux.HandleFunc("POST /api/runs/{id}/rerun", s.handleRerun)
	mux.HandleFunc("POST /api/runs/{id}/steer", s.handleSteerRun)

	// Main chat agent / items / supervisor
	mux.HandleFunc("GET /api/chats", s.handleListChats)
	mux.HandleFunc("POST /api/chats", s.handleCreateChat)
	mux.HandleFunc("GET /api/chats/{id}", s.handleGetChat)
	mux.HandleFunc("POST /api/chats/{id}/messages", s.handleSendChatMessage)
	mux.HandleFunc("GET /api/chats/{id}/stream", s.handleChatStream)
	mux.HandleFunc("POST /api/chats/{id}/reset", s.handleResetChat)
	mux.HandleFunc("GET /api/activity", s.handleListActivity)
	mux.HandleFunc("GET /api/activity/stream", s.handleActivityStream)
	mux.HandleFunc("GET /api/items", s.handleListItems)
	mux.HandleFunc("POST /api/items", s.handleCreateItem)
	mux.HandleFunc("GET /api/items/{n}", s.handleGetItem)
	mux.HandleFunc("POST /api/items/{n}/answer", s.handleAnswerItem)
	mux.HandleFunc("POST /api/items/{n}/status", s.handleSetItemStatus)
	mux.HandleFunc("GET /api/supervisor", s.handleGetSupervisor)
	mux.HandleFunc("POST /api/supervisor/instruct", s.handleSupervisorInstruct)
	// Multi-Bot endpoints
	mux.HandleFunc("GET /api/bots", s.handleListBots)
	mux.HandleFunc("GET /api/chat/bootstrap", s.handleChatBootstrap)
	mux.HandleFunc("GET /api/bots/templates", s.handleListBotTemplates)
	mux.HandleFunc("POST /api/bots", s.handleCreateBot)
	mux.HandleFunc("GET /api/bots/{id}", s.handleGetBot)
	mux.HandleFunc("PATCH /api/bots/{id}", s.handleUpdateBot)
	mux.HandleFunc("DELETE /api/bots/{id}", s.handleDeleteBot)
	mux.HandleFunc("GET /api/bots/{id}/chats", s.handleBotChats)
	mux.HandleFunc("POST /api/bots/{id}/messages", s.handleBotSendMessage)
	mux.HandleFunc("POST /api/chats/{id}/send", s.handleSendRichChatMessage)
	mux.HandleFunc("GET /api/groups", s.handleListGroups)
	mux.HandleFunc("POST /api/groups", s.handleCreateGroup)
	mux.HandleFunc("POST /api/groups/{id}/members", s.handleAddGroupMember)
	mux.HandleFunc("DELETE /api/groups/{id}/members/{bot_id}", s.handleRemoveGroupMember)
	mux.HandleFunc("POST /api/groups/{id}/messages", s.handleSendGroupMessage)
	mux.HandleFunc("POST /api/chat/uploads", s.handleUploadChatAttachments)
	mux.HandleFunc("GET /api/uploads/{name}", s.handleServeUpload)
	mux.HandleFunc("POST /api/bots/{id}/instruct", s.handleBotInstruct)
	mux.HandleFunc("GET /api/bots/{id}/mails", s.handleListBotMails)
	mux.HandleFunc("GET /api/bots/{id}/memories", s.handleListBotMemories)
	mux.HandleFunc("POST /api/bots/{id}/memories", s.handleAddBotMemory)
	mux.HandleFunc("DELETE /api/bots/{id}/memories/{mid}", s.handleDeleteBotMemory)
	mux.HandleFunc("GET /api/runs/{id}/loot", s.handleRunLoot)
	mux.HandleFunc("GET /api/runs/{id}/report", s.handleRunReport)
	mux.HandleFunc("GET /api/runs/{id}/events", s.handleRunEvents)
	mux.HandleFunc("GET /api/runs/{id}/stream", s.handleRunStream)
	mux.HandleFunc("GET /api/runs/{id}/egress", s.handleRunEgress)
	mux.HandleFunc("GET /api/runs/{id}/usage", s.handleRunUsage)

	// Loot triage
	mux.HandleFunc("GET /api/loot", s.handleListLoot)
	mux.HandleFunc("GET /api/loot/export", s.handleExportLoot)
	mux.HandleFunc("POST /api/loot/batch", s.handleBatchPatchLoot)
	mux.HandleFunc("GET /api/loot/{id}", s.handleGetLoot)
	mux.HandleFunc("PATCH /api/loot/{id}", s.handlePatchLoot)
	mux.HandleFunc("GET /api/findings/policy", s.handleGetFindingsPolicy)
	mux.HandleFunc("PUT /api/findings/policy", s.handlePutFindingsPolicy)
	mux.HandleFunc("POST /api/findings/policy/preset", s.handleApplyFindingsPreset)
	mux.HandleFunc("POST /api/findings/reclassify", s.handleReclassifyFindings)

	// Skills library management
	mux.HandleFunc("GET /api/skills", s.handleListSkills)
	mux.HandleFunc("POST /api/skills", s.handleCreateSkill)
	mux.HandleFunc("POST /api/skills/upload", s.handleUploadSkillZip)
	mux.HandleFunc("PATCH /api/skills/{name}/meta", s.handlePatchSkillMeta)
	mux.HandleFunc("DELETE /api/skills/{name}", s.handleDeleteSkill)
	mux.HandleFunc("GET /api/skills/{name}/files", s.handleListSkillFiles)
	mux.HandleFunc("GET /api/skills/{name}/file", s.handleReadSkillFile)
	mux.HandleFunc("PUT /api/skills/{name}/file", s.handleWriteSkillFile)
	mux.HandleFunc("POST /api/skills/{name}/dirs", s.handleMkdirSkillDir)
	mux.HandleFunc("DELETE /api/skills/{name}/file", s.handleDeleteSkillPath)

	// Asset Inventory & HTTP Traffic ledger
	mux.HandleFunc("GET /api/assets", s.handleListAssets)
	mux.HandleFunc("POST /api/assets", s.handleCreateAssets)
	mux.HandleFunc("PATCH /api/assets/{id}", s.handlePatchAsset)
	mux.HandleFunc("DELETE /api/assets/{id}", s.handleDeleteAsset)
	mux.HandleFunc("GET /api/traffic", s.handleListTraffic)
	mux.HandleFunc("GET /api/traffic/{id}", s.handleGetTraffic)
	mux.HandleFunc("POST /api/traffic/send", s.handleSendHttp)

	// Usage analytics
	mux.HandleFunc("GET /api/usage/summary", s.handleUsageSummary)
	mux.HandleFunc("GET /api/usage/by-profile", s.handleUsageByProfile)
	mux.HandleFunc("GET /api/usage/by-run", s.handleUsageByRun)
	mux.HandleFunc("GET /api/usage/recent", s.handleUsageRecent)
	mux.HandleFunc("GET /api/usage/export.csv", s.handleUsageExport)

	// Settings
	mux.HandleFunc("GET /api/settings", s.handleGetSettings)
	mux.HandleFunc("PUT /api/settings", s.handlePutSettings)
	mux.HandleFunc("POST /api/settings/intel/test", s.handleIntelTest)
	mux.HandleFunc("POST /api/settings/proxy/test", s.handleProxyTest)

	// Proxy pool
	mux.HandleFunc("GET /api/proxy-pool", s.handleProxyPoolList)
	mux.HandleFunc("POST /api/proxy-pool", s.handleProxyPoolCreate)
	mux.HandleFunc("PATCH /api/proxy-pool/{id}", s.handleProxyPoolUpdate)
	mux.HandleFunc("DELETE /api/proxy-pool/{id}", s.handleProxyPoolDelete)
	mux.HandleFunc("POST /api/proxy-pool/{id}/check", s.handleProxyPoolCheck)
	mux.HandleFunc("POST /api/proxy-pool/check-all", s.handleProxyPoolCheckAll)
	mux.HandleFunc("POST /api/proxy-pool/rotate", s.handleProxyPoolRotate)

	// Notifications
	mux.HandleFunc("GET /api/notify/meta", s.handleNotifyMeta)
	mux.HandleFunc("GET /api/notify/channels", s.handleNotifyList)
	mux.HandleFunc("POST /api/notify/channels", s.handleNotifyCreate)
	mux.HandleFunc("PATCH /api/notify/channels/{id}", s.handleNotifyUpdate)
	mux.HandleFunc("DELETE /api/notify/channels/{id}", s.handleNotifyDelete)
	mux.HandleFunc("POST /api/notify/channels/{id}/test", s.handleNotifyTest)
	mux.HandleFunc("GET /api/notify/deliveries", s.handleNotifyDeliveries)

	// System / metrics / audit
	mux.HandleFunc("GET /api/system/metrics", s.handleSystemMetrics)
	mux.HandleFunc("GET /api/system/sandbox", s.handleSystemSandbox)
	mux.HandleFunc("GET /api/system/queue", s.handleSystemQueue)
	mux.HandleFunc("GET /api/audit", s.handleAuditLog)
	mux.HandleFunc("DELETE /api/egress-events", s.handleEgressPurge)

	// SPA static files (everything not under /api/)
	if s.StaticFS != nil {
		mux.Handle("/", spaHandler(s.StaticFS))
	}
	return s.withAuth(s.corsJSON(s.gzipAPI(mux)))
}

// publicPaths are reachable without a bearer token.
func isPublicPath(r *http.Request) bool {
	p := r.URL.Path
	switch {
	case p == "/api/health":
		return true
	case strings.HasPrefix(p, "/api/auth/"):
		return true
	}
	return false
}

func (s *Server) withAuth(next http.Handler) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if s.Auth == nil || isPublicPath(r) || !strings.HasPrefix(r.URL.Path, "/api/") {
			next.ServeHTTP(w, r)
			return
		}
		token := ""
		if h := r.Header.Get("Authorization"); strings.HasPrefix(h, "Bearer ") {
			token = strings.TrimSpace(strings.TrimPrefix(h, "Bearer "))
		} else if q := r.URL.Query().Get("token"); q != "" && strings.HasSuffix(r.URL.Path, "/stream") {
			// EventSource fallback for the SSE stream (kept for CLI tools).
			token = q
		}
		claims, err := s.Auth.Verify(r.Context(), token)
		if err != nil {
			w.Header().Set("WWW-Authenticate", `Bearer realm="safeguard-next"`)
			writeErr(w, http.StatusUnauthorized, "unauthorized: "+err.Error())
			return
		}
		ctx := context.WithValue(r.Context(), claimsKey{}, claims)
		next.ServeHTTP(w, r.WithContext(ctx))
	})
}

type claimsKey struct{}

func (s *Server) corsJSON(next http.Handler) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if origin := r.Header.Get("Origin"); origin != "" {
			allowed := ""
			for _, o := range s.AllowedOrigins {
				if o == "*" || strings.EqualFold(o, origin) {
					allowed = origin
					if o == "*" {
						allowed = "*"
					}
					break
				}
			}
			if allowed != "" {
				w.Header().Set("Access-Control-Allow-Origin", allowed)
				w.Header().Set("Vary", "Origin")
				w.Header().Set("Access-Control-Allow-Headers", "Content-Type, Authorization, Last-Event-ID")
				w.Header().Set("Access-Control-Allow-Methods", "GET, POST, PUT, PATCH, DELETE, OPTIONS")
			}
		}
		if r.Method == http.MethodOptions {
			w.WriteHeader(http.StatusNoContent)
			return
		}
		w.Header().Set("X-Content-Type-Options", "nosniff")
		w.Header().Set("Referrer-Policy", "same-origin")
		if !strings.HasPrefix(r.URL.Path, "/api/") {
			w.Header().Set("X-Frame-Options", "SAMEORIGIN")
		}
		next.ServeHTTP(w, r)
	})
}

// spaHandler serves the statically exported Next.js UI embedded in the binary.
// Embed entries have zero mtime, so each asset is digested (strong ETag) and
// gzipped once lazily; content-hashed _next/static chunks are immutable while
// HTML revalidates. Unknown paths fall back to index.html for client routing.
func spaHandler(fsys http.FileSystem) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		p := strings.TrimPrefix(path.Clean("/"+r.URL.Path), "/")
		if p == "" || p == "." {
			p = "index.html"
		}
		// 1) exact file, 2) route dir → <p>/index.html (trailingSlash export),
		// 3) <p>.html, 4) SPA fallback → index.html
		for _, cand := range []string{p, p + "/index.html", p + ".html"} {
			if serveWebAsset(w, r, fsys, cand, webuiImmutable(cand)) {
				return
			}
		}
		// Build assets and other file-like paths must 404 instead of falling back
		// to index.html: a stale chunk would otherwise be served as HTML with a
		// 200 (wrong MIME, poisons the immutable cache entry).
		if strings.HasPrefix(p, "_next/") || path.Ext(p) != "" {
			http.NotFound(w, r)
			return
		}
		if !serveWebAsset(w, r, fsys, "index.html", false) {
			http.NotFound(w, r)
		}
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

func (s *Server) audit(r *http.Request, action, target, detail string) {
	if s.Store == nil {
		return
	}
	actor := "admin"
	if v := r.Context().Value(claimsKey{}); v != nil {
		if c, ok := v.(*auth.Claims); ok && c.Subject != "" {
			actor = c.Subject
		}
	}
	_ = s.Store.InsertAudit(r.Context(), actor, action, target, detail)
}

func clientIP(r *http.Request) string {
	if f := r.Header.Get("X-Forwarded-For"); f != "" {
		return strings.TrimSpace(strings.Split(f, ",")[0])
	}
	host := r.RemoteAddr
	if i := strings.LastIndex(host, ":"); i > 0 {
		host = host[:i]
	}
	return host
}

// --- Health ---

func (s *Server) handleHealth(w http.ResponseWriter, r *http.Request) {
	out := map[string]any{"ok": true, "service": "safeguard-next", "time": time.Now().UTC()}
	if s.Version != "" {
		out["version"] = s.Version
	}
	out["auth_enabled"] = s.Auth != nil
	ctx, cancel := context.WithTimeout(r.Context(), 3*time.Second)
	defer cancel()
	if s.Manager != nil {
		if rh, err := s.Manager.RunnerHealth(ctx); err == nil {
			out["runner"] = rh
		} else {
			out["runner_error"] = err.Error()
		}
		if q := s.Manager.SchedulerInfo(); true {
			out["queue"] = map[string]any{"running": q.Running, "queued": q.Queued, "max_concurrent": q.MaxConcurrent, "paused": q.Paused, "paused_reason": q.PausedReason}
		}
	}
	writeJSON(w, http.StatusOK, out)
}

// --- Legacy model handlers (kept for compatibility; full profile logic in handlers_llm.go) ---

func (s *Server) handleListModels(w http.ResponseWriter, r *http.Request) {
	list, err := s.Models.List(r.Context())
	if err != nil {
		writeErr(w, 500, err.Error())
		return
	}
	writeJSON(w, 200, map[string]any{"profiles": list, "items": list})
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
	s.audit(r, "model.create", c.Name, "id="+strconv.FormatInt(c.ID, 10))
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
	s.audit(r, "model.activate", strconv.FormatInt(id, 10), "")
	writeJSON(w, 200, map[string]bool{"ok": true})
}

func (s *Server) handleDeleteModel(w http.ResponseWriter, r *http.Request) {
	id, _ := strconv.ParseInt(r.PathValue("id"), 10, 64)
	if err := s.Models.Delete(r.Context(), id); err != nil {
		status := 500
		if errors.Is(err, models.ErrNotFound) {
			status = 404
		} else if strings.Contains(err.Error(), "cannot delete the active") {
			status = 400
		} else if strings.Contains(err.Error(), "not found") {
			status = 404
		}
		writeErr(w, status, err.Error())
		return
	}
	s.audit(r, "model.delete", strconv.FormatInt(id, 10), "")
	writeJSON(w, 200, map[string]bool{"ok": true})
}

// --- Runs (basic handlers; extended ones in handlers_runs.go) ---

// handleRunStats serves unbounded aggregate KPIs for the dashboard (GET /api/runs
// is capped at the latest 200 rows for list performance).
func (s *Server) handleRunStats(w http.ResponseWriter, r *http.Request) {
	stats, err := s.Store.RunStats(r.Context())
	if err != nil {
		writeErr(w, 500, err.Error())
		return
	}
	writeJSON(w, 200, stats)
}

func (s *Server) handleListRuns(w http.ResponseWriter, r *http.Request) {
	limit := queryInt(r, "limit", 200)
	if limit > 200 {
		limit = 200
	}
	list, err := s.Store.ListRuns(r.Context(), limit)
	if err != nil {
		writeErr(w, 500, err.Error())
		return
	}
	if list == nil {
		list = []*store.Run{}
	}
	type runCard struct {
		*store.Run
		VerifiedCount      int    `json:"verified_count"`
		HypTotal           int    `json:"hyp_total"`
		HypVerified        int    `json:"hyp_verified"`
		HypActive          int    `json:"hyp_active"`
		HypOpen            int    `json:"hyp_open"`
		HypRefuted         int    `json:"hyp_refuted"`
		ExpansionCycle     int    `json:"expansion_cycle"`
		CurrentHypothesis  string `json:"current_hypothesis,omitempty"`
		IsCVEFocused       bool   `json:"is_cve_focused"`
		QueueBlockedReason string `json:"queue_blocked_reason,omitempty"`
		LastProgressAt     string `json:"last_progress_at,omitempty"`
		Stagnant           bool   `json:"stagnant"`
	}
	// One grouped query for verified-loot counts (this endpoint is polled by the
	// home, runs and system pages; a per-run ListLoot loop was N+1 round-trips).
	ids := make([]string, 0, len(list))
	for _, run := range list {
		ids = append(ids, run.ID)
	}
	verified, _ := s.Store.CountVerifiedLootByRun(r.Context(), ids)
	lastProg, _ := s.Store.LastEventTimesByRuns(r.Context(), ids)
	// Batch-load Item numbers/titles for all referenced item_ids (avoids N+1 and 32-char hex display).
	itemNums, itemTitles := s.lookupItemMeta(r.Context(), list)
	depths := map[string]manager.RunCardDepth{}
	briefs := map[string]*briefpkg.Card{}
	if s.Manager != nil {
		depths = s.Manager.RunCardDepthsBatch(r.Context(), list)
		briefs = s.Manager.BriefsForBatch(r.Context(), list)
	}
	cards := make([]runCard, 0, len(list))
	for _, run := range list {
		d := depths[run.ID]
		var bc *store.BriefCardData
		if b := briefs[run.ID]; b != nil {
			bc = manager.BriefMap(b)
		} else {
			bc = s.briefForRun(r.Context(), run)
		}
		run.Brief = bc
		run.ItemNumber = itemNums[run.ItemID]
		run.ItemTitle = itemTitles[run.ItemID]
		run.Title = cardTitleForRun(run, bc)
		lastStr := ""
		stagnant := false
		if t, ok := lastProg[run.ID]; ok {
			lastStr = t.UTC().Format(time.RFC3339)
			stagnant = run.Status == store.RunStatusRunning && time.Since(t) > 30*time.Minute
		} else if run.Status == store.RunStatusRunning {
			stagnant = true
		}
		cards = append(cards, runCard{
			Run: run, VerifiedCount: verified[run.ID],
			HypTotal: d.HypTotal, HypVerified: d.HypVerified, HypActive: d.HypActive, HypOpen: d.HypOpen, HypRefuted: d.HypRefuted,
			ExpansionCycle: d.ExpansionCycle, CurrentHypothesis: d.CurrentHyp, IsCVEFocused: d.IsCVEFocused, QueueBlockedReason: d.QueueBlocked,
			LastProgressAt: lastStr, Stagnant: stagnant,
		})
	}
	writeJSON(w, 200, map[string]any{"items": cards})
}

func (s *Server) handleCreateRun(w http.ResponseWriter, r *http.Request) {
	var in manager.CreateInput
	if err := decodeJSON(r, &in); err != nil {
		writeErr(w, 400, "invalid json: "+err.Error())
		return
	}
	s.operatorCreateRun(w, r, in, "run.create")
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
	var itemNums = map[string]int64{}
	var itemTitles = map[string]string{}
	if run.ItemID != "" {
		itemNums, itemTitles = s.lookupItemMeta(r.Context(), []*store.Run{run})
	}
	run.ItemNumber = itemNums[run.ItemID]
	run.ItemTitle = itemTitles[run.ItemID]
	bc := s.briefForRun(r.Context(), run)
	run.Brief = bc
	run.Title = cardTitleForRun(run, bc)
	writeJSON(w, 200, map[string]any{
		"run":             run,
		"brief":           bc,
		"verified":        nonNil(verified),
		"excluded":        nonNil(excluded),
		"user_deny_rules": userDenyRules(run.DenyRules),
	})
}

func (s *Server) handleGetRunDepth(w http.ResponseWriter, r *http.Request) {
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
	if s.Manager == nil {
		writeErr(w, 503, "agent manager not configured")
		return
	}
	writeJSON(w, 200, s.Manager.RunDepthFor(r.Context(), run))
}

func nonNil(in []*store.Loot) []*store.Loot {
	if in == nil {
		return []*store.Loot{}
	}
	return in
}

func (s *Server) handleStopRun(w http.ResponseWriter, r *http.Request) {
	id := r.PathValue("id")
	if err := s.Facade.StopRun(r.Context(), s.actorOf(r), id); err != nil {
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
	run, err := s.Facade.AddScope(r.Context(), s.actorOf(r), id, body.Domains, body.CIDRs, body.AllowPublicEgress)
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
	lim := 1000
	if after <= 0 {
		lim = 300
	}
	evs, err := s.Store.ListEventsSince(r.Context(), id, after, lim)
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
	w.Header().Set("X-Accel-Buffering", "no")

	var after int64
	if la := r.Header.Get("Last-Event-ID"); la != "" {
		after, _ = strconv.ParseInt(la, 10, 64)
	} else if q := r.URL.Query().Get("after"); q != "" {
		after, _ = strconv.ParseInt(q, 10, 64)
	}
	s.Manager.ServeSSE(r.Context(), id, after, w, flusher.Flush)
}

func (s *Server) briefForRun(ctx context.Context, run *store.Run) *store.BriefCardData {
	if s.Manager == nil || run == nil {
		return nil
	}
	return manager.BriefMap(s.Manager.BriefFor(ctx, run))
}

func (s *Server) lookupItemMeta(ctx context.Context, runs []*store.Run) (map[string]int64, map[string]string) {
	nums := map[string]int64{}
	titles := map[string]string{}
	seen := map[string]bool{}
	var ids []string
	for _, r := range runs {
		if r.ItemID != "" && !seen[r.ItemID] {
			seen[r.ItemID] = true
			ids = append(ids, r.ItemID)
		}
	}
	if len(ids) == 0 || s.Store == nil || s.Store.Pool() == nil {
		return nums, titles
	}
	rows, err := s.Store.Pool().Query(ctx, `SELECT id, number, title FROM v2_items WHERE id = ANY($1)`, ids)
	if err != nil {
		return nums, titles
	}
	defer rows.Close()
	for rows.Next() {
		var id string
		var n int64
		var t string
		if rows.Scan(&id, &n, &t) == nil {
			nums[id] = n
			titles[id] = t
		}
	}
	return nums, titles
}

func cardTitleForRun(run *store.Run, bc *store.BriefCardData) string {
	if run == nil {
		return ""
	}
	if bc != nil && strings.TrimSpace(bc.Headline) != "" {
		r := []rune(strings.TrimSpace(bc.Headline))
		if len(r) > 56 {
			return string(r[:56]) + "…"
		}
		return string(r)
	}
	t := strings.TrimSpace(run.Objective)
	if t == "" {
		return run.Target
	}
	r := []rune(t)
	if len(r) > 56 {
		return string(r[:56]) + "…"
	}
	return t
}

// userDenyRules returns only the operator/Bot-configured deny rules (canonical
// kinds domain_suffix / exact_domain / exact_ip / cidr / fuzzy_ip), excluding
// the non-disableable compliance blocklist merged into every run. UI editors
// must edit this list, not the full deny_rules array.
func userDenyRules(all []store.EgressRule) []store.EgressRule {
	comp := map[store.EgressRule]bool{}
	for _, cr := range compliance.DenyRules() {
		comp[store.EgressRule{Kind: cr.Kind, Pattern: cr.Pattern}] = true
	}
	out := make([]store.EgressRule, 0, len(all))
	for _, r := range all {
		if comp[r] {
			continue
		}
		out = append(out, r)
	}
	return out
}
