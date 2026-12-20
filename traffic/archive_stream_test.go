package traffic

import (
	"bytes"
	"crypto/sha256"
	"encoding/json"
	"fmt"
	"os"
	"path/filepath"
	"sort"
	"strings"
	"testing"
)

func openArchiveFixture(t testing.TB) *Traffic {
	t.Helper()
	tr, err := Open(t.TempDir(), "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { tr.Close() })
	return tr
}

func TestTaskTrafficArchiveWireCompatibility(t *testing.T) {
	tr := openArchiveFixture(t)
	check := func(store *Traffic, snapshot ArchiveSnapshot) string {
		t.Helper()
		dir := t.TempDir()
		receipt, err := store.ExportTaskArchive(11, dir)
		if err != nil {
			t.Fatal(err)
		}
		want, err := json.Marshal(snapshot)
		if err != nil {
			t.Fatal(err)
		}
		got, err := os.ReadFile(filepath.Join(dir, "traffic.json"))
		if err != nil || !bytes.Equal(got, want) {
			t.Fatalf("legacy encoder mismatch: got %d bytes want %d: %v", len(got), len(want), err)
		}
		if receipt.Count() != int64(len(snapshot.Exchanges)) || receipt.FileChecksums()["traffic/traffic.json"] != fmt.Sprintf("%x", sha256.Sum256(want)) {
			t.Fatal("manifest receipt disagrees with archived bytes")
		}
		for _, item := range snapshot.Exchanges {
			raw, err := json.Marshal(item)
			if err != nil || receipt.digests[item.ID] != sha256.Sum256(raw) {
				t.Fatal("per-exchange receipt disagrees with archive", err)
			}
		}
		return dir
	}
	snapshot := ArchiveSnapshot{Version: archiveVersionV3}
	check(tr, snapshot) // The original writer emitted null for both empty lists.
	const id = "a雪\",\"ts\":<&>\u2028"
	for _, key := range []string{"z", id} {
		seedTaskArchiveExchange(t, tr, key, "11")
	}
	if _, err := tr.db.Exec(`UPDATE exchange_bodies SET req_body=NULL,resp_body=zeroblob(0) WHERE id=?`, id); err != nil {
		t.Fatal(err)
	}
	if _, err := tr.db.Exec(`INSERT INTO stream_messages(exchange_id,seq,ts,direction,kind,size,payload)
		VALUES(?,2,7,'meta',0,0,NULL),(?,1,6,'s2c',1,0,zeroblob(0))`, id, id); err != nil {
		t.Fatal(err)
	}
	if _, err := tr.db.Exec(`INSERT INTO exchange_rewrites(exchange_id,seq,phase,source_kind,action,outcome,reason,after_inline)
		VALUES(?,0,'request','rule','','applied','a<&>雪',zeroblob(0))`, id); err != nil {
		t.Fatal(err)
	}
	empty := ""
	for _, key := range []string{id, "z"} {
		item := ArchiveExchange{ID: key, TaskID: "11", TS: 1, Host: "shared.example", Method: "GET", URLTemplate: "/",
			URL: "https://shared.example/", Status: 200, ContentType: "text/plain", ReqHead: "request", RespHead: "response",
			ReqBody: []byte(key), RespBody: []byte{0, 0xff}}
		if key == id {
			item.ReqBody = nil
			item.RespBody = []byte{}
			item.Messages = []archiveMessage{
				{Seq: 1, TS: 6, Direction: "s2c", Kind: 1, Payload: []byte{}},
				{Seq: 2, TS: 7, Direction: "meta", Payload: nil},
			}
			item.Trace = []archiveTrace{{Seq: 0, Phase: "request", Source: "rule", Action: &empty, Outcome: "applied", Reason: "a<&>雪", AfterInline: []byte{}}}
		}
		snapshot.Exchanges = append(snapshot.Exchanges, item)
	}
	dir := check(tr, snapshot)
	dst := openArchiveFixture(t)
	if n, err := dst.ImportTaskArchive(dir, 11, 2); err != nil || n != 2 {
		t.Fatalf("imported %d: %v", n, err)
	}
	check(dst, snapshot)
}

func TestTaskTrafficArchiveExportRejectsInvalidText(t *testing.T) {
	for name, query := range map[string]string{
		"header":  `UPDATE exchange_bodies SET req_head=CAST(x'ff' AS TEXT) WHERE id='z'`,
		"stream":  `INSERT INTO stream_messages(exchange_id,seq,ts,direction,kind,size,event) VALUES('z',1,1,'s2c',0,0,CAST(x'ff' AS TEXT))`,
		"rewrite": `INSERT INTO exchange_rewrites(exchange_id,seq,phase,action,outcome) VALUES('z',0,'test',CAST(x'ff' AS TEXT),'applied')`,
	} {
		t.Run(name, func(t *testing.T) {
			tr := openArchiveFixture(t)
			seedTaskArchiveExchange(t, tr, "a", "11")
			seedTaskArchiveExchange(t, tr, "z", "11")
			dir := t.TempDir()
			path := filepath.Join(dir, "traffic.json")
			if err := os.WriteFile(path, []byte("previous"), 0600); err != nil {
				t.Fatal(err)
			}
			if _, err := tr.db.Exec(query); err != nil {
				t.Fatal(err)
			}
			if _, err := tr.ExportTaskArchive(11, dir); err == nil || !strings.Contains(err.Error(), "losslessly") {
				t.Fatal("invalid text was compacted", err)
			}
			data, err := os.ReadFile(path)
			if err != nil || string(data) != "previous" {
				t.Fatal("lost earlier manifest", err)
			}
			if leftovers, err := filepath.Glob(filepath.Join(dir, "*.tmp")); err != nil || len(leftovers) != 0 {
				t.Fatal("temporary manifest leaked", err)
			}
		})
	}
}

func TestTaskTrafficArchiveBlobFailureRollback(t *testing.T) {
	tr := openArchiveFixture(t)
	seedTaskArchiveExchange(t, tr, "a", "11")
	seedTaskArchiveExchange(t, tr, "z", "11")
	paths := map[string]string{}
	var hashes []string
	for i, id := range []string{"a", "a", "z"} {
		hash, path := seedTaskArchiveBlob(t, tr, bytes.Repeat([]byte{byte(i + 1)}, (1<<20)+i), id)
		paths[hash] = path
		hashes = append(hashes, hash)
	}
	if _, err := tr.db.Exec(`UPDATE exchange_bodies SET req_blob=?,resp_blob=? WHERE id='a'`, hashes[0], hashes[1]); err != nil {
		t.Fatal(err)
	}
	if _, err := tr.db.Exec(`UPDATE exchange_bodies SET req_blob=? WHERE id='z'`, hashes[2]); err != nil {
		t.Fatal(err)
	}
	sort.Strings(hashes)
	dir := t.TempDir()
	if _, err := tr.ExportTaskArchive(11, dir); err != nil {
		t.Fatal(err)
	}
	blob := func(digest string) string { return filepath.Join(dir, "blobs", digest+".bin") }
	dst := openArchiveFixture(t)
	// A pre-existing shared body must survive a later checksum failure.
	existing, err := os.ReadFile(blob(hashes[0]))
	if err != nil {
		t.Fatal(err)
	}
	_, shared := seedTaskArchiveBlob(t, dst, existing)
	if err := os.WriteFile(blob(hashes[2]), []byte("bad"), 0600); err != nil {
		t.Fatal(err)
	}
	if _, err := dst.ImportTaskArchive(dir, 11, 2); err == nil || !strings.Contains(err.Error(), "checksum") {
		t.Fatal("bad body accepted", err)
	}
	if got, err := os.ReadFile(shared); err != nil || !bytes.Equal(got, existing) {
		t.Fatal("preexisting shared body lost", err)
	}
	if _, err := dst.blobPath(hashes[1]); err == nil {
		t.Fatal("failed restore retained a new body")
	}
	var n int
	if err := dst.db.QueryRow(`SELECT (SELECT count(*) FROM exchanges)+(SELECT count(*) FROM blob_refs)+(SELECT count(*) FROM exchange_bodies)`).Scan(&n); err != nil || n != 0 {
		t.Fatalf("partial insert: %d %v", n, err)
	}
	if err := os.WriteFile(paths[hashes[2]], []byte("changed"), 0600); err != nil {
		t.Fatal(err)
	}
	failed := t.TempDir()
	if _, err := tr.ExportTaskArchive(11, failed); err == nil {
		t.Fatal("bad source body accepted")
	}
	if _, err := os.Stat(filepath.Join(failed, "traffic.json")); !os.IsNotExist(err) {
		t.Fatal("incomplete manifest published", err)
	}
	if entries, err := os.ReadDir(filepath.Join(failed, "blobs")); err != nil || len(entries) != 0 {
		t.Fatal("staged bodies leaked", err)
	}
}

func TestTaskTrafficArchiveReorderedFieldsAndLateErrors(t *testing.T) {
	tr := openArchiveFixture(t)
	dir := t.TempDir()
	write := func(raw string) {
		t.Helper()
		if err := os.WriteFile(filepath.Join(dir, "traffic.json"), []byte(raw), 0o600); err != nil {
			t.Fatal(err)
		}
	}
	const msg = `{"seq":1,"direction":"meta","payload":"AP8="}`
	const trace = `{"seq":1,"phase":"request","source_kind":"rule","outcome":"applied"}`
	const entry = `{"id":"a","task_id":"11","stream_messages":[` + msg + `],"exchange_rewrites":[` + trace + `],"host":"synthetic.invalid","ts":7}`
	const prefix = `{"version":3,"exchanges":[`
	const valid = prefix + entry + `],"blobs":null}`
	for label, raw := range map[string]string{
		"duplicate exchange": prefix + entry + "," + entry + `]}`,
		"duplicate message":  strings.Replace(valid, msg, msg+","+msg, 1),
		"duplicate owner":    strings.Replace(valid, `"host":`, `"task_id":"22","host":`, 1),
		"duplicate metadata": strings.TrimSuffix(valid, "}") + `,"version":1}`,
		"truncated":          strings.TrimSuffix(valid, "}"),
		"trailing":           valid + "{}",
		"unbound blob":       strings.Replace(valid, `"blobs":null`, `"blobs":["`+strings.Repeat("0", 64)+`"]`, 1),
		"bad owner":          strings.Replace(valid, `"11"`, `"22"`, 1),
	} {
		t.Run(label, func(t *testing.T) {
			write(raw)
			if _, err := tr.ImportTaskArchive(dir, 11, 1); err == nil {
				t.Fatal("invalid archive accepted")
			}
			var n int
			if err := tr.db.QueryRow(`SELECT (SELECT count(*) FROM exchanges)+(SELECT count(*) FROM stream_messages)+(SELECT count(*) FROM exchange_rewrites)+(SELECT count(*) FROM exchange_bodies)`).Scan(&n); err != nil || n != 0 {
				t.Fatalf("partial records after failed restore: %d %v", n, err)
			}
		})
	}
	write(`{"blobs":[],"exchanges" : [ {"stream_messages" : [` + msg + `], "exchange_rewrites":[` + trace + `], "id":"a","ts":7,"task_id":"11"} ], "version":3}`)
	if n, err := tr.ImportTaskArchive(dir, 11, 1); err != nil || n != 1 {
		t.Fatalf("reordered import count=%d: %v", n, err)
	}
	var ok bool
	if err := tr.db.QueryRow(`SELECT e.ts=7 AND m.payload=x'00ff' AND r.outcome='applied' FROM exchanges e JOIN stream_messages m ON m.exchange_id=e.id JOIN exchange_rewrites r ON r.exchange_id=e.id WHERE e.id='a'`).Scan(&ok); err != nil || !ok {
		t.Fatal("lost delayed fields", err)
	}
	write(`{"exchanges":[{"id":"b","rewritten":true,"rewrite_rule_ids":[4]}],"version":2}`)
	if n, err := tr.ImportLegacyTaskArchive(dir, 1); err != nil || n != 1 {
		t.Fatalf("legacy reordered count=%d: %v", n, err)
	}
}

func TestTaskTrafficArchiveRetryDoesNotInstallSupersededBody(t *testing.T) {
	src, dst := openArchiveFixture(t), openArchiveFixture(t)
	seedTaskArchiveExchange(t, src, "exchange", "11")
	seedTaskArchiveExchange(t, dst, "exchange", "11")
	digest, _ := seedTaskArchiveBlob(t, src, []byte("superseded"), "exchange")
	if _, err := src.db.Exec(`UPDATE exchange_bodies SET req_blob=? WHERE id='exchange'`, digest); err != nil {
		t.Fatal(err)
	}
	dir := t.TempDir()
	if _, err := src.ExportTaskArchive(11, dir); err != nil {
		t.Fatal(err)
	}
	if count, err := dst.ImportTaskArchive(dir, 11, 1); err != nil || count != 0 {
		t.Fatalf("unexpected overwrite count=%d: %v", count, err)
	}
	if _, err := dst.blobPath(digest); err == nil {
		t.Fatal("orphaned body from a superseded exchange")
	}
	if err := os.WriteFile(filepath.Join(dir, "blobs", digest+".bin"), []byte("damaged"), 0600); err != nil {
		t.Fatal(err)
	}
	if _, err := dst.ImportTaskArchive(dir, 11, 1); err == nil {
		t.Fatal("deduplication concealed a damaged package")
	}
}

func seedArchiveCostFixture(t testing.TB, tr *Traffic, n, size int) {
	t.Helper()
	tx, err := tr.db.Begin()
	if err != nil {
		t.Fatal(err)
	}
	defer tx.Rollback()
	payload := bytes.Repeat([]byte("x"), size)
	for i := 0; i < n; i++ {
		id := fmt.Sprintf("sample-%06d", i)
		if _, err := tx.Exec(`INSERT INTO exchanges(id,ts,host,method,url_template,url,status,content_type,req_len,resp_len,path,task_id)
 VALUES(?,?,'synthetic.invalid','GET','/','https://synthetic.invalid/',200,'text/plain',0,?,'','11')`, id, i/16, size); err != nil {
			t.Fatal(err)
		}
		if _, err := tx.Exec(`INSERT INTO exchange_bodies(id,resp_body) VALUES(?,?)`, id, payload); err != nil {
			t.Fatal(err)
		}
	}
	if err := tx.Commit(); err != nil {
		t.Fatal(err)
	}
}

func BenchmarkTaskTrafficArchive(b *testing.B) {
	src := openArchiveFixture(b)
	const count = 360
	seedArchiveCostFixture(b, src, count, 16<<10)
	dir := b.TempDir()
	receipt, err := src.ExportTaskArchive(11, dir)
	if err != nil {
		b.Fatal(err)
	}
	info, err := os.Stat(filepath.Join(dir, "traffic.json"))
	if err != nil {
		b.Fatal(err)
	}
	b.Run("Export", func(b *testing.B) {
		b.ReportAllocs()
		b.SetBytes(info.Size())
		for b.Loop() {
			if _, err := src.ExportTaskArchive(11, dir); err != nil {
				b.Fatal(err)
			}
		}
	})
	b.Run("Readback", func(b *testing.B) {
		b.ReportAllocs()
		b.SetBytes(info.Size())
		for b.Loop() {
			stage, err := src.StageDeleteTaskArchive(11, receipt)
			if err != nil {
				b.Fatal(err)
			}
			if err := stage.Rollback(); err != nil {
				b.Fatal(err)
			}
		}
	})
	b.Run("Restore", func(b *testing.B) {
		dst := openArchiveFixture(b)
		b.ReportAllocs()
		b.SetBytes(info.Size())
		for b.Loop() {
			if n, err := dst.ImportTaskArchive(dir, 11, count); err != nil || n != count {
				b.Fatalf("imported %d: %v", n, err)
			}
			b.StopTimer()
			tx, err := dst.db.Begin()
			if err != nil {
				b.Fatal(err)
			}
			if _, err := dst.deleteWhere(tx, `task_id=?`, "11"); err != nil {
				_ = tx.Rollback()
				b.Fatal(err)
			}
			if err := tx.Commit(); err != nil {
				b.Fatal(err)
			}
			b.StartTimer()
		}
	})
}

func TestTaskTrafficArchiveCleanupAcrossBatches(t *testing.T) {
	tr := openArchiveFixture(t)
	const total = 2*archiveCleanupBatch + 7
	seedArchiveCostFixture(t, tr, total, 256)
	dir := t.TempDir()
	receipt, err := tr.ExportTaskArchive(11, dir)
	if err != nil || receipt.Count() != total {
		t.Fatal("missing batch", err)
	}
	if _, err := tr.db.Exec(`UPDATE exchanges SET status=204 WHERE id='sample-000002'`); err != nil {
		t.Fatal(err)
	}
	seedTaskArchiveExchange(t, tr, "later", "11")
	seedTaskArchiveExchange(t, tr, "other", "12")
	for _, commit := range []bool{false, true} {
		stage, err := tr.StageDeleteTaskArchive(11, receipt)
		if err != nil {
			t.Fatal(err)
		}
		if n := stage.Deleted(); n != total-1 {
			_ = stage.Rollback()
			t.Fatalf("deleted %d", n)
		}
		if commit {
			if err := stage.Commit(); err != nil {
				t.Fatal(err)
			}
		} else if err := stage.Rollback(); err != nil {
			t.Fatal(err)
		}
		var retained int
		if err := tr.db.QueryRow(`SELECT count(*) FROM exchange_bodies`).Scan(&retained); err != nil || (!commit && retained != total+2) || (commit && retained != 3) {
			t.Fatalf("commit=%t retained=%d: %v", commit, retained, err)
		}
	}
	if n, err := tr.ImportTaskArchive(dir, 11, total); err != nil || n != total-1 {
		t.Fatalf("restored=%d: %v", n, err)
	}
}

func TestTaskTrafficArchiveLongStreamAndChangedDetail(t *testing.T) {
	src, dst := openArchiveFixture(t), openArchiveFixture(t)
	seedTaskArchiveExchange(t, src, "long", "11")
	const messages = 640
	tx, err := src.db.Begin()
	if err != nil {
		t.Fatal(err)
	}
	defer tx.Rollback()
	payload := bytes.Repeat([]byte{0xff, 0, 1, 2}, 1024)
	for i := 0; i < messages; i++ {
		payload[1] = byte(i)
		if _, err := tx.Exec(`INSERT INTO stream_messages(exchange_id,seq,ts,direction,kind,size,payload)
		 VALUES('long',?,?,'s2c',2,?,?)`, i, i, len(payload), payload); err != nil {
			t.Fatal(err)
		}
	}
	if err := tx.Commit(); err != nil {
		t.Fatal(err)
	}
	dir := t.TempDir()
	receipt, err := src.ExportTaskArchive(11, dir)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := src.db.Exec(`UPDATE stream_messages SET event='late' WHERE exchange_id='long' AND seq=?`, messages-1); err != nil {
		t.Fatal(err)
	}
	stage, err := src.StageDeleteTaskArchive(11, receipt)
	if err != nil {
		t.Fatal(err)
	}
	if err := stage.Rollback(); err != nil {
		t.Fatal(err)
	}
	if stage.Deleted() != 0 {
		t.Fatal("last message changed but the exchange was selected for deletion")
	}
	for _, expected := range []int64{1, 0} {
		if n, err := dst.ImportTaskArchive(dir, 11, 1); err != nil || n != expected {
			t.Fatalf("restored %d: %v", n, err)
		}
	}
	var count int
	if err := dst.db.QueryRow(`SELECT count(*) FROM stream_messages WHERE exchange_id='long'`).Scan(&count); err != nil || count != messages {
		t.Fatalf("restored %d messages: %v", count, err)
	}
	next, err := dst.ExportTaskArchive(11, t.TempDir())
	if err != nil || receipt.digests["long"] != next.digests["long"] {
		t.Fatal("round-trip changed long stream", err)
	}
}

type archiveChunkCounter struct {
	total int
	max   int
}

func (w *archiveChunkCounter) Write(p []byte) (int, error) {
	w.total += len(p)
	w.max = max(w.max, len(p))
	return len(p), nil
}

func TestTaskTrafficArchiveBoundedBlobCopy(t *testing.T) {
	data := bytes.Repeat([]byte("synthetic"), 700_001)
	source := filepath.Join(t.TempDir(), "body.bin")
	if err := os.WriteFile(source, data, 0600); err != nil {
		t.Fatal(err)
	}
	digest := fmt.Sprintf("%x", sha256.Sum256(data))
	var transfers archiveBlobs
	var counter archiveChunkCounter
	if err := transfers.copyChecked(source, digest, &counter); err != nil {
		t.Fatal(err)
	}
	if counter.total != len(data) || counter.max > 64<<10 {
		t.Fatalf("total=%d largest chunk=%d", counter.total, counter.max)
	}
	same := transfers.buffer
	if err := transfers.copyChecked(source, digest, nil); err != nil {
		t.Fatal(err)
	}
	if &same[0] != &transfers.buffer[0] {
		t.Fatal("buffer not reused across bodies")
	}
	subdir := t.TempDir()
	if err := transfers.copyChecked(subdir, digest, nil); err == nil {
		t.Fatal("directory was treated as an ordinary body")
	}
}
