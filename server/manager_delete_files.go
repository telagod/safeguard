package server

import (
	"crypto/rand"
	"encoding/binary"
	"errors"
	"fmt"
	"io"
	"io/fs"
	"os"
	"path/filepath"
	"slices"
	"strconv"
	"strings"

	pgdb "github.com/telagod/safeguard/db"
	"github.com/telagod/safeguard/internal/localfiles"
)

type stagedTaskPath struct {
	source, staged string
	info           os.FileInfo
}

type taskFileDeleteStage struct {
	dataDir       string
	stageDirs     []string
	identities    map[string]os.FileInfo
	moves         []stagedTaskPath
	deleted, done bool
}

const taskFileStagePrefix = ".delete-staging-"

// Maintain the decimal suffix used by older MkdirTemp stages. Create through
// the pinned volume root so a replaced parent cannot redirect even the mkdir.
func newTaskFileStage(parent *os.Root, task string) (string, error) {
	for range 8 {
		var buf [8]byte
		if _, err := rand.Read(buf[:]); err != nil {
			return "", err
		}
		name := taskFileStagePrefix + task + "-" + strconv.FormatUint(binary.BigEndian.Uint64(buf[:]), 10)
		if err := parent.Mkdir(name, 0700); !errors.Is(err, os.ErrExist) {
			return name, err
		}
	}
	return "", os.ErrExist
}

func taskFileStageID(name string) (string, bool) {
	rest, ok := strings.CutPrefix(name, taskFileStagePrefix)
	if !ok {
		return "", false
	}
	id, suffix, ok := strings.Cut(rest, "-")
	if !ok || suffix == "" || strings.Trim(suffix, "0123456789") != "" {
		return "", false
	}
	if canonical, ok := canonicalTaskID(id); !ok || canonical != id {
		return "", false
	}
	return id, true
}

func taskFileVolumes() []string {
	return []string{"tasks", filepath.Join("spill", "tasks"), "transcripts"}
}

// A transcript is restored only to the exploration currently owned by the
// task. The delimiter matters: exploration 12 must not match exploration 123.
func ownedTranscript(name string, directory bool, explorationID int64) bool {
	return explorationID > 0 && strings.HasPrefix(name, "exp"+strconv.FormatInt(explorationID, 10)+"-") &&
		(directory || strings.HasSuffix(name, ".jsonl"))
}

func taskFileTargets(parent *os.Root, volume, taskID string, exp int64) ([]string, error) {
	if volume != "transcripts" {
		info, err := parent.Lstat(taskID)
		if errors.Is(err, os.ErrNotExist) {
			return nil, nil
		}
		if err != nil {
			return nil, err
		}
		if !info.IsDir() {
			return nil, errPathEscape
		}
		return []string{taskID}, nil
	}
	return matchingStageEntries(parent, func(entry os.DirEntry) bool {
		return ownedTranscript(entry.Name(), entry.IsDir(), exp)
	})
}

// Transcripts can outnumber tasks by orders of magnitude. Keep only names
// belonging to this operation in memory, independent of unrelated entries.
func matchingStageEntries(parent *os.Root, match func(os.DirEntry) bool) ([]string, error) {
	f, err := parent.Open(".")
	if err != nil {
		return nil, err
	}
	defer f.Close()
	var names []string
	for {
		entries, err := f.ReadDir(128)
		for _, entry := range entries {
			if match(entry) {
				names = append(names, entry.Name())
			}
		}
		if errors.Is(err, io.EOF) {
			break
		}
		if err != nil {
			return nil, err
		}
	}
	slices.Sort(names)
	return names, nil
}

// The two names always share a storage volume. On Linux the actual rename
// uses the two pinned parents and RENAME_NOREPLACE, including on rollback.
func moveDeleteEntry(parent, stage *os.Root, stageName, name string, expected os.FileInfo, restore bool) error {
	src, dst := parent, stage
	from, to := name, filepath.Join(stageName, name)
	if restore {
		src, dst = dst, src
		from, to = to, from
	}
	info, err := src.Lstat(name)
	if err != nil {
		return err
	}
	if expected != nil && !os.SameFile(expected, info) || !info.IsDir() && (!info.Mode().IsRegular() || !localfiles.SingleLink(nil, info)) {
		return errPathEscape
	}
	if _, err := dst.Lstat(name); err == nil {
		return fmt.Errorf("restore destination already exists: %s", to)
	} else if !errors.Is(err, os.ErrNotExist) {
		return err
	}
	if err := localfiles.CheckTreeMounts(src, name); err != nil {
		return err
	}
	return renameRestoredPath(parent, src, dst, from, to)
}

