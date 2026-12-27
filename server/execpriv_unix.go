//go:build unix

package server

import (
	"errors"
	"fmt"
	"io"
	"io/fs"
	"log"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"strconv"
	"strings"
	"syscall"
	"time"

	"github.com/telagod/safeguard/agent"
	"github.com/telagod/safeguard/internal/localfiles"
	"golang.org/x/sys/unix"
)

// Environment names the shims read. They carry no secret: the executor id, the real
// bash path and the executor's home directory.
const (
	envExecBash = "SAFEGUARD_EXEC_BASH"
	envExecUID  = "SAFEGUARD_EXEC_UID"
	envExecGID  = "SAFEGUARD_EXEC_GID"
	envExecHome = "SAFEGUARD_EXEC_HOME"
)

// execHomeDir is the executor's home under the data directory. The server's HOME
// (/root in the image) is not writable for the executor, so caches of npm, go, pip,
// bbot or Playwright would fail there.
const execHomeDir = "exec-home"

func execPrivilegeSupported() bool { return true }

func serverIsRoot() bool { return os.Geteuid() == 0 }

// applyExecCredential drops credentials in the child before it runs any code.
// On Linux the already unprivileged child goes through the same no_new_privs
// shim as Bash. Explicit parameters survive because the child already has the
// executor identity. A failed setup must prevent Cmd.Start.
func applyExecCredential(c *exec.Cmd, p ExecPrivilege) {
	if !p.Enabled || c.Err != nil {
		return
	}
	if err := validateExecutorIDs(int(p.UID), int(p.GID)); err != nil {
		c.Err = err
		return
	}
	if runtime.GOOS == "linux" {
		if c.Path == "" || len(c.Args) == 0 {
			c.Err = errors.New("missing executor command")
			return
		}
		self, args, err := execDropCommand(p, c.Path, c.Args[1:])
		if err != nil {
			c.Err = err
			return
		}
		c.Path, c.Args = self, append([]string{self}, args...)
	}
	if c.SysProcAttr == nil {
		c.SysProcAttr = &syscall.SysProcAttr{}
	}
	c.SysProcAttr.Credential = &syscall.Credential{Uid: p.UID, Gid: p.GID, Groups: []uint32{p.GID}}
	if c.Env == nil {
		c.Env = agentProcessEnv(p)
	}
	if home := execHomeEnv(); home != nil {
		c.Env = append(c.Env, home...) // later entries win in exec.Cmd
	}
}

// execHomeEnv returns HOME and XDG_CACHE_HOME for an executor process, or nil when
// PrepareExecPrivilege has not set up the home.
func execHomeEnv() []string {
	home := os.Getenv(envExecHome)
	if home == "" {
		return nil
	}
	return []string{"HOME=" + home, "XDG_CACHE_HOME=" + filepath.Join(home, ".cache")}
}

// Neither executor directory is a separate storage volume. Reject binds on
// the entry and anywhere below it before granting access to the executor.
func prepareExecPrivateDir(dataDir, name string, uid, gid int, mode os.FileMode) (string, error) {
	abs, err := filepath.Abs(dataDir)
	if err != nil {
		return "", err
	}
	data, err := os.OpenRoot(abs)
	if err != nil {
		return "", err
	}
	defer data.Close()
	dir, err := localfiles.OpenChild(data, name, mode)
	if err != nil {
		return "", err
	}
	defer dir.Close()
	if err := localfiles.CheckTreeMounts(dir, "."); err != nil {
		return "", err
	}
	f, err := dir.Open(".")
	if err != nil {
		return "", err
	}
	if err := errors.Join(setOpenedDirectoryIdentity(f, uid, gid, mode), f.Close()); err != nil {
		return "", err
	}
	return filepath.Join(abs, name), nil
}

// prepareExecHome creates the executor's home, owned by the executor, and records
// its path for the shims and applyExecCredential.
func prepareExecHome(p ExecPrivilege, dataDir string) error {
	home, err := prepareExecPrivateDir(dataDir, execHomeDir, int(p.UID), int(p.GID), 0o700)
	if err != nil {
		return err
	}
	return os.Setenv(envExecHome, home)
}

// execScriptDir is the directory under the data directory that custom-tool scripts
// are written to when agent processes run as the executor.
const execScriptDir = "exec-scripts"

// prepareExecScriptDir creates the script directory and returns its path. It is
// owned by root with the executor as its group and mode 0750: the executor can
// reach and read a script there, and cannot create, rename or replace an entry.
// The run directory is no place for the script: the executor can write there, and
// could turn the script's directory into a symlink that root then writes through.
func prepareExecScriptDir(p ExecPrivilege, dataDir string) (string, error) {
	return prepareExecPrivateDir(dataDir, execScriptDir, 0, int(p.GID), 0o750)
}

