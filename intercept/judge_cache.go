package intercept

import (
	"context"
	"crypto/sha256"
	"encoding/json"
	"slices"
	"strings"
	"sync"
	"time"
)

const (
	judgeCacheTTL        = 10 * time.Minute
	judgeCacheMaxEntries = 512
	judgeCacheMaxInput   = 32 << 10
	judgeCacheMaxMessage = 8 << 10
)

type judgeAllowKey [sha256.Size]byte

type judgeCacheEntry struct {
	dec       Decision
	expiresAt time.Time
}

// An allow belongs to one exact review and execution context. Store neither
// the input nor the unhashed key. Every hit attaches its own current input.
type judgeAllowCache struct {
	mu      sync.Mutex
	entries map[judgeAllowKey]judgeCacheEntry
}

// InvalidateJudgeCache atomically retires a provider's cache. An in-flight
// review holds the old pointer, so it cannot repopulate the new generation.
func (i *Interceptor) InvalidateJudgeCache() {
	i.mu.Lock()
	i.invalidateJudgeCacheLocked()
	i.mu.Unlock()
}

func (i *Interceptor) invalidateJudgeCacheLocked() {
	i.judgeGeneration++
	i.judgeCache = &judgeAllowCache{}
}

// JudgeGeneration changes on reviewer replacement, settings updates and
// rule invalidation. A review already in flight must use its original policy.
func (i *Interceptor) JudgeGeneration() uint64 {
	i.mu.RLock()
	defer i.mu.RUnlock()
	return i.judgeGeneration
}

func (c *judgeAllowCache) get(key judgeAllowKey, now time.Time) (Decision, bool) {
	c.mu.Lock()
	defer c.mu.Unlock()
	ent, ok := c.entries[key]
	if !ok {
		return Decision{}, false
	}
	if !now.Before(ent.expiresAt) {
		delete(c.entries, key)
		return Decision{}, false
	}
	ent.dec.JudgeAnswers = slices.Clone(ent.dec.JudgeAnswers)
	return ent.dec, true
}

func (c *judgeAllowCache) put(ctx context.Context, key judgeAllowKey, dec Decision, now time.Time) {
	if dec.Action != "allow" || dec.ModelFallback || len(dec.Message) > judgeCacheMaxMessage {
		return
	}
	dec.JudgeAnswers = slices.Clone(dec.JudgeAnswers)
	dec.ModelInput = nil
	dec.Message = strings.TrimSpace(dec.Message) + " [cached]"
	dec.RuleID = 0

	c.mu.Lock()
	defer c.mu.Unlock()
	// Cancellation may arrive while another reviewer owns the cache lock.
	if ctx.Err() != nil {
		return
	}
	if c.entries == nil {
		c.entries = make(map[judgeAllowKey]judgeCacheEntry)
	}
	// The earliest expiration is also the oldest insertion. Only scan on
	// capacity pressure. Reads never extend the original deadline.
	if _, exists := c.entries[key]; !exists && len(c.entries) >= judgeCacheMaxEntries {
		var oldest judgeAllowKey
		var expires time.Time
		for k, ent := range c.entries {
			if expires.IsZero() || ent.expiresAt.Before(expires) {
				oldest, expires = k, ent.expiresAt
			}
		}
		delete(c.entries, oldest)
	}
	c.entries[key] = judgeCacheEntry{dec: dec, expiresAt: now.Add(judgeCacheTTL)}
}

// modelInput is the serialized request, not a projection of tool parameters.
// Keep query strings, whitespace inside strings, integer precision and object
// member order. Do not cache ambiguous or unscoped reviews.
func judgeCacheKey(ctx context.Context, cfg JudgeConfig, input ReviewInput, modelInput []byte) (judgeAllowKey, bool) {
	scope, _ := TargetScopeFromContext(ctx)
	task, worker := taskInfoFromCtx(ctx)
	actor, _ := StatefulActorFromContext(ctx)
	conv := ConvIDFromContext(ctx)
	if len(modelInput) == 0 || len(modelInput) > judgeCacheMaxInput ||
		(input.Background != nil && input.Background.Truncated) ||
		(input.OperatorPolicy != nil && input.OperatorPolicy.Truncated) ||
		(scope.TaskID == "" && task == "" && scope.ConversationID <= 0 && conv <= 0) ||
		(task != "" && scope.TaskID != "" && task != scope.TaskID) ||
		(actor.TaskID != "" && ((task != "" && task != actor.TaskID) || (scope.TaskID != "" && scope.TaskID != actor.TaskID))) ||
		(conv != 0 && scope.ConversationID != 0 && conv != scope.ConversationID) {
		return judgeAllowKey{}, false
	}
	key, err := json.Marshal(struct {
		Config                          JudgeConfig
		ScopeTask, Task, Worker         string
		Actor                           StatefulActor
		ScopeConversation, Conversation int64
		RuntimeEgress                   bool
		Input                           json.RawMessage
	}{cfg, scope.TaskID, task, worker, actor, scope.ConversationID, conv, IsRuntimeEgress(ctx), modelInput})
	return sha256.Sum256(key), err == nil
}
