package server

import (
	"net/http"
	"strconv"
	"strings"
)

// listCollections returns all named asset collections newest-updated first.
func (s *Server) listCollections(w http.ResponseWriter, r *http.Request) {
	if s.pg(w) == nil {
		return
	}
	cols, err := s.m.pg.ListCollections()
	if err != nil {
		writeErr(w, 500, err.Error())
		return
	}
	writeJSON(w, 200, map[string]any{"collections": cols})
}

// getCollection returns a single asset collection along with its member asset IDs.
func (s *Server) getCollection(w http.ResponseWriter, r *http.Request) {
	if s.pg(w) == nil {
		return
	}
	id, err := strconv.ParseInt(r.PathValue("id"), 10, 64)
	if err != nil || id <= 0 {
		writeErr(w, 400, "invalid collection id")
		return
	}
	col, err := s.m.pg.GetCollection(id)
	if err != nil {
		writeErr(w, 500, err.Error())
		return
	}
	if col == nil {
		writeErr(w, 404, "collection not found")
		return
	}
	memberIDs, err := s.m.pg.CollectionAssetIDs(id)
	if err != nil {
		writeErr(w, 500, err.Error())
		return
	}
	if memberIDs == nil {
		memberIDs = []int64{}
	}
	writeJSON(w, 200, map[string]any{
		"collection": col,
		"asset_ids":  memberIDs,
	})
}

// createCollection creates or updates a named asset collection with optional initial asset members.
func (s *Server) createCollection(w http.ResponseWriter, r *http.Request) {
	if s.pg(w) == nil {
		return
	}
	var req struct {
		Name     string  `json:"name"`
		Query    string  `json:"query"`
		Source   string  `json:"source"`
		AssetIDs []int64 `json:"asset_ids"`
	}
	if err := decode(w, r, &req); err != nil {
		writeErr(w, 400, "invalid JSON: "+err.Error())
		return
	}
	req.Name = strings.TrimSpace(req.Name)
	if req.Name == "" {
		writeErr(w, 400, "name is required")
		return
	}
	src := strings.TrimSpace(req.Source)
	if src == "" {
		src = "manual"
	}
	id, err := s.m.pg.UpsertCollection(req.Name, strings.TrimSpace(req.Query), src)
	if err != nil {
		writeErr(w, 500, err.Error())
		return
	}
	if len(req.AssetIDs) > 0 {
		if err := s.m.pg.AddCollectionMembers(id, req.AssetIDs); err != nil {
			writeErr(w, 500, err.Error())
			return
		}
	}
	col, err := s.m.pg.GetCollection(id)
	if err != nil {
		writeErr(w, 500, err.Error())
		return
	}
	writeJSON(w, 200, map[string]any{"collection": col})
}

// deleteCollection deletes a collection; member links and task_scope references cascade.
func (s *Server) deleteCollection(w http.ResponseWriter, r *http.Request) {
	if s.pg(w) == nil {
		return
	}
	id, err := strconv.ParseInt(r.PathValue("id"), 10, 64)
	if err != nil || id <= 0 {
		writeErr(w, 400, "invalid collection id")
		return
	}
	if err := s.m.pg.DeleteCollection(id); err != nil {
		writeErr(w, 500, err.Error())
		return
	}
	writeJSON(w, 200, map[string]any{"ok": true})
}
