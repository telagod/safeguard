package sandbox

import (
	"context"
	"encoding/json"
	"fmt"
	"net"
	"net/http"
	"net/http/httptest"
	"net/netip"
	"strings"
	"sync"
	"testing"
)

func TestDockerBackendRecreatesProxyWhenScopeApproved(t *testing.T) {
	ctx := context.Background()
	root := t.TempDir()
	b := NewDockerBackend(DockerConfig{DeploymentID: "fixture", WorkspaceRoot: root, AuditRoot: t.TempDir()})

	labels := map[string]string{LabelDeployment: "fixture", LabelManagedBy: ManagedByRunner, LabelTask: "6"}

	var mu sync.Mutex
	var proxyEnvs [][]string
	var proxyDeletes int
	var workerCreates int
	proxySeq := 0

	fake := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch r.Method + " " + r.URL.Path {
		case "GET /networks/safeguard-task-fixture-6":
			_ = json.NewEncoder(w).Encode(map[string]any{"Name": r.URL.Path[len("/networks/"):], "Id": sha256Hex("network-id"), "Driver": "bridge", "Internal": true, "Labels": labels})
		case "GET /networks/egress-net":
			_, _ = w.Write([]byte(fixtureEgress))
		case "GET /networks":
			_, _ = w.Write([]byte(strings.Replace(dockerNets, "safeguard-task-fixture-n1", "safeguard-task-fixture-6", 1)))
		case "DELETE /containers/" + sha256Hex("proxy-1"), "DELETE /containers/" + sha256Hex("proxy-2"):
			mu.Lock()
			proxyDeletes++
			mu.Unlock()
			w.WriteHeader(http.StatusNoContent)
		case "DELETE /containers/safeguard-worker-fixture-6":
			w.WriteHeader(http.StatusNotFound)
		case "POST /networks/" + sha256Hex("egress-bridge") + "/connect":
			w.WriteHeader(http.StatusNoContent)
		case "POST /containers/create":
			name := r.URL.Query().Get("name")
			switch name {
			case "safeguard-egress-fixture-6":
				var spec struct {
					Env []string `json:"Env"`
				}
				_ = json.NewDecoder(r.Body).Decode(&spec)
				mu.Lock()
				proxySeq++
				id := sha256Hex(fmt.Sprintf("proxy-%d", proxySeq))
				proxyEnvs = append(proxyEnvs, spec.Env)
				mu.Unlock()
				_ = json.NewEncoder(w).Encode(map[string]string{"Id": id})
			case "safeguard-worker-fixture-6":
				mu.Lock()
				workerCreates++
				mu.Unlock()
				_ = json.NewEncoder(w).Encode(map[string]string{"Id": sha256Hex("worker-1")})
			default:
				http.NotFound(w, r)
			}
		case "POST /containers/" + sha256Hex("proxy-1") + "/start", "POST /containers/" + sha256Hex("proxy-2") + "/start", "POST /containers/" + sha256Hex("proxy-3") + "/start", "POST /containers/" + sha256Hex("worker-1") + "/start":
			w.WriteHeader(http.StatusNoContent)
		case "POST /containers/" + sha256Hex("worker-1") + "/exec":
			_ = json.NewEncoder(w).Encode(map[string]string{"Id": sha256Hex("exec-1")})
		case "POST /exec/" + sha256Hex("exec-1") + "/start":
			w.WriteHeader(http.StatusOK)
		case "GET /exec/" + sha256Hex("exec-1") + "/json":
			_ = json.NewEncoder(w).Encode(map[string]any{"ID": sha256Hex("exec-1"), "ContainerID": sha256Hex("worker-1"), "ExitCode": 0, "Running": false})
		default:
			http.NotFound(w, r)
		}
	}))
	t.Cleanup(fake.Close)

	transport := b.http.Transport.(*http.Transport)
	transport.DialContext = func(ctx context.Context, _, _ string) (net.Conn, error) {
		var d net.Dialer
		return d.DialContext(ctx, "tcp", fake.Listener.Addr().String())
	}
	t.Cleanup(transport.CloseIdleConnections)

	envVal := func(env []string, key string) string {
		prefix := key + "="
		for _, kv := range env {
			if v, ok := strings.CutPrefix(kv, prefix); ok {
				return v
			}
		}
		return ""
	}

	// 1. Initial exec before approval: proxy starts with empty SAFEGUARD_SCOPE_DOMAINS.
	if _, err := b.Exec(ctx, "6", ExecRequest{Argv: []string{"true"}, TimeoutMS: 1000}); err != nil {
		t.Fatalf("Exec #1: %v", err)
	}
	// 2. Scope approved (root_domain xxx.com): proxy is deleted and recreated with SAFEGUARD_SCOPE_DOMAINS=xxx.com.
	if _, err := b.Exec(ctx, "6", ExecRequest{Argv: []string{"true"}, TimeoutMS: 1000, ScopeDomains: []string{"xxx.com"}}); err != nil {
		t.Fatalf("Exec #2: %v", err)
	}
	// 3. Scope revoked: proxy is deleted and recreated with empty SAFEGUARD_SCOPE_DOMAINS.
	if _, err := b.Exec(ctx, "6", ExecRequest{Argv: []string{"true"}, TimeoutMS: 1000}); err != nil {
		t.Fatalf("Exec #3: %v", err)
	}

	mu.Lock()
	defer mu.Unlock()
	if workerCreates != 1 {
		t.Fatalf("workerCreates = %d, want 1 (proxy should update without recreating worker)", workerCreates)
	}
	if proxyDeletes != 2 || len(proxyEnvs) != 3 {
		t.Fatalf("proxyDeletes=%d len(proxyEnvs)=%d, want 2/3", proxyDeletes, len(proxyEnvs))
	}
	if got := envVal(proxyEnvs[0], "SAFEGUARD_SCOPE_DOMAINS"); got != "" {
		t.Fatalf("initial SAFEGUARD_SCOPE_DOMAINS = %q, want empty", got)
	}
	approvedDomains := envVal(proxyEnvs[1], "SAFEGUARD_SCOPE_DOMAINS")
	if approvedDomains != "xxx.com" {
		t.Fatalf("approved SAFEGUARD_SCOPE_DOMAINS = %q, want xxx.com", approvedDomains)
	}
	if got := envVal(proxyEnvs[2], "SAFEGUARD_SCOPE_DOMAINS"); got != "" {
		t.Fatalf("revoked SAFEGUARD_SCOPE_DOMAINS = %q, want empty", got)
	}

	// Verify safeguard-egress-proxy's policy builder accepts xxx.com from that env var and denies other domains.
	pol, err := NewEgressPolicy("6", ParseCSV(approvedDomains), nil, nil)
	if err != nil {
		t.Fatalf("NewEgressPolicy: %v", err)
	}
	pol.Resolver = func(context.Context, string) ([]netip.Addr, error) {
		return []netip.Addr{netip.MustParseAddr("203.0.113.10")}, nil
	}
	if _, err := pol.ResolveAndCheck(ctx, "xxx.com"); err != nil {
		t.Fatalf("recreated proxy policy should allow xxx.com: %v", err)
	}
	if _, err := pol.ResolveAndCheck(ctx, "evil.invalid"); err == nil {
		t.Fatalf("recreated proxy policy unexpectedly allowed evil.invalid")
	}
}
