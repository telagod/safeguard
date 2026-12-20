//go:build unix

package server

import (
	"net/http"
	"net/http/httptest"
	"net/url"
	"os"
	"path/filepath"
	"syscall"
	"testing"
	"time"
)

func TestWorkspaceWriteRefusesAliasesAndSpecialFiles(t *testing.T) {
	dir := t.TempDir()
	outside := filepath.Join(t.TempDir(), "outside")
	if err := os.WriteFile(outside, []byte("original"), 0o600); err != nil {
		t.Fatal(err)
	}
	if err := os.Link(outside, filepath.Join(dir, "alias")); err != nil {
		t.Fatal(err)
	}
	if err := syscall.Mkfifo(filepath.Join(dir, "pipe"), 0o600); err != nil {
		t.Fatal(err)
	}
	s := newTestWorkspaceServer(dir)
	for _, name := range []string{"pipe", "alias"} {
		rr := callWorkspaceHandler(t, func() *httptest.ResponseRecorder {
			return doJSONReq(t, http.MethodPost, "/api/workspace/write", map[string]string{"path": name, "content": "changed"}, s.wsWrite)
		})
		if rr.Code != http.StatusBadRequest {
			t.Fatalf("write %s: got HTTP %d", name, rr.Code)
		}
	}
	if got, err := os.ReadFile(outside); err != nil || string(got) != "original" {
		t.Fatalf("changed outside contents: %q, %v", got, err)
	}
}

func TestWorkspaceReplacementKeepsPermissions(t *testing.T) {
	dir := t.TempDir()
	file := filepath.Join(dir, "private")
	if err := os.WriteFile(file, []byte("old"), 0o600); err != nil {
		t.Fatal(err)
	}
	old, err := os.Open(file)
	if err != nil {
		t.Fatal(err)
	}
	defer old.Close()
	if err := wsWriteInRoot(dir, "private", []byte("replacement")); err != nil {
		t.Fatal(err)
	}
	fi, err := os.Stat(file)
	if err != nil || fi.Mode().Perm() != 0o600 {
		t.Fatalf("permissions changed: %v %v", fi, err)
	}
	var buf [3]byte
	if _, err := old.Read(buf[:]); err != nil || string(buf[:]) != "old" {
		t.Fatalf("old inode was overwritten in place: %q, %v", buf, err)
	}
	if got, err := os.ReadFile(file); err != nil || string(got) != "replacement" {
		t.Fatalf("new content: %q %v", got, err)
	}
}

// callWorkspaceHandler runs h in a goroutine so a handler that blocks opening a
// FIFO fails the test instead of hanging it.
func callWorkspaceHandler(t *testing.T, h func() *httptest.ResponseRecorder) *httptest.ResponseRecorder {
	t.Helper()
	done := make(chan *httptest.ResponseRecorder, 1)
	go func() { done <- h() }()
	select {
	case rr := <-done:
		return rr
	case <-time.After(5 * time.Second):
		t.Fatal("workspace handler blocked on a FIFO")
		return nil
	}
}

// TestWorkspaceReadDownloadRejectFIFO plants a FIFO in the workspace: opening
// it for reading blocks until a writer appears, so read and download must
// reject the non-regular entry before opening it.
func TestWorkspaceReadDownloadRejectFIFO(t *testing.T) {
	workDir := t.TempDir()
	if err := syscall.Mkfifo(filepath.Join(workDir, "pipe"), 0o600); err != nil {
		t.Fatalf("mkfifo: %v", err)
	}
	s := newTestWorkspaceServer(workDir)

	t.Run("read_fifo_errors_fast", func(t *testing.T) {
		rr := callWorkspaceHandler(t, func() *httptest.ResponseRecorder {
			return wsDo(t, http.MethodGet, "/api/workspace/read?path="+url.QueryEscape("pipe"), s.wsRead)
		})
		if rr.Code == http.StatusOK {
			t.Fatalf("wsRead served a FIFO: %d (%s)", rr.Code, rr.Body.String())
		}
	})

	t.Run("download_fifo_errors_fast", func(t *testing.T) {
		rr := callWorkspaceHandler(t, func() *httptest.ResponseRecorder {
			return wsDo(t, http.MethodGet, "/api/workspace/download?path="+url.QueryEscape("pipe"), s.wsDownload)
		})
		if rr.Code == http.StatusOK {
			t.Fatalf("wsDownload served a FIFO: %d (%s)", rr.Code, rr.Body.String())
		}
	})
}
