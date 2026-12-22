// Package llmrec records llm.Provider calls in PostgreSQL. Each row pairs
// the request with bounded response mirrors and explicit truncation metadata.
// Recording limits leave the provider's stream and completed message intact.
package llmrec

import (
	"context"
	"encoding/json"
	"errors"
	"iter"
	"log/slog"
	"strconv"
	"strings"
	"time"

	"github.com/Autumn-27/norma/llm"
	"github.com/Autumn-27/norma/transcript"
	"github.com/telagod/safeguard/db"
	"github.com/telagod/safeguard/observability"
)

// errStreamAbandoned marks a stream whose consumer stopped reading before
// message_stop while its context was still live. The call did not complete,
// so it is metered as an error rather than inferred from ctx.Err().
var errStreamAbandoned = errors.New("llmrec: consumer stopped reading before message_stop")

// An adapter can end iteration at EOF without confirming the end of the
// message. This diagnostic stays in the recorder and never enters the stream.
var errStreamUnconfirmed = errors.New("llmrec: stream ended without a completion marker")

type taskIDContextKey struct{}
type taskBinding struct {
	taskID        string
	explorationID int64
	agentKey      string
}
type workerContextKey struct{}
type conversationIDContextKey struct{}

// WithConversationID attaches the owning chat conversation to metered LLM
// calls so llm_usage rows can be attributed to a thread's cost.
func WithConversationID(ctx context.Context, id int64) context.Context {
	if id <= 0 {
		return ctx
	}
	return context.WithValue(ctx, conversationIDContextKey{}, id)
}

// ConversationIDFrom returns the conversation id attached by WithConversationID.
func ConversationIDFrom(ctx context.Context) int64 {
	if ctx == nil {
		return 0
	}
	id, _ := ctx.Value(conversationIDContextKey{}).(int64)
	return id
}

// WithTaskID attaches the owning task registry id to an LLM call. Session ids
// are based on exploration ids, which are not interchangeable with task ids.
func WithTaskID(ctx context.Context, taskID string) context.Context {
	if taskID = strings.TrimSpace(taskID); taskID == "" || TaskIDFrom(ctx) == taskID {
		return ctx
	}
	return WithTaskBinding(ctx, taskID, 0)
}

// WithTaskBinding carries both IDs from the task registry. This is the
// normal path: it avoids a database lookup on every streamed model call.
func WithTaskBinding(ctx context.Context, taskID string, explorationID int64) context.Context {
	return WithTaskAgent(ctx, taskID, explorationID, "")
}

// WithTaskAgent also supplies the task runtime's role for calls without a
// matching session. The planner runtime also drives compaction, so a valid
// session may carry a more specific role than the runtime.
func WithTaskAgent(ctx context.Context, taskID string, explorationID int64, agentKey string) context.Context {
	taskID = strings.TrimSpace(taskID)
	if taskID == "" {
		return ctx
	}
	return context.WithValue(ctx, taskIDContextKey{}, taskBinding{
		taskID: taskID, explorationID: max(0, explorationID), agentKey: strings.TrimSpace(agentKey),
	})
}

// TaskIDFrom returns the explicit task registry id attached by the task runtime.
func TaskIDFrom(ctx context.Context) string {
	if ctx == nil {
		return ""
	}
	binding, _ := ctx.Value(taskIDContextKey{}).(taskBinding)
	return binding.taskID
}

// WithWorker overrides the agent-lane ("worker") label for an LLM call. The lane
// is normally parsed from the transcript session id (exp<N>-<role>); calls made
// outside the engine's worker/planner sessions — e.g. the intercept fallback judge
// — carry no such session, so they attach their lane explicitly here. This lets the
// usage ledger single out that spend (worker='judge') for the config page.
func WithWorker(ctx context.Context, worker string) context.Context {
	worker = strings.TrimSpace(worker)
	if worker == "" {
		return ctx
	}
	return context.WithValue(ctx, workerContextKey{}, worker)
}

// WithDefaultWorker attaches an agent-lane ("worker") label only when none is
// already attached to ctx, so downstream explicit overrides (such as "judge")
// take precedence while conversational/triggered agents (reporter, loot_verifier,
// pentest, auto, mainagent) never fall into <untagged>.
func WithDefaultWorker(ctx context.Context, worker string) context.Context {
	if workerFrom(ctx) != "" {
		return ctx
	}
	return WithWorker(ctx, worker)
}

// workerFrom returns the explicit lane override, or "" when none is set.
func workerFrom(ctx context.Context) string {
	if ctx == nil {
		return ""
	}
	worker, _ := ctx.Value(workerContextKey{}).(string)
	return strings.TrimSpace(worker)
}