// prepareNormaTaskDir creates dir, the directory Norma keeps background-task output
// in: os.TempDir()/norma, a path SAFEGUARD does not choose. Norma creates it with the
// first session and writes <session>/tasks/task_<n>.output below it from the server
// process. The temp directory is world-writable: an executor process that runs
// before that first session could create dir itself and place symlinks in it for
// the server to write through. Created here, before any agent process starts, it is
// root:root 0755. What is found at dir afterwards, created here or already there,
// goes through checkNormaTaskDir, which fails the start for a symlink, for a file
// and for a directory the executor p can write in or replace. Any other directory
// already there is used as found, with a warning when root does not own it or its
// group can write in it: it may belong to another user of this host. A directory
// that was already there is never chmodded, chowned, renamed or removed. Nothing is
// checked or created when the privilege drop is disabled.
func prepareNormaTaskDir(dir string, p ExecPrivilege) error {
	if !p.Enabled {
		return nil
	}
	if err := os.Mkdir(dir, 0o755); err != nil && !errors.Is(err, fs.ErrExist) {
		return err
	}
	fi, err := os.Lstat(dir)
	if err != nil {
		return err
	}
	// The parent is followed: TMPDIR may be a symlink, and its destination holds dir.
	parent, err := os.Stat(filepath.Dir(dir))
	if err != nil {
		return err
	}
	st, ok := fi.Sys().(*syscall.Stat_t)
	pst, pok := parent.Sys().(*syscall.Stat_t)
	if !ok || !pok {
		return fmt.Errorf("%s: no owner in its file information", dir)
	}
	warning, err := checkNormaTaskDir(dir, normaTaskDirFacts{
		mode: fi.Mode(), uid: st.Uid, gid: st.Gid,
		parentMode: parent.Mode(), parentUID: pst.Uid, parentGID: pst.Gid,
	}, p.UID, p.GID)
	if err != nil {
		return err
	}
	if warning != "" {
		log.Printf("[exec] %s (uid %d, mode %v) %s", dir, st.Uid, fi.Mode().Perm(), warning)
	}
	return nil
}

// normaTaskDirFacts is what prepareNormaTaskDir reads about <temp>/norma: the Lstat
// of the path (mode carries the file type) and the Stat of its parent directory.
type normaTaskDirFacts struct {
	mode                 fs.FileMode
	uid, gid             uint32
	parentMode           fs.FileMode
	parentUID, parentGID uint32
}

// checkNormaTaskDir decides whether the server may write background-task output
// below dir while agent processes run as execUID and execGID. It decides from the
// owners and the mode bits in f and from the executor identity; an access check
// would answer for root, which the server is. It returns an error when the start
// must fail:
//   - dir is a symlink or not a directory;
//   - the executor uid owns dir: it can change the mode and, even in a sticky
//     parent, rename dir and put another in its place;
//   - the group or other bits let the executor write in dir;
//   - the executor owns the parent directory, or can write in it and it is not
//     sticky: it can rename dir and put another in its place.
//
// Otherwise it returns the reason for a warning, or "" for a directory that root
// owns and only root can write in.
func checkNormaTaskDir(dir string, f normaTaskDirFacts, execUID, execGID uint32) (warning string, err error) {
	refuse := func(why string) error {
		return fmt.Errorf("%s (owner %d:%d, mode %v) cannot hold background-task output while agent processes run as uid %d gid %d: %s; remove the directory or set TMPDIR to a directory the executor cannot write", dir, f.uid, f.gid, f.mode, execUID, execGID, why)
	}
	if f.mode&fs.ModeSymlink != 0 {
		return "", refuse("it is a symbolic link")
	}
	if !f.mode.IsDir() {
		return "", refuse("it is not a directory")
	}
	if why := normaTaskDirExecWrite(f.mode.Perm(), f.uid, f.gid, execUID, execGID); why != "" {
		return "", refuse(why)
	}
	parent := fmt.Sprintf("its parent directory (owner %d:%d, mode %v)", f.parentUID, f.parentGID, f.parentMode)
	if f.parentUID == execUID {
		return "", refuse(parent + " is owned by the executor, which can rename the directory and put another in its place")
	}
	if f.parentMode&fs.ModeSticky == 0 && normaTaskDirExecWrite(f.parentMode.Perm(), f.parentUID, f.parentGID, execUID, execGID) != "" {
		return "", refuse(parent + " is writable by the executor and not sticky: the executor can rename the directory and put another in its place")
	}
	if f.uid != 0 || f.mode.Perm()&0o022 != 0 {
		return "is not a root-owned directory only root can write in: background-task output written there is not protected from its owner", nil
	}
	return "", nil
}

// normaTaskDirExecWrite reports why the executor (execUID, execGID) can write in a
// directory with the permission bits perm, the owner uid and the group gid, or ""
// when it cannot. The owner counts whatever the bits say: it can change them.
func normaTaskDirExecWrite(perm fs.FileMode, uid, gid, execUID, execGID uint32) string {
	switch {
	case uid == execUID:
		return fmt.Sprintf("it is owned by the executor uid %d", execUID)
	case gid == execGID && perm&0o020 != 0:
		return fmt.Sprintf("its group is the executor gid %d and it is group-writable", execGID)
	case perm&0o002 != 0:
		return "it is writable by others"
	}
	return ""
}

// prepareExecScript lets the executor read a script the server wrote: the file stays
// root-owned and becomes readable by the executor group only.
func prepareExecScript(p ExecPrivilege, path string) error {
	if !p.Enabled {
		return nil
	}
	f, err := openExecRegular(path)
	if err != nil {
		return err
	}
	defer f.Close()
	if err := f.Chown(-1, int(p.GID)); err != nil {
		return err
	}
	return f.Chmod(0o640)
}

