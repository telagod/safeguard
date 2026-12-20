package server

import (
	"bytes"
	"crypto/rand"
	"errors"
	"io"
	"mime/multipart"
	"net/http"
	"net/url"
	"os"
	"path/filepath"
	"sort"
	"strings"
	"unicode/utf8"

	"github.com/telagod/safeguard/internal/localfiles"
)

// Workspace file manager — browse / view / edit / download / upload / delete the
// shared work dir (s.m.dir), where all agents write their artifacts. Every path is
// confined to the work dir root (traversal via ".." is neutralised). All routes sit
// behind requireAuth (see Handler()).

const (
	maxWorkspaceRead   = 2 << 20   // 2 MiB: files bigger than this aren't inlined for view/edit (download instead)
	maxWorkspaceUpload = 512 << 20 // 512 MiB per upload request
)

var errWorkspaceTargetIsDir = errors.New("destination is a directory")

// wsBeforeWriteHook is an optional test hook invoked after wsResolveConfined
// succeeds and immediately before the root-anchored write executes, allowing
// deterministic TOCTOU regression tests (always nil in production).
var wsBeforeWriteHook func()

// wsBeforeIOHook is an optional test hook invoked after wsResolveConfined
// succeeds and immediately before the root-anchored read/list/delete/download
// executes, allowing deterministic TOCTOU regression tests (always nil in
// production).
var wsBeforeIOHook func()

// wsRelToRoot converts an absolute path into a clean name relative to realRoot
// suitable for os.Root operations. It returns "." when path == realRoot.
func wsRelToRoot(realRoot, path string) (string, error) {
	rel, err := filepath.Rel(realRoot, path)
	if err != nil {
		return "", errPathEscape
	}
	if rel == ".." || strings.HasPrefix(rel, ".."+string(filepath.Separator)) || filepath.IsAbs(rel) {
		return "", errPathEscape
	}
	return rel, nil
}

// wsConfinedRel converts cp.realPath into a clean path relative to cp.realRoot
// suitable for os.Root operations. It returns "." when cp.realPath == cp.realRoot.
func wsConfinedRel(cp confinedPath) (string, error) {
	return wsRelToRoot(cp.realRoot, cp.realPath)
}

// wsEntryRel converts cp.entryPath into a clean path relative to cp.realRoot.
// Unlike cp.realPath, entryPath keeps a symlink in the final component, so a
// delete removes the link itself rather than the destination it points at.
func wsEntryRel(cp confinedPath) (string, error) {
	return wsRelToRoot(cp.realRoot, cp.entryPath)
}

func wsWriteInRoot(realRoot, rel string, content []byte) error {
	root, err := os.OpenRoot(realRoot)
	if err != nil {
		return err
	}
	defer root.Close()
	dir, err := localfiles.OpenDataDir(root, filepath.Dir(rel), 0o755)
	if err != nil {
		return err
	}
	defer dir.Close()
	name := filepath.Base(rel)
	before, err := dir.Lstat(name)
	if errors.Is(err, os.ErrNotExist) {
		return writeNewAttachment(dir, name, bytes.NewReader(content), int64(len(content)), 0o644)
	}
	if err != nil {
		return err
	}
	if before.IsDir() {
		return errWorkspaceTargetIsDir
	}
	// Write a fresh inode. A concurrent link or FIFO substitution cannot
	// redirect, block or truncate a write through the old name.
	original, err := localfiles.OpenDataRegular(dir, name, before)
	if err != nil {
		return err
	}
	defer original.Close()
	tmp := ".workspace-" + rand.Text()
	out, err := dir.OpenFile(tmp, os.O_WRONLY|os.O_CREATE|os.O_EXCL, 0o600)
	if err != nil {
		return err
	}
	defer dir.Remove(tmp)
	fresh, err := out.Stat()
	if err == nil {
		_, err = out.Write(content)
	}
	if err == nil {
		err = copyWorkspacePermissions(out, before)
	}
	if err := errors.Join(err, out.Close()); err != nil {
		return err
	}
	if !sameOpenDirectory(root, filepath.Dir(rel), dir) {
		return errPathEscape
	}
	for path, expected := range map[string]os.FileInfo{name: before, tmp: fresh} {
		current, err := dir.Lstat(path)
		if err != nil || !current.Mode().IsRegular() || !os.SameFile(expected, current) || !localfiles.SingleLink(nil, current) {
			return errPathEscape
		}
	}
	return dir.Rename(tmp, name)
}