type usageSinkContextKey struct{}

type runReceiptKey struct{}
type runReceipt struct {
	task       string
	stored     func(llm.Usage)
	charge     func(string, llm.Usage) int64
	storedCost func(llm.Usage, int64)
}

// WithRunUsage preserves the pre-insert spend callback and separately
// acknowledges committed run detail only for its owning task.
func WithRunUsage(ctx context.Context, taskID string, sink, stored func(llm.Usage)) context.Context {
	return context.WithValue(WithUsageSink(ctx, sink), runReceiptKey{}, runReceipt{task: taskID, stored: stored})
}

// WithPricedRunUsage charges the actual recorder's profile once, before
// persistence. The same amount is attached to the receipt after a successful
// insert, even if the profile changes while the insert is in progress.
func WithPricedRunUsage(ctx context.Context, taskID string, charge func(string, llm.Usage) int64, stored func(llm.Usage, int64)) context.Context {
	return context.WithValue(ctx, runReceiptKey{}, runReceipt{task: taskID, charge: charge, storedCost: stored})
}

// WithUsageSink attaches a callback that receives the usage of every metered
// call made under ctx — the same value, at the same point, as the llm_usage row.
// The task runtime uses it to meter run budgets.
func WithUsageSink(ctx context.Context, sink func(llm.Usage)) context.Context {
	return context.WithValue(ctx, usageSinkContextKey{}, sink)
}

type stopSinkContextKey struct{}

// WithStopSink attaches a callback that receives the stop reason of every call
// made under ctx that completes normally, once per call, after the provider's
// last event ("" when the provider reported none). The harness keeps the stop
// reason only long enough to decide whether a turn used tools, so a host that
// must tell a provider refusal (Anthropic stop_reason "refusal", or
// finish_reason "content_filter" on OpenAI-compatible targets) from an
// ordinary end of turn observes it here.
func WithStopSink(ctx context.Context, sink func(stopReason string)) context.Context {
	return context.WithValue(ctx, stopSinkContextKey{}, sink)
}

// reportStop hands stopReason to the ctx stop sink, if one is attached.
func reportStop(ctx context.Context, stopReason string) {
	if sink, _ := ctx.Value(stopSinkContextKey{}).(func(string)); sink != nil {
		sink(stopReason)
	}
}

// Recorder wraps an llm.Provider and records every completion call.
type Recorder struct {
	inner llm.Provider
	pg    *db.DB
	model string // model name (from config, not in CompletionRequest)
	prof  string // LLM profile name (from llm_profiles)
	// thinkingType / reasoningEffort are the config-level thinking params (thinking
	// toggle / thinking effort). norma's buildBody() injects them from the provider
	// config into the actual HTTP body; they never appear on CompletionRequest, so
	// the Recorder carries its own copy here and writes it into the recording.
	thinkingType    string
	reasoningEffort string
	enabled         func() bool // reports whether recording is currently on; nil = always record
}

// Wrap returns a Provider that records calls to pg when enabled() reports true.
// profName is the LLM profile name (e.g. "default"); may be empty. thinkingType /
// reasoningEffort are the config-level thinking params actually sent to the API
// (empty = not sent). A nil enabled predicate records unconditionally.
func Wrap(inner llm.Provider, pg *db.DB, model, profName, thinkingType, reasoningEffort string, enabled func() bool) *Recorder {
	return &Recorder{
		inner: inner, pg: pg, model: model, prof: profName,
		thinkingType: thinkingType, reasoningEffort: reasoningEffort, enabled: enabled,
	}
}

// parseSession extracts the exploration segment and worker role from sessions like
// "exp1-worker-i3" → ("1", "worker") or "exp2-planner" → ("2", "planner").
func parseSession(s string) (taskID, worker string) {
	// format: exp<N>-<role>[-suffix]
	if !strings.HasPrefix(s, "exp") {
		return "", ""
	}
	rest := s[3:] // after "exp"
	// split task number
	i := strings.IndexByte(rest, '-')
	if i < 0 {
		return rest, ""
	}
	taskID = rest[:i]
	rest = rest[i+1:]
	// worker role is up to the next '-' (e.g. "worker" from "worker-i3")
	if j := strings.IndexByte(rest, '-'); j >= 0 {
		worker = rest[:j]
	} else {
		worker = rest
	}
	return taskID, worker
}

