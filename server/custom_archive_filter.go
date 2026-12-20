package server

import (
	"archive/tar"
	"fmt"
	"log"
	"os"
	"path"
	"strconv"
	"strings"
	"time"
)

const (
	envArchiveSkipLargeArtifacts   = "SAFEGUARD_ARCHIVE_SKIP_LARGE_ARTIFACTS"
	envArchiveMaxWorkspaceFileMB   = "SAFEGUARD_ARCHIVE_MAX_WORKSPACE_FILE_MB"
	defaultMaxWorkspaceFileMB      = 20
	archiveExcludedManifestName    = "_archive_excluded_files.txt"
	maxArchiveExcludedManifestRows = 2000
)

var archiveCompoundSkipSuffixes = []string{
	".tar.gz",
	".tar.bz2",
	".tar.xz",
	".tar.zst",
}

var archiveSkipExtensions = map[string]struct{}{
	// Packages and installers
	".apk": {}, ".xapk": {}, ".apkm": {}, ".apks": {}, ".aab": {},
	".ipa": {}, ".crx": {}, ".xpi": {}, ".asar": {},
	".exe": {}, ".msi": {}, ".dmg": {}, ".pkg": {}, ".deb": {}, ".rpm": {},
	".appimage": {}, ".iso": {}, ".img": {}, ".cab": {}, ".whl": {},
	".jar": {}, ".war": {}, ".ear": {}, ".dex": {}, ".odex": {}, ".vdex": {},
	// Archives and compressed blobs
	".zip": {}, ".7z": {}, ".rar": {}, ".tar": {},
	".tgz": {}, ".tbz2": {}, ".txz": {},
	".gz": {}, ".bz2": {}, ".xz": {}, ".zst": {}, ".lz4": {}, ".br": {},
	// Compiled, git-pack, and raw binary artifacts
	".pack": {}, ".idx": {}, ".so": {}, ".dylib": {}, ".dll": {}, ".wasm": {}, ".bin": {},
}

type customArchiveFilter struct {
	maxFileMB    int64
	maxFileBytes int64
}

type customArchiveSkipEntry struct {
	Kind   string
	Path   string
	Size   int64
	Reason string
}

type customArchiveSkipReport struct {
	TaskID              string
	SkippedFiles        int
	SkippedDirs         int
	SkippedBytes        int64
	Entries             []customArchiveSkipEntry
	Omitted             int
	hasExistingManifest bool
}

func archiveSkipLargeArtifactsEnabled() bool {
	switch strings.ToLower(strings.TrimSpace(os.Getenv(envArchiveSkipLargeArtifacts))) {
	case "1", "true", "yes", "on":
		return true
	default:
		return false
	}
}

func archiveMaxWorkspaceFileMB() int64 {
	raw := strings.TrimSpace(os.Getenv(envArchiveMaxWorkspaceFileMB))
	if raw == "" {
		return defaultMaxWorkspaceFileMB
	}
	v, err := strconv.ParseInt(raw, 10, 64)
	if err != nil || v < 0 {
		return defaultMaxWorkspaceFileMB
	}
	return v
}

func loadCustomArchiveFilter() *customArchiveFilter {
	if !archiveSkipLargeArtifactsEnabled() {
		return nil
	}
	mb := archiveMaxWorkspaceFileMB()
	return &customArchiveFilter{
		maxFileMB:    mb,
		maxFileBytes: mb * 1024 * 1024,
	}
}

func logCustomArchiveFilter() {
	if f := loadCustomArchiveFilter(); f != nil {
		log.Printf("[task-archive] workspace artifact filter enabled (max_workspace_file_mb=%d)", f.maxFileMB)
	}
}

func isTaskWorkspaceRelPath(rel string) (taskID string, ok bool) {
	norm := strings.TrimPrefix(strings.ReplaceAll(rel, "\\", "/"), "./")
	parts := strings.Split(norm, "/")
	if len(parts) < 4 || parts[0] != "files" || parts[1] != "tasks" || parts[2] == "" {
		return "", false
	}
	return parts[2], true
}

func workspaceRelativeSubpath(rel string) string {
	norm := strings.TrimPrefix(strings.ReplaceAll(rel, "\\", "/"), "./")
	parts := strings.SplitN(norm, "/", 4)
	if len(parts) < 4 {
		return norm
	}
	return parts[3]
}

func (f *customArchiveFilter) shouldSkipDir(rel string) (string, bool) {
	if f == nil {
		return "", false
	}
	if _, ok := isTaskWorkspaceRelPath(rel); !ok {
		return "", false
	}
	norm := strings.TrimPrefix(strings.ReplaceAll(rel, "\\", "/"), "./")
	if strings.EqualFold(path.Base(norm), "objects") {
		parent := strings.ToLower(path.Base(path.Dir(norm)))
		if parent == ".git" || strings.HasSuffix(parent, ".git") {
			return "cloned git object store", true
		}
	}
	return "", false
}

