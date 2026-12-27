package db

import (
	"database/sql"
	"fmt"
	"regexp"
	"strings"
)

// 8 Built-in Finding Categories (top-level loot & vulnerability buckets).
const (
	FindingCatAILLMKeys         = "ai_llm_keys"
	FindingCatAILLMEndpoints    = "ai_llm_endpoints"
	FindingCatCloudIAMVCS       = "cloud_iam_vcs"
	FindingCatAuthRCETakeover   = "auth_rce_takeover"
	FindingCatDataInfraUnauth   = "data_infra_unauth"
	FindingCatWebAPIVulns       = "web_api_vulns"
	FindingCatSecretsConfigLeak = "secrets_config_leak"
	FindingCatNetworkOther      = "network_other"
)

// OrderedFindingCategories is the authoritative order of the 8 built-in finding categories.
var OrderedFindingCategories = []string{
	FindingCatAILLMKeys,
	FindingCatAILLMEndpoints,
	FindingCatCloudIAMVCS,
	FindingCatAuthRCETakeover,
	FindingCatDataInfraUnauth,
	FindingCatWebAPIVulns,
	FindingCatSecretsConfigLeak,
	FindingCatNetworkOther,
}

var findingCategorySet = func() map[string]bool {
	m := make(map[string]bool, len(OrderedFindingCategories))
	for _, c := range OrderedFindingCategories {
		m[c] = true
	}
	return m
}()

// ValidFindingCategory reports whether c is one of the 8 built-in finding categories.
func ValidFindingCategory(c string) bool {
	return findingCategorySet[strings.TrimSpace(strings.ToLower(c))]
}

// 23 Canonical Vulnerability Classes + route_discovery for coverage ledger.
const (
	VulnAIKeyLeak          = "ai_key_leak"
	VulnAIEndpointExposure = "ai_endpoint_exposure"
	VulnCloudIAMLeak       = "cloud_iam_leak"
	VulnCredentialExposure = "credential_exposure"
	VulnSecretsConfigLeak  = "secrets_config_leak"
	VulnUnauthAccess       = "unauth_access"
	VulnAuthBypass         = "auth_bypass"
	VulnBrokenAccessCtrl   = "broken_access_control"
	VulnIDOR               = "idor"
	VulnRCE                = "rce"
	VulnSQLi               = "sqli"
	VulnSSRF               = "ssrf"
	VulnXSS                = "xss"
	VulnCSRF               = "csrf"
	VulnCORS               = "cors"
	VulnPathTraversal      = "path_traversal"
	VulnFileUpload         = "file_upload"
	VulnXXE                = "xxe"
	VulnOpenRedirect       = "open_redirect"
	VulnStorageMisconfig   = "storage_misconfig"
	VulnInfoDisclosure     = "info_disclosure"
	VulnRateLimitDoS       = "rate_limit_dos"
	VulnMisconfiguration   = "misconfiguration"

	RiskAreaRouteDiscovery = "route_discovery"
)

// OrderedCanonicalVulnClasses defines the 23 standard weakness keys.
var OrderedCanonicalVulnClasses = []string{
	VulnAIKeyLeak,
	VulnAIEndpointExposure,
	VulnCloudIAMLeak,
	VulnCredentialExposure,
	VulnSecretsConfigLeak,
	VulnUnauthAccess,
	VulnAuthBypass,
	VulnBrokenAccessCtrl,
	VulnIDOR,
	VulnRCE,
	VulnSQLi,
	VulnSSRF,
	VulnXSS,
	VulnCSRF,
	VulnCORS,
	VulnPathTraversal,
	VulnFileUpload,
	VulnXXE,
	VulnOpenRedirect,
	VulnStorageMisconfig,
	VulnInfoDisclosure,
	VulnRateLimitDoS,
	VulnMisconfiguration,
}

// OrderedCanonicalRiskAreas defines the 24 allowed risk_area values for record_coverage.
var OrderedCanonicalRiskAreas = append(append([]string(nil), OrderedCanonicalVulnClasses...), RiskAreaRouteDiscovery)

var canonicalVulnClassSet = func() map[string]bool {
	m := make(map[string]bool, len(OrderedCanonicalVulnClasses))
	for _, v := range OrderedCanonicalVulnClasses {
		m[v] = true
	}
	return m
}()

var canonicalRiskAreaSet = func() map[string]bool {
	m := make(map[string]bool, len(OrderedCanonicalRiskAreas))
	for _, v := range OrderedCanonicalRiskAreas {
		m[v] = true
	}
	return m
}()

// ValidCanonicalVulnClass reports whether v is one of the 23 canonical weakness keys.
func ValidCanonicalVulnClass(v string) bool {
	return canonicalVulnClassSet[strings.TrimSpace(strings.ToLower(v))]
}