func wsMkdirInRoot(realRoot, rel string) error {
	root, err := os.OpenRoot(realRoot)
	if err != nil {
		return err
	}
	defer root.Close()
	dir, err := localfiles.OpenDataDir(root, rel, 0o755)
	if err != nil {
		return err
	}
	return dir.Close()
}

func saveRootUpload(dir *os.Root, name string, hdr *multipart.FileHeader) error {
	if fi, err := dir.Lstat(name); err == nil {
		if !fi.Mode().IsRegular() || !localfiles.SingleLink(nil, fi) {
			return errPathEscape
		}
		return os.ErrExist
	} else if !errors.Is(err, os.ErrNotExist) {
		return err
	}
	src, err := hdr.Open()
	if err != nil {
		return err
	}
	defer src.Close()
	return writeNewAttachment(dir, name, src, hdr.Size, 0o644)
}

// wsResolveConfined maps a user-supplied relative path to a canonicalized path
// inside the work dir, resolving symlinks in every component and rejecting any
// traversal, broken symlink, symlink loop, or destination that escapes s.m.dir.
func (s *Server) wsResolveConfined(rel string) (confinedPath, bool) {
	cp, err := resolveWithinRoot(s.m.dir, rel, true)
	if err != nil {
		return confinedPath{}, false
	}
	// Check both the requested path and the resolved names. A link inside a
	// protected directory must not become deletable by pointing it elsewhere.
	parts, err := splitRelSegments(rel, true)
	if err != nil || workspacePathDenied(cp.realRoot, filepath.Join(cp.realRoot, filepath.Join(parts...))) ||
		workspacePathDenied(cp.realRoot, cp.entryPath) || workspacePathDenied(cp.realRoot, cp.realPath) {
		return confinedPath{}, false
	}
	return cp, true
}

// workspaceDeniedPrefixes are platform-internal subtrees under the data dir
// that the workspace file manager must not expose. traffic/_ca holds the
// capture proxy CA private key; traffic/_index holds the SQLite exchange index;
// traffic/_blobs holds the captured bodies the index refers to by hash.
var workspaceDeniedPrefixes = []string{
	"traffic/_ca", "traffic/_index", "traffic/_blobs", "archives", "egress-audit",
	"keys", "config.json", jwtKeyFilename, "secret.key", "transcripts", "noa",
	"exec-home", "exec-scripts", ".exec-permissions-v1",
}

// workspacePathDenied reports whether realPath lands in a platform-internal
// subtree. It compares the canonicalized path relative to the real root, so a
// symlink alias cannot reach a denied directory. Segments are lower-cased and
// trailing dots/spaces are trimmed because Windows resolves those spellings to
// the same directory.
func workspacePathDenied(realRoot, realPath string) bool {
	rel, err := filepath.Rel(realRoot, realPath)
	if err != nil {
		return true // fail closed
	}
	rel = filepath.ToSlash(rel)
	if rel == ".." || strings.HasPrefix(rel, "../") || strings.HasPrefix(rel, "/") {
		return true // outside the root: fail closed
	}
	segs := strings.Split(rel, "/")
	for i, seg := range segs {
		segs[i] = strings.ToLower(strings.TrimRight(seg, ". "))
	}
	rel = strings.Join(segs, "/")
	for _, prefix := range workspaceDeniedPrefixes {
		if rel == prefix || strings.HasPrefix(rel, prefix+"/") {
			return true
		}
	}
	return false
}

