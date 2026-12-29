package agents

import (
	"context"
	"errors"
	"iter"
	"testing"

	"github.com/telagod/safeguard/kernel/llm"
	"github.com/telagod/safeguard/next/store"
)

func TestBotModelErrorPersistedToLastError(t *testing.T) {
	svc, _, st := testSetup(t, func(ctx context.Context, b *store.Bot) (llm.Provider, string, error) {
		return errModelOnly{}, "m", nil
	})
	ctx := context.Background()
	b := &store.Bot{Name: "errpersist", Title: "Err Persist", Enabled: true}
	if err := st.CreateBot(ctx, b); err != nil {
		t.Fatal(err)
	}
	rt := svc.Runtime(b.ID)
	chat, err := st.EnsureHomeChatForBot(ctx, b.ID)
	if err != nil {
		t.Fatal(err)
	}
	rt.runChatTurnAsync(b.ID, chat.ID, "t1", "测试连接")
	got, err := st.GetBot(ctx, b.ID)
	if err != nil {
		t.Fatal(err)
	}
	if got.LastError == "" {
		t.Fatal("expected bot.last_error to be populated after model failure, got empty")
	}
	// And a deferred idle transition must not wipe it out.
	_ = st.SetBotState(ctx, b.ID, "idle")
	got2, _ := st.GetBot(ctx, b.ID)
	if got2.LastError != got.LastError {
		t.Fatalf("SetBotState must preserve last_error: before=%q after=%q", got.LastError, got2.LastError)
	}
}

type errModelOnly struct{}

func (errModelOnly) Stream(ctx context.Context, req llm.Request) iter.Seq2[llm.StreamEvent, error] {
	return func(yield func(llm.StreamEvent, error) bool) {
		yield(llm.StreamEvent{}, errors.New("dial tcp: no public address for example.invalid"))
	}
}
