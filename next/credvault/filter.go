package credvault

import (
	"context"
	"encoding/json"
	"log"
	"strings"

	"github.com/telagod/safeguard/next/store"
	"github.com/telagod/safeguard/verifier"
)

// IsEphemeralGoogleAccessToken reports whether secret is a Google OAuth access
// token (ya29.*), which expires in ~1 hour. Scraping these from public dumps
// yields thousands of instantly-dead rows and wasted probe traffic.
func IsEphemeralGoogleAccessToken(secret string) bool {
	s := strings.TrimSpace(secret)
	return strings.HasPrefix(s, "ya29.")
}

// ShouldSkipAutoIngest decides whether an automatically harvested credential
// (from workspace files, notes, auto-bash scans) is low-value noise that should
// NOT enter the credential vault at all. Explicit operator/claim entries are
// still allowed so nothing is silently lost when a worker deliberately submits it.
func ShouldSkipAutoIngest(c *store.Credential) bool {
	if c == nil {
		return true
	}
	sec := strings.TrimSpace(c.Secret)
	if sec == "" {
		return true
	}
	// Skip Google OAuth access tokens (ya29.*) from automatic harvesting: they
	// expire within an hour and produce hundreds of oauth_revoked rows.
	if IsEphemeralGoogleAccessToken(sec) {
		return true
	}
	// Skip obviously broken/truncated GCP service account JSON blobs.
	if strings.Contains(sec, "service_account") && !strings.Contains(sec, "PRIVATE KEY") {
		return true
	}
	// Classify shape: skip pure unknown placeholders that have no verifier pack
	// (kind='credential'/provider='credential' with no recognizable prefix).
	cls := verifier.ClassifySecret(sec, c.Kind, c.BaseURL, c.SourcePath+" "+c.SourceURL)
	if cls.Provider == "" || cls.Provider == "unknown" {
		if strings.EqualFold(c.Provider, "credential") || c.Provider == "" {
			return true
		}
	}
	return false
}

// IsAutoSource reports whether the credential source is an automatic harvest
// (as opposed to an explicit worker claim or operator manual entry).
func IsAutoSource(sourceKind string) bool {
	switch strings.ToLower(strings.TrimSpace(sourceKind)) {
	case "sandbox_file", "notes", "auto_bash", "loot":
		return true
	}
	return false
}

// RunNoisePruneIfNeeded deletes legacy low-value credential rows once (ephemeral
// Google OAuth access tokens, revoked OAuth tokens, malformed/incomplete secrets,
// and generic placeholder rows with no verifier pack). Idempotent via setting marker.
func (s *Service) RunNoisePruneIfNeeded(ctx context.Context) int64 {
	if s == nil || s.st == nil {
		return 0
	}
	const key = "credential_noise_prune_version"
	const version = 1
	cur := 0
	if raw, _, found, err := s.st.GetSetting(ctx, key); err == nil && found {
		_ = json.Unmarshal(raw, &cur)
	}
	if cur >= version {
		return 0
	}
	n, err := s.st.PruneNoiseCredentials(ctx)
	if err != nil {
		log.Printf("[credvault] noise prune failed: %v", err)
		return 0
	}
	_ = s.st.SetSetting(ctx, key, map[string]int{"version": version}, "")
	log.Printf("[credvault] pruned %d noise credential rows (ephemeral OAuth tokens / malformed / placeholder unsupported)", n)
	return n
}