// ValidCanonicalRiskArea reports whether v is one of the 24 canonical risk areas.
func ValidCanonicalRiskArea(v string) bool {
	return canonicalRiskAreaSet[strings.TrimSpace(strings.ToLower(v))]
}

// 5 Security Domains for skill & verifier routing.
const (
	DomainAILLM     = "ai-llm"
	DomainCloudIAM  = "cloud-iam"
	DomainWebAPI    = "web-api"
	DomainDataInfra = "data-infra"
	DomainNetIoT    = "net-iot"
)

// Engagement modes for tasks.engagement_mode.
const (
	ModeHunt   = "hunt"
	ModeDeepen = "deepen"
	ModeAudit  = "audit"
)

// NormalizeEngagementMode normalizes mode strings, defaulting empty/unknown to hunt.
func NormalizeEngagementMode(mode string) string {
	switch strings.TrimSpace(strings.ToLower(mode)) {
	case ModeDeepen:
		return ModeDeepen
	case ModeAudit:
		return ModeAudit
	case ModeHunt, "":
		return ModeHunt
	default:
		return ModeHunt
	}
}

// ValidEngagementMode reports whether mode is an explicit valid engagement mode.
func ValidEngagementMode(mode string) bool {
	switch strings.TrimSpace(strings.ToLower(mode)) {
	case ModeHunt, ModeDeepen, ModeAudit:
		return true
	default:
		return false
	}
}

// BuiltinTaskCategoryPresets are the 6 built-in task category labels.
var BuiltinTaskCategoryPresets = []string{
	"AI / LLM 凭据与推理面狩猎",
	"云凭据 / 代码供应链泄密",
	"高危越权 / RCE 突破",
	"单漏洞专项纵深利用",
	"外部攻击面全量巡检",
	"数据库与基建未授权暴露",
}

var exactVulnAliases = map[string]string{
	"ai_key_leak":            VulnAIKeyLeak,
	"ai-key-leak":            VulnAIKeyLeak,
	"api_key_leak":           VulnAIKeyLeak,
	"api-key-leak":           VulnAIKeyLeak,
	"llm_key_leak":           VulnAIKeyLeak,
	"ai_endpoint_exposure":   VulnAIEndpointExposure,
	"ai-endpoint-exposure":   VulnAIEndpointExposure,
	"llm_endpoint_exposure":  VulnAIEndpointExposure,
	"cloud_iam_leak":         VulnCloudIAMLeak,
	"cloud-iam-leak":         VulnCloudIAMLeak,
	"credential_exposure":    VulnCredentialExposure,
	"credential-exposure":    VulnCredentialExposure,
	"credential_leak":        VulnCredentialExposure,
	"credential-leak":        VulnCredentialExposure,
	"hardcoded_credentials":  VulnCredentialExposure,
	"default_credentials":    VulnCredentialExposure,
	"secrets_config_leak":    VulnSecretsConfigLeak,
	"secrets-config-leak":    VulnSecretsConfigLeak,
	"secret_leak":            VulnSecretsConfigLeak,
	"config_leak":            VulnSecretsConfigLeak,
	"unauth_access":          VulnUnauthAccess,
	"unauth-access":          VulnUnauthAccess,
	"unauthenticated_access": VulnUnauthAccess,
	"auth_bypass":            VulnAuthBypass,
	"auth-bypass":            VulnAuthBypass,
	"authbypass":             VulnAuthBypass,
	"authz":                  VulnBrokenAccessCtrl,
	"broken_access_control":  VulnBrokenAccessCtrl,
	"broken-access-control":  VulnBrokenAccessCtrl,
	"privilege_escalation":   VulnBrokenAccessCtrl,
	"idor":                   VulnIDOR,
	"rce":                    VulnRCE,
	"remote_code_execution":  VulnRCE,
	"command_injection":      VulnRCE,
	"sqli":                   VulnSQLi,
	"sql_injection":          VulnSQLi,
	"sql injection":          VulnSQLi,
	"ssrf":                   VulnSSRF,
	"xss":                    VulnXSS,
	"reflected_xss":          VulnXSS,
	"stored_xss":             VulnXSS,
	"dom_xss":                VulnXSS,
	"csrf":                   VulnCSRF,
	"cors":                   VulnCORS,
	"path_traversal":         VulnPathTraversal,
	"lfi":                    VulnPathTraversal,
	"directory_traversal":    VulnPathTraversal,
	"file_upload":            VulnFileUpload,
	"xxe":                    VulnXXE,
	"open_redirect":          VulnOpenRedirect,
	"storage_misconfig":      VulnStorageMisconfig,
	"info_disclosure":        VulnInfoDisclosure,
	"information_disclosure": VulnInfoDisclosure,
	"exposure":               VulnInfoDisclosure,
	"rate_limit_dos":         VulnRateLimitDoS,
	"rate_limit":             VulnRateLimitDoS,
	"dos":                    VulnRateLimitDoS,
	"misconfiguration":       VulnMisconfiguration,
	"misconfig":              VulnMisconfiguration,
	"cwe-287":                VulnAuthBypass,
	"cwe-200":                VulnInfoDisclosure,
	"cwe-89":                 VulnSQLi,
	"cwe-79":                 VulnXSS,
	"cwe-918":                VulnSSRF,
	"cwe-639":                VulnIDOR,
	"cwe-22":                 VulnPathTraversal,
	"cwe-78":                 VulnRCE,
	"cwe-798":                VulnCredentialExposure,
}

