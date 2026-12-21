package server

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"iter"
	"slices"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"github.com/Autumn-27/norma/llm"
	"github.com/telagod/safeguard/agent"
	"github.com/telagod/safeguard/db"
	"github.com/telagod/safeguard/intercept"
	"github.com/telagod/safeguard/lang"
)

func TestScopeJudgeCacheDistinctFields(t *testing.T) {
	// Delimiters and empty entries once aliased different scopes.
	for _, pair := range [][2]string{
		{computeScopeDigest([]string{"a,b"}, nil, 3, "en"), computeScopeDigest([]string{"a", "b"}, nil, 3, "en")},
		{computeScopeDigest([]string{"a|b"}, []string{"c"}, 3, "en"), computeScopeDigest([]string{"a"}, []string{"b|c"}, 3, "en")},
		{computeScopeDigest(nil, []string{""}, 3, "en"), computeScopeDigest(nil, nil, 3, "en")},
		{scopePartsDigest("a|b", "c"), scopePartsDigest("a", "b|c")},
	} {
		if pair[0] == pair[1] {
			t.Fatal("cache identities merged distinct inputs")
		}
	}
	in := scopeJudgeInput{
		TaskID: 8, TaskName: strings.Repeat("名", 160), TaskGoal: strings.Repeat("g", 800),
		TaskDescription: strings.Repeat("d", 400), AgentReason: strings.Repeat("r", 500),
		RequestedHost: "review.invalid", RequestedKind: "subdomain",
		ApprovedScopeDomains: make([]string, 41), ApprovedScopeCIDRs: make([]string, 41),
	}
	in.ApprovedScopeDomains[0], in.ApprovedScopeDomains[1] = "b.invalid", "a.invalid"
	in.ApprovedScopeCIDRs[0] = "192.0.2.0/24"
	key := func(input scopeJudgeInput) (string, string) {
		t.Helper()
		body, err := input.modelJSON()
		if err != nil {
			t.Fatal(err)
		}
		digest := fmt.Sprintf("%x", sha256.Sum256(body))
		return input.cacheKey(t.Context(), intercept.JudgeConfig{}, 1, 2, "en", "policy", digest), digest
	}
	base, body := key(in)
	if in.ApprovedScopeDomains[0] != "b.invalid" {
		t.Fatal("scope digest mutated caller-owned order")
	}
	for _, change := range []func(*scopeJudgeInput){
		func(v *scopeJudgeInput) { v.TaskName += "x" },
		func(v *scopeJudgeInput) { v.TaskGoal += "x" },
		func(v *scopeJudgeInput) { v.TaskDescription += "x" },
		func(v *scopeJudgeInput) { v.AgentReason += "x" },
		func(v *scopeJudgeInput) { v.ApprovedScopeDomains[40] = "more.invalid" },
		func(v *scopeJudgeInput) { v.ApprovedScopeCIDRs[40] = "198.51.100.0/24" },
	} {
		modified := in
		modified.ApprovedScopeDomains = slices.Clone(in.ApprovedScopeDomains)
		modified.ApprovedScopeCIDRs = slices.Clone(in.ApprovedScopeCIDRs)
		change(&modified)
		if got, clipped := key(modified); got == base || clipped != body {
			t.Fatal("full declaration must distinguish changes outside model limits")
		}
	}
	// Equal sets can still produce different model requests.
	in.ApprovedScopeDomains[0], in.ApprovedScopeDomains[1] = in.ApprovedScopeDomains[1], in.ApprovedScopeDomains[0]
	if got, reordered := key(in); got == base || reordered == body {
		t.Fatal("cache did not follow the actual model request")
	}
}

