package server

import (
	"archive/tar"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"io/fs"
	"log"
	"os"
	"path/filepath"
	"slices"
	"strconv"
	"strings"
	"syscall"

	"github.com/klauspost/compress/zstd"
	"github.com/telagod/safeguard/agent"
	pgdb "github.com/telagod/safeguard/db"
	"github.com/telagod/safeguard/internal/localfiles"
)

const (
	archiveDirMode  = 0o700
	archiveFileMode = 0o600
	maxArchiveFiles = 1_000_000
	maxArchiveBytes = int64(1 << 47) // 128 TiB safety ceiling for corrupt headers.
)

// taskArchiveBeforeOpenHook is an optional test hook invoked with the payload-relative
// name of each regular file immediately before writeTaskArchivePackage opens it,
// allowing deterministic TOCTOU regression tests (always nil in production).
var taskArchiveBeforeOpenHook func(name string)

type archiveFileMove struct {
	WorkspaceToken string `json:"workspace_stage,omitempty"`
	Source         string `json:"source"`
	Relative       string `json:"relative"`
}

type archiveStageJournal struct {
	ArchiveID int64             `json:"archive_id"`
	TaskID    string            `json:"task_id"`
	Moves     []archiveFileMove `json:"moves"`
}

type archiveRestoreJournal struct {
	ArchiveID        int64                 `json:"archive_id"`
	TaskID           int64                 `json:"task_id"`
	ExplorationID    int64                 `json:"exploration_id,omitempty"`
	PackageSHA256    string                `json:"package_sha256,omitempty"`
	DatabaseRestored bool                  `json:"database_restored,omitempty"`
	Moves            []restoredArchivePath `json:"moves"`
}

type taskArchiveFileStage struct {
	dataDir string
	root    string
	payload string
	journal archiveStageJournal
	done    bool
}

type restoredArchivePath struct {
	LayoutSHA256   string `json:"layout_sha256,omitempty"`
	ContentSHA256  string `json:"content_sha256,omitempty"`
	WorkspaceToken string `json:"workspace_stage,omitempty"`
	Source         string
	Target         string
}

type taskArchiveRestoreFiles struct {
	dataDir          string
	taskID           int64
	explorationID    int64
	extracted        string
	moves            []restoredArchivePath
	packageSHA256    string
	databaseRestored bool
	done             bool
}

// A failed write must leave the last good journal intact. Do not open an
// existing path for truncation. The sibling file is private until renamed.
func writeArchiveDocument(path string, value any) error {
	parent, err := os.OpenRoot(filepath.Dir(path))
	if err != nil {
		return err
	}
	defer parent.Close()
	return writeArchiveDocumentAt(parent, filepath.Base(path), value)
}

func writeArchiveDocumentAt(parent *os.Root, name string, value any) error {
	if info, err := parent.Lstat(name); err == nil {
		if !info.Mode().IsRegular() || !localfiles.SingleLink(nil, info) {
			return errPathEscape
		}
	} else if !os.IsNotExist(err) {
		return err
	}
	tmp := ".archive-document-" + newWorkspaceStage()
	f, err := parent.OpenFile(tmp, os.O_CREATE|os.O_EXCL|os.O_WRONLY, archiveFileMode)
	if err != nil {
		return err
	}
	defer parent.Remove(tmp)
	if snapshot, ok := value.(*pgdb.TaskArchiveSnapshot); ok {
		err = writeArchiveMetadata(f, snapshot)
	} else {
		err = json.NewEncoder(f).Encode(value)
	}
	if err != nil {
		_ = f.Close()
		return err
	}
	if err := errors.Join(f.Sync(), f.Close()); err != nil {
		return err
	}
	if err := parent.Rename(tmp, name); err != nil {
		return err
	}
	return syncArchiveDirectory(parent, ".")
}

func writeArchiveJournal(path string, value any) error {
	if err := writeArchiveDocument(path, value); err != nil {
		return err
	}
	return syncDir(filepath.Dir(filepath.Dir(path)))
}

func readArchiveJournalAt(dir *os.Root, name string, value any) (err error) {
	f, err := localfiles.OpenRegular(dir, name, nil)
	if err != nil {
		return err
	}
	defer func() { err = errors.Join(err, f.Close()) }()
	dec := json.NewDecoder(f)
	if err := dec.Decode(value); err != nil {
		return err
	}
	if _, err := dec.Token(); !errors.Is(err, io.EOF) {
		return errors.New("unexpected trailing archive journal data")
	}
	return nil
}

func taskArchiveRoot(dataDir string) string {
	return filepath.Join(dataDir, "archives", "tasks")
}

func taskArchivePath(dataDir string, archiveID int64, taskID string) string {
	return filepath.Join(taskArchiveRoot(dataDir), fmt.Sprintf("task-%s-%d.tar.zst", taskID, archiveID))
}

func stageTaskArchiveFiles(dataDir string, archiveID int64, taskID string, explorationID int64) (*taskArchiveFileStage, error) {
	if archiveID <= 0 || !isValidArchiveTaskID(taskID) {
		return nil, errors.New("invalid archive staging identifiers")
	}
	data, err := openArchiveRestoreRoot(dataDir)
	if err != nil {
		return nil, err
	}
	defer data.Close()
	root := filepath.Join(taskArchiveRoot(dataDir), ".staging", strconv.FormatInt(archiveID, 10))
	stage := &taskArchiveFileStage{dataDir: dataDir, root: root, payload: filepath.Join(root, "payload")}
	dir, err := data.directory(root, archiveDirMode)
	if err != nil {
		return nil, err
	}
	defer dir.Close()
	err = readArchiveJournalAt(dir, "journal.json", &stage.journal)
	resume := err == nil
	if resume {
		if err := validateArchiveStageJournal(dataDir, archiveID, taskID, explorationID, stage.journal); err != nil {
			return nil, fmt.Errorf("invalid task archive staging journal: %w", err)
		}
	} else if !errors.Is(err, fs.ErrNotExist) {
		return nil, fmt.Errorf("read task archive staging journal: %w", err)
	}
	files, err := localfiles.OpenDir(dir, filepath.Join("payload", "files"), archiveDirMode)
	if err != nil {
		return nil, err
	}
	if err := files.Close(); err != nil {
		return nil, err
	}
	if resume {
		// The journal is written before the first rename, so its presence does not mean
		// the payload is complete: a previous round may have failed mid-loop with a
		// rollback that itself errored, which leaves the root in place. Replay the moves
		// rather than packaging a payload that is missing transcripts or workspace files.
		if err := stage.applyMoves(); err != nil {
			_ = stage.rollback()
			return nil, err
		}
		return stage, nil
	}
	stage.journal = archiveStageJournal{ArchiveID: archiveID, TaskID: taskID}
	targets := []archiveFileMove{}
	taskDir := filepath.Join(dataDir, "tasks", taskID)
	if info, err := data.entry(taskDir); err == nil {
		if !info.IsDir() {
			return nil, errPathEscape
		}
		targets = append(targets, archiveFileMove{Source: taskDir, WorkspaceToken: newWorkspaceStage(), Relative: filepath.Join("files", "tasks", taskID)})
	} else if !os.IsNotExist(err) {
		return nil, err
	}
	// The command-output spills of the task are packed and deleted with it.
	spillDir := agent.TaskSpillDir(dataDir, taskID)
	if info, err := data.entry(spillDir); err == nil {
		if !info.IsDir() {
			return nil, errPathEscape
		}
		targets = append(targets, archiveFileMove{Source: spillDir, Relative: filepath.Join("files", "spill", "tasks", taskID)})
	} else if !os.IsNotExist(err) {
		return nil, err
	}
	transcriptDir := filepath.Join(dataDir, "transcripts")
	entries, err := data.entries(transcriptDir)
	if err != nil {
		return nil, err
	}
	prefix := fmt.Sprintf("exp%d-", explorationID)
	for _, entry := range entries {
		name := entry.Name()
		if !strings.HasPrefix(name, prefix) || (!entry.IsDir() && !strings.HasSuffix(name, ".jsonl")) {
			continue
		}
		targets = append(targets, archiveFileMove{
			Source: filepath.Join(transcriptDir, name), Relative: filepath.Join("files", "transcripts", name),
		})
	}
	// Persist the complete plan before the first rename. Recovery can therefore
	// roll back any prefix of the moves after an abrupt process termination.
	stage.journal.Moves = targets
	if err := writeArchiveDocumentAt(dir, "journal.json", stage.journal); err != nil {
		_ = stage.rollback()
		return nil, err
	}
	if err := stage.applyMoves(); err != nil {
		_ = stage.rollback()
		return nil, err
	}
	return stage, nil
}

