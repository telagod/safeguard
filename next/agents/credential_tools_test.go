package agents

import (
	"context"
	"encoding/json"
	"strings"
	"testing"

	"github.com/telagod/safeguard/next/store"
)

func TestBotCredentialToolsSearchPlaintextAndProbe(t *testing.T) {
	svc, _, st := testSetup(t, nil)
	ctx := context.Background()
	chief, err := svc.EnsureChiefBot(ctx)
	if err != nil {
		t.Fatal(err)
	}
	// Expert bots must also keep the credential tools.
	expert, err := svc.CreateBotForOperator(ctx, CreateBotInput{Name: "credbot", Title: "凭据 Bot", RoleTemplate: "custom"})
	if err != nil {
		t.Fatal(err)
	}
	// Seed a credential directly through the vault (manual source bypasses auto filter).
	v := svc.mgr.CredVault()
	if v == nil {
		t.Fatal("credential vault not initialized")
	}
	secret := "ghp_ABCDEFGHIJKLMNOPQRSTUVWXYZabcdefghij"
	cred, err := v.Ingest(ctx, &store.Credential{Secret: secret, SourceKind: "manual", Provider: "github"})
	if err != nil {
		t.Fatal(err)
	}
	rt := svc.Runtime(chief.ID)
	b, _ := st.GetBot(ctx, chief.ID)
	reg, err := rt.buildTools(ctx, b, chief.HomeChatID, "t-cred")
	if err != nil {
		t.Fatal(err)
	}
	for _, name := range []string{"search_credentials", "probe_credential"} {
		if _, ok := reg.Get(name); !ok {
			t.Fatalf("chief bot missing tool %s", name)
		}
	}
	ereg, err := svc.Runtime(expert.ID).buildTools(ctx, expert, expert.HomeChatID, "t-cred-exp")
	if err != nil {
		t.Fatal(err)
	}
	for _, name := range []string{"search_credentials", "probe_credential"} {
		if _, ok := ereg.Get(name); !ok {
			t.Fatalf("expert bot missing credential tool %s", name)
		}
	}
	// search_credentials by plaintext substring returns the full secret + group.
	tool, _ := reg.Get("search_credentials")
	out, err := tool.Execute(ctx, json.RawMessage(`{"q":"ABCDEFGHIJKLMNOPQRSTUVWXYZ"}`))
	if err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(out, secret) {
		t.Fatalf("search_credentials must return full plaintext secret, got: %s", out)
	}
	if !strings.Contains(out, `"total":1`) {
		t.Fatalf("expected total=1, got: %s", out)
	}
	// probe_credential against a compliance-blocked mainland host must short-circuit
	// (proxy_blocked) without any network call.
	pcred, err := v.Ingest(ctx, &store.Credential{Secret: "sk-test-forbidden-host-1234567890", BaseURL: "https://api.example.cn/v1", SourceKind: "manual"})
	if err != nil {
		t.Fatal(err)
	}
	// Make sure the row's BaseURL is actually stored (Ingest takes BaseURL as-is).
	_ = st.UpdateCredentialHints(ctx, pcred.ID, "", "")
	ptool, _ := reg.Get("probe_credential")
	pout, err := ptool.Execute(ctx, json.RawMessage(`{"id":`+itoa64(pcred.ID)+`}`))
	if err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(pout, "proxy_blocked") {
		t.Fatalf("expected proxy_blocked for .cn host, got: %s", pout)
	}
	_ = cred
}

func itoa64(n int64) string {
	return strings.TrimSpace(json.Number(jsonInt(n)).String())
}

func jsonInt(n int64) string {
	b, _ := json.Marshal(n)
	return string(b)
}
