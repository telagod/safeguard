package sandbox

import (
	"os"
	"path/filepath"
	"testing"
)

func TestEgressEndpointRoundTrip(t *testing.T) {
	root := t.TempDir()
	want := EgressEndpoint{Host: "safeguard-egress-7", IP: "172.23.0.2", HTTPPort: 3128, SocksPort: 1080}
	if err := WriteEgressEndpoint(root, "7", want); err != nil {
		t.Fatal(err)
	}
	got, ok := ReadEgressEndpoint(root, "7")
	if !ok || got != want {
		t.Fatalf("ReadEgressEndpoint = %+v, %v; want %+v", got, ok, want)
	}
	if _, ok := ReadEgressEndpoint(root, "8"); ok {
		t.Fatal("missing endpoint should not be present")
	}
	if err := WriteEgressEndpoint(root, "../escape", want); err == nil {
		t.Fatal("path-traversal task id must be rejected")
	}
	if err := os.WriteFile(filepath.Join(root, "7", EgressEndpointFileName), []byte(`{"host":"","http_port":0}`), 0o644); err != nil {
		t.Fatal(err)
	}
	if _, ok := ReadEgressEndpoint(root, "7"); ok {
		t.Fatal("malformed endpoint should be rejected")
	}
}
