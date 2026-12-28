package preset

import (
	"context"
	"encoding/json"
	"iter"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	kagent "github.com/telagod/safeguard/kernel/agent"
	"github.com/telagod/safeguard/kernel/llm"
	"github.com/telagod/safeguard/kernel/session"
	kernelTool "github.com/telagod/safeguard/kernel/tool"
)

type stubProvider struct {
	fn func(req llm.Request) (string, error)
}

func (s stubProvider) Stream(ctx context.Context, req llm.Request) iter.Seq2[llm.StreamEvent, error] {
	return func(yield func(llm.StreamEvent, error) bool) {
		text, err := s.fn(req)
		if err != nil {
			yield(llm.StreamEvent{}, err)
			return
		}
		yield(llm.StreamEvent{Kind: llm.EventStop, StopReason: llm.StopEndTurn, Message: llm.NewTextMessage(llm.RoleAssistant, text)}, nil)
	}
}

// toolCallProvider returns one scripted str_replace_editor tool call then a final
// answer, capturing the tool result so tests can assert confinement.
type toolCallProvider struct {
	argsJSON string
	result   string
}

func (p *toolCallProvider) Stream(ctx context.Context, req llm.Request) iter.Seq2[llm.StreamEvent, error] {
	return func(yield func(llm.StreamEvent, error) bool) {
		for _, m := range req.Messages {
			if m.Role == llm.RoleTool {
				for _, b := range m.Content {
					if b.Type == llm.BlockToolResult {
						p.result = b.Content
					}
				}
			}
		}
		if p.result == "" {
			msg := llm.Message{Role: llm.RoleAssistant, Content: []llm.Block{
				llm.ToolCallBlock("call_1", "str_replace_editor", p.argsJSON),
			}}
			yield(llm.StreamEvent{Kind: llm.EventToolCallStart, Index: 0, ID: "call_1", Name: "str_replace_editor"}, nil)
			yield(llm.StreamEvent{Kind: llm.EventToolCallDelta, Index: 0, Text: p.argsJSON}, nil)
			yield(llm.StreamEvent{Kind: llm.EventStop, StopReason: llm.StopToolUse, Message: msg}, nil)
			return
		}
		yield(llm.StreamEvent{Kind: llm.EventStop, StopReason: llm.StopEndTurn, Message: llm.NewTextMessage(llm.RoleAssistant, "done")}, nil)
	}
}

func runEditorPrompt(t *testing.T, deps BuildDeps, args map[string]any) string {
	t.Helper()
	raw, _ := json.Marshal(args)
	prov := &toolCallProvider{argsJSON: string(raw)}
	deps.Provider = prov
	deps.Model = "m"
	b, err := Build(&Preset{ID: "editor-only", Rows: []Row{{ID: RowStrReplaceEditor}}}, deps)
	if err != nil {
		t.Fatal(err)
	}
	defer b.Close()
	ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
	defer cancel()
	for _, err := range b.Agent.Prompt(ctx, "edit") {
		if err != nil {
			t.Fatal(err)
		}
	}
	return prov.result
}

func TestEditorDefaultsFSRootToCWDWhenUnset(t *testing.T) {
	cwd := t.TempDir()
	inside := filepath.Join(cwd, "ok.txt")
	res := runEditorPrompt(t, BuildDeps{CWD: cwd}, map[string]any{
		"command": "create", "path": inside, "file_text": "hi",
	})
	if !strings.Contains(res, "created") && !strings.Contains(res, "success") {
		t.Fatalf("inside cwd should succeed: %q", res)
	}
	if _, err := os.Stat(inside); err != nil {
		t.Fatalf("file not created: %v", err)
	}

	outside := filepath.Join(os.TempDir(), "outside-"+filepath.Base(cwd)+".txt")
	_ = os.Remove(outside)
	res = runEditorPrompt(t, BuildDeps{CWD: cwd}, map[string]any{
		"command": "create", "path": outside, "file_text": "hi",
	})
	if _, err := os.Stat(outside); err == nil {
		_ = os.Remove(outside)
		t.Fatalf("path outside CWD was not rejected: result=%q", res)
	}
	if !strings.Contains(strings.ToLower(res), "outside") && !strings.Contains(res, "root") && !strings.Contains(res, "error") {
		t.Fatalf("expected confinement error message, got %q", res)
	}
}

