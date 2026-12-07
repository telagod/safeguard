use std::collections::HashSet;
use std::net::IpAddr;

use reqwest::Client;
use safeguard_core::asset::{AssetInput, AssetKind, AssetProps};
use serde::Serialize;
use serde_json::{Value, json};

pub const DEFAULT_SHODAN_BASE: &str = "https://api.shodan.io";

#[derive(Debug, Clone, Serialize)]
pub struct ShodanApiInfo {
    pub plan: String,
    pub query_credits: i64,
    pub scan_credits: i64,
}

#[derive(Debug, Clone, Serialize)]
pub struct ShodanCountResult {
    pub total: u64,
    pub facets: Value,
}

#[derive(Debug, Clone, Serialize)]
pub struct ShodanRow {
    pub ip: String,
    pub port: u16,
    pub transport: String,
    pub hostnames: Vec<String>,
    pub domains: Vec<String>,
    pub org: String,
    pub isp: String,
    pub asn: String,
    pub country: String,
    pub product: String,
    pub version: String,
    pub title: String,
    pub status_code: u16,
    pub server: String,
    pub favicon_mmh3: String,
    pub ssl: bool,
    pub technologies: Vec<String>,
    pub vulns: Vec<String>,
    pub cpes: Vec<String>,
    pub tags: Vec<String>,
}

pub fn normalize_base_url(base_url: &str) -> Result<String, String> {
    let trimmed = base_url.trim().trim_end_matches('/');
    if trimmed.is_empty() {
        return Ok(DEFAULT_SHODAN_BASE.to_string());
    }
    if !(trimmed.starts_with("http://") || trimmed.starts_with("https://")) {
        return Err("Shodan base_url 必须以 http:// 或 https:// 开头".into());
    }
    Ok(trimmed.to_string())
}

async fn get_shodan_json(
    client: &Client,
    url: &str,
    query: &[(&str, &str)],
) -> Result<Value, String> {
    let resp = client
        .get(url)
        .query(query)
        .send()
        .await
        .map_err(|_| format!("Shodan request failed (network error reaching {url})"))?;
    let status = resp.status();
    let body = resp
        .text()
        .await
        .map_err(|e| format!("Shodan read error ({status}): {e}"))?;
    let v: Value = serde_json::from_str(&body)
        .unwrap_or_else(|_| json!({ "error": body.chars().take(200).collect::<String>() }));
    if !status.is_success() {
        let msg = v
            .get("error")
            .and_then(|x| x.as_str())
            .unwrap_or("request failed");
        return Err(format!("Shodan HTTP {}: {msg}", status.as_u16()));
    }
    if let Some(err) = v.get("error").and_then(|x| x.as_str())
        && !err.is_empty()
    {
        return Err(format!("Shodan error: {err}"));
    }
    Ok(v)
}

pub async fn probe_shodan(
    client: &Client,
    base_url: &str,
    api_key: &str,
) -> Result<ShodanApiInfo, String> {
    if api_key.trim().is_empty() {
        return Err("Shodan API key 未配置".into());
    }
    let base = normalize_base_url(base_url)?;
    let v = get_shodan_json(client, &format!("{base}/api-info"), &[("key", api_key.trim())]).await?;
    Ok(ShodanApiInfo {
        plan: v
            .get("plan")
            .and_then(|x| x.as_str())
            .unwrap_or("unknown")
            .to_string(),
        query_credits: v.get("query_credits").and_then(|x| x.as_i64()).unwrap_or(0),
        scan_credits: v.get("scan_credits").and_then(|x| x.as_i64()).unwrap_or(0),
    })
}

pub async fn count_shodan(
    client: &Client,
    base_url: &str,
    api_key: &str,
    query: &str,
) -> Result<ShodanCountResult, String> {
    if api_key.trim().is_empty() {
        return Err("Shodan API key 未配置".into());
    }
    let q = query.trim();
    if q.is_empty() {
        return Err("Shodan 查询语句不能为空".into());
    }
    let base = normalize_base_url(base_url)?;
    let v = get_shodan_json(
        client,
        &format!("{base}/shodan/host/count"),
        &[("key", api_key.trim()), ("query", q)],
    )
    .await?;
    Ok(ShodanCountResult {
        total: v.get("total").and_then(|x| x.as_u64()).unwrap_or(0),
        facets: v.get("facets").cloned().unwrap_or_else(|| json!({})),
    })
}