// archiveRelUnder returns path as a clean name relative to root, refusing
// names that are not strictly beneath root. Both the staging source and the
// payload destination live under the data directory, so a single os.Root can
// anchor every rename.
func archiveRelUnder(root, path string) (string, error) {
	rel, err := filepath.Rel(filepath.Clean(root), filepath.Clean(path))
	if err != nil {
		return "", err
	}
	if rel == "." || rel == ".." || strings.HasPrefix(rel, ".."+string(filepath.Separator)) || filepath.IsAbs(rel) {
		return "", fmt.Errorf("path %s escapes %s", path, root)
	}
	return rel, nil
}

// applyMoves performs the renames recorded in the journal. Entries already sitting
// in the payload are skipped, so an interrupted staging round can be resumed in
// place without moving anything twice. The renames run through
// os.OpenRoot(dataDir) so a path component swapped for an escaping symlink after
// validation cannot move data outside the data directory.
func (s *taskArchiveFileStage) applyMoves() error {
	return s.applyMovesWithSync(syncArchiveParents)
}

func (s *taskArchiveFileStage) applyMovesWithSync(flush func(*os.Root, ...string) error) error {
	dataDir := s.resolvedDataDir()
	if err := validateArchiveStageJournal(dataDir, 0, "", 0, s.journal); err != nil {
		return fmt.Errorf("invalid task archive staging journal: %w", err)
	}
	data, err := openArchiveRestoreRoot(dataDir)
	if err != nil {
		return err
	}
	defer data.Close()
	root := data.Root
	// The staging chain itself can be new. Make its journal reachable after
	// a crash before moving even the first source, including on a retry.
	reservation, err := archiveRelUnder(dataDir, filepath.Join(s.root, "journal.json"))
	if err != nil {
		return err
	}
	if err := flush(root, reservation); err != nil {
		return err
	}
	prepared := make(map[string]bool)
	var moved []string
	for _, move := range s.journal.Moves {
		target := filepath.Join(s.payload, move.Relative)
		destinationRel, err := archiveRelUnder(dataDir, target)
		if err != nil {
			return err
		}
		sourceRel, err := archiveRelUnder(dataDir, move.Source)
		if err != nil {
			return err
		}
		moved = append(moved, destinationRel, sourceRel)
		if _, err := data.entry(target); err == nil {
			if _, err := data.entry(move.Source); !errors.Is(err, fs.ErrNotExist) {
				return fmt.Errorf("archive source and staged copy conflict: %s", move.Source)
			}
			continue
		} else if !errors.Is(err, fs.ErrNotExist) {
			return err
		}
		if move.WorkspaceToken != "" {
			if _, err := data.entry(filepath.Join(dataDir, archiveWorkspaceStage(move.WorkspaceToken))); err == nil {
				if err := stageWorkspaceOnVolume(root, sourceRel, destinationRel, move.WorkspaceToken); err != nil {
					return err
				}
				continue
			} else if !errors.Is(err, fs.ErrNotExist) {
				return err
			}
		}
		if _, err := data.entry(move.Source); err != nil {
			return fmt.Errorf("planned archive source is unavailable: %w", err)
		}
		if parent := filepath.Dir(destinationRel); parent != "." && !prepared[parent] {
			dir, err := data.directory(filepath.Dir(target), archiveDirMode)
			if err != nil {
				return err
			}
			if err := dir.Close(); err != nil {
				return err
			}
			if err := flush(root, destinationRel); err != nil {
				return err
			}
			prepared[parent] = true
		}
		err = data.move(move.Source, target, 0)
		if errors.Is(err, syscall.EXDEV) && move.WorkspaceToken != "" {
			err = stageWorkspaceOnVolume(root, sourceRel, destinationRel, move.WorkspaceToken)
		}
		if err != nil {
			return fmt.Errorf("stage task archive path %s: %w", move.Source, err)
		}
	}
	return flush(root, moved...)
}

func (s *taskArchiveFileStage) rollback() error {
	if s == nil || s.done {
		return nil
	}
	err := s.rollbackFiles()
	if err == nil {
		err = removeArchiveTree(s.resolvedDataDir(), s.root, false)
	}
	s.done = err == nil
	return err
}

// Keep the journal until the caller has also cleaned temporary packages.
// Like applyMoves, every rename runs through os.OpenRoot(dataDir) so a swapped
// path component cannot restore data outside the data directory.
func (s *taskArchiveFileStage) rollbackFiles() error {
	return s.rollbackWithPrivilege(ExecPrivilege{})
}

func (s *taskArchiveFileStage) rollbackWithPrivilege(priv ExecPrivilege) error {
	dataDir := s.resolvedDataDir()
	if err := validateArchiveStageJournal(dataDir, 0, "", 0, s.journal); err != nil {
		return fmt.Errorf("invalid task archive staging journal: %w", err)
	}
	data, err := openArchiveRestoreRoot(dataDir)
	if err != nil {
		return err
	}
	defer data.Close()
	var errs []error
	var restored []string
	for _, move := range slices.Backward(s.journal.Moves) {
		staged := filepath.Join(s.payload, move.Relative)
		stagedRel, err := archiveRelUnder(dataDir, staged)
		if err != nil {
			errs = append(errs, err)
			continue
		}
		if move.WorkspaceToken != "" {
			local := archiveWorkspaceStage(move.WorkspaceToken)
			if _, err := data.entry(filepath.Join(dataDir, local)); err == nil {
				stagedRel = local
				staged = filepath.Join(dataDir, local)
			} else if !errors.Is(err, fs.ErrNotExist) {
				errs = append(errs, err)
				continue
			}
		}
		sourceRel, err := archiveRelUnder(dataDir, move.Source)
		if err != nil {
			errs = append(errs, err)
			continue
		}
		before, err := data.entry(staged)
		if errors.Is(err, fs.ErrNotExist) {
			if _, err := data.entry(move.Source); err != nil {
				errs = append(errs, fmt.Errorf("archive source and staged copy unavailable: %w", err))
			}
			continue
		} else if err != nil {
			errs = append(errs, err)
			continue
		}
		volume := filepath.Dir(sourceRel)
		if priv.Enabled && volume != "transcripts" {
			parent, err := data.directory(filepath.Dir(staged), 0)
			if err == nil {
				err = errors.Join(repairRecoveredDirectory(parent, filepath.Base(staged), before, volume, priv), parent.Close())
			}
			if err != nil {
				errs = append(errs, err)
				continue
			}
		}
		if err := data.moveIfSame(staged, move.Source, 0o755, before); err != nil {
			errs = append(errs, err)
		} else {
			restored = append(restored, sourceRel, stagedRel)
		}
	}
	return errors.Join(errors.Join(errs...), syncArchiveParents(data.Root, restored...))
}

func (s *taskArchiveFileStage) commit() error {
	if s == nil || s.done {
		return nil
	}
	if err := s.removeLocalStage(); err != nil {
		return err
	}
	err := removeArchiveTree(s.resolvedDataDir(), s.root, false)
	s.done = err == nil
	return err
}

