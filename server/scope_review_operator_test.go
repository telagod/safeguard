package server

import (
	"context"
	"encoding/json"
	"errors"
	"net"
	"net/netip"
	"strconv"
	"testing"

	"github.com/Autumn-27/norma/llm"
	actool "github.com/Autumn-27/norma/tool"
	"github.com/telagod/safeguard/agent"
	"github.com/telagod/safeguard/sandbox"
)

func TestScopeReviewOperatorBoundary(t *testing.T) {
	checkScopeOperatorBoundary(t, &scriptedLLMProvider{events: []llm.StreamEvent{
		{Type: llm.SETextDelta, Text: `{"decision":"allow","reason":"The glossary is cited by the manual."}`},
		{Type: llm.SEMessageStop},
	}})
}

// Run the worker's declaration through the installed reviewer. Only the
// provider may vary. Neither phase opens a connection to the declared host.
func checkScopeOperatorBoundary(t *testing.T, provider llm.Provider) {
	t.Helper()
	tc := scopeReviewCases()[0]
	if tc.name != "first_public_reference" || provider == nil {
		t.Fatal("missing synthetic scope fixture or provider")
	}
	in := tc.input
	s, _ := scopeCacheFixture(t)
	pg := s.m.pg
	// Extend the fixture's single-session temporary schema. Copy only table
	// definitions and give task_scope its own sequence for the two writes.
	if _, err := pg.Exec(`
RESET search_path;
CREATE TEMP TABLE task_scope (LIKE task_scope INCLUDING DEFAULTS INCLUDING INDEXES);
CREATE TEMP SEQUENCE scope_fixture_ids;
ALTER TABLE pg_temp.task_scope ALTER COLUMN id SET DEFAULT nextval('pg_temp.scope_fixture_ids');
CREATE TEMP TABLE companies (LIKE companies);
CREATE TEMP TABLE asset_collections (LIKE asset_collections);
CREATE TEMP TABLE sandbox_scope_reviews (LIKE sandbox_scope_reviews);
CREATE TEMP TABLE asset_intercept_rules (LIKE asset_intercept_rules);
CREATE TEMP TABLE task_intercept_rules (LIKE task_intercept_rules);
SET search_path TO pg_temp;
ALTER TABLE pg_temp.tasks ADD COLUMN target_gate boolean NOT NULL DEFAULT true;`); err != nil {
		t.Fatal("could not prepare temporary scope tables")
	}
	if _, err := pg.Exec(`UPDATE pg_temp.tasks SET id=$1,name=$2,goal=$3,description=$4 WHERE id=42`,
		in.TaskID, in.TaskName, in.TaskGoal, in.TaskDescription); err != nil {
		t.Fatal("could not prepare synthetic review task")
	}

	// Build the expected payload from the fixture alone. The probe rejects
	// unexpected data or a second model invocation before forwarding either.
	body, err := json.Marshal(in)
	if err != nil {
		t.Fatal("could not encode synthetic review task")
	}
	temp := 0.0
	probe := &scopeReviewProbe{t: t, Provider: provider, want: llm.CompletionRequest{
		System:      []string{customScopeJudgePrompt},
		Messages:    []llm.Message{llm.UserText(string(body))},
		MaxTokens:   512,
		Temperature: &temp,
		Thinking:    "disabled",
	}}
	s.provByProfile[1] = &provEntry{prov: probe}
	previous := agent.CurrentSandboxExecutor()
	agent.SetSandboxExecutor(&agent.SandboxExecutor{Mode: sandbox.ModeRequired})
	t.Cleanup(func() { agent.SetSandboxExecutor(previous) })
	s.engine = &Engine{m: s.m}
	s.engine.SetSandbox(nil, sandbox.ModeRequired, t.TempDir())
	s.wireCustomScopeJudge()
	ctx := s.engine.withTaskSandbox(t.Context(), strconv.FormatInt(in.TaskID, 10))
	info, err := agent.CurrentSandboxRunInfo(ctx)
	if err != nil || info.AllowPublicEgress || len(info.ScopeDomains)+len(info.ScopeCIDRs)+len(info.DenyRules) != 0 {
		t.Fatal("expected an empty, readable egress policy")
	}

	// Use the same policy across the recommendation and the operator grant.
	// The synthetic resolver and terminal dialer never delegate to the OS.
	var lookups, dials int
	ctx = sandbox.WithResolver(ctx, func(_ context.Context, host string) ([]netip.Addr, error) {
		lookups++
		if host != in.RequestedHost {
			t.Fatal("unexpected resolver input")
		}
		return []netip.Addr{netip.MustParseAddr("192.0.2.7")}, nil
	})
	stop := errors.New("synthetic dial boundary")
	dial := agent.SandboxScopeDialContext("fixture", agent.SandboxEgressPolicy(ctx), func(_ context.Context, network, addr string) (net.Conn, error) {
		dials++
		if network != "tcp" || addr != "192.0.2.7:443" {
			t.Fatal("unexpected pinned destination")
		}
		return nil, stop
	})
	tools := agent.NewToolSet(nil, "worker")
	tools.SetTaskID(in.TaskID)
	tools.SetAssetStore(pg.Assets(), pg.Companies())
	var declaration actool.CoreTool
	for _, candidate := range tools.WorkerTools() {
		if candidate.Name() == "network_access" {
			declaration = candidate
			break
		}
	}
	if declaration == nil {
		t.Fatal("worker is missing network_access")
	}
	args, err := json.Marshal(map[string]string{"host": in.RequestedHost, "reason": in.AgentReason})
	if err != nil {
		t.Fatal("could not encode synthetic declaration")
	}
	res, err := declaration.Call(ctx, args, nil)
	var result map[string]any
	if err != nil || res.IsError || json.Unmarshal([]byte(res.Flatten()), &result) != nil {
		t.Fatal("network declaration failed")
	}
	if probe.calls != 1 || result["review_recommendation"] != "allow" || result["model_fallback"] != nil ||
		result["host"] != in.RequestedHost || result["status"] != "approval_pending" ||
		result["connection_attempted"] != false || lookups != 0 || dials != 0 {
		t.Fatal("expected one model recommendation and a pending declaration without network activity")
	}
	rows, err := pg.Assets().ListTaskScope(in.TaskID)
	if err != nil || len(rows) != 1 || rows[0].Source != "agent" || rows[0].ApprovedByOperator ||
		rows[0].Kind != in.RequestedKind || rows[0].Domain != in.RequestedHost {
		t.Fatal("recommendation must persist exactly one unapproved agent row")
	}
	if grants, err := pg.TaskEgressGrants(in.TaskID); err != nil || len(grants) != 0 {
		t.Fatal("model recommendation created an egress grant or grants could not be read")
	}
	addr := net.JoinHostPort(in.RequestedHost, "443")
	if _, err := dial(ctx, "tcp", addr); err == nil || lookups != 0 || dials != 0 {
		t.Fatal("pending recommendation must stop before DNS and dialing")
	}
	// A positive control rules out a permanently broken policy or dialer.
	if _, err := pg.Assets().AddOperatorScope(in.TaskID, in.RequestedKind, in.RequestedHost, "fixture approval"); err != nil {
		t.Fatal("temporary operator approval failed")
	}
	if _, err := dial(ctx, "tcp", addr); !errors.Is(err, stop) || lookups != 1 || dials != 1 {
		t.Fatal("the approved destination did not reach the synthetic dialer exactly once")
	}
}