// workspaceHoldsDenied reports whether a platform-internal subtree lies beneath
// path, so that removing path would remove it too. Segments are normalised as
// in workspacePathDenied.
func workspaceHoldsDenied(realRoot, path string) bool {
	rel, err := filepath.Rel(realRoot, path)
	if err != nil {
		return true // fail closed
	}
	segs := strings.Split(filepath.ToSlash(rel), "/")
	for i, seg := range segs {
		segs[i] = strings.ToLower(strings.TrimRight(seg, ". "))
	}
	rel = strings.Join(segs, "/")
	for _, prefix := range workspaceDeniedPrefixes {
		if strings.HasPrefix(prefix, rel+"/") {
			return true
		}
	}
	return false
}

// wsRel renders an absolute path back as a workspace-relative path (forward slashes).
func (s *Server) wsRel(abs string) string {
	base, err := resolveRealRoot(s.m.dir)
	if err != nil {
		base = filepath.Clean(s.m.dir)
	}
	rel, err := filepath.Rel(base, abs)
	if err != nil || rel == "." {
		return ""
	}
	return filepath.ToSlash(rel)
}

type wsEntry struct {
	Name  string `json:"name"`
	Path  string `json:"path"`
	Dir   bool   `json:"dir"`
	Size  int64  `json:"size"`
	MTime int64  `json:"mtime"` // unix millis
}

// GET /api/workspace/list?path=<rel>
func (s *Server) wsList(w http.ResponseWriter, r *http.Request) {
	cp, ok := s.wsResolveConfined(r.URL.Query().Get("path"))
	if !ok {
		writeErr(w, 400, "invalid path")
		return
	}
	rel, err := wsConfinedRel(cp)
	if err != nil {
		writeErr(w, 400, "invalid path")
		return
	}
	if wsBeforeIOHook != nil {
		wsBeforeIOHook()
	}
	root, err := os.OpenRoot(cp.realRoot)
	if err != nil {
		writeErr(w, 500, safeFSErr(err))
		return
	}
	defer root.Close()
	target, err := localfiles.OpenDataDir(root, rel, 0)
	if err != nil {
		switch {
		case errors.Is(err, os.ErrNotExist):
			writeErr(w, 404, "path does not exist")
		case errors.Is(err, errPathEscape):
			writeErr(w, 400, "invalid directory")
		default:
			writeErr(w, 500, safeFSErr(err))
		}
		return
	}
	defer target.Close()
	dir, err := target.Open(".")
	if err != nil {
		writeErr(w, 500, safeFSErr(err))
		return
	}
	defer dir.Close()
	ents, err := dir.ReadDir(-1)
	if err != nil {
		writeErr(w, 500, safeFSErr(err))
		return
	}
	abs := cp.realPath
	out := make([]wsEntry, 0, len(ents))
	for _, e := range ents {
		if workspacePathDenied(cp.realRoot, filepath.Join(abs, e.Name())) {
			continue
		}
		info, err := target.Lstat(e.Name())
		if err != nil {
			continue
		}
		out = append(out, wsEntry{
			Name:  e.Name(),
			Path:  s.wsRel(filepath.Join(abs, e.Name())),
			Dir:   info.IsDir(),
			Size:  info.Size(),
			MTime: info.ModTime().UnixMilli(),
		})
	}
	// Directories first, each sorted by name (case-insensitively, with a
	// deterministic tie-breaker for names that differ only in case).
	sort.Slice(out, func(i, j int) bool {
		if out[i].Dir != out[j].Dir {
			return out[i].Dir
		}
		li, lj := strings.ToLower(out[i].Name), strings.ToLower(out[j].Name)
		if li != lj {
			return li < lj
		}
		return out[i].Name < out[j].Name
	})
	writeJSON(w, 200, map[string]any{"path": s.wsRel(abs), "entries": out})
}