func TestScopeJudgeCacheImmutableAndBounded(t *testing.T) {
	s := &Server{}
	now := time.Unix(1_700_000_000, 0)
	dec := agent.NetworkAccessDecision{Action: "allow", Reason: "reviewed"}
	first := scopePartsDigest("first")
	s.putCachedScopeAllow(first, dec, now)
	dec.Reason = "changed"
	got, ok := s.getCachedScopeAllow(first, now)
	if !ok || got.Reason != "reviewed" {
		t.Fatal("caller mutation affected cached decision")
	}
	got.Reason = "changed again"
	if next, ok := s.getCachedScopeAllow(first, now); !ok || next.Reason != "reviewed" {
		t.Fatal("returned decision shared mutable state with cache")
	}
	if _, ok := s.getCachedScopeAllow(first, now.Add(scopeJudgeCacheTTL)); ok {
		t.Fatal("cache survived its expiration instant")
	}
	generation := s.scopeProviderGeneration()
	ctx, cancel := context.WithCancel(t.Context())
	cancel()
	if s.commitScopeAllow(ctx, generation, 0, first, dec, now) {
		t.Fatal("canceled approval published")
	}
	s.invalidateProfileAgents()
	if s.commitScopeAllow(t.Context(), generation, 0, first, dec, now) || len(s.scopeJudgeCache) != 0 {
		t.Fatal("replaced provider published a stale approval")
	}
	for i := 0; i <= scopeJudgeCacheMaxEntries; i++ {
		s.putCachedScopeAllow(scopePartsDigest(fmt.Sprint(i)), dec, now.Add(time.Duration(i)))
	}
	if _, ok := s.getCachedScopeAllow(scopePartsDigest("0"), now.Add(time.Second)); ok || len(s.scopeJudgeCache) != scopeJudgeCacheMaxEntries {
		t.Fatal("cache failed to evict its oldest decision")
	}
}

type scopeCacheProvider struct {
	scriptedLLMProvider
	request llm.CompletionRequest
	after   func()
}

func (p *scopeCacheProvider) Stream(ctx context.Context, req llm.CompletionRequest) iter.Seq2[llm.StreamEvent, error] {
	p.request = req
	return func(yield func(llm.StreamEvent, error) bool) {
		p.scriptedLLMProvider.Stream(ctx, req)(yield)
		if p.after != nil {
			p.after()
		}
	}
}

// Temporary tables on one PostgreSQL session keep profiles, task data, settings
// and audit rows local to this fixture. Both profiles use in-memory streams.
func scopeCacheFixture(t *testing.T) (*Server, *scopeCacheProvider) {
	t.Helper()
	t.Setenv(envScopeAIReview, "")
	dsn, _, err := db.DSN()
	if err != nil {
		db.SkipPGUnavailable(t, err)
	}
	pg, err := db.Open(dsn)
	if err != nil {
		db.SkipPGUnavailable(t, err)
	}
	t.Cleanup(func() { pg.Close() })
	pg.SetMaxOpenConns(1)
	pg.SetConnMaxLifetime(0)
	pg.SetConnMaxIdleTime(0)
	_, err = pg.Exec(`
CREATE TEMP TABLE settings (LIKE settings INCLUDING DEFAULTS INCLUDING INDEXES);
INSERT INTO pg_temp.settings(key,value) VALUES ('llm_judge_scope_review','true');
CREATE TEMP TABLE llm_profiles (LIKE llm_profiles INCLUDING DEFAULTS);
CREATE TEMP TABLE intercept_pending (LIKE intercept_pending INCLUDING DEFAULTS);
ALTER TABLE pg_temp.intercept_pending ALTER COLUMN id SET DEFAULT 1;
CREATE TEMP TABLE tasks (id bigint PRIMARY KEY, name text, goal text, description text, deleted_at timestamptz);
INSERT INTO pg_temp.tasks VALUES (42,'fixture','goal','description',NULL);
INSERT INTO pg_temp.llm_profiles(id,name,model,format,is_default) VALUES
	(1,'first','fixture A','ollama',true), (2,'second','fixture B','ollama',false);
SET search_path TO pg_temp;`)
	if err != nil {
		t.Fatal(err)
	}
	p := &scopeCacheProvider{}
	p.events = []llm.StreamEvent{
		{Type: llm.SETextDelta, Text: `{"decision":"allow","reason":"reviewed"}`},
		{Type: llm.SEMessageStop},
	}
	s := &Server{
		m:             &Manager{pg: pg, interceptor: intercept.New(pg), outputLang: lang.EN},
		provByProfile: map[int64]*provEntry{1: {prov: p}, 2: {prov: p}},
	}
	return s, p
}

