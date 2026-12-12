package db

import (
	"database/sql"
	"encoding/json"
	"fmt"
	"net/url"
	"regexp"
	"slices"
	"sort"
	"strconv"
	"strings"
	"time"

	"github.com/telagod/safeguard/verifier"
)

// LootVerifierAgentKey identifies the editable LLM agent that verifies loot items
// for billing tier, actual concurrency, and reproducible requests.
const LootVerifierAgentKey = "loot_verifier"

// KeyVerificationRecord stores per-key verification annotations inside
// findings.intel_meta["key_verifications"][key_id] without requiring schema migrations.
type KeyVerificationRecord struct {
	KeyID             string `json:"key_id"`                       // secret_sha16 or "default"
	Provider          string `json:"provider,omitempty"`
	Category          string `json:"category,omitempty"`
	Liveness          string `json:"liveness,omitempty"`           // live | limited | exhausted | revoked | unreachable | unverified
	ValueTier         string `json:"value_tier,omitempty"`         // P0 | P1 | P2 | P3
	BillingTier       string `json:"billing_tier,omitempty"`       // e.g. "Pay-as-you-go Tier 2", "Credits $42.50"
	ActualConcurrency string `json:"actual_concurrency,omitempty"` // e.g. "5/5 OK · 260ms (RPM=500)"
	ActualRequest     string `json:"actual_request,omitempty"`     // e.g. "POST https://... -> HTTP 200"
	ActualResponse    string `json:"actual_response,omitempty"`    // concise response status/headers/excerpt
	VerifyCmd         string `json:"verify_cmd,omitempty"`
	ModelsSummary     string `json:"models_summary,omitempty"`
	VerifiedBy        string `json:"verified_by,omitempty"`        // agent | builtin
	ConversationID    int64  `json:"conversation_id,omitempty"`
	VerifiedAt        string `json:"verified_at,omitempty"`
}

// LootAgentQueueStatus reports live background progress of loot_verifier jobs.
type LootAgentQueueStatus struct {
	Running    int      `json:"running"`
	Queued     int      `json:"queued"`
	ActiveKeys []string `json:"active_keys,omitempty"`
}

type LootFunnelFilter struct {
	TaskID    int64
	FindingID int64
	Stage     string // usable | live | unverified | rejected | all
	Category  string
	Provider  string
	Query     string
}

type LootFunnelSummary struct {
	TotalFindings   int `json:"total_findings"`
	ExcludedNoise   int `json:"excluded_noise"`
	UniqueItems     int `json:"unique_items"`
	UsableTotal     int `json:"usable_total"`
	VerifiedLive    int `json:"verified_live"`
	VerifiedLimited int `json:"verified_limited"`
	Observed        int `json:"observed"`
	Unverified      int `json:"unverified"`
	RejectedDead    int `json:"rejected_dead"`
	WithPOE         int `json:"with_poe"`
}

type LootProviderBucket struct {
	Provider   string `json:"provider"`
	Total      int    `json:"total"`
	Usable     int    `json:"usable"`
	Live       int    `json:"live"`
	Limited    int    `json:"limited"`
	Observed   int    `json:"observed"`
	Unverified int    `json:"unverified"`
	Rejected   int    `json:"rejected"`
}

type LootCategoryBucket struct {
	Category   string               `json:"category"`
	Total      int                  `json:"total"`
	Usable     int                  `json:"usable"`
	Live       int                  `json:"live"`
	Limited    int                  `json:"limited"`
	Observed   int                  `json:"observed"`
	Unverified int                  `json:"unverified"`
	Rejected   int                  `json:"rejected"`
	Providers  []LootProviderBucket `json:"providers"`
}

type LootFunnelItem struct {
	DedupKey          string   `json:"dedup_key"`
	SecretSHA16       string   `json:"secret_sha16,omitempty"`
	Category          string   `json:"category"`
	Provider          string   `json:"provider"`
	VulnClass         string   `json:"vulnclass"`
	ValueTier         string   `json:"value_tier"`
	Liveness          string   `json:"liveness"`
	Stage             string   `json:"stage"`
	Metric            string   `json:"metric"`
	BillingTier       string   `json:"billing_tier,omitempty"`
	ActualConcurrency string   `json:"actual_concurrency,omitempty"`
	ActualRequest     string   `json:"actual_request,omitempty"`
	ActualResponse    string   `json:"actual_response,omitempty"`
	VerifiedBy        string   `json:"verified_by,omitempty"`
	AgentConvID       int64    `json:"agent_conv_id,omitempty"`
	Verifying         bool     `json:"verifying,omitempty"`
	Target            string   `json:"target"`
	SecretPlain       string   `json:"secret_plain,omitempty"`
	SecretMasked      string   `json:"secret_masked,omitempty"`
	SecretKind        string   `json:"secret_kind,omitempty"`
	VerifyCmd         string   `json:"verify_cmd,omitempty"`
	VerifierKey       string   `json:"verifier_key,omitempty"`
	POECount          int      `json:"poe_count"`
	FindingID         int64    `json:"finding_id"`
	FindingIDs        []int64  `json:"finding_ids"`
	TaskID            *int64   `json:"task_id,omitempty"`
	FindingName       string   `json:"finding_name"`
	UpdatedAt         string   `json:"updated_at"`
}

type LootFunnelResponse struct {
	Summary    LootFunnelSummary     `json:"summary"`
	Categories []LootCategoryBucket  `json:"categories"`
	Items      []LootFunnelItem      `json:"items"`
	TotalItems int                   `json:"total_items"`
	AgentQueue *LootAgentQueueStatus `json:"agent_queue,omitempty"`
}

var lootHostPortRe = regexp.MustCompile(`\b(?:[a-zA-Z0-9\-]+\.)+[a-zA-Z]{2,}(?::\d{2,5})?\b`)