// The numeric part of a transcript name is an exploration ID. Reusing
// that number as a task key can associate a trace with an unrelated task.
// Only older callers without a complete binding need a database lookup.
func (r *Recorder) attribution(ctx context.Context) (session, taskID, worker string, expID int64) {
	session = transcript.SessionIDFrom(ctx)
	parsed, worker := parseSession(session)
	expID = db.ParseExpID(parsed)
	if parsed != strconv.FormatInt(expID, 10) {
		expID = 0
	}
	sessionExpID := expID
	binding, _ := ctx.Value(taskIDContextKey{}).(taskBinding)
	taskID = binding.taskID
	if taskID == "" {
		if receipt, ok := ctx.Value(runReceiptKey{}).(runReceipt); ok {
			taskID = receipt.task
		}
	}
	if binding.explorationID > 0 {
		expID = binding.explorationID
	} else if expID > 0 && r.pg != nil {
		id, err := r.pg.Exploration(expID).TaskID()
		switch {
		case err != nil:
			slog.Warn("[llmrec] cannot resolve the owning task; ignoring the session's exploration ID")
			expID = 0
		case id <= 0:
			expID = 0
		case taskID == "":
			taskID = strconv.FormatInt(id, 10)
		case taskID != strconv.FormatInt(id, 10):
			expID = 0
		}
	}
	// Discard both labels derived from an unrelated or unresolved exploration.
	// Standalone sessions (including exp0-btw) do not need a task binding.
	if taskID != "" && strings.HasPrefix(session, "exp") && (sessionExpID == 0 || sessionExpID != expID) {
		session, worker = "", ""
	}
	if override := workerFrom(ctx); override != "" {
		worker = override
	} else if worker == "" {
		worker = binding.agentKey
	}
	return
}

// Stream implements llm.Provider. It delegates to the inner provider, accumulates
// the streamed events to reconstruct the response, and records the full exchange.
//
// The session identifier (e.g. "exp1-worker-i3") is carried on ctx by the norma
// harness via transcript.WithSessionID; reading it per-call is race-free even when
// planner and multiple workers share one Recorder instance.
func (r *Recorder) Stream(ctx context.Context, req llm.CompletionRequest) iter.Seq2[llm.StreamEvent, error] {
	// Body recording (the heavy debug trace: full request/response) is gated by the
	// llm_record setting. Lightweight usage metering always runs — it powers token
	// stats and must be complete even for interrupted/failed runs, so it is NOT
	// gated. Only body serialization + response accumulation are skipped when off.
	recordBodies := r.pg != nil && (r.enabled == nil || r.enabled())
	collectContext := ContextTelemetryEnabled()
	start := time.Now()
	session, taskID, worker, expID := r.attribution(ctx)
	spanCtx, span := observability.Default().StartSpan(ctx, "llm.stream", map[string]any{
		"model": r.model, "profile": r.prof, "worker": worker, "task_id": taskID,
	})
	if span != nil && spanCtx != nil {
		ctx = spanCtx
	}

	var ctxMetrics ContextMetrics
	if collectContext {
		ctxMetrics = MeasureContext(req)
	}

	// Serialize the request only when storing bodies (this is the expensive part).
	// Alongside it, attach a Capture so the HTTP transport can hand back the
	// untouched wire bodies — the normalized view below cannot reconstruct them
	// (tool schemas are dropped, tool_use blocks never reach this layer, and the
	// SSE framing is already decoded). See capture.go.
	reqBody := ""
	var capt *Capture
	if recordBodies {
		reqBody = r.serializeRequest(req)
		ctx, capt = NewCapture(ctx)
	}

	return func(yield func(llm.StreamEvent, error) bool) {
		var (
			trace      responseTrace
			usage      llm.Usage
			stopReason string
			complete   bool // message_stop was seen
		)

		finished := false
		finish := func(err error) {
			if finished {
				return
			}
			finished = true
			status := "ok"
			if err != nil {
				status = "error"
			}
			observability.Default().EndSpan(span, status, err)
			// Lightweight metering row — always written.
			r.recordUsage(ctx, taskID, expID, worker, usage, int(time.Since(start).Milliseconds()), status)
			// Context size telemetry (on by default) — independent of recordBodies.
			if collectContext {
				r.recordContext(taskID, worker, ctxMetrics, usage, status)
			}
			// Heavy trace row — only when body recording is on.
			if recordBodies {
				r.record(session, taskID, worker, reqBody, capt, start, &trace, usage, stopReason, err)
			}
		}
		defer func() { finish(ctx.Err()) }()

		for ev, err := range r.inner.Stream(ctx, req) {
			if err != nil {
				finish(err)
				if !yield(ev, err) {
					return
				}
				return
			}
			// Always track usage (cheap); accumulate text/thinking only for bodies.
			// message_start carries the input side (input + cache) and is added.
			// Since Norma v0.4.7 message_delta also echoes that input side next to the
			// output, so it is folded with llm.Usage.MergeEcho (max on echoed fields,
			// sum on output), as llm.Accumulator does; Add would count the input and
			// cache twice. An output-only delta folds the same either way.
			switch ev.Type {
			case llm.SETextDelta:
				if recordBodies {
					trace.answer.append(ev.Text)
				}
			case llm.SEThinkingDelta:
				if recordBodies {
					trace.thinking.append(ev.Text)
				}
			case llm.SEMessageStart:
				usage.Add(ev.Usage)
			case llm.SEMessageDelta:
				if ev.StopReason != "" {
					stopReason = ev.StopReason
				}
				usage.MergeEcho(ev.Usage)
			case llm.SEMessageStop:
				complete = true
			}
			if !yield(ev, err) {
				// The consumer stopped early. Decide the status here from what
				// is known, not later in the deferred finish: the call only
				// counts as "ok" if message_stop arrived and ctx is live.
				switch {
				case ctx.Err() != nil:
					finish(ctx.Err())
				case !complete:
					finish(errStreamAbandoned)
				default:
					finish(nil)
				}
				return
			}
		}

		// Responses sends a final delta with a stop reason and no message_stop.
		// A usage-only delta cannot confirm that the message ended.
		diagnostic := ctx.Err()
		if diagnostic == nil && !complete && stopReason == "" {
			diagnostic = errStreamUnconfirmed
		}
		reportStop(ctx, stopReason)
		finish(diagnostic)
	}
}

