use std::collections::HashMap;
use std::net::IpAddr;
use std::time::{Duration, Instant};

use regex::Regex;
use reqwest::Client;
use safeguard_core::exploration::{FindingLiveness, ValueTier};
use safeguard_core::skills::normalize_domain;
use safeguard_storage::Storage;
use safeguard_storage::traffic::CapturedTraffic;
use serde::{Deserialize, Serialize};

use crate::gate1::CandidateContext;

const MAX_RESPONSE_BYTES: usize = 256 * 1024;

#[derive(Debug, Clone, Serialize, Deserialize)]
pub struct YamlVerifierSpec {
    pub id: String,
    pub name: String,
    #[serde(default = "default_domain")]
    pub domain: String,
    #[serde(default)]
    pub description: String,
    #[serde(rename = "match", default)]
    pub matcher: YamlMatcher,
    #[serde(default)]
    pub steps: Vec<YamlProbeStep>,
    #[serde(default)]
    pub classify: Vec<YamlClassifyRule>,
}

fn default_domain() -> String {
    "general".into()
}

fn deserialize_string_or_vec<'de, D>(deserializer: D) -> Result<Vec<String>, D::Error>
where
    D: serde::Deserializer<'de>,
{
    struct StringOrVecVisitor;

    impl<'de> serde::de::Visitor<'de> for StringOrVecVisitor {
        type Value = Vec<String>;

        fn expecting(&self, formatter: &mut std::fmt::Formatter<'_>) -> std::fmt::Result {
            formatter.write_str("a sequence of strings or a delimiter-separated string")
        }

        fn visit_none<E>(self) -> Result<Self::Value, E> {
            Ok(Vec::new())
        }

        fn visit_unit<E>(self) -> Result<Self::Value, E> {
            Ok(Vec::new())
        }

        fn visit_str<E>(self, v: &str) -> Result<Self::Value, E>
        where
            E: serde::de::Error,
        {
            let trimmed = v.trim();
            if trimmed.is_empty() {
                return Ok(Vec::new());
            }
            let split_items = |sep: char| -> Vec<String> {
                trimmed
                    .split(sep)
                    .map(str::trim)
                    .filter(|s| !s.is_empty())
                    .map(str::to_string)
                    .collect()
            };
            if trimmed.contains('|') {
                Ok(split_items('|'))
            } else if trimmed.contains(',') {
                Ok(split_items(','))
            } else {
                Ok(vec![trimmed.to_string()])
            }
        }

        fn visit_string<E>(self, v: String) -> Result<Self::Value, E>
        where
            E: serde::de::Error,
        {
            self.visit_str(&v)
        }

        fn visit_seq<A>(self, mut seq: A) -> Result<Self::Value, A::Error>
        where
            A: serde::de::SeqAccess<'de>,
        {
            let mut out = Vec::new();
            while let Some(elem) = seq.next_element::<String>()? {
                let t = elem.trim();
                if !t.is_empty() {
                    out.push(t.to_string());
                }
            }
            Ok(out)
        }
    }

    deserializer.deserialize_any(StringOrVecVisitor)
}

#[derive(Debug, Clone, Default, Serialize, Deserialize)]
pub struct YamlMatcher {
    #[serde(default)]
    pub secret_regex: Option<String>,
    #[serde(default)]
    pub target_regex: Option<String>,
    #[serde(default, deserialize_with = "deserialize_string_or_vec")]
    pub vuln_types: Vec<String>,
    #[serde(default, deserialize_with = "deserialize_string_or_vec")]
    pub keywords: Vec<String>,
    #[serde(default)]
    pub requires_secret: bool,
    #[serde(default)]
    pub requires_base_url: bool,
}

#[derive(Debug, Clone, Serialize, Deserialize)]
pub struct YamlProbeStep {
    pub id: String,
    #[serde(default = "default_method")]
    pub method: String,
    pub url: String,
    #[serde(default)]
    pub headers: HashMap<String, String>,
    #[serde(default)]
    pub json: Option<serde_json::Value>,
    #[serde(default)]
    pub body: Option<String>,
    #[serde(default = "default_timeout_secs")]
    pub timeout_secs: u64,
    #[serde(default)]
    pub extract: HashMap<String, YamlExtractRule>,
}

fn default_method() -> String {
    "GET".into()
}

fn default_timeout_secs() -> u64 {
    8
}

#[derive(Debug, Clone, Default, Serialize, Deserialize)]
pub struct YamlExtractRule {
    #[serde(default)]
    pub json: Option<String>,
    #[serde(default)]
    pub regex: Option<String>,
    #[serde(default)]
    pub header: Option<String>,
}

