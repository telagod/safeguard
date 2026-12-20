package traffic

import (
	"bytes"
	"crypto/sha256"
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"
)

// Keep the candidate set fixed while growing the unrelated live index.
func BenchmarkBlobGCTargeted(b *testing.B) {
	for _, other := range []int{0, 50000} {
		b.Run(fmt.Sprintf("unrelated_%d", other), func(b *testing.B) {
			tr := openArchiveFixture(b)
			if err := os.MkdirAll(filepath.Join(tr.dir, "_blobs", "sha256"), 0700); err != nil {
				b.Fatal(err)
			}
			if _, err := tr.db.Exec(`WITH RECURSIVE series(i) AS (SELECT 0 UNION ALL SELECT i+1 FROM series WHERE i<?)
			INSERT INTO blob_refs SELECT printf('%064x',i),'fixture' FROM series`, other); err != nil {
				b.Fatal(err)
			}
			candidates := map[string]struct{}{strings.Repeat("0", 64): {}}
			tr.wmu.Lock()
			defer tr.wmu.Unlock()
			b.ReportAllocs()
			for b.Loop() {
				if err := tr.gcBlobsOnly(candidates); err != nil {
					b.Fatal(err)
				}
			}
		})
	}
}

func TestBlobGCLegacyReadFailurePreservesBodies(t *testing.T) {
	tr := openArchiveFixture(t)
	shared, path := seedTaskArchiveBlob(t, tr, []byte("shared with an old exchange"))
	orphan, garbage := seedTaskArchiveBlob(t, tr, []byte("confirmed orphan"))
	_, outside := seedTaskArchiveBlob(t, tr, []byte("unrelated to this task"))
	rel := filepath.Join("legacy.invalid", "GET", "old")
	dir := filepath.Join(tr.dir, rel)
	if err := os.MkdirAll(dir, 0700); err != nil {
		t.Fatal(err)
	}
	if _, err := tr.db.Exec(`INSERT INTO exchanges(id,path) VALUES('old',?)`, rel); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(dir, "request.http"), []byte("fixture"), 0600); err != nil {
		t.Fatal(err)
	}
	candidates := map[string]struct{}{shared: {}, orphan: {}}
	tr.wmu.Lock()
	defer tr.wmu.Unlock()
	for _, set := range []map[string]struct{}{candidates, nil} {
		if err := tr.gcBlobsOnly(set); err == nil {
			t.Fatal("accepted incomplete legacy reference set")
		}
		for _, name := range []string{path, garbage, outside} {
			if _, err := os.Stat(name); err != nil {
				t.Fatal("body removed despite unreadable legacy reference", err)
			}
		}
	}
	// Split a reference across the fixed read buffer, after a long payload.
	body := strings.Repeat("x", (3<<16)-4) + "@blob sha256:" + shared
	if err := os.WriteFile(filepath.Join(dir, "response.http"), []byte(body), 0600); err != nil {
		t.Fatal(err)
	}
	if err := tr.gcBlobsOnly(candidates); err != nil {
		t.Fatal(err)
	}
	if _, err := os.Stat(garbage); !os.IsNotExist(err) {
		t.Fatal("confirmed orphan survived", err)
	}
	if _, err := os.Stat(outside); err != nil {
		t.Fatal("targeted collection touched an unrelated body", err)
	}
	if err := tr.gcBlobs(); err != nil {
		t.Fatal(err)
	}
	if _, err := os.Stat(path); err != nil {
		t.Fatal("shared legacy body lost", err)
	}
}

func TestBlobGCReferenceBatchesAndOldBuckets(t *testing.T) {
	tr := openArchiveFixture(t)
	dir := filepath.Join(tr.dir, "_blobs", "sha256", "aa", "bb")
	if err := os.MkdirAll(dir, 0700); err != nil {
		t.Fatal(err)
	}
	paths := make([]string, 2*blobGCBatch+3)
	candidates := make(map[string]struct{})
	for i := range paths {
		hash := fmt.Sprintf("aabb%060x", i)
		paths[i] = filepath.Join(dir, hash+".bin")
		if err := os.WriteFile(paths[i], []byte("fixture"), 0600); err != nil {
			t.Fatal(err)
		}
		if i%3 == 0 {
			if _, err := tr.db.Exec(`INSERT INTO blob_refs VALUES(?,'shared')`, hash); err != nil {
				t.Fatal(err)
			}
		}
		if i%2 == 0 {
			candidates[hash] = struct{}{}
		}
	}
	tr.wmu.Lock()
	defer tr.wmu.Unlock()
	for _, set := range []map[string]struct{}{candidates, nil} {
		if err := tr.gcBlobsOnly(set); err != nil {
			t.Fatal(err)
		}
		for i, path := range paths {
			_, err := os.Stat(path)
			want := i%3 == 0 || set != nil && i%2 != 0
			if want && err != nil || !want && !os.IsNotExist(err) {
				t.Fatalf("body %d: want present=%v, stat error=%v", i, want, err)
			}
		}
	}
}

func TestBlobGCSerializesFileAndReferencePublication(t *testing.T) {
	data := bytes.Repeat([]byte("offline fixture"), 40)
	digest := fmt.Sprintf("%x", sha256.Sum256(data))
	for name, write := range map[string]func(*Traffic) (string, error){
		"tcp": func(tr *Traffic) (string, error) { return tr.RecordRawTCPStream(RawTCPCapture{C2SData: data}, 4) },
		"udp": func(tr *Traffic) (string, error) {
			return tr.RecordRawUDPDatagram(RawUDPCapture{Direction: "c2s", Payload: data}, 4)
		},
	} {
		t.Run(name, func(t *testing.T) {
			tr := openArchiveFixture(t)
			tr.wmu.Lock()
			started, done := make(chan struct{}), make(chan error, 1)
			go func() {
				close(started)
				_, err := write(tr)
				done <- err
			}()
			<-started
			// No sockets or actual traffic. A writer waiting on GC may not
			// publish an unreferenced file even temporarily.
			select {
			case err := <-done:
				tr.wmu.Unlock()
				t.Fatal("storage write bypassed GC lock", err)
			case <-time.After(50 * time.Millisecond):
			}
			_, premature := tr.blobPath(digest)
			gcErr := tr.gcBlobs()
			tr.wmu.Unlock()
			if err := <-done; err != nil || gcErr != nil || premature == nil {
				t.Fatalf("premature file=%v GC=%v write=%v", premature == nil, gcErr, err)
			}
			tr.wmu.Lock()
			defer tr.wmu.Unlock()
			if err := tr.gcBlobsOnly(map[string]struct{}{digest: {}}); err != nil {
				t.Fatal(err)
			}
			path, err := tr.blobPath(digest)
			if err != nil {
				t.Fatal(err)
			}
			if got, err := os.ReadFile(path); err != nil || !bytes.Equal(got, data) {
				t.Fatal("committed body missing or changed", err)
			}
		})
	}
}
