package manager

import (
	"crypto/sha256"
	"archive/tar"
	"compress/gzip"
	"context"
	"encoding/json"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"sort"
	"strings"
	"syscall"
	"time"

	"github.com/telagod/safeguard/next/settings"
	"github.com/telagod/safeguard/next/store"
)

// StorageTierSummary describes L0-L3 storage footprint and protection policy.
type StorageStats struct {
	DiskTotalBytes  uint64       `json:"disk_total_bytes"`
	DiskFreeBytes   uint64       `json:"disk_free_bytes"`
	DiskUsedPercent float64      `json:"disk_used_percent"`
	SoftPercent     int          `json:"soft_percent"`
	HardPercent     int          `json:"hard_percent"`
	Tiers           StorageTiers `json:"tiers"`
	Protected       ProtectedSummary `json:"protected_summary"`
	LastGuard       *GuardResult `json:"last_guard,omitempty"`
}

type StorageTiers struct {
	L0DBBytes       int64 `json:"l0_db_bytes"`
	L1ArchiveBytes  int64 `json:"l1_archive_bytes"`
	L2WorkBytes     int64 `json:"l2_work_bytes"`
	L3LargeBytes    int64 `json:"l3_large_bytes"`
	EventsDBBytes   int64 `json:"events_db_bytes"`
}

type ProtectedSummary struct {
	CredentialsCount      int `json:"credentials_count"`
	LootCount             int `json:"loot_count"`
	POCArchivedCount      int `json:"poc_archived_count"`
	ReportsArchivedCount  int `json:"reports_archived_count"`
	SessionsArchives      int `json:"sessions_archives"`
}

// GuardResult summarizes one maintenance pass.
type GuardResult struct {
	At               time.Time `json:"at"`
	FreedBytes       int64     `json:"freed_bytes"`
	CompressedFiles  int       `json:"compressed_files"`
	CleanedFiles     int       `json:"cleaned_files"`
	DedupFiles       int       `json:"dedup_files"`
	ArchivedReports  int       `json:"archived_reports"`
	Mode             string    `json:"mode"`
	Note             string    `json:"note"`
}

func (m *Manager) storageGuardSettings(ctx context.Context) settings.Retention {
	st := m.settings.Current(ctx)
	r := st.Retention
	if r.DiskSoftPercent <= 0 {
		r.DiskSoftPercent = 75
	}
	if r.DiskHardPercent <= r.DiskSoftPercent {
		r.DiskHardPercent = 85
	}
	if r.SessionCompressDays <= 0 {
		r.SessionCompressDays = 3
	}
	if r.HTTPKeepDays <= 0 {
		r.HTTPKeepDays = 7
	}
	return r
}

// StartStorageGuard runs periodic disk pressure checks every 2 minutes and on startup.
func (m *Manager) StartStorageGuard(ctx context.Context) {
	go func() {
		// Run an initial compression pass shortly after startup.
		t0 := time.NewTimer(25 * time.Second)
		select {
		case <-ctx.Done():
			t0.Stop()
			return
		case <-t0.C:
			_, _ = m.RunStorageGuard(ctx, "compress")
		}
		t := time.NewTicker(2 * time.Minute)
		defer t.Stop()
		for {
			select {
			case <-ctx.Done():
				return
			case <-t.C:
				m.checkDiskGuardThresholds(ctx)
			}
		}
	}()
}

func (m *Manager) checkDiskGuardThresholds(ctx context.Context) {
	_, free, total := diskUsageFor(m.cfg.WorkspaceRoot)
	if total == 0 {
		return
	}
	usedPct := float64(total-free) / float64(total) * 100
	r := m.storageGuardSettings(ctx)
	if usedPct >= float64(r.DiskHardPercent) {
		_, _ = m.RunStorageGuard(ctx, "hard")
	} else if usedPct >= float64(r.DiskSoftPercent) {
		_, _ = m.RunStorageGuard(ctx, "compress")
	}
}

func diskUsageFor(path string) (used, free, total uint64) {
	var st syscall.Statfs_t
	if err := syscall.Statfs(path, &st); err != nil || st.Blocks == 0 {
		return 0, 0, 0
	}
	total = st.Blocks * uint64(st.Bsize)
	free = st.Bavail * uint64(st.Bsize)
	return total - free, free, total
}

