use std::collections::HashMap;
use std::net::{IpAddr, Ipv4Addr, Ipv6Addr};

use serde::{Deserialize, Serialize};

use crate::asset::{CompanyScope, ScopeKind, normalize_host, parse_ip_bytes};

/// Lock-free in-memory index for O(1)/O(labels) asset-to-company attribution.
///
/// Replaces the Go backend's global database write lock + PostgreSQL GIST `try_inet`
/// subquery, eliminating contention during bulk asset ingestion.
#[derive(Debug, Clone, Default)]
pub struct ScopeIndex {
    domains: HashMap<String, i64>,
    v4_cidrs: Vec<(u32, u32, u8, i64)>,
    v6_cidrs: Vec<(u128, u128, u8, i64)>,
    icps: HashMap<String, i64>,
    keywords: Vec<(String, i64)>,
}

impl ScopeIndex {
    pub fn build(scopes: &[CompanyScope]) -> Self {
        let mut idx = Self::default();
        for s in scopes {
            let val = s.value.trim();
            if val.is_empty() {
                continue;
            }
            match s.kind {
                ScopeKind::Domain => {
                    let dom = normalize_domain_pattern(val);
                    if !dom.is_empty() {
                        idx.domains.entry(dom).or_insert(s.company_id);
                    }
                }
                ScopeKind::Ip | ScopeKind::Cidr => {
                    if let Some((net_v4, mask_v4, prefix)) = parse_v4_cidr(val) {
                        idx.v4_cidrs.push((net_v4, mask_v4, prefix, s.company_id));
                    } else if let Some((net_v6, mask_v6, prefix)) = parse_v6_cidr(val) {
                        idx.v6_cidrs.push((net_v6, mask_v6, prefix, s.company_id));
                    }
                }
                ScopeKind::Icp => {
                    idx.icps
                        .entry(val.to_ascii_lowercase())
                        .or_insert(s.company_id);
                }
                ScopeKind::Keyword => {
                    idx.keywords.push((val.to_ascii_lowercase(), s.company_id));
                }
            }
        }
        // Most specific CIDR prefix wins; tie-break by smaller company_id for determinism.
        idx.v4_cidrs
            .sort_by(|a, b| b.2.cmp(&a.2).then_with(|| a.3.cmp(&b.3)));
        idx.v6_cidrs
            .sort_by(|a, b| b.2.cmp(&a.2).then_with(|| a.3.cmp(&b.3)));
        idx
    }

    /// Resolve a company ID from host, IP bytes (4 or 16), ICP, or title.
    pub fn resolve(
        &self,
        host: &str,
        ip_bytes: Option<&[u8]>,
        icp: &str,
        title: &str,
    ) -> Option<i64> {
        // 1. Exact or parent-domain match
        let h = normalize_host(host);
        if !h.is_empty() && !self.domains.is_empty() {
            let mut cur: &str = &h;
            loop {
                if let Some(&cid) = self.domains.get(cur) {
                    return Some(cid);
                }
                match cur.find('.') {
                    Some(pos) => cur = &cur[pos + 1..],
                    None => break,
                }
            }
        }

        // 2. IPv4 / IPv6 longest-prefix CIDR match
        if let Some(bytes) = ip_bytes {
            match bytes.len() {
                4 if !self.v4_cidrs.is_empty() => {
                    let ip_u32 = u32::from_be_bytes([bytes[0], bytes[1], bytes[2], bytes[3]]);
                    for &(net, mask, _, cid) in &self.v4_cidrs {
                        if (ip_u32 & mask) == net {
                            return Some(cid);
                        }
                    }
                }
                16 => {
                    let arr: [u8; 16] = bytes.try_into().ok()?;
                    let v6 = Ipv6Addr::from(arr);
                    if let Some(v4) = v6.to_ipv4_mapped()
                        && !self.v4_cidrs.is_empty()
                    {
                        let ip_u32 = u32::from(v4);
                        for &(net, mask, _, cid) in &self.v4_cidrs {
                            if (ip_u32 & mask) == net {
                                return Some(cid);
                            }
                        }
                    }
                    if !self.v6_cidrs.is_empty() {
                        let ip_u128 = u128::from_be_bytes(arr);
                        for &(net, mask, _, cid) in &self.v6_cidrs {
                            if (ip_u128 & mask) == net {
                                return Some(cid);
                            }
                        }
                    }
                }
                _ => {}
            }
        }

        // 3. Exact ICP filing match
        let icp_norm = icp.trim().to_ascii_lowercase();
        if !icp_norm.is_empty()
            && let Some(&cid) = self.icps.get(&icp_norm)
        {
            return Some(cid);
        }

        // 4. Keyword match against host or title
        if !self.keywords.is_empty() {
            let t_norm = title.to_ascii_lowercase();
            for (kw, cid) in &self.keywords {
                if (!h.is_empty() && h.contains(kw)) || (!t_norm.is_empty() && t_norm.contains(kw))
                {
                    return Some(*cid);
                }
            }
        }

        None
    }
}

