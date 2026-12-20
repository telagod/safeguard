package sandbox

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/netip"
	"os"
	"os/exec"
	"path/filepath"
	"reflect"
	"regexp"
	"slices"
	"strings"
	"testing"

	"gopkg.in/yaml.v3"
)

const kubeChartDir = "../deploy/helm/safeguard"

// TestKubeChartPolicy renders the Helm chart and compares the admission
// policy data with what the backend sends to the API server: the worker's
// volumes, mounts and environment, the egress proxy's environment and
// SAFEGUARD_NEVER_CIDRS, and the commands it runs in a proxy pod. A change to
// those in kube.go fails here until deploy/helm/safeguard/templates/admission.yaml
// follows. It needs helm: the ubuntu runners of CI have it, so CI never skips.
func TestKubeChartPolicy(t *testing.T) {
	helm, err := exec.LookPath("helm")
	if err != nil {
		if os.Getenv("CI") != "" {
			t.Fatal("helm is not installed: CI must run this test")
		}
		t.Skip("helm is not installed")
	}
	// Read the chart in this process for the Go test cache. The private copy
	// also exercises the template guard independently of Helm schema support.
	withoutSchema := t.TempDir()
	if err := os.CopyFS(withoutSchema, os.DirFS(kubeChartDir)); err != nil {
		t.Fatal(err)
	}
	if err := os.Remove(filepath.Join(withoutSchema, "values.schema.json")); err != nil {
		t.Fatal(err)
	}
	k3s := []string{`sandbox.clusterCIDRs=["10.42.0.0/16","10.43.0.0/16","172.18.0.0/16"]`,
		`networkPolicy.apiServerCIDRs=["10.43.0.1/32","172.18.0.2/32"]`}
	for _, set := range []struct {
		name, serviceHost string
		values            []string
	}{
		{"k3s", "10.43.0.1", k3s},
		// A public service range, IPv6 in upper case, denied CIDRs with host
		// bits and inside each other.
		{"public", "34.118.224.1", []string{`sandbox.clusterCIDRs=["10.8.0.0/14","34.118.224.0/20","FD00:10:42::/56"]`,
			`sandbox.proxyDeniedCIDRs=["35.200.0.0/16","34.118.0.0/16","198.51.100.7/24","35.200.1.0/24"]`,
			`networkPolicy.apiServerCIDRs=["34.118.224.1/32"]`}},
	} {
		t.Run(set.name, func(t *testing.T) { checkChartPolicy(t, helm, set.serviceHost, set.values, ModeRequired) })
	}
	t.Run("explicit_shared", func(t *testing.T) {
		checkChartPolicy(t, helm, "10.43.0.1", append(k3s, `sandbox.runIsolation="shared"`), IsolationShared)
	})
	for _, tc := range []struct{ name, value, field string }{
		{"invalid_mode", `sandbox.runIsolation="optional"`, "runIsolation"},
		{"deleted_mode", `sandbox.runIsolation=null`, "runIsolation"},
		{"panel_override", `panel.env.SAFEGUARD_RUN_ISOLATION="shared"`, EnvRunIsolation},
		{"panel_sandbox_off", `panel.env.SAFEGUARD_SANDBOX="off"`, EnvSandboxMode},
		{"panel_unisolated", `panel.env.SAFEGUARD_ALLOW_UNISOLATED="1"`, "SAFEGUARD_ALLOW_UNISOLATED"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			for _, chart := range []string{kubeChartDir, withoutSchema} {
				if _, err := templateChart(t, helm, chart, append(k3s, tc.value)); err == nil || !strings.Contains(err.Error(), tc.field) {
					t.Fatalf("expected Helm to reject %s in %s, got %v", tc.value, chart, err)
				}
			}
		})
	}
}

// chartPolicy is the data of the admission policies (their JSON variables).
type chartPolicy struct {
	WorkerVolumes      map[string]struct{ MountPath, SizeLimit string }
	WorkerMountPattern string
	WorkerEnv          [][2]string // name, RE2 pattern of the value
	ProxyEnv           []string
	NeverCIDRs         []string
	ProxyProbes        [][]string
	panelEnv           map[string]string
	runnerEnv          map[string]string
	admission          map[string]string
}

