package db

import (
	"context"
	"crypto/rand"
	"encoding/base64"
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"
)

func TestBlackboardHandlesLeadsDeadEndsAndTriageRanking(t *testing.T) {
	d, err := Open(testDSN(t))
	if err != nil {
		SkipPGUnavailable(t, err)
	}
	defer d.Close()

	tk, err := d.CreateTaskWithOptions("v3 blackboard", "hunt high-value AI keys", TaskCreateOptions{
		EngagementMode: ModeHunt,
	})
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = d.DeleteTask(tk.ID) }()
	if tk.EngagementMode != ModeHunt {
		t.Fatalf("engagement_mode = %q, want hunt", tk.EngagementMode)
	}

	// 1. Capability handle encrypted at rest and decrypted on read.
	h, err := d.UpsertCapabilityHandle(CapabilityHandleInput{
		TaskID:       &tk.ID,
		Kind:         "api_key",
		Label:        "Gemini Prod Key",
		TargetScope:  "generativelanguage.googleapis.com",
		SecretPlain:  "AIzaSyBlackboardSecret123456",
		Capabilities: map[string]any{"models": []string{"gemini-2.5-pro"}},
		Liveness:     "verified_live",
	})
	if err != nil {
		t.Fatal(err)
	}
	var rawSecret string
	if err := d.QueryRow(`SELECT secret_plain FROM capability_handles WHERE id=$1`, h.ID).Scan(&rawSecret); err != nil {
		t.Fatal(err)
	}
	if !strings.HasPrefix(rawSecret, secretPrefix) {
		t.Fatalf("capability handle secret_plain not encrypted at rest: %q", rawSecret)
	}
	listed, err := d.ListCapabilityHandles(tk.ID, false)
	if err != nil || len(listed) != 1 || listed[0].SecretPlain != "AIzaSyBlackboardSecret123456" {
		t.Fatalf("ListCapabilityHandles = %+v err=%v", listed, err)
	}

	// 2. Exploration leads EV ordering and dedup.
	if _, err := d.InsertExplorationLead(ExplorationLeadInput{
		TaskID:          tk.ID,
		TargetURL:       "https://static.example.test/",
		SurfaceCategory: TriageEdgeStatic,
		VulnClass:       VulnMisconfiguration,
		Hypothesis:      "low ev static check",
		EVScore:         25,
	}); err != nil {
		t.Fatal(err)
	}
	highLead, err := d.InsertExplorationLead(ExplorationLeadInput{
		TaskID:          tk.ID,
		TargetURL:       "https://llm.example.test/v1/chat/completions",
		SurfaceCategory: TriageAILLM,
		VulnClass:       VulnAIEndpointExposure,
		Hypothesis:      "unauth LLM gateway",
		EVScore:         95,
		UnlockHandleID:  &h.ID,
	})
	if err != nil {
		t.Fatal(err)
	}
	leads, err := d.ListExplorationLeads(tk.ID, "open", 10)
	if err != nil || len(leads) != 2 || leads[0].ID != highLead.ID {
		t.Fatalf("leads = %+v err=%v", leads, err)
	}

	// 3. DeadEnd 2-strike & immediate circuit breaker.
	de1, err := d.RecordDeadEndStrike(tk.ID, "https://dead.example.test/api/v1", "sqli", "zero_signal", "i#1", "")
	if err != nil || de1.CooledOff || de1.StrikeCount != 1 {
		t.Fatalf("1st zero_signal strike = %+v err=%v", de1, err)
	}
	if _, blocked := d.CheckSurfaceCircuitBreaker(tk.ID, []string{"https://dead.example.test/api/v1"}, "sqli", false); blocked {
		t.Fatalf("1st strike unexpectedly tripped circuit breaker")
	}
	de2, err := d.RecordDeadEndStrike(tk.ID, "https://dead.example.test/api/v1", "sqli", "zero_signal", "i#2", "")
	if err != nil || !de2.CooledOff || de2.StrikeCount != 2 {
		t.Fatalf("2nd zero_signal strike = %+v err=%v", de2, err)
	}
	if _, blocked := d.CheckSurfaceCircuitBreaker(tk.ID, []string{"https://dead.example.test/api/v1"}, "sqli", false); !blocked {
		t.Fatalf("expected 2nd strike to trip circuit breaker")
	}
	if _, blocked := d.CheckSurfaceCircuitBreaker(tk.ID, []string{"https://dead.example.test/api/v1"}, "sqli", true); blocked {
		t.Fatalf("expected unlock handle to bypass circuit breaker")
	}

	// 4. Ranked ListUntestedAssetsWithSources & Triage status progression.
	stamp := time.Now().UnixNano()
	lowDom := fmt.Sprintf("cdn-%d.example.test", stamp)
	hiDom := fmt.Sprintf("ollama-%d.example.test", stamp)
	var lowID, hiID int64
	if err := d.QueryRow(`INSERT INTO assets(type,domain,root_domain,triage_category,triage_score,triage_status,task_ids) VALUES('subdomain',$1,$1,'edge_static',28,'unprocessed',ARRAY[$2]::bigint[]) RETURNING id`, lowDom, tk.ID).Scan(&lowID); err != nil {
		t.Fatal(err)
	}
	if err := d.QueryRow(`INSERT INTO assets(type,domain,root_domain,triage_category,triage_score,triage_status,task_ids) VALUES('subdomain',$1,$1,'ai_llm',95,'unprocessed',ARRAY[$2]::bigint[]) RETURNING id`, hiDom, tk.ID).Scan(&hiID); err != nil {
		t.Fatal(err)
	}
	defer func() {
		_, _ = d.Exec(`DELETE FROM assets WHERE id IN ($1,$2)`, lowID, hiID)
	}()
	as := d.Assets()
	if _, err := as.AddOperatorScope(tk.ID, "subdomain", lowDom, "test"); err != nil {
		t.Fatal(err)
	}
	if _, err := as.AddOperatorScope(tk.ID, "subdomain", hiDom, "test"); err != nil {
		t.Fatal(err)
	}
	ranked, total, err := as.ListUntestedAssetsWithSources(tk.ID, "", 10, 0)
	if err != nil || total < 2 || ranked[0].ID != hiID {
		t.Fatalf("ranked untested = %+v total=%d err=%v (want id=%d first)", ranked, total, err, hiID)
	}
	as.MarkAssetsTriageProcessing([]int64{hiID})
	var st string
	_ = d.QueryRow(`SELECT triage_status FROM assets WHERE id=$1`, hiID).Scan(&st)
	if st != "processing" {
		t.Fatalf("triage_status after claim = %q, want processing", st)
	}
	as.MarkAssetsTriageDoneIfQuiescent([]int64{hiID})
	_ = d.QueryRow(`SELECT triage_status FROM assets WHERE id=$1`, hiID).Scan(&st)
	if st != "done" {
		t.Fatalf("triage_status after quiescent = %q, want done", st)
	}
}

