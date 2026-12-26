package sandbox

import (
	"errors"
	"io"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
)

func receiptClient(code int, raw string) *Client {
	client := NewClient("http://runner.invalid", "")
	client.http.Transport = cancelTestTransport(func(r *http.Request) (*http.Response, error) {
		return &http.Response{StatusCode: code, Body: io.NopCloser(strings.NewReader(raw)), ContentLength: -1}, nil
	})
	return client
}

func TestRunnerClientRejectsPartialAndAmbiguousReceipts(t *testing.T) {
	ok := `{"deleted":true,"consumer":"7"}`
	for _, raw := range []string{
		"", "null", "{}", `{"deleted":true,"consumer":"8"}`,
		`{"deleted":false,"deleted":true,"consumer":"7"}`,
		`{"Deleted":true,"consumer":"7"}`, `{"deleted":true,"consumer":"7","other":0}`,
		ok + "{}", ok + strings.Repeat(" ", (4<<20)-len(ok)) + "{}",
	} {
		client := receiptClient(200, raw)
		client.isolation = ModeRequired
		if _, err := client.Delete(t.Context(), "7"); !errors.Is(err, ErrRunnerUnavailable) {
			t.Fatalf("untrusted delete receipt of length %d accepted: %v", len(raw), err)
		}
	}
	for _, raw := range []string{
		"null", "{}", `{"exit_code":null}`, `{"exit_code":1,"exit_code":0}`,
		`{"Exit_Code":0}`, `{"exit_code":0}` + strings.Repeat(" ", 10) + "{}",
		"{\"exit_code\":0,\"stdout\":\"\xff\"}",
	} {
		res, err := receiptClient(200, raw).Exec(t.Context(), "7", ExecRequest{Argv: []string{"fixture"}})
		if !errors.Is(err, ErrRunnerUnavailable) || res != (ExecResponse{}) {
			t.Fatal("unverified execution reply escaped", err)
		}
	}
}

func TestRunnerClientOnlyConfirmsSuccessfulProxyUpdate(t *testing.T) {
	for _, test := range []struct {
		status int
		body   string
		ok     bool
	}{
		{200, `{"ok":true}`, true},
		{200, `{"ok":true,"ok":false}`, false},
		{200, `{"ok":false,"ok":true}`, false},
		{200, `{"ok":false}`, false},
		{200, `{}`, false},
		{202, `{"ok":true}`, false},
		{204, "", false},
	} {
		if err := receiptClient(test.status, test.body).SetUpstreamProxy(t.Context(), UpstreamProxyConfig{Mode: "blocked"}); (err == nil) != test.ok {
			t.Fatalf("status %d, expected confirmed=%v got %v", test.status, test.ok, err)
		}
	}
}

func TestRunnerClientBoundsEscapedOutputAndControlReceipts(t *testing.T) {
	// ASCII control characters or HTML escaping can expand a legitimate
	// stream well beyond the former 4 MiB limit.
	raw := `{"exit_code":0,"stdout":"` + strings.Repeat(`\u003c`, MaxOutputBytes) + `"}`
	res, err := receiptClient(200, raw).Exec(t.Context(), "7", ExecRequest{Argv: []string{"fixture"}})
	if err != nil || res.Stdout != strings.Repeat("<", MaxOutputBytes) {
		t.Fatal("lost escaped command output", err)
	}
	body := `{"killed":true}`
	body += strings.Repeat(" ", int(runnerResponseLimit(&KillResponse{}))-len(body))
	if _, err := receiptClient(200, body).Kill(t.Context(), "7"); err != nil {
		t.Fatal(err)
	}
	if _, err := receiptClient(200, body+" ").Kill(t.Context(), "7"); !errors.Is(err, ErrRunnerUnavailable) {
		t.Fatal("oversized receipt accepted")
	}
}

func TestRunnerClientDoesNotEchoUnexpectedGatewayBody(t *testing.T) {
	for _, code := range []int{400, 401, 404, 409, 500, 502} {
		const marker = "private-fixture-text"
		if _, err := receiptClient(code, marker).Health(t.Context()); err == nil || strings.Contains(err.Error(), marker) {
			t.Fatalf("unexpected gateway response exposed at status %d", code)
		}
	}
}

func TestRunnerClientClassifiesRunDirectoryConflict(t *testing.T) {
	rec := httptest.NewRecorder()
	(&RunnerServer{}).writeBackendErr(rec, "7", errors.Join(errUntrustedRun, errors.New("private-fixture-text")))
	req := ExecRequest{Argv: []string{"fixture"}}
	res, err := receiptClient(rec.Code, rec.Body.String()).Exec(t.Context(), "7", req)
	if !IsUnavailable(err) || errors.Is(err, ErrDockerUnavailable) || err.Error() != "sandbox run directory verification failed" || res != (ExecResponse{}) {
		t.Fatalf("unexpected run directory rejection: %v", err)
	}

	for _, body := range []string{
		`{"error":"private-fixture-text"}`,
		`{"error":"private-fixture-text","error":"` + errUntrustedRun.Error() + `"}`,
		`{"error":"` + errUntrustedRun.Error() + `","exit_code":0}`,
	} {
		_, err := receiptClient(http.StatusConflict, body).Exec(t.Context(), "7", req)
		if !errors.Is(err, ErrDockerUnavailable) || strings.Contains(err.Error(), "private-fixture-text") {
			t.Fatal("untrusted conflict changed classification or exposed its body")
		}
	}
}
