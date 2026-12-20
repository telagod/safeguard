//go:build linux

package sandbox

import (
	"context"
	"errors"
	"os"
	"path/filepath"
	"strconv"
	"testing"
	"time"

	"golang.org/x/sys/unix"
)

func makeCheckedRun(t testing.TB, base, leaf string) string {
	t.Helper()
	dir := filepath.Join(base, "7", leaf)
	if err := os.MkdirAll(dir, 0755); err != nil {
		t.Fatal(err)
	}
	if err := os.Chmod(dir, os.ModeSetgid|0770); err != nil {
		t.Fatal(err)
	}
	return dir
}

func TestRunRestrictionReceiptSwitch(t *testing.T) {
	base := t.TempDir()
	main := makeCheckedRun(t, base, "main")
	run := makeCheckedRun(t, base, "i9")
	var receipt runChecks
	verify := func(leaf string) error {
		return receipt.verify(t.Context(), base, "7", leaf, uint32(os.Geteuid()), uint32(os.Getegid()))
	}
	if err := verify("main"); err != nil {
		t.Fatal(err)
	}
	old := receipt
	reject := func(leaf string) {
		t.Helper()
		if err := verify(leaf); err == nil {
			t.Fatalf("unsafe switch to %s", leaf)
		}
		if !old.matches(receipt) {
			t.Fatal("failed inspection changed the old worker assignment")
		}
	}
	pipe := filepath.Join(run, "pipe")
	if err := unix.Mkfifo(pipe, 0600); err != nil {
		t.Fatal(err)
	}
	reject("i9")
	if err := os.Remove(pipe); err != nil {
		t.Fatal(err)
	}
	if err := verify("i9"); err != nil || old.matches(receipt) {
		t.Fatalf("valid replacement did not get its own assignment: %v", err)
	}
	old = receipt

	// Keep the same leaf inode while changing the assignment name.
	if err := unix.Mkfifo(pipe, 0600); err != nil {
		t.Fatal(err)
	}
	renamed := filepath.Join(filepath.Dir(run), "i10")
	if err := os.Rename(run, renamed); err != nil {
		t.Fatal(err)
	}
	reject("i10")

	// Restore its original name under a different task directory inode.
	task := filepath.Dir(main)
	previous := task + ".old"
	if err := os.Rename(task, previous); err != nil {
		t.Fatal(err)
	}
	if err := os.Mkdir(task, 0755); err != nil {
		t.Fatal(err)
	}
	if err := os.Rename(filepath.Join(previous, "i10"), run); err != nil {
		t.Fatal(err)
	}
	reject("i9")
	if err := os.Remove(pipe); err != nil {
		t.Fatal(err)
	}
	if err := verify("i9"); err != nil || old.matches(receipt) {
		t.Fatalf("task replacement reused old assignment: %v", err)
	}
	old = receipt

	// A replacement leaf can also have a valid owner and mode.
	if err := os.Rename(run, renamed); err != nil {
		t.Fatal(err)
	}
	makeCheckedRun(t, base, "i9")
	if err := unix.Mkfifo(pipe, 0600); err != nil {
		t.Fatal(err)
	}
	reject("i9")
}

func TestRunRestrictionReceiptRechecksAncestors(t *testing.T) {
	base := t.TempDir()
	run := makeCheckedRun(t, base, "main")
	var receipt runChecks
	verify := func(ctx context.Context) error {
		return receipt.verify(ctx, base, "7", "main", uint32(os.Geteuid()), uint32(os.Getegid()))
	}
	if err := verify(t.Context()); err != nil {
		t.Fatal(err)
	}
	for _, path := range []string{base, filepath.Dir(run)} {
		if err := os.Chmod(path, 0775); err != nil {
			t.Fatal(err)
		}
		if err := verify(t.Context()); err == nil {
			t.Fatal("cached assignment accepted a writable ancestor")
		}
		if err := os.Chmod(path, 0755); err != nil {
			t.Fatal(err)
		}
	}
	cancelled, cancel := context.WithCancel(t.Context())
	cancel()
	if err := verify(cancelled); !errors.Is(err, context.Canceled) {
		t.Fatalf("cached verification ignored cancellation: %v", err)
	}
	if next, err := receipt.bind(cancelled, base, "7", "main"); !errors.Is(err, context.Canceled) || next.leaf != "" {
		t.Fatalf("cancelled assignment published a receipt: %v", err)
	}
	if next, err := receipt.bind(t.Context(), base, "7", "../main"); !errors.Is(err, errUntrustedRun) || next.leaf != "" {
		t.Fatalf("invalid assignment published a receipt: %v", err)
	}
}

