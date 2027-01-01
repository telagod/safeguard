package agents

import (
	"context"
	"testing"

	"github.com/telagod/safeguard/next/store"
)

// TestResetHomeChatRepointsBotHome verifies that resetting a bot's home chat creates a
// new home-kind successor, closes the old segment, and repoints bots.home_chat_id so
// the UI/bootstrap immediately target the new segment.
func TestResetHomeChatRepointsBotHome(t *testing.T) {
	ctx := context.Background()
	svc, _, st := testSetup(t, nil)

	chief, err := svc.EnsureChiefBot(ctx)
	if err != nil {
		t.Fatal(err)
	}
	oldHome := chief.HomeChatID
	if oldHome == "" {
		t.Fatalf("chief has no home chat")
	}
	if err := st.AppendChatMessage(ctx, &store.ChatMessage{ChatID: oldHome, BotID: chief.ID, Role: "user", Author: "operator", Text: "旧消息"}); err != nil {
		t.Fatal(err)
	}

	nc, err := svc.ResetChat(ctx, oldHome)
	if err != nil {
		t.Fatalf("ResetChat: %v", err)
	}
	if nc.Kind != "home" {
		t.Fatalf("expected successor kind=home, got %q", nc.Kind)
	}
	if nc.ID == oldHome {
		t.Fatalf("successor must be a new chat")
	}
	old, err := st.GetChat(ctx, oldHome)
	if err != nil {
		t.Fatal(err)
	}
	if old.ClosedAt == nil {
		t.Fatalf("old home chat should be closed")
	}
	refreshed, err := st.GetBot(ctx, chief.ID)
	if err != nil {
		t.Fatal(err)
	}
	if refreshed.HomeChatID != nc.ID {
		t.Fatalf("bots.home_chat_id = %q, want %q", refreshed.HomeChatID, nc.ID)
	}
	// The successor must be the chat EnsureBotHomeChat returns (open home chat for bot).
	hc, err := svc.EnsureBotHomeChat(ctx, refreshed)
	if err != nil {
		t.Fatal(err)
	}
	if hc.ID != nc.ID {
		t.Fatalf("EnsureBotHomeChat returned %q, want %q", hc.ID, nc.ID)
	}
	msgs, _ := st.ListRecentChatMessages(ctx, nc.ID, 10)
	if len(msgs) == 0 {
		t.Fatalf("expected seeded summary message in successor chat")
	}
}

// TestResetNonHomeChatStaysChat verifies non-home chats keep kind=chat and don't touch bots.home_chat_id.
func TestResetNonHomeChatStaysChat(t *testing.T) {
	ctx := context.Background()
	svc, _, st := testSetup(t, nil)
	chief, err := svc.EnsureChiefBot(ctx)
	if err != nil {
		t.Fatal(err)
	}
	c := &store.Chat{Kind: "chat", Title: "临时会话", BotID: chief.ID}
	if err := st.CreateChat(ctx, c); err != nil {
		t.Fatal(err)
	}
	nc, err := svc.ResetChat(ctx, c.ID)
	if err != nil {
		t.Fatal(err)
	}
	if nc.Kind != "chat" {
		t.Fatalf("expected kind=chat, got %q", nc.Kind)
	}
	refreshed, _ := st.GetBot(ctx, chief.ID)
	if refreshed.HomeChatID == nc.ID {
		t.Fatalf("non-home reset must not repoint home_chat_id")
	}
}