func TestScopeReviewRequiresOptIn(t *testing.T) {
	s, p := scopeCacheFixture(t)
	if _, err := s.m.pg.Exec(`DELETE FROM settings WHERE key='llm_judge_scope_review'`); err != nil {
		t.Fatal(err)
	}
	cfg, err := s.m.interceptor.GetJudgeConfigContext(t.Context())
	if err != nil || cfg.Enabled || cfg.ScopeReviewEnabled {
		t.Fatal("model review enabled without an explicit setting")
	}
	review := func() agent.NetworkAccessDecision {
		return s.reviewNetworkAccessScope(t.Context(), 42, "subdomain", "review.invalid", "fixture", nil, nil)
	}
	if got := review(); got.Action != "ask" || p.calls != 0 {
		t.Fatal("default scope review consulted the model or skipped manual approval")
	}
	cfg.ScopeReviewEnabled = true
	if err := s.m.interceptor.SetJudgeConfig(cfg); err != nil {
		t.Fatal(err)
	}
	if got := review(); got.Action != "allow" || p.calls != 1 {
		t.Fatal("explicitly enabled scope review did not consult the model")
	}
	cfg.ScopeReviewEnabled = false
	if err := s.m.interceptor.SetJudgeConfig(cfg); err != nil {
		t.Fatal(err)
	}
	if got := review(); got.Action != "ask" || p.calls != 1 {
		t.Fatal("disabled scope review reused a model approval")
	}
}

