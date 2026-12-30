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
		writeJSON(w, 200, map[string]any{"items": []*store.Credential{}})
		return
	}
	q := r.URL.Query().Get("q")
	f := store.CredentialFilter{Status: r.URL.Query().Get("status"), Query: q, Limit: 300}
	// When querying plaintext secret substring, pass a broader DB filter and filter by secret below.
	filters := []store.CredentialFilter{f}
	if q != "" {
		filters = []store.CredentialFilter{{Status: f.Status, Limit: 500}}
	}
	var items []*store.Credential
	var err error
	for _, fl := range filters {
		items, err = s.Store.ListCredentials(r.Context(), fl, func(enc string) string {
			return v.DecryptString(enc)
		})
		if err != nil {
			writeErr(w, 500, err.Error())
			return
		}
	}
	// Plaintext substring filter in memory (fast for <=500 items) so searching the key itself works.
	if strings.TrimSpace(q) != "" {
		needle := strings.ToLower(strings.TrimSpace(q))
		var filtered []*store.Credential
		for _, c := range items {
			if strings.Contains(strings.ToLower(c.Secret), needle) || strings.Contains(strings.ToLower(c.Provider), needle) ||
				strings.Contains(strings.ToLower(c.SourcePath), needle) || strings.Contains(strings.ToLower(c.SourceURL), needle) ||
				strings.Contains(strings.ToLower(c.BaseURL), needle) || strings.Contains(strings.ToLower(c.Kind), needle) {
				filtered = append(filtered, c)
			}
		}
		items = filtered
	}
	if items == nil {
		items = []*store.Credential{}
	}
	writeJSON(w, 200, map[string]any{"items": items})
}

func (s *Server) handleCreateCredential(w http.ResponseWriter, r *http.Request) {
	v := s.vault()
	if v == nil {
		writeErr(w, 503, "credential vault not initialized")
		return
	}
	var in struct {
		Secret   string `json:"secret"`
		Provider string `json:"provider"`
		BaseURL  string `json:"base_url"`
		Kind     string `json:"kind"`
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
