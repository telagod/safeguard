//go:build unix

package server

import (
	"crypto/rand"
	"crypto/sha256"
	"errors"
	"fmt"
	"io"
	"io/fs"
	"log"
	"os"
	"path/filepath"
	"syscall"

	"github.com/telagod/safeguard/internal/localfiles"
)

// Records include the required run mode. A permission policy change invalidates
// records in place, so a stricter startup never reuses the older 02775 layout.
const execPermissionCacheDir = ".exec-permissions-v1"

var errExecPermissionTreeChanged = errors.New("directory changed during permission migration")

type execPermissionCache struct {
	root             *os.Root
	dataDir          string
	uid              uint32
	reused, migrated int
}

func (c *execPermissionCache) record(gid int, signature string) string {
	// v4 also removes access for unrelated accounts on legacy task entries.
	// Revisit older uploads even when their directory metadata is unchanged.
	return fmt.Sprintf("v4 %d %d %o\n%s", c.uid, gid, runDirMode, signature)
}

func openExecPermissionCache(dataDir string) (*execPermissionCache, error) {
	data, err := os.OpenRoot(dataDir)
	if err != nil {
		return nil, err
	}
	defer data.Close()
	info, err := data.Stat(".")
	if err != nil {
		return nil, err
	}
	st, ok := info.Sys().(*syscall.Stat_t)
	if !ok || st.Uid != 0 || info.Mode().Perm()&0o022 != 0 {
		// An executor able to replace the cache directory must not supply migration
		// records. Keep the original full walk for such deployments; the isolation
		// self-test still decides whether the server may start.
		log.Printf("[exec] permission migration cache unavailable: data directory is not root-owned and write-protected; using full walk")
		return nil, nil
	}
	if err := data.Mkdir(execPermissionCacheDir, 0o700); err != nil && !errors.Is(err, fs.ErrExist) {
		return nil, err
	}
	// The checked parent is not writable by the executor, so it cannot swap this
	// entry between Lstat and OpenRoot. Do not follow an existing cache symlink.
	info, err = data.Lstat(execPermissionCacheDir)
	if err != nil {
		return nil, err
	}
	st, ok = info.Sys().(*syscall.Stat_t)
	if !ok || !info.IsDir() || st.Uid != 0 || info.Mode().Perm() != 0o700 {
		return nil, fmt.Errorf("%s must be a root-owned 0700 directory", execPermissionCacheDir)
	}
	root, err := localfiles.OpenChild(data, execPermissionCacheDir, 0)
	if err != nil {
		return nil, err
	}
	got, err := root.Stat(".")
	if err != nil || !os.SameFile(info, got) {
		root.Close()
		return nil, fmt.Errorf("permission migration cache changed while opening")
	}
	return &execPermissionCache{root: root, dataDir: dataDir}, nil
}

func (c *execPermissionCache) sync() error {
	dir, err := c.root.Open(".")
	if err != nil {
		return err
	}
	return errors.Join(dir.Sync(), dir.Close())
}

