package traffic

import (
	"os"
	"path/filepath"
	"testing"
)

func TestTaskTrafficArchiveConflictingLiveData(t *testing.T) {
	src := openArchiveFixture(t)
	for _, id := range []string{"first", "retained"} {
		seedTaskArchiveExchange(t, src, id, "11")
	}
	details := func(tr *Traffic) {
		t.Helper()
		if _, err := tr.db.Exec(`INSERT INTO stream_messages(exchange_id,seq,ts,direction,kind,size,payload)
			VALUES ('retained',1,1,'meta',0,0,NULL),('retained',2,2,'meta',0,0,NULL);
			INSERT INTO exchange_rewrites(exchange_id,seq,phase,outcome) VALUES('retained',1,'request','skipped')`); err != nil {
			t.Fatal(err)
		}
	}
	details(src)
	dir := t.TempDir()
	if _, err := src.ExportTaskArchive(11, dir); err != nil {
		t.Fatal(err)
	}

	for name, statement := range map[string]string{
		"missing body":      `DELETE FROM exchange_bodies WHERE id='retained'`,
		"missing message":   `DELETE FROM stream_messages WHERE seq=1`,
		"missing trace":     `DELETE FROM exchange_rewrites`,
		"unregistered blob": `DELETE FROM blob_refs WHERE exchange_id='retained'`,
		"missing hot blob":  "",
		"changed hot blob":  "",
		"edited live row":   `UPDATE stream_messages SET event='corrected' WHERE seq=2`,
		"later replacement": `UPDATE exchanges SET ts=9 WHERE id='retained'; DELETE FROM stream_messages; DELETE FROM exchange_rewrites`,
	} {
		t.Run(name, func(t *testing.T) {
			dst := openArchiveFixture(t)
			seedTaskArchiveExchange(t, dst, "retained", "11")
			details(dst)
			hash, path := seedTaskArchiveBlob(t, dst, []byte("preserved current body"), "retained", "other")
			if _, err := dst.db.Exec(`UPDATE exchange_bodies SET req_blob=? WHERE id='retained'`, hash); err != nil {
				t.Fatal(err)
			}
			var err error
			switch name {
			case "missing hot blob":
				err = os.Remove(path)
			case "changed hot blob":
				err = os.WriteFile(path, []byte("damaged"), 0600)
			default:
				_, err = dst.db.Exec(statement)
			}
			if err != nil {
				t.Fatal(err)
			}
			n, err := dst.ImportTaskArchive(dir, 11, 2)
			complete := name == "edited live row" || name == "later replacement"
			if complete {
				if err != nil || n != 1 {
					t.Fatalf("valid replacement: imported=%d: %v", n, err)
				}
				var got string
				if err := dst.db.QueryRow(`SELECT req_blob FROM exchange_bodies WHERE id='retained'`).Scan(&got); err != nil || got != hash {
					t.Fatal("complete replacement changed", err)
				}
			} else if err == nil || n != 0 {
				t.Fatalf("accepted incomplete live data: imported=%d: %v", n, err)
			}
			var inserted bool
			if err := dst.db.QueryRow(`SELECT EXISTS(SELECT 1 FROM exchanges WHERE id='first')`).Scan(&inserted); err != nil || inserted != complete {
				t.Fatalf("incorrect transaction outcome: first entry present=%v: %v", inserted, err)
			}
			if _, err := os.Stat(filepath.Join(dir, "traffic.json")); err != nil {
				t.Fatal("lost package", err)
			}
		})
	}
}
