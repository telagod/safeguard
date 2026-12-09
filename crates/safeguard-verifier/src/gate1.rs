use std::sync::OnceLock;

use regex::Regex;
use safeguard_core::exploration::{Finding, ValueTier};
use safeguard_core::skills::normalize_domain;
use safeguard_storage::Storage;
use serde::{Deserialize, Serialize};

/// Extracted candidate context ready for deterministic Stage 2 verification.
#[derive(Debug, Clone, Default, Serialize, Deserialize)]
pub struct CandidateContext {
    pub finding_id: i64,
    pub task_id: Option<i64>,
    pub asset_id: Option<i64>,
    pub domain: String,
    pub vuln_type: String,
    pub title: String,
    pub summary: String,
    pub secret: Option<String>,
    pub secret_kind: Option<String>,
    pub base_url: Option<String>,
    pub target_host: Option<String>,
    pub target_port: Option<u16>,
    pub raw_text: String,
}

#[derive(Debug, Clone, Serialize, Deserialize)]
pub enum Gate1Decision {
    Pass(Box<CandidateContext>),
    Reject {
        reason: String,
        code: &'static str,
    },
}

const PLACEHOLDER_MARKERS: &[&str] = &[
    "your_api_key",
    "your-api-key",
    "your_key_here",
    "example_key",
    "example-key",
    "placeholder",
    "changeme",
    "replace_me",
    "replace-with",
    "dummy_key",
    "fake_key",
    "test_api_key",
    "sk-test-1234",
    "sk-xxxx",
    "sk-0000",
    "sk-1234567890",
    "ghp_000000",
    "aizasy000000",
    "xxxxxxxx",
    "00000000",
    "11111111",
    "abcdefghij",
    "<api_key>",
    "<your_key>",
    "${api_key}",
    "{{api_key}}",
];

/// Compute Shannon entropy (bits per character) of a candidate secret string.
pub fn shannon_entropy(s: &str) -> f64 {
    if s.is_empty() {
        return 0.0;
    }
    let mut counts = [0u32; 256];
    let bytes = s.as_bytes();
    for &b in bytes {
        counts[b as usize] += 1;
    }
    let len = bytes.len() as f64;
    let mut entropy = 0.0f64;
    for &c in &counts {
        if c > 0 {
            let p = (c as f64) / len;
            entropy -= p * p.log2();
        }
    }
    entropy
}

pub fn is_placeholder_secret(secret: &str) -> bool {
    let trimmed = secret.trim();
    if trimmed.len() < 12 {
        return true;
    }
    let lower = trimmed.to_ascii_lowercase();
    if PLACEHOLDER_MARKERS.iter().any(|m| lower.contains(m)) {
        return true;
    }
    // Check masked secrets like sk-abc***xyz or sk-abc...xyz
    if trimmed.contains("***") || trimmed.contains("...") || trimmed.contains("••") {
        return true;
    }
    // Check entropy on the payload after any known prefix
    let payload = trimmed
        .split_once('-')
        .map(|(_, r)| r)
        .or_else(|| trimmed.split_once('_').map(|(_, r)| r))
        .unwrap_or(trimmed);
    payload.len() >= 10 && shannon_entropy(payload) < 2.2
}

struct SecretPattern {
    kind: &'static str,
    domain: &'static str,
    re: Regex,
}

fn secret_patterns() -> &'static [SecretPattern] {
    static PATS: OnceLock<Vec<SecretPattern>> = OnceLock::new();
    PATS.get_or_init(|| {
        vec![
            SecretPattern {
                kind: "anthropic",
                domain: "ai-llm",
                re: Regex::new(r"sk-ant-[A-Za-z0-9_\-]{20,}").unwrap(),
            },
            SecretPattern {
                kind: "openrouter",
                domain: "ai-llm",
                re: Regex::new(r"sk-or-v1-[A-Za-z0-9]{20,}").unwrap(),
            },
            SecretPattern {
                kind: "openai",
                domain: "ai-llm",
                re: Regex::new(r"sk-(?:proj-|svcacct-)?[A-Za-z0-9_\-]{20,}").unwrap(),
            },
            SecretPattern {
                kind: "gemini",
                domain: "ai-llm",
                re: Regex::new(r"AIzaSy[A-Za-z0-9_\-]{25,}").unwrap(),
            },
            SecretPattern {
                kind: "github_pat",
                domain: "cloud-iam",
                re: Regex::new(r"(?:ghp_[A-Za-z0-9]{30,}|github_pat_[A-Za-z0-9_]{30,}|gho_[A-Za-z0-9]{30,})").unwrap(),
            },
            SecretPattern {
                kind: "gitlab_pat",
                domain: "cloud-iam",
                re: Regex::new(r"glpat-[A-Za-z0-9_\-]{18,}").unwrap(),
            },
            SecretPattern {
                kind: "slack_token",
                domain: "cloud-iam",
                re: Regex::new(r"xox[baprs]-[0-9A-Za-z\-]{16,}").unwrap(),
            },
            SecretPattern {
                kind: "aws_access_key",
                domain: "cloud-iam",
                re: Regex::new(r"(?:AKIA|ASIA)[0-9A-Z]{16}").unwrap(),
            },
        ]
    })
}

