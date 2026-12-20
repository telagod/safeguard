// Package evidence preserves finding evidence independently of disposable traffic.
package evidence

import (
	"bytes"
	"context"
	"database/sql"
	"errors"
	"fmt"
	"io"
	"log/slog"
	"os"
	"slices"
	"strings"
	"time"

	"github.com/telagod/safeguard/db"
	"github.com/telagod/safeguard/traffic"
)

type Store struct {
	DB      *db.DB
	Traffic *traffic.Traffic
	Dir     string
	// OnFindingRecorded, when set, is called asynchronously/non-blocking after a
	// finding transaction commits so live verification pipelines can run outside DB locks.
	OnFindingRecorded func(findingID int64)
}

func New(pg *db.DB, tr *traffic.Traffic, dir string) *Store {
	return &Store{DB: pg, Traffic: tr, Dir: dir}
}

// StageFindingsExport freezes bindings/report versions and makes private body
// copies before the HTTP response is started. The caller owns and removes dest.
func (s *Store) StageFindingsExport(ctx context.Context, findings []*db.DBFinding, dest string, copyBodies bool) error {
	return s.DB.WithEvidenceTx(ctx, func(tx *sql.Tx) error {
		var snapshots []db.TrafficEvidenceSnapshot
		for _, f := range findings {
			list, err := db.FindingTrafficTx(tx, f.ID)
			if err != nil {
				return err
			}
			f.TrafficBindings = list.Bindings
			f.TrafficCount = len(list.Bindings)
			f.EvidenceVersion = list.Version
			f.ReportEvidenceVersion = list.ReportVersion
			if err = tx.QueryRow(`SELECT report FROM findings WHERE id=$1`, f.ID).Scan(&f.Report); err != nil {
				return err
			}
			for _, b := range list.Bindings {
				snapshots = append(snapshots, b.Snapshot)
			}
		}
		if copyBodies {
			return s.copySnapshots(snapshots, dest)
		}
		return nil
	})
}

func (s *Store) prepare(ctx context.Context, refs []db.TrafficRef) ([]db.PreparedTrafficEvidence, error) {
	refs, err := db.NormalizeTrafficRefs(refs)
	if err != nil {
		return nil, err
	}
	out := make([]db.PreparedTrafficEvidence, 0, len(refs))
	if len(refs) == 0 {
		return out, nil
	}
	ids := make([]string, len(refs))
	byID := map[string]db.TrafficRef{}
	for i, ref := range refs {
		ids[i] = ref.TrafficID
		byID[ref.TrafficID] = ref
	}
	err = s.Traffic.ReadEvidence(ctx, ids, func(e traffic.EvidenceExchange) error {
		rh, err := s.writeBody(e.Request, e.ReqLen, e.ReqHash)
		if err != nil {
			return err
		}
		ph, err := s.writeBody(e.Response, e.RespLen, e.RespHash)
		if err != nil {
			return err
		}
		v := db.TrafficEvidenceSnapshot{SourceTrafficID: e.ID, CapturedAt: e.TS, URL: e.URL, Method: e.Method, Status: e.Status, ContentType: e.ContentType,
			ReqHead: e.ReqHead, RespHead: e.RespHead, ReqHash: rh, RespHash: ph, ReqLen: e.ReqLen, RespLen: e.RespLen}
		// Raw wire bytes: normalize once here so the ID, the stored row and every
		// downstream consumer (archive, API responses) all see the same text.
		v = v.Normalize()
		v.ID = db.TrafficSnapshotID(v)
		out = append(out, db.PreparedTrafficEvidence{Ref: byID[e.ID], Snapshot: v})
		return nil
	})
	if err != nil {
		return nil, err
	}
	// Enrich after ReadEvidence returns so RewriteInfo is never called while
	// ReadEvidence holds the traffic writer lock.
	for i := range out {
		rewritten, ruleIDs, err := s.Traffic.RewriteInfo(out[i].Snapshot.SourceTrafficID)
		if err != nil {
			return nil, fmt.Errorf("read rewrite provenance for %s: %w", out[i].Snapshot.SourceTrafficID, err)
		}
		if rewritten {
			out[i].Snapshot.Rewritten = true
			if len(ruleIDs) > 0 {
				ids := slices.Clone(ruleIDs)
				slices.Sort(ids)
				out[i].Snapshot.RewriteRuleIDs = slices.Compact(ids)
			}
		}
	}
	return out, nil
}

