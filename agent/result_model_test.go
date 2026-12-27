package agent

import (
	"encoding/json"
	"strings"
	"testing"

	"github.com/telagod/safeguard/db"
	"github.com/telagod/safeguard/verifier"
)

func TestReportFindingSchemaResultsFields(t *testing.T) {
	schema := NewToolSet(nil, "").addFinding().InputSchema()
	props, _ := schema["properties"].(map[string]any)
	for _, name := range []string{"kind", "provider", "secret", "resource", "privilege", "data_type", "scope"} {
		p, ok := props[name].(map[string]any)
		if !ok {
			t.Fatalf("report_finding schema missing %s", name)
		}
		if p["type"] != "string" {
			t.Fatalf("%s type = %v, want string", name, p["type"])
		}
	}
	kind, _ := props["kind"].(map[string]any)
	enumRaw, _ := json.Marshal(kind["enum"])
	for _, want := range []string{"credential", "access", "data", "vulnerability"} {
		if !strings.Contains(string(enumRaw), `"`+want+`"`) {
			t.Fatalf("kind enum missing %s: %s", want, enumRaw)
		}
	}
	desc := NewToolSet(nil, "").addFinding().Description()
	for _, want := range []string{"credential|access|data|vulnerability", "ONCE per kind", "duplicate report returns the existing"} {
		if !strings.Contains(desc, want) {
			t.Fatalf("report_finding description missing %q: %s", want, desc)
		}
	}
}