// NormalizeLootProvider maps raw verifier providers, verifier keys, and secret kinds
// into canonical UI/funnel provider keys and optional top-level category overrides.
func NormalizeLootProvider(rawProvider, verifierKey, secretKind, hay string) (categoryOverride, provider string) {
	norm := strings.ToLower(strings.TrimSpace(rawProvider))
	if norm == "" {
		norm = strings.ToLower(strings.TrimSpace(verifierKey))
	}
	switch norm {
	case "aistudio":
		return FindingCatAILLMKeys, "aistudio"
	case "gemini", "gemini_key":
		if (strings.Contains(hay, "vertex") || strings.Contains(hay, "aiplatform")) && !strings.Contains(hay, "generativelanguage") {
			return FindingCatAILLMKeys, "vertex_ai"
		}
		return FindingCatAILLMKeys, "aistudio"
	case "vertex_ai", "vertex", "vertex_express":
		return FindingCatAILLMKeys, "vertex_ai"
	case "claude", "anthropic", "anthropic_key":
		return FindingCatAILLMKeys, "claude"
	case "openai", "openai_key":
		return FindingCatAILLMKeys, "openai"
	case "azure_openai", "azure_openai_key":
		return FindingCatAILLMKeys, "azure_openai"
	case "aws_bedrock", "bedrock":
		return FindingCatAILLMKeys, "aws_bedrock"
	case "openrouter", "openrouter_key":
		return FindingCatAILLMKeys, "openrouter"
	case "deepseek", "deepseek_key":
		return FindingCatAILLMKeys, "deepseek"
	case "groq", "groq_key":
		return FindingCatAILLMKeys, "groq"
	case "xai", "xai_key":
		return FindingCatAILLMKeys, "xai"
	case "huggingface", "huggingface_token":
		return FindingCatAILLMKeys, "huggingface"
	case "dashscope", "dashscope_key":
		return FindingCatAILLMKeys, "dashscope"
	case "aws_iam", "aws", "aws_sts_identity", "aws_aksk", "aws_access_key":
		if strings.Contains(hay, "bedrock") {
			return FindingCatAILLMKeys, "aws_bedrock"
		}
		return FindingCatCloudIAMVCS, "aws_iam"
	case "gcp_iam", "gcp", "gcp_service_account":
		if strings.Contains(hay, "vertex") || strings.Contains(hay, "aiplatform") {
			return FindingCatAILLMKeys, "vertex_ai"
		}
		return FindingCatCloudIAMVCS, "gcp_iam"
	case "google_oauth", "google_oauth_token":
		if strings.Contains(hay, "vertex") || strings.Contains(hay, "aiplatform") {
			return FindingCatAILLMKeys, "vertex_ai"
		}
		return FindingCatCloudIAMVCS, "google_oauth"
	case "github", "github_pat":
		return FindingCatCloudIAMVCS, "github"
	case "gitlab", "gitlab_pat":
		return FindingCatCloudIAMVCS, "gitlab"
	case "stripe", "stripe_key":
		return FindingCatCloudIAMVCS, "stripe"
	case "slack", "slack_token", "slack_token_liveness":
		return FindingCatCloudIAMVCS, "slack"
	case "litellm", "litellm_proxy":
		return FindingCatAILLMEndpoints, "litellm"
	case "ollama_vllm_unauth":
		if strings.Contains(hay, "vllm") {
			return FindingCatAILLMEndpoints, "vllm"
		}
		return FindingCatAILLMEndpoints, "ollama"
	case "redis", "redis_unauth":
		return FindingCatDataInfraUnauth, "redis"
	case "elasticsearch", "elasticsearch_unauth":
		return FindingCatDataInfraUnauth, "elasticsearch"
	case "k8s_kubelet_unauth", "docker_registry_unauth", "k8s_docker":
		return FindingCatDataInfraUnauth, "k8s_docker"
	case "prometheus_grafana_unauth", "grafana_prom":
		return FindingCatDataInfraUnauth, "grafana_prom"
	}

	// Fall back to secretKind if rawProvider/verifierKey didn't identify a vendor.
	if secretKind != "" && secretKind != norm {
		return NormalizeLootProvider(secretKind, "", "", hay)
	}
	return "", ""
}

// ClassifyLootProviderAndCategory resolves the two-level (category, provider) pair
// for a finding + optional verification run + optional extracted secret candidate.
func ClassifyLootProviderAndCategory(f *DBFinding, latestRun *VerificationRun, sec *verifier.SecretCandidate, target string) (string, string) {
	if f == nil {
		return FindingCatNetworkOther, VulnMisconfiguration
	}
	hay := strings.ToLower(strings.Join([]string{f.Name, f.VulnClass, f.Summary, target}, " "))

	baseCat := strings.TrimSpace(f.FindingCategory)
	if !ValidFindingCategory(baseCat) {
		baseCat = DeriveFindingCategory(f.VulnClass, f.Name, f.Summary)
	}

	// 1) In multi-secret findings, each extracted secret's own kind determines its vendor bucket
	// unless latestRun explicitly confirmed that exact secret (or SA JSON -> vertex_ai / AWS -> aws_bedrock).
	if sec != nil {
		if latestRun != nil && latestRun.Provider != "" {
			if (sec.SecretKind == "gcp_service_account" || sec.SecretKind == "google_oauth") && latestRun.Provider == "vertex_ai" {
				return FindingCatAILLMKeys, "vertex_ai"
			}
			if sec.SecretKind == "aws_access_key" && latestRun.Provider == "aws_bedrock" {
				return FindingCatAILLMKeys, "aws_bedrock"
			}
			verifiedSHA, _ := latestRun.Metadata["verified_secret_sha16"].(string)
			if verifiedSHA != "" && verifiedSHA == verifier.SecretSHA16(sec.Secret) {
				if c, p := NormalizeLootProvider(latestRun.Provider, latestRun.VerifierKey, sec.SecretKind, hay); p != "" {
					return c, p
				}
			}
		}
		if c, p := NormalizeLootProvider("", "", sec.SecretKind, hay); p != "" {
			return c, p
		}
	}

	// 2) Single-item or verified run classification.
	if latestRun != nil {
		if c, p := NormalizeLootProvider(latestRun.Provider, latestRun.VerifierKey, "", hay); p != "" {
			return c, p
		}
	}
	if f.VerifierKey != "" {
		if c, p := NormalizeLootProvider("", f.VerifierKey, "", hay); p != "" {
			return c, p
		}
	}

	// 3) Keyword inference based on finding text & base category.
	switch {
	case strings.Contains(hay, "firestore"):
		return FindingCatDataInfraUnauth, "firestore"
	case containsAnySub(hay, "vertex ai", "aiplatform", "vertex express"):
		if baseCat == FindingCatAILLMEndpoints || containsAnySub(hay, "proxy", "gateway", "cloud run", "endpoint") {
			return FindingCatAILLMEndpoints, "vertex_proxy"
		}
		return FindingCatAILLMKeys, "vertex_ai"
	case containsAnySub(hay, "aws bedrock", "bedrock"):
		return FindingCatAILLMKeys, "aws_bedrock"
	case containsAnySub(hay, "azure openai", "openai.azure.com", "cognitiveservices.azure.com"):
		return FindingCatAILLMKeys, "azure_openai"
	case containsAnySub(hay, "ai studio", "aistudio", "generativelanguage.googleapis.com", "gemini"):
		if !containsAnySub(hay, "proxy", "gateway", "endpoint") || baseCat == FindingCatAILLMKeys {
			return FindingCatAILLMKeys, "aistudio"
		}
	}

	switch baseCat {
	case FindingCatAILLMKeys:
		switch {
		case containsAnySub(hay, "anthropic", "claude"):
			return baseCat, "claude"
		case containsAnySub(hay, "openrouter"):
			return baseCat, "openrouter"
		case containsAnySub(hay, "openai"):
			return baseCat, "openai"
		case containsAnySub(hay, "deepseek"):
			return baseCat, "deepseek"
		case containsAnySub(hay, "groq"):
			return baseCat, "groq"
		case containsAnySub(hay, "xai", "grok"):
			return baseCat, "xai"
		case containsAnySub(hay, "huggingface", "hf_"):
			return baseCat, "huggingface"
		case containsAnySub(hay, "dashscope", "qwen", "bailian"):
			return baseCat, "dashscope"
		case containsAnySub(hay, "mistral"):
			return baseCat, "mistral"
		case containsAnySub(hay, "cohere"):
			return baseCat, "cohere"
		case containsAnySub(hay, "together"):
			return baseCat, "together"
		case containsAnySub(hay, "perplexity"):
			return baseCat, "perplexity"
		default:
			return baseCat, "other_llm"
		}
	case FindingCatAILLMEndpoints:
		switch {
		case containsAnySub(hay, "ollama", "11434"):
			return baseCat, "ollama"
		case containsAnySub(hay, "vllm"):
			return baseCat, "vllm"
		case containsAnySub(hay, "litellm"):
			return baseCat, "litellm"
		case containsAnySub(hay, "one-api", "one_api", "new-api"):
			return baseCat, "one_api"
		case containsAnySub(hay, "dify"):
			return baseCat, "dify"
		case containsAnySub(hay, "open-webui", "open_webui", "webui"):
			return baseCat, "open_webui"
		case containsAnySub(hay, "comfyui"):
			return baseCat, "comfyui"
		case containsAnySub(hay, "gradio"):
			return baseCat, "gradio"
		case containsAnySub(hay, "vertex"):
			return baseCat, "vertex_proxy"
		default:
			return baseCat, "ai_gateway"
		}
	case FindingCatCloudIAMVCS:
		switch {
		case containsAnySub(hay, "oauth", "authorized_user"):
			return baseCat, "google_oauth"
		case containsAnySub(hay, "gcp", "service_account", "google cloud"):
			return baseCat, "gcp_iam"
		case containsAnySub(hay, "aws", "iam", "sts", "s3://"):
			return baseCat, "aws_iam"
		case containsAnySub(hay, "azure"):
			return baseCat, "azure_cloud"
		case containsAnySub(hay, "github", "ghp_", "gho_"):
			return baseCat, "github"
		case containsAnySub(hay, "gitlab", "glpat-"):
			return baseCat, "gitlab"
		case containsAnySub(hay, "stripe"):
			return baseCat, "stripe"
		case containsAnySub(hay, "slack", "xoxb"):
			return baseCat, "slack"
		case containsAnySub(hay, "twilio"):
			return baseCat, "twilio"
		case containsAnySub(hay, "firebase"):
			return baseCat, "firebase"
		case containsAnySub(hay, "kubernetes", "k8s", "kubelet", "docker"):
			return baseCat, "k8s_docker"
		default:
			return baseCat, "cloud_other"
		}
	case FindingCatDataInfraUnauth:
		switch {
		case containsAnySub(hay, "redis", "6379"):
			return baseCat, "redis"
		case containsAnySub(hay, "elastic", "9200", "kibana"):
			return baseCat, "elasticsearch"
		case containsAnySub(hay, "mongo", "27017"):
			return baseCat, "mongodb"
		case containsAnySub(hay, "postgres", "5432"):
			return baseCat, "postgresql"
		case containsAnySub(hay, "mysql", "mariadb", "3306"):
			return baseCat, "mysql"
		case containsAnySub(hay, "minio", "s3", "oss"):
			return baseCat, "minio_s3"
		case containsAnySub(hay, "kubernetes", "k8s", "kubelet", "docker"):
			return baseCat, "k8s_docker"
		case containsAnySub(hay, "grafana", "prometheus"):
			return baseCat, "grafana_prom"
		default:
			return baseCat, "infra_other"
		}
	default:
		canon := DeriveCanonicalVulnClass(f.VulnClass, f.Name, f.Summary)
		if canon == "" {
			canon = VulnMisconfiguration
		}
		return baseCat, canon
	}
}

