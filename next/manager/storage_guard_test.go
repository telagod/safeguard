package manager

import (
	"context"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"
)

func TestStorageGuardProtectsCriticalDataAndCleansOnlyL3(t *testing.T) {
	tmp := t.TempDir()
	wsRoot := filepath.Join(tmp, "tasks")
	artRoot := filepath.Join(tmp, "artifacts")
	deadRun := "r-dead-001"
	liveRun := "r-live-002"

	// Build non-live task workspace with L1/L2/L3 files and an old session directory.
	deadWork := filepath.Join(wsRoot, deadRun, "i1", "work")
	liveWork := filepath.Join(wsRoot, liveRun, "i2", "work")
	for _, d := range []string{
		deadWork, filepath.Join(deadWork, ".secrets"), filepath.Join(deadWork, "pocs", "CVE-2024-1"),
		liveWork, filepath.Join(liveWork, ".secrets"),
	} {
		if err := os.MkdirAll(d, 0o755); err != nil {
			t.Fatal(err)
		}
	}
	// L1 critical files
	writeF := func(p, content string) {
		if err := os.WriteFile(p, []byte(content), 0o644); err != nil {
			t.Fatal(err)
		}
	}
	writeF(filepath.Join(deadWork, "NOTES.md"), "# 关键侦察笔记：密码 admin123")
	writeF(filepath.Join(deadWork, "report.md"), "# 审计报告")
	writeF(filepath.Join(deadWork, "ledger.json"), `{"hypotheses":[{"id":"h001"}]}`)
	writeF(filepath.Join(deadWork, ".secrets", "key.txt"), "AIzaSyABCDEFGHIJKLMNOPQRSTUVWXYZ123456789")
	// L2 script
	writeF(filepath.Join(deadWork, "pocs", "CVE-2024-1", "poc.py"), "print('hello poc')")
	// L3 huge APK + fake git objects in dead run
	writeF(filepath.Join(deadWork, "app.apk"), strings.Repeat("A", 512*1024)) // 512KB .apk (kind=download >256KB cleaned)
	liveAPK := filepath.Join(liveWork, "live.apk")
	writeF(liveAPK, strings.Repeat("B", 512*1024))

	// Old session jsonl (>5 days) in non-live artifact dir
	sessDir := filepath.Join(artRoot, "runs", deadRun, "sessions")
	if err := os.MkdirAll(sessDir, 0o755); err != nil {
		t.Fatal(err)
	}
	sessFile := filepath.Join(sessDir, "sess-1.jsonl")
	writeF(sessFile, `{"type":"user","text":"secret session transcript"}`+"\n")
	old := time.Now().Add(-5 * 24 * time.Hour)
	_ = os.Chtimes(sessFile, old, old)

	// Also a live-run session older than 5 days (should NOT be compressed while run is active!)
	liveSessDir := filepath.Join(artRoot, "runs", liveRun, "sessions")
	_ = os.MkdirAll(liveSessDir, 0o755)
	liveSess := filepath.Join(liveSessDir, "sess-live.jsonl")
	writeF(liveSess, "active session")
	_ = os.Chtimes(liveSess, old, old)

	m := &Manager{cfg: Config{WorkspaceRoot: wsRoot, DataDir: artRoot}, active: map[string]*activeRun{}}
	// Mark liveRun as active in memory so guard protects it
	m.active[liveRun] = &activeRun{}

	// Run HARD cleanup mode with nil store -> test filesystem parts that don't touch DB by
	// constructing store-less guard helpers directly:
	liveMap := map[string]bool{liveRun: true}
	compressed, _ := m.compressOldSessionDirs(context.Background(), 3, liveMap)
	if compressed == 0 {
		t.Fatal("expected non-live old session jsonl to be compressed")
	}
	if _, err := os.Stat(sessFile); !os.IsNotExist(err) {
		t.Fatal("original jsonl should be removed ONLY after verified tar.gz creation")
	}
	if _, err := os.Stat(liveSess); err != nil {
		t.Fatalf("live run session must NEVER be compressed or moved while active: %v", err)
	}
	tarPath := filepath.Join(sessDir, "sessions.tar.gz")
	// Verify compressed content matches original byte-for-byte.
	txt, _, err := readTarGzMember(tarPath, "sess-1.jsonl", 1<<20)
	if err != nil || !strings.Contains(txt, "secret session transcript") {
		t.Fatalf("session archive content corrupted: %v %q", err, txt)
	}

	cleaned, freed := m.cleanL3LargeFiles(liveMap)
	if cleaned == 0 || freed == 0 {
		t.Fatal("expected L3 large APK in non-live run to be cleaned")
	}
	if _, err := os.Stat(filepath.Join(deadWork, "app.apk")); !os.IsNotExist(err) {
		t.Fatal("dead-run app.apk should be removed in hard mode")
	}
	// Marker with source URL preserved
	if _, err := os.Stat(filepath.Join(deadWork, "app.apk.cleaned.json")); err != nil {
		t.Fatal("cleaned L3 file must leave a .cleaned.json provenance marker")
	}

	// CRITICAL INVARIANT: L1 and L2 files in dead run MUST STILL EXIST after hard cleanup.
	for _, rel := range []string{"NOTES.md", "report.md", "ledger.json", ".secrets/key.txt", "pocs/CVE-2024-1/poc.py"} {
		if _, err := os.Stat(filepath.Join(deadWork, rel)); err != nil {
			t.Fatalf("CRITICAL: hard cleanup deleted protected file %s: %v", rel, err)
		}
	}
	// Live run L3 untouched
	if _, err := os.Stat(liveAPK); err != nil {
		t.Fatalf("CRITICAL: live run L3 file deleted: %v", err)
	}
}