func TestClassifyResultValidationAndKeys(t *testing.T) {
	if _, err := classifyResult(db.RecordFindingInput{}, resultReportFields{Kind: "bogus"}); err != db.ErrInvalidResultKind {
		t.Fatalf("bogus kind err = %v, want ErrInvalidResultKind", err)
	}

	// Credential key comes from an explicit secret, provider from explicit or classification.
	cred, err := classifyResult(db.RecordFindingInput{
		VulnClass: "credential_exposure", Summary: "live key found",
	}, resultReportFields{Kind: "credential", Provider: "openai", Secret: "sk-proj-K9mP4qR8wX2vN7bZ5cY1nT6hJ3fD0sG"})
	if err != nil {
		t.Fatal(err)
	}
	wantCredKey := "cred:" + verifier.SecretSHA16("sk-proj-K9mP4qR8wX2vN7bZ5cY1nT6hJ3fD0sG")
	if cred.Kind != db.ResultKindCredential || cred.Key != wantCredKey {
		t.Fatalf("credential cls = %+v, want key %s", cred, wantCredKey)
	}
	if cred.Meta["provider"] != "openai" || cred.Meta["secret_sha16"] == "" {
		t.Fatalf("credential meta = %+v", cred.Meta)
	}

	// Credential secret can be extracted from evidence when `secret` is omitted.
	extracted, err := classifyResult(db.RecordFindingInput{
		Evidence: "curl -H 'Authorization: Bearer sk-proj-K9mP4qR8wX2vN7bZ5cY1nT6hJ3fD0sG' https://api.openai.com/v1/models 200",
	}, resultReportFields{Kind: "credential"})
	if err != nil {
		t.Fatal(err)
	}
	if extracted.Key != cred.Key {
		t.Fatalf("extracted key %q != explicit key %q", extracted.Key, cred.Key)
	}

	// Same secret in different findings yields the same key.
	again, err := classifyResult(db.RecordFindingInput{Name: "reworded"}, resultReportFields{Kind: "credential", Secret: "sk-proj-K9mP4qR8wX2vN7bZ5cY1nT6hJ3fD0sG"})
	if err != nil {
		t.Fatal(err)
	}
	if again.Key != cred.Key {
		t.Fatalf("same secret key drift: %q vs %q", again.Key, cred.Key)
	}

	// Access key uses asset ids when present, otherwise normalized host+path.
	acc1, err := classifyResult(db.RecordFindingInput{AssetIDs: []int64{7, 3}, Summary: "admin console exposed"},
		resultReportFields{Kind: "access", Resource: "https://admin.example.test/console/", Privilege: "admin"})
	if err != nil {
		t.Fatal(err)
	}
	if !strings.HasPrefix(acc1.Key, "access:") || acc1.Meta["target"] != "https://admin.example.test/console/" || acc1.Meta["privilege"] != "admin" {
		t.Fatalf("access cls = %+v", acc1)
	}
	acc2, err := classifyResult(db.RecordFindingInput{Summary: "https://ADMIN.example.test/console?x=1 re-verified"},
		resultReportFields{Kind: "access", Resource: "https://ADMIN.example.test/console?x=1", Privilege: "admin"})
	if err != nil {
		t.Fatal(err)
	}
	if !strings.HasPrefix(acc2.Key, "access:") {
		t.Fatalf("access target key = %q", acc2.Key)
	}
	// Same normalized resource without asset ids dedups across wording.
	acc3, err := classifyResult(db.RecordFindingInput{Summary: "https://admin.example.test/console/"},
		resultReportFields{Kind: "access", Resource: "https://admin.example.test/console/"})
	if err != nil {
		t.Fatal(err)
	}
	if acc2.Key != acc3.Key {
		t.Fatalf("normalized access key drift: %q vs %q", acc2.Key, acc3.Key)
	}

	// Data key includes data_type: different types on the same target are distinct.
	d1, err := classifyResult(db.RecordFindingInput{AssetIDs: []int64{9}},
		resultReportFields{Kind: "data", Resource: "https://api.example.test/orders", DataType: "orders", Scope: "all tenants"})
	if err != nil {
		t.Fatal(err)
	}
	d2, err := classifyResult(db.RecordFindingInput{AssetIDs: []int64{9}},
		resultReportFields{Kind: "data", Resource: "https://api.example.test/orders", DataType: "invoices"})
	if err != nil {
		t.Fatal(err)
	}
	if !strings.HasPrefix(d1.Key, "data:") || d1.Key == d2.Key {
		t.Fatalf("data keys must be distinct per data_type: %q / %q", d1.Key, d2.Key)
	}
	if d1.Meta["data_type"] != "orders" || d1.Meta["scope"] != "all tenants" {
		t.Fatalf("data meta = %+v", d1.Meta)
	}

	// Vulnerability key reuses FindingFingerprint.
	vulnIn := db.RecordFindingInput{
		VulnClass: "sqli", Name: "SQLi", Summary: "GET https://app.example.test/api/search?q=1 injectable", AssetIDs: []int64{4},
	}
	v, err := classifyResult(vulnIn, resultReportFields{Kind: "vulnerability"})
	if err != nil {
		t.Fatal(err)
	}
	if v.Key != FindingFingerprint(vulnIn) || !strings.HasPrefix(v.Key, "fp:") {
		t.Fatalf("vulnerability key = %q, want fingerprint %q", v.Key, FindingFingerprint(vulnIn))
	}

	// Fallback keys are empty (finding:<id> assigned after insert).
	fallback, err := classifyResult(db.RecordFindingInput{Summary: "generic"},
		resultReportFields{Kind: "access"})
	if err != nil {
		t.Fatal(err)
	}
	if fallback.Key != "" {
		t.Fatalf("fallback key = %q, want empty", fallback.Key)
	}

	// Omitted kind derives from taxonomy or extracted secret.
	derived, err := classifyResult(db.RecordFindingInput{VulnClass: "sqli"}, resultReportFields{})
	if err != nil || derived.Kind != db.ResultKindVulnerability {
		t.Fatalf("derived kind = %+v err=%v, want vulnerability", derived, err)
	}
	secretDerived, err := classifyResult(db.RecordFindingInput{Evidence: "key sk-proj-K9mP4qR8wX2vN7bZ5cY1nT6hJ3fD0sG"}, resultReportFields{})
	if err != nil || secretDerived.Kind != db.ResultKindCredential {
		t.Fatalf("secret-derived kind = %+v err=%v, want credential", secretDerived, err)
	}
}

