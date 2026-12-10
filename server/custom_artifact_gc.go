package server

import (
	"io/fs"
	"log"
	"os"
	"path/filepath"
	"strconv"
	"strings"
)

const (
	defaultIntentCleanupMB = 10
	minCatchAllPruneMB     = 25
)

var disposableArtifactExts = map[string]bool{
	".7z":   true,
	".apk":  true,
	".bin":  true,
	".blob": true,
	".bz2":  true,
	".deb":  true,
	".dmg":  true,
	".dump": true,
	".gz":   true,
	".img":  true,
	".iso":  true,
	".jar":  true,
	".out":  true,
	".pack": true,
	".pcap": true,
	".raw":  true,
	".rpm":  true,
	".sse":  true,
	".tar":  true,
	".tgz":  true,
	".tmp":  true,
	".war":  true,
	".wasm": true,
	".xz":   true,
	".zip":  true,
}

func resolveIntentCleanupMB() int64 {
	raw := strings.TrimSpace(os.Getenv("SAFEGUARD_INTENT_CLEANUP_MB"))
	if raw == "" {
		return defaultIntentCleanupMB
	}
	n, err := strconv.ParseInt(raw, 10, 64)
	if err != nil || n < 0 {
		return defaultIntentCleanupMB
	}
	return n
}

func isDisposableArtifact(name string, size, thresholdBytes int64) bool {
	if size <= 0 || thresholdBytes <= 0 {
		return false
	}
	catchAll := max(int64(minCatchAllPruneMB)<<20, thresholdBytes*3)
	if size >= catchAll {
		return true
	}
	if size < thresholdBytes {
		return false
	}
	ext := strings.ToLower(filepath.Ext(name))
	return disposableArtifactExts[ext]
}

// cleanupIntentLargeArtifacts removes oversized temporary binaries/archives/dumps
// from a settled intent directory (<dataDir>/tasks/<taskID>/i<intentID>) while
// keeping scripts, structured JSON/CSV/markdown notes, and compact evidence intact.
func cleanupIntentLargeArtifacts(dataDir, taskID string, intentID int64) (pruned int, freedBytes int64) {
	if strings.TrimSpace(dataDir) == "" || strings.TrimSpace(taskID) == "" || intentID <= 0 {
		return 0, 0
	}
	mb := resolveIntentCleanupMB()
	if mb <= 0 {
		return 0, 0
	}
	thresholdBytes := mb << 20
	dir := filepath.Join(dataDir, "tasks", taskID, "i"+strconv.FormatInt(intentID, 10))
	info, err := os.Lstat(dir)
	if err != nil || !info.IsDir() || (info.Mode()&os.ModeSymlink) != 0 {
		return 0, 0
	}

	_ = filepath.WalkDir(dir, func(path string, d fs.DirEntry, walkErr error) error {
		if walkErr != nil {
			return nil
		}
		if d.Type()&os.ModeSymlink != 0 {
			if d.IsDir() {
				return filepath.SkipDir
			}
			return nil
		}
		if d.IsDir() {
			return nil
		}
		fi, err := d.Info()
		if err != nil || !fi.Mode().IsRegular() {
			return nil
		}
		if !isDisposableArtifact(d.Name(), fi.Size(), thresholdBytes) {
			return nil
		}
		if remErr := os.Remove(path); remErr == nil {
			pruned++
			freedBytes += fi.Size()
		}
		return nil
	})
	if pruned > 0 {
		log.Printf("[artifact-gc] task=%s intent=#%d pruned=%d freed=%.1fMiB",
			taskID, intentID, pruned, float64(freedBytes)/(1024*1024))
	}
	return pruned, freedBytes
}
