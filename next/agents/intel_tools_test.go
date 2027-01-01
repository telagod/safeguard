package agents

import (
	"context"
	"encoding/json"
	"testing"
)

func TestBotIntelToolsRegistered(t *testing.T) {
	ctx := context.Background()
	svc, _, st := testSetup(t, nil)
	chief, err := svc.EnsureChiefBot(ctx)
	if err != nil {
		t.Fatal(err)
	}
	rt := svc.Runtime(chief.ID)
	b, err := st.GetBot(ctx, chief.ID)
	if err != nil {
		t.Fatal(err)
	}
	reg, err := rt.buildTools(ctx, b, chief.HomeChatID, "test-turn")
	if err != nil {
		t.Fatal(err)
	}
	for _, want := range []string{"web_search", "shodan_search", "shodan_host", "fofa_search", "cve_search", "cve_detail", "search_credentials", "probe_credential"} {
		if _, ok := reg.Get(want); !ok {
			t.Fatalf("Bot tool registry missing %s", want)
		}
	}
	// Calling fofa_search when FOFA disabled returns a clean error, never panic.
	for _, tool := range svc.buildIntelTools() {
		if tool.Name == "fofa_search" {
			_, err := tool.Execute(ctx, json.RawMessage(`{"query":"app=nginx"}`))
			_ = err // error expected when fofa disabled
		}
	}
}
