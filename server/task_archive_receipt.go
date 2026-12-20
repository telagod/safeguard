package server

import (
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"strconv"
	"strings"

	pgdb "github.com/telagod/safeguard/db"
)

const restoreJournalName = "restore-journal.json"

func (s *taskArchiveRestoreFiles) syncJournal(dataDir string) error {
	rel, err := archiveRelUnder(dataDir, filepath.Join(s.extracted, restoreJournalName))
	if err != nil {
		return err
	}
	root, err := os.OpenRoot(dataDir)
	if err != nil {
		return err
	}
	defer root.Close()
	return syncArchiveParents(root, rel)
}

func (s *taskArchiveRestoreFiles) writeJournal(dataDir string, archiveID, taskID int64) error {
	journal := archiveRestoreJournal{ArchiveID: archiveID, TaskID: taskID, ExplorationID: s.explorationID, PackageSHA256: s.packageSHA256, DatabaseRestored: s.databaseRestored, Moves: s.moves}
	if err := validateArchiveRestoreJournal(dataDir, s.extracted, journal); err != nil {
		return err
	}
	data, err := openArchiveRestoreRoot(dataDir)
	if err != nil {
		return err
	}
	defer data.Close()
	dir, err := data.directory(s.extracted, 0)
	if err != nil {
		return err
	}
	defer dir.Close()
	if err := writeArchiveDocumentAt(dir, restoreJournalName, journal); err != nil {
		return err
	}
	return s.syncJournal(dataDir)
}

func readRestoreJournal(dataDir, dir string, pg *pgdb.DB) (archiveRestoreJournal, error) {
	var journal archiveRestoreJournal
	data, err := openArchiveRestoreRoot(dataDir)
	if err != nil {
		return journal, err
	}
	defer data.Close()
	root, err := data.directory(dir, 0)
	if err != nil {
		return journal, err
	}
	defer root.Close()
	if err := readArchiveJournalAt(root, restoreJournalName, &journal); err != nil {
		return journal, err
	}
	// A journal can outlive either the archive or its extraction. Old
	// journals lack an exploration ID. Re-establish it from the manifest
	// or, for a committed receipt rebuilt without files, the restored task.
	for _, move := range journal.Moves {
		if filepath.Dir(filepath.Clean(move.Target)) != filepath.Join(dataDir, "transcripts") {
			continue
		}
		var id int64
		if _, err := root.Lstat("manifest.json"); err == nil {
			var manifest pgdb.TaskArchiveSnapshot
			if err := readArchiveMetadataAt(root, &manifest); err != nil {
				return journal, err
			}
			if manifest.TaskID != journal.TaskID {
				return journal, pgdb.ErrTaskArchiveFormatMismatch
			}
			id = manifest.ExplorationID
		} else if errors.Is(err, os.ErrNotExist) && journal.DatabaseRestored && pg != nil {
			if _, err := pg.IsTaskArchiveRestored(journal.ArchiveID); errors.Is(err, pgdb.ErrTaskArchiveNotFound) {
				// A completed receipt can outlive even the restored task.
				// Its extraction alone may be cleaned, never the live paths.
				journal.Moves = nil
				break
			} else if err != nil {
				return journal, err
			}
			task, err := pg.GetTask(journal.TaskID)
			if err != nil {
				return journal, err
			}
			if task != nil {
				id = task.ExplorationID
			}
		}
		if id <= 0 || (journal.ExplorationID != 0 && id != journal.ExplorationID) {
			return journal, errors.New("cannot confirm restore transcript ownership")
		}
		journal.ExplorationID = id
		break
	}
	return journal, validateArchiveRestoreJournal(dataDir, dir, journal)
}