#[derive(Debug, Clone, Serialize, Deserialize)]
pub struct YamlClassifyRule {
    pub when: String,
    pub liveness: String,
    #[serde(default = "default_tier")]
    pub value_tier: String,
    #[serde(default)]
    pub provider: String,
    #[serde(default)]
    pub summary: String,
}

fn default_tier() -> String {
    "P2".into()
}

#[derive(Debug, Clone, Serialize, Deserialize)]
pub struct VerificationOutcome {
    pub matched: bool,
    pub verifier_id: String,
    pub domain: String,
    pub liveness: FindingLiveness,
    pub value_tier: ValueTier,
    pub summary: String,
    pub valuation: serde_json::Value,
    pub proof_traffic_id: Option<i64>,
    pub latency_ms: i64,
    pub steps_log: Vec<serde_json::Value>,
}

impl VerificationOutcome {
    pub fn unmatched() -> Self {
        Self {
            matched: false,
            verifier_id: String::new(),
            domain: "general".into(),
            liveness: FindingLiveness::Unverified,
            value_tier: ValueTier::P2,
            summary: String::new(),
            valuation: serde_json::json!({}),
            proof_traffic_id: None,
            latency_ms: 0,
            steps_log: Vec::new(),
        }
    }
}

/// Validate a YAML verifier definition before saving or executing.
pub fn parse_and_validate_yaml_verifier(yaml: &str) -> Result<YamlVerifierSpec, String> {
    let mut spec: YamlVerifierSpec =
        serde_yaml_ng::from_str(yaml).map_err(|e| format!("YAML parse error: {e}"))?;
    spec.id = spec.id.trim().to_ascii_lowercase();
    if spec.id.is_empty()
        || spec.id.len() > 96
        || !spec
            .id
            .chars()
            .all(|c| c.is_ascii_alphanumeric() || c == '_' || c == '-' || c == '.')
    {
        return Err("verifier `id` must be 1..96 chars of [a-z0-9_.-]".into());
    }
    spec.domain = normalize_domain(&spec.domain).to_string();
    if spec.steps.is_empty() || spec.steps.len() > 8 {
        return Err("verifier must define 1..8 steps".into());
    }
    if spec.classify.is_empty() {
        return Err("verifier must define at least 1 classify rule".into());
    }
    if let Some(ref re) = spec.matcher.secret_regex {
        Regex::new(re).map_err(|e| format!("invalid match.secret_regex: {e}"))?;
    }
    if let Some(ref re) = spec.matcher.target_regex {
        Regex::new(re).map_err(|e| format!("invalid match.target_regex: {e}"))?;
    }
    for step in &spec.steps {
        if step.id.trim().is_empty() {
            return Err("step id cannot be empty".into());
        }
        let m = step.method.to_ascii_uppercase();
        if !matches!(m.as_str(), "GET" | "POST" | "HEAD" | "OPTIONS") {
            return Err(format!(
                "step '{}' uses disallowed method '{}' (read-only/probe methods GET/POST/HEAD/OPTIONS only)",
                step.id, step.method
            ));
        }
        if !step.url.starts_with("http://")
            && !step.url.starts_with("https://")
            && !step.url.starts_with("{{base_url}}")
        {
            return Err(format!(
                "step '{}' url must start with http://, https://, or {{{{base_url}}}}",
                step.id
            ));
        }
        for (ek, er) in &step.extract {
            if let Some(ref rx) = er.regex {
                Regex::new(rx)
                    .map_err(|e| format!("step '{}' extract '{}' invalid regex: {e}", step.id, ek))?;
            }
        }
    }
    for rule in &spec.classify {
        let lv = rule.liveness.trim().to_ascii_lowercase();
        if !matches!(
            lv.as_str(),
            "live" | "limited" | "exhausted" | "revoked" | "unreachable" | "unverified"
        ) {
            return Err(format!(
                "classify rule has invalid liveness '{}' (must be live|limited|exhausted|revoked|unreachable|unverified)",
                rule.liveness
            ));
        }
    }
    Ok(spec)
}