// Complete implements the atomic completion path while preserving the same
// usage metering, normalized body recording and raw wire capture as Stream.
func (r *Recorder) Complete(ctx context.Context, req llm.CompletionRequest) (llm.Message, string, llm.Usage, error) {
	recordBodies := r.pg != nil && (r.enabled == nil || r.enabled())
	collectContext := ContextTelemetryEnabled()
	start := time.Now()
	session, taskID, worker, expID := r.attribution(ctx)
	spanCtx, span := observability.Default().StartSpan(ctx, "llm.complete", map[string]any{
		"model": r.model, "profile": r.prof, "worker": worker, "task_id": taskID,
	})
	if span != nil && spanCtx != nil {
		ctx = spanCtx
	}

	var ctxMetrics ContextMetrics
	if collectContext {
		ctxMetrics = MeasureContext(req)
	}

	reqBody := ""
	var capt *Capture
	if recordBodies {
		reqBody = r.serializeRequest(req)
		ctx, capt = NewCapture(ctx)
	}

	msg, stopReason, usage, err := r.inner.Complete(ctx, req)
	status := "ok"
	if err != nil {
		status = "error"
	} else {
		reportStop(ctx, stopReason)
	}
	observability.Default().EndSpan(span, status, err)
	r.recordUsage(ctx, taskID, expID, worker, usage, int(time.Since(start).Milliseconds()), status)
	if collectContext {
		r.recordContext(taskID, worker, ctxMetrics, usage, status)
	}
	if recordBodies {
		var trace responseTrace
		trace.collect(msg)
		r.record(session, taskID, worker, reqBody, capt, start, &trace, usage, stopReason, err)
	}
	return msg, stopReason, usage, err
}

// recordUsage appends one lightweight metering row to llm_usage (no bodies). Skips
// zero-token calls with no model, which carry nothing worth metering. The ctx
// usage sink (if any) sees these calls even when no PostgreSQL recorder is set
// (r.pg == nil), so a budget also counts calls that are not persisted.
func (r *Recorder) recordUsage(ctx context.Context, taskID string, expID int64, worker string, usage llm.Usage, latencyMs int, status string) {
	if r.model == "" && usage.InputTokens == 0 && usage.OutputTokens == 0 &&
		usage.CacheReadTokens == 0 && usage.CacheWriteTokens == 0 {
		return
	}
	receipt, _ := ctx.Value(runReceiptKey{}).(runReceipt)
	var cost *int64
	if receipt.charge != nil {
		n := receipt.charge(r.prof, usage)
		cost = &n
	} else if sink, _ := ctx.Value(usageSinkContextKey{}).(func(llm.Usage)); sink != nil {
		sink(usage)
	}
	if r.pg == nil {
		return
	}
	err := r.pg.InsertLLMUsage(&db.LLMUsage{
		TaskID:         taskID,
		ExplorationID:  expID,
		ConversationID: ConversationIDFrom(ctx),
		Worker:         worker,
		Model:          r.model,
		ProfileName:    r.prof,
		LatencyMs:      latencyMs,
		InputTokens:    usage.InputTokens,
		OutputTokens:   usage.OutputTokens,
		CacheRead:      usage.CacheReadTokens,
		CacheWrite:     usage.CacheWriteTokens,
		Status:         status,
		CostMicros:     cost,
	})
	if err != nil {
		slog.Error("[llmusage] insert failed", "err", err)
		return
	}
	if receipt.task == taskID {
		switch worker {
		case "planner", "worker", "judge", "compactor":
			if cost != nil && receipt.storedCost != nil {
				receipt.storedCost(usage, *cost)
			} else if receipt.stored != nil {
				receipt.stored(usage)
			}
		}
	}
}

