//go:build linux

package localfiles

import (
	"errors"
	"os"
	"runtime"
	"strconv"
	"strings"

	"golang.org/x/sys/unix"
)

// Mount identity is a property of the open descriptor. A bind mount can
// have exactly the same device, inode and permissions as its source.
func fileMountID(file *os.File) (uint64, error) {
	defer runtime.KeepAlive(file)
	fd := int(file.Fd())
	var st unix.Statx_t
	if err := unix.Statx(fd, "", unix.AT_EMPTY_PATH, unix.STATX_MNT_ID, &st); err == nil &&
		st.Mask&unix.STATX_MNT_ID != 0 && st.Mnt_id != 0 {
		return st.Mnt_id, nil
	}
	// Linux before 5.8 and profiles that block statx still expose the
	// mount ID in fdinfo. Do not substitute st_dev on failure.
	raw, err := os.ReadFile("/proc/thread-self/fdinfo/" + strconv.Itoa(fd))
	if err != nil {
		return 0, err
	}
	for line := range strings.SplitSeq(string(raw), "\n") {
		if s, ok := strings.CutPrefix(line, "mnt_id:"); ok {
			if id, err := strconv.ParseUint(strings.TrimSpace(s), 10, 64); err == nil && id != 0 {
				return id, nil
			}
			break
		}
	}
	return 0, errors.New("unavailable mount identity")
}

func checkChildMount(parent, child *os.Root) error {
	dir, err := child.OpenFile(".", unix.O_PATH|unix.O_DIRECTORY, 0)
	if err != nil {
		return err
	}
	defer dir.Close()
	return checkFileMount(parent, dir)
}

func checkFileMount(parent *os.Root, file *os.File) error {
	dir, err := parent.OpenFile(".", unix.O_PATH|unix.O_DIRECTORY, 0)
	if err != nil {
		return err
	}
	defer dir.Close()
	return CheckSameMount(dir, file)
}

// CheckSameMount is for recursive descriptor-based walks that do not
// descend via OpenChild. Both handles remain open during the comparison.
func CheckSameMount(dir, file *os.File) error {
	a, err := fileMountID(dir)
	if err != nil {
		return err
	}
	b, err := fileMountID(file)
	if err != nil {
		return err
	}
	if a != b {
		return ErrInvalidPath
	}
	return nil
}