// PrepareExecPrivilege sets up the state the executor needs before the server opens
// its stores. Only the run directories are shared with the executor group (setgid,
// group read/write, umask 002): tasks/<id>/main, tasks/<id>/i<N> and sessions/<id>.
// Their parents (tasks/, sessions/ and tasks/<id>) are root:root 0755, so the
// executor cannot create, rename or remove a run directory, and no run directory is
// an ancestor of another. Inside a run directory new subdirectories inherit the
// group. The entries a task directory held before this layout are shared with the
// group too (shareTaskDir). Command-output spills leave the run directories for
// <data>/spill, which the
// executor group reads and cannot change (makeSpillDir). The key files and the
// config file (which can hold the database DSN) are restricted to root; the config
// file is forced to 0600 even when the executor drop is disabled. Successful
// directory migrations are recorded outside workspaces (execPermissionCacheDir).
// Nothing else under the data directory changes; directories a
// root-only path needs are left as they are. It sets p.ScriptDir to the script
// directory it creates, and creates the directory of Norma's background-task output
// under the temp directory (prepareNormaTaskDir); it fails when that directory is
// already there and the executor can write in it or replace it.
func PrepareExecPrivilege(p *ExecPrivilege, dataDir, keyDir, configPath string) error {
	if p.Enabled {
		if err := validateExecutorIDs(int(p.UID), int(p.GID)); err != nil {
			return err
		}
		if err := checkPanelFileLocations(dataDir, keyDir, configPath); err != nil {
			return err
		}
		// A later isolation probe cannot undo a privileged operation through
		// an ancestor that the executor was free to replace during startup.
		if failures := replaceableDirFailures([]string{dataDir, keyDir, configDir(configPath)}, p.UID, p.GID); len(failures) > 0 {
			return errors.New(strings.Join(failures, "; "))
		}
	}
	// The config file can hold the database DSN, so tighten it on every start,
	// including a non-root local start with the executor drop disabled. Only a
	// root server can also force root ownership; otherwise owner-only 0600 is
	// the best this process can do.
	if err := restrictConfigFile(configPath, p.Enabled); err != nil {
		return err
	}
	if !p.Enabled {
		return nil
	}
	if keyDir != "" {
		for _, name := range []string{jwtKeyFilename, "secret.key"} {
			if err := restrictPanelFile(filepath.Join(keyDir, name), true, true); err != nil {
				return err
			}
		}
	}
	gid := int(p.GID)
	if err := shareRunDirs(dataDir, p.UID, gid); err != nil {
		return fmt.Errorf("share the run directories with the executor group: %w", err)
	}
	scriptDir, err := prepareExecScriptDir(*p, dataDir)
	if err != nil {
		return fmt.Errorf("prepare the executor script directory: %w", err)
	}
	if err := prepareNormaTaskDir(filepath.Join(os.TempDir(), "norma"), *p); err != nil {
		return fmt.Errorf("prepare the background-task output directory: %w", err)
	}
	if err := prepareExecHome(*p, dataDir); err != nil {
		return fmt.Errorf("prepare the executor home: %w", err)
	}
	// Publish process-wide settings only once every preparation has succeeded.
	p.ScriptDir = scriptDir
	agent.SetRunDirMaker(func(base, leaf string) error { return makeRunDir(base, leaf, gid) })
	agent.SetSpillDirMaker(
		func(base, dir string) error { return makeSpillDir(base, dir, gid) },
		func(dir string) error { return shareSpillFiles(dir, gid) },
	)
	if agent.FileToolIdentitySupported() {
		agent.SetFileToolIdentity(&agent.FileToolIdentity{UID: p.UID, GID: p.GID})
	} else {
		log.Printf("[exec] the agent's file tools keep the server's identity on this platform: only their path confinement applies")
	}
	tasks := filepath.Join(dataDir, "tasks")
	// Files and directories the server creates from now on are group-writable, so
	// the executor can write what the server puts in a run directory.
	syscall.Umask(0o002)
	log.Printf("[exec] agent processes run as uid %d gid %d; the run directories under %s are shared with that group", p.UID, p.GID, tasks)
	return nil
}

// Refuse a layout that would expose the just-restricted files when a run tree
// is shared on this or any later start.
func checkPanelFileLocations(dataDir string, paths ...string) error {
	base, err := filepath.Abs(dataDir)
	if err != nil {
		return err
	}
	for _, path := range paths {
		if path == "" {
			continue
		}
		abs, err := filepath.Abs(path)
		if err != nil {
			return err
		}
		for _, dir := range []string{"tasks", "sessions", "spill", execHomeDir, execScriptDir} {
			if isWithinRoot(filepath.Join(base, dir), abs) {
				return fmt.Errorf("panel keys and configuration must be outside %s", dir)
			}
		}
	}
	return nil
}

// restrictConfigFile narrows the config file (which can hold the database DSN) to
// mode 0600. rootOwned additionally makes root its owner: mode 0600 alone leaves
// the file readable by a non-root owner, which is why an enabled executor drop
// (a root server) insists on root ownership too. A missing file is fine.
func restrictConfigFile(path string, rootOwned bool) error {
	return restrictPanelFile(path, rootOwned, false)
}

// openExecRegular pins the parent and the single-link regular file before
// changing any permissions. Only a genuinely absent entry is optional.
func openExecRegular(path string) (*os.File, error) {
	dir := filepath.Dir(path)
	want, err := os.Lstat(dir)
	if err != nil {
		return nil, err
	}
	if !want.IsDir() {
		return nil, errPathEscape
	}
	root, err := os.OpenRoot(dir)
	if err != nil {
		return nil, err
	}
	defer root.Close()
	got, err := root.Stat(".")
	if err != nil || !os.SameFile(want, got) {
		return nil, errPathEscape
	}
	return localfiles.OpenRegular(root, filepath.Base(path), nil)
}

func restrictPanelFile(path string, rootOwned, key bool) error {
	if path == "" {
		return nil
	}
	f, err := openExecRegular(path)
	if errors.Is(err, fs.ErrNotExist) {
		return nil
	}
	if err != nil {
		return fmt.Errorf("restrict %s: %w", path, err)
	}
	defer f.Close()
	fi, err := f.Stat()
	if err != nil {
		return err
	}
	st, ok := fi.Sys().(*syscall.Stat_t)
	if !ok || st.Nlink != 1 {
		return fmt.Errorf("cannot verify ownership and link count of %s", path)
	}
	if rootOwned && st.Uid != 0 {
		if err := f.Chown(0, -1); err != nil {
			return fmt.Errorf("restrict %s to root: %w", path, err)
		}
	}
	if key || fi.Mode()&^os.FileMode(0o600) != 0 {
		if err := f.Chmod(0o600); err != nil {
			return fmt.Errorf("restrict %s to 0600: %w", path, err)
		}
	}
	return nil
}

