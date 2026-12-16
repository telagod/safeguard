package server

import (
	"context"
	"encoding/json"
	"net/http"
	"strconv"
	"strings"
	"testing"

	actool "github.com/Autumn-27/norma/tool"
	"github.com/telagod/safeguard/agent"
	"github.com/telagod/safeguard/db"
)

func TestWorkerPublicEgressServerWiringAndAddTaskScope(t *testing.T) {
	g := newGateServer(t)

	// Add a global block rule and ensure it propagates into DenyRules when enabled.
	rule, err := g.m.pg.CreateAssetInterceptRule("fuzzy_domain", ".gov.cn", "no gov", true)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = g.m.pg.DeleteAssetInterceptRule(rule.ID) })

	on := true
	task := g.newTask(t, db.TaskCreateOptions{TargetGate: &on})
	tid := taskRef(t, task).TaskID
	tidStr := strconv.FormatInt(tid, 10)

	// 1. Default off: allow_public_egress is false.
	infoOff := taskSandboxRunInfo(g.m.pg, g.m.dir, tidStr)
	if infoOff.AllowPublicEgress || len(infoOff.DenyRules) != 0 {
		t.Fatalf("expected public egress off by default, got %+v", infoOff)
	}
	codeOff, egOff := g.do(t, http.MethodGet, "/api/tasks/"+tidStr+"/egress", "")
	if codeOff != 200 || egOff["allow_public_egress"] == true {
		t.Fatalf("taskEgress off = (%d, %+v)", codeOff, egOff)
	}

	// 2. Enable via PUT /api/intercept/judge with worker_public_egress_no_approval=true.
	jCfg := g.m.interceptor.GetJudgeConfig()
	jCfg.WorkerPublicEgressNoApproval = true
	body, _ := json.Marshal(jCfg)
	if code, out := g.do(t, http.MethodPut, "/api/intercept/judge", string(body)); code != 200 {
		t.Fatalf("PUT judge failed: %d %+v", code, out)
	}
	t.Cleanup(func() {
		orig := g.m.interceptor.GetJudgeConfig()
		orig.WorkerPublicEgressNoApproval = false
		_ = g.m.interceptor.SetJudgeConfig(orig)
	})

	// 3. Partial PUT omitting worker_public_egress_no_approval preserves the true setting.
	partial := map[string]any{
		"enabled":              jCfg.Enabled,
		"mode":                 jCfg.Mode,
		"profile_id":           jCfg.ProfileID,
		"prompt":               jCfg.Prompt,
		"timeout_seconds":      jCfg.TimeoutSeconds,
		"fail_action":          jCfg.FailAction,
		"ask_timeout_seconds":  jCfg.AskTimeoutSeconds,
		"ask_timeout_action":   jCfg.AskTimeoutAction,
		"scope_review_enabled": jCfg.ScopeReviewEnabled,
	}
	pBody, _ := json.Marshal(partial)
	if code, out := g.do(t, http.MethodPut, "/api/intercept/judge", string(pBody)); code != 200 {
		t.Fatalf("partial PUT judge failed: %d %+v", code, out)
	}
	if !g.m.interceptor.IsWorkerPublicEgressNoApproval() {
		t.Fatal("partial PUT wiped worker_public_egress_no_approval")
	}

	// 4. Task run info & taskEgress reflect AllowPublicEgress and propagated block rules, and emptyEgressScopeWarning clears.
	if _, err := g.m.pg.Assets().AddAgentScope(tid, "root_domain", "example.com", "unapproved seed", "agent"); err != nil {
		t.Fatal(err)
	}
	infoOn := taskSandboxRunInfo(g.m.pg, g.m.dir, tidStr)
	if !infoOn.AllowPublicEgress || len(infoOn.DenyRules) == 0 {
		t.Fatalf("expected AllowPublicEgress=true with DenyRules, got %+v", infoOn)
	}
	if warn := emptyEgressScopeWarning(g.m.pg, tid, infoOn); warn != "" {
		t.Fatalf("expected empty egress warning cleared under public egress, got %q", warn)
	}
	codeOn, egOn := g.do(t, http.MethodGet, "/api/tasks/"+tidStr+"/egress", "")
	denyCount, _ := egOn["deny_rule_count"].(float64)
	if codeOn != 200 || egOn["allow_public_egress"] != true || denyCount < 1 {
		t.Fatalf("taskEgress on = (%d, %+v)", codeOn, egOn)
	}

	// 5. add_task_scope under AllowPublicEgress: auto-approves public domain/IP, rejects blocked .gov.cn, does NOT auto-approve private IP.
	ts := agent.NewToolSet(task.Store, "planner")
	ts.SetTaskID(tid)
	ts.SetAssetStore(g.m.pg.Assets(), g.m.pg.Companies())
	var addTool actool.CoreTool
	for _, tl := range ts.AllDomainTools() {
		if tl.Name() == "add_task_scope" {
			addTool = tl
			break
		}
	}
	if addTool == nil {
		t.Fatal("add_task_scope not found on AllDomainTools")
	}
	ctx := agent.WithSandboxRunInfo(context.Background(), infoOn)
	res, err := addTool.Call(ctx, json.RawMessage(`{"entries":[{"kind":"root_domain","value":"public-lead.example"},{"kind":"root_domain","value":"portal.gov.cn"},{"kind":"ip","value":"10.0.0.5"}],"reason":"scope expand test"}`), nil)
	if err != nil {
		t.Fatal(err)
	}
	flat := res.Flatten()
	if !strings.Contains(flat, "public-lead.example") || !strings.Contains(flat, ".gov.cn") {
		t.Fatalf("unexpected add_task_scope output: %s", flat)
	}
	rows, err := g.m.pg.Assets().ListTaskScope(tid)
	if err != nil {
		t.Fatal(err)
	}
	byKey := map[string]db.TaskScope{}
	for _, r := range rows {
		byKey[r.Kind+":"+r.Domain+r.Net] = r
	}
	if pub, ok := byKey["root_domain:public-lead.example"]; !ok || !pub.ApprovedByOperator {
		t.Fatalf("public domain should be auto-approved: %+v", byKey)
	}
	if _, ok := byKey["root_domain:portal.gov.cn"]; ok {
		t.Fatalf("blocked domain should not be added: %+v", byKey)
	}
	if priv, ok := byKey["ip:10.0.0.5/32"]; !ok || priv.ApprovedByOperator {
		t.Fatalf("private IP must NOT be auto-approved: %+v", priv)
	}

	// A broad CIDR spanning public + hard-denied ranges is skipped (no pending
	// approval prompt): public egress already covers the public part and the
	// private part must stay denied.
	skipRes, err := addTool.Call(ctx, json.RawMessage(`{"kind":"cidr","value":"0.0.0.0/0","reason":"other clouds public IP range"}`), nil)
	if err != nil || skipRes.IsError {
		t.Fatalf("broad cidr add_task_scope failed: err=%v res=%s", err, skipRes.Flatten())
	}
	if !strings.Contains(skipRes.Flatten(), `"skipped"`) {
		t.Fatalf("broad CIDR under public egress should be reported skipped: %s", skipRes.Flatten())
	}
	rows, err = g.m.pg.Assets().ListTaskScope(tid)
	if err != nil {
		t.Fatal(err)
	}
	for _, r := range rows {
		if r.Kind == "cidr" && r.Net == "0.0.0.0/0" {
			t.Fatalf("broad CIDR must not create a pending task_scope row: %+v", r)
		}
	}

	// 6. Triggered reporter conversation NEVER inherits targetGate=true even on gated task.
	g.s.cfgMu.Lock()
	g.s.chatAgent = agent.NewChatAgent(newScopeProbeProvider(), "test-model", g.m.dir, nil, 10000)
	g.s.cfgMu.Unlock()
	g.s.StartTriggeredRun(db.ReporterAgentKey, "reporter-no-gate", "report body", tid, false, "desc", "goal")
	g.s.queueMu.Lock()
	if qLen := len(g.s.triggerQ[db.ReporterAgentKey]); qLen != 1 {
		g.s.queueMu.Unlock()
		t.Fatalf("expected 1 queued reporter run, got %d", qLen)
	}
	item := g.s.nextTriggerRun(db.ReporterAgentKey, triggerBehavior{runMode: "serial", mergeMode: "none"})
	delete(g.s.triggerQ, db.ReporterAgentKey)
	delete(g.s.triggerCfg, db.ReporterAgentKey)
	g.s.queueMu.Unlock()
	if item.targetGate {
		t.Fatal("reporter triggered run inherited targetGate=true")
	}
}

