package sandbox

import (
	"context"
	"errors"
	"io"
	"os"
	"time"
)

// The backend stores one checked directory with its physical worker, under
// the task lifecycle lock. Only that worker can reuse a tree check. Before
// swapping workers, verify the replacement without mutating the old receipt.
type runChecks struct {
	leaf      string
	task, dir os.FileInfo
}

var errUntrustedRun = errors.New("run directory requires a trusted permission migration")

// transientRunChange marks a verification walk that raced a concurrent writer
// (the panel's file tools and a worker command can run in the same turn). It is
// retried briefly before the directory is declared untrusted.
type transientRunChange struct{ msg string }

func (e transientRunChange) Error() string { return e.msg }

func (c runChecks) matches(other runChecks) bool {
	return c.leaf != "" && c.leaf == other.leaf && c.task != nil && other.task != nil &&
		c.dir != nil && other.dir != nil && os.SameFile(c.task, other.task) && os.SameFile(c.dir, other.dir)
}

func (c runChecks) bind(ctx context.Context, base, id, leaf string) (runChecks, error) {
	const attempts = 12
	for attempt := 1; ; attempt++ {
		err := c.verify(ctx, base, id, leaf, 0, WorkerGID)
		if err == nil {
			return c, nil
		}
		if ctx.Err() != nil {
			return runChecks{}, ctx.Err()
		}
		var transient transientRunChange
		if attempt < attempts && errors.As(err, &transient) {
			// Writers (panel tools / concurrent bash sessions) continuously create files in work/.
			// Back off 80ms..500ms instead of 3x10ms which caused false untrusted-run verdicts.
			wait := time.Duration(80*attempt) * time.Millisecond
			if wait > 500*time.Millisecond {
				wait = 500 * time.Millisecond
			}
			select {
			case <-ctx.Done():
				return runChecks{}, ctx.Err()
			case <-time.After(wait):
			}
			continue
		}
		return runChecks{}, errors.Join(errUntrustedRun, err)
	}
}

func openRunDirectory(root *os.Root, name string, owner, group uint32, leaf bool) (*os.Root, os.FileInfo, error) {
	st, err := root.Lstat(name)
	if err != nil {
		return nil, nil, err
	}
	if !st.IsDir() || !validRunOwner(st, owner, group, leaf) {
		return nil, nil, errors.New("unsafe run directory owner or mode")
	}
	dir, err := root.OpenRoot(name)
	if err != nil {
		return nil, nil, err
	}
	opened, err := dir.Stat(".")
	if err != nil || !os.SameFile(st, opened) {
		dir.Close()
		return nil, nil, transientRunChange{"run directory changed"}
	}
	return dir, st, nil
}

func (c *runChecks) verify(ctx context.Context, base, id, leaf string, owner, group uint32) error {
	if err := ctx.Err(); err != nil {
		return err
	}
	if !validRunLeaf(leaf) || ValidateTaskID(id) != nil {
		return errUntrustedRun
	}
	trusted, err := trustedDirectory(base)
	if err != nil {
		return err
	}
	root, err := os.OpenRoot(base)
	if err != nil {
		return err
	}
	defer root.Close()
	if opened, err := root.Stat("."); err != nil || !os.SameFile(trusted, opened) {
		return transientRunChange{"workspace changed"}
	}
	if err := checkTaskMounts(root, id); err != nil {
		return err
	}
	task, taskStat, err := openRunDirectory(root, id, owner, group, false)
	if err != nil {
		return err
	}
	defer task.Close()
	run, st, err := openRunDirectory(task, leaf, owner, group, true)
	if err != nil {
		return err
	}
	defer run.Close()
	if !safeRunEntry(trusted, taskStat) || !safeRunEntry(taskStat, st) {
		return errors.New("task or run directory crosses workspace devices")
	}
	next := runChecks{leaf: leaf, task: taskStat, dir: st}
	if c.matches(next) {
		return nil
	}
	if err := checkRunTree(ctx, run, st, st); err != nil {
		return err
	}
	// A writer outside the trusted runner may have renamed a directory
	// while we walked its old descriptor. Never publish a stale receipt.
	after, err := task.Lstat(leaf)
	if err != nil || !os.SameFile(st, after) || !validRunOwner(after, owner, group, true) {
		return transientRunChange{"run directory changed during inspection"}
	}
	if after, err := root.Lstat(id); err != nil || !os.SameFile(taskStat, after) || !validRunOwner(after, owner, group, false) {
		return transientRunChange{"task directory changed during inspection"}
	}
	*c = next
	return nil
}

// Read bounded batches without sorting a potentially very wide directory.
// Each descent is relative to a pinned parent. Only metadata is examined.
func checkRunTree(ctx context.Context, dir *os.Root, base, expected os.FileInfo) error {
	if err := ctx.Err(); err != nil {
		return err
	}
	f, err := dir.Open(".")
	if err != nil {
		return err
	}
	defer f.Close()
	got, err := f.Stat()
	if err != nil || !os.SameFile(got, expected) || !safeRunEntry(base, got) {
		return transientRunChange{"run subdirectory changed during inspection"}
	}
	for {
		if err := ctx.Err(); err != nil {
			return err
		}
		// Readdir on this os.Root file performs descriptor-relative lstat
		// while reading the batch. Avoid a second path lookup for each item.
		entries, readErr := f.Readdir(128)
		if readErr != nil && !errors.Is(readErr, io.EOF) {
			return readErr
		}
		for _, info := range entries {
			if err := ctx.Err(); err != nil {
				return err
			}
			if !safeRunEntry(base, info) {
				return errors.New("run contains a changed directory, special file, mount or hard link")
			}
			if !info.IsDir() {
				continue
			}
			child, err := dir.OpenRoot(info.Name())
			if err != nil {
				return err
			}
			err = checkRunTree(ctx, child, base, info)
			err = errors.Join(err, child.Close())
			if err != nil {
				return err
			}
		}
		if errors.Is(readErr, io.EOF) {
			break
		}
	}
	if after, err := f.Stat(); err != nil || !got.ModTime().Equal(after.ModTime()) || !sameRunDirectoryChange(got, after) {
		return transientRunChange{"run directory modified during inspection"}
	}
	return ctx.Err()
}
