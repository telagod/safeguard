package server

import (
	"net/http"
	"strconv"
	"strings"
	"sync"
	"time"

	"github.com/telagod/safeguard/next/credvault"
	"github.com/telagod/safeguard/next/store"
)

func (s *Server) vault() *credvault.Service {
	if s.Manager != nil {
		return s.Manager.CredVault()
	}
	return nil
}

func (s *Server) handleListCredentials(w http.ResponseWriter, r *http.Request) {
	v := s.vault()
	if v == nil {
		writeJSON(w, 200, map[string]any{"items": []*store.Credential{}, "total": 0, "counts": map[string]int{}, "class_counts": map[string]int{}})
		return
	}
	q := strings.TrimSpace(r.URL.Query().Get("q"))
	classFilter := strings.TrimSpace(r.URL.Query().Get("status_class"))
	groupFilter := strings.TrimSpace(r.URL.Query().Get("group"))
	if groupFilter != "" && groupFilter != "all" && len(store.ClassesForGroup(groupFilter)) == 0 {
		groupFilter = ""
	}
	categoryFilter := strings.TrimSpace(r.URL.Query().Get("category"))
	if categoryFilter == "all" {
		categoryFilter = ""
	}
	httpStatus, _ := strconv.Atoi(r.URL.Query().Get("http_status"))
	limit, _ := strconv.Atoi(r.URL.Query().Get("limit"))
	if limit <= 0 {
		limit = 200
	}
	if limit > 1000 {
		// Legacy callers may explicitly request a larger page (bounded).
		if limit > 5000 {
			limit = 5000
		}
	}
	offset, _ := strconv.Atoi(r.URL.Query().Get("offset"))
	if offset < 0 {
		offset = 0
	}
	var catCountsOverride map[string]int
	providerFilter := strings.TrimSpace(r.URL.Query().Get("provider"))
	if providerFilter == "all" {
		providerFilter = ""
	}
	f := store.CredentialFilter{
		Status: r.URL.Query().Get("status"), StatusClass: classFilter, Group: groupFilter,
		Category: categoryFilter, Provider: providerFilter, HTTPStatus: httpStatus, Search: q, Limit: limit, Offset: offset,
	}
	// Provider facet counts: when a provider filter is active, compute category counts
	// for that provider so the category tabs don't mix in other providers' totals.
	if providerFilter != "" {
		if pc, perr := s.Store.CredentialCategoryCountsForProvider(r.Context(), providerFilter); perr == nil && pc != nil {
			catCountsOverride = pc
		}
	}
	items, total, counts, err := s.Store.ListCredentialsFiltered(r.Context(), f, func(enc string) string {
		return v.DecryptString(enc)
	})
	if err != nil {
		writeErr(w, 500, err.Error())
		return
	}
	if items == nil {
		items = []*store.Credential{}
	}
	classCounts := s.credentialClassCountsCached(r)
	if counts == nil {
		counts = map[string]int{}
	}
	groupCounts := store.GroupCounts(classCounts)
	catCounts := s.credentialCategoryCountsCached(r)
	if catCountsOverride != nil {
		catCounts = catCountsOverride
	}
	provCounts := s.credentialProviderCountsCached(r)
	writeJSON(w, 200, map[string]any{
		"items": items, "total": total, "counts": counts, "class_counts": classCounts,
		"group_counts": groupCounts, "category_counts": catCounts, "provider_counts": provCounts,
		"limit": limit, "offset": offset,
	})
}

func (s *Server) handleCreateCredential(w http.ResponseWriter, r *http.Request) {
	v := s.vault()
	if v == nil {
		writeErr(w, 503, "credential vault not initialized")
		return
	}
	var in struct {
		Secret    string `json:"secret"`
		Provider  string `json:"provider"`
		BaseURL   string `json:"base_url"`
		Kind      string `json:"kind"`
		SourceURL string `json:"source_url"`
	}
	if err := decodeJSON(r, &in); err != nil || strings.TrimSpace(in.Secret) == "" {
		writeErr(w, 400, "secret is required")
		return
	}
	in.Secret = strings.TrimSpace(in.Secret)
	_, err := v.Ingest(r.Context(), &store.Credential{
		Secret: in.Secret, Kind: in.Kind, Provider: in.Provider, BaseURL: in.BaseURL, SourceURL: in.SourceURL, SourceKind: "manual", Status: "unverified",
	})
	if err != nil {
		writeErr(w, 500, err.Error())
		return
	}
	full, err := v.ProbeResultBySecret(r.Context(), in.Secret)
	if err != nil || full == nil {
		writeErr(w, 500, "failed to read back credential")
		return
	}
	v.ProbeAsync(full.ID)
	writeJSON(w, 200, map[string]any{"item": full})
}

