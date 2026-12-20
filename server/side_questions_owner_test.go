package server

import (
	"errors"
	"testing"

	"github.com/telagod/safeguard/db"
	"github.com/telagod/safeguard/sidequestion"
)

func TestSideCacheRejectsDifferentParent(t *testing.T) {
	p := sidequestion.Parent{TaskID: 71, ExplorationID: 98}
	s := &Server{side: &sideQuestionState{latest: map[string]sidequestion.Snapshot{
		p.Key(): {Parent: sidequestion.Parent{TaskID: 98, ExplorationID: 71}},
	}}}
	if snap, err := s.sideSnapshot(t.Context(), p); snap != nil || !errors.Is(err, db.ErrSideParentMismatch) {
		t.Fatalf("returned wrong cached snapshot: %v", err)
	}
	if meta, err := s.sideSnapshotMeta(t.Context(), p); meta != nil || !errors.Is(err, db.ErrSideParentMismatch) {
		t.Fatalf("returned wrong cached metadata: %v", err)
	}
}