// The workspace generally permits aliases to other visible directories.
// Upload references, including a staged image's digest, must resolve under
// the exact path recorded in the transcript.
func workspaceAttachmentRel(cp confinedPath, requested string) (string, error) {
	rel, err := wsConfinedRel(cp)
	if err != nil {
		return "", err
	}
	parts, err := splitRelSegments(requested, true)
	if err != nil {
		return "", err
	}
	original := filepath.Join(parts...)
	isUpload := func(path string) bool {
		for _, segment := range strings.Split(filepath.ToSlash(path), "/") {
			if strings.EqualFold(strings.TrimRight(segment, ". "), "uploads") {
				return true
			}
		}
		return false
	}
	if original != rel && (isUpload(original) || isUpload(rel)) {
		return "", errPathEscape
	}
	return rel, nil
}

type workspacePreview struct {
	path, name string
	file       *os.File
	info       os.FileInfo
	content    io.ReadSeeker
}

func (s *Server) openWorkspacePreview(w http.ResponseWriter, r *http.Request) *workspacePreview {
	requested := r.URL.Query().Get("path")
	cp, ok := s.wsResolveConfined(requested)
	if !ok {
		writeErr(w, 400, "invalid path")
		return nil
	}
	rel, err := workspaceAttachmentRel(cp, requested)
	if err != nil {
		writeErr(w, 400, "invalid path")
		return nil
	}
	if wsBeforeIOHook != nil {
		wsBeforeIOHook()
	}
	root, err := os.OpenRoot(cp.realRoot)
	if err != nil {
		writeErr(w, 500, safeFSErr(err))
		return nil
	}
	defer root.Close()
	file, err := localfiles.OpenDataRegular(root, rel, nil)
	if err != nil {
		switch {
		case errors.Is(err, os.ErrNotExist):
			writeErr(w, 404, "file does not exist")
		case errors.Is(err, errPathEscape):
			writeErr(w, 400, "invalid path or file type")
		default:
			writeErr(w, 500, safeFSErr(err))
		}
		return nil
	}
	fi, err := file.Stat()
	if err != nil || !localfiles.SingleLink(file, fi) {
		file.Close()
		writeErr(w, 400, "invalid file")
		return nil
	}
	content, err := verifiedOperatorPreview(file, rel)
	if err != nil {
		file.Close()
		writeErr(w, http.StatusConflict, "operator image has changed")
		return nil
	}
	return &workspacePreview{path: s.wsRel(cp.realPath), name: filepath.Base(cp.entryPath), file: file, info: fi, content: content}
}

// GET /api/workspace/read?path=<rel> — inline text for view/edit. Binary or oversize
// files return {binary:true}/{too_large:true} with no content (use download instead).
func (s *Server) wsRead(w http.ResponseWriter, r *http.Request) {
	p := s.openWorkspacePreview(w, r)
	if p == nil {
		return
	}
	defer p.file.Close()
	if p.info.Size() > maxWorkspaceRead {
		writeJSON(w, 200, map[string]any{"path": p.path, "size": p.info.Size(), "too_large": true, "binary": true})
		return
	}
	data, err := io.ReadAll(io.LimitReader(p.content, maxWorkspaceRead+1))
	if err != nil {
		writeErr(w, 500, safeFSErr(err))
		return
	}
	if len(data) > maxWorkspaceRead {
		writeJSON(w, 200, map[string]any{"path": p.path, "size": p.info.Size(), "too_large": true, "binary": true})
		return
	}
	if bytes.IndexByte(data, 0) >= 0 || !utf8.Valid(data) {
		writeJSON(w, 200, map[string]any{"path": p.path, "size": p.info.Size(), "binary": true})
		return
	}
	writeJSON(w, 200, map[string]any{"path": p.path, "size": p.info.Size(), "binary": false, "content": string(data)})
}

