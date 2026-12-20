package server

import (
	"archive/tar"
	"bytes"
	"crypto/sha256"
	"encoding/hex"
	"fmt"
	"io"
	"math/rand"
	"os"
	"path/filepath"
	"testing"

	pgdb "github.com/telagod/safeguard/db"
)

func TestTaskArchiveRecordStaging(t *testing.T) {
	for _, n := range []int{0, 1, inlineArchiveRecords, inlineArchiveRecords + 1, 4 << 20} {
		t.Run(fmt.Sprint(n), func(t *testing.T) {
			dir := t.TempDir()
			payload := filepath.Join(dir, "payload")
			if err := os.Mkdir(payload, 0700); err != nil {
				t.Fatal(err)
			}
			records := &archiveRecords{dir: dir}
			t.Cleanup(func() { _ = records.Close() })
			row := []byte("{\"request_body\":\"原始明文\\n<>\"}\n")
			data := bytes.Repeat(row, n/len(row)+1)[:n]
			for off := 0; off < n; {
				end := min(n, off+3187)
				written, err := records.Write(data[off:end])
				if err != nil || written != end-off {
					t.Fatalf("short write %d %v", written, err)
				}
				off = end
			}
			if err := records.seal(); err != nil {
				t.Fatal(err)
			}
			if _, err := records.Write(row); err == nil {
				t.Fatal("accepted late bytes")
			}
			if (records.file == nil) != (n <= inlineArchiveRecords) {
				t.Fatalf("wrong staging for %d bytes", n)
			}
			path := ""
			if records.file != nil {
				path = records.file.Name()
				fi, err := records.file.Stat()
				if err != nil || fi.Size() >= int64(n)/2 || fi.Mode().Perm()&0077 != 0 {
					t.Fatal("large history not staged privately and compactly", err)
				}
			}
			snapshot := &pgdb.TaskArchiveSnapshot{FormatVersion: pgdb.TaskArchiveHistoryVersion, StreamedTables: map[string]string{"llm_records": pgdb.TaskArchiveLLMRecordsPath}}
			pkg := filepath.Join(dir, "fixture.tar.zst")
			_, _, digest, _, err := packTaskArchive(pkg, payload, snapshot, nil, records)
			if err != nil {
				t.Fatal(err)
			}
			if err := records.Close(); err != nil {
				t.Fatal(err)
			}
			if path != "" {
				if _, err := os.Stat(path); !os.IsNotExist(err) {
					t.Fatal("temporary record history survived")
				}
			}
			original := sha256.Sum256(data)
			if err := verifyTaskArchivePackage(pkg, digest, snapshot, original[:], nil, nil); err != nil {
				t.Fatal(err)
			}
			original[0] ^= 1
			if err := verifyTaskArchivePackage(pkg, digest, snapshot, original[:], nil, nil); err == nil {
				t.Fatal("accepted altered history")
			}
			dst := filepath.Join(dir, "out")
			if err := extractTaskArchivePackage(pkg, digest, dst); err != nil {
				t.Fatal(err)
			}
			got, err := os.ReadFile(filepath.Join(dst, pgdb.TaskArchiveLLMRecordsPath))
			if err != nil || !bytes.Equal(data, got) {
				t.Fatal("history did not round trip byte-for-byte", err)
			}
		})
	}
}

func TestTaskArchiveRecordSpoolFailsClosed(t *testing.T) {
	root := t.TempDir()
	s := &archiveRecords{dir: root}
	t.Cleanup(func() { _ = s.Close() })
	if err := s.appendTo(tar.NewWriter(io.Discard), pgdb.TaskArchiveSnapshot{}.CreatedAt); err == nil {
		t.Fatal("unsealed history accepted")
	}
	if _, err := s.Write(bytes.Repeat([]byte("a"), inlineArchiveRecords+1)); err != nil {
		t.Fatal(err)
	}
	if err := s.seal(); err != nil {
		t.Fatal(err)
	}
	if err := s.file.Truncate(9); err != nil {
		t.Fatal(err)
	}
	payload := filepath.Join(root, "payload")
	if err := os.Mkdir(payload, 0700); err != nil {
		t.Fatal(err)
	}
	snapshot := &pgdb.TaskArchiveSnapshot{FormatVersion: pgdb.TaskArchiveHistoryVersion, StreamedTables: map[string]string{"llm_records": pgdb.TaskArchiveLLMRecordsPath}}
	pkg := filepath.Join(root, "fixture.tar.zst")
	if _, _, _, _, err := packTaskArchive(pkg, payload, snapshot, nil, s); err == nil {
		t.Fatal("truncated records accepted")
	}
	for _, p := range []string{pkg, pkg + ".partial"} {
		if _, err := os.Stat(p); !os.IsNotExist(err) {
			t.Fatal("partial package leaked")
		}
	}
	name := filepath.Join(payload, pgdb.TaskArchiveLLMRecordsPath)
	if err := os.MkdirAll(filepath.Dir(name), 0700); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(name, []byte("duplicate"), 0600); err != nil {
		t.Fatal(err)
	}
	empty := &archiveRecords{dir: root}
	if err := empty.seal(); err != nil {
		t.Fatal(err)
	}
	if _, _, _, _, err := packTaskArchive(pkg, payload, snapshot, nil, empty); err == nil {
		t.Fatal("duplicate model record sources accepted")
	}
}

func TestTaskArchivePairedBodiesRemainIndependent(t *testing.T) {
	root := t.TempDir()
	dir := filepath.Join(root, "payload")
	write := func(name string, v []byte) {
		p := filepath.Join(dir, name)
		if err := os.MkdirAll(filepath.Dir(p), 0700); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(p, v, 0600); err != nil {
			t.Fatal(err)
		}
	}
	rng := rand.New(rand.NewSource(116))
	expected := map[string]string{}
	for range 12 {
		data := make([]byte, 512<<10)
		_, _ = rng.Read(data)
		hash := sha256.Sum256(data)
		h := hex.EncodeToString(hash[:])
		for _, name := range []string{"traffic/blobs/" + h + ".bin", "evidence/blobs/" + h[:2] + "/" + h + ".bin"} {
			write(name, data)
			expected[name] = h
		}
	}
	pkg := filepath.Join(root, "fixture.tar.zst")
	original, packed, digest, _, err := writeTaskArchivePackageWithReport(pkg, dir, &pgdb.TaskArchiveSnapshot{TaskID: 1}, nil)
	if err != nil {
		t.Fatal(err)
	}
	if packed > original*3/4 {
		t.Fatalf("matching bodies not compressed together %d/%d", packed, original)
	}
	dst := filepath.Join(root, "restore")
	if err := extractTaskArchivePackage(pkg, digest, dst); err != nil {
		t.Fatal(err)
	}
	for name, h := range expected {
		got, err := os.ReadFile(filepath.Join(dst, name))
		if err != nil || fmt.Sprintf("%x", sha256.Sum256(got)) != h {
			t.Fatalf("missing or altered %s: %v", name, err)
		}
	}
}