// setDirOwner makes dir root:gid with mode. dir is opened without following a
// symlink and changed through the descriptor, so a planted link is refused and
// never changes another directory.
func setDirOwner(dir string, gid int, mode os.FileMode) error {
	return setDirectoryIdentity(dir, 0, gid, mode)
}

func setDirectoryIdentity(dir string, uid, gid int, mode os.FileMode) error {
	f, err := os.OpenFile(dir, os.O_RDONLY|syscall.O_DIRECTORY|syscall.O_NOFOLLOW, 0)
	if err != nil {
		return err
	}
	defer f.Close()
	return setOpenedDirectoryIdentity(f, uid, gid, mode)
}

func setOpenedDirectoryIdentity(f *os.File, uid, gid int, mode os.FileMode) error {
	fi, err := f.Stat()
	if err != nil {
		return err
	}
	if st, ok := fi.Sys().(*syscall.Stat_t); ok && int(st.Uid) == uid && int(st.Gid) == gid && fi.Mode() == os.ModeDir|mode {
		return nil // Preserve ctime and a valid migration record on a no-op.
	}
	if err := f.Chown(uid, gid); err != nil {
		return err
	}
	return f.Chmod(mode)
}

// makeRunDir creates the run directory leaf below base. Every directory between
// base and the leaf is root:root 0755, and the leaf alone is shared with the
// executor group. A parent is set before the next level is touched: once it is
// root-only, the executor cannot swap what is below it.
func makeRunDir(base, leaf string, gid int) error {
	return makeLeafDir(base, leaf, gid, runDirMode)
}

// spillDirMode is the mode of a command-output spill directory: the executor group
// reads what the server writes there and cannot create, rename or remove an entry.
const spillDirMode = 0o750

// makeSpillDir protects task and session output directories, including a
// worker's i<N> subdirectory, with root ownership and executor group read access.
func makeSpillDir(base, dir string, gid int) error {
	return makeLeafDir(base, dir, gid, spillDirMode)
}

// shareSpillFiles lets the executor group read the spill files in dir. Norma writes
// them 0600 and the agent reads them back with Bash, which runs as the executor:
// each becomes root:gid 0640. The executor cannot write in dir, so every entry is a
// file the server wrote; it is still opened without following a symlink.
func shareSpillFiles(dir string, gid int) error {
	entries, err := os.ReadDir(dir)
	if err != nil {
		return err
	}
	for _, e := range entries {
		if !e.Type().IsRegular() {
			continue
		}
		f, err := openExecRegular(filepath.Join(dir, e.Name()))
		if err != nil {
			return err
		}
		info, err := f.Stat()
		if err == nil {
			st, ok := info.Sys().(*syscall.Stat_t)
			if !ok || st.Uid != 0 || int(st.Gid) != gid || info.Mode() != 0o640 {
				if err = f.Chown(0, gid); err == nil {
					err = f.Chmod(0o640)
				}
			}
		}
		if err := errors.Join(err, f.Close()); err != nil {
			return err
		}
	}
	return nil
}

// shareRestoredSpillDir puts the ownership back on a spill directory that was
// restored from an archive: the package keeps neither owners nor directory modes.
func shareRestoredSpillDir(p ExecPrivilege, dir string) error {
	if !p.Enabled {
		return nil
	}
	// Archives contain one task and optionally its intent-specific outputs.
	if err := checkExecEntryMounts(dir); err != nil {
		return err
	}
	return shareSpillTree(dir, int(p.GID), true, nil)
}

// Check the entry itself as well as all descendants. The immediate parent
// may reside on its own storage volume.
func checkExecEntryMounts(path string) error {
	parent, err := os.OpenRoot(filepath.Dir(path))
	if err != nil {
		return err
	}
	defer parent.Close()
	return localfiles.CheckTreeMounts(parent, filepath.Base(path))
}

// Cache each protected output directory separately. Creating a new spill in
// i<N> changes its own mtime, not the task directory's. A group change must
// invalidate all of them, including outputs written before the first restart.
func shareSpillTree(dir string, gid int, task bool, cache *execPermissionCache) error {
	share := func(path string) error {
		return cache.share(path, gid, func() error {
			if err := setDirOwner(path, gid, spillDirMode); err != nil {
				return err
			}
			return shareSpillFiles(path, gid)
		})
	}
	if err := share(dir); err != nil || !task {
		return err
	}
	entries, err := os.ReadDir(dir)
	if err != nil {
		return err
	}
	for _, entry := range entries {
		if !entry.IsDir() || !strings.HasPrefix(entry.Name(), "i") || !agent.IsRunDirName(entry.Name()) {
			continue
		}
		if err := share(filepath.Join(dir, entry.Name())); err != nil {
			return err
		}
	}
	return nil
}

