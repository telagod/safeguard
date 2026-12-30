package brief

import (
	"context"
	"encoding/json"
	"testing"
	"time"
)

type mockCache struct{ m map[string][]byte }
func (m *mockCache) GetSetting(ctx context.Context, k string) ([]byte, string, bool, error) {
	b, ok := m.m[k]
	return b, "", ok, nil
}
func (m *mockCache) SetSetting(ctx context.Context, k string, v any, enc string) error {
	// Mirror store.SetSetting: it marshals v itself.
	b, _ := json.Marshal(v)
	m.m[k] = b
	return nil
}

func TestRefinerCacheRoundTripAndBackgroundLLM(t *testing.T) {
	mc := &mockCache{m: map[string][]byte{}}
	r := NewRefiner(mc)
	obj := "对 LiteLLM 1.40.0 实例验证已知 CVE。先读并遵循 ../skills-ro/cve-chain-exploit/SKILL.md。只做静态只读验证，APK 总数 ≤12。"
	calls := 0
	fn := func(ctx context.Context, raw string) (Card, string, error) {
		calls++
		return Card{Headline: "LLM 精炼标题：LiteLLM 1.40.0 已知 CVE 静态验证", Summary: "背景说明两句", Goals: []string{"确认版本", "核对 CVE 列表"}}, "mock-model", nil
	}
	// First call: background triggered asynchronously.
	r.Get(context.Background(), "r1", obj, "188.1.1.1:4000", fn)
	// Wait for background write
	for i := 0; i < 100; i++ {
		if raw, _, ok, _ := mc.GetSetting(context.Background(), "run_brief_v1:r1"); ok {
			var cb cachedBrief
			if json.Unmarshal(raw, &cb) == nil && cb.FromLLM {
				break
			}
		}
		// busy spin tiny via channel-less loop avoided: use timer
		time.Sleep(20 * time.Millisecond)
	}
	c2, fromLLM := r.Get(context.Background(), "r1", obj, "188.1.1.1:4000", fn)
	if !fromLLM || c2.Headline != "LLM 精炼标题：LiteLLM 1.40.0 已知 CVE 静态验证" {
		t.Fatalf("expected cached LLM brief on 2nd read, got fromLLM=%v card=%+v (raw stored: %s)", fromLLM, c2, mc.m["run_brief_v1:r1"])
	}
}