var routeDiscoveryAliases = map[string]bool{
	"route_discovery":      true,
	"api_routes":           true,
	"routes":               true,
	"endpoints":            true,
	"surface_discovery":    true,
	"route_enumeration":    true,
	"endpoint_enumeration": true,
	"route-discovery":      true,
}

var garbageTaxonomyExact = map[string]bool{
	"process":             true,
	"wrapup":              true,
	"wrap_up":             true,
	"wrap-up":             true,
	"budget":              true,
	"handoff":             true,
	"tooling":             true,
	"tooling/environment": true,
	"environment":         true,
	"coverage-verdict":    true,
	"coverage_verdict":    true,
	"negative_result":     true,
	"negative-result":     true,
	"no_issue_found":      true,
	"checkpoint":          true,
	"planning":            true,
	"status":              true,
	"summary":             true,
	"note":                true,
	"observation":         true,
	"meta":                true,
}

var garbageTaxonomySubstrings = []string{
	"negative result",
	"surface proven clean",
	"tooling/environment",
	"environment observation",
	"no vulnerability found",
	"no issue found",
	"fact-only verdict",
	"sweep checkpoint",
	"coverage-verdict",
}

// IsGarbageTaxonomyToken reports whether raw is a process/meta/negative-result label
// that must never be stored as a finding vulnclass or coverage risk_area.
func IsGarbageTaxonomyToken(raw string) bool {
	norm := strings.ToLower(strings.TrimSpace(raw))
	if norm == "" {
		return false
	}
	if garbageTaxonomyExact[norm] {
		return true
	}
	for _, sub := range garbageTaxonomySubstrings {
		if strings.Contains(norm, sub) {
			return true
		}
	}
	return false
}

// CanonicalVulnClassOrLower maps aliases to canonical keys when matched,
// or returns trimmed lowercase text (used for goal <-> coverage ledger matching).
func CanonicalVulnClassOrLower(raw string) string {
	norm := strings.ToLower(strings.TrimSpace(raw))
	if norm == "" {
		return ""
	}
	if c, ok := exactVulnAliases[norm]; ok {
		return c
	}
	if routeDiscoveryAliases[norm] {
		return RiskAreaRouteDiscovery
	}
	cleaned := strings.NewReplacer("-", "_", " ", "_").Replace(norm)
	if c, ok := exactVulnAliases[cleaned]; ok {
		return c
	}
	if canonicalVulnClassSet[cleaned] {
		return cleaned
	}
	return norm
}

