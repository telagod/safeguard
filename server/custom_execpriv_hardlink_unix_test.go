//go:build unix

package server

import (
	"os"
	"path/filepath"
	"syscall"
	"testing"
)

func TestAllowPreSharedHardLink(t *testing.T) {
	cases := []struct {
		name string
		st   *syscall.Stat_t
		gid  int
		want bool
	}{
		{
			name: "nil stat",
			st:   nil,
			gid:  10001,
			want: false,
		},
		{
			name: "non-positive gid zero",
			st:   &syscall.Stat_t{Uid: 10001, Gid: 10001, Nlink: 2},
			gid:  0,
			want: false,
		},
		{
			name: "non-positive gid negative",
			st:   &syscall.Stat_t{Uid: 10001, Gid: 10001, Nlink: 2},
			gid:  -1,
			want: false,
		},
		{
			name: "root-owned root group",
			st:   &syscall.Stat_t{Uid: 0, Gid: 0, Nlink: 2},
			gid:  10001,
			want: false,
		},
		{
			name: "root-owned with executor gid",
			st:   &syscall.Stat_t{Uid: 0, Gid: 10001, Nlink: 2},
			gid:  10001,
			want: false,
		},
		{
			name: "other non-root group",
			st:   &syscall.Stat_t{Uid: 1000, Gid: 1000, Nlink: 2},
			gid:  10001,
			want: false,
		},
		{
			name: "matching non-root executor group",
			st:   &syscall.Stat_t{Uid: 10001, Gid: 10001, Nlink: 2},
			gid:  10001,
			want: true,
		},
	}

	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			if got := allowPreSharedHardLink(tc.st, tc.gid); got != tc.want {
				t.Fatalf("allowPreSharedHardLink(%+v, %d) = %v, want %v", tc.st, tc.gid, got, tc.want)
			}
		})
	}
}

func TestShareWithExecGroupAllowsPreSharedHardLink(t *testing.T) {
	if os.Getuid() == 0 {
		t.Skip("requires non-root uid so pre-shared hardlinks are non-root owned")
	}
	gid := os.Getgid()
	if gid <= 0 {
		t.Skip("requires positive non-root gid")
	}

	dir := t.TempDir()
	orig := filepath.Join(dir, "a.txt")
	link := filepath.Join(dir, "b.txt")

	if err := os.WriteFile(orig, []byte("payload"), 0o600); err != nil {
		t.Fatal(err)
	}
	if err := os.Chmod(orig, 0o600); err != nil {
		t.Fatal(err)
	}
	if err := os.Link(orig, link); err != nil {
		t.Fatal(err)
	}

	if err := shareWithExecGroup(dir, gid); err != nil {
		t.Fatalf("shareWithExecGroup failed on pre-shared hard link: %v", err)
	}

	for _, p := range []string{orig, link} {
		fi, err := os.Stat(p)
		if err != nil {
			t.Fatal(err)
		}
		if fi.Mode().Perm() != 0o600 {
			t.Fatalf("%s mode changed to %04o, want 0600 (untouched)", p, fi.Mode().Perm())
		}
	}
}
