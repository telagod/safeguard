package agent

import (
	"context"
	"errors"
	"strings"
	"testing"

	actool "github.com/Autumn-27/norma/tool"
	"github.com/telagod/safeguard/db"
	"github.com/telagod/safeguard/sandbox"
)

func TestAddTaskScopeReviewCanonicalTargets(t *testing.T) {
	for _, tc := range []struct{ kind, input, wantKind, want string }{
		{"subdomain", "https://user@Docs.Lab.Example:8443/notes?extra=hidden#section", "subdomain", "docs.lab.example"},
		{"subdomain", "BÜCHER.example.:443", "subdomain", "xn--bcher-kva.example"},
		{"root_domain", "API.Lab.Example:8443", "root_domain", "lab.example"},
		{"ip", "192.0.2.10:443", "ip", "192.0.2.10"},
		{"ip", "[2001:db8::10]:443", "ip", "2001:db8::10"},
		{"ip", "::ffff:192.0.2.10", "ip", "192.0.2.10"},
		{"ip", "192.0.2.10/32", "ip", "192.0.2.10"},
		{"ip", "192.0.2.0/24", "cidr", "192.0.2.0/24"},
		{"cidr", "192.0.2.10", "ip", "192.0.2.10"},
	} {
		t.Run(tc.input, func(t *testing.T) {
			calls := 0
			ctx := WithSandboxRunInfo(t.Context(), SandboxRunInfo{
				TaskID:             "7",
				ScopeDomains:       []string{"=lab.example"},
				NetworkAccessRules: func(context.Context) ([]db.AssetInterceptRule, error) { return nil, nil },
				NetworkAccessReviewer: func(_ context.Context, taskID int64, kind, value, reason string, _, _ []string) NetworkAccessDecision {
					calls++
					if taskID != 7 || kind != tc.wantKind || value != tc.want || reason != "docs" {
						t.Fatalf("unexpected review: %d %s %q %q", taskID, kind, value, reason)
					}
					return NetworkAccessDecision{Action: "allow", Reason: "relevant"}
				},
			})
			store := &networkOperatorScopeRecorder{}
			entry, err := submitTaskScopeEntry(ctx, store, 7, tc.kind, tc.input, "docs")
			if err != nil || calls != 1 || len(store.rows) != 1 || store.rows[0].Kind != tc.wantKind ||
				store.rows[0].Domain != tc.want || entry["approved_by_operator"] != false || entry["approval_pending"] != true {
				t.Fatalf("err=%v calls=%d entry=%v rows=%+v", err, calls, entry, store.rows)
			}
		})
	}
}

func TestAddTaskScopeReviewRejectsInvalidRequests(t *testing.T) {
	info := SandboxRunInfo{
		TaskID: "7",
		NetworkAccessRules: func(context.Context) ([]db.AssetInterceptRule, error) {
			return []db.AssetInterceptRule{{Enabled: true, Kind: "exact_domain", Pattern: "blocked.example"}}, nil
		},
		DenyRules: []sandbox.EgressDenyRule{{Kind: "exact_domain", Pattern: "denied.example"}},
		NetworkAccessReviewer: func(context.Context, int64, string, string, string, []string, []string) NetworkAccessDecision {
			t.Fatal("invalid or blocked declaration reached reviewer")
			return NetworkAccessDecision{}
		},
	}
	ctx := WithSandboxRunInfo(t.Context(), info)
	store := &networkOperatorScopeRecorder{}
	for _, tc := range []struct{ kind, value, reason string }{
		{"unknown", "docs.lab.example", "docs"},
		{"subdomain", "", "docs"},
		{"subdomain", "bad host", "docs"},
		{"subdomain", "*.lab.example", "docs"},
		{"subdomain", "127.0.0.1", "docs"},
		{"subdomain", "https://blocked.example:443/details", "docs"},
		{"subdomain", "denied.example", "docs"},
		{"root_domain", "api.blocked.example", "docs"},
		{"ip", "::ffff:127.0.0.1", "docs"},
		{"cidr", "127.0.0.1/32", "docs"},
		{"ip", "192.0.2.300", "docs"},
		{"cidr", "192.0.2.0/99", "docs"},
		{"cidr", "192.0.2.10/24", "docs"},
		{"subdomain", "docs.lab.example", " "},
		{"subdomain", "docs.lab.example", strings.Repeat("a", 2001)},
	} {
		if _, err := submitTaskScopeEntry(ctx, store, 7, tc.kind, tc.value, tc.reason); err == nil {
			t.Errorf("accepted %s %q", tc.kind, tc.value)
		}
	}
	for _, setup := range []func(*SandboxRunInfo){
		func(i *SandboxRunInfo) {
			i.TaskID = "8"
			i.RefreshScope = func(context.Context) ([]string, []string, error) {
				t.Fatal("read another task's scope")
				return nil, nil, nil
			}
		},
		func(i *SandboxRunInfo) { i.NetworkAccessRules = nil },
		func(i *SandboxRunInfo) { i.ScopeCIDRs = []string{"bad prefix"} },
		func(i *SandboxRunInfo) {
			i.RefreshScope = func(context.Context) ([]string, []string, error) { return nil, nil, errors.New("offline") }
		},
		func(i *SandboxRunInfo) {
			i.NetworkAccessRules = func(context.Context) ([]db.AssetInterceptRule, error) { return nil, errors.New("offline") }
		},
	} {
		broken := info
		setup(&broken)
		if _, err := submitTaskScopeEntry(WithSandboxRunInfo(t.Context(), broken), store, 7, "subdomain", "docs.lab.example", "docs"); err == nil {
			t.Error("accepted unavailable or mismatched policy")
		}
	}
	if len(store.rows) != 0 {
		t.Fatalf("invalid request persisted: %+v", store.rows)
	}

	// Decoding failures must not process the valid portion of a batch.
	tool := (&ToolSet{taskID: 7, as: &db.AssetStore{}}).addTaskScope()
	for _, invalid := range []string{
		`{"kind":"subdomain","value":"docs.lab.example","reason":"docs","task_id":8}`,
		`{"entries":[{"kind":"subdomain","value":"docs.lab.example"},{"value":5}],"reason":"docs"}`,
	} {
		result, err := tool.Call(ctx, []byte(invalid), &actool.ToolContext{})
		if err == nil && !result.IsError {
			t.Fatalf("accepted malformed input: %s", result.Flatten())
		}
	}
}