func (f *customArchiveFilter) shouldSkipFile(rel string, size int64) (string, bool) {
	if f == nil {
		return "", false
	}
	if _, ok := isTaskWorkspaceRelPath(rel); !ok {
		return "", false
	}
	norm := strings.TrimPrefix(strings.ReplaceAll(rel, "\\", "/"), "./")
	base := strings.ToLower(path.Base(norm))
	if base == archiveExcludedManifestName {
		return "", false
	}
	for _, suffix := range archiveCompoundSkipSuffixes {
		if strings.HasSuffix(base, suffix) {
			return "re-downloadable package/archive (" + suffix + ")", true
		}
	}
	if ext := path.Ext(base); ext != "" {
		if _, match := archiveSkipExtensions[ext]; match {
			return "re-downloadable package/binary (" + ext + ")", true
		}
	}
	if f.maxFileBytes > 0 && size > f.maxFileBytes {
		return fmt.Sprintf("exceeds %d MiB workspace file limit", f.maxFileMB), true
	}
	return "", false
}

func (r *customArchiveSkipReport) ensureTaskID(rel string) {
	if r.TaskID == "" {
		if taskID, ok := isTaskWorkspaceRelPath(rel); ok {
			r.TaskID = taskID
		}
	}
}

func (r *customArchiveSkipReport) recordDir(rel, reason string) {
	r.ensureTaskID(rel)
	r.SkippedDirs++
	r.appendEntry(customArchiveSkipEntry{
		Kind:   "dir",
		Path:   workspaceRelativeSubpath(rel),
		Reason: reason,
	})
}

func (r *customArchiveSkipReport) recordFile(rel string, size int64, reason string) {
	r.ensureTaskID(rel)
	r.SkippedFiles++
	r.SkippedBytes += size
	r.appendEntry(customArchiveSkipEntry{
		Kind:   "file",
		Path:   workspaceRelativeSubpath(rel),
		Size:   size,
		Reason: reason,
	})
}

func (r *customArchiveSkipReport) appendEntry(e customArchiveSkipEntry) {
	if len(r.Entries) >= maxArchiveExcludedManifestRows {
		r.Omitted++
		return
	}
	r.Entries = append(r.Entries, e)
}

func (r *customArchiveSkipReport) HasSkips() bool {
	return r != nil && (r.SkippedFiles > 0 || r.SkippedDirs > 0)
}

func (r *customArchiveSkipReport) WarningMessage() string {
	if !r.HasSkips() {
		return ""
	}
	mb := float64(r.SkippedBytes) / (1024 * 1024)
	return fmt.Sprintf(
		"workspace artifact filter excluded %d file(s) (%.2f MiB) and %d git-object dir(s); see %s inside the archive",
		r.SkippedFiles, mb, r.SkippedDirs, archiveExcludedManifestName,
	)
}

func (r *customArchiveSkipReport) manifestContent() []byte {
	var b strings.Builder
	fmt.Fprintf(&b, "# Excluded workspace artifacts during task archive\n")
	fmt.Fprintf(&b, "# Task ID: %s\n", r.TaskID)
	fmt.Fprintf(&b, "# Excluded files: %d (%.2f MiB), Excluded dirs: %d\n\n",
		r.SkippedFiles, float64(r.SkippedBytes)/(1024*1024), r.SkippedDirs)
	for _, e := range r.Entries {
		if e.Kind == "dir" {
			fmt.Fprintf(&b, "[dir]  %s/  (%s)\n", e.Path, e.Reason)
		} else {
			fmt.Fprintf(&b, "[file] %s  (%d bytes, %s)\n", e.Path, e.Size, e.Reason)
		}
	}
	if r.Omitted > 0 {
		fmt.Fprintf(&b, "\n... and %d more excluded entries omitted\n", r.Omitted)
	}
	return []byte(b.String())
}

func (r *customArchiveSkipReport) WriteManifestToTar(tw archiveEntryWriter) (int64, error) {
	if !r.HasSkips() || r.TaskID == "" || tw == nil {
		return 0, nil
	}
	name := path.Join("files", "tasks", r.TaskID, archiveExcludedManifestName)
	if r.hasExistingManifest {
		name = path.Join("files", "tasks", r.TaskID, "_archive_excluded_files_latest.txt")
	}
	body := r.manifestContent()
	hdr := &tar.Header{
		Name:     name,
		Mode:     archiveFileMode,
		Size:     int64(len(body)),
		Typeflag: tar.TypeReg,
		ModTime:  time.Now().UTC(),
	}
	if err := tw.WriteHeader(hdr); err != nil {
		return 0, err
	}
	if _, err := tw.Write(body); err != nil {
		return 0, err
	}
	return int64(len(body)), nil
}