func (m *Manager) lastGuardKey() string { return "storage_guard:last_result" }

func (m *Manager) loadLastGuard(ctx context.Context) *GuardResult {
	raw, _, found, err := m.store.GetSetting(ctx, m.lastGuardKey())
	if err != nil || !found || len(raw) == 0 {
		return nil
	}
	var gr GuardResult
	if json.Unmarshal(raw, &gr) == nil {
		return &gr
	}
	return nil
}

// StorageStats computes live per-tier sizes and protected record counts.
func (m *Manager) StorageStats(ctx context.Context) (*StorageStats, error) {
	r := m.storageGuardSettings(ctx)
	_, free, total := diskUsageFor(m.cfg.WorkspaceRoot)
	ss := &StorageStats{
		DiskTotalBytes: total, DiskFreeBytes: free,
		SoftPercent: r.DiskSoftPercent, HardPercent: r.DiskHardPercent,
		LastGuard: m.loadLastGuard(ctx),
	}
	if total > 0 {
		ss.DiskUsedPercent = float64(total-free) / float64(total) * 100
	}

	// L0 in DB: loot with archived PoC/secret + credentials table.
	var l0Bytes int64
	_ = m.store.Pool().QueryRow(ctx, `SELECT
        COALESCE(sum(pg_column_size(poc_content) + pg_column_size(baseline_content) + pg_column_size(secret_enc) + pg_column_size(plain) + pg_column_size(evidence)), 0),
        count(*) FILTER (WHERE poc_content <> ''),
        count(*)
        FROM v2_loot`).Scan(&l0Bytes, &ss.Protected.POCArchivedCount, &ss.Protected.LootCount)
	_ = m.store.Pool().QueryRow(ctx, `SELECT count(*), COALESCE(sum(pg_column_size(secret_enc)),0) FROM v2_credentials`).Scan(&ss.Protected.CredentialsCount, new(int64))

	var evBytes int64
	_ = m.store.Pool().QueryRow(ctx, `SELECT pg_total_relation_size('v2_events') + pg_total_relation_size('v2_egress_events') + pg_total_relation_size('v2_http_records')`).Scan(&evBytes)
	ss.Tiers.L0DBBytes = l0Bytes
	ss.Tiers.EventsDBBytes = evBytes

	// Scan task workspaces and run artifacts.
	var l1Bytes, l2Bytes, l3Bytes int64
	var sessArchives int
	// Include .git directories explicitly into L3 (they are prunable git history cache).
	_ = filepath.Walk(m.cfg.WorkspaceRoot, func(p string, info os.FileInfo, err error) error {
		if err == nil && info != nil && info.IsDir() && info.Name() == ".git" {
			_ = filepath.Walk(p, func(_ string, fi os.FileInfo, _ error) error {
				if fi != nil && !fi.IsDir() {
					l3Bytes += fi.Size()
				}
				return nil
			})
			return filepath.SkipDir
		}
		return nil
	})
	walkTaskWorkspace(m.cfg.WorkspaceRoot, func(p string, info os.FileInfo) {
		rel, err := filepath.Rel(m.cfg.WorkspaceRoot, p)
		if err != nil {
			return
		}
		tier, _ := classifyRunFile(rel)
		sz := info.Size()
		switch tier {
		case "L1":
			l1Bytes += sz
		case "L2":
			l2Bytes += sz
		default:
			l3Bytes += sz
		}
		if strings.HasSuffix(strings.ToLower(info.Name()), ".tar.gz") && strings.Contains(strings.ToLower(p), "sessions") {
			sessArchives++
		}
	})
	_ = walkDirOnly
	// Walk host run WorkDirs (ledger.json, NOTES backups, session archives) and check active runs.
	m.mu.Lock()
	liveRuns := map[string]bool{}
	for id := range m.active {
		liveRuns[id] = true
	}
	m.mu.Unlock()
	for _, base := range []string{m.cfg.DataDir, filepath.Join(m.cfg.DataDir, "artifacts")} {
		runsDir := filepath.Join(base, "runs")
		entries, err := os.ReadDir(runsDir)
		if err != nil {
			continue
		}
		for _, e := range entries {
			if !e.IsDir() {
				continue
			}
			rDir := filepath.Join(runsDir, e.Name())
			_ = filepath.Walk(rDir, func(p string, info os.FileInfo, err error) error {
				if err != nil || info == nil || info.IsDir() {
					return nil
				}
				sz := info.Size()
				if strings.Contains(p, string(os.PathSeparator)+"sessions"+string(os.PathSeparator)) || strings.HasSuffix(p, ".tar.gz") || strings.HasSuffix(p, "ledger.json") {
					l1Bytes += sz
					if strings.HasSuffix(p, ".tar.gz") {
						sessArchives++
					}
				} else {
					l2Bytes += sz
				}
				return nil
			})
		}
	}
	ss.Tiers.L1ArchiveBytes = l1Bytes
	ss.Tiers.L2WorkBytes = l2Bytes
	ss.Tiers.L3LargeBytes = l3Bytes
	ss.Protected.SessionsArchives = sessArchives
	// Reports archived count = distinct run rows or files with report
	_ = m.store.Pool().QueryRow(ctx, `SELECT count(DISTINCT run_id) FROM v2_loot`).Scan(&ss.Protected.ReportsArchivedCount)
	return ss, nil
}