// Plan from the extracted files alone. A legacy cleanup retry can compare
// this plan against live files without installing anything a second time.
func planArchiveRestoreFiles(dataDir, extractedDir, taskID string, explorationID int64) (*taskArchiveRestoreFiles, error) {
	if !isValidArchiveTaskID(taskID) {
		return nil, fmt.Errorf("invalid restore task id %q", taskID)
	}
	numericTaskID, _ := strconv.ParseInt(taskID, 10, 64)
	root, err := openArchiveRestoreRoot(dataDir)
	if err != nil {
		return nil, err
	}
	defer root.Close()
	extracted, err := root.directory(extractedDir, 0)
	if err != nil {
		return nil, err
	}
	defer extracted.Close()
	sources := []restoredArchivePath{}
	workspace := filepath.Join(extractedDir, "files", "tasks", taskID)
	taskDir := filepath.Join(dataDir, "tasks", taskID)
	if st, err := root.entry(workspace); err == nil {
		if !st.IsDir() {
			return nil, errPathEscape
		}
		sources = append(sources, restoredArchivePath{Source: workspace, Target: taskDir})
	} else if !errors.Is(err, fs.ErrNotExist) {
		return nil, err
	}
	spill := filepath.Join(extractedDir, "files", "spill", "tasks", taskID)
	spillDir := agent.TaskSpillDir(dataDir, taskID)
	if st, err := root.entry(spill); err == nil {
		if !st.IsDir() {
			return nil, errPathEscape
		}
		sources = append(sources, restoredArchivePath{Source: spill, Target: spillDir})
	} else if !errors.Is(err, fs.ErrNotExist) {
		return nil, err
	}
	transcripts := filepath.Join(extractedDir, "files", "transcripts")
	dir, err := localfiles.OpenDir(extracted, filepath.Join("files", "transcripts"), 0)
	if err != nil && !errors.Is(err, fs.ErrNotExist) {
		return nil, err
	}
	if dir != nil {
		entries, err := fs.ReadDir(dir.FS(), ".")
		if err := errors.Join(err, dir.Close()); err != nil {
			return nil, err
		}
		if len(entries) > 0 && explorationID == 0 {
			// Standalone file installs do not receive the already checked snapshot.
			var manifest pgdb.TaskArchiveSnapshot
			if err := readArchiveMetadataAt(extracted, &manifest); err != nil {
				return nil, err
			}
			if manifest.TaskID != numericTaskID {
				return nil, pgdb.ErrTaskArchiveFormatMismatch
			}
			explorationID = manifest.ExplorationID
		}
		for _, entry := range entries {
			if !restoreTranscriptName(entry.Name(), explorationID) || (!entry.IsDir() && !strings.HasSuffix(entry.Name(), ".jsonl")) {
				return nil, fmt.Errorf("%w: invalid transcript for exploration %d", pgdb.ErrTaskArchiveFormatMismatch, explorationID)
			}
			sources = append(sources, restoredArchivePath{
				Source: filepath.Join(transcripts, entry.Name()), Target: filepath.Join(dataDir, "transcripts", entry.Name()),
			})
		}
	}
	var reader archiveReceiptReader
	for i, move := range sources {
		layout, digest, err := reader.fingerprint(root, move.Source, false, true)
		if err != nil {
			return nil, err
		}
		sources[i].LayoutSHA256 = layout
		sources[i].ContentSHA256 = digest
	}
	return &taskArchiveRestoreFiles{dataDir: dataDir, taskID: numericTaskID, explorationID: explorationID, extracted: extractedDir, moves: sources}, nil
}

func restoreTranscriptName(name string, explorationID int64) bool {
	return explorationID > 0 && !strings.ContainsAny(name, "/\\") &&
		strings.HasPrefix(name, "exp"+strconv.FormatInt(explorationID, 10)+"-")
}

func installTaskArchiveFiles(dataDir, extractedDir, taskID string, archiveID int64, priv ExecPrivilege) (*taskArchiveRestoreFiles, error) {
	return installArchivePackageFiles(dataDir, extractedDir, taskID, archiveID, priv, "")
}

func installArchivePackageFiles(dataDir, extractedDir, taskID string, archiveID int64, priv ExecPrivilege, packageSHA256 string) (*taskArchiveRestoreFiles, error) {
	stage, err := planArchiveRestoreFiles(dataDir, extractedDir, taskID, 0)
	if err != nil {
		return nil, err
	}
	return stage.install(archiveID, priv, packageSHA256)
}

func (stage *taskArchiveRestoreFiles) install(archiveID int64, priv ExecPrivilege, packageSHA256 string) (*taskArchiveRestoreFiles, error) {
	root, err := stage.openRoot()
	if err != nil {
		return nil, err
	}
	defer root.Close()
	sources := stage.moves
	dataDir, taskID := stage.dataDir, strconv.FormatInt(stage.taskID, 10)
	taskDir := filepath.Join(dataDir, "tasks", taskID)
	spillDir := agent.TaskSpillDir(dataDir, taskID)
	hasWorkspace, hasSpill := false, false
	for i, move := range sources {
		switch move.Target {
		case taskDir:
			sources[i].WorkspaceToken = newWorkspaceStage()
			hasWorkspace = true
		case spillDir:
			hasSpill = true
		}
		if _, err := root.entry(move.Target); err == nil {
			return nil, fmt.Errorf("restore destination already exists: %s", move.Target)
		} else if !errors.Is(err, fs.ErrNotExist) {
			return nil, err
		}
	}
	stage.packageSHA256 = packageSHA256
	if err := stage.writeJournal(dataDir, archiveID, stage.taskID); err != nil {
		return nil, err
	}
	for _, move := range sources {
		err := root.move(move.Source, move.Target, 0o755)
		if errors.Is(err, syscall.EXDEV) && move.WorkspaceToken != "" {
			err = root.installWorkspaceOnVolume(move)
		}
		if err != nil {
			return nil, errors.Join(err, stage.rollback())
		}
	}
	if hasWorkspace {
		if err := root.checkDirectory(taskDir); err != nil {
			return nil, errors.Join(err, stage.rollback())
		}
		if err := shareRestoredTaskDir(priv, taskDir); err != nil {
			return nil, errors.Join(fmt.Errorf("restore the run directory ownership of %s: %w", taskDir, err), stage.rollback())
		}
	}
	if hasSpill {
		if err := root.checkDirectory(spillDir); err != nil {
			return nil, errors.Join(err, stage.rollback())
		}
		if err := shareRestoredSpillDir(priv, spillDir); err != nil {
			return nil, errors.Join(fmt.Errorf("restore the spill directory ownership of %s: %w", spillDir, err), stage.rollback())
		}
	}
	if err := stage.verifyInstalled(true); err != nil {
		return nil, errors.Join(err, stage.rollback())
	}
	if err := syncArchiveMoves(dataDir, sources); err != nil {
		return nil, errors.Join(err, stage.rollback())
	}
	return stage, nil
}

func (s *taskArchiveRestoreFiles) rollback() error {
	if s == nil || s.done {
		return nil
	}
	root, err := s.openRoot()
	if err != nil {
		return err
	}
	defer root.Close()
	var errs []error
	var reader archiveReceiptReader
	for _, move := range slices.Backward(s.moves) {
		if handled, err := move.finishWorkspaceCopy(root, false); handled {
			if err != nil {
				errs = append(errs, err)
			}
			continue
		}
		if _, err := root.entry(move.Target); errors.Is(err, fs.ErrNotExist) {
			// Never discard a previously rolled-back copy that was changed
			// while the process was down. A missing source is harmless when
			// this journal has no installed entry left to remove.
			if _, err := root.entry(move.Source); err == nil {
				if err := reader.verifyPath(root, move, move.Source, false); err != nil {
					errs = append(errs, err)
				}
			} else if !errors.Is(err, fs.ErrNotExist) {
				errs = append(errs, err)
			}
			continue
		} else if err != nil {
			errs = append(errs, err)
			continue
		}
		before, err := reader.rollbackEntry(root, move, false)
		if err == nil {
			err = root.moveIfSame(move.Target, move.Source, archiveDirMode, before)
		}
		if err != nil {
			errs = append(errs, err)
		}
	}
	s.done = len(errs) == 0
	return errors.Join(errs...)
}

