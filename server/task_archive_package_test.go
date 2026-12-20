package server

import (
	"archive/tar"
	"bytes"
	"crypto/sha256"
	"encoding/json"
	"fmt"
	"math"
	"os"
	"path/filepath"
	"testing"
	"time"

	"github.com/klauspost/compress/zstd"
	"github.com/telagod/safeguard/agent"
	pgdb "github.com/telagod/safeguard/db"
)

func TestTaskArchivePackageFilesRoundTrip(t *testing.T) {
	dataDir := t.TempDir()
	taskID := "42"
	explorationID := int64(73)
	// The task directory packs whole: the main agent's run directory and a worker's.
	taskFile := filepath.Join(dataDir, "tasks", taskID, "main", "uploads", "evidence.txt")
	workerFile := filepath.Join(dataDir, "tasks", taskID, "i7", "notes.txt")
	// The task's command-output spills are packed with it, and those of another task stay.
	spillFile := filepath.Join(agent.TaskSpillDir(dataDir, taskID), "output-1-1.txt")
	unrelatedSpill := filepath.Join(agent.TaskSpillDir(dataDir, "43"), "output-1-2.txt")
	transcriptFile := filepath.Join(dataDir, "transcripts", "exp73-worker-1.jsonl")
	unrelatedTranscript := filepath.Join(dataDir, "transcripts", "exp74-worker-1.jsonl")
	for path, body := range map[string]string{
		taskFile:            "task evidence",
		workerFile:          "worker notes",
		spillFile:           "spilled output",
		unrelatedSpill:      "leave me hot",
		transcriptFile:      "transcript",
		unrelatedTranscript: "leave me hot",
	} {
		if err := os.MkdirAll(filepath.Dir(path), 0o755); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(path, []byte(body), 0o600); err != nil {
			t.Fatal(err)
		}
	}

	stage, err := stageTaskArchiveFiles(dataDir, 1, taskID, explorationID)
	if err != nil {
		t.Fatal(err)
	}
	for _, path := range []string{taskFile, workerFile, spillFile, filepath.Dir(spillFile)} {
		if _, err := os.Stat(path); !os.IsNotExist(err) {
			t.Fatalf("task file %s still hot after staging: %v", path, err)
		}
	}
	if _, err := os.Stat(unrelatedSpill); err != nil {
		t.Fatalf("the spill of another task was staged: %v", err)
	}
	if _, err := os.Stat(transcriptFile); !os.IsNotExist(err) {
		t.Fatalf("task transcript still hot after staging: %v", err)
	}
	if _, err := os.Stat(unrelatedTranscript); err != nil {
		t.Fatalf("unrelated transcript was staged: %v", err)
	}

	archivePath := taskArchivePath(dataDir, 1, taskID)
	streamPath := filepath.Join(stage.payload, filepath.FromSlash(pgdb.TaskArchiveLLMRecordsPath))
	if err := os.MkdirAll(filepath.Dir(streamPath), archiveDirMode); err != nil {
		t.Fatal(err)
	}
	streamBody := []byte("{\"id\":1,\"raw_request\":\"large\"}\n")
	if err := os.WriteFile(streamPath, streamBody, archiveFileMode); err != nil {
		t.Fatal(err)
	}
	snapshot := &pgdb.TaskArchiveSnapshot{
		FormatVersion: pgdb.TaskArchiveFormatVersion, TaskID: 42, ExplorationID: explorationID,
		StreamedTables: map[string]string{"llm_records": pgdb.TaskArchiveLLMRecordsPath},
	}
	original, compressed, checksum, err := writeTaskArchivePackage(archivePath, stage.payload, snapshot)
	if err != nil {
		t.Fatal(err)
	}
	if original == 0 || compressed == 0 || checksum == "" {
		t.Fatalf("invalid package metrics original=%d compressed=%d checksum=%q", original, compressed, checksum)
	}
	if err := stage.commit(); err != nil {
		t.Fatal(err)
	}
	extracted := filepath.Join(dataDir, "restore")
	if err := extractTaskArchivePackage(archivePath, checksum, extracted); err != nil {
		t.Fatal(err)
	}
	if got, err := os.ReadFile(filepath.Join(extracted, filepath.FromSlash(pgdb.TaskArchiveLLMRecordsPath))); err != nil || !bytes.Equal(got, streamBody) {
		t.Fatalf("streamed LLM archive payload=%q err=%v", got, err)
	}
	// The package holds the run directories under files/tasks/<id>/.
	for _, rel := range []string{filepath.Join("main", "uploads", "evidence.txt"), filepath.Join("i7", "notes.txt")} {
		if _, err := os.Stat(filepath.Join(extracted, "files", "tasks", taskID, rel)); err != nil {
			t.Fatalf("package entry files/tasks/%s/%s: %v", taskID, rel, err)
		}
	}
	installed, err := installTaskArchiveFiles(dataDir, extracted, taskID, 1, ExecPrivilege{})
	if err != nil {
		t.Fatal(err)
	}
	if err := installed.commit(); err != nil {
		t.Fatal(err)
	}
	for path, want := range map[string]string{taskFile: "task evidence", workerFile: "worker notes", spillFile: "spilled output", transcriptFile: "transcript"} {
		got, err := os.ReadFile(path)
		if err != nil || string(got) != want {
			t.Fatalf("restored %s = %q, %v; want %q", path, got, err, want)
		}
	}
	if err := extractTaskArchivePackage(archivePath, "deadbeef", filepath.Join(dataDir, "bad-checksum")); err == nil {
		t.Fatal("checksum mismatch was accepted")
	}
}