pub async fn fetch_shodan_search(
    client: &Client,
    base_url: &str,
    api_key: &str,
    query: &str,
    max_results: usize,
) -> Result<(u64, Vec<ShodanRow>), String> {
    if api_key.trim().is_empty() {
        return Err("Shodan API key 未配置".into());
    }
    let q = query.trim();
    if q.is_empty() {
        return Err("Shodan 查询语句不能为空".into());
    }
    let base = normalize_base_url(base_url)?;
    let cap = max_results.clamp(1, 2000);
    let mut out = Vec::new();
    let mut total = 0u64;
    let mut page = 1usize;

    while out.len() < cap {
        let page_str = page.to_string();
        let v = get_shodan_json(
            client,
            &format!("{base}/shodan/host/search"),
            &[("key", api_key.trim()), ("query", q), ("page", &page_str)],
        )
        .await?;
        if page == 1 {
            total = v.get("total").and_then(|x| x.as_u64()).unwrap_or(0);
        }
        let matches = v
            .get("matches")
            .and_then(|x| x.as_array())
            .cloned()
            .unwrap_or_default();
        if matches.is_empty() {
            break;
        }
        let batch_len = matches.len();
        for item in matches {
            if let Some(row) = parse_shodan_banner(&item, None) {
                out.push(row);
                if out.len() >= cap {
                    break;
                }
            }
        }
        if batch_len < 100 {
            break;
        }
        page += 1;
    }

    Ok((total, out))
}

pub async fn fetch_shodan_host(
    client: &Client,
    base_url: &str,
    api_key: &str,
    ip: &str,
) -> Result<Vec<ShodanRow>, String> {
    if api_key.trim().is_empty() {
        return Err("Shodan API key 未配置".into());
    }
    let parsed_ip: IpAddr = ip
        .trim()
        .parse()
        .map_err(|_| format!("无效 IP 地址: '{}'", ip.trim()))?;
    let base = normalize_base_url(base_url)?;
    let v = get_shodan_json(
        client,
        &format!("{base}/shodan/host/{parsed_ip}"),
        &[("key", api_key.trim())],
    )
    .await?;

    let host_fallback_ip = parsed_ip.to_string();
    let items = v
        .get("data")
        .and_then(|x| x.as_array())
        .cloned()
        .unwrap_or_default();
    let mut out = Vec::with_capacity(items.len());
    for item in items {
        if let Some(row) = parse_shodan_banner(&item, Some(&v)) {
            out.push(row);
        }
    }
    if out.is_empty()
        && !host_fallback_ip.is_empty()
        && v.get("ip_str").is_some()
        && let Some(row) = parse_shodan_banner(&v, None)
    {
        out.push(row);
    }
    Ok(out)
}

fn str_field(v: &Value, key: &str) -> String {
    v.get(key)
        .and_then(|x| x.as_str())
        .unwrap_or("")
        .trim()
        .to_string()
}

fn str_list(v: &Value, key: &str) -> Vec<String> {
    v.get(key)
        .and_then(|x| x.as_array())
        .map(|arr| {
            arr.iter()
                .filter_map(|i| i.as_str().map(|s| s.trim().to_string()))
                .filter(|s| !s.is_empty())
                .collect()
        })
        .unwrap_or_default()
}

fn keys_list(v: Option<&Value>) -> Vec<String> {
    match v {
        Some(Value::Object(map)) => map.keys().cloned().collect(),
        Some(Value::Array(arr)) => arr
            .iter()
            .filter_map(|i| i.as_str().map(str::to_string))
            .collect(),
        _ => Vec::new(),
    }
}