fn parse_v4_cidr(raw: &str) -> Option<(u32, u32, u8)> {
    if let Some((ip_s, pfx_s)) = raw.split_once('/') {
        let ip: Ipv4Addr = ip_s.trim().parse().ok()?;
        let pfx: u8 = pfx_s.trim().parse().ok()?;
        if pfx > 32 {
            return None;
        }
        let mask = if pfx == 0 {
            0
        } else {
            !0u32 << (32 - pfx)
        };
        let net = u32::from(ip) & mask;
        Some((net, mask, pfx))
    } else if let Ok(IpAddr::V4(ip)) = raw.trim().parse::<IpAddr>() {
        Some((u32::from(ip), !0u32, 32))
    } else {
        None
    }
}

fn parse_v6_cidr(raw: &str) -> Option<(u128, u128, u8)> {
    if let Some((ip_s, pfx_s)) = raw.split_once('/') {
        let ip: Ipv6Addr = ip_s.trim().parse().ok()?;
        let pfx: u8 = pfx_s.trim().parse().ok()?;
        if pfx > 128 {
            return None;
        }
        let mask = if pfx == 0 {
            0
        } else {
            !0u128 << (128 - pfx)
        };
        let net = u128::from(ip) & mask;
        Some((net, mask, pfx))
    } else if let Ok(IpAddr::V6(ip)) = raw.trim().parse::<IpAddr>() {
        Some((u128::from(ip), !0u128, 128))
    } else {
        None
    }
}

#[cfg(test)]
mod tests {
    use super::*;
    use crate::asset::parse_ip_bytes;

    #[test]
    fn scope_index_resolves_domain_and_most_specific_cidr() {
        let idx = ScopeIndex::build(&[
            CompanyScope {
                id: 1,
                company_id: 10,
                kind: ScopeKind::Domain,
                value: "corp.example.com".into(),
            },
            CompanyScope {
                id: 2,
                company_id: 20,
                kind: ScopeKind::Cidr,
                value: "10.0.0.0/8".into(),
            },
            CompanyScope {
                id: 3,
                company_id: 30,
                kind: ScopeKind::Cidr,
                value: "10.10.1.0/24".into(),
            },
            CompanyScope {
                id: 4,
                company_id: 40,
                kind: ScopeKind::Icp,
                value: "京ICP备123456号".into(),
            },
            CompanyScope {
                id: 5,
                company_id: 50,
                kind: ScopeKind::Keyword,
                value: "internal-billing".into(),
            },
        ]);

        assert_eq!(idx.resolve("a.b.corp.example.com", None, "", ""), Some(10));
        assert_eq!(idx.resolve("other.example.com", None, "", ""), None);

        let ip_broad = parse_ip_bytes("10.2.3.4").unwrap();
        assert_eq!(idx.resolve("", Some(&ip_broad), "", ""), Some(20));

        let ip_narrow = parse_ip_bytes("10.10.1.99").unwrap();
        assert_eq!(idx.resolve("", Some(&ip_narrow), "", ""), Some(30));

        assert_eq!(idx.resolve("", None, "京ICP备123456号", ""), Some(40));
        assert_eq!(
            idx.resolve("", None, "", "Admin Internal-Billing Portal"),
            Some(50)
        );
    }

