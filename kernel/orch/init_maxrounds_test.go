package orch

import (
	"context"
	"sync/atomic"
	"testing"

	"github.com/telagod/safeguard/kernel/llm"
)

// TestInitPassRespectsGlobalMaxRounds: a model that never stops calling bash in
// init pass must be capped by global MaxRounds (not run away up to InitPassBudget).
func TestInitPassRespectsGlobalMaxRounds(t *testing.T) {
	var bashCalls atomic.Int32
	prov := &scriptProvider{fn: func(call int, req llm.Request) (llm.Message, llm.StopReason, error) {
		if isInitPassReq(req) {
			bashCalls.Add(1)
			return llm.Message{Role: llm.RoleAssistant, Content: []llm.Block{llm.ToolCallBlock("b1", "bash", `{"command":"echo local-init-step"}`)}}, llm.StopToolUse, nil
		}
		return textMsg("VERDICT: refuted 未找到额外可利用点"), llm.StopEndTurn, nil
	}}
	o, _ := newLocalOrch(t, prov, func(c *Config) {
		c.MaxRounds = 3
		c.MaxDuration = 0
	})
	rep, err := o.Run(context.Background())
	if err != nil {
		t.Fatal(err)
	}
	if rep.Rounds > 3 {
		t.Fatalf("expected Rounds <= MaxRounds(3) even with endless init bash calls, got Rounds=%d bashCalls=%d", rep.Rounds, bashCalls.Load())
	}
}