type trafficSummaryRow struct {
	Count  int
	URL    string
	Method string
}

func (d *DB) loadLootTrafficMap(taskID int64) map[int64]trafficSummaryRow {
	out := map[int64]trafficSummaryRow{}
	q := `
SELECT DISTINCT ON (b.finding_id)
    b.finding_id,
    COUNT(*) OVER (PARTITION BY b.finding_id) AS cnt,
    COALESCE(s.url, ''),
    COALESCE(s.method, 'GET')
FROM finding_traffic_bindings b
JOIN traffic_evidence_snapshots s ON s.id = b.snapshot_id
JOIN findings f ON f.id = b.finding_id`
	var args []any
	if taskID > 0 {
		q += ` WHERE f.task_id = $1`
		args = append(args, taskID)
	}
	q += ` ORDER BY b.finding_id, b.position ASC, b.id ASC`
	rows, err := d.Query(q, args...)
	if err != nil {
		return out
	}
	defer rows.Close()
	for rows.Next() {
		var fid int64
		var tr trafficSummaryRow
		if rows.Scan(&fid, &tr.Count, &tr.URL, &tr.Method) == nil && fid > 0 {
			out[fid] = tr
		}
	}
	return out
}

func (d *DB) loadLatestVerificationRunMap(taskID int64) map[int64]*VerificationRun {
	out := map[int64]*VerificationRun{}
	q := `
SELECT DISTINCT ON (vr.finding_id)
    vr.id, vr.finding_id, vr.task_id, vr.verifier_key, vr.gate_stage, vr.verdict, vr.liveness, vr.value_tier,
    vr.provider, vr.reason, vr.request_summary, vr.response_status, vr.response_excerpt,
    vr.evidence_snapshot_id, vr.duration_ms, vr.metadata, vr.created_at
FROM verification_runs vr
JOIN findings f ON f.id = vr.finding_id
WHERE vr.finding_id IS NOT NULL`
	var args []any
	if taskID > 0 {
		q += ` AND f.task_id = $1`
		args = append(args, taskID)
	}
	q += ` ORDER BY vr.finding_id, vr.id DESC`
	rows, err := d.Query(q, args...)
	if err != nil {
		return out
	}
	defer rows.Close()
	for rows.Next() {
		var r VerificationRun
		var rawMeta []byte
		if rows.Scan(
			&r.ID, &r.FindingID, &r.TaskID, &r.VerifierKey, &r.GateStage, &r.Verdict,
			&r.Liveness, &r.ValueTier, &r.Provider, &r.Reason, &r.RequestSummary,
			&r.ResponseStatus, &r.ResponseExcerpt, &r.EvidenceSnapshotID, &r.DurationMS,
			&rawMeta, &r.CreatedAt,
		) != nil || r.FindingID == nil {
			continue
		}
		if len(rawMeta) > 0 {
			_ = json.Unmarshal(rawMeta, &r.Metadata)
		}
		out[*r.FindingID] = &r
	}
	return out
}

func (d *DB) loadLootAssetURLMap(findings []*DBFinding) map[int64]string {
	idSet := map[int64]bool{}
	for _, f := range findings {
		if f == nil {
			continue
		}
		for _, aid := range f.AssetIDs {
			if aid > 0 {
				idSet[aid] = true
			}
		}
	}
	if len(idSet) == 0 {
		return nil
	}
	ids := make([]int64, 0, len(idSet))
	for aid := range idSet {
		ids = append(ids, aid)
	}
	assets, err := d.Assets().GetByIDs(ids)
	if err != nil {
		return nil
	}
	m := make(map[int64]string, len(assets))
	for _, a := range assets {
		if a == nil {
			continue
		}
		u := strings.TrimSpace(a.URL)
		if u == "" && strings.TrimSpace(a.Domain) != "" {
			if a.Port != nil && *a.Port == 443 {
				u = "https://" + strings.TrimSpace(a.Domain)
			} else if a.Port != nil && *a.Port > 0 && *a.Port != 80 {
				u = fmt.Sprintf("http://%s:%d", strings.TrimSpace(a.Domain), *a.Port)
			} else {
				u = "http://" + strings.TrimSpace(a.Domain)
			}
		} else if u == "" && strings.TrimSpace(a.IP) != "" {
			if a.Port != nil && *a.Port > 0 {
				u = fmt.Sprintf("http://%s:%d", strings.TrimSpace(a.IP), *a.Port)
			} else {
				u = strings.TrimSpace(a.IP)
			}
		}
		if u != "" {
			m[a.ID] = u
		}
	}
	return m
}

func resolveLootTarget(f *DBFinding, tr trafficSummaryRow, assetURLs map[int64]string, sec *verifier.SecretCandidate) string {
	if sec != nil && strings.TrimSpace(sec.BaseURL) != "" {
		return strings.TrimSpace(sec.BaseURL)
	}
	if strings.TrimSpace(tr.URL) != "" {
		return strings.TrimSpace(tr.URL)
	}
	for _, aid := range f.AssetIDs {
		if u := assetURLs[aid]; u != "" {
			return u
		}
	}
	if m := urlInTextRe.FindString(f.Evidence + " " + f.Summary); m != "" {
		return strings.TrimRight(m, ".,;\"'")
	}
	if m := lootHostPortRe.FindString(f.Name + " " + f.Summary); m != "" {
		return m
	}
	return ""
}