// record persists one LLM call to PostgreSQL before the provider stream returns.
// Keeping the write inside the owning task operation means task deletion can
// drain calls and then remove records without a late async insert recreating one.
func (r *Recorder) record(session, taskID, worker, reqBody string, capt *Capture, start time.Time, trace *responseTrace, usage llm.Usage, stopReason string, streamErr error) {
	latency := int(time.Since(start).Milliseconds())
	status := "ok"
	errMsg := ""
	if streamErr != nil {
		status = "error"
		errMsg = streamErr.Error()
	}

	// Build response body JSON.
	resp := map[string]any{
		"stop_reason": stopReason,
		"usage": map[string]int{
			"input_tokens":       usage.InputTokens,
			"output_tokens":      usage.OutputTokens,
			"cache_read_tokens":  usage.CacheReadTokens,
			"cache_write_tokens": usage.CacheWriteTokens,
		},
	}
	trace.describe(resp, capt)
	if streamErr == errStreamUnconfirmed {
		resp["stream_unconfirmed"] = true
	}
	var repaired []string
	rawRequest := traceWireText(capt.RawRequest(), "raw_request", &repaired)
	rawResponse := traceWireText(capt.RawResponse(), "raw_response", &repaired)
	// A provider error can include arbitrary response bytes. Repair only
	// the PostgreSQL TEXT mirror, preserving the original error for callers.
	errMsg = traceWireText(errMsg, "error", &repaired)
	if len(repaired) > 0 {
		resp["trace_repaired"] = repaired
	}
	respBody, _ := json.Marshal(resp)

	rec := &db.LLMRecord{
		SessionID:    session,
		TaskID:       taskID,
		Worker:       worker,
		Model:        r.model,
		ProfileName:  r.prof,
		LatencyMs:    latency,
		InputTokens:  usage.InputTokens,
		OutputTokens: usage.OutputTokens,
		CacheRead:    usage.CacheReadTokens,
		CacheWrite:   usage.CacheWriteTokens,
		Status:       status,
		Error:        errMsg,
		RequestBody:  reqBody,
		ResponseBody: string(respBody),
		// Raw wire bodies; empty when the transport did not fill the Capture
		// (e.g. a provider dialing through a client without the capture hook, or
		// a call that failed before any HTTP request went out).
		RawRequest:  rawRequest,
		RawResponse: rawResponse,
	}

	if err := r.pg.InsertLLMRecord(rec); err != nil {
		slog.Error("[llmrec] insert failed", "err", err)
	}
}

// serializeRequest builds a JSON representation of the completion request.
func (r *Recorder) serializeRequest(req llm.CompletionRequest) string {
	m := map[string]any{
		"system":     req.System,
		"messages":   req.Messages,
		"max_tokens": req.MaxTokens,
	}
	// Record the thinking params actually sent on this call. type takes the effective
	// value: the per-request override req.Thinking wins over the config-level
	// thinkingType (matching norma buildBody's decision — e.g. compaction summaries
	// force disabled); effort has no per-request override, so the config value is
	// used directly. When both are empty, no thinking field is written.
	effType := r.thinkingType
	if req.Thinking != "" {
		effType = req.Thinking
	}
	if effType != "" || r.reasoningEffort != "" {
		m["thinking"] = map[string]string{"type": effType, "effort": r.reasoningEffort}
	}
	if len(req.Tools) > 0 {
		// Store tool names only (full schemas are huge).
		names := make([]string, len(req.Tools))
		for i, t := range req.Tools {
			names[i] = t.Name
		}
		m["tools"] = names
		m["tools_count"] = len(req.Tools)
	}
	if req.Temperature != nil {
		m["temperature"] = *req.Temperature
	}
	if len(req.Stop) > 0 {
		m["stop"] = req.Stop
	}
	b, _ := json.Marshal(m)
	return string(b)
}