// TrafficExists reports whether a bound snapshot's source exchange is still in
// the live capture this store binds from. prove_goal uses it through the
// planner's finding recorder; a missing capture store is an error, so the
// proof is refused rather than accepted.
func (s *Store) TrafficExists(ctx context.Context, trafficID string) (bool, error) {
	if s == nil {
		return false, errors.New("evidence store unavailable")
	}
	return s.Traffic.ExchangeExists(ctx, trafficID)
}

// TrafficExistsForTask reports whether trafficID exists in the live capture and
// is owned by taskID. Unowned and cross-task exchanges return false.
func (s *Store) TrafficExistsForTask(ctx context.Context, taskID int64, trafficID string) (bool, error) {
	if s == nil {
		return false, errors.New("evidence store unavailable")
	}
	return s.Traffic.ExchangeExistsForTask(ctx, taskID, trafficID)
}

func (s *Store) Record(ctx context.Context, in db.RecordFindingInput, refs []db.TrafficRef) (out *db.RecordedFinding, err error) {
	err = s.DB.WithEvidenceTx(ctx, func(tx *sql.Tx) error {
		if err := db.LockTaskEvidenceTx(tx, in.TaskID); err != nil {
			return err
		}
		prepared, err := s.prepare(ctx, refs)
		if err != nil {
			return err
		}
		out, err = db.RecordFindingTx(ctx, tx, in, prepared)
		return err
	})
	if err == nil && out != nil && out.FindingID > 0 {
		s.DB.InvalidateLootFunnelCache()
		if s.OnFindingRecorded != nil {
			s.OnFindingRecorded(out.FindingID)
		}
	}
	return
}

// BindSyntheticProof stores synthetic HTTP request/response bytes captured by
// deterministic verification (e.g., V2 verification funnel) as a durable POE
// traffic snapshot bound to the finding.
func (s *Store) BindSyntheticProof(
	ctx context.Context,
	findingID int64,
	role, note, sourceID, rawURL, method, contentType, reqHead, respHead string,
	status int,
	reqBody, respBody []byte,
) (string, error) {
	if s == nil || s.DB == nil {
		return "", errors.New("evidence store unavailable")
	}
	if findingID <= 0 {
		return "", errors.New("finding_id must be positive")
	}
	role = strings.TrimSpace(role)
	if !db.ValidTrafficRole(role) {
		role = "verification"
	}
	sourceID = strings.TrimSpace(sourceID)
	if sourceID == "" {
		sourceID = "funnel:proof"
	}
	reqHash, err := s.writeBody(bytes.NewReader(reqBody), int64(len(reqBody)), "")
	if err != nil {
		return "", fmt.Errorf("write proof request body: %w", err)
	}
	respHash, err := s.writeBody(bytes.NewReader(respBody), int64(len(respBody)), "")
	if err != nil {
		return "", fmt.Errorf("write proof response body: %w", err)
	}
	v := db.TrafficEvidenceSnapshot{
		SourceTrafficID: sourceID,
		CapturedAt:      time.Now().UTC().UnixMilli(),
		URL:             rawURL,
		Method:          method,
		Status:          status,
		ContentType:     contentType,
		ReqHead:         reqHead,
		RespHead:        respHead,
		ReqHash:         reqHash,
		RespHash:        respHash,
		ReqLen:          int64(len(reqBody)),
		RespLen:         int64(len(respBody)),
	}.Normalize()
	v.ID = db.TrafficSnapshotID(v)

	err = s.DB.WithEvidenceTx(ctx, func(tx *sql.Tx) error {
		if err := db.LockFindingEvidenceTx(tx, findingID, nil); err != nil {
			return err
		}
		return db.AddFindingTrafficTx(tx, findingID, []db.PreparedTrafficEvidence{{
			Ref:      db.TrafficRef{TrafficID: sourceID, Role: role, Note: note},
			Snapshot: v,
		}})
	})
	if err != nil {
		return "", err
	}
	return v.ID, nil
}