func TestTaskArchivePackageRestoreLimits(t *testing.T) {
	dataDir := t.TempDir()
	note := filepath.Join(dataDir, "tasks", "42", "note.txt")
	if err := os.MkdirAll(filepath.Dir(note), archiveDirMode); err != nil {
		t.Fatal(err)
	}
	const body = "keep this note"
	if err := os.WriteFile(note, []byte(body), archiveFileMode); err != nil {
		t.Fatal(err)
	}
	stage, err := stageTaskArchiveFiles(dataDir, 1, "42", 73)
	if err != nil {
		t.Fatal(err)
	}
	snapshot := &pgdb.TaskArchiveSnapshot{FormatVersion: pgdb.TaskArchiveFormatVersion, TaskID: 42}
	manifest, err := json.Marshal(snapshot)
	if err != nil {
		t.Fatal(err)
	}
	// files/, tasks/, 42/, note.txt and manifest.json (including Encoder's newline).
	const entries = 5
	size := int64(len(body) + len(manifest) + 1)
	path := taskArchivePath(dataDir, 1, "42")
	for _, tc := range []struct {
		name   string
		budget taskArchiveBudget
	}{
		{"one entry over", taskArchiveBudget{entriesLeft: entries - 1, bytesLeft: size}},
		{"one byte over", taskArchiveBudget{entriesLeft: entries, bytesLeft: size - 1}},
	} {
		t.Run(tc.name, func(t *testing.T) {
			_, _, _, _, err := packTaskArchiveWithBudget(path, stage.payload, snapshot, nil, nil, tc.budget)
			if err == nil || err.Error() != "task archive exceeds extraction safety limits" {
				t.Fatalf("expected archive limit error, got %v", err)
			}
			for _, output := range []string{path, path + ".partial"} {
				if _, err := os.Stat(output); !os.IsNotExist(err) {
					t.Fatalf("expected no package at %s, got %v", output, err)
				}
			}
		})
	}
	// The same staged payload must still be usable at both exact limits.
	exact := taskArchiveBudget{entriesLeft: entries, bytesLeft: size}
	original, _, checksum, _, err := packTaskArchiveWithBudget(path, stage.payload, snapshot, nil, nil, exact)
	if err != nil || original != size {
		t.Fatalf("packing at exact limits: size=%d, want %d, err=%v", original, size, err)
	}
	if err := extractTaskArchivePackage(path, checksum, filepath.Join(dataDir, "restore")); err != nil {
		t.Fatalf("restore at exact limits: %v", err)
	}
	if err := stage.rollback(); err != nil {
		t.Fatal(err)
	}
	if got, err := os.ReadFile(note); err != nil || string(got) != body {
		t.Fatalf("note after rollback = %q, %v", got, err)
	}
}