// PG: reporting the same credential twice must not create a second finding row.
func TestReportFindingDuplicateCredentialDoesNotCreateSecondRow(t *testing.T) {
	d := testDB(t)
	t.Cleanup(func() { _ = d.Close() })
	task, err := d.CreateTaskWithOptions("result dedup credential", "verify result dedup", db.TaskCreateOptions{})
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() {
		_, _ = d.DeleteFindingsByTask(task.ID)
		_ = d.DeleteTask(task.ID)
	})
	ts := NewToolSet(d.Exploration(task.ExplorationID), "worker-1")
	ts.SetTaskID(task.ID)

	const key = "sk-proj-K9mP4qR8wX2vN7bZ5cY1nT6hJ3fD0sG"
	first := `{"kind":"credential","provider":"openai","secret":"` + key + `","vulnclass":"ai_key_leak","severity":"high","name":"Exposed OpenAI key","summary":"API key leaked in JS bundle","evidence":"const KEY=` + key + `"}`
	res := callGuardTool(t, ts.addFinding(), first)
	if res.IsError {
		t.Fatalf("first credential report failed: %s", res.Flatten())
	}
	nodes := findingNodes(t, ts)
	if len(nodes) != 1 {
		t.Fatalf("findings after first credential report = %d, want 1", len(nodes))
	}
	origFID, origNID := nodes[0].FindingID, nodes[0].ID
	f, err := d.GetFinding(origFID)
	if err != nil || f == nil {
		t.Fatalf("GetFinding: %v %v", f, err)
	}
	var resultKind, resultKey string
	if err := d.QueryRow(`SELECT result_kind, result_key FROM findings WHERE id=$1`, origFID).Scan(&resultKind, &resultKey); err != nil {
		t.Fatal(err)
	}
	if resultKind != db.ResultKindCredential || resultKey != "cred:"+verifier.SecretSHA16(key) {
		t.Fatalf("stored result kind/key = %q / %q", resultKind, resultKey)
	}

	// Second report with a reworded summary and the same secret returns the
	// existing ids and does not insert a row.
	second := `{"kind":"credential","provider":"openai","secret":"` + key + `","vulnclass":"ai_key_leak","severity":"high","name":"Re-verified OpenAI credential","summary":"Confirmed again: leaked key works","evidence":"GET https://cdn.example.test/bundle.js contains ` + key + `"}`
	res = callGuardTool(t, ts.addFinding(), second)
	if res.IsError {
		t.Fatalf("second credential report returned error: %s", res.Flatten())
	}
	text := res.Flatten()
	if !strings.Contains(text, "duplicate_not_registered") || !strings.Contains(text, `"dedup_source":"result_key"`) {
		t.Fatalf("expected result_key duplicate suppression, got: %s", text)
	}
	var ans struct {
		DuplicateOfFindingID int64  `json:"duplicate_of_finding_id"`
		DuplicateOfNodeID    int64  `json:"duplicate_of_finding_node_id"`
		Fingerprint          string `json:"fingerprint"`
		Aggregated           bool   `json:"aggregated"`
		OccurrenceCount      int    `json:"occurrence_count"`
	}
	payload := text[strings.Index(text, "{"):]
	if err := json.Unmarshal([]byte(payload), &ans); err != nil {
		t.Fatalf("parse suppression json: %v (%s)", err, text)
	}
	if ans.DuplicateOfFindingID != origFID || ans.DuplicateOfNodeID != origNID || ans.Fingerprint != "cred:"+verifier.SecretSHA16(key) {
		t.Fatalf("suppression payload = %+v, want finding=%d node=%d", ans, origFID, origNID)
	}
	if !ans.Aggregated || ans.OccurrenceCount != 2 {
		t.Fatalf("same-source duplicate must be merged into the canonical finding: %+v", ans)
	}
	f, err = d.GetFinding(origFID)
	if err != nil || f == nil || f.OccurrenceCount != 2 || len(f.Sources) != 2 || !strings.Contains(f.Evidence, "cdn.example.test") {
		t.Fatalf("canonical finding was not updated by aggregation: %+v err=%v", f, err)
	}
	if got := len(findingNodes(t, ts)); got != 1 {
		t.Fatalf("expected still 1 finding after duplicate credential report, got %d", got)
	}

	// An explicit invalid kind is rejected before any write.
	bad := `{"kind":"nonsense","vulnclass":"sqli","severity":"high","summary":"bad kind"}`
	if res := callGuardTool(t, ts.addFinding(), bad); !res.IsError && !strings.Contains(res.Flatten(), "invalid result kind") {
		t.Fatalf("invalid kind must be rejected, got: %s", res.Flatten())
	}

	// force_register creates a second row for the same credential on request.
	forced := `{"force_register":true,"kind":"credential","provider":"openai","secret":"` + key + `","vulnclass":"ai_key_leak","severity":"high","name":"Distinct credential exposure","summary":"Separate root cause"}`
	if res := callGuardTool(t, ts.addFinding(), forced); res.IsError || strings.Contains(res.Flatten(), "duplicate_not_registered") {
		t.Fatalf("force_register must register, got: %s", res.Flatten())
	}
	if got := len(findingNodes(t, ts)); got != 2 {
		t.Fatalf("expected 2 findings after force_register, got %d", got)
	}
}
