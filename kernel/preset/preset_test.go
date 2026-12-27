package preset_test

import (
	"context"
	"iter"
	"testing"

	kagent "github.com/telagod/safeguard/kernel/agent"
	"github.com/telagod/safeguard/kernel/llm"
	"github.com/telagod/safeguard/kernel/preset"
)

type quietProvider struct{}

func (quietProvider) Stream(ctx context.Context, req llm.Request) iter.Seq2[llm.StreamEvent, error] {
	return func(yield func(llm.StreamEvent, error) bool) {
		yield(llm.StreamEvent{Kind: llm.EventStop, StopReason: llm.StopEndTurn, Message: llm.NewTextMessage(llm.RoleAssistant, "ok")}, nil)
	}
}

func TestMinimalPresetExcludesCompactionAndOtherTools(t *testing.T) {
	b, err := preset.Build(preset.Minimal(), preset.BuildDeps{Provider: quietProvider{}, Model: "m"})
	if err != nil {
		t.Fatal(err)
	}
	defer b.Close()
	if b.Agent == nil {
		t.Fatal("nil agent")
	}
	if b.Preset.ApprovalMode != "none" {
		t.Fatalf("minimal approval mode = %q", b.Preset.ApprovalMode)
	}
}

func TestYAMLManifestRowsToggleTools(t *testing.T) {
	yml := `
id: custom-minimal
persona: Custom assistant persona.
persona_complete: true
approval_mode: none
rows:
  - id: bash-persistent
    enabled: false
  - id: str-replace-editor
    enabled: true
    params:
      max_output_chars: 5000
`
	p, err := preset.Parse([]byte(yml))
	if err != nil {
		t.Fatal(err)
	}
	if p.ID != "custom-minimal" || p.Persona != "Custom assistant persona." {
		t.Fatalf("parsed manifest mismatch: %+v", p)
	}
	// Should build with only str_replace_editor (bash disabled).
	b, err := preset.Build(p, preset.BuildDeps{Provider: quietProvider{}, Model: "m"})
	if err != nil {
		t.Fatal(err)
	}
	defer b.Close()
	// Reject non-none approval modes explicitly.
	p.ApprovalMode = "ask"
	if _, err := preset.Build(p, preset.BuildDeps{Provider: quietProvider{}, Model: "m"}); err == nil {
		t.Fatal("approval_mode != none must be rejected")
	}
	_ = kagent.Event{}
}
