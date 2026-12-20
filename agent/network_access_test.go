package agent

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"net/netip"
	"strings"
	"testing"

	"github.com/telagod/safeguard/db"
	"github.com/telagod/safeguard/sandbox"
)

type networkScopeRecorder struct {
	rows []db.TaskScope
	err  error
}

func TestNetworkAccessDeniedDoesNotCreateApprovalRequest(t *testing.T) {
	previous := CurrentSandboxExecutor()
	SetSandboxExecutor(&SandboxExecutor{Mode: sandbox.ModeRequired})
	t.Cleanup(func() { SetSandboxExecutor(previous) })
	rules := []db.AssetInterceptRule{{Enabled: true, Kind: "exact_domain", Pattern: "blocked.invalid"}}
	ctx := WithSandboxRunInfo(t.Context(), SandboxRunInfo{TaskID: "7", ScopeDomains: []string{"blocked.invalid"}, NetworkAccessRules: func(context.Context) ([]db.AssetInterceptRule, error) { return rules, nil }})
	store := &networkScopeRecorder{}
	for _, host := range []string{"blocked.invalid", "BLOCKED.INVALID."} {
		in, _ := json.Marshal(map[string]string{"host": host, "reason": "operator task"})
		result, err := declareNetworkAccess(ctx, 7, store, in)
		if err != nil || result.IsError || !strings.Contains(result.Flatten(), `"status":"denied"`) {
			t.Fatalf("%s: %v %s", host, err, result.Flatten())
		}
	}
	if len(store.rows) != 0 {
		t.Fatal("blocked destination created an approval request")
	}
	// An operator policy change, not a repeated declaration, permits access.
	rules = nil
	result, err := declareNetworkAccess(ctx, 7, store, []byte(`{"host":"blocked.invalid","reason":"operator task"}`))
	if err != nil || result.IsError || !strings.Contains(result.Flatten(), `"status":"in_scope"`) || len(store.rows) != 0 {
		t.Fatalf("updated policy: %v %s", err, result.Flatten())
	}
}

func (s *networkScopeRecorder) AddAgentScope(id int64, kind, value, reason, source string) (db.TaskScope, error) {
	r := db.TaskScope{TaskID: id, Kind: kind, Domain: value, Reason: reason, Source: source}
	s.rows = append(s.rows, r)
	return r, s.err
}

func TestNetworkAccessIntentAndAuthority(t *testing.T) {
	previous := CurrentSandboxExecutor()
	SetSandboxExecutor(&SandboxExecutor{Mode: sandbox.ModeRequired})
	t.Cleanup(func() { SetSandboxExecutor(previous) })
	approved := []string{"example.invalid"}
	var refreshErr error
	ctx := WithSandboxRunInfo(t.Context(), SandboxRunInfo{TaskID: "7", NetworkAccessRules: func(context.Context) ([]db.AssetInterceptRule, error) { return nil, nil }, RefreshScope: func(context.Context) ([]string, []string, error) {
		return approved, []string{"198.51.100.0/24"}, refreshErr
	}})
	store := &networkScopeRecorder{}
	for _, host := range []string{"example.invalid", "api.example.invalid", "198.51.100.7"} {
		input, _ := json.Marshal(map[string]string{"host": host, "reason": "operator task"})
		result, err := declareNetworkAccess(ctx, 7, store, input)
		if err != nil || result.IsError || !strings.Contains(result.Flatten(), `"status":"in_scope"`) {
			t.Fatalf("%s: %+v %v", host, result, err)
		}
	}
	if len(store.rows) != 0 {
		t.Fatal("already-approved intent changed scope")
	}
	input := []byte(`{"host":"other.invalid","reason":"operator task"}`)
	result, _ := declareNetworkAccess(ctx, 7, store, input)
	if result.IsError || !strings.Contains(result.Flatten(), `"status":"approval_pending"`) || !strings.Contains(result.Flatten(), "do not retry") {
		t.Fatal(result.Flatten())
	}
	if len(store.rows) != 1 || store.rows[0].ApprovedByOperator || store.rows[0].TaskID != 7 {
		t.Fatalf("bad request: %+v", store.rows)
	}
	// Only a trusted policy update can change the next result.
	approved = append(approved, "other.invalid")
	result, _ = declareNetworkAccess(ctx, 7, store, input)
	if result.IsError || !strings.Contains(result.Flatten(), `"status":"in_scope"`) {
		t.Fatal(result.Flatten())
	}
	refreshErr = errors.New("store offline")
	result, _ = declareNetworkAccess(ctx, 7, store, input)
	if !result.IsError || !strings.Contains(result.Flatten(), "NETWORK_POLICY_UNAVAILABLE") {
		t.Fatal("used stale grant", result.Flatten())
	}
}

