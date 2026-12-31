package brief

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"fmt"
	"os"
	"strings"
	"sync"
	"time"

	"github.com/telagod/safeguard/kernel/llm"
)

// Cache is the minimal persistence surface needed for brief caching (implemented by store.Store).
type Cache interface {
	GetSetting(ctx context.Context, key string) ([]byte, string, bool, error)
	SetSetting(ctx context.Context, key string, value any, enc string) error
}

type cachedBrief struct {
	Hash    string    `json:"hash"`
	Card    Card      `json:"card"`
	Model   string    `json:"model"`
	FromLLM bool      `json:"from_llm"`
	At      time.Time `json:"at"`
}

func hashText(s string) string {
	h := sha256.Sum256([]byte(s))
	return hex.EncodeToString(h[:8])
}

// Refiner turns raw objectives into structured Cards using deterministic parsing
// immediately and LLM polishing asynchronously (cached per objective hash).
type Refiner struct {
	cache    Cache
	mu       sync.Mutex
	inflight map[string]bool
}

func NewRefiner(cache Cache) *Refiner { return &Refiner{cache: cache, inflight: map[string]bool{}} }

// Get returns a polished Card if already cached and matching the current objective;
// otherwise returns an immediate deterministic Card and kicks a background LLM refinement.
func (r *Refiner) Get(ctx context.Context, runID, objective, target string, refineFn func(context.Context, string) (Card, string, error)) (Card, bool) {
	if strings.TrimSpace(objective) == "" || r.cache == nil {
		return FromText(objective, target), false
	}
	key := "run_brief_v1:" + runID
	var raw []byte
	var found bool
	if b, _, f, err := r.cache.GetSetting(ctx, key); err == nil && f && len(b) > 0 {
		raw, found = b, true
	}
	return r.Resolve(ctx, runID, objective, target, raw, found, refineFn)
}

// Resolve is the cache-decision half of Get, accepting a pre-fetched cached
// value (so batch callers can fetch all cached briefs in one query).
func (r *Refiner) Resolve(_ context.Context, runID, objective, target string, raw []byte, found bool, refineFn func(context.Context, string) (Card, string, error)) (Card, bool) {
	base := FromText(objective, target)
	if strings.TrimSpace(objective) == "" || r.cache == nil {
		return base, false
	}
	h := hashText(objective)
	key := "run_brief_v1:" + runID
	if found && len(raw) > 0 {
		var cb cachedBrief
		if json.Unmarshal(raw, &cb) == nil {
			// Refresh raw field dynamically so latest text is always exact.
			cb.Card.Raw = strings.TrimSpace(objective)
			if cb.FromLLM && cb.Hash == h {
				return sanitizeCard(cb.Card), true
			}
		}
	}
	if refineFn != nil {
		r.mu.Lock()
		busy := r.inflight[key]
		if !busy {
			r.inflight[key] = true
		}
		r.mu.Unlock()
		if !busy {
			go func() {
				defer func() {
					r.mu.Lock()
					delete(r.inflight, key)
					r.mu.Unlock()
				}()
				r.refineAsync(runID, key, h, objective, target, refineFn)
			}()
		}
	}
	return base, false
}

func (r *Refiner) refineAsync(runID, key, h, objective, target string, refineFn func(context.Context, string) (Card, string, error)) {
	ctx, cancel := context.WithTimeout(context.Background(), 90*time.Second)
	defer cancel()
	card, model, err := refineFn(ctx, objective)
	if err != nil || (strings.TrimSpace(card.Headline) == "" && len(card.Goals) == 0) {
		// Do not cache failures; deterministic fallback stays shown. Log for diagnostics.
		fmt.Fprintf(os.Stderr, "[safeguard-next] brief LLM refine failed for run %s: err=%v headline_empty=%v\n", runID, err, strings.TrimSpace(card.Headline) == "")
		return
	}
	card = sanitizeCard(card)
	card.Raw = strings.TrimSpace(objective)
	if card.TargetHint == "" {
		card.TargetHint = FromText(objective, target).TargetHint
	}
	_ = mergeSlicesFromFallback(&card, FromText(objective, target))
	// NOTE: store.SetSetting marshals its `value` argument itself; pass the struct directly
	// (passing []byte here double-encodes into a base64 JSON string and breaks unmarshaling).
	_ = r.cache.SetSetting(context.Background(), key, cachedBrief{Hash: h, Card: card, Model: model, FromLLM: true, At: time.Now().UTC()}, "")
}

