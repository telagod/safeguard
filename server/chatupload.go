package server

import (
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"mime/multipart"
	"net/http"
	"os"
	"path/filepath"
	"regexp"
	"strings"

	"github.com/telagod/safeguard/db"
	"github.com/telagod/safeguard/internal/localfiles"
)

const (
	// maxChatUpload caps the combined file data in one attachment upload.
	maxChatUpload = 512 << 20 // 512 MiB
	// Allow multipart headers and boundaries in addition to the file data.
	chatUploadMultipartOverhead = 1 << 20 // 1 MiB
	chatUploadLimitMessage      = "files exceed the 512 MiB upload limit"
	// Bound the name-1, name-2, … search. Only a name collision is retried.
	maxUploadNameTries = 10000
)

// safeChatID guards the {id} path segment against traversal — task ids are numeric,
// session ids are alnum/_/- ; anything with "/" or ".." is rejected.
var safeChatID = regexp.MustCompile(`^[A-Za-z0-9_-]+$`)

// chatAttachment is one uploaded file as the frontend + agent see it. Path is relative
// to the chat's working dir (e.g. "uploads/report.txt"), which is the agent's CWD, so
// it can Read/Bash the file directly; Name/Size drive the UI card.
type chatAttachment struct {
	Name string `json:"name"`
	Path string `json:"path"`
	Size int64  `json:"size"`
	// Abs is the absolute on-disk path (m.dir is already absolute). For pre-task staging
	// (scope=staging) the frontend uses it to write the prompt into the description; task/session use composeAgentMessage, which builds the path in the backend.
	Abs string `json:"abs,omitempty"`
}

