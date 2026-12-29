package server

import (
	"io"
	"net/http"

	"github.com/telagod/safeguard/next/skillsvc"
)

func (s *Server) skillsLib(w http.ResponseWriter) *skillsvc.Library {
	if s.Skills == nil {
		writeErr(w, 503, "skills library is not configured")
		return nil
	}
	return s.Skills
}

func (s *Server) handleListSkills(w http.ResponseWriter, r *http.Request) {
	l := s.skillsLib(w)
	if l == nil {
		return
	}
	items, err := l.List()
	if err != nil {
		writeErr(w, 500, err.Error())
		return
	}
	writeJSON(w, 200, map[string]any{"items": items})
}

func (s *Server) handleCreateSkill(w http.ResponseWriter, r *http.Request) {
	l := s.skillsLib(w)
	if l == nil {
		return
	}
	var body struct {
		Name         string `json:"name"`
		Description  string `json:"description"`
		Instructions string `json:"instructions"`
	}
	if err := decodeJSON(r, &body); err != nil {
		writeErr(w, 400, "invalid json")
		return
	}
	if err := l.Create(body.Name, body.Description, body.Instructions); err != nil {
		writeErr(w, 400, err.Error())
		return
	}
	s.audit(r, "skill.create", body.Name, "")
	writeJSON(w, 200, map[string]any{"ok": true, "name": body.Name})
}

func (s *Server) handleUploadSkillZip(w http.ResponseWriter, r *http.Request) {
	l := s.skillsLib(w)
	if l == nil {
		return
	}
	r.Body = http.MaxBytesReader(w, r.Body, 32<<20)
	if err := r.ParseMultipartForm(32 << 20); err != nil {
		writeErr(w, 400, "multipart form too large or invalid")
		return
	}
	overwrite := r.FormValue("overwrite") == "true" || r.URL.Query().Get("overwrite") == "1"
	f, _, err := r.FormFile("file")
	if err != nil {
		writeErr(w, 400, "missing file field (zip)")
		return
	}
	defer f.Close()
	data, err := io.ReadAll(io.LimitReader(f, 32<<20))
	if err != nil {
		writeErr(w, 400, "read failed")
		return
	}
	name, err := l.UploadZip(data, overwrite)
	if err != nil {
		writeErr(w, 400, err.Error())
		return
	}
	s.audit(r, "skill.upload", name, "")
	writeJSON(w, 200, map[string]any{"ok": true, "name": name})
}

func (s *Server) handlePatchSkillMeta(w http.ResponseWriter, r *http.Request) {
	l := s.skillsLib(w)
	if l == nil {
		return
	}
	name := r.PathValue("name")
	var body struct {
		Enabled     *bool  `json:"enabled"`
		Description string `json:"description"`
	}
	if err := decodeJSON(r, &body); err != nil {
		writeErr(w, 400, "invalid json")
		return
	}
	if body.Enabled != nil {
		if err := l.SetEnabled(name, *body.Enabled); err != nil {
			writeErr(w, 400, err.Error())
			return
		}
	}
	if body.Description != "" {
		if err := l.UpdateMeta(name, body.Description); err != nil {
			writeErr(w, 400, err.Error())
			return
		}
	}
	s.audit(r, "skill.update_meta", name, "")
	writeJSON(w, 200, map[string]any{"ok": true})
}

func (s *Server) handleDeleteSkill(w http.ResponseWriter, r *http.Request) {
	l := s.skillsLib(w)
	if l == nil {
		return
	}
	name := r.PathValue("name")
	if err := l.DeleteSkill(name); err != nil {
		writeErr(w, 400, err.Error())
		return
	}
	s.audit(r, "skill.delete", name, "")
	writeJSON(w, 200, map[string]any{"ok": true})
}

func (s *Server) handleListSkillFiles(w http.ResponseWriter, r *http.Request) {
	l := s.skillsLib(w)
	if l == nil {
		return
	}
	files, err := l.Files(r.PathValue("name"))
	if err != nil {
		writeErr(w, 400, err.Error())
		return
	}
	writeJSON(w, 200, map[string]any{"files": files})
}

func (s *Server) handleReadSkillFile(w http.ResponseWriter, r *http.Request) {
	l := s.skillsLib(w)
	if l == nil {
		return
	}
	rel := r.URL.Query().Get("path")
	content, err := l.ReadFile(r.PathValue("name"), rel)
	if err != nil {
		writeErr(w, 400, err.Error())
		return
	}
	writeJSON(w, 200, map[string]any{"path": rel, "content": content})
}

func (s *Server) handleWriteSkillFile(w http.ResponseWriter, r *http.Request) {
	l := s.skillsLib(w)
	if l == nil {
		return
	}
	var body struct {
		Path    string `json:"path"`
		Content string `json:"content"`
	}
	if err := decodeJSON(r, &body); err != nil {
		writeErr(w, 400, "invalid json")
		return
	}
	if err := l.WriteFile(r.PathValue("name"), body.Path, []byte(body.Content)); err != nil {
		writeErr(w, 400, err.Error())
		return
	}
	s.audit(r, "skill.write_file", r.PathValue("name"), body.Path)
	writeJSON(w, 200, map[string]any{"ok": true})
}

func (s *Server) handleMkdirSkillDir(w http.ResponseWriter, r *http.Request) {
	l := s.skillsLib(w)
	if l == nil {
		return
	}
	var body struct {
		Path string `json:"path"`
	}
	if err := decodeJSON(r, &body); err != nil {
		writeErr(w, 400, "invalid json")
		return
	}
	if err := l.CreateDir(r.PathValue("name"), body.Path); err != nil {
		writeErr(w, 400, err.Error())
		return
	}
	writeJSON(w, 200, map[string]any{"ok": true})
}

func (s *Server) handleDeleteSkillPath(w http.ResponseWriter, r *http.Request) {
	l := s.skillsLib(w)
	if l == nil {
		return
	}
	if err := l.DeletePath(r.PathValue("name"), r.URL.Query().Get("path")); err != nil {
		writeErr(w, 400, err.Error())
		return
	}
	writeJSON(w, 200, map[string]any{"ok": true})
}
