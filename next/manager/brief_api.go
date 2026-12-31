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

// BriefsForBatch resolves brief cards for a page of runs with ONE batched
// v2_settings query instead of N sequential GetSetting round-trips.
func (m *Manager) BriefsForBatch(ctx context.Context, runs []*store.Run) map[string]*briefpkg.Card {
	out := make(map[string]*briefpkg.Card, len(runs))
	if m.store == nil || len(runs) == 0 {
		return out
	}
	keys := make([]string, 0, len(runs))
	for _, r := range runs {
		if r != nil {
			keys = append(keys, "run_brief_v1:"+r.ID)
		}
	}
	raws, err := m.store.GetSettingsValues(ctx, keys)
	if err != nil {
		raws = map[string][]byte{}
	}
	ref := m.BriefRefiner()
	for _, r := range runs {
		if r == nil {
			continue
		}
		raw, found := raws["run_brief_v1:"+r.ID]
		c, _ := ref.Resolve(ctx, r.ID, r.Objective, r.Target, raw, found, m.refineBriefWithLLM)
		card := c
		out[r.ID] = &card
	}
	return out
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