func (s *taskArchiveRestoreFiles) confirmInstall() error {
	if err := s.verifyInstalled(false); err != nil {
		return err
	}
	root, err := s.openRoot()
	if err != nil {
		return err
	}
	defer root.Close()
	for _, move := range s.moves {
		if _, err := move.finishWorkspaceCopy(root, true); err != nil {
			return err
		}
	}
	return nil
}

func (s *taskArchiveRestoreFiles) commit() error {
	if s == nil || s.done {
		return nil
	}
	if err := s.confirmInstall(); err != nil {
		return err
	}
	return s.release()
}

func (s *taskArchiveRestoreFiles) release() error {
	if err := removeArchiveTree(s.resolvedDataDir(), s.extracted, false); err != nil {
		return err
	}
	s.done = true
	return nil
}

// recoverTaskArchiveRestoreStages resolves file installs left by an interrupted
// restore. If PostgreSQL committed, installed files are authoritative and only
// the extraction directory is stale. Otherwise all completed renames are moved
// back so the persistent restore job can retry from a clean target.
func recoverTaskArchiveRestoreStages(dataDir string, pg *pgdb.DB) error {
	parent := filepath.Join(taskArchiveRoot(dataDir), ".restore")
	entries, err := listRestoreExtractions(dataDir)
	if os.IsNotExist(err) {
		return nil
	}
	if err != nil {
		return err
	}
	var errs []error
	for _, entry := range entries {
		if !entry.IsDir() {
			continue
		}
		root := filepath.Join(parent, entry.Name())
		journal, err := readRestoreJournal(dataDir, root, pg)
		if os.IsNotExist(err) {
			// Extraction was interrupted before any destination rename.
			if err := removeArchiveTree(dataDir, root, true); err != nil {
				errs = append(errs, err)
			}
			continue
		}
		if err != nil {
			errs = append(errs, fmt.Errorf("invalid task archive restore journal in %s: %w", entry.Name(), err))
			continue
		}
		restored, err := pg.IsTaskArchiveRestored(journal.ArchiveID)
		pending := err == nil && restored
		if journal.DatabaseRestored && errors.Is(err, pgdb.ErrTaskArchiveNotFound) {
			// Finalization already removed the stub. The task may since have
			// changed or been archived again. Never roll its live paths back.
			if err := removeArchiveTree(dataDir, root, false); err != nil {
				errs = append(errs, err)
			}
			continue
		}
		if errors.Is(err, pgdb.ErrTaskArchiveNotFound) && journal.TaskID > 0 {
			task, taskErr := pg.GetTask(journal.TaskID)
			if taskErr != nil {
				errs = append(errs, taskErr)
				continue
			}
			restored = task != nil
			err = nil
		}
		if err != nil {
			errs = append(errs, err)
			continue
		}
		stage := &taskArchiveRestoreFiles{dataDir: dataDir, taskID: journal.TaskID, explorationID: journal.ExplorationID, extracted: root, moves: journal.Moves, packageSHA256: journal.PackageSHA256}
		if pending {
			// Recovery of the database is complete but the package may still
			// need to be consumed. Never drop its installation receipt here.
			if err := stage.verifyInstalled(false); err != nil {
				errs = append(errs, err)
			}
			continue
		}
		if journal.DatabaseRestored {
			errs = append(errs, fmt.Errorf("restore receipt and database disagree for archive %d", journal.ArchiveID))
			continue
		}
		if restored {
			if err := stage.commit(); err != nil {
				errs = append(errs, err)
			}
			continue
		}
		if err := stage.confirmRollbackReceipts(pg, journal.ArchiveID); err != nil {
			errs = append(errs, err)
			continue
		}
		if err := stage.rollback(); err != nil {
			errs = append(errs, err)
			continue
		}
		if err := removeArchiveTree(dataDir, root, false); err != nil {
			errs = append(errs, err)
		}
	}
	return errors.Join(errs...)
}

// recoverTaskArchiveStages resolves file renames left by an interrupted archive.
// A committed cold task already has a verified package, so stale staging can be
// discarded; otherwise files are moved back before the persistent job retries.
func recoverTaskArchiveStages(dataDir string, pg *pgdb.DB, priv ExecPrivilege) error {
	data, err := openArchiveRestoreRoot(dataDir)
	if os.IsNotExist(err) {
		return nil
	}
	if err != nil {
		return err
	}
	defer data.Close()
	parent := filepath.Join(taskArchiveRoot(dataDir), ".staging")
	entries, err := data.entries(parent)
	if err != nil {
		return err
	}
	var errs []error
	for _, entry := range entries {
		if !entry.IsDir() {
			continue
		}
		root := filepath.Join(parent, entry.Name())
		dir, err := data.directory(root, 0)
		if err != nil {
			errs = append(errs, err)
			continue
		}
		var journal archiveStageJournal
		err = readArchiveJournalAt(dir, "journal.json", &journal)
		if closeErr := dir.Close(); closeErr != nil {
			errs = append(errs, errors.Join(err, closeErr))
			continue
		}
		if errors.Is(err, fs.ErrNotExist) {
			// Only an empty reservation is disposable. A missing journal
			// with payload files could otherwise erase the last copy.
			files, readErr := data.entries(filepath.Join(root, "payload", "files"))
			if readErr != nil {
				errs = append(errs, readErr)
				continue
			}
			if len(files) > 0 {
				errs = append(errs, fmt.Errorf("archive staging %s contains files without a recovery journal", entry.Name()))
				continue
			}
			if err := removeArchiveTree(dataDir, root, false); err != nil {
				errs = append(errs, err)
			}
			continue
		}
		if err != nil {
			errs = append(errs, err)
			continue
		}
		dirArchiveID, idErr := strconv.ParseInt(entry.Name(), 10, 64)
		if idErr != nil || dirArchiveID <= 0 {
			errs = append(errs, fmt.Errorf("invalid archive staging directory name %q", entry.Name()))
			continue
		}
		if err := validateArchiveStageJournal(dataDir, dirArchiveID, "", 0, journal); err != nil {
			errs = append(errs, fmt.Errorf("invalid task archive staging journal in %s: %w", entry.Name(), err))
			continue
		}
		archive, getErr := pg.GetTaskArchive(journal.ArchiveID)
		if getErr != nil {
			errs = append(errs, getErr)
			continue
		}
		if archive != nil {
			if expectedTID := strconv.FormatInt(archive.TaskID, 10); expectedTID != journal.TaskID {
				errs = append(errs, fmt.Errorf("staging journal task_id %q does not match archive task_id %q", journal.TaskID, expectedTID))
				continue
			}
		}
		stage := &taskArchiveFileStage{dataDir: dataDir, root: root, payload: filepath.Join(root, "payload"), journal: journal}
		if archive != nil && (archive.ArchivedAt != nil || archive.State == pgdb.ArchiveReady ||
			archive.State == pgdb.RestoreQueued || archive.State == pgdb.Restoring || archive.State == pgdb.RestoreFailed ||
			archive.State == pgdb.DeleteQueued || archive.State == pgdb.Deleting || archive.State == pgdb.DeleteFailed) &&
			(archive.ArchivePath == "" || archive.SHA256 == "") {
			errs = append(errs, fmt.Errorf("retain archive %d staging, committed package location or checksum missing", archive.ID))
			continue
		}
		if archive != nil && archive.ArchivePath != "" && archive.SHA256 != "" {
			// A saved database location alone cannot prove that the local
			// package survived a crash. Preserve the original files on doubt.
			if !strings.HasPrefix(archive.ArchivePath, "s3://") {
				if err := verifyStagedLocalPackage(dataDir, archive); err != nil {
					errs = append(errs, fmt.Errorf("retain task archive %d staging: %w", archive.ID, err))
					continue
				}
			}
			if err := stage.commit(); err != nil {
				errs = append(errs, err)
			}
			continue
		}
		if err := confirmArchiveRollbackOwner(dataDir, pg, journal); err != nil {
			errs = append(errs, err)
			continue
		}
		if err := stage.rollbackWithPrivilege(priv); err != nil {
			errs = append(errs, err)
			continue
		}
		// The process can exit after compression but before an upload journal or
		// database location exists. Remove that temporary package only after the
		// source-file rollback succeeds, for both local and remote backends.
		packagePath := taskArchivePath(dataDir, journal.ArchiveID, journal.TaskID)
		if err := validateArchivePath(dataDir, packagePath); err != nil {
			errs = append(errs, err)
			continue
		}
		// A crash inside compression leaves .partial, before any upload journal.
		// Retain this staging journal on cleanup failure so startup can retry.
		if err := errors.Join(discardArchivePackage(packagePath), discardArchivePackage(packagePath+".partial")); err != nil {
			errs = append(errs, err)
			continue
		}
		if err := removeArchiveTree(dataDir, root, false); err != nil {
			errs = append(errs, err)
		}
	}
	return errors.Join(errs...)
}

