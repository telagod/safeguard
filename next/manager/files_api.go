package manager

import (
	"fmt"
	"archive/tar"
	"archive/zip"
	"compress/gzip"
	"context"
	"encoding/json"
	"errors"
	"io"
	"os"
	"path/filepath"
	"sort"
	"strings"
	"time"
)

// RunFileEntry describes one file inside a task workspace (and archived session bundles).
type RunFileEntry struct {
	Path      string `json:"path"`
	Name      string `json:"name"`
	Size      int64  `json:"size"`
	Mtime     string `json:"mtime"`
	Tier      string `json:"tier"` // L1 | L2 | L3
	Kind      string `json:"kind"`
	IsText    bool   `json:"is_text"`
	SourceURL string `json:"source_url,omitempty"`
	Cleaned   bool   `json:"cleaned,omitempty"`
}

func (m *Manager) runWorkDirHost(runID string) string {
	// Prefer host shared workspace path (same absolute mount inside panel & runner).
	entries, err := os.ReadDir(filepath.Join(m.cfg.WorkspaceRoot, runID))
	if err == nil {
		for _, e := range entries {
			if e.IsDir() && strings.HasPrefix(e.Name(), "i") {
				w := filepath.Join(m.cfg.WorkspaceRoot, runID, e.Name(), "work")
				if st, serr := os.Stat(w); serr == nil && st.IsDir() {
					return w
				}
			}
		}
	}
	return ""
}

func (m *Manager) runArtifactsDirHost(runID string) string {
	var best string
	for _, base := range []string{m.cfg.DataDir, filepath.Join(m.cfg.DataDir, "artifacts")} {
		d := filepath.Join(base, "runs", runID)
		if st, err := os.Stat(d); err == nil && st.IsDir() {
			if best == "" || mtimeDir(d).After(mtimeDir(best)) {
				best = d
			}
		}
	}
	return best
}

func mtimeDir(p string) time.Time {
	st, err := os.Stat(p)
	if err != nil {
		return time.Time{}
	}
	return st.ModTime()
}

func isTextishFile(rel string, size int64) bool {
	if size > 4<<20 {
		return false
	}
	low := strings.ToLower(filepath.Base(rel))
	ext := strings.ToLower(filepath.Ext(low))
	switch ext {
	case ".py", ".sh", ".bash", ".rb", ".go", ".js", ".ts", ".json", ".jsonl", ".txt", ".md", ".yaml", ".yml", ".xml", ".html", ".csv", ".sql", ".log", ".conf", ".cfg", ".ini", ".env", "":
		return true
	}
	return strings.HasPrefix(strings.ToLower(rel), ".secrets/")
}

