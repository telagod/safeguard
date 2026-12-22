package sandbox

import (
	"os"
	"strings"
	"testing"
)

// The optional full worker is an opt-in image; keep its key toolchain and
// compose/release wiring from silently disappearing.
func TestWorkerFullImageIsWired(t *testing.T) {
	raw, err := os.ReadFile("../Dockerfile.worker-full")
	if err != nil {
		t.Fatal(err)
	}
	dockerfile := string(raw)
	for _, want := range []string{
		"bbot", "impacket", "certipy", "bloodhound", "playwright-cli",
		"playwright-mcp", "hashcat", "hydra", "john", "jadx",
		"safeguard-exec-wrap", "USER 10001:10001",
	} {
		if !strings.Contains(dockerfile, want) {
			t.Errorf("Dockerfile.worker-full no longer mentions %q", want)
		}
	}
	for _, tc := range []struct {
		file string
		want string
	}{
		{"../docker-compose.yml", "safeguard-worker-full"},
		{"../docker-compose.ghcr.yml", "safeguard-worker-full"},
		{"../.github/workflows/release.yml", "Dockerfile.worker-full"},
	} {
		raw, err := os.ReadFile(tc.file)
		if err != nil {
			t.Fatal(err)
		}
		if !strings.Contains(string(raw), tc.want) {
			t.Errorf("%s no longer wires %q", tc.file, tc.want)
		}
	}
}