func inferCanonicalVulnFromText(hay string) string {
	h := strings.ToLower(hay)
	switch {
	case containsAnySub(h, "aizasy", "aiza", "sk-proj-", "sk-ant-", "sk-or-", "aq.", "vertex", "aiplatform", "aistudio", "ai studio", "bedrock", "absk", "bedrock-api-key", "gemini api", "openai api", "anthropic", "deepseek", "llm key", "ai key", "api_key_leak", "api-key-leak", "ai_key_leak", "openrouter", "groq", "mistral", "huggingface token", "hf_", "perplexity", "fireworks", "cerebras", "deepinfra", "sambanova", "nvidia nim"):
		return VulnAIKeyLeak
	case containsAnySub(h, "ollama", "vllm", "litellm", "open-webui", "one-api", "new-api", "dify", "fastgpt", "chat/completions", "11434", "ai_endpoint"):
		return VulnAIEndpointExposure
	case containsAnySub(h, "akia", "asia", "abia", "acca", "aws_secret", "service_account", "private_key_id", "gcp", "azure", "aliyun", "alibaba cloud", "digitalocean", "cloudflare", "tencent cloud", "iam", "ghp_", "gho_", "github_pat_", "glpat-", "glrt-", "gldt-", "webhook", "slack token", "xoxb", "cloud_iam", "ltai", "dop_v1_", "ya29", "google oauth"):
		return VulnCloudIAMLeak
	case containsAnySub(h, ".git/", "/.env", "js secret", "webpack", "sourcemap", ".npmrc", ".docker/config", "id_rsa", "private key", "config leak", "secrets_config"):
		return VulnSecretsConfigLeak
	case containsAnySub(h, "redis", "mongodb", "elasticsearch", "memcached", "postgres", "mysql", "minio", "etcd", "clickhouse", "rabbitmq", "kafka", "unauthenticated", "unauth"):
		return VulnUnauthAccess
	case containsAnySub(h, "rce", "remote code execution", "command injection", "deserialization", "eval(", "os.system"):
		return VulnRCE
	case containsAnySub(h, "sql injection", "sqli", "union select", "sql syntax"):
		return VulnSQLi
	case containsAnySub(h, "auth bypass", "authbypass", "authentication bypass", "weak jwt", "jwt none", "cwe-287"):
		return VulnAuthBypass
	case containsAnySub(h, "broken access", "privilege escalation", "admin takeover", "authorization bypass", "authz"):
		return VulnBrokenAccessCtrl
	case containsAnySub(h, "idor", "insecure direct object"):
		return VulnIDOR
	case containsAnySub(h, "ssrf", "server-side request forgery", "169.254.169.254"):
		return VulnSSRF
	case containsAnySub(h, "xss", "cross-site scripting"):
		return VulnXSS
	case containsAnySub(h, "csrf", "cross-site request forgery"):
		return VulnCSRF
	case containsAnySub(h, "cors", "access-control-allow-origin"):
		return VulnCORS
	case containsAnySub(h, "path traversal", "directory traversal", "lfi", "../"):
		return VulnPathTraversal
	case containsAnySub(h, "file upload", "arbitrary upload"):
		return VulnFileUpload
	case containsAnySub(h, "xxe", "xml external entity"):
		return VulnXXE
	case containsAnySub(h, "open redirect", "arbitrary redirect"):
		return VulnOpenRedirect
	case containsAnySub(h, "s3", "oss bucket", "storage_misconfig", "public bucket", "blob storage"):
		return VulnStorageMisconfig
	case containsAnySub(h, "rate limit", "rate_limit", "brute force", "denial of service"):
		return VulnRateLimitDoS
	case containsAnySub(h, "credential", "password", "hardcoded", "default_cred", "api_key", "bearer "):
		return VulnCredentialExposure
	case containsAnySub(h, "info disclosure", "information disclosure", "verbose error", "stack trace", "swagger", "actuator", "cwe-200"):
		return VulnInfoDisclosure
	default:
		return ""
	}
}

var (
	concreteAIKeyEvidenceRe    = regexp.MustCompile(`(?i)(sk-[a-z0-9_-]{12,}|sk-or-v1-[a-z0-9]{12,}|aiza[a-z0-9_-]{12,}|aq\.[a-z0-9_-]{12,}|gsk_[a-z0-9]{12,}|hf_[a-z0-9]{12,}|api_org_[a-z0-9]{12,}|xai-[a-z0-9_-]{12,}|pplx-[a-z0-9]{12,}|csk[-_][a-z0-9_-]{12,}|nvapi-[a-z0-9_-]{12,}|r8_[a-z0-9]{12,}|tvly-[a-z0-9_-]{12,}|pcsk_[a-z0-9_-]{12,}|bce-v3/altak-[a-z0-9/_-]{12,}|absk[a-z0-9+/]{16,}|bedrock-api-key-[a-z0-9+/=]{16,}|ya29\.[a-z0-9._-]{16,})`)
	concreteCloudKeyEvidenceRe = regexp.MustCompile(`(?i)(akia[0-9a-z]{12,}|asia[0-9a-z]{12,}|abia[0-9a-z]{12,}|acca[0-9a-z]{12,}|ghp_[a-z0-9]{12,}|github_pat_[a-z0-9_]{12,}|gho_[a-z0-9]{12,}|glpat-[a-z0-9_-]{12,}|glrt-[a-z0-9_-]{12,}|gldt-[a-z0-9_-]{12,}|xox[baprs]-[a-z0-9-]{12,}|xapp-[a-z0-9-]{12,}|sk_live_[a-z0-9]{12,}|rk_live_[a-z0-9]{12,}|sk_prod_[a-z0-9]{12,}|rk_prod_[a-z0-9]{12,}|ltai[0-9a-z]{12,}|dop_v1_[a-f0-9]{12,}|doo_v1_[a-f0-9]{12,}|dor_v1_[a-f0-9]{12,}|sg\.[a-z0-9_.-]{20,}|sntryu_[a-z0-9]{12,}|sntrys_[a-z0-9+/=_-]{20,}|npm_[a-z0-9]{20,}|pypi-ageichlwas5vcmc|glsa_[a-z0-9]{20,}|(?:cloudflare|cf)_api_(?:token|key)|digitalocean_(?:access_)?token|alibaba_cloud_access_key|aliyun_access_key|dd_api_key|twilio_(?:api_key|auth_token))`)
	negatedAIKeyEvidenceRe     = regexp.MustCompile(`(?i)(未命中|未发现|未找到|无|没有|不含|不存在|排除|not\s+found|no\s+|none|zero|without)[^。\n]{0,24}(ai|llm|openai|gemini|claude|anthropic|api[_ -]?key)`)
)

