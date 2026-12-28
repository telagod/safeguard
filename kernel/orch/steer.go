package orch

import (
	"strings"

	"github.com/telagod/safeguard/kernel/llm"
)

// Steer enqueues an operator/supervisor instruction for the next model step of
// any active agent loop in this run. It never blocks and never interrupts a
// running tool command; returns false when the queue is full or text is empty.
func (o *Orch) Steer(text string) bool {
	text = strings.TrimSpace(text)
	if text == "" || o.steerCh == nil {
		return false
	}
	select {
	case o.steerCh <- text:
		return true
	default:
		return false
	}
}

// drainSteer returns queued steer notes formatted as user messages.
func (o *Orch) drainSteer() []llm.Message {
	if o.steerCh == nil {
		return nil
	}
	var out []llm.Message
	for {
		select {
		case s := <-o.steerCh:
			out = append(out, llm.NewTextMessage(llm.RoleUser, "[主管/操作者指令 · 优先参考并据此调整当前测试方向]\n"+s))
		default:
			return out
		}
	}
}
