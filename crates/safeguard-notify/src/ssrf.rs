use std::net::IpAddr;

use reqwest::Url;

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

    if let Ok(ip) = host.trim_matches(|c| c == '[' || c == ']').parse::<IpAddr>() {
        if is_blocked_ip(ip) {
            return Err(format!("SSRF blocked target IP: {ip}"));
        }
        return Ok(url);
    }

    let addrs = tokio::net::lookup_host((host, port))
        .await
        .map_err(|e| format!("dns lookup failed for {host}: {e}"))?;
    let mut found = false;
    for addr in addrs {
        found = true;
        if is_blocked_ip(addr.ip()) {
            return Err(format!("SSRF blocked resolved IP {} for {host}", addr.ip()));
        }
    }
    if !found {
        return Err(format!("no DNS addresses resolved for {host}"));
    }
    Ok(url)
}

pub fn is_blocked_ip(ip: IpAddr) -> bool {
    match ip {
        IpAddr::V4(v4) => {
            v4.is_loopback()
                || v4.is_link_local()
                || v4.is_unspecified()
                || v4.is_multicast()
                || v4.is_broadcast()
        }
        IpAddr::V6(v6) => {
            v6.is_loopback()
                || v6.is_unspecified()
                || v6.is_multicast()
                || ((v6.segments()[0] & 0xffc0) == 0xfe80)
        }
    }
}

/// Strip sensitive tokens/query strings from delivery errors before storing or displaying.
pub fn redact_error(raw: &str) -> String {
    let mut out = String::with_capacity(raw.len());
    for token in raw.split_whitespace() {
        if (token.starts_with("http://") || token.starts_with("https://"))
            && let Ok(u) = Url::parse(token.trim_end_matches([',', ')', ']', '"']))
        {
            let host = u.host_str().unwrap_or("unknown");
            out.push_str(&format!("{}://{}", u.scheme(), host));
            out.push(' ');
            continue;
        }
        if let Some(idx) = token.find("/bot") {
            out.push_str(&token[..idx]);
            out.push_str("/bot<redacted> ");
            continue;
        }
        out.push_str(token);
        out.push(' ');
    }
    let trimmed = out.trim();
    trimmed.chars().take(280).collect()
}