func hasConcreteAIKeyEvidence(hay string) bool {
	return concreteAIKeyEvidenceRe.MatchString(hay)
}

func hasConcreteCloudKeyEvidence(hay string) bool {
	return concreteCloudKeyEvidenceRe.MatchString(hay)
}

func negatedAIKeyEvidence(hay string) bool {
	return negatedAIKeyEvidenceRe.MatchString(hay)
}

// FindingCategoryForVulnClass maps a canonical vulnclass (and optional text context)
// deterministically to one of the 8 built-in finding categories.
func FindingCategoryForVulnClass(vulnclass, name, summary string) string {
	c := CanonicalVulnClassOrLower(vulnclass)
	switch c {
	case VulnAIKeyLeak:
		return FindingCatAILLMKeys
	case VulnAIEndpointExposure:
		return FindingCatAILLMEndpoints
	case VulnCloudIAMLeak:
		return FindingCatCloudIAMVCS
	case VulnAuthBypass, VulnBrokenAccessCtrl, VulnRCE:
		return FindingCatAuthRCETakeover
	case VulnUnauthAccess, VulnStorageMisconfig:
		if containsAnySub(strings.ToLower(name+" "+summary), "redis", "mongo", "elastic", "postgres", "mysql", "minio", "s3", "oss", "etcd", "kafka", "rabbit", "docker", "kubelet", "database", "storage", "bucket") {
			return FindingCatDataInfraUnauth
		}
		if c == VulnStorageMisconfig {
			return FindingCatDataInfraUnauth
		}
		return FindingCatDataInfraUnauth
	case VulnSQLi, VulnSSRF, VulnXSS, VulnCSRF, VulnCORS, VulnPathTraversal, VulnFileUpload, VulnXXE, VulnOpenRedirect, VulnIDOR, VulnInfoDisclosure, VulnRateLimitDoS:
		return FindingCatWebAPIVulns
	case VulnSecretsConfigLeak, VulnCredentialExposure:
		hay := strings.ToLower(name + " " + summary)
		// Classify by concrete credential evidence rather than incidental prose
		// mentions ("未命中官方 LLM key", "no LLM key found"). Self-hosted gateway
		// tokens belong to ai_llm_endpoints, never the official ai_llm_keys bucket.
		if hasConcreteAIKeyEvidence(hay) {
			if containsAnySub(hay, "litellm", "new-api", "new_api", "newapi", "one-api", "one_api", "oneapi", "open-webui", "open_webui", "open webui", "dify", "fastgpt", "langflow", "flowise", "agentgoat") {
				return FindingCatAILLMEndpoints
			}
			if !negatedAIKeyEvidence(hay) {
				return FindingCatAILLMKeys
			}
		}
		if hasConcreteCloudKeyEvidence(hay) {
			return FindingCatCloudIAMVCS
		}
		if inferred := inferCanonicalVulnFromText(name + " " + summary); inferred == VulnAIKeyLeak && !negatedAIKeyEvidence(hay) && hasConcreteAIKeyEvidence(hay) {
			return FindingCatAILLMKeys
		} else if inferred == VulnCloudIAMLeak && hasConcreteCloudKeyEvidence(hay) {
			return FindingCatCloudIAMVCS
		}
		return FindingCatSecretsConfigLeak
	default:
		if inferred := inferCanonicalVulnFromText(vulnclass + " " + name + " " + summary); inferred != "" {
			return FindingCategoryForVulnClass(inferred, name, summary)
		}
		return FindingCatNetworkOther
	}
}

// DeriveCanonicalVulnClass deterministically derives a canonical vulnclass without failing.
func DeriveCanonicalVulnClass(vulnclass, name, summary string) string {
	norm := strings.ToLower(strings.TrimSpace(vulnclass))
	if c, ok := exactVulnAliases[norm]; ok {
		return c
	}
	cleaned := strings.NewReplacer("-", "_", " ", "_").Replace(norm)
	if c, ok := exactVulnAliases[cleaned]; ok {
		return c
	}
	if canonicalVulnClassSet[cleaned] {
		return cleaned
	}
	if inferred := inferCanonicalVulnFromText(vulnclass + " " + name + " " + summary); inferred != "" {
		return inferred
	}
	return VulnMisconfiguration
}