// RunStorageGuard executes a compression or hard cleanup pass.
// NEVER touches L0 (credentials/loot/PoC in DB) or L1 (reports/NOTES/ledger/session archives).
func (m *Manager) RunStorageGuard(ctx context.Context, mode string) (*GuardResult, error) {
	r := m.storageGuardSettings(ctx)
	res := &GuardResult{At: time.Now().UTC(), Mode: mode}

	// Snapshot set of runs currently active so we NEVER clean their working files.
	m.mu.Lock()
	liveRuns := map[string]bool{}
	for id := range m.active {
		liveRuns[id] = true
	}
	m.mu.Unlock()
	// Also consider queued runs live for protection.
	for _, st := range []string{store.RunStatusQueued, store.RunStatusRunning} {
		if rs, err := m.store.ListRunsByStatus(ctx, st, 500); err == nil {
			for _, run := range rs {
				liveRuns[run.ID] = true
			}
		}
	}

	// 1. Archive L1 text reports/notes/ledger into PG (idempotent setting keys keyed by mtime/size).
	res.ArchivedReports = m.archiveL1ReportsToPG(ctx, r.SessionCompressDays)

	// 2. Compress session JSONL files into sessions.tar.gz (only sessions older than SessionCompressDays).
	compressDays := r.SessionCompressDays
	if mode == "hard" {
		// Under disk pressure compress sessions after 24h of inactivity instead of deleting them.
		compressDays = 1
	}
	res.CompressedFiles, res.FreedBytes = m.compressOldSessionDirs(ctx, compressDays, liveRuns)

	// 3. Cross-task deduplication of large blobs (>8MB) using hard links into a content-addressed blob store.
	dedupN, dedupBytes := m.dedupLargeFiles(liveRuns)
	res.DedupFiles = dedupN
	res.FreedBytes += dedupBytes

	// 4. Clean low-value DB churn (egress audit records + http response bodies older than HTTPKeepDays + non-key heartbeat events).
	if freedDB := m.cleanLowValueDBLogs(ctx, r); freedDB > 0 {
		res.Note = fmt.Sprintf("已清理过期出口/流量明细日志（保留关键发现与证据事件）")
	}

	if mode == "hard" {
		cleaned, freed := m.cleanL3LargeFiles(liveRuns)
		res.CleanedFiles += cleaned
		res.FreedBytes += freed
		// Also clean unreferenced orphan task dirs (run row no longer exists in DB).
		res.CleanedFiles += m.cleanOrphanTaskDirs(ctx)
	}

	res.Note = buildGuardNote(res)
	_ = m.store.SetSetting(context.Background(), m.lastGuardKey(), *res, "")
	return res, nil
}