// ListRunFiles lists L1/L2/L3 files in the task workspace plus host-archived session bundles.
func (m *Manager) ListRunFiles(ctx context.Context, runID string) ([]RunFileEntry, int64, int64) {
	out := []RunFileEntry{}
	var workBytes, archiveBytes int64
	work := m.runWorkDirHost(runID)
	if work != "" {
		_ = filepath.Walk(work, func(p string, info os.FileInfo, err error) error {
			if err != nil || info == nil {
				return nil
			}
			rel, rerr := filepath.Rel(work, p)
			if rerr != nil {
				return nil
			}
			// Skip noisy internal bridge/session kernel state dirs from cluttering top-level view
			if info.IsDir() {
				if info.Name() == ".git" || strings.HasPrefix(info.Name(), ".kernel-bash-") || strings.HasPrefix(info.Name(), ".intel") || strings.HasPrefix(info.Name(), ".platform-bridge") || strings.HasPrefix(info.Name(), ".cve-bridge") {
					return filepath.SkipDir
				}
				return nil
			}
			if strings.HasPrefix(filepath.Base(p), ".") && info.Name() != "NOTES.md" && !strings.HasPrefix(rel, ".secrets") {
				return nil
			}
			if strings.HasSuffix(p, ".cleaned.json") {
				return nil // displayed via the marker entry below
			}
			cleanedPath := p + ".cleaned.json"
			var srcURL string
			var cleaned bool
			if mb, cerr := os.ReadFile(cleanedPath); cerr == nil {
				var cm map[string]any
				if json.Unmarshal(mb, &cm) == nil {
					srcURL, _ = cm["source_url"].(string)
					cleaned = true
				}
			}
			workBytes += info.Size()
			tier, kind := classifyRunFile(rel)
			out = append(out, RunFileEntry{
				Path: filepath.ToSlash(rel), Name: info.Name(), Size: info.Size(),
				Mtime: info.ModTime().UTC().Format(time.RFC3339), Tier: tier, Kind: kind,
				IsText: isTextishFile(rel, info.Size()) && !cleaned, SourceURL: srcURL, Cleaned: cleaned,
			})
			return nil
		})
	}
	// Also list any .cleaned.json where original file was removed
	if work != "" {
		_ = filepath.Walk(work, func(p string, info os.FileInfo, err error) error {
			if err != nil || info == nil || info.IsDir() || !strings.HasSuffix(p, ".cleaned.json") {
				return nil
			}
			origRel, _ := filepath.Rel(work, strings.TrimSuffix(p, ".cleaned.json"))
			relSlash := filepath.ToSlash(origRel)
			already := false
			for _, e := range out {
				if e.Path == relSlash {
					already = true
					break
				}
			}
			if !already {
				var cm map[string]any
				_ = json.Unmarshal(mustReadSmall(p), &cm)
				srcURL, _ := cm["source_url"].(string)
				sz := info.Size()
				if v, ok := cm["original_bytes"].(float64); ok {
					sz = int64(v)
				}
				tier, kind := classifyRunFile(relSlash)
				out = append(out, RunFileEntry{
					Path: relSlash, Name: filepath.Base(relSlash), Size: sz, Mtime: info.ModTime().UTC().Format(time.RFC3339),
					Tier: tier, Kind: kind, IsText: false, SourceURL: srcURL, Cleaned: true,
				})
			}
			return nil
		})
	}

	// Host artifact dirs: ledger.json, report.md, open_leads.md, sessions/sessions.tar.gz (archive)
	artDir := m.runArtifactsDirHost(runID)
	if artDir != "" {
		for _, fn := range []string{"report.md", "open_leads.md", "ledger.json"} {
			p := filepath.Join(artDir, fn)
			if st, err := os.Stat(p); err == nil && !st.IsDir() {
				out = append(out, RunFileEntry{Path: "host/" + fn, Name: fn, Size: st.Size(), Mtime: st.ModTime().UTC().Format(time.RFC3339), Tier: "L1", Kind: "report", IsText: true})
			}
		}
		sessTar := filepath.Join(artDir, "sessions", "sessions.tar.gz")
		if st, err := os.Stat(sessTar); err == nil {
			archiveBytes += st.Size()
			// Expose compressed sessions as virtual browsable entries so user can click and read them.
			if entries, err := listTarGzMembers(sessTar); err == nil {
				for _, mbr := range entries {
					p := "archive:" + mbr.Name
					out = append(out, RunFileEntry{
						Path: p, Name: mbr.Name, Size: mbr.Size, Mtime: mbr.ModTime.UTC().Format(time.RFC3339),
						Tier: "L1", Kind: "session_archive_member", IsText: true,
					})
				}
			}
		}
	}
	sort.Slice(out, func(i, j int) bool {
		if out[i].Tier != out[j].Tier {
			return out[i].Tier < out[j].Tier
		}
		return out[i].Path < out[j].Path
	})
	return out, workBytes, archiveBytes
}

func mustReadSmall(p string) []byte {
	b, _ := os.ReadFile(p)
	return b
}