func (s *Server) handleProbeCredential(w http.ResponseWriter, r *http.Request) {
	v := s.vault()
	if v == nil {
		writeErr(w, 503, "credential vault not initialized")
		return
	}
	id, err := strconv.ParseInt(r.PathValue("id"), 10, 64)
	if err != nil {
		writeErr(w, 400, "invalid credential id")
		return
	}
	c, err := v.Probe(r.Context(), id)
	if err != nil {
		writeErr(w, 404, err.Error())
		return
	}
	writeJSON(w, 200, map[string]any{"item": c})
}

func (s *Server) handleDeleteCredential(w http.ResponseWriter, r *http.Request) {
	v := s.vault()
	if v == nil {
		writeErr(w, 503, "credential vault not initialized")
		return
	}
	id, err := strconv.ParseInt(r.PathValue("id"), 10, 64)
	if err != nil {
		writeErr(w, 400, "invalid credential id")
		return
	}
	if err := s.Store.DeleteCredential(r.Context(), id); err != nil {
		writeErr(w, 500, err.Error())
		return
	}
	writeJSON(w, 200, map[string]any{"ok": true})
}

var credCountsCache struct {
	mu        sync.Mutex
	class     map[string]int
	at        time.Time
	backfillR bool
}

func (s *Server) credentialClassCountsCached(r *http.Request) map[string]int {
	credCountsCache.mu.Lock()
	defer credCountsCache.mu.Unlock()
	if credCountsCache.class != nil && time.Since(credCountsCache.at) < 10*time.Second {
		return credCountsCache.class
	}
	classCounts, _ := s.Store.StatusCountsByClass(r.Context())
	if len(classCounts) == 0 {
		if !credCountsCache.backfillR {
			credCountsCache.backfillR = true
			s.Store.BackfillStatusClasses(r.Context())
			classCounts, _ = s.Store.StatusCountsByClass(r.Context())
		}
	}
	if classCounts == nil {
		classCounts = map[string]int{}
	}
	credCountsCache.class = classCounts
	credCountsCache.at = time.Now()
	return classCounts
}

var credCatCountsCache struct {
	mu  sync.Mutex
	cat map[string]int
	at  time.Time
}

func (s *Server) credentialCategoryCountsCached(r *http.Request) map[string]int {
	credCatCountsCache.mu.Lock()
	defer credCatCountsCache.mu.Unlock()
	if credCatCountsCache.cat != nil && time.Since(credCatCountsCache.at) < 10*time.Second {
		return credCatCountsCache.cat
	}
	cat, _ := s.Store.CategoryCounts(r.Context())
	if cat == nil {
		cat = map[string]int{}
	}
	credCatCountsCache.cat = cat
	credCatCountsCache.at = time.Now()
	return cat
}

var credProviderCountsCache struct {
	mu   sync.Mutex
	data map[string]int
	at   time.Time
}

// credentialProviderCountsCached returns full-vault counts grouped by provider (10s cache).
func (s *Server) credentialProviderCountsCached(r *http.Request) map[string]int {
	credProviderCountsCache.mu.Lock()
	defer credProviderCountsCache.mu.Unlock()
	if credProviderCountsCache.data != nil && time.Since(credProviderCountsCache.at) < 10*time.Second {
		return credProviderCountsCache.data
	}
	counts, err := s.Store.CredentialProviderCounts(r.Context())
	if err != nil {
		return credProviderCountsCache.data
	}
	credProviderCountsCache.data = counts
	credProviderCountsCache.at = time.Now()
	return counts
}