func TestNetworkAccessRejectsForgedIdentityAndBroadInputs(t *testing.T) {
	previous := CurrentSandboxExecutor()
	SetSandboxExecutor(&SandboxExecutor{Mode: sandbox.ModeRequired})
	t.Cleanup(func() { SetSandboxExecutor(previous) })
	ctx := WithSandboxRunInfo(t.Context(), SandboxRunInfo{TaskID: "7", NetworkAccessRules: func(context.Context) ([]db.AssetInterceptRule, error) { return nil, nil }})
	store := &networkScopeRecorder{}
	for _, in := range []string{
		fmt.Sprintf(`{"host":%q,"reason":"task"}`, strings.Repeat("a.", 127)+"a"),
		`{"host":".blocked.invalid","reason":"task"}`,
		`{"host":"evil.com?x=1","reason":"task"}`,
		`{"host":"evil.com#frag","reason":"task"}`,
		`{"host":"foo bar","reason":"task"}`,
		`{"host":"a..b.com","reason":"task"}`,
		`{"host":"foo:bar:baz","reason":"task"}`,
		`{"host":"example.com\n","reason":"task"}`,
		`{"host":"example.invalid","reason":"task","task_id":8}`,
		`{"host":"example.invalid","reason":"task","approved":true}`,
		`{"host":"https://example.invalid/a","reason":"task"}`,
		`{"host":"example.invalid:443","reason":"task"}`,
		`{"host":"*.example.invalid","reason":"task"}`,
		`{"host":"198.51.100.0/24","reason":"task"}`,
		`{"host":"example.invalid","reason":""}`,
		`{"host":"example.invalid","reason":"task"} {}`,
	} {
		res, _ := declareNetworkAccess(ctx, 7, store, []byte(in))
		if !res.IsError {
			t.Fatal("accepted", in, res.Flatten())
		}
	}
	res, _ := declareNetworkAccess(ctx, 8, store, []byte(`{"host":"example.invalid","reason":"task"}`))
	if !res.IsError || len(store.rows) != 0 {
		t.Fatal("cross-task request persisted")
	}
	res, _ = declareNetworkAccess(ctx, 7, nil, []byte(`{"host":"example.invalid","reason":"task"}`))
	if !res.IsError || strings.Contains(res.Flatten(), "approval_pending") {
		t.Fatal("fake pending approval")
	}
}

func TestNetworkAccessUnavailablePolicyDoesNotRequest(t *testing.T) {
	previous := CurrentSandboxExecutor()
	SetSandboxExecutor(&SandboxExecutor{Mode: sandbox.ModeRequired})
	t.Cleanup(func() { SetSandboxExecutor(previous) })
	store := &networkScopeRecorder{}
	input := []byte(`{"host":"example.invalid","reason":"operator task"}`)
	for _, info := range []SandboxRunInfo{
		{TaskID: "7"},
		{TaskID: "7", ScopeDomains: []string{"example.invalid"}, NetworkAccessRules: func(context.Context) ([]db.AssetInterceptRule, error) { return nil, errors.New("offline") }},
	} {
		res, _ := declareNetworkAccess(WithSandboxRunInfo(t.Context(), info), 7, store, input)
		if !res.IsError || !strings.Contains(res.Flatten(), "NETWORK_POLICY_UNAVAILABLE") {
			t.Fatal(res.Flatten())
		}
	}
	SetSandboxExecutor(nil)
	res, _ := declareNetworkAccess(t.Context(), 7, store, input)
	if !res.IsError || len(store.rows) != 0 {
		t.Fatal("unavailable policy created request", res.Flatten())
	}
}