func TestScopeJudgeCacheBindsSyntheticRequest(t *testing.T) {
	s, p := scopeCacheFixture(t)
	pg := s.m.pg
	ctx := t.Context()
	reason := "initial"
	review := func(c context.Context) agent.NetworkAccessDecision {
		return s.reviewNetworkAccessScope(c, 42, "subdomain", "review.invalid", reason, nil, nil)
	}
	check := func(wantCalls int) {
		t.Helper()
		for range 2 {
			if got := review(ctx); got.Action != "allow" || got.Reason != "reviewed" || p.calls != wantCalls {
				t.Fatalf("decision %q, model calls %d, want one call per distinct request (%d)", got.Action, p.calls, wantCalls)
			}
		}
	}
	check(1)
	canceled, cancel := context.WithCancel(ctx)
	cancel()
	if got := review(canceled); got.Action != "ask" || p.calls != 1 {
		t.Fatal("canceled caller consumed an existing allow")
	}
	reason = "changed"
	check(2)
	for i, values := range [][3]string{{"new", "goal", "description"}, {"new", "new", "description"}, {"new", "new", "new"}} {
		if _, err := pg.Exec(`UPDATE pg_temp.tasks SET name=$1, goal=$2, description=$3 WHERE id=42`, values[0], values[1], values[2]); err != nil {
			t.Fatal(err)
		}
		check(i + 3)
	}
	var got scopeJudgeInput
	if err := json.Unmarshal([]byte(p.request.Messages[0].Content[0].Text), &got); err != nil || got.TaskName != "new" || got.TaskDescription != "new" || got.TaskGoal != "new" || got.AgentReason != reason {
		t.Fatal("cache missed but stale request was sent")
	}
	s.m.langMu.Lock()
	s.m.outputLang = lang.JA
	s.m.langMu.Unlock()
	check(6)
	if !strings.Contains(p.request.System[0], lang.PromptName(lang.JA)) {
		t.Fatal("model prompt did not use selected language")
	}
	if err := pg.SetActiveProfile(2); err != nil {
		t.Fatal(err)
	}
	check(7)
	cfg := s.m.interceptor.GetJudgeConfig()
	cfg.ProfileID = 2
	if err := s.m.interceptor.SetJudgeConfig(cfg); err != nil {
		t.Fatal(err)
	}
	check(8)
	cfg.FailAction = "deny"
	if err := s.m.interceptor.SetJudgeConfig(cfg); err != nil {
		t.Fatal(err)
	}
	check(9)
	ctx = intercept.WithConvID(ctx, 7)
	check(10)
	ctx = intercept.WithTargetScope(ctx, intercept.TargetScope{TaskID: "42"})
	check(11)
	s.invalidateProfileAgents()
	s.provByProfile[2] = &provEntry{prov: p}
	check(12)
	ctx = intercept.WithRuntimeEgress(ctx)
	check(13)
	ctx = agent.WithSandboxRunInfo(ctx, agent.SandboxRunInfo{TaskID: "42", RunDir: "i1"})
	check(14)
	ctx = agent.WithSandboxIntent(ctx, 2)
	check(15)
	ctx = intercept.WithStatefulActor(ctx, "42", 2)
	check(16)
	ctx = intercept.WithStatefulActor(ctx, "42", 3)
	check(17)
	if len(s.scopeJudgeCache) != 17 {
		t.Fatal("unexpected number of scope cache entries")
	}
	for key := range s.scopeJudgeCache {
		if raw, err := hex.DecodeString(key); err != nil || len(raw) != sha256.Size {
			t.Fatal("cache stored an unhashed key")
		}
	}
	var auditCount int
	if err := pg.QueryRow(`SELECT count(*) FROM pg_temp.intercept_pending WHERE status='allowed'`).Scan(&auditCount); err != nil || auditCount != 17 {
		t.Fatal("audit rows must correspond to actual reviews")
	}
	t.Setenv(envScopeAIReview, "off")
	if got := review(ctx); got.Action != "ask" || p.calls != 17 {
		t.Fatal("disabled scope review reused a previous approval")
	}
	t.Setenv(envScopeAIReview, "")
	if _, err := pg.Exec(`UPDATE pg_temp.tasks SET deleted_at=now() WHERE id=42`); err != nil {
		t.Fatal(err)
	}
	if got := review(ctx); got.Action != "ask" || p.calls != 17 {
		t.Fatal("unavailable task reused a previous approval")
	}
}

func TestScopeJudgeCacheExcludesFailedAndStaleReplies(t *testing.T) {
	s, p := scopeCacheFixture(t)
	cfg := s.m.interceptor.GetJudgeConfig()
	cfg.FailAction = "allow"
	if err := s.m.interceptor.SetJudgeConfig(cfg); err != nil {
		t.Fatal(err)
	}
	review := func(ctx context.Context, action string) {
		t.Helper()
		got := s.reviewNetworkAccessScope(ctx, 42, "subdomain", "review.invalid", "fixture", nil, nil)
		// Only the three explicit failure-policy cases below return allow.
		if got.Action != action || got.ModelFallback != (action == "allow") || len(s.scopeJudgeCache) != 0 {
			t.Fatalf("unexpected provenance, action %q, want %q and no cached approvals", got.Action, action)
		}
	}
	reply := p.events[0].Text
	p.err = errors.New("stream failed after a complete verdict")
	review(t.Context(), "allow") // explicit failure policy only
	p.err = nil
	events := p.events
	p.events = events[:1] // complete JSON, missing stream terminator
	review(t.Context(), "allow")
	p.events = events
	p.events[0].Text = reply + reply
	review(t.Context(), "allow")
	for _, action := range []string{"deny", "ask"} {
		p.events[0].Text = strings.Replace(reply, "allow", action, 1)
		review(t.Context(), action)
	}
	p.events[0].Text = reply
	ctx, cancel := context.WithCancel(t.Context())
	defer cancel()
	p.after = cancel
	review(ctx, "ask")
	p.after = s.invalidateProfileAgents
	review(t.Context(), "ask")
	if p.calls != 7 {
		t.Fatalf("unexpected provider call count %d", p.calls)
	}
	var auditCount int
	if err := s.m.pg.QueryRow(`SELECT count(*) FROM pg_temp.intercept_pending WHERE status='allowed'`).Scan(&auditCount); err != nil || auditCount != 0 {
		t.Fatal("fallback or stale result was recorded as a successful model approval")
	}
}

