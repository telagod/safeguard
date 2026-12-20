package evidence

import (
	"bytes"
	"crypto/sha256"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/telagod/safeguard/db"
)

func TestEvidenceCopyAndReuseValidatesEveryDistinctBody(t *testing.T) {
	s := New(nil, nil, t.TempDir())
	body := bytes.Repeat([]byte("plain record\n"), 100)
	n := int64(len(body))
	hash := fmt.Sprintf("%x", sha256.Sum256(body))
	if _, err := s.writeBody(bytes.NewReader(body), n, hash); err != nil {
		t.Fatal(err)
	}
	for _, bad := range [][]byte{bytes.Repeat([]byte("b"), len(body)), body[:1], append(bytes.Clone(body), '!')} {
		if _, err := s.writeBody(bytes.NewReader(bad), n, hash); err == nil {
			t.Fatal("reused a hash without verifying the new data")
		}
	}
	snap := db.TrafficEvidenceSnapshot{ReqHash: hash, RespHash: hash, ReqLen: n, RespLen: n}
	dest := t.TempDir()
	if err := s.copySnapshots([]db.TrafficEvidenceSnapshot{snap, snap}, dest); err != nil {
		t.Fatal(err)
	}
	other := snap
	other.RespLen++
	if err := s.copySnapshots([]db.TrafficEvidenceSnapshot{snap, other}, dest); err == nil {
		t.Fatal("accepted contradictory lengths")
	}
	src, _ := hashPath(s.Dir, hash)
	dst, _ := hashPath(dest, hash)
	srcInfo, err := os.Stat(src)
	if err != nil {
		t.Fatal(err)
	}
	dstInfo, err := os.Stat(dst)
	if err != nil || os.SameFile(srcInfo, dstInfo) {
		t.Fatal("snapshot did not own its copy", err)
	}
	file, length, err := s.OpenBody(snap, "request")
	if err != nil {
		t.Fatal(err)
	}
	got, err := io.ReadAll(file)
	file.Close()
	if err != nil || length != n || !bytes.Equal(got, body) {
		t.Fatal("verified descriptor not rewound")
	}
	if err := os.WriteFile(src, bytes.Repeat([]byte{'x'}, len(body)), 0600); err != nil {
		t.Fatal(err)
	}
	for _, target := range []string{dest, t.TempDir()} {
		if err := s.copySnapshots([]db.TrafficEvidenceSnapshot{snap}, target); err == nil {
			t.Fatal("ignored a damaged body")
		}
		if target != dest {
			failed, _ := hashPath(target, hash)
			if _, err := os.Stat(failed); !os.IsNotExist(err) {
				t.Fatal("partial output was published", err)
			}
		}
	}
	if got, err := os.ReadFile(dst); err != nil || !bytes.Equal(got, body) {
		t.Fatal("invalid source affected previous copy")
	}
	if entries, err := os.ReadDir(filepath.Join(s.Dir, ".staging")); err != nil || len(entries) > 0 {
		t.Fatal("staging leak", err)
	}
}

func TestEvidenceNoLinkOrDirectorySubstitution(t *testing.T) {
	body := []byte("synthetic")
	n := int64(len(body))
	hash := fmt.Sprintf("%x", sha256.Sum256(body))
	snap := db.TrafficEvidenceSnapshot{ReqHash: hash, RespHash: hash, ReqLen: n, RespLen: n}
	for _, mode := range []string{"symlink", "hardlink", "shard"} {
		t.Run(mode, func(t *testing.T) {
			s := New(nil, nil, t.TempDir())
			dest, _ := hashPath(s.Dir, hash)
			if err := os.MkdirAll(filepath.Dir(dest), 0700); err != nil {
				t.Fatal(err)
			}
			outside := filepath.Join(t.TempDir(), filepath.Base(dest))
			if err := os.WriteFile(outside, body, 0600); err != nil {
				t.Fatal(err)
			}
			var err error
			switch mode {
			case "symlink":
				err = os.Symlink(outside, dest)
			case "hardlink":
				err = os.Link(outside, dest)
			case "shard":
				if err := os.Remove(filepath.Dir(dest)); err != nil {
					t.Fatal(err)
				}
				err = os.Symlink(filepath.Dir(outside), filepath.Dir(dest))
			}
			if err != nil {
				t.Skip("links unsupported")
			}
			if f, _, err := s.OpenBody(snap, "response"); err == nil {
				f.Close()
				t.Fatal("opened an unowned body")
			}
			if _, err := s.writeBody(bytes.NewReader(body), n, hash); err == nil {
				t.Fatal("accepted an unowned body on reuse")
			}
		})
	}
}

func TestEvidenceGCOrderedShardMerge(t *testing.T) {
	s, _, _ := evidenceFixture(t)
	s.DB.SetMaxOpenConns(1)
	if _, err := s.DB.Exec(`CREATE TEMP TABLE traffic_evidence_snapshots(id text,req_hash text,resp_hash text,unreferenced_at timestamptz);
 CREATE TEMP TABLE finding_traffic_bindings(snapshot_id text)`); err != nil {
		t.Fatal(err)
	}
	stamp := time.Now().UTC()
	store := func(name string) {
		if err := os.MkdirAll(filepath.Dir(name), 0700); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(name, []byte("fixture metadata"), 0600); err != nil {
			t.Fatal(err)
		}
		old := stamp.Add(-48 * time.Hour)
		if err := os.Chtimes(name, old, old); err != nil {
			t.Fatal(err)
		}
	}
	keep := map[string]bool{}
	for i := range 256 {
		hash := fmt.Sprintf("%02x%062x", i, i)
		path, _ := hashPath(s.Dir, hash)
		store(path)
		keep[path] = i%3 == 0 || i%5 == 0
		if keep[path] {
			req, resp := hash, strings.Repeat("e", 64)
			if i%5 == 0 {
				req, resp = resp, req
			}
			if _, err := s.DB.Exec(`INSERT INTO traffic_evidence_snapshots VALUES($1,$2,$3,NULL)`, hash, req, resp); err != nil {
				t.Fatal(err)
			}
		}
	}
	unknown := filepath.Join(s.Dir, "blobs", "00", "unrelated")
	stale := filepath.Join(s.Dir, ".staging", "body-stale")
	store(unknown)
	store(stale)
	keep[unknown] = true
	keep[stale] = false
	if err := s.Collect(t.Context(), stamp); err != nil {
		t.Fatal(err)
	}
	for file, want := range keep {
		_, err := os.Stat(file)
		if want && err != nil || !want && !os.IsNotExist(err) {
			t.Errorf("%s keep=%v, stat=%v", filepath.Base(file), want, err)
		}
	}
}
