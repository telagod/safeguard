//go:build linux

package server

import (
	"os"
	"path/filepath"
	"syscall"
	"testing"

	pgdb "github.com/telagod/safeguard/db"
)

func TestTaskArchiveLocalDeleteMountsAsRoot(t *testing.T) {
	data := t.TempDir()
	root := taskArchiveRoot(data)
	// Both documented volume boundaries are allowed. A mount over a single
	// package must be rejected even if its device and contents match.
	mountTmpfs(t, filepath.Dir(root), root)
	job := localDeleteFixture(t, data)
	staged := job.ArchivePath + ".deleting-71"
	other := filepath.Join(root, "fixture")
	mustWriteFile(t, other, "synthetic")
	for _, target := range []string{job.ArchivePath, staged} {
		if target == staged {
			if err := os.Rename(job.ArchivePath, staged); err != nil {
				t.Fatal(err)
			}
		}
		if err := syscall.Mount(other, target, "", syscall.MS_BIND, ""); err != nil {
			t.Fatal(err)
		}
		func() {
			defer func() {
				if err := syscall.Unmount(target, syscall.MNT_DETACH); err != nil {
					t.Fatal(err)
				}
			}()
			if d, err := stageLocalArchiveDelete(data, job); err == nil || d != nil {
				t.Fatal("accepted a mounted package")
			}
			if target == staged {
				noRow := func(int64) (*pgdb.TaskArchive, error) { return nil, nil }
				if err := recoverLocalArchiveDeletes(data, noRow); err == nil {
					t.Fatal("recovery accepted a mounted package")
				}
			}
		}()
		if _, err := os.Lstat(target); err != nil {
			t.Fatal("lost underlying package", err)
		}
	}
	d, err := stageLocalArchiveDelete(data, job)
	if err != nil || d == nil {
		t.Fatal("could not resume deletion on a separate archive volume", err)
	}
	defer d.dir.Close()
	defer d.close()
	if err := d.commit(); err != nil {
		t.Fatal(err)
	}
	for _, path := range []string{staged, staged + "." + job.SHA256} {
		if _, err := os.Lstat(path); !os.IsNotExist(err) {
			t.Fatal("package remained after commit", err)
		}
	}
	if got, err := os.ReadFile(other); err != nil || string(got) != "synthetic" {
		t.Fatal("lost unrelated package", err)
	}
}
