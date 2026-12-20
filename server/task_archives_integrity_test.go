package server

import (
	"crypto/sha256"
	"encoding/json"
	"fmt"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"testing"
	"time"

	pgdb "github.com/telagod/safeguard/db"
	"github.com/telagod/safeguard/traffic"
)

func TestTaskArchiveOwnedTrafficAndFindingHistory(t *testing.T) {
	s, f := archiveEvidenceFixture(t)
	finding, err := s.m.pg.GetFinding(f.FindingID)
	if err != nil || finding == nil || finding.TaskID == nil {
		t.Fatal("missing test finding", err)
	}
	taskID := *finding.TaskID
	owner := strconv.FormatInt(taskID, 10)
	seed := func(id, owner string) {
		t.Helper()
		seedServerEvidenceFlow(t, s, id, []byte("synthetic "+id))
		if _, err := s.m.traffic.DB().Exec(`UPDATE exchanges SET task_id=? WHERE id=?`, owner, id); err != nil {
			t.Fatal(err)
		}
	}
	seed("a", owner)
	seed("b", strconv.FormatInt(taskID+1, 10))
	seed("global", "")
	bindings, err := s.evidenceStore().Bind(s.ctx, f.FindingID, []pgdb.TrafficRef{{TrafficID: "a", Role: "proof"}})
	if err != nil {
		t.Fatal(err)
	}
	evidenceID := bindings.Bindings[0].Snapshot.ID
	if _, err := s.m.pg.Exec(`INSERT INTO verification_runs(task_id,finding_id,verifier_key,verdict,evidence_snapshot_id) VALUES($1,$2,'test','confirmed',$3)`, taskID, f.FindingID, evidenceID); err != nil {
		t.Fatal(err)
	}
	if _, err := s.m.pg.Exec(`INSERT INTO action_reports(task_id,finding_id,title,body_md,poe_snapshot_ids) VALUES($1,$2,'report','history',jsonb_build_array($3::text))`, taskID, f.FindingID, evidenceID); err != nil {
		t.Fatal(err)
	}
	if _, err := s.m.pg.Exec(`UPDATE findings SET verification_revision=3, verification_evidence_version=evidence_version,
		verification_history=jsonb_build_array(jsonb_build_object('source','report','snapshots',jsonb_build_array($2::text))) WHERE id=$1`, f.FindingID, evidenceID); err != nil {
		t.Fatal(err)
	}
	if err := s.m.SetTaskPaused(owner, true); err != nil {
		t.Fatal(err)
	}
	job, err := s.m.pg.QueueTaskArchive(taskID)
	if err != nil {
		t.Fatal(err)
	}
	// Insert the next same-host exchange deterministically after SQLite export,
	// while the package writer is still running.
	late := false
	defer func() { taskArchiveBeforeOpenHook = nil }()
	taskArchiveBeforeOpenHook = func(name string) {
		if name == "traffic/traffic.json" && !late {
			late = true
			seed("c", owner)
		}
	}
	if err := s.runOneTaskArchiveJob(); err != nil {
		t.Fatal(err)
	}
	taskArchiveBeforeOpenHook = nil
	if !late {
		t.Fatal("traffic section was not written")
	}
	var ids string
	if err := s.m.traffic.DB().QueryRow(`SELECT group_concat(id,',') FROM (SELECT id FROM exchanges ORDER BY id)`).Scan(&ids); err != nil || ids != "b,c,global" {
		t.Fatalf("live traffic=%q: %v", ids, err)
	}
	archive, err := s.m.pg.GetTaskArchive(job.ID)
	if err != nil || archive == nil || archive.FormatVersion != pgdb.TaskArchiveFormatVersion {
		t.Fatal("missing current archive", err)
	}
	extracted := t.TempDir()
	if err := extractTaskArchivePackage(archive.ArchivePath, archive.SHA256, extracted); err != nil {
		t.Fatal(err)
	}
	raw, err := os.ReadFile(filepath.Join(extracted, "traffic", "traffic.json"))
	if err != nil {
		t.Fatal(err)
	}
	var snap traffic.ArchiveSnapshot
	if err := json.Unmarshal(raw, &snap); err != nil || len(snap.Exchanges) != 1 || snap.Exchanges[0].ID != "a" || snap.Exchanges[0].TaskID != owner {
		t.Fatalf("unexpected archived traffic count %d: %v", len(snap.Exchanges), err)
	}
	now := time.Now()
	for _, at := range []time.Time{now, now.Add(48 * time.Hour)} {
		if err := s.evidenceStore().Collect(s.ctx, at); err != nil {
			t.Fatal(err)
		}
	}
	if _, err := s.m.pg.QueueTaskArchiveRestore(job.ID); err != nil {
		t.Fatal(err)
	}
	if err := s.runOneTaskArchiveJob(); err != nil {
		t.Fatal(err)
	}
	var count int
	if err := s.m.pg.QueryRow(`SELECT count(*) FROM verification_runs v
 JOIN action_reports a ON a.finding_id=v.finding_id
 JOIN findings f ON f.id=v.finding_id AND f.verification_revision=3 AND f.verification_evidence_version=f.evidence_version
   AND f.verification_history#>>'{0,snapshots,0}'=$2
 JOIN finding_traffic_bindings b ON b.finding_id=v.finding_id AND v.evidence_snapshot_id=b.snapshot_id
 WHERE v.finding_id=$1 AND a.poe_snapshot_ids->>0=$2 AND b.snapshot_id=$2 AND a.body_md='history'`, f.FindingID, evidenceID).Scan(&count); err != nil || count != 1 {
		t.Fatalf("restored history=%d: %v", count, err)
	}
	if err := s.m.traffic.DB().QueryRow(`SELECT count(*) FROM exchanges WHERE id='a' AND task_id=?`, owner).Scan(&count); err != nil || count != 1 {
		t.Fatalf("restored traffic count=%d: %v", count, err)
	}
}

