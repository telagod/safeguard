use std::collections::{HashSet, VecDeque};
use std::sync::OnceLock;
use std::time::Duration;

use futures_util::stream::{self, StreamExt};
use regex::Regex;
use reqwest::Url;
use safeguard_verifier::is_placeholder_secret;
use serde_json::{Value, json};

use crate::tools::ToolContext;

const MAX_BODY_BYTES: usize = 512 * 1024;

fn re_script_src() -> &'static Regex {
    static RE: OnceLock<Regex> = OnceLock::new();
    RE.get_or_init(|| {
        Regex::new(r#"(?i)<script[^>]+src\s*=\s*["']([^"']+)["']"#).unwrap()
    })
}

fn re_href_action() -> &'static Regex {
    static RE: OnceLock<Regex> = OnceLock::new();
    RE.get_or_init(|| {
        Regex::new(r#"(?i)(?:href|action)\s*=\s*["']([^"'#]+)["']"#).unwrap()
    })
}

fn re_api_paths() -> &'static Regex {
    static RE: OnceLock<Regex> = OnceLock::new();
    RE.get_or_init(|| {
        Regex::new(
            r#"["'](/(?:api|v[1-9]|graphql|admin|auth|oauth|user|users|internal|actuator|swagger|openapi|console|manage|key|keys|chat|models)[A-Za-z0-9_\-./{}:?=]*?)["']"#,
        )
        .unwrap()
    })
}

fn re_fetch_calls() -> &'static Regex {
    static RE: OnceLock<Regex> = OnceLock::new();
    RE.get_or_init(|| {
        Regex::new(
            r#"(?i)\b(?:fetch|axios\.(?:get|post|put|delete|patch)|\.open)\s*\(\s*["'`]([^"'`\s]+)["'`]"#,
        )
        .unwrap()
    })
}