impl YamlVerifierSpec {
    pub fn matches_candidate(&self, ctx: &CandidateContext) -> bool {
        if self.matcher.requires_secret && ctx.secret.is_none() {
            return false;
        }
        if self.matcher.requires_base_url && ctx.base_url.is_none() {
            return false;
        }
        if let Some(ref re_s) = self.matcher.secret_regex {
            let Some(ref secret) = ctx.secret else {
                return false;
            };
            let Ok(re) = Regex::new(re_s) else {
                return false;
            };
            if !re.is_match(secret) {
                return false;
            }
        }
        if let Some(ref re_s) = self.matcher.target_regex {
            let target = ctx
                .base_url
                .as_deref()
                .or(ctx.target_host.as_deref())
                .unwrap_or("");
            let Ok(re) = Regex::new(re_s) else {
                return false;
            };
            if !re.is_match(target) {
                return false;
            }
        }
        if !self.matcher.vuln_types.is_empty() {
            let vt = ctx.vuln_type.to_ascii_lowercase();
            if !self
                .matcher
                .vuln_types
                .iter()
                .any(|v| vt.contains(&v.to_ascii_lowercase()))
            {
                return false;
            }
        }
        if !self.matcher.keywords.is_empty() {
            let hay = ctx.raw_text.to_ascii_lowercase();
            if !self
                .matcher
                .keywords
                .iter()
                .any(|k| hay.contains(&k.to_ascii_lowercase()))
            {
                return false;
            }
        }
        true
    }
}

#[derive(Debug, Clone)]
struct StepResult {
    status: u16,
    body: String,
    headers: HashMap<String, String>,
    network_error: bool,
}

/// Detect CAPTCHA / anti-bot / WAF human-verification challenges without attempting any bypass.
pub fn detect_captcha_or_waf_challenge(
    status: u16,
    body: &str,
    headers: &HashMap<String, String>,
) -> Option<&'static str> {
    if !matches!(status, 202 | 403 | 405 | 429 | 503) {
        return None;
    }
    if let Some(act) = headers.get("x-amzn-waf-action") {
        let low = act.to_ascii_lowercase();
        if low.contains("captcha") || low.contains("challenge") {
            return Some("aws_waf_captcha");
        }
    }
    if let Some(cf) = headers.get("cf-mitigated")
        && cf.to_ascii_lowercase().contains("challenge")
    {
        return Some("cloudflare_turnstile_challenge");
    }
    let body_low = body.to_ascii_lowercase();
    if body_low.contains("awswaf-captcha") || body_low.contains("captcha.awswaf.com") {
        return Some("aws_waf_captcha");
    }
    if body_low.contains("challenges.cloudflare.com/turnstile")
        || body_low.contains("just a moment")
            && (body_low.contains("cf-chl") || body_low.contains("cloudflare"))
    {
        return Some("cloudflare_turnstile_challenge");
    }
    if body_low.contains("g-recaptcha") || body_low.contains("google.com/recaptcha") {
        return Some("recaptcha_challenge");
    }
    if body_low.contains("hcaptcha.com/1/api.js") {
        return Some("hcaptcha_challenge");
    }
    None
}

fn render_template(tpl: &str, vars: &HashMap<String, String>) -> String {
    let mut out = tpl.to_string();
    for (k, v) in vars {
        let needle = format!("{{{{{k}}}}}");
        if out.contains(&needle) {
            out = out.replace(&needle, v);
        }
    }
    out
}

fn render_json_template(val: &serde_json::Value, vars: &HashMap<String, String>) -> serde_json::Value {
    match val {
        serde_json::Value::String(s) => serde_json::Value::String(render_template(s, vars)),
        serde_json::Value::Array(arr) => {
            serde_json::Value::Array(arr.iter().map(|v| render_json_template(v, vars)).collect())
        }
        serde_json::Value::Object(map) => {
            let mut m = serde_json::Map::new();
            for (k, v) in map {
                m.insert(k.clone(), render_json_template(v, vars));
            }
            serde_json::Value::Object(m)
        }
        other => other.clone(),
    }
}

fn json_dot_lookup<'a>(val: &'a serde_json::Value, path: &str) -> Option<&'a serde_json::Value> {
    let mut cur = val;
    for seg in path.split('.') {
        if seg.is_empty() {
            continue;
        }
        if let Ok(idx) = seg.parse::<usize>() {
            cur = cur.get(idx)?;
        } else {
            cur = cur.get(seg)?;
        }
    }
    Some(cur)
}

fn json_val_to_string(v: &serde_json::Value) -> String {
    match v {
        serde_json::Value::String(s) => s.clone(),
        serde_json::Value::Number(n) => n.to_string(),
        serde_json::Value::Bool(b) => b.to_string(),
        serde_json::Value::Null => String::new(),
        other => other.to_string(),
    }
}