    #[test]
    fn blacklist_index_matches_domains_cidrs_urls_and_scans_text() {
        let idx = AssetBlacklistIndex::build(&[
            AssetBlockRule {
                id: 1,
                name: "no-prod".into(),
                enabled: true,
                kind: "domain".into(),
                pattern: "prod.corp.local".into(),
                reason: "production environment".into(),
                updated_at: 0,
            },
            AssetBlockRule {
                id: 2,
                name: "no-rfc1918".into(),
                enabled: true,
                kind: "cidr".into(),
                pattern: "10.20.0.0/16".into(),
                reason: "core network".into(),
                updated_at: 0,
            },
            AssetBlockRule {
                id: 3,
                name: "no-admin-url".into(),
                enabled: true,
                kind: "url".into(),
                pattern: "https://auth.example.com/internal".into(),
                reason: "sso admin".into(),
                updated_at: 0,
            },
            AssetBlockRule {
                id: 4,
                name: "disabled".into(),
                enabled: false,
                kind: "domain".into(),
                pattern: "allowed.corp.local".into(),
                reason: "disabled rule".into(),
                updated_at: 0,
            },
        ]);

        assert_eq!(idx.check_target("api.prod.corp.local", None).map(|r| r.id), Some(1));
        assert_eq!(idx.check_target("10.20.5.9", None).map(|r| r.id), Some(2));
        assert_eq!(
            idx.check_target("auth.example.com", Some("https://auth.example.com/internal/reset"))
                .map(|r| r.id),
            Some(3)
        );
        assert!(idx.check_target("allowed.corp.local", None).is_none());

        assert_eq!(
            idx.scan_text(r#"{"command":"curl -sk https://db.prod.corp.local:8443/v1"}"#)
                .map(|r| r.id),
            Some(1)
        );
        assert_eq!(
            idx.scan_text(r#"{"command":"nmap -sV 10.20.99.1"}"#).map(|r| r.id),
            Some(2)
        );
        assert!(idx.scan_text(r#"{"command":"curl https://safe.example.com"}"#).is_none());
    }
}

#[derive(Debug, Clone, Serialize, Deserialize)]
pub struct AssetBlockRule {
    pub id: i64,
    pub name: String,
    pub enabled: bool,
    pub kind: String,
    pub pattern: String,
    pub reason: String,
    pub updated_at: i64,
}

#[derive(Debug, Clone, Default)]
pub struct AssetBlacklistIndex {
    domains: HashMap<String, usize>,
    v4_cidrs: Vec<(u32, u32, usize)>,
    v6_cidrs: Vec<(u128, u128, usize)>,
    urls: Vec<(String, usize)>,
    rules: Vec<AssetBlockRule>,
}

impl AssetBlacklistIndex {
    pub fn build(input: &[AssetBlockRule]) -> Self {
        let mut idx = Self::default();
        for rule in input {
            if !rule.enabled {
                continue;
            }
            let pat = rule.pattern.trim();
            if pat.is_empty() {
                continue;
            }
            let rule_idx = idx.rules.len();
            idx.rules.push(rule.clone());
            match rule.kind.trim().to_ascii_lowercase().as_str() {
                "url" => idx.urls.push((normalize_url_for_match(pat), rule_idx)),
                "ip" | "cidr" => {
                    if let Some((net, mask, _)) = parse_v4_cidr(pat) {
                        idx.v4_cidrs.push((net, mask, rule_idx));
                    } else if let Some((net, mask, _)) = parse_v6_cidr(pat) {
                        idx.v6_cidrs.push((net, mask, rule_idx));
                    } else if let Some(ip) = parse_ip_flexible(pat) {
                        match ip {
                            IpAddr::V4(v4) => idx.v4_cidrs.push((u32::from(v4), !0u32, rule_idx)),
                            IpAddr::V6(v6) => {
                                if let Some(v4) = v6.to_ipv4_mapped() {
                                    idx.v4_cidrs.push((u32::from(v4), !0u32, rule_idx));
                                } else {
                                    idx.v6_cidrs.push((u128::from(v6), !0u128, rule_idx));
                                }
                            }
                        }
                    }
                }
                _ => {
                    let dom = normalize_domain_pattern(pat);
                    if !dom.is_empty() {
                        idx.domains.entry(dom).or_insert(rule_idx);
                    }
                }
            }
        }
        idx
    }

    pub fn is_empty(&self) -> bool {
        self.rules.is_empty()
    }

    pub fn len(&self) -> usize {
        self.rules.len()
    }

    pub fn check_ip(&self, ip: IpAddr) -> Option<&AssetBlockRule> {
        if self.rules.is_empty() {
            return None;
        }
        match ip {
            IpAddr::V4(v4) => {
                let ip_u32 = u32::from(v4);
                for &(net, mask, idx) in &self.v4_cidrs {
                    if (ip_u32 & mask) == net {
                        return self.rules.get(idx);
                    }
                }
            }
            IpAddr::V6(v6) => {
                if let Some(v4) = v6.to_ipv4_mapped() {
                    let ip_u32 = u32::from(v4);
                    for &(net, mask, idx) in &self.v4_cidrs {
                        if (ip_u32 & mask) == net {
                            return self.rules.get(idx);
                        }
                    }
                }
                let ip_u128 = u128::from(v6);
                for &(net, mask, idx) in &self.v6_cidrs {
                    if (ip_u128 & mask) == net {
                        return self.rules.get(idx);
                    }
                }
            }
        }
        None
    }

    pub fn check_host_and_ips(
        &self,
        host: &str,
        ips: &[IpAddr],
        url: Option<&str>,
    ) -> Option<&AssetBlockRule> {
        if let Some(hit) = self.check_target(host, url) {
            return Some(hit);
        }
        for &ip in ips {
            if let Some(hit) = self.check_ip(ip) {
                return Some(hit);
            }
        }
        None
    }

    pub fn check_target(&self, host: &str, url: Option<&str>) -> Option<&AssetBlockRule> {
        if self.rules.is_empty() {
            return None;
        }
        if let Some(u) = url
            && !self.urls.is_empty()
        {
            let ul = normalize_url_for_match(u);
            for (pat, idx) in &self.urls {
                if ul.contains(pat) {
                    return self.rules.get(*idx);
                }
            }
        }
        let h = strip_host_port(host);
        if h.is_empty() {
            return None;
        }
        if !self.domains.is_empty() {
            let mut cur: &str = &h;
            loop {
                if let Some(&idx) = self.domains.get(cur) {
                    return self.rules.get(idx);
                }
                match cur.find('.') {
                    Some(pos) => cur = &cur[pos + 1..],
                    None => break,
                }
            }
        }
        if let Some(ip) = parse_ip_flexible(&h) {
            return self.check_ip(ip);
        }
        if let Some(bytes) = parse_ip_bytes(&h) {
            match bytes.len() {
                4 => {
                    let ip = IpAddr::V4(Ipv4Addr::new(bytes[0], bytes[1], bytes[2], bytes[3]));
                    return self.check_ip(ip);
                }
                16 => {
                    if let Ok(arr) = <[u8; 16]>::try_from(bytes.as_slice()) {
                        return self.check_ip(IpAddr::V6(Ipv6Addr::from(arr)));
                    }
                }
                _ => {}
            }
        }
        None
    }

    pub fn scan_text(&self, text: &str) -> Option<&AssetBlockRule> {
        if self.rules.is_empty() || text.is_empty() {
            return None;
        }
        if !self.urls.is_empty() {
            let lower = normalize_url_for_match(text);
            for (pat, idx) in &self.urls {
                if lower.contains(pat) {
                    return self.rules.get(*idx);
                }
            }
        }
        for tok in text.split(|c: char| {
            c.is_whitespace()
                || matches!(
                    c,
                    '"' | '\'' | ',' | ';' | '(' | ')' | '{' | '}' | '<' | '>' | '=' | '|' | '`'
                )
        }) {
            let tok = tok.trim();
            if tok.is_empty() {
                continue;
            }
            // Handle any case-insensitive scheme://authority/path (http, https, ftp, ssh, tcp, ws, etc.)
            if let Some(pos) = tok.find("://") {
                let after_scheme = &tok[pos + 3..];
                let authority = after_scheme.split(['/', '?', '#']).next().unwrap_or("");
                if let Some(r) = self.check_target(authority, Some(tok)) {
                    return Some(r);
                }
                continue;
            }
            let candidate = tok.split(['/', '?', '#']).next().unwrap_or(tok);
            if let Some(r) = self.check_target(candidate, None) {
                return Some(r);
            }
            // Handle flag-glued values like --connect-to=a:b:host:port or host:port inside colon-delimited tokens
            if candidate.contains(':') && !candidate.starts_with('[') && candidate.matches(':').count() >= 2 {
                for seg in candidate.split(':') {
                    if !seg.is_empty()
                        && let Some(r) = self.check_target(seg, None)
                    {
                        return Some(r);
                    }
                }
            }
        }
        None
    }
}

/// Execution-time allowlist index built from `task_scopes`.
/// When empty, no scope restriction is enforced; when non-empty, outbound targets must match.
#[derive(Debug, Clone, Default)]
pub struct TaskScopeIndex {
    domains: HashMap<String, ()>,
    v4_cidrs: Vec<(u32, u32)>,
    v6_cidrs: Vec<(u128, u128)>,
    rule_count: usize,
}

impl TaskScopeIndex {
    pub fn build(scopes: &[(String, String)], extra_hosts: &[String]) -> Self {
        let mut idx = Self::default();
        for (kind, raw) in scopes {
            let val = raw.trim();
            if val.is_empty() {
                continue;
            }
            match kind.trim().to_ascii_lowercase().as_str() {
                "domain" => {
                    let dom = normalize_domain_pattern(val);
                    if !dom.is_empty() {
                        idx.domains.insert(dom, ());
                        idx.rule_count += 1;
                    }
                }
                "ip" | "cidr" => {
                    if let Some((net, mask, _)) = parse_v4_cidr(val) {
                        idx.v4_cidrs.push((net, mask));
                        idx.rule_count += 1;
                    } else if let Some((net, mask, _)) = parse_v6_cidr(val) {
                        idx.v6_cidrs.push((net, mask));
                        idx.rule_count += 1;
                    } else if let Some(ip) = parse_ip_flexible(val) {
                        match ip {
                            IpAddr::V4(v4) => {
                                idx.v4_cidrs.push((u32::from(v4), !0u32));
                                idx.rule_count += 1;
                            }
                            IpAddr::V6(v6) => {
                                if let Some(v4) = v6.to_ipv4_mapped() {
                                    idx.v4_cidrs.push((u32::from(v4), !0u32));
                                } else {
                                    idx.v6_cidrs.push((u128::from(v6), !0u128));
                                }
                                idx.rule_count += 1;
                            }
                        }
                    }
                }
                _ => {}
            }
        }
        for host in extra_hosts {
            let h = strip_host_port(host);
            if h.is_empty() {
                continue;
            }
            if let Some(ip) = parse_ip_flexible(&h) {
                match ip {
                    IpAddr::V4(v4) => {
                        idx.v4_cidrs.push((u32::from(v4), !0u32));
                        idx.rule_count += 1;
                    }
                    IpAddr::V6(v6) => {
                        if let Some(v4) = v6.to_ipv4_mapped() {
                            idx.v4_cidrs.push((u32::from(v4), !0u32));
                        } else {
                            idx.v6_cidrs.push((u128::from(v6), !0u128));
                        }
                        idx.rule_count += 1;
                    }
                }
            } else {
                idx.domains.insert(h, ());
                idx.rule_count += 1;
            }
        }
        idx
    }

    pub fn is_empty(&self) -> bool {
        self.rule_count == 0
    }

    pub fn is_allowed(&self, host: &str, resolved_ips: &[IpAddr]) -> bool {
        if self.is_empty() {
            return true;
        }
        let h = strip_host_port(host);
        if !h.is_empty() && !self.domains.is_empty() {
            let mut cur: &str = &h;
            loop {
                if self.domains.contains_key(cur) {
                    return true;
                }
                match cur.find('.') {
                    Some(pos) => cur = &cur[pos + 1..],
                    None => break,
                }
            }
        }
        if let Some(ip) = parse_ip_flexible(&h)
            && self.ip_allowed(ip)
        {
            return true;
        }
        resolved_ips.iter().any(|&ip| self.ip_allowed(ip))
    }

    fn ip_allowed(&self, ip: IpAddr) -> bool {
        match ip {
            IpAddr::V4(v4) => {
                let u = u32::from(v4);
                self.v4_cidrs.iter().any(|&(net, mask)| (u & mask) == net)
            }
            IpAddr::V6(v6) => {
                if let Some(v4) = v6.to_ipv4_mapped() {
                    let u = u32::from(v4);
                    if self.v4_cidrs.iter().any(|&(net, mask)| (u & mask) == net) {
                        return true;
                    }
                }
                let u = u128::from(v6);
                self.v6_cidrs.iter().any(|&(net, mask)| (u & mask) == net)
            }
        }
    }
}

fn normalize_domain_pattern(raw: &str) -> String {
    let mut s = raw.trim();
    if let Some(pos) = s.find("://") {
        s = &s[pos + 3..];
    }
    s = s.split(['/', '?', '#']).next().unwrap_or(s);
    if let Some((_, after_at)) = s.rsplit_once('@') {
        s = after_at;
    }
    s = s.trim_start_matches("*.").trim_start_matches('.');
    strip_host_port(s)
}

fn normalize_url_for_match(raw: &str) -> String {
    let decoded = percent_decode_ascii(raw.trim());
    let lower = decoded.to_ascii_lowercase();
    // Collapse default ports :80 / :443 after host and collapse repeated slashes in path
    let (prefix, rest) = if let Some(r) = lower.strip_prefix("https://") {
        ("https://", r)
    } else if let Some(r) = lower.strip_prefix("http://") {
        ("http://", r)
    } else {
        return lower;
    };
    let (auth, path) = match rest.find('/') {
        Some(pos) => (&rest[..pos], &rest[pos..]),
        None => (rest, ""),
    };
    let auth_clean = if let Some((_, after_at)) = auth.rsplit_once('@') {
        after_at
    } else {
        auth
    };
    let auth_clean = if prefix == "https://" {
        auth_clean.strip_suffix(":443").unwrap_or(auth_clean)
    } else {
        auth_clean.strip_suffix(":80").unwrap_or(auth_clean)
    };
    let mut collapsed_path = String::with_capacity(path.len());
    let mut prev_slash = false;
    for ch in path.chars() {
        if ch == '/' {
            if !prev_slash {
                collapsed_path.push(ch);
            }
            prev_slash = true;
        } else {
            prev_slash = false;
            collapsed_path.push(ch);
        }
    }
    format!("{prefix}{auth_clean}{collapsed_path}")
}

fn percent_decode_ascii(s: &str) -> String {
    let bytes = s.as_bytes();
    let mut out = Vec::with_capacity(bytes.len());
    let mut i = 0;
    while i < bytes.len() {
        if bytes[i] == b'%'
            && i + 2 < bytes.len()
            && let (Some(hi), Some(lo)) = (hex_val(bytes[i + 1]), hex_val(bytes[i + 2]))
        {
            out.push((hi << 4) | lo);
            i += 3;
            continue;
        }
        out.push(bytes[i]);
        i += 1;
    }
    String::from_utf8_lossy(&out).into_owned()
}

fn hex_val(b: u8) -> Option<u8> {
    match b {
        b'0'..=b'9' => Some(b - b'0'),
        b'a'..=b'f' => Some(b - b'a' + 10),
        b'A'..=b'F' => Some(b - b'A' + 10),
        _ => None,
    }
}

/// Parse standard IPv4/IPv6 as well as alternate IPv4 encodings (decimal, hex, octal, shorthand)
/// accepted by libc `getaddrinfo` / `curl` / `ping`.
pub fn parse_ip_flexible(raw: &str) -> Option<IpAddr> {
    let h = normalize_host(raw);
    if h.is_empty() {
        return None;
    }
    if let Ok(ip) = h.parse::<IpAddr>() {
        return Some(ip);
    }
    // Single-part integer or hex IPv4 (e.g. 2130706433, 0x7f000001, 017700000001)
    if !h.contains('.') && !h.contains(':') {
        let v = parse_c_u32(&h)?;
        // Reject tiny bare integers like "80" or "443" unless prefixed with 0x/0 (so ports aren't treated as 0.0.0.80)
        if !h.starts_with("0x") && !h.starts_with("0X") && !h.starts_with('0') && v < (1 << 24) {
            return None;
        }
        return Some(IpAddr::V4(Ipv4Addr::from(v)));
    }
    if h.contains(':') {
        return None;
    }
    let parts: Vec<&str> = h.split('.').collect();
    if !(2..=4).contains(&parts.len()) {
        return None;
    }
    let mut vals = Vec::with_capacity(parts.len());
    for part in &parts {
        vals.push(parse_c_u32(part)?);
    }
    let ip_u32 = match vals.as_slice() {
        [a, b] if *a <= 0xff && *b <= 0xff_ffff => (*a << 24) | *b,
        [a, b, c] if *a <= 0xff && *b <= 0xff && *c <= 0xffff => (*a << 24) | (*b << 16) | *c,
        [a, b, c, d] if *a <= 0xff && *b <= 0xff && *c <= 0xff && *d <= 0xff => {
            (*a << 24) | (*b << 16) | (*c << 8) | *d
        }
        _ => return None,
    };
    Some(IpAddr::V4(Ipv4Addr::from(ip_u32)))
}

fn parse_c_u32(s: &str) -> Option<u32> {
    if s.is_empty() {
        return None;
    }
    if let Some(hex) = s.strip_prefix("0x").or_else(|| s.strip_prefix("0X")) {
        if hex.is_empty() {
            return None;
        }
        u32::from_str_radix(hex, 16).ok()
    } else if s.len() > 1 && s.starts_with('0') {
        u32::from_str_radix(s, 8).ok()
    } else {
        s.parse::<u32>().ok()
    }
}

pub fn strip_host_port(raw: &str) -> String {
    let mut t = raw.trim();
    if let Some((_, after_at)) = t.rsplit_once('@') {
        t = after_at;
    }
    if let Some(rest) = t.strip_prefix('[') {
        let host = rest.split(']').next().unwrap_or(rest);
        return normalize_host(host);
    }
    if t.matches(':').count() == 1
        && let Some((host, port)) = t.rsplit_once(':')
        && !port.is_empty()
        && port.chars().all(|c| c.is_ascii_digit())
    {
        return normalize_host(host);
    }
    normalize_host(t)
}

#[cfg(test)]
mod security_tests {
    use super::*;
    use crate::asset::normalize_service_parts;
    use std::net::{IpAddr, Ipv4Addr};

    #[test]
    fn blacklist_blocks_obfuscated_schemes_userinfo_ips_and_urls() {
        let idx = AssetBlacklistIndex::build(&[
            AssetBlockRule {
                id: 1,
                name: "gov".into(),
                enabled: true,
                kind: "domain".into(),
                pattern: "*.gov.cn".into(),
                reason: "forbidden".into(),
                updated_at: 0,
            },
            AssetBlockRule {
                id: 2,
                name: "corp-net".into(),
                enabled: true,
                kind: "cidr".into(),
                pattern: "10.20.0.0/16".into(),
                reason: "internal".into(),
                updated_at: 0,
            },
            AssetBlockRule {
                id: 3,
                name: "loopback".into(),
                enabled: true,
                kind: "ip".into(),
                pattern: "127.0.0.1".into(),
                reason: "local".into(),
                updated_at: 0,
            },
            AssetBlockRule {
                id: 4,
                name: "pay".into(),
                enabled: true,
                kind: "url".into(),
                pattern: "https://admin.example.com/pay".into(),
                reason: "billing".into(),
                updated_at: 0,
            },
        ]);

        assert!(idx.scan_text("curl HTTPS://api.gov.cn/v1").is_some());
        assert!(idx.scan_text("curl http://evil:pass@sub.gov.cn/x").is_some());
        assert!(idx.scan_text("tool --url=https://sub.gov.cn").is_some());
        assert!(idx.check_target("[::ffff:10.20.1.5]", None).is_some());
        assert!(idx.check_target("2130706433", None).is_some()); // decimal 127.0.0.1
        assert!(idx.check_target("0x7f000001", None).is_some()); // hex 127.0.0.1
        assert!(
            idx.check_target(
                "admin.example.com",
                Some("https://admin.example.com:443//pay/%61pi")
            )
            .is_some()
        );
        assert!(idx.check_target("allowed.example.org", None).is_none());
    }

    #[test]
    fn task_scope_index_enforces_domains_cidrs_and_mapped_ipv6() {
        let scopes = vec![
            ("domain".into(), "*.target.example".into()),
            ("cidr".into(), "192.0.2.0/24".into()),
        ];
        let idx = TaskScopeIndex::build(&scopes, &[]);
        assert!(!idx.is_empty());
        assert!(idx.is_allowed("api.target.example", &[]));
        assert!(idx.is_allowed(
            "unrelated.test",
            &[IpAddr::V6(Ipv4Addr::new(192, 0, 2, 10).to_ipv6_mapped())]
        ));
        assert!(!idx.is_allowed(
            "evil.other.com",
            &[IpAddr::V4(Ipv4Addr::new(198, 51, 100, 1))]
        ));
    }

    #[test]
    fn https_endpoint_defaults_to_443_and_preserves_path_case() {
        let (proto, host, port, path) = normalize_service_parts(
            "http",
            "https://user:pass@API.Example.com/v1/CaseSensitive?a=1#frag",
            0,
            "",
        );
        assert_eq!(proto, "https");
        assert_eq!(host, "api.example.com");
        assert_eq!(port, 443);
        assert_eq!(path, "/v1/CaseSensitive?a=1");
    }
}
