package server

import (
	"bytes"
	"context"
	"encoding/json"
	"fmt"
	"net/http"
	"net/http/httptest"
	"strconv"
	"strings"
	"testing"
	"time"

	"github.com/telagod/safeguard/db"
	"github.com/telagod/safeguard/intercept"
	"github.com/telagod/safeguard/verifier"
)

func TestV3DeepenOrphanFindingAndBlackboard(t *testing.T) {
	m, err := NewManager(t.TempDir(), "")
	if err != nil {
		db.SkipPGUnavailable(t, err)
	}
	defer m.Close()

	ctx, cancel := context.WithCancel(context.Background())
	cancel() // exercise synchronous task admission without starting worker goroutines
	s := &Server{m: m, engine: NewEngine(m), ctx: ctx}

	// 1. POST /api/task-categories/ensure-presets seeds the 6 presets idempotently.
	presetReq := httptest.NewRequest(http.MethodPost, "/api/task-categories/ensure-presets", nil)
	presetRec := httptest.NewRecorder()
	s.ensureTaskCategoryPresetsHandler(presetRec, presetReq)
	if presetRec.Code != http.StatusOK {
		t.Fatalf("ensure presets status=%d body=%s", presetRec.Code, presetRec.Body.String())
	}
	var presetResp struct {
		Items []*db.TaskCategory `json:"items"`
	}
	if err := json.Unmarshal(presetRec.Body.Bytes(), &presetResp); err != nil {
		t.Fatal(err)
	}
	var foundDeepenCat bool
	for _, c := range presetResp.Items {
		if c.Name == "单漏洞专项纵深利用" {
			foundDeepenCat = true
			break
		}
	}
	if !foundDeepenCat {
		t.Fatalf("expected preset category 单漏洞专项纵深利用 in %+v", presetResp.Items)
	}

	// 2. Orphan finding (no task_id/node_id): default launch_mode="intent" still returns 409,
	//    while launch_mode="auto" creates a standalone deep-dive task with ContextCapsule & handles.
	markerKey := fmt.Sprintf("sk-proj-V3DeepenLiveKey_%d_qX9mK2pL7vR4zT8wN3b", time.Now().UnixNano())
	fid, err := m.pg.AddFinding(
		0, 0,
		db.VulnAIKeyLeak,
		"Orphan Exposed OpenAI Key",
		db.SeverityHigh,
		"Found live OpenAI key at https://ai.v3orphan.test/v1/models",
		"Bearer "+markerKey+" against https://ai.v3orphan.test/v1/models returned HTTP 200",
		"worker",
		nil,
	)
	if err != nil {
		t.Fatal(err)
	}
	defer func() {
		_, _ = m.pg.Exec(`DELETE FROM capability_handles WHERE source_finding_id=$1`, fid)
		_, _ = m.pg.DeleteFinding(fid)
	}()

	req409 := httptest.NewRequest(http.MethodPost, "/api/findings/"+strconv.FormatInt(fid, 10)+"/deepen",
		bytes.NewBufferString(`{"description":"legacy mode must 409 on orphan"}`))
	req409.SetPathValue("id", strconv.FormatInt(fid, 10))
	rec409 := httptest.NewRecorder()
	s.deepenFinding(rec409, req409)
	if rec409.Code != http.StatusConflict {
		t.Fatalf("expected 409 for default launch_mode on orphan finding, got %d body=%s", rec409.Code, rec409.Body.String())
	}

	reqAuto := httptest.NewRequest(http.MethodPost, "/api/findings/"+strconv.FormatInt(fid, 10)+"/deepen",
		bytes.NewBufferString(`{"playbook":"boundary","launch_mode":"auto"}`))
	reqAuto.SetPathValue("id", strconv.FormatInt(fid, 10))
	recAuto := httptest.NewRecorder()
	s.deepenFinding(recAuto, reqAuto)
	if recAuto.Code != http.StatusOK {
		t.Fatalf("auto deepen status=%d body=%s", recAuto.Code, recAuto.Body.String())
	}
	var deepenResp struct {
		TaskID     string `json:"task_id"`
		IntentID   string `json:"intent_id"`
		State      string `json:"state"`
		Queued     bool   `json:"queued"`
		Standalone bool   `json:"standalone"`
		Playbook   string `json:"playbook"`
	}
	if err := json.Unmarshal(recAuto.Body.Bytes(), &deepenResp); err != nil {
		t.Fatal(err)
	}
	if !deepenResp.Standalone || deepenResp.Playbook != "boundary" || deepenResp.TaskID == "" || deepenResp.IntentID == "" {
		t.Fatalf("unexpected auto deepen response: %+v", deepenResp)
	}
	tidNum, _ := strconv.ParseInt(deepenResp.TaskID, 10, 64)
	defer func() {
		_, _ = m.DeleteTask(deepenResp.TaskID, DeleteTaskOptions{DeleteFiles: true})
	}()

	dt, ok := m.Task(deepenResp.TaskID)
	if !ok || dt == nil {
		t.Fatalf("standalone task %s not in manager", deepenResp.TaskID)
	}
	if dt.EngagementMode != db.ModeDeepen {
		t.Fatalf("expected engagement_mode=deepen, got %q", dt.EngagementMode)
	}
	if len(dt.SeedFindingIDs) != 1 || dt.SeedFindingIDs[0] != fid {
		t.Fatalf("expected seed_finding_ids=[%d], got %+v", fid, dt.SeedFindingIDs)
	}
	iidNum, _ := strconv.ParseInt(deepenResp.IntentID, 10, 64)
	intentNode, err := dt.Store.GetNode(iidNum)
	if err != nil || intentNode == nil || intentNode.Priority != 10 {
		t.Fatalf("expected priority-10 seed intent, got node=%+v err=%v", intentNode, err)
	}
	var intentPayload map[string]any
	if err := json.Unmarshal(intentNode.Payload, &intentPayload); err != nil {
		t.Fatal(err)
	}
	if _, hasCap := intentPayload["finding_capsule"]; !hasCap {
		t.Fatalf("expected finding_capsule in standalone intent payload, got %s", string(intentNode.Payload))
	}
	if _, hasHandles := intentPayload["handle_ids"]; !hasHandles {
		t.Fatalf("expected extracted handle_ids in standalone intent payload, got %s", string(intentNode.Payload))
	}

	// 3. GET /api/tasks/{id}/blackboard exposes mode, seed_finding_ids & masked capability handles.
	bbReq := httptest.NewRequest(http.MethodGet, "/api/tasks/"+deepenResp.TaskID+"/blackboard", nil)
	bbReq.SetPathValue("id", deepenResp.TaskID)
	bbRec := httptest.NewRecorder()
	s.taskBlackboardHandler(bbRec, bbReq)
	if bbRec.Code != http.StatusOK {
		t.Fatalf("blackboard status=%d body=%s", bbRec.Code, bbRec.Body.String())
	}
	if strings.Contains(bbRec.Body.String(), markerKey) {
		t.Fatalf("blackboard endpoint leaked plaintext secret: %s", bbRec.Body.String())
	}
	var bbResp struct {
		EngagementMode    string                 `json:"engagement_mode"`
		SeedFindingIDs    []int64                `json:"seed_finding_ids"`
		CapabilityHandles []*db.CapabilityHandle `json:"capability_handles"`
	}
	if err := json.Unmarshal(bbRec.Body.Bytes(), &bbResp); err != nil {
		t.Fatal(err)
	}
	if bbResp.EngagementMode != db.ModeDeepen || len(bbResp.SeedFindingIDs) != 1 || bbResp.SeedFindingIDs[0] != fid {
		t.Fatalf("unexpected blackboard mode/seed: %+v", bbResp)
	}
	_ = tidNum
}

