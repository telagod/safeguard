package server

import (
	"archive/tar"
	"bytes"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"math/rand"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/klauspost/compress/zstd"
	pgdb "github.com/telagod/safeguard/db"
)

func TestTaskArchiveJournalReplacementFailurePreservesLastCommit(t *testing.T) {
	dir := t.TempDir()
	journal := filepath.Join(dir, "journal.json")
	if err := writeArchiveJournal(journal, archiveStageJournal{ArchiveID: 17, TaskID: "8"}); err != nil {
		t.Fatal(err)
	}
	if err := writeArchiveJournal(journal, make(chan bool)); err == nil {
		t.Fatal("unexpected encoding success")
	}
	var got archiveStageJournal
	raw, err := os.ReadFile(journal)
	if err != nil || json.Unmarshal(raw, &got) != nil || got.ArchiveID != 17 || got.TaskID != "8" {
		t.Fatal("committed journal changed", err)
	}
	if items, err := os.ReadDir(dir); err != nil || len(items) != 1 {
		t.Fatal("temporary journal left behind", err)
	}
	if err := writeArchiveJournal(journal, archiveStageJournal{ArchiveID: 19, TaskID: "9"}); err != nil {
		t.Fatal(err)
	}
	raw, err = os.ReadFile(journal)
	if err != nil || json.Unmarshal(raw, &got) != nil || got.ArchiveID != 19 {
		t.Fatal("new journal not published", err)
	}
}

func TestTaskArchiveDocumentRejectsLinksAndSubstitutedParents(t *testing.T) {
	payload, outside := t.TempDir(), t.TempDir()
	name := filepath.Join(outside, "original")
	if err := os.WriteFile(name, []byte("unchanged"), 0600); err != nil {
		t.Fatal(err)
	}
	if err := os.Symlink(name, filepath.Join(payload, "manifest.json")); err != nil {
		t.Skip("links unavailable")
	}
	snapshot := &pgdb.TaskArchiveSnapshot{TaskID: 8, FormatVersion: pgdb.TaskArchiveHistoryVersion}
	bundle := filepath.Join(t.TempDir(), "fixture.tar.zst")
	if _, _, _, _, err := writeTaskArchivePackageWithReport(bundle, payload, snapshot, nil); !errors.Is(err, errPathEscape) {
		t.Fatal("replaced untrusted manifest", err)
	}
	if raw, err := os.ReadFile(name); err != nil || string(raw) != "unchanged" {
		t.Fatal("background document changed", err)
	}
	valid := t.TempDir()
	if err := os.Mkdir(filepath.Join(valid, "files"), 0700); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(valid, "files", "note"), []byte("fixture"), 0600); err != nil {
		t.Fatal(err)
	}
	_, _, sum, _, err := writeTaskArchivePackageWithReport(bundle, valid, snapshot, nil)
	if err != nil {
		t.Fatal(err)
	}
	restore := t.TempDir()
	if err := os.Symlink(outside, filepath.Join(restore, "files")); err != nil {
		t.Fatal(err)
	}
	if err := extractTaskArchivePackage(bundle, sum, restore); err == nil {
		t.Fatal("restored under symbolic parent")
	}
	if _, err := os.Lstat(filepath.Join(outside, "note")); !os.IsNotExist(err) {
		t.Fatal("unexpected write", err)
	}
	if err := verifyTaskArchivePackage(bundle, strings.Repeat("0", 64), snapshot, nil, nil, nil); err == nil || !strings.Contains(err.Error(), "checksum") {
		t.Fatal("verification ignored compressed checksum", err)
	}
}

func TestTaskArchiveEndOfStreamAndPadding(t *testing.T) {
	for _, sample := range []struct {
		name             string
		extra            []byte
		truncate, accept bool
	}{
		{"compat", make([]byte, 4096), false, true},
		{"truncated", nil, true, false},
		{"tail", []byte("second payload"), false, false},
		{"too_long", make([]byte, (1<<20)+1), false, false},
	} {
		t.Run(sample.name, func(t *testing.T) {
			var data bytes.Buffer
			w, err := zstd.NewWriter(&data, zstd.WithEncoderCRC(true))
			if err != nil {
				t.Fatal(err)
			}
			tw := tar.NewWriter(w)
			if err := tw.Close(); err != nil {
				t.Fatal(err)
			}
			if _, err := w.Write(sample.extra); err != nil {
				t.Fatal(err)
			}
			if err := w.Close(); err != nil {
				t.Fatal(err)
			}
			raw := data.Bytes()
			if sample.truncate {
				raw = raw[:len(raw)-1]
			}
			file := filepath.Join(t.TempDir(), "fixture.tar.zst")
			if err := os.WriteFile(file, raw, 0600); err != nil {
				t.Fatal(err)
			}
			hash := fmt.Sprintf("%x", sha256.Sum256(raw))
			err = readTaskArchivePackage(file, hash, "", map[string]string{})
			if (err == nil) != sample.accept {
				t.Fatalf("accept=%t: %v", sample.accept, err)
			}
		})
	}
}

