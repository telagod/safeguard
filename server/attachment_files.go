package server

import (
	"errors"
	"io"
	"os"
	"path/filepath"
	"strings"

	"github.com/telagod/safeguard/internal/localfiles"
)

func sameOpenDirectory(root *os.Root, rel string, pinned *os.Root) bool {
	current, err := localfiles.OpenDataDir(root, rel, 0)
	if err != nil {
		return false
	}
	defer current.Close()
	before, err := pinned.Stat(".")
	if err != nil {
		return false
	}
	after, err := current.Stat(".")
	return err == nil && os.SameFile(before, after)
}

// writeNewAttachment writes only a fresh file in an already-open directory.
// Failed copies never truncate or remove a pre-existing upload.
func writeNewAttachment(dir *os.Root, name string, src io.Reader, size int64, mode os.FileMode) error {
	if !filepath.IsLocal(name) || name == "." || filepath.Base(name) != name || strings.ContainsAny(name, `/\`) {
		return errPathEscape
	}
	out, err := dir.OpenFile(name, os.O_WRONLY|os.O_CREATE|os.O_EXCL, mode)
	if err != nil {
		return err
	}
	created, err := out.Stat()
	if err != nil || !created.Mode().IsRegular() || !localfiles.SingleLink(out, created) {
		out.Close()
		return errPathEscape
	}
	n, err := io.Copy(out, io.LimitReader(src, size+1))
	if err == nil && n != size {
		err = io.ErrUnexpectedEOF
	}
	if current, statErr := out.Stat(); statErr != nil || !localfiles.SingleLink(out, current) || current.Size() != n {
		err = errors.Join(err, errPathEscape)
	}
	err = errors.Join(err, out.Close())
	current, statErr := dir.Lstat(name)
	if statErr != nil || !os.SameFile(created, current) || !localfiles.SingleLink(nil, current) {
		return errors.Join(err, errPathEscape)
	}
	if err != nil {
		_ = dir.Remove(name)
	}
	return err
}