// makeLeafDir creates the directory leaf below base with mode and the group gid.
// Every directory between base and the leaf is root:root 0755. A parent is set
// before the next level is touched.
func makeLeafDir(base, leaf string, gid int, leafMode os.FileMode) error {
	rel, err := filepath.Rel(base, leaf)
	if err != nil || rel == "." || !filepath.IsLocal(rel) {
		return fmt.Errorf("%s is not below %s", leaf, base)
	}
	parts := strings.Split(rel, string(filepath.Separator))
	data, err := os.OpenRoot(base)
	if err != nil {
		return err
	}
	defer data.Close()
	for i := range parts {
		group, mode := 0, os.FileMode(0o755)
		// Keep the task's protected output directory intact while creating
		// a nested worker spill directory.
		if i == len(parts)-1 || (leafMode == spillDirMode && i == 2 && parts[0] == "spill" && parts[1] == "tasks") {
			group, mode = gid, leafMode
		}
		dir, err := localfiles.OpenDataDir(data, filepath.Join(parts[:i+1]...), mode.Perm())
		if err != nil {
			return err
		}
		if i == len(parts)-1 {
			err = localfiles.CheckTreeMounts(dir, ".")
		}
		if err == nil {
			err = setPinnedDirOwner(dir, group, mode)
		}
		if err := errors.Join(err, dir.Close()); err != nil {
			return err
		}
	}
	return nil
}

func setPinnedDirOwner(dir *os.Root, gid int, mode os.FileMode) error {
	f, err := dir.Open(".")
	if err != nil {
		return err
	}
	return errors.Join(setOpenedDirectoryIdentity(f, 0, gid, mode), f.Close())
}

// shareRunDirs applies the run-directory layout to what is on disk: tasks/ and
// sessions/ become root:root 0755, each task directory too, and each run directory
// (sessions/<id>, tasks/<id>/main, tasks/<id>/i<N>) is shared with the executor
// group with what it holds, like the older entries of a task directory.
// Existing task, worker, and session spill directories receive separate
// read-only group access. Completed migrations still check mount boundaries
// before reusing the cached permission record.
func shareRunDirs(dataDir string, uid uint32, gid int) error {
	if err := os.MkdirAll(dataDir, 0o755); err != nil {
		return err
	}
	started := time.Now()
	cache, err := openExecPermissionCache(dataDir)
	if err != nil {
		return err
	}
	if cache != nil {
		cache.uid = uid
		defer cache.root.Close()
	}
	data, err := os.OpenRoot(dataDir)
	if err != nil {
		return err
	}
	defer data.Close()
	for _, sub := range []string{"tasks", "sessions"} {
		if err := shareExistingRuns(data, dataDir, sub, gid, false, cache); err != nil {
			return err
		}
	}
	// Do not create spill trees for deployments that have never used them.
	spill, err := localfiles.OpenDataDir(data, "spill", 0)
	if err == nil {
		if err := errors.Join(setPinnedDirOwner(spill, 0, 0o755), spill.Close()); err != nil {
			return err
		}
		for _, sub := range []string{"tasks", "sessions"} {
			if err := shareExistingRuns(data, dataDir, sub, gid, true, cache); err != nil {
				return err
			}
		}
	} else if !errors.Is(err, os.ErrNotExist) {
		return err
	}
	if cache != nil {
		log.Printf("[exec] run-directory permissions: reused=%d migrated=%d elapsed=%s", cache.reused, cache.migrated, time.Since(started).Round(time.Millisecond))
	}
	return nil
}

// Inspect one storage volume before touching any of its tasks. This also
// runs on a cache hit. Bind mounts do not necessarily change the metadata
// used by the permission migration cache.
func shareExistingRuns(data *os.Root, base, sub string, gid int, spill bool, cache *execPermissionCache) error {
	rel, mode := sub, os.FileMode(0o755)
	if spill {
		rel, mode = filepath.Join("spill", sub), 0
	}
	root, err := localfiles.OpenDataDir(data, rel, mode)
	if spill && errors.Is(err, os.ErrNotExist) {
		return nil
	}
	if err != nil {
		return err
	}
	defer root.Close()
	if err := localfiles.CheckTreeMounts(root, "."); err != nil {
		return err
	}
	if err := setPinnedDirOwner(root, 0, 0o755); err != nil {
		return err
	}
	f, err := root.Open(".")
	if err != nil {
		return err
	}
	defer f.Close()
	for {
		entries, readErr := f.ReadDir(128)
		if readErr != nil && !errors.Is(readErr, io.EOF) {
			return readErr
		}
		for _, e := range entries {
			if !e.IsDir() || strings.HasPrefix(e.Name(), ".") {
				continue
			}
			if sub == "tasks" {
				// Staging and other non-task entries must stay owner only.
				if id, ok := canonicalTaskID(e.Name()); !ok || id != e.Name() {
					continue
				}
			}
			dir := filepath.Join(base, rel, e.Name())
			switch {
			case spill:
				err = shareSpillTree(dir, gid, sub == "tasks", cache)
			case sub == "tasks":
				err = shareTaskDirWithCache(dir, gid, cache)
			default:
				err = cache.share(dir, gid, func() error { return shareRunDir(dir, gid) })
			}
			if err != nil {
				return err
			}
		}
		if errors.Is(readErr, io.EOF) {
			return nil
		}
	}
}

// shareTaskDir makes a task directory root:root 0755 and shares the run directories
// in it. Its other entries date from before this layout, when the task directory was
// the main agent's working directory (uploads/, files the agent wrote there): they
// stay where they are and are shared with the executor group again, as the whole
// tree was. The task directory itself stays root-only, so the executor can change
// what is inside such an entry and cannot rename, remove or add one. A symlink
// among them is not followed. Operator screenshots in task-level uploads
// remain private to the panel, including after a restore.
func shareTaskDir(taskDir string, gid int) error {
	// Restores always repair the entire extracted tree, regardless of startup state.
	if err := checkExecEntryMounts(taskDir); err != nil {
		return err
	}
	return shareTaskDirWithCache(taskDir, gid, nil)
}