func TestRotateSecretKeyIncludesCapabilityHandles(t *testing.T) {
	prevBox := activeSecretBox.Load()
	prevTrace := trafficTraceKey.Load()
	t.Cleanup(func() {
		activeSecretBox.Store(prevBox)
		trafficTraceKey.Store(prevTrace)
	})

	d, err := Open(scratchDSN(t, "rotate_handles"))
	if err != nil {
		t.Fatal(err)
	}
	defer d.Close()

	keyDir := t.TempDir()
	keyA := make([]byte, 32)
	keyB := make([]byte, 32)
	_, _ = rand.Read(keyA)
	_, _ = rand.Read(keyB)
	_ = os.WriteFile(filepath.Join(keyDir, "secret.key"), []byte(base64.StdEncoding.EncodeToString(keyA)+"\n"), 0o600)
	t.Setenv("SAFEGUARD_SECRET_KEY", "")
	if err := d.InitSecrets(keyDir); err != nil {
		t.Fatal(err)
	}
	tk, err := d.CreateTask("rotate handles", "goal", nil, 0, 0)
	if err != nil {
		t.Fatal(err)
	}
	h, err := d.UpsertCapabilityHandle(CapabilityHandleInput{
		TaskID:      &tk.ID,
		Kind:        "api_key",
		SecretPlain: "sk-proj-rotate-secret-999",
		Liveness:    "verified_live",
	})
	if err != nil {
		t.Fatal(err)
	}
	if _, _, err := d.RotateSecretKey(context.Background(), keyA, keyB, false); err != nil {
		t.Fatalf("RotateSecretKey: %v", err)
	}
	got, err := d.GetCapabilityHandlesByIDs([]int64{h.ID})
	if err != nil || len(got) != 1 || got[0].SecretPlain != "sk-proj-rotate-secret-999" {
		t.Fatalf("post-rotation capability handle = %+v err=%v", got, err)
	}
}

// A lead dispatched by an intent that ended blocked/stopped never ran to
// completion: releasing it puts the lead back in the open queue so it can be
// scheduled again, while a done intent keeps its lead closed.
func TestReleaseLeadsForIntentReturnsToOpenQueue(t *testing.T) {
	d, err := Open(testDSN(t))
	if err != nil {
		SkipPGUnavailable(t, err)
	}
	defer d.Close()
	tk, err := d.CreateTask("lead release", "fixture", nil, 0, 0)
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = d.DeleteTask(tk.ID) }()
	lead, err := d.InsertExplorationLead(ExplorationLeadInput{
		TaskID: tk.ID, TargetURL: "https://lead.test/api", VulnClass: "broken_access_control",
		Hypothesis: "lead for a blocked intent", EVScore: 80,
	})
	if err != nil {
		t.Fatal(err)
	}
	intent, err := d.Exploration(tk.ExplorationID).AddIntent(map[string]any{"summary": "carry the lead"}, 5, nil, "planner")
	if err != nil {
		t.Fatal(err)
	}
	if err := d.MarkLeadDispatched(lead.ID, intent); err != nil {
		t.Fatal(err)
	}
	if err := d.ReleaseLeadsForIntent(intent); err != nil {
		t.Fatal(err)
	}
	open, err := d.ListExplorationLeads(tk.ID, "open", 10)
	if err != nil {
		t.Fatal(err)
	}
	if len(open) != 1 || open[0].ID != lead.ID {
		t.Fatalf("lead not returned to the open queue: %+v", open)
	}
	// A done intent settles its lead as done and keeps it there.
	if err := d.MarkLeadDispatched(lead.ID, intent); err != nil {
		t.Fatal(err)
	}
	if err := d.SettleLeadsForIntent(intent, "done"); err != nil {
		t.Fatal(err)
	}
	if open, _ = d.ListExplorationLeads(tk.ID, "open", 10); len(open) != 0 {
		t.Fatalf("settled lead reappeared in the open queue: %+v", open)
	}
}