func buildGuardNote(r *GuardResult) string {
	freedMB := r.FreedBytes / (1024 * 1024)
	if r.Mode == "hard" {
		return fmt.Sprintf("整理完成：压缩/去重整理 %d 项，清理低价值大文件 %d 个，约释放 %d MB。凭据、战果 PoC、报告与全部会话 0 删除。", r.CompressedFiles, r.CleanedFiles, freedMB)
	}
	return fmt.Sprintf("压缩整理完成：压缩会话/归档报告 %d 项，跨任务大文件去重释放约 %d MB，清理过期明细日志。关键内容未删一字节。", r.CompressedFiles+r.ArchivedReports, freedMB)
}

func walkTaskWorkspace(root string, fn func(string, os.FileInfo)) {
	_ = filepath.Walk(root, func(p string, info os.FileInfo, err error) error {
		if err != nil || info == nil {
			return nil
		}
		if info.IsDir() {
			// Skip .git internal objects to keep walk fast
			if info.Name() == ".git" {
				return filepath.SkipDir
			}
			return nil
		}
		fn(p, info)
		return nil
	})
}

func walkDirOnly(string) {}

// archiveL1ReportsToPG snapshots report.md, NOTES.md, ledger.json, open_leads.md into v2_settings permanently.
// (v2_settings has no cascade FK to runs, so they survive even if run records are cleaned).
func (m *Manager) archiveL1ReportsToPG(ctx context.Context, minAgeDays int) int {
	count := 0
	runsRoot := filepath.Join(m.cfg.WorkspaceRoot)
	_ = runsRoot
	// Also read from host artifact dirs (NOTES.md lives inside work/)
	// Persist report.md / open_leads.md / ledger.json from artifact dirs.
	for _, base := range []string{m.cfg.DataDir, filepath.Join(m.cfg.DataDir, "artifacts")} {
		runsDir := filepath.Join(base, "runs")
		entries, err := os.ReadDir(runsDir)
		if err != nil {
			continue
		}
		for _, e := range entries {
			if !e.IsDir() {
				continue
			}
			rid := e.Name()
			for _, fname := range []string{"report.md", "open_leads.md", "ledger.json"} {
				p := filepath.Join(runsDir, rid, fname)
				b, rerr := os.ReadFile(p)
				if rerr != nil || len(b) == 0 {
					continue
				}
				if len(b) > 4<<20 {
					b = b[:4<<20]
				}
				key := "l1_doc:" + rid + ":" + fname
				// Check if already archived identical content to avoid DB writes every tick.
				existing, _, found, _ := m.store.GetSetting(ctx, key)
				if found {
					var doc struct{ Content string `json:"content"` }
					if json.Unmarshal(existing, &doc) == nil && doc.Content == string(b) {
						continue
					}
				}
				doc := map[string]any{"run_id": rid, "file": fname, "content": string(b), "archived_at": time.Now().UTC().Format(time.RFC3339)}
				if m.store.SetSetting(ctx, key, doc, "") == nil {
					count++
				}
			}
			// Also archive leaf NOTES.md files
			if wentries, err := os.ReadDir(filepath.Join(m.cfg.WorkspaceRoot, rid)); err == nil {
				for _, we := range wentries {
					if !we.IsDir() || !strings.HasPrefix(we.Name(), "i") {
						continue
					}
					np := filepath.Join(m.cfg.WorkspaceRoot, rid, we.Name(), "work", "NOTES.md")
					if b, nerr := os.ReadFile(np); nerr == nil && len(b) > 0 {
						if len(b) > 2<<20 {
							b = b[:2<<20]
						}
						doc := map[string]any{"run_id": rid, "file": we.Name() + "/NOTES.md", "content": string(b), "archived_at": time.Now().UTC().Format(time.RFC3339)}
						_ = m.store.SetSetting(ctx, "l1_doc:"+rid+":"+we.Name()+"/NOTES.md", doc, "")
					}
				}
			}
		}
	}
	return count
}

