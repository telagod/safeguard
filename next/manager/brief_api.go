package manager

import (
	"context"
	"encoding/json"

	"github.com/telagod/safeguard/kernel/llm"
	briefpkg "github.com/telagod/safeguard/next/brief"
	"github.com/telagod/safeguard/next/llmcfg"
	"github.com/telagod/safeguard/next/models"
	"github.com/telagod/safeguard/next/store"
)

// BriefRefiner returns the shared brief refiner (lazy-init).
func (m *Manager) BriefRefiner() *briefpkg.Refiner {
	m.briefMu.Lock()
	defer m.briefMu.Unlock()
	if m.briefRef == nil {
		m.briefRef = briefpkg.NewRefiner(m.store)
	}
	return m.briefRef
}

// BriefFor returns a structured briefing card for a run (cached LLM polish when ready).
func (m *Manager) BriefFor(ctx context.Context, r *store.Run) *briefpkg.Card {
	c, _ := m.BriefRefiner().Get(ctx, r.ID, r.Objective, r.Target, m.refineBriefWithLLM)
	return &c
}

// BriefMap converts brief.Card into store.BriefCardData for Run JSON embedding.
func BriefMap(c *briefpkg.Card) *store.BriefCardData {
	if c == nil {
		return nil
	}
	return &store.BriefCardData{
		Headline: c.Headline, Summary: c.Summary, TargetHint: c.TargetHint,
		Goals: nonNilStr(c.Goals), KnownFacts: nonNilStr(c.KnownFacts),
		Constraints: nonNilStr(c.Constraints), Skills: nonNilStr(c.Skills), Raw: c.Raw,
	}
}

func nonNilStr(s []string) []string {
	if s == nil {
		return []string{}
	}
	return s
}

func (m *Manager) refineBriefWithLLM(ctx context.Context, rawObj string) (briefpkg.Card, string, error) {
	// Prefer default enabled model for fast summarization.
	mc, err := m.models.Resolve(ctx, 0)
	if err != nil {
		return briefpkg.Card{}, "", err
	}
	prov, modelName, err := m.resolveSummaryProvider(ctx, mc)
	if err != nil {
		return briefpkg.Card{}, "", err
	}
	return briefpkg.CallLLMForCard(ctx, prov, modelName, rawObj)
}

func (m *Manager) resolveSummaryProvider(ctx context.Context, mc *models.Config) (llm.Provider, string, error) {
	// Formatting tasks should hit the default model directly (or its fallback chain on error)
	// rather than competing in llmpool's heavy concurrent-run cooldown/queue. Try direct first.
	direct, derr := llmcfg.BuildProvider(m.guard, mc)
	if derr == nil {
		return direct, mc.Model, nil
	}
	st := m.settings.Current(ctx)
	prov := llmcfg.BuildForRun(m.guard, llmcfg.ResolverAdapter{M: m.models}, m.usageSink, m.health,
		st.LLMPool.Enabled, st.LLMPool.BindFallback, llmcfg.GlobalRulesFromPolicy(m.retryPolicy()), mc.ID, nil)
	return prov, mc.Model, nil
}

// BriefJSONString helper for tests.
func BriefJSONString(c briefpkg.Card) string { b, _ := json.Marshal(c); return string(b) }