// DeriveFindingCategory always returns one of the 8 built-in FindingCategory values.
func DeriveFindingCategory(vulnclass, name, summary string) string {
	return FindingCategoryForVulnClass(DeriveCanonicalVulnClass(vulnclass, name, summary), name, summary)
}

// NormalizeToolVulnClass enforces the taxonomy spine at the report_finding tool boundary.
// Garbage process/meta/negative-result strings are rejected with guidance.
func NormalizeToolVulnClass(raw, name, summary, evidence string) (string, string, error) {
	trimmed := strings.TrimSpace(raw)
	if trimmed == "" {
		return "", "", fmt.Errorf("vulnclass is required; choose one of: %s", strings.Join(OrderedCanonicalVulnClasses, ", "))
	}
	if IsGarbageTaxonomyToken(trimmed) {
		return "", "", fmt.Errorf("vulnclass %q looks like a process/negative observation rather than a confirmed vulnerability; record negative checks via record_coverage or submit_intent_handoff instead of report_finding", trimmed)
	}
	lower := strings.ToLower(trimmed)
	cleaned := strings.NewReplacer("-", "_", " ", "_").Replace(lower)
	var canon string
	switch {
	case canonicalVulnClassSet[cleaned]:
		canon = cleaned
	case exactVulnAliases[lower] != "":
		canon = exactVulnAliases[lower]
	case exactVulnAliases[cleaned] != "":
		canon = exactVulnAliases[cleaned]
	default:
		canon = inferCanonicalVulnFromText(trimmed + " " + name + " " + summary + " " + evidence)
		if canon == "" {
			canon = VulnMisconfiguration
		}
	}
	cat := FindingCategoryForVulnClass(canon, name, summary+" "+evidence)
	return canon, cat, nil
}

// NormalizeToolRiskArea enforces the 24 canonical risk_area values at record_coverage.
func NormalizeToolRiskArea(raw string) (string, error) {
	trimmed := strings.TrimSpace(raw)
	if trimmed == "" {
		return "", fmt.Errorf("risk_area is required; choose one of: %s", strings.Join(OrderedCanonicalRiskAreas, ", "))
	}
	if IsGarbageTaxonomyToken(trimmed) {
		return "", fmt.Errorf("risk_area %q is an internal process label, not a security risk class; use submit_intent_handoff for handoffs or pick one of: %s", trimmed, strings.Join(OrderedCanonicalRiskAreas, ", "))
	}
	lower := strings.ToLower(trimmed)
	cleaned := strings.NewReplacer("-", "_", " ", "_").Replace(lower)
	if routeDiscoveryAliases[lower] || routeDiscoveryAliases[cleaned] ||
		strings.Contains(lower, "route_discovery") || strings.Contains(lower, "endpoint_discovery") || strings.Contains(lower, "surface_discovery") {
		return RiskAreaRouteDiscovery, nil
	}
	if canonicalVulnClassSet[cleaned] {
		return cleaned, nil
	}
	if c := exactVulnAliases[lower]; c != "" {
		return c, nil
	}
	if c := exactVulnAliases[cleaned]; c != "" {
		return c, nil
	}
	if inferred := inferCanonicalVulnFromText(trimmed); inferred != "" {
		return inferred, nil
	}
	return "", fmt.Errorf("unknown risk_area %q; must be one of the 24 built-in risk areas: %s", trimmed, strings.Join(OrderedCanonicalRiskAreas, ", "))
}

// RejectGarbageGoalVulnClass validates goal vulnclass in set_goals.
func RejectGarbageGoalVulnClass(raw string) error {
	trimmed := strings.TrimSpace(raw)
	if trimmed == "" {
		return nil
	}
	if IsGarbageTaxonomyToken(trimmed) {
		return fmt.Errorf("goal vulnclass %q is a process/negative token; pick a canonical weakness class (%s) or leave empty", trimmed, strings.Join(OrderedCanonicalVulnClasses, ", "))
	}
	return nil
}

// SecurityDomainForTriageCategory maps an asset triage_category into one of the 5 security domains.
func SecurityDomainForTriageCategory(triageCat string) string {
	switch NormalizeTriageCategory(triageCat) {
	case TriageAILLM:
		return DomainAILLM
	case TriageDevOpsCICloud:
		return DomainCloudIAM
	case TriageDataStorage:
		return DomainDataInfra
	case TriageIoTMobile, TriageEdgeStatic:
		return DomainNetIoT
	default:
		return DomainWebAPI
	}
}