func BenchmarkTaskArchivePairedBodies(b *testing.B) {
	dir := b.TempDir()
	stage := filepath.Join(dir, "payload")
	target := filepath.Join(dir, "fixture.tar.zst")
	rng := rand.New(rand.NewSource(116))
	data := make([]byte, 512<<10)
	for range 24 {
		_, _ = rng.Read(data)
		sum := sha256.Sum256(data)
		hash := hex.EncodeToString(sum[:])
		for _, path := range []string{"traffic/blobs/" + hash + ".bin", "evidence/blobs/" + hash[:2] + "/" + hash + ".bin"} {
			f := filepath.Join(stage, path)
			if err := os.MkdirAll(filepath.Dir(f), 0700); err != nil {
				b.Fatal(err)
			}
			if err := os.WriteFile(f, data, 0600); err != nil {
				b.Fatal(err)
			}
		}
	}
	snapshot := &pgdb.TaskArchiveSnapshot{FormatVersion: pgdb.TaskArchiveHistoryVersion, TaskID: 9, ExplorationID: 99}
	var raw, packed int64
	var checksum string
	var err error
	b.ReportAllocs()
	for b.Loop() {
		raw, packed, checksum, _, err = writeTaskArchivePackageWithReport(target, stage, snapshot, nil)
		if err != nil {
			b.Fatal(err)
		}
	}
	b.ReportMetric(float64(raw), "raw-B")
	b.ReportMetric(float64(packed), "packed-B")
	if err := extractTaskArchivePackage(target, checksum, filepath.Join(dir, "readback")); err != nil {
		b.Fatal(err)
	}
}

func TestTaskArchivePublicationFailureCleansPublishedName(t *testing.T) {
	path := filepath.Join(t.TempDir(), "bundle.tar.zst")
	p, err := beginArchivePublication(path)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := p.file.WriteString("data"); err != nil {
		t.Fatal(err)
	}
	lost := errors.New("directory sync failed")
	if _, err := p.publish(path, func(name string) error {
		if name != filepath.Dir(path) {
			t.Fatalf("wrong parent %s", name)
		}
		if info, err := os.Lstat(path); err != nil || info.Size() != 4 {
			t.Fatal("failure did not follow publication", err)
		}
		return lost
	}); !errors.Is(err, lost) {
		t.Fatalf("ignored a failed directory sync: %v", err)
	}
	if err := p.abort(); err != nil {
		t.Fatal(err)
	}
	for _, f := range []string{path, path + ".partial"} {
		if _, err := os.Lstat(f); !os.IsNotExist(err) {
			t.Fatalf("leftover %s: %v", f, err)
		}
	}
}

func TestTaskArchivePublicationReplacedFileKeepsJournal(t *testing.T) {
	dir := t.TempDir()
	path := taskArchivePath(dir, 333, "17")
	source := filepath.Join(dir, "tasks", "17", "fixture")
	mustWriteFile(t, source, "original")
	stage, err := stageTaskArchiveFiles(dir, 333, "17", 51)
	if err != nil {
		t.Fatal(err)
	}
	p, err := beginArchivePublication(path)
	if err != nil {
		t.Fatal(err)
	}
	lost := errors.New("cannot confirm rename")
	_, err = p.publish(path, func(string) error {
		if err := os.Rename(path, path+".moved"); err != nil {
			t.Fatal(err)
		}
		mustWriteFile(t, path, "other")
		return lost
	})
	if !errors.Is(err, lost) {
		t.Fatal(err)
	}
	cleanup := p.abort()
	if !errors.Is(cleanup, errArchiveCleanupPending) || !errors.Is(cleanup, errPathEscape) {
		t.Fatalf("identity change ignored: %v", cleanup)
	}
	if err := stage.rollbackPublication(cleanup); !errors.Is(err, errArchiveCleanupPending) {
		t.Fatalf("cleared hold on cleanup failure: %v", err)
	}
	if _, err := os.Stat(filepath.Join(stage.root, "journal.json")); err != nil {
		t.Fatal("lost recovery journal", err)
	}
	for file, want := range map[string]string{path: "other", source: "original"} {
		if data, err := os.ReadFile(file); err != nil || string(data) != want {
			t.Fatalf("%s not retained: %v", file, err)
		}
	}
}

func TestTaskArchivePublicationSurfacesPartialCleanupFailure(t *testing.T) {
	path := filepath.Join(t.TempDir(), "bundle")
	mustWriteFile(t, filepath.Join(path+".partial", "other"), "not a package")
	if _, err := beginArchivePublication(path); !errors.Is(err, errArchiveCleanupPending) {
		t.Fatal("discarded partial cleanup error", err)
	}
}