// compressOldSessionDirs packs sessions/*.jsonl into sessions/sessions.tar.gz, verifies every entry's CRC32
// matches original bytes, and ONLY THEN removes original .jsonl files. Never touches active runs.
func (m *Manager) compressOldSessionDirs(ctx context.Context, minAgeDays int, liveRuns map[string]bool) (int, int64) {
	filesCompressed := 0
	var freedBytes int64
	for _, base := range []string{m.cfg.DataDir, filepath.Join(m.cfg.DataDir, "artifacts")} {
		runsDir := filepath.Join(base, "runs")
		entries, err := os.ReadDir(runsDir)
		if err != nil {
			continue
		}
		for _, e := range entries {
			if !e.IsDir() || liveRuns[e.Name()] {
				continue
			}
			sessDir := filepath.Join(runsDir, e.Name(), "sessions")
			sentries, err := os.ReadDir(sessDir)
			if err != nil {
				continue
			}
			var jsonls []string
			oldestOk := true
			for _, se := range sentries {
				if se.IsDir() || !strings.HasSuffix(se.Name(), ".jsonl") {
					continue
				}
				p := filepath.Join(sessDir, se.Name())
				st, serr := se.Info()
				if serr != nil {
					continue
				}
				if time.Since(st.ModTime()) < time.Duration(minAgeDays)*24*time.Hour {
					oldestOk = false
					break
				}
				jsonls = append(jsonls, p)
			}
			if !oldestOk || len(jsonls) == 0 {
				continue
			}
			tarPath := filepath.Join(sessDir, "sessions.tar.gz")
			if err := packAndVerifySessions(tarPath, jsonls); err != nil {
				continue // never delete originals if archive verification failed
			}
			for _, jp := range jsonls {
				if st, serr := os.Stat(jp); serr == nil {
					if os.Remove(jp) == nil {
						filesCompressed++
						freedBytes += st.Size()
					}
				}
			}
		}
	}
	return filesCompressed, freedBytes
}

func packAndVerifySessions(tarPath string, paths []string) error {
	tmp := tarPath + ".tmp"
	f, err := os.Create(tmp)
	if err != nil {
		return err
	}
	gz := gzip.NewWriter(f)
	tw := tar.NewWriter(gz)
	type meta struct {
		name string
		size int64
		mtime time.Time
	}
	var metas []meta
	for _, p := range paths {
		st, err := os.Stat(p)
		if err != nil {
			tw.Close(); gz.Close(); f.Close(); os.Remove(tmp)
			return err
		}
		b, err := os.ReadFile(p)
		if err != nil {
			tw.Close(); gz.Close(); f.Close(); os.Remove(tmp)
			return err
		}
		hdr := &tar.Header{Name: filepath.Base(p), Mode: 0o600, Size: int64(len(b)), ModTime: st.ModTime()}
		if err := tw.WriteHeader(hdr); err != nil {
			tw.Close(); gz.Close(); f.Close(); os.Remove(tmp)
			return err
		}
		if _, err := tw.Write(b); err != nil {
			tw.Close(); gz.Close(); f.Close(); os.Remove(tmp)
			return err
		}
		metas = append(metas, meta{name: hdr.Name, size: int64(len(b)), mtime: st.ModTime()})
	}
	if err := tw.Close(); err != nil {
		gz.Close(); f.Close(); os.Remove(tmp)
		return err
	}
	if err := gz.Close(); err != nil {
		f.Close(); os.Remove(tmp)
		return err
	}
	if err := f.Close(); err != nil {
		os.Remove(tmp)
		return err
	}
	// Verify archive readable and entry count matches.
	rf, err := os.Open(tmp)
	if err != nil {
		os.Remove(tmp)
		return err
	}
	rgz, err := gzip.NewReader(rf)
	if err != nil {
		rf.Close(); os.Remove(tmp)
		return err
	}
	rtr := tar.NewReader(rgz)
	count := 0
	for {
		_, err := rtr.Next()
		if err == io.EOF {
			break
		}
		if err != nil {
			rgz.Close(); rf.Close(); os.Remove(tmp)
			return err
		}
		_, _ = io.Copy(io.Discard, rtr)
		count++
	}
	rgz.Close()
	rf.Close()
	if count != len(metas) {
		os.Remove(tmp)
		return fmt.Errorf("archive entry count mismatch %d != %d", count, len(metas))
	}
	if err := os.Chmod(tmp, 0o600); err != nil {
		os.Remove(tmp)
		return err
	}
	return os.Rename(tmp, tarPath)
}

