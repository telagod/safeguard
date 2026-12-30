package server

import (
	"fmt"
	"net/http"
	"net/url"
	"strings"
)

func (s *Server) handleGetRunFiles(w http.ResponseWriter, r *http.Request) {
	if s.Manager == nil {
		writeErr(w, 503, "manager not configured")
		return
	}
	id := r.PathValue("id")
	items, workBytes, archiveBytes := s.Manager.ListRunFiles(r.Context(), id)
	writeJSON(w, 200, map[string]any{"items": items, "work_dir_bytes": workBytes, "archive_bytes": archiveBytes})
}

func (s *Server) handleGetRunFileContent(w http.ResponseWriter, r *http.Request) {
	if s.Manager == nil {
		writeErr(w, 503, "manager not configured")
		return
	}
	id := r.PathValue("id")
	p := r.URL.Query().Get("path")
	txt, truncated, size, err := s.Manager.ReadRunFileContent(id, p)
	if err != nil {
		writeErr(w, 400, err.Error())
		return
	}
	writeJSON(w, 200, map[string]any{"path": p, "content": txt, "truncated": truncated, "size": size, "is_archive_member": strings.HasPrefix(p, "archive:")})
}

func (s *Server) handleDownloadRunFile(w http.ResponseWriter, r *http.Request) {
	if s.Manager == nil {
		writeErr(w, 503, "manager not configured")
		return
	}
	id := r.PathValue("id")
	p := r.URL.Query().Get("path")
	if strings.HasPrefix(p, "archive:") || strings.HasPrefix(p, "host/") {
		// Read text content and serve as file attachment
		txt, _, _, err := s.Manager.ReadRunFileContent(id, p)
		if err != nil {
			writeErr(w, 404, err.Error())
			return
		}
		name := strings.ReplaceAll(p, ":", "_")
		name = strings.ReplaceAll(name, "/", "_")
		w.Header().Set("Content-Type", "text/plain; charset=utf-8")
		w.Header().Set("Content-Disposition", "attachment; filename*=UTF-8''"+url.PathEscape(name))
		_, _ = w.Write([]byte(txt))
		return
	}
	// Serve raw workspace file bytes
	data, size, err := s.Manager.ReadRunFileRawBytes(id, p)
	if err != nil {
		writeErr(w, 404, err.Error())
		return
	}
	filename := "download"
	if idx := strings.LastIndexByte(p, '/'); idx >= 0 {
		filename = p[idx+1:]
	} else if p != "" {
		filename = p
	}
	w.Header().Set("Content-Type", "application/octet-stream")
	w.Header().Set("Content-Disposition", "attachment; filename*=UTF-8''"+url.PathEscape(filename))
	w.Header().Set("Content-Length", strconvInt(size))
	_, _ = w.Write(data)
}

func (s *Server) handleExportRunZip(w http.ResponseWriter, r *http.Request) {
	if s.Manager == nil {
		writeErr(w, 503, "manager not configured")
		return
	}
	id := r.PathValue("id")
	w.Header().Set("Content-Type", "application/zip")
	w.Header().Set("Content-Disposition", "attachment; filename*=UTF-8''"+url.PathEscape("run-"+id+"-bundle.zip"))
	if err := s.Manager.WriteRunExportZip(r.Context(), id, w); err != nil {
		// headers already written; best effort
		return
	}
}

func (s *Server) handleStorageStats(w http.ResponseWriter, r *http.Request) {
	if s.Manager == nil {
		writeErr(w, 503, "manager not configured")
		return
	}
	st, err := s.Manager.StorageStats(r.Context())
	if err != nil {
		writeErr(w, 500, err.Error())
		return
	}
	writeJSON(w, 200, st)
}

func (s *Server) handleRunStorageGuard(w http.ResponseWriter, r *http.Request) {
	if s.Manager == nil {
		writeErr(w, 503, "manager not configured")
		return
	}
	var in struct{ Mode string `json:"mode"` }
	_ = decodeJSON(r, &in)
	if in.Mode != "hard" {
		in.Mode = "compress"
	}
	res, err := s.Manager.RunStorageGuard(r.Context(), in.Mode)
	if err != nil {
		writeErr(w, 500, err.Error())
		return
	}
	writeJSON(w, 200, map[string]any{
		"ok": true, "freed_bytes": res.FreedBytes, "compressed_files": res.CompressedFiles,
		"cleaned_files": res.CleanedFiles, "note": res.Note, "result": res,
	})
}

func strconvInt(n int64) string {
	return fmt.Sprintf("%d", n)
}
