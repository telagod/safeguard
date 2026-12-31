package manager

import (
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"
)

func TestMergeAndPackSessionsPreservesAcrossBatches(t *testing.T) {
	dir := t.TempDir()
	sessDir := filepath.Join(dir, "sessions")
	if err := os.MkdirAll(sessDir, 0o755); err != nil {
		t.Fatal(err)
	}
	tarPath := filepath.Join(sessDir, "sessions.tar.gz")
	f1 := filepath.Join(sessDir, "a.jsonl")
	f2 := filepath.Join(sessDir, "b.jsonl")
	c1 := strings.Repeat("{\"seq\":1,\"text\":\"hello-batch-1\"}\n", 20)
	c2 := strings.Repeat("{\"seq\":2,\"text\":\"hello-batch-2\"}\n", 20)
	os.WriteFile(f1, []byte(c1), 0o600)
	if _, err := mergeAndPackSessions(tarPath, []string{f1}); err != nil {
		t.Fatal(err)
	}
	os.Remove(f1)
	// Second batch packs into the SAME tar.gz and must retain a.jsonl!
	os.WriteFile(f2, []byte(c2), 0o600)
	okFiles, err := mergeAndPackSessions(tarPath, []string{f2})
	if err != nil || len(okFiles) != 1 {
		t.Fatalf("second batch failed: %v", err)
	}
	got1, _, err := readTarGzMember(tarPath, "a.jsonl", 1<<20)
	if err != nil || got1 != c1 {
		t.Fatalf("batch 1 member lost or corrupted after batch 2 merge! len=%d err=%v", len(got1), err)
	}
	got2, _, err := readTarGzMember(tarPath, "b.jsonl", 1<<20)
	if err != nil || got2 != c2 {
		t.Fatalf("batch 2 member mismatch: err=%v", err)
	}
}

func TestCleanStaleArchivesInLiveRunsOnlyOldArchives(t *testing.T) {
	tmp := t.TempDir()
	liveID := "r-live-123"
	w := filepath.Join(tmp, liveID, "i1", "work")
	if err := os.MkdirAll(filepath.Join(w, "src-repo"), 0o755); err != nil {
		t.Fatal(err)
	}
	oldTgz := filepath.Join(w, "bigrepo.tgz")
	srcBin := filepath.Join(w, "src-repo", "binary.elf")
	notes := filepath.Join(w, "NOTES.md")
	apkRecent := filepath.Join(w, "fresh.apk")
	os.WriteFile(oldTgz, make([]byte, 65<<20), 0o644)
	os.WriteFile(srcBin, make([]byte, 65<<20), 0o644) // non-archive ext? .elf -> other_large, kind != download
	os.WriteFile(notes, []byte("important notes"), 0o644)
	os.WriteFile(apkRecent, make([]byte, 65<<20), 0o644)
	oldTime := time.Now().Add(-8 * time.Hour)
	os.Chtimes(oldTgz, oldTime, oldTime)
	os.Chtimes(srcBin, oldTime, oldTime)

	m := &Manager{cfg: Config{WorkspaceRoot: tmp}}
	cleaned, _ := m.cleanStaleArchivesInLiveRuns(map[string]bool{liveID: true}, 6*time.Hour)
	if cleaned != 1 {
		t.Fatalf("expected only 1 stale archive cleaned, got %d", cleaned)
	}
	if _, err := os.Stat(oldTgz); !os.IsNotExist(err) {
		t.Fatal("stale tgz should be removed")
	}
	for _, keep := range []string{srcBin, notes, apkRecent} {
		if _, err := os.Stat(keep); err != nil {
			t.Fatalf("protected file must survive: %s (%v)", keep, err)
		}
	}
	if _, err := os.Stat(oldTgz + ".cleaned.json"); err != nil {
		t.Fatal("expected .cleaned.json marker")
	}
}
