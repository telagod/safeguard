package db

import (
	"bytes"
	"context"
	"database/sql"
	"errors"
	"io"
	"strings"
	"testing"
)

type archiveEvidenceCheckpoint func()

func (check archiveEvidenceCheckpoint) Read([]byte) (int, error) {
	check()
	return 0, io.EOF
}

// A collector on a different connection must remain excluded after files
// are installed and while the metadata transaction reads its last rows.
func TestTaskArchiveEvidenceTransactionBoundaries(t *testing.T) {
	d, task, fid := archiveHistoryTask(t)
	snap := TrafficEvidenceSnapshot{SourceTrafficID: "local", ReqHash: strings.Repeat("a", 64), RespHash: strings.Repeat("b", 64)}
	snap.ID = TrafficSnapshotID(snap)
	if err := d.WithEvidenceTx(t.Context(), func(tx *sql.Tx) error {
		return AddFindingTrafficTx(tx, fid, []PreparedTrafficEvidence{{Ref: TrafficRef{Role: "supporting"}, Snapshot: snap}})
	}); err != nil {
		t.Fatal(err)
	}
	id := archiveHistoryClaim(t, d, task.ID)
	var records bytes.Buffer
	archive, err := d.SnapshotTaskArchiveWithLLMRecords(task.ID, &records)
	if err != nil {
		t.Fatal(err)
	}
	if err := d.CompleteTaskArchive(id, archive, "fixture.tar.zst", "fixture", 1, 1); err != nil {
		t.Fatal(err)
	}
	if _, err := d.QueueTaskArchiveRestore(id); err != nil {
		t.Fatal(err)
	}
	if claim, err := d.ClaimTaskArchiveJob(t.Context()); err != nil || claim == nil || claim.ID != id {
		t.Fatalf("claim restore: %v", err)
	}

	// Use an independent, already acquired connection. An autocommit probe
	// that succeeds immediately releases its transaction-scoped lock.
	probe, err := d.Conn(t.Context())
	if err != nil {
		t.Fatal(err)
	}
	defer probe.Close()
	checkLock := func(wantFree bool) {
		t.Helper()
		var free bool
		if err := probe.QueryRowContext(t.Context(), `SELECT pg_try_advisory_xact_lock($1)`, findingEvidenceLockKey).Scan(&free); err != nil || free != wantFree {
			t.Fatalf("GC lock free=%v, want %v: %v", free, wantFree, err)
		}
	}
	checkLock(true)

	ctx, cancel := context.WithCancel(t.Context())
	defer cancel()
	_, err = d.RestoreTaskArchiveWithEvidence(ctx, id, archive, 0, bytes.NewReader(records.Bytes()), func(items []TrafficEvidenceSnapshot) error {
		checkLock(false)
		cancel()
		checkLock(false)
		return nil
	})
	if !errors.Is(err, context.Canceled) {
		t.Fatalf("cancelled install did not roll back: %v", err)
	}
	checkLock(true)
	if restored, err := d.IsTaskArchiveRestored(id); err != nil || restored {
		t.Fatalf("cancelled archive marked restored=%v: %v", restored, err)
	}

	installed, checked := false, false
	stream := io.MultiReader(bytes.NewReader(records.Bytes()), archiveEvidenceCheckpoint(func() {
		checkLock(false)
		checked = true
	}))
	if _, err := d.RestoreTaskArchiveWithEvidence(t.Context(), id, archive, 0, stream, func(items []TrafficEvidenceSnapshot) error {
		checkLock(false)
		installed = len(items) == 1 && items[0].ID == snap.ID
		return nil
	}); err != nil {
		t.Fatal(err)
	}
	if !installed || !checked {
		t.Fatal("restore skipped evidence installation or the streamed database write")
	}
	checkLock(true)
	if got, err := d.GetFindingTraffic(t.Context(), fid); err != nil || len(got.Bindings) != 1 || got.Bindings[0].SnapshotID != snap.ID {
		t.Fatal("committed bindings missing", err)
	}
}