// ReadRunFileContent reads a relative workspace file or a member inside sessions.tar.gz.
// NEVER allows path traversal outside the run's workspace/artifact directory.
func (m *Manager) ReadRunFileContent(runID, rel string) (string, bool, int64, error) {
	rel = strings.TrimSpace(rel)
	if strings.HasPrefix(rel, "archive:") {
		artDir := m.runArtifactsDirHost(runID)
		if artDir == "" {
			return "", false, 0, errors.New("run archive directory not found")
		}
		sessTar := filepath.Join(artDir, "sessions", "sessions.tar.gz")
		member := strings.TrimPrefix(rel, "archive:")
		if strings.Contains(member, "..") || strings.HasPrefix(member, "/") {
			return "", false, 0, errors.New("invalid member path")
		}
		txt, sz, err := readTarGzMember(sessTar, member, 2<<20)
		return txt, int64(len(txt)) < sz, sz, err
	}
	var base string
	if strings.HasPrefix(rel, "host/") {
		base = m.runArtifactsDirHost(runID)
		rel = strings.TrimPrefix(rel, "host/")
	} else {
		base = m.runWorkDirHost(runID)
	}
	if base == "" {
		return "", false, 0, errors.New("run workspace not found (may have been cleaned)")
	}
	clean := filepath.Clean("/" + rel) // forces leading / and resolves .. safely
	abs := filepath.Join(base, strings.TrimPrefix(clean, "/"))
	absBase, _ := filepath.Abs(base)
	absTarget, _ := filepath.Abs(abs)
	if absTarget != absBase && !strings.HasPrefix(absTarget, absBase+string(os.PathSeparator)) {
		return "", false, 0, errors.New("forbidden path")
	}
	// Block reading raw .git internals or bridge config secrets for cleanliness? .git text files allowed only if small; disallow binary zip/gz raw
	if strings.HasSuffix(strings.ToLower(absTarget), ".tar.gz") || strings.HasSuffix(strings.ToLower(absTarget), ".zip") {
		return "", false, 0, errors.New("archive file: please download instead of previewing raw")
	}
	f, err := os.Open(absTarget)
	if err != nil {
		return "", false, 0, err
	}
	defer f.Close()
	st, _ := f.Stat()
	if st == nil || st.IsDir() {
		return "", false, 0, errors.New("not a regular file")
	}
	const limit = 4 << 20
	buf := make([]byte, minInt64(st.Size(), limit))
	n, rerr := f.Read(buf)
	if rerr != nil && rerr != io.EOF {
		return "", false, 0, rerr
	}
	// Check NUL bytes (binary safety)
	for _, c := range buf[:n] {
		if c == 0 {
			return "", false, st.Size(), errors.New("binary file: please download instead of previewing")
		}
	}
	return string(buf[:n]), st.Size() > limit, st.Size(), nil
}

func minInt64(a, b int64) int64 {
	if a < b {
		return a
	}
	return b
}

type tarMemberInfo struct {
	Name    string
	Size    int64
	ModTime time.Time
}

func listTarGzMembers(tarPath string) ([]tarMemberInfo, error) {
	f, err := os.Open(tarPath)
	if err != nil {
		return nil, err
	}
	defer f.Close()
	gz, err := gzip.NewReader(f)
	if err != nil {
		return nil, err
	}
	defer gz.Close()
	tr := tar.NewReader(gz)
	var out []tarMemberInfo
	for {
		hdr, err := tr.Next()
		if err == io.EOF {
			break
		}
		if err != nil {
			return nil, err
		}
		if !hdr.FileInfo().IsDir() {
			out = append(out, tarMemberInfo{Name: hdr.Name, Size: hdr.Size, ModTime: hdr.ModTime})
		}
	}
	return out, nil
}

func readTarGzMember(tarPath, name string, maxBytes int64) (string, int64, error) {
	f, err := os.Open(tarPath)
	if err != nil {
		return "", 0, err
	}
	defer f.Close()
	gz, err := gzip.NewReader(f)
	if err != nil {
		return "", 0, err
	}
	defer gz.Close()
	tr := tar.NewReader(gz)
	for {
		hdr, err := tr.Next()
		if err == io.EOF {
			break
		}
		if err != nil {
			return "", 0, err
		}
		if hdr.Name == name {
			b, err := io.ReadAll(io.LimitReader(tr, maxBytes))
			return string(b), hdr.Size, err
		}
	}
	return "", 0, errors.New("member not found in archive")
}

