package server

import (
	"encoding/csv"
	"fmt"
	"net/http"
	"strconv"
	"strings"

	"github.com/telagod/safeguard/next/platformtools"
	"github.com/telagod/safeguard/next/store"
)

func (s *Server) handleListAssets(w http.ResponseWriter, r *http.Request) {
	q := r.URL.Query()
	limit, _ := strconv.Atoi(q.Get("limit"))
	offset, _ := strconv.Atoi(q.Get("offset"))
	minScore, _ := strconv.Atoi(q.Get("min_score"))
	if q.Get("format") == "csv" {
		limit = 500
	}
	items, total, err := s.Store.QueryAssets(r.Context(), store.AssetFilter{
		Type: q.Get("type"), Q: strings.TrimSpace(q.Get("q")), TriageCategory: q.Get("triage_category"),
		TriageStatus: q.Get("triage_status"),
		RootDomain:   q.Get("root_domain"), MinScore: minScore, Limit: limit, Offset: offset,
	})
	if err != nil {
		writeErr(w, 500, err.Error())
		return
	}
	counts, _ := s.Store.AssetCountsByType(r.Context())
	if q.Get("format") == "csv" {
		w.Header().Set("Content-Type", "text/csv; charset=utf-8")
		w.Header().Set("Content-Disposition", `attachment; filename="safeguard-assets.csv"`)
		_, _ = w.Write([]byte("\xEF\xBB\xBF"))
		cw := csv.NewWriter(w)
		_ = cw.Write([]string{"type", "domain", "root_domain", "ip", "port", "url", "status_code", "page_title", "service_name", "triage_category", "triage_score", "technologies"})
		for _, a := range items {
			_ = cw.Write([]string{a.Type, a.Domain, a.RootDomain, a.IP, strconv.Itoa(a.Port), a.URL,
				strconv.Itoa(a.StatusCode), a.PageTitle, a.ServiceName, a.TriageCategory, strconv.Itoa(a.TriageScore), strings.Join(a.Technologies, " ")})
		}
		cw.Flush()
		return
	}
	writeJSON(w, 200, map[string]any{"items": items, "total": total, "type_counts": counts})
}

func (s *Server) handleCreateAssets(w http.ResponseWriter, r *http.Request) {
	var body struct {
		Assets []platformtools.AssetInput `json:"assets"`
	}
	if err := decodeJSON(r, &body); err != nil {
		writeErr(w, 400, "invalid json")
		return
	}
	items, err := platformtools.New(s.Store).RecordAssets(r.Context(), body.Assets, "", "operator")
	if err != nil {
		writeErr(w, 400, err.Error())
		return
	}
	s.audit(r, "assets.create", "", fmt.Sprintf("upserted %d assets", len(items)))
	writeJSON(w, 200, map[string]any{"items": items, "count": len(items)})
}

func (s *Server) handlePatchAsset(w http.ResponseWriter, r *http.Request) {
	id, err := strconv.ParseInt(r.PathValue("id"), 10, 64)
	if err != nil || id <= 0 {
		writeErr(w, 400, "invalid asset id")
		return
	}
	var body struct {
		Notes        string   `json:"notes"`
		TriageStatus string   `json:"triage_status"`
		Tags         []string `json:"tags"`
	}
	if err := decodeJSON(r, &body); err != nil {
		writeErr(w, 400, "invalid json")
		return
	}
	a, err := s.Store.UpdateAssetMeta(r.Context(), id, body.Notes, body.TriageStatus, body.Tags)
	if err != nil {
		writeErr(w, 400, err.Error())
		return
	}
	writeJSON(w, 200, a)
}

func (s *Server) handleDeleteAsset(w http.ResponseWriter, r *http.Request) {
	id, err := strconv.ParseInt(r.PathValue("id"), 10, 64)
	if err != nil || id <= 0 {
		writeErr(w, 400, "invalid id")
		return
	}
	if err := s.Store.DeleteAsset(r.Context(), id); err != nil {
		writeErr(w, 400, err.Error())
		return
	}
	s.audit(r, "assets.delete", strconv.FormatInt(id, 10), "")
	writeJSON(w, 200, map[string]bool{"ok": true})
}

func (s *Server) handleListTraffic(w http.ResponseWriter, r *http.Request) {
	q := r.URL.Query()
	limit, _ := strconv.Atoi(q.Get("limit"))
	minStatus, _ := strconv.Atoi(q.Get("status"))
	items, err := s.Store.QueryHTTPRecords(r.Context(), strings.TrimSpace(q.Get("q")), strings.TrimSpace(q.Get("host")), strings.TrimSpace(q.Get("method")), strings.TrimSpace(q.Get("run_id")), minStatus, limit)
	if err != nil {
		writeErr(w, 500, err.Error())
		return
	}
	writeJSON(w, 200, map[string]any{"items": items})
}

func (s *Server) handleGetTraffic(w http.ResponseWriter, r *http.Request) {
	id, err := strconv.ParseInt(r.PathValue("id"), 10, 64)
	if err != nil || id <= 0 {
		writeErr(w, 400, "invalid id")
		return
	}
	rec, err := s.Store.GetHTTPRecord(r.Context(), id)
	if err != nil {
		writeErr(w, 404, "traffic record not found")
		return
	}
	writeJSON(w, 200, rec)
}

// handleSendHttp runs an HTTP request through the platform recorder (owner-driven from Traffic page).
func (s *Server) handleSendHttp(w http.ResponseWriter, r *http.Request) {
	var body struct {
		Method  string            `json:"method"`
		URL     string            `json:"url"`
		Body    string            `json:"body"`
		Headers map[string]string `json:"headers"`
	}
	if err := decodeJSON(r, &body); err != nil {
		writeErr(w, 400, "invalid json")
		return
	}
	// Enforce SSRF guard on operator-issued requests from the web UI.
	if _, err := s.Guard.ValidateURL(r.Context(), body.URL); err != nil {
		writeErr(w, 403, err.Error())
		return
	}
	rec, err := platformtools.New(s.Store).ExecuteHTTPRequest(r.Context(), nil, body.Method, body.URL, body.Body, body.Headers, 25)
	if err != nil && rec == nil {
		writeErr(w, 400, err.Error())
		return
	}
	writeJSON(w, 200, map[string]any{"record": rec, "warning": errMsg(err)})
}

func errMsg(err error) string {
	if err == nil {
		return ""
	}
	return err.Error()
}