func TestEditorExplicitFSRootWinsOverCWD(t *testing.T) {
	cwd := t.TempDir()
	root := t.TempDir()
	insideRoot := filepath.Join(root, "ok.txt")
	res := runEditorPrompt(t, BuildDeps{CWD: cwd, FSRoot: root}, map[string]any{
		"command": "create", "path": insideRoot, "file_text": "hi",
	})
	if _, err := os.Stat(insideRoot); err != nil {
		t.Fatalf("inside explicit FSRoot should succeed: %v result=%q", err, res)
	}
	insideCwd := filepath.Join(cwd, "nope.txt")
	res = runEditorPrompt(t, BuildDeps{CWD: cwd, FSRoot: root}, map[string]any{
		"command": "create", "path": insideCwd, "file_text": "hi",
	})
	if _, err := os.Stat(insideCwd); err == nil {
		t.Fatalf("path in CWD but outside explicit FSRoot was not rejected: %q", res)
	}
}

func TestReadImageRowExtraRowsFactoryTakesPrecedence(t *testing.T) {
	p := &Preset{
		ID:   "img",
		Rows: []Row{{ID: RowReadImage}},
	}
	called := false
	var registered []string
	b, err := Build(p, BuildDeps{
		Provider: stubProvider{fn: func(llm.Request) (string, error) { return "ok", nil }},
		Model:    "m",
		ExtraRows: map[string]func(params map[string]any) (*kernelTool.Tool, error){
			RowReadImage: func(params map[string]any) (*kernelTool.Tool, error) {
				called = true
				return &kernelTool.Tool{
					Name: "read_image",
					Execute: func(context.Context, json.RawMessage) (string, error) {
						return "image", nil
					},
				}, nil
			},
		},
		RawOnEvent: func(ev kagent.Event) {
			if ev.Kind == kagent.EventToolCall {
				registered = append(registered, ev.Call.Name)
			}
		},
	})
	if err != nil {
		t.Fatalf("ExtraRows factory for read-image should succeed: %v", err)
	}
	defer b.Close()
	if !called {
		t.Fatal("ExtraRows factory not invoked")
	}
	// Without a factory, read-image still errors clearly.
	if _, err := Build(p, BuildDeps{
		Provider: stubProvider{fn: func(llm.Request) (string, error) { return "ok", nil }},
		Model:    "m",
	}); err == nil {
		t.Fatal("enabled read-image without factory must error")
	}
	// Disabled unknown row is skipped.
	p2 := &Preset{
		ID:   "off",
		Rows: []Row{{ID: "unknown-row", Enabled: boolPtr(false)}},
	}
	b2, err := Build(p2, BuildDeps{
		Provider: stubProvider{fn: func(llm.Request) (string, error) { return "ok", nil }},
		Model:    "m",
	})
	if err != nil {
		t.Fatalf("disabled unknown row should be skipped: %v", err)
	}
	b2.Close()
	_ = registered
}

func TestUnknownBuiltinRowParamsRejected(t *testing.T) {
	cases := []*Preset{
		{
			ID:   "typo-bash",
			Rows: []Row{{ID: RowBashPersistent, Params: map[string]any{"timeout": 1000}}},
		},
		{
			ID:   "typo-editor",
			Rows: []Row{{ID: RowStrReplaceEditor, Params: map[string]any{"max_output_char": 1000}}},
		},
		{
			ID:   "typo-compaction",
			Rows: []Row{{ID: RowCompactionBasic, Params: map[string]any{"keep_ratio": 0.5}}},
		},
	}
	for _, p := range cases {
		if _, err := Build(p, BuildDeps{
			Provider: stubProvider{fn: func(llm.Request) (string, error) { return "ok", nil }},
			Model:    "m",
		}); err == nil || !strings.Contains(err.Error(), "unknown parameter") {
			t.Fatalf("%s: expected unknown parameter error, got %v", p.ID, err)
		}
	}
}

// --- Compaction surface safety ---

func buildCompactionSession(t *testing.T) (*session.Session, func()) {
	t.Helper()
	sess, err := session.Create("compact-test", t.TempDir(), "")
	if err != nil {
		t.Fatal(err)
	}
	return sess, func() { _ = sess.Close() }
}

