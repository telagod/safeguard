//go:build windows

package tools

import (
	"bytes"
	"fmt"
	"os"
	"os/exec"
	"sync"
	"time"
)

// DefaultBashBackendOptions tunes local persistent shells on Windows.
type DefaultBashBackendOptions struct {
	Shell          string
	Env            []string
	Rows, Cols     uint16
	MaxBufferBytes int
}

func NewLocalBashBackend(opts DefaultBashBackendOptions) BashBackend {
	if opts.Shell == "" {
		opts.Shell = "bash"
	}
	if opts.MaxBufferBytes <= 0 {
		opts.MaxBufferBytes = 512 * 1024
	}
	return &winBashBackend{opts: opts}
}

func NewDefaultBashBackend() BashBackend {
	return NewLocalBashBackend(DefaultBashBackendOptions{})
}

type winBashBackend struct{ opts DefaultBashBackendOptions }

type winBashSession struct {
	cmd *exec.Cmd
	mu  sync.Mutex
	in  interface {
		Write([]byte) (int, error)
		Close() error
	}
	outMu    sync.RWMutex
	buf      bytes.Buffer
	maxBytes int
	closed   chan struct{}
	exitCode int
	exited   bool

	// closeOnce guards closing s.closed; closeMu serializes Close callers
	// and guards closeDone so only the first caller performs the kill/wait.
	closeOnce sync.Once
	closeMu   sync.Mutex
	closeDone chan struct{}
}

func (b *winBashBackend) Spawn(cwd string) (BashSession, error) {
	cmd := exec.Command(b.opts.Shell, "--noprofile", "--norc")
	if cwd != "" {
		cmd.Dir = cwd
	}
	cmd.Env = append(os.Environ(), b.opts.Env...)
	stdinPipe, err := cmd.StdinPipe()
	if err != nil {
		return nil, err
	}
	// Capture stdout/stderr through a synchronized writer rather than
	// StdoutPipe/StderrPipe: exec.Cmd then owns the copy goroutines and
	// guarantees they finish before Wait returns, so no pipe reads race
	// cmd.Wait and the final output is never truncated.
	s := &winBashSession{
		cmd: cmd, in: stdinPipe, maxBytes: b.opts.MaxBufferBytes,
		closed: make(chan struct{}), closeDone: make(chan struct{}),
	}
	out := &winSyncWriter{session: s}
	cmd.Stdout = out
	cmd.Stderr = out
	if err := cmd.Start(); err != nil {
		stdinPipe.Close()
		return nil, fmt.Errorf("start persistent bash: %w", err)
	}
	go s.waitLoop()
	return s, nil
}

// winSyncWriter appends child output into the session's ring buffer. exec.Cmd
// serializes writes when Stdout and Stderr are the same comparable writer.
type winSyncWriter struct{ session *winBashSession }

func (w *winSyncWriter) Write(p []byte) (int, error) {
	s := w.session
	s.outMu.Lock()
	defer s.outMu.Unlock()
	if s.buf.Len()+len(p) > s.maxBytes {
		b := append([]byte(nil), s.buf.Bytes()...)
		keep := s.maxBytes - len(p)
		if keep < 0 {
			keep = 0
		}
		if len(b) > keep {
			b = b[len(b)-keep:]
		}
		s.buf.Reset()
		s.buf.Write(b)
	}
	s.buf.Write(p)
	return len(p), nil
}

func (s *winBashSession) waitLoop() {
	// cmd.Wait waits for the stdout/stderr copy goroutines to drain before
	// returning, so all output is in the buffer by the time we mark exit.
	_ = s.cmd.Wait()
	code := -1
	if s.cmd.ProcessState != nil {
		code = s.cmd.ProcessState.ExitCode()
	}
	s.outMu.Lock()
	s.exited = true
	s.exitCode = code
	s.outMu.Unlock()
	s.closeOnce.Do(func() { close(s.closed) })
}

func (s *winBashSession) Send(text string, submit bool) error {
	s.mu.Lock()
	defer s.mu.Unlock()
	s.outMu.RLock()
	exited := s.exited
	s.outMu.RUnlock()
	if exited {
		return fmt.Errorf("bash shell has exited")
	}
	if submit {
		text += "\n"
	}
	_, err := s.in.Write([]byte(text))
	return err
}

func (s *winBashSession) Read() (string, bool) {
	s.outMu.RLock()
	defer s.outMu.RUnlock()
	return s.buf.String(), false
}

func (s *winBashSession) Closed() <-chan struct{} { return s.closed }

func (s *winBashSession) ExitInfo() (int, string, bool) {
	s.outMu.RLock()
	defer s.outMu.RUnlock()
	return s.exitCode, "", s.exited
}

// Close is serialized and idempotent: closeMu is held for the entire close
// so concurrent callers block until the first caller has killed the process
// and waited for exit, then see the completed close and return.
func (s *winBashSession) Close() error {
	s.closeMu.Lock()
	defer s.closeMu.Unlock()
	select {
	case <-s.closeDone:
		return nil
	default:
	}

	s.mu.Lock()
	_ = s.in.Close()
	s.mu.Unlock()
	s.outMu.RLock()
	exited := s.exited
	s.outMu.RUnlock()
	if !exited && s.cmd.Process != nil {
		_ = s.cmd.Process.Kill()
	}
	select {
	case <-s.closed:
	case <-time.After(3 * time.Second):
	}
	close(s.closeDone)
	return nil
}