func TestNetworkScopeRefreshRebuildsDomainPolicy(t *testing.T) {
	domain := "old.example"
	ctx := WithSandboxRunInfo(t.Context(), SandboxRunInfo{TaskID: "7", ScopeDomains: []string{domain}, RefreshScope: func(context.Context) ([]string, []string, error) {
		return []string{domain}, nil, nil
	}})
	addresses := []netip.Addr{netip.MustParseAddr("2606:4700::1111"), netip.MustParseAddr("1.1.1.1")}
	ctx = sandbox.WithResolver(ctx, func(context.Context, string) ([]netip.Addr, error) { return addresses, nil })
	policy := SandboxEgressPolicy(ctx)
	for _, current := range []string{"old.example", "new.example"} {
		domain = current // Same-sized domain list must still invalidate the old cache.
		host := "sub." + current
		if ip, err := policy.ResolveAndCheck(ctx, host); err != nil || ip.String() != "1.1.1.1" {
			t.Fatalf("refreshed dual-stack scope: %v, %v", ip, err)
		}
		if err := policy.CheckURL(ctx, "https://"+host); err != nil {
			t.Fatal(err)
		}
	}
	if _, err := policy.ResolveAndCheck(ctx, "sub.old.example"); err == nil {
		t.Fatal("dial retained revoked domain")
	}
	if err := policy.CheckURL(ctx, "https://sub.old.example"); err == nil {
		t.Fatal("URL retained revoked domain")
	}
	addresses = addresses[:1]
	if ip, err := policy.ResolveAndCheck(ctx, "new.example"); err != nil || ip != addresses[0] {
		t.Fatalf("refreshed IPv6-only scope: %v, %v", ip, err)
	}
	addresses = append(addresses, netip.MustParseAddr("169.254.169.254"))
	if err := policy.CheckURL(ctx, "https://new.example"); err == nil {
		t.Fatal("refreshed URL allowed a metadata DNS answer")
	}
}

// Upstream retests use ResolveScope; task contexts can carry both callbacks.
// Neither path may lose refreshes or fall back after a checked refresh fails.
func TestNetworkScopeRefreshKeepsUpstreamResolver(t *testing.T) {
	for _, checked := range []bool{false, true} {
		t.Run(fmt.Sprint(checked), func(t *testing.T) {
			cidrs := []string{"198.51.100.7"}
			var readErr error
			info := SandboxRunInfo{TaskID: "7", ScopeCIDRs: []string{"198.51.100.8"}, ResolveScope: func() ([]string, []string) { return nil, cidrs }}
			if checked {
				info.RefreshScope = func(context.Context) ([]string, []string, error) { return nil, cidrs, readErr }
			}
			ctx := WithSandboxRunInfo(t.Context(), info)
			policy := SandboxEgressPolicy(ctx)
			for _, current := range []string{"198.51.100.7", "198.51.100.9"} {
				cidrs = []string{current}
				fresh, err := CurrentSandboxRunInfo(ctx)
				if err != nil || len(fresh.ScopeCIDRs) != 1 || fresh.ScopeCIDRs[0] != current {
					t.Fatalf("refresh: %+v %v", fresh, err)
				}
				if _, err := policy.ResolveAndCheck(ctx, current); err != nil {
					t.Fatal(err)
				}
				if _, err := policy.ResolveAndCheck(ctx, "198.51.100.8"); err == nil {
					t.Fatal("used stale scope")
				}
			}
			if checked {
				readErr = errors.New("store unavailable")
				if _, ok := ResolveSandboxRunInfo(ctx); ok {
					t.Fatal("legacy wrapper hid refresh failure")
				}
				if _, err := policy.ResolveAndCheck(ctx, cidrs[0]); err == nil {
					t.Fatal("fell back to unchecked resolver")
				}
			}
		})
	}
}