func checkSurfaceReplayValid(t *testing.T, msgs []llm.Message) {
	t.Helper()
	called := map[string]int{}
	answered := map[string]int{}
	for i, m := range msgs {
		for _, b := range m.Content {
			if b.Type == llm.BlockToolCall {
				called[b.ID]++
			}
			if b.Type == llm.BlockToolResult {
				answered[b.ToolCallID]++
			}
		}
		if i == 0 && m.Role == llm.RoleTool {
			t.Fatalf("surface starts with tool result")
		}
		if i > 0 && m.Role == llm.RoleUser && msgs[i-1].Role == llm.RoleUser {
			t.Fatalf("consecutive user messages at %d", i)
		}
	}
	for id, n := range called {
		if answered[id] != n {
			t.Fatalf("tool call %s called %d answered %d", id, n, answered[id])
		}
	}
}

// surfaceMessages derives the model-visible message slice from SurfaceNodes,
// treating EventCompaction rows as user messages (their semantic in
// ReplaceSurface). This complements session.DeriveMessages, which currently
// only maps user/assistant/tool_result event types.
func surfaceMessages(t *testing.T, s *session.Session) []llm.Message {
	t.Helper()
	bySeq := map[int64]session.Event{}
	for _, e := range s.Events() {
		bySeq[e.Seq] = e
	}
	var out []llm.Message
	for _, seq := range s.SurfaceNodes() {
		ev, ok := bySeq[seq]
		if !ok {
			continue
		}
		var md session.MessageData
		if err := json.Unmarshal(ev.Data, &md); err != nil {
			continue
		}
		switch ev.Type {
		case session.EventUserMessage, session.EventCompaction, session.EventToolResult:
			out = append(out, md.Message)
		case session.EventAssistantMessage:
			if len(md.Message.Content) > 0 {
				out = append(out, md.Message)
			}
		}
	}
	return out
}

func TestCompactionKeepsToolChainsAndFirstUserPrompt(t *testing.T) {
	sess, cleanup := buildCompactionSession(t)
	defer cleanup()
	_, _ = sess.AppendUserMessage(llm.NewTextMessage(llm.RoleUser, "first prompt"), 1)
	for i := 0; i < 4; i++ {
		callID := "call_" + string(rune('a'+i))
		_, _ = sess.AppendAssistantMessage(llm.Message{Role: llm.RoleAssistant, Content: []llm.Block{
			llm.TextBlock("working"),
			llm.ToolCallBlock(callID, "bash", `{"command":"ls"}`),
		}}, nil, 1, i+1)
		_, _ = sess.AppendToolResult(session.ToolResultPayload(llm.Block{Type: llm.BlockToolResult, ToolCallID: callID, Content: "ok"}), 1, i+1)
		_, _ = sess.AppendAssistantMessage(llm.NewTextMessage(llm.RoleAssistant, "result noted"), nil, 1, i+1)
	}
	_, _ = sess.AppendAssistantMessage(llm.Message{Role: llm.RoleAssistant}, nil, 1, 9) // empty usage anchor
	_, _ = sess.AppendUserMessage(llm.NewTextMessage(llm.RoleUser, "second prompt"), 2)
	_, _ = sess.AppendAssistantMessage(llm.NewTextMessage(llm.RoleAssistant, "final answer"), nil, 2, 1)

	var captured string
	prov := stubProvider{fn: func(req llm.Request) (string, error) {
		captured = req.Messages[0].Text()
		return "SUMMARY", nil
	}}
	compact := buildBasicCompactor(prov, "m", "sys")
	ok, err := compact(context.Background(), sess, "m")
	if err != nil {
		t.Fatal(err)
	}
	if !ok {
		t.Fatal("expected compaction to run")
	}
	msgs := surfaceMessages(t, sess)
	checkSurfaceReplayValid(t, msgs)
	// The raw derived messages (session.DeriveMessages, used by the agent)
	// must also stay replay-valid: no orphaned tool call/result, no adjacent
	// user messages.
	checkSurfaceReplayValid(t, sess.DeriveMessages())
	firstKept := false
	hasSummary := false
	for _, m := range msgs {
		if m.Role == llm.RoleUser && strings.Contains(m.Text(), "first prompt") {
			firstKept = true
		}
		if m.Role == llm.RoleUser && strings.Contains(m.Text(), "SUMMARY") {
			hasSummary = true
		}
	}
	if !firstKept {
		t.Fatalf("first user prompt was dropped: %+v", msgs)
	}
	if !hasSummary {
		t.Fatalf("summary message missing: %+v", msgs)
	}
	// The first user prompt must be preserved in surfaceMessages ordering and
	// the summary must replace the prefix after it (summary appears after the
	// first user message).
	firstIdx, summaryIdx := -1, -1
	for i, m := range msgs {
		if m.Role == llm.RoleUser && strings.Contains(m.Text(), "first prompt") {
			firstIdx = i
		}
		if m.Role == llm.RoleUser && strings.Contains(m.Text(), "SUMMARY") {
			summaryIdx = i
		}
	}
	if firstIdx < 0 || summaryIdx <= firstIdx {
		t.Fatalf("summary should follow preserved first prompt: firstIdx=%d summaryIdx=%d msgs=%+v", firstIdx, summaryIdx, msgs)
	}
	if !strings.Contains(captured, "TOOL_CALL") {
		t.Fatalf("summarizer input should include older replaced history; got %q", captured)
	}
}