fn url_regex() -> &'static Regex {
    static RE: OnceLock<Regex> = OnceLock::new();
    RE.get_or_init(|| Regex::new(r#"https?://[A-Za-z0-9.\-:_]+(?::\d+)?(?:/[^\s'"\)\],}]*)?"#).unwrap())
}

fn host_port_regex() -> &'static Regex {
    static RE: OnceLock<Regex> = OnceLock::new();
    RE.get_or_init(|| Regex::new(r"\b((?:[a-zA-Z0-9\-]+\.)+[a-zA-Z]{2,}|\d{1,3}(?:\.\d{1,3}){3}):(\d{2,5})\b").unwrap())
}

/// Infer domain from finding metadata + extracted clues.
pub fn infer_finding_domain(title: &str, vuln_type: &str, summary: &str, secret_kind: Option<&str>) -> &'static str {
    if let Some(sk) = secret_kind {
        if sk == "gcp_service_account" {
            return "cloud-iam";
        }
        for p in secret_patterns() {
            if p.kind == sk {
                return p.domain;
            }
        }
    }
    let hay = format!("{title} {vuln_type} {summary}").to_ascii_lowercase();
    if [
        "openai", "anthropic", "claude", "gemini", "deepseek", "openrouter", "litellm", "ollama",
        "vllm", "dify", "one-api", "new-api", "llm", "ai_key", "gpt-", "azure openai",
    ]
    .iter()
    .any(|k| hay.contains(k))
    {
        return "ai-llm";
    }
    if [
        "github", "gitlab", "aws", "s3", "minio", "oss", "cos", "harbor", "registry", "slack",
        "feishu", "dingtalk", "webhook", "iam", "ak/sk", "cloud",
    ]
    .iter()
    .any(|k| hay.contains(k))
    {
        return "cloud-iam";
    }
    if [
        "redis", "elasticsearch", "elastic", "mongo", "mysql", "postgres", "kubernetes", "k8s",
        "kubelet", "docker", "grafana", "prometheus", "etcd", "memcached", "clickhouse",
    ]
    .iter()
    .any(|k| hay.contains(k))
    {
        return "data-infra";
    }
    if ["mqtt", "rtsp", "modbus", "iot", "satcom", "artex", "coap", "telnet"]
        .iter()
        .any(|k| hay.contains(k))
    {
        return "net-iot";
    }
    if [
        "swagger", "openapi", "graphql", "actuator", "jwt", "oauth", "sqli", "xss", "ssrf", "idor",
        "api", "cors", "csrf", "web", "http", "auth",
    ]
    .iter()
    .any(|k| hay.contains(k))
    {
        return "web-api";
    }
    "general"
}

fn extract_origin(url: &str) -> Option<(String, String, Option<u16>)> {
    let trimmed = url.trim().trim_end_matches(['/', '.', ',', ';', '"', '\'']);
    let (scheme, rest) = trimmed.split_once("://")?;
    let authority = rest.split('/').next()?;
    let host_port = authority.rsplit('@').next()?;
    let (host, port) = if let Some((h, p)) = host_port.rsplit_once(':') {
        (h.to_string(), p.parse::<u16>().ok())
    } else {
        (host_port.to_string(), None)
    };
    if host.is_empty() {
        return None;
    }
    let origin = match port {
        Some(p) => format!("{scheme}://{host}:{p}"),
        None => format!("{scheme}://{host}"),
    };
    Some((origin, host, port))
}

fn extract_gcp_service_account_json(evidence: &serde_json::Value, raw_text: &str) -> Option<String> {
    let has_sa_fields = |v: &serde_json::Value| {
        v.get("client_email").and_then(|x| x.as_str()).is_some()
            && v.get("private_key")
                .and_then(|x| x.as_str())
                .is_some_and(|p| p.contains("BEGIN PRIVATE KEY"))
    };
    if has_sa_fields(evidence) {
        return serde_json::to_string(evidence).ok();
    }
    let pk_idx = raw_text.find("BEGIN PRIVATE KEY")?;
    for (idx, _) in raw_text[..pk_idx].rmatch_indices('{') {
        let slice = &raw_text[idx..];
        let mut depth = 0usize;
        let mut in_str = false;
        let mut esc = false;
        for (off, ch) in slice.char_indices() {
            if esc {
                esc = false;
                continue;
            }
            if ch == '\\' && in_str {
                esc = true;
                continue;
            }
            if ch == '"' {
                in_str = !in_str;
                continue;
            }
            if in_str {
                continue;
            }
            if ch == '{' {
                depth += 1;
            } else if ch == '}' {
                depth -= 1;
                if depth == 0 {
                    let cand = &slice[..=off];
                    if let Ok(val) = serde_json::from_str::<serde_json::Value>(cand)
                        && has_sa_fields(&val)
                    {
                        return serde_json::to_string(&val).ok();
                    }
                    break;
                }
            }
        }
    }
    None
}

