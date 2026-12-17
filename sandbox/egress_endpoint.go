package sandbox

import (
	"encoding/json"
	"errors"
	"os"
	"path/filepath"
	"strings"
)

// EgressEndpointFileName is the runner-written record of a task's egress proxy
// endpoint in its audit directory. The panel reads it so the target gate can
// recognize the platform-owned per-task proxy as infrastructure (the same way
// it recognizes the recording/global proxy) instead of asking for destination
// approval when an agent names the proxy on a command line.
const EgressEndpointFileName = "egress-endpoint.json"

// EgressEndpoint is the address of one task's sandbox egress proxy.
type EgressEndpoint struct {
	Host      string `json:"host"` // docker DNS name, e.g. safeguard-egress-76
	IP        string `json:"ip,omitempty"`
	HTTPPort  int    `json:"http_port"`
	SocksPort int    `json:"socks_port"`
}

// WriteEgressEndpoint atomically writes ep into auditRoot/<taskID>.
func WriteEgressEndpoint(auditRoot, taskID string, ep EgressEndpoint) error {
	if strings.TrimSpace(auditRoot) == "" || !validEndpointTaskID(taskID) {
		return errors.New("invalid egress endpoint path")
	}
	dir := filepath.Join(auditRoot, taskID)
	if err := os.MkdirAll(dir, 0o775); err != nil {
		return err
	}
	raw, err := json.Marshal(ep)
	if err != nil {
		return err
	}
	tmp, err := os.CreateTemp(dir, ".egress-endpoint-*")
	if err != nil {
		return err
	}
	name := tmp.Name()
	defer func() { _ = os.Remove(name) }()
	if _, err := tmp.Write(raw); err != nil {
		_ = tmp.Close()
		return err
	}
	if err := tmp.Chmod(0o644); err != nil {
		_ = tmp.Close()
		return err
	}
	if err := tmp.Close(); err != nil {
		return err
	}
	return os.Rename(name, filepath.Join(dir, EgressEndpointFileName))
}

// ReadEgressEndpoint reads the endpoint record written for taskID. A missing,
// malformed or out-of-range record is reported as not present.
func ReadEgressEndpoint(auditRoot, taskID string) (EgressEndpoint, bool) {
	if strings.TrimSpace(auditRoot) == "" || !validEndpointTaskID(taskID) {
		return EgressEndpoint{}, false
	}
	raw, err := os.ReadFile(filepath.Join(auditRoot, taskID, EgressEndpointFileName))
	if err != nil {
		return EgressEndpoint{}, false
	}
	return ParseEgressEndpoint(raw)
}

func validEndpointTaskID(taskID string) bool {
	return taskID != "" && filepath.Base(taskID) == taskID && taskID != "." && taskID != ".."
}

// ParseEgressEndpoint is a small helper used by tests and error-tolerant
// callers that already loaded JSON from disk.
func ParseEgressEndpoint(raw []byte) (EgressEndpoint, bool) {
	var ep EgressEndpoint
	if err := json.Unmarshal(raw, &ep); err != nil {
		return EgressEndpoint{}, false
	}
	if ep.Host == "" || ep.HTTPPort < 1 || ep.HTTPPort > 65535 || ep.SocksPort < 0 || ep.SocksPort > 65535 {
		return EgressEndpoint{}, false
	}
	return ep, true
}
