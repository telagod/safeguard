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

	// spawnSeq is the value of ptyShellSeq at Spawn time; it uniquely
	// identifies this shell's exported session marker so host-side process
	// scanning can target only this shell's descendants.
	spawnSeq uint64
	// Close state. A process group must never be signalled once its leader
	// has been reaped (the pid/pgid could be reused by another process).
	closeMu   sync.Mutex
	closing   bool
	closeDone chan struct{}
	reaped    bool
	// reapOnce ensures a single goroutine reaps the leader and publishes
	// exit info; waitDone signals completion to other waiters.
	reapOnce sync.Once
	waitDone chan struct{}
}

func (b *localBackend) Spawn(cwd string) (BashSession, error) {
	// Interactive bash with no user rc file so persistent jobs/prompts work cleanly.
	cmd := exec.Command(b.opts.Shell, "--noprofile", "--norc", "-i")
	if cwd != "" {
		cmd.Dir = cwd
	}
	seq := nextPTYShellSeq()
	env := append([]string{}, os.Environ()...)
	if len(b.opts.Env) > 0 {
		env = append(env, b.opts.Env...)
	}
	env = append(env, "TERM=dumb", "PAGER=cat", "GIT_PAGER=cat", "HISTFILE=/dev/null",
		"BASH_SILENCE_DEPRECATION_WARNING=1", "PS1="+shellPrompt,
		fmt.Sprintf("%s=%d", ptyShellEnvVar, seq))
	cmd.Env = env
	cmd.SysProcAttr = localSysProcAttr()

	f, err := pty.StartWithSize(cmd, &pty.Winsize{Rows: b.opts.Rows, Cols: b.opts.Cols})
	if err != nil {
		return nil, fmt.Errorf("start persistent bash pty: %w", err)
	}
	s := &ptySession{
		cmd: cmd, pty: f, maxBytes: b.opts.MaxBufferBytes,
		closed: make(chan struct{}), spawnSeq: seq, waitDone: make(chan struct{}),
	}
	go s.readLoop()
	go s.exitWatcher()
	return s, nil
}

// exitWatcher polls (Linux) for the shell leader having terminated without
// reaping it. This detects shell exit promptly even when background children
// hold the PTY slave open and keep readLoop blocked in pty.Read.
func (s *ptySession) exitWatcher() {
	if !supportsWaitNoReap() {
		return
	}
	t := time.NewTicker(25 * time.Millisecond)
	defer t.Stop()
	for {
		select {
		case <-s.closed:
			return
		case <-t.C:
		}
		if s.leaderExited() {
			s.killBeforeReap()
			s.finishExit()
			return
		}
	}
}

// readLoop drains the PTY master, detects shell exit without a full reap
// (background descendants can hold the slave side open indefinitely), and
// reaps the leader only after any process-group cleanup has happened.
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
	// PTY hit EOF/EIO: the session has no more users. Sweep leftovers before
	// reaping the leader so the numeric pid/pgid is still ours.
	s.killBeforeReap()
	s.finishExit()
}

// leaderExited reports (on Linux) whether the shell process has terminated
// without reaping it. The zombie keeps the PID reserved, so a subsequent
// process-group kill can never hit an unrelated recycled process group.
// On other platforms it returns false and exit detection relies on PTY EOF.
func (s *ptySession) leaderExited() bool {
	return waitNoReapExited(s.cmd.Process.Pid)
}

// killBeforeReap terminates the shell's own process group and any direct
// descendants in the same session, then (Linux only) any stray descendants
// tagged with this shell's unique session marker. It holds closeMu across the
// reaped check and the signalling so finishExit cannot reap the leader (and
// let the OS recycle its pid/pgid) in between.
func (s *ptySession) killBeforeReap() {
	s.closeMu.Lock()
	defer s.closeMu.Unlock()
	if s.reaped {
		return
	}
	pid := s.cmd.Process.Pid
	if pid <= 0 {
		return
	}
	killProcessGroup(pid)
	sweepSessionDescendants(pid, s.spawnSeq, 150*time.Millisecond)
}

// finishExit reaps the leader exactly once, records exit information, closes
// the PTY, and closes the session's closed channel. Safe to call from both
// readLoop and exitWatcher concurrently.
func (s *ptySession) finishExit() {
	s.reapOnce.Do(func() {
		s.closeMu.Lock()
		s.reaped = true
		s.closeMu.Unlock()

		var (
			exitCode   = -1
			signalName string
		)
		if ps, err := s.cmd.Process.Wait(); err == nil && ps != nil {
			exitCode = ps.ExitCode()
			if ws, ok := ps.Sys().(syscall.WaitStatus); ok && ws.Signaled() {
				signalName = ws.Signal().String()
			}
		}
		s.mu.Lock()
		s.exited = true
		s.exitCode = exitCode
		s.signalName = signalName
		s.mu.Unlock()
		_ = s.pty.Close()
		close(s.waitDone)
		s.closeOnce.Do(func() { close(s.closed) })
	})
	<-s.waitDone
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

// Close terminates the shell and its descendants exactly once, and never
// signals a process group whose leader has already been reaped.
func (s *ptySession) Close() error {
	s.closeMu.Lock()
	if s.closing {
		done := s.closeDone
		s.closeMu.Unlock()
		if done != nil {
			<-done
		}
		return nil
	}
	s.closing = true
	done := make(chan struct{})
	s.closeDone = done
	s.closeMu.Unlock()
	defer close(done)

	// Signal only while the leader PID is still reserved (not reaped).
	if s.cmd.Process != nil && s.cmd.Process.Pid > 0 {
		s.killBeforeReap()
		s.closeMu.Lock()
		reaped := s.reaped
		s.closeMu.Unlock()
		if !reaped && !waitNoReapExited(s.cmd.Process.Pid) {
			_ = s.cmd.Process.Kill()
		}
	}
	// Closing the master unblocks readLoop's pty.Read; readLoop then reaps.
	_ = s.pty.Close()
	select {
	case <-s.closed:
	case <-time.After(3 * time.Second):
	}
	return nil
}
