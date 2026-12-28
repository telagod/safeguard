package tools

import (
	"context"
	"crypto/rand"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"strings"
	"sync"
	"time"

	kernelTool "github.com/telagod/safeguard/kernel/tool"
)

const (
	lostPrefixMessage = "<response clipped><NOTE>The beginning of this command output was dropped by the terminal scrollback limit. The following text is the earliest retained output.</NOTE>\n"
	shellResetMessage = "The persistent bash shell was reset; the next bash call starts from the workspace with a fresh current directory and environment."
	shellPrompt       = "__KERNEL_BASH_PROMPT__ "
	// promptEventPrefix is printed by the PROMPT_COMMAND hook only when a
	// command's wrapper was abandoned before printing its end marker (for
	// example `exec bash` replaced the shell, or the shell was killed).
	promptEventPrefix = "__KERNEL_BASH_EVENT_"
	promptEventSuffix = "_ABORT__"
	// runEnvVar carries the per-command run id into the shell so the
	// PROMPT_COMMAND hook can identify an aborted wrapper.
	runEnvVar        = "__KERNEL_BASH_RUN"
	shellReadyMarker = "__KERNEL_BASH_READY__"
	defaultBashDesc  = `Run commands in a bash shell
* When invoking this tool, the contents of the "command" parameter does NOT need to be XML-escaped.
* Network access depends on the task environment. Prefer configured mirrors/proxies when they are available.
* State is persistent across command calls and discussions with the user.
* To inspect a particular line range of a file, e.g. lines 10-25, try 'sed -n 10,25p /path/to/the/file'.
* Please avoid commands that may produce a very large amount of output.
* Please run long lived commands in the background, e.g. 'sleep 10 &' or start a server in the background.`
)

// BashSession is one live persistent shell owned by a single agent.
type BashSession interface {
	// Send sends text to the shell. When submit is true a newline is appended.
	Send(text string, submit bool) error
	// Read returns retained output from the ring buffer.
	Read() (text string, truncated bool)
	// Closed is closed when the shell process exits.
	Closed() <-chan struct{}
	// ExitInfo returns the exit code or signal description once closed.
	ExitInfo() (exitCode int, signalName string, exited bool)
	// Close terminates the shell and releases its PTY/pipes.
	Close() error
}

// BashBackend spawns persistent shells rooted at a working directory.
type BashBackend interface {
	Spawn(cwd string) (BashSession, error)
}

// BashConfig configures the persistent `bash` tool.
type BashConfig struct {
	Backend        BashBackend
	CWD            string
	Timeout        time.Duration // default 300s
	MaxOutputChars int           // default 16000
	Description    string
}

// NewPersistentBash builds the model-facing `bash` tool. Each owning agent
// scope gets its own serialized shell queue and persistent session, recreated
// automatically after timeout, exit or transport error.
func NewPersistentBash(cfg BashConfig) *kernelTool.Tool {
	if cfg.Timeout <= 0 {
		cfg.Timeout = 300 * time.Second
	}
	if cfg.MaxOutputChars <= 0 {
		cfg.MaxOutputChars = 16000
	}
	if cfg.Description == "" {
		cfg.Description = defaultBashDesc
	}
	if cfg.Backend == nil {
		cfg.Backend = NewDefaultBashBackend()
	}
	pool := newShellPool(cfg)
	return &kernelTool.Tool{
		Name:            "bash",
		Description:     cfg.Description,
		ConcurrencySafe: false,
		Parameters: map[string]any{
			"type": "object",
			"properties": map[string]any{
				"command": map[string]any{
					"type":        "string",
					"description": "The bash command to run. Relative path is preferred in the command.",
				},
			},
			"required": []string{"command"},
		},
		Execute: func(ctx context.Context, raw json.RawMessage) (string, error) {
			var args struct {
				Command string `json:"command"`
			}
			if err := json.Unmarshal(raw, &args); err != nil {
				return "", fmt.Errorf("invalid arguments: %w", err)
			}
			if strings.TrimSpace(args.Command) == "" {
				return "", errors.New("command must be a non-empty string")
			}
			// Default scope for callers that invoke the tool directly without
			// installing an agent scope on ctx.
			scope := ScopeFromContext(ctx)
			return pool.runForScope(ctx, scope, args.Command)
		},
	}
}

// Scope owns per-agent persistent resources. Create one per agent loop and
// attach it to context with WithScope; call Close on loop teardown.
type Scope struct {
	mu      sync.Mutex
	closed  bool
	closers map[string]io.Closer
}