func TestTaskArchiveBudget(t *testing.T) {
	budget := newTaskArchiveBudget()
	if err := budget.consume(1); err != nil {
		t.Fatal(err)
	}
	for _, size := range []int64{-1, math.MaxInt64, maxArchiveBytes} {
		if err := budget.consume(size); err == nil {
			t.Fatalf("accepted size %d after one byte", size)
		}
	}
	if err := budget.consume(maxArchiveBytes - 1); err != nil {
		t.Fatalf("exact byte limit: %v", err)
	}
	if err := budget.consume(0); err != nil {
		t.Fatalf("empty entry at byte limit: %v", err)
	}
}

func TestTaskArchivePackageSkipsSymlink(t *testing.T) {
	dataDir := t.TempDir()
	payload := filepath.Join(dataDir, "payload")
	if err := os.MkdirAll(payload, archiveDirMode); err != nil {
		t.Fatal(err)
	}
	regular := filepath.Join(payload, "keep.txt")
	if err := os.WriteFile(regular, []byte("keep me"), archiveFileMode); err != nil {
		t.Fatal(err)
	}
	// A symlink appearing in the working directory should be skipped instead of failing the whole archive.
	if err := os.Symlink(regular, filepath.Join(payload, "link.txt")); err != nil {
		t.Skipf("symlink unsupported on this platform: %v", err)
	}

	archivePath := filepath.Join(dataDir, "archive.tar.zst")
	snapshot := &pgdb.TaskArchiveSnapshot{FormatVersion: pgdb.TaskArchiveFormatVersion, TaskID: 42}
	_, _, checksum, err := writeTaskArchivePackage(archivePath, payload, snapshot)
	if err != nil {
		t.Fatalf("archive should skip symlink, not fail: %v", err)
	}
	extracted := filepath.Join(dataDir, "restore")
	if err := extractTaskArchivePackage(archivePath, checksum, extracted); err != nil {
		t.Fatal(err)
	}
	if got, err := os.ReadFile(filepath.Join(extracted, "keep.txt")); err != nil || string(got) != "keep me" {
		t.Fatalf("regular file not archived: got=%q err=%v", got, err)
	}
	if _, err := os.Lstat(filepath.Join(extracted, "link.txt")); !os.IsNotExist(err) {
		t.Fatalf("symlink should have been skipped, but link.txt exists: %v", err)
	}
}

func TestTaskArchiveStageJournalRollsBackInterruptedMoves(t *testing.T) {
	dataDir := t.TempDir()
	taskFile := filepath.Join(dataDir, "tasks", "42", "main", "evidence.txt")
	transcriptFile := filepath.Join(dataDir, "transcripts", "exp73-worker.jsonl")
	for _, path := range []string{taskFile, transcriptFile} {
		if err := os.MkdirAll(filepath.Dir(path), 0o755); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(path, []byte(path), 0o600); err != nil {
			t.Fatal(err)
		}
	}
	stage, err := stageTaskArchiveFiles(dataDir, 9, "42", 73)
	if err != nil {
		t.Fatal(err)
	}
	raw, err := os.ReadFile(filepath.Join(stage.root, "journal.json"))
	if err != nil {
		t.Fatal(err)
	}
	var journal archiveStageJournal
	if err := json.Unmarshal(raw, &journal); err != nil {
		t.Fatal(err)
	}
	if len(journal.Moves) != 2 {
		t.Fatalf("journal moves=%d, want 2", len(journal.Moves))
	}
	recovered := &taskArchiveFileStage{root: stage.root, payload: stage.payload, journal: journal}
	if err := recovered.rollback(); err != nil {
		t.Fatal(err)
	}
	for _, path := range []string{taskFile, transcriptFile} {
		if _, err := os.Stat(path); err != nil {
			t.Fatalf("interrupted archive did not restore %s: %v", path, err)
		}
	}
}