pub(crate) fn is_target_url_allowed(
    storage: &Storage,
    url: &str,
    allow_loopback: bool,
) -> Result<String, String> {
    let parsed = reqwest::Url::parse(url).map_err(|e| format!("invalid url: {e}"))?;
    let host = parsed
        .host_str()
        .ok_or_else(|| "missing host in url".to_string())?
        .to_ascii_lowercase();
    if let Some(hit) = storage.blacklist_index().check_target(&host, None) {
        return Err(format!("blocked by asset blacklist rule '{}'", hit.name));
    }
    if !allow_loopback {
        if host == "localhost" || host == "metadata.google.internal" {
            return Err(format!("loopback/metadata host '{host}' blocked"));
        }
        if let Ok(ip) = host.parse::<IpAddr>() {
            match ip {
                IpAddr::V4(v4) => {
                    if v4.is_loopback() || v4.is_link_local() || v4.is_unspecified() {
                        return Err(format!("loopback/link-local IP '{v4}' blocked"));
                    }
                }
                IpAddr::V6(v6) => {
                    if v6.is_loopback() || v6.is_unspecified() {
                        return Err(format!("loopback IPv6 '{v6}' blocked"));
                    }
                }
            }
        }
    }
    Ok(host)
}

fn should_redact_captured_headers(storage: &Storage) -> bool {
    std::env::var("SAFEGUARD_REDACT_LLM_SECRETS").as_deref() == Ok("1")
        || storage
            .get_setting("llm.redact_secrets")
            .ok()
            .flatten()
            .is_some_and(|v| {
                matches!(
                    v.trim().to_ascii_lowercase().as_str(),
                    "1" | "true" | "yes" | "on"
                )
            })
}

fn mask_header_secret_utf8(v: &str) -> String {
    let char_len = v.chars().count();
    if char_len > 14 {
        let prefix: String = v.chars().take(10).collect();
        let suffix: String = v
            .chars()
            .rev()
            .take(4)
            .collect::<Vec<_>>()
            .into_iter()
            .rev()
            .collect();
        format!("{prefix}...{suffix}")
    } else {
        "***".into()
    }
}

fn format_captured_req_headers(
    headers: &HashMap<String, String>,
    content_type: Option<&str>,
    redact_secrets: bool,
) -> String {
    let mut keys: Vec<&String> = headers.keys().collect();
    keys.sort();
    let mut req_head_lines = Vec::with_capacity(keys.len() + 1);
    for k in keys {
        let v = &headers[k];
        let is_auth_header = k.eq_ignore_ascii_case("authorization")
            || k.eq_ignore_ascii_case("api-key")
            || k.eq_ignore_ascii_case("x-api-key");
        if redact_secrets && is_auth_header {
            req_head_lines.push(format!("{k}: {}", mask_header_secret_utf8(v)));
        } else {
            req_head_lines.push(format!("{k}: {v}"));
        }
    }
    if let Some(ct) = content_type {
        req_head_lines.push(format!("Content-Type: {ct}"));
    }
    req_head_lines.join("\r\n")
}

#[allow(clippy::too_many_arguments)]
pub(crate) async fn execute_http_probe_and_capture(
    client: &Client,
    storage: &Storage,
    method: &str,
    url: &str,
    headers: &HashMap<String, String>,
    body_bytes: Option<Vec<u8>>,
    content_type: Option<&str>,
    timeout_secs: u64,
    allow_loopback: bool,
) -> Result<(u16, String, HashMap<String, String>, Option<i64>), String> {
    let host = is_target_url_allowed(storage, url, allow_loopback)?;
    let req_method = reqwest::Method::from_bytes(method.to_ascii_uppercase().as_bytes())
        .map_err(|e| format!("invalid method: {e}"))?;
    let mut builder = client
        .request(req_method.clone(), url)
        .timeout(Duration::from_secs(timeout_secs.clamp(2, 20)));
    for (k, v) in headers {
        builder = builder.header(k.as_str(), v.as_str());
    }
    if let Some(ct) = content_type {
        builder = builder.header("Content-Type", ct);
    }
    let redact_secrets = should_redact_captured_headers(storage);
    let req_head = format_captured_req_headers(headers, content_type, redact_secrets);
    let req_body_for_capture = body_bytes.clone().unwrap_or_default();
    if let Some(bytes) = body_bytes {
        builder = builder.body(bytes);
    }

    let resp = builder.send().await.map_err(|e| format!("request failed: {e}"))?;
    let status = resp.status().as_u16();
    let mut resp_headers = HashMap::new();
    let mut resp_head_lines = vec![format!("HTTP/1.1 {}", resp.status())];
    for (k, v) in resp.headers() {
        let val_s = v.to_str().unwrap_or_default().to_string();
        resp_head_lines.push(format!("{}: {}", k.as_str(), val_s));
        resp_headers.insert(k.as_str().to_ascii_lowercase(), val_s);
    }
    let resp_ct = resp_headers
        .get("content-type")
        .cloned()
        .unwrap_or_default();

    let raw_bytes = resp
        .bytes()
        .await
        .map_err(|e| format!("body read failed: {e}"))?;
    let bounded = if raw_bytes.len() > MAX_RESPONSE_BYTES {
        &raw_bytes[..MAX_RESPONSE_BYTES]
    } else {
        &raw_bytes[..]
    };
    let body_text = String::from_utf8_lossy(bounded).into_owned();

    // Capture tamper-proof traffic record into SQLite for lineage proof_traffic_id
    let now = std::time::SystemTime::now()
        .duration_since(std::time::UNIX_EPOCH)
        .map(|d| d.as_secs() as i64)
        .unwrap_or(0);
    let captured = CapturedTraffic {
        ts: now,
        host,
        method: req_method.as_str().to_string(),
        url: url.to_string(),
        status,
        content_type: resp_ct,
        req_head,
        req_body: req_body_for_capture,
        resp_head: resp_head_lines.join("\r\n"),
        resp_body: bounded.to_vec(),
    };
    let traffic_id = storage
        .insert_traffic_batch(&[captured])
        .ok()
        .and_then(|ids| ids.into_iter().next());

    Ok((status, body_text, resp_headers, traffic_id))
}

