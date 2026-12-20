//go:build unix

package server

import (
	"os"
	"path/filepath"
	"syscall"
	"testing"
	"time"
)

func TestAttachmentFileOperatorRefusesFIFO(t *testing.T) {
	root, task := askOperatorRunDirs(t)
	name := filepath.Join(task, "i3", "pipe.png")
	if err := syscall.Mkfifo(name, 0o600); err != nil {
		t.Fatal(err)
	}
	defer os.Remove(name)
	done := make(chan error, 1)
	go func() {
		_, err := stageAskOperatorImage(root, 7, 3, "pipe.png")
		done <- err
	}()
	select {
	case err := <-done:
		if err == nil {
			t.Fatal("staged FIFO")
		}
	case <-time.After(2 * time.Second):
		t.Fatal("opening FIFO blocked the staging request")
	}
}
