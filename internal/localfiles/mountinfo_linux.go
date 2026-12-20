//go:build linux

package localfiles

import (
	"bufio"
	"bytes"
	"errors"
	"io"
	"os"
	"path/filepath"
	"strconv"
	"strings"
)

var mountPathEscapes = strings.NewReplacer(`\`, `\134`, " ", `\040`, "\t", `\011`, "\n", `\012`)

// CheckTreeMounts rejects any mounts on or below rel, including file
// mounts. The root itself may be a dedicated storage volume. Passing "."
// checks all its descendants. Resolve the pinned root in this thread's
// namespace, without following any links below it.
func CheckTreeMounts(root *os.Root, rel string) (err error) {
	dir, err := root.Open(".")
	if err != nil {
		return err
	}
	defer func() { err = errors.Join(err, dir.Close()) }()
	base, err := os.Readlink("/proc/thread-self/fd/" + strconv.Itoa(int(dir.Fd())))
	if err != nil || !filepath.IsAbs(base) || filepath.Clean(base) != base ||
		strings.HasSuffix(base, " (deleted)") || !filepath.IsLocal(rel) || filepath.Clean(rel) != rel {
		return errors.New("cannot resolve the pinned storage root")
	}
	f, err := os.Open("/proc/thread-self/mountinfo")
	if err != nil {
		return err
	}
	defer func() { err = errors.Join(err, f.Close()) }()
	return checkMountTable(f, filepath.Join(base, rel), rel == ".")
}

func checkMountTable(table io.Reader, task string, allowRoot bool) error {
	// mountinfo field 5 uses octal escapes for these four characters.
	// Compare encoded bytes to avoid decoding arbitrary paths in the table.
	target := []byte(mountPathEscapes.Replace(task))
	scan := bufio.NewScanner(table)
	foundParent := false
	for scan.Scan() {
		line := scan.Bytes()
		for range 4 {
			var ok bool
			_, line, ok = bytes.Cut(line, []byte(" "))
			if !ok {
				return errors.New("invalid mount table")
			}
		}
		point, tail, _ := bytes.Cut(line, []byte(" "))
		if len(point) == 0 || point[0] != '/' || !bytes.Contains(tail, []byte(" - ")) {
			return errors.New("invalid mount point")
		}
		if allowRoot && bytes.Equal(point, target) {
			foundParent = true
			continue
		}
		if len(target) == 1 || bytes.HasPrefix(point, target) && (len(point) == len(target) || point[len(target)] == '/') {
			return errors.New("unexpected bind or mount inside a protected directory")
		}
		if !foundParent && (len(point) == 1 ||
			len(point) < len(target) && target[len(point)] == '/' && bytes.HasPrefix(target, point)) {
			foundParent = true
		}
	}
	if err := scan.Err(); err != nil {
		return err
	}
	if !foundParent {
		return errors.New("missing storage parent mount")
	}
	return nil
}
