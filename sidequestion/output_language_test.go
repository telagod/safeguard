package sidequestion

import (
	"context"
	"strings"
	"testing"

	"github.com/telagod/safeguard/lang"
	"github.com/Autumn-27/norma/llm"
)

func TestSideQuestionOutputLanguage(t *testing.T) {
	t.Cleanup(lang.Reset)
	lang.Reset()

	plain := assemble(llm.CompletionRequest{}, nil, "", nil, "What happened?")
	lastPlain := plain.Messages[len(plain.Messages)-1].Text()
	if strings.Contains(lastPlain, "Answer in ") {
		t.Fatalf("unconfigured side question modified instruction: %q", lastPlain)
	}

	lang.Set(lang.ZhCN, lang.EN)
	localized := assemble(llm.CompletionRequest{}, nil, "", nil, "What happened?")
	lastLoc := localized.Messages[len(localized.Messages)-1].Text()
	if !strings.Contains(lastLoc, "Answer in Simplified Chinese (简体中文).") {
		t.Fatalf("configured side question missing process language: %q", lastLoc)
	}

	var gotSystem string
	cb := &contextBuilder{
		service: SideQuestionService{Provider: fakeProvider{
			complete: func(_ context.Context, r llm.CompletionRequest) (llm.Message, string, llm.Usage, error) {
				gotSystem = r.System[0]
				return assistant("摘要"), "end_turn", llm.Usage{}, nil
			},
		}},
		window: 100000,
	}
	if _, err := cb.summarize(t.Context(), "", "material text"); err != nil {
		t.Fatalf("summarize failed: %v", err)
	}
	if !strings.Contains(gotSystem, "Write the summary in Simplified Chinese (简体中文).") {
		t.Fatalf("side question summarize missing process language: %q", gotSystem)
	}
}