func TestTaskArchiveRestoreKeepsJournalForIncompleteInstall(t *testing.T) {
	for _, change := range []string{"missing", "shorter", "renamed", "missing_directory"} {
		t.Run(change, func(t *testing.T) {
			data := t.TempDir()
			extracted := filepath.Join(taskArchiveRoot(data), ".restore", "56-test")
			mustWriteFile(t, filepath.Join(extracted, "files", "tasks", "2", "main", "record.txt"), "fixture")
			stage, err := installTaskArchiveFiles(data, extracted, "2", 56, ExecPrivilege{})
			if err != nil {
				t.Fatal(err)
			}
			journal := filepath.Join(extracted, "restore-journal.json")
			raw, err := os.ReadFile(journal)
			var saved archiveRestoreJournal
			if err != nil || json.Unmarshal(raw, &saved) != nil || len(saved.Moves) != 1 || saved.Moves[0].LayoutSHA256 == "" {
				t.Fatal("missing layout receipt", err)
			}
			name := filepath.Join(data, "tasks", "2", "main", "record.txt")
			switch change {
			case "missing":
				err = os.Remove(name)
			case "renamed":
				err = os.Rename(name, name+".other")
			case "shorter":
				err = os.Truncate(name, 1)
			case "missing_directory":
				err = os.RemoveAll(filepath.Join(data, "tasks", "2"))
			}
			if err != nil {
				t.Fatal(err)
			}
			for _, s := range []*taskArchiveRestoreFiles{stage, {extracted: extracted, moves: saved.Moves}} {
				if err := s.commit(); err == nil {
					t.Fatal("consumed incomplete install")
				}
				if _, err := os.Stat(journal); err != nil {
					t.Fatal("journal lost", err)
				}
			}
			if change == "renamed" {
				if err := os.Remove(name + ".other"); err != nil {
					t.Fatal(err)
				}
			}
			mustWriteFile(t, name, "fixture")
			if err := stage.commit(); err != nil {
				t.Fatalf("retry after repair failed: %v", err)
			}
		})
	}
}

func TestTaskArchiveManifestLimitAppliesBeforeRestoreOrPublication(t *testing.T) {
	payload := t.TempDir()
	path := filepath.Join(t.TempDir(), "bundle.tar.zst")
	rows := json.RawMessage(`[{"id":9223372036854775807,"body":"` + strings.Repeat("a", 600<<10) + `"}]`)
	snapshot := &pgdb.TaskArchiveSnapshot{
		TaskID: 77, ExplorationID: 8, FormatVersion: pgdb.TaskArchiveHistoryVersion,
		Tables:     map[string]json.RawMessage{"rows": rows, "<copy>": rows},
		DataCounts: map[string]int64{"rows": 1, "<copy>": 1},
	}
	t.Setenv("SAFEGUARD_ARCHIVE_MANIFEST_MIB", "2")
	_, _, sum, _, err := writeTaskArchivePackageWithReport(path, payload, snapshot, nil)
	if err != nil {
		t.Fatal(err)
	}
	if err := verifyTaskArchivePackage(path, sum, snapshot, nil, nil, nil); err != nil {
		t.Fatal(err)
	}
	t.Setenv("SAFEGUARD_ARCHIVE_MANIFEST_MIB", "1")
	target := t.TempDir()
	if err := extractTaskArchivePackage(path, sum, target); !errors.Is(err, pgdb.ErrArchiveManifestSize) {
		t.Fatal("oversize restore", err)
	}
	if _, err := os.Stat(filepath.Join(target, "manifest.json")); !os.IsNotExist(err) {
		t.Fatal("oversize manifest installed", err)
	}
	var restored pgdb.TaskArchiveSnapshot
	if err := readArchiveMetadata(payload, &restored); !errors.Is(err, pgdb.ErrArchiveManifestSize) {
		t.Fatal("oversize file was decoded", err)
	}
	if _, _, _, _, err := writeTaskArchivePackageWithReport(path, payload, snapshot, nil); !errors.Is(err, pgdb.ErrArchiveManifestSize) {
		t.Fatal("published oversize manifest", err)
	}
	t.Setenv("SAFEGUARD_ARCHIVE_MANIFEST_MIB", "2")
	if err := extractTaskArchivePackage(path, sum, target); err != nil {
		t.Fatal("prior package was damaged", err)
	}
	if err := readArchiveMetadata(target, &restored); err != nil {
		t.Fatal(err)
	}
	if len(restored.Tables) != 2 || !bytes.Equal(restored.Tables["<copy>"], rows) || restored.TaskID != 77 || restored.DataCounts["rows"] != 1 {
		t.Fatal("incorrect metadata after retry")
	}
}

func TestTaskArchiveManifestRejectsMalformedTable(t *testing.T) {
	snapshot := &pgdb.TaskArchiveSnapshot{Tables: map[string]json.RawMessage{"bad": json.RawMessage("[]true")}}
	if err := writeArchiveMetadata(&bytes.Buffer{}, snapshot); !errors.Is(err, pgdb.ErrTaskArchiveFormatMismatch) {
		t.Fatal("wrote invalid JSON", err)
	}
}