func TestAddTaskScopeReviewCoverageOnly(t *testing.T) {
	info := SandboxRunInfo{
		TaskID:             "7",
		ScopeDomains:       []string{"=docs.lab.example", "assets.example"},
		ScopeCIDRs:         []string{"192.0.2.0/24"},
		NetworkAccessRules: func(context.Context) ([]db.AssetInterceptRule, error) { return nil, nil },
		NetworkAccessReviewer: func(context.Context, int64, string, string, string, []string, []string) NetworkAccessDecision {
			t.Fatal("coverage-only entry reached reviewer")
			return NetworkAccessDecision{}
		},
	}
	ctx := WithSandboxRunInfo(t.Context(), info)
	check := func(ctx context.Context, kind, value string) {
		t.Helper()
		store := &networkOperatorScopeRecorder{}
		entry, err := submitTaskScopeEntry(ctx, store, 7, kind, value, "docs")
		if err != nil || len(store.rows) != 1 || entry["approved_by_operator"] != false || entry["approval_pending"] != true {
			t.Fatalf("%s %s: err=%v entry=%v rows=%+v", kind, value, err, entry, store.rows)
		}
	}
	for _, kind := range []string{"company", "collection", "icp", "keyword"} {
		check(ctx, kind, "sample label")
	}
	// Explicit network entries still pass through the policy hook. The
	// server must suppress a redundant model call using the full grant list.
	covered := info
	calls := 0
	covered.NetworkAccessReviewer = func(context.Context, int64, string, string, string, []string, []string) NetworkAccessDecision {
		calls++
		return NetworkAccessDecision{Action: "ask"}
	}
	coveredCtx := WithSandboxRunInfo(t.Context(), covered)
	check(coveredCtx, "subdomain", "docs.lab.example")
	check(coveredCtx, "root_domain", "assets.example")
	check(coveredCtx, "ip", "192.0.2.7")
	check(coveredCtx, "cidr", "192.0.2.0/25")
	if calls != 4 {
		t.Fatalf("explicit declarations invoked %d of 4 policy checks", calls)
	}
	check(t.Context(), "subdomain", "manual.example")

	t.Setenv("SAFEGUARD_WORKER_PUBLIC_EGRESS_NO_APPROVAL", "1")
	info.AllowPublicEgress = true
	ctx = WithSandboxRunInfo(t.Context(), info)
	check(ctx, "subdomain", "public.example")
	store := &networkOperatorScopeRecorder{}
	entry, err := submitTaskScopeEntry(ctx, store, 7, "cidr", "0.0.0.0/0", "docs")
	if err != nil || entry != nil || len(store.rows) != 0 {
		t.Fatalf("broad public range: err=%v entry=%v rows=%+v", err, entry, store.rows)
	}
}