func TestUpgradePromptsForDeepPenetrationPreservesCustomEdits(t *testing.T) {
	g := newGateServer(t)

	// Reset planner/worker/pentest prompts to known state and test one-time migration.
	pl, err := g.m.pg.GetAgentByKey("planner")
	if err != nil || pl == nil {
		t.Fatalf("get planner: %v", err)
	}
	wk, err := g.m.pg.GetAgentByKey("worker")
	if err != nil || wk == nil {
		t.Fatalf("get worker: %v", err)
	}
	pt, err := g.m.pg.GetAgentByKey("pentest")
	if err != nil || pt == nil {
		t.Fatalf("get pentest: %v", err)
	}

	if _, err := g.m.pg.ResetPromptToDefault(pl.ID, agent.PreviousPlannerDefaultTmpl); err != nil {
		t.Fatal(err)
	}
	if _, err := g.m.pg.ResetPromptToDefault(wk.ID, agent.PreviousWorkerDefaultTmpl); err != nil {
		t.Fatal(err)
	}
	const customPentest = "Operator custom pentest prompt"
	if _, err := g.m.pg.ResetPromptToDefault(pt.ID, customPentest); err != nil {
		t.Fatal(err)
	}
	if _, err := g.m.pg.Exec(`DELETE FROM settings WHERE key='deep_penetration_prompts_v1'`); err != nil {
		t.Fatal(err)
	}

	g.s.upgradePromptsForDeepPenetration()

	seeds := agent.BuiltinPromptSeeds()
	if gotPl, _ := g.m.pg.CurrentPrompt(pl.ID); gotPl != seeds["planner"] {
		t.Fatalf("unmodified planner prompt was not upgraded")
	}
	if gotWk, _ := g.m.pg.CurrentPrompt(wk.ID); gotWk != seeds["worker"] {
		t.Fatalf("unmodified worker prompt was not upgraded")
	}
	if gotPt, _ := g.m.pg.CurrentPrompt(pt.ID); gotPt != customPentest {
		t.Fatalf("custom pentest prompt was overwritten: %q", gotPt)
	}
}

