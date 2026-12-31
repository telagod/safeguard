package egressctl

import (
	"context"
	"encoding/json"
	"os"
	"path/filepath"
	"testing"

	"github.com/telagod/safeguard/next/models"
	"github.com/telagod/safeguard/next/netguard"
	"github.com/telagod/safeguard/next/settings"
)

func TestPlatformPolicyFilesWrittenOnPush(t *testing.T) {
	dir := t.TempDir()
	c := New(nil, &models.SecretBox{}, netguard.New(), func() settings.Settings {
		s := settings.Default()
		s.Egress.Mode = "direct" // even direct returns error/empty proxies for platform sandbox -> blocked
		return s
	}, nil)
	c.SetPlatformPolicyDir(dir)
	_, _ = c.Push(context.Background())
	b, err := os.ReadFile(filepath.Join(dir, "upstream-proxy.json"))
	if err != nil {
		t.Fatalf("expected upstream-proxy.json written: %v", err)
	}
	var cfg map[string]any
	_ = json.Unmarshal(b, &cfg)
	if cfg["mode"] != "blocked" {
		t.Fatalf("expected blocked fail-closed mode on direct/empty pool, got %v", cfg["mode"])
	}
	if _, err := os.Stat(filepath.Join(dir, "deny-rules.json")); err != nil {
		t.Fatalf("expected deny-rules.json written: %v", err)
	}
}