// SecurityDomainForFindingCategory maps a finding_category into one of the 5 security domains.
func SecurityDomainForFindingCategory(findingCat string) string {
	switch strings.TrimSpace(strings.ToLower(findingCat)) {
	case FindingCatAILLMKeys, FindingCatAILLMEndpoints:
		return DomainAILLM
	case FindingCatCloudIAMVCS, FindingCatSecretsConfigLeak:
		return DomainCloudIAM
	case FindingCatDataInfraUnauth:
		return DomainDataInfra
	case FindingCatNetworkOther:
		return DomainNetIoT
	default:
		return DomainWebAPI
	}
}

// RecommendedSkillsForContext selects 1-3 built-in skill names matching the target context.
func RecommendedSkillsForContext(triageCats []string, findingCat, vulnClass string) []string {
	seen := map[string]bool{}
	var out []string
	addDomain := func(dom string) {
		var skills []string
		switch dom {
		case DomainAILLM:
			skills = []string{"ai-key-valuation", "api-recon"}
		case DomainCloudIAM:
			skills = []string{"ai-key-valuation", "artex-auth-rce"}
		case DomainDataInfra:
			skills = []string{"artex-auth-rce", "scopesentry"}
		case DomainNetIoT:
			skills = []string{"iot-protocols", "mqtt-iov", "satcom-recon"}
		default:
			skills = []string{"api-recon", "artex-auth-rce"}
		}
		for _, s := range skills {
			if !seen[s] && len(out) < 3 {
				seen[s] = true
				out = append(out, s)
			}
		}
	}
	if findingCat != "" || vulnClass != "" {
		fc := findingCat
		if fc == "" {
			fc = DeriveFindingCategory(vulnClass, "", "")
		}
		addDomain(SecurityDomainForFindingCategory(fc))
	}
	for _, tc := range triageCats {
		if tc != "" {
			addDomain(SecurityDomainForTriageCategory(tc))
		}
	}
	if len(out) == 0 {
		return []string{"api-recon"}
	}
	return out
}

func containsAnySub(hay string, needles ...string) bool {
	for _, n := range needles {
		if strings.Contains(hay, n) {
			return true
		}
	}
	return false
}