fn collect_json_strings(val: &serde_json::Value, out: &mut Vec<String>) {
    match val {
        serde_json::Value::String(s) => out.push(s.clone()),
        serde_json::Value::Array(arr) => {
            for item in arr {
                collect_json_strings(item, out);
            }
        }
        serde_json::Value::Object(map) => {
            for (k, v) in map {
                out.push(k.clone());
                collect_json_strings(v, out);
            }
        }
        _ => {}
    }
}

/// Extract structured candidate context from a Finding + optional linked Asset.
pub fn extract_candidate_context(storage: &Storage, finding: &Finding) -> CandidateContext {
    let mut parts = vec![
        finding.title.clone(),
        finding.vuln_type.clone(),
        finding.summary.clone(),
    ];
    collect_json_strings(&finding.evidence, &mut parts);
    collect_json_strings(&finding.lineage, &mut parts);
    let raw_text = parts.join("\n");

    // 1. Explicit evidence fields take precedence for secret & base_url
    let mut secret: Option<String> = None;
    let mut secret_kind: Option<String> = None;
    if let Some(obj) = finding.evidence.as_object() {
        for key in ["secret", "secret_plain", "api_key", "token", "key", "credential"] {
            if let Some(s) = obj.get(key).and_then(|v| v.as_str()).map(str::trim)
                && s.len() >= 12
            {
                secret = Some(s.to_string());
                break;
            }
        }
    }
    // Regex scan across raw_text for typed secret patterns
    for pat in secret_patterns() {
        if let Some(ref s) = secret {
            if pat.re.is_match(s) {
                secret_kind = Some(pat.kind.to_string());
                break;
            }
        } else if let Some(m) = pat.re.find(&raw_text) {
            secret = Some(m.as_str().to_string());
            secret_kind = Some(pat.kind.to_string());
            break;
        }
    }
    if secret.is_none()
        && raw_text.contains("BEGIN PRIVATE KEY")
        && raw_text.to_ascii_lowercase().contains("service_account")
        && let Some(sa_json) = extract_gcp_service_account_json(&finding.evidence, &raw_text)
    {
        secret = Some(sa_json);
        secret_kind = Some("gcp_service_account".into());
    }
    // Refine deepseek / azure / litellm hints when secret starts with sk-
    let hay_lower = raw_text.to_ascii_lowercase();
    if secret_kind.as_deref() == Some("openai") {
        if hay_lower.contains("deepseek") {
            secret_kind = Some("deepseek".into());
        } else if hay_lower.contains("litellm") || hay_lower.contains("one-api") || hay_lower.contains("new-api") {
            secret_kind = Some("litellm".into());
        }
    }
    if secret.is_some() && secret_kind.is_none() && hay_lower.contains("azure") && hay_lower.contains("openai") {
        secret_kind = Some("azure_openai".into());
    }

    // 2. Extract base_url / host / port from evidence, text, or linked Asset
    let mut base_url: Option<String> = None;
    let mut target_host: Option<String> = None;
    let mut target_port: Option<u16> = None;

    if let Some(obj) = finding.evidence.as_object() {
        for key in ["base_url", "endpoint", "target", "url"] {
            if let Some(u) = obj.get(key).and_then(|v| v.as_str())
                && let Some((origin, h, p)) = extract_origin(u)
            {
                base_url = Some(origin);
                target_host = Some(h);
                target_port = p;
                break;
            }
        }
    }
    if base_url.is_none()
        && let Some(m) = url_regex().find(&raw_text)
        && let Some((origin, h, p)) = extract_origin(m.as_str())
    {
        base_url = Some(origin);
        target_host = Some(h);
        target_port = p;
    }
    if target_host.is_none()
        && let Some(caps) = host_port_regex().captures(&raw_text)
    {
        target_host = Some(caps[1].to_string());
        target_port = caps[2].parse::<u16>().ok();
    }
    if (base_url.is_none() || target_host.is_none())
        && let Some(aid) = finding.asset_id
        && let Ok(Some(asset)) = storage.get_asset(aid)
    {
        if !asset.host.is_empty() {
            target_host.get_or_insert_with(|| asset.host.clone());
        }
        if asset.port > 0 {
            target_port.get_or_insert(asset.port);
        }
        if base_url.is_none() && !asset.host.is_empty() {
            let scheme = if asset.proto_or_method.eq_ignore_ascii_case("https") || asset.port == 443
            {
                "https"
            } else {
                "http"
            };
            let origin = if asset.port > 0 && asset.port != 80 && asset.port != 443 {
                format!("{scheme}://{}:{}", asset.host, asset.port)
            } else {
                format!("{scheme}://{}", asset.host)
            };
            base_url = Some(origin);
        }
    }

    let domain = if !finding.domain.is_empty() && finding.domain != "general" {
        normalize_domain(&finding.domain).to_string()
    } else {
        infer_finding_domain(
            &finding.title,
            &finding.vuln_type,
            &finding.summary,
            secret_kind.as_deref(),
        )
        .to_string()
    };

    CandidateContext {
        finding_id: finding.id,
        task_id: finding.task_id,
        asset_id: finding.asset_id,
        domain,
        vuln_type: finding.vuln_type.clone(),
        title: finding.title.clone(),
        summary: finding.summary.clone(),
        secret,
        secret_kind,
        base_url,
        target_host,
        target_port,
        raw_text,
    }
}