fn parse_shodan_banner(v: &Value, parent: Option<&Value>) -> Option<ShodanRow> {
    let pick_str = |key: &str| -> String {
        let s = str_field(v, key);
        if !s.is_empty() {
            return s;
        }
        parent.map(|p| str_field(p, key)).unwrap_or_default()
    };

    let ip = {
        let s = pick_str("ip_str");
        if s.is_empty() {
            pick_str("ip")
        } else {
            s
        }
    };
    let port = v
        .get("port")
        .and_then(|x| x.as_u64())
        .unwrap_or(0)
        .min(u16::MAX as u64) as u16;
    let hostnames = {
        let h = str_list(v, "hostnames");
        if !h.is_empty() {
            h
        } else {
            parent.map(|p| str_list(p, "hostnames")).unwrap_or_default()
        }
    };
    let domains = {
        let d = str_list(v, "domains");
        if !d.is_empty() {
            d
        } else {
            parent.map(|p| str_list(p, "domains")).unwrap_or_default()
        }
    };
    if ip.is_empty() && hostnames.is_empty() && domains.is_empty() {
        return None;
    }

    let http = v.get("http");
    let title = http
        .and_then(|h| h.get("title"))
        .and_then(|x| x.as_str())
        .unwrap_or("")
        .trim()
        .to_string();
    let status_code = http
        .and_then(|h| h.get("status"))
        .and_then(|x| x.as_u64())
        .unwrap_or(0)
        .min(u16::MAX as u64) as u16;
    let server = http
        .and_then(|h| h.get("server"))
        .and_then(|x| x.as_str())
        .unwrap_or("")
        .trim()
        .to_string();
    let favicon_mmh3 = http
        .and_then(|h| h.get("favicon"))
        .and_then(|f| f.get("hash"))
        .and_then(|x| {
            x.as_i64()
                .map(|n| n.to_string())
                .or_else(|| x.as_str().map(|s| s.trim().to_string()))
        })
        .unwrap_or_default();
    let technologies = keys_list(http.and_then(|h| h.get("components")));
    let mut vulns = keys_list(v.get("vulns"));
    if vulns.is_empty()
        && let Some(p) = parent
    {
        vulns = keys_list(p.get("vulns"));
    }
    vulns.sort();
    vulns.dedup();

    let ssl = v.get("ssl").is_some_and(|x| !x.is_null());
    let location = v.get("location");
    let country = location
        .and_then(|l| l.get("country_name").or_else(|| l.get("country_code")))
        .and_then(|x| x.as_str())
        .unwrap_or("")
        .trim()
        .to_string();

    Some(ShodanRow {
        ip,
        port,
        transport: {
            let t = pick_str("transport");
            if t.is_empty() { "tcp".into() } else { t }
        },
        hostnames,
        domains,
        org: pick_str("org"),
        isp: pick_str("isp"),
        asn: pick_str("asn"),
        country,
        product: pick_str("product"),
        version: pick_str("version"),
        title,
        status_code,
        server,
        favicon_mmh3,
        ssl,
        technologies,
        vulns,
        cpes: str_list(v, "cpe23").into_iter().chain(str_list(v, "cpe")).collect(),
        tags: str_list(v, "tags"),
    })
}

pub fn shodan_row_to_asset(r: &ShodanRow, company_id: Option<i64>) -> Option<AssetInput> {
    let host = r
        .hostnames
        .first()
        .or_else(|| r.domains.first())
        .map(|s| s.trim().to_string())
        .filter(|s| !s.is_empty())
        .unwrap_or_else(|| r.ip.trim().to_string());
    if host.is_empty() {
        return None;
    }

    let proto_or_method = if r.ssl || matches!(r.port, 443 | 8443) {
        "https".to_string()
    } else if !r.title.is_empty()
        || r.status_code > 0
        || !r.server.is_empty()
        || matches!(r.port, 80 | 8080 | 8000)
    {
        "http".to_string()
    } else if r.transport.trim().is_empty() {
        "tcp".to_string()
    } else {
        r.transport.trim().to_ascii_lowercase()
    };

    let service_name = if !r.product.is_empty() {
        if r.version.is_empty() {
            r.product.clone()
        } else {
            format!("{} {}", r.product, r.version)
        }
    } else {
        r.server.clone()
    };

    let mut tech_set = HashSet::new();
    let mut technologies = Vec::new();
    for t in r
        .technologies
        .iter()
        .chain(std::iter::once(&r.product).filter(|s| !s.is_empty()))
        .chain(r.tags.iter())
    {
        let clean = t.trim();
        if !clean.is_empty() && tech_set.insert(clean.to_ascii_lowercase()) {
            technologies.push(clean.to_string());
        }
    }

    let mut extra = serde_json::Map::new();
    extra.insert("source".into(), json!("shodan"));
    if !r.org.is_empty() {
        extra.insert("org".into(), json!(r.org));
    }
    if !r.isp.is_empty() {
        extra.insert("isp".into(), json!(r.isp));
    }
    if !r.asn.is_empty() {
        extra.insert("asn".into(), json!(r.asn));
    }
    if !r.country.is_empty() {
        extra.insert("country".into(), json!(r.country));
    }
    if !r.vulns.is_empty() {
        extra.insert("vulns".into(), json!(r.vulns));
    }
    if !r.cpes.is_empty() {
        extra.insert("cpes".into(), json!(r.cpes));
    }
    if !r.hostnames.is_empty() {
        extra.insert("hostnames".into(), json!(r.hostnames));
    }

    let props = AssetProps {
        technologies,
        favicon_mmh3: r.favicon_mmh3.clone(),
        service_name,
        extra,
        ..Default::default()
    };

    Some(AssetInput {
        kind: AssetKind::Service,
        host,
        ip: r.ip.clone(),
        port: r.port,
        proto_or_method,
        path: "/".into(),
        status_code: r.status_code,
        title: r.title.clone(),
        company_id,
        props,
        ..Default::default()
    })
}