func shareTaskDirWithCache(taskDir string, gid int, cache *execPermissionCache) error {
	if err := setDirOwner(taskDir, 0, 0o755); err != nil {
		return err
	}
	entries, err := os.ReadDir(taskDir)
	if err != nil {
		return err
	}
	for _, e := range entries {
		path := filepath.Join(taskDir, e.Name())
		if !agent.IsRunDirName(e.Name()) {
			err = cache.share(path, gid, func() error { return shareExecTree(path, gid, true) })
		} else if e.IsDir() {
			err = cache.share(path, gid, func() error { return shareRunDir(path, gid) })
		}
		if err != nil {
			return err
		}
	}
	return nil
}

// shareRunDir shares one run directory and what it holds with the executor group.
func shareRunDir(leaf string, gid int) error {
	if err := setDirOwner(leaf, gid, runDirMode); err != nil {
		return err
	}
	return shareWithExecGroup(leaf, gid)
}

// shareRestoredTaskDir puts the run-directory layout back on a task directory that
// was restored from an archive: the package keeps neither owners nor directory modes.
func shareRestoredTaskDir(p ExecPrivilege, taskDir string) error {
	if !p.Enabled {
		return nil
	}
	return shareTaskDir(taskDir, int(p.GID))
}

// shareWithExecGroup gives the executor group the tree under root: the group owns
// each entry and gets read/write (and traverse on directories), and directories set
// the setgid bit so anything created below them keeps the group. The executor can
// change entries in a run directory concurrently, so each entry is opened relative
// to its already-open parent without following a symlink. Ownership and mode changes
// use the descriptor: replacing a name after the open cannot redirect them to a
// root-only key outside the run directory.
func shareWithExecGroup(root string, gid int) error {
	return shareExecTree(root, gid, false)
}

func shareExecTree(root string, gid int, legacyEntry bool) error {
	if fi, err := os.Lstat(root); err == nil && specialExecType(fi.Mode().Type()) {
		// A stale unix socket, FIFO or device at the walk root is left unopened
		// and unchanged: opening a unix socket fails with ENXIO.
		return nil
	}
	f, err := os.OpenFile(root, os.O_RDONLY|unix.O_NONBLOCK|unix.O_NOFOLLOW|unix.O_NOCTTY, 0)
	if errors.Is(err, syscall.ELOOP) {
		// Older task directories can contain symlinks. Like WalkDir, leave the
		// destination alone; only the link itself receives the executor group.
		return os.Lchown(root, -1, gid)
	}
	if execEntryGone(err) {
		logSkippedExecEntry(root, err)
		return errExecPermissionTreeChanged
	}
	if err != nil {
		return err
	}
	defer f.Close()
	parent, err := os.Open(filepath.Dir(root))
	if err != nil {
		return err
	}
	if err := errors.Join(localfiles.CheckSameMount(parent, f), parent.Close()); err != nil {
		return err
	}
	return shareOpenedExecEntry(f, gid, legacyEntry)
}

// specialExecType reports whether an entry of type t (fs.FileMode.Type()) is left
// out of the walk: anything but a regular file, a directory or a symlink, that is a
// socket, a FIFO or a device. Symlinks get the group on the link itself, unopened.
func specialExecType(t fs.FileMode) bool {
	return t != 0 && t != fs.ModeDir && t != fs.ModeSymlink
}

// execEntryGone reports an open that failed because the entry was removed or
// replaced by a socket after the directory was read.
func execEntryGone(err error) bool {
	return errors.Is(err, syscall.ENOENT) || errors.Is(err, syscall.ENXIO) || errors.Is(err, syscall.EOPNOTSUPP)
}

// logSkippedExecEntry logs an entry the walk could not open because it turned
// into a socket. A removed entry is ordinary churn in a live run directory and
// is not logged.
func logSkippedExecEntry(path string, err error) {
	if !errors.Is(err, syscall.ENOENT) {
		log.Printf("[exec] permission walk: skipped %s: %v", path, err)
	}
}

// The caller pins the file relative to the opened task uploads directory.
// A digest in an untrusted name cannot authorize following a link, sharing a
// target or handing arbitrary content to the executor account.
func protectOperatorImage(file *os.File) error {
	st, err := file.Stat()
	if err != nil {
		return err
	}
	if !st.Mode().IsRegular() || !localfiles.SingleLink(file, st) {
		return errPathEscape
	}
	if err := file.Chmod(0o600); err != nil {
		return err
	}
	return file.Chown(os.Geteuid(), os.Getegid())
}