func TestV3FunnelReactiveBus(t *testing.T) {
	m, err := NewManager(t.TempDir(), "")
	if err != nil {
		db.SkipPGUnavailable(t, err)
	}
	defer m.Close()

	s := &Server{m: m, engine: NewEngine(m), ctx: context.Background()}

	task, err := m.CreateTaskWithOptions("v3 funnel bus", "Obtain confirmed live credentials", db.TaskCreateOptions{
		EngagementMode: db.ModeHunt,
	})
	if err != nil {
		t.Fatal(err)
	}
	taskID, _ := strconv.ParseInt(task.ID, 10, 64)
	defer func() {
		_, _ = m.DeleteTask(task.ID, DeleteTaskOptions{DeleteFiles: true})
	}()

	key := fmt.Sprintf("sk-proj-FunnelConfirmed_%d_qX9mK2pL7vR4zT8wN3b", time.Now().UnixNano())
	fidLive, err := m.pg.AddFinding(taskID, 0, db.VulnAIKeyLeak, "OpenAI Key", db.SeverityHigh,
		"Key on https://live.v3bus.test", "Authorization: Bearer "+key, "worker", nil)
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _, _ = m.pg.DeleteFinding(fidLive) }()

	// Drain any pending notify before triggering.
	select {
	case <-task.notify:
	default:
	}

	if _, err := s.persistVerificationOutcome(fidLive, taskID, verifier.Outcome{
		Matched:         true,
		VerifierKey:     "openai_key",
		GateStage:       2,
		Verdict:         verifier.VerdictConfirmed,
		Liveness:        verifier.LivenessLive,
		ValueTier:       "P1",
		Summary:         "Confirmed live OpenAI key with model access",
		RequestSummary:  "POST https://api.openai.com/v1/chat/completions -> HTTP 200",
		ResponseExcerpt: "HTTP 200 gpt-4o-mini OK",
		Metadata:        map[string]any{"spend_capacity_usd": 50.0, "spend_capacity_known": true, "model_callable": true, "model_evidence": "chat 200"},
	}); err != nil {
		t.Fatalf("persistVerificationOutcome(confirmed): %v", err)
	}

	handles, err := m.pg.ListCapabilityHandles(taskID, false)
	if err != nil || len(handles) == 0 {
		t.Fatalf("expected verified capability handle after funnel confirm, got %+v err=%v", handles, err)
	}
	if handles[0].Liveness != "verified_live" || handles[0].SecretPlain != key {
		t.Fatalf("unexpected handle: %+v", handles[0])
	}
	leads, err := m.pg.ListExplorationLeads(taskID, "open", 20)
	if err != nil || len(leads) == 0 {
		t.Fatalf("expected high-EV follow-up lead after hunt-mode confirm, got %+v err=%v", leads, err)
	}
	if leads[0].EVScore < 90 {
		t.Fatalf("expected EV>=90 on confirmed lead, got %d", leads[0].EVScore)
	}

	// Rejected outcome records funnel_rejected dead end and dismisses open leads for the surface.
	_, err = m.pg.InsertExplorationLead(db.ExplorationLeadInput{
		TaskID:     taskID,
		TargetURL:  "https://dead.v3bus.test/v1/chat",
		VulnClass:  db.VulnAIKeyLeak,
		Hypothesis: "Retry dead key on chat endpoint",
		EVScore:    80,
	})
	if err != nil {
		t.Fatal(err)
	}
	fidDead, err := m.pg.AddFinding(taskID, 0, db.VulnAIKeyLeak, "https://dead.v3bus.test/v1/chat", db.SeverityMedium,
		"Dead key on https://dead.v3bus.test/v1/chat", "key revoked", "worker", nil)
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _, _ = m.pg.DeleteFinding(fidDead) }()

	if _, err := s.persistVerificationOutcome(fidDead, taskID, verifier.Outcome{
		Matched:     true,
		VerifierKey: "openai_key",
		GateStage:   2,
		Verdict:     verifier.VerdictRejected,
		Liveness:    verifier.LivenessRevoked,
		ValueTier:   "P3",
		Summary:     "HTTP 401 incorrect API key",
	}); err != nil {
		t.Fatalf("persistVerificationOutcome(rejected): %v", err)
	}

	de, tripped := m.pg.CheckSurfaceCircuitBreaker(taskID, []string{"https://dead.v3bus.test/v1/chat"}, db.VulnAIKeyLeak, false)
	if !tripped || de == nil || de.BlockerKind != "funnel_rejected" {
		t.Fatalf("expected funnel_rejected circuit breaker tripped, got tripped=%v de=%+v", tripped, de)
	}
	openLeads, err := m.pg.ListExplorationLeads(taskID, "open", 20)
	if err != nil {
		t.Fatal(err)
	}
	for _, l := range openLeads {
		if strings.Contains(l.TargetURL, "dead.v3bus.test") {
			t.Fatalf("expected lead on rejected surface dismissed, still open: %+v", l)
		}
	}
}