func TestTaskArchiveRestoreJournalRollsBackInterruptedInstall(t *testing.T) {
	dataDir := t.TempDir()
	extracted := filepath.Join(dataDir, "archives", "tasks", ".restore", "11-test")
	source := filepath.Join(extracted, "files", "tasks", "42", "main", "evidence.txt")
	if err := os.MkdirAll(filepath.Dir(source), 0o700); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(source, []byte("evidence"), 0o600); err != nil {
		t.Fatal(err)
	}
	_, err := installTaskArchiveFiles(dataDir, extracted, "42", 11, ExecPrivilege{})
	if err != nil {
		t.Fatal(err)
	}
	target := filepath.Join(dataDir, "tasks", "42", "main", "evidence.txt")
	if _, err := os.Stat(target); err != nil {
		t.Fatal(err)
	}
	raw, err := os.ReadFile(filepath.Join(extracted, "restore-journal.json"))
	if err != nil {
		t.Fatal(err)
	}
	var journal archiveRestoreJournal
	if err := json.Unmarshal(raw, &journal); err != nil {
		t.Fatal(err)
	}
	if journal.ArchiveID != 11 || len(journal.Moves) != 1 {
		t.Fatalf("unexpected restore journal: %+v", journal)
	}
	recovered := &taskArchiveRestoreFiles{extracted: extracted, moves: journal.Moves}
	if err := recovered.rollback(); err != nil {
		t.Fatal(err)
	}
	if _, err := os.Stat(target); !os.IsNotExist(err) {
		t.Fatalf("hot destination remains after restore rollback: %v", err)
	}
	if got, err := os.ReadFile(source); err != nil || string(got) != "evidence" {
		t.Fatalf("restore source=%q err=%v", got, err)
	}
}

func TestTaskArchiveDeletePackageCanResumeFromStagedPath(t *testing.T) {
	dataDir := t.TempDir()
	archivePath := taskArchivePath(dataDir, 21, "42")
	if err := os.MkdirAll(filepath.Dir(archivePath), archiveDirMode); err != nil {
		t.Fatal(err)
	}
	staged := archivePath + ".deleting-21"
	if err := os.WriteFile(staged, []byte("archive"), archiveFileMode); err != nil {
		t.Fatal(err)
	}
	got, moved, err := stageTaskArchivePackageDelete(archivePath, 21)
	if err != nil || !moved || got != staged {
		t.Fatalf("resume staged package path=%q moved=%v err=%v", got, moved, err)
	}
}

func TestTaskArchiveLegacyRegularHeader(t *testing.T) {
	const name = "evidence/legacy.txt"
	data := []byte("archived contents\n")
	var raw bytes.Buffer
	tw := tar.NewWriter(&raw)
	if err := tw.WriteHeader(&tar.Header{Name: name, Typeflag: tar.TypeReg, Size: int64(len(data)), Mode: 0o600}); err != nil {
		t.Fatal(err)
	}
	if _, err := tw.Write(data); err != nil {
		t.Fatal(err)
	}
	if err := tw.Close(); err != nil {
		t.Fatal(err)
	}

	// The tar writer normalizes an old-style regular file to '0'. Put
	// the legacy NUL back on the wire, then recompute the header checksum.
	header := raw.Bytes()[:512]
	header[156] = 0
	copy(header[148:156], "        ")
	sum := 0
	for _, b := range header {
		sum += int(b)
	}
	copy(header[148:156], fmt.Sprintf("%06o\x00 ", sum))
	enc, err := zstd.NewWriter(nil)
	if err != nil {
		t.Fatal(err)
	}
	defer enc.Close()
	archive := enc.EncodeAll(raw.Bytes(), nil)
	dir := t.TempDir()
	path := filepath.Join(dir, "legacy.tar.zst")
	if err := os.WriteFile(path, archive, 0o600); err != nil {
		t.Fatal(err)
	}
	digest := fmt.Sprintf("%x", sha256.Sum256(archive))
	required := map[string]string{name: fmt.Sprintf("%x", sha256.Sum256(data))}
	if err := readTaskArchivePackage(path, digest, "", required); err != nil {
		t.Fatalf("verify legacy entry: %v", err)
	}
	if len(required) != 0 {
		t.Fatal("legacy entry was skipped during verification")
	}
	// A cleanup retry should verify the package without making a second
	// copy of the evidence stream.
	file, err := os.Open(path)
	if err != nil {
		t.Fatal(err)
	}
	defer file.Close()
	review := filepath.Join(dir, "review")
	if err := readArchivePayload(file, digest, review, nil, nil, true); err != nil {
		t.Fatalf("review legacy package: %v", err)
	}
	if _, err := os.Stat(filepath.Join(review, name)); !os.IsNotExist(err) {
		t.Fatalf("unexpected evidence copy in review directory: %v", err)
	}
	dest := filepath.Join(dir, "restored")
	if err := extractTaskArchivePackage(path, digest, dest); err != nil {
		t.Fatal(err)
	}
	if got, err := os.ReadFile(filepath.Join(dest, name)); err != nil || !bytes.Equal(got, data) {
		t.Fatalf("legacy file mismatched after extraction: %v", err)
	}
}