/// Evaluate a declarative `when` boolean expression safely.
fn eval_when(
    expr: &str,
    steps: &HashMap<String, StepResult>,
    extracted: &HashMap<String, serde_json::Value>,
) -> bool {
    // Split by `||` (OR)
    for or_part in split_logical(expr, "||") {
        let mut and_ok = true;
        for and_part in split_logical(&or_part, "&&") {
            let term = and_part.trim();
            if term.is_empty() {
                continue;
            }
            let (negate, inner) = if let Some(rest) = term.strip_prefix('!') {
                (true, rest.trim())
            } else {
                (false, term)
            };
            let res = eval_atom(inner, steps, extracted);
            let final_res = if negate { !res } else { res };
            if !final_res {
                and_ok = false;
                break;
            }
        }
        if and_ok {
            return true;
        }
    }
    false
}

fn split_logical(expr: &str, sep: &str) -> Vec<String> {
    let mut parts = Vec::new();
    let mut cur = String::new();
    let mut in_single = false;
    let mut in_double = false;
    let chars: Vec<char> = expr.chars().collect();
    let sep_chars: Vec<char> = sep.chars().collect();
    let mut i = 0;
    while i < chars.len() {
        let c = chars[i];
        if c == '\'' && !in_double {
            in_single = !in_single;
            cur.push(c);
            i += 1;
            continue;
        }
        if c == '"' && !in_single {
            in_double = !in_double;
            cur.push(c);
            i += 1;
            continue;
        }
        if !in_single
            && !in_double
            && i + sep_chars.len() <= chars.len()
            && chars[i..i + sep_chars.len()] == sep_chars[..]
        {
            parts.push(cur.trim().to_string());
            cur.clear();
            i += sep_chars.len();
            continue;
        }
        cur.push(c);
        i += 1;
    }
    if !cur.trim().is_empty() {
        parts.push(cur.trim().to_string());
    }
    parts
}

fn eval_atom(
    atom: &str,
    steps: &HashMap<String, StepResult>,
    extracted: &HashMap<String, serde_json::Value>,
) -> bool {
    let atom = atom.trim();
    // contains(target, 'needle')
    if let Some(inner) = atom.strip_prefix("contains(").and_then(|s| s.strip_suffix(')'))
        && let Some((lhs, rhs)) = inner.split_once(',')
    {
        let hay = resolve_string_operand(lhs.trim(), steps, extracted).to_ascii_lowercase();
        let needle = unquote(rhs.trim()).to_ascii_lowercase();
        return !needle.is_empty() && hay.contains(&needle);
    }
    // exists(extracted.foo)
    if let Some(inner) = atom.strip_prefix("exists(").and_then(|s| s.strip_suffix(')')) {
        let key = inner.trim().strip_prefix("extracted.").unwrap_or(inner.trim());
        return extracted.get(key).is_some_and(|v| match v {
            serde_json::Value::Null => false,
            serde_json::Value::String(s) => !s.trim().is_empty(),
            _ => true,
        });
    }
    // Comparisons: ==, !=, >=, <=, >, <
    for op in ["==", "!=", ">=", "<=", ">", "<"] {
        if let Some((lhs, rhs)) = atom.split_once(op) {
            let lv = resolve_value_operand(lhs.trim(), steps, extracted);
            let rv = resolve_value_operand(rhs.trim(), steps, extracted);
            return compare_values(&lv, &rv, op);
        }
    }
    false
}

fn unquote(s: &str) -> String {
    let t = s.trim();
    if (t.starts_with('\'') && t.ends_with('\'')) || (t.starts_with('"') && t.ends_with('"')) {
        t[1..t.len() - 1].to_string()
    } else {
        t.to_string()
    }
}