fn re_secrets() -> &'static [(&'static str, Regex)] {
    static RE: OnceLock<Vec<(&'static str, Regex)>> = OnceLock::new();
    RE.get_or_init(|| {
        vec![
            ("anthropic_key", Regex::new(r"sk-ant-[A-Za-z0-9_\-]{20,}").unwrap()),
            ("openrouter_key", Regex::new(r"sk-or-v1-[A-Za-z0-9]{20,}").unwrap()),
            ("openai_or_gateway_key", Regex::new(r"sk-(?:proj-|svcacct-)?[A-Za-z0-9_\-]{20,}").unwrap()),
            ("gemini_key", Regex::new(r"AIzaSy[A-Za-z0-9_\-]{25,}").unwrap()),
            ("github_pat", Regex::new(r"(?:ghp_[A-Za-z0-9]{30,}|github_pat_[A-Za-z0-9_]{30,})").unwrap()),
            ("gitlab_pat", Regex::new(r"glpat-[A-Za-z0-9_\-]{18,}").unwrap()),
            ("slack_token", Regex::new(r"xox[baprs]-[0-9A-Za-z\-]{16,}").unwrap()),
            ("aws_access_key", Regex::new(r"AKIA[0-9A-Z]{16}").unwrap()),
        ]
    })
}

fn re_external_urls() -> &'static Regex {
    static RE: OnceLock<Regex> = OnceLock::new();
    RE.get_or_init(|| Regex::new(r#"https?://[A-Za-z0-9.\-]+(?::\d+)?(?:/[^\s"'<>)\]}]{0,120})?"#).unwrap())
}

fn check_url_allowed(ctx: &ToolContext, url: &Url) -> Result<(), String> {
    let host = url.host_str().unwrap_or("");
    if host.is_empty() {
        return Err("missing host in URL".into());
    }
    if let Some(hit) = ctx.storage.blacklist_index().check_target(host, None) {
        return Err(format!(
            "Blocked by Safeguard Asset Blacklist ({}): {}",
            hit.name, hit.reason
        ));
    }
    Ok(())
}

type FetchResult = Result<(u16, String, String), String>;

async fn fetch_bounded(ctx: &ToolContext, url: &Url, timeout_secs: u64) -> FetchResult {
    check_url_allowed(ctx, url)?;
    let resp = ctx
        .http_client
        .get(url.as_str())
        .timeout(Duration::from_secs(timeout_secs.clamp(3, 20)))
        .send()
        .await
        .map_err(|e| format!("HTTP error: {e}"))?;
    let status = resp.status().as_u16();
    let ct = resp
        .headers()
        .get("content-type")
        .and_then(|v| v.to_str().ok())
        .unwrap_or("")
        .to_string();
    let bytes = resp.bytes().await.map_err(|e| format!("read error: {e}"))?;
    let slice = if bytes.len() > MAX_BODY_BYTES {
        &bytes[..MAX_BODY_BYTES]
    } else {
        &bytes[..]
    };
    Ok((status, ct, String::from_utf8_lossy(slice).into_owned()))
}

fn extract_routes_and_secrets(text: &str) -> (Vec<String>, Vec<Value>, Vec<String>) {
    let mut routes: HashSet<String> = HashSet::new();
    for caps in re_api_paths().captures_iter(text) {
        let p = caps[1].trim();
        if p.len() >= 3 && p.len() <= 160 && !p.ends_with(".css") && !p.ends_with(".png") && !p.ends_with(".svg") {
            routes.insert(p.to_string());
        }
    }
    for caps in re_fetch_calls().captures_iter(text) {
        let p = caps[1].trim();
        if p.len() >= 2 && p.len() <= 180 {
            routes.insert(p.to_string());
        }
    }

    let mut seen_secrets: HashSet<String> = HashSet::new();
    let mut secrets: Vec<Value> = Vec::new();
    for (kind, re) in re_secrets() {
        for m in re.find_iter(text) {
            let val = m.as_str();
            if !is_placeholder_secret(val) && seen_secrets.insert(val.to_string()) {
                secrets.push(json!({
                    "kind": kind,
                    "secret": val,
                }));
            }
        }
    }

    let mut ext_hosts: HashSet<String> = HashSet::new();
    for m in re_external_urls().find_iter(text) {
        if let Ok(u) = Url::parse(m.as_str())
            && let Some(h) = u.host_str()
            && !matches!(
                h,
                "www.w3.org" | "schema.org" | "fonts.googleapis.com" | "fonts.gstatic.com" | "cdn.jsdelivr.net"
            )
        {
            ext_hosts.insert(format!("{}://{}", u.scheme(), h));
        }
    }

    let mut routes_vec: Vec<String> = routes.into_iter().collect();
    routes_vec.sort();
    let mut ext_vec: Vec<String> = ext_hosts.into_iter().collect();
    ext_vec.sort();
    (routes_vec, secrets, ext_vec)
}

/// Pure-Rust replacement for `harvest_static.py`: fetches page HTML + JS bundles concurrently,
/// extracts API endpoints, live-candidate secrets (Gate-1 filtered), and external backend origins.
pub async fn exec_js_harvest(ctx: &ToolContext, input: &Value) -> (String, bool) {
    let Some(raw_url) = input.get("url").and_then(|v| v.as_str()).map(str::trim) else {
        return ("missing url parameter".into(), true);
    };
    let max_files = input
        .get("max_files")
        .and_then(|v| v.as_u64())
        .unwrap_or(15)
        .clamp(1, 30) as usize;
    let Ok(base_url) = Url::parse(raw_url) else {
        return (format!("invalid url: {raw_url}"), true);
    };

    let (status, _ct, html) = match fetch_bounded(ctx, &base_url, 12).await {
        Ok(r) => r,
        Err(e) => return (e, true),
    };

    let mut script_urls: Vec<Url> = Vec::new();
    let mut seen_scripts: HashSet<String> = HashSet::new();
    for caps in re_script_src().captures_iter(&html) {
        let src = caps[1].trim();
        if let Ok(joined) = base_url.join(src)
            && matches!(joined.scheme(), "http" | "https")
            && seen_scripts.insert(joined.as_str().to_string())
        {
            script_urls.push(joined);
        }
    }
    script_urls.truncate(max_files);

    let (mut all_routes, mut all_secrets, mut all_ext) = {
        let (r, s, e) = extract_routes_and_secrets(&html);
        (
            r.into_iter().collect::<HashSet<_>>(),
            s,
            e.into_iter().collect::<HashSet<_>>(),
        )
    };
    let mut seen_sec: HashSet<String> = all_secrets
        .iter()
        .filter_map(|v| v.get("secret").and_then(|s| s.as_str()).map(String::from))
        .collect();

    let fetched_bundles: Vec<(String, FetchResult)> =
        stream::iter(script_urls.into_iter().map(|u| async move {
            let u_str = u.to_string();
            let res = fetch_bounded(ctx, &u, 10).await;
            (u_str, res)
        }))
        .buffer_unordered(8)
        .collect()
        .await;

    let mut bundles_scanned = Vec::new();
    for (u_str, res) in fetched_bundles {
        match res {
            Ok((st, _ct, body)) => {
                let (routes, secrets, exts) = extract_routes_and_secrets(&body);
                bundles_scanned.push(json!({
                    "url": u_str,
                    "status": st,
                    "bytes": body.len(),
                    "routes_found": routes.len(),
                    "secrets_found": secrets.len(),
                }));
                all_routes.extend(routes);
                all_ext.extend(exts);
                for sec in secrets {
                    if let Some(sv) = sec.get("secret").and_then(|v| v.as_str())
                        && seen_sec.insert(sv.to_string())
                    {
                        let mut enriched = sec;
                        if let Some(m) = enriched.as_object_mut() {
                            m.insert("source_url".into(), json!(u_str));
                        }
                        all_secrets.push(enriched);
                    }
                }
            }
            Err(err) => {
                bundles_scanned.push(json!({"url": u_str, "error": err}));
            }
        }
    }

    let mut routes_sorted: Vec<String> = all_routes.into_iter().collect();
    routes_sorted.sort();
    routes_sorted.truncate(200);
    let mut ext_sorted: Vec<String> = all_ext.into_iter().collect();
    ext_sorted.sort();
    ext_sorted.truncate(60);

    (
        json!({
            "engine": "native_rust_js_harvest",
            "target": base_url.as_str(),
            "root_status": status,
            "bundles_scanned": bundles_scanned,
            "api_routes": routes_sorted,
            "candidate_secrets": all_secrets,
            "external_origins": ext_sorted,
        })
        .to_string(),
        false,
    )
}

/// Pure-Rust replacement for `spider_mpa.py`: bounded same-origin BFS crawler with concurrent batching.
pub async fn exec_mpa_spider(ctx: &ToolContext, input: &Value) -> (String, bool) {
    let Some(raw_url) = input.get("url").and_then(|v| v.as_str()).map(str::trim) else {
        return ("missing url parameter".into(), true);
    };
    let max_pages = input
        .get("max_pages")
        .and_then(|v| v.as_u64())
        .unwrap_or(20)
        .clamp(1, 40) as usize;
    let max_depth = input
        .get("max_depth")
        .and_then(|v| v.as_u64())
        .unwrap_or(2)
        .clamp(1, 3) as usize;
    let Ok(start_url) = Url::parse(raw_url) else {
        return (format!("invalid url: {raw_url}"), true);
    };
    let origin_host = start_url.host_str().unwrap_or("").to_ascii_lowercase();

    let mut visited: HashSet<String> = HashSet::new();
    let mut queue: VecDeque<(Url, usize)> = VecDeque::new();
    visited.insert(start_url.as_str().to_string());
    queue.push_back((start_url.clone(), 0));

    let mut pages = Vec::new();
    let mut discovered_routes: HashSet<String> = HashSet::new();

    while !queue.is_empty() && pages.len() < max_pages {
        let mut batch = Vec::new();
        let remaining = max_pages - pages.len();
        while batch.len() < 6.min(remaining) {
            if let Some(item) = queue.pop_front() {
                batch.push(item);
            } else {
                break;
            }
        }
        let results: Vec<(Url, usize, FetchResult)> =
            stream::iter(batch.into_iter().map(|(u, depth)| async move {
                let res = fetch_bounded(ctx, &u, 8).await;
                (u, depth, res)
            }))
            .buffer_unordered(6)
            .collect()
            .await;

        for (u, depth, res) in results {
            match res {
                Ok((st, ct, body)) => {
                    let title = extract_html_title(&body);
                    let (routes, _, _) = extract_routes_and_secrets(&body);
                    discovered_routes.extend(routes);
                    pages.push(json!({
                        "url": u.as_str(),
                        "status": st,
                        "depth": depth,
                        "content_type": ct,
                        "title": title,
                        "bytes": body.len(),
                    }));
                    if depth < max_depth && ct.to_ascii_lowercase().contains("html") {
                        for caps in re_href_action().captures_iter(&body) {
                            let link = caps[1].trim();
                            if link.starts_with("javascript:") || link.starts_with("mailto:") {
                                continue;
                            }
                            if let Ok(mut next) = u.join(link) {
                                next.set_fragment(None);
                                let next_host = next.host_str().unwrap_or("").to_ascii_lowercase();
                                let path_low = next.path().to_ascii_lowercase();
                                if next_host == origin_host
                                    && matches!(next.scheme(), "http" | "https")
                                    && !path_low.ends_with(".css")
                                    && !path_low.ends_with(".png")
                                    && !path_low.ends_with(".jpg")
                                    && !path_low.ends_with(".svg")
                                    && !path_low.ends_with(".woff2")
                                    && visited.insert(next.as_str().to_string())
                                {
                                    queue.push_back((next, depth + 1));
                                }
                            }
                        }
                    }
                }
                Err(err) => {
                    pages.push(json!({"url": u.as_str(), "depth": depth, "error": err}));
                }
            }
        }
    }

    let mut routes_sorted: Vec<String> = discovered_routes.into_iter().collect();
    routes_sorted.sort();
    routes_sorted.truncate(150);

    (
        json!({
            "engine": "native_rust_mpa_spider",
            "start_url": start_url.as_str(),
            "pages_crawled": pages.len(),
            "pages": pages,
            "api_routes": routes_sorted,
        })
        .to_string(),
        false,
    )
}

/// Pure-Rust replacement for `build_perm_tree.py`: parses OpenAPI/Swagger JSON or raw JS/HTML text
/// into a structured authorization/permission attack-surface route map.
pub async fn exec_route_extract(ctx: &ToolContext, input: &Value) -> (String, bool) {
    let source_text = if let Some(u_str) = input.get("url").and_then(|v| v.as_str()).filter(|s| !s.trim().is_empty()) {
        let Ok(url) = Url::parse(u_str.trim()) else {
            return (format!("invalid url: {u_str}"), true);
        };
        match fetch_bounded(ctx, &url, 10).await {
            Ok((_st, _ct, body)) => body,
            Err(e) => return (e, true),
        }
    } else if let Some(txt) = input.get("text").and_then(|v| v.as_str()) {
        txt.to_string()
    } else {
        return ("provide either `url` or `text` parameter".into(), true);
    };

    // 1. Try OpenAPI / Swagger JSON parsing first
    if let Ok(doc) = serde_json::from_str::<Value>(&source_text)
        && let Some(paths) = doc.get("paths").and_then(|v| v.as_object())
    {
        let mut endpoints = Vec::new();
        for (path, methods_val) in paths {
            if let Some(methods) = methods_val.as_object() {
                for (method, meta) in methods {
                    let m_up = method.to_ascii_uppercase();
                    if !matches!(m_up.as_str(), "GET" | "POST" | "PUT" | "DELETE" | "PATCH") {
                        continue;
                    }
                    let summary = meta.get("summary").and_then(|v| v.as_str()).unwrap_or("");
                    let has_security = meta
                        .get("security")
                        .and_then(|v| v.as_array())
                        .is_some_and(|a| !a.is_empty());
                    let risk = classify_route_risk(&m_up, path);
                    endpoints.push(json!({
                        "method": m_up,
                        "path": path,
                        "summary": summary,
                        "auth_declared": has_security,
                        "risk": risk,
                    }));
                }
            }
        }
        endpoints.sort_by(|a, b| {
            let ra = a["risk"].as_str().unwrap_or("low");
            let rb = b["risk"].as_str().unwrap_or("low");
            risk_rank(ra).cmp(&risk_rank(rb))
        });
        return (
            json!({
                "engine": "native_rust_route_extract",
                "format": "openapi_json",
                "total_endpoints": endpoints.len(),
                "endpoints": endpoints.into_iter().take(200).collect::<Vec<_>>(),
            })
            .to_string(),
            false,
        );
    }

    // 2. Fallback: static JS/HTML route & permission surface extraction
    let (routes, secrets, exts) = extract_routes_and_secrets(&source_text);
    let mut endpoints: Vec<Value> = routes
        .into_iter()
        .map(|p| {
            let risk = classify_route_risk("ANY", &p);
            json!({
                "path": p,
                "risk": risk,
            })
        })
        .collect();
    endpoints.sort_by(|a, b| {
        risk_rank(a["risk"].as_str().unwrap_or("low"))
            .cmp(&risk_rank(b["risk"].as_str().unwrap_or("low")))
    });

    (
        json!({
            "engine": "native_rust_route_extract",
            "format": "static_text",
            "total_endpoints": endpoints.len(),
            "endpoints": endpoints.into_iter().take(200).collect::<Vec<_>>(),
            "candidate_secrets": secrets,
            "external_origins": exts,
        })
        .to_string(),
        false,
    )
}

fn classify_route_risk(method: &str, path: &str) -> &'static str {
    let low = path.to_ascii_lowercase();
    if [
        "admin", "delete", "exec", "eval", "upload", "import", "export", "key", "token", "secret",
        "password", "role", "perm", "config", "env", "actuator", "billing", "credit",
    ]
    .iter()
    .any(|k| low.contains(k))
        || method == "DELETE"
    {
        "high"
    } else if ["user", "account", "order", "profile", "update", "create", "graphql"]
        .iter()
        .any(|k| low.contains(k))
        || matches!(method, "POST" | "PUT" | "PATCH")
    {
        "medium"
    } else {
        "low"
    }
}

fn risk_rank(r: &str) -> u8 {
    match r {
        "high" => 0,
        "medium" => 1,
        _ => 2,
    }
}

fn extract_html_title(html: &str) -> String {
    static RE: OnceLock<Regex> = OnceLock::new();
    let re = RE.get_or_init(|| Regex::new(r"(?is)<title[^>]*>(.*?)</title>").unwrap());
    re.captures(html)
        .and_then(|c| c.get(1))
        .map(|m| m.as_str().split_whitespace().collect::<Vec<_>>().join(" "))
        .unwrap_or_default()
}