/// Gate 1: Fast (<1ms) deterministic admission check before Stage 2 network probes.
pub fn evaluate_gate1(storage: &Storage, finding: &Finding) -> Gate1Decision {
    let ctx = extract_candidate_context(storage, finding);

    // 1. Reject obvious negative/non-finding summaries
    let title_lower = finding.title.to_ascii_lowercase();
    let vt_lower = finding.vuln_type.to_ascii_lowercase();
    let neg_markers = [
        "未发现泄露",
        "无泄露",
        "不存在漏洞",
        "未检出",
        "no vulnerability found",
        "no leak found",
        "false positive",
        "封死性结论",
        "非漏洞",
        "排除性结论",
        "0 硬编码",
        "未发现明文",
        "纯样例仓无",
        "线判死",
        "二进制面证伪",
        "无静态 ai key",
        "全部受阻/无命中",
        "未鉴权绕过未成功",
        "默认凭据比对无命中",
    ];
    let neg_vuln_types = [
        "secret-exposure-none",
        "recon-closure",
        "recon-status",
        "exposure-assessment",
    ];
    if neg_markers
        .iter()
        .any(|m| title_lower.contains(m) || vt_lower.contains(m))
        || neg_vuln_types.iter().any(|vt| vt_lower.contains(vt))
    {
        return Gate1Decision::Reject {
            code: "negative_finding",
            reason: "Gate 1 blocked negative/non-finding statement".into(),
        };
    }

    // 2. Placeholder / low-entropy secret rejection
    if let Some(ref secret) = ctx.secret
        && is_placeholder_secret(secret)
    {
        return Gate1Decision::Reject {
            code: "placeholder_secret",
            reason: "Gate 1 blocked placeholder or low-entropy sample secret".into(),
        };
    }

    // 3. Asset Blacklist hard block
    if let Some(ref host) = ctx.target_host
        && let Some(hit) = storage.blacklist_index().check_target(host, None)
    {
        return Gate1Decision::Reject {
            code: "blacklisted_target",
            reason: format!(
                "Gate 1 blocked blacklisted target '{host}' (rule: {})",
                hit.name
            ),
        };
    }

    // 4. Require minimal anchor (asset_id, host, base_url, or extracted secret)
    if ctx.asset_id.is_none()
        && ctx.target_host.is_none()
        && ctx.base_url.is_none()
        && ctx.secret.is_none()
    {
        return Gate1Decision::Reject {
            code: "missing_source_anchor",
            reason: "Gate 1 rejected unanchored candidate (no asset_id, target URL/host, or secret)".into(),
        };
    }

    Gate1Decision::Pass(Box::new(ctx))
}

/// Suggest default initial ValueTier before live verification completes.
pub fn initial_tier_from_severity(sev: safeguard_core::exploration::Severity) -> ValueTier {
    match sev {
        safeguard_core::exploration::Severity::Critical => ValueTier::P0,
        safeguard_core::exploration::Severity::High => ValueTier::P1,
        safeguard_core::exploration::Severity::Medium => ValueTier::P2,
        _ => ValueTier::P2,
    }
}

#[cfg(test)]
mod tests {
    use super::*;

    #[test]
    fn rejects_placeholders_and_low_entropy_secrets() {
        assert!(is_placeholder_secret("sk-00000000000000000000"));
        assert!(is_placeholder_secret("sk-proj-your_api_key_here"));
        assert!(is_placeholder_secret("sk-abc***xyz123456789"));
        assert!(!is_placeholder_secret("sk-proj-9K2mX8pQ4rT7vW1zA6bC3dE5fG8hJ0kL"));
        assert!(shannon_entropy("sk-proj-9K2mX8pQ4rT7vW1zA6bC3dE5fG8hJ0kL") > 3.5);
    }
}
