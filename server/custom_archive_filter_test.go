package server

import (
	"os"
	"path/filepath"
	"strings"
	"testing"

	pgdb "github.com/telagod/safeguard/db"
)

func TestCustomArchiveFilterEnvConfig(t *testing.T) {
	t.Setenv(envArchiveSkipLargeArtifacts, "")
	t.Setenv(envArchiveMaxWorkspaceFileMB, "")
	if f := loadCustomArchiveFilter(); f != nil {
		t.Fatalf("expected nil filter when disabled, got %+v", f)
	}

	t.Setenv(envArchiveSkipLargeArtifacts, "1")
	f := loadCustomArchiveFilter()
	if f == nil || f.maxFileMB != defaultMaxWorkspaceFileMB || f.maxFileBytes != defaultMaxWorkspaceFileMB*1024*1024 {
		t.Fatalf("default filter config mismatch: %+v", f)
	}

	t.Setenv(envArchiveMaxWorkspaceFileMB, "10")
	f = loadCustomArchiveFilter()
	if f == nil || f.maxFileMB != 10 || f.maxFileBytes != 10*1024*1024 {
		t.Fatalf("custom 10MB filter config mismatch: %+v", f)
	}

	t.Setenv(envArchiveMaxWorkspaceFileMB, "0")
	f = loadCustomArchiveFilter()
	if f == nil || f.maxFileMB != 0 || f.maxFileBytes != 0 {
		t.Fatalf("zero maxFileMB should disable size cap: %+v", f)
	}

	t.Setenv(envArchiveMaxWorkspaceFileMB, "-5")
	f = loadCustomArchiveFilter()
	if f == nil || f.maxFileMB != defaultMaxWorkspaceFileMB {
		t.Fatalf("negative maxFileMB should fall back to default: %+v", f)
	}
}

func TestCustomArchiveFilterRules(t *testing.T) {
	f := &customArchiveFilter{maxFileMB: 20, maxFileBytes: 20 * 1024 * 1024}

	skipDirs := []string{
		"files/tasks/7/repo/.git/objects",
		"files/tasks/7/clones/demo.git/objects",
		"files/tasks/7/CLONES/DEMO.GIT/OBJECTS",
	}
	for _, dir := range skipDirs {
		if _, skip := f.shouldSkipDir(dir); !skip {
			t.Fatalf("expected skip dir %q", dir)
		}
	}

	keepDirs := []string{
		"files/tasks/7",
		"files/tasks/7/objects",
		"files/tasks/7/src/objects",
		"files/spill/tasks/7/.git/objects",
		"files/transcripts/.git/objects",
		"traffic/.git/objects",
		"evidence/.git/objects",
	}
	for _, dir := range keepDirs {
		if reason, skip := f.shouldSkipDir(dir); skip {
			t.Fatalf("must not skip dir %q (%s)", dir, reason)
		}
	}

	skipFiles := []struct {
		rel  string
		size int64
	}{
		{"files/tasks/7/apks/app.apk", 1024},
		{"files/tasks/7/apks/APP.XAPK", 1024},
		{"files/tasks/7/ios/bundle.IPA", 1024},
		{"files/tasks/7/ext/plugin.crx", 1024},
		{"files/tasks/7/pkg/archive.tar.gz", 1024},
		{"files/tasks/7/pkg/archive.zip", 1024},
		{"files/tasks/7/git/objects/pack/a.pack", 1024},
		{"files/tasks/7/blobs/dump.bin", 1024},
		{"files/tasks/7/layer/kasmweb_gemini_sha256", 25 * 1024 * 1024},
	}
	for _, tc := range skipFiles {
		if _, skip := f.shouldSkipFile(tc.rel, tc.size); !skip {
			t.Fatalf("expected skip file %q (size=%d)", tc.rel, tc.size)
		}
	}

	keepFiles := []struct {
		rel  string
		size int64
	}{
		{"files/tasks/7/_archive_excluded_files.txt", 100 * 1024 * 1024},
		{"files/tasks/7/i1/scan.py", 4096},
		{"files/tasks/7/i1/findings.json", 512 * 1024},
		{"files/tasks/7/i1/notes.md", 1024 * 1024},
		{"manifest.json", 50 * 1024 * 1024},
		{"tables/llm_records.ndjson", 100 * 1024 * 1024},
		{"files/transcripts/exp7-worker.jsonl", 100 * 1024 * 1024},
		{"files/spill/tasks/7/big.bin", 100 * 1024 * 1024},
		{"traffic/exchanges.json", 100 * 1024 * 1024},
		{"evidence/snap.bin", 100 * 1024 * 1024},
	}
	for _, tc := range keepFiles {
		if reason, skip := f.shouldSkipFile(tc.rel, tc.size); skip {
			t.Fatalf("must not skip file %q (%s)", tc.rel, reason)
		}
	}
}

