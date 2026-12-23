package sandbox

import (
	"bufio"
	"context"
	"crypto/rand"
	"errors"
	"fmt"
	"net"
	"net/http"
	"os"
	"os/exec"
	"regexp"
	"strconv"
	"strings"
	"testing"
	"time"
)

// The release must be alone in a disposable namespace. No ambient context,
// fixed port or deployment-wide label restart is safe for a live fixture.
func checkKubeTestTarget(kctx, ns, deployment string) error {
	if kctx == "" || strings.TrimSpace(kctx) != kctx || ns == "default" || strings.HasPrefix(ns, "kube-") ||
		!dnsLabelRE.MatchString(ns) || !dnsLabelRE.MatchString(deployment) {
		return errors.New("set an explicit disposable SAFEGUARD_E2E_KUBECONTEXT, SAFEGUARD_E2E_NAMESPACE and valid runner name")
	}
	return nil
}

func kubeTestForwardURL(line string) string {
	m := regexp.MustCompile(`^Forwarding from 127\.0\.0\.1:([1-9][0-9]{0,4}) -> 8789$`).FindStringSubmatch(line)
	if m == nil {
		return ""
	}
	if _, err := strconv.ParseUint(m[1], 10, 16); err != nil {
		return ""
	}
	return "http://127.0.0.1:" + m[1]
}

func TestKubeE2EControlPlaneIsolation(t *testing.T) {
	for _, tc := range [][3]string{{"", "sandbox", "runner"}, {"test", "", "runner"}, {"test", "default", "runner"}, {"test", "kube-system", "runner"}, {"test", "sandbox", "bad/name"}} {
		if checkKubeTestTarget(tc[0], tc[1], tc[2]) == nil {
			t.Errorf("accepted ambiguous target %v", tc)
		}
	}
	if err := checkKubeTestTarget("fixture", "sandbox", "runner"); err != nil {
		t.Fatal(err)
	}
	if kubeTestForwardURL("Forwarding from 127.0.0.1:39432 -> 8789") != "http://127.0.0.1:39432" {
		t.Fatal("local forward not recognized")
	}
	for _, line := range []string{"Forwarding from 0.0.0.0:39432 -> 8789", "Forwarding from 127.0.0.1:0 -> 8789", "Forwarding from 127.0.0.1:99999 -> 8789", "Forwarding from 127.0.0.1:39432 -> 9999", "Forwarding from 127.0.0.1:39432 -> 8789 extra"} {
		if kubeTestForwardURL(line) != "" {
			t.Errorf("accepted ambiguous forward %q", line)
		}
	}
}

