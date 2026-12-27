//go:build !windows

package tools

import (
	"bytes"
	"fmt"
	"os"
	"os/exec"
	"sync"
	"syscall"
	"time"

	"github.com/creack/pty"
)

// DefaultBashBackendOptions tunes local persistent shells.
type DefaultBashBackendOptions struct {
	Shell          string // default "bash"
	Env            []string
	Rows, Cols     uint16 // default 30x120
	MaxBufferBytes int    // ring buffer byte cap, default 512 KiB
}

type localBackend struct {
	opts DefaultBashBackendOptions
}

// NewLocalBashBackend returns a persistent bash backend backed by a PTY on
// Unix systems and an anonymous pipe pair on Windows.
func NewLocalBashBackend(opts DefaultBashBackendOptions) BashBackend {
	if opts.Shell == "" {
		opts.Shell = "bash"
	}
	if opts.Rows == 0 {
		opts.Rows = 30
	}
	if opts.Cols == 0 {
		opts.Cols = 120
	}
	if opts.MaxBufferBytes <= 0 {
		opts.MaxBufferBytes = 512 * 1024
	}
	return &localBackend{opts: opts}
}

// NewDefaultBashBackend returns the platform default local bash backend.
func NewDefaultBashBackend() BashBackend {
	return NewLocalBashBackend(DefaultBashBackendOptions{})
}

type ptySession struct {
	cmd        *exec.Cmd
	pty        *os.File
	mu         sync.RWMutex
	buf        bytes.Buffer
	maxBytes   int
	trunc      bool
	closed     chan struct{}
	closeOnce  sync.Once
	exitCode   int
	signalName string
	exited     bool
}

func (b *localBackend) Spawn(cwd string) (BashSession, error) {
	// Interactive bash with no user rc file so persistent jobs/prompts work cleanly.
	cmd := exec.Command(b.opts.Shell, "--noprofile", "--norc", "-i")
	if cwd != "" {
		cmd.Dir = cwd
	}
	env := append([]string{}, os.Environ()...)
	if len(b.opts.Env) > 0 {
		env = append(env, b.opts.Env...)
	}
	env = append(env, "TERM=dumb", "PAGER=cat", "GIT_PAGER=cat", "HISTFILE=/dev/null", "BASH_SILENCE_DEPRECATION_WARNING=1", "PS1="+shellPrompt)
	cmd.Env = env
	cmd.SysProcAttr = localSysProcAttr()

	f, err := pty.StartWithSize(cmd, &pty.Winsize{Rows: b.opts.Rows, Cols: b.opts.Cols})
	if err != nil {
		return nil, fmt.Errorf("start persistent bash pty: %w", err)
	}
	s := &ptySession{
		cmd: cmd, pty: f, maxBytes: b.opts.MaxBufferBytes,
		closed: make(chan struct{}),
	}
	go s.readLoop()
	return s, nil
}

func (s *ptySession) readLoop() {
	buf := make([]byte, 8192)
	strip := &ansiStripper{}
	for {
		n, err := s.pty.Read(buf)
		if n > 0 {
			clean := strip.feed(buf[:n], false)
			if len(clean) > 0 {
				s.mu.Lock()
				s.appendLocked(clean)
				s.mu.Unlock()
			}
		}
		if err != nil {
			if tail := strip.feed(nil, true); len(tail) > 0 {
				s.mu.Lock()
				s.appendLocked(tail)
				s.mu.Unlock()
			}
			break
		}
	}
	var (
		exitCode   = -1
		signalName string
	)
	_ = s.cmd.Wait()
	if s.cmd.ProcessState != nil {
		exitCode = s.cmd.ProcessState.ExitCode()
		if ws, ok := s.cmd.ProcessState.Sys().(syscall.WaitStatus); ok {
			if ws.Signaled() {
				signalName = ws.Signal().String()
			}
		}
	}
	s.mu.Lock()
	s.exited = true
	s.exitCode = exitCode
	s.signalName = signalName
	s.mu.Unlock()
	s.closeOnce.Do(func() { close(s.closed) })
}

func (s *ptySession) appendLocked(p []byte) {
	if s.buf.Len()+len(p) > s.maxBytes {
		s.trunc = true
		newLen := s.maxBytes
		if s.buf.Len() < newLen {
			newLen = s.buf.Len()
		}
		excess := len(p) + newLen - s.maxBytes
		if excess > 0 {
			_ = s.buf.Next(excess)
		}
		if s.buf.Len() > s.maxBytes {
			b2 := make([]byte, s.maxBytes)
			copy(b2, s.buf.Bytes()[s.buf.Len()-s.maxBytes:])
			s.buf.Reset()
			s.buf.Write(b2)
		}
	}
	s.buf.Write(p)
}

func (s *ptySession) Send(text string, submit bool) error {
	s.mu.RLock()
	exited := s.exited
	s.mu.RUnlock()
	if exited {
		return fmt.Errorf("bash shell has exited")
	}
	payload := text
	if submit {
		payload += "\n"
	}
	_, err := s.pty.WriteString(payload)
	return err
}

func (s *ptySession) Read() (string, bool) {
	s.mu.RLock()
	defer s.mu.RUnlock()
	return string(append([]byte(nil), s.buf.Bytes()...)), s.trunc
}

func (s *ptySession) Closed() <-chan struct{} { return s.closed }

func (s *ptySession) ExitInfo() (int, string, bool) {
	s.mu.RLock()
	defer s.mu.RUnlock()
	return s.exitCode, s.signalName, s.exited
}

func (s *ptySession) Close() error {
	// Kill the whole process group so background children cannot survive the shell.
	if s.cmd.Process != nil {
		_ = s.cmd.Process.Kill()
		if pid := s.cmd.Process.Pid; pid > 0 {
			_ = killProcessGroup(pid)
		}
	}
	_ = s.pty.Close()
	select {
	case <-s.closed:
	case <-time.After(3 * time.Second):
	}
	return nil
}