func buildConciseMetric(f *DBFinding, run *VerificationRun, poeCount int) string {
	if run != nil {
		if run.Metadata != nil {
			if q, ok := run.Metadata["quota_note"].(string); ok && strings.TrimSpace(q) != "" {
				return truncateStr(strings.TrimSpace(q), 68)
			}
			if mc, ok := run.Metadata["model_count"].(float64); ok && mc > 0 {
				return fmt.Sprintf("%d models", int(mc))
			}
			if bal, ok := run.Metadata["balance"].(string); ok && strings.TrimSpace(bal) != "" {
				return truncateStr(bal, 64)
			}
		}
		if strings.TrimSpace(run.Reason) != "" {
			return truncateStr(strings.TrimSpace(run.Reason), 68)
		}
		if run.ResponseStatus > 0 {
			return fmt.Sprintf("HTTP %d · %s", run.ResponseStatus, run.Liveness)
		}
	}
	if f != nil && f.IntelMeta != nil {
		if q, ok := f.IntelMeta["quota_note"].(string); ok && strings.TrimSpace(q) != "" {
			return truncateStr(q, 68)
		}
		if q, ok := f.IntelMeta["summary_1line"].(string); ok && strings.TrimSpace(q) != "" {
			return truncateStr(q, 68)
		}
	}
	if f != nil && strings.TrimSpace(f.VerificationNote) != "" && !strings.EqualFold(strings.TrimSpace(f.VerificationNote), "no proof traffic bound") {
		return truncateStr(f.VerificationNote, 68)
	}
	if poeCount > 0 {
		return fmt.Sprintf("POE ×%d", poeCount)
	}
	if f != nil && f.PoELevel > 0 {
		return fmt.Sprintf("PoE L%d", f.PoELevel)
	}
	if f != nil {
		return fmt.Sprintf("%s · %s", strings.ToUpper(strings.TrimSpace(f.Severity)), strings.TrimSpace(f.Status))
	}
	return ""
}

func buildDeterministicVerifyCmd(provider, secret, target string, tr trafficSummaryRow) string {
	sec := strings.TrimSpace(secret)
	if sec != "" && !strings.HasPrefix(sec, "{") {
		switch provider {
		case "aistudio":
			return fmt.Sprintf("curl -sS https://generativelanguage.googleapis.com/v1beta/models -H %q", "x-goog-api-key: "+sec)
		case "openai":
			return fmt.Sprintf("curl -sS https://api.openai.com/v1/models -H %q", "Authorization: Bearer "+sec)
		case "claude":
			return fmt.Sprintf("curl -sS https://api.anthropic.com/v1/models -H %q -H 'anthropic-version: 2023-06-01'", "x-api-key: "+sec)
		case "openrouter":
			return fmt.Sprintf("curl -sS https://openrouter.ai/api/v1/auth/key -H %q", "Authorization: Bearer "+sec)
		case "deepseek":
			return fmt.Sprintf("curl -sS https://api.deepseek.com/user/balance -H %q", "Authorization: Bearer "+sec)
		case "groq":
			return fmt.Sprintf("curl -sS https://api.groq.com/openai/v1/models -H %q", "Authorization: Bearer "+sec)
		case "xai":
			return fmt.Sprintf("curl -sS https://api.x.ai/v1/models -H %q", "Authorization: Bearer "+sec)
		case "huggingface":
			return fmt.Sprintf("curl -sS https://huggingface.co/api/whoami-v2 -H %q", "Authorization: Bearer "+sec)
		case "dashscope":
			return fmt.Sprintf("curl -sS https://dashscope.aliyuncs.com/compatible-mode/v1/models -H %q", "Authorization: Bearer "+sec)
		case "azure_openai":
			if strings.HasPrefix(target, "http") {
				return fmt.Sprintf("curl -sS %q -H %q", strings.TrimRight(target, "/")+"/openai/models?api-version=2024-10-21", "api-key: "+sec)
			}
		case "github":
			return fmt.Sprintf("curl -sS https://api.github.com/user -H %q", "Authorization: Bearer "+sec)
		case "gitlab":
			return fmt.Sprintf("curl -sS https://gitlab.com/api/v4/user -H %q", "PRIVATE-TOKEN: "+sec)
		case "stripe":
			return fmt.Sprintf("curl -sS https://api.stripe.com/v1/account -H %q", "Authorization: Bearer "+sec)
		case "slack":
			return fmt.Sprintf("curl -sS -X POST https://slack.com/api/auth.test -H %q", "Authorization: Bearer "+sec)
		}
	}
	if strings.TrimSpace(tr.URL) != "" {
		m := strings.ToUpper(strings.TrimSpace(tr.Method))
		if m == "" {
			m = "GET"
		}
		return fmt.Sprintf("curl -isk -X %s %q", m, tr.URL)
	}
	if strings.HasPrefix(target, "http://") || strings.HasPrefix(target, "https://") {
		return fmt.Sprintf("curl -isk %q", target)
	}
	return ""
}

func resolveLootLivenessAndTier(f *DBFinding, run *VerificationRun, unprobedSibling bool, poeCount int) (liveness, tier, verifierKey string) {
	tier = strings.ToUpper(strings.TrimSpace(f.ValueTier))
	if tier == "" {
		switch strings.ToLower(strings.TrimSpace(f.Severity)) {
		case "critical":
			tier = "P0"
		case "high":
			tier = "P1"
		case "medium":
			tier = "P2"
		default:
			tier = "P3"
		}
	}
	if unprobedSibling {
		return "unverified", tier, f.VerifierKey
	}
	if run != nil {
		verifierKey = run.VerifierKey
		if run.ValueTier != "" {
			tier = strings.ToUpper(strings.TrimSpace(run.ValueTier))
		}
		lv := strings.ToLower(strings.TrimSpace(run.Liveness))
		switch lv {
		case "live", "limited", "revoked", "exhausted", "unreachable":
			return lv, tier, verifierKey
		}
		switch strings.ToLower(strings.TrimSpace(run.Verdict)) {
		case "confirmed":
			return "live", tier, verifierKey
		case "rejected":
			return "revoked", tier, verifierKey
		}
	}

	st := strings.ToLower(strings.TrimSpace(f.Status))
	fv := strings.ToLower(strings.TrimSpace(f.FunnelVerdict))
	vs := strings.ToLower(strings.TrimSpace(f.VerificationStatus))
	if st == FindingFalsePositive || vs == "false_positive" || fv == "rejected" {
		return "revoked", "P3", f.VerifierKey
	}
	if fv == "confirmed" || vs == "verified" {
		return "live", tier, f.VerifierKey
	}
	if st == FindingConfirmed || f.PoELevel >= 3 || poeCount > 0 {
		return "observed", tier, f.VerifierKey
	}
	return "unverified", tier, f.VerifierKey
}

func lootStageForLiveness(lv string) string {
	switch lv {
	case "live", "limited", "observed":
		return "usable"
	case "revoked", "exhausted":
		return "rejected"
	default:
		return "unverified"
	}
}

func livenessRank(lv string) int {
	switch lv {
	case "live":
		return 6
	case "limited":
		return 5
	case "observed":
		return 4
	case "unverified":
		return 3
	case "unreachable":
		return 2
	case "exhausted":
		return 1
	case "revoked":
		return 0
	default:
		return 2
	}
}

func valueTierRank(tier string) int {
	switch strings.ToUpper(strings.TrimSpace(tier)) {
	case "P0":
		return 4
	case "P1":
		return 3
	case "P2":
		return 2
	default:
		return 1
	}
}

func normalizeDedupTarget(target string) string {
	u, err := url.Parse(strings.TrimSpace(target))
	if err == nil && u.Host != "" {
		return strings.ToLower(u.Scheme + "://" + u.Host + strings.TrimRight(u.Path, "/"))
	}
	return strings.ToLower(strings.TrimSpace(target))
}