// POST /api/workspace/write  {path, content} — create/overwrite a text file.
func (s *Server) wsWrite(w http.ResponseWriter, r *http.Request) {
	var req struct {
		Path    string `json:"path"`
		Content string `json:"content"`
	}
	if err := decode(w, r, &req); err != nil {
		writeErr(w, 400, err.Error())
		return
	}
	cp, ok := s.wsResolveConfined(req.Path)
	if !ok || cp.realPath == cp.realRoot {
		writeErr(w, 400, "invalid path")
		return
	}
	rel, err := wsConfinedRel(cp)
	if err != nil || rel == "." {
		writeErr(w, 400, "invalid path")
		return
	}
	if wsBeforeWriteHook != nil {
		wsBeforeWriteHook()
	}
	if err := wsWriteInRoot(cp.realRoot, rel, []byte(req.Content)); err != nil {
		if errors.Is(err, errWorkspaceTargetIsDir) {
			writeErr(w, 400, "destination is a directory")
			return
		}
		if errors.Is(err, errPathEscape) {
			writeErr(w, 400, "invalid path or file type")
			return
		}
		writeErr(w, 500, safeFSErr(err))
		return
	}
	writeJSON(w, 200, map[string]any{"ok": true, "path": s.wsRel(cp.realPath)})
}

// POST /api/workspace/mkdir  {path}
func (s *Server) wsMkdir(w http.ResponseWriter, r *http.Request) {
	var req struct {
		Path string `json:"path"`
	}
	if err := decode(w, r, &req); err != nil {
		writeErr(w, 400, err.Error())
		return
	}
	cp, ok := s.wsResolveConfined(req.Path)
	if !ok || cp.realPath == cp.realRoot {
		writeErr(w, 400, "invalid path")
		return
	}
	rel, err := wsConfinedRel(cp)
	if err != nil || rel == "." {
		writeErr(w, 400, "invalid path")
		return
	}
	if wsBeforeWriteHook != nil {
		wsBeforeWriteHook()
	}
	if err := wsMkdirInRoot(cp.realRoot, rel); err != nil {
		writeErr(w, 500, safeFSErr(err))
		return
	}
	writeJSON(w, 200, map[string]any{"ok": true, "path": s.wsRel(cp.realPath)})
}

// DELETE /api/workspace/delete?path=<rel> — removes a file or a directory tree
// (confined to the work dir; the root itself can't be deleted).
func (s *Server) wsDelete(w http.ResponseWriter, r *http.Request) {
	cp, ok := s.wsResolveConfined(r.URL.Query().Get("path"))
	if !ok {
		writeErr(w, 400, "invalid path")
		return
	}
	if cp.realPath == cp.realRoot {
		writeErr(w, 400, "cannot delete the workspace root directory")
		return
	}
	// entryPath is what RemoveAll removes: a symlink is removed as a link, a
	// directory with everything beneath it.
	if workspaceHoldsDenied(cp.realRoot, cp.entryPath) {
		writeErr(w, 400, "cannot delete a directory that holds platform data (the capture CA, index and blob store)")
		return
	}
	if !cp.exists {
		writeErr(w, 404, "path does not exist")
		return
	}
	rel, err := wsEntryRel(cp)
	if err != nil || rel == "." {
		writeErr(w, 400, "invalid path")
		return
	}
	if wsBeforeIOHook != nil {
		wsBeforeIOHook()
	}
	root, err := os.OpenRoot(cp.realRoot)
	if err != nil {
		writeErr(w, 500, safeFSErr(err))
		return
	}
	defer root.Close()
	// Remove only the final name in the pinned parent. A final symlink
	// is itself removed, and parent components cannot redirect the delete.
	parent, err := localfiles.OpenDataDir(root, filepath.Dir(rel), 0)
	if err != nil {
		writeErr(w, 400, "invalid path")
		return
	}
	defer parent.Close()
	// RemoveAll would descend into a mounted directory before failing to
	// unlink its mount point. Reject the entire operation before any removal.
	if err := localfiles.RemoveTree(parent, filepath.Base(rel)); err != nil {
		if errors.Is(err, localfiles.ErrInvalidPath) {
			writeErr(w, http.StatusConflict, "workspace mount boundary could not be verified")
			return
		}
		writeErr(w, 500, safeFSErr(err))
		return
	}
	writeJSON(w, 200, map[string]any{"ok": true})
}