// An interrupted staging operation can have no manifest yet. The hot task
// still owns its transcripts until compaction commits. Confirm that owner
// before moving any of the staged files back into live storage.
func confirmArchiveRollbackOwner(dataDir string, pg *pgdb.DB, journal archiveStageJournal) error {
	for _, move := range journal.Moves {
		if filepath.Dir(move.Relative) != filepath.Join("files", "transcripts") {
			continue
		}
		taskID, err := strconv.ParseInt(journal.TaskID, 10, 64)
		if err != nil {
			return err
		}
		task, err := pg.GetTask(taskID)
		if err != nil {
			return err
		}
		if task == nil || task.ExplorationID <= 0 {
			return errors.New("cannot confirm staged transcript ownership")
		}
		return validateArchiveStageJournal(dataDir, journal.ArchiveID, journal.TaskID, task.ExplorationID, journal)
	}
	return nil
}

func recoverTaskArchiveDeletePackages(dataDir string, pg *pgdb.DB) error {
	return recoverLocalArchiveDeletes(dataDir, pg.GetTaskArchive)
}

// The standalone helper has no database record, so only canonical server
// paths can establish the task and the trusted storage root.
func stageTaskArchivePackageDelete(archivePath string, archiveID int64) (string, bool, error) {
	taskID, ok := packageDeleteTaskID(filepath.Base(archivePath), archiveID)
	if !ok {
		return "", false, errPathEscape
	}
	dataDir := filepath.Dir(filepath.Dir(filepath.Dir(archivePath)))
	job := &pgdb.TaskArchive{ID: archiveID, TaskID: taskID, ArchivePath: archivePath}
	stage, err := stageLocalArchiveDelete(dataDir, job)
	staged := archivePath + packageDeleteMarker + strconv.FormatInt(archiveID, 10)
	if stage == nil {
		return staged, false, err
	}
	return staged, true, errors.Join(stage.close(), stage.dir.Close())
}

// Packing and extraction must count the same tar headers. Once a package
// commits, the staged originals can be removed and only the archive remains.
type taskArchiveBudget struct {
	entriesLeft int
	bytesLeft   int64
}

func newTaskArchiveBudget() taskArchiveBudget {
	return taskArchiveBudget{entriesLeft: maxArchiveFiles, bytesLeft: maxArchiveBytes}
}

func (b *taskArchiveBudget) consume(size int64) error {
	if b.entriesLeft <= 0 || size < 0 || size > b.bytesLeft {
		return errors.New("task archive exceeds extraction safety limits")
	}
	b.entriesLeft--
	b.bytesLeft -= size
	return nil
}

// Every archive path, including streamed history and the skip manifest,
// writes through one counter. Restoration applies the same bounds.
type archiveEntryWriter interface {
	io.Writer
	WriteHeader(*tar.Header) error
}

type budgetedArchiveWriter struct {
	*tar.Writer
	budget taskArchiveBudget
}

func (w *budgetedArchiveWriter) WriteHeader(h *tar.Header) error {
	if err := w.budget.consume(h.Size); err != nil {
		return err
	}
	return w.Writer.WriteHeader(h)
}

func writeTaskArchivePackage(path, payloadDir string, snapshot *pgdb.TaskArchiveSnapshot) (originalSize, compressedSize int64, checksum string, err error) {
	originalSize, compressedSize, checksum, _, err = writeTaskArchivePackageWithReport(path, payloadDir, snapshot, loadCustomArchiveFilter())
	return originalSize, compressedSize, checksum, err
}

func writeTaskArchivePackageWithReport(path, payloadDir string, snapshot *pgdb.TaskArchiveSnapshot, filter *customArchiveFilter) (originalSize, compressedSize int64, checksum string, skipReport *customArchiveSkipReport, err error) {
	return packTaskArchive(path, payloadDir, snapshot, filter, nil)
}

func packTaskArchive(path, payloadDir string, snapshot *pgdb.TaskArchiveSnapshot, filter *customArchiveFilter, records *archiveRecords) (originalSize, compressedSize int64, checksum string, skipReport *customArchiveSkipReport, err error) {
	return packTaskArchiveWithBudget(path, payloadDir, snapshot, filter, records, newTaskArchiveBudget())
}