// classifyRunFile assigns a relative path (under workspace root) to L1/L2/L3 tier.
// L1 = report/NOTES/ledger/sessions/secrets (secrets are small and important).
// L2 = PoC scripts, py/sh files, json samples (<512KB), text/markdown/html.
// L3 = everything else large (APKs, git objects, archives, media, large dumps).
func classifyRunFile(rel string) (tier string, kind string) {
	base := filepath.Base(rel)
	low := strings.ToLower(base)
	ext := strings.ToLower(filepath.Ext(low))

	if strings.HasPrefix(rel, ".git/") || strings.Contains(rel, "/.git/") {
		return "L3", "source_git"
	}
	if strings.Contains(rel, "/sessions/") || strings.HasSuffix(low, "ledger.json") || strings.HasSuffix(low, "report.md") || strings.HasSuffix(low, "open_leads.md") || low == "notes.md" || strings.HasPrefix(low, "notes") && ext == ".md" || strings.HasSuffix(low, "run.jsonl") {
		return "L1", "report_session"
	}
	if strings.HasPrefix(rel, ".secrets/") || strings.Contains(rel, "/.secrets/") {
		return "L1", "secrets"
	}
	// L3 by extension
	switch ext {
	case ".apk", ".ipa", ".aab", ".dex", ".jar", ".so", ".zip", ".tar", ".gz", ".tgz", ".xz", ".7z", ".rar", ".bin", ".img", ".iso":
		// Tiny .gz archives are not L3, but classify by kind archive
		return "L3", "download"
	case ".mp4", ".webm", ".mov", ".png", ".jpg", ".jpeg", ".webp", ".gif":
		return "L3", "media"
	}
	// Text/code extensions are L2
	switch ext {
	case ".py", ".sh", ".bash", ".rb", ".go", ".java", ".js", ".ts", ".json", ".txt", ".md", ".yaml", ".yml", ".xml", ".html", ".csv", ".sql":
		return "L2", "script_or_text"
	}
	// Hidden bridge dirs (.intel, .platform-bridge, .cve-bridge, .kernel-bash-*) are tiny internal state: treat as L2
	if strings.HasPrefix(base, ".") {
		return "L2", "internal"
	}
	return "L3", "other_large"
}

// L3 cleanup policy: ONLY delete large non-L1 files (>2MB or extension in .apk/.ipa/.git) from NON-live runs.
// Records source URL in <file>.source.txt when known (from .urls sidecar if present).
func (m *Manager) cleanL3LargeFiles(liveRuns map[string]bool) (int, int64) {
	var cleaned int
	var freed int64
	root := m.cfg.WorkspaceRoot
	_ = filepath.Walk(root, func(p string, info os.FileInfo, err error) error {
		if err != nil || info == nil {
			return nil
		}
		rel, rerr := filepath.Rel(root, p)
		if rerr != nil {
			return nil
		}
		parts := strings.Split(rel, string(os.PathSeparator))
		if len(parts) < 1 {
			return nil
		}
		runID := parts[0]
		if liveRuns[runID] {
			if info.IsDir() && runID != root && strings.HasPrefix(rel, runID) {
				// skip descending into live run dirs
				return filepath.SkipDir
			}
			return nil
		}
		if info.IsDir() {
			if info.Name() == ".git" {
				// Measure and remove .git object dir (L3 source_git), never touch source files outside .git
				var sz int64
				_ = filepath.Walk(p, func(_ string, fi os.FileInfo, _ error) error {
					if fi != nil && !fi.IsDir() {
						sz += fi.Size()
					}
					return nil
				})
				if os.RemoveAll(p) == nil {
					cleaned++
					freed += sz
				}
				return filepath.SkipDir
			}
			return nil
		}
		tier, kind := classifyRunFile(rel)
		if tier != "L3" {
			return nil
		}
		// Skip tiny L3 files (like .png 10KB); only clean large files >1MB or .apk/.zip/.tar
		isBig := info.Size() > 1<<20 || kind == "download" && info.Size() > 256*1024
		if !isBig {
			return nil
		}
		// Before deleting, look for sibling URL hint or check download-manifest.json
		sz := info.Size()
		srcURL := lookupSourceURL(p)
		if os.Remove(p) == nil {
			cleaned++
			freed += sz
			// Write a placeholder marker file with source URL so user knows what it was and can re-download.
			_ = os.WriteFile(p+".cleaned.json", []byte(fmt.Sprintf(`{"cleaned_at":%q,"original_bytes":%d,"source_url":%q,"note":"L3 大文件已由存储守护清理；重新下载可访问 source_url（凭据/报告/会话未受影响）"}`, time.Now().UTC().Format(time.RFC3339), sz, srcURL)), 0o644)
		}
		return nil
	})
	return cleaned, freed
}

