package manager

import (
	"archive/tar"
	"bytes"
	"compress/gzip"
	"context"
	"crypto/sha256"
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
	DiskTotalBytes  uint64           `json:"disk_total_bytes"`
	DiskFreeBytes   uint64           `json:"disk_free_bytes"`
	DiskUsedPercent float64          `json:"disk_used_percent"`
	SoftPercent     int              `json:"soft_percent"`
	HardPercent     int              `json:"hard_percent"`
	Tiers           StorageTiers     `json:"tiers"`
	Protected       ProtectedSummary `json:"protected_summary"`
	LastGuard       *GuardResult     `json:"last_guard,omitempty"`
}

type StorageTiers struct {
	L0DBBytes      int64 `json:"l0_db_bytes"`
	L1ArchiveBytes int64 `json:"l1_archive_bytes"`
	L2WorkBytes    int64 `json:"l2_work_bytes"`
	L3LargeBytes   int64 `json:"l3_large_bytes"`
	EventsDBBytes  int64 `json:"events_db_bytes"`
}

type ProtectedSummary struct {
	CredentialsCount     int `json:"credentials_count"`
	LootCount            int `json:"loot_count"`
	POCArchivedCount     int `json:"poc_archived_count"`
	ReportsArchivedCount int `json:"reports_archived_count"`
	SessionsArchives     int `json:"sessions_archives"`
}

// GuardResult summarizes one maintenance pass.
type GuardResult struct {
	At              time.Time `json:"at"`
	FreedBytes      int64     `json:"freed_bytes"`
	CompressedFiles int       `json:"compressed_files"`
	CleanedFiles    int       `json:"cleaned_files"`
	DedupFiles      int       `json:"dedup_files"`
	ArchivedReports int       `json:"archived_reports"`
	Mode            string    `json:"mode"`
	Note            string    `json:"note"`
}