func (p chartPolicy) checkIsolation(t *testing.T, want string) {
	t.Helper()
	if p.panelEnv[EnvSandboxMode] != ModeRequired || p.runnerEnv[EnvRunnerBackend] != BackendKubernetes {
		t.Fatal("chart must require a sandbox and use the Kubernetes backend")
	}
	for name, env := range map[string]map[string]string{"panel": p.panelEnv, "runner": p.runnerEnv} {
		if got := env[EnvRunIsolation]; got != want {
			t.Errorf("%s %s = %q, want %q", name, EnvRunIsolation, got, want)
		}
		if _, ok := env["SAFEGUARD_ALLOW_UNISOLATED"]; ok {
			t.Errorf("unexpected unisolated override on %s", name)
		}
	}
}

// Check the rendered CEL text and its regex data against the backend's names
// and paths. The fake API stores the submitted objects without evaluating CEL.
func (p chartPolicy) checkAdmission(t *testing.T, kt *kubeTask, mode string) {
	t.Helper()
	for name, prefix := range map[string]string{kt.workerPod: "safeguard-w-", kt.proxyPod: "safeguard-p-"} {
		if !strings.HasPrefix(name, prefix+kt.hash+"-") || !kubePodNameRE.MatchString(name) {
			t.Fatalf("invalid backend task pod name %q", name)
		}
	}
	start := len("safeguard-w-")
	hash := fmt.Sprintf(".substring(%d, %d)", start, start+len(kt.hash))
	for _, tc := range []struct {
		policy, source string
		count          int
	}{
		{"task-pods", "object.metadata.name", 1},
		{"task-objects", "request.name", 2},                 // create/update labels and update/delete ownership
		{"task-networkpolicies", "object.metadata.name", 2}, // worker and proxy selectors
	} {
		if strings.Count(p.admission[tc.policy], tc.source+hash) != tc.count {
			t.Errorf("%s must extract the task hash with %s%s", tc.policy, tc.source, hash)
		}
	}
	workerSource := "m.subPath == 'tasks/' + object.metadata.annotations['safeguard.task']"
	if mode == ModeRequired {
		workerSource += " + m.mountPath.substring(size('/workspace'))"
	}
	for policy, checks := range map[string][]string{
		"task-objects": {
			"request.name.matches('^safeguard-[wp]-[0-9a-f]{32}-[0-9a-f]{6}$')",
			"request.name.matches(request.resource.resource == 'services' ? '^safeguard-p-[0-9a-f]{32}$' : '^safeguard-[wp]-[0-9a-f]{32}$')",
		},
		"task-pods": {
			"object.metadata.name.matches('^safeguard-[wp]-[0-9a-f]{32}-[0-9a-f]{6}$')",
			"object.metadata.annotations['safeguard.task'].matches('^[a-zA-Z0-9][a-zA-Z0-9_.-]{0,63}$')",
			"!object.metadata.annotations['safeguard.task'].contains('..')",
			"variables.c.name == 'worker' && variables.c.image == '" + p.runnerEnv[EnvWorkerImage] + "'",
			"variables.c.name == 'egress-proxy' && variables.c.image == '" + p.runnerEnv[EnvProxyImage] + "'",
			"variables.c.command == ['/usr/local/bin/safeguard-exec-wrap', '--init-v2']",
			"variables.c.workingDir == '/workspace'",
			"object.spec.restartPolicy == 'Never'",
			"object.spec.activeDeadlineSeconds > 0 && object.spec.activeDeadlineSeconds <= 7200",
			"v.persistentVolumeClaim.claimName == '" + p.runnerEnv["SAFEGUARD_KUBE_DATA_CLAIM"] + "'",
			"size(variables.c.volumeMounts.filter(m, m.name == 'data')) == 1",
			"!has(m.subPathExpr)",
			"m.mountPath.matches(variables.workerMountPattern)",
			workerSource + ")",
			"m.mountPath == '/audit' && m.subPath == 'egress-audit/' + object.metadata.annotations['safeguard.task']",
		},
	} {
		for _, check := range checks {
			if !strings.Contains(p.admission[policy], check) {
				t.Errorf("%s is missing %s", policy, check)
			}
		}
	}
	mount := regexp.MustCompile(p.WorkerMountPattern)
	for _, target := range []string{"/workspace", "/workspace/main", "/workspace/i1", "/workspace/i27",
		"/workspace/", "/workspace/i0", "/workspace/i01", "/workspace/main/x", "/workspace/../main",
		"/workspace/i2/../i3", "/workspace/i42/", "/workspace/i-1", "/workspace2/main", "/audit"} {
		want := target == "/workspace"
		if mode == ModeRequired {
			want = target == "/workspace/main" || target == "/workspace/i1" || target == "/workspace/i27"
		}
		if mount.MatchString(target) != want {
			t.Errorf("%s worker mount pattern %q accepts wrong paths for %s", mode, p.WorkerMountPattern, target)
		}
	}
}