// SanitizeLegacyTaxonomy backfills finding_category, normalizes historical dirty
// vulnclass strings, marks legacy negative/process pending findings as ignored,
// and cleans garbage/duplicate rows in coverage_ledger. Safe and idempotent.
func SanitizeLegacyTaxonomy(d *DB) (findingsUpdated int, coverageCleaned int, err error) {
	if d == nil || d.DB == nil {
		return 0, 0, nil
	}
	rows, err := d.Query(`
SELECT id, node_id, vulnclass, COALESCE(finding_category,''), COALESCE(name,''), severity, summary,
       COALESCE(status,'pending'), COALESCE(verification_status,'unverified'), COALESCE(funnel_verdict,'unverified')
FROM findings
ORDER BY id ASC`)
	if err != nil {
		return 0, 0, err
	}
	type findingRow struct {
		vulnclass, findingCat, name, severity, summary, status, verStatus, funnelVerdict string
		rawID                                                                            int64
		nodeID                                                                           sql.NullInt64
	}
	var todo []findingRow
	for rows.Next() {
		var r findingRow
		if err := rows.Scan(&r.rawID, &r.nodeID, &r.vulnclass, &r.findingCat, &r.name, &r.severity, &r.summary, &r.status, &r.verStatus, &r.funnelVerdict); err != nil {
			rows.Close()
			return 0, 0, err
		}
		todo = append(todo, r)
	}
	if err := rows.Err(); err != nil {
		rows.Close()
		return 0, 0, err
	}
	rows.Close()

	for _, r := range todo {
		var canonVC string
		if !ValidCanonicalVulnClass(r.vulnclass) {
			canonVC = DeriveCanonicalVulnClass(r.vulnclass, r.name, r.summary)
		} else {
			canonVC = strings.ToLower(strings.TrimSpace(r.vulnclass))
		}
		// Always recompute the category from the canonical vulnclass + evidence
		// wording so stale keyword-derived buckets (gateway keys under official
		// ai_llm_keys, negated "未命中 LLM key" config findings, etc.) self-heal.
		canonCat := DeriveFindingCategory(canonVC, r.name, r.summary)
		if !ValidFindingCategory(canonCat) {
			if ValidFindingCategory(r.findingCat) {
				canonCat = strings.ToLower(strings.TrimSpace(r.findingCat))
			} else {
				canonCat = DeriveFindingCategory(canonVC, r.name, r.summary)
			}
		}
		nextStatus := r.status
		if r.status == FindingPending {
			probe := &DBFinding{
				VulnClass:          r.vulnclass,
				Name:               r.name,
				Severity:           r.severity,
				Summary:            r.summary,
				Status:             r.status,
				VerificationStatus: r.verStatus,
				FunnelVerdict:      r.funnelVerdict,
			}
			if IsGarbageTaxonomyToken(r.vulnclass) || IsNegativeConclusionFinding(probe) {
				nextStatus = FindingIgnored
			}
		}
		if canonVC != r.vulnclass || canonCat != r.findingCat || nextStatus != r.status {
			tx, err := d.Begin()
			if err != nil {
				return findingsUpdated, coverageCleaned, err
			}
			if _, err = tx.Exec(`UPDATE findings SET vulnclass=$2,finding_category=$3 WHERE id=$1`, r.rawID, canonVC, canonCat); err == nil && r.nodeID.Valid && canonVC != r.vulnclass {
				_, err = tx.Exec(`UPDATE exploration_nodes SET payload=jsonb_set(payload,'{vulnclass}',to_jsonb($2::text)) WHERE id=$1`, r.nodeID.Int64, canonVC)
			}
			// Do not overwrite a concurrent operator decision made since the
			// initial classification read.
			if err == nil && nextStatus != r.status {
				var current string
				if err = tx.QueryRow(`SELECT status FROM findings WHERE id=$1`, r.rawID).Scan(&current); err == nil && current == r.status {
					err = applyAutomatedDispositionTx(tx, r.rawID, nextStatus)
				}
			}
			if err != nil {
				_ = tx.Rollback()
				return findingsUpdated, coverageCleaned, err
			}
			if err = tx.Commit(); err != nil {
				return findingsUpdated, coverageCleaned, err
			}
			findingsUpdated++
		}
	}

	crows, err := d.Query(`SELECT id, task_id, surface, risk_area, actor, vector FROM coverage_ledger ORDER BY id ASC`)
	if err != nil {
		return findingsUpdated, 0, err
	}
	type covRow struct {
		id, taskID                       int64
		surface, riskArea, actor, vector string
	}
	var ctodo []covRow
	for crows.Next() {
		var r covRow
		if err := crows.Scan(&r.id, &r.taskID, &r.surface, &r.riskArea, &r.actor, &r.vector); err != nil {
			crows.Close()
			return findingsUpdated, coverageCleaned, err
		}
		ctodo = append(ctodo, r)
	}
	if err := crows.Err(); err != nil {
		crows.Close()
		return findingsUpdated, coverageCleaned, err
	}
	crows.Close()

	for _, r := range ctodo {
		if IsGarbageTaxonomyToken(r.riskArea) {
			if _, err := d.Exec(`DELETE FROM coverage_ledger WHERE id=$1`, r.id); err != nil {
				return findingsUpdated, coverageCleaned, err
			}
			coverageCleaned++
			continue
		}
		canonRA, raErr := NormalizeToolRiskArea(r.riskArea)
		if raErr != nil {
			// Unrecognized non-garbage legacy string: map via text inference or delete if meaningless
			if inf := inferCanonicalVulnFromText(r.riskArea); inf != "" {
				canonRA = inf
			} else {
				if _, err := d.Exec(`DELETE FROM coverage_ledger WHERE id=$1`, r.id); err != nil {
					return findingsUpdated, coverageCleaned, err
				}
				coverageCleaned++
				continue
			}
		}
		if canonRA != r.riskArea {
			var conflictID int64
			err := d.QueryRow(`SELECT id FROM coverage_ledger WHERE task_id=$1 AND surface=$2 AND risk_area=$3 AND id<>$4 AND actor=$5 AND vector=$6 LIMIT 1`,
				r.taskID, r.surface, canonRA, r.id, r.actor, r.vector).Scan(&conflictID)
			if err == nil && conflictID > 0 {
				if _, err := d.Exec(`DELETE FROM coverage_ledger WHERE id=$1`, r.id); err != nil {
					return findingsUpdated, coverageCleaned, err
				}
			} else {
				if _, err := d.Exec(`UPDATE coverage_ledger SET risk_area=$2 WHERE id=$1`, r.id, canonRA); err != nil {
					return findingsUpdated, coverageCleaned, err
				}
			}
			coverageCleaned++
		}
	}
	return findingsUpdated, coverageCleaned, nil
}

// EnsureBuiltinTaskCategories seeds the 6 built-in task category presets idempotently.
func (d *DB) EnsureBuiltinTaskCategories() ([]*TaskCategory, error) {
	if d == nil || d.DB == nil {
		return nil, fmt.Errorf("database unavailable")
	}
	for _, rawName := range BuiltinTaskCategoryPresets {
		name, nkey, err := normalizeTaskCategoryName(rawName)
		if err != nil {
			continue
		}
		if _, err := d.Exec(`INSERT INTO task_categories(name, nkey) VALUES ($1,$2) ON CONFLICT (nkey) DO NOTHING`, name, nkey); err != nil {
			return nil, err
		}
	}
	return d.ListTaskCategories()
}
