package sandbox

import (
	"context"
	"errors"
	"fmt"
	"net/http"
	"net/url"
	"os"
	"path/filepath"
	"strings"
)

func safeBindRoot(p string) bool {
	return filepath.IsAbs(p) && filepath.Clean(p) == p && p != "/" && !strings.ContainsAny(p, ":\r\n\x00")
}

func separatedRoots(a, b string) bool {
	return safeBindRoot(a) && safeBindRoot(b) && a != b && !strings.HasPrefix(a, b+"/") && !strings.HasPrefix(b, a+"/")
}

// A container-local path is not a Docker-host path. In particular, never
// substitute a relative Compose path if the runner's mounts cannot be read.
func (b *DockerBackend) taskMounts(ctx context.Context, id string) (string, string, error) {
	if err := ValidateTaskID(id); err != nil {
		return "", "", err
	}
	ws, au := b.cfg.HostWorkspaceRoot, b.cfg.HostAuditRoot
	if b.cfg.RequireMountInspection || !filepath.IsAbs(ws) || !filepath.IsAbs(au) {
		hostname, err := os.Hostname()
		if err != nil || hostname == "" {
			return "", "", errors.New("cannot identify runner mounts")
		}
		resp, err := b.dockerDo(ctx, http.MethodGet, "/containers/"+url.PathEscape(hostname)+"/json", nil)
		if err != nil {
			return "", "", err
		}
		defer resp.Body.Close()
		if resp.StatusCode != 200 {
			return "", "", fmt.Errorf("inspect runner mounts: HTTP %d", resp.StatusCode)
		}
		var info struct {
			Mounts []struct {
				Source, Destination, Type string
				RW                        bool
			}
		}
		if err := decodeDockerReceipt(resp.Body, &info); err != nil {
			return "", "", err
		}
		ws, au = "", ""
		for _, m := range info.Mounts {
			var source *string
			switch filepath.Clean(m.Destination) {
			case filepath.Clean(b.cfg.WorkspaceRoot):
				source = &ws
			case filepath.Clean(b.cfg.AuditRoot):
				source = &au
			default:
				continue
			}
			if *source != "" || !m.RW || (m.Type != "volume" && m.Type != "bind") || !safeBindRoot(m.Source) {
				return "", "", errors.New("ambiguous or invalid runner mount")
			}
			*source = m.Source
		}
	}
	if !separatedRoots(ws, au) {
		return "", "", errors.New("runner workspace and audit mounts must be distinct absolute roots")
	}
	return filepath.Join(ws, id), filepath.Join(au, id), nil
}

func trustedDirectory(base string) (os.FileInfo, error) {
	info, err := os.Lstat(base)
	if err != nil {
		return nil, err
	}
	if !info.IsDir() || info.Mode().Perm()&0022 != 0 || !trustedOwner(info) {
		return nil, errors.New("runner root is linked, writable by others or has an untrusted owner")
	}
	return info, nil
}

// The task parent is panel-owned. The panel grants group write access to
// individual run directories. Only the separate audit leaf belongs to the
// proxy UID. Never follow a symlink or silently start with a different root.
func prepareTaskDirectories(ws, au, id string) error {
	if err := ValidateTaskID(id); err != nil {
		return err
	}
	if !separatedRoots(ws, au) {
		return errors.New("invalid or overlapping runner directories")
	}
	// Do not change ownership on a task leaf until both roots have been
	// validated. Different configured paths may lead to the same volume.
	var paths [2]string
	var roots [2]os.FileInfo
	for i, base := range []string{ws, au} {
		if err := os.MkdirAll(base, 0755); err != nil {
			return err
		}
		var err error
		if roots[i], err = trustedDirectory(base); err != nil {
			return err
		}
		if paths[i], err = filepath.EvalSymlinks(base); err != nil {
			return err
		}
	}
	if os.SameFile(roots[0], roots[1]) || !separatedRoots(paths[0], paths[1]) {
		return errors.New("runner directories resolve to overlapping roots")
	}
	if err := prepareTaskDirectory(paths[0], id, false, roots[0]); err != nil {
		return err
	}
	return prepareTaskDirectory(paths[1], id, true, roots[1])
}

func prepareTaskDirectory(base, id string, audit bool, want os.FileInfo) error {
	root, err := os.OpenRoot(base)
	if err != nil {
		return err
	}
	defer root.Close()
	if actual, err := root.Stat("."); err != nil || !os.SameFile(want, actual) {
		return errors.New("runner directory changed during verification")
	}
	if err := checkTaskMounts(root, id); err != nil {
		return err
	}
	if err := root.Mkdir(id, 0755); err != nil && !errors.Is(err, os.ErrExist) {
		return err
	}
	st, err := root.Lstat(id)
	if err != nil {
		return err
	}
	if !st.IsDir() {
		return errors.New("unsafe sandbox task directory")
	}
	dir, err := root.Open(id)
	if err != nil {
		return err
	}
	defer dir.Close()
	if check, err := dir.Stat(); err != nil || !os.SameFile(st, check) {
		return errors.New("sandbox task directory changed during verification")
	}
	if os.Geteuid() == 0 {
		// The Helm runner has CAP_CHOWN without CAP_FOWNER. Apply mode
		// while owning the directory, then hand only the audit leaf to the proxy.
		if audit && proxyOwner(st) && st.Mode().Perm() == 0755 && st.Mode()&(os.ModeSetgid|os.ModeSticky|os.ModeSetuid) == 0 {
			return nil
		}
		if err := dir.Chown(0, 0); err != nil {
			return err
		}
		if err := dir.Chmod(0755); err != nil {
			return err
		}
		if audit {
			return dir.Chown(WorkerUID, WorkerGID)
		}
	} else if !audit && (st.Mode().Perm()&0022 != 0 || !trustedOwner(st) || os.Geteuid() == WorkerUID) {
		return errors.New("refusing a worker-writable task parent")
	}
	return nil
}