// BuildLootFunnel aggregates findings, Stage-2 verification runs, traffic POE,
// and extracted secrets into a 2-level categorized (Category -> Vendor/Type) funnel view.
func (d *DB) BuildLootFunnel(filter LootFunnelFilter) (*LootFunnelResponse, error) {
	if cached, ok := d.getCachedLootFunnel(filter, time.Now()); ok {
		return cached, nil
	}
	q := `SELECT ` + findingSelectCols + ` FROM findings f LEFT JOIN tasks t ON f.task_id = t.id WHERE 1=1`
	var args []any
	if filter.TaskID > 0 {
		args = append(args, filter.TaskID)
		q += ` AND f.task_id = $` + strconv.Itoa(len(args))
	}
	q += ` ORDER BY f.id DESC LIMIT 2000`
	rows, err := d.Query(q, args...)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	findings, err := scanFindings(rows)
	if err != nil {
		return nil, err
	}

	runs := d.loadLatestVerificationRunMap(filter.TaskID)
	trafficMap := d.loadLootTrafficMap(filter.TaskID)
	assetURLs := d.loadLootAssetURLMap(findings)

	summary := LootFunnelSummary{TotalFindings: len(findings)}
	dedupMap := map[string]*LootFunnelItem{}
	var dedupOrder []string

	mergeItem := func(it LootFunnelItem) {
		ex, exists := dedupMap[it.DedupKey]
		if !exists {
			it.FindingIDs = []int64{it.FindingID}
			dedupMap[it.DedupKey] = &it
			dedupOrder = append(dedupOrder, it.DedupKey)
			return
		}
		foundID := false
		for _, id := range ex.FindingIDs {
			if id == it.FindingID {
				foundID = true
				break
			}
		}
		if !foundID {
			ex.FindingIDs = append(ex.FindingIDs, it.FindingID)
		}
		if it.POECount > ex.POECount {
			ex.POECount = it.POECount
		}
		if ex.Target == "" && it.Target != "" {
			ex.Target = it.Target
		}
		if ex.VerifyCmd == "" && it.VerifyCmd != "" {
			ex.VerifyCmd = it.VerifyCmd
		}
		if valueTierRank(it.ValueTier) > valueTierRank(ex.ValueTier) {
			ex.ValueTier = it.ValueTier
		}
		lrNew := livenessRank(it.Liveness)
		lrOld := livenessRank(ex.Liveness)
		takeNewer := lrNew > lrOld ||
			(lrNew == lrOld && it.VerifiedBy == "agent" && ex.VerifiedBy != "agent") ||
			(lrNew == lrOld && it.VerifiedBy == ex.VerifiedBy && it.FindingID > ex.FindingID)
		if takeNewer {
			if lrNew > lrOld || (it.VerifiedBy == "agent" && ex.VerifiedBy != "agent") {
				ex.Category = it.Category
				ex.Provider = it.Provider
				if it.VerifyCmd != "" {
					ex.VerifyCmd = it.VerifyCmd
				}
			}
			ex.Liveness = it.Liveness
			ex.Stage = it.Stage
			if it.Metric != "" {
				ex.Metric = it.Metric
			}
			if it.VerifierKey != "" {
				ex.VerifierKey = it.VerifierKey
			}
			if it.BillingTier != "" {
				ex.BillingTier = it.BillingTier
			}
			if it.ActualConcurrency != "" {
				ex.ActualConcurrency = it.ActualConcurrency
			}
			if it.ActualRequest != "" {
				ex.ActualRequest = it.ActualRequest
			}
			if it.ActualResponse != "" {
				ex.ActualResponse = it.ActualResponse
			}
			if it.VerifiedBy != "" {
				ex.VerifiedBy = it.VerifiedBy
			}
			if it.AgentConvID > 0 {
				ex.AgentConvID = it.AgentConvID
			}
			ex.FindingID = it.FindingID
			ex.FindingName = it.FindingName
			ex.UpdatedAt = it.UpdatedAt
		} else {
			if ex.Metric == "" && it.Metric != "" {
				ex.Metric = it.Metric
			}
			if ex.BillingTier == "" && it.BillingTier != "" {
				ex.BillingTier = it.BillingTier
			}
			if ex.ActualConcurrency == "" && it.ActualConcurrency != "" {
				ex.ActualConcurrency = it.ActualConcurrency
			}
			if ex.ActualRequest == "" && it.ActualRequest != "" {
				ex.ActualRequest = it.ActualRequest
			}
			if ex.ActualResponse == "" && it.ActualResponse != "" {
				ex.ActualResponse = it.ActualResponse
			}
			if ex.VerifiedBy == "" && it.VerifiedBy != "" {
				ex.VerifiedBy = it.VerifiedBy
			}
			if ex.AgentConvID == 0 && it.AgentConvID > 0 {
				ex.AgentConvID = it.AgentConvID
			}
		}
	}

	queryLower := strings.ToLower(strings.TrimSpace(filter.Query))

	for _, f := range findings {
		if f == nil {
			continue
		}
		st := strings.ToLower(strings.TrimSpace(f.Status))
		if st == FindingIgnored || st == FindingDuplicate || st == FindingFixed || IsNegativeConclusionFinding(f) {
			summary.ExcludedNoise++
			continue
		}

		tr := trafficMap[f.ID]
		poeCount := max(f.TrafficCount, tr.Count)
		run := runs[f.ID]
		rawText := strings.Join([]string{f.Name, f.VulnClass, f.Summary, f.Evidence}, "\n")
		secrets := verifier.ExtractAllSecrets(rawText)

		if len(secrets) > 0 {
			verifiedSHA := ""
			if run != nil && run.Metadata != nil {
				verifiedSHA, _ = run.Metadata["verified_secret_sha16"].(string)
			}
			limit := min(25, len(secrets))
			for idx, sec := range secrets[:limit] {
				secCopy := sec
				sha16 := verifier.SecretSHA16(secCopy.Secret)
				target := resolveLootTarget(f, tr, assetURLs, &secCopy)
				cat, prov := ClassifyLootProviderAndCategory(f, run, &secCopy, target)
				kv := lookupKeyVerification(f.IntelMeta, sha16)

				matchedRun := run != nil && (len(secrets) == 1 ||
					(verifiedSHA != "" && verifiedSHA == sha16) ||
					(verifiedSHA == "" && strings.EqualFold(run.Verdict, "rejected")) ||
					(verifiedSHA == "" && idx == 0))
				unprobedSibling := run != nil && len(secrets) > 1 && !matchedRun
				var runForItem *VerificationRun
				if matchedRun {
					runForItem = run
				}
				lv, tier, vkey := resolveLootLivenessAndTier(f, runForItem, unprobedSibling, poeCount)
				var metric string
				if unprobedSibling {
					metric = fmt.Sprintf("#%d · unprobed key", f.ID)
				} else {
					metric = buildConciseMetric(f, runForItem, poeCount)
				}
				vcmd := buildDeterministicVerifyCmd(prov, secCopy.Secret, target, tr)
				billingTier, actualReq, actualResp, verifiedBy := fallbackFieldsFromRun(runForItem)
				var agentConvID int64

				if kv != nil {
					cat, prov, lv, tier, billingTier, actualReq, actualResp, vcmd, metric, verifiedBy, agentConvID = applyKeyVerificationOverride(
						kv, cat, prov, lv, tier, billingTier, actualReq, actualResp, vcmd, metric,
					)
				}

				dedupKey := fmt.Sprintf("sec:%s", sha16)
				item := LootFunnelItem{
					DedupKey:          dedupKey,
					SecretSHA16:       sha16,
					Category:          cat,
					Provider:          prov,
					VulnClass:         DeriveCanonicalVulnClass(f.VulnClass, f.Name, f.Summary),
					ValueTier:         tier,
					Liveness:          lv,
					Stage:             lootStageForLiveness(lv),
					Metric:            metric,
					BillingTier:       billingTier,
					ActualConcurrency: valueOrEmpty(kv, func(r *KeyVerificationRecord) string { return r.ActualConcurrency }),
					ActualRequest:     actualReq,
					ActualResponse:    actualResp,
					VerifiedBy:        verifiedBy,
					AgentConvID:       agentConvID,
					Target:            target,
					SecretPlain:       secCopy.Secret,
					SecretMasked:      MaskSecretValue(secCopy.Secret),
					SecretKind:        secCopy.SecretKind,
					VerifyCmd:         vcmd,
					VerifierKey:       vkey,
					POECount:          poeCount,
					FindingID:         f.ID,
					TaskID:            f.TaskID,
					FindingName:       truncateStr(firstNonEmptyLootStr(f.Name, f.VulnClass), 80),
					UpdatedAt:         f.CreatedAt.UTC().Format("2006-01-02T15:04:05Z"),
				}
				mergeItem(item)
			}
			continue
		}

		target := resolveLootTarget(f, tr, assetURLs, nil)
		cat, prov := ClassifyLootProviderAndCategory(f, run, nil, target)
		lv, tier, vkey := resolveLootLivenessAndTier(f, run, false, poeCount)
		metric := buildConciseMetric(f, run, poeCount)
		vcmd := buildDeterministicVerifyCmd(prov, "", target, tr)
		canonVuln := DeriveCanonicalVulnClass(f.VulnClass, f.Name, f.Summary)
		dedupKey := fmt.Sprintf("surf:%s:%s:%s:%s", cat, prov, firstNonEmptyLootStr(normalizeDedupTarget(target), fmt.Sprintf("f%d", f.ID)), canonVuln)

		billingTier, actualReq, actualResp, verifiedBy := fallbackFieldsFromRun(run)
		var agentConvID int64
		kv := lookupKeyVerification(f.IntelMeta, "default")
		if kv == nil {
			kv = lookupKeyVerification(f.IntelMeta, dedupKey)
		}
		if kv != nil {
			cat, prov, lv, tier, billingTier, actualReq, actualResp, vcmd, metric, verifiedBy, agentConvID = applyKeyVerificationOverride(
				kv, cat, prov, lv, tier, billingTier, actualReq, actualResp, vcmd, metric,
			)
		}

		item := LootFunnelItem{
			DedupKey:          dedupKey,
			Category:          cat,
			Provider:          prov,
			VulnClass:         canonVuln,
			ValueTier:         tier,
			Liveness:          lv,
			Stage:             lootStageForLiveness(lv),
			Metric:            metric,
			BillingTier:       billingTier,
			ActualConcurrency: valueOrEmpty(kv, func(r *KeyVerificationRecord) string { return r.ActualConcurrency }),
			ActualRequest:     actualReq,
			ActualResponse:    actualResp,
			VerifiedBy:        verifiedBy,
			AgentConvID:       agentConvID,
			Target:            target,
			VerifyCmd:         vcmd,
			VerifierKey:       vkey,
			POECount:          poeCount,
			FindingID:         f.ID,
			TaskID:            f.TaskID,
			FindingName:       truncateStr(firstNonEmptyLootStr(f.Name, f.VulnClass), 80),
			UpdatedAt:         f.CreatedAt.UTC().Format("2006-01-02T15:04:05Z"),
		}
		mergeItem(item)
	}

	catMap := map[string]*LootCategoryBucket{}
	provMap := map[string]map[string]*LootProviderBucket{}

	var filtered []*LootFunnelItem
	for _, k := range dedupOrder {
		it := dedupMap[k]
		if filter.FindingID > 0 && it.FindingID != filter.FindingID && !slices.Contains(it.FindingIDs, filter.FindingID) {
			continue
		}
		sort.Slice(it.FindingIDs, func(i, j int) bool { return it.FindingIDs[i] > it.FindingIDs[j] })
		if queryLower != "" {
			qParts := []string{
				it.Category, it.Provider, it.VulnClass, it.Target, it.Metric,
				it.BillingTier, it.ActualConcurrency, it.ActualRequest,
				it.FindingName, it.SecretMasked, it.SecretSHA16, it.DedupKey,
				fmt.Sprintf("#%d", it.FindingID),
			}
			for _, fid := range it.FindingIDs {
				qParts = append(qParts, fmt.Sprintf("#%d", fid))
			}
			qHay := strings.ToLower(strings.Join(qParts, " "))
			if !strings.Contains(qHay, queryLower) {
				continue
			}
		}

		summary.UniqueItems++
		if it.POECount > 0 {
			summary.WithPOE++
		}
		switch it.Liveness {
		case "live":
			summary.VerifiedLive++
			summary.UsableTotal++
		case "limited":
			summary.VerifiedLimited++
			summary.UsableTotal++
		case "observed":
			summary.Observed++
			summary.UsableTotal++
		case "revoked", "exhausted":
			summary.RejectedDead++
		default:
			summary.Unverified++
		}

		cb := catMap[it.Category]
		if cb == nil {
			cb = &LootCategoryBucket{Category: it.Category}
			catMap[it.Category] = cb
			provMap[it.Category] = map[string]*LootProviderBucket{}
		}
		pb := provMap[it.Category][it.Provider]
		if pb == nil {
			pb = &LootProviderBucket{Provider: it.Provider}
			provMap[it.Category][it.Provider] = pb
		}
		cb.Total++
		pb.Total++
		switch it.Liveness {
		case "live":
			cb.Live++
			cb.Usable++
			pb.Live++
			pb.Usable++
		case "limited":
			cb.Limited++
			cb.Usable++
			pb.Limited++
			pb.Usable++
		case "observed":
			cb.Observed++
			cb.Usable++
			pb.Observed++
			pb.Usable++
		case "revoked", "exhausted":
			cb.Rejected++
			pb.Rejected++
		default:
			cb.Unverified++
			pb.Unverified++
		}

		if filter.Category != "" && filter.Category != "all" && it.Category != filter.Category {
			continue
		}
		if filter.Provider != "" && filter.Provider != "all" && it.Provider != filter.Provider {
			continue
		}
		stage := strings.ToLower(strings.TrimSpace(filter.Stage))
		switch stage {
		case "", "all":
		case "usable":
			if it.Stage != "usable" {
				continue
			}
		case "live":
			if it.Liveness != "live" && it.Liveness != "limited" {
				continue
			}
		case "unverified":
			if it.Stage != "unverified" {
				continue
			}
		case "rejected":
			if it.Stage != "rejected" {
				continue
			}
		}
		filtered = append(filtered, it)
	}

	var categories []LootCategoryBucket
	for _, catKey := range OrderedFindingCategories {
		cb := catMap[catKey]
		if cb == nil || cb.Total == 0 {
			continue
		}
		for _, pb := range provMap[catKey] {
			cb.Providers = append(cb.Providers, *pb)
		}
		sort.Slice(cb.Providers, func(i, j int) bool {
			ui := cb.Providers[i].Live*10 + cb.Providers[i].Limited*5 + cb.Providers[i].Observed
			uj := cb.Providers[j].Live*10 + cb.Providers[j].Limited*5 + cb.Providers[j].Observed
			if ui != uj {
				return ui > uj
			}
			if cb.Providers[i].Total != cb.Providers[j].Total {
				return cb.Providers[i].Total > cb.Providers[j].Total
			}
			return cb.Providers[i].Provider < cb.Providers[j].Provider
		})
		categories = append(categories, *cb)
	}

	sort.Slice(filtered, func(i, j int) bool {
		li := livenessRank(filtered[i].Liveness)
		lj := livenessRank(filtered[j].Liveness)
		if li != lj {
			return li > lj
		}
		ti := valueTierRank(filtered[i].ValueTier)
		tj := valueTierRank(filtered[j].ValueTier)
		if ti != tj {
			return ti > tj
		}
		return filtered[i].FindingID > filtered[j].FindingID
	})

	totalFiltered := len(filtered)
	if len(filtered) > 500 {
		filtered = filtered[:500]
	}
	items := make([]LootFunnelItem, len(filtered))
	for i, it := range filtered {
		items[i] = *it
	}

	resp := &LootFunnelResponse{
		Summary:    summary,
		Categories: categories,
		Items:      items,
		TotalItems: totalFiltered,
	}
	d.putCachedLootFunnel(filter, resp, time.Now())
	return cloneLootFunnelResponse(resp), nil
}

