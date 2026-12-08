use std::sync::Arc;
use std::time::Duration;

use base64::Engine;
use base64::engine::general_purpose::STANDARD;
use futures_util::stream::{FuturesUnordered, StreamExt};
use reqwest::Client;
use safeguard_core::asset::{AssetFilter, AssetInput, AssetKind};
use safeguard_storage::Storage;
use safeguard_storage::assets::BatchUpsertOptions;
use serde::Serialize;
use tokio::sync::Semaphore;

#[derive(Debug, Clone, Default, Serialize)]
pub struct EnrichReport {
    pub scanned: usize,
    pub dns_resolved: usize,
    pub http_probed: usize,
    pub updated_assets: usize,
}

/// Pure-Rust MurmurHash3 32-bit (x86) compatible with Shodan / FOFA favicon hashing.
pub fn murmurhash3_32(data: &[u8], seed: u32) -> i32 {
    let mut h1 = seed;
    let c1: u32 = 0xcc9e_2d51;
    let c2: u32 = 0x1b87_3593;
    let len = data.len();
    let nblocks = len / 4;

    for i in 0..nblocks {
        let base = i * 4;
        let mut k1 = u32::from_le_bytes([
            data[base],
            data[base + 1],
            data[base + 2],
            data[base + 3],
        ]);
        k1 = k1.wrapping_mul(c1).rotate_left(15).wrapping_mul(c2);
        h1 ^= k1;
        h1 = h1.rotate_left(13).wrapping_mul(5).wrapping_add(0xe654_6b64);
    }

    let tail = &data[nblocks * 4..];
    let mut k1: u32 = 0;
    if tail.len() >= 3 {
        k1 ^= (tail[2] as u32) << 16;
    }
    if tail.len() >= 2 {
        k1 ^= (tail[1] as u32) << 8;
    }
    if !tail.is_empty() {
        k1 ^= tail[0] as u32;
        k1 = k1.wrapping_mul(c1).rotate_left(15).wrapping_mul(c2);
        h1 ^= k1;
    }

    h1 ^= len as u32;
    h1 ^= h1 >> 16;
    h1 = h1.wrapping_mul(0x85eb_ca6b);
    h1 ^= h1 >> 13;
    h1 = h1.wrapping_mul(0xc2b2_ae35);
    h1 ^= h1 >> 16;
    h1 as i32
}

/// Shodan / FOFA standard favicon hash: base64 lines wrapped at 76 chars with trailing `\n`.
pub fn favicon_mmh3(raw: &[u8]) -> String {
    let b64 = STANDARD.encode(raw);
    let mut wrapped = String::with_capacity(b64.len() + b64.len() / 76 + 2);
    for chunk in b64.as_bytes().chunks(76) {
        if let Ok(s) = std::str::from_utf8(chunk) {
            wrapped.push_str(s);
            wrapped.push('\n');
        }
    }
    murmurhash3_32(wrapped.as_bytes(), 0).to_string()
}

pub async fn enrich_assets(
    storage: Arc<Storage>,
    http: Client,
    asset_ids: Option<Vec<i64>>,
    limit: usize,
    concurrency: usize,
) -> Result<EnrichReport, String> {
    let targets = if let Some(ids) = asset_ids {
        let mut out = Vec::new();
        for id in ids {
            if let Ok(Some(a)) = storage.get_asset(id) {
                out.push(a);
            }
        }
        out
    } else {
        storage
            .list_assets(&AssetFilter {
                limit: Some(limit.clamp(1, 1000)),
                ..Default::default()
            })
            .map_err(|e| e.to_string())?
    };

    let sem = Arc::new(Semaphore::new(concurrency.clamp(1, 32)));
    let bl = storage.blacklist_index().clone();
    let mut futs = FuturesUnordered::new();

    for asset in targets {
        let sem_c = sem.clone();
        let http_c = http.clone();
        let bl_c = bl.clone();
        futs.push(tokio::spawn(async move {
            let _permit = sem_c.acquire().await.ok()?;
            probe_one(http_c, bl_c, asset).await
        }));
    }

    let mut report = EnrichReport::default();
    let mut upserts: Vec<AssetInput> = Vec::new();

    while let Some(res) = futs.next().await {
        if let Ok(Some((inp, resolved_dns, probed_http))) = res {
            report.scanned += 1;
            if resolved_dns {
                report.dns_resolved += 1;
            }
            if probed_http {
                report.http_probed += 1;
            }
            upserts.push(inp);
        }
    }

    if !upserts.is_empty() {
        let rep = storage
            .upsert_assets_batch(&upserts, &BatchUpsertOptions::default())
            .map_err(|e| e.to_string())?;
        report.updated_assets = rep.updated + rep.inserted;
    }

    Ok(report)
}

async fn read_capped_body(mut resp: reqwest::Response, cap: usize) -> Option<Vec<u8>> {
    let mut out = Vec::new();
    while let Ok(Some(chunk)) = resp.chunk().await {
        let remain = cap.saturating_sub(out.len());
        if remain == 0 {
            break;
        }
        let take = chunk.len().min(remain);
        out.extend_from_slice(&chunk[..take]);
        if out.len() >= cap {
            break;
        }
    }
    Some(out)
}