// PostgreSQL may already be hot while deletion or its acknowledgement is
// still outstanding. Find this job's durable proof without replaying rows or
// discarding the proof merely because the database committed.
func (s *Server) pendingRestoreReceipt(job *pgdb.TaskArchive) (*taskArchiveRestoreFiles, error) {
	entries, err := listRestoreExtractions(s.m.dir)
	if err != nil {
		return nil, err
	}
	var files *taskArchiveRestoreFiles
	for _, entry := range entries {
		if !entry.IsDir() {
			continue
		}
		dir := filepath.Join(taskArchiveRoot(s.m.dir), ".restore", entry.Name())
		journal, err := readRestoreJournal(s.m.dir, dir, s.m.pg)
		if os.IsNotExist(err) {
			continue
		}
		if err != nil {
			return nil, err
		}
		if journal.ArchiveID != job.ID {
			continue
		}
		if files != nil || journal.TaskID != job.TaskID {
			return nil, errors.New("conflicting restore receipts, retain the package for review")
		}
		files = &taskArchiveRestoreFiles{dataDir: s.m.dir, taskID: journal.TaskID, explorationID: journal.ExplorationID, extracted: dir, moves: journal.Moves, packageSHA256: journal.PackageSHA256, databaseRestored: journal.DatabaseRestored}
	}
	if files == nil || files.packageSHA256 == "" {
		return s.rebuildRestoreReceipt(job, files)
	}
	if !strings.EqualFold(files.packageSHA256, job.SHA256) {
		return nil, errors.New("restore receipt does not match the package checksum")
	}
	for _, move := range files.moves {
		if move.LayoutSHA256 == "" || move.ContentSHA256 == "" {
			return nil, errors.New("incomplete restore receipt, retain the package for review")
		}
	}
	// A previous attempt might have deleted this file already. If it is
	// present, do not unlink a different package now occupying its path.
	if !strings.HasPrefix(job.ArchivePath, "s3://") {
		if err := verifyStagedLocalPackage(s.m.dir, job); err != nil && !errors.Is(err, os.ErrNotExist) {
			return nil, fmt.Errorf("cannot confirm local package before cleanup: %w", err)
		}
	}
	// A prior attempt might have failed after replacing an old journal
	// but before syncing all of its ancestors.
	if err := files.syncJournal(s.m.dir); err != nil {
		return nil, err
	}
	return files, nil
}

// Older versions could remove the journal before deleting the package.
// Extract a verified reference copy to private scratch space and compare
// installed bytes without modifying any live file, traffic row or task.
func (s *Server) rebuildRestoreReceipt(job *pgdb.TaskArchive, prior *taskArchiveRestoreFiles) (*taskArchiveRestoreFiles, error) {
	scratch, err := newRestoreExtraction(s.m.dir, fmt.Sprintf("%d-review-", job.ID))
	if err != nil {
		return nil, err
	}
	defer removeArchiveTree(s.m.dir, scratch, false)
	path := job.ArchivePath
	if strings.HasPrefix(path, "s3://") {
		path = filepath.Join(scratch, "download.tar.zst")
		if err := s.archiveStore.Download(s.ctx, job.ArchivePath, path, job.SHA256, job.CompressedSize); err != nil {
			return nil, fmt.Errorf("cannot confirm a previous restore without its verified package, review storage: %w", err)
		}
	}
	files, err := readRestoreReference(s.m.dir, path, scratch, job, prior)
	if err != nil {
		return nil, err
	}
	files.databaseRestored = true
	moves := files.moves
	if err := files.verifyInstalled(false); err != nil {
		return nil, err
	}
	if prior == nil {
		files.extracted, err = newRestoreExtraction(s.m.dir, fmt.Sprintf("%d-receipt-", job.ID))
		if err != nil {
			return nil, err
		}
	}
	for i, move := range moves {
		rel, err := archiveRelUnder(scratch, move.Source)
		if err != nil {
			return nil, err
		}
		moves[i].Source = filepath.Join(files.extracted, rel)
	}
	if err := files.writeJournal(s.m.dir, job.ID, job.TaskID); err != nil {
		return nil, err
	}
	return files, nil
}

