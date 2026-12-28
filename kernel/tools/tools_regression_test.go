package tools

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	kernelTool "github.com/telagod/safeguard/kernel/tool"
)

// runBashTool executes a bash command against the given tool/context.
func runBashTool(t *testing.T, tool *kernelTool.Tool, ctx context.Context, cmd string) (string, error) {
	t.Helper()
	b, _ := json.Marshal(map[string]any{"command": cmd})
	return tool.Execute(ctx, b)
}

func TestPersistentBashCancelledContextDoesNotSpawnOrSend(t *testing.T) {
	be := &recordingBackend{}
	tool := NewPersistentBash(BashConfig{Backend: be, CWD: t.TempDir(), Timeout: 5 * time.Second})
	scope := NewScope()
	defer scope.Close()
	ctx, cancel := context.WithCancel(WithScope(context.Background(), scope))
	cancel()

	done := make(chan struct{})
	go func() {
		defer close(done)
		_, err := runBashTool(t, tool, ctx, "touch should-not-run")
		if !errors.Is(err, context.Canceled) {
			t.Errorf("expected context.Canceled, got %v", err)
		}
	}()
	select {
	case <-done:
	case <-time.After(2 * time.Second):
		t.Fatal("cancelled Execute hung")
	}
	if n := be.spawnCount.Load(); n != 0 {
		t.Fatalf("cancelled context spawned %d shells, want 0", n)
	}
	if n := be.sendCount.Load(); n != 0 {
		t.Fatalf("cancelled context sent %d payloads, want 0", n)
	}
}

func TestPersistentBashCancelDuringInitAbortsPromptly(t *testing.T) {
	be := &blockingInitBackend{}
	tool := NewPersistentBash(BashConfig{Backend: be, CWD: t.TempDir(), Timeout: 5 * time.Second})
	scope := NewScope()
	defer scope.Close()
	ctx, cancel := context.WithCancel(WithScope(context.Background(), scope))
	payload, _ := json.Marshal(map[string]any{"command": "echo hi"})

	start := time.Now()
	go func() {
		time.Sleep(100 * time.Millisecond)
		cancel()
	}()
	_, err := tool.Execute(ctx, payload)
	elapsed := time.Since(start)
	if !errors.Is(err, context.Canceled) {
		t.Fatalf("expected context.Canceled during init, got %v", err)
	}
	if elapsed > 2*time.Second {
		t.Fatalf("cancellation during init took %v (should abort promptly, not wait 5s)", elapsed)
	}
	if n := be.session.sendCount.Load(); n != 1 {
		t.Fatalf("user command was sent after cancel: sends=%d, want 1 (init only)", n)
	}
}

func TestPersistentBashCommandTimeoutCancelsCleanly(t *testing.T) {
	tool := NewPersistentBash(BashConfig{CWD: t.TempDir(), Timeout: 300 * time.Millisecond})
	scope := NewScope()
	defer scope.Close()
	ctx := WithScope(context.Background(), scope)

	out, err := runBashTool(t, tool, ctx, "sleep 30")
	if err != nil {
		t.Fatalf("timeout should return message, got err %v", err)
	}
	if !strings.Contains(out, "timed out") {
		t.Fatalf("missing timeout message: %q", out)
	}
	// Shell must be recovered on the next call.
	out, err = runBashTool(t, tool, ctx, "echo recovered")
	if err != nil || !strings.Contains(out, "recovered") {
		t.Fatalf("shell not recovered after timeout: %q %v", out, err)
	}
}

