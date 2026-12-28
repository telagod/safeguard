package orch

import (
	"strings"
	"testing"

	"github.com/telagod/safeguard/kernel/llm"
)

func TestOrchSteerQueue(t *testing.T) {
	o := &Orch{steerCh: make(chan string, 2)}
	if o.Steer("   ") {
		t.Fatal("blank steer should be rejected")
	}
	if !o.Steer("停测 80 端口，改看 443") || !o.Steer("重点关注登录框") {
		t.Fatal("valid steer rejected")
	}
	if o.Steer("第三条超出容量") {
		t.Fatal("full steer queue should report false instead of blocking")
	}
	msgs := o.drainSteer()
	if len(msgs) != 2 || msgs[0].Role != llm.RoleUser {
		t.Fatalf("expected 2 user steer messages, got %+v", msgs)
	}
	if !strings.Contains(msgs[0].Text(), "停测 80 端口") || !strings.Contains(msgs[0].Text(), "主管/操作者") {
		t.Fatalf("steer envelope missing framing: %q", msgs[0].Text())
	}
	// Drained again -> empty; channel space recovered.
	if len(o.drainSteer()) != 0 || !o.Steer("再来一条") {
		t.Fatal("drainSteer did not free channel slots")
	}
}