func firstNonEmptyLootStr(vals ...string) string {
	for _, v := range vals {
		if t := strings.TrimSpace(v); t != "" {
			return t
		}
	}
	return ""
}

func valueOrEmpty(kv *KeyVerificationRecord, fn func(*KeyVerificationRecord) string) string {
	if kv == nil {
		return ""
	}
	return strings.TrimSpace(fn(kv))
}

func normalizeAgentLiveness(raw string) string {
	switch strings.ToLower(strings.TrimSpace(raw)) {
	case "live", "verified_live":
		return "live"
	case "limited", "quota_limited":
		return "limited"
	case "observed", "observed_usable":
		return "observed"
	case "exhausted":
		return "exhausted"
	case "revoked":
		return "revoked"
	case "unreachable":
		return "unreachable"
	default:
		return "unverified"
	}
}

func verdictForLootLiveness(lv string) string {
	switch lv {
	case "live", "limited", "observed":
		return "confirmed"
	case "revoked", "exhausted":
		return "rejected"
	case "unreachable":
		return "error"
	default:
		return "inconclusive"
	}
}

func lookupKeyVerification(intelMeta map[string]any, keyID string) *KeyVerificationRecord {
	if len(intelMeta) == 0 || strings.TrimSpace(keyID) == "" {
		return nil
	}
	rawKVs, ok := intelMeta["key_verifications"]
	if !ok || rawKVs == nil {
		return nil
	}
	kvMap, ok := rawKVs.(map[string]any)
	if !ok {
		return nil
	}
	entry, ok := kvMap[keyID]
	if !ok || entry == nil {
		return nil
	}
	b, err := json.Marshal(entry)
	if err != nil {
		return nil
	}
	var rec KeyVerificationRecord
	if json.Unmarshal(b, &rec) != nil {
		return nil
	}
	return &rec
}