func TestNetworkScopeReloadForDNSAndHardDenies(t *testing.T) {
	approved := []string{"old.example"}
	var refreshErr error
	ctx := WithSandboxRunInfo(t.Context(), SandboxRunInfo{TaskID: "7", ScopeDomains: approved, RefreshScope: func(context.Context) ([]string, []string, error) {
		return approved, []string{"198.51.100.0/24"}, refreshErr
	}})
	policy := SandboxEgressPolicy(ctx)
	if !policy.AllowsDomain("old.example") {
		t.Fatal("initial approval missing")
	}
	approved = []string{"new.example"}
	if policy.AllowsDomain("old.example") || !policy.AllowsDomain("new.example") {
		t.Fatal("DNS authorization retained stale scope")
	}
	policy.Never = []netip.Prefix{netip.MustParsePrefix("198.51.100.1/32")}
	resolved := 0
	policy.Resolver = func(context.Context, string) ([]netip.Addr, error) {
		resolved++
		return []netip.Addr{netip.MustParseAddr("198.51.100.1")}, nil
	}
	if _, err := policy.ResolveAndCheck(ctx, "new.example"); err == nil || resolved != 1 {
		t.Fatal("refresh dropped Resolver or Never")
	}
	refreshErr = errors.New("offline")
	if policy.AllowsDomain("new.example") {
		t.Fatal("failed refresh allowed DNS")
	}
}

func TestNetworkAccessNeverDeniedAndIDN(t *testing.T) {
	previous := CurrentSandboxExecutor()
	SetSandboxExecutor(&SandboxExecutor{Mode: sandbox.ModeRequired})
	t.Cleanup(func() { SetSandboxExecutor(previous) })
	ctx := WithSandboxRunInfo(t.Context(), SandboxRunInfo{TaskID: "7", ScopeCIDRs: []string{"0.0.0.0/0", "::/0"}, NetworkAccessRules: func(context.Context) ([]db.AssetInterceptRule, error) { return nil, nil }})
	store := &networkScopeRecorder{}
	for _, host := range []string{"127.0.0.1", "169.254.169.254", "100.100.100.200", "168.63.129.16", "::1", "fd00:ec2::254", "fd20:ce::254", "::ffff:169.254.169.254", "64:ff9b::a9fe:a9fe"} {
		in, _ := json.Marshal(map[string]string{"host": host, "reason": "task"})
		result, err := declareNetworkAccess(ctx, 7, store, in)
		if err != nil || result.IsError || !strings.Contains(result.Flatten(), `"status":"denied"`) {
			t.Fatalf("%s: %v %s", host, err, result.Flatten())
		}
	}
	if len(store.rows) != 0 {
		t.Fatal("hard deny created an approval request")
	}
	for _, host := range []string{"bücher.invalid", "xn--bcher-kva.invalid"} {
		in, _ := json.Marshal(map[string]string{"host": host, "reason": "task"})
		result, err := declareNetworkAccess(ctx, 7, store, in)
		if err != nil || result.IsError || !strings.Contains(result.Flatten(), `"host":"xn--bcher-kva.invalid"`) {
			t.Fatalf("%s: %v %s", host, err, result.Flatten())
		}
	}
}

type networkOperatorScopeRecorder struct {
	networkScopeRecorder
}

func (s *networkOperatorScopeRecorder) AddOperatorScope(id int64, kind, value, reason string) (db.TaskScope, error) {
	r := db.TaskScope{TaskID: id, Kind: kind, Domain: value, Reason: reason, Source: "manual", ApprovedByOperator: true}
	s.rows = append(s.rows, r)
	return r, s.err
}

