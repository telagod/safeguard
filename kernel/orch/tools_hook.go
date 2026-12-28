package orch

import (
	"github.com/telagod/safeguard/kernel/llm"
	kernelTool "github.com/telagod/safeguard/kernel/tool"
)

// runWithToolHook wraps a tool registry's Execute? Instead, hook via PreExecute/PostExecute
// in loop.go (PostExecute receives both call and res!). We wire OnToolActivity there.
func (o *Orch) notifyTool(label string, call llm.Block, res kernelTool.Result) {
	if o.cfg.OnToolActivity != nil {
		o.cfg.OnToolActivity(label, call, res)
	}
}