func TestRunRestrictionTreeChecksAllBatches(t *testing.T) {
	base := t.TempDir()
	root := makeCheckedRun(t, base, "main")
	dir := filepath.Join(root, "deeper")
	if err := os.Mkdir(dir, 0755); err != nil {
		t.Fatal(err)
	}
	for i := range 260 {
		if err := os.WriteFile(filepath.Join(dir, strconv.Itoa(i)), nil, 0600); err != nil {
			t.Fatal(err)
		}
	}
	// Add a link outside this tree without changing the enumeration order.
	f, err := os.Open(dir)
	if err != nil {
		t.Fatal(err)
	}
	names, err := f.Readdirnames(-1)
	if err := errors.Join(err, f.Close()); err != nil {
		t.Fatal(err)
	}
	link := filepath.Join(base, "other")
	if err := os.Link(filepath.Join(dir, names[len(names)-1]), link); err != nil {
		t.Fatal(err)
	}
	var receipt runChecks
	verify := func() error {
		return receipt.verify(t.Context(), base, "7", "main", uint32(os.Geteuid()), uint32(os.Getegid()))
	}
	if err := verify(); err == nil || receipt.leaf != "" {
		t.Fatal("hard link in a later batch accepted")
	}
	if err := os.Remove(link); err != nil {
		t.Fatal(err)
	}
	if err := verify(); err != nil {
		t.Fatal(err)
	}
}

func TestRunRestrictionRejectsHardLinkedSymlink(t *testing.T) {
	base := t.TempDir()
	run := makeCheckedRun(t, base, "main")
	link := filepath.Join(run, "link")
	if err := os.Symlink("relative-target", link); err != nil {
		t.Fatal(err)
	}
	alias := filepath.Join(makeCheckedRun(t, base, "i9"), "alias")
	if err := os.Link(link, alias); err != nil {
		t.Fatal(err)
	}
	var receipt runChecks
	verify := func() error {
		return receipt.verify(t.Context(), base, "7", "main", uint32(os.Geteuid()), uint32(os.Getegid()))
	}
	if err := verify(); err == nil || receipt.leaf != "" {
		t.Fatal("linked symlink inode accepted across run roots")
	}
	if err := os.Remove(alias); err != nil {
		t.Fatal(err)
	}
	if err := verify(); err != nil {
		t.Fatalf("ordinary symlink rejected: %v", err)
	}
}

func BenchmarkRunDirectory(b *testing.B) {
	for _, files := range []int{1, 4096} {
		b.Run(strconv.Itoa(files), func(b *testing.B) {
			base := b.TempDir()
			dir := makeCheckedRun(b, base, "i1")
			for i := 0; i < files; i++ {
				if err := os.WriteFile(filepath.Join(dir, strconv.Itoa(i)), nil, 0600); err != nil {
					b.Fatal(err)
				}
			}
			uid, gid := uint32(os.Geteuid()), uint32(os.Getegid())
			for _, mode := range []string{"fresh", "reuse"} {
				b.Run(mode, func(b *testing.B) {
					ctx := b.Context()
					var receipt runChecks
					if err := receipt.verify(ctx, base, "7", "i1", uid, gid); err != nil {
						b.Fatal(err)
					}
					b.ReportAllocs()
					b.ResetTimer()
					for i := 0; i < b.N; i++ {
						if mode == "fresh" {
							receipt = runChecks{}
						}
						if err := receipt.verify(ctx, base, "7", "i1", uid, gid); err != nil {
							b.Fatal(err)
						}
					}
				})
			}
		})
	}
}

// Change a synthetic directory immediately after its first batch was read.
// This avoids racing a timer against the filesystem.
type runTreeMutation struct {
	context.Context
	checks int
	mutate func()
}

func (m *runTreeMutation) Err() error {
	m.checks++
	if m.checks == 3 {
		m.mutate()
	}
	return m.Context.Err()
}

func TestRunTreeRejectsSwapDuringEnumeration(t *testing.T) {
	for _, scenario := range []string{"child", "mtime_restored"} {
		t.Run(scenario, func(t *testing.T) {
			base := t.TempDir()
			dir := makeCheckedRun(t, base, "i1")
			sub := filepath.Join(dir, "child")
			if err := os.Mkdir(sub, 0750); err != nil {
				t.Fatal(err)
			}
			r, err := os.OpenRoot(dir)
			if err != nil {
				t.Fatal(err)
			}
			defer r.Close()
			info, err := r.Stat(".")
			if err != nil {
				t.Fatal(err)
			}
			ctx := &runTreeMutation{Context: t.Context(), mutate: func() {
				if scenario == "child" {
					if err := os.Rename(sub, filepath.Join(base, "moved")); err != nil {
						t.Fatal(err)
					}
					if err := os.Mkdir(sub, 0750); err != nil {
						t.Fatal(err)
					}
					return
				}
				// Ensure ctime moves even on filesystems with coarser ticks.
				start := time.Now()
				for {
					if err := os.Chtimes(dir, info.ModTime(), info.ModTime()); err != nil {
						t.Fatal(err)
					}
					now, err := r.Stat(".")
					if err != nil {
						t.Fatal(err)
					}
					if !sameRunDirectoryChange(info, now) {
						break
					}
					if time.Since(start) > 2*time.Second {
						t.Fatal("ctime did not advance")
					}
					time.Sleep(time.Millisecond)
				}
			}}
			if err := checkRunTree(ctx, r, info, info); err == nil || ctx.checks < 3 {
				t.Fatal("accepted a modified directory as a verified generation")
			}
		})
	}
}
