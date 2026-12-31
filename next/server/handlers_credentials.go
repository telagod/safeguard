package server

import (
	"net/http"
	"strconv"
	"strings"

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
		writeJSON(w, 200, map[string]any{"items": []*store.Credential{}, "total": 0, "counts": map[string]int{}})
		return
	}
	q := strings.TrimSpace(r.URL.Query().Get("q"))
	classFilter := strings.TrimSpace(r.URL.Query().Get("status_class"))
	limit, _ := strconv.Atoi(r.URL.Query().Get("limit"))
	if limit <= 0 {
		limit = 20000
	}
	offset, _ := strconv.Atoi(r.URL.Query().Get("offset"))
	f := store.CredentialFilter{Status: r.URL.Query().Get("status"), StatusClass: classFilter, Limit: limit, Offset: offset}
	if q != "" {
		// Plaintext secrets are encrypted at rest, so fetch up to a generous window and
		// filter in memory so searching raw keys works too.
		f.Query = ""
		f.Limit = 50000
		f.Offset = 0
	}
	items, total, counts, err := s.Store.ListCredentialsFiltered(r.Context(), f, func(enc string) string {
		return v.DecryptString(enc)
	})
	if err != nil {
		writeErr(w, 500, err.Error())
		return
	}
	if q != "" {
		needle := strings.ToLower(q)
		filtered := make([]*store.Credential, 0, len(items))
		for _, c := range items {
			if strings.Contains(strings.ToLower(c.Secret), needle) || strings.Contains(strings.ToLower(c.Provider), needle) ||
				strings.Contains(strings.ToLower(c.SourcePath), needle) || strings.Contains(strings.ToLower(c.SourceURL), needle) ||
				strings.Contains(strings.ToLower(c.BaseURL), needle) || strings.Contains(strings.ToLower(c.Kind), needle) ||
				strings.Contains(strings.ToLower(c.StatusDetail), needle) {
				filtered = append(filtered, c)
			}
		}
		total = len(filtered)
		items = filtered
	}
	if items == nil {
		items = []*store.Credential{}
	}
	if counts == nil {
		counts = map[string]int{}
	}
	classCounts, _ := s.Store.StatusCountsByClass(r.Context())
	// Always run backfill once (cheap no-op once all rows classified) so legacy rows carry class.
	if len(classCounts) == 0 {
		s.Store.BackfillStatusClasses(r.Context())
		classCounts, _ = s.Store.StatusCountsByClass(r.Context())
	}
	writeJSON(w, 200, map[string]any{"items": items, "total": total, "counts": counts, "class_counts": classCounts})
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