func TestPersistentBashBackgroundJobHoldingPTYExitsPromptly(t *testing.T) {
	tool := NewPersistentBash(BashConfig{CWD: t.TempDir(), Timeout: 5 * time.Second})
	scope := NewScope()
	defer scope.Close()
	ctx := WithScope(context.Background(), scope)

	// Bash exits while a background child still holds the PTY slave open.
	// The tool must notice the shell exit promptly instead of waiting for
	// the full timeout.
	start := time.Now()
	out, err := runBashTool(t, tool, ctx, "sleep 30 & exit 7")
	elapsed := time.Since(start)
	if err != nil {
		t.Fatalf("unexpected error: %v", err)
	}
	if elapsed > 3*time.Second {
		t.Fatalf("background child blocked shell-exit detection for %v", elapsed)
	}
	if !strings.Contains(out, "[shell exited: code 7]") {
		t.Fatalf("missing shell exit status: %q", out)
	}
	if !strings.Contains(out, shellResetMessage) {
		t.Fatalf("missing reset message: %q", out)
	}
	// Next call recovers on a fresh shell.
	out, err = runBashTool(t, tool, ctx, "echo after-bg")
	if err != nil || !strings.Contains(out, "after-bg") {
		t.Fatalf("shell did not recover after background exit: %q %v", out, err)
	}
}

func TestPersistentBashBackgroundJobDoesNotBlockNextCommand(t *testing.T) {
	tool := NewPersistentBash(BashConfig{CWD: t.TempDir(), Timeout: 5 * time.Second})
	scope := NewScope()
	defer scope.Close()
	ctx := WithScope(context.Background(), scope)

	out, err := runBashTool(t, tool, ctx, "sleep 30 & echo started")
	if err != nil || !strings.Contains(out, "started") {
		t.Fatalf("background start: %q %v", out, err)
	}
	out, err = runBashTool(t, tool, ctx, "echo second")
	if err != nil || !strings.Contains(out, "second") {
		t.Fatalf("second command: %q %v", out, err)
	}
}

func TestPersistentBashPromptLiteralDoesNotCompleteEarly(t *testing.T) {
	tool := NewPersistentBash(BashConfig{CWD: t.TempDir(), Timeout: 5 * time.Second})
	scope := NewScope()
	defer scope.Close()
	ctx := WithScope(context.Background(), scope)

	out, err := runBashTool(t, tool, ctx, "printf '"+shellPrompt+"'; sleep 0.4; echo ZZZ")
	if err != nil {
		t.Fatalf("prompt literal command: %v", err)
	}
	if !strings.Contains(out, "ZZZ") {
		t.Fatalf("prompt literal caused early return, missing ZZZ: %q", out)
	}
	// Next command must not receive stale output.
	out, err = runBashTool(t, tool, ctx, "echo next")
	if err != nil || strings.TrimSpace(out) != "next" {
		t.Fatalf("next command polluted: %q %v", out, err)
	}
}

func TestPersistentBashLargeOutputIsNotSilentlyLost(t *testing.T) {
	tool := NewPersistentBash(BashConfig{CWD: t.TempDir(), Timeout: 10 * time.Second, MaxOutputChars: 100000})
	scope := NewScope()
	defer scope.Close()
	ctx := WithScope(context.Background(), scope)

	// Output larger than the 512 KiB ring buffer evicts the start marker.
	out, err := runBashTool(t, tool, ctx, "head -c 600000 /dev/zero | tr '\\0' 'a'")
	if err != nil {
		t.Fatalf("large output: %v", err)
	}
	if len(strings.TrimSpace(out)) == 0 {
		t.Fatalf("large output was silently dropped (empty result)")
	}
	if !strings.Contains(out, lostPrefixMessage) {
		t.Fatalf("expected clipped-prefix note, got %q", out[:minInt(len(out), 200)])
	}
	// Following command must still work.
	out, err = runBashTool(t, tool, ctx, "echo after-large")
	if err != nil || !strings.Contains(out, "after-large") {
		t.Fatalf("shell unusable after large output: %q %v", out, err)
	}
}