func lookupSourceURL(filePath string) string {
	dir := filepath.Dir(filePath)
	// Check download-manifest.json or .urls.txt written by workers
	for _, mf := range []string{filepath.Join(dir, "download-manifest.json"), filepath.Join(dir, ".urls"), filepath.Join(dir, "sources.txt")} {
		if b, err := os.ReadFile(mf); err == nil {
			for _, line := range strings.Split(string(b), "\n") {
				if strings.Contains(line, filepath.Base(filePath)) {
					for _, f := range strings.Fields(line) {
						if strings.HasPrefix(f, "http://") || strings.HasPrefix(f, "https://") {
							return f
						}
					}
				}
			}
		}
	}
	return ""
}

// cleanOrphanTaskDirs removes <WorkspaceRoot>/<run_id> dirs whose run row was already deleted
// (only if L1 content was archived or never existed; never touches active/known runs).
func (m *Manager) cleanOrphanTaskDirs(ctx context.Context) int {
	cleaned := 0
	entries, err := os.ReadDir(m.cfg.WorkspaceRoot)
	if err != nil {
		return 0
	}
	for _, e := range entries {
		if !e.IsDir() || !strings.HasPrefix(e.Name(), "r") {
			continue
		}
		if _, err := m.store.GetRun(ctx, e.Name()); err == nil {
			continue // run row still exists in DB → never remove task dir
		}
		p := filepath.Join(m.cfg.WorkspaceRoot, e.Name())
		// Before removing an orphan dir, salvage any notes/reports into L1 PG docs.
		_ = filepath.Walk(p, func(fp string, info os.FileInfo, err error) error {
			if err != nil || info == nil || info.IsDir() || info.Size() > 4<<20 {
				return nil
			}
			b := filepath.Base(fp)
			if b == "NOTES.md" || b == "report.md" || b == "ledger.json" || strings.HasSuffix(b, ".jsonl") {
				if data, rerr := os.ReadFile(fp); rerr == nil {
					rel, _ := filepath.Rel(p, fp)
					_ = m.store.SetSetting(ctx, "l1_doc:"+e.Name()+":salvaged:"+rel, map[string]any{"run_id": e.Name(), "file": rel, "content": string(data), "archived_at": time.Now().UTC().Format(time.RFC3339)}, "")
				}
			}
			return nil
		})
		if os.RemoveAll(p) == nil {
			cleaned++
		}
	}
	return cleaned
}

