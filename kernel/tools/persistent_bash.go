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
	defaultBashDesc   = `Run commands in a bash shell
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

// Close closes all persistent shells owned by the scope.
func (s *Scope) Close() {
	if s == nil {
		return
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	for k, c := range s.closers {
		_ = c.Close()
		delete(s.closers, k)
	}
}

func (s *Scope) setCloser(key string, c io.Closer) {
	if s == nil {
		return
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	s.closers[key] = c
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
	defer p.mu.Unlock()
	for _, s := range p.shells {
		_ = s.Close()
	}
	p.shells = map[*Scope]BashSession{}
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

func (p *shellPool) getOrSpawn(s *Scope) (BashSession, error) {
	p.mu.Lock()
	if sess, ok := p.shells[s]; ok && sess != nil {
		p.mu.Unlock()
		return sess, nil
	}
	p.mu.Unlock()

	sess, err := p.cfg.Backend.Spawn(p.cfg.CWD)
	if err != nil {
		return nil, err
	}
	// Disable echo and pin a recognizable PS1 before running commands.
	// Readiness uses an init token that appears TWICE (once in the pre-stty
	// command echo and once from printf output) so command echo cannot fool us.
	initToken, _ := newCommandMarkers()
	setup := fmt.Sprintf("stty -echo 2>/dev/null; PS1=%s; printf '%%s\n' %s", quoteForBash(shellPrompt), quoteForBash(initToken))
	if err := sess.Send(setup, true); err != nil {
		_ = sess.Close()
		return nil, fmt.Errorf("persistent bash shell did not accept initialization: %w", err)
	}
	settleDeadline := time.Now().Add(5 * time.Second)
	ready := false
	for time.Now().Before(settleDeadline) {
		select {
		case <-sess.Closed():
			_ = sess.Close()
			return nil, errors.New("persistent bash shell exited during initialization")
		default:
		}
		txt, _ := sess.Read()
		// Count occurrences AFTER the init line's prompt start; simplest robust check:
		// token must appear at least twice, OR once preceded by a newline on its own line
		// (in case initial shell banner echoed nothing or tty echo was already off).
		if strings.Count(txt, initToken) >= 2 || strings.Contains(txt, "\n"+initToken+"\r\n") || strings.HasSuffix(txt, "\n"+initToken) {
			ready = true
			break
		}
		time.Sleep(25 * time.Millisecond)
	}
	if !ready {
		_ = sess.Close()
		return nil, errors.New("persistent bash shell did not reach readiness before timeout")
	}
	p.mu.Lock()
	p.shells[s] = sess
	p.mu.Unlock()
	s.setCloser(p.poolKey(), sess)
	return sess, nil
}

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

	deadlineCtx, cancel := context.WithTimeout(ctx, p.cfg.Timeout)
	defer cancel()

	sess, err := p.getOrSpawn(scope)
	if err != nil {
		return "", err
	}
	startMarker, endMarker := newCommandMarkers()
	wrapped := wrapCommand(command, startMarker, endMarker)
	if err := sess.Send(wrapped, true); err != nil {
		p.reset(scope)
		return "", fmt.Errorf("persistent bash send failed: %w", err)
	}

	ticker := time.NewTicker(25 * time.Millisecond)
	defer ticker.Stop()

	for {
		select {
		case <-ticker.C:
		case <-deadlineCtx.Done():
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

		text, _ := sess.Read()
		if strings.Contains(text, endMarker) {
			if cap, ok := extractComplete(text, startMarker, endMarker); ok {
				return renderCaptured(cap, p.cfg.MaxOutputChars), nil
			}
		}
		select {
		case <-sess.Closed():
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
		// Also detect a prompt after a non-wrapped interactive exit (e.g. exec cmd).
		if strings.HasSuffix(strings.TrimRight(text, "\r\n"), shellPrompt) {
			partial := capturePartial(sess, startMarker, endMarker)
			return renderCaptured(partial, p.cfg.MaxOutputChars), nil
		}
	}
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

func quoteForBash(v string) string {
	r := strings.NewReplacer(`\`, `\\`, `'`, `\'`, "\r", `\r`, "\n", `\n`)
	return `$'` + r.Replace(v) + `'`
}

func wrapCommand(command, startMarker, endMarker string) string {
	// Single physical line so interactive bash does not print PS2 prompts.
	return fmt.Sprintf("printf '%%s\\n' %s; eval -- %s; __kernel_bash_status=$?; printf '%%s%%s\\n' %s \"$__kernel_bash_status\"",
		quoteForBash(startMarker), quoteForBash(command), quoteForBash(endMarker))
}

func stripPrompt(s string) string {
	s = strings.TrimSuffix(s, "\n")
	s = strings.TrimSuffix(s, "\r")
	for strings.HasSuffix(s, shellPrompt) {
		s = strings.TrimSuffix(s, shellPrompt)
	}
	s = strings.TrimSuffix(s, "\n")
	return s
}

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
	}
	body = strings.TrimPrefix(body, "\n")
	body = strings.TrimPrefix(body, "\r\n")
	return capturedOutput{text: stripPrompt(body), incomplete: incomplete, exitCode: &code}, true
}

func capturePartial(sess BashSession, startMarker, endMarker string) capturedOutput {
	text, _ := sess.Read()
	if cap, ok := extractComplete(text, startMarker, endMarker); ok {
		return cap
	}
	startIdx := strings.LastIndex(text, startMarker)
	if startIdx >= 0 {
		body := text[startIdx+len(startMarker):]
		body = strings.TrimPrefix(body, "\n")
		body = strings.TrimPrefix(body, "\r\n")
		return capturedOutput{text: stripPrompt(body)}
	}
	return capturedOutput{text: stripPrompt(strings.ReplaceAll(text, shellPrompt, "")), incomplete: true}
}

func renderCaptured(c capturedOutput, maxChars int) string {
	s := clip(c.text, maxChars)
	if c.incomplete && c.text != "" {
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