func fallbackFieldsFromRun(run *VerificationRun) (billingTier, actualReq, actualResp, verifiedBy string) {
	if run == nil {
		return "", "", "", ""
	}
	verifiedBy = "builtin"
	if vb, ok := run.Metadata["verified_by"].(string); ok && strings.TrimSpace(vb) != "" {
		verifiedBy = strings.TrimSpace(vb)
	}
	if bt, ok := run.Metadata["billing_tier"].(string); ok && strings.TrimSpace(bt) != "" {
		billingTier = strings.TrimSpace(bt)
	} else if q, ok := run.Metadata["quota_note"].(string); ok && strings.TrimSpace(q) != "" {
		billingTier = strings.TrimSpace(q)
	} else if bal, ok := run.Metadata["balance"].(string); ok && strings.TrimSpace(bal) != "" {
		billingTier = strings.TrimSpace(bal)
	} else if ft, ok := run.Metadata["free_tier"].(bool); ok && ft {
		billingTier = "Free tier"
	}
	if ar, ok := run.Metadata["actual_request"].(string); ok && strings.TrimSpace(ar) != "" {
		actualReq = strings.TrimSpace(ar)
	} else if strings.TrimSpace(run.RequestSummary) != "" {
		actualReq = strings.TrimSpace(run.RequestSummary)
		if run.ResponseStatus > 0 {
			actualReq += fmt.Sprintf(" -> HTTP %d", run.ResponseStatus)
		}
	}
	actualResp = strings.TrimSpace(run.ResponseExcerpt)
	return billingTier, actualReq, actualResp, verifiedBy
}

func applyKeyVerificationOverride(
	kv *KeyVerificationRecord,
	cat, prov, lv, tier, billingTier, actualReq, actualResp, vcmd, metric string,
) (outCat, outProv, outLv, outTier, outBilling, outReq, outResp, outCmd, outMetric, outVerifiedBy string, outConvID int64) {
	outCat, outProv, outLv, outTier = cat, prov, lv, tier
	outBilling, outReq, outResp, outCmd, outMetric = billingTier, actualReq, actualResp, vcmd, metric

	if strings.TrimSpace(kv.Provider) != "" {
		nc, np := NormalizeLootProvider(kv.Provider, "", "", strings.ToLower(kv.Provider+" "+kv.Category))
		if np != "" {
			outProv = np
			if nc != "" {
				outCat = nc
			}
		} else {
			outProv = strings.ToLower(strings.TrimSpace(kv.Provider))
		}
	}
	if ValidFindingCategory(kv.Category) {
		outCat = strings.ToLower(strings.TrimSpace(kv.Category))
	}
	if nl := strings.TrimSpace(kv.Liveness); nl != "" {
		outLv = normalizeAgentLiveness(nl)
	}
	if nt := strings.ToUpper(strings.TrimSpace(kv.ValueTier)); nt == "P0" || nt == "P1" || nt == "P2" || nt == "P3" {
		outTier = nt
	}
	if bt := strings.TrimSpace(kv.BillingTier); bt != "" {
		outBilling = bt
	}
	if ar := strings.TrimSpace(kv.ActualRequest); ar != "" {
		outReq = ar
	}
	if resp := strings.TrimSpace(kv.ActualResponse); resp != "" {
		outResp = resp
	}
	if cmd := strings.TrimSpace(kv.VerifyCmd); cmd != "" {
		outCmd = cmd
	}
	if ms := firstNonEmptyLootStr(kv.ModelsSummary, kv.BillingTier, kv.ActualConcurrency); ms != "" {
		outMetric = truncateStr(ms, 72)
	}
	outVerifiedBy = firstNonEmptyLootStr(kv.VerifiedBy, "agent")
	outConvID = kv.ConversationID
	return
}

var httpStatusCodeRe = regexp.MustCompile(`\bHTTP\s+(\d{3})\b`)