func TestNetworkAccessReviewerDecisions(t *testing.T) {
	previous := CurrentSandboxExecutor()
	SetSandboxExecutor(&SandboxExecutor{Mode: sandbox.ModeRequired})
	t.Cleanup(func() { SetSandboxExecutor(previous) })

	rules := []db.AssetInterceptRule{{Enabled: true, Kind: "exact_domain", Pattern: "blocked.invalid"}}
	var decision NetworkAccessDecision
	var calls int
	ctx := WithSandboxRunInfo(t.Context(), SandboxRunInfo{
		TaskID:       "7",
		ScopeDomains: []string{"already.invalid"},
		NetworkAccessRules: func(context.Context) ([]db.AssetInterceptRule, error) {
			return rules, nil
		},
		NetworkAccessReviewer: func(_ context.Context, taskID int64, kind, host, reason string, scopeDomains, scopeCIDRs []string) NetworkAccessDecision {
			calls++
			return decision
		},
	})

	// 1. A recommendation remains pending even on a store with operator methods.
	opStore := &networkOperatorScopeRecorder{}
	decision = NetworkAccessDecision{Action: "allow", Reason: "public OSINT search source"}
	res, err := declareNetworkAccess(ctx, 7, opStore, []byte(`{"host":"github.com","reason":"search leaked keys"}`))
	if err != nil || res.IsError || !strings.Contains(res.Flatten(), `"status":"approval_pending"`) || strings.Contains(res.Flatten(), `"approved_by"`) || !strings.Contains(res.Flatten(), `"review_recommendation":"allow"`) {
		t.Fatalf("allow verdict: err=%v out=%s", err, res.Flatten())
	}
	if calls != 1 || len(opStore.rows) != 1 || opStore.rows[0].ApprovedByOperator || opStore.rows[0].Source != "agent" {
		t.Fatalf("allow persistence mismatch: calls=%d rows=%+v", calls, opStore.rows)
	}

	// 2. deny writes nothing to task_scope and returns denied.
	opStore.rows = nil
	decision = NetworkAccessDecision{Action: "deny", Reason: "suspicious callback endpoint"}
	res, err = declareNetworkAccess(ctx, 7, opStore, []byte(`{"host":"webhook.site","reason":"exfil test"}`))
	if err != nil || res.IsError || !strings.Contains(res.Flatten(), `"status":"denied"`) || !strings.Contains(res.Flatten(), `"decided_by":"ai_judge"`) {
		t.Fatalf("deny verdict: err=%v out=%s", err, res.Flatten())
	}
	if calls != 2 || len(opStore.rows) != 0 {
		t.Fatalf("deny should not write task_scope: calls=%d rows=%+v", calls, opStore.rows)
	}

	// 3. ask / empty / unrecognized falls back to AddAgentScope (approved_by_operator=false).
	for _, verdict := range []NetworkAccessDecision{
		{Action: "ask", Reason: "needs operator review"},
		{Action: "", Reason: ""},
		{Action: "bogus", Reason: "unexpected"},
	} {
		opStore.rows = nil
		decision = verdict
		res, err = declareNetworkAccess(ctx, 7, opStore, []byte(`{"host":"unknown.invalid","reason":"check destination"}`))
		if err != nil || res.IsError || !strings.Contains(res.Flatten(), `"status":"approval_pending"`) {
			t.Fatalf("fallback verdict %+v: err=%v out=%s", verdict, err, res.Flatten())
		}
		if len(opStore.rows) != 1 || opStore.rows[0].ApprovedByOperator {
			t.Fatalf("fallback must remain unapproved: %+v", opStore.rows)
		}
	}

	// 4. Hard-denied IPs, operator block rules, and already in-scope hosts never invoke reviewer.
	callsBefore := calls
	decision = NetworkAccessDecision{Action: "allow", Reason: "must not override"}
	for _, host := range []string{"169.254.169.254", "127.0.0.1", "blocked.invalid", "already.invalid"} {
		opStore.rows = nil
		in, _ := json.Marshal(map[string]string{"host": host, "reason": "task"})
		res, err = declareNetworkAccess(ctx, 7, opStore, in)
		if err != nil || res.IsError {
			t.Fatalf("precheck %s: err=%v out=%s", host, err, res.Flatten())
		}
		if host == "already.invalid" {
			if !strings.Contains(res.Flatten(), `"status":"in_scope"`) {
				t.Fatalf("in_scope %s: %s", host, res.Flatten())
			}
		} else if !strings.Contains(res.Flatten(), `"status":"denied"`) {
			t.Fatalf("blocked %s: %s", host, res.Flatten())
		}
		if len(opStore.rows) != 0 {
			t.Fatalf("precheck %s wrote rows: %+v", host, opStore.rows)
		}
	}
	if calls != callsBefore {
		t.Fatalf("reviewer invoked on pre-checked hosts: before=%d after=%d", callsBefore, calls)
	}

	// 5. A coverage-only store returns the same pending status.
	basicStore := &networkScopeRecorder{}
	decision = NetworkAccessDecision{Action: "allow", Reason: "ok"}
	res, err = declareNetworkAccess(ctx, 7, basicStore, []byte(`{"host":"example.org","reason":"need docs"}`))
	if err != nil || res.IsError || !strings.Contains(res.Flatten(), `"status":"approval_pending"`) {
		t.Fatalf("missing operator store fallback: err=%v out=%s", err, res.Flatten())
	}
	if len(basicStore.rows) != 1 || basicStore.rows[0].ApprovedByOperator {
		t.Fatalf("missing operator store should record unapproved agent row: %+v", basicStore.rows)
	}
}