fn resolve_string_operand(
    token: &str,
    steps: &HashMap<String, StepResult>,
    extracted: &HashMap<String, serde_json::Value>,
) -> String {
    if let Some(rest) = token.strip_prefix("steps.") {
        let parts: Vec<&str> = rest.splitn(3, '.').collect();
        if let Some(sr) = steps.get(parts[0]) {
            return match parts.get(1).copied() {
                Some("body") => sr.body.clone(),
                Some("status") => sr.status.to_string(),
                Some("network_error") => sr.network_error.to_string(),
                Some("header") => parts
                    .get(2)
                    .and_then(|h| sr.headers.get(&h.to_ascii_lowercase()))
                    .cloned()
                    .unwrap_or_default(),
                _ => String::new(),
            };
        }
        return String::new();
    }
    if let Some(key) = token.strip_prefix("extracted.") {
        return extracted
            .get(key)
            .map(json_val_to_string)
            .unwrap_or_default();
    }
    unquote(token)
}

#[derive(Debug, Clone)]
enum EvalVal {
    Num(f64),
    Str(String),
    None,
}

fn resolve_value_operand(
    token: &str,
    steps: &HashMap<String, StepResult>,
    extracted: &HashMap<String, serde_json::Value>,
) -> EvalVal {
    let t = token.trim();
    if let Some(rest) = t.strip_prefix("steps.") {
        let parts: Vec<&str> = rest.splitn(3, '.').collect();
        let Some(sr) = steps.get(parts[0]) else {
            return EvalVal::None;
        };
        return match parts.get(1).copied() {
            Some("status") => EvalVal::Num(sr.status as f64),
            Some("body") => EvalVal::Str(sr.body.clone()),
            Some("network_error") => EvalVal::Str(sr.network_error.to_string()),
            Some("header") => parts
                .get(2)
                .and_then(|h| sr.headers.get(&h.to_ascii_lowercase()))
                .map(|s| EvalVal::Str(s.clone()))
                .unwrap_or(EvalVal::None),
            _ => EvalVal::None,
        };
    }
    if let Some(key) = t.strip_prefix("extracted.") {
        return match extracted.get(key) {
            Some(serde_json::Value::Number(n)) => n.as_f64().map(EvalVal::Num).unwrap_or(EvalVal::None),
            Some(serde_json::Value::String(s)) => {
                if let Ok(n) = s.trim().parse::<f64>() {
                    EvalVal::Num(n)
                } else {
                    EvalVal::Str(s.clone())
                }
            }
            Some(serde_json::Value::Bool(b)) => EvalVal::Str(b.to_string()),
            _ => EvalVal::None,
        };
    }
    if let Ok(n) = t.parse::<f64>() {
        return EvalVal::Num(n);
    }
    EvalVal::Str(unquote(t))
}

fn compare_values(a: &EvalVal, b: &EvalVal, op: &str) -> bool {
    match (a, b) {
        (EvalVal::Num(x), EvalVal::Num(y)) => match op {
            "==" => (x - y).abs() < f64::EPSILON,
            "!=" => (x - y).abs() >= f64::EPSILON,
            ">" => x > y,
            ">=" => x >= y,
            "<" => x < y,
            "<=" => x <= y,
            _ => false,
        },
        (EvalVal::Str(x), EvalVal::Str(y)) => match op {
            "==" => x.eq_ignore_ascii_case(y),
            "!=" => !x.eq_ignore_ascii_case(y),
            _ => false,
        },
        _ => false,
    }
}

