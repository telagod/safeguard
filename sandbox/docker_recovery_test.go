package sandbox

import (
	"context"
	"encoding/json"
	"net"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync/atomic"
	"testing"
)

func TestDockerRecoveredWorkerStartsAfterProxyReconciliation(t *testing.T) {
	ctx := context.Background()
	root := t.TempDir()
	b := NewDockerBackend(DockerConfig{DeploymentID: "fixture", WorkspaceRoot: root, AuditRoot: t.TempDir()})
	labels := func(component string) map[string]string {
		return map[string]string{LabelDeployment: "fixture", LabelManagedBy: ManagedByRunner, LabelTask: "t1", LabelComponent: component}
	}
	var proxyStarted, workerStarted, oldProxyRemoved atomic.Bool
	fake := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch r.Method + " " + r.URL.Path {
		case "GET /containers/json":
			_ = json.NewEncoder(w).Encode([]any{
				map[string]any{"Id": sha256Hex("old-proxy"), "Labels": labels(ComponentProxy), "State": "exited"},
				map[string]any{"Id": sha256Hex("old-worker"), "Labels": labels(ComponentWorker), "State": "exited"},
			})
		case "GET /networks/safeguard-task-fixture-t1":
			_ = json.NewEncoder(w).Encode(map[string]any{"Name": r.URL.Path[len("/networks/"):], "Id": sha256Hex("network-id"), "Driver": "bridge", "Internal": true, "Labels": labels(ComponentWorker)})
		case "GET /networks/egress-net":
			_, _ = w.Write([]byte(fixtureEgress))
		case "GET /networks":
			_, _ = w.Write([]byte(strings.Replace(dockerNets, "safeguard-task-fixture-n1", "safeguard-task-fixture-t1", 1)))
		case "DELETE /containers/" + sha256Hex("old-proxy"):
			oldProxyRemoved.Store(true)
			w.WriteHeader(http.StatusNoContent)
		case "POST /networks/" + sha256Hex("egress-bridge") + "/connect":
			w.WriteHeader(http.StatusNoContent)
		case "POST /containers/create":
			if name := r.URL.Query().Get("name"); name != "safeguard-egress-fixture-t1" {
				t.Errorf("unexpected container creation: %s", name)
				w.WriteHeader(http.StatusBadRequest)
				return
			}
			_ = json.NewEncoder(w).Encode(map[string]string{"Id": sha256Hex("new-proxy")})
		case "POST /containers/" + sha256Hex("new-proxy") + "/start":
			proxyStarted.Store(true)
			w.WriteHeader(http.StatusNoContent)
		case "POST /containers/" + sha256Hex("old-worker") + "/start":
			if !proxyStarted.Load() {
				t.Error("worker started before the proxy was reconciled")
			}
			workerStarted.Store(true)
			w.WriteHeader(http.StatusNoContent)
		case "POST /containers/" + sha256Hex("old-worker") + "/exec":
			if !workerStarted.Load() {
				http.Error(w, "worker is not running", http.StatusConflict)
				return
			}
			_ = json.NewEncoder(w).Encode(map[string]string{"Id": sha256Hex("exec-1")})
		case "POST /exec/" + sha256Hex("exec-1") + "/start":
			w.WriteHeader(http.StatusOK)
		case "GET /exec/" + sha256Hex("exec-1") + "/json":
			_ = json.NewEncoder(w).Encode(map[string]any{"ID": sha256Hex("exec-1"), "ContainerID": sha256Hex("old-worker"), "ExitCode": 0, "Running": false})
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
	if n, err := b.Recover(ctx); err != nil || n != 1 {
		t.Fatalf("Recover = %d, %v, want 1 task", n, err)
	}
	// Recover does not know the proxy's scope or never-list: it removes it.
	if !oldProxyRemoved.Load() {
		t.Fatal("Recover kept the old proxy")
	}
	res, err := b.Exec(ctx, "t1", ExecRequest{Argv: []string{"true"}, TimeoutMS: 1000})
	if err != nil || res.ExitCode != 0 {
		t.Fatalf("Exec after recovery = %+v, %v", res, err)
	}
}
