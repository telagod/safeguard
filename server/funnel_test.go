package server

import (
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"path/filepath"
	"strconv"
	"strings"
	"testing"

	"github.com/telagod/safeguard/db"
	"github.com/telagod/safeguard/traffic"
	"github.com/telagod/safeguard/verifier"
)

func TestFunnelVerifiersAndFindingVerification(t *testing.T) {
	skipWithoutDSN(t)
	m, err := NewManager(t.TempDir(), "")
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { m.Close() })
	m.traffic, err = traffic.Open(filepath.Join(m.dir, "traffic"), ":0")
	if err != nil {
		t.Fatal(err)
	}

	task, err := m.CreateTask("funnel test task", "funnel test target", nil, 0, 0)
	if err != nil {
		t.Fatal(err)
	}
	tid, _ := strconv.ParseInt(task.ID, 10, 64)

	const customKey = "t_server_funnel_yaml"
	t.Cleanup(func() {
		_, _ = m.pg.Exec(`DELETE FROM verification_runs WHERE verifier_key IN ($1, 'gate1') OR task_id=$2`, customKey, tid)
		_, _ = m.pg.Exec(`DELETE FROM verifiers WHERE key = $1`, customKey)
		_, _ = m.pg.DeleteFindingsByTask(tid)
		_ = m.pg.DeleteTask(tid)
	})

	ctx, cancel := context.WithCancel(context.Background())
	t.Cleanup(cancel)
	s := New(ctx, m, t.TempDir(), t.TempDir(), t.TempDir())
	// Replace dispatcher in test so loopback httptest.Server targets are allowed.
	s.verifierDispatcher.Close()
	s.verifierDispatcher = verifier.NewDispatcher(s.verifierHTTPClient, func() bool { return false }, true)
	t.Cleanup(func() { s.verifierDispatcher.Close() })

	token, err := signJWT(s.jwtKey)
	if err != nil {
		t.Fatal(err)
	}
	req := func(method, path, body string) *httptest.ResponseRecorder {
		t.Helper()
		r := httptest.NewRequest(method, path, strings.NewReader(body))
		r.Header.Set("Authorization", "Bearer "+token)
		r.Header.Set("Content-Type", "application/json")
		w := httptest.NewRecorder()
		s.Handler().ServeHTTP(w, r)
		return w
	}

	// 1. Seeded verifiers list
	w := req(http.MethodGet, "/api/verifiers", "")
	if w.Code != 200 {
		t.Fatalf("GET /api/verifiers status=%d body=%s", w.Code, w.Body.String())
	}
	var listResp struct {
		Verifiers []db.VerifierRow `json:"verifiers"`
		Count     int              `json:"count"`
	}
	if err := json.Unmarshal(w.Body.Bytes(), &listResp); err != nil {
		t.Fatal(err)
	}
	if listResp.Count < len(verifier.BuiltinVerifiers)+8 {
		t.Fatalf("expected >= %d verifiers, got %d", len(verifier.BuiltinVerifiers)+8, listResp.Count)
	}

	// Live mock target matching our custom YAML pack
	targetSrv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path == "/.well-known/custom-debug" {
			w.Header().Set("Content-Type", "application/json")
			w.WriteHeader(200)
			_, _ = w.Write([]byte(`{"debug_token":"live-secret-9911","status":"exposed"}`))
			return
		}
		http.NotFound(w, r)
	}))
	defer targetSrv.Close()

	// 2. Create, test, update, and reject deleting builtin
	yamlBody := `id: ` + customKey + `
name: Server Test Custom Pack
domain: web-api
description: Custom debug exposure probe
match:
  keywords: ["custom-debug"]
  requires_secret: false
  requires_base_url: true
steps:
  - id: probe
    method: GET
    url: "{{base_url}}/.well-known/custom-debug"
    timeout_secs: 5
classify:
  - when: "steps.probe.status == 200 && contains(steps.probe.body, 'live-secret-9911')"
    liveness: live
    value_tier: P1
    provider: custom_debug
    summary: "Exposed custom-debug endpoint"
  - when: "steps.probe.status == 404 || steps.probe.status == 403"
    liveness: revoked
    value_tier: P3
    provider: custom_debug
    summary: "Custom debug endpoint protected"
`
	createPayload, _ := json.Marshal(map[string]any{
		"key":       customKey,
		"name":      "Server Test Custom Pack",
		"yaml_body": yamlBody,
		"enabled":   true,
	})
	if w := req(http.MethodPost, "/api/verifiers", string(createPayload)); w.Code != 201 {
		t.Fatalf("POST /api/verifiers status=%d body=%s", w.Code, w.Body.String())
	}

	testPayload, _ := json.Marshal(map[string]any{
		"target_url": targetSrv.URL,
		"summary":    "Checking custom-debug endpoint",
	})
	w = req(http.MethodPost, "/api/verifiers/"+customKey+"/test", string(testPayload))
	if w.Code != 200 {
		t.Fatalf("POST /api/verifiers/{key}/test status=%d body=%s", w.Code, w.Body.String())
	}
	var dryResp struct {
		Outcome verifier.Outcome `json:"outcome"`
	}
	if err := json.Unmarshal(w.Body.Bytes(), &dryResp); err != nil {
		t.Fatal(err)
	}
	if dryResp.Outcome.Verdict != verifier.VerdictConfirmed || dryResp.Outcome.ValueTier != "P1" {
		t.Fatalf("expected dry-run confirmed P1, got %+v", dryResp.Outcome)
	}

	if w := req(http.MethodDelete, "/api/verifiers/openai_key", ""); w.Code != 409 {
		t.Fatalf("expected 409 deleting builtin verifier, got %d body=%s", w.Code, w.Body.String())
	}

	// 3. Create finding & verify via HTTP endpoint -> binds POE traffic + updates finding
	rec, err := s.evidenceStore().Record(ctx, db.RecordFindingInput{
		TaskID:        tid,
		ExplorationID: task.ExpID,
		VulnClass:     "exposure",
		Name:          "Exposed custom-debug endpoint",
		Severity:      "high",
		Summary:       "Found custom-debug endpoint on " + targetSrv.URL,
		Evidence:      "GET " + targetSrv.URL + "/.well-known/custom-debug",
		Worker:        "worker-test",
	}, nil)
	if err != nil {
		t.Fatal(err)
	}

	verifyPayload, _ := json.Marshal(map[string]any{"verifier_key": customKey})
	w = req(http.MethodPost, "/api/findings/"+strconv.FormatInt(rec.FindingID, 10)+"/verify", string(verifyPayload))
	if w.Code != 200 {
		t.Fatalf("POST /api/findings/{id}/verify status=%d body=%s", w.Code, w.Body.String())
	}
	var vResp struct {
		Run     db.VerificationRun `json:"run"`
		Finding FindingDTO         `json:"finding"`
	}
	if err := json.Unmarshal(w.Body.Bytes(), &vResp); err != nil {
		t.Fatal(err)
	}
	if vResp.Run.Verdict != "confirmed" || vResp.Run.EvidenceSnapshotID == nil || *vResp.Run.EvidenceSnapshotID == "" {
		t.Fatalf("expected confirmed run with bound snapshot id, got %+v", vResp.Run)
	}
	t.Cleanup(func() {
		_, _ = m.pg.Exec(`DELETE FROM finding_traffic_bindings WHERE finding_id=$1`, rec.FindingID)
		_, _ = m.pg.Exec(`DELETE FROM traffic_evidence_snapshots WHERE id=$1`, *vResp.Run.EvidenceSnapshotID)
	})
	if vResp.Finding.FunnelVerdict != "confirmed" || vResp.Finding.PoELevel < 3 || vResp.Finding.TrafficCount < 1 || vResp.Finding.ValueTier != "P1" {
		t.Fatalf("unexpected updated finding DTO: %+v", vResp.Finding)
	}

	// 4. Stats, runs, sweep, and run_verifier host tool
	if w := req(http.MethodGet, "/api/funnels/stats?task_id="+task.ID, ""); w.Code != 200 || !strings.Contains(w.Body.String(), `"confirmed":1`) {
		t.Fatalf("GET /api/funnels/stats failed: %d %s", w.Code, w.Body.String())
	}
	if w := req(http.MethodGet, "/api/funnels/runs?finding_id="+strconv.FormatInt(rec.FindingID, 10), ""); w.Code != 200 || !strings.Contains(w.Body.String(), customKey) {
		t.Fatalf("GET /api/funnels/runs failed: %d %s", w.Code, w.Body.String())
	}
	if w := req(http.MethodPost, "/api/funnels/sweep", `{"task_id":`+task.ID+`,"include_inconclusive":true,"limit":20}`); w.Code != 202 {
		t.Fatalf("POST /api/funnels/sweep failed: %d %s", w.Code, w.Body.String())
	}

	toolArgs, _ := json.Marshal(map[string]any{"verifier_key": customKey, "target_url": targetSrv.URL, "summary": "custom-debug"})
	res, err := s.toolRunVerifier().Call(ctx, toolArgs, nil)
	if err != nil || !strings.Contains(res.Flatten(), `"confirmed"`) {
		t.Fatalf("toolRunVerifier failed: err=%v out=%s", err, res.Flatten())
	}

	// Clean up custom verifier via HTTP DELETE
	if w := req(http.MethodDelete, "/api/verifiers/"+customKey, ""); w.Code != 200 {
		t.Fatalf("DELETE /api/verifiers/%s status=%d body=%s", customKey, w.Code, w.Body.String())
	}
}