// WriteRunExportZip writes a zip containing reports, NOTES.md, ledger.json, PoC scripts, .secrets and
// session transcripts from both live work dir and compressed session archives, plus DB-archived loot PoC plaintext.
func (m *Manager) WriteRunExportZip(ctx context.Context, runID string, w io.Writer) error {
	zw := zip.NewWriter(w)
	add := func(name string, data []byte) {
		hdr := &zip.FileHeader{Name: filepath.ToSlash(name), Method: zip.Deflate}
		hdr.Modified = time.Now()
		fw, err := zw.CreateHeader(hdr)
		if err == nil {
			_, _ = fw.Write(data)
		}
	}
	work := m.runWorkDirHost(runID)
	if work != "" {
		_ = filepath.Walk(work, func(p string, info os.FileInfo, err error) error {
			if err != nil || info == nil || info.IsDir() || info.Size() > 2<<20 {
				return nil
			}
			rel, rerr := filepath.Rel(work, p)
			if rerr != nil {
				return nil
			}
			tier, kind := classifyRunFile(rel)
			// Include L1 and L2 scripts/text/secrets in the export bundle (skip L3 big downloads)
			if tier == "L1" || (tier == "L2" && kind != "internal") {
				if b, rerr := os.ReadFile(p); rerr == nil {
					add("work/"+rel, b)
				}
			}
			return nil
		})
	}
	artDir := m.runArtifactsDirHost(runID)
	if artDir != "" {
		for _, fn := range []string{"report.md", "open_leads.md", "ledger.json"} {
			if b, err := os.ReadFile(filepath.Join(artDir, fn)); err == nil {
				add("host/"+fn, b)
			}
		}
		sessTar := filepath.Join(artDir, "sessions", "sessions.tar.gz")
		if _, err := os.Stat(sessTar); err == nil {
			if entries, lerr := listTarGzMembers(sessTar); lerr == nil {
				for _, mbr := range entries {
					txt, _, rerr := readTarGzMember(sessTar, mbr.Name, 16<<20)
					if rerr == nil {
						add("sessions/"+mbr.Name, []byte(txt))
					}
				}
			}
		}
	}
	// Add PoC plaintext archived in DB (L0) for this run.
	if loot, err := m.store.ListLoot(ctx, runID); err == nil {
		idx := 0
		for _, l := range loot {
			if l.PoCContent != "" {
				idx++
				safeClass := strings.Map(func(r rune) rune {
					if r >= 'a' && r <= 'z' || r >= '0' && r <= '9' || r == '-' || r == '_' {
						return r
					}
					return '-'
				}, strings.ToLower(l.VulnClass))
				add(fmt.Sprintf("db_archived_pocs/poc_%02d_%s.py", idx, safeClass), []byte(l.PoCContent))
				if l.BaselineContent != "" {
					add(fmt.Sprintf("db_archived_pocs/baseline_%02d_%s.py", idx, safeClass), []byte(l.BaselineContent))
				}
			}
		}
	}
	return zw.Close()
}


// ReadRunFileRawBytes reads binary/raw file bytes from the run workspace for download (up to 512MB).
func (m *Manager) ReadRunFileRawBytes(runID, rel string) ([]byte, int64, error) {
	base := m.runWorkDirHost(runID)
	if base == "" {
		return nil, 0, errors.New("run workspace not found")
	}
	clean := filepath.Clean("/" + rel)
	abs := filepath.Join(base, strings.TrimPrefix(clean, "/"))
	absBase, _ := filepath.Abs(base)
	absTarget, _ := filepath.Abs(abs)
	if absTarget != absBase && !strings.HasPrefix(absTarget, absBase+string(os.PathSeparator)) {
		return nil, 0, errors.New("forbidden path")
	}
	b, err := os.ReadFile(absTarget)
	if err != nil {
		return nil, 0, err
	}
	return b, int64(len(b)), nil
}