func TestRefreshBuiltinDefaultPromptsUpgradesStaleBuiltinAndPreservesEdits(t *testing.T) {
	g := newGateServer(t)
	wk, err := g.m.pg.GetAgentByKey("worker")
	if err != nil || wk == nil {
		t.Fatalf("get worker: %v", err)
	}
	orig, origNote, err := g.m.pg.CurrentPromptMeta(wk.ID)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _, _ = g.m.pg.SavePrompt(wk.ID, orig, origNote, "test-cleanup") })

	const flag = "builtin_prompt_refresh_v1"
	deleteFlag := func() {
		if _, err := g.m.pg.Exec(`DELETE FROM settings WHERE key=$1`, flag); err != nil {
			t.Fatal(err)
		}
	}

	// A stale system-seeded default (note "built-in default") is upgraded.
	if _, err := g.m.pg.SavePrompt(wk.ID, "STALE OLD BUILT-IN DEFAULT", "built-in default", "system"); err != nil {
		t.Fatal(err)
	}
	deleteFlag()
	g.s.refreshBuiltinDefaultPrompts()
	if got, _ := g.m.pg.CurrentPrompt(wk.ID); got != agent.BuiltinPromptSeeds()["worker"] {
		t.Fatalf("stale built-in default prompt was not refreshed")
	}

	// A user-edited prompt (different note) is never overwritten.
	const custom = "Operator custom worker prompt"
	if _, err := g.m.pg.SavePrompt(wk.ID, custom, "my edit", "ui"); err != nil {
		t.Fatal(err)
	}
	deleteFlag()
	g.s.refreshBuiltinDefaultPrompts()
	if got, _ := g.m.pg.CurrentPrompt(wk.ID); got != custom {
		t.Fatalf("custom worker prompt was overwritten: %q", got)
	}
}