func TestNetworkAccessFailurePolicyAttribution(t *testing.T) {
	previous := CurrentSandboxExecutor()
	SetSandboxExecutor(&SandboxExecutor{Mode: sandbox.ModeRequired})
	t.Cleanup(func() { SetSandboxExecutor(previous) })

	for _, action := range []string{"allow", "ask", "deny"} {
		t.Run(action, func(t *testing.T) {
			decision := NetworkAccessDecision{Action: action, Reason: "review unavailable", ModelFallback: true}
			ctx := WithSandboxRunInfo(t.Context(), SandboxRunInfo{
				TaskID:             "7",
				NetworkAccessRules: func(context.Context) ([]db.AssetInterceptRule, error) { return nil, nil },
				NetworkAccessReviewer: func(context.Context, int64, string, string, string, []string, []string) NetworkAccessDecision {
					return decision
				},
			})
			store := &networkOperatorScopeRecorder{}
			res, err := declareNetworkAccess(ctx, 7, store, []byte(`{"host":"docs.lab.example","reason":"read public documentation"}`))
			if err != nil || res.IsError {
				t.Fatalf("declaration failed: %v %s", err, res.Flatten())
			}
			var result map[string]any
			if err := json.Unmarshal([]byte(res.Flatten()), &result); err != nil {
				t.Fatal(err)
			}
			if result["model_fallback"] != true || result["fail_action"] != action || result["review_reason"] != decision.Reason ||
				result["review_recommendation"] != nil || result["connection_attempted"] != false {
				t.Fatalf("incorrect failure policy attribution: %v", result)
			}
			if action == "deny" {
				if result["status"] != "denied" || result["decided_by"] != "failure_policy" ||
					!strings.Contains(res.Flatten(), "denied by scope review failure policy") || len(store.rows) != 0 {
					t.Fatalf("policy denial: result=%v rows=%+v", result, store.rows)
				}
				return
			}
			want := "Network access requested (scope review failure policy " + action + ", operator review pending): read public documentation [review unavailable]"
			if result["status"] != "approval_pending" || result["decided_by"] != nil || len(store.rows) != 1 ||
				store.rows[0].ApprovedByOperator || store.rows[0].Source != "agent" || store.rows[0].Reason != want {
				t.Fatalf("pending request: result=%v rows=%+v", result, store.rows)
			}
		})
	}
}

func TestTaskScopeReviewAttribution(t *testing.T) {
	for _, tc := range []struct {
		action   string
		fallback bool
		want     string
	}{
		{"allow", true, "Task scope requested (scope review failure policy allow, operator review pending): docs [detail]"},
		{"ask", true, "Task scope requested (scope review failure policy ask, operator review pending): docs [detail]"},
		{"deny", true, "denied by scope review failure policy: detail"},
		{"allow", false, "Task scope requested (AI recommendation, operator review pending): docs [detail]"},
		{"ask", false, "docs"},
		{"deny", false, "denied by AI scope judge: detail"},
		{"", false, "docs"},
	} {
		t.Run(fmt.Sprintf("%s/fallback=%t", tc.action, tc.fallback), func(t *testing.T) {
			store := &networkOperatorScopeRecorder{}
			verdict := NetworkAccessDecision{Action: tc.action, Reason: "detail", ModelFallback: tc.fallback}
			entry, err := recordTaskScopeEntry(store, 7, "subdomain", "docs.lab.example", "docs", verdict)
			if tc.action == "deny" {
				if err == nil || err.Error() != tc.want || entry != nil || len(store.rows) != 0 {
					t.Fatalf("denial: err=%v entry=%v rows=%+v", err, entry, store.rows)
				}
				return
			}
			if err != nil || len(store.rows) != 1 || store.rows[0].Reason != tc.want || store.rows[0].Source != "agent" ||
				entry["reason"] != tc.want || entry["approval_pending"] != true || entry["approved_by_operator"] != false {
				t.Fatalf("pending request: err=%v entry=%v rows=%+v", err, entry, store.rows)
			}
			if tc.fallback {
				if entry["model_fallback"] != true || entry["fail_action"] != tc.action {
					t.Fatalf("missing failure policy details: %v", entry)
				}
			} else if entry["model_fallback"] != nil || entry["fail_action"] != nil {
				t.Fatalf("unexpected failure policy details: %v", entry)
			}
		})
	}
}