// RecordLootKeyVerification atomically persists per-key agent verification metadata
// (billing_tier, actual_concurrency, actual_request, actual_response, verify_cmd) into
// findings.intel_meta["key_verifications"][rec.KeyID], reconciles overall finding state
// across sibling keys, and records a matching audit row in verification_runs.
func (d *DB) RecordLootKeyVerification(findingID int64, rec KeyVerificationRecord) (*DBFinding, error) {
	if d == nil || d.DB == nil || findingID <= 0 {
		return nil, ErrFindingNotFound
	}
	tx, err := d.Begin()
	if err != nil {
		return nil, err
	}
	defer tx.Rollback()

	var (
		curMetaRaw, curCat, curVuln, curName, curSummary string
		curStatus, curVerStatus, curVerdict, curTier     string
		curVerifierKey                                   string
		taskID                                           sql.NullInt64
	)
	if err := tx.QueryRow(`
SELECT COALESCE(intel_meta,'{}'::jsonb)::text, COALESCE(finding_category,''),
       COALESCE(vulnclass,''), COALESCE(name,''), COALESCE(summary,''),
       COALESCE(status,'pending'), COALESCE(verification_status,'unverified'),
       COALESCE(funnel_verdict,'unverified'), COALESCE(value_tier,''),
       COALESCE(verifier_key,''), task_id
FROM findings WHERE id=$1 FOR UPDATE`, findingID).Scan(
		&curMetaRaw, &curCat, &curVuln, &curName, &curSummary,
		&curStatus, &curVerStatus, &curVerdict, &curTier, &curVerifierKey, &taskID,
	); err != nil {
		if err == sql.ErrNoRows {
			return nil, ErrFindingNotFound
		}
		return nil, err
	}

	rec.KeyID = firstNonEmptyLootStr(rec.KeyID, "default")
	rec.Liveness = normalizeAgentLiveness(rec.Liveness)
	rec.ValueTier = strings.ToUpper(strings.TrimSpace(rec.ValueTier))
	if rec.ValueTier != "P0" && rec.ValueTier != "P1" && rec.ValueTier != "P2" && rec.ValueTier != "P3" {
		switch rec.Liveness {
		case "live":
			rec.ValueTier = "P1"
		case "revoked", "exhausted":
			rec.ValueTier = "P3"
		default:
			rec.ValueTier = firstNonEmptyLootStr(curTier, "P2")
		}
	}
	if rec.Provider != "" {
		normCat, normProv := NormalizeLootProvider(rec.Provider, "", "", strings.ToLower(rec.Provider+" "+rec.Category+" "+curName))
		if normProv != "" {
			rec.Provider = normProv
			if rec.Category == "" && normCat != "" {
				rec.Category = normCat
			}
		} else {
			rec.Provider = strings.ToLower(strings.TrimSpace(rec.Provider))
		}
	}
	if !ValidFindingCategory(rec.Category) {
		rec.Category = firstNonEmptyLootStr(curCat, DeriveFindingCategory(curVuln, curName, curSummary))
	}
	rec.BillingTier = truncateStr(strings.TrimSpace(rec.BillingTier), 140)
	rec.ActualConcurrency = truncateStr(strings.TrimSpace(rec.ActualConcurrency), 140)
	rec.ActualRequest = truncateStr(strings.TrimSpace(rec.ActualRequest), 240)
	rec.ActualResponse = truncateStr(strings.TrimSpace(rec.ActualResponse), 320)
	rec.VerifyCmd = strings.TrimSpace(rec.VerifyCmd)
	rec.ModelsSummary = truncateStr(strings.TrimSpace(rec.ModelsSummary), 140)
	rec.VerifiedBy = firstNonEmptyLootStr(rec.VerifiedBy, "agent")
	rec.VerifiedAt = time.Now().UTC().Format(time.RFC3339)

	meta := map[string]any{}
	if curMetaRaw != "" {
		_ = json.Unmarshal([]byte(curMetaRaw), &meta)
	}
	kvMap, _ := meta["key_verifications"].(map[string]any)
	if kvMap == nil {
		kvMap = map[string]any{}
	}
	recJSON, _ := json.Marshal(rec)
	var recMap map[string]any
	_ = json.Unmarshal(recJSON, &recMap)
	kvMap[rec.KeyID] = recMap
	meta["key_verifications"] = kvMap

	// Recompute finding-level state across all per-key verifications before writing
	// finding-level summary fields so a dead sibling key never overwrites a live key
	// on the same finding.
	bestRank := -1
	bestTierRank := -1
	best := rec
	anyUsable := false
	allRejected := len(kvMap) > 0
	for _, rawEntry := range kvMap {
		eb, merr := json.Marshal(rawEntry)
		if merr != nil {
			continue
		}
		var itemRec KeyVerificationRecord
		if json.Unmarshal(eb, &itemRec) != nil {
			continue
		}
		itemLv := normalizeAgentLiveness(itemRec.Liveness)
		st := lootStageForLiveness(itemLv)
		if st == "usable" {
			anyUsable = true
		}
		if st != "rejected" {
			allRejected = false
		}
		lr := livenessRank(itemLv)
		tr := valueTierRank(itemRec.ValueTier)
		if lr > bestRank || (lr == bestRank && tr > bestTierRank) {
			bestRank = lr
			bestTierRank = tr
			best = itemRec
		}
	}

	if best.BillingTier != "" {
		meta["billing_tier"] = best.BillingTier
	}
	if best.ActualConcurrency != "" {
		meta["actual_concurrency"] = best.ActualConcurrency
	}
	if best.ActualRequest != "" {
		meta["actual_request"] = best.ActualRequest
	}
	if best.VerifyCmd != "" {
		meta["verify_cmd"] = best.VerifyCmd
	}
	meta["updated_at"] = rec.VerifiedAt
	metaBytes, _ := json.Marshal(meta)

	nextCat := curCat
	if ValidFindingCategory(best.Category) && anyUsable {
		nextCat = best.Category
	}
	nextTier := curTier
	if best.ValueTier != "" {
		nextTier = best.ValueTier
	}
	nextVerifier := curVerifierKey
	if bp := firstNonEmptyLootStr(best.Provider, rec.Provider); bp != "" {
		nextVerifier = "agent:" + bp
	}

	nextFunnelVerdict := curVerdict
	nextFunnelStage := 2
	nextVerStatus := curVerStatus
	nextStatus := curStatus
	if anyUsable {
		nextFunnelVerdict = "confirmed"
		nextFunnelStage = 3
		nextVerStatus = "verified"
		if strings.EqualFold(curStatus, FindingPending) || strings.EqualFold(curStatus, FindingFalsePositive) {
			nextStatus = FindingConfirmed
		}
	} else if allRejected {
		nextFunnelVerdict = "rejected"
		nextFunnelStage = -1
		if strings.EqualFold(curVerStatus, "unverified") {
			nextVerStatus = "false_positive"
		}
		if strings.EqualFold(curStatus, FindingPending) {
			nextStatus = FindingFalsePositive
		}
	} else {
		nextFunnelVerdict = verdictForLootLiveness(best.Liveness)
	}

	if _, err := tx.Exec(`
UPDATE findings SET
    intel_meta = $2,
    finding_category = $3,
    funnel_stage = $4,
    funnel_verdict = $5,
    funnel_reason = $6,
    verifier_key = $7,
    value_tier = CASE WHEN $8 <> '' THEN $8 ELSE value_tier END,
    verification_status = $9,
    status = $10,
    verified_at = now()
WHERE id = $1`,
		findingID, string(metaBytes), nextCat, nextFunnelStage, nextFunnelVerdict,
		firstNonEmptyLootStr(best.ModelsSummary, best.BillingTier, best.ActualRequest),
		nextVerifier, nextTier, nextVerStatus, nextStatus,
	); err != nil {
		return nil, err
	}

	var tidPtr *int64
	if taskID.Valid && taskID.Int64 > 0 {
		v := taskID.Int64
		tidPtr = &v
	}
	respStatus := 0
	if m := httpStatusCodeRe.FindStringSubmatch(rec.ActualRequest + " " + rec.ActualResponse); len(m) == 2 {
		respStatus, _ = strconv.Atoi(m[1])
	}
	runMeta, _ := json.Marshal(map[string]any{
		"billing_tier":          rec.BillingTier,
		"actual_concurrency":    rec.ActualConcurrency,
		"actual_request":        rec.ActualRequest,
		"models_summary":        rec.ModelsSummary,
		"verified_by":           rec.VerifiedBy,
		"verified_secret_sha16": rec.KeyID,
		"conversation_id":       rec.ConversationID,
	})
	reasonSummary := firstNonEmptyLootStr(
		strings.Trim(strings.Join([]string{rec.BillingTier, rec.ActualConcurrency, rec.ModelsSummary}, " · "), " ·"),
		rec.ActualRequest,
		"agent verified",
	)
	if _, err := tx.Exec(`
INSERT INTO verification_runs(
    finding_id, task_id, verifier_key, gate_stage, verdict, liveness, value_tier,
    provider, reason, request_summary, response_status, response_excerpt,
    duration_ms, metadata
) VALUES ($1,$2,$3,2,$4,$5,$6,$7,$8,$9,$10,$11,0,$12::jsonb)`,
		findingID, tidPtr, "agent:"+firstNonEmptyLootStr(rec.Provider, "loot"),
		verdictForLootLiveness(rec.Liveness), rec.Liveness, rec.ValueTier,
		rec.Provider, truncateStr(reasonSummary, 220), rec.ActualRequest,
		respStatus, rec.ActualResponse, string(runMeta),
	); err != nil {
		return nil, err
	}

	if err := tx.Commit(); err != nil {
		return nil, err
	}
	d.InvalidateLootFunnelCache()
	return d.GetFinding(findingID)
}
