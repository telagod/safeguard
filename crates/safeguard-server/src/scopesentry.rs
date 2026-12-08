use reqwest::Client;
use safeguard_core::asset::{AssetInput, AssetKind, AssetProps};
use serde::Serialize;
use serde_json::Value;

#[derive(Debug, Clone, Serialize)]
pub struct ScopeSentryProject {
    pub id: String,
    pub name: String,
    pub tag: String,
}

pub fn validate_base_url(raw: &str) -> Result<String, String> {
    let trimmed = raw.trim().trim_end_matches('/');
    if !(trimmed.starts_with("http://") || trimmed.starts_with("https://")) {
        return Err("ScopeSentry base_url 必须以 http:// 或 https:// 开头".into());
    }
    let parsed = reqwest::Url::parse(trimmed)
        .map_err(|e| format!("ScopeSentry base_url 格式无效: {e}"))?;
    if parsed.host_str().is_none() {
        return Err("ScopeSentry base_url 缺少主机名".into());
    }
    Ok(trimmed.to_string())
}

async fn get_json(client: &Client, url: &str, api_key: &str) -> Result<Value, String> {
    get_json_query(client, url, api_key, &[]).await
}

async fn get_json_query(
    client: &Client,
    url: &str,
    api_key: &str,
    query: &[(&str, String)],
) -> Result<Value, String> {
    let mut req = client
        .get(url)
        .header("API-Key", api_key.trim())
        .bearer_auth(api_key.trim());
    if !query.is_empty() {
        req = req.query(query);
    }
    let resp = req
        .send()
        .await
        .map_err(|e| format!("ScopeSentry request failed: {}", e.without_url()))?;
    let status = resp.status();
    if !status.is_success() {
        return Err(format!("ScopeSentry HTTP {}", status.as_u16()));
    }
    resp.json::<Value>()
        .await
        .map_err(|e| format!("ScopeSentry invalid JSON: {}", e.without_url()))
}

async fn post_json(
    client: &Client,
    url: &str,
    api_key: &str,
    body: &Value,
) -> Result<Value, String> {
    let resp = client
        .post(url)
        .header("API-Key", api_key.trim())
        .bearer_auth(api_key.trim())
        .json(body)
        .send()
        .await
        .map_err(|e| format!("ScopeSentry request failed: {}", e.without_url()))?;
    let status = resp.status();
    if !status.is_success() {
        return Err(format!("ScopeSentry HTTP {}", status.as_u16()));
    }
    resp.json::<Value>()
        .await
        .map_err(|e| format!("ScopeSentry invalid JSON: {}", e.without_url()))
}

fn extract_list_array(v: &Value) -> Vec<Value> {
    if let Some(arr) = v.get("data").and_then(|d| d.get("list")).and_then(|l| l.as_array()) {
        return arr.clone();
    }
    if let Some(arr) = v.get("data").and_then(|d| d.as_array()) {
        return arr.clone();
    }
    if let Some(arr) = v.get("list").and_then(|l| l.as_array()) {
        return arr.clone();
    }
    Vec::new()
}

pub async fn probe_scopesentry(
    client: &Client,
    base_url: &str,
    api_key: &str,
) -> Result<Value, String> {
    let base = validate_base_url(base_url)?;
    if api_key.trim().is_empty() {
        return Err("ScopeSentry API Key 未配置".into());
    }
    match get_json(client, &format!("{base}/api/project/list"), api_key).await {
        Ok(v) => Ok(v),
        Err(_) => get_json(client, &format!("{base}/api/projects"), api_key).await,
    }
}

pub async fn fetch_projects(
    client: &Client,
    base_url: &str,
    api_key: &str,
) -> Result<Vec<ScopeSentryProject>, String> {
    let v = probe_scopesentry(client, base_url, api_key).await?;
    let items = extract_list_array(&v);
    let mut out = Vec::new();
    for item in items {
        let id = item
            .get("id")
            .or_else(|| item.get("_id"))
            .and_then(|x| {
                x.as_str()
                    .map(str::to_string)
                    .or_else(|| x.as_i64().map(|n| n.to_string()))
            })
            .unwrap_or_default();
        let name = item
            .get("name")
            .and_then(|x| x.as_str())
            .unwrap_or(&id)
            .to_string();
        let tag = item
            .get("tag")
            .and_then(|x| x.as_str())
            .unwrap_or("")
            .to_string();
        if !id.is_empty() || !name.is_empty() {
            out.push(ScopeSentryProject { id, name, tag });
        }
    }
    Ok(out)
}

pub async fn fetch_project_assets(
    client: &Client,
    base_url: &str,
    api_key: &str,
    project_id: &str,
    limit: usize,
) -> Result<Vec<AssetInput>, String> {
    let base = validate_base_url(base_url)?;
    if api_key.trim().is_empty() {
        return Err("ScopeSentry API Key 未配置".into());
    }
    let page_size = limit.clamp(1, 2000);
    let body = serde_json::json!({
        "project": [project_id.trim()],
        "pageIndex": 1,
        "pageSize": page_size,
    });
    let v = match post_json(client, &format!("{base}/api/asset/data"), api_key, &body).await {
        Ok(v) => v,
        Err(_) => {
            get_json_query(
                client,
                &format!("{base}/api/assets"),
                api_key,
                &[
                    ("project_id", project_id.trim().to_string()),
                    ("limit", page_size.to_string()),
                ],
            )
            .await?
        }
    };

    let items = extract_list_array(&v);
    let mut out = Vec::new();
    for item in items {
        let url_str = item.get("url").and_then(|x| x.as_str()).unwrap_or("").trim();
        let host_raw = item
            .get("host")
            .or_else(|| item.get("domain"))
            .and_then(|x| x.as_str())
            .unwrap_or(url_str)
            .trim();
        let ip = item
            .get("ip")
            .and_then(|x| x.as_str())
            .unwrap_or("")
            .trim()
            .to_string();
        let host = if host_raw.is_empty() {
            ip.clone()
        } else {
            host_raw.to_string()
        };
        if host.is_empty() {
            continue;
        }
        let port = item
            .get("port")
            .and_then(|x| {
                x.as_u64()
                    .or_else(|| x.as_str().and_then(|s| s.parse::<u64>().ok()))
            })
            .unwrap_or(0)
            .min(u16::MAX as u64) as u16;
        let status_code = item
            .get("status_code")
            .or_else(|| item.get("status"))
            .and_then(|x| {
                x.as_i64()
                    .or_else(|| x.as_str().and_then(|s| s.parse::<i64>().ok()))
            })
            .unwrap_or(0)
            .clamp(0, u16::MAX as i64) as u16;
        let title = item
            .get("title")
            .and_then(|x| x.as_str())
            .unwrap_or("")
            .trim()
            .to_string();
        let service_name = item
            .get("service")
            .or_else(|| item.get("server"))
            .and_then(|x| x.as_str())
            .unwrap_or("")
            .trim()
            .to_string();
        let proto_or_method = item
            .get("type")
            .or_else(|| item.get("protocol"))
            .and_then(|x| x.as_str())
            .unwrap_or("")
            .trim()
            .to_string();

        out.push(AssetInput {
            kind: AssetKind::Service,
            host,
            ip,
            port,
            proto_or_method,
            path: "/".into(),
            status_code,
            title,
            company_id: None,
            props: AssetProps {
                service_name,
                ..Default::default()
            },
            ..Default::default()
        });
    }
    Ok(out)
}
