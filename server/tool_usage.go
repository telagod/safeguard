package server

import (
	"context"
	"encoding/json"
	"errors"
	"log"
	"strings"

	actool "github.com/Autumn-27/norma/tool"

	"github.com/telagod/safeguard/agent"
	"github.com/telagod/safeguard/db"
	"github.com/telagod/safeguard/observability"
)

type toolUsageRecorder interface {
	InsertToolUsage(*db.ToolUsage) error
}

// meteredTool records one row immediately before a catalog tool is invoked. It
// embeds the resolved tool so schema overrides, defaults and permission behavior
// remain unchanged.
type meteredTool struct {
	actool.CoreTool
	recorder toolUsageRecorder
	toolKey  string
	agentKey string
	ri       agent.RunInfo
}

func meterTool(t actool.CoreTool, recorder toolUsageRecorder, toolKey, agentKey string, ri agent.RunInfo) actool.CoreTool {
	if recorder == nil {
		return t
	}
	return &meteredTool{CoreTool: t, recorder: recorder, toolKey: toolKey, agentKey: agentKey, ri: ri}
}

// AcceptsRawInput forwards the resolved tool's opt-out of the harness schema
// check; the embedded interface alone would hide it from the harness's type
// assertion.
func (m *meteredTool) AcceptsRawInput() bool {
	r, ok := m.CoreTool.(interface{ AcceptsRawInput() bool })
	return ok && r.AcceptsRawInput()
}

func (m *meteredTool) Call(ctx context.Context, input json.RawMessage, tc *actool.ToolContext) (res actool.Result, err error) {
	// Record after the call so the ledger carries the error flag and a coarse
	// error kind. A panic leaves isError=true/errorKind=internal and the deferred
	// insert still runs; the panic itself propagates to guardPanic, which turns
	// it into an ordinary tool error.
	isError := true
	errorKind := "internal"
	spanCtx, span := observability.Default().StartSpan(ctx, "tool."+m.toolKey, map[string]any{
		"tool":      m.toolKey,
		"agent":     m.agentKey,
		"task_id":   m.ri.TaskID,
		"intent_id": m.ri.IntentID,
		"session":   m.ri.SessionID,
	})
	defer func() {
		if rerr := m.recorder.InsertToolUsage(&db.ToolUsage{
			ToolKey:       m.toolKey,
			AgentKey:      m.agentKey,
			TaskID:        m.ri.TaskID,
			ExplorationID: m.ri.ExplorationID,
			IntentID:      m.ri.IntentID,
			SessionID:     m.ri.SessionID,
			IsError:       isError,
			ErrorKind:     errorKind,
		}); rerr != nil {
			log.Printf("[toolusage] insert %s: %v", m.toolKey, rerr)
		}
		status := "ok"
		if isError {
			status = "error"
		}
		observability.Default().EndSpan(span, status, err)
	}()
	if span != nil && spanCtx != nil {
		ctx = spanCtx
	}
	res, err = m.CoreTool.Call(ctx, input, tc)
	isError = err != nil || res.IsError
	errorKind = ""
	if isError {
		errorKind = classifyToolError(err, res)
	}
	return res, err
}

// classifyToolError maps a failed tool result to a coarse category for audits.
func classifyToolError(err error, res actool.Result) string {
	if err != nil {
		switch {
		case errors.Is(err, context.DeadlineExceeded):
			return "timeout"
		case errors.Is(err, context.Canceled):
			return "canceled"
		default:
			return "internal"
		}
	}
	if !res.IsError {
		return ""
	}
	text := strings.ToLower(res.Flatten())
	hasAny := func(words ...string) bool {
		for _, w := range words {
			if strings.Contains(text, w) {
				return true
			}
		}
		return false
	}
	switch {
	case hasAny("invalid", "required", "must be", "must contain", "unknown field", "malformed", "parse", "expected", "schema", "missing"):
		return "validation"
	case hasAny("permission", "denied", "not allowed", "approval", "intercept", "blocked", "unauthorized", "forbidden", "scope"):
		return "permission"
	case hasAny("timeout", "unavailable", "connection", "network", "proxy", "egress", "dns", "tls", "refused", "deadline"):
		return "network"
	default:
		return "tool"
	}
}