func TestCustomArchivePackageFilterRoundTrip(t *testing.T) {
	tmp := t.TempDir()
	payloadDir := filepath.Join(tmp, "payload")
	archivePath := filepath.Join(tmp, "task-7-1.tar.zst")
	extractDir := filepath.Join(tmp, "extracted")

	files := map[string][]byte{
		filepath.Join(payloadDir, "files", "tasks", "7", "i1", "scan.py"):                          []byte("print('ok')\n"),
		filepath.Join(payloadDir, "files", "tasks", "7", "i1", "report.json"):                      []byte(`{"hits":1}`),
		filepath.Join(payloadDir, "files", "tasks", "7", "apks", "target.apk"):                     []byte("fake-apk-bytes"),
		filepath.Join(payloadDir, "files", "tasks", "7", "ios", "target.ipa"):                      []byte("fake-ipa-bytes"),
		filepath.Join(payloadDir, "files", "tasks", "7", "repos", "demo.git", "HEAD"):              []byte("ref: refs/heads/main\n"),
		filepath.Join(payloadDir, "files", "tasks", "7", "repos", "demo.git", "objects", "p.pack"): []byte("pack-data"),
		filepath.Join(payloadDir, "files", "tasks", "7", "layer_blob_noext"):                       make([]byte, 2*1024*1024),
		filepath.Join(payloadDir, "files", "transcripts", "exp1-run.jsonl"):                        []byte("{\"event\":\"ok\"}\n"),
		filepath.Join(payloadDir, "files", "spill", "tasks", "7", "big.bin"):                       make([]byte, 2*1024*1024),
	}
	for p, data := range files {
		if err := os.MkdirAll(filepath.Dir(p), 0o755); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(p, data, 0o600); err != nil {
			t.Fatal(err)
		}
	}

	filter := &customArchiveFilter{maxFileMB: 1, maxFileBytes: 1024 * 1024}
	snap := &pgdb.TaskArchiveSnapshot{FormatVersion: pgdb.TaskArchiveFormatVersion, TaskID: 7, ExplorationID: 1}
	origSize, compSize, sha, report, err := writeTaskArchivePackageWithReport(archivePath, payloadDir, snap, filter)
	if err != nil {
		t.Fatalf("writeTaskArchivePackageWithReport: %v", err)
	}
	if origSize <= 0 || compSize <= 0 || sha == "" {
		t.Fatalf("unexpected package sizes/checksum: orig=%d comp=%d sha=%q", origSize, compSize, sha)
	}
	if !report.HasSkips() || report.SkippedFiles != 3 || report.SkippedDirs != 1 {
		t.Fatalf("unexpected skip report: %+v", report)
	}
	wantSkippedBytes := int64(len("fake-apk-bytes") + len("fake-ipa-bytes") + 2*1024*1024)
	if report.SkippedBytes != wantSkippedBytes {
		t.Fatalf("skipped bytes = %d, want %d", report.SkippedBytes, wantSkippedBytes)
	}
	if warn := report.WarningMessage(); !strings.Contains(warn, "excluded 3 file(s)") || !strings.Contains(warn, "1 git-object dir(s)") {
		t.Fatalf("unexpected warning message: %q", warn)
	}
	// Disk payloadDir must stay untouched (no manifest written on disk).
	if _, err := os.Stat(filepath.Join(payloadDir, "files", "tasks", "7", archiveExcludedManifestName)); !os.IsNotExist(err) {
		t.Fatalf("manifest should not be created in payloadDir on disk: %v", err)
	}

	if err := extractTaskArchivePackage(archivePath, sha, extractDir); err != nil {
		t.Fatalf("extractTaskArchivePackage: %v", err)
	}
	for _, mustExist := range []string{
		filepath.Join(extractDir, "manifest.json"),
		filepath.Join(extractDir, "files", "tasks", "7", "i1", "scan.py"),
		filepath.Join(extractDir, "files", "tasks", "7", "i1", "report.json"),
		filepath.Join(extractDir, "files", "tasks", "7", "repos", "demo.git", "HEAD"),
		filepath.Join(extractDir, "files", "transcripts", "exp1-run.jsonl"),
		filepath.Join(extractDir, "files", "spill", "tasks", "7", "big.bin"),
		filepath.Join(extractDir, "files", "tasks", "7", archiveExcludedManifestName),
	} {
		if _, err := os.Stat(mustExist); err != nil {
			t.Fatalf("expected extracted file %s: %v", mustExist, err)
		}
	}
	for _, mustSkip := range []string{
		filepath.Join(extractDir, "files", "tasks", "7", "apks", "target.apk"),
		filepath.Join(extractDir, "files", "tasks", "7", "ios", "target.ipa"),
		filepath.Join(extractDir, "files", "tasks", "7", "repos", "demo.git", "objects"),
		filepath.Join(extractDir, "files", "tasks", "7", "layer_blob_noext"),
	} {
		if _, err := os.Stat(mustSkip); !os.IsNotExist(err) {
			t.Fatalf("excluded entry %s should not exist after extract: %v", mustSkip, err)
		}
	}

	manifestRaw, err := os.ReadFile(filepath.Join(extractDir, "files", "tasks", "7", archiveExcludedManifestName))
	if err != nil {
		t.Fatal(err)
	}
	manifest := string(manifestRaw)
	for _, needle := range []string{"apks/target.apk", "ios/target.ipa", "repos/demo.git/objects/", "layer_blob_noext"} {
		if !strings.Contains(manifest, needle) {
			t.Fatalf("manifest missing %q:\n%s", needle, manifest)
		}
	}

	// Re-archiving a restored workspace that already contains _archive_excluded_files.txt must remain extractable.
	archivePath2 := filepath.Join(tmp, "task-7-2.tar.zst")
	extractDir2 := filepath.Join(tmp, "extracted2")
	if err := os.WriteFile(filepath.Join(extractDir, "files", "tasks", "7", "extra.apk"), []byte("more"), 0o600); err != nil {
		t.Fatal(err)
	}
	_, _, sha2, report2, err := writeTaskArchivePackageWithReport(archivePath2, extractDir, snap, filter)
	if err != nil {
		t.Fatalf("re-archive failed: %v", err)
	}
	if !report2.hasExistingManifest || report2.SkippedFiles != 1 {
		t.Fatalf("unexpected re-archive report: %+v", report2)
	}
	if err := extractTaskArchivePackage(archivePath2, sha2, extractDir2); err != nil {
		t.Fatalf("re-archive extract failed: %v", err)
	}
}