func shareOpenedExecEntry(f *os.File, gid int, legacyEntry bool) error {
	info, err := f.Stat()
	if err != nil {
		return err
	}
	if specialExecType(info.Mode().Type()) {
		// Replaced by a FIFO or another special file after it was listed: leave
		// it unchanged and do not record this walk as complete.
		return errExecPermissionTreeChanged
	}
	if info.Mode().IsRegular() {
		st, ok := info.Sys().(*syscall.Stat_t)
		if !ok || st.Nlink != 1 {
			if ok && st.Nlink > 1 && allowPreSharedHardLink(st, gid) {
				// Changing permissions would also modify every other alias.
				if legacyEntry && info.Mode().Perm()&0o007 != 0 {
					return errors.New("cannot restrict a publicly accessible legacy hard link")
				}
				return nil
			}
			return fmt.Errorf("refusing to share a file with another hard link")
		}
	} else if !info.IsDir() {
		return fmt.Errorf("refusing to share a special file (%s)", info.Mode().Type())
	}
	if err := f.Chown(-1, gid); err != nil {
		return err
	}
	mode := info.Mode().Perm() | 0o060
	if info.IsDir() {
		mode = (info.Mode().Perm() | 0o070) | os.ModeSetgid
	}
	// A legacy entry sits directly under the traversable 0755 task parent.
	// Restrict this entry once, preserving normal modes below it and in runs.
	if legacyEntry {
		mode &^= 0o007
	}
	if err := f.Chmod(mode); err != nil {
		return err
	}
	if !info.IsDir() {
		return nil
	}
	operatorUploads := legacyEntry && filepath.Base(f.Name()) == "uploads"
	changed := false
	for {
		// A single task directory can contain many files. Avoid retaining
		// an unbounded DirEntry slice at every level of recursion.
		names, readErr := f.Readdirnames(128)
		if readErr != nil && !errors.Is(readErr, io.EOF) {
			return readErr
		}
		for _, name := range names {
			// A socket, FIFO or device is never opened: opening a stale unix
			// socket fails with ENXIO and would abort startup.
			var typeInfo unix.Stat_t
			if err := unix.Fstatat(int(f.Fd()), name, &typeInfo, unix.AT_SYMLINK_NOFOLLOW); err == nil {
				if specialExecType(fileModeFromStatMode(uint32(typeInfo.Mode))) {
					continue
				}
			} else if errors.Is(err, syscall.ENOENT) {
				changed = true
				continue
			}
			fd, err := unix.Openat(int(f.Fd()), name, unix.O_RDONLY|unix.O_NONBLOCK|unix.O_NOFOLLOW|unix.O_NOCTTY|unix.O_CLOEXEC, 0)
			if errors.Is(err, syscall.ELOOP) {
				if err := unix.Fchownat(int(f.Fd()), name, -1, gid, unix.AT_SYMLINK_NOFOLLOW); errors.Is(err, syscall.ENOENT) {
					changed = true
				} else if err != nil {
					return fmt.Errorf("%s: %w", name, err)
				}
				continue
			}
			if execEntryGone(err) {
				logSkippedExecEntry(filepath.Join(f.Name(), name), err)
				changed = true // Finish the other entries, but do not cache this walk.
				continue
			}
			if err != nil {
				return fmt.Errorf("%s: %w", name, err)
			}
			child := os.NewFile(uintptr(fd), name)
			if err := localfiles.CheckSameMount(f, child); err != nil {
				child.Close()
				return fmt.Errorf("entry crosses a mount: %w", err)
			}
			var childErr error
			if operatorUploads && stagedImageDigest.MatchString(name) {
				childErr = protectOperatorImage(child)
			} else {
				childErr = shareOpenedExecEntry(child, gid, false)
			}
			closeErr := child.Close()
			if errors.Is(childErr, errExecPermissionTreeChanged) {
				changed = true // Finish the other entries, but do not cache this walk.
			} else if childErr != nil {
				return fmt.Errorf("%s: %w", name, childErr)
			}
			if closeErr != nil {
				return fmt.Errorf("%s: %w", name, closeErr)
			}
		}
		if errors.Is(readErr, io.EOF) {
			break
		}
	}
	// Agents can still be writing inside a workspace during panel startup. Check
	// every visited directory, not just the run root, before caching completion.
	after, err := f.Stat()
	if err != nil {
		return err
	}
	if changed || !info.ModTime().Equal(after.ModTime()) {
		return errExecPermissionTreeChanged
	}
	return nil
}

// fileModeFromStatMode converts the raw st_mode of a Stat_t into the Go
// fs.FileMode type bits used by specialExecType.
func fileModeFromStatMode(mode uint32) fs.FileMode {
	switch mode & unix.S_IFMT {
	case unix.S_IFDIR:
		return fs.ModeDir
	case unix.S_IFLNK:
		return fs.ModeSymlink
	case unix.S_IFREG:
		return 0
	case unix.S_IFSOCK:
		return fs.ModeSocket
	case unix.S_IFIFO:
		return fs.ModeNamedPipe
	case unix.S_IFBLK:
		return fs.ModeDevice
	case unix.S_IFCHR:
		return fs.ModeDevice | fs.ModeCharDevice
	default:
		return fs.ModeIrregular
	}
}

// InstallBashShim makes the Bash tool, the interactive shell and background tasks
// run as the executor. Norma starts them with exec.Command("bash"), which takes no
// credential, so a symlink named bash to this binary is placed first on PATH. The
// shim (RunExecShimIfRequested) drops to the executor identity and execs the real
// bash, which keeps the PID and the process group that Norma tracks.
func InstallBashShim(p ExecPrivilege) error {
	if !p.Enabled {
		return nil
	}
	if err := validateExecutorIDs(int(p.UID), int(p.GID)); err != nil {
		return err
	}
	realBash, err := exec.LookPath("bash")
	if err != nil {
		return fmt.Errorf("bash is needed for the agent shell: %w", err)
	}
	self, err := os.Executable()
	if err != nil {
		return fmt.Errorf("locate the server binary: %w", err)
	}
	if self, err = filepath.EvalSymlinks(self); err != nil {
		return fmt.Errorf("resolve the server binary: %w", err)
	}
	dir, err := os.MkdirTemp("", "safeguard-exec-")
	if err != nil {
		return fmt.Errorf("create the shim directory: %w", err)
	}
	// Root-owned and traversable: the executor can run the shim, cannot change it.
	if err := os.Chmod(dir, 0o755); err != nil {
		return err
	}
	if err := os.Symlink(self, filepath.Join(dir, "bash")); err != nil {
		return fmt.Errorf("create the bash shim: %w", err)
	}
	if err := os.Setenv(envExecBash, realBash); err != nil {
		return err
	}
	if err := os.Setenv(envExecUID, execIDString(p.UID)); err != nil {
		return err
	}
	if err := os.Setenv(envExecGID, execIDString(p.GID)); err != nil {
		return err
	}
	return os.Setenv("PATH", dir+string(os.PathListSeparator)+os.Getenv("PATH"))
}