func TestTaskArchiveVerifyReadbackBeforeCompaction(t *testing.T) {
	payload := t.TempDir()
	path := filepath.Join(t.TempDir(), "fixture.tar.zst")
	stream := []byte("{}\n")
	streamHash := sha256.Sum256(stream)
	if err := os.MkdirAll(filepath.Join(payload, "database"), 0o700); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(payload, pgdb.TaskArchiveLLMRecordsPath), stream, 0o600); err != nil {
		t.Fatal(err)
	}
	snapshot := &pgdb.TaskArchiveSnapshot{FormatVersion: pgdb.TaskArchiveFormatVersion, TaskID: 1, StreamedTables: map[string]string{"llm_records": pgdb.TaskArchiveLLMRecordsPath}}
	_, _, checksum, _, err := writeTaskArchivePackageWithReport(path, payload, snapshot, nil)
	if err != nil {
		t.Fatal(err)
	}
	if err := verifyTaskArchivePackage(path, checksum, snapshot, streamHash[:], nil, nil); err != nil {
		t.Fatal(err)
	}
	wantReject := func(hash []byte, files map[string]string, phrase string) {
		t.Helper()
		if err := verifyTaskArchivePackage(path, checksum, snapshot, hash, files, nil); err == nil || !strings.Contains(err.Error(), phrase) {
			t.Fatalf("expected readback failure %s: %v", phrase, err)
		}
	}
	wantReject([]byte("modified"), nil, "checksum")
	wantReject(streamHash[:], map[string]string{"traffic/traffic.json": fmt.Sprintf("%x", streamHash)}, "missing")
	snapshot.TaskID = 2
	wantReject(streamHash[:], nil, "manifest.json")
}

func TestTaskArchiveLegacyIncompleteKeepsPackage(t *testing.T) {
	s, f := archiveEvidenceFixture(t)
	finding, err := s.m.pg.GetFinding(f.FindingID)
	if err != nil || finding == nil || finding.TaskID == nil {
		t.Fatal("missing test finding", err)
	}
	taskID := *finding.TaskID
	if err := s.m.SetTaskPaused(strconv.FormatInt(taskID, 10), true); err != nil {
		t.Fatal(err)
	}
	job, err := s.m.pg.QueueTaskArchive(taskID)
	if err != nil {
		t.Fatal(err)
	}
	if err := s.runOneTaskArchiveJob(); err != nil {
		t.Fatal(err)
	}
	cold, err := s.m.pg.GetTaskArchive(job.ID)
	if err != nil || cold == nil {
		t.Fatal("missing archived task", err)
	}
	extracted := t.TempDir()
	if err := extractTaskArchivePackage(cold.ArchivePath, cold.SHA256, extracted); err != nil {
		t.Fatal(err)
	}
	raw, err := os.ReadFile(filepath.Join(extracted, "manifest.json"))
	if err != nil {
		t.Fatal(err)
	}
	var snapshot pgdb.TaskArchiveSnapshot
	if err := json.Unmarshal(raw, &snapshot); err != nil {
		t.Fatal(err)
	}
	// The outer checksum is valid. The advertised traffic record is absent.
	snapshot.FormatVersion = 3
	snapshot.DataCounts["traffic"] = 1
	if err := os.RemoveAll(filepath.Join(extracted, "traffic")); err != nil {
		t.Fatal(err)
	}
	path := filepath.Join(filepath.Dir(cold.ArchivePath), "legacy-fixture.tar.zst")
	_, size, checksum, err := writeTaskArchivePackage(path, extracted, &snapshot)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := s.m.pg.Exec(`UPDATE task_archives SET format_version=3, archive_path=$2, sha256=$3,
		compressed_size=$4 WHERE id=$1`, job.ID, path, checksum, size); err != nil {
		t.Fatal(err)
	}
	for range 2 {
		if _, err := s.m.pg.QueueTaskArchiveRestore(job.ID); err != nil {
			t.Fatal(err)
		}
		if err := s.runOneTaskArchiveJob(); err == nil || !strings.Contains(err.Error(), "traffic.json") {
			t.Fatalf("expected a missing traffic file: %v", err)
		}
		failed, err := s.m.pg.GetTaskArchive(job.ID)
		if err != nil || failed == nil || failed.State != pgdb.RestoreFailed {
			t.Fatal("failed restore was not retained", err)
		}
		if err := verifyStagedLocalPackage(s.m.dir, failed); err != nil {
			t.Fatal("last recorded legacy package was lost", err)
		}
		if task, err := s.m.pg.GetTask(taskID); err != nil || task != nil {
			t.Fatal("incomplete task became live", err)
		}
	}
}
