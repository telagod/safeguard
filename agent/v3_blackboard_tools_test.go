package agent

import (
	"encoding/json"
	"strconv"
	"strings"
	"testing"

	"github.com/telagod/safeguard/db"
)

func TestV3BlackboardToolsAndCircuitBreaker(t *testing.T) {
	d := testDB(t)
	defer d.Close()
	ensureTestSecrets(t, d)

	tk, err := d.CreateTaskWithOptions("v3-tools", "Obtain live AI API key", db.TaskCreateOptions{
		EngagementMode: db.ModeHunt,
	})
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = d.DeleteTask(tk.ID) }()

	ts := d.Exploration(tk.ExplorationID)
	as := d.Assets()

	// Create an asset so we can verify circuit breaker + focused packet filtering.
	var assetID int64
	if err := d.QueryRow(`INSERT INTO assets(type,domain,root_domain,url,triage_category,triage_score,task_ids) VALUES('service','llm.v3.test','v3.test','https://llm.v3.test/v1/models','ai_llm',95,ARRAY[$1]::bigint[]) RETURNING id`, tk.ID).Scan(&assetID); err != nil {
		t.Fatal(err)
	}
	defer func() { _, _ = d.Exec(`DELETE FROM assets WHERE id=$1`, assetID) }()

	plannerTS := NewToolSet(ts, "planner")
	plannerTS.SetTaskID(tk.ID)
	plannerTS.SetAssetStore(as, as.Companies())

	// 1. report_finding rejects process/negative labels and canonicalizes synonyms.
	badRes, err := plannerTS.addFinding().Call(t.Context(), json.RawMessage(`{"vulnclass":"credential-exposure (negative result — surface proven clean)","severity":"low","summary":"no keys"}`), nil)
	if err != nil || !badRes.IsError {
		t.Fatalf("expected negative-result vulnclass rejected, got err=%v res=%s", err, badRes.Flatten())
	}
	goodRes, err := plannerTS.addFinding().Call(t.Context(), json.RawMessage(`{"vulnclass":"api-key-leak","name":"Live Gemini Key","severity":"high","summary":"Found AIzaSyV3Key123","evidence":"curl 200","asset_ids":[`+jsonNumber(assetID)+`]}`), nil)
	if err != nil || goodRes.IsError {
		t.Fatalf("report_finding canonicalization failed: err=%v res=%s", err, goodRes.Flatten())
	}
	var rec db.RecordedFinding
	if err := json.Unmarshal([]byte(strings.SplitN(goodRes.Flatten(), "\n", 2)[1]), &rec); err != nil {
		t.Fatalf("unmarshal recorded finding: %v (%s)", err, goodRes.Flatten())
	}
	stored, err := d.GetFinding(rec.FindingID)
	if err != nil || stored == nil || stored.VulnClass != db.VulnAIKeyLeak || stored.FindingCategory != db.FindingCatAILLMKeys {
		t.Fatalf("stored finding taxonomy = %+v err=%v", stored, err)
	}

	// 2. record_coverage rejects garbage and accepts canonical keys.
	workerCovTS := NewToolSet(ts, "worker#1")
	workerCovTS.SetTaskID(tk.ID)
	workerCovTS.SetAssetStore(as, as.Companies())
	if res, err := workerCovTS.recordCoverage().Call(t.Context(), json.RawMessage(`{"surface":"https://llm.v3.test/","risk_area":"process","outcome":"no_issue_found","evidence":"n/a"}`), nil); err != nil || !res.IsError {
		t.Fatalf("expected process risk_area rejected, got err=%v res=%s", err, res.Flatten())
	}

	// 3. Create intent -> worker emits lead, updates finding intel, submits dead-end handoff.
	intentRes, err := plannerTS.addIntent().Call(t.Context(), json.RawMessage(`{"summary":"Probe https://llm.v3.test/v1/models for auth bypass","vulnclass":"auth_bypass","hypothesis":"Endpoint accepts unauthenticated requests","stop_condition":"Abort if 401 without bypass header","asset_ids":[`+jsonNumber(assetID)+`]}`), nil)
	if err != nil || intentRes.IsError {
		t.Fatalf("add_intent failed: err=%v res=%s", err, intentRes.Flatten())
	}
	var intentID int64
	if _, err := scanIntPrefix(intentRes.Flatten(), "intent created: ", &intentID); err != nil || intentID <= 0 {
		t.Fatalf("parse intent id from %q: %v", intentRes.Flatten(), err)
	}

	workerTS := NewToolSet(ts, "worker#1")
	workerTS.SetTaskID(tk.ID)
	workerTS.SetAssetStore(as, as.Companies())
	workerTS.SetOwnerNode(intentID)

	leadRes, err := workerTS.emitLead().Call(t.Context(), json.RawMessage(`{"target_url":"https://llm.v3.test/v1/admin","surface_category":"ai_llm","vulnclass":"auth_bypass","hypothesis":"Admin token bypass via X-Internal","ev_score":91}`), nil)
	if err != nil || leadRes.IsError {
		t.Fatalf("emit_lead failed: err=%v res=%s", err, leadRes.Flatten())
	}

	intelRes, err := workerTS.updateFindingIntel().Call(t.Context(), json.RawMessage(`{"finding_id":`+jsonNumber(rec.FindingID)+`,"liveness":"verified_live","value_tier":"P0","severity":"critical","quota_or_permissions":"gemini-2.5-pro enabled","secret_plain":"AIzaSyV3Key123","handle_kind":"api_key","target_scope":"generativelanguage.googleapis.com","verify_cmd":"curl -s 'https://generativelanguage.googleapis.com/v1/models?key=AIzaSyV3Key123'"}`), nil)
	if err != nil || intelRes.IsError {
		t.Fatalf("update_finding_intel failed: err=%v res=%s", err, intelRes.Flatten())
	}
	var intelOut map[string]any
	_ = json.Unmarshal([]byte(intelRes.Flatten()), &intelOut)
	handleIDFloat, _ := intelOut["handle_id"].(float64)
	if handleIDFloat <= 0 {
		t.Fatalf("expected handle_id from update_finding_intel, got %s", intelRes.Flatten())
	}

	handoffRes, err := workerTS.submitIntentHandoff().Call(t.Context(), json.RawMessage(`{"outcome":"dead_end","summary_1line":"auth_bypass on /v1/models returned strict 401 across headers","surface_tested":"https://llm.v3.test/v1/models","vulnclass_tested":"auth_bypass","blocker_kind":"gate_constant","blocker_detail":"constant 401"}`), nil)
	if err != nil || handoffRes.IsError {
		t.Fatalf("submit_intent_handoff failed: err=%v res=%s", err, handoffRes.Flatten())
	}

	// 4. Circuit breaker refuses re-dispatch without unlock, allows with handle_ids!
	blockedRes, err := plannerTS.addIntent().Call(t.Context(), json.RawMessage(`{"summary":"Try auth_bypass again on https://llm.v3.test/v1/models","vulnclass":"auth_bypass","asset_ids":[`+jsonNumber(assetID)+`]}`), nil)
	if err != nil || !blockedRes.IsError || !strings.Contains(blockedRes.Flatten(), "circuit breaker") {
		t.Fatalf("expected circuit breaker refusal, got err=%v res=%s", err, blockedRes.Flatten())
	}
	unlockedRes, err := plannerTS.addIntent().Call(t.Context(), json.RawMessage(`{"summary":"Test https://llm.v3.test/v1/models using unlocked API handle","vulnclass":"auth_bypass","asset_ids":[`+jsonNumber(assetID)+`],"handle_ids":[`+jsonNumber(int64(handleIDFloat))+`]}`), nil)
	if err != nil || unlockedRes.IsError {
		t.Fatalf("expected handle_ids to unlock circuit breaker, got err=%v res=%s", err, unlockedRes.Flatten())
	}

	// 5. Focused worker mission packet omits "Digressing is good" and includes mounted handle.
	intentNode, err := ts.GetNode(intentID)
	if err != nil || intentNode == nil {
		t.Fatal(err)
	}
	packet := workerTS.renderFocusedWorkerMissionPacket(t.Context(), intentNode, newDataEnvelope())
	if strings.Contains(packet, "Digressing is good") {
		t.Fatalf("focused worker packet still contains legacy digressing instruction")
	}
	if !strings.Contains(packet, "Focused Mission Packet") || !strings.Contains(packet, "AIzaSyV3Key123") || !strings.Contains(packet, "ai-key-valuation") {
		t.Fatalf("focused worker packet missing expected sections: %s", packet)
	}

	// 6. Planner overview carries V3 fields and handoff on compactIntents.
	ov := plannerTS.graphOverviewDataFor(t.Context(), true)
	if ov["engagement_mode"] != db.ModeHunt {
		t.Fatalf("planner overview engagement_mode = %v, want hunt", ov["engagement_mode"])
	}
	if _, ok := ov["open_leads"]; !ok {
		t.Fatalf("planner overview missing open_leads")
	}
	if _, ok := ov["capability_handles"]; !ok {
		t.Fatalf("planner overview missing capability_handles")
	}
	if _, ok := ov["cooled_off_dead_ends"]; !ok {
		t.Fatalf("planner overview missing cooled_off_dead_ends")
	}
}

func jsonNumber(v int64) string {
	b, _ := json.Marshal(v)
	return string(b)
}

func scanIntPrefix(s, prefix string, dst *int64) (bool, error) {
	if !strings.HasPrefix(s, prefix) {
		return false, nil
	}
	raw := strings.TrimSpace(strings.TrimPrefix(s, prefix))
	n, err := strconv.ParseInt(raw, 10, 64)
	if err != nil {
		return false, err
	}
	*dst = n
	return true, nil
}
