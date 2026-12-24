package agent

import (
	"crypto/sha256"
	"encoding/hex"
	"log/slog"
	"net/url"
	"strings"

	"github.com/telagod/safeguard/db"
	"github.com/telagod/safeguard/verifier"
)

// Unified Results classification at agent report time. One result record is one
// findings row: kind and a deterministic result_key are decided here, not by the
// AI briefing curator.

// resultReportFields are the optional kind-specific inputs report_finding
// accepts. Only the fields for the chosen kind are used; others are ignored.
type resultReportFields struct {
	Kind      string
	Provider  string
	Secret    string
	Resource  string
	Privilege string
	DataType  string
	Scope     string
}

type resultClassification struct {
	Kind string
	Key  string // empty means fall back to finding:<id> after insert
	Meta map[string]any
}

func normalizeResultKind(kind string) (string, error) {
	k := strings.ToLower(strings.TrimSpace(kind))
	if k == "" {
		return "", nil
	}
	if !db.ValidResultKind(k) {
		return "", db.ErrInvalidResultKind
	}
	return k, nil
}

// classifyResult validates the explicit kind, derives one when omitted, and
// builds the deterministic result key and kind-specific metadata.
func classifyResult(in db.RecordFindingInput, fields resultReportFields) (resultClassification, error) {
	kind, err := normalizeResultKind(fields.Kind)
	if err != nil {
		return resultClassification{}, err
	}
	rawText := strings.Join([]string{in.Name, in.Summary, in.Evidence}, "\n")
	explicitSecret := strings.TrimSpace(fields.Secret)

	if kind == "" {
		derived := db.DeriveResultKind(in.VulnClass, in.FindingCategory)
		switch {
		case explicitSecret != "":
			kind = db.ResultKindCredential
		case derived != "":
			kind = derived
		case len(verifier.ExtractAllSecrets(rawText)) > 0:
			kind = db.ResultKindCredential
		}
	}

	out := resultClassification{Kind: kind}
	if kind == "" {
		return out, nil
	}

	displayTarget := strings.TrimSpace(fields.Resource)
	if displayTarget == "" {
		displayTarget = firstURLInText(in.Summary + "\n" + in.Evidence)
	}
	if displayTarget != "" {
		if out.Meta == nil {
			out.Meta = map[string]any{}
		}
		out.Meta["target"] = displayTarget
	}

	switch kind {
	case db.ResultKindCredential:
		secret := explicitSecret
		var cand verifier.SecretCandidate
		if secret == "" {
			if cands := verifier.ExtractAllSecrets(rawText); len(cands) > 0 {
				cand = cands[0]
				secret = cand.Secret
			}
		}
		sha16 := ""
		if secret != "" {
			sha16 = verifier.SecretSHA16(secret)
			out.Key = "cred:" + sha16
		}
		provider := strings.TrimSpace(fields.Provider)
		origin := "unknown"
		if cand.Provider != "" || cand.Origin != "" {
			if provider == "" {
				provider = cand.Provider
			}
			if cand.Origin != "" {
				origin = cand.Origin
			}
		}
		if secret != "" {
			cls := verifier.ClassifySecret(secret, cand.SecretKind, "", rawText)
			if provider == "" {
				provider = cls.Provider
			}
			if cls.Origin != "" {
				origin = cls.Origin
			}
		}
		if provider != "" {
			if out.Meta == nil {
				out.Meta = map[string]any{}
			}
			out.Meta["provider"] = provider
		}
		if origin != "" && origin != "unknown" {
			if out.Meta == nil {
				out.Meta = map[string]any{}
			}
			out.Meta["origin"] = origin
		}
		if sha16 != "" {
			if out.Meta == nil {
				out.Meta = map[string]any{}
			}
			out.Meta["secret_sha16"] = sha16
		}
	case db.ResultKindAccess:
		if privilege := strings.TrimSpace(fields.Privilege); privilege != "" {
			if out.Meta == nil {
				out.Meta = map[string]any{}
			}
			out.Meta["privilege"] = privilege
		}
		if resource := strings.TrimSpace(fields.Resource); resource != "" {
			if out.Meta == nil {
				out.Meta = map[string]any{}
			}
			out.Meta["resource"] = resource
		}
		if keyTarget := resultKeyTarget(in, displayTarget); keyTarget != "" {
			out.Key = "access:" + shortSHA16(keyTarget)
		}
	case db.ResultKindData:
		dataType := strings.ToLower(strings.TrimSpace(fields.DataType))
		if dataType != "" {
			if out.Meta == nil {
				out.Meta = map[string]any{}
			}
			out.Meta["data_type"] = dataType
		}
		if scope := strings.TrimSpace(fields.Scope); scope != "" {
			if out.Meta == nil {
				out.Meta = map[string]any{}
			}
			out.Meta["scope"] = scope
		}
		if keyTarget := resultKeyTarget(in, displayTarget); keyTarget != "" {
			out.Key = "data:" + shortSHA16(keyTarget+"\x00"+dataType)
		}
	case db.ResultKindVulnerability:
		if fp := FindingFingerprint(in); fp != "" {
			out.Key = fp
		}
	}
	return out, nil
}