func TestPersistentBashMarkersNotObservableInHistory(t *testing.T) {
	tool := NewPersistentBash(BashConfig{CWD: t.TempDir(), Timeout: 5 * time.Second})
	scope := NewScope()
	defer scope.Close()
	ctx := WithScope(context.Background(), scope)

	out, err := runBashTool(t, tool, ctx, "history 1")
	if err != nil {
		t.Fatalf("history: %v", err)
	}
	if strings.Contains(out, "__KERNEL_BASH_END_") || strings.Contains(out, "__KERNEL_BASH_START_") {
		t.Fatalf("wrapper markers leaked into history: %q", out)
	}
	// Forging an end marker via the exported run id must not complete early.
	start := time.Now()
	out, err = runBashTool(t, tool, ctx, `printf '__KERNEL_BASH_END_%s:0\n' "$__KERNEL_BASH_RUN"; sleep 0.5; echo LATE`)
	if err != nil {
		t.Fatalf("forge: %v", err)
	}
	if time.Since(start) < 400*time.Millisecond {
		t.Fatalf("forged end marker completed early (%v)", time.Since(start))
	}
	if !strings.Contains(out, "LATE") {
		t.Fatalf("forged marker suppressed later output: %q", out)
	}
}

func TestPersistentBashExecReplacingShellResetsCleanly(t *testing.T) {
	tool := NewPersistentBash(BashConfig{CWD: t.TempDir(), Timeout: 5 * time.Second})
	scope := NewScope()
	defer scope.Close()
	ctx := WithScope(context.Background(), scope)

	start := time.Now()
	out, err := runBashTool(t, tool, ctx, "exec bash")
	if err != nil {
		t.Fatalf("exec bash: %v", err)
	}
	if time.Since(start) > 3*time.Second {
		t.Fatalf("exec bash took %v (did not detect replaced shell)", time.Since(start))
	}
	if !strings.Contains(out, shellResetMessage) {
		t.Fatalf("exec bash should report reset: %q", out)
	}
	out, err = runBashTool(t, tool, ctx, "echo alive-after-exec")
	if err != nil || !strings.Contains(out, "alive-after-exec") {
		t.Fatalf("shell did not recover after exec: %q %v", out, err)
	}

	// Even when the command tries to drop the PROMPT_COMMAND hook first,
	// exec is still detected promptly.
	start = time.Now()
	out, err = runBashTool(t, tool, ctx, "unset PROMPT_COMMAND; exec bash --noprofile --norc -i")
	if err != nil {
		t.Fatalf("unset+exec: %v", err)
	}
	if time.Since(start) > 3*time.Second {
		t.Fatalf("unset+exec took %v (fallback to timeout)", time.Since(start))
	}
	if !strings.Contains(out, shellResetMessage) {
		t.Fatalf("unset+exec should report reset: %q", out)
	}
	out, err = runBashTool(t, tool, ctx, "echo after-unset-exec")
	if err != nil || !strings.Contains(out, "after-unset-exec") {
		t.Fatalf("shell did not recover after unset+exec: %q %v", out, err)
	}
}