func TestTaskArchivePackageRejectsTraversal(t *testing.T) {
	var compressed bytes.Buffer
	encoder, err := zstd.NewWriter(&compressed)
	if err != nil {
		t.Fatal(err)
	}
	tw := tar.NewWriter(encoder)
	content := []byte("escape")
	if err := tw.WriteHeader(&tar.Header{Name: "../escape.txt", Mode: 0o600, Size: int64(len(content))}); err != nil {
		t.Fatal(err)
	}
	if _, err := tw.Write(content); err != nil {
		t.Fatal(err)
	}
	if err := tw.Close(); err != nil {
		t.Fatal(err)
	}
	if err := encoder.Close(); err != nil {
		t.Fatal(err)
	}
	path := filepath.Join(t.TempDir(), "malicious.tar.zst")
	if err := os.WriteFile(path, compressed.Bytes(), 0o600); err != nil {
		t.Fatal(err)
	}
	root := t.TempDir()
	if err := extractTaskArchivePackage(path, "", root); err == nil {
		t.Fatal("path traversal archive was accepted")
	}
	if _, err := os.Stat(filepath.Join(filepath.Dir(root), "escape.txt")); !os.IsNotExist(err) {
		t.Fatalf("traversal wrote outside destination: %v", err)
	}
}

func TestArchiveGeneratedEntriesShareRestoreLimits(t *testing.T) {
	report := &customArchiveSkipReport{TaskID: "42", SkippedFiles: 1}
	var records archiveRecords
	defer records.Close()
	if _, err := records.Write([]byte("[]")); err != nil {
		t.Fatal(err)
	}
	if err := records.seal(); err != nil {
		t.Fatal(err)
	}
	var buf bytes.Buffer
	tw := &budgetedArchiveWriter{Writer: tar.NewWriter(&buf), budget: taskArchiveBudget{entriesLeft: 1, bytesLeft: 2}}
	if _, err := report.WriteManifestToTar(tw); err == nil {
		t.Fatal("oversized exclusion report bypassed the byte cap")
	}
	if tw.budget.entriesLeft != 1 || tw.budget.bytesLeft != 2 || buf.Len() != 0 {
		t.Fatal("rejection consumed budget or wrote a partial header")
	}
	if err := records.appendTo(tw, time.Unix(0, 0)); err != nil {
		t.Fatal(err)
	}
	if tw.budget.entriesLeft != 0 || tw.budget.bytesLeft != 0 {
		t.Fatalf("model history not charged %+v", tw.budget)
	}
	tw.budget.bytesLeft = 1 << 20
	if _, err := report.WriteManifestToTar(tw); err == nil {
		t.Fatal("generated report bypassed the entry count cap")
	}
	if err := tw.Close(); err != nil {
		t.Fatal(err)
	}
}
