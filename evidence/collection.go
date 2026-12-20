package evidence

import (
	"context"
	"database/sql"
	"errors"
	"io/fs"
	"os"
	"path/filepath"
	"strings"
	"time"
)

const bodyGracePeriod = 24 * time.Hour

// Commit the metadata pass first. Failed metadata cleanup must never remove
// files still named by the rolled-back snapshot. Reacquire the same lock and
// reread live references so an intervening restore is also protected.
func (s *Store) Collect(ctx context.Context, now time.Time) error {
	err := s.DB.WithEvidenceTx(ctx, func(tx *sql.Tx) error {
		if _, err := tx.ExecContext(ctx, `UPDATE traffic_evidence_snapshots s SET unreferenced_at=$1
WHERE unreferenced_at IS NULL AND NOT EXISTS(SELECT 1 FROM finding_traffic_bindings b WHERE b.snapshot_id=s.id)`, now); err != nil {
			return err
		}
		_, err := tx.ExecContext(ctx, `DELETE FROM traffic_evidence_snapshots s WHERE unreferenced_at<$1
AND NOT EXISTS(SELECT 1 FROM finding_traffic_bindings b WHERE b.snapshot_id=s.id)`, now.Add(-bodyGracePeriod))
		return err
	})
	if err != nil {
		return err
	}
	return s.DB.WithEvidenceTx(ctx, func(tx *sql.Tx) error { return s.collectFiles(ctx, tx, now) })
}

// Both sides of the merge use byte order. The two-character shard and file
// name give the same order as a lower-case hex digest. Walk one shard at a
// time and hold just one live digest, not a Go map of the entire archive.
func (s *Store) collectFiles(ctx context.Context, tx *sql.Tx, now time.Time) error {
	root, err := openEvidenceRoot(s.Dir)
	if os.IsNotExist(err) {
		return nil
	}
	if err != nil {
		return err
	}
	defer root.Close()
	var refs *sql.Rows
	defer func() {
		if refs != nil {
			_ = refs.Close()
		}
	}()
	var current, prior string
	exhausted := false
	referenced := func(hash string) (bool, error) {
		if hash <= prior {
			return false, errors.New("evidence collection order changed")
		}
		prior = hash
		if refs == nil {
			// No query is needed until there is an old, canonical body to check.
			var err error
			refs, err = tx.QueryContext(ctx, `SELECT req_hash COLLATE "C" FROM traffic_evidence_snapshots
       UNION SELECT resp_hash COLLATE "C" FROM traffic_evidence_snapshots ORDER BY 1`)
			if err != nil {
				return false, err
			}
		}
		for !exhausted && current < hash {
			if !refs.Next() {
				if err := refs.Err(); err != nil {
					return false, err
				}
				exhausted = true
				break
			}
			if err := refs.Scan(&current); err != nil {
				return false, err
			}
		}
		return current == hash, nil
	}
	for _, tree := range []string{"blobs", ".staging"} {
		err := fs.WalkDir(root.FS(), tree, func(name string, entry fs.DirEntry, err error) error {
			if os.IsNotExist(err) {
				return nil
			}
			if err != nil {
				return err
			}
			if err := ctx.Err(); err != nil {
				return err
			}
			if entry.IsDir() || !entry.Type().IsRegular() {
				return nil
			}
			info, err := entry.Info()
			if err != nil {
				return err
			}
			if !info.Mode().IsRegular() || now.Sub(info.ModTime()) < bodyGracePeriod {
				return nil
			}
			rel := filepath.FromSlash(name)
			if tree == "blobs" {
				hash := strings.TrimSuffix(entry.Name(), ".bin")
				expected, err := hashPath("", hash)
				if err != nil || rel != expected {
					return nil
				}
				live, err := referenced(hash)
				if err != nil || live {
					return err
				}
			} else if !strings.HasPrefix(name, ".staging/body-") || filepath.Dir(rel) != ".staging" {
				return nil
			}
			latest, err := root.Lstat(rel)
			if os.IsNotExist(err) {
				return nil
			}
			if err != nil {
				return err
			}
			if !os.SameFile(info, latest) || !info.ModTime().Equal(latest.ModTime()) {
				return nil
			}
			if err := ctx.Err(); err != nil {
				return err
			}
			return root.Remove(rel)
		})
		if err != nil {
			return err
		}
	}
	return nil
}
