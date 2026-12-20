package traffic

import (
	"bytes"
	"crypto/sha256"
	"encoding/json"
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

func seedTaskArchiveExchange(t *testing.T, tr *Traffic, id, owner string) {
	t.Helper()
	const host = "shared.example"
	insertArchiveRecoveryExchange(t, tr, id, host)
	if _, err := tr.db.Exec(`UPDATE exchanges SET task_id=? WHERE id=?`, owner, id); err != nil {
		t.Fatal(err)
	}
	if _, err := tr.db.Exec(`INSERT INTO exchange_bodies(id,req_head,req_body,resp_head,resp_body) VALUES(?,?,?,?,?)`, id, "request", []byte(id), "response", []byte{0, 0xff}); err != nil {
		t.Fatal(err)
	}
}

func seedTaskArchiveBlob(t *testing.T, tr *Traffic, data []byte, ids ...string) (string, string) {
	t.Helper()
	hash := fmt.Sprintf("%x", sha256.Sum256(data))
	file := filepath.Join(tr.dir, "_blobs", "sha256", hash[:2], hash+".bin")
	if err := os.MkdirAll(filepath.Dir(file), 0o700); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(file, data, 0o600); err != nil {
		t.Fatal(err)
	}
	for _, id := range ids {
		if _, err := tr.db.Exec(`INSERT INTO blob_refs(hash,exchange_id) VALUES(?,?)`, hash, id); err != nil {
			t.Fatal(err)
		}
	}
	return hash, file
}

func TestTaskTrafficArchiveScopedCleanupAndRetry(t *testing.T) {
	tr, err := Open(t.TempDir(), "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	defer tr.Close()
	for id, owner := range map[string]string{"a": "11", "b": "22", "global": "", "unknown": "0", "changed": "11", "reassigned": "11"} {
		seedTaskArchiveExchange(t, tr, id, owner)
	}
	dir := t.TempDir()
	receipt, err := tr.ExportTaskArchive(11, dir)
	if err != nil || receipt.Count() != 3 {
		t.Fatalf("export=%d: %v", receipt.Count(), err)
	}
	raw, err := os.ReadFile(filepath.Join(dir, "traffic.json"))
	if err != nil {
		t.Fatal(err)
	}
	var snapshot ArchiveSnapshot
	if err := json.Unmarshal(raw, &snapshot); err != nil {
		t.Fatal(err)
	}
	for _, item := range snapshot.Exchanges {
		if item.TaskID != "11" || (item.ID != "a" && item.ID != "changed" && item.ID != "reassigned") {
			t.Fatalf("unrelated exchange in archive: %s", item.ID)
		}
	}
	if _, err := tr.StageDeleteTaskArchive(22, receipt); err == nil {
		t.Fatal("receipt accepted for another task")
	}
	stage, err := tr.StageDeleteTaskArchive(11, receipt)
	if err != nil {
		t.Fatal(err)
	}
	if err := stage.Rollback(); err != nil {
		t.Fatal(err)
	}
	// Simulate writes between export and compaction, including a replacement
	// under the very same ID and a different owner on the same host.
	seedTaskArchiveExchange(t, tr, "c", "11")
	if _, err := tr.db.Exec(`UPDATE exchange_bodies SET req_body=? WHERE id='changed'`, []byte("newer")); err != nil {
		t.Fatal(err)
	}
	if _, err := tr.db.Exec(`UPDATE exchanges SET task_id='22' WHERE id='reassigned'`); err != nil {
		t.Fatal(err)
	}
	if _, err := tr.StageDeleteTaskArchive(11, receipt); err == nil {
		t.Fatal("reassignment during export should require a fresh snapshot")
	}
	if _, err := tr.db.Exec(`UPDATE exchanges SET task_id='11',status=201 WHERE id='reassigned'`); err != nil {
		t.Fatal(err)
	}
	stage, err = tr.StageDeleteTaskArchive(11, receipt)
	if err != nil {
		t.Fatal(err)
	}
	defer stage.Rollback()
	if stage.Deleted() != 1 {
		t.Fatalf("deleted=%d", stage.Deleted())
	}
	if err := stage.Commit(); err != nil {
		t.Fatal(err)
	}
	var ids string
	if err := tr.db.QueryRow(`SELECT group_concat(id,',') FROM (SELECT id FROM exchanges ORDER BY id)`).Scan(&ids); err != nil || ids != "b,c,changed,global,reassigned,unknown" {
		t.Fatalf("retained=%q: %v", ids, err)
	}
	if _, err := tr.ImportTaskArchive(dir, 22, 3); err == nil {
		t.Fatal("wrong task accepted on import")
	}
	if _, err := tr.ImportTaskArchive(dir, 11, 2); err == nil {
		t.Fatal("wrong count accepted on import")
	}
	if _, err := tr.db.Exec(`UPDATE exchanges SET task_id='22' WHERE id='reassigned'`); err != nil {
		t.Fatal(err)
	}
	if _, err := tr.ImportTaskArchive(dir, 11, 3); err == nil {
		t.Fatal("reassigned id overwritten")
	}
	var n int
	if err := tr.db.QueryRow(`SELECT count(*) FROM exchanges WHERE id='a'`).Scan(&n); err != nil || n != 0 {
		t.Fatal("partial restore transaction", err)
	}
	if _, err := tr.db.Exec(`UPDATE exchanges SET task_id='11' WHERE id='reassigned'`); err != nil {
		t.Fatal(err)
	}
	for _, expected := range []int64{1, 0} {
		if n, err := tr.ImportTaskArchive(dir, 11, 3); err != nil || n != expected {
			t.Fatalf("imported=%d: %v", n, err)
		}
	}
	var owner string
	var body []byte
	if err := tr.db.QueryRow(`SELECT task_id FROM exchanges WHERE id='a'`).Scan(&owner); err != nil || owner != "11" {
		t.Fatal("wrong restored owner", err)
	}
	if err := tr.db.QueryRow(`SELECT req_body FROM exchange_bodies WHERE id='changed'`).Scan(&body); err != nil || string(body) != "newer" {
		t.Fatal("overwrote live content", err)
	}
}

func TestTaskTrafficArchiveFullDetailsAndSharedBlobs(t *testing.T) {
	tr, err := Open(t.TempDir(), "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	defer tr.Close()
	seedTaskArchiveExchange(t, tr, "a", "11")
	seedTaskArchiveExchange(t, tr, "b", "22")
	body, shared := seedTaskArchiveBlob(t, tr, []byte("shared"), "a", "b")
	msg, msgPath := seedTaskArchiveBlob(t, tr, []byte("message"), "a")
	trace, tracePath := seedTaskArchiveBlob(t, tr, []byte("trace"), "a")
	_, orphan := seedTaskArchiveBlob(t, tr, []byte("outside cleanup"))
	if _, err := tr.db.Exec(`UPDATE exchange_bodies SET req_blob=? WHERE id IN ('a','b')`, body); err != nil {
		t.Fatal(err)
	}
	if _, err := tr.db.Exec(`INSERT INTO stream_messages(exchange_id,seq,ts,direction,kind,event,event_id,retry,size,payload,payload_blob,truncated)
 VALUES('a',1,2,'s2c',2,'event','eid',3,7,?,?,1),('a',2,3,'meta',0,'','',0,0,NULL,NULL,0)`, []byte{0, 0xff}, msg); err != nil {
		t.Fatal(err)
	}
	if _, err := tr.db.Exec(`INSERT INTO exchange_rewrites(exchange_id,seq,phase,source_kind,rule_id,hook_id,hook_version,rule_snapshot,
 action,field,outcome,reason,before_hash,after_hash,after_inline,after_blob) VALUES
 ('a',1,'request','rule',42,NULL,NULL,'{"revision":1}','fixture','header','applied','note','before','after',?,?),
 ('a',2,'response','hook',NULL,9,12,NULL,NULL,NULL,'skipped','unchanged',NULL,NULL,NULL,NULL)`, []byte{1, 0xff}, trace); err != nil {
		t.Fatal(err)
	}
	dir := t.TempDir()
	receipt, err := tr.ExportTaskArchive(11, dir)
	if err != nil || len(receipt.FileChecksums()) != 4 {
		t.Fatalf("export: %v", err)
	}
	stage, err := tr.StageDeleteTaskArchive(11, receipt)
	if err != nil {
		t.Fatal(err)
	}
	if err := stage.Commit(); err != nil {
		t.Fatal(err)
	}
	for _, file := range []string{shared, orphan} {
		if _, err := os.Stat(file); err != nil {
			t.Fatal("unrelated/shared blob removed", err)
		}
	}
	for _, file := range []string{msgPath, tracePath} {
		if _, err := os.Stat(file); !os.IsNotExist(err) {
			t.Fatal("exclusive blob remains", err)
		}
	}
	if n, err := tr.ImportTaskArchive(dir, 11, 1); err != nil || n != 1 {
		t.Fatalf("imported=%d: %v", n, err)
	}
	next := t.TempDir()
	if _, err := tr.ExportTaskArchive(11, next); err != nil {
		t.Fatal(err)
	}
	for name := range receipt.FileChecksums() {
		rel := strings.TrimPrefix(name, "traffic/")
		before, err := os.ReadFile(filepath.Join(dir, rel))
		if err != nil {
			t.Fatal(err)
		}
		after, err := os.ReadFile(filepath.Join(next, rel))
		if err != nil || !bytes.Equal(before, after) {
			t.Fatalf("changed %s: %v", rel, err)
		}
	}
}

func TestTaskTrafficArchiveActiveStreamAndValidation(t *testing.T) {
	tr, err := Open(t.TempDir(), "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	defer tr.Close()
	id, err := tr.recordStreamStart(requestView{method: "GET"}, responseView{}, "websocket", nil)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := tr.db.Exec(`UPDATE exchanges SET task_id='11' WHERE id=?`, id); err != nil {
		t.Fatal(err)
	}
	if _, err := tr.ExportTaskArchive(11, t.TempDir()); err == nil || !strings.Contains(err.Error(), "active") {
		t.Fatal("active stream archived", err)
	}
	tr.finishStream(&streamState{id: id})
	if _, err := tr.ExportTaskArchive(11, t.TempDir()); err != nil {
		t.Fatal(err)
	}
	if _, err := tr.ImportTaskArchive(t.TempDir(), 11, 1); err == nil {
		t.Fatal("missing manifest accepted")
	}
	var missing *Traffic
	if _, err := missing.ImportTaskArchive(t.TempDir(), 11, 1); err == nil {
		t.Fatal("missing traffic store accepted")
	}
	hash, file := seedTaskArchiveBlob(t, tr, []byte("blob"), id)
	if _, err := tr.db.Exec(`UPDATE exchange_bodies SET resp_blob=? WHERE id=?`, hash, id); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(file, []byte("corrupt"), 0o600); err != nil {
		t.Fatal(err)
	}
	if _, err := tr.ExportTaskArchive(11, t.TempDir()); err == nil || !strings.Contains(err.Error(), "checksum") {
		t.Fatal("corrupt blob accepted", err)
	}
}

func TestTaskTrafficArchiveLegacyIntegrity(t *testing.T) {
	tr, err := Open(t.TempDir(), "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	defer tr.Close()
	dir := t.TempDir()
	item := ArchiveExchange{ID: "legacy", Host: "synthetic.invalid", URL: "https://synthetic.invalid/", Method: "GET", RespBody: []byte("body"), Rewritten: true, RewriteRuleIDs: []int64{4}}
	write := func(items ...ArchiveExchange) {
		raw, err := json.Marshal(ArchiveSnapshot{Version: 2, Exchanges: items})
		if err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(filepath.Join(dir, "traffic.json"), raw, 0600); err != nil {
			t.Fatal(err)
		}
	}
	write(item)
	if _, err := tr.ImportLegacyTaskArchive(dir, 2); err == nil {
		t.Fatal("missing rows accepted")
	}
	if _, err := (*Traffic)(nil).ImportLegacyTaskArchive(dir, 0); err == nil {
		t.Fatal("unavailable store ignored nonempty archive")
	}
	write(item, item)
	if _, err := tr.ImportLegacyTaskArchive(dir, 2); err == nil {
		t.Fatal("duplicate rows accepted")
	}
	missing := item
	missing.ReqBlob = strings.Repeat("0", 64)
	write(missing)
	if _, err := tr.ImportLegacyTaskArchive(dir, 1); err == nil {
		t.Fatal("missing blob accepted")
	}
	write(item)
	for _, want := range []int64{1, 0} {
		if count, err := tr.ImportLegacyTaskArchive(dir, 1); err != nil || count != want {
			t.Fatalf("count=%d err=%v", count, err)
		}
	}
	if _, err := tr.db.Exec(`UPDATE exchange_bodies SET resp_body=? WHERE id='legacy'`, []byte("other")); err != nil {
		t.Fatal(err)
	}
	if _, err := tr.ImportLegacyTaskArchive(dir, 1); err == nil {
		t.Fatal("conflicting hot body accepted")
	}
}