// share checks only the directory itself on a warm start. Changed/replaced roots,
// a changed executor identity, missing/invalid records or a new policy version take
// the original no-follow recursive path. Direct additions/removals invalidate the
// directory mtime too. Restores bypass the cache entirely.
func (c *execPermissionCache) share(path string, gid int, migrate func() error) error {
	if c == nil {
		err := migrate()
		if errors.Is(err, errExecPermissionTreeChanged) {
			return nil // No completion record: retain the original best-effort walk.
		}
		return err
	}
	before, signature, err := execPermissionSignature(path)
	if err != nil {
		return err
	}
	if signature == "" { // A former directory may now be a file or a link.
		// No completion record either way, but a file that vanished or turned
		// into a socket during the walk must not fail the start.
		if err := migrate(); err != nil && !errors.Is(err, errExecPermissionTreeChanged) {
			return err
		}
		return nil
	}
	rel, err := filepath.Rel(c.dataDir, path)
	if err != nil || rel == "." || !filepath.IsLocal(rel) {
		return fmt.Errorf("permission migration path %s is outside %s", path, c.dataDir)
	}
	name := fmt.Sprintf("%x", sha256.Sum256([]byte(rel)))
	if c.matches(name, c.record(gid, signature)) {
		c.reused++
		return nil
	}
	// Remove an obsolete record before starting: a failed or interrupted pass
	// must never leave a completion record that could become valid again.
	if err := c.root.Remove(name); err == nil {
		// Make invalidation durable before changing any permissions. A crash
		// during migration must not resurrect the previous completion.
		if err := c.sync(); err != nil {
			return err
		}
	} else if !errors.Is(err, fs.ErrNotExist) {
		return err
	}
	if err := migrate(); err != nil {
		if errors.Is(err, errExecPermissionTreeChanged) {
			return nil // An incomplete walk must not leave a completion record.
		}
		return err
	}
	after, signature, err := execPermissionSignature(path)
	if err != nil {
		return err
	}
	if signature == "" || !os.SameFile(before, after) {
		return fmt.Errorf("permission migration directory changed: %s", path)
	}
	if !samePermissionDirectoryEntries(before, after) {
		// The walk may have missed entries added after ReadDir. Do not certify
		// that newer directory snapshot; retry on the next start instead.
		return nil
	}
	// Publish only a complete record, never write through a pre-existing name.
	tmp := ".tmp-" + rand.Text()
	f, err := c.root.OpenFile(tmp, os.O_WRONLY|os.O_CREATE|os.O_EXCL, 0o600)
	if err != nil {
		return err
	}
	defer c.root.Remove(tmp)
	_, writeErr := io.WriteString(f, c.record(gid, signature))
	syncErr := f.Sync()
	closeErr := f.Close()
	if err := errors.Join(writeErr, syncErr, closeErr); err != nil {
		return err
	}
	if err := c.root.Rename(tmp, name); err != nil {
		return err
	}
	if err := c.sync(); err != nil {
		return errors.Join(err, c.root.Remove(name))
	}
	c.migrated++
	return nil
}

// On tmpfs, multiple directory entries can change within a single kernel
// tick. The size tracks entry additions even when both timestamps collide.
// Link counts also detect child directory changes on other filesystems.
// Migration may change the root's permissions, owner and ctime itself.
func samePermissionDirectoryEntries(before, after os.FileInfo) bool {
	a, aok := before.Sys().(*syscall.Stat_t)
	b, bok := after.Sys().(*syscall.Stat_t)
	return aok && bok && a.Nlink == b.Nlink && before.Size() == after.Size() && before.ModTime().Equal(after.ModTime())
}

func execPermissionSignature(path string) (os.FileInfo, string, error) {
	info, err := os.Lstat(path)
	if err != nil || !info.IsDir() {
		return info, "", err
	}
	st, ok := info.Sys().(*syscall.Stat_t)
	if !ok {
		return info, "", fmt.Errorf("no ownership information for %s", path)
	}
	return info, fmt.Sprintf("%d %d %d %d %o %d %s %d %d\n", st.Dev, st.Ino, st.Uid, st.Gid, info.Mode(), info.ModTime().UnixNano(), execPermissionChangeTime(st), info.Size(), st.Nlink), nil
}

func (c *execPermissionCache) matches(name, signature string) bool {
	f, err := localfiles.OpenRegular(c.root, name, nil)
	if err != nil {
		return false
	}
	defer f.Close()
	info, err := f.Stat()
	if err != nil || info.Mode() != 0o600 || info.Size() != int64(len(signature)) {
		return false
	}
	st, ok := info.Sys().(*syscall.Stat_t)
	if !ok || st.Uid != 0 || st.Nlink != 1 {
		return false
	}
	b, err := io.ReadAll(io.LimitReader(f, 512))
	return err == nil && string(b) == signature
}