func mergeSlicesFromFallback(c *Card, base Card) error {
	if len(c.Skills) == 0 {
		c.Skills = base.Skills
	}
	if c.TargetHint == "" {
		c.TargetHint = base.TargetHint
	}
	return nil
}

func sanitizeCard(c Card) Card {
	out := Card{
		Headline:    strings.TrimSpace(c.Headline),
		Summary:     strings.TrimSpace(c.Summary),
		TargetHint:  strings.TrimSpace(c.TargetHint),
		Goals:       filterClean(c.Goals, 8, 240),
		KnownFacts:  filterClean(c.KnownFacts, 10, 260),
		Constraints: filterClean(c.Constraints, 8, 220),
		Skills:      filterClean(c.Skills, 10, 60),
		Raw:         c.Raw,
	}
	if out.Headline == "" {
		out.Headline = firstNonEmpty(out.Goals)
	}
	out.Headline = clipRunes(out.Headline, 70)
	return out
}

func filterClean(in []string, max int, maxRunes int) []string {
	out := []string{}
	seen := map[string]bool{}
	for _, s := range in {
		s = strings.TrimSpace(s)
		s = strings.TrimLeft(s, "-•·1234567890) ")
		s = strings.TrimSpace(s)
		if len([]rune(s)) < 4 || IsStaleFact(s) || seen[s] {
			continue
		}
		seen[s] = true
		out = append(out, clipRunes(s, maxRunes))
		if len(out) >= max {
			break
		}
	}
	return out
}

func firstNonEmpty(in []string) string {
	if len(in) > 0 {
		return in[0]
	}
	return ""
}

// CallLLMForCard invokes the provided llm.Provider once to produce a clean JSON briefing.
func CallLLMForCard(ctx context.Context, prov llm.Provider, model, rawObjective string) (Card, string, error) {
	sys := `你是一个任务简报结构化提炼器。把一段由 Bot 拼接的冗长任务目标（objective）提炼为清晰、专业、人类易读的中文 JSON 简报。
严格只输出一个 JSON 对象，不要输出 markdown 代码块包裹或多余说明。JSON 结构：
{
  "headline": "一句话说清本任务到底要做什么（不超过 50 字，不要写『线A』『替代run』等内部代号）",
  "summary": "2 句话以内交代任务背景与当前目标定位（不要堆正则或文件列表）",
  "target_hint": "真正的核心目标（具体的 IP:端口 / 域名 / 组件+版本，若原文只是宽泛 github.com 而正文指向具体资产或产品，填正文那个）",
  "goals": ["3-6 条具体要做的事或验证目标，每条一句完整中文"],
  "known_facts": ["关键已知事实/已有情报（最多 5 条，每条 80 字以内；剔除过时错误情报，例如说沙箱没有 orch-platform/orch-intel 的说法是错误的不要保留）"],
  "constraints": ["明确的范围或安全硬约束（如『APK 不超过 12 个』『只做静态审计』），最多 5 条"],
  "skills": ["原文明确要求阅读的 skill 名"]
}
注意：
1. 剔除正则表达式长串细节、冗长的 APK 文件名清单，将其概括成一句（例如『按正则扫描 APK 内 Gemini/Vertex 密钥模式』）。
2. 绝不编造原文没有的事实。`
	req := llm.Request{
		Model:        model,
		System:       sys,
		Messages:     []llm.Message{llm.NewTextMessage(llm.RoleUser, clipRunes(rawObjective, 9000))},
		MaxTokens:    4096,
		ThinkingType: "disabled",
	}
	var b strings.Builder
	for ev, err := range prov.Stream(ctx, req) {
		if err != nil {
			return Card{}, "", err
		}
		if ev.Kind == llm.EventTextDelta {
			b.WriteString(ev.Text)
		}
	}
	txt := strings.TrimSpace(b.String())
	// Strip ```json fences if model wrapped despite instruction.
	if strings.HasPrefix(txt, "```") {
		if i := strings.IndexByte(txt, '\n'); i >= 0 {
			txt = txt[i+1:]
		}
		if j := strings.LastIndex(txt, "```"); j >= 0 {
			txt = txt[:j]
		}
		txt = strings.TrimSpace(txt)
	}
	// Extract first { ... last } if surrounding prose present.
	if s := strings.IndexByte(txt, '{'); s >= 0 {
		if e := strings.LastIndexByte(txt, '}'); e > s {
			txt = txt[s : e+1]
		}
	}
	var c Card
	if err := json.Unmarshal([]byte(txt), &c); err != nil {
		return Card{}, "", err
	}
	return c, model, nil
}
