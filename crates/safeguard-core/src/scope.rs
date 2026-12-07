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
                    let dom = normalize_host(val);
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
                16 if !self.v6_cidrs.is_empty() => {
                    let arr: [u8; 16] = bytes.try_into().ok()?;
                    let ip_u128 = u128::from_be_bytes(arr);
                    for &(net, mask, _, cid) in &self.v6_cidrs {
                        if (ip_u128 & mask) == net {
                            return Some(cid);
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
                "url" => idx.urls.push((pat.to_ascii_lowercase(), rule_idx)),
                "ip" | "cidr" => {
                    if let Some((net, mask, _)) = parse_v4_cidr(pat) {
                        idx.v4_cidrs.push((net, mask, rule_idx));
                    } else if let Some((net, mask, _)) = parse_v6_cidr(pat) {
                        idx.v6_cidrs.push((net, mask, rule_idx));
                    }
                }
                _ => {
                    let dom = normalize_host(pat);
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

    pub fn check_target(&self, host: &str, url: Option<&str>) -> Option<&AssetBlockRule> {
        if self.rules.is_empty() {
            return None;
        }
        if let Some(u) = url
            && !self.urls.is_empty()
        {
            let ul = u.trim().to_ascii_lowercase();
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
        if let Some(bytes) = parse_ip_bytes(&h) {
            match bytes.len() {
                4 if !self.v4_cidrs.is_empty() => {
                    let ip_u32 = u32::from_be_bytes([bytes[0], bytes[1], bytes[2], bytes[3]]);
                    for &(net, mask, idx) in &self.v4_cidrs {
                        if (ip_u32 & mask) == net {
                            return self.rules.get(idx);
                        }
                    }
                }
                16 if !self.v6_cidrs.is_empty() => {
                    if let Ok(arr) = <[u8; 16]>::try_from(bytes.as_slice()) {
                        let ip_u128 = u128::from_be_bytes(arr);
                        for &(net, mask, idx) in &self.v6_cidrs {
                            if (ip_u128 & mask) == net {
                                return self.rules.get(idx);
                            }
                        }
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
            let lower = text.to_ascii_lowercase();
            for (pat, idx) in &self.urls {
                if lower.contains(pat) {
                    return self.rules.get(*idx);
                }
            }
        }
        for tok in text.split(|c: char| {
            c.is_whitespace() || matches!(c, '"' | '\'' | ',' | ';' | '(' | ')' | '{' | '}' | '<' | '>')
        }) {
            if tok.is_empty() {
                continue;
            }
            if let Some(after_scheme) = tok
                .strip_prefix("http://")
                .or_else(|| tok.strip_prefix("https://"))
            {
                let host_part = after_scheme.split(['/', '?', '#']).next().unwrap_or("");
                if let Some(r) = self.check_target(host_part, Some(tok)) {
                    return Some(r);
                }
            } else {
                let candidate = tok.split(['/', '?', '#']).next().unwrap_or(tok);
                if let Some(r) = self.check_target(candidate, None) {
                    return Some(r);
                }
            }
        }
        None
    }
}

fn strip_host_port(raw: &str) -> String {
    let t = raw.trim();
    if let Some(rest) = t.strip_prefix('[') {
        let host = rest.split(']').next().unwrap_or(rest);
        return normalize_host(host);
    }
    if t.matches(':').count() == 1
        && let Some((host, port)) = t.rsplit_once(':')
        && port.chars().all(|c| c.is_ascii_digit())
    {
        return normalize_host(host);
    }
    normalize_host(t)
}