// chatUpload implements method-1 file support: it saves one or more files into a chat's
// working dir under uploads/, so the agent opens them with its existing Read/Bash tools
// and the sent message carries their paths. No LLM-layer change, no multimodal.
//
// POST /api/chat/upload?scope=task|session|staging&id=<id>, multipart field "file"
// (repeatable). Returns {attachments:[{name,path,size,abs}]}. Destination dir mirrors the
// agent CWD layout (the run directory is created like the agent creates it):
//
//	scope=task    → <workDir>/tasks/<id>/main/uploads/   (the main agent's run directory)
//	scope=session → <workDir>/sessions/<id>/uploads/
//	scope=staging → <workDir>/drafts/<id>/uploads/   (pre-task staging: the task has no ID yet;
//	                files land here first and the frontend writes their abs paths into the task description)
func (s *Server) chatUpload(w http.ResponseWriter, r *http.Request) {
	var sub string
	taskScoped := false
	switch r.URL.Query().Get("scope") {
	case "task":
		sub = "tasks"
		taskScoped = true
	case "session":
		sub = "sessions"
	case "staging":
		sub = "drafts"
	default:
		writeErr(w, 400, "scope must be task / session / staging")
		return
	}
	id := r.URL.Query().Get("id")
	if !safeChatID.MatchString(id) {
		writeErr(w, 400, "invalid id")
		return
	}
	relBase := filepath.Join(sub, id)
	if taskScoped {
		t := s.m.ResolveTask(id)
		if t == nil {
			writeErr(w, 404, "task not found")
			return
		}
		// Resolve "active" once. Use that same ID for the delete barrier,
		// the pinned directory and the path returned to the UI.
		id, ok := canonicalTaskID(t.ID)
		if !ok || id != t.ID {
			writeErr(w, 400, "invalid task id")
			return
		}
		if !s.engine.beginTaskOperation(id) {
			writeErr(w, http.StatusConflict, "Task is being deleted; cannot upload attachments")
			return
		}
		defer s.engine.decInflight(id)
		relBase = filepath.Join(sub, id, "main")
	}
	root, err := os.OpenRoot(s.m.dir)
	if err != nil {
		writeErr(w, 500, "failed to open workspace root: "+safeFSErr(err))
		return
	}
	defer root.Close()
	uploads, err := s.openChatUploads(root, relBase, sub == "drafts")
	if err != nil {
		writeErr(w, 500, "failed to create directory: "+safeFSErr(err))
		return
	}
	defer uploads.Close()
	r.Body = http.MaxBytesReader(w, r.Body, maxChatUpload+chatUploadMultipartOverhead)
	if err := r.ParseMultipartForm(32 << 20); err != nil {
		var sizeErr *http.MaxBytesError
		if errors.As(err, &sizeErr) {
			writeErr(w, http.StatusRequestEntityTooLarge, chatUploadLimitMessage)
			return
		}
		writeErr(w, 400, "failed to parse the upload: "+err.Error())
		return
	}
	defer r.MultipartForm.RemoveAll()
	files := r.MultipartForm.File["file"]
	if len(files) == 0 {
		writeErr(w, 400, "missing upload file (form field file)")
		return
	}
	var totalSize int64
	for _, hdr := range files {
		totalSize += hdr.Size
	}
	if totalSize > maxChatUpload {
		writeErr(w, http.StatusRequestEntityTooLarge, chatUploadLimitMessage)
		return
	}
	out := make([]chatAttachment, 0, len(files))
	relDir := filepath.Join(relBase, "uploads")
	for _, hdr := range files {
		name := filepath.Base(hdr.Filename) // strip any path component
		if name == "" || name == "." || name == ".." || strings.ContainsAny(name, `/\`) {
			continue
		}
		if !sameOpenDirectory(root, relDir, uploads) {
			writeErr(w, http.StatusConflict, "upload directory changed")
			return
		}
		finalName, err := saveRootChatUpload(uploads, name, hdr)
		if err != nil {
			writeErr(w, 500, "Save failed: "+safeFSErr(err))
			return
		}
		if !sameOpenDirectory(root, relDir, uploads) {
			writeErr(w, http.StatusConflict, "upload directory changed")
			return
		}
		abs := filepath.Join(s.m.dir, relDir, finalName)
		out = append(out, chatAttachment{Name: finalName, Path: "uploads/" + finalName, Size: hdr.Size, Abs: abs})
	}
	writeJSON(w, 200, map[string]any{"attachments": out})
}

// Create the run layout through the same pinned directories used for the
// upload. A best-effort path-based MkdirAll could already have followed a
// link before the upload directory was checked.
func (s *Server) openChatUploads(root *os.Root, relBase string, draft bool) (*os.Root, error) {
	if draft {
		return localfiles.OpenDataDir(root, filepath.Join(relBase, "uploads"), 0o755)
	}
	if !filepath.IsLocal(relBase) || filepath.Clean(relBase) != relBase {
		return nil, errPathEscape
	}
	parts := strings.Split(relBase, string(filepath.Separator))
	parent := root
	for i, part := range parts {
		mode, gid := os.FileMode(0o775), 0
		if s.execPriv.Enabled {
			mode = 0o755
			if i == len(parts)-1 {
				mode, gid = runDirMode, int(s.execPriv.GID)
			}
		}
		var dir *os.Root
		var err error
		if parent == root {
			dir, err = localfiles.OpenDataDir(root, part, mode.Perm())
		} else {
			dir, err = localfiles.OpenChild(parent, part, mode.Perm())
		}
		if parent != root {
			parent.Close()
		}
		if err != nil {
			return nil, err
		}
		if s.execPriv.Enabled {
			f, err := dir.Open(".")
			if err == nil {
				if err = f.Chown(0, gid); err == nil {
					err = f.Chmod(mode)
				}
				err = errors.Join(err, f.Close())
			}
			if err != nil {
				dir.Close()
				return nil, err
			}
		}
		parent = dir
	}
	defer parent.Close()
	return localfiles.OpenChild(parent, "uploads", 0o755)
}

// composeAgentMessage appends an attachment manifest to the user's message so the agent
// knows which files were uploaded and where to Read them. baseDir is the agent's working
// dir (its CWD); we emit ABSOLUTE paths (baseDir + relative) so the agent can Read/Bash
// them unambiguously regardless of how it interprets relative paths.
func composeAgentMessage(msg string, atts []chatAttachment, baseDir string) string {
	if len(atts) == 0 {
		return msg
	}
	var b strings.Builder
	b.WriteString(msg)
	b.WriteString("\n\n[User-uploaded attachments] (absolute paths; use Read/Bash to view them):")
	for _, a := range atts {
		fmt.Fprintf(&b, "\n- %s (%s)", filepath.Join(baseDir, a.Path), humanBytes(a.Size))
	}
	return b.String()
}

// userActivityWithAttachments builds the persisted 'user' activity. With attachments,
// Detail holds JSON {text, attachments} so the transcript renders text + attachment
// cards; Summary stays the plain text (the list payload omits Detail, lazy-loaded).
func userActivityWithAttachments(worker, text string, atts []chatAttachment) db.Activity {
	a := db.Activity{Worker: worker, Kind: "user", Summary: text}
	if len(atts) > 0 {
		blob, _ := json.Marshal(map[string]any{"text": text, "attachments": atts})
		a.Detail = string(blob)
	}
	return a
}

func humanBytes(n int64) string {
	switch {
	case n >= 1<<20:
		return fmt.Sprintf("%.1f MB", float64(n)/(1<<20))
	case n >= 1<<10:
		return fmt.Sprintf("%.1f KB", float64(n)/(1<<10))
	default:
		return fmt.Sprintf("%d B", n)
	}
}

// ensureRootRealDir creates each missing component of relDir inside root via
// root.Mkdir and verifies via root.Lstat that every component (including the
// final directory) is a real directory, never a symlink.
func ensureRootRealDir(root *os.Root, relDir string, perm os.FileMode) error {
	clean := filepath.Clean(relDir)
	if clean == "." || clean == ".." || strings.HasPrefix(clean, ".."+string(filepath.Separator)) || filepath.IsAbs(clean) {
		return fmt.Errorf("invalid relative directory %q", relDir)
	}
	parts := strings.Split(filepath.ToSlash(clean), "/")
	cur := ""
	for _, part := range parts {
		if part == "" || part == "." {
			continue
		}
		if cur == "" {
			cur = part
		} else {
			cur = filepath.Join(cur, part)
		}
		if err := root.Mkdir(cur, perm); err != nil && !errors.Is(err, os.ErrExist) {
			return err
		}
		fi, err := root.Lstat(cur)
		if err != nil {
			return err
		}
		if !fi.IsDir() || fi.Mode()&os.ModeSymlink != 0 {
			return fmt.Errorf("path %q is not a real directory", cur)
		}
	}
	fi, err := root.Lstat(clean)
	if err != nil {
		return err
	}
	if !fi.IsDir() || fi.Mode()&os.ModeSymlink != 0 {
		return fmt.Errorf("path %q is not a real directory", clean)
	}
	return nil
}

// The directory stays pinned from name selection through exclusive creation.
func saveRootChatUpload(uploads *os.Root, name string, hdr *multipart.FileHeader) (string, error) {
	src, err := hdr.Open()
	if err != nil {
		return "", err
	}
	defer src.Close()
	return writeUniqueChatUpload(uploads, name, src, hdr.Size)
}

// Only an exclusive create claims the name. A collision leaves the source
// unread, so parallel requests can safely try the next suffix.
func writeUniqueChatUpload(uploads *os.Root, name string, src io.Reader, size int64) (string, error) {
	ext := filepath.Ext(name)
	stem := strings.TrimSuffix(name, ext)
	for i := 0; i <= maxUploadNameTries; i++ {
		candidate := name
		if i > 0 {
			candidate = fmt.Sprintf("%s-%d%s", stem, i, ext)
		}
		if err := writeNewAttachment(uploads, candidate, src, size, 0o644); err == nil {
			return candidate, nil
		} else if !errors.Is(err, os.ErrExist) {
			return "", err
		}
	}
	return "", fmt.Errorf("no free name for upload %q", name)
}