// resultKeyTarget builds the stable target portion of an access/data key from
// canonical asset ids and the normalized URL host/path (or bare path) taken
// from the resource or the finding text. Both parts are included when present
// so distinct resources on the same asset stay distinct; empty when neither can
// be determined (the caller then falls back to finding:<id>).
func resultKeyTarget(in db.RecordFindingInput, displayTarget string) string {
	var parts []string
	if key := canonicalFindingAssetKey(in.AssetIDs, ""); key != "" {
		parts = append(parts, key)
	}
	if norm := normalizeResultTarget(displayTarget); norm != "" {
		parts = append(parts, norm)
	}
	return strings.Join(parts, "|")
}

// normalizeResultTarget reduces a target string to a stable host + normalized
// path. Bare paths keep only the normalized path; scheme and query are dropped
// so reworded/parameterized variants dedup together.
func normalizeResultTarget(raw string) string {
	raw = strings.TrimSpace(raw)
	if raw == "" {
		return ""
	}
	if strings.Contains(raw, "://") {
		u, err := url.Parse(raw)
		if err == nil && strings.TrimSpace(u.Host) != "" {
			host := strings.ToLower(strings.TrimSuffix(u.Host, "."))
			path := normalizeEndpointPath(u.Path)
			if path == "" {
				return host
			}
			return host + path
		}
	}
	if strings.HasPrefix(raw, "/") {
		return normalizeEndpointPath(raw)
	}
	// host/path without a scheme: split off any query and normalize.
	before, _, _ := strings.Cut(raw, "?")
	before = strings.TrimRight(strings.ToLower(strings.TrimSpace(before)), "/")
	return before
}

func firstURLInText(text string) string {
	for _, raw := range fpURLRe.FindAllString(text, 1) {
		return strings.TrimRight(raw, ".,;:!?)")
	}
	return ""
}

func shortSHA16(s string) string {
	sum := sha256.Sum256([]byte(s))
	return hex.EncodeToString(sum[:8])
}

// resultKeyDuplicate reports an already registered live finding with the same
// non-empty result key, skipping dismissed statuses (same semantics as
// fingerprintDuplicate: a false positive or ignored row must not suppress a
// fresh report).
func (t *ToolSet) resultKeyDuplicate(resultKey string) (findingFingerprintMatch, bool) {
	if t.ts == nil || strings.TrimSpace(resultKey) == "" {
		return findingFingerprintMatch{}, false
	}
	matches, err := t.ts.FindingsByResultKey(resultKey)
	if err != nil {
		slog.Warn("[dedup] result-key lookup skipped: failed to list findings", "err", err)
		return findingFingerprintMatch{}, false
	}
	for _, m := range matches {
		if m.FindingID <= 0 || isDismissedFindingStatus(m.Status) {
			continue
		}
		return findingFingerprintMatch{
			FindingID:   m.FindingID,
			NodeID:      m.NodeID,
			Fingerprint: resultKey,
		}, true
	}
	return findingFingerprintMatch{}, false
}
