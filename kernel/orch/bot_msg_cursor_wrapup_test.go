package orch

import (
	"path/filepath"
	"testing"

	"github.com/telagod/safeguard/kernel/llm"
	"github.com/telagod/safeguard/kernel/session"
)

// TestFlushNewBotMessagesAcrossFreshSessions verifies that a new segment session
// whose event Seq restarts at 1 still has its REPLY_TO_BOT delivered (regression:
// a single Orch-global cursor used to drop all replies in every later segment).
func TestFlushNewBotMessagesAcrossFreshSessions(t *testing.T) {
	o := &Orch{cfg: Config{WorkDir: t.TempDir()}}
	var got []string
	o.cfg.OnEvent = func(ev Event) {
		if ev.Kind == "run_message" {
			got = append(got, ev.Message)
		}
	}
	mkSess := func(name, reply string) *session.Session {
		s, err := session.Create(name, "", filepath.Join(o.cfg.WorkDir, name+".jsonl"))
		if err != nil {
			t.Fatal(err)
		}
		_, _ = s.AppendAssistantMessage(llm.NewTextMessage(llm.RoleAssistant, "report\nREPLY_TO_BOT: "+reply), nil, 1, 1)
		return s
	}
	// Session 1 emits many events (advances cursor high), then session 2 starts at Seq=1.
	s1, err := session.Create("seg-1", "", filepath.Join(o.cfg.WorkDir, "seg1.jsonl"))
	if err != nil {
		t.Fatal(err)
	}
	for i := 0; i < 20; i++ {
		_, _ = s1.AppendAssistantMessage(llm.NewTextMessage(llm.RoleAssistant, "work note"), nil, i+1, 1)
	}
	_, _ = s1.AppendAssistantMessage(llm.NewTextMessage(llm.RoleAssistant, "REPLY_TO_BOT: first segment"), nil, 99, 1)
	o.flushNewBotMessages(s1)
	s1.Close()

	s2 := mkSess("seg-2", "second segment")
	defer s2.Close()
	o.flushNewBotMessages(s2)
	if len(got) != 2 || got[0] != "first segment" || got[1] != "second segment" {
		t.Fatalf("expected both segments' replies, got %v", got)
	}
	// Repeated flush on the same session must not re-emit.
	o.flushNewBotMessages(s2)
	if len(got) != 2 {
		t.Fatalf("duplicate emission on repeated flush: %v", got)
	}
}

func TestRequestWrapUpSetsFlagAndEnqueuesSteer(t *testing.T) {
	o := &Orch{steerCh: make(chan string, 8), steerWake: make(chan struct{}, 8)}
	if o.WrapUpRequested() {
		t.Fatal("wrap up should not be set initially")
	}
	o.RequestWrapUp("目标已达成")
	if !o.WrapUpRequested() {
		t.Fatal("WrapUpRequested should be true after RequestWrapUp")
	}
	if len(o.steerCh) == 0 || len(o.steerWake) == 0 {
		t.Fatalf("expected steer + wake signal enqueued, steer=%d wake=%d", len(o.steerCh), len(o.steerWake))
	}
}