type ctxScopeKey struct{}

// NewScope creates a fresh agent-scoped state holder.
func NewScope() *Scope {
	return &Scope{closers: map[string]io.Closer{}}
}

// WithScope attaches a Scope to ctx. A nil scope creates a detached one.
func WithScope(ctx context.Context, s *Scope) context.Context {
	if s == nil {
		return ctx
	}
	return context.WithValue(ctx, ctxScopeKey{}, s)
}

// ScopeFromContext returns the Scope on ctx or nil.
func ScopeFromContext(ctx context.Context) *Scope {
	s, _ := ctx.Value(ctxScopeKey{}).(*Scope)
	return s
}

// Close closes all persistent shells owned by the scope and marks it closed
// so later spawns cannot register a shell into an already-torn-down scope.
func (s *Scope) Close() {
	if s == nil {
		return
	}
	s.mu.Lock()
	s.closed = true
	closers := s.closers
	s.closers = map[string]io.Closer{}
	s.mu.Unlock()
	for _, c := range closers {
		_ = c.Close()
	}
}

// isClosed reports whether Close has been called.
func (s *Scope) isClosed() bool {
	if s == nil {
		return false
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.closed
}

// setCloser registers c unless the scope is already closed, in which case it
// returns false and the caller must close c itself. Registration and the
// closed check are atomic with respect to Close.
func (s *Scope) setCloser(key string, c io.Closer) bool {
	if s == nil {
		return true
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	if s.closed {
		return false
	}
	s.closers[key] = c
	return true
}

func (s *Scope) dropCloser(key string) {
	if s == nil {
		return
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	delete(s.closers, key)
}

type shellPool struct {
	cfg    BashConfig
	mu     sync.Mutex
	shells map[*Scope]BashSession
	lock   map[*Scope]*sync.Mutex
}

func newShellPool(cfg BashConfig) *shellPool {
	return &shellPool{cfg: cfg, shells: map[*Scope]BashSession{}, lock: map[*Scope]*sync.Mutex{}}
}

// Close shuts down every pooled shell.
func (p *shellPool) Close() {
	p.mu.Lock()
	shells := p.shells
	p.shells = map[*Scope]BashSession{}
	p.mu.Unlock()
	for _, s := range shells {
		_ = s.Close()
	}
}

func (p *shellPool) lockForScope(s *Scope) *sync.Mutex {
	p.mu.Lock()
	defer p.mu.Unlock()
	m, ok := p.lock[s]
	if !ok {
		m = &sync.Mutex{}
		p.lock[s] = m
	}
	return m
}

// getOrSpawn returns the scope's live shell, spawning and initializing one if
// needed. It honors ctx cancellation during spawn/readiness polling, and
// refuses to return a shell if the scope was closed concurrently.
func (p *shellPool) getOrSpawn(ctx context.Context, s *Scope) (BashSession, error) {
	if err := ctx.Err(); err != nil {
		return nil, err
	}
	if s.isClosed() {
		return nil, errors.New("bash scope is closed")
	}
	p.mu.Lock()
	if sess, ok := p.shells[s]; ok && sess != nil {
		p.mu.Unlock()
		select {
		case <-sess.Closed():
			// Dead shell left in the pool: drop and respawn below.
			p.mu.Lock()
			if p.shells[s] == sess {
				delete(p.shells, s)
			}
			p.mu.Unlock()
		default:
			return sess, nil
		}
	} else {
		p.mu.Unlock()
	}

	sess, err := p.cfg.Backend.Spawn(p.cfg.CWD)
	if err != nil {
		return nil, err
	}
	if err := p.initialize(ctx, sess); err != nil {
		_ = sess.Close()
		return nil, err
	}
	// Register under the pool lock, then with the scope. If the scope was
	// closed meanwhile, do not leak the shell.
	p.mu.Lock()
	if s.isClosed() {
		p.mu.Unlock()
		_ = sess.Close()
		return nil, errors.New("bash scope is closed")
	}
	p.shells[s] = sess
	p.mu.Unlock()
	if !s.setCloser(p.poolKey(), sess) {
		p.mu.Lock()
		if p.shells[s] == sess {
			delete(p.shells, s)
		}
		p.mu.Unlock()
		_ = sess.Close()
		return nil, errors.New("bash scope is closed")
	}
	return sess, nil
}

// initialize disables tty echo, installs the marker prompt + PROMPT_COMMAND
// hook, and waits for the readiness marker while respecting ctx cancellation.
func (p *shellPool) initialize(ctx context.Context, sess BashSession) error {
	// Readiness uses an init token that appears TWICE (once in the pre-stty
	// command echo and once from printf output) so command echo cannot fool us.
	initToken, _ := newCommandMarkers()
	setup := buildInitScript(initToken)
	if err := sess.Send(setup, true); err != nil {
		return fmt.Errorf("persistent bash shell did not accept initialization: %w", err)
	}
	settleDeadline := time.Now().Add(5 * time.Second)
	for time.Now().Before(settleDeadline) {
		if err := ctx.Err(); err != nil {
			return err
		}
		select {
		case <-sess.Closed():
			return errors.New("persistent bash shell exited during initialization")
		case <-ctx.Done():
			return ctx.Err()
		default:
		}
		txt, _ := sess.Read()
		if hasStandaloneLine(txt, initToken) {
			return nil
		}
		select {
		case <-ctx.Done():
			return ctx.Err()
		case <-time.After(25 * time.Millisecond):
		}
	}
	return errors.New("persistent bash shell did not reach readiness before timeout")
}

// reset removes the scope's shell from the pool and closes it once. If the
// session is already gone from the pool (e.g. Scope.Close raced), the
// existing session is still closed safely (Close is idempotent).
func (p *shellPool) reset(s *Scope) {
	p.mu.Lock()
	sess := p.shells[s]
	delete(p.shells, s)
	p.mu.Unlock()
	s.dropCloser(p.poolKey())
	if sess != nil {
		_ = sess.Close()
	}
}

func (p *shellPool) runForScope(ctx context.Context, scope *Scope, command string) (string, error) {
	if err := ctx.Err(); err != nil {
		return "", err
	}
	var fallbackScope *Scope
	if scope == nil {
		fallbackScope = NewScope()
		scope = fallbackScope
		defer func() {
			p.reset(scope)
			p.mu.Lock()
			delete(p.lock, scope)
			p.mu.Unlock()
		}()
	}
	lk := p.lockForScope(scope)
	lk.Lock()
	defer lk.Unlock()

	if err := ctx.Err(); err != nil {
		return "", err
	}
	deadlineCtx, cancel := context.WithTimeout(ctx, p.cfg.Timeout)
	defer cancel()

	sess, err := p.getOrSpawn(deadlineCtx, scope)
	if err != nil {
		if ctx.Err() != nil {
			return "", ctx.Err()
		}
		return "", err
	}
	if err := deadlineCtx.Err(); err != nil {
		p.reset(scope)
		return "", firstErr(err, ctx.Err())
	}

	// Snapshot the buffer length before sending the wrapper. The markers are
	// globally unique, so searching the whole retained buffer is still safe;
	// the snapshot only guards against a prior command's leftover abort event
	// or prompt text being misattributed when the ring buffer is truncated.
	baseLen := len(mustRead(sess))
	startMarker, endMarker := newCommandMarkers()
	runID := newRunID()
	wrapped := wrapCommand(command, startMarker, endMarker, runID)
	if err := sess.Send(wrapped, true); err != nil {
		p.reset(scope)
		return "", fmt.Errorf("persistent bash send failed: %w", err)
	}

	ticker := time.NewTicker(25 * time.Millisecond)
	defer ticker.Stop()

	renderTimeout := func() (string, error) {
		partial := capturePartial(sess, startMarker, endMarker)
		p.reset(scope)
		if errors.Is(deadlineCtx.Err(), context.DeadlineExceeded) && ctx.Err() == nil {
			return strings.Join([]string{
				fmt.Sprintf("Your command timed out after %d seconds. Below is partial output:", int(p.cfg.Timeout.Seconds())),
				renderCaptured(partial, p.cfg.MaxOutputChars),
				shellResetMessage,
			}, "\n"), nil
		}
		return "", firstErr(deadlineCtx.Err(), ctx.Err())
	}

	for {
		select {
		case <-ticker.C:
		case <-deadlineCtx.Done():
			return renderTimeout()
		}
		// A timer tick may fire after the deadline has already elapsed, and the
		// session may have been torn down by timeout handling: always check the
		// deadline before inspecting session exit state.
		if deadlineCtx.Err() != nil {
			return renderTimeout()
		}

		text, truncated := sess.Read()
		// Search the whole retained buffer for the globally unique markers.
		// When the ring buffer has been truncated, bytes before baseLen were
		// dropped, so region still contains all retained output.
		region := text
		if !truncated && baseLen <= len(text) {
			region = text[baseLen:]
		}
		if strings.Contains(region, endMarker) {
			if cap, ok := extractComplete(region, startMarker, endMarker); ok {
				if err := ctx.Err(); err != nil {
					return "", err
				}
				return renderCaptured(cap, p.cfg.MaxOutputChars), nil
			}
		}
		// Wrapper aborted (e.g. exec replaced the shell, or shell exited):
		// the PROMPT_COMMAND hook prints the abort event for this run id.
		if strings.Contains(region, abortEventMarker(runID)) {
			partial := capturePartial(sess, startMarker, endMarker)
			p.reset(scope)
			msg := renderCaptured(partial, p.cfg.MaxOutputChars)
			msg = appendStatus(msg, "[shell state was replaced before the command finished; the persistent shell was reset]")
			return strings.TrimRight(msg+"\n"+shellResetMessage, "\n"), nil
		}
		select {
		case <-sess.Closed():
			if deadlineCtx.Err() != nil {
				return renderTimeout()
			}
			code, sig, exited := sess.ExitInfo()
			partial := capturePartial(sess, startMarker, endMarker)
			p.reset(scope)
			msg := renderCaptured(partial, p.cfg.MaxOutputChars)
			switch {
			case sig != "":
				msg = appendStatus(msg, "[shell killed by signal: "+sig+"]")
			case exited:
				msg = appendStatus(msg, fmt.Sprintf("[shell exited: code %d]", code))
			default:
				msg = appendStatus(msg, "[shell exited]")
			}
			return strings.TrimRight(msg+"\n"+shellResetMessage, "\n"), nil
		default:
		}
	}
}

// hasStandaloneLine reports whether token appears as its own output line.
// The token never appears unquoted in the init script, so during the pre-stty
// command echo its surrounding characters are single quotes or $”, never
// bare line boundaries.
func hasStandaloneLine(text, token string) bool {
	text = strings.ReplaceAll(text, "\r\n", "\n")
	needle := "\n" + token + "\n"
	return strings.HasPrefix(text, token+"\n") || strings.Contains(text, needle)
}

func mustRead(sess BashSession) string {
	t, _ := sess.Read()
	return t
}

type capturedOutput struct {
	text       string
	incomplete bool
	exitCode   *int
}

func newCommandMarkers() (start, end string) {
	var b [16]byte
	_, _ = rand.Read(b[:])
	nonce := hex.EncodeToString(b[:])
	return "__KERNEL_BASH_START_" + nonce + "__", "__KERNEL_BASH_END_" + nonce + ":"
}

// newRunID returns a random run identifier that is independent of the
// command's start/end marker nonces. The id is exported into the shell
// environment for the PROMPT_COMMAND hook, so it must not allow a command to
// reconstruct the wrapper's end marker.
func newRunID() string {
	var b [16]byte
	_, _ = rand.Read(b[:])
	return hex.EncodeToString(b[:])
}

func abortEventMarker(runID string) string {
	return promptEventPrefix + runID + promptEventSuffix
}

func quoteForBash(v string) string {
	r := strings.NewReplacer(`\`, `\\`, `'`, `\'`, "\r", `\r`, "\n", `\n`)
	return `$'` + r.Replace(v) + `'`
}

// buildInitScript configures the persistent shell: disables tty echo and
// bash history (so wrapper markers never leak into `history`), pins the
// prompt, and installs a PROMPT_COMMAND hook that reports when a command's
// wrapper was abandoned before printing its end marker.
func buildInitScript(initToken string) string {
	hook := "PS1=" + quoteForBash(shellPrompt) +
		"; if [ -n \"${" + runEnvVar + ":-}\" ]; then printf '%s\\n' \"" + promptEventPrefix + "${" + runEnvVar + "}" + promptEventSuffix + "\"; fi"
	return fmt.Sprintf(
		"stty -echo 2>/dev/null; set +o history; history -c 2>/dev/null; PS1=%s; PROMPT_COMMAND=%s; readonly PROMPT_COMMAND; export PROMPT_COMMAND; unset %s; printf '%%s\\n' %s",
		quoteForBash(shellPrompt), quoteForBash(hook), runEnvVar, quoteForBash(initToken))
}

// wrapCommand builds a single physical line so interactive bash does not
// print PS2 prompts. The run id is exported so the PROMPT_COMMAND hook can
// detect an aborted wrapper (e.g. `exec bash` replaced the shell).
func wrapCommand(command, startMarker, endMarker, runID string) string {
	return fmt.Sprintf(
		"printf '%%s\\n' %s; %s=%s; export %s; eval -- %s; __kernel_bash_status=$?; %s=; printf '%%s%%s\\n' %s \"$__kernel_bash_status\"",
		quoteForBash(startMarker), runEnvVar, runID, runEnvVar,
		quoteForBash(command), runEnvVar, quoteForBash(endMarker))
}

// stripPrompt removes trailing prompt fragments from the end of s.
func stripPrompt(s string) string {
	for {
		trimmed := strings.TrimRight(s, "\r\n")
		if strings.HasSuffix(trimmed, shellPrompt) {
			s = strings.TrimSuffix(trimmed, shellPrompt)
			continue
		}
		break
	}
	return s
}

// extractComplete parses a completed command from text. When the start marker
// was evicted by the ring buffer (startIdx < 0), incomplete is true and the
// caller should render the retained tail rather than an empty string.
func extractComplete(text, startMarker, endMarker string) (capturedOutput, bool) {
	endIdx := strings.LastIndex(text, endMarker)
	if endIdx < 0 {
		return capturedOutput{}, false
	}
	rest := text[endIdx+len(endMarker):]
	rest = strings.TrimLeft(rest, "\r\n")
	// Parse status line up to newline.
	nl := strings.IndexByte(rest, '\n')
	if nl < 0 {
		return capturedOutput{}, false
	}
	statusStr := strings.TrimSpace(strings.TrimSuffix(rest[:nl], "\r"))
	code := -1
	if _, err := fmt.Sscanf(statusStr, "%d", &code); err != nil || fmt.Sprint(code) != strings.TrimSpace(statusStr) {
		return capturedOutput{}, false
	}
	startIdx := strings.LastIndex(text[:endIdx], startMarker)
	incomplete := startIdx < 0
	body := ""
	if startIdx >= 0 {
		body = text[startIdx+len(startMarker) : endIdx]
	} else {
		// The start marker was dropped by scrollback; keep the retained
		// output preceding the end marker so it is not silently lost.
		body = text[:endIdx]
	}
	body = strings.TrimPrefix(body, "\n")
	body = strings.TrimPrefix(body, "\r\n")
	body = strings.TrimRight(body, "\r\n")
	return capturedOutput{text: stripPrompt(body), incomplete: incomplete, exitCode: &code}, true
}

func capturePartial(sess BashSession, startMarker, endMarker string) capturedOutput {
	text, truncated := sess.Read()
	text = stripAbortEvents(text)
	if cap, ok := extractComplete(text, startMarker, endMarker); ok {
		return cap
	}
	startIdx := strings.LastIndex(text, startMarker)
	if startIdx >= 0 {
		body := text[startIdx+len(startMarker):]
		body = strings.TrimPrefix(body, "\n")
		body = strings.TrimPrefix(body, "\r\n")
		return capturedOutput{text: stripPrompt(body), incomplete: truncated}
	}
	return capturedOutput{text: stripPrompt(strings.ReplaceAll(text, shellPrompt, "")), incomplete: true}
}

// stripAbortEvents removes the internal PROMPT_COMMAND abort marker lines
// from captured output so they never reach the model.
func stripAbortEvents(s string) string {
	if !strings.Contains(s, promptEventPrefix) {
		return s
	}
	lines := strings.Split(s, "\n")
	kept := lines[:0]
	for _, ln := range lines {
		t := strings.TrimRight(ln, "\r")
		if strings.HasPrefix(t, promptEventPrefix) && strings.HasSuffix(t, promptEventSuffix) {
			continue
		}
		kept = append(kept, ln)
	}
	return strings.Join(kept, "\n")
}

func renderCaptured(c capturedOutput, maxChars int) string {
	s := clip(c.text, maxChars)
	if c.incomplete {
		s = lostPrefixMessage + s
	}
	if c.exitCode != nil && *c.exitCode != 0 {
		s = appendStatus(s, fmt.Sprintf("[exit code: %d]", *c.exitCode))
	}
	return s
}

func appendStatus(content, marker string) string {
	if marker == "" {
		return content
	}
	if content == "" {
		return marker
	}
	return content + "\n" + marker
}

func firstErr(a, b error) error {
	if b != nil {
		return b
	}
	return a
}

func (p *shellPool) poolKey() string {
	return fmt.Sprintf("bashpool:%p", p)
}