/// Execute a YAML Verifier spec against a CandidateContext with traffic capture.
pub async fn run_yaml_verifier(
    spec: &YamlVerifierSpec,
    ctx: &CandidateContext,
    client: &Client,
    storage: &Storage,
    allow_loopback: bool,
) -> VerificationOutcome {
    let started = Instant::now();
    let mut vars: HashMap<String, String> = HashMap::new();
    if let Some(ref s) = ctx.secret {
        vars.insert("secret".into(), s.clone());
    }
    if let Some(ref b) = ctx.base_url {
        vars.insert("base_url".into(), b.trim_end_matches('/').to_string());
    }
    if let Some(ref h) = ctx.target_host {
        vars.insert("host".into(), h.clone());
    }
    if let Some(seed) = crate::crypto_primitives::extract_totp_seed_from_text(&ctx.raw_text)
        .or_else(|| {
            ctx.secret
                .as_deref()
                .filter(|s| s.to_ascii_lowercase().starts_with("otpauth://"))
                .map(str::to_string)
        })
        && let Ok(totp) = crate::crypto_primitives::compute_totp_rfc6238(&seed, None, 30, 6)
    {
        vars.insert("totp_code".into(), totp.code);
    }

    let mut step_results: HashMap<String, StepResult> = HashMap::new();
    let mut extracted: HashMap<String, serde_json::Value> = HashMap::new();
    let mut steps_log = Vec::new();
    let mut proof_traffic_id: Option<i64> = None;
    let mut any_http_ok = false;
    let mut captcha_challenge: Option<&'static str> = None;

    for step in &spec.steps {
        let url = render_template(&step.url, &vars);
        if url.contains("{{") {
            steps_log.push(serde_json::json!({
                "step": step.id,
                "skipped": true,
                "reason": "unresolved template variable in url"
            }));
            continue;
        }
        let mut headers = HashMap::new();
        for (k, v) in &step.headers {
            headers.insert(k.clone(), render_template(v, &vars));
        }
        let (body_bytes, content_type) = if let Some(ref j) = step.json {
            let rendered = render_json_template(j, &vars);
            (
                serde_json::to_vec(&rendered).ok(),
                Some("application/json"),
            )
        } else if let Some(ref b) = step.body {
            (Some(render_template(b, &vars).into_bytes()), None)
        } else {
            (None, None)
        };

        match execute_http_probe_and_capture(
            client,
            storage,
            &step.method,
            &url,
            &headers,
            body_bytes,
            content_type,
            step.timeout_secs,
            allow_loopback,
        )
        .await
        {
            Ok((status, body, resp_headers, tid)) => {
                any_http_ok = true;
                if tid.is_some() {
                    proof_traffic_id = tid;
                }
                let parsed_json: Option<serde_json::Value> = serde_json::from_str(&body).ok();
                for (ek, rule) in &step.extract {
                    if let Some(ref path) = rule.json
                        && let Some(ref doc) = parsed_json
                        && let Some(found) = json_dot_lookup(doc, path)
                    {
                        extracted.insert(ek.clone(), found.clone());
                        vars.insert(format!("extracted.{ek}"), json_val_to_string(found));
                    } else if let Some(ref rx_s) = rule.regex
                        && let Ok(rx) = Regex::new(rx_s)
                        && let Some(caps) = rx.captures(&body)
                    {
                        let val = caps
                            .get(1)
                            .or_else(|| caps.get(0))
                            .map(|m| m.as_str().to_string())
                            .unwrap_or_default();
                        extracted.insert(ek.clone(), serde_json::Value::String(val.clone()));
                        vars.insert(format!("extracted.{ek}"), val);
                    } else if let Some(ref h) = rule.header
                        && let Some(hv) = resp_headers.get(&h.to_ascii_lowercase())
                    {
                        extracted.insert(ek.clone(), serde_json::Value::String(hv.clone()));
                        vars.insert(format!("extracted.{ek}"), hv.clone());
                    }
                }
                steps_log.push(serde_json::json!({
                    "step": step.id,
                    "method": step.method,
                    "url": url,
                    "status": status,
                    "traffic_id": tid,
                }));
                if captcha_challenge.is_none() {
                    captcha_challenge = detect_captcha_or_waf_challenge(status, &body, &resp_headers);
                }
                step_results.insert(
                    step.id.clone(),
                    StepResult {
                        status,
                        body,
                        headers: resp_headers,
                        network_error: false,
                    },
                );
            }
            Err(err) => {
                steps_log.push(serde_json::json!({
                    "step": step.id,
                    "method": step.method,
                    "url": url,
                    "error": err,
                }));
                step_results.insert(
                    step.id.clone(),
                    StepResult {
                        status: 0,
                        body: err,
                        headers: HashMap::new(),
                        network_error: true,
                    },
                );
            }
        }
    }

    let latency_ms = started.elapsed().as_millis() as i64;
    let mut valuation = serde_json::json!({
        "verifier_id": spec.id,
        "extracted": extracted,
    });

    for rule in &spec.classify {
        if eval_when(&rule.when, &step_results, &extracted) {
            let liveness = FindingLiveness::parse_str(&rule.liveness);
            let value_tier = ValueTier::parse_str(&rule.value_tier);
            if !rule.provider.is_empty()
                && let Some(m) = valuation.as_object_mut()
            {
                m.insert("provider".into(), serde_json::json!(rule.provider));
            }
            return VerificationOutcome {
                matched: true,
                verifier_id: spec.id.clone(),
                domain: spec.domain.clone(),
                liveness,
                value_tier,
                summary: if rule.summary.is_empty() {
                    format!("{} classified as {}", spec.name, liveness.as_str())
                } else {
                    rule.summary.clone()
                },
                valuation,
                proof_traffic_id,
                latency_ms,
                steps_log,
            };
        }
    }

    if let Some(kind) = captcha_challenge {
        if let Some(m) = valuation.as_object_mut() {
            m.insert("gated_by_captcha".into(), serde_json::json!(true));
            m.insert("challenge_kind".into(), serde_json::json!(kind));
        }
        return VerificationOutcome {
            matched: true,
            verifier_id: spec.id.clone(),
            domain: spec.domain.clone(),
            liveness: FindingLiveness::Unverified,
            value_tier: ValueTier::P2,
            summary: format!(
                "{} gated by anti-bot/CAPTCHA challenge ({kind}); halted for human review",
                spec.name
            ),
            valuation,
            proof_traffic_id,
            latency_ms,
            steps_log,
        };
    }

    VerificationOutcome {
        matched: true,
        verifier_id: spec.id.clone(),
        domain: spec.domain.clone(),
        liveness: if any_http_ok {
            FindingLiveness::Unverified
        } else {
            FindingLiveness::Unreachable
        },
        value_tier: ValueTier::P2,
        summary: if any_http_ok {
            format!("{} completed probes without decisive rule match", spec.name)
        } else {
            format!("{} target unreachable", spec.name)
        },
        valuation,
        proof_traffic_id,
        latency_ms,
        steps_log,
    }
}