// Reconstruct file receipts from a checked package. Both sides of the database
// commit boundary use the same manifest, ownership and layout checks. Only the
// caller that confirmed a database commit can mark this receipt as committed.
func readRestoreReference(dataDir, path, scratch string, job *pgdb.TaskArchive, prior *taskArchiveRestoreFiles) (*taskArchiveRestoreFiles, error) {
	if len(job.SHA256) != 64 {
		return nil, errors.New("cannot rebuild a receipt without the original package checksum")
	}
	var manifest pgdb.TaskArchiveSnapshot
	if err := readRestorePayload(dataDir, path, job.SHA256, scratch, true, &manifest); err != nil {
		return nil, fmt.Errorf("cannot confirm a previous restore without its verified package, review storage: %w", err)
	}
	if manifest.TaskID != job.TaskID || !pgdb.IsTaskArchiveFormatSupported(manifest.FormatVersion) ||
		(job.FormatVersion > 0 && manifest.FormatVersion != job.FormatVersion) {
		return nil, pgdb.ErrTaskArchiveFormatMismatch
	}
	files, err := planArchiveRestoreFiles(dataDir, scratch, strconv.FormatInt(job.TaskID, 10), manifest.ExplorationID)
	if err != nil {
		return nil, err
	}
	files.packageSHA256 = job.SHA256
	if prior == nil {
		return files, nil
	}
	if len(prior.moves) != len(files.moves) ||
		prior.explorationID > 0 && prior.explorationID != manifest.ExplorationID ||
		prior.packageSHA256 != "" && !strings.EqualFold(prior.packageSHA256, job.SHA256) {
		return nil, errors.New("previous restore plan does not match the package")
	}
	files.extracted = prior.extracted
	for i, move := range prior.moves {
		expected := &files.moves[i]
		if move.Target != expected.Target ||
			move.LayoutSHA256 != "" && move.LayoutSHA256 != expected.LayoutSHA256 ||
			move.ContentSHA256 != "" && move.ContentSHA256 != expected.ContentSHA256 {
			return nil, errors.New("previous restore receipt does not match the package")
		}
		expected.WorkspaceToken = move.WorkspaceToken
	}
	return files, nil
}

// Startup must not treat an old journal as authority to delete new files.
// A remote restore leaves its downloaded package in the private extraction,
// so even legacy rollback can verify the reference without a network request.
func (s *taskArchiveRestoreFiles) confirmRollbackReceipts(pg *pgdb.DB, archiveID int64) error {
	if len(s.moves) == 0 {
		return nil
	}
	job, err := pg.GetTaskArchive(archiveID)
	if err != nil {
		return err
	}
	if job == nil || job.TaskID != s.taskID || s.packageSHA256 != "" && !strings.EqualFold(s.packageSHA256, job.SHA256) {
		return errors.New("cannot confirm ownership of restore journal, preserving files")
	}
	for _, move := range s.moves {
		if move.ContentSHA256 != "" && move.LayoutSHA256 != "" {
			continue
		}
		path := job.ArchivePath
		if strings.HasPrefix(path, "s3://") {
			path = filepath.Join(s.extracted, "download.tar.zst")
		} else if err := validateArchivePath(s.dataDir, path); err != nil {
			return err
		}
		scratch, err := newRestoreExtraction(s.dataDir, fmt.Sprintf("%d-rollback-", archiveID))
		if err != nil {
			return err
		}
		ref, err := readRestoreReference(s.dataDir, path, scratch, job, s)
		if err := errors.Join(err, removeArchiveTree(s.dataDir, scratch, false)); err != nil {
			return err
		}
		for i := range ref.moves {
			s.moves[i].LayoutSHA256 = ref.moves[i].LayoutSHA256
			s.moves[i].ContentSHA256 = ref.moves[i].ContentSHA256
		}
		break
	}
	return nil
}
