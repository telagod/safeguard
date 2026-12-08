use std::net::{IpAddr, SocketAddr};

use reqwest::Url;
use reqwest::dns::{Addrs, Name, Resolve, Resolving};

/// Custom DNS resolver for `reqwest` that validates every resolved IP before handing
/// socket addresses to the HTTP client, eliminating DNS Rebinding TOCTOU gaps.
#[derive(Debug, Default, Clone, Copy)]
pub struct SsrfSafeResolver;

impl Resolve for SsrfSafeResolver {
    fn resolve(&self, name: Name) -> Resolving {
        let host = name.as_str().to_string();
        Box::pin(async move {
            let allow_local = std::env::var("SAFEGUARD_NOTIFY_ALLOW_LOCAL").as_deref() == Ok("1");
            let addrs: Vec<SocketAddr> = tokio::net::lookup_host((host.as_str(), 0))
                .await
                .map_err(|e| -> Box<dyn std::error::Error + Send + Sync> { Box::new(e) })?
                .collect();
            if addrs.is_empty() {
                let err: Box<dyn std::error::Error + Send + Sync> = Box::new(std::io::Error::new(
                    std::io::ErrorKind::AddrNotAvailable,
                    format!("no DNS addresses resolved for {host}"),
                ));
                return Err(err);
            }
            if !allow_local {
                for addr in &addrs {
                    if is_blocked_ip(addr.ip()) {
                        let err: Box<dyn std::error::Error + Send + Sync> =
                            Box::new(std::io::Error::new(
                                std::io::ErrorKind::PermissionDenied,
                                format!("SSRF blocked resolved IP {} for {host}", addr.ip()),
                            ));
                        return Err(err);
                    }
                }
            }
            let iter: Addrs = Box::new(addrs.into_iter());
            Ok(iter)
        })
    }
}

pub async fn resolve_and_validate_host(host: &str, port: u16) -> Result<Vec<SocketAddr>, String> {
    let allow_local = std::env::var("SAFEGUARD_NOTIFY_ALLOW_LOCAL").as_deref() == Ok("1");
    let clean = host.trim().trim_matches(|c| c == '[' || c == ']');
    if clean.is_empty() {
        return Err("empty target host".into());
    }
    if let Ok(ip) = clean.parse::<IpAddr>() {
        if !allow_local && is_blocked_ip(ip) {
            return Err(format!("SSRF blocked target IP: {ip}"));
        }
        return Ok(vec![SocketAddr::new(ip, port)]);
    }
    let addrs: Vec<SocketAddr> = tokio::net::lookup_host((clean, port))
        .await
        .map_err(|e| format!("dns lookup failed for {clean}: {e}"))?
        .collect();
    if addrs.is_empty() {
        return Err(format!("no DNS addresses resolved for {clean}"));
    }
    if !allow_local {
        for addr in &addrs {
            if is_blocked_ip(addr.ip()) {
                return Err(format!("SSRF blocked resolved IP {} for {clean}", addr.ip()));
            }
        }
    }
    Ok(addrs)
}

pub async fn validate_outbound_url(raw_url: &str) -> Result<Url, String> {
    let url = Url::parse(raw_url.trim()).map_err(|e| format!("invalid url: {e}"))?;
    let scheme = url.scheme();
    if scheme != "http" && scheme != "https" {
        return Err(format!("unsupported scheme '{scheme}'"));
    }
    let host = url
        .host_str()
        .ok_or_else(|| "url missing host".to_string())?;
    let port = url.port_or_known_default().unwrap_or(443);

    if std::env::var("SAFEGUARD_NOTIFY_ALLOW_LOCAL").as_deref() == Ok("1") {
        return Ok(url);
    }

    let _ = resolve_and_validate_host(host, port).await?;
    Ok(url)
}

pub fn is_blocked_ip(ip: IpAddr) -> bool {
    match ip {
        IpAddr::V4(v4) => {
            let [a, b, _, _] = v4.octets();
            v4.is_loopback()
                || v4.is_private()
                || v4.is_link_local()
                || v4.is_unspecified()
                || v4.is_multicast()
                || v4.is_broadcast()
                || a == 0 // 0.0.0.0/8 ("this network")
                || (a == 100 && (b & 0xc0) == 64) // CGNAT 100.64.0.0/10 (includes Alibaba metadata 100.100.100.200)
                || (a == 198 && (b == 18 || b == 19)) // Benchmarking 198.18.0.0/15
                || a >= 240 // Reserved 240.0.0.0/4
        }
        IpAddr::V6(v6) => {
            if let Some(v4) = v6.to_ipv4_mapped() {
                return is_blocked_ip(IpAddr::V4(v4));
            }
            let segs = v6.segments();
            v6.is_loopback()
                || v6.is_unspecified()
                || v6.is_multicast()
                || (segs[0] & 0xffc0) == 0xfe80 // Link-local fe80::/10
                || (segs[0] & 0xfe00) == 0xfc00 // Unique local fc00::/7 (includes AWS IMDSv2 fd00:ec2::254)
                || (segs[0] & 0xffc0) == 0xfec0 // Deprecated site-local fec0::/10
                || (segs[0] == 0x0064 && segs[1] == 0xff9b) // NAT64 64:ff9b::/96
                || segs[0] == 0x2002 // 6to4 2002::/16
                || (segs[0] == 0x2001 && segs[1] == 0x0000) // Teredo 2001::/32
        }
    }
}

/// Strip sensitive URLs, query strings, and bot tokens anywhere in delivery errors before storing/displaying.
pub fn redact_error(raw: &str) -> String {
    let mut out = String::with_capacity(raw.len());
    let mut rest = raw;
    while !rest.is_empty() {
        let next_http = rest.find("http://");
        let next_https = rest.find("https://");
        let next_bot = rest.find("/bot");
        let earliest = [next_http, next_https, next_bot]
            .into_iter()
            .flatten()
            .min();
        let Some(pos) = earliest else {
            out.push_str(rest);
            break;
        };
        out.push_str(&rest[..pos]);
        let tail = &rest[pos..];
        let end = tail
            .find(|c: char| {
                c.is_whitespace() || matches!(c, '"' | '\'' | ')' | ']' | '}' | '>' | ',')
            })
            .unwrap_or(tail.len());
        let matched = &tail[..end];
        if matched.starts_with("http://") || matched.starts_with("https://") {
            if let Ok(u) = Url::parse(matched) {
                let host = u.host_str().unwrap_or("unknown");
                out.push_str(&format!("{}://{}/<redacted>", u.scheme(), host));
            } else {
                out.push_str("<redacted-url>");
            }
        } else {
            out.push_str("/bot<redacted>");
        }
        rest = &tail[end..];
    }
    out.trim().chars().take(280).collect()
}