func templateChart(t *testing.T, helm, chart string, values []string) ([]byte, error) {
	t.Helper()
	args := []string{"template", "rel", chart, "-n", "safeguard", "--kube-version", "1.31.0",
		"--set", "images.tag=test", "--set", "existingSecret=safeguard-secrets"}
	for _, v := range values {
		args = append(args, "--set-json", v)
	}
	var stderr bytes.Buffer
	cmd := exec.CommandContext(t.Context(), helm, args...)
	home := t.TempDir()
	cmd.Env = []string{"HOME=" + home, "KUBECONFIG=" + filepath.Join(home, "kubeconfig")}
	cmd.Stderr = &stderr
	out, err := cmd.Output()
	if err != nil {
		return nil, fmt.Errorf("helm template: %w: %s", err, stderr.String())
	}
	return out, nil
}

func renderChartPolicy(t *testing.T, helm string, values []string) chartPolicy {
	t.Helper()
	out, err := templateChart(t, helm, kubeChartDir, values)
	if err != nil {
		t.Fatal(err)
	}
	exprs := map[string]string{}
	p := chartPolicy{panelEnv: map[string]string{}, runnerEnv: map[string]string{}, admission: map[string]string{}}
	deployments := map[string]map[string]string{"rel-safeguard-panel": p.panelEnv, "rel-safeguard-runner": p.runnerEnv}
	bindings := map[string]bool{}
	dec := yaml.NewDecoder(bytes.NewReader(out))
	for {
		var doc struct {
			Kind     string
			Metadata struct{ Name string }
			Spec     struct {
				FailurePolicy     string   `yaml:"failurePolicy"`
				PolicyName        string   `yaml:"policyName"`
				ValidationActions []string `yaml:"validationActions"`
				Validations       []struct{ Expression string }
				Variables         []struct{ Name, Expression string }
				Template          struct {
					Spec struct {
						Containers []struct {
							Env []struct{ Name, Value string }
						}
					}
				}
			}
		}
		if err := dec.Decode(&doc); errors.Is(err, io.EOF) {
			break
		} else if err != nil {
			t.Fatal(err)
		}
		name := strings.TrimPrefix(doc.Metadata.Name, "safeguard-rel-safeguard-")
		switch {
		case doc.Kind == "ValidatingAdmissionPolicy":
			if doc.Spec.FailurePolicy != "Fail" || len(doc.Spec.Validations) == 0 {
				t.Fatalf("admission policy %s must fail closed", name)
			}
			for _, v := range doc.Spec.Variables {
				exprs[v.Name] = v.Expression
				p.admission[name] += v.Expression + "\n"
			}
			for _, v := range doc.Spec.Validations {
				p.admission[name] += v.Expression + "\n"
			}
		case doc.Kind == "ValidatingAdmissionPolicyBinding":
			bindings[name] = doc.Spec.PolicyName == doc.Metadata.Name && slices.Equal(doc.Spec.ValidationActions, []string{"Deny"})
		case doc.Kind == "Deployment" && deployments[doc.Metadata.Name] != nil:
			env := deployments[doc.Metadata.Name]
			containers := doc.Spec.Template.Spec.Containers
			if len(containers) != 1 {
				t.Fatalf("%s must render exactly one container", doc.Metadata.Name)
			}
			for _, e := range containers[0].Env {
				if _, exists := env[e.Name]; exists {
					t.Fatalf("duplicate %s in %s", e.Name, doc.Metadata.Name)
				}
				env[e.Name] = e.Value
			}
		}
	}
	for _, name := range []string{"task-pods", "task-objects", "task-services", "task-networkpolicies"} {
		if p.admission[name] == "" || !bindings[name] {
			t.Fatalf("no mandatory admission policy and denying binding for %s", name)
		}
	}
	for name, v := range map[string]any{"workerVolumes": &p.WorkerVolumes, "workerEnv": &p.WorkerEnv,
		"workerMountPattern": &p.WorkerMountPattern, "proxyEnv": &p.ProxyEnv, "neverCIDRs": &p.NeverCIDRs, "proxyProbes": &p.ProxyProbes} {
		if err := json.Unmarshal([]byte(exprs[name]), v); err != nil {
			t.Fatalf("policy variable %s: %v", name, err)
		}
	}
	if len(p.runnerEnv) == 0 || len(p.panelEnv) == 0 {
		t.Fatal("missing panel or runner Deployment environment")
	}
	return p
}

