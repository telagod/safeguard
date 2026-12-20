package sandbox

import (
	"context"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
)

type runnerJSONFixture struct {
	*fakeBackend
	mcp   []MCPRequest
	proxy []UpstreamProxyConfig
}

func (b *runnerJSONFixture) MCP(_ context.Context, _ string, req MCPRequest) (MCPResponse, error) {
	b.mcp = append(b.mcp, req)
	return MCPResponse{}, nil
}

func (b *runnerJSONFixture) SetUpstreamProxy(_ context.Context, cfg UpstreamProxyConfig) error {
	b.proxy = append(b.proxy, cfg)
	return nil
}

func sendRunnerJSON(t *testing.T, rs *RunnerServer, endpoint, body string) *httptest.ResponseRecorder {
	t.Helper()
	method, path, ok := strings.Cut(endpoint, " ")
	if !ok {
		t.Fatal("invalid fixture endpoint")
	}
	r := httptest.NewRequestWithContext(t.Context(), method, path, strings.NewReader(body))
	r.ContentLength = -1 // a streaming client need not announce an oversized request
	r.Header.Set("Authorization", "Bearer "+rs.token)
	w := httptest.NewRecorder()
	rs.Handler().ServeHTTP(w, r)
	return w
}

func TestRunnerJSONRejectsAmbiguousPoliciesBeforeAdmission(t *testing.T) {
	b := &runnerJSONFixture{fakeBackend: newFakeBackend()}
	rs, err := NewRunnerServer("fixture", "fixture", b)
	if err != nil {
		t.Fatal(err)
	}
	managed, _ := leaseRunnerFixture(t)
	stopTestLeaseTimers(t, managed, "7")
	const exec = `{"argv":["fixture"],"policy_revision":1}`
	const mcp = `{"server":"fixture","method":"list","timeout_ms":10,"policy_revision":1}`
	for _, route := range []struct {
		server                     *RunnerServer
		endpoint, valid, duplicate string
		limit, status              int
	}{
		{rs, "POST /v1/tasks/7/exec", exec, `"policy_revis\u0069on":1`, 1 << 20, 400},
		{managed, "POST /v2/tasks/7/exec", exec, `"argv":["fixture"]`, 1 << 20, 400},
		{rs, "POST /v1/tasks/7/mcp", mcp, `"method":"list"`, MCPMaxBytes, 400},
		{managed, "POST /v2/tasks/7/mcp", mcp, `"server":"fixture"`, MCPMaxBytes, 400},
		{rs, "PUT /v1/upstream-proxy", `{"mode":"blocked"}`, `"mode":"direct"`, 1 << 20, 400},
		{rs, "POST /v1/tasks/7/revoke", `{"revision":3}`, `"revision":4`, 4096, 400},
		{managed, "POST /v2/tasks/7/lease", `{"consumer":"7","operation":"exec","revision":1,"protocol":2,"isolation":"shared"}`, `"revision":2`, 4096, 409},
	} {
		t.Run(route.endpoint, func(t *testing.T) {
			extend := func(extra string) string {
				return strings.TrimSuffix(route.valid, "}") + "," + extra + "}"
			}
			for name, body := range map[string]string{
				"empty": "", "null": "null", "array": "[" + route.valid + "]",
				"unknown":           extend(`"fixture-private":"fixture-private"`),
				"duplicate":         extend(route.duplicate),
				"trailing document": route.valid + " {}",
				"trailing invalid":  route.valid + " [",
				"invalid utf8":      extend("\"broken\":\"\xff\""),
				"over limit":        route.valid + strings.Repeat(" ", route.limit-len(route.valid)+1),
			} {
				t.Run(name, func(t *testing.T) {
					w := sendRunnerJSON(t, route.server, route.endpoint, body)
					if w.Code != route.status || strings.Contains(w.Body.String(), "fixture-private") {
						t.Fatalf("malformed request status=%d or unexpected reflected input", w.Code)
					}
				})
			}
		})
	}
	if b.WorkerCount() != 0 || len(b.proxy) != 0 || len(b.mcp) != 0 {
		t.Fatal("rejected request reached the backend")
	}
	for _, server := range []*RunnerServer{rs, managed} {
		if _, ok := server.fences.Load("7"); ok {
			t.Fatal("rejected request reached admission or revocation")
		}
	}
}