func TestNetworkAccessPublicEgressNoApproval(t *testing.T) {
	previous := CurrentSandboxExecutor()
	SetSandboxExecutor(&SandboxExecutor{Mode: sandbox.ModeRequired})
	t.Cleanup(func() { SetSandboxExecutor(previous) })

	rules := []db.AssetInterceptRule{{Enabled: true, Kind: "fuzzy_domain", Pattern: ".gov.cn"}}
	reviewerCalls := 0
	ctx := WithSandboxRunInfo(t.Context(), SandboxRunInfo{
		TaskID:            "7",
		AllowPublicEgress: true,
		DenyRules:         []sandbox.EgressDenyRule{{Kind: "fuzzy_domain", Pattern: ".gov.cn"}},
		NetworkAccessRules: func(context.Context) ([]db.AssetInterceptRule, error) {
			return rules, nil
		},
		NetworkAccessReviewer: func(_ context.Context, _ int64, _, _, _ string, _, _ []string) NetworkAccessDecision {
			reviewerCalls++
			return NetworkAccessDecision{Action: "ask", Reason: "should not be called for public targets"}
		},
	})
	store := &networkOperatorScopeRecorder{}

	// Public domain and public IP pass immediately without invoking reviewer or queueing approval.
	for _, host := range []string{"api.github.com", "8.8.8.8"} {
		in, _ := json.Marshal(map[string]string{"host": host, "reason": "public probe"})
		res, err := declareNetworkAccess(ctx, 7, store, in)
		if err != nil || res.IsError || !strings.Contains(resultString(res), `"status":"in_scope"`) {
			t.Fatalf("public host %s: err=%v out=%s", host, err, res.Flatten())
		}
	}
	if reviewerCalls != 0 || len(store.rows) != 0 {
		t.Fatalf("public egress should pass without reviewer or scope rows: calls=%d rows=%+v", reviewerCalls, store.rows)
	}

	// Blocked domain still returns denied.
	res, err := declareNetworkAccess(ctx, 7, store, []byte(`{"host":"www.gov.cn","reason":"check"}`))
	if err != nil || res.IsError || !strings.Contains(resultString(res), `"status":"denied"`) {
		t.Fatalf("blocked .gov.cn: err=%v out=%s", err, res.Flatten())
	}

	// Private / metadata IP still denied/gated, never auto-allowed by AllowPublicEgress.
	res, err = declareNetworkAccess(ctx, 7, store, []byte(`{"host":"10.0.0.5","reason":"internal"}`))
	if err != nil || res.IsError || !strings.Contains(resultString(res), `"status":"approval_pending"`) {
		t.Fatalf("private IP should remain gated: err=%v out=%s", err, res.Flatten())
	}
	if reviewerCalls != 1 {
		t.Fatalf("private IP should have hit reviewer once, got %d", reviewerCalls)
	}

	// Env kill-switch disables public egress bypass immediately.
	t.Setenv("SAFEGUARD_WORKER_PUBLIC_EGRESS_NO_APPROVAL", "0")
	infoCur, err := CurrentSandboxRunInfo(ctx)
	if err != nil || infoCur.AllowPublicEgress {
		t.Fatalf("CurrentSandboxRunInfo kill-switch failed: info=%+v err=%v", infoCur, err)
	}
}

func resultString(r interface{ Flatten() string }) string { return r.Flatten() }