func (s *Store) Bind(ctx context.Context, findingID int64, refs []db.TrafficRef) (out *db.FindingTraffic, err error) {
	err = s.DB.WithEvidenceTx(ctx, func(tx *sql.Tx) error {
		if err := db.LockFindingEvidenceTx(tx, findingID, nil); err != nil {
			return err
		}
		prepared, err := s.prepare(ctx, refs)
		if err != nil {
			return err
		}
		if err = db.AddFindingTrafficTx(tx, findingID, prepared); err != nil {
			return err
		}
		out, err = db.FindingTrafficTx(tx, findingID)
		return err
	})
	return
}

func (s *Store) WithBinding(ctx context.Context, findingID, bindingID int64, fn func(db.FindingTrafficBinding) error) error {
	return s.DB.WithEvidenceTx(ctx, func(tx *sql.Tx) error {
		list, err := db.FindingTrafficTx(tx, findingID)
		if err != nil {
			return err
		}
		for _, b := range list.Bindings {
			if b.ID == bindingID {
				return fn(b)
			}
		}
		return db.ErrEvidenceNotFound
	})
}

// Binding resolves one binding's metadata under the evidence lock and releases
// the lock before returning. Callers that then stream a body to a client must
// use this instead of WithBinding: verification and copying take time proportional to body size, so a
// large download (or a slow client) holding WithEvidenceTx would block every
// evidence write process-wide. Reading the blob afterwards is safe — blobs are
// content-addressed and GC only reaps unreferenced files after a 24h grace
// period, and an already-open fd survives an unlink regardless.
func (s *Store) Binding(ctx context.Context, findingID, bindingID int64) (db.FindingTrafficBinding, error) {
	var out db.FindingTrafficBinding
	err := s.WithBinding(ctx, findingID, bindingID, func(b db.FindingTrafficBinding) error {
		out = b
		return nil
	})
	return out, err
}

// OpenBody may be called without holding the evidence lock; see Binding.
func (s *Store) OpenBody(snapshot db.TrafficEvidenceSnapshot, side string) (*os.File, int64, error) {
	hash, length := snapshot.ReqHash, snapshot.ReqLen
	if side == "response" {
		hash, length = snapshot.RespHash, snapshot.RespLen
	} else if side != "request" {
		return nil, 0, errors.New("side must be request or response")
	}
	root, err := openEvidenceRoot(s.Dir)
	if err != nil {
		return nil, 0, err
	}
	defer root.Close()
	f, err := openBodyFile(root, hash, length)
	if err != nil {
		return nil, 0, err
	}
	// Return exactly the descriptor whose contents were verified.
	if _, err := copyBodyChecked(io.Discard, f, length, hash); err != nil {
		f.Close()
		return nil, 0, err
	}
	if _, err := f.Seek(0, io.SeekStart); err != nil {
		f.Close()
		return nil, 0, err
	}
	return f, length, nil
}

// CopySnapshots is used by both report downloads and portable task archives.
// The destination owns real copies, never links into either disposable store.
func (s *Store) CopySnapshots(ctx context.Context, snapshots []db.TrafficEvidenceSnapshot, dest string) error {
	return s.DB.WithEvidenceTx(ctx, func(*sql.Tx) error { return s.copySnapshots(snapshots, dest) })
}