func TestRunnerJSONRejectsAliasesAndNestedDuplicates(t *testing.T) {
	b := &runnerJSONFixture{fakeBackend: newFakeBackend()}
	rs, err := NewRunnerServer("fixture", "fixture", b)
	if err != nil {
		t.Fatal(err)
	}
	for endpoint, bodies := range map[string][]string{
		"POST /v1/tasks/7/exec": {
			`{"Argv":["fixture"]}`,
			`{"argv":["fixture"],"run_dir":"main","RUN_DIR":"i1"}`,
			`{"argv":["fixture"],"env":{"A":"first","\u0041":"second"}}`,
			`{"argv":["fixture"],"env":{"A":null}}`,
			`{"argv":["fixture"],"deny_rules":null}`,
			`{"argv":["fixture"],"deny_rules":[{"kind":"exact_domain","pattern":"example.test","Pattern":"other.test"}]}`,
			`{"argv":["fixture"],"deny_rules":[{"kind":"exact_domain","pattern":"example.test","pattern":"other.test"}]}`,
			`{"argv":["fixture"],"deny_rules":[{"kind":"exact_domain","pattern":"example.test","ignored":true}]}`,
			"{\"argv\":[\"fixture\xff\"]}",
		},
		"POST /v1/tasks/7/mcp": {
			`{"server":"fixture","method":"call","timeout_ms":10,"input":{"nested":[{"param":1,"param":2}]}}`,
			`{"server":"fixture","method":"call","timeout_ms":10,"Input":{}}`,
		},
		"PUT /v1/upstream-proxy": {
			`{}`, `{"mode":null}`, `{"mode":" "}`, `{"MODE":"direct"}`, `{"mode":"blocked","Mode":"direct"}`,
		},
		"POST /v1/tasks/7/revoke": {`{"Revision":4}`, `{"revision":4,"revi\u017fion":5}`},
	} {
		for i, body := range bodies {
			w := sendRunnerJSON(t, rs, endpoint, body)
			if w.Code != http.StatusBadRequest {
				t.Errorf("%s case %d returned HTTP %d", endpoint, i, w.Code)
			}
		}
	}
	if b.WorkerCount() != 0 || len(b.proxy) != 0 || len(b.mcp) != 0 {
		t.Fatal("ambiguous request reached the backend")
	}
}

func TestRunnerJSONPreservesDataKeysAndAcceptsExactLimit(t *testing.T) {
	b := &runnerJSONFixture{fakeBackend: newFakeBackend()}
	rs, err := NewRunnerServer("fixture", "fixture", b)
	if err != nil {
		t.Fatal(err)
	}
	exec := `{"ar\u0067v":["fixture","quote \" and { }"],"env":{"A":"x","a":"y"},"deny_rules":[{"kind":"exact_domain","pattern":"one.test"},{"kind":"exact_domain","pattern":"two.test"}]}`
	input := `{"Arg":1,"arg":2,"payload":[{"name":"a"},{"name":"b"}],"nested":{"name":null,"n":1e400,"image":"fixture"}}`
	mcp := `{"server":"fixture","method":"call","name":"fixture","timeout_ms":20,"input":` + input + "}"
	for _, tc := range []struct {
		endpoint, body string
		limit          int
	}{
		{"POST /v1/tasks/7/exec", exec, 1 << 20},
		{"POST /v1/tasks/7/mcp", mcp, MCPMaxBytes},
		{"PUT /v1/upstream-proxy", `{"mode":"blocked"}`, 1 << 20},
		{"POST /v1/tasks/7/revoke", `{"revision":1}`, 4096},
	} {
		w := sendRunnerJSON(t, rs, tc.endpoint, tc.body+strings.Repeat(" ", tc.limit-len(tc.body)))
		if w.Code != http.StatusOK {
			t.Fatalf("%s HTTP %d", tc.endpoint, w.Code)
		}
	}
	if b.lastExecReq.Env["A"] != "x" || b.lastExecReq.Env["a"] != "y" || len(b.lastExecReq.DenyRules) != 2 {
		t.Fatal("valid environment or repeated policy schema changed")
	}
	if len(b.mcp) != 1 || string(b.mcp[0].Input) != input || len(b.proxy) != 1 || b.proxy[0].Mode != UpstreamProxyModeBlocked || b.WorkerCount() != 0 {
		t.Fatal("valid data or policy lost")
	}
}
