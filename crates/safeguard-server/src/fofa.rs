use base64::Engine;
use base64::engine::general_purpose::STANDARD;
use reqwest::Client;
use serde::{Deserialize, Serialize};

const FOFA_BASE: &str = "https://fofa.info";
const FOFA_FIELDS: &str = "host,ip,port,protocol,domain,title,server,icp";

#[derive(Debug, Clone, Serialize, Deserialize)]
pub struct FofaRow {
    pub host: String,
    pub ip: String,
    pub port: String,
    pub protocol: String,
    pub domain: String,
    pub title: String,
    pub server: String,
    pub icp: String,
}

#[derive(Debug, Deserialize)]
struct FofaSearchResp {
    #[serde(default)]
    error: bool,
    #[serde(default)]
    errmsg: String,
    #[serde(default)]
    results: Vec<Vec<String>>,
}

pub async fn probe_fofa(client: &Client, email: &str, key: &str) -> Result<(), String> {
    let url = format!("{FOFA_BASE}/api/v1/info/my");
    let resp = client
        .get(&url)
        .query(&[("email", email), ("key", key)])
        .send()
        .await
        .map_err(|e| format!("FOFA request failed: {}", e.without_url()))?;
    if !resp.status().is_success() {
        return Err(format!("FOFA HTTP {}", resp.status().as_u16()));
    }
    let v: serde_json::Value = resp.json().await.map_err(|e| e.to_string())?;
    if v.get("error").and_then(|x| x.as_bool()) == Some(true) {
        return Err(v
            .get("errmsg")
            .and_then(|x| x.as_str())
            .unwrap_or("FOFA auth error")
            .to_string());
    }
    Ok(())
}

pub async fn fetch_fofa_results(
    client: &Client,
    email: &str,
    key: &str,
    query: &str,
    max_results: usize,
) -> Result<Vec<FofaRow>, String> {
    let cap = max_results.clamp(1, 5000);
    let q64 = STANDARD.encode(query.as_bytes());
    let mut out = Vec::new();
    let mut page = 1usize;

    while out.len() < cap {
        let size = (cap - out.len()).min(100);
        let resp = client
            .get(format!("{FOFA_BASE}/api/v1/search/all"))
            .query(&[
                ("email", email),
                ("key", key),
                ("qbase64", &q64),
                ("fields", FOFA_FIELDS),
                ("size", &size.to_string()),
                ("page", &page.to_string()),
            ])
            .send()
            .await
            .map_err(|e| format!("FOFA search failed: {}", e.without_url()))?;
        if !resp.status().is_success() {
            return Err(format!("FOFA HTTP {}", resp.status().as_u16()));
        }
        let body: FofaSearchResp = resp.json().await.map_err(|e| e.to_string())?;
        if body.error {
            return Err(if body.errmsg.is_empty() {
                "FOFA query failed".into()
            } else {
                body.errmsg
            });
        }
        if body.results.is_empty() {
            break;
        }
        let batch_len = body.results.len();
        for row in body.results {
            let at = |i: usize| row.get(i).cloned().unwrap_or_default();
            out.push(FofaRow {
                host: at(0),
                ip: at(1),
                port: at(2),
                protocol: at(3),
                domain: at(4),
                title: at(5),
                server: at(6),
                icp: at(7),
            });
        }
        if batch_len < size {
            break;
        }
        page += 1;
    }

    Ok(out)
}