func TestV3SpawnTaskInheritsCategoryAndMode(t *testing.T) {
	m, err := NewManager(t.TempDir(), "")
	if err != nil {
		db.SkipPGUnavailable(t, err)
	}
	defer m.Close()

	cat, err := m.pg.CreateTaskCategory(fmt.Sprintf("V3-Inherit-%d", time.Now().UnixNano()))
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _, _ = m.DeleteTaskCategory(cat.ID) }()

	parent, err := m.CreateTaskWithOptions("parent audit", "Audit parent surface", db.TaskCreateOptions{
		CategoryID:     &cat.ID,
		EngagementMode: db.ModeAudit,
	})
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _, _ = m.DeleteTask(parent.ID, DeleteTaskOptions{DeleteFiles: true}) }()

	ctx, cancel := context.WithCancel(context.Background())
	cancel()
	s := &Server{m: m, engine: NewEngine(m), ctx: ctx}

	callCtx := intercept.WithTargetScope(context.Background(), intercept.TargetScope{TaskID: parent.ID})
	res, err := s.toolSpawnTask().Call(callCtx, json.RawMessage(`{"description":"child audit","goal":"Audit child endpoint","parent_ref":"`+parent.ID+`"}`), nil)
	if err != nil || res.IsError {
		t.Fatalf("spawn_task failed: err=%v res=%s", err, res.Flatten())
	}
	out := strings.TrimSpace(res.Flatten())
	if !strings.HasPrefix(out, "task created:") {
		t.Fatalf("expected 'task created: <id>', got %q", out)
	}
	spawnedID := strings.TrimSpace(strings.TrimPrefix(out, "task created:"))
	if spawnedID == "" {
		t.Fatalf("empty spawned task id from %q", out)
	}
	defer func() { _, _ = m.DeleteTask(spawnedID, DeleteTaskOptions{DeleteFiles: true}) }()

	child, ok := m.Task(spawnedID)
	if !ok || child == nil {
		t.Fatalf("spawned child task %s missing", spawnedID)
	}
	if child.CategoryID == nil || *child.CategoryID != cat.ID {
		t.Fatalf("expected inherited category_id=%d, got %+v", cat.ID, child.CategoryID)
	}
	if child.EngagementMode != db.ModeAudit {
		t.Fatalf("expected inherited engagement_mode=audit, got %q", child.EngagementMode)
	}
}