func packTaskArchiveWithBudget(path, payloadDir string, snapshot *pgdb.TaskArchiveSnapshot, filter *customArchiveFilter, records *archiveRecords, budget taskArchiveBudget) (originalSize, compressedSize int64, checksum string, skipReport *customArchiveSkipReport, err error) {
	if snapshot == nil {
		return 0, 0, "", nil, errors.New("nil task archive snapshot")
	}
	if filter != nil {
		skipReport = &customArchiveSkipReport{}
	}
	if err = os.MkdirAll(filepath.Dir(path), archiveDirMode); err != nil {
		return 0, 0, "", nil, err
	}
	if err := writeArchiveDocument(filepath.Join(payloadDir, "manifest.json"), snapshot); err != nil {
		return 0, 0, "", nil, err
	}
	publication, err := beginArchivePublication(path)
	if err != nil {
		return 0, 0, "", nil, err
	}
	committed := false
	defer func() {
		if !committed {
			err = errors.Join(err, publication.abort())
		}
	}()
	file := publication.file
	hasher := sha256.New()
	multi := io.MultiWriter(file, hasher)
	encoder, err := zstd.NewWriter(multi,
		// The intermediate profile keeps a bounded encoder working set on
		// binary evidence while retaining a long history for repeated text.
		zstd.WithEncoderLevel(zstd.EncoderLevelFromZstd(6)),
		zstd.WithEncoderCRC(true),
	)
	if err != nil {
		return 0, 0, "", nil, err
	}
	// Code running as the executor uid can keep a working directory inside the moved run
	// directory and swap a directory for a symlink after it was listed. Walk and open
	// through a root anchored at the payload so no lookup can leave it, and check that
	// each opened file is the one the walk saw.
	root, err := os.OpenRoot(payloadDir)
	if err != nil {
		return 0, 0, "", nil, err
	}
	defer root.Close()
	tarWriter := &budgetedArchiveWriter{Writer: tar.NewWriter(encoder), budget: budget}
	walkErr := walkArchiveContent(root, func(relative string, entry fs.DirEntry, walkErr error) error {
		if walkErr != nil {
			return walkErr
		}
		if relative == "." {
			return nil
		}
		if records != nil && relative == pgdb.TaskArchiveLLMRecordsPath {
			return errors.New("duplicate model history in payload")
		}
		current := filepath.Join(payloadDir, filepath.FromSlash(relative))
		info, err := entry.Info()
		if err != nil {
			return err
		}
		if info.Mode()&os.ModeSymlink != 0 {
			// The archive format supports only regular files and directories end to end (the
			// unpacker errors out on other types), so symlinks cannot be restored. Skip rather
			// than fail the whole package: the link destination is not read (lstat, never leaves the tree) and no symlink entry is written; when a link points inside the tree, the destination file itself is still walked and archived separately.
			log.Printf("[task-archive] skipping symlink (unsupported by the archive, other files unaffected): %s", current)
			return nil
		}
		if !entry.IsDir() && !info.Mode().IsRegular() {
			// A named pipe, socket or device left by a command: opening a pipe blocks until
			// a writer appears, tar refuses a socket, and the unpacker refuses the rest.
			log.Printf("[task-archive] skipping a file that is not regular (unsupported by the archive): %s", current)
			return nil
		}
		if filter != nil {
			if entry.IsDir() {
				if reason, skip := filter.shouldSkipDir(relative); skip {
					skipReport.recordDir(relative, reason)
					return fs.SkipDir
				}
			} else if reason, skip := filter.shouldSkipFile(relative, info.Size()); skip {
				skipReport.recordFile(relative, info.Size(), reason)
				return nil
			} else if tid, ok := isTaskWorkspaceRelPath(relative); ok &&
				relative == "files/tasks/"+tid+"/"+archiveExcludedManifestName {
				skipReport.hasExistingManifest = true
			}
		}
		header, err := tar.FileInfoHeader(info, "")
		if err != nil {
			return err
		}
		if hasTraversalSegment(relative) {
			return errors.New("archive entry outside package limits")
		}
		header.Name = relative
		if err := tarWriter.WriteHeader(header); err != nil {
			return err
		}
		if entry.IsDir() {
			return nil
		}
		originalSize += info.Size()
		if taskArchiveBeforeOpenHook != nil {
			taskArchiveBeforeOpenHook(relative)
		}
		var input *os.File
		if _, workspace := isTaskWorkspaceRelPath(relative); workspace {
			input, err = localfiles.OpenRegular(root, filepath.FromSlash(relative), info)
		} else {
			input, err = root.Open(filepath.FromSlash(relative))
		}
		if err != nil {
			return err
		}
		opened, err := input.Stat()
		if err == nil && (!opened.Mode().IsRegular() || !os.SameFile(info, opened)) {
			err = fmt.Errorf("task archive entry %s changed while it was packed", relative)
		}
		if err != nil {
			_ = input.Close()
			return err
		}
		n, copyErr := io.Copy(tarWriter, input)
		after, statErr := input.Stat()
		if statErr == nil && (n != info.Size() || after.Size() != info.Size() || !after.ModTime().Equal(info.ModTime())) {
			statErr = fmt.Errorf("task archive entry %s changed while it was packed", relative)
		}
		return errors.Join(copyErr, statErr, input.Close())
	})
	if walkErr == nil && records != nil {
		if records.size > maxArchiveBytes-originalSize {
			walkErr = errors.New("model history exceeds archive size limit")
		} else if snapshot.StreamedTables["llm_records"] != pgdb.TaskArchiveLLMRecordsPath {
			walkErr = errors.New("unexpected model history path")
		} else {
			walkErr = records.appendTo(tarWriter, snapshot.CreatedAt)
			originalSize += records.size
		}
	}
	if walkErr != nil {
		_ = tarWriter.Close()
		_ = encoder.Close()
		return 0, 0, "", nil, walkErr
	}
	if skipReport != nil && skipReport.HasSkips() {
		written, mErr := skipReport.WriteManifestToTar(tarWriter)
		if mErr != nil {
			_ = tarWriter.Close()
			_ = encoder.Close()
			return 0, 0, "", nil, mErr
		}
		originalSize += written
		log.Printf("[task-archive] %s", skipReport.WarningMessage())
	}
	if err := tarWriter.Close(); err != nil {
		_ = encoder.Close()
		return 0, 0, "", nil, err
	}
	if err := encoder.Close(); err != nil {
		return 0, 0, "", nil, err
	}
	compressedSize, err = publication.publish(path, syncDir)
	if err != nil {
		return 0, 0, "", nil, err
	}
	checksum = hex.EncodeToString(hasher.Sum(nil))
	committed = true
	return originalSize, compressedSize, checksum, skipReport, nil
}

// Keep identical evidence and traffic bodies adjacent in the compressor's
// history window. Both original paths, independently opened and verified, are
// ordinary files in the resulting tar. Unrelated workspaces are never paired.
func walkArchiveContent(root *os.Root, write fs.WalkDirFunc) error {
	const prefix = "evidence/blobs/"
	deferred := make(map[string]fs.FileInfo)
	err := walkTaskArchiveRoot(root, ".", func(name string, entry fs.DirEntry, walkErr error) error {
		if walkErr != nil {
			return walkErr
		}
		if strings.HasPrefix(name, prefix) && entry.Type().IsRegular() {
			base := strings.TrimPrefix(name, prefix)
			if len(base) == 2+1+2*sha256.Size+4 && base[2] == '/' && strings.HasSuffix(base, ".bin") && base[:2] == base[3:5] {
				hash := base[3 : len(base)-4]
				if _, err := hex.DecodeString(hash); err == nil {
					twin := "traffic/blobs/" + hash + ".bin"
					if other, err := root.Lstat(filepath.FromSlash(twin)); err == nil && other.Mode().IsRegular() && other.Size() > 0 {
						info, err := entry.Info()
						if err != nil {
							return err
						}
						if info.Mode().IsRegular() && info.Size() == other.Size() {
							deferred[twin] = info
							return nil
						}
					}
				}
			}
		}
		if err := write(name, entry, nil); err != nil {
			return err
		}
		if info, ok := deferred[name]; ok {
			delete(deferred, name)
			return write(prefix+info.Name()[:2]+"/"+info.Name(), fs.FileInfoToDirEntry(info), nil)
		}
		return nil
	})
	if err == nil && len(deferred) > 0 {
		return errors.New("a paired traffic body disappeared during packaging")
	}
	return err
}

// walkTaskArchiveRoot walks dir inside root like fs.WalkDir, in lexical order, with
// slash-separated names. It does not go through root.FS(), which refuses names that
// are not valid UTF-8, so a run tree holding such a file can still be archived as
// before. Entries come from ReadDir on a handle opened in root, so their FileInfo is
// read relative to that handle, never through a path that could leave the root.
func walkTaskArchiveRoot(root *os.Root, dir string, fn fs.WalkDirFunc) error {
	child, err := localfiles.OpenDir(root, filepath.FromSlash(dir), 0)
	if err != nil {
		return fn(dir, nil, err)
	}
	handle, err := child.Open(".")
	_ = child.Close()
	if err != nil {
		return fn(dir, nil, err)
	}
	entries, err := handle.ReadDir(-1)
	_ = handle.Close()
	if err != nil {
		return fn(dir, nil, err)
	}
	slices.SortFunc(entries, func(a, b fs.DirEntry) int { return strings.Compare(a.Name(), b.Name()) })
	for _, entry := range entries {
		name := entry.Name()
		if dir != "." {
			name = dir + "/" + name
		}
		if err := fn(name, entry, nil); err != nil {
			if errors.Is(err, fs.SkipDir) && entry.IsDir() {
				continue
			}
			return err
		}
		if entry.IsDir() {
			if err := walkTaskArchiveRoot(root, name, fn); err != nil {
				return err
			}
		}
	}
	return nil
}

// verifyTaskArchivePackage reads the finished package through the restore
// decoder without creating another on-disk copy. Verify the manifest against
// the database snapshot and all referenced files against their original hashes.
func verifyTaskArchivePackage(path, checksum string, snapshot *pgdb.TaskArchiveSnapshot, streamHash []byte, required map[string]string, evidence []pgdb.TrafficEvidenceSnapshot) error {
	if required == nil {
		required = make(map[string]string)
	}
	hash := sha256.New()
	if err := writeArchiveMetadata(hash, snapshot); err != nil {
		return err
	}
	required["manifest.json"] = hex.EncodeToString(hash.Sum(nil))
	if name := snapshot.StreamedTables["llm_records"]; name != "" {
		required[name] = hex.EncodeToString(streamHash)
	}
	for _, item := range evidence {
		for _, h := range []string{item.ReqHash, item.RespHash} {
			if len(h) != sha256.Size*2 {
				return errors.New("invalid archived evidence hash")
			}
			required["evidence/blobs/"+h[:2]+"/"+h+".bin"] = h
		}
	}
	return readTaskArchivePackage(path, checksum, "", required)
}

