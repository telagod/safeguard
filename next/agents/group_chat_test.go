package agents

import (
	"context"
	"encoding/json"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"github.com/telagod/safeguard/kernel/llm"
	"github.com/telagod/safeguard/next/store"
)

func TestGroupChatLifecycleAndTaskAttachmentContext(t *testing.T) {
	ctx := context.Background()
	var calls atomic.Int32
	provFn := func(ctx context.Context, b *store.Bot) (llm.Provider, string, error) {
		return &scriptedLLM{steps: []func(llm.Request) (string, string, string){
			func(req llm.Request) (string, string, string) {
				calls.Add(1)
				raw, _ := json.Marshal(req.Messages)
				s := string(raw)
				if !strings.Contains(s, "群聊") {
					return "", "", "缺少群聊上下文"
				}
				if strings.Contains(s, "app.acme.example") {
					return "", "", "针对引用任务 app.acme.example 给出结论：" + b.Title
				}
				return "", "", "群聊收到：" + b.Title
			},
		}}, "fake", nil
	}
	svc, _, st := testSetup(t, provFn)

	chief, err := svc.EnsureChiefBot(ctx)
	if err != nil {
		t.Fatal(err)
	}
	recon, err := svc.CreateBotForOperator(ctx, CreateBotInput{Name: "recon_grp", Title: "侦察 Bot", RoleTemplate: "recon"})
	if err != nil {
		t.Fatal(err)
	}

	grp, err := st.CreateGroupChat(ctx, "攻坚群", []string{chief.ID, recon.ID})
	if err != nil {
		t.Fatal(err)
	}
	if grp.Kind != "group" {
		t.Fatalf("expected group kind, got %s", grp.Kind)
	}
	ids, err := st.GroupMemberIDs(ctx, grp.ID)
	if err != nil || len(ids) != 2 {
		t.Fatalf("expected 2 members, got %v err=%v", ids, err)
	}

	// Seed a real run row to reference via @任务.
	r := &store.Run{ID: "r_grptest123456", Target: "app.acme.example", Objective: "测试攻击面", Status: "running", ScopeDomains: []string{"app.acme.example"}}
	if err := st.InsertRun(ctx, r); err != nil {
		t.Fatal(err)
	}

	cid, _, err := svc.SendGroupOperatorHTTP(ctx, grp, "看看这个任务 @任务 app.acme.example", chief.ID, []string{r.ID}, []AttachmentRef{{
		Name: "note.txt", Mime: "text/plain", Size: 10, URL: "/api/uploads/test.txt", Text: "hello-attachment-content",
	}})
	if err != nil || cid != grp.ID {
		t.Fatalf("SendGroupOperatorHTTP failed: cid=%s err=%v", cid, err)
	}

	waitFor(t, 10*time.Second, func() bool {
		msgs, _ := st.ListChatMessages(ctx, grp.ID, 0, 100)
		countBotReplies := 0
		for _, m := range msgs {
			if m.Author == "bot" && strings.Contains(m.Text, "针对引用任务") {
				countBotReplies++
			}
		}
		return countBotReplies >= 1
	})
	if calls.Load() == 0 {
		t.Fatal("expected LLM to be called for group message")
	}

	// Unmention direct bot speech should fall back to Chief and route in one group chat.
	_, _, err = svc.SendRichBotMessage(ctx, grp.ID, "", "大家都在吗", nil, nil)
	if err != nil {
		t.Fatal(err)
	}
	time.Sleep(300 * time.Millisecond)

	// Remove member
	if err := st.RemoveGroupMember(ctx, grp.ID, recon.ID); err != nil {
		t.Fatal(err)
	}
	ids, _ = st.GroupMemberIDs(ctx, grp.ID)
	if len(ids) != 1 {
		t.Fatalf("expected 1 member after removal, got %d", len(ids))
	}
}
