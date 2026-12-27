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
	stdoutPipe, err := cmd.StdoutPipe()
	if err != nil {
		stdinPipe.Close()
		return nil, err
	}
	stderrPipe, err := cmd.StderrPipe()
	if err != nil {
		stdinPipe.Close()
		stdoutPipe.Close()
		return nil, err
	}
	if err := cmd.Start(); err != nil {
		stdinPipe.Close()
		stdoutPipe.Close()
		return nil, fmt.Errorf("start persistent bash: %w", err)
	}
	s := &winBashSession{
		cmd: cmd, in: stdinPipe, maxBytes: b.opts.MaxBufferBytes, closed: make(chan struct{}),
	}
	go s.copyLoop(stdoutPipe)
	go s.copyLoop(stderrPipe)
	go s.waitLoop()
	return s, nil
}

func (s *winBashSession) copyLoop(r interface{ Read([]byte) (int, error) }) {
	buf := make([]byte, 8192)
	for {
		n, err := r.Read(buf)
		if n > 0 {
			s.outMu.Lock()
			if s.buf.Len()+n > s.maxBytes {
				b := append([]byte(nil), s.buf.Bytes()...)
				keep := s.maxBytes - n
				if keep < 0 {
					keep = 0
				}
				if len(b) > keep {
					b = b[len(b)-keep:]
				}
				s.buf.Reset()
				s.buf.Write(b)
			}
			s.buf.Write(buf[:n])
			s.outMu.Unlock()
		}
		if err != nil {
			return
		}
	}
}

func (s *winBashSession) waitLoop() {
	err := s.cmd.Wait()
	code := -1
	if s.cmd.ProcessState != nil {
		code = s.cmd.ProcessState.ExitCode()
	}
	_ = err
	s.outMu.Lock()
	s.exited = true
	s.exitCode = code
	s.outMu.Unlock()
	close(s.closed)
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

func (s *winBashSession) Close() error {
	s.mu.Lock()
	_ = s.in.Close()
	s.mu.Unlock()
	if s.cmd.Process != nil {
		_ = s.cmd.Process.Kill()
	}
	select {
	case <-s.closed:
	case <-time.After(3 * time.Second):
	}
	return nil
}