func verifyStagedLocalPackage(dataDir string, archive *pgdb.TaskArchive) error {
	if err := validateArchivePath(dataDir, archive.ArchivePath); err != nil {
		return err
	}
	root, err := openArchiveRestoreRoot(dataDir)
	if err != nil {
		return err
	}
	defer root.Close()
	file, err := root.openRegular(archive.ArchivePath)
	if err != nil {
		return err
	}
	defer file.Close()
	return verifyArchiveFileDigest(file, archive.SHA256)
}

func verifyArchiveFileDigest(file *os.File, expected string) error {
	hasher := sha256.New()
	if _, err := io.Copy(hasher, file); err != nil {
		return err
	}
	if hex.EncodeToString(hasher.Sum(nil)) != strings.ToLower(expected) {
		return errors.New("task archive checksum mismatch")
	}
	return nil
}

func extractTaskArchivePackage(path, expectedSHA, target string) error {
	return readTaskArchivePackage(path, expectedSHA, target, nil)
}

func readTaskArchivePackage(path, expectedSHA, target string, required map[string]string) error {
	parent, err := os.OpenRoot(filepath.Dir(path))
	if err != nil {
		return err
	}
	defer parent.Close()
	file, err := localfiles.OpenRegular(parent, filepath.Base(path), nil)
	if err != nil {
		return err
	}
	defer file.Close()
	return readArchivePayload(file, expectedSHA, target, nil, required, false)
}

// Both live restores and receipt rebuilds open their package and extraction
// beneath the panel data root. Read the manifest through the same directory
// that received the files, even if a parent name changed during extraction.
func readRestorePayload(dataDir, path, expectedSHA, target string, reviewFilesOnly bool, snapshot *pgdb.TaskArchiveSnapshot) error {
	data, err := openArchiveRestoreRoot(dataDir)
	if err != nil {
		return err
	}
	defer data.Close()
	file, err := data.openRegular(path)
	if err != nil {
		return err
	}
	defer file.Close()
	dest, err := data.directory(target, 0)
	if err != nil {
		return err
	}
	defer dest.Close()
	if err := readArchivePayload(file, expectedSHA, "", dest, nil, reviewFilesOnly); err != nil {
		return err
	}
	return readArchiveMetadataAt(dest, snapshot)
}

func readArchivePayload(file *os.File, expectedSHA, target string, dest *os.Root, required map[string]string, reviewFilesOnly bool) error {
	manifestLimit, err := pgdb.TaskArchiveManifestLimit()
	if err != nil {
		return err
	}
	// Verify before writing extracted content. A validation-only pass has no
	// side effects and can hash the compressed file as it decodes it.
	if required == nil && expectedSHA != "" {
		if err := verifyArchiveFileDigest(file, expectedSHA); err != nil {
			return err
		}
		if _, err := file.Seek(0, io.SeekStart); err != nil {
			return err
		}
	}
	digest := sha256.New()
	decoder, err := zstd.NewReader(io.TeeReader(file, digest))
	if err != nil {
		return err
	}
	defer decoder.Close()
	tarReader := tar.NewReader(decoder)
	if required == nil && dest == nil {
		if err := os.MkdirAll(target, archiveDirMode); err != nil {
			return err
		}
		info, err := os.Lstat(target)
		if err != nil || !info.IsDir() {
			return errPathEscape
		}
		dest, err = os.OpenRoot(target)
		if err != nil {
			return err
		}
		defer dest.Close()
		if opened, err := dest.Stat("."); err != nil || !os.SameFile(info, opened) {
			return errPathEscape
		}
	}
	budget := newTaskArchiveBudget()
	for {
		header, err := tarReader.Next()
		if errors.Is(err, io.EOF) {
			break
		}
		if err != nil {
			return err
		}
		if err := budget.consume(header.Size); err != nil {
			return err
		}
		clean := filepath.Clean(filepath.FromSlash(header.Name))
		if clean == "." || hasTraversalSegment(header.Name) || !filepath.IsLocal(clean) {
			return fmt.Errorf("unsafe task archive path %q", header.Name)
		}
		if clean == "manifest.json" && header.Size > manifestLimit {
			return pgdb.ErrArchiveManifestSize
		}
		// A legacy cleanup retry only needs reference copies of the files
		// installed by rename. Count and checksum the other streams without
		// allocating another on-disk copy of model, traffic or evidence data.
		if reviewFilesOnly && clean != "manifest.json" && clean != "files" && !strings.HasPrefix(filepath.ToSlash(clean), "files/") {
			switch header.Typeflag {
			case tar.TypeDir, tar.TypeReg, tar.TypeRegA:
				continue
			default:
				return fmt.Errorf("unsupported task archive entry type %d", header.Typeflag)
			}
		}
		if required != nil {
			switch header.Typeflag {
			case tar.TypeDir:
				continue
			case tar.TypeReg, tar.TypeRegA:
				name := filepath.ToSlash(clean)
				expected, ok := required[name]
				if !ok {
					if name == "manifest.json" || strings.HasPrefix(name, "traffic/") || strings.HasPrefix(name, "database/") || strings.HasPrefix(name, "evidence/") {
						return fmt.Errorf("unexpected or duplicate archive entry %q", name)
					}
					continue
				}
				hash := sha256.New()
				if _, err := io.CopyN(hash, tarReader, header.Size); err != nil {
					return err
				}
				if hex.EncodeToString(hash.Sum(nil)) != expected {
					return fmt.Errorf("archive entry checksum mismatch: %s", name)
				}
				delete(required, name)
				continue
			default:
				return fmt.Errorf("unsupported task archive entry type %d", header.Typeflag)
			}
		}
		switch header.Typeflag {
		case tar.TypeDir:
			dir, err := localfiles.OpenDir(dest, clean, archiveDirMode)
			if err != nil {
				return err
			}
			if err := dir.Close(); err != nil {
				return err
			}
		case tar.TypeReg, tar.TypeRegA:
			parent, err := localfiles.OpenDir(dest, filepath.Dir(clean), archiveDirMode)
			if err != nil {
				return err
			}
			output, err := parent.OpenFile(filepath.Base(clean), os.O_CREATE|os.O_EXCL|os.O_WRONLY, fs.FileMode(header.Mode)&0o777)
			if err != nil {
				_ = parent.Close()
				return err
			}
			_, copyErr := io.CopyN(output, tarReader, header.Size)
			// Only files/ is installed by rename. Database and evidence
			// streams have their own durable import transactions.
			if copyErr == nil && strings.HasPrefix(filepath.ToSlash(clean), "files/") {
				copyErr = output.Sync()
			}
			if err := errors.Join(copyErr, output.Close(), parent.Close()); err != nil {
				return err
			}
		default:
			return fmt.Errorf("unsupported task archive entry type %d", header.Typeflag)
		}
	}
	for name := range required {
		return fmt.Errorf("task archive missing required entry %q", name)
	}
	// Drain through the frame checksum. Accept ordinary zero tar padding,
	// never an appended payload or unbounded decompression after the end.
	const maxPadding = 1 << 20
	var padding [32 << 10]byte
	for n := 0; ; {
		read, err := decoder.Read(padding[:])
		n += read
		if n > maxPadding {
			return errors.New("excess padding after task archive")
		}
		for _, v := range padding[:read] {
			if v != 0 {
				return errors.New("unexpected data after task archive")
			}
		}
		if errors.Is(err, io.EOF) {
			break
		}
		if err != nil {
			return err
		}
		if read == 0 {
			return io.ErrNoProgress
		}
	}
	if expectedSHA != "" && hex.EncodeToString(digest.Sum(nil)) != strings.ToLower(expectedSHA) {
		return errors.New("task archive checksum mismatch")
	}
	return nil
}