func TestCompactionBoundaryOnToolResultDoesNotSplitChain(t *testing.T) {
	sess, cleanup := buildCompactionSession(t)
	defer cleanup()
	_, _ = sess.AppendUserMessage(llm.NewTextMessage(llm.RoleUser, "u0"), 1)
	for i := 0; i < 6; i++ {
		id := "c" + string(rune('0'+i))
		_, _ = sess.AppendAssistantMessage(llm.Message{Role: llm.RoleAssistant, Content: []llm.Block{
			llm.ToolCallBlock(id, "bash", `{}`),
		}}, nil, 1, i)
		_, _ = sess.AppendToolResult(session.ToolResultPayload(llm.Block{Type: llm.BlockToolResult, ToolCallID: id, Content: "r"}), 1, i)
		_, _ = sess.AppendAssistantMessage(llm.NewTextMessage(llm.RoleAssistant, "next"), nil, 1, i)
	}
	prov := stubProvider{fn: func(req llm.Request) (string, error) { return "SUMMARY", nil }}
	compact := buildBasicCompactor(prov, "m", "sys")
	ok, err := compact(context.Background(), sess, "m")
	if err != nil {
		t.Fatal(err)
	}
	if !ok {
		t.Fatal("expected compaction")
	}
	checkSurfaceReplayValid(t, surfaceMessages(t, sess))
	checkSurfaceReplayValid(t, sess.DeriveMessages())
}

func TestCompactionHandlesEmptyAssistantNodesAndSummaryRows(t *testing.T) {
	sess, cleanup := buildCompactionSession(t)
	defer cleanup()
	_, _ = sess.AppendUserMessage(llm.NewTextMessage(llm.RoleUser, "only prompt"), 1)
	for i := 0; i < 5; i++ {
		_, _ = sess.AppendAssistantMessage(llm.Message{Role: llm.RoleAssistant}, nil, 1, i) // empty usage anchor
		_, _ = sess.AppendAssistantMessage(llm.NewTextMessage(llm.RoleAssistant, "reply"), nil, 1, i)
		_, _ = sess.AppendUserMessage(llm.NewTextMessage(llm.RoleUser, "follow-up"), 1)
	}
	prov := stubProvider{fn: func(req llm.Request) (string, error) { return "SUMMARY", nil }}
	compact := buildBasicCompactor(prov, "m", "sys")
	if ok, err := compact(context.Background(), sess, "m"); err != nil || !ok {
		t.Fatalf("first compaction ok=%v err=%v", ok, err)
	}
	// A second compaction after the first must never corrupt the surface
	// (skip is acceptable when seq ranges are non-monotonic).
	if _, err := compact(context.Background(), sess, "m"); err != nil {
		t.Fatal(err)
	}
	checkSurfaceReplayValid(t, surfaceMessages(t, sess))
	checkSurfaceReplayValid(t, sess.DeriveMessages())
	// The only prompt must still be retained on the surface.
	foundPrompt := false
	for _, m := range surfaceMessages(t, sess) {
		if m.Role == llm.RoleUser && strings.Contains(m.Text(), "only prompt") {
			foundPrompt = true
		}
	}
	if !foundPrompt {
		t.Fatalf("first user prompt dropped: %+v", surfaceMessages(t, sess))
	}
}