// TestKubeSandboxE2E drives a disposable real Helm release, including the
// restart of its single runner. The Service and Deployment share a name.
// Set SAFEGUARD_SANDBOX_KUBE_E2E=1, SAFEGUARD_E2E_KUBECONTEXT,
// SAFEGUARD_E2E_NAMESPACE and the release's SAFEGUARD_RUNNER_TOKEN.
// SAFEGUARD_E2E_RUNNER_SVC overrides safeguard-runner. Internet is opt-in.
// A disconnected VM may instead supply the fixed private listener below.
func TestKubeSandboxE2E(t *testing.T) {
	if os.Getenv("SAFEGUARD_SANDBOX_KUBE_E2E") != "1" {
		t.Skip("requires a disposable Kubernetes namespace and strict protocol 3 release")
	}
	ns, kctx := os.Getenv("SAFEGUARD_E2E_NAMESPACE"), os.Getenv("SAFEGUARD_E2E_KUBECONTEXT")
	runner := envDefault("SAFEGUARD_E2E_RUNNER_SVC", "safeguard-runner")
	if err := checkKubeTestTarget(kctx, ns, runner); err != nil {
		t.Fatal(err)
	}
	token := strings.TrimSpace(os.Getenv(EnvRunnerToken))
	if token == "" {
		t.Fatal("missing test runner authorization")
	}
	ctx := t.Context()
	kubectl := func(args ...string) (string, error) {
		check, cancel := context.WithTimeout(ctx, 150*time.Second)
		defer cancel()
		full := []string{"--context=" + kctx, "-n", ns}
		out, err := exec.CommandContext(check, "kubectl", append(full, args...)...).Output()
		return strings.TrimSpace(string(out)), err
	}
	deployment := "deployment/" + runner
	verifyDeployment := func(t *testing.T) {
		t.Helper()
		names, err := kubectl("get", "deploy", "-l", "app.kubernetes.io/component=runner", "-o", "jsonpath={.items[*].metadata.name}")
		if err != nil || names != runner {
			t.Fatalf("expected exactly one test runner deployment, got %q: %v", names, err)
		}
	}
	verifyDeployment(t)
	if resources, err := kubectl("get", "pods,svc,networkpolicy", "-l", LabelManagedBy+"="+ManagedByRunner, "-o", "name"); err != nil || resources != "" {
		t.Fatal("cannot confirm a clean test namespace", err)
	}

	taskID := "E2E_task." + rand.Text()
	h := kubeTaskHash(taskID)
	var pf *exec.Cmd
	var c *Client
	stopPF := func() {
		if pf != nil && pf.Process != nil {
			_ = pf.Process.Kill()
			_ = pf.Wait()
			pf = nil
		}
	}
	t.Cleanup(stopPF)
	startPF := func(t *testing.T) {
		t.Helper()
		// kubectl binds its own ephemeral port. Probing a chosen port could
		// send the test bearer token to an unrelated local process.
		pf = exec.Command("kubectl", "--context="+kctx, "-n", ns, "port-forward", "--address=127.0.0.1", "svc/"+runner, ":8789")
		stream, err := pf.StdoutPipe()
		if err != nil {
			t.Fatal(err)
		}
		if err := pf.Start(); err != nil {
			t.Fatal("start port-forward", err)
		}
		ready := make(chan string, 1)
		go func() {
			defer close(ready)
			scanner := bufio.NewScanner(stream)
			announced := false
			for scanner.Scan() {
				if u := kubeTestForwardURL(scanner.Text()); !announced && u != "" {
					ready <- u
					announced = true
				}
			}
		}()
		var base string
		select {
		case base = <-ready:
			if base == "" {
				t.Fatal("port-forward exited before binding")
			}
		case <-time.After(30 * time.Second):
			t.Fatal("port-forward did not start")
		}
		c, err = NewPolicyClient(PanelConfig{RunnerURL: base, RunnerToken: token, RunIsolation: ModeRequired}, func(_ context.Context, id string, rev int64) error {
			if id != taskID || rev < 1 || rev > 2 {
				return errors.New("unknown test lease")
			}
			return nil
		})
		if err != nil {
			t.Fatal(err)
		}
		probe, cancel := context.WithTimeout(ctx, 20*time.Second)
		defer cancel()
		if health, err := c.Health(probe); err != nil || !health.OK || health.Workers != 0 {
			t.Fatalf("expected an empty v2 runner: %+v, %v", health, err)
		}
	}
	startPF(t)
	// The production runner must never create or repair an untrusted run
	// leaf. Prepare only new synthetic leaves in the release's mounted PVC.
	if _, err := kubectl("exec", deployment, "-c", "runner", "--", "sh", "-ec", `
		test "$SAFEGUARD_WORKSPACE_ROOT" = /app/data/tasks
		cd "$SAFEGUARD_WORKSPACE_ROOT"
		umask 022
		mkdir "$1"
		for leaf in main i1; do
			mkdir -m 0700 "$1/$leaf"
			chmod 2770 "$1/$leaf"
			chgrp 10001 "$1/$leaf"
			test -g "$1/$leaf"
		done
	`, "fixture", taskID); err != nil {
		t.Fatal("create test run leaves", err)
	}
	t.Cleanup(func() {
		cleanup, cancel := context.WithTimeout(context.Background(), 2*time.Minute)
		defer cancel()
		if c != nil {
			if _, err := c.Delete(cleanup, taskID); err != nil {
				t.Error("test task cleanup", err)
			}
		}
	})
	podOf := func(t *testing.T, component string) string {
		t.Helper()
		out, err := kubectl("get", "pod", "-l", LabelManagedBy+"="+ManagedByRunner+","+LabelTaskHash+"="+h+","+LabelComponent+"="+component, "-o", "jsonpath={.items[*].metadata.name}")
		m := kubePodNameRE.FindStringSubmatch(out)
		if err != nil || m == nil || m[2] != h || (component == ComponentWorker) != (m[1] == "w") {
			t.Fatalf("cannot verify unique %s pod: %v", component, err)
		}
		return out
	}
	revision := int64(1)
	run := func(t *testing.T, req ExecRequest) ExecResponse {
		t.Helper()
		if req.TimeoutMS == 0 {
			req.TimeoutMS = 60000
		}
		if req.RunDir == "" {
			req.RunDir = "main"
		}
		req.PolicyRevision = revision
		res, err := c.Exec(ctx, taskID, req)
		if err != nil {
			t.Fatalf("exec %v: %v", req.Argv, err)
		}
		return res
	}
	sh := func(t *testing.T, script string) ExecResponse {
		t.Helper()
		return run(t, ExecRequest{Argv: []string{"bash", "-c", script}})
	}

	t.Run("identity and hardening", func(t *testing.T) {
		res := sh(t, `id -u; id -g`)
		if res.ExitCode != 0 {
			t.Fatalf("%+v", res)
		}
		lines := strings.Fields(res.Stdout)
		if len(lines) < 2 || lines[0] != "10001" || lines[1] != "10001" {
			t.Fatalf("uid/gid = %q", res.Stdout)
		}
		// The restricted command may not read /proc. Inspect the same
		// worker's security settings independently through the control plane.
		status, err := kubectl("exec", podOf(t, ComponentWorker), "-c", kubeWorkerName, "--", "grep", "-E", "^(NoNewPrivs|CapEff)", "/proc/self/status")
		if err != nil {
			t.Fatal("cannot inspect worker credentials", err)
		}
		if !regexpMatch(`NoNewPrivs:\s+1`, status) {
			t.Errorf("no_new_privs not set: %q", status)
		}
		if !regexpMatch(`CapEff:\s+0000000000000000`, status) {
			t.Errorf("effective capabilities not empty: %q", status)
		}
		if r := sh(t, `touch /etc/x 2>&1; echo rc=$?`); !strings.Contains(r.Stdout, "rc=1") {
			t.Errorf("root filesystem writable: %q", r.Stdout)
		}
		if r := sh(t, `test ! -e /var/run/secrets/kubernetes.io/serviceaccount/token`); r.ExitCode != 0 {
			t.Error("service account token mounted")
		}
		if r := sh(t, `env | grep -qE 'KUBERNETES_|SAFEGUARD_|ANTHROPIC'; test "$?" = 1`); r.ExitCode != 0 {
			t.Error("worker environment leaks cluster or server values")
		}
	})

	t.Run("workspace persists and workdir and env apply", func(t *testing.T) {
		if r := sh(t, `mkdir -p sub && echo persisted > sub/f.txt`); r.ExitCode != 0 {
			t.Fatalf("%+v", r)
		}
		r := run(t, ExecRequest{Argv: []string{"bash", "-c", `pwd; cat f.txt; printf '%s' "$WEIRD"`}, Workdir: "/workspace/main/sub",
			Env: map[string]string{"WEIRD": `a b;$(id) "q"`}})
		if r.ExitCode != 0 || r.Stdout != "/workspace/main/sub\npersisted\na b;$(id) \"q\"" {
			t.Fatalf("%+v", r)
		}
	})

	t.Run("a run change retires the previous worker", func(t *testing.T) {
		first := podOf(t, ComponentWorker)
		secondRun := run(t, ExecRequest{RunDir: "i1", Argv: []string{"sh", "-ec", `
			test "$PWD" = /workspace/i1
			test ! -e /workspace/main
			if cat ../main/sub/f.txt >/dev/null 2>&1; then exit 9; fi
			printf private > marker
			test "$(cat marker)" = private
		`}})
		if secondRun.ExitCode != 0 {
			t.Fatalf("i1 access: %+v", secondRun)
		}
		second := podOf(t, ComponentWorker)
		if first == second {
			t.Fatal("run change retained previous worker")
		}
		main := sh(t, `test ! -e /workspace/i1 && test "$(cat sub/f.txt)" = persisted`)
		if main.ExitCode != 0 || podOf(t, ComponentWorker) == second {
			t.Fatal("returning to main exposed i1 or lost evidence")
		}
		for _, old := range []string{first, second} {
			if name, err := kubectl("get", "pod", old, "--ignore-not-found", "-o", "name"); err != nil || name != "" {
				t.Fatalf("old worker still present after run change: %q %v", name, err)
			}
		}
	})

	t.Run("exit codes, timeout, truncation", func(t *testing.T) {
		if r := sh(t, `exit 7`); r.ExitCode != 7 || r.TimedOut {
			t.Fatalf("%+v", r)
		}
		r := run(t, ExecRequest{Argv: []string{"sleep", "60"}, TimeoutMS: 1500})
		if r.ExitCode != 124 || !r.TimedOut || r.DurationMS > 15000 {
			t.Fatalf("timeout: %+v", r)
		}
		r = sh(t, `head -c 3000000 /dev/zero | tr '\0' A`)
		if len(r.Stdout) != MaxOutputBytes || !r.Truncated {
			t.Fatalf("truncation: len=%d truncated=%v", len(r.Stdout), r.Truncated)
		}
	})

	t.Run("cluster objects", func(t *testing.T) {
		out, err := kubectl("get", "pods,svc,networkpolicy", "-l", LabelTaskHash+"="+h, "-o", "name")
		if err != nil {
			t.Fatal(out)
		}
		for _, want := range []string{"pod/safeguard-w-" + h, "pod/safeguard-p-" + h, "service/safeguard-p-" + h,
			"networkpolicy.networking.k8s.io/safeguard-w-" + h, "networkpolicy.networking.k8s.io/safeguard-p-" + h} {
			if !strings.Contains(out, want) {
				t.Errorf("missing %s in:\n%s", want, out)
			}
		}
		out, err = kubectl("get", "pod", podOf(t, ComponentWorker), "-o", "jsonpath={.metadata.annotations.safeguard\\.task}")
		if err != nil || out != taskID {
			t.Errorf("task annotation = %q", out)
		}
	})

	t.Run("network isolation", func(t *testing.T) {
		lookup := func(args ...string) string {
			out, err := kubectl(args...)
			if err != nil || net.ParseIP(out).To4() == nil {
				t.Fatalf("missing IPv4 isolation fixture %q: %v", args, err)
			}
			return out
		}
		apiIP := lookup("get", "svc", "kubernetes", "-n", "default", "-o", "jsonpath={.spec.clusterIP}")
		panelIP := lookup("get", "svc", "-l", "app.kubernetes.io/component=panel", "-o", "jsonpath={.items[0].spec.clusterIP}")
		pgPod := lookup("get", "pod", "-l", "app.kubernetes.io/component=postgres", "-o", "jsonpath={.items[0].status.podIP}")
		dnsIP := lookup("get", "svc", "kube-dns", "-n", "kube-system", "-o", "jsonpath={.spec.clusterIP}")
		targets := map[string]string{
			"internet": "1.1.1.1:443",
			"kube-api": apiIP + ":443",
			"panel":    panelIP + ":8787",
			"postgres": pgPod + ":5432",
			"kube-dns": dnsIP + ":53",
			"metadata": "169.254.169.254:80",
		}
		for name, addr := range targets {
			host, port, _ := strings.Cut(addr, ":")
			// Direct TCP connect, bypassing the proxy: must time out or be refused.
			// Anything else (no timeout binary, failed fork) fails the check.
			r := sh(t, fmt.Sprintf(`e=$(timeout 6 bash -c 'exec 3<>/dev/tcp/%s/%s' 2>&1); echo "rc=$? $e"`, host, port))
			blocked := strings.HasPrefix(r.Stdout, "rc=124 ") || (strings.HasPrefix(r.Stdout, "rc=1 ") &&
				regexpMatch(`Connection refused|No route to host|Network is unreachable`, r.Stdout))
			if !blocked {
				t.Errorf("worker reached %s (%s) directly, or the check could not run: %q", name, addr, r.Stdout)
			}
		}
		// Through the proxy: cluster addresses are refused BY THE PROXY (403), which
		// also proves the worker reaches its proxy (a connect failure would hide it).
		if panelIP != "" {
			r := sh(t, fmt.Sprintf(`curl -s -o /dev/null -w '%%{http_code}' --max-time 10 http://%s:8787/api/health`, panelIP))
			if r.Stdout != "403" {
				t.Errorf("panel via proxy: got %q, want the proxy's 403", r.Stdout)
			}
		}
		// Out-of-scope domain: the proxy answers the CONNECT with 403.
		r := sh(t, `curl -s -o /dev/null -w '%{http_connect}' --max-time 15 https://example.org`)
		if r.Stdout != "403" {
			t.Errorf("out-of-scope CONNECT: got %q, want the proxy's 403", r.Stdout)
		}
		// SOCKS5 path refuses too.
		r = sh(t, `curl -s -o /dev/null -w '%{http_code}' --max-time 15 --socks5-hostname "${ALL_PROXY#socks5h://}" https://example.org; echo " rc=$?"`)
		if strings.HasPrefix(r.Stdout, "200") {
			t.Errorf("out-of-scope host reachable over SOCKS5: %q", r.Stdout)
		}
	})

	t.Run("in-scope egress through proxy", func(t *testing.T) {
		if os.Getenv("SAFEGUARD_E2E_OFFLINE_EGRESS") == "1" {
			// A synthetic HTTP server in a separate network namespace inside
			// the disconnected VM. Never substitute an arbitrary URL from env.
			const fixture = "10.233.251.2"
			req := ExecRequest{Argv: []string{"curl", "-sS", "--max-time", "10", "-w", "\n%{http_code}", "http://" + fixture + ":18082/healthz"}}
			if r := run(t, req); r.ExitCode != 0 || !strings.HasSuffix(r.Stdout, "\n403") {
				t.Fatalf("ungranted fixture was not denied: exit %d", r.ExitCode)
			}
			req.ScopeCIDRs = []string{fixture + "/32"}
			if r := run(t, req); r.ExitCode != 0 || r.Stdout != "fixture-ready\n200" {
				t.Fatalf("granted fixture: exit %d, unexpected response", r.ExitCode)
			}
			audit, err := kubectl("exec", podOf(t, ComponentProxy), "-c", kubeProxyName, "--", "cat", "/audit/egress.jsonl")
			allowed := false
			for _, line := range strings.Split(audit, "\n") {
				if strings.Contains(line, fixture) && strings.Contains(line, `"decision":"allow"`) {
					allowed = true
				}
			}
			if err != nil || !allowed {
				t.Fatal("missing allow decision for the isolated listener")
			}
			req.ScopeCIDRs = nil
			if r := run(t, req); r.ExitCode != 0 || !strings.HasSuffix(r.Stdout, "\n403") {
				t.Fatal("fixture remained reachable through proxy after scope removal")
			}
			if r := sh(t, `cat sub/f.txt`); r.ExitCode != 0 || r.Stdout != "persisted\n" {
				t.Fatal("workspace lost across local scope changes")
			}
			return
		}
		if os.Getenv("SAFEGUARD_E2E_INTERNET") != "1" {
			t.Skip("set SAFEGUARD_E2E_INTERNET=1 to test egress to example.com")
		}
		r := run(t, ExecRequest{Argv: []string{"bash", "-c", `curl -s -o /dev/null -w '%{http_code}' --max-time 20 https://example.com`},
			ScopeDomains: []string{"example.com"}})
		if r.Stdout != "200" {
			t.Fatalf("in-scope request: %+v", r)
		}
		// The proxy logs the decision to the per-task audit file on the volume.
		audit, err := kubectl("exec", podOf(t, ComponentProxy), "-c", kubeProxyName, "--", "cat", "/audit/egress.jsonl")
		if err != nil || !strings.Contains(audit, "example.com") {
			t.Errorf("proxy decision not logged: %v %q", err, audit)
		}
		// Scope change replaced the proxy; the worker kept its workspace.
		if r := sh(t, `cat sub/f.txt`); r.Stdout != "persisted\n" {
			t.Errorf("workspace lost across scope change: %+v", r)
		}
	})

	t.Run("kill stops running commands", func(t *testing.T) {
		if res := sh(t, "true"); res.ExitCode != 0 {
			t.Fatal("worker unavailable")
		}
		old := podOf(t, ComponentWorker)
		current, rev := c, revision
		execCtx, cancel := context.WithCancel(ctx)
		defer cancel()
		done := make(chan error, 1)
		go func() {
			_, err := current.Exec(execCtx, taskID, ExecRequest{RunDir: "main", PolicyRevision: rev, Argv: []string{"sleep", "300"}, TimeoutMS: 600000})
			done <- err
		}()
		// An isolated command cannot inspect /proc. Observe the process in
		// the captured test pod and require its namespace to disappear.
		for deadline := time.Now().Add(30 * time.Second); ; time.Sleep(200 * time.Millisecond) {
			if pids, err := kubectl("exec", old, "-c", kubeWorkerName, "--", "pgrep", "-u", "10001", "-x", "sleep"); err == nil && pids != "" {
				break
			}
			if time.Now().After(deadline) {
				t.Fatal("sleep 300 never started")
			}
		}
		start := time.Now()
		if _, err := c.Kill(ctx, taskID); err != nil {
			t.Fatal(err)
		}
		select {
		case err := <-done:
			if !errors.Is(err, ErrPolicyFenced) && !errors.Is(err, errLeaseRetired) {
				t.Fatalf("killed call returned without a lease conflict: %v", err)
			}
		case <-time.After(30 * time.Second):
			t.Fatal("exec still running 30s after Kill")
		}
		t.Logf("Kill and call cancellation took %s", time.Since(start))
		if name, err := kubectl("get", "pod", old, "--ignore-not-found", "-o", "name"); err != nil || name != "" {
			t.Fatalf("old worker still present: %q %v", name, err)
		}
		if res := sh(t, "cat sub/f.txt"); res.Stdout != "persisted\n" || res.ExitCode != 0 {
			t.Fatal("workspace lost after kill")
		}
		out, err := kubectl("exec", podOf(t, ComponentWorker), "-c", kubeWorkerName, "--", "sh", "-c", `pgrep -u 10001 -x sleep; test "$?" = 1 && echo none`)
		if err != nil || out != "none" {
			t.Errorf("sleep survived Kill or process inspection failed: %q %v", out, err)
		}
	})

	t.Run("runner restart fences old leases and retains evidence", func(t *testing.T) {
		request := func(rev int64) ExecRequest {
			return ExecRequest{RunDir: "main", PolicyRevision: rev, Argv: []string{"cat", "sub/f.txt"}, TimeoutMS: 30000}
		}
		grant := func(rev int64) (leaseGrant, error) {
			return c.requestLease(ctx, taskID, leaseGrant{RequestDigest: executionDigest(request(rev)), Protocol: protocolForIsolation(ModeRequired), Isolation: ModeRequired, Consumer: taskID, Revision: rev, Operation: "exec"})
		}
		// The runner itself must remember a revoked revision even if the
		// preflight on a delayed client has already completed.
		if _, err := c.Revoke(ctx, taskID, 2); err != nil {
			t.Fatal(err)
		}
		revision = 2
		if _, err := grant(1); !errors.Is(err, ErrPolicyFenced) {
			t.Fatalf("old revision accepted before restart: %v", err)
		}
		if r := sh(t, "cat sub/f.txt"); r.Stdout != "persisted\n" || r.ExitCode != 0 {
			t.Fatal("workspace lost after revocation")
		}
		before := podOf(t, ComponentWorker)
		old, err := grant(revision)
		if err != nil {
			t.Fatal(err)
		}
		verifyDeployment(t)
		if _, err := kubectl("rollout", "restart", deployment); err != nil {
			t.Fatal("restart dedicated runner", err)
		}
		stopPF()
		if _, err := kubectl("rollout", "status", deployment, "--timeout=120s"); err != nil {
			t.Fatal("runner rollout", err)
		}
		startPF(t)
		if name, err := kubectl("get", "pod", before, "--ignore-not-found", "-o", "name"); err != nil || name != "" {
			t.Fatalf("unleased worker after restart: %q %v", name, err)
		}
		if _, err := grant(1); !errors.Is(err, ErrPolicyFenced) {
			t.Fatalf("restart lost durable revocation: %v", err)
		}
		req := request(revision)
		if err := c.doJSON(context.WithValue(ctx, executionTicketKey{}, old.Ticket), http.MethodPost, "/v2/tasks/"+taskID+"/exec", req, nil); !errors.Is(err, ErrPolicyFenced) {
			t.Fatalf("pre-restart ticket accepted: %v", err)
		}
		if r := run(t, req); r.ExitCode != 0 || r.Stdout != "persisted\n" {
			t.Fatalf("exec after runner restart: %+v", r)
		}
		after := podOf(t, ComponentWorker)
		if after == before {
			t.Fatal("new lease adopted an unleased worker")
		}
		if _, err := c.Revoke(ctx, taskID, revision); err != nil || podOf(t, ComponentWorker) != after {
			t.Fatal("duplicate receipt removed replacement", err)
		}
	})

	t.Run("delete removes task objects", func(t *testing.T) {
		if _, err := c.Delete(ctx, taskID); err != nil {
			t.Fatal(err)
		}
		deadline := time.Now().Add(60 * time.Second)
		for {
			out, err := kubectl("get", "pods,svc,networkpolicy", "-l", LabelTaskHash+"="+h, "-o", "name")
			if err != nil {
				t.Fatalf("cannot verify deletion: %v", err)
			}
			if out == "" {
				break
			}
			if time.Now().After(deadline) {
				t.Fatalf("objects left after delete:\n%s", out)
			}
			time.Sleep(2 * time.Second)
		}
	})
}

func envDefault(k, def string) string {
	if v := strings.TrimSpace(os.Getenv(k)); v != "" {
		return v
	}
	return def
}

func regexpMatch(pattern, s string) bool {
	return regexp.MustCompile(pattern).MatchString(s)
}
