package verifier

import (
	"embed"
	"net/http"
)

//go:embed packs/*.yaml
var EmbeddedPacksFS embed.FS

// Liveness mirrors deterministic secret/exposure states produced by Stage 2 verifiers.
type Liveness string

const (
	LivenessLive        Liveness = "live"
	LivenessLimited     Liveness = "limited"
	LivenessExhausted   Liveness = "exhausted"
	LivenessRevoked     Liveness = "revoked"
	LivenessUnreachable Liveness = "unreachable"
	LivenessUnverified  Liveness = "unverified"
)

// Verdict maps funnel outcome into persistent DB verdict values.
type Verdict string

const (
	VerdictConfirmed    Verdict = "confirmed"
	VerdictRejected     Verdict = "rejected"
	VerdictInconclusive Verdict = "inconclusive"
	VerdictError        Verdict = "error"
)

// SecretCandidate holds a single extracted credential/secret from a finding.
type SecretCandidate struct {
	Secret       string `json:"-"`
	SecretKind   string `json:"secret_kind"`
	Secondary    string `json:"-"`
	SessionToken string `json:"-"`
	BaseURL      string `json:"base_url,omitempty"`
	Provider     string `json:"provider,omitempty"` // canonical provider id
	Origin       string `json:"origin,omitempty"`   // official | gateway | agent_platform | cloud_iam | unknown
}

// CandidateContext holds Gate 1 extracted attributes ready for Stage 2 probing.
type CandidateContext struct {
	FindingID    int64             `json:"finding_id"`
	TaskID       int64             `json:"task_id,omitempty"`
	AssetID      int64             `json:"asset_id,omitempty"`
	Domain       string            `json:"domain"`
	VulnType     string            `json:"vuln_type"`
	Title        string            `json:"title"`
	Summary      string            `json:"summary"`
	Secret       string            `json:"-"`
	SecretKind   string            `json:"secret_kind,omitempty"`
	Provider     string            `json:"provider,omitempty"`
	Origin       string            `json:"origin,omitempty"`
	Secondary    string            `json:"-"` // e.g., AWS SecretAccessKey
	SessionToken string            `json:"-"` // e.g., AWS X-Amz-Security-Token for ASIA temporary keys
	BaseURL      string            `json:"base_url,omitempty"`
	TargetHost   string            `json:"target_host,omitempty"`
	TargetPort   int               `json:"target_port,omitempty"`
	RawText      string            `json:"-"`
	ExtraSecrets []SecretCandidate `json:"-"`
}

// Gate1Decision is the deterministic result of Gate 1 filtering and extraction.
type Gate1Decision struct {
	Pass    bool
	Code    string
	Reason  string
	Context CandidateContext
}

// ProofCapture represents one HTTP probe exchange suitable for POE binding.
type ProofCapture struct {
	URL         string
	Method      string
	Status      int
	ContentType string
	ReqHead     string
	RespHead    string
	ReqBody     []byte
	RespBody    []byte
}

// Outcome is the unified result returned by builtin and YAML verifiers.
type Outcome struct {
	Matched         bool           `json:"matched"`
	VerifierKey     string         `json:"verifier_key"`
	Category        string         `json:"category"`
	GateStage       int            `json:"gate_stage"` // 1 or 2
	Verdict         Verdict        `json:"verdict"`
	Liveness        Liveness       `json:"liveness"`
	ValueTier       string         `json:"value_tier"` // P0 | P1 | P2 | P3
	Provider        string         `json:"provider,omitempty"`
	Summary         string         `json:"summary"`
	RequestSummary  string         `json:"request_summary,omitempty"`
	ResponseStatus  int            `json:"response_status,omitempty"`
	ResponseExcerpt string         `json:"response_excerpt,omitempty"`
	DurationMS      int64          `json:"duration_ms"`
	Metadata        map[string]any `json:"metadata,omitempty"`
	Proof           *ProofCapture  `json:"-"`
}

// HTTPClientProvider supplies an isolated, proxy-aware HTTP client for outbound probes.
type HTTPClientProvider func(timeoutMS int) (*http.Client, error)

// BuiltinMeta describes one Go-native builtin verifier.
type BuiltinMeta struct {
	Key         string `json:"key"`
	Name        string `json:"name"`
	Category    string `json:"category"`
	Description string `json:"description"`
	TimeoutMS   int    `json:"timeout_ms"`
}

func outcomeVerdict(liveness Liveness) Verdict {
	switch liveness {
	case LivenessLive, LivenessLimited:
		return VerdictConfirmed
	case LivenessRevoked, LivenessExhausted:
		return VerdictRejected
	case LivenessUnreachable:
		return VerdictError
	default:
		return VerdictInconclusive
	}
}