func TestScopeJudgeRequiresCompleteDeclaration(t *testing.T) {
	s, p := scopeCacheFixture(t)
	cfg := s.m.interceptor.GetJudgeConfig()
	cfg.FailAction = "allow"
	if err := s.m.interceptor.SetJudgeConfig(cfg); err != nil {
		t.Fatal(err)
	}
	full := [4]string{strings.Repeat("字", 160), strings.Repeat("字", 800), strings.Repeat("字", 400), strings.Repeat("字", 500)}
	review := func(fields [4]string) agent.NetworkAccessDecision {
		t.Helper()
		if _, err := s.m.pg.Exec(`UPDATE pg_temp.tasks SET name=$1, goal=$2, description=$3 WHERE id=42`, fields[0], fields[1], fields[2]); err != nil {
			t.Fatal(err)
		}
		return s.reviewNetworkAccessScope(t.Context(), 42, "subdomain", "reference.example", fields[3], nil, nil)
	}
	if got := review(full); got.ModelFallback || got.Action != "allow" || p.calls != 1 || len(s.scopeJudgeCache) != 1 {
		t.Fatal("a complete declaration at the rune limits failed review")
	}
	for i := range full {
		changed := full
		changed[i] += "禁"
		if got := review(changed); got.ModelFallback || got.Action != "ask" || p.calls != 1 || len(s.scopeJudgeCache) != 1 {
			t.Fatalf("field %d was truncated into an approval or a failure policy", i)
		}
	}
	full[3] = "a\xffb"
	if got := review(full); got.Action != "ask" || got.ModelFallback || p.calls != 1 {
		t.Fatal("invalid reason was silently rewritten for review")
	}
	var count int
	if err := s.m.pg.QueryRow(`SELECT count(*) FROM pg_temp.intercept_pending`).Scan(&count); err != nil || count != 1 {
		t.Fatal("only the complete declaration should have been recorded as an AI decision")
	}
}

func TestScopeJudgeChecksFullGrantsBeforeModel(t *testing.T) {
	s, p := scopeCacheFixture(t)
	domains := make([]string, 40)
	cidrs := make([]string, 40)
	for i := range domains {
		domains[i] = fmt.Sprintf("section-%d.example", i)
		cidrs[i] = fmt.Sprintf("198.51.100.%d/32", i)
	}
	domains = append(domains, "=docs.lab.example", "assets.example")
	cidrs = append(cidrs, "192.0.2.0/24")
	review := func(kind, value string) agent.NetworkAccessDecision {
		return s.reviewNetworkAccessScope(t.Context(), 42, kind, value, "reference", domains, cidrs)
	}
	for _, tc := range []struct{ kind, value string }{
		{"subdomain", "docs.lab.example"}, {"root_domain", "assets.example"},
		{"subdomain", "a.assets.example"}, {"ip", "192.0.2.7"}, {"cidr", "192.0.2.0/25"},
	} {
		if got := review(tc.kind, tc.value); got.Action != "ask" || got.ModelFallback || p.calls != 0 || len(s.scopeJudgeCache) != 0 {
			t.Fatal("existing operator grant sent to model or presented as its decision")
		}
	}
	for i, tc := range []struct{ kind, value string }{
		{"subdomain", "more.docs.lab.example"}, {"root_domain", "docs.lab.example"}, {"cidr", "192.0.2.0/23"},
	} {
		if got := review(tc.kind, tc.value); got.Action != "allow" || got.ModelFallback || p.calls != i+1 {
			t.Fatal("a narrower grant suppressed review of an expansion")
		}
	}
}