func checkChartPolicy(t *testing.T, helm, serviceHost string, values []string, mode string) {
	pol := renderChartPolicy(t, helm, values)
	pol.checkIsolation(t, mode)
	// The backend as the runner builds it from the environment the chart sets.
	for _, kv := range os.Environ() {
		if k, _, _ := strings.Cut(kv, "="); strings.HasPrefix(k, "SAFEGUARD_") {
			t.Setenv(k, "")
		}
	}
	for k, v := range pol.runnerEnv {
		if strings.HasPrefix(k, "SAFEGUARD_KUBE_") {
			t.Setenv(k, v)
		}
	}
	t.Setenv("KUBERNETES_SERVICE_HOST", serviceHost)
	t.Setenv("KUBERNETES_SERVICE_PORT", "443")
	cfg, err := KubeConfigFromEnv()
	if err != nil {
		t.Fatal(err)
	}
	cfg.WorkerImage = pol.runnerEnv[EnvWorkerImage]
	cfg.ProxyImage = pol.runnerEnv[EnvProxyImage]
	f, srv := newFakeKubeAPI(t)
	b := newTestKubeBackend(t, f, srv, func(c *KubeConfig) {
		test := *c
		*c = cfg
		c.APIServer, c.TokenPath, c.Namespace, c.allowPlainHTTP = test.APIServer, test.TokenPath, test.Namespace, true
		c.WorkspaceRoot, c.AuditRoot = test.WorkspaceRoot, test.AuditRoot
	})
	if _, err := b.Exec(context.Background(), "task-1", execReq("id")); err != nil {
		t.Fatal(err)
	}
	task := b.getTask("task-1")
	if task == nil {
		t.Fatal("fake API lost the task before checking its objects")
	}
	kt := *task
	pol.checkAdmission(t, &kt, mode)
	f.mu.Lock()
	execs, containers := f.execs, f.execContainers
	f.mu.Unlock()
	worker, proxy := f.obj("pods", kt.workerPod), f.obj("pods", kt.proxyPod)
	if worker == nil || proxy == nil {
		t.Fatalf("pods created: %v", f.opsSnapshot())
	}
	// The fake API exercise above supplies the task's probes and proxy. Build
	// the strict worker with the assigned leaf directly, without root-owned
	// directories or a privileged runner in this chart test.
	strict := &KubernetesBackend{cfg: b.cfg}
	strict.cfg.RestrictRunAccess = true
	if mode == ModeRequired {
		kt.run = runChecks{leaf: "main"}
		worker = strict.workerPodObj(kt.workerPod, &kt)
	}

	// Worker volumes and mounts: the data claim and the policy's emptyDirs.
	vols, _ := dig(worker, "spec", "volumes").([]any)
	if len(vols) != 1+len(pol.WorkerVolumes) {
		t.Errorf("worker volumes %v, the policy admits data and %v", vols, pol.WorkerVolumes)
	}
	for _, v := range vols {
		name, _ := dig(v, "name").(string)
		want := map[string]any{"name": name, "emptyDir": map[string]any{"medium": "Memory", "sizeLimit": pol.WorkerVolumes[name].SizeLimit}}
		if name == "data" {
			want = map[string]any{"name": name, "persistentVolumeClaim": map[string]any{"claimName": cfg.DataClaim}}
		}
		if !reflect.DeepEqual(v, want) {
			t.Errorf("worker volume %v, the policy admits %v", v, want)
		}
	}
	mounts := func(pod map[string]any, target, source string) {
		t.Helper()
		ms, _ := dig(pod, "spec", "containers", 0, "volumeMounts").([]any)
		if len(ms) != len(dig(pod, "spec", "volumes").([]any)) {
			t.Errorf("%d mounts for %d volumes", len(ms), len(dig(pod, "spec", "volumes").([]any)))
		}
		seen := map[string]bool{}
		for _, m := range ms {
			name, _ := dig(m, "name").(string)
			if seen[name] {
				t.Fatalf("volume %s mounted multiple times", name)
			}
			seen[name] = true
			want := map[string]any{"name": name, "mountPath": pol.WorkerVolumes[name].MountPath}
			if name == "data" {
				want["mountPath"], want["subPath"] = target, source
			}
			if !reflect.DeepEqual(m, want) {
				t.Errorf("mount %v, the policy admits %v", m, want)
			}
		}
		if !seen["data"] {
			t.Fatal("missing data mount")
		}
	}
	if dig(worker, "spec", "containers", 0, "workingDir") != "/workspace" {
		t.Fatal("worker must start in /workspace")
	}
	if mode == ModeRequired {
		mounts(worker, "/workspace/main", "tasks/task-1/main")
		kt.run = runChecks{leaf: "i27"}
		mounts(strict.workerPodObj(kt.workerPod, &kt), "/workspace/i27", "tasks/task-1/i27")
	} else {
		mounts(worker, "/workspace", "tasks/task-1")
	}
	mounts(proxy, "/audit", "egress-audit/task-1")

	// Environments: the worker's names in order with values matching the
	// policy's patterns (an IPv6 proxy address too), the proxy's names in order.
	env := func(pod map[string]any) (names, values []string) {
		for _, e := range dig(pod, "spec", "containers", 0, "env").([]any) {
			if len(e.(map[string]any)) != 2 {
				t.Errorf("env entry %v is not a name and a value", e)
			}
			n, _ := dig(e, "name").(string)
			v, _ := dig(e, "value").(string)
			names, values = append(names, n), append(values, v)
		}
		return names, values
	}
	workerEnv := func(names, values []string) {
		if len(names) != len(pol.WorkerEnv) {
			t.Errorf("worker env %v, the policy admits %v", names, pol.WorkerEnv)
			return
		}
		for i, p := range pol.WorkerEnv {
			if !strings.HasPrefix(p[1], "^") || !strings.HasSuffix(p[1], "$") || names[i] != p[0] || !regexp.MustCompile(p[1]).MatchString(values[i]) {
				t.Errorf("worker env %d: %s=%q, the policy admits %s matching %s", i, names[i], values[i], p[0], p[1])
			}
		}
	}
	workerEnv(env(worker))
	var names, vals []string
	for _, kv := range workerBaseEnv("fd00:10:43::a") {
		names, vals = append(names, kv[0]), append(vals, kv[1])
	}
	workerEnv(names, vals)
	names, vals = env(proxy)
	if !slices.Equal(names, pol.ProxyEnv) {
		t.Errorf("proxy env %v, the policy admits %v", names, pol.ProxyEnv)
	}

	// SAFEGUARD_NEVER_CIDRS: the policy's list, masked as its CEL does.
	var never []string
	for _, c := range pol.NeverCIDRs {
		if !strings.HasPrefix(c, "::ffff:") {
			c = netip.MustParsePrefix(c).Masked().String()
		}
		never = append(never, c)
	}
	got := ""
	if i := slices.Index(names, "SAFEGUARD_NEVER_CIDRS"); i >= 0 {
		got = vals[i]
	}
	if want := strings.Join(never, ","); got != want {
		t.Errorf("SAFEGUARD_NEVER_CIDRS from the backend:\n%s\nfrom the chart:\n%s", got, want)
	}

	// Exec into a proxy pod: exactly the policy's probes, each run.
	var ran [][]string
	for i, argv := range execs {
		if containers[i] == kubeProxyName && !slices.ContainsFunc(ran, func(r []string) bool { return slices.Equal(r, argv) }) {
			ran = append(ran, argv)
		}
	}
	slices.SortFunc(ran, slices.Compare[[]string])
	slices.SortFunc(pol.ProxyProbes, slices.Compare[[]string])
	if !reflect.DeepEqual(ran, pol.ProxyProbes) {
		t.Errorf("commands run in the proxy pod %q, the policy admits %q", ran, pol.ProxyProbes)
	}
}