// Stage each workspace, spill and transcript next to its source. The three
// volumes may be independent. No handle must survive a simulated crash.
func stageTaskFiles(dataDir, taskID string, exp int64) (*taskFileDeleteStage, error) {
	if !filepath.IsLocal(taskID) || filepath.Base(taskID) != taskID || strings.HasPrefix(taskID, ".") || strings.ContainsAny(taskID, "/\\") {
		return nil, errPathEscape
	}
	stage := &taskFileDeleteStage{dataDir: dataDir, identities: map[string]os.FileInfo{}}
	data, err := os.OpenRoot(dataDir)
	if err != nil {
		return nil, err
	}
	defer data.Close()
	for _, volume := range taskFileVolumes() {
		if err := stage.stageVolume(data, volume, taskID, exp); err != nil {
			return nil, rollbackTaskDelete(fmt.Errorf("stage task files in %s: %w", volume, err), nil, stage)
		}
	}
	stage.deleted = len(stage.moves) > 0
	stage.done = !stage.deleted
	return stage, nil
}

func (s *taskFileDeleteStage) stageVolume(data *os.Root, volume, taskID string, exp int64) error {
	parent, err := localfiles.OpenDataDir(data, volume, 0)
	if errors.Is(err, os.ErrNotExist) {
		return nil
	}
	if err != nil {
		return err
	}
	defer parent.Close()
	names, err := taskFileTargets(parent, volume, taskID, exp)
	if err != nil || len(names) == 0 {
		return err
	}
	stageName, err := newTaskFileStage(parent, taskID)
	if err != nil {
		return err
	}
	dir, err := localfiles.OpenChild(parent, stageName, 0)
	if err != nil {
		return err
	}
	defer dir.Close()
	info, err := dir.Stat(".")
	if err != nil {
		return err
	}
	base := filepath.Join(s.dataDir, volume)
	stagePath := filepath.Join(base, stageName)
	s.identities[stagePath] = info
	s.stageDirs = append(s.stageDirs, stagePath)
	for _, name := range names {
		original, err := parent.Lstat(name)
		if err != nil {
			return err
		}
		if err := moveDeleteEntry(parent, dir, stageName, name, original, false); err != nil {
			return err
		}
		s.moves = append(s.moves, stagedTaskPath{filepath.Join(base, name), filepath.Join(stagePath, name), original})
	}
	return errors.Join(syncArchiveDirectory(dir, "."), syncArchiveDirectory(parent, "."))
}

func (s *taskFileDeleteStage) commit() error   { return s.finish(false) }
func (s *taskFileDeleteStage) rollback() error { return s.finish(true) }

func (s *taskFileDeleteStage) finish(restore bool) error {
	if s == nil || s.done {
		return nil
	}
	s.done = true
	data, err := os.OpenRoot(s.dataDir)
	if err != nil {
		return err
	}
	defer data.Close()
	var errs []error
	for _, path := range slices.Backward(s.stageDirs) {
		if err := s.finishStage(data, path, restore); err != nil {
			errs = append(errs, fmt.Errorf("finish task file stage %s: %w", path, err))
		}
	}
	return errors.Join(errs...)
}

func (s *taskFileDeleteStage) finishStage(data *os.Root, path string, restore bool) error {
	rel, err := filepath.Rel(s.dataDir, filepath.Dir(path))
	if err != nil {
		return err
	}
	parent, err := localfiles.OpenDataDir(data, rel, 0)
	if err != nil {
		return err
	}
	defer parent.Close()
	stageName := filepath.Base(path)
	dir, err := localfiles.OpenChild(parent, stageName, 0)
	if err != nil {
		return err
	}
	defer dir.Close()
	if st, err := dir.Stat("."); err != nil || !os.SameFile(st, s.identities[path]) {
		return errPathEscape
	}
	if err := localfiles.CheckTreeMounts(dir, "."); err != nil {
		return err
	}
	var errs []error
	expected := 0
	for _, move := range slices.Backward(s.moves) {
		if filepath.Dir(move.staged) != path {
			continue
		}
		expected++
		name := filepath.Base(move.staged)
		if restore {
			if err := moveDeleteEntry(parent, dir, stageName, name, move.info, true); err != nil {
				errs = append(errs, fmt.Errorf("restore %s: %w", move.source, err))
			}
		} else {
			info, err := dir.Lstat(name)
			if err != nil || !os.SameFile(info, move.info) {
				return errPathEscape
			}
		}
	}
	if len(errs) > 0 {
		return errors.Join(errs...)
	}
	if restore {
		// Never recursively purge a partial rollback or an unexpected entry.
		if err := parent.Remove(stageName); err != nil {
			return err
		}
	} else {
		// A stage only owns the exact entries moved into it. Do not sweep
		// additional files that arrived while the DB operation was pending.
		entries, err := fs.ReadDir(dir.FS(), ".")
		if err != nil {
			return err
		}
		if len(entries) != expected {
			return fmt.Errorf("unexpected entry in deletion stage %s", stageName)
		}
		if err := localfiles.RemoveTree(parent, stageName); err != nil {
			return err
		}
	}
	return syncArchiveDirectory(parent, ".")
}