func (s *Store) copySnapshots(snapshots []db.TrafficEvidenceSnapshot, dest string) error {
	if len(snapshots) == 0 {
		return nil
	}
	src, err := openEvidenceRoot(s.Dir)
	if err != nil {
		return err
	}
	defer src.Close()
	dst, err := makeEvidenceRoot(dest)
	if err != nil {
		return err
	}
	defer dst.Close()
	seen := make(map[string]int64)
	for _, v := range snapshots {
		for _, side := range []string{"request", "response"} {
			hash, length := v.ReqHash, v.ReqLen
			if side == "response" {
				hash, length = v.RespHash, v.RespLen
			}
			if prior, ok := seen[hash]; ok {
				if prior != length {
					return errors.New("conflicting evidence body lengths")
				}
				continue
			}
			seen[hash] = length
			if err := copySnapshotBody(src, dst, hash, length); err != nil {
				return err
			}
		}
	}
	return nil
}

func (s *Store) InstallSnapshots(ctx context.Context, snapshots []db.TrafficEvidenceSnapshot, source string) error {
	return s.WithInstalledSnapshots(ctx, snapshots, source, func() error { return nil })
}

// WithInstalledSnapshots pins installed bodies for local filesystem work.
// The callback must not acquire another database connection. Task archives
// use RestoreTaskArchive to share the metadata transaction with the installer.
func (s *Store) WithInstalledSnapshots(ctx context.Context, snapshots []db.TrafficEvidenceSnapshot, source string, restore func() error) error {
	return s.DB.WithEvidenceTx(ctx, func(*sql.Tx) error {
		if err := s.installSnapshots(snapshots, source); err != nil {
			return err
		}
		return restore()
	})
}

// RestoreTaskArchive restores the evidence files and their database references
// under one evidence lock, released on the metadata commit or rollback.
func (s *Store) RestoreTaskArchive(ctx context.Context, job *db.TaskArchive, snapshot *db.TaskArchiveSnapshot, source string, llmRecords io.Reader) ([]string, error) {
	return s.DB.RestoreTaskArchiveWithEvidence(ctx, job.ID, snapshot, job.RemainingTimeoutSeconds, llmRecords, func(snapshots []db.TrafficEvidenceSnapshot) error {
		return s.installSnapshots(snapshots, source)
	})
}

// The caller holds the transaction-scoped evidence lock.
func (s *Store) installSnapshots(snapshots []db.TrafficEvidenceSnapshot, source string) error {
	if len(snapshots) == 0 {
		return nil
	}
	src, err := openEvidenceRoot(source)
	if err != nil {
		return err
	}
	defer src.Close()
	seen := make(map[string]int64)
	for _, v := range snapshots {
		if v.ID != db.TrafficSnapshotID(v) {
			return errors.New("archived evidence snapshot metadata hash mismatch")
		}
		for _, body := range []struct {
			hash   string
			length int64
		}{{v.ReqHash, v.ReqLen}, {v.RespHash, v.RespLen}} {
			if prior, ok := seen[body.hash]; ok {
				if prior != body.length {
					return errors.New("conflicting archived evidence body lengths")
				}
				continue
			}
			seen[body.hash] = body.length
			if err := func() error {
				f, err := openBodyFile(src, body.hash, body.length)
				if err != nil {
					return err
				}
				defer f.Close()
				_, err = s.writeBody(f, body.length, body.hash)
				return err
			}(); err != nil {
				return err
			}
		}
	}
	return nil
}

func (s *Store) RunGC(ctx context.Context) {
	timer := time.NewTicker(time.Hour)
	defer timer.Stop()
	for {
		select {
		case <-ctx.Done():
			return
		case now := <-timer.C:
			if err := s.Collect(ctx, now); err != nil && !errors.Is(err, context.Canceled) {
				slog.Error("[evidence] evidence cleanup failed", "err", err)
			}
		}
	}
}