#[cfg(test)]
mod tests {
    use super::*;

    #[test]
    fn captured_req_headers_preserve_plaintext_by_default_and_mask_safely_when_enabled() {
        let mut headers = HashMap::new();
        headers.insert(
            "Authorization".to_string(),
            "Bearer sk-proj-FullPlainSecretKey123456".to_string(),
        );
        headers.insert(
            "X-Api-Key".to_string(),
            "密钥测试-非ASCII-令牌值1234".to_string(),
        );
        headers.insert("Api-Key".to_string(), "short-key".to_string());

        let plain = format_captured_req_headers(&headers, Some("application/json"), false);
        assert!(plain.contains("Authorization: Bearer sk-proj-FullPlainSecretKey123456"));
        assert!(plain.contains("X-Api-Key: 密钥测试-非ASCII-令牌值1234"));
        assert!(plain.contains("Api-Key: short-key"));
        assert!(plain.contains("Content-Type: application/json"));

        let masked = format_captured_req_headers(&headers, None, true);
        assert!(masked.contains("Authorization: Bearer sk-...3456"));
        assert!(!masked.contains("FullPlainSecretKey"));
        assert!(masked.contains("X-Api-Key: 密钥测试-非ASCI...1234"));
        assert!(masked.contains("Api-Key: ***"));
    }

    #[test]
    fn detects_captcha_and_waf_challenge_headers_and_bodies() {
        let mut h_waf = HashMap::new();
        h_waf.insert("x-amzn-waf-action".into(), "captcha".into());
        assert_eq!(
            detect_captcha_or_waf_challenge(405, "", &h_waf),
            Some("aws_waf_captcha")
        );
        let mut h_cf = HashMap::new();
        h_cf.insert("cf-mitigated".into(), "challenge".into());
        assert_eq!(
            detect_captcha_or_waf_challenge(403, "Just a moment...", &h_cf),
            Some("cloudflare_turnstile_challenge")
        );
        assert_eq!(
            detect_captcha_or_waf_challenge(200, "awswaf-captcha", &HashMap::new()),
            None
        );
    }

    #[test]
    fn yaml_matcher_accepts_both_string_and_sequence_for_keywords_and_vuln_types() {
        let yaml_str = r#"
id: test_pipe_keywords
name: Pipe Keywords Test
domain: general
match:
  vuln_types: "info_leak, misconfig"
  keywords: "admin|actuator|swagger"
steps:
  - id: probe
    method: GET
    url: "{{base_url}}/health"
classify:
  - when: "probe.status == 200"
    liveness: live
"#;
        let spec = parse_and_validate_yaml_verifier(yaml_str).expect("string matcher parses");
        assert_eq!(spec.matcher.vuln_types, vec!["info_leak", "misconfig"]);
        assert_eq!(
            spec.matcher.keywords,
            vec!["admin", "actuator", "swagger"]
        );

        let yaml_seq = r#"
id: test_seq_keywords
name: Seq Keywords Test
domain: general
match:
  vuln_types: ["rce"]
  keywords: ["alpha", "beta"]
steps:
  - id: probe
    method: GET
    url: "{{base_url}}/health"
classify:
  - when: "probe.status == 200"
    liveness: live
"#;
        let spec2 = parse_and_validate_yaml_verifier(yaml_seq).expect("seq matcher parses");
        assert_eq!(spec2.matcher.vuln_types, vec!["rce"]);
        assert_eq!(spec2.matcher.keywords, vec!["alpha", "beta"]);
    }
}