func TestScopeJudgeRetiresApprovalOnConcurrentEdit(t *testing.T) {
	for _, tc := range []string{"policy", "task", "removed"} {
		t.Run(tc, func(t *testing.T) {
			s, p := scopeCacheFixture(t)
			p.after = func() {
				switch tc {
				case "policy":
					cfg := s.m.interceptor.GetJudgeConfig()
					cfg.ScopeReviewEnabled = false
					if err := s.m.interceptor.SetJudgeConfig(cfg); err != nil {
						t.Fatal(err)
					}
				case "task":
					if _, err := s.m.pg.Exec(`UPDATE pg_temp.tasks SET goal='edited' WHERE id=42`); err != nil {
						t.Fatal(err)
					}
				case "removed":
					if _, err := s.m.pg.Exec(`DELETE FROM pg_temp.tasks WHERE id=42`); err != nil {
						t.Fatal(err)
					}
				}
			}
			dec := s.reviewNetworkAccessScope(t.Context(), 42, "subdomain", "review.invalid", "fixture", nil, nil)
			if dec.Action != "ask" || p.calls != 1 || len(s.scopeJudgeCache) != 0 {
				t.Fatal("stale approval was published")
			}
			var allowed int
			if err := s.m.pg.QueryRow(`SELECT count(*) FROM pg_temp.intercept_pending WHERE status='allowed'`).Scan(&allowed); err != nil || allowed != 0 {
				t.Fatal("stale approval entered the audit as allowed")
			}
		})
	}
}

// The scope reviewer reads the conversation twice, once for the cache key and
// again to record the decision. Arm the barrier only after the model replies.
type scopeAuditContext struct {
	context.Context
	afterReply atomic.Bool
	entered    chan struct{}
}

func (c *scopeAuditContext) Value(key any) any {
	if key == intercept.ConvIDKey && c.afterReply.CompareAndSwap(true, false) {
		close(c.entered)
		<-c.Context.Done()
	}
	return c.Context.Value(key)
}

func TestScopeJudgeCancellationAtAudit(t *testing.T) {
	s, p := scopeCacheFixture(t)
	review := func(ctx context.Context) agent.NetworkAccessDecision {
		return s.reviewNetworkAccessScope(ctx, 42, "subdomain", "review.invalid", "fixture", nil, nil)
	}
	ctx, cancel := context.WithTimeout(t.Context(), 15*time.Second)
	defer cancel()
	barrier := &scopeAuditContext{Context: ctx, entered: make(chan struct{})}
	p.after = func() { barrier.afterReply.Store(true) }
	result := make(chan agent.NetworkAccessDecision, 1)
	go func() { result <- review(barrier) }()
	select {
	case <-barrier.entered:
		s.scopeJudgeCacheMu.Lock()
		visible := len(s.scopeJudgeCache)
		s.scopeJudgeCacheMu.Unlock()
		cancel()
		if visible != 0 {
			t.Error("approval became visible before audit processing finished")
		}
	case <-result:
		t.Fatal("review returned before the audit boundary")
	case <-ctx.Done():
		t.Fatal("review did not reach the audit boundary")
	}
	if got := <-result; got.Action != "ask" || len(s.scopeJudgeCache) != 0 {
		t.Fatal("cancellation during audit left an approval")
	}
	p.after = nil
	if got := review(t.Context()); got.Action != "allow" || p.calls != 2 {
		t.Fatal("next request used the canceled approval")
	}
}