func hasTraversalSegment(raw string) bool {
	if raw == "" || strings.ContainsRune(raw, 0) {
		return true
	}
	norm := strings.ReplaceAll(raw, "\\", "/")
	for _, seg := range strings.Split(norm, "/") {
		if seg == ".." {
			return true
		}
	}
	return false
}

func isValidArchiveTaskID(taskID string) bool {
	if taskID == "" {
		return false
	}
	n, err := strconv.ParseInt(taskID, 10, 64)
	return err == nil && n > 0 && strconv.FormatInt(n, 10) == taskID
}

// validateArchiveStageJournal validates a staging journal before any move or
// rollback runs (GHSA-fqvh): ArchiveID and TaskID must match, every Relative
// must be a clean relative path under files/ (no absolutes, no ".."), and every
// Source must match one of the exact server-derived paths under dataDir.
func validateArchiveStageJournal(dataDir string, expectedArchiveID int64, expectedTaskID string, expectedExplorationID int64, j archiveStageJournal) error {
	if strings.TrimSpace(dataDir) == "" {
		return errors.New("missing data directory")
	}
	if j.ArchiveID <= 0 {
		return fmt.Errorf("invalid archive_id %d", j.ArchiveID)
	}
	if expectedArchiveID > 0 && j.ArchiveID != expectedArchiveID {
		return fmt.Errorf("archive_id mismatch: got %d, want %d", j.ArchiveID, expectedArchiveID)
	}
	if !isValidArchiveTaskID(j.TaskID) {
		return fmt.Errorf("invalid task_id %q", j.TaskID)
	}
	if expectedTaskID != "" && j.TaskID != expectedTaskID {
		return fmt.Errorf("task_id mismatch: got %q, want %q", j.TaskID, expectedTaskID)
	}

	cleanDataDir := filepath.Clean(dataDir)
	allowedTaskSrc := filepath.Join(cleanDataDir, "tasks", j.TaskID)
	allowedTaskRel := filepath.Join("files", "tasks", j.TaskID)
	allowedSpillSrc := filepath.Clean(agent.TaskSpillDir(cleanDataDir, j.TaskID))
	allowedSpillRel := filepath.Join("files", "spill", "tasks", j.TaskID)
	transcriptsDir := filepath.Join(cleanDataDir, "transcripts")
	transcriptsRelDir := filepath.Join("files", "transcripts")

	for _, move := range j.Moves {
		if move.Relative == "" || filepath.IsAbs(move.Relative) || strings.HasPrefix(move.Relative, "/") || strings.HasPrefix(move.Relative, "\\") || hasTraversalSegment(move.Relative) {
			return fmt.Errorf("invalid journal relative path %q", move.Relative)
		}
		cleanRel := filepath.Clean(move.Relative)
		if filepath.IsAbs(cleanRel) || cleanRel == "." || cleanRel == ".." || !strings.HasPrefix(filepath.ToSlash(cleanRel), "files/") {
			return fmt.Errorf("journal relative path %q escapes payload/files", move.Relative)
		}
		if move.Source == "" || hasTraversalSegment(move.Source) {
			return fmt.Errorf("invalid journal source path %q", move.Source)
		}
		cleanSrc := filepath.Clean(move.Source)
		if !validWorkspaceStage(move.WorkspaceToken) || (move.WorkspaceToken != "" && cleanSrc != allowedTaskSrc) {
			return errors.New("invalid archive workspace reservation")
		}
		switch {
		case cleanSrc == allowedTaskSrc && cleanRel == allowedTaskRel:
			continue
		case cleanSrc == allowedSpillSrc && cleanRel == allowedSpillRel:
			continue
		case filepath.Dir(cleanSrc) == transcriptsDir && filepath.Dir(cleanRel) == transcriptsRelDir:
			name := filepath.Base(cleanSrc)
			if name != filepath.Base(cleanRel) || name == "" || name == "." || name == ".." || strings.ContainsAny(name, "/\\") || !strings.HasPrefix(name, "exp") {
				return fmt.Errorf("invalid journal transcript name %q", name)
			}
			if expectedExplorationID > 0 && !strings.HasPrefix(name, fmt.Sprintf("exp%d-", expectedExplorationID)) {
				return fmt.Errorf("journal transcript %q does not belong to exploration %d", name, expectedExplorationID)
			}
			continue
		default:
			return fmt.Errorf("journal move source %q (relative %q) is not a server-derived task archive path", move.Source, move.Relative)
		}
	}
	return nil
}

// validateArchiveRestoreJournal enforces the same server-derived path bounds on
// restore-journal.json before recoverTaskArchiveRestoreStages rolls back moves.
func validateArchiveRestoreJournal(dataDir, extractedRoot string, j archiveRestoreJournal) error {
	if strings.TrimSpace(dataDir) == "" || strings.TrimSpace(extractedRoot) == "" {
		return errors.New("missing restore directory")
	}
	if j.ArchiveID <= 0 || j.TaskID <= 0 {
		return fmt.Errorf("invalid restore journal ids archive=%d task=%d", j.ArchiveID, j.TaskID)
	}
	taskID := strconv.FormatInt(j.TaskID, 10)
	cleanDataDir := filepath.Clean(dataDir)
	cleanExtracted := filepath.Clean(extractedRoot)
	allowedTaskSrc := filepath.Join(cleanExtracted, "files", "tasks", taskID)
	allowedTaskDst := filepath.Join(cleanDataDir, "tasks", taskID)
	allowedSpillSrc := filepath.Join(cleanExtracted, "files", "spill", "tasks", taskID)
	allowedSpillDst := filepath.Clean(agent.TaskSpillDir(cleanDataDir, taskID))
	transcriptsSrcDir := filepath.Join(cleanExtracted, "files", "transcripts")
	transcriptsDstDir := filepath.Join(cleanDataDir, "transcripts")

	for _, move := range j.Moves {
		if move.Source == "" || move.Target == "" || hasTraversalSegment(move.Source) || hasTraversalSegment(move.Target) {
			return fmt.Errorf("invalid restore journal move %+v", move)
		}
		cleanSrc := filepath.Clean(move.Source)
		cleanDst := filepath.Clean(move.Target)
		if !validWorkspaceStage(move.WorkspaceToken) || (move.WorkspaceToken != "" && cleanSrc != allowedTaskSrc) {
			return errors.New("invalid restore workspace reservation")
		}
		switch {
		case cleanSrc == allowedTaskSrc && cleanDst == allowedTaskDst:
			continue
		case cleanSrc == allowedSpillSrc && cleanDst == allowedSpillDst:
			continue
		case filepath.Dir(cleanSrc) == transcriptsSrcDir && filepath.Dir(cleanDst) == transcriptsDstDir:
			name := filepath.Base(cleanSrc)
			if name != filepath.Base(cleanDst) || !restoreTranscriptName(name, j.ExplorationID) {
				return fmt.Errorf("invalid restore transcript name %q", name)
			}
			continue
		default:
			return fmt.Errorf("restore journal move %q -> %q is not a server-derived path", move.Source, move.Target)
		}
	}
	return nil
}

func (s *taskArchiveFileStage) resolvedDataDir() string {
	if strings.TrimSpace(s.dataDir) != "" {
		return s.dataDir
	}
	if strings.TrimSpace(s.root) == "" {
		return ""
	}
	// s.root is <dataDir>/archives/tasks/.staging/<archiveID>
	stagingDir := filepath.Dir(filepath.Clean(s.root))
	tasksDir := filepath.Dir(stagingDir)
	archivesDir := filepath.Dir(tasksDir)
	if filepath.Base(stagingDir) == ".staging" && filepath.Base(tasksDir) == "tasks" && filepath.Base(archivesDir) == "archives" {
		return filepath.Dir(archivesDir)
	}
	return ""
}