// RunExecShimIfRequested makes the process a privilege-drop shim when it was started
// as one: as bash through the PATH shim, or as safeguard __safeguard-exec-drop for an MCP
// stdio command; or the isolation self-test probe (isolation_unix.go). It exits or
// execs the destination; it returns only for an ordinary start.
func RunExecShimIfRequested(argv []string) {
	if len(argv) == 0 {
		return
	}
	if filepath.Base(argv[0]) == "bash" && os.Getenv(envExecBash) != "" {
		runBashShim(argv)
	}
	if len(argv) >= 2 && argv[1] == execDropArg {
		runDropShim(argv[2:])
	}
	if len(argv) >= 2 && argv[1] == isolationProbeArg {
		runIsolationProbeMain()
	}
}

func runBashShim(argv []string) {
	// PR_SET_NO_NEW_PRIVS is per thread, so the thread that sets it must be the one
	// that execs. The lock is never released: the process is replaced by exec.
	runtime.LockOSThread()
	uid, gid, err := execIDsFromEnv()
	if err != nil {
		shimFail(err)
	}
	if err := enterExecutor(uid, gid); err != nil {
		shimFail(err)
	}
	shimExec(os.Getenv(envExecBash), argv)
}

// enterExecutor drops to uid and gid. When this call performs the switch (not in a
// nested shell already running as the executor, whose environment the agent may
// have set), the environment is first rebuilt from the allowlist (execenv_unix.go)
// and HOME and XDG_CACHE_HOME move to the executor's home.
// PR_SET_NO_NEW_PRIVS is set first, before the identity changes, on the calling
// thread. The shims call this with their thread locked (runBashShim, runDropShim),
// so the same thread goes on to exec the destination and the flag is inherited by it and
// everything it forks.
func enterExecutor(uid, gid int) error {
	if err := validateExecutorIDs(uid, gid); err != nil {
		return err
	}
	if err := setNoNewPrivsFn(); err != nil {
		return fmt.Errorf("no_new_privs must be set before the executor identity is applied: %w", err)
	}
	if os.Getuid() != uid || os.Geteuid() != uid || os.Getgid() != gid || os.Getegid() != gid {
		if err := sealExecutorEnv(); err != nil {
			return err
		}
		for _, kv := range execHomeEnv() {
			k, v, _ := strings.Cut(kv, "=")
			if err := os.Setenv(k, v); err != nil {
				return err
			}
		}
	}
	return dropTo(uid, gid)
}

// runDropShim handles: <uid> <gid> -- <command> <args...>.
func runDropShim(args []string) {
	runtime.LockOSThread() // same reason as runBashShim: the flag is per thread
	if len(args) < 3 || args[2] != "--" {
		shimFail(errors.New("drop shim needs <uid> <gid> -- <command> [args]"))
	}
	uid, errU := strconv.Atoi(args[0])
	gid, errG := strconv.Atoi(args[1])
	if errU != nil || errG != nil || validateExecutorIDs(uid, gid) != nil || len(args) < 4 {
		shimFail(errors.New("drop shim: malformed identity or command"))
	}
	command := args[3]
	target := command
	if !strings.Contains(command, "/") {
		resolved, err := exec.LookPath(command)
		if err != nil {
			shimFail(fmt.Errorf("command %q: %w", command, err))
		}
		target = resolved
	}
	if err := enterExecutor(uid, gid); err != nil {
		shimFail(err)
	}
	shimExec(target, args[3:])
}

func execIDsFromEnv() (int, int, error) {
	uid, errU := strconv.Atoi(os.Getenv(envExecUID))
	gid, errG := strconv.Atoi(os.Getenv(envExecGID))
	if errU != nil || errG != nil {
		return 0, 0, errors.New("executor identity missing from the environment")
	}
	return uid, gid, validateExecutorIDs(uid, gid)
}

// dropTo switches the calling process to uid and gid, for good: the supplementary
// groups, gid and uid all change, and the result is checked. A process already
// running as the executor (a nested bash) passes straight through.
func dropTo(uid, gid int) error {
	if err := validateExecutorIDs(uid, gid); err != nil {
		return err
	}
	if os.Getuid() == uid && os.Geteuid() == uid && os.Getgid() == gid && os.Getegid() == gid {
		return checkExecutorGroups(gid)
	}
	if os.Geteuid() != 0 {
		return fmt.Errorf("cannot switch to uid %d: the process is not root", uid)
	}
	if err := syscall.Setgroups([]int{gid}); err != nil {
		return fmt.Errorf("setgroups: %w", err)
	}
	if err := syscall.Setgid(gid); err != nil {
		return fmt.Errorf("setgid %d: %w", gid, err)
	}
	if err := syscall.Setuid(uid); err != nil {
		return fmt.Errorf("setuid %d: %w", uid, err)
	}
	if os.Getuid() != uid || os.Geteuid() != uid || os.Getgid() != gid || os.Getegid() != gid {
		return fmt.Errorf("privilege drop to %d:%d did not take effect", uid, gid)
	}
	return checkExecutorGroups(gid)
}

func checkExecutorGroups(gid int) error {
	groups, err := os.Getgroups()
	if err != nil || len(groups) != 1 || groups[0] != gid {
		return fmt.Errorf("executor requires only supplementary group %d, got %v (error %v)", gid, groups, err)
	}
	return nil
}

// shimExec replaces the process with target. It returns only on failure, and then
// the shim stops: a command must never run with the server's identity by mistake.
func shimExec(target string, argv []string) {
	err := syscall.Exec(target, argv, os.Environ())
	shimFail(fmt.Errorf("exec %s: %w", target, err))
}

func shimFail(err error) {
	fmt.Fprintf(os.Stderr, "safeguard: agent process not started: %v\n", err)
	os.Exit(126)
}