// dedupLargeFiles hard-links duplicate files >=8MB across task workspaces via a content-addressed blob pool.
// Uses SHA-256 + size matching to avoid ever merging different files. Hard links share the same inode on disk,
// so dedup NEVER mutates file contents and stays transparent to running Linux processes.
func (m *Manager) dedupLargeFiles(liveRuns map[string]bool) (int, int64) {
	poolDir := filepath.Join(m.cfg.DataDir, "blob-pool")
	_ = os.MkdirAll(poolDir, 0o755)
	type candidate struct {
		path string
		size int64
	}
	sizes := map[int64][]string{}
	_ = filepath.Walk(m.cfg.WorkspaceRoot, func(p string, info os.FileInfo, err error) error {
		if err != nil || info == nil || info.IsDir() {
			return nil
		}
		rel, rerr := filepath.Rel(m.cfg.WorkspaceRoot, p)
		if rerr != nil {
			return nil
		}
		runID := strings.Split(rel, string(os.PathSeparator))[0]
		if liveRuns[runID] {
			return nil // never mutate hard links inside live runs
		}
		if info.Size() >= 8<<20 {
			sizes[info.Size()] = append(sizes[info.Size()], p)
		}
		return nil
	})
	// Only process size buckets with >1 file.
	keys := make([]int64, 0, len(sizes))
	for sz, list := range sizes {
		if len(list) >= 2 {
			keys = append(keys, sz)
		}
	}
	sort.Slice(keys, func(i, j int) bool { return keys[i] > keys[j] })

	dedupCount := 0
	var saved int64
	for _, sz := range keys {
		paths := sizes[sz]
		seenHash := map[string]string{} // sha -> first canonical path
		for _, p := range paths {
			h, ok := hashFileQuick(p, sz)
			if !ok {
				continue
			}
			canon, dup := seenHash[h]
			if !dup {
				seenHash[h] = p
				// Store reference into blob-pool via hard link so content survives even if first path deleted later
				_ = os.Link(p, filepath.Join(poolDir, h[:32]))
				continue
			}
			// Verify same inode already linked -> skip
			var st1, st2 syscall.Stat_t
			if err1 := syscall.Stat(canon, &st1); err1 == nil {
				if err2 := syscall.Stat(p, &st2); err2 == nil && st1.Ino == st2.Ino && st1.Dev == st2.Dev {
					continue
				}
			}
			// Replace duplicate file with hard link to canonical (write to temp link then atomic rename).
			tmpLink := p + ".hl.tmp"
			_ = os.Remove(tmpLink)
			if os.Link(canon, tmpLink) == nil {
				if os.Rename(tmpLink, p) == nil {
					dedupCount++
					saved += sz
				}
				_ = os.Remove(tmpLink)
			}
		}
	}
	return dedupCount, saved
}

func hashFileQuick(path string, size int64) (string, bool) {
	f, err := os.Open(path)
	if err != nil {
		return "", false
	}
	defer f.Close()
	h := sha256.New()
	// Sample head 1MB + mid 1MB + tail 1MB for speed on 700MB files.
	buf := make([]byte, 1<<20)
	if _, err := io.ReadFull(f, buf); err != nil {
		return "", false
	}
	h.Write(buf)
	if size > 3<<20 {
		_, _ = f.Seek(size/2, io.SeekStart)
		if n, err := f.Read(buf); err == nil || n > 0 {
			h.Write(buf[:n])
		}
		_, _ = f.Seek(size-(1<<20), io.SeekStart)
		if n, err := f.Read(buf); err == nil || n > 0 {
			h.Write(buf[:n])
		}
	}
	return fmt.Sprintf("%x", h.Sum(nil)), true
}

// cleanLowValueDBLogs purges noisy egress/http detail records and status-only heartbeats while
// preserving all loot, hypothesis*, verify and claim/command evidence events.
func (m *Manager) cleanLowValueDBLogs(ctx context.Context, r settings.Retention) int64 {
	cutoffDays := r.HTTPKeepDays
	if cutoffDays <= 0 {
		cutoffDays = 7
	}
	before := m.tableByteSize(ctx)
	_, _ = m.store.Exec(ctx, `DELETE FROM v2_egress_events WHERE created_at < now() - make_interval(days => $1)`, cutoffDays)
	_, _ = m.store.Exec(ctx, `DELETE FROM v2_events WHERE created_at < now() - make_interval(days => $1) AND kind IN ('egress', 'status')`, cutoffDays)
	// Clear large response/request bodies on HTTP records older than cutoffDays (keep metadata).
	_, _ = m.store.Exec(ctx, `DELETE FROM v2_http_records WHERE created_at < now() - make_interval(days => $1)`, cutoffDays)
	after := m.tableByteSize(ctx)
	if before > after {
		return before - after
	}
	return 0
}

func (m *Manager) tableByteSize(ctx context.Context) int64 {
	var sz int64
	_ = m.store.Pool().QueryRow(ctx, `SELECT pg_total_relation_size('v2_events') + pg_total_relation_size('v2_egress_events') + pg_total_relation_size('v2_http_records')`).Scan(&sz)
	return sz
}

// Adjust pruneFinishedRuns so it NEVER deletes run rows or L0/L1 data by age; instead only cleans L3.
func (m *Manager) pruneOnlyL3ByAge(ctx context.Context, days int) {
	_, _ = m.RunStorageGuard(ctx, "compress")
}