// deleteTaskFiles retains the standalone helper contract used by focused tests.
func deleteTaskFiles(dataDir, taskID string, explorationID int64) (bool, error) {
	stage, err := stageTaskFiles(dataDir, taskID, explorationID)
	if err != nil {
		return false, err
	}
	return stage.deleted, stage.commit()
}

// Recovery uses the same pinned storage volumes as staging. A failed lookup
// never authorizes removal, and a live task cannot claim a different
// exploration's transcripts after a restore or an interrupted deletion.
func recoverTaskFileStages(dataDir string, priv ExecPrivilege, getTask func(int64) (*pgdb.Task, error)) error {
	data, err := os.OpenRoot(dataDir)
	if errors.Is(err, os.ErrNotExist) {
		return nil
	}
	if err != nil {
		return err
	}
	defer data.Close()
	var errs []error
	for _, volume := range taskFileVolumes() {
		parent, err := localfiles.OpenDataDir(data, volume, 0)
		if errors.Is(err, os.ErrNotExist) {
			continue
		}
		if err != nil {
			errs = append(errs, err)
			continue
		}
		entries, err := matchingStageEntries(parent, func(entry os.DirEntry) bool {
			_, ok := taskFileStageID(entry.Name())
			return ok && entry.IsDir()
		})
		if err != nil {
			errs = append(errs, err)
		}
		for _, name := range entries {
			id, _ := taskFileStageID(name)
			if err := recoverTaskStage(parent, volume, name, id, priv, getTask); err != nil {
				errs = append(errs, fmt.Errorf("recover task %s in %s: %w", id, volume, err))
			}
		}
		parent.Close()
	}
	return errors.Join(errs...)
}

func recoverTaskStage(parent *os.Root, volume, name, id string, priv ExecPrivilege, getTask func(int64) (*pgdb.Task, error)) error {
	n, err := strconv.ParseInt(id, 10, 64)
	if err != nil {
		return err
	}
	task, err := getTask(n)
	if err != nil {
		return err
	}
	if task != nil && task.ID != n {
		return errPathEscape
	}
	dir, err := localfiles.OpenChild(parent, name, 0)
	if err != nil {
		return err
	}
	defer dir.Close()
	st, err := dir.Stat(".")
	if err != nil {
		return err
	}
	if !localfiles.PrivateDirectory(st) {
		return fmt.Errorf("unexpected entry, task stage %q is not private", name)
	}
	if err := localfiles.CheckTreeMounts(dir, "."); err != nil {
		return err
	}
	entries, err := fs.ReadDir(dir.FS(), ".")
	if err != nil {
		return err
	}
	// Deleted rows no longer identify the exploration. Legacy stages still
	// have exactly one canonical exp<N>- prefix. Reject mixed stages and
	// unrelated files even when the DB confirms deletion of the task.
	var exp int64
	if task != nil {
		exp = task.ExplorationID
	}
	var errs []error
	for _, entry := range entries {
		valid := entry.Name() == id && entry.IsDir()
		if volume == "transcripts" {
			if task == nil && exp == 0 {
				prefix, _, _ := strings.Cut(entry.Name(), "-")
				exp, _ = strconv.ParseInt(strings.TrimPrefix(prefix, "exp"), 10, 64)
			}
			valid = entry.Type()&os.ModeSymlink == 0 && ownedTranscript(entry.Name(), entry.IsDir(), exp)
		}
		if !valid {
			errs = append(errs, fmt.Errorf("unexpected entry %q kept in task file stage %s", entry.Name(), name))
			continue
		}
		if task == nil {
			continue
		}
		info, err := entry.Info()
		if err == nil {
			err = repairRecoveredDirectory(dir, entry.Name(), info, volume, priv)
		}
		if err == nil {
			err = moveDeleteEntry(parent, dir, name, entry.Name(), info, true)
		}
		if err != nil {
			errs = append(errs, err)
		}
	}
	if len(errs) > 0 {
		return errors.Join(errs...)
	}
	if task == nil {
		err = localfiles.RemoveTree(parent, name)
	} else {
		err = parent.Remove(name)
	}
	if err != nil {
		return err
	}
	return syncArchiveDirectory(parent, ".")
}
