package sandbox

import (
	"encoding/json"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"
)

// SAFEGUARD_SANDBOX=off must be a first-class single-container deployment: the
// overlay has to gate the runner and egress router off, make the runner
// dependency optional, and build the panel from the full Dockerfile so the
// agent toolchain is present. It also has to render without any runner token.
func TestSandboxOffOverlayRendersWithoutRunner(t *testing.T) {
	root := filepath.Join("..")
	overlayFile := filepath.Join(root, "docker-compose.sandbox-off.yml")
	raw, err := os.ReadFile(overlayFile)
	if err != nil {
		t.Fatalf("read overlay: %v", err)
	}
	text := string(raw)
	for _, needle := range []string{
		"SAFEGUARD_SANDBOX: off",
		"dockerfile: ${SAFEGUARD_SANDBOX_OFF_DOCKERFILE:-Dockerfile}",
		"required: false",
		`profiles: ["sandbox-required"]`,
	} {
		if !strings.Contains(text, needle) {
			t.Errorf("docker-compose.sandbox-off.yml missing %q", needle)
		}
	}

	if _, err := exec.LookPath("docker"); err != nil {
		t.Skip("docker CLI not available; static overlay assertions passed")
	}
	env := make([]string, 0, len(os.Environ())+2)
	for _, kv := range os.Environ() {
		if strings.HasPrefix(kv, "SAFEGUARD_RUNNER_TOKEN=") ||
			strings.HasPrefix(kv, "SAFEGUARD_SANDBOX=") ||
			strings.HasPrefix(kv, "SAFEGUARD_SANDBOX_OFF_DOCKERFILE=") {
			continue
		}
		env = append(env, kv)
	}
	env = append(env, "POSTGRES_PASSWORD=test")
	cmd := exec.Command("docker", "compose",
		"-f", filepath.Join(root, "docker-compose.yml"),
		"-f", overlayFile, "config", "--format", "json")
	cmd.Env = env
	out, err := cmd.CombinedOutput()
	if err != nil {
		t.Fatalf("docker compose config failed without a runner token: %v\n%s", err, out)
	}
	var cfg composeProject
	if err := json.Unmarshal(out, &cfg); err != nil {
		t.Fatalf("unmarshal compose json: %v", err)
	}
	if _, ok := cfg.Services["safeguard-runner"]; ok {
		t.Error("off-mode compose still starts safeguard-runner")
	}
	if _, ok := cfg.Services["safeguard-egress-router"]; ok {
		t.Error("off-mode compose still starts safeguard-egress-router")
	}
	svc, ok := cfg.Services["safeguard"]
	if !ok {
		t.Fatal("off-mode compose dropped the safeguard service")
	}
	if svc.Environment["SAFEGUARD_SANDBOX"] != "off" {
		t.Errorf("SAFEGUARD_SANDBOX = %q, want off", svc.Environment["SAFEGUARD_SANDBOX"])
	}
}