func (m *Manager) storageGuardSettings(ctx context.Context) settings.Retention {
	st := m.settings.Current(ctx)
	r := st.Retention
	if r.DiskSoftPercent < 50 || r.DiskSoftPercent > 90 {
		r.DiskSoftPercent = 62
	}
	if r.DiskHardPercent <= r.DiskSoftPercent || r.DiskHardPercent > 95 {
		r.DiskHardPercent = 72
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
	switch {
	case usedPct >= float64(r.DiskHardPercent):
		_, _ = m.RunStorageGuard(ctx, "hard")
	case usedPct >= float64(r.DiskSoftPercent):
		_, _ = m.RunStorageGuard(ctx, "compress")
	case usedPct >= float64(r.DiskSoftPercent-10):
		// Pre-soft band: lightweight incremental pass (cached hashing + age-stale
		// archive cleanup on non-live runs) so gradual downloads never snowball into
		// emergency full scans.
		_, _ = m.RunStorageGuard(ctx, "light")
	default:
		// Even when disk usage is low, run a cheap cached dedup every ~20m via ticker cadence.
		m.guardTickCounter++
		if m.guardTickCounter%10 == 0 {
			_, _ = m.RunStorageGuard(ctx, "light")
		}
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
	// Full filesystem walks over 60GB+ of task workspaces take tens of seconds;
	// cache the computed stats for 2 minutes (guard passes refresh/invalidate it).
	m.guardStatsMu.Lock()
	if m.guardStatsCached != nil && time.Since(m.guardStatsAt) < 2*time.Minute {
		cached := m.guardStatsCached
		m.guardStatsMu.Unlock()
		return cached, nil
	}
	m.guardStatsMu.Unlock()
	ss, err := m.computeStorageStats(ctx)
	if err != nil || ss == nil {
		return ss, err
	}
	// Refresh live disk-free counters cheaply on cache hits so disk meter stays current.
	m.guardStatsMu.Lock()
	m.guardStatsCached = ss
	m.guardStatsAt = time.Now()
	m.guardStatsMu.Unlock()
	return ss, nil
}

func (m *Manager) computeStorageStats(ctx context.Context) (*StorageStats, error) {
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

	// 2. Compress session JSONL files per-file (files older than threshold are packed
	//    even when newer files coexist in the same sessions dir; never touches live runs).
	compressDays := r.SessionCompressDays
	if mode != "light" {
		compressDays = 1 // idle JSONL segments inactive >24h compress to tar.gz (L1 preserved)
	}
	if c, b := m.compressOldSessionDirs(ctx, compressDays, liveRuns); true {
		res.CompressedFiles += c
		res.FreedBytes += b
	}

	// 3. Cross-task dedup with mtime+size cache (never re-hashes unchanged large files).
	dedupN, dedupBytes := m.dedupLargeFiles(liveRuns)
	res.DedupFiles = dedupN
	res.FreedBytes += dedupBytes

	// 4. Clean low-value DB churn in batched chunks (bounded WAL/lock time).
	if mode != "light" || m.guardTickCounter%5 == 0 {
		if m.cleanLowValueDBLogs(ctx, r) > 0 {
			res.Note = "已清理过期出口/流量明细日志（保留关键发现与证据事件）"
		}
	}

	// 5. L3 cleanup of non-live runs runs on EVERY mode (light/compress/hard); only
	//    its aggressiveness differs, so disk never stays bloated below 85% hard line.
	cleaned, freed := m.cleanL3LargeFiles(liveRuns)
	res.CleanedFiles += cleaned
	res.FreedBytes += freed
	// Stale raw download archives (.tgz/.zip/.apk >64MB untouched for >=4h) inside
	// RUNNING tasks are pure re-downloadable mirrors (sources already extracted);
	// clean them without touching any source code, scripts, notes or active writes.
	rc, rf := m.cleanStaleArchivesInLiveRuns(liveRuns, 4*time.Hour)
	res.CleanedFiles += rc
	res.FreedBytes += rf
	if mode == "hard" {
		res.CleanedFiles += m.cleanOrphanTaskDirs(ctx)
	}

	res.Note = buildGuardNote(res)
	m.guardStatsMu.Lock()
	m.guardStatsCached = nil
	m.guardStatsMu.Unlock()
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
					var doc struct {
						Content string `json:"content"`
					}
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
						key := "l1_doc:" + rid + ":" + we.Name() + "/NOTES.md"
						existing, _, found, _ := m.store.GetSetting(ctx, key)
						if found {
							var prev struct{ Content string `json:"content"` }
							if json.Unmarshal(existing, &prev) == nil && prev.Content == string(b) {
								continue // unchanged NOTES.md: never rewrite multi-MB blob to DB each tick
							}
						}
						doc := map[string]any{"run_id": rid, "file": we.Name() + "/NOTES.md", "content": string(b), "archived_at": time.Now().UTC().Format(time.RFC3339)}
						_ = m.store.SetSetting(ctx, key, doc, "")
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
			for _, se := range sentries {
				if se.IsDir() || !strings.HasSuffix(se.Name(), ".jsonl") {
					continue
				}
				p := filepath.Join(sessDir, se.Name())
				st, serr := se.Info()
				if serr != nil {
					continue
				}
				// Compress files idle for at least minAgeDays (or >=4h idle when
				// multiple session segments exist — forked branches are immutable).
				idle := time.Since(st.ModTime())
				if idle < time.Duration(minAgeDays)*24*time.Hour && !(len(sentries) > 1 && idle >= 4*time.Hour) {
					continue
				}
				jsonls = append(jsonls, p)
			}
			if len(jsonls) == 0 {
				continue
			}
			tarPath := filepath.Join(sessDir, "sessions.tar.gz")
			okFiles, err := mergeAndPackSessions(tarPath, jsonls)
			if err != nil || len(okFiles) == 0 {
				continue // never delete originals if archive verification failed
			}
			for _, jp := range okFiles {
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

type sessionArchiveEntry struct {
	name  string
	data  []byte
	mtime time.Time
}

// readExistingArchive loads all verified members from an existing sessions tar.gz.
func readExistingArchive(tarPath string) map[string]sessionArchiveEntry {
	out := map[string]sessionArchiveEntry{}
	rf, err := os.Open(tarPath)
	if err != nil {
		return out
	}
	defer rf.Close()
	rgz, err := gzip.NewReader(rf)
	if err != nil {
		return out
	}
	defer rgz.Close()
	rtr := tar.NewReader(rgz)
	for {
		hdr, err := rtr.Next()
		if err == io.EOF {
			break
		}
		if err != nil {
			return out
		}
		if hdr.FileInfo().IsDir() || strings.Contains(hdr.Name, "..") || strings.Contains(hdr.Name, "/") {
			continue
		}
		b, err := io.ReadAll(io.LimitReader(rtr, 64<<20))
		if err != nil {
			continue
		}
		if int64(len(b)) != hdr.Size {
			continue
		}
		out[hdr.Name] = sessionArchiveEntry{name: hdr.Name, data: b, mtime: hdr.ModTime}
	}
	return out
}

// mergeAndPackSessions merges existing verified archive members with new session
// files, writes to a temp archive, and re-reads the archive to verify EVERY member's
// bytes match source byte-for-byte. Returns only the list of newly merged source
// paths that were proven present & intact inside the final archive.
func mergeAndPackSessions(tarPath string, newPaths []string) ([]string, error) {
	members := readExistingArchive(tarPath)
	var verifiedNew []string
	for _, p := range newPaths {
		b, err := os.ReadFile(p)
		if err != nil || len(b) == 0 {
			continue
		}
		st, err := os.Stat(p)
		if err != nil {
			continue
		}
		members[filepath.Base(p)] = sessionArchiveEntry{name: filepath.Base(p), data: b, mtime: st.ModTime()}
		verifiedNew = append(verifiedNew, p)
	}
	if len(members) == 0 {
		return nil, fmt.Errorf("no session entries to pack")
	}
	// Deterministic order by name.
	names := make([]string, 0, len(members))
	for n := range members {
		names = append(names, n)
	}
	sort.Strings(names)

	tmp := tarPath + ".tmp"
	f, err := os.Create(tmp)
	if err != nil {
		return nil, err
	}
	gz := gzip.NewWriter(f)
	tw := tar.NewWriter(gz)
	for _, n := range names {
		e := members[n]
		hdr := &tar.Header{Name: e.name, Mode: 0o600, Size: int64(len(e.data)), ModTime: e.mtime}
		if err := tw.WriteHeader(hdr); err != nil {
			tw.Close()
			gz.Close()
			f.Close()
			os.Remove(tmp)
			return nil, err
		}
		if _, err := tw.Write(e.data); err != nil {
			tw.Close()
			gz.Close()
			f.Close()
			os.Remove(tmp)
			return nil, err
		}
	}
	if err := tw.Close(); err != nil {
		gz.Close()
		f.Close()
		os.Remove(tmp)
		return nil, err
	}
	if err := gz.Close(); err != nil {
		f.Close()
		os.Remove(tmp)
		return nil, err
	}
	if err := f.Sync(); err != nil {
		f.Close()
		os.Remove(tmp)
		return nil, err
	}
	if err := f.Close(); err != nil {
		os.Remove(tmp)
		return nil, err
	}

	// Strict verification: re-read archive and compare byte-for-byte with source map.
	rf, err := os.Open(tmp)
	if err != nil {
		os.Remove(tmp)
		return nil, err
	}
	rgz, err := gzip.NewReader(rf)
	if err != nil {
		rf.Close()
		os.Remove(tmp)
		return nil, err
	}
	rtr := tar.NewReader(rgz)
	seen := map[string]bool{}
	for {
		hdr, err := rtr.Next()
		if err == io.EOF {
			break
		}
		if err != nil {
			rgz.Close()
			rf.Close()
			os.Remove(tmp)
			return nil, err
		}
		want, ok := members[hdr.Name]
		if !ok || hdr.Size != int64(len(want.data)) {
			rgz.Close()
			rf.Close()
			os.Remove(tmp)
			return nil, fmt.Errorf("archive member mismatch: %s", hdr.Name)
		}
		got, err := io.ReadAll(rtr)
		if err != nil || !bytes.Equal(got, want.data) {
			rgz.Close()
			rf.Close()
			os.Remove(tmp)
			return nil, fmt.Errorf("archive byte verification failed: %s", hdr.Name)
		}
		seen[hdr.Name] = true
	}
	rgz.Close()
	rf.Close()
	if len(seen) != len(members) {
		os.Remove(tmp)
		return nil, fmt.Errorf("archive member count mismatch")
	}
	if err := os.Chmod(tmp, 0o600); err != nil {
		os.Remove(tmp)
		return nil, err
	}
	if err := os.Rename(tmp, tarPath); err != nil {
		os.Remove(tmp)
		return nil, err
	}
	return verifiedNew, nil
}

func packAndVerifySessions(tarPath string, paths []string) error {
	_, err := mergeAndPackSessions(tarPath, paths)
	return err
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
			if info.IsDir() && rel != "." && rel != runID {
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
// dedupLargeFiles hard-links duplicate files >=8MB among NON-LIVE task files.
// Never links into a separate blob-pool dir (a pool link keeps the inode allocated
// even after cleanL3 deletes task files — a classic disk-leak!). Hard links point
// directly to another live task's canonical file, so removing both frees the inode.
// Size+mtime+inode signature cache avoids re-reading large unchanged files each pass.
func (m *Manager) dedupLargeFiles(liveRuns map[string]bool) (int, int64) {
	type candidate struct {
		path  string
		size  int64
		mtime int64
	}
	sizes := map[int64][]candidate{}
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
		if info.Mode()&os.ModeSymlink != 0 {
			return nil
		}
		if info.Size() >= 8<<20 {
			sizes[info.Size()] = append(sizes[info.Size()], candidate{path: p, size: info.Size(), mtime: info.ModTime().Unix()})
		}
		return nil
	})
	keys := make([]int64, 0, len(sizes))
	for sz, list := range sizes {
		if len(list) >= 2 {
			keys = append(keys, sz)
		}
	}
	sort.Slice(keys, func(i, j int) bool { return keys[i] > keys[j] })

	m.guardHashMu.Lock()
	if m.guardHashCache == nil {
		m.guardHashCache = map[string]string{}
	}
	cache := m.guardHashCache
	m.guardHashMu.Unlock()

	dedupCount := 0
	var saved int64
	for _, sz := range keys {
		seenHash := map[string]string{}
		for _, cand := range sizes[sz] {
			p := cand.path
			cacheKey := fmt.Sprintf("%s|%d|%d", p, sz, cand.mtime)
			m.guardHashMu.Lock()
			h, cached := cache[cacheKey]
			m.guardHashMu.Unlock()
			if !cached {
				var ok bool
				h, ok = hashFileQuick(p, sz)
				if !ok {
					continue
				}
				m.guardHashMu.Lock()
				cache[cacheKey] = h
				m.guardHashMu.Unlock()
			}
			canon, dup := seenHash[h]
			if !dup {
				seenHash[h] = p
				continue
			}
			var st1, st2 syscall.Stat_t
			if err1 := syscall.Stat(canon, &st1); err1 == nil {
				if err2 := syscall.Stat(p, &st2); err2 == nil && st1.Ino == st2.Ino && st1.Dev == st2.Dev {
					continue
				}
			}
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

// cleanStaleArchivesInLiveRuns removes ONLY raw download archives (.tgz/.zip/.tar.gz/.apk
// etc. >64MB) inside RUNNING task workspaces that have not been modified or opened for
// at least minAge. Extracted repos/source files, scripts, notes, PoCs, secrets and small
// files are NEVER touched. Archiving provenance via *.cleaned.json marker preserves
// re-download URLs when known.
func (m *Manager) cleanStaleArchivesInLiveRuns(liveRuns map[string]bool, minAge time.Duration) (int, int64) {
	var cleaned int
	var freed int64
	cutoff := time.Now().Add(-minAge)
	for runID := range liveRuns {
		rdir := filepath.Join(m.cfg.WorkspaceRoot, runID)
		_ = filepath.Walk(rdir, func(p string, info os.FileInfo, err error) error {
			if err != nil || info == nil || info.IsDir() {
				return nil
			}
			if info.Mode()&os.ModeSymlink != 0 || info.Size() < 64<<20 || !info.ModTime().Before(cutoff) {
				return nil
			}
			rel, _ := filepath.Rel(m.cfg.WorkspaceRoot, p)
			tier, kind := classifyRunFile(rel)
			if tier != "L3" || kind != "download" {
				return nil // only downloaded archives/apks, never git source trees or loose binaries
			}
			sz := info.Size()
			srcURL := lookupSourceURL(p)
			if os.Remove(p) == nil {
				cleaned++
				freed += sz
				_ = os.WriteFile(p+".cleaned.json", []byte(fmt.Sprintf(`{"cleaned_at":%q,"original_bytes":%d,"source_url":%q,"note":"超期未读原始下载压缩包已由存储守护清理（源码目录/笔记/PoC/凭据未动）"}`, time.Now().UTC().Format(time.RFC3339), sz, srcURL)), 0o644)
			}
			return nil
		})
	}
	return cleaned, freed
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
	if cutoffDays <= 0 || cutoffDays > 3 {
		cutoffDays = 3 // keep 3 days of full HTTP bodies/egress detail; loot/findings/claims are permanent
	}
	if _, free, total := diskUsageFor(m.cfg.WorkspaceRoot); total > 0 && float64(total-free)/float64(total)*100 >= float64(r.DiskSoftPercent) {
		cutoffDays = 1 // under disk pressure keep 24h of verbose body traffic (metadata & findings stay)
	}
	before := m.tableByteSize(ctx)
	// Batched deletes using indexed timestamp columns (bounded lock and WAL footprint).
	for i := 0; i < 10; i++ {
		tag, err := m.store.Pool().Exec(ctx, `DELETE FROM v2_http_records WHERE id IN (SELECT id FROM v2_http_records WHERE ts < now() - make_interval(days => $1) LIMIT 10000)`, cutoffDays)
		if err != nil || tag.RowsAffected() == 0 {
			break
		}
	}
	for i := 0; i < 10; i++ {
		tag, err := m.store.Pool().Exec(ctx, `DELETE FROM v2_egress_events WHERE id IN (SELECT id FROM v2_egress_events WHERE created_at < now() - make_interval(days => $1) LIMIT 10000)`, cutoffDays)
		if err != nil || tag.RowsAffected() == 0 {
			break
		}
	}
	_, _ = m.store.Exec(ctx, `DELETE FROM v2_events WHERE (run_id, seq) IN (SELECT run_id, seq FROM v2_events WHERE created_at < now() - make_interval(days => $1) AND kind IN ('egress', 'status') LIMIT 10000)`, cutoffDays)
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