func TestStrReplaceEditorRejectsSymlinkDirectoryEscape(t *testing.T) {
	root := t.TempDir()
	outside := t.TempDir()
	secret := filepath.Join(outside, "secret.txt")
	if err := os.WriteFile(secret, []byte("top-secret\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	if err := os.Symlink(outside, filepath.Join(root, "link")); err != nil {
		t.Fatal(err)
	}
	tool := NewStrReplaceEditor(EditorConfig{Root: root})
	run := func(payload map[string]any) (string, error) {
		b, _ := json.Marshal(payload)
		return tool.Execute(context.Background(), b)
	}
	cases := []map[string]any{
		{"command": "create", "path": filepath.Join(root, "link", "evil.txt"), "file_text": "escaped"},
		{"command": "view", "path": filepath.Join(root, "link", "secret.txt")},
		{"command": "str_replace", "path": filepath.Join(root, "link", "secret.txt"), "old_str": "top-secret", "new_str": "x"},
		{"command": "insert", "path": filepath.Join(root, "link", "secret.txt"), "insert_line": 0, "new_str": "x"},
	}
	for _, c := range cases {
		if _, err := run(c); err == nil {
			t.Errorf("expected symlink escape rejection for %v", c["command"])
		}
	}
	if _, err := os.Stat(filepath.Join(outside, "evil.txt")); err == nil {
		t.Fatal("create escaped workspace root through symlinked directory")
	}
	b, _ := os.ReadFile(secret)
	if string(b) != "top-secret\n" {
		t.Fatalf("outside secret was modified: %q", b)
	}
}

func TestStrReplaceEditorRejectsSymlinkLeafEscape(t *testing.T) {
	root := t.TempDir()
	outside := t.TempDir()
	target := filepath.Join(outside, "target.txt")
	if err := os.WriteFile(target, []byte("orig\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	if err := os.Symlink(target, filepath.Join(root, "sym.txt")); err != nil {
		t.Fatal(err)
	}
	if err := os.Symlink(filepath.Join(outside, "dangling.txt"), filepath.Join(root, "dangling")); err != nil {
		t.Fatal(err)
	}
	tool := NewStrReplaceEditor(EditorConfig{Root: root})
	run := func(payload map[string]any) (string, error) {
		b, _ := json.Marshal(payload)
		return tool.Execute(context.Background(), b)
	}
	if _, err := run(map[string]any{"command": "view", "path": filepath.Join(root, "sym.txt")}); err == nil {
		t.Error("view through escaping symlink leaf must be rejected")
	}
	if _, err := run(map[string]any{"command": "str_replace", "path": filepath.Join(root, "sym.txt"), "old_str": "orig", "new_str": "x"}); err == nil {
		t.Error("str_replace through escaping symlink leaf must be rejected")
	}
	if _, err := run(map[string]any{"command": "create", "path": filepath.Join(root, "dangling"), "file_text": "x"}); err == nil {
		t.Error("create through dangling escaping symlink must be rejected")
	}
	if b, _ := os.ReadFile(target); string(b) != "orig\n" {
		t.Fatalf("outside target modified: %q", b)
	}
	if _, err := os.Stat(filepath.Join(outside, "dangling.txt")); err == nil {
		t.Fatal("dangling symlink created file outside root")
	}
}

func TestStrReplaceEditorSymlinkLeafInRootEditsTarget(t *testing.T) {
	root := t.TempDir()
	real := filepath.Join(root, "real.txt")
	if err := os.WriteFile(real, []byte("alpha\nbeta\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	sym := filepath.Join(root, "sym.txt")
	if err := os.Symlink(real, sym); err != nil {
		t.Fatal(err)
	}
	tool := NewStrReplaceEditor(EditorConfig{Root: root})
	run := func(payload map[string]any) (string, error) {
		b, _ := json.Marshal(payload)
		return tool.Execute(context.Background(), b)
	}
	if _, err := run(map[string]any{"command": "str_replace", "path": sym, "old_str": "beta", "new_str": "BETA"}); err != nil {
		t.Fatalf("edit through in-root symlink: %v", err)
	}
	b, _ := os.ReadFile(real)
	if string(b) != "alpha\nBETA\n" {
		t.Fatalf("symlink target not updated: %q", b)
	}
	li, err := os.Lstat(sym)
	if err != nil || li.Mode()&os.ModeSymlink == 0 {
		t.Fatalf("symlink was replaced instead of preserved: mode=%v err=%v", li.Mode(), err)
	}
}

func TestStrReplaceEditorPreservesHardLinksAndInode(t *testing.T) {
	root := t.TempDir()
	p := filepath.Join(root, "a.txt")
	if err := os.WriteFile(p, []byte("one\ntwo\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	h := filepath.Join(root, "hard.txt")
	if err := os.Link(p, h); err != nil {
		t.Skipf("hard links unsupported: %v", err)
	}
	before, _ := os.Stat(p)
	tool := NewStrReplaceEditor(EditorConfig{Root: root})
	b, _ := json.Marshal(map[string]any{"command": "str_replace", "path": p, "old_str": "two", "new_str": "TWO"})
	if _, err := tool.Execute(context.Background(), b); err != nil {
		t.Fatal(err)
	}
	after, _ := os.Stat(p)
	if !os.SameFile(before, after) {
		t.Fatal("editing replaced the inode")
	}
	hb, _ := os.ReadFile(h)
	if string(hb) != "one\nTWO\n" {
		t.Fatalf("hard link not updated: %q", hb)
	}
}

func TestPTYSessionCloseIsSerializedAndSafeAfterReap(t *testing.T) {
	be := NewLocalBashBackend(DefaultBashBackendOptions{})
	sess, err := be.Spawn(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	// Make the shell exit on its own so its leader gets reaped.
	if err := sess.Send("exit 7\n", false); err != nil {
		t.Fatal(err)
	}
	select {
	case <-sess.Closed():
	case <-time.After(5 * time.Second):
		t.Fatal("shell did not exit")
	}
	// Concurrent Close calls after reaping must neither hang nor signal a
	// stale pid.
	var wg sync.WaitGroup
	for i := 0; i < 8; i++ {
		wg.Add(1)
		go func() {
			defer wg.Done()
			done := make(chan struct{})
			go func() { _ = sess.Close(); close(done) }()
			select {
			case <-done:
			case <-time.After(5 * time.Second):
				t.Error("Close hung after leader reaped")
			}
		}()
	}
	wg.Wait()
}

func TestPTYSessionConcurrentCloseOnLiveShell(t *testing.T) {
	be := NewLocalBashBackend(DefaultBashBackendOptions{})
	sess, err := be.Spawn(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	var wg sync.WaitGroup
	for i := 0; i < 8; i++ {
		wg.Add(1)
		go func() {
			defer wg.Done()
			done := make(chan struct{})
			go func() { _ = sess.Close(); close(done) }()
			select {
			case <-done:
			case <-time.After(5 * time.Second):
				t.Error("concurrent Close hung")
			}
		}()
	}
	wg.Wait()
}

func TestScopeCloseRaceWithSpawnDoesNotLeak(t *testing.T) {
	be := &fakeBashBackend{}
	tool := NewPersistentBash(BashConfig{Backend: be, CWD: t.TempDir(), Timeout: 300 * time.Millisecond})
	scope := NewScope()
	ctx := WithScope(context.Background(), scope)
	payload, _ := json.Marshal(map[string]any{"command": "echo hi"})
	var wg sync.WaitGroup
	for i := 0; i < 8; i++ {
		wg.Add(1)
		go func() {
			defer wg.Done()
			_, _ = tool.Execute(ctx, payload)
		}()
	}
	time.Sleep(10 * time.Millisecond)
	scope.Close()
	wg.Wait()
	be.mu.Lock()
	defer be.mu.Unlock()
	for i, s := range be.sessions {
		if s.closeCalls.Load() == 0 {
			t.Errorf("session %d was never closed after Scope.Close", i)
		}
	}
}

// ---- test doubles ----

type fakeBashSession struct {
	mu         sync.Mutex
	buf        strings.Builder
	closed     chan struct{}
	exited     bool
	sendCount  atomic.Int32
	closeCalls atomic.Int32
}

func newFakeBashSession() *fakeBashSession {
	return &fakeBashSession{closed: make(chan struct{})}
}

func (f *fakeBashSession) Send(text string, submit bool) error {
	f.sendCount.Add(1)
	f.mu.Lock()
	defer f.mu.Unlock()
	if f.exited {
		return fmt.Errorf("bash shell has exited")
	}
	if strings.Contains(text, "INITTOKEN") {
		f.buf.WriteString(text)
	}
	return nil
}

func (f *fakeBashSession) Read() (string, bool) {
	f.mu.Lock()
	defer f.mu.Unlock()
	return f.buf.String(), false
}
func (f *fakeBashSession) Closed() <-chan struct{} { return f.closed }
func (f *fakeBashSession) ExitInfo() (int, string, bool) {
	f.mu.Lock()
	defer f.mu.Unlock()
	return 0, "", f.exited
}
func (f *fakeBashSession) Close() error {
	f.closeCalls.Add(1)
	f.mu.Lock()
	defer f.mu.Unlock()
	f.exited = true
	select {
	case <-f.closed:
	default:
		close(f.closed)
	}
	return nil
}

type recordingBackend struct {
	spawnCount atomic.Int32
	sendCount  atomic.Int32
}

func (r *recordingBackend) Spawn(cwd string) (BashSession, error) {
	r.spawnCount.Add(1)
	return &recordingSession{backend: r}, nil
}

type recordingSession struct {
	backend *recordingBackend
	closed  chan struct{}
	once    sync.Once
}

func (s *recordingSession) Send(string, bool) error { s.backend.sendCount.Add(1); return nil }
func (s *recordingSession) Read() (string, bool)    { return "", false }
func (s *recordingSession) Closed() <-chan struct{} {
	if s.closed == nil {
		s.closed = make(chan struct{})
	}
	return s.closed
}
func (s *recordingSession) ExitInfo() (int, string, bool) { return 0, "", false }
func (s *recordingSession) Close() error                  { return nil }

// blockingInitBackend spawns a shell that never becomes ready, so init waits
// until ctx cancels.
type blockingInitBackend struct {
	session *blockingInitSession
}

func (b *blockingInitBackend) Spawn(string) (BashSession, error) {
	b.session = &blockingInitSession{closed: make(chan struct{})}
	return b.session, nil
}

type blockingInitSession struct {
	sendCount atomic.Int32
	closed    chan struct{}
	closeOnce sync.Once
}

func (s *blockingInitSession) Send(string, bool) error       { s.sendCount.Add(1); return nil }
func (s *blockingInitSession) Read() (string, bool)          { return "", false }
func (s *blockingInitSession) Closed() <-chan struct{}       { return s.closed }
func (s *blockingInitSession) ExitInfo() (int, string, bool) { return 0, "", false }
func (s *blockingInitSession) Close() error {
	s.closeOnce.Do(func() { close(s.closed) })
	return nil
}

type fakeBashBackend struct {
	mu       sync.Mutex
	sessions []*fakeBashSession
}

func (b *fakeBashBackend) Spawn(string) (BashSession, error) {
	s := newFakeBashSession()
	b.mu.Lock()
	b.sessions = append(b.sessions, s)
	b.mu.Unlock()
	return s, nil
}

func minInt(a, b int) int {
	if a < b {
		return a
	}
	return b
}

func TestScopeCloseKillsEscapedDescendants(t *testing.T) {
	dir := t.TempDir()
	tool := NewPersistentBash(BashConfig{CWD: dir, Timeout: 5 * time.Second})
	scope := NewScope()
	ctx := WithScope(context.Background(), scope)

	out, err := runBashTool(t, tool, ctx, "setsid sh -c 'echo $$ > pidfile; sleep 60' >/dev/null 2>&1 </dev/null & sleep 0.3; cat pidfile")
	if err != nil {
		t.Fatalf("spawn setsid child: %v", err)
	}
	pidStr := strings.TrimSpace(out)
	if pidStr == "" {
		t.Skip("setsid unavailable or pid not reported")
	}
	scope.Close()
	deadline := time.Now().Add(3 * time.Second)
	for time.Now().Before(deadline) {
		if _, err := os.Stat("/proc/" + pidStr); err != nil {
			return // process gone
		}
		data, rerr := os.ReadFile("/proc/" + pidStr + "/stat")
		if rerr == nil {
			st := string(data)
			if i := strings.LastIndexByte(st, ')'); i > 0 && len(st) > i+2 && st[i+2] == 'Z' {
				return // zombie: killed
			}
		}
		time.Sleep(50 * time.Millisecond)
	}
	t.Fatalf("setsid descendant %s survived Scope.Close", pidStr)
}