// GET /api/workspace/download?path=<rel> — stream a file as an attachment.
func (s *Server) wsDownload(w http.ResponseWriter, r *http.Request) {
	p := s.openWorkspacePreview(w, r)
	if p == nil {
		return
	}
	defer p.file.Close()
	// RFC 5987 filename* keeps non-ASCII names intact; plain filename is the fallback.
	w.Header().Set("Content-Disposition", "attachment; filename=\""+sanitizeFilename(p.name)+"\"; filename*=UTF-8''"+url.PathEscape(p.name))
	http.ServeContent(w, r, p.name, p.info.ModTime(), p.content)
}

// POST /api/workspace/upload?path=<dir> — multipart form field "file" (one or more).
func (s *Server) wsUpload(w http.ResponseWriter, r *http.Request) {
	requested := r.URL.Query().Get("path")
	dir, ok := s.wsResolveConfined(requested)
	if !ok {
		writeErr(w, 400, "invalid path")
		return
	}
	dirRootRel, err := workspaceAttachmentRel(dir, requested)
	if err != nil {
		writeErr(w, 400, "invalid path")
		return
	}
	root, err := os.OpenRoot(dir.realRoot)
	if err != nil {
		writeErr(w, 500, safeFSErr(err))
		return
	}
	defer root.Close()
	target, err := localfiles.OpenDataDir(root, dirRootRel, 0)
	if err != nil {
		writeErr(w, 400, "destination directory does not exist")
		return
	}
	defer target.Close()
	r.Body = http.MaxBytesReader(w, r.Body, maxWorkspaceUpload)
	if err := r.ParseMultipartForm(32 << 20); err != nil {
		writeErr(w, 400, "failed to parse upload or size limit exceeded: "+err.Error())
		return
	}
	defer r.MultipartForm.RemoveAll()
	files := r.MultipartForm.File["file"]
	if len(files) == 0 {
		writeErr(w, 400, "missing upload file (form field file)")
		return
	}
	saved := 0
	for _, hdr := range files {
		name := filepath.Base(hdr.Filename)
		if name == "" || name == "." || name == ".." || strings.ContainsAny(name, `/\`) || workspacePathDenied(dir.realRoot, filepath.Join(dir.realPath, name)) {
			writeErr(w, 400, "invalid path")
			return
		}
		if wsBeforeWriteHook != nil {
			wsBeforeWriteHook()
		}
		if !sameOpenDirectory(root, dirRootRel, target) {
			writeErr(w, http.StatusConflict, "upload directory changed")
			return
		}
		if err := saveRootUpload(target, name, hdr); err != nil {
			switch {
			case errors.Is(err, os.ErrExist):
				writeErr(w, http.StatusConflict, "file already exists")
			case errors.Is(err, errPathEscape):
				writeErr(w, 400, "invalid path or file type")
			default:
				writeErr(w, 500, safeFSErr(err))
			}
			return
		}
		if !sameOpenDirectory(root, dirRootRel, target) {
			writeErr(w, http.StatusConflict, "upload directory changed")
			return
		}
		saved++
	}
	writeJSON(w, 200, map[string]any{"uploaded": saved})
}

// sanitizeFilename strips characters unsafe for a Content-Disposition filename token.
func sanitizeFilename(name string) string {
	name = strings.ReplaceAll(name, "\"", "")
	name = strings.ReplaceAll(name, "\\", "")
	name = strings.ReplaceAll(name, "\n", "")
	name = strings.ReplaceAll(name, "\r", "")
	return name
}