async fn probe_one(
    http: Client,
    blacklist: Arc<safeguard_core::scope::AssetBlacklistIndex>,
    asset: safeguard_core::asset::Asset,
) -> Option<(AssetInput, bool, bool)> {
    let host = asset.host.trim().to_string();
    if host.is_empty() || host.contains('@') || host.contains('/') || host.contains(char::is_whitespace) {
        return None;
    }
    if blacklist.check_target(&host, None).is_some() {
        return None;
    }

    let mut ip = asset.ip.clone().unwrap_or_default();
    let mut dns_ok = false;
    let mut resolved_ips = Vec::new();
    if let Some(parsed) = safeguard_core::scope::parse_ip_flexible(&host) {
        resolved_ips.push(parsed);
    } else if !ip.is_empty()
        && let Some(parsed) = safeguard_core::scope::parse_ip_flexible(&ip)
    {
        resolved_ips.push(parsed);
    }
    if ip.is_empty() && matches!(asset.kind, AssetKind::RootDomain | AssetKind::Subdomain | AssetKind::Service) {
        let lookup_port = if asset.port > 0 { asset.port } else { 80 };
        if let Ok(Ok(addrs)) =
            tokio::time::timeout(Duration::from_secs(3), tokio::net::lookup_host((host.as_str(), lookup_port))).await
        {
            for addr in addrs {
                resolved_ips.push(addr.ip());
            }
            if let Some(&first_ip) = resolved_ips.first() {
                ip = first_ip.to_string();
                dns_ok = true;
            }
        }
    }
    if blacklist.check_host_and_ips(&host, &resolved_ips, None).is_some() {
        return None;
    }

    let mut status_code = asset.status_code;
    let mut title = asset.title.clone();
    let mut props = asset.props.clone();
    let mut http_ok = false;

    if asset.kind == AssetKind::Service
        && (asset.proto_or_method == "http" || asset.proto_or_method == "https" || asset.port == 80 || asset.port == 443)
    {
        let scheme = if asset.proto_or_method == "https" || asset.port == 443 {
            "https"
        } else {
            "http"
        };
        let host_fmt = if host.contains(':') && !host.starts_with('[') {
            format!("[{host}]")
        } else {
            host.clone()
        };
        let port_suffix = if (scheme == "http" && asset.port == 80)
            || (scheme == "https" && asset.port == 443)
            || asset.port == 0
        {
            String::new()
        } else {
            format!(":{}", asset.port)
        };
        let clean_path = if asset.path.is_empty() {
            "/".to_string()
        } else if asset.path.starts_with('/') {
            asset.path.clone()
        } else {
            format!("/{}", asset.path)
        };
        let url = format!("{scheme}://{host_fmt}{port_suffix}{clean_path}");
        if blacklist.check_target(&host, Some(&url)).is_some() {
            return None;
        }

        if let Ok(Ok(resp)) =
            tokio::time::timeout(Duration::from_secs(8), http.get(&url).send()).await
        {
            http_ok = true;
            status_code = resp.status().as_u16();
            let mut techs = props.technologies.clone();
            if let Some(srv) = resp.headers().get("server").and_then(|v| v.to_str().ok())
                && !techs.iter().any(|t| t == srv)
            {
                techs.push(srv.to_string());
            }
            if let Some(xpb) = resp.headers().get("x-powered-by").and_then(|v| v.to_str().ok())
                && !techs.iter().any(|t| t == xpb)
            {
                techs.push(xpb.to_string());
            }
            if let Ok(Some(bytes)) =
                tokio::time::timeout(Duration::from_secs(6), read_capped_body(resp, 64 * 1024)).await
            {
                props.content_length = Some(bytes.len() as i64);
                let snippet = String::from_utf8_lossy(&bytes);
                if let Some(t) = extract_html_title(&snippet) {
                    title = t;
                }
                detect_html_tech(&snippet, &mut techs);
            }
            props.technologies = techs;

            // Fetch /favicon.ico for MMH3 fingerprint
            let fav_url = format!("{scheme}://{host_fmt}{port_suffix}/favicon.ico");
            if let Ok(Ok(fav_resp)) =
                tokio::time::timeout(Duration::from_secs(4), http.get(&fav_url).send()).await
                && fav_resp.status().is_success()
                && let Ok(Some(fav_bytes)) = tokio::time::timeout(
                    Duration::from_secs(4),
                    read_capped_body(fav_resp, 512 * 1024),
                )
                .await
                && !fav_bytes.is_empty()
            {
                props.favicon_mmh3 = favicon_mmh3(&fav_bytes);
            }
        }
    }

    if !dns_ok && !http_ok {
        return None;
    }

    Some((
        AssetInput {
            kind: asset.kind,
            host,
            ip,
            port: asset.port,
            proto_or_method: asset.proto_or_method,
            path: asset.path,
            status_code,
            title,
            company_id: asset.company_id,
            props,
            ..Default::default()
        },
        dns_ok,
        http_ok,
    ))
}

fn extract_html_title(html: &str) -> Option<String> {
    let lower = html.to_ascii_lowercase();
    let start = lower.find("<title>")? + 7;
    let end = lower[start..].find("</title>")? + start;
    let title = html[start..end].trim();
    if title.is_empty() {
        None
    } else {
        Some(title.chars().take(180).collect())
    }
}

fn detect_html_tech(html: &str, techs: &mut Vec<String>) {
    let markers = [
        ("wp-content", "WordPress"),
        ("__NEXT_DATA__", "Next.js"),
        ("ng-version", "Angular"),
        ("data-reactroot", "React"),
        ("swagger-ui", "Swagger UI"),
    ];
    for (needle, label) in markers {
        if html.contains(needle) && !techs.iter().any(|t| t == label) {
            techs.push(label.to_string());
        }
    }
}
